package selector

import (
	"context"
	"errors"
	"fmt"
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
)

var _ modelselect.ModelSelector = (*Service)(nil)

// Config configures a production ModelSelector Service.
type Config struct {
	Profiles          modelselect.ModelProfileRepo
	Policies          modelselect.AccountModelPolicyRepo
	Stage             modelselect.StagedPromptStore
	Receipts          modelselect.SelectionReceiptRepo
	Catalog           CatalogProvider
	Classifier        *Classifier
	Audit             AuditRecorder
	Clock             ports.Clock
	IDGenerator       func() string
	SelectionsCounter telemetry.Int64Counter
	SelectorDuration  telemetry.Float64Histogram
	Logger            *slog.Logger
	ServiceName       string
}

type idempotencyKey struct {
	accountID   string
	actorUserID string
	botID       string
	key         string
}

type idempotencyEntry struct {
	done     chan struct{}
	decision modelselect.SelectDecision
	err      error
}

// Service implements pkg/ports/modelselect.ModelSelector:
//   - SelectAndStage with principal-scoped idempotency, strict policy
//     enforcement, fast classifier invocation + server-side post-validation,
//     conditional cloud-only Redis staging (never staging local:*), and
//     non-content model_selection_receipts persistence;
//   - TestProfile for dry-run profile evaluation without staging or receipts.
type Service struct {
	profiles          modelselect.ModelProfileRepo
	policies          modelselect.AccountModelPolicyRepo
	stage             modelselect.StagedPromptStore
	receipts          modelselect.SelectionReceiptRepo
	catalog           CatalogProvider
	classifier        *Classifier
	policyEval        *PolicyEvaluator
	clock             ports.Clock
	idGen             func() string
	selectionsCounter telemetry.Int64Counter
	selectorDuration  telemetry.Float64Histogram
	logger            *slog.Logger
	serviceName       string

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
		profiles:          cfg.Profiles,
		policies:          cfg.Policies,
		stage:             cfg.Stage,
		receipts:          cfg.Receipts,
		catalog:           catalog,
		classifier:        cfg.Classifier,
		policyEval:        NewPolicyEvaluator(cfg.Audit),
		clock:             clk,
		idGen:             idGen,
		selectionsCounter: cfg.SelectionsCounter,
		selectorDuration:  cfg.SelectorDuration,
		logger:            logger,
		serviceName:       svcName,
		idemMap:           make(map[idempotencyKey]*idempotencyEntry),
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

	idemStr := strings.TrimSpace(req.IdempotencyKey)
	if idemStr == "" {
		return s.executeSelectAndStage(ctx, acct, botID, actorUserID, req, sel)
	}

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
				if existing.err == nil {
					return cloneDecision(existing.decision), nil
				}
				// Previous in-flight attempt failed (and removed its slot); retry.
				continue
			case <-ctx.Done():
				return modelselect.SelectDecision{}, ctx.Err()
			}
		}

		entry := &idempotencyEntry{done: make(chan struct{})}
		s.idemMap[key] = entry
		s.idemMu.Unlock()

		decision, execErr := s.executeSelectAndStage(ctx, acct, botID, actorUserID, req, sel)

		s.idemMu.Lock()
		entry.decision = cloneDecision(decision)
		entry.err = execErr
		if execErr != nil {
			delete(s.idemMap, key)
		} else {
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
	acct string,
	botID string,
	actorUserID string,
	req modelselect.SelectRequest,
	sel modelselect.ModelSelection,
) (modelselect.SelectDecision, error) {
	start := time.Now()

	policy, err := s.policies.ResolveEffectivePolicy(ctx, botID, req.ActorRole)
	if err != nil {
		s.observe(ctx, sel.Mode, inferRequestedScope(sel), modelselect.DecisionSourceDirect, "error", 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}

	decision, err := s.resolveSelection(ctx, acct, botID, actorUserID, policy, sel, req.TaskExcerpt, "", req.Hints, req.LocalCandidates)
	if err != nil {
		outcome := "error"
		if isPolicyDenial(err) {
			outcome = "policy_denied"
		}
		s.observe(ctx, sel.Mode, inferRequestedScope(sel), modelselect.DecisionSourceDirect, outcome, 0, time.Since(start))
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
			s.observe(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, "error", decision.RouterLatencyMS, time.Since(start))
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
			s.observe(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, "error", decision.RouterLatencyMS, time.Since(start))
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
		s.observe(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, "error", decision.RouterLatencyMS, time.Since(start))
		return modelselect.SelectDecision{}, recErr
	}

	s.observe(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, "ok", decision.RouterLatencyMS, time.Since(start))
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
	policy, err := s.policies.ResolveEffectivePolicy(ctx, strings.TrimSpace(req.BotID), req.ActorRole)
	if err != nil {
		s.observe(ctx, sel.Mode, modelselect.ProviderScopeCloud, modelselect.DecisionSourceDirect, "error", 0, time.Since(start))
		return modelselect.SelectDecision{}, err
	}

	decision, err := s.resolveSelection(ctx, acct, strings.TrimSpace(req.BotID), actorUserID, policy, sel, req.SamplePrompt, inlineFallback, req.Hints, req.LocalCandidates)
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

	s.observe(ctx, decision.ModeRequested, decision.ProviderScope, decision.DecisionSource, "ok", decision.RouterLatencyMS, time.Since(start))
	return decision, nil
}

func (s *Service) resolveSelection(
	ctx context.Context,
	accountID string,
	botID string,
	actorUserID string,
	rawPolicy modelselect.EffectiveModelPolicy,
	sel modelselect.ModelSelection,
	taskExcerpt string,
	inlineFallback string,
	hints modelselect.PromptHints,
	localCandidates []modelselect.SelectionCandidate,
) (modelselect.SelectDecision, error) {
	evaluated, err := s.policyEval.EvaluateRequest(ctx, rawPolicy, sel, actorUserID, botID)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}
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
