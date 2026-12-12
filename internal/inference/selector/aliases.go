package selector

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// CatalogProvider supplies the router-eligible cloud model candidates from
// price_list (aliases, cost_tier, supports_reasoning_effort, router_eligible).
type CatalogProvider interface {
	ListCloudCandidates(ctx context.Context) ([]modelselect.SelectionCandidate, error)
}

// StaticCatalogProvider serves an immutable in-memory slice of cloud candidates.
type StaticCatalogProvider struct {
	candidates []modelselect.SelectionCandidate
}

// NewStaticCatalogProvider wraps candidates as a defensive copy.
func NewStaticCatalogProvider(candidates []modelselect.SelectionCandidate) *StaticCatalogProvider {
	cp := make([]modelselect.SelectionCandidate, len(candidates))
	for i, c := range candidates {
		c.Aliases = slices.Clone(c.Aliases)
		cp[i] = c
	}
	return &StaticCatalogProvider{candidates: cp}
}

// ListCloudCandidates returns a defensive copy of the static catalog.
func (p *StaticCatalogProvider) ListCloudCandidates(context.Context) ([]modelselect.SelectionCandidate, error) {
	if p == nil {
		return DefaultCloudCatalog(), nil
	}
	out := make([]modelselect.SelectionCandidate, len(p.candidates))
	for i, c := range p.candidates {
		c.Aliases = slices.Clone(c.Aliases)
		out[i] = c
	}
	return out, nil
}

// DefaultCloudCatalog returns the canonical CR-010 cloud candidate catalog
// covering NEON, Haiku, Sonnet, Opus, Grok, GPT, Flash, HUGO Fast, and HUGO Smart.
func DefaultCloudCatalog() []modelselect.SelectionCandidate {
	return []modelselect.SelectionCandidate{
		{
			Ref:                     "cloud:google/gemini-4-neon",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "google",
			Model:                   "gemini-4-neon",
			DisplayName:             "Gemini 4 NEON",
			Aliases:                 []string{"neon", "gemini-neon", "gemini-4-neon"},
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
			Aliases:                 []string{"haiku", "claude-haiku", "haiku-4-5"},
			CostTier:                modelselect.CostTierEconomy,
			ContextWindow:           200000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:anthropic/claude-sonnet-4-6",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "anthropic",
			Model:                   "claude-sonnet-4-6",
			DisplayName:             "Claude Sonnet 4.6",
			Aliases:                 []string{"sonnet", "claude-sonnet", "sonnet-4-6"},
			CostTier:                modelselect.CostTierStandard,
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
			Aliases:                 []string{"opus", "claude-opus", "opus-4-6"},
			CostTier:                modelselect.CostTierFlagship,
			ContextWindow:           200000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:xai/grok-4",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "xai",
			Model:                   "grok-4",
			DisplayName:             "Grok 4",
			Aliases:                 []string{"grok", "grok-4"},
			CostTier:                modelselect.CostTierFlagship,
			ContextWindow:           256000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:openai/gpt-5",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "openai",
			Model:                   "gpt-5",
			DisplayName:             "GPT-5",
			Aliases:                 []string{"gpt", "gpt-5", "gpt5"},
			CostTier:                modelselect.CostTierStandard,
			ContextWindow:           400000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:google/gemini-3-flash",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "google",
			Model:                   "gemini-3-flash",
			DisplayName:             "Gemini 3 Flash",
			Aliases:                 []string{"flash", "gemini-flash", "gemini-3-flash"},
			CostTier:                modelselect.CostTierEconomy,
			ContextWindow:           1000000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
		{
			Ref:                     "cloud:hugo/fast",
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                "hugo",
			Model:                   "fast",
			DisplayName:             "HUGO Fast",
			Aliases:                 []string{"fast", "hugo-fast"},
			CostTier:                modelselect.CostTierEconomy,
			ContextWindow:           128000,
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
			Aliases:                 []string{"smart", "auto", "hugo-smart"},
			CostTier:                modelselect.CostTierStandard,
			ContextWindow:           200000,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: true,
			RouterEligible:          true,
		},
	}
}

// PriceListCatalogProvider reads enabled rows from the global price_list table
// (0008_billing.sql + 0016_model_profiles_and_selection_policy.sql) and merges
// alias and cost-tier metadata into SelectionCandidates. Both router_eligible=true
// and router_eligible=false rows are returned with RouterEligible preserved so
// FilterCandidates restricts automatic/profile routing while CheckManualCandidate
// can enforce MaxCostTier across every enabled cloud model.
type PriceListCatalogProvider struct {
	db       *gorm.DB
	fallback []modelselect.SelectionCandidate
}

// NewPriceListCatalogProvider builds a SQL-backed catalog provider with a
// fallback slice used only if price_list has no enabled rows yet.
func NewPriceListCatalogProvider(db *gorm.DB, fallback []modelselect.SelectionCandidate) *PriceListCatalogProvider {
	if len(fallback) == 0 {
		fallback = DefaultCloudCatalog()
	}
	return &PriceListCatalogProvider{db: db, fallback: fallback}
}

type priceListRow struct {
	Model                   string `gorm:"column:model"`
	UpstreamModel           string `gorm:"column:upstream_model"`
	Enabled                 bool   `gorm:"column:enabled"`
	Aliases                 string `gorm:"column:aliases"`
	CostTier                string `gorm:"column:cost_tier"`
	SupportsReasoningEffort bool   `gorm:"column:supports_reasoning_effort"`
	RouterEligible          bool   `gorm:"column:router_eligible"`
}

// ListCloudCandidates loads all enabled cloud models from price_list (both
// router-eligible and manual-only) with RouterEligible preserved accurately.
func (p *PriceListCatalogProvider) ListCloudCandidates(ctx context.Context) ([]modelselect.SelectionCandidate, error) {
	if p == nil || p.db == nil {
		return NewStaticCatalogProvider(p.fallback).ListCloudCandidates(ctx)
	}
	var rows []priceListRow
	err := p.db.WithContext(ctx).
		Table("price_list").
		Select("model, upstream_model, enabled, aliases, cost_tier, supports_reasoning_effort, router_eligible").
		Where("enabled = ?", true).
		Order("model ASC").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return NewStaticCatalogProvider(p.fallback).ListCloudCandidates(ctx)
	}

	defaultsByRef := make(map[string]modelselect.SelectionCandidate, len(p.fallback))
	for _, d := range p.fallback {
		defaultsByRef[d.Ref] = d
	}

	out := make([]modelselect.SelectionCandidate, 0, len(rows))
	for _, row := range rows {
		rawRef := strings.TrimSpace(row.UpstreamModel)
		if rawRef == "" {
			rawRef = strings.TrimSpace(row.Model)
		}
		if !strings.HasPrefix(strings.ToLower(rawRef), "cloud:") {
			if !strings.Contains(rawRef, "/") {
				continue
			}
			rawRef = "cloud:" + rawRef
		}
		parsed, parseErr := modelselect.ParseModelRef(rawRef)
		if parseErr != nil || parsed.Scope != modelselect.ProviderScopeCloud {
			continue
		}
		var aliases []string
		if rawAliases := strings.TrimSpace(row.Aliases); rawAliases != "" {
			_ = json.Unmarshal([]byte(rawAliases), &aliases)
		}
		if m := strings.TrimSpace(row.Model); m != "" {
			aliases = appendUniqueLower(aliases, m)
		}
		for _, a := range inferFamilyAliases(parsed.Provider, parsed.Model) {
			aliases = appendUniqueLower(aliases, a)
		}
		tier := modelselect.CostTier(strings.ToLower(strings.TrimSpace(row.CostTier)))
		if !tier.Valid() {
			tier = modelselect.CostTierStandard
		}
		cand := modelselect.SelectionCandidate{
			Ref:                     parsed.String(),
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                parsed.Provider,
			Model:                   parsed.Model,
			DisplayName:             parsed.Model,
			Aliases:                 aliases,
			CostTier:                tier,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: row.SupportsReasoningEffort,
			RouterEligible:          row.RouterEligible,
		}
		if def, ok := defaultsByRef[cand.Ref]; ok {
			cand.DisplayName = def.DisplayName
			cand.ContextWindow = def.ContextWindow
			cand.SupportsTools = def.SupportsTools
			cand.SupportsVision = def.SupportsVision
			for _, a := range def.Aliases {
				cand.Aliases = appendUniqueLower(cand.Aliases, a)
			}
		}
		out = append(out, cand)
	}
	if len(out) == 0 {
		return NewStaticCatalogProvider(p.fallback).ListCloudCandidates(ctx)
	}
	return out, nil
}

// canonicalAliasFamilies lists the well-known short names supported by HUGO's
// natural-language alias resolver (NEON, haiku, sonnet, opus, grok, gpt, flash).
var canonicalAliasFamilies = []string{
	"neon",
	"haiku",
	"sonnet",
	"opus",
	"grok",
	"gpt",
	"flash",
}

// CanonicalAliasFamilies returns a copy of the built-in short-name families.
func CanonicalAliasFamilies() []string {
	return slices.Clone(canonicalAliasFamilies)
}

// ResolveAlias deterministically resolves an alias, model family name, or
// namespaced ref against the policy- and capability-filtered permitted slice.
// When preferLocal is true and the query is not explicitly scoped to "cloud:",
// matching local:* candidates rank ahead of cloud:* candidates.
func ResolveAlias(
	query string,
	permitted []modelselect.SelectionCandidate,
	preferLocal bool,
) (modelselect.SelectionCandidate, bool) {
	q := strings.TrimSpace(query)
	if q == "" || len(permitted) == 0 {
		return modelselect.SelectionCandidate{}, false
	}
	qLower := strings.ToLower(q)

	// Explicit canonical ref match first ("cloud:..." or "local:...").
	if strings.HasPrefix(qLower, "cloud:") || strings.HasPrefix(qLower, "local:") {
		if parsed, err := modelselect.ParseModelRef(q); err == nil {
			canon := parsed.String()
			for _, c := range permitted {
				if c.Ref == canon {
					return c, true
				}
			}
			// Case-insensitive model ID fallback for refs like local:Ollama/Qwen3.
			canonLower := strings.ToLower(canon)
			for _, c := range permitted {
				if strings.ToLower(c.Ref) == canonLower {
					return c, true
				}
			}
		}
		return modelselect.SelectionCandidate{}, false
	}

	// Score every permitted candidate; lower rank wins (stable on tie).
	bestIdx := -1
	bestScore := 1 << 30
	for i, c := range permitted {
		matchRank := candidateAliasMatchRank(c, qLower)
		if matchRank < 0 {
			continue
		}
		scopePenalty := 0
		if preferLocal {
			if c.Scope != modelselect.ProviderScopeLocal {
				scopePenalty = 10
			}
		} else {
			if c.Scope != modelselect.ProviderScopeCloud {
				scopePenalty = 10
			}
		}
		score := scopePenalty + matchRank
		if score < bestScore {
			bestScore = score
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return modelselect.SelectionCandidate{}, false
	}
	return permitted[bestIdx], true
}

// ResolveLocalPreference checks whether trusted profile instructions request
// local execution for the resolved target (or globally) and, when
// allowLocalBYOK is true, upgrades a cloud:* choice to the matching permitted
// local:* candidate.
func ResolveLocalPreference(
	instructions string,
	chosen modelselect.SelectionCandidate,
	permitted []modelselect.SelectionCandidate,
	allowLocalBYOK bool,
) (modelselect.SelectionCandidate, bool) {
	if !allowLocalBYOK || chosen.Scope == modelselect.ProviderScopeLocal || len(permitted) == 0 {
		return chosen, false
	}
	lowerInstr := strings.ToLower(instructions)
	if !instructionsMentionLocal(lowerInstr) {
		return chosen, false
	}

	// Determine the canonical family/alias tokens representing the chosen model.
	keys := candidateIdentityTokens(chosen)
	if !instructionsPreferLocalForModel(lowerInstr, chosen, keys) {
		return chosen, false
	}

	// 1. Exact provider/model mirror in local:* (e.g. cloud:anthropic/claude-opus-4-6 -> local:anthropic/claude-opus-4-6).
	mirror := "local:" + strings.ToLower(chosen.Provider) + "/" + chosen.Model
	if localCand, ok := ResolveAlias(mirror, permitted, true); ok && localCand.Scope == modelselect.ProviderScopeLocal {
		return localCand, true
	}

	// 2. Match any alias/family token strictly within local:* candidates.
	localOnly := filterCandidatesByScope(permitted, modelselect.ProviderScopeLocal)
	for _, key := range keys {
		if localCand, ok := ResolveAlias(key, localOnly, true); ok {
			return localCand, true
		}
	}
	return chosen, false
}

// ExtractExplicitModelRefs scans trusted profile instructions for explicit
// namespaced refs ("cloud:<provider>/<model>" or "local:<engine>/<model>").
func ExtractExplicitModelRefs(instructions string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, field := range strings.Fields(instructions) {
		clean := strings.Trim(field, ".,;:\"'()[]{}`")
		lower := strings.ToLower(clean)
		if !strings.HasPrefix(lower, "cloud:") && !strings.HasPrefix(lower, "local:") {
			continue
		}
		if parsed, err := modelselect.ParseModelRef(clean); err == nil {
			canon := parsed.String()
			if _, dup := seen[canon]; !dup {
				seen[canon] = struct{}{}
				out = append(out, canon)
			}
		}
	}
	return out
}

func candidateAliasMatchRank(c modelselect.SelectionCandidate, qLower string) int {
	// Rank 0: exact alias match from price_list.aliases or local_candidates[].aliases.
	for _, a := range c.Aliases {
		if strings.ToLower(strings.TrimSpace(a)) == qLower {
			return 0
		}
	}
	// Rank 1: exact model or provider/model match.
	modelLower := strings.ToLower(strings.TrimSpace(c.Model))
	provLower := strings.ToLower(strings.TrimSpace(c.Provider))
	if modelLower == qLower || provLower+"/"+modelLower == qLower {
		return 1
	}
	// Rank 2: inferred family match (e.g. "opus" -> "claude-opus-4-6", "grok" -> "xai/grok-4").
	for _, fam := range inferFamilyAliases(provLower, modelLower) {
		if fam == qLower {
			return 2
		}
	}
	// Rank 3: normalized substring match on model ID or display name.
	if strings.Contains(modelLower, qLower) || strings.Contains(strings.ToLower(c.DisplayName), qLower) {
		return 3
	}
	return -1
}

func inferFamilyAliases(provider, model string) []string {
	p := strings.ToLower(strings.TrimSpace(provider))
	m := strings.ToLower(strings.TrimSpace(model))
	var out []string
	for _, fam := range canonicalAliasFamilies {
		if strings.Contains(m, fam) {
			out = append(out, fam)
		}
	}
	if p == "xai" && !slices.Contains(out, "grok") {
		out = append(out, "grok")
	}
	if p == "openai" && strings.HasPrefix(m, "gpt") && !slices.Contains(out, "gpt") {
		out = append(out, "gpt")
	}
	return out
}

func candidateIdentityTokens(c modelselect.SelectionCandidate) []string {
	var tokens []string
	for _, fam := range inferFamilyAliases(c.Provider, c.Model) {
		tokens = appendUniqueLower(tokens, fam)
	}
	for _, a := range c.Aliases {
		tokens = appendUniqueLower(tokens, a)
	}
	tokens = appendUniqueLower(tokens, c.Model)
	return tokens
}

func instructionsMentionLocal(lowerInstr string) bool {
	return strings.Contains(lowerInstr, "local:") ||
		strings.Contains(lowerInstr, "local ") ||
		strings.Contains(lowerInstr, " local") ||
		strings.Contains(lowerInstr, "byok") ||
		strings.Contains(lowerInstr, "on-device") ||
		strings.Contains(lowerInstr, "ollama")
}

func instructionsPreferLocalForModel(lowerInstr string, chosen modelselect.SelectionCandidate, tokens []string) bool {
	// Explicit local:<provider>/<model> mention for this model.
	localExact := "local:" + strings.ToLower(chosen.Provider) + "/" + strings.ToLower(chosen.Model)
	if strings.Contains(lowerInstr, localExact) {
		return true
	}
	// Specific "local <alias>" or "local:<...alias...>" phrase.
	for _, tok := range tokens {
		if tok == "" {
			continue
		}
		if strings.Contains(lowerInstr, "local "+tok) ||
			strings.Contains(lowerInstr, "local-"+tok) ||
			strings.Contains(lowerInstr, "local:"+tok) ||
			strings.Contains(lowerInstr, "prefer local "+tok) ||
			strings.Contains(lowerInstr, "local byok "+tok) {
			return true
		}
		// Check whether "local" and this token appear within the same clause.
		for _, clause := range splitClauses(lowerInstr) {
			if strings.Contains(clause, tok) && instructionsMentionLocal(clause) {
				return true
			}
		}
	}
	// Global local-first directive ("prefer local", "use local when available")
	// when the directive is not restricted to a different specific model.
	globalPhrases := []string{"prefer local", "local first", "local-first", "use local when available", "local if available"}
	for _, phrase := range globalPhrases {
		if !strings.Contains(lowerInstr, phrase) {
			continue
		}
		// If the clause containing the global phrase does not name another
		// unrelated model family exclusively, apply local preference globally.
		for _, clause := range splitClauses(lowerInstr) {
			if !strings.Contains(clause, phrase) {
				continue
			}
			mentionsAnyOther := false
			mentionsThis := false
			for _, fam := range canonicalAliasFamilies {
				if strings.Contains(clause, fam) {
					if slices.Contains(tokens, fam) {
						mentionsThis = true
					} else {
						mentionsAnyOther = true
					}
				}
			}
			if mentionsThis || !mentionsAnyOther {
				return true
			}
		}
	}
	return false
}

func splitClauses(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == '.' || r == '\n'
	})
}

func filterCandidatesByScope(cands []modelselect.SelectionCandidate, scope modelselect.ProviderScope) []modelselect.SelectionCandidate {
	out := make([]modelselect.SelectionCandidate, 0, len(cands))
	for _, c := range cands {
		if c.Scope == scope {
			out = append(out, c)
		}
	}
	return out
}

func appendUniqueLower(dst []string, raw string) []string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return dst
	}
	for _, existing := range dst {
		if strings.ToLower(strings.TrimSpace(existing)) == v {
			return dst
		}
	}
	return append(dst, v)
}
