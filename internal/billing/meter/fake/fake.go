// Package fake provides deterministic, thread-safe, in-memory fakes for
// ports.UsageMeter, ports.PriceCatalog, and ports.UsageBudgetRepo so downstream
// packages (INFER-PROXY, COMP-*, MEM-UPKEEP, RUN-*, API-BILLING) can test
// metering, costing, idempotency, budgets, and rollups without a database.
package fake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	_ ports.PriceCatalog    = (*MemoryMeter)(nil)
	_ ports.UsageBudgetRepo = (*MemoryBudgetRepo)(nil)
	_ ports.UsageMeter      = (*MemoryMeter)(nil)
)

// PriceFixtureFile matches the JSON schema of fixtures/data/billing/price_list.json.
type PriceFixtureFile struct {
	SchemaVersion   int                `json:"schema_version"`
	RateCardVersion string             `json:"rate_card_version"`
	Entries         []ports.PriceEntry `json:"entries"`
	Prices          []ports.PriceEntry `json:"prices"`
}

// LoadPriceListFile parses a JSON price list fixture file.
func LoadPriceListFile(path string) ([]ports.PriceEntry, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("fake: read price list fixture %q: %w", path, err)
	}
	var doc PriceFixtureFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("fake: parse price list fixture %q: %w", path, err)
	}
	if len(doc.Entries) > 0 {
		return doc.Entries, nil
	}
	return doc.Prices, nil
}

// MemoryMeter is an in-memory implementation of ports.UsageMeter and
// ports.PriceCatalog backed by MemoryBudgetRepo and an optional in-memory
// credit balance ledger (balance_micros / reserved_micros per account).
type MemoryMeter struct {
	mu               sync.RWMutex
	clock            ports.Clock
	defaultMarkupBPS int
	prices           map[string]ports.PriceEntry
	ledger           []ports.UsageLedgerRecord
	idemIndex        map[string]int // accountID + "\x00" + idempotencyKey -> index in ledger
	balances         map[string]*memoryBalance
	budgets          *MemoryBudgetRepo
	budgetEvents     []ports.BudgetEvent
	reconDrift       map[ports.UsageKind][]int64
}

type memoryBalance struct {
	BalanceMicros  int64
	ReservedMicros int64
}

// Option configures a MemoryMeter.
type Option func(*MemoryMeter)

// WithClock overrides the clock used by MemoryMeter and its MemoryBudgetRepo.
func WithClock(clock ports.Clock) Option {
	return func(m *MemoryMeter) {
		if clock != nil {
			m.clock = clock
		}
	}
}

// WithDefaultMarkupBPS sets the default markup basis points applied when a
// PriceEntry has MarkupBPS == 0.
func WithDefaultMarkupBPS(bps int) Option {
	return func(m *MemoryMeter) {
		m.defaultMarkupBPS = bps
	}
}

// WithPrices seeds initial PriceEntry rows into the MemoryMeter catalog.
func WithPrices(entries ...ports.PriceEntry) Option {
	return func(m *MemoryMeter) {
		for _, e := range entries {
			if e.Model != "" {
				m.prices[e.Model] = e
			}
		}
	}
}

// NewMemoryMeter constructs a ready-to-use in-memory UsageMeter.
func NewMemoryMeter(opts ...Option) *MemoryMeter {
	m := &MemoryMeter{
		clock:      ports.RealClock{},
		prices:     make(map[string]ports.PriceEntry),
		idemIndex:  make(map[string]int),
		balances:   make(map[string]*memoryBalance),
		reconDrift: make(map[ports.UsageKind][]int64),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	m.budgets = &MemoryBudgetRepo{meter: m}
	return m
}

// Budgets returns the paired in-memory ports.UsageBudgetRepo.
func (m *MemoryMeter) Budgets() *MemoryBudgetRepo { return m.budgets }

// SetBalance seeds or replaces the in-memory credit balance for accountID
// (used by tests exercising SettleInference without a real DB).
func (m *MemoryMeter) SetBalance(accountID string, balanceMicros, reservedMicros int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.balances[strings.TrimSpace(accountID)] = &memoryBalance{
		BalanceMicros:  balanceMicros,
		ReservedMicros: reservedMicros,
	}
}

// Balance returns the current in-memory (balanceMicros, reservedMicros, exists)
// for accountID.
func (m *MemoryMeter) Balance(accountID string) (int64, int64, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.balances[strings.TrimSpace(accountID)]
	if !ok {
		return 0, 0, false
	}
	return b.BalanceMicros, b.ReservedMicros, true
}

// BudgetEvents returns a copy of all emitted budget events in chronological order.
func (m *MemoryMeter) BudgetEvents() []ports.BudgetEvent {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ports.BudgetEvent, len(m.budgetEvents))
	copy(out, m.budgetEvents)
	return out
}

// Records returns a copy of all recorded ledger rows across all accounts.
func (m *MemoryMeter) Records() []ports.UsageLedgerRecord {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ports.UsageLedgerRecord, len(m.ledger))
	copy(out, m.ledger)
	return out
}

// NormalizeTokens satisfies ports.UsageMeter.
func (m *MemoryMeter) NormalizeTokens(in ports.TokenCounts, provider string) ports.TokenCounts {
	return meter.NormalizeTokens(in, provider)
}

// UpsertPrice satisfies ports.PriceCatalog.
func (m *MemoryMeter) UpsertPrice(_ context.Context, entry ports.PriceEntry) error {
	if err := entry.Validate(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.EffectiveFrom.IsZero() {
		entry.EffectiveFrom = m.clock.Now().UTC()
	}
	if entry.UnitKind == "" {
		entry.UnitKind = ports.UsageUnitToken
	}
	if entry.RateCardVersion == "" {
		entry.RateCardVersion = "v1"
	}
	m.prices[strings.TrimSpace(entry.Model)] = entry
	return nil
}

// ListPrices satisfies ports.PriceCatalog.
func (m *MemoryMeter) ListPrices(_ context.Context) ([]ports.PriceEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]ports.PriceEntry, 0, len(m.prices))
	for _, p := range m.prices {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out, nil
}

// LookupPrice satisfies ports.PriceCatalog.
func (m *MemoryMeter) LookupPrice(_ context.Context, skuOrModel string, at time.Time) (ports.PriceEntry, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.prices[strings.TrimSpace(skuOrModel)]
	if !ok || !p.ActiveAt(at) {
		return ports.PriceEntry{}, ports.ErrPriceNotFound
	}
	return p, nil
}

// EstimateCost satisfies ports.UsageMeter.
func (m *MemoryMeter) EstimateCost(_ context.Context, rec ports.UsageRecord) (ports.CostBreakdown, error) {
	if err := rec.Validate(); err != nil {
		return ports.CostBreakdown{}, err
	}
	at := rec.At
	if at.IsZero() {
		at = m.clock.Now().UTC()
	} else {
		at = at.UTC()
	}
	tokens := meter.NormalizeTokens(rec.Tokens, rec.Provider)
	rec.Tokens = tokens

	if rec.HostedBy == ports.HostedByLocal || rec.HostedBy == ports.HostedByPlatformIncluded {
		return meter.CalculateCost(rec, nil, m.defaultMarkupBPS)
	}

	m.mu.RLock()
	price := m.resolvePriceLocked(rec, at)
	m.mu.RUnlock()
	if price == nil {
		if rec.HostedBy == ports.HostedByBYOK || !hasBillable(rec, tokens) {
			return meter.CalculateCost(rec, nil, m.defaultMarkupBPS)
		}
		return ports.CostBreakdown{}, ports.ErrPriceNotFound
	}
	return meter.CalculateCost(rec, price, m.defaultMarkupBPS)
}

func (m *MemoryMeter) resolvePriceLocked(rec ports.UsageRecord, at time.Time) *ports.PriceEntry {
	var keys []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, k := range keys {
			if k == s {
				return
			}
		}
		keys = append(keys, s)
	}
	add(rec.SKU)
	add(rec.Model)
	if rec.Provider != "" && rec.Model != "" {
		add(rec.Provider + "/" + rec.Model)
	}
	for _, k := range keys {
		if p, ok := m.prices[k]; ok && p.ActiveAt(at) {
			cp := p
			return &cp
		}
	}
	return nil
}

// CheckBudget satisfies ports.UsageMeter.
func (m *MemoryMeter) CheckBudget(ctx context.Context, botID string, estimatedCloudMicros int64, hostedBy ports.HostedBy) (ports.BudgetCheckResult, error) {
	return m.budgets.Check(ctx, botID, estimatedCloudMicros, hostedBy, m.clock.Now().UTC())
}

// Record satisfies ports.UsageMeter.
func (m *MemoryMeter) Record(ctx context.Context, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	return m.persist(ctx, false, 0, rec)
}

// SettleInference satisfies ports.UsageMeter.
func (m *MemoryMeter) SettleInference(ctx context.Context, reservationMicros int64, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	if reservationMicros < 0 {
		return ports.UsageLedgerRecord{}, fmt.Errorf("%w: reservationMicros must be >= 0", ports.ErrInvalidInput)
	}
	return m.persist(ctx, true, reservationMicros, rec)
}

func (m *MemoryMeter) persist(ctx context.Context, settleCredits bool, reservationMicros int64, rec ports.UsageRecord) (ports.UsageLedgerRecord, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.UsageLedgerRecord{}, err
	}
	if rec.AccountID != "" && strings.TrimSpace(rec.AccountID) != acct {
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

	tokens := meter.NormalizeTokens(rec.Tokens, rec.Provider)
	rec.Tokens = tokens

	cost, err := m.EstimateCost(ctx, rec)
	if err != nil {
		return ports.UsageLedgerRecord{}, err
	}
	if !rec.HostedBy.IsCloudBilled() {
		cost.BilledCostMicros = 0
		cost.MarkupMicros = 0
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if rec.IdempotencyKey != "" {
		key := acct + "\x00" + rec.IdempotencyKey
		if idx, ok := m.idemIndex[key]; ok {
			dup := m.ledger[idx]
			dup.Duplicate = true
			return dup, nil
		}
	}

	if settleCredits && rec.HostedBy.IsCloudBilled() {
		bal, ok := m.balances[acct]
		if !ok {
			if reservationMicros > 0 {
				return ports.UsageLedgerRecord{}, ports.ErrConflict
			}
			if cost.BilledCostMicros > 0 {
				return ports.UsageLedgerRecord{}, ports.ErrNotFound
			}
		} else {
			if bal.ReservedMicros < reservationMicros {
				return ports.UsageLedgerRecord{}, ports.ErrConflict
			}
			bal.BalanceMicros -= cost.BilledCostMicros
			bal.ReservedMicros -= reservationMicros
		}
	}

	sku := strings.TrimSpace(rec.SKU)
	if sku == "" {
		sku = cost.SKU
	}
	qty := rec.Quantity
	if qty == 0 {
		switch cost.UnitKind {
		case ports.UsageUnitToken:
			qty = tokens.TotalTokens
		case ports.UsageUnitSecond, ports.UsageUnitMinute:
			qty = rec.Seconds
		case ports.UsageUnitGBEgress, ports.UsageUnitGBMonth:
			qty = rec.Bytes
		case ports.UsageUnitImage:
			qty = int64(rec.ImageCount)
		}
	}

	rateVer := cost.RateCardVersion
	if rateVer == "" {
		rateVer = "v1"
	}
	saved := ports.UsageLedgerRecord{
		ID:                          storebilling.NewULID(m.clock.Now().UTC()),
		AccountID:                   acct,
		At:                          at,
		Kind:                        rec.Kind,
		CallKind:                    rec.CallKind,
		HostedBy:                    rec.HostedBy,
		Provider:                    strings.TrimSpace(rec.Provider),
		Model:                       strings.TrimSpace(rec.Model),
		ModelRef:                    strings.TrimSpace(rec.ModelRef),
		SKU:                         sku,
		UnitKind:                    cost.UnitKind,
		Quantity:                    qty,
		BotID:                       strings.TrimSpace(rec.BotID),
		UserID:                      strings.TrimSpace(rec.UserID),
		ConversationID:              strings.TrimSpace(rec.ConversationID),
		RunID:                       strings.TrimSpace(rec.RunID),
		RootRunID:                   strings.TrimSpace(rec.RootRunID),
		StepIndex:                   rec.StepIndex,
		ToolCallID:                  strings.TrimSpace(rec.ToolCallID),
		SelectionID:                 strings.TrimSpace(rec.SelectionID),
		RoutineRunID:                strings.TrimSpace(rec.RoutineRunID),
		ComputerID:                  strings.TrimSpace(rec.ComputerID),
		BrowserSessionID:            strings.TrimSpace(rec.BrowserSessionID),
		UpstreamID:                  strings.TrimSpace(rec.UpstreamID),
		IdempotencyKey:              strings.TrimSpace(rec.IdempotencyKey),
		Tokens:                      tokens,
		AudioInputSeconds:           rec.AudioInputSeconds,
		AudioOutputSeconds:          rec.AudioOutputSeconds,
		ImageCount:                  rec.ImageCount,
		Seconds:                     rec.Seconds,
		Bytes:                       rec.Bytes,
		LatencyMS:                   rec.LatencyMS,
		Outcome:                     rec.Outcome,
		CostMicros:                  cost.BilledCostMicros,
		ProviderCostMicros:          cost.ProviderCostMicros,
		MarkupMicros:                cost.MarkupMicros,
		BilledCostMicros:            cost.BilledCostMicros,
		EstimatedProviderCostMicros: cost.EstimatedProviderCostMicros,
		RateCardVersion:             rateVer,
		Tags:                        rec.Tags,
	}

	idx := len(m.ledger)
	m.ledger = append(m.ledger, saved)
	if saved.IdempotencyKey != "" {
		m.idemIndex[acct+"\x00"+saved.IdempotencyKey] = idx
	}

	if rec.HostedBy.IsCloudBilled() && saved.BilledCostMicros > 0 {
		m.evaluatePostRecordLocked(acct, saved.BotID, at)
	}
	return saved, nil
}

func (m *MemoryMeter) evaluatePostRecordLocked(acct, botID string, at time.Time) {
	period, start, end := monthWindow(at)
	budgets := m.budgets.resolveLocked(acct, botID)
	for _, b := range budgets {
		spend := m.monthlyCloudSpendLocked(acct, b.BotID, start, end)
		res := evalBudget(b, period, spend, 0)
		if res.ThresholdCrossed && b.LastAlertPeriod != period {
			b.LastAlertPeriod = period
			m.budgets.store[b.ID] = b
			m.budgetEvents = append(m.budgetEvents, ports.BudgetEvent{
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
		if res.Exceeded {
			m.budgetEvents = append(m.budgetEvents, ports.BudgetEvent{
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
}

func (m *MemoryMeter) monthlyCloudSpendLocked(acct, botID string, start, end time.Time) int64 {
	var total int64
	for _, rec := range m.ledger {
		if rec.AccountID != acct || rec.HostedBy != ports.HostedByHugoCloud {
			continue
		}
		if botID != "" && rec.BotID != botID {
			continue
		}
		if !rec.At.Before(start) && rec.At.Before(end) {
			total += rec.BilledCostMicros
		}
	}
	return total
}

// RunReceipt satisfies ports.UsageMeter.
func (m *MemoryMeter) RunReceipt(ctx context.Context, runID string) (ports.RunUsageReceipt, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.RunUsageReceipt{}, err
	}
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return ports.RunUsageReceipt{}, ports.ErrInvalidInput
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var items []ports.UsageLedgerRecord
	for _, rec := range m.ledger {
		if rec.AccountID == acct && (rec.RunID == runID || rec.RootRunID == runID) {
			items = append(items, rec)
		}
	}
	return meter.BuildRunReceipt(acct, runID, items), nil
}

// Summary satisfies ports.UsageMeter.
func (m *MemoryMeter) Summary(ctx context.Context, q ports.UsageQuery) (ports.UsageSummary, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.UsageSummary{}, err
	}
	groupBy := q.GroupBy
	if groupBy == "" {
		groupBy = ports.UsageGroupByModel
	}
	if !groupBy.Valid() {
		return ports.UsageSummary{}, ports.ErrInvalidInput
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var matched []ports.UsageLedgerRecord
	for _, rec := range m.ledger {
		if rec.AccountID != acct {
			continue
		}
		if q.From != nil && !q.From.IsZero() && rec.At.Before(q.From.UTC()) {
			continue
		}
		if q.To != nil && !q.To.IsZero() && !rec.At.Before(q.To.UTC()) {
			continue
		}
		if q.Kind != "" && rec.Kind != q.Kind {
			continue
		}
		if q.CallKind != "" && rec.CallKind != q.CallKind {
			continue
		}
		if q.HostedBy != "" && rec.HostedBy != q.HostedBy {
			continue
		}
		if q.Provider != "" && rec.Provider != strings.TrimSpace(q.Provider) {
			continue
		}
		if q.Model != "" && rec.Model != strings.TrimSpace(q.Model) {
			continue
		}
		if q.SKU != "" && rec.SKU != strings.TrimSpace(q.SKU) {
			continue
		}
		if q.BotID != "" && rec.BotID != strings.TrimSpace(q.BotID) {
			continue
		}
		if q.RunID != "" && rec.RunID != strings.TrimSpace(q.RunID) {
			continue
		}
		if q.RootRunID != "" && rec.RootRunID != strings.TrimSpace(q.RootRunID) {
			continue
		}
		matched = append(matched, rec)
	}
	return meter.AggregateSummary(acct, q, groupBy, matched), nil
}

// RecordReconciliationDrift satisfies ports.UsageMeter.
func (m *MemoryMeter) RecordReconciliationDrift(_ context.Context, kind ports.UsageKind, driftBPS int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.reconDrift[kind] = append(m.reconDrift[kind], driftBPS)
}

// MemoryBudgetRepo implements ports.UsageBudgetRepo in memory.
type MemoryBudgetRepo struct {
	meter *MemoryMeter
	store map[string]ports.UsageBudget
}

func (r *MemoryBudgetRepo) ensureInitLocked() {
	if r.store == nil {
		r.store = make(map[string]ports.UsageBudget)
	}
}

// Get satisfies ports.UsageBudgetRepo.
func (r *MemoryBudgetRepo) Get(ctx context.Context, id string) (ports.UsageBudget, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.UsageBudget{}, err
	}
	r.meter.mu.RLock()
	defer r.meter.mu.RUnlock()
	b, ok := r.store[strings.TrimSpace(id)]
	if !ok || b.AccountID != acct {
		return ports.UsageBudget{}, ports.ErrNotFound
	}
	return b, nil
}

// GetForScope satisfies ports.UsageBudgetRepo.
func (r *MemoryBudgetRepo) GetForScope(ctx context.Context, botID string) (ports.UsageBudget, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.UsageBudget{}, err
	}
	r.meter.mu.RLock()
	defer r.meter.mu.RUnlock()
	for _, b := range r.store {
		if b.AccountID == acct && b.BotID == strings.TrimSpace(botID) {
			return b, nil
		}
	}
	return ports.UsageBudget{}, ports.ErrNotFound
}

// List satisfies ports.UsageBudgetRepo.
func (r *MemoryBudgetRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[ports.UsageBudget], error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.Page[ports.UsageBudget]{}, err
	}
	limit := opts.NormalizeLimit()
	r.meter.mu.RLock()
	defer r.meter.mu.RUnlock()
	var items []ports.UsageBudget
	for _, b := range r.store {
		if b.AccountID != acct {
			continue
		}
		if botFilter, ok := opts.Filter["bot_id"]; ok && b.BotID != strings.TrimSpace(botFilter) {
			continue
		}
		items = append(items, b)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	if len(items) > limit {
		items = items[:limit]
	}
	return ports.Page[ports.UsageBudget]{Items: items}, nil
}

// PutIfVersion satisfies ports.UsageBudgetRepo.
func (r *MemoryBudgetRepo) PutIfVersion(ctx context.Context, budget ports.UsageBudget, baseVersion int64) (ports.UsageBudget, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.UsageBudget{}, err
	}
	if baseVersion < 0 {
		return ports.UsageBudget{}, ports.ErrInvalidInput
	}
	if budget.AlertThresholdPct == 0 {
		budget.AlertThresholdPct = 80
	}
	if err := budget.Validate(); err != nil {
		return ports.UsageBudget{}, err
	}
	if budget.AccountID != "" && strings.TrimSpace(budget.AccountID) != acct {
		return ports.UsageBudget{}, ports.ErrConflict
	}

	r.meter.mu.Lock()
	defer r.meter.mu.Unlock()
	r.ensureInitLocked()

	now := r.meter.clock.Now().UTC()
	botID := strings.TrimSpace(budget.BotID)

	if baseVersion == 0 {
		for _, existing := range r.store {
			if existing.AccountID == acct && existing.BotID == botID {
				return ports.UsageBudget{}, ports.ErrConflict
			}
		}
		id := strings.TrimSpace(budget.ID)
		if id == "" {
			id = storebilling.NewULID(now)
		}
		budget.ID = id
		budget.AccountID = acct
		budget.BotID = botID
		budget.Version = 1
		budget.CreatedAt = now
		budget.UpdatedAt = now
		r.store[id] = budget
		return budget, nil
	}

	var existing *ports.UsageBudget
	for _, b := range r.store {
		if b.AccountID != acct {
			continue
		}
		if (budget.ID != "" && b.ID == strings.TrimSpace(budget.ID)) || (budget.ID == "" && b.BotID == botID) {
			cp := b
			existing = &cp
			break
		}
	}
	if existing == nil || existing.Version != baseVersion {
		return ports.UsageBudget{}, ports.ErrConflict
	}
	existing.MonthlyLimitMicros = budget.MonthlyLimitMicros
	existing.AlertThresholdPct = budget.AlertThresholdPct
	existing.HardStopEnabled = budget.HardStopEnabled
	existing.UpdatedBy = strings.TrimSpace(budget.UpdatedBy)
	existing.UpdatedAt = now
	existing.Version = baseVersion + 1
	r.store[existing.ID] = *existing
	return *existing, nil
}

// Delete satisfies ports.UsageBudgetRepo.
func (r *MemoryBudgetRepo) Delete(ctx context.Context, id string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	r.meter.mu.Lock()
	defer r.meter.mu.Unlock()
	b, ok := r.store[strings.TrimSpace(id)]
	if !ok || b.AccountID != acct {
		return ports.ErrNotFound
	}
	delete(r.store, b.ID)
	return nil
}

// MarkAlertSent satisfies ports.UsageBudgetRepo.
func (r *MemoryBudgetRepo) MarkAlertSent(ctx context.Context, budgetID string, period string) (bool, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return false, err
	}
	r.meter.mu.Lock()
	defer r.meter.mu.Unlock()
	b, ok := r.store[strings.TrimSpace(budgetID)]
	if !ok || b.AccountID != acct {
		return false, nil
	}
	if b.LastAlertPeriod == period {
		return false, nil
	}
	b.LastAlertPeriod = period
	b.UpdatedAt = r.meter.clock.Now().UTC()
	r.store[b.ID] = b
	return true, nil
}

// Check satisfies ports.UsageBudgetRepo.
func (r *MemoryBudgetRepo) Check(ctx context.Context, botID string, additionalCloudMicros int64, hostedBy ports.HostedBy, at time.Time) (ports.BudgetCheckResult, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return ports.BudgetCheckResult{}, err
	}
	if at.IsZero() {
		at = r.meter.clock.Now().UTC()
	}
	period, start, end := monthWindow(at)
	if !hostedBy.IsCloudBilled() {
		return ports.BudgetCheckResult{Allowed: true, Period: period}, nil
	}
	if additionalCloudMicros < 0 {
		additionalCloudMicros = 0
	}

	r.meter.mu.Lock()
	defer r.meter.mu.Unlock()
	budgets := r.resolveLocked(acct, strings.TrimSpace(botID))
	if len(budgets) == 0 {
		return ports.BudgetCheckResult{Allowed: true, Period: period}, nil
	}

	worst := ports.BudgetCheckResult{Allowed: true, Period: period}
	for _, b := range budgets {
		spend := r.meter.monthlyCloudSpendLocked(acct, b.BotID, start, end)
		res := evalBudget(b, period, spend, additionalCloudMicros)
		if !res.Allowed {
			r.meter.budgetEvents = append(r.meter.budgetEvents, ports.BudgetEvent{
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
			return res, ports.ErrBudgetExceeded
		}
		if !worst.HasBudget || res.Exceeded || (res.ThresholdCrossed && !worst.ThresholdCrossed) {
			worst = res
		}
	}
	return worst, nil
}

func (r *MemoryBudgetRepo) resolveLocked(acct, botID string) []ports.UsageBudget {
	var out []ports.UsageBudget
	if botID != "" {
		for _, b := range r.store {
			if b.AccountID == acct && b.BotID == botID {
				out = append(out, b)
				break
			}
		}
	}
	for _, b := range r.store {
		if b.AccountID == acct && b.BotID == "" {
			out = append(out, b)
			break
		}
	}
	return out
}

func requireAccount(ctx context.Context) (string, error) {
	if ctx == nil {
		return "", ports.ErrMissingAccount
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(acct), nil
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

func hasBillable(rec ports.UsageRecord, tokens ports.TokenCounts) bool {
	if tokens.TotalTokens > 0 ||
		tokens.EmbeddingTokens > 0 ||
		rec.AudioInputSeconds > 0 ||
		rec.AudioOutputSeconds > 0 ||
		rec.ImageCount > 0 ||
		rec.Seconds > 0 ||
		rec.Bytes > 0 ||
		rec.Quantity > 0 {
		return true
	}
	if (rec.Kind == ports.UsageKindRoutine || rec.Kind == ports.UsageKindMCP ||
		(rec.Kind == ports.UsageKindRouter && rec.UnitKind == ports.UsageUnitExecution)) &&
		(rec.Outcome == "" || rec.Outcome == ports.UsageOutcomeOK) {
		return true
	}
	return false
}

func monthWindow(at time.Time) (string, time.Time, time.Time) {
	u := at.UTC()
	start := time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	return start.Format("2006-01"), start, end
}

func evalBudget(b ports.UsageBudget, period string, monthlySpend, additionalMicros int64) ports.BudgetCheckResult {
	projected := monthlySpend + additionalMicros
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

// ErrUnsupported is returned when a helper cannot be invoked on a fake.
var ErrUnsupported = errors.New("fake: unsupported")
