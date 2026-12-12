package ports

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Sentinel errors returned by UsageMeter, PriceCatalog, and UsageBudgetRepo.
var (
	// ErrBudgetExceeded indicates that a monthly cloud spend budget with
	// hard_stop_enabled=true would be exceeded by a hugo_cloud call (mapped to
	// HTTP 402 budget_exceeded). Never returned for byok, local, or
	// platform_included calls.
	ErrBudgetExceeded = errors.New("ports: budget exceeded")

	// ErrPriceNotFound indicates that no enabled price_list rate card entry is
	// effective at the requested timestamp for a hugo_cloud SKU or model.
	ErrPriceNotFound = errors.New("ports: price not found")
)

// HTTP headers forwarded by hugod and internal clients to hugo-cloud so cloud
// inference and router metering preserves call_kind and run-tree attribution.
const (
	HeaderUsageCallKind  = "X-Hugo-Call-Kind"
	HeaderUsageRootRun   = "X-Hugo-Root-Run"
	HeaderUsageRun       = "X-Hugo-Run"
	HeaderUsageBot       = "X-Hugo-Bot"
	HeaderUsageSelection = "X-Hugo-Selection"
)

// UsageKind classifies the billed or metered resource category.
type UsageKind string

const (
	UsageKindLLM        UsageKind = "llm"
	UsageKindRouter     UsageKind = "router"
	UsageKindEmbedding  UsageKind = "embedding"
	UsageKindMultimodal UsageKind = "multimodal"
	UsageKindComputer   UsageKind = "computer"
	UsageKindBrowser    UsageKind = "browser"
	UsageKindMCP        UsageKind = "mcp"
	UsageKindRoutine    UsageKind = "routine"
	UsageKindStorage    UsageKind = "storage"
)

// Valid reports whether k is a canonical UsageKind.
func (k UsageKind) Valid() bool {
	switch k {
	case UsageKindLLM, UsageKindRouter, UsageKindEmbedding, UsageKindMultimodal,
		UsageKindComputer, UsageKindBrowser, UsageKindMCP, UsageKindRoutine, UsageKindStorage:
		return true
	default:
		return false
	}
}

// CallKind tags what logical runtime operation triggered the metered call.
type CallKind string

const (
	CallKindTurn         CallKind = "turn"
	CallKindRouter       CallKind = "router"
	CallKindAutoReview   CallKind = "autoreview"
	CallKindComputerMode CallKind = "computer_mode"
	CallKindUpkeep       CallKind = "upkeep"
	CallKindCompaction   CallKind = "compaction"
	CallKindSubagent     CallKind = "subagent"
	CallKindResource     CallKind = "resource"
)

// Valid reports whether c is a canonical CallKind.
func (c CallKind) Valid() bool {
	switch c {
	case CallKindTurn, CallKindRouter, CallKindAutoReview, CallKindComputerMode,
		CallKindUpkeep, CallKindCompaction, CallKindSubagent, CallKindResource:
		return true
	default:
		return false
	}
}

// HostedBy identifies who funded and hosted the metered execution (API alias:
// billing_mode). Only HostedByHugoCloud debits credit_balances and records
// non-zero billed_cost_micros.
type HostedBy string

const (
	HostedByHugoCloud        HostedBy = "hugo_cloud"
	HostedByBYOK             HostedBy = "byok"
	HostedByLocal            HostedBy = "local"
	HostedByPlatformIncluded HostedBy = "platform_included"
)

// Valid reports whether h is a canonical HostedBy value.
func (h HostedBy) Valid() bool {
	switch h {
	case HostedByHugoCloud, HostedByBYOK, HostedByLocal, HostedByPlatformIncluded:
		return true
	default:
		return false
	}
}

// IsCloudBilled reports whether execution under h is billed against HUGO Cloud
// prepaid credit balances.
func (h HostedBy) IsCloudBilled() bool {
	return h == HostedByHugoCloud
}

// UsageOutcome captures the terminal outcome of a metered execution.
type UsageOutcome string

const (
	UsageOutcomeOK                 UsageOutcome = "ok"
	UsageOutcomeError              UsageOutcome = "error"
	UsageOutcomeCancelled          UsageOutcome = "cancelled"
	UsageOutcomeRateLimited        UsageOutcome = "rate_limited"
	UsageOutcomeBudgetExceeded     UsageOutcome = "budget_exceeded"
	UsageOutcomeInsufficientCredit UsageOutcome = "insufficient_credit"
)

// Valid reports whether o is a canonical UsageOutcome.
func (o UsageOutcome) Valid() bool {
	switch o {
	case UsageOutcomeOK, UsageOutcomeError, UsageOutcomeCancelled,
		UsageOutcomeRateLimited, UsageOutcomeBudgetExceeded, UsageOutcomeInsufficientCredit:
		return true
	default:
		return false
	}
}

// UsageUnitKind classifies the pricing unit for a price_list SKU or usage row.
type UsageUnitKind string

const (
	UsageUnitToken     UsageUnitKind = "token"
	UsageUnitSecond    UsageUnitKind = "second"
	UsageUnitMinute    UsageUnitKind = "minute"
	UsageUnitExecution UsageUnitKind = "execution"
	UsageUnitGBMonth   UsageUnitKind = "gb_month"
	UsageUnitGBEgress  UsageUnitKind = "gb_egress"
	UsageUnitImage     UsageUnitKind = "image"
)

// Valid reports whether u is a canonical UsageUnitKind.
func (u UsageUnitKind) Valid() bool {
	switch u {
	case UsageUnitToken, UsageUnitSecond, UsageUnitMinute, UsageUnitExecution,
		UsageUnitGBMonth, UsageUnitGBEgress, UsageUnitImage:
		return true
	default:
		return false
	}
}

// UsageGroupBy selects the aggregation dimension for UsageMeter.Summary.
type UsageGroupBy string

const (
	UsageGroupByModel    UsageGroupBy = "model"
	UsageGroupBySKU      UsageGroupBy = "sku"
	UsageGroupByCallKind UsageGroupBy = "call_kind"
	UsageGroupByKind     UsageGroupBy = "kind"
	UsageGroupByProvider UsageGroupBy = "provider"
	UsageGroupByHostedBy UsageGroupBy = "hosted_by"
	UsageGroupByBot      UsageGroupBy = "bot"
	UsageGroupByRun      UsageGroupBy = "run"
	UsageGroupByDay      UsageGroupBy = "day"
)

// Valid reports whether g is a supported Summary grouping dimension.
func (g UsageGroupBy) Valid() bool {
	switch g {
	case UsageGroupByModel, UsageGroupBySKU, UsageGroupByCallKind, UsageGroupByKind,
		UsageGroupByProvider, UsageGroupByHostedBy, UsageGroupByBot, UsageGroupByRun, UsageGroupByDay:
		return true
	default:
		return false
	}
}

// TokenCounts holds granular token usage buckets for an inference, router, or
// embedding call. Normalized TokenCounts always satisfy:
//
//	InputTokens == UncachedInputTokens + CacheReadTokens + CacheWriteTokens
//	TotalTokens >= InputTokens + OutputTokens + ReasoningTokens + EmbeddingTokens
type TokenCounts struct {
	InputTokens         int64 `json:"input_tokens"`
	UncachedInputTokens int64 `json:"uncached_input_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	CacheWriteTokens    int64 `json:"cache_write_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	ReasoningTokens     int64 `json:"reasoning_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
	EmbeddingTokens     int64 `json:"embedding_tokens,omitempty"`
}

// Add accumulates other's bucket counts into t.
func (t *TokenCounts) Add(other TokenCounts) {
	t.InputTokens += other.InputTokens
	t.UncachedInputTokens += other.UncachedInputTokens
	t.CacheReadTokens += other.CacheReadTokens
	t.CacheWriteTokens += other.CacheWriteTokens
	t.OutputTokens += other.OutputTokens
	t.ReasoningTokens += other.ReasoningTokens
	t.TotalTokens += other.TotalTokens
	t.EmbeddingTokens += other.EmbeddingTokens
}

// UsageRecord is the transport-agnostic input passed to UsageMeter.EstimateCost,
// UsageMeter.Record, and UsageMeter.SettleInference. Tags must carry only
// low-cardinality metadata — never prompt text, tool arguments, credentials, or
// e-mail addresses.
type UsageRecord struct {
	// AccountID is optional when the caller supplies the tenant via WithAccount(ctx).
	// When both are set, they must match.
	AccountID      string        `json:"account_id,omitempty"`
	IdempotencyKey string        `json:"idempotency_key,omitempty"`
	At             time.Time     `json:"at,omitempty"`
	Kind           UsageKind     `json:"kind"`
	CallKind       CallKind      `json:"call_kind,omitempty"`
	HostedBy       HostedBy      `json:"hosted_by"`
	Provider       string        `json:"provider,omitempty"`
	Model          string        `json:"model,omitempty"`
	ModelRef       string        `json:"model_ref,omitempty"`
	SKU            string        `json:"sku,omitempty"`
	UnitKind       UsageUnitKind `json:"unit_kind,omitempty"`
	Quantity       int64         `json:"quantity,omitempty"`

	// Attribution identifiers (persisted to usage_ledger and structured logs;
	// never placed in OTel metric attributes).
	BotID            string `json:"bot_id,omitempty"`
	UserID           string `json:"user_id,omitempty"`
	ConversationID   string `json:"conversation_id,omitempty"`
	RunID            string `json:"run_id,omitempty"`
	RootRunID        string `json:"root_run_id,omitempty"`
	StepIndex        *int   `json:"step_index,omitempty"`
	ToolCallID       string `json:"tool_call_id,omitempty"`
	SelectionID      string `json:"selection_id,omitempty"`
	RoutineRunID     string `json:"routine_run_id,omitempty"`
	ComputerID       string `json:"computer_id,omitempty"`
	BrowserSessionID string `json:"browser_session_id,omitempty"`
	UpstreamID       string `json:"upstream_id,omitempty"`

	// Granular usage counters.
	Tokens             TokenCounts `json:"tokens"`
	AudioInputSeconds  int64       `json:"audio_input_seconds,omitempty"`
	AudioOutputSeconds int64       `json:"audio_output_seconds,omitempty"`
	ImageCount         int         `json:"image_count,omitempty"`
	Seconds            int64       `json:"seconds,omitempty"`
	Bytes              int64       `json:"bytes,omitempty"`

	// StorageOp labels storage operations ("upload" or "egress") for OTel metrics.
	StorageOp string `json:"storage_op,omitempty"`

	// Execution telemetry.
	LatencyMS int               `json:"latency_ms,omitempty"`
	Outcome   UsageOutcome      `json:"outcome,omitempty"`
	Tags      map[string]string `json:"tags,omitempty"`
}

// Validate checks required enum values and non-negative counters on r.
func (r UsageRecord) Validate() error {
	if !r.Kind.Valid() {
		return fmt.Errorf("%w: invalid usage kind %q", ErrInvalidInput, r.Kind)
	}
	if r.CallKind != "" && !r.CallKind.Valid() {
		return fmt.Errorf("%w: invalid call_kind %q", ErrInvalidInput, r.CallKind)
	}
	if !r.HostedBy.Valid() {
		return fmt.Errorf("%w: invalid hosted_by %q", ErrInvalidInput, r.HostedBy)
	}
	if r.Outcome != "" && !r.Outcome.Valid() {
		return fmt.Errorf("%w: invalid outcome %q", ErrInvalidInput, r.Outcome)
	}
	if r.UnitKind != "" && !r.UnitKind.Valid() {
		return fmt.Errorf("%w: invalid unit_kind %q", ErrInvalidInput, r.UnitKind)
	}
	if r.Quantity < 0 || r.Seconds < 0 || r.Bytes < 0 || r.AudioInputSeconds < 0 ||
		r.AudioOutputSeconds < 0 || r.ImageCount < 0 || r.LatencyMS < 0 {
		return fmt.Errorf("%w: usage counters and latency must be non-negative", ErrInvalidInput)
	}
	if r.Tokens.InputTokens < 0 || r.Tokens.UncachedInputTokens < 0 ||
		r.Tokens.CacheReadTokens < 0 || r.Tokens.CacheWriteTokens < 0 ||
		r.Tokens.OutputTokens < 0 || r.Tokens.ReasoningTokens < 0 ||
		r.Tokens.TotalTokens < 0 || r.Tokens.EmbeddingTokens < 0 {
		return fmt.Errorf("%w: token counts must be non-negative", ErrInvalidInput)
	}
	return nil
}

// PriceEntry models one global rate-card row in price_list (0008_billing +
// 0017_usage_metering_tags). All monetary rates are integer micro-dollars
// (1,000,000 micros = $1.00 USD).
type PriceEntry struct {
	Model                   string        `json:"model"`
	SKUKind                 UsageKind     `json:"sku_kind"`
	Provider                string        `json:"provider"`
	UpstreamModel           string        `json:"upstream_model"`
	UnitKind                UsageUnitKind `json:"unit_kind"`
	UnitPriceMicros         int64         `json:"unit_price_micros"`
	InputPerMTokMicros      int64         `json:"input_per_mtok_micros"`
	OutputPerMTokMicros     int64         `json:"output_per_mtok_micros"`
	CacheReadPerMTokMicros  int64         `json:"cache_read_per_mtok_micros"`
	CacheWritePerMTokMicros int64         `json:"cache_write_per_mtok_micros"`
	ReasoningPerMTokMicros  int64         `json:"reasoning_per_mtok_micros"`
	EmbeddingPerMTokMicros  int64         `json:"embedding_per_mtok_micros"`
	AudioInPerMinMicros     int64         `json:"audio_in_per_min_micros"`
	AudioOutPerMinMicros    int64         `json:"audio_out_per_min_micros"`
	ImagePerUnitMicros      int64         `json:"image_per_unit_micros"`
	MarkupBPS               int           `json:"markup_bps"`
	RateCardVersion         string        `json:"rate_card_version"`
	EffectiveFrom           time.Time     `json:"effective_from"`
	EffectiveTo             *time.Time    `json:"effective_to,omitempty"`
	Enabled                 bool          `json:"enabled"`
}

// Validate checks PriceEntry invariants.
func (p PriceEntry) Validate() error {
	if strings.TrimSpace(p.Model) == "" {
		return fmt.Errorf("%w: price entry model/sku is required", ErrInvalidInput)
	}
	if p.SKUKind != "" && !p.SKUKind.Valid() {
		return fmt.Errorf("%w: invalid sku_kind %q", ErrInvalidInput, p.SKUKind)
	}
	if p.UnitKind != "" && !p.UnitKind.Valid() {
		return fmt.Errorf("%w: invalid unit_kind %q", ErrInvalidInput, p.UnitKind)
	}
	if p.UnitPriceMicros < 0 || p.InputPerMTokMicros < 0 || p.OutputPerMTokMicros < 0 ||
		p.CacheReadPerMTokMicros < 0 || p.CacheWritePerMTokMicros < 0 ||
		p.ReasoningPerMTokMicros < 0 || p.EmbeddingPerMTokMicros < 0 ||
		p.AudioInPerMinMicros < 0 || p.AudioOutPerMinMicros < 0 ||
		p.ImagePerUnitMicros < 0 || p.MarkupBPS < 0 {
		return fmt.Errorf("%w: price rates and markup_bps must be non-negative", ErrInvalidInput)
	}
	if p.EffectiveTo != nil && !p.EffectiveFrom.IsZero() && !p.EffectiveTo.After(p.EffectiveFrom) {
		return fmt.Errorf("%w: effective_to must be after effective_from", ErrInvalidInput)
	}
	return nil
}

// ActiveAt reports whether p is enabled and effective at timestamp at
// (effective_from <= at < effective_to).
func (p PriceEntry) ActiveAt(at time.Time) bool {
	if !p.Enabled {
		return false
	}
	if at.IsZero() {
		return true
	}
	utc := at.UTC()
	if !p.EffectiveFrom.IsZero() && utc.Before(p.EffectiveFrom.UTC()) {
		return false
	}
	if p.EffectiveTo != nil && !utc.Before(p.EffectiveTo.UTC()) {
		return false
	}
	return true
}

// CostBreakdown carries the deterministic per-bucket integer micro-dollar cost
// computed by UsageMeter.EstimateCost.
type CostBreakdown struct {
	SKU             string        `json:"sku,omitempty"`
	UnitKind        UsageUnitKind `json:"unit_kind"`
	RateCardVersion string        `json:"rate_card_version"`

	UncachedInputMicros int64 `json:"uncached_input_micros,omitempty"`
	CacheReadMicros     int64 `json:"cache_read_micros,omitempty"`
	CacheWriteMicros    int64 `json:"cache_write_micros,omitempty"`
	OutputMicros        int64 `json:"output_micros,omitempty"`
	ReasoningMicros     int64 `json:"reasoning_micros,omitempty"`
	EmbeddingMicros     int64 `json:"embedding_micros,omitempty"`
	AudioInputMicros    int64 `json:"audio_input_micros,omitempty"`
	AudioOutputMicros   int64 `json:"audio_output_micros,omitempty"`
	ImageMicros         int64 `json:"image_micros,omitempty"`
	UnitMicros          int64 `json:"unit_micros,omitempty"`

	ProviderCostMicros          int64 `json:"provider_cost_micros"`
	MarkupBPS                   int   `json:"markup_bps"`
	MarkupMicros                int64 `json:"markup_micros"`
	BilledCostMicros            int64 `json:"billed_cost_micros"`
	EstimatedProviderCostMicros int64 `json:"estimated_provider_cost_micros"`
}

// UsageLedgerRecord represents a persisted tagged row in usage_ledger (cloud)
// or local_usage_events (bot SQLite). CostMicros always equals BilledCostMicros
// to preserve backward compatibility with 0008_billing queries.
type UsageLedgerRecord struct {
	ID               string        `json:"id"`
	AccountID        string        `json:"account_id"`
	IdempotencyKey   string        `json:"idempotency_key,omitempty"`
	At               time.Time     `json:"at"`
	Kind             UsageKind     `json:"kind"`
	CallKind         CallKind      `json:"call_kind"`
	HostedBy         HostedBy      `json:"hosted_by"`
	Provider         string        `json:"provider"`
	Model            string        `json:"model,omitempty"`
	ModelRef         string        `json:"model_ref,omitempty"`
	SKU              string        `json:"sku,omitempty"`
	UnitKind         UsageUnitKind `json:"unit_kind"`
	Quantity         int64         `json:"quantity"`
	BotID            string        `json:"bot_id,omitempty"`
	UserID           string        `json:"user_id,omitempty"`
	ConversationID   string        `json:"conversation_id,omitempty"`
	RunID            string        `json:"run_id,omitempty"`
	RootRunID        string        `json:"root_run_id,omitempty"`
	StepIndex        *int          `json:"step_index,omitempty"`
	ToolCallID       string        `json:"tool_call_id,omitempty"`
	SelectionID      string        `json:"selection_id,omitempty"`
	RoutineRunID     string        `json:"routine_run_id,omitempty"`
	ComputerID       string        `json:"computer_id,omitempty"`
	BrowserSessionID string        `json:"browser_session_id,omitempty"`
	UpstreamID       string        `json:"upstream_id,omitempty"`

	Tokens             TokenCounts  `json:"tokens"`
	AudioInputSeconds  int64        `json:"audio_input_seconds,omitempty"`
	AudioOutputSeconds int64        `json:"audio_output_seconds,omitempty"`
	ImageCount         int          `json:"image_count,omitempty"`
	Seconds            int64        `json:"seconds,omitempty"`
	Bytes              int64        `json:"bytes,omitempty"`
	LatencyMS          int          `json:"latency_ms"`
	Outcome            UsageOutcome `json:"outcome"`

	ProviderCostMicros          int64  `json:"provider_cost_micros"`
	MarkupMicros                int64  `json:"markup_micros"`
	BilledCostMicros            int64  `json:"billed_cost_micros"`
	EstimatedProviderCostMicros int64  `json:"estimated_provider_cost_micros"`
	CostMicros                  int64  `json:"cost_micros"`
	RateCardVersion             string `json:"rate_card_version"`

	Tags      map[string]string `json:"tags,omitempty"`
	Duplicate bool              `json:"duplicate,omitempty"`
}

// UsageBudget configures a tenant's monthly hugo_cloud spend limit, alert
// threshold percentage, and optional hard stop (account default when BotID is
// empty, or per-bot override when BotID is set).
type UsageBudget struct {
	ID                 string    `json:"id"`
	AccountID          string    `json:"account_id"`
	BotID              string    `json:"bot_id,omitempty"`
	MonthlyLimitMicros int64     `json:"monthly_limit_micros"`
	AlertThresholdPct  int       `json:"alert_threshold_pct"`
	HardStopEnabled    bool      `json:"hard_stop_enabled"`
	LastAlertPeriod    string    `json:"last_alert_period,omitempty"`
	Version            int64     `json:"version"`
	UpdatedBy          string    `json:"updated_by,omitempty"`
	UpdatedAt          time.Time `json:"updated_at"`
	CreatedAt          time.Time `json:"created_at"`
}

// Validate checks UsageBudget constraints matching 0017_usage_metering_tags.sql.
func (b UsageBudget) Validate() error {
	if b.MonthlyLimitMicros < 0 {
		return fmt.Errorf("%w: monthly_limit_micros must be >= 0", ErrInvalidInput)
	}
	if b.AlertThresholdPct < 1 || b.AlertThresholdPct > 100 {
		return fmt.Errorf("%w: alert_threshold_pct must be between 1 and 100", ErrInvalidInput)
	}
	return nil
}

// BudgetEventKind identifies emitted budget alert events.
type BudgetEventKind string

const (
	BudgetEventThreshold BudgetEventKind = "usage.budget.threshold"
	BudgetEventExceeded  BudgetEventKind = "usage.budget.exceeded"
)

// BudgetEvent is emitted when an account or bot budget crosses its monthly
// alert threshold (at most once per YYYY-MM period) or hits/exceeds its limit.
type BudgetEvent struct {
	Kind               BudgetEventKind `json:"kind"`
	AccountID          string          `json:"account_id"`
	BudgetID           string          `json:"budget_id"`
	BotID              string          `json:"bot_id,omitempty"`
	Period             string          `json:"period"`
	MonthlySpendMicros int64           `json:"monthly_spend_micros"`
	LimitMicros        int64           `json:"limit_micros"`
	AlertThresholdPct  int             `json:"alert_threshold_pct"`
	HardStopEnabled    bool            `json:"hard_stop_enabled"`
	At                 time.Time       `json:"at"`
}

// BudgetEventSink receives budget threshold and exceeded events for audit,
// event-bus, or notification dispatch.
type BudgetEventSink interface {
	OnBudgetEvent(ctx context.Context, evt BudgetEvent) error
}

// BudgetCheckResult summarizes monthly hugo_cloud spend evaluation against the
// active UsageBudget for an account or bot.
type BudgetCheckResult struct {
	Allowed              bool         `json:"allowed"`
	HasBudget            bool         `json:"has_budget"`
	ThresholdCrossed     bool         `json:"threshold_crossed"`
	ThresholdJustCrossed bool         `json:"threshold_just_crossed"`
	Exceeded             bool         `json:"exceeded"`
	HardStop             bool         `json:"hard_stop"`
	Period               string       `json:"period"`
	MonthlySpendMicros   int64        `json:"monthly_spend_micros"`
	ProjectedSpendMicros int64        `json:"projected_spend_micros"`
	LimitMicros          int64        `json:"limit_micros"`
	AlertThresholdPct    int          `json:"alert_threshold_pct"`
	Budget               *UsageBudget `json:"budget,omitempty"`
}

// RunUsageBucket holds rolled-up counters and costs for one HostedBy or
// CallKind slice of a run receipt.
type RunUsageBucket struct {
	EventCount                  int64       `json:"event_count"`
	Tokens                      TokenCounts `json:"tokens"`
	Seconds                     int64       `json:"seconds,omitempty"`
	Bytes                       int64       `json:"bytes,omitempty"`
	ProviderCostMicros          int64       `json:"provider_cost_micros"`
	MarkupMicros                int64       `json:"markup_micros"`
	BilledCostMicros            int64       `json:"billed_cost_micros"`
	EstimatedProviderCostMicros int64       `json:"estimated_provider_cost_micros"`
}

// RunUsageReceipt summarizes all usage rows belonging to a run (matching
// run_id = runID OR root_run_id = runID) split by hosted_by and call_kind.
type RunUsageReceipt struct {
	AccountID                    string                      `json:"account_id"`
	RunID                        string                      `json:"run_id"`
	CloudBilled                  RunUsageBucket              `json:"cloud_billed"`
	BYOK                         RunUsageBucket              `json:"byok"`
	Local                        RunUsageBucket              `json:"local"`
	PlatformIncluded             RunUsageBucket              `json:"platform_included"`
	ByCallKind                   map[CallKind]RunUsageBucket `json:"by_call_kind"`
	TotalEvents                  int64                       `json:"total_events"`
	TotalTokens                  TokenCounts                 `json:"total_tokens"`
	TotalBilledMicros            int64                       `json:"total_billed_micros"`
	TotalEstimatedProviderMicros int64                       `json:"total_estimated_provider_micros"`
	Items                        []UsageLedgerRecord         `json:"items"`
}

// UsageQuery filters and groups tenant usage_ledger rows for Summary queries.
type UsageQuery struct {
	From      *time.Time   `json:"from,omitempty"`
	To        *time.Time   `json:"to,omitempty"`
	Kind      UsageKind    `json:"kind,omitempty"`
	CallKind  CallKind     `json:"call_kind,omitempty"`
	HostedBy  HostedBy     `json:"hosted_by,omitempty"`
	Provider  string       `json:"provider,omitempty"`
	Model     string       `json:"model,omitempty"`
	SKU       string       `json:"sku,omitempty"`
	BotID     string       `json:"bot_id,omitempty"`
	RunID     string       `json:"run_id,omitempty"`
	RootRunID string       `json:"root_run_id,omitempty"`
	GroupBy   UsageGroupBy `json:"group_by,omitempty"`
	Limit     int          `json:"limit,omitempty"`
}

// UsageSummaryRow holds aggregated usage metrics for one group key.
type UsageSummaryRow struct {
	GroupKey                    string      `json:"group_key"`
	EventCount                  int64       `json:"event_count"`
	Tokens                      TokenCounts `json:"tokens"`
	Seconds                     int64       `json:"seconds,omitempty"`
	Bytes                       int64       `json:"bytes,omitempty"`
	Quantity                    int64       `json:"quantity,omitempty"`
	ProviderCostMicros          int64       `json:"provider_cost_micros"`
	MarkupMicros                int64       `json:"markup_micros"`
	BilledCostMicros            int64       `json:"billed_cost_micros"`
	EstimatedProviderCostMicros int64       `json:"estimated_provider_cost_micros"`
}

// UsageSummary is the grouped response returned by UsageMeter.Summary.
type UsageSummary struct {
	AccountID                        string            `json:"account_id"`
	GroupBy                          UsageGroupBy      `json:"group_by"`
	From                             *time.Time        `json:"from,omitempty"`
	To                               *time.Time        `json:"to,omitempty"`
	Rows                             []UsageSummaryRow `json:"rows"`
	TotalEvents                      int64             `json:"total_events"`
	TotalTokens                      TokenCounts       `json:"total_tokens"`
	TotalProviderCostMicros          int64             `json:"total_provider_cost_micros"`
	TotalMarkupMicros                int64             `json:"total_markup_micros"`
	TotalBilledCostMicros            int64             `json:"total_billed_cost_micros"`
	TotalEstimatedProviderCostMicros int64             `json:"total_estimated_provider_cost_micros"`
}

// PriceCatalog resolves effective price_list rate cards for EstimateCost.
type PriceCatalog interface {
	LookupPrice(ctx context.Context, skuOrModel string, at time.Time) (PriceEntry, error)
	UpsertPrice(ctx context.Context, entry PriceEntry) error
	ListPrices(ctx context.Context) ([]PriceEntry, error)
}

// UsageBudgetRepo manages tenant-scoped monthly spend budgets and evaluates
// current-month hugo_cloud spend thresholds. All operations resolve account_id
// from ctx via RequireAccount and return ErrNotFound across tenants.
type UsageBudgetRepo interface {
	Get(ctx context.Context, id string) (UsageBudget, error)
	GetForScope(ctx context.Context, botID string) (UsageBudget, error)
	List(ctx context.Context, opts ListOpts) (Page[UsageBudget], error)
	PutIfVersion(ctx context.Context, budget UsageBudget, baseVersion int64) (UsageBudget, error)
	Delete(ctx context.Context, id string) error
	MarkAlertSent(ctx context.Context, budgetID string, period string) (bool, error)
	Check(ctx context.Context, botID string, additionalCloudMicros int64, hostedBy HostedBy, at time.Time) (BudgetCheckResult, error)
}

// UsageMeter is the shared in-process usage tagging, token normalization,
// per-bucket costing, idempotent settlement, and run-receipt port implemented
// by internal/billing/meter and its in-memory fake.
type UsageMeter interface {
	NormalizeTokens(in TokenCounts, provider string) TokenCounts
	EstimateCost(ctx context.Context, rec UsageRecord) (CostBreakdown, error)
	Record(ctx context.Context, rec UsageRecord) (UsageLedgerRecord, error)
	SettleInference(ctx context.Context, reservationMicros int64, rec UsageRecord) (UsageLedgerRecord, error)
	CheckBudget(ctx context.Context, botID string, estimatedCloudMicros int64, hostedBy HostedBy) (BudgetCheckResult, error)
	RunReceipt(ctx context.Context, runID string) (RunUsageReceipt, error)
	Summary(ctx context.Context, q UsageQuery) (UsageSummary, error)
}
