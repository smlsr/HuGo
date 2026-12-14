// Package proxy implements the HUGO Cloud OpenAI-compatible inference proxy
// (/api/v1/inference/models, /chat/completions, /responses, /embeddings):
// model catalog lookup, per-account and per-key rate limiting, platform-managed
// credit/budget reservation, unbuffered SSE/JSON passthrough via Bifrost
// virtual keys, and exact usage settlement (ticket INFER-PROXY).
package proxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	"github.com/hugo-ai/hugo/internal/httpx"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultCatalogLimit = 50
	maxCatalogLimit     = 200
	microsPerUSD        = 1_000_000.0
)

// ErrBYOKNotAllowed is returned when a caller tries to route a local:* or
// tenant BYOK credentialed request through the platform-managed Bifrost proxy.
var ErrBYOKNotAllowed = errors.New("tenant BYOK and local models are not accepted on the platform-managed inference proxy")

// ResolvedModel holds the resolved catalog row, upstream Bifrost target,
// provider identifier, and billing rate-card entry for an inference request.
type ResolvedModel struct {
	LogicalModel  string
	UpstreamModel string
	Provider      string
	CatalogModel  gen.InferenceModel
	Price         ports.PriceEntry
}

// Catalog reads enabled platform-managed inference models from price_list
// (with optional ports.PriceCatalog fallback for pure in-memory tests).
type Catalog struct {
	db       *gorm.DB
	dialect  storebilling.Dialect
	fallback ports.PriceCatalog
}

// NewCatalog constructs a model catalog backed by db (Postgres or SQLite)
// and/or a fallback ports.PriceCatalog.
func NewCatalog(db *gorm.DB, dialect storebilling.Dialect, fallback ports.PriceCatalog) *Catalog {
	if dialect == "" {
		dialect = storebilling.DialectPostgres
	}
	return &Catalog{
		db:       db,
		dialect:  dialect,
		fallback: fallback,
	}
}

// ApplyCatalogSQLiteSchema applies the full billing + metering SQLite schema
// plus the CR-010 (0016) additive columns on price_list so SQLite unit tests
// exercise the complete model catalog surface.
func ApplyCatalogSQLiteSchema(ctx context.Context, db *gorm.DB) error {
	if err := meter.ApplySQLiteSchema(ctx, db); err != nil {
		return err
	}
	cols := []struct {
		name string
		ddl  string
	}{
		{"aliases", "TEXT NOT NULL DEFAULT '[]'"},
		{"cost_tier", "TEXT NOT NULL DEFAULT 'standard'"},
		{"supports_reasoning_effort", "BOOLEAN NOT NULL DEFAULT 0"},
		{"router_eligible", "BOOLEAN NOT NULL DEFAULT 1"},
	}
	for _, col := range cols {
		exists, err := sqliteColumnExists(ctx, db, "price_list", col.name)
		if err != nil {
			return err
		}
		if exists {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE price_list ADD COLUMN %s %s", col.name, col.ddl)
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("proxy catalog: add price_list.%s: %w", col.name, err)
		}
	}
	return nil
}

func sqliteColumnExists(ctx context.Context, db *gorm.DB, table, column string) (bool, error) {
	type pragmaRow struct {
		Name string `gorm:"column:name"`
	}
	var rows []pragmaRow
	if err := db.WithContext(ctx).Raw("PRAGMA table_info(" + table + ")").Scan(&rows).Error; err != nil {
		return false, err
	}
	for _, r := range rows {
		if strings.EqualFold(r.Name, column) {
			return true, nil
		}
	}
	return false, nil
}

type catalogRow struct {
	Model                   string
	UpstreamModel           string
	Enabled                 bool
	InputPerMtokMicros      int64
	OutputPerMtokMicros     int64
	CacheReadPerMtokMicros  int64
	CacheWritePerMtokMicros int64
	ReasoningPerMtokMicros  int64
	EmbeddingPerMtokMicros  int64
	UnitPriceMicros         int64
	UnitKind                string
	MarkupBPS               int
	SKUKind                 string
	Provider                string
	RateCardVersion         string
	EffectiveFrom           *time.Time
	EffectiveTo             *time.Time
	AliasesRaw              string
	CostTier                string
	SupportsReasoningEffort bool
	RouterEligible          bool
}

// List returns one cursor-paginated page of enabled, currently-effective
// inference catalog entries sorted deterministically by logical model ID.
func (c *Catalog) List(ctx context.Context, cursorRaw string, limitRaw int, now time.Time) ([]gen.InferenceModel, string, error) {
	return c.ListFiltered(ctx, cursorRaw, limitRaw, now, nil)
}

// ListFiltered returns one cursor-paginated page of enabled, currently-effective
// inference catalog entries after applying an optional keep predicate BEFORE
// cursor/limit slicing so pagination counts and next_cursor remain exact.
func (c *Catalog) ListFiltered(
	ctx context.Context,
	cursorRaw string,
	limitRaw int,
	now time.Time,
	keep func(modelID, upstreamModel string, aliases []string) bool,
) ([]gen.InferenceModel, string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	limit := limitRaw
	if limit <= 0 {
		limit = defaultCatalogLimit
	}
	if limit > maxCatalogLimit {
		limit = maxCatalogLimit
	}

	afterID := ""
	if strings.TrimSpace(cursorRaw) != "" {
		decoded, err := httpx.DecodeCursor(cursorRaw)
		if err != nil {
			return nil, "", err
		}
		afterID = strings.TrimSpace(decoded)
	}

	rows, err := c.loadEnabledRows(ctx, now)
	if err != nil {
		return nil, "", err
	}

	sort.Slice(rows, func(i, j int) bool {
		return rows[i].Model < rows[j].Model
	})

	filtered := make([]catalogRow, 0, len(rows))
	for _, r := range rows {
		if !isInferenceSKUKind(r.SKUKind) {
			continue
		}
		if keep != nil && !keep(r.Model, r.UpstreamModel, parseAliases(r.AliasesRaw)) {
			continue
		}
		if afterID != "" && r.Model <= afterID {
			continue
		}
		filtered = append(filtered, r)
	}

	var nextCursor string
	if len(filtered) > limit {
		filtered = filtered[:limit]
		lastID := filtered[len(filtered)-1].Model
		nextCursor = httpx.EncodeCursor(lastID)
	}

	items := make([]gen.InferenceModel, 0, len(filtered))
	for _, r := range filtered {
		items = append(items, rowToGenModel(r))
	}
	return items, nextCursor, nil
}

// Resolve maps a caller-supplied model identifier (logical alias like
// "hugo/fast", optional "cloud:" prefix, alias listed in price_list.aliases,
// or pinned "<provider>/<model>" such as "xai/grok-4") to an active catalog
// entry and Bifrost upstream model target.
func (c *Catalog) Resolve(ctx context.Context, requestedModel string, now time.Time) (ResolvedModel, error) {
	raw := strings.TrimSpace(requestedModel)
	if raw == "" {
		return ResolvedModel{}, fmt.Errorf("%w: model is required", ports.ErrInvalidInput)
	}
	lower := strings.ToLower(raw)
	if inferencetiers.IsBYOKModelRef(lower) {
		return ResolvedModel{}, ErrBYOKNotAllowed
	}
	lookup := raw
	for strings.HasPrefix(strings.ToLower(lookup), "cloud:") {
		lookup = strings.TrimSpace(lookup[len("cloud:"):])
		if lookup == "" {
			return ResolvedModel{}, fmt.Errorf("%w: model is required", ports.ErrInvalidInput)
		}
		if inferencetiers.IsBYOKModelRef(lookup) {
			return ResolvedModel{}, ErrBYOKNotAllowed
		}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	rows, err := c.loadEnabledRows(ctx, now)
	if err != nil {
		return ResolvedModel{}, err
	}

	// Pass 1: exact logical model ID match.
	for _, r := range rows {
		if !isInferenceSKUKind(r.SKUKind) {
			continue
		}
		if strings.EqualFold(r.Model, lookup) {
			return buildResolved(r), nil
		}
	}
	// Pass 1b: canonical "<provider>/<model>" match for catalog rows whose logical model ID omits provider prefix.
	for _, r := range rows {
		if !isInferenceSKUKind(r.SKUKind) || strings.TrimSpace(r.Provider) == "" || strings.Contains(r.Model, "/") {
			continue
		}
		if strings.EqualFold(r.Provider+"/"+r.Model, lookup) {
			return buildResolved(r), nil
		}
	}
	// Pass 2: match declared CR-010 alias (exact or stripped of cloud:).
	for _, r := range rows {
		if !isInferenceSKUKind(r.SKUKind) {
			continue
		}
		for _, alias := range parseAliases(r.AliasesRaw) {
			a := strings.TrimSpace(alias)
			if strings.EqualFold(a, lookup) || strings.EqualFold(a, raw) {
				return buildResolved(r), nil
			}
		}
	}
	// Pass 3: match canonical upstream_model directly when enabled.
	for _, r := range rows {
		if !isInferenceSKUKind(r.SKUKind) {
			continue
		}
		if strings.EqualFold(r.UpstreamModel, lookup) {
			return buildResolved(r), nil
		}
	}

	return ResolvedModel{}, ports.ErrNotFound
}

func (c *Catalog) loadEnabledRows(ctx context.Context, now time.Time) ([]catalogRow, error) {
	if c.db != nil {
		rows, err := c.queryDB(ctx, now)
		if err == nil {
			return rows, nil
		}
		if c.fallback == nil {
			return nil, err
		}
	}
	if c.fallback != nil {
		entries, err := c.fallback.ListPrices(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]catalogRow, 0, len(entries))
		for _, e := range entries {
			if !e.ActiveAt(now) {
				continue
			}
			row, ok := priceEntryToCatalogRow(e)
			if !ok {
				continue
			}
			out = append(out, row)
		}
		return out, nil
	}
	return nil, nil
}

var allowedInferenceSKUKinds = []string{
	string(gen.InferenceModelSkuKindLlm),
	string(gen.InferenceModelSkuKindRouter),
	string(gen.InferenceModelSkuKindEmbedding),
	string(gen.InferenceModelSkuKindMultimodal),
}

func isInferenceSKUKind(raw string) bool {
	k := gen.InferenceModelSkuKind(strings.ToLower(strings.TrimSpace(raw)))
	return k.Valid()
}

func (c *Catalog) queryDB(ctx context.Context, now time.Time) ([]catalogRow, error) {
	hasCR010 := true
	hasCR012 := true
	if c.dialect == storebilling.DialectSQLite {
		ok10, err := sqliteColumnExists(ctx, c.db, "price_list", "aliases")
		if err != nil {
			return nil, err
		}
		hasCR010 = ok10
		ok12, err := sqliteColumnExists(ctx, c.db, "price_list", "sku_kind")
		if err != nil {
			return nil, err
		}
		hasCR012 = ok12
	}

	if hasCR010 && hasCR012 {
		type fullRow struct {
			Model                   string     `gorm:"column:model"`
			UpstreamModel           string     `gorm:"column:upstream_model"`
			Enabled                 bool       `gorm:"column:enabled"`
			InputPerMtokMicros      int64      `gorm:"column:input_per_mtok_micros"`
			OutputPerMtokMicros     int64      `gorm:"column:output_per_mtok_micros"`
			CacheReadPerMtokMicros  int64      `gorm:"column:cache_read_per_mtok_micros"`
			CacheWritePerMtokMicros int64      `gorm:"column:cache_write_per_mtok_micros"`
			ReasoningPerMtokMicros  int64      `gorm:"column:reasoning_per_mtok_micros"`
			EmbeddingPerMtokMicros  int64      `gorm:"column:embedding_per_mtok_micros"`
			UnitPriceMicros         int64      `gorm:"column:unit_price_micros"`
			UnitKind                string     `gorm:"column:unit_kind"`
			MarkupBPS               int        `gorm:"column:markup_bps"`
			SKUKind                 string     `gorm:"column:sku_kind"`
			Provider                string     `gorm:"column:provider"`
			RateCardVersion         string     `gorm:"column:rate_card_version"`
			EffectiveFrom           *time.Time `gorm:"column:effective_from"`
			EffectiveTo             *time.Time `gorm:"column:effective_to"`
			AliasesRaw              string     `gorm:"column:aliases"`
			CostTier                string     `gorm:"column:cost_tier"`
			SupportsReasoningEffort bool       `gorm:"column:supports_reasoning_effort"`
			RouterEligible          bool       `gorm:"column:router_eligible"`
		}
		var dbRows []fullRow
		err := c.db.WithContext(ctx).
			Table("price_list").
			Select(`model, upstream_model, enabled,
				input_per_mtok_micros, output_per_mtok_micros,
				cache_read_per_mtok_micros, cache_write_per_mtok_micros,
				reasoning_per_mtok_micros, embedding_per_mtok_micros,
				unit_price_micros, unit_kind, markup_bps, sku_kind, provider,
				rate_card_version, effective_from, effective_to,
				aliases, cost_tier, supports_reasoning_effort, router_eligible`).
			Where("enabled = ? AND LOWER(sku_kind) IN ?", true, allowedInferenceSKUKinds).
			Order("model ASC").
			Find(&dbRows).Error
		if err != nil {
			return nil, err
		}
		out := make([]catalogRow, 0, len(dbRows))
		for _, r := range dbRows {
			if !isActiveAt(r.EffectiveFrom, r.EffectiveTo, now) {
				continue
			}
			skuKind := strings.ToLower(strings.TrimSpace(r.SKUKind))
			if !isInferenceSKUKind(skuKind) {
				continue
			}
			out = append(out, catalogRow{
				Model:                   strings.TrimSpace(r.Model),
				UpstreamModel:           strings.TrimSpace(r.UpstreamModel),
				Enabled:                 r.Enabled,
				InputPerMtokMicros:      r.InputPerMtokMicros,
				OutputPerMtokMicros:     r.OutputPerMtokMicros,
				CacheReadPerMtokMicros:  r.CacheReadPerMtokMicros,
				CacheWritePerMtokMicros: r.CacheWritePerMtokMicros,
				ReasoningPerMtokMicros:  r.ReasoningPerMtokMicros,
				EmbeddingPerMtokMicros:  r.EmbeddingPerMtokMicros,
				UnitPriceMicros:         r.UnitPriceMicros,
				UnitKind:                strings.TrimSpace(r.UnitKind),
				MarkupBPS:               r.MarkupBPS,
				SKUKind:                 skuKind,
				Provider:                strings.TrimSpace(r.Provider),
				RateCardVersion:         strings.TrimSpace(r.RateCardVersion),
				EffectiveFrom:           r.EffectiveFrom,
				EffectiveTo:             r.EffectiveTo,
				AliasesRaw:              r.AliasesRaw,
				CostTier:                strings.TrimSpace(r.CostTier),
				SupportsReasoningEffort: r.SupportsReasoningEffort,
				RouterEligible:          r.RouterEligible,
			})
		}
		return out, nil
	}

	if hasCR012 {
		type cr012Row struct {
			Model                   string     `gorm:"column:model"`
			UpstreamModel           string     `gorm:"column:upstream_model"`
			Enabled                 bool       `gorm:"column:enabled"`
			InputPerMtokMicros      int64      `gorm:"column:input_per_mtok_micros"`
			OutputPerMtokMicros     int64      `gorm:"column:output_per_mtok_micros"`
			CacheReadPerMtokMicros  int64      `gorm:"column:cache_read_per_mtok_micros"`
			CacheWritePerMtokMicros int64      `gorm:"column:cache_write_per_mtok_micros"`
			ReasoningPerMtokMicros  int64      `gorm:"column:reasoning_per_mtok_micros"`
			EmbeddingPerMtokMicros  int64      `gorm:"column:embedding_per_mtok_micros"`
			UnitPriceMicros         int64      `gorm:"column:unit_price_micros"`
			UnitKind                string     `gorm:"column:unit_kind"`
			MarkupBPS               int        `gorm:"column:markup_bps"`
			SKUKind                 string     `gorm:"column:sku_kind"`
			Provider                string     `gorm:"column:provider"`
			RateCardVersion         string     `gorm:"column:rate_card_version"`
			EffectiveFrom           *time.Time `gorm:"column:effective_from"`
			EffectiveTo             *time.Time `gorm:"column:effective_to"`
		}
		var dbRows []cr012Row
		err := c.db.WithContext(ctx).
			Table("price_list").
			Select(`model, upstream_model, enabled,
				input_per_mtok_micros, output_per_mtok_micros,
				cache_read_per_mtok_micros, cache_write_per_mtok_micros,
				reasoning_per_mtok_micros, embedding_per_mtok_micros,
				unit_price_micros, unit_kind, markup_bps, sku_kind, provider,
				rate_card_version, effective_from, effective_to`).
			Where("enabled = ? AND LOWER(sku_kind) IN ?", true, allowedInferenceSKUKinds).
			Order("model ASC").
			Find(&dbRows).Error
		if err != nil {
			return nil, err
		}
		out := make([]catalogRow, 0, len(dbRows))
		for _, r := range dbRows {
			if !isActiveAt(r.EffectiveFrom, r.EffectiveTo, now) {
				continue
			}
			skuKind := strings.ToLower(strings.TrimSpace(r.SKUKind))
			if !isInferenceSKUKind(skuKind) {
				continue
			}
			out = append(out, catalogRow{
				Model:                   strings.TrimSpace(r.Model),
				UpstreamModel:           strings.TrimSpace(r.UpstreamModel),
				Enabled:                 r.Enabled,
				InputPerMtokMicros:      r.InputPerMtokMicros,
				OutputPerMtokMicros:     r.OutputPerMtokMicros,
				CacheReadPerMtokMicros:  r.CacheReadPerMtokMicros,
				CacheWritePerMtokMicros: r.CacheWritePerMtokMicros,
				ReasoningPerMtokMicros:  r.ReasoningPerMtokMicros,
				EmbeddingPerMtokMicros:  r.EmbeddingPerMtokMicros,
				UnitPriceMicros:         r.UnitPriceMicros,
				UnitKind:                strings.TrimSpace(r.UnitKind),
				MarkupBPS:               r.MarkupBPS,
				SKUKind:                 skuKind,
				Provider:                strings.TrimSpace(r.Provider),
				RateCardVersion:         strings.TrimSpace(r.RateCardVersion),
				EffectiveFrom:           r.EffectiveFrom,
				EffectiveTo:             r.EffectiveTo,
				RouterEligible:          true,
			})
		}
		return out, nil
	}

	// Minimal 0008 billing schema fallback (predates sku_kind column; contains only inference rows).
	type baseRow struct {
		Model               string `gorm:"column:model"`
		UpstreamModel       string `gorm:"column:upstream_model"`
		Enabled             bool   `gorm:"column:enabled"`
		InputPerMtokMicros  int64  `gorm:"column:input_per_mtok_micros"`
		OutputPerMtokMicros int64  `gorm:"column:output_per_mtok_micros"`
	}
	var dbRows []baseRow
	err := c.db.WithContext(ctx).
		Table("price_list").
		Select("model, upstream_model, enabled, input_per_mtok_micros, output_per_mtok_micros").
		Where("enabled = ?", true).
		Order("model ASC").
		Find(&dbRows).Error
	if err != nil {
		return nil, err
	}
	out := make([]catalogRow, 0, len(dbRows))
	for _, r := range dbRows {
		model := strings.TrimSpace(r.Model)
		skuKind := string(gen.InferenceModelSkuKindLlm)
		if strings.Contains(strings.ToLower(model), "embed") {
			skuKind = string(gen.InferenceModelSkuKindEmbedding)
		}
		out = append(out, catalogRow{
			Model:               model,
			UpstreamModel:       strings.TrimSpace(r.UpstreamModel),
			Enabled:             r.Enabled,
			InputPerMtokMicros:  r.InputPerMtokMicros,
			OutputPerMtokMicros: r.OutputPerMtokMicros,
			SKUKind:             skuKind,
			RouterEligible:      true,
		})
	}
	return out, nil
}

func priceEntryToCatalogRow(e ports.PriceEntry) (catalogRow, bool) {
	skuKind := strings.ToLower(strings.TrimSpace(string(e.SKUKind)))
	if skuKind == "" {
		// Unspecified SKU kind on legacy/in-memory PriceEntry: allow only
		// token-billed entries and reject non-inference unit kinds fail-closed.
		if e.UnitKind != "" && e.UnitKind != ports.UsageUnitToken {
			return catalogRow{}, false
		}
		if strings.Contains(strings.ToLower(e.Model), "embed") {
			skuKind = string(gen.InferenceModelSkuKindEmbedding)
		} else {
			skuKind = string(gen.InferenceModelSkuKindLlm)
		}
	}
	if !isInferenceSKUKind(skuKind) {
		return catalogRow{}, false
	}
	var effFrom *time.Time
	if !e.EffectiveFrom.IsZero() {
		t := e.EffectiveFrom
		effFrom = &t
	}
	return catalogRow{
		Model:                   strings.TrimSpace(e.Model),
		UpstreamModel:           strings.TrimSpace(e.UpstreamModel),
		Enabled:                 e.Enabled,
		InputPerMtokMicros:      e.InputPerMTokMicros,
		OutputPerMtokMicros:     e.OutputPerMTokMicros,
		CacheReadPerMtokMicros:  e.CacheReadPerMTokMicros,
		CacheWritePerMtokMicros: e.CacheWritePerMTokMicros,
		ReasoningPerMtokMicros:  e.ReasoningPerMTokMicros,
		EmbeddingPerMtokMicros:  e.EmbeddingPerMTokMicros,
		UnitPriceMicros:         e.UnitPriceMicros,
		UnitKind:                string(e.UnitKind),
		MarkupBPS:               e.MarkupBPS,
		SKUKind:                 skuKind,
		Provider:                strings.TrimSpace(e.Provider),
		RateCardVersion:         strings.TrimSpace(e.RateCardVersion),
		EffectiveFrom:           effFrom,
		EffectiveTo:             e.EffectiveTo,
		RouterEligible:          true,
	}, true
}

func isActiveAt(from, to *time.Time, at time.Time) bool {
	if from != nil && !from.IsZero() && at.Before(from.UTC()) {
		return false
	}
	if to != nil && !to.IsZero() && !at.Before(to.UTC()) {
		return false
	}
	return true
}

func buildResolved(r catalogRow) ResolvedModel {
	genModel := rowToGenModel(r)
	upModel := strings.TrimSpace(r.UpstreamModel)
	if upModel == "" {
		upModel = r.Model
	}
	provider := inferUpstreamProvider(r.Provider, upModel, r.Model)
	return ResolvedModel{
		LogicalModel:  r.Model,
		UpstreamModel: upModel,
		Provider:      provider,
		CatalogModel:  genModel,
		Price:         rowToPriceEntry(r, provider),
	}
}

func rowToPriceEntry(r catalogRow, provider string) ports.PriceEntry {
	unitKind := ports.UsageUnitKind(strings.TrimSpace(r.UnitKind))
	if unitKind == "" {
		unitKind = ports.UsageUnitToken
	}
	skuKind := ports.UsageKind(strings.TrimSpace(r.SKUKind))
	if skuKind == "" {
		if strings.Contains(strings.ToLower(r.Model), "embed") {
			skuKind = ports.UsageKindEmbedding
		} else {
			skuKind = ports.UsageKindLLM
		}
	}
	rateVer := strings.TrimSpace(r.RateCardVersion)
	if rateVer == "" {
		rateVer = "v1"
	}
	var effFrom time.Time
	if r.EffectiveFrom != nil {
		effFrom = *r.EffectiveFrom
	}
	return ports.PriceEntry{
		Model:                   r.Model,
		UpstreamModel:           r.UpstreamModel,
		Enabled:                 r.Enabled,
		SKUKind:                 skuKind,
		Provider:                provider,
		UnitKind:                unitKind,
		InputPerMTokMicros:      r.InputPerMtokMicros,
		OutputPerMTokMicros:     r.OutputPerMtokMicros,
		CacheReadPerMTokMicros:  r.CacheReadPerMtokMicros,
		CacheWritePerMTokMicros: r.CacheWritePerMtokMicros,
		ReasoningPerMTokMicros:  r.ReasoningPerMtokMicros,
		EmbeddingPerMTokMicros:  r.EmbeddingPerMtokMicros,
		UnitPriceMicros:         r.UnitPriceMicros,
		MarkupBPS:               r.MarkupBPS,
		RateCardVersion:         rateVer,
		EffectiveFrom:           effFrom,
		EffectiveTo:             r.EffectiveTo,
	}
}

type modelCapabilities struct {
	displayName       string
	contextWindow     int
	vision            bool
	toolCalls         bool
	structuredOutputs bool
	reasoningEffort   bool
	defaultCostTier   gen.InferenceModelCostTier
}

// curatedCapabilities holds known capability metadata for logical HUGO aliases
// and first-class upstream providers (including CR-008 xAI Grok models).
var curatedCapabilities = map[string]modelCapabilities{
	"hugo/fast": {
		displayName:       "HUGO Fast",
		contextWindow:     128000,
		vision:            true,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierEconomy,
	},
	"hugo/smart": {
		displayName:       "HUGO Smart",
		contextWindow:     200000,
		vision:            true,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   true,
		defaultCostTier:   gen.InferenceModelCostTierFlagship,
	},
	"hugo/embed": {
		displayName:       "HUGO Embeddings",
		contextWindow:     8192,
		vision:            false,
		toolCalls:         false,
		structuredOutputs: false,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierEconomy,
	},
	"xai/grok-4": {
		displayName:       "xAI Grok 4",
		contextWindow:     256000,
		vision:            true,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierFlagship,
	},
	"xai/grok-4-fast-reasoning": {
		displayName:       "xAI Grok 4 Fast Reasoning",
		contextWindow:     2000000,
		vision:            true,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierStandard,
	},
	"xai/grok-4-fast-non-reasoning": {
		displayName:       "xAI Grok 4 Fast",
		contextWindow:     2000000,
		vision:            true,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierEconomy,
	},
	"xai/grok-code-fast-1": {
		displayName:       "xAI Grok Code Fast 1",
		contextWindow:     256000,
		vision:            false,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierEconomy,
	},
	"xai/grok-3": {
		displayName:       "xAI Grok 3",
		contextWindow:     131072,
		vision:            false,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierFlagship,
	},
	"xai/grok-3-mini": {
		displayName:       "xAI Grok 3 Mini",
		contextWindow:     131072,
		vision:            false,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   true,
		defaultCostTier:   gen.InferenceModelCostTierEconomy,
	},
	"xai/grok-2-vision-1212": {
		displayName:       "xAI Grok 2 Vision",
		contextWindow:     32768,
		vision:            true,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   false,
		defaultCostTier:   gen.InferenceModelCostTierStandard,
	},
}

func rowToGenModel(r catalogRow) gen.InferenceModel {
	lowerID := strings.ToLower(strings.TrimSpace(r.Model))
	caps, known := curatedCapabilities[lowerID]
	if !known {
		caps = inferCapabilities(r)
	}
	if r.SupportsReasoningEffort {
		caps.reasoningEffort = true
	}

	provider := inferCatalogProvider(r)
	ctxWin := caps.contextWindow
	vision := caps.vision
	toolCalls := caps.toolCalls
	structured := caps.structuredOutputs
	reasoning := caps.reasoningEffort
	supportsReasoning := caps.reasoningEffort

	inMicros := r.InputPerMtokMicros
	outMicros := r.OutputPerMtokMicros
	inUSD := float32(math.Round(float64(inMicros)/microsPerUSD*1e6) / 1e6)
	outUSD := float32(math.Round(float64(outMicros)/microsPerUSD*1e6) / 1e6)

	aliases := parseAliases(r.AliasesRaw)
	if aliases == nil {
		aliases = []string{}
	}

	costTier := parseCostTier(r.CostTier, caps.defaultCostTier)
	routerEligible := r.RouterEligible
	enabled := r.Enabled

	skuKind, _ := parseSKUKind(r.SKUKind)
	rateVer := strings.TrimSpace(r.RateCardVersion)
	if rateVer == "" {
		rateVer = "v1"
	}

	m := gen.InferenceModel{
		Id:                      r.Model,
		DisplayName:             caps.displayName,
		Provider:                provider,
		ContextWindow:           &ctxWin,
		Vision:                  &vision,
		ToolCalls:               &toolCalls,
		StructuredOutputs:       &structured,
		ReasoningEffort:         &reasoning,
		SupportsReasoningEffort: &supportsReasoning,
		InputPerMtokMicros:      &inMicros,
		OutputPerMtokMicros:     &outMicros,
		InputPerMtok:            &inUSD,
		OutputPerMtok:           &outUSD,
		Aliases:                 &aliases,
		CostTier:                &costTier,
		RouterEligible:          &routerEligible,
		SkuKind:                 &skuKind,
		RateCardVersion:         &rateVer,
		Enabled:                 &enabled,
	}
	if up := strings.TrimSpace(r.UpstreamModel); up != "" {
		m.UpstreamModel = &up
	}
	if r.CacheReadPerMtokMicros > 0 {
		v := r.CacheReadPerMtokMicros
		m.CacheReadPerMtokMicros = &v
	}
	if r.CacheWritePerMtokMicros > 0 {
		v := r.CacheWritePerMtokMicros
		m.CacheWritePerMtokMicros = &v
	}
	if r.ReasoningPerMtokMicros > 0 {
		v := r.ReasoningPerMtokMicros
		m.ReasoningPerMtokMicros = &v
	}
	if r.EmbeddingPerMtokMicros > 0 {
		v := r.EmbeddingPerMtokMicros
		m.EmbeddingPerMtokMicros = &v
	}
	return m
}

func inferCapabilities(r catalogRow) modelCapabilities {
	isEmbed := strings.EqualFold(r.SKUKind, string(ports.UsageKindEmbedding)) ||
		strings.Contains(strings.ToLower(r.Model), "embed") ||
		strings.Contains(strings.ToLower(r.UpstreamModel), "embed")
	if isEmbed {
		return modelCapabilities{
			displayName:       humanizeModelID(r.Model),
			contextWindow:     8192,
			vision:            false,
			toolCalls:         false,
			structuredOutputs: false,
			reasoningEffort:   false,
			defaultCostTier:   gen.InferenceModelCostTierEconomy,
		}
	}
	tier := gen.InferenceModelCostTierStandard
	if r.InputPerMtokMicros <= 500_000 {
		tier = gen.InferenceModelCostTierEconomy
	} else if r.InputPerMtokMicros >= 2_500_000 {
		tier = gen.InferenceModelCostTierFlagship
	}
	return modelCapabilities{
		displayName:       humanizeModelID(r.Model),
		contextWindow:     128000,
		vision:            true,
		toolCalls:         true,
		structuredOutputs: true,
		reasoningEffort:   r.SupportsReasoningEffort,
		defaultCostTier:   tier,
	}
}

func humanizeModelID(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return "Unknown Model"
	}
	if prov, rest, ok := strings.Cut(trimmed, "/"); ok {
		return providerTitle(prov) + " " + titleSlug(rest)
	}
	return titleSlug(trimmed)
}

func providerTitle(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "hugo":
		return "HUGO"
	case "openai":
		return "OpenAI"
	case "anthropic":
		return "Anthropic"
	case "google":
		return "Google"
	case "vertex":
		return "Vertex"
	case "xai":
		return "xAI"
	default:
		return titleSlug(p)
	}
}

func titleSlug(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == '-' || r == '_' || r == '/'
	})
	for i, p := range parts {
		if len(p) == 0 {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, " ")
}

func inferCatalogProvider(r catalogRow) gen.InferenceModelProvider {
	if prefix, _, ok := upstream.ParseUpstreamModel(r.Model); ok {
		if p, valid := toGenProvider(prefix); valid {
			return p
		}
	}
	if p, valid := toGenProvider(r.Provider); valid {
		return p
	}
	if prefix, _, ok := upstream.ParseUpstreamModel(r.UpstreamModel); ok {
		if p, valid := toGenProvider(prefix); valid {
			return p
		}
	}
	return gen.InferenceModelProviderCompat
}

func inferUpstreamProvider(explicitProvider, upstreamModel, logicalModel string) string {
	if prefix, _, ok := upstream.ParseUpstreamModel(upstreamModel); ok && prefix != "" {
		return prefix
	}
	if p := strings.ToLower(strings.TrimSpace(explicitProvider)); p != "" {
		return p
	}
	if prefix, _, ok := upstream.ParseUpstreamModel(logicalModel); ok && prefix != "" {
		return prefix
	}
	return "compat"
}

func toGenProvider(raw string) (gen.InferenceModelProvider, bool) {
	p := gen.InferenceModelProvider(strings.ToLower(strings.TrimSpace(raw)))
	if p.Valid() {
		return p, true
	}
	return "", false
}

func parseCostTier(raw string, fallback gen.InferenceModelCostTier) gen.InferenceModelCostTier {
	t := gen.InferenceModelCostTier(strings.ToLower(strings.TrimSpace(raw)))
	if t.Valid() {
		return t
	}
	if fallback.Valid() {
		return fallback
	}
	return gen.InferenceModelCostTierStandard
}

func parseSKUKind(raw string) (gen.InferenceModelSkuKind, bool) {
	k := gen.InferenceModelSkuKind(strings.ToLower(strings.TrimSpace(raw)))
	if k.Valid() {
		return k, true
	}
	return "", false
}

func parseAliases(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "[]" {
		return []string{}
	}
	var out []string
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return []string{}
	}
	cleaned := make([]string, 0, len(out))
	for _, a := range out {
		if s := strings.TrimSpace(a); s != "" {
			cleaned = append(cleaned, s)
		}
	}
	return cleaned
}
