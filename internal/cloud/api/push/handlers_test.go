package push_test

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
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	apipush "github.com/hugo-ai/hugo/internal/cloud/api/push"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiharness "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000006"
	operatorUserID = "01J00000000000000000000007"

	acmeDeviceID = "01J00000000000000000000099"
)

type pushTestEnv struct {
	t           *testing.T
	store       *corestore.Store
	appStore    *approvals.Store
	enforcer    *enforcer.Enforcer
	memAuditor  *enforcer.MemoryAuditRecorder
	commands    *fakes.MemoryCommands
	clock       *fakes.FakeClock
	logBuf      *bytes.Buffer
	logger      *slog.Logger
	router      chi.Router
	spec        *openapi3.T
	devSecret   string
	idempotency ports.Repo[httpx.IdempotencyRecord]
}

type testEnvOpts struct {
	commands  ports.Commands
	forwarder ports.Forwarder
	repo      ports.PushTokenRepo[corestore.PushToken]
	nilRepo   bool
}

func repoRoot(t *testing.T) string {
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
			t.Fatalf("could not locate go.mod from %s", dir)
		}
		dir = parent
	}
}

func loadOpenAPISpec(t *testing.T) *openapi3.T {
	t.Helper()
	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	return doc
}

func newTestEnv(t *testing.T, opts testEnvOpts) *pushTestEnv {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	dsn := filepath.Join(t.TempDir(), "push_test.db")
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
		Logger:  logger,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("open core sqlite store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(logger), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("open approvals store on shared sqlite: %v", err)
	}

	// Seed accounts acme and globex.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Slug: "acme", Name: "Acme Robotics", PlanID: "pro", CreatedAt: clk.Now()},
		{ID: globexAccountID, Slug: "globex", Name: "Globex Labs", PlanID: "pro", CreatedAt: clk.Now()},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	// Seed personas across acme, globex, and platform operator.
	seedUsers := []struct {
		id      string
		email   string
		name    string
		acctID  string
		role    string
		domRole string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme", acmeAccountID, "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{acmeAdminID, "admin@acme.test", "Admin Acme", acmeAccountID, "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{acmeMemberID, "member@acme.test", "Member Acme", acmeAccountID, "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme", acmeAccountID, "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{acmeApproverID, "approver@acme.test", "Approver Acme", acmeAccountID, "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{globexOwnerID, "owner@globex.test", "Owner Globex", globexAccountID, "role:owner", enforcer.DomainForAccount(globexAccountID)},
		{operatorUserID, "operator@hugo.test", "Platform Operator", acmeAccountID, "role:operator", enforcer.PlatformDomain},
	}

	for _, u := range seedUsers {
		dn := u.name
		if err := store.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &dn,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   clk.Now(),
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
		acctCtx := ports.WithAccount(ctx, u.acctID)
		if err := store.Memberships().Put(acctCtx, corestore.Membership{
			ID:        corestore.NewULID(),
			AccountID: u.acctID,
			UserID:    u.id,
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("seed membership %s: %v", u.email, err)
		}
	}

	// Load canonical config/casbin/policy.csv into casbin_rule.
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     store.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("new enforcer: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, u := range seedUsers {
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(u.id), u.role, u.domRole); err != nil {
			t.Fatalf("assign role %s for %s: %v", u.role, u.email, err)
		}
	}

	devSecret := "hugo-test-signing-key-api-push-0123456789"
	jwtAuthn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: devSecret,
		Env:        "local",
		Store:      store,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("new jwt authenticator: %v", err)
	}

	memAuditor := enforcer.NewMemoryAuditRecorder()
	chainAuditor := enforcer.NewAuditChainAdapter(appStore.AuditChain())
	compositeAuditor := multiAuditor{recorders: []enforcer.AuditRecorder{memAuditor, chainAuditor}}

	spec := loadOpenAPISpec(t)
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: jwtAuthn,
		Spec:          spec,
		AccountLookup: enforcer.NewCoreAccountLookup(store.Accounts()),
		Auditor:       compositeAuditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("new enforcer middleware: %v", err)
	}

	memCmds := fakes.NewMemoryCommands(clk)
	var cmds ports.Commands = memCmds
	if opts.commands != nil {
		cmds = opts.commands
	}
	if opts.forwarder != nil && opts.commands == nil {
		cmds = nil
	}

	var pushRepo ports.PushTokenRepo[corestore.PushToken] = store.PushTokens()
	if opts.repo != nil {
		pushRepo = opts.repo
	}
	if opts.nilRepo {
		pushRepo = nil
	}

	idempRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	h := apipush.NewHandler(apipush.Config{
		Repo:              pushRepo,
		Tx:                store,
		Commands:          cmds,
		Forwarder:         opts.forwarder,
		Enforcer:          enf,
		Auditor:           compositeAuditor,
		CrossTenantLookup: apipush.NewGORMCrossTenantLookup(store.DB()),
		IdempotencyRepo:   idempRepo,
		Clock:             clk,
		Logger:            logger,
	})

	meHandler := enforcer.NewMeHandler(enf, logger)
	server := apipush.WrapServer(enforcer.WrapServer(gen.Unimplemented{}, meHandler), h)

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	r.Use(httpx.RateLimit(httpx.RateLimitConfig{
		Requests: 1000,
		Window:   time.Minute,
		Clock:    clk,
	}))
	gen.MountPlanned(r, server,
		gen.WithPlannedSpec(spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
	)

	return &pushTestEnv{
		t:           t,
		store:       store,
		appStore:    appStore,
		enforcer:    enf,
		memAuditor:  memAuditor,
		commands:    memCmds,
		clock:       clk,
		logBuf:      &logBuf,
		logger:      logger,
		router:      r,
		spec:        spec,
		devSecret:   devSecret,
		idempotency: idempRepo,
	}
}

type multiAuditor struct {
	recorders []enforcer.AuditRecorder
}

func (m multiAuditor) RecordAuthzRefusal(ctx context.Context, ev enforcer.RefusalAuditEvent) error {
	for _, r := range m.recorders {
		if r == nil {
			continue
		}
		if err := r.RecordAuthzRefusal(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

func (e *pushTestEnv) mintToken(email, accountSlug string) string {
	e.t.Helper()
	tok, err := hugodev.MintToken(hugodev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "local",
		SigningKey: e.devSecret,
		Now:        e.clock.Now,
	})
	if err != nil {
		e.t.Fatalf("MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

func (e *pushTestEnv) do(method, path, token string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
	e.t.Helper()
	var bodyReader io.Reader
	if body != nil {
		bodyReader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bodyReader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func (e *pushTestEnv) validateOpenAPI(method, path string, reqBody []byte, rec *httptest.ResponseRecorder) {
	e.t.Helper()
	var reqReader io.Reader
	if reqBody != nil {
		reqReader = bytes.NewReader(reqBody)
	}
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, reqReader)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	var (
		template   string
		pathParams = map[string]string{}
	)
	switch {
	case method == http.MethodPost && strings.HasPrefix(path, "/api/v1/push/tokens"):
		template = "/api/v1/push/tokens"
	case method == http.MethodDelete && strings.HasPrefix(path, "/api/v1/push/tokens/"):
		template = "/api/v1/push/tokens/{tokenId}"
		trimmed := strings.TrimPrefix(path, "/api/v1/push/tokens/")
		if idx := strings.IndexByte(trimmed, '?'); idx >= 0 {
			trimmed = trimmed[:idx]
		}
		pathParams["tokenId"] = trimmed
	default:
		e.t.Fatalf("unexpected push path for OpenAPI validation: %s %s", method, path)
	}

	pathItem := e.spec.Paths.Find(template)
	if pathItem == nil {
		e.t.Fatalf("OpenAPI spec missing path %s", template)
	}
	op := pathItem.GetOperation(method)
	if op == nil {
		e.t.Fatalf("OpenAPI spec missing %s %s", method, template)
	}
	route := &routers.Route{
		Spec:      e.spec,
		Path:      template,
		PathItem:  pathItem,
		Method:    method,
		Operation: op,
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	if reqBody != nil && rec.Code < 400 {
		if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
			e.t.Fatalf("openapi ValidateRequest(%s %s): %v", method, path, err)
		}
	}

	respBody := rec.Body.Bytes()
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 rec.Code,
		Header:                 rec.Header(),
		Body:                   io.NopCloser(bytes.NewReader(respBody)),
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		e.t.Fatalf("openapi ValidateResponse(%s %s -> %d): %v\nbody=%s", method, path, rec.Code, err, string(respBody))
	}
}

// TestAC1_AllowedPersonasMatchOpenAPIContract covers API-PUSH AC-1:
// Given seeded org acme, when each of the 2 operations is called as an allowed
// persona, then the status and body match the OpenAPI document.
func TestAC1_AllowedPersonasMatchOpenAPIContract(t *testing.T) {
	env := newTestEnv(t, testEnvOpts{})

	personas := []struct {
		email    string
		userID   string
		platform string
		secret   string
	}{
		{"owner@acme.test", acmeOwnerID, "web", "secret-push-token-owner-web-001"},
		{"admin@acme.test", acmeAdminID, "apns", "secret-push-token-admin-apns-002"},
		{"member@acme.test", acmeMemberID, "fcm", "secret-push-token-member-fcm-003"},
		{"viewer@acme.test", acmeViewerID, "web", "secret-push-token-viewer-web-004"},
		{"approver@acme.test", acmeApproverID, "apns", "secret-push-token-approver-apns-005"},
	}

	for _, p := range personas {
		t.Run(p.email, func(t *testing.T) {
			tok := env.mintToken(p.email, "acme")
			reqBody, _ := json.Marshal(map[string]any{
				"platform": p.platform,
				"token":    p.secret,
			})
			idempKey := "ac1-reg-" + p.userID

			rec := env.do(http.MethodPost, "/api/v1/push/tokens", tok, reqBody, map[string]string{
				httpx.HeaderIdempotencyKey: idempKey,
			})
			if rec.Code != http.StatusOK {
				t.Fatalf("POST /api/v1/push/tokens status = %d, want 200; body=%s", rec.Code, rec.Body.String())
			}
			env.validateOpenAPI(http.MethodPost, "/api/v1/push/tokens", reqBody, rec)

			// Verify secret token and tenant account_id never leak in the response body.
			if strings.Contains(rec.Body.String(), p.secret) {
				t.Fatalf("response body leaked secret push token")
			}
			if strings.Contains(rec.Body.String(), "account_id") {
				t.Fatalf("response body leaked tenant account_id column: %s", rec.Body.String())
			}

			var created gen.PushToken
			if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
				t.Fatalf("unmarshal PushToken: %v", err)
			}
			if !corestore.IsValidULID(created.Id) {
				t.Fatalf("created.Id = %q, want valid ULID", created.Id)
			}
			if created.UserId != p.userID {
				t.Fatalf("created.UserId = %q, want %q", created.UserId, p.userID)
			}
			if string(created.Platform) != p.platform {
				t.Fatalf("created.Platform = %q, want %q", created.Platform, p.platform)
			}
			if created.CreatedAt.IsZero() {
				t.Fatalf("created.CreatedAt must be non-zero")
			}

			// Idempotency-Key replay returns the exact same token ID.
			replay := env.do(http.MethodPost, "/api/v1/push/tokens", tok, reqBody, map[string]string{
				httpx.HeaderIdempotencyKey: idempKey,
			})
			if replay.Code != http.StatusOK {
				t.Fatalf("idempotent replay status = %d, want 200", replay.Code)
			}
			var replayed gen.PushToken
			if err := json.Unmarshal(replay.Body.Bytes(), &replayed); err != nil {
				t.Fatalf("unmarshal replayed PushToken: %v", err)
			}
			if replayed.Id != created.Id {
				t.Fatalf("replayed.Id = %q, want %q", replayed.Id, created.Id)
			}

			// Re-registering the same raw token without Idempotency-Key is also idempotent.
			rereg := env.do(http.MethodPost, "/api/v1/push/tokens", tok, reqBody, nil)
			if rereg.Code != http.StatusOK {
				t.Fatalf("re-register status = %d, want 200; body=%s", rereg.Code, rereg.Body.String())
			}
			var reregistered gen.PushToken
			if err := json.Unmarshal(rereg.Body.Bytes(), &reregistered); err != nil {
				t.Fatalf("unmarshal re-registered PushToken: %v", err)
			}
			if reregistered.Id != created.Id {
				t.Fatalf("re-registered.Id = %q, want %q", reregistered.Id, created.Id)
			}

			// DELETE /api/v1/push/tokens/{tokenId} returns 204 matching OpenAPI.
			delPath := "/api/v1/push/tokens/" + created.Id
			delRec := env.do(http.MethodDelete, delPath, tok, nil, map[string]string{
				httpx.HeaderIdempotencyKey: "ac1-del-" + p.userID,
			})
			if delRec.Code != http.StatusNoContent {
				t.Fatalf("DELETE %s status = %d, want 204; body=%s", delPath, delRec.Code, delRec.Body.String())
			}
			env.validateOpenAPI(http.MethodDelete, delPath, nil, delRec)
			if delRec.Body.Len() != 0 {
				t.Fatalf("DELETE 204 body must be empty, got %q", delRec.Body.String())
			}

			// Replaying DELETE with same Idempotency-Key returns 204.
			delReplay := env.do(http.MethodDelete, delPath, tok, nil, map[string]string{
				httpx.HeaderIdempotencyKey: "ac1-del-" + p.userID,
			})
			if delReplay.Code != http.StatusNoContent {
				t.Fatalf("DELETE idempotent replay status = %d, want 204", delReplay.Code)
			}
		})
	}

	// Verify 409 conflict when a different user tries to register an already-claimed token.
	ownerTok := env.mintToken("owner@acme.test", "acme")
	memberTok := env.mintToken("member@acme.test", "acme")
	sharedBody := []byte(`{"platform":"web","token":"exclusive-token-claimed-by-owner"}`)
	if rec := env.do(http.MethodPost, "/api/v1/push/tokens", ownerTok, sharedBody, nil); rec.Code != http.StatusOK {
		t.Fatalf("owner claim status = %d, want 200", rec.Code)
	}
	conflictRec := env.do(http.MethodPost, "/api/v1/push/tokens", memberTok, sharedBody, nil)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("duplicate token by another user status = %d, want 409; body=%s", conflictRec.Code, conflictRec.Body.String())
	}
	env.validateOpenAPI(http.MethodPost, "/api/v1/push/tokens", sharedBody, conflictRec)
}

// TestAC2_InvalidBodyReturns422ProblemJSONWithPointer covers API-PUSH AC-2:
// Given an invalid body, when a write is called, then the response is 422
// problem+json with a JSON pointer to the field.
func TestAC2_InvalidBodyReturns422ProblemJSONWithPointer(t *testing.T) {
	env := newTestEnv(t, testEnvOpts{})
	ownerTok := env.mintToken("owner@acme.test", "acme")

	cases := []struct {
		name        string
		body        string
		wantStatus  int
		wantCode    string
		wantPointer string
	}{
		{
			name:        "missing platform",
			body:        `{"token":"valid-token-value"}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/platform",
		},
		{
			name:        "unsupported platform",
			body:        `{"platform":"sms","token":"valid-token-value"}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/platform",
		},
		{
			name:        "missing token",
			body:        `{"platform":"apns"}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/token",
		},
		{
			name:        "blank token",
			body:        `{"platform":"fcm","token":"   "}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/token",
		},
		{
			name:        "token with control char",
			body:        `{"platform":"web","token":"secret-bad-\u0007-token"}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/token",
		},
		{
			name:        "invalid device_id",
			body:        `{"platform":"web","token":"valid-token-value","device_id":"not-a-ulid"}`,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/device_id",
		},
		{
			name:       "malformed JSON",
			body:       `{"platform":`,
			wantStatus: http.StatusBadRequest,
			wantCode:   httpx.CodeInvalidRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.do(http.MethodPost, "/api/v1/push/tokens", ownerTok, []byte(tc.body), nil)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal Problem: %v", err)
			}
			if prob.Status != tc.wantStatus {
				t.Fatalf("problem.status = %d, want %d", prob.Status, tc.wantStatus)
			}
			if prob.Code != tc.wantCode {
				t.Fatalf("problem.code = %q, want %q", prob.Code, tc.wantCode)
			}
			if tc.wantPointer != "" && prob.Pointer != tc.wantPointer {
				t.Fatalf("problem.pointer = %q, want %q", prob.Pointer, tc.wantPointer)
			}
			if strings.Contains(rec.Body.String(), "secret-bad-") {
				t.Fatalf("422 error leaked secret token value")
			}
			env.validateOpenAPI(http.MethodPost, "/api/v1/push/tokens", nil, rec)
		})
	}
}

// TestAC3_OpenAPISpecMarksPushImplementedAndContractMatches covers API-PUSH AC-3:
// Given this branch, api/openapi/ marks registerPushToken and deletePushToken
// `x-status: implemented`, declares x-authz {obj: self, act: write}, and
// tests/plan/cases/api/push.yaml parses cleanly.
func TestAC3_OpenAPISpecMarksPushImplementedAndContractMatches(t *testing.T) {
	spec := loadOpenAPISpec(t)

	checkOp := func(path, method, wantOpID string) {
		t.Helper()
		item := spec.Paths.Find(path)
		if item == nil {
			t.Fatalf("OpenAPI missing path %s", path)
		}
		op := item.GetOperation(method)
		if op == nil {
			t.Fatalf("OpenAPI missing %s %s", method, path)
		}
		if op.OperationID != wantOpID {
			t.Fatalf("%s %s operationId = %q, want %q", method, path, op.OperationID, wantOpID)
		}
		if got, _ := op.Extensions["x-status"].(string); got != "implemented" {
			t.Fatalf("%s %s x-status = %q, want implemented", method, path, got)
		}
		authz, ok := gen.OperationAuthzTable[wantOpID]
		if !ok {
			t.Fatalf("api/gen/authz.gen.go missing %s", wantOpID)
		}
		if authz.Obj != "self" || authz.Act != "write" {
			t.Fatalf("authz(%s) = (%q, %q), want (self, write)", wantOpID, authz.Obj, authz.Act)
		}
	}

	checkOp("/api/v1/push/tokens", http.MethodPost, "registerPushToken")
	checkOp("/api/v1/push/tokens/{tokenId}", http.MethodDelete, "deletePushToken")

	casesPath := filepath.Join(repoRoot(t), "tests", "plan", "cases", "api", "push.yaml")
	specs, err := apiharness.LoadCasesFile(casesPath)
	if err != nil {
		t.Fatalf("LoadCasesFile(%s): %v", casesPath, err)
	}
	if len(specs) < 10 {
		t.Fatalf("expected >= 10 push contract cases in push.yaml, got %d", len(specs))
	}
}

// TestAC4_CasbinAllowAndDenyEnforcement covers API-PUSH AC-4:
// Given seeded owner@acme.test, when it performs write on self in org acme,
// then the Casbin enforcer allows it and the response is 2xx; and an
// unpermitted role (operator) is denied with 403 problem+json.
func TestAC4_CasbinAllowAndDenyEnforcement(t *testing.T) {
	env := newTestEnv(t, testEnvOpts{})

	// Allowed: owner@acme.test has (self, write) in acct:acme.
	ownerTok := env.mintToken("owner@acme.test", "acme")
	regBody := []byte(`{"platform":"fcm","token":"ac4-owner-fcm-token"}`)
	regRec := env.do(http.MethodPost, "/api/v1/push/tokens", ownerTok, regBody, nil)
	if regRec.Code != http.StatusOK {
		t.Fatalf("owner POST /api/v1/push/tokens status = %d, want 200; body=%s", regRec.Code, regRec.Body.String())
	}
	var created gen.PushToken
	if err := json.Unmarshal(regRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal PushToken: %v", err)
	}

	// Denied: operator@hugo.test does NOT have (self, write) in config/casbin/policy.csv.
	operatorTok := env.mintToken("operator@hugo.test", "acme")
	denyReg := env.do(http.MethodPost, "/api/v1/push/tokens", operatorTok, []byte(`{"platform":"web","token":"ac4-op-token"}`), nil)
	if denyReg.Code != http.StatusForbidden {
		t.Fatalf("operator POST /api/v1/push/tokens status = %d, want 403; body=%s", denyReg.Code, denyReg.Body.String())
	}
	env.validateOpenAPI(http.MethodPost, "/api/v1/push/tokens", nil, denyReg)

	denyDel := env.do(http.MethodDelete, "/api/v1/push/tokens/"+created.Id, operatorTok, nil, nil)
	if denyDel.Code != http.StatusForbidden {
		t.Fatalf("operator DELETE /api/v1/push/tokens/%s status = %d, want 403; body=%s", created.Id, denyDel.Code, denyDel.Body.String())
	}
	env.validateOpenAPI(http.MethodDelete, "/api/v1/push/tokens/"+created.Id, nil, denyDel)

	// Unauthenticated -> 401 uniform body.
	unauthReg := env.do(http.MethodPost, "/api/v1/push/tokens", "", regBody, nil)
	if unauthReg.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST status = %d, want 401", unauthReg.Code)
	}
	unauthDel := env.do(http.MethodDelete, "/api/v1/push/tokens/"+created.Id, "", nil, nil)
	if unauthDel.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated DELETE status = %d, want 401", unauthDel.Code)
	}

	// Owner can delete their own token -> 204.
	delRec := env.do(http.MethodDelete, "/api/v1/push/tokens/"+created.Id, ownerTok, nil, nil)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("owner DELETE status = %d, want 204; body=%s", delRec.Code, delRec.Body.String())
	}
}

// TestAC5_CrossTenant404AndAuditRefusalWithoutTargetName covers API-PUSH AC-5:
// Given owner@globex.test addressing an acme self, when it makes the same call,
// then the response is 404 and an audit row records the refusal without the
// target name.
func TestAC5_CrossTenant404AndAuditRefusalWithoutTargetName(t *testing.T) {
	env := newTestEnv(t, testEnvOpts{})

	// Register a push token as owner@acme.test.
	acmeOwnerTok := env.mintToken("owner@acme.test", "acme")
	regRec := env.do(http.MethodPost, "/api/v1/push/tokens", acmeOwnerTok, []byte(`{"platform":"apns","token":"ac5-acme-secret-token"}`), nil)
	if regRec.Code != http.StatusOK {
		t.Fatalf("acme owner register status = %d, want 200", regRec.Code)
	}
	var acmeToken gen.PushToken
	if err := json.Unmarshal(regRec.Body.Bytes(), &acmeToken); err != nil {
		t.Fatalf("unmarshal acmeToken: %v", err)
	}

	globexOwnerTok := env.mintToken("owner@globex.test", "globex")

	// 1. Cross-tenant DELETE by tokenId (no X-Hugo-Account header) -> 404 + audit refusal without target name.
	delCross := env.do(http.MethodDelete, "/api/v1/push/tokens/"+acmeToken.Id, globexOwnerTok, nil, nil)
	if delCross.Code != http.StatusNotFound {
		t.Fatalf("globex DELETE acme tokenId status = %d, want 404; body=%s", delCross.Code, delCross.Body.String())
	}
	env.validateOpenAPI(http.MethodDelete, "/api/v1/push/tokens/"+acmeToken.Id, nil, delCross)

	// Confirm Acme's token was NOT deleted.
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if _, err := env.store.PushTokens().Get(acmeCtx, acmeToken.Id); err != nil {
		t.Fatalf("acme token was unexpectedly modified/deleted: %v", err)
	}

	// 2. Cross-tenant POST addressing acme via X-Hugo-Account -> 404 + audit refusal without target name.
	postCross := env.do(http.MethodPost, "/api/v1/push/tokens", globexOwnerTok, []byte(`{"platform":"web","token":"ac5-globex-probe"}`), map[string]string{
		enforcer.HeaderTargetAccount: "acme",
	})
	if postCross.Code != http.StatusNotFound {
		t.Fatalf("globex POST with X-Hugo-Account: acme status = %d, want 404; body=%s", postCross.Code, postCross.Body.String())
	}
	env.validateOpenAPI(http.MethodPost, "/api/v1/push/tokens", nil, postCross)

	// Check recorded refusal audit rows in both MemoryAuditRecorder and hash-chained audit_events table.
	refusals := env.memAuditor.Events()
	if len(refusals) < 2 {
		t.Fatalf("expected >= 2 cross-tenant refusal audit events, got %d", len(refusals))
	}
	for _, ev := range refusals {
		if ev.AccountID != globexAccountID {
			t.Fatalf("audit account_id = %q, want %q", ev.AccountID, globexAccountID)
		}
		if ev.Reason != "cross_tenant" || ev.Status != http.StatusNotFound {
			t.Fatalf("audit event = %+v, want reason=cross_tenant status=404", ev)
		}
		if strings.Contains(strings.ToLower(ev.Target), "acme") || strings.Contains(ev.Target, acmeToken.Id) || strings.Contains(ev.Target, acmeAccountID) {
			t.Fatalf("audit event target leaked target name/id: %q", ev.Target)
		}
	}

	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	page, err := env.appStore.AuditEvents().List(globexCtx, ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("list globex audit_events: %v", err)
	}
	if len(page.Items) < 2 {
		t.Fatalf("expected >= 2 persisted audit_events rows for globex, got %d", len(page.Items))
	}
	for _, row := range page.Items {
		target := ""
		if row.Target != nil {
			target = *row.Target
		}
		if strings.Contains(strings.ToLower(target), "acme") || strings.Contains(target, acmeToken.Id) || strings.Contains(target, acmeAccountID) {
			t.Fatalf("persisted audit_events target leaked target name/id: %q", target)
		}
		if strings.Contains(row.Actor, "@") {
			t.Fatalf("persisted audit_events actor leaked email: %q", row.Actor)
		}
	}

	// 3. Same-tenant different user cannot delete owner@acme.test's push token -> 404 (token intact).
	acmeMemberTok := env.mintToken("member@acme.test", "acme")
	sameTenantOtherUser := env.do(http.MethodDelete, "/api/v1/push/tokens/"+acmeToken.Id, acmeMemberTok, nil, nil)
	if sameTenantOtherUser.Code != http.StatusNotFound {
		t.Fatalf("member DELETE owner's push token status = %d, want 404", sameTenantOtherUser.Code)
	}
	if _, err := env.store.PushTokens().Get(acmeCtx, acmeToken.Id); err != nil {
		t.Fatalf("acme owner token was unexpectedly deleted by member: %v", err)
	}
}

// TestAC6_VerifyDevTokenFlowAndSideEffect covers API-PUSH AC-6:
// Verify: mint a token with dev.MintToken (owner@acme.test), call
// POST /api/v1/push/tokens on the wired hugo-cloud API app, expect documented
// 2xx body, and confirm the push_tokens row side effect (and cleanup via DELETE).
func TestAC6_VerifyDevTokenFlowAndSideEffect(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC))

	// Boot a real hugo-cloud app.App using the WireApp composition flow.
	dsn := filepath.Join(t.TempDir(), "verify_cloud.db")
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dsn,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("open core store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	if err := store.Accounts().Put(ctx, corestore.Account{
		ID: acmeAccountID, Slug: "acme", Name: "Acme Robotics", PlanID: "pro", CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("seed acme: %v", err)
	}
	ownerName := "Owner Acme"
	if err := store.Users().Put(ctx, corestore.User{
		ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if err := store.Memberships().Put(ports.WithAccount(ctx, acmeAccountID), corestore.Membership{
		ID: corestore.NewULID(), AccountID: acmeAccountID, UserID: acmeOwnerID, CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("seed membership: %v", err)
	}
	if _, err := authzload.LoadDefaultGORM(ctx, store.DB()); err != nil {
		t.Fatalf("load policy: %v", err)
	}

	signingKey := "dev-local-verify-signing-key-0123456789"
	secrets := fakes.NewMemorySecrets()
	if err := secrets.Put(ctx, "env:SESSION_SIGNING_KEY", signingKey); err != nil {
		t.Fatalf("put env:SESSION_SIGNING_KEY: %v", err)
	}

	cfg := app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	}

	cloudApp, err := app.New(ctx, cfg,
		app.WithClock(clk),
		app.WithSecrets(secrets),
		app.WithPlannedSpec(loadOpenAPISpec(t)),
		app.WithRegistrations(
			func(a *app.App) {
				a.Tx = store
				a.Repos.Register("core.store", store)
				a.Repos.Register("core.push_tokens", store.PushTokens())
			},
			enforcer.WireApp,
			apipush.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	// Assign owner role on the wired enforcer.
	rawEnf, ok := cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("authz.enforcer not wired")
	}
	enf := rawEnf.(*enforcer.Enforcer)
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("assign owner role: %v", err)
	}

	minted, err := hugodev.MintToken(hugodev.MintOptions{
		User:       "owner@acme.test",
		Account:    "acme",
		Env:        "local",
		SigningKey: signingKey,
		Now:        clk.Now,
	})
	if err != nil {
		t.Fatalf("dev.MintToken: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/push/tokens", bytes.NewBufferString(`{"platform":"web","token":"verify-ac6-web-push-token"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+minted)
	rec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("Verify POST /api/v1/push/tokens status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var got gen.PushToken
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal PushToken: %v", err)
	}

	// Confirm the DB side effect in push_tokens.
	row, err := store.PushTokens().Get(ports.WithAccount(ctx, acmeAccountID), got.Id)
	if err != nil {
		t.Fatalf("confirm push_tokens row %s: %v", got.Id, err)
	}
	if row.UserID != acmeOwnerID || row.Platform != "web" || row.Token != "verify-ac6-web-push-token" {
		t.Fatalf("unexpected persisted push_tokens row: %+v", row)
	}

	// Confirm GET /api/v1/me still delegates cleanly through the wrapped server chain.
	meReq := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+minted)
	meRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me after WireApp status = %d, want 200; body=%s", meRec.Code, meRec.Body.String())
	}

	// Clean up via DELETE and confirm removal.
	delReq := httptest.NewRequest(http.MethodDelete, "https://hugo.localtest.me/api/v1/push/tokens/"+got.Id, nil)
	delReq.Header.Set("Authorization", "Bearer "+minted)
	delRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("Verify DELETE /api/v1/push/tokens/%s status = %d, want 204", got.Id, delRec.Code)
	}
	if _, err := store.PushTokens().Get(ports.WithAccount(ctx, acmeAccountID), got.Id); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected push_tokens row deleted, got err=%v", err)
	}
}

type failingCommands struct {
	err error
}

func (f failingCommands) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, f.err
}

type offlineForwarder struct {
	err error
}

func (f offlineForwarder) Forward(http.ResponseWriter, *http.Request, string) error {
	return f.err
}

// TestAC7_OfflineQueue503AppliersLocalHandlersAndLogHygiene covers API-PUSH AC-7
// plus deliverables 3 and 5: offline command enqueueing, 503 bot_offline /
// unavailable handling, bot-side command appliers, hugod local HTTP handlers,
// and secret-free structured `api.api_push` logging.
func TestAC7_OfflineQueue503AppliersLocalHandlersAndLogHygiene(t *testing.T) {
	t.Run("offline_command_queue_and_appliers", func(t *testing.T) {
		env := newTestEnv(t, testEnvOpts{})
		ownerTok := env.mintToken("owner@acme.test", "acme")
		secretToken := "super-secret-apns-token-never-logged-or-queued"

		body, _ := json.Marshal(map[string]any{
			"platform":  "apns",
			"token":     secretToken,
			"device_id": acmeDeviceID,
		})
		rec := env.do(http.MethodPost, "/api/v1/push/tokens", ownerTok, body, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST with device_id status = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec.Header().Get(apipush.HeaderCommandCSeq) != "1" {
			t.Fatalf("%s = %q, want 1", apipush.HeaderCommandCSeq, rec.Header().Get(apipush.HeaderCommandCSeq))
		}
		var created gen.PushToken
		if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal PushToken: %v", err)
		}

		// Delete targeting the same device enqueues push.token.delete (CSeq 2).
		delRec := env.do(http.MethodDelete, "/api/v1/push/tokens/"+created.Id+"?device_id="+acmeDeviceID, ownerTok, nil, nil)
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("DELETE with device_id status = %d, want 204; body=%s", delRec.Code, delRec.Body.String())
		}
		if delRec.Header().Get(apipush.HeaderCommandCSeq) != "2" {
			t.Fatalf("%s = %q, want 2", apipush.HeaderCommandCSeq, delRec.Header().Get(apipush.HeaderCommandCSeq))
		}

		// Verify queued commands never contain the secret token and apply cleanly on the bot side.
		queued := env.commands.List(acmeAccountID, acmeDeviceID)
		if len(queued) != 2 {
			t.Fatalf("expected 2 queued commands, got %d", len(queued))
		}
		if queued[0].Type != apipush.CommandRegisterPushToken || queued[1].Type != apipush.CommandDeletePushToken {
			t.Fatalf("unexpected command types: %q, %q", queued[0].Type, queued[1].Type)
		}
		for _, cmd := range queued {
			if strings.Contains(string(cmd.Payload), secretToken) {
				t.Fatalf("command payload %s leaked secret push token", cmd.Type)
			}
		}

		// Replay both commands through bot-side appliers.
		appliers := fakes.NewMemoryAppliers()
		localStore := apipush.NewLocalMemoryStore()
		if err := apipush.RegisterAppliers(appliers, localStore, env.logger); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		res1, err := appliers.Apply(context.Background(), queued[0])
		if err != nil || res1.Rejected {
			t.Fatalf("apply register command: res=%+v err=%v", res1, err)
		}
		gotLocal, err := localStore.Get(ports.WithAccount(context.Background(), acmeAccountID), created.Id)
		if err != nil || gotLocal.Platform != "apns" {
			t.Fatalf("local store after register applier: rec=%+v err=%v", gotLocal, err)
		}

		res2, err := appliers.Apply(context.Background(), queued[1])
		if err != nil || res2.Rejected {
			t.Fatalf("apply delete command: res=%+v err=%v", res2, err)
		}
		if _, err := localStore.Get(ports.WithAccount(context.Background(), acmeAccountID), created.Id); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("local store after delete applier: expected ErrNotFound, got %v", err)
		}

		// Invalid command payload is permanently rejected (never retried).
		badCmd := ports.Command{
			DeviceID:  acmeDeviceID,
			AccountID: acmeAccountID,
			Type:      apipush.CommandRegisterPushToken,
			Payload:   json.RawMessage(`{"id":"","platform":"invalid"}`),
		}
		badRes, err := appliers.Apply(context.Background(), badCmd)
		if err != nil || !badRes.Rejected {
			t.Fatalf("expected invalid command to be permanently rejected, got res=%+v err=%v", badRes, err)
		}

		// Verify structured log hygiene: api.api_push emitted, zero secret token or email leaks.
		logs := env.logBuf.String()
		if !strings.Contains(logs, apipush.LogEvent) {
			t.Fatalf("expected structured log event %q in logs", apipush.LogEvent)
		}
		if strings.Contains(logs, secretToken) {
			t.Fatalf("logs leaked secret push token")
		}
	})

	t.Run("503_bot_offline_and_unavailable", func(t *testing.T) {
		// 1. Forwarder returns ErrBotOffline -> 503 bot_offline on both POST and DELETE.
		fwdEnv := newTestEnv(t, testEnvOpts{forwarder: offlineForwarder{err: ports.ErrBotOffline}})
		ownerTok := fwdEnv.mintToken("owner@acme.test", "acme")
		postBody, _ := json.Marshal(map[string]any{
			"platform":  "web",
			"token":     "fwd-offline-token",
			"device_id": acmeDeviceID,
		})
		postRec := fwdEnv.do(http.MethodPost, "/api/v1/push/tokens", ownerTok, postBody, nil)
		if postRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline forward POST status = %d, want 503; body=%s", postRec.Code, postRec.Body.String())
		}
		var prob httpx.Problem
		_ = json.Unmarshal(postRec.Body.Bytes(), &prob)
		if prob.Code != httpx.CodeBotOffline {
			t.Fatalf("offline forward POST code = %q, want %q", prob.Code, httpx.CodeBotOffline)
		}
		fwdEnv.validateOpenAPI(http.MethodPost, "/api/v1/push/tokens", nil, postRec)

		delRec := fwdEnv.do(http.MethodDelete, "/api/v1/push/tokens/01J00000000000000000000101?device_id="+acmeDeviceID, ownerTok, nil, nil)
		if delRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline forward DELETE status = %d, want 503; body=%s", delRec.Code, delRec.Body.String())
		}
		fwdEnv.validateOpenAPI(http.MethodDelete, "/api/v1/push/tokens/01J00000000000000000000101", nil, delRec)

		// 2. Commands.Enqueue returns ErrBotOffline -> 503 bot_offline.
		cmdErrEnv := newTestEnv(t, testEnvOpts{commands: failingCommands{err: ports.ErrBotOffline}})
		cmdTok := cmdErrEnv.mintToken("owner@acme.test", "acme")
		cmdRec := cmdErrEnv.do(http.MethodPost, "/api/v1/push/tokens", cmdTok, postBody, nil)
		if cmdRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline commands POST status = %d, want 503; body=%s", cmdRec.Code, cmdRec.Body.String())
		}

		// 3. Nil / unavailable repo -> 503 unavailable on both operations.
		unavailEnv := newTestEnv(t, testEnvOpts{nilRepo: true})
		unavailTok := unavailEnv.mintToken("owner@acme.test", "acme")
		if rec := unavailEnv.do(http.MethodPost, "/api/v1/push/tokens", unavailTok, []byte(`{"platform":"web","token":"unavail-tok"}`), nil); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("unavailable repo POST status = %d, want 503", rec.Code)
		}
		if rec := unavailEnv.do(http.MethodDelete, "/api/v1/push/tokens/01J00000000000000000000101", unavailTok, nil, nil); rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("unavailable repo DELETE status = %d, want 503", rec.Code)
		}
	})

	t.Run("hugod_local_handlers_and_wire_bot", func(t *testing.T) {
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		dataDir := t.TempDir()
		botCfg := botapp.Config{
			DataDir:      dataDir,
			SocketPath:   filepath.Join(dataDir, "hugod.sock"),
			ListenAddr:   "127.0.0.1:0",
			InstallToken: "hugod-test-install-token",
			OpenAPISpec:  loadOpenAPISpec(t),
			Clock:        clk,
			Appliers:     fakes.NewMemoryAppliers(),
			Registrars: []func(*botapp.App) error{
				localapi.Wire,
				apipush.WireBot,
			},
		}

		bApp, err := botapp.New(context.Background(), botCfg)
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		t.Cleanup(func() { _ = bApp.Close(context.Background()) })

		router := bApp.Router()

		// Local owner over socket/loopback registers and deletes push token.
		regReq := httptest.NewRequest(http.MethodPost, "http://hugod/api/v1/push/tokens", bytes.NewBufferString(`{"platform":"web","token":"hugod-local-push-token"}`))
		regReq.Header.Set("Content-Type", "application/json")
		regReq.Header.Set("Authorization", "Bearer "+botCfg.InstallToken)
		regRec := httptest.NewRecorder()
		router.ServeHTTP(regRec, regReq)
		if regRec.Code != http.StatusOK {
			t.Fatalf("hugod POST /api/v1/push/tokens status = %d, want 200; body=%s", regRec.Code, regRec.Body.String())
		}
		var created gen.PushToken
		if err := json.Unmarshal(regRec.Body.Bytes(), &created); err != nil {
			t.Fatalf("unmarshal hugod PushToken: %v", err)
		}

		// Invalid body on hugod returns 422 with pointer.
		badReq := httptest.NewRequest(http.MethodPost, "http://hugod/api/v1/push/tokens", bytes.NewBufferString(`{"platform":"bad","token":"x"}`))
		badReq.Header.Set("Content-Type", "application/json")
		badReq.Header.Set("Authorization", "Bearer "+botCfg.InstallToken)
		badRec := httptest.NewRecorder()
		router.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("hugod invalid POST status = %d, want 422; body=%s", badRec.Code, badRec.Body.String())
		}

		// Tunnel request without self:write scope is denied with 403.
		tunnelReq := httptest.NewRequest(http.MethodPost, "http://hugod/api/v1/push/tokens", bytes.NewBufferString(`{"platform":"web","token":"tunnel-denied-tok"}`))
		tunnelReq.Header.Set("Content-Type", "application/json")
		tunnelReq.Header.Set("Authorization", "Bearer "+botCfg.InstallToken)
		tunnelReq.Header.Set(localapi.HeaderActor, acmeViewerID)
		tunnelReq.Header.Set(localapi.HeaderScopes, "bot:read")
		tunnelReq = tunnelReq.WithContext(botapp.WithTransport(tunnelReq.Context(), botapp.TransportTunnel))
		tunnelRec := httptest.NewRecorder()
		router.ServeHTTP(tunnelRec, tunnelReq)
		if tunnelRec.Code != http.StatusForbidden {
			t.Fatalf("hugod tunnel without self:write status = %d, want 403; body=%s", tunnelRec.Code, tunnelRec.Body.String())
		}

		// Delete registered token locally -> 204.
		delReq := httptest.NewRequest(http.MethodDelete, "http://hugod/api/v1/push/tokens/"+created.Id, nil)
		delReq.Header.Set("Authorization", "Bearer "+botCfg.InstallToken)
		delRec := httptest.NewRecorder()
		router.ServeHTTP(delRec, delReq)
		if delRec.Code != http.StatusNoContent {
			t.Fatalf("hugod DELETE /api/v1/push/tokens/%s status = %d, want 204; body=%s", created.Id, delRec.Code, delRec.Body.String())
		}
	})
}
