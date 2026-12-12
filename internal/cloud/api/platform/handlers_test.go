// Package platform_test verifies the Cloud API platform handlers, bot command
// appliers, OpenAPI contract compliance, Casbin authorization (allow/403/404),
// CR-009 client version policy & signed known connector directory, and CR-012
// versioned SKU price-list updates for ticket API-PLATFORM.
package platform_test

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
	"runtime"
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
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	meterfake "github.com/hugo-ai/hugo/internal/billing/meter/fake"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	platformapi "github.com/hugo-ai/hugo/internal/cloud/api/platform"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	globexOwnerID  = "01J00000000000000000000009"
	operatorUserID = "01J00000000000000000000099"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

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

type fakeFleetProber struct {
	mu     sync.Mutex
	report *gen.FleetReport
	err    error
}

func (f *fakeFleetProber) ProbeAll(_ context.Context) (*gen.FleetReport, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if f.report == nil {
		return nil, nil
	}
	cp := *f.report
	cp.Services = append([]gen.FleetServiceRow(nil), f.report.Services...)
	cp.Runnerd = append([]gen.FleetServiceRow(nil), f.report.Runnerd...)
	return &cp, nil
}

type fakeForwarder struct {
	mu       sync.Mutex
	offline  bool
	err      error
	status   int
	body     string
	called   int
	lastDev  string
	lastBody string
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	f.called++
	f.lastDev = deviceID
	if r.Body != nil {
		raw, _ := io.ReadAll(r.Body)
		f.lastBody = string(raw)
	}
	offline := f.offline
	err := f.err
	status := f.status
	body := f.body
	f.mu.Unlock()

	if err != nil {
		return err
	}
	if offline {
		return ports.ErrBotOffline
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.Header().Set("Content-Type", httpx.ContentTypeJSON)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
	return nil
}

type platformTestEnv struct {
	t               *testing.T
	router          chi.Router
	spec            *openapi3.T
	specRouter      routers.Router
	clock           *fakes.FakeClock
	store           *corestore.Store
	approvalsStore  *approvals.Store
	auditChain      *approvals.AuditChain
	refusalAuditor  *enforcer.MemoryAuditRecorder
	enforcer        *enforcer.Enforcer
	prober          *fakeFleetProber
	plans           *fakes.MemoryRepo[computers.Plan]
	versionPolicies *prodcapfake.MemoryVersionPolicyStore
	directory       *fakes.MemoryRepo[prodcapstore.KnownConnectorEntry]
	meter           *meterfake.MemoryMeter
	commands        *fakes.MemoryCommands
	forwarder       *fakeForwarder
	handler         *platformapi.Handler
	logBuf          *syncBuffer
	logger          *slog.Logger
	tokens          map[string]string
}

func setupPlatformTestEnv(t *testing.T) *platformTestEnv {
	t.Helper()
	ctx := context.Background()

	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)

	dbPath := filepath.Join(t.TempDir(), "platform_api_test.db")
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

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	ownerAcmeName := "Acme Owner"
	ownerGlobexName := "Globex Owner"
	operatorName := "Hugo Operator"
	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: &ownerGlobexName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: operatorUserID, Email: "operator@hugo.test", DisplayName: &operatorName, AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := store.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	enf, err := enforcer.New(enforcer.Config{
		DB:     store.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
		{enforcer.SubjectForUser(operatorUserID), "role:operator", enforcer.PlatformDomain},
		{enforcer.SubjectForUser(operatorUserID), "role:operator", enforcer.DomainForAccount(acmeAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", g, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey:     testSigningKeyHex,
		Env:            "local",
		ExpectedIssuer: "https://hugo.localtest.me",
		Store:          store,
		Clock:          clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	spec := loadLiveOpenAPISpec(t)
	refusalAud := enforcer.NewMemoryAuditRecorder()

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          spec,
		AccountLookup: testAccountLookup{store: store},
		Auditor:       refusalAud,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	prober := &fakeFleetProber{
		report: sampleFleetReport(now),
	}
	plansRepo := fakes.NewMemoryRepo(func(p computers.Plan) string { return p.ID }, fakes.WithGlobalScope[computers.Plan]())
	seedPlans(t, plansRepo)

	vpStore := prodcapfake.NewVersionPolicyStore(clk)
	if err := vpStore.UpsertPolicy(ctx, portprodcap.ClientVersionPolicy{
		Platform:            portprodcap.PlatformWeb,
		MinSupportedVersion: "0.1.0",
		RecommendedVersion:  "0.1.0",
		ForceUpdate:         false,
		UpdateURL:           "https://hugo.localtest.me/update/web",
		ReleaseNotesURL:     "https://hugo.localtest.me/releases/0.1.0",
		Message:             "Initial seeded web policy",
		UpdatedBy:           "seed",
		UpdatedAt:           now,
	}); err != nil {
		t.Fatalf("seed version policy: %v", err)
	}

	dirRepo := fakes.NewMemoryRepo(func(e prodcapstore.KnownConnectorEntry) string { return e.ID }, fakes.WithGlobalScope[prodcapstore.KnownConnectorEntry]())
	mm := meterfake.NewMemoryMeter(meterfake.WithClock(clk))
	cmds := fakes.NewMemoryCommands(clk)
	fwd := &fakeForwarder{offline: true}

	handler := platformapi.NewHandler(platformapi.Config{
		Prober:          prober,
		Plans:           plansRepo,
		VersionPolicies: vpStore,
		Directory:       dirRepo,
		Prices:          mm,
		Auditor:         appStore.AuditChain(),
		Commands:        cmds,
		Forwarder:       fwd,
		Clock:           clk,
		Logger:          logger,
	})

	r := chi.NewRouter()
	gen.MountPlanned(
		r,
		platformapi.WrapServer(gen.Unimplemented{}, handler),
		gen.WithPlannedSpec(spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)

	tokens := map[string]string{
		"operator@hugo.test": mintTestToken(t, "operator@hugo.test", "acme", now),
		"owner@acme.test":    mintTestToken(t, "owner@acme.test", "acme", now),
		"owner@globex.test":  mintTestToken(t, "owner@globex.test", "globex", now),
	}

	return &platformTestEnv{
		t:               t,
		router:          r,
		spec:            spec,
		specRouter:      newChiSpecRouter(spec),
		clock:           clk,
		store:           store,
		approvalsStore:  appStore,
		auditChain:      appStore.AuditChain(),
		refusalAuditor:  refusalAud,
		enforcer:        enf,
		prober:          prober,
		plans:           plansRepo,
		versionPolicies: vpStore,
		directory:       dirRepo,
		meter:           mm,
		commands:        cmds,
		forwarder:       fwd,
		handler:         handler,
		logBuf:          logBuf,
		logger:          logger,
		tokens:          tokens,
	}
}

type testAccountLookup struct {
	store *corestore.Store
}

func (l testAccountLookup) ResolveAccountID(ctx context.Context, slugOrID string) (string, string, bool) {
	trimmed := strings.TrimSpace(slugOrID)
	if trimmed == "" {
		return "", "", false
	}
	if acct, err := l.store.Accounts().Get(ctx, trimmed); err == nil {
		return acct.ID, acct.Slug, true
	}
	if acct, err := l.store.Accounts().GetBySlug(ctx, trimmed); err == nil {
		return acct.ID, acct.Slug, true
	}
	return "", "", false
}

func mintTestToken(t *testing.T, email, acctSlug string, now time.Time) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    acctSlug,
		Env:        "local",
		Issuer:     "https://hugo.localtest.me",
		SigningKey: testSigningKeyHex,
		TTL:        time.Hour,
		Now:        func() time.Time { return now },
	})
	if err != nil {
		t.Fatalf("MintToken(%s): %v", email, err)
	}
	return tok
}

func seedPlans(t *testing.T, repo ports.PlanRepo[computers.Plan]) {
	t.Helper()
	ctx := context.Background()
	for _, p := range []computers.Plan{
		{ID: "free", Name: "Free", Entitlements: computers.JSON(`{"max_bots":1,"max_computers":0}`)},
		{ID: "pro", Name: "Pro", Entitlements: computers.JSON(`{"max_bots":10,"max_computers":2,"always_on":true}`)},
		{ID: "enterprise", Name: "Enterprise", Entitlements: computers.JSON(`{"max_bots":100,"max_computers":25,"sso":true}`)},
	} {
		if err := repo.Put(ctx, p); err != nil {
			t.Fatalf("seed plan %s: %v", p.ID, err)
		}
	}
}

func sampleFleetReport(now time.Time) *gen.FleetReport {
	ver := buildinfo.FullVersion()
	short := buildinfo.ShortHash()
	baseVer := buildinfo.BaseVersion
	buildNum := buildinfo.BuildNumber
	commit := buildinfo.CommitHash
	buildDate := buildinfo.BuildDate
	goVer := runtime.Version()
	startedAt := now.Add(-time.Hour).Format(time.RFC3339)
	uptime := "3600"
	schemaVer := "0017"
	latency := 1
	diagMsg := "healthy internal probe; Authorization: Bearer secret-token-should-scrub"
	runnerdMsg := "heartbeat ok host=runner-01.internal"
	return &gen.FleetReport{
		Status:          "ok",
		Service:         "hugo-cloud-api",
		Mode:            "live",
		CheckedAt:       now.Format(time.RFC3339),
		Version:         ver,
		BaseVersion:     &baseVer,
		Build:           &buildNum,
		Hash:            &commit,
		ShortHash:       &short,
		BuildDate:       &buildDate,
		Go:              &goVer,
		StartedAt:       &startedAt,
		UptimeSec:       &uptime,
		SchemaVersion:   &schemaVer,
		AllUp:           true,
		AllVersionMatch: true,
		TotalServices:   1,
		UpServices:      1,
		MatchedServices: 1,
		Services: []gen.FleetServiceRow{
			{
				Service:      "hugo-cloud-api",
				Program:      "Platform",
				Module:       "API",
				Kind:         "gateway",
				Status:       "ok",
				Version:      ver,
				BaseVersion:  &baseVer,
				Build:        &buildNum,
				Hash:         &commit,
				ShortHash:    &short,
				BuildDate:    &buildDate,
				Go:           &goVer,
				StartedAt:    &startedAt,
				UptimeSec:    &uptime,
				LatencyMs:    &latency,
				VersionMatch: true,
				Message:      &diagMsg,
			},
		},
		Runnerd: []gen.FleetServiceRow{
			{
				Service:      "runner-01.internal",
				Program:      "Platform",
				Module:       "Runner",
				Kind:         "runner",
				Status:       "ok",
				Version:      ver,
				ShortHash:    &short,
				VersionMatch: true,
				Message:      &runnerdMsg,
			},
		},
	}
}

func (e *platformTestEnv) do(method, path, persona string, headers map[string]string, body any) (*http.Request, *httptest.ResponseRecorder) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				e.t.Fatalf("marshal request body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if persona != "" {
		tok, ok := e.tokens[persona]
		if !ok {
			e.t.Fatalf("unknown test persona %q", persona)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return req, rec
}

func (e *platformTestEnv) assertOpenAPIResponse(req *http.Request, rec *httptest.ResponseRecorder) {
	e.t.Helper()
	route, pathParams, err := e.specRouter.FindRoute(req)
	if err != nil {
		e.t.Fatalf("OpenAPI route lookup failed for %s %s: %v", req.Method, req.URL.Path, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
	}
	resInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 rec.Code,
		Header:                 rec.Header(),
		Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), resInput); err != nil {
		e.t.Fatalf("OpenAPI response contract violation for %s %s (status=%d body=%s): %v",
			req.Method, req.URL.Path, rec.Code, rec.Body.String(), err)
	}
}

func loadLiveOpenAPISpec(t *testing.T) *openapi3.T {
	t.Helper()
	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec %s: %v", specPath, err)
	}
	return doc
}

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	// internal/cloud/api/platform/handlers_test.go -> 4 levels up.
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

// --- Lightweight Chi-backed OpenAPI route matcher for kin-openapi response validation ---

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

func newChiSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]chiSpecEntry)
	noop := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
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
				mux.Method(m, pathTemplate, noop)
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
	rctx := chi.NewRouteContext()
	method := strings.ToUpper(req.Method)
	if !r.mux.Match(rctx, method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	pattern := rctx.RoutePattern()
	entry, ok := r.byPattern[method+" "+pattern]
	if !ok {
		return nil, nil, routers.ErrMethodNotAllowed
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.operation,
	}, params, nil
}

// =============================================================================
// AC-1: Allowed persona calls all platform operations and matches OpenAPI spec.
// =============================================================================

func TestAC1_AllowedPersonaMatchesOpenAPIContract(t *testing.T) {
	env := setupPlatformTestEnv(t)

	// 1. GET /api/v1/admin/fleet (getFleetDetail)
	req, rec := env.do(http.MethodGet, "/api/v1/admin/fleet", "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getFleetDetail status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("getFleetDetail Cache-Control = %q, want no-store", got)
	}
	if got := rec.Header().Get("X-Hugo-Version"); got == "" {
		t.Fatal("getFleetDetail missing X-Hugo-Version header")
	}
	if got := rec.Header().Get("X-Hugo-Commit"); got == "" {
		t.Fatal("getFleetDetail missing X-Hugo-Commit header")
	}
	env.assertOpenAPIResponse(req, rec)

	var fleetResp gen.FleetReport
	if err := json.Unmarshal(rec.Body.Bytes(), &fleetResp); err != nil {
		t.Fatalf("decode FleetReport: %v", err)
	}
	// Operator view keeps unredacted runnerd hostnames while scrubbing secret tokens.
	if len(fleetResp.Runnerd) != 1 || fleetResp.Runnerd[0].Service != "runner-01.internal" {
		t.Fatalf("expected unredacted runnerd hostname for operator, got %+v", fleetResp.Runnerd)
	}
	if fleetResp.Services[0].Message != nil && strings.Contains(*fleetResp.Services[0].Message, "secret-token-should-scrub") {
		t.Fatalf("expected secret token scrubbed from message, got %q", *fleetResp.Services[0].Message)
	}

	// 2. GET /api/v1/admin/plans (listPlans) with pagination
	req, rec = env.do(http.MethodGet, "/api/v1/admin/plans?limit=2", "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listPlans status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var page1 struct {
		Items      []gen.Plan `json:"items"`
		NextCursor *string    `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &page1); err != nil {
		t.Fatalf("decode listPlans page 1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected 2 plans + next_cursor, got len=%d next=%v", len(page1.Items), page1.NextCursor)
	}
	if link := rec.Header().Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link rel=next header, got %q", link)
	}

	// Follow next cursor for page 2
	req, rec = env.do(http.MethodGet, "/api/v1/admin/plans?limit=2&cursor="+*page1.NextCursor, "operator@hugo.test", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("listPlans page 2 status = %d, want 200", rec.Code)
	}
	env.assertOpenAPIResponse(req, rec)

	// 3. PUT /api/v1/admin/plans/{planId} (putPlan)
	req, rec = env.do(http.MethodPut, "/api/v1/admin/plans/pro-plus", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "ac1-put-plan-1"},
		map[string]any{
			"name": "Pro Plus",
			"entitlements": map[string]any{
				"max_bots":      25,
				"max_computers": 5,
				"always_on":     true,
			},
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("putPlan status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	var planResp gen.Plan
	if err := json.Unmarshal(rec.Body.Bytes(), &planResp); err != nil {
		t.Fatalf("decode Plan: %v", err)
	}
	if planResp.Id != "pro-plus" || planResp.Name != "Pro Plus" {
		t.Fatalf("unexpected plan response: %+v", planResp)
	}

	// 4. GET /api/v1/client/version-policy (public, anonymous)
	req, rec = env.do(http.MethodGet, "/api/v1/client/version-policy?platform=web", "", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getClientVersionPolicy status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("getClientVersionPolicy Cache-Control = %q, want no-store", got)
	}
	env.assertOpenAPIResponse(req, rec)

	// 5. PUT /api/v1/admin/client-version-policies/{platform}
	req, rec = env.do(http.MethodPut, "/api/v1/admin/client-version-policies/web", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "ac1-put-vp-1"},
		map[string]any{
			"min_supported_version": "0.1.5",
			"recommended_version":   "0.2.0",
			"force_update":          true,
			"update_url":            "https://hugo.localtest.me/update/web",
			"release_notes_url":     "https://hugo.localtest.me/releases/0.2.0",
			"message":               "Security update required",
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("putClientVersionPolicy status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	// 6. PUT /api/v1/admin/integrations/directory/{entryId}
	req, rec = env.do(http.MethodPut, "/api/v1/admin/integrations/directory/dir-github-mcp", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "ac1-put-dir-1"},
		map[string]any{
			"domain_pattern": "github.com",
			"vendor_name":    "GitHub",
			"connector_kind": "mcp",
			"endpoint_url":   "https://api.githubcopilot.com/mcp/",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"issues.read", "pull_requests.write"},
			"signature":      "ed25519:signed-github-mcp-v1",
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("putKnownDirectoryEntry status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)

	// 7. PUT /api/v1/operator/price-list
	req, rec = env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test",
		map[string]string{"Idempotency-Key": "ac1-put-price-1"},
		map[string]any{
			"model":                       "anthropic/claude-sonnet-4-6",
			"sku_kind":                    "llm",
			"provider":                    "anthropic",
			"upstream_model":              "claude-sonnet-4-6",
			"unit_kind":                   "token",
			"input_per_mtok_micros":       3000000,
			"output_per_mtok_micros":      15000000,
			"cache_read_per_mtok_micros":  300000,
			"cache_write_per_mtok_micros": 3750000,
			"markup_bps":                  1000,
			"rate_card_version":           "v1",
			"enabled":                     true,
		})
	if rec.Code != http.StatusOK {
		t.Fatalf("putPriceListEntry status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(req, rec)
}

// =============================================================================
// AC-2: Invalid body returns 422 problem+json with JSON pointer to the field.
// =============================================================================

func TestAC2_InvalidBodyReturns422WithJSONPointer(t *testing.T) {
	env := setupPlatformTestEnv(t)

	cases := []struct {
		name        string
		method      string
		path        string
		persona     string
		body        any
		wantStatus  int
		wantCode    string
		wantPointer string
	}{
		{
			name:        "putPlan missing name",
			method:      http.MethodPut,
			path:        "/api/v1/admin/plans/pro",
			persona:     "operator@hugo.test",
			body:        map[string]any{"entitlements": map[string]any{"max_bots": 1}},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/name",
		},
		{
			name:        "putPlan missing entitlements",
			method:      http.MethodPut,
			path:        "/api/v1/admin/plans/pro",
			persona:     "operator@hugo.test",
			body:        map[string]any{"name": "Pro"},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/entitlements",
		},
		{
			name:        "putPlan invalid planId uppercase",
			method:      http.MethodPut,
			path:        "/api/v1/admin/plans/BAD_PLAN",
			persona:     "operator@hugo.test",
			body:        map[string]any{"name": "Bad", "entitlements": map[string]any{}},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/planId",
		},
		{
			name:        "putPlan unknown field",
			method:      http.MethodPut,
			path:        "/api/v1/admin/plans/pro",
			persona:     "operator@hugo.test",
			body:        map[string]any{"name": "Pro", "entitlements": map[string]any{}, "bogus": true},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/bogus",
		},
		{
			name:    "putClientVersionPolicy min exceeds recommended",
			method:  http.MethodPut,
			path:    "/api/v1/admin/client-version-policies/web",
			persona: "operator@hugo.test",
			body: map[string]any{
				"min_supported_version": "2.0.0",
				"recommended_version":   "1.0.0",
				"update_url":            "https://hugo.localtest.me/update/web",
			},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/min_supported_version",
		},
		{
			name:    "putClientVersionPolicy bad update_url",
			method:  http.MethodPut,
			path:    "/api/v1/admin/client-version-policies/web",
			persona: "operator@hugo.test",
			body: map[string]any{
				"min_supported_version": "1.0.0",
				"recommended_version":   "1.2.0",
				"update_url":            "javascript:alert(1)",
			},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/update_url",
		},
		{
			name:    "putKnownDirectoryEntry invalid connector_kind",
			method:  http.MethodPut,
			path:    "/api/v1/admin/integrations/directory/dir-1",
			persona: "operator@hugo.test",
			body: map[string]any{
				"domain_pattern": "example.com",
				"vendor_name":    "Example",
				"connector_kind": "soap",
				"endpoint_url":   "https://example.com/mcp",
				"transport":      "streamable_http",
				"auth_method":    "oauth21",
				"trust_tier":     "verified_vendor",
				"capabilities":   []string{"read"},
				"signature":      "ed25519:sig",
			},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/connector_kind",
		},
		{
			name:    "putKnownDirectoryEntry missing signature",
			method:  http.MethodPut,
			path:    "/api/v1/admin/integrations/directory/dir-1",
			persona: "operator@hugo.test",
			body: map[string]any{
				"domain_pattern": "example.com",
				"vendor_name":    "Example",
				"connector_kind": "mcp",
				"endpoint_url":   "https://example.com/mcp",
				"transport":      "streamable_http",
				"auth_method":    "oauth21",
				"trust_tier":     "verified_vendor",
				"capabilities":   []string{"read"},
			},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/signature",
		},
		{
			name:    "putPriceListEntry negative input rate",
			method:  http.MethodPut,
			path:    "/api/v1/operator/price-list",
			persona: "operator@hugo.test",
			body: map[string]any{
				"model":                 "openai/gpt-5",
				"input_per_mtok_micros": -100,
			},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/input_per_mtok_micros",
		},
		{
			name:    "putPriceListEntry effective_to before effective_from",
			method:  http.MethodPut,
			path:    "/api/v1/operator/price-list",
			persona: "operator@hugo.test",
			body: map[string]any{
				"model":          "openai/gpt-5",
				"effective_from": "2026-12-13T00:00:00Z",
				"effective_to":   "2026-12-12T00:00:00Z",
			},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/effective_to",
		},
		{
			name:        "getClientVersionPolicy invalid platform query",
			method:      http.MethodGet,
			path:        "/api/v1/client/version-policy?platform=beos",
			persona:     "",
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/query/platform",
		},
		{
			name:       "putPlan malformed JSON returns 400",
			method:     http.MethodPut,
			path:       "/api/v1/admin/plans/pro",
			persona:    "operator@hugo.test",
			body:       "{not-json",
			wantStatus: http.StatusBadRequest,
			wantCode:   httpx.CodeInvalidRequest,
		},
		{
			name:       "listPlans invalid cursor returns 400",
			method:     http.MethodGet,
			path:       "/api/v1/admin/plans?cursor=not!!!valid",
			persona:    "operator@hugo.test",
			wantStatus: http.StatusBadRequest,
			wantCode:   httpx.CodeInvalidCursor,
		},
		{
			name:       "listPlans invalid limit returns 400",
			method:     http.MethodGet,
			path:       "/api/v1/admin/plans?limit=0",
			persona:    "operator@hugo.test",
			wantStatus: http.StatusBadRequest,
			wantCode:   httpx.CodeInvalidLimit,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, rec := env.do(tc.method, tc.path, tc.persona, nil, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("decode Problem: %v", err)
			}
			if prob.Code != tc.wantCode {
				t.Fatalf("problem.code = %q, want %q (body=%s)", prob.Code, tc.wantCode, rec.Body.String())
			}
			if tc.wantPointer != "" {
				if prob.Pointer == nil || *prob.Pointer != tc.wantPointer {
					t.Fatalf("problem.pointer = %v, want %q", prob.Pointer, tc.wantPointer)
				}
			}
			env.assertOpenAPIResponse(req, rec)
		})
	}
}

// =============================================================================
// AC-3: OpenAPI operations are x-status: implemented and match booted routes.
// =============================================================================

func TestAC3_OpenAPISyncAndImplementedOperations(t *testing.T) {
	env := setupPlatformTestEnv(t)

	expected := []struct {
		method      string
		path        string
		operationID string
		public      bool
		obj         string
		act         string
	}{
		{http.MethodGet, "/api/v1/admin/fleet", "getFleetDetail", false, "platform", "read"},
		{http.MethodGet, "/api/v1/admin/plans", "listPlans", false, "platform", "read"},
		{http.MethodPut, "/api/v1/admin/plans/{planId}", "putPlan", false, "platform", "admin"},
		{http.MethodGet, "/api/v1/client/version-policy", "getClientVersionPolicy", true, "", ""},
		{http.MethodPut, "/api/v1/admin/client-version-policies/{platform}", "putClientVersionPolicy", false, "platform", "admin"},
		{http.MethodPut, "/api/v1/admin/integrations/directory/{entryId}", "putKnownDirectoryEntry", false, "platform", "admin"},
		{http.MethodPut, "/api/v1/operator/price-list", "putPriceListEntry", false, "platform", "admin"},
	}

	registered := make(map[string]bool)
	if err := chi.Walk(env.router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		registered[strings.ToUpper(method)+" "+route] = true
		return nil
	}); err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}

	for _, want := range expected {
		item := env.spec.Paths.Find(want.path)
		if item == nil {
			t.Fatalf("OpenAPI spec missing path %s", want.path)
		}
		op := item.GetOperation(want.method)
		if op == nil {
			t.Fatalf("OpenAPI spec missing %s %s", want.method, want.path)
		}
		if op.OperationID != want.operationID {
			t.Fatalf("%s %s operationId = %q, want %q", want.method, want.path, op.OperationID, want.operationID)
		}
		if got, _ := op.Extensions["x-status"].(string); got != "implemented" {
			t.Fatalf("%s x-status = %q, want implemented", want.operationID, got)
		}
		if got, _ := op.Extensions["x-ticket"].(string); got != "API-PLATFORM" {
			t.Fatalf("%s x-ticket = %q, want API-PLATFORM", want.operationID, got)
		}
		if want.public {
			if op.Security == nil || len(*op.Security) != 0 {
				t.Fatalf("%s expected security: []", want.operationID)
			}
			if reason, _ := op.Extensions["x-public-reason"].(string); strings.TrimSpace(reason) == "" {
				t.Fatalf("%s missing x-public-reason", want.operationID)
			}
		} else {
			rawAuthz, ok := op.Extensions["x-authz"].(map[string]any)
			if !ok {
				t.Fatalf("%s missing x-authz extension", want.operationID)
			}
			if rawAuthz["obj"] != want.obj || rawAuthz["act"] != want.act {
				t.Fatalf("%s x-authz = %v, want {obj:%s act:%s}", want.operationID, rawAuthz, want.obj, want.act)
			}
		}
		if !registered[want.method+" "+want.path] {
			t.Fatalf("booted Chi router missing %s %s", want.method, want.path)
		}
	}
}

// =============================================================================
// AC-4: operator@hugo.test allowed platform:admin in org acme + idempotency + audit.
// =============================================================================

func TestAC4_OperatorAllowedPlatformAdminInOrgAcme(t *testing.T) {
	env := setupPlatformTestEnv(t)

	// Operator calls putPlan with Idempotency-Key in org acme.
	headers := map[string]string{
		"Idempotency-Key": "op-acme-plan-idem-1",
		"X-Hugo-Account":  "acme",
	}
	payload := map[string]any{
		"name":         "Scale",
		"entitlements": map[string]any{"max_bots": 50, "max_computers": 10},
	}
	_, rec1 := env.do(http.MethodPut, "/api/v1/admin/plans/scale", "operator@hugo.test", headers, payload)
	if rec1.Code != http.StatusOK {
		t.Fatalf("operator putPlan status = %d, want 200 (body=%s)", rec1.Code, rec1.Body.String())
	}

	// Exact retry with same Idempotency-Key replays cached response without duplicating audit row.
	_, rec2 := env.do(http.MethodPut, "/api/v1/admin/plans/scale", "operator@hugo.test", headers, payload)
	if rec2.Code != http.StatusOK {
		t.Fatalf("idempotent replay status = %d, want 200", rec2.Code)
	}
	if rec1.Body.String() != rec2.Body.String() {
		t.Fatalf("idempotent replay body diverged:\nfirst:  %s\nsecond: %s", rec1.Body.String(), rec2.Body.String())
	}

	// Reusing same Idempotency-Key with a different payload returns 409 idempotency_key_reuse.
	_, recConflict := env.do(http.MethodPut, "/api/v1/admin/plans/scale", "operator@hugo.test", headers, map[string]any{
		"name":         "Scale Modified",
		"entitlements": map[string]any{"max_bots": 99},
	})
	if recConflict.Code != http.StatusConflict {
		t.Fatalf("idempotency mismatch status = %d, want 409 (body=%s)", recConflict.Code, recConflict.Body.String())
	}
	var prob gen.Problem
	_ = json.Unmarshal(recConflict.Body.Bytes(), &prob)
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("conflict code = %q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Verify tamper-evident audit_events chain recorded exactly one platform.plan.put row.
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := env.auditChain.Verify(acctCtx, acmeAccountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
	events, err := env.approvalsStore.AuditEvents().List(acctCtx, ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("audit chain list: %v", err)
	}
	planAudits := 0
	for _, ev := range events.Items {
		if ev.Action == "platform.plan.put" {
			planAudits++
			if ev.Target == nil || *ev.Target != "plan:scale" {
				t.Fatalf("unexpected audit target: %v", ev.Target)
			}
		}
	}
	if planAudits != 1 {
		t.Fatalf("expected exactly 1 platform.plan.put audit event (idempotency prevents duplicates), got %d", planAudits)
	}
}

// =============================================================================
// AC-5: owner@acme.test denied 403 forbidden; owner@globex.test cross-tenant 404.
// =============================================================================

func TestAC5_OwnerDenied403AndCrossTenantGlobex404(t *testing.T) {
	env := setupPlatformTestEnv(t)

	protectedCalls := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"getFleetDetail", http.MethodGet, "/api/v1/admin/fleet", nil},
		{"listPlans", http.MethodGet, "/api/v1/admin/plans", nil},
		{"putPlan", http.MethodPut, "/api/v1/admin/plans/pro", map[string]any{"name": "Pro", "entitlements": map[string]any{}}},
		{"putClientVersionPolicy", http.MethodPut, "/api/v1/admin/client-version-policies/web", map[string]any{
			"min_supported_version": "0.1.0", "recommended_version": "0.1.0", "update_url": "https://hugo.localtest.me/update/web",
		}},
		{"putKnownDirectoryEntry", http.MethodPut, "/api/v1/admin/integrations/directory/dir-1", map[string]any{
			"domain_pattern": "github.com", "vendor_name": "GitHub", "connector_kind": "mcp",
			"endpoint_url": "https://api.githubcopilot.com/mcp/", "transport": "streamable_http",
			"auth_method": "oauth21", "trust_tier": "verified_vendor",
			"capabilities": []string{"read"}, "signature": "ed25519:sig",
		}},
		{"putPriceListEntry", http.MethodPut, "/api/v1/operator/price-list", map[string]any{
			"model": "openai/gpt-5", "input_per_mtok_micros": 1000000,
		}},
	}

	for _, tc := range protectedCalls {
		t.Run("unauthenticated_401_"+tc.name, func(t *testing.T) {
			_, rec := env.do(tc.method, tc.path, "", nil, tc.body)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("%s unauthenticated status = %d, want 401", tc.name, rec.Code)
			}
		})

		t.Run("owner_acme_403_"+tc.name, func(t *testing.T) {
			req, rec := env.do(tc.method, tc.path, "owner@acme.test", nil, tc.body)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("%s owner@acme.test status = %d, want 403 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
			var prob gen.Problem
			_ = json.Unmarshal(rec.Body.Bytes(), &prob)
			if prob.Code != httpx.CodeForbidden {
				t.Fatalf("%s problem.code = %q, want %q", tc.name, prob.Code, httpx.CodeForbidden)
			}
			env.assertOpenAPIResponse(req, rec)
		})

		t.Run("owner_globex_cross_tenant_acme_404_"+tc.name, func(t *testing.T) {
			before := len(env.refusalAuditor.Events())
			req, rec := env.do(tc.method, tc.path, "owner@globex.test", map[string]string{
				enforcer.HeaderTargetAccount: "acme",
			}, tc.body)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s owner@globex.test addressing acme status = %d, want 404 (body=%s)", tc.name, rec.Code, rec.Body.String())
			}
			var prob gen.Problem
			_ = json.Unmarshal(rec.Body.Bytes(), &prob)
			if prob.Code != httpx.CodeNotFound {
				t.Fatalf("%s cross-tenant code = %q, want %q", tc.name, prob.Code, httpx.CodeNotFound)
			}
			if strings.Contains(strings.ToLower(rec.Body.String()), "acme") {
				t.Fatalf("cross-tenant 404 leaked target tenant name: %s", rec.Body.String())
			}
			env.assertOpenAPIResponse(req, rec)

			afterEvents := env.refusalAuditor.Events()
			if len(afterEvents) <= before {
				t.Fatalf("expected cross-tenant refusal audit event for %s", tc.name)
			}
			last := afterEvents[len(afterEvents)-1]
			if strings.Contains(strings.ToLower(last.Target), "acme") {
				t.Fatalf("refusal audit leaked target tenant name in Target=%q", last.Target)
			}
		})
	}
}

// =============================================================================
// AC-6: Offline queue (202), 503 bot_offline, live tunnel forward, bot appliers & local hugod routes.
// =============================================================================

func TestAC6_DeviceForwardingOfflineQueue503AndBotAppliers(t *testing.T) {
	env := setupPlatformTestEnv(t)
	ctx := context.Background()

	// 1. Offline read targeting device -> 503 bot_offline.
	env.forwarder.offline = true
	_, rec := env.do(http.MethodGet, "/api/v1/admin/fleet", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"}, nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline device read status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
	}
	var prob gen.Problem
	_ = json.Unmarshal(rec.Body.Bytes(), &prob)
	if prob.Code != httpx.CodeBotOffline {
		t.Fatalf("offline read problem.code = %q, want %q", prob.Code, httpx.CodeBotOffline)
	}

	// 2. Prober unavailable without device -> 503 FLEET_UNAVAILABLE.
	env.prober.err = errors.New("probe failure")
	_, recUnavail := env.do(http.MethodGet, "/api/v1/admin/fleet", "operator@hugo.test", nil, nil)
	if recUnavail.Code != http.StatusServiceUnavailable {
		t.Fatalf("prober failure status = %d, want 503", recUnavail.Code)
	}
	_ = json.Unmarshal(recUnavail.Body.Bytes(), &prob)
	if prob.Code != fleet.CodeFleetUnavailable {
		t.Fatalf("prober failure code = %q, want %q", prob.Code, fleet.CodeFleetUnavailable)
	}
	env.prober.err = nil

	// 3. Live tunnel forward when device is online.
	env.forwarder.offline = false
	env.forwarder.status = http.StatusOK
	env.forwarder.body = `{"items":[],"next_cursor":null}`
	_, recLive := env.do(http.MethodGet, "/api/v1/admin/plans", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"}, nil)
	if recLive.Code != http.StatusOK || env.forwarder.lastDev != "dev-atlas-1" {
		t.Fatalf("expected live forward to dev-atlas-1, status=%d lastDev=%q", recLive.Code, env.forwarder.lastDev)
	}

	// 4. Offline writes targeting device -> 202 queued into ports.Commands, then applied by bot appliers.
	env.forwarder.offline = true
	_, recQPlan := env.do(http.MethodPut, "/api/v1/admin/plans/bot-plan", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"},
		map[string]any{"name": "Bot Plan", "entitlements": map[string]any{"max_bots": 3}})
	if recQPlan.Code != http.StatusAccepted {
		t.Fatalf("offline putPlan status = %d, want 202 (body=%s)", recQPlan.Code, recQPlan.Body.String())
	}

	_, recQVP := env.do(http.MethodPut, "/api/v1/admin/client-version-policies/hugod", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"},
		map[string]any{
			"min_supported_version": "0.1.2",
			"recommended_version":   "0.1.3",
			"force_update":          true,
			"update_url":            "https://hugo.localtest.me/update/hugod",
		})
	if recQVP.Code != http.StatusAccepted {
		t.Fatalf("offline putClientVersionPolicy status = %d, want 202", recQVP.Code)
	}

	_, recQDir := env.do(http.MethodPut, "/api/v1/admin/integrations/directory/dir-linear", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"},
		map[string]any{
			"domain_pattern": "linear.app",
			"vendor_name":    "Linear",
			"connector_kind": "mcp",
			"endpoint_url":   "https://mcp.linear.app/mcp",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"issues.read"},
			"signature":      "ed25519:linear-sig",
		})
	if recQDir.Code != http.StatusAccepted {
		t.Fatalf("offline putKnownDirectoryEntry status = %d, want 202", recQDir.Code)
	}

	_, recQPrice := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"},
		map[string]any{
			"model":                 "openai/gpt-5-mini",
			"input_per_mtok_micros": 250000,
			"rate_card_version":     "v1",
		})
	if recQPrice.Code != http.StatusAccepted {
		t.Fatalf("offline putPriceListEntry status = %d, want 202", recQPrice.Code)
	}

	// Register bot-side appliers onto local bot stores and replay every queued command.
	localPlans := fakes.NewMemoryRepo(func(p computers.Plan) string { return p.ID }, fakes.WithGlobalScope[computers.Plan]())
	localVP := prodcapfake.NewVersionPolicyStore(env.clock)
	localDir := fakes.NewMemoryRepo(func(e prodcapstore.KnownConnectorEntry) string { return e.ID }, fakes.WithGlobalScope[prodcapstore.KnownConnectorEntry]())
	localMeter := meterfake.NewMemoryMeter(meterfake.WithClock(env.clock))
	appliers := fakes.NewMemoryAppliers()

	if err := platformapi.RegisterAppliers(appliers, platformapi.ApplierConfig{
		Plans:           localPlans,
		VersionPolicies: localVP,
		Directory:       localDir,
		Prices:          localMeter,
		Auditor:         env.auditChain,
		Clock:           env.clock,
		Logger:          env.logger,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	queued := env.commands.List(acmeAccountID, "dev-atlas-1")
	if len(queued) != 4 {
		t.Fatalf("expected 4 queued commands for dev-atlas-1, got %d", len(queued))
	}
	for _, cmd := range queued {
		res, err := appliers.Apply(ctx, cmd)
		if err != nil {
			t.Fatalf("Apply(%s): %v", cmd.Type, err)
		}
		if res.Rejected {
			t.Fatalf("Apply(%s) unexpectedly rejected: %s", cmd.Type, res.Reason)
		}
	}

	// Malformed command payload is permanently rejected (not retried).
	badRes, err := appliers.Apply(ctx, ports.Command{
		DeviceID: "dev-atlas-1",
		CSeq:     99,
		Type:     platformapi.CommandPutPlan,
		Payload:  json.RawMessage(`{"plan_id":"BAD","request":{}}`),
	})
	if err != nil || !badRes.Rejected {
		t.Fatalf("expected permanent rejection for invalid command payload, got res=%+v err=%v", badRes, err)
	}

	// Local hugod HTTP router serves the exact same operations against local stores.
	localRouter := chi.NewRouter()
	localHandler := platformapi.NewLocalHandler(platformapi.Config{
		Prober:          env.prober,
		Plans:           localPlans,
		VersionPolicies: localVP,
		Directory:       localDir,
		Prices:          localMeter,
		Clock:           env.clock,
		Logger:          env.logger,
	})
	platformapi.MountLocalRoutes(localRouter, localHandler)

	localReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/admin/plans", nil)
	localRec := httptest.NewRecorder()
	localRouter.ServeHTTP(localRec, localReq)
	if localRec.Code != http.StatusOK || !strings.Contains(localRec.Body.String(), `"bot-plan"`) {
		t.Fatalf("local hugod listPlans status=%d body=%s", localRec.Code, localRec.Body.String())
	}

	localVPReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/client/version-policy?platform=hugod", nil)
	localVPRec := httptest.NewRecorder()
	localRouter.ServeHTTP(localVPRec, localVPReq)
	if localVPRec.Code != http.StatusOK || !strings.Contains(localVPRec.Body.String(), `"0.1.2"`) {
		t.Fatalf("local hugod getClientVersionPolicy status=%d body=%s", localVPRec.Code, localVPRec.Body.String())
	}

	// Offline write with no command queue returns 503 bot_offline.
	noQueueHandler := platformapi.NewHandler(platformapi.Config{
		Forwarder: &fakeForwarder{offline: true},
		Clock:     env.clock,
	})
	noQueueRouter := chi.NewRouter()
	gen.MountPlanned(noQueueRouter, platformapi.WrapServer(gen.Unimplemented{}, noQueueHandler), gen.WithPlannedSpec(env.spec))
	nqReq := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me/api/v1/admin/plans/p1",
		strings.NewReader(`{"name":"P1","entitlements":{}}`))
	nqReq.Header.Set("Content-Type", "application/json")
	nqReq.Header.Set(platformapi.HeaderTargetDevice, "dev-offline")
	nqRec := httptest.NewRecorder()
	noQueueRouter.ServeHTTP(nqRec, nqReq)
	if nqRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline write without command queue status = %d, want 503", nqRec.Code)
	}
}

// =============================================================================
// AC-7: NFR static checks (no role checks, no vendor telemetry, structured logs, WireApp).
// =============================================================================

func TestAC7_NFRStaticChecksStructuredLogsAndWireApp(t *testing.T) {
	pkgDir := filepath.Join(repoRoot(t), "internal", "cloud", "api", "platform")
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", pkgDir, err)
	}

	forbidden := []string{
		`role == "owner"`,
		`role == "admin"`,
		`role == "member"`,
		`role == "viewer"`,
		`role == "approver"`,
		`role == "operator"`,
		`dd-trace`,
		`datadog`,
		`prometheus`,
		`statsd`,
	}
	checked := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		checked++
		raw, err := os.ReadFile(filepath.Join(pkgDir, entry.Name()))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", entry.Name(), err)
		}
		src := string(raw)
		for _, needle := range forbidden {
			if strings.Contains(src, needle) {
				t.Errorf("%s contains forbidden pattern %q (NFR-1)", entry.Name(), needle)
			}
		}
	}
	if checked < 2 {
		t.Fatalf("expected >= 2 production Go files checked, got %d", checked)
	}

	// Verify structured api.api_platform logs include required fields and never leak secrets/tokens.
	env := setupPlatformTestEnv(t)
	_, _ = env.do(http.MethodGet, "/api/v1/admin/plans", "operator@hugo.test", nil, nil)
	logs := env.logBuf.String()
	if !strings.Contains(logs, `"msg":"api.api_platform"`) {
		t.Fatalf("expected api.api_platform structured log event, got: %s", logs)
	}
	for _, field := range []string{`"account_id"`, `"bot_id"`, `"run_id"`, `"outcome"`} {
		if !strings.Contains(logs, field) {
			t.Fatalf("expected required log field %s in %s", field, logs)
		}
	}
	if strings.Contains(logs, env.tokens["operator@hugo.test"]) {
		t.Fatal("bearer token leaked into structured logs")
	}

	// Verify WireApp integrates cleanly with app.App for RoleAPI and is a no-op for non-API roles.
	a, err := app.New(context.Background(), app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
	}, app.WithRegistrations(func(a *app.App) {
		a.Repos.Register(platformapi.RepoKeyFleetProber, env.prober)
		a.Repos.Register(platformapi.RepoKeyPlans, env.plans)
		a.Repos.Register(prodcapstore.RepoNameClientVersionPolicies, env.versionPolicies)
		a.Repos.Register(prodcapstore.RepoNameKnownConnectorDirectory, env.directory)
		a.Repos.Register(platformapi.RepoKeyPriceCatalog, env.meter)
		a.Repos.Register(platformapi.RepoKeyAuditChain, env.auditChain)
	}, platformapi.WireApp))
	if err != nil {
		t.Fatalf("app.New with platformapi.WireApp: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/client/version-policy?platform=web", nil)
	a.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("WireApp public version-policy status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}

	// Non-API role leaves Server nil.
	workerApp, err := app.New(context.Background(), app.Config{
		Role:        app.RoleWorker,
		ServiceName: "hugo-cloud-worker",
		Env:         "local",
	}, app.WithRegistrations(platformapi.WireApp))
	if err != nil {
		t.Fatalf("app.New worker: %v", err)
	}
	t.Cleanup(func() { _ = workerApp.Close(context.Background()) })
	if workerApp.Server != nil {
		t.Fatal("expected WireApp to leave workerApp.Server nil")
	}
}

// =============================================================================
// CR-009: Anonymous GET /api/v1/client/version-policy + operator PUT + directory.
// =============================================================================

func TestAC_CR009_ClientVersionPolicyAndDirectory(t *testing.T) {
	env := setupPlatformTestEnv(t)

	// Anonymous GET returns 200 with Cache-Control: no-store.
	req, rec := env.do(http.MethodGet, "/api/v1/client/version-policy?platform=web", "", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("anonymous GET version-policy status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	env.assertOpenAPIResponse(req, rec)

	// Unconfigured platform returns 404.
	_, rec404 := env.do(http.MethodGet, "/api/v1/client/version-policy?platform=android", "", nil, nil)
	if rec404.Code != http.StatusNotFound {
		t.Fatalf("unconfigured platform status = %d, want 404", rec404.Code)
	}

	// Non-operator PUT returns 403.
	_, rec403 := env.do(http.MethodPut, "/api/v1/admin/client-version-policies/web", "owner@acme.test", nil, map[string]any{
		"min_supported_version": "0.2.0",
		"recommended_version":   "0.2.1",
		"force_update":          true,
		"update_url":            "https://hugo.localtest.me/update/web",
	})
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("non-operator PUT version-policy status = %d, want 403", rec403.Code)
	}

	// Platform operator PUT persists and anonymous GET immediately serves updated min_supported_version.
	_, recPut := env.do(http.MethodPut, "/api/v1/admin/client-version-policies/web", "operator@hugo.test", nil, map[string]any{
		"min_supported_version": "0.2.0",
		"recommended_version":   "0.2.1",
		"force_update":          true,
		"update_url":            "https://hugo.localtest.me/update/web",
		"message":               "Mandatory upgrade to 0.2.0",
	})
	if recPut.Code != http.StatusOK {
		t.Fatalf("operator PUT version-policy status = %d, want 200 (body=%s)", recPut.Code, recPut.Body.String())
	}

	_, recAfter := env.do(http.MethodGet, "/api/v1/client/version-policy?platform=web", "", nil, nil)
	if recAfter.Code != http.StatusOK {
		t.Fatalf("anonymous GET after PUT status = %d, want 200", recAfter.Code)
	}
	var pol gen.ClientVersionPolicy
	if err := json.Unmarshal(recAfter.Body.Bytes(), &pol); err != nil {
		t.Fatalf("decode ClientVersionPolicy: %v", err)
	}
	if pol.MinSupportedVersion != "0.2.0" || !pol.ForceUpdate {
		t.Fatalf("expected updated min_supported_version=0.2.0 force_update=true, got %+v", pol)
	}

	// Signed known connector directory entry: operator allowed, non-operator denied.
	_, recDir403 := env.do(http.MethodPut, "/api/v1/admin/integrations/directory/dir-slack", "owner@acme.test", nil, map[string]any{
		"domain_pattern": "slack.com",
		"vendor_name":    "Slack",
		"connector_kind": "top20",
		"endpoint_url":   "https://mcp.slack.com/mcp",
		"transport":      "streamable_http",
		"auth_method":    "oauth21",
		"trust_tier":     "verified_first_party",
		"capabilities":   []string{"messages.read"},
		"signature":      "ed25519:slack-sig",
	})
	if recDir403.Code != http.StatusForbidden {
		t.Fatalf("non-operator PUT directory status = %d, want 403", recDir403.Code)
	}

	_, recDir200 := env.do(http.MethodPut, "/api/v1/admin/integrations/directory/dir-slack", "operator@hugo.test", nil, map[string]any{
		"domain_pattern": "SLACK.COM.",
		"vendor_name":    "Slack",
		"connector_kind": "top20",
		"endpoint_url":   "https://mcp.slack.com/mcp",
		"transport":      "streamable_http",
		"auth_method":    "oauth21",
		"trust_tier":     "verified_first_party",
		"capabilities":   []string{"messages.read", "messages.send"},
		"signature":      "ed25519:slack-sig",
	})
	if recDir200.Code != http.StatusOK {
		t.Fatalf("operator PUT directory status = %d, want 200 (body=%s)", recDir200.Code, recDir200.Body.String())
	}
	var dirResp gen.KnownDirectoryEntry
	if err := json.Unmarshal(recDir200.Body.Bytes(), &dirResp); err != nil {
		t.Fatalf("decode KnownDirectoryEntry: %v", err)
	}
	if dirResp.DomainPattern != "slack.com" || len(dirResp.Capabilities) != 2 {
		t.Fatalf("unexpected normalized directory entry: %+v", dirResp)
	}
}

// =============================================================================
// CR-012: Versioned PUT /api/v1/operator/price-list preserves historical usage_ledger costs.
// =============================================================================

func TestAC_CR012_VersionedPriceListPreservesHistoricalUsageLedger(t *testing.T) {
	env := setupPlatformTestEnv(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	t1 := env.clock.Now().UTC()
	t2 := t1.Add(2 * time.Hour)

	// 1. Seed initial rate-card window v1 via operator PUT.
	_, recV1 := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
		"model":                       "anthropic/claude-sonnet-4-6",
		"sku_kind":                    "llm",
		"provider":                    "anthropic",
		"upstream_model":              "claude-sonnet-4-6",
		"unit_kind":                   "token",
		"input_per_mtok_micros":       3000000,
		"output_per_mtok_micros":      15000000,
		"cache_read_per_mtok_micros":  300000,
		"cache_write_per_mtok_micros": 3750000,
		"reasoning_per_mtok_micros":   15000000,
		"markup_bps":                  1000,
		"rate_card_version":           "v1",
		"effective_from":              t1.Format(time.RFC3339),
		"enabled":                     true,
	})
	if recV1.Code != http.StatusOK {
		t.Fatalf("putPriceListEntry v1 status = %d, want 200 (body=%s)", recV1.Code, recV1.Body.String())
	}

	// 2. Record a historical hugo_cloud usage_ledger row priced under v1.
	env.meter.SetBalance(acmeAccountID, 100_000_000, 0)
	histRow, err := env.meter.Record(ctx, ports.UsageRecord{
		IdempotencyKey: "hist-run-v1",
		At:             t1.Add(15 * time.Minute),
		Kind:           ports.UsageKindLLM,
		CallKind:       ports.CallKindTurn,
		HostedBy:       ports.HostedByHugoCloud,
		Provider:       "anthropic",
		Model:          "anthropic/claude-sonnet-4-6",
		UnitKind:       ports.UsageUnitToken,
		RunID:          "01J000000000000000000RUN01",
		Tokens: ports.TokenCounts{
			UncachedInputTokens: 1_000_000,
			OutputTokens:        100_000,
		},
		Outcome: ports.UsageOutcomeOK,
	})
	if err != nil {
		t.Fatalf("meter.Record v1: %v", err)
	}
	if histRow.BilledCostMicros <= 0 || histRow.RateCardVersion != "v1" {
		t.Fatalf("unexpected v1 ledger row: billed=%d version=%q", histRow.BilledCostMicros, histRow.RateCardVersion)
	}
	origBilled := histRow.BilledCostMicros
	origProvider := histRow.ProviderCostMicros

	// 3. Non-operator receives 403.
	_, rec403 := env.do(http.MethodPut, "/api/v1/operator/price-list", "owner@acme.test", nil, map[string]any{
		"model":                 "anthropic/claude-sonnet-4-6",
		"input_per_mtok_micros": 9000000,
	})
	if rec403.Code != http.StatusForbidden {
		t.Fatalf("non-operator PUT price-list status = %d, want 403", rec403.Code)
	}

	// 4. Operator rejects backdated effective_from <= prior.EffectiveFrom with 422 pointer /effective_from.
	_, recBackdated := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
		"model":                 "anthropic/claude-sonnet-4-6",
		"input_per_mtok_micros": 6000000,
		"effective_from":        t1.Format(time.RFC3339),
	})
	if recBackdated.Code != http.StatusUnprocessableEntity {
		t.Fatalf("backdated effective_from status = %d, want 422", recBackdated.Code)
	}

	// 5. Operator publishes v2 effective at t2 (doubling input & output rates).
	reqV2, recV2 := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
		"model":                       "anthropic/claude-sonnet-4-6",
		"sku_kind":                    "llm",
		"provider":                    "anthropic",
		"upstream_model":              "claude-sonnet-4-6",
		"unit_kind":                   "token",
		"input_per_mtok_micros":       6000000,
		"output_per_mtok_micros":      30000000,
		"cache_read_per_mtok_micros":  600000,
		"cache_write_per_mtok_micros": 7500000,
		"reasoning_per_mtok_micros":   30000000,
		"markup_bps":                  1000,
		"effective_from":              t2.Format(time.RFC3339),
		"enabled":                     true,
	})
	if recV2.Code != http.StatusOK {
		t.Fatalf("putPriceListEntry v2 status = %d, want 200 (body=%s)", recV2.Code, recV2.Body.String())
	}
	env.assertOpenAPIResponse(reqV2, recV2)

	var v2Resp gen.PriceListEntry
	if err := json.Unmarshal(recV2.Body.Bytes(), &v2Resp); err != nil {
		t.Fatalf("decode PriceListEntry v2: %v", err)
	}
	if v2Resp.RateCardVersion != "v2" {
		t.Fatalf("expected auto-bumped rate_card_version=v2, got %q", v2Resp.RateCardVersion)
	}
	if v2Resp.PreviousRateCardVersion == nil || *v2Resp.PreviousRateCardVersion != "v1" {
		t.Fatalf("expected previous_rate_card_version=v1, got %v", v2Resp.PreviousRateCardVersion)
	}
	if v2Resp.PreviousEffectiveTo == nil || !v2Resp.PreviousEffectiveTo.Equal(t2) {
		t.Fatalf("expected previous_effective_to=%s, got %v", t2, v2Resp.PreviousEffectiveTo)
	}
	if v2Resp.ArchivedModelKey == nil || *v2Resp.ArchivedModelKey != "anthropic/claude-sonnet-4-6@v1" {
		t.Fatalf("expected archived_model_key=anthropic/claude-sonnet-4-6@v1, got %v", v2Resp.ArchivedModelKey)
	}

	// Verify closed historical rate card window is preserved and active strictly on [t1, t2).
	archivedEntry, err := env.meter.LookupPrice(ctx, *v2Resp.ArchivedModelKey, t1.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("archived v1 window not active at t1+30m: %v", err)
	}
	if archivedEntry.EffectiveTo == nil || !archivedEntry.EffectiveTo.Equal(t2) {
		t.Fatalf("archived v1 EffectiveTo = %v, want %s", archivedEntry.EffectiveTo, t2)
	}
	if _, err := env.meter.LookupPrice(ctx, *v2Resp.ArchivedModelKey, t2); !errors.Is(err, ports.ErrPriceNotFound) {
		t.Fatalf("archived v1 window should not be active at t2, err=%v", err)
	}

	// Verify active model resolves v2 at t2+.
	activeEntry, err := env.meter.LookupPrice(ctx, "anthropic/claude-sonnet-4-6", t2.Add(time.Minute))
	if err != nil {
		t.Fatalf("LookupPrice v2 at t2+1m: %v", err)
	}
	if activeEntry.RateCardVersion != "v2" || activeEntry.InputPerMTokMicros != 6000000 {
		t.Fatalf("unexpected active v2 entry: %+v", activeEntry)
	}

	// Verify historical usage_ledger row recorded under v1 was NEVER altered.
	receipt, err := env.meter.RunReceipt(ctx, "01J000000000000000000RUN01")
	if err != nil {
		t.Fatalf("RunReceipt: %v", err)
	}
	if receipt.TotalBilledMicros != origBilled || receipt.CloudBilled.ProviderCostMicros != origProvider {
		t.Fatalf("historical usage_ledger costs mutated! got billed=%d provider=%d, want billed=%d provider=%d",
			receipt.TotalBilledMicros, receipt.CloudBilled.ProviderCostMicros, origBilled, origProvider)
	}
	if len(receipt.Items) != 1 || receipt.Items[0].RateCardVersion != "v1" {
		t.Fatalf("historical usage_ledger rate_card_version mutated: %+v", receipt.Items)
	}

	// Verify audit_events captured both price_list updates cleanly.
	auditPage, err := env.approvalsStore.AuditEvents().List(ctx, ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("audit list: %v", err)
	}
	priceAudits := 0
	for _, ev := range auditPage.Items {
		if ev.Action == "platform.price_list.put" {
			priceAudits++
		}
	}
	if priceAudits != 2 {
		t.Fatalf("expected 2 platform.price_list.put audit rows, got %d", priceAudits)
	}
}
