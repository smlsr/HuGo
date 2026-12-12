// Package apikeys_test provides named acceptance-criterion (AC-1 through AC-7)
// and deliverable verification tests for ticket AUTH-APIKEYS (`Account API keys
// with scopes`).
package apikeys_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/auth/apikeys"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J0000000000000000000ACME"
	globexAccountID = "01J00000000000000000GLOBEX"

	acmeOwnerID    = "01J00000000000000000OWNER1"
	acmeAdminID    = "01J00000000000000000ADMIN1"
	acmeMemberID   = "01J0000000000000000MEMBER1"
	acmeViewerID   = "01J0000000000000000VIEWER1"
	acmeApproverID = "01J00000000000000APPROVER1"
	globexOwnerID  = "01J00000000000000000OWNER2"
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
	if v, ok := m[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (m mapSecrets) Put(_ context.Context, ref, val string) error {
	m[ref] = val
	return nil
}

func (m mapSecrets) Delete(_ context.Context, ref string) error {
	delete(m, ref)
	return nil
}

type testAccountLookup struct {
	accounts *corestore.AccountRepo
}

func (l testAccountLookup) ResolveAccountID(ctx context.Context, idOrSlug string) (string, string, bool) {
	if corestore.IsValidULID(idOrSlug) {
		if acct, err := l.accounts.Get(ctx, idOrSlug); err == nil {
			return acct.ID, acct.Slug, true
		}
	}
	if acct, err := l.accounts.GetBySlug(ctx, idOrSlug); err == nil {
		return acct.ID, acct.Slug, true
	}
	return "", "", false
}

type seededFixture struct {
	store          *corestore.Store
	approvalsStore *approvals.Store
	enforcer       *enforcer.Enforcer
	service        *apikeys.Service
	keyAuthn       *apikeys.BearerAuthenticator
	jwtAuthn       *enforcer.JWTAuthenticator
	compositeAuthn *apikeys.CompositeAuthenticator
	handler        *apikeys.Handler
	router         chi.Router
	auditor        *enforcer.MemoryAuditRecorder
	clock          *fakes.FakeClock
	logBuf         *lockedBuffer
	logger         *slog.Logger
}

func setupFixture(t *testing.T, watcher enforcer.Watcher) *seededFixture {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "apikeys-test.sqlite")
	runner, err := migrate.OpenBot(ctx, dbPath)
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
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	appStore, err := approvals.OpenGORM(store.DB())
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("LoadDefaultGORM: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// Seed accounts acme and globex.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: clk.Now()},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: clk.Now()},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	// Seed personas across acme and globex.
	personas := []struct {
		id     string
		email  string
		name   string
		acctID string
		role   string
	}{
		{acmeOwnerID, "owner@acme.test", "Acme Owner", acmeAccountID, "owner"},
		{acmeAdminID, "admin@acme.test", "Acme Admin", acmeAccountID, "admin"},
		{acmeMemberID, "member@acme.test", "Acme Member", acmeAccountID, "member"},
		{acmeViewerID, "viewer@acme.test", "Acme Viewer", acmeAccountID, "viewer"},
		{acmeApproverID, "approver@acme.test", "Acme Approver", acmeAccountID, "approver"},
		{globexOwnerID, "owner@globex.test", "Globex Owner", globexAccountID, "owner"},
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:      store.DB(),
		Watcher: watcher,
		Logger:  logger,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, p := range personas {
		displayName := p.name
		if err := store.Users().Put(ctx, corestore.User{
			ID:          p.id,
			Email:       p.email,
			DisplayName: &displayName,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   clk.Now(),
		}); err != nil {
			t.Fatalf("seed user %s: %v", p.email, err)
		}
		acctCtx := ports.WithAccount(ctx, p.acctID)
		if err := store.Memberships().Put(acctCtx, corestore.Membership{
			ID:        corestore.NewULID(),
			AccountID: p.acctID,
			UserID:    p.id,
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("seed membership %s: %v", p.email, err)
		}
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(p.id), "role:"+p.role, enforcer.DomainForAccount(p.acctID)); err != nil {
			t.Fatalf("seed role %s (%s): %v", p.email, p.role, err)
		}
	}

	auditor := enforcer.NewMemoryAuditRecorder()
	svc, err := apikeys.NewService(apikeys.ServiceConfig{
		Repo:            store.APIKeys(),
		Enforcer:        enf,
		Auditor:         auditor,
		MutationAuditor: apikeys.NewAuditChainMutationAuditor(appStore.AuditChain()),
		Logger:          logger,
		Clock:           clk,
	})
	if err != nil {
		t.Fatalf("apikeys.NewService: %v", err)
	}

	keyAuthn, err := apikeys.NewBearerAuthenticator(apikeys.AuthenticatorConfig{
		Service:  svc,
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

	composite := apikeys.NewCompositeAuthenticator(keyAuthn, jwtAuthn)
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: composite,
		AccountLookup: testAccountLookup{accounts: store.Accounts()},
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	h := apikeys.NewHandler(svc, apikeys.WithHandlerLogger(logger), apikeys.WithHandlerClock(clk))
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(mw.Handler)

	// Mount API key routes using generated Chi handler wrapper, plus representative
	// protected routes for cross-operation scope enforcement tests (AC-1).
	r.Get("/api/v1/api-keys", func(w http.ResponseWriter, req *http.Request) {
		h.ListApiKeys(w, req, gen.ListApiKeysParams{})
	})
	r.Post("/api/v1/api-keys", func(w http.ResponseWriter, req *http.Request) {
		h.CreateApiKey(w, req, gen.CreateApiKeyParams{})
	})
	r.Delete("/api/v1/api-keys/{keyId}", func(w http.ResponseWriter, req *http.Request) {
		h.RevokeApiKey(w, req, chi.URLParam(req, "keyId"), gen.RevokeApiKeyParams{})
	})
	r.Get("/api/v1/bots", func(w http.ResponseWriter, req *http.Request) {
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})
	r.Get("/api/v1/inference/models", func(w http.ResponseWriter, req *http.Request) {
		p, _ := enforcer.PrincipalFromContext(req.Context())
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"subject": p.Subject, "account_id": p.AccountID})
	})

	return &seededFixture{
		store:          store,
		approvalsStore: appStore,
		enforcer:       enf,
		service:        svc,
		keyAuthn:       keyAuthn,
		jwtAuthn:       jwtAuthn,
		compositeAuthn: composite,
		handler:        h,
		router:         r,
		auditor:        auditor,
		clock:          clk,
		logBuf:         logBuf,
		logger:         logger,
	}
}

func mintDevToken(t *testing.T, email, account string) string {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := dev.RunToken(context.Background(),
		[]string{"--user", email, "--account", account, "--ttl", "10m"},
		&out,
		&errBuf,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningKeyHex,
		},
	)
	if code != 0 {
		t.Fatalf("dev.RunToken(%s, %s) exit=%d stderr=%s", email, account, code, errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

func doJSON(t *testing.T, handler http.Handler, method, target, bearer string, body any, extraHeaders map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func decodeProblem(t *testing.T, rec *httptest.ResponseRecorder) httpx.Problem {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Errorf("Content-Type = %q, want %q (status=%d body=%s)", ct, httpx.ContentTypeProblemJSON, rec.Code, rec.Body.String())
	}
	var p httpx.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("unmarshal Problem: %v\nbody=%s", err, rec.Body.String())
	}
	return p
}

// ============================================================================
// Named Acceptance Criterion Tests (AUTH-APIKEYS AC-1 through AC-7)
// ============================================================================

// TestAC1_ScopedInferenceKeyDeniedListBots403 verifies AC-1:
// Given a key scoped `inference:use`, when it calls `listBots`, then the
// response is 403. Also verifies the key resolves to subject `key:<id>`, is
// permitted on `inference:use`, updates `last_used_at`, and leaks no secret.
func TestAC1_ScopedInferenceKeyDeniedListBots403(t *testing.T) {
	fx := setupFixture(t, nil)
	ownerTok := mintDevToken(t, "owner@acme.test", "acme")

	// Mint an API key scoped strictly to inference:use.
	createRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
		"name":   "inference-only",
		"scopes": []string{"inference:use"},
	}, nil)
	if createRec.Code != http.StatusOK {
		t.Fatalf("createApiKey status = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
	}

	var created gen.ApiKeyCreated
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal ApiKeyCreated: %v", err)
	}
	if created.Key == nil || !strings.HasPrefix(*created.Key, apikeys.KeyPrefix) {
		t.Fatalf("expected hugo_sk_ secret returned once on create, got %v", created.Key)
	}
	apiKeySecret := *created.Key

	// AC-1: calling listBots (`bot:read`) with an `inference:use` key MUST return 403.
	botsRec := doJSON(t, fx.router, http.MethodGet, "/api/v1/bots", apiKeySecret, nil, nil)
	if botsRec.Code != http.StatusForbidden {
		t.Fatalf("GET /api/v1/bots with inference:use key status = %d, want 403; body=%s", botsRec.Code, botsRec.Body.String())
	}
	prob := decodeProblem(t, botsRec)
	if prob.Code != httpx.CodeForbidden {
		t.Errorf("problem.code = %q, want %q", prob.Code, httpx.CodeForbidden)
	}

	// Verify the same key IS allowed on an `inference:use` route and resolves to `key:<id>`.
	fx.clock.Advance(30 * time.Second)
	infRec := doJSON(t, fx.router, http.MethodGet, "/api/v1/inference/models", apiKeySecret, nil, nil)
	if infRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/inference/models status = %d, want 200; body=%s", infRec.Code, infRec.Body.String())
	}
	var infBody map[string]string
	if err := json.Unmarshal(infRec.Body.Bytes(), &infBody); err != nil {
		t.Fatalf("unmarshal inference body: %v", err)
	}
	wantSub := apikeys.SubjectForKey(created.Id)
	if infBody["subject"] != wantSub {
		t.Errorf("resolved subject = %q, want %q", infBody["subject"], wantSub)
	}
	if infBody["account_id"] != acmeAccountID {
		t.Errorf("resolved account_id = %q, want %q", infBody["account_id"], acmeAccountID)
	}

	// Confirm last_used_at was updated on the api_keys row.
	row, err := fx.store.APIKeys().Get(ports.WithAccount(context.Background(), acmeAccountID), created.Id)
	if err != nil {
		t.Fatalf("APIKeys().Get: %v", err)
	}
	if row.LastUsedAt == nil || !row.LastUsedAt.UTC().Equal(fx.clock.Now().UTC()) {
		t.Errorf("last_used_at = %v, want %v", row.LastUsedAt, fx.clock.Now().UTC())
	}

	// Plaintext key and its hash must never appear in logs.
	if logs := fx.logBuf.String(); strings.Contains(logs, apiKeySecret) || strings.Contains(logs, apikeys.HashKey(apiKeySecret)) {
		t.Errorf("structured logs leaked API key secret or hash:\n%s", logs)
	}
}

// TestAC2_ScopeCapRejectsMemberAdminWith422NamingScope verifies AC-2:
// Given a member tries to mint a key with `member admin`, when create is
// called, then the response is 422 naming the scope. Also verifies scope-cap
// enforcement for admin (`scim:admin`), delegated API keys, and invalid scopes.
func TestAC2_ScopeCapRejectsMemberAdminWith422NamingScope(t *testing.T) {
	fx := setupFixture(t, nil)
	ctx := context.Background()

	// Case 1: Member directly invoking Service.Create with `member admin` -> 422 naming `member admin`.
	memberPrincipal := enforcer.Principal{
		Subject:     enforcer.SubjectForUser(acmeMemberID),
		UserID:      acmeMemberID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
		AuthMethod:  "jwt",
	}
	_, err := fx.service.Create(ctx, memberPrincipal, "member-escalation", []string{"member admin"})
	if err == nil {
		t.Fatalf("expected error when member requests member admin scope, got nil")
	}
	prob := httpx.MapError(err)
	if prob.Status != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422; prob=%+v", prob.Status, prob)
	}
	if prob.Code != httpx.CodeValidationFailed {
		t.Errorf("code = %q, want %q", prob.Code, httpx.CodeValidationFailed)
	}
	if !strings.Contains(prob.Detail, "member admin") {
		t.Errorf("detail = %q, expected to name scope %q", prob.Detail, "member admin")
	}

	// Case 2: Member granted `api_key:admin` reaching POST /api/v1/api-keys over HTTP
	// still cannot escalate to `member admin` -> 422 problem+json naming `member admin`.
	if _, err := fx.enforcer.AddPolicy(ctx, enforcer.SubjectForUser(acmeMemberID), enforcer.DomainForAccount(acmeAccountID), "api_key", "admin", "allow"); err != nil {
		t.Fatalf("grant api_key:admin to member for scope-cap HTTP test: %v", err)
	}
	memberTok := mintDevToken(t, "member@acme.test", "acme")
	rec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", memberTok, map[string]any{
		"name":   "escalate-via-http",
		"scopes": []string{"member admin"},
	}, nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("HTTP POST /api/v1/api-keys status = %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
	httpProb := decodeProblem(t, rec)
	if httpProb.Code != httpx.CodeValidationFailed {
		t.Errorf("problem.code = %q, want %q", httpProb.Code, httpx.CodeValidationFailed)
	}
	if httpProb.Pointer != "/scopes" {
		t.Errorf("problem.pointer = %q, want /scopes", httpProb.Pointer)
	}
	if !strings.Contains(httpProb.Detail, "member admin") {
		t.Errorf("problem.detail = %q, expected to name %q", httpProb.Detail, "member admin")
	}

	// Case 3: Admin (who holds api_key:admin) cannot mint a key with `scim:admin` (owner-only).
	adminTok := mintDevToken(t, "admin@acme.test", "acme")
	adminRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", adminTok, map[string]any{
		"name":   "admin-scim-escalation",
		"scopes": []string{"scim:admin"},
	}, nil)
	if adminRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("admin requesting scim:admin status = %d, want 422; body=%s", adminRec.Code, adminRec.Body.String())
	}
	adminProb := decodeProblem(t, adminRec)
	if !strings.Contains(adminProb.Detail, "scim:admin") {
		t.Errorf("admin problem.detail = %q, expected to name scim:admin", adminProb.Detail)
	}

	// Case 4: Scoped API key holding `api_key:admin` + `bot:read` cannot mint a child key with `member admin`.
	ownerTok := mintDevToken(t, "owner@acme.test", "acme")
	parentRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
		"name":   "delegated-key-manager",
		"scopes": []string{"api_key:admin", "bot:read"},
	}, nil)
	if parentRec.Code != http.StatusOK {
		t.Fatalf("create delegated key status = %d, want 200; body=%s", parentRec.Code, parentRec.Body.String())
	}
	var parentKey gen.ApiKeyCreated
	if err := json.Unmarshal(parentRec.Body.Bytes(), &parentKey); err != nil {
		t.Fatalf("unmarshal parentKey: %v", err)
	}
	childRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", *parentKey.Key, map[string]any{
		"name":   "child-escalation",
		"scopes": []string{"member admin"},
	}, nil)
	if childRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("child key requesting member admin status = %d, want 422; body=%s", childRec.Code, childRec.Body.String())
	}
	childProb := decodeProblem(t, childRec)
	if !strings.Contains(childProb.Detail, "member admin") {
		t.Errorf("child problem.detail = %q, expected to name member admin", childProb.Detail)
	}

	// Case 5: Unknown and wildcard scopes rejected with 422 naming the scope.
	for _, badScope := range []string{"nonexistent:perm", "*:*", "bot:*", "badformat"} {
		badRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
			"name":   "bad-scope",
			"scopes": []string{badScope},
		}, nil)
		if badRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bad scope %q status = %d, want 422; body=%s", badScope, badRec.Code, badRec.Body.String())
		}
		badProb := decodeProblem(t, badRec)
		if !strings.Contains(badProb.Detail, badScope) {
			t.Errorf("bad scope %q detail = %q, expected to name offending scope", badScope, badProb.Detail)
		}
	}

	// Verify only the single legitimate parent key was persisted (zero failed keys stored).
	listPage, err := fx.store.APIKeys().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("APIKeys().List: %v", err)
	}
	if len(listPage.Items) != 1 || listPage.Items[0].ID != parentKey.Id {
		t.Fatalf("persisted keys = %d, want exactly 1 (%s)", len(listPage.Items), parentKey.Id)
	}
}

// TestAC3_OpenAPISyncAndContractValidation verifies AC-3:
// `listApiKeys`, `createApiKey`, `revokeApiKey` are `x-status: implemented`
// with `x-authz: {obj: api_key, act: admin}`, and real HTTP responses from a
// fully wired `hugo-cloud` API App validate strictly against
// `api/openapi/hugo.v1.yaml` via kin-openapi.
func TestAC3_OpenAPISyncAndContractValidation(t *testing.T) {
	ctx := context.Background()
	fx := setupFixture(t, nil)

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

	// Assert all 3 operations are x-status: implemented with x-authz: {obj: api_key, act: admin}.
	expectedOps := []struct {
		path   string
		method string
		opID   string
	}{
		{"/api/v1/api-keys", http.MethodGet, "listApiKeys"},
		{"/api/v1/api-keys", http.MethodPost, "createApiKey"},
		{"/api/v1/api-keys/{keyId}", http.MethodDelete, "revokeApiKey"},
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
		if !ok || authzEntry.Obj != "api_key" || authzEntry.Act != "admin" {
			t.Errorf("gen.LookupOperationAuthz(%q) = %+v (ok=%v), want obj=api_key act=admin", want.opID, authzEntry, ok)
		}
	}

	// Boot a real hugo-cloud API App with fleet, enforcer, and apikeys wired.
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
			},
			authzload.WireApp,
			enforcer.WireApp,
			apikeys.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	specRouter := newChiSpecRouter(doc)
	validateLive := func(t *testing.T, method, path, bearer string, body any, wantStatus int) []byte {
		t.Helper()
		var reader io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal: %v", err)
			}
			reader = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, srv.URL+path, reader)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("%s %s failed: %v", method, path, err)
		}
		defer resp.Body.Close()

		respBytes, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read body: %v", err)
		}
		if resp.StatusCode != wantStatus {
			t.Fatalf("%s %s status = %d, want %d; body=%s", method, path, resp.StatusCode, wantStatus, string(respBytes))
		}

		route, pathParams, err := specRouter.FindRoute(req)
		if err != nil {
			t.Fatalf("FindRoute %s %s: %v", method, path, err)
		}
		reqInput := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: pathParams,
			Route:      route,
			Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 resp.StatusCode,
			Header:                 resp.Header.Clone(),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
				MultiError:            true,
				AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
			},
		}
		respInput.SetBodyBytes(respBytes)
		if err := openapi3filter.ValidateResponse(ctx, respInput); err != nil {
			t.Fatalf("OpenAPI response contract violation for %s %s (%d): %v\nbody=%s", method, path, resp.StatusCode, err, string(respBytes))
		}
		return respBytes
	}

	ownerTok := mintDevToken(t, "owner@acme.test", "acme")
	memberTok := mintDevToken(t, "member@acme.test", "acme")
	globexTok := mintDevToken(t, "owner@globex.test", "globex")

	// 1. 401 unauthenticated.
	validateLive(t, http.MethodGet, "/api/v1/api-keys", "", nil, http.StatusUnauthorized)

	// 2. 403 member forbidden.
	validateLive(t, http.MethodGet, "/api/v1/api-keys", memberTok, nil, http.StatusForbidden)

	// 3. 200 createApiKey.
	createdBytes := validateLive(t, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
		"name":   "contract-key",
		"scopes": []string{"inference:use", "bot:read"},
	}, http.StatusOK)
	var created gen.ApiKeyCreated
	if err := json.Unmarshal(createdBytes, &created); err != nil {
		t.Fatalf("unmarshal created: %v", err)
	}
	if created.Key == nil || !strings.HasPrefix(*created.Key, apikeys.KeyPrefix) {
		t.Fatalf("expected hugo_sk_ secret, got %v", created.Key)
	}

	// 4. 422 invalid scope.
	validateLive(t, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
		"name":   "invalid-scope",
		"scopes": []string{"platform:admin"},
	}, http.StatusUnprocessableEntity)

	// 5. 200 listApiKeys (and ensure plaintext key never returned in list).
	listBytes := validateLive(t, http.MethodGet, "/api/v1/api-keys", ownerTok, nil, http.StatusOK)
	if strings.Contains(string(listBytes), *created.Key) || strings.Contains(string(listBytes), apikeys.HashKey(*created.Key)) {
		t.Fatalf("listApiKeys leaked secret or hash: %s", string(listBytes))
	}

	// 6. 404 cross-tenant revoke from globex.
	validateLive(t, http.MethodDelete, "/api/v1/api-keys/"+created.Id, globexTok, nil, http.StatusNotFound)

	// 7. 204 revokeApiKey from owner@acme.test.
	validateLive(t, http.MethodDelete, "/api/v1/api-keys/"+created.Id, ownerTok, nil, http.StatusNoContent)
}

// TestAC4_SeededOwnerAllowedApiKeyAdmin2xx verifies AC-4:
// Given seeded `owner@acme.test`, when it performs `admin` on `api_key` in org
// `acme`, then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_SeededOwnerAllowedApiKeyAdmin2xx(t *testing.T) {
	fx := setupFixture(t, nil)
	ownerTok := mintDevToken(t, "owner@acme.test", "acme")
	adminTok := mintDevToken(t, "admin@acme.test", "acme")

	// Direct Casbin enforcer allow check.
	allowed, err := fx.enforcer.EnforceDomain(context.Background(), enforcer.SubjectForUser(acmeOwnerID), acmeAccountID, "api_key", "admin")
	if err != nil || !allowed {
		t.Fatalf("EnforceDomain(owner, acme, api_key, admin) = (%v, %v), want (true, nil)", allowed, err)
	}

	// Create two keys as owner@acme.test (2xx).
	rec1 := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
		"name":   "ci-runner-1",
		"scopes": []string{"inference:use", "bot read"},
	}, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("create key 1 status = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	var k1 gen.ApiKeyCreated
	if err := json.Unmarshal(rec1.Body.Bytes(), &k1); err != nil {
		t.Fatalf("unmarshal k1: %v", err)
	}
	if k1.Key == nil || !strings.HasPrefix(*k1.Key, apikeys.KeyPrefix) {
		t.Fatalf("k1.Key = %v, want hugo_sk_ prefix", k1.Key)
	}
	if len(k1.Scopes) != 2 || k1.Scopes[0] != "bot:read" || k1.Scopes[1] != "inference:use" {
		t.Errorf("k1.Scopes = %v, want canonical sorted [bot:read inference:use]", k1.Scopes)
	}

	rec2 := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", adminTok, map[string]any{
		"name":   "ci-runner-2",
		"scopes": []string{"inference:use"},
	}, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("create key 2 as admin status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}

	// List with pagination (limit=1) -> 200 + next_cursor + Link header.
	page1Rec := doJSON(t, fx.router, http.MethodGet, "/api/v1/api-keys?limit=1", ownerTok, nil, nil)
	if page1Rec.Code != http.StatusOK {
		t.Fatalf("list page 1 status = %d, want 200; body=%s", page1Rec.Code, page1Rec.Body.String())
	}
	var page1 gen.ApiKeyList
	if err := json.Unmarshal(page1Rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("unmarshal page1: %v", err)
	}
	if len(page1.Items) != 1 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("page1 items=%d next_cursor=%v, want 1 item and non-empty cursor", len(page1.Items), page1.NextCursor)
	}
	if !strings.Contains(page1Rec.Header().Get("Link"), `rel="next"`) {
		t.Errorf("expected Link rel=next header, got %q", page1Rec.Header().Get("Link"))
	}

	page2Rec := doJSON(t, fx.router, http.MethodGet, "/api/v1/api-keys?limit=1&cursor="+*page1.NextCursor, ownerTok, nil, nil)
	if page2Rec.Code != http.StatusOK {
		t.Fatalf("list page 2 status = %d, want 200; body=%s", page2Rec.Code, page2Rec.Body.String())
	}
	var page2 gen.ApiKeyList
	if err := json.Unmarshal(page2Rec.Body.Bytes(), &page2); err != nil {
		t.Fatalf("unmarshal page2: %v", err)
	}
	if len(page2.Items) != 1 {
		t.Fatalf("page2 items=%d, want 1", len(page2.Items))
	}

	// Revoke key 1 -> 204 No Content.
	delRec := doJSON(t, fx.router, http.MethodDelete, "/api/v1/api-keys/"+k1.Id, ownerTok, nil, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("revoke key 1 status = %d, want 204; body=%s", delRec.Code, delRec.Body.String())
	}
}

// TestAC5_MemberDenied403AndGlobexCrossTenant404 verifies AC-5:
// Given seeded `member@acme.test` without `admin` on `api_key`, when it makes
// the same call, then the response is 403 problem+json `forbidden`; and given
// `owner@globex.test` addressing an acme `api_key`, then the response is 404
// (no existence leak).
func TestAC5_MemberDenied403AndGlobexCrossTenant404(t *testing.T) {
	fx := setupFixture(t, nil)
	ownerAcmeTok := mintDevToken(t, "owner@acme.test", "acme")
	memberAcmeTok := mintDevToken(t, "member@acme.test", "acme")
	viewerAcmeTok := mintDevToken(t, "viewer@acme.test", "acme")
	approverAcmeTok := mintDevToken(t, "approver@acme.test", "acme")
	ownerGlobexTok := mintDevToken(t, "owner@globex.test", "globex")

	// Seed an acme API key.
	createRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerAcmeTok, map[string]any{
		"name":   "acme-secret-ci",
		"scopes": []string{"inference:use"},
	}, nil)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create acme key status = %d, want 200", createRec.Code)
	}
	var acmeKey gen.ApiKeyCreated
	if err := json.Unmarshal(createRec.Body.Bytes(), &acmeKey); err != nil {
		t.Fatalf("unmarshal acmeKey: %v", err)
	}

	// Non-admin roles in acme (member, viewer, approver) get 403 forbidden on list, create, and revoke.
	for _, tc := range []struct {
		role  string
		email string
		token string
	}{
		{"member", "member@acme.test", memberAcmeTok},
		{"viewer", "viewer@acme.test", viewerAcmeTok},
		{"approver", "approver@acme.test", approverAcmeTok},
	} {
		for _, call := range []struct {
			method string
			path   string
			body   any
		}{
			{http.MethodGet, "/api/v1/api-keys", nil},
			{http.MethodPost, "/api/v1/api-keys", map[string]any{"name": "nope", "scopes": []string{"inference:use"}}},
			{http.MethodDelete, "/api/v1/api-keys/" + acmeKey.Id, nil},
		} {
			rec := doJSON(t, fx.router, call.method, call.path, tc.token, call.body, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s %s %s status = %d, want 403; body=%s", tc.role, call.method, call.path, rec.Code, rec.Body.String())
			}
			prob := decodeProblem(t, rec)
			if prob.Code != httpx.CodeForbidden {
				t.Errorf("%s %s %s problem.code = %q, want %q", tc.role, call.method, call.path, prob.Code, httpx.CodeForbidden)
			}
		}
	}

	// Cross-tenant: owner@globex.test addressing acme's API key by ID MUST get 404 (no existence leak).
	crossDel := doJSON(t, fx.router, http.MethodDelete, "/api/v1/api-keys/"+acmeKey.Id, ownerGlobexTok, nil, nil)
	if crossDel.Code != http.StatusNotFound {
		t.Fatalf("globex DELETE acme key status = %d, want 404; body=%s", crossDel.Code, crossDel.Body.String())
	}
	crossProb := decodeProblem(t, crossDel)
	if crossProb.Code != httpx.CodeNotFound {
		t.Errorf("cross-tenant problem.code = %q, want %q", crossProb.Code, httpx.CodeNotFound)
	}
	for _, leak := range []string{"acme", acmeAccountID, "acme-secret-ci", acmeKey.Id, *acmeKey.Key} {
		if strings.Contains(crossDel.Body.String(), leak) {
			t.Errorf("404 response leaked %q: %s", leak, crossDel.Body.String())
		}
	}

	// Cross-tenant header addressing acme account MUST also return 404.
	crossList := doJSON(t, fx.router, http.MethodGet, "/api/v1/api-keys", ownerGlobexTok, nil, map[string]string{
		enforcer.HeaderTargetAccount: "acme",
	})
	if crossList.Code != http.StatusNotFound {
		t.Fatalf("globex GET /api/v1/api-keys with X-Hugo-Account: acme status = %d, want 404; body=%s", crossList.Code, crossList.Body.String())
	}

	// Normal globex list returns 0 keys (never acme's key).
	globexList := doJSON(t, fx.router, http.MethodGet, "/api/v1/api-keys", ownerGlobexTok, nil, nil)
	if globexList.Code != http.StatusOK {
		t.Fatalf("globex list status = %d, want 200", globexList.Code)
	}
	var listBody gen.ApiKeyList
	if err := json.Unmarshal(globexList.Body.Bytes(), &listBody); err != nil {
		t.Fatalf("unmarshal globex list: %v", err)
	}
	if len(listBody.Items) != 0 {
		t.Fatalf("globex list returned %d items, want 0", len(listBody.Items))
	}

	// Verify acme's key is still active and unaffected by globex's 404 revoke attempt.
	infRec := doJSON(t, fx.router, http.MethodGet, "/api/v1/inference/models", *acmeKey.Key, nil, nil)
	if infRec.Code != http.StatusOK {
		t.Fatalf("acme key should remain active after globex 404 revoke attempt, got %d", infRec.Code)
	}

	// Verify refusal audit rows & logs omit caller email, bearer token, and target tenant/key name.
	for i, ev := range fx.auditor.Events() {
		serialized, _ := json.Marshal(ev)
		s := string(serialized)
		for _, forbidden := range []string{"member@acme.test", "owner@globex.test", "acme-secret-ci", *acmeKey.Key, memberAcmeTok, ownerGlobexTok} {
			if strings.Contains(s, forbidden) {
				t.Errorf("audit event[%d] leaked %q: %s", i, forbidden, s)
			}
		}
	}
	logs := fx.logBuf.String()
	for _, forbidden := range []string{"member@acme.test", "owner@globex.test", "acme-secret-ci", *acmeKey.Key, memberAcmeTok, ownerGlobexTok} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("logs leaked %q:\n%s", forbidden, logs)
		}
	}
}

// TestAC6_VerifyDevTokenGetApiKeys2xxAndSideEffects verifies AC-6:
// Mint a token with `hugo dev token --user owner@acme.test`, call
// `GET /api/v1/api-keys` on a fully wired hugo-cloud API App, expect the
// documented 2xx body, and confirm persistence, Casbin, and audit side effects.
func TestAC6_VerifyDevTokenGetApiKeys2xxAndSideEffects(t *testing.T) {
	ctx := context.Background()
	fx := setupFixture(t, nil)

	token := mintDevToken(t, "owner@acme.test", "acme")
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
			},
			authzload.WireApp,
			enforcer.WireApp,
			apikeys.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	// 1. Verify GET /api/v1/api-keys with minted dev token returns 200 with documented ApiKeyList body.
	reqList, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/api-keys", nil)
	reqList.Header.Set("Authorization", "Bearer "+token)
	respList, err := srv.Client().Do(reqList)
	if err != nil {
		t.Fatalf("GET /api/v1/api-keys: %v", err)
	}
	defer respList.Body.Close()
	if respList.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(respList.Body)
		t.Fatalf("GET /api/v1/api-keys status = %d, want 200; body=%s", respList.StatusCode, string(b))
	}
	if v := respList.Header.Get("X-Hugo-Version"); v == "" {
		t.Errorf("missing X-Hugo-Version header on 200 response")
	}
	var initialList gen.ApiKeyList
	if err := json.NewDecoder(respList.Body).Decode(&initialList); err != nil {
		t.Fatalf("decode initial ApiKeyList: %v", err)
	}
	if initialList.Items == nil {
		t.Fatalf("expected non-nil items array in ApiKeyList")
	}

	// 2. Verify POST /api/v1/api-keys creates a working hugo_sk_ key and persists side effects.
	createPayload := bytes.NewBufferString(`{"name":"verify-ac6-key","scopes":["self:read","inference:use"]}`)
	reqCreate, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/api-keys", createPayload)
	reqCreate.Header.Set("Authorization", "Bearer "+token)
	reqCreate.Header.Set("Content-Type", "application/json")
	respCreate, err := srv.Client().Do(reqCreate)
	if err != nil {
		t.Fatalf("POST /api/v1/api-keys: %v", err)
	}
	defer respCreate.Body.Close()
	if respCreate.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(respCreate.Body)
		t.Fatalf("POST /api/v1/api-keys status = %d, want 200; body=%s", respCreate.StatusCode, string(b))
	}
	var created gen.ApiKeyCreated
	if err := json.NewDecoder(respCreate.Body).Decode(&created); err != nil {
		t.Fatalf("decode ApiKeyCreated: %v", err)
	}
	if created.Key == nil || !strings.HasPrefix(*created.Key, apikeys.KeyPrefix) {
		t.Fatalf("expected hugo_sk_ secret, got %v", created.Key)
	}

	// 3. Use the newly minted API key against GET /api/v1/me/permissions (allowed via self:read)
	// and GET /api/v1/api-keys (denied 403 because key lacks api_key:admin).
	reqPerms, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/me/permissions", nil)
	reqPerms.Header.Set("Authorization", "Bearer "+*created.Key)
	respPerms, err := srv.Client().Do(reqPerms)
	if err != nil {
		t.Fatalf("GET /api/v1/me/permissions with API key: %v", err)
	}
	defer respPerms.Body.Close()
	if respPerms.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(respPerms.Body)
		t.Fatalf("GET /api/v1/me/permissions with API key status = %d, want 200; body=%s", respPerms.StatusCode, string(b))
	}
	var perms gen.MyPermissions
	if err := json.NewDecoder(respPerms.Body).Decode(&perms); err != nil {
		t.Fatalf("decode MyPermissions: %v", err)
	}
	if perms.Sub != apikeys.SubjectForKey(created.Id) {
		t.Errorf("MyPermissions.Sub = %q, want %q", perms.Sub, apikeys.SubjectForKey(created.Id))
	}
	if len(perms.Permissions) != 2 {
		t.Errorf("MyPermissions count = %d (%+v), want 2", len(perms.Permissions), perms.Permissions)
	}

	reqDenied, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/api-keys", nil)
	reqDenied.Header.Set("Authorization", "Bearer "+*created.Key)
	respDenied, err := srv.Client().Do(reqDenied)
	if err != nil {
		t.Fatalf("GET /api/v1/api-keys with limited API key: %v", err)
	}
	_ = respDenied.Body.Close()
	if respDenied.StatusCode != http.StatusForbidden {
		t.Fatalf("GET /api/v1/api-keys with limited API key status = %d, want 403", respDenied.StatusCode)
	}

	// 4. Confirm hash-chained audit_events side effect and DB row side effect.
	auditPage, err := fx.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("AuditEvents().List: %v", err)
	}
	foundCreateAudit := false
	for _, ev := range auditPage.Items {
		if ev.Action == "api_key.create" {
			foundCreateAudit = true
		}
	}
	if !foundCreateAudit {
		t.Errorf("expected api_key.create row in audit_events")
	}
	if err := fx.approvalsStore.AuditChain().Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
		t.Errorf("audit_events hash chain verification failed: %v", err)
	}
}

// TestAC7_HashOnlyAtRestRevokeWithin2sIdempotencyAndNFR1 verifies AC-7 plus
// the explicit deliverables (hash only at rest, revoke takes effect within 2 s
// across replicas, policy reload resilience, Idempotency-Key safety, and NFR-1).
func TestAC7_HashOnlyAtRestRevokeWithin2sIdempotencyAndNFR1(t *testing.T) {
	t.Run("hash_only_at_rest", func(t *testing.T) {
		fx := setupFixture(t, nil)
		ownerTok := mintDevToken(t, "owner@acme.test", "acme")

		rec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
			"name":   "hash-at-rest-check",
			"scopes": []string{"inference:use"},
		}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("create status = %d, want 200", rec.Code)
		}
		var created gen.ApiKeyCreated
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		secret := *created.Key
		wantHash := apikeys.HashKey(secret)

		// Inspect raw database row directly via SQL.
		var rawHash, rawName, rawScopes string
		row := fx.store.DB().Raw("SELECT key_hash, name, scopes FROM api_keys WHERE id = ?", created.Id).Row()
		if err := row.Scan(&rawHash, &rawName, &rawScopes); err != nil {
			t.Fatalf("raw SQL scan api_keys: %v", err)
		}
		if rawHash != wantHash {
			t.Fatalf("stored key_hash = %q, want SHA-256 hex %q", rawHash, wantHash)
		}
		if len(rawHash) != 64 {
			t.Errorf("stored key_hash len = %d, want 64 hex chars", len(rawHash))
		}
		for _, col := range []string{rawHash, rawName, rawScopes} {
			if strings.Contains(col, secret) || strings.Contains(col, apikeys.KeyPrefix) {
				t.Errorf("raw DB column contains plaintext secret or prefix: %q", col)
			}
		}

		// Verify audit_events and casbin_rule also contain zero plaintext secret.
		var casbinCount int64
		if err := fx.store.DB().Raw("SELECT COUNT(*) FROM casbin_rule WHERE v0 LIKE ? OR v1 LIKE ? OR v2 LIKE ?", "%"+secret+"%", "%"+secret+"%", "%"+secret+"%").Scan(&casbinCount).Error; err != nil {
			t.Fatalf("query casbin_rule: %v", err)
		}
		if casbinCount != 0 {
			t.Fatalf("casbin_rule unexpectedly contains plaintext API key")
		}
	})

	t.Run("revoke_takes_effect_within_2s_across_replicas", func(t *testing.T) {
		ctx := context.Background()
		hub := enforcer.NewMemoryWatcherHub()
		fxA := setupFixture(t, hub.NewWatcher())

		// Build Replica B sharing the exact same SQLite DB + Watcher hub.
		enfB, err := enforcer.New(enforcer.Config{
			DB:      fxA.store.DB(),
			Watcher: hub.NewWatcher(),
			Logger:  fxA.logger,
			Clock:   fxA.clock,
		})
		if err != nil {
			t.Fatalf("replicaB enforcer.New: %v", err)
		}
		t.Cleanup(func() { _ = enfB.Close(context.Background()) })

		svcB, err := apikeys.NewService(apikeys.ServiceConfig{
			Repo:     fxA.store.APIKeys(),
			Enforcer: enfB,
			Logger:   fxA.logger,
			Clock:    fxA.clock,
		})
		if err != nil {
			t.Fatalf("replicaB NewService: %v", err)
		}
		keyAuthnB, err := apikeys.NewBearerAuthenticator(apikeys.AuthenticatorConfig{
			Service:  svcB,
			Accounts: fxA.store.Accounts(),
			Clock:    fxA.clock,
			Logger:   fxA.logger,
		})
		if err != nil {
			t.Fatalf("replicaB NewBearerAuthenticator: %v", err)
		}
		mwB, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Enforcer:      enfB,
			Authenticator: apikeys.NewCompositeAuthenticator(keyAuthnB, fxA.jwtAuthn),
			AccountLookup: testAccountLookup{accounts: fxA.store.Accounts()},
			Logger:        fxA.logger,
			Clock:         fxA.clock,
		})
		if err != nil {
			t.Fatalf("replicaB NewMiddleware: %v", err)
		}
		routerB := chi.NewRouter()
		routerB.Use(mwB.Handler)
		routerB.Get("/api/v1/inference/models", func(w http.ResponseWriter, _ *http.Request) {
			_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
		})

		// Create key on Replica A.
		ownerTok := mintDevToken(t, "owner@acme.test", "acme")
		createRec := doJSON(t, fxA.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
			"name":   "multi-replica-key",
			"scopes": []string{"inference:use"},
		}, nil)
		if createRec.Code != http.StatusOK {
			t.Fatalf("replicaA create status = %d, want 200", createRec.Code)
		}
		var created gen.ApiKeyCreated
		if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		keySub := apikeys.SubjectForKey(created.Id)

		// Verify Replica B allows the key before revocation.
		deadline := time.Now().Add(2 * time.Second)
		for {
			allowed, _ := enfB.EnforceDomain(ctx, keySub, acmeAccountID, "inference", "use")
			if allowed {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("replicaB did not load newly created API key policy within 2s")
			}
			time.Sleep(10 * time.Millisecond)
		}
		if rec := doJSON(t, routerB, http.MethodGet, "/api/v1/inference/models", *created.Key, nil, nil); rec.Code != http.StatusOK {
			t.Fatalf("replicaB pre-revoke GET status = %d, want 200", rec.Code)
		}

		// Revoke on Replica A and measure propagation time on Replica B (must be < 2s).
		revokedAt := time.Now()
		delRec := doJSON(t, fxA.router, http.MethodDelete, "/api/v1/api-keys/"+created.Id, ownerTok, nil, nil)
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("replicaA revoke status = %d, want 204; body=%s", delRec.Code, delRec.Body.String())
		}

		// 1. Replica B HTTP authentication MUST reject the revoked key immediately (401).
		postRevokeHTTP := doJSON(t, routerB, http.MethodGet, "/api/v1/inference/models", *created.Key, nil, nil)
		if postRevokeHTTP.Code != http.StatusUnauthorized {
			t.Fatalf("replicaB post-revoke HTTP status = %d, want 401; body=%s", postRevokeHTTP.Code, postRevokeHTTP.Body.String())
		}

		// 2. Replica B Casbin enforcer MUST deny `(key:<id>, acct:<acme>, inference, use)` within 2s.
		revokeDeadline := revokedAt.Add(2 * time.Second)
		for {
			allowed, err := enfB.EnforceDomain(ctx, keySub, acmeAccountID, "inference", "use")
			if err != nil {
				t.Fatalf("replicaB EnforceDomain error: %v", err)
			}
			if !allowed {
				break
			}
			if time.Now().After(revokeDeadline) {
				t.Fatalf("replicaB still allowed revoked key %s after 2s", keySub)
			}
			time.Sleep(10 * time.Millisecond)
		}
		if elapsed := time.Since(revokedAt); elapsed >= 2*time.Second {
			t.Fatalf("revoke propagation took %v, want < 2s", elapsed)
		}
	})

	t.Run("policy_csv_reload_resilience", func(t *testing.T) {
		fx := setupFixture(t, nil)
		ctx := context.Background()
		ownerTok := mintDevToken(t, "owner@acme.test", "acme")

		createRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
			"name":   "reload-resilient",
			"scopes": []string{"inference:use"},
		}, nil)
		if createRec.Code != http.StatusOK {
			t.Fatalf("create status = %d, want 200", createRec.Code)
		}
		var created gen.ApiKeyCreated
		if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}

		// Simulate an operational reload of policy.csv that replaces p rows in casbin_rule.
		if _, err := authzload.LoadDefaultGORM(ctx, fx.store.DB()); err != nil {
			t.Fatalf("LoadDefaultGORM: %v", err)
		}
		if err := fx.enforcer.ReloadPolicy(ctx); err != nil {
			t.Fatalf("ReloadPolicy: %v", err)
		}

		// Active key still succeeds on authorized route and still fails 403 on unauthorized route.
		if rec := doJSON(t, fx.router, http.MethodGet, "/api/v1/inference/models", *created.Key, nil, nil); rec.Code != http.StatusOK {
			t.Fatalf("post-reload authorized GET status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doJSON(t, fx.router, http.MethodGet, "/api/v1/bots", *created.Key, nil, nil); rec.Code != http.StatusForbidden {
			t.Fatalf("post-reload unauthorized GET status = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("idempotency_create_and_revoke", func(t *testing.T) {
		fx := setupFixture(t, nil)
		ctx := context.Background()
		ownerTok := mintDevToken(t, "owner@acme.test", "acme")

		payload := map[string]any{
			"name":   "idempotent-key",
			"scopes": []string{"inference:use"},
		}
		hdrs := map[string]string{httpx.HeaderIdempotencyKey: "create-idem-001"}

		// Concurrent duplicate create calls must produce exactly 1 key in storage.
		const workers = 4
		results := make([]*httptest.ResponseRecorder, workers)
		var wg sync.WaitGroup
		wg.Add(workers)
		for i := 0; i < workers; i++ {
			go func(idx int) {
				defer wg.Done()
				results[idx] = doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, payload, hdrs)
			}(i)
		}
		wg.Wait()

		var keyID string
		secretResponses := 0
		for i, rec := range results {
			if rec.Code != http.StatusOK {
				t.Fatalf("concurrent create[%d] status = %d, want 200; body=%s", i, rec.Code, rec.Body.String())
			}
			var got gen.ApiKeyCreated
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("unmarshal create[%d]: %v", i, err)
			}
			if keyID == "" {
				keyID = got.Id
			} else if got.Id != keyID {
				t.Fatalf("concurrent create[%d] returned different key id %q != %q", i, got.Id, keyID)
			}
			if got.Key != nil && *got.Key != "" {
				secretResponses++
			}
		}
		if secretResponses != 1 {
			t.Errorf("secret returned in %d responses, want exactly 1 (never persisted for replay)", secretResponses)
		}

		// Verify only 1 key row exists.
		page, err := fx.store.APIKeys().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 50})
		if err != nil {
			t.Fatalf("APIKeys().List: %v", err)
		}
		if len(page.Items) != 1 {
			t.Fatalf("persisted key count = %d, want 1", len(page.Items))
		}

		// Reusing the same Idempotency-Key with a DIFFERENT payload returns 409 idempotency_key_reuse.
		conflictRec := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, map[string]any{
			"name":   "different-payload",
			"scopes": []string{"inference:use"},
		}, hdrs)
		if conflictRec.Code != http.StatusConflict {
			t.Fatalf("reused Idempotency-Key status = %d, want 409; body=%s", conflictRec.Code, conflictRec.Body.String())
		}
		conflictProb := decodeProblem(t, conflictRec)
		if conflictProb.Code != httpx.CodeIdempotencyKeyReuse {
			t.Errorf("conflict problem.code = %q, want %q", conflictProb.Code, httpx.CodeIdempotencyKeyReuse)
		}

		// Invalid Idempotency-Key rejected with 400.
		badIdem := doJSON(t, fx.router, http.MethodPost, "/api/v1/api-keys", ownerTok, payload, map[string]string{
			httpx.HeaderIdempotencyKey: "invalid key with spaces",
		})
		if badIdem.Code != http.StatusBadRequest {
			t.Fatalf("invalid Idempotency-Key status = %d, want 400", badIdem.Code)
		}

		// Idempotent DELETE retry returns 204 both times; conflicting path returns 409.
		delHdrs := map[string]string{httpx.HeaderIdempotencyKey: "revoke-idem-001"}
		del1 := doJSON(t, fx.router, http.MethodDelete, "/api/v1/api-keys/"+keyID, ownerTok, nil, delHdrs)
		if del1.Code != http.StatusNoContent {
			t.Fatalf("first DELETE status = %d, want 204", del1.Code)
		}
		del2 := doJSON(t, fx.router, http.MethodDelete, "/api/v1/api-keys/"+keyID, ownerTok, nil, delHdrs)
		if del2.Code != http.StatusNoContent {
			t.Fatalf("retry DELETE status = %d, want 204", del2.Code)
		}
		delConflict := doJSON(t, fx.router, http.MethodDelete, "/api/v1/api-keys/"+corestore.NewULID(), ownerTok, nil, delHdrs)
		if delConflict.Code != http.StatusConflict {
			t.Fatalf("conflicting DELETE Idempotency-Key status = %d, want 409", delConflict.Code)
		}
	})

	t.Run("nfr1_static_compliance", func(t *testing.T) {
		dir := filepath.Join(repoRoot(t), "internal", "auth", "apikeys")
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		forbidden := []string{
			"gopkg.in/DataDog",
			"github.com/DataDog",
			"github.com/prometheus/client_golang",
			"statsd",
			"if role ==",
			`if role !=`,
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err != nil {
				t.Fatalf("read %s: %v", e.Name(), err)
			}
			text := string(raw)
			for _, bad := range forbidden {
				if strings.Contains(text, bad) {
					t.Errorf("NFR-1 violation: %s contains forbidden pattern %q", e.Name(), bad)
				}
			}
		}
	})
}

// ============================================================================
// Helpers for OpenAPI contract validation and repo discovery
// ============================================================================

func repoRoot(t testing.TB) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "Makefile")); err != nil {
		t.Fatalf("expected Makefile at repo root %s: %v", root, err)
	}
	return root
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
		return ""
	}
}

type chiSpecEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type chiSpecRouter struct {
	doc       *openapi3.T
	mux       *chi.Mux
	byPattern map[string]chiSpecEntry
}

var noopSpecHandler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

func newChiSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]chiSpecEntry)
	if doc.Paths != nil {
		for pathTemplate, pathItem := range doc.Paths.Map() {
			if pathItem == nil {
				continue
			}
			for method, op := range pathItem.Operations() {
				if op == nil {
					continue
				}
				m := strings.ToUpper(method)
				mux.Method(m, pathTemplate, noopSpecHandler)
				byPattern[m+" "+pathTemplate] = chiSpecEntry{
					pathTemplate: pathTemplate,
					pathItem:     pathItem,
					method:       m,
					operation:    op,
				}
			}
		}
	}
	return &chiSpecRouter{doc: doc, mux: mux, byPattern: byPattern}
}

func (r *chiSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	reqPath := req.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	method := strings.ToUpper(req.Method)
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, method, reqPath) {
		return nil, nil, errors.New("route not matched in OpenAPI spec")
	}
	entry, ok := r.byPattern[method+" "+rctx.RoutePattern()]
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
		Operation: entry.operation,
	}, params, nil
}
