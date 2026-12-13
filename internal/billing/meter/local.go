package meter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// LocalUsageStore persists offline BYOK and local-engine usage events into the
// bot SQLite table `local_usage_events` (db/migrations/bot/0007_local_usage_tags.sql)
// until SYNC-OUTBOX projects them to cloud `usage_ledger`.
//
// LocalUsageStore ALWAYS enforces billed_cost_micros = 0 and cost_micros = 0 so
// local/BYOK runs never charge HUGO Cloud credits.
type LocalUsageStore struct {
	db          *gorm.DB
	clock       ports.Clock
	logger      *slog.Logger
	serviceName string
	instruments *telemetry.Instruments
	prices      ports.PriceCatalog
}

// LocalOption configures a LocalUsageStore.
type LocalOption func(*LocalUsageStore)

// WithLocalClock overrides the clock used by LocalUsageStore.
func WithLocalClock(clock ports.Clock) LocalOption {
	return func(s *LocalUsageStore) {
		if clock != nil {
			s.clock = clock
		}
	}
}

// WithLocalLogger attaches a structured slog.Logger for local usage.recorded logs.
func WithLocalLogger(l *slog.Logger) LocalOption {
	return func(s *LocalUsageStore) {
		if l != nil {
			s.logger = l
		}
	}
}

// WithLocalInstruments attaches catalog OTel instruments for local usage metrics.
func WithLocalInstruments(inst *telemetry.Instruments) LocalOption {
	return func(s *LocalUsageStore) {
		s.instruments = inst
	}
}

// WithLocalPriceCatalog attaches an optional reference PriceCatalog used to
// compute estimated_provider_cost_micros for hosted_by=byok events while
// keeping billed_cost_micros=0.
func WithLocalPriceCatalog(prices ports.PriceCatalog) LocalOption {
	return func(s *LocalUsageStore) {
		s.prices = prices
	}
}

// NewLocalUsageStore constructs a LocalUsageStore over an existing bot SQLite
// *sql.DB (migrated via internal/store/migrate.NewBot / db/migrations/bot/0007_local_usage_tags.sql).
func NewLocalUsageStore(sqlDB *sql.DB, opts ...LocalOption) (*LocalUsageStore, error) {
	if sqlDB == nil {
		return nil, errors.New("meter: bot sql.DB must not be nil")
	}
	dialector, err := storebilling.NewDialector(storebilling.DialectSQLite, sqlDB)
	if err != nil {
		return nil, err
	}
	s := &LocalUsageStore{
		clock:       ports.RealClock{},
		logger:      slog.New(slog.DiscardHandler),
		serviceName: "hugod",
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	gdb, err := gorm.Open(dialector, &gorm.Config{
		Logger:  logger.Discard,
		NowFunc: func() time.Time { return s.clock.Now().UTC() },
	})
	if err != nil {
		return nil, fmt.Errorf("meter: init local sqlite gorm: %w", err)
	}
	s.db = gdb
	return s, nil
}

// RecordLocal writes one idempotent local_usage_events row for hugod BYOK or
// local-engine calls. Rejects hosted_by=hugo_cloud so cloud-billed events are
// never silently dropped into the local unbilled table.
func (s *LocalUsageStore) RecordLocal(ctx context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.UsageLedgerRecord{}, err
	}
	if rec.AccountID != "" && trimChar26(rec.AccountID) != acct {
		return ports.UsageLedgerRecord{}, ports.ErrConflict
	}
	if rec.HostedBy == "" {
		rec.HostedBy = ports.HostedByLocal
	}
	if rec.HostedBy.IsCloudBilled() {
		return ports.UsageLedgerRecord{}, fmt.Errorf("%w: local_usage_events stores non-cloud (byok/local/platform_included) rows only", ports.ErrInvalidInput)
	}
	if _, planeErr := ApplyCredentialSource(&rec); planeErr != nil {
		return ports.UsageLedgerRecord{}, planeErr
	}
	if err := rec.Validate(); err != nil {
		return ports.UsageLedgerRecord{}, err
	}

	at := rec.At
	if at.IsZero() {
		at = s.clock.Now().UTC()
	} else {
		at = at.UTC()
	}
	rec.At = at
	if rec.CallKind == "" {
		rec.CallKind = defaultCallKind(rec.Kind)
	}
	if rec.Outcome == "" {
		rec.Outcome = ports.UsageOutcomeOK
	}

	tokens := NormalizeTokens(rec.Tokens, rec.Provider)
	rec.Tokens = tokens

	var price *ports.PriceEntry
	if rec.HostedBy == ports.HostedByBYOK && s.prices != nil {
		for _, key := range candidatePriceKeys(rec) {
			pe, err := s.prices.LookupPrice(ctx, key, at)
			if err == nil {
				price = &pe
				break
			}
		}
	}
	cost, err := CalculateCost(rec, price, 0)
	if err != nil {
		return ports.UsageLedgerRecord{}, err
	}
	cost.BilledCostMicros = 0
	cost.MarkupMicros = 0

	qty := resolveQuantity(rec, tokens, cost.UnitKind)
	base := buildLedgerRow(acct, rec, tokens, cost, qty, s.clock.Now().UTC())
	row := LocalUsageEventRow{
		UsageLedgerRow: base,
		Synced:         false,
	}

	var saved ports.UsageLedgerRecord
	if row.IdempotencyKey != nil && *row.IdempotencyKey != "" {
		res := s.db.WithContext(ctx).Clauses(clause.OnConflict{
			Columns: []clause.Column{
				{Name: "account_id"},
				{Name: "idempotency_key"},
			},
			TargetWhere: clause.Where{
				Exprs: []clause.Expression{
					clause.Expr{SQL: "idempotency_key IS NOT NULL"},
				},
			},
			DoNothing: true,
		}).Create(&row)
		if res.Error != nil {
			return ports.UsageLedgerRecord{}, mapGormErr(res.Error)
		}
		if res.RowsAffected == 0 {
			var existing LocalUsageEventRow
			if err := s.db.WithContext(ctx).
				Where("account_id = ? AND idempotency_key = ?", acct, *row.IdempotencyKey).
				Take(&existing).Error; err != nil {
				return ports.UsageLedgerRecord{}, mapGormErr(err)
			}
			saved = existing.toPort(true)
			s.emitLocalTelemetry(ctx, saved)
			return saved, nil
		}
	} else {
		if err := s.db.WithContext(ctx).Create(&row).Error; err != nil {
			return ports.UsageLedgerRecord{}, mapGormErr(err)
		}
	}

	saved = row.toPort(false)
	s.emitLocalTelemetry(ctx, saved)
	return saved, nil
}

// ListUnsynced returns unsynced local_usage_events rows for the tenant in
// chronological order (for SYNC-OUTBOX draining).
func (s *LocalUsageStore) ListUnsynced(ctx context.Context, limit int) ([]ports.UsageLedgerRecord, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = ports.DefaultPageLimit
	}
	if limit > ports.MaxPageLimit {
		limit = ports.MaxPageLimit
	}
	var rows []LocalUsageEventRow
	if err := s.db.WithContext(ctx).
		Where("account_id = ? AND synced = ?", acct, false).
		Order("at ASC, id ASC").
		Limit(limit).
		Find(&rows).Error; err != nil {
		return nil, mapGormErr(err)
	}
	out := make([]ports.UsageLedgerRecord, len(rows))
	for i, r := range rows {
		out[i] = r.toPort(false)
	}
	return out, nil
}

// MarkSynced marks local_usage_events rows as projected to cloud usage_ledger.
func (s *LocalUsageStore) MarkSynced(ctx context.Context, ids []string) error {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return err
	}
	clean := make([]string, 0, len(ids))
	for _, id := range ids {
		if v := strings.TrimSpace(id); v != "" {
			clean = append(clean, v)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return mapGormErr(s.db.WithContext(ctx).
		Model(&LocalUsageEventRow{}).
		Where("account_id = ? AND id IN ?", acct, clean).
		Update("synced", true).Error)
}

func (s *LocalUsageStore) emitLocalTelemetry(ctx context.Context, rec ports.UsageLedgerRecord) {
	outcomeAttr := string(rec.Outcome)
	if rec.Duplicate {
		outcomeAttr = "duplicate"
	}
	credSource := strings.TrimSpace(rec.Tags["credential_source"])
	if credSource == "" {
		credSource = ResolveCredentialSource(rec.HostedBy)
	}
	if s.instruments != nil {
		s.instruments.UsageEvents.Add(
			ctx,
			1,
			attribute.String("kind", string(rec.Kind)),
			attribute.String("call_kind", string(rec.CallKind)),
			attribute.String("hosted_by", string(rec.HostedBy)),
			attribute.String("credential_source", credSource),
			attribute.String("provider", rec.Provider),
			attribute.String("outcome", outcomeAttr),
		)
		if !rec.Duplicate {
			if rec.HostedBy == ports.HostedByBYOK && rec.EstimatedProviderCostMicros > 0 {
				s.instruments.UsageEstimatedCostMicros.Add(
					ctx,
					rec.EstimatedProviderCostMicros,
					attribute.String("kind", string(rec.Kind)),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
				)
			}
			for _, b := range []struct {
				kind string
				val  int64
			}{
				{"uncached_input", rec.Tokens.UncachedInputTokens},
				{"cache_read", rec.Tokens.CacheReadTokens},
				{"cache_write", rec.Tokens.CacheWriteTokens},
				{"output", rec.Tokens.OutputTokens},
				{"reasoning", rec.Tokens.ReasoningTokens},
				{"embedding", rec.Tokens.EmbeddingTokens},
			} {
				if b.val > 0 {
					s.instruments.UsageTokens.Add(
						ctx,
						b.val,
						attribute.String("model", rec.Model),
						attribute.String("provider", rec.Provider),
						attribute.String("call_kind", string(rec.CallKind)),
						attribute.String("hosted_by", string(rec.HostedBy)),
						attribute.String("credential_source", credSource),
						attribute.String("token_kind", b.kind),
					)
				}
			}
			if rec.LatencyMS > 0 {
				s.instruments.UsageLatency.Record(
					ctx,
					float64(rec.LatencyMS),
					attribute.String("kind", string(rec.Kind)),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
					attribute.String("credential_source", credSource),
					attribute.String("outcome", string(rec.Outcome)),
				)
			}
		}
	}
	if s.logger != nil {
		var traceID, spanID string
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			traceID = sc.TraceID().String()
			spanID = sc.SpanID().String()
		}
		s.logger.LogAttrs(ctx, slog.LevelInfo, "usage.recorded",
			slog.String("service", s.serviceName),
			slog.String("version", buildinfo.FullVersion()),
			slog.String("commit", buildinfo.ShortHash()),
			slog.String("trace_id", traceID),
			slog.String("span_id", spanID),
			slog.String("account_id", rec.AccountID),
			slog.String("bot_id", rec.BotID),
			slog.String("conversation_id", rec.ConversationID),
			slog.String("run_id", rec.RunID),
			slog.String("root_run_id", rec.RootRunID),
			slog.String("user_id", rec.UserID),
			slog.String("kind", string(rec.Kind)),
			slog.String("call_kind", string(rec.CallKind)),
			slog.String("provider", rec.Provider),
			slog.String("model", rec.Model),
			slog.String("model_ref", rec.ModelRef),
			slog.String("sku", rec.SKU),
			slog.String("hosted_by", string(rec.HostedBy)),
			slog.String("credential_source", credSource),
			slog.Int64("input_tokens", rec.Tokens.InputTokens),
			slog.Int64("uncached_input_tokens", rec.Tokens.UncachedInputTokens),
			slog.Int64("cache_read_tokens", rec.Tokens.CacheReadTokens),
			slog.Int64("cache_write_tokens", rec.Tokens.CacheWriteTokens),
			slog.Int64("output_tokens", rec.Tokens.OutputTokens),
			slog.Int64("reasoning_tokens", rec.Tokens.ReasoningTokens),
			slog.Int64("total_tokens", rec.Tokens.TotalTokens),
			slog.String("unit_kind", string(rec.UnitKind)),
			slog.Int64("quantity", rec.Quantity),
			slog.Int("latency_ms", rec.LatencyMS),
			slog.String("outcome", outcomeAttr),
			slog.Int64("provider_cost_micros", rec.ProviderCostMicros),
			slog.Int64("billed_cost_micros", 0),
			slog.Int64("estimated_provider_cost_micros", rec.EstimatedProviderCostMicros),
			slog.String("idempotency_key", rec.IdempotencyKey),
		)
	}
}
