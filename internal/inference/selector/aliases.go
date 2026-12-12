package selector

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/pkg/ports"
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

// PriceListCatalogProvider overlays active chat/LLM rows from the global
// price_list table (0008_billing.sql + 0016_model_profiles_and_selection_policy.sql
// + 0017_usage_metering_tags.sql) on top of DefaultCloudCatalog (fallback).
// Both router_eligible=true and router_eligible=false active rows are returned
// with RouterEligible preserved so FilterCandidates restricts automatic/profile
// routing while CheckManualCandidate enforces MaxCostTier across every enabled
// cloud model. Models explicitly disabled (enabled=false) or outside their
// [effective_from, effective_to) window with no active row are excluded even if
// present in fallback; non-chat SKUs (embedding, router, rerank, voice,
// storage, browser, etc.) and staged/versioned keys (@, !) are ignored.
type PriceListCatalogProvider struct {
	db       *gorm.DB
	fallback []modelselect.SelectionCandidate
	clock    ports.Clock
}

// NewPriceListCatalogProvider builds a SQL-backed catalog provider that
// overlays active price_list chat/LLM rows on top of fallback (defaulting to
// DefaultCloudCatalog()).
func NewPriceListCatalogProvider(db *gorm.DB, fallback []modelselect.SelectionCandidate) *PriceListCatalogProvider {
	if len(fallback) == 0 {
		fallback = DefaultCloudCatalog()
	}
	return &PriceListCatalogProvider{
		db:       db,
		fallback: fallback,
		clock:    ports.RealClock{},
	}
}

// WithClock configures the clock used to evaluate [effective_from, effective_to)
// rate-card windows. Passing nil preserves the current clock.
func (p *PriceListCatalogProvider) WithClock(clk ports.Clock) *PriceListCatalogProvider {
	if p != nil && clk != nil {
		p.clock = clk
	}
	return p
}

func (p *PriceListCatalogProvider) now() time.Time {
	if p != nil && p.clock != nil {
		return p.clock.Now().UTC()
	}
	return time.Now().UTC()
}

type priceListRow struct {
	Model                   string
	Provider                string
	UpstreamModel           string
	Enabled                 bool
	Aliases                 string
	CostTier                string
	SupportsReasoningEffort bool
	RouterEligible          bool
	HasRouterEligible       bool
	SKUKind                 string
	EffectiveFrom           time.Time
	EffectiveTo             *time.Time
}

type activePriceCandidate struct {
	cand                modelselect.SelectionCandidate
	effectiveFrom       time.Time
	exactCanonicalModel bool
}

// ListCloudCandidates overlays active chat/LLM models from price_list on top of
// p.fallback (DefaultCloudCatalog), excluding non-LLM sku_kinds, staged/versioned
// keys, disabled/expired/future rows, and deduplicating canonical Refs
// deterministically.
func (p *PriceListCatalogProvider) ListCloudCandidates(ctx context.Context) ([]modelselect.SelectionCandidate, error) {
	if p == nil || p.db == nil {
		return NewStaticCatalogProvider(p.fallback).ListCloudCandidates(ctx)
	}

	sqlRows, err := p.db.WithContext(ctx).
		Table("price_list").
		Order("model ASC").
		Rows()
	if err != nil {
		return nil, err
	}
	defer func() { _ = sqlRows.Close() }()

	rows, err := scanPriceListRows(sqlRows)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return NewStaticCatalogProvider(p.fallback).ListCloudCandidates(ctx)
	}

	defaultsByRef := make(map[string]modelselect.SelectionCandidate, len(p.fallback))
	for _, d := range p.fallback {
		if dp, parseErr := modelselect.ParseModelRef(d.Ref); parseErr == nil && dp.Scope == modelselect.ProviderScopeCloud {
			cp := d
			cp.Ref = dp.String()
			cp.Aliases = slices.Clone(d.Aliases)
			defaultsByRef[cp.Ref] = cp
		}
	}

	now := p.now()
	activeByRef := make(map[string]activePriceCandidate, len(rows))
	inactiveRefs := make(map[string]bool)
	extraRefs := make([]string, 0)
	seenExtra := make(map[string]bool)

	for _, row := range rows {
		if containsStagedKeyMarker(row.Model) {
			continue
		}
		if !isChatLLMSKUKind(row.SKUKind) {
			continue
		}

		parsed, ok := resolvePriceRowCloudRef(row)
		if !ok {
			continue
		}
		canon := parsed.String()

		if !isPriceRowActiveAt(row, now) {
			inactiveRefs[canon] = true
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

		def, hasDefault := defaultsByRef[canon]
		tier := resolvePriceListCostTier(row.CostTier, def, hasDefault)

		routerEligible := true
		if row.HasRouterEligible {
			routerEligible = row.RouterEligible
		} else if hasDefault {
			routerEligible = def.RouterEligible
		}

		cand := modelselect.SelectionCandidate{
			Ref:                     canon,
			Scope:                   modelselect.ProviderScopeCloud,
			Provider:                parsed.Provider,
			Model:                   parsed.Model,
			DisplayName:             parsed.Model,
			Aliases:                 aliases,
			CostTier:                tier,
			SupportsTools:           true,
			SupportsVision:          true,
			SupportsReasoningEffort: row.SupportsReasoningEffort,
			RouterEligible:          routerEligible,
		}
		if hasDefault {
			cand.DisplayName = def.DisplayName
			cand.ContextWindow = def.ContextWindow
			cand.SupportsTools = def.SupportsTools
			cand.SupportsVision = def.SupportsVision
			cand.SupportsReasoningEffort = row.SupportsReasoningEffort || def.SupportsReasoningEffort
			for _, a := range def.Aliases {
				cand.Aliases = appendUniqueLower(cand.Aliases, a)
			}
		}

		entry := activePriceCandidate{
			cand:                cand,
			effectiveFrom:       row.EffectiveFrom.UTC(),
			exactCanonicalModel: strings.EqualFold(strings.TrimSpace(row.Model), parsed.Provider+"/"+parsed.Model),
		}
		if prev, dup := activeByRef[canon]; dup {
			activeByRef[canon] = mergeDuplicatePriceCandidates(prev, entry)
		} else {
			activeByRef[canon] = entry
			if !hasDefault && !seenExtra[canon] {
				seenExtra[canon] = true
				extraRefs = append(extraRefs, canon)
			}
		}
	}

	slices.Sort(extraRefs)

	out := make([]modelselect.SelectionCandidate, 0, len(p.fallback)+len(extraRefs))
	emitted := make(map[string]bool, len(p.fallback)+len(extraRefs))
	for _, d := range p.fallback {
		dp, parseErr := modelselect.ParseModelRef(d.Ref)
		if parseErr != nil || dp.Scope != modelselect.ProviderScopeCloud {
			continue
		}
		canon := dp.String()
		if emitted[canon] {
			continue
		}
		emitted[canon] = true
		if active, ok := activeByRef[canon]; ok {
			out = append(out, active.cand)
			continue
		}
		if inactiveRefs[canon] {
			continue
		}
		cp := d
		cp.Ref = canon
		cp.Aliases = slices.Clone(d.Aliases)
		out = append(out, cp)
	}
	for _, canon := range extraRefs {
		if emitted[canon] {
			continue
		}
		emitted[canon] = true
		out = append(out, activeByRef[canon].cand)
	}
	return out, nil
}

func scanPriceListRows(sqlRows *sql.Rows) ([]priceListRow, error) {
	cols, err := sqlRows.Columns()
	if err != nil {
		return nil, err
	}
	colIdx := make(map[string]int, len(cols))
	for i, c := range cols {
		colIdx[strings.ToLower(strings.TrimSpace(c))] = i
	}

	var rows []priceListRow
	raw := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range raw {
		ptrs[i] = &raw[i]
	}

	for sqlRows.Next() {
		for i := range raw {
			raw[i] = nil
		}
		if err := sqlRows.Scan(ptrs...); err != nil {
			return nil, err
		}
		var r priceListRow
		if idx, ok := colIdx["model"]; ok {
			r.Model = sqlValString(raw[idx])
		}
		if idx, ok := colIdx["provider"]; ok {
			r.Provider = sqlValString(raw[idx])
		}
		if idx, ok := colIdx["upstream_model"]; ok {
			r.UpstreamModel = sqlValString(raw[idx])
		}
		if idx, ok := colIdx["enabled"]; ok {
			r.Enabled = sqlValBool(raw[idx], false)
		}
		if idx, ok := colIdx["aliases"]; ok {
			r.Aliases = sqlValString(raw[idx])
		}
		if idx, ok := colIdx["cost_tier"]; ok {
			r.CostTier = sqlValString(raw[idx])
		}
		if idx, ok := colIdx["supports_reasoning_effort"]; ok {
			r.SupportsReasoningEffort = sqlValBool(raw[idx], false)
		}
		if idx, ok := colIdx["router_eligible"]; ok {
			r.HasRouterEligible = true
			r.RouterEligible = sqlValBool(raw[idx], true)
		}
		if idx, ok := colIdx["sku_kind"]; ok {
			r.SKUKind = sqlValString(raw[idx])
		}
		if idx, ok := colIdx["effective_from"]; ok {
			if t, okTime := sqlValTime(raw[idx]); okTime {
				r.EffectiveFrom = t
			}
		}
		if idx, ok := colIdx["effective_to"]; ok {
			if t, okTime := sqlValTime(raw[idx]); okTime {
				r.EffectiveTo = &t
			}
		}
		rows = append(rows, r)
	}
	if err := sqlRows.Err(); err != nil {
		return nil, err
	}
	return rows, nil
}

func sqlValString(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case []byte:
		return string(x)
	default:
		return ""
	}
}

func sqlValBool(v any, defaultVal bool) bool {
	switch x := v.(type) {
	case nil:
		return defaultVal
	case bool:
		return x
	case int64:
		return x != 0
	case int32:
		return x != 0
	case int:
		return x != 0
	case string:
		s := strings.ToLower(strings.TrimSpace(x))
		return s == "1" || s == "true" || s == "t" || s == "yes"
	case []byte:
		s := strings.ToLower(strings.TrimSpace(string(x)))
		return s == "1" || s == "true" || s == "t" || s == "yes"
	default:
		return defaultVal
	}
}

func sqlValTime(v any) (time.Time, bool) {
	switch x := v.(type) {
	case nil:
		return time.Time{}, false
	case time.Time:
		if x.IsZero() {
			return time.Time{}, false
		}
		return x.UTC(), true
	case *time.Time:
		if x == nil || x.IsZero() {
			return time.Time{}, false
		}
		return x.UTC(), true
	case string:
		return parseFlexibleSQLTime(x)
	case []byte:
		return parseFlexibleSQLTime(string(x))
	default:
		return time.Time{}, false
	}
}

func parseFlexibleSQLTime(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999Z07:00",
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05Z07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

func hasNonCloudScopePrefix(raw string) bool {
	lower := strings.ToLower(strings.TrimSpace(raw))
	return strings.HasPrefix(lower, string(modelselect.ProviderScopeLocal)+":")
}

// resolvePriceRowCloudRef derives the canonical cloud:<provider>/<model> ref
// for a price_list row. It resolves row.Model first (qualifying bare model IDs
// with row.Provider when present) so logical SKUs such as "hugo/fast" or
// "hugo/smart" with a backing upstream_model (e.g. "google/gemini-2.5-flash")
// are always keyed by their own SKU rather than mutating or disabling the
// backing provider model. It falls back to row.UpstreamModel (likewise
// qualified with row.Provider when bare) only when row.Model is empty or is a
// bare alias with no row.Provider.
func resolvePriceRowCloudRef(row priceListRow) (modelselect.NamespacedModelRef, bool) {
	provider := strings.ToLower(strings.TrimSpace(row.Provider))
	model := strings.TrimSpace(row.Model)
	upstream := strings.TrimSpace(row.UpstreamModel)

	if model != "" {
		if hasNonCloudScopePrefix(model) {
			return modelselect.NamespacedModelRef{}, false
		}
		if ref, ok := qualifyCloudModelRef(model, provider); ok {
			return ref, true
		}
		if strings.Contains(model, "/") || strings.HasPrefix(strings.ToLower(model), string(modelselect.ProviderScopeCloud)+":") {
			return modelselect.NamespacedModelRef{}, false
		}
	}

	if upstream != "" && !containsStagedKeyMarker(upstream) {
		if ref, ok := qualifyCloudModelRef(upstream, provider); ok {
			return ref, true
		}
	}
	return modelselect.NamespacedModelRef{}, false
}

func qualifyCloudModelRef(raw, provider string) (modelselect.NamespacedModelRef, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return modelselect.NamespacedModelRef{}, false
	}
	lower := strings.ToLower(trimmed)
	var candidate string
	switch {
	case hasNonCloudScopePrefix(trimmed):
		return modelselect.NamespacedModelRef{}, false
	case strings.HasPrefix(lower, string(modelselect.ProviderScopeCloud)+":"):
		candidate = "cloud:" + trimmed[len("cloud:"):]
	case strings.Contains(trimmed, "/"):
		candidate = "cloud:" + trimmed
	case provider != "":
		candidate = "cloud:" + provider + "/" + trimmed
	default:
		return modelselect.NamespacedModelRef{}, false
	}
	parsed, err := modelselect.ParseModelRef(candidate)
	if err != nil || parsed.Scope != modelselect.ProviderScopeCloud {
		return modelselect.NamespacedModelRef{}, false
	}
	return parsed, true
}

func containsStagedKeyMarker(s string) bool {
	return strings.Contains(s, "@") || strings.Contains(s, "!")
}

func isChatLLMSKUKind(skuKind string) bool {
	switch strings.ToLower(strings.TrimSpace(skuKind)) {
	case "", "llm", "chat":
		return true
	default:
		return false
	}
}

func isPriceRowActiveAt(row priceListRow, now time.Time) bool {
	if !row.Enabled {
		return false
	}
	if now.IsZero() {
		return true
	}
	utc := now.UTC()
	if !row.EffectiveFrom.IsZero() && utc.Before(row.EffectiveFrom.UTC()) {
		return false
	}
	if row.EffectiveTo != nil && !row.EffectiveTo.IsZero() && !utc.Before(row.EffectiveTo.UTC()) {
		return false
	}
	return true
}

func resolvePriceListCostTier(rawTier string, def modelselect.SelectionCandidate, hasDefault bool) modelselect.CostTier {
	tier := modelselect.CostTier(strings.ToLower(strings.TrimSpace(rawTier)))
	if !tier.Valid() {
		if hasDefault && def.CostTier.Valid() {
			return def.CostTier
		}
		return modelselect.CostTierStandard
	}
	// price_list.cost_tier carries SQL `DEFAULT 'standard'` (0016), so seeded
	// manifests that omit cost_tier (e.g. 255-xai-models.yaml) land with
	// 'standard'. Preserve curated flagship/economy tiers from DefaultCloudCatalog
	// unless an explicit non-default tier overrides them.
	if hasDefault && tier == modelselect.CostTierStandard && def.CostTier.Valid() && def.CostTier != modelselect.CostTierStandard {
		return def.CostTier
	}
	return tier
}

func mergeDuplicatePriceCandidates(prev, next activePriceCandidate) activePriceCandidate {
	winner, loser := prev, next
	if next.effectiveFrom.After(prev.effectiveFrom) ||
		(next.effectiveFrom.Equal(prev.effectiveFrom) && next.exactCanonicalModel && !prev.exactCanonicalModel) {
		winner, loser = next, prev
	}
	mergedAliases := slices.Clone(winner.cand.Aliases)
	for _, a := range loser.cand.Aliases {
		mergedAliases = appendUniqueLower(mergedAliases, a)
	}
	winner.cand.Aliases = mergedAliases
	return winner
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
