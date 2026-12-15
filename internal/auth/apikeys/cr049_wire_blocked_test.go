package apikeys_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hugo-ai/hugo/internal/auth/apikeys"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

// TestCR049_ApikeysWireApp_EnforcesBlockedPlanEndToEnd verifies that
// `apikeys.WireApp` (which replaces `enforcer.WireApp`'s middleware inside
// `hugo-cloud`) preserves full `AccountPlanLookup` and `UserBlockedPlanLookup`
// enforcement so blocked accounts fail closed with `403 account_blocked`.
func TestCR049_ApikeysWireApp_EnforcesBlockedPlanEndToEnd(t *testing.T) {
	ctx := context.Background()
	fx := setupFixture(t, nil)

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(mapSecrets{"env:SESSION_SIGNING_KEY": testSigningKeyHex}),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Repos.Register("core.store", fx.store)
			},
			authzload.WireApp,
			enforcer.WireApp,
			apikeys.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	// Place acme onto the system-protected `blocked` plan.
	if err := fx.store.DB().WithContext(ctx).Table("accounts").
		Where("id = ?", acmeAccountID).
		Update("plan_id", corestore.BlockedPlanID).Error; err != nil {
		t.Fatalf("set acme plan_id=blocked: %v", err)
	}

	jwt := mintDevToken(t, "owner@acme.test", "acme")

	do := func(method, path string, body []byte) (*http.Response, []byte) {
		t.Helper()
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequest(method, srv.URL+path, rdr)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+jwt)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return resp, raw
	}

	// Safe self-service read `/api/v1/me` remains 200 OK.
	respMe, bodyMe := do(http.MethodGet, "/api/v1/me", nil)
	if respMe.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/me on blocked account status=%d want 200 body=%s", respMe.StatusCode, string(bodyMe))
	}

	// Mutating workspace endpoint through the `apikeys.WireApp`-replaced middleware
	// MUST return 403 account_blocked.
	respCreate, bodyCreate := do(http.MethodPost, "/api/v1/api-keys", []byte(`{"name":"blocked-key","scopes":["bot:read"]}`))
	if respCreate.StatusCode != http.StatusForbidden {
		t.Fatalf("POST /api/v1/api-keys on blocked account status=%d want 403 body=%s", respCreate.StatusCode, string(bodyCreate))
	}
	var prob httpx.Problem
	if err := json.Unmarshal(bodyCreate, &prob); err != nil || prob.Code != httpx.CodeAccountBlocked {
		t.Fatalf("POST /api/v1/api-keys problem=%+v want code=%q", prob, httpx.CodeAccountBlocked)
	}

	// Restoring acme to an active plan restores mutations immediately.
	if err := fx.store.DB().WithContext(ctx).Table("accounts").
		Where("id = ?", acmeAccountID).
		Update("plan_id", "pro").Error; err != nil {
		t.Fatalf("restore acme plan_id=pro: %v", err)
	}
	respRestored, bodyRestored := do(http.MethodPost, "/api/v1/api-keys", []byte(`{"name":"restored-key","scopes":["bot:read"]}`))
	if respRestored.StatusCode != http.StatusOK && respRestored.StatusCode != http.StatusCreated {
		t.Fatalf("POST /api/v1/api-keys after restore status=%d want 200/201 body=%s", respRestored.StatusCode, string(bodyRestored))
	}
}
