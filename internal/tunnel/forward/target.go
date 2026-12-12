package forward

import (
	"context"
	"errors"
	"fmt"
	"sort"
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
	TargetSourceCompanion     TargetSource = "companion"
	TargetSourceHostDevice    TargetSource = "host_device"
	TargetSourceFailoverLease TargetSource = "failover_lease"
)

// Target is the resolved destination device for a bot request.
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
//   - ports.ErrBotOffline if the bot exists but has no active/eligible target device.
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

func (r *TargetResolver) resolveCompanion(ctx context.Context, accountID string, bot bots.Bot, placement string) (Target, error) {
	compDevID, compFound, err := r.companionDeviceID(ctx, accountID, bot)
	if err != nil {
		return Target{}, err
	}

	lease, leaseDev, hasLease, err := r.activeLease(ctx, accountID, bot.ID)
	if err != nil {
		return Target{}, err
	}
	if hasLease {
		// Accept the active lease when it matches the bound companion device,
		// or when no computer link is populated and the lease holder is a companion
		// (or device metadata is not injected).
		matchesCompanion := (compFound && lease.DeviceID == compDevID) ||
			(!compFound && (r.devices == nil || leaseDev.Kind == devices.DeviceKindCompanion))
		if matchesCompanion {
			return Target{
				AccountID:   accountID,
				BotID:       bot.ID,
				DeviceID:    lease.DeviceID,
				Placement:   placement,
				Fence:       lease.Fence,
				LeaseActive: true,
				Source:      TargetSourceLease,
			}, nil
		}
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

	return Target{}, fmt.Errorf("%w: companion bot %s has no active companion device", ports.ErrBotOffline, bot.ID)
}

func (r *TargetResolver) resolveHost(ctx context.Context, accountID string, bot bots.Bot, placement string) (Target, error) {
	lease, leaseDev, hasLease, err := r.activeLease(ctx, accountID, bot.ID)
	if err != nil {
		return Target{}, err
	}
	if hasLease {
		// Host-only bots must never be routed to a companion device.
		if r.devices == nil || leaseDev.Kind != devices.DeviceKindCompanion {
			return Target{
				AccountID:   accountID,
				BotID:       bot.ID,
				DeviceID:    lease.DeviceID,
				Placement:   placement,
				Fence:       lease.Fence,
				LeaseActive: true,
				Source:      TargetSourceLease,
			}, nil
		}
	}

	hostDevID, found, err := r.fallbackHostDeviceID(ctx, accountID)
	if err != nil {
		return Target{}, err
	}
	if found {
		return Target{
			AccountID: accountID,
			BotID:     bot.ID,
			DeviceID:  hostDevID,
			Placement: placement,
			Source:    TargetSourceHostDevice,
		}, nil
	}

	return Target{}, fmt.Errorf("%w: host bot %s has no active lease or eligible host device", ports.ErrBotOffline, bot.ID)
}

func (r *TargetResolver) resolveHostWithFailover(ctx context.Context, accountID string, bot bots.Bot, placement string) (Target, error) {
	// Per DESIGN.md §9, one active lease per bot is authoritative for
	// host_with_failover: whichever eligible device (host or companion after
	// failover) holds the valid unexpired lease receives traffic.
	lease, leaseDev, hasLease, err := r.activeLease(ctx, accountID, bot.ID)
	if err != nil {
		return Target{}, err
	}
	if hasLease {
		source := TargetSourceLease
		if r.devices != nil && leaseDev.Kind == devices.DeviceKindCompanion {
			source = TargetSourceFailoverLease
		}
		return Target{
			AccountID:   accountID,
			BotID:       bot.ID,
			DeviceID:    lease.DeviceID,
			Placement:   placement,
			Fence:       lease.Fence,
			LeaseActive: true,
			Source:      source,
		}, nil
	}

	// No active lease: prefer an online host device, then an online companion
	// device, then a linked companion computer device, then any eligible host.
	hostDevID, hostFound, err := r.fallbackHostDeviceID(ctx, accountID)
	if err != nil {
		return Target{}, err
	}
	compDevID, compFound, err := r.companionDeviceID(ctx, accountID, bot)
	if err != nil {
		return Target{}, err
	}

	if r.online != nil {
		if hostFound && r.online.IsOnline(ctx, accountID, hostDevID) {
			return Target{
				AccountID: accountID,
				BotID:     bot.ID,
				DeviceID:  hostDevID,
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
	}

	if hostFound {
		return Target{
			AccountID: accountID,
			BotID:     bot.ID,
			DeviceID:  hostDevID,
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

func (r *TargetResolver) activeLease(ctx context.Context, accountID, botID string) (devices.BotLease, devices.Device, bool, error) {
	if r.leases == nil {
		return devices.BotLease{}, devices.Device{}, false, nil
	}
	lease, err := r.leases.Get(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return devices.BotLease{}, devices.Device{}, false, nil
		}
		return devices.BotLease{}, devices.Device{}, false, err
	}
	if lease.AccountID != "" && lease.AccountID != accountID {
		return devices.BotLease{}, devices.Device{}, false, nil
	}
	now := r.clock.Now().UTC()
	devID := strings.TrimSpace(lease.DeviceID)
	if devID == "" || lease.Fence < 1 || !lease.ExpiresAt.After(now) {
		return devices.BotLease{}, devices.Device{}, false, nil
	}
	dev, ok, err := r.eligibleDevice(ctx, accountID, devID)
	if err != nil {
		return devices.BotLease{}, devices.Device{}, false, err
	}
	if !ok {
		return devices.BotLease{}, devices.Device{}, false, nil
	}
	lease.DeviceID = devID
	return lease, dev, true, nil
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

func (r *TargetResolver) fallbackHostDeviceID(ctx context.Context, accountID string) (string, bool, error) {
	if r.devices == nil {
		return "", false, nil
	}
	page, err := r.devices.List(ctx, ports.ListOpts{Limit: 100})
	if err != nil {
		return "", false, err
	}
	candidates := make([]devices.Device, 0, len(page.Items))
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
		if strings.TrimSpace(dev.ID) == "" {
			continue
		}
		candidates = append(candidates, dev)
	}
	if len(candidates) == 0 {
		return "", false, nil
	}

	// Deterministic ordering by device ID; prefer an online host device when
	// an OnlineChecker is available.
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].ID < candidates[j].ID
	})
	if r.online != nil {
		for _, dev := range candidates {
			if r.online.IsOnline(ctx, accountID, dev.ID) {
				return dev.ID, true, nil
			}
		}
		return "", false, nil
	}
	if len(candidates) == 1 {
		return candidates[0].ID, true, nil
	}
	return candidates[0].ID, true, nil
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
