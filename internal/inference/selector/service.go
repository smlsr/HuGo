package selector

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"log/slog"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/modelprofiles"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// LogEvent is the canonical structured log event name for CAP-MDL-SELECTOR.
	LogEvent = "infer.cap_mdl_selector"

	defaultServiceName    = "hugo-cloud"
	maxIdempotencyEntries = 10000
	defaultIdempotencyTTL = 2 * time.Minute
)

// ErrIdempotencyConflict is returned when an active IdempotencyKey is reused
// with different selection, prompt, or staging parameters. It wraps
// ports.ErrConflict so HTTP callers map it cleanly to 409 Conflict.
var ErrIdempotencyConflict = fmt.Errorf("%w: idempotency key already used with different request parameters", ports.ErrConflict)

// StagedPromptChecker is an optional non-destructive interface that a
// StagedPromptStore implementation may satisfy so SelectAndStage can verify a
// cached idempotent staged entry still exists in Redis before returning it.
type StagedPromptChecker interface {
	Exists(ctx context.Context, selectionID string) (bool, error)
}

var _ modelselect.ModelSelector = (*Service)(nil)

// Config configures a production ModelSelector Service.
type Config struct {
	Profiles             modelselect.ModelProfileRepo
	Policies             modelselect.AccountModelPolicyRepo
	Stage                modelselect.StagedPromptStore
	Receipts             modelselect.SelectionReceiptRepo
	Catalog              CatalogProvider
	Classifier           *Classifier
	Audit                AuditRecorder
	Clock                ports.Clock
	IDGenerator          func() string
	SelectionsCounter    telemetry.Int64Counter
	SelectorDuration     telemetry.Float64Histogram
	ModelSelections      telemetry.Int64Counter
	ModelRoutingDuration telemetry.Float64Histogram
	ModelFallbacks       telemetry.Int64Counter
	Logger               *slog.Logger
	ServiceName          string
}

type idempotencyKey struct {
	accountID   string
	actorUserID string
	botID       string
	key         string
}

type idempotencyEntry struct {
	done        chan struct{}
	fingerprint [32]byte
	expiresAt   time.Time
	decision    modelselect.SelectDecision
	err         error
}

// Service implements pkg/ports/modelselect.ModelSelector:
//   - SelectAndStage with principal-scoped idempotency, strict policy
//     enforcement, fast classifier invocation + server-side post-validation,
//     conditional cloud-only Redis staging (never staging local:*), and
//     non-content model_selection_receipts persistence;
//   - TestProfile for dry-run profile evaluation without staging or receipts.
type Service struct {
	profiles             modelselect.ModelProfileRepo
	policies             modelselect.AccountModelPolicyRepo
	stage                modelselect.StagedPromptStore
	receipts             modelselect.SelectionReceiptRepo
	catalog              CatalogProvider
	classifier           *Classifier
	policyEval           *PolicyEvaluator
	clock                ports.Clock
	idGen                func() string
	selectionsCounter    telemetry.Int64Counter
	selectorDuration     telemetry.Float64Histogram
	modelSelections      telemetry.Int64Counter
	modelRoutingDuration telemetry.Float64Histogram
	modelFallbacks       telemetry.Int64Counter
	logger               *slog.Logger
	serviceName          string

	idemMu    sync.Mutex
	idemMap   map[idempotencyKey]*idempotencyEntry
	idemOrder []idempotencyKey
}

// New constructs a validated ModelSelector Service.
func New(cfg Config) (*Service, error) {
	if cfg.Policies == nil {
		return nil, fmt.Errorf("%w: account model policy repo is required", ports.ErrInvalidInput)
	}
	if cfg.Profiles == nil {
		return nil, fmt.Errorf("%w: model profile repo is required", ports.ErrInvalidInput)
	}
	if cfg.Receipts == nil {
		return nil, fmt.Errorf("%w: selection receipt repo is required", ports.ErrInvalidInput)
	}
	catalog := cfg.Catalog
	if catalog == nil {
		catalog = NewStaticCatalogProvider(DefaultCloudCatalog())
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	idGen := cfg.IDGenerator
	if idGen == nil {
		idGen = modelprofiles.NewULID
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	svcName := strings.TrimSpace(cfg.ServiceName)
	if svcName == "" {
		svcName = defaultServiceName
	}
	return &Service{
		profiles:             cfg.Profiles,
		policies:             cfg.Policies,
		stage:                cfg.Stage,
		receipts:             cfg.Receipts,
		catalog:              catalog,
		classifier:           cfg.Classifier,
		policyEval:           NewPolicyEvaluator(cfg.Audit),
		clock:                clk,
		idGen:                idGen,
		selectionsCounter:    cfg.SelectionsCounter,
		selectorDuration:     cfg.SelectorDuration,
		modelSelections:      cfg.ModelSelections,
		modelRoutingDuration: cfg.ModelRoutingDuration,
		modelFallbacks:       cfg.ModelFallbacks,
		logger:               logger,
		serviceName:          svcName,
		idemMap:              make(map[idempotencyKey]*idempotencyEntry),
	}, nil
}

// SelectAndStage resolves req under the tenant's effective account_model_policies,
// honors principal-scoped idempotency, stages cloud prompts only when
// req.StagePrompt is true and the resolved target is cloud:* (skipping Redis
// staging for local:*), and writes a non-content model_selection_receipts row.
func (s *Service) SelectAndStage(ctx context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}
	botID := strings.TrimSpace(req.BotID)
	actorUserID := strings.TrimSpace(req.ActorUserID)
	if botID == "" || actorUserID == "" {
		return modelselect.SelectDecision{}, fmt.Errorf("%w: bot_id and actor_user_id are required", ports.ErrInvalidInput)
	}

	sel := req.Selection
	if sel.Mode == "" {
		sel.Mode = modelselect.SelectionModeCloud
	}
	if err := modelselect.ValidateModelSelection(sel); err != nil {
		return modelselect.SelectDecision{}, err
	}

	start := time.Now()
	// Always resolve and evaluate current effective policy BEFORE consulting
	// idempotency cache so lockdown switches (e.g. cloud_auto_only) can never
	// be bypassed by replaying an earlier IdempotencyKey and always emit audit_events.
	policy, err := s.resolveEffectivePolicy(ctx, acct, botID, req.ActorRole)
	if err != nil {
		s.observe(ctx, sel.Mode, inferRequestedScope(sel), modelselect.DecisionSourceDirect, "error", 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}
	evaluated, err := s.policyEval.EvaluateRequest(ctx, policy, sel, actorUserID, botID)
	if err != nil {
		outcome := "error"
		if isPolicyDenial(err) {
			outcome = "policy_denied"
		}
		s.observe(ctx, sel.Mode, inferRequestedScope(sel), modelselect.DecisionSourceDirect, outcome, 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}

	idemStr := strings.TrimSpace(req.IdempotencyKey)
	if idemStr == "" {
		return s.executeSelectAndStage(ctx, start, acct, botID, actorUserID, req, evaluated)
	}

	reqFP := fingerprintSelectRequest(req, sel)
	key := idempotencyKey{
		accountID:   acct,
		actorUserID: actorUserID,
		botID:       botID,
		key:         idemStr,
	}

	for {
		s.idemMu.Lock()
		if existing, ok := s.idemMap[key]; ok {
			s.idemMu.Unlock()
			select {
			case <-existing.done:
				if existing.err != nil {
					// Previous in-flight attempt failed (and removed its slot); retry.
					continue
				}
				now := s.clock.Now().UTC()
				if !existing.expiresAt.IsZero() && !now.Before(existing.expiresAt) {
					s.deleteIdempotencyEntry(key, existing)
					continue
				}
				if existing.fingerprint != reqFP {
					return modelselect.SelectDecision{}, ErrIdempotencyConflict
				}
				if existing.decision.Staged && !s.isStagedEntryLive(ctx, existing.decision.SelectionID) {
					s.deleteIdempotencyEntry(key, existing)
					continue
				}
				if !s.cachedDecisionStillAllowed(ctx, evaluated, req.LocalCandidates, existing.decision) {
					s.deleteIdempotencyEntry(key, existing)
					continue
				}
				return cloneDecision(existing.decision), nil
			case <-ctx.Done():
				return modelselect.SelectDecision{}, ctx.Err()
			}
		}

		entry := &idempotencyEntry{
			done:        make(chan struct{}),
			fingerprint: reqFP,
		}
		s.idemMap[key] = entry
		s.idemMu.Unlock()

		decision, execErr := s.executeSelectAndStage(ctx, start, acct, botID, actorUserID, req, evaluated)

		s.idemMu.Lock()
		entry.decision = cloneDecision(decision)
		entry.err = execErr
		if execErr != nil {
			if s.idemMap[key] == entry {
				delete(s.idemMap, key)
			}
		} else {
			if decision.Staged && decision.ExpiresAt != nil {
				entry.expiresAt = decision.ExpiresAt.UTC()
			} else {
				entry.expiresAt = s.clock.Now().UTC().Add(defaultIdempotencyTTL)
			}
			s.idemOrder = append(s.idemOrder, key)
			s.evictIdempotencyLocked()
		}
		close(entry.done)
		s.idemMu.Unlock()

		if execErr != nil {
			return modelselect.SelectDecision{}, execErr
		}
		return cloneDecision(decision), nil
	}
}

func (s *Service) executeSelectAndStage(
	ctx context.Context,
	start time.Time,
	acct string,
	botID string,
	actorUserID string,
	req modelselect.SelectRequest,
	evaluated EvaluatedSelection,
) (modelselect.SelectDecision, error) {
	decision, err := s.resolveEvaluatedSelection(ctx, acct, botID, actorUserID, evaluated, req.TaskExcerpt, "", req.Hints, req.LocalCandidates)
	if err != nil {
		outcome := "error"
		if isPolicyDenial(err) {
			outcome = "policy_denied"
		}
		s.observe(ctx, evaluated.RequestedMode, inferRequestedScope(evaluated.EffectiveSelection), modelselect.DecisionSourceDirect, outcome, 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}

	decision.SelectionID = s.idGen()
	convID := strings.TrimSpace(req.ConversationID)
	if convID == "" {
		convID = s.idGen()
	}
	decision.ConversationID = convID

	// Conditional short-TTL cloud staging (D-067, F22):
	// Stage ONLY when StagePrompt is true AND resolved target is cloud:*.
	// NEVER stage prompts in cloud Redis when target is local:*.
	if req.StagePrompt && decision.ProviderScope == modelselect.ProviderScopeCloud {
		if s.stage == nil {
			s.observeDecision(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, decision.Target, "error", decision.RouterLatencyMS, time.Since(start))
			return modelselect.SelectDecision{}, fmt.Errorf("%w: staged prompt store is not configured", ports.ErrUpstreamUnavailable)
		}
		exp, stageErr := s.stage.Put(ctx, modelselect.StagedPrompt{
			SelectionID:     decision.SelectionID,
			AccountID:       acct,
			BotID:           botID,
			ConversationID:  convID,
			ActorUserID:     actorUserID,
			ModeRequested:   decision.ModeRequested,
			ProfileID:       decision.ProfileID,
			ResolvedTarget:  decision.Target,
			ReasoningEffort: decision.ReasoningEffort,
			PromptPayload:   req.PromptPayload,
			ContentType:     req.ContentType,
		}, req.StageTTL)
		if stageErr != nil {
			s.observeDecision(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, decision.Target, "error", decision.RouterLatencyMS, time.Since(start))
			return modelselect.SelectDecision{}, stageErr
		}
		expUTC := exp.UTC()
		decision.Staged = true
		decision.ExpiresAt = &expUTC
	}

	receipt := modelselect.SelectionReceipt{
		SelectionID:     decision.SelectionID,
		AccountID:       acct,
		BotID:           botID,
		ConversationID:  convID,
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
		CreatedAt:       s.clock.Now().UTC(),
	}
	if recErr := s.receipts.Put(ctx, receipt); recErr != nil {
		if decision.Staged && s.stage != nil {
			_ = s.stage.Evict(ctx, decision.SelectionID)
		}
		s.observeDecision(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, decision.Target, "error", decision.RouterLatencyMS, time.Since(start))
		return modelselect.SelectDecision{}, recErr
	}

	s.observeDecision(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, decision.Target, "ok", decision.RouterLatencyMS, time.Since(start))
	return decision, nil
}

// TestProfile performs a dry-run evaluation of a stored profile or inline
// profile_text against req.SamplePrompt without staging any prompt payload in
// Redis or writing a SelectionReceipt.
func (s *Service) TestProfile(ctx context.Context, req modelselect.TestProfileRequest) (modelselect.SelectDecision, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}
	actorUserID := strings.TrimSpace(req.ActorUserID)
	if actorUserID == "" {
		return modelselect.SelectDecision{}, fmt.Errorf("%w: actor_user_id is required", ports.ErrInvalidInput)
	}
	sel := modelselect.ModelSelection{
		Mode:        modelselect.SelectionModeProfile,
		ProfileID:   strings.TrimSpace(req.ProfileID),
		ProfileText: req.ProfileText,
	}
	if err := modelselect.ValidateModelSelection(sel); err != nil {
		return modelselect.SelectDecision{}, err
	}
	inlineFallback := strings.TrimSpace(req.FallbackModel)
	if inlineFallback != "" {
		if _, err := modelselect.ParseModelRef(inlineFallback); err != nil {
			return modelselect.SelectDecision{}, err
		}
	}

	start := time.Now()
	botID := strings.TrimSpace(req.BotID)
	policy, err := s.resolveEffectivePolicy(ctx, acct, botID, req.ActorRole)
	if err != nil {
		s.observe(ctx, sel.Mode, modelselect.ProviderScopeCloud, modelselect.DecisionSourceDirect, "error", 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}

	evaluated, err := s.policyEval.EvaluateTestProfileRequest(ctx, policy, sel, actorUserID, botID)
	if err != nil {
		outcome := "error"
		if isPolicyDenial(err) {
			outcome = "policy_denied"
		}
		s.observe(ctx, sel.Mode, modelselect.ProviderScopeCloud, modelselect.DecisionSourceDirect, outcome, 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}

	decision, err := s.resolveEvaluatedSelection(ctx, acct, botID, actorUserID, evaluated, req.SamplePrompt, inlineFallback, req.Hints, req.LocalCandidates)
	if err != nil {
		outcome := "error"
		if isPolicyDenial(err) {
			outcome = "policy_denied"
		}
		s.observe(ctx, sel.Mode, modelselect.ProviderScopeCloud, modelselect.DecisionSourceDirect, outcome, 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}

	decision.SelectionID = s.idGen()
	decision.Staged = false
	decision.ExpiresAt = nil

	s.observeDecision(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, decision.Target, "ok", decision.RouterLatencyMS, time.Since(start))
	return decision, nil
}

func (s *Service) resolveEvaluatedSelection(
	ctx context.Context,
	accountID string,
	botID string,
	actorUserID string,
	evaluated EvaluatedSelection,
	taskExcerpt string,
	inlineFallback string,
	hints modelselect.PromptHints,
	localCandidates []modelselect.SelectionCandidate,
) (modelselect.SelectDecision, error) {
	policy := evaluated.Policy
	effSel := evaluated.EffectiveSelection

	cloudCatalog, err := s.catalog.ListCloudCandidates(ctx)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}

	switch effSel.Mode {
	case modelselect.SelectionModeManual:
		parsed, err := s.policyEval.CheckManualCandidate(ctx, policy, effSel.ModelRef, cloudCatalog, localCandidates, actorUserID, botID)
		if err != nil {
			return modelselect.SelectDecision{}, err
		}
		effort := modelselect.ClampReasoningEffort(effSel.ReasoningEffort, policy.MaxReasoningEffort)
		return modelselect.SelectDecision{
			ModeRequested:   effSel.Mode,
			Target:          parsed.String(),
			ProviderScope:   parsed.Scope,
			Provider:        parsed.Provider,
			ModelID:         parsed.ModelID(),
			ReasoningEffort: effort,
			Complexity:      EstimateComplexity(taskExcerpt, hints),
			DecisionSource:  modelselect.DecisionSourceDirect,
			RationaleShort:  "manual model selection",
			RouterLatencyMS: 0,
		}, nil

	case modelselect.SelectionModeCloud:
		permitted := FilterCandidates(policy, cloudCatalog, nil, hints, true)
		if len(permitted) == 0 {
			return modelselect.SelectDecision{}, modelselect.ErrModelNotAllowed
		}

		// When an upstream classifier is configured and a task excerpt is present,
		// classify over permitted cloud:* candidates and post-validate strictly.
		if s.classifier != nil && strings.TrimSpace(taskExcerpt) != "" {
			clsOut, clsErr := s.classifier.Classify(ctx, ClassifyInput{
				AccountID:      accountID,
				Mode:           modelselect.SelectionModeCloud,
				TaskExcerpt:    taskExcerpt,
				Hints:          hints,
				Permitted:      permitted,
				Policy:         policy,
				FallbackEffort: effSel.ReasoningEffort,
			})
			if clsErr == nil {
				effort := applyExplicitEffortOverride(effSel.ReasoningEffort, clsOut.ReasoningEffort, policy.MaxReasoningEffort)
				return modelselect.SelectDecision{
					ModeRequested:   effSel.Mode,
					Target:          clsOut.Parsed.String(),
					ProviderScope:   clsOut.Parsed.Scope,
					Provider:        clsOut.Parsed.Provider,
					ModelID:         clsOut.Parsed.ModelID(),
					ReasoningEffort: effort,
					Complexity:      clsOut.Complexity,
					DecisionSource:  modelselect.DecisionSourceRouterFast,
					RationaleShort:  clsOut.RationaleShort,
					RouterLatencyMS: clsOut.LatencyMS,
				}, nil
			}
			fb, fbErr := FallbackHeuristic(
				modelselect.SelectionModeCloud,
				"",
				taskExcerpt,
				hints,
				"",
				effSel.ReasoningEffort,
				"",
				policy,
				permitted,
			)
			if fbErr != nil {
				return modelselect.SelectDecision{}, fbErr
			}
			return modelselect.SelectDecision{
				ModeRequested:   effSel.Mode,
				Target:          fb.Parsed.String(),
				ProviderScope:   fb.Parsed.Scope,
				Provider:        fb.Parsed.Provider,
				ModelID:         fb.Parsed.ModelID(),
				ReasoningEffort: fb.ReasoningEffort,
				Complexity:      fb.Complexity,
				DecisionSource:  modelselect.DecisionSourceFallbackHeuristic,
				RationaleShort:  fb.RationaleShort,
				RouterLatencyMS: clsOut.LatencyMS,
			}, nil
		}

		// Direct deterministic cloud default selection when no classifier/excerpt is used.
		fb, fbErr := FallbackHeuristic(
			modelselect.SelectionModeCloud,
			"",
			taskExcerpt,
			hints,
			"",
			effSel.ReasoningEffort,
			"",
			policy,
			permitted,
		)
		if fbErr != nil {
			return modelselect.SelectDecision{}, fbErr
		}
		return modelselect.SelectDecision{
			ModeRequested:   effSel.Mode,
			Target:          fb.Parsed.String(),
			ProviderScope:   fb.Parsed.Scope,
			Provider:        fb.Parsed.Provider,
			ModelID:         fb.Parsed.ModelID(),
			ReasoningEffort: fb.ReasoningEffort,
			Complexity:      fb.Complexity,
			DecisionSource:  modelselect.DecisionSourceDirect,
			RationaleShort:  "cloud auto selection",
			RouterLatencyMS: 0,
		}, nil

	case modelselect.SelectionModeProfile:
		var (
			profileID     string
			instructions  string
			fallbackRef   string
			defaultEffort modelselect.ReasoningEffort
		)
		if pid := strings.TrimSpace(effSel.ProfileID); pid != "" {
			prof, profErr := s.profiles.Get(ctx, pid)
			if profErr != nil {
				return modelselect.SelectDecision{}, profErr
			}
			if !profileVisibleToPrincipal(prof, actorUserID, botID) {
				return modelselect.SelectDecision{}, ports.ErrNotFound
			}
			profileID = prof.ID
			instructions = prof.Instructions
			fallbackRef = prof.FallbackModelRef
			defaultEffort = prof.DefaultReasoningEffort
		} else {
			instructions = effSel.ProfileText
			fallbackRef = inlineFallback
			defaultEffort = effSel.ReasoningEffort
		}

		permitted := FilterCandidates(policy, cloudCatalog, localCandidates, hints, false)
		if len(permitted) == 0 {
			return modelselect.SelectDecision{}, modelselect.ErrModelNotAllowed
		}

		if s.classifier != nil {
			clsOut, clsErr := s.classifier.Classify(ctx, ClassifyInput{
				AccountID:           accountID,
				Mode:                modelselect.SelectionModeProfile,
				ProfileInstructions: instructions,
				TaskExcerpt:         taskExcerpt,
				Hints:               hints,
				Permitted:           permitted,
				Policy:              policy,
				FallbackEffort:      defaultEffort,
			})
			if clsErr == nil {
				cand := clsOut.Candidate
				parsed := clsOut.Parsed
				if upgraded, ok := ResolveLocalPreference(instructions, cand, permitted, policy.AllowLocalBYOK); ok {
					if upParsed, parseErr := modelselect.ParseModelRef(upgraded.Ref); parseErr == nil {
						cand = upgraded
						parsed = upParsed
					}
				}
				effort := applyExplicitEffortOverride(effSel.ReasoningEffort, clsOut.ReasoningEffort, policy.MaxReasoningEffort)
				return modelselect.SelectDecision{
					ModeRequested:   effSel.Mode,
					ProfileID:       profileID,
					Target:          parsed.String(),
					ProviderScope:   parsed.Scope,
					Provider:        parsed.Provider,
					ModelID:         parsed.ModelID(),
					ReasoningEffort: effort,
					Complexity:      clsOut.Complexity,
					DecisionSource:  modelselect.DecisionSourceRouterFast,
					RationaleShort:  clsOut.RationaleShort,
					RouterLatencyMS: clsOut.LatencyMS,
				}, nil
			}
			fb, fbErr := FallbackHeuristic(
				modelselect.SelectionModeProfile,
				instructions,
				taskExcerpt,
				hints,
				fallbackRef,
				effSel.ReasoningEffort,
				defaultEffort,
				policy,
				permitted,
			)
			if fbErr != nil {
				return modelselect.SelectDecision{}, fbErr
			}
			return modelselect.SelectDecision{
				ModeRequested:   effSel.Mode,
				ProfileID:       profileID,
				Target:          fb.Parsed.String(),
				ProviderScope:   fb.Parsed.Scope,
				Provider:        fb.Parsed.Provider,
				ModelID:         fb.Parsed.ModelID(),
				ReasoningEffort: fb.ReasoningEffort,
				Complexity:      fb.Complexity,
				DecisionSource:  modelselect.DecisionSourceFallbackHeuristic,
				RationaleShort:  fb.RationaleShort,
				RouterLatencyMS: clsOut.LatencyMS,
			}, nil
		}

		fb, fbErr := FallbackHeuristic(
			modelselect.SelectionModeProfile,
			instructions,
			taskExcerpt,
			hints,
			fallbackRef,
			effSel.ReasoningEffort,
			defaultEffort,
			policy,
			permitted,
		)
		if fbErr != nil {
			return modelselect.SelectDecision{}, fbErr
		}
		return modelselect.SelectDecision{
			ModeRequested:   effSel.Mode,
			ProfileID:       profileID,
			Target:          fb.Parsed.String(),
			ProviderScope:   fb.Parsed.Scope,
			Provider:        fb.Parsed.Provider,
			ModelID:         fb.Parsed.ModelID(),
			ReasoningEffort: fb.ReasoningEffort,
			Complexity:      fb.Complexity,
			DecisionSource:  modelselect.DecisionSourceFallbackHeuristic,
			RationaleShort:  fb.RationaleShort,
			RouterLatencyMS: 0,
		}, nil

	default:
		return modelselect.SelectDecision{}, fmt.Errorf("%w: unsupported selection mode %q", ports.ErrInvalidInput, effSel.Mode)
	}
}

func applyExplicitEffortOverride(
	requested modelselect.ReasoningEffort,
	classified modelselect.ReasoningEffort,
	ceiling modelselect.ReasoningEffort,
) modelselect.ReasoningEffort {
	if requested != "" && requested != modelselect.ReasoningEffortAuto && requested.Valid() {
		return modelselect.ClampReasoningEffort(requested, ceiling)
	}
	return modelselect.ClampReasoningEffort(classified, ceiling)
}

func (s *Service) observe(
	ctx context.Context,
	mode modelselect.SelectionMode,
	scope modelselect.ProviderScope,
	source modelselect.DecisionSource,
	outcome string,
	routerLatencyMS int,
	elapsed time.Duration,
) {
	s.observeDecision(ctx, mode, scope, source, "", outcome, routerLatencyMS, elapsed)
}

func (s *Service) observeDecision(
	ctx context.Context,
	mode modelselect.SelectionMode,
	scope modelselect.ProviderScope,
	source modelselect.DecisionSource,
	target string,
	outcome string,
	routerLatencyMS int,
	elapsed time.Duration,
) {
	modeStr := string(mode)
	if modeStr == "" {
		modeStr = string(modelselect.SelectionModeCloud)
	}
	scopeStr := string(scope)
	if scopeStr == "" {
		scopeStr = string(modelselect.ProviderScopeCloud)
	}
	sourceStr := string(source)
	if sourceStr == "" {
		sourceStr = string(modelselect.DecisionSourceDirect)
	}

	// Metrics carry ZERO entity ID attributes (docs/spec/OBSERVABILITY.md).
	s.selectionsCounter.Add(ctx, 1,
		attribute.String("mode", modeStr),
		attribute.String("provider_scope", scopeStr),
		attribute.String("decision_source", sourceStr),
		attribute.String("outcome", outcome),
	)
	ms := float64(elapsed.Microseconds()) / 1000.0
	if ms < 0 {
		ms = 0
	}
	s.selectorDuration.Record(ctx, ms,
		attribute.String("mode", modeStr),
		attribute.String("decision_source", sourceStr),
	)

	// CR-038 unified model selection, routing latency, and fallback telemetry.
	selMode := "auto"
	switch mode {
	case modelselect.SelectionModeManual:
		selMode = "direct"
	case modelselect.SelectionModeProfile:
		selMode = "profile"
	default:
		selMode = "auto"
	}
	tier := "cloud_bifrost"
	lowerTarget := strings.ToLower(strings.TrimSpace(target))
	switch {
	case strings.HasPrefix(lowerTarget, "team_byok:") || strings.HasPrefix(lowerTarget, "org_byok:"):
		tier = "team_byok"
	case scope == modelselect.ProviderScopeLocal || strings.HasPrefix(lowerTarget, "personal_byok:") || strings.HasPrefix(lowerTarget, "local:"):
		tier = "personal_byok"
	}
	providerLabel, modelLabel := parseTargetProviderModel(target)
	modelOutcome := outcome
	if source == modelselect.DecisionSourceFallbackHeuristic && outcome == "ok" {
		modelOutcome = "fallback"
	}
	s.modelSelections.Add(ctx, 1,
		attribute.String("selection_mode", selMode),
		attribute.String("inference_tier", tier),
		attribute.String("provider", providerLabel),
		attribute.String("model", modelLabel),
		attribute.String("outcome", modelOutcome),
	)
	s.modelRoutingDuration.Record(ctx, ms,
		attribute.String("selection_mode", selMode),
		attribute.String("inference_tier", tier),
		attribute.String("outcome", modelOutcome),
	)
	if source == modelselect.DecisionSourceFallbackHeuristic {
		s.modelFallbacks.Add(ctx, 1,
			attribute.String("provider", providerLabel),
			attribute.String("model", modelLabel),
			attribute.String("inference_tier", tier),
			attribute.String("reason", "heuristic_fallback"),
		)
	} else if outcome == "policy_denied" {
		s.modelFallbacks.Add(ctx, 1,
			attribute.String("provider", providerLabel),
			attribute.String("model", modelLabel),
			attribute.String("inference_tier", tier),
			attribute.String("reason", "policy_block"),
		)
	}

	if s.logger != nil {
		level := slog.LevelInfo
		if outcome == "policy_denied" {
			level = slog.LevelWarn
		} else if outcome == "error" {
			level = slog.LevelError
		}
		s.logger.LogAttrs(ctx, level, LogEvent,
			slog.String("service", s.serviceName),
			slog.String("version", buildinfo.FullVersion()),
			slog.String("commit", buildinfo.ShortHash()),
			slog.String("mode", modeStr),
			slog.String("provider_scope", scopeStr),
			slog.String("decision_source", sourceStr),
			slog.Int("router_latency_ms", routerLatencyMS),
			slog.String("outcome", outcome),
		)
	}
}

func (s *Service) resolveEffectivePolicy(ctx context.Context, acct, botID, actorRole string) (modelselect.EffectiveModelPolicy, error) {
	if override, ok := EffectivePolicyOverrideFromContext(ctx); ok {
		overrideAcct := strings.TrimSpace(override.AccountID)
		overrideBot := strings.TrimSpace(override.BotID)
		acctMatches := overrideAcct != "" && overrideAcct == acct
		botMatches := overrideBot == botID || (overrideBot == "" && (botID == "" || botID == "_inference"))
		if acctMatches && botMatches {
			return NormalizePolicy(override), nil
		}
	}
	return s.policies.ResolveEffectivePolicy(ctx, botID, actorRole)
}

func (s *Service) deleteIdempotencyEntry(key idempotencyKey, target *idempotencyEntry) {
	s.idemMu.Lock()
	if s.idemMap[key] == target {
		delete(s.idemMap, key)
	}
	s.idemMu.Unlock()
}

func (s *Service) isStagedEntryLive(ctx context.Context, selectionID string) bool {
	if strings.TrimSpace(selectionID) == "" {
		return false
	}
	if checker, ok := s.stage.(StagedPromptChecker); ok {
		exists, err := checker.Exists(ctx, selectionID)
		if err != nil || !exists {
			return false
		}
	}
	if s.receipts != nil {
		rec, err := s.receipts.Get(ctx, selectionID)
		if err != nil || strings.TrimSpace(rec.RunID) != "" {
			return false
		}
	}
	return true
}

func (s *Service) cachedDecisionStillAllowed(
	ctx context.Context,
	evaluated EvaluatedSelection,
	localCandidates []modelselect.SelectionCandidate,
	dec modelselect.SelectDecision,
) bool {
	policy := evaluated.Policy
	parsed, err := modelselect.ParseModelRef(dec.Target)
	if err != nil {
		return false
	}
	if !AllowsCandidateRef(policy, parsed) {
		return false
	}
	eff := dec.ReasoningEffort
	if eff == "" {
		eff = modelselect.ReasoningEffortAuto
	}
	if modelselect.ClampReasoningEffort(eff, policy.MaxReasoningEffort) != eff {
		return false
	}
	if policy.LockMode == modelselect.LockModeProfileLocked && strings.TrimSpace(dec.ProfileID) != strings.TrimSpace(policy.LockedProfileID) {
		return false
	}
	if policy.MaxCostTier != "" && policy.MaxCostTier != modelselect.CostTierUnlimited {
		canon := parsed.String()
		switch parsed.Scope {
		case modelselect.ProviderScopeCloud:
			catalog, catErr := s.catalog.ListCloudCandidates(ctx)
			if catErr != nil {
				return false
			}
			found := false
			for _, c := range catalog {
				if cp, parseErr := modelselect.ParseModelRef(c.Ref); parseErr == nil && cp.String() == canon {
					if c.CostTier == "" || !policy.AllowsCostTier(c.CostTier) {
						return false
					}
					found = true
					break
				}
			}
			if !found {
				return false
			}
		case modelselect.ProviderScopeLocal:
			for _, c := range localCandidates {
				if cp, parseErr := modelselect.ParseModelRef(c.Ref); parseErr == nil && cp.String() == canon {
					if c.CostTier != "" && !policy.AllowsCostTier(c.CostTier) {
						return false
					}
				}
			}
		}
	}
	return true
}

func profileVisibleToPrincipal(prof modelselect.ModelProfile, actorUserID, botID string) bool {
	switch prof.Scope {
	case modelselect.ProfileScopeAccount:
		return true
	case modelselect.ProfileScopeUser:
		owner := strings.TrimSpace(prof.OwnerUserID)
		return owner != "" && owner == strings.TrimSpace(actorUserID)
	case modelselect.ProfileScopeBot:
		boundBot := strings.TrimSpace(prof.BotID)
		return boundBot != "" && boundBot == strings.TrimSpace(botID)
	default:
		return false
	}
}

func fingerprintSelectRequest(req modelselect.SelectRequest, sel modelselect.ModelSelection) [32]byte {
	h := sha256.New()
	writeHashString(h, strings.TrimSpace(req.ConversationID))
	writeHashString(h, strings.ToLower(strings.TrimSpace(req.ActorRole)))
	writeHashString(h, string(sel.Mode))
	writeHashString(h, strings.TrimSpace(sel.ProfileID))
	writeHashString(h, sel.ProfileText)
	writeHashString(h, strings.TrimSpace(sel.ModelRef))
	writeHashString(h, string(sel.ReasoningEffort))
	writeHashString(h, req.TaskExcerpt)
	writeHashBool(h, req.Hints.HasImages)
	writeHashBool(h, req.Hints.RequiresVision)
	writeHashBool(h, req.Hints.RequiresTools)
	writeHashInt64(h, int64(req.Hints.AttachmentCount))
	writeHashInt64(h, int64(req.Hints.ApproxTokens))
	writeHashInt64(h, int64(req.Hints.RecentTurnCount))
	writeHashInt64(h, int64(len(req.LocalCandidates)))
	for _, c := range req.LocalCandidates {
		writeHashString(h, strings.TrimSpace(c.Ref))
		writeHashString(h, string(c.CostTier))
		writeHashInt64(h, int64(c.ContextWindow))
		writeHashBool(h, c.SupportsTools)
		writeHashBool(h, c.SupportsVision)
		writeHashBool(h, c.SupportsReasoningEffort)
		writeHashBool(h, c.RouterEligible)
		writeHashInt64(h, int64(len(c.Aliases)))
		for _, a := range c.Aliases {
			writeHashString(h, a)
		}
	}
	writeHashBool(h, req.StagePrompt)
	writeHashInt64(h, int64(req.StageTTL))
	writeHashString(h, strings.TrimSpace(req.ContentType))
	writeHashBytes(h, req.PromptPayload)

	var sum [32]byte
	copy(sum[:], h.Sum(nil))
	return sum
}

func writeHashString(h hash.Hash, s string) {
	writeHashInt64(h, int64(len(s)))
	_, _ = h.Write([]byte(s))
}

func writeHashBytes(h hash.Hash, b []byte) {
	writeHashInt64(h, int64(len(b)))
	_, _ = h.Write(b)
}

func writeHashBool(h hash.Hash, v bool) {
	if v {
		_, _ = h.Write([]byte{1})
	} else {
		_, _ = h.Write([]byte{0})
	}
}

func writeHashInt64(h hash.Hash, v int64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(v))
	_, _ = h.Write(buf[:])
}

func parseTargetProviderModel(target string) (provider, model string) {
	raw := strings.TrimSpace(target)
	if raw == "" {
		return "unknown", "unknown"
	}
	if _, after, hasColon := strings.Cut(raw, ":"); hasColon {
		raw = strings.TrimSpace(after)
	}
	if p, m, hasSlash := strings.Cut(raw, "/"); hasSlash && strings.TrimSpace(p) != "" && strings.TrimSpace(m) != "" {
		return strings.ToLower(strings.TrimSpace(p)), strings.TrimSpace(m)
	}
	return "hugo", raw
}

func (s *Service) evictIdempotencyLocked() {
	for len(s.idemMap) > maxIdempotencyEntries && len(s.idemOrder) > 0 {
		oldest := s.idemOrder[0]
		s.idemOrder = s.idemOrder[1:]
		if entry, ok := s.idemMap[oldest]; ok {
			select {
			case <-entry.done:
				delete(s.idemMap, oldest)
			default:
			}
		}
	}
}

func cloneDecision(d modelselect.SelectDecision) modelselect.SelectDecision {
	cp := d
	if d.ExpiresAt != nil {
		t := *d.ExpiresAt
		cp.ExpiresAt = &t
	}
	return cp
}

func inferRequestedScope(sel modelselect.ModelSelection) modelselect.ProviderScope {
	if sel.Mode == modelselect.SelectionModeManual {
		if parsed, err := modelselect.ParseModelRef(sel.ModelRef); err == nil {
			return parsed.Scope
		}
	}
	return modelselect.ProviderScopeCloud
}

func isPolicyDenial(err error) bool {
	return errors.Is(err, modelselect.ErrModelPolicyViolation) ||
		errors.Is(err, modelselect.ErrModelNotAllowed) ||
		errors.Is(err, modelselect.ErrProfileLocked)
}
