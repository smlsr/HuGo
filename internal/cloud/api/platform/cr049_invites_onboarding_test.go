package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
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
	if blk, blkErr := env.store.HasBlockedPersonalAccount(ctx, orgOnly.Id); blkErr != nil || !blk {
		t.Fatalf("expected HasBlockedPersonalAccount=true for blocked org-only user, got (%v, %v)", blk, blkErr)
	}
	if blk, blkErr := env.store.HasBlockedPersonalAccount(ctx, acmeOwnerID); blkErr != nil || blk {
		t.Fatalf("blocking org-only member must not mark sibling org owner as blocked, got (%v, %v)", blk, blkErr)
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
	if blk, blkErr := env.store.HasBlockedPersonalAccount(ctx, orgOnly.Id); blkErr != nil || blk {
		t.Fatalf("expected HasBlockedPersonalAccount=false after restore, got (%v, %v)", blk, blkErr)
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

// TestCR049_ShardB_InvitesAndBlockedPlanGuards verifies Shard B fixes:
//   - Re-inviting a previously revoked email whose user is now `active`,
//     `suspended`, or a real onboarded `disabled` user returns 409 Conflict
//     without demoting users.status to `invited`.
//   - UpdatePlatformUserInvite rejects empty/whitespace plan_id with 422 `/plan_id`.
//   - System-protected `blocked` plan invariants cannot be bypassed via PutPlan,
//     CreatePlatformPlan, or remaining UpdatePlatformPlan quota fields
//     (`max_routines_per_bot`, `storage_gb`, `allowed_sizes`, `allowed_providers`).
func TestCR049_ShardB_InvitesAndBlockedPlanGuards(t *testing.T) {
	env := setupPlatformAdminTestEnv(t)
	seedBlockedPlanForTest(t, env)

	// 1. Invite -> revoke -> user becomes active -> re-invite MUST return 409 without demoting status.
	_, recInv := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-inv-1"},
		map[string]any{"email": "reinvite.active@acme.test", "plan_id": "pro"})
	if recInv.Code != http.StatusCreated {
		t.Fatalf("create invite status=%d want 201 body=%s", recInv.Code, recInv.Body.String())
	}
	var inv gen.PlatformUserInvite
	if err := json.Unmarshal(recInv.Body.Bytes(), &inv); err != nil {
		t.Fatalf("decode invite: %v", err)
	}

	// Empty/whitespace plan_id on PATCH /platform/invites/{id} returns 422 `/plan_id`.
	_, recBlankPlan := env.do(http.MethodPatch, "/api/v1/platform/invites/"+inv.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-inv-blank-plan"},
		map[string]any{"plan_id": "   "})
	if recBlankPlan.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH invite blank plan_id status=%d want 422 body=%s", recBlankPlan.Code, recBlankPlan.Body.String())
	}
	var blankProb httpx.Problem
	if err := json.Unmarshal(recBlankPlan.Body.Bytes(), &blankProb); err != nil || blankProb.Pointer != "/plan_id" {
		t.Fatalf("blank plan_id problem=%+v want pointer=/plan_id", blankProb)
	}

	// Revoke invite, then activate the user row as if they joined via SSO/signup.
	_, recRev := env.do(http.MethodDelete, "/api/v1/platform/invites/"+inv.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-inv-rev"}, nil)
	if recRev.Code != http.StatusOK {
		t.Fatalf("revoke invite status=%d want 200 body=%s", recRev.Code, recRev.Body.String())
	}
	if err := env.store.DB().Table("users").Where("id = ?", inv.UserId).Update("status", corestore.UserStatusActive).Error; err != nil {
		t.Fatalf("promote user to active: %v", err)
	}

	_, recReinvActive := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-reinv-active"},
		map[string]any{"email": "reinvite.active@acme.test", "plan_id": "free"})
	if recReinvActive.Code != http.StatusConflict {
		t.Fatalf("re-invite active user status=%d want 409 body=%s", recReinvActive.Code, recReinvActive.Body.String())
	}
	var statusAfter string
	if err := env.store.DB().Table("users").Select("status").Where("id = ?", inv.UserId).Scan(&statusAfter).Error; err != nil {
		t.Fatalf("query user status: %v", err)
	}
	if statusAfter != corestore.UserStatusActive {
		t.Fatalf("active user status=%q want active preserved", statusAfter)
	}

	// Suspended user also returns 409 without demotion.
	if err := env.store.DB().Table("users").Where("id = ?", inv.UserId).Update("status", corestore.UserStatusSuspended).Error; err != nil {
		t.Fatalf("set user suspended: %v", err)
	}
	_, recReinvSusp := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-reinv-susp"},
		map[string]any{"email": "reinvite.active@acme.test", "plan_id": "free"})
	if recReinvSusp.Code != http.StatusConflict {
		t.Fatalf("re-invite suspended user status=%d want 409 body=%s", recReinvSusp.Code, recReinvSusp.Body.String())
	}

	// Disabled enterprise SSO user (non-empty idp_subject) also returns 409 on re-invite.
	if err := env.store.DB().Table("users").Where("id = ?", inv.UserId).Updates(map[string]any{
		"status":      corestore.UserStatusDisabled,
		"idp":         "okta",
		"idp_subject": "okta-sub-12345",
	}).Error; err != nil {
		t.Fatalf("set disabled SSO user: %v", err)
	}
	_, recReinvSSO := env.do(http.MethodPost, "/api/v1/platform/invites", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-reinv-sso"},
		map[string]any{"email": "reinvite.active@acme.test", "plan_id": "free"})
	if recReinvSSO.Code != http.StatusConflict {
		t.Fatalf("re-invite disabled SSO user status=%d want 409 body=%s", recReinvSSO.Code, recReinvSSO.Body.String())
	}

	// 2. CreatePlatformPlan with slug="blocked" rejected with 422 `/slug`.
	_, recCreateBlocked := env.do(http.MethodPost, "/api/v1/platform/plans", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-create-blocked"},
		map[string]any{
			"slug":         "blocked",
			"display_name": "Fake Blocked",
			"kind":         "personal",
			"reason":       "attempt reserved slug",
			"quotas": map[string]any{
				"max_bots": 5, "max_seats": 1, "max_companions": 1,
				"max_always_on": 0, "allowed_sizes": []string{"small"}, "allowed_providers": []string{"local"},
				"computer_hours_per_mo": 10, "max_routines_per_bot": 1, "storage_gb": 1,
			},
		})
	if recCreateBlocked.Code != http.StatusUnprocessableEntity {
		t.Fatalf("POST /platform/plans slug=blocked status=%d want 422 body=%s", recCreateBlocked.Code, recCreateBlocked.Body.String())
	}

	// 3. PutPlan (`PUT /api/v1/admin/plans/blocked`) rejects archiving, non-zero quotas, and clearing system_protected.
	putBlockedCases := []struct {
		name       string
		key        string
		ent        map[string]any
		wantStatus int
	}{
		{name: "archive_via_put", key: "cr049-sb-put-1", ent: map[string]any{"_meta": map[string]any{"status": "archived"}}, wantStatus: http.StatusConflict},
		{name: "clear_system_protected", key: "cr049-sb-put-2", ent: map[string]any{"system_protected": false}, wantStatus: http.StatusUnprocessableEntity},
		{name: "enable_bots_via_put", key: "cr049-sb-put-3", ent: map[string]any{"max_bots": 3}, wantStatus: http.StatusUnprocessableEntity},
		{name: "enable_sizes_via_put", key: "cr049-sb-put-4", ent: map[string]any{"allowed_sizes": []string{"small"}}, wantStatus: http.StatusUnprocessableEntity},
	}
	for _, tc := range putBlockedCases {
		_, rec := env.do(http.MethodPut, "/api/v1/admin/plans/blocked", "operator@hugo.test",
			map[string]string{"Idempotency-Key": tc.key},
			map[string]any{"name": "Blocked / Deactivated", "entitlements": tc.ent})
		if rec.Code != tc.wantStatus {
			t.Fatalf("%s: PUT /admin/plans/blocked status=%d want %d body=%s", tc.name, rec.Code, tc.wantStatus, rec.Body.String())
		}
	}

	// Valid PUT /admin/plans/blocked with empty entitlements object MUST stamp top-level
	// fail-closed flags so computerPlanToPlatformPlan never falls back to permissive defaults.
	_, recPutEmpty := env.do(http.MethodPut, "/api/v1/admin/plans/blocked", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-sb-put-empty-safe"},
		map[string]any{"name": "Blocked / Deactivated", "entitlements": map[string]any{}})
	if recPutEmpty.Code != http.StatusOK {
		t.Fatalf("valid PUT /admin/plans/blocked status=%d want 200 body=%s", recPutEmpty.Code, recPutEmpty.Body.String())
	}
	_, recPlansAfterPut := env.do(http.MethodGet, "/api/v1/platform/plans", "operator@hugo.test", nil, nil)
	if recPlansAfterPut.Code != http.StatusOK {
		t.Fatalf("GET /platform/plans status=%d body=%s", recPlansAfterPut.Code, recPlansAfterPut.Body.String())
	}
	var plansList gen.PlatformPlanListResponse
	if err := json.Unmarshal(recPlansAfterPut.Body.Bytes(), &plansList); err != nil {
		t.Fatalf("decode plansList: %v", err)
	}
	foundBlockedPlan := false
	for _, p := range plansList.Items {
		if p.Id == corestore.BlockedPlanID {
			foundBlockedPlan = true
			if p.IsPublic || p.IsDefault || p.Status != gen.PlatformPlanStatusActive ||
				p.SystemProtected == nil || !*p.SystemProtected ||
				p.Quotas.HugoInferenceEnabled || p.Quotas.MaxRoutinesPerBot != 0 || p.Quotas.MaxBots != 0 {
				t.Fatalf("PUT /admin/plans/blocked leaked permissive defaults: %+v", p)
			}
		}
	}
	if !foundBlockedPlan {
		t.Fatalf("blocked plan missing after PUT /admin/plans/blocked")
	}

	// 4. PATCH /api/v1/platform/plans/blocked rejects MaxRoutinesPerBot, StorageGb, AllowedSizes, AllowedProviders.
	patchQuotaCases := []struct {
		name   string
		key    string
		quotas map[string]any
	}{
		{name: "max_routines_per_bot", key: "cr049-sb-pq-1", quotas: map[string]any{"max_bots": 0, "max_seats": 1, "max_companions": 0, "max_always_on": 0, "allowed_sizes": []string{}, "allowed_providers": []string{}, "computer_hours_per_mo": 0, "max_routines_per_bot": 2, "storage_gb": 0}},
		{name: "storage_gb", key: "cr049-sb-pq-2", quotas: map[string]any{"max_bots": 0, "max_seats": 1, "max_companions": 0, "max_always_on": 0, "allowed_sizes": []string{}, "allowed_providers": []string{}, "computer_hours_per_mo": 0, "max_routines_per_bot": 0, "storage_gb": 5}},
		{name: "allowed_sizes", key: "cr049-sb-pq-3", quotas: map[string]any{"max_bots": 0, "max_seats": 1, "max_companions": 0, "max_always_on": 0, "allowed_sizes": []string{"small"}, "allowed_providers": []string{}, "computer_hours_per_mo": 0, "max_routines_per_bot": 0, "storage_gb": 0}},
		{name: "allowed_providers", key: "cr049-sb-pq-4", quotas: map[string]any{"max_bots": 0, "max_seats": 1, "max_companions": 0, "max_always_on": 0, "allowed_sizes": []string{}, "allowed_providers": []string{"local"}, "computer_hours_per_mo": 0, "max_routines_per_bot": 0, "storage_gb": 0}},
	}
	for _, tc := range patchQuotaCases {
		_, rec := env.do(http.MethodPatch, "/api/v1/platform/plans/blocked", "operator@hugo.test",
			map[string]string{"Idempotency-Key": tc.key},
			map[string]any{"reason": "attempt blocked quota leak", "quotas": tc.quotas})
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: PATCH /platform/plans/blocked status=%d want 422 body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}

	for _, line := range strings.Split(strings.TrimSpace(env.logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			t.Fatalf("unexpected WARN/ERROR log: %s", line)
		}
	}
}

// TestCR049_Round3_PersonalPlanBlockedAndStatusBlockedOrgRestore verifies that
// GET /api/v1/platform/users distinguishes `account_blocked` from
// `personal_plan_blocked` across status-blocked org-only members, status-blocked
// dual-membership users with paid personal plans, multi-org members with a
// blocked secondary org, and active org members whose personal workspace is on
// `blocked`, and that restoring status-blocked org members with `{"status":"active"}`
// never auto-provisions a personal workspace or overwrites a paid personal plan.
func TestCR049_Round3_PersonalPlanBlockedAndStatusBlockedOrgRestore(t *testing.T) {
	ctx := context.Background()
	env := setupPlatformAdminTestEnv(t)
	seedBlockedPlanForTest(t, env)

	if err := env.store.DB().WithContext(ctx).Table("accounts").
		Where("id = ?", acmeAccountID).
		Update("plan_id", "team").Error; err != nil {
		t.Fatalf("set acme plan_id=team: %v", err)
	}

	getUser := func(uid string) gen.PlatformUser {
		t.Helper()
		_, rec := env.do(http.MethodGet, "/api/v1/platform/users", "operator@hugo.test", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /platform/users status=%d body=%s", rec.Code, rec.Body.String())
		}
		var list gen.PlatformUserList
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("decode PlatformUserList: %v", err)
		}
		for _, item := range list.Items {
			if item.Id == uid {
				return item
			}
		}
		t.Fatalf("user %s not found in GET /platform/users", uid)
		return gen.PlatformUser{}
	}

	// 1. Status-blocked org-only member: GET reports account_blocked=true and
	// personal_plan_blocked=false; restoring via `{"status":"active"}` does NOT
	// auto-create a personal workspace.
	_, recOrgOnly := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-orgonly-create"},
		map[string]any{
			"email":           "r3.orgonly@acme.test",
			"display_name":    "R3 Org Only",
			"membership_type": "member",
			"account_id":      acmeAccountID,
			"role":            "member",
		})
	if recOrgOnly.Code != http.StatusCreated {
		t.Fatalf("create org-only status=%d body=%s", recOrgOnly.Code, recOrgOnly.Body.String())
	}
	var orgOnly gen.PlatformUser
	if err := json.Unmarshal(recOrgOnly.Body.Bytes(), &orgOnly); err != nil {
		t.Fatalf("decode orgOnly: %v", err)
	}
	_, recStatusBlock := env.do(http.MethodPatch, "/api/v1/platform/users/"+orgOnly.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-orgonly-statusblock"},
		map[string]any{"status": "blocked"})
	if recStatusBlock.Code != http.StatusOK {
		t.Fatalf("status-block org-only status=%d body=%s", recStatusBlock.Code, recStatusBlock.Body.String())
	}
	listedOrgOnly := getUser(orgOnly.Id)
	if listedOrgOnly.AccountBlocked == nil || !*listedOrgOnly.AccountBlocked {
		t.Fatalf("expected account_blocked=true for status-blocked org-only member, got %+v", listedOrgOnly)
	}
	if listedOrgOnly.PersonalPlanBlocked == nil || *listedOrgOnly.PersonalPlanBlocked {
		t.Fatalf("expected personal_plan_blocked=false for status-blocked org-only member, got %+v", listedOrgOnly)
	}

	_, recRestoreOrgOnly := env.do(http.MethodPatch, "/api/v1/platform/users/"+orgOnly.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-orgonly-restore"},
		map[string]any{"status": "active"})
	if recRestoreOrgOnly.Code != http.StatusOK {
		t.Fatalf("restore status-blocked org-only status=%d body=%s", recRestoreOrgOnly.Code, recRestoreOrgOnly.Body.String())
	}
	restoredOrgOnly := getUser(orgOnly.Id)
	if restoredOrgOnly.Status != corestore.UserStatusActive ||
		restoredOrgOnly.AccountBlocked == nil || *restoredOrgOnly.AccountBlocked ||
		restoredOrgOnly.PersonalPlanBlocked == nil || *restoredOrgOnly.PersonalPlanBlocked {
		t.Fatalf("unexpected restored org-only user: %+v", restoredOrgOnly)
	}
	if len(restoredOrgOnly.Memberships) != 1 || restoredOrgOnly.Memberships[0].AccountKind != gen.UserMembershipSummaryAccountKindOrg {
		t.Fatalf("restoring status-blocked org-only member must not auto-create a personal workspace, got memberships=%+v", restoredOrgOnly.Memberships)
	}

	// 2. Status-blocked dual-membership user (org=acme team + personal=pro):
	// GET reports account_blocked=true and personal_plan_blocked=false;
	// restoring via `{"status":"active"}` preserves personal plan `pro`.
	_, recDual := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-dual-create"},
		map[string]any{
			"email":           "r3.dual@acme.test",
			"display_name":    "R3 Dual Member",
			"membership_type": "individual",
			"plan_id":         "pro",
		})
	if recDual.Code != http.StatusCreated {
		t.Fatalf("create dual status=%d body=%s", recDual.Code, recDual.Body.String())
	}
	var dual gen.PlatformUser
	if err := json.Unmarshal(recDual.Body.Bytes(), &dual); err != nil {
		t.Fatalf("decode dual: %v", err)
	}
	dualPersonalAcctID := *dual.PrimaryAccountId
	_, recAssign := env.do(http.MethodPut, "/api/v1/platform/users/"+dual.Id+"/membership", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-dual-assign"},
		map[string]any{
			"membership_type": "member",
			"account_id":      acmeAccountID,
			"role":            "member",
		})
	if recAssign.Code != http.StatusOK {
		t.Fatalf("assign dual to acme status=%d body=%s", recAssign.Code, recAssign.Body.String())
	}
	_, recDualBlock := env.do(http.MethodPatch, "/api/v1/platform/users/"+dual.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-dual-statusblock"},
		map[string]any{"status": "blocked"})
	if recDualBlock.Code != http.StatusOK {
		t.Fatalf("status-block dual status=%d body=%s", recDualBlock.Code, recDualBlock.Body.String())
	}
	listedDual := getUser(dual.Id)
	if listedDual.AccountBlocked == nil || !*listedDual.AccountBlocked {
		t.Fatalf("expected account_blocked=true for status-blocked dual user, got %+v", listedDual)
	}
	if listedDual.PersonalPlanBlocked == nil || *listedDual.PersonalPlanBlocked {
		t.Fatalf("expected personal_plan_blocked=false for status-blocked dual user with pro personal plan, got %+v", listedDual)
	}
	_, recDualRestore := env.do(http.MethodPatch, "/api/v1/platform/users/"+dual.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-dual-restore"},
		map[string]any{"status": "active"})
	if recDualRestore.Code != http.StatusOK {
		t.Fatalf("restore status-blocked dual status=%d body=%s", recDualRestore.Code, recDualRestore.Body.String())
	}
	personalAcct, err := env.store.Accounts().Get(ctx, dualPersonalAcctID)
	if err != nil || personalAcct.PlanID != "pro" {
		t.Fatalf("restoring status-blocked dual member must preserve personal plan=pro, got plan=%q err=%v", personalAcct.PlanID, err)
	}

	// 3. Active multi-org member whose primary org (acme) is on `team` and whose
	// non-primary secondary org (`zeta-blocked`) is on `blocked` (personal plan NOT blocked):
	// user retains full runtime access in primary org, so GET reports account_blocked=false
	// and personal_plan_blocked=false. Meanwhile an active member whose PRIMARY org is
	// `zeta-blocked` reports account_blocked=true and personal_plan_blocked=false.
	_, recBlockedOrg := env.do(http.MethodPost, "/api/v1/platform/orgs", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-zeta-org"},
		map[string]any{
			"name":    "Zeta Blocked Org",
			"slug":    "zeta-blocked",
			"plan_id": corestore.BlockedPlanID,
		})
	if recBlockedOrg.Code != http.StatusCreated {
		t.Fatalf("create zeta-blocked org status=%d body=%s", recBlockedOrg.Code, recBlockedOrg.Body.String())
	}
	var zetaOrg struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(recBlockedOrg.Body.Bytes(), &zetaOrg); err != nil {
		t.Fatalf("decode zetaOrg: %v", err)
	}
	if err := env.store.DB().WithContext(ctx).Table("memberships").Create(&corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: zetaOrg.ID,
		UserID:    orgOnly.Id,
	}).Error; err != nil {
		t.Fatalf("add orgOnly membership in zeta-blocked: %v", err)
	}
	listedMultiOrg := getUser(orgOnly.Id)
	if listedMultiOrg.PrimaryPlanId == nil || *listedMultiOrg.PrimaryPlanId != "team" {
		t.Fatalf("expected primary org plan=team (acme sorts before zeta-blocked), got %+v", listedMultiOrg)
	}
	if listedMultiOrg.AccountBlocked == nil || *listedMultiOrg.AccountBlocked {
		t.Fatalf("expected account_blocked=false when only a non-primary secondary org is blocked, got %+v", listedMultiOrg)
	}
	if listedMultiOrg.PersonalPlanBlocked == nil || *listedMultiOrg.PersonalPlanBlocked {
		t.Fatalf("expected personal_plan_blocked=false when only secondary org is blocked, got %+v", listedMultiOrg)
	}

	_, recPrimaryBlockedOrgUser := env.do(http.MethodPost, "/api/v1/platform/users", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-zeta-only-user"},
		map[string]any{
			"email":           "r3.zetaonly@acme.test",
			"display_name":    "R3 Primary Org Blocked",
			"membership_type": "member",
			"account_id":      zetaOrg.ID,
			"role":            "member",
		})
	if recPrimaryBlockedOrgUser.Code != http.StatusCreated {
		t.Fatalf("create primary-org-blocked user status=%d body=%s", recPrimaryBlockedOrgUser.Code, recPrimaryBlockedOrgUser.Body.String())
	}
	var primaryBlockedUser gen.PlatformUser
	if err := json.Unmarshal(recPrimaryBlockedOrgUser.Body.Bytes(), &primaryBlockedUser); err != nil {
		t.Fatalf("decode primaryBlockedUser: %v", err)
	}
	listedPrimaryBlocked := getUser(primaryBlockedUser.Id)
	if listedPrimaryBlocked.PrimaryPlanId == nil || *listedPrimaryBlocked.PrimaryPlanId != corestore.BlockedPlanID {
		t.Fatalf("expected primary org plan=blocked, got %+v", listedPrimaryBlocked)
	}
	if listedPrimaryBlocked.AccountBlocked == nil || !*listedPrimaryBlocked.AccountBlocked {
		t.Fatalf("expected account_blocked=true when primary org is on blocked plan, got %+v", listedPrimaryBlocked)
	}
	if listedPrimaryBlocked.PersonalPlanBlocked == nil || *listedPrimaryBlocked.PersonalPlanBlocked {
		t.Fatalf("expected personal_plan_blocked=false when only primary org is on blocked plan, got %+v", listedPrimaryBlocked)
	}

	// 4. Active org member whose personal workspace IS on `blocked`:
	// GET reports account_blocked=true AND personal_plan_blocked=true;
	// restoring via `{"status":"active","plan_id":"free"}` clears both.
	_, recDualPersonalBlock := env.do(http.MethodPatch, "/api/v1/platform/users/"+dual.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-dual-personalblock"},
		map[string]any{"plan_id": corestore.BlockedPlanID})
	if recDualPersonalBlock.Code != http.StatusOK {
		t.Fatalf("block dual personal plan status=%d body=%s", recDualPersonalBlock.Code, recDualPersonalBlock.Body.String())
	}
	listedDualBlocked := getUser(dual.Id)
	if listedDualBlocked.Status != corestore.UserStatusActive ||
		listedDualBlocked.AccountBlocked == nil || !*listedDualBlocked.AccountBlocked ||
		listedDualBlocked.PersonalPlanBlocked == nil || !*listedDualBlocked.PersonalPlanBlocked {
		t.Fatalf("expected status=active, account_blocked=true, personal_plan_blocked=true; got %+v", listedDualBlocked)
	}
	_, recDualPersonalRestore := env.do(http.MethodPatch, "/api/v1/platform/users/"+dual.Id, "operator@hugo.test",
		map[string]string{"Idempotency-Key": "cr049-r3-dual-personalrestore"},
		map[string]any{"status": "active", "plan_id": "free"})
	if recDualPersonalRestore.Code != http.StatusOK {
		t.Fatalf("restore dual personal plan status=%d body=%s", recDualPersonalRestore.Code, recDualPersonalRestore.Body.String())
	}
	listedDualRestored := getUser(dual.Id)
	if listedDualRestored.AccountBlocked == nil || *listedDualRestored.AccountBlocked ||
		listedDualRestored.PersonalPlanBlocked == nil || *listedDualRestored.PersonalPlanBlocked {
		t.Fatalf("expected both blocked flags cleared after restore, got %+v", listedDualRestored)
	}

	for _, line := range strings.Split(strings.TrimSpace(env.logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			t.Fatalf("unexpected WARN/ERROR log: %s", line)
		}
	}
}
