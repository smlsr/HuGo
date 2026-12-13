// Tests for ticket AUTH-LOGIN-CHOOSER (native token login, multi-account
// chooser consumption, session logout with revocation and session.revoked bus
// event, Casbin enforcement, cross-tenant 404 isolation, and OpenAPI contract).
package token_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	"github.com/hugo-ai/hugo/internal/vault"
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
		WorkDir: t.TempDir(),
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
		WorkDir: t.TempDir(),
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
		WorkDir: t.TempDir(),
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
				WorkDir: t.TempDir(),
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
				WorkDir: t.TempDir(),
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

func generateTestRedisCertBundle(t *testing.T, dnsName string) (caPEM []byte, serverCert tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	now := time.Now().UTC()
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "hugo-test-redis-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caPEM = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})

	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate server key: %v", err)
	}
	srvTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsName},
		DNSNames:     []string{dnsName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTmpl, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create server cert: %v", err)
	}
	srvPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srvDER})
	srvKeyDER, err := x509.MarshalECPrivateKey(srvKey)
	if err != nil {
		t.Fatalf("marshal server key: %v", err)
	}
	srvKeyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: srvKeyDER})
	serverCert, err = tls.X509KeyPair(srvPEM, srvKeyPEM)
	if err != nil {
		t.Fatalf("X509KeyPair: %v", err)
	}
	return caPEM, serverCert
}

func startFakeTLSREPRedis(t *testing.T, serverCert tls.Certificate) string {
	t.Helper()
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tls fake redis: %v", err)
	}
	ln := tls.NewListener(rawLn, &tls.Config{
		Certificates: []tls.Certificate{serverCert},
		MinVersion:   tls.VersionTLS12,
	})
	t.Cleanup(func() { _ = ln.Close() })

	var (
		mu   sync.Mutex
		keys = make(map[string]string)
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
					switch strings.ToUpper(args[0]) {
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
					case "EXISTS":
						found := 0
						if len(args) >= 2 {
							if _, exists := keys[args[1]]; exists {
								found = 1
							}
						}
						mu.Unlock()
						_, _ = io.WriteString(c, ":"+strconv.Itoa(found)+"\r\n")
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
	return ln.Addr().String()
}

// TestRedisChooserStoreCloudTLSParameters verifies Round 2 Finding 1:
// NewRedisChooserStore preserves cloud REDIS_URL TLS query parameters
// (`cacert_b64`, `cacert`, `cacert_pem`, `sslrootcert`, `servername`,
// `sslmode`, `insecure_skip_verify`) and supports escaped-newline and base64
// PEM values in WithRedisChooserCA (matching internal/cloud/app).
func TestRedisChooserStoreCloudTLSParameters(t *testing.T) {
	caPEM, srvCert := generateTestRedisCertBundle(t, "memorystore.internal")
	otherCAPEM, _ := generateTestRedisCertBundle(t, "unrelated.internal")
	addr := startFakeTLSREPRedis(t, srvCert)

	caFile := filepath.Join(t.TempDir(), "memorystore-ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatalf("write caFile: %v", err)
	}

	caB64 := base64.StdEncoding.EncodeToString(caPEM)
	caB64WithSpace := strings.ReplaceAll(caB64, "+", " ")
	escapedPEM := strings.ReplaceAll(strings.TrimSpace(string(caPEM)), "\n", `\n`)
	otherCAB64 := base64.StdEncoding.EncodeToString(otherCAPEM)

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	exp := clk.Now().UTC().Add(5 * time.Minute)
	ctx := context.Background()

	successCases := []struct {
		name string
		url  string
		opts []authtoken.RedisChooserOption
	}{
		{
			name: "cacert_b64_and_servername",
			url:  fmt.Sprintf("rediss://%s/0?cacert_b64=%s&servername=memorystore.internal", addr, url.QueryEscape(caB64)),
		},
		{
			name: "cacert_b64_space_plus_and_verify_ca",
			url:  fmt.Sprintf("rediss://%s/0?cacert_b64=%s&sslmode=verify-ca", addr, url.QueryEscape(caB64WithSpace)),
		},
		{
			name: "cacert_escaped_pem_and_sslmode_require",
			url:  fmt.Sprintf("rediss://%s/0?cacert=%s&sslmode=require", addr, url.QueryEscape(escapedPEM)),
		},
		{
			name: "sslrootcert_file_and_servername",
			url:  fmt.Sprintf("rediss://%s/0?sslrootcert=%s&servername=memorystore.internal", addr, url.QueryEscape(caFile)),
		},
		{
			name: "cacert_pem_and_servername",
			url:  fmt.Sprintf("rediss://%s/0?cacert_pem=%s&servername=memorystore.internal", addr, url.QueryEscape(string(caPEM))),
		},
		{
			name: "sslmode_require_without_custom_ca",
			url:  fmt.Sprintf("rediss://%s/0?sslmode=require", addr),
		},
		{
			name: "insecure_skip_verify_true",
			url:  fmt.Sprintf("rediss://%s/0?insecure_skip_verify=true", addr),
		},
		{
			name: "env_ca_escaped_newline_pem",
			url:  fmt.Sprintf("rediss://%s/0?servername=memorystore.internal", addr),
			opts: []authtoken.RedisChooserOption{authtoken.WithRedisChooserCA("", escapedPEM)},
		},
		{
			name: "env_ca_base64_pem",
			url:  fmt.Sprintf("rediss://%s/0?sslmode=verify-ca", addr),
			opts: []authtoken.RedisChooserOption{authtoken.WithRedisChooserCA("", caB64)},
		},
	}

	for idx, tc := range successCases {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]authtoken.RedisChooserOption{authtoken.WithRedisChooserClock(clk)}, tc.opts...)
			store, err := authtoken.NewRedisChooserStore(tc.url, opts...)
			if err != nil {
				t.Fatalf("NewRedisChooserStore: %v", err)
			}
			key := fmt.Sprintf("chooser:consumed:tls-case-%d", idx)
			claimed, err := store.Consume(ctx, key, exp)
			if err != nil || !claimed {
				t.Fatalf("expected TLS Consume to succeed, got claimed=%v err=%v", claimed, err)
			}
			used, err := store.IsConsumed(ctx, key)
			if err != nil || !used {
				t.Fatalf("expected IsConsumed=true, got used=%v err=%v", used, err)
			}
			claimedAgain, err := store.Consume(ctx, key, exp)
			if err != nil || claimedAgain {
				t.Fatalf("expected second Consume to reject replay, got claimed=%v err=%v", claimedAgain, err)
			}
			if err := store.Release(ctx, key); err != nil {
				t.Fatalf("Release: %v", err)
			}
		})
	}

	// Negative checks: untrusted CA with sslmode=verify-ca MUST fail verification,
	// and unsupported sslmode MUST return an error.
	badCAStore, err := authtoken.NewRedisChooserStore(
		fmt.Sprintf("rediss://%s/0?cacert_b64=%s&sslmode=verify-ca", addr, url.QueryEscape(otherCAB64)),
		authtoken.WithRedisChooserClock(clk),
	)
	if err != nil {
		t.Fatalf("NewRedisChooserStore badCA: %v", err)
	}
	if _, err := badCAStore.Consume(ctx, "chooser:consumed:bad-ca", exp); err == nil {
		t.Fatalf("expected TLS verification failure with unrelated CA under sslmode=verify-ca")
	}

	badModeStore, err := authtoken.NewRedisChooserStore(
		fmt.Sprintf("rediss://%s/0?sslmode=bogus", addr),
		authtoken.WithRedisChooserClock(clk),
	)
	if err != nil {
		t.Fatalf("NewRedisChooserStore badMode: %v", err)
	}
	if _, err := badModeStore.Consume(ctx, "chooser:consumed:bad-mode", exp); err == nil {
		t.Fatalf("expected error for unsupported sslmode=bogus")
	}
}

// TestBoundedIdempotencyFallbackEvictsExpiredAndCapsEntries verifies Round 2 Finding 2:
//   - BoundedMemoryIdempotencyRepo enforces maxEntries LRU eviction, sweeps
//     expired records, and is race-free under concurrent writers.
//   - SQLIdempotencyRepo persists records in shared `sso_states`, enforces
//     maxEntries and TTL pruning, and enables cross-replica idempotent replay
//     by default when HandlerConfig.IdempotencyRepo is nil.
func TestBoundedIdempotencyFallbackEvictsExpiredAndCapsEntries(t *testing.T) {
	st := newTestStack(t, "local")
	acctCtx := ports.WithAccount(context.Background(), testAcmeAccountID)
	now := st.clock.Now().UTC()

	// 1. BoundedMemoryIdempotencyRepo: cap=3, LRU + TTL eviction + concurrent -race.
	memRepo := authtoken.NewBoundedMemoryIdempotencyRepo(st.clock, 3)
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("mem-k%d", i)
		if err := memRepo.Put(acctCtx, httpx.IdempotencyRecord{
			ID:        id,
			AccountID: testAcmeAccountID,
			Key:       id,
			CreatedAt: now,
			ExpiresAt: now.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatalf("memRepo.Put(%s): %v", id, err)
		}
	}
	if got := memRepo.Len(); got != 3 {
		t.Fatalf("expected BoundedMemoryIdempotencyRepo capped at 3 entries, got %d", got)
	}
	if _, err := memRepo.Get(acctCtx, "mem-k1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected oldest mem-k1 evicted, got err=%v", err)
	}
	// Access mem-k3 to mark it MRU, then insert mem-k6 -> mem-k4 should evict while mem-k3 stays.
	if _, err := memRepo.Get(acctCtx, "mem-k3"); err != nil {
		t.Fatalf("expected mem-k3 present, got err=%v", err)
	}
	if err := memRepo.Put(acctCtx, httpx.IdempotencyRecord{
		ID:        "mem-k6",
		AccountID: testAcmeAccountID,
		Key:       "mem-k6",
		CreatedAt: now,
		ExpiresAt: now.Add(6 * time.Minute),
	}); err != nil {
		t.Fatalf("memRepo.Put(mem-k6): %v", err)
	}
	if _, err := memRepo.Get(acctCtx, "mem-k4"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected LRU mem-k4 evicted, got err=%v", err)
	}
	if _, err := memRepo.Get(acctCtx, "mem-k3"); err != nil {
		t.Fatalf("expected promoted mem-k3 retained, got err=%v", err)
	}

	// Concurrent -race flood stays strictly <= cap.
	var wg sync.WaitGroup
	for g := 0; g < 6; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 15; j++ {
				id := fmt.Sprintf("flood-%d-%d", gid, j)
				_ = memRepo.Put(acctCtx, httpx.IdempotencyRecord{
					ID:        id,
					AccountID: testAcmeAccountID,
					Key:       id,
					CreatedAt: now,
					ExpiresAt: now.Add(5 * time.Minute),
				})
				_, _ = memRepo.Get(acctCtx, id)
			}
		}()
	}
	wg.Wait()
	if got := memRepo.Len(); got > 3 {
		t.Fatalf("expected BoundedMemoryIdempotencyRepo <= 3 after concurrent flood, got %d", got)
	}

	// Advance clock past TTL -> all entries expire cleanly.
	st.clock.Advance(10 * time.Minute)
	if got := memRepo.Len(); got != 0 {
		t.Fatalf("expected 0 entries after TTL expiry, got %d", got)
	}

	// 2. SQLIdempotencyRepo: cap=3, KMS envelope encryption at rest, TTL sweep in `sso_states`.
	ringKey := bytes.Repeat([]byte{0x42}, 32)
	keyRing, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": ringKey})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	defer keyRing.Close()

	if _, err := authtoken.NewSQLIdempotencyRepo(st.store.DB(), nil, st.clock, 3); err == nil {
		t.Fatalf("expected NewSQLIdempotencyRepo to require a non-nil KeyWrapper")
	}

	now2 := st.clock.Now().UTC()
	sqlRepo, err := authtoken.NewSQLIdempotencyRepo(st.store.DB(), keyRing, st.clock, 3)
	if err != nil {
		t.Fatalf("NewSQLIdempotencyRepo: %v", err)
	}
	for i := 1; i <= 5; i++ {
		id := fmt.Sprintf("sql-k%d", i)
		if err := sqlRepo.Put(acctCtx, httpx.IdempotencyRecord{
			ID:         id,
			AccountID:  testAcmeAccountID,
			Key:        id,
			StatusCode: http.StatusOK,
			Body:       []byte(fmt.Sprintf(`{"refresh_token":"rt_secret_%d"}`, i)),
			CreatedAt:  now2,
			ExpiresAt:  now2.Add(time.Duration(i) * time.Minute),
		}); err != nil {
			t.Fatalf("sqlRepo.Put(%s): %v", id, err)
		}
	}
	var sqlCount int64
	if err := st.store.DB().Model(&corestore.SSOState{}).Where("state LIKE ?", "auth:idem:%").Count(&sqlCount).Error; err != nil {
		t.Fatalf("count auth:idem rows: %v", err)
	}
	if sqlCount != 3 {
		t.Fatalf("expected SQLIdempotencyRepo capped at 3 rows in sso_states, got %d", sqlCount)
	}
	var rawRows []corestore.SSOState
	if err := st.store.DB().Where("state LIKE ?", "auth:idem:%").Find(&rawRows).Error; err != nil {
		t.Fatalf("load raw auth:idem rows: %v", err)
	}
	for _, row := range rawRows {
		if bytes.Contains(row.Pending, []byte("rt_secret_")) {
			t.Fatalf("sso_states.pending leaked plaintext refresh token in row %q", row.State)
		}
	}
	if _, err := sqlRepo.Get(acctCtx, "sql-k1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected oldest-inserted sql-k1 evicted, got err=%v", err)
	}

	// Advance past expiry -> expired rows return ErrNotFound and next Put sweeps them.
	st.clock.Advance(10 * time.Minute)
	if _, err := sqlRepo.Get(acctCtx, "sql-k5"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected expired sql-k5 to return ErrNotFound, got err=%v", err)
	}
	now3 := st.clock.Now().UTC()
	if err := sqlRepo.Put(acctCtx, httpx.IdempotencyRecord{
		ID:         "sql-fresh",
		AccountID:  testAcmeAccountID,
		Key:        "sql-fresh",
		StatusCode: http.StatusOK,
		CreatedAt:  now3,
		ExpiresAt:  now3.Add(5 * time.Minute),
	}); err != nil {
		t.Fatalf("sqlRepo.Put(sql-fresh): %v", err)
	}
	if err := st.store.DB().Model(&corestore.SSOState{}).Where("state LIKE ?", "auth:idem:%").Count(&sqlCount).Error; err != nil {
		t.Fatalf("count auth:idem rows after sweep: %v", err)
	}
	if sqlCount != 1 {
		t.Fatalf("expected 1 row after expired sweep, got %d", sqlCount)
	}

	// 3. Default NewHandler (IdempotencyRepo: nil) with IdempotencyKeyWrapper
	// replays ChooseAccount across two independent Handler replicas sharing
	// the same encrypted SQL store without persisting plaintext tokens.
	rep1, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:                    st.store.DB(),
		Kit:                   st.kit,
		Sessions:              st.sessions,
		Enforcer:              st.enforcer,
		Auditor:               st.auditor,
		Bus:                   st.bus,
		IdempotencyKeyWrapper: keyRing,
		Env:                   "local",
		Clock:                 st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler rep1: %v", err)
	}
	rep2, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:                    st.store.DB(),
		Kit:                   st.kit,
		Sessions:              st.sessions,
		Enforcer:              st.enforcer,
		Auditor:               st.auditor,
		Bus:                   st.bus,
		IdempotencyKeyWrapper: keyRing,
		Env:                   "local",
		Clock:                 st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler rep2: %v", err)
	}
	multiToken := readFixtureToken(t, st.root, "multi_account.jwt")
	loginRaw, _ := json.Marshal(map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiToken,
		"nonce":     fixtureNonce,
	})
	lrec := httptest.NewRecorder()
	rep1.Login(lrec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginRaw)), gen.LoginParams{})
	if lrec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 from rep1 Login, got %d: %s", lrec.Code, lrec.Body.String())
	}
	var ch gen.ChooserChallenge
	if err := json.Unmarshal(lrec.Body.Bytes(), &ch); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}

	chooseBody, _ := json.Marshal(map[string]any{
		"chooser_ticket": ch.ChooserTicket,
		"account_id":     "acme",
	})
	key := gen.IdempotencyKey("idem-xrep-choose-1")
	c1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	req1.Header.Set("Idempotency-Key", string(key))
	rep1.ChooseAccount(c1, req1, gen.ChooseAccountParams{IdempotencyKey: &key})
	if c1.Code != http.StatusOK {
		t.Fatalf("expected 200 on rep1 ChooseAccount, got %d: %s", c1.Code, c1.Body.String())
	}
	var sess1 gen.Session
	if err := json.Unmarshal(c1.Body.Bytes(), &sess1); err != nil {
		t.Fatalf("unmarshal sess1: %v", err)
	}
	var storedRows []corestore.SSOState
	if err := st.store.DB().Where("state LIKE ?", "auth:idem:%").Find(&storedRows).Error; err != nil {
		t.Fatalf("load auth:idem rows after ChooseAccount: %v", err)
	}
	for _, row := range storedRows {
		if sess1.AccessToken != nil && *sess1.AccessToken != "" && bytes.Contains(row.Pending, []byte(*sess1.AccessToken)) {
			t.Fatalf("sso_states.pending leaked plaintext access_token")
		}
		if sess1.RefreshToken != nil && *sess1.RefreshToken != "" && bytes.Contains(row.Pending, []byte(*sess1.RefreshToken)) {
			t.Fatalf("sso_states.pending leaked plaintext refresh_token")
		}
	}
	c2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	req2.Header.Set("Idempotency-Key", string(key))
	rep2.ChooseAccount(c2, req2, gen.ChooseAccountParams{IdempotencyKey: &key})
	if c2.Code != http.StatusOK {
		t.Fatalf("expected 200 cross-replica idempotent replay on rep2 ChooseAccount, got %d: %s", c2.Code, c2.Body.String())
	}
	if c1.Body.String() != c2.Body.String() {
		t.Fatalf("expected identical cross-replica replayed Session, got %s vs %s", c1.Body.String(), c2.Body.String())
	}

	// 4. Default NewHandler without IdempotencyRepo or IdempotencyKeyWrapper uses
	// BoundedMemoryIdempotencyRepo (replays idempotently without writing plaintext to SQL).
	memHandler, err := authtoken.NewHandler(authtoken.HandlerConfig{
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
		t.Fatalf("NewHandler memHandler: %v", err)
	}
	mKey := gen.IdempotencyKey("idem-mem-fallback-1")
	m1 := httptest.NewRecorder()
	mr1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginRaw))
	mr1.Header.Set("Idempotency-Key", string(mKey))
	memHandler.Login(m1, mr1, gen.LoginParams{IdempotencyKey: &mKey})
	if m1.Code != http.StatusAccepted {
		t.Fatalf("expected 202 from memHandler Login, got %d: %s", m1.Code, m1.Body.String())
	}
	m2 := httptest.NewRecorder()
	mr2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginRaw))
	mr2.Header.Set("Idempotency-Key", string(mKey))
	memHandler.Login(m2, mr2, gen.LoginParams{IdempotencyKey: &mKey})
	if m2.Code != http.StatusAccepted || m2.Body.String() != m1.Body.String() {
		t.Fatalf("expected bounded memory fallback replay, got status=%d body=%s", m2.Code, m2.Body.String())
	}
}

// TestLogin202ChooserIdempotencyTTLAndInvalidation verifies Round 2 Finding 3:
//   - 202 ChooserChallenge responses on Login are cached with TTL <= DefaultChooserTTL
//     (5m), NOT DefaultAccessTTL (15m).
//   - Retrying Login with the same Idempotency-Key after the cached chooser ticket
//     has been consumed on choose-account OR after 5m expiry invalidates the stale
//     202 entry and issues a fresh valid ChooserChallenge instead of replaying a
//     dead ticket.
func TestLogin202ChooserIdempotencyTTLAndInvalidation(t *testing.T) {
	st := newTestStack(t, "local")
	multiToken := readFixtureToken(t, st.root, "multi_account.jwt")
	singleToken := readFixtureToken(t, st.root, "good.jwt")

	loginPayload := map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiToken,
		"nonce":     fixtureNonce,
	}

	// 1. Initial multi-account Login with Idempotency-Key returns 202 (ticket1).
	idem1 := map[string]string{"Idempotency-Key": "idem-login-202-consumed"}
	r1, b1 := st.postJSON("/api/v1/auth/login", loginPayload, idem1)
	if r1.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 on login 1, got %d: %s", r1.StatusCode, string(b1))
	}
	var ch1 gen.ChooserChallenge
	if err := json.Unmarshal(b1, &ch1); err != nil {
		t.Fatalf("unmarshal ch1: %v", err)
	}

	// Immediate retry while ticket1 is still unconsumed & unexpired replays ticket1.
	r1Dup, b1Dup := st.postJSON("/api/v1/auth/login", loginPayload, idem1)
	if r1Dup.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 on immediate replay, got %d: %s", r1Dup.StatusCode, string(b1Dup))
	}
	var ch1Dup gen.ChooserChallenge
	if err := json.Unmarshal(b1Dup, &ch1Dup); err != nil {
		t.Fatalf("unmarshal ch1Dup: %v", err)
	}
	if ch1Dup.ChooserTicket != ch1.ChooserTicket {
		t.Fatalf("expected identical cached chooser_ticket before consumption")
	}

	// Consume ticket1 via choose-account.
	chooseResp, chooseBody := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": ch1.ChooserTicket,
		"account_id":     "acme",
	}, nil)
	if chooseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 consuming ticket1, got %d: %s", chooseResp.StatusCode, string(chooseBody))
	}

	// Advance 2s so new ticket has distinct iat/exp, then retry Login with the
	// SAME Idempotency-Key: stale consumed 202 MUST be invalidated and a fresh
	// usable chooser ticket minted!
	st.clock.Advance(2 * time.Second)
	r2, b2 := st.postJSON("/api/v1/auth/login", loginPayload, idem1)
	if r2.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 after consumed ticket invalidation, got %d: %s", r2.StatusCode, string(b2))
	}
	var ch2 gen.ChooserChallenge
	if err := json.Unmarshal(b2, &ch2); err != nil {
		t.Fatalf("unmarshal ch2: %v", err)
	}
	if ch2.ChooserTicket == ch1.ChooserTicket {
		t.Fatalf("expected fresh chooser_ticket after ticket1 was consumed, got stale ticket1")
	}
	chooseResp2, chooseBody2 := st.postJSON("/api/v1/auth/choose-account", map[string]any{
		"chooser_ticket": ch2.ChooserTicket,
		"account_id":     "globex",
	}, nil)
	if chooseResp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 consuming freshly minted ticket2, got %d: %s", chooseResp2.StatusCode, string(chooseBody2))
	}

	// 2. Verify 5-minute TTL cap (NOT 15-minute access TTL):
	// Advance clock by 5m01s (past DefaultChooserTTL, well before DefaultAccessTTL)
	// and verify cached 202 expires and mints a fresh valid chooser ticket.
	idem2 := map[string]string{"Idempotency-Key": "idem-login-202-ttl"}
	r3, b3 := st.postJSON("/api/v1/auth/login", loginPayload, idem2)
	if r3.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 on login 3, got %d: %s", r3.StatusCode, string(b3))
	}
	var ch3 gen.ChooserChallenge
	if err := json.Unmarshal(b3, &ch3); err != nil {
		t.Fatalf("unmarshal ch3: %v", err)
	}

	st.clock.Advance(authweb.DefaultChooserTTL + 2*time.Second)

	r4, b4 := st.postJSON("/api/v1/auth/login", loginPayload, idem2)
	if r4.StatusCode != http.StatusAccepted {
		t.Fatalf("expected 202 after 5m chooser TTL expiry, got %d: %s", r4.StatusCode, string(b4))
	}
	var ch4 gen.ChooserChallenge
	if err := json.Unmarshal(b4, &ch4); err != nil {
		t.Fatalf("unmarshal ch4: %v", err)
	}
	if ch4.ChooserTicket == ch3.ChooserTicket {
		t.Fatalf("expected fresh chooser_ticket after 5m TTL expiry, got expired ticket3")
	}
	if _, err := authweb.VerifyChooserTicket(ch4.ChooserTicket, st.sessions.PublicKey(), st.clock.Now().UTC()); err != nil {
		t.Fatalf("expected freshly minted ticket4 to verify at current clock, got err=%v", err)
	}

	// Reusing the same key with a DIFFERENT body while ticket4 is active still returns 409.
	rConflict, _ := st.postJSON("/api/v1/auth/login", map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  singleToken,
		"nonce":     fixtureNonce,
	}, idem2)
	if rConflict.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 reusing active 202 Idempotency-Key with different payload, got %d", rConflict.StatusCode)
	}
}

// TestLogoutIdempotencyScopedBySessionIDAndRefreshCookie verifies Round 2 Finding 4:
// Logout idempotency includes principal.SessionID and sha256(hugo_refresh cookie),
// so reusing an Idempotency-Key with `{}` body from a different session (or
// different refresh cookie) of the same user revokes that active session instead
// of replaying the earlier session's 200 OK.
func TestLogoutIdempotencyScopedBySessionIDAndRefreshCookie(t *testing.T) {
	st := newTestStack(t, "local")
	ctx := context.Background()

	sess1, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession sess1: %v", err)
	}
	sess2, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession sess2: %v", err)
	}

	sharedKey := "idem-logout-reused-across-sessions"

	// 1. Logout sess1 with sharedKey and `{}` body.
	resp1, body1 := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization":   "Bearer " + *sess1.AccessToken,
		"Idempotency-Key": sharedKey,
	})
	if resp1.StatusCode != http.StatusOK {
		t.Fatalf("logout sess1 expected 200, got %d: %s", resp1.StatusCode, string(body1))
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 1 {
		t.Fatalf("expected 1 session.revoked event after sess1 logout, got %d", len(evts))
	}

	// Retry sess1 with same sharedKey -> replays cached 200 without duplicate event.
	resp1Retry, _ := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization":   "Bearer " + *sess1.AccessToken,
		"Idempotency-Key": sharedKey,
	})
	if resp1Retry.StatusCode != http.StatusOK {
		t.Fatalf("logout sess1 retry expected 200, got %d", resp1Retry.StatusCode)
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 1 {
		t.Fatalf("expected still 1 session.revoked event after sess1 retry, got %d", len(evts))
	}

	// 2. Logout DIFFERENT session (sess2) of the SAME user with the SAME
	// Idempotency-Key and `{}` body -> MUST revoke sess2 (NOT replay sess1's 200).
	resp2, body2 := st.postJSON("/api/v1/auth/logout", map[string]any{}, map[string]string{
		"Authorization":   "Bearer " + *sess2.AccessToken,
		"Idempotency-Key": sharedKey,
	})
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("logout sess2 expected 200, got %d: %s", resp2.StatusCode, string(body2))
	}
	var out2 gen.Session
	if err := json.Unmarshal(body2, &out2); err != nil {
		t.Fatalf("unmarshal sess2 logout response: %v", err)
	}
	if out2.SessionId == nil || *out2.SessionId != *sess2.SessionId {
		t.Fatalf("expected logout response session_id=%s, got %v (must not replay sess1=%s)", *sess2.SessionId, out2.SessionId, *sess1.SessionId)
	}
	var row2 corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *sess2.SessionId).First(&row2).Error; err != nil {
		t.Fatalf("query sess2: %v", err)
	}
	if row2.RevokedAt == nil {
		t.Fatalf("expected sess2 %s to be revoked in DB", *sess2.SessionId)
	}
	if evts := st.bus.Published(string(gen.EventTypeSessionRevoked)); len(evts) != 2 {
		t.Fatalf("expected 2 session.revoked events after revoking sess2, got %d", len(evts))
	}

	// 3. Same user with empty principal.SessionID but DIFFERENT ambient
	// hugo_refresh cookies reusing the same Idempotency-Key and `{}` body MUST
	// revoke both cookie-backed sessions.
	sess3, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession sess3: %v", err)
	}
	sess4, err := st.sessions.IssueSession(ctx, authweb.AccountIdentity{
		AccountID:   testAcmeAccountID,
		AccountSlug: "acme",
		UserID:      testOwnerAcmeID,
		Email:       "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("IssueSession sess4: %v", err)
	}

	cookieKey := gen.IdempotencyKey("idem-logout-cookie-scope")
	callCookieLogout := func(rt string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", string(cookieKey))
		req.AddCookie(&http.Cookie{Name: authweb.RefreshCookieName, Value: rt})
		reqCtx := authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
			Subject:     "user:" + testOwnerAcmeID,
			AccountID:   testAcmeAccountID,
			AccountSlug: "acme",
			UserID:      testOwnerAcmeID,
			SessionID:   "",
		})
		reqCtx = ports.WithAccount(reqCtx, testAcmeAccountID)
		req = req.WithContext(reqCtx)
		rec := httptest.NewRecorder()
		st.tokenHandle.Logout(rec, req, gen.LogoutParams{IdempotencyKey: &cookieKey})
		return rec
	}

	if rec3 := callCookieLogout(*sess3.RefreshToken); rec3.Code != http.StatusOK {
		t.Fatalf("cookie logout sess3 expected 200, got %d: %s", rec3.Code, rec3.Body.String())
	}
	if rec4 := callCookieLogout(*sess4.RefreshToken); rec4.Code != http.StatusOK {
		t.Fatalf("cookie logout sess4 expected 200, got %d: %s", rec4.Code, rec4.Body.String())
	}
	var row3, row4 corestore.Session
	if err := st.store.DB().Table("sessions").Where("id = ?", *sess3.SessionId).First(&row3).Error; err != nil {
		t.Fatalf("query sess3: %v", err)
	}
	if err := st.store.DB().Table("sessions").Where("id = ?", *sess4.SessionId).First(&row4).Error; err != nil {
		t.Fatalf("query sess4: %v", err)
	}
	if row3.RevokedAt == nil || row4.RevokedAt == nil {
		t.Fatalf("expected both cookie-backed sessions revoked (sess3=%v, sess4=%v)", row3.RevokedAt, row4.RevokedAt)
	}
}

type faultyKeyWrapper struct {
	mu       sync.Mutex
	inner    vault.KeyWrapper
	wrapErr  error
	unwrapFn func(ctx context.Context, keyVersion string, wrapped, aad []byte) ([]byte, error)
}

func (f *faultyKeyWrapper) PrimaryKeyVersion() string {
	return f.inner.PrimaryKeyVersion()
}

func (f *faultyKeyWrapper) WrapDEK(ctx context.Context, dek, aad []byte) ([]byte, string, error) {
	f.mu.Lock()
	err := f.wrapErr
	inner := f.inner
	f.mu.Unlock()
	if err != nil {
		return nil, "", err
	}
	return inner.WrapDEK(ctx, dek, aad)
}

func (f *faultyKeyWrapper) UnwrapDEK(ctx context.Context, keyVersion string, wrapped, aad []byte) ([]byte, error) {
	f.mu.Lock()
	fn := f.unwrapFn
	inner := f.inner
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, keyVersion, wrapped, aad)
	}
	return inner.UnwrapDEK(ctx, keyVersion, wrapped, aad)
}

// TestBugbotR3_1_ShortTTLNotEvictedByLongerTTLCapacity verifies Round 3 Finding 1:
//   - When SQLIdempotencyRepo or BoundedMemoryIdempotencyRepo is at maxEntries
//     capacity with longer-TTL records (e.g. 24h Logout entries), inserting a
//     newly written short-TTL record (e.g. 5m ChooseAccount) evicts the oldest-
//     inserted record and NEVER self-evicts the newly written entry (even under
//     backwards clock skew or maxEntries=1).
//   - End-to-end ChooseAccount retry replays 200 OK instead of failing with 401
//     when SQLIdempotencyRepo is already filled with 24h Logout records.
func TestBugbotR3_1_ShortTTLNotEvictedByLongerTTLCapacity(t *testing.T) {
	st := newTestStack(t, "local")
	acctCtx := ports.WithAccount(context.Background(), testAcmeAccountID)

	ringKey := bytes.Repeat([]byte{0x7a}, 32)
	keyRing, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": ringKey})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	defer keyRing.Close()

	// 1. SQLIdempotencyRepo (maxEntries=3) filled with three 24h Logout rows.
	sqlRepo, err := authtoken.NewSQLIdempotencyRepo(st.store.DB(), keyRing, st.clock, 3)
	if err != nil {
		t.Fatalf("NewSQLIdempotencyRepo: %v", err)
	}
	for i := 1; i <= 3; i++ {
		now := st.clock.Now().UTC()
		id := fmt.Sprintf("logout-24h-%d", i)
		if err := sqlRepo.Put(acctCtx, httpx.IdempotencyRecord{
			ID:         id,
			AccountID:  testAcmeAccountID,
			Key:        id,
			StatusCode: http.StatusOK,
			Body:       []byte(`{"session_id":"s"}`),
			CreatedAt:  now,
			ExpiresAt:  now.Add(httpx.DefaultIdempotencyTTL),
		}); err != nil {
			t.Fatalf("sqlRepo.Put(%s): %v", id, err)
		}
		st.clock.Advance(5 * time.Second)
	}

	// Insert a 5-minute ChooseAccount record -> must survive while oldest logout-24h-1 evicts.
	chooseNow := st.clock.Now().UTC()
	if err := sqlRepo.Put(acctCtx, httpx.IdempotencyRecord{
		ID:         "choose-5m-new",
		AccountID:  testAcmeAccountID,
		Key:        "choose-5m-new",
		StatusCode: http.StatusOK,
		Body:       []byte(`{"access_token":"tok"}`),
		CreatedAt:  chooseNow,
		ExpiresAt:  chooseNow.Add(authweb.DefaultChooserTTL),
	}); err != nil {
		t.Fatalf("sqlRepo.Put(choose-5m-new): %v", err)
	}

	got, err := sqlRepo.Get(acctCtx, "choose-5m-new")
	if err != nil {
		t.Fatalf("expected newly inserted 5m record to survive capacity pruning, got err=%v", err)
	}
	if got.ID != "choose-5m-new" {
		t.Fatalf("unexpected record ID %q", got.ID)
	}
	if _, err := sqlRepo.Get(acctCtx, "logout-24h-1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected oldest-inserted logout-24h-1 evicted, got err=%v", err)
	}
	if _, err := sqlRepo.Get(acctCtx, "logout-24h-2"); err != nil {
		t.Fatalf("expected newer logout-24h-2 retained, got err=%v", err)
	}
	if _, err := sqlRepo.Get(acctCtx, "logout-24h-3"); err != nil {
		t.Fatalf("expected newest logout-24h-3 retained, got err=%v", err)
	}

	// Backwards clock skew: newly written short-TTL entry still must not be self-evicted.
	st.clock.Advance(-1 * time.Minute)
	skewNow := st.clock.Now().UTC()
	if err := sqlRepo.Put(acctCtx, httpx.IdempotencyRecord{
		ID:         "choose-5m-skew",
		AccountID:  testAcmeAccountID,
		Key:        "choose-5m-skew",
		StatusCode: http.StatusOK,
		Body:       []byte(`{"access_token":"tok2"}`),
		CreatedAt:  skewNow,
		ExpiresAt:  skewNow.Add(authweb.DefaultChooserTTL),
	}); err != nil {
		t.Fatalf("sqlRepo.Put(choose-5m-skew): %v", err)
	}
	if _, err := sqlRepo.Get(acctCtx, "choose-5m-skew"); err != nil {
		t.Fatalf("expected newly inserted record under backwards clock skew to survive, got err=%v", err)
	}
	st.clock.Advance(2 * time.Minute)

	var totalRows int64
	if err := st.store.DB().Model(&corestore.SSOState{}).Where("state LIKE ?", "auth:idem:%").Count(&totalRows).Error; err != nil {
		t.Fatalf("count auth:idem rows: %v", err)
	}
	if totalRows != 3 {
		t.Fatalf("expected cap=3 enforced, got %d rows", totalRows)
	}

	// 2. BoundedMemoryIdempotencyRepo (maxEntries=3): same check (FIFO/LRU, never by ExpiresAt).
	memRepo := authtoken.NewBoundedMemoryIdempotencyRepo(st.clock, 3)
	for i := 1; i <= 3; i++ {
		now := st.clock.Now().UTC()
		id := fmt.Sprintf("mem-logout-24h-%d", i)
		if err := memRepo.Put(acctCtx, httpx.IdempotencyRecord{
			ID:        id,
			AccountID: testAcmeAccountID,
			Key:       id,
			CreatedAt: now,
			ExpiresAt: now.Add(httpx.DefaultIdempotencyTTL),
		}); err != nil {
			t.Fatalf("memRepo.Put(%s): %v", id, err)
		}
		st.clock.Advance(time.Second)
	}
	memChooseNow := st.clock.Now().UTC()
	if err := memRepo.Put(acctCtx, httpx.IdempotencyRecord{
		ID:        "mem-choose-5m",
		AccountID: testAcmeAccountID,
		Key:       "mem-choose-5m",
		CreatedAt: memChooseNow,
		ExpiresAt: memChooseNow.Add(authweb.DefaultChooserTTL),
	}); err != nil {
		t.Fatalf("memRepo.Put(mem-choose-5m): %v", err)
	}
	if _, err := memRepo.Get(acctCtx, "mem-choose-5m"); err != nil {
		t.Fatalf("expected newly inserted 5m record retained in BoundedMemoryIdempotencyRepo, got err=%v", err)
	}
	if _, err := memRepo.Get(acctCtx, "mem-logout-24h-1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected oldest mem-logout-24h-1 evicted, got err=%v", err)
	}

	// 3. End-to-end ChooseAccount retry through Handler backed by full cap=3 SQLIdempotencyRepo.
	handler, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:              st.store.DB(),
		Kit:             st.kit,
		Sessions:        st.sessions,
		Enforcer:        st.enforcer,
		Auditor:         st.auditor,
		Bus:             st.bus,
		IdempotencyRepo: sqlRepo,
		Env:             "local",
		Clock:           st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	multiToken := readFixtureToken(t, st.root, "multi_account.jwt")
	loginRaw, _ := json.Marshal(map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiToken,
		"nonce":     fixtureNonce,
	})
	lrec := httptest.NewRecorder()
	handler.Login(lrec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(loginRaw)), gen.LoginParams{})
	if lrec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Login, got %d: %s", lrec.Code, lrec.Body.String())
	}
	var ch gen.ChooserChallenge
	if err := json.Unmarshal(lrec.Body.Bytes(), &ch); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}

	chooseBody, _ := json.Marshal(map[string]any{
		"chooser_ticket": ch.ChooserTicket,
		"account_id":     "acme",
	})
	idemKey := gen.IdempotencyKey("idem-r3-choose-survives-cap")
	c1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	req1.Header.Set("Idempotency-Key", string(idemKey))
	handler.ChooseAccount(c1, req1, gen.ChooseAccountParams{IdempotencyKey: &idemKey})
	if c1.Code != http.StatusOK {
		t.Fatalf("expected 200 on first ChooseAccount, got %d: %s", c1.Code, c1.Body.String())
	}

	c2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	req2.Header.Set("Idempotency-Key", string(idemKey))
	handler.ChooseAccount(c2, req2, gen.ChooseAccountParams{IdempotencyKey: &idemKey})
	if c2.Code != http.StatusOK || c2.Body.String() != c1.Body.String() {
		t.Fatalf("expected 200 idempotent replay on ChooseAccount retry at capacity, got status=%d body=%s", c2.Code, c2.Body.String())
	}
}

// TestBugbotR3_2_KMSUnwrapFailureFailsClosedNotCacheMiss verifies Round 3 Finding 2:
//   - SQLIdempotencyRepo.Get propagates KMS unwrap failures (vault.ErrKMSUnavailable),
//     context errors (DeadlineExceeded / Canceled), and corrupt envelopes directly
//     instead of converting them to ports.ErrNotFound.
//   - executePublicIdempotentLeader (ChooseAccount & Login) and
//     httpx.IdempotencyMiddleware (Logout) fail closed (503/500/504) WITHOUT
//     invoking the underlying handler, preventing 401s on consumed chooser tickets,
//     duplicate session minting on Login, and duplicate revocations on Logout.
func TestBugbotR3_2_KMSUnwrapFailureFailsClosedNotCacheMiss(t *testing.T) {
	st := newTestStack(t, "local")
	acctCtx := ports.WithAccount(context.Background(), testAcmeAccountID)

	ringKey := bytes.Repeat([]byte{0x55}, 32)
	keyRing, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": ringKey})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	defer keyRing.Close()

	wrapper := &faultyKeyWrapper{inner: keyRing}
	sqlRepo, err := authtoken.NewSQLIdempotencyRepo(st.store.DB(), wrapper, st.clock, 64)
	if err != nil {
		t.Fatalf("NewSQLIdempotencyRepo: %v", err)
	}

	// 1. Direct SQLIdempotencyRepo.Get propagation checks.
	now := st.clock.Now().UTC()
	if err := sqlRepo.Put(acctCtx, httpx.IdempotencyRecord{
		ID:         "direct-kms-key",
		AccountID:  testAcmeAccountID,
		Key:        "direct-kms-key",
		StatusCode: http.StatusOK,
		Body:       []byte(`{"ok":true}`),
		CreatedAt:  now,
		ExpiresAt:  now.Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("sqlRepo.Put: %v", err)
	}

	wrapper.mu.Lock()
	wrapper.unwrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
		return nil, fmt.Errorf("%w: simulated kms outage", vault.ErrKMSUnavailable)
	}
	wrapper.mu.Unlock()

	if _, err := sqlRepo.Get(acctCtx, "direct-kms-key"); err == nil || errors.Is(err, ports.ErrNotFound) || !errors.Is(err, vault.ErrKMSUnavailable) {
		t.Fatalf("expected vault.ErrKMSUnavailable (not ErrNotFound), got err=%v", err)
	}

	wrapper.mu.Lock()
	wrapper.unwrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
		return nil, context.DeadlineExceeded
	}
	wrapper.mu.Unlock()
	if _, err := sqlRepo.Get(acctCtx, "direct-kms-key"); err == nil || errors.Is(err, ports.ErrNotFound) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context.DeadlineExceeded (not ErrNotFound), got err=%v", err)
	}

	wrapper.mu.Lock()
	wrapper.unwrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
		return nil, context.Canceled
	}
	wrapper.mu.Unlock()
	if _, err := sqlRepo.Get(acctCtx, "direct-kms-key"); err == nil || errors.Is(err, ports.ErrNotFound) || !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled (not ErrNotFound), got err=%v", err)
	}

	// Corrupt envelope bytes in DB -> must NOT map to ports.ErrNotFound.
	wrapper.mu.Lock()
	wrapper.unwrapFn = nil
	wrapper.mu.Unlock()
	if err := st.store.DB().Model(&corestore.SSOState{}).
		Where("state = ?", "auth:idem:"+testAcmeAccountID+":direct-kms-key").
		Update("pending", []byte("corrupted-ciphertext")).Error; err != nil {
		t.Fatalf("corrupt pending: %v", err)
	}
	if _, err := sqlRepo.Get(acctCtx, "direct-kms-key"); err == nil || errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected non-ErrNotFound error on corrupt envelope, got err=%v", err)
	}

	// 2. End-to-end Handler backed by SQLIdempotencyRepo with faultyKeyWrapper.
	handler, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:              st.store.DB(),
		Kit:             st.kit,
		Sessions:        st.sessions,
		Enforcer:        st.enforcer,
		Auditor:         st.auditor,
		Bus:             st.bus,
		IdempotencyRepo: sqlRepo,
		Env:             "local",
		Clock:           st.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	// 2a. ChooseAccount retry during KMS outage fails closed with 503 (NOT 401).
	multiToken := readFixtureToken(t, st.root, "multi_account.jwt")
	multiLoginRaw, _ := json.Marshal(map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  multiToken,
		"nonce":     fixtureNonce,
	})
	lrec := httptest.NewRecorder()
	handler.Login(lrec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(multiLoginRaw)), gen.LoginParams{})
	if lrec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Login, got %d: %s", lrec.Code, lrec.Body.String())
	}
	var ch gen.ChooserChallenge
	if err := json.Unmarshal(lrec.Body.Bytes(), &ch); err != nil {
		t.Fatalf("unmarshal challenge: %v", err)
	}

	chooseBody, _ := json.Marshal(map[string]any{
		"chooser_ticket": ch.ChooserTicket,
		"account_id":     "acme",
	})
	chooseKey := gen.IdempotencyKey("idem-r3-kms-choose")
	c1 := httptest.NewRecorder()
	cReq1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	cReq1.Header.Set("Idempotency-Key", string(chooseKey))
	handler.ChooseAccount(c1, cReq1, gen.ChooseAccountParams{IdempotencyKey: &chooseKey})
	if c1.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial ChooseAccount, got %d: %s", c1.Code, c1.Body.String())
	}

	// Trigger KMS outage on unwrap.
	wrapper.mu.Lock()
	wrapper.unwrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
		return nil, fmt.Errorf("%w: kms rpc down", vault.ErrKMSUnavailable)
	}
	wrapper.mu.Unlock()

	c2 := httptest.NewRecorder()
	cReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	cReq2.Header.Set("Idempotency-Key", string(chooseKey))
	handler.ChooseAccount(c2, cReq2, gen.ChooseAccountParams{IdempotencyKey: &chooseKey})
	if c2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 fail-closed on ChooseAccount KMS unwrap failure (never 401), got %d: %s", c2.Code, c2.Body.String())
	}

	// Recover KMS -> retry replays the cached 200 OK session!
	wrapper.mu.Lock()
	wrapper.unwrapFn = nil
	wrapper.mu.Unlock()
	c3 := httptest.NewRecorder()
	cReq3 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	cReq3.Header.Set("Idempotency-Key", string(chooseKey))
	handler.ChooseAccount(c3, cReq3, gen.ChooseAccountParams{IdempotencyKey: &chooseKey})
	if c3.Code != http.StatusOK || c3.Body.String() != c1.Body.String() {
		t.Fatalf("expected 200 replay after KMS recovery, got %d: %s", c3.Code, c3.Body.String())
	}

	// 2b. Login retry during KMS outage fails closed with 503 and does NOT mint a duplicate session.
	goodToken := readFixtureToken(t, st.root, "good.jwt")
	goodLoginRaw, _ := json.Marshal(map[string]any{
		"auth_type": "sso",
		"idp":       "fake",
		"id_token":  goodToken,
		"nonce":     fixtureNonce,
	})
	loginKey := gen.IdempotencyKey("idem-r3-kms-login")
	l1 := httptest.NewRecorder()
	lReq1 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(goodLoginRaw))
	lReq1.Header.Set("Idempotency-Key", string(loginKey))
	handler.Login(l1, lReq1, gen.LoginParams{IdempotencyKey: &loginKey})
	if l1.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial Login, got %d: %s", l1.Code, l1.Body.String())
	}
	var sessionsBefore int64
	if err := st.store.DB().Table("sessions").Count(&sessionsBefore).Error; err != nil {
		t.Fatalf("count sessions before: %v", err)
	}

	wrapper.mu.Lock()
	wrapper.unwrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
		return nil, fmt.Errorf("%w: kms rpc down", vault.ErrKMSUnavailable)
	}
	wrapper.mu.Unlock()

	l2 := httptest.NewRecorder()
	lReq2 := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", bytes.NewReader(goodLoginRaw))
	lReq2.Header.Set("Idempotency-Key", string(loginKey))
	handler.Login(l2, lReq2, gen.LoginParams{IdempotencyKey: &loginKey})
	if l2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 fail-closed on Login KMS unwrap failure, got %d: %s", l2.Code, l2.Body.String())
	}
	var sessionsAfter int64
	if err := st.store.DB().Table("sessions").Count(&sessionsAfter).Error; err != nil {
		t.Fatalf("count sessions after: %v", err)
	}
	if sessionsAfter != sessionsBefore {
		t.Fatalf("expected no duplicate session minted during KMS outage (before=%d after=%d)", sessionsBefore, sessionsAfter)
	}

	// 2c. Logout retry via httpx.IdempotencyMiddleware fails closed with 503 (and 500 on unknown key version)
	// WITHOUT invoking logoutOnce or publishing a duplicate session.revoked event.
	wrapper.mu.Lock()
	wrapper.unwrapFn = nil
	wrapper.mu.Unlock()

	var loginSess gen.Session
	if err := json.Unmarshal(l1.Body.Bytes(), &loginSess); err != nil {
		t.Fatalf("unmarshal login session: %v", err)
	}
	logoutKey := gen.IdempotencyKey("idem-r3-kms-logout")
	callLogout := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", string(logoutKey))
		reqCtx := authzenforcer.WithPrincipal(req.Context(), authzenforcer.Principal{
			Subject:     "user:" + testOwnerAcmeID,
			AccountID:   testAcmeAccountID,
			AccountSlug: "acme",
			UserID:      testOwnerAcmeID,
			SessionID:   *loginSess.SessionId,
		})
		reqCtx = ports.WithAccount(reqCtx, testAcmeAccountID)
		req = req.WithContext(reqCtx)
		rec := httptest.NewRecorder()
		handler.Logout(rec, req, gen.LogoutParams{IdempotencyKey: &logoutKey})
		return rec
	}

	lo1 := callLogout()
	if lo1.Code != http.StatusOK {
		t.Fatalf("expected 200 on initial Logout, got %d: %s", lo1.Code, lo1.Body.String())
	}
	eventsBefore := len(st.bus.Published(string(gen.EventTypeSessionRevoked)))

	wrapper.mu.Lock()
	wrapper.unwrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
		return nil, fmt.Errorf("%w: kms rpc down", vault.ErrKMSUnavailable)
	}
	wrapper.mu.Unlock()

	lo2 := callLogout()
	if lo2.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 fail-closed on Logout KMS unwrap failure, got %d: %s", lo2.Code, lo2.Body.String())
	}

	wrapper.mu.Lock()
	wrapper.unwrapFn = func(context.Context, string, []byte, []byte) ([]byte, error) {
		return nil, errors.New("vault: unknown key version v99")
	}
	wrapper.mu.Unlock()

	lo3 := callLogout()
	if lo3.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500 fail-closed on Logout unknown key version, got %d: %s", lo3.Code, lo3.Body.String())
	}

	if eventsAfter := len(st.bus.Published(string(gen.EventTypeSessionRevoked))); eventsAfter != eventsBefore {
		t.Fatalf("expected no duplicate session.revoked events during Logout unwrap failures (before=%d after=%d)", eventsBefore, eventsAfter)
	}
}
