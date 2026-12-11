package idp

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var updateFixtures = flag.Bool("update-fixtures", false, "regenerate fixtures/data/idp/tokens/* from deterministic signers")

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not find repo root from %s", wd)
		}
		dir = parent
	}
}

func newTestHandler(t *testing.T) *Handler {
	t.Helper()
	h, err := NewHandlerFromDir(filepath.Join(repoRoot(t), "fixtures", "data"))
	if err != nil {
		t.Fatalf("NewHandlerFromDir: %v", err)
	}
	return h
}

func runCodeFlow(
	t *testing.T,
	handler http.Handler,
	loginHint, clientID, redirectURI, verifier, state, nonce string,
) (TokenResponse, DiscoveryDocument, JWKS) {
	t.Helper()

	srv := httptest.NewServer(handler)
	defer srv.Close()

	// 1. Fetch discovery document.
	discResp, err := http.Get(srv.URL + "/fake/idp/.well-known/openid-configuration")
	if err != nil {
		t.Fatalf("GET discovery: %v", err)
	}
	defer discResp.Body.Close()
	if discResp.StatusCode != http.StatusOK {
		t.Fatalf("discovery status = %d, want 200", discResp.StatusCode)
	}
	var disc DiscoveryDocument
	if err := json.NewDecoder(discResp.Body).Decode(&disc); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}

	// 2. Fetch JWKS.
	jwksResp, err := http.Get(disc.JWKSURI)
	if err != nil {
		t.Fatalf("GET jwks: %v", err)
	}
	defer jwksResp.Body.Close()
	if jwksResp.StatusCode != http.StatusOK {
		t.Fatalf("jwks status = %d, want 200", jwksResp.StatusCode)
	}
	var jwks JWKS
	if err := json.NewDecoder(jwksResp.Body).Decode(&jwks); err != nil {
		t.Fatalf("decode jwks: %v", err)
	}

	// 3. Call /authorize without following redirect.
	authURL, err := url.Parse(disc.AuthorizationEndpoint)
	if err != nil {
		t.Fatalf("parse authorize endpoint: %v", err)
	}
	q := authURL.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", "openid profile email groups")
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", S256Challenge(verifier))
	q.Set("code_challenge_method", "S256")
	q.Set("login_hint", loginHint)
	authURL.RawQuery = q.Encode()

	noRedirectClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	authResp, err := noRedirectClient.Get(authURL.String())
	if err != nil {
		t.Fatalf("GET authorize: %v", err)
	}
	defer authResp.Body.Close()
	if authResp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302", authResp.StatusCode)
	}
	loc, err := url.Parse(authResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse Location header: %v", err)
	}
	if gotState := loc.Query().Get("state"); gotState != state {
		t.Fatalf("redirect state = %q, want %q", gotState, state)
	}
	code := loc.Query().Get("code")
	if code == "" {
		t.Fatalf("redirect Location %q missing code param (error=%q)", loc.String(), loc.Query().Get("error"))
	}

	// 4. Exchange code at /token.
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("client_id", clientID)
	form.Set("code_verifier", verifier)

	tokResp, err := http.PostForm(disc.TokenEndpoint, form)
	if err != nil {
		t.Fatalf("POST token: %v", err)
	}
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("token status = %d, want 200", tokResp.StatusCode)
	}
	var tok TokenResponse
	if err := json.NewDecoder(tokResp.Body).Decode(&tok); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	return tok, disc, jwks
}

// AC-1: Given login_hint owner@acme.test, when the code flow completes, then
// the id_token has email_verified: true and group hugo-owners.
func TestAC1_CodeFlowOwnerAcmeTest(t *testing.T) {
	h := newTestHandler(t)
	const (
		clientID    = "hugo-web"
		redirectURI = "https://hugo.localtest.me/api/v1/auth/sso/callback"
		verifier    = "ac1-pkce-verifier-with-sufficient-entropy-0123456789abcdef"
		state       = "state-ac1"
		nonce       = "nonce-ac1"
	)

	tok, disc, jwks := runCodeFlow(t, h, "owner@acme.test", clientID, redirectURI, verifier, state, nonce)
	if tok.TokenType != "Bearer" {
		t.Fatalf("token_type = %q, want Bearer", tok.TokenType)
	}
	if tok.IDToken == "" || tok.AccessToken == "" {
		t.Fatalf("expected non-empty id_token and access_token")
	}

	hdr, claims, err := VerifyIDToken(tok.IDToken, jwks, disc.Issuer, clientID, time.Now().UTC())
	if err != nil {
		t.Fatalf("VerifyIDToken failed: %v", err)
	}
	if hdr.Alg != "RS256" {
		t.Errorf("header alg = %q, want RS256", hdr.Alg)
	}
	if claims.Subject != "fake-sub-owner-acme" {
		t.Errorf("sub = %q, want fake-sub-owner-acme", claims.Subject)
	}
	if claims.Email != "owner@acme.test" {
		t.Errorf("email = %q, want owner@acme.test", claims.Email)
	}
	if !claims.EmailVerified {
		t.Errorf("email_verified = false, want true")
	}
	if !slices.Contains(claims.Groups, "hugo-owners") {
		t.Errorf("groups = %v, want hugo-owners", claims.Groups)
	}
	if claims.Nonce != nonce {
		t.Errorf("nonce = %q, want %q", claims.Nonce, nonce)
	}

	// Also confirm /userinfo accepts the issued access_token and returns matching claims.
	req := httptest.NewRequest(http.MethodGet, "/fake/idp/userinfo", nil)
	req.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /userinfo status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	var ui UserInfoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &ui); err != nil {
		t.Fatalf("decode userinfo: %v", err)
	}
	if ui.Email != "owner@acme.test" || !ui.EmailVerified || !slices.Contains(ui.Groups, "hugo-owners") {
		t.Errorf("unexpected userinfo: %+v", ui)
	}

	// Verify all seeded personas across acme, globex, and platform carry their expected groups.
	seeded := []struct {
		email string
		group string
	}{
		{"owner@acme.test", "hugo-owners"},
		{"admin@acme.test", "hugo-admins"},
		{"member@acme.test", "hugo-members"},
		{"viewer@acme.test", "hugo-viewers"},
		{"approver@acme.test", "hugo-approvers"},
		{"owner@globex.test", "hugo-owners"},
		{"admin@globex.test", "hugo-admins"},
		{"member@globex.test", "hugo-members"},
		{"viewer@globex.test", "hugo-viewers"},
		{"approver@globex.test", "hugo-approvers"},
		{"operator@hugo.test", "hugo-operators"},
	}
	for _, tc := range seeded {
		t.Run(tc.email, func(t *testing.T) {
			pTok, pDisc, pJWKS := runCodeFlow(t, h, tc.email, clientID, redirectURI, verifier+"-"+tc.email, "st", "nn")
			_, pClaims, err := VerifyIDToken(pTok.IDToken, pJWKS, pDisc.Issuer, clientID, time.Now().UTC())
			if err != nil {
				t.Fatalf("VerifyIDToken(%s): %v", tc.email, err)
			}
			if !pClaims.EmailVerified {
				t.Errorf("%s: email_verified = false, want true", tc.email)
			}
			if !slices.Contains(pClaims.Groups, tc.group) {
				t.Errorf("%s: groups = %v, want %q", tc.email, pClaims.Groups, tc.group)
			}
		})
	}
}

// AC-2: Given a token request with a wrong PKCE verifier, when called, then
// the response is 400 invalid_grant.
func TestAC2_WrongPKCEVerifierReturns400InvalidGrant(t *testing.T) {
	h := newTestHandler(t)
	const (
		clientID     = "hugo-web"
		redirectURI  = "https://hugo.localtest.me/api/v1/auth/sso/callback"
		realVerifier = "real-pkce-verifier-secret-0123456789abcdefghijklmnopqrstuvwxyz"
	)

	issueCode := func(t *testing.T) string {
		t.Helper()
		q := url.Values{}
		q.Set("response_type", "code")
		q.Set("client_id", clientID)
		q.Set("redirect_uri", redirectURI)
		q.Set("code_challenge", S256Challenge(realVerifier))
		q.Set("code_challenge_method", "S256")
		q.Set("login_hint", "owner@acme.test")
		q.Set("state", "st-ac2")

		req := httptest.NewRequest(http.MethodGet, "/authorize?"+q.Encode(), nil)
		req.Host = "hugo.localtest.me"
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusFound {
			t.Fatalf("authorize status = %d, want 302", rec.Code)
		}
		loc, err := url.Parse(rec.Header().Get("Location"))
		if err != nil {
			t.Fatalf("parse redirect: %v", err)
		}
		code := loc.Query().Get("code")
		if code == "" {
			t.Fatalf("missing code in redirect %q", loc.String())
		}
		return code
	}

	postToken := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("wrong_verifier", func(t *testing.T) {
		code := issueCode(t)
		form := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"redirect_uri":  {redirectURI},
			"client_id":     {clientID},
			"code_verifier": {"wrong-pkce-verifier-0123456789abcdefghijklmnopqrstuvwxyz"},
		}
		rec := postToken(form)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 (body=%s)", rec.Code, rec.Body.String())
		}
		var errBody ErrorResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
			t.Fatalf("decode error body: %v", err)
		}
		if errBody.Error != "invalid_grant" {
			t.Fatalf("error = %q, want invalid_grant", errBody.Error)
		}

		// Code was burned on failed attempt; retrying with the real verifier must also fail.
		form.Set("code_verifier", realVerifier)
		retry := postToken(form)
		if retry.Code != http.StatusBadRequest {
			t.Fatalf("replayed code after failed PKCE status = %d, want 400", retry.Code)
		}
	})

	t.Run("missing_verifier", func(t *testing.T) {
		code := issueCode(t)
		form := url.Values{
			"grant_type":   {"authorization_code"},
			"code":         {code},
			"redirect_uri": {redirectURI},
			"client_id":    {clientID},
		}
		rec := postToken(form)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		var errBody ErrorResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
		if errBody.Error != "invalid_grant" {
			t.Fatalf("error = %q, want invalid_grant", errBody.Error)
		}
	})

	t.Run("redirect_uri_mismatch", func(t *testing.T) {
		code := issueCode(t)
		form := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"redirect_uri":  {"https://evil.example/callback"},
			"client_id":     {clientID},
			"code_verifier": {realVerifier},
		}
		rec := postToken(form)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		var errBody ErrorResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &errBody)
		if errBody.Error != "invalid_grant" {
			t.Fatalf("error = %q, want invalid_grant", errBody.Error)
		}
	})

	t.Run("code_replay", func(t *testing.T) {
		code := issueCode(t)
		form := url.Values{
			"grant_type":    {"authorization_code"},
			"code":          {code},
			"redirect_uri":  {redirectURI},
			"client_id":     {clientID},
			"code_verifier": {realVerifier},
		}
		first := postToken(form)
		if first.Code != http.StatusOK {
			t.Fatalf("first exchange status = %d, want 200", first.Code)
		}
		second := postToken(form)
		if second.Code != http.StatusBadRequest {
			t.Fatalf("replayed code status = %d, want 400", second.Code)
		}
		var errBody ErrorResponse
		_ = json.Unmarshal(second.Body.Bytes(), &errBody)
		if errBody.Error != "invalid_grant" {
			t.Fatalf("replayed code error = %q, want invalid_grant", errBody.Error)
		}
	})
}

// AC-3: Verify discovery returns issuer https://hugo.localtest.me/fake/idp
// when served behind the local ingress (and via explicit FAKE_IDP_ISSUER).
func TestAC3_DiscoveryIssuerMatchesIngress(t *testing.T) {
	h := newTestHandler(t)

	for _, path := range []string{
		"/.well-known/openid-configuration",
		"/fake/idp/.well-known/openid-configuration",
	} {
		t.Run(path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			req.Host = "hugo.localtest.me"
			req.Header.Set("X-Forwarded-Proto", "https")
			req.Header.Set("X-Forwarded-Host", "hugo.localtest.me")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
				t.Errorf("Cache-Control = %q, want no-store", cc)
			}
			if rec.Header().Get("X-Hugo-Version") == "" || rec.Header().Get("X-Hugo-Commit") == "" {
				t.Errorf("missing X-Hugo-Version or X-Hugo-Commit headers")
			}

			var doc DiscoveryDocument
			if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
				t.Fatalf("decode discovery: %v", err)
			}
			if doc.Issuer != DefaultIssuer {
				t.Errorf("issuer = %q, want %q", doc.Issuer, DefaultIssuer)
			}
			if doc.AuthorizationEndpoint != DefaultIssuer+"/authorize" {
				t.Errorf("authorization_endpoint = %q", doc.AuthorizationEndpoint)
			}
			if doc.TokenEndpoint != DefaultIssuer+"/token" {
				t.Errorf("token_endpoint = %q", doc.TokenEndpoint)
			}
			if doc.JWKSURI != DefaultIssuer+"/jwks" {
				t.Errorf("jwks_uri = %q", doc.JWKSURI)
			}
			if doc.UserInfoEndpoint != DefaultIssuer+"/userinfo" {
				t.Errorf("userinfo_endpoint = %q", doc.UserInfoEndpoint)
			}
			if !slices.Contains(doc.CodeChallengeMethodsSupported, "S256") {
				t.Errorf("code_challenge_methods_supported = %v, want S256", doc.CodeChallengeMethodsSupported)
			}
			if !slices.Contains(doc.IDTokenSigningAlgValuesSupported, "RS256") {
				t.Errorf("id_token_signing_alg_values_supported = %v, want RS256", doc.IDTokenSigningAlgValuesSupported)
			}
		})
	}

	// Verify scripts/ready.d/21-fakes-idp.sh skips cleanly outside local/ci/dev.
	readyScript := filepath.Join(repoRoot(t), "scripts", "ready.d", "21-fakes-idp.sh")
	for _, envName := range []string{"qa", "uat", "staging", "prod"} {
		t.Run("ready_skip_"+envName, func(t *testing.T) {
			cmd := exec.Command("bash", readyScript)
			cmd.Env = append(os.Environ(), "ENV="+envName)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("21-fakes-idp.sh ENV=%s failed: %v\noutput: %s", envName, err, string(out))
			}
			if !strings.Contains(string(out), `"id":"fakes"`) || !strings.Contains(string(out), `"status":"skipped"`) {
				t.Errorf("unexpected ready output for ENV=%s: %s", envName, string(out))
			}
		})
	}
}

type recordedMetadata struct {
	Issuer   string              `json:"issuer"`
	Audience string              `json:"audience"`
	Kid      string              `json:"kid"`
	Nonce    string              `json:"nonce"`
	JWKSFile string              `json:"jwks_file"`
	Tokens   []RecordedTokenSpec `json:"tokens"`
}

func writeRecordedFixturesToDir(t *testing.T, tokensDir string, primary, wrong *Signer) {
	t.Helper()
	if err := os.MkdirAll(tokensDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", tokensDir, err)
	}

	jwksBytes, err := json.MarshalIndent(primary.JWKS(), "", "  ")
	if err != nil {
		t.Fatalf("marshal jwks: %v", err)
	}
	jwksBytes = append(jwksBytes, '\n')
	if err := os.WriteFile(filepath.Join(tokensDir, "jwks.json"), jwksBytes, 0o644); err != nil {
		t.Fatalf("write jwks.json: %v", err)
	}

	specs := RecordedTokenFixtures(DefaultIssuer, DefaultAudience)
	for _, spec := range specs {
		tok, err := GenerateRecordedToken(spec, primary, wrong)
		if err != nil {
			t.Fatalf("generate recorded token %s: %v", spec.Name, err)
		}
		if err := os.WriteFile(filepath.Join(tokensDir, spec.File), []byte(tok+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", spec.File, err)
		}
	}

	meta := recordedMetadata{
		Issuer:   DefaultIssuer,
		Audience: DefaultAudience,
		Kid:      primary.Kid,
		Nonce:    RecordedNonce,
		JWKSFile: "jwks.json",
		Tokens:   specs,
	}
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		t.Fatalf("marshal metadata: %v", err)
	}
	metaBytes = append(metaBytes, '\n')
	if err := os.WriteFile(filepath.Join(tokensDir, "metadata.json"), metaBytes, 0o644); err != nil {
		t.Fatalf("write metadata.json: %v", err)
	}
}

// AC-4: Full recorded token fixture verification across all 9 positive and
// negative cases under fixtures/data/idp/tokens/.
func TestAC4_RecordedTokenFixturesAndAllBadTokens(t *testing.T) {
	root := repoRoot(t)
	tokensDir := filepath.Join(root, "fixtures", "data", "idp", "tokens")

	primary, err := DefaultSigner()
	if err != nil {
		t.Fatalf("DefaultSigner: %v", err)
	}
	wrong, err := WrongSigner()
	if err != nil {
		t.Fatalf("WrongSigner: %v", err)
	}

	if *updateFixtures {
		writeRecordedFixturesToDir(t, tokensDir, primary, wrong)
	}

	// Verify jwks.json matches live JWKS and leaks zero private key fields.
	jwksRaw, err := os.ReadFile(filepath.Join(tokensDir, "jwks.json"))
	if err != nil {
		t.Fatalf("read jwks.json: %v", err)
	}
	for _, forbidden := range []string{`"d"`, `"p"`, `"q"`, `"dp"`, `"dq"`, `"qi"`, "PRIVATE KEY"} {
		if strings.Contains(string(jwksRaw), forbidden) {
			t.Fatalf("jwks.json must not contain private material %q", forbidden)
		}
	}
	var jwks JWKS
	if err := json.Unmarshal(jwksRaw, &jwks); err != nil {
		t.Fatalf("unmarshal jwks.json: %v", err)
	}
	liveJWKS := primary.JWKS()
	if len(jwks.Keys) != 1 || jwks.Keys[0] != liveJWKS.Keys[0] {
		t.Fatalf("jwks.json does not match live DefaultSigner JWKS:\ngot  %+v\nwant %+v", jwks.Keys, liveJWKS.Keys)
	}

	// Verify metadata.json lists all 9 fixtures.
	metaRaw, err := os.ReadFile(filepath.Join(tokensDir, "metadata.json"))
	if err != nil {
		t.Fatalf("read metadata.json: %v", err)
	}
	var meta recordedMetadata
	if err := json.Unmarshal(metaRaw, &meta); err != nil {
		t.Fatalf("unmarshal metadata.json: %v", err)
	}
	if len(meta.Tokens) != 9 {
		t.Fatalf("metadata.json tokens count = %d, want 9", len(meta.Tokens))
	}

	dir, err := LoadUsersFile(filepath.Join(root, "fixtures", "data", "idp", "users.yaml"))
	if err != nil {
		t.Fatalf("LoadUsersFile: %v", err)
	}

	now := time.Now().UTC()
	specs := RecordedTokenFixtures(DefaultIssuer, DefaultAudience)
	if len(specs) != 9 {
		t.Fatalf("RecordedTokenFixtures count = %d, want 9", len(specs))
	}

	for _, spec := range specs {
		t.Run(spec.Name, func(t *testing.T) {
			rawBytes, err := os.ReadFile(filepath.Join(tokensDir, spec.File))
			if err != nil {
				t.Fatalf("read %s: %v", spec.File, err)
			}
			gotToken := strings.TrimSpace(string(rawBytes))

			// Assert byte-for-byte deterministic reproducibility.
			wantToken, err := GenerateRecordedToken(spec, primary, wrong)
			if err != nil {
				t.Fatalf("GenerateRecordedToken(%s): %v", spec.Name, err)
			}
			if gotToken != wantToken {
				t.Fatalf("%s drifted from deterministic signer; rerun with -update-fixtures", spec.File)
			}

			_, claims, verifyErr := VerifyIDToken(gotToken, jwks, DefaultIssuer, DefaultAudience, now)
			switch spec.Name {
			case "good":
				if verifyErr != nil {
					t.Fatalf("good token failed verification: %v", verifyErr)
				}
				if claims.Email != "owner@acme.test" || !claims.EmailVerified || !slices.Contains(claims.Groups, "hugo-owners") {
					t.Fatalf("unexpected good claims: %+v", claims)
				}
			case "expired":
				if !errors.Is(verifyErr, ErrExpired) {
					t.Fatalf("expired token err = %v, want ErrExpired", verifyErr)
				}
			case "wrong_issuer":
				if !errors.Is(verifyErr, ErrWrongIssuer) {
					t.Fatalf("wrong_issuer token err = %v, want ErrWrongIssuer", verifyErr)
				}
			case "wrong_audience":
				if !errors.Is(verifyErr, ErrWrongAudience) {
					t.Fatalf("wrong_audience token err = %v, want ErrWrongAudience", verifyErr)
				}
			case "bad_signature":
				if !errors.Is(verifyErr, ErrBadSignature) {
					t.Fatalf("bad_signature token err = %v, want ErrBadSignature", verifyErr)
				}
			case "unverified_email":
				if verifyErr != nil {
					t.Fatalf("unverified_email signature/meta failed: %v", verifyErr)
				}
				if claims.EmailVerified {
					t.Fatalf("unverified_email had email_verified=true, want false")
				}
			case "unknown_user":
				if verifyErr != nil {
					t.Fatalf("unknown_user signature/meta failed: %v", verifyErr)
				}
				if _, ok := dir.Lookup(claims.Email); ok {
					t.Fatalf("unknown_user email %q unexpectedly exists in users.yaml", claims.Email)
				}
				if _, ok := dir.Lookup(claims.Subject); ok {
					t.Fatalf("unknown_user sub %q unexpectedly exists in users.yaml", claims.Subject)
				}
			case "multi_account":
				if verifyErr != nil {
					t.Fatalf("multi_account signature/meta failed: %v", verifyErr)
				}
				if len(claims.Accounts) != 2 || !slices.Contains(claims.Accounts, "acme") || !slices.Contains(claims.Accounts, "globex") {
					t.Fatalf("multi_account accounts = %v, want [acme globex]", claims.Accounts)
				}
			case "no_groups":
				if verifyErr != nil {
					t.Fatalf("no_groups signature/meta failed: %v", verifyErr)
				}
				if claims.Groups == nil || len(claims.Groups) != 0 {
					t.Fatalf("no_groups groups = %#v, want empty slice", claims.Groups)
				}
			default:
				t.Fatalf("unhandled fixture %q", spec.Name)
			}
		})
	}
}

func TestSigningKeyJWKOverride(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	b64u := func(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }
	jwk := PrivateJWK{
		Kty: "RSA",
		Use: "sig",
		Alg: "RS256",
		N:   b64u(priv.N.Bytes()),
		E:   b64u(big.NewInt(int64(priv.E)).Bytes()),
		D:   b64u(priv.D.Bytes()),
		P:   b64u(priv.Primes[0].Bytes()),
		Q:   b64u(priv.Primes[1].Bytes()),
	}
	raw, err := json.Marshal(jwk)
	if err != nil {
		t.Fatalf("marshal jwk: %v", err)
	}

	signer, err := ResolveSigner(func(k string) string {
		if k == envSigningKey {
			return string(raw)
		}
		return ""
	})
	if err != nil {
		t.Fatalf("ResolveSigner(FAKE_IDP_SIGNING_KEY): %v", err)
	}
	if signer.Kid == "" {
		t.Fatalf("expected derived thumbprint kid")
	}

	tok, err := signer.SignJWT(IDTokenClaims{
		Issuer:        DefaultIssuer,
		Subject:       "fake-sub-owner-acme",
		Audience:      DefaultAudience,
		IssuedAt:      time.Now().UTC().Unix(),
		ExpiresAt:     time.Now().UTC().Add(time.Hour).Unix(),
		Email:         "owner@acme.test",
		EmailVerified: true,
		Groups:        []string{"hugo-owners"},
	}, "")
	if err != nil {
		t.Fatalf("SignJWT: %v", err)
	}
	if _, _, err := VerifyIDToken(tok, signer.JWKS(), DefaultIssuer, DefaultAudience, time.Now().UTC()); err != nil {
		t.Fatalf("VerifyIDToken with overridden signer: %v", err)
	}
}

func TestAuthorizeErrorCasesAndUserInfoAuth(t *testing.T) {
	h := newTestHandler(t)

	// Invalid redirect_uri -> 400 directly, never redirects.
	req := httptest.NewRequest(http.MethodGet, "/authorize?response_type=code&client_id=hugo-web&redirect_uri=javascript:alert(1)", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid redirect_uri status = %d, want 400", rec.Code)
	}

	// Unknown user -> redirects with error=access_denied and never echoes the refused email.
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {"hugo-web"},
		"redirect_uri":          {"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"code_challenge":        {S256Challenge("some-verifier-0123456789abcdefghijklmnopqrstuvwxyz")},
		"code_challenge_method": {"S256"},
		"login_hint":            {"ghost@secret.example"},
		"state":                 {"st-unknown"},
	}
	req = httptest.NewRequest(http.MethodGet, "/authorize?"+q.Encode(), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Fatalf("unknown user status = %d, want 302", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "error=access_denied") || strings.Contains(loc, "ghost@secret.example") {
		t.Fatalf("unexpected redirect Location for unknown user: %q", loc)
	}

	// Plain PKCE method rejected.
	q.Set("login_hint", "owner@acme.test")
	q.Set("code_challenge_method", "plain")
	req = httptest.NewRequest(http.MethodGet, "/authorize?"+q.Encode(), nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "error=invalid_request") {
		t.Fatalf("plain PKCE should redirect with error=invalid_request, got %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// /userinfo rejects missing or invalid bearer tokens with 401.
	req = httptest.NewRequest(http.MethodGet, "/userinfo", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("/userinfo without auth status = %d, want 401", rec.Code)
	}
}

func TestParseUsersYAMLValidation(t *testing.T) {
	if _, err := ParseUsersYAML([]byte("users:\n  - sub: a\n    email: a@x.test\n  - sub: a\n    email: b@x.test\n")); err == nil {
		t.Fatalf("expected error on duplicate sub")
	}
	if _, err := ParseUsersYAML([]byte("users:\n  - sub: a\n    email: a@x.test\n  - sub: b\n    email: A@x.test\n")); err == nil {
		t.Fatalf("expected error on duplicate email")
	}
	if _, err := ParseUsersYAML([]byte("users:\n  - email: a@x.test\n")); err == nil {
		t.Fatalf("expected error on missing sub")
	}
}

func TestConcurrentCodeFlows(t *testing.T) {
	h := newTestHandler(t)
	personas := []string{
		"owner@acme.test",
		"admin@acme.test",
		"member@acme.test",
		"viewer@acme.test",
		"approver@acme.test",
		"owner@globex.test",
	}
	var wg sync.WaitGroup
	for _, email := range personas {
		wg.Add(1)
		go func(loginHint string) {
			defer wg.Done()
			tok, disc, jwks := runCodeFlow(
				t,
				h,
				loginHint,
				"hugo-web",
				"https://hugo.localtest.me/api/v1/auth/sso/callback",
				"concurrent-verifier-"+loginHint+"-0123456789abcdef",
				"st-"+loginHint,
				"nonce-"+loginHint,
			)
			_, claims, err := VerifyIDToken(tok.IDToken, jwks, disc.Issuer, "hugo-web", time.Now().UTC())
			if err != nil {
				t.Errorf("VerifyIDToken(%s): %v", loginHint, err)
				return
			}
			if claims.Email != loginHint {
				t.Errorf("email = %q, want %q", claims.Email, loginHint)
			}
		}(email)
	}
	wg.Wait()
}
