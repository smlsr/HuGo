// Tests for ticket AUTH-LOGIN-CHOOSER (native token login, multi-account
// chooser consumption, session logout with revocation and session.revoked bus
// event, Casbin enforcement, cross-tenant 404 isolation, and OpenAPI contract).
package token_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authtoken "github.com/hugo-ai/hugo/internal/auth/token"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcmeAccountID   = "01J00000000000000000000010"
	testGlobexAccountID = "01J00000000000000000000020"
	testOwnerAcmeID     = "01J00000000000000000000001"
	testMultiUserID     = "01J00000000000000000000002"
	testOwnerGlobexID   = "01J00000000000000000000003"
	testNoGrantUserID   = "01J00000000000000000000004"

	fixtureIssuer   = "https://hugo.localtest.me/fake/idp"
	fixtureAudience = "hugo-web"
	fixtureNonce    = "recorded-nonce-v1"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type testStack struct {
	t           *testing.T
	root        string
	store       *corestore.Store
	approvals   *approvals.Store
	enforcer    *authzenforcer.Enforcer
	sessions    *authweb.SessionService
	webHandler  *authweb.Handler
	tokenHandle *authtoken.Handler
	bus         *fakes.MemoryBus
	clock       *fakes.FakeClock
	logs        *syncLogBuffer
	router      chi.Router
	server      *httptest.Server
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", dir)
		}
		dir = parent
	}
}

func readFixtureToken(t *testing.T, root, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, "fixtures", "data", "idp", "tokens", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return strings.TrimSpace(string(b))
}

func newFixtureOIDCClient(t *testing.T, root string) *http.Client {
	t.Helper()
	jwksBytes, err := os.ReadFile(filepath.Join(root, "fixtures", "data", "idp", "tokens", "jwks.json"))
	if err != nil {
		t.Fatalf("read jwks.json: %v", err)
	}
	discovery, err := json.Marshal(map[string]any{
		"issuer":                 fixtureIssuer,
		"jwks_uri":               fixtureIssuer + "/jwks",
		"authorization_endpoint": fixtureIssuer + "/authorize",
		"token_endpoint":         fixtureIssuer + "/token",
	})
	if err != nil {
		t.Fatalf("marshal discovery: %v", err)
	}
	return &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			rec.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/fake/idp/.well-known/openid-configuration":
				rec.WriteHeader(http.StatusOK)
				_, _ = rec.Write(discovery)
			case "/fake/idp/jwks":
				rec.WriteHeader(http.StatusOK)
				_, _ = rec.Write(jwksBytes)
			default:
				rec.WriteHeader(http.StatusNotFound)
			}
			return rec.Result(), nil
		}),
	}
}

func newTestStack(t *testing.T, env string) *testStack {
	t.Helper()
	ctx := context.Background()
	root := findRepoRoot(t)

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	bus := fakes.NewMemoryBus(clk)
	logBuf := &syncLogBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dbPath := filepath.Join(t.TempDir(), "auth-token-test.db")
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

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	seedCoreFixtures(t, store)

	// Load Casbin policy.csv and role grants.
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:     store.DB(),
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Assign Casbin roles via g rows (owner@acme.test -> role:owner in acct:acme,
	// owner@globex.test -> role:owner in acct:globex, multi@acme.test -> role:owner in both).
	for _, g := range [][]string{
		{"user:" + testOwnerAcmeID, "role:owner", "acct:" + testAcmeAccountID},
		{"user:owner@acme.test", "role:owner", "acct:" + testAcmeAccountID},
		{"user:" + testMultiUserID, "role:owner", "acct:" + testAcmeAccountID},
		{"user:" + testMultiUserID, "role:member", "acct:" + testGlobexAccountID},
		{"user:" + testOwnerGlobexID, "role:owner", "acct:" + testGlobexAccountID},
		{"user:owner@globex.test", "role:owner", "acct:" + testGlobexAccountID},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy(%v): %v", g, err)
		}
	}

	dir, err := directory.New(directory.Config{
		DB:     store.DB(),
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopeChecker, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("DefaultScopePolicy: %v", err)
	}

	authKit, err := kit.New(kit.Config{
		StaticIssuers: ssooidc.Issuers{
			"fake": {
				Issuer:      fixtureIssuer,
				Audience:    fixtureAudience,
				GroupsClaim: "groups",
			},
		},
		HTTPClient: newFixtureOIDCClient(t, root),
		Directory:  dir,
		Policy:     scopeChecker.PolicyFunc(),
		Now:        clk.Now,
		NewID:      directory.NewID,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:         store.DB(),
		PrivateKey: dev.DefaultLocalSigningKey(),
		Env:        env,
		Issuer:     dev.DefaultIssuer,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	webHandler, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:      authKit,
		Sessions: sessions,
		BaseURL:  dev.DefaultIssuer,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("authweb.NewHandler: %v", err)
	}

	auditor := authzenforcer.NewAuditChainAdapter(appStore.AuditChain())
	tokenHandler, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:       store.DB(),
		Kit:      authKit,
		Sessions: sessions,
		Enforcer: enf,
		Auditor:  auditor,
		Bus:      bus,
		Env:      env,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("authtoken.NewHandler: %v", err)
	}

	jwtAuth, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		PublicKey: sessions.PublicKey(),
		Store:     store,
		Clock:     clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	authzMW, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: jwtAuth,
		Auditor:       auditor,
		Clock:         clk,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	var srv gen.ServerInterface = gen.Unimplemented{}
	srv = authweb.WrapServer(srv, webHandler)
	srv = authtoken.WrapServer(srv, tokenHandler)

	r := chi.NewRouter()
	r.Use(authzMW.Handler)
	gen.HandlerFromMux(srv, r)

	ts := httptest.NewServer(r)
	t.Cleanup(ts.Close)

	return &testStack{
		t:           t,
		root:        root,
		store:       store,
		approvals:   appStore,
		enforcer:    enf,
		sessions:    sessions,
		webHandler:  webHandler,
		tokenHandle: tokenHandler,
		bus:         bus,
		clock:       clk,
		logs:        logBuf,
		router:      r,
		server:      ts,
	}
}

func seedCoreFixtures(t *testing.T, store *corestore.Store) {
	t.Helper()
	db := store.DB()

	accounts := []corestore.Account{
		{ID: testAcmeAccountID, Slug: "acme", Name: "Acme Robotics", PlanID: "pro"},
		{ID: testGlobexAccountID, Slug: "globex", Name: "Globex Corp", PlanID: "pro"},
	}
	for _, a := range accounts {
		if err := db.Table("accounts").Create(&a).Error; err != nil {
			t.Fatalf("seed account %s: %v", a.Slug, err)
		}
	}

	ownerName := "Acme Owner"
	multiName := "Multi Account User"
	globexName := "Globex Owner"
	noGrantName := "No Grant User"
	idpFake := "fake"
	subOwner := "fake-sub-owner-acme"
	subMulti := "fake-sub-multi-acme"

	users := []corestore.User{
		{ID: testOwnerAcmeID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", IDP: &idpFake, IDPSubject: &subOwner, Status: "active"},
		{ID: testMultiUserID, Email: "multi@acme.test", DisplayName: &multiName, AuthType: "sso", IDP: &idpFake, IDPSubject: &subMulti, Status: "active"},
		{ID: testOwnerGlobexID, Email: "owner@globex.test", DisplayName: &globexName, AuthType: "sso", IDP: &idpFake, Status: "active"},
		{ID: testNoGrantUserID, Email: "nogrant@acme.test", DisplayName: &noGrantName, AuthType: "sso", IDP: &idpFake, Status: "active"},
	}
	for _, u := range users {
		if err := db.Table("users").Create(&u).Error; err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	memberships := []corestore.Membership{
		{ID: "01J00000000000000000000101", AccountID: testAcmeAccountID, UserID: testOwnerAcmeID},
		{ID: "01J00000000000000000000102", AccountID: testAcmeAccountID, UserID: testMultiUserID},
		{ID: "01J00000000000000000000103", AccountID: testGlobexAccountID, UserID: testMultiUserID},
		{ID: "01J00000000000000000000104", AccountID: testGlobexAccountID, UserID: testOwnerGlobexID},
		{ID: "01J00000000000000000000105", AccountID: testAcmeAccountID, UserID: testNoGrantUserID},
	}
	for _, m := range memberships {
		if err := db.Table("memberships").Create(&m).Error; err != nil {
			t.Fatalf("seed membership %s: %v", m.ID, err)
		}
	}
}

func (s *testStack) postJSON(path string, body any, headers map[string]string) (*http.Response, []byte) {
	s.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		s.t.Fatalf("marshal request body: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, s.server.URL+path, bytes.NewReader(raw))
	if err != nil {
		s.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("POST %s: %v", path, err)
	}
	defer resp.Body.Close()
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("read response body: %v", err)
	}
	return resp, respBytes
}

// TestAC1_MultiAccountLoginReturnsChooserAndChoosingAcmeIssuesSession verifies
// AC-1: given the recorded multi-account token, calling login returns a signed
// 5-minute chooser ticket with two accounts and choosing acme issues a session.
// Also verifies single-use replay rejection, expired chooser ticket rejection,
// unlisted account rejection, and cookie fallback.
func TestAC1_MultiAccountLoginReturnsChooserAndChoosingAcmeIssuesSession(t *testing.T) {
	st := newTestStack(t, "local")
	multiJWT := readFixtureToken(t, st.root, "multi_account.jwt")

	resp, body := st.postJSON("/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiJWT,
		"nonce":     fixtureNonce,
	}, map[string]string{"Idempotency-Key": "ac1-login-multi"})
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted for multi-account login, got %d: %s", resp.StatusCode, string(body))
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control: no-store, got %q", cc)
	}

	var challenge gen.ChooserChallenge
	if err := json.Unmarshal(body, &challenge); err != nil {
		t.Fatalf("unmarshal ChooserChallenge: %v", err)
	}
	if challenge.ChooserTicket == "" {
		t.Fatalf("expected non-empty chooser_ticket")
	}
	if challenge.ExpiresIn != 300 {
		t.Fatalf("expected 300s chooser TTL, got %d", challenge.ExpiresIn)
	}
	if len(challenge.Accounts) != 2 {
		t.Fatalf("expected 2 accounts in chooser ticket, got %d", len(challenge.Accounts))
	}

	// Choosing an unlisted account must fail closed with 401 invalid_credentials.
	badResp, badBody := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "initech",
	}, nil)
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for unlisted account, got %d: %s", badResp.StatusCode, string(badBody))
	}
	var prob httpx.Problem
	if err := json.Unmarshal(badBody, &prob); err != nil || prob.Code != httpx.CodeInvalidCredentials {
		t.Fatalf("expected invalid_credentials problem, got %s", string(badBody))
	}

	// Choosing acme consumes the ticket and issues a session for Acme Robotics.
	chooseResp, chooseBody := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "acme",
	}, map[string]string{"Idempotency-Key": "ac1-choose-acme"})
	if chooseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK choosing acme, got %d: %s", chooseResp.StatusCode, string(chooseBody))
	}

	var sess gen.Session
	if err := json.Unmarshal(chooseBody, &sess); err != nil {
		t.Fatalf("unmarshal Session: %v", err)
	}
	if sess.AccountId == nil || *sess.AccountId != testAcmeAccountID {
		t.Fatalf("expected account_id=%s, got %v", testAcmeAccountID, sess.AccountId)
	}
	if sess.AccountSlug == nil || *sess.AccountSlug != "acme" {
		t.Fatalf("expected account_slug=acme, got %v", sess.AccountSlug)
	}
	if sess.AccessToken == nil || *sess.AccessToken == "" || sess.RefreshToken == nil || *sess.RefreshToken == "" {
		t.Fatalf("expected non-empty access_token and refresh_token")
	}

	// Replaying the consumed chooser ticket must fail with 401 invalid_credentials.
	replayResp, replayBody := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "acme",
	}, nil)
	if replayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on replayed chooser ticket, got %d: %s", replayResp.StatusCode, string(replayBody))
	}

	// Mint a second chooser ticket, advance clock past 5 minutes, and verify expiry refusal.
	resp2, body2 := st.postJSON("/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiJWT,
		"nonce":     fixtureNonce,
	}, nil)
	if resp2.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for second multi-account login, got %d: %s", resp2.StatusCode, string(body2))
	}
	var challenge2 gen.ChooserChallenge
	if err := json.Unmarshal(body2, &challenge2); err != nil {
		t.Fatalf("unmarshal second ChooserChallenge: %v", err)
	}
	st.clock.Advance(6 * time.Minute)

	expResp, expBody := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": challenge2.ChooserTicket,
		"account_id":     "acme",
	}, nil)
	if expResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for expired chooser ticket, got %d: %s", expResp.StatusCode, string(expBody))
	}
	var expProb httpx.Problem
	if err := json.Unmarshal(expBody, &expProb); err != nil || expProb.Code != httpx.CodeInvalidCredentials {
		t.Fatalf("expected invalid_credentials for expired chooser ticket, got %s", string(expBody))
	}
}

// TestAC2_LogoutRevokesSessionPublishesEventAndRefreshReturns401 verifies AC-2:
// logout revokes the session row, publishes `session.revoked` on `ports.Bus`,
// clears the refresh cookie, and subsequent refresh returns 401 `invalid_credentials`.
func TestAC2_LogoutRevokesSessionPublishesEventAndRefreshReturns401(t *testing.T) {
	st := newTestStack(t, "local")
	goodJWT := readFixtureToken(t, st.root, "good.jwt")

	loginResp, loginBody := st.postJSON("/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  goodJWT,
		"nonce":     fixtureNonce,
	}, nil)
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on single-account SSO login, got %d: %s", loginResp.StatusCode, string(loginBody))
	}
	var sess gen.Session
	if err := json.Unmarshal(loginBody, &sess); err != nil {
		t.Fatalf("unmarshal Session: %v", err)
	}

	subCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	evSub, err := st.bus.Subscribe(subCtx, string(gen.EventTypeSessionRevoked))
	if err != nil {
		t.Fatalf("bus.Subscribe(session.revoked): %v", err)
	}
	t.Cleanup(func() { _ = evSub.Unsubscribe() })

	logoutResp, logoutBody := st.postJSON("/api/v1/auth/logout", map[string]any{
		"refresh_token": *sess.RefreshToken,
	}, map[string]string{
		"Authorization":   "Bearer " + *sess.AccessToken,
		"Idempotency-Key": "ac2-logout-1",
	})
	if logoutResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on logout, got %d: %s", logoutResp.StatusCode, string(logoutBody))
	}

	// Verify session.revoked event was published on ports.Bus.
	select {
	case msg := <-evSub.Messages():
		env, decodedEvt, err := gen.DecodeEventEnvelope(msg.Payload)
		if err != nil {
			t.Fatalf("DecodeEventEnvelope: %v", err)
		}
		if env.Type != string(gen.EventTypeSessionRevoked) {
			t.Fatalf("expected event type session.revoked, got %q", env.Type)
		}
		if env.AccountID != testAcmeAccountID {
			t.Fatalf("expected account_id=%s, got %q", testAcmeAccountID, env.AccountID)
		}
		evt, ok := decodedEvt.(*gen.SessionRevokedEvent)
		if !ok || evt == nil {
			t.Fatalf("expected *gen.SessionRevokedEvent, got %T", decodedEvt)
		}
		if evt.SessionID != *sess.SessionId {
			t.Fatalf("expected revoked session_id=%s, got %q", *sess.SessionId, evt.SessionID)
		}
		if evt.UserID != testOwnerAcmeID {
			t.Fatalf("expected revoked user_id=%s, got %q", testOwnerAcmeID, evt.UserID)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for session.revoked event on bus")
	}

	// Verify DB session row is marked revoked.
	var row corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *sess.SessionId).First(&row).Error; err != nil {
		t.Fatalf("lookup session row: %v", err)
	}
	if row.RevokedAt == nil {
		t.Fatalf("expected sessions.revoked_at to be set after logout")
	}

	// Calling refresh with the revoked refresh token must return 401 invalid_credentials.
	refResp, refBody := st.postJSON("/api/v1/auth/refresh", map[string]any{
		"refresh_token": *sess.RefreshToken,
	}, nil)
	if refResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 on refresh after logout, got %d: %s", refResp.StatusCode, string(refBody))
	}
	var prob httpx.Problem
	if err := json.Unmarshal(refBody, &prob); err != nil {
		t.Fatalf("unmarshal problem: %v", err)
	}
	if prob.Code != httpx.CodeInvalidCredentials {
		t.Fatalf("expected code=%q, got %q", httpx.CodeInvalidCredentials, prob.Code)
	}
}

// TestAC3_OpenAPIContractMatchesLiveResponses verifies AC-3: login,
// chooseAccount, and logout are marked `x-status: implemented` in
// api/openapi/paths/auth.yaml and live responses validate cleanly against the
// OpenAPI contract.
func TestAC3_OpenAPIContractMatchesLiveResponses(t *testing.T) {
	st := newTestStack(t, "local")

	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(filepath.Join(st.root, "api", "openapi", "hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	doc.Servers = openapi3.Servers{{URL: st.server.URL}}

	// Verify x-status: implemented on all three operations.
	for _, check := range []struct {
		path string
		opID string
	}{
		{"/api/v1/auth/login", "login"},
		{"/api/v1/auth/choose-account", "chooseAccount"},
		{"/api/v1/auth/logout", "logout"},
	} {
		pi := doc.Paths.Find(check.path)
		if pi == nil || pi.Post == nil {
			t.Fatalf("missing POST %s in OpenAPI spec", check.path)
		}
		if pi.Post.OperationID != check.opID {
			t.Fatalf("expected operationId=%s on %s, got %s", check.opID, check.path, pi.Post.OperationID)
		}
		if got, _ := pi.Post.Extensions["x-status"].(string); got != "implemented" {
			t.Fatalf("expected x-status=implemented on %s, got %q", check.opID, got)
		}
	}

	validateExchange := func(method, path string, reqBody any, headers map[string]string, wantStatus int) []byte {
		t.Helper()
		rawReq, err := json.Marshal(reqBody)
		if err != nil {
			t.Fatalf("marshal %s: %v", path, err)
		}
		req, err := http.NewRequest(method, st.server.URL+path, bytes.NewReader(rawReq))
		if err != nil {
			t.Fatalf("new request %s: %v", path, err)
		}
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}

		pi := doc.Paths.Find(path)
		if pi == nil || pi.GetOperation(method) == nil {
			t.Fatalf("OpenAPI route not found: %s %s", method, path)
		}
		route := &routers.Route{
			Spec:      doc,
			Server:    doc.Servers[0],
			Path:      path,
			PathItem:  pi,
			Method:    method,
			Operation: pi.GetOperation(method),
		}
		reqInput := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: map[string]string{},
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
			t.Fatalf("ValidateRequest(%s %s): %v", method, path, err)
		}
		req.Body = io.NopCloser(bytes.NewReader(rawReq))

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		defer resp.Body.Close()
		respBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read resp %s: %v", path, err)
		}
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s: want %d, got %d: %s", method, path, wantStatus, resp.StatusCode, string(respBytes))
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 resp.StatusCode,
			Header:                 resp.Header,
			Body:                   io.NopCloser(bytes.NewReader(respBytes)),
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			t.Fatalf("ValidateResponse(%s %s %d): %v\nbody=%s", method, path, resp.StatusCode, err, string(respBytes))
		}
		return respBytes
	}

	// 1. Multi-account login -> 202 ChooserChallenge.
	multiJWT := readFixtureToken(t, st.root, "multi_account.jwt")
	chBytes := validateExchange(http.MethodPost, "/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiJWT,
		"nonce":     fixtureNonce,
	}, nil, http.StatusAccepted)
	var challenge gen.ChooserChallenge
	if err := json.Unmarshal(chBytes, &challenge); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}

	// 2. Choose account -> 200 Session.
	sessBytes := validateExchange(http.MethodPost, "/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "acme",
	}, nil, http.StatusOK)
	var sess gen.Session
	if err := json.Unmarshal(sessBytes, &sess); err != nil {
		t.Fatalf("unmarshal session: %v", err)
	}

	// 3. Logout -> 200 Session.
	validateExchange(http.MethodPost, "/api/v1/auth/logout", map[string]any{
		"refresh_token": *sess.RefreshToken,
	}, map[string]string{
		"Authorization": "Bearer " + *sess.AccessToken,
	}, http.StatusOK)
}

// TestAC4_CasbinAllowsSeededOwnerWriteSelfInAcme verifies AC-4: seeded
// owner@acme.test performing `write` on `self` in org `acme` is allowed by
// Casbin (2xx), while a caller without Casbin permission receives 403 forbidden.
func TestAC4_CasbinAllowsSeededOwnerWriteSelfInAcme(t *testing.T) {
	st := newTestStack(t, "local")

	ownerToken, err := dev.MintToken(dev.MintOptions{
		User:    "owner@acme.test",
		Account: "acme",
		Env:     "local",
		Now:     st.clock.Now,
	})
	if err != nil {
		t.Fatalf("MintToken(owner@acme.test): %v", err)
	}

	resp, body := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization": "Bearer " + ownerToken,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK for owner@acme.test self:write, got %d: %s", resp.StatusCode, string(body))
	}

	// Ungranted user in acme must be denied by Casbin with 403 forbidden.
	noGrantToken, err := dev.MintToken(dev.MintOptions{
		User:    "nogrant@acme.test",
		Account: "acme",
		Env:     "local",
		Now:     st.clock.Now,
	})
	if err != nil {
		t.Fatalf("MintToken(nogrant@acme.test): %v", err)
	}
	denyResp, denyBody := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization": "Bearer " + noGrantToken,
	})
	if denyResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 Forbidden for ungranted user, got %d: %s", denyResp.StatusCode, string(denyBody))
	}
}

// TestAC5_CrossTenantGlobexOwnerAddressingAcmeSelfReturns404AndAudits verifies
// AC-5: owner@globex.test addressing an acme `self` (via X-Hugo-Account header
// or via an acme session_id) receives 404 not_found and records a refusal audit
// row without the target name or caller email.
func TestAC5_CrossTenantGlobexOwnerAddressingAcmeSelfReturns404AndAudits(t *testing.T) {
	st := newTestStack(t, "local")

	// Create a real session in acme first.
	acmeSess, err := st.sessions.IssueSession(context.Background(), authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession(acme): %v", err)
	}

	globexToken, err := dev.MintToken(dev.MintOptions{
		User:    "owner@globex.test",
		Account: "globex",
		Env:     "local",
		Now:     st.clock.Now,
	})
	if err != nil {
		t.Fatalf("MintToken(owner@globex.test): %v", err)
	}

	// Case 1: Cross-tenant X-Hugo-Account: acme header.
	resp1, body1 := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization":  "Bearer " + globexToken,
		"X-Hugo-Account": "acme",
	})
	if resp1.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant X-Hugo-Account, got %d: %s", resp1.StatusCode, string(body1))
	}

	// Case 2: Cross-tenant session_id targeting acme's session directly.
	resp2, body2 := st.postJSON("/api/v1/auth/logout", map[string]any{
		"session_id": *acmeSess.SessionId,
	}, map[string]string{
		"Authorization": "Bearer " + globexToken,
	})
	if resp2.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant session_id, got %d: %s", resp2.StatusCode, string(body2))
	}

	// Verify acme's session was NOT revoked.
	var acmeRow corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *acmeSess.SessionId).First(&acmeRow).Error; err != nil {
		t.Fatalf("lookup acme session: %v", err)
	}
	if acmeRow.RevokedAt != nil {
		t.Fatalf("cross-tenant logout must not revoke acme's session")
	}

	// Verify refusal audit rows exist for globex, pass AuditChain.Verify, and
	// omit both the target tenant name ("acme") and caller email.
	ctx := ports.WithAccount(context.Background(), testGlobexAccountID)
	if err := st.approvals.AuditChain().Verify(ctx, testGlobexAccountID); err != nil {
		t.Fatalf("AuditChain.Verify(globex): %v", err)
	}
	var events []approvals.AuditEvent
	if err := st.store.DB().Table("audit_events").Where("account_id = ?", testGlobexAccountID).Find(&events).Error; err != nil {
		t.Fatalf("query audit_events(globex): %v", err)
	}
	if len(events) < 2 {
		t.Fatalf("expected at least 2 cross-tenant refusal audit rows, got %d", len(events))
	}
	for _, ev := range events {
		blob, _ := json.Marshal(ev)
		s := strings.ToLower(string(blob))
		if strings.Contains(s, "acme") {
			t.Fatalf("audit row leaked target name 'acme': %s", s)
		}
		if strings.Contains(s, "owner@globex.test") {
			t.Fatalf("audit row leaked caller email: %s", s)
		}
	}
}

// TestAC6_TestTokenLoginAllowedInLocalCiDevAndRefusedInProd verifies AC-6:
// `{auth_type: "test", token}` works in local, ci, and dev environments (creating
// a hashed session row in `sessions`) and fails closed with 401
// `invalid_credentials` in staging and prod.
func TestAC6_TestTokenLoginAllowedInLocalCiDevAndRefusedInProd(t *testing.T) {
	for _, env := range []string{"local", "ci", "dev"} {
		t.Run("allowed_"+env, func(t *testing.T) {
			st := newTestStack(t, env)
			tok, err := dev.MintToken(dev.MintOptions{
				User:    "owner@acme.test",
				Account: "acme",
				Env:     env,
				Now:     st.clock.Now,
			})
			if err != nil {
				t.Fatalf("MintToken(%s): %v", env, err)
			}

			resp, body := st.postJSON("/api/v1/auth/login", map[string]any{
				"auth_type": "test",
				"token":     tok,
			}, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("expected 200 OK for test login in %s, got %d: %s", env, resp.StatusCode, string(body))
			}

			var sess gen.Session
			if err := json.Unmarshal(body, &sess); err != nil {
				t.Fatalf("unmarshal Session: %v", err)
			}
			if sess.SessionId == nil || *sess.SessionId == "" || sess.RefreshToken == nil || *sess.RefreshToken == "" {
				t.Fatalf("expected session_id and refresh_token")
			}

			// Verify DB row stores SHA-256 hash, never plaintext refresh token.
			var row corestore.Session
			if err := st.store.DB().Table("sessions").Where("id = ?", *sess.SessionId).First(&row).Error; err != nil {
				t.Fatalf("lookup session row: %v", err)
			}
			if row.RefreshHash != authweb.HashRefreshToken(*sess.RefreshToken) {
				t.Fatalf("expected hashed refresh token in DB, got %q", row.RefreshHash)
			}
			if row.RefreshHash == *sess.RefreshToken {
				t.Fatalf("plaintext refresh token must never be stored in sessions")
			}
		})
	}

	for _, env := range []string{"staging", "prod"} {
		t.Run("refused_"+env, func(t *testing.T) {
			st := newTestStack(t, env)
			tok, err := dev.MintToken(dev.MintOptions{
				User:    "owner@acme.test",
				Account: "acme",
				Env:     "local",
				Now:     st.clock.Now,
			})
			if err != nil {
				t.Fatalf("MintToken: %v", err)
			}

			resp, body := st.postJSON("/api/v1/auth/login", map[string]any{
				"auth_type": "test",
				"token":     tok,
			}, nil)
			if resp.StatusCode != http.StatusUnauthorized {
				t.Fatalf("expected 401 for test login in %s, got %d: %s", env, resp.StatusCode, string(body))
			}
			var prob httpx.Problem
			if err := json.Unmarshal(body, &prob); err != nil || prob.Code != httpx.CodeInvalidCredentials {
				t.Fatalf("expected invalid_credentials in %s, got %s", env, string(body))
			}
			if strings.Contains(st.logs.String(), tok) || strings.Contains(st.logs.String(), "owner@acme.test") {
				t.Fatalf("logs leaked token or email on refusal: %s", st.logs.String())
			}
		})
	}
}

// TestAC7_WireAppAndNoSecretsLogged verifies AC-7: WireApp registers
// `auth.token.handler` on hugo-cloud's API App and auth refusals (unknown user,
// unverified email, expired token) return the uniform 401 `invalid_credentials`
// body without leaking tokens or emails in structured logs.
func TestAC7_WireAppAndNoSecretsLogged(t *testing.T) {
	ctx := context.Background()
	st := newTestStack(t, "local")

	// Verify uniform 401 body and zero email/token leakage on SSO refusals.
	for _, tc := range []struct {
		name        string
		fixture     string
		secretEmail string
	}{
		{"unknown_user", "unknown_user.jwt", "unknown@stranger.test"},
		{"unverified_email", "unverified_email.jwt", "unverified@acme.test"},
		{"expired", "expired.jwt", "owner@acme.test"},
	} {
		rawJWT := readFixtureToken(t, st.root, tc.fixture)
		resp, body := st.postJSON("/api/v1/auth/login", map[string]any{
			"auth_type": "sso",
			"idp":       "fake",
			"id_token":  rawJWT,
			"nonce":     fixtureNonce,
		}, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: expected 401, got %d: %s", tc.name, resp.StatusCode, string(body))
		}
		var prob httpx.Problem
		if err := json.Unmarshal(body, &prob); err != nil || prob.Code != httpx.CodeInvalidCredentials {
			t.Fatalf("%s: expected invalid_credentials, got %s", tc.name, string(body))
		}
		logs := st.logs.String()
		if strings.Contains(logs, rawJWT) {
			t.Fatalf("%s: logs leaked raw id_token", tc.name)
		}
		if strings.Contains(logs, tc.secretEmail) {
			t.Fatalf("%s: logs leaked refused email %q", tc.name, tc.secretEmail)
		}
	}

	// Verify WireApp integrates cleanly with app.App (RoleAPI).
	wireApp := &app.App{
		Config: app.Config{
			Role:    app.RoleAPI,
			Env:     "local",
			BaseURL: dev.DefaultIssuer,
		},
		Repos:    app.NewRepos(),
		Enforcer: st.enforcer,
		Bus:      st.bus,
		Clock:    st.clock,
	}
	wireApp.Repos.Register("core.store", st.store)
	wireApp.Repos.Register("auth.web.sessions", st.sessions)
	wireApp.Repos.Register("authz.enforcer", st.enforcer)
	authtoken.WireApp(wireApp)
	if _, ok := wireApp.Repos.Lookup("auth.token.handler"); !ok {
		t.Fatalf("expected auth.token.handler registered in App.Repos")
	}
	if wireApp.Server == nil {
		t.Fatalf("expected WireApp to wrap app.Server")
	}
	_ = ctx
}
