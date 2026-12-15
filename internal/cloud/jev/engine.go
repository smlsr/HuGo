// Package jev implements the JEV Prompt Decisioning Engine (CR-037) and
// mandatory JEV decisioning "dip" metering & billing across Platform Cloud,
// Team/Org, and Individual routing profiles.
//
// Core billing invariant:
//   - selection_mode == "direct": JEV is NOT invoked and ZERO dip charge is billed.
//   - selection_mode == "auto" | "profile": JEV inspects the prompt, chooses the
//     best eligible model across HuGo Cloud Inference, Team BYOK, and Personal
//     BYOK, and ALWAYS records & bills a HuGo Cloud JEV dip (`jev-decision-dip`)
//     even when the selected completion model runs on customer Team BYOK or
//     Personal BYOK credentials.
package jev

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	tiersstore "github.com/hugo-ai/hugo/internal/store/inferencetiers"
	jevstore "github.com/hugo-ai/hugo/internal/store/jevrouting"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	// ErrJevDisabled is returned when Platform Admin disables JEV decisioning.
	ErrJevDisabled = errors.New("jev: prompt decisioning engine is disabled by platform administration")
	// ErrProfileDisabled is returned when a requested JEV routing profile is disabled at Platform or Team scope.
	ErrProfileDisabled = errors.New("jev: routing profile is disabled")
	// ErrPersonalProfilesDisabled is returned when an Org disables personal JEV routing profiles.
	ErrPersonalProfilesDisabled = errors.New("jev: personal routing profiles are disabled by team policy")
	// ErrModelNotEligible is returned when no eligible model is available or a direct_model_ref is not permitted.
	ErrModelNotEligible = errors.New("jev: requested model is not eligible for caller")
	// ErrNoEligibleCandidates is returned when caller has zero eligible models across Cloud, Team BYOK, and Personal BYOK.
	ErrNoEligibleCandidates = errors.New("jev: no eligible completion models available for caller")
)

// SelectionMode selects whether JEV inspects the prompt or a model is chosen directly.
type SelectionMode string

const (
	SelectionModeDirect  SelectionMode = "direct"
	SelectionModeAuto    SelectionMode = "auto"
	SelectionModeProfile SelectionMode = "profile"
)

// KeySource identifies which credential plane backs the resolved completion model.
type KeySource string

const (
	KeySourceCloudBifrost KeySource = "cloud_bifrost"
	KeySourceTeamBYOK     KeySource = "team_byok"
	KeySourcePersonalBYOK KeySource = "personal_byok"
)

// CompletionBillingSource identifies who pays for the completion tokens themselves
// (distinct from the JEV dip, which is always billed by HuGo Cloud when JEV runs).
type CompletionBillingSource string

const (
	CompletionBillingHugoCloud    CompletionBillingSource = "hugo_cloud"
	CompletionBillingTenantBYOK   CompletionBillingSource = "tenant_byok"
	CompletionBillingPersonalBYOK CompletionBillingSource = "personal_byok"
)

// ReasoningTier is the reasoning intensity tier selected by JEV prompt inspection.
type ReasoningTier string

const (
	ReasoningTierLow    ReasoningTier = "low"
	ReasoningTierMedium ReasoningTier = "medium"
	ReasoningTierHigh   ReasoningTier = "high"
)

// ComplexityTier classifies incoming prompt complexity.
type ComplexityTier string

const (
	ComplexitySimple  ComplexityTier = "simple"
	ComplexityMedium  ComplexityTier = "medium"
	ComplexityComplex ComplexityTier = "complex"
)

// PromptSignals summarizes the structural cues JEV inspected on the prompt.
type PromptSignals struct {
	CharCount       int
	EstimatedTokens int
	ComplexityTier  ComplexityTier
	Cues            []string
}

// CandidateModel describes one caller-eligible completion model across all 3 tiers.
type CandidateModel struct {
	ModelRef                string
	ModelID                 string
	Aliases                 []string
	DisplayName             string
	Provider                string
	KeySource               KeySource
	CompletionBillingSource CompletionBillingSource
	CostTier                jevstore.MaxCostTier
	SupportsTools           bool
	SupportsVision          bool
	ContextWindow           int32
	InputPerMTokMicros      int64
}

// ClassifierOutput captures optional LLM classifier refinements for JEV prompt inspection.
type ClassifierOutput struct {
	ReasoningTier ReasoningTier
	InputTokens   int64
	OutputTokens  int64
	Note          string
}

// ClassifierFunc optionally invokes the configured Platform Gemini Flash
// decisioning classifier model (CR-044, D-107).
type ClassifierFunc func(ctx context.Context, classifierModel, prompt string, signals PromptSignals, profile jevstore.Profile, candidates []CandidateModel) (ClassifierOutput, error)

type accountIDContextKey struct{}

func withAccountID(ctx context.Context, accountID string) context.Context {
	acct := strings.TrimSpace(accountID)
	if ctx == nil {
		ctx = context.Background()
	}
	if acct == "" {
		return ctx
	}
	return context.WithValue(ctx, accountIDContextKey{}, acct)
}

// AccountIDFromContext returns the tenant account ID attached to a classifier
// context by Engine.Decide, falling back to ports.AccountFromContext.
func AccountIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(accountIDContextKey{}).(string); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	if v, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return ""
}

// EligibleModelsResolver resolves all models the caller is permitted to use across
// HuGo Cloud Inference, Team BYOK, and Personal BYOK.
type EligibleModelsResolver interface {
	ListEligibleModels(ctx context.Context, accountID, userID string) ([]CandidateModel, error)
}

// Config configures a JEV Decisioning Engine.
type Config struct {
	Store            *jevstore.Store
	TiersStore       *tiersstore.Store
	Prices           ports.PriceCatalog
	Meter            ports.UsageMeter
	EligibleResolver EligibleModelsResolver
	Classifier       ClassifierFunc
	Clock            ports.Clock
}

// Decider is the runtime interface satisfied by *Engine for invoking JEV
// decisioning + mandatory dip metering from run execution pipelines.
type Decider interface {
	Decide(ctx context.Context, in DecideInput) (DecideResult, error)
}

// Engine executes JEV prompt inspection and mandatory dip metering.
type Engine struct {
	store      *jevstore.Store
	tiers      *tiersstore.Store
	prices     ports.PriceCatalog
	meter      ports.UsageMeter
	eligible   EligibleModelsResolver
	classifier ClassifierFunc
	clock      ports.Clock
}

// New constructs a JEV Decisioning Engine.
func New(cfg Config) (*Engine, error) {
	if cfg.Store == nil {
		return nil, errors.New("jev: store is required")
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	e := &Engine{
		store:      cfg.Store,
		tiers:      cfg.TiersStore,
		prices:     cfg.Prices,
		meter:      cfg.Meter,
		eligible:   cfg.EligibleResolver,
		classifier: cfg.Classifier,
		clock:      clk,
	}
	return e, nil
}

// DecideInput describes a single runtime model decisioning request.
type DecideInput struct {
	AccountID      string
	UserID         string
	SelectionMode  SelectionMode
	DirectModelRef string
	ProfileID      string
	ProfileSlug    string
	Prompt         string
	BotID          string
	RunID          string
	ConversationID string
	DryRun         bool
	IdempotencyKey string
}

// DecideResult returns the resolved target model, credential/billing attribution,
// prompt signals, and mandatory dip billing evidence.
type DecideResult struct {
	DecisionID                string
	SelectionMode             SelectionMode
	JevInvoked                bool
	DipBilled                 bool
	DipCostMicros             int64
	DipFeeMicros              int64
	ClassifierTokenCostMicros int64
	ClassifierModel           string
	ProfileID                 string
	ProfileName               string
	ProfileScope              jevstore.Scope
	ResolvedModel             string
	ResolvedModelDisplayName  string
	ResolvedProvider          string
	KeySource                 KeySource
	CompletionBillingSource   CompletionBillingSource
	ReasoningTier             ReasoningTier
	PromptSignals             PromptSignals
	Rationale                 string
	UsageLedgerID             string
}

// Decide resolves the target model for in.
//   - Direct mode: validates caller eligibility for DirectModelRef, skips JEV, bills 0 dip.
//   - Auto / Profile mode: inspects prompt, selects best eligible model across Cloud/Team BYOK/Personal BYOK,
//     and records & bills a mandatory HuGo Cloud JEV dip (unless DryRun is true).
func (e *Engine) Decide(ctx context.Context, in DecideInput) (DecideResult, error) {
	acctID := strings.TrimSpace(in.AccountID)
	userID := strings.TrimSpace(in.UserID)
	if acctID == "" {
		return DecideResult{}, fmt.Errorf("%w: account_id is required", ports.ErrInvalidInput)
	}

	now := e.clock.Now().UTC()
	decisionID := storebilling.NewULID(now)

	settings, err := e.store.GetPlatformSettings(ctx)
	if err != nil {
		return DecideResult{}, err
	}

	candidates, err := e.resolveEligibleModels(ctx, acctID, userID)
	if err != nil {
		return DecideResult{}, err
	}

	switch in.SelectionMode {
	case SelectionModeDirect:
		return e.decideDirect(decisionID, settings, in, candidates)
	case SelectionModeAuto, SelectionModeProfile:
		if !settings.Enabled {
			return DecideResult{}, ErrJevDisabled
		}
		return e.decideWithJev(ctx, now, decisionID, settings, in, candidates)
	default:
		return DecideResult{}, fmt.Errorf("%w: unsupported selection_mode %q", ports.ErrInvalidInput, in.SelectionMode)
	}
}

func (e *Engine) decideDirect(decisionID string, settings jevstore.PlatformSettings, in DecideInput, candidates []CandidateModel) (DecideResult, error) {
	ref := strings.TrimSpace(in.DirectModelRef)
	if ref == "" {
		return DecideResult{}, fmt.Errorf("%w: direct_model_ref is required when selection_mode is direct", ports.ErrInvalidInput)
	}
	chosen, ok := matchCandidate(candidates, ref)
	if !ok {
		return DecideResult{}, fmt.Errorf("%w: direct_model_ref %q is not available for this account/user", ErrModelNotEligible, ref)
	}
	signals := AnalyzePrompt(in.Prompt, jevstore.DefaultSimpleMaxChars, jevstore.DefaultComplexMinChars)
	return DecideResult{
		DecisionID:                decisionID,
		SelectionMode:             SelectionModeDirect,
		JevInvoked:                false,
		DipBilled:                 false,
		DipCostMicros:             0,
		DipFeeMicros:              0,
		ClassifierTokenCostMicros: 0,
		ClassifierModel:           settings.ClassifierModel,
		ResolvedModel:             chosen.ModelRef,
		ResolvedModelDisplayName:  chosen.DisplayName,
		ResolvedProvider:          chosen.Provider,
		KeySource:                 chosen.KeySource,
		CompletionBillingSource:   chosen.CompletionBillingSource,
		ReasoningTier:             ReasoningTierMedium,
		PromptSignals:             signals,
		Rationale:                 fmt.Sprintf("Direct model %q selected explicitly; Auto routing prompt inspection bypassed with zero dip charge.", chosen.DisplayName),
	}, nil
}

func (e *Engine) decideWithJev(
	ctx context.Context,
	now time.Time,
	decisionID string,
	settings jevstore.PlatformSettings,
	in DecideInput,
	candidates []CandidateModel,
) (DecideResult, error) {
	if len(candidates) == 0 {
		return DecideResult{}, ErrNoEligibleCandidates
	}

	profile, err := e.resolveProfileForCaller(ctx, in.AccountID, in.UserID, in.SelectionMode, in.ProfileID, in.ProfileSlug)
	if err != nil {
		return DecideResult{}, err
	}

	signals := AnalyzePrompt(in.Prompt, profile.SimpleMaxChars, profile.ComplexMinChars)
	reasoningTier := inferReasoningTier(signals, profile)

	// Estimate classifier prompt-inspection tokens (or invoke optional Platform Gemini Flash classifier hook).
	classifierInTokens := int64(signals.EstimatedTokens)
	if classifierInTokens < 64 {
		classifierInTokens = 64
	}
	if classifierInTokens > 1024 {
		classifierInTokens = 1024
	}
	classifierOutTokens := int64(28)
	classifierNote := ""

	if e.classifier != nil {
		clsCtx := withAccountID(ctx, in.AccountID)
		if out, cErr := e.classifier(clsCtx, settings.ClassifierModel, in.Prompt, signals, profile, candidates); cErr == nil {
			switch out.ReasoningTier {
			case ReasoningTierLow, ReasoningTierMedium, ReasoningTierHigh:
				reasoningTier = out.ReasoningTier
			}
			if out.InputTokens > 0 {
				classifierInTokens = out.InputTokens
			}
			if out.OutputTokens > 0 {
				classifierOutTokens = out.OutputTokens
			}
			classifierNote = strings.TrimSpace(out.Note)
		}
	}

	chosen, reasonDetail := scoreAndSelectCandidate(candidates, profile, signals, reasoningTier)
	classifierLabel := strings.TrimSpace(settings.ClassifierModel)
	if classifierLabel == "" {
		classifierLabel = jevstore.DefaultClassifierModel
	}
	rationale := fmt.Sprintf(
		"Auto routing (%s) inspected prompt (%s complexity, %d chars) under %s profile %q -> selected %s (%s; completion billed to %s). %s",
		classifierLabel, signals.ComplexityTier, signals.CharCount, profile.Scope, profile.DisplayName,
		chosen.DisplayName, chosen.KeySource, chosen.CompletionBillingSource, reasonDetail,
	)
	if classifierNote != "" {
		rationale += " " + classifierNote
	}

	dipUsageRec := e.buildDipUsageRecord(now, decisionID, settings, in, profile, chosen, classifierInTokens, classifierOutTokens)

	var (
		dipBilled                 bool
		dipCostMicros             int64
		dipFeeMicros              int64
		classifierTokenCostMicros int64
		usageLedgerID             string
	)

	if in.DryRun {
		dipFeeMicros, classifierTokenCostMicros, dipCostMicros = e.estimateDipCosts(ctx, now, settings, dipUsageRec)
		dipBilled = false
	} else {
		saved, feeM, tokM, err := e.recordAndBillDip(ctx, now, settings, dipUsageRec)
		if err != nil {
			return DecideResult{}, err
		}
		dipBilled = true
		dipFeeMicros = feeM
		classifierTokenCostMicros = tokM
		dipCostMicros = saved.BilledCostMicros
		usageLedgerID = saved.ID
	}

	return DecideResult{
		DecisionID:                decisionID,
		SelectionMode:             in.SelectionMode,
		JevInvoked:                true,
		DipBilled:                 dipBilled,
		DipCostMicros:             dipCostMicros,
		DipFeeMicros:              dipFeeMicros,
		ClassifierTokenCostMicros: classifierTokenCostMicros,
		ClassifierModel:           settings.ClassifierModel,
		ProfileID:                 profile.ID,
		ProfileName:               profile.DisplayName,
		ProfileScope:              profile.Scope,
		ResolvedModel:             chosen.ModelRef,
		ResolvedModelDisplayName:  chosen.DisplayName,
		ResolvedProvider:          chosen.Provider,
		KeySource:                 chosen.KeySource,
		CompletionBillingSource:   chosen.CompletionBillingSource,
		ReasoningTier:             reasoningTier,
		PromptSignals:             signals,
		Rationale:                 rationale,
		UsageLedgerID:             usageLedgerID,
	}, nil
}

func (e *Engine) buildDipUsageRecord(
	now time.Time,
	decisionID string,
	settings jevstore.PlatformSettings,
	in DecideInput,
	profile jevstore.Profile,
	chosen CandidateModel,
	inTokens, outTokens int64,
) ports.UsageRecord {
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	if idemKey == "" {
		idemKey = "jev-dip:" + decisionID
	}
	var tokens ports.TokenCounts
	if settings.IncludeClassifierTokens {
		tokens = ports.TokenCounts{
			InputTokens:         inTokens,
			UncachedInputTokens: inTokens,
			OutputTokens:        outTokens,
			TotalTokens:         inTokens + outTokens,
		}
	}
	return ports.UsageRecord{
		At:             now,
		AccountID:      strings.TrimSpace(in.AccountID),
		UserID:         strings.TrimSpace(in.UserID),
		BotID:          strings.TrimSpace(in.BotID),
		RunID:          strings.TrimSpace(in.RunID),
		ConversationID: strings.TrimSpace(in.ConversationID),
		Kind:           ports.UsageKindRouter,
		CallKind:       ports.CallKindRouter,
		// CRITICAL: The JEV decisioning dip ALWAYS runs on HuGo Cloud and MUST be
		// billed by HuGo even when chosen.KeySource is team_byok or personal_byok!
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "hugo",
		Model:          settings.ClassifierModel,
		ModelRef:       "cloud:hugo/" + settings.DipSKU,
		SKU:            settings.DipSKU,
		UnitKind:       ports.UsageUnitExecution,
		Quantity:       1,
		Tokens:         tokens,
		Outcome:        ports.UsageOutcomeOK,
		IdempotencyKey: idemKey,
		Tags: map[string]string{
			"usage_kind":                "jev_dip",
			"selection_mode":            string(in.SelectionMode),
			"profile_id":                profile.ID,
			"profile_slug":              profile.Slug,
			"profile_name":              profile.DisplayName,
			"profile_scope":             string(profile.Scope),
			"resolved_model":            chosen.ModelRef,
			"resolved_key_tier":         string(chosen.KeySource),
			"completion_billing_source": string(chosen.CompletionBillingSource),
		},
	}
}

type priceUpserter interface {
	UpsertPrice(ctx context.Context, entry ports.PriceEntry) error
}

func (e *Engine) ensureDipPriceEntry(ctx context.Context, now time.Time, settings jevstore.PlatformSettings) ports.PriceEntry {
	fallback := ports.PriceEntry{
		Model:               settings.DipSKU,
		Provider:            "hugo",
		UpstreamModel:       settings.ClassifierModel,
		SKUKind:             ports.UsageKindRouter,
		UnitKind:            ports.UsageUnitExecution,
		InputPerMTokMicros:  jevstore.DefaultClassifierInMTok,
		OutputPerMTokMicros: jevstore.DefaultClassifierOutMTok,
		UnitPriceMicros:     settings.DipFeeMicros,
		MarkupBPS:           0,
		RateCardVersion:     "v1",
		EffectiveFrom:       time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		Enabled:             true,
	}
	if e.prices != nil {
		if existing, err := e.prices.LookupPrice(ctx, settings.DipSKU, now); err == nil {
			// Ensure live settings.DipFeeMicros matches catalog if settings updated.
			if existing.UnitPriceMicros != settings.DipFeeMicros {
				existing.UnitPriceMicros = settings.DipFeeMicros
				existing.UpstreamModel = settings.ClassifierModel
				if up, ok := e.prices.(priceUpserter); ok {
					_ = up.UpsertPrice(ctx, existing)
				}
			}
			return existing
		}
		if up, ok := e.prices.(priceUpserter); ok {
			_ = up.UpsertPrice(ctx, fallback)
		}
	}
	if e.meter != nil {
		if up, ok := e.meter.(priceUpserter); ok {
			if pc, okPC := e.meter.(ports.PriceCatalog); okPC {
				if existing, err := pc.LookupPrice(ctx, settings.DipSKU, now); err == nil {
					if existing.UnitPriceMicros != settings.DipFeeMicros {
						existing.UnitPriceMicros = settings.DipFeeMicros
						existing.UpstreamModel = settings.ClassifierModel
						_ = up.UpsertPrice(ctx, existing)
					}
					return existing
				}
			}
			_ = up.UpsertPrice(ctx, fallback)
		}
	}
	return fallback
}

func (e *Engine) estimateDipCosts(ctx context.Context, now time.Time, settings jevstore.PlatformSettings, rec ports.UsageRecord) (dipFeeMicros, tokenCostMicros, totalMicros int64) {
	price := e.ensureDipPriceEntry(ctx, now, settings)
	feeRec := rec
	feeRec.Tokens = ports.TokenCounts{}

	if e.meter != nil {
		acctCtx := ports.WithAccount(ctx, rec.AccountID)
		totalCB, err := e.meter.EstimateCost(acctCtx, rec)
		if err == nil {
			if !settings.IncludeClassifierTokens {
				return totalCB.BilledCostMicros, 0, totalCB.BilledCostMicros
			}
			feeCB, feeErr := e.meter.EstimateCost(acctCtx, feeRec)
			if feeErr == nil {
				fee := feeCB.BilledCostMicros
				tok := totalCB.BilledCostMicros - fee
				if tok < 0 {
					tok = 0
					fee = totalCB.BilledCostMicros
				}
				return fee, tok, totalCB.BilledCostMicros
			}
			fee := totalCB.UnitMicros
			tok := totalCB.BilledCostMicros - fee
			if tok < 0 {
				tok = 0
				fee = totalCB.BilledCostMicros
			}
			return fee, tok, totalCB.BilledCostMicros
		}
	}

	defaultMarkup, err := meter.DefaultMarkupBPSFromEnv()
	if err != nil {
		defaultMarkup = 0
	}
	cb, err := meter.CalculateCost(rec, &price, defaultMarkup)
	if err != nil {
		return settings.DipFeeMicros, 0, settings.DipFeeMicros
	}
	if !settings.IncludeClassifierTokens {
		return cb.BilledCostMicros, 0, cb.BilledCostMicros
	}
	feeCB, feeErr := meter.CalculateCost(feeRec, &price, defaultMarkup)
	if feeErr == nil {
		fee := feeCB.BilledCostMicros
		tok := cb.BilledCostMicros - fee
		if tok < 0 {
			tok = 0
			fee = cb.BilledCostMicros
		}
		return fee, tok, cb.BilledCostMicros
	}
	fee := cb.UnitMicros
	tok := cb.BilledCostMicros - fee
	if tok < 0 {
		tok = 0
	}
	return fee, tok, cb.BilledCostMicros
}

func (e *Engine) recordAndBillDip(
	ctx context.Context,
	now time.Time,
	settings jevstore.PlatformSettings,
	rec ports.UsageRecord,
) (ports.UsageLedgerRecord, int64, int64, error) {
	feeEst, tokEst, totalEst := e.estimateDipCosts(ctx, now, settings, rec)
	if e.meter == nil {
		// Defensive fallback if meter is unconfigured in a lightweight harness.
		return ports.UsageLedgerRecord{
			ID:               storebilling.NewULID(now),
			BilledCostMicros: totalEst,
		}, feeEst, tokEst, nil
	}
	acctCtx := ports.WithAccount(ctx, rec.AccountID)
	// Prefer transactional credit settlement when account has a credit_balances row;
	// fall back to usage_ledger Record when account has no credit_balances row yet
	// (e.g. a pure BYOK customer whose dip is billed on invoice / usage ledger).
	saved, err := e.meter.SettleInference(acctCtx, 0, rec)
	if errors.Is(err, ports.ErrNotFound) {
		saved, err = e.meter.Record(acctCtx, rec)
	}
	if err != nil {
		return ports.UsageLedgerRecord{}, 0, 0, fmt.Errorf("jev: meter dip failed: %w", err)
	}
	if !settings.IncludeClassifierTokens {
		return saved, saved.BilledCostMicros, 0, nil
	}
	fee := feeEst
	tok := saved.BilledCostMicros - fee
	if tok < 0 {
		tok = 0
		fee = saved.BilledCostMicros
	}
	return saved, fee, tok, nil
}

// --- Profile Resolution ---

func (e *Engine) resolveProfileForCaller(
	ctx context.Context,
	accountID, userID string,
	mode SelectionMode,
	profileID, profileSlug string,
) (jevstore.Profile, error) {
	acct, err := e.store.LookupAccount(ctx, accountID)
	if err != nil {
		// Minimal test harnesses without accounts table default to org behavior.
		acct = jevstore.AccountInfo{ID: accountID, Kind: "org", Name: accountID}
	}
	isOrg := strings.EqualFold(acct.Kind, "org")

	var teamPol jevstore.TeamPolicy
	if isOrg {
		teamPol, err = e.store.GetTeamPolicy(ctx, accountID)
		if err != nil {
			return jevstore.Profile{}, err
		}
	} else {
		teamPol = jevstore.TeamPolicy{
			AccountID:                    accountID,
			AllowPersonalRoutingProfiles: true,
			PlatformProfilesConfigured:   false,
		}
	}

	canUsePersonal := !isOrg || teamPol.AllowPersonalRoutingProfiles

	if mode == SelectionModeAuto {
		platProfiles, err := e.store.ListPlatformProfiles(ctx)
		if err != nil {
			return jevstore.Profile{}, err
		}
		for _, p := range platProfiles {
			if p.Slug == jevstore.DefaultAutoProfileSlug {
				if !p.Enabled {
					return jevstore.Profile{}, ErrProfileDisabled
				}
				if isOrg && !jevstore.IsPlatformProfileEnabledForTeam(teamPol, p.ID) {
					return jevstore.Profile{}, ErrProfileDisabled
				}
				return p, nil
			}
		}
		// Fallback synthetic Auto profile if platform_jev_profiles has not been seeded yet.
		return jevstore.Profile{
			ID:              jevstore.DefaultAutoProfileID,
			Scope:           jevstore.ScopePlatform,
			Slug:            jevstore.DefaultAutoProfileSlug,
			DisplayName:     "Auto (JEV)",
			Description:     "Default JEV prompt-aware model selection.",
			IsSystem:        true,
			Enabled:         true,
			CostWeight:      34,
			QualityWeight:   33,
			LatencyWeight:   33,
			SimpleMaxChars:  jevstore.DefaultSimpleMaxChars,
			ComplexMinChars: jevstore.DefaultComplexMinChars,
			MaxCostTier:     jevstore.MaxCostTierFlagship,
		}, nil
	}

	// selection_mode == "profile"
	pid := strings.TrimSpace(profileID)
	pslug := strings.ToLower(strings.TrimSpace(profileSlug))
	if pid == "" && pslug == "" {
		return jevstore.Profile{}, fmt.Errorf("%w: profile_id or profile_slug is required when selection_mode is profile", ports.ErrInvalidInput)
	}

	if pid != "" {
		p, err := e.store.GetProfileByID(ctx, accountID, pid)
		if err != nil {
			return jevstore.Profile{}, err
		}
		return validateProfileAccess(p, accountID, userID, isOrg, canUsePersonal, teamPol)
	}

	// Resolve by slug in precedence order: Individual -> Team -> Platform.
	if userID != "" {
		personal, err := e.store.ListPersonalProfiles(ctx, accountID, userID)
		if err != nil {
			return jevstore.Profile{}, err
		}
		for _, p := range personal {
			if strings.EqualFold(p.Slug, pslug) {
				return validateProfileAccess(p, accountID, userID, isOrg, canUsePersonal, teamPol)
			}
		}
	}
	if isOrg {
		teamProfiles, err := e.store.ListTeamProfiles(ctx, accountID)
		if err != nil {
			return jevstore.Profile{}, err
		}
		for _, p := range teamProfiles {
			if strings.EqualFold(p.Slug, pslug) {
				return validateProfileAccess(p, accountID, userID, isOrg, canUsePersonal, teamPol)
			}
		}
	}
	platProfiles, err := e.store.ListPlatformProfiles(ctx)
	if err != nil {
		return jevstore.Profile{}, err
	}
	for _, p := range platProfiles {
		if strings.EqualFold(p.Slug, pslug) {
			return validateProfileAccess(p, accountID, userID, isOrg, canUsePersonal, teamPol)
		}
	}
	return jevstore.Profile{}, ports.ErrNotFound
}

func validateProfileAccess(
	p jevstore.Profile,
	accountID, userID string,
	isOrg, canUsePersonal bool,
	teamPol jevstore.TeamPolicy,
) (jevstore.Profile, error) {
	switch p.Scope {
	case jevstore.ScopePlatform:
		if !p.Enabled {
			return jevstore.Profile{}, ErrProfileDisabled
		}
		if isOrg && !jevstore.IsPlatformProfileEnabledForTeam(teamPol, p.ID) {
			return jevstore.Profile{}, ErrProfileDisabled
		}
		return p, nil
	case jevstore.ScopeTeam:
		if p.AccountID != strings.TrimSpace(accountID) {
			return jevstore.Profile{}, ports.ErrNotFound
		}
		if !p.Enabled {
			return jevstore.Profile{}, ErrProfileDisabled
		}
		return p, nil
	case jevstore.ScopeIndividual:
		if p.AccountID != strings.TrimSpace(accountID) || p.OwnerUserID != strings.TrimSpace(userID) {
			return jevstore.Profile{}, ports.ErrNotFound
		}
		if !canUsePersonal {
			return jevstore.Profile{}, ErrPersonalProfilesDisabled
		}
		if !p.Enabled {
			return jevstore.Profile{}, ErrProfileDisabled
		}
		return p, nil
	default:
		return jevstore.Profile{}, ports.ErrNotFound
	}
}

// --- Eligible Model Resolution (Cloud + Team BYOK + Personal BYOK) ---

type cloudCatalogPreset struct {
	provider      string
	modelID       string
	displayName   string
	aliases       []string
	costTier      jevstore.MaxCostTier
	tools         bool
	vision        bool
	contextWindow int32
}

var defaultCloudCatalogPresets = []cloudCatalogPreset{
	{provider: "google", modelID: "gemini-3-flash-preview", displayName: "Gemini 3 Flash Preview", aliases: []string{"gemini-3-flash", "gemini-3.0-flash", "gemini-flash", "gemini-2.5-flash"}, costTier: jevstore.MaxCostTierEconomy, tools: true, vision: true, contextWindow: 1048576},
	{provider: "google", modelID: "gemini-3.1-flash-lite", displayName: "Gemini 3.1 Flash Lite", aliases: []string{"gemini-flash-lite"}, costTier: jevstore.MaxCostTierEconomy, tools: true, vision: true, contextWindow: 1048576},
	{provider: "google", modelID: "gemini-3.5-flash", displayName: "Gemini 3.5 Flash", costTier: jevstore.MaxCostTierStandard, tools: true, vision: true, contextWindow: 1048576},
	{provider: "google", modelID: "gemini-3.1-pro-preview", displayName: "Gemini 3.1 Pro Preview", aliases: []string{"gemini-3.1-pro", "gemini-pro", "gemini-2.5-pro"}, costTier: jevstore.MaxCostTierFlagship, tools: true, vision: true, contextWindow: 1048576},
	{provider: "anthropic", modelID: "claude-3-5-haiku", displayName: "Claude 3.5 Haiku", aliases: []string{"claude-haiku"}, costTier: jevstore.MaxCostTierEconomy, tools: true, vision: true, contextWindow: 200000},
	{provider: "anthropic", modelID: "claude-4.6-sonnet", displayName: "Claude 4.6 Sonnet", aliases: []string{"claude-sonnet-4-6", "claude-sonnet"}, costTier: jevstore.MaxCostTierStandard, tools: true, vision: true, contextWindow: 200000},
	{provider: "anthropic", modelID: "claude-4.6-opus", displayName: "Claude 4.6 Opus", aliases: []string{"claude-opus-4-6", "claude-opus"}, costTier: jevstore.MaxCostTierFlagship, tools: true, vision: true, contextWindow: 200000},
	{provider: "openai", modelID: "gpt-4o-mini", displayName: "GPT-4o Mini", costTier: jevstore.MaxCostTierEconomy, tools: true, vision: true, contextWindow: 128000},
	{provider: "openai", modelID: "gpt-4o", displayName: "GPT-4o", costTier: jevstore.MaxCostTierStandard, tools: true, vision: true, contextWindow: 128000},
	{provider: "openai", modelID: "o3", displayName: "OpenAI o3", costTier: jevstore.MaxCostTierFlagship, tools: true, vision: true, contextWindow: 200000},
}

func isRetiredCloudVertexModel(provider, modelID string) bool {
	if !strings.EqualFold(strings.TrimSpace(provider), "google") {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(modelID))
	return strings.HasPrefix(lower, "gemini-2.5-") ||
		strings.HasPrefix(lower, "gemini-2.0-") ||
		strings.HasPrefix(lower, "gemini-1.")
}

func cloudCatalogPresetFor(modelID string) (cloudCatalogPreset, bool) {
	for _, p := range defaultCloudCatalogPresets {
		if strings.EqualFold(p.modelID, modelID) {
			return p, true
		}
	}
	return cloudCatalogPreset{}, false
}

func supportsVisionModel(modelID string) bool {
	lower := strings.ToLower(modelID)
	return strings.Contains(lower, "gemini") || strings.Contains(lower, "claude") || strings.Contains(lower, "gpt-4o") || strings.Contains(lower, "o3")
}

type byokModelPreset struct {
	modelID       string
	displayName   string
	costTier      jevstore.MaxCostTier
	tools         bool
	vision        bool
	contextWindow int32
}

var teamByokPresetsByProvider = map[string][]byokModelPreset{
	"openai": {
		{modelID: "gpt-4o-mini", displayName: "GPT-4o Mini (Team BYOK)", costTier: jevstore.MaxCostTierEconomy, tools: true, vision: true, contextWindow: 128000},
		{modelID: "gpt-4o", displayName: "GPT-4o (Team BYOK)", costTier: jevstore.MaxCostTierStandard, tools: true, vision: true, contextWindow: 128000},
		{modelID: "o3", displayName: "o3 Reasoning (Team BYOK)", costTier: jevstore.MaxCostTierFlagship, tools: true, vision: true, contextWindow: 200000},
	},
	"anthropic": {
		{modelID: "claude-3-5-haiku", displayName: "Claude Haiku (Team BYOK)", costTier: jevstore.MaxCostTierEconomy, tools: true, vision: true, contextWindow: 200000},
		{modelID: "claude-4.6-sonnet", displayName: "Claude 4.6 Sonnet (Team BYOK)", costTier: jevstore.MaxCostTierStandard, tools: true, vision: true, contextWindow: 200000},
		{modelID: "claude-4.6-opus", displayName: "Claude 4.6 Opus (Team BYOK)", costTier: jevstore.MaxCostTierFlagship, tools: true, vision: true, contextWindow: 200000},
	},
	"google": {
		{modelID: "gemini-3-flash-preview", displayName: "Gemini 3 Flash Preview (Team BYOK)", costTier: jevstore.MaxCostTierEconomy, tools: true, vision: true, contextWindow: 1048576},
		{modelID: "gemini-3.1-pro-preview", displayName: "Gemini 3.1 Pro Preview (Team BYOK)", costTier: jevstore.MaxCostTierFlagship, tools: true, vision: true, contextWindow: 1048576},
	},
	"xai": {
		{modelID: "grok-3-mini", displayName: "Grok 3 Mini (Team BYOK)", costTier: jevstore.MaxCostTierEconomy, tools: true, vision: false, contextWindow: 131072},
		{modelID: "grok-3", displayName: "Grok 3 (Team BYOK)", costTier: jevstore.MaxCostTierFlagship, tools: true, vision: true, contextWindow: 131072},
	},
}

func (e *Engine) resolveEligibleModels(ctx context.Context, accountID, userID string) ([]CandidateModel, error) {
	if e.eligible != nil {
		return e.eligible.ListEligibleModels(ctx, accountID, userID)
	}

	acct, err := e.store.LookupAccount(ctx, accountID)
	if err != nil {
		acct = jevstore.AccountInfo{ID: accountID, Kind: "org", Name: accountID}
	}
	isOrg := strings.EqualFold(acct.Kind, "org")

	teamPol := tiersstore.TeamInferencePolicy{
		AccountID:        accountID,
		TeamTokenEnabled: true,
		TeamByokEnabled:  true,
	}
	teamPolFound := false
	activeTeamKeys := make(map[string]tiersstore.TeamByokKey)

	if e.tiers != nil && isOrg {
		pol, found, pErr := e.tiers.GetTeamPolicy(ctx, accountID)
		if pErr != nil {
			return nil, fmt.Errorf("jev: load team inference policy: %w", pErr)
		}
		teamPolFound = found
		if found {
			teamPol = pol
		}
		tKeys, kErr := e.tiers.ListTeamByokKeys(ctx, accountID)
		if kErr != nil {
			return nil, fmt.Errorf("jev: list team byok keys: %w", kErr)
		}
		for _, k := range tKeys {
			if k.Status == tiersstore.StatusActive {
				if _, exists := activeTeamKeys[k.Provider]; !exists {
					activeTeamKeys[k.Provider] = k
				}
			}
		}
	}

	seen := make(map[string]int, 16)
	out := make([]CandidateModel, 0, 16)
	appendUnique := func(c CandidateModel) {
		key := strings.ToLower(strings.TrimSpace(c.ModelRef))
		if key == "" {
			return
		}
		if idx, exists := seen[key]; exists {
			if len(c.Aliases) > 0 {
				existing := make(map[string]struct{}, len(out[idx].Aliases))
				for _, a := range out[idx].Aliases {
					existing[strings.ToLower(strings.TrimSpace(a))] = struct{}{}
				}
				for _, a := range c.Aliases {
					norm := strings.ToLower(strings.TrimSpace(a))
					if norm == "" {
						continue
					}
					if _, ok := existing[norm]; !ok {
						existing[norm] = struct{}{}
						out[idx].Aliases = append(out[idx].Aliases, a)
					}
				}
			}
			return
		}
		seen[key] = len(out)
		out = append(out, c)
	}

	// Tier 1: HuGo Cloud Inference models (respecting CR-034 4-layer governance:
	// Bifrost Router -> Plan -> Org cloud_inference_enabled / team_token_enabled / budget / allowlist).
	var gov tiersstore.CloudInferenceGovernance
	govLoaded := false
	if e.tiers != nil {
		if g, gErr := e.tiers.ResolveCloudInferenceGovernance(ctx, accountID); gErr == nil {
			gov = g
			govLoaded = true
		}
	}
	cloudAllowed := !isOrg || (teamPol.TeamTokenEnabled && teamPol.IsCloudInferenceEnabled())
	if govLoaded && !gov.CloudInferenceEnabled {
		cloudAllowed = false
	}
	if isOrg && cloudAllowed && teamPol.MonthlyBudgetMicros > 0 && e.tiers != nil {
		spend, sErr := e.tiers.MonthlyCloudTokenSpendMicros(ctx, accountID, e.clock.Now().UTC())
		if sErr != nil {
			return nil, fmt.Errorf("jev: load monthly cloud token spend: %w", sErr)
		}
		if spend >= teamPol.MonthlyBudgetMicros {
			cloudAllowed = false
		}
	}
	cloudModelAllowed := func(modelID string, aliases []string) bool {
		if govLoaded {
			if gov.BifrostModelsConfigured && !tiersstore.ModelMatchesAllowlist(modelID, aliases, gov.BifrostEnabledModels) {
				return false
			}
			if gov.PlanModelsConfigured && !tiersstore.ModelMatchesAllowlist(modelID, aliases, gov.PlanCloudInferenceModels) {
				return false
			}
		}
		if isOrg && teamPolFound && teamPol.IsEnabledModelsRestricted() && !tiersstore.ModelMatchesAllowlist(modelID, aliases, teamPol.EnabledModels) {
			return false
		}
		return true
	}
	if cloudAllowed {
		priceByModel := make(map[string]ports.PriceEntry)
		if e.prices != nil {
			if list, lErr := e.prices.ListPrices(ctx); lErr == nil {
				for _, p := range list {
					priceByModel[p.Model] = p
					if !p.Enabled || p.SKUKind != ports.UsageKindLLM {
						continue
					}
					if isRetiredCloudVertexModel(p.Provider, p.Model) {
						continue
					}
					preset, hasPreset := cloudCatalogPresetFor(p.Model)
					var aliases []string
					displayName := p.Model
					costTier := classifyCostTier(p.Model, p.InputPerMTokMicros)
					supportsTools := true
					supportsVision := supportsVisionModel(p.Model)
					contextWindow := int32(128000)
					if hasPreset {
						aliases = append([]string(nil), preset.aliases...)
						displayName = preset.displayName
						costTier = preset.costTier
						supportsTools = preset.tools
						supportsVision = preset.vision
						contextWindow = preset.contextWindow
					}
					if !cloudModelAllowed(p.Model, aliases) {
						continue
					}
					ref := tiersstore.CanonicalCloudModelRef(p.Provider, p.Model)
					appendUnique(CandidateModel{
						ModelRef:                ref,
						ModelID:                 p.Model,
						Aliases:                 aliases,
						DisplayName:             displayName,
						Provider:                p.Provider,
						KeySource:               KeySourceCloudBifrost,
						CompletionBillingSource: CompletionBillingHugoCloud,
						CostTier:                costTier,
						SupportsTools:           supportsTools,
						SupportsVision:          supportsVision,
						ContextWindow:           contextWindow,
						InputPerMTokMicros:      p.InputPerMTokMicros,
					})
				}
			}
		}
		for _, m := range defaultCloudCatalogPresets {
			if !cloudModelAllowed(m.modelID, m.aliases) {
				continue
			}
			ref := tiersstore.CanonicalCloudModelRef(m.provider, m.modelID)
			inCost := priceByModel[m.modelID].InputPerMTokMicros
			appendUnique(CandidateModel{
				ModelRef:                ref,
				ModelID:                 m.modelID,
				Aliases:                 append([]string(nil), m.aliases...),
				DisplayName:             m.displayName,
				Provider:                m.provider,
				KeySource:               KeySourceCloudBifrost,
				CompletionBillingSource: CompletionBillingHugoCloud,
				CostTier:                m.costTier,
				SupportsTools:           m.tools,
				SupportsVision:          m.vision,
				ContextWindow:           m.contextWindow,
				InputPerMTokMicros:      inCost,
			})
		}
	}

	// Tier 2: Team BYOK models (direct_provider; completion billed to tenant_byok).
	if isOrg && teamPol.TeamByokEnabled && len(activeTeamKeys) > 0 {
		providers := make([]string, 0, len(activeTeamKeys))
		for p := range activeTeamKeys {
			providers = append(providers, p)
		}
		sort.Strings(providers)
		for _, prov := range providers {
			for _, preset := range teamByokPresetsByProvider[prov] {
				ref := tiersstore.CanonicalTeamByokModelRef(prov, preset.modelID)
				if teamPolFound && !tiersstore.ModelMatchesAllowlist(ref, nil, teamPol.EnabledModels) {
					continue
				}
				appendUnique(CandidateModel{
					ModelRef:                ref,
					ModelID:                 preset.modelID,
					DisplayName:             preset.displayName,
					Provider:                prov,
					KeySource:               KeySourceTeamBYOK,
					CompletionBillingSource: CompletionBillingTenantBYOK,
					CostTier:                preset.costTier,
					SupportsTools:           preset.tools,
					SupportsVision:          preset.vision,
					ContextWindow:           preset.contextWindow,
				})
			}
		}
		for _, raw := range teamPol.EnabledModels {
			norm := strings.ToLower(strings.TrimSpace(raw))
			if !tiersstore.IsTeamByokModelRef(norm) {
				continue
			}
			rest := tiersstore.TrimTeamByokPrefix(norm)
			prov, mod, ok := strings.Cut(rest, "/")
			if !ok || prov == "" || mod == "" {
				continue
			}
			if _, hasKey := activeTeamKeys[prov]; !hasKey {
				continue
			}
			ref := tiersstore.CanonicalTeamByokModelRef(prov, mod)
			appendUnique(CandidateModel{
				ModelRef:                ref,
				ModelID:                 mod,
				DisplayName:             fmt.Sprintf("%s (%s Team BYOK)", mod, tiersstore.ProviderDisplayName(prov)),
				Provider:                prov,
				KeySource:               KeySourceTeamBYOK,
				CompletionBillingSource: CompletionBillingTenantBYOK,
				CostTier:                classifyCostTier(mod, 0),
				SupportsTools:           true,
				SupportsVision:          false,
				ContextWindow:           128000,
			})
		}
	}

	// Tier 3: Personal BYOK models (direct_provider; completion billed to personal_byok;
	// respects CR-034/CR-036 Org allow_personal_byok governance).
	personalByokAllowed := !isOrg || !teamPolFound || teamPol.IsPersonalByokAllowed()
	if govLoaded && !gov.PersonalTokensAllowed {
		personalByokAllowed = false
	}
	if personalByokAllowed && e.tiers != nil && strings.TrimSpace(userID) != "" {
		myKeys, kErr := e.tiers.ListUserByokKeys(ctx, accountID, userID)
		if kErr != nil {
			return nil, fmt.Errorf("jev: list personal byok keys: %w", kErr)
		}
		activeUserKeys := make(map[string]tiersstore.UserByokKey)
		for _, k := range myKeys {
			if k.Status == tiersstore.StatusActive {
				activeUserKeys[k.ID] = k
			}
		}
		if len(activeUserKeys) > 0 {
			myModels, mErr := e.tiers.ListUserByokModels(ctx, accountID, userID)
			if mErr != nil {
				return nil, fmt.Errorf("jev: list personal byok models: %w", mErr)
			}
			for _, m := range myModels {
				if !m.Enabled {
					continue
				}
				if _, active := activeUserKeys[m.KeyID]; !active {
					continue
				}
				appendUnique(CandidateModel{
					ModelRef:                m.ModelRef,
					ModelID:                 m.ModelID,
					DisplayName:             m.DisplayName,
					Provider:                m.Provider,
					KeySource:               KeySourcePersonalBYOK,
					CompletionBillingSource: CompletionBillingPersonalBYOK,
					CostTier:                classifyCostTier(m.ModelID, 0),
					SupportsTools:           m.SupportsTools,
					SupportsVision:          m.SupportsVision,
					ContextWindow:           m.ContextWindow,
				})
			}
		}
	}

	return out, nil
}

// --- Prompt Inspection & Candidate Scoring ---

// AnalyzePrompt extracts deterministic structural cues from prompt without calling
// any external network service or leaking raw prompt text into logs/tags.
func AnalyzePrompt(prompt string, simpleMax, complexMin int) PromptSignals {
	trimmed := strings.TrimSpace(prompt)
	charCount := len(trimmed)
	estTokens := (charCount + 3) / 4
	if charCount > 0 && estTokens == 0 {
		estTokens = 1
	}

	lower := strings.ToLower(trimmed)
	cues := make([]string, 0, 8)
	complexityScore := 0

	if charCount <= simpleMax {
		cues = append(cues, "short_prompt")
	} else if charCount >= complexMin {
		cues = append(cues, "long_prompt")
		complexityScore += 2
	} else {
		complexityScore++
	}

	if strings.Contains(trimmed, "```") ||
		containsAny(lower, "func ", "function ", "interface ", "sql", "migration", "refactor", "stack trace", "compile error") {
		cues = append(cues, "code_block")
		complexityScore += 2
	}
	if containsAny(lower, "architect", "design doc", "tradeoff", "distributed", "schema", "rfc", "threat model", "system design") {
		cues = append(cues, "architecture_design")
		complexityScore += 2
	}
	if containsAny(lower, "step by step", "root cause", "analyze", "compare", "prove", "optimize", "multi-step", "deep dive") {
		cues = append(cues, "multi_step_reasoning")
		complexityScore += 2
	}
	if containsAny(lower, "tool", "mcp", "calendar", "browser", "search", "fetch", "webhook", "api call", "automate") {
		cues = append(cues, "tool_automation")
		complexityScore++
	}
	if containsAny(lower, "debug", "race condition", "deadlock", "bug", "regression", "crash") {
		cues = append(cues, "debugging_analysis")
		complexityScore += 2
	}
	if containsAny(lower, "security", "vulnerability", "casbin", "rls", "rbac", "oauth", "encryption") {
		cues = append(cues, "security_review")
		complexityScore += 2
	}

	tier := ComplexitySimple
	switch {
	case complexityScore >= 3 || charCount >= complexMin:
		tier = ComplexityComplex
	case complexityScore >= 1 || charCount > simpleMax:
		tier = ComplexityMedium
	}

	return PromptSignals{
		CharCount:       charCount,
		EstimatedTokens: estTokens,
		ComplexityTier:  tier,
		Cues:            cues,
	}
}

func inferReasoningTier(signals PromptSignals, profile jevstore.Profile) ReasoningTier {
	if signals.ComplexityTier == ComplexityComplex {
		if profile.MaxCostTier == jevstore.MaxCostTierEconomy && profile.CostWeight >= 70 {
			return ReasoningTierMedium
		}
		return ReasoningTierHigh
	}
	if signals.ComplexityTier == ComplexityMedium {
		if profile.QualityWeight >= 70 || profile.RoutingRules.PreferReasoningModel {
			return ReasoningTierHigh
		}
		if profile.CostWeight >= 70 || profile.LatencyWeight >= 70 {
			return ReasoningTierLow
		}
		return ReasoningTierMedium
	}
	if profile.QualityWeight >= 80 && profile.CostWeight <= 15 {
		return ReasoningTierMedium
	}
	return ReasoningTierLow
}

func scoreAndSelectCandidate(
	candidates []CandidateModel,
	profile jevstore.Profile,
	signals PromptSignals,
	reasoning ReasoningTier,
) (CandidateModel, string) {
	// 1. If profile specifies explicit candidate_models, narrow to eligible matches in priority order.
	pool := candidates
	priorityIndex := make(map[string]int)
	if len(profile.CandidateModels) > 0 {
		narrowed := make([]CandidateModel, 0, len(candidates))
		for idx, wanted := range profile.CandidateModels {
			if m, ok := matchCandidate(candidates, wanted); ok {
				key := strings.ToLower(m.ModelRef)
				if _, seen := priorityIndex[key]; !seen {
					priorityIndex[key] = idx
					narrowed = append(narrowed, m)
				}
			}
		}
		if len(narrowed) > 0 {
			pool = narrowed
		}
	}

	// 2. Enforce max_cost_tier cap when eligible candidates exist within the tier cap.
	tierFiltered := filterByMaxCostTier(pool, profile.MaxCostTier)
	if len(tierFiltered) > 0 {
		pool = tierFiltered
	}

	// 3. Score each candidate deterministically using profile weights, prompt signals, and routing rules.
	hasToolCue := sliceContains(signals.Cues, "tool_automation")
	hasReasoningCue := sliceContains(signals.Cues, "architecture_design") ||
		sliceContains(signals.Cues, "multi_step_reasoning") ||
		sliceContains(signals.Cues, "debugging_analysis") ||
		sliceContains(signals.Cues, "security_review")

	bestIdx := 0
	bestScore := -1_000_000
	for i, c := range pool {
		costScore := tierCostScore(c.CostTier)
		qualityScore := tierQualityScore(c.CostTier)
		latencyScore := tierLatencyScore(c.CostTier, c.ModelID)

		// Prompt complexity adapts effective preference: complex prompts boost quality; simple prompts boost latency/cost.
		effCostW := profile.CostWeight
		effQualW := profile.QualityWeight
		effLatW := profile.LatencyWeight
		switch signals.ComplexityTier {
		case ComplexitySimple:
			effCostW += 15
			effLatW += 15
		case ComplexityComplex:
			effQualW += 30
		}

		score := (effCostW * costScore) + (effQualW * qualityScore) + (effLatW * latencyScore)

		// Priority list tie-breaker (earlier entry in profile.CandidateModels gets strong preference).
		if pIdx, ok := priorityIndex[strings.ToLower(c.ModelRef)]; ok {
			score += (len(profile.CandidateModels) - pIdx) * 350
		}

		// Routing rule hints.
		if profile.RoutingRules.PreferBYOK && (c.KeySource == KeySourceTeamBYOK || c.KeySource == KeySourcePersonalBYOK) {
			score += 900
		}
		if (profile.RoutingRules.PreferToolsModel || hasToolCue) && c.SupportsTools {
			score += 250
		}
		if (profile.RoutingRules.PreferReasoningModel || hasReasoningCue) && c.CostTier == jevstore.MaxCostTierFlagship {
			score += 400
		}
		if reasoning == ReasoningTierLow && c.CostTier == jevstore.MaxCostTierEconomy {
			score += 350
		}
		if reasoning == ReasoningTierHigh && c.CostTier == jevstore.MaxCostTierFlagship {
			score += 450
		}

		if score > bestScore || (score == bestScore && c.ModelRef < pool[bestIdx].ModelRef) {
			bestScore = score
			bestIdx = i
		}
	}

	chosen := pool[bestIdx]
	detail := fmt.Sprintf("Weights(cost=%d,quality=%d,latency=%d), max_cost_tier=%s, reasoning=%s.",
		profile.CostWeight, profile.QualityWeight, profile.LatencyWeight, profile.MaxCostTier, reasoning)
	return chosen, detail
}

func filterByMaxCostTier(pool []CandidateModel, maxTier jevstore.MaxCostTier) []CandidateModel {
	maxRank := costTierRank(maxTier)
	out := make([]CandidateModel, 0, len(pool))
	for _, c := range pool {
		if costTierRank(c.CostTier) <= maxRank {
			out = append(out, c)
		}
	}
	return out
}

func costTierRank(t jevstore.MaxCostTier) int {
	switch t {
	case jevstore.MaxCostTierEconomy:
		return 1
	case jevstore.MaxCostTierStandard:
		return 2
	default:
		return 3
	}
}

func tierCostScore(t jevstore.MaxCostTier) int {
	switch t {
	case jevstore.MaxCostTierEconomy:
		return 100
	case jevstore.MaxCostTierStandard:
		return 55
	default:
		return 15
	}
}

func tierQualityScore(t jevstore.MaxCostTier) int {
	switch t {
	case jevstore.MaxCostTierFlagship:
		return 100
	case jevstore.MaxCostTierStandard:
		return 75
	default:
		return 40
	}
}

func tierLatencyScore(t jevstore.MaxCostTier, modelID string) int {
	lower := strings.ToLower(modelID)
	if strings.Contains(lower, "flash") || strings.Contains(lower, "mini") || strings.Contains(lower, "haiku") || strings.Contains(lower, "nano") {
		return 100
	}
	switch t {
	case jevstore.MaxCostTierEconomy:
		return 95
	case jevstore.MaxCostTierStandard:
		return 65
	default:
		return 30
	}
}

func classifyCostTier(modelID string, inputPerMTokMicros int64) jevstore.MaxCostTier {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if strings.Contains(lower, "flash") || strings.Contains(lower, "mini") ||
		strings.Contains(lower, "haiku") || strings.Contains(lower, "nano") ||
		strings.Contains(lower, "lite") || strings.Contains(lower, "fast") {
		return jevstore.MaxCostTierEconomy
	}
	if strings.Contains(lower, "opus") || strings.Contains(lower, "o1") ||
		strings.Contains(lower, "o3") || strings.Contains(lower, "pro") ||
		strings.Contains(lower, "gpt-5") || strings.Contains(lower, "grok-3") && !strings.Contains(lower, "mini") {
		return jevstore.MaxCostTierFlagship
	}
	if inputPerMTokMicros > 0 {
		if inputPerMTokMicros <= 1_000_000 {
			return jevstore.MaxCostTierEconomy
		}
		if inputPerMTokMicros >= 5_000_000 {
			return jevstore.MaxCostTierFlagship
		}
	}
	return jevstore.MaxCostTierStandard
}

func matchCandidate(candidates []CandidateModel, rawRef string) (CandidateModel, bool) {
	needle := strings.ToLower(strings.TrimSpace(rawRef))
	if needle == "" {
		return CandidateModel{}, false
	}
	// Pass 1: exact ModelRef match.
	for _, c := range candidates {
		if strings.ToLower(strings.TrimSpace(c.ModelRef)) == needle {
			return c, true
		}
	}
	// Pass 2: exact ModelID or suffix match after provider slash (e.g. "gemini-3.1-pro" or "google/gemini-3.1-pro").
	for _, c := range candidates {
		if strings.ToLower(strings.TrimSpace(c.ModelID)) == needle {
			return c, true
		}
		provMod := strings.ToLower(c.Provider + "/" + c.ModelID)
		if provMod == needle {
			return c, true
		}
		if strings.HasSuffix(strings.ToLower(c.ModelRef), "/"+needle) {
			return c, true
		}
	}
	// Pass 3: match canonical aliases (e.g. legacy "cloud:google/gemini-2.5-flash" or
	// "google/gemini-3-flash" matching live "cloud:google/gemini-3-flash-preview").
	for _, c := range candidates {
		prefix := ""
		if idx := strings.Index(c.ModelRef, ":"); idx >= 0 {
			prefix = strings.ToLower(c.ModelRef[:idx+1])
		}
		prov := strings.ToLower(strings.TrimSpace(c.Provider))
		for _, alias := range c.Aliases {
			a := strings.ToLower(strings.TrimSpace(alias))
			if a == "" {
				continue
			}
			if needle == a || (prov != "" && needle == prov+"/"+a) || (prefix != "" && prov != "" && needle == prefix+prov+"/"+a) {
				return c, true
			}
		}
	}
	return CandidateModel{}, false
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func sliceContains(items []string, needle string) bool {
	for _, it := range items {
		if it == needle {
			return true
		}
	}
	return false
}
