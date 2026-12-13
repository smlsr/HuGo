// Package fire defines HUGO's routine domain model, deterministic fire ID
// derivation, and atomic claim-then-dispatch coordinator shared by the cloud
// and local schedulers (docs/spec/DESIGN.md §14, docs/spec/DOMAIN-FLOWS.md F8).
package fire

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Domain limits and default windows frozen in docs/spec/DESIGN.md §14 and
// docs/spec/DOMAIN-FLOWS.md F8.
const (
	// MaxRoutinesPerBot is the maximum number of routines allowed per bot.
	MaxRoutinesPerBot = 50

	// MinWatchInterval is the minimum polling interval for watch triggers.
	MinWatchInterval = 5 * time.Minute

	// MaxWebhookBodyBytes is the maximum accepted webhook payload size (1 MiB).
	MaxWebhookBodyBytes = 1 << 20

	// DefaultScheduleLatenessWindow is the default catch-up window for cron
	// schedule triggers when no device was reachable at the scheduled minute.
	DefaultScheduleLatenessWindow = time.Hour

	// DefaultOnceLatenessWindow is the default catch-up window for one-shot
	// `once` triggers when no device was reachable at the scheduled minute.
	DefaultOnceLatenessWindow = 24 * time.Hour

	// DefaultFailurePauseThreshold is the number of consecutive failures after
	// which a routine is paused and the owner is notified.
	DefaultFailurePauseThreshold = 3

	// DefaultRememberedItemsTTL is the retention period for remembered routine
	// items used to skip duplicate reports.
	DefaultRememberedItemsTTL = 30 * 24 * time.Hour
)

// TriggerKind enumerates the eight canonical routine trigger kinds defined in
// docs/spec/DESIGN.md §14 and docs/spec/DOMAIN-FLOWS.md F8.
type TriggerKind string

const (
	TriggerSchedule TriggerKind = "schedule"
	TriggerOnce     TriggerKind = "once"
	TriggerWebhook  TriggerKind = "webhook"
	TriggerEmail    TriggerKind = "email"
	TriggerAppEvent TriggerKind = "app_event"
	TriggerWatch    TriggerKind = "watch"
	TriggerPage     TriggerKind = "page"
	TriggerManual   TriggerKind = "manual"
)

var allTriggerKinds = []TriggerKind{
	TriggerSchedule,
	TriggerOnce,
	TriggerWebhook,
	TriggerEmail,
	TriggerAppEvent,
	TriggerWatch,
	TriggerPage,
	TriggerManual,
}

// AllTriggerKinds returns a copy of all eight canonical trigger kinds.
func AllTriggerKinds() []TriggerKind {
	return slices.Clone(allTriggerKinds)
}

// Valid reports whether k is a canonical TriggerKind.
func (k TriggerKind) Valid() bool {
	return slices.Contains(allTriggerKinds, k)
}

// IsClock reports whether k is a time-driven clock trigger (`schedule` or `once`).
func (k TriggerKind) IsClock() bool {
	return k == TriggerSchedule || k == TriggerOnce
}

// RunStatus enumerates the canonical routine run lifecycle statuses aligned
// with api/asyncapi/events.v1.yaml (RoutineFiredData / RoutineRunFinishedData).
type RunStatus string

const (
	StatusPending     RunStatus = "pending"
	StatusDispatched  RunStatus = "dispatched"
	StatusFired       RunStatus = "fired"
	StatusQueued      RunStatus = "queued"
	StatusRunning     RunStatus = "running"
	StatusDone        RunStatus = "done"
	StatusFailed      RunStatus = "failed"
	StatusCancelled   RunStatus = "cancelled"
	StatusSkipped     RunStatus = "skipped"
	StatusSkippedLate RunStatus = "skipped_late"
	StatusNoChanges   RunStatus = "no_changes"
	StatusCoalesced   RunStatus = "coalesced"
)

var allRunStatuses = []RunStatus{
	StatusPending,
	StatusDispatched,
	StatusFired,
	StatusQueued,
	StatusRunning,
	StatusDone,
	StatusFailed,
	StatusCancelled,
	StatusSkipped,
	StatusSkippedLate,
	StatusNoChanges,
	StatusCoalesced,
}

// AllRunStatuses returns a copy of all canonical routine run statuses.
func AllRunStatuses() []RunStatus {
	return slices.Clone(allRunStatuses)
}

// Valid reports whether s is a canonical RunStatus.
func (s RunStatus) Valid() bool {
	return slices.Contains(allRunStatuses, s)
}

// IsTerminal reports whether s is a finished routine run status.
func (s RunStatus) IsTerminal() bool {
	switch s {
	case StatusDone,
		StatusFailed,
		StatusCancelled,
		StatusSkipped,
		StatusSkippedLate,
		StatusNoChanges,
		StatusCoalesced:
		return true
	default:
		return false
	}
}

// Routine is the shared domain model for a scheduled or event-driven bot
// routine, decoupled from concrete SQL/GORM store types.
type Routine struct {
	ID            string          `json:"id"`
	AccountID     string          `json:"account_id"`
	BotID         string          `json:"bot_id"`
	Name          string          `json:"name"`
	Instruction   string          `json:"instruction"`
	Model         json.RawMessage `json:"model,omitempty"`
	Enabled       bool            `json:"enabled"`
	RememberItems bool            `json:"remember_items"`
	Retry         string          `json:"retry"`
	Version       int64           `json:"version"`
	Triggers      []Trigger       `json:"triggers,omitempty"`
}

// Clone returns an independent defensive copy of r.
func (r Routine) Clone() Routine {
	out := r
	out.Model = cloneRawJSON(r.Model)
	if r.Triggers != nil {
		out.Triggers = make([]Trigger, len(r.Triggers))
		for i, t := range r.Triggers {
			out.Triggers[i] = t.Clone()
		}
	}
	return out
}

// Validate checks structural invariants on r (non-empty ID without pipe
// delimiter, valid optional Model JSON, and valid child Triggers).
func (r Routine) Validate() error {
	id := strings.TrimSpace(r.ID)
	if id == "" {
		return fmt.Errorf("%w: routine id is required", ports.ErrInvalidInput)
	}
	if strings.Contains(id, "|") {
		return fmt.Errorf("%w: routine id must not contain '|'", ports.ErrInvalidInput)
	}
	if len(r.Model) > 0 && !json.Valid(r.Model) {
		return fmt.Errorf("%w: routine model must be valid JSON", ports.ErrInvalidInput)
	}
	for _, t := range r.Triggers {
		if err := t.Validate(); err != nil {
			return err
		}
		if trRoutineID := strings.TrimSpace(t.RoutineID); trRoutineID != "" && trRoutineID != id {
			return fmt.Errorf("%w: trigger routine_id does not match routine id", ports.ErrInvalidInput)
		}
		if rAcct, tAcct := strings.TrimSpace(r.AccountID), strings.TrimSpace(t.AccountID); rAcct != "" && tAcct != "" && rAcct != tAcct {
			return ports.ErrConflict
		}
	}
	return nil
}

// Trigger is the shared domain model for one trigger attached to a Routine.
type Trigger struct {
	ID        string          `json:"id"`
	AccountID string          `json:"account_id"`
	RoutineID string          `json:"routine_id"`
	Kind      TriggerKind     `json:"kind"`
	Spec      json.RawMessage `json:"spec,omitempty"`
}

// Clone returns an independent defensive copy of t.
func (t Trigger) Clone() Trigger {
	out := t
	out.Spec = cloneRawJSON(t.Spec)
	return out
}

// Validate checks structural invariants on t (non-empty ID without pipe
// delimiter, valid TriggerKind when set, and valid optional Spec JSON).
func (t Trigger) Validate() error {
	id := strings.TrimSpace(t.ID)
	if id == "" {
		return fmt.Errorf("%w: trigger id is required", ports.ErrInvalidInput)
	}
	if strings.Contains(id, "|") {
		return fmt.Errorf("%w: trigger id must not contain '|'", ports.ErrInvalidInput)
	}
	if t.Kind != "" && !t.Kind.Valid() {
		return fmt.Errorf("%w: unsupported trigger kind %q", ports.ErrInvalidInput, t.Kind)
	}
	if len(t.Spec) > 0 && !json.Valid(t.Spec) {
		return fmt.Errorf("%w: trigger spec must be valid JSON", ports.ErrInvalidInput)
	}
	return nil
}

// RoutineRun is the shared domain record persisted via ports.FireClaimer
// to enforce at-most-once execution per deterministic FireID.
type RoutineRun struct {
	FireID        string    `json:"fire_id"`
	AccountID     string    `json:"account_id"`
	RoutineID     string    `json:"routine_id"`
	TriggerID     string    `json:"trigger_id"`
	ScheduledAt   time.Time `json:"scheduled_at"`
	Status        RunStatus `json:"status"`
	RunID         *string   `json:"run_id,omitempty"`
	DeviceID      *string   `json:"device_id,omitempty"`
	ReplySentinel string    `json:"reply_sentinel,omitempty"`
	OutputSummary *string   `json:"output_summary,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

// Clone returns an independent defensive copy of r.
func (r RoutineRun) Clone() RoutineRun {
	out := r
	out.RunID = cloneStringPtr(r.RunID)
	out.DeviceID = cloneStringPtr(r.DeviceID)
	out.OutputSummary = cloneStringPtr(r.OutputSummary)
	return out
}

// FireID computes the deterministic 32-character lowercase hex SHA-256 prefix
// that uniquely identifies a routine fire across cloud, host, and companion
// schedulers (docs/spec/DESIGN.md §14, docs/spec/DOMAIN-FLOWS.md F8):
//
//	sha256("<routineID>|<triggerID>|<scheduledAt.UTC().Truncate(time.Minute).Format(time.RFC3339)>|<eventID>")[:32]
//
// Truncating scheduledAt to the UTC minute boundary guarantees that two
// schedulers firing the same clock trigger within the same minute derive the
// exact same fire_id regardless of sub-minute jitter or local time zone.
// Distinct eventID values (such as webhook delivery IDs, body hashes, or watch
// content hashes) yield distinct fire IDs within the same minute.
func FireID(routineID, triggerID string, scheduledAt time.Time, eventID string) string {
	h := sha256.New()
	_, _ = fmt.Fprintf(
		h,
		"%s|%s|%s|%s",
		routineID,
		triggerID,
		scheduledAt.UTC().Truncate(time.Minute).Format(time.RFC3339),
		eventID,
	)
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// Request describes a candidate routine fire to claim and, if won, dispatch.
type Request struct {
	// Routine is the routine being fired. Routine.ID is required.
	Routine Routine

	// Trigger is the trigger that fired. Trigger.ID is required.
	Trigger Trigger

	// ScheduledAt is the fire timestamp. When zero, the Firer's clock.Now()
	// is used. FireID normalizes ScheduledAt to UTC and truncates to the minute.
	ScheduledAt time.Time

	// EventID is the optional trigger event identifier (empty for clock
	// triggers; webhook delivery ID / body hash, email ID, or watch hash for
	// event-driven triggers).
	EventID string

	// InitialStatus optionally overrides the initial RoutineRun.Status stored
	// during ClaimFire (for example StatusDispatched for cloud scheduler fires
	// or StatusPending for queued fires). Defaults to the Firer's initial
	// status (StatusPending).
	InitialStatus RunStatus

	// RunID optionally pre-populates RoutineRun.RunID when known before claim.
	RunID string

	// DeviceID optionally records the target or executing device ULID.
	DeviceID string
}

// Claim carries the winning fire metadata passed to a Dispatcher after
// ClaimFire succeeds.
type Claim struct {
	FireID      string
	AccountID   string
	Routine     Routine
	Trigger     Trigger
	ScheduledAt time.Time
	EventID     string
	Run         RoutineRun
}

// Result reports the outcome of a Fire call.
type Result struct {
	// FireID is the deterministic fire ID computed for the request.
	FireID string

	// Claimed is true iff this caller won the atomic ClaimFire operation.
	Claimed bool

	// Dispatched is true iff Claimed is true and Dispatcher.Dispatch returned nil.
	Dispatched bool

	// Run is a copy of the RoutineRun record constructed for the claim.
	Run RoutineRun
}

// Dispatcher starts or enqueues execution for a claimed routine fire.
// Cloud schedulers enqueue a `routine.fire` command for the bot's lease holder;
// local schedulers start the routine run directly on the device.
type Dispatcher interface {
	Dispatch(ctx context.Context, claim Claim) error
}

// DispatchFunc adapts an ordinary function to the Dispatcher interface.
type DispatchFunc func(ctx context.Context, claim Claim) error

// Dispatch invokes f(ctx, claim).
func (f DispatchFunc) Dispatch(ctx context.Context, claim Claim) error {
	if f == nil {
		return fmt.Errorf("%w: fire dispatch function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, claim)
}

// Option configures a Firer or a package-level Fire call.
type Option func(*firerConfig)

type firerConfig struct {
	clock         ports.Clock
	logger        *slog.Logger
	initialStatus RunStatus
}

// WithClock overrides the clock used for RoutineRun.CreatedAt (and for
// Request.ScheduledAt when zero). Defaults to ports.RealClock.
func WithClock(clock ports.Clock) Option {
	return func(cfg *firerConfig) {
		if clock != nil {
			cfg.clock = clock
		}
	}
}

// WithLogger attaches a structured slog.Logger for `rtn.rtn_fire` events.
func WithLogger(logger *slog.Logger) Option {
	return func(cfg *firerConfig) {
		if logger != nil {
			cfg.logger = logger
		}
	}
}

// WithInitialStatus sets the default RoutineRun.Status recorded during
// ClaimFire when Request.InitialStatus is empty. Defaults to StatusPending.
func WithInitialStatus(status RunStatus) Option {
	return func(cfg *firerConfig) {
		cfg.initialStatus = status
	}
}

// Firer coordinates deterministic FireID computation, atomic ClaimFire
// deduplication through ports.FireClaimer[RoutineRun], and dispatch for the
// single winning caller.
type Firer struct {
	claimer       ports.FireClaimer[RoutineRun]
	dispatcher    Dispatcher
	clock         ports.Clock
	logger        *slog.Logger
	initialStatus RunStatus
}

// New constructs a Firer backed by claimer and dispatcher.
func New(claimer ports.FireClaimer[RoutineRun], dispatcher Dispatcher, opts ...Option) (*Firer, error) {
	if claimer == nil {
		return nil, fmt.Errorf("%w: fire claimer must not be nil", ports.ErrInvalidInput)
	}
	if dispatcher == nil {
		return nil, fmt.Errorf("%w: fire dispatcher must not be nil", ports.ErrInvalidInput)
	}
	if fn, ok := dispatcher.(DispatchFunc); ok && fn == nil {
		return nil, fmt.Errorf("%w: fire dispatcher must not be nil", ports.ErrInvalidInput)
	}
	cfg := firerConfig{
		clock:         ports.RealClock{},
		logger:        slog.New(slog.DiscardHandler),
		initialStatus: StatusPending,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.initialStatus == "" {
		cfg.initialStatus = StatusPending
	}
	if !cfg.initialStatus.Valid() {
		return nil, fmt.Errorf("%w: unsupported initial run status %q", ports.ErrInvalidInput, cfg.initialStatus)
	}
	return &Firer{
		claimer:       claimer,
		dispatcher:    dispatcher,
		clock:         cfg.clock,
		logger:        cfg.logger,
		initialStatus: cfg.initialStatus,
	}, nil
}

// Fire computes FireID(req.Routine.ID, req.Trigger.ID, scheduledAt, req.EventID),
// atomically claims the fire via ports.FireClaimer.ClaimFire, and invokes
// Dispatcher.Dispatch if and only if this caller won the claim.
//
// The caller MUST pass a tenant-scoped context carrying an account ID via
// ports.WithAccount; missing account context returns ports.ErrMissingAccount
// before any claim or dispatch occurs.
func Fire(
	ctx context.Context,
	claimer ports.FireClaimer[RoutineRun],
	dispatcher Dispatcher,
	req Request,
	opts ...Option,
) (Result, error) {
	f, err := New(claimer, dispatcher, opts...)
	if err != nil {
		return Result{}, err
	}
	return f.Fire(ctx, req)
}

// Fire executes the deterministic claim-then-dispatch workflow for req.
func (f *Firer) Fire(ctx context.Context, req Request) (Result, error) {
	if f == nil || f.claimer == nil || f.dispatcher == nil {
		return Result{}, fmt.Errorf("%w: firer, claimer, and dispatcher must not be nil", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Result{}, err
	}

	if err := req.Routine.Validate(); err != nil {
		return Result{}, err
	}
	if err := req.Trigger.Validate(); err != nil {
		return Result{}, err
	}

	routineID := strings.TrimSpace(req.Routine.ID)
	triggerID := strings.TrimSpace(req.Trigger.ID)

	if trRoutineID := strings.TrimSpace(req.Trigger.RoutineID); trRoutineID != "" && trRoutineID != routineID {
		return Result{}, fmt.Errorf("%w: trigger routine_id does not match routine id", ports.ErrInvalidInput)
	}
	if routAcct := strings.TrimSpace(req.Routine.AccountID); routAcct != "" && routAcct != accountID {
		return Result{}, ports.ErrConflict
	}
	if trigAcct := strings.TrimSpace(req.Trigger.AccountID); trigAcct != "" && trigAcct != accountID {
		return Result{}, ports.ErrConflict
	}

	status := req.InitialStatus
	if status == "" {
		status = f.initialStatus
	}
	if status == "" {
		status = StatusPending
	}
	if !status.Valid() {
		return Result{}, fmt.Errorf("%w: unsupported run status %q", ports.ErrInvalidInput, status)
	}

	clock := f.clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	now := clock.Now().UTC()
	scheduledAt := req.ScheduledAt.UTC()
	if scheduledAt.IsZero() {
		scheduledAt = now
	}

	fireID := FireID(routineID, triggerID, scheduledAt, req.EventID)

	run := RoutineRun{
		FireID:      fireID,
		AccountID:   accountID,
		RoutineID:   routineID,
		TriggerID:   triggerID,
		ScheduledAt: scheduledAt,
		Status:      status,
		RunID:       optionalTrimmedPtr(req.RunID),
		DeviceID:    optionalTrimmedPtr(req.DeviceID),
		CreatedAt:   now,
	}

	won, err := f.claimer.ClaimFire(ctx, run.Clone())
	if err != nil {
		f.logOutcome(ctx, accountID, req.Routine.BotID, run, "claim_error")
		return Result{
			FireID:     fireID,
			Claimed:    false,
			Dispatched: false,
			Run:        run.Clone(),
		}, err
	}
	if !won {
		f.logOutcome(ctx, accountID, req.Routine.BotID, run, "duplicate")
		return Result{
			FireID:     fireID,
			Claimed:    false,
			Dispatched: false,
			Run:        run.Clone(),
		}, nil
	}

	routineCopy := req.Routine.Clone()
	routineCopy.ID = routineID
	routineCopy.AccountID = accountID

	triggerCopy := req.Trigger.Clone()
	triggerCopy.ID = triggerID
	triggerCopy.AccountID = accountID
	triggerCopy.RoutineID = routineID

	claim := Claim{
		FireID:      fireID,
		AccountID:   accountID,
		Routine:     routineCopy,
		Trigger:     triggerCopy,
		ScheduledAt: scheduledAt,
		EventID:     req.EventID,
		Run:         run.Clone(),
	}

	if err := f.dispatcher.Dispatch(ctx, claim); err != nil {
		f.logOutcome(ctx, accountID, req.Routine.BotID, run, "dispatch_error")
		return Result{
			FireID:     fireID,
			Claimed:    true,
			Dispatched: false,
			Run:        run.Clone(),
		}, err
	}

	f.logOutcome(ctx, accountID, req.Routine.BotID, run, "dispatched")
	return Result{
		FireID:     fireID,
		Claimed:    true,
		Dispatched: true,
		Run:        run.Clone(),
	}, nil
}

func (f *Firer) logOutcome(ctx context.Context, accountID, botID string, run RoutineRun, outcome string) {
	if f == nil || f.logger == nil {
		return
	}
	runID := ""
	if run.RunID != nil {
		runID = *run.RunID
	}
	f.logger.InfoContext(ctx, "rtn.rtn_fire",
		slog.String("account_id", accountID),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", runID),
		slog.String("routine_id", run.RoutineID),
		slog.String("trigger_id", run.TriggerID),
		slog.String("fire_id", run.FireID),
		slog.String("outcome", outcome),
	)
}

type claimerAdapter[T any] struct {
	claimer ports.FireClaimer[T]
	convert func(RoutineRun) T
}

// AdaptClaimer adapts any concrete ports.FireClaimer[T] (for example
// internal/store/routines.RoutineRunRepo) to ports.FireClaimer[RoutineRun]
// without coupling internal/routines/fire to concrete store models.
func AdaptClaimer[T any](claimer ports.FireClaimer[T], convert func(RoutineRun) T) ports.FireClaimer[RoutineRun] {
	return &claimerAdapter[T]{
		claimer: claimer,
		convert: convert,
	}
}

func (a *claimerAdapter[T]) ClaimFire(ctx context.Context, run RoutineRun) (bool, error) {
	if a == nil || a.claimer == nil || a.convert == nil {
		return false, fmt.Errorf("%w: claimer adapter requires non-nil claimer and converter", ports.ErrInvalidInput)
	}
	return a.claimer.ClaimFire(ctx, a.convert(run.Clone()))
}

func cloneRawJSON(in json.RawMessage) json.RawMessage {
	if in == nil {
		return nil
	}
	return json.RawMessage(slices.Clone(in))
}

func cloneStringPtr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func optionalTrimmedPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
