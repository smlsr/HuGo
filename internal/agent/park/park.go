package park

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math"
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
	"github.com/hugo-ai/hugo/internal/agent/prompts/interpolate"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ErrorCodePinnedModelUnavailable is the canonical run.failed error_code when a parked run's
	// pinned engine, model, credentials, or auth type is missing or changed upon resume.
	ErrorCodePinnedModelUnavailable = "pinned_model_unavailable"

	// defaultEventEmitTimeout bounds detached writes of terminal events and checkpoint state
	// when the run's own context has already been cancelled.
	defaultEventEmitTimeout = 5 * time.Second

	// deltaChannelBuffer sizes the per-turn delta channel between Driver.Stream and eventlog.
	deltaChannelBuffer = 64
)

var (
	// ErrPinnedModelUnavailable is returned when a parked run cannot resume because its
	// pinned engine, model, or auth type is no longer available. Runs never fall back silently.
	ErrPinnedModelUnavailable = errors.New("park: pinned_model_unavailable")
	// ErrAlreadyResumed is returned when attempting to resume or cancel a checkpoint that has
	// already been claimed or completed with a different idempotency key.
	ErrAlreadyResumed = fmt.Errorf("%w: checkpoint already resumed", ports.ErrConflict)
	// ErrWaitUser is wrapped by WaitUserError when a tool parks the run in waiting_user.
	ErrWaitUser = errors.New("park: waiting for user input")
	// ErrInvalidCheckpoint is returned when a checkpoint fails validation.
	ErrInvalidCheckpoint = fmt.Errorf("%w: invalid checkpoint", ports.ErrInvalidInput)
)

// WaitUserRequest describes a question, secret entry, or sign-in prompt that parks a run
// in loop.StatusWaitingUser until a person responds.
type WaitUserRequest struct {
	WaitID     string
	Kind       string // WaitKindAskUser, WaitKindSecret, WaitKindSignIn
	Prompt     string
	Choices    []string
	Summary    string
	Site       string
	ComputerID string
	ExpiresAt  string
	Metadata   map[string]string
	// SkipEvent disables automatic emission of question.asked / signin.requested when the
	// tool handler has already appended the domain event itself.
	SkipEvent bool
}

// WaitUserError may be returned by a loop.ToolHandler (such as ask_user, request_secret,
// or request_sign_in) to cleanly park the run in waiting_user with a durable checkpoint.
type WaitUserError struct {
	Request WaitUserRequest
}

// NewWaitUserError wraps req as a WaitUserError recognized by Manager.
func NewWaitUserError(req WaitUserRequest) *WaitUserError {
	cp := req
	if req.Choices != nil {
		cp.Choices = slices.Clone(req.Choices)
	}
	if req.Metadata != nil {
		cp.Metadata = maps.Clone(req.Metadata)
	}
	return &WaitUserError{Request: cp}
}

func (e *WaitUserError) Error() string {
	if e == nil {
		return ErrWaitUser.Error()
	}
	if e.Request.WaitID != "" {
		return fmt.Sprintf("%s (%s)", ErrWaitUser.Error(), e.Request.WaitID)
	}
	return ErrWaitUser.Error()
}

func (e *WaitUserError) Unwrap() error { return ErrWaitUser }

// AsWaitUser extracts a *WaitUserError from err if present.
func AsWaitUser(err error) (*WaitUserError, bool) {
	var wu *WaitUserError
	if errors.As(err, &wu) && wu != nil {
		return wu, true
	}
	return nil, false
}

// UserAnswer carries a human response to a waiting_user checkpoint (ask_user, request_secret,
// or request_sign_in). Secret values are NEVER placed here; request_secret supplies only SecretRefName.
type UserAnswer struct {
	AnswerID      string            `json:"answer_id,omitempty"`
	Text          string            `json:"text,omitempty"`
	Selected      string            `json:"selected,omitempty"`
	SecretRefName string            `json:"secret_ref_name,omitempty"`
	AnsweredBy    string            `json:"answered_by,omitempty"`
	Cancelled     bool              `json:"cancelled,omitempty"`
	AnsweredAt    time.Time         `json:"answered_at,omitempty"`
	Untrusted     bool              `json:"untrusted,omitempty"`
	Source        string            `json:"source,omitempty"`
	ToolOutput    *ports.ToolOutput `json:"tool_output,omitempty"`
}

// Result summarizes the outcome of Manager.Execute, Manager.Resume, or Manager.Cancel.
type Result struct {
	RunID        string           `json:"run_id"`
	Status       loop.RunStatus   `json:"status"`
	WaitID       string           `json:"wait_id,omitempty"`
	WaitKind     string           `json:"wait_kind,omitempty"`
	Steps        int              `json:"steps"`
	Usage        ports.TokenUsage `json:"usage"`
	FinalMessage *ports.Message   `json:"final_message,omitempty"`
	ErrorCode    string           `json:"error_code,omitempty"`
	Duration     time.Duration    `json:"duration"`
	Checkpoint   *Checkpoint      `json:"checkpoint,omitempty"`
}

// ResumeRequest supplies the human answer and runtime-only dependencies needed to resume
// a parked checkpoint. It intentionally omits bot model/instruction settings so resuming
// always uses the checkpoint's pinned ModelRefs, AuthType, PolicyMode, and Context.
type ResumeRequest struct {
	RunID          string
	WaitID         string
	AccountID      string
	IdempotencyKey string
	Approval       *ports.ApprovalAnswer
	User           *UserAnswer
	// Secrets carries runtime-only secret values for redaction; never persisted in SQLite.
	Secrets   []contextasm.NamedSecret
	Workspace contextasm.WorkspaceWriter
	Compact   contextasm.CompactConfig
}

// AuthTypeResolver returns the non-secret auth type string (for example "api", "hugo",
// "compat", "subscription") for a resolved model ref and driver.
type AuthTypeResolver func(ctx context.Context, ref registry.ModelRef, drv ports.Driver) (string, error)

// RunStatusUpdater optionally mirrors run lifecycle state changes into the bot's runs table.
type RunStatusUpdater interface {
	UpdateRunStatus(ctx context.Context, runID string, status loop.RunStatus, usage ports.TokenUsage, endedAt *time.Time) error
}

// ManagerConfig wires dependencies for a park-aware run Manager.
type ManagerConfig struct {
	Store            Store
	Events           loop.EventSink
	Tools            *loop.ToolRegistry
	Policy           ports.Policy
	Audit            loop.AuditRecorder
	Registry         *registry.Registry
	DriverResolver   loop.DriverResolver
	AuthTypeResolver AuthTypeResolver
	StatusUpdater    RunStatusUpdater
	MaxSteps         int
	Clock            ports.Clock
	Telemetry        *telemetry.Providers
}

// Manager executes runs with durable parking on waiting_approval and waiting_user
// and resumes parked runs across daemon restarts using strictly pinned models and auth types.
type Manager struct {
	store         Store
	events        loop.EventSink
	tools         *loop.ToolRegistry
	policy        ports.Policy
	audit         loop.AuditRecorder
	registry      *registry.Registry
	resolveFn     loop.DriverResolver
	authTypeFn    AuthTypeResolver
	statusUpdater RunStatusUpdater
	maxSteps      int
	clock         ports.Clock
	instruments   *telemetry.Instruments
	tracer        trace.Tracer
	logger        *slog.Logger
}

// NewManager constructs a park-aware Manager from cfg.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: checkpoint store is required", ports.ErrInvalidInput)
	}
	if cfg.Events == nil {
		return nil, fmt.Errorf("%w: event sink is required", ports.ErrInvalidInput)
	}
	if cfg.Registry == nil && cfg.DriverResolver == nil {
		return nil, fmt.Errorf("%w: engine registry or driver resolver is required", ports.ErrInvalidInput)
	}

	tools := cfg.Tools
	if tools == nil {
		tools = loop.NewToolRegistry()
	}
	maxSteps := cfg.MaxSteps
	if maxSteps <= 0 {
		maxSteps = loop.DefaultMaxSteps
	}
	clk := cfg.Clock
	if clk == nil {
		clk = realClock{}
	}
	resolveFn := cfg.DriverResolver
	if resolveFn == nil {
		resolveFn = cfg.Registry.DriverForRole
	}
	authTypeFn := cfg.AuthTypeResolver
	if authTypeFn == nil {
		authTypeFn = defaultAuthTypeResolver
	}

	var (
		inst   *telemetry.Instruments
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		inst = cfg.Telemetry.Instruments
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.agent.park")
		}
		logger = cfg.Telemetry.Logger
	}
	if inst == nil {
		var err error
		inst, err = telemetry.NewInstruments(noop.NewMeterProvider().Meter("hugo.agent.park"))
		if err != nil {
			return nil, fmt.Errorf("park: init noop instruments: %w", err)
		}
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.agent.park")
	}
	if logger == nil {
		logger = telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}

	return &Manager{
		store:         cfg.Store,
		events:        cfg.Events,
		tools:         tools,
		policy:        cfg.Policy,
		audit:         cfg.Audit,
		registry:      cfg.Registry,
		resolveFn:     resolveFn,
		authTypeFn:    authTypeFn,
		statusUpdater: cfg.StatusUpdater,
		maxSteps:      maxSteps,
		clock:         clk,
		instruments:   inst,
		tracer:        tracer,
		logger:        logger,
	}, nil
}

// Park explicitly persists a validated Checkpoint in the Manager's Store.
func (m *Manager) Park(ctx context.Context, cp Checkpoint) error {
	acct, err := resolveAccountID(ctx, cp.AccountID)
	if err != nil {
		return err
	}
	cp.AccountID = acct
	if err := m.store.Save(ctx, cp); err != nil {
		return err
	}
	m.logger.InfoContext(ctx, "run.run_park",
		slog.String("account_id", acct),
		slog.String("bot_id", cp.BotID),
		slog.String("run_id", cp.RunID),
		slog.String("status", string(cp.Status)),
		slog.String("wait_kind", cp.WaitKind),
		slog.String("outcome", "parked"),
	)
	return nil
}

// Get loads a persisted checkpoint by runID for the caller's tenant account.
func (m *Manager) Get(ctx context.Context, runID string) (Checkpoint, error) {
	return m.store.Get(ctx, runID)
}

// GetByWaitID loads a persisted checkpoint by its pending approval/question waitID.
func (m *Manager) GetByWaitID(ctx context.Context, waitID string) (Checkpoint, error) {
	return m.store.GetByWaitID(ctx, waitID)
}

// ListParked lists all currently parked checkpoints for the caller's tenant account.
func (m *Manager) ListParked(ctx context.Context, filter ListFilter) ([]Checkpoint, error) {
	return m.store.ListParked(ctx, filter)
}

// Execute starts a new run, parking durably into Store whenever a tool call requires
// human approval (waiting_approval) or user input (waiting_user).
func (m *Manager) Execute(ctx context.Context, run *loop.Run) (*Result, error) {
	if run == nil {
		return nil, fmt.Errorf("%w: run is required", loop.ErrInvalidRun)
	}
	runID := strings.TrimSpace(run.ID)
	botID := strings.TrimSpace(run.BotID)
	convID := strings.TrimSpace(run.ConversationID)
	if runID == "" || botID == "" || convID == "" {
		return nil, fmt.Errorf("%w: run.ID, run.BotID, and run.ConversationID are required", loop.ErrInvalidRun)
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
		maxSteps = m.maxSteps
	}

	startedAt := m.clock.Now().UTC()
	ctx, rootSpan := m.tracer.Start(ctx, "run.execute",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("bot_id", botID),
			attribute.String("run_id", runID),
			attribute.String("origin", origin),
		),
	)
	defer rootSpan.End()

	scrub := newSecretScrubber(run.Secrets)
	state := &execState{
		runID:        runID,
		accountID:    accountID,
		botID:        botID,
		convID:       convID,
		parentRunID:  run.ParentRunID,
		origin:       origin,
		policyMode:   mode,
		fence:        cloneInt64Ptr(run.Fence),
		pinnedModels: cloneModelRoles(run.Models),
		modelName:    run.Models.Main.Model,
		maxSteps:     maxSteps,
		startedAt:    startedAt,
		scrub:        scrub,
	}

	if err := ctx.Err(); err != nil {
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled before start", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, err))
	}

	pinned, pinErr := m.pinDriversAtStart(ctx, run.Models)
	if pinErr != nil {
		if ctx.Err() != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during engine resolution", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
		}
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "engine_unavailable", "engine_unavailable", pinErr.Error(), nil, fmt.Errorf("park: resolve main driver: %w", pinErr))
	}
	state.authType = pinned.authType
	state.roleAuthTypes = pinned.roleAuthTypes
	if pinned.mainRole.Ref.Model != "" {
		state.modelName = pinned.mainRole.Ref.Model
		state.pinnedModels.Main = pinned.mainRole.Ref
	}

	compactCfg := run.Compact
	if compactCfg.Workspace == nil && run.Workspace != nil {
		compactCfg.Workspace = run.Workspace
	}
	if compactCfg.UpkeepDriver == nil && pinned.upkeep != nil {
		compactCfg.UpkeepDriver = pinned.upkeep
		if compactCfg.UpkeepModel == "" {
			compactCfg.UpkeepModel = pinned.upkeepModel
		}
	}
	if compactCfg.ContextWindow <= 0 && pinned.contextWindow > 0 {
		compactCfg.ContextWindow = pinned.contextWindow
	}

	var runIdentity *interpolate.Identity
	if run.Identity != nil {
		idCopy := *run.Identity
		if idCopy.Model == "" && state.modelName != "" {
			idCopy.Model = state.modelName
		}
		if idCopy.RoutingMode == "" {
			idCopy.RoutingMode = interpolate.RoutingModeFromSelection("", "", pinned.mainRole.Ref.Effort, idCopy.Model)
		}
		if idCopy.AccountID == "" {
			idCopy.AccountID = accountID
		}
		if idCopy.BotID == "" {
			idCopy.BotID = botID
		}
		runIdentity = &idCopy
	}

	tc, err := contextasm.Assemble(ctx, contextasm.Input{
		AccountID:        accountID,
		BotID:            botID,
		ConversationID:   convID,
		RunID:            runID,
		Origin:           origin,
		Model:            state.modelName,
		Effort:           pinned.mainRole.Ref.Effort,
		Soul:             run.Soul,
		Identity:         runIdentity,
		MemoryOn:         run.MemoryOn,
		Memory:           run.Memory,
		SharedMemory:     run.SharedMemory,
		MemoryLimitBytes: run.MemoryLimitBytes,
		GuestTurn:        run.GuestTurn,
		Skills:           run.Skills,
		Channel:          run.Channel,
		History:          run.History,
		Tools:            mergeToolSpecs(m.tools.Specs(), run.ExtraTools),
		RecentToolNames:  run.RecentToolNames,
		Secrets:          run.Secrets,
		Metadata:         run.Metadata,
		Compact:          compactCfg,
		Logger:           m.logger,
	})
	if err != nil {
		if ctx.Err() != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during context assembly", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
		}
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_assembly_failed", "context_assembly_failed", err.Error(), nil, fmt.Errorf("park: assemble context: %w", err))
	}

	m.notifyStatus(ctx, runID, loop.StatusRunning, state.usage, nil)

	if _, err := m.events.Append(ctx, eventlog.AppendRequest{
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
		Fence:          state.fence,
		At:             startedAt,
		Event: gen.RunStartedEvent{
			RunID:       runID,
			Status:      string(loop.StatusRunning),
			Model:       state.modelName,
			Origin:      origin,
			ParentRunID: run.ParentRunID,
			StartedAt:   startedAt.Format(time.RFC3339Nano),
		},
	}); err != nil {
		if errors.Is(err, eventlog.ErrStaleFence) {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusInterrupted, "stale_fence", "interrupted", "stale fence on run.started", nil, fmt.Errorf("park: stale fence: %w", err))
		}
		if ctx.Err() != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during run.started", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
		}
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "eventlog_error", "eventlog_error", err.Error(), nil, fmt.Errorf("park: append run.started: %w", err))
	}

	return m.runSteps(ctx, rootSpan, state, pinned.main, tc, 0)
}

// Resume wakes a parked checkpoint using the human answer in req, strictly verifying the
// checkpoint's pinned ModelRefs and AuthType before dispatching any tool or calling any engine.
// If the pinned engine, model, or auth type is unavailable, Resume fails cleanly with
// ErrPinnedModelUnavailable (error_code = "pinned_model_unavailable") without falling back.
func (m *Manager) Resume(ctx context.Context, req ResumeRequest) (*Result, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, err)
	}
	accountID, err := resolveAccountID(ctx, req.AccountID)
	if err != nil {
		return nil, err
	}
	ctx = ports.WithAccount(ctx, accountID)

	trimmedRun := strings.TrimSpace(req.RunID)
	trimmedWait := strings.TrimSpace(req.WaitID)
	if trimmedRun == "" && trimmedWait == "" {
		return nil, fmt.Errorf("%w: run_id or wait_id is required", ports.ErrInvalidInput)
	}

	// Pre-validate answer presence against the parked checkpoint BEFORE claiming so
	// malformed requests never consume a parked checkpoint.
	if preview, err := m.lookupForValidation(ctx, trimmedRun, trimmedWait); err == nil && preview.State == StateParked {
		if valErr := validateResumeAnswer(preview, req); valErr != nil {
			return nil, valErr
		}
	}

	cp, cached, err := m.store.ClaimForResume(ctx, trimmedRun, trimmedWait, req.IdempotencyKey)
	if err != nil {
		return nil, err
	}
	if cached != nil {
		return cached, errorForCachedResult(cached)
	}
	if valErr := validateResumeAnswer(cp, req); valErr != nil {
		// Re-park cleanly if state raced between preview and claim.
		_ = m.store.Save(ports.WithAccount(context.WithoutCancel(ctx), accountID), cp)
		return nil, valErr
	}

	ctx, rootSpan := m.tracer.Start(ctx, "run.resume",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("bot_id", cp.BotID),
			attribute.String("run_id", cp.RunID),
			attribute.String("origin", cp.Origin),
			attribute.String("wait_kind", cp.WaitKind),
		),
	)
	defer rootSpan.End()

	scrub := newSecretScrubber(req.Secrets)
	state := &execState{
		runID:                   cp.RunID,
		accountID:               accountID,
		botID:                   cp.BotID,
		convID:                  cp.ConversationID,
		parentRunID:             cp.ParentRunID,
		origin:                  normalizeOrigin(cp.Origin),
		policyMode:              normalizePolicyMode(cp.PolicyMode),
		fence:                   cloneInt64Ptr(cp.Fence),
		pinnedModels:            cloneModelRoles(cp.PinnedModels),
		authType:                cp.AuthType,
		roleAuthTypes:           maps.Clone(cp.RoleAuthTypes),
		modelName:               firstNonEmpty(cp.PinnedModels.Main.Model, cp.Context.Model),
		stepsExecuted:           cp.StepsExecuted,
		maxSteps:                cp.MaxSteps,
		usage:                   cp.Usage,
		startedAt:               cp.StartedAt,
		resumed:                 true,
		answeredWaitID:          cp.WaitID,
		idempotencyKey:          strings.TrimSpace(req.IdempotencyKey),
		pendingTransferEnvelope: cp.TransferEnvelope,
		scrub:                   scrub,
	}
	if state.maxSteps <= 0 {
		state.maxSteps = m.maxSteps
	}

	// Step 1: Strictly verify pinned ModelRefs and AuthType BEFORE any side effects.
	pinned, pinErr := m.resolvePinnedDriversStrict(ctx, cp)
	if pinErr != nil {
		if ctx.Err() != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled while verifying pinned model", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
		}
		return m.finalizeTerminal(
			ctx,
			rootSpan,
			state,
			loop.StatusFailed,
			ErrorCodePinnedModelUnavailable,
			ErrorCodePinnedModelUnavailable,
			pinErr.Error(),
			nil,
			pinErr,
		)
	}

	compactCfg := req.Compact
	if compactCfg.Workspace == nil && req.Workspace != nil {
		compactCfg.Workspace = req.Workspace
	}
	if compactCfg.UpkeepDriver == nil && pinned.upkeep != nil {
		compactCfg.UpkeepDriver = pinned.upkeep
		if compactCfg.UpkeepModel == "" {
			compactCfg.UpkeepModel = pinned.upkeepModel
		}
	}
	if compactCfg.ContextWindow <= 0 && pinned.contextWindow > 0 {
		compactCfg.ContextWindow = pinned.contextWindow
	}

	tc, err := contextasm.Restore(cp.Context, compactCfg, m.logger, req.Secrets...)
	if err != nil {
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_restore_failed", "context_restore_failed", err.Error(), nil, fmt.Errorf("park: restore context: %w", err))
	}

	m.notifyStatus(ctx, cp.RunID, loop.StatusRunning, state.usage, nil)

	// Step 2: Apply the human answer to the pending call.
	switch cp.Status {
	case loop.StatusWaitingApproval:
		outcome, res, callErr := m.resumeApprovalCall(ctx, rootSpan, state, tc, cp, *req.Approval)
		if outcome == callOutcomeParked || callErr != nil {
			return res, callErr
		}
	case loop.StatusWaitingUser:
		if res, callErr := m.resumeUserCall(ctx, rootSpan, state, tc, cp, *req.User); callErr != nil {
			return res, callErr
		}
	case StatusTransferring:
		// Transferred checkpoint wakes directly without a human answer.
	default:
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "invalid_checkpoint", "invalid_checkpoint", fmt.Sprintf("unsupported checkpoint status %q", cp.Status), nil, fmt.Errorf("%w: status %q", ErrInvalidCheckpoint, cp.Status))
	}

	// Step 3: Complete any remaining tool calls from the assistant step that parked.
	for remIdx, remCall := range cp.RemainingCalls {
		if err := ctx.Err(); err != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled before remaining tool call", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, err))
		}
		remainingAfter := cp.RemainingCalls[remIdx+1:]
		callIdx := cp.PendingCallIndex + 1 + remIdx
		outcome, res, callErr := m.handleToolCall(ctx, rootSpan, state, tc, cp.Step, callIdx, remCall, remainingAfter)
		if outcome == callOutcomeParked || callErr != nil {
			return res, callErr
		}
	}

	// Step 3b: Append any deferred transfer envelope strictly AFTER all tool_result blocks
	// so assistant tool_use -> user tool_result adjacency is never violated.
	if res, envErr := m.appendTransferEnvelope(ctx, rootSpan, state, tc, state.pendingTransferEnvelope); envErr != nil {
		return res, envErr
	}
	state.pendingTransferEnvelope = ""

	if _, compactErr := tc.CompactIfNeeded(ctx); compactErr != nil {
		if ctx.Err() != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during compaction", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
		}
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "compaction_error", "compaction_error", compactErr.Error(), nil, fmt.Errorf("park: compact context: %w", compactErr))
	}

	// Step 4: Continue the run loop from the next step using the pinned main driver.
	return m.runSteps(ctx, rootSpan, state, pinned.main, tc, cp.Step+1)
}

// Cancel cancels a currently parked run, appends run.cancelled to the event log,
// and records terminal run telemetry.
func (m *Manager) Cancel(ctx context.Context, runID, reason string) (*Result, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	cp, err := m.store.Cancel(ctx, runID)
	if err != nil {
		return nil, err
	}

	ctx, rootSpan := m.tracer.Start(ctx, "run.cancel_parked",
		trace.WithAttributes(
			attribute.String("account_id", acct),
			attribute.String("bot_id", cp.BotID),
			attribute.String("run_id", cp.RunID),
			attribute.String("origin", cp.Origin),
		),
	)
	defer rootSpan.End()

	state := &execState{
		runID:         cp.RunID,
		accountID:     acct,
		botID:         cp.BotID,
		convID:        cp.ConversationID,
		origin:        normalizeOrigin(cp.Origin),
		fence:         cloneInt64Ptr(cp.Fence),
		modelName:     cp.PinnedModels.Main.Model,
		stepsExecuted: cp.StepsExecuted,
		usage:         cp.Usage,
		startedAt:     cp.StartedAt,
		scrub:         newSecretScrubber(nil),
	}
	return m.finalizeTerminal(
		ctx,
		rootSpan,
		state,
		loop.StatusCancelled,
		"cancelled",
		"cancelled",
		firstNonEmpty(reason, "cancelled_while_parked"),
		nil,
		nil,
	)
}

type callOutcome int

const (
	callOutcomeContinue callOutcome = iota
	callOutcomeParked
	callOutcomeFailed
)

type execState struct {
	runID                   string
	accountID               string
	botID                   string
	convID                  string
	parentRunID             string
	origin                  string
	policyMode              ports.PolicyMode
	fence                   *int64
	pinnedModels            registry.ModelRoles
	authType                string
	roleAuthTypes           map[registry.RoleName]string
	modelName               string
	stepsExecuted           int
	maxSteps                int
	usage                   ports.TokenUsage
	startedAt               time.Time
	resumed                 bool
	answeredWaitID          string
	idempotencyKey          string
	pendingTransferEnvelope string
	scrub                   func(string) string
}

type resolvedDrivers struct {
	main          ports.Driver
	mainRole      registry.ResolvedRole
	upkeep        ports.Driver
	upkeepModel   string
	contextWindow int
	authType      string
	roleAuthTypes map[registry.RoleName]string
}

func (m *Manager) pinDriversAtStart(ctx context.Context, roles registry.ModelRoles) (resolvedDrivers, error) {
	mainDrv, mainRole, err := m.resolveFn(ctx, roles, registry.RoleMain)
	if err != nil {
		return resolvedDrivers{}, err
	}
	if mainDrv == nil {
		return resolvedDrivers{}, fmt.Errorf("%w: main driver is nil", ErrPinnedModelUnavailable)
	}
	mainAuth, err := m.authTypeFn(ctx, mainRole.Ref, mainDrv)
	if err != nil {
		return resolvedDrivers{}, err
	}

	roleAuths := map[registry.RoleName]string{
		registry.RoleMain: mainAuth,
	}

	var (
		upkeepDrv   ports.Driver
		upkeepModel string
	)
	if roles.Upkeep != nil {
		drv, resolved, uErr := m.resolveFn(ctx, roles, registry.RoleUpkeep)
		if ctx.Err() != nil {
			return resolvedDrivers{}, ctx.Err()
		}
		if uErr == nil && drv != nil {
			upkeepDrv = drv
			upkeepModel = resolved.Ref.Model
			if auth, aErr := m.authTypeFn(ctx, resolved.Ref, drv); aErr == nil && auth != "" {
				roleAuths[registry.RoleUpkeep] = auth
			}
		}
	} else {
		upkeepDrv = mainDrv
		upkeepModel = mainRole.Ref.Model
	}

	if roles.Computer != nil {
		drv, resolved, cErr := m.resolveFn(ctx, roles, registry.RoleComputer)
		if ctx.Err() != nil {
			return resolvedDrivers{}, ctx.Err()
		}
		if cErr == nil && drv != nil {
			if auth, aErr := m.authTypeFn(ctx, resolved.Ref, drv); aErr == nil && auth != "" {
				roleAuths[registry.RoleComputer] = auth
			}
		}
	}
	if roles.Approval != nil {
		drv, resolved, aErr := m.resolveFn(ctx, roles, registry.RoleApproval)
		if ctx.Err() != nil {
			return resolvedDrivers{}, ctx.Err()
		}
		if aErr == nil && drv != nil {
			if auth, authErr := m.authTypeFn(ctx, resolved.Ref, drv); authErr == nil && auth != "" {
				roleAuths[registry.RoleApproval] = auth
			}
		}
	}

	ctxWin := m.lookupContextWindow(ctx, mainRole.Ref)
	return resolvedDrivers{
		main:          mainDrv,
		mainRole:      mainRole,
		upkeep:        upkeepDrv,
		upkeepModel:   upkeepModel,
		contextWindow: ctxWin,
		authType:      mainAuth,
		roleAuthTypes: roleAuths,
	}, nil
}

// resolvePinnedDriversStrict enforces that the checkpoint's pinned ModelRefs and AuthType
// are still present and unchanged. It never falls back to another engine, model, or auth type.
func (m *Manager) resolvePinnedDriversStrict(ctx context.Context, cp Checkpoint) (resolvedDrivers, error) {
	mainRef := cp.PinnedModels.Main
	if strings.TrimSpace(mainRef.Engine) == "" || strings.TrimSpace(mainRef.Model) == "" {
		return resolvedDrivers{}, fmt.Errorf("%w: checkpoint has empty pinned main model ref", ErrPinnedModelUnavailable)
	}

	expectedMainAuth := strings.TrimSpace(cp.AuthType)
	if expectedMainAuth == "" && cp.RoleAuthTypes != nil {
		expectedMainAuth = strings.TrimSpace(cp.RoleAuthTypes[registry.RoleMain])
	}

	mainDrv, mainRole, err := m.resolveRoleExact(ctx, cp.PinnedModels, registry.RoleMain, mainRef, expectedMainAuth)
	if err != nil {
		return resolvedDrivers{}, err
	}

	var (
		upkeepDrv   = mainDrv
		upkeepModel = mainRef.Model
	)
	if cp.PinnedModels.Upkeep != nil {
		drv, resolved, uErr := m.resolveRoleExact(ctx, cp.PinnedModels, registry.RoleUpkeep, *cp.PinnedModels.Upkeep, cp.RoleAuthTypes[registry.RoleUpkeep])
		if uErr != nil {
			return resolvedDrivers{}, uErr
		}
		upkeepDrv = drv
		upkeepModel = resolved.Ref.Model
	}
	if cp.PinnedModels.Computer != nil {
		if _, _, cErr := m.resolveRoleExact(ctx, cp.PinnedModels, registry.RoleComputer, *cp.PinnedModels.Computer, cp.RoleAuthTypes[registry.RoleComputer]); cErr != nil {
			return resolvedDrivers{}, cErr
		}
	}
	if cp.PinnedModels.Approval != nil {
		if _, _, aErr := m.resolveRoleExact(ctx, cp.PinnedModels, registry.RoleApproval, *cp.PinnedModels.Approval, cp.RoleAuthTypes[registry.RoleApproval]); aErr != nil {
			return resolvedDrivers{}, aErr
		}
	}

	return resolvedDrivers{
		main:          mainDrv,
		mainRole:      mainRole,
		upkeep:        upkeepDrv,
		upkeepModel:   upkeepModel,
		contextWindow: m.lookupContextWindow(ctx, mainRef),
		authType:      expectedMainAuth,
		roleAuthTypes: maps.Clone(cp.RoleAuthTypes),
	}, nil
}

func (m *Manager) resolveRoleExact(
	ctx context.Context,
	roles registry.ModelRoles,
	role registry.RoleName,
	wantRef registry.ModelRef,
	wantAuthType string,
) (ports.Driver, registry.ResolvedRole, error) {
	drv, resolved, err := m.resolveFn(ctx, roles, role)
	if err != nil {
		if ctx.Err() != nil {
			return nil, registry.ResolvedRole{}, ctx.Err()
		}
		return nil, registry.ResolvedRole{}, fmt.Errorf("%w: role %q (%s/%s): %v", ErrPinnedModelUnavailable, role, wantRef.Engine, wantRef.Model, err)
	}
	if drv == nil {
		return nil, registry.ResolvedRole{}, fmt.Errorf("%w: role %q (%s/%s) resolved to nil driver", ErrPinnedModelUnavailable, role, wantRef.Engine, wantRef.Model)
	}
	if resolved.Fallback || resolved.Ref.Engine != wantRef.Engine || resolved.Ref.Model != wantRef.Model {
		return nil, registry.ResolvedRole{}, fmt.Errorf(
			"%w: role %q pinned to %s/%s cannot fall back to %s/%s",
			ErrPinnedModelUnavailable, role, wantRef.Engine, wantRef.Model, resolved.Ref.Engine, resolved.Ref.Model,
		)
	}

	actualAuth, authErr := m.authTypeFn(ctx, wantRef, drv)
	if authErr != nil {
		if ctx.Err() != nil {
			return nil, registry.ResolvedRole{}, ctx.Err()
		}
		return nil, registry.ResolvedRole{}, fmt.Errorf("%w: role %q auth check failed: %v", ErrPinnedModelUnavailable, role, authErr)
	}
	if wantAuth := strings.TrimSpace(wantAuthType); wantAuth != "" && actualAuth != wantAuth {
		return nil, registry.ResolvedRole{}, fmt.Errorf(
			"%w: role %q (%s/%s) auth type changed from %q to %q",
			ErrPinnedModelUnavailable, role, wantRef.Engine, wantRef.Model, wantAuth, actualAuth,
		)
	}
	return drv, resolved, nil
}

func (m *Manager) lookupContextWindow(ctx context.Context, ref registry.ModelRef) int {
	if m.registry == nil || ref.Engine == "" || ref.Model == "" {
		return 0
	}
	if _, info, err := m.registry.LookupModel(ctx, ref); err == nil && info.ContextWindow > 0 {
		return info.ContextWindow
	}
	return 0
}

func (m *Manager) runSteps(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	mainDriver ports.Driver,
	tc *contextasm.TurnContext,
	startStep int,
) (*Result, error) {
	for step := startStep; step < state.maxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled before step", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, err))
		}
		state.stepsExecuted = step + 1

		msg, streamErr, forwardErr := m.streamTurn(ctx, state, mainDriver, tc.Request(), step)
		if errors.Is(forwardErr, eventlog.ErrStaleFence) {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusInterrupted, "stale_fence", "interrupted", "stale fence during streaming", nil, fmt.Errorf("park: stale fence: %w", forwardErr))
		}
		if ctx.Err() != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during streaming", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
		}
		if streamErr != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "engine_error", "engine_error", streamErr.Error(), nil, fmt.Errorf("park: step %d stream: %w", step+1, streamErr))
		}
		if forwardErr != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "eventlog_error", "eventlog_error", forwardErr.Error(), nil, fmt.Errorf("park: step %d delta append: %w", step+1, forwardErr))
		}
		if msg == nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "empty_response", "empty_response", "engine returned nil message", nil, fmt.Errorf("park: step %d returned nil message", step+1))
		}

		addUsage(&state.usage, msg.Usage)
		if msg.Model != "" {
			state.modelName = msg.Model
		}

		if err := tc.Append(ctx, *msg); err != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_error", "context_error", err.Error(), nil, fmt.Errorf("park: append assistant message: %w", err))
		}

		msgAt := m.clock.Now().UTC()
		if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.MessageCreatedEvent{
			ID:             fmt.Sprintf("%s-msg-%d", state.runID, step+1),
			Role:           string(ports.RoleAssistant),
			Blocks:         mapMessageBlocks(msg.Blocks, state.scrub),
			ConversationID: state.convID,
			RunID:          state.runID,
			CreatedAt:      msgAt.Format(time.RFC3339Nano),
		}); err != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
		}

		calls := msg.ToolCalls()
		if len(calls) == 0 {
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusDone, "", "done", "", msg, nil)
		}

		for callIdx, call := range calls {
			if err := ctx.Err(); err != nil {
				return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled before tool call", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, err))
			}
			remaining := calls[callIdx+1:]
			outcome, res, callErr := m.handleToolCall(ctx, rootSpan, state, tc, step, callIdx, call, remaining)
			if outcome == callOutcomeParked || callErr != nil {
				return res, callErr
			}
		}

		if _, compactErr := tc.CompactIfNeeded(ctx); compactErr != nil {
			if ctx.Err() != nil {
				return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during compaction", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
			}
			return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "compaction_error", "compaction_error", compactErr.Error(), nil, fmt.Errorf("park: compact context: %w", compactErr))
		}
	}

	return m.finalizeTerminal(
		ctx,
		rootSpan,
		state,
		loop.StatusFailed,
		"step_limit",
		"step_limit",
		fmt.Sprintf("run reached step limit (%d)", state.maxSteps),
		nil,
		fmt.Errorf("%w: exceeded %d steps", loop.ErrStepLimit, state.maxSteps),
	)
}

func (m *Manager) handleToolCall(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	tc *contextasm.TurnContext,
	step int,
	callIdx int,
	call ports.ToolCall,
	remaining []ports.ToolCall,
) (callOutcome, *Result, error) {
	reg, exists := m.tools.Lookup(call.Name)
	toolClass := loop.ToolClassBuiltin
	var annotations *ports.ToolAnnotations
	if exists {
		toolClass = reg.Class
		annotations = reg.Annotations
	}
	actionKind := classifyToolCall(call, reg, exists)

	if m.policy == nil {
		res, err := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "policy_unconfigured", "policy_unconfigured", "policy engine is not configured", nil, fmt.Errorf("%w: policy engine is required", ports.ErrInvalidInput))
		return callOutcomeFailed, res, err
	}

	policyReq := ports.PolicyRequest{
		AccountID:      state.accountID,
		BotID:          state.botID,
		ConversationID: state.convID,
		RunID:          state.runID,
		Origin:         state.origin,
		Mode:           state.policyMode,
		Tainted:        tc.Tainted(),
		Call:           call,
		Kind:           actionKind,
		ReadOnlyHint:   annotations != nil && annotations.ReadOnlyHint,
	}

	policyCtx, policySpan := m.tracer.Start(ctx, "run.policy_decide",
		trace.WithAttributes(
			attribute.Int("step", step+1),
			attribute.String("kind", string(actionKind)),
		),
	)
	decision, policyErr := m.policy.Decide(policyCtx, policyReq)
	if policyErr != nil {
		policySpan.RecordError(policyErr)
		policySpan.SetStatus(codes.Error, "policy_error")
		policySpan.End()
		if ctx.Err() != nil {
			res, err := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during policy decision", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
			return callOutcomeFailed, res, err
		}
		res, err := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "policy_error", "policy_error", policyErr.Error(), nil, fmt.Errorf("park: policy.Decide for %q: %w", call.Name, policyErr))
		return callOutcomeFailed, res, err
	}
	effKind := decision.Kind
	if effKind == "" {
		effKind = actionKind
	}
	decision.Kind = effKind
	policySpan.SetAttributes(
		attribute.String("kind", string(effKind)),
		attribute.String("outcome", string(decision.Outcome)),
	)
	policySpan.SetStatus(codes.Ok, string(decision.Outcome))
	policySpan.End()

	switch decision.Outcome {
	case ports.PolicyOutcomeAllow:
		return m.auditAndDispatchTool(ctx, rootSpan, state, tc, step, callIdx, call, remaining, toolClass, effKind, decision, "", "")

	case ports.PolicyOutcomeDeny:
		reason := firstNonEmpty(strings.TrimSpace(decision.Reason), "action denied by policy")
		if status, code, errMsg, err := m.recordAuditAndEmit(ctx, state, loop.AuditEntry{
			AccountID:      state.accountID,
			BotID:          state.botID,
			ConversationID: state.convID,
			RunID:          state.runID,
			Origin:         state.origin,
			CallID:         call.ID,
			ToolName:       call.Name,
			Kind:           effKind,
			Decision:       decision,
			Outcome:        "denied",
			At:             m.clock.Now().UTC(),
		}); err != nil {
			res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
			return callOutcomeFailed, res, fErr
		}
		if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.ToolFinishedEvent{
			CallID:   call.ID,
			Tool:     call.Name,
			Kind:     string(effKind),
			Summary:  fmt.Sprintf("Denied %s", call.Name),
			Decision: string(ports.PolicyOutcomeDeny),
			Outcome:  "denied",
			Error:    state.scrub(reason),
		}); err != nil {
			res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
			return callOutcomeFailed, res, fErr
		}
		m.instruments.ToolCalls.Add(ctx, 1,
			attribute.String("tool_class", string(toolClass)),
			attribute.String("outcome", "denied"),
		)
		if _, err := tc.AppendToolResult(ctx, loop.Denied(call, reason), false, ""); err != nil {
			res, fErr := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_error", "context_error", err.Error(), nil, fmt.Errorf("park: append denied tool result: %w", err))
			return callOutcomeFailed, res, fErr
		}
		return callOutcomeContinue, nil, nil

	case ports.PolicyOutcomeAsk:
		approvalID := fmt.Sprintf("appr_%s_s%d_c%d", state.runID, step+1, callIdx+1)
		summary := fmt.Sprintf("Approve %s (%s)", call.Name, effKind)
		if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.ApprovalRequestedEvent{
			ID:         approvalID,
			Kind:       string(effKind),
			Summary:    summary,
			ToolCallID: call.ID,
		}); err != nil {
			res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
			return callOutcomeFailed, res, fErr
		}

		decCopy := decision
		res, err := m.persistParkCheckpoint(ctx, rootSpan, state, tc, step, callIdx, loop.StatusWaitingApproval, approvalID, WaitKindApproval, nil, call, &decCopy, summary, remaining)
		if err != nil {
			return callOutcomeFailed, res, err
		}
		return callOutcomeParked, res, nil

	default:
		res, err := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "policy_error", "policy_error", fmt.Sprintf("unexpected policy outcome %q", decision.Outcome), nil, fmt.Errorf("park: unexpected policy outcome %q for %q", decision.Outcome, call.Name))
		return callOutcomeFailed, res, err
	}
}

func (m *Manager) resumeApprovalCall(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	tc *contextasm.TurnContext,
	cp Checkpoint,
	rawAnswer ports.ApprovalAnswer,
) (callOutcome, *Result, error) {
	reg, exists := m.tools.Lookup(cp.PendingCall.Name)
	toolClass := loop.ToolClassBuiltin
	if exists {
		toolClass = reg.Class
	}
	decision := ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk}
	if cp.PendingDecision != nil {
		decision = *cp.PendingDecision
	}
	effKind := decision.Kind
	if effKind == "" {
		effKind = classifyToolCall(cp.PendingCall, reg, exists)
		decision.Kind = effKind
	}

	answer, approved := normalizeApprovalAnswer(cp.WaitID, rawAnswer, m.clock.Now().UTC())
	summary := firstNonEmpty(cp.PendingSummary, fmt.Sprintf("Approve %s (%s)", cp.PendingCall.Name, effKind))

	if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.ApprovalAnsweredEvent{
		ID:         cp.WaitID,
		Kind:       string(effKind),
		Summary:    summary,
		Answer:     string(answer.Kind),
		AnsweredBy: answer.AnsweredBy,
		Note:       state.scrub(answer.Note),
		AnsweredAt: answer.AnsweredAt.UTC().Format(time.RFC3339Nano),
	}); err != nil {
		res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
		return callOutcomeFailed, res, fErr
	}

	if !approved {
		reason := "the user said no"
		if note := strings.TrimSpace(answer.Note); note != "" {
			reason = fmt.Sprintf("the user said no (%s)", note)
		}
		if status, code, errMsg, err := m.recordAuditAndEmit(ctx, state, loop.AuditEntry{
			AccountID:      state.accountID,
			BotID:          state.botID,
			ConversationID: state.convID,
			RunID:          state.runID,
			Origin:         state.origin,
			CallID:         cp.PendingCall.ID,
			ToolName:       cp.PendingCall.Name,
			Kind:           effKind,
			Decision:       decision,
			ApprovalID:     cp.WaitID,
			ApprovalAnswer: answer.Kind,
			Outcome:        "approval_denied",
			At:             m.clock.Now().UTC(),
		}); err != nil {
			res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
			return callOutcomeFailed, res, fErr
		}
		if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.ToolFinishedEvent{
			CallID:   cp.PendingCall.ID,
			Tool:     cp.PendingCall.Name,
			Kind:     string(effKind),
			Summary:  fmt.Sprintf("Approval denied for %s", cp.PendingCall.Name),
			Decision: string(ports.PolicyOutcomeDeny),
			Outcome:  "denied",
			Error:    state.scrub(reason),
		}); err != nil {
			res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
			return callOutcomeFailed, res, fErr
		}
		m.instruments.ToolCalls.Add(ctx, 1,
			attribute.String("tool_class", string(toolClass)),
			attribute.String("outcome", "denied"),
		)
		if _, err := tc.AppendToolResult(ctx, loop.Denied(cp.PendingCall, reason), false, ""); err != nil {
			res, fErr := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_error", "context_error", err.Error(), nil, fmt.Errorf("park: append approval-denied tool result: %w", err))
			return callOutcomeFailed, res, fErr
		}
		return callOutcomeContinue, nil, nil
	}

	return m.auditAndDispatchTool(ctx, rootSpan, state, tc, cp.Step, cp.PendingCallIndex, cp.PendingCall, cp.RemainingCalls, toolClass, effKind, decision, cp.WaitID, answer.Kind)
}

func (m *Manager) resumeUserCall(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	tc *contextasm.TurnContext,
	cp Checkpoint,
	ans UserAnswer,
) (*Result, error) {
	reg, exists := m.tools.Lookup(cp.PendingCall.Name)
	toolClass := loop.ToolClassBuiltin
	if exists {
		toolClass = reg.Class
	}
	effKind := classifyToolCall(cp.PendingCall, reg, exists)
	if cp.PendingDecision != nil && cp.PendingDecision.Kind != "" {
		effKind = cp.PendingDecision.Kind
	}

	answeredAt := ans.AnsweredAt
	if answeredAt.IsZero() {
		answeredAt = m.clock.Now().UTC()
	}

	if cp.WaitKind == WaitKindSignIn {
		signStatus := "finished"
		if ans.Cancelled {
			signStatus = "cancelled"
		}
		if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.SigninFinishedEvent{
			RequestID:  cp.WaitID,
			Site:       cp.WaitMetadata["site"],
			ComputerID: cp.WaitMetadata["computer_id"],
			Status:     signStatus,
		}); err != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
		}
	} else {
		answeredBool := !ans.Cancelled
		selected := ans.Selected
		if cp.WaitKind == WaitKindSecret && ans.SecretRefName != "" {
			selected = ans.SecretRefName
		}
		if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.QuestionAnsweredEvent{
			ID:         cp.WaitID,
			Kind:       firstNonEmpty(cp.WaitKind, WaitKindAskUser),
			Answered:   &answeredBool,
			AnsweredAt: answeredAt.UTC().Format(time.RFC3339Nano),
			AnsweredBy: ans.AnsweredBy,
			Selected:   state.scrub(selected),
		}); err != nil {
			return m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
		}
	}

	var output ports.ToolOutput
	if ans.ToolOutput != nil {
		output = *ans.ToolOutput
		output.ToolCallID = cp.PendingCall.ID
		output.ToolName = cp.PendingCall.Name
	} else if ans.Cancelled {
		output = ports.ToolOutput{
			ToolCallID: cp.PendingCall.ID,
			ToolName:   cp.PendingCall.Name,
			Content:    "the user cancelled the request",
			IsError:    true,
		}
	} else if ref := strings.TrimSpace(ans.SecretRefName); ref != "" {
		output = ports.ToolOutput{
			ToolCallID: cp.PendingCall.ID,
			ToolName:   cp.PendingCall.Name,
			Content:    fmt.Sprintf("Secret stored under reference %q.", ref),
			IsError:    false,
		}
	} else {
		output = ports.ToolOutput{
			ToolCallID: cp.PendingCall.ID,
			ToolName:   cp.PendingCall.Name,
			Content:    firstNonEmpty(ans.Selected, ans.Text),
			IsError:    false,
		}
	}

	offloadedPath, appendErr := tc.AppendToolResult(ctx, output, ans.Untrusted, ans.Source)
	if appendErr != nil {
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_error", "context_error", appendErr.Error(), nil, fmt.Errorf("park: append user answer tool result: %w", appendErr))
	}

	toolOutcome := "ok"
	errText := ""
	if output.IsError {
		toolOutcome = "error"
		errText = "user cancelled"
	}
	m.instruments.ToolCalls.Add(ctx, 1,
		attribute.String("tool_class", string(toolClass)),
		attribute.String("outcome", toolOutcome),
	)

	if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.ToolFinishedEvent{
		CallID:    cp.PendingCall.ID,
		Tool:      cp.PendingCall.Name,
		Kind:      string(effKind),
		Summary:   fmt.Sprintf("User answered %s", cp.PendingCall.Name),
		Decision:  string(ports.PolicyOutcomeAllow),
		Outcome:   toolOutcome,
		Error:     errText,
		ResultRef: offloadedPath,
	}); err != nil {
		return m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
	}
	return nil, nil
}

func (m *Manager) auditAndDispatchTool(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	tc *contextasm.TurnContext,
	step int,
	callIdx int,
	call ports.ToolCall,
	remaining []ports.ToolCall,
	toolClass loop.ToolClass,
	effKind ports.ActionKind,
	decision ports.PolicyDecision,
	approvalID string,
	approvalAnswer ports.ApprovalAnswerKind,
) (callOutcome, *Result, error) {
	// DOMAIN-FLOWS.md F2: Audit row MUST be written strictly before dispatch.
	if status, code, errMsg, err := m.recordAuditAndEmit(ctx, state, loop.AuditEntry{
		AccountID:      state.accountID,
		BotID:          state.botID,
		ConversationID: state.convID,
		RunID:          state.runID,
		Origin:         state.origin,
		CallID:         call.ID,
		ToolName:       call.Name,
		Kind:           effKind,
		Decision:       decision,
		ApprovalID:     approvalID,
		ApprovalAnswer: approvalAnswer,
		Outcome:        "allowed",
		At:             m.clock.Now().UTC(),
	}); err != nil {
		res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
		return callOutcomeFailed, res, fErr
	}

	if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.ToolStartedEvent{
		CallID:   call.ID,
		Tool:     call.Name,
		Kind:     string(effKind),
		Summary:  fmt.Sprintf("Running %s", call.Name),
		Decision: string(ports.PolicyOutcomeAllow),
		RuleID:   decision.RuleID,
	}); err != nil {
		res, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
		return callOutcomeFailed, res, fErr
	}

	toolCtx, toolSpan := m.tracer.Start(ctx, "run.tool_dispatch",
		trace.WithAttributes(
			attribute.String("tool_class", string(toolClass)),
			attribute.String("kind", string(effKind)),
		),
	)
	toolStart := m.clock.Now().UTC()
	res, dispatchErr := m.tools.Dispatch(toolCtx, loop.ToolContext{
		AccountID:      state.accountID,
		BotID:          state.botID,
		ConversationID: state.convID,
		RunID:          state.runID,
		Origin:         state.origin,
		Call:           call,
		Decision:       decision,
	})

	// Check if the tool handler explicitly requested parking in waiting_user.
	if wu, ok := AsWaitUser(dispatchErr); ok {
		toolSpan.SetAttributes(attribute.String("outcome", "parked_user"))
		toolSpan.SetStatus(codes.Ok, "parked_user")
		toolSpan.End()

		waitReq := wu.Request
		waitID := strings.TrimSpace(waitReq.WaitID)
		if waitID == "" {
			waitID = fmt.Sprintf("wait_%s_s%d_c%d", state.runID, step+1, callIdx+1)
		}
		waitKind := firstNonEmpty(strings.TrimSpace(waitReq.Kind), WaitKindAskUser)
		meta := maps.Clone(waitReq.Metadata)
		if waitReq.Site != "" || waitReq.ComputerID != "" {
			if meta == nil {
				meta = make(map[string]string, 2)
			}
			if waitReq.Site != "" {
				meta["site"] = waitReq.Site
			}
			if waitReq.ComputerID != "" {
				meta["computer_id"] = waitReq.ComputerID
			}
		}

		if !waitReq.SkipEvent {
			var ev gen.HugoEvent
			if waitKind == WaitKindSignIn {
				ev = gen.SigninRequestedEvent{
					RequestID:  waitID,
					Site:       waitReq.Site,
					ComputerID: waitReq.ComputerID,
					ExpiresAt:  waitReq.ExpiresAt,
					Reason:     state.scrub(firstNonEmpty(waitReq.Summary, waitReq.Prompt)),
				}
			} else {
				ev = gen.QuestionAskedEvent{
					ID:        waitID,
					Kind:      waitKind,
					Choices:   slices.Clone(waitReq.Choices),
					ExpiresAt: waitReq.ExpiresAt,
					Prompt:    state.scrub(waitReq.Prompt),
				}
			}
			if status, code, errMsg, err := m.appendEventOrFail(ctx, state, ev); err != nil {
				fRes, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
				return callOutcomeFailed, fRes, fErr
			}
		}

		decCopy := decision
		summary := firstNonEmpty(waitReq.Summary, waitReq.Prompt, fmt.Sprintf("Waiting for user on %s", call.Name))
		parkRes, parkErr := m.persistParkCheckpoint(ctx, rootSpan, state, tc, step, callIdx, loop.StatusWaitingUser, waitID, waitKind, meta, call, &decCopy, summary, remaining)
		if parkErr != nil {
			return callOutcomeFailed, parkRes, parkErr
		}
		return callOutcomeParked, parkRes, nil
	}

	durMs := m.clock.Now().UTC().Sub(toolStart).Milliseconds()
	if durMs < 0 {
		durMs = 0
	}

	toolOutcome := "ok"
	errText := ""
	if dispatchErr != nil || res.IsError {
		toolOutcome = "error"
		if dispatchErr != nil {
			errText = state.scrub(dispatchErr.Error())
		} else {
			errText = "tool returned error"
		}
		toolSpan.SetStatus(codes.Error, toolOutcome)
	} else {
		toolSpan.SetStatus(codes.Ok, "ok")
	}
	toolSpan.SetAttributes(attribute.String("outcome", toolOutcome))
	toolSpan.End()

	m.instruments.ToolCalls.Add(ctx, 1,
		attribute.String("tool_class", string(toolClass)),
		attribute.String("outcome", toolOutcome),
	)

	if ctx.Err() != nil {
		emitCtx, emitCancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), state.accountID), defaultEventEmitTimeout)
		_, _ = m.events.Append(emitCtx, eventlog.AppendRequest{
			BotID:          state.botID,
			ConversationID: state.convID,
			RunID:          state.runID,
			Fence:          state.fence,
			At:             m.clock.Now().UTC(),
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
		fRes, fErr := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusCancelled, "cancelled", "cancelled", "run cancelled during tool execution", nil, fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err()))
		return callOutcomeFailed, fRes, fErr
	}

	offloadedPath, appendErr := tc.AppendToolResult(ctx, ports.ToolOutput{
		ToolCallID: call.ID,
		ToolName:   call.Name,
		Content:    res.Content,
		IsError:    res.IsError || dispatchErr != nil,
	}, res.Untrusted, res.Source)
	if appendErr != nil {
		fRes, fErr := m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "context_error", "context_error", appendErr.Error(), nil, fmt.Errorf("park: append tool result for %q: %w", call.Name, appendErr))
		return callOutcomeFailed, fRes, fErr
	}

	if status, code, errMsg, err := m.appendEventOrFail(ctx, state, gen.ToolFinishedEvent{
		CallID:     call.ID,
		Tool:       call.Name,
		Kind:       string(effKind),
		Summary:    state.scrub(firstNonEmpty(res.Summary, fmt.Sprintf("Finished %s", call.Name))),
		Decision:   string(ports.PolicyOutcomeAllow),
		Outcome:    toolOutcome,
		DurationMs: &durMs,
		Error:      errText,
		ResultRef:  firstNonEmpty(res.ResultRef, offloadedPath),
	}); err != nil {
		fRes, fErr := m.finalizeTerminal(ctx, rootSpan, state, status, code, code, errMsg, nil, err)
		return callOutcomeFailed, fRes, fErr
	}

	return callOutcomeContinue, nil, nil
}

func (m *Manager) persistParkCheckpoint(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	tc *contextasm.TurnContext,
	step int,
	callIdx int,
	parkStatus loop.RunStatus,
	waitID string,
	waitKind string,
	waitMeta map[string]string,
	pendingCall ports.ToolCall,
	pendingDecision *ports.PolicyDecision,
	summary string,
	remaining []ports.ToolCall,
) (*Result, error) {
	now := m.clock.Now().UTC()
	elapsed := now.Sub(state.startedAt)
	if elapsed < 0 {
		elapsed = 0
	}

	var scrubbedMeta map[string]string
	if len(waitMeta) > 0 {
		scrubbedMeta = make(map[string]string, len(waitMeta))
		for k, v := range waitMeta {
			scrubbedMeta[k] = state.scrub(v)
		}
	}

	cp := Checkpoint{
		RunID:            state.runID,
		AccountID:        state.accountID,
		BotID:            state.botID,
		ConversationID:   state.convID,
		ParentRunID:      state.parentRunID,
		Origin:           state.origin,
		PolicyMode:       state.policyMode,
		Fence:            cloneInt64Ptr(state.fence),
		Status:           parkStatus,
		State:            StateParked,
		WaitID:           waitID,
		WaitKind:         waitKind,
		WaitMetadata:     scrubbedMeta,
		Context:          tc.Snapshot(),
		PendingCall:      cloneToolCall(pendingCall),
		PendingCallIndex: callIdx,
		PendingDecision:  pendingDecision,
		PendingSummary:   state.scrub(summary),
		RemainingCalls:   cloneToolCalls(remaining),
		TransferEnvelope: state.pendingTransferEnvelope,
		PinnedModels:     cloneModelRoles(state.pinnedModels),
		AuthType:         state.authType,
		RoleAuthTypes:    maps.Clone(state.roleAuthTypes),
		Step:             step,
		StepsExecuted:    state.stepsExecuted,
		MaxSteps:         state.maxSteps,
		Usage:            state.usage,
		StartedAt:        state.startedAt,
		ParkedAt:         now,
		UpdatedAt:        now,
	}

	parkRes := &Result{
		RunID:      state.runID,
		Status:     parkStatus,
		WaitID:     waitID,
		WaitKind:   waitKind,
		Steps:      state.stepsExecuted,
		Usage:      state.usage,
		Duration:   elapsed,
		Checkpoint: &cp,
	}

	var saveErr error
	if state.resumed {
		saveErr = m.store.Repark(ctx, state.answeredWaitID, state.idempotencyKey, cp, parkRes)
	} else {
		saveErr = m.store.Save(ctx, cp)
	}
	if saveErr != nil {
		return m.finalizeTerminal(ctx, rootSpan, state, loop.StatusFailed, "checkpoint_error", "checkpoint_error", saveErr.Error(), nil, fmt.Errorf("park: persist checkpoint: %w", saveErr))
	}

	m.notifyStatus(ctx, state.runID, parkStatus, state.usage, nil)

	outcome := "parked_approval"
	if parkStatus == loop.StatusWaitingUser {
		outcome = "parked_user"
	}

	rootSpan.SetAttributes(
		attribute.String("status", string(parkStatus)),
		attribute.String("wait_kind", waitKind),
		attribute.Int("steps", state.stepsExecuted),
	)
	rootSpan.SetStatus(codes.Ok, outcome)

	m.logger.InfoContext(ctx, "run.run_park",
		slog.String("account_id", state.accountID),
		slog.String("bot_id", state.botID),
		slog.String("run_id", state.runID),
		slog.String("origin", state.origin),
		slog.String("status", string(parkStatus)),
		slog.String("wait_kind", waitKind),
		slog.String("outcome", outcome),
		slog.Int("steps", state.stepsExecuted),
	)
	return parkRes, nil
}

func (m *Manager) finalizeTerminal(
	ctx context.Context,
	rootSpan trace.Span,
	state *execState,
	status loop.RunStatus,
	errCode string,
	outcome string,
	errMsg string,
	finalMsg *ports.Message,
	retErr error,
) (*Result, error) {
	now := m.clock.Now().UTC()
	elapsed := now.Sub(state.startedAt)
	if elapsed < 0 {
		elapsed = 0
	}

	emitCtx, emitCancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), state.accountID), defaultEventEmitTimeout)
	defer emitCancel()

	nowISO := now.Format(time.RFC3339Nano)
	usageEv := toEventRunUsage(state.usage, state.modelName)

	switch status {
	case loop.StatusDone:
		if _, appendErr := m.events.Append(emitCtx, eventlog.AppendRequest{
			BotID:          state.botID,
			ConversationID: state.convID,
			RunID:          state.runID,
			Fence:          state.fence,
			At:             now,
			Event: gen.RunFinishedEvent{
				RunID:   state.runID,
				Status:  string(loop.StatusDone),
				Usage:   usageEv,
				EndedAt: nowISO,
			},
		}); appendErr != nil {
			if errors.Is(appendErr, eventlog.ErrStaleFence) {
				status = loop.StatusInterrupted
				errCode = "stale_fence"
				outcome = "interrupted"
				retErr = fmt.Errorf("park: stale fence on run.finished: %w", appendErr)
			} else {
				status = loop.StatusFailed
				errCode = "eventlog_error"
				outcome = "eventlog_error"
				retErr = fmt.Errorf("park: append run.finished: %w", appendErr)
			}
		}
	case loop.StatusCancelled:
		_, _ = m.events.Append(emitCtx, eventlog.AppendRequest{
			BotID:          state.botID,
			ConversationID: state.convID,
			RunID:          state.runID,
			Fence:          state.fence,
			At:             now,
			Event: gen.RunCancelledEvent{
				RunID:   state.runID,
				Status:  string(loop.StatusCancelled),
				Reason:  state.scrub(firstNonEmpty(errMsg, "cancelled")),
				EndedAt: nowISO,
				Usage:   &usageEv,
			},
		})
	case loop.StatusFailed:
		_, _ = m.events.Append(emitCtx, eventlog.AppendRequest{
			BotID:          state.botID,
			ConversationID: state.convID,
			RunID:          state.runID,
			Fence:          state.fence,
			At:             now,
			Event: gen.RunFailedEvent{
				RunID:        state.runID,
				Status:       string(loop.StatusFailed),
				ErrorCode:    firstNonEmpty(errCode, "run_failed"),
				ErrorMessage: state.scrub(errMsg),
				EndedAt:      nowISO,
				Usage:        &usageEv,
			},
		})
	case loop.StatusInterrupted:
		// Fencing was lost to a newer epoch; never write another event under the stale fence.
	}

	res := &Result{
		RunID:        state.runID,
		Status:       status,
		Steps:        state.stepsExecuted,
		Usage:        state.usage,
		FinalMessage: finalMsg,
		ErrorCode:    errCode,
		Duration:     elapsed,
	}

	if state.resumed {
		_ = m.store.Complete(emitCtx, state.runID, state.answeredWaitID, state.idempotencyKey, status, res)
	}
	m.notifyStatus(emitCtx, state.runID, status, state.usage, &now)

	m.instruments.Runs.Add(emitCtx, 1,
		attribute.String("status", string(status)),
		attribute.String("origin", state.origin),
	)
	m.instruments.RunDuration.Record(emitCtx, elapsed.Seconds(),
		attribute.String("origin", state.origin),
	)

	rootSpan.SetAttributes(
		attribute.String("status", string(status)),
		attribute.Int("steps", state.stepsExecuted),
	)
	if retErr != nil {
		rootSpan.RecordError(retErr)
		rootSpan.SetStatus(codes.Error, string(status))
	} else {
		rootSpan.SetStatus(codes.Ok, string(status))
	}

	m.logger.InfoContext(ctx, "run.run_park",
		slog.String("account_id", state.accountID),
		slog.String("bot_id", state.botID),
		slog.String("run_id", state.runID),
		slog.String("origin", state.origin),
		slog.String("status", string(status)),
		slog.String("outcome", outcome),
		slog.Int("steps", state.stepsExecuted),
		slog.String("error_code", errCode),
	)
	return res, retErr
}

func (m *Manager) streamTurn(
	ctx context.Context,
	state *execState,
	driver ports.Driver,
	req ports.TurnRequest,
	step int,
) (*ports.Message, error, error) {
	turnCtx, turnSpan := m.tracer.Start(ctx, "run.model_turn",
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
		for d := range deltas {
			if firstErr != nil {
				continue
			}
			idx := clampInt32(d.Index)
			deltaEv := gen.RunDeltaEvent{
				RunID:          state.runID,
				Status:         string(loop.StatusRunning),
				Kind:           string(d.Kind),
				BlockIndex:     &idx,
				Text:           state.scrub(d.Text),
				ToolCallID:     d.ToolCallID,
				ToolName:       d.ToolName,
				ArgumentsDelta: state.scrub(d.ArgumentsDelta),
			}
			if d.Usage != nil {
				u := toEventRunUsage(*d.Usage, req.Model)
				deltaEv.Usage = &u
			}
			if _, appendErr := m.events.Append(stepCtx, eventlog.AppendRequest{
				BotID:          state.botID,
				ConversationID: state.convID,
				RunID:          state.runID,
				Fence:          state.fence,
				At:             m.clock.Now().UTC(),
				Event:          deltaEv,
			}); appendErr != nil {
				firstErr = appendErr
				stepCancel()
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

func (m *Manager) recordAuditAndEmit(ctx context.Context, state *execState, entry loop.AuditEntry) (loop.RunStatus, string, string, error) {
	if m.audit == nil {
		return loop.StatusFailed, "audit_failed", "audit recorder is not configured", fmt.Errorf("%w: audit recorder is required", loop.ErrAuditFailed)
	}
	auditID, err := m.audit.Record(ctx, entry)
	if err != nil {
		if ctx.Err() != nil {
			return loop.StatusCancelled, "cancelled", "run cancelled while recording audit", fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err())
		}
		return loop.StatusFailed, "audit_failed", err.Error(), fmt.Errorf("%w: %w", loop.ErrAuditFailed, err)
	}
	if auditID == "" {
		auditID = fmt.Sprintf("aud_%s_%s", state.runID, entry.CallID)
	}
	return m.appendEventOrFail(ctx, state, gen.AuditAppendedEvent{
		ID:      auditID,
		Action:  entry.ToolName,
		Outcome: entry.Outcome,
		Kind:    string(entry.Kind),
		RuleID:  entry.Decision.RuleID,
		Target:  entry.CallID,
	})
}

func (m *Manager) appendEventOrFail(ctx context.Context, state *execState, ev gen.HugoEvent) (loop.RunStatus, string, string, error) {
	if _, err := m.events.Append(ctx, eventlog.AppendRequest{
		BotID:          state.botID,
		ConversationID: state.convID,
		RunID:          state.runID,
		Fence:          state.fence,
		At:             m.clock.Now().UTC(),
		Event:          ev,
	}); err != nil {
		if errors.Is(err, eventlog.ErrStaleFence) {
			return loop.StatusInterrupted, "stale_fence", "stale fence on event append", fmt.Errorf("park: stale fence: %w", err)
		}
		if ctx.Err() != nil {
			return loop.StatusCancelled, "cancelled", "run cancelled during event append", fmt.Errorf("%w: %w", loop.ErrRunCancelled, ctx.Err())
		}
		return loop.StatusFailed, "eventlog_error", err.Error(), fmt.Errorf("park: append %s: %w", ev.Type(), err)
	}
	return "", "", "", nil
}

func (m *Manager) lookupForValidation(ctx context.Context, runID, waitID string) (Checkpoint, error) {
	if runID != "" {
		return m.store.Get(ctx, runID)
	}
	return m.store.GetByWaitID(ctx, waitID)
}

func (m *Manager) notifyStatus(ctx context.Context, runID string, status loop.RunStatus, usage ports.TokenUsage, endedAt *time.Time) {
	if m.statusUpdater == nil {
		return
	}
	_ = m.statusUpdater.UpdateRunStatus(ctx, runID, status, usage, endedAt)
}

func validateResumeAnswer(cp Checkpoint, req ResumeRequest) error {
	switch cp.Status {
	case loop.StatusWaitingApproval:
		if req.Approval == nil {
			return fmt.Errorf("%w: approval answer is required for waiting_approval checkpoint %q", ports.ErrInvalidInput, cp.RunID)
		}
	case loop.StatusWaitingUser:
		if req.User == nil {
			return fmt.Errorf("%w: user answer is required for waiting_user checkpoint %q", ports.ErrInvalidInput, cp.RunID)
		}
	case StatusTransferring:
		return nil
	}
	return nil
}

func normalizeApprovalAnswer(waitID string, ans ports.ApprovalAnswer, now time.Time) (ports.ApprovalAnswer, bool) {
	if ans.ApprovalID == "" {
		ans.ApprovalID = waitID
	}
	if ans.Kind != "" {
		ans.Allowed = ans.Kind.Allowed()
	} else if ans.Allowed {
		ans.Kind = ports.ApprovalAllowOnce
	} else {
		ans.Kind = ports.ApprovalDeny
	}
	if ans.AnsweredAt.IsZero() {
		ans.AnsweredAt = now
	}
	return ans, ans.Allowed && ans.Kind.Allowed()
}

func defaultAuthTypeResolver(_ context.Context, _ registry.ModelRef, drv ports.Driver) (string, error) {
	if drv == nil {
		return "", nil
	}
	if k := drv.Kind(); k.Valid() {
		return string(k), nil
	}
	if k := drv.Describe().Kind; k.Valid() {
		return string(k), nil
	}
	return "", nil
}

func errorForCachedResult(res *Result) error {
	if res == nil {
		return nil
	}
	switch res.ErrorCode {
	case "":
		return nil
	case ErrorCodePinnedModelUnavailable:
		return ErrPinnedModelUnavailable
	case "step_limit":
		return loop.ErrStepLimit
	case "cancelled":
		return loop.ErrRunCancelled
	case "audit_failed":
		return loop.ErrAuditFailed
	default:
		if res.Status == loop.StatusFailed || res.Status == loop.StatusCancelled || res.Status == loop.StatusInterrupted {
			return fmt.Errorf("park: run ended with %s (%s)", res.Status, res.ErrorCode)
		}
		return nil
	}
}

func classifyToolCall(call ports.ToolCall, reg loop.RegisteredTool, exists bool) ports.ActionKind {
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
			out = append(out, gen.EventMessageBlock{Kind: "text", Text: scrub(b.Text)})
		case ports.BlockKindThinking:
			out = append(out, gen.EventMessageBlock{Kind: "thinking", Text: scrub(b.Text)})
		case ports.BlockKindToolCall:
			if b.ToolCall != nil {
				out = append(out, gen.EventMessageBlock{Kind: "tool_call", Ref: b.ToolCall.ID})
			}
		case ports.BlockKindImage:
			if b.URL != "" {
				out = append(out, gen.EventMessageBlock{Kind: "image", Ref: b.URL})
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
		return telemetry.ScrubString(out, false)
	}
}

func cloneToolCalls(src []ports.ToolCall) []ports.ToolCall {
	if len(src) == 0 {
		return nil
	}
	out := make([]ports.ToolCall, len(src))
	for i, c := range src {
		out[i] = cloneToolCall(c)
	}
	return out
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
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

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now().UTC() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
