package password_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/ttec-digital-humanify/ssokit/provider"
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	passwordauth "github.com/hugo-ai/hugo/internal/auth/password"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	authtoken "github.com/hugo-ai/hugo/internal/auth/token"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	testAcctAcmeID   = "01J0000000000000000000ACME"
	testAcctBetaID   = "01J0000000000000000000BETA"
	testUserOwnerID  = "01J000000000000000000OWNER"
	testUserMultiID  = "01J000000000000000000MULTI"
	testUserNoCredID = "01J00000000000000000NOCRED"
	testUserSusID    = "01J0000000000000000SUSPEND"
)

type fixedClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fixedClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fixedClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.Now().Add(d)
	return ch
}

func (c *fixedClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type logRecord struct {
	Level slog.Level
	Msg   string
	Attrs map[string]string
}

type captureLogHandler struct {
	mu      sync.Mutex
	records []logRecord
}

func (h *captureLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *captureLogHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	attrs := make(map[string]string)
	r.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	h.records = append(h.records, logRecord{Level: r.Level, Msg: r.Message, Attrs: attrs})
	return nil
}
func (h *captureLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *captureLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *captureLogHandler) snapshot() []logRecord {
	h.mu.Lock()
	defer h.mu.Unlock()
	cp := make([]logRecord, len(h.records))
	copy(cp, h.records)
	return cp
}

type staticAuthorizer struct {
	allow bool
	calls []string
}

func (a *staticAuthorizer) Enforce(_ context.Context, sub, dom, obj, act string) (bool, error) {
	a.calls = append(a.calls, sub+"|"+dom+"|"+obj+"|"+act)
	return a.allow, nil
}

type testEnv struct {
	store    *corestore.Store
	db       *gorm.DB
	sessions *authweb.SessionService
	webH     *authweb.Handler
	pwH      *passwordauth.Handler
	router   http.Handler
	clk      *fixedClock
	logs     *captureLogHandler
	authz    *staticAuthorizer
}

func newTestSigningKeyHex(t *testing.T) string {
	t.Helper()
	var seed [32]byte
	if _, err := rand.Read(seed[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	return hex.EncodeToString(seed[:])
}

func newTestKeyRing(t *testing.T) *vault.LocalKeyRing {
	t.Helper()
	var key [32]byte
	if _, err := rand.Read(key[:]); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": key[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	return ring
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func newTestEnv(t *testing.T, authzAllow bool) *testEnv {
	t.Helper()
	ctx := context.Background()

	store, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: ":memory:"})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := corestore.MigrateSQLite(ctx, store.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if err := passwordauth.EnsureSchema(ctx, store.DB()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if err := store.DB().Exec(`CREATE TABLE IF NOT EXISTS audit_events (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		at DATETIME NOT NULL,
		actor TEXT NOT NULL,
		bot_id TEXT,
		run_id TEXT,
		action TEXT NOT NULL,
		kind TEXT,
		target TEXT,
		rule_id TEXT,
		outcome TEXT NOT NULL,
		hash_prev TEXT NOT NULL,
		hash TEXT NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create audit_events: %v", err)
	}

	clk := &fixedClock{now: time.Date(2026, 12, 13, 14, 0, 0, 0, time.UTC)}
	logs := &captureLogHandler{}
	logger := slog.New(logs)

	ring := newTestKeyRing(t)
	stateStore, err := authproviders.NewStateStoreFromCore(
		store,
		ring,
		authproviders.WithStateClock(clk),
		authproviders.WithStateLogger(logger),
	)
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}
	secrets := secretsenv.New()
	provStore, err := authproviders.NewStore(store.DB(), secrets, authproviders.WithLogger(logger))
	if err != nil {
		t.Fatalf("authproviders.NewStore: %v", err)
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
	authKit, err := kit.New(kit.Config{
		Providers: provStore,
		States:    stateStore,
		Secrets:   provStore.SecretResolver(),
		Directory: dir,
		Policy:    scopePolicy.PolicyFunc(),
		NewID:     directory.NewID,
		Now:       clk.Now,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:         store.DB(),
		SigningKey: newTestSigningKeyHex(t),
		Env:        "local",
		Issuer:     "https://hugo.localtest.me",
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	webH, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:      authKit,
		Parties:  provider.Parties(provStore),
		Sessions: sessions,
		BaseURL:  "https://hugo.localtest.me",
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("authweb.NewHandler: %v", err)
	}

	az := &staticAuthorizer{allow: authzAllow}
	pwH, err := passwordauth.NewHandler(passwordauth.HandlerConfig{
		DB:               store.DB(),
		Sessions:         sessions,
		Authorizer:       az,
		Clock:            clk,
		Logger:           logger,
		IPRateLimiter:    passwordauth.NewRateLimiter(50, 5*time.Minute, clk),
		IdentRateLimiter: passwordauth.NewRateLimiter(20, 5*time.Minute, clk),
	})
	if err != nil {
		t.Fatalf("passwordauth.NewHandler: %v", err)
	}

	for _, a := range []corestore.Account{
		{ID: testAcctAcmeID, Slug: "acme", Name: "Acme Corp"},
		{ID: testAcctBetaID, Slug: "beta", Name: "Beta LLC"},
	} {
		if err := store.DB().Create(&a).Error; err != nil {
			t.Fatalf("seed account: %v", err)
		}
	}

	ownerName := "Alice Owner"
	multiName := "Multi Tenant"
	noCredName := "SSO Only"
	susName := "Suspended User"
	for _, u := range []corestore.User{
		{ID: testUserOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, Status: "active"},
		{ID: testUserMultiID, Email: "multi@acme.test", DisplayName: &multiName, Status: "active"},
		{ID: testUserNoCredID, Email: "sso@acme.test", DisplayName: &noCredName, Status: "active"},
		{ID: testUserSusID, Email: "suspended@acme.test", DisplayName: &susName, Status: "suspended"},
	} {
		if err := store.DB().Create(&u).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	for _, m := range []corestore.Membership{
		{ID: "01J000000000000000000MEM01", AccountID: testAcctAcmeID, UserID: testUserOwnerID},
		{ID: "01J000000000000000000MEM02", AccountID: testAcctAcmeID, UserID: testUserMultiID},
		{ID: "01J000000000000000000MEM03", AccountID: testAcctBetaID, UserID: testUserMultiID},
		{ID: "01J000000000000000000MEM04", AccountID: testAcctAcmeID, UserID: testUserNoCredID},
		{ID: "01J000000000000000000MEM05", AccountID: testAcctAcmeID, UserID: testUserSusID},
	} {
		if err := store.DB().Create(&m).Error; err != nil {
			t.Fatalf("seed membership: %v", err)
		}
	}

	ownerHash, err := passwordauth.HashPassword("CorrectHorse!2026")
	if err != nil {
		t.Fatalf("HashPassword owner: %v", err)
	}
	multiHash, err := passwordauth.HashPassword("MultiAccount!2026")
	if err != nil {
		t.Fatalf("HashPassword multi: %v", err)
	}
	susHash, err := passwordauth.HashPassword("SuspendedPass!2026")
	if err != nil {
		t.Fatalf("HashPassword sus: %v", err)
	}

	ownerUser := "owner"
	multiUser := "multi"
	susUser := "suspended"
	for _, c := range []passwordauth.Credential{
		{UserID: testUserOwnerID, Username: &ownerUser, PasswordHash: ownerHash, MustChangePassword: true, CreatedAt: clk.Now(), UpdatedAt: clk.Now()},
		{UserID: testUserMultiID, Username: &multiUser, PasswordHash: multiHash, CreatedAt: clk.Now(), UpdatedAt: clk.Now()},
		{UserID: testUserSusID, Username: &susUser, PasswordHash: susHash, CreatedAt: clk.Now(), UpdatedAt: clk.Now()},
	} {
		if err := store.DB().Create(&c).Error; err != nil {
			t.Fatalf("seed credential: %v", err)
		}
	}

	tokenH, err := authtoken.NewHandler(authtoken.HandlerConfig{
		DB:       store.DB(),
		Kit:      authKit,
		Sessions: sessions,
		Env:      "local",
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("authtoken.NewHandler: %v", err)
	}

	r := chi.NewRouter()
	srv := passwordauth.WrapServer(authtoken.WrapServer(authweb.WrapServer(gen.Unimplemented{}, webH), tokenH), pwH)
	gen.HandlerFromMux(srv, r)

	return &testEnv{
		store:    store,
		db:       store.DB(),
		sessions: sessions,
		webH:     webH,
		pwH:      pwH,
		router:   r,
		clk:      clk,
		logs:     logs,
		authz:    az,
	}
}

func TestAC1_HashAndVerifyArgon2id(t *testing.T) {
	hash, err := passwordauth.HashPassword("SuperSecret!2026")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if !strings.HasPrefix(hash, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Fatalf("unexpected hash prefix: %q", hash)
	}

	ok, err := passwordauth.VerifyPassword("SuperSecret!2026", hash)
	if err != nil || !ok {
		t.Fatalf("expected VerifyPassword=true, got ok=%v err=%v", ok, err)
	}

	ok, err = passwordauth.VerifyPassword("WrongPassword!2026", hash)
	if err != nil || ok {
		t.Fatalf("expected VerifyPassword=false, got ok=%v err=%v", ok, err)
	}

	if _, err := passwordauth.VerifyPassword("anything", "$bcrypt$not-argon2"); !errors.Is(err, passwordauth.ErrInvalidHashFormat) {
		t.Fatalf("expected ErrInvalidHashFormat, got %v", err)
	}

	if err := passwordauth.ValidateNewPassword("short123"); !errors.Is(err, passwordauth.ErrPasswordTooShort) {
		t.Fatalf("expected ErrPasswordTooShort, got %v", err)
	}
	if err := passwordauth.ValidateNewPassword(strings.Repeat("a", 129)); !errors.Is(err, passwordauth.ErrPasswordTooLong) {
		t.Fatalf("expected ErrPasswordTooLong, got %v", err)
	}
	if err := passwordauth.ValidateNewPassword("ValidLength12"); err != nil {
		t.Fatalf("unexpected ValidateNewPassword error: %v", err)
	}
}

func TestAC2_PasswordLoginByUsernameAndEmailIssuesSessionAndCookie(t *testing.T) {
	env := newTestEnv(t, true)

	for _, ident := range []string{"owner", "OWNER", "owner@acme.test", "  OWNER@ACME.TEST "} {
		body, _ := json.Marshal(gen.PasswordLoginRequest{
			Identifier: ident,
			Password:   "CorrectHorse!2026",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-Proto", "https")
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("identifier=%q status=%d body=%s", ident, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control=%q, want no-store", got)
		}
		if rec.Header().Get("X-Hugo-Version") == "" || rec.Header().Get("X-Hugo-Commit") == "" {
			t.Fatalf("missing version headers: version=%q commit=%q", rec.Header().Get("X-Hugo-Version"), rec.Header().Get("X-Hugo-Commit"))
		}

		var sess gen.Session
		if err := json.Unmarshal(rec.Body.Bytes(), &sess); err != nil {
			t.Fatalf("decode session: %v", err)
		}
		if deref(sess.AccessToken) == "" || deref(sess.RefreshToken) == "" {
			t.Fatalf("missing tokens in session: %+v", sess)
		}
		if deref(sess.AccountId) != testAcctAcmeID || deref(sess.UserId) != testUserOwnerID {
			t.Fatalf("unexpected session ids: account=%s user=%s", deref(sess.AccountId), deref(sess.UserId))
		}

		var refreshCookie *http.Cookie
		for _, c := range rec.Result().Cookies() {
			if c.Name == authweb.RefreshCookieName {
				refreshCookie = c
			}
		}
		if refreshCookie == nil {
			t.Fatalf("missing %s cookie", authweb.RefreshCookieName)
		}
		if !refreshCookie.HttpOnly || !refreshCookie.Secure || refreshCookie.Path != "/api/v1/auth" || refreshCookie.Value != *sess.RefreshToken {
			t.Fatalf("unexpected refresh cookie: %+v", refreshCookie)
		}

		refReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/refresh", nil)
		refReq.AddCookie(refreshCookie)
		refRec := httptest.NewRecorder()
		env.router.ServeHTTP(refRec, refReq)
		if refRec.Code != http.StatusOK {
			t.Fatalf("POST /api/v1/auth/refresh failed: status=%d body=%s", refRec.Code, refRec.Body.String())
		}
	}
}

func TestAC3_Uniform401RefusalAndSecretFreeInfoLogging(t *testing.T) {
	env := newTestEnv(t, true)

	cases := []struct {
		name       string
		identifier string
		password   string
	}{
		{"wrong_password", "owner@acme.test", "DefinitelyWrong!99"},
		{"unknown_user", "ghost@nowhere.test", "CorrectHorse!2026"},
		{"suspended_user", "suspended@acme.test", "SuspendedPass!2026"},
		{"no_password_credential", "sso@acme.test", "AnyPassword!2026"},
	}

	var firstBody string
	for i, tc := range cases {
		body, _ := json.Marshal(gen.PasswordLoginRequest{
			Identifier: tc.identifier,
			Password:   tc.password,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)

		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status=%d want 401 body=%s", tc.name, rec.Code, rec.Body.String())
		}
		if i == 0 {
			firstBody = rec.Body.String()
		} else if rec.Body.String() != firstBody {
			t.Fatalf("%s: refusal body diverged:\ngot:  %s\nwant: %s", tc.name, rec.Body.String(), firstBody)
		}
	}

	forbidden := []string{
		"owner@acme.test", "ghost@nowhere.test", "suspended@acme.test", "sso@acme.test",
		"DefinitelyWrong!99", "CorrectHorse!2026", "SuspendedPass!2026", "AnyPassword!2026",
		"$argon2id$",
	}
	records := env.logs.snapshot()
	if len(records) == 0 {
		t.Fatalf("expected structured log entries")
	}
	for _, r := range records {
		if r.Msg != passwordauth.LogEventName {
			continue
		}
		if r.Level != slog.LevelInfo {
			t.Fatalf("auth refusal logged at %v, want INFO", r.Level)
		}
		for k, v := range r.Attrs {
			for _, secret := range forbidden {
				if strings.Contains(k, secret) || strings.Contains(v, secret) {
					t.Fatalf("log attr %s=%q leaked forbidden value %q", k, v, secret)
				}
			}
		}
	}
}

func TestAC4_MultiAccountReturns202ChooserAndChooseAccountCompletes(t *testing.T) {
	env := newTestEnv(t, true)

	body, _ := json.Marshal(gen.PasswordLoginRequest{
		Identifier: "multi",
		Password:   "MultiAccount!2026",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d want 202 body=%s", rec.Code, rec.Body.String())
	}
	var challenge gen.ChooserChallenge
	if err := json.Unmarshal(rec.Body.Bytes(), &challenge); err != nil {
		t.Fatalf("decode ChooserChallenge: %v", err)
	}
	if challenge.ChooserTicket == "" || len(challenge.Accounts) != 2 {
		t.Fatalf("unexpected chooser challenge: %+v", challenge)
	}

	acctBeta := testAcctBetaID
	chooseBody, _ := json.Marshal(gen.ChooseAccountRequest{
		ChooserTicket: &challenge.ChooserTicket,
		AccountId:     &acctBeta,
	})
	chooseReq := httptest.NewRequest(http.MethodPost, "/api/v1/auth/choose-account", bytes.NewReader(chooseBody))
	chooseReq.Header.Set("Content-Type", "application/json")
	chooseRec := httptest.NewRecorder()
	env.router.ServeHTTP(chooseRec, chooseReq)

	if chooseRec.Code != http.StatusOK {
		t.Fatalf("choose-account status=%d body=%s", chooseRec.Code, chooseRec.Body.String())
	}
	var sess gen.Session
	if err := json.Unmarshal(chooseRec.Body.Bytes(), &sess); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if deref(sess.AccountId) != testAcctBetaID || deref(sess.UserId) != testUserMultiID {
		t.Fatalf("unexpected chosen session: %+v", sess)
	}
}

func TestAC5_RateLimitingReturns429(t *testing.T) {
	env := newTestEnv(t, true)
	strictH, err := passwordauth.NewHandler(passwordauth.HandlerConfig{
		DB:               env.db,
		Sessions:         env.sessions,
		Clock:            env.clk,
		IPRateLimiter:    passwordauth.NewRateLimiter(10, 5*time.Minute, env.clk),
		IdentRateLimiter: passwordauth.NewRateLimiter(2, 5*time.Minute, env.clk),
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	for i := 0; i < 3; i++ {
		body, _ := json.Marshal(gen.PasswordLoginRequest{
			Identifier: "owner@acme.test",
			Password:   "WrongPassword!2026",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(body))
		req.RemoteAddr = "198.51.100.42:12345"
		rec := httptest.NewRecorder()
		strictH.PasswordLogin(rec, req)
		if i < 2 && rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: status=%d want 401", i, rec.Code)
		}
		if i == 2 && (rec.Code != http.StatusTooManyRequests || !strings.Contains(strings.ToLower(rec.Body.String()), "rate_limited")) {
			t.Fatalf("attempt 2: status=%d body=%s want 429 rate_limited", rec.Code, rec.Body.String())
		}
	}

	env.clk.Advance(6 * time.Minute)
	body, _ := json.Marshal(gen.PasswordLoginRequest{
		Identifier: "owner@acme.test",
		Password:   "CorrectHorse!2026",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(body))
	req.RemoteAddr = "198.51.100.42:12345"
	rec := httptest.NewRecorder()
	strictH.PasswordLogin(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("after window reset: status=%d want 200 body=%s", rec.Code, rec.Body.String())
	}
}

func TestAC6_ChangeMyPassword_AuthzRotationAuditAndFirstTimeSet(t *testing.T) {
	env := newTestEnv(t, true)
	req := httptest.NewRequest(http.MethodPut, "/api/v1/me/password", strings.NewReader(`{"new_password":"BrandNewSecret!2026"}`))
	rec := httptest.NewRecorder()
	env.pwH.ChangeMyPassword(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d want 401", rec.Code)
	}

	deniedEnv := newTestEnv(t, false)
	deniedReq := httptest.NewRequest(http.MethodPut, "/api/v1/me/password", strings.NewReader(`{"new_password":"BrandNewSecret!2026"}`))
	deniedReq = deniedReq.WithContext(authzenforcer.WithPrincipal(deniedReq.Context(), authzenforcer.Principal{
		Subject:   "user:" + testUserOwnerID,
		UserID:    testUserOwnerID,
		AccountID: testAcctAcmeID,
	}))
	deniedRec := httptest.NewRecorder()
	deniedEnv.pwH.ChangeMyPassword(deniedRec, deniedReq)
	if deniedRec.Code != http.StatusForbidden {
		t.Fatalf("denied status=%d want 403", deniedRec.Code)
	}
	wantCall := "user:" + testUserOwnerID + "|acct:" + testAcctAcmeID + "|profile|write"
	if len(deniedEnv.authz.calls) != 1 || deniedEnv.authz.calls[0] != wantCall {
		t.Fatalf("authz calls=%v want [%s]", deniedEnv.authz.calls, wantCall)
	}

	ownerCtx := authzenforcer.WithPrincipal(context.Background(), authzenforcer.Principal{
		Subject:   "user:" + testUserOwnerID,
		UserID:    testUserOwnerID,
		AccountID: testAcctAcmeID,
	})
	shortReq := httptest.NewRequest(http.MethodPut, "/api/v1/me/password", strings.NewReader(`{"current_password":"CorrectHorse!2026","new_password":"short"}`)).WithContext(ownerCtx)
	shortRec := httptest.NewRecorder()
	env.pwH.ChangeMyPassword(shortRec, shortReq)
	if shortRec.Code != http.StatusUnprocessableEntity || !strings.Contains(shortRec.Body.String(), "/new_password") {
		t.Fatalf("short password status=%d body=%s", shortRec.Code, shortRec.Body.String())
	}

	wrongCurReq := httptest.NewRequest(http.MethodPut, "/api/v1/me/password", strings.NewReader(`{"current_password":"NopeWrong!2026","new_password":"RotatedPassword!2026"}`)).WithContext(ownerCtx)
	wrongCurRec := httptest.NewRecorder()
	env.pwH.ChangeMyPassword(wrongCurRec, wrongCurReq)
	if wrongCurRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong current_password status=%d want 401", wrongCurRec.Code)
	}

	okReq := httptest.NewRequest(http.MethodPut, "/api/v1/me/password", strings.NewReader(`{"current_password":"CorrectHorse!2026","new_password":"RotatedPassword!2026"}`)).WithContext(ownerCtx)
	okRec := httptest.NewRecorder()
	env.pwH.ChangeMyPassword(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("rotation status=%d body=%s", okRec.Code, okRec.Body.String())
	}

	var updated gen.PasswordUpdated
	if err := json.Unmarshal(okRec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode PasswordUpdated: %v", err)
	}
	if !updated.Updated || updated.MustChangePassword {
		t.Fatalf("unexpected PasswordUpdated: %+v", updated)
	}

	oldBody, _ := json.Marshal(gen.PasswordLoginRequest{Identifier: "owner", Password: "CorrectHorse!2026"})
	oldRec := httptest.NewRecorder()
	env.router.ServeHTTP(oldRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(oldBody)))
	if oldRec.Code != http.StatusUnauthorized {
		t.Fatalf("old password must fail, got %d", oldRec.Code)
	}

	newBody, _ := json.Marshal(gen.PasswordLoginRequest{Identifier: "owner", Password: "RotatedPassword!2026"})
	newRec := httptest.NewRecorder()
	env.router.ServeHTTP(newRec, httptest.NewRequest(http.MethodPost, "/api/v1/auth/password/login", bytes.NewReader(newBody)))
	if newRec.Code != http.StatusOK {
		t.Fatalf("new password must succeed, got %d body=%s", newRec.Code, newRec.Body.String())
	}

	ssoCtx := authzenforcer.WithPrincipal(context.Background(), authzenforcer.Principal{
		Subject:   "user:" + testUserNoCredID,
		UserID:    testUserNoCredID,
		AccountID: testAcctAcmeID,
	})
	firstSetReq := httptest.NewRequest(http.MethodPut, "/api/v1/me/password", strings.NewReader(`{"new_password":"FirstTimePass!2026"}`)).WithContext(ssoCtx)
	firstSetRec := httptest.NewRecorder()
	env.pwH.ChangeMyPassword(firstSetRec, firstSetReq)
	if firstSetRec.Code != http.StatusOK {
		t.Fatalf("first-time set status=%d body=%s", firstSetRec.Code, firstSetRec.Body.String())
	}

	appStore, err := approvals.OpenGORM(env.db)
	if err != nil {
		t.Fatalf("approvals.New: %v", err)
	}
	if err := appStore.AuditChain().Verify(context.Background(), testAcctAcmeID); err != nil {
		t.Fatalf("AuditChain.Verify: %v", err)
	}
	var auditCount int64
	if err := env.db.Table("audit_events").Where("account_id = ?", testAcctAcmeID).Count(&auditCount).Error; err != nil {
		t.Fatalf("count audit_events: %v", err)
	}
	if auditCount != 2 {
		t.Fatalf("audit count=%d want 2", auditCount)
	}
}

func TestAC7_WireAppRegistersHandlerOnApp(t *testing.T) {
	env := newTestEnv(t, true)
	a := &app.App{
		Config: app.Config{Role: app.RoleAPI},
		Repos:  app.NewRepos(),
		Clock:  ports.RealClock{},
		Logger: slog.New(slog.DiscardHandler),
	}
	a.Repos.Register("core.store", env.store)
	a.Repos.Register("auth.web.sessions", env.sessions)
	a.Repos.Register("authz.enforcer", env.authz)

	passwordauth.WireApp(a)

	if raw, ok := a.Repos.Lookup(passwordauth.RepoKeyHandler); !ok || raw == nil {
		t.Fatalf("expected %s to be registered", passwordauth.RepoKeyHandler)
	}
	if a.Server == nil {
		t.Fatalf("expected a.Server to be wrapped")
	}
}

func signTestRS256JWT(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	hdrJSON, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	if err != nil {
		t.Fatalf("marshal jwt header: %v", err)
	}
	bodyJSON, err := json.Marshal(claims)
	if err != nil {
		t.Fatalf("marshal jwt claims: %v", err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(bodyJSON)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("rsa.SignPKCS1v15: %v", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestAC8_GoogleOIDCCloudCallbackRedirectToRootAndRefresh(t *testing.T) {
	ctx := context.Background()
	const (
		cloudBaseURL     = "https://hugoai.smldev.net"
		realGoogleClient = "358682625795-mat97iqmpfq3lq790re44ic8l42v4c6d.apps.googleusercontent.com"
		realGoogleSecret = "GOCSPX-test-cloud-google-secret-value"
	)

	idpKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}

	var idpURL string
	var capturedNonce string
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                idpURL,
				"authorization_endpoint":                idpURL + "/authorize",
				"token_endpoint":                        idpURL + "/token",
				"jwks_uri":                              idpURL + "/jwks",
				"userinfo_endpoint":                     idpURL + "/userinfo",
				"id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/jwks":
			n := base64.RawURLEncoding.EncodeToString(idpKey.PublicKey.N.Bytes())
			e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(idpKey.PublicKey.E)).Bytes())
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA", "kid": "google-k1", "use": "sig", "alg": "RS256", "n": n, "e": e,
				}},
			})
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Errorf("ParseForm: %v", err)
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if got := r.FormValue("redirect_uri"); got != cloudBaseURL+"/api/v1/auth/sso/callback" {
				t.Errorf("token redirect_uri=%q want %q", got, cloudBaseURL+"/api/v1/auth/sso/callback")
			}
			signed := signTestRS256JWT(t, idpKey, "google-k1", map[string]any{
				"iss":            idpURL,
				"sub":            "google-sub-owner-123",
				"aud":            realGoogleClient,
				"exp":            time.Now().Add(10 * time.Minute).Unix(),
				"iat":            time.Now().Unix(),
				"nonce":          capturedNonce,
				"email":          "owner@acme.test",
				"email_verified": true,
				"name":           "Alice Owner",
			})
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "google-access-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
				"id_token":     signed,
			})
		case "/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sub":            "google-sub-owner-123",
				"email":          "owner@acme.test",
				"email_verified": true,
				"name":           "Alice Owner",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer idpSrv.Close()
	idpURL = idpSrv.URL

	store, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: ":memory:"})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	if err := corestore.MigrateSQLite(ctx, store.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if err := store.DB().Exec(`CREATE TABLE IF NOT EXISTS audit_events (
		id TEXT PRIMARY KEY,
		account_id TEXT NOT NULL,
		at DATETIME NOT NULL,
		actor TEXT NOT NULL,
		bot_id TEXT,
		run_id TEXT,
		action TEXT NOT NULL,
		kind TEXT,
		target TEXT,
		rule_id TEXT,
		outcome TEXT NOT NULL,
		hash_prev TEXT NOT NULL,
		hash TEXT NOT NULL
	)`).Error; err != nil {
		t.Fatalf("create audit_events: %v", err)
	}

	if err := store.DB().Create(&corestore.Account{ID: testAcctAcmeID, Slug: "acme", Name: "Acme Corp"}).Error; err != nil {
		t.Fatalf("seed account: %v", err)
	}
	ownerName := "Alice Owner"
	if err := store.DB().Create(&corestore.User{ID: testUserOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active"}).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := store.DB().Create(&corestore.Membership{ID: "01J000000000000000000MEM01", AccountID: testAcctAcmeID, UserID: testUserOwnerID}).Error; err != nil {
		t.Fatalf("seed membership: %v", err)
	}

	cbLogs := &captureLogHandler{}
	logger := slog.New(cbLogs)
	ring := newTestKeyRing(t)
	stateStore, err := authproviders.NewStateStoreFromCore(
		store,
		ring,
		authproviders.WithStateClock(ports.RealClock{}),
		authproviders.WithStateLogger(logger),
	)
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}
	secrets := secretsenv.New(secretsenv.WithDefaults(map[string]string{
		"HUGO_GOOGLE_OIDC_CLIENT_SECRET": realGoogleSecret,
	}))
	provStore, err := authproviders.NewStore(store.DB(), secrets, authproviders.WithLogger(logger))
	if err != nil {
		t.Fatalf("authproviders.NewStore: %v", err)
	}

	// Seed Google OIDC provider with redirect_uris:
	// ["https://hugoai.smldev.net/api/v1/auth/sso/callback", "https://hugoai.smldev.net/"]
	acctCtx := ports.WithAccount(ctx, testAcctAcmeID)
	if _, err := provStore.Put(acctCtx, provider.Provider{
		ID:        corestore.NewULID(),
		Org:       testAcctAcmeID,
		IDP:       "google",
		Issuer:    idpURL,
		ClientID:  realGoogleClient,
		SecretRef: "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		Scopes:    []string{"openid", "email", "profile"},
		RedirectURIs: []string{
			cloudBaseURL + authweb.CallbackPath,
			cloudBaseURL + "/",
		},
		Enabled: true,
	}); err != nil {
		t.Fatalf("provStore.Put: %v", err)
	}

	dir, err := directory.New(directory.Config{
		DB:     store.DB(),
		Clock:  ports.RealClock{},
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopePolicy, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("DefaultScopePolicy: %v", err)
	}
	authKit, err := kit.New(kit.Config{
		Providers:  provStore,
		States:     stateStore,
		Secrets:    provStore.SecretResolver(),
		Directory:  dir,
		Policy:     scopePolicy.PolicyFunc(),
		HTTPClient: idpSrv.Client(),
		NewID:      directory.NewID,
		Now:        ports.RealClock{}.Now,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:         store.DB(),
		SigningKey: newTestSigningKeyHex(t),
		Env:        "dev",
		Issuer:     cloudBaseURL,
		Clock:      ports.RealClock{},
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	webH, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:      authKit,
		Parties:  provider.Parties(provStore),
		Sessions: sessions,
		BaseURL:  cloudBaseURL,
		Clock:    ports.RealClock{},
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("authweb.NewHandler: %v", err)
	}

	r := chi.NewRouter()
	gen.HandlerFromMux(authweb.WrapServer(gen.Unimplemented{}, webH), r)
	apiSrv := httptest.NewServer(r)
	defer apiSrv.Close()

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatalf("cookiejar.New: %v", err)
	}
	browser := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Step 1: SsoStart with return_to=https://hugoai.smldev.net/
	startURL := apiSrv.URL + "/api/v1/auth/sso/start?idp=google&return_to=" + url.QueryEscape(cloudBaseURL+"/")
	startResp, err := browser.Get(startURL)
	if err != nil {
		t.Fatalf("GET sso/start: %v", err)
	}
	defer func() { _ = startResp.Body.Close() }()
	if startResp.StatusCode != http.StatusFound {
		t.Fatalf("sso/start status=%d want 302", startResp.StatusCode)
	}

	authLoc, err := url.Parse(startResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse authorize Location: %v", err)
	}
	if got := authLoc.Query().Get("redirect_uri"); got != cloudBaseURL+"/api/v1/auth/sso/callback" {
		t.Fatalf("authorize redirect_uri=%q want %q", got, cloudBaseURL+"/api/v1/auth/sso/callback")
	}
	capturedNonce = authLoc.Query().Get("nonce")
	state := authLoc.Query().Get("state")
	if state == "" {
		t.Fatalf("missing state param on authorize URL")
	}

	// Step 2: SsoCallback receives code+state from Google and 302-redirects to https://hugoai.smldev.net/ with hugo_refresh cookie.
	cbURL := apiSrv.URL + "/api/v1/auth/sso/callback?code=auth-code-xyz&state=" + url.QueryEscape(state)
	cbReq, err := http.NewRequest(http.MethodGet, cbURL, nil)
	if err != nil {
		t.Fatalf("NewRequest callback: %v", err)
	}
	cbReq.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8")
	for _, c := range startResp.Cookies() {
		cbReq.AddCookie(c)
	}
	cbResp, err := browser.Do(cbReq)
	if err != nil {
		t.Fatalf("GET sso/callback: %v", err)
	}
	defer func() { _ = cbResp.Body.Close() }()
	if cbResp.StatusCode != http.StatusFound {
		raw, _ := io.ReadAll(cbResp.Body)
		t.Fatalf("sso/callback status=%d want 302 body=%s logs=%+v", cbResp.StatusCode, string(raw), cbLogs.snapshot())
	}
	if got := cbResp.Header.Get("Location"); got != cloudBaseURL+"/" {
		t.Fatalf("sso/callback Location=%q want %q", got, cloudBaseURL+"/")
	}

	var refreshCookie *http.Cookie
	for _, c := range cbResp.Cookies() {
		if c.Name == authweb.RefreshCookieName && c.Value != "" {
			refreshCookie = c
		}
	}
	if refreshCookie == nil || !refreshCookie.HttpOnly {
		t.Fatalf("expected HttpOnly %s cookie from callback, got %+v", authweb.RefreshCookieName, refreshCookie)
	}

	// Step 3: <WebAppShell /> boots at <BASE_URL>/, gets 401 on GET /api/v1/me,
	// and automatically calls POST /api/v1/auth/refresh with hugo_refresh cookie.
	refReq, err := http.NewRequest(http.MethodPost, apiSrv.URL+"/api/v1/auth/refresh", nil)
	if err != nil {
		t.Fatalf("NewRequest refresh: %v", err)
	}
	refReq.AddCookie(refreshCookie)
	refResp, err := browser.Do(refReq)
	if err != nil {
		t.Fatalf("POST auth/refresh: %v", err)
	}
	defer func() { _ = refResp.Body.Close() }()
	if refResp.StatusCode != http.StatusOK {
		t.Fatalf("POST auth/refresh status=%d want 200", refResp.StatusCode)
	}

	var sess gen.Session
	if err := json.NewDecoder(refResp.Body).Decode(&sess); err != nil {
		t.Fatalf("decode refreshed session: %v", err)
	}
	if deref(sess.AccessToken) == "" || deref(sess.AccountId) != testAcctAcmeID || deref(sess.UserId) != testUserOwnerID {
		t.Fatalf("unexpected refreshed session: %+v", sess)
	}
}
