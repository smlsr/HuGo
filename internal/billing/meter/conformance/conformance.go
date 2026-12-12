// Package conformance provides reusable black-box contract suites verifying
// that any ports.UsageMeter, ports.PriceCatalog, and ports.UsageBudgetRepo
// implementation (SQLite, PostgreSQL, or in-memory fake) satisfies CR-012
// invariants: multi-tenant isolation, token normalization, per-bucket costing,
// cloud vs BYOK/local billing separation, idempotency, budget thresholds/hard
// stops, run-tree receipts, and grouped summaries.
package conformance

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Harness supplies freshly initialized, isolated instances under test.
type Harness struct {
	Meter   ports.UsageMeter
	Catalog ports.PriceCatalog
	Budgets ports.UsageBudgetRepo
	// SeedBalance seeds an initial (balanceMicros, reservedMicros) credit row
	// for accountID so SettleInference tests can verify exact balance debits.
	SeedBalance func(t *testing.T, accountID string, balanceMicros, reservedMicros int64)
	// ReadBalance returns the current (balanceMicros, reservedMicros) for accountID.
	ReadBalance func(t *testing.T, accountID string) (balanceMicros, reservedMicros int64)
	// Now returns the clock's current timestamp used by the harness.
	Now func() time.Time
}

// RunMeterSuite runs the full ports.UsageMeter + ports.PriceCatalog +
// ports.UsageBudgetRepo conformance suite against h.
func RunMeterSuite(t *testing.T, newHarness func(t *testing.T) Harness) {
	t.Helper()

	t.Run("TenantContextRequired", func(t *testing.T) {
		h := newHarness(t)
		_, err := h.Meter.Record(context.Background(), ports.UsageRecord{
			Kind:     ports.UsageKindLLM,
			CallKind: ports.CallKindTurn,
			HostedBy: ports.HostedByLocal,
			Provider: "ollama",
			Model:    "llama3",
		})
		if !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("expected ErrMissingAccount, got %v", err)
		}
		_, err = h.Meter.RunReceipt(context.Background(), "run-1")
		if !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("expected ErrMissingAccount on RunReceipt, got %v", err)
		}
		_, err = h.Meter.Summary(context.Background(), ports.UsageQuery{})
		if !errors.Is(err, ports.ErrMissingAccount) {
			t.Fatalf("expected ErrMissingAccount on Summary, got %v", err)
		}
	})

	t.Run("IdempotencyAndZeroDoubleDebit", func(t *testing.T) {
		h := newHarness(t)
		ctx := ports.WithAccount(context.Background(), "01ACMEACCT0000000000000001")
		now := h.Now()
		seedStandardPrices(t, ctx, h.Catalog, now)
		h.SeedBalance(t, "01ACMEACCT0000000000000001", 10_000_000, 100_000)

		rec := ports.UsageRecord{
			IdempotencyKey: "inf:01ACMEACCT0000000000000001:req-idempotent-1",
			At:             now,
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindTurn,
			HostedBy:       ports.HostedByHugoCloud,
			Provider:       "openai",
			Model:          "gpt-5",
			RunID:          "run-idem",
			RootRunID:      "run-idem",
			Tokens: ports.TokenCounts{
				InputTokens:     10_000,
				CacheReadTokens: 4_000,
				OutputTokens:    2_000,
			},
			LatencyMS: 320,
		}

		first, err := h.Meter.SettleInference(ctx, 100_000, rec)
		if err != nil {
			t.Fatalf("first SettleInference: %v", err)
		}
		if first.Duplicate {
			t.Fatalf("first write must not be marked duplicate")
		}
		if first.BilledCostMicros <= 0 {
			t.Fatalf("expected positive billed_cost_micros, got %d", first.BilledCostMicros)
		}
		balAfterFirst, resAfterFirst := h.ReadBalance(t, "01ACMEACCT0000000000000001")
		if balAfterFirst != 10_000_000-first.BilledCostMicros || resAfterFirst != 0 {
			t.Fatalf("unexpected balance after first settle: bal=%d res=%d billed=%d", balAfterFirst, resAfterFirst, first.BilledCostMicros)
		}

		second, err := h.Meter.SettleInference(ctx, 100_000, rec)
		if err != nil {
			t.Fatalf("duplicate SettleInference: %v", err)
		}
		if !second.Duplicate {
			t.Fatalf("second write must be marked duplicate")
		}
		if second.ID != first.ID {
			t.Fatalf("duplicate returned different id: %s vs %s", second.ID, first.ID)
		}
		balAfterDup, resAfterDup := h.ReadBalance(t, "01ACMEACCT0000000000000001")
		if balAfterDup != balAfterFirst || resAfterDup != resAfterFirst {
			t.Fatalf("duplicate debit occurred! before=(%d,%d) after=(%d,%d)", balAfterFirst, resAfterFirst, balAfterDup, resAfterDup)
		}
	})

	t.Run("BYOKAndLocalNeverChargeCredits", func(t *testing.T) {
		h := newHarness(t)
		ctx := ports.WithAccount(context.Background(), "01ACMEACCT0000000000000002")
		now := h.Now()
		seedStandardPrices(t, ctx, h.Catalog, now)
		h.SeedBalance(t, "01ACMEACCT0000000000000002", 5_000_000, 0)

		byok, err := h.Meter.SettleInference(ctx, 0, ports.UsageRecord{
			IdempotencyKey: "local:dev1:run-byok:0:turn",
			At:             now,
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindTurn,
			HostedBy:       ports.HostedByBYOK,
			Provider:       "anthropic",
			Model:          "claude-sonnet-4-6",
			RunID:          "run-byok",
			RootRunID:      "run-byok",
			Tokens: ports.TokenCounts{
				UncachedInputTokens: 100_000,
				CacheReadTokens:     50_000,
				OutputTokens:        20_000,
			},
		})
		if err != nil {
			t.Fatalf("byok settle: %v", err)
		}
		if byok.BilledCostMicros != 0 || byok.CostMicros != 0 || byok.MarkupMicros != 0 {
			t.Fatalf("byok must have billed=0, cost=0, markup=0; got billed=%d cost=%d markup=%d",
				byok.BilledCostMicros, byok.CostMicros, byok.MarkupMicros)
		}
		if byok.EstimatedProviderCostMicros <= 0 {
			t.Fatalf("byok should compute estimated_provider_cost_micros > 0, got %d", byok.EstimatedProviderCostMicros)
		}

		localRec, err := h.Meter.SettleInference(ctx, 0, ports.UsageRecord{
			IdempotencyKey: "local:dev1:run-local:0:turn",
			At:             now,
			Kind:           ports.UsageKindLLM,
			CallKind:       ports.CallKindTurn,
			HostedBy:       ports.HostedByLocal,
			Provider:       "ollama",
			Model:          "qwen3:32b",
			RunID:          "run-local",
			RootRunID:      "run-local",
			Tokens: ports.TokenCounts{
				InputTokens:  5_000,
				OutputTokens: 1_000,
			},
		})
		if err != nil {
			t.Fatalf("local settle: %v", err)
		}
		if localRec.BilledCostMicros != 0 || localRec.EstimatedProviderCostMicros != 0 {
			t.Fatalf("local must have billed=0 and estimated=0; got billed=%d est=%d",
				localRec.BilledCostMicros, localRec.EstimatedProviderCostMicros)
		}

		bal, _ := h.ReadBalance(t, "01ACMEACCT0000000000000002")
		if bal != 5_000_000 {
			t.Fatalf("credit balance mutated by BYOK/local calls: got %d want 5000000", bal)
		}
	})

	t.Run("RunReceiptAndSummaryAndTenantIsolation", func(t *testing.T) {
		h := newHarness(t)
		acctA := "01ACMEACCT000000000000000A"
		acctB := "01ACMEACCT000000000000000B"
		ctxA := ports.WithAccount(context.Background(), acctA)
		ctxB := ports.WithAccount(context.Background(), acctB)
		now := h.Now()
		seedStandardPrices(t, ctxA, h.Catalog, now)

		records := []ports.UsageRecord{
			{
				IdempotencyKey: "k-root-turn",
				At:             now,
				Kind:           ports.UsageKindLLM,
				CallKind:       ports.CallKindTurn,
				HostedBy:       ports.HostedByHugoCloud,
				Provider:       "openai",
				Model:          "gpt-5",
				BotID:          "bot-atlas",
				RunID:          "run-root",
				RootRunID:      "run-root",
				Tokens:         ports.TokenCounts{InputTokens: 10_000, OutputTokens: 2_000},
			},
			{
				IdempotencyKey: "k-subagent",
				At:             now.Add(time.Second),
				Kind:           ports.UsageKindLLM,
				CallKind:       ports.CallKindSubagent,
				HostedBy:       ports.HostedByBYOK,
				Provider:       "anthropic",
				Model:          "claude-sonnet-4-6",
				BotID:          "bot-atlas",
				RunID:          "run-child-1",
				RootRunID:      "run-root",
				Tokens:         ports.TokenCounts{UncachedInputTokens: 20_000, OutputTokens: 5_000},
			},
			{
				IdempotencyKey: "k-compute",
				At:             now.Add(2 * time.Second),
				Kind:           ports.UsageKindComputer,
				CallKind:       ports.CallKindResource,
				HostedBy:       ports.HostedByHugoCloud,
				Provider:       "fly",
				SKU:            "compute/fly-machine-sec",
				BotID:          "bot-atlas",
				RunID:          "run-child-1",
				RootRunID:      "run-root",
				Seconds:        120,
			},
		}
		for _, r := range records {
			if _, err := h.Meter.Record(ctxA, r); err != nil {
				t.Fatalf("record %s: %v", r.IdempotencyKey, err)
			}
		}

		receipt, err := h.Meter.RunReceipt(ctxA, "run-root")
		if err != nil {
			t.Fatalf("RunReceipt: %v", err)
		}
		if receipt.TotalEvents != 3 {
			t.Fatalf("expected 3 events in run-root tree, got %d", receipt.TotalEvents)
		}
		if receipt.CloudBilled.EventCount != 2 || receipt.BYOK.EventCount != 1 {
			t.Fatalf("unexpected hosted_by split: cloud=%d byok=%d", receipt.CloudBilled.EventCount, receipt.BYOK.EventCount)
		}
		if receipt.BYOK.BilledCostMicros != 0 || receipt.BYOK.EstimatedProviderCostMicros <= 0 {
			t.Fatalf("unexpected byok receipt bucket: %+v", receipt.BYOK)
		}
		if receipt.ByCallKind[ports.CallKindSubagent].EventCount != 1 || receipt.ByCallKind[ports.CallKindResource].Seconds != 120 {
			t.Fatalf("unexpected call_kind breakdown: %+v", receipt.ByCallKind)
		}

		// Cross-tenant read must return zero rows.
		otherReceipt, err := h.Meter.RunReceipt(ctxB, "run-root")
		if err != nil {
			t.Fatalf("cross-tenant RunReceipt: %v", err)
		}
		if otherReceipt.TotalEvents != 0 {
			t.Fatalf("tenant isolation breach: acctB saw %d events from acctA", otherReceipt.TotalEvents)
		}

		// Summary grouped by call_kind.
		sum, err := h.Meter.Summary(ctxA, ports.UsageQuery{GroupBy: ports.UsageGroupByCallKind})
		if err != nil {
			t.Fatalf("Summary: %v", err)
		}
		if sum.TotalEvents != 3 || len(sum.Rows) != 3 {
			t.Fatalf("unexpected summary: total=%d rows=%d", sum.TotalEvents, len(sum.Rows))
		}
	})

	t.Run("BudgetOptimisticConcurrencyAndHardStop", func(t *testing.T) {
		h := newHarness(t)
		acct := "01ACMEACCT0000000000000009"
		ctx := ports.WithAccount(context.Background(), acct)
		otherCtx := ports.WithAccount(context.Background(), "01OTHERACCT000000000000001")
		now := h.Now()
		seedStandardPrices(t, ctx, h.Catalog, now)

		created, err := h.Budgets.PutIfVersion(ctx, ports.UsageBudget{
			BotID:              "bot-1",
			MonthlyLimitMicros: 100_000,
			AlertThresholdPct:  80,
			HardStopEnabled:    true,
			UpdatedBy:          "user-owner",
		}, 0)
		if err != nil {
			t.Fatalf("PutIfVersion create: %v", err)
		}
		if created.Version != 1 {
			t.Fatalf("expected version 1, got %d", created.Version)
		}

		// Cross-tenant Get must return ErrNotFound.
		if _, err := h.Budgets.Get(otherCtx, created.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ErrNotFound on cross-tenant budget Get, got %v", err)
		}

		// Stale version update must fail with ErrConflict.
		updated, err := h.Budgets.PutIfVersion(ctx, ports.UsageBudget{
			ID:                 created.ID,
			BotID:              "bot-1",
			MonthlyLimitMicros: 120_000,
			AlertThresholdPct:  80,
			HardStopEnabled:    true,
		}, 1)
		if err != nil {
			t.Fatalf("PutIfVersion v1->v2: %v", err)
		}
		if updated.Version != 2 {
			t.Fatalf("expected version 2, got %d", updated.Version)
		}
		if _, err := h.Budgets.PutIfVersion(ctx, updated, 1); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ErrConflict on stale version 1, got %v", err)
		}

		// Cloud call exceeding 120_000 micros must be blocked by CheckBudget.
		res, err := h.Meter.CheckBudget(ctx, "bot-1", 150_000, ports.HostedByHugoCloud)
		if !errors.Is(err, ports.ErrBudgetExceeded) || res.Allowed || !res.HardStop {
			t.Fatalf("expected ErrBudgetExceeded hard stop, got res=%+v err=%v", res, err)
		}

		// BYOK & local calls MUST NEVER be blocked even when cloud cap is hit.
		if res, err := h.Meter.CheckBudget(ctx, "bot-1", 500_000, ports.HostedByBYOK); err != nil || !res.Allowed {
			t.Fatalf("BYOK must never be blocked by cloud budget: res=%+v err=%v", res, err)
		}
		if res, err := h.Meter.CheckBudget(ctx, "bot-1", 500_000, ports.HostedByLocal); err != nil || !res.Allowed {
			t.Fatalf("local must never be blocked by cloud budget: res=%+v err=%v", res, err)
		}
	})
}

func seedStandardPrices(t *testing.T, ctx context.Context, cat ports.PriceCatalog, now time.Time) {
	t.Helper()
	entries := []ports.PriceEntry{
		{
			Model:                   "gpt-5",
			Provider:                "openai",
			SKUKind:                 ports.UsageKindLLM,
			UnitKind:                ports.UsageUnitToken,
			InputPerMTokMicros:      2_500_000,
			CacheReadPerMTokMicros:  625_000,
			CacheWritePerMTokMicros: 2_500_000,
			OutputPerMTokMicros:     10_000_000,
			ReasoningPerMTokMicros:  10_000_000,
			MarkupBPS:               1500,
			RateCardVersion:         "2026-12-v1",
			Enabled:                 true,
			EffectiveFrom:           now.Add(-time.Hour),
		},
		{
			Model:                   "claude-sonnet-4-6",
			Provider:                "anthropic",
			SKUKind:                 ports.UsageKindLLM,
			UnitKind:                ports.UsageUnitToken,
			InputPerMTokMicros:      3_000_000,
			CacheReadPerMTokMicros:  300_000,
			CacheWritePerMTokMicros: 3_750_000,
			OutputPerMTokMicros:     15_000_000,
			ReasoningPerMTokMicros:  15_000_000,
			MarkupBPS:               1500,
			RateCardVersion:         "2026-12-v1",
			Enabled:                 true,
			EffectiveFrom:           now.Add(-time.Hour),
		},
		{
			Model:           "compute/fly-machine-sec",
			Provider:        "fly",
			SKUKind:         ports.UsageKindComputer,
			UnitKind:        ports.UsageUnitSecond,
			UnitPriceMicros: 25,
			MarkupBPS:       1500,
			RateCardVersion: "2026-12-v1",
			Enabled:         true,
			EffectiveFrom:   now.Add(-time.Hour),
		},
	}
	for _, e := range entries {
		if err := cat.UpsertPrice(ctx, e); err != nil {
			t.Fatalf("UpsertPrice(%s): %v", e.Model, err)
		}
	}
}
