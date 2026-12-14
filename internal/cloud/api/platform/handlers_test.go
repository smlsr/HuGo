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
	"github.com/hugo-ai/hugo/internal/billing/meter"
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
		Enforcer:        enf,
		Prober:          prober,
		Plans:           plansRepo,
		VersionPolicies: vpStore,
		Directory:       dirRepo,
		Prices:          mm,
		Auditor:         appStore.AuditChain(),
		Commands:        cmds,
		Forwarder:       fwd,
		PlanAccountCounts: func(ctx context.Context) (map[string]int, error) {
			var rows []struct {
				PlanID string `gorm:"column:plan_id"`
				Count  int    `gorm:"column:cnt"`
			}
			if err := store.DB().WithContext(ctx).Table("accounts").Select("plan_id, COUNT(*) AS cnt").Group("plan_id").Scan(&rows).Error; err != nil {
				return nil, err
			}
			counts := make(map[string]int, len(rows))
			for _, row := range rows {
				counts[row.PlanID] = row.Count
			}
			return counts, nil
		},
		Clock:  clk,
		Logger: logger,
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

	// 4. Writes targeting a device persist to cloud PostgreSQL, return the typed
	//    OpenAPI 200 schema (never an undocumented 202 map), and enqueue
	//    cloud-to-bot sync commands into ports.Commands for bot appliers.
	env.forwarder.offline = true
	reqQPlan, recQPlan := env.do(http.MethodPut, "/api/v1/admin/plans/bot-plan", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"},
		map[string]any{"name": "Bot Plan", "entitlements": map[string]any{"max_bots": 3}})
	if recQPlan.Code != http.StatusOK {
		t.Fatalf("device-targeted putPlan status = %d, want 200 (body=%s)", recQPlan.Code, recQPlan.Body.String())
	}
	env.assertOpenAPIResponse(reqQPlan, recQPlan)
	if storedPlan, err := env.plans.Get(ctx, "bot-plan"); err != nil || storedPlan.Name != "Bot Plan" {
		t.Fatalf("expected bot-plan persisted to cloud store, got plan=%+v err=%v", storedPlan, err)
	}

	reqQVP, recQVP := env.do(http.MethodPut, "/api/v1/admin/client-version-policies/hugod", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"},
		map[string]any{
			"min_supported_version": "0.1.2",
			"recommended_version":   "0.1.3",
			"force_update":          true,
			"update_url":            "https://hugo.localtest.me/update/hugod",
		})
	if recQVP.Code != http.StatusOK {
		t.Fatalf("device-targeted putClientVersionPolicy status = %d, want 200 (body=%s)", recQVP.Code, recQVP.Body.String())
	}
	env.assertOpenAPIResponse(reqQVP, recQVP)

	reqQDir, recQDir := env.do(http.MethodPut, "/api/v1/admin/integrations/directory/dir-linear", "operator@hugo.test",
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
	if recQDir.Code != http.StatusOK {
		t.Fatalf("device-targeted putKnownDirectoryEntry status = %d, want 200 (body=%s)", recQDir.Code, recQDir.Body.String())
	}
	env.assertOpenAPIResponse(reqQDir, recQDir)

	reqQPrice, recQPrice := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test",
		map[string]string{platformapi.HeaderTargetDevice: "dev-atlas-1"},
		map[string]any{
			"model":                 "openai/gpt-5-mini",
			"input_per_mtok_micros": 250000,
			"rate_card_version":     "v1",
		})
	if recQPrice.Code != http.StatusOK {
		t.Fatalf("device-targeted putPriceListEntry status = %d, want 200 (body=%s)", recQPrice.Code, recQPrice.Body.String())
	}
	env.assertOpenAPIResponse(reqQPrice, recQPrice)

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

	// Local hugod HTTP router enforces Casbin fail-closed on protected routes
	// while keeping GET /api/v1/client/version-policy public.
	localRouter := chi.NewRouter()
	localHandler := platformapi.NewLocalHandler(platformapi.Config{
		Enforcer:        env.enforcer,
		Prober:          env.prober,
		Plans:           localPlans,
		VersionPolicies: localVP,
		Directory:       localDir,
		Prices:          localMeter,
		Auditor:         env.auditChain,
		Clock:           env.clock,
		Logger:          env.logger,
	})
	platformapi.MountLocalRoutes(localRouter, localHandler)

	// Unauthenticated call to local protected route fails closed with 401.
	anonReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/admin/plans", nil)
	anonRec := httptest.NewRecorder()
	localRouter.ServeHTTP(anonRec, anonReq)
	if anonRec.Code != http.StatusUnauthorized {
		t.Fatalf("local hugod unauthenticated listPlans status=%d, want 401 (body=%s)", anonRec.Code, anonRec.Body.String())
	}

	// Non-operator principal on local protected route fails closed with 403.
	ownerLocalReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/admin/plans", nil)
	ownerLocalReq = ownerLocalReq.WithContext(enforcer.WithPrincipal(ownerLocalReq.Context(), enforcer.Principal{
		Subject:     enforcer.SubjectForUser(acmeOwnerID),
		UserID:      acmeOwnerID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}))
	ownerLocalRec := httptest.NewRecorder()
	localRouter.ServeHTTP(ownerLocalRec, ownerLocalReq)
	if ownerLocalRec.Code != http.StatusForbidden {
		t.Fatalf("local hugod owner listPlans status=%d, want 403 (body=%s)", ownerLocalRec.Code, ownerLocalRec.Body.String())
	}

	// Authorized platform operator succeeds against local bot stores.
	opLocalReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/admin/plans", nil)
	opLocalReq = opLocalReq.WithContext(enforcer.WithPrincipal(opLocalReq.Context(), enforcer.Principal{
		Subject:     enforcer.SubjectForUser(operatorUserID),
		UserID:      operatorUserID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}))
	opLocalRec := httptest.NewRecorder()
	localRouter.ServeHTTP(opLocalRec, opLocalReq)
	if opLocalRec.Code != http.StatusOK || !strings.Contains(opLocalRec.Body.String(), `"bot-plan"`) {
		t.Fatalf("local hugod operator listPlans status=%d body=%s", opLocalRec.Code, opLocalRec.Body.String())
	}

	// Public version-policy route remains accessible without authentication.
	localVPReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/client/version-policy?platform=hugod", nil)
	localVPRec := httptest.NewRecorder()
	localRouter.ServeHTTP(localVPRec, localVPReq)
	if localVPRec.Code != http.StatusOK || !strings.Contains(localVPRec.Body.String(), `"0.1.2"`) {
		t.Fatalf("local hugod getClientVersionPolicy status=%d body=%s", localVPRec.Code, localVPRec.Body.String())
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

	// 5. Operator schedules future v2 effective at t2 (> now): live SKU lookup
	//    MUST stay active on v1 until t2 arrives, while staged model@v2 is
	//    disabled so ListPrices does not expose it as an active SKU.
	reqSched, recSched := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
		"model":                       "anthropic/claude-sonnet-4-6",
		"sku_kind":                    "llm",
		"provider":                    "anthropic",
		"upstream_model":              "claude-sonnet-4-6",
		"unit_kind":                   "token",
		"input_per_mtok_micros":       4500000,
		"output_per_mtok_micros":      22000000,
		"cache_read_per_mtok_micros":  450000,
		"cache_write_per_mtok_micros": 5000000,
		"reasoning_per_mtok_micros":   22000000,
		"markup_bps":                  1000,
		"effective_from":              t2.Format(time.RFC3339),
		"enabled":                     true,
	})
	if recSched.Code != http.StatusOK {
		t.Fatalf("future-scheduled putPriceListEntry v2 status = %d, want 200 (body=%s)", recSched.Code, recSched.Body.String())
	}
	env.assertOpenAPIResponse(reqSched, recSched)

	var schedResp gen.PriceListEntry
	if err := json.Unmarshal(recSched.Body.Bytes(), &schedResp); err != nil {
		t.Fatalf("decode PriceListEntry scheduled v2: %v", err)
	}
	if schedResp.RateCardVersion != "v2" {
		t.Fatalf("expected auto-bumped rate_card_version=v2, got %q", schedResp.RateCardVersion)
	}
	if schedResp.PreviousEffectiveTo == nil || !schedResp.PreviousEffectiveTo.Equal(t2) {
		t.Fatalf("expected previous_effective_to=%s, got %v", t2, schedResp.PreviousEffectiveTo)
	}
	if schedResp.ArchivedModelKey != nil {
		t.Fatalf("future-scheduled update must not report archived_model_key when prior remains active, got %q", *schedResp.ArchivedModelKey)
	}

	// Live lookup at t1+30m (< t2) MUST still match active canonical v1, and
	// canonical v1's EffectiveTo MUST remain nil while v2 is only staged so
	// direct LookupPrice calls never hit ErrPriceNotFound once now >= t2.
	liveV1, err := env.meter.LookupPrice(ctx, "anthropic/claude-sonnet-4-6", t1.Add(30*time.Minute))
	if err != nil {
		t.Fatalf("live LookupPrice broke after scheduling future window: %v", err)
	}
	if liveV1.RateCardVersion != "v1" || liveV1.InputPerMTokMicros != 3000000 {
		t.Fatalf("expected live canonical window to remain v1, got %+v", liveV1)
	}
	if liveV1.EffectiveTo != nil {
		t.Fatalf("expected live canonical v1 EffectiveTo=<nil> while v2 is staged, got %v", liveV1.EffectiveTo)
	}

	// 6. Advance clock past t2 (t2+10m):
	//    - Even BEFORE explicit promotion runs, raw LookupPrice MUST NOT fail
	//      with ErrPriceNotFound.
	//    - Calling PromoteDuePrices archives v1 with EffectiveTo=t2 (Enabled=false)
	//      and promotes v2 onto the canonical SKU key.
	env.clock.Advance(2*time.Hour + 10*time.Minute)
	if _, err := env.meter.LookupPrice(ctx, "anthropic/claude-sonnet-4-6", t2.Add(10*time.Minute)); err != nil {
		t.Fatalf("LookupPrice after wall clock crossed effective_from returned error: %v", err)
	}
	promotedCount, err := env.handler.PromoteDuePrices(ctx)
	if err != nil {
		t.Fatalf("PromoteDuePrices: %v", err)
	}
	if promotedCount != 1 {
		t.Fatalf("PromoteDuePrices promoted = %d, want 1", promotedCount)
	}
	liveV2, err := env.meter.LookupPrice(ctx, "anthropic/claude-sonnet-4-6", t2.Add(10*time.Minute))
	if err != nil {
		t.Fatalf("LookupPrice after promotion: %v", err)
	}
	if liveV2.RateCardVersion != "v2" || liveV2.InputPerMTokMicros != 4500000 {
		t.Fatalf("expected promoted canonical window v2, got %+v", liveV2)
	}

	// 7. Advance clock to t3 (t2+30m) and activate v3 immediately (effective_from <= now):
	//    v2 is archived to model@v2 with Enabled=false, v1 stays archived at
	//    model@v1 with EffectiveTo=t2, v3 auto-bumps past both v1 and v2, and
	//    canonical SKU resolves v3 immediately.
	t3 := t2.Add(30 * time.Minute)
	env.clock.Advance(20 * time.Minute)
	env.tokens["operator@hugo.test"] = mintTestToken(t, "operator@hugo.test", "acme", env.clock.Now().UTC())

	reqV3, recV3 := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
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
		"effective_from":              t3.Format(time.RFC3339),
		"enabled":                     true,
	})
	if recV3.Code != http.StatusOK {
		t.Fatalf("putPriceListEntry v3 status = %d, want 200 (body=%s)", recV3.Code, recV3.Body.String())
	}
	env.assertOpenAPIResponse(reqV3, recV3)

	var v3Resp gen.PriceListEntry
	if err := json.Unmarshal(recV3.Body.Bytes(), &v3Resp); err != nil {
		t.Fatalf("decode PriceListEntry v3: %v", err)
	}
	if v3Resp.RateCardVersion != "v3" {
		t.Fatalf("expected auto-bumped rate_card_version=v3 (accounting for v1 and v2), got %q", v3Resp.RateCardVersion)
	}
	if v3Resp.PreviousRateCardVersion == nil || *v3Resp.PreviousRateCardVersion != "v2" {
		t.Fatalf("expected previous_rate_card_version=v2, got %v", v3Resp.PreviousRateCardVersion)
	}
	if v3Resp.PreviousEffectiveTo == nil || !v3Resp.PreviousEffectiveTo.Equal(t3) {
		t.Fatalf("expected previous_effective_to=%s, got %v", t3, v3Resp.PreviousEffectiveTo)
	}
	if v3Resp.ArchivedModelKey == nil || *v3Resp.ArchivedModelKey != "anthropic/claude-sonnet-4-6@v2" {
		t.Fatalf("expected archived_model_key=anthropic/claude-sonnet-4-6@v2, got %v", v3Resp.ArchivedModelKey)
	}

	// Verify all archived/staged @version rows are Enabled=false in ListPrices
	// while retaining exact historical effective windows (v1 closed at t2, v2 closed at t3).
	allPrices, err := env.meter.ListPrices(ctx)
	if err != nil {
		t.Fatalf("ListPrices: %v", err)
	}
	foundArchivedV1, foundArchivedV2 := false, false
	for _, p := range allPrices {
		if strings.Contains(p.Model, "@") {
			if p.Enabled {
				t.Fatalf("archived/staged row %q leaked with Enabled=true in ListPrices", p.Model)
			}
			if p.Model == "anthropic/claude-sonnet-4-6@v1" {
				foundArchivedV1 = true
				if p.EffectiveTo == nil || !p.EffectiveTo.Equal(t2) {
					t.Fatalf("archived v1 EffectiveTo = %v, want %s", p.EffectiveTo, t2)
				}
			}
			if p.Model == "anthropic/claude-sonnet-4-6@v2" {
				foundArchivedV2 = true
				if p.EffectiveTo == nil || !p.EffectiveTo.Equal(t3) {
					t.Fatalf("archived v2 EffectiveTo = %v, want %s", p.EffectiveTo, t3)
				}
			}
		}
	}
	if !foundArchivedV1 || !foundArchivedV2 {
		t.Fatalf("expected archived v1 and v2 rows in price catalog (v1=%v, v2=%v)", foundArchivedV1, foundArchivedV2)
	}

	// Verify active model resolves v3 at t3+.
	activeEntry, err := env.meter.LookupPrice(ctx, "anthropic/claude-sonnet-4-6", t3.Add(time.Minute))
	if err != nil {
		t.Fatalf("LookupPrice v3 at t3+1m: %v", err)
	}
	if activeEntry.RateCardVersion != "v3" || activeEntry.InputPerMTokMicros != 6000000 {
		t.Fatalf("unexpected active v3 entry: %+v", activeEntry)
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

	// Verify audit_events captured all 3 price_list updates cleanly.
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
	if priceAudits != 3 {
		t.Fatalf("expected 3 platform.price_list.put audit rows, got %d", priceAudits)
	}
}

// =============================================================================
// Bugbot Round 1 regression tests covering all 7 Go findings.
// =============================================================================

type failingAuditor struct {
	err error
}

func (f failingAuditor) Append(_ context.Context, _ approvals.AuditEvent) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, f.err
}

func TestBugbotRound1_SecurityConcurrencyAuditURLAndIdempotency(t *testing.T) {
	t.Run("defect1_handler_and_mount_local_routes_fail_closed_without_enforcer_or_principal", func(t *testing.T) {
		env := setupPlatformTestEnv(t)

		// Handler constructed without Enforcer MUST fail closed (503) even when
		// a valid principal is attached to context.
		noEnfHandler := platformapi.NewHandler(platformapi.Config{
			Prober:          env.prober,
			Plans:           env.plans,
			VersionPolicies: env.versionPolicies,
			Directory:       env.directory,
			Prices:          env.meter,
			Auditor:         env.auditChain,
			Clock:           env.clock,
		})
		r := chi.NewRouter()
		platformapi.MountLocalRoutes(r, noEnfHandler)

		req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/admin/plans", nil)
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(operatorUserID),
			UserID:      operatorUserID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil enforcer protected route status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
		}

		// Cross-tenant request on MountLocalRoutes fails closed with 404.
		withEnfRouter := chi.NewRouter()
		platformapi.MountLocalRoutes(withEnfRouter, env.handler)
		crossReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/admin/fleet", nil)
		crossReq.Header.Set(enforcer.HeaderTargetAccount, "acme")
		crossReq = crossReq.WithContext(enforcer.WithPrincipal(crossReq.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(globexOwnerID),
			UserID:      globexOwnerID,
			AccountID:   globexAccountID,
			AccountSlug: "globex",
		}))
		crossRec := httptest.NewRecorder()
		withEnfRouter.ServeHTTP(crossRec, crossReq)
		if crossRec.Code != http.StatusNotFound {
			t.Fatalf("local cross-tenant status = %d, want 404 (body=%s)", crossRec.Code, crossRec.Body.String())
		}

		// Protected mutation without principal fails closed with 401 and never writes "system".
		putReq := httptest.NewRequest(http.MethodPut, "http://127.0.0.1/api/v1/admin/plans/unauth-plan",
			strings.NewReader(`{"name":"Bad","entitlements":{}}`))
		putReq.Header.Set("Content-Type", "application/json")
		putRec := httptest.NewRecorder()
		withEnfRouter.ServeHTTP(putRec, putReq)
		if putRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated PUT on local route status = %d, want 401", putRec.Code)
		}
		if _, err := env.plans.Get(context.Background(), "unauth-plan"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("unauthenticated PUT mutated plan store: err=%v", err)
		}
	})

	t.Run("defect2_public_version_policy_never_forwards_x_hugo_device", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		env.forwarder.offline = false
		env.forwarder.called = 0

		// Valid platform with X-Hugo-Device MUST serve from cloud store and never call forwarder.
		req, rec := env.do(http.MethodGet, "/api/v1/client/version-policy?platform=web", "",
			map[string]string{platformapi.HeaderTargetDevice: "dev-untrusted"}, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("public version-policy with X-Hugo-Device status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		env.assertOpenAPIResponse(req, rec)
		if env.forwarder.called != 0 {
			t.Fatalf("public GetClientVersionPolicy invoked forwarder %d times, want 0", env.forwarder.called)
		}

		// Invalid platform with X-Hugo-Device MUST still validate platform and return 422.
		_, recBad := env.do(http.MethodGet, "/api/v1/client/version-policy?platform=bogus", "",
			map[string]string{platformapi.HeaderTargetDevice: "dev-untrusted"}, nil)
		if recBad.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid platform with X-Hugo-Device status = %d, want 422", recBad.Code)
		}
		if env.forwarder.called != 0 {
			t.Fatalf("invalid public GetClientVersionPolicy invoked forwarder %d times, want 0", env.forwarder.called)
		}
	})

	t.Run("defect3_concurrent_price_updates_serialize_and_preserve_all_history", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		ctx := context.Background()

		// Seed initial v1 window.
		_, recInit := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
			"model":                 "openai/gpt-5-concurrent",
			"input_per_mtok_micros": 1000000,
			"rate_card_version":     "v1",
		})
		if recInit.Code != http.StatusOK {
			t.Fatalf("seed concurrent model status = %d, want 200 (body=%s)", recInit.Code, recInit.Body.String())
		}

		const workers = 12
		var wg sync.WaitGroup
		versionsCh := make(chan string, workers)
		errsCh := make(chan error, workers)

		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_, rec := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
					"model":                 "openai/gpt-5-concurrent",
					"input_per_mtok_micros": int64(2000000 + idx*1000),
				})
				if rec.Code != http.StatusOK {
					errsCh <- errors.New(rec.Body.String())
					return
				}
				var out gen.PriceListEntry
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					errsCh <- err
					return
				}
				versionsCh <- out.RateCardVersion
			}(i)
		}
		wg.Wait()
		close(versionsCh)
		close(errsCh)

		for err := range errsCh {
			t.Fatalf("concurrent price update failed: %v", err)
		}

		seen := make(map[string]bool)
		for v := range versionsCh {
			if seen[v] {
				t.Fatalf("duplicate rate_card_version %q generated under concurrency", v)
			}
			seen[v] = true
		}
		if len(seen) != workers {
			t.Fatalf("expected %d unique versions, got %d", workers, len(seen))
		}

		all, err := env.meter.ListPrices(ctx)
		if err != nil {
			t.Fatalf("ListPrices: %v", err)
		}
		canonicalCount := 0
		archivedCount := 0
		for _, p := range all {
			if p.Model == "openai/gpt-5-concurrent" {
				canonicalCount++
			} else if strings.HasPrefix(p.Model, "openai/gpt-5-concurrent@") {
				archivedCount++
				if p.Enabled {
					t.Fatalf("archived row %q must have Enabled=false", p.Model)
				}
			}
		}
		if canonicalCount != 1 || archivedCount != workers {
			t.Fatalf("expected 1 canonical and %d archived rows, got canonical=%d archived=%d", workers, canonicalCount, archivedCount)
		}
	})

	t.Run("defect5_idempotency_scopes_by_device_and_principal", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		body := map[string]any{"name": "Idem Plan", "entitlements": map[string]any{"max_bots": 4}}

		_, rec1 := env.do(http.MethodPut, "/api/v1/admin/plans/idem-dev", "operator@hugo.test", map[string]string{
			httpx.HeaderIdempotencyKey:     "idem-device-key",
			platformapi.HeaderTargetDevice: "dev-a",
		}, body)
		if rec1.Code != http.StatusOK {
			t.Fatalf("first device-scoped PUT status = %d, want 200", rec1.Code)
		}

		// Exact replay with same device returns 200.
		_, recReplay := env.do(http.MethodPut, "/api/v1/admin/plans/idem-dev", "operator@hugo.test", map[string]string{
			httpx.HeaderIdempotencyKey:     "idem-device-key",
			platformapi.HeaderTargetDevice: "dev-a",
		}, body)
		if recReplay.Code != http.StatusOK {
			t.Fatalf("replay device-scoped PUT status = %d, want 200", recReplay.Code)
		}

		// Reusing same Idempotency-Key with a DIFFERENT X-Hugo-Device returns 409.
		_, recConflict := env.do(http.MethodPut, "/api/v1/admin/plans/idem-dev", "operator@hugo.test", map[string]string{
			httpx.HeaderIdempotencyKey:     "idem-device-key",
			platformapi.HeaderTargetDevice: "dev-b",
		}, body)
		if recConflict.Code != http.StatusConflict {
			t.Fatalf("different X-Hugo-Device with same Idempotency-Key status = %d, want 409 (body=%s)", recConflict.Code, recConflict.Body.String())
		}

		// Caller-supplied query param cannot spoof X-Hugo-Device scoping.
		_, recSpoof := env.do(http.MethodPut, "/api/v1/admin/plans/idem-dev?_hugo_platform_device=dev-a", "operator@hugo.test", map[string]string{
			httpx.HeaderIdempotencyKey: "idem-device-key",
		}, body)
		if recSpoof.Code != http.StatusConflict {
			t.Fatalf("query param spoofing X-Hugo-Device status = %d, want 409", recSpoof.Code)
		}

		// Different principal in the same account using the same raw Idempotency-Key
		// is isolated (neither replays nor conflicts with operator@hugo.test's entry).
		const secondOperatorID = "01J000000000000000000098"
		if _, err := env.enforcer.AddGroupingPolicy(context.Background(), enforcer.SubjectForUser(secondOperatorID), "role:operator", enforcer.PlatformDomain); err != nil {
			t.Fatalf("AddGroupingPolicy second operator: %v", err)
		}
		if _, err := env.enforcer.AddGroupingPolicy(context.Background(), enforcer.SubjectForUser(secondOperatorID), "role:operator", enforcer.DomainForAccount(acmeAccountID)); err != nil {
			t.Fatalf("AddGroupingPolicy second operator acme: %v", err)
		}
		secondOpReq := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me/api/v1/admin/plans/idem-dev-other", bytes.NewReader([]byte(`{"name":"Other Op Plan","entitlements":{"max_bots":9}}`)))
		secondOpReq.Header.Set("Content-Type", "application/json")
		secondOpReq.Header.Set(httpx.HeaderIdempotencyKey, "idem-device-key")
		secondOpRec := httptest.NewRecorder()
		localR := chi.NewRouter()
		platformapi.MountLocalRoutes(localR, env.handler)
		p2 := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(secondOperatorID),
			UserID:      secondOperatorID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}
		localR.ServeHTTP(secondOpRec, secondOpReq.WithContext(enforcer.WithPrincipal(secondOpReq.Context(), p2)))
		if secondOpRec.Code != http.StatusOK {
			t.Fatalf("distinct principal same Idempotency-Key status = %d, want 200 (body=%s)", secondOpRec.Code, secondOpRec.Body.String())
		}
	})

	t.Run("defect6_version_policy_url_validation_rejects_http_userinfo_and_oversized", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		tooLongURL := "https://hugo.localtest.me/" + strings.Repeat("a", 2050)

		badCases := []struct {
			name        string
			updateURL   string
			notesURL    string
			wantPointer string
		}{
			{
				name:        "plaintext non-loopback http update_url",
				updateURL:   "http://example.com/update",
				wantPointer: "/update_url",
			},
			{
				name:        "plaintext loopback http update_url rejected by default",
				updateURL:   "http://127.0.0.1:8080/update",
				wantPointer: "/update_url",
			},
			{
				name:        "embedded credentials in update_url",
				updateURL:   "https://user:secret@hugo.localtest.me/update",
				wantPointer: "/update_url",
			},
			{
				name:        "oversized update_url",
				updateURL:   tooLongURL,
				wantPointer: "/update_url",
			},
			{
				name:        "plaintext non-loopback http release_notes_url",
				updateURL:   "https://hugo.localtest.me/update",
				notesURL:    "http://example.com/notes",
				wantPointer: "/release_notes_url",
			},
			{
				name:        "embedded credentials in release_notes_url",
				updateURL:   "https://hugo.localtest.me/update",
				notesURL:    "https://admin:pw@hugo.localtest.me/notes",
				wantPointer: "/release_notes_url",
			},
			{
				name:        "oversized release_notes_url",
				updateURL:   "https://hugo.localtest.me/update",
				notesURL:    tooLongURL,
				wantPointer: "/release_notes_url",
			},
		}

		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				payload := map[string]any{
					"min_supported_version": "0.1.0",
					"recommended_version":   "0.2.0",
					"update_url":            tc.updateURL,
				}
				if tc.notesURL != "" {
					payload["release_notes_url"] = tc.notesURL
				}
				_, rec := env.do(http.MethodPut, "/api/v1/admin/client-version-policies/web", "operator@hugo.test", nil, payload)
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("status = %d, want 422 (body=%s)", rec.Code, rec.Body.String())
				}
				var prob gen.Problem
				_ = json.Unmarshal(rec.Body.Bytes(), &prob)
				if prob.Pointer == nil || *prob.Pointer != tc.wantPointer {
					t.Fatalf("pointer = %v, want %q", prob.Pointer, tc.wantPointer)
				}
			})
		}

		// Local loopback HTTP URL is allowed only when AllowLoopbackHTTP is explicitly enabled.
		devHandler := platformapi.NewHandler(platformapi.Config{
			Enforcer:          env.enforcer,
			Prober:            env.prober,
			Plans:             env.plans,
			VersionPolicies:   env.versionPolicies,
			Directory:         env.directory,
			Prices:            env.meter,
			Auditor:           env.auditChain,
			AllowLoopbackHTTP: true,
			Clock:             env.clock,
			Logger:            env.logger,
		})
		devRouter := chi.NewRouter()
		platformapi.MountLocalRoutes(devRouter, devHandler)
		rawLoopback, _ := json.Marshal(map[string]any{
			"min_supported_version": "0.1.0",
			"recommended_version":   "0.2.0",
			"update_url":            "http://127.0.0.1:8080/update",
		})
		reqLoopback := httptest.NewRequest(http.MethodPut, "http://127.0.0.1/api/v1/admin/client-version-policies/web", bytes.NewReader(rawLoopback))
		reqLoopback.Header.Set("Content-Type", "application/json")
		reqLoopback = reqLoopback.WithContext(enforcer.WithPrincipal(reqLoopback.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(operatorUserID),
			UserID:      operatorUserID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}))
		recLoopback := httptest.NewRecorder()
		devRouter.ServeHTTP(recLoopback, reqLoopback)
		if recLoopback.Code != http.StatusOK {
			t.Fatalf("loopback dev update_url status = %d, want 200 (body=%s)", recLoopback.Code, recLoopback.Body.String())
		}
	})

	t.Run("defect3_and_7_wireapp_sqlite_atomic_plan_and_price_tx_no_deadlock", func(t *testing.T) {
		ctx := context.Background()
		env := setupPlatformTestEnv(t)

		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			Env:         "local",
		}, app.WithRegistrations(func(a *app.App) {
			a.Enforcer = env.enforcer
			a.Tx = env.store
			a.Repos.Register("core.store", env.store)
			a.Repos.Register(platformapi.RepoKeyFleetProber, env.prober)
			a.Repos.Register(prodcapstore.RepoNameClientVersionPolicies, env.versionPolicies)
			a.Repos.Register(prodcapstore.RepoNameKnownConnectorDirectory, env.directory)
		}, platformapi.WireApp))
		if err != nil {
			t.Fatalf("app.New with WireApp + SQLite core.store: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(ctx) })

		opPrincipal := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(operatorUserID),
			UserID:      operatorUserID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}
		doWired := func(path string, body any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), opPrincipal))
			rec := httptest.NewRecorder()
			a.Router.ServeHTTP(rec, req)
			return rec
		}

		// Prove atomic rollback: before the plans table exists, PutPlan fails and
		// rolls back its transactional audit_events insert too (zero orphaned audits).
		if rec := doWired("/api/v1/admin/plans/rollback-plan", map[string]any{
			"name":         "Rollback Plan",
			"entitlements": map[string]any{"max_bots": 1},
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("WireApp SQLite PutPlan before plans table status = %d, want 500", rec.Code)
		}
		preAudits, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 50})
		if err != nil {
			t.Fatalf("list pre-migration audits: %v", err)
		}
		if len(preAudits.Items) != 0 {
			t.Fatalf("expected 0 audit rows after rolled-back PutPlan tx, got %d", len(preAudits.Items))
		}

		// Create cloud plans and billing price_list tables on the shared SQLite DB.
		if err := env.store.DB().WithContext(ctx).Exec(`
			CREATE TABLE IF NOT EXISTS plans (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				entitlements TEXT NOT NULL
			)
		`).Error; err != nil {
			t.Fatalf("create plans table: %v", err)
		}
		if err := meter.ApplySQLiteSchema(ctx, env.store.DB()); err != nil {
			t.Fatalf("meter.ApplySQLiteSchema: %v", err)
		}

		// Single-connection SQLite atomic PutPlan + AuditChain must succeed without deadlock.
		if rec := doWired("/api/v1/admin/plans/sqlite-tx-plan", map[string]any{
			"name":         "SQLite TX Plan",
			"entitlements": map[string]any{"max_bots": 3},
		}); rec.Code != http.StatusOK {
			t.Fatalf("WireApp SQLite PutPlan status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}

		// Single-connection SQLite atomic PutPriceListEntry (v1 -> v2) + AuditChain must succeed without deadlock.
		for _, inRate := range []int64{1000000, 1500000} {
			if rec := doWired("/api/v1/operator/price-list", map[string]any{
				"model":                 "openai/sqlite-tx-model",
				"input_per_mtok_micros": inRate,
			}); rec.Code != http.StatusOK {
				t.Fatalf("WireApp SQLite PutPriceListEntry rate=%d status = %d, want 200 (body=%s)", inRate, rec.Code, rec.Body.String())
			}
		}

		audits, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 50})
		if err != nil {
			t.Fatalf("list SQLite audits: %v", err)
		}
		foundPlanAudit, priceAudits := false, 0
		for _, ev := range audits.Items {
			if ev.Action == "platform.plan.put" && ev.Target != nil && *ev.Target == "plan:sqlite-tx-plan" {
				foundPlanAudit = true
			}
			if ev.Action == "platform.price_list.put" && ev.Target != nil && strings.HasPrefix(*ev.Target, "price_list:openai/sqlite-tx-model@") {
				priceAudits++
			}
		}
		if !foundPlanAudit || priceAudits != 2 {
			t.Fatalf("expected atomic SQLite audit rows (plan=%v, priceAudits=%d)", foundPlanAudit, priceAudits)
		}
		if err := env.auditChain.Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
			t.Fatalf("auditChain.Verify failed after transactional SQLite writes: %v", err)
		}
	})

	t.Run("defect7_audit_append_failure_fails_closed_without_mutating_stores", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		ctx := context.Background()

		failHandler := platformapi.NewHandler(platformapi.Config{
			Enforcer:        env.enforcer,
			Prober:          env.prober,
			Plans:           env.plans,
			VersionPolicies: env.versionPolicies,
			Directory:       env.directory,
			Prices:          env.meter,
			Auditor:         failingAuditor{err: errors.New("audit disk full")},
			Clock:           env.clock,
			Logger:          env.logger,
		})
		r := chi.NewRouter()
		platformapi.MountLocalRoutes(r, failHandler)

		opPrincipal := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(operatorUserID),
			UserID:      operatorUserID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}
		doOp := func(path string, body any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPut, "http://127.0.0.1"+path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), opPrincipal))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			return rec
		}

		// 1. putPlan fails closed and does NOT insert into plans store.
		if rec := doOp("/api/v1/admin/plans/audit-fail-plan", map[string]any{
			"name": "Fail Plan", "entitlements": map[string]any{},
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("putPlan audit failure status = %d, want 500", rec.Code)
		}
		if _, err := env.plans.Get(ctx, "audit-fail-plan"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("putPlan mutated store despite audit failure: err=%v", err)
		}

		// 2. putClientVersionPolicy fails closed and does NOT insert.
		if rec := doOp("/api/v1/admin/client-version-policies/ios", map[string]any{
			"min_supported_version": "1.0.0",
			"recommended_version":   "1.1.0",
			"update_url":            "https://hugo.localtest.me/update/ios",
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("putClientVersionPolicy audit failure status = %d, want 500", rec.Code)
		}
		if _, err := env.versionPolicies.GetPolicy(ctx, portprodcap.PlatformIOS); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("putClientVersionPolicy mutated store despite audit failure: err=%v", err)
		}

		// 3. putKnownDirectoryEntry fails closed and does NOT insert.
		if rec := doOp("/api/v1/admin/integrations/directory/dir-audit-fail", map[string]any{
			"domain_pattern": "example.com",
			"vendor_name":    "Example",
			"connector_kind": "mcp",
			"endpoint_url":   "https://example.com/mcp",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"read"},
			"signature":      "ed25519:sig",
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("putKnownDirectoryEntry audit failure status = %d, want 500", rec.Code)
		}
		if _, err := env.directory.Get(ctx, "dir-audit-fail"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("putKnownDirectoryEntry mutated store despite audit failure: err=%v", err)
		}

		// 4. putPriceListEntry fails closed and does NOT insert.
		if rec := doOp("/api/v1/operator/price-list", map[string]any{
			"model":                 "openai/audit-fail-sku",
			"input_per_mtok_micros": 1000000,
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("putPriceListEntry audit failure status = %d, want 500", rec.Code)
		}
		if _, err := env.meter.LookupPrice(ctx, "openai/audit-fail-sku", env.clock.Now().UTC()); !errors.Is(err, ports.ErrPriceNotFound) {
			t.Fatalf("putPriceListEntry mutated price catalog despite audit failure: err=%v", err)
		}
	})
}

func TestBugbotRound2_WildcardOperatorPricePromotionSQLiteTxAndDeviceSync(t *testing.T) {
	t.Run("defect1_wildcard_platform_domain_operator_allowed", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		ctx := context.Background()

		// Bind `g, user:op1, role:operator, *` ONLY in wildcard PlatformDomain
		// (`*`), with ZERO per-account `acct:<accountID>` role bindings!
		if _, err := env.enforcer.AddGroupingPolicy(ctx, "user:op1", "role:operator", enforcer.PlatformDomain); err != nil {
			t.Fatalf("AddGroupingPolicy(user:op1, role:operator, *): %v", err)
		}

		h := platformapi.NewHandler(platformapi.Config{
			Enforcer:        env.enforcer,
			Prober:          env.prober,
			Plans:           env.plans,
			VersionPolicies: env.versionPolicies,
			Directory:       env.directory,
			Prices:          env.meter,
			Auditor:         env.auditChain,
			Clock:           env.clock,
			Logger:          env.logger,
		})
		r := chi.NewRouter()
		platformapi.MountLocalRoutes(r, h)

		cases := []struct {
			name      string
			principal enforcer.Principal
			planID    string
			dirID     string
			model     string
		}{
			{
				name: "empty_account_id",
				principal: enforcer.Principal{
					Subject: "user:op1",
					UserID:  "op1",
				},
				planID: "wildcard-op-empty-acct",
				dirID:  "wildcard-dir-empty-acct",
				model:  "openai/wildcard-empty-acct",
			},
			{
				name: "with_account_id_without_tenant_role",
				principal: enforcer.Principal{
					Subject:     "user:op1",
					UserID:      "op1",
					AccountID:   acmeAccountID,
					AccountSlug: "acme",
				},
				planID: "wildcard-op-with-acct",
				dirID:  "wildcard-dir-with-acct",
				model:  "openai/wildcard-with-acct",
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				call := func(method, path string, body any) *httptest.ResponseRecorder {
					var bodyReader io.Reader
					if body != nil {
						raw, _ := json.Marshal(body)
						bodyReader = bytes.NewReader(raw)
					}
					req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bodyReader)
					if body != nil {
						req.Header.Set("Content-Type", "application/json")
					}
					req = req.WithContext(enforcer.WithPrincipal(req.Context(), tc.principal))
					rec := httptest.NewRecorder()
					r.ServeHTTP(rec, req)
					return rec
				}

				if rec := call(http.MethodGet, "/api/v1/admin/fleet", nil); rec.Code != http.StatusOK {
					t.Fatalf("GET fleet status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
				}
				if rec := call(http.MethodGet, "/api/v1/admin/plans", nil); rec.Code != http.StatusOK {
					t.Fatalf("GET plans status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
				}
				if rec := call(http.MethodPut, "/api/v1/admin/plans/"+tc.planID, map[string]any{
					"name":         "Wildcard Op Plan",
					"entitlements": map[string]any{"max_bots": 10},
				}); rec.Code != http.StatusOK {
					t.Fatalf("PUT plan status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
				}
				if rec := call(http.MethodPut, "/api/v1/admin/client-version-policies/macos", map[string]any{
					"min_supported_version": "1.0.0",
					"recommended_version":   "1.2.0",
					"update_url":            "https://hugo.localtest.me/update/macos",
				}); rec.Code != http.StatusOK {
					t.Fatalf("PUT version policy status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
				}
				if rec := call(http.MethodPut, "/api/v1/admin/integrations/directory/"+tc.dirID, map[string]any{
					"domain_pattern": "wildcard.example.com",
					"vendor_name":    "Wildcard Vendor",
					"connector_kind": "mcp",
					"endpoint_url":   "https://wildcard.example.com/mcp",
					"transport":      "streamable_http",
					"auth_method":    "oauth21",
					"trust_tier":     "verified_vendor",
					"capabilities":   []string{"read"},
					"signature":      "ed25519:wildcard-sig",
				}); rec.Code != http.StatusOK {
					t.Fatalf("PUT directory status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
				}
				if rec := call(http.MethodPut, "/api/v1/operator/price-list", map[string]any{
					"model":                 tc.model,
					"input_per_mtok_micros": 2500000,
				}); rec.Code != http.StatusOK {
					t.Fatalf("PUT price-list status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
				}
			})
		}

		// Non-operator without role in * or acct:* must still be denied 403.
		req := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/admin/fleet", nil)
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			Subject: "user:regular-no-role",
			UserID:  "regular-no-role",
		}))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("non-operator GET fleet status = %d, want 403 (body=%s)", rec.Code, rec.Body.String())
		}

		// Audit hash chains for both platform-scoped and tenant-scoped operator mutations verify cleanly.
		if err := env.auditChain.Verify(ports.WithAccount(ctx, "00000000000000000000000000"), "00000000000000000000000000"); err != nil {
			t.Fatalf("auditChain.Verify platform account: %v", err)
		}
		if err := env.auditChain.Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
			t.Fatalf("auditChain.Verify acme account: %v", err)
		}
	})

	t.Run("defect2_future_price_update_lookup_and_promotion_past_effective_from", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		ctx := context.Background()

		if err := meter.ApplySQLiteSchema(ctx, env.store.DB()); err != nil {
			t.Fatalf("meter.ApplySQLiteSchema: %v", err)
		}

		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			ServiceName: "hugo-cloud-api-price-promo-test",
		}, app.WithClock(env.clock), app.WithRegistrations(func(a *app.App) {
			a.Enforcer = env.enforcer
			a.Repos.Register("core.store", env.store)
			a.Repos.Register(platformapi.RepoKeyFleetProber, env.prober)
		}, platformapi.WireApp))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(ctx) })

		rawPrices, ok := a.Repos.Lookup(platformapi.RepoKeyPriceCatalog)
		if !ok {
			t.Fatalf("expected WireApp to register %q", platformapi.RepoKeyPriceCatalog)
		}
		dbPrices, ok := rawPrices.(ports.PriceCatalog)
		if !ok {
			t.Fatalf("registered price catalog has unexpected type %T", rawPrices)
		}

		opPrincipal := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(operatorUserID),
			UserID:      operatorUserID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}
		putPrice := func(body map[string]any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me/api/v1/operator/price-list", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), opPrincipal))
			rec := httptest.NewRecorder()
			a.Router.ServeHTTP(rec, req)
			return rec
		}

		t1 := env.clock.Now().UTC()
		t2 := t1.Add(2 * time.Hour)

		// Seed v1 (active, open-ended).
		if rec := putPrice(map[string]any{
			"model":                 "anthropic/claude-future-promo",
			"input_per_mtok_micros": 3000000,
			"effective_from":        t1.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("seed v1 status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}

		// Schedule future v2 effective at t2 (> now).
		if rec := putPrice(map[string]any{
			"model":                 "anthropic/claude-future-promo",
			"input_per_mtok_micros": 4500000,
			"effective_from":        t2.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("schedule v2 status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}

		// Before t2: live LookupPrice returns v1.
		gotBefore, err := dbPrices.LookupPrice(ctx, "anthropic/claude-future-promo", t1.Add(30*time.Minute))
		if err != nil {
			t.Fatalf("LookupPrice before t2: %v", err)
		}
		if gotBefore.RateCardVersion != "v1" || gotBefore.InputPerMTokMicros != 3000000 {
			t.Fatalf("before t2 expected v1/3000000, got %+v", gotBefore)
		}

		// Advance clock past t2 -> LookupPrice MUST lazily promote v2 and NEVER return ErrPriceNotFound!
		env.clock.Advance(2*time.Hour + 5*time.Minute)
		gotAfter, err := dbPrices.LookupPrice(ctx, "anthropic/claude-future-promo", t2.Add(5*time.Minute))
		if err != nil {
			t.Fatalf("LookupPrice after clock crossed effective_from returned error: %v", err)
		}
		if gotAfter.RateCardVersion != "v2" || gotAfter.InputPerMTokMicros != 4500000 {
			t.Fatalf("after t2 expected promoted v2/4500000, got %+v", gotAfter)
		}

		// Verify v1 was archived with EffectiveTo=t2, Enabled=false, and staged @v2 row was cleaned up.
		entries, err := dbPrices.ListPrices(ctx)
		if err != nil {
			t.Fatalf("ListPrices after promotion: %v", err)
		}
		foundV1Archive := false
		for _, e := range entries {
			if e.Model == "anthropic/claude-future-promo@v2" {
				t.Fatalf("stale staged row %q was not deleted after DB promotion", e.Model)
			}
			if e.Model == "anthropic/claude-future-promo@v1" {
				foundV1Archive = true
				if e.Enabled {
					t.Fatalf("archived v1 must have Enabled=false")
				}
				if e.EffectiveTo == nil || !e.EffectiveTo.Equal(t2) {
					t.Fatalf("archived v1 EffectiveTo = %v, want %s", e.EffectiveTo, t2)
				}
			}
		}
		if !foundV1Archive {
			t.Fatalf("expected archived anthropic/claude-future-promo@v1 after promotion")
		}

		// Also verify an earlier explicit prior.EffectiveTo is preserved (not extended) upon promotion.
		tEarlyStart := env.clock.Now().UTC()
		tEarlyEnd := tEarlyStart.Add(30 * time.Minute)
		tNextStart := tEarlyStart.Add(1 * time.Hour)
		if rec := putPrice(map[string]any{
			"model":                 "openai/early-expiry-model",
			"input_per_mtok_micros": 1000000,
			"effective_from":        tEarlyStart.Format(time.RFC3339),
			"effective_to":          tEarlyEnd.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("seed early-expiry v1 status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		if rec := putPrice(map[string]any{
			"model":                 "openai/early-expiry-model",
			"input_per_mtok_micros": 2000000,
			"effective_from":        tNextStart.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("schedule early-expiry v2 status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		env.clock.Advance(65 * time.Minute)
		promotedEarly, err := dbPrices.LookupPrice(ctx, "openai/early-expiry-model", tNextStart.Add(5*time.Minute))
		if err != nil {
			t.Fatalf("LookupPrice early-expiry v2: %v", err)
		}
		if promotedEarly.RateCardVersion != "v2" {
			t.Fatalf("expected early-expiry promoted to v2, got %+v", promotedEarly)
		}
		earlyEntries, err := dbPrices.ListPrices(ctx)
		if err != nil {
			t.Fatalf("ListPrices early-expiry: %v", err)
		}
		for _, e := range earlyEntries {
			if e.Model == "openai/early-expiry-model@v1" {
				if e.EffectiveTo == nil || !e.EffectiveTo.Equal(tEarlyEnd) {
					t.Fatalf("archived v1 EffectiveTo = %v, want preserved earlier %s", e.EffectiveTo, tEarlyEnd)
				}
			}
		}
	})

	t.Run("defect3_sqlite_max_open_conns_1_atomic_tx_and_inmem_rollback", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		ctx := context.Background()

		sqlDB, err := env.store.DB().DB()
		if err != nil {
			t.Fatalf("unwrap sql.DB: %v", err)
		}
		sqlDB.SetMaxOpenConns(1)

		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			ServiceName: "hugo-cloud-api-sqlite1-test",
		}, app.WithClock(env.clock), app.WithRegistrations(func(a *app.App) {
			a.Enforcer = env.enforcer
			a.Repos.Register("core.store", env.store)
			a.Repos.Register(platformapi.RepoKeyFleetProber, env.prober)
		}, platformapi.WireApp))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(ctx) })

		opPrincipal := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(operatorUserID),
			UserID:      operatorUserID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}
		doWired := func(path string, body any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), opPrincipal))
			rec := httptest.NewRecorder()
			a.Router.ServeHTTP(rec, req)
			return rec
		}

		// Before prodcap/plans tables exist, PutClientVersionPolicy and
		// PutKnownDirectoryEntry must fail closed, roll back audit_events
		// atomically on SetMaxOpenConns(1), and NOT deadlock!
		if rec := doWired("/api/v1/admin/client-version-policies/macos", map[string]any{
			"min_supported_version": "1.0.0",
			"recommended_version":   "1.1.0",
			"update_url":            "https://hugo.localtest.me/update/macos",
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("PutClientVersionPolicy before table status = %d, want 500", rec.Code)
		}
		if rec := doWired("/api/v1/admin/integrations/directory/dir-rb", map[string]any{
			"domain_pattern": "rb.example.com",
			"vendor_name":    "RB",
			"connector_kind": "mcp",
			"endpoint_url":   "https://rb.example.com/mcp",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"read"},
			"signature":      "ed25519:rb",
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("PutKnownDirectoryEntry before table status = %d, want 500", rec.Code)
		}
		preAudits, err := env.approvalsStore.AuditEvents().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 50})
		if err != nil {
			t.Fatalf("list pre-migration audits: %v", err)
		}
		if len(preAudits.Items) != 0 {
			t.Fatalf("expected 0 orphaned audit rows after rolled-back SQLite txs, got %d", len(preAudits.Items))
		}

		// Create plans, prodcap cloud tables, and price_list on the SetMaxOpenConns(1) SQLite DB.
		if err := env.store.DB().WithContext(ctx).Exec(`
			CREATE TABLE IF NOT EXISTS plans (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				entitlements TEXT NOT NULL
			)
		`).Error; err != nil {
			t.Fatalf("create plans table: %v", err)
		}
		if err := prodcapstore.ApplySQLiteCloudTables(ctx, sqlDB); err != nil {
			t.Fatalf("prodcapstore.ApplySQLiteCloudTables: %v", err)
		}
		if err := meter.ApplySQLiteSchema(ctx, env.store.DB()); err != nil {
			t.Fatalf("meter.ApplySQLiteSchema: %v", err)
		}

		// All 4 admin/operator mutations MUST succeed atomically on SetMaxOpenConns(1) SQLite with zero deadlock!
		if rec := doWired("/api/v1/admin/plans/sqlite1-plan", map[string]any{
			"name":         "SQLite1 Plan",
			"entitlements": map[string]any{"max_bots": 4},
		}); rec.Code != http.StatusOK {
			t.Fatalf("SQLite1 PutPlan status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		if rec := doWired("/api/v1/admin/client-version-policies/macos", map[string]any{
			"min_supported_version": "1.0.0",
			"recommended_version":   "1.2.0",
			"update_url":            "https://hugo.localtest.me/update/macos",
		}); rec.Code != http.StatusOK {
			t.Fatalf("SQLite1 PutClientVersionPolicy status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		if rec := doWired("/api/v1/admin/integrations/directory/sqlite1-dir", map[string]any{
			"domain_pattern": "sqlite1.example.com",
			"vendor_name":    "SQLite1 Vendor",
			"connector_kind": "mcp",
			"endpoint_url":   "https://sqlite1.example.com/mcp",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"read"},
			"signature":      "ed25519:sqlite1",
		}); rec.Code != http.StatusOK {
			t.Fatalf("SQLite1 PutKnownDirectoryEntry status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		if rec := doWired("/api/v1/operator/price-list", map[string]any{
			"model":                 "openai/sqlite1-sku",
			"input_per_mtok_micros": 1200000,
		}); rec.Code != http.StatusOK {
			t.Fatalf("SQLite1 PutPriceListEntry status = %d (body=%s)", rec.Code, rec.Body.String())
		}

		// Also verify passing Config.Tx = env.store alongside separate stores + env.auditChain
		// on SetMaxOpenConns(1) SQLite NEVER deadlocks!
		crossStoreHandler := platformapi.NewHandler(platformapi.Config{
			Enforcer:        env.enforcer,
			Prober:          env.prober,
			Plans:           env.plans,
			VersionPolicies: env.versionPolicies,
			Directory:       env.directory,
			Prices:          env.meter,
			Auditor:         env.auditChain,
			Tx:              env.store,
			Clock:           env.clock,
			Logger:          env.logger,
		})
		rCross := chi.NewRouter()
		platformapi.MountLocalRoutes(rCross, crossStoreHandler)
		doCross := func(path string, body any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), opPrincipal))
			rec := httptest.NewRecorder()
			rCross.ServeHTTP(rec, req)
			return rec
		}
		if rec := doCross("/api/v1/admin/client-version-policies/ios", map[string]any{
			"min_supported_version": "1.0.0",
			"recommended_version":   "1.1.0",
			"update_url":            "https://hugo.localtest.me/update/ios",
		}); rec.Code != http.StatusOK {
			t.Fatalf("cross-store PutClientVersionPolicy with Tx on SQLite1 status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		if rec := doCross("/api/v1/admin/integrations/directory/cross-dir", map[string]any{
			"domain_pattern": "cross.example.com",
			"vendor_name":    "Cross",
			"connector_kind": "mcp",
			"endpoint_url":   "https://cross.example.com/mcp",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"read"},
			"signature":      "ed25519:cross",
		}); rec.Code != http.StatusOK {
			t.Fatalf("cross-store PutKnownDirectoryEntry with Tx on SQLite1 status = %d (body=%s)", rec.Code, rec.Body.String())
		}

		// Verify compensating rollback restores existing entries on in-memory stores when Auditor fails!
		if err := env.plans.Put(ctx, computers.Plan{ID: "existing-plan", Name: "Original Name", Entitlements: computers.JSON(`{"max_bots":2}`)}); err != nil {
			t.Fatalf("seed existing-plan: %v", err)
		}
		if err := env.versionPolicies.UpsertPolicy(ctx, portprodcap.ClientVersionPolicy{
			Platform:            portprodcap.PlatformMacOS,
			MinSupportedVersion: "1.0.0",
			RecommendedVersion:  "1.0.1",
			UpdateURL:           "https://hugo.localtest.me/update/orig",
			UpdatedAt:           env.clock.Now().UTC(),
			UpdatedBy:           "seed",
		}); err != nil {
			t.Fatalf("seed existing version policy: %v", err)
		}
		if err := env.directory.Put(ctx, prodcapstore.KnownConnectorEntry{
			ID:            "existing-dir",
			DomainPattern: "orig.example.com",
			VendorName:    "Original Vendor",
			ConnectorKind: "mcp",
			EndpointURL:   "https://orig.example.com/mcp",
			Transport:     "streamable_http",
			AuthMethod:    "oauth21",
			TrustTier:     "verified_vendor",
			Capabilities:  `["read"]`,
			Signature:     "ed25519:orig",
		}); err != nil {
			t.Fatalf("seed existing-dir: %v", err)
		}

		failHandler := platformapi.NewHandler(platformapi.Config{
			Enforcer:        env.enforcer,
			Prober:          env.prober,
			Plans:           env.plans,
			VersionPolicies: env.versionPolicies,
			Directory:       env.directory,
			Prices:          env.meter,
			Auditor:         failingAuditor{err: errors.New("audit unavailable")},
			Clock:           env.clock,
			Logger:          env.logger,
		})
		rFail := chi.NewRouter()
		platformapi.MountLocalRoutes(rFail, failHandler)
		doFail := func(path string, body any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(body)
			req := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), opPrincipal))
			rec := httptest.NewRecorder()
			rFail.ServeHTTP(rec, req)
			return rec
		}

		if rec := doFail("/api/v1/admin/plans/existing-plan", map[string]any{
			"name":         "Mutated Name",
			"entitlements": map[string]any{"max_bots": 99},
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("overwrite plan audit fail status = %d, want 500", rec.Code)
		}
		if got, err := env.plans.Get(ctx, "existing-plan"); err != nil || got.Name != "Original Name" {
			t.Fatalf("plan not restored after audit failure: got=%+v err=%v", got, err)
		}

		if rec := doFail("/api/v1/admin/client-version-policies/macos", map[string]any{
			"min_supported_version": "2.0.0",
			"recommended_version":   "2.1.0",
			"update_url":            "https://hugo.localtest.me/update/mutated",
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("overwrite version policy audit fail status = %d, want 500", rec.Code)
		}
		if got, err := env.versionPolicies.GetPolicy(ctx, portprodcap.PlatformMacOS); err != nil || got.MinSupportedVersion != "1.0.0" {
			t.Fatalf("version policy not restored after audit failure: got=%+v err=%v", got, err)
		}

		if rec := doFail("/api/v1/admin/integrations/directory/existing-dir", map[string]any{
			"domain_pattern": "mutated.example.com",
			"vendor_name":    "Mutated Vendor",
			"connector_kind": "mcp",
			"endpoint_url":   "https://mutated.example.com/mcp",
			"transport":      "streamable_http",
			"auth_method":    "oauth21",
			"trust_tier":     "verified_vendor",
			"capabilities":   []string{"write"},
			"signature":      "ed25519:mutated",
		}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("overwrite directory audit fail status = %d, want 500", rec.Code)
		}
		if got, err := env.directory.Get(ctx, "existing-dir"); err != nil || got.VendorName != "Original Vendor" {
			t.Fatalf("directory entry not restored after audit failure: got=%+v err=%v", got, err)
		}

		if err := env.auditChain.Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
			t.Fatalf("auditChain.Verify after SQLite1 + cross-store writes: %v", err)
		}
	})

	t.Run("defect4_put_price_list_enqueue_device_sync_uses_resolved_version_and_effective_from", func(t *testing.T) {
		env := setupPlatformTestEnv(t)
		ctx := context.Background()

		// Seed v1 on cloud.
		if _, rec := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", nil, map[string]any{
			"model":                 "anthropic/sync-resolved-sku",
			"input_per_mtok_micros": 1000000,
		}); rec.Code != http.StatusOK {
			t.Fatalf("seed v1 status = %d (body=%s)", rec.Code, rec.Body.String())
		}

		env.clock.Advance(5 * time.Minute)

		// Put v2 with X-Hugo-Device and OMIT rate_card_version & effective_from so cloud resolves them.
		_, recV2 := env.do(http.MethodPut, "/api/v1/operator/price-list", "operator@hugo.test", map[string]string{
			"X-Hugo-Device": "dev-sync-price-1",
		}, map[string]any{
			"model":                 "anthropic/sync-resolved-sku",
			"input_per_mtok_micros": 2200000,
		})
		if recV2.Code != http.StatusOK {
			t.Fatalf("putPriceListEntry with X-Hugo-Device status = %d, want 200 (body=%s)", recV2.Code, recV2.Body.String())
		}

		var resp gen.PriceListEntry
		if err := json.Unmarshal(recV2.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode PriceListEntry response: %v", err)
		}
		if resp.RateCardVersion != "v2" {
			t.Fatalf("expected resolved RateCardVersion=v2, got %q", resp.RateCardVersion)
		}

		// Inspect the queued device-sync command payload.
		acctCtx := ports.WithAccount(ctx, acmeAccountID)
		cmds := env.commands.List(acmeAccountID, "dev-sync-price-1")
		if len(cmds) != 1 {
			t.Fatalf("expected 1 queued device command, got %d", len(cmds))
		}
		if cmds[0].Type != platformapi.CommandPutPriceListEntry {
			t.Fatalf("queued command type = %q, want %q", cmds[0].Type, platformapi.CommandPutPriceListEntry)
		}

		var payload platformapi.PutPriceListEntryCommand
		if err := json.Unmarshal(cmds[0].Payload, &payload); err != nil {
			t.Fatalf("unmarshal PutPriceListEntryCommand: %v", err)
		}
		if payload.Request.RateCardVersion == nil || *payload.Request.RateCardVersion != resp.RateCardVersion {
			t.Fatalf("queued command RateCardVersion = %v, want %q", payload.Request.RateCardVersion, resp.RateCardVersion)
		}
		if payload.Request.EffectiveFrom == nil || !payload.Request.EffectiveFrom.Equal(resp.EffectiveFrom) {
			t.Fatalf("queued command EffectiveFrom = %v, want %s", payload.Request.EffectiveFrom, resp.EffectiveFrom)
		}

		// Apply the enqueued command on a bot with a skewed clock (+1h) and verify
		// the bot records the EXACT canonical version and effective_from from cloud!
		botClock := fakes.NewFakeClock(env.clock.Now().UTC().Add(time.Hour))
		botMeter := meterfake.NewMemoryMeter(meterfake.WithClock(botClock))
		appliers := fakes.NewMemoryAppliers()
		if err := platformapi.RegisterAppliers(appliers, platformapi.ApplierConfig{
			Prices:  botMeter,
			Auditor: env.auditChain,
			Clock:   botClock,
			Logger:  env.logger,
		}); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		res, err := appliers.Apply(acctCtx, cmds[0])
		if err != nil {
			t.Fatalf("bot PutPriceList applier returned error: %v", err)
		}
		if res.Rejected {
			t.Fatalf("bot PutPriceList applier rejected command: %s", res.Reason)
		}
		var botResp gen.PriceListEntry
		if err := json.Unmarshal(res.Data, &botResp); err != nil {
			t.Fatalf("decode bot applier result: %v", err)
		}
		if botResp.RateCardVersion != resp.RateCardVersion {
			t.Fatalf("bot applied RateCardVersion = %q, want %q", botResp.RateCardVersion, resp.RateCardVersion)
		}
		if !botResp.EffectiveFrom.Equal(resp.EffectiveFrom) {
			t.Fatalf("bot applied EffectiveFrom = %s, want %s", botResp.EffectiveFrom, resp.EffectiveFrom)
		}
	})
}

func TestBugbotRound3_StagedPromotionRetirementLookupAndWildcardSync(t *testing.T) {
	setupWiredSQLite := func(t *testing.T, customAuditor bool) (*platformTestEnv, *app.App, ports.PriceCatalog, func(method, path string, principal enforcer.Principal, headers map[string]string, body any) *httptest.ResponseRecorder) {
		t.Helper()
		ctx := context.Background()
		env := setupPlatformTestEnv(t)
		if err := env.store.DB().WithContext(ctx).Exec(`
			CREATE TABLE IF NOT EXISTS plans (
				id TEXT PRIMARY KEY,
				name TEXT NOT NULL,
				entitlements TEXT NOT NULL
			)
		`).Error; err != nil {
			t.Fatalf("create plans table: %v", err)
		}
		if err := meter.ApplySQLiteSchema(ctx, env.store.DB()); err != nil {
			t.Fatalf("meter.ApplySQLiteSchema: %v", err)
		}

		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			ServiceName: "hugo-cloud-api-r3-test",
		}, app.WithClock(env.clock), app.WithRegistrations(func(a *app.App) {
			a.Enforcer = env.enforcer
			a.Commands = env.commands
			a.Repos.Register("core.store", env.store)
			a.Repos.Register(platformapi.RepoKeyFleetProber, env.prober)
			if customAuditor {
				a.Repos.Register(platformapi.RepoKeyAuditChain, env.auditChain)
			}
		}, platformapi.WireApp))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(ctx) })

		rawPrices, ok := a.Repos.Lookup(platformapi.RepoKeyPriceCatalog)
		if !ok {
			t.Fatalf("expected WireApp to register %q", platformapi.RepoKeyPriceCatalog)
		}
		prices, ok := rawPrices.(ports.PriceCatalog)
		if !ok {
			t.Fatalf("registered price catalog has unexpected type %T", rawPrices)
		}

		doReq := func(method, path string, principal enforcer.Principal, headers map[string]string, body any) *httptest.ResponseRecorder {
			var bodyReader io.Reader
			if body != nil {
				raw, _ := json.Marshal(body)
				bodyReader = bytes.NewReader(raw)
			}
			req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bodyReader)
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			a.Router.ServeHTTP(rec, req)
			return rec
		}

		return env, a, prices, doReq
	}

	opPrincipal := enforcer.Principal{
		Subject:     enforcer.SubjectForUser(operatorUserID),
		UserID:      operatorUserID,
		AccountID:   acmeAccountID,
		AccountSlug: "acme",
	}

	t.Run("r3_1_expired_bounded_staged_window_closes_prior_and_returns_not_found", func(t *testing.T) {
		ctx := context.Background()
		env, _, dbPrices, doReq := setupWiredSQLite(t, false)

		t1 := env.clock.Now().UTC()
		t2 := t1.Add(1 * time.Hour)
		t2End := t1.Add(2 * time.Hour)

		// Seed open-ended v1 at t1.
		if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
			"model":                 "openai/bounded-promo-sku",
			"input_per_mtok_micros": 1000000,
			"effective_from":        t1.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("seed v1 status = %d (body=%s)", rec.Code, rec.Body.String())
		}

		// Schedule bounded future v2 [t2, t2End).
		if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
			"model":                 "openai/bounded-promo-sku",
			"input_per_mtok_micros": 2000000,
			"effective_from":        t2.Format(time.RFC3339),
			"effective_to":          t2End.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("schedule bounded v2 status = %d (body=%s)", rec.Code, rec.Body.String())
		}

		// Jump clock directly past t2End without any intermediate read/write.
		env.clock.Advance(3 * time.Hour)
		t3 := env.clock.Now().UTC()

		// LookupPrice at t3 MUST promote bounded v2 (closing prior v1) and return
		// ErrPriceNotFound rather than serving stale v1 rates!
		if got, err := dbPrices.LookupPrice(ctx, "openai/bounded-promo-sku", t3); !errors.Is(err, ports.ErrPriceNotFound) {
			t.Fatalf("LookupPrice after bounded staged window expired: got=%+v err=%v, want ErrPriceNotFound", got, err)
		}

		// Verify prior v1 was archived with EffectiveTo=t2 and canonical holds v2 [t2, t2End).
		entries, err := dbPrices.ListPrices(ctx)
		if err != nil {
			t.Fatalf("ListPrices: %v", err)
		}
		foundArchivedV1, foundCanonicalV2 := false, false
		for _, e := range entries {
			if e.Model == "openai/bounded-promo-sku@v2" {
				t.Fatalf("stale staged row %q not removed after promotion", e.Model)
			}
			if e.Model == "openai/bounded-promo-sku@v1" {
				foundArchivedV1 = true
				if e.Enabled {
					t.Fatalf("archived v1 must have Enabled=false")
				}
				if e.EffectiveTo == nil || !e.EffectiveTo.Equal(t2) {
					t.Fatalf("archived v1 EffectiveTo = %v, want %s", e.EffectiveTo, t2)
				}
			}
			if e.Model == "openai/bounded-promo-sku" {
				foundCanonicalV2 = true
				if e.RateCardVersion != "v2" || e.EffectiveTo == nil || !e.EffectiveTo.Equal(t2End) {
					t.Fatalf("canonical row = %+v, want v2 with EffectiveTo=%s", e, t2End)
				}
			}
		}
		if !foundArchivedV1 || !foundCanonicalV2 {
			t.Fatalf("expected archived v1 and canonical v2 (v1=%v, v2=%v)", foundArchivedV1, foundCanonicalV2)
		}

		// Historical lookup within v2's bounded window [t2, t2End) still resolves v2.
		inWindow, err := dbPrices.LookupPrice(ctx, "openai/bounded-promo-sku", t2.Add(30*time.Minute))
		if err != nil {
			t.Fatalf("LookupPrice within bounded v2 window: %v", err)
		}
		if inWindow.RateCardVersion != "v2" || inWindow.InputPerMTokMicros != 2000000 {
			t.Fatalf("within bounded v2 window got %+v", inWindow)
		}
	})

	t.Run("r3_2_future_disabled_retirement_window_promotes_disabled_and_resolves_not_found", func(t *testing.T) {
		ctx := context.Background()
		env, _, dbPrices, doReq := setupWiredSQLite(t, false)

		t1 := env.clock.Now().UTC()
		t2 := t1.Add(2 * time.Hour)
		t3 := t1.Add(3 * time.Hour)

		// Seed active v1.
		if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
			"model":                 "anthropic/retire-sku",
			"input_per_mtok_micros": 3000000,
			"effective_from":        t1.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("seed v1 status = %d (body=%s)", rec.Code, rec.Body.String())
		}

		// Schedule future SKU retirement (enabled: false) at t2.
		recRetire := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
			"model":                 "anthropic/retire-sku",
			"input_per_mtok_micros": 3000000,
			"effective_from":        t2.Format(time.RFC3339),
			"enabled":               false,
		})
		if recRetire.Code != http.StatusOK {
			t.Fatalf("schedule retirement v2 status = %d (body=%s)", recRetire.Code, recRetire.Body.String())
		}
		var retireResp gen.PriceListEntry
		if err := json.Unmarshal(recRetire.Body.Bytes(), &retireResp); err != nil {
			t.Fatalf("decode retirement response: %v", err)
		}
		if retireResp.Enabled || retireResp.RateCardVersion != "v2" {
			t.Fatalf("retirement response = %+v, want v2 enabled=false", retireResp)
		}

		// Before t2: live lookup at t1+30m resolves v1, future lookup at t2+10m MUST return ErrPriceNotFound!
		liveV1, err := dbPrices.LookupPrice(ctx, "anthropic/retire-sku", t1.Add(30*time.Minute))
		if err != nil || liveV1.RateCardVersion != "v1" {
			t.Fatalf("before t2 expected v1, got=%+v err=%v", liveV1, err)
		}
		if got, err := dbPrices.LookupPrice(ctx, "anthropic/retire-sku", t2.Add(10*time.Minute)); !errors.Is(err, ports.ErrPriceNotFound) {
			t.Fatalf("future lookup at scheduled retirement t2+10m: got=%+v err=%v, want ErrPriceNotFound", got, err)
		}

		// Advance clock past t2: retirement promotes as Enabled=false -> LookupPrice returns ErrPriceNotFound!
		env.clock.Advance(2*time.Hour + 10*time.Minute)
		if got, err := dbPrices.LookupPrice(ctx, "anthropic/retire-sku", t2.Add(10*time.Minute)); !errors.Is(err, ports.ErrPriceNotFound) {
			t.Fatalf("LookupPrice after retirement promoted: got=%+v err=%v, want ErrPriceNotFound", got, err)
		}

		entries, err := dbPrices.ListPrices(ctx)
		if err != nil {
			t.Fatalf("ListPrices after retirement: %v", err)
		}
		foundDisabledCanonical := false
		for _, e := range entries {
			if strings.Contains(e.Model, "@") && e.Enabled {
				t.Fatalf("staged/archived row %q leaked Enabled=true", e.Model)
			}
			if e.Model == "anthropic/retire-sku" {
				foundDisabledCanonical = true
				if e.RateCardVersion != "v2" || e.Enabled {
					t.Fatalf("promoted retired canonical row = %+v, want v2 Enabled=false", e)
				}
			}
		}
		if !foundDisabledCanonical {
			t.Fatalf("expected canonical anthropic/retire-sku row after retirement promotion")
		}

		// Schedule a subsequent re-enable v3 at t3 and verify it promotes cleanly as Enabled=true.
		if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
			"model":                 "anthropic/retire-sku",
			"input_per_mtok_micros": 3500000,
			"effective_from":        t3.Format(time.RFC3339),
			"enabled":               true,
		}); rec.Code != http.StatusOK {
			t.Fatalf("schedule re-enable v3 status = %d (body=%s)", rec.Code, rec.Body.String())
		}
		env.clock.Advance(1 * time.Hour)
		reEnabled, err := dbPrices.LookupPrice(ctx, "anthropic/retire-sku", t3.Add(5*time.Minute))
		if err != nil {
			t.Fatalf("LookupPrice after re-enable v3: %v", err)
		}
		if reEnabled.RateCardVersion != "v3" || !reEnabled.Enabled || reEnabled.InputPerMTokMicros != 3500000 {
			t.Fatalf("unexpected re-enabled v3: %+v", reEnabled)
		}
	})

	t.Run("r3_3_promote_due_prices_on_wrapped_catalogs_uses_caller_now_and_returns_true_count", func(t *testing.T) {
		for _, tc := range []struct {
			name          string
			customAuditor bool
		}{
			{name: "dbPriceCatalog", customAuditor: false},
			{name: "promotingPriceCatalog", customAuditor: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				ctx := context.Background()
				env, _, prices, doReq := setupWiredSQLite(t, tc.customAuditor)

				t1 := env.clock.Now().UTC()
				tA := t1.Add(1 * time.Hour)
				tB := t1.Add(2 * time.Hour)

				// Seed sku-a (future v2 at tA) and sku-b (future v2 at tB).
				for _, sku := range []struct {
					model  string
					future time.Time
				}{
					{"openai/promo-a", tA},
					{"openai/promo-b", tB},
				} {
					if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
						"model":                 sku.model,
						"input_per_mtok_micros": 1000000,
						"effective_from":        t1.Format(time.RFC3339),
						"enabled":               true,
					}); rec.Code != http.StatusOK {
						t.Fatalf("seed %s v1 status=%d", sku.model, rec.Code)
					}
					if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
						"model":                 sku.model,
						"input_per_mtok_micros": 2000000,
						"effective_from":        sku.future.Format(time.RFC3339),
						"enabled":               true,
					}); rec.Code != http.StatusOK {
						t.Fatalf("stage %s v2 status=%d", sku.model, rec.Code)
					}
				}

				// Caller supplies explicit now = t1+90m while catalog clock is still t1:
				// MUST promote ONLY sku-a (count=1), ignoring catalog clock!
				n1, err := platformapi.PromoteDuePriceWindows(ctx, prices, t1.Add(90*time.Minute))
				if err != nil {
					t.Fatalf("PromoteDuePriceWindows(t1+90m): %v", err)
				}
				if n1 != 1 {
					t.Fatalf("PromoteDuePriceWindows(t1+90m) promoted = %d, want 1", n1)
				}

				// Advance catalog clock to t1+3h and call PromoteDuePriceWindows directly:
				// MUST NOT pre-promote inside ListPrices and return 0 — MUST report 1!
				env.clock.Advance(3 * time.Hour)
				n2, err := platformapi.PromoteDuePriceWindows(ctx, prices, env.clock.Now().UTC())
				if err != nil {
					t.Fatalf("PromoteDuePriceWindows(t1+3h): %v", err)
				}
				if n2 != 1 {
					t.Fatalf("PromoteDuePriceWindows(t1+3h) promoted = %d, want 1", n2)
				}

				// Subsequent call with nothing left due returns 0.
				n3, err := platformapi.PromoteDuePriceWindows(ctx, prices, env.clock.Now().UTC())
				if err != nil || n3 != 0 {
					t.Fatalf("PromoteDuePriceWindows idempotent repeat: n=%d err=%v, want 0/nil", n3, err)
				}
			})
		}
	})

	t.Run("r3_4_lookup_price_promotes_due_window_and_still_resolves_second_future_window_on_first_call", func(t *testing.T) {
		ctx := context.Background()
		env, _, dbPrices, doReq := setupWiredSQLite(t, false)

		t1 := env.clock.Now().UTC()
		t2 := t1.Add(1 * time.Hour)
		t3 := t1.Add(2 * time.Hour)

		for _, step := range []struct {
			rate int64
			from time.Time
		}{
			{1000000, t1},
			{2000000, t2},
			{3000000, t3},
		} {
			if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", opPrincipal, nil, map[string]any{
				"model":                 "anthropic/chained-future-sku",
				"input_per_mtok_micros": step.rate,
				"effective_from":        step.from.Format(time.RFC3339),
				"enabled":               true,
			}); rec.Code != http.StatusOK {
				t.Fatalf("put rate=%d status=%d (body=%s)", step.rate, rec.Code, rec.Body.String())
			}
		}

		// Advance clock past t2 (v2 due) while t3 is still in the future.
		env.clock.Advance(70 * time.Minute)

		// VERY FIRST LookupPrice call targets t3+10m (> now): MUST promote v2 AND
		// still resolve future v3 on that same first call!
		gotV3, err := dbPrices.LookupPrice(ctx, "anthropic/chained-future-sku", t3.Add(10*time.Minute))
		if err != nil {
			t.Fatalf("first LookupPrice(t3+10m) while v2 due: %v", err)
		}
		if gotV3.RateCardVersion != "v3" || gotV3.InputPerMTokMicros != 3000000 {
			t.Fatalf("first LookupPrice(t3+10m) got %+v, want v3/3000000", gotV3)
		}

		// Confirm v2 was promoted onto the canonical row at now (t2+10m).
		gotV2, err := dbPrices.LookupPrice(ctx, "anthropic/chained-future-sku", t2.Add(10*time.Minute))
		if err != nil {
			t.Fatalf("LookupPrice(t2+10m): %v", err)
		}
		if gotV2.RateCardVersion != "v2" || gotV2.InputPerMTokMicros != 2000000 {
			t.Fatalf("LookupPrice(t2+10m) got %+v, want v2/2000000", gotV2)
		}
	})

	t.Run("r3_5_wildcard_operator_device_sync_resolves_target_account_or_device_owner", func(t *testing.T) {
		ctx := context.Background()
		env, _, _, doReq := setupWiredSQLite(t, false)

		// Wildcard platform operator (`g, user:op1, role:operator, *`) with empty AccountID.
		if _, err := env.enforcer.AddGroupingPolicy(ctx, "user:op1", "role:operator", enforcer.PlatformDomain); err != nil {
			t.Fatalf("AddGroupingPolicy: %v", err)
		}
		wildcardOp := enforcer.Principal{
			Subject: "user:op1",
			UserID:  "op1",
		}

		// Register a real device belonging to globexAccountID in the SQLite devices table.
		if err := env.store.DB().WithContext(ctx).Exec(
			`INSERT INTO devices (id, account_id, name, kind, public_key, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
			"dev-globex-owner", globexAccountID, "Globex Bot", "bot", []byte("pk"), env.clock.Now().UTC(),
		).Error; err != nil {
			t.Fatalf("insert globex device: %v", err)
		}

		const sentinelAcct = "00000000000000000000000000"

		// Case A: Explicit X-Hugo-Account slug ("globex") resolves to globexAccountID.
		if rec := doReq(http.MethodPut, "/api/v1/admin/plans/wc-sync-hdr", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-globex-hdr",
			enforcer.HeaderTargetAccount:   "globex",
		}, map[string]any{
			"name":         "Wildcard Sync Header Plan",
			"entitlements": map[string]any{"max_bots": 5},
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case A status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := env.commands.List(globexAccountID, "dev-globex-hdr"); len(cmds) != 1 || cmds[0].Type != platformapi.CommandPutPlan {
			t.Fatalf("Case A expected 1 put_plan command under globexAccountID, got %+v", cmds)
		}
		if cmds := env.commands.List(sentinelAcct, "dev-globex-hdr"); len(cmds) != 0 {
			t.Fatalf("Case A leaked command under sentinel account: %+v", cmds)
		}

		// Case B: No X-Hugo-Account header -> looks up owning account_id from devices table!
		if rec := doReq(http.MethodPut, "/api/v1/operator/price-list", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-globex-owner",
		}, map[string]any{
			"model":                 "openai/wc-sync-price",
			"input_per_mtok_micros": 1500000,
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case B status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := env.commands.List(globexAccountID, "dev-globex-owner"); len(cmds) != 1 || cmds[0].Type != platformapi.CommandPutPriceListEntry {
			t.Fatalf("Case B expected 1 put_price_list_entry command under globexAccountID, got %+v", cmds)
		}
		if cmds := env.commands.List(sentinelAcct, "dev-globex-owner"); len(cmds) != 0 {
			t.Fatalf("Case B leaked command under sentinel account: %+v", cmds)
		}

		// Case C: Wildcard operator with unregistered device and no target account NEVER
		// queues a dead command under sentinel platformAuditAccountID — including when
		// Idempotency-Key binds platformAuditAccountID onto the request context!
		if rec := doReq(http.MethodPut, "/api/v1/admin/plans/wc-sync-unknown", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-unregistered",
			httpx.HeaderIdempotencyKey:     "idem-wildcard-unregistered-1",
		}, map[string]any{
			"name":         "Wildcard Unknown Device Plan",
			"entitlements": map[string]any{"max_bots": 1},
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case C status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := env.commands.List(sentinelAcct, "dev-unregistered"); len(cmds) != 0 {
			t.Fatalf("Case C must not enqueue under sentinel account (even with Idempotency-Key), got %+v", cmds)
		}

		// Case D: Mixed-case slug ("GLOBEX") resolves case-insensitively via NewCoreAccountLookup,
		// while an unknown target slug fails closed and NEVER enqueues under the unverified raw slug.
		if rec := doReq(http.MethodPut, "/api/v1/admin/plans/wc-sync-upper", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-globex-upper",
			enforcer.HeaderTargetAccount:   "GLOBEX",
		}, map[string]any{
			"name":         "Wildcard Upper Slug Plan",
			"entitlements": map[string]any{"max_bots": 2},
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case D (GLOBEX) status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := env.commands.List(globexAccountID, "dev-globex-upper"); len(cmds) != 1 {
			t.Fatalf("Case D expected 1 command under globexAccountID for GLOBEX slug, got %+v", cmds)
		}

		if rec := doReq(http.MethodPut, "/api/v1/admin/plans/wc-sync-bad-slug", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-bad-slug",
			enforcer.HeaderTargetAccount:   "unknown-slug",
		}, map[string]any{
			"name":         "Wildcard Unknown Slug Plan",
			"entitlements": map[string]any{"max_bots": 2},
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case D (unknown-slug) status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := env.commands.List("unknown-slug", "dev-bad-slug"); len(cmds) != 0 {
			t.Fatalf("Case D must not enqueue under unverified raw slug, got %+v", cmds)
		}
		if cmds := env.commands.List(sentinelAcct, "dev-bad-slug"); len(cmds) != 0 {
			t.Fatalf("Case D must not enqueue under sentinel account, got %+v", cmds)
		}

		// Case E: Lowercase ULID header resolves case-insensitively to canonical uppercase ULID
		// with AccountLookup wired.
		lowerGlobexID := strings.ToLower(globexAccountID)
		if rec := doReq(http.MethodPut, "/api/v1/admin/plans/wc-sync-lower-ulid", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-globex-lower-ulid",
			enforcer.HeaderTargetAccount:   lowerGlobexID,
		}, map[string]any{
			"name":         "Wildcard Lower ULID Plan",
			"entitlements": map[string]any{"max_bots": 2},
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case E (lowercase ULID) status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := env.commands.List(globexAccountID, "dev-globex-lower-ulid"); len(cmds) != 1 {
			t.Fatalf("Case E expected 1 command under canonical uppercase globexAccountID, got %+v", cmds)
		}
		if cmds := env.commands.List(lowerGlobexID, "dev-globex-lower-ulid"); len(cmds) != 0 {
			t.Fatalf("Case E must not enqueue under lowercase ULID, got %+v", cmds)
		}

		// Case F: With nil AccountLookup, authenticated principal slug match resolves to
		// canonical uppercase principal.AccountID, lowercase ULID resolves to uppercase ULID,
		// and a 26-char non-ULID slug is rejected fail-closed.
		nilLookupCmds := fakes.NewMemoryCommands(env.clock)
		nilLookupHandler := platformapi.NewHandler(platformapi.Config{
			Enforcer: env.enforcer,
			Plans:    env.plans,
			Auditor:  env.auditChain,
			Commands: nilLookupCmds,
			Clock:    env.clock,
			Logger:   env.logger,
		})
		rNil := chi.NewRouter()
		platformapi.MountLocalRoutes(rNil, nilLookupHandler)
		doNil := func(path string, principal enforcer.Principal, headers map[string]string) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(map[string]any{
				"name":         "Nil Lookup Plan",
				"entitlements": map[string]any{"max_bots": 1},
			})
			req := httptest.NewRequest(http.MethodPut, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			req = req.WithContext(enforcer.WithPrincipal(req.Context(), principal))
			rec := httptest.NewRecorder()
			rNil.ServeHTTP(rec, req)
			return rec
		}

		// F1: Principal slug match with nil AccountLookup resolves to uppercase acmeAccountID.
		lowerAcmePrincipal := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(operatorUserID),
			UserID:      operatorUserID,
			AccountID:   strings.ToLower(acmeAccountID),
			AccountSlug: "acme",
		}
		if rec := doNil("/api/v1/admin/plans/nil-slug-match", lowerAcmePrincipal, map[string]string{
			platformapi.HeaderTargetDevice: "dev-nil-slug-match",
			enforcer.HeaderTargetAccount:   "acme",
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case F1 status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := nilLookupCmds.List(acmeAccountID, "dev-nil-slug-match"); len(cmds) != 1 {
			t.Fatalf("Case F1 expected 1 command under canonical uppercase acmeAccountID, got %+v", cmds)
		}

		// F2: Lowercase Crockford ULID with nil AccountLookup resolves to uppercase ULID.
		if rec := doNil("/api/v1/admin/plans/nil-lower-ulid", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-nil-lower-ulid",
			enforcer.HeaderTargetAccount:   lowerGlobexID,
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case F2 status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := nilLookupCmds.List(globexAccountID, "dev-nil-lower-ulid"); len(cmds) != 1 {
			t.Fatalf("Case F2 expected 1 command under canonical uppercase globexAccountID, got %+v", cmds)
		}

		// F3: 26-char non-ULID slug (invalid Crockford Base32) is rejected fail-closed!
		const twentySixCharSlug = "abcdefghijklmnopqrstuvwxyz"
		if rec := doNil("/api/v1/admin/plans/nil-26char-slug", wildcardOp, map[string]string{
			platformapi.HeaderTargetDevice: "dev-nil-26char-slug",
			enforcer.HeaderTargetAccount:   twentySixCharSlug,
		}); rec.Code != http.StatusOK {
			t.Fatalf("Case F3 status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if cmds := nilLookupCmds.List(twentySixCharSlug, "dev-nil-26char-slug"); len(cmds) != 0 {
			t.Fatalf("Case F3 must reject 26-char non-ULID slug, got %+v", cmds)
		}
		if cmds := nilLookupCmds.List(strings.ToUpper(twentySixCharSlug), "dev-nil-26char-slug"); len(cmds) != 0 {
			t.Fatalf("Case F3 must reject uppercased 26-char non-ULID slug, got %+v", cmds)
		}
		if cmds := nilLookupCmds.List(sentinelAcct, "dev-nil-26char-slug"); len(cmds) != 0 {
			t.Fatalf("Case F3 must not fall back to sentinel account, got %+v", cmds)
		}
	})
}
