package idpgoogle_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idpgoogle"
)

func fixturesDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "fixtures", "data"))
}

func TestGoogleFakeIDP_DiscoveryJWKSAuthorizeTokenAndUserInfo(t *testing.T) {
	dir, err := idpgoogle.LoadDirectory(filepath.Join(fixturesDir(t), "idp", "google_users.yaml"))
	if err != nil {
		t.Fatalf("LoadDirectory: %v", err)
	}

	var srv *httptest.Server
	h, err := idpgoogle.NewHandler(idpgoogle.Config{
		Directory: dir,
		Issuer:    "https://placeholder.local",
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	// Rebuild with real test server issuer.
	h, err = idpgoogle.NewHandler(idpgoogle.Config{
		Directory: dir,
		Issuer:    srv.URL,
	})
	if err != nil {
		t.Fatalf("NewHandler with server issuer: %v", err)
	}

	// 1. Discovery document.
	resp, err := http.Get(srv.URL + "/.well-known/openid-configuration")
	if err != nil {
		t.Fatalf("GET discovery: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("discovery status = %d, want 200", resp.StatusCode)
	}
	var disc map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&disc); err != nil {
		t.Fatalf("decode discovery: %v", err)
	}
	if disc["issuer"] != srv.URL {
		t.Errorf("issuer = %v, want %s", disc["issuer"], srv.URL)
	}
	if disc["jwks_uri"] != srv.URL+"/jwks" {
		t.Errorf("jwks_uri = %v, want %s/jwks", disc["jwks_uri"], srv.URL)
	}

	// 2. JWKS endpoint.
	jwksResp, err := http.Get(srv.URL + "/jwks")
	if err != nil {
		t.Fatalf("GET jwks: %v", err)
	}
	defer jwksResp.Body.Close()
	var jwks idpgoogle.JWKS
	if err := json.NewDecoder(jwksResp.Body).Decode(&jwks); err != nil {
		t.Fatalf("decode jwks: %v", err)
	}
	if len(jwks.Keys) != 1 || jwks.Keys[0].Alg != "RS256" {
		t.Fatalf("unexpected jwks: %+v", jwks)
	}

	// 3. Authorize with PKCE S256 + nonce + login_hint for newgoogle@gmail.test.
	verifier := "test-pkce-verifier-value-for-google-oidc-1234567890"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	authParams := url.Values{
		"response_type":         {"code"},
		"client_id":             {"hugo-web-google"},
		"redirect_uri":          {"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"scope":                 {"openid email profile"},
		"state":                 {"state-123"},
		"nonce":                 {"nonce-456"},
		"code_challenge":        {challenge},
		"code_challenge_method": {"S256"},
		"login_hint":            {"newgoogle@gmail.test"},
	}
	authResp, err := client.Get(srv.URL + "/authorize?" + authParams.Encode())
	if err != nil {
		t.Fatalf("GET authorize: %v", err)
	}
	defer authResp.Body.Close()
	if authResp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302", authResp.StatusCode)
	}
	loc, err := url.Parse(authResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect Location: %v", err)
	}
	code := loc.Query().Get("code")
	if code == "" || loc.Query().Get("state") != "state-123" {
		t.Fatalf("unexpected redirect query: %s", loc.RawQuery)
	}

	// 4. Token exchange with valid PKCE verifier.
	tokForm := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {"https://hugo.localtest.me/api/v1/auth/sso/callback"},
		"client_id":     {"hugo-web-google"},
		"code_verifier": {verifier},
	}
	tokResp, err := http.PostForm(srv.URL+"/token", tokForm)
	if err != nil {
		t.Fatalf("POST token: %v", err)
	}
	defer tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("token status = %d, want 200", tokResp.StatusCode)
	}
	var tokBody struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&tokBody); err != nil {
		t.Fatalf("decode token body: %v", err)
	}
	if tokBody.AccessToken == "" || tokBody.IDToken == "" {
		t.Fatalf("expected non-empty access_token and id_token")
	}

	// Verify Google profile claims in id_token payload.
	parts := strings.Split(tokBody.IDToken, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	rawClaims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode jwt claims: %v", err)
	}
	var claims map[string]any
	if err := json.Unmarshal(rawClaims, &claims); err != nil {
		t.Fatalf("unmarshal claims: %v", err)
	}
	if claims["email"] != "newgoogle@gmail.test" || claims["email_verified"] != true {
		t.Errorf("unexpected email claims: %+v", claims)
	}
	if claims["name"] != "New Google User" || claims["locale"] != "en-US" {
		t.Errorf("unexpected profile claims: %+v", claims)
	}
	if pic, _ := claims["picture"].(string); !strings.HasPrefix(pic, "https://") {
		t.Errorf("expected https picture claim, got %q", pic)
	}

	// 5. Reusing single-use code must fail with 400.
	replayResp, err := http.PostForm(srv.URL+"/token", tokForm)
	if err != nil {
		t.Fatalf("replay POST token: %v", err)
	}
	defer replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("replayed code status = %d, want 400", replayResp.StatusCode)
	}

	// 6. Userinfo endpoint returns matching profile.
	uiReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/userinfo", nil)
	uiReq.Header.Set("Authorization", "Bearer "+tokBody.AccessToken)
	uiResp, err := http.DefaultClient.Do(uiReq)
	if err != nil {
		t.Fatalf("GET userinfo: %v", err)
	}
	defer uiResp.Body.Close()
	if uiResp.StatusCode != http.StatusOK {
		t.Fatalf("userinfo status = %d, want 200", uiResp.StatusCode)
	}
}
