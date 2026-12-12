package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultLeaseRenewInterval is the recommended heartbeat cadence for an active controller.
	DefaultLeaseRenewInterval = 15 * time.Second

	// DefaultLeaseTTL is the default lease expiry window before an unresponsive holder lapses.
	DefaultLeaseTTL = 45 * time.Second
)

// LeaseKind identifies the controller role holding a computer's input lease.
type LeaseKind string

const (
	// LeaseKindBot grants autonomous input control to the bot runtime.
	LeaseKindBot LeaseKind = "bot"
	// LeaseKindTakeover grants interactive control to a person during live takeover.
	LeaseKindTakeover LeaseKind = "takeover"
	// LeaseKindTeach grants interactive control to a person during a teach session.
	LeaseKindTeach LeaseKind = "teach"
)

// IsPerson reports whether k represents a human controller (takeover or teach).
func (k LeaseKind) IsPerson() bool {
	return k == LeaseKindTakeover || k == LeaseKindTeach
}

// Valid reports whether k is one of the recognized LeaseKind values.
func (k LeaseKind) Valid() bool {
	return k == LeaseKindBot || k == LeaseKindTakeover || k == LeaseKindTeach
}

var (
	// ErrLeaseHeld indicates a person currently holds the single-controller lease
	// (takeover or teach), or another controller holds an active lease that cannot
	// be preempted without force.
	ErrLeaseHeld = errors.New("lease_held")

	// ErrStaleFence indicates a controller presented an outdated or non-matching
	// fencing token. It wraps ports.ErrBoxLeaseLost.
	ErrStaleFence = fmt.Errorf("stale lease fence: %w", ports.ErrBoxLeaseLost)
)

// LeaseHeldError wraps ErrLeaseHeld with details of the active holder.
type LeaseHeldError struct {
	ComputerID string
	BotID      string
	Holder     string
	Kind       LeaseKind
	Fence      uint64
	ExpiresAt  time.Time
}

// Code returns the stable machine-readable refusal code.
func (e *LeaseHeldError) Code() string {
	return "lease_held"
}

func (e *LeaseHeldError) Error() string {
	return fmt.Sprintf("lease_held: computer %s bot %s held by %s (%s, fence=%d)",
		e.ComputerID, e.BotID, e.Holder, e.Kind, e.Fence)
}

func (e *LeaseHeldError) Unwrap() error {
	return ErrLeaseHeld
}

// LeaseRequest specifies parameters for acquiring a single-controller lease.
type LeaseRequest struct {
	ComputerID string
	BotID      string
	Holder     string
	Kind       LeaseKind
	TTL        time.Duration
	// Force permits a human takeover/teach request to preempt another human's
	// active lease. Bots can never preempt a human lease even if Force is true.
	Force bool
}

// Lease represents an active fenced single-controller lease.
type Lease struct {
	AccountID  string
	ComputerID string
	BotID      string
	Holder     string
	Kind       LeaseKind
	Fence      uint64
	AcquiredAt time.Time
	ExpiresAt  time.Time
}

// ToScreenLease converts a Lease into the ports.ScreenLease wire shape.
func (l Lease) ToScreenLease() ports.ScreenLease {
	return ports.ScreenLease{
		BotID:     l.BotID,
		Holder:    l.Holder,
		Kind:      string(l.Kind),
		Fence:     l.Fence,
		ExpiresAt: l.ExpiresAt,
	}
}

type leaseKey struct {
	accountID  string
	computerID string
	botID      string
}

type leaseSlot struct {
	active    bool
	lease     Lease
	lastFence uint64
	changed   chan struct{}
}

// LeaseConfig configures a LeaseManager.
type LeaseConfig struct {
	Clock      ports.Clock
	DefaultTTL time.Duration
	Logger     *slog.Logger
}

// LeaseManager enforces single-controller fenced leases per (account, computer, bot)
// across bot execution, human takeover, and teach sessions.
type LeaseManager struct {
	clock      ports.Clock
	defaultTTL time.Duration
	logger     *slog.Logger

	mu    sync.Mutex
	slots map[leaseKey]*leaseSlot
}

// NewLeaseManager constructs a LeaseManager from cfg.
func NewLeaseManager(cfg LeaseConfig) *LeaseManager {
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	defaultTTL := cfg.DefaultTTL
	if defaultTTL <= 0 {
		defaultTTL = DefaultLeaseTTL
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &LeaseManager{
		clock:      clock,
		defaultTTL: defaultTTL,
		logger:     logger,
		slots:      make(map[leaseKey]*leaseSlot),
	}
}

// Acquire obtains or refreshes the single-controller lease for req.
//
// Rules:
//   - A person (takeover/teach) always preempts an active bot lease with fence+1.
//   - A bot attempting to acquire while a person holds an active lease is refused
//     with ErrLeaseHeld ("lease_held") and must wait for hand-back.
//   - Re-acquiring with the same holder and kind refreshes ExpiresAt with the
//     same fencing token; any controller or kind transition increments the fence
//     monotonically.
func (lm *LeaseManager) Acquire(ctx context.Context, req LeaseRequest) (Lease, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Lease{}, err
	}
	if req.ComputerID == "" || req.BotID == "" || req.Holder == "" || !req.Kind.Valid() {
		return Lease{}, fmt.Errorf("lifecycle: invalid lease request: %w", ports.ErrInvalidInput)
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = lm.defaultTTL
	}

	key := leaseKey{accountID: accountID, computerID: req.ComputerID, botID: req.BotID}

	lm.mu.Lock()
	slot := lm.slotLocked(key)
	now := lm.clock.Now().UTC()
	expired, didExpire := expireIfNeededLocked(slot, now)

	if slot.active {
		cur := slot.lease
		// Same holder and same kind refreshes the active lease without changing fence.
		if cur.Holder == req.Holder && cur.Kind == req.Kind {
			cur.ExpiresAt = now.Add(ttl)
			slot.lease = cur
			lm.mu.Unlock()
			if didExpire {
				lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
			}
			lm.logLease(ctx, accountID, req.BotID, "lease_renewed", cur)
			return cur, nil
		}

		// A bot can never preempt a person holding takeover or teach, nor another bot
		// unless expired.
		if req.Kind == LeaseKindBot {
			heldErr := leaseHeldErr(cur)
			lm.mu.Unlock()
			if didExpire {
				lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
			}
			lm.logLease(ctx, accountID, req.BotID, "lease_held", cur)
			return Lease{}, heldErr
		}

		// Person requesting takeover/teach when another person already holds it.
		if cur.Kind.IsPerson() && cur.Holder != req.Holder && !req.Force {
			heldErr := leaseHeldErr(cur)
			lm.mu.Unlock()
			if didExpire {
				lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
			}
			lm.logLease(ctx, accountID, req.BotID, "lease_held", cur)
			return Lease{}, heldErr
		}
	}

	preempted := slot.active
	slot.lastFence++
	lease := Lease{
		AccountID:  accountID,
		ComputerID: req.ComputerID,
		BotID:      req.BotID,
		Holder:     req.Holder,
		Kind:       req.Kind,
		Fence:      slot.lastFence,
		AcquiredAt: now,
		ExpiresAt:  now.Add(ttl),
	}
	slot.active = true
	slot.lease = lease
	broadcastLocked(slot)
	lm.mu.Unlock()

	if didExpire {
		lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
	}
	outcome := "lease_acquired"
	if preempted {
		outcome = "lease_preempted"
	}
	lm.logLease(ctx, accountID, req.BotID, outcome, lease)
	return lease, nil
}

// Takeover acquires a human takeover lease, preempting any active bot lease with fence+1.
func (lm *LeaseManager) Takeover(ctx context.Context, computerID, botID, holder string, ttl time.Duration) (Lease, error) {
	return lm.Acquire(ctx, LeaseRequest{
		ComputerID: computerID,
		BotID:      botID,
		Holder:     holder,
		Kind:       LeaseKindTakeover,
		TTL:        ttl,
	})
}

// StartTeach acquires a human teach lease, preempting any active bot lease with fence+1.
func (lm *LeaseManager) StartTeach(ctx context.Context, computerID, botID, holder string, ttl time.Duration) (Lease, error) {
	return lm.Acquire(ctx, LeaseRequest{
		ComputerID: computerID,
		BotID:      botID,
		Holder:     holder,
		Kind:       LeaseKindTeach,
		TTL:        ttl,
	})
}

// Renew extends an active lease matching fence. Returns ErrStaleFence when the
// lease has expired, been released, or been preempted by a higher fence.
func (lm *LeaseManager) Renew(ctx context.Context, computerID, botID string, fence uint64, ttl time.Duration) (Lease, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Lease{}, err
	}
	if computerID == "" || botID == "" || fence == 0 {
		return Lease{}, fmt.Errorf("lifecycle: computer_id, bot_id, and positive fence are required: %w", ports.ErrInvalidInput)
	}
	if ttl <= 0 {
		ttl = lm.defaultTTL
	}

	key := leaseKey{accountID: accountID, computerID: computerID, botID: botID}

	lm.mu.Lock()
	slot, ok := lm.slots[key]
	if !ok {
		lm.mu.Unlock()
		return Lease{}, ErrStaleFence
	}
	now := lm.clock.Now().UTC()
	expired, didExpire := expireIfNeededLocked(slot, now)
	if !slot.active || slot.lease.Fence != fence {
		lm.mu.Unlock()
		if didExpire {
			lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
		}
		return Lease{}, ErrStaleFence
	}
	slot.lease.ExpiresAt = now.Add(ttl)
	out := slot.lease
	lm.mu.Unlock()

	lm.logLease(ctx, accountID, botID, "lease_renewed", out)
	return out, nil
}

// Release hands back an active lease matching fence and wakes any bot waiting
// in WaitForHandBack.
func (lm *LeaseManager) Release(ctx context.Context, computerID, botID string, fence uint64) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if computerID == "" || botID == "" || fence == 0 {
		return fmt.Errorf("lifecycle: computer_id, bot_id, and positive fence are required: %w", ports.ErrInvalidInput)
	}

	key := leaseKey{accountID: accountID, computerID: computerID, botID: botID}

	lm.mu.Lock()
	slot, ok := lm.slots[key]
	if !ok {
		lm.mu.Unlock()
		return ErrStaleFence
	}
	now := lm.clock.Now().UTC()
	expired, didExpire := expireIfNeededLocked(slot, now)
	if !slot.active || slot.lease.Fence != fence {
		lm.mu.Unlock()
		if didExpire {
			lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
		}
		return ErrStaleFence
	}
	released := slot.lease
	slot.active = false
	slot.lease = Lease{}
	broadcastLocked(slot)
	lm.mu.Unlock()

	lm.logLease(ctx, accountID, botID, "lease_released", released)
	return nil
}

// HandBack is an alias for Release used when a person returns control to the bot.
func (lm *LeaseManager) HandBack(ctx context.Context, computerID, botID string, fence uint64) error {
	return lm.Release(ctx, computerID, botID, fence)
}

// Validate checks that fence matches the currently active, unexpired lease.
func (lm *LeaseManager) Validate(ctx context.Context, computerID, botID string, fence uint64) (Lease, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Lease{}, err
	}
	if computerID == "" || botID == "" {
		return Lease{}, fmt.Errorf("lifecycle: computer_id and bot_id are required: %w", ports.ErrInvalidInput)
	}

	key := leaseKey{accountID: accountID, computerID: computerID, botID: botID}

	lm.mu.Lock()
	slot, ok := lm.slots[key]
	if !ok {
		lm.mu.Unlock()
		return Lease{}, ErrStaleFence
	}
	now := lm.clock.Now().UTC()
	expired, didExpire := expireIfNeededLocked(slot, now)
	if !slot.active || slot.lease.Fence != fence {
		lm.mu.Unlock()
		if didExpire {
			lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
		}
		return Lease{}, ErrStaleFence
	}
	out := slot.lease
	lm.mu.Unlock()
	return out, nil
}

// ValidateForBot checks whether the bot presenting fence is permitted to act.
// If a person currently holds a takeover or teach lease, it returns ErrLeaseHeld
// ("lease_held") so the bot knows to wait for hand-back rather than treating it
// as an unexpected failure. Otherwise, any fence mismatch returns ErrStaleFence.
func (lm *LeaseManager) ValidateForBot(ctx context.Context, computerID, botID string, fence uint64) (Lease, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Lease{}, err
	}
	if computerID == "" || botID == "" {
		return Lease{}, fmt.Errorf("lifecycle: computer_id and bot_id are required: %w", ports.ErrInvalidInput)
	}

	key := leaseKey{accountID: accountID, computerID: computerID, botID: botID}

	lm.mu.Lock()
	slot, ok := lm.slots[key]
	if !ok {
		lm.mu.Unlock()
		return Lease{}, ErrStaleFence
	}
	now := lm.clock.Now().UTC()
	expired, didExpire := expireIfNeededLocked(slot, now)
	if !slot.active {
		lm.mu.Unlock()
		if didExpire {
			lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
		}
		return Lease{}, ErrStaleFence
	}
	if slot.lease.Kind.IsPerson() {
		cur := slot.lease
		heldErr := leaseHeldErr(cur)
		lm.mu.Unlock()
		lm.logLease(ctx, accountID, botID, "lease_held", cur)
		return Lease{}, heldErr
	}
	if slot.lease.Fence != fence || slot.lease.Kind != LeaseKindBot {
		lm.mu.Unlock()
		return Lease{}, ErrStaleFence
	}
	out := slot.lease
	lm.mu.Unlock()
	return out, nil
}

// WaitForHandBack blocks until no person holds the takeover/teach lease on
// (computerID, botID) — either because the person handed control back or the
// person's lease expired — or until ctx is canceled.
func (lm *LeaseManager) WaitForHandBack(ctx context.Context, computerID, botID string) error {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if computerID == "" || botID == "" {
		return fmt.Errorf("lifecycle: computer_id and bot_id are required: %w", ports.ErrInvalidInput)
	}

	key := leaseKey{accountID: accountID, computerID: computerID, botID: botID}

	for {
		lm.mu.Lock()
		slot, ok := lm.slots[key]
		if !ok {
			lm.mu.Unlock()
			return nil
		}
		now := lm.clock.Now().UTC()
		expired, didExpire := expireIfNeededLocked(slot, now)
		if !slot.active || !slot.lease.Kind.IsPerson() {
			lm.mu.Unlock()
			if didExpire {
				lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
			}
			return nil
		}
		remaining := slot.lease.ExpiresAt.Sub(now)
		if remaining <= 0 {
			expired, didExpire = expireIfNeededLocked(slot, now)
			lm.mu.Unlock()
			if didExpire {
				lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
			}
			return nil
		}
		changedCh := slot.changed
		timerCh := lm.clock.After(remaining)
		lm.mu.Unlock()

		select {
		case <-changedCh:
		case <-timerCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// Current returns the currently active unexpired lease for (computerID, botID),
// or (Lease{}, false, nil) if none is held.
func (lm *LeaseManager) Current(ctx context.Context, computerID, botID string) (Lease, bool, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Lease{}, false, err
	}
	if computerID == "" || botID == "" {
		return Lease{}, false, fmt.Errorf("lifecycle: computer_id and bot_id are required: %w", ports.ErrInvalidInput)
	}

	key := leaseKey{accountID: accountID, computerID: computerID, botID: botID}

	lm.mu.Lock()
	slot, ok := lm.slots[key]
	if !ok {
		lm.mu.Unlock()
		return Lease{}, false, nil
	}
	now := lm.clock.Now().UTC()
	expired, didExpire := expireIfNeededLocked(slot, now)
	if !slot.active {
		lm.mu.Unlock()
		if didExpire {
			lm.logLease(ctx, expired.AccountID, expired.BotID, "lease_expired", expired)
		}
		return Lease{}, false, nil
	}
	out := slot.lease
	lm.mu.Unlock()
	return out, true, nil
}

func (lm *LeaseManager) slotLocked(key leaseKey) *leaseSlot {
	slot, ok := lm.slots[key]
	if !ok {
		slot = &leaseSlot{changed: make(chan struct{})}
		lm.slots[key] = slot
	}
	return slot
}

func expireIfNeededLocked(slot *leaseSlot, now time.Time) (Lease, bool) {
	if !slot.active {
		return Lease{}, false
	}
	if !now.Before(slot.lease.ExpiresAt) {
		expired := slot.lease
		slot.active = false
		slot.lease = Lease{}
		broadcastLocked(slot)
		return expired, true
	}
	return Lease{}, false
}

func broadcastLocked(slot *leaseSlot) {
	close(slot.changed)
	slot.changed = make(chan struct{})
}

func leaseHeldErr(cur Lease) *LeaseHeldError {
	return &LeaseHeldError{
		ComputerID: cur.ComputerID,
		BotID:      cur.BotID,
		Holder:     cur.Holder,
		Kind:       cur.Kind,
		Fence:      cur.Fence,
		ExpiresAt:  cur.ExpiresAt,
	}
}

func (lm *LeaseManager) logLease(ctx context.Context, accountID, botID, outcome string, l Lease) {
	lm.logger.InfoContext(ctx, lifecycleLogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("lease_kind", string(l.Kind)),
		slog.Uint64("fence", l.Fence),
	)
}
