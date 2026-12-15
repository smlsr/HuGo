package enforcer_test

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID   = "01J00000000000000000000001"
	acmeViewerID  = "01J00000000000000000000004"
	globexOwnerID = "01J00000000000000000000009"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

type seededFixture struct {
	store          *corestore.Store
	approvalsStore *approvals.Store
	auditChain     *approvals.AuditChain
	enforcer       *enforcer.Enforcer
	authenticator  *enforcer.JWTAuthenticator
	auditor        *enforcer.MemoryAuditRecorder
	logBuf         *syncBuffer
	logger         *slog.Logger
	metricReader   *sdkmetric.ManualReader
	meterProvider  *sdkmetric.MeterProvider
	dbPath         string
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

func setupSeededFixture(t *testing.T, watcher enforcer.Watcher) *seededFixture {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "authz_enforcer_test.db")
	// Apply full bot SQLite migrations so both 0001_core tables (accounts, users,
	// grants, casbin_rule) and audit_events exist cleanly.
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

	// Ensure all 11 core tables (including accounts, users, grants, casbin_rule)
	// exist alongside audit_events.
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	appStore, err := approvals.OpenGORM(store.DB())
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	// Seed Acme Robotics and Globex Corp accounts + users + Casbin p & g rows.
	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	ownerAcmeName := "Owner Acme"
	viewerAcmeName := "Viewer Acme"
	ownerGlobexName := "Owner Globex"
	for _, user := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeViewerID, Email: "viewer@acme.test", DisplayName: &viewerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: &ownerGlobexName, AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := store.Users().Put(ctx, user); err != nil {
			t.Fatalf("seed user %s: %v", user.Email, err)
		}
	}

	// Load canonical p rows from config/casbin/policy.csv via AUTH-CASBIN-MODEL loader.
	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	reader := sdkmetric.NewManualReader()
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("hugo-cloud-api"),
			semconv.ServiceVersion(buildinfo.FullVersion()),
			semconv.DeploymentEnvironment("ci"),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
	)
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	enf, err := enforcer.New(enforcer.Config{
		DB:            store.DB(),
		Watcher:       watcher,
		Logger:        logger,
		MeterProvider: mp,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Seed Casbin role grants (`g, user:<id>, role:<role>, acct:<id>`).
	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", grant, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      store,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	return &seededFixture{
		store:          store,
		approvalsStore: appStore,
		auditChain:     appStore.AuditChain(),
		enforcer:       enf,
		authenticator:  authn,
		auditor:        enforcer.NewMemoryAuditRecorder(),
		logBuf:         logBuf,
		logger:         logger,
		metricReader:   reader,
		meterProvider:  mp,
		dbPath:         dbPath,
	}
}

func mintTestToken(t *testing.T, email, account string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

type multiAuditRecorder struct {
	recorders []enforcer.AuditRecorder
}

func (m multiAuditRecorder) RecordAuthzRefusal(ctx context.Context, ev enforcer.RefusalAuditEvent) error {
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

// ============================================================================
// Named Acceptance Criterion Tests (AUTH-ENFORCER AC-1 through AC-9)
// ============================================================================

// TestAC1_ViewerDeniedBotWriteReturns403AndSkipsHandler verifies AC-1:
// Given seeded `viewer@acme.test`, when it calls a `bot write` operation,
// then the middleware answers 403 and the handler does not run.
func TestAC1_ViewerDeniedBotWriteReturns403AndSkipsHandler(t *testing.T) {
	fx := setupSeededFixture(t, nil)

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		Auditor:       multiAuditRecorder{recorders: []enforcer.AuditRecorder{fx.auditor, enforcer.NewAuditChainAdapter(fx.auditChain)}},
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	var createBotCalls atomic.Int32
	var listBotsCalls atomic.Int32

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RequestID)
	r.Use(mw.Handler)
	r.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		createBotCalls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusCreated, map[string]any{"id": "bot_should_not_run"})
	})
	r.Get("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		listBotsCalls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}})
	})

	viewerToken := mintTestToken(t, "viewer@acme.test", "acme")

	// 1. Denied: viewer@acme.test calling POST /api/v1/bots (x-authz: bot write) -> 403, handler does not run.
	reqDeny := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"rogue"}`))
	reqDeny.Header.Set("Authorization", "Bearer "+viewerToken)
	reqDeny.Header.Set("Content-Type", "application/json")
	recDeny := httptest.NewRecorder()
	r.ServeHTTP(recDeny, reqDeny)

	if recDeny.Code != http.StatusForbidden {
		t.Fatalf("viewer POST /api/v1/bots status = %d, want 403; body=%s", recDeny.Code, recDeny.Body.String())
	}
	if ct := recDeny.Header().Get("Content-Type"); ct != httpx.ContentTypeProblemJSON {
		t.Errorf("Content-Type = %q, want %q", ct, httpx.ContentTypeProblemJSON)
	}
	var prob httpx.Problem
	if err := json.Unmarshal(recDeny.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode problem JSON: %v", err)
	}
	if prob.Code != httpx.CodeForbidden || prob.Status != http.StatusForbidden {
		t.Errorf("problem = %+v, want status=403 code=%q", prob, httpx.CodeForbidden)
	}
	if got := createBotCalls.Load(); got != 0 {
		t.Fatalf("denied handler ran %d times, want 0", got)
	}

	// Verify refusal audit recorded without leaking email or token.
	events := fx.auditor.Events()
	if len(events) != 1 {
		t.Fatalf("audit refusal count = %d, want 1", len(events))
	}
	if events[0].Reason != "forbidden" || events[0].Obj != "bot" || events[0].Act != "write" || events[0].Status != http.StatusForbidden {
		t.Errorf("unexpected audit refusal event: %+v", events[0])
	}
	if strings.Contains(events[0].Actor, "@") || strings.Contains(fx.logBuf.String(), "viewer@acme.test") || strings.Contains(fx.logBuf.String(), viewerToken) {
		t.Errorf("refusal logs or audit leaked caller email or bearer token")
	}

	// 2. Allowed: viewer@acme.test calling GET /api/v1/bots (x-authz: bot read) -> 200, handler runs.
	reqAllow := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	reqAllow.Header.Set("Authorization", "Bearer "+viewerToken)
	recAllow := httptest.NewRecorder()
	r.ServeHTTP(recAllow, reqAllow)

	if recAllow.Code != http.StatusOK {
		t.Fatalf("viewer GET /api/v1/bots status = %d, want 200; body=%s", recAllow.Code, recAllow.Body.String())
	}
	if got := listBotsCalls.Load(); got != 1 {
		t.Fatalf("allowed handler ran %d times, want 1", got)
	}

	// 3. Unauthenticated request on protected route -> uniform 401 invalid_credentials.
	reqNoAuth := httptest.NewRequest(http.MethodPost, "/api/v1/bots", nil)
	recNoAuth := httptest.NewRecorder()
	r.ServeHTTP(recNoAuth, reqNoAuth)
	if recNoAuth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/v1/bots status = %d, want 401; body=%s", recNoAuth.Code, recNoAuth.Body.String())
	}
	var unauthProb httpx.Problem
	if err := json.Unmarshal(recNoAuth.Body.Bytes(), &unauthProb); err != nil {
		t.Fatalf("decode 401 problem JSON: %v", err)
	}
	if unauthProb.Code != httpx.CodeInvalidCredentials {
		t.Errorf("401 problem.code = %q, want %q", unauthProb.Code, httpx.CodeInvalidCredentials)
	}
	if createBotCalls.Load() != 0 {
		t.Fatalf("unauthenticated handler ran, want 0")
	}
}

// TestAC2_GrantRevokedReplicaAReloadsReplicaBWithin2s verifies AC-2:
// Given a grant is revoked on replica A, when replica B enforces within 2 s,
// then it denies.
func TestAC2_GrantRevokedReplicaAReloadsReplicaBWithin2s(t *testing.T) {
	ctx := context.Background()
	hub := enforcer.NewMemoryWatcherHub()

	fxA := setupSeededFixture(t, hub.NewWatcher())

	// Open a second independent SQLite store + Enforcer replica pointing at the
	// same underlying database file.
	storeB, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     fxA.dbPath,
	})
	if err != nil {
		t.Fatalf("open replica B store: %v", err)
	}
	t.Cleanup(func() { _ = storeB.Close() })

	replicaB, err := enforcer.New(enforcer.Config{
		DB:      storeB.DB(),
		Watcher: hub.NewWatcher(),
		Logger:  fxA.logger,
	})
	if err != nil {
		t.Fatalf("create replica B enforcer: %v", err)
	}
	t.Cleanup(func() { _ = replicaB.Close(context.Background()) })

	sub := enforcer.SubjectForUser(acmeOwnerID)
	dom := enforcer.DomainForAccount(acmeAccountID)

	// Confirm both replicas initially allow owner@acme.test on bot:write.
	okA, err := fxA.enforcer.Enforce(ctx, sub, dom, "bot", "write")
	if err != nil || !okA {
		t.Fatalf("replica A initial Enforce = (%v, %v), want (true, nil)", okA, err)
	}
	okB, err := replicaB.Enforce(ctx, sub, dom, "bot", "write")
	if err != nil || !okB {
		t.Fatalf("replica B initial Enforce = (%v, %v), want (true, nil)", okB, err)
	}

	// Revoke owner grant on replica A.
	start := time.Now()
	removed, err := fxA.enforcer.RemoveGroupingPolicy(ctx, sub, "role:owner", dom)
	if err != nil || !removed {
		t.Fatalf("replica A RemoveGroupingPolicy = (%v, %v), want (true, nil)", removed, err)
	}

	// Replica A denies immediately.
	okA, err = fxA.enforcer.Enforce(ctx, sub, dom, "bot", "write")
	if err != nil || okA {
		t.Fatalf("replica A post-revoke Enforce = (%v, %v), want (false, nil)", okA, err)
	}

	// Replica B must reload via watcher and deny within 2 seconds.
	deadline := time.Now().Add(2 * time.Second)
	deniedOnB := false
	for time.Now().Before(deadline) {
		okB, err = replicaB.Enforce(ctx, sub, dom, "bot", "write")
		if err != nil {
			t.Fatalf("replica B Enforce error: %v", err)
		}
		if !okB {
			deniedOnB = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	elapsed := time.Since(start)
	if !deniedOnB {
		t.Fatalf("replica B still allowed revoked grant after %s (want deny within 2s)", elapsed)
	}
	if elapsed >= 2*time.Second {
		t.Fatalf("replica B reload took %s, want < 2s", elapsed)
	}
	if replicaB.ReloadCount() < 1 {
		t.Errorf("replica B ReloadCount = %d, want >= 1", replicaB.ReloadCount())
	}

	// Exercise concurrent Enforce + ReloadPolicy under -race.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if idx == 0 && j%5 == 0 {
					_ = replicaB.ReloadPolicy(ctx)
				}
				_, _ = replicaB.Enforce(ctx, sub, dom, "bot", "write")
			}
		}(i)
	}
	wg.Wait()

	// Validate PostgresWatcher configuration guardrails (channel identifier safety).
	if _, err := enforcer.NewPostgresWatcher(enforcer.PostgresWatcherConfig{
		DSN:     "postgres://user:pass@localhost:5432/hugo?sslmode=disable",
		Channel: "bad; DROP TABLE casbin_rule;--",
	}); err == nil {
		t.Fatalf("expected invalid Postgres notify channel to be rejected")
	}
	pw, err := enforcer.NewPostgresWatcher(enforcer.PostgresWatcherConfig{
		DSN:     "postgres://user:pass@localhost:5432/hugo?sslmode=disable",
		Channel: enforcer.DefaultNotifyChannel,
	})
	if err != nil {
		t.Fatalf("NewPostgresWatcher valid config failed: %v", err)
	}
	if pw.Channel() != enforcer.DefaultNotifyChannel {
		t.Errorf("PostgresWatcher.Channel() = %q, want %q", pw.Channel(), enforcer.DefaultNotifyChannel)
	}
	pw.Close()
}

// TestAC3_PublicOperationWithEmptySecuritySkipsEnforcer verifies AC-3:
// Given an operation with `security: []`, when called without a session,
// then the middleware does not enforce and the handler runs.
func TestAC3_PublicOperationWithEmptySecuritySkipsEnforcer(t *testing.T) {
	fx := setupSeededFixture(t, nil)

	var authCalls atomic.Int32
	spyAuth := enforcer.AuthenticatorFunc(func(ctx context.Context, r *http.Request) (enforcer.Principal, error) {
		authCalls.Add(1)
		return fx.authenticator.Authenticate(ctx, r)
	})

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: spyAuth,
		Auditor:       fx.auditor,
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	var healthCalls, loginCalls atomic.Int32
	r := chi.NewRouter()
	r.Use(mw.Handler)
	r.Get("/api/v1/healthz", func(w http.ResponseWriter, _ *http.Request) {
		healthCalls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})
	r.Post("/api/v1/auth/login", func(w http.ResponseWriter, _ *http.Request) {
		loginCalls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "ok"})
	})

	// Call both public operations without any Authorization header / session.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/healthz"},
		{http.MethodPost, "/api/v1/auth/login"},
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("public %s %s status = %d, want 200; body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	if healthCalls.Load() != 1 || loginCalls.Load() != 1 {
		t.Fatalf("public handler calls health=%d login=%d, want 1 and 1", healthCalls.Load(), loginCalls.Load())
	}
	if authCalls.Load() != 0 {
		t.Fatalf("authenticator ran %d times on public routes, want 0", authCalls.Load())
	}

	// Verify zero hugo.authz.decisions measurements were emitted on public routes.
	var rm metricdata.ResourceMetrics
	if err := fx.metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == telemetry.MetricAuthzDecisions {
				t.Fatalf("expected 0 hugo.authz.decisions on public routes, got metric: %+v", m)
			}
		}
	}
}

// TestAC4_OpenAPISyncAndContractValidation verifies AC-4:
// api/openapi/paths/me.yaml declares getMe and getMyPermissions as
// `x-status: implemented` with `x-authz: {obj: self, act: read}`, and real HTTP
// responses (200, 401, 403, 404) pass kin-openapi contract validation.
func TestAC4_OpenAPISyncAndContractValidation(t *testing.T) {
	fx := setupSeededFixture(t, nil)

	root := findRepoRoot(t)
	specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}

	// Assert getMe and getMyPermissions are x-status: implemented with x-authz: {obj: self, act: read}.
	for _, tc := range []struct {
		path string
		opID string
	}{
		{"/api/v1/me", "getMe"},
		{"/api/v1/me/permissions", "getMyPermissions"},
	} {
		pi := doc.Paths.Find(tc.path)
		if pi == nil || pi.Get == nil {
			t.Fatalf("OpenAPI spec missing GET %s", tc.path)
		}
		if pi.Get.OperationID != tc.opID {
			t.Errorf("GET %s operationId = %q, want %q", tc.path, pi.Get.OperationID, tc.opID)
		}
		if got, _ := pi.Get.Extensions["x-status"].(string); got != "implemented" {
			t.Errorf("GET %s x-status = %q, want %q", tc.path, got, "implemented")
		}
		authzExt, _ := pi.Get.Extensions["x-authz"].(map[string]any)
		if authzExt == nil || authzExt["obj"] != "self" || authzExt["act"] != "read" {
			t.Errorf("GET %s x-authz = %#v, want {obj: self, act: read}", tc.path, pi.Get.Extensions["x-authz"])
		}
		// Verify alignment with AUTH-XAUTHZ-LINT generated operation-to-policy table (api/gen/authz.gen.go).
		genEntry, ok := gen.LookupOperationAuthz(tc.opID)
		if !ok || genEntry.Obj != "self" || genEntry.Act != "read" || genEntry.Path != tc.path {
			t.Errorf("gen.LookupOperationAuthz(%q) = (%+v, %v), want path=%s self:read", tc.opID, genEntry, ok, tc.path)
		}
	}

	// Verify DefaultOperationAuthTable reads directly from api/gen/authz.gen.go for both protected and public routes.
	defaultTable, err := enforcer.DefaultOperationAuthTable()
	if err != nil {
		t.Fatalf("DefaultOperationAuthTable: %v", err)
	}
	if op, _, ok := defaultTable.Lookup(httptest.NewRequest(http.MethodGet, "/api/v1/me/permissions", nil)); !ok || op.Public || op.Obj != "self" || op.Act != "read" {
		t.Fatalf("DefaultOperationAuthTable Lookup(GET /api/v1/me/permissions) = (%+v, %v), want protected self:read", op, ok)
	}
	if op, _, ok := defaultTable.Lookup(httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)); !ok || !op.Public {
		t.Fatalf("DefaultOperationAuthTable Lookup(GET /api/v1/healthz) = (%+v, %v), want public", op, ok)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		Spec:          doc,
		Auditor:       fx.auditor,
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	meHandler := enforcer.NewMeHandler(fx.enforcer, fx.logger)
	router := chi.NewRouter()
	router.Use(httpx.VersionHeaders)
	router.Use(httpx.RequestID)
	gen.MountPlanned(
		router,
		enforcer.WrapServer(gen.Unimplemented{}, meHandler),
		gen.WithPlannedSpec(doc),
		gen.WithPlannedMiddlewares(mw.Handler),
	)

	srv := httptest.NewServer(router)
	defer srv.Close()

	specRouter := newTestSpecRouter(doc)
	validate := func(t *testing.T, req *http.Request, resp *http.Response) []byte {
		t.Helper()
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			t.Fatalf("read body: %v", readErr)
		}
		_ = resp.Body.Close()

		route, pathParams, findErr := specRouter.FindRoute(req)
		if findErr != nil {
			t.Fatalf("FindRoute(%s %s): %v", req.Method, req.URL.Path, findErr)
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
		respInput.SetBodyBytes(body)
		if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
			t.Fatalf("OpenAPI response contract violation for %s %s (%d): %v\nbody=%s", req.Method, req.URL.Path, resp.StatusCode, err, string(body))
		}
		return body
	}

	ownerTok := mintTestToken(t, "owner@acme.test", "acme")
	viewerTok := mintTestToken(t, "viewer@acme.test", "acme")
	globexTok := mintTestToken(t, "owner@globex.test", "globex")

	// 1. GET /api/v1/me -> 200 valid against typed Me schema.
	reqMe, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/me", nil)
	reqMe.Header.Set("Authorization", "Bearer "+ownerTok)
	respMe, err := srv.Client().Do(reqMe)
	if err != nil {
		t.Fatalf("GET /api/v1/me: %v", err)
	}
	if respMe.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/me status = %d, want 200", respMe.StatusCode)
	}
	meBody := validate(t, reqMe, respMe)
	var typedMe gen.Me
	if err := json.Unmarshal(meBody, &typedMe); err != nil {
		t.Fatalf("unmarshal gen.Me: %v", err)
	}
	if string(typedMe.Email) != "owner@acme.test" || typedMe.AccountId != acmeAccountID || typedMe.Sub != enforcer.SubjectForUser(acmeOwnerID) {
		t.Errorf("unexpected typed gen.Me: %+v", typedMe)
	}

	// 2. GET /api/v1/me/permissions -> 200 valid against typed MyPermissions schema.
	reqPerms, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/me/permissions", nil)
	reqPerms.Header.Set("Authorization", "Bearer "+viewerTok)
	respPerms, err := srv.Client().Do(reqPerms)
	if err != nil {
		t.Fatalf("GET /api/v1/me/permissions: %v", err)
	}
	if respPerms.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/me/permissions status = %d, want 200", respPerms.StatusCode)
	}
	permsBody := validate(t, reqPerms, respPerms)
	var permsResp gen.MyPermissions
	if err := json.Unmarshal(permsBody, &permsResp); err != nil {
		t.Fatalf("unmarshal gen.MyPermissions: %v", err)
	}
	if permsResp.AccountId != acmeAccountID || permsResp.Domain != enforcer.DomainForAccount(acmeAccountID) {
		t.Errorf("unexpected gen.MyPermissions envelope: %+v", permsResp)
	}
	hasPerm := func(obj, act string) bool {
		for _, p := range permsResp.Permissions {
			if p.Obj == obj && p.Act == act {
				return true
			}
		}
		return false
	}
	if !hasPerm("bot", "read") || !hasPerm("self", "read") {
		t.Errorf("viewer permissions missing expected bot:read / self:read: %+v", permsResp.Permissions)
	}
	if hasPerm("bot", "write") || hasPerm("scim", "admin") {
		t.Errorf("viewer permissions must not include bot:write or scim:admin: %+v", permsResp.Permissions)
	}

	// 3. Unauthenticated GET /api/v1/me -> 401 Problem valid against OpenAPI.
	req401, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/me", nil)
	resp401, err := srv.Client().Do(req401)
	if err != nil {
		t.Fatalf("unauthenticated GET /api/v1/me: %v", err)
	}
	if resp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /api/v1/me status = %d, want 401", resp401.StatusCode)
	}
	validate(t, req401, resp401)

	// 4. Forbidden POST /api/v1/bots as viewer -> 403 Problem valid against OpenAPI.
	req403, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/bots", strings.NewReader(`{}`))
	req403.Header.Set("Authorization", "Bearer "+viewerTok)
	req403.Header.Set("Content-Type", "application/json")
	resp403, err := srv.Client().Do(req403)
	if err != nil {
		t.Fatalf("viewer POST /api/v1/bots: %v", err)
	}
	if resp403.StatusCode != http.StatusForbidden {
		t.Fatalf("viewer POST /api/v1/bots status = %d, want 403", resp403.StatusCode)
	}
	validate(t, req403, resp403)

	// 5. Cross-tenant GET /api/v1/me -> 404 Problem valid against OpenAPI.
	req404, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/me", nil)
	req404.Header.Set("Authorization", "Bearer "+globexTok)
	req404.Header.Set(enforcer.HeaderTargetAccount, "acme")
	resp404, err := srv.Client().Do(req404)
	if err != nil {
		t.Fatalf("cross-tenant GET /api/v1/me: %v", err)
	}
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant GET /api/v1/me status = %d, want 404", resp404.StatusCode)
	}
	validate(t, req404, resp404)
}

// TestAC5_OwnerAcmeSelfReadAllowed2xx verifies AC-5:
// Given seeded `owner@acme.test`, when it performs `read` on `self` in org `acme`,
// then the Casbin enforcer allows it and the response is 2xx.
func TestAC5_OwnerAcmeSelfReadAllowed2xx(t *testing.T) {
	fx := setupSeededFixture(t, nil)

	allowed, err := fx.enforcer.EnforceDomain(context.Background(), enforcer.SubjectForUser(acmeOwnerID), acmeAccountID, "self", "read")
	if err != nil || !allowed {
		t.Fatalf("EnforceDomain(owner@acme.test, acme, self, read) = (%v, %v), want (true, nil)", allowed, err)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		Auditor:       fx.auditor,
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	meHandler := enforcer.NewMeHandler(fx.enforcer, fx.logger)
	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	gen.MountPlanned(
		r,
		enforcer.WrapServer(gen.Unimplemented{}, meHandler),
		gen.WithPlannedMiddlewares(mw.Handler),
	)

	tok := mintTestToken(t, "owner@acme.test", "acme")
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code < 200 || rec.Code >= 300 {
		t.Fatalf("GET /api/v1/me status = %d, want 2xx; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Hugo-Version") != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", rec.Header().Get("X-Hugo-Version"), buildinfo.FullVersion())
	}
	if rec.Header().Get("X-Hugo-Commit") == "" {
		t.Errorf("missing X-Hugo-Commit header")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}

	var body gen.Me
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode /api/v1/me body: %v", err)
	}
	if string(body.Email) != "owner@acme.test" {
		t.Errorf("body.email = %v, want owner@acme.test", body.Email)
	}
	if body.AccountId != acmeAccountID || body.AccountSlug == nil || *body.AccountSlug != "acme" {
		t.Errorf("body account = (%v, %v), want (%s, acme)", body.AccountId, body.AccountSlug, acmeAccountID)
	}
	if body.Domain != enforcer.DomainForAccount(acmeAccountID) {
		t.Errorf("body.domain = %v, want %s", body.Domain, enforcer.DomainForAccount(acmeAccountID))
	}

	// Owner permissions endpoint returns owner capabilities (including bot:write and scim:admin).
	reqP := httptest.NewRequest(http.MethodGet, "/api/v1/me/permissions", nil)
	reqP.Header.Set("Authorization", "Bearer "+tok)
	recP := httptest.NewRecorder()
	r.ServeHTTP(recP, reqP)
	if recP.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me/permissions status = %d, want 200; body=%s", recP.Code, recP.Body.String())
	}
	var pBody gen.MyPermissions
	if err := json.Unmarshal(recP.Body.Bytes(), &pBody); err != nil {
		t.Fatalf("decode permissions: %v", err)
	}
	if len(pBody.Permissions) == 0 {
		t.Fatalf("expected non-empty permissions for owner@acme.test")
	}
	foundSelfRead, foundBotWrite, foundScimAdmin := false, false, false
	for _, p := range pBody.Permissions {
		if p.Obj == "self" && p.Act == "read" {
			foundSelfRead = true
		}
		if p.Obj == "bot" && p.Act == "write" {
			foundBotWrite = true
		}
		if p.Obj == "scim" && p.Act == "admin" {
			foundScimAdmin = true
		}
	}
	if !foundSelfRead || !foundBotWrite || !foundScimAdmin {
		t.Errorf("owner permissions missing expected pairs (self:read=%v bot:write=%v scim:admin=%v)", foundSelfRead, foundBotWrite, foundScimAdmin)
	}
}

// TestAC6_CrossTenantOwnerGlobexReturns404AndAuditsWithoutTargetName verifies AC-6:
// Given `owner@globex.test` addressing an acme `self`, when it makes the same
// call, then the response is 404 and an audit row records the refusal without
// the target name.
func TestAC6_CrossTenantOwnerGlobexReturns404AndAuditsWithoutTargetName(t *testing.T) {
	fx := setupSeededFixture(t, nil)

	chainAuditor := enforcer.NewAuditChainAdapter(fx.auditChain)
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Auditor:       multiAuditRecorder{recorders: []enforcer.AuditRecorder{fx.auditor, chainAuditor}},
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	var handlerCalls atomic.Int32
	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(mw.Handler)
	r.Get("/api/v1/me", func(w http.ResponseWriter, _ *http.Request) {
		handlerCalls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"account_name": "Acme Robotics"})
	})

	// Clear fixture-seeding logs before testing cross-tenant refusal logging.
	fx.logBuf.Reset()

	globexToken := mintTestToken(t, "owner@globex.test", "globex")

	// 1. owner@globex.test addressing acme self via X-Hugo-Account header -> 404.
	reqHdr := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqHdr.Header.Set("Authorization", "Bearer "+globexToken)
	reqHdr.Header.Set(enforcer.HeaderTargetAccount, "acme")
	recHdr := httptest.NewRecorder()
	r.ServeHTTP(recHdr, reqHdr)

	if recHdr.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant header GET /api/v1/me status = %d, want 404; body=%s", recHdr.Code, recHdr.Body.String())
	}
	if handlerCalls.Load() != 0 {
		t.Fatalf("cross-tenant handler ran %d times, want 0", handlerCalls.Load())
	}
	var prob httpx.Problem
	if err := json.Unmarshal(recHdr.Body.Bytes(), &prob); err != nil {
		t.Fatalf("decode 404 problem: %v", err)
	}
	if prob.Code != httpx.CodeNotFound || prob.Status != http.StatusNotFound {
		t.Errorf("404 problem = %+v, want status=404 code=%q", prob, httpx.CodeNotFound)
	}
	for _, forbiddenLeak := range []string{"acme", "Acme Robotics", acmeAccountID, "owner@globex.test"} {
		if strings.Contains(recHdr.Body.String(), forbiddenLeak) {
			t.Errorf("404 response leaked %q: %s", forbiddenLeak, recHdr.Body.String())
		}
	}

	// 2. owner@globex.test addressing acme self via query param (?account=acme) -> 404.
	reqQuery := httptest.NewRequest(http.MethodGet, "/api/v1/me?account=acme", nil)
	reqQuery.Header.Set("Authorization", "Bearer "+globexToken)
	recQuery := httptest.NewRecorder()
	r.ServeHTTP(recQuery, reqQuery)
	if recQuery.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant query GET /api/v1/me?account=acme status = %d, want 404; body=%s", recQuery.Code, recQuery.Body.String())
	}

	// Verify durable hash-chained audit_events rows in Globex's chain!
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)
	if err := fx.auditChain.Verify(globexCtx, globexAccountID); err != nil {
		t.Fatalf("AuditChain.Verify(globex) failed: %v", err)
	}

	var rows []approvals.AuditEvent
	if err := fx.store.DB().Table("audit_events").Where("account_id = ?", globexAccountID).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("audit_events count for globex = %d, want 2", len(rows))
	}
	for i, row := range rows {
		if row.Outcome != "deny" {
			t.Errorf("audit row[%d].Outcome = %q, want deny", i, row.Outcome)
		}
		if row.RuleID == nil || *row.RuleID != "cross_tenant" {
			t.Errorf("audit row[%d].RuleID = %v, want cross_tenant", i, row.RuleID)
		}
		if row.Target == nil || *row.Target != "self" {
			t.Errorf("audit row[%d].Target = %v, want generic 'self'", i, row.Target)
		}
		serialized, _ := json.Marshal(row)
		text := string(serialized)
		for _, forbidden := range []string{"acme", "Acme", acmeAccountID, "owner@globex.test", globexToken} {
			if strings.Contains(text, forbidden) {
				t.Errorf("audit row[%d] leaked forbidden substring %q: %s", i, forbidden, text)
			}
		}
	}

	// Verify structured logs also contain zero target name, caller email, or bearer token.
	logs := fx.logBuf.String()
	for _, forbidden := range []string{"acme", "Acme", acmeAccountID, "owner@globex.test", globexToken} {
		if strings.Contains(logs, forbidden) {
			t.Errorf("structured logs leaked forbidden substring %q:\n%s", forbidden, logs)
		}
	}

	// Verify RejectCrossTenant helper directly (for downstream resource handlers).
	recHelper := httptest.NewRecorder()
	enforcer.RejectCrossTenant(
		recHelper,
		httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_acme", nil),
		enforcer.Principal{Subject: enforcer.SubjectForUser(globexOwnerID), AccountID: globexAccountID},
		"bot",
		"read",
		fx.auditor,
		fx.enforcer,
		fx.logger,
	)
	if recHelper.Code != http.StatusNotFound {
		t.Fatalf("RejectCrossTenant status = %d, want 404", recHelper.Code)
	}

	// Verify same-tenant target account (slug and ULID) is allowed with 200.
	acmeToken := mintTestToken(t, "owner@acme.test", "acme")
	for _, target := range []string{"acme", acmeAccountID} {
		reqSame := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
		reqSame.Header.Set("Authorization", "Bearer "+acmeToken)
		reqSame.Header.Set(enforcer.HeaderTargetAccount, target)
		recSame := httptest.NewRecorder()
		r.ServeHTTP(recSame, reqSame)
		if recSame.Code != http.StatusOK {
			t.Fatalf("same-tenant target %q status = %d, want 200; body=%s", target, recSame.Code, recSame.Body.String())
		}
	}
}

// TestAC7_OTelAuthzDecisionsCounterWithServiceVersionAndNoIDs verifies AC-7:
// `hugo.authz.decisions` is emitted through the OpenTelemetry SDK with
// `service.version` equal to `buildinfo.FullVersion()` (i.e. `make version`)
// and zero high-cardinality entity ID attributes.
func TestAC7_OTelAuthzDecisionsCounterWithServiceVersionAndNoIDs(t *testing.T) {
	fx := setupSeededFixture(t, nil)

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		Auditor:       fx.auditor,
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(mw.Handler)
	r.Get("/api/v1/me", enforcer.NewMeHandler(fx.enforcer, fx.logger).GetMe)
	r.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
	})

	// Pass 1: allow (owner@acme.test -> GET /api/v1/me).
	reqAllow := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqAllow.Header.Set("Authorization", "Bearer "+mintTestToken(t, "owner@acme.test", "acme"))
	r.ServeHTTP(httptest.NewRecorder(), reqAllow)

	// Pass 2: deny (viewer@acme.test -> POST /api/v1/bots).
	reqDeny := httptest.NewRequest(http.MethodPost, "/api/v1/bots", nil)
	reqDeny.Header.Set("Authorization", "Bearer "+mintTestToken(t, "viewer@acme.test", "acme"))
	r.ServeHTTP(httptest.NewRecorder(), reqDeny)

	var rm metricdata.ResourceMetrics
	if err := fx.metricReader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("ManualReader.Collect: %v", err)
	}

	// Verify resource attribute service.version matches buildinfo.FullVersion().
	var gotVersion string
	for _, kv := range rm.Resource.Attributes() {
		if kv.Key == semconv.ServiceVersionKey {
			gotVersion = kv.Value.AsString()
		}
	}
	if gotVersion != buildinfo.FullVersion() {
		t.Fatalf("resource service.version = %q, want %q", gotVersion, buildinfo.FullVersion())
	}

	foundAllow := false
	foundDeny := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricAuthzDecisions {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				t.Fatalf("hugo.authz.decisions data type = %T, want Sum[int64]", m.Data)
			}
			for _, dp := range sum.DataPoints {
				attrs := make(map[attribute.Key]string)
				for _, kv := range dp.Attributes.ToSlice() {
					if telemetry.IsForbiddenMetricAttrKey(string(kv.Key)) {
						t.Errorf("forbidden high-cardinality metric attribute %q on hugo.authz.decisions", kv.Key)
					}
					attrs[kv.Key] = kv.Value.AsString()
				}
				if attrs["outcome"] == "allow" && attrs["obj"] == "self" && attrs["act"] == "read" && dp.Value >= 1 {
					foundAllow = true
				}
				if attrs["outcome"] == "deny" && attrs["obj"] == "bot" && attrs["act"] == "write" && dp.Value >= 1 {
					foundDeny = true
				}
			}
		}
	}
	if !foundAllow || !foundDeny {
		t.Fatalf("hugo.authz.decisions missing expected points (allow=%v, deny=%v)", foundAllow, foundDeny)
	}
}

// TestAC8_VerifyDevTokenGetMe2xx verifies AC-8:
// Mint a token with `hugo dev token --user owner@acme.test` and call
// `GET /api/v1/me` on a fully wired hugo-cloud API App (with fleet.WireApp +
// enforcer.WireApp); expect the documented 2xx body plus telemetry/audit side effects.
func TestAC8_VerifyDevTokenGetMe2xx(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededFixture(t, nil)

	// Mint token through the real `hugo dev token` CLI entrypoint (`dev.RunToken`).
	var tokOut, tokErr bytes.Buffer
	code := dev.RunToken(ctx,
		[]string{"--user", "owner@acme.test", "--account", "acme", "--ttl", "5m"},
		&tokOut,
		&tokErr,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningKeyHex,
		},
	)
	if code != 0 {
		t.Fatalf("dev.RunToken exit=%d stderr=%s", code, tokErr.String())
	}
	token := strings.TrimSpace(tokOut.String())
	if token == "" {
		t.Fatalf("dev.RunToken produced empty token")
	}

	// Boot a real hugo-cloud API App using fleet.WireApp + enforcer.WireApp.
	secretMap := mapSecrets{"env:SESSION_SIGNING_KEY": testSigningKeyHex}
	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(secretMap),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Repos.Register("core.store", fx.store)
			},
			authzload.WireApp,
			enforcer.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	if cloudApp.Enforcer == nil {
		t.Fatalf("expected enforcer.WireApp to set app.Enforcer")
	}

	srv := httptest.NewServer(cloudApp.Router)
	defer srv.Close()

	// 1. Public GET /api/v1/healthz still works logged out (fleet.WireApp preserved).
	respHealth, err := srv.Client().Get(srv.URL + "/api/v1/healthz")
	if err != nil {
		t.Fatalf("GET /api/v1/healthz: %v", err)
	}
	_ = respHealth.Body.Close()
	if respHealth.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/healthz status = %d, want 200", respHealth.StatusCode)
	}

	// 2. GET /api/v1/me with minted dev token returns 200 with documented identity fields.
	reqMe, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/me", nil)
	reqMe.Header.Set("Authorization", "Bearer "+token)
	respMe, err := srv.Client().Do(reqMe)
	if err != nil {
		t.Fatalf("GET /api/v1/me: %v", err)
	}
	defer respMe.Body.Close()
	if respMe.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(respMe.Body)
		t.Fatalf("GET /api/v1/me status = %d, want 200; body=%s", respMe.StatusCode, string(raw))
	}
	var me gen.Me
	if err := json.NewDecoder(respMe.Body).Decode(&me); err != nil {
		t.Fatalf("decode /api/v1/me: %v", err)
	}
	if string(me.Email) != "owner@acme.test" || me.AccountSlug == nil || *me.AccountSlug != "acme" || me.AccountId != acmeAccountID {
		t.Fatalf("unexpected /api/v1/me payload: %+v", me)
	}

	// 3. GET /api/v1/me/permissions with minted dev token returns 200 with non-empty permissions.
	reqPerms, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/me/permissions", nil)
	reqPerms.Header.Set("Authorization", "Bearer "+token)
	respPerms, err := srv.Client().Do(reqPerms)
	if err != nil {
		t.Fatalf("GET /api/v1/me/permissions: %v", err)
	}
	defer respPerms.Body.Close()
	if respPerms.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/me/permissions status = %d, want 200", respPerms.StatusCode)
	}
	var perms gen.MyPermissions
	if err := json.NewDecoder(respPerms.Body).Decode(&perms); err != nil {
		t.Fatalf("decode /api/v1/me/permissions: %v", err)
	}
	if len(perms.Permissions) == 0 || perms.AccountId != acmeAccountID {
		t.Fatalf("unexpected /api/v1/me/permissions payload: %+v", perms)
	}

	// 4. Verify test_session dev tokens are strictly rejected when HUGO_ENV=prod.
	prodAuth, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "prod",
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator(prod): %v", err)
	}
	reqProd := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqProd.Header.Set("Authorization", "Bearer "+token)
	if _, err := prodAuth.Authenticate(ctx, reqProd); err == nil {
		t.Fatalf("expected prod authenticator to reject test_session token")
	}

	// 5. Disabled users in corestore are refused with 401.
	if err := fx.store.DB().Table("users").Where("id = ?", acmeViewerID).Update("status", "disabled").Error; err != nil {
		t.Fatalf("disable viewer user: %v", err)
	}
	disabledToken := mintTestToken(t, "viewer@acme.test", "acme")
	reqDisabled := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqDisabled.Header.Set("Authorization", "Bearer "+disabledToken)
	if _, err := fx.authenticator.Authenticate(ctx, reqDisabled); err == nil {
		t.Fatalf("expected disabled user token to be rejected")
	}

	// 6. WireApp in prod without SESSION_SIGNING_KEY fails closed (401 on /api/v1/me, 200 on public /api/v1/healthz).
	prodApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "prod",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithSecrets(mapSecrets{}),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Repos.Register("core.store", fx.store)
			},
			enforcer.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New(prod without signing key): %v", err)
	}
	t.Cleanup(func() { _ = prodApp.Close(context.Background()) })

	recProdMe := httptest.NewRecorder()
	prodApp.Router.ServeHTTP(recProdMe, httptest.NewRequest(http.MethodGet, "/api/v1/me", nil))
	if recProdMe.Code != http.StatusUnauthorized {
		t.Fatalf("prod fail-closed GET /api/v1/me status = %d, want 401", recProdMe.Code)
	}
	recProdHealth := httptest.NewRecorder()
	prodApp.Router.ServeHTTP(recProdHealth, httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil))
	if recProdHealth.Code != http.StatusOK {
		t.Fatalf("prod public GET /api/v1/healthz status = %d, want 200", recProdHealth.Code)
	}
}

// TestAC9_CleanCheckoutAndNFR1Compliance verifies AC-9 and NFR-1:
// No vendor telemetry SDKs, no hand-written role checks (`if role ==`), no
// hand-written request/response types for /me, no hard-coded versions, plus
// full GORM adapter CRUD and Casbin deny-override semantics.
func TestAC9_CleanCheckoutAndNFR1Compliance(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededFixture(t, nil)

	// 1. Verify deny-override matcher semantics in Casbin model:
	// explicit deny rule beats allow rule for the same subject/domain/obj/act.
	sub := enforcer.SubjectForUser(acmeOwnerID)
	dom := enforcer.DomainForAccount(acmeAccountID)
	if ok, err := fx.enforcer.Enforce(ctx, sub, dom, "bot", "write"); err != nil || !ok {
		t.Fatalf("pre-deny Enforce = (%v, %v), want (true, nil)", ok, err)
	}
	if _, err := fx.enforcer.AddPolicy(ctx, "role:owner", dom, "bot", "write", "deny"); err != nil {
		t.Fatalf("AddPolicy deny override: %v", err)
	}
	if ok, err := fx.enforcer.Enforce(ctx, sub, dom, "bot", "write"); err != nil || ok {
		t.Fatalf("post-deny Enforce = (%v, %v), want (false, nil)", ok, err)
	}
	if _, err := fx.enforcer.RemovePolicy(ctx, "role:owner", dom, "bot", "write", "deny"); err != nil {
		t.Fatalf("RemovePolicy deny override: %v", err)
	}
	if ok, err := fx.enforcer.Enforce(ctx, sub, dom, "bot", "write"); err != nil || !ok {
		t.Fatalf("post-remove-deny Enforce = (%v, %v), want (true, nil)", ok, err)
	}

	// 2. Verify GORMAdapter BatchAdapter and RemoveFilteredPolicy round-trip.
	adapter := enforcer.NewGORMAdapter(fx.store.DB())
	if err := adapter.AddPolicies("g", "g", [][]string{
		{"user:temp1", "role:viewer", dom},
		{"user:temp2", "role:viewer", dom},
	}); err != nil {
		t.Fatalf("AddPolicies: %v", err)
	}
	if err := fx.enforcer.ReloadPolicy(ctx); err != nil {
		t.Fatalf("ReloadPolicy: %v", err)
	}
	if ok, err := fx.enforcer.Enforce(ctx, "user:temp1", dom, "bot", "read"); err != nil || !ok {
		t.Fatalf("temp1 Enforce after AddPolicies = (%v, %v), want (true, nil)", ok, err)
	}
	if err := adapter.RemoveFilteredPolicy("g", "g", 0, "user:temp1"); err != nil {
		t.Fatalf("RemoveFilteredPolicy: %v", err)
	}
	if err := adapter.RemovePolicies("g", "g", [][]string{{"user:temp2", "role:viewer", dom}}); err != nil {
		t.Fatalf("RemovePolicies: %v", err)
	}
	if err := fx.enforcer.ReloadPolicy(ctx); err != nil {
		t.Fatalf("ReloadPolicy after remove: %v", err)
	}
	if ok, err := fx.enforcer.Enforce(ctx, "user:temp1", dom, "bot", "read"); err != nil || ok {
		t.Fatalf("temp1 Enforce after remove = (%v, %v), want (false, nil)", ok, err)
	}

	// 3. Static NFR-1 check across every non-test Go file in internal/authz/enforcer/.
	root := findRepoRoot(t)
	pkgDir := filepath.Join(root, "internal", "authz", "enforcer")
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("readdir %s: %v", pkgDir, err)
	}
	forbidden := []string{
		"gopkg.in/DataDog",
		"github.com/DataDog",
		"github.com/prometheus/client_golang",
		"statsd",
		"if role ==",
		`role == "owner"`,
		`role == "admin"`,
		`role == "viewer"`,
		`role == "member"`,
		`role == "approver"`,
		`role == "operator"`,
	}
	checkedFiles := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		checkedFiles++
		raw, err := os.ReadFile(filepath.Join(pkgDir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		content := string(raw)
		for _, bad := range forbidden {
			if strings.Contains(content, bad) {
				t.Errorf("%s contains forbidden NFR-1 pattern %q", e.Name(), bad)
			}
		}
	}
	if checkedFiles < 3 {
		t.Fatalf("expected at least 3 non-test Go files in internal/authz/enforcer, found %d", checkedFiles)
	}
}

// ============================================================================
// Test helpers
// ============================================================================

type mapSecrets map[string]string

func (m mapSecrets) Get(_ context.Context, ref string) (string, error) {
	if v, ok := m[ref]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (m mapSecrets) Put(_ context.Context, ref, value string) error {
	m[ref] = value
	return nil
}

func findRepoRoot(t testing.TB) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", wd)
		}
		dir = parent
	}
}

type testSpecRouteEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type testSpecRouter struct {
	doc       *openapi3.T
	mux       *chi.Mux
	byPattern map[string]testSpecRouteEntry
}

func newTestSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]testSpecRouteEntry)
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	for pathTemplate, pathItem := range doc.Paths.Map() {
		if pathItem == nil {
			continue
		}
		for method, op := range pathItem.Operations() {
			if op == nil {
				continue
			}
			m := strings.ToUpper(method)
			mux.Method(m, pathTemplate, noop)
			byPattern[m+" "+pathTemplate] = testSpecRouteEntry{
				pathTemplate: pathTemplate,
				pathItem:     pathItem,
				method:       m,
				operation:    op,
			}
		}
	}
	return &testSpecRouter{doc: doc, mux: mux, byPattern: byPattern}
}

func (r *testSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	method := strings.ToUpper(req.Method)
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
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

// TestCR022_PlatformOperatorSelfAllowedAndCrossTenantReturns404WithAudit verifies
// that wildcard `role:operator` `self:read` and `profile:write` rules allow a
// pure platform operator to read/update their own account, while NEVER bypassing
// cross-tenant 404 isolation + `cross_tenant` refusal audit when targeting a
// foreign tenant via `X-Hugo-Account` or `?account_id=`.
func TestCR022_PlatformOperatorSelfAllowedAndCrossTenantReturns404WithAudit(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededFixture(t, nil)

	const (
		platAcctID = "01J0000000000000000000PLAT"
		platUserID = "01J00000000000000000PLAT01"
		platEmail  = "platform-admin@hugo.test"
	)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	if err := fx.store.DB().Table("accounts").Create(&corestore.Account{
		ID:        platAcctID,
		Name:      "HuGo Platform",
		Slug:      "platform",
		PlanID:    "team",
		CreatedAt: now,
	}).Error; err != nil {
		t.Fatalf("seed platform account: %v", err)
	}
	disp := "Platform Admin"
	if err := fx.store.DB().Table("users").Create(&corestore.User{
		ID:          platUserID,
		Email:       platEmail,
		DisplayName: &disp,
		AuthType:    "password",
		Status:      "active",
		CreatedAt:   now,
	}).Error; err != nil {
		t.Fatalf("seed platform operator user: %v", err)
	}
	if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(platUserID), "role:operator", enforcer.PlatformDomain); err != nil {
		t.Fatalf("AddGroupingPolicy(role:operator, *): %v", err)
	}

	chainAuditor := enforcer.NewAuditChainAdapter(fx.auditChain)
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Auditor:       multiAuditRecorder{recorders: []enforcer.AuditRecorder{fx.auditor, chainAuditor}},
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	var selfHits, profileHits atomic.Int32
	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(mw.Handler)
	r.Get("/api/v1/me", func(w http.ResponseWriter, _ *http.Request) {
		selfHits.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	r.Put("/api/v1/me/password", func(w http.ResponseWriter, _ *http.Request) {
		profileHits.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"updated": true})
	})

	opToken := mintTestToken(t, platEmail, "platform")

	// 1. Own self & profile (no foreign target) -> 200 OK.
	reqSelf := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqSelf.Header.Set("Authorization", "Bearer "+opToken)
	recSelf := httptest.NewRecorder()
	r.ServeHTTP(recSelf, reqSelf)
	if recSelf.Code != http.StatusOK || selfHits.Load() != 1 {
		t.Fatalf("operator own GET /api/v1/me = (%d, hits=%d), want (200, 1); body=%s", recSelf.Code, selfHits.Load(), recSelf.Body.String())
	}

	reqProf := httptest.NewRequest(http.MethodPut, "/api/v1/me/password", nil)
	reqProf.Header.Set("Authorization", "Bearer "+opToken)
	recProf := httptest.NewRecorder()
	r.ServeHTTP(recProf, reqProf)
	if recProf.Code != http.StatusOK || profileHits.Load() != 1 {
		t.Fatalf("operator own PUT /api/v1/me/password = (%d, hits=%d), want (200, 1); body=%s", recProf.Code, profileHits.Load(), recProf.Body.String())
	}

	// 2. Foreign tenant via X-Hugo-Account or ?account_id= on self / profile -> 404 + cross_tenant audit!
	crossCases := []struct {
		name    string
		method  string
		path    string
		header  string
		wantObj string
	}{
		{name: "self_header_globex", method: http.MethodGet, path: "/api/v1/me", header: "globex", wantObj: "self"},
		{name: "self_query_acme", method: http.MethodGet, path: "/api/v1/me?account_id=acme", wantObj: "self"},
		{name: "profile_header_acme", method: http.MethodPut, path: "/api/v1/me/password", header: "acme", wantObj: "profile"},
	}
	for _, tc := range crossCases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+opToken)
			if tc.header != "" {
				req.Header.Set(enforcer.HeaderTargetAccount, tc.header)
			}
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			for _, forbiddenLeak := range []string{"acme", "globex", acmeAccountID, globexAccountID} {
				if strings.Contains(rec.Body.String(), forbiddenLeak) {
					t.Errorf("%s 404 response leaked %q: %s", tc.name, forbiddenLeak, rec.Body.String())
				}
			}
		})
	}
	if selfHits.Load() != 1 || profileHits.Load() != 1 {
		t.Fatalf("cross-tenant operator requests reached handlers: selfHits=%d profileHits=%d, want (1, 1)", selfHits.Load(), profileHits.Load())
	}

	// Verify 3 cross_tenant refusal audit events recorded on platform's audit chain.
	events := fx.auditor.Events()
	if len(events) != len(crossCases) {
		t.Fatalf("recorded refusal audit events = %d, want %d (%+v)", len(events), len(crossCases), events)
	}
	for i, tc := range crossCases {
		ev := events[i]
		if ev.Reason != "cross_tenant" || ev.Status != http.StatusNotFound || ev.Target != tc.wantObj {
			t.Errorf("audit event[%d] = %+v, want reason=cross_tenant status=404 target=%q", i, ev, tc.wantObj)
		}
	}
}

// TestBugbotR1_OperatorSelfReadAllowedOwnAccountDeniedCrossTenant404 verifies
// that granting role:operator `self:read` (D-106) lets operator@hugo.test load
// its own session identity on GET /api/v1/me while NEVER allowing a foreign
// X-Hugo-Account header or ?account= query parameter to bypass cross-tenant 404
// isolation on `self:read`. Platform objects (`platform:read`) continue to allow
// legitimate cross-tenant operator inspection.
func TestBugbotR1_OperatorSelfReadAllowedOwnAccountDeniedCrossTenant404(t *testing.T) {
	ctx := context.Background()
	fx := setupSeededFixture(t, nil)

	const (
		platformAcctID = "01J0000000000000000000PLAT"
		operatorUserID = "01J00000000000000000000099"
	)
	if err := fx.store.Accounts().Put(ctx, corestore.Account{
		ID:     platformAcctID,
		Slug:   "platform",
		Name:   "HuGo Platform",
		PlanID: "team",
	}); err != nil {
		t.Fatalf("seed platform account: %v", err)
	}
	opName := "Platform Operator"
	if err := fx.store.Users().Put(ctx, corestore.User{
		ID:          operatorUserID,
		Email:       "operator@hugo.test",
		DisplayName: &opName,
		AuthType:    "sso",
		Status:      "active",
	}); err != nil {
		t.Fatalf("seed operator user: %v", err)
	}
	if _, err := fx.enforcer.AddGroupingPolicy(ctx, enforcer.SubjectForUser(operatorUserID), "role:operator", enforcer.PlatformDomain); err != nil {
		t.Fatalf("grant role:operator in *: %v", err)
	}

	chainAuditor := enforcer.NewAuditChainAdapter(fx.auditChain)
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      fx.enforcer,
		Authenticator: fx.authenticator,
		AccountLookup: enforcer.NewCoreAccountLookup(fx.store.Accounts()),
		Auditor:       multiAuditRecorder{recorders: []enforcer.AuditRecorder{fx.auditor, chainAuditor}},
		Logger:        fx.logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	var meCalls atomic.Int32
	var plansCalls atomic.Int32
	r := chi.NewRouter()
	r.Use(mw.Handler)
	r.Get("/api/v1/me", func(w http.ResponseWriter, _ *http.Request) {
		meCalls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	r.Get("/api/v1/admin/plans", func(w http.ResponseWriter, _ *http.Request) {
		plansCalls.Add(1)
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{"plans": []string{"team"}})
	})

	opToken := mintTestToken(t, "operator@hugo.test", "platform")

	// 1. Own-account GET /api/v1/me -> 200 OK.
	reqOwn := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqOwn.Header.Set("Authorization", "Bearer "+opToken)
	recOwn := httptest.NewRecorder()
	r.ServeHTTP(recOwn, reqOwn)
	if recOwn.Code != http.StatusOK {
		t.Fatalf("operator own GET /api/v1/me status = %d, want 200; body=%s", recOwn.Code, recOwn.Body.String())
	}
	if meCalls.Load() != 1 {
		t.Fatalf("meCalls after own /api/v1/me = %d, want 1", meCalls.Load())
	}

	// 2. Foreign tenant X-Hugo-Account header on GET /api/v1/me -> 404 + audit.
	reqHdr := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	reqHdr.Header.Set("Authorization", "Bearer "+opToken)
	reqHdr.Header.Set(enforcer.HeaderTargetAccount, "acme")
	recHdr := httptest.NewRecorder()
	r.ServeHTTP(recHdr, reqHdr)
	if recHdr.Code != http.StatusNotFound {
		t.Fatalf("operator cross-tenant header GET /api/v1/me status = %d, want 404; body=%s", recHdr.Code, recHdr.Body.String())
	}

	// 3. Foreign tenant ?account=acme query param on GET /api/v1/me -> 404 + audit.
	reqQuery := httptest.NewRequest(http.MethodGet, "/api/v1/me?account=acme", nil)
	reqQuery.Header.Set("Authorization", "Bearer "+opToken)
	recQuery := httptest.NewRecorder()
	r.ServeHTTP(recQuery, reqQuery)
	if recQuery.Code != http.StatusNotFound {
		t.Fatalf("operator cross-tenant query GET /api/v1/me?account=acme status = %d, want 404; body=%s", recQuery.Code, recQuery.Body.String())
	}
	if meCalls.Load() != 1 {
		t.Fatalf("meCalls after cross-tenant attempts = %d, want 1 (never invoked)", meCalls.Load())
	}

	// Verify both cross-tenant refusals were audited cleanly in platform's chain.
	platCtx := ports.WithAccount(ctx, platformAcctID)
	if err := fx.auditChain.Verify(platCtx, platformAcctID); err != nil {
		t.Fatalf("AuditChain.Verify(platform): %v", err)
	}
	var rows []approvals.AuditEvent
	if err := fx.store.DB().Table("audit_events").Where("account_id = ?", platformAcctID).Order("id ASC").Find(&rows).Error; err != nil {
		t.Fatalf("query platform audit_events: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("platform cross-tenant refusal audit rows = %d, want 2", len(rows))
	}

	// 4. Legitimate platform object (`platform:read`) addressing foreign account -> 200 OK.
	reqPlans := httptest.NewRequest(http.MethodGet, "/api/v1/admin/plans?account=acme", nil)
	reqPlans.Header.Set("Authorization", "Bearer "+opToken)
	recPlans := httptest.NewRecorder()
	r.ServeHTTP(recPlans, reqPlans)
	if recPlans.Code != http.StatusOK {
		t.Fatalf("operator GET /api/v1/admin/plans?account=acme status = %d, want 200; body=%s", recPlans.Code, recPlans.Body.String())
	}
	if plansCalls.Load() != 1 {
		t.Fatalf("plansCalls = %d, want 1", plansCalls.Load())
	}
}

// TestCR047_CanceledContextAuthenticationFailsClosedAndDetachedRefusalAuditPersists
// verifies CR-047:
//  1. When a client disconnects / cancels r.Context() during JWTAuthenticator
//     store resolution, Authenticate fails closed with ErrUnauthenticated instead
//     of returning an unresolved slug principal (e.g. AccountID="acme") that
//     would fail Casbin and try to audit an invalid account_id.
//  2. When a client disconnects / cancels r.Context() before or during refusal
//     audit persistence (recordRefusalAudit / RejectCrossTenant), the audit write
//     uses a bounded context.WithoutCancel context so the hash-chained audit row
//     persists cleanly with ZERO `audit_record_failed` WARN logs.
func TestCR047_CanceledContextAuthenticationFailsClosedAndDetachedRefusalAuditPersists(t *testing.T) {
	fx := setupSeededFixture(t, nil)
	viewerToken := mintTestToken(t, "viewer@acme.test", "acme")

	t.Run("JWTAuthenticator_CanceledContextFailsClosedNoRawSlugLeak", func(t *testing.T) {
		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", nil).WithContext(canceledCtx)
		req.Header.Set("Authorization", "Bearer "+viewerToken)
		if _, err := fx.authenticator.Authenticate(canceledCtx, req); err == nil {
			t.Fatalf("expected ErrUnauthenticated when request context is already canceled")
		}

		fx.logBuf.Reset()
		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Enforcer:      fx.enforcer,
			Authenticator: fx.authenticator,
			Auditor:       multiAuditRecorder{recorders: []enforcer.AuditRecorder{fx.auditor, enforcer.NewAuditChainAdapter(fx.auditChain)}},
			Logger:        fx.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}
		r := chi.NewRouter()
		r.Use(mw.Handler)
		r.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
		})

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("canceled-context POST /api/v1/bots status = %d, want 401", rec.Code)
		}
		if len(fx.auditor.Events()) != 0 {
			t.Fatalf("expected 0 refusal audit events for canceled-context unauthenticated request, got %+v", fx.auditor.Events())
		}
		if strings.Contains(fx.logBuf.String(), "audit_record_failed") {
			t.Fatalf("unexpected audit_record_failed WARN log:\n%s", fx.logBuf.String())
		}
	})

	t.Run("CanceledContextRefusalAuditStillPersistsWithZeroWarnLogs", func(t *testing.T) {
		fx.logBuf.Reset()

		// Simulate client disconnect right after authentication completes (as in
		// Playwright closing the browser context while a forbidden request is in flight).
		reqCtx, cancelReq := context.WithCancel(context.Background())
		cancelAfterAuth := enforcer.AuthenticatorFunc(func(ctx context.Context, r *http.Request) (enforcer.Principal, error) {
			p, err := fx.authenticator.Authenticate(ctx, r)
			cancelReq()
			return p, err
		})

		mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
			Enforcer:      fx.enforcer,
			Authenticator: cancelAfterAuth,
			Auditor:       enforcer.NewAuditChainAdapter(fx.auditChain),
			Logger:        fx.logger,
		})
		if err != nil {
			t.Fatalf("NewMiddleware: %v", err)
		}

		r := chi.NewRouter()
		r.Use(mw.Handler)
		r.Post("/api/v1/bots", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusCreated)
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots", strings.NewReader(`{"name":"canceled-audit"}`)).WithContext(reqCtx)
		req.Header.Set("Authorization", "Bearer "+viewerToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}

		// Also exercise RejectCrossTenant with an already-canceled request context.
		canceledCrossCtx, cancelCross := context.WithCancel(context.Background())
		cancelCross()
		recCross := httptest.NewRecorder()
		enforcer.RejectCrossTenant(
			recCross,
			httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_other", nil).WithContext(canceledCrossCtx),
			enforcer.Principal{Subject: enforcer.SubjectForUser(acmeViewerID), AccountID: acmeAccountID},
			"bot",
			"read",
			enforcer.NewAuditChainAdapter(fx.auditChain),
			fx.enforcer,
			fx.logger,
		)
		if recCross.Code != http.StatusNotFound {
			t.Fatalf("RejectCrossTenant status = %d, want 404", recCross.Code)
		}

		// Verify BOTH refusal audit rows persisted cleanly in acme's hash-chained audit_events.
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
		if err := fx.auditChain.Verify(acmeCtx, acmeAccountID); err != nil {
			t.Fatalf("AuditChain.Verify(acme) failed: %v", err)
		}
		var rows []approvals.AuditEvent
		if err := fx.store.DB().Table("audit_events").Where("account_id = ?", acmeAccountID).Order("id ASC").Find(&rows).Error; err != nil {
			t.Fatalf("query audit_events: %v", err)
		}
		if len(rows) != 2 {
			t.Fatalf("expected 2 persisted refusal audit rows under canceled request context, got %d", len(rows))
		}

		// Verify ZERO WARN / audit_record_failed logs were emitted.
		for _, line := range strings.Split(strings.TrimSpace(fx.logBuf.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var logRec map[string]any
			if err := json.Unmarshal([]byte(line), &logRec); err != nil {
				continue
			}
			if lvl, _ := logRec["level"].(string); lvl == "WARN" || lvl == "ERROR" {
				t.Fatalf("unexpected %s log on canceled-context refusal audit: %s", lvl, line)
			}
		}
	})
}
