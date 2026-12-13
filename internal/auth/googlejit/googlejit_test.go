// End-to-end acceptance tests for CAP-AUTH-GMAIL-JIT (TestAC1..TestAC4)
// exercising ssokit OIDC start/callback, deterministic fake Google IdP,
// verified-email JIT account+workspace+owner-grant+Casbin creation, existing
// user binding, uniform 401 invalid_credentials refusals with zero PII/token
// leakage, and GET /api/v1/auth/providers.
package googlejit_test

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
	"io"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/ttec-digital-humanify/ssokit/provider"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo-fakes/idpgoogle"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	googlejitauth "github.com/hugo-ai/hugo/internal/auth/googlejit"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	authproviders "github.com/hugo-ai/hugo/internal/auth/providers"
	authweb "github.com/hugo-ai/hugo/internal/auth/web"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/authz/grants"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	cloudauthproviders "github.com/hugo-ai/hugo/internal/cloud/api/authproviders"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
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
	testLocalUserID     = "01J00000000000000000000003"
	testClientSecret    = "fake-google-oidc-client-secret-do-not-leak"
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

func (b *syncLogBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type googleTestStack struct {
	t             *testing.T
	store         *corestore.Store
	jitStore      *googlejitstore.Store
	providerStore *authproviders.Store
	enforcer      *authzenforcer.Enforcer
	idpSrv        *httptest.Server
	apiSrv        *httptest.Server
	callbackURI   string
	landingURI    string
	logBuf        *syncLogBuffer
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", "..", ".."))
}

func newGoogleTestStack(t *testing.T, googleMeta googlejitstore.ProviderMeta) *googleTestStack {
	t.Helper()
	ctx := context.Background()
	root := repoRoot(t)
	clk := fakes.NewFakeClock(time.Now().UTC().Truncate(time.Second))

	logBuf := &syncLogBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// 1. Open SQLite corestore + audit_events + Casbin schema + 0020 googlejit schema.
	dbPath := filepath.Join(t.TempDir(), "googlejit_e2e.db")
	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		_ = botMig.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("corestore.MigrateSQLite: %v", err)
	}
	if err := googlejitstore.EnsureSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("googlejitstore.EnsureSchema: %v", err)
	}

	// Seed baseline acme & globex accounts + existing owner@acme.test + multi@acme.test + local@acme.test.
	now := clk.Now()
	for _, acct := range []corestore.Account{
		{ID: testAcmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: testGlobexAccountID, Name: "Globex", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := cs.DB().Create(&acct).Error; err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	ownerDisplay := "Acme Custom Owner"
	multiDisplay := "Multi Workspace User"
	localDisplay := "Local Password User"
	for _, u := range []corestore.User{
		{ID: testOwnerUserID, Email: "owner@acme.test", DisplayName: &ownerDisplay, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: testMultiUserID, Email: "multi@acme.test", DisplayName: &multiDisplay, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: testLocalUserID, Email: "local@acme.test", DisplayName: &localDisplay, AuthType: "local", Status: "active", CreatedAt: now},
	} {
		if err := cs.DB().Create(&u).Error; err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}
	for _, m := range []corestore.Membership{
		{ID: "01J00000000000000000000101", AccountID: testAcmeAccountID, UserID: testOwnerUserID, CreatedAt: now},
		{ID: "01J00000000000000000000102", AccountID: testAcmeAccountID, UserID: testMultiUserID, CreatedAt: now},
		{ID: "01J00000000000000000000103", AccountID: testGlobexAccountID, UserID: testMultiUserID, CreatedAt: now},
		{ID: "01J00000000000000000000104", AccountID: testAcmeAccountID, UserID: testLocalUserID, CreatedAt: now},
	} {
		if err := cs.DB().Create(&m).Error; err != nil {
			t.Fatalf("seed membership: %v", err)
		}
	}

	// 2. Load Casbin policy & Enforcer backed by the same DB.
	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("authzload.LoadDefaultGORM: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:     cs.DB(),
		Clock:  clk,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// 3. Boot deterministic fake Google IdP from fixtures/data/idp/google_users.yaml.
	googleDir, err := idpgoogle.LoadDirectory(filepath.Join(root, "fixtures", "data", "idp", "google_users.yaml"))
	if err != nil {
		t.Fatalf("LoadDirectory google_users.yaml: %v", err)
	}
	var idpHandler *idpgoogle.Handler
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idpHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(idpSrv.Close)

	idpHandler, err = idpgoogle.NewHandler(idpgoogle.Config{
		Directory: googleDir,
		Issuer:    idpSrv.URL + "/fake/idp/google",
		Audience:  "hugo-web-google",
		Now:       clk.Now,
	})
	if err != nil {
		t.Fatalf("idpgoogle.NewHandler: %v", err)
	}

	// 4. Configure secrets + auth/providers Store + encrypted StateStore.
	var rawKMSKey [32]byte
	if _, err := rand.Read(rawKMSKey[:]); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": rawKMSKey[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	stateStore, err := authproviders.NewStateStoreFromCore(
		cs,
		ring,
		authproviders.WithStateClock(clk),
		authproviders.WithStateLogger(logger),
	)
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}

	secrets := secretsenv.New(secretsenv.WithDefaults(map[string]string{
		"HUGO_GOOGLE_OIDC_CLIENT_SECRET": testClientSecret,
	}))
	provStore, err := authproviders.NewStore(cs.DB(), secrets, authproviders.WithLogger(logger))
	if err != nil {
		t.Fatalf("authproviders.NewStore: %v", err)
	}

	// 5. Boot API server placeholder so we know exact callbackURI for provider allowlist.
	var apiHandler http.Handler
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(apiSrv.Close)

	callbackURI := apiSrv.URL + authweb.CallbackPath
	landingURI := apiSrv.URL + "/"

	// Register enabled Google provider via ssokit provider store + set CAP-AUTH-GMAIL-JIT metadata.
	acctCtx := ports.WithAccount(ctx, testAcmeAccountID)
	if _, err := provStore.Put(acctCtx, provider.Provider{
		ID:           corestore.NewULID(),
		Org:          testAcmeAccountID,
		IDP:          "google",
		Issuer:       idpSrv.URL + "/fake/idp/google",
		ClientID:     "hugo-web-google",
		SecretRef:    "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		RedirectURIs: []string{callbackURI, landingURI},
		Enabled:      true,
	}); err != nil {
		t.Fatalf("provStore.Put google: %v", err)
	}

	syncer, err := grants.New(grants.Config{
		DB:       cs.DB(),
		Enforcer: enf,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("grants.New: %v", err)
	}

	jitStore, err := googlejitstore.New(
		cs.DB(),
		googlejitstore.WithGrantSyncer(syncer),
		googlejitstore.WithClock(clk),
		googlejitstore.WithLogger(logger),
	)
	if err != nil {
		t.Fatalf("googlejitstore.New: %v", err)
	}
	if err := jitStore.SetProviderMetadata(ctx, testAcmeAccountID, "google", googleMeta); err != nil {
		t.Fatalf("SetProviderMetadata: %v", err)
	}

	// 6. Wire ssokit (kit.Kit), directory, auth/web.Handler, googlejit.Service, and cloud/api/authproviders.
	dir, err := directory.New(directory.Config{DB: cs.DB(), Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopeChecker, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("DefaultScopePolicy: %v", err)
	}
	authKit, err := kit.New(kit.Config{
		Providers: provStore,
		States:    stateStore,
		Secrets:   provStore.SecretResolver(),
		Directory: dir,
		Policy:    scopeChecker.PolicyFunc(),
		Now:       clk.Now,
		NewID:     directory.NewID,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}

	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:         cs.DB(),
		SigningKey: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		Env:        "test",
		Issuer:     apiSrv.URL,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}

	jitSvc, err := googlejitauth.New(googlejitauth.Config{
		Kit:    authKit,
		Store:  jitStore,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("googlejitauth.New: %v", err)
	}

	webHandler, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:              authKit,
		Parties:          provider.Parties(provStore),
		Sessions:         sessions,
		BaseURL:          apiSrv.URL,
		Clock:            clk,
		Logger:           logger,
		CallbackResolver: jitSvc,
	})
	if err != nil {
		t.Fatalf("authweb.NewHandler: %v", err)
	}

	pubProvidersHandler, err := cloudauthproviders.NewHandler(cloudauthproviders.Config{
		Store:  jitStore,
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("cloudauthproviders.NewHandler: %v", err)
	}

	srv := cloudauthproviders.WrapServer(authweb.WrapServer(nil, webHandler), pubProvidersHandler)
	mux := chi.NewRouter()
	gen.HandlerFromMux(srv, mux)
	apiHandler = mux

	return &googleTestStack{
		t:             t,
		store:         cs,
		jitStore:      jitStore,
		providerStore: provStore,
		enforcer:      enf,
		idpSrv:        idpSrv,
		apiSrv:        apiSrv,
		callbackURI:   callbackURI,
		landingURI:    landingURI,
		logBuf:        logBuf,
	}
}

// runOIDCFlow executes GET /api/v1/auth/sso/start -> fake Google IdP /authorize -> GET /api/v1/auth/sso/callback
// and returns the final callback HTTP response.
func (s *googleTestStack) runOIDCFlow(loginHint string) (*http.Response, []byte) {
	s.t.Helper()
	jar, _ := cookiejar.New(nil)
	noRedirectClient := &http.Client{
		Jar: jar,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	startURL := s.apiSrv.URL + "/api/v1/auth/sso/start?idp=google&return_to=" +
		url.QueryEscape(s.callbackURI) + "&login_hint=" + url.QueryEscape(loginHint)
	startResp, err := noRedirectClient.Get(startURL)
	if err != nil {
		s.t.Fatalf("GET sso/start: %v", err)
	}
	defer startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(startResp.Body)
		s.t.Fatalf("sso/start status = %d, want 302; body=%s", startResp.StatusCode, string(body))
	}

	authorizeLoc := startResp.Header.Get("Location")
	authResp, err := noRedirectClient.Get(authorizeLoc)
	if err != nil {
		s.t.Fatalf("GET fake google /authorize: %v", err)
	}
	defer authResp.Body.Close()
	if authResp.StatusCode != http.StatusFound {
		body, _ := io.ReadAll(authResp.Body)
		s.t.Fatalf("fake google /authorize status = %d, want 302; body=%s", authResp.StatusCode, string(body))
	}

	cbLoc := authResp.Header.Get("Location")
	req, _ := http.NewRequest(http.MethodGet, cbLoc, nil)
	req.Header.Set("Accept", "application/json")
	cbResp, err := noRedirectClient.Do(req)
	if err != nil {
		s.t.Fatalf("GET sso/callback: %v", err)
	}
	defer cbResp.Body.Close()
	body, err := io.ReadAll(cbResp.Body)
	if err != nil {
		s.t.Fatalf("read callback body: %v", err)
	}
	return cbResp, body
}

// TestAC1: Given a net-new verified Gmail user (`newgoogle@gmail.test`, `email_verified: true`)
// and Google OIDC configured with `jit_provision: true`, when the user completes
// `/api/v1/auth/sso/start?idp=google` -> `/api/v1/auth/sso/callback`, then HUGO atomically
// creates `users`, personal `free` `accounts`, `owner` `grants` (synced to Casbin), and
// `identities` row, and returns a valid `Session` with `provisioned: true`.
func TestAC1_GoogleJITProvisionsVerifiedUserWorkspaceGrantAndSession(t *testing.T) {
	s := newGoogleTestStack(t, googlejitstore.ProviderMeta{
		ProviderPreset:   "google",
		JITProvision:     true,
		JITDefaultPlanID: "free",
	})

	resp, body := s.runOIDCFlow("newgoogle@gmail.test")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}

	var sess gen.Session
	if err := json.Unmarshal(body, &sess); err != nil {
		t.Fatalf("unmarshal Session: %v", err)
	}
	if sess.Provisioned == nil || !*sess.Provisioned {
		t.Fatalf("session.provisioned = %v, want true", sess.Provisioned)
	}
	if sess.AccessToken == nil || *sess.AccessToken == "" || sess.RefreshToken == nil || *sess.RefreshToken == "" {
		t.Fatalf("expected non-empty access_token and refresh_token")
	}
	if sess.UserId == nil || *sess.UserId == "" || sess.AccountId == nil || *sess.AccountId == "" {
		t.Fatalf("expected non-empty user_id and account_id")
	}
	if sess.Email == nil || string(*sess.Email) != "newgoogle@gmail.test" {
		t.Errorf("session.email = %v, want newgoogle@gmail.test", sess.Email)
	}
	if sess.DisplayName == nil || *sess.DisplayName != "New Google User" {
		t.Errorf("session.display_name = %v, want New Google User", sess.DisplayName)
	}

	// Verify personal free workspace created in DB.
	var acct corestore.Account
	if err := s.store.DB().Where("id = ?", *sess.AccountId).Take(&acct).Error; err != nil {
		t.Fatalf("load provisioned account: %v", err)
	}
	if acct.PlanID != "free" {
		t.Errorf("provisioned account plan_id = %q, want free", acct.PlanID)
	}

	// Verify users row profile fields populated from verified Google claims.
	var uRow struct {
		Email           string  `gorm:"column:email"`
		DisplayName     string  `gorm:"column:display_name"`
		AvatarURL       *string `gorm:"column:avatar_url"`
		Locale          *string `gorm:"column:locale"`
		EmailVerifiedAt *string `gorm:"column:email_verified_at"`
	}
	if err := s.store.DB().Table("users").
		Select("email, display_name, avatar_url, locale, email_verified_at").
		Where("id = ?", *sess.UserId).
		Take(&uRow).Error; err != nil {
		t.Fatalf("load provisioned user: %v", err)
	}
	if uRow.Email != "newgoogle@gmail.test" || uRow.DisplayName != "New Google User" {
		t.Errorf("unexpected user row: %+v", uRow)
	}
	if uRow.AvatarURL == nil || !strings.HasPrefix(*uRow.AvatarURL, "https://") {
		t.Errorf("expected https avatar_url, got %v", uRow.AvatarURL)
	}
	if uRow.Locale == nil || *uRow.Locale != "en-US" {
		t.Errorf("expected locale en-US, got %v", uRow.Locale)
	}
	if uRow.EmailVerifiedAt == nil {
		t.Errorf("expected email_verified_at to be set")
	}

	// Verify owner grant + Casbin enforcer authorization work immediately.
	var grantCount int64
	if err := s.store.DB().Table("grants").
		Where("account_id = ? AND user_id = ? AND role = 'owner' AND granted_by = 'jit:google'", *sess.AccountId, *sess.UserId).
		Count(&grantCount).Error; err != nil {
		t.Fatalf("count owner grant: %v", err)
	}
	if grantCount != 1 {
		t.Fatalf("owner grant count = %d, want 1", grantCount)
	}

	allowed, err := s.enforcer.Enforce(context.Background(), "user:"+*sess.UserId, "acct:"+*sess.AccountId, "bot", "write")
	if err != nil {
		t.Fatalf("enforcer.Enforce: %v", err)
	}
	if !allowed {
		t.Fatalf("expected Casbin enforcer to allow owner on newly provisioned personal workspace")
	}

	// Verify identities row + hash-chained sso_jit_provisioned audit event.
	idents, err := s.jitStore.ListUserIdentities(context.Background(), *sess.UserId)
	if err != nil || len(idents) != 1 {
		t.Fatalf("ListUserIdentities = (%+v, %v), want 1", idents, err)
	}
	if idents[0].Subject != "google-sub-newgoogle-001" || !idents[0].EmailVerified {
		t.Errorf("unexpected identity: %+v", idents[0])
	}

	var auditRows []approvals.AuditEvent
	if err := s.store.DB().Where("account_id = ? AND action = ?", *sess.AccountId, googlejitstore.ActionJITProvisioned).Find(&auditRows).Error; err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if len(auditRows) != 1 {
		t.Fatalf("sso_jit_provisioned audit count = %d, want 1", len(auditRows))
	}

	// Repeat login for same Gmail user must NOT duplicate user/workspace and returns provisioned=false.
	resp2, body2 := s.runOIDCFlow("newgoogle@gmail.test")
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("repeat login status = %d, want 200; body=%s", resp2.StatusCode, string(body2))
	}
	var sess2 gen.Session
	if err := json.Unmarshal(body2, &sess2); err != nil {
		t.Fatalf("unmarshal repeat Session: %v", err)
	}
	if sess2.Provisioned == nil || *sess2.Provisioned {
		t.Fatalf("repeat login provisioned = %v, want false", sess2.Provisioned)
	}
	if *sess2.UserId != *sess.UserId || *sess2.AccountId != *sess.AccountId {
		t.Fatalf("repeat login created duplicate user/account: got (%s,%s), want (%s,%s)",
			*sess2.UserId, *sess2.AccountId, *sess.UserId, *sess.AccountId)
	}
}

// TestAC2: Given an existing verified user (`owner@acme.test`), when signing in via Google OIDC,
// then no duplicate user or workspace is created, Google `(issuer, sub)` binds to `owner@acme.test`,
// and a session for `acme` is returned (`provisioned: false`). Also verifies multi-account chooser.
func TestAC2_ExistingVerifiedUserBindsGoogleWithoutDuplicate(t *testing.T) {
	s := newGoogleTestStack(t, googlejitstore.ProviderMeta{
		ProviderPreset:   "google",
		JITProvision:     true,
		JITDefaultPlanID: "free",
	})

	var usersBefore, acctsBefore int64
	_ = s.store.DB().Table("users").Count(&usersBefore)
	_ = s.store.DB().Table("accounts").Count(&acctsBefore)

	resp, body := s.runOIDCFlow("owner@acme.test")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("callback status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}

	var sess gen.Session
	if err := json.Unmarshal(body, &sess); err != nil {
		t.Fatalf("unmarshal Session: %v", err)
	}
	if sess.Provisioned == nil || *sess.Provisioned {
		t.Fatalf("session.provisioned = %v, want false", sess.Provisioned)
	}
	if sess.UserId == nil || *sess.UserId != testOwnerUserID {
		t.Fatalf("session.user_id = %v, want %s", sess.UserId, testOwnerUserID)
	}
	if sess.AccountId == nil || *sess.AccountId != testAcmeAccountID {
		t.Fatalf("session.account_id = %v, want %s", sess.AccountId, testAcmeAccountID)
	}
	if sess.AccountSlug == nil || *sess.AccountSlug != "acme" {
		t.Fatalf("session.account_slug = %v, want acme", sess.AccountSlug)
	}

	var usersAfter, acctsAfter int64
	_ = s.store.DB().Table("users").Count(&usersAfter)
	_ = s.store.DB().Table("accounts").Count(&acctsAfter)
	if usersAfter != usersBefore || acctsAfter != acctsBefore {
		t.Fatalf("duplicate user/account created: users %d->%d, accounts %d->%d",
			usersBefore, usersAfter, acctsBefore, acctsAfter)
	}

	idents, err := s.jitStore.ListUserIdentities(context.Background(), testOwnerUserID)
	if err != nil || len(idents) != 1 || idents[0].Subject != "google-sub-owner-acme" {
		t.Fatalf("expected google identity bound to owner@acme.test, got %+v (err=%v)", idents, err)
	}

	// Verify multi-account existing user returns 202 Accepted chooser challenge.
	multiResp, multiBody := s.runOIDCFlow("multi@acme.test")
	if multiResp.StatusCode != http.StatusAccepted {
		t.Fatalf("multi-account callback status = %d, want 202; body=%s", multiResp.StatusCode, string(multiBody))
	}
}

// TestAC3: Given an unverified Google email (`email_verified: false`), a disallowed email domain,
// or an unknown user on a provider with `jit_provision: false`, when `ssoCallback` runs,
// then it returns the exact canonical `401 invalid_credentials` body and logs zero email addresses or tokens.
func TestAC3_RefusalsReturnCanonical401AndLogZeroPIIOrTokens(t *testing.T) {
	t.Run("unverified_email_and_disallowed_domain", func(t *testing.T) {
		s := newGoogleTestStack(t, googlejitstore.ProviderMeta{
			ProviderPreset:      "google",
			JITProvision:        true,
			JITDefaultPlanID:    "free",
			AllowedEmailDomains: []string{"acme.test", "gmail.test"},
		})

		s.logBuf.Reset()
		rUnverified, bodyUnverified := s.runOIDCFlow("unverified@gmail.test")
		rDisallowed, bodyDisallowed := s.runOIDCFlow("disallowed@blocked.test")

		assertCanonical401(t, "unverified@gmail.test", rUnverified.StatusCode, bodyUnverified)
		assertCanonical401(t, "disallowed@blocked.test", rDisallowed.StatusCode, bodyDisallowed)

		if string(canonicalProblemKey(t, bodyUnverified)) != string(canonicalProblemKey(t, bodyDisallowed)) {
			t.Fatalf("refusal bodies differed (enumeration oracle):\n  unverified=%s\n  disallowed=%s",
				string(bodyUnverified), string(bodyDisallowed))
		}

		logs := s.logBuf.String()
		for _, secret := range []string{"unverified@gmail.test", "disallowed@blocked.test", testClientSecret, "eyJ"} {
			if strings.Contains(logs, secret) {
				t.Fatalf("logs leaked forbidden string %q:\n%s", secret, logs)
			}
		}

		var audits []approvals.AuditEvent
		if err := s.store.DB().Find(&audits).Error; err != nil {
			t.Fatalf("list audit_events: %v", err)
		}
		rawAudits, _ := json.Marshal(audits)
		for _, email := range []string{"unverified@gmail.test", "disallowed@blocked.test"} {
			if strings.Contains(string(rawAudits), email) {
				t.Fatalf("audit_events leaked email %q: %s", email, string(rawAudits))
			}
		}
	})

	t.Run("jit_provision_false_unknown_user", func(t *testing.T) {
		s := newGoogleTestStack(t, googlejitstore.ProviderMeta{
			ProviderPreset:   "google",
			JITProvision:     false,
			JITDefaultPlanID: "free",
		})

		s.logBuf.Reset()
		rUnknown, bodyUnknown := s.runOIDCFlow("newgoogle@gmail.test")
		assertCanonical401(t, "jit_provision:false unknown user", rUnknown.StatusCode, bodyUnknown)

		logs := s.logBuf.String()
		for _, secret := range []string{"newgoogle@gmail.test", testClientSecret, "eyJ"} {
			if strings.Contains(logs, secret) {
				t.Fatalf("logs leaked forbidden string %q:\n%s", secret, logs)
			}
		}

		var count int64
		_ = s.store.DB().Table("users").Where("email = ?", "newgoogle@gmail.test").Count(&count)
		if count != 0 {
			t.Fatalf("jit_provision=false must not create user, found %d", count)
		}
	})
}

// TestAC4: Given GET /api/v1/auth/providers on the wired API server, it returns the sanitized
// enabled Google preset (`{idp: "google", provider_preset: "google", jit_provision: true,
// start_url: "/api/v1/auth/sso/start?idp=google"}`) without leaking secret_ref or secrets,
// and WireApp composes cleanly onto a hugo-cloud API App.
func TestAC4_PublicAuthProvidersEndpointAndWireApp(t *testing.T) {
	s := newGoogleTestStack(t, googlejitstore.ProviderMeta{
		ProviderPreset:   "google",
		JITProvision:     true,
		JITDefaultPlanID: "free",
	})

	resp, err := http.Get(s.apiSrv.URL + "/api/v1/auth/providers")
	if err != nil {
		t.Fatalf("GET /api/v1/auth/providers: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}

	raw := string(body)
	for _, forbidden := range []string{"secret_ref", testClientSecret, "HUGO_GOOGLE_OIDC_CLIENT_SECRET"} {
		if strings.Contains(raw, forbidden) {
			t.Fatalf("public auth providers leaked %q: %s", forbidden, raw)
		}
	}

	var list gen.PublicAuthProviderList
	if err := json.Unmarshal(body, &list); err != nil {
		t.Fatalf("unmarshal PublicAuthProviderList: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("items len = %d, want 1", len(list.Items))
	}
	got := list.Items[0]
	if got.Idp != "google" || got.ProviderPreset != gen.OidcProviderPresetGoogle || !got.JitProvision || got.StartUrl != "/api/v1/auth/sso/start?idp=google" {
		t.Fatalf("unexpected public provider item: %+v", got)
	}

	// Verify WireApp cleanly attaches googlejit.Service onto auth/web.Handler on a real hugo-cloud App.
	a, err := app.New(context.Background(), app.Config{Role: app.RoleAPI}, app.WithRegistrations(
		func(a *app.App) {
			a.Repos.Register("core.store", s.store)
		},
		authproviders.WireApp,
		authweb.WireApp,
		googlejitauth.WireApp,
		cloudauthproviders.WireApp,
	))
	if err != nil {
		t.Fatalf("app.New with WireApp: %v", err)
	}
	if _, ok := a.Repos.Lookup(googlejitauth.RepoKeyStore); !ok {
		t.Errorf("WireApp did not register %s", googlejitauth.RepoKeyStore)
	}
	if _, ok := a.Repos.Lookup(googlejitauth.RepoKeyService); !ok {
		t.Errorf("WireApp did not register %s", googlejitauth.RepoKeyService)
	}
}

func assertCanonical401(t *testing.T, label string, status int, body []byte) {
	t.Helper()
	if status != http.StatusUnauthorized {
		t.Fatalf("%s: status = %d, want 401; body=%s", label, status, string(body))
	}
	var prob map[string]any
	if err := json.Unmarshal(body, &prob); err != nil {
		t.Fatalf("%s: unmarshal problem+json: %v (body=%s)", label, err, string(body))
	}
	if prob["code"] != "invalid_credentials" {
		t.Fatalf("%s: code = %v, want invalid_credentials; body=%s", label, prob["code"], string(body))
	}
}

func canonicalProblemKey(t *testing.T, body []byte) []byte {
	t.Helper()
	var prob map[string]any
	if err := json.Unmarshal(body, &prob); err != nil {
		t.Fatalf("unmarshal problem: %v", err)
	}
	delete(prob, "trace_id")
	delete(prob, "instance")
	out, _ := json.Marshal(prob)
	return out
}

// TestSeededGoogleProviderStartRedirects302WithLocalEnvSecret verifies that the
// seeded `seed/manifests/281-google-oidc-preset.yaml` record's `secret_ref`
// resolves cleanly from a `config/local.env.example`-rendered local environment
// so `GET /api/v1/auth/sso/start?idp=google` returns 302 redirecting to the
// fake Google IdP authorize endpoint (and never 503 upstream_unavailable).
func TestSeededGoogleProviderStartRedirects302WithLocalEnvSecret(t *testing.T) {
	ctx := context.Background()
	root := repoRoot(t)
	clk := fakes.NewFakeClock(time.Now().UTC().Truncate(time.Second))

	// 1. Load seeded Google provider fields directly from seed/manifests/281-google-oidc-preset.yaml.
	manifests, err := seed.LoadManifests(os.DirFS(filepath.Join(root, "seed", "manifests")))
	if err != nil {
		t.Fatalf("LoadManifests: %v", err)
	}
	var seededRec seed.Record
	for _, m := range manifests {
		if m.File != "281-google-oidc-preset.yaml" {
			continue
		}
		for _, sec := range m.NormalizedSections() {
			if sec.Entity == "oidc_providers" && len(sec.Records) > 0 {
				seededRec = sec.Records[0]
			}
		}
	}
	if seededRec == nil {
		t.Fatal("281-google-oidc-preset.yaml oidc_providers record not found")
	}
	seededIDP, _ := seededRec["idp"].(string)
	seededClientID, _ := seededRec["client_id"].(string)
	seededSecretRef, _ := seededRec["secret_ref"].(string)
	if seededIDP != "google" || seededClientID == "" || seededSecretRef == "" {
		t.Fatalf("unexpected seeded google record: idp=%q client_id=%q secret_ref=%q", seededIDP, seededClientID, seededSecretRef)
	}

	// 2. Verify config/local.env.example directly defines a non-placeholder value for
	// the seeded Google secret_ref, and render __GENERATE_HEX32__ placeholders for
	// HUGO-minted local secrets (SESSION_SIGNING_KEY, etc.) like preflight.sh ensure-env.
	parsedRef, err := ports.ParseSecretRef(seededSecretRef)
	if err != nil {
		t.Fatalf("ParseSecretRef(%q): %v", seededSecretRef, err)
	}
	directEnv, err := secretsenv.ParseEnvFile(filepath.Join(root, "config", "local.env.example"))
	if err != nil {
		t.Fatalf("ParseEnvFile(config/local.env.example): %v", err)
	}
	if strings.TrimSpace(directEnv[parsedRef.Key]) == "" {
		t.Fatalf("config/local.env.example did not provide non-placeholder local secret for %q", parsedRef.Key)
	}

	rawEnvBytes, err := os.ReadFile(filepath.Join(root, "config", "local.env.example"))
	if err != nil {
		t.Fatalf("read config/local.env.example: %v", err)
	}
	rendered := string(rawEnvBytes)
	for strings.Contains(rendered, "__GENERATE_HEX32__") {
		var b [32]byte
		if _, err := rand.Read(b[:]); err != nil {
			t.Fatalf("rand.Read: %v", err)
		}
		rendered = strings.Replace(rendered, "__GENERATE_HEX32__", hex.EncodeToString(b[:]), 1)
	}
	envMap, err := secretsenv.ParseEnv(strings.NewReader(rendered))
	if err != nil {
		t.Fatalf("ParseEnv(rendered config/local.env.example): %v", err)
	}
	if strings.TrimSpace(envMap[parsedRef.Key]) == "" || strings.Contains(envMap[parsedRef.Key], "__GENERATE") {
		t.Fatalf("rendered config/local.env.example missing secret for %q", parsedRef.Key)
	}

	buildStartServer := func(t *testing.T, secStore ports.Secrets) (*httptest.Server, string, string) {
		t.Helper()
		dbPath := filepath.Join(t.TempDir(), "seeded_start.db")
		cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath, Clock: clk})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
			t.Fatalf("MigrateSQLite: %v", err)
		}
		if err := googlejitstore.EnsureSchema(ctx, cs.DB()); err != nil {
			t.Fatalf("EnsureSchema: %v", err)
		}
		if err := cs.DB().Create(&corestore.Account{
			ID: testAcmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: clk.Now(),
		}).Error; err != nil {
			t.Fatalf("create acme account: %v", err)
		}

		googleDir, err := idpgoogle.LoadDirectory(filepath.Join(root, "fixtures", "data", "idp", "google_users.yaml"))
		if err != nil {
			t.Fatalf("LoadDirectory: %v", err)
		}
		var idpHandler *idpgoogle.Handler
		idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			idpHandler.ServeHTTP(w, r)
		}))
		t.Cleanup(idpSrv.Close)
		idpHandler, err = idpgoogle.NewHandler(idpgoogle.Config{
			Directory: googleDir,
			Issuer:    idpSrv.URL + "/fake/idp/google",
			Audience:  seededClientID,
			Now:       clk.Now,
		})
		if err != nil {
			t.Fatalf("idpgoogle.NewHandler: %v", err)
		}

		var rawKMSKey [32]byte
		if _, err := rand.Read(rawKMSKey[:]); err != nil {
			t.Fatalf("rand key: %v", err)
		}
		ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": rawKMSKey[:]})
		if err != nil {
			t.Fatalf("NewLocalKeyRing: %v", err)
		}
		stateStore, err := authproviders.NewStateStoreFromCore(cs, ring, authproviders.WithStateClock(clk))
		if err != nil {
			t.Fatalf("NewStateStoreFromCore: %v", err)
		}
		provStore, err := authproviders.NewStore(cs.DB(), secStore)
		if err != nil {
			t.Fatalf("authproviders.NewStore: %v", err)
		}

		var apiHandler http.Handler
		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiHandler.ServeHTTP(w, r)
		}))
		t.Cleanup(apiSrv.Close)
		callbackURI := apiSrv.URL + authweb.CallbackPath
		landingURI := apiSrv.URL + "/"

		if _, err := provStore.Put(ports.WithAccount(ctx, testAcmeAccountID), provider.Provider{
			ID:           "01J00000000000000000000281",
			Org:          testAcmeAccountID,
			IDP:          seededIDP,
			Issuer:       idpSrv.URL + "/fake/idp/google",
			ClientID:     seededClientID,
			SecretRef:    seededSecretRef,
			RedirectURIs: []string{callbackURI, landingURI},
			Enabled:      true,
		}); err != nil {
			t.Fatalf("provStore.Put: %v", err)
		}

		dir, err := directory.New(directory.Config{DB: cs.DB(), Clock: clk})
		if err != nil {
			t.Fatalf("directory.New: %v", err)
		}
		scopeChecker, err := directory.DefaultScopePolicy()
		if err != nil {
			t.Fatalf("DefaultScopePolicy: %v", err)
		}
		authKit, err := kit.New(kit.Config{
			Providers: provStore,
			States:    stateStore,
			Secrets:   provStore.SecretResolver(),
			Directory: dir,
			Policy:    scopeChecker.PolicyFunc(),
			Now:       clk.Now,
			NewID:     directory.NewID,
		})
		if err != nil {
			t.Fatalf("kit.New: %v", err)
		}
		sessions, err := authweb.NewSessionService(authweb.SessionConfig{
			DB:         cs.DB(),
			SigningKey: envMap["SESSION_SIGNING_KEY"],
			Env:        "local",
			Issuer:     apiSrv.URL,
			Clock:      clk,
		})
		if err != nil {
			t.Fatalf("NewSessionService: %v", err)
		}
		webHandler, err := authweb.NewHandler(authweb.HandlerConfig{
			Kit:      authKit,
			Parties:  provider.Parties(provStore),
			Sessions: sessions,
			BaseURL:  apiSrv.URL,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("authweb.NewHandler: %v", err)
		}
		mux := chi.NewRouter()
		gen.HandlerFromMux(authweb.WrapServer(nil, webHandler), mux)
		apiHandler = mux
		return apiSrv, idpSrv.URL + "/fake/idp/google/authorize", callbackURI
	}

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	t.Run("local_env_populated_returns_302_redirect", func(t *testing.T) {
		secStore := secretsenv.New(
			secretsenv.WithLookupFunc(func(string) (string, bool) { return "", false }),
			secretsenv.WithDefaults(envMap),
		)
		apiSrv, wantAuthorizePrefix, callbackURI := buildStartServer(t, secStore)

		resp, err := noRedirect.Get(apiSrv.URL + "/api/v1/auth/sso/start?idp=google&return_to=" + url.QueryEscape(callbackURI))
		if err != nil {
			t.Fatalf("GET sso/start: %v", err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusFound {
			t.Fatalf("GET /api/v1/auth/sso/start?idp=google status = %d, want 302; body=%s", resp.StatusCode, string(body))
		}
		loc := resp.Header.Get("Location")
		if !strings.HasPrefix(loc, wantAuthorizePrefix+"?") {
			t.Fatalf("Location = %q, want prefix %q", loc, wantAuthorizePrefix+"?")
		}
		parsedLoc, err := url.Parse(loc)
		if err != nil {
			t.Fatalf("parse Location: %v", err)
		}
		if gotClient := parsedLoc.Query().Get("client_id"); gotClient != seededClientID {
			t.Errorf("authorize client_id = %q, want %q", gotClient, seededClientID)
		}
		if gotMethod := parsedLoc.Query().Get("code_challenge_method"); gotMethod != "S256" {
			t.Errorf("authorize code_challenge_method = %q, want S256", gotMethod)
		}
	})

	t.Run("missing_client_secret_fails_closed_503", func(t *testing.T) {
		emptySecStore := secretsenv.New(
			secretsenv.WithLookupFunc(func(string) (string, bool) { return "", false }),
			secretsenv.WithDefaults(map[string]string{}),
		)
		apiSrv, _, callbackURI := buildStartServer(t, emptySecStore)

		resp, err := noRedirect.Get(apiSrv.URL + "/api/v1/auth/sso/start?idp=google&return_to=" + url.QueryEscape(callbackURI))
		if err != nil {
			t.Fatalf("GET sso/start: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("missing secret status = %d, want 503; body=%s", resp.StatusCode, string(body))
		}
	})
}

// TestAC3_MissingEmailWithPreferredUsernameFallbackRejected401 verifies end-to-end
// through ssokit's real Browser.Complete + Validator.Validate that an ID token
// setting `email_verified: true` and `preferred_username: "attacker@gmail.com"`
// while omitting the `email` claim is rejected with canonical `401 invalid_credentials`,
// creates zero user/account/identity rows, and logs zero PII or tokens.
func TestAC3_MissingEmailWithPreferredUsernameFallbackRejected401(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Now().UTC().Truncate(time.Second))

	logBuf := &syncLogBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// 1. Stand up a real RS256 OIDC IdP whose /token endpoint omits `email` and sets
	// `preferred_username: "attacker@gmail.com"` + `email_verified: true`.
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey: %v", err)
	}
	const keyID = "preferred-username-attack-kid"
	const attackerEmail = "attacker@gmail.com"
	const attackerSub = "google-sub-preferred-username-attack"

	var (
		codeMu    sync.Mutex
		codeNonce = map[string]string{}
		idpIssuer string
	)
	idpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                                idpIssuer,
				"authorization_endpoint":                idpIssuer + "/authorize",
				"token_endpoint":                        idpIssuer + "/token",
				"jwks_uri":                              idpIssuer + "/jwks",
				"response_types_supported":              []string{"code"},
				"subject_types_supported":               []string{"public"},
				"id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/jwks":
			eBytes := big.NewInt(int64(rsaKey.PublicKey.E)).Bytes()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"keys": []map[string]any{{
					"kty": "RSA",
					"use": "sig",
					"alg": "RS256",
					"kid": keyID,
					"n":   base64.RawURLEncoding.EncodeToString(rsaKey.PublicKey.N.Bytes()),
					"e":   base64.RawURLEncoding.EncodeToString(eBytes),
				}},
			})
		case "/authorize":
			q := r.URL.Query()
			code := "attack-auth-code-1"
			codeMu.Lock()
			codeNonce[code] = q.Get("nonce")
			codeMu.Unlock()
			redir, _ := url.Parse(q.Get("redirect_uri"))
			rq := redir.Query()
			rq.Set("code", code)
			rq.Set("state", q.Get("state"))
			redir.RawQuery = rq.Encode()
			http.Redirect(w, r, redir.String(), http.StatusFound)
		case "/token":
			_ = r.ParseForm()
			code := r.FormValue("code")
			codeMu.Lock()
			nonce := codeNonce[code]
			codeMu.Unlock()
			now := clk.Now()
			hdrBytes, _ := json.Marshal(map[string]any{"alg": "RS256", "typ": "JWT", "kid": keyID})
			// Intentionally omit "email" while setting "preferred_username" and "email_verified": true.
			claimBytes, _ := json.Marshal(map[string]any{
				"iss":                idpIssuer,
				"sub":                attackerSub,
				"aud":                "hugo-web-google",
				"iat":                now.Unix(),
				"exp":                now.Add(time.Hour).Unix(),
				"nonce":              nonce,
				"email_verified":     true,
				"preferred_username": attackerEmail,
				"name":               "Attacker Name",
			})
			signingInput := base64.RawURLEncoding.EncodeToString(hdrBytes) + "." + base64.RawURLEncoding.EncodeToString(claimBytes)
			sum := sha256.Sum256([]byte(signingInput))
			sig, err := rsa.SignPKCS1v15(rand.Reader, rsaKey, crypto.SHA256, sum[:])
			if err != nil {
				http.Error(w, "sign error", http.StatusInternalServerError)
				return
			}
			idToken := signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token": "fake-access-token",
				"token_type":   "Bearer",
				"expires_in":   3600,
				"id_token":     idToken,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(idpSrv.Close)
	idpIssuer = idpSrv.URL

	// 2. Wire corestore, googlejit store, ssokit Kit, and authweb Handler against the attack IdP.
	dbPath := filepath.Join(t.TempDir(), "pref_username_attack.db")
	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		_ = botMig.Close()
		t.Fatalf("migrate Up: %v", err)
	}
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath, Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	if err := googlejitstore.EnsureSchema(ctx, cs.DB()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if err := cs.DB().Create(&corestore.Account{
		ID: testAcmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: clk.Now(),
	}).Error; err != nil {
		t.Fatalf("create acme account: %v", err)
	}
	// Seed an existing SSO user with attackerEmail to prove preferred_username cannot hijack an existing user either.
	existingName := "Legit Victim"
	if err := cs.DB().Create(&corestore.User{
		ID: "01J00000000000000000000099", Email: attackerEmail, DisplayName: &existingName, AuthType: "sso", Status: "active", CreatedAt: clk.Now(),
	}).Error; err != nil {
		t.Fatalf("create victim user: %v", err)
	}
	if err := cs.DB().Create(&corestore.Membership{
		ID: "01J00000000000000000000199", AccountID: testAcmeAccountID, UserID: "01J00000000000000000000099", CreatedAt: clk.Now(),
	}).Error; err != nil {
		t.Fatalf("create victim membership: %v", err)
	}

	if _, err := authzload.LoadDefaultGORM(ctx, cs.DB(), authzload.WithLogger(logger)); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: cs.DB(), Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	var rawKMSKey [32]byte
	if _, err := rand.Read(rawKMSKey[:]); err != nil {
		t.Fatalf("rand key: %v", err)
	}
	ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": rawKMSKey[:]})
	if err != nil {
		t.Fatalf("NewLocalKeyRing: %v", err)
	}
	stateStore, err := authproviders.NewStateStoreFromCore(cs, ring, authproviders.WithStateClock(clk), authproviders.WithStateLogger(logger))
	if err != nil {
		t.Fatalf("NewStateStoreFromCore: %v", err)
	}
	secrets := secretsenv.New(secretsenv.WithDefaults(map[string]string{
		"HUGO_GOOGLE_OIDC_CLIENT_SECRET": testClientSecret,
	}))
	provStore, err := authproviders.NewStore(cs.DB(), secrets, authproviders.WithLogger(logger))
	if err != nil {
		t.Fatalf("authproviders.NewStore: %v", err)
	}

	var apiHandler http.Handler
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		apiHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(apiSrv.Close)
	callbackURI := apiSrv.URL + authweb.CallbackPath

	if _, err := provStore.Put(ports.WithAccount(ctx, testAcmeAccountID), provider.Provider{
		ID:           corestore.NewULID(),
		Org:          testAcmeAccountID,
		IDP:          "google",
		Issuer:       idpIssuer,
		ClientID:     "hugo-web-google",
		SecretRef:    "env:HUGO_GOOGLE_OIDC_CLIENT_SECRET",
		RedirectURIs: []string{callbackURI, apiSrv.URL + "/"},
		Enabled:      true,
	}); err != nil {
		t.Fatalf("provStore.Put: %v", err)
	}

	syncer, err := grants.New(grants.Config{DB: cs.DB(), Enforcer: enf, Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("grants.New: %v", err)
	}
	jitStore, err := googlejitstore.New(cs.DB(), googlejitstore.WithGrantSyncer(syncer), googlejitstore.WithClock(clk), googlejitstore.WithLogger(logger))
	if err != nil {
		t.Fatalf("googlejitstore.New: %v", err)
	}
	if err := jitStore.SetProviderMetadata(ctx, testAcmeAccountID, "google", googlejitstore.ProviderMeta{
		ProviderPreset:   "google",
		JITProvision:     true,
		JITDefaultPlanID: "free",
	}); err != nil {
		t.Fatalf("SetProviderMetadata: %v", err)
	}

	dir, err := directory.New(directory.Config{DB: cs.DB(), Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopeChecker, err := directory.DefaultScopePolicy()
	if err != nil {
		t.Fatalf("DefaultScopePolicy: %v", err)
	}
	authKit, err := kit.New(kit.Config{
		Providers: provStore,
		States:    stateStore,
		Secrets:   provStore.SecretResolver(),
		Directory: dir,
		Policy:    scopeChecker.PolicyFunc(),
		Now:       clk.Now,
		NewID:     directory.NewID,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("kit.New: %v", err)
	}
	sessions, err := authweb.NewSessionService(authweb.SessionConfig{
		DB:         cs.DB(),
		SigningKey: "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		Env:        "test",
		Issuer:     apiSrv.URL,
		Clock:      clk,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewSessionService: %v", err)
	}
	jitSvc, err := googlejitauth.New(googlejitauth.Config{Kit: authKit, Store: jitStore, Logger: logger})
	if err != nil {
		t.Fatalf("googlejitauth.New: %v", err)
	}
	webHandler, err := authweb.NewHandler(authweb.HandlerConfig{
		Kit:              authKit,
		Parties:          provider.Parties(provStore),
		Sessions:         sessions,
		BaseURL:          apiSrv.URL,
		Clock:            clk,
		Logger:           logger,
		CallbackResolver: jitSvc,
	})
	if err != nil {
		t.Fatalf("authweb.NewHandler: %v", err)
	}
	mux := chi.NewRouter()
	gen.HandlerFromMux(authweb.WrapServer(nil, webHandler), mux)
	apiHandler = mux

	// 3. Execute full start -> authorize -> callback flow and assert canonical 401 refusal.
	jar, _ := cookiejar.New(nil)
	noRedirect := &http.Client{
		Jar:           jar,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	logBuf.Reset()

	startResp, err := noRedirect.Get(apiSrv.URL + "/api/v1/auth/sso/start?idp=google&return_to=" + url.QueryEscape(callbackURI))
	if err != nil {
		t.Fatalf("GET sso/start: %v", err)
	}
	defer startResp.Body.Close()
	if startResp.StatusCode != http.StatusFound {
		b, _ := io.ReadAll(startResp.Body)
		t.Fatalf("sso/start status = %d, want 302; body=%s", startResp.StatusCode, string(b))
	}

	authResp, err := noRedirect.Get(startResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("GET /authorize: %v", err)
	}
	defer authResp.Body.Close()
	if authResp.StatusCode != http.StatusFound {
		b, _ := io.ReadAll(authResp.Body)
		t.Fatalf("/authorize status = %d, want 302; body=%s", authResp.StatusCode, string(b))
	}

	cbReq, _ := http.NewRequest(http.MethodGet, authResp.Header.Get("Location"), nil)
	cbReq.Header.Set("Accept", "application/json")
	cbResp, err := noRedirect.Do(cbReq)
	if err != nil {
		t.Fatalf("GET sso/callback: %v", err)
	}
	defer cbResp.Body.Close()
	cbBody, _ := io.ReadAll(cbResp.Body)

	assertCanonical401(t, "missing email with preferred_username fallback", cbResp.StatusCode, cbBody)

	// Confirm the attacker subject was never bound and no new user was provisioned.
	var identityCount int64
	if err := cs.DB().Table("identities").Where("subject = ?", attackerSub).Count(&identityCount).Error; err != nil {
		t.Fatalf("count identities: %v", err)
	}
	if identityCount != 0 {
		t.Fatalf("identities count for attacker subject = %d, want 0", identityCount)
	}
	var userCount int64
	if err := cs.DB().Table("users").Count(&userCount).Error; err != nil {
		t.Fatalf("count users: %v", err)
	}
	if userCount != 1 {
		t.Fatalf("users count = %d, want 1 (no JIT user provisioned)", userCount)
	}

	// Confirm zero email, token, or secret leaked into logs or audit_events.
	logs := logBuf.String()
	for _, forbidden := range []string{attackerEmail, testClientSecret, "eyJ"} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("logs leaked forbidden string %q:\n%s", forbidden, logs)
		}
	}
	var audits []approvals.AuditEvent
	if err := cs.DB().Find(&audits).Error; err != nil {
		t.Fatalf("list audit_events: %v", err)
	}
	rawAudits, _ := json.Marshal(audits)
	if strings.Contains(string(rawAudits), attackerEmail) {
		t.Fatalf("audit_events leaked %q: %s", attackerEmail, string(rawAudits))
	}
}
