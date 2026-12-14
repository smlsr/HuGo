package meter

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var _ ports.UsageBudgetRepo = (*BudgetRepo)(nil)

// BudgetRepo implements ports.UsageBudgetRepo over the shared billing store
// (PostgreSQL 17 and pure-Go SQLite).
type BudgetRepo struct {
	dialect     storebilling.Dialect
	db          *gorm.DB
	clock       ports.Clock
	logger      *slog.Logger
	serviceName string
	instruments *telemetry.Instruments
	sink        ports.BudgetEventSink
	bus         ports.Bus
}

// BudgetOption configures a BudgetRepo.
type BudgetOption func(*BudgetRepo)

// WithBudgetClock overrides the clock used for budget period calculations.
func WithBudgetClock(clock ports.Clock) BudgetOption {
	return func(r *BudgetRepo) {
		if clock != nil {
			r.clock = clock
		}
	}
}

// WithBudgetLogger sets the structured slog logger for budget events.
func WithBudgetLogger(l *slog.Logger) BudgetOption {
	return func(r *BudgetRepo) {
		if l != nil {
			r.logger = l
		}
	}
}

// WithBudgetServiceName overrides the service label in budget logs.
func WithBudgetServiceName(service string) BudgetOption {
	return func(r *BudgetRepo) {
		if s := strings.TrimSpace(service); s != "" {
			r.serviceName = s
		}
	}
}

// WithBudgetInstruments attaches catalog OTel instruments (hugo.billing.budget.events).
func WithBudgetInstruments(inst *telemetry.Instruments) BudgetOption {
	return func(r *BudgetRepo) {
		r.instruments = inst
	}
}

// WithBudgetEventSink attaches a callback sink for usage.budget.threshold and
// usage.budget.exceeded events.
func WithBudgetEventSink(sink ports.BudgetEventSink) BudgetOption {
	return func(r *BudgetRepo) {
		r.sink = sink
	}
}

// WithBudgetBus attaches a ports.Bus to publish budget threshold/exceeded events.
func WithBudgetBus(bus ports.Bus) BudgetOption {
	return func(r *BudgetRepo) {
		r.bus = bus
	}
}

// NewBudgetRepo constructs a UsageBudgetRepo over store.
func NewBudgetRepo(store *storebilling.Store, opts ...BudgetOption) (*BudgetRepo, error) {
	if store == nil {
		return nil, errors.New("meter: billing store must not be nil")
	}
	defaultSvc := "hugo-cloud"
	if store.Dialect() == storebilling.DialectSQLite {
		defaultSvc = "hugod"
	}
	r := &BudgetRepo{
		dialect:     store.Dialect(),
		db:          store.DB(),
		clock:       ports.RealClock{},
		logger:      slog.New(slog.DiscardHandler),
		serviceName: defaultSvc,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r, nil
}

// Get retrieves one tenant-scoped usage_budgets row by ID. Cross-tenant reads
// return ports.ErrNotFound.
func (r *BudgetRepo) Get(ctx context.Context, id string) (ports.UsageBudget, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.UsageBudget{}, err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ports.UsageBudget{}, ports.ErrInvalidInput
	}
	var row UsageBudgetRow
	if err := r.db.WithContext(ctx).
		Where("account_id = ? AND id = ?", acct, id).
		Take(&row).Error; err != nil {
		return ports.UsageBudget{}, mapGormErr(err)
	}
	return row.toPort(), nil
}

// GetForScope retrieves the budget for botID (or the account default budget
// when botID is empty). Returns ports.ErrNotFound when unset.
func (r *BudgetRepo) GetForScope(ctx context.Context, botID string) (ports.UsageBudget, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.UsageBudget{}, err
	}
	return r.getForScopeTx(ctx, r.db.WithContext(ctx), acct, strings.TrimSpace(botID))
}

func (r *BudgetRepo) getForScopeTx(ctx context.Context, tx *gorm.DB, acct, botID string) (ports.UsageBudget, error) {
	q := tx.WithContext(ctx).Where("account_id = ?", acct)
	if botID == "" {
		q = q.Where("bot_id IS NULL")
	} else {
		q = q.Where("bot_id = ?", botID)
	}
	var row UsageBudgetRow
	if err := q.Take(&row).Error; err != nil {
		return ports.UsageBudget{}, mapGormErr(err)
	}
	return row.toPort(), nil
}

// List returns tenant-scoped usage_budgets rows with deterministic cursor
// pagination (ordered by id ASC). Supports Filter["bot_id"].
func (r *BudgetRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.UsageBudget], error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.Page[ports.UsageBudget]{}, err
	}
	limit := opts.NormalizeLimit()
	q := r.db.WithContext(ctx).Where("account_id = ?", acct)
	for k, v := range opts.Filter {
		switch k {
		case "bot_id":
			if strings.TrimSpace(v) == "" {
				q = q.Where("bot_id IS NULL")
			} else {
				q = q.Where("bot_id = ?", strings.TrimSpace(v))
			}
		default:
			return ports.Page[ports.UsageBudget]{}, fmt.Errorf("%w: unsupported budget filter %q", ports.ErrInvalidInput, k)
		}
	}
	if opts.Cursor != "" {
		afterID, err := decodeCursor(opts.Cursor)
		if err != nil {
			return ports.Page[ports.UsageBudget]{}, err
		}
		q = q.Where("id > ?", afterID)
	}
	var rows []UsageBudgetRow
	if err := q.Order("id ASC").Limit(limit + 1).Find(&rows).Error; err != nil {
		return ports.Page[ports.UsageBudget]{}, mapGormErr(err)
	}
	var nextCursor string
	if len(rows) > limit {
		rows = rows[:limit]
		nextCursor = encodeCursor(trimChar26(rows[len(rows)-1].ID))
	}
	items := make([]ports.UsageBudget, len(rows))
	for i, row := range rows {
		items[i] = row.toPort()
	}
	return ports.Page[ports.UsageBudget]{Items: items, NextCursor: nextCursor}, nil
}

// PutIfVersion creates (baseVersion == 0) or atomically updates (baseVersion > 0)
// a tenant-scoped usage budget using optimistic concurrency control on version.
func (r *BudgetRepo) PutIfVersion(ctx context.Context, budget ports.UsageBudget, baseVersion int64) (ports.UsageBudget, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.UsageBudget{}, err
	}
	if baseVersion < 0 {
		return ports.UsageBudget{}, fmt.Errorf("%w: baseVersion must be >= 0", ports.ErrInvalidInput)
	}
	if budget.AlertThresholdPct == 0 {
		budget.AlertThresholdPct = 80
	}
	if err := budget.Validate(); err != nil {
		return ports.UsageBudget{}, err
	}
	if budget.AccountID != "" && trimChar26(budget.AccountID) != acct {
		return ports.UsageBudget{}, ports.ErrConflict
	}

	now := r.clock.Now().UTC()
	var saved ports.UsageBudget

	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfig(ctx, r.dialect, tx, acct); err != nil {
			return err
		}
		if baseVersion == 0 {
			if _, existingErr := r.getForScopeTx(ctx, tx, acct, strings.TrimSpace(budget.BotID)); existingErr == nil {
				return ports.ErrConflict
			} else if !errors.Is(existingErr, ports.ErrNotFound) {
				return existingErr
			}
			id := strings.TrimSpace(budget.ID)
			if id == "" {
				id = storebilling.NewULID(now)
			}
			row := UsageBudgetRow{
				ID:                 id,
				AccountID:          acct,
				BotID:              strPtrOrNil(budget.BotID),
				MonthlyLimitMicros: budget.MonthlyLimitMicros,
				AlertThresholdPct:  budget.AlertThresholdPct,
				HardStopEnabled:    budget.HardStopEnabled,
				LastAlertPeriod:    strPtrOrNil(budget.LastAlertPeriod),
				Version:            1,
				UpdatedBy:          strPtrOrNil(budget.UpdatedBy),
				UpdatedAt:          now,
				CreatedAt:          now,
			}
			insertTx := tx
			if r.dialect == storebilling.DialectPostgres {
				insertTx = insertTx.Clauses(clause.OnConflict{DoNothing: true})
			}
			res := insertTx.Create(&row)
			if res.Error != nil {
				return mapGormErr(res.Error)
			}
			if res.RowsAffected == 0 {
				return ports.ErrConflict
			}
			saved = row.toPort()
			return nil
		}

		// Optimistic CAS update by ID (or by (account_id, scope) when ID omitted).
		q := tx.Model(&UsageBudgetRow{}).Where("account_id = ? AND version = ?", acct, baseVersion)
		id := strings.TrimSpace(budget.ID)
		if id != "" {
			q = q.Where("id = ?", id)
		} else if strings.TrimSpace(budget.BotID) == "" {
			q = q.Where("bot_id IS NULL")
		} else {
			q = q.Where("bot_id = ?", strings.TrimSpace(budget.BotID))
		}

		res := q.Updates(map[string]any{
			"monthly_limit_micros": budget.MonthlyLimitMicros,
			"alert_threshold_pct":  budget.AlertThresholdPct,
			"hard_stop_enabled":    budget.HardStopEnabled,
			"updated_by":           strPtrOrNil(budget.UpdatedBy),
			"updated_at":           now,
			"version":              baseVersion + 1,
		})
		if res.Error != nil {
			return mapGormErr(res.Error)
		}
		if res.RowsAffected == 0 {
			return ports.ErrConflict
		}

		var updated UsageBudgetRow
		fetchQ := tx.Where("account_id = ?", acct)
		if id != "" {
			fetchQ = fetchQ.Where("id = ?", id)
		} else if strings.TrimSpace(budget.BotID) == "" {
			fetchQ = fetchQ.Where("bot_id IS NULL")
		} else {
			fetchQ = fetchQ.Where("bot_id = ?", strings.TrimSpace(budget.BotID))
		}
		if err := fetchQ.Take(&updated).Error; err != nil {
			return mapGormErr(err)
		}
		saved = updated.toPort()
		return nil
	})
	if err != nil {
		return ports.UsageBudget{}, err
	}
	return saved, nil
}

// Delete removes one tenant-scoped usage_budgets row. Returns ports.ErrNotFound
// when missing or owned by another tenant.
func (r *BudgetRepo) Delete(ctx context.Context, id string) error {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return err
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ports.ErrInvalidInput
	}
	res := r.db.WithContext(ctx).Where("account_id = ? AND id = ?", acct, id).Delete(&UsageBudgetRow{})
	if res.Error != nil {
		return mapGormErr(res.Error)
	}
	if res.RowsAffected == 0 {
		return ports.ErrNotFound
	}
	return nil
}

// MarkAlertSent atomically sets last_alert_period = period if not already set
// to period. Returns true only to the single caller that won the monthly alert
// emission for period ("YYYY-MM").
func (r *BudgetRepo) MarkAlertSent(ctx context.Context, budgetID string, period string) (bool, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return false, err
	}
	return r.markAlertSentTx(ctx, r.db.WithContext(ctx), acct, budgetID, period)
}

func (r *BudgetRepo) markAlertSentTx(ctx context.Context, tx *gorm.DB, acct, budgetID, period string) (bool, error) {
	budgetID = strings.TrimSpace(budgetID)
	period = strings.TrimSpace(period)
	if budgetID == "" || period == "" {
		return false, ports.ErrInvalidInput
	}
	res := tx.WithContext(ctx).
		Model(&UsageBudgetRow{}).
		Where("account_id = ? AND id = ? AND (last_alert_period IS NULL OR last_alert_period <> ?)", acct, budgetID, period).
		Updates(map[string]any{
			"last_alert_period": period,
			"updated_at":        r.clock.Now().UTC(),
		})
	if res.Error != nil {
		return false, mapGormErr(res.Error)
	}
	return res.RowsAffected > 0, nil
}

// Check evaluates current calendar-month hugo_cloud spend against the active
// budget for (account, botID). Non-cloud calls (byok, local, platform_included)
// are ALWAYS allowed and never return ErrBudgetExceeded.
func (r *BudgetRepo) Check(
	ctx context.Context,
	botID string,
	additionalCloudMicros int64,
	hostedBy ports.HostedBy,
	at time.Time,
) (ports.BudgetCheckResult, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.BudgetCheckResult{}, err
	}
	if at.IsZero() {
		at = r.clock.Now().UTC()
	} else {
		at = at.UTC()
	}
	period, start, end := billingMonthWindow(at)

	if !hostedBy.IsCloudBilled() {
		return ports.BudgetCheckResult{
			Allowed: true,
			Period:  period,
		}, nil
	}

	if additionalCloudMicros < 0 {
		additionalCloudMicros = 0
	}

	// Check bot-specific override first, then account default; if both exist,
	// enforce whichever blocks or crosses threshold (strictest-wins).
	budgets, err := r.resolveBudgetsTx(ctx, r.db.WithContext(ctx), acct, strings.TrimSpace(botID))
	if err != nil {
		return ports.BudgetCheckResult{}, err
	}
	if len(budgets) == 0 {
		return ports.BudgetCheckResult{
			Allowed: true,
			Period:  period,
		}, nil
	}

	var worst ports.BudgetCheckResult
	worst.Allowed = true
	worst.Period = period

	for i := range budgets {
		b := budgets[i]
		spend, err := r.monthlyCloudSpendTx(ctx, r.db.WithContext(ctx), acct, b.BotID, start, end)
		if err != nil {
			return ports.BudgetCheckResult{}, err
		}
		res := evaluateBudget(b, period, spend, additionalCloudMicros)
		if !res.Allowed {
			if r.instruments != nil {
				r.instruments.QuotaChecks.Add(ctx, 1,
					attribute.String("limit_kind", "org_budget"),
					attribute.String("action", "hard_stop"),
				)
			}
			r.emitBudgetEvent(ctx, ports.BudgetEvent{
				Kind:               ports.BudgetEventExceeded,
				AccountID:          acct,
				BudgetID:           b.ID,
				BotID:              b.BotID,
				Period:             period,
				MonthlySpendMicros: spend,
				LimitMicros:        b.MonthlyLimitMicros,
				AlertThresholdPct:  b.AlertThresholdPct,
				HardStopEnabled:    b.HardStopEnabled,
				At:                 at,
			})
			return res, ports.ErrBudgetExceeded
		}
		if !worst.HasBudget || res.Exceeded || (res.ThresholdCrossed && !worst.ThresholdCrossed) {
			worst = res
		}
	}
	if r.instruments != nil && worst.HasBudget {
		action := "allow"
		if worst.ThresholdCrossed || worst.Exceeded {
			action = "soft_alert"
		}
		r.instruments.QuotaChecks.Add(ctx, 1,
			attribute.String("limit_kind", "org_budget"),
			attribute.String("action", action),
		)
	}
	return worst, nil
}

// evaluatePostRecordTx checks active budgets after a new hugo_cloud row has
// been persisted in tx, emitting usage.budget.threshold at most once per
// YYYY-MM period and usage.budget.exceeded when monthly spend reaches or
// exceeds the limit.
func (r *BudgetRepo) evaluatePostRecordTx(ctx context.Context, tx *gorm.DB, acct, botID string, at time.Time) ([]ports.BudgetEvent, error) {
	period, start, end := billingMonthWindow(at.UTC())
	budgets, err := r.resolveBudgetsTx(ctx, tx, acct, strings.TrimSpace(botID))
	if err != nil {
		return nil, err
	}
	var events []ports.BudgetEvent
	for _, b := range budgets {
		spend, err := r.monthlyCloudSpendTx(ctx, tx, acct, b.BotID, start, end)
		if err != nil {
			return nil, err
		}
		res := evaluateBudget(b, period, spend, 0)
		if res.ThresholdCrossed {
			won, err := r.markAlertSentTx(ctx, tx, acct, b.ID, period)
			if err != nil {
				return nil, err
			}
			if won {
				events = append(events, ports.BudgetEvent{
					Kind:               ports.BudgetEventThreshold,
					AccountID:          acct,
					BudgetID:           b.ID,
					BotID:              b.BotID,
					Period:             period,
					MonthlySpendMicros: spend,
					LimitMicros:        b.MonthlyLimitMicros,
					AlertThresholdPct:  b.AlertThresholdPct,
					HardStopEnabled:    b.HardStopEnabled,
					At:                 at.UTC(),
				})
			}
		}
		if res.Exceeded {
			events = append(events, ports.BudgetEvent{
				Kind:               ports.BudgetEventExceeded,
				AccountID:          acct,
				BudgetID:           b.ID,
				BotID:              b.BotID,
				Period:             period,
				MonthlySpendMicros: spend,
				LimitMicros:        b.MonthlyLimitMicros,
				AlertThresholdPct:  b.AlertThresholdPct,
				HardStopEnabled:    b.HardStopEnabled,
				At:                 at.UTC(),
			})
		}
	}
	return events, nil
}

func (r *BudgetRepo) resolveBudgetsTx(ctx context.Context, tx *gorm.DB, acct, botID string) ([]ports.UsageBudget, error) {
	var out []ports.UsageBudget
	if botID != "" {
		b, err := r.getForScopeTx(ctx, tx, acct, botID)
		if err == nil {
			out = append(out, b)
		} else if !errors.Is(err, ports.ErrNotFound) {
			return nil, err
		}
	}
	acctBudget, err := r.getForScopeTx(ctx, tx, acct, "")
	if err == nil {
		out = append(out, acctBudget)
	} else if !errors.Is(err, ports.ErrNotFound) {
		return nil, err
	}
	return out, nil
}

func (r *BudgetRepo) monthlyCloudSpendTx(ctx context.Context, tx *gorm.DB, acct, botID string, start, end time.Time) (int64, error) {
	q := tx.WithContext(ctx).
		Table("usage_ledger").
		Select("COALESCE(SUM(billed_cost_micros), 0)").
		Where("account_id = ? AND hosted_by = ? AND at >= ? AND at < ?",
			acct, string(ports.HostedByHugoCloud), start.UTC(), end.UTC())
	if botID != "" {
		q = q.Where("bot_id = ?", botID)
	}
	var total int64
	if err := q.Scan(&total).Error; err != nil {
		return 0, mapGormErr(err)
	}
	return total, nil
}

func (r *BudgetRepo) emitBudgetEvent(ctx context.Context, evt ports.BudgetEvent) {
	if r.instruments != nil {
		eventLabel := "threshold"
		if evt.Kind == ports.BudgetEventExceeded {
			eventLabel = "exceeded"
		}
		r.instruments.BillingBudgetEvents.Add(
			ctx,
			1,
			attribute.String("event", eventLabel),
			attribute.Bool("hard_stop", evt.HardStopEnabled),
		)
	}
	if r.logger != nil {
		attrs := []slog.Attr{
			slog.String("service", r.serviceName),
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
		r.logger.LogAttrs(ctx, slog.LevelWarn, string(evt.Kind), attrs...)
	}
	if r.sink != nil {
		_ = r.sink.OnBudgetEvent(ctx, evt)
	}
	if r.bus != nil {
		if payload, err := json.Marshal(evt); err == nil {
			_ = r.bus.Publish(ctx, string(evt.Kind), payload)
		}
	}
}

// evaluateBudget computes threshold and hard-stop status using exact big.Int
// cross-multiplication (projected * 100 >= limit * alert_threshold_pct) so
// large micro-dollar budgets never overflow int64.
func evaluateBudget(b ports.UsageBudget, period string, monthlySpend, additionalMicros int64) ports.BudgetCheckResult {
	projected := monthlySpend + additionalMicros
	if projected < monthlySpend {
		projected = monthlySpend
	}
	bc := b
	res := ports.BudgetCheckResult{
		Allowed:              true,
		HasBudget:            true,
		Period:               period,
		MonthlySpendMicros:   monthlySpend,
		ProjectedSpendMicros: projected,
		LimitMicros:          b.MonthlyLimitMicros,
		AlertThresholdPct:    b.AlertThresholdPct,
		Budget:               &bc,
	}

	if b.MonthlyLimitMicros == 0 {
		res.ThresholdCrossed = projected > 0
		res.Exceeded = projected > 0 || monthlySpend >= 0
	} else {
		lhs := new(big.Int).Mul(big.NewInt(projected), big.NewInt(100))
		rhs := new(big.Int).Mul(big.NewInt(b.MonthlyLimitMicros), big.NewInt(int64(b.AlertThresholdPct)))
		res.ThresholdCrossed = lhs.Cmp(rhs) >= 0
		res.Exceeded = monthlySpend >= b.MonthlyLimitMicros || projected > b.MonthlyLimitMicros
	}

	if res.Exceeded && b.HardStopEnabled {
		res.Allowed = false
		res.HardStop = true
	}
	return res
}

func billingMonthWindow(at time.Time) (period string, start, end time.Time) {
	utc := at.UTC()
	start = time.Date(utc.Year(), utc.Month(), 1, 0, 0, 0, 0, time.UTC)
	end = start.AddDate(0, 1, 0)
	period = start.Format("2006-01")
	return period, start, end
}

func encodeCursor(id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(id))
}

func decodeCursor(cur string) (string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cur))
	if err != nil || len(raw) == 0 {
		return "", fmt.Errorf("%w: invalid cursor", ports.ErrInvalidInput)
	}
	return string(raw), nil
}
