package googlejit_test

import (
	"context"
	"testing"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
)

// TestCR049_AC2_AC3_GoogleJITDefaultPlanAndInvitedOverride verifies:
//   - Uninvited Google JIT login reads `platform_onboarding_settings.default_jit_plan_id`
//     (including `blocked`), overriding the static provider default.
//   - Email-tracked INVITED user signing in with matching verified Google email claims
//     the invite (`invited -> active`), receives the invite's explicit `plan_id` (overriding
//     the global `blocked` default!), AND succeeds even when open uninvited JIT is disabled.
func TestCR049_AC2_AC3_GoogleJITDefaultPlanAndInvitedOverride(t *testing.T) {
	ctx := context.Background()
	cs, gs := openTestStore(t)

	if err := corestore.EnsureOnboardingSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("EnsureOnboardingSchema: %v", err)
	}
	if err := cs.DB().Table("platform_onboarding_settings").
		Where("id = ?", corestore.OnboardingSettingsSingletonID).
		Updates(map[string]any{
			"default_signup_plan_id": corestore.BlockedPlanID,
			"default_jit_plan_id":    corestore.BlockedPlanID,
		}).Error; err != nil {
		t.Fatalf("update onboarding settings: %v", err)
	}

	// 1. Uninvited Google JIT login receives global `blocked` default plan.
	resUninv, err := gs.ResolveOrProvisionGoogleUser(ctx, googlejitstore.GoogleLoginInput{
		IDP:            "google",
		Issuer:         "https://accounts.google.com",
		Subject:        "google-sub-uninvited-049",
		Email:          "uninvited.jit@gmail.test",
		DisplayName:    "Uninvited JIT",
		DefaultPlanID:  "free",
		ProviderPreset: "google",
	}, true)
	if err != nil {
		t.Fatalf("uninvited JIT provision: %v", err)
	}
	if len(resUninv.Accounts) != 1 {
		t.Fatalf("expected 1 personal account, got %d", len(resUninv.Accounts))
	}
	var uninvPlan string
	if err := cs.DB().Table("accounts").Select("plan_id").Where("id = ?", resUninv.Accounts[0].AccountID).Scan(&uninvPlan).Error; err != nil {
		t.Fatalf("query uninvited account plan_id: %v", err)
	}
	if uninvPlan != corestore.BlockedPlanID {
		t.Fatalf("uninvited JIT plan_id = %q, want %q", uninvPlan, corestore.BlockedPlanID)
	}

	// 2. Seed an INVITED user assigned `pro` plan; claim via Google JIT even with allowJIT=false!
	invUserID := corestore.NewULID()
	invID := corestore.NewULID()
	invName := "Invited Google VIP"
	if err := cs.DB().Table("users").Create(map[string]any{
		"id":           invUserID,
		"email":        "invited.jit@gmail.test",
		"display_name": invName,
		"auth_type":    "sso",
		"status":       corestore.UserStatusInvited,
		"created_at":   "2026-12-15T00:00:00Z",
	}).Error; err != nil {
		t.Fatalf("insert invited user: %v", err)
	}
	if err := cs.DB().Table("user_invites").Create(map[string]any{
		"id":           invID,
		"user_id":      invUserID,
		"email":        "invited.jit@gmail.test",
		"display_name": invName,
		"plan_id":      "pro",
		"status":       corestore.InviteStatusPending,
		"invited_by":   "operator",
		"invited_at":   "2026-12-15T00:00:00Z",
		"updated_at":   "2026-12-15T00:00:00Z",
	}).Error; err != nil {
		t.Fatalf("insert user_invite: %v", err)
	}

	resInv, err := gs.ResolveOrProvisionGoogleUser(ctx, googlejitstore.GoogleLoginInput{
		IDP:            "google",
		Issuer:         "https://accounts.google.com",
		Subject:        "google-sub-invited-049",
		Email:          "Invited.JIT@Gmail.Test",
		DisplayName:    "Invited Google VIP",
		DefaultPlanID:  "free",
		ProviderPreset: "google",
	}, false) // open uninvited JIT disabled; invited claim MUST still succeed!
	if err != nil {
		t.Fatalf("invited JIT claim failed: %v", err)
	}
	if resInv.UserID != invUserID || !resInv.Provisioned || len(resInv.Accounts) != 1 {
		t.Fatalf("unexpected invited JIT result: %+v", resInv)
	}

	var invPlan, invStatus, userStatus string
	if err := cs.DB().Table("accounts").Select("plan_id").Where("id = ?", resInv.Accounts[0].AccountID).Scan(&invPlan).Error; err != nil {
		t.Fatalf("query invited account plan_id: %v", err)
	}
	if err := cs.DB().Table("user_invites").Select("status").Where("id = ?", invID).Scan(&invStatus).Error; err != nil {
		t.Fatalf("query invite status: %v", err)
	}
	if err := cs.DB().Table("users").Select("status").Where("id = ?", invUserID).Scan(&userStatus).Error; err != nil {
		t.Fatalf("query user status: %v", err)
	}
	if invPlan != "pro" {
		t.Fatalf("invited JIT plan_id = %q, want pro (override blocked default)", invPlan)
	}
	if invStatus != corestore.InviteStatusClaimed || userStatus != corestore.UserStatusActive {
		t.Fatalf("invite/user status = (%q, %q), want (claimed, active)", invStatus, userStatus)
	}
}
