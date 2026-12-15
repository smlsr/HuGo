package platform_test

import (
	"context"
	"encoding/json"
	"net/http"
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
}
