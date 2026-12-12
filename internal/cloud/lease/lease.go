// Package lease implements cloud-held, fenced per-bot writer leases for
// always-on companion failover and host hand-back, per docs/spec/DOMAIN-FLOWS.md
// (F5), docs/spec/EVENTS.md, and docs/spec/OBSERVABILITY.md.
package lease

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultRenewInterval is the tunnel heartbeat cadence at which an active
	// lease holder renews its bot lease (DESIGN §9 / DOMAIN-FLOWS F5).
	DefaultRenewInterval = 15 * time.Second

	// DefaultLeaseTTL is the duration after which an unrenewed bot lease expires
	// and becomes eligible for companion takeover (DESIGN §9 / DOMAIN-FLOWS F5).
	DefaultLeaseTTL = 45 * time.Second

	// CommandTypeBotActivate is the ordered cloud-to-bot command type dispatched
	// when a device takes over or is pinned to a bot lease.
	CommandTypeBotActivate = string(gen.EventTypeBotActivate)

	// EventTopicLeaseGranted is the canonical AsyncAPI topic for lease.granted events.
	EventTopicLeaseGranted = string(gen.EventTypeLeaseGranted)

	// EventTopicBotActivate is the canonical AsyncAPI topic for bot.activate events.
	EventTopicBotActivate = string(gen.EventTypeBotActivate)

	// TakeoverReasonExpiry records a takeover triggered after the prior holder's
	// lease expired without renewal.
	TakeoverReasonExpiry = "expiry"

	// TakeoverReasonPin records a takeover triggered when a user explicitly pins
	// a bot to a target device.
	TakeoverReasonPin = "pin"

	// TakeoverReasonRelease records a hand-back or handoff acquired after the
	// prior holder voluntarily released its active lease.
	TakeoverReasonRelease = "release"

	leaseLogEvent = "ha.ha_lease"
)

// releasedSentinelTime marks a voluntarily released bot_leases row while
// preserving the row's Fence so subsequent grants advance strictly monotonically
// (fence + 1) without requiring an extra column in 0002_devices_sync.sql.
var releasedSentinelTime = time.Unix(0, 0).UTC()

var (
	// ErrLeaseHeld indicates another device currently holds an unexpired lease
	// for the requested bot. A reconnecting host receives ErrLeaseHeld while a
	// companion holds the lease until release or explicit user pin.
	ErrLeaseHeld = fmt.Errorf("%w: lease held by another device", ports.ErrConflict)

	// ErrStaleFence indicates a device presented an outdated, non-positive, or
	// non-matching fencing token or does not hold the active lease.
	ErrStaleFence = fmt.Errorf("%w: stale fence", ports.ErrConflict)

	// ErrLeaseExpired indicates the presented lease has already expired or been
	// released and can no longer be renewed or used for writes. It wraps
	// ErrStaleFence and ports.ErrConflict.
	ErrLeaseExpired = fmt.Errorf("%w: lease expired", ErrStaleFence)

	// ErrDeviceRevoked indicates the target device has been revoked and cannot
	// acquire or be pinned to a bot lease.
	ErrDeviceRevoked = fmt.Errorf("%w: device revoked", ports.ErrConflict)
)

// LeaseHeldError wraps ErrLeaseHeld with active-holder metadata for the caller's
// own tenant account.
type LeaseHeldError struct {
	BotID          string
	HolderDeviceID string
	Fence          int64
	ExpiresAt      time.Time
}

func (e *LeaseHeldError) Error() string {
	return fmt.Sprintf("lease held: bot %s held by device %s (fence=%d, expires_at=%s)",
		e.BotID, e.HolderDeviceID, e.Fence, e.ExpiresAt.UTC().Format(time.RFC3339Nano))
}

func (e *LeaseHeldError) Unwrap() error {
	return ErrLeaseHeld
}

// StaleFenceError wraps ErrStaleFence with diagnostic fence context for the
// caller's own tenant account.
type StaleFenceError struct {
	BotID          string
	PresentedFence int64
	CurrentFence   int64
	HolderDeviceID string
}

func (e *StaleFenceError) Error() string {
	if e.CurrentFence > 0 {
		return fmt.Sprintf("stale fence: bot %s presented fence %d, current fence %d (holder=%s)",
			e.BotID, e.PresentedFence, e.CurrentFence, e.HolderDeviceID)
	}
	return fmt.Sprintf("stale fence: bot %s has no active lease matching fence %d",
		e.BotID, e.PresentedFence)
}

func (e *StaleFenceError) Unwrap() error {
	return ErrStaleFence
}

// LeaseExpiredError wraps ErrLeaseExpired (and thus ErrStaleFence and
// ports.ErrConflict) when a lease has lapsed past its TTL or been released.
type LeaseExpiredError struct {
	BotID          string
	PresentedFence int64
	ExpiredAt      time.Time
}

func (e *LeaseExpiredError) Error() string {
	return fmt.Sprintf("lease expired: bot %s fence %d expired at %s",
		e.BotID, e.PresentedFence, e.ExpiredAt.UTC().Format(time.RFC3339Nano))
}

func (e *LeaseExpiredError) Unwrap() error {
	return ErrLeaseExpired
}

// Lease represents one cloud-held fenced writer lease for a bot.
type Lease struct {
	BotID     string
	AccountID string
	DeviceID  string
	Fence     int64
	ExpiresAt time.Time
}

// IsActive reports whether the lease has a valid positive fence and has not
// expired or been released at now.
func (l Lease) IsActive(now time.Time) bool {
	return l.Fence >= 1 && l.ExpiresAt.After(normalizeTime(now))
}

// IsReleased reports whether the stored row represents a voluntarily released
// lease whose fence is retained solely for monotonic epoch tracking.
func (l Lease) IsReleased() bool {
	return isReleasedTime(l.ExpiresAt)
}

func leaseFromModel(m devices.BotLease) Lease {
	return Lease{
		BotID:     m.BotID,
		AccountID: m.AccountID,
		DeviceID:  m.DeviceID,
		Fence:     m.Fence,
		ExpiresAt: normalizeTime(m.ExpiresAt),
	}
}

// GrantOptions carries optional metadata attached to a Grant or Pin operation.
type GrantOptions struct {
	// ComputerID optionally identifies the companion computer included in the
	// bot.activate command and event payload.
	ComputerID string
}

// GrantResult describes the outcome of a Grant, Pin, or FailoverIfExpired call.
type GrantResult struct {
	// Lease is the persisted active lease after the operation committed.
	Lease Lease

	// Takeover is true when ownership transitioned from a different prior holder
	// (via expiry, voluntary release, or explicit user pin).
	Takeover bool

	// Reason is populated for takeovers and pins: "expiry", "pin", or "release".
	Reason string

	// PreviousDeviceID identifies the prior holder when transitioning across devices.
	PreviousDeviceID string

	// ActivateCommand is populated whenever a bot.activate command was durably
	// enqueued for the new holder in the same transaction.
	ActivateCommand *ports.Command
}

// FailoverCandidate pairs a bot with its designated companion device for
// automated expiry failover checks.
type FailoverCandidate struct {
	BotID             string
	CompanionDeviceID string
	ComputerID        string
}

// CommandRepoAdapter adapts *devices.CommandRepo to the ports.Commands port so
// callers wiring *devices.Store can dispatch durable bot.activate commands in
// the same SQL transaction as bot_leases updates.
type CommandRepoAdapter struct {
	repo *devices.CommandRepo
}

// NewCommandAdapter wraps repo as a ports.Commands implementation.
func NewCommandAdapter(repo *devices.CommandRepo) *CommandRepoAdapter {
	return &CommandRepoAdapter{repo: repo}
}

// Enqueue persists one ordered command for deviceID in the caller's account.
func (a *CommandRepoAdapter) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if a == nil || a.repo == nil {
		return ports.Command{}, fmt.Errorf("lease: command repo adapter is nil: %w", ports.ErrInvalidInput)
	}
	cmd, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return cmd.ToPortCommand(), nil
}

// atomicLeaseStore is optionally satisfied by *devices.BotLeaseRepo so
// multi-replica PostgreSQL deployments inherit SELECT ... FOR UPDATE row locks.
type atomicLeaseStore interface {
	AcquireOrTakeover(ctx context.Context, botID, deviceID string, now, expiresAt time.Time) (devices.BotLease, error)
	Renew(ctx context.Context, botID, deviceID string, fence int64, expiresAt time.Time) (devices.BotLease, error)
	ForceTakeover(ctx context.Context, botID, deviceID string, expiresAt time.Time) (devices.BotLease, error)
}

// Config configures a cloud bot lease Manager.
type Config struct {
	// Repo is the required tenant-scoped bot_leases repository.
	Repo ports.BotLeaseRepo[devices.BotLease]

	// Tx optionally wraps lease mutations and bot.activate command enqueues in an
	// atomic transaction.
	Tx ports.Tx

	// Commands is the required cloud-to-bot command log used to enqueue
	// bot.activate commands on takeover and user pins.
	Commands ports.Commands

	// Devices optionally validates that target devices exist in the caller's
	// account and have not been revoked before granting or pinning a lease.
	Devices ports.DeviceRepo[devices.Device]

	// Bus optionally publishes canonical lease.granted and bot.activate
	// EventEnvelopes after commit.
	Bus ports.Bus

	// Clock controls timestamps and timers. Defaults to ports.RealClock.
	Clock ports.Clock

	// RenewInterval is the tunnel renewal cadence. Defaults to DefaultRenewInterval (15s).
	RenewInterval time.Duration

	// TTL is the lease expiry window. Defaults to DefaultLeaseTTL (45s).
	TTL time.Duration

	// Telemetry optionally supplies the initialized OTel providers (instruments,
	// tracer provider, and structured logger). Explicit Meter, Tracer, and Logger
	// fields take precedence when set.
	Telemetry *telemetry.Providers

	// Meter overrides the OTel meter used to register hugo.lease.takeovers.
	Meter metric.Meter

	// Tracer overrides the OTel tracer used for lease operation spans.
	Tracer trace.Tracer

	// Logger overrides the structured logger used for ha.ha_lease events.
	Logger *slog.Logger
}

type botKey struct {
	accountID string
	botID     string
}

type keyLock struct {
	mu   sync.Mutex
	refs int
}

// Manager coordinates cloud-held fenced writer leases for bots across host and
// companion devices.
type Manager struct {
	repo          ports.BotLeaseRepo[devices.BotLease]
	atomicRepo    atomicLeaseStore
	tx            ports.Tx
	commands      ports.Commands
	devices       ports.DeviceRepo[devices.Device]
	bus           ports.Bus
	clock         ports.Clock
	renewInterval time.Duration
	ttl           time.Duration

	takeovers telemetry.Int64Counter
	tracer    trace.Tracer
	logger    *slog.Logger

	eventSeq atomic.Int64

	locksMu sync.Mutex
	locks   map[botKey]*keyLock
}

// NewManager constructs a cloud bot lease Manager from cfg.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.Repo == nil {
		return nil, fmt.Errorf("lease: repo is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Commands == nil {
		return nil, fmt.Errorf("lease: commands port is required: %w", ports.ErrInvalidInput)
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	renewInterval := cfg.RenewInterval
	if renewInterval == 0 {
		renewInterval = DefaultRenewInterval
	}
	if renewInterval < 0 {
		return nil, fmt.Errorf("lease: renew interval must be positive: %w", ports.ErrInvalidInput)
	}
	ttl := cfg.TTL
	if ttl == 0 {
		ttl = DefaultLeaseTTL
	}
	if ttl < 0 {
		return nil, fmt.Errorf("lease: ttl must be positive: %w", ports.ErrInvalidInput)
	}
	if renewInterval >= ttl {
		return nil, fmt.Errorf("lease: renew interval (%s) must be less than ttl (%s): %w", renewInterval, ttl, ports.ErrInvalidInput)
	}

	var (
		takeovers telemetry.Int64Counter
		err       error
	)
	switch {
	case cfg.Meter != nil:
		takeovers, err = telemetry.NewLeaseTakeovers(cfg.Meter)
		if err != nil {
			return nil, fmt.Errorf("lease: init metric %s: %w", telemetry.MetricLeaseTakeovers, err)
		}
	case cfg.Telemetry != nil && cfg.Telemetry.Instruments != nil:
		takeovers = cfg.Telemetry.Instruments.LeaseTakeovers
	case cfg.Telemetry != nil && cfg.Telemetry.MeterProvider != nil:
		takeovers, err = telemetry.NewLeaseTakeovers(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName))
		if err != nil {
			return nil, fmt.Errorf("lease: init metric %s: %w", telemetry.MetricLeaseTakeovers, err)
		}
	default:
		takeovers, err = telemetry.NewLeaseTakeovers(noopmetric.NewMeterProvider().Meter(telemetry.InstrumentationName))
		if err != nil {
			return nil, fmt.Errorf("lease: init noop metric %s: %w", telemetry.MetricLeaseTakeovers, err)
		}
	}

	var tracer trace.Tracer
	switch {
	case cfg.Tracer != nil:
		tracer = cfg.Tracer
	case cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil:
		tracer = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
	default:
		tracer = nooptrace.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}

	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = slog.Default()
	}

	atomicRepo, _ := cfg.Repo.(atomicLeaseStore)

	return &Manager{
		repo:          cfg.Repo,
		atomicRepo:    atomicRepo,
		tx:            cfg.Tx,
		commands:      cfg.Commands,
		devices:       cfg.Devices,
		bus:           cfg.Bus,
		clock:         clock,
		renewInterval: renewInterval,
		ttl:           ttl,
		takeovers:     takeovers,
		tracer:        tracer,
		logger:        logger,
		locks:         make(map[botKey]*keyLock),
	}, nil
}

// RenewInterval returns the configured tunnel renewal interval (default 15s).
func (m *Manager) RenewInterval() time.Duration {
	return m.renewInterval
}

// TTL returns the configured lease expiry duration (default 45s).
func (m *Manager) TTL() time.Duration {
	return m.ttl
}

// Grant grants a bot lease to deviceID if unclaimed, refreshes it idempotently
// if already actively held by deviceID, refuses with *LeaseHeldError
// (ErrLeaseHeld) if another device holds an unexpired lease, or takes over with
// fence + 1 and enqueues bot.activate if the prior holder's lease expired or
// was voluntarily released.
func (m *Manager) Grant(ctx context.Context, botID, deviceID string, opts ...GrantOptions) (GrantResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return GrantResult{}, err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return GrantResult{}, err
	}
	if err := validateID(deviceID, "device_id"); err != nil {
		return GrantResult{}, err
	}
	var opt GrantOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	ctx, span := m.tracer.Start(ctx, "lease.grant",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", botID),
			attribute.String("device_id", deviceID),
		),
	)
	defer span.End()

	unlock := m.lockBot(acct, botID)
	defer unlock()

	var (
		res          GrantResult
		now          time.Time
		shouldNotify bool
	)

	err = m.runInTx(ctx, func(txCtx context.Context) error {
		now = normalizeTime(m.clock.Now())
		expiresAt := normalizeTime(now.Add(m.ttl))

		if err := m.assertDeviceEligible(txCtx, deviceID); err != nil {
			return err
		}

		existing, getErr := m.repo.Get(txCtx, botID)
		hadExisting := false
		switch {
		case getErr == nil:
			hadExisting = true
		case errors.Is(getErr, ports.ErrNotFound):
			hadExisting = false
		default:
			return getErr
		}

		if hadExisting && existing.DeviceID != deviceID && existing.ExpiresAt.After(now) {
			return &LeaseHeldError{
				BotID:          botID,
				HolderDeviceID: existing.DeviceID,
				Fence:          existing.Fence,
				ExpiresAt:      normalizeTime(existing.ExpiresAt),
			}
		}

		var got devices.BotLease
		if m.atomicRepo != nil {
			var acqErr error
			got, acqErr = m.atomicRepo.AcquireOrTakeover(txCtx, botID, deviceID, now, expiresAt)
			if acqErr != nil {
				if errors.Is(acqErr, ports.ErrConflict) {
					if cur, reErr := m.repo.Get(txCtx, botID); reErr == nil && cur.DeviceID != deviceID && cur.ExpiresAt.After(now) {
						return &LeaseHeldError{
							BotID:          botID,
							HolderDeviceID: cur.DeviceID,
							Fence:          cur.Fence,
							ExpiresAt:      normalizeTime(cur.ExpiresAt),
						}
					}
				}
				return acqErr
			}
			// Preserve strict fence monotonicity when the same device re-acquires
			// after its own previous lease expired or was released.
			if hadExisting && existing.DeviceID == deviceID && !existing.ExpiresAt.After(now) && got.Fence == existing.Fence {
				got.Fence = existing.Fence + 1
				if err := m.repo.Put(txCtx, got); err != nil {
					return err
				}
			}
		} else {
			var nextFence int64 = 1
			if hadExisting {
				if existing.DeviceID == deviceID && existing.ExpiresAt.After(now) {
					nextFence = existing.Fence
				} else {
					nextFence = existing.Fence + 1
				}
			}
			got = devices.BotLease{
				BotID:     botID,
				AccountID: acct,
				DeviceID:  deviceID,
				Fence:     nextFence,
				ExpiresAt: expiresAt,
			}
			if err := m.repo.Put(txCtx, got); err != nil {
				return err
			}
		}

		res = GrantResult{
			Lease: leaseFromModel(got),
		}

		// Determine whether this grant represents a takeover or fresh epoch.
		isSameActiveRefresh := hadExisting && existing.DeviceID == deviceID && existing.ExpiresAt.After(now)
		switch {
		case hadExisting && existing.DeviceID != deviceID:
			res.Takeover = true
			res.PreviousDeviceID = existing.DeviceID
			if isReleasedTime(existing.ExpiresAt) {
				res.Reason = TakeoverReasonRelease
			} else {
				res.Reason = TakeoverReasonExpiry
			}
			shouldNotify = true
		case !hadExisting && got.Fence > 1:
			// Multi-replica race where another device's expired row existed when
			// AcquireOrTakeover locked bot_leases.
			res.Takeover = true
			res.Reason = TakeoverReasonExpiry
			shouldNotify = true
		case !isSameActiveRefresh:
			shouldNotify = true
		}

		if res.Takeover {
			cmd, err := m.enqueueActivate(txCtx, res.Lease, opt.ComputerID, res.Reason)
			if err != nil {
				return err
			}
			res.ActivateCommand = &cmd
		}
		return nil
	})
	if err != nil {
		outcome := "grant_error"
		if errors.Is(err, ErrLeaseHeld) {
			outcome = "refused_held"
		} else if errors.Is(err, ErrDeviceRevoked) {
			outcome = "refused_revoked"
		}
		m.logOutcome(ctx, acct, botID, deviceID, 0, outcome)
		return GrantResult{}, err
	}

	m.postCommitEffects(ctx, acct, res, opt.ComputerID, now, shouldNotify)
	return res, nil
}

// Renew extends an active lease held by deviceID with the exact matching fence.
// It rejects stale/mismatched fences with *StaleFenceError (ErrStaleFence) and
// lapsed/released leases with *LeaseExpiredError (ErrLeaseExpired -> ErrStaleFence).
func (m *Manager) Renew(ctx context.Context, botID, deviceID string, fence int64) (Lease, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Lease{}, err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return Lease{}, err
	}
	if err := validateID(deviceID, "device_id"); err != nil {
		return Lease{}, err
	}
	if fence < 1 {
		return Lease{}, fmt.Errorf("lease: fence must be >= 1: %w", ports.ErrInvalidInput)
	}

	ctx, span := m.tracer.Start(ctx, "lease.renew",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", botID),
			attribute.String("device_id", deviceID),
			attribute.Int64("fence", fence),
		),
	)
	defer span.End()

	unlock := m.lockBot(acct, botID)
	defer unlock()

	var renewed Lease
	err = m.runInTx(ctx, func(txCtx context.Context) error {
		now := normalizeTime(m.clock.Now())
		expiresAt := normalizeTime(now.Add(m.ttl))

		if err := m.assertDeviceEligible(txCtx, deviceID); err != nil {
			return err
		}

		existing, getErr := m.repo.Get(txCtx, botID)
		if errors.Is(getErr, ports.ErrNotFound) {
			return &StaleFenceError{BotID: botID, PresentedFence: fence}
		}
		if getErr != nil {
			return getErr
		}
		if existing.DeviceID != deviceID || existing.Fence != fence {
			return &StaleFenceError{
				BotID:          botID,
				PresentedFence: fence,
				CurrentFence:   existing.Fence,
				HolderDeviceID: existing.DeviceID,
			}
		}
		if !existing.ExpiresAt.After(now) {
			return &LeaseExpiredError{
				BotID:          botID,
				PresentedFence: fence,
				ExpiredAt:      normalizeTime(existing.ExpiresAt),
			}
		}

		if m.atomicRepo != nil {
			got, renErr := m.atomicRepo.Renew(txCtx, botID, deviceID, fence, expiresAt)
			if renErr != nil {
				if errors.Is(renErr, ports.ErrConflict) || errors.Is(renErr, ports.ErrNotFound) {
					return m.staleFenceErrFromRepo(txCtx, botID, fence)
				}
				return renErr
			}
			renewed = leaseFromModel(got)
			return nil
		}

		existing.ExpiresAt = expiresAt
		if err := m.repo.Put(txCtx, existing); err != nil {
			return err
		}
		renewed = leaseFromModel(existing)
		return nil
	})
	if err != nil {
		outcome := "renew_error"
		if errors.Is(err, ErrDeviceRevoked) {
			outcome = "refused_revoked"
		} else if errors.Is(err, ErrLeaseExpired) {
			outcome = "rejected_expired"
		} else if errors.Is(err, ErrStaleFence) {
			outcome = "rejected_stale_fence"
		}
		m.logOutcome(ctx, acct, botID, deviceID, fence, outcome)
		return Lease{}, err
	}

	m.logOutcome(ctx, acct, botID, deviceID, renewed.Fence, "renewed")
	return renewed, nil
}

// Release voluntarily relinquishes an active lease held by deviceID with the
// matching fence so another device (such as a reconnected host) can acquire the
// next monotonic fence (fence + 1).
func (m *Manager) Release(ctx context.Context, botID, deviceID string, fence int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return err
	}
	if err := validateID(deviceID, "device_id"); err != nil {
		return err
	}
	if fence < 1 {
		return fmt.Errorf("lease: fence must be >= 1: %w", ports.ErrInvalidInput)
	}

	ctx, span := m.tracer.Start(ctx, "lease.release",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", botID),
			attribute.String("device_id", deviceID),
			attribute.Int64("fence", fence),
		),
	)
	defer span.End()

	unlock := m.lockBot(acct, botID)
	defer unlock()

	err = m.runInTx(ctx, func(txCtx context.Context) error {
		now := normalizeTime(m.clock.Now())

		existing, getErr := m.repo.Get(txCtx, botID)
		if errors.Is(getErr, ports.ErrNotFound) {
			return &StaleFenceError{BotID: botID, PresentedFence: fence}
		}
		if getErr != nil {
			return getErr
		}
		if existing.DeviceID != deviceID || existing.Fence != fence {
			return &StaleFenceError{
				BotID:          botID,
				PresentedFence: fence,
				CurrentFence:   existing.Fence,
				HolderDeviceID: existing.DeviceID,
			}
		}
		if !existing.ExpiresAt.After(now) {
			return &LeaseExpiredError{
				BotID:          botID,
				PresentedFence: fence,
				ExpiredAt:      normalizeTime(existing.ExpiresAt),
			}
		}

		// Persist releasedSentinelTime rather than deleting the row so the
		// fencing token is preserved and the next holder receives fence + 1.
		if m.atomicRepo != nil {
			_, relErr := m.atomicRepo.Renew(txCtx, botID, deviceID, fence, releasedSentinelTime)
			if relErr != nil {
				if errors.Is(relErr, ports.ErrConflict) || errors.Is(relErr, ports.ErrNotFound) {
					return m.staleFenceErrFromRepo(txCtx, botID, fence)
				}
				return relErr
			}
			return nil
		}

		existing.ExpiresAt = releasedSentinelTime
		return m.repo.Put(txCtx, existing)
	})
	if err != nil {
		outcome := "release_error"
		if errors.Is(err, ErrLeaseExpired) {
			outcome = "rejected_expired"
		} else if errors.Is(err, ErrStaleFence) {
			outcome = "rejected_stale_fence"
		}
		m.logOutcome(ctx, acct, botID, deviceID, fence, outcome)
		return err
	}

	m.logOutcome(ctx, acct, botID, deviceID, fence, "released")
	return nil
}

// Pin explicitly hands a bot's lease to deviceID (for example when a user pins
// a bot back to their host or onto a companion). If deviceID already holds an
// active lease it refreshes ExpiresAt idempotently; otherwise it advances the
// fence monotonically, enqueues bot.activate with reason="pin", and records a
// hugo.lease.takeovers{reason="pin"} counter increment when taking over from a
// different prior holder.
func (m *Manager) Pin(ctx context.Context, botID, deviceID string, opts ...GrantOptions) (GrantResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return GrantResult{}, err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return GrantResult{}, err
	}
	if err := validateID(deviceID, "device_id"); err != nil {
		return GrantResult{}, err
	}
	var opt GrantOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	ctx, span := m.tracer.Start(ctx, "lease.pin",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", botID),
			attribute.String("device_id", deviceID),
		),
	)
	defer span.End()

	unlock := m.lockBot(acct, botID)
	defer unlock()

	var (
		res          GrantResult
		now          time.Time
		shouldNotify bool
	)

	err = m.runInTx(ctx, func(txCtx context.Context) error {
		now = normalizeTime(m.clock.Now())
		expiresAt := normalizeTime(now.Add(m.ttl))

		if err := m.assertDeviceEligible(txCtx, deviceID); err != nil {
			return err
		}

		existing, getErr := m.repo.Get(txCtx, botID)
		hadExisting := false
		switch {
		case getErr == nil:
			hadExisting = true
		case errors.Is(getErr, ports.ErrNotFound):
			hadExisting = false
		default:
			return getErr
		}

		// Idempotent refresh when already actively held by the pinned device.
		if hadExisting && existing.DeviceID == deviceID && existing.ExpiresAt.After(now) {
			if m.atomicRepo != nil {
				got, renErr := m.atomicRepo.Renew(txCtx, botID, deviceID, existing.Fence, expiresAt)
				if renErr == nil {
					res = GrantResult{Lease: leaseFromModel(got)}
					return nil
				}
				if !errors.Is(renErr, ports.ErrConflict) && !errors.Is(renErr, ports.ErrNotFound) {
					return renErr
				}
				// Concurrent takeover changed the row; fall through to ForceTakeover.
			} else {
				existing.ExpiresAt = expiresAt
				if err := m.repo.Put(txCtx, existing); err != nil {
					return err
				}
				res = GrantResult{Lease: leaseFromModel(existing)}
				return nil
			}
		}

		var got devices.BotLease
		if m.atomicRepo != nil {
			var ftErr error
			got, ftErr = m.atomicRepo.ForceTakeover(txCtx, botID, deviceID, expiresAt)
			if ftErr != nil {
				return ftErr
			}
		} else {
			var nextFence int64 = 1
			if hadExisting {
				nextFence = existing.Fence + 1
			}
			got = devices.BotLease{
				BotID:     botID,
				AccountID: acct,
				DeviceID:  deviceID,
				Fence:     nextFence,
				ExpiresAt: expiresAt,
			}
			if err := m.repo.Put(txCtx, got); err != nil {
				return err
			}
		}

		res = GrantResult{
			Lease:  leaseFromModel(got),
			Reason: TakeoverReasonPin,
		}
		if hadExisting && existing.DeviceID != deviceID {
			res.Takeover = true
			res.PreviousDeviceID = existing.DeviceID
		} else if !hadExisting && got.Fence > 1 {
			res.Takeover = true
		}
		shouldNotify = true

		cmd, err := m.enqueueActivate(txCtx, res.Lease, opt.ComputerID, TakeoverReasonPin)
		if err != nil {
			return err
		}
		res.ActivateCommand = &cmd
		return nil
	})
	if err != nil {
		outcome := "pin_error"
		if errors.Is(err, ErrDeviceRevoked) {
			outcome = "refused_revoked"
		}
		m.logOutcome(ctx, acct, botID, deviceID, 0, outcome)
		return GrantResult{}, err
	}

	m.postCommitEffects(ctx, acct, res, opt.ComputerID, now, shouldNotify)
	return res, nil
}

// FailoverIfExpired checks whether cand.BotID currently has an expired or
// released lease held by another device. When the prior holder is still active
// (or no lease exists, or the companion already holds the row), it returns
// (GrantResult{}, false, nil). Otherwise it atomically takes over with fence+1,
// enqueues bot.activate, publishes lease.granted + bot.activate, and increments
// hugo.lease.takeovers.
func (m *Manager) FailoverIfExpired(ctx context.Context, cand FailoverCandidate) (GrantResult, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return GrantResult{}, false, err
	}
	if err := validateID(cand.BotID, "bot_id"); err != nil {
		return GrantResult{}, false, err
	}
	if err := validateID(cand.CompanionDeviceID, "companion_device_id"); err != nil {
		return GrantResult{}, false, err
	}

	ctx, span := m.tracer.Start(ctx, "lease.failover_if_expired",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", cand.BotID),
			attribute.String("device_id", cand.CompanionDeviceID),
		),
	)
	defer span.End()

	unlock := m.lockBot(acct, cand.BotID)
	defer unlock()

	var (
		res      GrantResult
		tookOver bool
		now      time.Time
	)

	err = m.runInTx(ctx, func(txCtx context.Context) error {
		now = normalizeTime(m.clock.Now())
		expiresAt := normalizeTime(now.Add(m.ttl))

		existing, getErr := m.repo.Get(txCtx, cand.BotID)
		if errors.Is(getErr, ports.ErrNotFound) {
			return nil
		}
		if getErr != nil {
			return getErr
		}
		if existing.ExpiresAt.After(now) || existing.DeviceID == cand.CompanionDeviceID {
			return nil
		}

		if err := m.assertDeviceEligible(txCtx, cand.CompanionDeviceID); err != nil {
			return err
		}

		var got devices.BotLease
		if m.atomicRepo != nil {
			var acqErr error
			got, acqErr = m.atomicRepo.AcquireOrTakeover(txCtx, cand.BotID, cand.CompanionDeviceID, now, expiresAt)
			if acqErr != nil {
				if errors.Is(acqErr, ports.ErrConflict) {
					// Another replica renewed or took over before our row lock.
					return nil
				}
				return acqErr
			}
		} else {
			got = devices.BotLease{
				BotID:     cand.BotID,
				AccountID: acct,
				DeviceID:  cand.CompanionDeviceID,
				Fence:     existing.Fence + 1,
				ExpiresAt: expiresAt,
			}
			if err := m.repo.Put(txCtx, got); err != nil {
				return err
			}
		}

		reason := TakeoverReasonExpiry
		if isReleasedTime(existing.ExpiresAt) {
			reason = TakeoverReasonRelease
		}

		res = GrantResult{
			Lease:            leaseFromModel(got),
			Takeover:         true,
			Reason:           reason,
			PreviousDeviceID: existing.DeviceID,
		}
		cmd, err := m.enqueueActivate(txCtx, res.Lease, cand.ComputerID, reason)
		if err != nil {
			return err
		}
		res.ActivateCommand = &cmd
		tookOver = true
		return nil
	})
	if err != nil {
		m.logOutcome(ctx, acct, cand.BotID, cand.CompanionDeviceID, 0, "failover_error")
		return GrantResult{}, false, err
	}
	if !tookOver {
		return GrantResult{}, false, nil
	}

	m.postCommitEffects(ctx, acct, res, cand.ComputerID, now, true)
	return res, true, nil
}

// WatchFailover monitors cand.BotID using the configured Clock and performs an
// atomic takeover as soon as the current non-companion holder's lease expires
// (re-arming automatically whenever the holder renews before TTL expiry).
func (m *Manager) WatchFailover(ctx context.Context, cand FailoverCandidate) (GrantResult, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return GrantResult{}, err
	}
	if err := validateID(cand.BotID, "bot_id"); err != nil {
		return GrantResult{}, err
	}
	if err := validateID(cand.CompanionDeviceID, "companion_device_id"); err != nil {
		return GrantResult{}, err
	}

	for {
		if err := ctx.Err(); err != nil {
			return GrantResult{}, err
		}
		res, tookOver, err := m.FailoverIfExpired(ctx, cand)
		if err != nil {
			return GrantResult{}, err
		}
		if tookOver {
			return res, nil
		}

		cur, active, err := m.Current(ctx, cand.BotID)
		if err != nil {
			return GrantResult{}, err
		}

		wait := m.renewInterval
		if active && cur.DeviceID != cand.CompanionDeviceID {
			remaining := cur.ExpiresAt.Sub(normalizeTime(m.clock.Now()))
			if remaining <= 0 {
				continue
			}
			wait = remaining
		}

		select {
		case <-ctx.Done():
			return GrantResult{}, ctx.Err()
		case <-m.clock.After(wait):
		}
	}
}

// RunRenewer renews an active bot lease every RenewInterval (default 15s) until
// ctx is canceled or Renew returns an error (such as ErrStaleFence or
// ErrLeaseExpired).
func (m *Manager) RunRenewer(ctx context.Context, botID, deviceID string, fence int64) error {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return err
	}
	if err := validateID(deviceID, "device_id"); err != nil {
		return err
	}
	if fence < 1 {
		return fmt.Errorf("lease: fence must be >= 1: %w", ports.ErrInvalidInput)
	}

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-m.clock.After(m.renewInterval):
			if _, err := m.Renew(ctx, botID, deviceID, fence); err != nil {
				return err
			}
		}
	}
}

// Current returns the currently active, unexpired lease for botID within the
// caller's account, or (Lease{}, false, nil) if none exists, belongs to another
// tenant, has expired, or has been released.
func (m *Manager) Current(ctx context.Context, botID string) (Lease, bool, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return Lease{}, false, err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return Lease{}, false, err
	}

	row, err := m.repo.Get(ctx, botID)
	if errors.Is(err, ports.ErrNotFound) {
		return Lease{}, false, nil
	}
	if err != nil {
		return Lease{}, false, err
	}
	l := leaseFromModel(row)
	if !l.IsActive(m.clock.Now()) {
		return Lease{}, false, nil
	}
	return l, true, nil
}

// Get returns the persisted lease row (active, expired, or released) for botID
// within the caller's account, or ports.ErrNotFound when absent or owned by
// another tenant.
func (m *Manager) Get(ctx context.Context, botID string) (Lease, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return Lease{}, err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return Lease{}, err
	}
	row, err := m.repo.Get(ctx, botID)
	if err != nil {
		return Lease{}, err
	}
	return leaseFromModel(row), nil
}

// ValidateFence verifies that deviceID currently holds an active, unexpired
// lease on botID with the exact presented fence. Stale, superseded, expired,
// non-positive, or wrong-device writes are rejected with *StaleFenceError or
// *LeaseExpiredError (both wrapping ErrStaleFence and ports.ErrConflict).
func (m *Manager) ValidateFence(ctx context.Context, botID, deviceID string, fence int64) (Lease, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return Lease{}, err
	}
	if err := validateID(botID, "bot_id"); err != nil {
		return Lease{}, err
	}
	if err := validateID(deviceID, "device_id"); err != nil {
		return Lease{}, err
	}

	ctx, span := m.tracer.Start(ctx, "lease.validate_fence",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", botID),
			attribute.String("device_id", deviceID),
			attribute.Int64("fence", fence),
		),
	)
	defer span.End()

	if fence < 1 {
		m.logOutcome(ctx, acct, botID, deviceID, fence, "rejected_stale_fence")
		return Lease{}, &StaleFenceError{BotID: botID, PresentedFence: fence}
	}

	if err := m.assertDeviceEligible(ctx, deviceID); err != nil {
		if errors.Is(err, ErrDeviceRevoked) {
			m.logOutcome(ctx, acct, botID, deviceID, fence, "refused_revoked")
		}
		return Lease{}, err
	}

	row, err := m.repo.Get(ctx, botID)
	if errors.Is(err, ports.ErrNotFound) {
		m.logOutcome(ctx, acct, botID, deviceID, fence, "rejected_stale_fence")
		return Lease{}, &StaleFenceError{BotID: botID, PresentedFence: fence}
	}
	if err != nil {
		return Lease{}, err
	}

	now := normalizeTime(m.clock.Now())
	if row.DeviceID != deviceID || row.Fence != fence {
		m.logOutcome(ctx, acct, botID, deviceID, fence, "rejected_stale_fence")
		return Lease{}, &StaleFenceError{
			BotID:          botID,
			PresentedFence: fence,
			CurrentFence:   row.Fence,
			HolderDeviceID: row.DeviceID,
		}
	}
	if !row.ExpiresAt.After(now) {
		m.logOutcome(ctx, acct, botID, deviceID, fence, "rejected_expired")
		return Lease{}, &LeaseExpiredError{
			BotID:          botID,
			PresentedFence: fence,
			ExpiredAt:      normalizeTime(row.ExpiresAt),
		}
	}
	return leaseFromModel(row), nil
}

func (m *Manager) runInTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if m.tx != nil {
		return m.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (m *Manager) assertDeviceEligible(ctx context.Context, deviceID string) error {
	if m.devices == nil {
		return nil
	}
	dev, err := m.devices.Get(ctx, deviceID)
	if err != nil {
		return err
	}
	if dev.RevokedAt != nil {
		return ErrDeviceRevoked
	}
	return nil
}

func (m *Manager) staleFenceErrFromRepo(ctx context.Context, botID string, presentedFence int64) error {
	cur, err := m.repo.Get(ctx, botID)
	if err != nil {
		return &StaleFenceError{BotID: botID, PresentedFence: presentedFence}
	}
	return &StaleFenceError{
		BotID:          botID,
		PresentedFence: presentedFence,
		CurrentFence:   cur.Fence,
		HolderDeviceID: cur.DeviceID,
	}
}

func (m *Manager) enqueueActivate(ctx context.Context, l Lease, computerID, reason string) (ports.Command, error) {
	ev := gen.BotActivateEvent{
		BotID:      l.BotID,
		DeviceID:   l.DeviceID,
		Fence:      l.Fence,
		ComputerID: computerID,
		Reason:     reason,
	}
	payload, err := json.Marshal(ev)
	if err != nil {
		return ports.Command{}, fmt.Errorf("lease: marshal bot.activate payload: %w", err)
	}
	cmd, err := m.commands.Enqueue(ctx, l.DeviceID, CommandTypeBotActivate, payload)
	if err != nil {
		return ports.Command{}, fmt.Errorf("lease: enqueue bot.activate: %w", err)
	}
	return cmd, nil
}

func (m *Manager) postCommitEffects(ctx context.Context, acct string, res GrantResult, computerID string, at time.Time, publish bool) {
	if res.Takeover {
		reason := res.Reason
		if reason == "" {
			reason = TakeoverReasonExpiry
		}
		// Record hugo.lease.takeovers with only allowed attribute "reason" (zero IDs).
		m.takeovers.Add(ctx, 1, attribute.String("reason", reason))
	}

	if publish && m.bus != nil {
		m.publishLeaseGranted(ctx, acct, res, at)
		if res.ActivateCommand != nil {
			m.publishBotActivate(ctx, acct, res.Lease, computerID, res.Reason, at)
		}
	}

	outcome := "granted"
	if res.Takeover {
		switch res.Reason {
		case TakeoverReasonPin:
			outcome = "takeover_pin"
		case TakeoverReasonRelease:
			outcome = "takeover_release"
		default:
			outcome = "takeover_expiry"
		}
	} else if res.Reason == TakeoverReasonPin {
		outcome = "pinned"
	} else if !publish {
		outcome = "refreshed"
	}
	m.logOutcome(ctx, acct, res.Lease.BotID, res.Lease.DeviceID, res.Lease.Fence, outcome)
}

func (m *Manager) publishLeaseGranted(ctx context.Context, acct string, res GrantResult, at time.Time) {
	env := gen.EventEnvelope{
		Type:      EventTopicLeaseGranted,
		AccountID: acct,
		DeviceID:  res.Lease.DeviceID,
		Seq:       m.eventSeq.Add(1),
		Fence:     res.Lease.Fence,
		At:        at.UTC(),
		BotID:     res.Lease.BotID,
	}
	ev := gen.LeaseGrantedEvent{
		BotID:            res.Lease.BotID,
		DeviceID:         res.Lease.DeviceID,
		Fence:            res.Lease.Fence,
		ExpiresAt:        res.Lease.ExpiresAt.UTC().Format(time.RFC3339Nano),
		PreviousDeviceID: res.PreviousDeviceID,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		m.logOutcome(ctx, acct, res.Lease.BotID, res.Lease.DeviceID, res.Lease.Fence, "bus_encode_failed")
		return
	}
	if err := m.bus.Publish(ctx, EventTopicLeaseGranted, payload); err != nil {
		m.logOutcome(ctx, acct, res.Lease.BotID, res.Lease.DeviceID, res.Lease.Fence, "bus_publish_failed")
	}
}

func (m *Manager) publishBotActivate(ctx context.Context, acct string, l Lease, computerID, reason string, at time.Time) {
	env := gen.EventEnvelope{
		Type:      EventTopicBotActivate,
		AccountID: acct,
		DeviceID:  l.DeviceID,
		Seq:       m.eventSeq.Add(1),
		Fence:     l.Fence,
		At:        at.UTC(),
		BotID:     l.BotID,
	}
	ev := gen.BotActivateEvent{
		BotID:      l.BotID,
		DeviceID:   l.DeviceID,
		Fence:      l.Fence,
		ComputerID: computerID,
		Reason:     reason,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		m.logOutcome(ctx, acct, l.BotID, l.DeviceID, l.Fence, "bus_encode_failed")
		return
	}
	if err := m.bus.Publish(ctx, EventTopicBotActivate, payload); err != nil {
		m.logOutcome(ctx, acct, l.BotID, l.DeviceID, l.Fence, "bus_publish_failed")
	}
}

func (m *Manager) logOutcome(ctx context.Context, acct, botID, deviceID string, fence int64, outcome string) {
	if m.logger == nil {
		return
	}
	m.logger.InfoContext(ctx, leaseLogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("device_id", deviceID),
		slog.Int64("fence", fence),
	)
}

func (m *Manager) lockBot(accountID, botID string) func() {
	key := botKey{accountID: accountID, botID: botID}
	m.locksMu.Lock()
	kl, ok := m.locks[key]
	if !ok {
		kl = &keyLock{}
		m.locks[key] = kl
	}
	kl.refs++
	m.locksMu.Unlock()

	kl.mu.Lock()
	return func() {
		kl.mu.Unlock()
		m.locksMu.Lock()
		kl.refs--
		if kl.refs == 0 {
			delete(m.locks, key)
		}
		m.locksMu.Unlock()
	}
}

func validateID(val, field string) error {
	if val == "" || strings.TrimSpace(val) != val {
		return fmt.Errorf("lease: invalid %s: %w", field, ports.ErrInvalidInput)
	}
	return nil
}

func normalizeTime(t time.Time) time.Time {
	return t.UTC().Truncate(time.Microsecond)
}

func isReleasedTime(t time.Time) bool {
	return !t.IsZero() && normalizeTime(t).Equal(releasedSentinelTime)
}
