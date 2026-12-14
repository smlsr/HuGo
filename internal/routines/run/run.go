package run

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/settle"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

const (
	// RoutineOrigin is the canonical loop.Run.Origin assigned to every routine run
	// (docs/spec/DESIGN.md §14, docs/spec/DOMAIN-FLOWS.md F1/F8).
	RoutineOrigin = "routine"

	defaultEventEmitTimeout = 5 * time.Second
)

// ChatReport carries the summary a completed routine run posts back to the
// conversation where the routine was created (docs/spec/DESIGN.md §14).
type ChatReport struct {
	AccountID      string
	BotID          string
	CreatingChatID string
	ThreadID       string
	RoutineID      string
	RoutineName    string
	FireID         string
	RunID          string
	Fence          *int64
	Summary        string
	ReportedAt     time.Time
}

// ChatReporter delivers a completed routine's summary back to the creating chat.
type ChatReporter interface {
	ReportToChat(ctx context.Context, report ChatReport) error
}

// ChatReportFunc adapts a function to ChatReporter.
type ChatReportFunc func(ctx context.Context, report ChatReport) error

// ReportToChat invokes f(ctx, report).
func (f ChatReportFunc) ReportToChat(ctx context.Context, report ChatReport) error {
	if f == nil {
		return fmt.Errorf("%w: chat reporter function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, report)
}

// EventLogChatReporter appends a finalized assistant message.created event to
// the creating chat on a loop.EventSink (such as *eventlog.Log).
type EventLogChatReporter struct {
	events loop.EventSink
}

// NewEventLogChatReporter wraps sink as a ChatReporter.
func NewEventLogChatReporter(sink loop.EventSink) (*EventLogChatReporter, error) {
	if sink == nil {
		return nil, fmt.Errorf("%w: event sink must not be nil", ports.ErrInvalidInput)
	}
	return &EventLogChatReporter{events: sink}, nil
}

// ReportToChat appends a message.created event targeting report.CreatingChatID.
func (r *EventLogChatReporter) ReportToChat(ctx context.Context, report ChatReport) error {
	if r == nil || r.events == nil {
		return fmt.Errorf("%w: event log chat reporter is not configured", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(report.CreatingChatID) == "" {
		return nil
	}
	at := report.ReportedAt.UTC()
	if at.IsZero() {
		at = time.Now().UTC()
	}
	text := strings.TrimSpace(report.Summary)
	if text == "" {
		text = fmt.Sprintf("Routine %q finished.", firstNonEmpty(report.RoutineName, report.RoutineID))
	}
	_, err := r.events.Append(ctx, eventlog.AppendRequest{
		BotID:          report.BotID,
		ConversationID: report.CreatingChatID,
		RunID:          report.RunID,
		Fence:          report.Fence,
		At:             at,
		Event: gen.MessageCreatedEvent{
			ID:             fmt.Sprintf("rtn-report-%s", report.FireID),
			Role:           string(ports.RoleAssistant),
			ConversationID: report.CreatingChatID,
			RunID:          report.RunID,
			CreatedAt:      at.Format(time.RFC3339Nano),
			Blocks: []gen.EventMessageBlock{
				{
					Kind: "text",
					Text: text,
				},
			},
		},
	})
	return err
}

// ThreadRequest describes the routine fire that needs its own conversation thread.
type ThreadRequest struct {
	AccountID      string
	BotID          string
	RoutineID      string
	RoutineName    string
	FireID         string
	CreatingChatID string
}

// ThreadCreator allocates or looks up the dedicated conversation thread for a
// routine run (distinct from the creating chat).
type ThreadCreator interface {
	CreateThread(ctx context.Context, req ThreadRequest) (string, error)
}

// ThreadCreateFunc adapts a function to ThreadCreator.
type ThreadCreateFunc func(ctx context.Context, req ThreadRequest) (string, error)

// CreateThread invokes f(ctx, req).
func (f ThreadCreateFunc) CreateThread(ctx context.Context, req ThreadRequest) (string, error) {
	if f == nil {
		return "", fmt.Errorf("%w: thread creator function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, req)
}

// RunRecorder persists RoutineRun status transitions keyed by fire_id.
// ports.RoutineRunRepo[fire.RoutineRun] satisfies RunRecorder directly.
type RunRecorder interface {
	Put(ctx context.Context, run fire.RoutineRun) error
}

// Config wires dependencies and policies for a routine run Executor.
type Config struct {
	// Loop executes the underlying model/tool loop (for example *loop.Runner).
	Loop loop.Executor

	// Runs optionally persists RoutineRun status updates (`running`, `done`,
	// `no_changes`, `coalesced`, `skipped`, `failed`, `cancelled`).
	Runs RunRecorder

	// Routines optionally checks persisted enabled status and pauses routines
	// after PauseThreshold consecutive failures. If Routines is set and Pauser
	// is nil, RepoRoutinePauser is used automatically.
	Routines ports.RoutineRepo[fire.Routine]

	// Pauser optionally overrides how a routine is paused after consecutive
	// failures.
	Pauser RoutinePauser

	// Items optionally provides 30-day remembered-item deduplication.
	Items *ItemMemory

	// Checks optionally resolves declarative CheckSpec entries by kind.
	Checks *CheckRegistry

	// Events optionally records routine.fired, routine.run.finished,
	// routine.paused, and (when Reporter is nil) creating-chat reports.
	Events loop.EventSink

	// Reporter optionally delivers completed routine summaries to the creating
	// chat. When nil and Events is non-nil, EventLogChatReporter is used.
	Reporter ChatReporter

	// Threads optionally creates or resolves the dedicated conversation thread
	// for each routine run.
	Threads ThreadCreator

	// Notifier optionally notifies the routine owner once when auto-paused.
	Notifier OwnerNotifier

	// Failures optionally injects a shared FailureTracker. When nil, a new
	// FailureTracker is constructed from PauseThreshold and Backoff.
	Failures *FailureTracker

	// Coalescer optionally injects a shared Coalescer. When nil, a new
	// Coalescer is created.
	Coalescer *Coalescer

	// PauseThreshold sets the consecutive failure count that pauses a routine
	// (defaults to DefaultFailurePauseThreshold = 3).
	PauseThreshold int

	// Backoff configures exponential backoff for infrastructure errors.
	Backoff BackoffPolicy

	// MaxInfraRetries sets how many in-run exponential-backoff retries are
	// performed for infrastructure errors when Routine.Retry == "safe"
	// (defaults to DefaultMaxInfraRetries = 2; negative disables in-run retries).
	MaxInfraRetries int

	// Hydrator optionally hydrates memory, skills, and collaboration snapshots
	// onto each routine run before loop execution (CAP-AGENT-PIPELINE-03).
	Hydrator *hydrate.Hydrator

	// Settler optionally overrides the Stage 7 unattended framing & reply
	// sentinel parser (defaults to settle.New using Telemetry).
	Settler *settle.Settler

	// LateThreshold optionally overrides HUGO_ROUTINE_LATE_MINUTES (default 15m).
	LateThreshold time.Duration

	// Clock overrides wall time and backoff timers (defaults to ports.RealClock).
	Clock ports.Clock

	// Telemetry provides OpenTelemetry meter, tracer, and structured logger.
	Telemetry *telemetry.Providers

	// Logger optionally overrides Telemetry.Logger for rtn.rtn_run logs.
	Logger *slog.Logger

	// OutputHook optionally wires CR-018 standing input attachments, `MEDIA:`
	// reply artifacts, and settled `routine_runs` output persistence.
	OutputHook OutputHook
}

// Request carries all inputs needed to execute one claimed routine fire.
type Request struct {
	// FireID uniquely identifies this claimed fire. Required.
	FireID string

	// Routine is the routine being executed. Routine.ID and Routine.BotID are required.
	Routine fire.Routine

	// Trigger is the trigger that caused this fire.
	Trigger fire.Trigger

	// ScheduledAt is the trigger's scheduled timestamp (used for lateness metrics
	// and RoutineRun records). Defaults to Clock.Now() when zero.
	ScheduledAt time.Time

	// EventID is the optional event identifier carried from fire.Claim.
	EventID string

	// RunID optionally specifies the bot run ID. Defaults to "run_" + FireID.
	RunID string

	// DeviceID optionally records the device executing the routine run.
	DeviceID string

	// CreatingChatID is the conversation where the routine was created; when
	// non-empty, completed runs report their summary back to this chat.
	CreatingChatID string

	// ThreadID optionally pins the dedicated routine thread conversation ID.
	// Must not equal CreatingChatID when both are non-empty.
	ThreadID string

	// Identity optionally carries structured bot identity metadata for prompt
	// assembly and SOUL.md interpolation (CR-039).
	Identity *interpolate.Identity

	// BaseModels are the bot's default model roles before applying Routine.Model.
	BaseModels registry.ModelRoles

	// PolicyMode is the bot's policy approval mode (defaults to ask).
	PolicyMode ports.PolicyMode

	// Checks optionally overrides declarative pre-AI checks. When empty, checks
	// are extracted from Trigger.Spec `"checks"` if present.
	Checks []CheckSpec

	// CheckFuncs optionally supplies inline plain-code checks for this fire.
	CheckFuncs []Checker

	// Items optionally supplies candidate items from an event trigger (e.g.,
	// inbound email, webhook, or watch) for 30-day RememberItems deduplication.
	Items []CheckCandidate

	// TriggerPayload optionally attaches untrusted trigger event text (webhook
	// body, email excerpt, watch diff) wrapped as untrusted content.
	TriggerPayload string

	// Context fields forwarded into loop.Run.
	Soul             string
	MemoryOn         bool
	Memory           string
	SharedMemory     string
	MemoryLimitBytes int
	Skills           []contextasm.SkillSummary
	ExtraTools       []ports.ToolSpec
	RecentToolNames  []string
	Secrets          []contextasm.NamedSecret
	Metadata         map[string]string
	Workspace        contextasm.WorkspaceWriter
	// WorkspaceDir optionally names the local workspace directory used to resolve
	// `MEDIA:` output lines on routine settle.
	WorkspaceDir string
	Compact      contextasm.CompactConfig
	MaxSteps     int
	Fence        *int64

	// BypassBackoff skips cross-fire backoff cooldown checks (e.g. manual runs).
	BypassBackoff bool
}

// Result summarizes the outcome of executing one routine fire.
type Result struct {
	FireID              string
	RunID               string
	RoutineID           string
	ThreadID            string
	CreatingChatID      string
	Status              fire.RunStatus
	EffectiveModels     registry.ModelRoles
	ModelCalled         bool
	ChecksEvaluated     int
	ChecksPassed        int
	UnseenItems         []CheckCandidate
	SkippedItems        []CheckCandidate
	RunResult           *loop.RunResult
	ReportedToChat      bool
	ReplySentinel       settle.Sentinel
	OutputSummary       string
	NeedsInput          bool
	LateNoticed         bool
	Coalesced           bool
	ActiveFireID        string
	ConsecutiveFailures int
	BackoffDelay        time.Duration
	BackoffUntil        time.Time
	InfraRetries        int
	Paused              bool
	OwnerNotified       bool
	Duration            time.Duration
}

// Executor coordinates routine execution: coalescing, pause/backoff checks,
// plain-code pre-AI checks, 30-day remembered-item filtering, per-routine model
// overrides, dedicated routine-thread execution (`origin=routine`), creating-chat
// reporting, exponential backoff, and three-failure auto-pause with single notice.
type Executor struct {
	loop            loop.Executor
	runs            RunRecorder
	routines        ports.RoutineRepo[fire.Routine]
	pauser          RoutinePauser
	items           *ItemMemory
	checks          *CheckRegistry
	events          loop.EventSink
	reporter        ChatReporter
	threads         ThreadCreator
	notifier        OwnerNotifier
	failures        *FailureTracker
	coalescer       *Coalescer
	hydrator        *hydrate.Hydrator
	settler         *settle.Settler
	lateThreshold   time.Duration
	maxInfraRetries int
	clock           ports.Clock
	instruments     *telemetry.Instruments
	tracer          trace.Tracer
	logger          *slog.Logger
	outputHook      OutputHook
}

// NewExecutor constructs an Executor from cfg.
func NewExecutor(cfg Config) (*Executor, error) {
	if cfg.Loop == nil {
		return nil, fmt.Errorf("%w: loop executor is required", ports.ErrInvalidInput)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	checks := cfg.Checks
	if checks == nil {
		checks = NewCheckRegistry()
	}

	failures := cfg.Failures
	if failures == nil {
		failures = NewFailureTracker(cfg.PauseThreshold, cfg.Backoff)
	}

	coalescer := cfg.Coalescer
	if coalescer == nil {
		coalescer = NewCoalescer()
	}

	pauser := cfg.Pauser
	if pauser == nil && cfg.Routines != nil {
		var err error
		pauser, err = NewRepoRoutinePauser(cfg.Routines)
		if err != nil {
			return nil, err
		}
	}

	reporter := cfg.Reporter
	if reporter == nil && cfg.Events != nil {
		var err error
		reporter, err = NewEventLogChatReporter(cfg.Events)
		if err != nil {
			return nil, err
		}
	}

	maxInfraRetries := cfg.MaxInfraRetries
	if maxInfraRetries == 0 {
		maxInfraRetries = DefaultMaxInfraRetries
	} else if maxInfraRetries < 0 {
		maxInfraRetries = 0
	}

	var (
		inst   *telemetry.Instruments
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		inst = cfg.Telemetry.Instruments
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.routines.run")
		}
		logger = cfg.Telemetry.Logger
	}
	if cfg.Logger != nil {
		logger = cfg.Logger
	}
	if inst == nil {
		var err error
		inst, err = telemetry.NewInstruments(noop.NewMeterProvider().Meter("hugo.routines.run"))
		if err != nil {
			return nil, fmt.Errorf("run: init noop instruments: %w", err)
		}
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.routines.run")
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	settler := cfg.Settler
	if settler == nil {
		settler = settle.New(settle.Config{Telemetry: cfg.Telemetry})
	}

	return &Executor{
		loop:            cfg.Loop,
		runs:            cfg.Runs,
		routines:        cfg.Routines,
		pauser:          pauser,
		items:           cfg.Items,
		checks:          checks,
		events:          cfg.Events,
		reporter:        reporter,
		threads:         cfg.Threads,
		notifier:        cfg.Notifier,
		failures:        failures,
		coalescer:       coalescer,
		hydrator:        cfg.Hydrator,
		settler:         settler,
		lateThreshold:   cfg.LateThreshold,
		maxInfraRetries: maxInfraRetries,
		clock:           clk,
		instruments:     inst,
		tracer:          tracer,
		logger:          logger,
		outputHook:      cfg.OutputHook,
	}, nil
}

// Failures returns the Executor's FailureTracker (for inspection or manual Reset
// when an owner re-enables a paused routine).
func (e *Executor) Failures() *FailureTracker {
	if e == nil {
		return nil
	}
	return e.failures
}

// Coalescer returns the Executor's Coalescer.
func (e *Executor) Coalescer() *Coalescer {
	if e == nil {
		return nil
	}
	return e.coalescer
}

// Execute runs one claimed routine fire end-to-end.
func (e *Executor) Execute(ctx context.Context, req Request) (Result, error) {
	if e == nil || e.loop == nil {
		return Result{}, fmt.Errorf("%w: routine executor is not configured", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return Result{}, err
	}

	fireID := strings.TrimSpace(req.FireID)
	if fireID == "" {
		return Result{}, fmt.Errorf("%w: fire_id is required", ports.ErrInvalidInput)
	}
	if err := req.Routine.Validate(); err != nil {
		return Result{}, err
	}
	if err := req.Trigger.Validate(); err != nil {
		return Result{}, err
	}
	routineID := strings.TrimSpace(req.Routine.ID)
	botID := strings.TrimSpace(req.Routine.BotID)
	if botID == "" {
		return Result{}, fmt.Errorf("%w: routine bot_id is required", ports.ErrInvalidInput)
	}
	if rAcct := strings.TrimSpace(req.Routine.AccountID); rAcct != "" && rAcct != accountID {
		return Result{}, ports.ErrConflict
	}
	if tAcct := strings.TrimSpace(req.Trigger.AccountID); tAcct != "" && tAcct != accountID {
		return Result{}, ports.ErrConflict
	}
	if trRoutineID := strings.TrimSpace(req.Trigger.RoutineID); trRoutineID != "" && trRoutineID != routineID {
		return Result{}, fmt.Errorf("%w: trigger routine_id does not match routine id", ports.ErrInvalidInput)
	}

	creatingChatID := strings.TrimSpace(req.CreatingChatID)
	explicitThreadID := strings.TrimSpace(req.ThreadID)
	if creatingChatID != "" && explicitThreadID != "" && creatingChatID == explicitThreadID {
		return Result{}, fmt.Errorf("%w: routine thread_id must be distinct from creating_chat_id", ports.ErrInvalidInput)
	}

	startedAt := e.clock.Now().UTC()
	scheduledAt := req.ScheduledAt.UTC()
	if scheduledAt.IsZero() {
		scheduledAt = startedAt
	}
	runID := strings.TrimSpace(req.RunID)
	if runID == "" {
		runID = "run_" + fireID
	}
	triggerID := strings.TrimSpace(req.Trigger.ID)
	triggerKind := string(req.Trigger.Kind)
	if triggerKind == "" {
		triggerKind = "unknown"
	}

	ctx, span := e.tracer.Start(ctx, "routine.run",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("bot_id", botID),
			attribute.String("routine_id", routineID),
			attribute.String("fire_id", fireID),
			attribute.String("trigger_kind", triggerKind),
		),
	)
	defer span.End()

	if !req.ScheduledAt.IsZero() {
		lateness := startedAt.Sub(scheduledAt).Seconds()
		if lateness < 0 {
			lateness = 0
		}
		e.instruments.RoutineFireLateness.Record(ctx, lateness,
			attribute.String("trigger_kind", triggerKind),
		)
	}

	scrub := newSecretScrubber(req.Secrets)

	var (
		recordedSentinel settle.Sentinel
		recordedSummary  string
	)

	recordRunRow := func(recCtx context.Context, status fire.RunStatus, effectiveRunID string) error {
		if e.runs == nil {
			return nil
		}
		sentinel := string(recordedSentinel)
		if sentinel == "" {
			sentinel = string(settle.SentinelNone)
		}
		row := fire.RoutineRun{
			FireID:        fireID,
			AccountID:     accountID,
			RoutineID:     routineID,
			TriggerID:     triggerID,
			ScheduledAt:   scheduledAt,
			Status:        status,
			DeviceID:      optionalTrimmedPtr(req.DeviceID),
			ReplySentinel: sentinel,
			OutputSummary: optionalTrimmedPtr(recordedSummary),
			CreatedAt:     startedAt,
		}
		if effectiveRunID != "" {
			rid := effectiveRunID
			row.RunID = &rid
		}
		return e.runs.Put(recCtx, row)
	}

	emitRoutineEvent := func(evCtx context.Context, convID string, effectiveRunID string, ev gen.HugoEvent) {
		if e.events == nil {
			return
		}
		_, _ = e.events.Append(evCtx, eventlog.AppendRequest{
			BotID:          botID,
			ConversationID: convID,
			RunID:          effectiveRunID,
			Fence:          req.Fence,
			At:             e.clock.Now().UTC(),
			Event:          ev,
		})
	}

	finalize := func(res Result, outcome string, errText string, retErr error) (Result, error) {
		elapsed := e.clock.Now().UTC().Sub(startedAt)
		if elapsed < 0 {
			elapsed = 0
		}
		res.FireID = fireID
		res.RoutineID = routineID
		res.CreatingChatID = creatingChatID
		res.Duration = elapsed

		emitCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultEventEmitTimeout)
		defer cancel()

		if persistErr := recordRunRow(emitCtx, res.Status, res.RunID); persistErr != nil && retErr == nil {
			retErr = fmt.Errorf("run: persist routine_run status %q: %w", res.Status, persistErr)
		}

		durMs := elapsed.Milliseconds()
		emitRoutineEvent(emitCtx, res.ThreadID, res.RunID, gen.RoutineRunFinishedEvent{
			FireID:     fireID,
			RoutineID:  routineID,
			Status:     string(res.Status),
			DurationMs: &durMs,
			Error:      scrub(errText),
		})

		e.instruments.RoutineFires.Add(emitCtx, 1,
			attribute.String("result", string(res.Status)),
			attribute.String("trigger_kind", triggerKind),
		)

		span.SetAttributes(
			attribute.String("status", string(res.Status)),
			attribute.Bool("model_called", res.ModelCalled),
		)
		if retErr != nil {
			span.RecordError(retErr)
			span.SetStatus(codes.Error, string(res.Status))
		} else {
			span.SetStatus(codes.Ok, string(res.Status))
		}

		e.logger.InfoContext(ctx, "rtn.rtn_run",
			slog.String("account_id", accountID),
			slog.String("bot_id", botID),
			slog.String("run_id", res.RunID),
			slog.String("routine_id", routineID),
			slog.String("fire_id", fireID),
			slog.String("outcome", outcome),
		)
		return res, retErr
	}

	if err := ctx.Err(); err != nil {
		return finalize(Result{Status: fire.StatusCancelled}, "cancelled", "cancelled before start", err)
	}

	// 1. Coalescing: drop this fire immediately if an earlier run for the same
	// routine is still executing (docs/spec/DESIGN.md §14).
	release, activeFireID, acquired := e.coalescer.TryAcquire(accountID, routineID, fireID)
	if !acquired {
		return finalize(Result{
			Status:       fire.StatusCoalesced,
			Coalesced:    true,
			ActiveFireID: activeFireID,
		}, "coalesced", "", nil)
	}
	defer release()

	// 2. Paused guard: skip without model call or duplicate notification if the
	// routine is disabled in the request, failure tracker, or routine repository.
	// When a RoutineRepo is configured and shows the routine was explicitly
	// re-enabled after an earlier auto-pause, reset the failure tracker state.
	routine := req.Routine.Clone()
	routine.ID = routineID
	routine.AccountID = accountID
	routine.BotID = botID

	isPaused := !routine.Enabled
	if e.routines != nil {
		stored, getErr := e.routines.Get(ctx, routineID)
		if getErr == nil {
			routine.Version = stored.Version
			if !stored.Enabled {
				isPaused = true
			} else if e.failures.IsPaused(accountID, routineID) {
				e.failures.Reset(accountID, routineID)
			}
		} else if errors.Is(getErr, ports.ErrNotFound) {
			if e.failures.IsPaused(accountID, routineID) {
				isPaused = true
			}
		} else {
			return e.handleFailure(ctx, routine, creatingChatID, fireID, "", Result{}, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: load routine: %w", getErr))
		}
	} else if e.failures.IsPaused(accountID, routineID) {
		isPaused = true
	}
	if isPaused {
		return finalize(Result{
			Status: fire.StatusSkipped,
			Paused: true,
		}, "skipped_paused", "", nil)
	}

	// 3. Backoff cooldown guard for infrastructure errors between fires.
	if !req.BypassBackoff {
		if until, inBackoff := e.failures.CheckBackoff(accountID, routineID, startedAt); inBackoff {
			return finalize(Result{
				Status:       fire.StatusSkipped,
				BackoffUntil: until,
				BackoffDelay: until.Sub(startedAt),
			}, "skipped_backoff", "", nil)
		}
	}

	// Emit routine.fired once we pass coalescing/pause/backoff guards.
	emitRoutineEvent(ctx, "", "", gen.RoutineFiredEvent{
		FireID:      fireID,
		RoutineID:   routineID,
		Status:      string(fire.StatusFired),
		ScheduledAt: scheduledAt.Format(time.RFC3339Nano),
		TriggerID:   triggerID,
	})

	// 4. Pre-AI checks as plain Go code: zero model calls when none passes (AC-1).
	checkSpecs := req.Checks
	if len(checkSpecs) == 0 && len(req.Trigger.Spec) > 0 {
		extracted, extractErr := ExtractChecksFromTriggerSpec(req.Trigger.Spec)
		if extractErr != nil {
			return e.handleFailure(ctx, routine, creatingChatID, fireID, "", Result{}, scrub, emitRoutineEvent, finalize, extractErr)
		}
		checkSpecs = extracted
	}

	checksRes, checkErr := e.checks.Evaluate(ctx, CheckInput{
		AccountID:   accountID,
		Routine:     routine.Clone(),
		Trigger:     req.Trigger.Clone(),
		FireID:      fireID,
		ScheduledAt: scheduledAt,
	}, checkSpecs, req.CheckFuncs)
	if checkErr != nil {
		if ctx.Err() != nil {
			return finalize(Result{Status: fire.StatusCancelled}, "cancelled", "cancelled during pre-ai checks", ctx.Err())
		}
		return e.handleFailure(ctx, routine, creatingChatID, fireID, "", Result{}, scrub, emitRoutineEvent, finalize, checkErr)
	}

	res := Result{
		ChecksEvaluated: len(checksRes.Outcomes),
		ChecksPassed:    checksRes.PassedCount,
	}

	if checksRes.HasChecks && !checksRes.Passed {
		e.failures.ClearBackoff(accountID, routineID)
		res.Status = fire.StatusNoChanges
		return finalize(res, "no_changes", "", nil)
	}

	// 5. 30-day remembered items deduplication: skip previously reported items;
	// if candidate items existed and all were already remembered, skip model call.
	candidates := combineCandidates(checksRes.Items, req.Items)
	unseenItems := candidates
	var skippedItems []CheckCandidate

	if routine.RememberItems && e.items != nil && len(candidates) > 0 {
		var filterErr error
		unseenItems, skippedItems, filterErr = e.items.FilterUnseen(ctx, routineID, candidates)
		if filterErr != nil {
			if ctx.Err() != nil {
				return finalize(Result{Status: fire.StatusCancelled}, "cancelled", "cancelled during item filtering", ctx.Err())
			}
			return e.handleFailure(ctx, routine, creatingChatID, fireID, "", res, scrub, emitRoutineEvent, finalize, filterErr)
		}
		res.UnseenItems = unseenItems
		res.SkippedItems = skippedItems
		if len(unseenItems) == 0 {
			e.failures.ClearBackoff(accountID, routineID)
			res.Status = fire.StatusNoChanges
			return finalize(res, "no_changes", "", nil)
		}
	} else {
		res.UnseenItems = unseenItems
	}

	// 6. Per-routine model override applied over bot's BaseModels.
	effectiveModels, modelErr := ApplyModelOverride(req.BaseModels, routine.Model)
	if modelErr != nil {
		return e.handleFailure(ctx, routine, creatingChatID, fireID, "", res, scrub, emitRoutineEvent, finalize, modelErr)
	}
	res.EffectiveModels = effectiveModels

	// 7. Allocate dedicated conversation thread for this routine run.
	threadID, threadErr := e.resolveThreadID(ctx, ThreadRequest{
		AccountID:      accountID,
		BotID:          botID,
		RoutineID:      routineID,
		RoutineName:    routine.Name,
		FireID:         fireID,
		CreatingChatID: creatingChatID,
	}, explicitThreadID)
	if threadErr != nil {
		return e.handleFailure(ctx, routine, creatingChatID, fireID, "", res, scrub, emitRoutineEvent, finalize, threadErr)
	}
	res.ThreadID = threadID
	res.RunID = runID

	if err := recordRunRow(ctx, fire.StatusRunning, runID); err != nil {
		return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: persist running status: %w", err))
	}

	// 8. Execute model loop with origin="routine" in its own thread, retrying
	// transient infrastructure errors with exponential backoff when retry="safe".
	history := buildRoutineHistory(routine, req.Trigger, checksRes, unseenItems, req.TriggerPayload)
	if e.settler != nil {
		framing, frameErr := e.settler.FrameUnattended(ctx, collab.PromptScope{
			BotID:     botID,
			RoutineID: routineID,
		}, settle.UnattendedInput{
			Mode:          RoutineOrigin,
			RoutineName:   firstNonEmpty(routine.Name, routineID),
			TriggerKind:   string(req.Trigger.Kind),
			ScheduledAt:   scheduledAt,
			StartedAt:     e.clock.Now().UTC(),
			DeliverTo:     creatingChatID,
			LateThreshold: e.lateThreshold,
		})
		if frameErr == nil && len(framing.Slots) > 0 && len(history) > 0 && len(history[0].Blocks) > 0 {
			res.LateNoticed = framing.LateEmitted
			var prefixParts []string
			var suffixBlocks []ports.ContentBlock
			for _, sl := range framing.Slots {
				if strings.TrimSpace(sl.Text) == "" {
					continue
				}
				if sl.Placement == collab.PlacementUserSuffix {
					suffixBlocks = append(suffixBlocks, ports.TextBlock(sl.Text))
				} else {
					prefixParts = append(prefixParts, sl.Text)
				}
			}
			if len(prefixParts) > 0 {
				history[0].Blocks[0].Text = strings.Join(prefixParts, "\n\n") + "\n\n" + history[0].Blocks[0].Text
			}
			if len(suffixBlocks) > 0 {
				history[0].Blocks = append(history[0].Blocks, suffixBlocks...)
			}
		}
	}
	loopCtx := ctx
	if e.outputHook != nil {
		loopCtx = e.outputHook.WithFireContext(ctx, routineID, fireID)
		knownSecrets := make([]string, 0, len(req.Secrets))
		for _, ns := range req.Secrets {
			if ns.Value != "" {
				knownSecrets = append(knownSecrets, ns.Value)
			}
		}
		standing, slotErr := e.outputHook.RenderStandingAttachments(ctx, routineID, knownSecrets)
		if slotErr != nil {
			if ctx.Err() != nil {
				res.Status = fire.StatusCancelled
				return finalize(res, "cancelled", "cancelled loading standing attachments", ctx.Err())
			}
			if !errors.Is(slotErr, ports.ErrNotFound) {
				e.logger.ErrorContext(ctx, "rtn.standing_attachments_failed",
					slog.String("account_id", accountID),
					slog.String("bot_id", botID),
					slog.String("routine_id", routineID),
					slog.String("fire_id", fireID),
					slog.String("error", scrub(slotErr.Error())),
				)
				return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: render standing attachments: %w", slotErr))
			}
		} else if strings.TrimSpace(standing.Text) != "" {
			attSource := "owner"
			if standing.Tainted {
				attSource = "attachment"
			}
			attBlock := ports.ContentBlock{
				Kind:      ports.BlockKindText,
				Text:      standing.Text,
				Untrusted: standing.Tainted,
				Source:    attSource,
			}
			if len(history) == 0 {
				history = append(history, ports.Message{
					Role:   ports.RoleUser,
					Blocks: []ports.ContentBlock{attBlock},
				})
			} else {
				history[len(history)-1].Blocks = append(history[len(history)-1].Blocks, attBlock)
			}
		}
	}
	metadata := buildRoutineMetadata(req.Metadata, routineID, fireID, req.Trigger.ID, creatingChatID)

	allowInfraRetry := strings.EqualFold(strings.TrimSpace(routine.Retry), "safe") && e.maxInfraRetries > 0
	maxAttempts := 1
	if allowInfraRetry {
		maxAttempts = 1 + e.maxInfraRetries
	}

	var (
		loopRes *loop.RunResult
		loopErr error
	)
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		attemptRunID := runID
		if attempt > 1 {
			attemptRunID = fmt.Sprintf("%s_r%d", runID, attempt-1)
			res.RunID = attemptRunID
			_ = recordRunRow(ctx, fire.StatusRunning, attemptRunID)
		}
		loopRun := &loop.Run{
			ID:               attemptRunID,
			AccountID:        accountID,
			BotID:            botID,
			ConversationID:   threadID,
			Origin:           RoutineOrigin,
			PolicyMode:       req.PolicyMode,
			Models:           effectiveModels,
			Identity:         req.Identity,
			Soul:             req.Soul,
			MemoryOn:         req.MemoryOn,
			Memory:           req.Memory,
			SharedMemory:     req.SharedMemory,
			MemoryLimitBytes: req.MemoryLimitBytes,
			Skills:           req.Skills,
			History:          history,
			ExtraTools:       req.ExtraTools,
			RecentToolNames:  req.RecentToolNames,
			Secrets:          req.Secrets,
			Metadata:         metadata,
			Workspace:        req.Workspace,
			Compact:          req.Compact,
			MaxSteps:         req.MaxSteps,
			Fence:            req.Fence,
		}

		if e.hydrator != nil {
			if _, hydrateErr := e.hydrator.Hydrate(ctx, loopRun, hydrate.Options{
				ConversationID: threadID,
				RoutineID:      routineID,
			}); hydrateErr != nil {
				if ctx.Err() != nil {
					res.Status = fire.StatusCancelled
					return finalize(res, "cancelled", "cancelled during hydrate", ctx.Err())
				}
				return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: hydrate: %w", hydrateErr))
			}
			defer e.hydrator.Release(attemptRunID)
		}

		res.ModelCalled = true
		loopRes, loopErr = e.loop.Execute(loopCtx, loopRun)
		if loopErr == nil && (loopRes == nil || loopRes.Status == "" || loopRes.Status == loop.StatusDone) {
			break
		}

		// Cancellation or stale-fence interruption is never retried and does not
		// count toward consecutive failure auto-pause.
		if isCancelledRun(ctx, loopRes, loopErr) {
			res.RunResult = loopRes
			res.Status = fire.StatusCancelled
			reason := "cancelled"
			if loopRes != nil && loopRes.ErrorCode != "" {
				reason = loopRes.ErrorCode
			}
			return finalize(res, "cancelled", reason, loopErr)
		}

		if attempt < maxAttempts && IsInfrastructureError(loopErr) {
			delay := e.failures.Backoff().DelayForError(attempt, loopErr)
			res.InfraRetries++
			res.BackoffDelay += delay
			if delay > 0 {
				select {
				case <-e.clock.After(delay):
				case <-ctx.Done():
					res.RunResult = loopRes
					res.Status = fire.StatusCancelled
					return finalize(res, "cancelled", "cancelled during backoff retry", ctx.Err())
				}
			}
			continue
		}
		break
	}

	res.RunResult = loopRes
	if loopErr != nil || (loopRes != nil && loopRes.Status != "" && loopRes.Status != loop.StatusDone) {
		effErr := loopErr
		if effErr == nil {
			code := "run_failed"
			if loopRes != nil && loopRes.ErrorCode != "" {
				code = loopRes.ErrorCode
			}
			effErr = fmt.Errorf("run: routine run ended with status %s (%s)", loopRes.Status, code)
		}
		return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, effErr)
	}

	// 9. Stage 7 settle: parse reply sentinels ([SILENT], NEEDS INPUT:, [RUN_FAILURE]),
	// prepare CR-018 routine output (MEDIA: lines + reply sentinel on scrubbed reply),
	// report to creating chat when configured and not [SILENT], then persist settled
	// routine_runs output metadata only after delivery completes.
	rawFinal := ""
	if loopRes != nil && loopRes.FinalMessage != nil {
		rawFinal = loopRes.FinalMessage.Text()
	}
	parsedOut := e.settler.Settle(ctx, RoutineOrigin, rawFinal)
	recordedSentinel = parsedOut.Sentinel
	res.ReplySentinel = parsedOut.Sentinel
	res.NeedsInput = parsedOut.NeedsFollowup
	if parsedOut.Summary != "" {
		recordedSummary = scrub(parsedOut.Summary)
		res.OutputSummary = recordedSummary
	}
	if parsedOut.Failed {
		reason := firstNonEmpty(parsedOut.Summary, "routine model emitted [RUN_FAILURE]")
		return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: %s", reason))
	}

	rawSummary := extractSummary(loopRes, routine)
	scrubbedReply := scrub(rawSummary)
	summary := scrubbedReply
	sentinel := string(parsedOut.Sentinel)
	if strings.TrimSpace(sentinel) == "" {
		sentinel = "none"
	}
	suppressChat := parsedOut.SuppressDelivery
	if e.outputHook != nil {
		decision, prepErr := e.outputHook.PrepareRoutineOutput(ctx, RoutineOutputPrepare{
			AccountID:      accountID,
			BotID:          botID,
			RoutineID:      routineID,
			FireID:         fireID,
			RunID:          res.RunID,
			CreatingChatID: creatingChatID,
			ThreadID:       threadID,
			WorkspaceDir:   req.WorkspaceDir,
			FinalReply:     scrubbedReply,
		})
		if prepErr != nil {
			return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: prepare routine output: %w", prepErr))
		}
		if strings.TrimSpace(decision.Sentinel) != "" {
			sentinel = strings.TrimSpace(decision.Sentinel)
			recordedSentinel = settle.Sentinel(sentinel)
			res.ReplySentinel = recordedSentinel
		}
		suppressChat = suppressChat || decision.SuppressChatDelivery
		summary = scrub(decision.CleanedSummary)
		if summary != "" {
			recordedSummary = summary
			res.OutputSummary = summary
		}
	}
	var (
		outputMsgID string
		deliveredTo []DeliveryTarget
	)
	if !suppressChat && creatingChatID != "" && e.reporter != nil {
		if reportErr := e.reporter.ReportToChat(ctx, ChatReport{
			AccountID:      accountID,
			BotID:          botID,
			CreatingChatID: creatingChatID,
			ThreadID:       threadID,
			RoutineID:      routineID,
			RoutineName:    routine.Name,
			FireID:         fireID,
			RunID:          res.RunID,
			Fence:          req.Fence,
			Summary:        summary,
			ReportedAt:     e.clock.Now().UTC(),
		}); reportErr != nil {
			return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: report to creating chat: %w", reportErr))
		}
		res.ReportedToChat = true
		outputMsgID = fmt.Sprintf("rtn-report-%s", fireID)
		deliveredTo = []DeliveryTarget{{
			Kind: "conversation",
			ID:   creatingChatID,
		}}
	}
	if e.outputHook != nil {
		if recErr := e.outputHook.RecordRoutineOutput(ctx, RoutineOutputRecord{
			AccountID:       accountID,
			RoutineID:       routineID,
			FireID:          fireID,
			RunID:           res.RunID,
			Sentinel:        sentinel,
			OutputMessageID: outputMsgID,
			Summary:         summary,
			DeliveredTo:     deliveredTo,
			CompletedAt:     e.clock.Now().UTC(),
		}); recErr != nil {
			return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: record routine output: %w", recErr))
		}
	}

	// 10. Remember reported item keys only after the run and chat report succeed.
	if routine.RememberItems && e.items != nil && len(unseenItems) > 0 {
		keys := make([]string, 0, len(unseenItems))
		for _, item := range unseenItems {
			if k := strings.TrimSpace(item.Key); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			if remErr := e.items.Remember(ctx, routineID, keys); remErr != nil {
				return e.handleFailure(ctx, routine, creatingChatID, fireID, threadID, res, scrub, emitRoutineEvent, finalize, fmt.Errorf("run: remember items: %w", remErr))
			}
		}
	}

	e.failures.RecordSuccess(accountID, routineID)
	res.Status = fire.StatusDone
	return finalize(res, "done", "", nil)
}

func (e *Executor) handleFailure(
	ctx context.Context,
	routine fire.Routine,
	creatingChatID string,
	fireID string,
	threadID string,
	res Result,
	scrub func(string) string,
	emitRoutineEvent func(context.Context, string, string, gen.HugoEvent),
	finalize func(Result, string, string, error) (Result, error),
	cause error,
) (Result, error) {
	now := e.clock.Now().UTC()
	fo := e.failures.RecordFailure(routine.AccountID, routine.ID, now, cause)

	res.Status = fire.StatusFailed
	res.ConsecutiveFailures = fo.ConsecutiveFailures
	if fo.BackoffDelay > 0 {
		res.BackoffDelay = fo.BackoffDelay
		res.BackoffUntil = fo.NextAllowedAt
	}

	scrubbedReason := scrub(cause.Error())
	outcome := "failed"

	if fo.ShouldPause {
		res.Paused = true
		outcome = "paused"

		pauseCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), routine.AccountID), defaultEventEmitTimeout)
		defer cancel()

		if e.pauser != nil {
			if pauseErr := e.pauser.PauseRoutine(pauseCtx, routine, scrubbedReason); pauseErr != nil {
				e.logger.WarnContext(pauseCtx, "rtn.rtn_run",
					slog.String("account_id", routine.AccountID),
					slog.String("bot_id", routine.BotID),
					slog.String("run_id", res.RunID),
					slog.String("routine_id", routine.ID),
					slog.String("fire_id", fireID),
					slog.String("outcome", "pause_persist_error"),
				)
			}
		}

		if e.failures.ClaimPauseNotification(routine.AccountID, routine.ID) {
			cf := int32(fo.ConsecutiveFailures)
			emitRoutineEvent(pauseCtx, threadID, res.RunID, gen.RoutinePausedEvent{
				FireID:              fireID,
				RoutineID:           routine.ID,
				Status:              "paused",
				ConsecutiveFailures: &cf,
				Reason:              scrubbedReason,
			})

			if e.notifier != nil {
				if notifyErr := e.notifier.NotifyRoutinePaused(pauseCtx, PauseNotice{
					AccountID:           routine.AccountID,
					BotID:               routine.BotID,
					RoutineID:           routine.ID,
					RoutineName:         routine.Name,
					FireID:              fireID,
					CreatingChatID:      creatingChatID,
					ConsecutiveFailures: fo.ConsecutiveFailures,
					LastError:           scrubbedReason,
					PausedAt:            now,
				}); notifyErr != nil {
					e.failures.ReleasePauseNotification(routine.AccountID, routine.ID)
				} else {
					res.OwnerNotified = true
				}
			}
		}
	}

	return finalize(res, outcome, scrubbedReason, cause)
}

func (e *Executor) resolveThreadID(ctx context.Context, req ThreadRequest, explicit string) (string, error) {
	if explicit != "" {
		return explicit, nil
	}
	if e.threads != nil {
		id, err := e.threads.CreateThread(ctx, req)
		if err != nil {
			return "", fmt.Errorf("run: create routine thread: %w", err)
		}
		id = strings.TrimSpace(id)
		if id == "" {
			return "", fmt.Errorf("%w: thread creator returned empty thread id", ports.ErrInvalidInput)
		}
		if req.CreatingChatID != "" && id == req.CreatingChatID {
			return "", fmt.Errorf("%w: routine thread id must differ from creating chat id", ports.ErrInvalidInput)
		}
		return id, nil
	}
	threadID := "rtn-" + req.FireID
	if threadID == req.CreatingChatID {
		threadID += "-thread"
	}
	return threadID, nil
}

// NewFireDispatcher returns a fire.Dispatcher that adapts claimed fires from
// internal/routines/fire.Firer into Executor.Execute.
func NewFireDispatcher(exec *Executor, buildReq func(ctx context.Context, claim fire.Claim) (Request, error)) fire.Dispatcher {
	return fire.DispatchFunc(func(ctx context.Context, claim fire.Claim) error {
		if exec == nil {
			return fmt.Errorf("%w: routine executor must not be nil", ports.ErrInvalidInput)
		}
		var req Request
		if buildReq != nil {
			var err error
			req, err = buildReq(ctx, claim)
			if err != nil {
				return err
			}
		}
		if strings.TrimSpace(req.FireID) == "" {
			req.FireID = claim.FireID
		}
		if strings.TrimSpace(req.Routine.ID) == "" {
			req.Routine = claim.Routine.Clone()
		}
		if strings.TrimSpace(req.Trigger.ID) == "" {
			req.Trigger = claim.Trigger.Clone()
		}
		if req.ScheduledAt.IsZero() {
			req.ScheduledAt = claim.ScheduledAt
		}
		if req.EventID == "" {
			req.EventID = claim.EventID
		}
		_, err := exec.Execute(ctx, req)
		return err
	})
}

// ApplyModelOverride applies a routine's optional JSON model override onto the
// bot's base ModelRoles without mutating base.
//
// Supported JSON forms for raw:
//   - empty / null / {} -> returns base unchanged
//   - string "model-id" -> overrides Main.Model (inherits Main.Engine)
//   - string "engine-id/model-id" -> overrides Main.Engine and Main.Model
//   - object {"engine","model","effort"} -> overrides non-empty fields on Main
//   - object {"main": {...}, "computer": ..., "approval": ..., "upkeep": ...} -> merges role overrides
func ApplyModelOverride(base registry.ModelRoles, raw json.RawMessage) (registry.ModelRoles, error) {
	out := cloneModelRoles(base)
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "{}" {
		return out, nil
	}
	if !json.Valid(raw) {
		return registry.ModelRoles{}, fmt.Errorf("%w: routine model must be valid JSON", ports.ErrInvalidInput)
	}

	// Form 1: JSON string ("model" or "engine/model").
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			return registry.ModelRoles{}, fmt.Errorf("%w: invalid routine model string: %v", ports.ErrInvalidInput, err)
		}
		s = strings.TrimSpace(s)
		if s == "" {
			return out, nil
		}
		if eng, mod, hasSlash := strings.Cut(s, "/"); hasSlash {
			eng = strings.TrimSpace(eng)
			mod = strings.TrimSpace(mod)
			if eng == "" || mod == "" {
				return registry.ModelRoles{}, fmt.Errorf("%w: routine model %q must include engine and model", ports.ErrInvalidInput, s)
			}
			out.Main.Engine = eng
			out.Main.Model = mod
		} else {
			out.Main.Model = s
		}
		return out, nil
	}

	if trimmed[0] != '{' {
		return registry.ModelRoles{}, fmt.Errorf("%w: routine model must be a JSON object or string", ports.ErrInvalidInput)
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return registry.ModelRoles{}, fmt.Errorf("%w: invalid routine model object: %v", ports.ErrInvalidInput, err)
	}

	_, hasMain := rawMap["main"]
	_, hasComp := rawMap["computer"]
	_, hasAppr := rawMap["approval"]
	_, hasUpkeep := rawMap["upkeep"]

	if hasMain || hasComp || hasAppr || hasUpkeep {
		var rolesOverride struct {
			Main     *registry.ModelRef `json:"main,omitempty"`
			Computer *registry.ModelRef `json:"computer,omitempty"`
			Approval *registry.ModelRef `json:"approval,omitempty"`
			Upkeep   *registry.ModelRef `json:"upkeep,omitempty"`
		}
		if err := json.Unmarshal(raw, &rolesOverride); err != nil {
			return registry.ModelRoles{}, fmt.Errorf("%w: invalid routine model roles override: %v", ports.ErrInvalidInput, err)
		}
		if rolesOverride.Main != nil {
			if err := mergeModelRef(&out.Main, *rolesOverride.Main); err != nil {
				return registry.ModelRoles{}, err
			}
		}
		if rolesOverride.Computer != nil {
			baseRef := out.Main
			if out.Computer != nil {
				baseRef = *out.Computer
			}
			if err := mergeModelRef(&baseRef, *rolesOverride.Computer); err != nil {
				return registry.ModelRoles{}, err
			}
			out.Computer = &baseRef
		}
		if rolesOverride.Approval != nil {
			baseRef := registry.ModelRef{}
			if out.Approval != nil {
				baseRef = *out.Approval
			}
			if err := mergeModelRef(&baseRef, *rolesOverride.Approval); err != nil {
				return registry.ModelRoles{}, err
			}
			out.Approval = &baseRef
		}
		if rolesOverride.Upkeep != nil {
			baseRef := out.Main
			if out.Upkeep != nil {
				baseRef = *out.Upkeep
			}
			if err := mergeModelRef(&baseRef, *rolesOverride.Upkeep); err != nil {
				return registry.ModelRoles{}, err
			}
			out.Upkeep = &baseRef
		}
		return out, nil
	}

	// Form 2: flat ModelRef object {"engine": ..., "model": ..., "effort": ...}.
	var ref registry.ModelRef
	if err := json.Unmarshal(raw, &ref); err != nil {
		return registry.ModelRoles{}, fmt.Errorf("%w: invalid routine model ref: %v", ports.ErrInvalidInput, err)
	}
	if err := mergeModelRef(&out.Main, ref); err != nil {
		return registry.ModelRoles{}, err
	}
	return out, nil
}

func mergeModelRef(dst *registry.ModelRef, src registry.ModelRef) error {
	if eng := strings.TrimSpace(src.Engine); eng != "" {
		dst.Engine = eng
	}
	if mod := strings.TrimSpace(src.Model); mod != "" {
		dst.Model = mod
	}
	effort := strings.TrimSpace(src.Effort)
	if effort != "" {
		if !validEffort(effort) {
			return fmt.Errorf("%w: unsupported routine model effort %q", ports.ErrInvalidInput, effort)
		}
		dst.Effort = effort
	}
	return nil
}

func validEffort(e string) bool {
	switch e {
	case "", "low", "medium", "high":
		return true
	default:
		return false
	}
}

func cloneModelRoles(in registry.ModelRoles) registry.ModelRoles {
	out := registry.ModelRoles{Main: in.Main}
	if in.Computer != nil {
		cp := *in.Computer
		out.Computer = &cp
	}
	if in.Approval != nil {
		cp := *in.Approval
		out.Approval = &cp
	}
	if in.Upkeep != nil {
		cp := *in.Upkeep
		out.Upkeep = &cp
	}
	return out
}

func combineCandidates(fromChecks, fromReq []CheckCandidate) []CheckCandidate {
	if len(fromChecks) == 0 && len(fromReq) == 0 {
		return nil
	}
	out := make([]CheckCandidate, 0, len(fromChecks)+len(fromReq))
	for _, c := range fromChecks {
		out = append(out, c.Clone())
	}
	for _, c := range fromReq {
		out = append(out, c.Clone())
	}
	return out
}

func buildRoutineHistory(
	routine fire.Routine,
	trigger fire.Trigger,
	checks ChecksResult,
	unseenItems []CheckCandidate,
	triggerPayload string,
) []ports.Message {
	instruction := strings.TrimSpace(routine.Instruction)
	if instruction == "" {
		instruction = fmt.Sprintf("Execute routine %q.", firstNonEmpty(routine.Name, routine.ID))
	}

	blocks := []ports.ContentBlock{
		{
			Kind: ports.BlockKindText,
			Text: instruction,
		},
	}

	// External check findings, unseen items, and trigger payloads are untrusted
	// data (DOMAIN-FLOWS.md F2); marking Untrusted:true causes contextasm to
	// wrap them in <untrusted_content> boundaries and mark the run tainted.
	var dataBuf strings.Builder
	for _, o := range checks.Outcomes {
		if !o.Passed || strings.TrimSpace(o.Summary) == "" {
			continue
		}
		fmt.Fprintf(&dataBuf, "Check %s (%s): %s\n", o.CheckID, o.Kind, strings.TrimSpace(o.Summary))
	}
	for _, it := range unseenItems {
		if it.Key != "" {
			fmt.Fprintf(&dataBuf, "Item [%s]: %s\n", it.Key, strings.TrimSpace(it.Summary))
		} else if strings.TrimSpace(it.Summary) != "" {
			fmt.Fprintf(&dataBuf, "Item: %s\n", strings.TrimSpace(it.Summary))
		}
		if len(it.Payload) > 0 {
			fmt.Fprintf(&dataBuf, "Payload: %s\n", strings.TrimSpace(string(it.Payload)))
		}
	}
	if payload := strings.TrimSpace(triggerPayload); payload != "" {
		fmt.Fprintf(&dataBuf, "Trigger payload:\n%s\n", payload)
	}
	if dataBuf.Len() > 0 {
		source := "routine_check"
		if trigger.Kind != "" {
			source = "routine_" + string(trigger.Kind)
		}
		blocks = append(blocks, ports.ContentBlock{
			Kind:      ports.BlockKindText,
			Text:      strings.TrimSpace(dataBuf.String()),
			Untrusted: true,
			Source:    source,
		})
	}

	return []ports.Message{
		{
			Role:   ports.RoleUser,
			Blocks: blocks,
		},
	}
}

func buildRoutineMetadata(base map[string]string, routineID, fireID, triggerID, creatingChatID string) map[string]string {
	out := make(map[string]string, len(base)+5)
	for k, v := range base {
		out[k] = v
	}
	out["origin"] = RoutineOrigin
	out["routine_id"] = routineID
	out["fire_id"] = fireID
	if triggerID != "" {
		out["trigger_id"] = triggerID
	}
	if creatingChatID != "" {
		out["creating_chat_id"] = creatingChatID
	}
	return out
}

func extractSummary(res *loop.RunResult, routine fire.Routine) string {
	if res != nil && res.FinalMessage != nil {
		if text := strings.TrimSpace(res.FinalMessage.Text()); text != "" {
			return text
		}
	}
	return fmt.Sprintf("Routine %q completed.", firstNonEmpty(routine.Name, routine.ID))
}

func isCancelledRun(ctx context.Context, res *loop.RunResult, err error) bool {
	if res != nil && (res.Status == loop.StatusCancelled || res.Status == loop.StatusInterrupted) {
		return true
	}
	if errors.Is(err, loop.ErrRunCancelled) || errors.Is(err, context.Canceled) {
		return true
	}
	if ctx != nil && errors.Is(ctx.Err(), context.Canceled) {
		return true
	}
	return false
}

var (
	reURLUserinfo = regexp.MustCompile(`([a-zA-Z][a-zA-Z0-9+.-]*://)([^\s/@:]+:[^\s/@]+@)`)
	reSecretKV    = regexp.MustCompile(`(?i)\b(authorization|cookie|x-bf-vk|password|passwd|secret|api[_-]?key|access[_-]?token|refresh[_-]?token)\s*[:=]\s*(?:Bearer\s+\S+|"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s,;]+)`)
	reBearerToken = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	rePEMBlock    = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]+-----[^-]+-----END [A-Z0-9 ]+-----`)
)

func newSecretScrubber(secrets []contextasm.NamedSecret) func(string) string {
	type pair struct {
		val         string
		replacement string
	}
	pairs := make([]pair, 0, len(secrets))
	for _, s := range secrets {
		if s.Value == "" {
			continue
		}
		repl := "[secret:redacted]"
		if name := strings.TrimSpace(s.Name); name != "" {
			repl = "[secret:" + name + "]"
		}
		pairs = append(pairs, pair{val: s.Value, replacement: repl})
	}
	slices.SortFunc(pairs, func(a, b pair) int {
		if len(a.val) != len(b.val) {
			return len(b.val) - len(a.val)
		}
		return strings.Compare(a.val, b.val)
	})
	return func(s string) string {
		if s == "" {
			return s
		}
		out := s
		for _, p := range pairs {
			out = strings.ReplaceAll(out, p.val, p.replacement)
		}
		out = rePEMBlock.ReplaceAllString(out, "[REDACTED_PEM]")
		out = reURLUserinfo.ReplaceAllString(out, "${1}[REDACTED]@")
		out = reSecretKV.ReplaceAllString(out, "${1}=[REDACTED]")
		out = reBearerToken.ReplaceAllString(out, "${1}[REDACTED]")
		return out
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func optionalTrimmedPtr(s string) *string {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}
