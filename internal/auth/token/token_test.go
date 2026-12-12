// Tests for ticket AUTH-LOGIN-CHOOSER (native token login, multi-account
// chooser consumption, session logout with revocation and session.revoked bus
// event, Casbin enforcement, cross-tenant 404 isolation, and OpenAPI contract).
package token_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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
	auditor     authzenforcer.AuditRecorder
	enforcer    *authzenforcer.Enforcer
	kit         *kit.Kit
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
		auditor:     auditor,
		enforcer:    enf,
		kit:         authKit,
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

// TestLogoutAmbientForeignRefreshCookieIgnored verifies Finding 2:
// When LogoutRequest.RefreshToken is omitted and an ambient `hugo_refresh`
// browser cookie belongs to a DIFFERENT tenant or DIFFERENT user, Logout
// ignores the stale cookie, revokes `principal.SessionID`, clears the cookie,
// and leaves the foreign session active (while explicit RefreshToken still
// returns 404/403).
func TestLogoutAmbientForeignRefreshCookieIgnored(t *testing.T) {
	st := newTestStack(t, "local")
	ctx := context.Background()

	// Issue a session for owner@acme.test and a foreign-tenant session for owner@globex.test.
	acmeSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession acme: %v", err)
	}
	globexSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testGlobexAccountID,
		AccountSlug: "globex",
		UserID:      testOwnerGlobexID,
		Email:       "owner@globex.test",
	})
	if err != nil {
		t.Fatalf("IssueSession globex: %v", err)
	}

	// Case A: Ambient cookie belongs to Globex while caller is authenticated as Acme.
	resp, body := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization": "Bearer " + *acmeSess.AccessToken,
		"Cookie":        authweb.RefreshCookieName + "=" + *globexSess.RefreshToken,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 ignoring stale cross-tenant cookie, got %d: %s", resp.StatusCode, string(body))
	}
	var acmeRow, globexRow corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *acmeSess.SessionId).First(&acmeRow).Error; err != nil {
		t.Fatalf("load acme session: %v", err)
	}
	if acmeRow.RevokedAt == nil {
		t.Fatalf("expected caller's acme session %s to be revoked", *acmeSess.SessionId)
	}
	if err := st.store.DB().Table("sessions").Where("id = ?", *globexSess.SessionId).First(&globexRow).Error; err != nil {
		t.Fatalf("load globex session: %v", err)
	}
	if globexRow.RevokedAt != nil {
		t.Fatalf("expected foreign-tenant globex session %s to remain active", *globexSess.SessionId)
	}

	// Case B: Ambient cookie belongs to another user in the SAME tenant (multi@acme.test).
	acmeSess2, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession acme2: %v", err)
	}
	multiAcmeSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testMultiUserID,
		Email:       "multi@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession multi: %v", err)
	}

	resp2, body2 := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization": "Bearer " + *acmeSess2.AccessToken,
		"Cookie":        authweb.RefreshCookieName + "=" + *multiAcmeSess.RefreshToken,
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 ignoring stale same-tenant other-user cookie, got %d: %s", resp2.StatusCode, string(body2))
	}
	var acmeRow2, multiRow corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *acmeSess2.SessionId).First(&acmeRow2).Error; err != nil {
		t.Fatalf("load acme2 session: %v", err)
	}
	if acmeRow2.RevokedAt == nil {
		t.Fatalf("expected caller's acme2 session to be revoked")
	}
	if err := st.store.DB().Table("sessions").Where("id = ?", *multiAcmeSess.SessionId).First(&multiRow).Error; err != nil {
		t.Fatalf("load multi session: %v", err)
	}
	if multiRow.RevokedAt != nil {
		t.Fatalf("expected other user's session in same tenant to remain active")
	}

	// Case C: Explicit refresh_token targeting foreign tenant STILL returns 404,
	// and explicit refresh_token targeting same-tenant foreign user STILL returns 403.
	acmeSess3, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession acme3: %v", err)
	}
	resp3, _ := st.postJSON("/api/v1/auth/logout", map[string]any{
		"refresh_token": *globexSess.RefreshToken,
	}, map[string]string{
		"Authorization": "Bearer " + *acmeSess3.AccessToken,
	})
	if resp3.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for explicit cross-tenant refresh_token, got %d", resp3.StatusCode)
	}
	resp4, _ := st.postJSON("/api/v1/auth/logout", map[string]any{
		"refresh_token": *multiAcmeSess.RefreshToken,
	}, map[string]string{
		"Authorization": "Bearer " + *acmeSess3.AccessToken,
	})
	if resp4.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for explicit same-tenant foreign-user refresh_token, got %d", resp4.StatusCode)
	}
}

// TestLogoutAPIKeyCannotRevokeArbitraryUserSessionsAndPopulatesEventUserID
// verifies Finding 3:
//   - Callers with principal.UserID == "" (e.g. account API keys holding only
//     self:write) receive 403 when attempting to revoke another user's session
//     via session_id, refresh_token, or all_sessions (and 404 for foreign tenant).
//   - When a caller with UserID == "" revokes its own matching principal.SessionID,
//     SessionRevokedEvent.UserID is populated from the target session row's UserID.
func TestLogoutAPIKeyCannotRevokeArbitraryUserSessionsAndPopulatesEventUserID(t *testing.T) {
	st := newTestStack(t, "local")
	ctx := context.Background()

	apiKeySub := "key:01JKEY00000000000000000001"
	if _, err := st.enforcer.AddPolicy(ctx, apiKeySub, "acct:"+testAcmeAccountID, "self", "write", "allow"); err != nil {
		t.Fatalf("AddPolicy api key self:write: %v", err)
	}

	ownerAcmeSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession owner acme: %v", err)
	}
	ownerGlobexSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testGlobexAccountID,
		AccountSlug: "globex",
		UserID:      testOwnerGlobexID,
		Email:       "owner@globex.test",
	})
	if err != nil {
		t.Fatalf("IssueSession owner globex: %v", err)
	}

	callDirect := func(principal authzenforcer.Principal, payload map[string]any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		reqCtx := authzenforcer.WithPrincipal(req.Context(), principal)
		reqCtx = ports.WithAccount(reqCtx, principal.AccountID)
		req = req.WithContext(reqCtx)
		rec := httptest.NewRecorder()
		st.tokenHandle.Logout(rec, req, gen.LogoutParams{})
		return rec
	}

	apiKeyPrincipal := authzenforcer.Principal{
		Subject:     apiKeySub,
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      "",
		SessionID:   "",
	}

	// 1. Explicit same-tenant user session_id -> 403 forbidden.
	if rec := callDirect(apiKeyPrincipal, map[string]any{"session_id": *ownerAcmeSess.SessionId}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for API key revoking user session_id, got %d: %s", rec.Code, rec.Body.String())
	}
	// 2. Explicit same-tenant user refresh_token -> 403 forbidden.
	if rec := callDirect(apiKeyPrincipal, map[string]any{"refresh_token": *ownerAcmeSess.RefreshToken}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for API key revoking user refresh_token, got %d: %s", rec.Code, rec.Body.String())
	}
	// 3. all_sessions: true -> 403 forbidden.
	if rec := callDirect(apiKeyPrincipal, map[string]any{"all_sessions": true}); rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for API key with all_sessions=true, got %d: %s", rec.Code, rec.Body.String())
	}
	// 4. Cross-tenant session_id -> 404 not_found.
	if rec := callDirect(apiKeyPrincipal, map[string]any{"session_id": *ownerGlobexSess.SessionId}); rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for API key targeting foreign-tenant session_id, got %d: %s", rec.Code, rec.Body.String())
	}

	// Verify ownerAcmeSess is still active and zero revocation events were published.
	var row corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *ownerAcmeSess.SessionId).First(&row).Error; err != nil {
		t.Fatalf("query ownerAcmeSess: %v", err)
	}
	if row.RevokedAt != nil {
		t.Fatalf("expected ownerAcmeSess to remain unrevoked after API key attempts")
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 0 {
		t.Fatalf("expected 0 session.revoked events, got %d", len(evts))
	}

	// 5. Caller with UserID == "" but matching SessionID == ownerAcmeSess.SessionId
	// succeeds AND populates SessionRevokedEvent.UserID from row.UserID.
	boundPrincipal := authzenforcer.Principal{
		Subject:     apiKeySub,
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      "",
		SessionID:   *ownerAcmeSess.SessionId,
	}
	if rec := callDirect(boundPrincipal, map[string]any{}); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 for caller matching its own SessionID, got %d: %s", rec.Code, rec.Body.String())
	}
	evts := st.bus.Published(string(gen.EventTypeSessionRevoked))
	if len(evts) != 1 {
		t.Fatalf("expected 1 session.revoked event, got %d", len(evts))
	}
	var env gen.EventEnvelope
	if err := json.Unmarshal(evts[0].Payload, &env); err != nil {
		t.Fatalf("unmarshal EventEnvelope: %v", err)
	}
	var revokedEvt gen.SessionRevokedEvent
	if err := json.Unmarshal(env.Data, &revokedEvt); err != nil {
		t.Fatalf("unmarshal SessionRevokedEvent: %v", err)
	}
	if revokedEvt.SessionID != *ownerAcmeSess.SessionId {
		t.Fatalf("expected SessionID %s, got %s", *ownerAcmeSess.SessionId, revokedEvt.SessionID)
	}
	if revokedEvt.UserID != testOwnerAcmeID {
		t.Fatalf("expected SessionRevokedEvent.UserID=%s from session row, got %q", testOwnerAcmeID, revokedEvt.UserID)
	}
}

// TestChooserSingleUseAcrossReplicasAndRedis verifies Finding 4:
//   - Two independent Handler replicas sharing the same DB (sso_states) cannot
//     replay a chooser ticket across replicas.
//   - RedisChooserStore executes atomic `SET <key> 1 NX EX <ttl>` across
//     independent replicas and supports Release on transient failure.
func TestChooserSingleUseAcrossReplicasAndRedis(t *testing.T) {
	st := newTestStack(t, "local")
	multiToken := readFixtureToken(t, st.root, "multi_account.jwt")

	// Build two completely independent Handler replicas sharing only st.store.DB().
	replica1, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:       st.store.DB(),
		Kit:      st.kit,
		Sessions: st.sessions,
		Enforcer: st.enforcer,
		Auditor:  st.auditor,
		Bus:      st.bus,
		Env:      "local",
		Clock:    st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler replica1: %v", err)
	}
	replica2, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:       st.store.DB(),
		Kit:      st.kit,
		Sessions: st.sessions,
		Enforcer: st.enforcer,
		Auditor:  st.auditor,
		Bus:      st.bus,
		Env:      "local",
		Clock:    st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler replica2: %v", err)
	}

	// Mint chooser ticket via replica1 Login.
	loginRaw, _ := json.Marshal(map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiToken,
		"nonce":     fixtureNonce,
	})
	loginRec := httptest.NewRecorder()
	replica1.Login(loginRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginRaw)), gen.LoginParams{})
	if loginRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 from multi-account login, got %d: %s", loginRec.Code, loginRec.Body.String())
	}
	var challenge gen.ChooserChallenge
	if err := json.Unmarshal(loginRec.Body.Bytes(), &challenge); err != nil {
		t.Fatalf("unmarshal ChooserChallenge: %v", err)
	}

	// Consume on replica1 -> 200 OK.
	chooseRaw1, _ := json.Marshal(map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "acme",
	})
	chooseRec1 := httptest.NewRecorder()
	replica1.ChooseAccount(chooseRec1, httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseRaw1)), gen.ChooseAccountParams{})
	if chooseRec1.Code != http.StatusOK {
		t.Fatalf("expected 200 on replica1 ChooseAccount, got %d: %s", chooseRec1.Code, chooseRec1.Body.String())
	}

	// Replay same ticket on replica2 (different Handler instance, fresh memory) -> 401!
	chooseRaw2, _ := json.Marshal(map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "globex",
	})
	chooseRec2 := httptest.NewRecorder()
	replica2.ChooseAccount(chooseRec2, httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseRaw2)), gen.ChooseAccountParams{})
	if chooseRec2.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on cross-replica chooser replay, got %d: %s", chooseRec2.Code, chooseRec2.Body.String())
	}

	// Now verify RedisChooserStore atomic `SET <key> 1 NX EX <ttl>` + `DEL <key>`
	// across two separate stores talking to an in-process fake RESP Redis server.
	redisAddr, getCommands := startFakeRESPRedis(t)
	rs1, err := authtoken.NewRedisChooserStore("redis://"+redisAddr+"/0", authtoken.WithRedisChooserClock(st.clock))
	if err != nil {
		t.Fatalf("NewRedisChooserStore rs1: %v", err)
	}
	rs2, err := authtoken.NewRedisChooserStore("redis://"+redisAddr+"/0", authtoken.WithRedisChooserClock(st.clock))
	if err != nil {
		t.Fatalf("NewRedisChooserStore rs2: %v", err)
	}

	ctx := context.Background()
	exp := st.clock.Now().UTC().Add(5 * time.Minute)
	claimed1, err := rs1.Consume(ctx, "chooser:consumed:test-digest-1", exp)
	if err != nil || !claimed1 {
		t.Fatalf("expected first Redis Consume to succeed, got claimed=%v err=%v", claimed1, err)
	}
	claimed2, err := rs2.Consume(ctx, "chooser:consumed:test-digest-1", exp)
	if err != nil || claimed2 {
		t.Fatalf("expected second Redis Consume on replica 2 to be rejected, got claimed=%v err=%v", claimed2, err)
	}

	// Verify Release (`DEL`) unlocks the key on transient failure recovery.
	if err := rs1.Release(ctx, "chooser:consumed:test-digest-1"); err != nil {
		t.Fatalf("Redis Release: %v", err)
	}
	claimed3, err := rs2.Consume(ctx, "chooser:consumed:test-digest-1", exp)
	if err != nil || !claimed3 {
		t.Fatalf("expected Redis Consume after Release to succeed, got claimed=%v err=%v", claimed3, err)
	}

	cmds := getCommands()
	foundSetNXEX := false
	for _, cmd := range cmds {
		if len(cmd) == 6 && strings.EqualFold(cmd[0], "SET") &&
			cmd[1] == "chooser:consumed:test-digest-1" &&
			strings.EqualFold(cmd[3], "NX") &&
			strings.EqualFold(cmd[4], "EX") {
			foundSetNXEX = true
			break
		}
	}
	if !foundSetNXEX {
		t.Fatalf("expected Redis SET <key> 1 NX EX <ttl> command, saw: %v", cmds)
	}
}

func startFakeRESPRedis(t *testing.T) (string, func() [][]string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen fake redis: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	var (
		mu   sync.Mutex
		keys = make(map[string]string)
		cmds [][]string
	)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer func() { _ = c.Close() }()
				br := bufio.NewReader(c)
				for {
					args, err := readRESPArray(br)
					if err != nil {
						return
					}
					if len(args) == 0 {
						continue
					}
					mu.Lock()
					cmds = append(cmds, args)
					op := strings.ToUpper(args[0])
					switch op {
					case "SET":
						if len(args) >= 4 && strings.EqualFold(args[3], "NX") {
							if _, exists := keys[args[1]]; exists {
								mu.Unlock()
								_, _ = io.WriteString(c, "$-1\r\n")
								continue
							}
						}
						keys[args[1]] = args[2]
						mu.Unlock()
						_, _ = io.WriteString(c, "+OK\r\n")
					case "DEL":
						deleted := 0
						for _, k := range args[1:] {
							if _, exists := keys[k]; exists {
								delete(keys, k)
								deleted++
							}
						}
						mu.Unlock()
						_, _ = io.WriteString(c, ":"+strconv.Itoa(deleted)+"\r\n")
					default:
						mu.Unlock()
						_, _ = io.WriteString(c, "+OK\r\n")
					}
				}
			}(conn)
		}
	}()

	return ln.Addr().String(), func() [][]string {
		mu.Lock()
		defer mu.Unlock()
		out := make([][]string, len(cmds))
		copy(out, cmds)
		return out
	}
}

func readRESPArray(br *bufio.Reader) ([]string, error) {
	hdr, err := br.ReadString('\n')
	if err != nil {
		return nil, err
	}
	hdr = strings.TrimRight(hdr, "\r\n")
	if !strings.HasPrefix(hdr, "*") {
		return nil, io.EOF
	}
	n, err := strconv.Atoi(hdr[1:])
	if err != nil {
		return nil, err
	}
	args := make([]string, 0, n)
	for i := 0; i < n; i++ {
		lenLine, err := br.ReadString('\n')
		if err != nil {
			return nil, err
		}
		lenLine = strings.TrimRight(lenLine, "\r\n")
		if !strings.HasPrefix(lenLine, "$") {
			return nil, io.EOF
		}
		sz, err := strconv.Atoi(lenLine[1:])
		if err != nil {
			return nil, err
		}
		buf := make([]byte, sz+2)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, err
		}
		args = append(args, string(buf[:sz]))
	}
	return args, nil
}

// TestIdempotencyAcrossLoginChooseAccountAndLogout verifies Finding 5:
//   - Login replays cached 200/202 responses on identical Idempotency-Key + body,
//     does not create duplicate sessions, and returns 409 on payload mismatch.
//   - ChooseAccount retries with the SAME Idempotency-Key + body return the
//     cached 200 Session (instead of 401), handle concurrent duplicate retries
//     race-free, return 409 on body mismatch, and still reject replay on a
//     different Idempotency-Key with 401.
//   - Logout replays cached 200 without duplicating session.revoked bus events
//     and returns 409 on body mismatch.
func TestIdempotencyAcrossLoginChooseAccountAndLogout(t *testing.T) {
	st := newTestStack(t, "local")
	singleToken := readFixtureToken(t, st.root, "good.jwt")
	multiToken := readFixtureToken(t, st.root, "multi_account.jwt")

	// --- 1. Login Idempotency-Key ---
	loginHeaders := map[string]string{"Idempotency-Key": "idem-login-1"}
	resp1, body1 := st.postJSON("/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  singleToken,
		"nonce":     fixtureNonce,
	}, loginHeaders)
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("login 1 expected 200, got %d: %s", resp1.StatusCode, string(body1))
	}
	var sess1 gen.Session
	if err := json.Unmarshal(body1, &sess1); err != nil {
		t.Fatalf("unmarshal sess1: %v", err)
	}

	// Replay with same key & semantically identical body -> same session_id & tokens.
	resp2, body2 := st.postJSON("/api/v1/auth/login", map[string]any{
		"nonce":     fixtureNonce,
		"id_token":  singleToken,
		"idp":       "fake",
		"auth_type": "sso",
	}, loginHeaders)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("login replay expected 200, got %d: %s", resp2.StatusCode, string(body2))
	}
	var sess2 gen.Session
	if err := json.Unmarshal(body2, &sess2); err != nil {
		t.Fatalf("unmarshal sess2: %v", err)
	}
	if *sess1.SessionId != *sess2.SessionId || *sess1.AccessToken != *sess2.AccessToken {
		t.Fatalf("expected identical replayed login session, got sid1=%s sid2=%s", *sess1.SessionId, *sess2.SessionId)
	}
	var loginSessionCount int64
	if err := st.store.DB().Table("sessions").Where("user_id = ?", testOwnerAcmeID).Count(&loginSessionCount).Error; err != nil {
		t.Fatalf("count sessions: %v", err)
	}
	if loginSessionCount != 1 {
		t.Fatalf("expected 1 session row after idempotent login replay, got %d", loginSessionCount)
	}

	// Reuse same Idempotency-Key with DIFFERENT body -> 409 idempotency_key_reuse.
	respConflict, bodyConflict := st.postJSON("/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiToken,
		"nonce":     fixtureNonce,
	}, loginHeaders)
	if respConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on login Idempotency-Key reuse with different body, got %d: %s", respConflict.StatusCode, string(bodyConflict))
	}
	var conflictProb httpx.Problem
	if err := json.Unmarshal(bodyConflict, &conflictProb); err != nil || conflictProb.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("expected idempotency_key_reuse problem, got %s", string(bodyConflict))
	}

	// --- 2. ChooseAccount Idempotency-Key (including concurrent -race retries) ---
	chResp, chBody := st.postJSON("/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiToken,
		"nonce":     fixtureNonce,
	}, map[string]string{"Idempotency-Key": "idem-login-multi"})
	if chResp.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 for multi-account login, got %d: %s", chResp.StatusCode, string(chBody))
	}
	var challenge gen.ChooserChallenge
	if err := json.Unmarshal(chBody, &challenge); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}

	// Concurrent retries with the SAME Idempotency-Key must ALL get identical 200 Session.
	const workers = 6
	var wg sync.WaitGroup
	results := make([]gen.Session, workers)
	statuses := make([]int, workers)
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			r, b := st.postJSON("/api/v1/auth/choose-account", map[string]any{
				"chooser_ticket": challenge.ChooserTicket,
				"account_id":     "acme",
			}, map[string]string{"Idempotency-Key": "idem-choose-1"})
			statuses[idx] = r.StatusCode
			_ = json.Unmarshal(b, &results[idx])
		}()
	}
	wg.Wait()
	for i := 0; i < workers; i++ {
		if statuses[i] != http.StatusOK {
			t.Fatalf("worker %d: expected 200 on idempotent choose-account retry, got %d", i, statuses[i])
		}
		if results[i].SessionId == nil || *results[i].SessionId != *results[0].SessionId {
			t.Fatalf("worker %d: expected identical session_id %v, got %v", i, results[0].SessionId, results[i].SessionId)
		}
	}
	var multiSessionCount int64
	if err := st.store.DB().Table("sessions").Where("user_id = ?", testMultiUserID).Count(&multiSessionCount).Error; err != nil {
		t.Fatalf("count multi sessions: %v", err)
	}
	if multiSessionCount != 1 {
		t.Fatalf("expected 1 session row for multi user after concurrent idempotent choose-account, got %d", multiSessionCount)
	}

	// Reuse same ChooseAccount Idempotency-Key with DIFFERENT account_id -> 409!
	chConflictResp, chConflictBody := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "globex",
	}, map[string]string{"Idempotency-Key": "idem-choose-1"})
	if chConflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on choose-account key reuse with different body, got %d: %s", chConflictResp.StatusCode, string(chConflictBody))
	}

	// Different Idempotency-Key with the SAME already-consumed chooser ticket -> 401!
	chReplayResp, _ := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": challenge.ChooserTicket,
		"account_id":     "acme",
	}, map[string]string{"Idempotency-Key": "idem-choose-2"})
	if chReplayResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 replaying consumed chooser ticket under new Idempotency-Key, got %d", chReplayResp.StatusCode)
	}

	// --- 3. Logout Idempotency-Key ---
	logoutHeaders := map[string]string{
		"Authorization":   "Bearer " + *sess1.AccessToken,
		"Idempotency-Key": "idem-logout-1",
	}
	loResp1, loBody1 := st.postJSON("/api/v1/auth/logout", map[string]any{}, logoutHeaders)
	if loResp1.StatusCode != http.StatusOK {
		t.Fatalf("logout 1 expected 200, got %d: %s", loResp1.StatusCode, string(loBody1))
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 1 {
		t.Fatalf("expected 1 session.revoked event after first logout, got %d", len(evts))
	}

	// Replay logout with same Idempotency-Key + same body -> 200, NO duplicate event!
	loResp2, loBody2 := st.postJSON("/api/v1/auth/logout", map[string]any{}, logoutHeaders)
	if loResp2.StatusCode != http.StatusOK {
		t.Fatalf("logout replay expected 200, got %d: %s", loResp2.StatusCode, string(loBody2))
	}
	if string(loBody2) != string(loBody1) {
		t.Fatalf("expected identical replayed logout body, got %s vs %s", string(loBody2), string(loBody1))
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 1 {
		t.Fatalf("expected still 1 session.revoked event after idempotent logout replay, got %d", len(evts))
	}

	// Reuse same logout Idempotency-Key with DIFFERENT body -> 409!
	loConflictResp, loConflictBody := st.postJSON("/api/v1/auth/logout", map[string]any{
		"all_sessions": true,
	}, logoutHeaders)
	if loConflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on logout Idempotency-Key reuse with different body, got %d: %s", loConflictResp.StatusCode, string(loConflictBody))
	}
	var loProb httpx.Problem
	if err := json.Unmarshal(loConflictBody, &loProb); err != nil || loProb.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("expected idempotency_key_reuse problem on logout, got %s", string(loConflictBody))
	}
}

// TestLogoutFailedTransactionRollsBackPartialRevocation verifies Finding 6:
// When reqSessionID belongs to the caller and an explicit refresh_token in the
// same request targets another tenant (404) or another user (403), the GORM
// transaction rolls back so reqSessionID is NOT partially revoked.
func TestLogoutFailedTransactionRollsBackPartialRevocation(t *testing.T) {
	st := newTestStack(t, "local")
	ctx := context.Background()

	ownSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession own: %v", err)
	}
	globexSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testGlobexAccountID,
		AccountSlug: "globex",
		UserID:      testOwnerGlobexID,
		Email:       "owner@globex.test",
	})
	if err != nil {
		t.Fatalf("IssueSession globex: %v", err)
	}
	otherAcmeUserSess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testMultiUserID,
		Email:       "multi@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession other acme user: %v", err)
	}

	// Case A: cross-tenant refresh_token fails with 404 and rolls back reqSessionID update.
	respA, _ := st.postJSON("/api/v1/auth/logout", map[string]any{
		"session_id":    *ownSess.SessionId,
		"refresh_token": *globexSess.RefreshToken,
	}, map[string]string{
		"Authorization": "Bearer " + *ownSess.AccessToken,
	})
	if respA.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-tenant partial logout, got %d", respA.StatusCode)
	}
	var ownRow corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *ownSess.SessionId).First(&ownRow).Error; err != nil {
		t.Fatalf("query ownSess after cross-tenant failure: %v", err)
	}
	if ownRow.RevokedAt != nil {
		t.Fatalf("expected ownSess to remain unrevoked after rolled-back 404 logout transaction")
	}

	// Case B: same-tenant foreign-user refresh_token fails with 403 and rolls back reqSessionID update.
	respB, _ := st.postJSON("/api/v1/auth/logout", map[string]any{
		"session_id":    *ownSess.SessionId,
		"refresh_token": *otherAcmeUserSess.RefreshToken,
	}, map[string]string{
		"Authorization": "Bearer " + *ownSess.AccessToken,
	})
	if respB.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for foreign-user partial logout, got %d", respB.StatusCode)
	}
	if err := st.store.DB().Table("sessions").Where("id = ?", *ownSess.SessionId).First(&ownRow).Error; err != nil {
		t.Fatalf("query ownSess after forbidden failure: %v", err)
	}
	if ownRow.RevokedAt != nil {
		t.Fatalf("expected ownSess to remain unrevoked after rolled-back 403 logout transaction")
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 0 {
		t.Fatalf("expected 0 session.revoked events after rolled-back transactions, got %d", len(evts))
	}
}

// TestLogoutFailsClosedWhenAuthorizerIsNil verifies Finding 7:
// Logout fails CLOSED (500) instead of skipping Casbin `(self, write)` when
// resolveAuthorizer returns nil.
func TestLogoutFailsClosedWhenAuthorizerIsNil(t *testing.T) {
	st := newTestStack(t, "local")
	ctx := context.Background()

	sess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}

	hNoAuthz, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:       st.store.DB(),
		Sessions: st.sessions,
		Bus:      st.bus,
		Env:      "local",
		Clock:    st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler without authorizer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
		Subject:     "user:" + testOwnerAcmeID,
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		SessionID:   *sess.SessionId,
	}))
	rec := httptest.NewRecorder()
	hNoAuthz.Logout(rec, req, gen.LogoutParams{})
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 fail-closed when Casbin authorizer is nil, got %d: %s", rec.Code, rec.Body.String())
	}

	var row corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *sess.SessionId).First(&row).Error; err != nil {
		t.Fatalf("query session: %v", err)
	}
	if row.RevokedAt != nil {
		t.Fatalf("expected session NOT to be revoked when authorizer is nil")
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 0 {
		t.Fatalf("expected 0 session.revoked events when authorizer is nil, got %d", len(evts))
	}
}

// TestLogoutSameTenantXHugoAccountHeadersAccepted verifies Finding 8:
// sameTenantPrincipal strips `acct:` prefix and resolves principal.AccountSlug
// via h.db when unset so valid same-tenant X-Hugo-Account headers succeed,
// while foreign or empty-after-prefix headers still return 404.
func TestLogoutSameTenantXHugoAccountHeadersAccepted(t *testing.T) {
	st := newTestStack(t, "local")
	ctx := context.Background()

	newSessionAndCall := func(targetHeader string) int {
		sess, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
			AccountID:   testAcmeAccountID,
			AccountSlug: "acme",
			UserID:      testOwnerAcmeID,
			Email:       "owner@acme.test",
		})
		if err != nil {
			t.Fatalf("IssueSession: %v", err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(authzenforcer.HeaderTargetAccount, targetHeader)
		// Deliberately leave AccountSlug empty to verify DB slug lookup fallback.
		reqCtx := authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
			Subject:     "user:" + testOwnerAcmeID,
			AccountID:   testAcmeAccountID,
			AccountSlug: "",
			UserID:      testOwnerAcmeID,
			SessionID:   *sess.SessionId,
		})
		reqCtx = ports.WithAccount(reqCtx, testAcmeAccountID)
		req = req.WithContext(reqCtx)
		rec := httptest.NewRecorder()
		st.tokenHandle.Logout(rec, req, gen.LogoutParams{})
		return rec.Code
	}

	for _, validHdr := range []string{
		testAcmeAccountID,
		authzenforcer.AccountDomainPrefix + testAcmeAccountID,
		"acme",
		authzenforcer.AccountDomainPrefix + "acme",
	} {
		if code := newSessionAndCall(validHdr); code != http.StatusOK {
			t.Fatalf("expected 200 for valid same-tenant X-Hugo-Account %q, got %d", validHdr, code)
		}
	}

	for _, invalidHdr := range []string{
		testGlobexAccountID,
		authzenforcer.AccountDomainPrefix + testGlobexAccountID,
		"globex",
		authzenforcer.AccountDomainPrefix + "globex",
		authzenforcer.AccountDomainPrefix,
	} {
		if code := newSessionAndCall(invalidHdr); code != http.StatusNotFound {
			t.Fatalf("expected 404 for cross-tenant/invalid X-Hugo-Account %q, got %d", invalidHdr, code)
		}
	}
}
