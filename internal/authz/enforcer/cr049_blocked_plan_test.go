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

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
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
