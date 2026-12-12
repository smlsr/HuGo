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
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	profileapi "github.com/hugo-ai/hugo/internal/cloud/api/profile"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	profilestore "github.com/hugo-ai/hugo/internal/store/profile"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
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
		{`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, avatar_url, locale, timezone, bio, job_title, notification_preferences, profile_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000001", "owner@acme.test", "Acme Owner", "sso", "google", "SECRET-GOOGLE-SUB-001", "active", "https://hugo.localtest.me/assets/avatars/owner.png", "en-US", "America/New_York", "Platform owner", "Founder", `{"reauth_alerts":true,"approval_alerts":true,"system_alerts":true}`, 1, now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000003", "member@acme.test", "Acme Member", "sso", "fake", "SECRET-FAKE-SUB-003", "active", now.Add(-time.Hour), now.Add(-time.Hour)}},
		{`INSERT INTO users (id, email, display_name, auth_type, idp, idp_subject, status, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			[]any{"01J00000000000000000000006", "owner@globex.test", "Globex Owner", "sso", "fake", "SECRET-FAKE-SUB-006", "active", now.Add(-time.Hour), now.Add(-time.Hour)}},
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
