package loop

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func deriveApprovalID(runID string, stepNum, callNum int, callID string) string {
	candidate := fmt.Sprintf("appr_%s_s%d_c%d", runID, stepNum, callNum)
	if len(candidate) <= 26 {
		return candidate
	}
	hashInput := candidate
	if cid := strings.TrimSpace(callID); cid != "" {
		hashInput = candidate + ":" + cid
	}
	sum := sha256.Sum256([]byte(hashInput))
	return "01AP" + strings.ToUpper(hex.EncodeToString(sum[:]))[:22]
}

const (
	// DefaultMaxSteps is the default hard step bound per run (DESIGN.md §5, DOMAIN-FLOWS.md F1).
	DefaultMaxSteps = 50

	// defaultEventEmitTimeout bounds detached writes of terminal events (run.cancelled /
	// run.failed) when the run's own context has already been cancelled.
	defaultEventEmitTimeout = 5 * time.Second

	// deltaChannelBuffer sizes the per-turn delta forwarding buffer between Driver.Stream
	// and the event log forwarder goroutine.
	deltaChannelBuffer = 64
)

var (
	// ErrStepLimit is returned when a run reaches its configured step limit without a final answer.
	ErrStepLimit = errors.New("loop: step_limit exceeded")
	// ErrRunCancelled is returned when a run is cancelled before completion.
	ErrRunCancelled = errors.New("loop: run cancelled")
	// ErrAuditFailed is returned when recording the mandatory pre-dispatch audit entry fails.
	ErrAuditFailed = errors.New("loop: audit record failed")
	// ErrInvalidRun is returned when a Run input fails validation.
	ErrInvalidRun = fmt.Errorf("%w: invalid run", ports.ErrInvalidInput)
)

// RunStatus enumerates the lifecycle states of a bot run (DOMAIN-FLOWS.md F1).
type RunStatus string

const (
	StatusQueued          RunStatus = "queued"
	StatusRunning         RunStatus = "running"
	StatusWaitingApproval RunStatus = "waiting_approval"
	StatusWaitingUser     RunStatus = "waiting_user"
	StatusDone            RunStatus = "done"
	StatusFailed          RunStatus = "failed"
	StatusCancelled       RunStatus = "cancelled"
	StatusInterrupted     RunStatus = "interrupted"
)

// IsTerminal reports whether s represents a completed, failed, cancelled, or interrupted run.
func (s RunStatus) IsTerminal() bool {
	switch s {
	case StatusDone, StatusFailed, StatusCancelled, StatusInterrupted:
		return true
	default:
		return false
	}
}

// EventSink appends typed domain events to the bot's local SQLite event log.
// *eventlog.Log implements EventSink directly.
type EventSink interface {
	Append(ctx context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error)
}

// AuditEntry captures the decision record that MUST be persisted before any tool side effect
// is dispatched (DOMAIN-FLOWS.md F2).
type AuditEntry struct {
	ID             string
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	Origin         string
	CallID         string
	ToolName       string
	Kind           ports.ActionKind
	Decision       ports.PolicyDecision
	ApprovalID     string
	ApprovalAnswer ports.ApprovalAnswerKind
	Outcome        string // "allowed", "denied", "approval_denied"
	At             time.Time
}

// AuditRecorder durably records a tool decision audit row BEFORE dispatch.
// If Record returns a non-nil error, the runner refuses to dispatch the tool call.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) (auditID string, err error)
}

// MemoryAuditRecorder is a concurrency-safe in-memory AuditRecorder useful in unit tests
// and embedded harnesses.
type MemoryAuditRecorder struct {
	mu      sync.Mutex
	entries []AuditEntry
	nextErr error
}

// NewMemoryAuditRecorder creates an empty MemoryAuditRecorder.
func NewMemoryAuditRecorder() *MemoryAuditRecorder {
	return &MemoryAuditRecorder{}
}

// SetNextError configures the next Record call to fail with err (one-shot) so tests can
// verify fail-closed audit-before-dispatch enforcement.
func (m *MemoryAuditRecorder) SetNextError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextErr = err
}

// Record stores entry and returns its assigned audit ID.
func (m *MemoryAuditRecorder) Record(ctx context.Context, entry AuditEntry) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.nextErr != nil {
		err := m.nextErr
		m.nextErr = nil
		return "", err
	}
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("aud_%d", len(m.entries)+1)
	}
	m.entries = append(m.entries, entry)
	return entry.ID, nil
}

// Entries returns a copy of all recorded audit entries in append order.
func (m *MemoryAuditRecorder) Entries() []AuditEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.entries)
}

// DriverResolver resolves a model driver and normalized ModelRef for a bot role.
// (*registry.Registry).DriverForRole matches this signature directly.
type DriverResolver func(
	ctx context.Context,
	roles registry.ModelRoles,
	role registry.RoleName,
) (ports.Driver, registry.ResolvedRole, error)

// RunnerConfig wires the port dependencies and limits for a Runner.
type RunnerConfig struct {
	Events         EventSink
	Tools          *ToolRegistry
	Policy         ports.Policy
	Approvals      ports.Approvals
	Audit          AuditRecorder
	Registry       *registry.Registry
	DriverResolver DriverResolver
	MaxSteps       int
	Clock          ports.Clock
	Telemetry      *telemetry.Providers
	Logger         *slog.Logger
	RuntimeTarget  string
	Pipeline       MultiStepConfig
}

// Run carries the per-run inputs needed by Runner.Execute.
type Run struct {
	ID             string
	AccountID      string
	BotID          string
	ConversationID string
	ParentRunID    string
	Origin         string
	RuntimeTarget  string
	PolicyMode     ports.PolicyMode

	Models          registry.ModelRoles
	PinnedSelection *PinnedSelection

	// Identity optionally carries structured bot/owner/companion/routing metadata
	// injected into contextasm for prompt identity and SOUL.md interpolation (CR-039).
	Identity *interpolate.Identity

	Soul             string
	MemoryOn         bool
	Memory           string
	SharedMemory     string
	MemoryLimitBytes int
	GuestTurn        bool
	Skills           []contextasm.SkillSummary
	Channel          *contextasm.ChannelContext
	History          []ports.Message
	ExtraTools       []ports.ToolSpec
	RecentToolNames  []string
	Secrets          []contextasm.NamedSecret
	Metadata         map[string]string
	Workspace        contextasm.WorkspaceWriter
	Compact          contextasm.CompactConfig

	MaxSteps int
	Fence    *int64

	// Pipeline optionally overrides the runner's default CR-048 MultiStepConfig.
	Pipeline *MultiStepConfig
}

// RunResult summarizes the outcome of a single Runner.Execute call.
type RunResult struct {
	RunID           string
	Status          RunStatus
	Steps           int
	Usage           ports.TokenUsage
	FinalMessage    *ports.Message
	ErrorCode       string
	Duration        time.Duration
	PinnedSelection *PinnedSelection
	Pipeline        *PipelineSummary
}

// Runner executes bot runs through the model-streaming, policy-gated tool-dispatch loop
// specified in docs/spec/DESIGN.md §5 and docs/spec/DOMAIN-FLOWS.md F1/F2.
type Runner struct {
	events        EventSink
	tools         *ToolRegistry
	policy        ports.Policy
	approvals     ports.Approvals
	audit         AuditRecorder
	registry      *registry.Registry
	resolveFn     DriverResolver
	maxSteps      int
	clock         ports.Clock
	runtimeTarget string
	pipelineCfg   MultiStepConfig
	instruments   *telemetry.Instruments
	tracer        trace.Tracer
	logger        *slog.Logger
}

// NewRunner constructs a Runner from cfg.
func NewRunner(cfg RunnerConfig) (*Runner, error) {
	if cfg.Events == nil {
		return nil, fmt.Errorf("%w: event sink is required", ports.ErrInvalidInput)
	}
	if cfg.Registry == nil && cfg.DriverResolver == nil {
		return nil, fmt.Errorf("%w: engine registry or driver resolver is required", ports.ErrInvalidInput)
	}

	tools := cfg.Tools
	if tools == nil {
		tools = NewToolRegistry()
	}

	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = DefaultMaxSteps
	}

	clk := cfg.Clock
	if clk == nil {
		clk = realClock{}
	}

	resolveFn := cfg.DriverResolver
	if resolveFn == nil {
		resolveFn = cfg.Registry.DriverForRole
	}

	var (
		inst   *telemetry.Instruments
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		inst = cfg.Telemetry.Instruments
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.agent.loop")
		}
		logger = cfg.Telemetry.Logger
	}
	if inst == nil {
		var err error
		inst, err = telemetry.NewInstruments(noop.NewMeterProvider().Meter("hugo.agent.loop"))
		if err != nil {
			return nil, fmt.Errorf("loop: init noop instruments: %w", err)
		}
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.agent.loop")
	}
	if logger == nil {
		logger = cfg.Logger
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	rtTarget := normalizeRuntimeTarget(cfg.RuntimeTarget)
	return &Runner{
		events:        cfg.Events,
		tools:         tools,
		policy:        cfg.Policy,
		approvals:     cfg.Approvals,
		audit:         cfg.Audit,
		registry:      cfg.Registry,
		resolveFn:     resolveFn,
		maxSteps:      maxSteps,
		clock:         clk,
		runtimeTarget: rtTarget,
		pipelineCfg:   cfg.Pipeline,
		instruments:   inst,
		tracer:        tracer,
		logger:        logger,
	}, nil
}

// Execute runs the full conversation step loop for run until the model produces a final
// answer, the step limit is reached, an error occurs, or ctx is cancelled.
func (r *Runner) Execute(ctx context.Context, run *Run) (*RunResult, error) {
	if run == nil {
		return nil, fmt.Errorf("%w: run is required", ErrInvalidRun)
	}
	runID := strings.TrimSpace(run.ID)
	botID := strings.TrimSpace(run.BotID)
	convID := strings.TrimSpace(run.ConversationID)
	if runID == "" || botID == "" || convID == "" {
		return nil, fmt.Errorf("%w: run.ID, run.BotID, and run.ConversationID are required", ErrInvalidRun)
	}
	accountID, err := resolveAccountID(ctx, run.AccountID)
	if err != nil {
		return nil, err
	}
	ctx = ports.WithAccount(ctx, accountID)

	origin := normalizeOrigin(run.Origin)
	mode := normalizePolicyMode(run.PolicyMode)
	maxSteps := run.MaxSteps
	if maxSteps <= 0 {
		maxSteps = r.maxSteps
	}

	startedAt := r.clock.Now().UTC()
	ctx, rootSpan := r.tracer.Start(ctx, "run.execute",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("bot_id", botID),
			attribute.String("run_id", runID),
			attribute.String("origin", origin),
		),
	)
	defer rootSpan.End()

	scrub := newSecretScrubber(run.Secrets)
	var totalUsage ports.TokenUsage
	modelName := run.Models.Main.Model
	stepsExecuted := 0
	pinnedSel := run.PinnedSelection.Clone()
	if pinnedSel == nil {
		pinnedSel = PinnedSelectionFromMetadata(run.Metadata)
	}
	var pipelineSummary *PipelineSummary

	finalize := func(status RunStatus, errCode, outcome, errMsg string, finalMsg *ports.Message, retErr error) (*RunResult, error) {
		elapsed := r.clock.Now().UTC().Sub(startedAt)
		if elapsed < 0 {
			elapsed = 0
		}

		// Use a detached context when recording metrics/spans/terminal events so cancelled
		// runs still report accurate telemetry and commit run.cancelled to the event log.
		emitCtx, emitCancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultEventEmitTimeout)
		defer emitCancel()

		nowISO := r.clock.Now().UTC().Format(time.RFC3339Nano)
		usageEv := toEventRunUsage(totalUsage, modelName)

		switch status {
		case StatusDone:
			if _, appendErr := r.events.Append(emitCtx, eventlog.AppendRequest{
				BotID:          botID,
				ConversationID: convID,
				RunID:          runID,
				Fence:          run.Fence,
				At:             r.clock.Now().UTC(),
				Event: gen.RunFinishedEvent{
					RunID:   runID,
					Status:  string(StatusDone),
					Usage:   usageEv,
					EndedAt: nowISO,
				},
			}); appendErr != nil {
				if errors.Is(appendErr, eventlog.ErrStaleFence) {
					status = StatusInterrupted
					errCode = "stale_fence"
					outcome = "interrupted"
					retErr = fmt.Errorf("loop: stale fence on run.finished: %w", appendErr)
				} else {
					status = StatusFailed
					errCode = "eventlog_error"
					outcome = "eventlog_error"
					retErr = fmt.Errorf("loop: append run.finished: %w", appendErr)
				}
			}
		case StatusCancelled:
			_, _ = r.events.Append(emitCtx, eventlog.AppendRequest{
				BotID:          botID,
				ConversationID: convID,
				RunID:          runID,
				Fence:          run.Fence,
				At:             r.clock.Now().UTC(),
				Event: gen.RunCancelledEvent{
					RunID:   runID,
					Status:  string(StatusCancelled),
					Reason:  firstNonEmpty(errMsg, "cancelled"),
					EndedAt: nowISO,
					Usage:   &usageEv,
				},
			})
		case StatusFailed:
			_, _ = r.events.Append(emitCtx, eventlog.AppendRequest{
				BotID:          botID,
				ConversationID: convID,
				RunID:          runID,
				Fence:          run.Fence,
				At:             r.clock.Now().UTC(),
				Event: gen.RunFailedEvent{
					RunID:        runID,
					Status:       string(StatusFailed),
					ErrorCode:    firstNonEmpty(errCode, "run_failed"),
					ErrorMessage: scrub(errMsg),
					EndedAt:      nowISO,
					Usage:        &usageEv,
				},
			})
		case StatusInterrupted:
			// Fencing was lost to a newer epoch; never write another event under the stale fence.
		}

		r.instruments.Runs.Add(emitCtx, 1,
			attribute.String("status", string(status)),
			attribute.String("origin", origin),
		)
		r.instruments.RunDuration.Record(emitCtx, elapsed.Seconds(),
			attribute.String("origin", origin),
		)
		rtTarget := r.runtimeTarget
		if strings.TrimSpace(run.RuntimeTarget) != "" {
			rtTarget = normalizeRuntimeTarget(run.RuntimeTarget)
		}
		triggerKind := normalizeTriggerKind(origin)
		runOutcome := normalizeRunOutcome(status)
		elapsedSec := elapsed.Seconds()
		if elapsedSec < 0 {
			elapsedSec = 0
		}
		r.instruments.RuntimeRunDuration.Record(emitCtx, elapsedSec,
			attribute.String("runtime_target", rtTarget),
			attribute.String("trigger_kind", triggerKind),
			attribute.String("outcome", runOutcome),
		)
		r.instruments.RuntimeComputeSeconds.Add(emitCtx, elapsedSec,
			attribute.String("runtime_target", rtTarget),
			attribute.String("trigger_kind", triggerKind),
			attribute.String("outcome", runOutcome),
		)

		rootSpan.SetAttributes(
			attribute.String("status", string(status)),
			attribute.Int("steps", stepsExecuted),
		)
		if retErr != nil {
			rootSpan.RecordError(retErr)
			rootSpan.SetStatus(codes.Error, string(status))
		} else {
			rootSpan.SetStatus(codes.Ok, string(status))
		}

		r.logger.InfoContext(ctx, "run.run_loop",
			slog.String("account_id", accountID),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.String("origin", origin),
			slog.String("status", string(status)),
			slog.String("outcome", outcome),
			slog.Int("steps", stepsExecuted),
			slog.String("error_code", errCode),
		)

		return &RunResult{
			RunID:           runID,
			Status:          status,
			Steps:           stepsExecuted,
			Usage:           totalUsage,
			FinalMessage:    finalMsg,
			ErrorCode:       errCode,
			Duration:        elapsed,
			PinnedSelection: pinnedSel.Clone(),
			Pipeline:        pipelineSummary.Clone(),
		}, retErr
	}

	if err := ctx.Err(); err != nil {
		return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled before start", nil, fmt.Errorf("%w: %w", ErrRunCancelled, err))
	}

	mainDriver, mainRole, err := r.resolveFn(ctx, run.Models, registry.RoleMain)
	if err != nil {
		if ctx.Err() != nil {
			return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled during engine resolution", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
		}
		return finalize(StatusFailed, "engine_unavailable", "engine_unavailable", err.Error(), nil, fmt.Errorf("loop: resolve main driver: %w", err))
	}
	if mainRole.Ref.Model != "" {
		modelName = mainRole.Ref.Model
	}

	compactCfg := run.Compact
	if compactCfg.Workspace == nil && run.Workspace != nil {
		compactCfg.Workspace = run.Workspace
	}
	if compactCfg.UpkeepDriver == nil {
		if upkeepDriver, upkeepRole, upkeepErr := r.resolveFn(ctx, run.Models, registry.RoleUpkeep); upkeepErr == nil && upkeepDriver != nil {
			compactCfg.UpkeepDriver = upkeepDriver
			if compactCfg.UpkeepModel == "" {
				compactCfg.UpkeepModel = upkeepRole.Ref.Model
			}
		}
	}
	if compactCfg.ContextWindow <= 0 && r.registry != nil && mainRole.Ref.Engine != "" && mainRole.Ref.Model != "" {
		if _, info, lookupErr := r.registry.LookupModel(ctx, mainRole.Ref); lookupErr == nil && info.ContextWindow > 0 {
			compactCfg.ContextWindow = info.ContextWindow
		}
	}

	turnEffort := pinnedSel.TurnEffort(mainRole.Ref.Effort)
	turnMetadata := pinnedSel.ApplyMetadata(run.Metadata, convID)

	var resolvedIdentity *interpolate.Identity
	if run.Identity != nil {
		idCopy := *run.Identity
		if idCopy.BotID == "" {
			idCopy.BotID = botID
		}
		if idCopy.AccountID == "" {
			idCopy.AccountID = accountID
		}
		if idCopy.Model == "" {
			idCopy.Model = modelName
		}
		if pinnedSel != nil && string(pinnedSel.SelectionMode) != "" {
			selMode := string(pinnedSel.SelectionMode)
			selEffort := string(pinnedSel.ReasoningEffort)
			if selEffort == "" {
				selEffort = turnEffort
			}
			idCopy.RoutingMode = interpolate.RoutingModeFromSelection(selMode, selMode, selEffort, modelName)
		} else if idCopy.RoutingMode == "" {
			idCopy.RoutingMode = interpolate.RoutingModeFromSelection("", "", turnEffort, modelName)
		}
		resolvedIdentity = &idCopy
	}

	ctxAsmStart := r.clock.Now().UTC()
	tc, err := contextasm.Assemble(ctx, contextasm.Input{
		AccountID:        accountID,
		BotID:            botID,
		RunID:            runID,
		Model:            modelName,
		Effort:           turnEffort,
		Identity:         resolvedIdentity,
		Soul:             run.Soul,
		MemoryOn:         run.MemoryOn,
		Memory:           run.Memory,
		SharedMemory:     run.SharedMemory,
		MemoryLimitBytes: run.MemoryLimitBytes,
		GuestTurn:        run.GuestTurn,
		Skills:           run.Skills,
		Channel:          run.Channel,
		History:          run.History,
		Tools:            mergeToolSpecs(r.tools.Specs(), run.ExtraTools),
		RecentToolNames:  run.RecentToolNames,
		Secrets:          run.Secrets,
		Metadata:         turnMetadata,
		Compact:          compactCfg,
		Logger:           r.logger,
	})
	ctxAsmMs := float64(r.clock.Now().UTC().Sub(ctxAsmStart).Microseconds()) / 1000.0
	if ctxAsmMs < 0 {
		ctxAsmMs = 0
	}
	if err != nil {
		r.instruments.PipelineStageDuration.Record(ctx, ctxAsmMs,
			attribute.String("stage", "context_assembly"),
			attribute.String("outcome", "failed"),
		)
		if ctx.Err() != nil {
			return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled during context assembly", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
		}
		return finalize(StatusFailed, "context_assembly_failed", "context_assembly_failed", err.Error(), nil, fmt.Errorf("loop: assemble context: %w", err))
	}
	r.instruments.PipelineStageDuration.Record(ctx, ctxAsmMs,
		attribute.String("stage", "context_assembly"),
		attribute.String("outcome", "ok"),
	)

	// CR-048: initialize multi-step pipeline tracking (pre_ai -> [followup] -> [plan] -> step loop -> evaluate -> conclude).
	rawPipeCfg := r.pipelineCfg
	if run.Pipeline != nil {
		rawPipeCfg = *run.Pipeline
	}
	pipeCfg := rawPipeCfg.Normalized(maxSteps)
	isFollowUp := DetectFollowUp(run.History)
	latestUserPrompt := ExtractLatestUserPrompt(run.History)
	multiStep := false
	switch pipeCfg.Mode {
	case MultiStepEnabled:
		multiStep = true
	case MultiStepDisabled:
		multiStep = false
	default:
		// Unattended background routine runs use the CR-018 Stage 7 settle
		// framing/sentinel contract; do not auto-trigger conversational
		// multi-step loops on boilerplate unattended framing unless explicitly enabled.
		if origin != "routine" {
			multiStep = ShouldRunMultiStep(latestUserPrompt, isFollowUp, pipeCfg)
		}
	}
	var taskPlan TaskPlan
	if multiStep {
		taskPlan = BuildTaskPlan(latestUserPrompt, isFollowUp, pipeCfg.MaxPipelineSteps)
	}
	maxPipelineSteps := 1
	if multiStep {
		maxPipelineSteps = pipeCfg.MaxPipelineSteps
	}

	stageHits := make(map[string]int, 8)
	var stepTraces []StepTrace
	recordPipelineStage := func(
		stage PipelineStage,
		stepIdx int,
		pctComplete int,
		confPct int,
		nextAction string,
		outcome string,
		durationMs float64,
	) {
		if durationMs < 0 {
			durationMs = 0
		}
		stageHits[string(stage)]++
		r.instruments.PipelineStageHits.Add(ctx, 1,
			attribute.String("stage", string(stage)),
			attribute.String("outcome", outcome),
			attribute.Bool("is_followup", isFollowUp),
		)
		r.instruments.PipelineStageDuration.Record(ctx, durationMs,
			attribute.String("stage", string(stage)),
			attribute.String("outcome", outcome),
		)
		r.logger.InfoContext(ctx, "agent.pipeline.stage",
			slog.String("account_id", accountID),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.String("stage", string(stage)),
			slog.Int("step_index", stepIdx),
			slog.Int("max_steps", maxPipelineSteps),
			slog.Int("percent_complete", pctComplete),
			slog.Int("confidence_pct", confPct),
			slog.String("next_action", nextAction),
			slog.Bool("is_followup", isFollowUp),
			slog.Bool("multi_step", multiStep),
			slog.String("outcome", outcome),
			slog.Float64("duration_ms", math.Round(durationMs*100)/100),
		)
	}

	preAINext := string(StageExecute)
	if multiStep {
		preAINext = string(StagePlan)
	} else if isFollowUp {
		preAINext = string(StageFollowUp)
	}
	recordPipelineStage(StagePreAI, 0, 0, 0, preAINext, "ok", ctxAsmMs)

	if isFollowUp {
		followUpStart := r.clock.Now().UTC()
		followUpNext := string(StageExecute)
		if multiStep {
			followUpNext = string(StagePlan)
		}
		followUpMs := float64(r.clock.Now().UTC().Sub(followUpStart).Microseconds()) / 1000.0
		recordPipelineStage(StageFollowUp, 0, 0, 0, followUpNext, "ok", followUpMs)
	}

	if multiStep {
		planStart := r.clock.Now().UTC()
		firstStage := taskPlan.StepForIndex(1)
		planMs := float64(r.clock.Now().UTC().Sub(planStart).Microseconds()) / 1000.0
		recordPipelineStage(StagePlan, 0, 0, 0, string(firstStage.Stage), "ok", planMs)
	}

	if _, err := r.events.Append(ctx, eventlog.AppendRequest{
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
		Fence:          run.Fence,
		At:             startedAt,
		Event: gen.RunStartedEvent{
			RunID:       runID,
			Status:      string(StatusRunning),
			Model:       modelName,
			Origin:      origin,
			ParentRunID: run.ParentRunID,
			StartedAt:   startedAt.Format(time.RFC3339Nano),
		},
	}); err != nil {
		if errors.Is(err, eventlog.ErrStaleFence) {
			return finalize(StatusInterrupted, "stale_fence", "interrupted", "stale fence on run.started", nil, fmt.Errorf("loop: stale fence: %w", err))
		}
		if ctx.Err() != nil {
			return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled during run.started", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
		}
		return finalize(StatusFailed, "eventlog_error", "eventlog_error", err.Error(), nil, fmt.Errorf("loop: append run.started: %w", err))
	}

	pipelineStepIdx := 1
	var prevAssessment *StepAssessment

	for step := 0; step < maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled before step", nil, fmt.Errorf("%w: %w", ErrRunCancelled, err))
		}
		stepsExecuted = step + 1

		turnReq := tc.Request()
		currentStage := StageExecute
		nextPlannedAction := "conclude"
		emitTextDeltas := true
		filterAssessmentDeltas := true

		if multiStep {
			planned := taskPlan.StepForIndex(pipelineStepIdx)
			currentStage = planned.Stage
			nextPlannedAction = planned.NextAction
			sysBlocks := make([]ports.ContentBlock, len(turnReq.System), len(turnReq.System)+1)
			copy(sysBlocks, turnReq.System)
			sysBlocks = append(sysBlocks, ports.ContentBlock{
				Kind: ports.BlockKindText,
				Text: BuildStepSystemDirective(taskPlan, pipelineStepIdx, maxPipelineSteps, prevAssessment),
			})
			turnReq.System = sysBlocks
			// Stream text deltas live only on the guaranteed final step so intermediate
			// scratchpads never leak or concatenate if an earlier step loops again.
			emitTextDeltas = pipelineStepIdx >= maxPipelineSteps
			filterAssessmentDeltas = emitTextDeltas
		}

		turnStart := r.clock.Now().UTC()
		msg, streamErr, forwardErr := r.streamTurnWithOptions(ctx, run, mainDriver, turnReq, step, scrub, emitTextDeltas, filterAssessmentDeltas)
		turnMs := float64(r.clock.Now().UTC().Sub(turnStart).Microseconds()) / 1000.0
		if turnMs < 0 {
			turnMs = 0
		}
		turnStageOutcome := "ok"
		if streamErr != nil || forwardErr != nil || msg == nil {
			turnStageOutcome = "failed"
		}
		r.instruments.PipelineStageDuration.Record(ctx, turnMs,
			attribute.String("stage", "inference"),
			attribute.String("outcome", turnStageOutcome),
		)
		if errors.Is(forwardErr, eventlog.ErrStaleFence) {
			return finalize(StatusInterrupted, "stale_fence", "interrupted", "stale fence during streaming", nil, fmt.Errorf("loop: stale fence: %w", forwardErr))
		}
		if ctx.Err() != nil {
			return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled during streaming", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
		}
		if streamErr != nil {
			return finalize(StatusFailed, "engine_error", "engine_error", streamErr.Error(), nil, fmt.Errorf("loop: step %d stream: %w", step+1, streamErr))
		}
		if forwardErr != nil {
			return finalize(StatusFailed, "eventlog_error", "eventlog_error", forwardErr.Error(), nil, fmt.Errorf("loop: step %d delta append: %w", step+1, forwardErr))
		}
		if msg == nil {
			return finalize(StatusFailed, "empty_response", "empty_response", "engine returned nil message", nil, fmt.Errorf("loop: step %d returned nil message", step+1))
		}

		addUsage(&totalUsage, msg.Usage)
		if msg.Model != "" {
			modelName = msg.Model
		}

		calls := msg.ToolCalls()
		if len(calls) > 0 {
			cleanToolMsg := stripAssessmentFromMessage(msg)
			if err := tc.Append(ctx, *cleanToolMsg); err != nil {
				return finalize(StatusFailed, "context_error", "context_error", err.Error(), nil, fmt.Errorf("loop: append assistant message: %w", err))
			}

			eventBlocks := cleanToolMsg.Blocks
			if multiStep && !emitTextDeltas {
				// Intermediate multi-step tool turns must not publish working
				// scratchpad text as user-facing assistant prose; keep tool_call blocks.
				eventBlocks = stripTextBlocksForEvent(cleanToolMsg.Blocks)
			}
			msgAt := r.clock.Now().UTC()
			if _, err := r.events.Append(ctx, eventlog.AppendRequest{
				BotID:          botID,
				ConversationID: convID,
				RunID:          runID,
				Fence:          run.Fence,
				At:             msgAt,
				Event: gen.MessageCreatedEvent{
					ID:             fmt.Sprintf("%s-msg-%d", runID, step+1),
					Role:           string(ports.RoleAssistant),
					Blocks:         mapMessageBlocks(eventBlocks, scrub),
					ConversationID: convID,
					RunID:          runID,
					CreatedAt:      msgAt.Format(time.RFC3339Nano),
				},
			}); err != nil {
				if errors.Is(err, eventlog.ErrStaleFence) {
					return finalize(StatusInterrupted, "stale_fence", "interrupted", "stale fence on message.created", nil, fmt.Errorf("loop: stale fence: %w", err))
				}
				if ctx.Err() != nil {
					return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled on message.created", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
				}
				return finalize(StatusFailed, "eventlog_error", "eventlog_error", err.Error(), nil, fmt.Errorf("loop: append message.created: %w", err))
			}

			for callIdx, call := range calls {
				if err := ctx.Err(); err != nil {
					return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled before tool call", nil, fmt.Errorf("%w: %w", ErrRunCancelled, err))
				}

				termStatus, termCode, termMsg, callErr := r.handleToolCall(
					ctx, run, accountID, origin, mode, tc, step, callIdx, call, scrub,
				)
				if callErr != nil {
					return finalize(termStatus, termCode, termCode, termMsg, nil, callErr)
				}
			}

			compactStart := r.clock.Now().UTC()
			compacted, compactErr := tc.CompactIfNeeded(ctx)
			compactMs := float64(r.clock.Now().UTC().Sub(compactStart).Microseconds()) / 1000.0
			if compactMs < 0 {
				compactMs = 0
			}
			if compactErr != nil {
				r.instruments.PipelineStageDuration.Record(ctx, compactMs,
					attribute.String("stage", "compaction"),
					attribute.String("outcome", "failed"),
				)
				if ctx.Err() != nil {
					return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled during compaction", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
				}
				return finalize(StatusFailed, "compaction_error", "compaction_error", compactErr.Error(), nil, fmt.Errorf("loop: compact context: %w", compactErr))
			}
			if compacted.Summarized || compacted.ScreenshotsPruned > 0 {
				r.instruments.PipelineStageDuration.Record(ctx, compactMs,
					attribute.String("stage", "compaction"),
					attribute.String("outcome", "ok"),
				)
			}
			continue
		}

		// No tool calls: evaluate the completed pipeline stage.
		rawText := extractAssistantText(msg)
		plannedCount := 1
		if multiStep {
			plannedCount = len(taskPlan.Steps)
		}
		evalStart := r.clock.Now().UTC()
		assessment, _ := ParseStepAssessment(
			rawText,
			pipelineStepIdx,
			plannedCount,
			maxPipelineSteps,
			currentStage,
			nextPlannedAction,
			multiStep,
		)
		evalMs := float64(r.clock.Now().UTC().Sub(evalStart).Microseconds()) / 1000.0

		cleanMsg := msg
		if multiStep || strings.Contains(strings.ToLower(rawText), assessmentOpenTag) {
			cleanMsg = stripAssessmentFromMessage(msg)
		}

		reportedStage := currentStage
		if multiStep && assessment.Stage != "" &&
			(assessment.Stage == StageResearch || assessment.Stage == StageDecide || assessment.Stage == StageExecute || assessment.Stage == StageFollowUp) {
			reportedStage = assessment.Stage
		}

		recordPipelineStage(
			reportedStage,
			pipelineStepIdx,
			assessment.PercentComplete,
			assessment.ConfidencePct,
			assessment.NextAction,
			"ok",
			turnMs,
		)

		evalOutcome := "ok"
		if multiStep && !assessment.Parsed {
			evalOutcome = "fallback"
		}
		recordPipelineStage(
			StageEvaluate,
			pipelineStepIdx,
			assessment.PercentComplete,
			assessment.ConfidencePct,
			assessment.NextAction,
			evalOutcome,
			evalMs,
		)
		r.instruments.PipelinePercentComplete.Record(ctx, float64(assessment.PercentComplete),
			attribute.String("phase", "step"),
		)
		r.instruments.PipelineConfidencePct.Record(ctx, float64(assessment.ConfidencePct),
			attribute.String("phase", "step"),
		)
		stepTraces = append(stepTraces, StepTrace{
			StepIndex:        pipelineStepIdx,
			Stage:            reportedStage,
			PercentComplete:  assessment.PercentComplete,
			ConfidencePct:    assessment.ConfidencePct,
			NextAction:       assessment.NextAction,
			DurationMs:       math.Round(turnMs*100) / 100,
			Outcome:          evalOutcome,
			AssessmentParsed: assessment.Parsed,
		})

		cont := false
		concludedBy := ConcludedBySingleStep
		if multiStep {
			cont, concludedBy = ShouldContinuePipeline(
				ctx,
				r.clock.Now().UTC(),
				assessment,
				pipelineStepIdx,
				maxPipelineSteps,
				step+1,
				maxSteps,
				pipeCfg,
			)
		}

		if cont {
			// Advance the working conversation context cleanly with strictly
			// alternating non-empty assistant/user turns (never emitting scratchpad
			// assistant text as a final user-facing message.created event, and never
			// appending an empty assistant turn that Vertex/Anthropic reject with 400).
			workingMsg := *cleanMsg
			if !messageHasSerializableContent(&workingMsg) {
				workingBlocks := make([]ports.ContentBlock, 0, len(workingMsg.Blocks)+1)
				for _, blk := range workingMsg.Blocks {
					if blk.Kind == ports.BlockKindText && strings.TrimSpace(blk.Text) == "" {
						continue
					}
					workingBlocks = append(workingBlocks, blk)
				}
				workingBlocks = append(workingBlocks, ports.ContentBlock{
					Kind: ports.BlockKindText,
					Text: fmt.Sprintf(
						"Step %d (%s) recorded: %d%% complete, %d%% confidence; proceeding to %s.",
						pipelineStepIdx,
						reportedStage,
						assessment.PercentComplete,
						assessment.ConfidencePct,
						assessment.NextAction,
					),
				})
				workingMsg.Blocks = workingBlocks
			}
			if err := tc.Append(ctx, workingMsg); err != nil {
				return finalize(StatusFailed, "context_error", "context_error", err.Error(), nil, fmt.Errorf("loop: append intermediate step message: %w", err))
			}
			nextIdx := pipelineStepIdx + 1
			contPrompt := BuildStepContinuationPrompt(taskPlan, nextIdx, maxPipelineSteps, assessment)
			if err := tc.Append(ctx, ports.Message{
				Role: ports.RoleUser,
				Blocks: []ports.ContentBlock{
					{Kind: ports.BlockKindText, Text: contPrompt},
				},
			}); err != nil {
				return finalize(StatusFailed, "context_error", "context_error", err.Error(), nil, fmt.Errorf("loop: append step continuation prompt: %w", err))
			}
			compactStart := r.clock.Now().UTC()
			compacted, compactErr := tc.CompactIfNeeded(ctx)
			compactMs := float64(r.clock.Now().UTC().Sub(compactStart).Microseconds()) / 1000.0
			if compactMs < 0 {
				compactMs = 0
			}
			if compactErr != nil {
				r.instruments.PipelineStageDuration.Record(ctx, compactMs,
					attribute.String("stage", "compaction"),
					attribute.String("outcome", "failed"),
				)
				if ctx.Err() != nil {
					return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled during compaction", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
				}
				return finalize(StatusFailed, "compaction_error", "compaction_error", compactErr.Error(), nil, fmt.Errorf("loop: compact context: %w", compactErr))
			}
			if compacted.Summarized || compacted.ScreenshotsPruned > 0 {
				r.instruments.PipelineStageDuration.Record(ctx, compactMs,
					attribute.String("stage", "compaction"),
					attribute.String("outcome", "ok"),
				)
			}
			assessCopy := assessment
			prevAssessment = &assessCopy
			pipelineStepIdx = nextIdx
			continue
		}

		// Conclude: persist clean user-facing assistant message and emit pipeline summary.
		if !emitTextDeltas {
			for bIdx, blk := range cleanMsg.Blocks {
				if blk.Kind != ports.BlockKindText || blk.Text == "" {
					continue
				}
				idx := clampInt32(bIdx)
				if _, err := r.events.Append(ctx, eventlog.AppendRequest{
					BotID:          botID,
					ConversationID: convID,
					RunID:          runID,
					Fence:          run.Fence,
					At:             r.clock.Now().UTC(),
					Event: gen.RunDeltaEvent{
						RunID:      runID,
						Status:     string(StatusRunning),
						Kind:       string(ports.DeltaText),
						BlockIndex: &idx,
						Text:       scrub(blk.Text),
					},
				}); err != nil {
					if errors.Is(err, eventlog.ErrStaleFence) {
						return finalize(StatusInterrupted, "stale_fence", "interrupted", "stale fence on final delta", nil, fmt.Errorf("loop: stale fence: %w", err))
					}
					if ctx.Err() != nil {
						return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled on final delta", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
					}
					return finalize(StatusFailed, "eventlog_error", "eventlog_error", err.Error(), nil, fmt.Errorf("loop: append final delta: %w", err))
				}
			}
		}
		if err := tc.Append(ctx, *cleanMsg); err != nil {
			return finalize(StatusFailed, "context_error", "context_error", err.Error(), nil, fmt.Errorf("loop: append assistant message: %w", err))
		}

		msgAt := r.clock.Now().UTC()
		if _, err := r.events.Append(ctx, eventlog.AppendRequest{
			BotID:          botID,
			ConversationID: convID,
			RunID:          runID,
			Fence:          run.Fence,
			At:             msgAt,
			Event: gen.MessageCreatedEvent{
				ID:             fmt.Sprintf("%s-msg-%d", runID, step+1),
				Role:           string(ports.RoleAssistant),
				Blocks:         mapMessageBlocks(cleanMsg.Blocks, scrub),
				ConversationID: convID,
				RunID:          runID,
				CreatedAt:      msgAt.Format(time.RFC3339Nano),
			},
		}); err != nil {
			if errors.Is(err, eventlog.ErrStaleFence) {
				return finalize(StatusInterrupted, "stale_fence", "interrupted", "stale fence on message.created", nil, fmt.Errorf("loop: stale fence: %w", err))
			}
			if ctx.Err() != nil {
				return finalize(StatusCancelled, "cancelled", "cancelled", "run cancelled on message.created", nil, fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err()))
			}
			return finalize(StatusFailed, "eventlog_error", "eventlog_error", err.Error(), nil, fmt.Errorf("loop: append message.created: %w", err))
		}

		concludeStart := r.clock.Now().UTC()
		concludeMs := float64(r.clock.Now().UTC().Sub(concludeStart).Microseconds()) / 1000.0
		recordPipelineStage(
			StageConclude,
			pipelineStepIdx,
			assessment.PercentComplete,
			assessment.ConfidencePct,
			"conclude",
			"ok",
			concludeMs,
		)

		pipeModeLabel := "single_step"
		if multiStep {
			pipeModeLabel = "multi_step"
		}
		r.instruments.PipelineSteps.Record(ctx, float64(pipelineStepIdx),
			attribute.String("mode", pipeModeLabel),
			attribute.String("concluded_by", concludedBy),
		)
		r.instruments.PipelinePercentComplete.Record(ctx, float64(assessment.PercentComplete),
			attribute.String("phase", "final"),
		)
		r.instruments.PipelineConfidencePct.Record(ctx, float64(assessment.ConfidencePct),
			attribute.String("phase", "final"),
		)

		hitsCopy := make(map[string]int, len(stageHits))
		for k, v := range stageHits {
			hitsCopy[k] = v
		}
		pipelineSummary = &PipelineSummary{
			MultiStep:            multiStep,
			IsFollowUp:           isFollowUp,
			StepsTaken:           pipelineStepIdx,
			MaxSteps:             maxPipelineSteps,
			TargetConfidence:     pipeCfg.TargetConfidence,
			StageHits:            hitsCopy,
			Stages:               append([]StepTrace(nil), stepTraces...),
			FinalPercentComplete: assessment.PercentComplete,
			FinalConfidencePct:   assessment.ConfidencePct,
			ConcludedBy:          concludedBy,
		}
		r.logger.InfoContext(ctx, "agent.pipeline.complete",
			slog.String("account_id", accountID),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.Int("steps_taken", pipelineStepIdx),
			slog.Any("stage_hits", hitsCopy),
			slog.Int("final_percent_complete", assessment.PercentComplete),
			slog.Int("final_confidence_pct", assessment.ConfidencePct),
			slog.Bool("is_followup", isFollowUp),
			slog.Bool("multi_step", multiStep),
			slog.String("concluded_by", concludedBy),
		)

		return finalize(StatusDone, "", "done", "", cleanMsg, nil)
	}

	return finalize(
		StatusFailed,
		"step_limit",
		"step_limit",
		fmt.Sprintf("run reached step limit (%d)", maxSteps),
		nil,
		fmt.Errorf("%w: exceeded %d steps", ErrStepLimit, maxSteps),
	)
}

// emitQueuedCancellation appends a run.cancelled event and records terminal run metrics
// when Queue.Cancel cancels a run before Runner.Execute ever starts.
func (r *Runner) emitQueuedCancellation(ctx context.Context, run *Run, reason string) {
	if r == nil || run == nil {
		return
	}
	accountID, err := resolveAccountID(ctx, run.AccountID)
	if err != nil {
		return
	}
	origin := normalizeOrigin(run.Origin)
	emitCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultEventEmitTimeout)
	defer cancel()

	now := r.clock.Now().UTC()
	_, _ = r.events.Append(emitCtx, eventlog.AppendRequest{
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
		Fence:          run.Fence,
		At:             now,
		Event: gen.RunCancelledEvent{
			RunID:   run.ID,
			Status:  string(StatusCancelled),
			Reason:  firstNonEmpty(reason, "cancelled"),
			EndedAt: now.Format(time.RFC3339Nano),
		},
	})
	r.instruments.Runs.Add(emitCtx, 1,
		attribute.String("status", string(StatusCancelled)),
		attribute.String("origin", origin),
	)
	r.instruments.RunDuration.Record(emitCtx, 0,
		attribute.String("origin", origin),
	)
	r.logger.InfoContext(emitCtx, "run.run_loop",
		slog.String("account_id", accountID),
		slog.String("bot_id", run.BotID),
		slog.String("run_id", run.ID),
		slog.String("origin", origin),
		slog.String("status", string(StatusCancelled)),
		slog.String("outcome", "cancelled"),
		slog.Int("steps", 0),
		slog.String("error_code", "cancelled"),
	)
}

func (r *Runner) streamTurn(
	ctx context.Context,
	run *Run,
	driver ports.Driver,
	req ports.TurnRequest,
	step int,
	scrub func(string) string,
) (*ports.Message, error, error) {
	return r.streamTurnWithOptions(ctx, run, driver, req, step, scrub, true, false)
}

func (r *Runner) streamTurnWithOptions(
	ctx context.Context,
	run *Run,
	driver ports.Driver,
	req ports.TurnRequest,
	step int,
	scrub func(string) string,
	emitTextDeltas bool,
	filterAssessment bool,
) (*ports.Message, error, error) {
	turnCtx, turnSpan := r.tracer.Start(ctx, "run.model_turn",
		trace.WithAttributes(
			attribute.Int("step", step+1),
			attribute.String("model", req.Model),
		),
	)
	defer turnSpan.End()

	stepCtx, stepCancel := context.WithCancel(turnCtx)
	defer stepCancel()

	deltas := make(chan ports.Delta, deltaChannelBuffer)
	forwardDone := make(chan error, 1)

	go func() {
		var firstErr error
		var textFilter assessmentStreamFilter
		var thinkingFilter assessmentStreamFilter
		var lastTextBlockIdx int32
		var lastThinkingBlockIdx int32
		hasTextBlock := false
		hasThinkingBlock := false

		emitFilteredDelta := func(kind ports.DeltaKind, blockIdx int32, text string) {
			if firstErr != nil || text == "" {
				return
			}
			idx := blockIdx
			deltaEv := gen.RunDeltaEvent{
				RunID:      run.ID,
				Status:     string(StatusRunning),
				Kind:       string(kind),
				BlockIndex: &idx,
				Text:       scrub(text),
			}
			if _, appendErr := r.events.Append(stepCtx, eventlog.AppendRequest{
				BotID:          run.BotID,
				ConversationID: run.ConversationID,
				RunID:          run.ID,
				Fence:          run.Fence,
				At:             r.clock.Now().UTC(),
				Event:          deltaEv,
			}); appendErr != nil {
				firstErr = appendErr
				stepCancel()
			}
		}

		for d := range deltas {
			if firstErr != nil {
				// Keep draining until Driver.Stream closes deltas so Stream never deadlocks.
				continue
			}
			if !emitTextDeltas && (d.Kind == ports.DeltaText || d.Kind == ports.DeltaThinking) {
				continue
			}
			idx := clampInt32(d.Index)
			if filterAssessment && d.Kind == ports.DeltaText {
				hasTextBlock = true
				lastTextBlockIdx = idx
				safeChunk := textFilter.Push(d.Text)
				if safeChunk == "" {
					continue
				}
				d.Text = safeChunk
			} else if filterAssessment && d.Kind == ports.DeltaThinking {
				hasThinkingBlock = true
				lastThinkingBlockIdx = idx
				safeChunk := thinkingFilter.Push(d.Text)
				if safeChunk == "" {
					continue
				}
				d.Text = safeChunk
			}
			deltaEv := gen.RunDeltaEvent{
				RunID:          run.ID,
				Status:         string(StatusRunning),
				Kind:           string(d.Kind),
				BlockIndex:     &idx,
				Text:           scrub(d.Text),
				ToolCallID:     d.ToolCallID,
				ToolName:       d.ToolName,
				ArgumentsDelta: scrub(d.ArgumentsDelta),
			}
			if d.Usage != nil {
				u := toEventRunUsage(*d.Usage, req.Model)
				deltaEv.Usage = &u
			}
			if _, appendErr := r.events.Append(stepCtx, eventlog.AppendRequest{
				BotID:          run.BotID,
				ConversationID: run.ConversationID,
				RunID:          run.ID,
				Fence:          run.Fence,
				At:             r.clock.Now().UTC(),
				Event:          deltaEv,
			}); appendErr != nil {
				firstErr = appendErr
				stepCancel()
			}
		}
		if emitTextDeltas && filterAssessment && firstErr == nil {
			if hasThinkingBlock {
				if rem := thinkingFilter.Flush(); rem != "" {
					emitFilteredDelta(ports.DeltaThinking, lastThinkingBlockIdx, rem)
				}
			}
			if hasTextBlock {
				if rem := textFilter.Flush(); rem != "" {
					emitFilteredDelta(ports.DeltaText, lastTextBlockIdx, rem)
				}
			}
		}
		forwardDone <- firstErr
	}()

	msg, streamErr := driver.Stream(stepCtx, req, deltas)
	forwardErr := <-forwardDone

	if streamErr != nil {
		turnSpan.RecordError(streamErr)
		turnSpan.SetStatus(codes.Error, "stream_failed")
	} else if forwardErr != nil {
		turnSpan.RecordError(forwardErr)
		turnSpan.SetStatus(codes.Error, "delta_forward_failed")
	} else {
		turnSpan.SetStatus(codes.Ok, "ok")
	}
	return msg, streamErr, forwardErr
}

func (r *Runner) handleToolCall(
	ctx context.Context,
	run *Run,
	accountID string,
	origin string,
	mode ports.PolicyMode,
	tc *contextasm.TurnContext,
	step int,
	callIdx int,
	call ports.ToolCall,
	scrub func(string) string,
) (RunStatus, string, string, error) {
	reg, exists := r.tools.Lookup(call.Name)
	toolClass := ToolClassBuiltin
	var annotations *ports.ToolAnnotations
	if exists {
		toolClass = reg.Class
		annotations = reg.Annotations
	}
	actionKind := classifyToolCall(call, reg, exists)

	if r.policy == nil {
		return StatusFailed, "policy_unconfigured", "policy engine is not configured", fmt.Errorf("%w: policy engine is required", ports.ErrInvalidInput)
	}

	policyReq := ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
		Origin:         origin,
		Mode:           mode,
		Tainted:        tc.Tainted(),
		Call:           call,
		Kind:           actionKind,
		ReadOnlyHint:   annotations != nil && annotations.ReadOnlyHint,
	}

	policyCtx, policySpan := r.tracer.Start(ctx, "run.policy_decide",
		trace.WithAttributes(
			attribute.Int("step", step+1),
			attribute.String("kind", string(actionKind)),
		),
	)
	decision, policyErr := r.policy.Decide(policyCtx, policyReq)
	if policyErr != nil {
		policySpan.RecordError(policyErr)
		policySpan.SetStatus(codes.Error, "policy_error")
		policySpan.End()
		if ctx.Err() != nil {
			return StatusCancelled, "cancelled", "run cancelled during policy decision", fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err())
		}
		return StatusFailed, "policy_error", policyErr.Error(), fmt.Errorf("loop: policy.Decide for %q: %w", call.Name, policyErr)
	}
	effKind := decision.Kind
	if effKind == "" {
		effKind = actionKind
	}
	policySpan.SetAttributes(
		attribute.String("kind", string(effKind)),
		attribute.String("outcome", string(decision.Outcome)),
	)
	policySpan.SetStatus(codes.Ok, string(decision.Outcome))
	policySpan.End()

	var (
		approvalID     string
		approvalAnswer ports.ApprovalAnswerKind
	)

	switch decision.Outcome {
	case ports.PolicyOutcomeAllow:
		// Allowed immediately; proceed to mandatory pre-dispatch audit record.

	case ports.PolicyOutcomeDeny:
		reason := firstNonEmpty(strings.TrimSpace(decision.Reason), "action denied by policy")
		if status, code, msg, err := r.recordAuditAndEmit(ctx, run, AuditEntry{
			AccountID:      accountID,
			BotID:          run.BotID,
			ConversationID: run.ConversationID,
			RunID:          run.ID,
			Origin:         origin,
			CallID:         call.ID,
			ToolName:       call.Name,
			Kind:           effKind,
			Decision:       decision,
			Outcome:        "denied",
			At:             r.clock.Now().UTC(),
		}); err != nil {
			return status, code, msg, err
		}

		if status, code, msg, err := r.appendEventOrFail(ctx, run, gen.ToolFinishedEvent{
			CallID:   call.ID,
			Tool:     call.Name,
			Kind:     string(effKind),
			Summary:  fmt.Sprintf("Denied %s", call.Name),
			Decision: string(ports.PolicyOutcomeDeny),
			Outcome:  "denied",
			Error:    scrub(reason),
		}); err != nil {
			return status, code, msg, err
		}

		r.instruments.ToolCalls.Add(ctx, 1,
			attribute.String("tool_class", string(toolClass)),
			attribute.String("outcome", "denied"),
		)
		if _, err := tc.AppendToolResult(ctx, Denied(call, reason), false, ""); err != nil {
			return StatusFailed, "context_error", err.Error(), fmt.Errorf("loop: append denied tool result: %w", err)
		}
		return "", "", "", nil

	case ports.PolicyOutcomeAsk:
		if r.approvals == nil {
			return StatusFailed, "approvals_unconfigured", "approval handler is not configured", fmt.Errorf("%w: approvals handler is required for policy ask", ports.ErrInvalidInput)
		}

		approvalID = deriveApprovalID(run.ID, step+1, callIdx+1, call.ID)
		summary := fmt.Sprintf("Approve %s (%s)", call.Name, effKind)
		if status, code, msg, err := r.appendEventOrFail(ctx, run, gen.ApprovalRequestedEvent{
			ID:         approvalID,
			Kind:       string(effKind),
			Summary:    summary,
			ToolCallID: call.ID,
		}); err != nil {
			return status, code, msg, err
		}

		answer, awaitErr := r.approvals.Await(ctx, ports.ApprovalRequest{
			ID:             approvalID,
			AccountID:      accountID,
			BotID:          run.BotID,
			ConversationID: run.ConversationID,
			RunID:          run.ID,
			Call:           call,
			Decision:       decision,
			Summary:        summary,
		})
		if awaitErr != nil {
			if ctx.Err() != nil {
				return StatusCancelled, "cancelled", "run cancelled while waiting for approval", fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err())
			}
			return StatusFailed, "approval_error", awaitErr.Error(), fmt.Errorf("loop: approvals.Await for %q: %w", call.Name, awaitErr)
		}

		approved := answer.Allowed && (answer.Kind == "" || answer.Kind.Allowed())
		approvalAnswer = answer.Kind
		if approvalAnswer == "" {
			if approved {
				approvalAnswer = ports.ApprovalAllowOnce
			} else {
				approvalAnswer = ports.ApprovalDeny
			}
		}

		answeredAt := answer.AnsweredAt
		if answeredAt.IsZero() {
			answeredAt = r.clock.Now().UTC()
		}
		if status, code, msg, err := r.appendEventOrFail(ctx, run, gen.ApprovalAnsweredEvent{
			ID:         approvalID,
			Kind:       string(effKind),
			Summary:    summary,
			Answer:     string(approvalAnswer),
			AnsweredBy: answer.AnsweredBy,
			Note:       scrub(answer.Note),
			AnsweredAt: answeredAt.UTC().Format(time.RFC3339Nano),
		}); err != nil {
			return status, code, msg, err
		}

		if !approved {
			reason := "the user said no"
			if note := strings.TrimSpace(answer.Note); note != "" {
				reason = fmt.Sprintf("the user said no (%s)", note)
			}
			if status, code, msg, err := r.recordAuditAndEmit(ctx, run, AuditEntry{
				AccountID:      accountID,
				BotID:          run.BotID,
				ConversationID: run.ConversationID,
				RunID:          run.ID,
				Origin:         origin,
				CallID:         call.ID,
				ToolName:       call.Name,
				Kind:           effKind,
				Decision:       decision,
				ApprovalID:     approvalID,
				ApprovalAnswer: approvalAnswer,
				Outcome:        "approval_denied",
				At:             r.clock.Now().UTC(),
			}); err != nil {
				return status, code, msg, err
			}

			if status, code, msg, err := r.appendEventOrFail(ctx, run, gen.ToolFinishedEvent{
				CallID:   call.ID,
				Tool:     call.Name,
				Kind:     string(effKind),
				Summary:  fmt.Sprintf("Approval denied for %s", call.Name),
				Decision: string(ports.PolicyOutcomeDeny),
				Outcome:  "denied",
				Error:    scrub(reason),
			}); err != nil {
				return status, code, msg, err
			}

			r.instruments.ToolCalls.Add(ctx, 1,
				attribute.String("tool_class", string(toolClass)),
				attribute.String("outcome", "denied"),
			)
			if _, err := tc.AppendToolResult(ctx, Denied(call, reason), false, ""); err != nil {
				return StatusFailed, "context_error", err.Error(), fmt.Errorf("loop: append approval-denied tool result: %w", err)
			}
			return "", "", "", nil
		}

	default:
		// Fail closed on any unexpected policy outcome.
		return StatusFailed, "policy_error", fmt.Sprintf("unexpected policy outcome %q", decision.Outcome), fmt.Errorf("loop: unexpected policy outcome %q for %q", decision.Outcome, call.Name)
	}

	// DOMAIN-FLOWS.md F2: Audit row MUST be written before dispatch; if audit fails,
	// the call MUST NOT be dispatched.
	if status, code, msg, err := r.recordAuditAndEmit(ctx, run, AuditEntry{
		AccountID:      accountID,
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
		Origin:         origin,
		CallID:         call.ID,
		ToolName:       call.Name,
		Kind:           effKind,
		Decision:       decision,
		ApprovalID:     approvalID,
		ApprovalAnswer: approvalAnswer,
		Outcome:        "allowed",
		At:             r.clock.Now().UTC(),
	}); err != nil {
		return status, code, msg, err
	}

	if status, code, msg, err := r.appendEventOrFail(ctx, run, gen.ToolStartedEvent{
		CallID:   call.ID,
		Tool:     call.Name,
		Kind:     string(effKind),
		Summary:  fmt.Sprintf("Running %s", call.Name),
		Decision: string(ports.PolicyOutcomeAllow),
		RuleID:   decision.RuleID,
	}); err != nil {
		return status, code, msg, err
	}

	toolCtx, toolSpan := r.tracer.Start(ctx, "run.tool_dispatch",
		trace.WithAttributes(
			attribute.String("tool_class", string(toolClass)),
			attribute.String("kind", string(effKind)),
		),
	)
	toolStart := r.clock.Now().UTC()
	res, dispatchErr := r.tools.Dispatch(toolCtx, ToolContext{
		AccountID:      accountID,
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
		Origin:         origin,
		Call:           call,
		Decision:       decision,
		PolicyApproved: true,
		Mode:           mode,
		Tainted:        tc.Tainted(),
	})
	durMs := r.clock.Now().UTC().Sub(toolStart).Milliseconds()
	if durMs < 0 {
		durMs = 0
	}

	toolOutcome := "ok"
	errText := ""
	if dispatchErr != nil || res.IsError {
		toolOutcome = "error"
		if dispatchErr != nil {
			errText = scrub(dispatchErr.Error())
		} else {
			errText = "tool returned error"
		}
		toolSpan.SetStatus(codes.Error, toolOutcome)
	} else {
		toolSpan.SetStatus(codes.Ok, "ok")
	}
	toolSpan.SetAttributes(attribute.String("outcome", toolOutcome))
	toolSpan.End()

	r.instruments.ToolCalls.Add(ctx, 1,
		attribute.String("tool_class", string(toolClass)),
		attribute.String("outcome", toolOutcome),
	)
	toolDurationOutcome := toolOutcome
	if errors.Is(dispatchErr, context.DeadlineExceeded) {
		toolDurationOutcome = "timeout"
	}
	r.instruments.ToolDuration.Record(ctx, float64(durMs),
		attribute.String("tool_kind", normalizeToolKind(string(toolClass))),
		attribute.String("outcome", toolDurationOutcome),
	)
	toolStageOutcome := "ok"
	if toolOutcome != "ok" {
		toolStageOutcome = "failed"
	}
	r.instruments.PipelineStageDuration.Record(ctx, float64(durMs),
		attribute.String("stage", "tool_dispatch"),
		attribute.String("outcome", toolStageOutcome),
	)

	if ctx.Err() != nil {
		emitCtx, emitCancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), defaultEventEmitTimeout)
		_, _ = r.events.Append(emitCtx, eventlog.AppendRequest{
			BotID:          run.BotID,
			ConversationID: run.ConversationID,
			RunID:          run.ID,
			Fence:          run.Fence,
			At:             r.clock.Now().UTC(),
			Event: gen.ToolFinishedEvent{
				CallID:     call.ID,
				Tool:       call.Name,
				Kind:       string(effKind),
				Summary:    fmt.Sprintf("Cancelled %s", call.Name),
				Decision:   string(ports.PolicyOutcomeAllow),
				Outcome:    "error",
				DurationMs: &durMs,
				Error:      "cancelled",
			},
		})
		emitCancel()
		return StatusCancelled, "cancelled", "run cancelled during tool execution", fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err())
	}

	offloadedPath, appendErr := tc.AppendToolResult(ctx, ports.ToolOutput{
		ToolCallID: call.ID,
		ToolName:   call.Name,
		Content:    res.Content,
		IsError:    res.IsError || dispatchErr != nil,
	}, res.Untrusted, res.Source)
	if appendErr != nil {
		return StatusFailed, "context_error", appendErr.Error(), fmt.Errorf("loop: append tool result for %q: %w", call.Name, appendErr)
	}

	if status, code, msg, err := r.appendEventOrFail(ctx, run, gen.ToolFinishedEvent{
		CallID:     call.ID,
		Tool:       call.Name,
		Kind:       string(effKind),
		Summary:    scrub(firstNonEmpty(res.Summary, fmt.Sprintf("Finished %s", call.Name))),
		Decision:   string(ports.PolicyOutcomeAllow),
		Outcome:    toolOutcome,
		DurationMs: &durMs,
		Error:      errText,
		ResultRef:  firstNonEmpty(res.ResultRef, offloadedPath),
	}); err != nil {
		return status, code, msg, err
	}

	return "", "", "", nil
}

func (r *Runner) recordAuditAndEmit(ctx context.Context, run *Run, entry AuditEntry) (RunStatus, string, string, error) {
	if r.audit == nil {
		return StatusFailed, "audit_failed", "audit recorder is not configured", fmt.Errorf("%w: audit recorder is required", ErrAuditFailed)
	}
	auditID, err := r.audit.Record(ctx, entry)
	if err != nil {
		if ctx.Err() != nil {
			return StatusCancelled, "cancelled", "run cancelled while recording audit", fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err())
		}
		return StatusFailed, "audit_failed", err.Error(), fmt.Errorf("%w: %w", ErrAuditFailed, err)
	}
	if auditID == "" {
		auditID = fmt.Sprintf("aud_%s_%s", run.ID, entry.CallID)
	}
	return r.appendEventOrFail(ctx, run, gen.AuditAppendedEvent{
		ID:      auditID,
		Action:  entry.ToolName,
		Outcome: entry.Outcome,
		Kind:    string(entry.Kind),
		RuleID:  entry.Decision.RuleID,
		Target:  entry.CallID,
	})
}

func (r *Runner) appendEventOrFail(ctx context.Context, run *Run, ev gen.HugoEvent) (RunStatus, string, string, error) {
	if _, err := r.events.Append(ctx, eventlog.AppendRequest{
		BotID:          run.BotID,
		ConversationID: run.ConversationID,
		RunID:          run.ID,
		Fence:          run.Fence,
		At:             r.clock.Now().UTC(),
		Event:          ev,
	}); err != nil {
		if errors.Is(err, eventlog.ErrStaleFence) {
			return StatusInterrupted, "stale_fence", "stale fence on event append", fmt.Errorf("loop: stale fence: %w", err)
		}
		if ctx.Err() != nil {
			return StatusCancelled, "cancelled", "run cancelled during event append", fmt.Errorf("%w: %w", ErrRunCancelled, ctx.Err())
		}
		return StatusFailed, "eventlog_error", err.Error(), fmt.Errorf("loop: append %s: %w", ev.Type(), err)
	}
	return "", "", "", nil
}

func classifyToolCall(call ports.ToolCall, reg RegisteredTool, exists bool) ports.ActionKind {
	if exists {
		return reg.ClassifyKind(call)
	}
	return kinds.Classify(kinds.FromToolCall(call, nil), nil)
}

func resolveAccountID(ctx context.Context, explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok && ctxAcct != trimmed {
			return "", fmt.Errorf("%w: run account %q does not match context account", ports.ErrInvalidInput, trimmed)
		}
		return trimmed, nil
	}
	return ports.RequireAccount(ctx)
}

func normalizeOrigin(origin string) string {
	switch strings.ToLower(strings.TrimSpace(origin)) {
	case "user", "person":
		return "user"
	case "routine":
		return "routine"
	case "webhook":
		return "webhook"
	case "bot":
		return "bot"
	case "api":
		return "api"
	default:
		return "user"
	}
}

func normalizePolicyMode(mode ports.PolicyMode) ports.PolicyMode {
	switch mode {
	case ports.PolicyModeAsk, ports.PolicyModeAuto, ports.PolicyModeFull:
		return mode
	default:
		return ports.PolicyModeAsk
	}
}

func mergeToolSpecs(regSpecs, extra []ports.ToolSpec) []ports.ToolSpec {
	if len(extra) == 0 {
		return regSpecs
	}
	seen := make(map[string]struct{}, len(regSpecs)+len(extra))
	out := make([]ports.ToolSpec, 0, len(regSpecs)+len(extra))
	for _, sp := range regSpecs {
		seen[sp.Name] = struct{}{}
		out = append(out, sp)
	}
	for _, sp := range extra {
		if _, dup := seen[sp.Name]; dup {
			continue
		}
		seen[sp.Name] = struct{}{}
		out = append(out, sp)
	}
	return out
}

func mapMessageBlocks(blocks []ports.ContentBlock, scrub func(string) string) []gen.EventMessageBlock {
	if len(blocks) == 0 {
		return nil
	}
	out := make([]gen.EventMessageBlock, 0, len(blocks))
	for _, b := range blocks {
		switch b.Kind {
		case ports.BlockKindText:
			out = append(out, gen.EventMessageBlock{
				Kind: "text",
				Text: scrub(b.Text),
			})
		case ports.BlockKindThinking:
			out = append(out, gen.EventMessageBlock{
				Kind: "thinking",
				Text: scrub(b.Text),
			})
		case ports.BlockKindToolCall:
			if b.ToolCall != nil {
				out = append(out, gen.EventMessageBlock{
					Kind: "tool_call",
					Ref:  b.ToolCall.ID,
				})
			}
		case ports.BlockKindImage:
			if b.URL != "" {
				out = append(out, gen.EventMessageBlock{
					Kind: "image",
					Ref:  b.URL,
				})
			}
		}
	}
	return out
}

func addUsage(dst *ports.TokenUsage, add ports.TokenUsage) {
	dst.InputTokens += add.InputTokens
	dst.OutputTokens += add.OutputTokens
	dst.CacheReadTokens += add.CacheReadTokens
	dst.CacheWriteTokens += add.CacheWriteTokens
	if add.TotalTokens > 0 {
		dst.TotalTokens += add.TotalTokens
	} else {
		dst.TotalTokens += add.InputTokens + add.OutputTokens
	}
}

func toEventRunUsage(u ports.TokenUsage, model string) gen.EventRunUsage {
	ev := gen.EventRunUsage{
		InputTokens:  int64(u.InputTokens),
		OutputTokens: int64(u.OutputTokens),
		Model:        model,
	}
	if u.CacheReadTokens > 0 {
		v := int64(u.CacheReadTokens)
		ev.CacheReadTokens = &v
	}
	if u.CacheWriteTokens > 0 {
		v := int64(u.CacheWriteTokens)
		ev.CacheWriteTokens = &v
	}
	return ev
}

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
	if len(pairs) == 0 {
		return func(s string) string { return s }
	}
	// Replace longest secret values first to prevent partial prefix matches.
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

func clampInt32(v int) int32 {
	if v < 0 {
		return 0
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v)
}

func normalizeRuntimeTarget(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "cloud", "hugod", "companion":
		return strings.ToLower(strings.TrimSpace(raw))
	default:
		return "hugod"
	}
}

func normalizeTriggerKind(origin string) string {
	switch strings.ToLower(strings.TrimSpace(origin)) {
	case "routine", "scheduled", "cron", "timer":
		return "scheduled"
	case "webhook", "event", "mcp_event":
		return "webhook"
	case "transfer", "handoff", "delegated":
		return "transfer"
	default:
		return "interactive"
	}
}

func normalizeRunOutcome(status RunStatus) string {
	switch status {
	case StatusDone:
		return "done"
	case StatusCancelled:
		return "cancelled"
	case StatusInterrupted:
		return "interrupted"
	default:
		return "failed"
	}
}

func normalizeToolKind(toolClass string) string {
	switch strings.ToLower(strings.TrimSpace(toolClass)) {
	case "mcp":
		return "mcp"
	case "plugin":
		return "plugin"
	case "skill":
		return "skill"
	case "browser", "computer", "computer_use", "desktop":
		return "computer_use"
	default:
		return "builtin"
	}
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now().UTC() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
