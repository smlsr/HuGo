package enforcer_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// TestCR049_AC4_MeEnrichmentAndBlockedPlanEnforcement verifies CR-049 AC4 & AC5 metadata:
//   - GET /api/v1/me exposes plan_id, plan_name, account_blocked, and has_password.
//   - Placing an account onto `blocked` blocks mutating workspace endpoints & inference with
//     403 `account_blocked` + refusal audit + zero WARN/ERROR logs, while still allowing
//     /api/v1/me, /api/v1/me/profile, /api/v1/me/password, and read-only GETs.
//   - Switching the account back to an active plan restores access immediately.
func TestCR049_AC4_MeEnrichmentAndBlockedPlanEnforcement(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededFixture(t, nil)

	// Place Acme onto the `blocked` plan.
	if err := fx.store.DB().Table("accounts").Where("id = ?", acmeAccountID).Update("plan_id", corestore.BlockedPlanID).Error; err != nil {
		t.Fatalf("set acme plan_id=blocked: %v", err)
	}
	// Create user_password_credentials table to verify has_password flag without leaking hashes.
	if err := fx.store.DB().Exec(`CREATE TABLE IF NOT EXISTS user_password_credentials (
		user_id TEXT PRIMARY KEY,
		username TEXT,
		password_hash TEXT NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create user_password_credentials: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	auditor := enforcer.NewMemoryAuditRecorder()

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Auditor:       auditor,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	meH := enforcer.NewMeHandler(fx.enforcer, logger)
	meH.SetStore(fx.store)

	r := chi.NewRouter()
	r.Use(mw.Handler)
	r.Get("/api/v1/me", meH.GetMe)
	r.Get("/api/v1/me/permissions", meH.GetMyPermissions)
	r.Put("/api/v1/me/password", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	r.Post("/api/v1/inference/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	tok := mintTestToken(t, "owner@acme.test", "acme")
	call := func(method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. /api/v1/me returns account_blocked=true, plan_id=blocked, has_password=false.
	recMe := call(http.MethodGet, "/api/v1/me")
	if recMe.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me status=%d want 200 body=%s", recMe.Code, recMe.Body.String())
	}
	var me gen.Me
	if err := json.Unmarshal(recMe.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.PlanId == nil || *me.PlanId != corestore.BlockedPlanID || me.AccountBlocked == nil || !*me.AccountBlocked {
		t.Fatalf("expected plan_id=blocked & account_blocked=true, got %+v", me)
	}
	if me.HasPassword == nil || *me.HasPassword {
		t.Fatalf("expected has_password=false before credential row, got %+v", me.HasPassword)
	}

	// 2. Password set & read-only GETs remain allowed so UI renders cleanly.
	if rec := call(http.MethodPut, "/api/v1/me/password"); rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/me/password on blocked account status=%d want 200", rec.Code)
	}
	if rec := call(http.MethodGet, "/api/v1/bots"); rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/bots on blocked account status=%d want 200", rec.Code)
	}

	// 3. Mutating workspace action & inference are blocked with 403 account_blocked.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodPost, "/api/v1/bots"},
		{http.MethodPost, "/api/v1/inference/chat/completions"},
	} {
		rec := call(tc.method, tc.path)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s on blocked account status=%d want 403 body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil || prob.Code != httpx.CodeAccountBlocked {
			t.Fatalf("%s %s problem=%+v want code=%q", tc.method, tc.path, prob, httpx.CodeAccountBlocked)
		}
	}

	// Verify refusal audit recorded with reason=account_blocked and 0 WARN/ERROR logs.
	events := auditor.Events()
	if len(events) < 2 {
		t.Fatalf("expected >=2 refusal audit events, got %d", len(events))
	}
	for _, ev := range events {
		if ev.Reason != "account_blocked" {
			t.Fatalf("unexpected refusal audit reason: %+v", ev)
		}
	}
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			t.Fatalf("unexpected WARN/ERROR log on blocked account refusal: %s", line)
		}
	}

	// 4. Restore account to `pro` plan & insert password credential -> mutations & /me recover immediately.
	if err := fx.store.DB().WithContext(ctx).Table("accounts").Where("id = ?", acmeAccountID).Update("plan_id", "pro").Error; err != nil {
		t.Fatalf("restore acme plan_id=pro: %v", err)
	}
	if err := fx.store.DB().WithContext(ctx).Exec(
		`INSERT INTO user_password_credentials (user_id, username, password_hash) VALUES (?, ?, ?)`,
		acmeOwnerID, "owner", "fake-argon2-hash",
	).Error; err != nil {
		t.Fatalf("insert credential: %v", err)
	}

	if rec := call(http.MethodPost, "/api/v1/bots"); rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/bots after restore status=%d want 201", rec.Code)
	}
	recMe2 := call(http.MethodGet, "/api/v1/me")
	var me2 gen.Me
	if err := json.Unmarshal(recMe2.Body.Bytes(), &me2); err != nil {
		t.Fatalf("decode me2: %v", err)
	}
	if me2.AccountBlocked == nil || *me2.AccountBlocked {
		t.Fatalf("expected account_blocked=false after restore, got %+v", me2)
	}
	if me2.HasPassword == nil || !*me2.HasPassword {
		t.Fatalf("expected has_password=true after credential insert, got %+v", me2.HasPassword)
	}
	if strings.Contains(recMe2.Body.String(), "fake-argon2-hash") {
		t.Fatalf("password hash leaked in /api/v1/me response")
	}
}

// TestCR049_AC4_OrgMemberBlockedPersonalPlanKeepsAuthAndIsolatesOrg verifies that
// blocking an org member via their personal workspace (`plan_id = 'blocked'`) while
// keeping `users.status = 'active'`:
//   - allows the blocked user to authenticate (`200 /api/v1/me` with `account_blocked: true`,
//     NOT `401`), manage profile/password, and read views;
//   - returns `403 account_blocked` (`0 WARN`/`0 ERROR`) on workspace mutations & inference
//     even when their active session is the shared org (`acme`, `plan_id = 'pro'`);
//   - leaves sibling org members on `acme` completely unaffected;
//   - immediately restores access once their personal workspace returns to an active plan.
func TestCR049_AC4_OrgMemberBlockedPersonalPlanKeepsAuthAndIsolatesOrg(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededFixture(t, nil)

	// Mark Acme as kind=org on `pro` plan, and add a sibling org owner (`sibling@acme.test`)
	// so we can confirm blocking `owner@acme.test` does NOT block other org members.
	now := time.Now().UTC().Truncate(time.Microsecond)
	_ = fx.store.DB().Exec(`ALTER TABLE accounts ADD COLUMN kind TEXT NOT NULL DEFAULT 'personal'`).Error
	if err := fx.store.SetAccountKind(ctx, acmeAccountID, corestore.AccountKindOrg); err != nil {
		t.Fatalf("SetAccountKind(acme=org): %v", err)
	}
	if err := fx.store.Memberships().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		UserID:    acmeOwnerID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert owner acme membership: %v", err)
	}
	siblingID := "01J00000000000000000SIBL01"
	siblingName := "Acme Sibling"
	if err := fx.store.Users().Put(ctx, corestore.User{
		ID:          siblingID,
		Email:       "sibling@acme.test",
		DisplayName: &siblingName,
		AuthType:    "sso",
		Status:      "active",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("create sibling user: %v", err)
	}
	if err := fx.store.Memberships().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		UserID:    siblingID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert sibling membership: %v", err)
	}
	if err := fx.store.Grants().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Grant{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		UserID:    siblingID,
		Role:      "owner",
		ScopeType: "acct",
		ScopeID:   acmeAccountID,
		GrantedBy: "seed",
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert sibling grant: %v", err)
	}
	if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(siblingID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy(sibling): %v", err)
	}

	// Provision a personal workspace for owner@acme.test on the `blocked` plan while
	// keeping users.status = "active" and acme.plan_id = "pro".
	ownerPersonalID := "01J00000000000000000PER001"
	if err := fx.store.Accounts().Put(ctx, corestore.Account{
		ID:        ownerPersonalID,
		Name:      "Owner Personal",
		Slug:      "owner-personal",
		PlanID:    corestore.BlockedPlanID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("create owner personal account: %v", err)
	}
	if err := fx.store.SetAccountKind(ctx, ownerPersonalID, corestore.AccountKindPersonal); err != nil {
		t.Fatalf("SetAccountKind(personal): %v", err)
	}
	if err := fx.store.Memberships().Put(ports.WithAccount(ctx, ownerPersonalID), corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: ownerPersonalID,
		UserID:    acmeOwnerID,
		CreatedAt: now,
	}); err != nil {
		t.Fatalf("insert owner personal membership: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	auditor := enforcer.NewMemoryAuditRecorder()

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Auditor:       auditor,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	meH := enforcer.NewMeHandler(fx.enforcer, logger)
	meH.SetStore(fx.store)

	r := chi.NewRouter()
	r.Use(mw.Handler)
	r.Get("/api/v1/me", meH.GetMe)
	r.Put("/api/v1/me/password", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Get("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	r.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})
	r.Post("/api/v1/inference/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	ownerTok := mintTestToken(t, "owner@acme.test", "acme")
	siblingTok := mintTestToken(t, "sibling@acme.test", "acme")

	callAs := func(tok, method, path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Blocked org member can still authenticate (200 /me with account_blocked=true),
	// manage password, and read views, NOT 401 locked out.
	recMe := callAs(ownerTok, http.MethodGet, "/api/v1/me")
	if recMe.Code != http.StatusOK {
		t.Fatalf("blocked org member GET /api/v1/me status=%d want 200 body=%s", recMe.Code, recMe.Body.String())
	}
	var me gen.Me
	if err := json.Unmarshal(recMe.Body.Bytes(), &me); err != nil {
		t.Fatalf("decode me: %v", err)
	}
	if me.AccountBlocked == nil || !*me.AccountBlocked || me.PlanId == nil || *me.PlanId != corestore.BlockedPlanID {
		t.Fatalf("expected account_blocked=true & plan_id=blocked, got %+v", me)
	}
	if rec := callAs(ownerTok, http.MethodPut, "/api/v1/me/password"); rec.Code != http.StatusOK {
		t.Fatalf("blocked org member PUT /api/v1/me/password status=%d want 200", rec.Code)
	}
	if rec := callAs(ownerTok, http.MethodGet, "/api/v1/bots"); rec.Code != http.StatusOK {
		t.Fatalf("blocked org member GET /api/v1/bots status=%d want 200", rec.Code)
	}

	// Mutations & inference on shared org `acme` fail closed with 403 account_blocked.
	for _, path := range []string{"/api/v1/bots", "/api/v1/inference/chat/completions"} {
		rec := callAs(ownerTok, http.MethodPost, path)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("blocked org member POST %s status=%d want 403 body=%s", path, rec.Code, rec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil || prob.Code != httpx.CodeAccountBlocked {
			t.Fatalf("blocked org member POST %s problem=%+v want code=%q", path, prob, httpx.CodeAccountBlocked)
		}
	}

	// Sibling org member on `acme` remains completely unaffected.
	recSibMe := callAs(siblingTok, http.MethodGet, "/api/v1/me")
	if recSibMe.Code != http.StatusOK {
		t.Fatalf("sibling GET /api/v1/me status=%d want 200", recSibMe.Code)
	}
	var sibMe gen.Me
	if err := json.Unmarshal(recSibMe.Body.Bytes(), &sibMe); err != nil {
		t.Fatalf("decode sibling me: %v", err)
	}
	if sibMe.AccountBlocked != nil && *sibMe.AccountBlocked {
		t.Fatalf("expected sibling account_blocked=false, got %+v", sibMe)
	}
	if rec := callAs(siblingTok, http.MethodPost, "/api/v1/bots"); rec.Code != http.StatusCreated {
		t.Fatalf("sibling POST /api/v1/bots status=%d want 201 body=%s", rec.Code, rec.Body.String())
	}

	// Zero WARN/ERROR logs emitted.
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			t.Fatalf("unexpected WARN/ERROR log: %s", line)
		}
	}

	// Restoring owner's personal workspace to `free` restores org access immediately.
	if err := fx.store.DB().WithContext(ctx).Table("accounts").Where("id = ?", ownerPersonalID).Update("plan_id", "free").Error; err != nil {
		t.Fatalf("restore personal plan: %v", err)
	}
	recRestoredMe := callAs(ownerTok, http.MethodGet, "/api/v1/me")
	var restoredMe gen.Me
	if err := json.Unmarshal(recRestoredMe.Body.Bytes(), &restoredMe); err != nil {
		t.Fatalf("decode restored me: %v", err)
	}
	if restoredMe.AccountBlocked == nil || *restoredMe.AccountBlocked {
		t.Fatalf("expected account_blocked=false after restore, got %+v", restoredMe)
	}
	if rec := callAs(ownerTok, http.MethodPost, "/api/v1/bots"); rec.Code != http.StatusCreated {
		t.Fatalf("restored org member POST /api/v1/bots status=%d want 201", rec.Code)
	}
}

type failingPlanLookup struct {
	accountErr  error
	personalErr error
}

func (f failingPlanLookup) ResolveAccountID(context.Context, string) (string, string, bool) {
	return "", "", false
}

func (f failingPlanLookup) ResolveAccountPlanID(context.Context, string) (string, bool, error) {
	if f.accountErr != nil {
		return "", false, f.accountErr
	}
	return "free", true, nil
}

func (f failingPlanLookup) IsUserPersonalPlanBlocked(context.Context, string) (bool, error) {
	if f.personalErr != nil {
		return false, f.personalErr
	}
	return false, nil
}

// TestCR049_BlockedAccountStrictAllowlistAndFailClosedErrors verifies:
//   - Transient DB lookup errors on AccountPlanLookup / UserBlockedPlanLookup fail closed (503).
//   - On a blocked account, interactive screen takeover (`openComputerScreen`), WebSocket
//     upgrades, and `self:write` workspace mutations (`connectMyTeamMcpAuth`,
//     `disconnectMyTeamMcpAuth`, `approveReauthRequest`) are denied with `403 account_blocked`.
//   - Profile read/update, password change, logout, safe metadata GETs, and Platform Admin
//     recovery routes remain allowed.
func TestCR049_BlockedAccountStrictAllowlistAndFailClosedErrors(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededFixture(t, nil)

	// 1. Transient DB errors on plan lookup fail closed (503), never open.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	errMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: failingPlanLookup{accountErr: context.DeadlineExceeded},
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware(failing account lookup): %v", err)
	}
	errRouter := chi.NewRouter()
	errRouter.Use(errMW.Handler)
	errRouter.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })

	ownerTok := mintTestToken(t, "owner@acme.test", "acme")
	reqErr := httptest.NewRequest(http.MethodPost, "/api/v1/bots", nil)
	reqErr.Header.Set("Authorization", "Bearer "+ownerTok)
	recErr := httptest.NewRecorder()
	errRouter.ServeHTTP(recErr, reqErr)
	if recErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("failing account plan lookup status=%d want 503 body=%s", recErr.Code, recErr.Body.String())
	}

	errPersonalMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: failingPlanLookup{personalErr: context.DeadlineExceeded},
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware(failing personal lookup): %v", err)
	}
	errPersonalRouter := chi.NewRouter()
	errPersonalRouter.Use(errPersonalMW.Handler)
	errPersonalRouter.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusCreated) })

	reqPersErr := httptest.NewRequest(http.MethodPost, "/api/v1/bots", nil)
	reqPersErr.Header.Set("Authorization", "Bearer "+ownerTok)
	recPersErr := httptest.NewRecorder()
	errPersonalRouter.ServeHTTP(recPersErr, reqPersErr)
	if recPersErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("failing personal blocked lookup status=%d want 503 body=%s", recPersErr.Code, recPersErr.Body.String())
	}

	// 2. Strict fail-closed allowlist on a blocked account.
	if err := fx.store.DB().WithContext(ctx).Table("accounts").
		Where("id = ?", acmeAccountID).
		Update("plan_id", corestore.BlockedPlanID).Error; err != nil {
		t.Fatalf("set acme blocked: %v", err)
	}
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	okHandler := func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) }
	r := chi.NewRouter()
	r.Use(mw.Handler)
	r.Get("/api/v1/me/profile", okHandler)
	r.Patch("/api/v1/me/profile", okHandler)
	r.Put("/api/v1/me/password", okHandler)
	r.Post("/api/v1/auth/logout", okHandler)
	r.Get("/api/v1/bots", okHandler)
	r.Get("/api/v1/audit/events", okHandler)
	r.Get("/api/v1/calendar/events", okHandler)
	r.Get("/api/v1/events", okHandler)
	r.Get("/api/v1/runs/{runId}/events", okHandler)
	r.Get("/api/v1/computers/{computerId}/screen", okHandler)
	r.Put("/api/v1/me/team-mcp-servers/{serverId}/auth", okHandler)
	r.Delete("/api/v1/me/team-mcp-servers/{serverId}/auth", okHandler)
	r.Post("/api/v1/auth/reauth/requests/{requestId}/approve", okHandler)
	r.Get("/api/v1/platform/users", okHandler)

	call := func(tok, method, path string, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// Must be DENIED with 403 account_blocked:
	deniedCases := []struct {
		name    string
		method  string
		path    string
		headers map[string]string
	}{
		{name: "openComputerScreen", method: http.MethodGet, path: "/api/v1/computers/01J00000000000000000000001/screen"},
		{name: "openEventStream", method: http.MethodGet, path: "/api/v1/events"},
		{name: "streamRunEvents", method: http.MethodGet, path: "/api/v1/runs/01J00000000000000000000001/events"},
		{name: "sse_accept_on_get", method: http.MethodGet, path: "/api/v1/bots", headers: map[string]string{"Accept": "text/event-stream"}},
		{name: "ws_upgrade_on_get", method: http.MethodGet, path: "/api/v1/bots", headers: map[string]string{"Upgrade": "websocket", "Connection": "Upgrade"}},
		{name: "connectMyTeamMcpAuth", method: http.MethodPut, path: "/api/v1/me/team-mcp-servers/01J00000000000000000000001/auth"},
		{name: "disconnectMyTeamMcpAuth", method: http.MethodDelete, path: "/api/v1/me/team-mcp-servers/01J00000000000000000000001/auth"},
		{name: "approveReauthRequest", method: http.MethodPost, path: "/api/v1/auth/reauth/requests/01J00000000000000000000001/approve"},
	}
	for _, tc := range deniedCases {
		rec := call(ownerTok, tc.method, tc.path, tc.headers)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s: status=%d want 403 body=%s", tc.name, rec.Code, rec.Body.String())
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil || prob.Code != httpx.CodeAccountBlocked {
			t.Fatalf("%s: problem=%+v want code=%q", tc.name, prob, httpx.CodeAccountBlocked)
		}
	}

	// Must remain ALLOWED:
	allowedCases := []struct {
		name   string
		method string
		path   string
	}{
		{name: "getMyProfile", method: http.MethodGet, path: "/api/v1/me/profile"},
		{name: "updateMyProfile", method: http.MethodPatch, path: "/api/v1/me/profile"},
		{name: "changeMyPassword", method: http.MethodPut, path: "/api/v1/me/password"},
		{name: "logout", method: http.MethodPost, path: "/api/v1/auth/logout"},
		{name: "listBots_safe_read", method: http.MethodGet, path: "/api/v1/bots"},
		{name: "listAuditEvents_safe_read", method: http.MethodGet, path: "/api/v1/audit/events"},
		{name: "listCalendarEvents_safe_read", method: http.MethodGet, path: "/api/v1/calendar/events"},
	}
	for _, tc := range allowedCases {
		rec := call(ownerTok, tc.method, tc.path, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status=%d want 200 body=%s", tc.name, rec.Code, rec.Body.String())
		}
	}

	// Platform Admin operator route remains allowed even if the operator's active account is blocked.
	if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:operator", enforcer.PlatformDomain); err != nil {
		t.Fatalf("grant role:operator: %v", err)
	}
	if rec := call(ownerTok, http.MethodGet, "/api/v1/platform/users", nil); rec.Code != http.StatusOK {
		t.Fatalf("operator GET /api/v1/platform/users status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}

	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		if line == "" {
			continue
		}
		if strings.Contains(line, `"level":"WARN"`) || strings.Contains(line, `"level":"ERROR"`) {
			t.Fatalf("unexpected WARN/ERROR log: %s", line)
		}
	}
}
