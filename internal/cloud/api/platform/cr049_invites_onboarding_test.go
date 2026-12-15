package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

func seedBlockedPlanForTest(t *testing.T, env *platformAdminTestEnv) {
	t.Helper()
	ctx := context.Background()
	if err := corestore.EnsureOnboardingSchema(ctx, env.store.DB()); err != nil {
		t.Fatalf("EnsureOnboardingSchema: %v", err)
	}
	if err := env.plans.Put(ctx, computers.Plan{
		ID:   "team",
		Name: "Team",
		Entitlements: computers.JSON(`{
			"description":"Team workspace plan",
			"kind":"org",
			"tier":"team",
			"price_cents":9900,
			"currency":"USD",
			"billing_interval":"month",
			"status":"active",
			"is_default":false,
			"is_public":true,
			"max_seats":25,
			"max_bots":25,
			"max_companions":10,
			"max_always_on":5,
			"computer_hours_per_mo":500,
			"max_routines_per_bot":50,
			"monthly_token_limit":10000000,
			"monthly_spend_limit_usd":500,
			"inference_credit_usd":50,
			"storage_gb":100,
			"allowed_sizes":["small","standard","large"],
			"allowed_providers":["docker","e2b","fly"],
			"hugo_inference_enabled":true
		}`),
	}); err != nil {
		t.Fatalf("seed team plan: %v", err)
	}
	if err := env.plans.Put(ctx, computers.Plan{
		ID:   corestore.BlockedPlanID,
		Name: corestore.BlockedPlanName,
		Entitlements: computers.JSON(`{
			"description":"Blocked or deactivated account with zero active quotas.",
			"kind":"individual",
			"tier":"blocked",
			"price_cents":0,
			"currency":"USD",
			"billing_interval":"month",
			"status":"active",
			"is_default":false,
			"is_public":false,
			"system_protected":true,
			"max_seats":1,
			"max_bots":0,
			"max_companions":0,
			"max_always_on":0,
			"computer_hours_per_mo":0,
			"max_routines_per_bot":0,
			"monthly_token_limit":0,
			"monthly_spend_limit_usd":0,
			"inference_credit_usd":0,
			"storage_gb":0,
			"allowed_sizes":[],
			"allowed_providers":[],
			"hugo_inference_enabled":false
		}`),
	}); err != nil {
		t.Fatalf("seed blocked plan: %v", err)
	}
}

// TestCR049_AC1_AC3_InviteLifecycleAndCasbinAllowDeny covers CR-049 AC1 & AC3:
// email-tracked INVITED users with per-invite plan assignment, list/filter/update/resend/revoke/re-invite,
// and Casbin allow/deny authorization.
func TestCR049_AC1_AC3_InviteLifecycleAndCasbinAllowDeny(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	seedBlockedPlanForTest(t, env)

	// Casbin deny checks: tenant owner/member -> 403; anonymous -> 401.
	for _, tc := range []struct {
		name    string
		persona string
		want    int
	}{
		{"anonymous_list", "", http.StatusUnauthorized},
		{"owner_list", "owner@acme.test", http.StatusForbidden},
		{"member_list", "member@acme.test", http.StatusForbidden},
	} {
		_, rec := env.do(http.MethodGet, "/api/v1/platform/invites", tc.persona, nil, nil)
		if rec.Code != tc.want {
			t.Fatalf("%s: GET /platform/invites status=%d want %d body=%s", tc.name, rec.Code, tc.want, rec.Body.String())
		}
	}
	_, recDenyCreate := env.do(http.MethodPost, "/api/v1/platform/invites", "owner@acme.test",
		map[string]string{"Idempotency-Key": "cr049-deny-create"},
		map[string]any{"email": "blocked.caller@acme.test", "plan_id": "pro"})
	if recDenyCreate.Code != http.StatusForbidden {
		t.Fatalf("owner POST /platform/invites status=%d want 403 body=%s", recDenyCreate.Code, recDenyCreate.Body.String())
	}

	// Platform Admin invites user by email with Pro plan.
	_, recCreate := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-invite-001"},
		map[string]any{
			"email":        "Invited.Alice@Acme.Test",
			"display_name": "Alice Invited",
			"plan_id":      "pro",
			"note":         "VIP early access",
		})
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("POST /platform/invites status=%d want 201 body=%s", recCreate.Code, recCreate.Body.String())
	}
	var created gen.PlatformUserInvite
	if err := json.Unmarshal(recCreate.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode invite: %v", err)
	}
	if string(created.Email) != "invited.alice@acme.test" || created.PlanId != "pro" || created.Status != gen.PlatformUserInviteStatusPending {
		t.Fatalf("unexpected created invite: %+v", created)
	}

	// Duplicate pending invite -> 409 Conflict.
	_, recDup := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-invite-dup"},
		map[string]any{"email": "invited.alice@acme.test", "plan_id": "team"})
	if recDup.Code != http.StatusConflict {
		t.Fatalf("duplicate invite status=%d want 409 body=%s", recDup.Code, recDup.Body.String())
	}

	// GET /api/v1/platform/users?status=invited shows INVITED user with assigned invite plan.
	_, recUsers := env.do(http.MethodGet, "/api/v1/platform/users?status=invited", "operator@hugo.test", nil, nil)
	if recUsers.Code != http.StatusOK {
		t.Fatalf("GET /platform/users?status=invited status=%d body=%s", recUsers.Code, recUsers.Body.String())
	}
	var userList gen.PlatformUserList
	if err := json.Unmarshal(recUsers.Body.Bytes(), &userList); err != nil {
		t.Fatalf("decode user list: %v", err)
	}
	foundInvited := false
	for _, u := range userList.Items {
		if string(u.Email) == "invited.alice@acme.test" {
			foundInvited = true
			if u.Status != "invited" || u.InvitedPlanId == nil || *u.InvitedPlanId != "pro" || u.InviteId == nil || *u.InviteId != created.Id {
				t.Fatalf("unexpected invited user projection: %+v", u)
			}
		}
	}
	if !foundInvited {
		t.Fatalf("invited.alice@acme.test missing from GET /platform/users?status=invited: %+v", userList.Items)
	}

	// Update pending invite plan -> team + resend.
	_, recPatch := env.do(http.MethodPatch, "/api/v1/platform/invites/"+created.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-invite-patch-001"},
		map[string]any{"plan_id": "team", "resend": true, "note": "Upgraded invite"})
	if recPatch.Code != http.StatusOK {
		t.Fatalf("PATCH /platform/invites status=%d body=%s", recPatch.Code, recPatch.Body.String())
	}
	var patched gen.PlatformUserInvite
	if err := json.Unmarshal(recPatch.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode patched invite: %v", err)
	}
	if patched.PlanId != "team" {
		t.Fatalf("patched plan_id=%q want team", patched.PlanId)
	}

	// Revoke invite -> status revoked & user disabled.
	_, recRev := env.do(http.MethodDelete, "/api/v1/platform/invites/"+created.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-invite-revoke-001"}, nil)
	if recRev.Code != http.StatusOK {
		t.Fatalf("DELETE /platform/invites status=%d body=%s", recRev.Code, recRev.Body.String())
	}
	var revoked gen.PlatformUserInvite
	if err := json.Unmarshal(recRev.Body.Bytes(), &revoked); err != nil {
		t.Fatalf("decode revoked invite: %v", err)
	}
	if revoked.Status != gen.PlatformUserInviteStatusRevoked {
		t.Fatalf("revoked status=%q want revoked", revoked.Status)
	}
	var dbUserStatus string
	if err := env.store.DB().Table("users").Select("status").Where("id = ?", created.UserId).Scan(&dbUserStatus).Error; err != nil {
		t.Fatalf("query user status: %v", err)
	}
	if dbUserStatus != "disabled" {
		t.Fatalf("user status after revoke=%q want disabled", dbUserStatus)
	}

	// Re-invite revoked email -> returns to pending & invited status with new plan.
	_, recReinv := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-invite-reinvite-001"},
		map[string]any{"email": "invited.alice@acme.test", "plan_id": "pro"})
	if recReinv.Code != http.StatusCreated {
		t.Fatalf("re-invite status=%d want 201 body=%s", recReinv.Code, recReinv.Body.String())
	}
}

// TestCR049_AC2_OnboardingDefaultPlansAndSystemProtectedBlockedPlan covers CR-049 AC2 & AC4:
// GET/PUT /api/v1/platform/settings/onboarding (including setting blocked as default),
// Casbin allow/deny, and system_protected invariants on `blocked` plan.
func TestCR049_AC2_OnboardingDefaultPlansAndSystemProtectedBlockedPlan(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	seedBlockedPlanForTest(t, env)

	// Non-operator denied (403); anonymous denied (401).
	_, recAnon := env.do(http.MethodGet, "/api/v1/platform/settings/onboarding", "", nil, nil)
	if recAnon.Code != http.StatusUnauthorized {
		t.Fatalf("anon GET onboarding status=%d want 401", recAnon.Code)
	}
	_, recOwner := env.do(http.MethodGet, "/api/v1/platform/settings/onboarding", "owner@acme.test", nil, nil)
	if recOwner.Code != http.StatusForbidden {
		t.Fatalf("owner GET onboarding status=%d want 403", recOwner.Code)
	}
	_, recOwnerPut := env.do(http.MethodPut, "/api/v1/platform/settings/onboarding", "owner@acme.test",
		map[string]string{"Idempotency-Key": "cr049-onb-deny"},
		map[string]any{"default_signup_plan_id": "blocked", "default_jit_plan_id": "blocked"})
	if recOwnerPut.Code != http.StatusForbidden {
		t.Fatalf("owner PUT onboarding status=%d want 403", recOwnerPut.Code)
	}

	// Default settings return free / free.
	_, recGet := env.do(http.MethodGet, "/api/v1/platform/settings/onboarding", "operator@hugo.test", nil, nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("operator GET onboarding status=%d body=%s", recGet.Code, recGet.Body.String())
	}
	var got gen.PlatformOnboardingSettings
	if err := json.Unmarshal(recGet.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode onboarding settings: %v", err)
	}
	if got.DefaultSignupPlanId != "free" || got.DefaultJitPlanId != "free" {
		t.Fatalf("unexpected default onboarding settings: %+v", got)
	}

	// Update defaults to blocked (signup) and pro (JIT).
	_, recPut := env.do(http.MethodPut, "/api/v1/platform/settings/onboarding", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-onb-put-001"},
		map[string]any{
			"default_signup_plan_id": "blocked",
			"default_jit_plan_id":    "pro",
			"reason":                 "Gate uninvited signups pending admin approval",
		})
	if recPut.Code != http.StatusOK {
		t.Fatalf("operator PUT onboarding status=%d body=%s", recPut.Code, recPut.Body.String())
	}
	var updated gen.PlatformOnboardingSettings
	if err := json.Unmarshal(recPut.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated onboarding settings: %v", err)
	}
	if updated.DefaultSignupPlanId != "blocked" || updated.DefaultJitPlanId != "pro" || updated.Version < 2 {
		t.Fatalf("unexpected updated onboarding settings: %+v", updated)
	}

	// Unknown plan rejected with 422.
	_, recBad := env.do(http.MethodPut, "/api/v1/platform/settings/onboarding", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-onb-bad"},
		map[string]any{"default_signup_plan_id": "nonexistent", "default_jit_plan_id": "free"})
	if recBad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unknown plan PUT status=%d want 422 body=%s", recBad.Code, recBad.Body.String())
	}

	// System-protected blocked plan refuses archiving (409) and enabling quotas (422).
	_, recArchive := env.do(http.MethodPatch, "/api/v1/platform/plans/blocked", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-archive-blocked"},
		map[string]any{"status": "archived", "reason": "attempt archive"})
	if recArchive.Code != http.StatusConflict {
		t.Fatalf("archive blocked plan status=%d want 409 body=%s", recArchive.Code, recArchive.Body.String())
	}
	_, recQuotas := env.do(http.MethodPatch, "/api/v1/platform/plans/blocked", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-quotas-blocked"},
		map[string]any{"quotas": map[string]any{"max_bots": 5, "hugo_inference_enabled": true}, "reason": "attempt enable"})
	if recQuotas.Code != http.StatusUnprocessableEntity {
		t.Fatalf("enable quotas on blocked plan status=%d want 422 body=%s", recQuotas.Code, recQuotas.Body.String())
	}
}

// TestCR049_AC4_InstantBlockAndRestoreUserAccount covers CR-049 AC4:
// Platform Admin places an individual user onto the `blocked` plan at any time and
// restores them back to an active plan.
func TestCR049_AC4_InstantBlockAndRestoreUserAccount(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	seedBlockedPlanForTest(t, env)

	// Create an individual user on the `pro` plan.
	_, recCreate := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-ind-create"},
		map[string]any{
			"email":           "solo.blocktest@acme.test",
			"display_name":    "Solo User",
			"membership_type": "individual",
			"plan_id":         "pro",
		})
	if recCreate.Code != http.StatusCreated {
		t.Fatalf("create individual user status=%d body=%s", recCreate.Code, recCreate.Body.String())
	}
	var solo gen.PlatformUser
	if err := json.Unmarshal(recCreate.Body.Bytes(), &solo); err != nil {
		t.Fatalf("decode solo user: %v", err)
	}
	if solo.PrimaryPlanId == nil || *solo.PrimaryPlanId != "pro" || solo.AccountBlocked == nil || *solo.AccountBlocked {
		t.Fatalf("expected solo user on pro plan unblocked, got %+v", solo)
	}

	// Place onto `blocked` plan at any time.
	_, recBlock := env.do(http.MethodPatch, "/api/v1/platform/users/"+solo.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-ind-block"},
		map[string]any{"plan_id": "blocked"})
	if recBlock.Code != http.StatusOK {
		t.Fatalf("block user status=%d body=%s", recBlock.Code, recBlock.Body.String())
	}
	var blockedUser gen.PlatformUser
	if err := json.Unmarshal(recBlock.Body.Bytes(), &blockedUser); err != nil {
		t.Fatalf("decode blocked user: %v", err)
	}
	if blockedUser.PrimaryPlanId == nil || *blockedUser.PrimaryPlanId != "blocked" || blockedUser.AccountBlocked == nil || !*blockedUser.AccountBlocked {
		t.Fatalf("expected blocked plan & account_blocked=true, got %+v", blockedUser)
	}
	if blockedUser.Status != corestore.UserStatusActive {
		t.Fatalf("blocking onto blocked plan must keep users.status=active (not 401 auth lockout), got %q", blockedUser.Status)
	}

	// Restore onto `pro` plan.
	_, recRestore := env.do(http.MethodPatch, "/api/v1/platform/users/"+solo.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-ind-restore"},
		map[string]any{"plan_id": "pro"})
	if recRestore.Code != http.StatusOK {
		t.Fatalf("restore user status=%d body=%s", recRestore.Code, recRestore.Body.String())
	}
	var restored gen.PlatformUser
	if err := json.Unmarshal(recRestore.Body.Bytes(), &restored); err != nil {
		t.Fatalf("decode restored user: %v", err)
	}
	if restored.PrimaryPlanId == nil || *restored.PrimaryPlanId != "pro" || restored.AccountBlocked == nil || *restored.AccountBlocked {
		t.Fatalf("expected restored pro plan & account_blocked=false, got %+v", restored)
	}
	if restored.Status != corestore.UserStatusActive {
		t.Fatalf("expected restored user status=active, got %q", restored.Status)
	}
}

// TestCR049_AC4_OrgMemberEditAndBlockRestoreWithout409OrPlanClobber covers Bugbot Round 1
// regressions for org-only and dual-membership users:
//   - Editing display_name / status on org-only and dual-membership users omits plan_id and
//     succeeds without 409 Conflict or clobbering the dual-membership user's personal plan.
//   - Clicking Block (`plan_id: "blocked"`) and Restore (`plan_id: "free"`) on an org-only
//     user auto-provisions/updates their personal workspace without 409 Conflict, keeps
//     `users.status == "active"`, sets `account_blocked == true`, and leaves the shared
//     organization's plan and sibling org members untouched.
//   - Restoring a suspended/disabled user onto an active plan restores `status == "active"`,
//     while updating an `INVITED` user's plan preserves `status == "invited"`.
func TestCR049_AC4_OrgMemberEditAndBlockRestoreWithout409OrPlanClobber(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)
	seedBlockedPlanForTest(t, env)

	// Set Acme org plan to `team` so it differs from individual `pro` / `free`.
	if err := env.store.DB().WithContext(ctx).Table("accounts").
		Where("id = ?", acmeAccountID).
		Update("plan_id", "team").Error; err != nil {
		t.Fatalf("set acme plan_id=team: %v", err)
	}

	// 1. Create an org-only member in Acme (`plan_id = team`, no personal workspace).
	_, recOrgOnly := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-orgonly-create"},
		map[string]any{
			"email":           "orgonly.member@acme.test",
			"display_name":    "Org Only User",
			"membership_type": "member",
			"account_id":      acmeAccountID,
			"role":            "member",
		})
	if recOrgOnly.Code != http.StatusCreated {
		t.Fatalf("create org-only user status=%d body=%s", recOrgOnly.Code, recOrgOnly.Body.String())
	}
	var orgOnly gen.PlatformUser
	if err := json.Unmarshal(recOrgOnly.Body.Bytes(), &orgOnly); err != nil {
		t.Fatalf("decode orgOnly: %v", err)
	}

	// Editing display_name only on org-only user succeeds without 409 and does not create
	// a personal workspace.
	_, recRename := env.do(http.MethodPatch, "/api/v1/platform/users/"+orgOnly.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-orgonly-rename"},
		map[string]any{"display_name": "Org Only Renamed"})
	if recRename.Code != http.StatusOK {
		t.Fatalf("rename org-only user status=%d want 200 body=%s", recRename.Code, recRename.Body.String())
	}
	var renamedOrgOnly gen.PlatformUser
	if err := json.Unmarshal(recRename.Body.Bytes(), &renamedOrgOnly); err != nil {
		t.Fatalf("decode renamedOrgOnly: %v", err)
	}
	if renamedOrgOnly.DisplayName != "Org Only Renamed" || len(renamedOrgOnly.Memberships) != 1 {
		t.Fatalf("unexpected renamed org-only user: %+v", renamedOrgOnly)
	}

	// Blocking org-only user with `plan_id: "blocked"` succeeds without 409, keeps
	// users.status = "active", marks account_blocked = true, and leaves Acme on "team".
	_, recBlockOrgOnly := env.do(http.MethodPatch, "/api/v1/platform/users/"+orgOnly.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-orgonly-block"},
		map[string]any{"plan_id": "blocked"})
	if recBlockOrgOnly.Code != http.StatusOK {
		t.Fatalf("block org-only user status=%d want 200 body=%s", recBlockOrgOnly.Code, recBlockOrgOnly.Body.String())
	}
	var blockedOrgOnly gen.PlatformUser
	if err := json.Unmarshal(recBlockOrgOnly.Body.Bytes(), &blockedOrgOnly); err != nil {
		t.Fatalf("decode blockedOrgOnly: %v", err)
	}
	if blockedOrgOnly.Status != corestore.UserStatusActive {
		t.Fatalf("blocked org-only status=%q want active", blockedOrgOnly.Status)
	}
	if blockedOrgOnly.AccountBlocked == nil || !*blockedOrgOnly.AccountBlocked {
		t.Fatalf("expected account_blocked=true for blocked org-only user, got %+v", blockedOrgOnly)
	}
	if !env.store.HasBlockedPersonalAccount(ctx, orgOnly.Id) {
		t.Fatalf("expected HasBlockedPersonalAccount=true for blocked org-only user")
	}
	if env.store.HasBlockedPersonalAccount(ctx, acmeOwnerID) {
		t.Fatalf("blocking org-only member must not mark sibling org owner as blocked")
	}
	acmeAcct, err := env.store.Accounts().Get(ctx, acmeAccountID)
	if err != nil || acmeAcct.PlanID != "team" {
		t.Fatalf("shared org acme plan_id=%q err=%v want team", acmeAcct.PlanID, err)
	}

	// Restoring org-only user clears account_blocked without 409.
	_, recRestoreOrgOnly := env.do(http.MethodPatch, "/api/v1/platform/users/"+orgOnly.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-orgonly-restore"},
		map[string]any{"plan_id": "free"})
	if recRestoreOrgOnly.Code != http.StatusOK {
		t.Fatalf("restore org-only user status=%d want 200 body=%s", recRestoreOrgOnly.Code, recRestoreOrgOnly.Body.String())
	}
	var restoredOrgOnly gen.PlatformUser
	if err := json.Unmarshal(recRestoreOrgOnly.Body.Bytes(), &restoredOrgOnly); err != nil {
		t.Fatalf("decode restoredOrgOnly: %v", err)
	}
	if restoredOrgOnly.AccountBlocked == nil || *restoredOrgOnly.AccountBlocked {
		t.Fatalf("expected account_blocked=false after restore, got %+v", restoredOrgOnly)
	}
	if env.store.HasBlockedPersonalAccount(ctx, orgOnly.Id) {
		t.Fatalf("expected HasBlockedPersonalAccount=false after restore")
	}

	// 2. Dual-membership user: personal workspace on `pro` + org membership in Acme (`team`).
	_, recDual := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-dual-create"},
		map[string]any{
			"email":           "dual.member@acme.test",
			"display_name":    "Dual User",
			"membership_type": "individual",
			"plan_id":         "pro",
		})
	if recDual.Code != http.StatusCreated {
		t.Fatalf("create dual user status=%d body=%s", recDual.Code, recDual.Body.String())
	}
	var dual gen.PlatformUser
	if err := json.Unmarshal(recDual.Body.Bytes(), &dual); err != nil {
		t.Fatalf("decode dual: %v", err)
	}
	dualPersonalAcctID := *dual.PrimaryAccountId

	_, recAssign := env.do(http.MethodPut, "/api/v1/platform/users/"+dual.Id+"/membership", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-dual-assign"},
		map[string]any{
			"membership_type": "member",
			"account_id":      acmeAccountID,
			"role":            "member",
		})
	if recAssign.Code != http.StatusOK {
		t.Fatalf("assign dual user to acme status=%d body=%s", recAssign.Code, recAssign.Body.String())
	}

	// Editing display_name only on dual-membership user must NOT overwrite personal plan `pro`.
	_, recDualEdit := env.do(http.MethodPatch, "/api/v1/platform/users/"+dual.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-dual-edit"},
		map[string]any{"display_name": "Dual User Renamed"})
	if recDualEdit.Code != http.StatusOK {
		t.Fatalf("edit dual user status=%d body=%s", recDualEdit.Code, recDualEdit.Body.String())
	}
	personalAcct, err := env.store.Accounts().Get(ctx, dualPersonalAcctID)
	if err != nil || personalAcct.PlanID != "pro" {
		t.Fatalf("dual user personal plan_id=%q err=%v want pro preserved", personalAcct.PlanID, err)
	}

	// 3. Restoring a suspended user onto an active plan restores status=active, while
	// updating an INVITED user's plan never unlocks INVITED status.
	_, recSuspend := env.do(http.MethodPatch, "/api/v1/platform/users/"+dual.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-dual-suspend"},
		map[string]any{"status": "suspended"})
	if recSuspend.Code != http.StatusOK {
		t.Fatalf("suspend dual user status=%d body=%s", recSuspend.Code, recSuspend.Body.String())
	}
	_, recUnsuspend := env.do(http.MethodPatch, "/api/v1/platform/users/"+dual.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-dual-unsuspend"},
		map[string]any{"plan_id": "free"})
	if recUnsuspend.Code != http.StatusOK {
		t.Fatalf("restore suspended user status=%d body=%s", recUnsuspend.Code, recUnsuspend.Body.String())
	}
	var unsuspended gen.PlatformUser
	if err := json.Unmarshal(recUnsuspend.Body.Bytes(), &unsuspended); err != nil {
		t.Fatalf("decode unsuspended: %v", err)
	}
	if unsuspended.Status != corestore.UserStatusActive {
		t.Fatalf("restoring suspended user onto active plan status=%q want active", unsuspended.Status)
	}

	_, recInv := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-inv-lock-check"},
		map[string]any{"email": "locked.invite@acme.test", "plan_id": "blocked"})
	if recInv.Code != http.StatusCreated {
		t.Fatalf("create invite status=%d body=%s", recInv.Code, recInv.Body.String())
	}
	var createdInv gen.PlatformUserInvite
	if err := json.Unmarshal(recInv.Body.Bytes(), &createdInv); err != nil {
		t.Fatalf("decode createdInv: %v", err)
	}
	_, recInvPatch := env.do(http.MethodPatch, "/api/v1/platform/users/"+createdInv.UserId, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-inv-plan-patch"},
		map[string]any{"plan_id": "free"})
	if recInvPatch.Code != http.StatusOK {
		t.Fatalf("patch invited user plan status=%d body=%s", recInvPatch.Code, recInvPatch.Body.String())
	}
	var stillInvited gen.PlatformUser
	if err := json.Unmarshal(recInvPatch.Body.Bytes(), &stillInvited); err != nil {
		t.Fatalf("decode stillInvited: %v", err)
	}
	if stillInvited.Status != corestore.UserStatusInvited {
		t.Fatalf("invited user status=%q want invited preserved", stillInvited.Status)
	}
	if stillInvited.InvitedPlanId == nil || *stillInvited.InvitedPlanId != "free" {
		t.Fatalf("expected invited_plan_id=free, got %+v", stillInvited)
	}

	// Verify 0 WARN / 0 ERROR logs emitted throughout all flows.
	for _, line := range strings.Split(strings.TrimSpace(env.logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			t.Fatalf("unexpected WARN/ERROR log: %s", line)
		}
	}
}
