package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/metric/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CommandTypeRoutineFire is the cloud-to-bot command type enqueued to
	// trigger execution of a claimed routine fire on the bot's lease holder.
	CommandTypeRoutineFire = "routine.fire"

	// EventTopicRoutineFired is the canonical AsyncAPI topic emitted when a
	// routine fire is dispatched.
	EventTopicRoutineFired = string(gen.EventTypeRoutineFired)

	// EventTopicRoutineChanged is the bus topic signaling the cloud scheduler to
	// reload enabled routines after a create, update, pause, or delete.
	EventTopicRoutineChanged = "routine.changed"

	serviceNameCloudScheduler = "hugo-cloud-scheduler"
	schedulerLogEvent         = "rtn.rtn_sched_cloud"
)

// ErrNoLeaseHolder indicates that no active, reachable lease holder currently
// owns the target bot, so the routine fire remains pending until reconnect.
var ErrNoLeaseHolder = errors.New("routines/cloud: no reachable lease holder")

// RunStore persists and atomically claims routine_runs rows keyed by fire_id.
// All operations are tenant-scoped via ports.WithAccount.
type RunStore interface {
	ports.FireClaimer[fire.RoutineRun]
	Get(ctx context.Context, fireID string) (fire.RoutineRun, error)
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[fire.RoutineRun], error)
	Put(ctx context.Context, run fire.RoutineRun) error
}

// LeaseHolder describes the active device holding a bot's writer lease.
type LeaseHolder struct {
	BotID      string
	AccountID  string
	DeviceID   string
	Fence      int64
	ExpiresAt  time.Time
	DeviceKind string
	// ComputerID is non-empty when the lease holder is a cloud companion computer.
	ComputerID string
	// Reachable reports whether the device can currently accept a routine.fire
	// command (or is a companion computer that can be woken via CompanionWaker).
	Reachable bool
	// Sleeping reports whether a companion computer is paused or stopped and
	// must be woken through its provider before dispatching routine.fire.
	Sleeping bool
}

// LeaseResolver resolves the active lease holder for botID within the tenant
// account attached to ctx. Returning ErrNoLeaseHolder or ports.ErrNotFound
// causes the fire to remain pending for reconnect reconciliation.
type LeaseResolver interface {
	ResolveLeaseHolder(ctx context.Context, botID string) (LeaseHolder, error)
}

// LeaseResolverFunc adapts a function to LeaseResolver.
type LeaseResolverFunc func(ctx context.Context, botID string) (LeaseHolder, error)

// ResolveLeaseHolder invokes f(ctx, botID).
func (f LeaseResolverFunc) ResolveLeaseHolder(ctx context.Context, botID string) (LeaseHolder, error) {
	if f == nil {
		return LeaseHolder{}, ErrNoLeaseHolder
	}
	return f(ctx, botID)
}

// CompanionWaker wakes a sleeping companion computer through its provider
// before dispatching a routine.fire command. Satisfied directly by
// *internal/computer/lifecycle.Manager (PROV-LIFECYCLE).
type CompanionWaker interface {
	Wake(ctx context.Context, computerID string) (ports.Endpoint, error)
}

// CompanionWakerFunc adapts a function to CompanionWaker.
type CompanionWakerFunc func(ctx context.Context, computerID string) (ports.Endpoint, error)

// Wake invokes f(ctx, computerID).
func (f CompanionWakerFunc) Wake(ctx context.Context, computerID string) (ports.Endpoint, error) {
	if f == nil {
		return ports.Endpoint{}, ports.ErrProviderUnavailable
	}
	return f(ctx, computerID)
}

// RoutineFireCommand is the JSON payload carried by `routine.fire` commands
// enqueued via ports.Commands.Enqueue. It never carries secrets or credentials.
type RoutineFireCommand struct {
	FireID          string           `json:"fire_id"`
	RoutineID       string           `json:"routine_id"`
	TriggerID       string           `json:"trigger_id"`
	BotID           string           `json:"bot_id"`
	TriggerKind     fire.TriggerKind `json:"trigger_kind"`
	ScheduledAt     time.Time        `json:"scheduled_at"`
	EventID         string           `json:"event_id,omitempty"`
	Fence           int64            `json:"fence"`
	Late            bool             `json:"late,omitempty"`
	LatenessSeconds float64          `json:"lateness_seconds,omitempty"`
	Payload         json.RawMessage  `json:"payload,omitempty"`
}

// DispatchRequest describes one candidate routine fire handled by Dispatcher.
type DispatchRequest struct {
	Routine     fire.Routine
	Trigger     fire.Trigger
	ScheduledAt time.Time
	EventID     string
	Payload     json.RawMessage
}

// DispatchResult reports the outcome of claiming and dispatching a routine fire.
type DispatchResult struct {
	FireID        string
	Claimed       bool
	Dispatched    bool
	WokeCompanion bool
	Reported      bool
	Status        fire.RunStatus
	DeviceID      string
	Fence         int64
	Command       ports.Command
	Run           fire.RoutineRun
	Lateness      time.Duration
}

// DispatcherConfig configures a cloud routine Dispatcher.
type DispatcherConfig struct {
	// Runs persists and atomically claims routine_runs rows (required).
	Runs RunStore

	// Leases resolves the active lease holder for each bot (required).
	Leases LeaseResolver

	// Commands enqueues ordered `routine.fire` commands to target devices (required).
	Commands ports.Commands

	// Waker wakes sleeping companion computers before dispatch (optional when
	// no companion computers are used; required to wake Sleeping lease holders).
	Waker CompanionWaker

	// Bus publishes canonical routine.fired and routine.run.finished EventEnvelopes.
	Bus ports.Bus

	// LateReporter receives skipped_late reports for owner/chat notification.
	LateReporter LateReporter

	// Clock controls timestamps and lateness computation. Defaults to ports.RealClock.
	Clock ports.Clock

	// Meter provides OTel instruments (hugo.routine.fires, hugo.routine.fire.lateness).
	// Defaults to a noop meter.
	Meter metric.Meter

	// Logger receives secret-safe rtn.rtn_sched_cloud structured logs.
	// Defaults to slog.New(slog.DiscardHandler).
	Logger *slog.Logger
}

// Dispatcher claims deterministic routine fires via internal/routines/fire,
// writes routine_runs rows, resolves the bot's lease holder, wakes sleeping
// companions through their provider, enqueues `routine.fire` commands, handles
// offline pending queueing, and enforces lateness windows.
type Dispatcher struct {
	runs         RunStore
	leases       LeaseResolver
	commands     ports.Commands
	waker        CompanionWaker
	bus          ports.Bus
	lateReporter LateReporter
	clock        ports.Clock
	logger       *slog.Logger

	firesCounter telemetry.Int64Counter
	latenessHist telemetry.Float64Histogram

	eventSeq atomic.Int64

	inFlightMu sync.Mutex
	inFlight   map[string]*fireLockEntry
}

type fireLockEntry struct {
	mu   sync.Mutex
	refs int
}

// NewDispatcher constructs a cloud routine Dispatcher from cfg.
func NewDispatcher(cfg DispatcherConfig) (*Dispatcher, error) {
	if cfg.Runs == nil {
		return nil, fmt.Errorf("%w: dispatcher requires non-nil RunStore", ports.ErrInvalidInput)
	}
	if cfg.Leases == nil {
		return nil, fmt.Errorf("%w: dispatcher requires non-nil LeaseResolver", ports.ErrInvalidInput)
	}
	if cfg.Commands == nil {
		return nil, fmt.Errorf("%w: dispatcher requires non-nil ports.Commands", ports.ErrInvalidInput)
	}

	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	meter := cfg.Meter
	if meter == nil {
		meter = noop.NewMeterProvider().Meter("hugo.routines.cloud")
	}

	firesCounter, err := telemetry.NewRoutineFires(meter)
	if err != nil {
		return nil, fmt.Errorf("routines/cloud: create hugo.routine.fires counter: %w", err)
	}
	latenessHist, err := telemetry.NewRoutineFireLateness(meter)
	if err != nil {
		return nil, fmt.Errorf("routines/cloud: create hugo.routine.fire.lateness histogram: %w", err)
	}

	return &Dispatcher{
		runs:         cfg.Runs,
		leases:       cfg.Leases,
		commands:     cfg.Commands,
		waker:        cfg.Waker,
		bus:          cfg.Bus,
		lateReporter: cfg.LateReporter,
		clock:        clock,
		logger:       logger,
		firesCounter: firesCounter,
		latenessHist: latenessHist,
		inFlight:     make(map[string]*fireLockEntry),
	}, nil
}

// Fire atomically claims req's deterministic fire_id via internal/routines/fire,
// evaluates its lateness window, and either:
//   - records `skipped_late` and reports it without running (when beyond window),
//   - leaves the claimed row `pending` (when no lease holder is reachable), or
//   - wakes a sleeping companion (if applicable), enqueues `routine.fire`, and
//     records the row `dispatched`.
func (d *Dispatcher) Fire(ctx context.Context, req DispatchRequest) (DispatchResult, error) {
	if d == nil || d.runs == nil || d.leases == nil || d.commands == nil {
		return DispatchResult{}, fmt.Errorf("%w: dispatcher is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return DispatchResult{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return DispatchResult{}, err
	}
	if err := req.Routine.Validate(); err != nil {
		return DispatchResult{}, err
	}
	if err := req.Trigger.Validate(); err != nil {
		return DispatchResult{}, err
	}
	if strings.TrimSpace(req.Routine.BotID) == "" {
		return DispatchResult{}, fmt.Errorf("%w: routine bot_id is required", ports.ErrInvalidInput)
	}
	if len(req.Payload) > 0 && !json.Valid(req.Payload) {
		return DispatchResult{}, fmt.Errorf("%w: dispatch payload must be valid JSON", ports.ErrInvalidInput)
	}

	now := d.clock.Now().UTC()
	scheduledAt := req.ScheduledAt.UTC()
	if scheduledAt.IsZero() {
		scheduledAt = now
	}

	window, err := LatenessWindowFromTrigger(req.Trigger)
	if err != nil {
		return DispatchResult{}, err
	}
	eval, err := EvaluateLateness(req.Trigger.Kind, scheduledAt, now, window)
	if err != nil {
		return DispatchResult{}, err
	}

	initialStatus := fire.StatusPending
	if eval.TooLate {
		initialStatus = fire.StatusSkippedLate
	}

	// Guard the deterministic fire_id across ClaimFire and dispatch so a
	// concurrent ReconcilePending scan cannot observe a half-dispatched
	// pending row and double-enqueue routine.fire.
	fireID := fire.FireID(req.Routine.ID, req.Trigger.ID, scheduledAt, req.EventID)
	unlockFire := d.lockFire(fireID)
	defer unlockFire()

	var out DispatchResult
	var dispatchErr error

	firer, err := fire.New(
		d.runs,
		fire.DispatchFunc(func(callCtx context.Context, claim fire.Claim) error {
			if eval.TooLate {
				out, dispatchErr = d.recordSkippedLate(callCtx, accountID, claim.Routine, claim.Trigger, claim.Run, eval)
				out.Claimed = true
				return dispatchErr
			}
			out, dispatchErr = d.dispatchToLeaseHolder(callCtx, claim, eval, req.Payload)
			out.Claimed = true
			return dispatchErr
		}),
		fire.WithClock(d.clock),
		fire.WithLogger(d.logger),
		fire.WithInitialStatus(initialStatus),
	)
	if err != nil {
		return DispatchResult{}, err
	}

	fireRes, err := firer.Fire(ctx, fire.Request{
		Routine:       req.Routine,
		Trigger:       req.Trigger,
		ScheduledAt:   scheduledAt,
		EventID:       req.EventID,
		InitialStatus: initialStatus,
	})
	if err != nil {
		if out.FireID == "" {
			out.FireID = fireRes.FireID
			out.Claimed = fireRes.Claimed
			out.Run = fireRes.Run
			out.Status = fireRes.Run.Status
			out.Lateness = eval.Lateness
		}
		if !fireRes.Claimed {
			d.recordFireMetrics(ctx, "error", req.Trigger.Kind, eval.Lateness)
		}
		return out, err
	}
	if !fireRes.Claimed {
		d.recordFireMetrics(ctx, "duplicate", req.Trigger.Kind, eval.Lateness)
		d.logOutcome(ctx, accountID, req.Routine.BotID, fireRes.Run, "duplicate", "", req.Trigger.Kind, eval.Lateness)
		return DispatchResult{
			FireID:   fireRes.FireID,
			Claimed:  false,
			Status:   fireRes.Run.Status,
			Run:      fireRes.Run,
			Lateness: eval.Lateness,
		}, nil
	}
	return out, nil
}

func (d *Dispatcher) dispatchToLeaseHolder(
	ctx context.Context,
	claim fire.Claim,
	eval LatenessEvaluation,
	payload json.RawMessage,
) (DispatchResult, error) {
	botID := strings.TrimSpace(claim.Routine.BotID)
	holder, err := d.leases.ResolveLeaseHolder(ctx, botID)
	if err != nil {
		if errors.Is(err, ErrNoLeaseHolder) || errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrBotOffline) {
			d.recordFireMetrics(ctx, "pending", claim.Trigger.Kind, eval.Lateness)
			d.logOutcome(ctx, claim.AccountID, botID, claim.Run, "pending", "", claim.Trigger.Kind, eval.Lateness)
			return DispatchResult{
				FireID:   claim.FireID,
				Status:   fire.StatusPending,
				Run:      claim.Run.Clone(),
				Lateness: eval.Lateness,
			}, nil
		}
		d.recordFireMetrics(ctx, "error", claim.Trigger.Kind, eval.Lateness)
		return DispatchResult{
			FireID:   claim.FireID,
			Status:   claim.Run.Status,
			Run:      claim.Run.Clone(),
			Lateness: eval.Lateness,
		}, err
	}

	if holder.AccountID != "" && holder.AccountID != claim.AccountID {
		d.recordFireMetrics(ctx, "error", claim.Trigger.Kind, eval.Lateness)
		return DispatchResult{
			FireID:   claim.FireID,
			Status:   claim.Run.Status,
			Run:      claim.Run.Clone(),
			Lateness: eval.Lateness,
		}, ports.ErrConflict
	}

	now := d.clock.Now().UTC()
	leaseExpired := !holder.ExpiresAt.IsZero() && !holder.ExpiresAt.After(now)
	deviceID := strings.TrimSpace(holder.DeviceID)
	if deviceID == "" || leaseExpired || (!holder.Reachable && !(holder.Sleeping && holder.ComputerID != "")) {
		d.recordFireMetrics(ctx, "pending", claim.Trigger.Kind, eval.Lateness)
		d.logOutcome(ctx, claim.AccountID, botID, claim.Run, "pending", deviceID, claim.Trigger.Kind, eval.Lateness)
		return DispatchResult{
			FireID:   claim.FireID,
			Status:   fire.StatusPending,
			Run:      claim.Run.Clone(),
			Lateness: eval.Lateness,
		}, nil
	}

	wokeCompanion := false
	if holder.Sleeping && strings.TrimSpace(holder.ComputerID) != "" {
		if d.waker == nil {
			d.recordFireMetrics(ctx, "pending", claim.Trigger.Kind, eval.Lateness)
			d.logOutcome(ctx, claim.AccountID, botID, claim.Run, "wake_unavailable", deviceID, claim.Trigger.Kind, eval.Lateness)
			return DispatchResult{
				FireID:   claim.FireID,
				Status:   fire.StatusPending,
				Run:      claim.Run.Clone(),
				Lateness: eval.Lateness,
			}, nil
		}
		if _, err := d.waker.Wake(ctx, strings.TrimSpace(holder.ComputerID)); err != nil {
			if errors.Is(err, ports.ErrBotOffline) ||
				errors.Is(err, ports.ErrProviderUnavailable) ||
				errors.Is(err, ports.ErrComputerNotFound) {
				d.recordFireMetrics(ctx, "pending", claim.Trigger.Kind, eval.Lateness)
				d.logOutcome(ctx, claim.AccountID, botID, claim.Run, "wake_deferred", deviceID, claim.Trigger.Kind, eval.Lateness)
				return DispatchResult{
					FireID:   claim.FireID,
					Status:   fire.StatusPending,
					Run:      claim.Run.Clone(),
					Lateness: eval.Lateness,
				}, nil
			}
			d.recordFireMetrics(ctx, "error", claim.Trigger.Kind, eval.Lateness)
			return DispatchResult{
				FireID:   claim.FireID,
				Status:   claim.Run.Status,
				Run:      claim.Run.Clone(),
				Lateness: eval.Lateness,
			}, fmt.Errorf("routines/cloud: wake companion %s: %w", holder.ComputerID, err)
		}
		wokeCompanion = true
	}

	cmdPayload := RoutineFireCommand{
		FireID:          claim.FireID,
		RoutineID:       claim.Routine.ID,
		TriggerID:       claim.Trigger.ID,
		BotID:           botID,
		TriggerKind:     claim.Trigger.Kind,
		ScheduledAt:     claim.ScheduledAt.UTC(),
		EventID:         claim.EventID,
		Fence:           holder.Fence,
		Late:            eval.Late,
		LatenessSeconds: eval.Lateness.Seconds(),
		Payload:         slices.Clone(payload),
	}
	encoded, err := json.Marshal(cmdPayload)
	if err != nil {
		d.recordFireMetrics(ctx, "error", claim.Trigger.Kind, eval.Lateness)
		return DispatchResult{
			FireID:   claim.FireID,
			Status:   claim.Run.Status,
			Run:      claim.Run.Clone(),
			Lateness: eval.Lateness,
		}, fmt.Errorf("routines/cloud: marshal routine.fire command: %w", err)
	}

	cmd, err := d.commands.Enqueue(ctx, deviceID, CommandTypeRoutineFire, encoded)
	if err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			d.recordFireMetrics(ctx, "pending", claim.Trigger.Kind, eval.Lateness)
			d.logOutcome(ctx, claim.AccountID, botID, claim.Run, "pending", deviceID, claim.Trigger.Kind, eval.Lateness)
			return DispatchResult{
				FireID:   claim.FireID,
				Status:   fire.StatusPending,
				Run:      claim.Run.Clone(),
				Lateness: eval.Lateness,
			}, nil
		}
		d.recordFireMetrics(ctx, "error", claim.Trigger.Kind, eval.Lateness)
		return DispatchResult{
			FireID:   claim.FireID,
			Status:   claim.Run.Status,
			Run:      claim.Run.Clone(),
			Lateness: eval.Lateness,
		}, fmt.Errorf("routines/cloud: enqueue routine.fire command: %w", err)
	}

	updated := claim.Run.Clone()
	updated.AccountID = claim.AccountID
	updated.Status = fire.StatusDispatched
	devCopy := deviceID
	updated.DeviceID = &devCopy
	if err := d.runs.Put(ctx, updated); err != nil {
		d.recordFireMetrics(ctx, "error", claim.Trigger.Kind, eval.Lateness)
		return DispatchResult{
			FireID:        claim.FireID,
			Dispatched:    true,
			WokeCompanion: wokeCompanion,
			Status:        fire.StatusDispatched,
			DeviceID:      deviceID,
			Fence:         holder.Fence,
			Command:       cmd,
			Run:           updated,
			Lateness:      eval.Lateness,
		}, err
	}

	if err := d.publishFiredEvent(ctx, claim.AccountID, botID, deviceID, holder.Fence, updated, d.clock.Now().UTC()); err != nil {
		return DispatchResult{
			FireID:        claim.FireID,
			Dispatched:    true,
			WokeCompanion: wokeCompanion,
			Status:        fire.StatusDispatched,
			DeviceID:      deviceID,
			Fence:         holder.Fence,
			Command:       cmd,
			Run:           updated,
			Lateness:      eval.Lateness,
		}, err
	}

	metricResult := "dispatched"
	if eval.Late {
		metricResult = "dispatched_late"
	}
	d.recordFireMetrics(ctx, metricResult, claim.Trigger.Kind, eval.Lateness)
	d.logOutcome(ctx, claim.AccountID, botID, updated, metricResult, deviceID, claim.Trigger.Kind, eval.Lateness)

	return DispatchResult{
		FireID:        claim.FireID,
		Dispatched:    true,
		WokeCompanion: wokeCompanion,
		Status:        fire.StatusDispatched,
		DeviceID:      deviceID,
		Fence:         holder.Fence,
		Command:       cmd,
		Run:           updated,
		Lateness:      eval.Lateness,
	}, nil
}

func (d *Dispatcher) publishFiredEvent(
	ctx context.Context,
	accountID, botID, deviceID string,
	fence int64,
	run fire.RoutineRun,
	at time.Time,
) error {
	if d.bus == nil {
		return nil
	}
	env := gen.EventEnvelope{
		Type:      EventTopicRoutineFired,
		AccountID: accountID,
		DeviceID:  deviceID,
		Seq:       d.eventSeq.Add(1),
		Fence:     fence,
		At:        at.UTC(),
		BotID:     botID,
	}
	ev := gen.RoutineFiredEvent{
		FireID:      run.FireID,
		RoutineID:   run.RoutineID,
		Status:      string(run.Status),
		ScheduledAt: run.ScheduledAt.UTC().Format(time.RFC3339),
		TriggerID:   run.TriggerID,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return fmt.Errorf("routines/cloud: encode routine.fired event: %w", err)
	}
	if err := d.bus.Publish(ctx, EventTopicRoutineFired, payload); err != nil {
		return fmt.Errorf("routines/cloud: publish routine.fired event: %w", err)
	}
	return nil
}

func (d *Dispatcher) lockFire(fireID string) func() {
	d.inFlightMu.Lock()
	entry, exists := d.inFlight[fireID]
	if !exists {
		entry = &fireLockEntry{}
		d.inFlight[fireID] = entry
	}
	entry.refs++
	d.inFlightMu.Unlock()

	entry.mu.Lock()
	return func() {
		d.releaseFireEntry(fireID, entry)
	}
}

func (d *Dispatcher) tryLockFire(fireID string) bool {
	d.inFlightMu.Lock()
	defer d.inFlightMu.Unlock()
	entry, exists := d.inFlight[fireID]
	if !exists {
		entry = &fireLockEntry{}
		entry.mu.Lock()
		entry.refs = 1
		d.inFlight[fireID] = entry
		return true
	}
	if !entry.mu.TryLock() {
		return false
	}
	entry.refs++
	return true
}

func (d *Dispatcher) unlockFire(fireID string) {
	d.inFlightMu.Lock()
	entry, exists := d.inFlight[fireID]
	if !exists {
		d.inFlightMu.Unlock()
		return
	}
	d.inFlightMu.Unlock()
	d.releaseFireEntry(fireID, entry)
}

func (d *Dispatcher) releaseFireEntry(fireID string, entry *fireLockEntry) {
	d.inFlightMu.Lock()
	entry.mu.Unlock()
	entry.refs--
	if entry.refs == 0 && d.inFlight[fireID] == entry {
		delete(d.inFlight, fireID)
	}
	d.inFlightMu.Unlock()
}

// RunStoreBackend is the minimal concrete store interface adapted by
// AdaptRunStore (satisfied by *internal/store/routines.RoutineRunRepo).
type RunStoreBackend[T any] interface {
	ports.FireClaimer[T]
	ports.Repo[T]
}

type adaptedRunStore[T any] struct {
	backend RunStoreBackend[T]
	toRow   func(fire.RoutineRun) T
	fromRow func(T) fire.RoutineRun
}

// AdaptRunStore adapts any concrete store repository implementing
// RunStoreBackend[T] (such as *internal/store/routines.RoutineRunRepo) to
// RunStore without coupling internal/routines/cloud to concrete SQL models.
func AdaptRunStore[T any](
	backend RunStoreBackend[T],
	toRow func(fire.RoutineRun) T,
	fromRow func(T) fire.RoutineRun,
) (RunStore, error) {
	if backend == nil || toRow == nil || fromRow == nil {
		return nil, fmt.Errorf("%w: AdaptRunStore requires non-nil backend, toRow, and fromRow", ports.ErrInvalidInput)
	}
	return &adaptedRunStore[T]{
		backend: backend,
		toRow:   toRow,
		fromRow: fromRow,
	}, nil
}

func (a *adaptedRunStore[T]) ClaimFire(ctx context.Context, run fire.RoutineRun) (bool, error) {
	return a.backend.ClaimFire(ctx, a.toRow(run.Clone()))
}

func (a *adaptedRunStore[T]) Get(ctx context.Context, fireID string) (fire.RoutineRun, error) {
	row, err := a.backend.Get(ctx, fireID)
	if err != nil {
		return fire.RoutineRun{}, err
	}
	return a.fromRow(row), nil
}

func (a *adaptedRunStore[T]) List(ctx context.Context, opts ports.ListOpts) (ports.Page[fire.RoutineRun], error) {
	page, err := a.backend.List(ctx, opts)
	if err != nil {
		return ports.Page[fire.RoutineRun]{}, err
	}
	items := make([]fire.RoutineRun, len(page.Items))
	for i, row := range page.Items {
		items[i] = a.fromRow(row)
	}
	return ports.Page[fire.RoutineRun]{
		Items:      items,
		NextCursor: page.NextCursor,
	}, nil
}

func (a *adaptedRunStore[T]) Put(ctx context.Context, run fire.RoutineRun) error {
	return a.backend.Put(ctx, a.toRow(run.Clone()))
}
