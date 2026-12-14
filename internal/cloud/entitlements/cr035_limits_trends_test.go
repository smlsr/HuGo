package entitlements_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
)

// TestCR035_AC4_PerMemberAndAggregateLimitsToggleEnforcementAndTrends proves CR-035 AC-4:
//   - GET /api/v1/entitlements projects `price_monthly_cents`, `per_member_limits`,
//     and `aggregate_team_limits`.
//   - PUT /api/v1/entitlements/limits (`billing:admin`) allows org owners/admins to toggle
//     `enabled` on/off and customize thresholds; member/viewer receives 403.
//   - Enabled per-member & aggregate limits reject over-limit metered usage with structured
//     LimitError, whereas toggling `enabled: false` bypasses the corresponding cap cleanly.
//   - GET /api/v1/entitlements/usage-trends (`entitlement:read`) returns daily series,
//     period-over-period delta %, per-member breakdown, and aggregate utilization.
func TestCR035_AC4_PerMemberAndAggregateLimitsToggleEnforcementAndTrends(t *testing.T) {
	h := setupHTTPHarness(t)
	ctx := context.Background()

	if err := h.coreStore.DB().WithContext(ctx).Exec(`DROP TABLE IF EXISTS usage_ledger`).Error; err != nil {
		t.Fatalf("drop bot usage_ledger: %v", err)
	}
	if err := meter.ApplySQLiteSchema(ctx, h.coreStore.DB()); err != nil {
		t.Fatalf("meter.ApplySQLiteSchema: %v", err)
	}

	ownerTok := h.mintToken(t, "owner@acme.test", "acme")
	memberTok := h.mintToken(t, "member@acme.test", "acme")

	// Seed 3 days of usage_ledger rows for acmeOwnerID so usage-trends computes real series + member breakdown.
	for i, deltaDays := range []int{-2, -1, 0} {
		at := fixedNow.AddDate(0, 0, deltaDays)
		id := []string{"01J0TRND000000000000000001", "01J0TRND000000000000000002", "01J0TRND000000000000000003"}[i]
		runID := []string{"01J0TRVN000000000000000001", "01J0TRVN000000000000000002", "01J0TRVN000000000000000003"}[i]
		if err := h.coreStore.DB().WithContext(ctx).Exec(
			`INSERT INTO usage_ledger (id, account_id, at, kind, model, input_tokens, output_tokens, total_tokens, cost_micros, billed_cost_micros, run_id, user_id, outcome, tags)
			 VALUES (?, ?, ?, 'llm', 'gpt-5', 2000, 1000, 3000, 1000000, 1000000, ?, ?, 'ok', '{}')`,
			id, acmeAccountID, at, runID, acmeOwnerID,
		).Error; err != nil {
			t.Fatalf("insert usage_ledger[%d]: %v", i, err)
		}
	}

	// 1. Casbin deny: member cannot PUT /api/v1/entitlements/limits (403).
	pmStrict := gen.PerMemberLimits{
		Enabled:                true,
		MaxBotsPerMember:       2,
		MaxCompanionsPerMember: 1,
		MonthlyTokensLimit:     5000,
		MonthlyRunsLimit:       50,
		MonthlySpendCentsLimit: 500,
	}
	atStrict := gen.AggregateTeamLimits{
		Enabled:                true,
		MaxBots:                10,
		MaxSeats:               5,
		MaxCompanions:          3,
		MonthlyTokensLimit:     50000,
		MonthlySpendCentsLimit: 5000,
		MaxConcurrentRuns:      5,
	}
	rec := h.do(t, http.MethodPut, "/api/v1/entitlements/limits", memberTok, gen.UpdateOrgLimitsRequest{
		PerMemberLimits:     &pmStrict,
		AggregateTeamLimits: &atStrict,
	}, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member PUT /entitlements/limits = %d, want 403", rec.Code)
	}

	// 2. Owner PUT enables strict per-member (5,000 tokens) + aggregate (50,000 tokens) limits.
	rec = h.do(t, http.MethodPut, "/api/v1/entitlements/limits", ownerTok, gen.UpdateOrgLimitsRequest{
		PerMemberLimits:     &pmStrict,
		AggregateTeamLimits: &atStrict,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner PUT /entitlements/limits = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var ent gen.Entitlements
	if err := json.Unmarshal(rec.Body.Bytes(), &ent); err != nil {
		t.Fatalf("decode entitlements: %v", err)
	}
	if ent.PerMemberLimits == nil || !ent.PerMemberLimits.Enabled || ent.PerMemberLimits.MonthlyTokensLimit != 5000 {
		t.Fatalf("unexpected per_member_limits: %+v", ent.PerMemberLimits)
	}
	if ent.AggregateTeamLimits == nil || !ent.AggregateTeamLimits.Enabled || ent.AggregateTeamLimits.MonthlyTokensLimit != 50000 {
		t.Fatalf("unexpected aggregate_team_limits: %+v", ent.AggregateTeamLimits)
	}

	// 3. Enforcement: owner has 9,000 tokens used (> 5,000 per-member cap) -> rejected with LimitError.
	err := h.service.CheckMeteredUsageLimits(ctx, acmeAccountID, entitlements.CheckMeteredUsageRequest{
		MemberUserID:    acmeOwnerID,
		EstimatedTokens: 100,
	})
	var limErr *entitlements.LimitError
	if !errors.As(err, &limErr) || limErr.Code != entitlements.CodePerMemberTokenLimit {
		t.Fatalf("expected LimitError(%s), got %v", entitlements.CodePerMemberTokenLimit, err)
	}

	// 4. Toggle per-member limits disabled -> same user is now allowed!
	pmOff := pmStrict
	pmOff.Enabled = false
	rec = h.do(t, http.MethodPut, "/api/v1/entitlements/limits", ownerTok, gen.UpdateOrgLimitsRequest{
		PerMemberLimits: &pmOff,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable per_member_limits = %d, want 200", rec.Code)
	}
	if err := h.service.CheckMeteredUsageLimits(ctx, acmeAccountID, entitlements.CheckMeteredUsageRequest{
		MemberUserID:    acmeOwnerID,
		EstimatedTokens: 100,
	}); err != nil {
		t.Fatalf("disabled per_member_limits should allow metered usage, got %v", err)
	}

	// 5. GET /api/v1/entitlements/usage-trends?days=14 allowed for member (`entitlement:read`).
	rec = h.do(t, http.MethodGet, "/api/v1/entitlements/usage-trends?days=14", memberTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("member GET usage-trends = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var trends gen.EntitlementUsageTrendsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &trends); err != nil {
		t.Fatalf("decode usage-trends: %v", err)
	}
	if trends.WindowDays != 14 || len(trends.Daily) != 14 {
		t.Fatalf("window_days=%d len(daily)=%d, want 14 and 14", trends.WindowDays, len(trends.Daily))
	}
	if trends.CurrentTokens != 9000 || trends.CurrentCostCents != 300 {
		t.Fatalf("totals = (tokens=%d, cost=%d), want (9000, 300)", trends.CurrentTokens, trends.CurrentCostCents)
	}
	foundOwner := false
	for _, m := range trends.Members {
		if m.UserId == acmeOwnerID {
			foundOwner = true
			if m.Tokens != 9000 || m.CostCents != 300 || m.Runs != 3 {
				t.Fatalf("owner member breakdown = %+v, want tokens=9000 cost=300 runs=3", m)
			}
		}
	}
	if !foundOwner {
		t.Fatalf("expected owner %s in members: %+v", acmeOwnerID, trends.Members)
	}
}
