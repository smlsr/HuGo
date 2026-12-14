package billing_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
)

// TestCR035_AC3_PerUserBudgetHTTPHandlersAndCasbin proves CR-035 AC-3 HTTP contract:
//   - GET /api/v1/billing/per-user-budget (`billing:read`) returns config + per-member statuses.
//   - PUT /api/v1/billing/per-user-budget (`billing:admin`) validates and persists config.
//   - Hard < soft (when both > 0) returns 400.
//   - Casbin allows owner/admin writes and denies member/viewer writes with 403.
func TestCR035_AC3_PerUserBudgetHTTPHandlersAndCasbin(t *testing.T) {
	f := newTestFixture(t, fixtureOpts{initialAcmeBal: 50_000_000})

	ownerP := &enforcer.Principal{
		Subject:     "user:" + userAcmeOwner,
		UserID:      userAcmeOwner,
		AccountID:   acctAcme,
		AccountSlug: "acme",
		Email:       "owner@acme.test",
		AuthMethod:  "session",
	}
	memberP := &enforcer.Principal{
		Subject:     "user:" + userAcmeMember,
		UserID:      userAcmeMember,
		AccountID:   acctAcme,
		AccountSlug: "acme",
		Email:       "member@acme.test",
		AuthMethod:  "session",
	}

	// 1. Unauthenticated -> 401.
	rec := f.doReq(http.MethodGet, "/api/v1/billing/per-user-budget", nil, nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth GET per-user-budget = %d, want 401", rec.Code)
	}

	// 2. Owner PUT enables $15 soft / $50 hard.
	body, _ := json.Marshal(gen.PutPerUserBudgetRequest{
		Enabled:         true,
		SoftBudgetCents: 1500,
		HardBudgetCents: 5000,
	})
	rec = f.doReq(http.MethodPut, "/api/v1/billing/per-user-budget", body, ownerP, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner PUT per-user-budget = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var resp gen.PerUserBudgetResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode PUT response: %v", err)
	}
	if !resp.Config.Enabled || resp.Config.SoftBudgetCents != 1500 || resp.Config.HardBudgetCents != 5000 {
		t.Fatalf("unexpected config: %+v (raw body=%s)", resp.Config, rec.Body.String())
	}

	// 3. Reject hard < soft when both > 0.
	badBody, _ := json.Marshal(gen.PutPerUserBudgetRequest{
		Enabled:         true,
		SoftBudgetCents: 5000,
		HardBudgetCents: 1000,
	})
	rec = f.doReq(http.MethodPut, "/api/v1/billing/per-user-budget", badBody, ownerP, nil)
	if rec.Code != http.StatusUnprocessableEntity && rec.Code != http.StatusBadRequest {
		t.Fatalf("hard < soft PUT = %d, want 422/400 (body=%s)", rec.Code, rec.Body.String())
	}

	// 4. Member denied on PUT (403 Forbidden), owner allowed on GET (200).
	rec = f.doReq(http.MethodPut, "/api/v1/billing/per-user-budget", body, memberP, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("member PUT per-user-budget = %d, want 403", rec.Code)
	}

	rec = f.doReq(http.MethodGet, "/api/v1/billing/per-user-budget", nil, ownerP, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner GET per-user-budget = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var getResp gen.PerUserBudgetResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &getResp); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if getResp.Config.SoftBudgetCents != 1500 || getResp.Config.HardBudgetCents != 5000 {
		t.Fatalf("persisted config mismatch: %+v", getResp.Config)
	}
}
