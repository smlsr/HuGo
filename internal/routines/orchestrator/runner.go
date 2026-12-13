package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const tracerName = "github.com/hugo-ai/hugo/internal/routines/orchestrator"

// ExecutionContext carries optional per-fire metadata (bot attribution,
// routine_run_id for CR-012 usage metering, policy mode, known runtime secrets,
// and concurrency override) without changing the frozen prodcap.RoutineOrchestrator
// method signatures.
type ExecutionContext struct {
	BotID          string
	RoutineRunID   string
	RunID          string
	ConversationID string
	PolicyMode     ports.PolicyMode
	HostedBy       string
	KnownSecrets   []string
	MaxParallel    int
}

type execContextKey struct{}

// WithExecutionContext attaches ec to ctx for Orchestrator.ExecuteDAG.
func WithExecutionContext(ctx context.Context, ec ExecutionContext) context.Context {
	cp := ec
	cp.KnownSecrets = slices.Clone(ec.KnownSecrets)
	return context.WithValue(ctx, execContextKey{}, cp)
}

// ExecutionContextFrom extracts ExecutionContext from ctx when present.
func ExecutionContextFrom(ctx context.Context) (ExecutionContext, bool) {
	if ctx == nil {
		return ExecutionContext{}, false
	}
	ec, ok := ctx.Value(execContextKey{}).(ExecutionContext)
	if !ok {
		return ExecutionContext{}, false
	}
	ec.KnownSecrets = slices.Clone(ec.KnownSecrets)
	return ec, true
}

// StepFailureError is a structured error returned by a StepExecutor to convey
// a stable error code and explicit retryability.
type StepFailureError struct {
	Code      string
	Message   string
	Retryable bool
	Cause     error
}

// Error implements error.
func (e *StepFailureError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	if e.Cause != nil {
		return e.Cause.Error()
	}
	if e.Code != "" {
		return e.Code
	}
	return "step execution failed"
}

// Unwrap returns e.Cause.
func (e *StepFailureError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// StepExecutionInput supplies step metadata and prior dependency outputs to a StepExecutor.
type StepExecutionInput struct {
	AccountID         string
	BotID             string
	RoutineID         string
	FireID            string
	RunID             string
	Step              prodcap.DAGStepSpec
	Attempt           int
	MaxAttempts       int
	IsFallback        bool
	FallbackSpec      map[string]any
	Inputs            map[string]any
	DependencyOutputs map[string]StepOutcome
	AllOutcomes       map[string]StepOutcome
	Tainted           bool
}

// StepExecutionOutput carries the result of executing one DAG step attempt.
type StepExecutionOutput struct {
	Summary    string
	BlobSHA    string
	Data       map[string]any
	Untrusted  bool
	Source     string
	CostMicros int64
}

// StepExecutor runs a single DAG step (or its fallback) after policy and
// batched approval gates have succeeded.
type StepExecutor interface {
	ExecuteStep(ctx context.Context, in StepExecutionInput) (StepExecutionOutput, error)
}

// StepExecutorFunc adapts a function to StepExecutor.
type StepExecutorFunc func(ctx context.Context, in StepExecutionInput) (StepExecutionOutput, error)

// ExecuteStep invokes f(ctx, in).
func (f StepExecutorFunc) ExecuteStep(ctx context.Context, in StepExecutionInput) (StepExecutionOutput, error) {
	if f == nil {
		return defaultExecuteStep(ctx, in)
	}
	return f(ctx, in)
}

func defaultExecuteStep(_ context.Context, in StepExecutionInput) (StepExecutionOutput, error) {
	label := firstNonEmptyStr(in.Step.Title, in.Step.StepKey)
	if in.IsFallback {
		return StepExecutionOutput{Summary: fmt.Sprintf("Fallback completed for %s.", label)}, nil
	}
	return StepExecutionOutput{Summary: fmt.Sprintf("Completed %s.", label)}, nil
}

// Option configures an Orchestrator.
type Option func(*Orchestrator)

// WithExecutor attaches the StepExecutor used to run non-compiler DAG steps.
func WithExecutor(exec StepExecutor) Option {
	return func(o *Orchestrator) { o.executor = exec }
}

// WithPolicy attaches the F2 ports.Policy engine.
func WithPolicy(policy ports.Policy) Option {
	return func(o *Orchestrator) { o.policy = policy }
}

// WithApprovals adapts ports.Approvals into a single-card BatchApprover.
func WithApprovals(approvals ports.Approvals) Option {
	return func(o *Orchestrator) { o.approver = NewPortBatchApprover(approvals) }
}

// WithBatchApprover attaches a custom BatchApprover.
func WithBatchApprover(approver BatchApprover) Option {
	return func(o *Orchestrator) { o.approver = approver }
}

// WithAudit attaches the pre-dispatch hash-chained AuditRecorder (e.g. *audit.Recorder).
func WithAudit(rec AuditRecorder) Option {
	return func(o *Orchestrator) { o.audit = rec }
}

// WithTaintTracker attaches a sticky per-run *taint.Tracker.
func WithTaintTracker(tracker *taint.Tracker) Option {
	return func(o *Orchestrator) { o.taint = tracker }
}

// WithStepStore attaches a StepStore for loading persisted routine_steps when
// DAGExecuteRequest.Steps is omitted.
func WithStepStore(store StepStore) Option {
	return func(o *Orchestrator) { o.stepStore = store }
}

// WithStepRunStore attaches a StepRunStore for persisting routine_step_runs.
func WithStepRunStore(store StepRunStore) Option {
	return func(o *Orchestrator) { o.stepRunStore = store }
}

// WithWorkflowStore attaches a WorkflowStore for reading workflow_mode, bot_id,
// and briefing_template from routines.
func WithWorkflowStore(store WorkflowStore) Option {
	return func(o *Orchestrator) { o.workflowStore = store }
}

// WithProdCapStore wires GORM-backed WorkflowStore, StepStore, and StepRunStore
// from a CAP-PROD-DB-SCHEMA *storeprodcap.Store.
func WithProdCapStore(store *storeprodcap.Store) Option {
	return func(o *Orchestrator) {
		if store == nil {
			return
		}
		o.workflowStore = NewGormWorkflowStore(store.RoutineWorkflows())
		o.stepStore = NewGormStepStore(store.RoutineSteps())
		o.stepRunStore = NewGormStepRunStore(store.RoutineStepRuns(), store.RoutineSteps())
	}
}

// WithEvents attaches an EventPublisher for routine.dag.started,
// routine.step.updated, and routine.dag.briefing_compiled events.
func WithEvents(pub EventPublisher) Option {
	return func(o *Orchestrator) { o.events = pub }
}

// WithBlobs attaches ports.Blobs for storing compiled briefing artifacts.
func WithBlobs(blobs ports.Blobs) Option {
	return func(o *Orchestrator) { o.blobs = blobs }
}

// WithBriefingSynthesizer attaches an optional BriefingSynthesizer.
func WithBriefingSynthesizer(synth BriefingSynthesizer) Option {
	return func(o *Orchestrator) { o.synthesizer = synth }
}

// WithUsageRecorder attaches a CR-012 UsageRecorder for routine step attribution.
func WithUsageRecorder(rec UsageRecorder) Option {
	return func(o *Orchestrator) { o.usage = rec }
}

// WithUsageMeter attaches a CAP-BIL-METER ports.UsageMeter for CR-012 routine
// step metering, per-SKU costing (routine:dag:step), durable idempotent
// persistence, OTel usage counters, and structured usage.recorded logging.
func WithUsageMeter(meter ports.UsageMeter) Option {
	return func(o *Orchestrator) {
		if meter == nil {
			o.usage = nil
			return
		}
		o.usage = &MeterUsageRecorder{meter: meter}
	}
}

// WithClock attaches a ports.Clock for deterministic timestamps, timeouts, and retry backoff.
func WithClock(clk ports.Clock) Option {
	return func(o *Orchestrator) {
		if clk != nil {
			o.clock = clk
		}
	}
}

// WithLogger attaches a structured *slog.Logger.
func WithLogger(logger *slog.Logger) Option {
	return func(o *Orchestrator) {
		if logger != nil {
			o.logger = logger
		}
	}
}

// WithMeter attaches an OpenTelemetry metric.Meter for cataloged metrics.
func WithMeter(meter metric.Meter) Option {
	return func(o *Orchestrator) { o.meter = meter }
}

// WithTracer attaches an OpenTelemetry trace.Tracer.
func WithTracer(tracer trace.Tracer) Option {
	return func(o *Orchestrator) { o.tracer = tracer }
}

// WithDefaultMaxParallel sets the default per-wave concurrency cap when not
// specified on DAGExecuteRequest.Inputs or ExecutionContext.
func WithDefaultMaxParallel(n int) Option {
	return func(o *Orchestrator) {
		if n > 0 {
			o.defaultMaxParallel = n
		}
	}
}

// WithDefaultHostedBy sets the default hosted_by value for CR-012 usage metering.
func WithDefaultHostedBy(hostedBy string) Option {
	return func(o *Orchestrator) {
		if s := strings.TrimSpace(hostedBy); s != "" {
			o.defaultHostedBy = s
		}
	}
}

// WithDefaultStepCostMicros sets the default per-step cost in micro-dollars for
// CR-012 cloud routine step usage attribution.
func WithDefaultStepCostMicros(costMicros int64) Option {
	return func(o *Orchestrator) {
		if costMicros >= 0 {
			o.defaultStepCostMicros = costMicros
		}
	}
}

// Orchestrator implements prodcap.RoutineOrchestrator, executing multi-step
// DAG routines in bounded parallel waves with CEL conditionals, per-step
// timeouts/retries/on_failure handling, wave-level batched approvals with F2
// per-effect policy.Decide + individual audit rows, consolidated briefing
// compilation, and CR-012 routine step usage metering.
type Orchestrator struct {
	executor              StepExecutor
	policy                ports.Policy
	approver              BatchApprover
	audit                 AuditRecorder
	taint                 *taint.Tracker
	stepStore             StepStore
	stepRunStore          StepRunStore
	workflowStore         WorkflowStore
	events                EventPublisher
	blobs                 ports.Blobs
	synthesizer           BriefingSynthesizer
	usage                 UsageRecorder
	clock                 ports.Clock
	logger                *slog.Logger
	meter                 metric.Meter
	tracer                trace.Tracer
	defaultMaxParallel    int
	defaultHostedBy       string
	defaultStepCostMicros int64

	routineFires telemetry.Int64Counter
	compiler     *BriefingCompiler
}

var _ prodcap.RoutineOrchestrator = (*Orchestrator)(nil)

// New constructs an Orchestrator with opts.
func New(opts ...Option) *Orchestrator {
	o := &Orchestrator{
		clock:              ports.RealClock{},
		logger:             slog.Default(),
		defaultMaxParallel: DefaultMaxParallel,
		defaultHostedBy:    HostedByHugoCloud,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(o)
		}
	}
	if o.stepRunStore == nil {
		o.stepRunStore = NewMemoryStepRunStore()
	}
	if o.executor == nil {
		o.executor = StepExecutorFunc(defaultExecuteStep)
	}
	if o.tracer == nil {
		o.tracer = otel.Tracer(tracerName)
	}
	if pm, ok := o.usage.(*MeterUsageRecorder); ok && pm.clock == nil {
		pm.clock = o.clock
	}
	if o.meter != nil {
		if ctr, err := telemetry.NewRoutineFires(o.meter); err == nil {
			o.routineFires = ctr
		}
	}
	o.compiler = NewBriefingCompiler(o.blobs, o.synthesizer, o.clock)
	return o
}

// ValidateDAG validates steps and computes deterministic topological waves,
// returning prodcap.ErrCycleDetected if any cycle exists.
func (o *Orchestrator) ValidateDAG(ctx context.Context, steps []prodcap.DAGStepSpec) (prodcap.DAGValidationResult, error) {
	return ValidateDAG(ctx, steps)
}

// StepRuns returns all persisted routine_step_runs records for (routineID, fireID)
// scoped strictly to the caller's tenant.
func (o *Orchestrator) StepRuns(ctx context.Context, routineID, fireID string) ([]prodcap.StepRunRecord, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, err
	}
	routineID = strings.TrimSpace(routineID)
	fireID = strings.TrimSpace(fireID)
	if routineID == "" || fireID == "" {
		return nil, fmt.Errorf("%w: routine_id and fire_id are required", ports.ErrInvalidInput)
	}
	return o.stepRunStore.ListStepRunsByFire(ctx, routineID, fireID)
}

// ExecuteDAG validates and executes a multi-step routine DAG, persisting
// routine_step_runs transitions, enforcing F2 policy + batched approvals,
// emitting routine.step.updated events, recording CR-012 step usage, and
// compiling one consolidated briefing.
func (o *Orchestrator) ExecuteDAG(ctx context.Context, req prodcap.DAGExecuteRequest) (prodcap.DAGExecutionSummary, error) {
	if ctx == nil {
		return prodcap.DAGExecutionSummary{}, fmt.Errorf("%w: context is required", ports.ErrInvalidInput)
	}
	if err := ctx.Err(); err != nil {
		return prodcap.DAGExecutionSummary{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.DAGExecutionSummary{}, err
	}
	if req.AccountID != "" && req.AccountID != acct {
		return prodcap.DAGExecutionSummary{}, ports.ErrNotFound
	}
	req.AccountID = acct
	req.RoutineID = strings.TrimSpace(req.RoutineID)
	req.FireID = strings.TrimSpace(req.FireID)
	if req.RoutineID == "" || req.FireID == "" {
		return prodcap.DAGExecutionSummary{}, fmt.Errorf("%w: routine_id and fire_id are required", ports.ErrInvalidInput)
	}

	execCtx, _ := ExecutionContextFrom(ctx)
	botID, briefingTemplate, steps, err := o.resolveExecutionInputs(ctx, req, execCtx)
	if err != nil {
		return prodcap.DAGExecutionSummary{}, err
	}

	// AC-4 invariant: validate the full DAG BEFORE creating any routine_step_runs
	// rows or emitting any events.
	compiled, err := CompileDAG(ctx, steps)
	if err != nil {
		o.recordFireMetric(ctx, "invalid")
		return prodcap.DAGExecutionSummary{}, err
	}

	run := o.newDAGRun(ctx, acct, botID, briefingTemplate, req, execCtx, compiled)

	ctx, rootSpan := o.tracer.Start(ctx, "routine.dag.execute", trace.WithAttributes(
		attribute.String("account_id", acct),
		attribute.String("bot_id", botID),
		attribute.String("routine_id", req.RoutineID),
		attribute.String("fire_id", req.FireID),
		attribute.Int("steps_total", len(compiled.Order)),
		attribute.Int("waves_total", len(compiled.Waves)),
		attribute.Int("max_parallel", run.maxParallel),
	))
	defer rootSpan.End()

	o.emitEvent(ctx, DAGEvent{
		Type:       EventRoutineDAGStarted,
		AccountID:  acct,
		BotID:      botID,
		RoutineID:  req.RoutineID,
		FireID:     req.FireID,
		StepsTotal: len(compiled.Order),
		OccurredAt: o.clock.Now().UTC(),
	})

	for waveIdx, waveKeys := range compiled.Waves {
		if err := run.executeWave(ctx, waveIdx, waveKeys); err != nil {
			rootSpan.RecordError(err)
			rootSpan.SetStatus(codes.Error, err.Error())
			return prodcap.DAGExecutionSummary{}, err
		}
	}

	summary, err := run.finalize(ctx)
	if err != nil {
		rootSpan.RecordError(err)
		rootSpan.SetStatus(codes.Error, err.Error())
		return summary, err
	}
	return summary, nil
}

func (o *Orchestrator) resolveExecutionInputs(
	ctx context.Context,
	req prodcap.DAGExecuteRequest,
	execCtx ExecutionContext,
) (botID, briefingTemplate string, steps []prodcap.DAGStepSpec, err error) {
	botID = strings.TrimSpace(execCtx.BotID)
	briefingTemplate = strings.TrimSpace(req.BriefingTemplate)

	if o.workflowStore != nil {
		wf, wfErr := o.workflowStore.GetWorkflow(ctx, req.RoutineID)
		if wfErr != nil {
			return "", "", nil, wfErr
		}
		if botID == "" {
			botID = wf.BotID
		}
		if briefingTemplate == "" {
			briefingTemplate = wf.BriefingTemplate
		}
	}

	steps = slices.Clone(req.Steps)
	if len(steps) == 0 && o.stepStore != nil {
		loaded, loadErr := o.stepStore.ListStepsByRoutine(ctx, req.RoutineID)
		if loadErr != nil {
			return "", "", nil, loadErr
		}
		steps = loaded
	} else if len(steps) > 0 && o.stepStore != nil {
		if persisted, loadErr := o.stepStore.ListStepsByRoutine(ctx, req.RoutineID); loadErr == nil && len(persisted) > 0 {
			byKey := make(map[string]string, len(persisted))
			for _, ps := range persisted {
				byKey[ps.StepKey] = ps.ID
			}
			for i := range steps {
				if strings.TrimSpace(steps[i].ID) == "" {
					if id, ok := byKey[steps[i].StepKey]; ok {
						steps[i].ID = id
					}
				}
			}
		}
	}

	for i := range steps {
		if strings.TrimSpace(steps[i].ID) == "" {
			steps[i].ID = storeprodcap.NewULID()
		}
	}
	return botID, briefingTemplate, steps, nil
}

type dagRun struct {
	orch             *Orchestrator
	acct             string
	botID            string
	briefingTemplate string
	req              prodcap.DAGExecuteRequest
	execCtx          ExecutionContext
	compiled         *CompiledDAG
	maxParallel      int
	runID            string
	routineRunID     string
	hostedBy         string
	policyMode       ports.PolicyMode
	gate             *policyGate
	stepRunIDs       map[string]string

	outcomesMu     sync.RWMutex
	outcomes       map[string]StepOutcome
	runTainted     atomic.Bool
	aborted        atomic.Bool
	briefingDone   atomic.Bool
	briefingMu     sync.Mutex
	compiledResult CompiledBriefing
}

func (o *Orchestrator) newDAGRun(
	ctx context.Context,
	acct, botID, briefingTemplate string,
	req prodcap.DAGExecuteRequest,
	execCtx ExecutionContext,
	compiled *CompiledDAG,
) *dagRun {
	maxParallel := execCtx.MaxParallel
	if maxParallel <= 0 && req.Inputs != nil {
		if rawMP, ok := req.Inputs["max_parallel"]; ok && rawMP != nil {
			if n, err := parseStrictInt(rawMP); err == nil && n > 0 {
				maxParallel = n
			}
		}
	}
	if maxParallel <= 0 {
		maxParallel = o.defaultMaxParallel
	}
	if maxParallel <= 0 {
		maxParallel = DefaultMaxParallel
	}
	if maxParallel > MaxAllowedParallel {
		maxParallel = MaxAllowedParallel
	}

	runID := firstNonEmptyStr(execCtx.RunID, req.FireID)
	routineRunID := firstNonEmptyStr(execCtx.RoutineRunID, runID, req.FireID)
	hostedBy := firstNonEmptyStr(execCtx.HostedBy, o.defaultHostedBy, HostedByHugoCloud)
	policyMode := execCtx.PolicyMode
	if policyMode == "" {
		policyMode = ports.PolicyModeAsk
	}

	stepRunIDs := make(map[string]string, len(compiled.Order))
	for _, key := range compiled.Order {
		stepRunIDs[key] = storeprodcap.NewULID()
	}

	r := &dagRun{
		orch:             o,
		acct:             acct,
		botID:            botID,
		briefingTemplate: briefingTemplate,
		req:              req,
		execCtx:          execCtx,
		compiled:         compiled,
		maxParallel:      maxParallel,
		runID:            runID,
		routineRunID:     routineRunID,
		hostedBy:         hostedBy,
		policyMode:       policyMode,
		gate:             newPolicyGate(o.policy, o.approver, o.audit, o.clock),
		stepRunIDs:       stepRunIDs,
		outcomes:         make(map[string]StepOutcome, len(compiled.Order)),
	}
	if o.taint != nil && runID != "" {
		if taintedNow, err := o.taint.Tainted(ctx, runID); err == nil && taintedNow {
			r.runTainted.Store(true)
		}
	}
	return r
}

func (r *dagRun) snapshotOutcomes() map[string]StepOutcome {
	r.outcomesMu.RLock()
	defer r.outcomesMu.RUnlock()
	cp := make(map[string]StepOutcome, len(r.outcomes))
	for k, v := range r.outcomes {
		cp[k] = v.clone()
	}
	return cp
}

func (r *dagRun) recordOutcome(out StepOutcome) {
	r.outcomesMu.Lock()
	r.outcomes[out.StepKey] = out.clone()
	r.outcomesMu.Unlock()
}

func (r *dagRun) persistAndEmit(
	ctx context.Context,
	cs *CompiledStep,
	waveIdx int,
	status prodcap.StepRunStatus,
	attempt int,
	summary, blobSHA, errCode string,
	startedAt, finishedAt *time.Time,
	batchID string,
) error {
	if attempt <= 0 {
		attempt = 1
	}
	cleanSummary := scrubSecretText(summary, r.execCtx.KnownSecrets)
	cleanErrCode := scrubSecretText(errCode, r.execCtx.KnownSecrets)
	rec := prodcap.StepRunRecord{
		ID:            r.stepRunIDs[cs.Spec.StepKey],
		AccountID:     r.acct,
		FireID:        r.req.FireID,
		RoutineID:     r.req.RoutineID,
		StepID:        cs.Spec.ID,
		StepKey:       cs.Spec.StepKey,
		Status:        status,
		Attempt:       attempt,
		OutputBlobSHA: blobSHA,
		OutputSummary: cleanSummary,
		ErrorCode:     cleanErrCode,
		StartedAt:     startedAt,
		FinishedAt:    finishedAt,
	}
	if err := r.orch.stepRunStore.PutStepRun(ctx, rec); err != nil {
		return fmt.Errorf("orchestrator: persist step run %q (%s): %w", cs.Spec.StepKey, status, err)
	}
	r.orch.emitEvent(ctx, DAGEvent{
		Type:            EventRoutineStepUpdated,
		AccountID:       r.acct,
		BotID:           r.botID,
		RoutineID:       r.req.RoutineID,
		FireID:          r.req.FireID,
		StepID:          cs.Spec.ID,
		StepKey:         cs.Spec.StepKey,
		Status:          status,
		Attempt:         attempt,
		WaveIndex:       waveIdx,
		BatchID:         batchID,
		ErrorCode:       cleanErrCode,
		BriefingBlobSHA: blobSHA,
		OccurredAt:      r.orch.clock.Now().UTC(),
	})
	return nil
}

func (r *dagRun) skipKeys(ctx context.Context, waveIdx int, keys []string, errCode, reason string) error {
	pCtx := nonCanceledPersistCtx(ctx, r.acct)
	for _, key := range keys {
		cs := r.compiled.Steps[key]
		now := r.orch.clock.Now().UTC()
		if err := r.persistAndEmit(pCtx, cs, waveIdx, prodcap.StepRunSkipped, 1, reason, "", errCode, &now, &now, ""); err != nil {
			return err
		}
		r.recordOutcome(StepOutcome{
			StepID:     cs.Spec.ID,
			StepKey:    cs.Spec.StepKey,
			Title:      cs.Spec.Title,
			StepOrder:  cs.Spec.StepOrder,
			Status:     prodcap.StepRunSkipped,
			Attempt:    1,
			Summary:    reason,
			ErrorCode:  errCode,
			StartedAt:  &now,
			FinishedAt: &now,
		})
	}
	return nil
}

func (r *dagRun) markStepFailed(
	ctx context.Context,
	cs *CompiledStep,
	waveIdx, attempt int,
	errCode, notice, batchID string,
	startedAt, finishedAt time.Time,
) error {
	cleanNotice := scrubSecretText(notice, r.execCtx.KnownSecrets)
	if err := r.persistAndEmit(nonCanceledPersistCtx(ctx, r.acct), cs, waveIdx, prodcap.StepRunFailed, attempt, cleanNotice, "", errCode, &startedAt, &finishedAt, batchID); err != nil {
		return err
	}
	r.recordOutcome(StepOutcome{
		StepID:        cs.Spec.ID,
		StepKey:       cs.Spec.StepKey,
		Title:         cs.Spec.Title,
		StepOrder:     cs.Spec.StepOrder,
		Status:        prodcap.StepRunFailed,
		Attempt:       attempt,
		Summary:       cleanNotice,
		ErrorCode:     errCode,
		FailureNotice: cleanNotice,
		StartedAt:     &startedAt,
		FinishedAt:    &finishedAt,
	})
	if cs.OnFailure == prodcap.StepFailureAbort {
		r.aborted.Store(true)
	}
	return nil
}

func (r *dagRun) executeWave(ctx context.Context, waveIdx int, waveKeys []string) error {
	if r.aborted.Load() || ctx.Err() != nil {
		code, reason := "aborted_by_upstream", "Skipped because an earlier step failed with on_failure=abort."
		if ctx.Err() != nil && !r.aborted.Load() {
			code, reason = "cancelled", "Skipped because execution context was cancelled."
		}
		return r.skipKeys(ctx, waveIdx, waveKeys, code, reason)
	}

	eligibleKeys, err := r.evaluateWaveConditions(ctx, waveIdx, waveKeys)
	if err != nil {
		return err
	}
	if r.aborted.Load() {
		return r.skipKeys(ctx, waveIdx, eligibleKeys, "aborted_by_upstream", "Skipped because a sibling step failed with on_failure=abort.")
	}

	readyKeys, pendingKeys, pendingItems, err := r.evaluateWavePolicy(ctx, waveIdx, eligibleKeys)
	if err != nil {
		return err
	}

	if len(pendingItems) > 0 {
		if r.aborted.Load() {
			if err := r.skipKeys(ctx, waveIdx, pendingKeys, "aborted_by_upstream", "Skipped because a sibling step failed with on_failure=abort."); err != nil {
				return err
			}
		} else {
			approvedKeys, batchErr := r.resolveWaveBatchApprovals(ctx, waveIdx, pendingKeys, pendingItems)
			if batchErr != nil {
				return batchErr
			}
			readyKeys = append(readyKeys, approvedKeys...)
		}
	}

	sortWaveKeys(readyKeys, r.compiled.Steps)
	if r.aborted.Load() {
		return r.skipKeys(ctx, waveIdx, readyKeys, "aborted_by_upstream", "Skipped because a sibling step failed with on_failure=abort.")
	}

	return r.executeReadySteps(ctx, waveIdx, readyKeys)
}

func (r *dagRun) evaluateWaveConditions(ctx context.Context, waveIdx int, waveKeys []string) ([]string, error) {
	priorSnap := r.snapshotOutcomes()
	var priorFailed, priorDone int
	for _, out := range priorSnap {
		switch out.Status {
		case prodcap.StepRunFailed:
			priorFailed++
		case prodcap.StepRunDone:
			priorDone++
		}
	}

	eligible := make([]string, 0, len(waveKeys))
	for _, key := range waveKeys {
		cs := r.compiled.Steps[key]
		if cs.Condition == nil {
			eligible = append(eligible, key)
			continue
		}
		matched, evalErr := cs.EvaluateCondition(ctx, ConditionEvalInput{
			AccountID:   r.acct,
			BotID:       r.botID,
			RoutineID:   r.req.RoutineID,
			FireID:      r.req.FireID,
			Inputs:      r.req.Inputs,
			Steps:       priorSnap,
			HasFailures: priorFailed > 0,
			FailedCount: priorFailed,
			DoneCount:   priorDone,
		}, DefaultConditionEvalBudget)
		if evalErr != nil {
			now := r.orch.clock.Now().UTC()
			if err := r.markStepFailed(ctx, cs, waveIdx, 1, "condition_eval_error", evalErr.Error(), "", now, now); err != nil {
				return nil, err
			}
			continue
		}
		if !matched {
			if err := r.skipKeys(ctx, waveIdx, []string{key}, "condition_false", "Skipped because condition_cel evaluated to false."); err != nil {
				return nil, err
			}
			continue
		}
		eligible = append(eligible, key)
	}
	return eligible, nil
}

func (r *dagRun) currentExecMeta() stepExecMeta {
	return stepExecMeta{
		AccountID:      r.acct,
		BotID:          r.botID,
		ConversationID: r.execCtx.ConversationID,
		RoutineID:      r.req.RoutineID,
		FireID:         r.req.FireID,
		RunID:          r.runID,
		PolicyMode:     r.policyMode,
		Tainted:        r.runTainted.Load(),
		KnownSecrets:   r.execCtx.KnownSecrets,
	}
}

func (r *dagRun) evaluateWavePolicy(
	ctx context.Context,
	waveIdx int,
	eligibleKeys []string,
) (readyKeys, pendingKeys []string, pendingItems []BatchedApprovalItem, err error) {
	meta := r.currentExecMeta()
	readyKeys = make([]string, 0, len(eligibleKeys))

	for _, key := range eligibleKeys {
		cs := r.compiled.Steps[key]
		verdict := r.gate.EvaluateStep(ctx, meta, cs)
		if verdict.Denied {
			now := r.orch.clock.Now().UTC()
			notice := firstNonEmptyStr(verdict.DenyReason, "Blocked by policy gate.")
			if pErr := r.markStepFailed(ctx, cs, waveIdx, 1, verdict.ErrorCode, notice, "", now, now); pErr != nil {
				return nil, nil, nil, pErr
			}
			continue
		}
		if len(verdict.PendingItems) > 0 {
			pendingKeys = append(pendingKeys, key)
			pendingItems = append(pendingItems, verdict.PendingItems...)
			continue
		}
		readyKeys = append(readyKeys, key)
	}
	return readyKeys, pendingKeys, pendingItems, nil
}

func (r *dagRun) resolveWaveBatchApprovals(
	ctx context.Context,
	waveIdx int,
	pendingKeys []string,
	pendingItems []BatchedApprovalItem,
) ([]string, error) {
	for _, key := range pendingKeys {
		cs := r.compiled.Steps[key]
		now := r.orch.clock.Now().UTC()
		if err := r.persistAndEmit(ctx, cs, waveIdx, prodcap.StepRunWaitingApproval, 1, "Waiting for batched human approval.", "", "", &now, nil, ""); err != nil {
			return nil, err
		}
	}

	batchCtx, batchSpan := r.orch.tracer.Start(ctx, "routine.dag.batch_approval", trace.WithAttributes(
		attribute.String("account_id", r.acct),
		attribute.String("routine_id", r.req.RoutineID),
		attribute.String("fire_id", r.req.FireID),
		attribute.Int("wave_index", waveIdx),
		attribute.Int("batch_items", len(pendingItems)),
	))
	card, resolutions := r.gate.ResolveBatch(batchCtx, r.currentExecMeta(), pendingItems)
	batchSpan.SetAttributes(attribute.String("batch_id", card.BatchID))
	batchSpan.End()

	deniedByStep := make(map[string]batchItemResolution)
	for _, res := range resolutions {
		if !res.Allowed {
			if _, exists := deniedByStep[res.Item.StepKey]; !exists {
				deniedByStep[res.Item.StepKey] = res
			}
		}
	}

	approvedKeys := make([]string, 0, len(pendingKeys))
	for _, key := range pendingKeys {
		cs := r.compiled.Steps[key]
		if failRes, blocked := deniedByStep[key]; blocked {
			now := r.orch.clock.Now().UTC()
			notice := firstNonEmptyStr(failRes.Reason, "Approval denied.")
			if err := r.markStepFailed(ctx, cs, waveIdx, 1, failRes.ErrorCode, notice, card.BatchID, now, now); err != nil {
				return nil, err
			}
			continue
		}
		approvedKeys = append(approvedKeys, key)
	}
	return approvedKeys, nil
}

func (r *dagRun) executeReadySteps(ctx context.Context, waveIdx int, readyKeys []string) error {
	if len(readyKeys) == 0 {
		return nil
	}
	waveCtx, cancelWave := context.WithCancel(ctx)
	defer cancelWave()

	var (
		persistErrMu sync.Mutex
		persistErr   error
	)
	setPersistErr := func(err error) {
		if err == nil {
			return
		}
		persistErrMu.Lock()
		if persistErr == nil {
			persistErr = err
		}
		persistErrMu.Unlock()
	}

	RunWaveBounded(waveCtx, readyKeys, r.maxParallel, func(workerCtx context.Context, stepKey string) {
		cs := r.compiled.Steps[stepKey]
		stepCtx, stepSpan := r.orch.tracer.Start(workerCtx, "routine.dag.step", trace.WithAttributes(
			attribute.String("account_id", r.acct),
			attribute.String("bot_id", r.botID),
			attribute.String("routine_id", r.req.RoutineID),
			attribute.String("fire_id", r.req.FireID),
			attribute.String("step_key", cs.Spec.StepKey),
			attribute.Int("wave_index", waveIdx),
		))
		defer stepSpan.End()

		startedAt := r.orch.clock.Now().UTC()
		if err := r.persistAndEmit(stepCtx, cs, waveIdx, prodcap.StepRunRunning, 1, "", "", "", &startedAt, nil, ""); err != nil {
			setPersistErr(err)
			stepSpan.RecordError(err)
			stepSpan.SetStatus(codes.Error, err.Error())
			return
		}

		var err error
		if cs.IsCompiler {
			err = r.executeCompilerStep(ctx, stepCtx, cancelWave, cs, waveIdx, startedAt, stepSpan)
		} else {
			err = r.executeStandardStep(ctx, stepCtx, cancelWave, cs, waveIdx, startedAt, stepSpan)
		}
		if err != nil {
			setPersistErr(err)
		}
	})

	return persistErr
}

func (r *dagRun) executeCompilerStep(
	parentCtx, stepCtx context.Context,
	cancelWave context.CancelFunc,
	cs *CompiledStep,
	waveIdx int,
	startedAt time.Time,
	stepSpan trace.Span,
) error {
	allSnap := r.snapshotOutcomes()
	list := make([]StepOutcome, 0, len(allSnap))
	for _, out := range allSnap {
		list = append(list, out)
	}

	compCtx, compSpan := r.orch.tracer.Start(stepCtx, "routine.dag.compile_briefing", trace.WithAttributes(
		attribute.String("account_id", r.acct),
		attribute.String("routine_id", r.req.RoutineID),
		attribute.String("fire_id", r.req.FireID),
		attribute.String("step_key", cs.Spec.StepKey),
	))
	cb, compErr := r.orch.compiler.Compile(compCtx, BriefingInput{
		AccountID:      r.acct,
		RoutineID:      r.req.RoutineID,
		FireID:         r.req.FireID,
		Status:         prodcap.StepRunDone,
		Template:       r.briefingTemplate,
		ExcludeStepKey: cs.Spec.StepKey,
		Outcomes:       list,
		KnownSecrets:   r.execCtx.KnownSecrets,
	})
	compSpan.End()

	finishedAt := r.orch.clock.Now().UTC()
	usageOutcome := UsageOutcomeOK
	if compErr != nil {
		usageOutcome = UsageOutcomeError
	}
	r.orch.recordStepUsage(nonCanceledPersistCtx(parentCtx, r.acct), r.acct, r.botID, r.req.RoutineID, r.req.FireID, r.routineRunID, r.runID, r.hostedBy, cs, usageOutcome, startedAt, finishedAt, 0)

	if compErr != nil {
		stepSpan.SetStatus(codes.Error, "briefing_compile_error")
		if err := r.markStepFailed(parentCtx, cs, waveIdx, 1, "briefing_compile_error", compErr.Error(), "", startedAt, finishedAt); err != nil {
			return err
		}
		if cs.OnFailure == prodcap.StepFailureAbort {
			cancelWave()
		}
		return nil
	}

	r.briefingMu.Lock()
	r.compiledResult = cb
	r.briefingDone.Store(true)
	r.briefingMu.Unlock()

	if err := r.persistAndEmit(nonCanceledPersistCtx(parentCtx, r.acct), cs, waveIdx, prodcap.StepRunDone, 1, cb.Summary, cb.BlobSHA, "", &startedAt, &finishedAt, ""); err != nil {
		return err
	}
	r.recordOutcome(StepOutcome{
		StepID:     cs.Spec.ID,
		StepKey:    cs.Spec.StepKey,
		Title:      cs.Spec.Title,
		StepOrder:  cs.Spec.StepOrder,
		Status:     prodcap.StepRunDone,
		Attempt:    1,
		Summary:    cb.Summary,
		BlobSHA:    cb.BlobSHA,
		StartedAt:  &startedAt,
		FinishedAt: &finishedAt,
	})
	r.orch.emitEvent(nonCanceledPersistCtx(parentCtx, r.acct), DAGEvent{
		Type:            EventRoutineDAGBriefingCompiled,
		AccountID:       r.acct,
		BotID:           r.botID,
		RoutineID:       r.req.RoutineID,
		FireID:          r.req.FireID,
		StepID:          cs.Spec.ID,
		StepKey:         cs.Spec.StepKey,
		Status:          prodcap.StepRunDone,
		WaveIndex:       waveIdx,
		BriefingBlobSHA: cb.BlobSHA,
		StepsTotal:      len(r.compiled.Order),
		OccurredAt:      finishedAt,
	})
	return nil
}

func (r *dagRun) executeStandardStep(
	parentCtx, stepCtx context.Context,
	cancelWave context.CancelFunc,
	cs *CompiledStep,
	waveIdx int,
	startedAt time.Time,
	stepSpan trace.Span,
) error {
	allSnap := r.snapshotOutcomes()
	depSnap := make(map[string]StepOutcome, len(cs.Spec.DependsOn))
	for _, dep := range cs.Spec.DependsOn {
		if out, ok := allSnap[dep]; ok {
			depSnap[dep] = out
		}
	}

	maxAttempts := cs.Retry.MaxAttempts
	if maxAttempts < 1 {
		maxAttempts = 1
	}

	var (
		execOut      StepExecutionOutput
		lastErr      error
		lastErrCode  string
		finalAttempt int
		succeeded    bool
		usedFallback bool
	)

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		finalAttempt = attempt
		if attempt > 1 {
			if err := r.persistAndEmit(stepCtx, cs, waveIdx, prodcap.StepRunRunning, attempt, "", "", "", &startedAt, nil, ""); err != nil {
				return err
			}
		}

		attemptCtx, cancelAttempt := withStepTimeout(stepCtx, r.orch.clock, cs.Timeout)
		out, execErr := r.orch.executor.ExecuteStep(attemptCtx, StepExecutionInput{
			AccountID:         r.acct,
			BotID:             r.botID,
			RoutineID:         r.req.RoutineID,
			FireID:            r.req.FireID,
			RunID:             r.runID,
			Step:              cloneStepSpec(cs.Spec),
			Attempt:           attempt,
			MaxAttempts:       maxAttempts,
			Inputs:            cloneAnyMap(r.req.Inputs),
			DependencyOutputs: depSnap,
			AllOutcomes:       allSnap,
			Tainted:           r.runTainted.Load(),
		})
		timedOut := errors.Is(execErr, context.DeadlineExceeded) || errors.Is(context.Cause(attemptCtx), context.DeadlineExceeded)
		cancelAttempt()

		if execErr == nil {
			execOut = out
			succeeded = true
			break
		}

		lastErr = execErr
		lastErrCode = classifyStepErrorCode(execErr, timedOut, stepCtx.Err() != nil)

		if attempt >= maxAttempts || !isStepErrorRetryable(execErr, stepCtx.Err() != nil) || !cs.Retry.AllowsErrorCode(lastErrCode) {
			break
		}

		if delay := cs.Retry.DelayForAttempt(attempt); delay > 0 {
			if waitErr := waitWithClock(stepCtx, r.orch.clock, delay); waitErr != nil {
				lastErr = waitErr
				lastErrCode = "cancelled"
				break
			}
		}
	}

	if !succeeded && cs.OnFailure == prodcap.StepFailureFallback && stepCtx.Err() == nil {
		fbSpec, _ := cs.Spec.ToolOrPrompt["fallback"].(map[string]any)
		fbCtx, cancelFB := withStepTimeout(stepCtx, r.orch.clock, cs.Timeout)
		fbOut, fbErr := r.orch.executor.ExecuteStep(fbCtx, StepExecutionInput{
			AccountID:         r.acct,
			BotID:             r.botID,
			RoutineID:         r.req.RoutineID,
			FireID:            r.req.FireID,
			RunID:             r.runID,
			Step:              cloneStepSpec(cs.Spec),
			Attempt:           finalAttempt,
			MaxAttempts:       maxAttempts,
			IsFallback:        true,
			FallbackSpec:      cloneAnyMap(fbSpec),
			Inputs:            cloneAnyMap(r.req.Inputs),
			DependencyOutputs: depSnap,
			AllOutcomes:       allSnap,
			Tainted:           r.runTainted.Load(),
		})
		fbTimedOut := errors.Is(fbErr, context.DeadlineExceeded) || errors.Is(context.Cause(fbCtx), context.DeadlineExceeded)
		cancelFB()

		if fbErr == nil {
			execOut = fbOut
			succeeded = true
			usedFallback = true
		} else {
			lastErr = fbErr
			lastErrCode = classifyStepErrorCode(fbErr, fbTimedOut, stepCtx.Err() != nil)
		}
	}

	finishedAt := r.orch.clock.Now().UTC()
	usageOutcome := UsageOutcomeOK
	if !succeeded {
		if lastErrCode == "cancelled" {
			usageOutcome = UsageOutcomeCancelled
		} else {
			usageOutcome = UsageOutcomeError
		}
	}
	r.orch.recordStepUsage(nonCanceledPersistCtx(parentCtx, r.acct), r.acct, r.botID, r.req.RoutineID, r.req.FireID, r.routineRunID, r.runID, r.hostedBy, cs, usageOutcome, startedAt, finishedAt, execOut.CostMicros)

	if succeeded {
		cleanSummary := scrubSecretText(strings.TrimSpace(execOut.Summary), r.execCtx.KnownSecrets)
		untrusted, untrustedSrc := detectStepUntrusted(cs, execOut)
		if untrusted {
			r.runTainted.Store(true)
			if r.orch.taint != nil && r.runID != "" {
				toolName := ""
				if len(cs.SideEffects) > 0 {
					toolName = cs.SideEffects[0].Call.Name
				}
				_, _ = r.orch.taint.RecordToolResult(nonCanceledPersistCtx(parentCtx, r.acct), taint.ToolObservation{
					AccountID: r.acct,
					BotID:     r.botID,
					RunID:     r.runID,
					ToolName:  toolName,
					Source:    untrustedSrc,
					Untrusted: true,
				})
			}
		}

		if err := r.persistAndEmit(nonCanceledPersistCtx(parentCtx, r.acct), cs, waveIdx, prodcap.StepRunDone, finalAttempt, cleanSummary, execOut.BlobSHA, "", &startedAt, &finishedAt, ""); err != nil {
			return err
		}
		r.recordOutcome(StepOutcome{
			StepID:       cs.Spec.ID,
			StepKey:      cs.Spec.StepKey,
			Title:        cs.Spec.Title,
			StepOrder:    cs.Spec.StepOrder,
			Status:       prodcap.StepRunDone,
			Attempt:      finalAttempt,
			Summary:      cleanSummary,
			BlobSHA:      execOut.BlobSHA,
			UsedFallback: usedFallback,
			Untrusted:    untrusted,
			Source:       firstNonEmptyStr(execOut.Source, string(untrustedSrc)),
			Data:         cloneAnyMap(execOut.Data),
			StartedAt:    &startedAt,
			FinishedAt:   &finishedAt,
		})
		return nil
	}

	stepSpan.SetStatus(codes.Error, lastErrCode)
	if err := r.markStepFailed(parentCtx, cs, waveIdx, finalAttempt, lastErrCode, errorMessageOrDefault(lastErr, "step execution failed"), "", startedAt, finishedAt); err != nil {
		return err
	}
	if cs.OnFailure == prodcap.StepFailureAbort {
		cancelWave()
	}
	return nil
}

func (r *dagRun) finalize(ctx context.Context) (prodcap.DAGExecutionSummary, error) {
	finalSnap := r.snapshotOutcomes()
	var stepsDone, stepsFailed, stepsSkipped int
	allList := make([]StepOutcome, 0, len(finalSnap))
	finalStepRuns := make([]prodcap.StepRunRecord, 0, len(r.compiled.Order))

	for _, key := range r.compiled.Order {
		out, ok := finalSnap[key]
		if !ok {
			continue
		}
		allList = append(allList, out)
		switch out.Status {
		case prodcap.StepRunDone:
			stepsDone++
		case prodcap.StepRunFailed:
			stepsFailed++
		case prodcap.StepRunSkipped:
			stepsSkipped++
		}
		finalStepRuns = append(finalStepRuns, prodcap.StepRunRecord{
			ID:            r.stepRunIDs[key],
			AccountID:     r.acct,
			FireID:        r.req.FireID,
			RoutineID:     r.req.RoutineID,
			StepID:        out.StepID,
			StepKey:       out.StepKey,
			Status:        out.Status,
			Attempt:       out.Attempt,
			OutputBlobSHA: out.BlobSHA,
			OutputSummary: out.Summary,
			ErrorCode:     out.ErrorCode,
			StartedAt:     out.StartedAt,
			FinishedAt:    out.FinishedAt,
		})
	}

	overallStatus := prodcap.StepRunDone
	if r.aborted.Load() || ctx.Err() != nil || (stepsFailed > 0 && stepsDone == 0) {
		overallStatus = prodcap.StepRunFailed
	}

	persistCtx := nonCanceledPersistCtx(ctx, r.acct)
	if !r.briefingDone.Load() {
		compCtx, compSpan := r.orch.tracer.Start(persistCtx, "routine.dag.compile_briefing", trace.WithAttributes(
			attribute.String("account_id", r.acct),
			attribute.String("routine_id", r.req.RoutineID),
			attribute.String("fire_id", r.req.FireID),
		))
		cb, compErr := r.orch.compiler.Compile(compCtx, BriefingInput{
			AccountID:    r.acct,
			RoutineID:    r.req.RoutineID,
			FireID:       r.req.FireID,
			Status:       overallStatus,
			Template:     r.briefingTemplate,
			Outcomes:     allList,
			KnownSecrets: r.execCtx.KnownSecrets,
		})
		compSpan.End()
		if compErr != nil {
			return prodcap.DAGExecutionSummary{}, compErr
		}
		r.briefingMu.Lock()
		r.compiledResult = cb
		r.briefingDone.Store(true)
		r.briefingMu.Unlock()

		r.orch.emitEvent(persistCtx, DAGEvent{
			Type:            EventRoutineDAGBriefingCompiled,
			AccountID:       r.acct,
			BotID:           r.botID,
			RoutineID:       r.req.RoutineID,
			FireID:          r.req.FireID,
			Status:          overallStatus,
			BriefingBlobSHA: cb.BlobSHA,
			StepsTotal:      len(r.compiled.Order),
			StepsDone:       stepsDone,
			StepsFailed:     stepsFailed,
			StepsSkipped:    stepsSkipped,
			OccurredAt:      cb.CompiledAt,
		})
	}

	r.briefingMu.Lock()
	finalBriefing := r.compiledResult
	r.briefingMu.Unlock()

	summary := prodcap.DAGExecutionSummary{
		FireID:          r.req.FireID,
		RoutineID:       r.req.RoutineID,
		Status:          overallStatus,
		StepsTotal:      len(r.compiled.Order),
		StepsDone:       stepsDone,
		StepsFailed:     stepsFailed,
		StepsSkipped:    stepsSkipped,
		BriefingBlobSHA: finalBriefing.BlobSHA,
		BriefingSummary: finalBriefing.Summary,
		StepRuns:        finalStepRuns,
	}

	metricResult := "ok"
	if overallStatus == prodcap.StepRunFailed {
		metricResult = "failed"
	} else if stepsFailed > 0 {
		metricResult = "partial_failure"
	}
	r.orch.recordFireMetric(persistCtx, metricResult)

	if r.orch.logger != nil {
		r.orch.logger.InfoContext(persistCtx, "rtn.cap_rtn_orchestrator",
			slog.String("account_id", r.acct),
			slog.String("bot_id", r.botID),
			slog.String("routine_id", r.req.RoutineID),
			slog.String("fire_id", r.req.FireID),
			slog.String("run_id", r.runID),
			slog.String("status", string(overallStatus)),
			slog.Int("steps_total", summary.StepsTotal),
			slog.Int("steps_done", summary.StepsDone),
			slog.Int("steps_failed", summary.StepsFailed),
			slog.Int("steps_skipped", summary.StepsSkipped),
			slog.Int("waves_total", len(r.compiled.Waves)),
		)
	}

	if ctx.Err() != nil {
		return summary, ctx.Err()
	}
	return summary, nil
}

func (o *Orchestrator) emitEvent(ctx context.Context, ev DAGEvent) {
	if o.events == nil {
		return
	}
	if err := o.events.PublishEvent(ctx, ev); err != nil && o.logger != nil {
		o.logger.WarnContext(ctx, "rtn.cap_rtn_orchestrator.event_failed",
			slog.String("account_id", ev.AccountID),
			slog.String("routine_id", ev.RoutineID),
			slog.String("fire_id", ev.FireID),
			slog.String("event_type", ev.Type),
		)
	}
}

func (o *Orchestrator) recordFireMetric(ctx context.Context, result string) {
	// Zero entity IDs on metric attributes (OBSERVABILITY.md cardinality budget).
	o.routineFires.Add(ctx, 1,
		attribute.String("result", result),
		attribute.String("trigger_kind", "dag"),
	)
}

func (o *Orchestrator) recordStepUsage(
	ctx context.Context,
	accountID, botID, routineID, fireID, routineRunID, runID, hostedBy string,
	cs *CompiledStep,
	outcome string,
	startedAt, finishedAt time.Time,
	explicitCostMicros int64,
) {
	if o.usage == nil {
		return
	}
	elapsed := finishedAt.Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	latencyMS := elapsed.Milliseconds()
	secs := int64(math.Ceil(elapsed.Seconds()))
	if secs < 0 {
		secs = 0
	}
	costMicros := explicitCostMicros
	if costMicros <= 0 {
		costMicros = o.defaultStepCostMicros
	}
	rec := StepUsageRecord{
		AccountID:        accountID,
		BotID:            botID,
		RoutineID:        routineID,
		FireID:           fireID,
		RoutineRunID:     routineRunID,
		RunID:            runID,
		StepID:           cs.Spec.ID,
		StepKey:          cs.Spec.StepKey,
		StepIndex:        cs.Index,
		Kind:             UsageKindRoutine,
		CallKind:         CallKindResource,
		Provider:         UsageProviderHugoCloud,
		HostedBy:         hostedBy,
		SKU:              RoutineStepSKU,
		UnitKind:         UsageUnitKindExecution,
		Quantity:         1,
		Seconds:          secs,
		LatencyMS:        latencyMS,
		Outcome:          outcome,
		BilledCostMicros: costMicros,
		IdempotencyKey:   RoutineStepUsageIdempotencyKey(fireID, cs.Spec.StepKey),
		At:               finishedAt,
	}
	receipt, err := o.usage.RecordRoutineStepUsage(ctx, rec)
	if err != nil {
		if o.logger != nil {
			o.logger.WarnContext(ctx, "rtn.cap_rtn_orchestrator.usage_failed",
				slog.String("account_id", accountID),
				slog.String("routine_id", routineID),
				slog.String("fire_id", fireID),
				slog.String("step_key", cs.Spec.StepKey),
			)
		}
		return
	}
	if em, ok := o.usage.(usageLogEmitter); !ok || !em.emitsUsageLog() {
		logUsageRecorded(ctx, o.logger, receipt.Record, receipt.Duplicate)
	}
}

func withStepTimeout(parent context.Context, clk ports.Clock, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return context.WithCancel(parent)
	}
	if _, isReal := clk.(ports.RealClock); isReal || clk == nil {
		return context.WithTimeout(parent, timeout)
	}
	ctx, cancel := context.WithCancelCause(parent)
	timerCh := clk.After(timeout)
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
		case <-timerCh:
			cancel(context.DeadlineExceeded)
		}
	}()
	return ctx, func() {
		cancel(nil)
		<-done
	}
}

func waitWithClock(ctx context.Context, clk ports.Clock, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if _, isReal := clk.(ports.RealClock); isReal || clk == nil {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-clk.After(d):
		return nil
	}
}

func classifyStepErrorCode(err error, timedOut, parentCanceled bool) string {
	if timedOut {
		return "step_timeout"
	}
	if parentCanceled || errors.Is(err, context.Canceled) {
		return "cancelled"
	}
	var sf *StepFailureError
	if errors.As(err, &sf) && strings.TrimSpace(sf.Code) != "" {
		return strings.TrimSpace(sf.Code)
	}
	if errors.Is(err, audit.ErrAuditUnavailable) {
		return audit.ErrCodeAuditUnavailable
	}
	return "step_failed"
}

func isStepErrorRetryable(err error, parentCanceled bool) bool {
	if parentCanceled || errors.Is(err, context.Canceled) {
		return false
	}
	var sf *StepFailureError
	if errors.As(err, &sf) {
		return sf.Retryable
	}
	return true
}

func detectStepUntrusted(cs *CompiledStep, out StepExecutionOutput) (bool, taint.Source) {
	if out.Untrusted {
		if src := taint.Source(strings.TrimSpace(out.Source)); src.IsUntrusted() {
			return true, src
		}
		return true, taint.SourceExternal
	}
	for _, eff := range cs.SideEffects {
		if src, untrusted := taint.ClassifyTool(eff.Call.Name); untrusted {
			return true, src
		}
	}
	return false, taint.SourceTrustedTool
}

func errorMessageOrDefault(err error, fallback string) string {
	if err == nil {
		return fallback
	}
	if s := strings.TrimSpace(err.Error()); s != "" {
		return s
	}
	return fallback
}

func nonCanceledPersistCtx(ctx context.Context, accountID string) context.Context {
	if ctx != nil && ctx.Err() == nil {
		return ctx
	}
	return ports.WithAccount(context.WithoutCancel(ctx), accountID)
}
