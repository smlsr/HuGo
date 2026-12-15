package password_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/api/gen"
	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestCR049_AC1_AC2_AC3_SignupDefaultAndInvitedPlanOverride verifies:
//   - Setting platform_onboarding_settings.default_signup_plan_id = "blocked" routes
//     uninvited self-service signups onto the `blocked` plan.
//   - Email-tracked INVITED user with plan_id = "pro" is locked before signup (401 login),
//     and upon signup transitions `invited -> active`, claims the invite, receives personal
//     workspace plan `pro` (overriding the global `blocked` default!), and persists minimum
//     profile fields (`first_name`, `last_name`, `age`, `phone_number`).
func TestCR049_AC1_AC2_AC3_SignupDefaultAndInvitedPlanOverride(t *testing.T) {
	ctx := context.Background()
	sec := corefakes.NewMemorySecrets()
	const signupSecret = "test-signup-secret-049"
	if err := sec.Put(ctx, "gsm:"+passwordauth.GSMSignupSecretID, signupSecret); err != nil {
		t.Fatalf("sec.Put: %v", err)
	}
	env := newSignupTestEnv(t, "dev", "hugo-517401", nil, sec)

	if err := corestore.EnsureOnboardingSchema(ctx, env.db); err != nil {
		t.Fatalf("EnsureOnboardingSchema: %v", err)
	}
	// Configure global default signup plan = `blocked`.
	if err := env.db.Table("platform_onboarding_settings").
		Where("id = ?", corestore.OnboardingSettingsSingletonID).
		Updates(map[string]any{
			"default_signup_plan_id": corestore.BlockedPlanID,
			"default_jit_plan_id":    corestore.BlockedPlanID,
		}).Error; err != nil {
		t.Fatalf("set default_signup_plan_id=blocked: %v", err)
	}

	// 1. Uninvited signup receives the configured default (`blocked`) plan.
	uninvitedBody, _ := json.Marshal(map[string]any{
		"signupSecret": signupSecret,
		"email":        "uninvited.new@acme.test",
		"password":     "StrongUninvited!2026",
		"displayName":  "Uninvited New",
		"firstName":    "Uninvited",
		"lastName":     "New",
		"age":          29,
		"phoneNumber":  "+14155550111",
	})
	recUninv := httptest.NewRecorder()
	reqUninv := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signup", bytes.NewReader(uninvitedBody))
	reqUninv.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(recUninv, reqUninv)
	if recUninv.Code != http.StatusCreated {
		t.Fatalf("uninvited signup status=%d want 201 body=%s", recUninv.Code, recUninv.Body.String())
	}
	var uninvPlan string
	if err := env.db.Raw(`
		SELECT a.plan_id
		FROM accounts a
		JOIN memberships m ON m.account_id = a.id
		JOIN users u ON u.id = m.user_id
		WHERE LOWER(u.email) = 'uninvited.new@acme.test'
	`).Scan(&uninvPlan).Error; err != nil {
		t.Fatalf("query uninvited plan_id: %v", err)
	}
	if uninvPlan != corestore.BlockedPlanID {
		t.Fatalf("uninvited signup plan_id = %q, want %q", uninvPlan, corestore.BlockedPlanID)
	}

	// 2. Seed an INVITED user with assigned plan_id = "pro".
	now := env.clk.Now().UTC()
	invUserID := corestore.NewULID()
	invID := corestore.NewULID()
	invName := "Invited Pro"
	if err := env.db.Table("users").Create(map[string]any{
		"id":           invUserID,
		"email":        "vip.invited@acme.test",
		"display_name": invName,
		"auth_type":    "sso",
		"status":       corestore.UserStatusInvited,
		"created_at":   now,
	}).Error; err != nil {
		t.Fatalf("insert invited user: %v", err)
	}
	if err := env.db.Table("user_invites").Create(&corestore.UserInvite{
		ID:          invID,
		UserID:      invUserID,
		Email:       "vip.invited@acme.test",
		DisplayName: &invName,
		PlanID:      "pro",
		Status:      corestore.InviteStatusPending,
		InvitedBy:   "operator",
		InvitedAt:   now,
		UpdatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("insert user_invite: %v", err)
	}

	// Before signup claim, password login is locked (401).
	loginPre := httptest.NewRecorder()
	reqPre := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login",
		strings.NewReader(`{"identifier":"vip.invited@acme.test","password":"StrongInvited!2026"}`))
	reqPre.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(loginPre, reqPre)
	if loginPre.Code != http.StatusUnauthorized {
		t.Fatalf("pre-claim login status=%d want 401", loginPre.Code)
	}

	// Invited user signs up -> overrides global `blocked` default with `pro`!
	invBody, _ := json.Marshal(map[string]any{
		"signupSecret": signupSecret,
		"email":        "VIP.Invited@Acme.Test",
		"password":     "StrongInvited!2026",
		"displayName":  "VIP Invited",
		"firstName":    "Victoria",
		"lastName":     "Invited",
		"age":          33,
		"phoneNumber":  "+1 415-555-0199",
	})
	recInv := httptest.NewRecorder()
	reqInv := httptest.NewRequest(http.MethodPost, "/api/v1/auth/signup", bytes.NewReader(invBody))
	reqInv.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(recInv, reqInv)
	if recInv.Code != http.StatusCreated {
		t.Fatalf("invited signup status=%d want 201 body=%s", recInv.Code, recInv.Body.String())
	}

	var claimed struct {
		Status      string
		FirstName   string
		LastName    string
		Age         int
		PhoneNumber string
		PlanID      string
		InviteStat  string
	}
	if err := env.db.Raw(`
		SELECT u.status AS status, u.first_name AS first_name, u.last_name AS last_name,
		       u.age AS age, u.phone_number AS phone_number, a.plan_id AS plan_id,
		       ui.status AS invite_stat
		FROM users u
		JOIN memberships m ON m.user_id = u.id
		JOIN accounts a ON a.id = m.account_id
		JOIN user_invites ui ON ui.user_id = u.id
		WHERE u.id = ?
	`, invUserID).Scan(&claimed).Error; err != nil {
		t.Fatalf("query claimed invited user: %v", err)
	}
	if claimed.Status != corestore.UserStatusActive {
		t.Fatalf("claimed user status=%q want active", claimed.Status)
	}
	if claimed.PlanID != "pro" {
		t.Fatalf("claimed invited user plan_id=%q want pro (must override blocked default)", claimed.PlanID)
	}
	if claimed.InviteStat != corestore.InviteStatusClaimed {
		t.Fatalf("invite status=%q want claimed", claimed.InviteStat)
	}
	if claimed.FirstName != "Victoria" || claimed.LastName != "Invited" || claimed.Age != 33 || claimed.PhoneNumber != "+1 415-555-0199" {
		t.Fatalf("unexpected claimed profile details: %+v", claimed)
	}
}

// TestCR049_AC5_SSOUserSetPasswordAnytimeAndDualLogin verifies CR-049 AC5:
// an SSO/JIT user with no password credential sets a password while logged in without
// `current_password`, then signs in using email + password while subsequent changes
// enforce `current_password`, and raw passwords never appear in logs or audit rows.
func TestCR049_AC5_SSOUserSetPasswordAnytimeAndDualLogin(t *testing.T) {
	env := newTestEnv(t, true)
	ssoPrincipal := authzenforcer.Principal{
		Subject:   "user:" + testUserNoCredID,
		UserID:    testUserNoCredID,
		Email:     "sso@acme.test",
		AccountID: testAcctAcmeID,
	}

	const firstSecret = "GoogleJITSetPass!2026"
	const rotatedSecret = "GoogleJITRotated!2026"

	// 1. SSO user sets a password for the first time without current_password -> 200 OK.
	recSet := httptest.NewRecorder()
	reqSet := httptest.NewRequest(http.MethodPut, "/api/v1/me/password",
		strings.NewReader(`{"new_password":"`+firstSecret+`"}`))
	reqSet.Header.Set("Content-Type", "application/json")
	reqSet = reqSet.WithContext(authzenforcer.WithPrincipal(reqSet.Context(), ssoPrincipal))
	env.router.ServeHTTP(recSet, reqSet)
	if recSet.Code != http.StatusOK {
		t.Fatalf("SSO first-time password set status=%d want 200 body=%s", recSet.Code, recSet.Body.String())
	}
	var upd gen.PasswordUpdated
	if err := json.Unmarshal(recSet.Body.Bytes(), &upd); err != nil || !upd.Updated {
		t.Fatalf("unexpected PasswordUpdated response: err=%v body=%s", err, recSet.Body.String())
	}

	// 2. SSO user can now log in via email + password!
	recLogin := httptest.NewRecorder()
	reqLogin := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login",
		strings.NewReader(`{"identifier":"sso@acme.test","password":"`+firstSecret+`"}`))
	reqLogin.Header.Set("Content-Type", "application/json")
	env.router.ServeHTTP(recLogin, reqLogin)
	if recLogin.Code != http.StatusOK {
		t.Fatalf("SSO email/password login status=%d want 200 body=%s", recLogin.Code, recLogin.Body.String())
	}

	// 3. Subsequent password change WITHOUT current_password now fails 401.
	recNoCur := httptest.NewRecorder()
	reqNoCur := httptest.NewRequest(http.MethodPut, "/api/v1/me/password",
		strings.NewReader(`{"new_password":"`+rotatedSecret+`"}`))
	reqNoCur.Header.Set("Content-Type", "application/json")
	reqNoCur = reqNoCur.WithContext(authzenforcer.WithPrincipal(reqNoCur.Context(), ssoPrincipal))
	env.router.ServeHTTP(recNoCur, reqNoCur)
	if recNoCur.Code != http.StatusUnauthorized {
		t.Fatalf("rotation without current_password status=%d want 401", recNoCur.Code)
	}

	// 4. Rotation WITH valid current_password succeeds 200.
	recRot := httptest.NewRecorder()
	reqRot := httptest.NewRequest(http.MethodPut, "/api/v1/me/password",
		strings.NewReader(`{"current_password":"`+firstSecret+`","new_password":"`+rotatedSecret+`"}`))
	reqRot.Header.Set("Content-Type", "application/json")
	reqRot = reqRot.WithContext(authzenforcer.WithPrincipal(reqRot.Context(), ssoPrincipal))
	env.router.ServeHTTP(recRot, reqRot)
	if recRot.Code != http.StatusOK {
		t.Fatalf("rotation with current_password status=%d want 200 body=%s", recRot.Code, recRot.Body.String())
	}

	// 5. Verify audit event written & zero secrets leaked to logs.
	var auditCount int64
	if err := env.db.Table("audit_events").Where("action = ?", "password_updated").Count(&auditCount).Error; err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if auditCount < 2 {
		t.Fatalf("expected >= 2 password_updated audit rows, got %d", auditCount)
	}
	rawLogs, _ := json.Marshal(env.logs.snapshot())
	logDump := string(rawLogs)
	if strings.Contains(logDump, firstSecret) || strings.Contains(logDump, rotatedSecret) {
		t.Fatalf("raw password leaked into structured logs")
	}
}
