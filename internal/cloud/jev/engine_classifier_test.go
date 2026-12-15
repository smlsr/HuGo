package jev_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/jev"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	jevstore "github.com/hugo-ai/hugo/internal/store/jevrouting"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }
func (c fixedClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.t.Add(d)
	return ch
}

func ptrBool(v bool) *bool { return &v }

func setupEngineFixture(t *testing.T, cls jev.ClassifierFunc) (*jev.Engine, string, string) {
	t.Helper()
	ctx := context.Background()
	clk := fixedClock{t: time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)}

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "jev-engine.db"),
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	acctID := "01J0000000000000000000ACCT"
	userID := "01J0000000000000000000USER"
	if err := cs.DB().Exec(
		`INSERT INTO accounts (id, slug, name, kind, plan_id, created_at) VALUES (?, 'acme', 'Acme Corp', 'org', 'pro', '2026-12-14T00:00:00Z')`,
		acctID,
	).Error; err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if err := cs.DB().Exec(
		`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner@acme.test', 'Owner', 'oidc', 'active', '2026-12-14T00:00:00Z')`,
		userID,
	).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}

	bs, err := storebilling.New(storebilling.DialectSQLite, cs.DB(), storebilling.WithClock(clk))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := bs.MigrateSQLite(ctx); err != nil {
		t.Fatalf("bs.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	m, err := meter.New(bs, meter.WithClock(clk))
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}

	actx := ports.WithAccount(ctx, acctID)
	if err := bs.CreditBalances().Put(actx, storebilling.CreditBalance{
		AccountID:     acctID,
		BalanceMicros: 50_000_000,
		UpdatedAt:     clk.Now(),
	}); err != nil {
		t.Fatalf("seed credit balance: %v", err)
	}

	ts, err := inferencetiers.New(inferencetiers.DialectSQLite, cs.DB(), inferencetiers.WithClock(clk))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := ts.EnsureSchema(ctx); err != nil {
		t.Fatalf("tiers EnsureSchema: %v", err)
	}

	js, err := jevstore.New(jevstore.DialectSQLite, cs.DB(), jevstore.WithClock(clk))
	if err != nil {
		t.Fatalf("jevstore.New: %v", err)
	}
	if err := js.EnsureSchema(ctx); err != nil {
		t.Fatalf("jev EnsureSchema: %v", err)
	}
	if _, err := js.UpsertPlatformSettings(ctx, jevstore.UpsertPlatformSettingsInput{
		Enabled:                 true,
		ClassifierModel:         "gemini-2.5-flash",
		DipFeeMicros:            500,
		IncludeClassifierTokens: ptrBool(true),
		UpdatedBy:               userID,
	}); err != nil {
		t.Fatalf("UpsertPlatformSettings: %v", err)
	}

	eng, err := jev.New(jev.Config{
		Store:      js,
		TiersStore: ts,
		Prices:     m,
		Meter:      m,
		Classifier: cls,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("jev.New: %v", err)
	}
	return eng, acctID, userID
}

func TestAccountIDFromContext(t *testing.T) {
	if got := jev.AccountIDFromContext(nil); got != "" {
		t.Fatalf("nil ctx = %q, want empty", got)
	}
	ctx := ports.WithAccount(context.Background(), "acct-from-ports")
	if got := jev.AccountIDFromContext(ctx); got != "acct-from-ports" {
		t.Fatalf("ports fallback = %q, want acct-from-ports", got)
	}
}

func TestEngine_ClassifierAppliedAndFallbackDeterministic(t *testing.T) {
	ctx := context.Background()

	t.Run("classifier_overrides_tier_tokens_and_receives_account_id", func(t *testing.T) {
		var seenAccountID, seenModel string
		cls := func(c context.Context, model, prompt string, signals jev.PromptSignals, profile jevstore.Profile, candidates []jev.CandidateModel) (jev.ClassifierOutput, error) {
			seenAccountID = jev.AccountIDFromContext(c)
			seenModel = model
			return jev.ClassifierOutput{
				ReasoningTier: jev.ReasoningTierHigh,
				InputTokens:   2000,
				OutputTokens:  500,
				Note:          "Gemini Flash escalated to high reasoning.",
			}, nil
		}

		eng, acctID, userID := setupEngineFixture(t, cls)

		res, err := eng.Decide(ctx, jev.DecideInput{
			AccountID:     acctID,
			UserID:        userID,
			SelectionMode: jev.SelectionModeAuto,
			Prompt:        "hi",
		})
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if seenAccountID != acctID {
			t.Fatalf("classifier saw accountID=%q, want %q", seenAccountID, acctID)
		}
		if seenModel != "gemini-2.5-flash" {
			t.Fatalf("classifier saw model=%q, want gemini-2.5-flash", seenModel)
		}
		if res.ReasoningTier != jev.ReasoningTierHigh {
			t.Fatalf("ReasoningTier=%q, want high", res.ReasoningTier)
		}
		if !res.DipBilled || res.DipFeeMicros != 500 {
			t.Fatalf("expected billed dip=500, got billed=%v fee=%d", res.DipBilled, res.DipFeeMicros)
		}
		wantTokCost := (2000*jevstore.DefaultClassifierInMTok + 500*jevstore.DefaultClassifierOutMTok) / 1_000_000
		if res.ClassifierTokenCostMicros != wantTokCost {
			t.Fatalf("ClassifierTokenCostMicros=%d, want %d", res.ClassifierTokenCostMicros, wantTokCost)
		}
		if res.DipCostMicros != 500+wantTokCost {
			t.Fatalf("DipCostMicros=%d, want %d", res.DipCostMicros, 500+wantTokCost)
		}
		if !strings.Contains(res.Rationale, "Gemini Flash escalated to high reasoning.") {
			t.Fatalf("Rationale missing classifier note: %q", res.Rationale)
		}
	})

	t.Run("classifier_error_falls_back_deterministically", func(t *testing.T) {
		cls := func(c context.Context, model, prompt string, signals jev.PromptSignals, profile jevstore.Profile, candidates []jev.CandidateModel) (jev.ClassifierOutput, error) {
			return jev.ClassifierOutput{}, errors.New("simulated upstream timeout")
		}

		eng, acctID, userID := setupEngineFixture(t, cls)

		res, err := eng.Decide(ctx, jev.DecideInput{
			AccountID:     acctID,
			UserID:        userID,
			SelectionMode: jev.SelectionModeAuto,
			Prompt:        "hi",
		})
		if err != nil {
			t.Fatalf("Decide fallback error: %v", err)
		}
		if res.ReasoningTier != jev.ReasoningTierLow {
			t.Fatalf("fallback ReasoningTier=%q, want low", res.ReasoningTier)
		}
		if !res.DipBilled || res.DipFeeMicros != 500 {
			t.Fatalf("fallback must still bill dip=500, got billed=%v fee=%d", res.DipBilled, res.DipFeeMicros)
		}
	})

	t.Run("invalid_reasoning_tier_from_classifier_ignored", func(t *testing.T) {
		cls := func(c context.Context, model, prompt string, signals jev.PromptSignals, profile jevstore.Profile, candidates []jev.CandidateModel) (jev.ClassifierOutput, error) {
			return jev.ClassifierOutput{
				ReasoningTier: jev.ReasoningTier("bogus_tier"),
			}, nil
		}

		eng, acctID, userID := setupEngineFixture(t, cls)
		res, err := eng.Decide(ctx, jev.DecideInput{
			AccountID:     acctID,
			UserID:        userID,
			SelectionMode: jev.SelectionModeAuto,
			Prompt:        "hi",
		})
		if err != nil {
			t.Fatalf("Decide: %v", err)
		}
		if res.ReasoningTier != jev.ReasoningTierLow {
			t.Fatalf("invalid tier should be ignored; got %q, want low", res.ReasoningTier)
		}
	})
}

func TestCR046_SeededPriceListRetainsCandidateAliases(t *testing.T) {
	ctx := context.Background()
	clk := fixedClock{t: time.Date(2026, 12, 14, 15, 0, 0, 0, time.UTC)}

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "jev-aliases.db"),
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	acctID := "01J0000000000000000000ACC2"
	userID := "01J0000000000000000000USR2"
	if err := cs.DB().Exec(
		`INSERT INTO accounts (id, slug, name, kind, plan_id, created_at) VALUES (?, 'acme2', 'Acme 2', 'org', 'pro', '2026-12-14T00:00:00Z')`,
		acctID,
	).Error; err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if err := cs.DB().Exec(
		`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'owner2@acme.test', 'Owner 2', 'oidc', 'active', '2026-12-14T00:00:00Z')`,
		userID,
	).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}

	bs, err := storebilling.New(storebilling.DialectSQLite, cs.DB(), storebilling.WithClock(clk))
	if err != nil {
		t.Fatalf("storebilling.New: %v", err)
	}
	if err := bs.MigrateSQLite(ctx); err != nil {
		t.Fatalf("bs.MigrateSQLite: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}
	m, err := meter.New(bs, meter.WithClock(clk))
	if err != nil {
		t.Fatalf("meter.New: %v", err)
	}
	// Seed both retired Gemini 2.5 rows (kept enabled in 250-billing.yaml for historical ledger
	// compatibility) AND live Gemini 3 rows in price_list before presets run.
	for _, entry := range []ports.PriceEntry{
		{
			Model:               "gemini-2.5-flash",
			SKUKind:             ports.UsageKindLLM,
			Provider:            "google",
			UpstreamModel:       "google/gemini-2.5-flash",
			UnitKind:            ports.UsageUnitToken,
			InputPerMTokMicros:  150_000,
			OutputPerMTokMicros: 600_000,
			EffectiveFrom:       clk.Now().Add(-time.Hour),
			Enabled:             true,
		},
		{
			Model:               "gemini-2.5-pro",
			SKUKind:             ports.UsageKindLLM,
			Provider:            "google",
			UpstreamModel:       "google/gemini-2.5-pro",
			UnitKind:            ports.UsageUnitToken,
			InputPerMTokMicros:  1_250_000,
			OutputPerMTokMicros: 10_000_000,
			EffectiveFrom:       clk.Now().Add(-time.Hour),
			Enabled:             true,
		},
		{
			Model:               "gemini-3-flash-preview",
			SKUKind:             ports.UsageKindLLM,
			Provider:            "google",
			UpstreamModel:       "google/gemini-3-flash-preview",
			UnitKind:            ports.UsageUnitToken,
			InputPerMTokMicros:  500_000,
			OutputPerMTokMicros: 3_000_000,
			EffectiveFrom:       clk.Now().Add(-time.Hour),
			Enabled:             true,
		},
		{
			Model:               "gemini-3.5-flash",
			SKUKind:             ports.UsageKindLLM,
			Provider:            "google",
			UpstreamModel:       "google/gemini-3.5-flash",
			UnitKind:            ports.UsageUnitToken,
			InputPerMTokMicros:  300_000,
			OutputPerMTokMicros: 2_500_000,
			EffectiveFrom:       clk.Now().Add(-time.Hour),
			Enabled:             true,
		},
		{
			Model:               "gemini-3.1-pro-preview",
			SKUKind:             ports.UsageKindLLM,
			Provider:            "google",
			UpstreamModel:       "google/gemini-3.1-pro-preview",
			UnitKind:            ports.UsageUnitToken,
			InputPerMTokMicros:  2_000_000,
			OutputPerMTokMicros: 12_000_000,
			EffectiveFrom:       clk.Now().Add(-time.Hour),
			Enabled:             true,
		},
	} {
		if err := m.UpsertPrice(ctx, entry); err != nil {
			t.Fatalf("UpsertPrice(%s): %v", entry.Model, err)
		}
	}

	ts, err := inferencetiers.New(inferencetiers.DialectSQLite, cs.DB(), inferencetiers.WithClock(clk))
	if err != nil {
		t.Fatalf("inferencetiers.New: %v", err)
	}
	if err := ts.EnsureSchema(ctx); err != nil {
		t.Fatalf("tiers EnsureSchema: %v", err)
	}
	js, err := jevstore.New(jevstore.DialectSQLite, cs.DB(), jevstore.WithClock(clk))
	if err != nil {
		t.Fatalf("jevstore.New: %v", err)
	}
	if err := js.EnsureSchema(ctx); err != nil {
		t.Fatalf("jev EnsureSchema: %v", err)
	}

	var seenCandidates []jev.CandidateModel
	eng, err := jev.New(jev.Config{
		Store:      js,
		TiersStore: ts,
		Prices:     m,
		Meter:      m,
		Classifier: func(_ context.Context, _, _ string, _ jev.PromptSignals, _ jevstore.Profile, candidates []jev.CandidateModel) (jev.ClassifierOutput, error) {
			seenCandidates = append([]jev.CandidateModel(nil), candidates...)
			return jev.ClassifierOutput{}, nil
		},
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("jev.New: %v", err)
	}

	for _, tc := range []struct {
		legacyRef string
		wantRef   string
	}{
		{legacyRef: "cloud:google/gemini-2.5-flash", wantRef: "cloud:google/gemini-3-flash-preview"},
		{legacyRef: "cloud:google/gemini-3-flash", wantRef: "cloud:google/gemini-3-flash-preview"},
		{legacyRef: "cloud:google/gemini-2.5-pro", wantRef: "cloud:google/gemini-3.1-pro-preview"},
	} {
		res, err := eng.Decide(ctx, jev.DecideInput{
			AccountID:      acctID,
			UserID:         userID,
			SelectionMode:  jev.SelectionModeDirect,
			DirectModelRef: tc.legacyRef,
			Prompt:         "hello",
		})
		if err != nil {
			t.Fatalf("Decide(%s): %v", tc.legacyRef, err)
		}
		if res.ResolvedModel != tc.wantRef {
			t.Fatalf("Decide(%s) ResolvedModel = %q, want %q", tc.legacyRef, res.ResolvedModel, tc.wantRef)
		}
	}

	// Auto mode must never pick retired gemini-2.5-* even when its price_list row is enabled and cheaper.
	autoRes, err := eng.Decide(ctx, jev.DecideInput{
		AccountID:     acctID,
		UserID:        userID,
		SelectionMode: jev.SelectionModeAuto,
		Prompt:        "hi",
		DryRun:        true,
	})
	if err != nil {
		t.Fatalf("Decide(auto): %v", err)
	}
	if strings.Contains(autoRes.ResolvedModel, "gemini-2.5") || strings.Contains(autoRes.ResolvedModel, "gemini-2.0") {
		t.Fatalf("Decide(auto) selected retired model %q", autoRes.ResolvedModel)
	}

	// Seeded gemini-3.5-flash must preserve its preset Standard cost tier and 1M context window,
	// and retired gemini-2.5-* rows must never enter eligible candidates.
	var found35 *jev.CandidateModel
	for i := range seenCandidates {
		if strings.Contains(seenCandidates[i].ModelID, "gemini-2.5") || strings.Contains(seenCandidates[i].ModelID, "gemini-2.0") {
			t.Fatalf("retired model %q leaked into eligible candidates", seenCandidates[i].ModelID)
		}
		if seenCandidates[i].ModelID == "gemini-3.5-flash" {
			found35 = &seenCandidates[i]
		}
	}
	if found35 == nil {
		t.Fatalf("expected gemini-3.5-flash in eligible candidates")
	}
	if found35.CostTier != jevstore.MaxCostTierStandard || found35.ContextWindow != 1048576 {
		t.Fatalf("gemini-3.5-flash preset metadata lost on seeded price_list row: tier=%q ctx=%d", found35.CostTier, found35.ContextWindow)
	}
}
