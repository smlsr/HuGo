package authproviders_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	cloudauthproviders "github.com/hugo-ai/hugo/internal/cloud/api/authproviders"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
)

func TestHandler_ListPublicAuthProvidersSanitizedAndScoped(t *testing.T) {
	ctx := context.Background()
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "authproviders.db"),
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	defer cs.Close()
	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if err := googlejitstore.EnsureSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	now := time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)
	if err := cs.DB().Create(&corestore.Account{ID: "01J00000000000000000000010", Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now}).Error; err != nil {
		t.Fatalf("create account: %v", err)
	}
	secretRef := "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET"
	if err := cs.DB().Create(&corestore.OIDCProvider{
		ID:           "01J00000000000000000000281",
		AccountID:    "01J00000000000000000000010",
		IDP:          "google",
		Issuer:       "https://hugo.localtest.me/fake/idp/google",
		ClientID:     "hugo-web-google",
		SecretRef:    &secretRef,
		RedirectURIs: corestore.StringSliceJSON{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		Enabled:      true,
	}).Error; err != nil {
		t.Fatalf("create provider: %v", err)
	}

	gs, err := googlejitstore.New(cs.DB())
	if err != nil {
		t.Fatalf("googlejitstore.New: %v", err)
	}
	if err := gs.SetProviderMetadata(ctx, "01J00000000000000000000010", "google", googlejitstore.ProviderMeta{
		ProviderPreset:   "google",
		JITProvision:     true,
		JITDefaultPlanID: "free",
	}); err != nil {
		t.Fatalf("SetProviderMetadata: %v", err)
	}

	h, err := cloudauthproviders.NewHandler(cloudauthproviders.Config{Store: gs})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(cloudauthproviders.WrapServer(nil, h), r)

	// 1. Unauthenticated GET /api/v1/auth/providers returns google preset without secrets.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/auth/providers", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	raw := rec.Body.String()
	for _, forbidden := range []string{"secret_ref", "HUGO_GOOGLE_OIDC_CLIENT_SECRET", "hugo-web-google"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("response leaked %q: %s", forbidden, raw)
		}
	}
	if rec.Header().Get("X-Hugo-Version") == "" {
		t.Errorf("expected X-Hugo-Version header")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	var list gen.PublicAuthProviderList
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if len(list.Items) != 1 || list.Items[0].Idp != "google" || list.Items[0].ProviderPreset != gen.OidcProviderPresetGoogle || !list.Items[0].JitProvision {
		t.Fatalf("unexpected providers list: %+v", list)
	}
	if list.Items[0].StartUrl != "/api/v1/auth/sso/start?idp=google" {
		t.Errorf("start_url = %q, want /api/v1/auth/sso/start?idp=google", list.Items[0].StartUrl)
	}

	// 2. Unknown account_slug returns empty list without leaking existence.
	reqUnknown := httptest.NewRequest(http.MethodGet, "/api/v1/auth/providers?account_slug=nonexistent", nil)
	recUnknown := httptest.NewRecorder()
	r.ServeHTTP(recUnknown, reqUnknown)
	if recUnknown.Code != http.StatusOK {
		t.Fatalf("unknown account_slug status = %d, want 200", recUnknown.Code)
	}
	var emptyList gen.PublicAuthProviderList
	if err := json.Unmarshal(recUnknown.Body.Bytes(), &emptyList); err != nil {
		t.Fatalf("unmarshal empty list: %v", err)
	}
	if len(emptyList.Items) != 0 {
		t.Fatalf("expected 0 items for unknown slug, got %d", len(emptyList.Items))
	}

	// 3. Invalid account_slug returns 400 problem+json.
	reqBad := httptest.NewRequest(http.MethodGet, "/api/v1/auth/providers?account_slug=BAD!!SLUG", nil)
	recBad := httptest.NewRecorder()
	r.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("invalid account_slug status = %d, want 400", recBad.Code)
	}

	// 4. Verify WireApp registers handler cleanly on an API App.
	a, err := app.New(ctx, app.Config{Role: app.RoleAPI}, app.WithRegistrations(
		func(a *app.App) {
			a.Repos.Register("core.store", cs)
		},
		cloudauthproviders.WireApp,
	))
	if err != nil {
		t.Fatalf("app.New with WireApp: %v", err)
	}
	if _, ok := a.Repos.Lookup(cloudauthproviders.RepoNameHandler); !ok {
		t.Fatalf("WireApp did not register %s", cloudauthproviders.RepoNameHandler)
	}
}
