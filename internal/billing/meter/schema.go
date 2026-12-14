package meter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// PriceListRow maps to price_list after 0008_billing + 0017_usage_metering_tags.
type PriceListRow struct {
	Model                   string     `gorm:"column:model;primaryKey;type:text"`
	InputPerMTokMicros      int64      `gorm:"column:input_per_mtok_micros;not null"`
	OutputPerMTokMicros     int64      `gorm:"column:output_per_mtok_micros;not null"`
	UpstreamModel           string     `gorm:"column:upstream_model;type:text;not null"`
	Enabled                 bool       `gorm:"column:enabled;not null"`
	SKUKind                 string     `gorm:"column:sku_kind;type:text;not null"`
	Provider                string     `gorm:"column:provider;type:text;not null"`
	UnitKind                string     `gorm:"column:unit_kind;type:text;not null"`
	UnitPriceMicros         int64      `gorm:"column:unit_price_micros;not null"`
	CacheReadPerMTokMicros  int64      `gorm:"column:cache_read_per_mtok_micros;not null"`
	CacheWritePerMTokMicros int64      `gorm:"column:cache_write_per_mtok_micros;not null"`
	ReasoningPerMTokMicros  int64      `gorm:"column:reasoning_per_mtok_micros;not null"`
	EmbeddingPerMTokMicros  int64      `gorm:"column:embedding_per_mtok_micros;not null"`
	AudioInPerMinMicros     int64      `gorm:"column:audio_in_per_min_micros;not null"`
	AudioOutPerMinMicros    int64      `gorm:"column:audio_out_per_min_micros;not null"`
	ImagePerUnitMicros      int64      `gorm:"column:image_per_unit_micros;not null"`
	MarkupBPS               int        `gorm:"column:markup_bps;not null"`
	RateCardVersion         string     `gorm:"column:rate_card_version;type:text;not null"`
	EffectiveFrom           time.Time  `gorm:"column:effective_from;not null"`
	EffectiveTo             *time.Time `gorm:"column:effective_to"`
}

// TableName returns the canonical SQL table name for PriceListRow.
func (PriceListRow) TableName() string { return "price_list" }

func (r PriceListRow) toPort() ports.PriceEntry {
	var effTo *time.Time
	if r.EffectiveTo != nil {
		t := r.EffectiveTo.UTC()
		effTo = &t
	}
	skuKind := ports.UsageKind(strings.TrimSpace(r.SKUKind))
	if !skuKind.Valid() {
		skuKind = ports.UsageKindLLM
	}
	unitKind := ports.UsageUnitKind(strings.TrimSpace(r.UnitKind))
	if !unitKind.Valid() {
		unitKind = ports.UsageUnitToken
	}
	ver := strings.TrimSpace(r.RateCardVersion)
	if ver == "" {
		ver = "v1"
	}
	return ports.PriceEntry{
		Model:                   strings.TrimSpace(r.Model),
		SKUKind:                 skuKind,
		Provider:                strings.TrimSpace(r.Provider),
		UpstreamModel:           strings.TrimSpace(r.UpstreamModel),
		UnitKind:                unitKind,
		UnitPriceMicros:         r.UnitPriceMicros,
		InputPerMTokMicros:      r.InputPerMTokMicros,
		OutputPerMTokMicros:     r.OutputPerMTokMicros,
		CacheReadPerMTokMicros:  r.CacheReadPerMTokMicros,
		CacheWritePerMTokMicros: r.CacheWritePerMTokMicros,
		ReasoningPerMTokMicros:  r.ReasoningPerMTokMicros,
		EmbeddingPerMTokMicros:  r.EmbeddingPerMTokMicros,
		AudioInPerMinMicros:     r.AudioInPerMinMicros,
		AudioOutPerMinMicros:    r.AudioOutPerMinMicros,
		ImagePerUnitMicros:      r.ImagePerUnitMicros,
		MarkupBPS:               r.MarkupBPS,
		RateCardVersion:         ver,
		EffectiveFrom:           r.EffectiveFrom.UTC(),
		EffectiveTo:             effTo,
		Enabled:                 r.Enabled,
	}
}

func priceRowFromPort(p ports.PriceEntry, now time.Time) PriceListRow {
	skuKind := p.SKUKind
	if !skuKind.Valid() {
		skuKind = ports.UsageKindLLM
	}
	unitKind := p.UnitKind
	if !unitKind.Valid() {
		unitKind = ports.UsageUnitToken
	}
	upstream := strings.TrimSpace(p.UpstreamModel)
	if upstream == "" {
		upstream = strings.TrimSpace(p.Model)
	}
	ver := strings.TrimSpace(p.RateCardVersion)
	if ver == "" {
		ver = "v1"
	}
	effFrom := p.EffectiveFrom
	if effFrom.IsZero() {
		effFrom = now.UTC()
	} else {
		effFrom = effFrom.UTC()
	}
	var effTo *time.Time
	if p.EffectiveTo != nil {
		t := p.EffectiveTo.UTC()
		effTo = &t
	}
	return PriceListRow{
		Model:                   strings.TrimSpace(p.Model),
		InputPerMTokMicros:      p.InputPerMTokMicros,
		OutputPerMTokMicros:     p.OutputPerMTokMicros,
		UpstreamModel:           upstream,
		Enabled:                 p.Enabled,
		SKUKind:                 string(skuKind),
		Provider:                strings.TrimSpace(p.Provider),
		UnitKind:                string(unitKind),
		UnitPriceMicros:         p.UnitPriceMicros,
		CacheReadPerMTokMicros:  p.CacheReadPerMTokMicros,
		CacheWritePerMTokMicros: p.CacheWritePerMTokMicros,
		ReasoningPerMTokMicros:  p.ReasoningPerMTokMicros,
		EmbeddingPerMTokMicros:  p.EmbeddingPerMTokMicros,
		AudioInPerMinMicros:     p.AudioInPerMinMicros,
		AudioOutPerMinMicros:    p.AudioOutPerMinMicros,
		ImagePerUnitMicros:      p.ImagePerUnitMicros,
		MarkupBPS:               p.MarkupBPS,
		RateCardVersion:         ver,
		EffectiveFrom:           effFrom,
		EffectiveTo:             effTo,
	}
}

// UsageLedgerRow maps to usage_ledger after 0008_billing + 0017_usage_metering_tags.
type UsageLedgerRow struct {
	ID                          string    `gorm:"column:id;primaryKey;size:26;not null"`
	AccountID                   string    `gorm:"column:account_id;size:26;not null"`
	At                          time.Time `gorm:"column:at;not null"`
	Kind                        string    `gorm:"column:kind;type:text;not null"`
	Model                       *string   `gorm:"column:model;type:text"`
	InputTokens                 *int64    `gorm:"column:input_tokens"`
	OutputTokens                *int64    `gorm:"column:output_tokens"`
	Seconds                     *int64    `gorm:"column:seconds"`
	CostMicros                  int64     `gorm:"column:cost_micros;not null"`
	RunID                       *string   `gorm:"column:run_id;size:26"`
	UpstreamID                  *string   `gorm:"column:upstream_id;type:text"`
	IdempotencyKey              *string   `gorm:"column:idempotency_key;type:text"`
	HostedBy                    string    `gorm:"column:hosted_by;type:text;not null"`
	CallKind                    string    `gorm:"column:call_kind;type:text;not null"`
	Provider                    string    `gorm:"column:provider;type:text;not null"`
	ModelRef                    *string   `gorm:"column:model_ref;type:text"`
	SKU                         *string   `gorm:"column:sku;type:text"`
	UnitKind                    string    `gorm:"column:unit_kind;type:text;not null"`
	Quantity                    int64     `gorm:"column:quantity;not null"`
	BotID                       *string   `gorm:"column:bot_id;size:26"`
	UserID                      *string   `gorm:"column:user_id;size:26"`
	ConversationID              *string   `gorm:"column:conversation_id;size:26"`
	RootRunID                   *string   `gorm:"column:root_run_id;size:26"`
	StepIndex                   *int      `gorm:"column:step_index"`
	ToolCallID                  *string   `gorm:"column:tool_call_id;type:text"`
	SelectionID                 *string   `gorm:"column:selection_id;size:26"`
	RoutineRunID                *string   `gorm:"column:routine_run_id;type:text"`
	ComputerID                  *string   `gorm:"column:computer_id;size:26"`
	BrowserSessionID            *string   `gorm:"column:browser_session_id;size:26"`
	UncachedInputTokens         int64     `gorm:"column:uncached_input_tokens;not null"`
	CacheReadTokens             int64     `gorm:"column:cache_read_tokens;not null"`
	CacheWriteTokens            int64     `gorm:"column:cache_write_tokens;not null"`
	ReasoningTokens             int64     `gorm:"column:reasoning_tokens;not null"`
	TotalTokens                 int64     `gorm:"column:total_tokens;not null"`
	EmbeddingTokens             int64     `gorm:"column:embedding_tokens;not null"`
	AudioInputSeconds           int64     `gorm:"column:audio_input_seconds;not null"`
	AudioOutputSeconds          int64     `gorm:"column:audio_output_seconds;not null"`
	ImageCount                  int       `gorm:"column:image_count;not null"`
	Bytes                       int64     `gorm:"column:bytes;not null"`
	LatencyMS                   int       `gorm:"column:latency_ms;not null"`
	Outcome                     string    `gorm:"column:outcome;type:text;not null"`
	ProviderCostMicros          int64     `gorm:"column:provider_cost_micros;not null"`
	MarkupMicros                int64     `gorm:"column:markup_micros;not null"`
	BilledCostMicros            int64     `gorm:"column:billed_cost_micros;not null"`
	EstimatedProviderCostMicros int64     `gorm:"column:estimated_provider_cost_micros;not null"`
	RateCardVersion             string    `gorm:"column:rate_card_version;type:text;not null"`
	Tags                        string    `gorm:"column:tags;type:text;not null"`
}

// TableName returns the canonical SQL table name for UsageLedgerRow.
func (UsageLedgerRow) TableName() string { return "usage_ledger" }

func (r UsageLedgerRow) toPort(duplicate bool) ports.UsageLedgerRecord {
	var inTok, outTok, secs int64
	if r.InputTokens != nil {
		inTok = *r.InputTokens
	}
	if r.OutputTokens != nil {
		outTok = *r.OutputTokens
	}
	if r.Seconds != nil {
		secs = *r.Seconds
	}
	tags := unmarshalTags(r.Tags)
	return ports.UsageLedgerRecord{
		ID:               trimChar26(r.ID),
		AccountID:        trimChar26(r.AccountID),
		IdempotencyKey:   derefString(r.IdempotencyKey),
		At:               r.At.UTC(),
		Kind:             ports.UsageKind(strings.TrimSpace(r.Kind)),
		CallKind:         ports.CallKind(strings.TrimSpace(r.CallKind)),
		HostedBy:         ports.HostedBy(strings.TrimSpace(r.HostedBy)),
		Provider:         strings.TrimSpace(r.Provider),
		Model:            derefString(r.Model),
		ModelRef:         derefString(r.ModelRef),
		SKU:              derefString(r.SKU),
		UnitKind:         ports.UsageUnitKind(strings.TrimSpace(r.UnitKind)),
		Quantity:         r.Quantity,
		BotID:            trimChar26(derefString(r.BotID)),
		UserID:           trimChar26(derefString(r.UserID)),
		ConversationID:   trimChar26(derefString(r.ConversationID)),
		RunID:            trimChar26(derefString(r.RunID)),
		RootRunID:        trimChar26(derefString(r.RootRunID)),
		StepIndex:        cloneIntPtr(r.StepIndex),
		ToolCallID:       derefString(r.ToolCallID),
		SelectionID:      trimChar26(derefString(r.SelectionID)),
		RoutineRunID:     derefString(r.RoutineRunID),
		ComputerID:       trimChar26(derefString(r.ComputerID)),
		BrowserSessionID: trimChar26(derefString(r.BrowserSessionID)),
		UpstreamID:       derefString(r.UpstreamID),
		Tokens: ports.TokenCounts{
			InputTokens:         inTok,
			UncachedInputTokens: r.UncachedInputTokens,
			CacheReadTokens:     r.CacheReadTokens,
			CacheWriteTokens:    r.CacheWriteTokens,
			OutputTokens:        outTok,
			ReasoningTokens:     r.ReasoningTokens,
			TotalTokens:         r.TotalTokens,
			EmbeddingTokens:     r.EmbeddingTokens,
		},
		AudioInputSeconds:           r.AudioInputSeconds,
		AudioOutputSeconds:          r.AudioOutputSeconds,
		ImageCount:                  r.ImageCount,
		Seconds:                     secs,
		Bytes:                       r.Bytes,
		LatencyMS:                   r.LatencyMS,
		Outcome:                     ports.UsageOutcome(strings.TrimSpace(r.Outcome)),
		ProviderCostMicros:          r.ProviderCostMicros,
		MarkupMicros:                r.MarkupMicros,
		BilledCostMicros:            r.BilledCostMicros,
		EstimatedProviderCostMicros: r.EstimatedProviderCostMicros,
		CostMicros:                  r.CostMicros,
		RateCardVersion:             strings.TrimSpace(r.RateCardVersion),
		Tags:                        tags,
		Duplicate:                   duplicate,
	}
}

// UsageBudgetRow maps to usage_budgets (0017_usage_metering_tags.sql).
type UsageBudgetRow struct {
	ID                 string    `gorm:"column:id;primaryKey;size:26;not null"`
	AccountID          string    `gorm:"column:account_id;size:26;not null"`
	BotID              *string   `gorm:"column:bot_id;size:26"`
	MonthlyLimitMicros int64     `gorm:"column:monthly_limit_micros;not null"`
	AlertThresholdPct  int       `gorm:"column:alert_threshold_pct;not null"`
	HardStopEnabled    bool      `gorm:"column:hard_stop_enabled;not null"`
	LastAlertPeriod    *string   `gorm:"column:last_alert_period;type:text"`
	Version            int64     `gorm:"column:version;not null"`
	UpdatedBy          *string   `gorm:"column:updated_by;size:26"`
	UpdatedAt          time.Time `gorm:"column:updated_at;not null"`
	CreatedAt          time.Time `gorm:"column:created_at;not null"`
}

// TableName returns the canonical SQL table name for UsageBudgetRow.
func (UsageBudgetRow) TableName() string { return "usage_budgets" }

func (r UsageBudgetRow) toPort() ports.UsageBudget {
	return ports.UsageBudget{
		ID:                 trimChar26(r.ID),
		AccountID:          trimChar26(r.AccountID),
		BotID:              trimChar26(derefString(r.BotID)),
		MonthlyLimitMicros: r.MonthlyLimitMicros,
		AlertThresholdPct:  r.AlertThresholdPct,
		HardStopEnabled:    r.HardStopEnabled,
		LastAlertPeriod:    derefString(r.LastAlertPeriod),
		Version:            r.Version,
		UpdatedBy:          trimChar26(derefString(r.UpdatedBy)),
		UpdatedAt:          r.UpdatedAt.UTC(),
		CreatedAt:          r.CreatedAt.UTC(),
	}
}

// LocalUsageEventRow maps to local_usage_events in bot SQLite
// (db/migrations/bot/0007_local_usage_tags.sql).
type LocalUsageEventRow struct {
	UsageLedgerRow
	Synced bool `gorm:"column:synced;not null"`
}

// TableName returns the canonical bot SQLite table name.
func (LocalUsageEventRow) TableName() string { return "local_usage_events" }

// ApplySQLiteSchema applies the idempotent 0008_billing + 0017_usage_metering_tags
// SQLite schema mirror onto db so unit and conformance tests run identically on
// pure-Go SQLite (modernc.org/sqlite, D-040) and PostgreSQL 17.
func ApplySQLiteSchema(ctx context.Context, db *gorm.DB) error {
	if db == nil {
		return errors.New("meter: gorm.DB must not be nil")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := storebilling.ApplySQLiteSchema(ctx, tx); err != nil {
			return fmt.Errorf("meter: apply 0008 billing sqlite schema: %w", err)
		}
		if err := ensureSQLiteColumns(ctx, tx, "price_list", sqlitePriceListAdditiveCols); err != nil {
			return err
		}
		if err := ensureSQLiteColumns(ctx, tx, "usage_ledger", sqliteUsageLedgerAdditiveCols); err != nil {
			return err
		}
		for _, stmt := range sqliteMeterTablesAndIndexesDDL {
			if err := tx.WithContext(ctx).Exec(stmt).Error; err != nil {
				return fmt.Errorf("meter: apply 0017 sqlite schema: %w", err)
			}
		}
		return nil
	})
}

type sqliteColSpec struct {
	name string
	ddl  string
}

var sqlitePriceListAdditiveCols = []sqliteColSpec{
	{"sku_kind", "TEXT NOT NULL DEFAULT 'llm'"},
	{"provider", "TEXT NOT NULL DEFAULT ''"},
	{"unit_kind", "TEXT NOT NULL DEFAULT 'token'"},
	{"unit_price_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"cache_read_per_mtok_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"cache_write_per_mtok_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"reasoning_per_mtok_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"embedding_per_mtok_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"audio_in_per_min_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"audio_out_per_min_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"image_per_unit_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"markup_bps", "INTEGER NOT NULL DEFAULT 0"},
	{"rate_card_version", "TEXT NOT NULL DEFAULT 'v1'"},
	{"effective_from", "DATETIME NOT NULL DEFAULT '1970-01-01T00:00:00Z'"},
	{"effective_to", "DATETIME"},
}

var sqliteUsageLedgerAdditiveCols = []sqliteColSpec{
	{"idempotency_key", "TEXT"},
	{"hosted_by", "TEXT NOT NULL DEFAULT 'hugo_cloud'"},
	{"call_kind", "TEXT NOT NULL DEFAULT 'turn'"},
	{"provider", "TEXT NOT NULL DEFAULT ''"},
	{"model_ref", "TEXT"},
	{"sku", "TEXT"},
	{"unit_kind", "TEXT NOT NULL DEFAULT 'token'"},
	{"quantity", "INTEGER NOT NULL DEFAULT 0"},
	{"bot_id", "TEXT"},
	{"user_id", "TEXT"},
	{"conversation_id", "TEXT"},
	{"root_run_id", "TEXT"},
	{"step_index", "INTEGER"},
	{"tool_call_id", "TEXT"},
	{"selection_id", "TEXT"},
	{"routine_run_id", "TEXT"},
	{"computer_id", "TEXT"},
	{"browser_session_id", "TEXT"},
	{"uncached_input_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"cache_read_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"cache_write_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"reasoning_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"total_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"embedding_tokens", "INTEGER NOT NULL DEFAULT 0"},
	{"audio_input_seconds", "INTEGER NOT NULL DEFAULT 0"},
	{"audio_output_seconds", "INTEGER NOT NULL DEFAULT 0"},
	{"image_count", "INTEGER NOT NULL DEFAULT 0"},
	{"bytes", "INTEGER NOT NULL DEFAULT 0"},
	{"latency_ms", "INTEGER NOT NULL DEFAULT 0"},
	{"outcome", "TEXT NOT NULL DEFAULT 'ok'"},
	{"provider_cost_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"markup_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"billed_cost_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"estimated_provider_cost_micros", "INTEGER NOT NULL DEFAULT 0"},
	{"rate_card_version", "TEXT NOT NULL DEFAULT 'v1'"},
	{"tags", "TEXT NOT NULL DEFAULT '{}'"},
}

var sqliteMeterTablesAndIndexesDDL = []string{
	`CREATE INDEX IF NOT EXISTS idx_price_list_sku_kind ON price_list (sku_kind, provider)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_ledger_account_idempotency ON usage_ledger (account_id, idempotency_key) WHERE idempotency_key IS NOT NULL`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_at_desc ON usage_ledger (account_id, at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_hosted_kind_call_at ON usage_ledger (account_id, hosted_by, kind, call_kind, at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_bot_at ON usage_ledger (account_id, bot_id, at DESC)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_run ON usage_ledger (account_id, run_id)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_ledger_account_root_run ON usage_ledger (account_id, root_run_id)`,
	`CREATE TABLE IF NOT EXISTS usage_budgets (
  id TEXT NOT NULL,
  account_id TEXT NOT NULL,
  bot_id TEXT,
  monthly_limit_micros INTEGER NOT NULL CHECK (monthly_limit_micros >= 0),
  alert_threshold_pct INTEGER NOT NULL DEFAULT 80 CHECK (alert_threshold_pct BETWEEN 1 AND 100),
  hard_stop_enabled BOOLEAN NOT NULL DEFAULT 0,
  last_alert_period TEXT,
  version INTEGER NOT NULL DEFAULT 1,
  updated_by TEXT,
  updated_at DATETIME NOT NULL,
  created_at DATETIME NOT NULL,
  PRIMARY KEY (id)
)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_budgets_account ON usage_budgets (account_id)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS uq_usage_budgets_account_bot ON usage_budgets (account_id, COALESCE(bot_id, ''))`,
	`CREATE TABLE IF NOT EXISTS org_per_user_budgets (
  account_id TEXT NOT NULL PRIMARY KEY,
  enabled BOOLEAN NOT NULL DEFAULT 0,
  soft_budget_cents INTEGER NOT NULL DEFAULT 0 CHECK (soft_budget_cents >= 0),
  hard_budget_cents INTEGER NOT NULL DEFAULT 0 CHECK (hard_budget_cents >= 0),
  version INTEGER NOT NULL DEFAULT 1 CHECK (version >= 1),
  updated_by TEXT NOT NULL DEFAULT '',
  updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
)`,
	`CREATE TABLE IF NOT EXISTS per_user_budget_alerts (
  account_id TEXT NOT NULL,
  user_id TEXT NOT NULL,
  period TEXT NOT NULL,
  spend_cents INTEGER NOT NULL DEFAULT 0 CHECK (spend_cents >= 0),
  soft_budget_cents INTEGER NOT NULL DEFAULT 0 CHECK (soft_budget_cents >= 0),
  recipient_email TEXT NOT NULL DEFAULT '',
  sent_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
  PRIMARY KEY (account_id, user_id, period)
)`,
	`CREATE INDEX IF NOT EXISTS idx_per_user_budget_alerts_period ON per_user_budget_alerts (account_id, period)`,
}

func ensureSQLiteColumns(ctx context.Context, db *gorm.DB, table string, specs []sqliteColSpec) error {
	var cols []struct {
		Name string `gorm:"column:name"`
	}
	// Fully materialize and close PRAGMA table_info rows before running any
	// ALTER TABLE DDL so SetMaxOpenConns(1) pools never contend or re-query.
	if err := db.WithContext(ctx).Raw("PRAGMA table_info(" + table + ")").Scan(&cols).Error; err != nil {
		return fmt.Errorf("meter: inspect sqlite %s columns: %w", table, err)
	}
	existing := make(map[string]struct{}, len(cols))
	for _, c := range cols {
		existing[strings.ToLower(c.Name)] = struct{}{}
	}
	for _, spec := range specs {
		if _, ok := existing[strings.ToLower(spec.name)]; ok {
			continue
		}
		stmt := fmt.Sprintf("ALTER TABLE %s ADD COLUMN %s %s", table, spec.name, spec.ddl)
		if err := db.WithContext(ctx).Exec(stmt).Error; err != nil {
			return fmt.Errorf("meter: add sqlite column %s.%s: %w", table, spec.name, err)
		}
		existing[strings.ToLower(spec.name)] = struct{}{}
	}
	return nil
}

func marshalTags(tags map[string]string) string {
	if len(tags) == 0 {
		return "{}"
	}
	clean := sanitizeTags(tags)
	if len(clean) == 0 {
		return "{}"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func unmarshalTags(raw string) map[string]string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil || len(m) == 0 {
		return nil
	}
	return m
}

// sanitizeTags drops any tag key that looks like a secret, prompt, or
// credential so untrusted or sensitive values can never reach usage_ledger or
// structured logs.
func sanitizeTags(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" || isSensitiveTagKey(lk) {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func isSensitiveTagKey(lowerKey string) bool {
	// credential_source is a bounded low-cardinality attribution enum
	// (platform_managed | tenant_byok | local | unknown), never a credential value.
	if lowerKey == "credential_source" {
		return false
	}
	for _, needle := range []string{
		"secret", "token", "password", "passwd", "api_key", "apikey",
		"authorization", "cookie", "prompt", "message", "content",
		"tool_arg", "arguments", "credential", "private_key", "email",
	} {
		if strings.Contains(lowerKey, needle) {
			return true
		}
	}
	return false
}

func trimChar26(s string) string {
	return strings.TrimRight(strings.TrimSpace(s), " ")
}

func strPtrOrNil(s string) *string {
	v := strings.TrimSpace(s)
	if v == "" {
		return nil
	}
	return &v
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func cloneIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
