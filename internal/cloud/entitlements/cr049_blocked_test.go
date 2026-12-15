package entitlements_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestCR049_BlockedPlan_ResolveDetailedAndMeteredUsageLimits verifies:
//   - ResolveDetailed synthesizes strictly zeroed entitlements for a `blocked`
//     account even when the `blocked` plan row is not seeded in `plans`.
//   - ResolveDetailed ignores any `account_entitlement_overrides` on a blocked
//     account so `GET /api/v1/entitlements` never reports non-zero quotas.
//   - CheckMeteredUsageLimits and CheckProxyMeteredLimits return CodeAccountBlocked.
func TestCR049_BlockedPlan_ResolveDetailedAndMeteredUsageLimits(t *testing.T) {
	ctx := context.Background()
	h := newUnitHarness(t)

	// Place Acme onto `blocked` WITHOUT seeding a `blocked` row in `h.plans`.
	h.accounts.SetPlan(acmeAccountID, corestore.BlockedPlanID)

	// Insert a non-zero override to prove blocked accounts ignore overrides.
	acctCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := h.overrides.Put(acctCtx, computers.EntitlementOverride{
		AccountID: acmeAccountID,
		Key:       entitlements.KeyMaxBots,
		Value:     computers.JSON(`99`),
		Reason:    "stale override prior to block",
		SetBy:     "operator@hugo.test",
		SetAt:     fixedNow,
	}); err != nil {
		t.Fatalf("put override: %v", err)
	}

	resolved, err := h.service.ResolveDetailed(ctx, acmeAccountID)
	if err != nil {
		t.Fatalf("ResolveDetailed on blocked account without seeded plan row failed: %v", err)
	}
	if resolved.PlanID != corestore.BlockedPlanID || resolved.PlanName != corestore.BlockedPlanName {
		t.Fatalf("unexpected blocked plan metadata: %+v", resolved)
	}
	eff := resolved.Effective
	if eff.MaxBots != 0 || eff.MaxCompanions != 0 || eff.MaxAlwaysOn != 0 ||
		eff.ComputerHoursPerMo != 0 || eff.MaxRoutinesPerBot != 0 ||
		eff.HugoInferenceEnabled || eff.InferenceCreditUSD != 0 ||
		len(eff.AllowedSizes) != 0 || len(eff.AllowedProviders) != 0 || len(eff.CloudInferenceModels) != 0 {
		t.Fatalf("expected strictly zeroed Effective entitlements on blocked account, got %+v", eff)
	}
	if len(resolved.Overrides) != 0 {
		t.Fatalf("expected overrides ignored on blocked account, got %+v", resolved.Overrides)
	}

	// CheckMeteredUsageLimits and CheckProxyMeteredLimits must fail closed with CodeAccountBlocked.
	if err := h.service.CheckMeteredUsageLimits(ctx, acmeAccountID, entitlements.CheckMeteredUsageRequest{
		MemberUserID:    acmeOwnerID,
		EstimatedTokens: 100,
	}); err == nil {
		t.Fatalf("expected CodeAccountBlocked from CheckMeteredUsageLimits, got nil")
	} else {
		var le *entitlements.LimitError
		if !errors.As(err, &le) || le.Code != entitlements.CodeAccountBlocked {
			t.Fatalf("CheckMeteredUsageLimits err=%v want LimitError{Code:%q}", err, entitlements.CodeAccountBlocked)
		}
	}

	if err := h.service.CheckProxyMeteredLimits(ctx, acmeAccountID, acmeOwnerID, 50, 1); err == nil {
		t.Fatalf("expected CodeAccountBlocked from CheckProxyMeteredLimits, got nil")
	} else {
		var le *entitlements.LimitError
		if !errors.As(err, &le) || le.Code != entitlements.CodeAccountBlocked {
			t.Fatalf("CheckProxyMeteredLimits err=%v want LimitError{Code:%q}", err, entitlements.CodeAccountBlocked)
		}
	}

	for _, line := range strings.Split(strings.TrimSpace(h.logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			t.Fatalf("unexpected WARN/ERROR log: %s", line)
		}
	}
}
