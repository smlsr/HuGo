package accounts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

// TestCR030_AC2_GetAccountSummary_OrgAndCrossTenantIsolation verifies:
//   - GET /api/v1/accounts/{accountId}/summary returns account_kind,
//     membership_type, member/bot/rule counts, shared bots, and active policy
//     rules for active Org members.
//   - GET /api/v1/accounts/{accountId} and PATCH /api/v1/accounts/{accountId}
//     expose `kind` and `membership_type`.
//   - Standalone `individual` users (in another personal workspace) fail closed
//     with HTTP 404 when attempting to access an Organization's summary or
//     member directory.
func TestCR030_AC2_GetAccountSummary_OrgAndCrossTenantIsolation(t *testing.T) {
	h := newTestHarness(t)
	ctx := context.Background()
	now := h.now

	_ = h.store.DB().Exec(`ALTER TABLE accounts ADD COLUMN kind TEXT NOT NULL DEFAULT 'personal'`).Error
	ddl := []string{
		`CREATE TABLE IF NOT EXISTS bots (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			name TEXT NOT NULL,
			description TEXT,
			approval_mode TEXT,
			created_at TIMESTAMP NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS policy_rules (
			id TEXT PRIMARY KEY,
			account_id TEXT NOT NULL,
			scope TEXT NOT NULL,
			rule_id TEXT NOT NULL,
			when_cel TEXT NOT NULL,
			"then" TEXT NOT NULL,
			reason TEXT,
			created_at TIMESTAMP NOT NULL
		)`,
	}
	for _, stmt := range ddl {
		if err := h.store.DB().Exec(stmt).Error; err != nil {
			t.Fatalf("exec ddl %q: %v", stmt, err)
		}
	}
	if err := h.store.SetAccountKind(ctx, acmeAccountID, corestore.AccountKindOrg); err != nil {
		t.Fatalf("set acme org kind: %v", err)
	}
	if err := h.store.SetAccountKind(ctx, globexAccountID, corestore.AccountKindPersonal); err != nil {
		t.Fatalf("set globex personal kind: %v", err)
	}

	if err := h.store.DB().Exec(
		`INSERT INTO bots (id, account_id, name, description, approval_mode, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		"01J00000000000000000B0T001", acmeAccountID, "Atlas", "Chief of staff bot", "ask_before_acting", now,
	).Error; err != nil {
		t.Fatalf("seed acme bot: %v", err)
	}
	if err := h.store.DB().Exec(
		`INSERT INTO policy_rules (id, account_id, scope, rule_id, when_cel, "then", reason, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"01J00000000000000000PRL001", acmeAccountID, "account", "acme.send.ask", `action.kind == "send"`, "ask", "Require approval on outbound mail", now,
	).Error; err != nil {
		t.Fatalf("seed acme policy rule: %v", err)
	}

	acmeOwnerToken := h.mintToken("owner@acme.test", "acme")
	acmeMemberToken := h.mintToken("member@acme.test", "acme")
	individualToken := h.mintToken("owner@globex.test", "globex")

	// 1. Active Org member reads Org summary (200 OK).
	req, rec := h.do(http.MethodGet, "/api/v1/accounts/"+acmeAccountID+"/summary", acmeMemberToken, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("acme member GetAccountSummary status=%d body=%s", rec.Code, rec.Body.String())
	}
	h.specRoute.validateResponse(t, req, rec)

	var summary gen.AccountSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &summary); err != nil {
		t.Fatalf("decode AccountSummary: %v", err)
	}
	if summary.AccountKind != gen.AccountSummaryAccountKindOrg {
		t.Fatalf("summary.AccountKind = %q, want org", summary.AccountKind)
	}
	if summary.MembershipType != gen.AccountSummaryMembershipTypeMember {
		t.Fatalf("summary.MembershipType = %q, want member", summary.MembershipType)
	}
	if summary.BotCount != 1 || len(summary.SharedBots) != 1 || summary.SharedBots[0].Name != "Atlas" {
		t.Fatalf("unexpected bots summary: count=%d bots=%+v", summary.BotCount, summary.SharedBots)
	}
	if summary.RuleCount != 1 || len(summary.PolicyRules) != 1 || summary.PolicyRules[0].Then != "ask" {
		t.Fatalf("unexpected policy rules summary: count=%d rules=%+v", summary.RuleCount, summary.PolicyRules)
	}
	if summary.MemberCount < 2 {
		t.Fatalf("summary.MemberCount = %d, want >= 2", summary.MemberCount)
	}

	// 2. GET /api/v1/accounts/{accountId} reflects org vs personal kinds accurately.
	_, getAcmeRec := h.do(http.MethodGet, "/api/v1/accounts/"+acmeAccountID, acmeOwnerToken, nil, nil)
	if getAcmeRec.Code != http.StatusOK {
		t.Fatalf("GetAccount(acme) status=%d body=%s", getAcmeRec.Code, getAcmeRec.Body.String())
	}
	var acmeAcct gen.Account
	if err := json.Unmarshal(getAcmeRec.Body.Bytes(), &acmeAcct); err != nil {
		t.Fatalf("decode acme account: %v", err)
	}
	if acmeAcct.Kind == nil || *acmeAcct.Kind != gen.AccountKindOrg {
		t.Fatalf("acme account kind = %v, want org", acmeAcct.Kind)
	}
	if acmeAcct.MembershipType == nil || *acmeAcct.MembershipType != gen.AccountMembershipTypeMember {
		t.Fatalf("acme account membership_type = %v, want member", acmeAcct.MembershipType)
	}

	// 3. Individual user in personal workspace (`globex`) gets `personal`/`individual` for own workspace.
	_, getIndRec := h.do(http.MethodGet, "/api/v1/accounts/"+globexAccountID+"/summary", individualToken, nil, nil)
	if getIndRec.Code != http.StatusOK {
		t.Fatalf("individual own summary status=%d body=%s", getIndRec.Code, getIndRec.Body.String())
	}
	var indSummary gen.AccountSummary
	if err := json.Unmarshal(getIndRec.Body.Bytes(), &indSummary); err != nil {
		t.Fatalf("decode individual summary: %v", err)
	}
	if indSummary.AccountKind != gen.AccountSummaryAccountKindPersonal || indSummary.MembershipType != gen.AccountSummaryMembershipTypeIndividual {
		t.Fatalf("individual summary = (kind=%q, membership_type=%q), want (personal, individual)", indSummary.AccountKind, indSummary.MembershipType)
	}

	// 4. Individual user attempting to access Org (`acme`) summary or members MUST fail closed with 404.
	for _, path := range []string{
		"/api/v1/accounts/" + acmeAccountID + "/summary",
		"/api/v1/accounts/" + acmeAccountID + "/members",
	} {
		_, crossRec := h.do(http.MethodGet, path, individualToken, nil, nil)
		if crossRec.Code != http.StatusNotFound {
			t.Fatalf("individual GET %s status=%d want 404 (body=%s)", path, crossRec.Code, crossRec.Body.String())
		}
	}

	// 5. Org owner PATCH /api/v1/accounts/{accountId} returns updated account with kind=org preserved.
	_, patchRec := h.do(http.MethodPatch, "/api/v1/accounts/"+acmeAccountID, acmeOwnerToken, map[string]any{
		"name": "Acme Robotics Team",
	}, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("UpdateAccount(acme) status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}
	var updated gen.Account
	if err := json.Unmarshal(patchRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated account: %v", err)
	}
	if updated.Kind == nil || *updated.Kind != gen.AccountKindOrg {
		t.Fatalf("updated account kind = %v, want org", updated.Kind)
	}
}
