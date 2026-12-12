package selection

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const logEventName = "eng.cap_mdl_runtime"

// CloudRunRequest carries the Step 2A payload sent to hugo-cloud for a
// cloud-scoped selection decision (F22).
type CloudRunRequest struct {
	AccountID      string                     `json:"account_id"`
	BotID          string                     `json:"bot_id"`
	ConversationID string                     `json:"conversation_id"`
	ActorUserID    string                     `json:"actor_user_id"`
	SelectionID    string                     `json:"selection_id"`
	Decision       modelselect.SelectDecision `json:"decision"`
	Selection      modelselect.ModelSelection `json:"selection"`
	// PromptPayload is nil on the normal staged path (zero prompt re-upload)
	// and populated only when staging was skipped or during the single
	// transparent fallback retry after 410 stage_expired.
	PromptPayload  []byte `json:"prompt_payload,omitempty"`
	ContentType    string `json:"content_type,omitempty"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	RetryFallback  bool   `json:"retry_fallback,omitempty"`
}

// LogValue redacts PromptPayload so prompt content never leaks into logs.
func (r CloudRunRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", r.AccountID),
		slog.String("bot_id", r.BotID),
		slog.String("conversation_id", r.ConversationID),
		slog.String("selection_id", r.SelectionID),
		slog.Bool("retry_fallback", r.RetryFallback),
		slog.Int("payload_bytes", len(r.PromptPayload)),
		slog.String("prompt_payload", "[REDACTED]"),
	)
}

// CloudRunResult summarizes the outcome returned by hugo-cloud Step 2A.
type CloudRunResult struct {
	RunID          string `json:"run_id"`
	ConversationID string `json:"conversation_id"`
	SelectionID    string `json:"selection_id"`
	ResolvedModel  string `json:"resolved_model,omitempty"`
	Status         string `json:"status,omitempty"`
}

// CloudRunExecutor executes Step 2A on hugo-cloud (F22).
type CloudRunExecutor interface {
	ExecuteCloudRun(ctx context.Context, req CloudRunRequest) (*CloudRunResult, error)
}

// StagedSelectionEvictor evicts a previously staged cloud prompt entry
// (DELETE /api/v1/inference/selections/{selectionId}) when a run executes locally.
type StagedSelectionEvictor interface {
	EvictStagedSelection(ctx context.Context, selectionID string) error
}

// StagedSelectionEvictorFunc adapts a function to StagedSelectionEvictor.
type StagedSelectionEvictorFunc func(ctx context.Context, selectionID string) error

// EvictStagedSelection invokes f.
func (f StagedSelectionEvictorFunc) EvictStagedSelection(ctx context.Context, selectionID string) error {
	return f(ctx, selectionID)
}

// EvictorFromStageStore wraps a modelselect.StagedPromptStore as a StagedSelectionEvictor.
func EvictorFromStageStore(store modelselect.StagedPromptStore) StagedSelectionEvictor {
	if store == nil {
		return nil
	}
	return StagedSelectionEvictorFunc(func(ctx context.Context, selectionID string) error {
		return store.Evict(ctx, selectionID)
	})
}

// LocalRunExecutor executes a local model turn through internal/agent/loop
// (implemented directly by *loop.Runner or a parked-run adapter).
type LocalRunExecutor interface {
	Execute(ctx context.Context, run *loop.Run) (*loop.RunResult, error)
}

// LocalRunExecutorFunc adapts a function to LocalRunExecutor.
type LocalRunExecutorFunc func(ctx context.Context, run *loop.Run) (*loop.RunResult, error)

// Execute invokes f.
func (f LocalRunExecutorFunc) Execute(ctx context.Context, run *loop.Run) (*loop.RunResult, error) {
	return f(ctx, run)
}

// NewParkManagerExecutor adapts a policy/audit/checkpoint-wired *park.Manager
// to LocalRunExecutor so local:* turns preserve pinned selection metadata and
// park cleanly on waiting_approval / waiting_user.
func NewParkManagerExecutor(mgr *park.Manager) LocalRunExecutor {
	if mgr == nil {
		return nil
	}
	return LocalRunExecutorFunc(func(ctx context.Context, run *loop.Run) (*loop.RunResult, error) {
		pr, err := mgr.Execute(ctx, run)
		if pr == nil {
			return nil, err
		}
		var pinned *loop.PinnedSelection
		if run != nil {
			pinned = run.PinnedSelection.Clone()
		}
		return &loop.RunResult{
			RunID:           pr.RunID,
			Status:          pr.Status,
			Steps:           pr.Steps,
			Usage:           pr.Usage,
			FinalMessage:    pr.FinalMessage,
			ErrorCode:       pr.ErrorCode,
			Duration:        pr.Duration,
			PinnedSelection: pinned,
		}, err
	})
}

// LocalEngineRegistry resolves local catalogs, model metadata, and drivers via ENG-CATALOG
// (implemented directly by *registry.Registry).
type LocalEngineRegistry interface {
	CatalogLister
	LookupModel(ctx context.Context, ref registry.ModelRef) (registry.EngineCatalog, ports.ModelInfo, error)
	For(ref registry.ModelRef) (ports.Driver, error)
}

// OrchestratorConfig wires dependencies for the local hugod F22 selection orchestrator.
type OrchestratorConfig struct {
	// Registry supplies local ENG-CATALOG engines, capabilities, and drivers
	// wired to local ports.Secrets.
	Registry LocalEngineRegistry

	// Policies reads locally synced SQLite account_model_policies fail-closed.
	// Required so offline policy enforcement can never be bypassed.
	Policies modelselect.AccountModelPolicyRepo

	// CloudSelector executes F22 Step 1 (selectRunModel) on hugo-cloud.
	// May be nil for offline/local-only setups (policy enforcement and manual
	// local:* fast-path continue working; cloud selection fails closed).
	CloudSelector modelselect.ModelSelector

	// CloudRunner executes F22 Step 2A on hugo-cloud by {selection_id}.
	CloudRunner CloudRunExecutor

	// Evictor invokes DELETE /api/v1/inference/selections/{selectionId} when
	// local execution supersedes a staged cloud entry.
	Evictor StagedSelectionEvictor

	// StageStore optionally supplies eviction via EvictorFromStageStore when Evictor is nil.
	StageStore modelselect.StagedPromptStore

	// LocalRunner executes F22 Step 2B turns through internal/agent/loop or park.Manager.
	LocalRunner LocalRunExecutor

	// LocalRunnerResolver optionally resolves the LocalRunExecutor lazily at
	// execution time (after all composition-root registrars have completed).
	LocalRunnerResolver func() LocalRunExecutor

	// Receipts optionally persists non-content SelectionReceipt rows locally.
	Receipts modelselect.SelectionReceiptRepo

	// Clock supplies wall timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger receives structured eng.cap_mdl_runtime outcome events (zero prompt text or secrets).
	Logger *slog.Logger

	// IDGenerator optionally overrides minted conversation_id / selection_id values in tests.
	IDGenerator func(prefix string) string
}

// ExecuteRequest carries inputs to Orchestrator.Execute (F22).
type ExecuteRequest struct {
	AccountID              string
	BotID                  string
	ConversationID         string
	ActorUserID            string
	ActorRole              string
	Selection              modelselect.ModelSelection
	TaskExcerpt            string
	PromptPayload          []byte
	ContentType            string
	Hints                  modelselect.PromptHints
	StageTTL               time.Duration
	IdempotencyKey         string
	DisablePromptStaging   bool
	ForceCloudSelect       bool
	PriorStagedSelectionID string

	// LocalRun carries the loop.Run template used when execution resolves to a
	// local:* target (History, Soul, Memory, ExtraTools, Secrets, Metadata, etc.).
	LocalRun loop.Run
}

// LogValue redacts PromptPayload and TaskExcerpt so prompt content never leaks into logs.
func (r ExecuteRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", r.AccountID),
		slog.String("bot_id", r.BotID),
		slog.String("conversation_id", r.ConversationID),
		slog.String("actor_user_id", r.ActorUserID),
		slog.String("mode", string(r.Selection.Mode)),
		slog.Int("payload_bytes", len(r.PromptPayload)),
		slog.String("prompt_payload", "[REDACTED]"),
		slog.String("task_excerpt", "[REDACTED]"),
	)
}

// ExecuteResult summarizes the outcome of Orchestrator.Execute.
type ExecuteResult struct {
	Decision            modelselect.SelectDecision
	PinnedSelection     loop.PinnedSelection
	CloudResult         *CloudRunResult
	LocalResult         *loop.RunResult
	StageExpiredRetried bool
	FastPath            bool
	EvictedSelectionIDs []string
}

// Orchestrator coordinates hybrid cloud/local BYOK model selection on hugod (F22).
type Orchestrator struct {
	registry      LocalEngineRegistry
	policies      modelselect.AccountModelPolicyRepo
	cloudSelector modelselect.ModelSelector
	cloudRunner   CloudRunExecutor
	evictor       StagedSelectionEvictor

	runnerMu            sync.RWMutex
	localRunner         LocalRunExecutor
	localRunnerResolver func() LocalRunExecutor

	receipts modelselect.SelectionReceiptRepo
	clock    ports.Clock
	logger   *slog.Logger
	idGen    func(prefix string) string
	idSeq    atomic.Uint64
}

// NewOrchestrator constructs a validated Orchestrator.
func NewOrchestrator(cfg OrchestratorConfig) (*Orchestrator, error) {
	if cfg.Policies == nil {
		return nil, fmt.Errorf("%w: account model policy repo is required for fail-closed enforcement", ports.ErrInvalidInput)
	}

	evictor := cfg.Evictor
	if evictor == nil && cfg.StageStore != nil {
		evictor = EvictorFromStageStore(cfg.StageStore)
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}

	o := &Orchestrator{
		registry:            cfg.Registry,
		policies:            cfg.Policies,
		cloudSelector:       cfg.CloudSelector,
		cloudRunner:         cfg.CloudRunner,
		evictor:             evictor,
		localRunner:         cfg.LocalRunner,
		localRunnerResolver: cfg.LocalRunnerResolver,
		receipts:            cfg.Receipts,
		clock:               clk,
		logger:              logger,
		idGen:               cfg.IDGenerator,
	}
	return o, nil
}

// SetLocalRunner attaches or replaces the LocalRunExecutor used for Step 2B
// local:* runs (for example, allowing a downstream hugod registrar to install
// a shared policy/audit/approvals/tools-wired park.Manager or loop.Runner).
func (o *Orchestrator) SetLocalRunner(runner LocalRunExecutor) {
	o.runnerMu.Lock()
	o.localRunner = runner
	o.localRunnerResolver = nil
	o.runnerMu.Unlock()
}

// SetLocalRunnerResolver installs a lazy resolver invoked at execution time
// to obtain the LocalRunExecutor after all startup registrars finish.
func (o *Orchestrator) SetLocalRunnerResolver(fn func() LocalRunExecutor) {
	o.runnerMu.Lock()
	o.localRunnerResolver = fn
	o.runnerMu.Unlock()
}

func (o *Orchestrator) resolveLocalRunner() LocalRunExecutor {
	o.runnerMu.RLock()
	resolver := o.localRunnerResolver
	runner := o.localRunner
	o.runnerMu.RUnlock()

	if resolver != nil {
		if resolved := resolver(); resolved != nil {
			return resolved
		}
	}
	return runner
}

// ListLocalCandidates enumerates non-secret local:* candidates from ENG-CATALOG.
func (o *Orchestrator) ListLocalCandidates(ctx context.Context) ([]modelselect.SelectionCandidate, error) {
	return ListLocalCandidates(ctx, o.registry)
}

// Execute runs the full F22 hybrid selection flow:
//  1. Resolves synced local account_model_policies and validates the requested
//     ModelSelection fail-closed (even offline).
//  2. Takes the zero-cloud-latency fast path for permitted manual local:* picks
//     unless req.ForceCloudSelect is set.
//  3. Otherwise enumerates policy-permitted local:* candidates and calls cloud
//     Step 1 (selectRunModel), minting conversation_id if absent.
//  4. Re-validates the resolved decision fail-closed against local policy.
//  5. Dispatches Step 2A to cloud with {selection_id} only (performing at most
//     one transparent payload retry on 410 stage_expired) OR Step 2B locally via
//     ENG-CATALOG + internal/agent/loop with pinned selection metadata and
//     TurnRequest.Effort, evicting any staged cloud entry first.
func (o *Orchestrator) Execute(ctx context.Context, req ExecuteRequest) (*ExecuteResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	accountID, err := resolveAccountID(ctx, req.AccountID)
	if err != nil {
		return nil, err
	}
	ctx = ports.WithAccount(ctx, accountID)

	botID := strings.TrimSpace(req.BotID)
	if botID == "" {
		return nil, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	actorUserID := strings.TrimSpace(req.ActorUserID)
	if actorUserID == "" {
		return nil, fmt.Errorf("%w: actor_user_id is required", ports.ErrInvalidInput)
	}

	sel := NormalizeSelection(req.Selection)

	// Fail closed on local policy lookup errors so local governance is never bypassed.
	effPolicy, err := o.policies.ResolveEffectivePolicy(ctx, botID, req.ActorRole)
	if err != nil {
		o.logOutcome(ctx, "", "", "policy_lookup_failed", accountID, botID)
		return nil, fmt.Errorf("selection: resolve local account policy: %w", err)
	}

	if err := ValidateSelectionAgainstPolicy(effPolicy, sel); err != nil {
		o.logOutcome(ctx, "", sel.ModelRef, "policy_denied", accountID, botID)
		return nil, err
	}

	// Direct manual local:* fast path without cloud round-trip latency when permitted.
	if !req.ForceCloudSelect {
		if localRef, ok := CanLocalFastPath(effPolicy, sel); ok {
			convID := strings.TrimSpace(req.ConversationID)
			if convID == "" {
				convID = o.mintID("conv")
			}
			effort := modelselect.ClampReasoningEffort(sel.ReasoningEffort, effPolicy.MaxReasoningEffort)
			decision := modelselect.SelectDecision{
				SelectionID:     o.mintID("sel"),
				ConversationID:  convID,
				ModeRequested:   modelselect.SelectionModeManual,
				Target:          localRef.String(),
				ProviderScope:   modelselect.ProviderScopeLocal,
				Provider:        localRef.Provider,
				ModelID:         localRef.Model,
				ReasoningEffort: effort,
				Complexity:      modelselect.ComplexityMedium,
				DecisionSource:  modelselect.DecisionSourceDirect,
				Staged:          false,
			}
			return o.executeLocal(ctx, accountID, botID, actorUserID, req, decision, localRef, true)
		}
	}

	if o.cloudSelector == nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeCloud), "", "cloud_selector_unavailable", accountID, botID)
		return nil, fmt.Errorf("%w: cloud model selector is not configured", ErrUnavailable)
	}

	// Enumerate non-secret local candidates only when policy permits local BYOK.
	var localCandidates []modelselect.SelectionCandidate
	if effPolicy.AllowLocalBYOK && effPolicy.LockMode != modelselect.LockModeCloudAutoOnly && o.registry != nil {
		listed, listErr := ListLocalCandidates(ctx, o.registry)
		if listErr != nil {
			o.logOutcome(ctx, "", "", "catalog_list_failed", accountID, botID)
			return nil, fmt.Errorf("selection: enumerate local candidates: %w", listErr)
		}
		localCandidates = FilterLocalCandidatesByPolicy(listed, effPolicy)
	}

	stagePrompt := !req.DisablePromptStaging && len(req.PromptPayload) > 0
	selectReq := modelselect.SelectRequest{
		BotID:           botID,
		ConversationID:  strings.TrimSpace(req.ConversationID),
		ActorUserID:     actorUserID,
		ActorRole:       strings.TrimSpace(req.ActorRole),
		Selection:       sel,
		TaskExcerpt:     req.TaskExcerpt,
		PromptPayload:   bytes.Clone(req.PromptPayload),
		ContentType:     strings.TrimSpace(req.ContentType),
		Hints:           req.Hints,
		LocalCandidates: localCandidates,
		StagePrompt:     stagePrompt,
		StageTTL:        req.StageTTL,
		IdempotencyKey:  deriveStepIdempotencyKey(req.IdempotencyKey, "select"),
	}

	rawDecision, err := o.cloudSelector.SelectAndStage(ctx, selectReq)
	if err != nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeCloud), "", "cloud_select_failed", accountID, botID)
		return nil, err
	}

	if strings.TrimSpace(rawDecision.ConversationID) == "" {
		if convID := strings.TrimSpace(req.ConversationID); convID != "" {
			rawDecision.ConversationID = convID
		} else {
			rawDecision.ConversationID = o.mintID("conv")
		}
	}
	if strings.TrimSpace(rawDecision.SelectionID) == "" {
		rawDecision.SelectionID = o.mintID("sel")
	}
	if !rawDecision.ModeRequested.Valid() {
		rawDecision.ModeRequested = sel.Mode
	}
	if rawDecision.ProfileID == "" && sel.ProfileID != "" {
		rawDecision.ProfileID = sel.ProfileID
	}

	// Re-validate cloud decision fail-closed against local synced policy.
	decision, parsedTarget, err := ValidateDecisionAgainstPolicy(effPolicy, rawDecision)
	if err != nil {
		if rawDecision.Staged && strings.TrimSpace(rawDecision.SelectionID) != "" {
			_ = o.evictIfNeeded(ctx, rawDecision.SelectionID)
		}
		o.logOutcome(ctx, string(rawDecision.ProviderScope), rawDecision.Target, "decision_policy_denied", accountID, botID)
		return nil, err
	}

	switch parsedTarget.Scope {
	case modelselect.ProviderScopeCloud:
		return o.executeCloud(ctx, accountID, botID, actorUserID, sel, req, decision)
	case modelselect.ProviderScopeLocal:
		return o.executeLocal(ctx, accountID, botID, actorUserID, req, decision, parsedTarget, false)
	default:
		return nil, fmt.Errorf("%w: unsupported provider scope %q", modelselect.ErrModelPolicyViolation, parsedTarget.Scope)
	}
}

func (o *Orchestrator) executeCloud(
	ctx context.Context,
	accountID, botID, actorUserID string,
	sel modelselect.ModelSelection,
	req ExecuteRequest,
	decision modelselect.SelectDecision,
) (*ExecuteResult, error) {
	if o.cloudRunner == nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeCloud), decision.Target, "cloud_runner_unavailable", accountID, botID)
		return nil, fmt.Errorf("%w: cloud run executor is not configured", ErrUnavailable)
	}

	cloudReq := CloudRunRequest{
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: decision.ConversationID,
		ActorUserID:    actorUserID,
		SelectionID:    decision.SelectionID,
		Decision:       decision,
		Selection:      sel,
		ContentType:    strings.TrimSpace(req.ContentType),
		IdempotencyKey: deriveStepIdempotencyKey(req.IdempotencyKey, "exec:"+decision.SelectionID),
		RetryFallback:  false,
	}
	// Step 2A zero-reupload invariant: send {selection_id} alone when staged.
	if !decision.Staged {
		cloudReq.PromptPayload = bytes.Clone(req.PromptPayload)
	}

	res, err := o.cloudRunner.ExecuteCloudRun(ctx, cloudReq)
	retried := false
	if err != nil && decision.Staged && isStageExpiredError(err) {
		// Perform at most ONE transparent fallback retry with the payload.
		retried = true
		o.logOutcome(ctx, string(modelselect.ProviderScopeCloud), decision.Target, "cloud_stage_expired_retry", accountID, botID)

		retryReq := cloudReq
		retryReq.IdempotencyKey = deriveStepIdempotencyKey(req.IdempotencyKey, "retry:"+decision.SelectionID)
		retryReq.PromptPayload = bytes.Clone(req.PromptPayload)
		retryReq.RetryFallback = true

		res, err = o.cloudRunner.ExecuteCloudRun(ctx, retryReq)
	}
	if err != nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeCloud), decision.Target, "cloud_run_failed", accountID, botID)
		return nil, err
	}

	pinned := buildPinnedSelection(decision)
	runID := ""
	if res != nil {
		runID = res.RunID
	}
	o.recordReceiptBestEffort(ctx, accountID, botID, actorUserID, runID, decision)
	o.logOutcome(ctx, string(modelselect.ProviderScopeCloud), decision.Target, "cloud_dispatched", accountID, botID)

	return &ExecuteResult{
		Decision:            decision,
		PinnedSelection:     pinned,
		CloudResult:         res,
		StageExpiredRetried: retried,
	}, nil
}

func (o *Orchestrator) executeLocal(
	ctx context.Context,
	accountID, botID, actorUserID string,
	req ExecuteRequest,
	decision modelselect.SelectDecision,
	target modelselect.NamespacedModelRef,
	fastPath bool,
) (*ExecuteResult, error) {
	// Evict any staged cloud entry before executing locally (F22 Step 2B).
	evicted := o.evictStagedEntries(ctx, decision, req.PriorStagedSelectionID)

	if o.registry == nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeLocal), decision.Target, "local_registry_unavailable", accountID, botID)
		return nil, fmt.Errorf("%w: local engine registry is not configured", ErrUnavailable)
	}
	localRunner := o.resolveLocalRunner()
	if localRunner == nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeLocal), decision.Target, "local_runner_unavailable", accountID, botID)
		return nil, fmt.Errorf("%w: local run executor is not configured", ErrUnavailable)
	}

	pinned := buildPinnedSelection(decision)
	effort := pinned.TurnEffort(req.LocalRun.Models.Main.Effort)

	modelRef, cat, drv, err := o.resolveLocalModel(ctx, target, effort)
	if err != nil {
		outcome := "local_model_unavailable"
		if errors.Is(err, modelselect.ErrModelPolicyViolation) {
			outcome = "local_hugo_kind_denied"
		}
		o.logOutcome(ctx, string(modelselect.ProviderScopeLocal), decision.Target, outcome, accountID, botID)
		return nil, err
	}
	if drv == nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeLocal), decision.Target, "local_driver_unavailable", accountID, botID)
		return nil, fmt.Errorf("%w: local engine %q returned nil driver", ErrUnavailable, cat.EngineID)
	}

	run := req.LocalRun
	run.AccountID = accountID
	run.BotID = botID
	run.ConversationID = decision.ConversationID
	run.Models.Main = modelRef
	loop.ApplyPinnedSelection(&run, pinned)

	localRes, err := localRunner.Execute(ctx, &run)
	if err != nil {
		o.logOutcome(ctx, string(modelselect.ProviderScopeLocal), decision.Target, "local_run_failed", accountID, botID)
		return nil, err
	}

	runID := run.ID
	if localRes != nil && localRes.RunID != "" {
		runID = localRes.RunID
	}
	o.recordReceiptBestEffort(ctx, accountID, botID, actorUserID, runID, decision)

	outcome := "local_dispatched"
	if fastPath {
		outcome = "local_fast_path_dispatched"
	}
	o.logOutcome(ctx, string(modelselect.ProviderScopeLocal), decision.Target, outcome, accountID, botID)

	return &ExecuteResult{
		Decision:            decision,
		PinnedSelection:     pinned,
		LocalResult:         localRes,
		FastPath:            fastPath,
		EvictedSelectionIDs: evicted,
	}, nil
}

func (o *Orchestrator) resolveLocalModel(
	ctx context.Context,
	target modelselect.NamespacedModelRef,
	effort string,
) (registry.ModelRef, registry.EngineCatalog, ports.Driver, error) {
	modelRef := registry.ModelRef{
		Engine: target.Provider,
		Model:  target.Model,
		Effort: effort,
	}

	// Always scan all registered engines case-insensitively so lowercase +
	// uppercase collisions (e.g. "ollama" and "Ollama") fail closed with
	// ports.ErrConflict, and KindHugo engines under custom IDs are rejected
	// with ErrModelPolicyViolation before any availability/model lookup errors.
	cats, listErr := o.registry.ListCatalogs(ctx)
	if listErr != nil {
		return registry.ModelRef{}, registry.EngineCatalog{}, nil, listErr
	}
	var matches []registry.EngineCatalog
	for _, c := range cats {
		if strings.EqualFold(strings.TrimSpace(c.EngineID), target.Provider) {
			matches = append(matches, c)
		}
	}
	if len(matches) > 1 {
		return registry.ModelRef{}, registry.EngineCatalog{}, nil, fmt.Errorf(
			"%w: local engine %q matches multiple case-distinct registrations",
			ports.ErrConflict, target.Provider,
		)
	}
	if len(matches) == 1 {
		matched := matches[0]
		if matched.Kind == ports.KindHugo || isReservedCloudEngine(matched.EngineID) {
			return registry.ModelRef{}, matched, nil, fmt.Errorf(
				"%w: engine %q (kind=%q) is cloud-metered HUGO Inference and cannot execute under local scope",
				modelselect.ErrModelPolicyViolation, matched.EngineID, matched.Kind,
			)
		}
		modelRef.Engine = matched.EngineID
	}

	cat, _, err := o.registry.LookupModel(ctx, modelRef)
	if cat.Kind == ports.KindHugo || isReservedCloudEngine(cat.EngineID) {
		return registry.ModelRef{}, cat, nil, fmt.Errorf(
			"%w: engine %q (kind=%q) is cloud-metered HUGO Inference and cannot execute under local scope",
			modelselect.ErrModelPolicyViolation, cat.EngineID, cat.Kind,
		)
	}
	if err != nil {
		return registry.ModelRef{}, registry.EngineCatalog{}, nil, err
	}
	if !isLocalCatalogEligible(cat) {
		return registry.ModelRef{}, cat, nil, fmt.Errorf(
			"%w: local engine %q is unavailable (status=%s reason=%s)",
			registry.ErrEngineUnavailable, cat.EngineID, cat.Status, cat.Reason,
		)
	}

	drv, drvErr := o.registry.For(modelRef)
	if drvErr != nil {
		return registry.ModelRef{}, cat, nil, drvErr
	}
	return modelRef, cat, drv, nil
}

func (o *Orchestrator) evictStagedEntries(
	ctx context.Context,
	decision modelselect.SelectDecision,
	priorStagedSelectionID string,
) []string {
	var candidates []string
	decSelID := strings.TrimSpace(decision.SelectionID)
	if decision.Staged && decSelID != "" {
		candidates = append(candidates, decSelID)
	}
	if prior := strings.TrimSpace(priorStagedSelectionID); prior != "" && !slices.Contains(candidates, prior) {
		candidates = append(candidates, prior)
	}
	if len(candidates) == 0 || o.evictor == nil {
		return nil
	}

	var evicted []string
	for _, selID := range candidates {
		if err := o.evictIfNeeded(ctx, selID); err == nil {
			evicted = append(evicted, selID)
		}
	}
	return evicted
}

func (o *Orchestrator) evictIfNeeded(ctx context.Context, selectionID string) error {
	if o.evictor == nil || strings.TrimSpace(selectionID) == "" {
		return nil
	}
	err := o.evictor.EvictStagedSelection(ctx, selectionID)
	if err == nil || errors.Is(err, ports.ErrNotFound) || errors.Is(err, modelselect.ErrStageExpired) || errors.Is(err, modelselect.ErrStageConsumed) {
		return nil
	}
	o.logger.WarnContext(ctx, logEventName,
		slog.String("provider_scope", string(modelselect.ProviderScopeLocal)),
		slog.String("resolved_model", ""),
		slog.String("outcome", "evict_staged_failed"),
		slog.String("selection_id", selectionID),
	)
	return err
}

func (o *Orchestrator) recordReceiptBestEffort(
	ctx context.Context,
	accountID, botID, actorUserID, runID string,
	decision modelselect.SelectDecision,
) {
	if o.receipts == nil {
		return
	}
	receipt := modelselect.SelectionReceipt{
		SelectionID:     decision.SelectionID,
		AccountID:       accountID,
		BotID:           botID,
		ConversationID:  decision.ConversationID,
		RunID:           runID,
		ActorUserID:     actorUserID,
		ModeRequested:   decision.ModeRequested,
		ProfileID:       decision.ProfileID,
		ResolvedTarget:  decision.Target,
		ProviderScope:   decision.ProviderScope,
		ReasoningEffort: decision.ReasoningEffort,
		Complexity:      decision.Complexity,
		DecisionSource:  decision.DecisionSource,
		RationaleShort:  decision.RationaleShort,
		RouterLatencyMS: decision.RouterLatencyMS,
		CreatedAt:       o.clock.Now().UTC(),
	}
	if receipt.DecisionSource == "" {
		receipt.DecisionSource = modelselect.DecisionSourceDirect
	}
	if err := o.receipts.Put(ctx, receipt); errors.Is(err, ports.ErrConflict) && strings.TrimSpace(runID) != "" {
		_ = o.receipts.AttachRun(ctx, receipt.SelectionID, runID)
	}
}

func (o *Orchestrator) mintID(prefix string) string {
	if o.idGen != nil {
		if id := strings.TrimSpace(o.idGen(prefix)); id != "" {
			return id
		}
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return fmt.Sprintf("%s_%s", prefix, hex.EncodeToString(raw[:]))
	}
	seq := o.idSeq.Add(1)
	return fmt.Sprintf("%s_%d_%d", prefix, o.clock.Now().UTC().UnixNano(), seq)
}

func (o *Orchestrator) logOutcome(ctx context.Context, providerScope, resolvedModel, outcome, accountID, botID string) {
	o.logger.InfoContext(ctx, logEventName,
		slog.String("provider_scope", providerScope),
		slog.String("resolved_model", resolvedModel),
		slog.String("outcome", outcome),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
	)
}

func buildPinnedSelection(decision modelselect.SelectDecision) loop.PinnedSelection {
	return loop.PinnedSelection{
		SelectionID:     strings.TrimSpace(decision.SelectionID),
		SelectionMode:   decision.ModeRequested,
		ProfileID:       strings.TrimSpace(decision.ProfileID),
		ResolvedModel:   strings.TrimSpace(decision.Target),
		ReasoningEffort: decision.ReasoningEffort,
	}
}

func isStageExpiredError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, modelselect.ErrStageExpired) || errors.Is(err, modelselect.ErrStageConsumed) {
		return true
	}
	var httpErr *CloudHTTPError
	if errors.As(err, &httpErr) && httpErr != nil && httpErr.StatusCode == http.StatusGone {
		return true
	}
	return false
}

// deriveStepIdempotencyKey derives a deterministic, distinct, printable-ASCII
// Idempotency-Key (<= httpx.MaxIdempotencyKeyLength = 128 chars) per F22 cloud
// request step so SelectAndStage, Step 2A execution, and a 410 stage_expired
// payload retry never collide with 409 idempotency_key_reuse in hugo-cloud.
func deriveStepIdempotencyKey(rawKey, step string) string {
	base := strings.TrimSpace(rawKey)
	if base == "" {
		return ""
	}
	candidate := base + ":" + step
	if len(candidate) <= httpx.MaxIdempotencyKeyLength && isValidIdempotencyASCII(candidate) {
		return candidate
	}
	sum := sha256.Sum256([]byte(base + "\x00" + step))
	return "sel:" + hex.EncodeToString(sum[:])
}

func isValidIdempotencyASCII(s string) bool {
	if s == "" || len(s) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func resolveAccountID(ctx context.Context, explicit string) (string, error) {
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxAcct) != "" {
		trimmed := strings.TrimSpace(ctxAcct)
		if exp := strings.TrimSpace(explicit); exp != "" && exp != trimmed {
			return "", fmt.Errorf("%w: account_id mismatch between context and request", ports.ErrInvalidInput)
		}
		return trimmed, nil
	}
	if exp := strings.TrimSpace(explicit); exp != "" {
		return exp, nil
	}
	return "", fmt.Errorf("%w: account_id is required", ports.ErrMissingAccount)
}
