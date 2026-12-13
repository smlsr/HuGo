// Package placement implements HA-PLACEMENT ("Placements, key escrow and
// interrupted runs") per docs/spec/DESIGN.md §9 and docs/spec/DOMAIN-FLOWS.md F5:
//   - Bot placement validation and applier (`host`, `companion`,
//     `host_with_failover`) validated against the account's active companions,
//     plus the cloud `PUT /api/v1/bots/{botId}/placement` (`setBotPlacement`)
//     OpenAPI handler and `bot.placement.set` sync command applier.
//   - Opt-in provider API key escrow encrypted to the companion device public
//     key, and failover key-readiness enforcement (`no_key_on_companion`
//     without silent model switching).
//   - Stale-fence interrupted run handling: marking stale-fence runs
//     `interrupted`, auto-rerunning routines marked `retry: safe`, and posting
//     rerun approval cards for all other interrupted runs.
package placement

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	computersstore "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured slog event name for HA-PLACEMENT.
	LogEvent = "ha.ha_placement"

	// CommandTypeSetBotPlacement is the cloud-to-bot sync command type emitted
	// when a bot's placement changes via setBotPlacement.
	CommandTypeSetBotPlacement = "bot.placement.set"

	// CommandTypeSetBotPlacementAlias is an alternate command type accepted by
	// RegisterAppliers matching the OpenAPI operationId.
	CommandTypeSetBotPlacementAlias = "setBotPlacement"

	// RepoNameService is the app.App.Repos registration key for *Service.
	RepoNameService = "placement.service"

	// RepoNameEscrow is the app.App.Repos registration key for *EscrowService.
	RepoNameEscrow = "placement.escrow"

	// RepoNameInterrupted is the app.App.Repos registration key for *InterruptedHandler.
	RepoNameInterrupted = "placement.interrupted"

	authzObjBot   = "bot"
	authzActWrite = "write"

	maxPlacementBodyBytes = 64 << 10
	defaultMaxIdemEntries = 4096
)

// Placement specifies where a bot's agent loop executes (DESIGN.md §9).
type Placement string

const (
	// PlacementHost runs the bot exclusively on the user's host hugod daemon.
	// When the host is offline, the bot is offline and messages queue.
	PlacementHost Placement = "host"

	// PlacementCompanion runs the bot exclusively on a companion hugod device.
	// The bot stays up 24/7 regardless of host connectivity.
	PlacementCompanion Placement = "companion"

	// PlacementHostWithFailover runs the bot on the host while connected and
	// fails over to the companion device when the host's lease expires.
	PlacementHostWithFailover Placement = "host_with_failover"
)

// ParsePlacement validates and normalizes a placement string into a canonical
// Placement constant.
func ParsePlacement(raw string) (Placement, error) {
	switch Placement(strings.ToLower(strings.TrimSpace(raw))) {
	case PlacementHost:
		return PlacementHost, nil
	case PlacementCompanion:
		return PlacementCompanion, nil
	case PlacementHostWithFailover:
		return PlacementHostWithFailover, nil
	default:
		return "", fmt.Errorf("%w: placement must be one of host, companion, host_with_failover", ErrInvalidPlacement)
	}
}

// Valid reports whether p is one of the three canonical placements.
func (p Placement) Valid() bool {
	return p == PlacementHost || p == PlacementCompanion || p == PlacementHostWithFailover
}

// RequiresCompanion reports whether p requires at least one active companion
// computer/device belonging to the bot's account.
func (p Placement) RequiresCompanion() bool {
	return p == PlacementCompanion || p == PlacementHostWithFailover
}

// AllowsFailover reports whether p permits automatic failover from host to
// companion when the host's lease expires.
func (p Placement) AllowsFailover() bool {
	return p == PlacementHostWithFailover
}

// DefaultPlacement returns host_with_failover when the account has an active
// companion and host otherwise (DESIGN.md §9).
func DefaultPlacement(hasCompanion bool) Placement {
	if hasCompanion {
		return PlacementHostWithFailover
	}
	return PlacementHost
}

var (
	// ErrInvalidPlacement indicates an unrecognized bot placement value.
	ErrInvalidPlacement = fmt.Errorf("%w: invalid placement", ports.ErrInvalidInput)

	// ErrNoCompanionAvailable indicates placement requires a companion
	// (companion or host_with_failover) but the account has no active companion.
	ErrNoCompanionAvailable = fmt.Errorf("%w: account has no active companion", ports.ErrInvalidInput)

	// ErrInvalidCompanion indicates the specified computer_id is not an active
	// companion computer (for example state=gone, role!=companion, or its
	// paired device is not an active kind=companion device).
	ErrInvalidCompanion = fmt.Errorf("%w: computer is not an active companion", ports.ErrInvalidInput)

	// ErrFailoverNotAllowed indicates a bot's placement (e.g. host) does not
	// permit companion failover.
	ErrFailoverNotAllowed = fmt.Errorf("%w: bot placement does not allow failover", ports.ErrConflict)

	// ErrAuditUnavailable indicates a pre-mutation audit row could not be
	// written, so the mutation failed closed.
	ErrAuditUnavailable = errors.New("placement: audit unavailable")

	errEnforcerUnavailable = errors.New("placement: authorization enforcer not configured")
)

// Authorizer evaluates tenant-scoped Casbin authorization tuples.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// AuditEntry describes one pre-mutation or refusal audit record.
type AuditEntry struct {
	Actor   string
	BotID   string
	RunID   string
	Action  string
	Kind    string
	Target  string
	RuleID  string
	Outcome string
}

// AuditRecorder appends fail-closed audit rows to the account's hash-chained log.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) error
}

// AuditChainRecorder adapts *approvalsstore.AuditChain to AuditRecorder.
type AuditChainRecorder struct {
	chain *approvalsstore.AuditChain
}

// NewAuditChainRecorder wraps chain as an AuditRecorder.
func NewAuditChainRecorder(chain *approvalsstore.AuditChain) *AuditChainRecorder {
	if chain == nil {
		return nil
	}
	return &AuditChainRecorder{chain: chain}
}

// Record appends entry to the underlying hash-chained audit log.
func (r *AuditChainRecorder) Record(ctx context.Context, entry AuditEntry) error {
	if r == nil || r.chain == nil {
		return ErrAuditUnavailable
	}
	actor := strings.TrimSpace(entry.Actor)
	if actor == "" {
		actor = "system"
	}
	_, err := r.chain.Append(ctx, approvalsstore.AuditEvent{
		Actor:   actor,
		BotID:   optionalStrPtr(entry.BotID),
		RunID:   optionalStrPtr(entry.RunID),
		Action:  entry.Action,
		Kind:    optionalStrPtr(entry.Kind),
		Target:  optionalStrPtr(entry.Target),
		RuleID:  optionalStrPtr(entry.RuleID),
		Outcome: entry.Outcome,
	})
	return err
}

// CompanionTarget identifies the validated active companion computer and
// companion device bound to a bot placement.
type CompanionTarget struct {
	ComputerID string
	DeviceID   string
	Computer   computersstore.Computer
	Device     *devicesstore.Device
}

// SetPlacementRequest describes a validated bot placement update.
type SetPlacementRequest struct {
	BotID          string
	Placement      Placement
	ComputerID     *string
	BaseVersion    *int64
	Actor          string
	IdempotencyKey string
}

// SetPlacementResult reports the committed outcome of SetBotPlacement.
type SetPlacementResult struct {
	Bot             botsstore.Bot
	PreviousPlace   Placement
	Placement       Placement
	Companion       *CompanionTarget
	Command         *ports.Command
	LeaseTransition *lease.GrantResult
	Replayed        bool
}

// SetPlacementCommandPayload is the JSON payload carried on ordered
// `bot.placement.set` commands delivered to devices.
type SetPlacementCommandPayload struct {
	BotID      string `json:"bot_id"`
	Placement  string `json:"placement"`
	ComputerID string `json:"computer_id,omitempty"`
	Version    int64  `json:"version"`
}

// ServiceConfig configures a cloud placement Service.
type ServiceConfig struct {
	// Bots is the required tenant-scoped bot repository (ports.BotRepo).
	// If it also satisfies ports.VersionedRepo[botsstore.Bot], PutIfVersion is
	// used for optimistic CAS on bot.Version.
	Bots ports.BotRepo[botsstore.Bot]

	// Computers is the required tenant-scoped computer repository used to
	// validate companion computers for companion and host_with_failover placements.
	Computers ports.ComputerRepo[computersstore.Computer]

	// Devices optionally validates companion device rows (kind="companion",
	// unrevoked) linked to companion computers or directly owned by the account.
	Devices ports.DeviceRepo[devicesstore.Device]

	// Leases optionally reads active bot leases so placement changes can notify
	// the active holder and coordinate companion pinning.
	Leases ports.BotLeaseRepo[devicesstore.BotLease]

	// LeaseManager optionally pins a bot's lease to its companion device when
	// placement is explicitly switched to PlacementCompanion.
	LeaseManager *lease.Manager

	// Commands optionally enqueues ordered bot.placement.set commands on commit.
	Commands ports.Commands

	// Tx optionally wraps bot updates and command enqueues atomically.
	Tx ports.Tx

	// Bus optionally publishes config.changed EventEnvelopes after commit.
	Bus ports.Bus

	// Audit optionally writes fail-closed pre-mutation audit rows.
	Audit AuditRecorder

	// Clock controls timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Telemetry supplies OTel tracer and logger.
	Telemetry *telemetry.Providers

	// Tracer optionally overrides Telemetry.TracerProvider.
	Tracer trace.Tracer

	// Logger optionally overrides Telemetry.Logger.
	Logger *slog.Logger
}

type idemEntry struct {
	fingerprint string
	completed   bool
	pinned      bool
	enqueued    bool
	prevVersion int64
	result      SetPlacementResult
}

// Service implements bot placement validation, SetBotPlacement persistence,
// companion resolution, and the bot.placement.set sync command applier.
type Service struct {
	bots         ports.BotRepo[botsstore.Bot]
	versionedBot ports.VersionedRepo[botsstore.Bot]
	computers    ports.ComputerRepo[computersstore.Computer]
	devices      ports.DeviceRepo[devicesstore.Device]
	leases       ports.BotLeaseRepo[devicesstore.BotLease]
	leaseManager *lease.Manager
	commands     ports.Commands
	tx           ports.Tx
	bus          ports.Bus
	audit        AuditRecorder
	clock        ports.Clock
	tracer       trace.Tracer
	logger       *slog.Logger

	eventSeq atomic.Int64

	botLocksMu sync.Mutex
	botLocks   map[string]*sync.Mutex

	idemMu   sync.Mutex
	idemMap  map[string]idemEntry
	idemKeys []string
}

// NewService constructs a validated placement Service from cfg.
func NewService(cfg ServiceConfig) (*Service, error) {
	if cfg.Bots == nil {
		return nil, fmt.Errorf("placement: bots repo is required: %w", ports.ErrInvalidInput)
	}
	if cfg.Computers == nil {
		return nil, fmt.Errorf("placement: computers repo is required: %w", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	vb, _ := cfg.Bots.(ports.VersionedRepo[botsstore.Bot])
	return &Service{
		bots:         cfg.Bots,
		versionedBot: vb,
		computers:    cfg.Computers,
		devices:      cfg.Devices,
		leases:       cfg.Leases,
		leaseManager: cfg.LeaseManager,
		commands:     cfg.Commands,
		tx:           cfg.Tx,
		bus:          cfg.Bus,
		audit:        cfg.Audit,
		clock:        clk,
		tracer:       resolveTracer(cfg.Tracer, cfg.Telemetry),
		logger:       resolveLogger(cfg.Logger, cfg.Telemetry),
		botLocks:     make(map[string]*sync.Mutex),
		idemMap:      make(map[string]idemEntry),
	}, nil
}

// ValidateCompanion validates that an account has an eligible active companion
// computer (and linked unrevoked companion device when Devices repo is wired)
// for a bot placement requiring a companion.
//
// If requestedComputerID is non-empty, that specific computer must belong to
// the context account (returning ports.ErrNotFound across tenants), have a
// companion role, and not be in state "gone". Otherwise, fallbackComputerID (if
// still valid) or the account's first active companion computer is selected.
func (s *Service) ValidateCompanion(ctx context.Context, requestedComputerID, fallbackComputerID string) (CompanionTarget, error) {
	if s == nil {
		return CompanionTarget{}, fmt.Errorf("placement: service is nil: %w", ports.ErrInvalidInput)
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return CompanionTarget{}, err
	}

	reqID := strings.TrimSpace(requestedComputerID)
	if reqID != "" {
		comp, err := s.computers.Get(ctx, reqID)
		if err != nil {
			return CompanionTarget{}, err
		}
		return s.validateCompanionComputer(ctx, comp)
	}

	if fb := strings.TrimSpace(fallbackComputerID); fb != "" {
		if comp, err := s.computers.Get(ctx, fb); err == nil {
			if target, valErr := s.validateCompanionComputer(ctx, comp); valErr == nil {
				return target, nil
			}
		}
	}

	comps, err := s.listAllComputers(ctx)
	if err != nil {
		return CompanionTarget{}, err
	}
	for _, comp := range comps {
		target, valErr := s.validateCompanionComputer(ctx, comp)
		if valErr == nil {
			return target, nil
		}
	}
	return CompanionTarget{}, ErrNoCompanionAvailable
}

func (s *Service) validateCompanionComputer(ctx context.Context, comp computersstore.Computer) (CompanionTarget, error) {
	if !isCompanionComputer(comp) {
		return CompanionTarget{}, fmt.Errorf("%w: computer %s has state=%q role=%q", ErrInvalidCompanion, comp.ID, comp.State, comp.Role)
	}

	target := CompanionTarget{
		ComputerID: comp.ID,
		Computer:   comp,
	}

	devID := ""
	if comp.DeviceID != nil {
		devID = strings.TrimSpace(*comp.DeviceID)
	}
	if devID != "" {
		if s.devices != nil {
			dev, err := s.devices.Get(ctx, devID)
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					return CompanionTarget{}, fmt.Errorf("%w: companion device %s not found", ErrInvalidCompanion, devID)
				}
				return CompanionTarget{}, err
			}
			if !strings.EqualFold(strings.TrimSpace(dev.Kind), devicesstore.DeviceKindCompanion) {
				return CompanionTarget{}, fmt.Errorf("%w: device %s has kind=%q, want companion", ErrInvalidCompanion, dev.ID, dev.Kind)
			}
			if dev.RevokedAt != nil {
				return CompanionTarget{}, fmt.Errorf("%w: companion device %s is revoked", ErrInvalidCompanion, dev.ID)
			}
			devCopy := dev
			target.DeviceID = dev.ID
			target.Device = &devCopy
		} else {
			target.DeviceID = devID
		}
		return target, nil
	}

	// If computer.device_id is not set yet, verify whether the account has at
	// least one unrevoked companion device when the Devices repository is wired.
	if s.devices != nil {
		devs, err := s.listCompanionDevices(ctx)
		if err != nil {
			return CompanionTarget{}, err
		}
		for i := range devs {
			if devs[i].RevokedAt == nil {
				devCopy := devs[i]
				target.DeviceID = devCopy.ID
				target.Device = &devCopy
				return target, nil
			}
		}
		// A companion computer without a linked device cannot accept failover
		// leases or key escrow.
		return CompanionTarget{}, fmt.Errorf("%w: companion computer %s has no linked companion device", ErrNoCompanionAvailable, comp.ID)
	}

	return target, nil
}

// SetBotPlacement validates req against the account's companions, updates
// bots.placement (and bots.computer_id + bots.version) transactionally, writes
// a fail-closed audit record, enqueues bot.placement.set, optionally pins the
// lease when switching to PlacementCompanion, and publishes config.changed.
func (s *Service) SetBotPlacement(ctx context.Context, req SetPlacementRequest) (SetPlacementResult, error) {
	if s == nil {
		return SetPlacementResult{}, fmt.Errorf("placement: service is nil: %w", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return SetPlacementResult{}, err
	}
	botID := strings.TrimSpace(req.BotID)
	if botID == "" {
		return SetPlacementResult{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	place, err := ParsePlacement(string(req.Placement))
	if err != nil {
		return SetPlacementResult{}, err
	}

	ctx, span := s.tracer.Start(ctx, "placement.set_bot_placement",
		trace.WithAttributes(
			attribute.String("placement", string(place)),
		),
	)
	defer span.End()

	botMu := s.lockForBot(acct, botID)
	botMu.Lock()
	defer botMu.Unlock()

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	fingerprint := placementRequestFingerprint(acct, botID, place, req.ComputerID, req.BaseVersion)
	var (
		entry   idemEntry
		resumed bool
	)
	if idemKey != "" {
		if existingEntry, ok, mismatch := s.lookupIdemEntry(acct, botID, idemKey, fingerprint); mismatch {
			span.SetStatus(codes.Error, "idempotency_conflict")
			s.logOutcome(ctx, acct, botID, "", "idempotency_conflict")
			return SetPlacementResult{}, fmt.Errorf("%w: idempotency key reused with different payload", ports.ErrConflict)
		} else if ok {
			if existingEntry.completed {
				res := existingEntry.result
				res.Replayed = true
				span.SetStatus(codes.Ok, "replayed")
				s.logOutcome(ctx, acct, botID, "", "replayed")
				return res, nil
			}
			// Resume unfinished post-DB side effects (Pin / Enqueue) from an
			// earlier attempt with the same Idempotency-Key + payload.
			entry = existingEntry
			resumed = true
		}
	}

	if resumed {
		// Re-load the persisted bot before executing any post-DB side effects
		// so a delayed retry with an old Idempotency-Key can never clobber a
		// newer placement mutation (for example, switching back to host).
		currentBot, getErr := s.bots.Get(ctx, botID)
		if getErr != nil {
			outcome := "bot_lookup_failed"
			if errors.Is(getErr, ports.ErrNotFound) {
				outcome = "bot_not_found"
			}
			span.RecordError(getErr)
			span.SetStatus(codes.Error, outcome)
			s.logOutcome(ctx, acct, botID, "", outcome)
			return SetPlacementResult{}, getErr
		}
		if currentBot.Version != entry.result.Bot.Version ||
			currentBot.Placement != entry.result.Bot.Placement ||
			derefStr(currentBot.ComputerID) != derefStr(entry.result.Bot.ComputerID) {
			entry.completed = true
			entry.pinned = true
			entry.enqueued = true
			s.storeIdemEntry(acct, botID, idemKey, entry)
			res := entry.result
			res.Replayed = true
			span.SetStatus(codes.Ok, "replayed_superseded")
			s.logOutcome(ctx, acct, botID, "", "replayed_superseded")
			return res, nil
		}
	} else {
		bot, err := s.bots.Get(ctx, botID)
		if err != nil {
			outcome := "bot_lookup_failed"
			if errors.Is(err, ports.ErrNotFound) {
				outcome = "bot_not_found"
			}
			span.RecordError(err)
			span.SetStatus(codes.Error, outcome)
			s.logOutcome(ctx, acct, botID, "", outcome)
			return SetPlacementResult{}, err
		}
		if req.BaseVersion != nil && bot.Version != *req.BaseVersion {
			span.SetStatus(codes.Error, "version_conflict")
			s.logOutcome(ctx, acct, botID, "", "version_conflict")
			return SetPlacementResult{}, fmt.Errorf("%w: expected version %d, current version %d", ports.ErrConflict, *req.BaseVersion, bot.Version)
		}

		var (
			companionTarget *CompanionTarget
			resolvedCompID  *string
		)
		existingCompID := ""
		if bot.ComputerID != nil {
			existingCompID = strings.TrimSpace(*bot.ComputerID)
		}

		if place.RequiresCompanion() {
			requestedCompID := ""
			if req.ComputerID != nil {
				requestedCompID = strings.TrimSpace(*req.ComputerID)
			}
			target, valErr := s.ValidateCompanion(ctx, requestedCompID, existingCompID)
			if valErr != nil {
				span.RecordError(valErr)
				span.SetStatus(codes.Error, "companion_validation_failed")
				s.logOutcome(ctx, acct, botID, "", "companion_validation_failed")
				return SetPlacementResult{}, valErr
			}
			companionTarget = &target
			cid := target.ComputerID
			resolvedCompID = &cid
		} else {
			// PlacementHost does not require a companion. If computer_id is
			// supplied, validate account ownership and non-gone state; if supplied
			// as empty string, detach computer_id.
			if req.ComputerID != nil {
				trimmed := strings.TrimSpace(*req.ComputerID)
				if trimmed == "" {
					resolvedCompID = nil
				} else {
					comp, cErr := s.computers.Get(ctx, trimmed)
					if cErr != nil {
						span.RecordError(cErr)
						span.SetStatus(codes.Error, "computer_lookup_failed")
						s.logOutcome(ctx, acct, botID, "", "computer_lookup_failed")
						return SetPlacementResult{}, cErr
					}
					if strings.EqualFold(strings.TrimSpace(comp.State), "gone") {
						err := fmt.Errorf("%w: computer %s is gone", ErrInvalidCompanion, comp.ID)
						span.RecordError(err)
						span.SetStatus(codes.Error, "computer_gone")
						s.logOutcome(ctx, acct, botID, "", "computer_gone")
						return SetPlacementResult{}, err
					}
					cid := comp.ID
					resolvedCompID = &cid
				}
			} else {
				resolvedCompID = bot.ComputerID
			}
		}

		prevPlace := Placement(strings.ToLower(strings.TrimSpace(bot.Placement)))
		prevVersion := bot.Version
		updated := bot
		updated.Placement = string(place)
		updated.ComputerID = resolvedCompID
		updated.Version = prevVersion + 1

		auditEntry := AuditEntry{
			Actor:   req.Actor,
			BotID:   bot.ID,
			Action:  "bot.set_placement",
			Kind:    "account_setting",
			Target:  string(place),
			Outcome: "allow",
		}

		// Re-verify persisted bot version right before writing the immutable
		// audit row (outside s.runInTx so AuditChainRecorder never opens a
		// nested transaction while s.runInTx holds a DB connection).
		fresh, gErr := s.bots.Get(ctx, botID)
		if gErr != nil {
			outcome := "bot_lookup_failed"
			if errors.Is(gErr, ports.ErrNotFound) {
				outcome = "bot_not_found"
			}
			span.RecordError(gErr)
			span.SetStatus(codes.Error, outcome)
			s.logOutcome(ctx, acct, botID, "", outcome)
			return SetPlacementResult{}, gErr
		}
		if fresh.Version != prevVersion {
			span.SetStatus(codes.Error, "version_conflict")
			s.logOutcome(ctx, acct, botID, "", "version_conflict")
			return SetPlacementResult{}, fmt.Errorf("%w: expected version %d, current version %d", ports.ErrConflict, prevVersion, fresh.Version)
		}
		if s.audit != nil {
			if auditErr := s.audit.Record(ctx, auditEntry); auditErr != nil {
				span.RecordError(auditErr)
				span.SetStatus(codes.Error, "audit_failed")
				s.logOutcome(ctx, acct, botID, "", "audit_failed")
				return SetPlacementResult{}, fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
			}
		}

		err = s.runInTx(ctx, func(txCtx context.Context) error {
			if s.versionedBot != nil {
				return s.versionedBot.PutIfVersion(txCtx, updated, prevVersion)
			}
			return s.bots.Put(txCtx, updated)
		})
		if err != nil {
			outcome := "persist_failed"
			if errors.Is(err, ports.ErrConflict) {
				outcome = "version_conflict"
			}
			span.RecordError(err)
			span.SetStatus(codes.Error, outcome)
			s.logOutcome(ctx, acct, botID, "", outcome)
			return SetPlacementResult{}, err
		}

		entry = idemEntry{
			fingerprint: fingerprint,
			completed:   false,
			prevVersion: prevVersion,
			result: SetPlacementResult{
				Bot:           updated,
				PreviousPlace: prevPlace,
				Placement:     place,
				Companion:     companionTarget,
			},
		}
		if idemKey != "" {
			s.storeIdemEntry(acct, botID, idemKey, entry)
		}
	}

	// Step 1 (post-DB): Pin writer lease FIRST when switching to PlacementCompanion
	// so errors are never swallowed and subsequent command routing targets the
	// newly pinned companion device.
	if place == PlacementCompanion && s.leaseManager != nil && entry.result.Companion != nil && entry.result.Companion.DeviceID != "" && !entry.pinned {
		pinRes, pinErr := s.leaseManager.Pin(ctx, entry.result.Bot.ID, entry.result.Companion.DeviceID, lease.GrantOptions{
			ComputerID: entry.result.Companion.ComputerID,
		})
		if pinErr != nil {
			span.RecordError(pinErr)
			span.SetStatus(codes.Error, "lease_pin_failed")
			s.logOutcome(ctx, acct, botID, "", "lease_pin_failed")
			return SetPlacementResult{}, fmt.Errorf("placement: pin companion lease: %w", pinErr)
		}
		entry.pinned = true
		entry.result.LeaseTransition = &pinRes
		if idemKey != "" {
			s.storeIdemEntry(acct, botID, idemKey, entry)
		}
	}

	// Step 2 (post-DB): Enqueue ordered bot.placement.set command targeting only
	// an active, valid lease holder (or the active companion device).
	if s.commands != nil && !entry.enqueued {
		targetDeviceID := s.resolveCommandTargetDevice(ctx, entry.result.Bot.ID, place, entry.result.Companion)
		if targetDeviceID != "" {
			compIDStr := ""
			if entry.result.Bot.ComputerID != nil {
				compIDStr = *entry.result.Bot.ComputerID
			}
			payloadBytes, mErr := json.Marshal(SetPlacementCommandPayload{
				BotID:      entry.result.Bot.ID,
				Placement:  entry.result.Bot.Placement,
				ComputerID: compIDStr,
				Version:    entry.result.Bot.Version,
			})
			if mErr != nil {
				span.RecordError(mErr)
				span.SetStatus(codes.Error, "command_marshal_failed")
				return SetPlacementResult{}, fmt.Errorf("placement: marshal command payload: %w", mErr)
			}
			cmd, enqErr := s.commands.Enqueue(ctx, targetDeviceID, CommandTypeSetBotPlacement, payloadBytes)
			if enqErr != nil {
				span.RecordError(enqErr)
				span.SetStatus(codes.Error, "command_enqueue_failed")
				s.logOutcome(ctx, acct, botID, "", "command_enqueue_failed")
				return SetPlacementResult{}, fmt.Errorf("placement: enqueue %s: %w", CommandTypeSetBotPlacement, enqErr)
			}
			entry.result.Command = &cmd
		}
		entry.enqueued = true
	}

	if s.bus != nil {
		s.publishConfigChanged(ctx, acct, entry.result.Bot, entry.prevVersion)
	}

	entry.completed = true
	if idemKey != "" {
		s.storeIdemEntry(acct, botID, idemKey, entry)
	}

	span.SetStatus(codes.Ok, "placement_updated")
	s.logOutcome(ctx, acct, botID, "", "placement_updated")
	return entry.result, nil
}

// ResolveFailoverTarget verifies that botID allows failover (host_with_failover)
// and resolves its validated active companion computer and device.
func (s *Service) ResolveFailoverTarget(ctx context.Context, botID string) (botsstore.Bot, CompanionTarget, error) {
	if s == nil {
		return botsstore.Bot{}, CompanionTarget{}, fmt.Errorf("placement: service is nil: %w", ports.ErrInvalidInput)
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return botsstore.Bot{}, CompanionTarget{}, err
	}
	bot, err := s.bots.Get(ctx, strings.TrimSpace(botID))
	if err != nil {
		return botsstore.Bot{}, CompanionTarget{}, err
	}
	place, err := ParsePlacement(bot.Placement)
	if err != nil {
		return botsstore.Bot{}, CompanionTarget{}, err
	}
	if place == PlacementHost {
		return bot, CompanionTarget{}, ErrFailoverNotAllowed
	}
	fallbackComp := ""
	if bot.ComputerID != nil {
		fallbackComp = strings.TrimSpace(*bot.ComputerID)
	}
	target, err := s.ValidateCompanion(ctx, fallbackComp, "")
	if err != nil {
		return bot, CompanionTarget{}, err
	}
	return bot, target, nil
}

// RegisterAppliers registers the setBotPlacement command appliers on appliers.
func (s *Service) RegisterAppliers(appliers ports.Appliers) error {
	if s == nil {
		return fmt.Errorf("placement: service is nil: %w", ports.ErrInvalidInput)
	}
	if appliers == nil {
		return fmt.Errorf("placement: appliers registry is nil: %w", ports.ErrInvalidInput)
	}
	if err := appliers.Register(CommandTypeSetBotPlacement, s.ApplySetBotPlacement); err != nil {
		return err
	}
	if err := appliers.Register(CommandTypeSetBotPlacementAlias, s.ApplySetBotPlacement); err != nil {
		return err
	}
	return nil
}

// ApplySetBotPlacement implements ports.CommandApplier for `bot.placement.set`
// / `setBotPlacement` sync commands.
//
// Permanent validation/tenant errors return CommandResult{Rejected: true, Reason: ...}
// with nil error so command delivery marks them rejected rather than retrying
// forever; stale version replays succeed idempotently.
func (s *Service) ApplySetBotPlacement(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	if s == nil {
		return ports.CommandResult{}, fmt.Errorf("placement: service is nil: %w", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctxAcct, hasCtx := ports.AccountFromContext(ctx)
	cmdAcct := strings.TrimSpace(cmd.AccountID)
	if hasCtx && cmdAcct != "" && ctxAcct != cmdAcct {
		s.logOutcome(ctx, ctxAcct, "", "", "applier_account_mismatch")
		return ports.CommandResult{Rejected: true, Reason: "account_mismatch"}, nil
	}
	acct := cmdAcct
	if acct == "" {
		acct = ctxAcct
	}
	if acct == "" {
		return ports.CommandResult{Rejected: true, Reason: "missing_account_id"}, nil
	}
	acctCtx := ports.WithAccount(ctx, acct)

	var payload SetPlacementCommandPayload
	if err := json.Unmarshal(cmd.Payload, &payload); err != nil {
		s.logOutcome(acctCtx, acct, "", "", "applier_invalid_payload")
		return ports.CommandResult{Rejected: true, Reason: "invalid_payload"}, nil
	}
	botID := strings.TrimSpace(payload.BotID)
	if botID == "" {
		s.logOutcome(acctCtx, acct, "", "", "applier_missing_bot_id")
		return ports.CommandResult{Rejected: true, Reason: "missing_bot_id"}, nil
	}
	place, err := ParsePlacement(payload.Placement)
	if err != nil {
		s.logOutcome(acctCtx, acct, botID, "", "applier_invalid_placement")
		return ports.CommandResult{Rejected: true, Reason: "invalid_placement"}, nil
	}

	botMu := s.lockForBot(acct, botID)
	botMu.Lock()
	defer botMu.Unlock()

	existing, err := s.bots.Get(acctCtx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			s.logOutcome(acctCtx, acct, botID, "", "applier_bot_not_found")
			return ports.CommandResult{Rejected: true, Reason: "bot_not_found"}, nil
		}
		return ports.CommandResult{}, err
	}

	// Idempotent stale-version skip on command replay.
	if payload.Version > 0 && existing.Version >= payload.Version {
		data, _ := json.Marshal(map[string]any{
			"bot_id":      existing.ID,
			"placement":   existing.Placement,
			"computer_id": derefStr(existing.ComputerID),
			"version":     existing.Version,
			"skipped":     true,
		})
		s.logOutcome(acctCtx, acct, botID, "", "applier_stale_version_skipped")
		return ports.CommandResult{Rejected: false, Data: data}, nil
	}

	// Apply the cloud-authoritative state directly to local bot storage without
	// re-running cloud SetBotPlacement side effects (command enqueue / lease pin /
	// bus config.changed), preserving version jumps and clearing ComputerID when
	// payload.ComputerID is empty.
	updated := existing
	updated.Placement = string(place)
	trimmedComp := strings.TrimSpace(payload.ComputerID)
	if trimmedComp == "" {
		updated.ComputerID = nil
	} else {
		updated.ComputerID = &trimmedComp
	}
	if payload.Version > existing.Version {
		updated.Version = payload.Version
	} else {
		updated.Version = existing.Version + 1
	}

	if err := s.runInTx(acctCtx, func(txCtx context.Context) error {
		if s.versionedBot != nil {
			return s.versionedBot.PutIfVersion(txCtx, updated, existing.Version)
		}
		return s.bots.Put(txCtx, updated)
	}); err != nil {
		return ports.CommandResult{}, err
	}

	s.logOutcome(acctCtx, acct, botID, "", "applier_applied")
	data, _ := json.Marshal(map[string]any{
		"bot_id":      updated.ID,
		"placement":   updated.Placement,
		"computer_id": derefStr(updated.ComputerID),
		"version":     updated.Version,
	})
	return ports.CommandResult{Rejected: false, Data: data}, nil
}

// --- OpenAPI HTTP Handler for PUT /api/v1/bots/{botId}/placement ---

// HandlerConfig configures the cloud HTTP handler for setBotPlacement.
type HandlerConfig struct {
	Service  *Service
	Enforcer Authorizer
	Logger   *slog.Logger
}

// Handler serves PUT /api/v1/bots/{botId}/placement using generated OpenAPI
// types (api/gen) and Casbin authorization (bot:write).
type Handler struct {
	service  *Service
	enforcer Authorizer
	logger   *slog.Logger
}

// NewHandler constructs a placement HTTP Handler.
func NewHandler(cfg HandlerConfig) (*Handler, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("placement: handler requires service: %w", ports.ErrInvalidInput)
	}
	return &Handler{
		service:  cfg.Service,
		enforcer: cfg.Enforcer,
		logger:   resolveLogger(cfg.Logger, nil),
	}, nil
}

// ServeSetBotPlacement implements PUT /api/v1/bots/{botId}/placement
// (OpenAPI operationId: setBotPlacement).
func (h *Handler) ServeSetBotPlacement(w http.ResponseWriter, r *http.Request, botId string, params gen.SetBotPlacementParams) {
	ctx := r.Context()
	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	acctID, err := ports.RequireAccount(ctx)
	if err != nil {
		if hasPrincipal && strings.TrimSpace(principal.AccountID) != "" {
			acctID = strings.TrimSpace(principal.AccountID)
			ctx = ports.WithAccount(ctx, acctID)
		} else {
			httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			return
		}
	}
	if !hasPrincipal {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return
	}
	if h.enforcer == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errEnforcerUnavailable)
		return
	}
	allowed, enfErr := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), authzObjBot, authzActWrite)
	if enfErr != nil {
		httpx.FromError(w, r, enfErr)
		return
	}
	if !allowed {
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return
	}

	var body gen.SetBotPlacementJSONRequestBody
	limited := io.LimitReader(r.Body, maxPlacementBodyBytes+1)
	rawBytes, readErr := io.ReadAll(limited)
	if readErr != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return
	}
	if len(rawBytes) > maxPlacementBodyBytes {
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodeInvalidRequest, errors.New("request body too large"))
		return
	}
	dec := json.NewDecoder(bytes.NewReader(rawBytes))
	dec.UseNumber()
	if decErr := dec.Decode(&body); decErr != nil || body == nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}

	rawPlace, exists := body["placement"]
	placeStr, okStr := rawPlace.(string)
	if !exists || !okStr || strings.TrimSpace(placeStr) == "" {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/placement", Message: "placement is required"})
		return
	}
	place, parseErr := ParsePlacement(placeStr)
	if parseErr != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/placement", Message: "placement must be one of host, companion, host_with_failover"})
		return
	}

	var compIDPtr *string
	if rawComp, hasComp := body["computer_id"]; hasComp {
		if rawComp == nil {
			empty := ""
			compIDPtr = &empty
		} else if compStr, ok := rawComp.(string); ok {
			trimmed := strings.TrimSpace(compStr)
			compIDPtr = &trimmed
		} else {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/computer_id", Message: "computer_id must be a string"})
			return
		}
	}

	var baseVersionPtr *int64
	if rawVer, hasVer := body["version"]; hasVer && rawVer != nil {
		switch v := rawVer.(type) {
		case json.Number:
			n, convErr := v.Int64()
			if convErr != nil || n < 1 {
				httpx.FromError(w, r, &httpx.FieldError{Field: "/version", Message: "version must be a positive integer"})
				return
			}
			baseVersionPtr = &n
		case float64:
			n := int64(v)
			if float64(n) != v || n < 1 {
				httpx.FromError(w, r, &httpx.FieldError{Field: "/version", Message: "version must be a positive integer"})
				return
			}
			baseVersionPtr = &n
		default:
			httpx.FromError(w, r, &httpx.FieldError{Field: "/version", Message: "version must be a positive integer"})
			return
		}
	}

	idemKey := ""
	if params.IdempotencyKey != nil {
		idemKey = strings.TrimSpace(*params.IdempotencyKey)
	} else {
		idemKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}

	res, err := h.service.SetBotPlacement(ctx, SetPlacementRequest{
		BotID:          strings.TrimSpace(botId),
		Placement:      place,
		ComputerID:     compIDPtr,
		BaseVersion:    baseVersionPtr,
		Actor:          strings.TrimSpace(principal.Subject),
		IdempotencyKey: idemKey,
	})
	if err != nil {
		switch {
		case errors.Is(err, ports.ErrNotFound):
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
		case errors.Is(err, ports.ErrConflict):
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
		case errors.Is(err, ErrNoCompanionAvailable):
			httpx.FromError(w, r, &httpx.FieldError{Field: "/placement", Message: "account has no active companion for this placement"})
		case errors.Is(err, ErrInvalidCompanion):
			httpx.FromError(w, r, &httpx.FieldError{Field: "/computer_id", Message: "specified computer is not an active companion"})
		case errors.Is(err, ports.ErrInvalidInput):
			httpx.FromError(w, r, &httpx.FieldError{Field: "/placement", Message: err.Error()})
		case errors.Is(err, ErrAuditUnavailable):
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
		default:
			httpx.FromError(w, r, err)
		}
		return
	}

	ver := buildinfo.FullVersion()
	resp := gen.SetBotPlacement200JSONResponse{
		Body: botModelToGen(res.Bot),
		Headers: gen.SetBotPlacement200ResponseHeaders{
			XHugoVersion: &ver,
		},
	}
	if writeErr := resp.VisitSetBotPlacementResponse(w); writeErr != nil {
		httpx.FromError(w, r, writeErr)
	}
}

type placementServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so setBotPlacement is served by h while all
// other OpenAPI operations delegate to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newPlacementServer(base, h, nil)
	s.resolve()
	return s
}

func newPlacementServer(base gen.ServerInterface, h *Handler, a *app.App) *placementServer {
	if prev, ok := base.(*placementServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &placementServer{handler: h, base: base, app: a}
}

func (s *placementServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *placementServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *placementServer) SetBotPlacement(w http.ResponseWriter, r *http.Request, botId string, params gen.SetBotPlacementParams) {
	s.handler.ServeSetBotPlacement(w, r, botId, params)
}

var errBusUnavailable = errors.New("placement: app bus unavailable")

// dynamicAppBus delegates ports.Bus operations lazily to app.App.Bus so
// WireApp registrations (which run inside app.New before a.Bus may be assigned)
// always observe a bus installed later.
type dynamicAppBus struct {
	app *app.App
}

func (d *dynamicAppBus) current() ports.Bus {
	if d == nil || d.app == nil {
		return nil
	}
	return d.app.Bus
}

func (d *dynamicAppBus) Publish(ctx context.Context, topic string, payload []byte) error {
	b := d.current()
	if b == nil {
		return nil
	}
	return b.Publish(ctx, topic, payload)
}

func (d *dynamicAppBus) Subscribe(ctx context.Context, topic string) (ports.Subscription, error) {
	b := d.current()
	if b == nil {
		return nil, errBusUnavailable
	}
	return b.Subscribe(ctx, topic)
}

type dynamicAppAuthorizer struct {
	app *app.App
}

func (d *dynamicAppAuthorizer) Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error) {
	if d == nil || d.app == nil {
		return false, errEnforcerUnavailable
	}
	if d.app.Enforcer != nil {
		return d.app.Enforcer.Enforce(ctx, sub, dom, obj, act)
	}
	if d.app.Repos != nil {
		if rawEnf, ok := d.app.Repos.Lookup("authz.enforcer"); ok {
			if enf, ok := rawEnf.(Authorizer); ok && enf != nil {
				return enf.Enforce(ctx, sub, dom, obj, act)
			}
		}
	}
	return false, errEnforcerUnavailable
}

// WireApp wires placement.Service, placement.EscrowService, placement.InterruptedHandler,
// and the cloud PUT /api/v1/bots/{botId}/placement OpenAPI handler onto
// hugo-cloud's composition root (cmd/hugo-cloud/wire.go). Reuses core.store's
// lazy *gorm.DB handle without eager startup database pings.
func WireApp(a *app.App) {
	if a == nil || (!a.Config.Role.UsesPostgres() && a.Config.Role != app.RoleHub) || a.Repos == nil {
		return
	}

	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	coreStore, ok := rawCore.(*corestore.Store)
	if !ok || coreStore == nil || coreStore.DB() == nil {
		return
	}

	botsDialect := botsstore.DialectPostgres
	compDialect := computersstore.DialectPostgres
	devDialect := devicesstore.DialectPostgres
	rtnDialect := routinesstore.DialectPostgres
	if coreStore.Dialect() == corestore.DialectSQLite {
		botsDialect = botsstore.DialectSQLite
		compDialect = computersstore.DialectSQLite
		devDialect = devicesstore.DialectSQLite
		rtnDialect = routinesstore.DialectSQLite
	}

	botStore, err := botsstore.New(coreStore.DB(), botsDialect, botsstore.WithClock(a.Clock), botsstore.WithLogger(a.Logger))
	if err != nil {
		return
	}
	var compStore *computersstore.Store
	if existing, hasComp := a.Repos.Lookup("computers.store"); hasComp {
		compStore, _ = existing.(*computersstore.Store)
	}
	if compStore == nil {
		compStore, err = computersstore.NewStore(coreStore.DB(), compDialect, computersstore.WithLogger(a.Logger))
		if err != nil {
			return
		}
	}
	devStore, err := devicesstore.NewStore(coreStore.DB(), devDialect, devicesstore.WithClock(a.Clock), devicesstore.WithLogger(a.Logger))
	if err != nil {
		return
	}

	var appStore *approvalsstore.Store
	if existing, hasApp := a.Repos.Lookup("approvals.store"); hasApp {
		appStore, _ = existing.(*approvalsstore.Store)
	}
	if appStore == nil {
		appStore, _ = approvalsstore.OpenGORM(coreStore.DB(), approvalsstore.WithClock(a.Clock), approvalsstore.WithLogger(a.Logger))
	}

	rtnStore, _ := routinesstore.NewFromGORM(rtnDialect, coreStore.DB(), routinesstore.WithLogger(a.Logger))

	commands := a.Commands
	if commands == nil {
		commands = lease.NewCommandAdapter(devStore.Commands)
	}

	var auditRec AuditRecorder
	if appStore != nil {
		auditRec = NewAuditChainRecorder(appStore.AuditChain())
	}

	lazyBus := &dynamicAppBus{app: a}

	leaseMgr, _ := lease.NewManager(lease.Config{
		Repo:      devStore.BotLeases,
		Tx:        devStore.Tx,
		Commands:  commands,
		Devices:   devStore.Devices,
		Bus:       lazyBus,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
	})

	svc, err := NewService(ServiceConfig{
		Bots:         botStore.Bots(),
		Computers:    compStore.Computers(),
		Devices:      devStore.Devices,
		Leases:       devStore.BotLeases,
		LeaseManager: leaseMgr,
		Commands:     commands,
		Tx:           botStore,
		Bus:          lazyBus,
		Audit:        auditRec,
		Clock:        a.Clock,
		Telemetry:    a.Telemetry,
		Logger:       a.Logger,
	})
	if err != nil {
		return
	}
	a.Repos.Register(RepoNameService, svc)

	escrowSvc, err := NewEscrowService(EscrowConfig{
		Escrows:   compStore.KeyEscrows(),
		Devices:   devStore.Devices,
		Tx:        compStore,
		Audit:     auditRec,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
	})
	if err == nil {
		a.Repos.Register(RepoNameEscrow, escrowSvc)
	}

	if appStore != nil {
		var (
			rtnRepo     ports.RoutineRepo[routinesstore.Routine]
			rtnRunsRepo ports.RoutineRunRepo[routinesstore.RoutineRun]
			fireClaimer ports.FireClaimer[routinesstore.RoutineRun]
		)
		if rtnStore != nil {
			rtnRepo = rtnStore.Routines()
			rtnRunsRepo = rtnStore.Runs()
			fireClaimer = rtnStore.Runs()
		}
		intHandler, intErr := NewInterruptedHandler(InterruptedConfig{
			Bots:        botStore.Bots(),
			Runs:        botStore.Runs(),
			Routines:    rtnRepo,
			RoutineRuns: rtnRunsRepo,
			FireClaimer: fireClaimer,
			Approvals:   appStore.Approvals(),
			Leases:      devStore.BotLeases,
			Commands:    commands,
			Escrow:      escrowSvc,
			Bus:         lazyBus,
			Tx:          botStore,
			Clock:       a.Clock,
			Telemetry:   a.Telemetry,
			Logger:      a.Logger,
		})
		if intErr == nil {
			a.Repos.Register(RepoNameInterrupted, intHandler)
			if a.Config.Role == app.RoleHub || a.Config.Role == app.RoleWorker {
				a.AddRoleRunner(a.Config.Role, intHandler.RunBusSubscriber)
			}
		}
	}

	if a.Config.Role != app.RoleAPI {
		return
	}

	handler, err := NewHandler(HandlerConfig{
		Service:  svc,
		Enforcer: &dynamicAppAuthorizer{app: a},
		Logger:   a.Logger,
	})
	if err != nil {
		return
	}
	srv := newPlacementServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// --- Internal helpers ---

func isCompanionComputer(c computersstore.Computer) bool {
	if strings.EqualFold(strings.TrimSpace(c.State), "gone") {
		return false
	}
	role := strings.ToLower(strings.TrimSpace(c.Role))
	return role == "companion" || strings.Contains(role, "companion")
}

func (s *Service) listAllComputers(ctx context.Context) ([]computersstore.Computer, error) {
	var all []computersstore.Computer
	cursor := ""
	for {
		page, err := s.computers.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *Service) listCompanionDevices(ctx context.Context) ([]devicesstore.Device, error) {
	var all []devicesstore.Device
	cursor := ""
	for {
		page, err := s.devices.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"kind": devicesstore.DeviceKindCompanion},
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return all, nil
}

func (s *Service) resolveCommandTargetDevice(ctx context.Context, botID string, place Placement, comp *CompanionTarget) string {
	// On PlacementCompanion, route directly to the validated active companion
	// device (after Pin has transferred the lease).
	if place == PlacementCompanion && comp != nil && strings.TrimSpace(comp.DeviceID) != "" {
		return strings.TrimSpace(comp.DeviceID)
	}
	if s.leases != nil {
		if l, err := s.leases.Get(ctx, botID); err == nil {
			devID := strings.TrimSpace(l.DeviceID)
			if devID != "" && s.isLeaseActive(ctx, l) {
				return devID
			}
		}
	}
	if comp != nil && strings.TrimSpace(comp.DeviceID) != "" {
		return strings.TrimSpace(comp.DeviceID)
	}
	return ""
}

func (s *Service) isLeaseActive(ctx context.Context, l devicesstore.BotLease) bool {
	if l.ExpiresAt.IsZero() {
		return false
	}
	// lease.Manager.Release marks released leases with ExpiresAt at Unix epoch
	// (1970-01-01T00:00:00Z). Both released and expired leases have ExpiresAt <= now.
	releasedEpoch := time.Unix(0, 0).UTC()
	if l.ExpiresAt.UTC().Equal(releasedEpoch) {
		return false
	}
	now := s.clock.Now().UTC()
	if !l.ExpiresAt.UTC().After(now) {
		return false
	}
	if s.devices != nil {
		dev, err := s.devices.Get(ctx, strings.TrimSpace(l.DeviceID))
		if err != nil || dev.RevokedAt != nil {
			return false
		}
	}
	return true
}

func (s *Service) lockForBot(acct, botID string) *sync.Mutex {
	key := acct + "\x00" + botID
	s.botLocksMu.Lock()
	defer s.botLocksMu.Unlock()
	mu, ok := s.botLocks[key]
	if !ok {
		mu = &sync.Mutex{}
		s.botLocks[key] = mu
	}
	return mu
}

func (s *Service) runInTx(ctx context.Context, fn func(txCtx context.Context) error) error {
	if s.tx != nil {
		return s.tx.InTx(ctx, fn)
	}
	return fn(ctx)
}

func (s *Service) publishConfigChanged(ctx context.Context, acct string, bot botsstore.Bot, baseVersion int64) {
	now := s.clock.Now().UTC()
	env := gen.EventEnvelope{
		Type:      string(gen.EventTypeConfigChanged),
		AccountID: acct,
		DeviceID:  "cloud",
		Seq:       s.eventSeq.Add(1),
		Fence:     0,
		At:        now,
		BotID:     bot.ID,
	}
	ev := gen.ConfigChangedEvent{
		ObjectType:  "bot",
		ID:          bot.ID,
		Version:     bot.Version,
		BaseVersion: baseVersion,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return
	}
	_ = s.bus.Publish(ctx, string(gen.EventTypeConfigChanged), payload)
}

func (s *Service) lookupIdemEntry(acct, botID, key, fingerprint string) (idemEntry, bool, bool) {
	k := acct + "\x00" + botID + "\x00" + key
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	ent, ok := s.idemMap[k]
	if !ok {
		return idemEntry{}, false, false
	}
	if ent.fingerprint != fingerprint {
		return idemEntry{}, false, true
	}
	return ent, true, false
}

func (s *Service) storeIdemEntry(acct, botID, key string, entry idemEntry) {
	k := acct + "\x00" + botID + "\x00" + key
	s.idemMu.Lock()
	defer s.idemMu.Unlock()
	if _, exists := s.idemMap[k]; !exists {
		if len(s.idemKeys) >= defaultMaxIdemEntries {
			evict := s.idemKeys[0]
			s.idemKeys = s.idemKeys[1:]
			delete(s.idemMap, evict)
		}
		s.idemKeys = append(s.idemKeys, k)
	}
	s.idemMap[k] = entry
}

func placementRequestFingerprint(acct, botID string, place Placement, compID *string, baseVer *int64) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(h, "%s|%s|%s|", acct, botID, place)
	if compID != nil {
		_, _ = fmt.Fprintf(h, "c=%s|", strings.TrimSpace(*compID))
	} else {
		_, _ = fmt.Fprint(h, "c=<nil>|")
	}
	if baseVer != nil {
		_, _ = fmt.Fprintf(h, "v=%d", *baseVer)
	} else {
		_, _ = fmt.Fprint(h, "v=<nil>")
	}
	return hex.EncodeToString(h.Sum(nil))
}

func botModelToGen(b botsstore.Bot) gen.Bot {
	id := b.ID
	name := b.Name
	instr := b.Instructions
	place := b.Placement
	mode := b.ApprovalMode
	memOn := b.MemoryOn
	ver := b.Version
	created := b.CreatedAt
	var modelsAny any
	if len(b.Models) > 0 {
		_ = json.Unmarshal(b.Models, &modelsAny)
	}
	return gen.Bot{
		Id:           &id,
		Name:         &name,
		Avatar:       cloneStrPtr(b.Avatar),
		Instructions: &instr,
		Models:       modelsAny,
		ComputerId:   cloneStrPtr(b.ComputerID),
		Placement:    &place,
		ApprovalMode: &mode,
		MemoryOn:     &memOn,
		Version:      &ver,
		DeletedAt:    b.DeletedAt,
		CreatedAt:    &created,
	}
}

func (s *Service) logOutcome(ctx context.Context, acct, botID, runID, outcome string) {
	if s == nil || s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
}

func resolveTracer(explicit trace.Tracer, prov *telemetry.Providers) trace.Tracer {
	if explicit != nil {
		return explicit
	}
	if prov != nil && prov.TracerProvider != nil {
		return prov.TracerProvider.Tracer(telemetry.InstrumentationName)
	}
	return nooptrace.NewTracerProvider().Tracer(telemetry.InstrumentationName)
}

func resolveLogger(explicit *slog.Logger, prov *telemetry.Providers) *slog.Logger {
	if explicit != nil {
		return explicit
	}
	if prov != nil && prov.Logger != nil {
		return prov.Logger
	}
	return slog.Default()
}

func optionalStrPtr(s string) *string {
	t := strings.TrimSpace(s)
	if t == "" {
		return nil
	}
	return &t
}

func cloneStrPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
