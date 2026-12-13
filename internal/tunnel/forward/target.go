package forward

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Placement constants matching db/migrations/0003_bots.sql and DESIGN.md §9.
const (
	PlacementHost             = "host"
	PlacementLocal            = "local"
	PlacementCompanion        = "companion"
	PlacementHostWithFailover = "host_with_failover"
)

// TargetSource explains how a target device was selected for a bot.
type TargetSource string

const (
	TargetSourceLease         TargetSource = "lease"
	TargetSourceExpiredLease  TargetSource = "expired_lease"
	TargetSourceCompanion     TargetSource = "companion"
	TargetSourceHostDevice    TargetSource = "host_device"
	TargetSourceFailoverLease TargetSource = "failover_lease"
)

// Target is the resolved destination device for a bot request.
// When Resolve returns ports.ErrBotOffline, Target may still carry a known
// non-revoked DeviceID (for example from an expired lease, companion binding,
// or sole offline host device) so callers can populate OfflineContext.DeviceID
// for per-device QueueHook command queuing.
type Target struct {
	AccountID   string
	BotID       string
	DeviceID    string
	Placement   string
	Fence       int64
	LeaseActive bool
	Source      TargetSource
}

// OnlineChecker reports whether a device currently holds an active tunnel
// session (locally or in the cross-replica routing registry).
type OnlineChecker interface {
	IsOnline(ctx context.Context, accountID, deviceID string) bool
}

// OnlineCheckerFunc adapts a function to OnlineChecker.
type OnlineCheckerFunc func(ctx context.Context, accountID, deviceID string) bool

// IsOnline calls f(ctx, accountID, deviceID).
func (f OnlineCheckerFunc) IsOnline(ctx context.Context, accountID, deviceID string) bool {
	if f == nil {
		return false
	}
	return f(ctx, accountID, deviceID)
}

// TargetResolverConfig configures a TargetResolver. All data access goes
// through pkg/ports interfaces so unit tests can inject fakes.
type TargetResolverConfig struct {
	Bots      ports.BotRepo[bots.Bot]
	Leases    ports.BotLeaseRepo[devices.BotLease]
	Computers ports.ComputerRepo[computers.Computer]
	Devices   ports.DeviceRepo[devices.Device]
	Online    OnlineChecker
	Clock     ports.Clock
}

// TargetResolver resolves the destination device for a bot from its placement
// setting, current active HA lease, companion computer link, and device state.
// Every lookup is strictly tenant-scoped via ports.RequireAccount(ctx).
type TargetResolver struct {
	bots      ports.BotRepo[bots.Bot]
	leases    ports.BotLeaseRepo[devices.BotLease]
	computers ports.ComputerRepo[computers.Computer]
	devices   ports.DeviceRepo[devices.Device]
	online    OnlineChecker
	clock     ports.Clock
}

// NewTargetResolver constructs a TargetResolver from pkg/ports repositories.
func NewTargetResolver(cfg TargetResolverConfig) (*TargetResolver, error) {
	if cfg.Bots == nil {
		return nil, fmt.Errorf("%w: target resolver requires Bots repository", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &TargetResolver{
		bots:      cfg.Bots,
		leases:    cfg.Leases,
		computers: cfg.Computers,
		devices:   cfg.Devices,
		online:    cfg.Online,
		clock:     clk,
	}, nil
}

// Resolve returns the target device for botID within the authenticated tenant
// context.
//
// Errors returned:
//   - ports.ErrMissingAccount if ctx has no tenant account.
//   - ports.ErrInvalidInput if botID is empty or placement is unrecognized.
//   - ports.ErrNotFound if botID does not exist in the tenant (or is deleted).
//   - ports.ErrBotOffline if the bot has no active online target device. When
//     the bot has a pinned/last-known eligible device (expired lease, bound
//     companion device, or offline sole host device), Target.DeviceID is
//     preserved alongside ports.ErrBotOffline so queueable routes can enqueue
//     commands to that device without ever misrouting to an unrelated device.
func (r *TargetResolver) Resolve(ctx context.Context, botID string) (Target, error) {
	if r == nil || r.bots == nil {
		return Target{}, fmt.Errorf("%w: target resolver unavailable", ports.ErrBotOffline)
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Target{}, err
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return Target{}, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	bot, err := r.bots.Get(ctx, botID)
	if err != nil {
		return Target{}, err
	}
	if bot.AccountID != "" && bot.AccountID != accountID {
		return Target{}, ports.ErrNotFound
	}
	if bot.DeletedAt != nil {
		return Target{}, ports.ErrNotFound
	}

	placement, err := normalizePlacement(bot.Placement)
	if err != nil {
		return Target{}, err
	}

	switch placement {
	case PlacementCompanion:
		return r.resolveCompanion(ctx, accountID, bot, placement)
	case PlacementHost:
		return r.resolveHost(ctx, accountID, bot, placement)
	case PlacementHostWithFailover:
		return r.resolveHostWithFailover(ctx, accountID, bot, placement)
	default:
		return Target{}, fmt.Errorf("%w: unsupported placement %q", ports.ErrInvalidInput, bot.Placement)
	}
}

type leaseState struct {
	lease    devices.BotLease
	dev      devices.Device
	exists   bool
	eligible bool
	active   bool
}

func (r *TargetResolver) resolveCompanion(ctx context.Context, accountID string, bot bots.Bot, placement string) (Target, error) {
	compDevID, compFound, err := r.companionDeviceID(ctx, accountID, bot)
	if err != nil {
		return Target{}, err
	}

	ls, err := r.inspectLease(ctx, accountID, bot.ID)
	if err != nil {
		return Target{}, err
	}
	if ls.active {
		// Accept the active lease when it matches the bound companion device,
		// or when no computer link is populated and the lease holder is a companion
		// (or device metadata is not injected).
		matchesCompanion := (compFound && ls.lease.DeviceID == compDevID) ||
			(!compFound && (r.devices == nil || ls.dev.Kind == devices.DeviceKindCompanion))
		if matchesCompanion {
			return Target{
				AccountID:   accountID,
				BotID:       bot.ID,
				DeviceID:    ls.lease.DeviceID,
				Placement:   placement,
				Fence:       ls.lease.Fence,
				LeaseActive: true,
				Source:      TargetSourceLease,
			}, nil
		}
	}

	if compFound {
		target := Target{
			AccountID: accountID,
			BotID:     bot.ID,
			DeviceID:  compDevID,
			Placement: placement,
			Source:    TargetSourceCompanion,
		}
		if r.online != nil && !r.online.IsOnline(ctx, accountID, compDevID) {
			return target, fmt.Errorf("%w: companion device %s is offline", ports.ErrBotOffline, compDevID)
		}
		return target, nil
	}

	// Preserve last-held companion device ID from expired lease for queuing.
	if ls.exists && ls.eligible && (r.devices == nil || ls.dev.Kind == devices.DeviceKindCompanion) {
		return Target{
			AccountID:   accountID,
			BotID:       bot.ID,
			DeviceID:    ls.lease.DeviceID,
			Placement:   placement,
			Fence:       ls.lease.Fence,
			LeaseActive: false,
			Source:      TargetSourceExpiredLease,
		}, fmt.Errorf("%w: companion bot %s lease expired on device %s", ports.ErrBotOffline, bot.ID, ls.lease.DeviceID)
	}

	return Target{}, fmt.Errorf("%w: companion bot %s has no active companion device", ports.ErrBotOffline, bot.ID)
}

func (r *TargetResolver) resolveHost(ctx context.Context, accountID string, bot bots.Bot, placement string) (Target, error) {
	ls, err := r.inspectLease(ctx, accountID, bot.ID)
	if err != nil {
		return Target{}, err
	}
	if ls.active {
		// Host-only bots must never be routed to a companion device.
		if r.devices == nil || ls.dev.Kind != devices.DeviceKindCompanion {
			return Target{
				AccountID:   accountID,
				BotID:       bot.ID,
				DeviceID:    ls.lease.DeviceID,
				Placement:   placement,
				Fence:       ls.lease.Fence,
				LeaseActive: true,
				Source:      TargetSourceLease,
			}, nil
		}
	}

	// When a lease record already binds this bot to a device, never misroute it
	// to an unrelated host device in a multi-device account. Preserve the last
	// eligible non-companion DeviceID alongside ErrBotOffline so QueueHook can
	// enqueue commands to the bot's pinned device.
	if ls.exists {
		if ls.eligible && (r.devices == nil || ls.dev.Kind != devices.DeviceKindCompanion) {
			return Target{
				AccountID:   accountID,
				BotID:       bot.ID,
				DeviceID:    ls.lease.DeviceID,
				Placement:   placement,
				Fence:       ls.lease.Fence,
				LeaseActive: false,
				Source:      TargetSourceExpiredLease,
			}, fmt.Errorf("%w: host bot %s lease expired on device %s", ports.ErrBotOffline, bot.ID, ls.lease.DeviceID)
		}
		return Target{}, fmt.Errorf("%w: host bot %s lease device is ineligible", ports.ErrBotOffline, bot.ID)
	}

	// No lease exists yet: only fall back to sole-device account resolution when
	// the account has exactly one non-revoked host device and the bot has no
	// conflicting computer binding.
	if bot.ComputerID != nil && strings.TrimSpace(*bot.ComputerID) != "" {
		return Target{}, fmt.Errorf("%w: host bot %s has conflicting computer binding and no active lease", ports.ErrBotOffline, bot.ID)
	}

	soleDevID, found, err := r.soleHostDeviceID(ctx, accountID)
	if err != nil {
		return Target{}, err
	}
	if found {
		target := Target{
			AccountID: accountID,
			BotID:     bot.ID,
			DeviceID:  soleDevID,
			Placement: placement,
			Source:    TargetSourceHostDevice,
		}
		if r.online != nil && !r.online.IsOnline(ctx, accountID, soleDevID) {
			return target, fmt.Errorf("%w: host bot %s sole host device %s is offline", ports.ErrBotOffline, bot.ID, soleDevID)
		}
		return target, nil
	}

	return Target{}, fmt.Errorf("%w: host bot %s has no active lease or sole host device", ports.ErrBotOffline, bot.ID)
}

func (r *TargetResolver) resolveHostWithFailover(ctx context.Context, accountID string, bot bots.Bot, placement string) (Target, error) {
	// Per DESIGN.md §9, one active lease per bot is authoritative for
	// host_with_failover: whichever eligible device (host or companion after
	// failover) holds the valid unexpired lease receives traffic.
	ls, err := r.inspectLease(ctx, accountID, bot.ID)
	if err != nil {
		return Target{}, err
	}
	if ls.active {
		source := TargetSourceLease
		if r.devices != nil && ls.dev.Kind == devices.DeviceKindCompanion {
			source = TargetSourceFailoverLease
		}
		return Target{
			AccountID:   accountID,
			BotID:       bot.ID,
			DeviceID:    ls.lease.DeviceID,
			Placement:   placement,
			Fence:       ls.lease.Fence,
			LeaseActive: true,
			Source:      source,
		}, nil
	}

	compDevID, compFound, err := r.companionDeviceID(ctx, accountID, bot)
	if err != nil {
		return Target{}, err
	}

	// If a lease previously bound this bot and has expired, never misroute to an
	// arbitrary unrelated host device. Preserve the last eligible DeviceID
	// (falling back to the bot's own bound companion device if the expired lease
	// holder was revoked) alongside ErrBotOffline so QueueHook can queue commands.
	if ls.exists {
		if ls.eligible {
			return Target{
				AccountID:   accountID,
				BotID:       bot.ID,
				DeviceID:    ls.lease.DeviceID,
				Placement:   placement,
				Fence:       ls.lease.Fence,
				LeaseActive: false,
				Source:      TargetSourceExpiredLease,
			}, fmt.Errorf("%w: bot %s lease expired on device %s", ports.ErrBotOffline, bot.ID, ls.lease.DeviceID)
		}
		if compFound {
			return Target{
				AccountID: accountID,
				BotID:     bot.ID,
				DeviceID:  compDevID,
				Placement: placement,
				Source:    TargetSourceCompanion,
			}, fmt.Errorf("%w: bot %s previous lease device ineligible; no active lease", ports.ErrBotOffline, bot.ID)
		}
		return Target{}, fmt.Errorf("%w: bot %s previous lease device ineligible", ports.ErrBotOffline, bot.ID)
	}

	// No lease record exists yet: consider sole non-revoked host device (never
	// arbitrary selection among multiple hosts) and the bot's own companion device.
	soleHostID, soleHostFound, err := r.soleHostDeviceID(ctx, accountID)
	if err != nil {
		return Target{}, err
	}

	if r.online != nil {
		if soleHostFound && r.online.IsOnline(ctx, accountID, soleHostID) {
			return Target{
				AccountID: accountID,
				BotID:     bot.ID,
				DeviceID:  soleHostID,
				Placement: placement,
				Source:    TargetSourceHostDevice,
			}, nil
		}
		if compFound && r.online.IsOnline(ctx, accountID, compDevID) {
			return Target{
				AccountID: accountID,
				BotID:     bot.ID,
				DeviceID:  compDevID,
				Placement: placement,
				Source:    TargetSourceCompanion,
			}, nil
		}
		if soleHostFound {
			return Target{
				AccountID: accountID,
				BotID:     bot.ID,
				DeviceID:  soleHostID,
				Placement: placement,
				Source:    TargetSourceHostDevice,
			}, fmt.Errorf("%w: bot %s target devices are offline", ports.ErrBotOffline, bot.ID)
		}
		if compFound {
			return Target{
				AccountID: accountID,
				BotID:     bot.ID,
				DeviceID:  compDevID,
				Placement: placement,
				Source:    TargetSourceCompanion,
			}, fmt.Errorf("%w: bot %s companion device %s is offline", ports.ErrBotOffline, bot.ID, compDevID)
		}
		return Target{}, fmt.Errorf("%w: bot %s has no active lease or eligible failover device", ports.ErrBotOffline, bot.ID)
	}

	if soleHostFound {
		return Target{
			AccountID: accountID,
			BotID:     bot.ID,
			DeviceID:  soleHostID,
			Placement: placement,
			Source:    TargetSourceHostDevice,
		}, nil
	}
	if compFound {
		return Target{
			AccountID: accountID,
			BotID:     bot.ID,
			DeviceID:  compDevID,
			Placement: placement,
			Source:    TargetSourceCompanion,
		}, nil
	}

	return Target{}, fmt.Errorf("%w: bot %s has no active lease or eligible failover device", ports.ErrBotOffline, bot.ID)
}

func (r *TargetResolver) inspectLease(ctx context.Context, accountID, botID string) (leaseState, error) {
	if r.leases == nil {
		return leaseState{}, nil
	}
	lease, err := r.leases.Get(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return leaseState{}, nil
		}
		return leaseState{}, err
	}
	if lease.AccountID != "" && lease.AccountID != accountID {
		return leaseState{}, nil
	}
	devID := strings.TrimSpace(lease.DeviceID)
	if devID == "" {
		return leaseState{}, nil
	}
	lease.DeviceID = devID

	dev, ok, err := r.eligibleDevice(ctx, accountID, devID)
	if err != nil {
		return leaseState{}, err
	}
	now := r.clock.Now().UTC()
	active := ok && lease.Fence >= 1 && lease.ExpiresAt.After(now)
	return leaseState{
		lease:    lease,
		dev:      dev,
		exists:   true,
		eligible: ok,
		active:   active,
	}, nil
}

func (r *TargetResolver) companionDeviceID(ctx context.Context, accountID string, bot bots.Bot) (string, bool, error) {
	if r.computers == nil || bot.ComputerID == nil {
		return "", false, nil
	}
	compID := strings.TrimSpace(*bot.ComputerID)
	if compID == "" {
		return "", false, nil
	}
	comp, err := r.computers.Get(ctx, compID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return "", false, nil
		}
		return "", false, err
	}
	if comp.AccountID != "" && comp.AccountID != accountID {
		return "", false, nil
	}
	if strings.EqualFold(strings.TrimSpace(comp.State), "gone") || comp.DeviceID == nil {
		return "", false, nil
	}
	devID := strings.TrimSpace(*comp.DeviceID)
	if devID == "" {
		return "", false, nil
	}
	_, ok, err := r.eligibleDevice(ctx, accountID, devID)
	if err != nil {
		return "", false, err
	}
	if !ok {
		return "", false, nil
	}
	return devID, true, nil
}

// soleHostDeviceID returns the host device ID ONLY when the account has
// strictly one non-revoked host (non-companion) device. In multi-device
// accounts it returns ("", false, nil) so bots without an active lease are
// never routed to an unrelated host device.
func (r *TargetResolver) soleHostDeviceID(ctx context.Context, accountID string) (string, bool, error) {
	if r.devices == nil {
		return "", false, nil
	}
	var soleID string
	var count int
	cursor := ""
	for {
		page, err := r.devices.List(ctx, ports.ListOpts{Limit: 100, Cursor: cursor})
		if err != nil {
			return "", false, err
		}
		for _, dev := range page.Items {
			if dev.AccountID != "" && dev.AccountID != accountID {
				continue
			}
			if dev.RevokedAt != nil {
				continue
			}
			if dev.Kind == devices.DeviceKindCompanion {
				continue
			}
			id := strings.TrimSpace(dev.ID)
			if id == "" {
				continue
			}
			count++
			if count > 1 {
				return "", false, nil
			}
			soleID = id
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	if count != 1 {
		return "", false, nil
	}
	return soleID, true, nil
}

func (r *TargetResolver) eligibleDevice(ctx context.Context, accountID, deviceID string) (devices.Device, bool, error) {
	if r.devices == nil {
		return devices.Device{ID: deviceID, AccountID: accountID}, true, nil
	}
	dev, err := r.devices.Get(ctx, deviceID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return devices.Device{}, false, nil
		}
		return devices.Device{}, false, err
	}
	if dev.AccountID != "" && dev.AccountID != accountID {
		return devices.Device{}, false, nil
	}
	if dev.RevokedAt != nil {
		return devices.Device{}, false, nil
	}
	return dev, true, nil
}

func normalizePlacement(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", PlacementHost, PlacementLocal:
		return PlacementHost, nil
	case PlacementCompanion:
		return PlacementCompanion, nil
	case PlacementHostWithFailover:
		return PlacementHostWithFailover, nil
	default:
		return "", fmt.Errorf("%w: invalid bot placement %q", ports.ErrInvalidInput, raw)
	}
}
