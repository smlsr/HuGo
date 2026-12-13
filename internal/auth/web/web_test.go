// Tests for ticket AUTH-START-CB (SSO start/callback handlers, session issuer,
// rotating refresh tokens, chooser tickets, OpenAPI contract, and security
// invariants against the local fake IdP).
package web_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"github.com/ttec-digital-humanify/ssokit/provider"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idp"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcmeAccountID   = "01J00000000000000000000010"
	testGlobexAccountID = "01J00000000000000000000020"
	testOwnerUserID     = "01J00000000000000000000001"
	testMultiUserID     = "01J00000000000000000000002"
	testDisabledUserID  = "01J00000000000000000000003"
)

type syncLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type testStack struct {
	t             *testing.T
	root          string
	store         *corestore.Store
	idpSrv        *httptest.Server
	apiSrv        *httptest.Server
	providerStore *authproviders.Store
	stateStore    *authproviders.StateStore
	dir           *directory.Directory
	sessions      *authweb.SessionService
	handler       *authweb.Handler
	enforcer      *authzenforcer.Enforcer
	clock         *fakes.FakeClock
	logBuf        *syncLogBuffer
	logger        *slog.Logger
	callbackURI   string
	appLandingURI string
	signingKey    string
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected go.mod under repo root %s: %v", root, err)
	}
	return root
}

func newTestStack(t *testing.T) *testStack {
	t.Helper()

	root := repoRoot(t)
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Now().UTC().Truncate(time.Second))

	logBuf := &syncLogBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dbPath := filepath.Join(t.TempDir(), "authweb.db")

	botMigrator, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMigrator.Up(ctx); err != nil {
		_ = botMigrator.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	if err := botMigrator.Close(); err != nil {
		t.Fatalf("close bot migrator: %v", err)
	}

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := corestore.MigrateSQLite(ctx, store.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}

	// Seed accounts, users, memberships, group mappings, and Casbin policies.
	seedTestCoreData(t, store, clk.Now().UTC())

	// Start fake IdP backed by fixtures/data/idp/users.yaml.
	fakeIDP, err := idp.NewHandlerFromDir(filepath.Join(root, "fixtures", "data"))
	if err != nil {
		t.Fatalf("idp.NewHandlerFromDir: %v", err)
	}
	idpSrv := httptest.NewServer(fakeIDP)
	t.Cleanup(idpSrv.Close)

	// Configure real encrypted StateStore + ProviderStore.
	var rawKMSKey [32]byte
	if _, err := rand.Read(rawKMSKey[:]); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": rawKMSKey[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	stateStore, err := authproviders.NewStateStoreFromCore(
		store,
		ring,
		authproviders.WithStateClock(clk),
		authproviders.WithStateLogger(logger),
	)
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}

	secrets := secretsenv.New(secretsenv.WithDefaults(map[string]string{
		"FAKE_OIDC_CLIENT_SECRET": "fake-client-secret-not-for-logs",
	}))
	providerStore, err := authproviders.NewStore(
		store.DB(),
		secrets,
		authproviders.WithLogger(logger),
	)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}

	dir, err := directory.New(directory.Config{
		DB:     store.DB(),
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopePolicy, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("DefaultScopePolicy: %v", err)
	}

	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:     store.DB(),
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Assign owner role to owner@acme.test in acme domain for Casbin GET /api/v1/me check.
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(testOwnerUserID), "role:owner", authzenforcer.DomainForAccount(testAcmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	var signingSeed [32]byte
	if _, err := rand.Read(signingSeed[:]); err != nil {
		t.Fatalf("rand signing seed: %v", err)
	}
	signingKeyHex := hex.EncodeToString(signingSeed[:])

	// Defer router mounting until apiSrv URL is known so issuer and redirect_uris match apiSrv.URL.
	var handlerHolder http.Handler
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handlerHolder.ServeHTTP(w, r)
	}))
	t.Cleanup(apiSrv.Close)

	callbackURI := apiSrv.URL + authweb.CallbackPath
	appLandingURI := apiSrv.URL + "/"

	acctCtx := ports.WithAccount(ctx, testAcmeAccountID)
	if _, err := providerStore.Put(acctCtx, provider.Provider{
		ID:           corestore.NewULID(),
		Org:          testAcmeAccountID,
		IDP:          "fake",
		Issuer:       idpSrv.URL + "/fake/idp",
		ClientID:     idp.DefaultAudience,
		Scopes:       []string{"openid", "email", "profile", "groups"},
		GroupsClaim:  "groups",
		RedirectURIs: []string{callbackURI, appLandingURI},
		Enabled:      true,
	}); err != nil {
		t.Fatalf("providerStore.Put: %v", err)
	}

	authKit, err := kit.New(kit.Config{
		Providers:  providerStore,
		States:     stateStore,
		Secrets:    providerStore.SecretResolver(),
		Directory:  dir,
		Policy:     scopePolicy.PolicyFunc(),
		HTTPClient: idpSrv.Client(),
		NewID:      directory.NewID,
		Now:        clk.Now,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:         store.DB(),
		SigningKey: signingKeyHex,
		Env:        "local",
		Issuer:     apiSrv.URL,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	webHandler, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:      authKit,
		Parties:  provider.Parties(providerStore),
		Sessions: sessions,
		BaseURL:  apiSrv.URL,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	jwtAuthn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		SigningKey:     signingKeyHex,
		Env:            "local",
		ExpectedIssuer: apiSrv.URL,
		Store:          store,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	authzMW, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: jwtAuthn,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	meHandler := authzenforcer.NewMeHandler(enf, logger)
	combinedServer := authweb.WrapServer(authzenforcer.WrapServer(gen.Unimplemented{}, meHandler), webHandler)

	router := chi.NewRouter()
	router.Use(httpx.RequestID)
	gen.MountPlanned(router, combinedServer, gen.WithPlannedMiddlewares(authzMW.Handler))
	handlerHolder = router

	return &testStack{
		t:             t,
		root:          root,
		store:         store,
		idpSrv:        idpSrv,
		apiSrv:        apiSrv,
		providerStore: providerStore,
		stateStore:    stateStore,
		dir:           dir,
		sessions:      sessions,
		handler:       webHandler,
		enforcer:      enf,
		clock:         clk,
		logBuf:        logBuf,
		logger:        logger,
		callbackURI:   callbackURI,
		appLandingURI: appLandingURI,
		signingKey:    signingKeyHex,
	}
}

func seedTestCoreData(t *testing.T, store *corestore.Store, now time.Time) {
	t.Helper()
	db := store.DB()

	accounts := []corestore.Account{
		{ID: testAcmeAccountID, Slug: "acme", Name: "Acme Robotics", PlanID: "pro", CreatedAt: now},
		{ID: testGlobexAccountID, Slug: "globex", Name: "Globex Corp", PlanID: "free", CreatedAt: now},
	}
	for _, a := range accounts {
		if err := db.Table("accounts").Create(&a).Error; err != nil {
			t.Fatalf("seed account %s: %v", a.Slug, err)
		}
	}

	strPtr := func(s string) *string { return &s }
	users := []corestore.User{
		{
			ID:          testOwnerUserID,
			Email:       "owner@acme.test",
			DisplayName: strPtr("Owner Acme"),
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		},
		{
			ID:          testMultiUserID,
			Email:       "multi@acme.test",
			DisplayName: strPtr("Multi Account"),
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		},
		{
			ID:          testDisabledUserID,
			Email:       "viewer@globex.test",
			DisplayName: strPtr("Disabled Viewer"),
			AuthType:    "sso",
			Status:      "disabled",
			CreatedAt:   now,
		},
	}
	for _, u := range users {
		if err := db.Table("users").Create(&u).Error; err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	memberships := []corestore.Membership{
		{ID: corestore.NewULID(), AccountID: testAcmeAccountID, UserID: testOwnerUserID, CreatedAt: now},
		{ID: corestore.NewULID(), AccountID: testAcmeAccountID, UserID: testMultiUserID, CreatedAt: now},
		{ID: corestore.NewULID(), AccountID: testGlobexAccountID, UserID: testMultiUserID, CreatedAt: now},
		{ID: corestore.NewULID(), AccountID: testGlobexAccountID, UserID: testDisabledUserID, CreatedAt: now},
	}
	for _, m := range memberships {
		if err := db.Table("memberships").Create(&m).Error; err != nil {
			t.Fatalf("seed membership: %v", err)
		}
	}

	mappings := []corestore.SSOGroupMapping{
		{
			ID:        corestore.NewULID(),
			AccountID: testAcmeAccountID,
			IDP:       "fake",
			IDPGroup:  "hugo-owners",
			Role:      "owner",
			ScopeType: "acct",
			ScopeID:   testAcmeAccountID,
		},
		{
			ID:        corestore.NewULID(),
			AccountID: testAcmeAccountID,
			IDP:       "fake",
			IDPGroup:  "hugo-members",
			Role:      "member",
			ScopeType: "acct",
			ScopeID:   testAcmeAccountID,
		},
		{
			ID:        corestore.NewULID(),
			AccountID: testGlobexAccountID,
			IDP:       "fake",
			IDPGroup:  "hugo-members",
			Role:      "member",
			ScopeType: "acct",
			ScopeID:   testGlobexAccountID,
		},
	}
	for _, gm := range mappings {
		if err := db.Table("sso_group_mappings").Create(&gm).Error; err != nil {
			t.Fatalf("seed group mapping: %v", err)
		}
	}
}

func noRedirectClient(jar http.CookieJar) *http.Client {
	return &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

func startAndAuthorizeAtFakeIDP(t *testing.T, ts *testStack, client *http.Client, returnTo, loginHint string) (callbackURL *url.URL, code, state string) {
	t.Helper()

	startURL := ts.apiSrv.URL + "/api/v1/auth/sso/start?" + url.Values{
		"idp":        {"fake"},
		"return_to":  {returnTo},
		"login_hint": {loginHint},
	}.Encode()

	startResp, err := client.Get(startURL)
	if err != nil {
		t.Fatalf("GET sso/start: %v", err)
	}
	_ = startResp.Body.Close()

	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("sso/start status = %d, want 302", startResp.StatusCode)
	}
	authLoc := startResp.Header.Get("Location")
	if authLoc == "" {
		t.Fatalf("sso/start missing Location header")
	}
	if !strings.Contains(startResp.Header.Get("Cache-Control"), "no-store") {
		t.Fatalf("sso/start Cache-Control = %q, want no-store", startResp.Header.Get("Cache-Control"))
	}
	if startResp.Header.Get(buildinfo.HeaderVersion) == "" {
		t.Fatalf("sso/start missing %s header", buildinfo.HeaderVersion)
	}

	parsedAuth, err := url.Parse(authLoc)
	if err != nil {
		t.Fatalf("parse authorize Location: %v", err)
	}
	if parsedAuth.Query().Get("code_challenge_method") != "S256" || parsedAuth.Query().Get("code_challenge") == "" {
		t.Fatalf("authorize URL missing PKCE S256 challenge: %s", authLoc)
	}
	if parsedAuth.Query().Get("nonce") == "" || parsedAuth.Query().Get("state") == "" {
		t.Fatalf("authorize URL missing state/nonce: %s", authLoc)
	}

	// Follow authorize redirect at the fake IdP.
	idpResp, err := client.Get(authLoc)
	if err != nil {
		t.Fatalf("GET fake IdP /authorize: %v", err)
	}
	_ = idpResp.Body.Close()
	if idpResp.StatusCode != http.StatusFound {
		t.Fatalf("fake IdP /authorize status = %d, want 302", idpResp.StatusCode)
	}

	cbLoc := idpResp.Header.Get("Location")
	cbURL, err := url.Parse(cbLoc)
	if err != nil {
		t.Fatalf("parse callback Location %q: %v", cbLoc, err)
	}
	return cbURL, cbURL.Query().Get("code"), cbURL.Query().Get("state")
}

// TestAC1_SSOStartCallbackAndMeAgainstFakeIdP verifies AC-1:
// Given login_hint owner@acme.test, when start then callback complete against
// the fake IdP, then a session for account acme is issued and GET /api/v1/me
// returns that user.
func TestAC1_SSOStartCallbackAndMeAgainstFakeIdP(t *testing.T) {
	ts := newTestStack(t)
	client := noRedirectClient(nil)

	cbURL, code, state := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, "owner@acme.test")
	if code == "" || state == "" {
		t.Fatalf("expected non-empty code and state from fake IdP, got code=%q state=%q", code, state)
	}

	cbReq, err := http.NewRequest(http.MethodGet, cbURL.String(), nil)
	if err != nil {
		t.Fatalf("new callback req: %v", err)
	}
	cbReq.Header.Set("Accept", "application/json")

	cbResp, err := client.Do(cbReq)
	if err != nil {
		t.Fatalf("GET sso/callback: %v", err)
	}
	defer func() { _ = cbResp.Body.Close() }()

	if cbResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(cbResp.Body)
		t.Fatalf("sso/callback status = %d, want 200; body=%s", cbResp.StatusCode, string(body))
	}

	var sess gen.Session
	if err := json.NewDecoder(cbResp.Body).Decode(&sess); err != nil {
		t.Fatalf("decode Session: %v", err)
	}

	if derefStr(sess.AccessToken) == "" || derefStr(sess.RefreshToken) == "" {
		t.Fatalf("expected non-empty access_token and refresh_token: %+v", sess)
	}
	if derefStr(sess.AccountId) != testAcmeAccountID {
		t.Fatalf("account_id = %q, want %q", derefStr(sess.AccountId), testAcmeAccountID)
	}
	if sess.AccountSlug == nil || *sess.AccountSlug != "acme" {
		t.Fatalf("account_slug = %v, want acme", sess.AccountSlug)
	}
	if sess.ExpiresIn == nil || *sess.ExpiresIn != 900 {
		t.Fatalf("expires_in = %v, want 900 (15m)", sess.ExpiresIn)
	}
	if sess.SessionId == nil || *sess.SessionId == "" {
		t.Fatalf("expected non-empty session_id")
	}

	// Verify EdDSA JWT claims directly.
	hdr, claims, err := dev.VerifyToken(derefStr(sess.AccessToken), ts.sessions.PublicKey(), ts.clock.Now().UTC())
	if err != nil {
		t.Fatalf("VerifyToken: %v", err)
	}
	if hdr.Alg != "EdDSA" {
		t.Fatalf("jwt alg = %q, want EdDSA", hdr.Alg)
	}
	if claims.Subject != "user:"+testOwnerUserID || claims.Acct != testAcmeAccountID || claims.Session != *sess.SessionId {
		t.Fatalf("unexpected jwt claims: %+v", claims)
	}
	if claims.TokenUse != authweb.TokenUseSession {
		t.Fatalf("token_use = %q, want %q", claims.TokenUse, authweb.TokenUseSession)
	}
	if claims.Expires-claims.IssuedAt != 900 {
		t.Fatalf("jwt ttl = %ds, want 900s", claims.Expires-claims.IssuedAt)
	}

	// Verify refresh token is stored SHA-256 hashed in `sessions` (never plaintext).
	var stored corestore.Session
	if err := ts.store.DB().Table("sessions").Where("id = ?", *sess.SessionId).First(&stored).Error; err != nil {
		t.Fatalf("query sessions row: %v", err)
	}
	if stored.RefreshHash != authweb.HashRefreshToken(derefStr(sess.RefreshToken)) {
		t.Fatalf("stored refresh_hash = %q, want sha256(%q)", stored.RefreshHash, authweb.HashRefreshToken(derefStr(sess.RefreshToken)))
	}
	if stored.RefreshHash == derefStr(sess.RefreshToken) {
		t.Fatalf("plaintext refresh token must never be stored in sessions")
	}

	// Verify GET /api/v1/me returns owner@acme.test with the issued Bearer JWT.
	meReq, err := http.NewRequest(http.MethodGet, ts.apiSrv.URL+"/api/v1/me", nil)
	if err != nil {
		t.Fatalf("new /api/v1/me req: %v", err)
	}
	meReq.Header.Set("Authorization", "Bearer "+derefStr(sess.AccessToken))
	meResp, err := client.Do(meReq)
	if err != nil {
		t.Fatalf("GET /api/v1/me: %v", err)
	}
	defer func() { _ = meResp.Body.Close() }()

	if meResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(meResp.Body)
		t.Fatalf("GET /api/v1/me status = %d, want 200; body=%s", meResp.StatusCode, string(body))
	}
	var me gen.Me
	if err := json.NewDecoder(meResp.Body).Decode(&me); err != nil {
		t.Fatalf("decode Me: %v", err)
	}
	if string(me.Email) != "owner@acme.test" {
		t.Fatalf("me.email = %q, want owner@acme.test", me.Email)
	}
	if me.AccountId != testAcmeAccountID || me.UserId != testOwnerUserID {
		t.Fatalf("unexpected me identity: %+v", me)
	}
	if me.AccountSlug == nil || *me.AccountSlug != "acme" {
		t.Fatalf("me.account_slug = %v, want acme", me.AccountSlug)
	}

	// Verify POST /api/v1/auth/refresh rotates tokens and new JWT works on GET /api/v1/me.
	refBody, _ := json.Marshal(map[string]string{"refresh_token": derefStr(sess.RefreshToken)})
	refReq, err := http.NewRequest(http.MethodPost, ts.apiSrv.URL+"/api/v1/auth/refresh", bytes.NewReader(refBody))
	if err != nil {
		t.Fatalf("new refresh req: %v", err)
	}
	refReq.Header.Set("Content-Type", "application/json")
	refReq.Header.Set("Idempotency-Key", "refresh-ac1-001")
	refResp, err := client.Do(refReq)
	if err != nil {
		t.Fatalf("POST /api/v1/auth/refresh: %v", err)
	}
	defer func() { _ = refResp.Body.Close() }()
	if refResp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(refResp.Body)
		t.Fatalf("refresh status = %d, want 200; body=%s", refResp.StatusCode, string(body))
	}
	var rotated gen.Session
	if err := json.NewDecoder(refResp.Body).Decode(&rotated); err != nil {
		t.Fatalf("decode rotated Session: %v", err)
	}
	if derefStr(rotated.RefreshToken) == derefStr(sess.RefreshToken) || derefStr(rotated.AccessToken) == derefStr(sess.AccessToken) {
		t.Fatalf("expected rotated refresh and access tokens to differ from initial session")
	}

	meReq2, _ := http.NewRequest(http.MethodGet, ts.apiSrv.URL+"/api/v1/me", nil)
	meReq2.Header.Set("Authorization", "Bearer "+derefStr(rotated.AccessToken))
	meResp2, err := client.Do(meReq2)
	if err != nil {
		t.Fatalf("GET /api/v1/me after refresh: %v", err)
	}
	_ = meResp2.Body.Close()
	if meResp2.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/me after refresh status = %d, want 200", meResp2.StatusCode)
	}
}

// TestAC2_RejectsDisallowedReturnToWith422Pointer verifies AC-2:
// Given return_to=https://evil.example, when start is called, then the response
// is 422 validation_failed pointing at /return_to.
func TestAC2_RejectsDisallowedReturnToWith422Pointer(t *testing.T) {
	ts := newTestStack(t)
	client := noRedirectClient(nil)

	disallowed := []string{
		"https://evil.example",
		"https://evil.example/api/v1/auth/sso/callback",
		ts.appLandingURI + "extra-unlisted",
		ts.callbackURI + "?injected=1",
		"javascript:alert(1)",
		"//evil.example/path",
		"",
	}

	for _, badReturn := range disallowed {
		u := ts.apiSrv.URL + "/api/v1/auth/sso/start?" + url.Values{
			"idp":        {"fake"},
			"return_to":  {badReturn},
			"login_hint": {"owner@acme.test"},
		}.Encode()

		resp, err := client.Get(u)
		if err != nil {
			t.Fatalf("GET sso/start (%q): %v", badReturn, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("return_to=%q: status = %d, want 422; body=%s", badReturn, resp.StatusCode, string(body))
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
			t.Fatalf("return_to=%q: Content-Type = %q, want %s", badReturn, ct, httpx.ContentTypeProblemJSON)
		}
		var prob gen.Problem
		if err := json.Unmarshal(body, &prob); err != nil {
			t.Fatalf("decode problem for %q: %v", badReturn, err)
		}
		if prob.Code != httpx.CodeValidationFailed {
			t.Fatalf("return_to=%q: code = %q, want %q", badReturn, prob.Code, httpx.CodeValidationFailed)
		}
		if prob.Pointer == nil || *prob.Pointer != "/return_to" {
			t.Fatalf("return_to=%q: pointer = %v, want /return_to", badReturn, prob.Pointer)
		}
	}

	// Unknown provider must return 503 upstream_unavailable.
	unknownResp, err := client.Get(ts.apiSrv.URL + "/api/v1/auth/sso/start?" + url.Values{
		"idp":       {"does-not-exist"},
		"return_to": {ts.callbackURI},
	}.Encode())
	if err != nil {
		t.Fatalf("GET sso/start unknown idp: %v", err)
	}
	unknownBody, _ := io.ReadAll(unknownResp.Body)
	_ = unknownResp.Body.Close()
	if unknownResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("unknown idp status = %d, want 503; body=%s", unknownResp.StatusCode, string(unknownBody))
	}
}

// TestAC3_ConsumedStateReturns401InvalidStateAndReplayedCodeRejected verifies AC-3:
// Given a callback with a consumed state, when called, then the response is 401
// invalid_state, and a replayed authorization code is also rejected.
func TestAC3_ConsumedStateReturns401InvalidStateAndReplayedCodeRejected(t *testing.T) {
	ts := newTestStack(t)
	client := noRedirectClient(nil)

	cbURL, consumedCode, consumedState := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, "owner@acme.test")

	// First callback consumes state and succeeds.
	firstResp, err := client.Get(cbURL.String())
	if err != nil {
		t.Fatalf("first callback: %v", err)
	}
	_ = firstResp.Body.Close()
	if firstResp.StatusCode != http.StatusOK {
		t.Fatalf("first callback status = %d, want 200", firstResp.StatusCode)
	}

	// Second callback with the consumed state MUST return 401 invalid_state.
	replayResp, err := client.Get(cbURL.String())
	if err != nil {
		t.Fatalf("replayed callback: %v", err)
	}
	replayBody, _ := io.ReadAll(replayResp.Body)
	_ = replayResp.Body.Close()
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed state status = %d, want 401; body=%s", replayResp.StatusCode, string(replayBody))
	}
	var prob gen.Problem
	if err := json.Unmarshal(replayBody, &prob); err != nil {
		t.Fatalf("decode problem: %v", err)
	}
	if prob.Code != "invalid_state" {
		t.Fatalf("replayed state code = %q, want invalid_state", prob.Code)
	}

	// Unknown / empty state or missing code also returns 401 invalid_state.
	for _, q := range []url.Values{
		{"code": {consumedCode}, "state": {"unknown-state-value"}},
		{"code": {consumedCode}, "state": {""}},
		{"code": {""}, "state": {consumedState}},
	} {
		resp, err := client.Get(ts.callbackURI + "?" + q.Encode())
		if err != nil {
			t.Fatalf("callback %v: %v", q, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("callback %v status = %d, want 401; body=%s", q, resp.StatusCode, string(b))
		}
		var p gen.Problem
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatalf("decode problem: %v", err)
		}
		if p.Code != "invalid_state" {
			t.Fatalf("callback %v code = %q, want invalid_state", q, p.Code)
		}
	}

	// Replayed authorization code paired with a fresh valid state MUST fail exchange
	// and never issue a session.
	_, _, freshState := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, "owner@acme.test")
	var beforeCount int64
	if err := ts.store.DB().Table("sessions").Count(&beforeCount).Error; err != nil {
		t.Fatalf("count sessions before: %v", err)
	}
	replayedCodeURL := ts.callbackURI + "?" + url.Values{
		"code":  {consumedCode},
		"state": {freshState},
	}.Encode()
	codeResp, err := client.Get(replayedCodeURL)
	if err != nil {
		t.Fatalf("replayed code callback: %v", err)
	}
	codeBody, _ := io.ReadAll(codeResp.Body)
	_ = codeResp.Body.Close()
	if codeResp.StatusCode == http.StatusOK || codeResp.StatusCode == http.StatusFound {
		t.Fatalf("replayed code unexpectedly succeeded: status=%d body=%s", codeResp.StatusCode, string(codeBody))
	}
	var afterCount int64
	if err := ts.store.DB().Table("sessions").Count(&afterCount).Error; err != nil {
		t.Fatalf("count sessions after: %v", err)
	}
	if afterCount != beforeCount {
		t.Fatalf("replayed code created %d unexpected session(s)", afterCount-beforeCount)
	}
}

// TestAC4_OpenAPIContractMatchesRealResponses verifies AC-4:
// ssoStart, ssoCallback, refreshSession are x-status: implemented and public,
// and real responses validate cleanly against api/openapi/hugo.v1.yaml.
func TestAC4_OpenAPIContractMatchesRealResponses(t *testing.T) {
	ts := newTestStack(t)

	specPath := filepath.Join(ts.root, "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}

	// Verify x-status: implemented and security: [] + x-public-reason for all 3 ops.
	expectedOps := map[string]struct{ method, path string }{
		"ssoStart":       {http.MethodGet, "/api/v1/auth/sso/start"},
		"ssoCallback":    {http.MethodGet, "/api/v1/auth/sso/callback"},
		"refreshSession": {http.MethodPost, "/api/v1/auth/refresh"},
	}
	for opID, info := range expectedOps {
		pi := doc.Paths.Find(info.path)
		if pi == nil {
			t.Fatalf("spec missing path %s", info.path)
		}
		op := pi.GetOperation(info.method)
		if op == nil {
			t.Fatalf("spec missing %s %s", info.method, info.path)
		}
		if op.OperationID != opID {
			t.Fatalf("%s %s operationId = %q, want %q", info.method, info.path, op.OperationID, opID)
		}
		if got := extensionStr(op.Extensions, "x-status"); got != "implemented" {
			t.Fatalf("%s x-status = %q, want implemented", opID, got)
		}
		if op.Security == nil || len(*op.Security) != 0 {
			t.Fatalf("%s security must be [] (public)", opID)
		}
		if got := extensionStr(op.Extensions, "x-public-reason"); strings.TrimSpace(got) == "" {
			t.Fatalf("%s missing x-public-reason", opID)
		}
	}

	specRouter := newOpenAPIChiRouter(doc)
	validateHTTP := func(label string, req *http.Request, resp *http.Response, body []byte) {
		t.Helper()
		route, pathParams, err := specRouter.FindRoute(req)
		if err != nil {
			t.Fatalf("%s: FindRoute(%s %s): %v", label, req.Method, req.URL.Path, err)
		}
		reqVal := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		respVal := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqVal,
			Status:                 resp.StatusCode,
			Header:                 resp.Header,
			Body:                   io.NopCloser(bytes.NewReader(body)),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respVal); err != nil {
			t.Fatalf("%s: OpenAPI response validation failed (status=%d, body=%s): %v", label, resp.StatusCode, string(body), err)
		}
	}

	client := noRedirectClient(nil)

	// 1. ssoStart 302
	startReq, _ := http.NewRequest(http.MethodGet, ts.apiSrv.URL+"/api/v1/auth/sso/start?"+url.Values{
		"idp":        {"fake"},
		"return_to":  {ts.callbackURI},
		"login_hint": {"owner@acme.test"},
	}.Encode(), nil)
	startResp, err := client.Do(startReq)
	if err != nil {
		t.Fatalf("ssoStart 302: %v", err)
	}
	startBody, _ := io.ReadAll(startResp.Body)
	_ = startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("ssoStart status = %d, want 302", startResp.StatusCode)
	}
	validateHTTP("ssoStart-302", startReq, startResp, startBody)

	// 2. ssoStart 422
	badStartReq, _ := http.NewRequest(http.MethodGet, ts.apiSrv.URL+"/api/v1/auth/sso/start?"+url.Values{
		"idp":       {"fake"},
		"return_to": {"https://evil.example"},
	}.Encode(), nil)
	badStartResp, err := client.Do(badStartReq)
	if err != nil {
		t.Fatalf("ssoStart 422: %v", err)
	}
	badStartBody, _ := io.ReadAll(badStartResp.Body)
	_ = badStartResp.Body.Close()
	if badStartResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("ssoStart bad return_to status = %d, want 422", badStartResp.StatusCode)
	}
	validateHTTP("ssoStart-422", badStartReq, badStartResp, badStartBody)

	// 3. ssoCallback 200 (single account)
	cbURL, _, _ := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, "owner@acme.test")
	cbReq, _ := http.NewRequest(http.MethodGet, cbURL.String(), nil)
	cbReq.Header.Set("Accept", "application/json")
	cbResp, err := client.Do(cbReq)
	if err != nil {
		t.Fatalf("ssoCallback 200: %v", err)
	}
	cbBody, _ := io.ReadAll(cbResp.Body)
	_ = cbResp.Body.Close()
	if cbResp.StatusCode != http.StatusOK {
		t.Fatalf("ssoCallback status = %d, want 200; body=%s", cbResp.StatusCode, string(cbBody))
	}
	validateHTTP("ssoCallback-200", cbReq, cbResp, cbBody)

	var issued gen.Session
	if err := json.Unmarshal(cbBody, &issued); err != nil {
		t.Fatalf("unmarshal Session: %v", err)
	}

	// 4. ssoCallback 202 (multi-account chooser ticket)
	multiURL, _, _ := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, "multi@acme.test")
	multiReq, _ := http.NewRequest(http.MethodGet, multiURL.String(), nil)
	multiReq.Header.Set("Accept", "application/json")
	multiResp, err := client.Do(multiReq)
	if err != nil {
		t.Fatalf("ssoCallback 202: %v", err)
	}
	multiBody, _ := io.ReadAll(multiResp.Body)
	_ = multiResp.Body.Close()
	if multiResp.StatusCode != http.StatusAccepted {
		t.Fatalf("ssoCallback multi status = %d, want 202; body=%s", multiResp.StatusCode, string(multiBody))
	}
	validateHTTP("ssoCallback-202", multiReq, multiResp, multiBody)

	// 5. ssoCallback 401 (consumed state)
	badCBReq, _ := http.NewRequest(http.MethodGet, cbURL.String(), nil)
	badCBResp, err := client.Do(badCBReq)
	if err != nil {
		t.Fatalf("ssoCallback 401: %v", err)
	}
	badCBBody, _ := io.ReadAll(badCBResp.Body)
	_ = badCBResp.Body.Close()
	if badCBResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("ssoCallback consumed status = %d, want 401", badCBResp.StatusCode)
	}
	validateHTTP("ssoCallback-401", badCBReq, badCBResp, badCBBody)

	// 6. refreshSession 200
	refPayload, _ := json.Marshal(map[string]string{"refresh_token": derefStr(issued.RefreshToken)})
	refReq, _ := http.NewRequest(http.MethodPost, ts.apiSrv.URL+"/api/v1/auth/refresh", bytes.NewReader(refPayload))
	refReq.Header.Set("Content-Type", "application/json")
	refReq.Header.Set("Idempotency-Key", "ac4-refresh-1")
	refResp, err := client.Do(refReq)
	if err != nil {
		t.Fatalf("refreshSession 200: %v", err)
	}
	refBody, _ := io.ReadAll(refResp.Body)
	_ = refResp.Body.Close()
	if refResp.StatusCode != http.StatusOK {
		t.Fatalf("refreshSession status = %d, want 200; body=%s", refResp.StatusCode, string(refBody))
	}
	validateHTTP("refreshSession-200", refReq, refResp, refBody)

	// 7. refreshSession 401 (replayed refresh token)
	replayRefReq, _ := http.NewRequest(http.MethodPost, ts.apiSrv.URL+"/api/v1/auth/refresh", bytes.NewReader(refPayload))
	replayRefReq.Header.Set("Content-Type", "application/json")
	replayRefResp, err := client.Do(replayRefReq)
	if err != nil {
		t.Fatalf("refreshSession 401: %v", err)
	}
	replayRefBody, _ := io.ReadAll(replayRefResp.Body)
	_ = replayRefResp.Body.Close()
	if replayRefResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("refreshSession replay status = %d, want 401", replayRefResp.StatusCode)
	}
	validateHTTP("refreshSession-401", replayRefReq, replayRefResp, replayRefBody)
}

// TestAC5_BrowserFlowLandingReturnToAndCookieRefresh verifies AC-5:
// Browser sign-in using `return_to=<baseURL>/` and `login_hint=owner@acme.test`
// redirects through the fake IdP and `/api/v1/auth/sso/callback`, sets the
// HttpOnly `hugo_refresh` cookie, lands on `<baseURL>/`, and allows the SPA's
// cookie-based `POST /api/v1/auth/refresh` + `GET /api/v1/me` flow to complete
// (including across separate API replicas sharing the encrypted StateStore).
func TestAC5_BrowserFlowLandingReturnToAndCookieRefresh(t *testing.T) {
	ts := newTestStack(t)

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	browserClient := noRedirectClient(jar)

	// Start with app landing URL (`<baseURL>/`) exactly like AC-5.
	cbURL, _, _ := startAndAuthorizeAtFakeIDP(t, ts, browserClient, ts.appLandingURI, "owner@acme.test")
	if cbURL.Path != authweb.CallbackPath {
		t.Fatalf("expected IdP redirect to %s, got %s", authweb.CallbackPath, cbURL.String())
	}

	// Simulate browser navigation to callback (`Accept: text/html,...`).
	cbReq, err := http.NewRequest(http.MethodGet, cbURL.String(), nil)
	if err != nil {
		t.Fatalf("new browser callback req: %v", err)
	}
	cbReq.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	cbResp, err := browserClient.Do(cbReq)
	if err != nil {
		t.Fatalf("browser callback: %v", err)
	}
	_ = cbResp.Body.Close()

	if cbResp.StatusCode != http.StatusFound {
		t.Fatalf("browser callback status = %d, want 302 redirect to landing", cbResp.StatusCode)
	}
	if gotLoc := cbResp.Header.Get("Location"); gotLoc != ts.appLandingURI {
		t.Fatalf("browser callback Location = %q, want %q", gotLoc, ts.appLandingURI)
	}

	// Verify HttpOnly refresh cookie is stored in browser jar for /api/v1/auth.
	authURL, _ := url.Parse(ts.apiSrv.URL + "/api/v1/auth/refresh")
	var foundRefreshCookie bool
	for _, c := range jar.Cookies(authURL) {
		if c.Name == authweb.RefreshCookieName && c.Value != "" {
			foundRefreshCookie = true
		}
	}
	if !foundRefreshCookie {
		t.Fatalf("expected %s cookie in browser jar after callback", authweb.RefreshCookieName)
	}

	// Simulate apps/web's automatic cookie refresh (`POST /api/v1/auth/refresh` with `{}`).
	refReq, _ := http.NewRequest(http.MethodPost, ts.apiSrv.URL+"/api/v1/auth/refresh", strings.NewReader(`{}`))
	refReq.Header.Set("Content-Type", "application/json")
	refReq.Header.Set("Idempotency-Key", "browser-cookie-refresh-1")
	refResp, err := browserClient.Do(refReq)
	if err != nil {
		t.Fatalf("cookie refresh: %v", err)
	}
	defer func() { _ = refResp.Body.Close() }()
	if refResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(refResp.Body)
		t.Fatalf("cookie refresh status = %d, want 200; body=%s", refResp.StatusCode, string(b))
	}
	var sess gen.Session
	if err := json.NewDecoder(refResp.Body).Decode(&sess); err != nil {
		t.Fatalf("decode cookie-refreshed Session: %v", err)
	}

	// Call GET /api/v1/me with the refreshed access token -> signed in as owner@acme.test.
	meReq, _ := http.NewRequest(http.MethodGet, ts.apiSrv.URL+"/api/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+derefStr(sess.AccessToken))
	meResp, err := browserClient.Do(meReq)
	if err != nil {
		t.Fatalf("GET /api/v1/me: %v", err)
	}
	defer func() { _ = meResp.Body.Close() }()
	if meResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(meResp.Body)
		t.Fatalf("GET /api/v1/me status = %d, want 200; body=%s", meResp.StatusCode, string(b))
	}
	var me gen.Me
	if err := json.NewDecoder(meResp.Body).Decode(&me); err != nil {
		t.Fatalf("decode Me: %v", err)
	}
	if string(me.Email) != "owner@acme.test" {
		t.Fatalf("me.email = %q, want owner@acme.test", me.Email)
	}

	// Verify cross-replica callback: Start on replica A (ts.handler), Complete on
	// replica B (fresh Handler sharing only DB StateStore + signed cookie).
	jar2, _ := cookiejar.New(nil)
	client2 := noRedirectClient(jar2)
	cbURL2, _, _ := startAndAuthorizeAtFakeIDP(t, ts, client2, ts.appLandingURI, "owner@acme.test")

	scopePolicy, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("DefaultScopePolicy: %v", err)
	}
	kitB, err := kit.New(kit.Config{
		Providers:  ts.providerStore,
		States:     ts.stateStore,
		Secrets:    ts.providerStore.SecretResolver(),
		Directory:  ts.dir,
		Policy:     scopePolicy.PolicyFunc(),
		HTTPClient: ts.idpSrv.Client(),
		NewID:      directory.NewID,
		Now:        ts.clock.Now,
		Logger:     ts.logger,
	})
	if err != nil {
		t.Fatalf("replica B kit.New: %v", err)
	}
	handlerB, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:      kitB,
		Parties:  provider.Parties(ts.providerStore),
		Sessions: ts.sessions,
		BaseURL:  ts.apiSrv.URL,
		Clock:    ts.clock,
		Logger:   ts.logger,
	})
	if err != nil {
		t.Fatalf("replica B NewHandler: %v", err)
	}
	rec := httptest.NewRecorder()
	reqB := httptest.NewRequest(http.MethodGet, cbURL2.String(), nil)
	reqB.Header.Set("Accept", "text/html")
	for _, c := range jar2.Cookies(cbURL2) {
		reqB.AddCookie(c)
	}
	codeB := cbURL2.Query().Get("code")
	stateB := cbURL2.Query().Get("state")
	handlerB.SsoCallback(rec, reqB, gen.SsoCallbackParams{Code: &codeB, State: &stateB})
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != ts.appLandingURI {
		t.Fatalf("replica B callback status=%d location=%q, want 302 %q", rec.Code, rec.Header().Get("Location"), ts.appLandingURI)
	}
}

// TestAC6_SecurityInvariantsRefreshReplayChooserAndNoLogLeakage verifies AC-6:
//   - identical 401 invalid_credentials body for every link/token refusal
//   - zero leakage of tokens, secrets, authorization codes, or e-mail in logs
//   - multi-account chooser ticket issuance and verification
//   - atomic refresh rotation, replay detection revoking active session, and
//     concurrency safety under -race
//   - WireApp integration with app.App
func TestAC6_SecurityInvariantsRefreshReplayChooserAndNoLogLeakage(t *testing.T) {
	ts := newTestStack(t)
	client := noRedirectClient(nil)

	// 1. Multi-account chooser ticket (`multi@acme.test` belongs to acme + globex).
	multiCB, _, _ := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, "multi@acme.test")
	multiReq, _ := http.NewRequest(http.MethodGet, multiCB.String(), nil)
	multiReq.Header.Set("Accept", "application/json")
	multiResp, err := client.Do(multiReq)
	if err != nil {
		t.Fatalf("multi callback: %v", err)
	}
	multiBody, _ := io.ReadAll(multiResp.Body)
	_ = multiResp.Body.Close()
	if multiResp.StatusCode != http.StatusAccepted {
		t.Fatalf("multi callback status = %d, want 202; body=%s", multiResp.StatusCode, string(multiBody))
	}
	var challenge gen.ChooserChallenge
	if err := json.Unmarshal(multiBody, &challenge); err != nil {
		t.Fatalf("decode ChooserChallenge: %v", err)
	}
	if challenge.ExpiresIn != 300 || len(challenge.Accounts) != 2 {
		t.Fatalf("unexpected chooser challenge: expires_in=%d accounts=%d", challenge.ExpiresIn, len(challenge.Accounts))
	}
	chooserClaims, err := authweb.VerifyChooserTicket(challenge.ChooserTicket, ts.sessions.PublicKey(), ts.clock.Now().UTC())
	if err != nil {
		t.Fatalf("VerifyChooserTicket: %v", err)
	}
	if chooserClaims.TokenUse != authweb.TokenUseChooser || len(chooserClaims.Accounts) != 2 {
		t.Fatalf("unexpected chooser claims: %+v", chooserClaims)
	}
	// Expired chooser ticket is rejected.
	if _, err := authweb.VerifyChooserTicket(challenge.ChooserTicket, ts.sessions.PublicKey(), ts.clock.Now().UTC().Add(6*time.Minute)); !errors.Is(err, authweb.ErrInvalidChooser) {
		t.Fatalf("expired chooser err = %v, want ErrInvalidChooser", err)
	}
	// Chooser ticket cannot be used as an API access token on GET /api/v1/me.
	chooserMeReq, _ := http.NewRequest(http.MethodGet, ts.apiSrv.URL+"/api/v1/me", nil)
	chooserMeReq.Header.Set("Authorization", "Bearer "+challenge.ChooserTicket)
	chooserMeResp, err := client.Do(chooserMeReq)
	if err != nil {
		t.Fatalf("GET /api/v1/me with chooser ticket: %v", err)
	}
	_ = chooserMeResp.Body.Close()
	if chooserMeResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("chooser ticket on /api/v1/me status = %d, want 401", chooserMeResp.StatusCode)
	}

	// 2. Uniform 401 invalid_credentials across every link/token refusal:
	//    a) unknown user in HUGO directory (`admin@acme.test` exists in fake IdP, not seeded in DB)
	//    b) disabled user (`viewer@globex.test` seeded with status='disabled')
	//    c) unverified email (`unverified@acme.test` has email_verified: false)
	//    d) IdP error redirect (`error=access_denied` for `secret.stranger@evil.test`)
	refusalBodies := make([]gen.Problem, 0, 4)

	for _, hint := range []string{"admin@acme.test", "viewer@globex.test", "unverified@acme.test"} {
		cb, _, _ := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, hint)
		resp, err := client.Get(cb.String())
		if err != nil {
			t.Fatalf("refusal callback (%s): %v", hint, err)
		}
		b, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("refusal (%s) status = %d, want 401; body=%s", hint, resp.StatusCode, string(b))
		}
		var p gen.Problem
		if err := json.Unmarshal(b, &p); err != nil {
			t.Fatalf("decode refusal problem: %v", err)
		}
		refusalBodies = append(refusalBodies, p)
	}

	// Unknown user refused by fake IdP (`error=access_denied`).
	strangerEmail := "secret.stranger@evil.test"
	strangerCB, _, _ := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, strangerEmail)
	strangerResp, err := client.Get(strangerCB.String())
	if err != nil {
		t.Fatalf("stranger callback: %v", err)
	}
	strangerBody, _ := io.ReadAll(strangerResp.Body)
	_ = strangerResp.Body.Close()
	if strangerResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stranger status = %d, want 401; body=%s", strangerResp.StatusCode, string(strangerBody))
	}
	var strangerProb gen.Problem
	if err := json.Unmarshal(strangerBody, &strangerProb); err != nil {
		t.Fatalf("decode stranger problem: %v", err)
	}
	refusalBodies = append(refusalBodies, strangerProb)

	// Every link refusal must have identical status, code, title, and detail.
	for i := 1; i < len(refusalBodies); i++ {
		if refusalBodies[i].Code != "invalid_credentials" ||
			refusalBodies[i].Code != refusalBodies[0].Code ||
			refusalBodies[i].Title != refusalBodies[0].Title ||
			derefStr(refusalBodies[i].Detail) != derefStr(refusalBodies[0].Detail) {
			t.Fatalf("refusal %d differs from refusal 0: %+v vs %+v", i, refusalBodies[i], refusalBodies[0])
		}
	}

	// 3. Refresh token rotation, replay detection (revoking active session!), and concurrent race.
	cbOK, authCode, _ := startAndAuthorizeAtFakeIDP(t, ts, client, ts.callbackURI, "owner@acme.test")
	okResp, err := client.Get(cbOK.String())
	if err != nil {
		t.Fatalf("happy callback: %v", err)
	}
	var s1 gen.Session
	if err := json.NewDecoder(okResp.Body).Decode(&s1); err != nil {
		t.Fatalf("decode s1: %v", err)
	}
	_ = okResp.Body.Close()

	// Rotate R1 -> R2.
	s2, err := ts.sessions.RotateRefresh(context.Background(), derefStr(s1.RefreshToken))
	if err != nil {
		t.Fatalf("RotateRefresh(R1): %v", err)
	}

	// Replay R1 -> MUST detect replay, return ErrRefreshReplay, AND revoke S2!
	if _, err := ts.sessions.RotateRefresh(context.Background(), derefStr(s1.RefreshToken)); !errors.Is(err, authweb.ErrRefreshReplay) {
		t.Fatalf("replayed R1 err = %v, want ErrRefreshReplay", err)
	}

	// Presenting R2 after R1 replay MUST fail (S2 was revoked on replay detection).
	if _, err := ts.sessions.RotateRefresh(context.Background(), derefStr(s2.RefreshToken)); !errors.Is(err, authweb.ErrRefreshReplay) {
		t.Fatalf("R2 after replay detection err = %v, want ErrRefreshReplay (session revoked)", err)
	}

	// Concurrent refresh race: 8 goroutines present the same valid refresh token;
	// at most 1 succeeds and all others fail without races.
	sRace, err := ts.sessions.IssueSession(context.Background(), authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerUserID,
		Email:       "owner@acme.test",
		DisplayName: "Owner Acme",
	})
	if err != nil {
		t.Fatalf("IssueSession for race test: %v", err)
	}

	const workers = 8
	var (
		wg        sync.WaitGroup
		succeeded atomic.Int32
		startGate = make(chan struct{})
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-startGate
			if _, rErr := ts.sessions.RotateRefresh(context.Background(), derefStr(sRace.RefreshToken)); rErr == nil {
				succeeded.Add(1)
			}
		}()
	}
	close(startGate)
	wg.Wait()
	if got := succeeded.Load(); got != 1 {
		t.Fatalf("concurrent RotateRefresh successes = %d, want exactly 1", got)
	}

	// 4. Verify structured `auth.auth_start_cb` logs exist and NEVER leak tokens,
	//    secrets, authorization codes, or e-mail addresses.
	logs := ts.logBuf.String()
	if !strings.Contains(logs, authweb.LogEventName) {
		t.Fatalf("expected structured log event %q in logs", authweb.LogEventName)
	}
	forbidden := []string{
		derefStr(s1.AccessToken),
		derefStr(s1.RefreshToken),
		derefStr(s2.AccessToken),
		derefStr(s2.RefreshToken),
		challenge.ChooserTicket,
		authCode,
		strangerEmail,
		"admin@acme.test",
		"viewer@globex.test",
		"unverified@acme.test",
		"owner@acme.test",
		"fake-client-secret-not-for-logs",
		ts.signingKey,
	}
	for _, secret := range forbidden {
		if secret != "" && strings.Contains(logs, secret) {
			t.Fatalf("sensitive value %q leaked into logs", secret)
		}
	}

	// 5. Verify WireApp registers auth.web.sessions and auth.web.handler cleanly on app.App.
	wireApp := &app.App{
		Config: app.Config{
			Role:    app.RoleAPI,
			Env:     "local",
			BaseURL: ts.apiSrv.URL,
		},
		Repos:  app.NewRepos(),
		Clock:  ts.clock,
		Logger: ts.logger,
	}
	wireApp.Repos.Register("core.store", ts.store)
	wireApp.Repos.Register(authproviders.RepoKeyProviderStore, ts.providerStore)
	wireApp.Repos.Register(authproviders.RepoKeyStateStore, ts.stateStore)
	authweb.WireApp(wireApp)
	if _, ok := wireApp.Repos.Lookup("auth.web.handler"); !ok {
		t.Fatalf("WireApp did not register auth.web.handler")
	}
	if _, ok := wireApp.Repos.Lookup("auth.web.sessions"); !ok {
		t.Fatalf("WireApp did not register auth.web.sessions")
	}
	if wireApp.Server == nil {
		t.Fatalf("WireApp did not wrap app.Server")
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func extensionStr(ext map[string]any, key string) string {
	if ext == nil {
		return ""
	}
	v, ok := ext[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// Lightweight Chi-backed OpenAPI router for kin-openapi response validation in TestAC4.
type openAPIChiRouter struct {
	doc       *openapi3.T
	mux       *chi.Mux
	byPattern map[string]openAPIChiEntry
}

type openAPIChiEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	op           *openapi3.Operation
}

func newOpenAPIChiRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]openAPIChiEntry)
	if doc.Paths != nil {
		for pathTemplate, pi := range doc.Paths.Map() {
			if pi == nil {
				continue
			}
			for method, op := range pi.Operations() {
				if op == nil {
					continue
				}
				m := strings.ToUpper(method)
				mux.Method(m, pathTemplate, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
				byPattern[m+" "+pathTemplate] = openAPIChiEntry{
					pathTemplate: pathTemplate,
					pathItem:     pi,
					method:       m,
					op:           op,
				}
			}
		}
	}
	return &openAPIChiRouter{doc: doc, mux: mux, byPattern: byPattern}
}

func (r *openAPIChiRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	path := req.URL.Path
	if path == "" {
		path = "/"
	}
	method := strings.ToUpper(req.Method)
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, method, path) {
		return nil, nil, routers.ErrPathNotFound
	}
	pat := rctx.RoutePattern()
	entry, ok := r.byPattern[method+" "+pat]
	if !ok {
		return nil, nil, routers.ErrPathNotFound
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		if i < len(rctx.URLParams.Values) {
			params[k] = rctx.URLParams.Values[i]
		}
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.op,
	}, params, nil
}

// TestAuthStartCB_4xxValidationLogsAtInfo verifies expected client 4xx auth
// validation paths (unauthenticated refresh probe without cookie, missing idp,
// invalid return_to, missing callback code/state) log at INFO rather than WARN
// so clean-logs does not false-positive on normal anonymous browser traffic.
func TestAuthStartCB_4xxValidationLogsAtInfo(t *testing.T) {
	ts := newTestStack(t)
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	cases := []struct {
		name        string
		method      string
		target      string
		wantStatus  int
		wantOutcome string
	}{
		{
			name:        "refresh_missing_token",
			method:      http.MethodPost,
			target:      "/api/v1/auth/refresh",
			wantStatus:  http.StatusUnauthorized,
			wantOutcome: "refresh_missing_token",
		},
		{
			name:        "start_missing_idp",
			method:      http.MethodGet,
			target:      "/api/v1/auth/sso/start?return_to=" + url.QueryEscape(ts.appLandingURI),
			wantStatus:  http.StatusUnprocessableEntity,
			wantOutcome: "start_missing_idp",
		},
		{
			name:        "start_invalid_return_to",
			method:      http.MethodGet,
			target:      "/api/v1/auth/sso/start?idp=fake&return_to=not-a-url",
			wantStatus:  http.StatusUnprocessableEntity,
			wantOutcome: "start_invalid_return_to",
		},
		{
			name:        "callback_invalid_state",
			method:      http.MethodGet,
			target:      "/api/v1/auth/sso/callback",
			wantStatus:  http.StatusUnauthorized,
			wantOutcome: "callback_invalid_state",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			beforeLen := len(ts.logBuf.String())
			req, err := http.NewRequest(tc.method, ts.apiSrv.URL+tc.target, nil)
			if err != nil {
				t.Fatalf("NewRequest: %v", err)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("client.Do: %v", err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", resp.StatusCode, tc.wantStatus, string(body))
			}

			delta := ts.logBuf.String()[beforeLen:]
			var found bool
			for _, line := range strings.Split(strings.TrimSpace(delta), "\n") {
				if strings.TrimSpace(line) == "" {
					continue
				}
				var entry map[string]any
				if err := json.Unmarshal([]byte(line), &entry); err != nil {
					continue
				}
				if entry["msg"] != authweb.LogEventName {
					continue
				}
				if entry["outcome"] == tc.wantOutcome {
					found = true
					if lvl, _ := entry["level"].(string); !strings.EqualFold(lvl, "INFO") {
						t.Fatalf("outcome %q logged at level %q, want INFO (line=%s)", tc.wantOutcome, lvl, line)
					}
				}
			}
			if !found {
				t.Fatalf("expected %s log with outcome %q, got:\n%s", authweb.LogEventName, tc.wantOutcome, delta)
			}
		})
	}
}

// TestCR022_PlatformOperatorRefreshDomainScopingAndDBErrorRollback verifies:
//  1. `casbin_rule` operator lookup constrains `v2` strictly to `*` or
//     `acct:01J0000000000000000000PLAT` (a tenant-scoped role:operator row is rejected).
//  2. DB query errors inside `isActivePlatformOperatorTx` propagate out of
//     `RotateRefresh` and roll back the session `revoked_at` update instead of
//     committing revocation and returning 401.
func TestCR022_PlatformOperatorRefreshDomainScopingAndDBErrorRollback(t *testing.T) {
	ctx := context.Background()
	ts := newTestStack(t)

	const (
		platAcctID = "01J0000000000000000000PLAT"
		opUserID   = "01J00000000000000000PLAT99"
	)
	now := ts.clock.Now().UTC()
	if err := ts.store.DB().Table("accounts").Create(&corestore.Account{
		ID:        platAcctID,
		Name:      "HuGo Platform",
		Slug:      "platform",
		PlanID:    "team",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed platform account: %v", err)
	}
	opName := "Platform Operator"
	if err := ts.store.DB().Table("users").Create(&corestore.User{
		ID:          opUserID,
		Email:       "op-refresh@hugo.test",
		DisplayName: &opName,
		AuthType:    "password",
		Status:      "active",
		CreatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed platform operator user: %v", err)
	}
	if err := ts.store.DB().Exec(`
		CREATE TABLE IF NOT EXISTS casbin_rule (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			ptype TEXT,
			v0 TEXT,
			v1 TEXT,
			v2 TEXT,
			v3 TEXT,
			v4 TEXT,
			v5 TEXT
		)
	`).Error; err != nil {
		t.Fatalf("create casbin_rule: %v", err)
	}

	ident := authweb.AccountIdentity{
		MembershipID: "plat-" + opUserID,
		AccountID:    platAcctID,
		AccountSlug:  "platform",
		UserID:       opUserID,
		Email:        "op-refresh@hugo.test",
		DisplayName:  opName,
	}

	// 1. Grant role:operator ONLY in a non-platform tenant domain -> RotateRefresh must reject.
	if err := ts.store.DB().Exec(`
		INSERT INTO casbin_rule (ptype, v0, v1, v2) VALUES ('g', ?, 'role:operator', ?)
	`, "user:"+opUserID, "acct:"+testAcmeAccountID).Error; err != nil {
		t.Fatalf("insert tenant-domain operator rule: %v", err)
	}
	sWrongDomain, err := ts.sessions.IssueSession(ctx, ident)
	if err != nil {
		t.Fatalf("IssueSession (wrong domain): %v", err)
	}
	if _, err := ts.sessions.RotateRefresh(ctx, derefStr(sWrongDomain.RefreshToken)); !errors.Is(err, authweb.ErrInvalidRefresh) {
		t.Fatalf("RotateRefresh with tenant-scoped role:operator err = %v, want ErrInvalidRefresh", err)
	}

	// 2. Grant role:operator in canonical platform domain -> RotateRefresh succeeds.
	if err := ts.store.DB().Exec(`
		INSERT INTO casbin_rule (ptype, v0, v1, v2) VALUES ('g', ?, 'role:operator', ?)
	`, "user:"+opUserID, "acct:"+platAcctID).Error; err != nil {
		t.Fatalf("insert platform-domain operator rule: %v", err)
	}
	sValid, err := ts.sessions.IssueSession(ctx, ident)
	if err != nil {
		t.Fatalf("IssueSession (valid platform domain): %v", err)
	}
	sRotated, err := ts.sessions.RotateRefresh(ctx, derefStr(sValid.RefreshToken))
	if err != nil {
		t.Fatalf("RotateRefresh with canonical platform domain failed: %v", err)
	}
	if derefStr(sRotated.SessionId) == "" || derefStr(sRotated.RefreshToken) == "" {
		t.Fatalf("unexpected rotated session: %+v", sRotated)
	}

	// 3. Simulate a DB error inside isActivePlatformOperatorTx (platform_admins exists
	//    but querying `status` fails): RotateRefresh must return a DB error (NOT
	//    ErrInvalidRefresh) AND roll back the `revoked_at` update on the session row!
	if err := ts.store.DB().Exec(`DROP TABLE IF EXISTS platform_admins`).Error; err != nil {
		t.Fatalf("drop platform_admins: %v", err)
	}
	if err := ts.store.DB().Exec(`CREATE TABLE platform_admins (id TEXT PRIMARY KEY)`).Error; err != nil {
		t.Fatalf("create broken platform_admins table: %v", err)
	}

	_, err = ts.sessions.RotateRefresh(ctx, derefStr(sRotated.RefreshToken))
	if err == nil {
		t.Fatal("RotateRefresh with broken platform_admins schema succeeded, want DB error")
	}
	if errors.Is(err, authweb.ErrInvalidRefresh) {
		t.Fatalf("RotateRefresh swallowed DB error as ErrInvalidRefresh: %v", err)
	}

	var sessRow corestore.Session
	if qErr := ts.store.DB().
		Table("sessions").
		Where("id = ?", derefStr(sRotated.SessionId)).
		First(&sessRow).Error; qErr != nil {
		t.Fatalf("query session row: %v", qErr)
	}
	if sessRow.RevokedAt != nil {
		t.Fatalf("session %s revoked_at = %v after DB error, want NULL (transaction rolled back)", derefStr(sRotated.SessionId), sessRow.RevokedAt)
	}

	// Once the transient DB error clears, the rolled-back refresh token still rotates cleanly!
	if err := ts.store.DB().Exec(`DROP TABLE platform_admins`).Error; err != nil {
		t.Fatalf("drop broken platform_admins: %v", err)
	}
	if _, err := ts.sessions.RotateRefresh(ctx, derefStr(sRotated.RefreshToken)); err != nil {
		t.Fatalf("RotateRefresh after DB recovery failed: %v", err)
	}
}
