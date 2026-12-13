package meter_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/billing/meter/conformance"
	"github.com/hugo-ai/hugo/internal/billing/meter/fake"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	portsengine "github.com/hugo-ai/hugo/pkg/ports/engine"
)

type mutableClock struct {
	mu sync.RWMutex
	t  time.Time
}

func (c *mutableClock) Now() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.t
}

func (c *mutableClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *mutableClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

func (c *mutableClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type recordingBudgetSink struct {
	mu     sync.Mutex
	events []ports.BudgetEvent
}

func (s *recordingBudgetSink) OnBudgetEvent(_ context.Context, evt ports.BudgetEvent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, evt)
	return nil
}

func (s *recordingBudgetSink) Events() []ports.BudgetEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ports.BudgetEvent, len(s.events))
	copy(out, s.events)
	return out
}

func openSQLiteMeter(t *testing.T, opts ...meter.Option) (*storebilling.Store, *meter.Meter) {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "billing-meter.db")
	store, err := storebilling.Open(ctx, storebilling.DialectSQLite, dbPath)
	if err != nil {
		t.Fatalf("storebilling.Open(sqlite): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.MigrateSQLite(ctx); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, store.DB()); err != nil {
		t.Fatalf("ApplySQLiteSchema: %v", err)
	}
	m, err := meter.New(store, opts...)
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}
	return store, m
}

func loadFixturePrices(t *testing.T, ctx context.Context, cat ports.PriceCatalog) {
	t.Helper()
	p := filepath.Join("..", "..", "..", "fixtures", "data", "billing", "price_list.json")
	prices, err := fake.LoadPriceListFile(p)
	if err != nil {
		t.Fatalf("LoadPriceListFile: %v", err)
	}
	for _, entry := range prices {
		if err := cat.UpsertPrice(ctx, entry); err != nil {
			t.Fatalf("UpsertPrice(%s): %v", entry.Model, err)
		}
	}
}

func TestSQLiteMeterConformance(t *testing.T) {
	fixed := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	conformance.RunMeterSuite(t, func(t *testing.T) conformance.Harness {
		store, m := openSQLiteMeter(t, meter.WithClock(&mutableClock{t: fixed}))
		return conformance.Harness{
			Meter:   m,
			Catalog: m,
			Budgets: m.Budgets(),
			SeedBalance: func(t *testing.T, accountID string, balanceMicros, reservedMicros int64) {
				ctx := ports.WithAccount(context.Background(), accountID)
				if err := store.CreditBalances().Put(ctx, storebilling.CreditBalance{
					AccountID:      accountID,
					BalanceMicros:  balanceMicros,
					ReservedMicros: reservedMicros,
					UpdatedAt:      fixed,
				}); err != nil {
					t.Fatalf("seed credit balance: %v", err)
				}
			},
			ReadBalance: func(t *testing.T, accountID string) (int64, int64) {
				ctx := ports.WithAccount(context.Background(), accountID)
				bal, err := store.CreditBalances().Get(ctx, accountID)
				if err != nil {
					t.Fatalf("read credit balance: %v", err)
				}
				return bal.BalanceMicros, bal.ReservedMicros
			},
			Now: func() time.Time { return fixed },
		}
	})
}

// TestAC1_ExpandOnlyMigrationsAndBackwardCompat verifies that expand-only
// migrations 0017_usage_metering_tags.sql and bot/0007_local_usage_tags.sql
// exist, parse cleanly, keep existing DB-BILLING queries intact on populated
// tables, and apply cleanly on SQLite (and Postgres when TEST_DATABASE_URL is set).
func TestAC1_ExpandOnlyMigrationsAndBackwardCompat(t *testing.T) {
	// Verify migration files exist and are idempotent/expand-only.
	pgSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "migrations", "0017_usage_metering_tags.sql"))
	if err != nil {
		t.Fatalf("read 0017_usage_metering_tags.sql: %v", err)
	}
	if !strings.Contains(string(pgSQL), "CREATE TABLE IF NOT EXISTS usage_budgets") {
		t.Fatalf("0017 missing usage_budgets table")
	}
	if !strings.Contains(string(pgSQL), "idx_usage_ledger_account_idempotency") {
		t.Fatalf("0017 missing partial unique idempotency index")
	}
	upSection := strings.Split(string(pgSQL), "-- +goose Down")[0]
	if strings.Contains(strings.ToUpper(upSection), "DROP COLUMN") || strings.Contains(strings.ToUpper(upSection), "DROP TABLE") {
		t.Fatalf("0017 must be strictly expand-only (found DROP in Up)")
	}

	botSQL, err := os.ReadFile(filepath.Join("..", "..", "..", "db", "migrations", "bot", "0007_local_usage_tags.sql"))
	if err != nil {
		t.Fatalf("read bot/0007_local_usage_tags.sql: %v", err)
	}
	if !strings.Contains(string(botSQL), "CREATE TABLE IF NOT EXISTS local_usage_events") {
		t.Fatalf("bot/0007 missing local_usage_events table")
	}

	// Verify existing DB-BILLING UsageLedgerRepo continues reading pre-existing rows
	// after 0017 expand-only columns are added.
	acct := "01ACMEACCT0000000000000010"
	ctx := ports.WithAccount(context.Background(), acct)
	now := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	dbPath := filepath.Join(t.TempDir(), "legacy-billing.db")
	store, err := storebilling.Open(ctx, storebilling.DialectSQLite, dbPath)
	if err != nil {
		t.Fatalf("storebilling.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	if err := store.MigrateSQLite(ctx); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}

	// Insert a legacy DB-BILLING row BEFORE applying 0017 expand-only DDL.
	inTok := int64(500)
	outTok := int64(100)
	modelName := "gpt-5"
	legacyID := storebilling.NewULID(now)
	if err := store.UsageLedger().Put(ctx, storebilling.UsageLedgerEntry{
		ID:           legacyID,
		AccountID:    acct,
		At:           now,
		Kind:         "llm",
		Model:        &modelName,
		InputTokens:  &inTok,
		OutputTokens: &outTok,
		CostMicros:   1234,
	}); err != nil {
		t.Fatalf("legacy Put: %v", err)
	}

	// Apply 0017 expand-only schema twice to verify idempotency with existing rows.
	if err := meter.ApplySQLiteSchema(ctx, store.DB()); err != nil {
		t.Fatalf("first ApplySQLiteSchema: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, store.DB()); err != nil {
		t.Fatalf("second ApplySQLiteSchema: %v", err)
	}

	// Legacy DB-BILLING Get must still return the exact pre-existing row untouched.
	gotLegacy, err := store.UsageLedger().Get(ctx, legacyID)
	if err != nil {
		t.Fatalf("legacy Get after 0017: %v", err)
	}
	if gotLegacy.CostMicros != 1234 {
		t.Fatalf("legacy row mutated: cost_micros=%d want 1234", gotLegacy.CostMicros)
	}

	// Apply real bot migrations (0001..0003 + out-of-order 0007) onto SQLite.
	botDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open bot sqlite: %v", err)
	}
	defer func() { _ = botDB.Close() }()
	botDB.SetMaxOpenConns(1)
	botMigrator, err := migrate.NewBot(botDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := botMigrator.Up(ctx); err != nil {
		t.Fatalf("botMigrator.Up: %v", err)
	}

	// Optional Postgres 17 migration + Meter check when TEST_DATABASE_URL is configured.
	if dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL")); dsn != "" {
		pgStore, err := storebilling.Open(ctx, storebilling.DialectPostgres, dsn)
		if err != nil {
			t.Fatalf("Open(postgres): %v", err)
		}
		defer func() { _ = pgStore.Close() }()
		sqlDB, err := pgStore.DB().DB()
		if err != nil {
			t.Fatalf("pg sql.DB: %v", err)
		}
		pgMig, err := migrate.NewCloud(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewCloud: %v", err)
		}
		if _, err := pgMig.Up(ctx); err != nil {
			t.Fatalf("pgMig.Up: %v", err)
		}
		if _, err := meter.New(pgStore); err != nil {
			t.Fatalf("meter.New on postgres: %v", err)
		}
	}
}

type usageVectorsFixture struct {
	SchemaVersion int `json:"schema_version"`
	Vectors       []struct {
		Name   string            `json:"name"`
		Record ports.UsageRecord `json:"record"`
		Expect struct {
			Tokens                      *ports.TokenCounts `json:"tokens"`
			ProviderCostMicros          int64              `json:"provider_cost_micros"`
			MarkupMicros                int64              `json:"markup_micros"`
			BilledCostMicros            int64              `json:"billed_cost_micros"`
			EstimatedProviderCostMicros int64              `json:"estimated_provider_cost_micros"`
		} `json:"expect"`
	} `json:"vectors"`
	ReconciliationVectors []struct {
		Name                  string          `json:"name"`
		Kind                  ports.UsageKind `json:"kind"`
		LedgerMicros          int64           `json:"ledger_micros"`
		ProviderMicros        int64           `json:"provider_micros"`
		ExpectBPS             int64           `json:"expect_drift_bps"`
		ExpectWithinTolerance bool            `json:"expect_within_tolerance"`
	} `json:"reconciliation_vectors"`
}

// TestAC2_TokenNormalizationAndPerBucketCostingVectors verifies every offline
// fixture vector in fixtures/data/billing/usage_vectors.json against both
// SQLite Meter and MemoryMeter.
func TestAC2_TokenNormalizationAndPerBucketCostingVectors(t *testing.T) {
	vecPath := filepath.Join("..", "..", "..", "fixtures", "data", "billing", "usage_vectors.json")
	raw, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatalf("read usage_vectors.json: %v", err)
	}
	var doc usageVectorsFixture
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse usage_vectors.json: %v", err)
	}
	if len(doc.Vectors) < 10 {
		t.Fatalf("expected >= 10 vectors, got %d", len(doc.Vectors))
	}

	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	_, sqlMeter := openSQLiteMeter(t, meter.WithClock(&mutableClock{t: at}))
	memMeter := fake.NewMemoryMeter(fake.WithClock(&mutableClock{t: at}))
	ctx := ports.WithAccount(context.Background(), "01ACMEACCT0000000000000020")
	loadFixturePrices(t, ctx, sqlMeter)
	loadFixturePrices(t, ctx, memMeter)

	for _, v := range doc.Vectors {
		t.Run(v.Name, func(t *testing.T) {
			norm := meter.NormalizeTokens(v.Record.Tokens, v.Record.Provider)
			// Verify NormalizeTokens is idempotent across every vector.
			normTwice := meter.NormalizeTokens(norm, v.Record.Provider)
			if normTwice != norm {
				t.Fatalf("NormalizeTokens not idempotent: first=%+v second=%+v", norm, normTwice)
			}
			if v.Expect.Tokens != nil && norm != *v.Expect.Tokens {
				t.Fatalf("normalized tokens mismatch:\n got: %+v\nwant: %+v", norm, *v.Expect.Tokens)
			}

			rec := v.Record
			if rec.At.IsZero() {
				rec.At = at
			}

			for implName, impl := range map[string]ports.UsageMeter{"sqlite": sqlMeter, "fake": memMeter} {
				cb, err := impl.EstimateCost(ctx, rec)
				if err != nil {
					t.Fatalf("[%s] EstimateCost: %v", implName, err)
				}
				if cb.ProviderCostMicros != v.Expect.ProviderCostMicros ||
					cb.MarkupMicros != v.Expect.MarkupMicros ||
					cb.BilledCostMicros != v.Expect.BilledCostMicros ||
					cb.EstimatedProviderCostMicros != v.Expect.EstimatedProviderCostMicros {
					t.Fatalf("[%s] cost mismatch:\n got: prov=%d markup=%d billed=%d est=%d\nwant: prov=%d markup=%d billed=%d est=%d",
						implName,
						cb.ProviderCostMicros, cb.MarkupMicros, cb.BilledCostMicros, cb.EstimatedProviderCostMicros,
						v.Expect.ProviderCostMicros, v.Expect.MarkupMicros, v.Expect.BilledCostMicros, v.Expect.EstimatedProviderCostMicros)
				}
			}
		})
	}

	if len(doc.ReconciliationVectors) < 2 {
		t.Fatalf("expected >= 2 reconciliation vectors, got %d", len(doc.ReconciliationVectors))
	}
	for _, dv := range doc.ReconciliationVectors {
		got := meter.ReconciliationDriftBPS(dv.LedgerMicros, dv.ProviderMicros)
		if got != dv.ExpectBPS {
			t.Fatalf("drift vector %s: got %d bps want %d bps", dv.Name, got, dv.ExpectBPS)
		}
		if (got <= 100) != dv.ExpectWithinTolerance {
			t.Fatalf("drift vector %s tolerance mismatch: bps=%d want within=%v", dv.Name, got, dv.ExpectWithinTolerance)
		}
	}

	// Verify missing active price on hugo_cloud returns ErrPriceNotFound.
	_, err = sqlMeter.EstimateCost(ctx, ports.UsageRecord{
		At:       at,
		Kind:     ports.UsageKindLLM,
		CallKind: ports.CallKindTurn,
		HostedBy: ports.HostedByHugoCloud,
		Provider: "openai",
		Model:    "nonexistent-model-xyz",
		Tokens:   ports.TokenCounts{InputTokens: 1000, OutputTokens: 500},
	})
	if !errors.Is(err, ports.ErrPriceNotFound) {
		t.Fatalf("expected ErrPriceNotFound for unknown cloud SKU, got %v", err)
	}
}

// TestAC3_ConcurrentIdempotencyAndAtomicSettlement verifies concurrent duplicate
// writes share one usage_ledger row and debit credit_balances at most once, and
// failed credit settlement rolls back usage_ledger atomically.
func TestAC3_ConcurrentIdempotencyAndAtomicSettlement(t *testing.T) {
	at := time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	store, m := openSQLiteMeter(t, meter.WithClock(&mutableClock{t: at}))
	acct := "01ACMEACCT0000000000000030"
	ctx := ports.WithAccount(context.Background(), acct)
	loadFixturePrices(t, ctx, m)

	if err := store.CreditBalances().Put(ctx, storebilling.CreditBalance{
		AccountID:      acct,
		BalanceMicros:  5_000_000,
		ReservedMicros: 200_000,
		UpdatedAt:      at,
	}); err != nil {
		t.Fatalf("seed balance: %v", err)
	}

	idemKey := meter.InferenceIdempotencyKey("req-concurrent-1")
	rec := ports.UsageRecord{
		IdempotencyKey: idemKey,
		At:             at,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "openai",
		Model:          "gpt-5",
		RunID:          "run-conc",
		RootRunID:      "run-conc",
		Tokens:         ports.TokenCounts{InputTokens: 20_000, OutputTokens: 5_000},
	}

	const workers = 8
	var wg sync.WaitGroup
	results := make([]ports.UsageLedgerRecord, workers)
	errs := make([]error, workers)
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = m.SettleInference(ctx, 200_000, rec)
		}(i)
	}
	wg.Wait()

	var nonDupCount int
	var firstID string
	var billed int64
	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d failed: %v", i, errs[i])
		}
		if firstID == "" {
			firstID = results[i].ID
			billed = results[i].BilledCostMicros
		} else if results[i].ID != firstID {
			t.Fatalf("worker %d got mismatched row id %s vs %s", i, results[i].ID, firstID)
		}
		if !results[i].Duplicate {
			nonDupCount++
		}
	}
	if nonDupCount != 1 {
		t.Fatalf("expected exactly 1 non-duplicate winner among %d concurrent workers, got %d", workers, nonDupCount)
	}

	bal, err := store.CreditBalances().Get(ctx, acct)
	if err != nil {
		t.Fatalf("Get balance: %v", err)
	}
	if bal.BalanceMicros != 5_000_000-billed || bal.ReservedMicros != 0 {
		t.Fatalf("balance debited more than once: bal=%d res=%d billed=%d", bal.BalanceMicros, bal.ReservedMicros, billed)
	}

	// Verify atomicity: if reserved_micros < reservationMicros, SettleInference returns
	// ErrConflict and rolls back the usage_ledger insert.
	_, err = m.SettleInference(ctx, 50_000, ports.UsageRecord{
		IdempotencyKey: meter.InferenceIdempotencyKey("req-rollback-1"),
		At:             at,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "openai",
		Model:          "gpt-5",
		RunID:          "run-rollback",
		RootRunID:      "run-rollback",
		Tokens:         ports.TokenCounts{InputTokens: 1_000, OutputTokens: 500},
	})
	if !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("expected ErrConflict when reserved_micros < reservation, got %v", err)
	}
	receipt, err := m.RunReceipt(ctx, "run-rollback")
	if err != nil {
		t.Fatalf("RunReceipt rollback: %v", err)
	}
	if receipt.TotalEvents != 0 {
		t.Fatalf("rollback failed: usage_ledger still persisted %d rows after settle error", receipt.TotalEvents)
	}
}

// TestAC4_MonthlyBudgetsOncePerMonthHardStopAndRollups verifies monthly
// threshold alerting (at most once per YYYY-MM, reset on next month), hard stop
// returning ErrBudgetExceeded on hugo_cloud while never blocking byok/local,
// RunReceipt run-tree aggregation, and grouped Summary queries.
func TestAC4_MonthlyBudgetsOncePerMonthHardStopAndRollups(t *testing.T) {
	clk := &mutableClock{t: time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)}
	sink := &recordingBudgetSink{}
	_, m := openSQLiteMeter(t,
		meter.WithClock(clk),
		meter.WithBudgetEvents(sink, nil),
	)
	acct := "01ACMEACCT0000000000000040"
	ctx := ports.WithAccount(context.Background(), acct)
	loadFixturePrices(t, ctx, m)

	// Set a $0.095 (95,000 micros) monthly budget with 80% threshold (76,000) and hard stop.
	budget, err := m.Budgets().PutIfVersion(ctx, ports.UsageBudget{
		BotID:              "bot-atlas",
		MonthlyLimitMicros: 95_000,
		AlertThresholdPct:  80,
		HardStopEnabled:    true,
		UpdatedBy:          "owner@acme.test",
	}, 0)
	if err != nil {
		t.Fatalf("create budget: %v", err)
	}
	if budget.Version != 1 {
		t.Fatalf("expected version 1, got %d", budget.Version)
	}

	// Each gpt-5 call with 10,000 input + 2,000 output:
	// input: 25,000 + output: 20,000 = 45,000 prov + 10% markup (4,500) = 49,500 micros billed.
	makeCall := func(key string, hosted ports.HostedBy, callKind ports.CallKind, runID, rootID string) ports.UsageLedgerRecord {
		rec, err := m.Record(ctx, ports.UsageRecord{
			IdempotencyKey: key,
			At:             clk.Now(),
			Kind:           ports.UsageKindLLM,
			CallKind:       callKind,
			HostedBy:       hosted,
			Provider:       "openai",
			Model:          "gpt-5",
			BotID:          "bot-atlas",
			RunID:          runID,
			RootRunID:      rootID,
			Tokens:         ports.TokenCounts{InputTokens: 10_000, OutputTokens: 2_000},
		})
		if err != nil {
			t.Fatalf("Record(%s): %v", key, err)
		}
		return rec
	}

	// 1st cloud call: 49,500 micros (< 76,000 threshold -> 0 budget events).
	first := makeCall("b-1", ports.HostedByHugoCloud, ports.CallKindTurn, "run-tree", "run-tree")
	if first.BilledCostMicros != 49_500 {
		t.Fatalf("expected 49500 billed micros, got %d", first.BilledCostMicros)
	}
	if len(sink.Events()) != 0 {
		t.Fatalf("expected 0 budget events below 80%% threshold, got %d", len(sink.Events()))
	}

	// 2nd cloud call (subagent): +49,500 -> total 99,000 micros (crosses BOTH 80% threshold AND 100% cap).
	makeCall("b-2", ports.HostedByHugoCloud, ports.CallKindSubagent, "run-child-1", "run-tree")
	evts := sink.Events()
	var thresholdCount, exceededCount int
	for _, e := range evts {
		switch e.Kind {
		case ports.BudgetEventThreshold:
			thresholdCount++
		case ports.BudgetEventExceeded:
			exceededCount++
		}
	}
	if thresholdCount != 1 || exceededCount != 1 {
		t.Fatalf("expected 1 threshold + 1 exceeded event, got threshold=%d exceeded=%d", thresholdCount, exceededCount)
	}

	// 3rd cloud call in same month (2026-12): threshold alert MUST NOT fire a second time!
	makeCall("b-3", ports.HostedByHugoCloud, ports.CallKindUpkeep, "run-child-2", "run-tree")
	thresholdCount = 0
	for _, e := range sink.Events() {
		if e.Kind == ports.BudgetEventThreshold && e.Period == "2026-12" {
			thresholdCount++
		}
	}
	if thresholdCount != 1 {
		t.Fatalf("threshold alert fired %d times in 2026-12, want at most 1", thresholdCount)
	}

	// CheckBudget for hugo_cloud MUST reject with ErrBudgetExceeded.
	checkRes, err := m.CheckBudget(ctx, "bot-atlas", 1_000, ports.HostedByHugoCloud)
	if !errors.Is(err, ports.ErrBudgetExceeded) || checkRes.Allowed || !checkRes.HardStop {
		t.Fatalf("expected ErrBudgetExceeded on hugo_cloud, got res=%+v err=%v", checkRes, err)
	}

	// CheckBudget for BYOK, local, and platform_included MUST still succeed!
	for _, nonCloud := range []ports.HostedBy{ports.HostedByBYOK, ports.HostedByLocal, ports.HostedByPlatformIncluded} {
		res, err := m.CheckBudget(ctx, "bot-atlas", 999_999, nonCloud)
		if err != nil || !res.Allowed {
			t.Fatalf("hosted_by=%s must NEVER be blocked by cloud budget: res=%+v err=%v", nonCloud, res, err)
		}
	}

	// Add a BYOK call into the same run tree and verify RunReceipt separation.
	makeCall("b-byok", ports.HostedByBYOK, ports.CallKindAutoReview, "run-child-3", "run-tree")
	receipt, err := m.RunReceipt(ctx, "run-tree")
	if err != nil {
		t.Fatalf("RunReceipt: %v", err)
	}
	if receipt.TotalEvents != 4 {
		t.Fatalf("expected 4 events in run-tree, got %d", receipt.TotalEvents)
	}
	if receipt.CloudBilled.BilledCostMicros != 3*49_500 {
		t.Fatalf("cloud billed mismatch: got %d want %d", receipt.CloudBilled.BilledCostMicros, 3*49_500)
	}
	if receipt.BYOK.BilledCostMicros != 0 || receipt.BYOK.EstimatedProviderCostMicros != 45_000 {
		t.Fatalf("byok bucket mismatch: %+v", receipt.BYOK)
	}

	// Advance clock into next calendar month (2027-01): spend resets to 0, CheckBudget allows cloud again!
	clk.Set(time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC))
	resNextMonth, err := m.CheckBudget(ctx, "bot-atlas", 50_000, ports.HostedByHugoCloud)
	if err != nil || !resNextMonth.Allowed || resNextMonth.Period != "2027-01" {
		t.Fatalf("expected fresh month 2027-01 to allow cloud spend, got res=%+v err=%v", resNextMonth, err)
	}

	// Two calls in 2027-01 cross threshold once for 2027-01.
	makeCall("b-jan-1", ports.HostedByHugoCloud, ports.CallKindTurn, "run-jan", "run-jan")
	makeCall("b-jan-2", ports.HostedByHugoCloud, ports.CallKindTurn, "run-jan", "run-jan")
	var janThresholds int
	for _, e := range sink.Events() {
		if e.Kind == ports.BudgetEventThreshold && e.Period == "2027-01" {
			janThresholds++
		}
	}
	if janThresholds != 1 {
		t.Fatalf("expected 1 threshold event in 2027-01, got %d", janThresholds)
	}

	// Summary grouped by day should report 2 distinct days (2026-12-10 and 2027-01-02).
	sum, err := m.Summary(ctx, ports.UsageQuery{GroupBy: ports.UsageGroupByDay})
	if err != nil {
		t.Fatalf("Summary by day: %v", err)
	}
	if len(sum.Rows) != 2 || sum.Rows[0].GroupKey != "2026-12-10" || sum.Rows[1].GroupKey != "2027-01-02" {
		t.Fatalf("unexpected summary by day: %+v", sum.Rows)
	}
}

type stubDriver struct {
	kind     ports.Kind
	desc     ports.EngineDescriptor
	lastMeta map[string]string
	msg      *ports.Message
	err      error
	delay    time.Duration
	clk      *mutableClock
}

func (d *stubDriver) Kind() ports.Kind                 { return d.kind }
func (d *stubDriver) Describe() ports.EngineDescriptor { return d.desc }
func (d *stubDriver) Models(context.Context) ([]ports.ModelInfo, error) {
	return nil, nil
}
func (d *stubDriver) Stream(_ context.Context, req ports.TurnRequest, _ chan<- ports.Delta) (*ports.Message, error) {
	d.lastMeta = make(map[string]string, len(req.Metadata))
	for k, v := range req.Metadata {
		d.lastMeta[k] = v
	}
	if d.clk != nil && d.delay > 0 {
		d.clk.Advance(d.delay)
	}
	return d.msg, d.err
}

// TestAC5_EngineWrapperAndLocalUsageStore verifies WrapEngine header propagation,
// automatic call_kind resolution, KindHugo non-double-billing, BYOK/local
// recording into bot/0007_local_usage_tags.sql, and ListUnsynced/MarkSynced.
func TestAC5_EngineWrapperAndLocalUsageStore(t *testing.T) {
	clk := &mutableClock{t: time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)}
	acct := "01ACMEACCT0000000000000050"
	ctx := ports.WithAccount(context.Background(), acct)

	// Migrate real bot SQLite schema including bot/0007_local_usage_tags.sql.
	botDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open bot sqlite: %v", err)
	}
	defer func() { _ = botDB.Close() }()
	botDB.SetMaxOpenConns(1)
	botMig, err := migrate.NewBot(botDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		t.Fatalf("botMig.Up: %v", err)
	}

	priceCatalog := fake.NewMemoryMeter(fake.WithClock(clk))
	loadFixturePrices(t, ctx, priceCatalog)

	localStore, err := meter.NewLocalUsageStore(
		botDB,
		meter.WithLocalClock(clk),
		meter.WithLocalPriceCatalog(priceCatalog),
	)
	if err != nil {
		t.Fatalf("NewLocalUsageStore: %v", err)
	}

	// 1. KindHugo driver: propagates X-Hugo-* headers and does NOT record locally by default.
	cloudStub := &stubDriver{
		kind: ports.KindHugo,
		desc: ports.EngineDescriptor{ID: "hugo-cloud", Kind: ports.KindHugo},
		msg: &ports.Message{
			Model: "gpt-5",
			Usage: ports.TokenUsage{InputTokens: 1000, OutputTokens: 200, TotalTokens: 1200},
		},
	}
	wrappedCloud := meter.WrapEngine(cloudStub, meter.AsUsageRecorder(localStore), meter.WithWrapClock(clk), meter.WithWrapDeviceID("dev-mac-1"))
	cloudCtx := meter.WithUsageContext(ctx, ports.CallKindUpkeep, "run-root-99", func(uc *meter.UsageContext) {
		uc.RunID = "run-upkeep-1"
		uc.BotID = "bot-atlas"
		uc.SelectionID = "sel-123"
	})
	if _, err := wrappedCloud.Stream(cloudCtx, ports.TurnRequest{Model: "gpt-5"}, nil); err != nil {
		t.Fatalf("cloud Stream: %v", err)
	}
	if cloudStub.lastMeta[ports.HeaderUsageCallKind] != string(ports.CallKindUpkeep) ||
		cloudStub.lastMeta[ports.HeaderUsageRootRun] != "run-root-99" ||
		cloudStub.lastMeta[ports.HeaderUsageRun] != "run-upkeep-1" ||
		cloudStub.lastMeta[ports.HeaderUsageBot] != "bot-atlas" ||
		cloudStub.lastMeta[ports.HeaderUsageSelection] != "sel-123" {
		t.Fatalf("X-Hugo-* headers not propagated cleanly: %+v", cloudStub.lastMeta)
	}
	unsynced, err := localStore.ListUnsynced(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnsynced after cloud call: %v", err)
	}
	if len(unsynced) != 0 {
		t.Fatalf("KindHugo call must not double-record locally, got %d rows", len(unsynced))
	}

	// 2. KindAPI (BYOK) driver: records locally with hosted_by=byok, billed=0, estimated>0.
	byokStub := &stubDriver{
		kind:  ports.KindAPI,
		desc:  ports.EngineDescriptor{ID: "anthropic", Kind: ports.KindAPI},
		clk:   clk,
		delay: 250 * time.Millisecond,
		msg: &ports.Message{
			Model: "claude-sonnet-4-6",
			Usage: ports.TokenUsage{InputTokens: 10_000, CacheReadTokens: 20_000, OutputTokens: 1_000},
		},
	}
	wrappedBYOK := meter.WrapEngine(byokStub, meter.AsUsageRecorder(localStore), meter.WithWrapClock(clk), meter.WithWrapDeviceID("dev-mac-1"))
	step0 := 0
	byokCtx := meter.WithUsageAttribution(ctx, meter.UsageContext{
		ParentRunID: "run-root-99", // should auto-infer CallKindSubagent
		RunID:       "run-sub-1",
		BotID:       "bot-atlas",
		StepIndex:   &step0,
	})
	if _, err := wrappedBYOK.Stream(byokCtx, ports.TurnRequest{Model: "claude-sonnet-4-6"}, nil); err != nil {
		t.Fatalf("byok Stream: %v", err)
	}

	// 3. KindCompat (local Ollama) driver with rate-limit error records outcome=rate_limited.
	localStub := &stubDriver{
		kind:  ports.KindCompat,
		desc:  ports.EngineDescriptor{ID: "ollama", Kind: ports.KindCompat},
		clk:   clk,
		delay: 45 * time.Millisecond,
		err:   portsengine.ErrRateLimited,
	}
	wrappedLocal := meter.WrapEngine(localStub, meter.AsUsageRecorder(localStore), meter.WithWrapClock(clk), meter.WithWrapDeviceID("dev-mac-1"))
	localCtx := meter.WithUsageAttribution(ctx, meter.UsageContext{
		ModelRole: "approval", // should auto-infer CallKindAutoReview
		RunID:     "run-local-err",
		BotID:     "bot-atlas",
	})
	if _, err := wrappedLocal.Stream(localCtx, ports.TurnRequest{Model: "llama3.3"}, nil); !errors.Is(err, portsengine.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited passthrough, got %v", err)
	}

	unsynced, err = localStore.ListUnsynced(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnsynced: %v", err)
	}
	if len(unsynced) != 2 {
		t.Fatalf("expected 2 local_usage_events rows, got %d", len(unsynced))
	}

	rowBYOK := unsynced[0]
	if rowBYOK.HostedBy != ports.HostedByBYOK ||
		rowBYOK.CallKind != ports.CallKindSubagent ||
		rowBYOK.RootRunID != "run-root-99" ||
		rowBYOK.BilledCostMicros != 0 ||
		rowBYOK.EstimatedProviderCostMicros <= 0 ||
		rowBYOK.LatencyMS != 250 ||
		rowBYOK.IdempotencyKey != "local:dev-mac-1:run-sub-1:0:subagent" {
		t.Fatalf("unexpected BYOK local_usage_events row: %+v", rowBYOK)
	}

	rowLocal := unsynced[1]
	if rowLocal.HostedBy != ports.HostedByLocal ||
		rowLocal.CallKind != ports.CallKindAutoReview ||
		rowLocal.Outcome != ports.UsageOutcomeRateLimited ||
		rowLocal.BilledCostMicros != 0 ||
		rowLocal.EstimatedProviderCostMicros != 0 ||
		rowLocal.LatencyMS != 45 {
		t.Fatalf("unexpected local error row: %+v", rowLocal)
	}

	// MarkSynced drains outbox cleanly.
	if err := localStore.MarkSynced(ctx, []string{rowBYOK.ID, rowLocal.ID}); err != nil {
		t.Fatalf("MarkSynced: %v", err)
	}
	remaining, err := localStore.ListUnsynced(ctx, 10)
	if err != nil {
		t.Fatalf("ListUnsynced after MarkSynced: %v", err)
	}
	if len(remaining) != 0 {
		t.Fatalf("expected 0 unsynced rows after MarkSynced, got %d", len(remaining))
	}

	// Reject hosted_by=hugo_cloud writes into LocalUsageStore.
	if _, err := localStore.RecordLocal(ctx, ports.UsageRecord{
		Kind:     ports.UsageKindLLM,
		CallKind: ports.CallKindTurn,
		HostedBy: ports.HostedByHugoCloud,
		Provider: "openai",
		Model:    "gpt-5",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for hugo_cloud in LocalUsageStore, got %v", err)
	}
}

// TestAC6_StructuredSlogAndOTelNoEntityIDs verifies every required field of
// slog `usage.recorded`, secret/prompt tag redaction, and all 9 CR-012 OTel
// instruments with zero entity IDs in metric attributes.
func TestAC6_StructuredSlogAndOTelNoEntityIDs(t *testing.T) {
	at := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	// Wire in-memory OTel MeterProvider + TracerProvider + JSON slog buffer.
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	inst, err := telemetry.NewInstruments(mp.Meter("hugo.test"))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	tp := sdktrace.NewTracerProvider()
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	_, m := openSQLiteMeter(t,
		meter.WithClock(&mutableClock{t: at}),
		meter.WithLogger(log),
		meter.WithServiceName("hugo-cloud"),
		meter.WithInstruments(inst),
	)

	acct := "01ACMEACCT0000000000000060"
	ctx := ports.WithAccount(context.Background(), acct)
	loadFixturePrices(t, ctx, m)

	// Configure a tight budget so hugo.billing.budget.events is also exercised.
	if _, err := m.Budgets().PutIfVersion(ctx, ports.UsageBudget{
		MonthlyLimitMicros: 10_000,
		AlertThresholdPct:  80,
		HardStopEnabled:    true,
	}, 0); err != nil {
		t.Fatalf("seed budget: %v", err)
	}

	spanCtx, span := tp.Tracer("hugo.test").Start(ctx, "usage.test")
	defer span.End()

	// 1. Cloud LLM call (triggers usage.events, usage.billed_cost_micros, usage.tokens, usage.latency, billing.budget.events).
	recLLM, err := m.Record(spanCtx, ports.UsageRecord{
		IdempotencyKey: "inf:01ACMEACCT0000000000000060:req-otel-1",
		At:             at,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "openai",
		Model:          "gpt-5",
		ModelRef:       "cloud:openai/gpt-5",
		BotID:          "bot-atlas",
		UserID:         "user-owner",
		ConversationID: "conv-123",
		RunID:          "run-123",
		RootRunID:      "run-root-123",
		Tokens: ports.TokenCounts{
			InputTokens:     10_000,
			CacheReadTokens: 4_000,
			OutputTokens:    1_000,
			ReasoningTokens: 200,
			TotalTokens:     11_200,
		},
		LatencyMS: 410,
		Tags: map[string]string{
			"env":            "prod",
			"prompt":         "TOP SECRET PROMPT CONTENT",
			"api_key":        "sk-live-secret-123",
			"user_email":     "owner@acme.test",
			"safe_dimension": "tier-a",
		},
	})
	if err != nil {
		t.Fatalf("Record LLM: %v", err)
	}
	if _, leaked := recLLM.Tags["prompt"]; leaked {
		t.Fatalf("prompt tag was not stripped")
	}
	if _, leaked := recLLM.Tags["api_key"]; leaked {
		t.Fatalf("api_key tag was not stripped")
	}
	if _, leaked := recLLM.Tags["user_email"]; leaked {
		t.Fatalf("user_email tag was not stripped")
	}
	if recLLM.Tags["env"] != "prod" || recLLM.Tags["safe_dimension"] != "tier-a" {
		t.Fatalf("safe tags missing: %+v", recLLM.Tags)
	}

	// 2. BYOK LLM call (triggers usage.estimated_cost_micros).
	if _, err := m.Record(spanCtx, ports.UsageRecord{
		IdempotencyKey: "local:dev1:run-byok:0:turn",
		At:             at,
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByBYOK,
		Provider:       "anthropic",
		Model:          "claude-sonnet-4-6",
		Tokens:         ports.TokenCounts{UncachedInputTokens: 10_000, OutputTokens: 2_000},
		LatencyMS:      215,
	}); err != nil {
		t.Fatalf("Record BYOK: %v", err)
	}

	// 3. Cloud compute call (triggers usage.runtime_seconds).
	if _, err := m.Record(spanCtx, ports.UsageRecord{
		IdempotencyKey: "comp:fly:m1:1700000000",
		At:             at,
		Kind:           ports.UsageKindComputer,
		CallKind:       ports.CallKindResource,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "fly",
		SKU:            "compute:fly:standard",
		Seconds:        60,
	}); err != nil {
		t.Fatalf("Record compute: %v", err)
	}

	// 4. Cloud storage call (triggers usage.storage_bytes).
	if _, err := m.Record(spanCtx, ports.UsageRecord{
		IdempotencyKey: "stor:acct:obj-1:egress",
		At:             at,
		Kind:           ports.UsageKindStorage,
		CallKind:       ports.CallKindResource,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "gcs",
		SKU:            "storage:gcs:egress",
		Bytes:          1_073_741_824,
		StorageOp:      "egress",
	}); err != nil {
		t.Fatalf("Record storage: %v", err)
	}

	// 5. Reconciliation drift gauge.
	m.RecordReconciliationDrift(spanCtx, ports.UsageKindLLM, 12)

	// Verify structured slog JSON line for the first `usage.recorded` event.
	rawLogs := logBuf.String()
	if strings.Contains(rawLogs, "TOP SECRET PROMPT CONTENT") || strings.Contains(rawLogs, "sk-live-secret-123") || strings.Contains(rawLogs, "owner@acme.test") {
		t.Fatalf("sensitive prompt/secret/email leaked into slog output: %s", rawLogs)
	}
	var firstUsageLog map[string]any
	for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("parse slog json line: %v", err)
		}
		if entry["msg"] == "usage.recorded" && entry["idempotency_key"] == "inf:01ACMEACCT0000000000000060:req-otel-1" {
			firstUsageLog = entry
			break
		}
	}
	if firstUsageLog == nil {
		t.Fatalf("missing usage.recorded slog entry; logs:\n%s", rawLogs)
	}
	requiredFields := []string{
		"service", "version", "commit", "trace_id", "span_id",
		"account_id", "bot_id", "conversation_id", "run_id", "root_run_id", "user_id",
		"kind", "call_kind", "provider", "model", "model_ref", "sku", "hosted_by",
		"input_tokens", "uncached_input_tokens", "cache_read_tokens", "cache_write_tokens",
		"output_tokens", "reasoning_tokens", "total_tokens",
		"unit_kind", "quantity", "latency_ms", "outcome",
		"provider_cost_micros", "billed_cost_micros", "estimated_provider_cost_micros",
		"idempotency_key",
	}
	for _, field := range requiredFields {
		if _, ok := firstUsageLog[field]; !ok {
			t.Fatalf("usage.recorded slog missing required field %q: %+v", field, firstUsageLog)
		}
	}
	if firstUsageLog["trace_id"] != span.SpanContext().TraceID().String() {
		t.Fatalf("trace_id mismatch: got %v want %s", firstUsageLog["trace_id"], span.SpanContext().TraceID().String())
	}

	// Verify all 9 CR-012 OTel metrics were recorded AND carry ZERO entity IDs.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	seenMetrics := make(map[string]bool)
	forbiddenAttrKeys := map[string]bool{
		"account_id": true, "bot_id": true, "user_id": true,
		"run_id": true, "root_run_id": true, "conversation_id": true,
		"idempotency_key": true, "device_id": true, "email": true,
	}
	checkAttrs := func(metricName string, set attribute.Set) {
		for _, kv := range set.ToSlice() {
			if forbiddenAttrKeys[string(kv.Key)] {
				t.Fatalf("OTel metric %q emitted forbidden entity ID attribute %q=%v", metricName, kv.Key, kv.Value.Emit())
			}
		}
	}

	for _, sm := range rm.ScopeMetrics {
		for _, mtr := range sm.Metrics {
			seenMetrics[mtr.Name] = true
			switch d := mtr.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					checkAttrs(mtr.Name, dp.Attributes)
				}
			case metricdata.Histogram[float64]:
				for _, dp := range d.DataPoints {
					checkAttrs(mtr.Name, dp.Attributes)
				}
			case metricdata.Gauge[int64]:
				for _, dp := range d.DataPoints {
					checkAttrs(mtr.Name, dp.Attributes)
				}
			}
		}
	}

	expectedMetrics := []string{
		telemetry.MetricUsageEvents,
		telemetry.MetricUsageBilledCostMicros,
		telemetry.MetricUsageEstimatedCostMicros,
		telemetry.MetricUsageTokens,
		telemetry.MetricUsageLatency,
		telemetry.MetricUsageRuntimeSeconds,
		telemetry.MetricUsageStorageBytes,
		telemetry.MetricBillingBudgetEvents,
		telemetry.MetricBillingReconDriftBPS,
	}
	for _, name := range expectedMetrics {
		if !seenMetrics[name] {
			t.Fatalf("expected OTel metric %q to be recorded; seen=%v", name, seenMetrics)
		}
	}
}

func TestR1_15_LocalRecordStampsAndValidatesCredentialSource(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "01ACMEACCT0000000000000061")
	clk := &mutableClock{t: time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)}

	botDB, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer func() { _ = botDB.Close() }()
	botDB.SetMaxOpenConns(1)
	botMig, err := migrate.NewBot(botDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		t.Fatalf("botMig.Up: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(mp.Meter("hugo.test.local.r1"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	localStore, err := meter.NewLocalUsageStore(
		botDB,
		meter.WithLocalClock(clk),
		meter.WithLocalInstruments(inst),
		meter.WithLocalLogger(logger),
	)
	if err != nil {
		t.Fatalf("NewLocalUsageStore: %v", err)
	}

	// 1. BYOK row stamps credential_source=tenant_byok on ledger tags, OTel metrics, and slog.
	byokSaved, err := localStore.RecordLocal(ctx, ports.UsageRecord{
		IdempotencyKey: "local-byok-r1-15",
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByBYOK,
		Provider:       "openai",
		Model:          "gpt-5",
		Tokens:         ports.TokenCounts{InputTokens: 100, OutputTokens: 50},
		LatencyMS:      42,
	})
	if err != nil {
		t.Fatalf("RecordLocal(byok): %v", err)
	}
	if byokSaved.Tags["credential_source"] != meter.CredentialSourceTenantBYOK {
		t.Fatalf("byok credential_source = %q, want %q", byokSaved.Tags["credential_source"], meter.CredentialSourceTenantBYOK)
	}

	// 2. Local row defaults to HostedByLocal and stamps credential_source=platform_none.
	localSaved, err := localStore.RecordLocal(ctx, ports.UsageRecord{
		IdempotencyKey: "local-ollama-r1-15",
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		Provider:       "ollama",
		Model:          "llama3",
		Tokens:         ports.TokenCounts{InputTokens: 40, OutputTokens: 20},
		LatencyMS:      12,
	})
	if err != nil {
		t.Fatalf("RecordLocal(local): %v", err)
	}
	if localSaved.Tags["credential_source"] != meter.CredentialSourcePlatformNone {
		t.Fatalf("local credential_source = %q, want %q", localSaved.Tags["credential_source"], meter.CredentialSourcePlatformNone)
	}

	// 3. Cross-plane BYOK + bifrost_pool is rejected before insert.
	_, err = localStore.RecordLocal(ctx, ports.UsageRecord{
		IdempotencyKey: "local-byok-conflict-r1-15",
		Kind:           ports.UsageKindLLM,
		HostedBy:       ports.HostedByBYOK,
		Provider:       "openai",
		Model:          "gpt-5",
		Tags:           map[string]string{"bifrost_pool": "openai"},
	})
	if !errors.Is(err, ports.ErrInvalidInput) || !errors.Is(err, meter.ErrCredentialPlaneConflict) {
		t.Fatalf("RecordLocal(byok+bifrost_pool) err = %v, want ErrInvalidInput+ErrCredentialPlaneConflict", err)
	}

	// 4. Local + platform_secret_ref is rejected.
	_, err = localStore.RecordLocal(ctx, ports.UsageRecord{
		IdempotencyKey: "local-platform-conflict-r1-15",
		Kind:           ports.UsageKindLLM,
		HostedBy:       ports.HostedByLocal,
		Provider:       "ollama",
		Model:          "llama3",
		Tags:           map[string]string{"platform_secret_ref": "gsm://hugo-517401/key"},
	})
	if !errors.Is(err, ports.ErrInvalidInput) || !errors.Is(err, meter.ErrCredentialPlaneConflict) {
		t.Fatalf("RecordLocal(local+platform_secret_ref) err = %v, want ErrInvalidInput+ErrCredentialPlaneConflict", err)
	}

	// 5. Verify OTel metrics carry credential_source on UsageEvents, UsageTokens, UsageLatency.
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	sawAttr := map[string]bool{}
	for _, sm := range rm.ScopeMetrics {
		for _, mtr := range sm.Metrics {
			checkDP := func(set attribute.Set) {
				if v, ok := set.Value(attribute.Key("credential_source")); ok && v.AsString() == meter.CredentialSourceTenantBYOK {
					sawAttr[mtr.Name] = true
				}
			}
			switch d := mtr.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range d.DataPoints {
					checkDP(dp.Attributes)
				}
			case metricdata.Histogram[float64]:
				for _, dp := range d.DataPoints {
					checkDP(dp.Attributes)
				}
			}
		}
	}
	for _, metricName := range []string{telemetry.MetricUsageEvents, telemetry.MetricUsageTokens, telemetry.MetricUsageLatency} {
		if !sawAttr[metricName] {
			t.Fatalf("local telemetry metric %q missing credential_source=tenant_byok attribute", metricName)
		}
	}
	if !strings.Contains(logBuf.String(), `"credential_source":"tenant_byok"`) {
		t.Fatalf("local slog missing credential_source=tenant_byok: %s", logBuf.String())
	}
}

func TestR1_16_TagCasingWhitespaceCannotBypass(t *testing.T) {
	cases := []struct {
		name    string
		rec     ports.UsageRecord
		wantErr bool
		wantCS  string
	}{
		{
			name: "byok with spaced uppercase credential_source platform_managed rejected",
			rec: ports.UsageRecord{
				HostedBy: ports.HostedByBYOK,
				Tags:     map[string]string{" Credential_Source ": "platform_managed"},
			},
			wantErr: true,
		},
		{
			name: "byok with mixed-case Bifrost_Pool rejected",
			rec: ports.UsageRecord{
				HostedBy: ports.HostedByBYOK,
				Tags:     map[string]string{"  Bifrost_Pool ": "openai"},
			},
			wantErr: true,
		},
		{
			name: "byok with conflicting duplicate credential_source variants rejected",
			rec: ports.UsageRecord{
				HostedBy: ports.HostedByBYOK,
				Tags: map[string]string{
					"credential_source": "tenant_byok",
					"Credential_Source": "platform_managed",
				},
			},
			wantErr: true,
		},
		{
			name: "cloud with mixed-case tenant Credential_ID rejected",
			rec: ports.UsageRecord{
				HostedBy: ports.HostedByHugoCloud,
				Tags:     map[string]string{" Credential_ID ": "cred_acme_1"},
			},
			wantErr: true,
		},
		{
			name: "byok with uppercase matching TENANT_BYOK canonicalized and variant removed",
			rec: ports.UsageRecord{
				HostedBy: ports.HostedByBYOK,
				Tags: map[string]string{
					" Credential_Source ": "TENANT_BYOK",
					"custom_tag":          "keep",
				},
			},
			wantErr: false,
			wantCS:  meter.CredentialSourceTenantBYOK,
		},
		{
			name: "cloud with mixed-case Bifrost_Pool canonicalized",
			rec: ports.UsageRecord{
				HostedBy: ports.HostedByHugoCloud,
				Tags:     map[string]string{" Bifrost_Pool ": "google"},
			},
			wantErr: false,
			wantCS:  meter.CredentialSourcePlatformManaged,
		},
		{
			name: "unknown hosted_by rejected",
			rec: ports.UsageRecord{
				HostedBy: ports.HostedBy("bogus_mode"),
			},
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.rec
			got, err := meter.ApplyCredentialSource(&rec)
			if tc.wantErr {
				if !errors.Is(err, ports.ErrInvalidInput) {
					t.Fatalf("ApplyCredentialSource err = %v, want ErrInvalidInput", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ApplyCredentialSource unexpected err: %v", err)
			}
			if got != tc.wantCS || rec.Tags["credential_source"] != tc.wantCS {
				t.Fatalf("credential_source = (%q, %q), want %q", got, rec.Tags["credential_source"], tc.wantCS)
			}
			for k := range rec.Tags {
				if k != strings.TrimSpace(k) || (strings.EqualFold(k, "credential_source") && k != "credential_source") || (strings.EqualFold(k, "bifrost_pool") && k != "bifrost_pool") {
					t.Fatalf("non-canonical reserved tag key survived: %q in %v", k, rec.Tags)
				}
			}
		})
	}
}
