package meter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	_ ports.UsageMeter   = (*Meter)(nil)
	_ ports.PriceCatalog = (*Meter)(nil)
)

// Meter is the shared in-process usage tagging, token normalization,
// per-bucket costing, idempotent settlement, budget-evaluation, structured
// slog logging, and OTel metering library backed by internal/store/billing.
type Meter struct {
	store            *storebilling.Store
	dialect          storebilling.Dialect
	db               *gorm.DB
	budgets          *BudgetRepo
	perUserBudgets   *PerUserBudgetStore
	clock            ports.Clock
	logger           *slog.Logger
	serviceName      string
	instruments      *telemetry.Instruments
	defaultMarkupBPS int
}

// Option configures a Meter.
type Option func(*meterConfig)

type meterConfig struct {
	clock            ports.Clock
	logger           *slog.Logger
	serviceName      string
	instruments      *telemetry.Instruments
	defaultMarkupBPS int
	budgetSink       ports.BudgetEventSink
	budgetBus        ports.Bus
	mail             ports.Mail
}

// WithClock overrides the clock used for timestamps and monthly budget windows.
func WithClock(clock ports.Clock) Option {
	return func(c *meterConfig) {
		if clock != nil {
			c.clock = clock
		}
	}
}

// WithLogger attaches a structured slog.Logger for usage.recorded and budget
// events.
func WithLogger(l *slog.Logger) Option {
	return func(c *meterConfig) {
		if l != nil {
			c.logger = l
		}
	}
}

// WithServiceName overrides the service attribute emitted in usage.recorded logs.
func WithServiceName(service string) Option {
	return func(c *meterConfig) {
		if s := strings.TrimSpace(service); s != "" {
			c.serviceName = s
		}
	}
}

// WithInstruments attaches catalog OpenTelemetry instruments from internal/telemetry.
func WithInstruments(inst *telemetry.Instruments) Option {
	return func(c *meterConfig) {
		c.instruments = inst
	}
}

// WithDefaultMarkupBPS overrides the default markup basis points applied when a
// price_list row leaves markup_bps at 0 (defaults to BILLING_DEFAULT_MARKUP_BPS).
func WithDefaultMarkupBPS(bps int) Option {
	return func(c *meterConfig) {
		c.defaultMarkupBPS = bps
	}
}

// WithBudgetEvents attaches a sink and/or ports.Bus for usage.budget.threshold
// and usage.budget.exceeded events.
func WithBudgetEvents(sink ports.BudgetEventSink, bus ports.Bus) Option {
	return func(c *meterConfig) {
		c.budgetSink = sink
		c.budgetBus = bus
	}
}

// WithMail attaches a ports.Mail sender for org-wide per-user soft budget
// threshold alert emails (CR-035).
func WithMail(mail ports.Mail) Option {
	return func(c *meterConfig) {
		c.mail = mail
	}
}

// New constructs a shared in-process Meter over an existing billing Store.
func New(store *storebilling.Store, opts ...Option) (*Meter, error) {
	if store == nil {
		return nil, errors.New("meter: billing store must not be nil")
	}
	envMarkup, err := DefaultMarkupBPSFromEnv()
	if err != nil {
		return nil, err
	}
	defaultSvc := "hugo-cloud"
	if store.Dialect() == storebilling.DialectSQLite {
		defaultSvc = "hugod"
	}
	cfg := meterConfig{
		clock:            ports.RealClock{},
		logger:           slog.New(slog.DiscardHandler),
		serviceName:      defaultSvc,
		defaultMarkupBPS: envMarkup,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if cfg.defaultMarkupBPS < 0 || cfg.defaultMarkupBPS > maxMarkupBPS {
		return nil, fmt.Errorf("%w: defaultMarkupBPS %d out of range [0, %d]", ports.ErrInvalidInput, cfg.defaultMarkupBPS, maxMarkupBPS)
	}

	budgets, err := NewBudgetRepo(
		store,
		WithBudgetClock(cfg.clock),
		WithBudgetLogger(cfg.logger),
		WithBudgetServiceName(cfg.serviceName),
		WithBudgetInstruments(cfg.instruments),
		WithBudgetEventSink(cfg.budgetSink),
		WithBudgetBus(cfg.budgetBus),
	)
	if err != nil {
		return nil, err
	}

	return &Meter{
		store:            store,
		dialect:          store.Dialect(),
		db:               store.DB(),
		budgets:          budgets,
		perUserBudgets:   NewPerUserBudgetStore(store, cfg.clock, cfg.mail, cfg.logger),
		clock:            cfg.clock,
		logger:           cfg.logger,
		serviceName:      cfg.serviceName,
		instruments:      cfg.instruments,
		defaultMarkupBPS: cfg.defaultMarkupBPS,
	}, nil
}

// PerUserBudgets returns the org-wide per-user budget store (CR-035).
func (m *Meter) PerUserBudgets() *PerUserBudgetStore {
	if m == nil {
		return nil
	}
	return m.perUserBudgets
}

// CheckPerUserBudget evaluates the org-wide per-user soft/hard monthly budget
// for userID under hostedBy (CR-035). Returns ErrPerUserBudgetExceeded when
// enabled and userID has crossed hard_budget_cents on hugo_cloud.
func (m *Meter) CheckPerUserBudget(
	ctx context.Context,
	userID string,
	estimatedCloudMicros int64,
	hostedBy ports.HostedBy,
) (PerUserBudgetCheckResult, error) {
	if m == nil || m.perUserBudgets == nil {
		return PerUserBudgetCheckResult{Allowed: true}, nil
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return PerUserBudgetCheckResult{}, err
	}
	return m.perUserBudgets.CheckAndAlert(ctx, acct, userID, estimatedCloudMicros, hostedBy, m.clock.Now().UTC())
}

// Budgets returns the UsageBudgetRepo bound to the same store and clock.
func (m *Meter) Budgets() *BudgetRepo { return m.budgets }

// NormalizeTokens satisfies ports.UsageMeter by delegating to the package-level
// normalizer.
func (m *Meter) NormalizeTokens(in ports.TokenCounts, provider string) ports.TokenCounts {
	return NormalizeTokens(in, provider)
}

// UpsertPrice persists or updates one global price_list rate-card entry.
func (m *Meter) UpsertPrice(ctx context.Context, entry ports.PriceEntry) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := entry.Validate(); err != nil {
		return err
	}
	row := priceRowFromPort(entry, m.clock.Now().UTC())
	return mapGormErr(m.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "model"}},
		UpdateAll: true,
	}).Create(&row).Error)
}

// ListPrices returns all price_list rows ordered deterministically by model.
func (m *Meter) ListPrices(ctx context.Context) ([]ports.PriceEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var rows []PriceListRow
	if err := m.db.WithContext(ctx).Order("model ASC").Find(&rows).Error; err != nil {
		return nil, mapGormErr(err)
	}
	out := make([]ports.PriceEntry, len(rows))
	for i, r := range rows {
		out[i] = r.toPort()
	}
	return out, nil
}

// LookupPrice resolves the enabled price_list row matching skuOrModel at
// timestamp at (effective_from <= at < effective_to).
func (m *Meter) LookupPrice(ctx context.Context, skuOrModel string, at time.Time) (ports.PriceEntry, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := strings.TrimSpace(skuOrModel)
	if key == "" {
		return ports.PriceEntry{}, ports.ErrPriceNotFound
	}
	var row PriceListRow
	err := m.db.WithContext(ctx).Where("model = ?", key).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.PriceEntry{}, ports.ErrPriceNotFound
		}
		return ports.PriceEntry{}, mapGormErr(err)
	}
	pe := row.toPort()
	if !pe.ActiveAt(at) {
		return ports.PriceEntry{}, ports.ErrPriceNotFound
	}
	return pe, nil
}

// EstimateCost computes deterministic per-bucket integer micro-dollar pricing
// for rec against the effective price_list rate card.
func (m *Meter) EstimateCost(ctx context.Context, rec ports.UsageRecord) (ports.CostBreakdown, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := rec.Validate(); err != nil {
		return ports.CostBreakdown{}, err
	}
	at := rec.At
	if at.IsZero() {
		at = m.clock.Now().UTC()
	} else {
		at = at.UTC()
	}
	tokens := NormalizeTokens(rec.Tokens, rec.Provider)
	rec.Tokens = tokens

	// Local and platform_included executions are always $0 without requiring
	// a global price_list entry (e.g. Ollama / local Docker / Playwright).
	if rec.HostedBy == ports.HostedByLocal || rec.HostedBy == ports.HostedByPlatformIncluded {
		return CalculateCost(rec, nil, m.defaultMarkupBPS)
	}

	price, err := m.resolvePrice(ctx, rec, at)
	if err != nil {
		if errors.Is(err, ports.ErrPriceNotFound) {
			if rec.HostedBy == ports.HostedByBYOK || !hasBillableConsumption(rec, tokens) {
				return CalculateCost(rec, nil, m.defaultMarkupBPS)
			}
			return ports.CostBreakdown{}, fmt.Errorf("%w: no active price_list entry for sku=%q model=%q at %s",
				ports.ErrPriceNotFound, rec.SKU, rec.Model, at.Format(time.RFC3339))
		}
		return ports.CostBreakdown{}, err
	}
	return CalculateCost(rec, price, m.defaultMarkupBPS)
}

func (m *Meter) resolvePrice(ctx context.Context, rec ports.UsageRecord, at time.Time) (*ports.PriceEntry, error) {
	keys := candidatePriceKeys(rec)
	if len(keys) == 0 {
		return nil, ports.ErrPriceNotFound
	}
	var rows []PriceListRow
	if err := m.db.WithContext(ctx).Where("model IN ?", keys).Find(&rows).Error; err != nil {
		return nil, mapGormErr(err)
	}
	byModel := make(map[string]ports.PriceEntry, len(rows))
	for _, r := range rows {
		pe := r.toPort()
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

// CheckBudget evaluates whether a prospective call under hostedBy for botID is
// permitted by the tenant's active monthly UsageBudget. Returns
// ports.ErrBudgetExceeded only for hugo_cloud calls when hard_stop_enabled=true;
// byok/local/platform_included calls are never blocked.
func (m *Meter) CheckBudget(
	ctx context.Context,
	botID string,
	estimatedCloudMicros int64,
	hostedBy ports.HostedBy,
) (ports.BudgetCheckResult, error) {
	return m.budgets.Check(ctx, botID, estimatedCloudMicros, hostedBy, m.clock.Now().UTC())
}

// Record normalizes tokens, computes per-bucket costs, inserts one idempotent
// usage_ledger row (deduplicated on (account_id, idempotency_key)), evaluates
// monthly budgets for hugo_cloud rows, logs usage.recorded, and updates OTel
// counters. Record does NOT debit credit_balances (use SettleInference for
// transactional credit settlement).
func (m *Meter) Record(ctx context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	return m.persist(ctx, false, 0, rec)
}

// SettleInference atomically persists one idempotent usage_ledger row and, when
// newly inserted and hosted_by == hugo_cloud, settles credit_balances
// (releasing reservationMicros and debiting billed_cost_micros) inside the same
// SQL transaction. Duplicate calls with the same (account_id, idempotency_key)
// return the existing row with Duplicate=true and NEVER double-debit
// credit_balances. Non-cloud rows (byok, local, platform_included) ALWAYS record
// billed_cost_micros=0 and never touch credit_balances.
func (m *Meter) SettleInference(ctx context.Context, reservationMicros int64, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	if reservationMicros < 0 {
		return ports.UsageLedgerRecord{}, fmt.Errorf("%w: reservationMicros must be >= 0", ports.ErrInvalidInput)
	}
	return m.persist(ctx, true, reservationMicros, rec)
}

func (m *Meter) persist(ctx context.Context, settleCredits bool, reservationMicros int64, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.UsageLedgerRecord{}, err
	}
	if rec.AccountID != "" && trimChar26(rec.AccountID) != acct {
		return ports.UsageLedgerRecord{}, ports.ErrConflict
	}
	if err := rec.Validate(); err != nil {
		return ports.UsageLedgerRecord{}, err
	}

	at := rec.At
	if at.IsZero() {
		at = m.clock.Now().UTC()
	} else {
		at = at.UTC()
	}
	rec.At = at
	rec.AccountID = acct

	if rec.CallKind == "" {
		rec.CallKind = defaultCallKind(rec.Kind)
	}
	if rec.Outcome == "" {
		rec.Outcome = ports.UsageOutcomeOK
	}

	tokens := NormalizeTokens(rec.Tokens, rec.Provider)
	rec.Tokens = tokens

	cost, err := m.EstimateCost(ctx, rec)
	if err != nil {
		return ports.UsageLedgerRecord{}, err
	}

	// Enforce strict plane separation between tenant BYOK and platform-managed inference.
	if _, planeErr := ApplyCredentialSource(&rec); planeErr != nil {
		return ports.UsageLedgerRecord{}, planeErr
	}

	// Defensive enforcement of the cloud vs BYOK/local billing separation invariant.
	if !rec.HostedBy.IsCloudBilled() {
		cost.BilledCostMicros = 0
		cost.MarkupMicros = 0
	}

	qty := resolveQuantity(rec, tokens, cost.UnitKind)
	row := buildLedgerRow(acct, rec, tokens, cost, qty, m.clock.Now().UTC())

	var (
		saved        ports.UsageLedgerRecord
		budgetEvents []ports.BudgetEvent
	)

	err = m.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := setPostgresAccountConfig(ctx, m.dialect, tx, acct); err != nil {
			return err
		}
		inserted, err := m.insertUsageRowTx(ctx, tx, acct, row)
		if err != nil {
			return err
		}
		if !inserted {
			existing, err := m.findByIdempotencyTx(ctx, tx, acct, derefString(row.IdempotencyKey))
			if err != nil {
				return err
			}
			saved = existing.toPort(true)
			return nil
		}

		if settleCredits && rec.HostedBy.IsCloudBilled() {
			if err := m.settleCreditBalanceTx(ctx, tx, acct, reservationMicros, cost.BilledCostMicros); err != nil {
				return err
			}
		}

		if rec.HostedBy.IsCloudBilled() && cost.BilledCostMicros > 0 {
			evts, err := m.budgets.evaluatePostRecordTx(ctx, tx, acct, rec.BotID, at)
			if err != nil {
				return err
			}
			budgetEvents = evts
		}

		saved = row.toPort(false)
		return nil
	})
	if err != nil {
		return ports.UsageLedgerRecord{}, err
	}

	for _, evt := range budgetEvents {
		m.budgets.emitBudgetEvent(ctx, evt)
	}
	if rec.HostedBy.IsCloudBilled() && cost.BilledCostMicros > 0 && strings.TrimSpace(rec.UserID) != "" && m.perUserBudgets != nil {
		_, _ = m.perUserBudgets.EvaluateSoftAlert(ctx, acct, rec.UserID, at)
	}
	m.emitUsageTelemetry(ctx, saved, rec.StorageOp)
	return saved, nil
}

func (m *Meter) insertUsageRowTx(ctx context.Context, tx *gorm.DB, acct string, row UsageLedgerRow) (bool, error) {
	if row.IdempotencyKey != nil && *row.IdempotencyKey != "" {
		res := tx.WithContext(ctx).Clauses(clause.OnConflict{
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
			return false, mapGormErr(res.Error)
		}
		return res.RowsAffected > 0, nil
	}
	if err := tx.WithContext(ctx).Create(&row).Error; err != nil {
		return false, mapGormErr(err)
	}
	return true, nil
}

func (m *Meter) findByIdempotencyTx(ctx context.Context, tx *gorm.DB, acct, key string) (UsageLedgerRow, error) {
	var row UsageLedgerRow
	if err := tx.WithContext(ctx).
		Where("account_id = ? AND idempotency_key = ?", acct, key).
		Take(&row).Error; err != nil {
		return UsageLedgerRow{}, mapGormErr(err)
	}
	return row, nil
}

// settleCreditBalanceTx executes the exact credit_balances settlement inside
// the active meter transaction so usage_ledger insert + balance debit commit
// or roll back atomically without deadlocking single-connection SQLite.
func (m *Meter) settleCreditBalanceTx(ctx context.Context, tx *gorm.DB, acct string, reservedMicros, actualMicros int64) error {
	if reservedMicros < 0 || actualMicros < 0 {
		return ports.ErrInvalidInput
	}
	q := tx.WithContext(ctx).Where("account_id = ?", acct)
	if m.dialect == storebilling.DialectPostgres {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var bal storebilling.CreditBalance
	err := q.Take(&bal).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if reservedMicros > 0 {
			return ports.ErrConflict
		}
		if actualMicros == 0 {
			return nil
		}
		return ports.ErrNotFound
	}
	if err != nil {
		return mapGormErr(err)
	}
	if bal.ReservedMicros < reservedMicros {
		return ports.ErrConflict
	}
	nextBalance := bal.BalanceMicros - actualMicros
	if actualMicros > 0 && nextBalance > bal.BalanceMicros {
		return ports.ErrInvalidInput
	}
	nextReserved := bal.ReservedMicros - reservedMicros
	return mapGormErr(tx.WithContext(ctx).
		Model(&storebilling.CreditBalance{}).
		Where("account_id = ?", acct).
		Updates(map[string]any{
			"balance_micros":  nextBalance,
			"reserved_micros": nextReserved,
			"updated_at":      m.clock.Now().UTC(),
		}).Error)
}

// RunReceipt rolls up all usage_ledger rows for account matching
// (run_id = runID OR root_run_id = runID), split cleanly by hosted_by
// (CloudBilled vs BYOK vs Local vs PlatformIncluded) and by call_kind.
// Cross-tenant reads return an empty receipt (zero rows for that tenant).
func (m *Meter) RunReceipt(ctx context.Context, runID string) (ports.RunUsageReceipt, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.RunUsageReceipt{}, err
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ports.RunUsageReceipt{}, fmt.Errorf("%w: runID is required", ports.ErrInvalidInput)
	}

	var rows []UsageLedgerRow
	if err := m.db.WithContext(ctx).
		Where("account_id = ? AND (run_id = ? OR root_run_id = ?)", acct, runID, runID).
		Order("at ASC, id ASC").
		Find(&rows).Error; err != nil {
		return ports.RunUsageReceipt{}, mapGormErr(err)
	}

	items := make([]ports.UsageLedgerRecord, len(rows))
	for i, r := range rows {
		items[i] = r.toPort(false)
	}
	return BuildRunReceipt(acct, runID, items), nil
}

// Summary aggregates tenant usage_ledger rows matching q grouped by q.GroupBy
// (defaults to model).
func (m *Meter) Summary(ctx context.Context, q ports.UsageQuery) (ports.UsageSummary, error) {
	ctx, acct, err := requireTenant(ctx)
	if err != nil {
		return ports.UsageSummary{}, err
	}
	groupBy := q.GroupBy
	if groupBy == "" {
		groupBy = ports.UsageGroupByModel
	}
	if !groupBy.Valid() {
		return ports.UsageSummary{}, fmt.Errorf("%w: invalid group_by %q", ports.ErrInvalidInput, groupBy)
	}

	tx := m.db.WithContext(ctx).Where("account_id = ?", acct)
	if q.From != nil && !q.From.IsZero() {
		tx = tx.Where("at >= ?", q.From.UTC())
	}
	if q.To != nil && !q.To.IsZero() {
		tx = tx.Where("at < ?", q.To.UTC())
	}
	if q.Kind != "" {
		if !q.Kind.Valid() {
			return ports.UsageSummary{}, fmt.Errorf("%w: invalid kind %q", ports.ErrInvalidInput, q.Kind)
		}
		tx = tx.Where("kind = ?", string(q.Kind))
	}
	if q.CallKind != "" {
		if !q.CallKind.Valid() {
			return ports.UsageSummary{}, fmt.Errorf("%w: invalid call_kind %q", ports.ErrInvalidInput, q.CallKind)
		}
		tx = tx.Where("call_kind = ?", string(q.CallKind))
	}
	if q.HostedBy != "" {
		if !q.HostedBy.Valid() {
			return ports.UsageSummary{}, fmt.Errorf("%w: invalid hosted_by %q", ports.ErrInvalidInput, q.HostedBy)
		}
		tx = tx.Where("hosted_by = ?", string(q.HostedBy))
	}
	if p := strings.TrimSpace(q.Provider); p != "" {
		tx = tx.Where("provider = ?", p)
	}
	if mod := strings.TrimSpace(q.Model); mod != "" {
		tx = tx.Where("model = ?", mod)
	}
	if sku := strings.TrimSpace(q.SKU); sku != "" {
		tx = tx.Where("sku = ?", sku)
	}
	if botID := strings.TrimSpace(q.BotID); botID != "" {
		tx = tx.Where("bot_id = ?", botID)
	}
	if runID := strings.TrimSpace(q.RunID); runID != "" {
		tx = tx.Where("run_id = ?", runID)
	}
	if rootRunID := strings.TrimSpace(q.RootRunID); rootRunID != "" {
		tx = tx.Where("root_run_id = ?", rootRunID)
	}

	var rows []UsageLedgerRow
	if err := tx.Order("at ASC, id ASC").Find(&rows).Error; err != nil {
		return ports.UsageSummary{}, mapGormErr(err)
	}
	records := make([]ports.UsageLedgerRecord, len(rows))
	for i, r := range rows {
		records[i] = r.toPort(false)
	}
	return AggregateSummary(acct, q, groupBy, records), nil
}

// RecordReconciliationDrift records a reconciliation drift measurement (in
// basis points) onto the catalog OTel gauge hugo.billing.recon.drift_bps with
// zero entity IDs.
func (m *Meter) RecordReconciliationDrift(ctx context.Context, kind ports.UsageKind, driftBPS int64) {
	if m.instruments == nil {
		return
	}
	m.instruments.BillingReconDriftBPS.Record(ctx, driftBPS, attribute.String("kind", string(kind)))
}

// emitUsageTelemetry emits one structured slog `usage.recorded` record (with
// all required OBSERVABILITY.md fields and zero prompt/tool-arg/secret/email
// values) plus bounded-cardinality OTel instruments (strictly zero entity IDs).
func (m *Meter) emitUsageTelemetry(ctx context.Context, rec ports.UsageLedgerRecord, storageOp string) {
	outcomeAttr := string(rec.Outcome)
	if rec.Duplicate {
		outcomeAttr = "duplicate"
	}
	credSource := strings.TrimSpace(rec.Tags["credential_source"])
	if credSource == "" {
		credSource = ResolveCredentialSource(rec.HostedBy)
	}

	if m.instruments != nil {
		m.instruments.UsageEvents.Add(
			ctx,
			1,
			attribute.String("kind", string(rec.Kind)),
			attribute.String("call_kind", string(rec.CallKind)),
			attribute.String("hosted_by", string(rec.HostedBy)),
			attribute.String("credential_source", credSource),
			attribute.String("provider", rec.Provider),
			attribute.String("outcome", outcomeAttr),
		)

		// Do not double-count costs, tokens, latency, runtime, or storage bytes
		// when returning a deduplicated replay row.
		if !rec.Duplicate {
			if rec.HostedBy == ports.HostedByHugoCloud && rec.BilledCostMicros > 0 {
				m.instruments.UsageBilledCostMicros.Add(
					ctx,
					rec.BilledCostMicros,
					attribute.String("kind", string(rec.Kind)),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
				)
			}
			if rec.HostedBy == ports.HostedByBYOK && rec.EstimatedProviderCostMicros > 0 {
				m.instruments.UsageEstimatedCostMicros.Add(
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
				m.instruments.UsageTokens.Add(
					ctx,
					n,
					attribute.String("model", rec.Model),
					attribute.String("provider", rec.Provider),
					attribute.String("call_kind", string(rec.CallKind)),
					attribute.String("hosted_by", string(rec.HostedBy)),
					attribute.String("credential_source", credSource),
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
				m.instruments.UsageLatency.Record(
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

			if rec.Seconds > 0 && (rec.Kind == ports.UsageKindComputer || rec.Kind == ports.UsageKindBrowser || rec.Kind == ports.UsageKindRoutine) {
				m.instruments.UsageRuntimeSeconds.Add(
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
				m.instruments.UsageStorageBytes.Add(
					ctx,
					rec.Bytes,
					attribute.String("op", op),
					attribute.String("provider", rec.Provider),
					attribute.String("hosted_by", string(rec.HostedBy)),
				)
			}
		}
	}

	if m.logger != nil {
		var traceID, spanID string
		if sc := trace.SpanContextFromContext(ctx); sc.IsValid() {
			traceID = sc.TraceID().String()
			spanID = sc.SpanID().String()
		}
		attrs := []slog.Attr{
			slog.String("service", m.serviceName),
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
			slog.Int64("billed_cost_micros", rec.BilledCostMicros),
			slog.Int64("estimated_provider_cost_micros", rec.EstimatedProviderCostMicros),
			slog.String("idempotency_key", rec.IdempotencyKey),
		}
		m.logger.LogAttrs(ctx, slog.LevelInfo, "usage.recorded", attrs...)
	}
}

// BuildRunReceipt aggregates ledger items belonging to runID into a structured
// RunUsageReceipt split by hosted_by and call_kind.
func BuildRunReceipt(accountID, runID string, items []ports.UsageLedgerRecord) ports.RunUsageReceipt {
	receipt := ports.RunUsageReceipt{
		AccountID:  accountID,
		RunID:      runID,
		ByCallKind: make(map[ports.CallKind]ports.RunUsageBucket),
		Items:      items,
	}
	if receipt.Items == nil {
		receipt.Items = []ports.UsageLedgerRecord{}
	}

	addToBucket := func(b *ports.RunUsageBucket, item ports.UsageLedgerRecord) {
		b.EventCount++
		b.Tokens.Add(item.Tokens)
		b.Seconds += item.Seconds
		b.Bytes += item.Bytes
		b.ProviderCostMicros += item.ProviderCostMicros
		b.MarkupMicros += item.MarkupMicros
		b.BilledCostMicros += item.BilledCostMicros
		b.EstimatedProviderCostMicros += item.EstimatedProviderCostMicros
	}

	for _, item := range items {
		receipt.TotalEvents++
		receipt.TotalTokens.Add(item.Tokens)
		receipt.TotalBilledMicros += item.BilledCostMicros
		receipt.TotalEstimatedProviderMicros += item.EstimatedProviderCostMicros

		switch item.HostedBy {
		case ports.HostedByHugoCloud:
			addToBucket(&receipt.CloudBilled, item)
		case ports.HostedByBYOK:
			addToBucket(&receipt.BYOK, item)
		case ports.HostedByLocal:
			addToBucket(&receipt.Local, item)
		case ports.HostedByPlatformIncluded:
			addToBucket(&receipt.PlatformIncluded, item)
		}

		ck := item.CallKind
		if ck == "" {
			ck = defaultCallKind(item.Kind)
		}
		bucket := receipt.ByCallKind[ck]
		addToBucket(&bucket, item)
		receipt.ByCallKind[ck] = bucket
	}
	return receipt
}

// AggregateSummary groups usage ledger records by groupBy in deterministic
// sorted GroupKey order.
func AggregateSummary(accountID string, q ports.UsageQuery, groupBy ports.UsageGroupBy, records []ports.UsageLedgerRecord) ports.UsageSummary {
	summary := ports.UsageSummary{
		AccountID: accountID,
		GroupBy:   groupBy,
		From:      q.From,
		To:        q.To,
	}

	groups := make(map[string]*ports.UsageSummaryRow)
	for _, rec := range records {
		key := summaryGroupKey(rec, groupBy)
		row, ok := groups[key]
		if !ok {
			row = &ports.UsageSummaryRow{GroupKey: key}
			groups[key] = row
		}
		row.EventCount++
		row.Tokens.Add(rec.Tokens)
		row.Seconds += rec.Seconds
		row.Bytes += rec.Bytes
		row.Quantity += rec.Quantity
		row.ProviderCostMicros += rec.ProviderCostMicros
		row.MarkupMicros += rec.MarkupMicros
		row.BilledCostMicros += rec.BilledCostMicros
		row.EstimatedProviderCostMicros += rec.EstimatedProviderCostMicros

		summary.TotalEvents++
		summary.TotalTokens.Add(rec.Tokens)
		summary.TotalProviderCostMicros += rec.ProviderCostMicros
		summary.TotalMarkupMicros += rec.MarkupMicros
		summary.TotalBilledCostMicros += rec.BilledCostMicros
		summary.TotalEstimatedProviderCostMicros += rec.EstimatedProviderCostMicros
	}

	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	if q.Limit > 0 && len(keys) > q.Limit {
		keys = keys[:q.Limit]
	}

	summary.Rows = make([]ports.UsageSummaryRow, len(keys))
	for i, k := range keys {
		summary.Rows[i] = *groups[k]
	}
	return summary
}

func summaryGroupKey(rec ports.UsageLedgerRecord, groupBy ports.UsageGroupBy) string {
	switch groupBy {
	case ports.UsageGroupByModel:
		return firstNonEmpty(rec.Model, rec.SKU, "unknown")
	case ports.UsageGroupBySKU:
		return firstNonEmpty(rec.SKU, rec.Model, "unknown")
	case ports.UsageGroupByCallKind:
		return firstNonEmpty(string(rec.CallKind), "unknown")
	case ports.UsageGroupByKind:
		return firstNonEmpty(string(rec.Kind), "unknown")
	case ports.UsageGroupByProvider:
		return firstNonEmpty(rec.Provider, "unknown")
	case ports.UsageGroupByHostedBy:
		return firstNonEmpty(string(rec.HostedBy), "unknown")
	case ports.UsageGroupByBot:
		return firstNonEmpty(rec.BotID, "unassigned")
	case ports.UsageGroupByRun:
		return firstNonEmpty(rec.RootRunID, rec.RunID, "unassigned")
	case ports.UsageGroupByDay:
		return rec.At.UTC().Format("2006-01-02")
	default:
		return firstNonEmpty(rec.Model, rec.SKU, "unknown")
	}
}

func buildLedgerRow(
	acct string,
	rec ports.UsageRecord,
	tokens ports.TokenCounts,
	cost ports.CostBreakdown,
	qty int64,
	now time.Time,
) UsageLedgerRow {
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
	return UsageLedgerRow{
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
		Tags:                        marshalTags(rec.Tags),
	}
}

func defaultCallKind(kind ports.UsageKind) ports.CallKind {
	switch kind {
	case ports.UsageKindRouter:
		return ports.CallKindRouter
	case ports.UsageKindComputer, ports.UsageKindBrowser, ports.UsageKindMCP, ports.UsageKindRoutine, ports.UsageKindStorage:
		return ports.CallKindResource
	default:
		return ports.CallKindTurn
	}
}

func requireTenant(ctx context.Context) (context.Context, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ctx, "", err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ctx, "", err
	}
	return ctx, trimChar26(acct), nil
}

func setPostgresAccountConfig(ctx context.Context, dialect storebilling.Dialect, tx *gorm.DB, acct string) error {
	if dialect != storebilling.DialectPostgres {
		return nil
	}
	return tx.WithContext(ctx).Exec("SELECT set_config('app.account_id', ?, true)", acct).Error
}

func mapGormErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ports.ErrInsufficientBalance) ||
		errors.Is(err, ports.ErrBudgetExceeded) ||
		errors.Is(err, ports.ErrPriceNotFound) {
		return err
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ports.ErrNotFound
	}
	if errors.Is(err, gorm.ErrDuplicatedKey) {
		return ports.ErrConflict
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "23505":
			return ports.ErrConflict
		case "23502", "23514", "22P02":
			return ports.ErrInvalidInput
		}
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "unique constraint failed") || strings.Contains(msg, "duplicate key") {
		return ports.ErrConflict
	}
	if strings.Contains(msg, "check constraint failed") || strings.Contains(msg, "not null constraint failed") {
		return ports.ErrInvalidInput
	}
	return err
}
