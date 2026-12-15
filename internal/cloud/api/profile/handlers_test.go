package profile_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/casbin/casbin/v2"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	profileapi "github.com/hugo-ai/hugo/internal/cloud/api/profile"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	profilestore "github.com/hugo-ai/hugo/internal/store/profile"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

type staticClock struct{ t time.Time }

func (c staticClock) Now() time.Time                         { return c.t }
func (c staticClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type casbinAuthorizer struct {
	enf *casbin.Enforcer
}

func (c casbinAuthorizer) Enforce(_ context.Context, sub, dom, obj, act string) (bool, error) {
	return c.enf.Enforce(sub, dom, obj, act)
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

type testHarness struct {
	router *chi.Mux
	store  *profilestore.Store
	logs   *bytes.Buffer
	now    time.Time
}

func newTestHarness(t *testing.T, authz profileapi.Authorizer) *testHarness {
	t.Helper()
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	ctx := context.Background()
	dsn := filepath.Join(t.TempDir(), "profile-api.sqlite")
	st, err := profilestore.Open(ctx, profilestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dsn,
		Clock:   staticClock{t: now},
	})
	if err != nil {
		t.Fatalf("open profile store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.EnsureSchema(ctx); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	// Seed two tenants and two users inside Acme plus one user inside Globex.
	db := st.DB()
	stmts := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000A01", "Acme", "acme", "team", now}},
		{`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000A02", "Globex", "globex", "team", now}},
		{`INSERT INTO users (id, email, display_name, first_name, last_name, age, phone_number, auth_type, idp, idp_subject, status, avatar_url, locale, timezone, bio, job_title, notification_preferences, profile_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000001", "owner@acme.test", "Acme Owner", "Acme", "Owner", 35, "+14155550101", "sso", "google", "SECRET-GOOGLE-SUB-001", "active", "https://hugo.localtest.me/assets/avatars/owner.png", "en-US", "America/New_York", "Platform owner", "Founder", `{"reauth_alerts":true,"approval_alerts":true,"system_alerts":true}`, 1, now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO users (id, email, display_name, first_name, last_name, age, phone_number, auth_type, idp, idp_subject, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000003", "member@acme.test", "Acme Member", "Acme", "Member", 28, "+14155550103", "sso", "fake", "SECRET-FAKE-SUB-003", "active", now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO users (id, email, display_name, first_name, last_name, age, phone_number, auth_type, idp, idp_subject, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000006", "owner@globex.test", "Globex Owner", "Globex", "Owner", 41, "+14155550106", "sso", "fake", "SECRET-FAKE-SUB-006", "active", now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			[]any{"01J0000000000000000000M001", "01J00000000000000000000A01", "01J00000000000000000000001", now}},
		{`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			[]any{"01J0000000000000000000M003", "01J00000000000000000000A01", "01J00000000000000000000003", now}},
		{`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			[]any{"01J0000000000000000000M006", "01J00000000000000000000A02", "01J00000000000000000000006", now}},
		{`INSERT INTO oidc_providers (id, account_id, idp, issuer, client_id, secret_ref, redirect_uris, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000P001", "01J00000000000000000000A01", "google", "https://accounts.google.com", "client-google", "SUPER-SECRET-OIDC-REF", `["https://hugo.localtest.me/auth/callback"]`, 1}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S001", "01J00000000000000000000001", "01J00000000000000000000A01", "SECRET-REFRESH-HASH-001", now.Add(24 * time.Hour), nil}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S002", "01J00000000000000000000001", "01J00000000000000000000A01", "SECRET-REFRESH-HASH-002", now.Add(48 * time.Hour), nil}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S003", "01J00000000000000000000003", "01J00000000000000000000A01", "SECRET-REFRESH-HASH-003", now.Add(24 * time.Hour), nil}},
		{`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			[]any{"01J0000000000000000000S006", "01J00000000000000000000006", "01J00000000000000000000A02", "SECRET-REFRESH-HASH-006", now.Add(24 * time.Hour), nil}},
	}
	for _, s := range stmts {
		if err := db.Exec(s.sql, s.args...).Error; err != nil {
			t.Fatalf("seed SQL %q: %v", s.sql, err)
		}
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	idemRepo := corefakes.NewMemoryRepo[httpx.IdempotencyRecord](func(r httpx.IdempotencyRecord) string { return r.ID })

	h, err := profileapi.NewHandler(profileapi.Config{
		Store:           st,
		Authorizer:      authz,
		IdempotencyRepo: idemRepo,
		Clock:           staticClock{t: now},
		Logger:          logger,
		ServiceName:     "hugo-cloud-test",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerWithOptions(profileapi.WrapServer(gen.Unimplemented{}, h), gen.ChiServerOptions{
		BaseRouter: r,
	})
	return &testHarness{router: r, store: st, logs: &logBuf, now: now}
}

func loadRealCasbinAuthorizer(t *testing.T) *casbin.Enforcer {
	t.Helper()
	root := repoRoot(t)
	enf, err := casbin.NewEnforcer(
		filepath.Join(root, "config", "casbin", "model.conf"),
		filepath.Join(root, "config", "casbin", "policy.csv"),
	)
	if err != nil {
		t.Fatalf("casbin.NewEnforcer: %v", err)
	}
	if _, err := enf.AddGroupingPolicy("user:01J00000000000000000000001", "role:owner", "acct:01J00000000000000000000A01"); err != nil {
		t.Fatalf("add owner grouping: %v", err)
	}
	if _, err := enf.AddGroupingPolicy("user:01J00000000000000000000003", "role:member", "acct:01J00000000000000000000A01"); err != nil {
		t.Fatalf("add member grouping: %v", err)
	}
	return enf
}

func doRequest(t *testing.T, r http.Handler, method, target string, body string, principal *authzenforcer.Principal, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var bodyReader io.Reader
	if body != "" {
		bodyReader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, bodyReader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if principal != nil {
		req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), *principal))
	}
	rr := httptest.NewRecorder()
	r.ServeHTTP(rr, req)
	return rr
}

var ownerPrincipal = authzenforcer.Principal{
	Subject:     "user:01J00000000000000000000001",
	UserID:      "01J00000000000000000000001",
	Email:       "owner@acme.test",
	DisplayName: "Acme Owner",
	AccountID:   "01J00000000000000000000A01",
	SessionID:   "01J0000000000000000000S001",
}

// TestAC1_ProfileGetPatchAndReadOnlyEmail verifies AC1:
// GET /api/v1/me/profile returns canonical email + profile metadata;
// PATCH /api/v1/me/profile updates mutable fields and persists across GET;
// attempting to mutate read-only email returns 422 validation_failed (/email).
func TestAC1_ProfileGetPatchAndReadOnlyEmail(t *testing.T) {
	enf := loadRealCasbinAuthorizer(t)
	h := newTestHarness(t, casbinAuthorizer{enf: enf})

	// 1. GET /api/v1/me/profile
	rr := doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me/profile status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if cc := rr.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	if ver := rr.Header().Get("X-Hugo-Version"); ver == "" {
		t.Fatalf("missing X-Hugo-Version header")
	}

	var prof gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &prof); err != nil {
		t.Fatalf("decode profile: %v", err)
	}
	if prof.UserId != "01J00000000000000000000001" {
		t.Fatalf("user_id = %q", prof.UserId)
	}
	if prof.Email == nil || string(*prof.Email) != "owner@acme.test" {
		t.Fatalf("email = %v, want owner@acme.test", prof.Email)
	}
	if prof.DisplayName == nil || *prof.DisplayName != "Acme Owner" {
		t.Fatalf("display_name = %v, want Acme Owner", prof.DisplayName)
	}

	// 2. PATCH mutable fields with Idempotency-Key
	patchBody := `{
		"display_name": "Grace Hopper",
		"avatar_url": "https://hugo.localtest.me/assets/avatars/grace.png",
		"locale": "en-GB",
		"timezone": "Europe/London",
		"bio": "Rear Admiral and compiler pioneer",
		"job_title": "Chief Architect",
		"notification_preferences": {
			"reauth_alerts": true,
			"approval_alerts": true,
			"system_alerts": false,
			"quiet_hours_start": "22:30",
			"quiet_hours_end": "06:30"
		}
	}`
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", patchBody, &ownerPrincipal, map[string]string{
		"Idempotency-Key": "idem-profile-ac1-001",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH /api/v1/me/profile status = %d, body = %s", rr.Code, rr.Body.String())
	}

	var patched gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode patched profile: %v", err)
	}
	if patched.DisplayName == nil || *patched.DisplayName != "Grace Hopper" {
		t.Fatalf("display_name = %v, want Grace Hopper", patched.DisplayName)
	}
	if patched.Timezone == nil || *patched.Timezone != "Europe/London" {
		t.Fatalf("timezone = %v, want Europe/London", patched.Timezone)
	}
	if patched.Email == nil || string(*patched.Email) != "owner@acme.test" {
		t.Fatalf("email changed unexpectedly: %v", patched.Email)
	}

	// 3. Reload via GET confirms persistence.
	rr = doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("reload GET status = %d", rr.Code)
	}
	var reloaded gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &reloaded); err != nil {
		t.Fatalf("decode reloaded profile: %v", err)
	}
	if reloaded.DisplayName == nil || *reloaded.DisplayName != "Grace Hopper" {
		t.Fatalf("reloaded display_name = %v, want Grace Hopper", reloaded.DisplayName)
	}
	if reloaded.NotificationPreferences == nil || reloaded.NotificationPreferences.QuietHoursStart == nil || *reloaded.NotificationPreferences.QuietHoursStart != "22:30" {
		t.Fatalf("reloaded notification_preferences = %+v", reloaded.NotificationPreferences)
	}

	// 4. Attempt to mutate canonical read-only email -> 422 validation_failed (/email).
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"email":"evil@other.test","display_name":"Ignored"}`, &ownerPrincipal, nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH with email status = %d, want 422; body = %s", rr.Code, rr.Body.String())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(rr.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if prob.Code != httpx.CodeValidationFailed || prob.Pointer != "/email" {
		t.Fatalf("problem = %+v, want code=validation_failed pointer=/email", prob)
	}

	// 5. Reject unsafe avatar_url scheme and invalid timezone -> 422.
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"avatar_url":"javascript:alert(1)"}`, &ownerPrincipal, nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH with javascript avatar_url status = %d, want 422", rr.Code)
	}
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"timezone":"Mars/Olympus_Mons"}`, &ownerPrincipal, nil)
	if rr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PATCH with bad timezone status = %d, want 422", rr.Code)
	}
}

// TestAC2_AuthMethodsTokensAndCrossTenantRevocation verifies AC2:
// GET /api/v1/me/auth-methods and GET /api/v1/me/tokens return sanitized
// projections with zero raw secrets/hashes in responses or logs;
// DELETE /api/v1/me/tokens/{tokenId} revokes caller's token idempotently and
// returns 404 for another user's or another tenant's token.
func TestAC2_AuthMethodsTokensAndCrossTenantRevocation(t *testing.T) {
	enf := loadRealCasbinAuthorizer(t)
	h := newTestHarness(t, casbinAuthorizer{enf: enf})

	// 1. Linked auth methods
	rr := doRequest(t, h.router, http.MethodGet, "/api/v1/me/auth-methods", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me/auth-methods status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "SUPER-SECRET-OIDC-REF") || strings.Contains(rr.Body.String(), "SECRET-GOOGLE-SUB-001") {
		t.Fatalf("auth-methods response leaked secret material: %s", rr.Body.String())
	}
	var authMethods gen.LinkedAuthMethodList
	if err := json.Unmarshal(rr.Body.Bytes(), &authMethods); err != nil {
		t.Fatalf("decode auth-methods: %v", err)
	}
	if len(authMethods.Items) != 1 || authMethods.Items[0].ProviderPreset != gen.OidcProviderPresetGoogle {
		t.Fatalf("auth-methods = %+v", authMethods)
	}

	// 2. Paginated tokens list (limit=1) with Link header + zero refresh_hash leakage.
	rr = doRequest(t, h.router, http.MethodGet, "/api/v1/me/tokens?limit=1", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me/tokens?limit=1 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "SECRET-REFRESH-HASH") {
		t.Fatalf("tokens response leaked refresh_hash: %s", rr.Body.String())
	}
	if link := rr.Header().Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("Link header = %q, want rel=\"next\"", link)
	}
	var page1 gen.UserTokenList
	if err := json.Unmarshal(rr.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode tokens page1: %v", err)
	}
	if len(page1.Items) != 1 || !page1.Items[0].Current || page1.NextCursor == nil {
		t.Fatalf("page1 = %+v", page1)
	}

	// Follow cursor to page 2.
	rr = doRequest(t, h.router, http.MethodGet, "/api/v1/me/tokens?limit=10&cursor="+*page1.NextCursor, "", &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET tokens page2 status = %d, body = %s", rr.Code, rr.Body.String())
	}
	var page2 gen.UserTokenList
	if err := json.Unmarshal(rr.Body.Bytes(), &page2); err != nil {
		t.Fatalf("decode tokens page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.Items[0].Id != "01J0000000000000000000S002" || page2.Items[0].Current {
		t.Fatalf("page2 = %+v", page2)
	}

	// 3. Cross-user token revoke -> 404 not_found.
	rr = doRequest(t, h.router, http.MethodDelete, "/api/v1/me/tokens/01J0000000000000000000S003", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cross-user DELETE status = %d, want 404", rr.Code)
	}

	// 4. Cross-tenant token revoke -> 404 not_found.
	rr = doRequest(t, h.router, http.MethodDelete, "/api/v1/me/tokens/01J0000000000000000000S006", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant DELETE status = %d, want 404", rr.Code)
	}

	// 5. Own token revoke -> 204 (and idempotent on second call).
	rr = doRequest(t, h.router, http.MethodDelete, "/api/v1/me/tokens/01J0000000000000000000S002", "", &ownerPrincipal, map[string]string{
		"Idempotency-Key": "idem-revoke-001",
	})
	if rr.Code != http.StatusNoContent {
		t.Fatalf("own token DELETE #1 status = %d, want 204; body = %s", rr.Code, rr.Body.String())
	}
	rr = doRequest(t, h.router, http.MethodDelete, "/api/v1/me/tokens/01J0000000000000000000S002", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusNoContent {
		t.Fatalf("own token DELETE #2 status = %d, want 204", rr.Code)
	}

	// Confirm revoked token is no longer listed.
	rr = doRequest(t, h.router, http.MethodGet, "/api/v1/me/tokens", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET tokens after revoke status = %d", rr.Code)
	}
	var after gen.UserTokenList
	if err := json.Unmarshal(rr.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode tokens after revoke: %v", err)
	}
	if len(after.Items) != 1 || after.Items[0].Id != "01J0000000000000000000S001" {
		t.Fatalf("tokens after revoke = %+v", after)
	}

	// Verify structured logs contain zero secrets, hashes, or emails.
	logText := h.logs.String()
	for _, forbidden := range []string{"SECRET-REFRESH-HASH", "SUPER-SECRET-OIDC-REF", "SECRET-GOOGLE-SUB-001", "owner@acme.test"} {
		if strings.Contains(logText, forbidden) {
			t.Fatalf("logs leaked forbidden value %q:\n%s", forbidden, logText)
		}
	}
}

// TestCasbinAuthzAllowAndDenyAndUnauthenticated verifies Casbin enforcement:
//   - unauthenticated -> 401 invalid_credentials (zero email logged)
//   - member with self:read/self:write -> 200
//   - subject lacking self:read or self:write -> 403 forbidden (zero email logged)
func TestCasbinAuthzAllowAndDenyAndUnauthenticated(t *testing.T) {
	enf := loadRealCasbinAuthorizer(t)
	h := newTestHarness(t, casbinAuthorizer{enf: enf})

	// Unauthenticated -> 401
	rr := doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", nil, nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", rr.Code)
	}

	// Allow test: member@acme.test has role:member (self:read + self:write)
	memberPrincipal := authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000003",
		UserID:    "01J00000000000000000000003",
		Email:     "member@acme.test",
		AccountID: "01J00000000000000000000A01",
	}
	rr = doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", &memberPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("member GET status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}

	// Deny test: subject without any Casbin grant for self:read / self:write -> 403
	ungrantedPrincipal := authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000099",
		UserID:    "01J00000000000000000000001",
		Email:     "denied@acme.test",
		AccountID: "01J00000000000000000000A01",
	}
	rr = doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", &ungrantedPrincipal, nil)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("ungranted GET status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Blocked"}`, &ungrantedPrincipal, nil)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("ungranted PATCH status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}
	if strings.Contains(h.logs.String(), "denied@acme.test") {
		t.Fatalf("auth refusal logged user email: %s", h.logs.String())
	}
}

// TestPatchProfileBlankDisplayNameNormalizesToNull verifies Finding 4:
// submitting trimmed empty strings for nullable text fields (display_name,
// bio, avatar_url) clears them to null with 200 OK instead of returning 422.
func TestPatchProfileBlankDisplayNameNormalizesToNull(t *testing.T) {
	enf := loadRealCasbinAuthorizer(t)
	h := newTestHarness(t, casbinAuthorizer{enf: enf})

	ownerPrincipal := authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000001",
		UserID:    "01J00000000000000000000001",
		Email:     "owner@acme.test",
		AccountID: "01J00000000000000000000A01",
	}

	rr := doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"","bio":"   ","avatar_url":""}`, &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("PATCH blank display_name status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	var patched gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &patched); err != nil {
		t.Fatalf("decode PATCH response: %v", err)
	}
	if patched.DisplayName != nil {
		t.Fatalf("expected display_name == nil after blank patch, got %q", *patched.DisplayName)
	}
	if patched.Bio != nil {
		t.Fatalf("expected bio == nil after blank patch, got %q", *patched.Bio)
	}
	if patched.AvatarUrl != nil {
		t.Fatalf("expected avatar_url == nil after blank patch, got %q", *patched.AvatarUrl)
	}

	// Reload via GET to verify NULL persistence.
	rr = doRequest(t, h.router, http.MethodGet, "/api/v1/me/profile", "", &ownerPrincipal, nil)
	if rr.Code != http.StatusOK {
		t.Fatalf("GET after blank patch status = %d, want 200", rr.Code)
	}
	var reloaded gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &reloaded); err != nil {
		t.Fatalf("decode reloaded profile: %v", err)
	}
	if reloaded.DisplayName != nil || reloaded.Bio != nil || reloaded.AvatarUrl != nil {
		t.Fatalf("expected cleared fields persisted as nil, got display_name=%v bio=%v avatar_url=%v",
			reloaded.DisplayName, reloaded.Bio, reloaded.AvatarUrl)
	}
}

// TestScopedIdempotencyPerCallerAndPostAuthz verifies Finding 2:
//   - Two users in the same tenant sending the same Idempotency-Key do not share
//     cached responses (zero cross-user profile leakage or false 409).
//   - Unauthorized/unauthenticated callers sending an existing Idempotency-Key
//     receive 403/401 because h.authorize runs before idempotency lookup.
//   - Same user replaying same key + same payload gets cached 200 without DB
//     mutation, and same key + different payload gets 409 idempotency_key_reuse.
//   - Malformed Idempotency-Key returns 400 invalid_request (/header/Idempotency-Key).
func TestScopedIdempotencyPerCallerAndPostAuthz(t *testing.T) {
	enf := loadRealCasbinAuthorizer(t)
	h := newTestHarness(t, casbinAuthorizer{enf: enf})

	ownerPrincipal := authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000001",
		UserID:    "01J00000000000000000000001",
		Email:     "owner@acme.test",
		AccountID: "01J00000000000000000000A01",
	}
	memberPrincipal := authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000003",
		UserID:    "01J00000000000000000000003",
		Email:     "member@acme.test",
		AccountID: "01J00000000000000000000A01",
	}
	deniedPrincipal := authzenforcer.Principal{
		Subject:   "user:01J00000000000000000000099",
		UserID:    "01J00000000000000000000001",
		Email:     "denied@acme.test",
		AccountID: "01J00000000000000000000A01",
	}

	const sharedKey = "idem-shared-same-tenant-001"

	// 1. User A (owner) updates profile with sharedKey.
	rr := doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Owner Secret Name","bio":"Owner private bio"}`, &ownerPrincipal, map[string]string{
		"Idempotency-Key": sharedKey,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("owner PATCH status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	var ownerResp gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &ownerResp); err != nil {
		t.Fatalf("decode owner response: %v", err)
	}
	if ownerResp.Email == nil || string(*ownerResp.Email) != "owner@acme.test" || ownerResp.UserId != ownerPrincipal.UserID {
		t.Fatalf("unexpected owner response: %+v", ownerResp)
	}

	// 2. User B (member) in SAME tenant sends SAME Idempotency-Key -> must get
	//    User B's own profile, never User A's cached response and never 409.
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Member Own Name","bio":"Member bio"}`, &memberPrincipal, map[string]string{
		"Idempotency-Key": sharedKey,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("member PATCH with shared key status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	var memberResp gen.UserProfile
	if err := json.Unmarshal(rr.Body.Bytes(), &memberResp); err != nil {
		t.Fatalf("decode member response: %v", err)
	}
	if memberResp.Email == nil || string(*memberResp.Email) != "member@acme.test" || memberResp.UserId != memberPrincipal.UserID {
		t.Fatalf("cross-user idempotency leak! got email=%v user_id=%q", memberResp.Email, memberResp.UserId)
	}
	if memberResp.DisplayName == nil || *memberResp.DisplayName != "Member Own Name" {
		t.Fatalf("member display_name = %v, want Member Own Name", memberResp.DisplayName)
	}

	// 3. Unauthorized user in SAME tenant with SAME key -> 403 forbidden (authz runs first).
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Owner Secret Name","bio":"Owner private bio"}`, &deniedPrincipal, map[string]string{
		"Idempotency-Key": sharedKey,
	})
	if rr.Code != http.StatusForbidden {
		t.Fatalf("denied PATCH with owner's key status = %d, want 403; body = %s", rr.Code, rr.Body.String())
	}

	// 4. Unauthenticated request with SAME key -> 401 unauthorized.
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Owner Secret Name","bio":"Owner private bio"}`, nil, map[string]string{
		"Idempotency-Key": sharedKey,
	})
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated PATCH with shared key status = %d, want 401", rr.Code)
	}

	// 5. User A replays SAME key + SAME payload -> cached 200, profile_version unchanged.
	var versionBefore int64
	if err := h.store.DB().Table("users").Select("profile_version").Where("id = ?", ownerPrincipal.UserID).Scan(&versionBefore).Error; err != nil {
		t.Fatalf("read profile_version before replay: %v", err)
	}
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Owner Secret Name","bio":"Owner private bio"}`, &ownerPrincipal, map[string]string{
		"Idempotency-Key": sharedKey,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("owner replay PATCH status = %d, want 200; body = %s", rr.Code, rr.Body.String())
	}
	var versionAfter int64
	if err := h.store.DB().Table("users").Select("profile_version").Where("id = ?", ownerPrincipal.UserID).Scan(&versionAfter).Error; err != nil {
		t.Fatalf("read profile_version after replay: %v", err)
	}
	if versionAfter != versionBefore {
		t.Fatalf("expected replay not to mutate DB: versionBefore=%d versionAfter=%d", versionBefore, versionAfter)
	}

	// 6. User A reuses SAME key + DIFFERENT payload -> 409 idempotency_key_reuse.
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Different Payload"}`, &ownerPrincipal, map[string]string{
		"Idempotency-Key": sharedKey,
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("owner payload conflict status = %d, want 409; body = %s", rr.Code, rr.Body.String())
	}
	var conflictProb httpx.Problem
	if err := json.Unmarshal(rr.Body.Bytes(), &conflictProb); err != nil {
		t.Fatalf("decode conflict problem: %v", err)
	}
	if conflictProb.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("conflict code = %q, want %q", conflictProb.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// 7. Malformed Idempotency-Key -> 400 invalid_request with /header/Idempotency-Key.
	rr = doRequest(t, h.router, http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Bad Key"}`, &ownerPrincipal, map[string]string{
		"Idempotency-Key": "   ",
	})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("blank Idempotency-Key status = %d, want 400; body = %s", rr.Code, rr.Body.String())
	}
	var badKeyProb httpx.Problem
	if err := json.Unmarshal(rr.Body.Bytes(), &badKeyProb); err != nil {
		t.Fatalf("decode bad key problem: %v", err)
	}
	if badKeyProb.Pointer != "/header/Idempotency-Key" {
		t.Fatalf("bad key pointer = %q, want /header/Idempotency-Key", badKeyProb.Pointer)
	}
}

// TestHugodWireHugodProfileEndpoints verifies Finding 1:
// real botapp.New (hugod) wired with localapi.Wire + profileapi.WireHugod serves
// all 5 /api/v1/me/* endpoints out of the box (both with DataDir and with empty
// DataDir + :memory: SQLite), persists PATCH updates, enforces bounded
// Idempotency-Key replay/conflict, and denies unpermitted tunnel callers (403).
func TestHugodWireHugodProfileEndpoints(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name string
		cfg  func(t *testing.T) botapp.Config
	}{
		{
			name: "datadir_shared_sqlite",
			cfg: func(t *testing.T) botapp.Config {
				return botapp.Config{
					DataDir:          t.TempDir(),
					InstallToken:     "test-hugod-install-token-profile-01",
					DisableTelemetry: true,
					Registrars: []func(*botapp.App) error{
						localapi.Wire,
						profileapi.WireHugod,
					},
				}
			},
		},
		{
			name: "empty_datadir_memory_sqlite",
			cfg: func(t *testing.T) botapp.Config {
				return botapp.Config{
					DataDir:          "",
					SQLiteDSN:        ":memory:",
					InstallToken:     "test-hugod-install-token-profile-02",
					DisableTelemetry: true,
					Registrars: []func(*botapp.App) error{
						localapi.Wire,
						profileapi.WireHugod,
					},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg(t)
			a, err := botapp.New(ctx, cfg)
			if err != nil {
				t.Fatalf("botapp.New: %v", err)
			}
			t.Cleanup(func() { _ = a.Close(context.Background()) })

			srv := httptest.NewServer(a.Router())
			defer srv.Close()

			doHugod := func(method, path, body string, headers map[string]string) *http.Response {
				t.Helper()
				var bodyReader io.Reader
				if body != "" {
					bodyReader = strings.NewReader(body)
				}
				req, reqErr := http.NewRequest(method, srv.URL+path, bodyReader)
				if reqErr != nil {
					t.Fatalf("NewRequest: %v", reqErr)
				}
				req.Header.Set("Authorization", "Bearer "+a.InstallToken())
				if body != "" {
					req.Header.Set("Content-Type", "application/json")
				}
				for k, v := range headers {
					req.Header.Set(k, v)
				}
				resp, doErr := srv.Client().Do(req)
				if doErr != nil {
					t.Fatalf("Do %s %s: %v", method, path, doErr)
				}
				return resp
			}

			// 1. GET /api/v1/me/profile -> 200 OK
			resp := doHugod(http.MethodGet, "/api/v1/me/profile", "", nil)
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/v1/me/profile status = %d, want 200; body = %s", resp.StatusCode, string(raw))
			}
			var prof gen.UserProfile
			if err := json.Unmarshal(raw, &prof); err != nil {
				t.Fatalf("decode profile: %v (raw=%s)", err, string(raw))
			}
			if prof.UserId == "" || prof.Email == nil || string(*prof.Email) == "" {
				t.Fatalf("expected populated local profile, got %+v", prof)
			}

			// 2. PATCH /api/v1/me/profile with Idempotency-Key -> 200 OK
			resp = doHugod(http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Local Daemon Owner","first_name":"Local","last_name":"Owner","age":34,"phone_number":"+14155550199","bio":"Updated on hugod"}`, map[string]string{
				"Idempotency-Key": "hugod-idem-1",
			})
			raw, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("PATCH /api/v1/me/profile status = %d, want 200; body = %s", resp.StatusCode, string(raw))
			}
			var patched gen.UserProfile
			if err := json.Unmarshal(raw, &patched); err != nil {
				t.Fatalf("decode patched profile: %v", err)
			}
			if patched.DisplayName == nil || *patched.DisplayName != "Local Daemon Owner" {
				t.Fatalf("patched display_name = %v, want Local Daemon Owner", patched.DisplayName)
			}

			// 2b. Idempotency conflict on hugod -> 409 idempotency_key_reuse
			resp = doHugod(http.MethodPatch, "/api/v1/me/profile", `{"display_name":"Conflicting Name"}`, map[string]string{
				"Idempotency-Key": "hugod-idem-1",
			})
			raw, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusConflict {
				t.Fatalf("hugod conflict PATCH status = %d, want 409; body = %s", resp.StatusCode, string(raw))
			}

			// 2c. Reload GET /api/v1/me/profile confirms persistence
			resp = doHugod(http.MethodGet, "/api/v1/me/profile", "", nil)
			raw, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("reload GET /api/v1/me/profile status = %d, want 200", resp.StatusCode)
			}
			var reloaded gen.UserProfile
			if err := json.Unmarshal(raw, &reloaded); err != nil {
				t.Fatalf("decode reloaded profile: %v", err)
			}
			if reloaded.DisplayName == nil || *reloaded.DisplayName != "Local Daemon Owner" {
				t.Fatalf("reloaded display_name = %v, want Local Daemon Owner", reloaded.DisplayName)
			}

			// 3. GET /api/v1/me/auth-methods -> 200 OK
			resp = doHugod(http.MethodGet, "/api/v1/me/auth-methods", "", nil)
			raw, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/v1/me/auth-methods status = %d, want 200; body = %s", resp.StatusCode, string(raw))
			}

			// 4. GET /api/v1/me/tokens -> 200 OK
			resp = doHugod(http.MethodGet, "/api/v1/me/tokens", "", nil)
			raw, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /api/v1/me/tokens status = %d, want 200; body = %s", resp.StatusCode, string(raw))
			}

			// 5. DELETE /api/v1/me/tokens/nonexistent -> 404 not_found
			resp = doHugod(http.MethodDelete, "/api/v1/me/tokens/nonexistent-token", "", nil)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNotFound {
				t.Fatalf("DELETE /api/v1/me/tokens/nonexistent status = %d, want 404", resp.StatusCode)
			}

			// 6. Unpermitted tunnel caller lacks self:read -> 403 forbidden
			tunnelReq := httptest.NewRequest(http.MethodGet, "/api/v1/me/profile", nil)
			tunnelReq = tunnelReq.WithContext(botapp.WithTransport(tunnelReq.Context(), botapp.TransportTunnel))
			tunnelReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
			tunnelReq.Header.Set("X-Hugo-Actor", "user:limited")
			tunnelReq.Header.Set("X-Hugo-Account", "acme")
			tunnelReq.Header.Set("X-Hugo-Scopes", "bot:read")
			tunnelRR := httptest.NewRecorder()
			a.Router().ServeHTTP(tunnelRR, tunnelReq)
			if tunnelRR.Code != http.StatusForbidden {
				t.Fatalf("unpermitted tunnel GET /api/v1/me/profile status = %d, want 403; body = %s", tunnelRR.Code, tunnelRR.Body.String())
			}
		})
	}
}

const testCloudSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func bootWiredCloudAppForProfile(t *testing.T) (*cloudapp.App, *corestore.Store, *httptest.Server) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)

	coreDSN := filepath.Join(t.TempDir(), "cloud-profile-wired.sqlite")
	coreSt, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     coreDSN,
		Clock:   staticClock{t: now},
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreSt.Close() })
	if err := coreSt.Migrate(ctx); err != nil {
		t.Fatalf("coreSt.Migrate: %v", err)
	}
	profSt, err := profilestore.NewFromGORM(coreSt.DB(), coreSt.Dialect(), profilestore.WithClock(staticClock{t: now}))
	if err != nil {
		t.Fatalf("profilestore.NewFromGORM: %v", err)
	}
	if err := profSt.EnsureSchema(ctx); err != nil {
		t.Fatalf("profilestore.EnsureSchema: %v", err)
	}

	// Seed Acme + Globex accounts, all 5 Acme personas + Globex owner, memberships,
	// grants, OIDC providers, and sessions.
	db := coreSt.DB()
	acmeID := "01J00000000000000000000A01"
	globexID := "01J00000000000000000000A02"
	type seedUser struct {
		id, email, name, acctID, role string
	}
	users := []seedUser{
		{"01J00000000000000000000001", "owner@acme.test", "Acme Owner", acmeID, "owner"},
		{"01J00000000000000000000002", "admin@acme.test", "Acme Admin", acmeID, "admin"},
		{"01J00000000000000000000003", "member@acme.test", "Acme Member", acmeID, "member"},
		{"01J00000000000000000000004", "viewer@acme.test", "Acme Viewer", acmeID, "viewer"},
		{"01J00000000000000000000005", "approver@acme.test", "Acme Approver", acmeID, "approver"},
		{"01J00000000000000000000006", "owner@globex.test", "Globex Owner", globexID, "owner"},
	}

	if err := db.Exec(`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		acmeID, "Acme", "acme", "pro", now).Error; err != nil {
		t.Fatalf("insert acme: %v", err)
	}
	if err := db.Exec(`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`,
		globexID, "Globex", "globex", "free", now).Error; err != nil {
		t.Fatalf("insert globex: %v", err)
	}
	if err := db.Exec(`INSERT INTO oidc_providers (id, account_id, idp, issuer, client_id, secret_ref, redirect_uris, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		"01J0000000000000000000P001", acmeID, "google", "https://accounts.google.com", "client-google", "SECRET-REF", `["https://hugo.localtest.me/auth/callback"]`, 1).Error; err != nil {
		t.Fatalf("insert oidc provider: %v", err)
	}
	for i, u := range users {
		if err := db.Exec(
			`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, notification_preferences, profile_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			u.id, u.email, u.name, "sso", "google", "sub-"+u.id, "active", `{"reauth_alerts":true,"approval_alerts":true,"system_alerts":true}`, 1, now.Add(-time.Hour), now.Add(-time.Hour),
		).Error; err != nil {
			t.Fatalf("insert user %s: %v", u.email, err)
		}
		if err := db.Exec(
			`INSERT INTO memberships (id, account_id, user_id, created_at) VALUES (?, ?, ?, ?)`,
			"01J0000000000000000000M00"+string(rune('1'+i)), u.acctID, u.id, now,
		).Error; err != nil {
			t.Fatalf("insert membership %s: %v", u.email, err)
		}
		if err := db.Exec(
			`INSERT INTO grants (id, account_id, user_id, role, scope_type, scope_id, granted_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			"01J0000000000000000000G00"+string(rune('1'+i)), u.acctID, u.id, u.role, "account", u.acctID, "seed", now,
		).Error; err != nil {
			t.Fatalf("insert grant %s: %v", u.email, err)
		}
		if err := db.Exec(
			`INSERT INTO sessions (id, user_id, account_id, refresh_hash, expires_at, revoked_at) VALUES (?, ?, ?, ?, ?, ?)`,
			"01J0000000000000000000S00"+string(rune('1'+i)), u.id, u.acctID, "hash-"+u.id, now.Add(24*time.Hour), nil,
		).Error; err != nil {
			t.Fatalf("insert session %s: %v", u.email, err)
		}
	}

	if _, err := authzload.NewLoader(coreSt, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("authzload.LoadDefault: %v", err)
	}

	secrets := corefakes.NewMemorySecrets(map[string]string{
		"env:SESSION_SIGNING_KEY": testCloudSigningKeyHex,
	})
	// Intentionally leave a.Repos.Idempotency == nil (matching production
	// cmd/hugo-cloud/wire.go) to prove WireApp's bounded fallback is active.
	a, err := cloudapp.New(ctx, cloudapp.Config{
		Role:    cloudapp.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		cloudapp.WithSecrets(secrets),
		cloudapp.WithClock(staticClock{t: now}),
		cloudapp.WithRegistrations(
			func(a *cloudapp.App) {
				a.Repos.Register("core.store", coreSt)
			},
			authzload.WireApp,
			authzenforcer.WireApp,
			profileapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	enf, ok := a.Enforcer.(*authzenforcer.Enforcer)
	if !ok || enf == nil {
		t.Fatalf("expected enforcer.WireApp to set *authzenforcer.Enforcer, got %T", a.Enforcer)
	}
	for _, u := range users {
		if _, err := enf.AddGroupingPolicy(
			ctx,
			authzenforcer.SubjectForUser(u.id),
			"role:"+u.role,
			authzenforcer.DomainForAccount(u.acctID),
		); err != nil {
			t.Fatalf("AddGroupingPolicy(%s): %v", u.email, err)
		}
	}

	srv := httptest.NewServer(a.Router)
	t.Cleanup(srv.Close)
	return a, coreSt, srv
}

// TestWireAppDefaultIdempotencyFallback verifies Finding 3:
// on a fully wired hugo-cloud App where a.Repos.Idempotency == nil,
// Idempotency-Key replay (200 without re-mutating DB) and payload mismatch
// (409 idempotency_key_reuse) are enforced in production.
func TestWireAppDefaultIdempotencyFallback(t *testing.T) {
	a, coreSt, srv := bootWiredCloudAppForProfile(t)
	if a.Repos.Idempotency != nil {
		t.Fatalf("precondition failed: expected a.Repos.Idempotency == nil")
	}

	ownerTok, err := hugodev.MintToken(hugodev.MintOptions{
		User:       "owner@acme.test",
		Account:    "acme",
		TTL:        time.Hour,
		Env:        "local",
		Issuer:     "https://hugo.localtest.me",
		SigningKey: testCloudSigningKeyHex,
	})
	if err != nil {
		t.Fatalf("MintToken(owner): %v", err)
	}

	sendPatch := func(body, idemKey string) (int, []byte) {
		t.Helper()
		req, reqErr := http.NewRequest(http.MethodPatch, srv.URL+"/api/v1/me/profile", strings.NewReader(body))
		if reqErr != nil {
			t.Fatalf("NewRequest: %v", reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", idemKey)
		resp, doErr := srv.Client().Do(req)
		if doErr != nil {
			t.Fatalf("Do PATCH: %v", doErr)
		}
		raw, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp.StatusCode, raw
	}

	const key = "cloud-wired-idem-001"
	const payload = `{"display_name":"Wired Owner","first_name":"Wired","last_name":"Owner","age":35,"phone_number":"+14155550101"}`

	status, body1 := sendPatch(payload, key)
	if status != http.StatusOK {
		t.Fatalf("first PATCH status = %d, want 200; body = %s", status, string(body1))
	}
	var versionAfterFirst int64
	if err := coreSt.DB().Table("users").Select("profile_version").Where("email = ?", "owner@acme.test").Scan(&versionAfterFirst).Error; err != nil {
		t.Fatalf("read profile_version after first PATCH: %v", err)
	}

	// Replay same key + same payload -> 200 replayed without incrementing version.
	status, body2 := sendPatch(payload, key)
	if status != http.StatusOK {
		t.Fatalf("replay PATCH status = %d, want 200; body = %s", status, string(body2))
	}
	if string(body2) != string(body1) {
		t.Fatalf("replay body mismatch:\nfirst:  %s\nsecond: %s", string(body1), string(body2))
	}
	var versionAfterReplay int64
	if err := coreSt.DB().Table("users").Select("profile_version").Where("email = ?", "owner@acme.test").Scan(&versionAfterReplay).Error; err != nil {
		t.Fatalf("read profile_version after replay: %v", err)
	}
	if versionAfterReplay != versionAfterFirst {
		t.Fatalf("expected replay not to mutate DB: before=%d after=%d", versionAfterFirst, versionAfterReplay)
	}

	// Reuse same key + different payload -> 409 idempotency_key_reuse.
	status, conflictBody := sendPatch(`{"display_name":"Different Name"}`, key)
	if status != http.StatusConflict {
		t.Fatalf("conflict PATCH status = %d, want 409; body = %s", status, string(conflictBody))
	}
	var prob httpx.Problem
	if err := json.Unmarshal(conflictBody, &prob); err != nil {
		t.Fatalf("decode 409 problem: %v", err)
	}
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("409 code = %q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
	}
}

// TestContractPlanProfileYAML verifies Finding 5:
// executes tests/plan/cases/api/profile.yaml through the real API contract
// runner against a fully wired hugo-cloud App with OpenAPI 3.1 validation.
func TestContractPlanProfileYAML(t *testing.T) {
	_, _, srv := bootWiredCloudAppForProfile(t)

	root := repoRoot(t)
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	spec, err := loader.LoadFromFile(filepath.Join(root, "api", "openapi", "hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("LoadFromFile(hugo.v1.yaml): %v", err)
	}
	caseFile := filepath.Join(root, "tests", "plan", "cases", "api", "profile.yaml")
	specs, err := apiharness.LoadCasesFile(caseFile)
	if err != nil {
		t.Fatalf("LoadCasesFile(%s): %v", caseFile, err)
	}
	expanded, _, err := apiharness.ExpandCasesWithSpec(specs, spec, "", "profile", "")
	if err != nil {
		t.Fatalf("ExpandCasesWithSpec: %v", err)
	}
	if len(expanded) == 0 {
		t.Fatalf("expected expanded contract cases from %s", caseFile)
	}

	runRes, err := apiharness.RunExpanded(context.Background(), expanded, apiharness.RunnerOptions{
		BaseURL:     srv.URL,
		Env:         "local",
		OpenAPISpec: spec,
		HTTPClient:  srv.Client(),
		TokenMintFunc: func(email, account string) (string, error) {
			return hugodev.MintToken(hugodev.MintOptions{
				User:       email,
				Account:    account,
				TTL:        time.Hour,
				Env:        "local",
				Issuer:     "https://hugo.localtest.me",
				SigningKey: testCloudSigningKeyHex,
			})
		},
	})
	if err != nil {
		t.Fatalf("apiharness.RunExpanded: %v", err)
	}
	if !runRes.Passed || runRes.FailCnt > 0 {
		for _, c := range runRes.Cases {
			if c.Status != "pass" {
				t.Errorf("contract case FAILED: %s (%s %s, persona=%s): actual=%d expected=%v err=%s schema=%v",
					c.ID, c.Method, c.URL, c.Persona, c.ActualStatus, c.ExpectedStatuses, c.Error, c.SchemaErrors)
			}
		}
		t.Fatalf("profile.yaml contract suite failed: %d/%d passed", runRes.PassCnt, runRes.Total)
	}
}
