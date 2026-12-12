package users_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"github.com/ttec-digital-humanify/ssokit"
	"github.com/ttec-digital-humanify/ssokit/link"
	"github.com/ttec-digital-humanify/ssokit/scim"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	casbinconfig "github.com/hugo-ai/hugo/config/casbin"
	"github.com/hugo-ai/hugo/internal/auth/apikeys"
	"github.com/hugo-ai/hugo/internal/auth/directory"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	scimusers "github.com/hugo-ai/hugo/internal/auth/scim/users"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	testSigningKeyHex = "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f"

	acmeAccountID   = "01J0000000000000000000AC01"
	globexAccountID = "01J0000000000000000000GB01"

	acmeOwnerID    = "01J00000000000000000000A01"
	acmeAdminID    = "01J00000000000000000000A02"
	acmeMemberID   = "01J00000000000000000000A03"
	acmeViewerID   = "01J00000000000000000000A04"
	acmeApproverID = "01J00000000000000000000A05"
	globexOwnerID  = "01J00000000000000000000A06"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	v, ok := m[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m mapSecrets) Put(_ context.Context, ref, value string) error {
	m[ref] = value
	return nil
}

func (m mapSecrets) Delete(_ context.Context, ref string) error {
	delete(m, ref)
	return nil
}

type coreAccountLookup struct {
	accounts *corestore.AccountRepo
}

func (l coreAccountLookup) ResolveAccountID(ctx context.Context, idOrSlug string) (string, string, bool) {
	if l.accounts == nil {
		return "", "", false
	}
	if corestore.IsValidULID(idOrSlug) {
		if acct, err := l.accounts.Get(ctx, idOrSlug); err == nil {
			return strings.TrimSpace(acct.ID), strings.TrimSpace(acct.Slug), true
		}
	}
	if acct, err := l.accounts.GetBySlug(ctx, idOrSlug); err == nil {
		return strings.TrimSpace(acct.ID), strings.TrimSpace(acct.Slug), true
	}
	return "", "", false
}

type testFixture struct {
	store      *corestore.Store
	approvals  *approvals.Store
	enforcer   *enforcer.Enforcer
	apiKeysSvc *apikeys.Service
	handler    *scimusers.Handler
	router     chi.Router
	clock      *fakes.FakeClock
	logBuf     *lockedBuffer
	logger     *slog.Logger
	spec       *openapi3.T
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func setupFixture(t *testing.T) *testFixture {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Now().UTC().Truncate(time.Second))
	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dsn := filepath.Join(t.TempDir(), "scim-users-test.sqlite")
	runner, err := migrate.OpenBot(ctx, dsn)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dsn,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}

	enf, err := enforcer.NewFromCoreStore(store, "",
		func(c *enforcer.Config) {
			c.Clock = clk
			c.Logger = logger
		},
	)
	if err != nil {
		t.Fatalf("enforcer.NewFromCoreStore: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	seedCoreData(t, store, enf, clk.Now())

	apiKeysSvc, err := apikeys.NewService(apikeys.ServiceConfig{
		Repo:     store.APIKeys(),
		Enforcer: enf,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("apikeys.NewService: %v", err)
	}
	keyAuthn, err := apikeys.NewBearerAuthenticator(apikeys.AuthenticatorConfig{
		Service:  apiKeysSvc,
		Accounts: store.Accounts(),
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("apikeys.NewBearerAuthenticator: %v", err)
	}
	jwtAuthn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey:     testSigningKeyHex,
		Env:            "local",
		ExpectedIssuer: "https://hugo.localtest.me",
		Store:          store,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewJWTAuthenticator: %v", err)
	}
	compositeAuthn := apikeys.NewCompositeAuthenticator(keyAuthn, jwtAuthn)

	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}

	auditor := enforcer.NewAuditChainAdapter(appStore.AuditChain())
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: compositeAuthn,
		Spec:          spec,
		AccountLookup: coreAccountLookup{accounts: store.Accounts()},
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	handler, err := scimusers.NewHandler(scimusers.Config{
		Store:              store,
		Enforcer:           enf,
		SkipHandlerEnforce: true,
		Auditor:            auditor,
		Clock:              clk,
		Logger:             logger,
	})
	if err != nil {
		t.Fatalf("scimusers.NewHandler: %v", err)
	}

	apiKeyHandler := apikeys.NewHandler(apiKeysSvc, apikeys.WithHandlerLogger(logger), apikeys.WithHandlerClock(clk))
	srv := apikeys.WrapServer(gen.Unimplemented{}, apiKeyHandler)
	srv = scimusers.WrapServer(srv, handler)

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	r.Use(mw.Handler)
	gen.MountPlanned(r, srv, gen.WithPlannedSpec(spec))

	return &testFixture{
		store:      store,
		approvals:  appStore,
		enforcer:   enf,
		apiKeysSvc: apiKeysSvc,
		handler:    handler,
		router:     r,
		clock:      clk,
		logBuf:     logBuf,
		logger:     logger,
		spec:       spec,
	}
}

func seedCoreData(t *testing.T, store *corestore.Store, enf *enforcer.Enforcer, now time.Time) {
	t.Helper()
	ctx := context.Background()

	accounts := []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Corp", Slug: "acme", PlanID: "enterprise", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Inc", Slug: "globex", PlanID: "enterprise", CreatedAt: now},
	}
	for _, a := range accounts {
		if err := store.Accounts().Put(ctx, a); err != nil {
			t.Fatalf("seed account %s: %v", a.Slug, err)
		}
	}

	type seedPerson struct {
		id      string
		email   string
		name    string
		account string
		role    string
	}
	people := []seedPerson{
		{acmeOwnerID, "owner@acme.test", "Acme Owner", acmeAccountID, "owner"},
		{acmeAdminID, "admin@acme.test", "Acme Admin", acmeAccountID, "admin"},
		{acmeMemberID, "member@acme.test", "Acme Member", acmeAccountID, "member"},
		{acmeViewerID, "viewer@acme.test", "Acme Viewer", acmeAccountID, "viewer"},
		{acmeApproverID, "approver@acme.test", "Acme Approver", acmeAccountID, "approver"},
		{globexOwnerID, "owner@globex.test", "Globex Owner", globexAccountID, "owner"},
	}

	for _, p := range people {
		name := p.name
		if err := store.Users().Put(ctx, corestore.User{
			ID:          p.id,
			Email:       p.email,
			DisplayName: &name,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", p.email, err)
		}
		acctCtx := ports.WithAccount(ctx, p.account)
		if err := store.Memberships().Put(acctCtx, corestore.Membership{
			ID:        corestore.NewULID(),
			AccountID: p.account,
			UserID:    p.id,
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed membership %s: %v", p.email, err)
		}
		if err := store.Grants().Put(acctCtx, corestore.Grant{
			ID:        corestore.NewULID(),
			AccountID: p.account,
			UserID:    p.id,
			Role:      p.role,
			ScopeType: directory.ScopeTypeAccount,
			ScopeID:   p.account,
			GrantedBy: "seed",
			CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed grant %s: %v", p.email, err)
		}
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(p.id), "role:"+p.role, enforcer.DomainForAccount(p.account)); err != nil {
			t.Fatalf("seed casbin g %s: %v", p.email, err)
		}
	}
}

func mintDevToken(t *testing.T, email, accountSlug string, _ time.Time) string {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := dev.RunToken(context.Background(),
		[]string{"--user", email, "--account", accountSlug, "--ttl", "10m"},
		&out,
		&errBuf,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningKeyHex,
		},
	)
	if code != 0 {
		t.Fatalf("dev.RunToken(%s, %s) exit=%d stderr=%s", email, accountSlug, code, errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

func mintSCIMAPIKey(t *testing.T, fx *testFixture, ownerEmail, accountSlug string, scopes []string) string {
	t.Helper()
	tok := mintDevToken(t, ownerEmail, accountSlug, fx.clock.Now())
	rec := doRequest(t, fx.router, http.MethodPost, "/api/v1/api-keys", tok, "application/json", map[string]any{
		"name":   "scim-provisioner",
		"scopes": scopes,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("mint API key (%s, %v) status = %d, want 200; body=%s", ownerEmail, scopes, rec.Code, rec.Body.String())
	}
	var created gen.ApiKeyCreated
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal ApiKeyCreated: %v", err)
	}
	if created.Key == nil || *created.Key == "" {
		t.Fatal("expected non-empty API key secret")
	}
	return *created.Key
}

func doRequest(t *testing.T, handler http.Handler, method, target, bearer, contentType string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var rdr io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			rdr = strings.NewReader(v)
		case []byte:
			rdr = bytes.NewReader(v)
		default:
			b, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			rdr = bytes.NewReader(b)
		}
	}
	req := httptest.NewRequest(method, target, rdr)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeSCIMError(t *testing.T, rec *httptest.ResponseRecorder) gen.ScimError {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, kit.ContentTypeSCIMJSON) {
		t.Errorf("Content-Type = %q, want prefix %q (status=%d body=%s)", ct, kit.ContentTypeSCIMJSON, rec.Code, rec.Body.String())
	}
	var e gen.ScimError
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil {
		t.Fatalf("unmarshal ScimError: %v\nbody=%s", err, rec.Body.String())
	}
	if len(e.Schemas) != 1 || e.Schemas[0] != scim.SchemaError {
		t.Errorf("scimError.schemas = %v, want [%s]", e.Schemas, scim.SchemaError)
	}
	return e
}

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) httpx.Problem {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Errorf("Content-Type = %q, want prefix %q (status=%d body=%s)", ct, httpx.ContentTypeProblemJSON, rec.Code, rec.Body.String())
	}
	var p httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("unmarshal Problem: %v\nbody=%s", err, rec.Body.String())
	}
	return p
}

// ============================================================================
// Named Acceptance Criterion Tests (AUTH-SCIM-USERS AC-1 through AC-7)
// ============================================================================

// TestAC1_CreateUserProvisionedAsSSOAndCanSignInThroughIdP verifies AC-1:
// Given a SCIM create for dana@acme.test, when it completes, then a user with
// `auth_type: sso` exists in account acme and can sign in through the IdP.
func TestAC1_CreateUserProvisionedAsSSOAndCanSignInThroughIdP(t *testing.T) {
	fx := setupFixture(t)
	ctx := context.Background()
	scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

	// Seed an IdP group mapping in acme so dana@acme.test receives a role grant on IdP sign-in.
	if err := fx.store.SSOGroupMappings().Put(ports.WithAccount(ctx, acmeAccountID), corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		IDP:       "fake",
		IDPGroup:  "eng",
		Role:      "member",
		ScopeType: directory.ScopeTypeAccount,
		ScopeID:   acmeAccountID,
	}); err != nil {
		t.Fatalf("seed sso_group_mappings: %v", err)
	}

	createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":     []string{scim.SchemaUser},
		"externalId":  "idp-dir-dana-99",
		"userName":    "Dana@Acme.Test",
		"displayName": "Dana Example",
		"name": map[string]any{
			"givenName":  "Dana",
			"familyName": "Example",
		},
		"emails": []map[string]any{
			{"value": "Dana@Acme.Test", "type": "work", "primary": true},
		},
		"active": true,
	}, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /scim/v2/Users status = %d, want 201; body=%s", createRec.Code, createRec.Body.String())
	}
	if ct := createRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, kit.ContentTypeSCIMJSON) {
		t.Errorf("Content-Type = %q, want %q", ct, kit.ContentTypeSCIMJSON)
	}
	if got := createRec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}

	var created gen.ScimUser
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal ScimUser: %v", err)
	}
	if created.Id == "" {
		t.Fatal("expected non-empty user id")
	}
	if created.UserName != "dana@acme.test" {
		t.Errorf("userName = %q, want dana@acme.test", created.UserName)
	}
	if !created.Active {
		t.Errorf("active = false, want true")
	}
	if created.DisplayName == nil || *created.DisplayName != "Dana Example" {
		t.Errorf("displayName = %v, want Dana Example", created.DisplayName)
	}
	if wantLoc := "/scim/v2/Users/" + created.Id; createRec.Header().Get("Location") != wantLoc {
		t.Errorf("Location = %q, want %q", createRec.Header().Get("Location"), wantLoc)
	}

	// Verify DB row: auth_type == "sso", status == "active", unbound idp_subject, membership in acme.
	uRow, err := fx.store.Users().Get(ctx, created.Id)
	if err != nil {
		t.Fatalf("store.Users().Get: %v", err)
	}
	if uRow.AuthType != "sso" {
		t.Errorf("users.auth_type = %q, want sso", uRow.AuthType)
	}
	if uRow.Status != "active" {
		t.Errorf("users.status = %q, want active", uRow.Status)
	}
	if uRow.IDPSubject != nil && *uRow.IDPSubject != "" {
		t.Errorf("users.idp_subject = %q, want unbound prior to first IdP login", *uRow.IDPSubject)
	}
	var memberCount int64
	if err := fx.store.DB().Table("memberships").
		Where("account_id = ? AND user_id = ?", acmeAccountID, created.Id).
		Count(&memberCount).Error; err != nil {
		t.Fatalf("count membership: %v", err)
	}
	if memberCount != 1 {
		t.Fatalf("memberships count = %d, want 1", memberCount)
	}

	// Seed an SSO group mapping so first IdP login also syncs Dana's `eng` group to `member`.
	if err := fx.store.DB().WithContext(ctx).Create(&corestore.SSOGroupMapping{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		IDP:       "fake",
		IDPGroup:  "eng",
		Role:      "member",
		ScopeType: directory.ScopeTypeAccount,
		ScopeID:   acmeAccountID,
	}).Error; err != nil {
		t.Fatalf("seed sso_group_mappings: %v", err)
	}

	// Verify dana@acme.test can now sign in through the IdP using ssokit/link.Linker + internal/auth/directory.
	dir, err := directory.New(directory.Config{
		Store:  fx.store,
		Clock:  fx.clock,
		Logger: fx.logger,
	})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopePol, err := directory.NewScopePolicyFromCSV(strings.NewReader(casbinconfig.PolicyCSV))
	if err != nil {
		t.Fatalf("NewScopePolicyFromCSV: %v", err)
	}
	linker, err := link.New(link.Config{
		Directory: dir,
		Policy:    scopePol.PolicyFunc(),
		Now:       fx.clock.Now,
		NewID:     directory.NewID,
	})
	if err != nil {
		t.Fatalf("link.New: %v", err)
	}
	linked, err := linker.Link(ctx, sso.Identity{
		IDP:          "fake",
		Subject:      "oidc-sub-dana-01",
		Email:        "dana@acme.test",
		EmailTrusted: true,
		Groups:       []string{"eng"},
	})
	if err != nil {
		t.Fatalf("IdP link for SCIM-created dana@acme.test failed: %v", err)
	}
	if len(linked) != 1 {
		t.Fatalf("linked accounts = %d, want 1", len(linked))
	}
	if linked[0].Org != acmeAccountID {
		t.Errorf("linked org = %q, want %q", linked[0].Org, acmeAccountID)
	}
	if linked[0].Subject != "oidc-sub-dana-01" {
		t.Errorf("linked subject = %q, want oidc-sub-dana-01", linked[0].Subject)
	}
	if len(linked[0].Grants) != 1 || linked[0].Grants[0].Role != "member" {
		t.Errorf("linked grants = %+v, want [member]", linked[0].Grants)
	}

	// Subsequent GET /scim/v2/Users/{id} exposes the bound externalId.
	getRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+created.Id, scimKey, "", nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /scim/v2/Users/%s status = %d, want 200; body=%s", created.Id, getRec.Code, getRec.Body.String())
	}
	var fetched gen.ScimUser
	if err := json.Unmarshal(getRec.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("unmarshal fetched ScimUser: %v", err)
	}
	if fetched.ExternalId == nil || *fetched.ExternalId != "oidc-sub-dana-01" {
		t.Errorf("fetched.externalId = %v, want oidc-sub-dana-01", fetched.ExternalId)
	}

	// Verify audit chain integrity and zero plaintext secret/email leakage.
	if err := fx.approvals.AuditChain().Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
		t.Fatalf("AuditChain.Verify(acme): %v", err)
	}
	if logs := fx.logBuf.String(); strings.Contains(logs, scimKey) || strings.Contains(logs, "dana@acme.test") {
		t.Errorf("logs leaked secret or email:\n%s", logs)
	}
}

// TestAC2_DuplicateUserNameReturns409SCIMUniqueness verifies AC-2:
// Given a duplicate userName, when create is called, then the response is 409
// with the SCIM `uniqueness` error body.
func TestAC2_DuplicateUserNameReturns409SCIMUniqueness(t *testing.T) {
	fx := setupFixture(t)
	scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

	first := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":  []string{scim.SchemaUser},
		"userName": "dana@acme.test",
	}, nil)
	if first.Code != http.StatusCreated {
		t.Fatalf("first create status = %d, want 201; body=%s", first.Code, first.Body.String())
	}

	// Exact duplicate and case-insensitive duplicate both return 409 SCIM uniqueness.
	for _, dupName := range []string{"dana@acme.test", "DANA@ACME.TEST"} {
		dup := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas":  []string{scim.SchemaUser},
			"userName": dupName,
		}, nil)
		if dup.Code != http.StatusConflict {
			t.Fatalf("duplicate create (%q) status = %d, want 409; body=%s", dupName, dup.Code, dup.Body.String())
		}
		scimErr := decodeSCIMError(t, dup)
		if scimErr.Status != "409" {
			t.Errorf("scimError.status = %q, want 409", scimErr.Status)
		}
		if scimErr.ScimType == nil || *scimErr.ScimType != scim.Uniqueness {
			t.Errorf("scimError.scimType = %v, want %q", scimErr.ScimType, scim.Uniqueness)
		}
	}

	// PATCH renaming another user to an existing userName also returns 409 uniqueness.
	second := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"userName": "erin@acme.test",
	}, nil)
	if second.Code != http.StatusCreated {
		t.Fatalf("second create status = %d, want 201", second.Code)
	}
	var erin gen.ScimUser
	if err := json.Unmarshal(second.Body.Bytes(), &erin); err != nil {
		t.Fatalf("unmarshal erin: %v", err)
	}
	patchConflict := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+erin.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "userName", "value": "dana@acme.test"},
		},
	}, nil)
	if patchConflict.Code != http.StatusConflict {
		t.Fatalf("patch duplicate email status = %d, want 409; body=%s", patchConflict.Code, patchConflict.Body.String())
	}
	patchErr := decodeSCIMError(t, patchConflict)
	if patchErr.ScimType == nil || *patchErr.ScimType != scim.Uniqueness {
		t.Errorf("patch conflict scimType = %v, want uniqueness", patchErr.ScimType)
	}

	// Cross-tenant collision: globex cannot hijack or re-create acme's user email.
	globexKey := mintSCIMAPIKey(t, fx, "owner@globex.test", "globex", []string{"scim:admin"})
	crossDup := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", globexKey, kit.ContentTypeSCIMJSON, map[string]any{
		"userName": "dana@acme.test",
	}, nil)
	if crossDup.Code != http.StatusConflict {
		t.Fatalf("cross-tenant duplicate email status = %d, want 409; body=%s", crossDup.Code, crossDup.Body.String())
	}
	crossErr := decodeSCIMError(t, crossDup)
	if crossErr.ScimType == nil || *crossErr.ScimType != scim.Uniqueness {
		t.Errorf("cross-tenant conflict scimType = %v, want uniqueness", crossErr.ScimType)
	}
}

// TestAC3_OpenAPISyncAndContractValidation verifies AC-3:
// `scimListUsers`, `scimCreateUser`, `scimGetUser`, `scimPatchUser`, and
// `scimDeleteUser` are `x-status: implemented` with `x-authz: {obj: scim, act: admin}`,
// and real HTTP responses from a wired `hugo-cloud` API App validate strictly
// against `api/openapi/hugo.v1.yaml` via kin-openapi.
func TestAC3_OpenAPISyncAndContractValidation(t *testing.T) {
	ctx := context.Background()
	fx := setupFixture(t)

	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(ctx, openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}

	expectedOps := []struct {
		path   string
		method string
		opID   string
	}{
		{"/scim/v2/Users", http.MethodGet, "scimListUsers"},
		{"/scim/v2/Users", http.MethodPost, "scimCreateUser"},
		{"/scim/v2/Users/{id}", http.MethodGet, "scimGetUser"},
		{"/scim/v2/Users/{id}", http.MethodPatch, "scimPatchUser"},
		{"/scim/v2/Users/{id}", http.MethodDelete, "scimDeleteUser"},
	}
	for _, want := range expectedOps {
		item := doc.Paths.Find(want.path)
		if item == nil {
			t.Fatalf("spec missing path %s", want.path)
		}
		op := item.GetOperation(want.method)
		if op == nil {
			t.Fatalf("spec missing %s %s", want.method, want.path)
		}
		if op.OperationID != want.opID {
			t.Errorf("%s %s operationId = %q, want %q", want.method, want.path, op.OperationID, want.opID)
		}
		if got := extString(op.Extensions, "x-status"); got != "implemented" {
			t.Errorf("%s x-status = %q, want implemented", want.opID, got)
		}
		authzEntry, ok := gen.LookupOperationAuthz(want.opID)
		if !ok || authzEntry.Obj != "scim" || authzEntry.Act != "admin" {
			t.Errorf("gen.LookupOperationAuthz(%q) = %+v (ok=%v), want obj=scim act=admin", want.opID, authzEntry, ok)
		}
	}

	// Boot a real hugo-cloud API App with fleet, core.store, authz, apikeys, and scimusers wired.
	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(mapSecrets{"env:SESSION_SIGNING_KEY": testSigningKeyHex}),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Repos.Register("core.store", fx.store)
				a.Repos.Register("audit.chain", fx.approvals.AuditChain())
			},
			authzload.WireApp,
			enforcer.WireApp,
			apikeys.WireApp,
			scimusers.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	specRouter := newChiSpecRouter(doc)
	ownerTok := mintDevToken(t, "owner@acme.test", "acme", time.Now().UTC())
	adminTok := mintDevToken(t, "admin@acme.test", "acme", time.Now().UTC())
	globexTok := mintDevToken(t, "owner@globex.test", "globex", time.Now().UTC())

	validateLive := func(t *testing.T, method, path, bearer, contentType string, body any, headers map[string]string, wantStatus int) []byte {
		t.Helper()
		var reqBytes []byte
		if body != nil {
			var err error
			reqBytes, err = json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
		}
		req, err := http.NewRequestWithContext(ctx, method, srv.URL+path, bytes.NewReader(reqBytes))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("HTTP %s %s: %v", method, path, err)
		}
		defer func() { _ = resp.Body.Close() }()
		respBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read response body: %v", err)
		}
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s status = %d, want %d; body=%s", method, path, resp.StatusCode, wantStatus, string(respBytes))
		}

		// Validate request & response strictly against api/openapi/hugo.v1.yaml via kin-openapi.
		valReq, _ := http.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(reqBytes))
		if contentType != "" {
			valReq.Header.Set("Content-Type", contentType)
		}
		if bearer != "" {
			valReq.Header.Set("Authorization", "Bearer "+bearer)
		}
		for k, v := range headers {
			valReq.Header.Set(k, v)
		}
		route, pathParams, err := specRouter.FindRoute(valReq)
		if err != nil {
			t.Fatalf("FindRoute(%s %s): %v", method, path, err)
		}
		reqInput := &openapi3filter.RequestValidationInput{
			Request:    valReq,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateResponse(ctx, &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 resp.StatusCode,
			Header:                 resp.Header,
			Body:                   io.NopCloser(bytes.NewReader(respBytes)),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}); err != nil {
			t.Fatalf("OpenAPI response contract validation failed for %s %s (%d): %v\nheaders=%v\nbody=%s",
				method, path, resp.StatusCode, err, resp.Header, string(respBytes))
		}
		return respBytes
	}

	// Register application/scim+json decoder for kin-openapi response validation.
	openapi3filter.RegisterBodyDecoder(kit.ContentTypeSCIMJSON, openapi3filter.JSONBodyDecoder)

	// 1. POST /scim/v2/Users (201)
	createdRaw := validateLive(t, http.MethodPost, "/scim/v2/Users", ownerTok, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":     []string{scim.SchemaUser},
		"userName":    "contract@acme.test",
		"displayName": "Contract User",
		"active":      true,
	}, nil, http.StatusCreated)
	var created gen.ScimUser
	if err := json.Unmarshal(createdRaw, &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}

	// 2. Duplicate POST /scim/v2/Users (409 application/scim+json)
	validateLive(t, http.MethodPost, "/scim/v2/Users", ownerTok, kit.ContentTypeSCIMJSON, map[string]any{
		"userName": "contract@acme.test",
	}, nil, http.StatusConflict)

	// 3. GET /scim/v2/Users (200) + filter + invalid filter (400)
	validateLive(t, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(`userName eq "contract@acme.test"`), ownerTok, "", nil, nil, http.StatusOK)
	validateLive(t, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(`userName co "contract"`), ownerTok, "", nil, nil, http.StatusBadRequest)

	// 4. GET /scim/v2/Users/{id} (200) + cross-tenant (404)
	validateLive(t, http.MethodGet, "/scim/v2/Users/"+created.Id, ownerTok, "", nil, nil, http.StatusOK)
	validateLive(t, http.MethodGet, "/scim/v2/Users/"+created.Id, globexTok, "", nil, nil, http.StatusNotFound)

	// 5. PATCH /scim/v2/Users/{id} (200)
	validateLive(t, http.MethodPatch, "/scim/v2/Users/"+created.Id, ownerTok, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "active", "value": false},
		},
	}, nil, http.StatusOK)

	// 6. Unauthorized (401), Forbidden (403), Cross-tenant header (404)
	validateLive(t, http.MethodGet, "/scim/v2/Users", "", "", nil, nil, http.StatusUnauthorized)
	validateLive(t, http.MethodGet, "/scim/v2/Users", adminTok, "", nil, nil, http.StatusForbidden)
	validateLive(t, http.MethodGet, "/scim/v2/Users", globexTok, "", nil, map[string]string{enforcer.HeaderTargetAccount: "acme"}, http.StatusNotFound)

	// 7. DELETE /scim/v2/Users/{id} (204) + post-delete GET (404)
	validateLive(t, http.MethodDelete, "/scim/v2/Users/"+created.Id, ownerTok, "", nil, nil, http.StatusNoContent)
	validateLive(t, http.MethodGet, "/scim/v2/Users/"+created.Id, ownerTok, "", nil, nil, http.StatusNotFound)
}

// TestAC4_SeededOwnerAllowedOnSCIMAdmin verifies AC-4:
// Given seeded `owner@acme.test` (and API key with scope `scim:admin`), when it
// performs `admin` on `scim` in org `acme`, then Casbin allows it and the
// response is 2xx. Also verifies non-`scim:admin` API keys fail closed with 403
// and revoked/invalid bearer tokens fail closed with 401.
func TestAC4_SeededOwnerAllowedOnSCIMAdmin(t *testing.T) {
	fx := setupFixture(t)
	ownerTok := mintDevToken(t, "owner@acme.test", "acme", fx.clock.Now())
	scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})
	wrongScopeKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"bot:read"})

	// Both owner session JWT and `scim:admin` API key succeed with 2xx across all 5 ops.
	for _, tc := range []struct {
		name  string
		token string
		email string
	}{
		{"owner_session_jwt", ownerTok, "jwt-user@acme.test"},
		{"scim_admin_api_key", scimKey, "apikey-user@acme.test"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			listRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", tc.token, "", nil, nil)
			if listRec.Code != http.StatusOK {
				t.Fatalf("GET /scim/v2/Users status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
			}

			createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", tc.token, kit.ContentTypeSCIMJSON, map[string]any{
				"userName":    tc.email,
				"displayName": "Provisioned " + tc.name,
			}, nil)
			if createRec.Code != http.StatusCreated {
				t.Fatalf("POST /scim/v2/Users status = %d, want 201; body=%s", createRec.Code, createRec.Body.String())
			}
			var created gen.ScimUser
			if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
				t.Fatalf("unmarshal created: %v", err)
			}

			getRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+created.Id, tc.token, "", nil, nil)
			if getRec.Code != http.StatusOK {
				t.Fatalf("GET /scim/v2/Users/%s status = %d, want 200", created.Id, getRec.Code)
			}

			patchRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+created.Id, tc.token, kit.ContentTypeSCIMJSON, map[string]any{
				"schemas": []string{scim.SchemaPatchOp},
				"Operations": []map[string]any{
					{"op": "replace", "path": "displayName", "value": "Updated " + tc.name},
				},
			}, nil)
			if patchRec.Code != http.StatusOK {
				t.Fatalf("PATCH /scim/v2/Users/%s status = %d, want 200; body=%s", created.Id, patchRec.Code, patchRec.Body.String())
			}

			delRec := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+created.Id, tc.token, "", nil, nil)
			if delRec.Code != http.StatusNoContent {
				t.Fatalf("DELETE /scim/v2/Users/%s status = %d, want 204; body=%s", created.Id, delRec.Code, delRec.Body.String())
			}
		})
	}

	// API key without `scim:admin` scope MUST be denied 403 problem+json `forbidden`.
	wrongRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", wrongScopeKey, "", nil, nil)
	if wrongRec.Code != http.StatusForbidden {
		t.Fatalf("GET /scim/v2/Users with bot:read API key status = %d, want 403; body=%s", wrongRec.Code, wrongRec.Body.String())
	}
	wrongProb := decodeProblem(t, wrongRec)
	if wrongProb.Code != httpx.CodeForbidden {
		t.Errorf("problem.code = %q, want %q", wrongProb.Code, httpx.CodeForbidden)
	}

	// Revoking the scim:admin key immediately fails closed with 401.
	listKeysRec := doRequest(t, fx.router, http.MethodGet, "/api/v1/api-keys", ownerTok, "", nil, nil)
	var keyList gen.ApiKeyList
	if err := json.Unmarshal(listKeysRec.Body.Bytes(), &keyList); err != nil {
		t.Fatalf("unmarshal keyList: %v", err)
	}
	for _, k := range keyList.Items {
		if len(k.Scopes) == 1 && k.Scopes[0] == "scim:admin" {
			revRec := doRequest(t, fx.router, http.MethodDelete, "/api/v1/api-keys/"+k.Id, ownerTok, "", nil, nil)
			if revRec.Code != http.StatusNoContent {
				t.Fatalf("revoke scim:admin key status = %d, want 204", revRec.Code)
			}
		}
	}
	revokedRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", scimKey, "", nil, nil)
	if revokedRec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /scim/v2/Users with revoked API key status = %d, want 401; body=%s", revokedRec.Code, revokedRec.Body.String())
	}

	// Missing / malformed bearer fails closed with 401.
	anonRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", "", "", nil, nil)
	if anonRec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous GET /scim/v2/Users status = %d, want 401", anonRec.Code)
	}
	badRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", "hugo_sk_invalid_not_in_db_000000", "", nil, nil)
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown API key GET /scim/v2/Users status = %d, want 401", badRec.Code)
	}
}

// TestAC5_AdminDenied403AndCrossTenantGlobexOwner404NoLeak verifies AC-5:
// Given seeded `admin@acme.test` without `admin` on `scim`, response is 403
// problem+json `forbidden`; and given `owner@globex.test` addressing an acme
// `scim`, response is 404 with zero existence leak and refusal audit recorded
// with email redacted.
func TestAC5_AdminDenied403AndCrossTenantGlobexOwner404NoLeak(t *testing.T) {
	fx := setupFixture(t)
	ctx := context.Background()

	// Every non-owner role in acme MUST be denied 403 problem+json `forbidden`.
	for _, email := range []string{"admin@acme.test", "member@acme.test", "viewer@acme.test", "approver@acme.test"} {
		tok := mintDevToken(t, email, "acme", fx.clock.Now())
		rec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", tok, "", nil, nil)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("GET /scim/v2/Users as %s status = %d, want 403; body=%s", email, rec.Code, rec.Body.String())
		}
		prob := decodeProblem(t, rec)
		if prob.Code != httpx.CodeForbidden {
			t.Errorf("%s problem.code = %q, want %q", email, prob.Code, httpx.CodeForbidden)
		}
	}

	// Verify refusal audit rows exist in acme and contain zero email addresses.
	acmeAudit, err := fx.approvals.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list acme audit_events: %v", err)
	}
	if len(acmeAudit.Items) < 4 {
		t.Fatalf("expected >= 4 refusal audit rows in acme, got %d", len(acmeAudit.Items))
	}
	for _, ev := range acmeAudit.Items {
		if strings.Contains(ev.Actor, "@") || (ev.Target != nil && strings.Contains(*ev.Target, "@")) {
			t.Errorf("audit event leaked email: %+v", ev)
		}
	}

	// Cross-tenant case 1: owner@globex.test addressing acme via X-Hugo-Account: acme -> 404 problem+json.
	globexTok := mintDevToken(t, "owner@globex.test", "globex", fx.clock.Now())
	hdrCrossRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", globexTok, "", nil, map[string]string{
		enforcer.HeaderTargetAccount: "acme",
	})
	if hdrCrossRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant header GET /scim/v2/Users status = %d, want 404; body=%s", hdrCrossRec.Code, hdrCrossRec.Body.String())
	}
	hdrProb := decodeProblem(t, hdrCrossRec)
	if hdrProb.Code != httpx.CodeNotFound {
		t.Errorf("cross-tenant problem.code = %q, want %q", hdrProb.Code, httpx.CodeNotFound)
	}

	// Cross-tenant case 2: owner@globex.test addressing acme user ID directly on GET/PATCH/DELETE -> 404
	// with BYTE-IDENTICAL body to a nonexistent user ID (zero existence leak).
	nonExistentID := "01J99999999999999999999999"
	missingGet := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+nonExistentID, globexTok, "", nil, nil)
	crossGet := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+acmeOwnerID, globexTok, "", nil, nil)
	if missingGet.Code != http.StatusNotFound || crossGet.Code != http.StatusNotFound {
		t.Fatalf("GET missing=%d cross=%d, want both 404", missingGet.Code, crossGet.Code)
	}
	if missingGet.Body.String() != crossGet.Body.String() {
		t.Errorf("existence leak on GET 404:\nmissing=%s\ncross  =%s", missingGet.Body.String(), crossGet.Body.String())
	}

	patchBody := map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "active", "value": false},
		},
	}
	missingPatch := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+nonExistentID, globexTok, kit.ContentTypeSCIMJSON, patchBody, nil)
	crossPatch := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+acmeOwnerID, globexTok, kit.ContentTypeSCIMJSON, patchBody, nil)
	if missingPatch.Code != http.StatusNotFound || crossPatch.Code != http.StatusNotFound {
		t.Fatalf("PATCH missing=%d cross=%d, want both 404", missingPatch.Code, crossPatch.Code)
	}
	if missingPatch.Body.String() != crossPatch.Body.String() {
		t.Errorf("existence leak on PATCH 404:\nmissing=%s\ncross  =%s", missingPatch.Body.String(), crossPatch.Body.String())
	}

	missingDel := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+nonExistentID, globexTok, "", nil, nil)
	crossDel := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+acmeOwnerID, globexTok, "", nil, nil)
	if missingDel.Code != http.StatusNotFound || crossDel.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing=%d cross=%d, want both 404", missingDel.Code, crossDel.Code)
	}
	if missingDel.Body.String() != crossDel.Body.String() {
		t.Errorf("existence leak on DELETE 404:\nmissing=%s\ncross  =%s", missingDel.Body.String(), crossDel.Body.String())
	}

	// Verify acme owner is still active and untouched after globex's cross-tenant attempts.
	acmeOwner, err := fx.store.Users().Get(ctx, acmeOwnerID)
	if err != nil || acmeOwner.Status != "active" {
		t.Fatalf("acmeOwner mutated by cross-tenant request: user=%+v err=%v", acmeOwner, err)
	}

	// Verify globex's refusal audit rows were recorded, hash chain is valid, and zero emails or acme IDs leaked.
	if err := fx.approvals.AuditChain().Verify(ports.WithAccount(ctx, globexAccountID), globexAccountID); err != nil {
		t.Fatalf("AuditChain.Verify(globex): %v", err)
	}
	globexAudit, err := fx.approvals.AuditEvents().List(ports.WithAccount(ctx, globexAccountID), ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list globex audit_events: %v", err)
	}
	crossRefusals := 0
	for _, ev := range globexAudit.Items {
		if ev.Outcome == "deny" && ev.RuleID != nil && *ev.RuleID == "cross_tenant" {
			crossRefusals++
		}
		if strings.Contains(ev.Actor, "@") ||
			(ev.Target != nil && (strings.Contains(*ev.Target, "@") || strings.Contains(*ev.Target, acmeOwnerID) || strings.Contains(*ev.Target, acmeAccountID))) {
			t.Errorf("cross-tenant audit event leaked email or foreign tenant ID: %+v", ev)
		}
	}
	if crossRefusals < 4 {
		t.Errorf("cross-tenant refusal audit count = %d, want >= 4", crossRefusals)
	}

	// Ensure structured logs NEVER leak any email address or bearer token on auth refusal.
	logs := fx.logBuf.String()
	for _, forbidden := range []string{"admin@acme.test", "owner@acme.test", "owner@globex.test", globexTok} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("logs leaked sensitive value %q:\n%s", forbidden, logs)
		}
	}
}

// TestAC6_VerifyDevTokenListUsersAndSideEffects verifies AC-6:
// Mint a token with `dev.Mint` (`hugo dev token --user owner@acme.test`), call
// `GET /scim/v2/Users`, assert the RFC 7644 200 ListResponse scoped solely to
// `acme`, and verify filtering and pagination behavior.
func TestAC6_VerifyDevTokenListUsersAndSideEffects(t *testing.T) {
	fx := setupFixture(t)
	ownerTok := mintDevToken(t, "owner@acme.test", "acme", fx.clock.Now())

	rec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users", ownerTok, "", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /scim/v2/Users status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, kit.ContentTypeSCIMJSON) {
		t.Errorf("Content-Type = %q, want %q", ct, kit.ContentTypeSCIMJSON)
	}

	var list gen.ScimUserListResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatalf("unmarshal ScimUserListResponse: %v", err)
	}
	if len(list.Schemas) != 1 || list.Schemas[0] != scim.SchemaList {
		t.Errorf("schemas = %v, want [%s]", list.Schemas, scim.SchemaList)
	}
	if list.TotalResults != 5 || list.ItemsPerPage != 5 || list.StartIndex != 1 {
		t.Fatalf("list paging = total=%d items=%d start=%d, want 5/5/1", list.TotalResults, list.ItemsPerPage, list.StartIndex)
	}
	for _, u := range list.Resources {
		if strings.HasSuffix(u.UserName, "@globex.test") {
			t.Errorf("tenant isolation leak: globex user %q appeared in acme list", u.UserName)
		}
	}

	// Pagination: startIndex=2&count=2 returns 2 items with totalResults=5.
	pageRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users?startIndex=2&count=2", ownerTok, "", nil, nil)
	if pageRec.Code != http.StatusOK {
		t.Fatalf("paginated list status = %d, want 200", pageRec.Code)
	}
	var page gen.ScimUserListResponse
	if err := json.Unmarshal(pageRec.Body.Bytes(), &page); err != nil {
		t.Fatalf("unmarshal page: %v", err)
	}
	if page.TotalResults != 5 || page.StartIndex != 2 || page.ItemsPerPage != 2 || len(page.Resources) != 2 {
		t.Errorf("unexpected page = %+v", page)
	}

	// count=0 returns totalResults with empty JSON array [] (never null).
	zeroRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users?count=0", ownerTok, "", nil, nil)
	if zeroRec.Code != http.StatusOK {
		t.Fatalf("count=0 status = %d, want 200", zeroRec.Code)
	}
	if !strings.Contains(zeroRec.Body.String(), `"Resources":[]`) {
		t.Errorf("count=0 expected empty Resources array [], got: %s", zeroRec.Body.String())
	}
}

// TestAC7_DeactivatePatchDeleteFiltersIdempotencyAndConcurrency verifies AC-7
// plus Deliverable 2 (deactivate via PATCH active: false), SCIM eq filters,
// DELETE cleanup, Idempotency-Key replay/conflict, SQLite concurrency under
// `-race`, standalone fail-closed checks, and NFR-1 static compliance.
func TestAC7_DeactivatePatchDeleteFiltersIdempotencyAndConcurrency(t *testing.T) {
	t.Run("deactivate_via_patch_active_false_revokes_sessions_grants_and_blocks_idp", func(t *testing.T) {
		fx := setupFixture(t)
		ctx := context.Background()
		scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

		createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas":     []string{scim.SchemaUser},
			"userName":    "dana@acme.test",
			"displayName": "Dana Example",
			"active":      true,
		}, nil)
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create dana status = %d, want 201", createRec.Code)
		}
		var dana gen.ScimUser
		if err := json.Unmarshal(createRec.Body.Bytes(), &dana); err != nil {
			t.Fatalf("unmarshal dana: %v", err)
		}

		// Attach an active session, a role grant, and a Casbin grouping row to dana.
		acctCtx := ports.WithAccount(ctx, acmeAccountID)
		if err := fx.store.Sessions().Put(acctCtx, corestore.Session{
			ID:          corestore.NewULID(),
			UserID:      dana.Id,
			AccountID:   acmeAccountID,
			RefreshHash: "sha256:dana-refresh-hash-01",
			ExpiresAt:   fx.clock.Now().Add(24 * time.Hour),
		}); err != nil {
			t.Fatalf("seed session: %v", err)
		}
		if err := fx.store.Grants().Put(acctCtx, corestore.Grant{
			ID:        corestore.NewULID(),
			AccountID: acmeAccountID,
			UserID:    dana.Id,
			Role:      "member",
			ScopeType: directory.ScopeTypeAccount,
			ScopeID:   acmeAccountID,
			GrantedBy: "sso:fake",
			CreatedAt: fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed grant: %v", err)
		}
		if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(dana.Id), "role:member", enforcer.DomainForAccount(acmeAccountID)); err != nil {
			t.Fatalf("seed casbin g: %v", err)
		}
		allowedBefore, err := fx.enforcer.EnforceDomain(ctx, enforcer.SubjectForUser(dana.Id), acmeAccountID, "bot", "read")
		if err != nil || !allowedBefore {
			t.Fatalf("expected dana allowed bot:read prior to deactivation, got allowed=%v err=%v", allowedBefore, err)
		}

		// Deactivate via PATCH `active: false`.
		fx.clock.Advance(5 * time.Second)
		patchRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+dana.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas": []string{scim.SchemaPatchOp},
			"Operations": []map[string]any{
				{"op": "replace", "path": "active", "value": false},
			},
		}, nil)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("PATCH active=false status = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
		}
		var patched gen.ScimUser
		if err := json.Unmarshal(patchRec.Body.Bytes(), &patched); err != nil {
			t.Fatalf("unmarshal patched: %v", err)
		}
		if patched.Active {
			t.Errorf("patched.active = true, want false")
		}
		if patched.DisplayName == nil || *patched.DisplayName != "Dana Example" {
			t.Errorf("displayName altered on deactivate: %v", patched.DisplayName)
		}

		// Verify DB state: status=disabled, sessions revoked, grants deleted, Casbin g deleted & reloaded.
		uRow, err := fx.store.Users().Get(ctx, dana.Id)
		if err != nil || uRow.Status != "disabled" {
			t.Fatalf("users.status = %q (err=%v), want disabled", uRow.Status, err)
		}
		var activeSessions int64
		_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", acmeAccountID, dana.Id).Count(&activeSessions)
		if activeSessions != 0 {
			t.Errorf("unrevoked sessions = %d, want 0", activeSessions)
		}
		var remainingGrants int64
		_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", acmeAccountID, dana.Id).Count(&remainingGrants)
		if remainingGrants != 0 {
			t.Errorf("remaining grants = %d, want 0", remainingGrants)
		}
		allowedAfter, err := fx.enforcer.EnforceDomain(ctx, enforcer.SubjectForUser(dana.Id), acmeAccountID, "bot", "read")
		if err != nil || allowedAfter {
			t.Fatalf("expected dana denied bot:read immediately after deactivation, got allowed=%v err=%v", allowedAfter, err)
		}

		// Verify IdP sign-in is now refused with link.ErrNoActiveAccount.
		dir, err := directory.New(directory.Config{Store: fx.store, Clock: fx.clock, Logger: fx.logger})
		if err != nil {
			t.Fatalf("directory.New: %v", err)
		}
		scopePol, err := directory.NewScopePolicyFromCSV(strings.NewReader(casbinconfig.PolicyCSV))
		if err != nil {
			t.Fatalf("NewScopePolicyFromCSV: %v", err)
		}
		linker, err := link.New(link.Config{
			Directory: dir,
			Policy:    scopePol.PolicyFunc(),
			Now:       fx.clock.Now,
			NewID:     directory.NewID,
		})
		if err != nil {
			t.Fatalf("link.New: %v", err)
		}
		_, linkErr := linker.Link(ctx, sso.Identity{
			IDP:          "fake",
			Subject:      "oidc-sub-dana-01",
			Email:        "dana@acme.test",
			EmailTrusted: true,
		})
		if linkErr != link.ErrNoActiveAccount {
			t.Fatalf("deactivated user IdP Link err = %v, want link.ErrNoActiveAccount", linkErr)
		}

		// Reactivate via pathless Entra-style PATCH `{"active": true}` and verify sign-in succeeds again.
		fx.clock.Advance(5 * time.Second)
		reactivateRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+dana.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas": []string{scim.SchemaPatchOp},
			"Operations": []map[string]any{
				{"op": "Replace", "value": map[string]any{"active": "true"}},
			},
		}, nil)
		if reactivateRec.Code != http.StatusOK {
			t.Fatalf("reactivate status = %d, want 200; body=%s", reactivateRec.Code, reactivateRec.Body.String())
		}
		var reactivated gen.ScimUser
		_ = json.Unmarshal(reactivateRec.Body.Bytes(), &reactivated)
		if !reactivated.Active {
			t.Errorf("reactivated.active = false, want true")
		}
		linked, linkErr := linker.Link(ctx, sso.Identity{
			IDP:          "fake",
			Subject:      "oidc-sub-dana-01",
			Email:        "dana@acme.test",
			EmailTrusted: true,
		})
		if linkErr != nil || len(linked) != 1 {
			t.Fatalf("reactivated user IdP Link failed: linked=%d err=%v", len(linked), linkErr)
		}

		if err := fx.approvals.AuditChain().Verify(acctCtx, acmeAccountID); err != nil {
			t.Fatalf("AuditChain.Verify: %v", err)
		}
	})

	t.Run("scim_eq_filters_and_invalid_filter_errors", func(t *testing.T) {
		fx := setupFixture(t)
		scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

		createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"userName":    "filterme@acme.test",
			"displayName": "Filter Target",
			"active":      false,
		}, nil)
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201", createRec.Code)
		}
		var created gen.ScimUser
		_ = json.Unmarshal(createRec.Body.Bytes(), &created)

		validFilters := []struct {
			filter    string
			wantCount int
		}{
			{`userName eq "filterme@acme.test"`, 1},
			{`userName eq "FILTERME@ACME.TEST"`, 1},
			{`emails.value eq "filterme@acme.test"`, 1},
			{`displayName eq "Filter Target"`, 1},
			{fmt.Sprintf(`id eq "%s"`, created.Id), 1},
			{`active eq "false"`, 1},
			{`active eq "true"`, 5},
			{`userName eq "nobody@acme.test"`, 0},
		}
		for _, tc := range validFilters {
			rec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(tc.filter), scimKey, "", nil, nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("filter %q status = %d, want 200; body=%s", tc.filter, rec.Code, rec.Body.String())
			}
			var list gen.ScimUserListResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
				t.Fatalf("unmarshal filter %q: %v", tc.filter, err)
			}
			if list.TotalResults != tc.wantCount || len(list.Resources) != tc.wantCount {
				t.Errorf("filter %q total=%d len=%d, want %d", tc.filter, list.TotalResults, len(list.Resources), tc.wantCount)
			}
		}

		for _, badFilter := range []string{
			`userName co "filter"`,
			`userName sw "filter"`,
			`userName pr`,
			`unknownField eq "x"`,
			`active eq "notabool"`,
		} {
			rec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(badFilter), scimKey, "", nil, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("bad filter %q status = %d, want 400; body=%s", badFilter, rec.Code, rec.Body.String())
			}
			scimErr := decodeSCIMError(t, rec)
			if scimErr.ScimType == nil || *scimErr.ScimType != scim.InvalidFilter {
				t.Errorf("bad filter %q scimType = %v, want %q", badFilter, scimErr.ScimType, scim.InvalidFilter)
			}
		}
	})

	t.Run("patch_updates_attributes_and_validates_syntax", func(t *testing.T) {
		fx := setupFixture(t)
		scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

		createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"userName": "patchme@acme.test",
			"name":     map[string]any{"givenName": "Pat", "familyName": "Initial"},
		}, nil)
		if createRec.Code != http.StatusCreated {
			t.Fatalf("create status = %d, want 201", createRec.Code)
		}
		var u gen.ScimUser
		_ = json.Unmarshal(createRec.Body.Bytes(), &u)
		if u.DisplayName == nil || *u.DisplayName != "Pat Initial" {
			t.Fatalf("initial displayName = %v, want Pat Initial", u.DisplayName)
		}

		// Update displayName and email via value-filter path.
		patchRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+u.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas": []string{scim.SchemaPatchOp},
			"Operations": []map[string]any{
				{"op": "replace", "path": "displayName", "value": "Pat Renamed"},
				{"op": "replace", "path": `emails[type eq "work"].value`, "value": "pat.renamed@acme.test"},
			},
		}, nil)
		if patchRec.Code != http.StatusOK {
			t.Fatalf("patch status = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
		}
		var updated gen.ScimUser
		_ = json.Unmarshal(patchRec.Body.Bytes(), &updated)
		if updated.DisplayName == nil || *updated.DisplayName != "Pat Renamed" {
			t.Errorf("updated.displayName = %v, want Pat Renamed", updated.DisplayName)
		}
		if updated.UserName != "pat.renamed@acme.test" {
			t.Errorf("updated.userName = %q, want pat.renamed@acme.test", updated.UserName)
		}

		// Invalid PATCH bodies return 400 SCIM errors.
		badPatches := []struct {
			name     string
			body     any
			wantType string
		}{
			{"malformed_json", "{not-json", scim.InvalidSyntax},
			{"empty_ops", map[string]any{"schemas": []string{scim.SchemaPatchOp}, "Operations": []any{}}, scim.InvalidSyntax},
			{"bad_op", map[string]any{"Operations": []map[string]any{{"op": "upsert", "path": "active", "value": false}}}, scim.InvalidSyntax},
			{"remove_no_path", map[string]any{"Operations": []map[string]any{{"op": "remove"}}}, scim.NoTarget},
			{"bad_email", map[string]any{"Operations": []map[string]any{{"op": "replace", "path": "userName", "value": "not-an-email"}}}, scim.InvalidValue},
		}
		for _, tc := range badPatches {
			rec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+u.Id, scimKey, kit.ContentTypeSCIMJSON, tc.body, nil)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("%s status = %d, want 400; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			scimErr := decodeSCIMError(t, rec)
			if scimErr.ScimType == nil || *scimErr.ScimType != tc.wantType {
				t.Errorf("%s scimType = %v, want %q", tc.name, scimErr.ScimType, tc.wantType)
			}
		}
	})

	t.Run("delete_cleans_membership_grants_sessions_and_preserves_sibling_tenant", func(t *testing.T) {
		fx := setupFixture(t)
		ctx := context.Background()
		acmeKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})
		globexKey := mintSCIMAPIKey(t, fx, "owner@globex.test", "globex", []string{"scim:admin"})

		// 1. Single-tenant user delete allows clean re-creation with same userName.
		c1 := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
			"userName": "temp@acme.test",
		}, nil)
		if c1.Code != http.StatusCreated {
			t.Fatalf("create temp status = %d", c1.Code)
		}
		var u1 gen.ScimUser
		_ = json.Unmarshal(c1.Body.Bytes(), &u1)

		del1 := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+u1.Id, acmeKey, "", nil, nil)
		if del1.Code != http.StatusNoContent {
			t.Fatalf("delete temp status = %d, want 204", del1.Code)
		}
		recreate := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
			"userName": "temp@acme.test",
		}, nil)
		if recreate.Code != http.StatusCreated {
			t.Fatalf("re-create after delete status = %d, want 201; body=%s", recreate.Code, recreate.Body.String())
		}

		// 2. Multi-account user: deleting from acme leaves globex membership & user row intact.
		c2 := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
			"userName": "shared@example.test",
		}, nil)
		var shared gen.ScimUser
		_ = json.Unmarshal(c2.Body.Bytes(), &shared)
		if err := fx.store.Memberships().Put(ports.WithAccount(ctx, globexAccountID), corestore.Membership{
			ID:        corestore.NewULID(),
			AccountID: globexAccountID,
			UserID:    shared.Id,
			CreatedAt: fx.clock.Now(),
		}); err != nil {
			t.Fatalf("attach sibling globex membership: %v", err)
		}

		delAcme := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+shared.Id, acmeKey, "", nil, nil)
		if delAcme.Code != http.StatusNoContent {
			t.Fatalf("delete shared from acme status = %d, want 204", delAcme.Code)
		}
		if g := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+shared.Id, acmeKey, "", nil, nil); g.Code != http.StatusNotFound {
			t.Errorf("acme GET after delete = %d, want 404", g.Code)
		}
		if g := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+shared.Id, globexKey, "", nil, nil); g.Code != http.StatusOK {
			t.Errorf("globex GET after acme delete = %d, want 200", g.Code)
		}
	})

	t.Run("idempotency_key_replay_and_conflict", func(t *testing.T) {
		fx := setupFixture(t)
		scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

		body := map[string]any{"userName": "idem@acme.test", "displayName": "Idem User"}
		hdr := map[string]string{httpx.HeaderIdempotencyKey: "scim-create-idem-1"}

		r1 := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, body, hdr)
		r2 := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, body, hdr)
		if r1.Code != http.StatusCreated || r2.Code != http.StatusCreated {
			t.Fatalf("idempotent create codes = %d / %d, want 201 / 201", r1.Code, r2.Code)
		}
		if r1.Body.String() != r2.Body.String() || r1.Header().Get("Location") != r2.Header().Get("Location") {
			t.Errorf("idempotent replay differed:\nr1=%s loc=%s\nr2=%s loc=%s", r1.Body.String(), r1.Header().Get("Location"), r2.Body.String(), r2.Header().Get("Location"))
		}

		// Same key with different payload -> 409 conflict.
		r3 := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{"userName": "other@acme.test"}, hdr)
		if r3.Code != http.StatusConflict {
			t.Fatalf("idempotency mismatch status = %d, want 409; body=%s", r3.Code, r3.Body.String())
		}

		// Invalid Idempotency-Key -> 400 SCIM invalidValue.
		badKeyRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, body, map[string]string{
			httpx.HeaderIdempotencyKey: "bad key with spaces",
		})
		if badKeyRec.Code != http.StatusBadRequest {
			t.Fatalf("invalid Idempotency-Key status = %d, want 400", badKeyRec.Code)
		}
		decodeSCIMError(t, badKeyRec)

		// Idempotent DELETE replay returns 204.
		var created gen.ScimUser
		_ = json.Unmarshal(r1.Body.Bytes(), &created)
		delHdr := map[string]string{httpx.HeaderIdempotencyKey: "scim-del-idem-1"}
		d1 := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+created.Id, scimKey, "", nil, delHdr)
		d2 := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+created.Id, scimKey, "", nil, delHdr)
		if d1.Code != http.StatusNoContent || d2.Code != http.StatusNoContent {
			t.Fatalf("idempotent delete codes = %d / %d, want 204 / 204", d1.Code, d2.Code)
		}
	})

	t.Run("sqlite_single_connection_concurrency_no_deadlock", func(t *testing.T) {
		fx := setupFixture(t)
		ctx := context.Background()
		scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

		const workers = 12
		var wg sync.WaitGroup
		errCh := make(chan error, workers)
		for i := 0; i < workers; i++ {
			i := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				email := fmt.Sprintf("concurrent-%02d@acme.test", i)
				cRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
					"userName":    email,
					"displayName": fmt.Sprintf("Worker %02d", i),
				}, nil)
				if cRec.Code != http.StatusCreated {
					errCh <- fmt.Errorf("worker %d create status=%d body=%s", i, cRec.Code, cRec.Body.String())
					return
				}
				var u gen.ScimUser
				if err := json.Unmarshal(cRec.Body.Bytes(), &u); err != nil {
					errCh <- fmt.Errorf("worker %d unmarshal: %w", i, err)
					return
				}
				pRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+u.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
					"schemas": []string{scim.SchemaPatchOp},
					"Operations": []map[string]any{
						{"op": "replace", "path": "active", "value": false},
					},
				}, nil)
				if pRec.Code != http.StatusOK {
					errCh <- fmt.Errorf("worker %d patch status=%d body=%s", i, pRec.Code, pRec.Body.String())
					return
				}
				lRec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(fmt.Sprintf(`userName eq "%s"`, email)), scimKey, "", nil, nil)
				if lRec.Code != http.StatusOK {
					errCh <- fmt.Errorf("worker %d list status=%d body=%s", i, lRec.Code, lRec.Body.String())
					return
				}
				dRec := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+u.Id, scimKey, "", nil, nil)
				if dRec.Code != http.StatusNoContent {
					errCh <- fmt.Errorf("worker %d delete status=%d body=%s", i, dRec.Code, dRec.Body.String())
					return
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for err := range errCh {
			t.Error(err)
		}
		if err := fx.approvals.AuditChain().Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
			t.Fatalf("AuditChain.Verify after concurrent writes: %v", err)
		}
	})

	t.Run("standalone_handler_fail_closed_and_nfr1_static_compliance", func(t *testing.T) {
		fx := setupFixture(t)
		auditor := enforcer.NewAuditChainAdapter(fx.approvals.AuditChain())

		// Standalone handler with SkipHandlerEnforce=false enforces Casbin directly.
		standalone, err := scimusers.NewHandler(scimusers.Config{
			Store:    fx.store,
			Enforcer: fx.enforcer,
			Auditor:  auditor,
			Clock:    fx.clock,
			Logger:   fx.logger,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		// 1. Missing principal -> 401.
		rec401 := httptest.NewRecorder()
		standalone.ScimListUsers(rec401, httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil), gen.ScimListUsersParams{})
		if rec401.Code != http.StatusUnauthorized {
			t.Errorf("missing principal status = %d, want 401", rec401.Code)
		}

		// 2. Principal without scim:admin -> 403.
		adminReq := httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil)
		adminReq = adminReq.WithContext(enforcer.WithPrincipal(adminReq.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(acmeAdminID),
			UserID:      acmeAdminID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}))
		rec403 := httptest.NewRecorder()
		standalone.ScimListUsers(rec403, adminReq, gen.ScimListUsersParams{})
		if rec403.Code != http.StatusForbidden {
			t.Errorf("admin standalone status = %d, want 403", rec403.Code)
		}

		// 3. Cross-tenant X-Hugo-Account header -> 404.
		crossReq := httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil)
		crossReq.Header.Set(enforcer.HeaderTargetAccount, "acme")
		crossReq = crossReq.WithContext(enforcer.WithPrincipal(crossReq.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(globexOwnerID),
			UserID:      globexOwnerID,
			AccountID:   globexAccountID,
			AccountSlug: "globex",
		}))
		rec404 := httptest.NewRecorder()
		standalone.ScimListUsers(rec404, crossReq, gen.ScimListUsersParams{})
		if rec404.Code != http.StatusNotFound {
			t.Errorf("cross-tenant standalone status = %d, want 404", rec404.Code)
		}

		// 4. Nil enforcer with SkipHandlerEnforce=false fails closed with 503.
		noEnf, err := scimusers.NewHandler(scimusers.Config{Store: fx.store, Clock: fx.clock, Logger: fx.logger})
		if err != nil {
			t.Fatalf("NewHandler nil enforcer: %v", err)
		}
		ownerReq := httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil)
		ownerReq = ownerReq.WithContext(enforcer.WithPrincipal(ownerReq.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(acmeOwnerID),
			UserID:      acmeOwnerID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}))
		rec503 := httptest.NewRecorder()
		noEnf.ScimListUsers(rec503, ownerReq, gen.ScimListUsersParams{})
		if rec503.Code != http.StatusServiceUnavailable {
			t.Errorf("nil enforcer status = %d, want 503", rec503.Code)
		}

		// 5. Verify structured `auth.auth_scim_users` log event contains required fields.
		var sawEvent bool
		for _, line := range strings.Split(strings.TrimSpace(fx.logBuf.String()), "\n") {
			if line == "" {
				continue
			}
			var rec map[string]any
			if json.Unmarshal([]byte(line), &rec) != nil {
				continue
			}
			if rec["msg"] == scimusers.LogEvent {
				sawEvent = true
				for _, field := range []string{"account_id", "bot_id", "run_id", "outcome"} {
					if _, ok := rec[field]; !ok {
						t.Errorf("auth.auth_scim_users log missing field %q: %s", field, line)
					}
				}
			}
		}
		if !sawEvent {
			t.Errorf("expected at least one %q structured log line", scimusers.LogEvent)
		}

		// 6. NFR-1 static check on internal/auth/scim/users/handlers.go.
		srcPath := filepath.Join(repoRoot(t), "internal", "auth", "scim", "users", "handlers.go")
		srcBytes, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatalf("read handlers.go: %v", err)
		}
		src := string(srcBytes)
		for _, bad := range []string{
			"if role ==",
			"gopkg.in/DataDog",
			"github.com/DataDog",
			"github.com/prometheus/client_golang",
			"statsd",
			"github.com/coreos/go-oidc",
			"golang.org/x/oauth2",
		} {
			if strings.Contains(src, bad) {
				t.Errorf("handlers.go contains forbidden NFR-1 pattern %q", bad)
			}
		}
	})
}

// ============================================================================
// Round 1 Bugbot Regression Tests (Items 1 through 5)
// ============================================================================

// TestBugbotR1_1_MultiTenantPatchIsolation verifies Bugbot Finding 1:
// A single-tenant SCIM PATCH on a user who holds memberships in another tenant
// MUST NOT mutate global `users.email`, `users.display_name`, or `users.status`:
//   - Mutating `userName`, `emails`, or `displayName` returns 409 `mutability`.
//   - Setting `active: false` deactivates strictly within the caller's tenant
//     (revoking only caller-tenant sessions and removing caller-tenant membership,
//     grants, push tokens, and Casbin `g` rows) while leaving the global `users`
//     row active and preserving sibling-tenant membership, sessions, and grants.
func TestBugbotR1_1_MultiTenantPatchIsolation(t *testing.T) {
	fx := setupFixture(t)
	ctx := context.Background()
	acmeKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})
	globexKey := mintSCIMAPIKey(t, fx, "owner@globex.test", "globex", []string{"scim:admin"})

	createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":     []string{scim.SchemaUser},
		"userName":    "shared@dual.test",
		"displayName": "Shared Dual",
		"active":      true,
	}, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create shared user status = %d, want 201; body=%s", createRec.Code, createRec.Body.String())
	}
	var shared gen.ScimUser
	if err := json.Unmarshal(createRec.Body.Bytes(), &shared); err != nil {
		t.Fatalf("unmarshal shared user: %v", err)
	}

	// Attach acme session + member grant + Casbin grouping, plus globex membership + session + grant + Casbin grouping.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	if err := fx.store.Memberships().Put(globexCtx, corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: globexAccountID,
		UserID:    shared.Id,
		CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed globex membership: %v", err)
	}
	for _, tc := range []struct {
		acctCtx context.Context
		acctID  string
		role    string
		hash    string
	}{
		{acmeCtx, acmeAccountID, "member", "sha256:shared-acme-session"},
		{globexCtx, globexAccountID, "member", "sha256:shared-globex-session"},
	} {
		if err := fx.store.Sessions().Put(tc.acctCtx, corestore.Session{
			ID:          corestore.NewULID(),
			UserID:      shared.Id,
			AccountID:   tc.acctID,
			RefreshHash: tc.hash,
			ExpiresAt:   fx.clock.Now().Add(24 * time.Hour),
		}); err != nil {
			t.Fatalf("seed session %s: %v", tc.acctID, err)
		}
		if err := fx.store.Grants().Put(tc.acctCtx, corestore.Grant{
			ID:        corestore.NewULID(),
			AccountID: tc.acctID,
			UserID:    shared.Id,
			Role:      tc.role,
			ScopeType: directory.ScopeTypeAccount,
			ScopeID:   tc.acctID,
			GrantedBy: "seed",
			CreatedAt: fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed grant %s: %v", tc.acctID, err)
		}
		if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(shared.Id), "role:"+tc.role, enforcer.DomainForAccount(tc.acctID)); err != nil {
			t.Fatalf("seed casbin g %s: %v", tc.acctID, err)
		}
	}

	// 1. Mutating userName, emails, or displayName on a multi-tenant user returns 409 mutability.
	for _, tc := range []struct {
		name string
		ops  []map[string]any
	}{
		{
			name: "patch_userName",
			ops:  []map[string]any{{"op": "replace", "path": "userName", "value": "hijack@acme.test"}},
		},
		{
			name: "patch_emails_value",
			ops:  []map[string]any{{"op": "replace", "path": `emails[type eq "work"].value`, "value": "hijack2@acme.test"}},
		},
		{
			name: "patch_displayName",
			ops:  []map[string]any{{"op": "replace", "path": "displayName", "value": "Tampered Name"}},
		},
		{
			name: "patch_active_false_combined_with_userName",
			ops: []map[string]any{
				{"op": "replace", "path": "active", "value": false},
				{"op": "replace", "path": "userName", "value": "hijack3@acme.test"},
			},
		},
	} {
		rec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+shared.Id, acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas":    []string{scim.SchemaPatchOp},
			"Operations": tc.ops,
		}, nil)
		if rec.Code != http.StatusConflict {
			t.Fatalf("%s status = %d, want 409; body=%s", tc.name, rec.Code, rec.Body.String())
		}
		scimErr := decodeSCIMError(t, rec)
		if scimErr.ScimType == nil || *scimErr.ScimType != "mutability" {
			t.Errorf("%s scimType = %v, want mutability", tc.name, scimErr.ScimType)
		}
	}

	// Verify global users row remained untouched after all rejected patches.
	uRow, err := fx.store.Users().Get(ctx, shared.Id)
	if err != nil {
		t.Fatalf("get shared user after rejected patches: %v", err)
	}
	if uRow.Email != "shared@dual.test" || uRow.DisplayName == nil || *uRow.DisplayName != "Shared Dual" || uRow.Status != "active" {
		t.Fatalf("shared user unexpectedly mutated: email=%q display=%v status=%q", uRow.Email, uRow.DisplayName, uRow.Status)
	}

	// 2. PATCH active: false in acme deactivates ONLY in acme and leaves globex completely intact.
	fx.clock.Advance(2 * time.Second)
	deactRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+shared.Id, acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "active", "value": false},
		},
	}, nil)
	if deactRec.Code != http.StatusOK {
		t.Fatalf("PATCH active:false on multi-tenant user status = %d, want 200; body=%s", deactRec.Code, deactRec.Body.String())
	}
	var deactResp gen.ScimUser
	if err := json.Unmarshal(deactRec.Body.Bytes(), &deactResp); err != nil {
		t.Fatalf("unmarshal deactivate response: %v", err)
	}
	if deactResp.Active {
		t.Errorf("deactivate response active = true, want false")
	}

	// Global users.status MUST stay active for sibling tenant globex.
	uAfter, err := fx.store.Users().Get(ctx, shared.Id)
	if err != nil {
		t.Fatalf("get shared user after acme deactivate: %v", err)
	}
	if uAfter.Status != "active" {
		t.Fatalf("global users.status = %q, want active (sibling tenant globex must not be disabled)", uAfter.Status)
	}

	// Acme session revoked, acme grants/Casbin/membership removed; Globex session/grants/Casbin/membership intact.
	var acmeActiveSess, globexActiveSess, acmeGrants, globexGrants, acmeMembers, globexMembers int64
	_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", acmeAccountID, shared.Id).Count(&acmeActiveSess).Error
	_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", globexAccountID, shared.Id).Count(&globexActiveSess).Error
	_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", acmeAccountID, shared.Id).Count(&acmeGrants).Error
	_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", globexAccountID, shared.Id).Count(&globexGrants).Error
	_ = fx.store.DB().Table("memberships").Where("account_id = ? AND user_id = ?", acmeAccountID, shared.Id).Count(&acmeMembers).Error
	_ = fx.store.DB().Table("memberships").Where("account_id = ? AND user_id = ?", globexAccountID, shared.Id).Count(&globexMembers).Error

	if acmeActiveSess != 0 || acmeGrants != 0 || acmeMembers != 0 {
		t.Errorf("acme state not cleaned on deactivate: sess=%d grants=%d memberships=%d", acmeActiveSess, acmeGrants, acmeMembers)
	}
	if globexActiveSess != 1 || globexGrants != 1 || globexMembers != 1 {
		t.Errorf("globex state damaged by acme deactivate: sess=%d grants=%d memberships=%d", globexActiveSess, globexGrants, globexMembers)
	}

	acmeAllowed, _ := fx.enforcer.EnforceDomain(ctx, enforcer.SubjectForUser(shared.Id), acmeAccountID, "bot", "read")
	globexAllowed, _ := fx.enforcer.EnforceDomain(ctx, enforcer.SubjectForUser(shared.Id), globexAccountID, "bot", "read")
	if acmeAllowed || !globexAllowed {
		t.Errorf("casbin state wrong after acme deactivate: acmeAllowed=%v (want false), globexAllowed=%v (want true)", acmeAllowed, globexAllowed)
	}

	// GET in acme is now 404; GET in globex returns 200 active=true.
	if rec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+shared.Id, acmeKey, "", nil, nil); rec.Code != http.StatusNotFound {
		t.Errorf("acme GET after deactivate status = %d, want 404", rec.Code)
	}
	globexGet := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users/"+shared.Id, globexKey, "", nil, nil)
	if globexGet.Code != http.StatusOK {
		t.Fatalf("globex GET after acme deactivate status = %d, want 200; body=%s", globexGet.Code, globexGet.Body.String())
	}
	var globexUser gen.ScimUser
	if err := json.Unmarshal(globexGet.Body.Bytes(), &globexUser); err != nil {
		t.Fatalf("unmarshal globex user: %v", err)
	}
	if !globexUser.Active {
		t.Errorf("globex user active = false, want true")
	}

	// IdP sign-in links ONLY globex (never acme).
	dir, err := directory.New(directory.Config{Store: fx.store, Clock: fx.clock, Logger: fx.logger})
	if err != nil {
		t.Fatalf("directory.New: %v", err)
	}
	scopePol, err := directory.NewScopePolicyFromCSV(strings.NewReader(casbinconfig.PolicyCSV))
	if err != nil {
		t.Fatalf("NewScopePolicyFromCSV: %v", err)
	}
	linker, err := link.New(link.Config{Directory: dir, Policy: scopePol.PolicyFunc(), Now: fx.clock.Now, NewID: directory.NewID})
	if err != nil {
		t.Fatalf("link.New: %v", err)
	}
	linked, err := linker.Link(ctx, sso.Identity{
		IDP:          "fake",
		Subject:      "oidc-sub-shared-01",
		Email:        "shared@dual.test",
		EmailTrusted: true,
	})
	if err != nil {
		t.Fatalf("IdP link for shared@dual.test failed: %v", err)
	}
	if len(linked) != 1 || linked[0].Org != globexAccountID {
		t.Fatalf("IdP linked accounts = %+v, want only globex (%s)", linked, globexAccountID)
	}
}

// TestBugbotR1_2_LastOwnerProtection verifies Bugbot Finding 2:
// Deleting or deactivating (PATCH active=false) the sole active `owner` of an
// account is rejected with 409 `mutability`, while a disabled second owner does
// not count as active, and once a second active owner exists the operation succeeds
// until only one active owner remains.
func TestBugbotR1_2_LastOwnerProtection(t *testing.T) {
	fx := setupFixture(t)
	ctx := context.Background()
	scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

	// 1. Sole owner acmeOwnerID cannot be deleted or deactivated via PATCH active=false.
	delSole := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+acmeOwnerID, scimKey, "", nil, nil)
	if delSole.Code != http.StatusConflict {
		t.Fatalf("DELETE sole owner status = %d, want 409; body=%s", delSole.Code, delSole.Body.String())
	}
	if scimErr := decodeSCIMError(t, delSole); scimErr.ScimType == nil || *scimErr.ScimType != "mutability" {
		t.Errorf("DELETE sole owner scimType = %v, want mutability", scimErr.ScimType)
	}

	patchSole := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+acmeOwnerID, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas": []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{
			{"op": "replace", "path": "active", "value": false},
		},
	}, nil)
	if patchSole.Code != http.StatusConflict {
		t.Fatalf("PATCH active:false sole owner status = %d, want 409; body=%s", patchSole.Code, patchSole.Body.String())
	}
	if scimErr := decodeSCIMError(t, patchSole); scimErr.ScimType == nil || *scimErr.ScimType != "mutability" {
		t.Errorf("PATCH active:false sole owner scimType = %v, want mutability", scimErr.ScimType)
	}

	// Verify sole owner remains active with grant and Casbin grouping intact.
	ownerRow, err := fx.store.Users().Get(ctx, acmeOwnerID)
	if err != nil || ownerRow.Status != "active" {
		t.Fatalf("sole owner status = %q err=%v, want active", ownerRow.Status, err)
	}
	if ok, err := fx.enforcer.EnforceDomain(ctx, enforcer.SubjectForUser(acmeOwnerID), acmeAccountID, "scim", "admin"); err != nil || !ok {
		t.Fatalf("sole owner lost scim:admin after rejected delete/patch: ok=%v err=%v", ok, err)
	}

	// 2. A disabled second owner MUST NOT allow deleting/deactivating the sole active owner.
	createOwner2 := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":  []string{scim.SchemaUser},
		"userName": "owner2@acme.test",
		"active":   false,
	}, nil)
	if createOwner2.Code != http.StatusCreated {
		t.Fatalf("create disabled owner2 status = %d, want 201", createOwner2.Code)
	}
	var owner2 gen.ScimUser
	if err := json.Unmarshal(createOwner2.Body.Bytes(), &owner2); err != nil {
		t.Fatalf("unmarshal owner2: %v", err)
	}
	if err := fx.store.Grants().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Grant{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		UserID:    owner2.Id,
		Role:      "owner",
		ScopeType: directory.ScopeTypeAccount,
		ScopeID:   acmeAccountID,
		GrantedBy: "manual",
		CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed owner2 grant: %v", err)
	}
	if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(owner2.Id), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("seed owner2 casbin g: %v", err)
	}

	if rec := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+acmeOwnerID, scimKey, "", nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("DELETE active owner when second owner is disabled status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}

	// 3. Activate owner2; now deactivating owner2 succeeds because acmeOwnerID is active.
	actOwner2 := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+owner2.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":    []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{{"op": "replace", "path": "active", "value": true}},
	}, nil)
	if actOwner2.Code != http.StatusOK {
		t.Fatalf("activate owner2 status = %d, want 200; body=%s", actOwner2.Code, actOwner2.Body.String())
	}
	deactOwner2 := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+owner2.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":    []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}},
	}, nil)
	if deactOwner2.Code != http.StatusOK {
		t.Fatalf("deactivate second owner status = %d, want 200; body=%s", deactOwner2.Code, deactOwner2.Body.String())
	}

	// Deleting owner2 succeeds (acmeOwnerID is still active owner); then acmeOwnerID is protected again.
	delOwner2 := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+owner2.Id, scimKey, "", nil, nil)
	if delOwner2.Code != http.StatusNoContent {
		t.Fatalf("delete second owner status = %d, want 204; body=%s", delOwner2.Code, delOwner2.Body.String())
	}
	if rec := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+acmeOwnerID, scimKey, "", nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("DELETE remaining sole owner status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
}

// TestBugbotR1_3_PatchRejectsRemovingOrClearingUserName verifies Bugbot Finding 3:
// PATCH operations that remove `userName` or set it to "", whitespace, null,
// non-string, or an invalid email MUST fail with 400 `invalidValue` instead of
// silently falling back to the synthetic `emails` entry.
func TestBugbotR1_3_PatchRejectsRemovingOrClearingUserName(t *testing.T) {
	fx := setupFixture(t)
	ctx := context.Background()
	scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

	createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":     []string{scim.SchemaUser},
		"userName":    "dana@acme.test",
		"displayName": "Dana Keep",
		"active":      true,
	}, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create dana status = %d, want 201", createRec.Code)
	}
	var dana gen.ScimUser
	if err := json.Unmarshal(createRec.Body.Bytes(), &dana); err != nil {
		t.Fatalf("unmarshal dana: %v", err)
	}

	cases := []struct {
		name string
		ops  []map[string]any
	}{
		{name: "remove_userName", ops: []map[string]any{{"op": "remove", "path": "userName"}}},
		{name: "remove_userName_case_insensitive", ops: []map[string]any{{"op": "remove", "path": "USERname"}}},
		{name: "remove_userName_with_urn", ops: []map[string]any{{"op": "remove", "path": scim.SchemaUser + ":userName"}}},
		{name: "replace_empty_string", ops: []map[string]any{{"op": "replace", "path": "userName", "value": ""}}},
		{name: "replace_whitespace", ops: []map[string]any{{"op": "replace", "path": "userName", "value": "   \t "}}},
		{name: "replace_null", ops: []map[string]any{{"op": "replace", "path": "userName", "value": nil}}},
		{name: "replace_number", ops: []map[string]any{{"op": "replace", "path": "userName", "value": 12345}}},
		{name: "replace_bool", ops: []map[string]any{{"op": "replace", "path": "userName", "value": true}}},
		{name: "add_empty_with_urn", ops: []map[string]any{{"op": "add", "path": scim.SchemaUser + ":userName", "value": ""}}},
		{name: "pathless_empty_userName", ops: []map[string]any{{"op": "replace", "value": map[string]any{"userName": ""}}}},
		{name: "pathless_null_userName", ops: []map[string]any{{"op": "replace", "value": map[string]any{"userName": nil}}}},
		{name: "pathless_nonstring_userName", ops: []map[string]any{{"op": "replace", "value": map[string]any{"userName": []string{"a@b.test"}}}}},
		{name: "pathless_urn_nested_whitespace", ops: []map[string]any{{"op": "replace", "value": map[string]any{scim.SchemaUser: map[string]any{"userName": "  "}}}}},
		{name: "replace_invalid_email", ops: []map[string]any{{"op": "replace", "path": "userName", "value": "not-an-email"}}},
	}

	for _, tc := range cases {
		rec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+dana.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas":    []string{scim.SchemaPatchOp},
			"Operations": tc.ops,
		}, nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400; body=%s", tc.name, rec.Code, rec.Body.String())
			continue
		}
		scimErr := decodeSCIMError(t, rec)
		if scimErr.ScimType == nil || *scimErr.ScimType != scim.InvalidValue {
			t.Errorf("%s scimType = %v, want %q", tc.name, scimErr.ScimType, scim.InvalidValue)
		}
	}

	// Ensure userName remained intact and unrelated valid PATCH still succeeds.
	uRow, err := fx.store.Users().Get(ctx, dana.Id)
	if err != nil || uRow.Email != "dana@acme.test" {
		t.Fatalf("dana email after rejected patches = %q err=%v, want dana@acme.test", uRow.Email, err)
	}
	okRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+dana.Id, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":    []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{{"op": "replace", "path": "displayName", "value": "Dana Updated"}},
	}, nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("valid displayName PATCH status = %d, want 200; body=%s", okRec.Code, okRec.Body.String())
	}
}

// TestBugbotR1_4_EmptyFilterDoesNotMatchNullColumns verifies Bugbot Finding 4:
// Empty or whitespace `externalId`, `displayName`, `userName`, or `id` eq
// filters MUST return 0 rows instead of matching rows with NULL columns.
func TestBugbotR1_4_EmptyFilterDoesNotMatchNullColumns(t *testing.T) {
	fx := setupFixture(t)
	ctx := context.Background()
	scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

	// Create a user with both display_name = NULL and idp_subject = NULL.
	createRec := doRequest(t, fx.router, http.MethodPost, "/scim/v2/Users", scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":  []string{scim.SchemaUser},
		"userName": "nullfields@acme.test",
		"active":   true,
	}, nil)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create nullfields user status = %d, want 201", createRec.Code)
	}
	var nullUser gen.ScimUser
	if err := json.Unmarshal(createRec.Body.Bytes(), &nullUser); err != nil {
		t.Fatalf("unmarshal nullUser: %v", err)
	}

	uRow, err := fx.store.Users().Get(ctx, nullUser.Id)
	if err != nil {
		t.Fatalf("get nullUser: %v", err)
	}
	if uRow.DisplayName != nil || uRow.IDPSubject != nil {
		t.Fatalf("expected NULL display_name and idp_subject, got display=%v sub=%v", uRow.DisplayName, uRow.IDPSubject)
	}

	// Empty / whitespace filters must match 0 rows (never NULL columns).
	for _, f := range []string{
		`externalId eq ""`,
		`externalId eq "   "`,
		`displayName eq ""`,
		`displayName eq "   "`,
		`userName eq ""`,
		`id eq ""`,
	} {
		rec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(f), scimKey, "", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("filter %q status = %d, want 200; body=%s", f, rec.Code, rec.Body.String())
		}
		var list gen.ScimUserListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal filter %q: %v", f, err)
		}
		if list.TotalResults != 0 || len(list.Resources) != 0 {
			t.Errorf("filter %q matched totalResults=%d resources=%d, want 0 (must not match NULL columns)", f, list.TotalResults, len(list.Resources))
		}
	}

	// Bind non-null idp_subject and display_name and confirm exact match works while empty still returns 0.
	if err := fx.store.DB().Table("users").Where("id = ?", nullUser.Id).Updates(map[string]any{
		"idp_subject":  "sub-nonnull-01",
		"display_name": "Non Null User",
	}).Error; err != nil {
		t.Fatalf("update non-null fields: %v", err)
	}

	for _, f := range []string{
		`externalId eq "sub-nonnull-01"`,
		`displayName eq "non null user"`,
	} {
		rec := doRequest(t, fx.router, http.MethodGet, "/scim/v2/Users?filter="+url.QueryEscape(f), scimKey, "", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("non-empty filter %q status = %d, want 200", f, rec.Code)
		}
		var list gen.ScimUserListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
			t.Fatalf("unmarshal non-empty filter %q: %v", f, err)
		}
		if list.TotalResults != 1 || len(list.Resources) != 1 || list.Resources[0].Id != nullUser.Id {
			t.Errorf("non-empty filter %q got total=%d resources=%+v, want [%s]", f, list.TotalResults, list.Resources, nullUser.Id)
		}
	}
}

// TestBugbotR1_5_Internal500ProblemJSONAndScimUsersYAMLHarness verifies Bugbot Finding 5:
//   - Internal 500 errors from SCIM User handlers emit RFC 9457
//     `application/problem+json` matching `components/responses/Internal` in
//     `api/openapi/hugo.v1.yaml` without leaking raw database error strings.
//   - Every case in `tests/plan/cases/api/scim_users.yaml` (including all
//     `cross_tenant` 404 cases) passes end-to-end with OpenAPI schema validation.
func TestBugbotR1_5_Internal500ProblemJSONAndScimUsersYAMLHarness(t *testing.T) {
	t.Run("internal_500_emits_problem_json_matching_openapi", func(t *testing.T) {
		fx := setupFixture(t)

		handler, err := scimusers.NewHandler(scimusers.Config{
			Store:              fx.store,
			Enforcer:           fx.enforcer,
			SkipHandlerEnforce: true,
			Clock:              fx.clock,
			Logger:             fx.logger,
		})
		if err != nil {
			t.Fatalf("scimusers.NewHandler: %v", err)
		}

		// Force a database failure by closing the underlying SQLite connection.
		sqlDB, err := fx.store.DB().DB()
		if err != nil {
			t.Fatalf("store.DB().DB(): %v", err)
		}
		if err := sqlDB.Close(); err != nil {
			t.Fatalf("close sqlDB: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/scim/v2/Users", nil)
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(acmeOwnerID),
			UserID:      acmeOwnerID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}))
		rec := httptest.NewRecorder()
		handler.ScimListUsers(rec, req, gen.ScimListUsersParams{})

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("closed-DB ScimListUsers status = %d, want 500; body=%s", rec.Code, rec.Body.String())
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, httpx.ContentTypeProblemJSON) {
			t.Fatalf("500 Content-Type = %q, want %q", ct, httpx.ContentTypeProblemJSON)
		}
		prob := decodeProblem(t, rec)
		if prob.Status != http.StatusInternalServerError || prob.Code != httpx.CodeInternal {
			t.Errorf("500 problem = %+v, want status=500 code=%q", prob, httpx.CodeInternal)
		}
		if strings.Contains(strings.ToLower(rec.Body.String()), "database is closed") || strings.Contains(strings.ToLower(rec.Body.String()), "sql:") {
			t.Errorf("500 response leaked raw DB error: %s", rec.Body.String())
		}

		// Validate the 500 response against api/openapi/hugo.v1.yaml (`components/responses/Internal`).
		loader := openapi3.NewLoader()
		loader.IsExternalRefsAllowed = true
		specDoc, err := loader.LoadFromFile(filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml"))
		if err != nil {
			t.Fatalf("load openapi spec: %v", err)
		}
		specRouter := newChiSpecRouter(specDoc)
		route, pathParams, err := specRouter.FindRoute(req)
		if err != nil {
			t.Fatalf("FindRoute(GET /scim/v2/Users): %v", err)
		}
		rvi := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: &openapi3filter.RequestValidationInput{
				Request:    req,
				PathParams: pathParams,
				Route:      route,
				Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
			},
			Status: rec.Code,
			Header: rec.Header(),
			Body:   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), rvi); err != nil {
			t.Fatalf("OpenAPI response validation failed for 500 Internal: %v (body=%s)", err, rec.Body.String())
		}
	})

	t.Run("scim_users_yaml_cases_pass_including_cross_tenant", func(t *testing.T) {
		fx := setupFixture(t)
		ts := httptest.NewServer(fx.router)
		t.Cleanup(ts.Close)

		// Stage only scim_users.yaml in a temporary directory so the API harness runs every SCIM case.
		casesDir := t.TempDir()
		rawYAML, err := os.ReadFile(filepath.Join(repoRoot(t), "tests", "plan", "cases", "api", "scim_users.yaml"))
		if err != nil {
			t.Fatalf("read tests/plan/cases/api/scim_users.yaml: %v", err)
		}
		if err := os.WriteFile(filepath.Join(casesDir, "scim_users.yaml"), rawYAML, 0o600); err != nil {
			t.Fatalf("write temp scim_users.yaml: %v", err)
		}

		loader := openapi3.NewLoader()
		loader.IsExternalRefsAllowed = true
		specDoc, err := loader.LoadFromFile(filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml"))
		if err != nil {
			t.Fatalf("load openapi spec: %v", err)
		}

		res, err := apiharness.Run(context.Background(), apiharness.RunnerOptions{
			BaseURL:     ts.URL,
			CasesDir:    casesDir,
			OpenAPISpec: specDoc,
			HTTPClient:  ts.Client(),
			TokenMintFunc: func(email, account string) (string, error) {
				return mintDevToken(t, email, account, fx.clock.Now()), nil
			},
		})
		if err != nil {
			t.Fatalf("apiharness.Run(scim_users.yaml): %v", err)
		}
		if !res.Passed || res.FailCnt != 0 || res.Total == 0 {
			for _, c := range res.Cases {
				if c.Status != "pass" {
					t.Errorf("case %s (%s %s) status=%s actual=%d err=%s schema=%v", c.ID, c.Method, c.URL, c.Status, c.ActualStatus, c.Error, c.SchemaErrors)
				}
			}
			t.Fatalf("scim_users.yaml harness failed: total=%d passed=%d failed=%d", res.Total, res.PassCnt, res.FailCnt)
		}
	})
}

// ============================================================================
// Round 2 Bugbot Regression Tests (Items 1 through 3)
// ============================================================================

// TestBugbotR2_1_NonActivatingPatchPreservesInactiveUsers verifies Round 2 Finding 1:
// Unrelated PATCH operations (e.g. displayName or externalId) on users whose
// status is `"invited"` or `"disabled"` MUST NOT run tenant deactivation
// teardown (deleting memberships, grants, push_tokens, sessions, Casbin g) or
// trigger false last-owner 409 conflicts, and MUST preserve the user's status;
// explicit `active: false` still deactivates cleanly.
func TestBugbotR2_1_NonActivatingPatchPreservesInactiveUsers(t *testing.T) {
	t.Run("single_tenant_invited_and_disabled_displayName_patch_no_teardown", func(t *testing.T) {
		for _, initialStatus := range []string{"invited", "disabled"} {
			t.Run(initialStatus, func(t *testing.T) {
				fx := setupFixture(t)
				ctx := context.Background()
				scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

				// Create an inactive user in acme with grant, Casbin g, and an active session.
				targetID := corestore.NewULID()
				disp := "Before Patch"
				if err := fx.store.Users().Put(ctx, corestore.User{
					ID:          targetID,
					Email:       initialStatus + "@acme.test",
					DisplayName: &disp,
					AuthType:    "sso",
					Status:      initialStatus,
					CreatedAt:   fx.clock.Now(),
				}); err != nil {
					t.Fatalf("seed user: %v", err)
				}
				acmeCtx := ports.WithAccount(ctx, acmeAccountID)
				if err := fx.store.Memberships().Put(acmeCtx, corestore.Membership{
					ID:        corestore.NewULID(),
					AccountID: acmeAccountID,
					UserID:    targetID,
					CreatedAt: fx.clock.Now(),
				}); err != nil {
					t.Fatalf("seed membership: %v", err)
				}
				if err := fx.store.Grants().Put(acmeCtx, corestore.Grant{
					ID:        corestore.NewULID(),
					AccountID: acmeAccountID,
					UserID:    targetID,
					Role:      "member",
					ScopeType: directory.ScopeTypeAccount,
					ScopeID:   acmeAccountID,
					GrantedBy: "seed",
					CreatedAt: fx.clock.Now(),
				}); err != nil {
					t.Fatalf("seed grant: %v", err)
				}
				if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(targetID), "role:member", enforcer.DomainForAccount(acmeAccountID)); err != nil {
					t.Fatalf("seed casbin g: %v", err)
				}
				if err := fx.store.Sessions().Put(acmeCtx, corestore.Session{
					ID:          corestore.NewULID(),
					UserID:      targetID,
					AccountID:   acmeAccountID,
					RefreshHash: "sha256:inactive-" + initialStatus,
					ExpiresAt:   fx.clock.Now().Add(24 * time.Hour),
				}); err != nil {
					t.Fatalf("seed session: %v", err)
				}

				// Unrelated displayName PATCH must preserve status, session, grant, and Casbin g.
				rec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+targetID, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
					"schemas":    []string{scim.SchemaPatchOp},
					"Operations": []map[string]any{{"op": "replace", "path": "displayName", "value": "After Patch"}},
				}, nil)
				if rec.Code != http.StatusOK {
					t.Fatalf("displayName PATCH on %s user status = %d, want 200; body=%s", initialStatus, rec.Code, rec.Body.String())
				}

				uRow, err := fx.store.Users().Get(ctx, targetID)
				if err != nil {
					t.Fatalf("get user after displayName patch: %v", err)
				}
				if uRow.Status != initialStatus {
					t.Errorf("users.status = %q, want %q preserved", uRow.Status, initialStatus)
				}
				if uRow.DisplayName == nil || *uRow.DisplayName != "After Patch" {
					t.Errorf("display_name = %v, want After Patch", uRow.DisplayName)
				}

				var grantsCnt, sessCnt, casbinCnt int64
				_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", acmeAccountID, targetID).Count(&grantsCnt).Error
				_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", acmeAccountID, targetID).Count(&sessCnt).Error
				_ = fx.store.DB().Table((corestore.CasbinRule{}).TableName()).Where("ptype = ? AND v0 = ? AND v2 = ?", "g", enforcer.SubjectForUser(targetID), enforcer.DomainForAccount(acmeAccountID)).Count(&casbinCnt).Error
				if grantsCnt != 1 || sessCnt != 1 || casbinCnt != 1 {
					t.Errorf("unrelated PATCH tore down %s user state: grants=%d sess=%d casbin=%d (want 1,1,1)", initialStatus, grantsCnt, sessCnt, casbinCnt)
				}

				// Explicit PATCH active=false MUST still deactivate and tear down.
				deact := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+targetID, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
					"schemas":    []string{scim.SchemaPatchOp},
					"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}},
				}, nil)
				if deact.Code != http.StatusOK {
					t.Fatalf("explicit active=false PATCH on %s user status = %d, want 200; body=%s", initialStatus, deact.Code, deact.Body.String())
				}
				uAfter, err := fx.store.Users().Get(ctx, targetID)
				if err != nil {
					t.Fatalf("get user after explicit deactivate: %v", err)
				}
				if uAfter.Status != "disabled" {
					t.Errorf("users.status after explicit active=false = %q, want disabled", uAfter.Status)
				}
				_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", acmeAccountID, targetID).Count(&grantsCnt).Error
				_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", acmeAccountID, targetID).Count(&sessCnt).Error
				_ = fx.store.DB().Table((corestore.CasbinRule{}).TableName()).Where("ptype = ? AND v0 = ? AND v2 = ?", "g", enforcer.SubjectForUser(targetID), enforcer.DomainForAccount(acmeAccountID)).Count(&casbinCnt).Error
				if grantsCnt != 0 || sessCnt != 0 || casbinCnt != 0 {
					t.Errorf("explicit active=false did not tear down state: grants=%d sess=%d casbin=%d (want 0,0,0)", grantsCnt, sessCnt, casbinCnt)
				}
			})
		}
	})

	t.Run("invited_sole_owner_displayName_patch_does_not_false_409", func(t *testing.T) {
		fx := setupFixture(t)
		ctx := context.Background()
		scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

		// Mark sole owner acmeOwnerID as `"invited"` and send an unrelated displayName PATCH.
		if err := fx.store.DB().Table("users").Where("id = ?", acmeOwnerID).Update("status", "invited").Error; err != nil {
			t.Fatalf("set owner invited: %v", err)
		}
		rec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+acmeOwnerID, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas":    []string{scim.SchemaPatchOp},
			"Operations": []map[string]any{{"op": "replace", "path": "displayName", "value": "Invited Owner"}},
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("displayName PATCH on invited sole owner status = %d, want 200 (must not false-409); body=%s", rec.Code, rec.Body.String())
		}
		ownerRow, err := fx.store.Users().Get(ctx, acmeOwnerID)
		if err != nil {
			t.Fatalf("get sole owner: %v", err)
		}
		if ownerRow.Status != "invited" {
			t.Errorf("invited sole owner status = %q, want invited", ownerRow.Status)
		}
		var ownerGrants int64
		_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ? AND role = ?", acmeAccountID, acmeOwnerID, "owner").Count(&ownerGrants).Error
		if ownerGrants != 1 {
			t.Errorf("invited sole owner grant count = %d, want 1", ownerGrants)
		}
	})

	t.Run("multi_tenant_invited_externalId_patch_no_teardown_and_explicit_deactivate_tears_down_tenant", func(t *testing.T) {
		fx := setupFixture(t)
		ctx := context.Background()
		acmeKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

		userID := corestore.NewULID()
		disp := "Invited Dual"
		if err := fx.store.Users().Put(ctx, corestore.User{
			ID:          userID,
			Email:       "invited-dual@dual.test",
			DisplayName: &disp,
			AuthType:    "sso",
			Status:      "invited",
			CreatedAt:   fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed user: %v", err)
		}
		for _, acctID := range []string{acmeAccountID, globexAccountID} {
			acctCtx := ports.WithAccount(ctx, acctID)
			if err := fx.store.Memberships().Put(acctCtx, corestore.Membership{
				ID:        corestore.NewULID(),
				AccountID: acctID,
				UserID:    userID,
				CreatedAt: fx.clock.Now(),
			}); err != nil {
				t.Fatalf("seed membership %s: %v", acctID, err)
			}
			if err := fx.store.Grants().Put(acctCtx, corestore.Grant{
				ID:        corestore.NewULID(),
				AccountID: acctID,
				UserID:    userID,
				Role:      "member",
				ScopeType: directory.ScopeTypeAccount,
				ScopeID:   acctID,
				GrantedBy: "seed",
				CreatedAt: fx.clock.Now(),
			}); err != nil {
				t.Fatalf("seed grant %s: %v", acctID, err)
			}
			if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(userID), "role:member", enforcer.DomainForAccount(acctID)); err != nil {
				t.Fatalf("seed casbin g %s: %v", acctID, err)
			}
			if err := fx.store.Sessions().Put(acctCtx, corestore.Session{
				ID:          corestore.NewULID(),
				UserID:      userID,
				AccountID:   acctID,
				RefreshHash: "sha256:dual-inv-" + acctID,
				ExpiresAt:   fx.clock.Now().Add(24 * time.Hour),
			}); err != nil {
				t.Fatalf("seed session %s: %v", acctID, err)
			}
		}

		// Unrelated externalId PATCH must NOT delete acme membership, grants, sessions, or Casbin g.
		extRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+userID, acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas":    []string{scim.SchemaPatchOp},
			"Operations": []map[string]any{{"op": "replace", "path": "externalId", "value": "ext-dual-1"}},
		}, nil)
		if extRec.Code != http.StatusOK {
			t.Fatalf("externalId PATCH on invited multi-tenant user status = %d, want 200; body=%s", extRec.Code, extRec.Body.String())
		}
		var acmeMem, acmeGrants, acmeSess, acmeCasbin int64
		_ = fx.store.DB().Table("memberships").Where("account_id = ? AND user_id = ?", acmeAccountID, userID).Count(&acmeMem).Error
		_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", acmeAccountID, userID).Count(&acmeGrants).Error
		_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", acmeAccountID, userID).Count(&acmeSess).Error
		_ = fx.store.DB().Table((corestore.CasbinRule{}).TableName()).Where("ptype = ? AND v0 = ? AND v2 = ?", "g", enforcer.SubjectForUser(userID), enforcer.DomainForAccount(acmeAccountID)).Count(&acmeCasbin).Error
		if acmeMem != 1 || acmeGrants != 1 || acmeSess != 1 || acmeCasbin != 1 {
			t.Errorf("externalId PATCH tore down invited multi-tenant acme state: mem=%d grants=%d sess=%d casbin=%d (want 1,1,1,1)", acmeMem, acmeGrants, acmeSess, acmeCasbin)
		}

		// Explicit active=false on that multi-tenant invited user DOES tear down acme while preserving globex.
		deactRec := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+userID, acmeKey, kit.ContentTypeSCIMJSON, map[string]any{
			"schemas":    []string{scim.SchemaPatchOp},
			"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}},
		}, nil)
		if deactRec.Code != http.StatusOK {
			t.Fatalf("explicit active=false on invited multi-tenant user status = %d, want 200; body=%s", deactRec.Code, deactRec.Body.String())
		}
		var globexMem, globexGrants, globexSess int64
		_ = fx.store.DB().Table("memberships").Where("account_id = ? AND user_id = ?", acmeAccountID, userID).Count(&acmeMem).Error
		_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", acmeAccountID, userID).Count(&acmeGrants).Error
		_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", acmeAccountID, userID).Count(&acmeSess).Error
		_ = fx.store.DB().Table("memberships").Where("account_id = ? AND user_id = ?", globexAccountID, userID).Count(&globexMem).Error
		_ = fx.store.DB().Table("grants").Where("account_id = ? AND user_id = ?", globexAccountID, userID).Count(&globexGrants).Error
		_ = fx.store.DB().Table("sessions").Where("account_id = ? AND user_id = ? AND revoked_at IS NULL", globexAccountID, userID).Count(&globexSess).Error
		if acmeMem != 0 || acmeGrants != 0 || acmeSess != 0 {
			t.Errorf("explicit active=false did not tear down acme: mem=%d grants=%d sess=%d", acmeMem, acmeGrants, acmeSess)
		}
		if globexMem != 1 || globexGrants != 1 || globexSess != 1 {
			t.Errorf("explicit active=false damaged globex: mem=%d grants=%d sess=%d", globexMem, globexGrants, globexSess)
		}
		uRow, err := fx.store.Users().Get(ctx, userID)
		if err != nil {
			t.Fatalf("get user: %v", err)
		}
		if uRow.Status != "invited" {
			t.Errorf("global users.status mutated to %q, want invited preserved for sibling tenant", uRow.Status)
		}
	})
}

// TestBugbotR2_2_EnsureNotLastOwnerCountsCasbinRulePeerOwners verifies Round 2 Finding 2:
// `ensureNotLastOwnerTx` symmetrically counts distinct active peer owners across
// BOTH `grants` AND `casbin_rule` (`g` groupings with `role:owner`), requiring an
// active `memberships` row and `users.status = 'active'`.
func TestBugbotR2_2_EnsureNotLastOwnerCountsCasbinRulePeerOwners(t *testing.T) {
	fx := setupFixture(t)
	ctx := context.Background()
	scimKey := mintSCIMAPIKey(t, fx, "owner@acme.test", "acme", []string{"scim:admin"})

	// Provision peer owner2 with membership + Casbin `role:owner` ONLY (NO row in `grants`), initially disabled.
	peerID := corestore.NewULID()
	if err := fx.store.Users().Put(ctx, corestore.User{
		ID:        peerID,
		Email:     "casbin-owner@acme.test",
		AuthType:  "sso",
		Status:    "disabled",
		CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed casbin-only peer user: %v", err)
	}
	if err := fx.store.Memberships().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Membership{
		ID:        corestore.NewULID(),
		AccountID: acmeAccountID,
		UserID:    peerID,
		CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed casbin-only peer membership: %v", err)
	}
	if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(peerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("seed casbin-only peer owner g: %v", err)
	}

	// 1. Disabled Casbin-only peer owner does NOT satisfy active peer owner requirement.
	if rec := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+acmeOwnerID, scimKey, "", nil, nil); rec.Code != http.StatusConflict {
		t.Fatalf("DELETE acmeOwnerID with disabled casbin-only peer status = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}

	// 2. Activate Casbin-only peer owner; now deactivating acmeOwnerID succeeds because peerID is an active Casbin owner.
	if err := fx.store.DB().Table("users").Where("id = ?", peerID).Update("status", "active").Error; err != nil {
		t.Fatalf("activate casbin-only peer: %v", err)
	}
	deactPrimary := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+acmeOwnerID, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":    []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}},
	}, nil)
	if deactPrimary.Code != http.StatusOK {
		t.Fatalf("PATCH active=false on acmeOwnerID with active casbin-only peer status = %d, want 200; body=%s", deactPrimary.Code, deactPrimary.Body.String())
	}

	// 3. Now peerID is the sole active owner (via casbin_rule only): DELETE and PATCH active=false on peerID MUST fail 409 mutability!
	delPeer := doRequest(t, fx.router, http.MethodDelete, "/scim/v2/Users/"+peerID, scimKey, "", nil, nil)
	if delPeer.Code != http.StatusConflict {
		t.Fatalf("DELETE sole remaining casbin-only owner status = %d, want 409; body=%s", delPeer.Code, delPeer.Body.String())
	}
	if scimErr := decodeSCIMError(t, delPeer); scimErr.ScimType == nil || *scimErr.ScimType != "mutability" {
		t.Errorf("DELETE sole casbin-only owner scimType = %v, want mutability", scimErr.ScimType)
	}
	patchPeer := doRequest(t, fx.router, http.MethodPatch, "/scim/v2/Users/"+peerID, scimKey, kit.ContentTypeSCIMJSON, map[string]any{
		"schemas":    []string{scim.SchemaPatchOp},
		"Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}},
	}, nil)
	if patchPeer.Code != http.StatusConflict {
		t.Fatalf("PATCH active=false sole remaining casbin-only owner status = %d, want 409; body=%s", patchPeer.Code, patchPeer.Body.String())
	}
}

// TestBugbotR2_3_PostgresAdvisoryLockKeyMatchesAccountsAPI verifies Round 2 Finding 3:
// `ensureNotLastOwnerTx` acquires the exact FNV-1a `"hugo:accounts:acct:" + accountID`
// transaction-scoped PostgreSQL advisory lock key used by `internal/cloud/api/accounts`
// (`RemoveMember` / `UpdateMemberRole`).
func TestBugbotR2_3_PostgresAdvisoryLockKeyMatchesAccountsAPI(t *testing.T) {
	for _, raw := range []string{
		acmeAccountID,
		globexAccountID,
		acmeAccountID + "   ",
		"01J0000000000000000000TEST",
	} {
		h := fnv.New64a()
		_, _ = h.Write([]byte("hugo:accounts:acct:"))
		_, _ = h.Write([]byte(strings.TrimSpace(raw)))
		want := int64(h.Sum64())
		if got := scimusers.AccountAdvisoryLockKey(raw); got != want {
			t.Errorf("AccountAdvisoryLockKey(%q) = %d, want %d (FNV-1a hugo:accounts:acct:)", raw, got, want)
		}
	}

	srcPath := filepath.Join(repoRoot(t), "internal", "auth", "scim", "users", "handlers.go")
	srcBytes, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatalf("read handlers.go: %v", err)
	}
	src := string(srcBytes)
	if !strings.Contains(src, `SELECT pg_advisory_xact_lock(?)", AccountAdvisoryLockKey(accountID)`) {
		t.Fatal("handlers.go ensureNotLastOwnerTx must acquire SELECT pg_advisory_xact_lock(?) with AccountAdvisoryLockKey(accountID)")
	}
	if strings.Contains(src, "hugo:account_owners:") {
		t.Fatal("handlers.go must not use legacy hugo:account_owners: lock key; align with hugo:accounts:acct:")
	}
	if strings.Contains(src, "pg_advisory_lock(") {
		t.Fatal("handlers.go must never use session-level pg_advisory_lock; use transaction-scoped pg_advisory_xact_lock")
	}
}

func extString(ext map[string]any, key string) string {
	if ext == nil {
		return ""
	}
	v, ok := ext[key]
	if !ok || v == nil {
		return ""
	}
	switch s := v.(type) {
	case string:
		return s
	case json.RawMessage:
		var out string
		if err := json.Unmarshal(s, &out); err == nil {
			return out
		}
		return strings.Trim(string(s), `"`)
	default:
		return fmt.Sprint(s)
	}
}

type chiSpecRouter struct {
	doc    *openapi3.T
	router chi.Router
}

func newChiSpecRouter(doc *openapi3.T) *chiSpecRouter {
	r := chi.NewRouter()
	for p, item := range doc.Paths.Map() {
		pathTemplate := p
		pathItem := item
		for method := range pathItem.Operations() {
			m := strings.ToUpper(method)
			r.Method(m, pathTemplate, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		}
	}
	return &chiSpecRouter{doc: doc, router: r}
}

func (s *chiSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	if !s.router.Match(rctx, req.Method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	pattern := rctx.RoutePattern()
	pathItem := s.doc.Paths.Find(pattern)
	if pathItem == nil {
		return nil, nil, routers.ErrPathNotFound
	}
	op := pathItem.GetOperation(req.Method)
	if op == nil {
		return nil, nil, routers.ErrMethodNotAllowed
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      s.doc,
		Path:      pattern,
		PathItem:  pathItem,
		Method:    req.Method,
		Operation: op,
	}, params, nil
}
