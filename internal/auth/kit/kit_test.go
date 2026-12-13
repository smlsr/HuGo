package kit_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	sso "github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	"github.com/ttec-digital-humanify/ssokit/memstore"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"
	"github.com/ttec-digital-humanify/ssokit/provider"
	"github.com/ttec-digital-humanify/ssokit/scim"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type noopLogExporter struct{}

func (noopLogExporter) Export(context.Context, []sdklog.Record) error { return nil }
func (noopLogExporter) Shutdown(context.Context) error                { return nil }
func (noopLogExporter) ForceFlush(context.Context) error              { return nil }

type recordedMetadata struct {
	Issuer   string `json:"issuer"`
	Audience string `json:"audience"`
	KID      string `json:"kid"`
	Nonce    string `json:"nonce"`
	JWKSFile string `json:"jwks_file"`
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	for _, rel := range []string{
		"go.mod",
		filepath.Join("fixtures", "data", "idp", "tokens", "metadata.json"),
		filepath.Join("scripts", "lint", "authlibs.sh"),
	} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("expected %s under repo root %s: %v", rel, root, err)
		}
	}
	return root
}

func readFixtureToken(t *testing.T, root, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "fixtures", "data", "idp", "tokens", name))
	if err != nil {
		t.Fatalf("read token fixture %s: %v", name, err)
	}
	return strings.TrimSpace(string(raw))
}

func loadRecordedMetadata(t *testing.T, root string) recordedMetadata {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "fixtures", "data", "idp", "tokens", "metadata.json"))
	if err != nil {
		t.Fatalf("read metadata.json: %v", err)
	}
	var meta recordedMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("unmarshal metadata.json: %v", err)
	}
	return meta
}

func newJWKSServer(t *testing.T, root, jwksFile string) *httptest.Server {
	t.Helper()
	jwksBytes, err := os.ReadFile(filepath.Join(root, "fixtures", "data", "idp", "tokens", jwksFile))
	if err != nil {
		t.Fatalf("read %s: %v", jwksFile, err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwksBytes)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newSeededMemDirectory() *memstore.Directory {
	dir := memstore.NewDirectory()
	dir.PutAccount(link.Account{
		ID:     "u-owner-acme",
		Org:    "acme",
		Active: true,
		SSO:    true,
	}, "owner@acme.test")
	dir.PutAccount(link.Account{
		ID:     "u-unverified-acme",
		Org:    "acme",
		Active: true,
		SSO:    true,
	}, "unverified@acme.test")
	dir.PutAccount(link.Account{
		ID:     "u-nogroups-acme",
		Org:    "acme",
		Active: true,
		SSO:    true,
	}, "nogroups@acme.test")
	dir.PutAccount(link.Account{
		ID:     "u-multi-acme",
		Org:    "acme",
		Active: true,
		SSO:    true,
	}, "multi@acme.test")
	dir.PutAccount(link.Account{
		ID:     "u-multi-globex",
		Org:    "globex",
		Active: true,
		SSO:    true,
	}, "multi@acme.test")

	dir.PutGroupRole(link.GroupRole{
		Org:       "acme",
		IDP:       "fake",
		Group:     "hugo-owners",
		Role:      "owner",
		ScopeType: "acct",
		ScopeID:   "acme",
	})
	dir.PutGroupRole(link.GroupRole{
		Org:       "globex",
		IDP:       "fake",
		Group:     "hugo-members",
		Role:      "member",
		ScopeType: "acct",
		ScopeID:   "globex",
	})
	// Cross-account escalation row that ScopePolicy must reject.
	dir.PutGroupRole(link.GroupRole{
		Org:       "acme",
		IDP:       "fake",
		Group:     "hugo-owners",
		Role:      "operator",
		ScopeType: "platform",
		ScopeID:   "*",
	})
	return dir
}

func hugoScopePolicy(_ context.Context, org string, m link.GroupRole) (bool, error) {
	if m.ScopeType != "acct" || m.ScopeID != org || m.ScopeID == "*" {
		return false, nil
	}
	return true, nil
}

func TestAC1_RecordedTokensLinkerOverMemstore(t *testing.T) {
	root := repoRoot(t)
	meta := loadRecordedMetadata(t, root)
	jwksSrv := newJWKSServer(t, root, meta.JWKSFile)

	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	dir := newSeededMemDirectory()

	issuersJSON := fmt.Sprintf(
		`{"fake":{"issuer":%q,"audience":%q,"groups_claim":"groups","jwks_uri":%q}}`,
		meta.Issuer, meta.Audience, jwksSrv.URL,
	)

	k, err := kit.New(kit.Config{
		StaticIssuersJSON: issuersJSON,
		HTTPClient:        jwksSrv.Client(),
		Directory:         dir,
		Policy:            hugoScopePolicy,
		Now:               func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	ctx := context.Background()

	t.Run("good_token_binds_and_syncs_grants", func(t *testing.T) {
		goodJWT := readFixtureToken(t, root, "good.jwt")
		id, accounts, err := k.ValidateAndLink(ctx, "fake", goodJWT, meta.Nonce)
		if err != nil {
			t.Fatalf("ValidateAndLink(good.jwt): %v", err)
		}
		if id.IDP != "fake" || id.Subject != "fake-sub-owner-acme" || id.Email != "owner@acme.test" || !id.EmailTrusted {
			t.Fatalf("unexpected identity: %+v", id)
		}
		if len(accounts) != 1 {
			t.Fatalf("got %d accounts, want 1: %+v", len(accounts), accounts)
		}
		acct := accounts[0]
		if acct.ID != "u-owner-acme" || acct.Org != "acme" {
			t.Fatalf("unexpected account: %+v", acct)
		}
		if acct.IDP != "fake" || acct.Subject != "fake-sub-owner-acme" {
			t.Fatalf("account not bound to fake/fake-sub-owner-acme: %+v", acct)
		}
		if len(acct.Grants) != 1 {
			t.Fatalf("got %d grants (expected ScopePolicy to admit acct:acme and block platform:*): %+v", len(acct.Grants), acct.Grants)
		}
		g := acct.Grants[0]
		if g.Role != "owner" || g.ScopeType != "acct" || g.ScopeID != "acme" || g.GrantedBy != link.GrantedBy("fake") {
			t.Fatalf("unexpected synced grant: %+v", g)
		}
		lastLogin, ok := dir.LastLogin("u-owner-acme")
		if !ok || !lastLogin.Equal(fixedNow) {
			t.Fatalf("lastLogin = (%v, %v), want %v", lastLogin, ok, fixedNow)
		}
		if gotGroups := dir.Groups("u-owner-acme", "fake"); !slices.Equal(gotGroups, []string{"hugo-owners"}) {
			t.Fatalf("stored groups = %v, want [hugo-owners]", gotGroups)
		}
	})

	t.Run("invalid_recorded_tokens_rejected_with_ErrInvalidToken", func(t *testing.T) {
		invalidCases := []struct {
			name  string
			file  string
			idp   string
			nonce string
		}{
			{name: "expired", file: "expired.jwt", idp: "fake", nonce: meta.Nonce},
			{name: "wrong_issuer", file: "wrong_issuer.jwt", idp: "fake", nonce: meta.Nonce},
			{name: "wrong_audience", file: "wrong_audience.jwt", idp: "fake", nonce: meta.Nonce},
			{name: "bad_signature", file: "bad_signature.jwt", idp: "fake", nonce: meta.Nonce},
			{name: "wrong_nonce", file: "good.jwt", idp: "fake", nonce: "mismatched-nonce"},
			{name: "unknown_idp", file: "good.jwt", idp: "unconfigured", nonce: meta.Nonce},
		}
		for _, tc := range invalidCases {
			t.Run(tc.name, func(t *testing.T) {
				tok := readFixtureToken(t, root, tc.file)
				_, err := k.Validate(ctx, tc.idp, tok, tc.nonce)
				if !errors.Is(err, ssooidc.ErrInvalidToken) {
					t.Fatalf("Validate(%s) err = %v, want ErrInvalidToken", tc.name, err)
				}
			})
		}
	})

	t.Run("unverified_email_never_matches", func(t *testing.T) {
		tok := readFixtureToken(t, root, "unverified_email.jwt")
		id, err := k.Validate(ctx, "fake", tok, meta.Nonce)
		if err != nil {
			t.Fatalf("Validate(unverified_email.jwt): %v", err)
		}
		if id.EmailTrusted {
			t.Fatalf("expected EmailTrusted=false for unverified_email.jwt")
		}
		_, err = k.Link(ctx, id)
		if !errors.Is(err, link.ErrUnknownUser) {
			t.Fatalf("Link(unverified_email) err = %v, want ErrUnknownUser", err)
		}
	})

	t.Run("unknown_user_refused_and_audited_without_email", func(t *testing.T) {
		beforeEvents := len(dir.Events())
		tok := readFixtureToken(t, root, "unknown_user.jwt")
		_, _, err := k.ValidateAndLink(ctx, "fake", tok, meta.Nonce)
		if !errors.Is(err, link.ErrUnknownUser) {
			t.Fatalf("ValidateAndLink(unknown_user.jwt) err = %v, want ErrUnknownUser", err)
		}
		events := dir.Events()[beforeEvents:]
		if len(events) != 1 || events[0].Action != link.ActionUnknownUser {
			t.Fatalf("expected 1 sso_unknown_user audit event, got %+v", events)
		}
		rawEv, _ := json.Marshal(events[0])
		if strings.Contains(string(rawEv), "unknown@stranger.test") {
			t.Fatalf("unknown_user audit event leaked email: %s", rawEv)
		}
	})

	t.Run("multi_account_returns_all_active_accounts", func(t *testing.T) {
		tok := readFixtureToken(t, root, "multi_account.jwt")
		_, accounts, err := k.ValidateAndLink(ctx, "fake", tok, meta.Nonce)
		if err != nil {
			t.Fatalf("ValidateAndLink(multi_account.jwt): %v", err)
		}
		if len(accounts) != 2 {
			t.Fatalf("got %d accounts, want 2: %+v", len(accounts), accounts)
		}
		orgs := []string{accounts[0].Org, accounts[1].Org}
		slices.Sort(orgs)
		if !slices.Equal(orgs, []string{"acme", "globex"}) {
			t.Fatalf("multi_account orgs = %v, want [acme globex]", orgs)
		}
	})

	t.Run("no_groups_links_with_zero_grants", func(t *testing.T) {
		tok := readFixtureToken(t, root, "no_groups.jwt")
		_, accounts, err := k.ValidateAndLink(ctx, "fake", tok, meta.Nonce)
		if err != nil {
			t.Fatalf("ValidateAndLink(no_groups.jwt): %v", err)
		}
		if len(accounts) != 1 || len(accounts[0].Grants) != 0 {
			t.Fatalf("unexpected no_groups accounts: %+v", accounts)
		}
	})
}

func TestAC2_ErrorMappingIdentical401ForLinkRefusals(t *testing.T) {
	refusals := []struct {
		name string
		err  error
	}{
		{name: "ErrUnknownUser", err: link.ErrUnknownUser},
		{name: "ErrNoActiveAccount", err: link.ErrNoActiveAccount},
		{name: "ErrBindRace", err: link.ErrBindRace},
		{name: "wrapped_ErrBindRace", err: fmt.Errorf("tx failed: %w", link.ErrBindRace)},
		{name: "ErrInvalidToken", err: ssooidc.ErrInvalidToken},
	}

	var baselineBody []byte
	for _, tc := range refusals {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		kit.WriteError(rec, req, tc.err)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status = %d, want 401", tc.name, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != httpx.ContentTypeProblemJSON {
			t.Fatalf("%s: Content-Type = %q, want %q", tc.name, ct, httpx.ContentTypeProblemJSON)
		}

		var p httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatalf("%s: unmarshal Problem: %v", tc.name, err)
		}
		if p.Status != http.StatusUnauthorized || p.Code != httpx.CodeInvalidCredentials {
			t.Fatalf("%s: Problem = %+v, want 401 invalid_credentials", tc.name, p)
		}
		if p.Pointer != "" {
			t.Fatalf("%s: unexpected pointer %q on 401 refusal", tc.name, p.Pointer)
		}

		if baselineBody == nil {
			baselineBody = append([]byte(nil), rec.Body.Bytes()...)
		} else if !bytes.Equal(rec.Body.Bytes(), baselineBody) {
			t.Fatalf("%s: body differs from baseline:\ngot:  %s\nwant: %s", tc.name, rec.Body.String(), baselineBody)
		}
	}

	t.Run("browser_state_maps_to_401_invalid_state", func(t *testing.T) {
		p := kit.MapError(ssooidc.ErrBrowserState)
		if p.Status != http.StatusUnauthorized || p.Code != kit.CodeInvalidState {
			t.Fatalf("MapError(ErrBrowserState) = %+v, want 401 invalid_state", p)
		}
	})

	t.Run("return_to_maps_to_422_validation_failed_with_pointer", func(t *testing.T) {
		p := kit.MapError(ssooidc.ErrReturnTo)
		if p.Status != http.StatusUnprocessableEntity || p.Code != httpx.CodeValidationFailed || p.Pointer != "/return_to" {
			t.Fatalf("MapError(ErrReturnTo) = %+v, want 422 validation_failed pointer=/return_to", p)
		}
	})

	t.Run("provider_field_error_maps_to_422_validation_failed_with_pointer", func(t *testing.T) {
		err := provider.Validate(provider.Normalize(provider.Provider{
			Org:      "acme",
			IDP:      "okta",
			Issuer:   "not-a-url",
			ClientID: "cid",
		}))
		p := kit.MapError(err)
		if p.Status != http.StatusUnprocessableEntity || p.Code != httpx.CodeValidationFailed || p.Pointer != "/issuer" {
			t.Fatalf("MapError(FieldError) = %+v, want 422 validation_failed pointer=/issuer", p)
		}
	})

	t.Run("provider_unavailable_maps_to_503_upstream_unavailable", func(t *testing.T) {
		p := kit.MapError(fmt.Errorf("discovery failed: %w", ssooidc.ErrProviderUnavailable))
		if p.Status != http.StatusServiceUnavailable || p.Code != httpx.CodeUpstreamUnavailable {
			t.Fatalf("MapError(ErrProviderUnavailable) = %+v, want 503 upstream_unavailable", p)
		}
	})

	t.Run("scim_error_writes_scim_status_and_body", func(t *testing.T) {
		scimErr := scim.Bad(scim.InvalidFilter, "only eq filters are supported")
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil)
		kit.WriteError(rec, req, scimErr)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("SCIM status = %d, want 400", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != kit.ContentTypeSCIMJSON {
			t.Fatalf("SCIM Content-Type = %q, want %q", ct, kit.ContentTypeSCIMJSON)
		}
		var body kit.SCIMErrorBody
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal SCIMErrorBody: %v", err)
		}
		if !slices.Equal(body.Schemas, []string{scim.SchemaError}) || body.Status != "400" || body.SCIMType != scim.InvalidFilter {
			t.Fatalf("unexpected SCIMErrorBody: %+v", body)
		}
	})

	t.Run("unknown_error_maps_to_safe_500_without_leaking_details", func(t *testing.T) {
		p := kit.MapError(errors.New("postgres://hugo:supersecret@db:5432/hugo owner@acme.test"))
		if p.Status != http.StatusInternalServerError || p.Code != httpx.CodeInternal {
			t.Fatalf("MapError(unknown) = %+v, want 500 internal", p)
		}
		if strings.Contains(p.Detail, "supersecret") || strings.Contains(p.Detail, "owner@acme.test") {
			t.Fatalf("500 detail leaked sensitive error text: %q", p.Detail)
		}
	})
}

func TestAC3_AuthLibsLintRejectsThirdPartyAuthSDKs(t *testing.T) {
	root := repoRoot(t)
	lintScript := filepath.Join(root, "scripts", "lint", "authlibs.sh")

	runLint := func(dir string) (int, string) {
		cmd := exec.Command("bash", lintScript, "--root", dir)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return 0, string(out)
		}
		if exitErr, ok := err.(*exec.ExitError); ok {
			return exitErr.ExitCode(), string(out)
		}
		t.Fatalf("run authlibs.sh: %v\n%s", err, out)
		return -1, string(out)
	}

	cases := []struct {
		name        string
		files       map[string]string
		wantExit    int
		wantContain []string
	}{
		{
			name: "auth0_go_import_fails_naming_import",
			files: map[string]string{
				"internal/auth/bad.go": `package auth

import (
	"github.com/auth0/go-auth0/management"
)

var _ = management.New
`,
			},
			wantExit: 1,
			wantContain: []string{
				"internal/auth/bad.go",
				"github.com/auth0/go-auth0/management",
			},
		},
		{
			name: "okta_and_entra_and_keycloak_go_imports_fail",
			files: map[string]string{
				"internal/auth/vendors.go": `package auth

import (
	"github.com/okta/okta-jwt-verifier-golang"
	"github.com/AzureAD/microsoft-authentication-library-for-go/apps/confidential"
	"github.com/Nerzal/gocloak/v13"
)

var _, _, _ = jwtverifier.JwtVerifier{}, confidential.Client{}, gocloak.NewClient
`,
			},
			wantExit: 1,
			wantContain: []string{
				"github.com/okta/okta-jwt-verifier-golang",
				"github.com/AzureAD/microsoft-authentication-library-for-go/apps/confidential",
				"github.com/Nerzal/gocloak/v13",
			},
		},
		{
			name: "cognito_firebase_clerk_supabase_go_imports_fail",
			files: map[string]string{
				"internal/auth/more.go": `package auth

import (
	"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider"
	"firebase.google.com/go/v4/auth"
	"github.com/clerk/clerk-sdk-go/v2"
	"github.com/supabase-community/gotrue-go"
)

var _, _, _, _ = cognitoidentityprovider.New, auth.Client{}, clerk.SetKey, gotrue.New
`,
			},
			wantExit: 1,
			wantContain: []string{
				"github.com/aws/aws-sdk-go-v2/service/cognitoidentityprovider",
				"firebase.google.com/go/v4/auth",
				"github.com/clerk/clerk-sdk-go/v2",
				"github.com/supabase-community/gotrue-go",
			},
		},
		{
			name: "hand_rolled_direct_go_oidc_and_oauth2_imports_fail",
			files: map[string]string{
				"internal/auth/handrolled.go": `package auth

import (
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

var _, _ = oidc.NewProvider, oauth2.Config{}
`,
			},
			wantExit: 1,
			wantContain: []string{
				"internal/auth/handrolled.go",
				"github.com/coreos/go-oidc/v3/oidc",
				"golang.org/x/oauth2",
			},
		},
		{
			name: "go_mod_direct_auth_sdk_and_direct_go_oidc_fail",
			files: map[string]string{
				"go.mod": `module example.com/bad

go 1.26.0

require (
	github.com/clerk/clerk-sdk-go/v2 v2.0.0
	github.com/coreos/go-oidc/v3 v3.11.0
)
`,
			},
			wantExit: 1,
			wantContain: []string{
				"go.mod",
				"github.com/clerk/clerk-sdk-go/v2",
				"github.com/coreos/go-oidc/v3",
			},
		},
		{
			name: "web_nextauth_and_flutter_firebase_auth_fail",
			files: map[string]string{
				"apps/web/package.json":        `{"dependencies":{"next-auth":"^5.0.0"}}`,
				"apps/web/src/login.ts":        `import { signIn } from "@auth0/auth0-react"; export const x = signIn;`,
				"apps/hugo_app/pubspec.yaml":   "dependencies:\n  firebase_auth: ^5.0.0\n",
				"apps/hugo_app/lib/login.dart": "import 'package:auth0_flutter/auth0_flutter.dart';\n",
			},
			wantExit: 1,
			wantContain: []string{
				"next-auth",
				"@auth0/auth0-react",
				"firebase_auth",
				"auth0_flutter",
			},
		},
		{
			name: "clean_ssokit_repo_with_indirect_oidc_in_go_mod_passes",
			files: map[string]string{
				"go.mod": `module github.com/hugo-ai/hugo

go 1.26.0

require (
	github.com/ttec-digital-humanify/ssokit v0.0.0
)

require (
	github.com/coreos/go-oidc/v3 v3.11.0 // indirect
	golang.org/x/oauth2 v0.28.0 // indirect
)
`,
				"internal/auth/kit/kit.go": `package kit

import (
	sso "github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	"github.com/ttec-digital-humanify/ssokit/oidc"
)

// Comments naming auth0, okta, next-auth, or firebase_auth are ignored.
var _, _, _ = sso.Identity{}, link.Account{}, oidc.ErrInvalidToken
`,
			},
			wantExit: 0,
			wantContain: []string{
				"[lint/authlibs] OK",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tmp := t.TempDir()
			for rel, content := range tc.files {
				full := filepath.Join(tmp, rel)
				if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", full, err)
				}
				if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
					t.Fatalf("write %s: %v", full, err)
				}
			}

			code, out := runLint(tmp)
			if code != tc.wantExit {
				t.Fatalf("authlibs.sh exit = %d, want %d\noutput:\n%s", code, tc.wantExit, out)
			}
			for _, needle := range tc.wantContain {
				if !strings.Contains(out, needle) {
					t.Errorf("authlibs.sh output missing %q:\n%s", needle, out)
				}
			}
		})
	}

	t.Run("real_repository_checkout_passes", func(t *testing.T) {
		code, out := runLint(root)
		if code != 0 {
			t.Fatalf("authlibs.sh failed on repository checkout (exit %d):\n%s", code, out)
		}
		if !strings.Contains(out, "[lint/authlibs] OK") {
			t.Errorf("unexpected authlibs.sh output:\n%s", out)
		}
	})
}

func TestAC4_TelemetrySpansAndAuthLoginsMetricWithOtelAssert(t *testing.T) {
	root := repoRoot(t)
	ctx := context.Background()

	spanExp := tracetest.NewInMemoryExporter()
	metricReader := sdkmetric.NewManualReader()
	var logBuf bytes.Buffer

	providers, err := telemetry.Setup(
		ctx,
		"hugo-cloud-api",
		telemetry.WithEnvironment("local"),
		telemetry.WithSetGlobal(false),
		telemetry.WithSpanExporter(spanExp),
		telemetry.WithMetricReader(metricReader),
		telemetry.WithLogExporter(noopLogExporter{}),
		telemetry.WithLogWriter(&logBuf),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() { _ = providers.Shutdown(ctx) })

	// Spin up an in-process fake OIDC IdP (cmd/hugo-fakes/idp) so Start -> Complete -> Validate -> Link
	// executes the full browser + token flow with zero live vendors.
	idpHandler, err := idp.NewHandlerFromDir(filepath.Join(root, "fixtures", "data"))
	if err != nil {
		t.Fatalf("idp.NewHandlerFromDir: %v", err)
	}
	idpSrv := httptest.NewServer(idpHandler)
	t.Cleanup(idpSrv.Close)

	issuerURL := idpSrv.URL + idp.DefaultMountPath
	returnTo := "https://hugo.localtest.me/api/v1/auth/sso/callback"

	provStore := memstore.NewProviders()
	if _, err := provStore.Put(ctx, provider.Normalize(provider.Provider{
		ID:           "prov-fake",
		Org:          "acme",
		IDP:          "fake",
		Issuer:       issuerURL,
		ClientID:     idp.DefaultAudience,
		RedirectURIs: []string{returnTo},
		Enabled:      true,
	})); err != nil {
		t.Fatalf("provStore.Put: %v", err)
	}

	dir := newSeededMemDirectory()
	k, err := kit.New(kit.Config{
		Providers:      provStore,
		States:         ssooidc.NewMemoryStates(),
		HTTPClient:     idpSrv.Client(),
		Directory:      dir,
		Policy:         hugoScopePolicy,
		TracerProvider: providers.TracerProvider,
		MeterProvider:  providers.MeterProvider,
		AuthLogins:     &providers.Instruments.AuthLogins,
		Logger:         providers.Logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	// 1. Browser Start -> fake IdP /authorize -> Browser Complete -> Validate -> Link.
	authURL, err := k.Start(ctx, "fake", returnTo)
	if err != nil {
		t.Fatalf("Kit.Start: %v", err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authorize URL: %v", err)
	}
	q := u.Query()
	q.Set("login_hint", "owner@acme.test")
	u.RawQuery = q.Encode()

	noFollowClient := &http.Client{
		Transport: idpSrv.Client().Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := noFollowClient.Get(u.String())
	if err != nil {
		t.Fatalf("GET fake IdP /authorize: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("fake IdP /authorize status = %d, want 302", resp.StatusCode)
	}
	loc, err := url.Parse(resp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect Location: %v", err)
	}
	code := loc.Query().Get("code")
	state := loc.Query().Get("state")
	if code == "" || state == "" {
		t.Fatalf("redirect missing code/state: %s", resp.Header.Get("Location"))
	}

	cb, err := k.Complete(ctx, code, state)
	if err != nil {
		t.Fatalf("Kit.Complete: %v", err)
	}
	if cb.IDP != "fake" || cb.IDToken == "" || cb.Nonce == "" {
		t.Fatalf("unexpected callback: %+v", cb)
	}

	// State must be strictly single-use (second Complete returns ErrBrowserState).
	if _, err := k.Complete(ctx, code, state); !errors.Is(err, ssooidc.ErrBrowserState) {
		t.Fatalf("replayed Kit.Complete err = %v, want ErrBrowserState", err)
	}

	_, accounts, err := k.ValidateAndLink(ctx, cb.IDP, cb.IDToken, cb.Nonce)
	if err != nil {
		t.Fatalf("Kit.ValidateAndLink: %v", err)
	}
	if len(accounts) != 1 || accounts[0].Org != "acme" {
		t.Fatalf("unexpected linked accounts: %+v", accounts)
	}

	// Also run a refused Link to ensure email is never logged and unknown_user is counted.
	_, err = k.Link(ctx, sso.Identity{
		IDP:          "fake",
		Subject:      "fake-sub-stranger",
		Email:        "secret.refused@stranger.test",
		EmailTrusted: true,
	})
	if !errors.Is(err, link.ErrUnknownUser) {
		t.Fatalf("refused Link err = %v, want ErrUnknownUser", err)
	}

	// Verify all four hugo.auth.* spans were recorded with service.version == buildinfo.FullVersion().
	spans := spanExp.GetSpans()
	seenSpans := make(map[string]bool)
	for _, sp := range spans {
		seenSpans[sp.Name] = true
		var gotVer string
		for _, kv := range sp.Resource.Attributes() {
			if string(kv.Key) == "service.version" {
				gotVer = kv.Value.AsString()
			}
		}
		if gotVer != buildinfo.FullVersion() {
			t.Errorf("span %q service.version = %q, want %q", sp.Name, gotVer, buildinfo.FullVersion())
		}
	}
	for _, wantSpan := range []string{kit.SpanAuthStart, kit.SpanAuthComplete, kit.SpanAuthValidate, kit.SpanAuthLink} {
		if !seenSpans[wantSpan] {
			t.Errorf("missing expected span %q; got spans %v", wantSpan, seenSpans)
		}
	}

	// Collect metrics and assert hugo.auth.logins datapoints and resource service.version.
	var rm metricdata.ResourceMetrics
	if err := metricReader.Collect(ctx, &rm); err != nil {
		t.Fatalf("metricReader.Collect: %v", err)
	}

	var (
		gotServiceName string
		gotServiceVer  string
		gotEnv         string
	)
	for _, kv := range rm.Resource.Attributes() {
		switch string(kv.Key) {
		case "service.name":
			gotServiceName = kv.Value.AsString()
		case "service.version":
			gotServiceVer = kv.Value.AsString()
		case "deployment.environment":
			gotEnv = kv.Value.AsString()
		}
	}
	if gotServiceName != "hugo-cloud-api" || gotServiceVer != buildinfo.FullVersion() || gotEnv != "local" {
		t.Fatalf("unexpected metric resource attrs: service=%q version=%q env=%q", gotServiceName, gotServiceVer, gotEnv)
	}

	var authMetric *metricdata.Metrics
	for i := range rm.ScopeMetrics {
		for j := range rm.ScopeMetrics[i].Metrics {
			m := &rm.ScopeMetrics[i].Metrics[j]
			if m.Name == telemetry.MetricAuthLogins {
				authMetric = m
			}
		}
	}
	if authMetric == nil {
		t.Fatalf("metric %q not recorded", telemetry.MetricAuthLogins)
	}
	sumData, ok := authMetric.Data.(metricdata.Sum[int64])
	if !ok || !sumData.IsMonotonic {
		t.Fatalf("expected monotonic Int64 Sum for %q, got %T", telemetry.MetricAuthLogins, authMetric.Data)
	}

	outcomes := make(map[string]int64)
	var otlpDataPoints []map[string]any
	for _, dp := range sumData.DataPoints {
		var outcomeVal, idpVal string
		dpAttrs := make([]map[string]any, 0, dp.Attributes.Len())
		for _, kv := range dp.Attributes.ToSlice() {
			k := string(kv.Key)
			if telemetry.IsForbiddenMetricAttrKey(k) {
				t.Errorf("forbidden ID attribute %q on %s", k, telemetry.MetricAuthLogins)
			}
			v := kv.Value.AsString()
			if k == "outcome" {
				outcomeVal = v
			}
			if k == "idp" {
				idpVal = v
			}
			dpAttrs = append(dpAttrs, map[string]any{
				"key":   k,
				"value": map[string]any{"stringValue": v},
			})
		}
		outcomes[outcomeVal+"|"+idpVal] += dp.Value
		otlpDataPoints = append(otlpDataPoints, map[string]any{
			"attributes": dpAttrs,
			"asInt":      strconv.FormatInt(dp.Value, 10),
		})
	}
	if outcomes[kit.OutcomeSuccess+"|fake"] < 1 {
		t.Errorf("missing hugo.auth.logins{outcome=success,idp=fake}; got %v", outcomes)
	}
	if outcomes[kit.OutcomeUnknownUser+"|fake"] < 1 {
		t.Errorf("missing hugo.auth.logins{outcome=unknown_user,idp=fake}; got %v", outcomes)
	}
	if outcomes[kit.OutcomeInvalidState+"|unknown"] < 1 {
		t.Errorf("missing hugo.auth.logins{outcome=invalid_state,idp=unknown}; got %v", outcomes)
	}

	// Verify collector file-exporter contract via scripts/stack/otel_assert.py --require hugo.auth.logins.
	otelDir := t.TempDir()
	otlpLine, err := json.Marshal(map[string]any{
		"resourceMetrics": []map[string]any{
			{
				"resource": map[string]any{
					"attributes": []map[string]any{
						{"key": "service.name", "value": map[string]any{"stringValue": gotServiceName}},
						{"key": "service.version", "value": map[string]any{"stringValue": gotServiceVer}},
						{"key": "deployment.environment", "value": map[string]any{"stringValue": gotEnv}},
					},
				},
				"scopeMetrics": []map[string]any{
					{
						"scope": map[string]any{"name": telemetry.InstrumentationName},
						"metrics": []map[string]any{
							{
								"name": authMetric.Name,
								"unit": authMetric.Unit,
								"sum": map[string]any{
									"aggregationTemporality": 2,
									"isMonotonic":            true,
									"dataPoints":             otlpDataPoints,
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal OTLP metrics line: %v", err)
	}
	if err := os.WriteFile(filepath.Join(otelDir, "metrics.jsonl"), append(otlpLine, '\n'), 0o644); err != nil {
		t.Fatalf("write metrics.jsonl: %v", err)
	}

	assertCmd := exec.Command(
		"python3",
		filepath.Join(root, "scripts", "stack", "otel_assert.py"),
		"--dir", otelDir,
		"--spec", filepath.Join(root, "docs", "spec", "OBSERVABILITY.md"),
		"--expected-version", buildinfo.FullVersion(),
		"--require", telemetry.MetricAuthLogins,
	)
	assertOut, err := assertCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("otel_assert.py failed: %v\n%s", err, assertOut)
	}

	// Verify structured logs emit auth.auth_ssokit_dep without leaking tokens or refused emails.
	logText := logBuf.String()
	if !strings.Contains(logText, "auth.auth_ssokit_dep") {
		t.Errorf("expected auth.auth_ssokit_dep log line, got:\n%s", logText)
	}
	if strings.Contains(logText, "secret.refused@stranger.test") {
		t.Errorf("log output leaked email on auth refusal:\n%s", logText)
	}
	if strings.Contains(logText, cb.IDToken) {
		t.Errorf("log output leaked raw id_token:\n%s", logText)
	}
}

func TestAC5_DirectorySkeletonConfigValidationAndKitPortability(t *testing.T) {
	ctx := context.Background()

	// Verify all eight link.Directory skeleton methods return ErrDirectoryNotImplemented.
	var dir link.Directory = kit.UnimplementedDirectory{}
	if _, err := dir.AccountBySubject(ctx, "fake", "sub"); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("AccountBySubject err = %v", err)
	}
	if _, err := dir.AccountsByLogin(ctx, "fake", "a@b.test"); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("AccountsByLogin err = %v", err)
	}
	if _, err := dir.Account(ctx, "u1"); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("Account err = %v", err)
	}
	if _, err := dir.BindSubject(ctx, "u1", "fake", "sub", link.Event{}); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("BindSubject err = %v", err)
	}
	if _, err := dir.GroupRoles(ctx, "acme", "fake", []string{"g"}); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("GroupRoles err = %v", err)
	}
	if err := dir.ApplySync(ctx, link.SyncPlan{}); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("ApplySync err = %v", err)
	}
	if err := dir.TouchLogin(ctx, "u1", time.Now()); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("TouchLogin err = %v", err)
	}
	if err := dir.AppendEvent(ctx, link.Event{}); !errors.Is(err, kit.ErrDirectoryNotImplemented) {
		t.Errorf("AppendEvent err = %v", err)
	}

	// Config validation: invalid JSON and missing ScopePolicy must fail cleanly.
	if _, err := kit.New(kit.Config{StaticIssuersJSON: "{bad-json"}); err == nil {
		t.Errorf("expected error on malformed StaticIssuersJSON")
	}
	if _, err := kit.New(kit.Config{Directory: memstore.NewDirectory()}); err == nil {
		t.Errorf("expected error when Directory is set without ScopePolicy")
	}
	if _, err := kit.New(kit.Config{StaticIssuers: ssooidc.Issuers{"fake": {Issuer: "https://x.test"}}}); err == nil {
		t.Errorf("expected error when StaticIssuers entry lacks audience")
	}

	// Kit without Directory still builds Validator and Browser, and Link fails with ErrLinkerNotConfigured.
	k, err := kit.New(kit.Config{})
	if err != nil {
		t.Fatalf("kit.New empty config: %v", err)
	}
	if k.Validator() == nil || k.Browser() == nil || k.Linker() != nil {
		t.Fatalf("unexpected kit accessors: validator=%v browser=%v linker=%v", k.Validator(), k.Browser(), k.Linker())
	}
	if _, err := k.Link(ctx, sso.Identity{IDP: "fake"}); !errors.Is(err, kit.ErrLinkerNotConfigured) {
		t.Fatalf("Link without Directory err = %v, want ErrLinkerNotConfigured", err)
	}

	// Verify return_to rejection through Kit.Start.
	provStore := memstore.NewProviders()
	_, _ = provStore.Put(ctx, provider.Normalize(provider.Provider{
		ID:           "p1",
		Org:          "acme",
		IDP:          "fake",
		Issuer:       "https://hugo.localtest.me/fake/idp",
		ClientID:     "hugo-web",
		RedirectURIs: []string{"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		Enabled:      true,
	}))
	kWithProv, err := kit.New(kit.Config{Providers: provStore})
	if err != nil {
		t.Fatalf("kit.New with Providers: %v", err)
	}
	if _, err := kWithProv.Start(ctx, "fake", "https://evil.example/steal"); !errors.Is(err, ssooidc.ErrReturnTo) {
		t.Fatalf("Start with unallowlisted return_to err = %v, want ErrReturnTo", err)
	}

	// Run ssokit's own portability test (portable_test.go) unchanged in HUGO/reference/ssokit/ssokit.
	root := repoRoot(t)
	ssokitDir := filepath.Join(root, "HUGO", "reference", "ssokit", "ssokit")
	if _, err := os.Stat(filepath.Join(ssokitDir, "portable_test.go")); err == nil {
		goBin := os.Getenv("GO")
		if goBin == "" {
			goBin = "go"
		}
		cmd := exec.Command(goBin, "test", "-run", "Test_kit_imports_only_stdlib_go_oidc_oauth2_and_itself", ".")
		cmd.Dir = ssokitDir
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ssokit portable_test.go failed: %v\n%s", err, out)
		}
	}
}
