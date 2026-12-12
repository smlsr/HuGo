package fake

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

var _ modelselect.ModelSelector = (*ModelSelector)(nil)

// ClassifierResult represents the raw structured decision produced by a
// scripted ClassifierFunc before mandatory server-side policy post-validation.
type ClassifierResult struct {
	Target          string
	ReasoningEffort modelselect.ReasoningEffort
	Complexity      modelselect.ComplexityTier
	RationaleShort  string
	LatencyMS       int
}

// ClassifierFunc optionally scripts natural-language classification in tests.
// Its output is always re-validated against the effective policy by ModelSelector.
type ClassifierFunc func(ctx context.Context, instructions string, excerpt string, candidates []modelselect.SelectionCandidate) (ClassifierResult, error)

// ModelSelectorOption configures a fake ModelSelector.
type ModelSelectorOption func(*ModelSelector)

// WithCloudCatalog overrides the default in-memory cloud model catalog.
func WithCloudCatalog(catalog []modelselect.SelectionCandidate) ModelSelectorOption {
	return func(s *ModelSelector) {
		cp := make([]modelselect.SelectionCandidate, len(catalog))
		for i, c := range catalog {
			c.Aliases = slices.Clone(c.Aliases)
			cp[i] = c
		}
		s.cloudCatalog = cp
	}
}

// WithClassifierFunc supplies a scripted classifier double for profile/cloud routing.
func WithClassifierFunc(fn ClassifierFunc) ModelSelectorOption {
	return func(s *ModelSelector) {
		s.classifier = fn
	}
}

type idempotencyKey struct {
	accountID   string
	actorUserID string
	botID       string
	key         string
}

// DefaultCloudCatalog returns the deterministic offline cloud candidate catalog
// matching seeded CR-010 models (NEON, Haiku, Opus, Smart).
func DefaultCloudCatalog() []modelselect.SelectionCandidate {
	return []modelselect.SelectionCandidate{
		{
			Ref:                     "cloud:google/gemini-4-neon",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "google",
			Model:                   "gemini-4-neon",
			DisplayName:             "Gemini 4 NEON",
			Aliases:                 []string{"neon", "gemini-neon"},
			CostTier:                modelselect.CostTierStandard,
			ContextWindow:           1000000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:anthropic/claude-haiku-4-5",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "anthropic",
			Model:                   "claude-haiku-4-5",
			DisplayName:             "Claude Haiku 4.5",
			Aliases:                 []string{"haiku"},
			CostTier:                modelselect.CostTierEconomy,
			ContextWindow:           200000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:anthropic/claude-opus-4-6",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "anthropic",
			Model:                   "claude-opus-4-6",
			DisplayName:             "Claude Opus 4.6",
			Aliases:                 []string{"opus"},
			CostTier:                modelselect.CostTierFlagship,
			ContextWindow:           200000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:hugo/smart",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "hugo",
			Model:                   "smart",
			DisplayName:             "HUGO Smart",
			Aliases:                 []string{"smart", "auto"},
			CostTier:                modelselect.CostTierStandard,
			ContextWindow:           200000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
	}
}

// ModelSelector is a deterministic, thread-safe in-memory implementation of
// modelselect.ModelSelector enforcing EffectiveModelPolicy, conditional cloud
// prompt staging (skipping local:* targets), and non-content receipts.
type ModelSelector struct {
	profiles     modelselect.ModelProfileRepo
	policies     modelselect.AccountModelPolicyRepo
	stage        modelselect.StagedPromptStore
	receipts     modelselect.SelectionReceiptRepo
	clock        ports.Clock
	cloudCatalog []modelselect.SelectionCandidate
	classifier   ClassifierFunc

	seq     atomic.Uint64
	idemMu  sync.Mutex
	idemMap map[idempotencyKey]modelselect.SelectDecision
}

// NewModelSelector constructs a fake ModelSelector backed by the supplied repos
// and stores (creating fresh in-memory defaults for any nil dependency).
func NewModelSelector(
	profiles modelselect.ModelProfileRepo,
	policies modelselect.AccountModelPolicyRepo,
	stage modelselect.StagedPromptStore,
	receipts modelselect.SelectionReceiptRepo,
	clock ports.Clock,
	opts ...ModelSelectorOption,
) *ModelSelector {
	if clock == nil {
		clock = ports.RealClock{}
	}
	if policies == nil {
		policies = NewAccountModelPolicyRepo(clock)
	}
	if profiles == nil {
		profiles = NewModelProfileRepo(clock)
	}
	if stage == nil {
		stage = NewStagedPromptStore(clock)
	}
	if receipts == nil {
		receipts = NewSelectionReceiptRepo(clock)
	}
	s := &ModelSelector{
		profiles:     profiles,
		policies:     policies,
		stage:        stage,
		receipts:     receipts,
		clock:        clock,
		cloudCatalog: DefaultCloudCatalog(),
		idemMap:      make(map[idempotencyKey]modelselect.SelectDecision),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// SelectAndStage resolves req under the caller's effective policy, mints
// conversation_id if empty, stages cloud prompts when requested (never staging
// local:* targets), and persists a non-content SelectionReceipt.
func (s *ModelSelector) SelectAndStage(ctx context.Context, req modelselect.SelectRequest) (modelselect.SelectDecision, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}
	if strings.TrimSpace(req.BotID) == "" || strings.TrimSpace(req.ActorUserID) == "" {
		return modelselect.SelectDecision{}, fmt.Errorf("%w: bot_id and actor_user_id are required", ports.ErrInvalidInput)
	}
	sel := req.Selection
	if sel.Mode == "" {
		sel.Mode = modelselect.SelectionModeCloud
	}
	if err := modelselect.ValidateModelSelection(sel); err != nil {
		return modelselect.SelectDecision{}, err
	}

	idemKey := strings.TrimSpace(req.IdempotencyKey)
	var fullIdemKey idempotencyKey
	if idemKey != "" {
		fullIdemKey = idempotencyKey{
			accountID:   acct,
			actorUserID: strings.TrimSpace(req.ActorUserID),
			botID:       strings.TrimSpace(req.BotID),
			key:         idemKey,
		}
		s.idemMu.Lock()
		defer s.idemMu.Unlock()
		if cached, ok := s.idemMap[fullIdemKey]; ok {
			return cloneDecision(cached), nil
		}
	}

	policy, err := s.policies.ResolveEffectivePolicy(ctx, req.BotID, req.ActorRole)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}

	decision, err := s.evaluate(ctx, policy, sel, req.TaskExcerpt, "", req.Hints, req.LocalCandidates)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}

	n := s.seq.Add(1)
	decision.SelectionID = "sel-" + strconv.FormatUint(n, 10)
	convID := strings.TrimSpace(req.ConversationID)
	if convID == "" {
		convID = "conv-" + strconv.FormatUint(n, 10)
	}
	decision.ConversationID = convID

	// Stage prompt payload ONLY for cloud:* targets when StagePrompt is true (D-067).
	if req.StagePrompt && decision.ProviderScope == modelselect.ProviderScopeCloud {
		exp, stageErr := s.stage.Put(ctx, modelselect.StagedPrompt{
			SelectionID:     decision.SelectionID,
			AccountID:       acct,
			BotID:           req.BotID,
			ConversationID:  convID,
			ActorUserID:     req.ActorUserID,
			ModeRequested:   sel.Mode,
			ProfileID:       decision.ProfileID,
			ResolvedTarget:  decision.Target,
			ReasoningEffort: decision.ReasoningEffort,
			PromptPayload:   req.PromptPayload,
			ContentType:     req.ContentType,
		}, req.StageTTL)
		if stageErr != nil {
			return modelselect.SelectDecision{}, stageErr
		}
		decision.Staged = true
		expUTC := exp.UTC()
		decision.ExpiresAt = &expUTC
	}

	if recErr := s.receipts.Put(ctx, modelselect.SelectionReceipt{
		SelectionID:     decision.SelectionID,
		AccountID:       acct,
		BotID:           req.BotID,
		ConversationID:  convID,
		ActorUserID:     req.ActorUserID,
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
	}); recErr != nil {
		return modelselect.SelectDecision{}, recErr
	}

	if idemKey != "" {
		s.idemMap[fullIdemKey] = cloneDecision(decision)
	}

	return decision, nil
}

// TestProfile evaluates a stored or inline profile against req.SamplePrompt
// without staging any prompt payload or writing a SelectionReceipt.
func (s *ModelSelector) TestProfile(ctx context.Context, req modelselect.TestProfileRequest) (modelselect.SelectDecision, error) {
	if _, err := requireAccount(ctx); err != nil {
		return modelselect.SelectDecision{}, err
	}
	if strings.TrimSpace(req.ActorUserID) == "" {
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
	if fb := strings.TrimSpace(req.FallbackModel); fb != "" {
		if _, err := modelselect.ParseModelRef(fb); err != nil {
			return modelselect.SelectDecision{}, err
		}
	}

	policy, err := s.policies.ResolveEffectivePolicy(ctx, req.BotID, req.ActorRole)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}

	decision, err := s.evaluate(ctx, policy, sel, req.SamplePrompt, strings.TrimSpace(req.FallbackModel), req.Hints, req.LocalCandidates)
	if err != nil {
		return modelselect.SelectDecision{}, err
	}
	decision.SelectionID = "dryrun-" + strconv.FormatUint(s.seq.Add(1), 10)
	decision.Staged = false
	decision.ExpiresAt = nil
	return decision, nil
}

func (s *ModelSelector) evaluate(
	ctx context.Context,
	policy modelselect.EffectiveModelPolicy,
	sel modelselect.ModelSelection,
	excerpt string,
	inlineFallback string,
	hints modelselect.PromptHints,
	localCandidates []modelselect.SelectionCandidate,
) (modelselect.SelectDecision, error) {
	// Hard Auto Lockdown check: only cloud mode permitted.
	if policy.LockMode == modelselect.LockModeCloudAutoOnly && sel.Mode != modelselect.SelectionModeCloud {
		return modelselect.SelectDecision{}, modelselect.ErrModelPolicyViolation
	}

	// Hard profile_locked check: only the org's locked_profile_id is permitted.
	if policy.LockMode == modelselect.LockModeProfileLocked {
		if sel.Mode != modelselect.SelectionModeProfile || sel.ProfileText != "" || sel.ProfileID != policy.LockedProfileID {
			return modelselect.SelectDecision{}, modelselect.ErrProfileLocked
		}
	}

	if !policy.AllowsMode(sel.Mode) {
		return modelselect.SelectDecision{}, modelselect.ErrModelPolicyViolation
	}

	permitted := s.filterPermittedCandidates(policy, hints, localCandidates)

	switch sel.Mode {
	case modelselect.SelectionModeManual:
		parsed, err := modelselect.ParseModelRef(sel.ModelRef)
		if err != nil {
			return modelselect.SelectDecision{}, err
		}
		if parsed.Scope == modelselect.ProviderScopeLocal && !policy.AllowLocalBYOK {
			return modelselect.SelectDecision{}, modelselect.ErrModelPolicyViolation
		}
		if !policy.AllowsModelRef(parsed.String()) {
			return modelselect.SelectDecision{}, modelselect.ErrModelNotAllowed
		}
		// Check cost tier if candidate metadata is known.
		for _, c := range append(slices.Clone(s.cloudCatalog), localCandidates...) {
			if c.Ref == parsed.String() && c.CostTier != "" && !policy.AllowsCostTier(c.CostTier) {
				return modelselect.SelectDecision{}, modelselect.ErrModelNotAllowed
			}
		}
		effort := modelselect.ClampReasoningEffort(sel.ReasoningEffort, policy.MaxReasoningEffort)
		return modelselect.SelectDecision{
			ModeRequested:   sel.Mode,
			Target:          parsed.String(),
			ProviderScope:   parsed.Scope,
			Provider:        parsed.Provider,
			ModelID:         parsed.ModelID(),
			ReasoningEffort: effort,
			Complexity:      modelselect.ComplexityMedium,
			DecisionSource:  modelselect.DecisionSourceDirect,
			RationaleShort:  "manual selection",
			RouterLatencyMS: 0,
		}, nil

	case modelselect.SelectionModeCloud:
		cloudOnly := filterByScope(permitted, modelselect.ProviderScopeCloud)
		if len(cloudOnly) == 0 {
			return modelselect.SelectDecision{}, modelselect.ErrModelNotAllowed
		}
		chosen := cloudOnly[0]
		if policy.DefaultCloudModel != "" {
			for _, c := range cloudOnly {
				if c.Ref == policy.DefaultCloudModel {
					chosen = c
					break
				}
			}
		}
		parsed, _ := modelselect.ParseModelRef(chosen.Ref)
		effort := modelselect.ClampReasoningEffort(sel.ReasoningEffort, policy.MaxReasoningEffort)
		return modelselect.SelectDecision{
			ModeRequested:   sel.Mode,
			Target:          parsed.String(),
			ProviderScope:   parsed.Scope,
			Provider:        parsed.Provider,
			ModelID:         parsed.ModelID(),
			ReasoningEffort: effort,
			Complexity:      estimateComplexity(excerpt),
			DecisionSource:  modelselect.DecisionSourceDirect,
			RationaleShort:  "cloud auto selection",
			RouterLatencyMS: 1,
		}, nil

	case modelselect.SelectionModeProfile:
		var instructions string
		var fallbackRef string
		var defaultEffort modelselect.ReasoningEffort
		profileID := strings.TrimSpace(sel.ProfileID)
		if profileID != "" {
			prof, err := s.profiles.Get(ctx, profileID)
			if err != nil {
				return modelselect.SelectDecision{}, err
			}
			instructions = prof.Instructions
			fallbackRef = prof.FallbackModelRef
			defaultEffort = prof.DefaultReasoningEffort
		} else {
			if !policy.AllowCustomProfileText {
				return modelselect.SelectDecision{}, modelselect.ErrModelPolicyViolation
			}
			instructions = sel.ProfileText
			fallbackRef = inlineFallback
			defaultEffort = sel.ReasoningEffort
		}

		if len(permitted) == 0 {
			return modelselect.SelectDecision{}, modelselect.ErrModelNotAllowed
		}

		// Invoke scripted classifier if provided, always post-validating against permitted.
		if s.classifier != nil {
			res, clsErr := s.classifier(ctx, instructions, excerpt, slices.Clone(permitted))
			if clsErr == nil {
				if parsed, parseErr := modelselect.ParseModelRef(res.Target); parseErr == nil && containsCandidate(permitted, parsed.String()) {
					effort := res.ReasoningEffort
					if effort == "" {
						effort = defaultEffort
					}
					effort = modelselect.ClampReasoningEffort(effort, policy.MaxReasoningEffort)
					comp := res.Complexity
					if !comp.Valid() {
						comp = estimateComplexity(excerpt)
					}
					return modelselect.SelectDecision{
						ModeRequested:   sel.Mode,
						ProfileID:       profileID,
						Target:          parsed.String(),
						ProviderScope:   parsed.Scope,
						Provider:        parsed.Provider,
						ModelID:         parsed.ModelID(),
						ReasoningEffort: effort,
						Complexity:      comp,
						DecisionSource:  modelselect.DecisionSourceRouterFast,
						RationaleShort:  res.RationaleShort,
						RouterLatencyMS: res.LatencyMS,
					}, nil
				}
			}
			// Classifier failed or returned out-of-policy model -> deterministic fallback_heuristic.
			return s.fallbackDecision(sel.Mode, profileID, fallbackRef, policy, defaultEffort, excerpt, permitted)
		}

		// Deterministic built-in alias/complexity heuristic when no scripted classifier is set.
		chosen, comp, effort, source := heuristicRoute(instructions, excerpt, permitted, defaultEffort)
		if chosen.Ref == "" {
			return s.fallbackDecision(sel.Mode, profileID, fallbackRef, policy, defaultEffort, excerpt, permitted)
		}
		parsed, _ := modelselect.ParseModelRef(chosen.Ref)
		effort = modelselect.ClampReasoningEffort(effort, policy.MaxReasoningEffort)
		return modelselect.SelectDecision{
			ModeRequested:   sel.Mode,
			ProfileID:       profileID,
			Target:          parsed.String(),
			ProviderScope:   parsed.Scope,
			Provider:        parsed.Provider,
			ModelID:         parsed.ModelID(),
			ReasoningEffort: effort,
			Complexity:      comp,
			DecisionSource:  source,
			RationaleShort:  "matched profile rule",
			RouterLatencyMS: 2,
		}, nil
	}

	return modelselect.SelectDecision{}, fmt.Errorf("%w: unsupported selection mode %q", ports.ErrInvalidInput, sel.Mode)
}

func (s *ModelSelector) fallbackDecision(
	mode modelselect.SelectionMode,
	profileID string,
	fallbackRef string,
	policy modelselect.EffectiveModelPolicy,
	defaultEffort modelselect.ReasoningEffort,
	excerpt string,
	permitted []modelselect.SelectionCandidate,
) (modelselect.SelectDecision, error) {
	var chosen modelselect.SelectionCandidate
	if fallbackRef != "" && containsCandidate(permitted, fallbackRef) {
		for _, c := range permitted {
			if c.Ref == fallbackRef {
				chosen = c
				break
			}
		}
	}
	if chosen.Ref == "" && policy.DefaultCloudModel != "" && containsCandidate(permitted, policy.DefaultCloudModel) {
		for _, c := range permitted {
			if c.Ref == policy.DefaultCloudModel {
				chosen = c
				break
			}
		}
	}
	if chosen.Ref == "" {
		chosen = permitted[0]
	}
	parsed, err := modelselect.ParseModelRef(chosen.Ref)
	if err != nil {
		return modelselect.SelectDecision{}, modelselect.ErrModelNotAllowed
	}
	effort := modelselect.ClampReasoningEffort(defaultEffort, policy.MaxReasoningEffort)
	return modelselect.SelectDecision{
		ModeRequested:   mode,
		ProfileID:       profileID,
		Target:          parsed.String(),
		ProviderScope:   parsed.Scope,
		Provider:        parsed.Provider,
		ModelID:         parsed.ModelID(),
		ReasoningEffort: effort,
		Complexity:      estimateComplexity(excerpt),
		DecisionSource:  modelselect.DecisionSourceFallbackHeuristic,
		RationaleShort:  "fallback to permitted model",
		RouterLatencyMS: 1,
	}, nil
}

func (s *ModelSelector) filterPermittedCandidates(
	policy modelselect.EffectiveModelPolicy,
	hints modelselect.PromptHints,
	localCandidates []modelselect.SelectionCandidate,
) []modelselect.SelectionCandidate {
	needVision := hints.HasImages || hints.RequiresVision
	all := make([]modelselect.SelectionCandidate, 0, len(s.cloudCatalog)+len(localCandidates))
	all = append(all, s.cloudCatalog...)
	if policy.AllowLocalBYOK && policy.LockMode != modelselect.LockModeCloudAutoOnly {
		all = append(all, localCandidates...)
	}

	out := make([]modelselect.SelectionCandidate, 0, len(all))
	seen := make(map[string]struct{}, len(all))
	for _, c := range all {
		parsed, err := modelselect.ParseModelRef(c.Ref)
		if err != nil {
			continue
		}
		canon := parsed.String()
		if _, dup := seen[canon]; dup {
			continue
		}
		if !policy.AllowsModelRef(canon) {
			continue
		}
		if c.CostTier != "" && !policy.AllowsCostTier(c.CostTier) {
			continue
		}
		if hints.RequiresTools && !c.SupportsTools {
			continue
		}
		if needVision && !c.SupportsVision {
			continue
		}
		seen[canon] = struct{}{}
		cp := c
		cp.Ref = canon
		cp.Scope = parsed.Scope
		cp.Provider = parsed.Provider
		cp.Model = parsed.Model
		cp.Aliases = slices.Clone(c.Aliases)
		out = append(out, cp)
	}
	return out
}

func filterByScope(cands []modelselect.SelectionCandidate, scope modelselect.ProviderScope) []modelselect.SelectionCandidate {
	var out []modelselect.SelectionCandidate
	for _, c := range cands {
		if c.Scope == scope {
			out = append(out, c)
		}
	}
	return out
}

func containsCandidate(cands []modelselect.SelectionCandidate, ref string) bool {
	for _, c := range cands {
		if c.Ref == ref {
			return true
		}
	}
	return false
}

func estimateComplexity(excerpt string) modelselect.ComplexityTier {
	lower := strings.ToLower(excerpt)
	switch {
	case strings.Contains(lower, "architect") || strings.Contains(lower, "expert") || strings.Contains(lower, "distributed") || len(excerpt) > 400:
		return modelselect.ComplexityExpert
	case strings.Contains(lower, "refactor") || strings.Contains(lower, "complex") || len(excerpt) > 160:
		return modelselect.ComplexityLarge
	case len(excerpt) > 60:
		return modelselect.ComplexityMedium
	default:
		return modelselect.ComplexityEasy
	}
}

func heuristicRoute(
	instructions string,
	excerpt string,
	permitted []modelselect.SelectionCandidate,
	defaultEffort modelselect.ReasoningEffort,
) (modelselect.SelectionCandidate, modelselect.ComplexityTier, modelselect.ReasoningEffort, modelselect.DecisionSource) {
	lowerInstr := strings.ToLower(instructions)
	comp := estimateComplexity(excerpt)

	effort := defaultEffort
	if effort == "" || effort == modelselect.ReasoningEffortAuto {
		switch comp {
		case modelselect.ComplexityEasy:
			effort = modelselect.ReasoningEffortLow
		case modelselect.ComplexityMedium:
			effort = modelselect.ReasoningEffortMedium
		default:
			effort = modelselect.ReasoningEffortHigh
		}
	}

	// Prefer explicit local:* mention when instructions reference local and a local candidate is permitted.
	if strings.Contains(lowerInstr, "local:") {
		for _, c := range permitted {
			if c.Scope == modelselect.ProviderScopeLocal && strings.Contains(lowerInstr, strings.ToLower(c.Ref)) {
				return c, comp, effort, modelselect.DecisionSourceRouterFast
			}
		}
	}

	// Match explicit alias mentions from instructions (e.g. "neon", "haiku", "opus").
	if strings.Contains(lowerInstr, "haiku") && comp == modelselect.ComplexityEasy {
		if c, ok := findByAlias(permitted, "haiku"); ok {
			return c, comp, effort, modelselect.DecisionSourceRouterFast
		}
	}
	if strings.Contains(lowerInstr, "opus") && (comp == modelselect.ComplexityExpert || comp == modelselect.ComplexityLarge) {
		if c, ok := findByAlias(permitted, "opus"); ok {
			return c, comp, effort, modelselect.DecisionSourceRouterFast
		}
	}
	if strings.Contains(lowerInstr, "neon") {
		if c, ok := findByAlias(permitted, "neon"); ok {
			return c, comp, effort, modelselect.DecisionSourceRouterFast
		}
	}

	return permitted[0], comp, effort, modelselect.DecisionSourceRouterFast
}

func findByAlias(cands []modelselect.SelectionCandidate, alias string) (modelselect.SelectionCandidate, bool) {
	needle := strings.ToLower(alias)
	for _, c := range cands {
		if strings.Contains(strings.ToLower(c.Model), needle) {
			return c, true
		}
		for _, a := range c.Aliases {
			if strings.ToLower(a) == needle {
				return c, true
			}
		}
	}
	return modelselect.SelectionCandidate{}, false
}

func cloneDecision(d modelselect.SelectDecision) modelselect.SelectDecision {
	cp := d
	if d.ExpiresAt != nil {
		t := d.ExpiresAt.UTC()
		cp.ExpiresAt = &t
	}
	return cp
}
