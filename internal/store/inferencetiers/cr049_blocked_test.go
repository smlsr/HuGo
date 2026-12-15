package inferencetiers_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
)

// TestCR049_AC4_BlockedPlanBlocksAllInferenceTiers verifies CR-049 AC4 defense-in-depth:
// when an account is on the `blocked` plan, HuGo Cloud Inference, Team BYOK, AND
// Personal BYOK all fail closed with ErrAccountBlocked.
func TestCR049_AC4_BlockedPlanBlocksAllInferenceTiers(t *testing.T) {
	ctx := context.Background()
	st, db := openTestStore(t)

	const acctID = "01J00000000000000000BLK001"
	if err := db.Exec(
		`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		acctID, "Blocked Corp", "blocked-corp", corestore.BlockedPlanID, "org",
	).Error; err != nil {
		t.Fatalf("insert blocked account: %v", err)
	}

	gov, err := st.ResolveCloudInferenceGovernance(ctx, acctID)
	if err != nil {
		t.Fatalf("ResolveCloudInferenceGovernance: %v", err)
	}
	if gov.CloudInferenceEnabled || gov.PlanHugoInferenceEnabled || gov.PersonalTokensAllowed {
		t.Fatalf("expected all inference tiers disabled on blocked plan, got %+v", gov)
	}

	if err := st.EvaluateOrgInferenceAccess(ctx, acctID, "gpt-4o", nil); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("cloud inference err=%v want ErrAccountBlocked", err)
	}
	if err := st.EvaluateOrgInferenceAccess(ctx, acctID, "team_byok:openai/gpt-4o", nil); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("team_byok inference err=%v want ErrAccountBlocked", err)
	}
	if err := st.EvaluatePersonalByokAllowed(ctx, acctID); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("personal_byok err=%v want ErrAccountBlocked", err)
	}

	// Verify ErrAccountBlocked maps cleanly to 403 account_blocked via httpx.MapError.
	prob := httpx.MapError(inferencetiers.ErrAccountBlocked)
	if prob.Status != http.StatusForbidden || prob.Code != httpx.CodeAccountBlocked {
		t.Fatalf("httpx.MapError(ErrAccountBlocked)=%+v want 403/%q", prob, httpx.CodeAccountBlocked)
	}

	// Verify UnsealTeamByokKey and UnsealUserByokKey enforce blocked-plan checks
	// for BOTH a blocked target account AND a user whose personal workspace is blocked.
	const orgID = "01J00000000000000000ORG001"
	const personalBlockedID = "01J00000000000000000PRB001"
	const userID = "01J00000000000000000USR001"
	if err := db.Exec(
		`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		orgID, "Active Org", "active-org", "team", "org",
	).Error; err != nil {
		t.Fatalf("insert active org: %v", err)
	}
	if err := db.Exec(`CREATE TABLE IF NOT EXISTS memberships (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		user_id TEXT NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create memberships: %v", err)
	}
	if err := db.Exec(
		`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, ?, ?, ?, ?, CURRENT_TIMESTAMP)`,
		personalBlockedID, "Blocked Personal", "blocked-personal", corestore.BlockedPlanID, "personal",
	).Error; err != nil {
		t.Fatalf("insert blocked personal account: %v", err)
	}
	if err := db.Exec(`INSERT INTO users (id, email, display_name, auth_type, status, created_at) VALUES (?, 'u@acme.test', 'User', 'sso', 'active', CURRENT_TIMESTAMP)`, userID).Error; err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if err := db.Exec(
		`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES ('01J00000000000000000MEM001', ?, ?, CURRENT_TIMESTAMP)`,
		personalBlockedID, userID,
	).Error; err != nil {
		t.Fatalf("insert membership: %v", err)
	}

	tKey, err := st.CreateTeamByokKey(ctx, acctID, "owner@blocked.test", "openai", "blocked-team-key", "", "sk-blocked-team-secret")
	if err != nil {
		t.Fatalf("CreateTeamByokKey: %v", err)
	}
	if _, err := st.UnsealTeamByokKey(ctx, acctID, tKey.ID); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("UnsealTeamByokKey(blocked acct) err=%v want ErrAccountBlocked", err)
	}

	uKeyBlockedAcct, err := st.CreateUserByokKey(ctx, acctID, "01J00000000000000000USR002", "openai", "blocked-acct-user-key", "", "sk-blocked-user-secret")
	if err != nil {
		t.Fatalf("CreateUserByokKey(blocked acct): %v", err)
	}
	if _, err := st.UnsealUserByokKey(ctx, acctID, "01J00000000000000000USR002", uKeyBlockedAcct.ID); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("UnsealUserByokKey(blocked acct) err=%v want ErrAccountBlocked", err)
	}

	uKeyOrgMember, err := st.CreateUserByokKey(ctx, orgID, userID, "openai", "org-member-personal-blocked", "", "sk-personal-blocked-secret")
	if err != nil {
		t.Fatalf("CreateUserByokKey(org member): %v", err)
	}
	if _, err := st.UnsealUserByokKey(ctx, orgID, userID, uKeyOrgMember.ID); !errors.Is(err, inferencetiers.ErrAccountBlocked) {
		t.Fatalf("UnsealUserByokKey(personal workspace blocked) err=%v want ErrAccountBlocked", err)
	}
}
