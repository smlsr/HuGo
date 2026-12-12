package run

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

// Default failure-handling and exponential-backoff settings aligned with
// docs/spec/DESIGN.md §14 and fire.DefaultFailurePauseThreshold.
const (
	DefaultFailurePauseThreshold = fire.DefaultFailurePauseThreshold
	DefaultBackoffInitial        = 30 * time.Second
	DefaultBackoffMax            = time.Hour
	DefaultBackoffMultiplier     = 2.0
	DefaultMaxInfraRetries       = 2
)

// ErrInfrastructure marks an error as a transient infrastructure failure
// eligible for exponential backoff (e.g., network outage, 5xx, rate limit,
// companion wake failure, or database blip).
var ErrInfrastructure = errors.New("run: infrastructure error")

type infraError struct {
	err error
}

func (e infraError) Error() string { return e.err.Error() }
func (e infraError) Unwrap() error { return e.err }
func (e infraError) Is(target error) bool {
	return target == ErrInfrastructure
}

// MarkInfrastructureError wraps err so IsInfrastructureError returns true while
// preserving the original error chain.
func MarkInfrastructureError(err error) error {
	if err == nil {
		return nil
	}
	return infraError{err: err}
}

// IsInfrastructureError reports whether err represents a transient
// infrastructure failure that should trigger exponential backoff.
func IsInfrastructureError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrInfrastructure) ||
		errors.Is(err, engine.ErrRateLimited) ||
		errors.Is(err, registry.ErrEngineUnavailable) ||
		errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	var tempErr interface{ Temporary() bool }
	if errors.As(err, &tempErr) && tempErr.Temporary() {
		return true
	}
	return false
}

// BackoffPolicy computes exponential backoff delays for infrastructure errors.
type BackoffPolicy struct {
	// Initial is the delay after the first failure (default 30s).
	Initial time.Duration
	// Max is the upper bound on computed exponential delays (default 1h).
	Max time.Duration
	// Multiplier is the growth factor per consecutive failure (default 2.0).
	Multiplier float64
	// JitterFraction optionally scales computed delays within
	// [1-JitterFraction, 1+JitterFraction] using JitterSource. Defaults to 0
	// (deterministic backoff).
	JitterFraction float64
	// JitterSource returns a uniform float in [0, 1). Ignored when
	// JitterFraction <= 0.
	JitterSource func() float64
}

// Normalize fills in default values for unset fields.
func (p BackoffPolicy) Normalize() BackoffPolicy {
	out := p
	if out.Initial <= 0 {
		out.Initial = DefaultBackoffInitial
	}
	if out.Max <= 0 {
		out.Max = DefaultBackoffMax
	}
	if out.Max < out.Initial {
		out.Max = out.Initial
	}
	if out.Multiplier < 1.0 {
		out.Multiplier = DefaultBackoffMultiplier
	}
	if out.JitterFraction < 0 {
		out.JitterFraction = 0
	}
	if out.JitterFraction >= 1 {
		out.JitterFraction = 0.5
	}
	return out
}

// Delay returns the exponential backoff duration for the nth consecutive
// failure (1-indexed). Non-positive counts return 0.
func (p BackoffPolicy) Delay(consecutiveFailures int) time.Duration {
	if consecutiveFailures <= 0 {
		return 0
	}
	cfg := p.Normalize()
	exp := float64(consecutiveFailures - 1)
	scaled := float64(cfg.Initial) * math.Pow(cfg.Multiplier, exp)
	var d time.Duration
	if math.IsInf(scaled, 0) || math.IsNaN(scaled) || scaled >= float64(cfg.Max) {
		d = cfg.Max
	} else {
		d = time.Duration(scaled)
	}
	if cfg.JitterFraction > 0 && cfg.JitterSource != nil {
		u := cfg.JitterSource()
		if u < 0 {
			u = 0
		}
		if u > 1 {
			u = 1
		}
		factor := (1.0 - cfg.JitterFraction) + (2.0 * cfg.JitterFraction * u)
		jittered := float64(d) * factor
		if jittered <= 0 {
			d = 0
		} else if jittered >= float64(cfg.Max) {
			d = cfg.Max
		} else {
			d = time.Duration(jittered)
		}
	}
	return d
}

// DelayForError returns the backoff duration for err at consecutiveFailures,
// honoring any provider Retry-After hint carried by engine.RateLimitError as a
// floor up to BackoffPolicy.Max.
func (p BackoffPolicy) DelayForError(consecutiveFailures int, err error) time.Duration {
	cfg := p.Normalize()
	d := cfg.Delay(consecutiveFailures)
	var rlErr *engine.RateLimitError
	if errors.As(err, &rlErr) && rlErr.RetryAfter > d {
		if rlErr.RetryAfter > cfg.Max {
			return cfg.Max
		}
		return rlErr.RetryAfter
	}
	return d
}

// PauseNotice carries the non-secret details delivered once to the routine
// owner when consecutive failures reach the auto-pause threshold.
type PauseNotice struct {
	AccountID           string
	BotID               string
	RoutineID           string
	RoutineName         string
	FireID              string
	CreatingChatID      string
	ConsecutiveFailures int
	LastError           string
	PausedAt            time.Time
}

// OwnerNotifier delivers a single notice to the routine's owner when the
// routine is paused after consecutive failures.
type OwnerNotifier interface {
	NotifyRoutinePaused(ctx context.Context, notice PauseNotice) error
}

// OwnerNotifyFunc adapts a function to OwnerNotifier.
type OwnerNotifyFunc func(ctx context.Context, notice PauseNotice) error

// NotifyRoutinePaused invokes f(ctx, notice).
func (f OwnerNotifyFunc) NotifyRoutinePaused(ctx context.Context, notice PauseNotice) error {
	if f == nil {
		return fmt.Errorf("%w: owner notifier function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, notice)
}

// PushTarget identifies a push destination token for PushOwnerNotifier.
type PushTarget struct {
	UserID   string
	DeviceID string
	Platform ports.PushPlatform
	Token    string
}

// PushTargetResolver resolves the owner's registered push targets for an account.
type PushTargetResolver func(ctx context.Context, accountID, botID, routineID string) ([]PushTarget, error)

// PushOwnerNotifier implements OwnerNotifier using ports.Push.
type PushOwnerNotifier struct {
	push    ports.Push
	targets PushTargetResolver
}

// NewPushOwnerNotifier creates an OwnerNotifier backed by ports.Push.
func NewPushOwnerNotifier(push ports.Push, resolver PushTargetResolver) (*PushOwnerNotifier, error) {
	if push == nil || resolver == nil {
		return nil, fmt.Errorf("%w: push port and target resolver are required", ports.ErrInvalidInput)
	}
	return &PushOwnerNotifier{push: push, targets: resolver}, nil
}

// NotifyRoutinePaused sends a pause push notification to each resolved owner target.
func (n *PushOwnerNotifier) NotifyRoutinePaused(ctx context.Context, notice PauseNotice) error {
	if n == nil || n.push == nil || n.targets == nil {
		return fmt.Errorf("%w: push owner notifier is not configured", ports.ErrInvalidInput)
	}
	targets, err := n.targets(ctx, notice.AccountID, notice.BotID, notice.RoutineID)
	if err != nil {
		return err
	}
	name := firstNonEmpty(strings.TrimSpace(notice.RoutineName), notice.RoutineID)
	title := fmt.Sprintf("Routine paused: %s", name)
	body := fmt.Sprintf("Paused after %d consecutive failures.", notice.ConsecutiveFailures)
	var firstErr error
	for _, tgt := range targets {
		if strings.TrimSpace(tgt.Token) == "" {
			continue
		}
		_, sendErr := n.push.Send(ctx, ports.PushMessage{
			AccountID:      notice.AccountID,
			UserID:         tgt.UserID,
			DeviceID:       tgt.DeviceID,
			Platform:       tgt.Platform,
			Token:          tgt.Token,
			Title:          title,
			Body:           body,
			Category:       "routine.paused",
			CollapseKey:    "routine-paused:" + notice.RoutineID,
			IdempotencyKey: fmt.Sprintf("routine-paused:%s:%s:%s", notice.RoutineID, notice.FireID, tgt.DeviceID),
			Data: map[string]string{
				"routine_id": notice.RoutineID,
				"bot_id":     notice.BotID,
				"fire_id":    notice.FireID,
				"status":     "paused",
			},
		})
		if sendErr != nil && firstErr == nil {
			firstErr = sendErr
		}
	}
	return firstErr
}

// RoutinePauser persists a routine's paused state (`enabled = false`).
type RoutinePauser interface {
	PauseRoutine(ctx context.Context, routine fire.Routine, reason string) error
}

// RoutinePauseFunc adapts a function to RoutinePauser.
type RoutinePauseFunc func(ctx context.Context, routine fire.Routine, reason string) error

// PauseRoutine invokes f(ctx, routine, reason).
func (f RoutinePauseFunc) PauseRoutine(ctx context.Context, routine fire.Routine, reason string) error {
	if f == nil {
		return fmt.Errorf("%w: routine pauser function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, routine, reason)
}

// RepoRoutinePauser implements RoutinePauser over ports.RoutineRepo[fire.Routine]
// (using compare-and-swap PutIfVersion when the repo implements VersionedRepo).
type RepoRoutinePauser struct {
	repo ports.RoutineRepo[fire.Routine]
}

// NewRepoRoutinePauser wraps repo as a RoutinePauser.
func NewRepoRoutinePauser(repo ports.RoutineRepo[fire.Routine]) (*RepoRoutinePauser, error) {
	if repo == nil {
		return nil, fmt.Errorf("%w: routine repo must not be nil", ports.ErrInvalidInput)
	}
	return &RepoRoutinePauser{repo: repo}, nil
}

// PauseRoutine marks routine disabled (`Enabled = false`) and bumps Version.
// If the routine is already disabled in storage, PauseRoutine is a no-op.
func (p *RepoRoutinePauser) PauseRoutine(ctx context.Context, routine fire.Routine, _ string) error {
	if p == nil || p.repo == nil {
		return fmt.Errorf("%w: routine pauser is not configured", ports.ErrInvalidInput)
	}
	existed := true
	current, err := p.repo.Get(ctx, routine.ID)
	if err != nil {
		if !errors.Is(err, ports.ErrNotFound) {
			return err
		}
		existed = false
		current = routine.Clone()
	}
	if !current.Enabled {
		return nil
	}
	baseVersion := current.Version
	current.Enabled = false
	current.Version = baseVersion + 1

	if vrepo, ok := p.repo.(ports.VersionedRepo[fire.Routine]); ok && existed && baseVersion > 0 {
		if err := vrepo.PutIfVersion(ctx, current, baseVersion); err != nil {
			if errors.Is(err, ports.ErrConflict) {
				// Re-read once in case a concurrent update already paused it.
				latest, getErr := p.repo.Get(ctx, routine.ID)
				if getErr == nil && !latest.Enabled {
					return nil
				}
			}
			return err
		}
		return nil
	}
	return p.repo.Put(ctx, current)
}

// FailureState snapshots the consecutive-failure, backoff, and pause state for
// one (account_id, routine_id).
type FailureState struct {
	ConsecutiveFailures int
	LastFailureAt       time.Time
	NextAllowedAt       time.Time
	Paused              bool
	PausedAt            time.Time
	PauseNotified       bool
}

// FailureOutcome summarizes the state transition caused by RecordFailure.
type FailureOutcome struct {
	ConsecutiveFailures int
	BackoffDelay        time.Duration
	NextAllowedAt       time.Time
	ShouldPause         bool
	AlreadyPaused       bool
}

// FailureTracker maintains per-(account_id, routine_id) consecutive failure
// counts, infrastructure backoff windows, and single-notice pause tracking.
type FailureTracker struct {
	mu             sync.Mutex
	pauseThreshold int
	backoff        BackoffPolicy
	states         map[string]*FailureState
}

// NewFailureTracker constructs a FailureTracker with pauseThreshold (defaults
// to DefaultFailurePauseThreshold = 3) and backoff policy.
func NewFailureTracker(pauseThreshold int, backoff BackoffPolicy) *FailureTracker {
	if pauseThreshold <= 0 {
		pauseThreshold = DefaultFailurePauseThreshold
	}
	return &FailureTracker{
		pauseThreshold: pauseThreshold,
		backoff:        backoff.Normalize(),
		states:         make(map[string]*FailureState),
	}
}

// PauseThreshold returns the consecutive failure count that pauses a routine.
func (t *FailureTracker) PauseThreshold() int {
	if t == nil || t.pauseThreshold <= 0 {
		return DefaultFailurePauseThreshold
	}
	return t.pauseThreshold
}

// Backoff returns the normalized BackoffPolicy used by t.
func (t *FailureTracker) Backoff() BackoffPolicy {
	if t == nil {
		return (BackoffPolicy{}).Normalize()
	}
	return t.backoff
}

// State returns a snapshot of the failure state for (accountID, routineID).
func (t *FailureTracker) State(accountID, routineID string) FailureState {
	if t == nil {
		return FailureState{}
	}
	key := routineKey(accountID, routineID)
	t.mu.Lock()
	defer t.mu.Unlock()
	if st, ok := t.states[key]; ok {
		return *st
	}
	return FailureState{}
}

// CheckBackoff reports whether (accountID, routineID) is currently inside an
// active backoff cooldown at now, returning the NextAllowedAt deadline when
// active.
func (t *FailureTracker) CheckBackoff(accountID, routineID string, now time.Time) (time.Time, bool) {
	if t == nil {
		return time.Time{}, false
	}
	key := routineKey(accountID, routineID)
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.states[key]
	if !ok || st.NextAllowedAt.IsZero() {
		return time.Time{}, false
	}
	if now.UTC().Before(st.NextAllowedAt) {
		return st.NextAllowedAt, true
	}
	return time.Time{}, false
}

// IsPaused reports whether (accountID, routineID) has been paused by t.
func (t *FailureTracker) IsPaused(accountID, routineID string) bool {
	if t == nil {
		return false
	}
	key := routineKey(accountID, routineID)
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.states[key]
	return ok && st.Paused
}

// RecordSuccess resets consecutive failures, backoff, and pause state for
// (accountID, routineID) after a successful routine run.
func (t *FailureTracker) RecordSuccess(accountID, routineID string) {
	if t == nil {
		return
	}
	key := routineKey(accountID, routineID)
	t.mu.Lock()
	delete(t.states, key)
	t.mu.Unlock()
}

// ClearBackoff clears any pending backoff window for (accountID, routineID)
// without altering the consecutive failure count (for example when pre-AI
// checks ran cleanly and returned no_changes).
func (t *FailureTracker) ClearBackoff(accountID, routineID string) {
	if t == nil {
		return
	}
	key := routineKey(accountID, routineID)
	t.mu.Lock()
	if st, ok := t.states[key]; ok {
		st.NextAllowedAt = time.Time{}
	}
	t.mu.Unlock()
}

// Reset clears all failure, backoff, and pause-notification state for
// (accountID, routineID), e.g., when a user re-enables a paused routine.
func (t *FailureTracker) Reset(accountID, routineID string) {
	t.RecordSuccess(accountID, routineID)
}

// RecordFailure increments the consecutive failure count for (accountID, routineID).
// On infrastructure errors below the pause threshold, it schedules an exponential
// backoff cooldown. Once consecutive failures reach PauseThreshold, it marks the
// routine paused and sets ShouldPause = true.
func (t *FailureTracker) RecordFailure(accountID, routineID string, now time.Time, err error) FailureOutcome {
	if t == nil {
		return FailureOutcome{}
	}
	nowUTC := now.UTC()
	key := routineKey(accountID, routineID)

	t.mu.Lock()
	defer t.mu.Unlock()

	st, ok := t.states[key]
	if !ok {
		st = &FailureState{}
		t.states[key] = st
	}
	wasPaused := st.Paused
	st.ConsecutiveFailures++
	st.LastFailureAt = nowUTC

	outcome := FailureOutcome{
		ConsecutiveFailures: st.ConsecutiveFailures,
		AlreadyPaused:       wasPaused,
	}

	if st.ConsecutiveFailures >= t.pauseThreshold {
		st.Paused = true
		if st.PausedAt.IsZero() {
			st.PausedAt = nowUTC
		}
		st.NextAllowedAt = time.Time{}
		outcome.ShouldPause = true
		return outcome
	}

	if IsInfrastructureError(err) {
		delay := t.backoff.DelayForError(st.ConsecutiveFailures, err)
		if delay > 0 {
			st.NextAllowedAt = nowUTC.Add(delay)
			outcome.BackoffDelay = delay
			outcome.NextAllowedAt = st.NextAllowedAt
		}
	}
	return outcome
}

// ClaimPauseNotification atomically claims the one-time owner pause notice for
// (accountID, routineID). It returns true at most once per pause cycle so the
// owner is notified once even if multiple fires race. Call
// ReleasePauseNotification if delivery fails and should be retried.
func (t *FailureTracker) ClaimPauseNotification(accountID, routineID string) bool {
	if t == nil {
		return false
	}
	key := routineKey(accountID, routineID)
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.states[key]
	if !ok || !st.Paused || st.PauseNotified {
		return false
	}
	st.PauseNotified = true
	return true
}

// ReleasePauseNotification clears the notified flag after a failed delivery
// attempt so a subsequent retry can notify the owner.
func (t *FailureTracker) ReleasePauseNotification(accountID, routineID string) {
	if t == nil {
		return
	}
	key := routineKey(accountID, routineID)
	t.mu.Lock()
	if st, ok := t.states[key]; ok {
		st.PauseNotified = false
	}
	t.mu.Unlock()
}

// Coalescer tracks actively executing routine runs per (account_id, routine_id)
// so a new fire is coalesced (dropped with status `coalesced`) whenever the
// previous run of the same routine is still going (docs/spec/DESIGN.md §14).
type Coalescer struct {
	mu     sync.Mutex
	active map[string]string // routineKey -> fireID
}

// NewCoalescer returns an empty, concurrency-safe Coalescer.
func NewCoalescer() *Coalescer {
	return &Coalescer{
		active: make(map[string]string),
	}
}

// TryAcquire attempts to mark fireID as the single active run for
// (accountID, routineID). When another run is already active, it returns
// (nil, activeFireID, false) and the caller must coalesce the incoming fire.
// When acquired is true, the caller MUST invoke release() when the run ends.
func (c *Coalescer) TryAcquire(accountID, routineID, fireID string) (release func(), activeFireID string, acquired bool) {
	if c == nil {
		return func() {}, "", true
	}
	key := routineKey(accountID, routineID)

	c.mu.Lock()
	if existing, busy := c.active[key]; busy {
		c.mu.Unlock()
		return nil, existing, false
	}
	c.active[key] = fireID
	c.mu.Unlock()

	var once sync.Once
	release = func() {
		once.Do(func() {
			c.mu.Lock()
			if c.active[key] == fireID {
				delete(c.active, key)
			}
			c.mu.Unlock()
		})
	}
	return release, fireID, true
}

// IsRunning reports whether a run is currently active for (accountID, routineID).
func (c *Coalescer) IsRunning(accountID, routineID string) bool {
	if c == nil {
		return false
	}
	key := routineKey(accountID, routineID)
	c.mu.Lock()
	_, busy := c.active[key]
	c.mu.Unlock()
	return busy
}

func routineKey(accountID, routineID string) string {
	return strings.TrimSpace(accountID) + "\x00" + strings.TrimSpace(routineID)
}
