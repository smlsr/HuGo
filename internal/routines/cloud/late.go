// Package cloud implements HUGO's cloud routine scheduler, lease-holder
// dispatcher, companion wake integration, and lateness window reconciliation
// (docs/spec/DESIGN.md §14, docs/spec/DOMAIN-FLOWS.md F8).
package cloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultScheduleLatenessWindow is the default catch-up window for cron
	// schedule triggers (1 hour, docs/spec/DESIGN.md §14).
	DefaultScheduleLatenessWindow = fire.DefaultScheduleLatenessWindow

	// DefaultOnceLatenessWindow is the default catch-up window for one-shot
	// `once` triggers (24 hours, docs/spec/DESIGN.md §14).
	DefaultOnceLatenessWindow = fire.DefaultOnceLatenessWindow

	// EventTopicRoutineRunFinished is the canonical AsyncAPI topic published
	// when a routine fire finishes (including skipped_late).
	EventTopicRoutineRunFinished = string(gen.EventTypeRoutineRunFinished)
)

// LatenessEvaluation captures the computed lateness and catch-up verdict for a
// candidate or pending routine fire.
type LatenessEvaluation struct {
	// ScheduledAt is the UTC scheduled fire timestamp.
	ScheduledAt time.Time

	// EvaluatedAt is the UTC timestamp when lateness was evaluated.
	EvaluatedAt time.Time

	// Lateness is EvaluatedAt - ScheduledAt clamped to >= 0.
	Lateness time.Duration

	// Window is the effective lateness window applied to this trigger.
	Window time.Duration

	// TooLate is true iff Lateness > Window (must be recorded skipped_late and
	// reported, never run).
	TooLate bool

	// Late is true iff Lateness > 0 and !TooLate (catch-up run within window).
	Late bool
}

// SkippedLateReport carries the structured report emitted when a routine fire
// exceeds its lateness window and is marked skipped_late instead of running.
type SkippedLateReport struct {
	AccountID   string           `json:"account_id"`
	BotID       string           `json:"bot_id"`
	RoutineID   string           `json:"routine_id"`
	RoutineName string           `json:"routine_name,omitempty"`
	TriggerID   string           `json:"trigger_id"`
	TriggerKind fire.TriggerKind `json:"trigger_kind"`
	FireID      string           `json:"fire_id"`
	ScheduledAt time.Time        `json:"scheduled_at"`
	EvaluatedAt time.Time        `json:"evaluated_at"`
	Lateness    time.Duration    `json:"lateness"`
	Window      time.Duration    `json:"window"`
	Status      fire.RunStatus   `json:"status"`
}

// LateReporter receives skipped_late reports for owner/chat notification.
type LateReporter interface {
	ReportSkippedLate(ctx context.Context, report SkippedLateReport) error
}

// LateReporterFunc adapts a function to LateReporter.
type LateReporterFunc func(ctx context.Context, report SkippedLateReport) error

// ReportSkippedLate invokes f(ctx, report).
func (f LateReporterFunc) ReportSkippedLate(ctx context.Context, report SkippedLateReport) error {
	if f == nil {
		return nil
	}
	return f(ctx, report)
}

// DefaultWindowForKind returns the canonical lateness catch-up window for kind
// (1 hour for schedule triggers, 24 hours for once triggers).
func DefaultWindowForKind(kind fire.TriggerKind) time.Duration {
	switch kind {
	case fire.TriggerOnce:
		return DefaultOnceLatenessWindow
	case fire.TriggerSchedule:
		return DefaultScheduleLatenessWindow
	default:
		return DefaultScheduleLatenessWindow
	}
}

type triggerLatenessSpec struct {
	LatenessWindow        string `json:"lateness_window,omitempty"`
	LatenessWindowSeconds *int64 `json:"lateness_window_seconds,omitempty"`
}

// LatenessWindowFromTrigger resolves the effective lateness window for trigger,
// honouring optional `lateness_window` (Go duration string) or
// `lateness_window_seconds` overrides in trigger.Spec and falling back to
// DefaultWindowForKind(trigger.Kind).
func LatenessWindowFromTrigger(trigger fire.Trigger) (time.Duration, error) {
	if len(trigger.Spec) == 0 {
		return DefaultWindowForKind(trigger.Kind), nil
	}
	var spec triggerLatenessSpec
	if err := json.Unmarshal(trigger.Spec, &spec); err != nil {
		return 0, fmt.Errorf("%w: invalid trigger spec json", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(spec.LatenessWindow) != "" {
		d, err := time.ParseDuration(strings.TrimSpace(spec.LatenessWindow))
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("%w: lateness_window must be a positive duration", ports.ErrInvalidInput)
		}
		return d, nil
	}
	if spec.LatenessWindowSeconds != nil {
		if *spec.LatenessWindowSeconds <= 0 {
			return 0, fmt.Errorf("%w: lateness_window_seconds must be positive", ports.ErrInvalidInput)
		}
		return time.Duration(*spec.LatenessWindowSeconds) * time.Second, nil
	}
	return DefaultWindowForKind(trigger.Kind), nil
}

// EvaluateLateness compares evaluatedAt against scheduledAt using windowOverride
// when positive or DefaultWindowForKind(kind) otherwise.
//
// A fire is within window when Lateness <= Window and skipped_late strictly
// when Lateness > Window. Negative clock skew is clamped to 0.
func EvaluateLateness(
	kind fire.TriggerKind,
	scheduledAt, evaluatedAt time.Time,
	windowOverride time.Duration,
) (LatenessEvaluation, error) {
	if windowOverride < 0 {
		return LatenessEvaluation{}, fmt.Errorf("%w: lateness window must not be negative", ports.ErrInvalidInput)
	}
	window := windowOverride
	if window == 0 {
		window = DefaultWindowForKind(kind)
	}

	schedUTC := scheduledAt.UTC()
	evalUTC := evaluatedAt.UTC()
	lateness := evalUTC.Sub(schedUTC)
	if lateness < 0 {
		lateness = 0
	}

	tooLate := lateness > window
	return LatenessEvaluation{
		ScheduledAt: schedUTC,
		EvaluatedAt: evalUTC,
		Lateness:    lateness,
		Window:      window,
		TooLate:     tooLate,
		Late:        !tooLate && lateness > 0,
	}, nil
}

// RoutineLookup resolves a routine by ID within the tenant account carried on ctx.
type RoutineLookup interface {
	LookupRoutine(ctx context.Context, routineID string) (fire.Routine, bool, error)
}

// RoutineLookupFunc adapts a function to RoutineLookup.
type RoutineLookupFunc func(ctx context.Context, routineID string) (fire.Routine, bool, error)

// LookupRoutine invokes f(ctx, routineID).
func (f RoutineLookupFunc) LookupRoutine(ctx context.Context, routineID string) (fire.Routine, bool, error) {
	if f == nil {
		return fire.Routine{}, false, nil
	}
	return f(ctx, routineID)
}

// ReconcilePending scans pending routine_runs for the tenant account on ctx
// (optionally filtered to routines owned by botID when non-empty) after a
// device reconnects.
//
// For each pending run:
//   - If its routine was deleted or disabled, it is marked `skipped` and never run.
//   - If now - scheduled_at > lateness window, it is marked `skipped_late`,
//     reported via Bus (`routine.run.finished`) and LateReporter, recorded in
//     OTel metrics, and never run.
//   - If within the lateness window and a lease holder is reachable (waking a
//     sleeping companion if needed), `routine.fire` is enqueued and the row is
//     transitioned to `dispatched`.
func (d *Dispatcher) ReconcilePending(
	ctx context.Context,
	botID string,
	lookup RoutineLookup,
) ([]DispatchResult, error) {
	if d == nil || d.runs == nil || d.leases == nil || d.commands == nil {
		return nil, fmt.Errorf("%w: dispatcher is not properly initialized", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if lookup == nil {
		return nil, fmt.Errorf("%w: routine lookup is required", ports.ErrInvalidInput)
	}

	targetBot := strings.TrimSpace(botID)
	var results []DispatchResult
	cursor := ""

	for {
		page, err := d.runs.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
			Filter: map[string]string{"status": string(fire.StatusPending)},
		})
		if err != nil {
			return results, err
		}

		for _, run := range page.Items {
			if run.Status != fire.StatusPending {
				continue
			}
			routine, ok, err := lookup.LookupRoutine(ctx, run.RoutineID)
			if err != nil {
				return results, err
			}
			if !ok {
				if targetBot != "" {
					continue
				}
				if !d.tryLockFire(run.FireID) {
					continue
				}
				current, getErr := d.runs.Get(ctx, run.FireID)
				if getErr != nil {
					d.unlockFire(run.FireID)
					if errors.Is(getErr, ports.ErrNotFound) {
						continue
					}
					return results, getErr
				}
				if current.Status != fire.StatusPending {
					d.unlockFire(run.FireID)
					continue
				}
				res, markErr := d.markPendingSkipped(ctx, accountID, "", current, "routine_missing")
				d.unlockFire(run.FireID)
				if markErr != nil {
					return results, markErr
				}
				results = append(results, res)
				continue
			}
			if routine.AccountID != "" && routine.AccountID != accountID {
				continue
			}
			if targetBot != "" && routine.BotID != targetBot {
				continue
			}

			trigger := findTriggerByID(routine, run.TriggerID)
			res, err := d.reconcileOnePending(ctx, accountID, routine, trigger, run)
			if err != nil {
				return results, err
			}
			if res.FireID != "" {
				results = append(results, res)
			}
		}

		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}

	return results, nil
}

func (d *Dispatcher) reconcileOnePending(
	ctx context.Context,
	accountID string,
	routine fire.Routine,
	trigger fire.Trigger,
	candidate fire.RoutineRun,
) (DispatchResult, error) {
	if !d.tryLockFire(candidate.FireID) {
		return DispatchResult{}, nil
	}
	defer d.unlockFire(candidate.FireID)

	// Re-read authoritative state inside per-fire lock so concurrent reconnects
	// or a local scheduler sync that already completed the run never double-run.
	current, err := d.runs.Get(ctx, candidate.FireID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return DispatchResult{}, nil
		}
		return DispatchResult{}, err
	}
	if current.Status != fire.StatusPending {
		return DispatchResult{}, nil
	}

	window, err := LatenessWindowFromTrigger(trigger)
	if err != nil {
		window = DefaultWindowForKind(trigger.Kind)
	}

	now := d.clock.Now().UTC()
	eval, err := EvaluateLateness(trigger.Kind, current.ScheduledAt, now, window)
	if err != nil {
		return DispatchResult{}, err
	}

	if eval.TooLate {
		return d.recordSkippedLate(ctx, accountID, routine, trigger, current, eval)
	}

	if !routine.Enabled {
		return d.markPendingSkipped(ctx, accountID, routine.BotID, current, "routine_disabled")
	}

	claim := fire.Claim{
		FireID:      current.FireID,
		AccountID:   accountID,
		Routine:     routine.Clone(),
		Trigger:     trigger.Clone(),
		ScheduledAt: current.ScheduledAt,
		Run:         current.Clone(),
	}
	return d.dispatchToLeaseHolder(ctx, claim, eval, nil)
}

func (d *Dispatcher) markPendingSkipped(
	ctx context.Context,
	accountID, botID string,
	run fire.RoutineRun,
	reason string,
) (DispatchResult, error) {
	updated := run.Clone()
	updated.AccountID = accountID
	updated.Status = fire.StatusSkipped
	if err := d.runs.Put(ctx, updated); err != nil {
		return DispatchResult{}, err
	}
	d.logOutcome(ctx, accountID, botID, updated, reason, "", "", 0)
	return DispatchResult{
		FireID:  updated.FireID,
		Claimed: false,
		Status:  fire.StatusSkipped,
		Run:     updated,
	}, nil
}

func (d *Dispatcher) recordSkippedLate(
	ctx context.Context,
	accountID string,
	routine fire.Routine,
	trigger fire.Trigger,
	run fire.RoutineRun,
	eval LatenessEvaluation,
) (DispatchResult, error) {
	updated := run.Clone()
	updated.AccountID = accountID
	updated.Status = fire.StatusSkippedLate
	if err := d.runs.Put(ctx, updated); err != nil {
		return DispatchResult{}, err
	}

	report := SkippedLateReport{
		AccountID:   accountID,
		BotID:       strings.TrimSpace(routine.BotID),
		RoutineID:   updated.RoutineID,
		RoutineName: routine.Name,
		TriggerID:   updated.TriggerID,
		TriggerKind: trigger.Kind,
		FireID:      updated.FireID,
		ScheduledAt: eval.ScheduledAt,
		EvaluatedAt: eval.EvaluatedAt,
		Lateness:    eval.Lateness,
		Window:      eval.Window,
		Status:      fire.StatusSkippedLate,
	}

	if err := d.publishSkippedLateEvent(ctx, report); err != nil {
		return DispatchResult{
			FireID:   updated.FireID,
			Status:   fire.StatusSkippedLate,
			Run:      updated,
			Lateness: eval.Lateness,
		}, err
	}
	if d.lateReporter != nil {
		if err := d.lateReporter.ReportSkippedLate(ctx, report); err != nil {
			return DispatchResult{
				FireID:   updated.FireID,
				Status:   fire.StatusSkippedLate,
				Run:      updated,
				Lateness: eval.Lateness,
			}, err
		}
	}

	d.recordFireMetrics(ctx, "skipped_late", trigger.Kind, eval.Lateness)
	d.logOutcome(ctx, accountID, routine.BotID, updated, "skipped_late", "", trigger.Kind, eval.Lateness)

	return DispatchResult{
		FireID:   updated.FireID,
		Status:   fire.StatusSkippedLate,
		Reported: true,
		Run:      updated,
		Lateness: eval.Lateness,
	}, nil
}

func (d *Dispatcher) publishSkippedLateEvent(ctx context.Context, report SkippedLateReport) error {
	if d.bus == nil {
		return nil
	}
	env := gen.EventEnvelope{
		Type:      EventTopicRoutineRunFinished,
		AccountID: report.AccountID,
		DeviceID:  serviceNameCloudScheduler,
		Seq:       d.eventSeq.Add(1),
		Fence:     0,
		At:        report.EvaluatedAt.UTC(),
		BotID:     report.BotID,
	}
	ev := gen.RoutineRunFinishedEvent{
		FireID:    report.FireID,
		RoutineID: report.RoutineID,
		Status:    string(fire.StatusSkippedLate),
		Error: fmt.Sprintf(
			"routine fire missed lateness window (late by %s, window %s)",
			report.Lateness.Round(time.Second),
			report.Window.Round(time.Second),
		),
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return fmt.Errorf("routines/cloud: encode skipped_late event: %w", err)
	}
	if err := d.bus.Publish(ctx, EventTopicRoutineRunFinished, payload); err != nil {
		return fmt.Errorf("routines/cloud: publish skipped_late event: %w", err)
	}
	return nil
}

func (d *Dispatcher) recordFireMetrics(
	ctx context.Context,
	result string,
	kind fire.TriggerKind,
	lateness time.Duration,
) {
	triggerKind := string(kind)
	if triggerKind == "" {
		triggerKind = string(fire.TriggerSchedule)
	}
	d.firesCounter.Add(ctx, 1,
		attribute.String("result", result),
		attribute.String("trigger_kind", triggerKind),
	)
	if result == "dispatched" || result == "dispatched_late" || result == "skipped_late" {
		secs := lateness.Seconds()
		if secs < 0 {
			secs = 0
		}
		d.latenessHist.Record(ctx, secs,
			attribute.String("trigger_kind", triggerKind),
		)
	}
}

func findTriggerByID(r fire.Routine, triggerID string) fire.Trigger {
	for _, t := range r.Triggers {
		if t.ID == triggerID {
			return t
		}
	}
	return fire.Trigger{
		ID:        triggerID,
		AccountID: r.AccountID,
		RoutineID: r.ID,
		Kind:      fire.TriggerSchedule,
	}
}

func (d *Dispatcher) logOutcome(
	ctx context.Context,
	accountID, botID string,
	run fire.RoutineRun,
	outcome, deviceID string,
	triggerKind fire.TriggerKind,
	lateness time.Duration,
) {
	if d == nil || d.logger == nil {
		return
	}
	runID := ""
	if run.RunID != nil {
		runID = *run.RunID
	}
	attrs := []any{
		slog.String("account_id", accountID),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", runID),
		slog.String("routine_id", run.RoutineID),
		slog.String("trigger_id", run.TriggerID),
		slog.String("fire_id", run.FireID),
		slog.String("outcome", outcome),
	}
	if deviceID != "" {
		attrs = append(attrs, slog.String("device_id", deviceID))
	}
	if triggerKind != "" {
		attrs = append(attrs, slog.String("trigger_kind", string(triggerKind)))
	}
	if lateness > 0 {
		attrs = append(attrs, slog.Float64("lateness_s", lateness.Seconds()))
	}
	d.logger.InfoContext(ctx, schedulerLogEvent, attrs...)
}
