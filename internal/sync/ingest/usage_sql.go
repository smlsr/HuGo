package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// recordUsageItemTx writes one usage_ledger record atomically inside the active
// ingest SQL transaction (which already has Postgres RLS app.account_id set).
//
// When UsageMeter is *meter.Meter, SQL pricing, ledger insertion, and budget
// evaluation execute directly on tx (avoiding single-connection SQLite
// deadlocks while committing/rolling back atomically with device_events and
// projections). When UsageMeter is a custom implementation (such as a test
// fake or error injector), Record executes inside the transaction callback so
// any error rolls back tx, and any BYOK fallback cost update runs on tx under
// Postgres RLS with checked error handling.
func (ing *Ingestor) recordUsageItemTx(
	ctx context.Context,
	tx *gorm.DB,
	acct string,
	now time.Time,
	item pendingUsageRecord,
	txBilledEnd map[string]computeCursorPoint,
	post *usagePostCommit,
) error {
	um := ing.resolveUsageMeter()
	if um == nil {
		return nil
	}

	var (
		saved        ports.UsageLedgerRecord
		budgetEvents []ports.BudgetEvent
		err          error
	)

	if _, isSQLMeter := um.(*meter.Meter); isSQLMeter {
		saved, budgetEvents, err = ing.recordUsageSQLTx(ctx, tx, acct, now, item)
		if err != nil {
			return fmt.Errorf("record usage (%s): %w", item.Record.IdempotencyKey, err)
		}
		if post != nil {
			post.Records = append(post.Records, saved)
			post.StorageOps = append(post.StorageOps, item.Record.StorageOp)
			post.BudgetEvents = append(post.BudgetEvents, budgetEvents...)
		}
	} else {
		acctCtx := ports.WithAccount(ctx, acct)
		saved, err = um.Record(acctCtx, item.Record)
		if err != nil {
			return fmt.Errorf("record usage (%s): %w", item.Record.IdempotencyKey, err)
		}
		if item.FallbackEstimatedProviderCostMicros > 0 &&
			saved.HostedBy == ports.HostedByBYOK &&
			saved.EstimatedProviderCostMicros == 0 &&
			!saved.Duplicate &&
			saved.ID != "" {
			if updErr := tx.Table("usage_ledger").
				Where("id = ? AND account_id = ? AND hosted_by = ? AND estimated_provider_cost_micros = 0",
					saved.ID, acct, string(ports.HostedByBYOK)).
				Update("estimated_provider_cost_micros", item.FallbackEstimatedProviderCostMicros).Error; updErr != nil {
				return fmt.Errorf("update byok fallback cost (%s): %w", saved.ID, updErr)
			}
		}
	}

	if item.Record.Kind == ports.UsageKindComputer && item.Record.ComputerID != "" && txBilledEnd != nil {
		recAt := saved.At.UTC()
		recSecs := saved.Seconds
		recTags := saved.Tags
		if recAt.IsZero() {
			recAt = item.Record.At.UTC()
			recSecs = item.Record.Seconds
			recTags = item.Record.Tags
		}
		if recSecs > 0 {
			end := recAt.Add(time.Duration(recSecs) * time.Second)
			transition := ""
			if recTags != nil {
				transition = strings.ToLower(strings.TrimSpace(recTags["transition"]))
			}
			prev := txBilledEnd[item.Record.ComputerID]
			if !end.Before(prev.End) {
				txBilledEnd[item.Record.ComputerID] = computeCursorPoint{
					At:         recAt,
					End:        end,
					Transition: transition,
				}
			}
		}
	}

	return nil
}

func (ing *Ingestor) recordUsageSQLTx(
	ctx context.Context,
	tx *gorm.DB,
	acct string,
	now time.Time,
	item pendingUsageRecord,
) (ports.UsageLedgerRecord, []ports.BudgetEvent, error) {
	rec := item.Record
	if rec.AccountID != "" && trimChar26(rec.AccountID) != acct {
		return ports.UsageLedgerRecord{}, nil, ports.ErrConflict
	}
	if err := rec.Validate(); err != nil {
		return ports.UsageLedgerRecord{}, nil, err
	}

	at := rec.At
	if at.IsZero() {
		at = now.UTC()
	} else {
		at = at.UTC()
	}
	rec.At = at
	rec.AccountID = acct

	if rec.CallKind == "" {
		rec.CallKind = defaultUsageCallKind(rec.Kind)
	}
	if rec.Outcome == "" {
		rec.Outcome = ports.UsageOutcomeOK
	}

	tokens := meter.NormalizeTokens(rec.Tokens, rec.Provider)
	rec.Tokens = tokens

	cost, err := estimateUsageCostTx(tx, rec, at, ing.defaultMarkupBPS)
	if err != nil {
		return ports.UsageLedgerRecord{}, nil, err
	}

	// Enforce strict cloud vs BYOK/local billing separation invariant.
	if !rec.HostedBy.IsCloudBilled() {
		cost.BilledCostMicros = 0
		cost.MarkupMicros = 0
	}

	// Apply client-reported BYOK reference estimate directly before insert so
	// no post-commit unscoped UPDATE is ever needed.
	if item.FallbackEstimatedProviderCostMicros > 0 &&
		rec.HostedBy == ports.HostedByBYOK &&
		cost.EstimatedProviderCostMicros == 0 {
		cost.EstimatedProviderCostMicros = item.FallbackEstimatedProviderCostMicros
	}

	qty := resolveUsageQuantity(rec, tokens, cost.UnitKind)
	row := buildUsageLedgerRow(acct, rec, tokens, cost, qty, now.UTC())

	inserted, err := insertUsageLedgerRowTx(tx, row)
	if err != nil {
		return ports.UsageLedgerRecord{}, nil, err
	}
	if !inserted {
		var existing meter.UsageLedgerRow
		if err := tx.Where("account_id = ? AND idempotency_key = ?", acct, derefStr(row.IdempotencyKey)).
			Take(&existing).Error; err != nil {
			return ports.UsageLedgerRecord{}, nil, err
		}
		return usageLedgerRowToPort(existing, true), nil, nil
	}

	var budgetEvents []ports.BudgetEvent
	if rec.HostedBy.IsCloudBilled() && cost.BilledCostMicros > 0 {
		evts, bErr := evaluateUsageBudgetsTx(tx, acct, rec.BotID, at, now.UTC())
		if bErr != nil {
			return ports.UsageLedgerRecord{}, nil, bErr
		}
		budgetEvents = evts
	}

	return usageLedgerRowToPort(row, false), budgetEvents, nil
}

func estimateUsageCostTx(tx *gorm.DB, rec ports.UsageRecord, at time.Time, defaultMarkupBPS int) (ports.CostBreakdown, error) {
	if rec.HostedBy == ports.HostedByLocal || rec.HostedBy == ports.HostedByPlatformIncluded {
		return meter.CalculateCost(rec, nil, defaultMarkupBPS)
	}
	price, err := resolvePriceTx(tx, rec, at)
	if err != nil {
		if errors.Is(err, ports.ErrPriceNotFound) {
			if rec.HostedBy == ports.HostedByBYOK || !usageHasBillableConsumption(rec, rec.Tokens) {
				return meter.CalculateCost(rec, nil, defaultMarkupBPS)
			}
			return ports.CostBreakdown{}, fmt.Errorf("%w: no active price_list entry for sku=%q model=%q at %s",
				ports.ErrPriceNotFound, rec.SKU, rec.Model, at.Format(time.RFC3339))
		}
		return ports.CostBreakdown{}, err
	}
	return meter.CalculateCost(rec, price, defaultMarkupBPS)
}

func resolvePriceTx(tx *gorm.DB, rec ports.UsageRecord, at time.Time) (*ports.PriceEntry, error) {
	keys := usageCandidatePriceKeys(rec)
	if len(keys) == 0 {
		return nil, ports.ErrPriceNotFound
	}
	var rows []meter.PriceListRow
	if err := tx.Where("model IN ?", keys).Find(&rows).Error; err != nil {
		return nil, err
	}
	byModel := make(map[string]ports.PriceEntry, len(rows))
	for _, r := range rows {
		pe := priceListRowToPort(r)
		if pe.ActiveAt(at) {
			byModel[pe.Model] = pe
		}
	}
	for _, key := range keys {
		if pe, ok := byModel[key]; ok {
			return &pe, nil
		}
	}
	return nil, ports.ErrPriceNotFound
}

func insertUsageLedgerRowTx(tx *gorm.DB, row meter.UsageLedgerRow) (bool, error) {
	if row.IdempotencyKey != nil && *row.IdempotencyKey != "" {
		res := tx.Clauses(clause.OnConflict{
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
			return false, res.Error
		}
		return res.RowsAffected > 0, nil
	}
	if err := tx.Create(&row).Error; err != nil {
		return false, err
	}
	return true, nil
}

func evaluateUsageBudgetsTx(tx *gorm.DB, acct, botID string, at, now time.Time) ([]ports.BudgetEvent, error) {
	utc := at.UTC()
	start := time.Date(utc.Year(), utc.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	period := start.Format("2006-01")

	var budgets []meter.UsageBudgetRow
	if strings.TrimSpace(botID) != "" {
		var botRow meter.UsageBudgetRow
		err := tx.Where("account_id = ? AND bot_id = ?", acct, strings.TrimSpace(botID)).Take(&botRow).Error
		if err == nil {
			budgets = append(budgets, botRow)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	var acctRow meter.UsageBudgetRow
	err := tx.Where("account_id = ? AND bot_id IS NULL", acct).Take(&acctRow).Error
	if err == nil {
		budgets = append(budgets, acctRow)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if len(budgets) == 0 {
		return nil, nil
	}

	var events []ports.BudgetEvent
	for _, b := range budgets {
		scopeBot := trimChar26(derefStr(b.BotID))
		q := tx.Table("usage_ledger").
			Select("COALESCE(SUM(billed_cost_micros), 0)").
			Where("account_id = ? AND hosted_by = ? AND at >= ? AND at < ?",
				acct, string(ports.HostedByHugoCloud), start, end)
		if scopeBot != "" {
			q = q.Where("bot_id = ?", scopeBot)
		}
		var spend int64
		if err := q.Scan(&spend).Error; err != nil {
			return nil, err
		}

		thresholdCrossed := false
		exceeded := false
		if b.MonthlyLimitMicros == 0 {
			thresholdCrossed = spend > 0
			exceeded = spend >= 0
		} else {
			lhs := new(big.Int).Mul(big.NewInt(spend), big.NewInt(100))
			rhs := new(big.Int).Mul(big.NewInt(b.MonthlyLimitMicros), big.NewInt(int64(b.AlertThresholdPct)))
			thresholdCrossed = lhs.Cmp(rhs) >= 0
			exceeded = spend >= b.MonthlyLimitMicros
		}

		budgetID := trimChar26(b.ID)
		if thresholdCrossed {
			upd := tx.Model(&meter.UsageBudgetRow{}).
				Where("account_id = ? AND id = ? AND (last_alert_period IS NULL OR last_alert_period <> ?)",
					acct, budgetID, period).
				Updates(map[string]any{
					"last_alert_period": period,
					"updated_at":        now,
				})
			if upd.Error != nil {
				return nil, upd.Error
			}
			if upd.RowsAffected > 0 {
				events = append(events, ports.BudgetEvent{
					Kind:               ports.BudgetEventThreshold,
					AccountID:          acct,
					BudgetID:           budgetID,
					BotID:              scopeBot,
					Period:             period,
					MonthlySpendMicros: spend,
					LimitMicros:        b.MonthlyLimitMicros,
					AlertThresholdPct:  b.AlertThresholdPct,
					HardStopEnabled:    b.HardStopEnabled,
					At:                 utc,
				})
			}
		}
		if exceeded {
			events = append(events, ports.BudgetEvent{
				Kind:               ports.BudgetEventExceeded,
				AccountID:          acct,
				BudgetID:           budgetID,
				BotID:              scopeBot,
				Period:             period,
				MonthlySpendMicros: spend,
				LimitMicros:        b.MonthlyLimitMicros,
				AlertThresholdPct:  b.AlertThresholdPct,
				HardStopEnabled:    b.HardStopEnabled,
				At:                 utc,
			})
		}
	}
	return events, nil
}

// emitPostCommitUsage emits usage.recorded telemetry/logs and publishes
// usage.budget.* events on ports.Bus strictly AFTER the SQL transaction commits.
// Bus publish errors are logged and never fail an already-committed ack.
func (ing *Ingestor) emitPostCommitUsage(ctx context.Context, post *usagePostCommit) {
	if post == nil {
		return
	}
	for i, rec := range post.Records {
		if rec.Kind == ports.UsageKindComputer && !rec.Duplicate && rec.ComputerID != "" {
			ing.clearObservedStopIfBilled(rec.AccountID, rec.ComputerID, rec.At)
		}
		storageOp := ""
		if i < len(post.StorageOps) {
			storageOp = post.StorageOps[i]
		}
		ing.emitUsageTelemetry(ctx, rec, storageOp)
	}
	for _, evt := range post.BudgetEvents {
		ing.emitBudgetEvent(ctx, evt)
	}
}

func (ing *Ingestor) emitUsageTelemetry(ctx context.Context, rec ports.UsageLedgerRecord, storageOp string) {
	outcomeAttr := string(rec.Outcome)
	if rec.Duplicate {
		outcomeAttr = "duplicate"
	}

	if ing.instruments != nil {
		ing.instruments.UsageEvents.Add(
			ctx,
			1,
			attribute.String("kind", string(rec.Kind)),
			attribute.String("call_kind", string(rec.CallKind)),
			attribute.String("hosted_by", string(rec.HostedBy)),
			attribute.String("provider", rec.Provider),
			attribute.String("outcome", outcomeAttr),
		)

		if !rec.Duplicate {
			if rec.HostedBy == ports.HostedByHugoCloud && rec.BilledCostMicros > 0 {
				ing.instruments.UsageBilledCostMicros.Add(
					ctx,
					rec.BilledCostMicros,
					attribute.String("kind", string(rec.Kind)),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
				)
			}
			if rec.HostedBy == ports.HostedByBYOK && rec.EstimatedProviderCostMicros > 0 {
				ing.instruments.UsageEstimatedCostMicros.Add(
					ctx,
					rec.EstimatedProviderCostMicros,
					attribute.String("kind", string(rec.Kind)),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
				)
			}

			recordTokenBucket := func(tokenKind string, n int64) {
				if n <= 0 {
					return
				}
				ing.instruments.UsageTokens.Add(
					ctx,
					n,
					attribute.String("model", rec.Model),
					attribute.String("provider", rec.Provider),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("hosted_by", string(rec.HostedBy)),
					attribute.String("token_kind", tokenKind),
				)
			}
			recordTokenBucket("uncached_input", rec.Tokens.UncachedInputTokens)
			recordTokenBucket("cache_read", rec.Tokens.CacheReadTokens)
			recordTokenBucket("cache_write", rec.Tokens.CacheWriteTokens)
			recordTokenBucket("output", rec.Tokens.OutputTokens)
			recordTokenBucket("reasoning", rec.Tokens.ReasoningTokens)
			recordTokenBucket("embedding", rec.Tokens.EmbeddingTokens)

			if rec.LatencyMS > 0 {
				ing.instruments.UsageLatency.Record(
					ctx,
					float64(rec.LatencyMS),
					attribute.String("kind", string(rec.Kind)),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
					attribute.String("outcome", string(rec.Outcome)),
				)
			}

			if rec.Seconds > 0 && (rec.Kind == ports.UsageKindComputer || rec.Kind == ports.UsageKindBrowser || rec.Kind == ports.UsageKindRoutine) {
				ing.instruments.UsageRuntimeSeconds.Add(
					ctx,
					rec.Seconds,
					attribute.String("kind", string(rec.Kind)),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
				)
			}

			if rec.Bytes > 0 && rec.Kind == ports.UsageKindStorage {
				op := strings.ToLower(strings.TrimSpace(storageOp))
				if op != "upload" && op != "egress" {
					if rec.UnitKind == ports.UsageUnitGBEgress {
						op = "egress"
					} else {
						op = "upload"
					}
				}
				ing.instruments.UsageStorageBytes.Add(
					ctx,
					rec.Bytes,
					attribute.String("op", op),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
				)
			}
		}
	}

	if ing.logger != nil {
		var traceID, spanID string
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			traceID = sc.TraceID().String()
			spanID = sc.SpanID().String()
		}
		ing.logger.LogAttrs(ctx, slog.LevelInfo, "usage.recorded",
			slog.String("service", ing.serviceName),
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
			slog.Int64("billed_cost_micros", rec.BilledCostMicros),
			slog.Int64("estimated_provider_cost_micros", rec.EstimatedProviderCostMicros),
			slog.String("idempotency_key", rec.IdempotencyKey),
		)
	}
}

func (ing *Ingestor) emitBudgetEvent(ctx context.Context, evt ports.BudgetEvent) {
	if ing.instruments != nil {
		eventLabel := "threshold"
		if evt.Kind == ports.BudgetEventExceeded {
			eventLabel = "exceeded"
		}
		ing.instruments.BillingBudgetEvents.Add(
			ctx,
			1,
			attribute.String("event", eventLabel),
			attribute.Bool("hard_stop", evt.HardStopEnabled),
		)
	}
	if ing.logger != nil {
		attrs := []slog.Attr{
			slog.String("service", ing.serviceName),
			slog.String("version", buildinfo.FullVersion()),
			slog.String("commit", buildinfo.ShortHash()),
			slog.String("account_id", evt.AccountID),
			slog.String("budget_id", evt.BudgetID),
			slog.String("period", evt.Period),
			slog.Int64("monthly_spend_micros", evt.MonthlySpendMicros),
			slog.Int64("limit_micros", evt.LimitMicros),
			slog.Int("alert_threshold_pct", evt.AlertThresholdPct),
			slog.Bool("hard_stop_enabled", evt.HardStopEnabled),
		}
		if evt.BotID != "" {
			attrs = append(attrs, slog.String("bot_id", evt.BotID))
		}
		ing.logger.LogAttrs(ctx, slog.LevelWarn, string(evt.Kind), attrs...)
	}
	if bus := ing.resolveBus(); bus != nil {
		if payload, err := json.Marshal(evt); err == nil {
			if pErr := bus.Publish(ctx, string(evt.Kind), payload); pErr != nil && ing.logger != nil {
				ing.logger.WarnContext(ctx, "post-commit budget bus publish failed",
					slog.String("topic", string(evt.Kind)),
					slog.String("error", pErr.Error()),
				)
			}
		}
	}
}

func priceListRowToPort(r meter.PriceListRow) ports.PriceEntry {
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

func buildUsageLedgerRow(
	acct string,
	rec ports.UsageRecord,
	tokens ports.TokenCounts,
	cost ports.CostBreakdown,
	qty int64,
	now time.Time,
) meter.UsageLedgerRow {
	inTok := tokens.InputTokens
	outTok := tokens.OutputTokens
	var secsPtr *int64
	if rec.Seconds > 0 {
		s := rec.Seconds
		secsPtr = &s
	}
	sku := strings.TrimSpace(rec.SKU)
	if sku == "" {
		sku = strings.TrimSpace(cost.SKU)
	}
	rateVer := strings.TrimSpace(cost.RateCardVersion)
	if rateVer == "" {
		rateVer = "v1"
	}
	return meter.UsageLedgerRow{
		ID:                          storebilling.NewULID(now),
		AccountID:                   acct,
		At:                          rec.At.UTC(),
		Kind:                        string(rec.Kind),
		Model:                       strPtrOrNil(rec.Model),
		InputTokens:                 &inTok,
		OutputTokens:                &outTok,
		Seconds:                     secsPtr,
		CostMicros:                  cost.BilledCostMicros,
		RunID:                       strPtrOrNil(rec.RunID),
		UpstreamID:                  strPtrOrNil(rec.UpstreamID),
		IdempotencyKey:              strPtrOrNil(rec.IdempotencyKey),
		HostedBy:                    string(rec.HostedBy),
		CallKind:                    string(rec.CallKind),
		Provider:                    strings.TrimSpace(rec.Provider),
		ModelRef:                    strPtrOrNil(rec.ModelRef),
		SKU:                         strPtrOrNil(sku),
		UnitKind:                    string(cost.UnitKind),
		Quantity:                    qty,
		BotID:                       strPtrOrNil(rec.BotID),
		UserID:                      strPtrOrNil(rec.UserID),
		ConversationID:              strPtrOrNil(rec.ConversationID),
		RootRunID:                   strPtrOrNil(rec.RootRunID),
		StepIndex:                   cloneIntPtr(rec.StepIndex),
		ToolCallID:                  strPtrOrNil(rec.ToolCallID),
		SelectionID:                 strPtrOrNil(rec.SelectionID),
		RoutineRunID:                strPtrOrNil(rec.RoutineRunID),
		ComputerID:                  strPtrOrNil(rec.ComputerID),
		BrowserSessionID:            strPtrOrNil(rec.BrowserSessionID),
		UncachedInputTokens:         tokens.UncachedInputTokens,
		CacheReadTokens:             tokens.CacheReadTokens,
		CacheWriteTokens:            tokens.CacheWriteTokens,
		ReasoningTokens:             tokens.ReasoningTokens,
		TotalTokens:                 tokens.TotalTokens,
		EmbeddingTokens:             tokens.EmbeddingTokens,
		AudioInputSeconds:           rec.AudioInputSeconds,
		AudioOutputSeconds:          rec.AudioOutputSeconds,
		ImageCount:                  rec.ImageCount,
		Bytes:                       rec.Bytes,
		LatencyMS:                   rec.LatencyMS,
		Outcome:                     string(rec.Outcome),
		ProviderCostMicros:          cost.ProviderCostMicros,
		MarkupMicros:                cost.MarkupMicros,
		BilledCostMicros:            cost.BilledCostMicros,
		EstimatedProviderCostMicros: cost.EstimatedProviderCostMicros,
		RateCardVersion:             rateVer,
		Tags:                        marshalUsageTags(rec.Tags),
	}
}

func usageLedgerRowToPort(r meter.UsageLedgerRow, duplicate bool) ports.UsageLedgerRecord {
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
	return ports.UsageLedgerRecord{
		ID:               trimChar26(r.ID),
		AccountID:        trimChar26(r.AccountID),
		IdempotencyKey:   derefStr(r.IdempotencyKey),
		At:               r.At.UTC(),
		Kind:             ports.UsageKind(strings.TrimSpace(r.Kind)),
		CallKind:         ports.CallKind(strings.TrimSpace(r.CallKind)),
		HostedBy:         ports.HostedBy(strings.TrimSpace(r.HostedBy)),
		Provider:         strings.TrimSpace(r.Provider),
		Model:            derefStr(r.Model),
		ModelRef:         derefStr(r.ModelRef),
		SKU:              derefStr(r.SKU),
		UnitKind:         ports.UsageUnitKind(strings.TrimSpace(r.UnitKind)),
		Quantity:         r.Quantity,
		BotID:            trimChar26(derefStr(r.BotID)),
		UserID:           trimChar26(derefStr(r.UserID)),
		ConversationID:   trimChar26(derefStr(r.ConversationID)),
		RunID:            trimChar26(derefStr(r.RunID)),
		RootRunID:        trimChar26(derefStr(r.RootRunID)),
		StepIndex:        cloneIntPtr(r.StepIndex),
		ToolCallID:       derefStr(r.ToolCallID),
		SelectionID:      trimChar26(derefStr(r.SelectionID)),
		RoutineRunID:     derefStr(r.RoutineRunID),
		ComputerID:       trimChar26(derefStr(r.ComputerID)),
		BrowserSessionID: trimChar26(derefStr(r.BrowserSessionID)),
		UpstreamID:       derefStr(r.UpstreamID),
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
		Tags:                        unmarshalUsageTags(r.Tags),
		Duplicate:                   duplicate,
	}
}

func defaultUsageCallKind(kind ports.UsageKind) ports.CallKind {
	switch kind {
	case ports.UsageKindRouter:
		return ports.CallKindRouter
	case ports.UsageKindComputer, ports.UsageKindBrowser, ports.UsageKindMCP, ports.UsageKindRoutine, ports.UsageKindStorage:
		return ports.CallKindResource
	default:
		return ports.CallKindTurn
	}
}

func resolveUsageQuantity(rec ports.UsageRecord, tokens ports.TokenCounts, unitKind ports.UsageUnitKind) int64 {
	if rec.Quantity > 0 {
		return rec.Quantity
	}
	switch unitKind {
	case ports.UsageUnitToken:
		if tokens.TotalTokens > 0 {
			return tokens.TotalTokens
		}
		return tokens.EmbeddingTokens
	case ports.UsageUnitSecond, ports.UsageUnitMinute:
		return rec.Seconds
	case ports.UsageUnitGBEgress, ports.UsageUnitGBMonth:
		return rec.Bytes
	case ports.UsageUnitImage:
		return int64(rec.ImageCount)
	case ports.UsageUnitExecution:
		if rec.Outcome == "" || rec.Outcome == ports.UsageOutcomeOK {
			return 1
		}
		return 0
	default:
		return 0
	}
}

func usageCandidatePriceKeys(rec ports.UsageRecord) []string {
	seen := make(map[string]struct{}, 6)
	keys := make([]string, 0, 6)
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" {
			return
		}
		if _, ok := seen[k]; ok {
			return
		}
		seen[k] = struct{}{}
		keys = append(keys, k)
	}
	add(rec.SKU)
	add(rec.Model)
	add(rec.ModelRef)
	for _, raw := range []string{rec.ModelRef, rec.Model} {
		s := strings.TrimSpace(raw)
		for _, prefix := range []string{"cloud:", "local:"} {
			if strings.HasPrefix(s, prefix) {
				s = strings.TrimPrefix(s, prefix)
				add(s)
				break
			}
		}
		if idx := strings.IndexByte(s, '/'); idx > 0 && idx+1 < len(s) {
			add(s[idx+1:])
		}
	}
	return keys
}

func usageHasBillableConsumption(rec ports.UsageRecord, tokens ports.TokenCounts) bool {
	if tokens.InputTokens > 0 || tokens.UncachedInputTokens > 0 ||
		tokens.CacheReadTokens > 0 || tokens.CacheWriteTokens > 0 ||
		tokens.OutputTokens > 0 || tokens.ReasoningTokens > 0 ||
		tokens.TotalTokens > 0 || tokens.EmbeddingTokens > 0 {
		return true
	}
	if rec.AudioInputSeconds > 0 || rec.AudioOutputSeconds > 0 || rec.ImageCount > 0 ||
		rec.Seconds > 0 || rec.Bytes > 0 || rec.Quantity > 0 {
		return true
	}
	if (rec.Kind == ports.UsageKindRoutine || rec.Kind == ports.UsageKindMCP) &&
		(rec.Outcome == "" || rec.Outcome == ports.UsageOutcomeOK) {
		return true
	}
	return false
}

func marshalUsageTags(tags map[string]string) string {
	if len(tags) == 0 {
		return "{}"
	}
	clean := make(map[string]string, len(tags))
	for k, v := range tags {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" || isSensitiveUsageTagKey(lk) {
			continue
		}
		clean[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	if len(clean) == 0 {
		return "{}"
	}
	b, err := json.Marshal(clean)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func unmarshalUsageTags(raw string) map[string]string {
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

func isSensitiveUsageTagKey(lowerKey string) bool {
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

func isMissingTableErr(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "does not exist")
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

func derefStr(p *string) string {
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
