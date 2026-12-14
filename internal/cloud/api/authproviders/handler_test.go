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
	"github.com/hugo-ai/hugo/pkg/ports"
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

type stubSecrets map[string]string

func (s stubSecrets) Get(_ context.Context, ref string) (string, error) {
	v, ok := s[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (s stubSecrets) Put(_ context.Context, ref, value string) error {
	s[ref] = value
	return nil
}

func TestHandler_CloudOIDCHygieneAndGoogleActivation(t *testing.T) {
	ctx := context.Background()
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     filepath.Join(t.TempDir(), "authproviders-cloud.db"),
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

	now := time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)
	if err := cs.DB().Create(&corestore.Account{
		ID:        "01J0000000000000000000ACME",
		Name:      "Acme",
		Slug:      "acme",
		PlanID:    "pro",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create account: %v", err)
	}

	// Seed a second org for the fake IdP so each organization obeys CR-035's
	// single-active-IdP-per-organization constraint (uq_oidc_providers_one_active_per_account)
	// while both enabled providers appear in GET /api/v1/auth/providers in local/test envs.
	if err := cs.DB().Create(&corestore.Account{
		ID:        "01J0000000000000000000DEMO",
		Name:      "Demo Fake IdP Org",
		Slug:      "demo-fake-idp",
		PlanID:    "free",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create demo account: %v", err)
	}

	envSecretRef := "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET"
	// Seed fake provider + placeholder google provider (one active IdP per org).
	if err := cs.DB().Create(&corestore.OIDCProvider{
		ID:           "01J00000000000000000000050",
		AccountID:    "01J0000000000000000000DEMO",
		IDP:          "fake",
		Issuer:       "https://hugo.localtest.me/fake/idp",
		ClientID:     "hugo-web",
		RedirectURIs: corestore.StringSliceJSON{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		Enabled:      true,
	}).Error; err != nil {
		t.Fatalf("create fake provider: %v", err)
	}
	if err := cs.DB().Create(&corestore.OIDCProvider{
		ID:           "01J00000000000000000000281",
		AccountID:    "01J0000000000000000000ACME",
		IDP:          "google",
		Issuer:       "https://hugo.localtest.me/fake/idp/google",
		ClientID:     "hugo-web-google",
		SecretRef:    &envSecretRef,
		RedirectURIs: corestore.StringSliceJSON{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		Enabled:      true,
	}).Error; err != nil {
		t.Fatalf("create google provider: %v", err)
	}

	gs, err := googlejitstore.New(
		cs.DB(),
		googlejitstore.WithBaseURL("https://hugoai.smldev.net"),
		googlejitstore.WithGCPProject("hugo-517401"),
	)
	if err != nil {
		t.Fatalf("googlejitstore.New: %v", err)
	}
	if err := gs.SetProviderMetadata(ctx, "01J0000000000000000000ACME", "google", googlejitstore.ProviderMeta{
		ProviderPreset:   "google",
		JITProvision:     true,
		JITDefaultPlanID: "free",
	}); err != nil {
		t.Fatalf("SetProviderMetadata: %v", err)
	}

	fetch := func(env string, sec ports.Secrets) []gen.PublicAuthProvider {
		t.Helper()
		h, hErr := cloudauthproviders.NewHandler(cloudauthproviders.Config{
			Store:   gs,
			Env:     env,
			Secrets: sec,
		})
		if hErr != nil {
			t.Fatalf("NewHandler(%s): %v", env, hErr)
		}
		r := chi.NewRouter()
		gen.HandlerFromMux(cloudauthproviders.WrapServer(nil, h), r)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/providers", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/auth/providers (%s) status = %d; body=%s", env, rec.Code, rec.Body.String())
		}
		var list gen.PublicAuthProviderList
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		return list.Items
	}

	// 1. In local and test envs, both fake and placeholder google remain visible.
	for _, localEnv := range []string{"local", "test"} {
		items := fetch(localEnv, stubSecrets{})
		if len(items) != 2 {
			t.Fatalf("env=%s items = %+v, want 2 (google + fake)", localEnv, items)
		}
	}

	// 2. In cloud (dev/prod) with placeholder client_id and no secret, 0 providers returned.
	if items := fetch("dev", stubSecrets{}); len(items) != 0 {
		t.Fatalf("dev with placeholder creds returned %+v, want []", items)
	}

	// 3. Real issuer + placeholder -placeholder.apps.googleusercontent.com client_id is still hidden even when enabled=true.
	gsmRef := "gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-secret/versions/latest"
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").Updates(map[string]any{
		"issuer":     googlejitstore.GoogleAccountsIssuer,
		"client_id":  "12345-placeholder.apps.googleusercontent.com",
		"secret_ref": gsmRef,
		"enabled":    true,
	}).Error; err != nil {
		t.Fatalf("update placeholder suffix client_id: %v", err)
	}
	if items := fetch("dev", stubSecrets{gsmRef: "GOCSPX-real-secret-value"}); len(items) != 0 {
		t.Fatalf("dev with -placeholder.apps.googleusercontent.com returned %+v, want []", items)
	}

	// 4. Real client_id + enabled=true but missing or placeholder secret is hidden.
	realClientID := "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com"
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").Updates(map[string]any{
		"client_id": realClientID,
		"enabled":   true,
	}).Error; err != nil {
		t.Fatalf("update real client_id: %v", err)
	}
	if items := fetch("dev", stubSecrets{}); len(items) != 0 {
		t.Fatalf("dev with missing secret returned %+v, want []", items)
	}
	if items := fetch("dev", stubSecrets{gsmRef: "fake-google-oidc-client-secret-local"}); len(items) != 0 {
		t.Fatalf("dev with local fake secret returned %+v, want []", items)
	}

	// 5. Real client_id + real resolvable GSM secret returns idp=google (and still hides fake).
	items := fetch("dev", stubSecrets{gsmRef: "GOCSPX-real-secret-value"})
	if len(items) != 1 || items[0].Idp != "google" || items[0].DisplayName != "Continue with Google" {
		t.Fatalf("dev with real Google OAuth creds returned %+v, want [google]", items)
	}

	// 6. Auto-reconcile from GSM client_id + client_secret updates issuer, canonical short
	// secret_ref, redirect_uris, AND flips enabled=true when an earlier unconfigured seed stored enabled=false.
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").Updates(map[string]any{
		"issuer":        "https://hugo.localtest.me/fake/idp/google",
		"client_id":     "hugo-web-google",
		"secret_ref":    envSecretRef,
		"redirect_uris": `["https://hugo.localtest.me/api/v1/auth/sso/callback"]`,
		"enabled":       false,
	}).Error; err != nil {
		t.Fatalf("reset google provider row: %v", err)
	}
	shortGSMRef := "gsm:" + googlejitstore.GSMGoogleOIDCClientSecretID
	secWithBoth := stubSecrets{
		"gsm:hugo-google-oidc-client-id": realClientID,
		shortGSMRef:                      "GOCSPX-real-secret-value",
	}
	changed, err := gs.ReconcileCloudGoogleProvider(ctx, "dev", "https://hugoai.smldev.net", "hugo-517401", func(string) (string, bool) { return "", false }, secWithBoth)
	if err != nil || !changed {
		t.Fatalf("ReconcileCloudGoogleProvider = (%v, %v), want (true, nil)", changed, err)
	}
	var updated corestore.OIDCProvider
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").First(&updated).Error; err != nil {
		t.Fatalf("reload google provider: %v", err)
	}
	if updated.ClientID != realClientID || updated.Issuer != googlejitstore.GoogleAccountsIssuer || !updated.Enabled {
		t.Fatalf("reconciled provider = %+v (want enabled=true)", updated)
	}
	if updated.SecretRef == nil || *updated.SecretRef != shortGSMRef {
		t.Fatalf("reconciled secret_ref = %v, want %s", updated.SecretRef, shortGSMRef)
	}
	wantRedirects := []string{
		"https://hugoai.smldev.net/api/v1/auth/sso/callback",
		"https://hugoai.smldev.net/",
	}
	if len(updated.RedirectURIs) != 2 || updated.RedirectURIs[0] != wantRedirects[0] || updated.RedirectURIs[1] != wantRedirects[1] {
		t.Fatalf("reconciled redirect_uris = %v, want %v", updated.RedirectURIs, wantRedirects)
	}
	if got := fetch("dev", secWithBoth); len(got) != 1 || got[0].Idp != "google" {
		t.Fatalf("GET /api/v1/auth/providers after reconcile = %+v, want [google]", got)
	}

	// 7. Explicit HUGO_GOOGLE_OIDC_SECRET_REF override replaces an existing gsm: ref.
	overrideRef := "gsm:projects/hugo-517401/secrets/hugo-google-oidc-client-secret/versions/2"
	secWithOverride := stubSecrets{
		"gsm:hugo-google-oidc-client-id": realClientID,
		overrideRef:                      "GOCSPX-override-secret-value",
	}
	changedOverride, err := gs.ReconcileCloudGoogleProvider(ctx, "dev", "https://hugoai.smldev.net", "hugo-517401", func(k string) (string, bool) {
		if k == googlejitstore.EnvGoogleOIDCSecretRef {
			return overrideRef, true
		}
		return "", false
	}, secWithOverride)
	if err != nil || !changedOverride {
		t.Fatalf("ReconcileCloudGoogleProvider (explicit override) = (%v, %v), want (true, nil)", changedOverride, err)
	}
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").First(&updated).Error; err != nil {
		t.Fatalf("reload google provider after override: %v", err)
	}
	if updated.SecretRef == nil || *updated.SecretRef != overrideRef {
		t.Fatalf("overridden secret_ref = %v, want %s", updated.SecretRef, overrideRef)
	}

	// 8. Admin-disabled already-configured Google row MUST stay enabled=false across subsequent reconciles.
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").Update("enabled", false).Error; err != nil {
		t.Fatalf("admin disable google provider: %v", err)
	}
	changedAfterDisable, err := gs.ReconcileCloudGoogleProvider(ctx, "dev", "https://hugoai.smldev.net", "hugo-517401", func(string) (string, bool) { return "", false }, secWithOverride)
	if err != nil {
		t.Fatalf("ReconcileCloudGoogleProvider (after admin disable) err = %v", err)
	}
	if changedAfterDisable {
		t.Fatalf("ReconcileCloudGoogleProvider unexpectedly modified admin-disabled provider")
	}
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").First(&updated).Error; err != nil {
		t.Fatalf("reload google provider after admin disable: %v", err)
	}
	if updated.Enabled {
		t.Fatalf("admin-disabled google provider was unexpectedly re-enabled")
	}

	// 9. Multiple unconfigured Google rows across accounts: at most 1 (the canonical seeded row)
	// becomes enabled=true so EnabledByIDP never hits ErrDuplicateEnabledIDP.
	if err := cs.DB().Create(&corestore.Account{
		ID:        "01J0000000000000000000GLOB",
		Name:      "Globex",
		Slug:      "globex",
		PlanID:    "free",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create second account: %v", err)
	}
	if err := cs.DB().Table("oidc_providers").Where("id = ?", googlejitstore.SeededGoogleOIDCProviderID).Updates(map[string]any{
		"issuer":     "https://hugo.localtest.me/fake/idp/google",
		"client_id":  "hugo-web-google",
		"secret_ref": envSecretRef,
		"enabled":    false,
	}).Error; err != nil {
		t.Fatalf("reset canonical google provider: %v", err)
	}
	// Insert a second unconfigured google row with a lexicographically smaller ID to
	// verify canonical row 01J00000000000000000000281 is prioritized and total enabled == 1.
	if err := cs.DB().Create(&corestore.OIDCProvider{
		ID:           "01J00000000000000000000100",
		AccountID:    "01J0000000000000000000GLOB",
		IDP:          "google",
		Issuer:       "https://hugo.localtest.me/fake/idp/google",
		ClientID:     "hugo-web-google",
		SecretRef:    &envSecretRef,
		RedirectURIs: corestore.StringSliceJSON{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		Enabled:      false,
	}).Error; err != nil {
		t.Fatalf("create second google provider: %v", err)
	}
	changedMulti, err := gs.ReconcileCloudGoogleProvider(ctx, "dev", "https://hugoai.smldev.net", "hugo-517401", func(string) (string, bool) { return "", false }, secWithBoth)
	if err != nil || !changedMulti {
		t.Fatalf("ReconcileCloudGoogleProvider (multi) = (%v, %v), want (true, nil)", changedMulti, err)
	}
	var allGoogle []corestore.OIDCProvider
	if err := cs.DB().Table("oidc_providers").Where("idp = ?", "google").Order("id ASC").Find(&allGoogle).Error; err != nil {
		t.Fatalf("query all google rows: %v", err)
	}
	enabledCount := 0
	var enabledID string
	for _, r := range allGoogle {
		if r.Enabled {
			enabledCount++
			enabledID = r.ID
		}
	}
	if enabledCount != 1 || enabledID != googlejitstore.SeededGoogleOIDCProviderID {
		t.Fatalf("multi-row enabledCount=%d enabledID=%q, want 1 and %q (rows=%+v)", enabledCount, enabledID, googlejitstore.SeededGoogleOIDCProviderID, allGoogle)
	}
	if cfg, ok, err := gs.GetEnabledProvider(ctx, "google"); err != nil || !ok || cfg.ID != googlejitstore.SeededGoogleOIDCProviderID {
		t.Fatalf("GetEnabledProvider(google) after multi-row reconcile = (%+v, %v, %v), want id=%q", cfg, ok, err, googlejitstore.SeededGoogleOIDCProviderID)
	}

	// 10. Partial reconcile (valid client_id + missing/failing secret) leaves unactivated seed row
	//     untouched (placeholder client_id + enabled=false) so a subsequent reconcile once the
	//     secret becomes available atomically activates and enables it!
	if err := cs.DB().Table("oidc_providers").Where("id = ?", "01J00000000000000000000100").Delete(&corestore.OIDCProvider{}).Error; err != nil {
		t.Fatalf("delete second google provider: %v", err)
	}
	if err := cs.DB().Table("oidc_providers").Where("id = ?", googlejitstore.SeededGoogleOIDCProviderID).Updates(map[string]any{
		"issuer":     "https://hugo.localtest.me/fake/idp/google",
		"client_id":  "hugo-web-google",
		"secret_ref": envSecretRef,
		"enabled":    false,
	}).Error; err != nil {
		t.Fatalf("reset canonical google provider for partial reconcile: %v", err)
	}
	secOnlyClientID := stubSecrets{
		"gsm:hugo-google-oidc-client-id": realClientID,
	}
	changedPartial, err := gs.ReconcileCloudGoogleProvider(ctx, "dev", "https://hugoai.smldev.net", "hugo-517401", func(string) (string, bool) { return "", false }, secOnlyClientID)
	if err != nil {
		t.Fatalf("ReconcileCloudGoogleProvider (partial) err = %v", err)
	}
	if changedPartial {
		t.Fatalf("partial reconcile (missing secret) unexpectedly mutated unactivated seed row")
	}
	if err := cs.DB().Table("oidc_providers").Where("id = ?", googlejitstore.SeededGoogleOIDCProviderID).First(&updated).Error; err != nil {
		t.Fatalf("reload canonical row after partial reconcile: %v", err)
	}
	if updated.ClientID != "hugo-web-google" || updated.Enabled {
		t.Fatalf("partial reconcile corrupted unactivated seed row: %+v", updated)
	}
	// Now supply the secret too -> 2nd reconcile atomically writes real client_id, issuer, secret_ref, AND enabled=true!
	changedComplete, err := gs.ReconcileCloudGoogleProvider(ctx, "dev", "https://hugoai.smldev.net", "hugo-517401", func(string) (string, bool) { return "", false }, secWithBoth)
	if err != nil || !changedComplete {
		t.Fatalf("ReconcileCloudGoogleProvider (after secret populated) = (%v, %v), want (true, nil)", changedComplete, err)
	}
	if err := cs.DB().Table("oidc_providers").Where("id = ?", googlejitstore.SeededGoogleOIDCProviderID).First(&updated).Error; err != nil {
		t.Fatalf("reload canonical row after complete reconcile: %v", err)
	}
	if updated.ClientID != realClientID || updated.Issuer != googlejitstore.GoogleAccountsIssuer || !updated.Enabled {
		t.Fatalf("post-partial complete reconcile = %+v, want real client_id, GoogleAccountsIssuer, enabled=true", updated)
	}

	// 11. Admin-disabled already-activated row using `env:HUGO_GOOGLE_OIDC_CLIENT_SECRET` rotating to
	//     `gsm:hugo-google-oidc-client-secret` updates secret_ref while staying enabled=false!
	if err := cs.DB().Table("oidc_providers").Where("id = ?", googlejitstore.SeededGoogleOIDCProviderID).Updates(map[string]any{
		"issuer":     googlejitstore.GoogleAccountsIssuer,
		"client_id":  realClientID,
		"secret_ref": envSecretRef,
		"enabled":    false,
	}).Error; err != nil {
		t.Fatalf("setup admin-disabled env-secret cloud google row: %v", err)
	}
	changedRotate, err := gs.ReconcileCloudGoogleProvider(ctx, "dev", "https://hugoai.smldev.net", "hugo-517401", func(string) (string, bool) { return "", false }, secWithBoth)
	if err != nil || !changedRotate {
		t.Fatalf("ReconcileCloudGoogleProvider (env->gsm rotation on admin-disabled row) = (%v, %v), want (true, nil)", changedRotate, err)
	}
	if err := cs.DB().Table("oidc_providers").Where("id = ?", googlejitstore.SeededGoogleOIDCProviderID).First(&updated).Error; err != nil {
		t.Fatalf("reload canonical row after env->gsm rotation: %v", err)
	}
	if updated.SecretRef == nil || *updated.SecretRef != shortGSMRef {
		t.Fatalf("rotated secret_ref = %v, want %s", updated.SecretRef, shortGSMRef)
	}
	if updated.Enabled {
		t.Fatalf("admin-disabled env-secret cloud google row was unexpectedly re-enabled on secret_ref rotation")
	}
}
