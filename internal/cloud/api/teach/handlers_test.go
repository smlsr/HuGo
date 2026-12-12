// Tests for API-TEACH (Cloud API: teach — startTeachSession, stopTeachSession,
// getTeachDraft, saveTeachDraft) covering AC-1 through AC-7, Casbin RBAC,
// cross-tenant isolation, OpenAPI contract validation, tunnel forwarding /
// offline 503 / offline command queueing, and hugod bot-side appliers.
package teach_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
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
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/cloud/api/teach"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	apiplan "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000009"

	acmeBotAtlasID = "01J00000000000000000000030"
	acmeDeviceID   = "01J00000000000000000000040"
	globexBotID    = "01J00000000000000000000031"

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

type funcForwarder struct {
	fn func(w http.ResponseWriter, r *http.Request, deviceID string) error
}

func (f funcForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	return f.fn(w, r, deviceID)
}

type teachTestEnv struct {
	coreStore  *corestore.Store
	mcpStore   *mcpskills.Store
	botsStore  *bots.Store
	compStore  *computers.Store
	devStore   *devices.Store
	localStore *mcpskills.Store
	localBlobs *fakes.MemoryBlobs
	localSvc   *teach.LocalService
	enforcer   *enforcer.Enforcer
	auditor    *enforcer.MemoryAuditRecorder
	blobs      *fakes.MemoryBlobs
	bus        *fakes.MemoryBus
	clock      *fakes.FakeClock
	commands   *fakes.MemoryCommands
	forwarder  ports.Forwarder
	logBuf     *syncBuffer
	logger     *slog.Logger
	handler    *teach.Handler
	router     chi.Router
	spec       *openapi3.T
	specRouter routers.Router
}

func setupTeachTestEnv(t *testing.T, customForwarder ports.Forwarder) *teachTestEnv {
	t.Helper()
	return setupTeachTestEnvOpts(t, customForwarder, customForwarder != nil, nil)
}

func setupTeachTestEnvOpts(t *testing.T, customForwarder ports.Forwarder, useCustomForwarder bool, customCommands ports.Commands) *teachTestEnv {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "teach_api_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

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
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	ms, err := mcpskills.NewFromGORM(mcpskills.DialectSQLite, cs.DB(), mcpskills.WithClock(clk), mcpskills.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.NewFromGORM: %v", err)
	}
	bs, err := bots.New(cs.DB(), bots.DialectSQLite, bots.WithClock(clk), bots.WithLogger(logger))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	compStore, err := computers.NewStore(cs.DB(), computers.DialectSQLite, computers.WithLogger(logger))
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}
	ds, err := devices.NewStore(cs.DB(), devices.DialectSQLite, devices.WithClock(clk), devices.WithLogger(logger))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	// Seed accounts acme and globex.
	now := clk.Now().UTC()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	// Seed all personas in acme + owner in globex.
	for _, u := range []struct {
		id, email, name string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeAdminID, "admin@acme.test", "Admin Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
	} {
		name := u.name
		if err := cs.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &name, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	// Load canonical Casbin policy.csv rules.
	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     cs.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", g, err)
		}
	}

	// Seed bots and active device lease in acme, plus a bot in globex.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := bs.Bots().Put(acmeCtx, bots.Bot{
		ID: acmeBotAtlasID, AccountID: acmeAccountID, Name: "atlas", Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1,
	}); err != nil {
		t.Fatalf("seed acme bot: %v", err)
	}
	if err := ds.Devices.Put(acmeCtx, devices.Device{
		ID: acmeDeviceID, AccountID: acmeAccountID, Name: "atlas-host", Kind: devices.DeviceKindDesktop, PublicKey: []byte("pk-atlas-host"), LastSeenAt: &now, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}
	if err := ds.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: acmeBotAtlasID, AccountID: acmeAccountID, DeviceID: acmeDeviceID, Fence: 1, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed acme bot lease: %v", err)
	}

	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := bs.Bots().Put(globexCtx, bots.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "globex-bot", Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	// Build an isolated local hugod store + LocalHandler for default online forwarding.
	localDBPath := filepath.Join(t.TempDir(), "hugod_default_local.db")
	localRunner, err := migrate.OpenBot(ctx, localDBPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot local: %v", err)
	}
	if _, err := localRunner.Up(ctx); err != nil {
		_ = localRunner.Close()
		t.Fatalf("migrate.OpenBot local Up: %v", err)
	}
	_ = localRunner.Close()
	localStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, localDBPath, mcpskills.WithClock(clk), mcpskills.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.Open local: %v", err)
	}
	t.Cleanup(func() { _ = localStore.Close() })
	localBlobs := fakes.NewMemoryBlobs(clk)
	localSvc, err := teach.NewLocalService(teach.LocalConfig{
		Recordings:       localStore.TeachRecordings(),
		Skills:           localStore.Skills(),
		SkillRevisions:   localStore.SkillRevisions(),
		Blobs:            localBlobs,
		Tx:               localStore,
		Enforcer:         enf,
		DefaultAccountID: acmeAccountID,
		Clock:            clk,
		Logger:           logger,
	})
	if err != nil {
		t.Fatalf("teach.NewLocalService: %v", err)
	}
	localHandler, err := teach.NewLocalHandler(localSvc)
	if err != nil {
		t.Fatalf("teach.NewLocalHandler: %v", err)
	}
	localRouter := chi.NewRouter()
	localRouter.Use(botapi.WithTunnelTransport)
	localRouter.Use(teach.TunnelAccountMiddleware)
	gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

	fwd := customForwarder
	if !useCustomForwarder {
		defaultFwd := fakes.NewFakeForwarder()
		defaultFwd.RegisterDevice(acmeDeviceID, localRouter)
		fwd = defaultFwd
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      cs,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	spec := loadSpec(t)
	specRouter := newTestSpecRouter(spec)

	auditor := enforcer.NewMemoryAuditRecorder()
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          spec,
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	blobs := fakes.NewMemoryBlobs(clk)
	bus := fakes.NewMemoryBus(clk)
	memCmds := fakes.NewMemoryCommands(clk)
	var cmdsPort ports.Commands = memCmds
	if customCommands != nil {
		cmdsPort = customCommands
	}

	h, err := teach.NewHandler(teach.Config{
		Recordings:     ms.TeachRecordings(),
		Skills:         ms.Skills(),
		SkillRevisions: ms.SkillRevisions(),
		Bots:           bs.Bots(),
		Computers:      compStore.Computers(),
		BotLeases:      ds.BotLeases,
		Devices:        ds.Devices,
		Blobs:          blobs,
		Commands:       cmdsPort,
		Forwarder:      fwd,
		Bus:            bus,
		Tx:             ms,
		Enforcer:       enf,
		Auditor:        auditor,
		Clock:          clk,
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("teach.NewHandler: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	r.Use(httpx.RateLimit(httpx.RateLimitConfig{Requests: 1000, Window: time.Minute, Clock: clk}))
	gen.MountPlanned(
		r,
		teach.WrapServer(gen.Unimplemented{}, h),
		gen.WithPlannedSpec(spec),
		gen.WithPlannedMiddlewares(mw.Handler),
	)

	return &teachTestEnv{
		coreStore:  cs,
		mcpStore:   ms,
		botsStore:  bs,
		compStore:  compStore,
		devStore:   ds,
		localStore: localStore,
		localBlobs: localBlobs,
		localSvc:   localSvc,
		enforcer:   enf,
		auditor:    auditor,
		blobs:      blobs,
		bus:        bus,
		clock:      clk,
		commands:   memCmds,
		forwarder:  fwd,
		logBuf:     logBuf,
		logger:     logger,
		handler:    h,
		router:     r,
		spec:       spec,
		specRouter: specRouter,
	}
}

func loadSpec(t *testing.T) *openapi3.T {
	t.Helper()
	specPath := filepath.Join("..", "..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load openapi spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate openapi spec: %v", err)
	}
	return doc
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

func mintToken(t *testing.T, email, account string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		Now:        func() time.Time { return time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC) },
	})
	if err != nil {
		t.Fatalf("dev.MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

func (e *teachTestEnv) doJSON(t *testing.T, method, path, token string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
	}
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(raw))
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

func (e *teachTestEnv) assertOpenAPIResponse(t *testing.T, method, path string, reqBody any, rec *httptest.ResponseRecorder) {
	t.Helper()
	var reqRaw []byte
	if reqBody != nil {
		reqRaw, _ = json.Marshal(reqBody)
	}
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(reqRaw))
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	route, pathParams, err := e.specRouter.FindRoute(req)
	if err != nil {
		t.Fatalf("FindRoute(%s %s): %v", method, path, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 rec.Code,
		Header:                 rec.Header(),
		Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		t.Fatalf("OpenAPI response validation failed for %s %s (status=%d, body=%s): %v",
			method, path, rec.Code, rec.Body.String(), err)
	}
}

// TestAC1_TeachAllFourOperationsMatchOpenAPI verifies AC-1:
// Given seeded org acme, when each of the 4 operations is called as an allowed
// persona, then the status and body match the OpenAPI document.
func TestAC1_TeachAllFourOperationsMatchOpenAPI(t *testing.T) {
	env := setupTeachTestEnv(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	memberTok := mintToken(t, "member@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")

	// 1. startTeachSession (POST /api/v1/bots/{botId}/teach/sessions)
	startBody := map[string]any{
		"goal":                 "Export weekly open invoices from billing portal",
		"max_duration_seconds": 300,
		"target_mode":          "bot_browser",
		"start_url":            "https://billing.acme.test/invoices",
	}
	startPath := "/api/v1/bots/" + acmeBotAtlasID + "/teach/sessions"
	rec := env.doJSON(t, http.MethodPost, startPath, ownerTok, startBody, map[string]string{
		"Idempotency-Key": "ac1-start-1",
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("startTeachSession status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(t, http.MethodPost, startPath, startBody, rec)

	var started gen.TeachSession
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil {
		t.Fatalf("decode started session: %v", err)
	}
	if started.Id == nil || *started.Id == "" {
		t.Fatalf("expected non-empty session id")
	}
	if started.Status == nil || *started.Status != teach.StatusRecording {
		t.Fatalf("started status = %v, want recording", started.Status)
	}
	sessionID := *started.Id

	// 2. stopTeachSession (POST /api/v1/teach/sessions/{sessionId}/stop) as member
	stopBody := map[string]any{
		"reason":  "completed",
		"compile": true,
		"events": []map[string]any{
			{"kind": "navigate", "url": "https://billing.acme.test/invoices"},
			{"kind": "click", "target": "Export CSV", "selector": "button[data-testid=export-csv]"},
		},
	}
	stopPath := "/api/v1/teach/sessions/" + sessionID + "/stop"
	stopRec := env.doJSON(t, http.MethodPost, stopPath, memberTok, stopBody, map[string]string{
		"Idempotency-Key": "ac1-stop-1",
	})
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stopTeachSession status = %d, want 200; body=%s", stopRec.Code, stopRec.Body.String())
	}
	env.assertOpenAPIResponse(t, http.MethodPost, stopPath, stopBody, stopRec)

	var stopped gen.TeachSession
	if err := json.Unmarshal(stopRec.Body.Bytes(), &stopped); err != nil {
		t.Fatalf("decode stopped session: %v", err)
	}
	if stopped.Status == nil || *stopped.Status != teach.StatusDrafted {
		t.Fatalf("stopped status = %v, want drafted", stopped.Status)
	}
	if stopped.Draft == nil || stopped.Draft.SkillMd == nil || stopped.Draft.ReplayYaml == nil {
		t.Fatalf("expected compiled draft with skill_md and replay_yaml")
	}
	if !strings.Contains(*stopped.Draft.SkillMd, "## Safety and Limits") || !strings.Contains(*stopped.Draft.ReplayYaml, "fallback: guided") {
		t.Fatalf("compiled draft missing expected sections: skill_md=%q replay=%q", *stopped.Draft.SkillMd, *stopped.Draft.ReplayYaml)
	}

	// 3. getTeachDraft (GET /api/v1/teach/sessions/{sessionId}/draft) as viewer (teach:read allowed)
	draftPath := "/api/v1/teach/sessions/" + sessionID + "/draft"
	draftRec := env.doJSON(t, http.MethodGet, draftPath, viewerTok, nil, nil)
	if draftRec.Code != http.StatusOK {
		t.Fatalf("getTeachDraft status = %d, want 200; body=%s", draftRec.Code, draftRec.Body.String())
	}
	env.assertOpenAPIResponse(t, http.MethodGet, draftPath, nil, draftRec)

	var drafted gen.TeachSession
	if err := json.Unmarshal(draftRec.Body.Bytes(), &drafted); err != nil {
		t.Fatalf("decode draft session: %v", err)
	}
	if drafted.Draft == nil || drafted.Draft.StepsCount == nil || *drafted.Draft.StepsCount != 2 {
		t.Fatalf("expected draft with steps_count=2, got %+v", drafted.Draft)
	}

	// 4. saveTeachDraft (POST /api/v1/teach/sessions/{sessionId}/save) as owner
	saveBody := map[string]any{
		"name":        "export-weekly-open-invoices",
		"description": "Export weekly open invoices from billing portal",
		"enabled":     true,
		"scope":       "bot",
	}
	savePath := "/api/v1/teach/sessions/" + sessionID + "/save"
	saveRec := env.doJSON(t, http.MethodPost, savePath, ownerTok, saveBody, map[string]string{
		"Idempotency-Key": "ac1-save-1",
	})
	if saveRec.Code != http.StatusAccepted {
		t.Fatalf("saveTeachDraft status = %d, want 202; body=%s", saveRec.Code, saveRec.Body.String())
	}
	env.assertOpenAPIResponse(t, http.MethodPost, savePath, saveBody, saveRec)

	var saved gen.TeachSession
	if err := json.Unmarshal(saveRec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved session: %v", err)
	}
	if saved.Status == nil || *saved.Status != teach.StatusSaved {
		t.Fatalf("saved status = %v, want saved", saved.Status)
	}
	if saved.SkillId == nil || *saved.SkillId == "" {
		t.Fatalf("expected saved skill_id to be populated")
	}
	if saved.CommandId == nil || *saved.CommandId == "" || saved.Queued == nil || !*saved.Queued {
		t.Fatalf("expected saveTeachDraft to enqueue command with queued=true, got command_id=%v queued=%v", saved.CommandId, saved.Queued)
	}
}

// TestAC2_InvalidBodyReturns422ProblemWithPointer verifies AC-2:
// Given an invalid body, when a write is called, then the response is 422
// problem+json with a JSON pointer to the offending field.
func TestAC2_InvalidBodyReturns422ProblemWithPointer(t *testing.T) {
	env := setupTeachTestEnv(t, nil)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Start one valid session to exercise stop and save validation cases.
	startPath := "/api/v1/bots/" + acmeBotAtlasID + "/teach/sessions"
	okRec := env.doJSON(t, http.MethodPost, startPath, ownerTok, map[string]any{"goal": "Valid seed goal"}, nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("seed start status=%d body=%s", okRec.Code, okRec.Body.String())
	}
	var sess gen.TeachSession
	_ = json.Unmarshal(okRec.Body.Bytes(), &sess)
	sessionID := *sess.Id

	cases := []struct {
		name        string
		method      string
		path        string
		body        map[string]any
		wantPointer string
	}{
		{
			name:        "start missing goal",
			method:      http.MethodPost,
			path:        startPath,
			body:        map[string]any{},
			wantPointer: "/goal",
		},
		{
			name:        "start blank goal",
			method:      http.MethodPost,
			path:        startPath,
			body:        map[string]any{"goal": "   "},
			wantPointer: "/goal",
		},
		{
			name:        "start max_duration_seconds exceeds 10 minute cap",
			method:      http.MethodPost,
			path:        startPath,
			body:        map[string]any{"goal": "Valid", "max_duration_seconds": 601},
			wantPointer: "/max_duration_seconds",
		},
		{
			name:        "start invalid target_mode",
			method:      http.MethodPost,
			path:        startPath,
			body:        map[string]any{"goal": "Valid", "target_mode": "desktop_raw"},
			wantPointer: "/target_mode",
		},
		{
			name:        "start_url with embedded credentials rejected",
			method:      http.MethodPost,
			path:        startPath,
			body:        map[string]any{"goal": "Valid", "start_url": "https://user:secret@billing.acme.test"},
			wantPointer: "/start_url",
		},
		{
			name:        "start_url javascript scheme rejected",
			method:      http.MethodPost,
			path:        startPath,
			body:        map[string]any{"goal": "Valid", "start_url": "javascript:alert(1)"},
			wantPointer: "/start_url",
		},
		{
			name:        "stop invalid reason",
			method:      http.MethodPost,
			path:        "/api/v1/teach/sessions/" + sessionID + "/stop",
			body:        map[string]any{"reason": "bogus"},
			wantPointer: "/reason",
		},
		{
			name:        "stop event missing kind",
			method:      http.MethodPost,
			path:        "/api/v1/teach/sessions/" + sessionID + "/stop",
			body:        map[string]any{"events": []map[string]any{{"target": "Submit"}}},
			wantPointer: "/events/0/kind",
		},
		{
			name:        "save missing name",
			method:      http.MethodPost,
			path:        "/api/v1/teach/sessions/" + sessionID + "/save",
			body:        map[string]any{"description": "Missing skill name"},
			wantPointer: "/name",
		},
		{
			name:        "save path traversal name",
			method:      http.MethodPost,
			path:        "/api/v1/teach/sessions/" + sessionID + "/save",
			body:        map[string]any{"name": "../etc/passwd"},
			wantPointer: "/name",
		},
		{
			name:        "save invalid scope",
			method:      http.MethodPost,
			path:        "/api/v1/teach/sessions/" + sessionID + "/save",
			body:        map[string]any{"name": "invoice-export", "scope": "global"},
			wantPointer: "/scope",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.doJSON(t, tc.method, tc.path, ownerTok, tc.body, nil)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
				t.Fatalf("Content-Type = %q, want application/problem+json", ct)
			}
			env.assertOpenAPIResponse(t, tc.method, tc.path, tc.body, rec)

			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("decode problem: %v", err)
			}
			if prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("problem.code = %q, want %q", prob.Code, httpx.CodeValidationFailed)
			}
			if prob.Pointer == nil || *prob.Pointer != tc.wantPointer {
				t.Fatalf("problem.pointer = %v, want %q", prob.Pointer, tc.wantPointer)
			}
		})
	}
}

// TestAC3_OpenAPISyncImplementedAndContractCases verifies AC-3:
// All four teach operations are marked x-status: implemented with x-ticket:
// API-TEACH in api/openapi/, match api/gen/authz.gen.go, and tests/plan/cases/api/teach.yaml
// parses cleanly with contract cases for every operation and persona.
func TestAC3_OpenAPISyncImplementedAndContractCases(t *testing.T) {
	spec := loadSpec(t)

	expected := []struct {
		method string
		path   string
		opID   string
		obj    string
		act    string
	}{
		{http.MethodPost, "/api/v1/bots/{botId}/teach/sessions", "startTeachSession", "teach", "write"},
		{http.MethodPost, "/api/v1/teach/sessions/{sessionId}/stop", "stopTeachSession", "teach", "write"},
		{http.MethodGet, "/api/v1/teach/sessions/{sessionId}/draft", "getTeachDraft", "teach", "read"},
		{http.MethodPost, "/api/v1/teach/sessions/{sessionId}/save", "saveTeachDraft", "teach", "write"},
	}

	for _, exp := range expected {
		item := spec.Paths.Find(exp.path)
		if item == nil {
			t.Fatalf("OpenAPI spec missing path %s", exp.path)
		}
		op := item.GetOperation(exp.method)
		if op == nil {
			t.Fatalf("OpenAPI spec missing %s %s", exp.method, exp.path)
		}
		if op.OperationID != exp.opID {
			t.Fatalf("%s %s operationId = %q, want %q", exp.method, exp.path, op.OperationID, exp.opID)
		}
		if got, _ := op.Extensions["x-status"].(string); got != "implemented" {
			t.Fatalf("%s x-status = %q, want implemented", exp.opID, got)
		}
		if got, _ := op.Extensions["x-ticket"].(string); got != "API-TEACH" {
			t.Fatalf("%s x-ticket = %q, want API-TEACH", exp.opID, got)
		}
		authzEntry, ok := gen.LookupOperationAuthz(exp.opID)
		if !ok || gen.IsPublicOperation(exp.opID) || authzEntry.Obj != exp.obj || authzEntry.Act != exp.act {
			t.Fatalf("authz.gen.go mismatch for %s: found=%v entry=%+v", exp.opID, ok, authzEntry)
		}
	}

	// Verify tests/plan/cases/api/teach.yaml parses and covers all 4 operations.
	casesPath := filepath.Join("..", "..", "..", "..", "tests", "plan", "cases", "api", "teach.yaml")
	cases, err := apiplan.LoadCasesFile(casesPath)
	if err != nil {
		t.Fatalf("LoadCasesFile(%s): %v", casesPath, err)
	}
	seenOps := make(map[string]int)
	for _, c := range cases {
		seenOps[c.OperationID]++
	}
	for _, exp := range expected {
		if seenOps[exp.opID] < 4 {
			t.Fatalf("teach.yaml expected >=4 cases for %s (allow/deny/cross-tenant), got %d", exp.opID, seenOps[exp.opID])
		}
	}
}

// TestAC4_SeededOwnerReadTeachAllowedByCasbin verifies AC-4:
// Given seeded owner@acme.test, when it performs read on teach in org acme,
// then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_SeededOwnerReadTeachAllowedByCasbin(t *testing.T) {
	env := setupTeachTestEnv(t, nil)
	ctx := context.Background()

	// Confirm Casbin enforcer explicitly allows (user:owner, acct:acme, teach, read).
	allowed, err := env.enforcer.Enforce(ctx, enforcer.SubjectForUser(acmeOwnerID), enforcer.DomainForAccount(acmeAccountID), teach.AuthzObject, teach.AuthzActRead)
	if err != nil {
		t.Fatalf("enforcer.Enforce: %v", err)
	}
	if !allowed {
		t.Fatalf("expected Casbin to allow owner@acme.test teach:read")
	}

	// Seed a drafted teach session in acme.
	sessionID := mcpskills.NewULID()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	now := env.clock.Now().UTC()
	if err := env.mcpStore.TeachRecordings().Put(acmeCtx, mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: acmeAccountID,
		BotID:     acmeBotAtlasID,
		Goal:      "Reconcile weekly supplier invoices",
		Status:    teach.StatusDrafted,
		StartedAt: now.Add(-2 * time.Minute),
		StoppedAt: &now,
	}); err != nil {
		t.Fatalf("seed teach_recording: %v", err)
	}

	ownerTok := mintToken(t, "owner@acme.test", "acme")
	path := "/api/v1/teach/sessions/" + sessionID + "/draft"
	rec := env.doJSON(t, http.MethodGet, path, ownerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("getTeachDraft as owner@acme.test status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	env.assertOpenAPIResponse(t, http.MethodGet, path, nil, rec)

	var body gen.TeachSession
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode TeachSession: %v", err)
	}
	if body.Id == nil || *body.Id != sessionID || body.Draft == nil || body.Draft.SkillMd == nil {
		t.Fatalf("unexpected draft body: %+v", body)
	}
}

// TestAC5_ApproverDenied403AndGlobexCrossTenant404 verifies AC-5:
// Given seeded approver@acme.test without read on teach, calling getTeachDraft
// returns 403 problem+json (forbidden); and given owner@globex.test addressing
// an acme teach session or bot, the response is 404 (no existence leak).
func TestAC5_ApproverDenied403AndGlobexCrossTenant404(t *testing.T) {
	env := setupTeachTestEnv(t, nil)
	ctx := context.Background()

	// Seed a drafted acme teach session.
	sessionID := mcpskills.NewULID()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	now := env.clock.Now().UTC()
	if err := env.mcpStore.TeachRecordings().Put(acmeCtx, mcpskills.TeachRecording{
		ID:        sessionID,
		AccountID: acmeAccountID,
		BotID:     acmeBotAtlasID,
		Goal:      "Confidential Acme billing export",
		Status:    teach.StatusDrafted,
		StartedAt: now.Add(-1 * time.Minute),
		StoppedAt: &now,
	}); err != nil {
		t.Fatalf("seed acme teach_recording: %v", err)
	}

	approverTok := mintToken(t, "approver@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	// 1. approver@acme.test denied 403 on getTeachDraft (no teach:read) and writes.
	draftPath := "/api/v1/teach/sessions/" + sessionID + "/draft"
	rec := env.doJSON(t, http.MethodGet, draftPath, approverTok, nil, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("approver getTeachDraft status = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Fatalf("approver Content-Type = %q, want application/problem+json", ct)
	}
	var prob gen.Problem
	_ = json.Unmarshal(rec.Body.Bytes(), &prob)
	if prob.Code != httpx.CodeForbidden {
		t.Fatalf("approver problem.code = %q, want %q", prob.Code, httpx.CodeForbidden)
	}
	env.assertOpenAPIResponse(t, http.MethodGet, draftPath, nil, rec)

	// viewer@acme.test denied 403 on write operations (teach:write).
	startPath := "/api/v1/bots/" + acmeBotAtlasID + "/teach/sessions"
	vRec := env.doJSON(t, http.MethodPost, startPath, viewerTok, map[string]any{"goal": "Viewer write attempt"}, nil)
	if vRec.Code != http.StatusForbidden {
		t.Fatalf("viewer startTeachSession status = %d, want 403; body=%s", vRec.Code, vRec.Body.String())
	}

	// 2. owner@globex.test addressing acme teach session or bot gets 404 (no existence leak).
	crossCalls := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, draftPath, nil},
		{http.MethodPost, "/api/v1/teach/sessions/" + sessionID + "/stop", map[string]any{"reason": "completed"}},
		{http.MethodPost, "/api/v1/teach/sessions/" + sessionID + "/save", map[string]any{"name": "stolen-skill"}},
		{http.MethodPost, startPath, map[string]any{"goal": "Cross-tenant bot start"}},
	}
	for _, cc := range crossCalls {
		cRec := env.doJSON(t, cc.method, cc.path, globexTok, cc.body, nil)
		if cRec.Code != http.StatusNotFound {
			t.Fatalf("globex %s %s status = %d, want 404; body=%s", cc.method, cc.path, cRec.Code, cRec.Body.String())
		}
		if strings.Contains(cRec.Body.String(), "Confidential Acme") {
			t.Fatalf("cross-tenant 404 leaked acme goal text: %s", cRec.Body.String())
		}
		env.assertOpenAPIResponse(t, cc.method, cc.path, cc.body, cRec)
	}

	// Confirm cross-tenant refusal audit rows were recorded without target name.
	records := env.auditor.Events()
	if len(records) < len(crossCalls) {
		t.Fatalf("expected >=%d cross-tenant refusal audit records, got %d", len(crossCalls), len(records))
	}
	for _, ar := range records {
		if strings.Contains(ar.Target, "Confidential") || strings.Contains(ar.Target, "atlas") {
			t.Fatalf("refusal audit leaked target name: %+v", ar)
		}
	}

	// Confirm logs never leak caller email on auth refusals.
	if strings.Contains(env.logBuf.String(), "approver@acme.test") || strings.Contains(env.logBuf.String(), "owner@globex.test") {
		t.Fatalf("structured logs must never contain caller email on auth refusal: %s", env.logBuf.String())
	}
}

// TestAC6_VerifyStartTeachSessionSideEffectAndWireApp verifies AC-6:
// Wiring hugo-cloud App with authzenforcer.WireApp + teach.WireApp, minting a
// token for owner@acme.test, calling POST /api/v1/bots/{botId}/teach/sessions,
// confirming 2xx TeachSession body, persisted teach_recordings row, and
// api.api_teach structured log.
func TestAC6_VerifyStartTeachSessionSideEffectAndWireApp(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_verify.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath, Clock: clk, Logger: logger})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}
	if _, err := approvals.OpenGORM(cs.DB()); err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	now := clk.Now().UTC()
	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := cs.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now}); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	ownerName := "Owner Acme"
	if err := cs.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: now}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	bs, err := bots.New(cs.DB(), bots.DialectSQLite, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := bs.Bots().Put(acmeCtx, bots.Bot{
		ID: acmeBotAtlasID, AccountID: acmeAccountID, Name: "atlas", Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	ds, err := devices.NewStore(cs.DB(), devices.DialectSQLite, devices.WithClock(clk))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	if err := ds.Devices.Put(acmeCtx, devices.Device{
		ID: acmeDeviceID, AccountID: acmeAccountID, Name: "atlas-host", Kind: devices.DeviceKindDesktop, PublicKey: []byte("pk-atlas"), LastSeenAt: &now, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	if err := ds.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: acmeBotAtlasID, AccountID: acmeAccountID, DeviceID: acmeDeviceID, Fence: 1, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed bot lease: %v", err)
	}

	secrets := fakes.NewMemorySecrets()
	_ = secrets.Put(ctx, "env:SESSION_SIGNING_KEY", testSigningKeyHex)

	cloudApp, err := app.New(
		ctx,
		app.Config{
			Role: app.RoleAPI,
			Env:  "local",
		},
		app.WithClock(clk),
		app.WithSecrets(secrets),
		app.WithPlannedSpec(loadSpec(t)),
		app.WithRegistrations(
			func(a *app.App) {
				a.Logger = logger
				a.Repos.Register("core.store", cs)
			},
			enforcer.WireApp,
			teach.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	// Grant role:owner to owner@acme.test on the wired enforcer.
	rawEnf, ok := cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("expected authz.enforcer in cloudApp.Repos")
	}
	enf := rawEnf.(*enforcer.Enforcer)
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	// Attach Forwarder, Blobs, Commands, and Bus AFTER teach.WireApp to verify
	// lazy resolution on cloudApp.
	localDBPath := filepath.Join(t.TempDir(), "wireapp_local.db")
	localRunner, err := migrate.OpenBot(ctx, localDBPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot local: %v", err)
	}
	if _, err := localRunner.Up(ctx); err != nil {
		_ = localRunner.Close()
		t.Fatalf("migrate.OpenBot local Up: %v", err)
	}
	_ = localRunner.Close()
	localStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, localDBPath, mcpskills.WithClock(clk))
	if err != nil {
		t.Fatalf("mcpskills.Open local: %v", err)
	}
	t.Cleanup(func() { _ = localStore.Close() })
	localSvc, err := teach.NewLocalService(teach.LocalConfig{
		Recordings:       localStore.TeachRecordings(),
		Skills:           localStore.Skills(),
		SkillRevisions:   localStore.SkillRevisions(),
		Blobs:            fakes.NewMemoryBlobs(clk),
		Tx:               localStore,
		Enforcer:         enf,
		DefaultAccountID: acmeAccountID,
		Clock:            clk,
	})
	if err != nil {
		t.Fatalf("NewLocalService: %v", err)
	}
	localHandler, err := teach.NewLocalHandler(localSvc)
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	localRouter := chi.NewRouter()
	localRouter.Use(botapi.WithTunnelTransport)
	localRouter.Use(teach.TunnelAccountMiddleware)
	gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

	fwd := fakes.NewFakeForwarder()
	fwd.RegisterDevice(acmeDeviceID, localRouter)
	cloudApp.Forwarder = fwd
	cloudApp.Blobs = fakes.NewMemoryBlobs(clk)
	cloudApp.Commands = fakes.NewMemoryCommands(clk)
	cloudApp.Bus = fakes.NewMemoryBus(clk)

	ownerTok := mintToken(t, "owner@acme.test", "acme")
	reqBody, _ := json.Marshal(map[string]any{"goal": "Verify weekly invoice triage"})
	req := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", bytes.NewReader(reqBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("wired POST teach/sessions status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var created gen.TeachSession
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if created.Id == nil || *created.Id == "" || created.Status == nil || *created.Status != teach.StatusRecording {
		t.Fatalf("unexpected created session: %+v", created)
	}

	// Confirm side effect: teach_recordings row persisted in SQL.
	ms, err := mcpskills.NewFromGORM(mcpskills.DialectSQLite, cs.DB(), mcpskills.WithClock(clk))
	if err != nil {
		t.Fatalf("mcpskills.NewFromGORM: %v", err)
	}
	row, err := ms.TeachRecordings().Get(ports.WithAccount(ctx, acmeAccountID), *created.Id)
	if err != nil {
		t.Fatalf("expected persisted teach_recordings row %s: %v", *created.Id, err)
	}
	if row.BotID != acmeBotAtlasID || row.Status != teach.StatusRecording {
		t.Fatalf("persisted row mismatch: %+v", row)
	}

	// Confirm structured api.api_teach log emitted without secrets.
	if !strings.Contains(logBuf.String(), teach.LogEvent) {
		t.Fatalf("expected %q log event, got %s", teach.LogEvent, logBuf.String())
	}
}

// TestAC7_OfflineForward503OfflineQueueAndBotAppliers verifies AC-7 plus
// Deliverable 3 & 5:
//   - Live start/stop forwarded over tunnel return 503 bot_offline when bot is offline.
//   - Live start/stop forwarded over tunnel to hugod LocalHandler succeed when online.
//   - getTeachDraft continues to work from cloud copy while bot is offline.
//   - saveTeachDraft writes cloud rows and enqueues teach.draft.save while bot is offline (202 Accepted).
//   - Bot-side command appliers (RegisterAppliers) apply start/stop/save idempotently
//     and reject malformed/cross-tenant/conflicting commands.
//   - 10-minute recording cap transitions expired sessions cleanly.
func TestAC7_OfflineForward503OfflineQueueAndBotAppliers(t *testing.T) {
	t.Run("offline_forward_returns_503_while_read_and_save_queue_work", func(t *testing.T) {
		offlineFwd := funcForwarder{
			fn: func(http.ResponseWriter, *http.Request, string) error {
				return ports.ErrBotOffline
			},
		}
		env := setupTeachTestEnv(t, offlineFwd)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		// 1. Live startTeachSession while bot is offline -> 503 bot_offline.
		startPath := "/api/v1/bots/" + acmeBotAtlasID + "/teach/sessions"
		startRec := env.doJSON(t, http.MethodPost, startPath, ownerTok, map[string]any{"goal": "Offline live start"}, nil)
		if startRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline start status = %d, want 503; body=%s", startRec.Code, startRec.Body.String())
		}
		var prob gen.Problem
		_ = json.Unmarshal(startRec.Body.Bytes(), &prob)
		if prob.Code != httpx.CodeBotOffline {
			t.Fatalf("offline start code = %q, want %q", prob.Code, httpx.CodeBotOffline)
		}
		env.assertOpenAPIResponse(t, http.MethodPost, startPath, map[string]any{"goal": "Offline live start"}, startRec)

		// Seed a recording session + a drafted session directly in cloud store.
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		recSessionID := mcpskills.NewULID()
		draftSessionID := mcpskills.NewULID()
		now := env.clock.Now().UTC()
		_ = env.mcpStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: recSessionID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Active recording", Status: teach.StatusRecording, StartedAt: now,
		})
		_ = env.mcpStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: draftSessionID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Drafted invoice flow", Status: teach.StatusDrafted, StartedAt: now.Add(-time.Minute), StoppedAt: &now,
		})

		// 2. Live stopTeachSession while bot is offline -> 503 bot_offline.
		stopRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+recSessionID+"/stop", ownerTok, map[string]any{"reason": "completed"}, nil)
		if stopRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline stop status = %d, want 503; body=%s", stopRec.Code, stopRec.Body.String())
		}

		// 3. getTeachDraft works from cloud copy while bot is offline -> 200 OK.
		draftRec := env.doJSON(t, http.MethodGet, "/api/v1/teach/sessions/"+draftSessionID+"/draft", ownerTok, nil, nil)
		if draftRec.Code != http.StatusOK {
			t.Fatalf("offline getTeachDraft status = %d, want 200; body=%s", draftRec.Code, draftRec.Body.String())
		}

		// 4. saveTeachDraft persists skill + enqueues teach.draft.save while bot is offline -> 202 Accepted queued=true.
		savePath := "/api/v1/teach/sessions/" + draftSessionID + "/save"
		saveBody := map[string]any{"name": "offline-saved-invoice-skill"}
		saveRec := env.doJSON(t, http.MethodPost, savePath, ownerTok, saveBody, map[string]string{"Idempotency-Key": "offline-save-1"})
		if saveRec.Code != http.StatusAccepted {
			t.Fatalf("offline saveTeachDraft status = %d, want 202; body=%s", saveRec.Code, saveRec.Body.String())
		}
		env.assertOpenAPIResponse(t, http.MethodPost, savePath, saveBody, saveRec)
		var saved gen.TeachSession
		_ = json.Unmarshal(saveRec.Body.Bytes(), &saved)
		if saved.CommandId == nil || *saved.CommandId == "" || saved.Queued == nil || !*saved.Queued {
			t.Fatalf("expected queued=true and non-empty command_id on offline save, got %+v", saved)
		}

		// Verify durable command was enqueued in ports.Commands.
		pending := env.commands.List(acmeAccountID, acmeDeviceID)
		if len(pending) != 1 || pending[0].Type != teach.CmdTeachDraftSave {
			t.Fatalf("expected 1 pending %s command, got %+v", teach.CmdTeachDraftSave, pending)
		}
	})

	t.Run("online_tunnel_forward_to_hugod_local_handler_and_appliers", func(t *testing.T) {
		ctx := context.Background()
		env := setupTeachTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		// Start via cloud -> forwarded to hugod -> mirrored in cloud DB.
		startRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{
			"goal": "Submit expense report with token sk-secret-1234567890abcdef",
		}, nil)
		if startRec.Code != http.StatusOK {
			t.Fatalf("online forwarded start status=%d body=%s", startRec.Code, startRec.Body.String())
		}
		var started gen.TeachSession
		_ = json.Unmarshal(startRec.Body.Bytes(), &started)
		if strings.Contains(startRec.Body.String(), "sk-secret-1234567890abcdef") {
			t.Fatalf("secret leaked in teach session response: %s", startRec.Body.String())
		}
		sessionID := *started.Id

		// Stop via cloud -> forwarded to hugod -> compiled draft returned & mirrored.
		stopRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+sessionID+"/stop", ownerTok, map[string]any{
			"reason": "completed",
			"events": []map[string]any{
				{"kind": "click", "target": "Submit Expense"},
			},
		}, nil)
		if stopRec.Code != http.StatusOK {
			t.Fatalf("online forwarded stop status=%d body=%s", stopRec.Code, stopRec.Body.String())
		}
		var stopped gen.TeachSession
		_ = json.Unmarshal(stopRec.Body.Bytes(), &stopped)
		if stopped.Status == nil || *stopped.Status != teach.StatusDrafted || stopped.Draft == nil {
			t.Fatalf("expected forwarded drafted session, got %+v", stopped)
		}

		// Save via cloud -> enqueues teach.draft.save -> execute on hugod appliers!
		saveRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+sessionID+"/save", ownerTok, map[string]any{
			"name": "submit-expense-report",
		}, map[string]string{"Idempotency-Key": "online-save-1"})
		if saveRec.Code != http.StatusAccepted {
			t.Fatalf("save status=%d want 202; body=%s", saveRec.Code, saveRec.Body.String())
		}

		appliers := fakes.NewMemoryAppliers()
		if err := teach.RegisterAppliers(appliers, env.localSvc); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		pending := env.commands.List(acmeAccountID, acmeDeviceID)
		if len(pending) == 0 {
			t.Fatalf("expected pending command, got len=%d", len(pending))
		}
		saveCmd := pending[0]
		res, err := appliers.Apply(acmeCtx, saveCmd)
		if err != nil || res.Rejected {
			t.Fatalf("apply %s failed: res=%+v err=%v", saveCmd.Type, res, err)
		}

		// Replay same command -> idempotent hit.
		res2, err := appliers.Apply(acmeCtx, saveCmd)
		if err != nil || res2.Rejected {
			t.Fatalf("idempotent replay failed: res=%+v err=%v", res2, err)
		}

		// Cross-tenant account mismatch on applier -> rejected.
		badAcctRes, err := appliers.Apply(ports.WithAccount(ctx, globexAccountID), saveCmd)
		if err != nil || !badAcctRes.Rejected || badAcctRes.Reason != "account_mismatch" {
			t.Fatalf("expected account_mismatch rejection, got res=%+v err=%v", badAcctRes, err)
		}

		// Local hugod skill row materialized AND both SKILL.md and replay.yaml stored!
		skillsPage, err := env.localStore.Skills().List(acmeCtx, ports.ListOpts{Limit: 10})
		if err != nil || len(skillsPage.Items) != 1 || skillsPage.Items[0].Name != "submit-expense-report" {
			t.Fatalf("expected local saved skill, got %+v err=%v", skillsPage.Items, err)
		}
		revs, err := env.localStore.SkillRevisions().ListBySkill(acmeCtx, skillsPage.Items[0].ID, ports.ListOpts{Limit: 10})
		if err != nil || len(revs.Items) != 1 {
			t.Fatalf("expected 1 local skill revision, got %+v err=%v", revs.Items, err)
		}
		files := readSkillBundleFiles(t, env.localBlobs, acmeCtx, revs.Items[0].ContentRef)
		if files["SKILL.md"] == "" || files["replay.yaml"] == "" {
			t.Fatalf("expected both SKILL.md and replay.yaml in local bundle, got %+v", files)
		}
		if !strings.Contains(files["replay.yaml"], "Submit Expense") {
			t.Fatalf("expected compiled step in local bundle replay.yaml, got %q", files["replay.yaml"])
		}
	})

	t.Run("ten_minute_cap_and_idempotency_conflict", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		startPath := "/api/v1/bots/" + acmeBotAtlasID + "/teach/sessions"

		// Idempotency replay returns identical session ID.
		r1 := env.doJSON(t, http.MethodPost, startPath, ownerTok, map[string]any{"goal": "Idempotent goal"}, map[string]string{"Idempotency-Key": "idem-key-1"})
		r2 := env.doJSON(t, http.MethodPost, startPath, ownerTok, map[string]any{"goal": "Idempotent goal"}, map[string]string{"Idempotency-Key": "idem-key-1"})
		if r1.Code != http.StatusOK || r2.Code != http.StatusOK {
			t.Fatalf("expected 200 on replay, got %d and %d", r1.Code, r2.Code)
		}
		var s1, s2 gen.TeachSession
		_ = json.Unmarshal(r1.Body.Bytes(), &s1)
		_ = json.Unmarshal(r2.Body.Bytes(), &s2)
		if *s1.Id != *s2.Id {
			t.Fatalf("idempotent replay returned different ids: %s vs %s", *s1.Id, *s2.Id)
		}

		// Reusing Idempotency-Key with a different payload returns 409 conflict.
		r3 := env.doJSON(t, http.MethodPost, startPath, ownerTok, map[string]any{"goal": "Different goal"}, map[string]string{"Idempotency-Key": "idem-key-1"})
		if r3.Code != http.StatusConflict {
			t.Fatalf("expected 409 on idempotency conflict, got %d; body=%s", r3.Code, r3.Body.String())
		}

		// Advance clock past the 10-minute cap and attempt to stop -> 409 conflict + expired status.
		env.clock.Advance(11 * time.Minute)
		expRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*s1.Id+"/stop", ownerTok, map[string]any{"reason": "completed"}, nil)
		if expRec.Code != http.StatusConflict {
			t.Fatalf("expected 409 for expired session stop, got %d; body=%s", expRec.Code, expRec.Body.String())
		}
		draftRec := env.doJSON(t, http.MethodGet, "/api/v1/teach/sessions/"+*s1.Id+"/draft", ownerTok, nil, nil)
		var expSess gen.TeachSession
		_ = json.Unmarshal(draftRec.Body.Bytes(), &expSess)
		if expSess.Status == nil || *expSess.Status != teach.StatusExpired {
			t.Fatalf("expected status=expired after 10m cap, got %v", expSess.Status)
		}
	})
}

type failingCommands struct {
	err error
}

func readBlobBytes(t *testing.T, blobs ports.Blobs, ctx context.Context, ref string) []byte {
	t.Helper()
	sha := strings.TrimPrefix(strings.TrimSpace(ref), "sha256:")
	rc, _, err := blobs.Get(ctx, sha)
	if err != nil {
		t.Fatalf("blobs.Get(%q): %v", ref, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("io.ReadAll(%q): %v", ref, err)
	}
	return data
}

func readSkillBundleFiles(t *testing.T, blobs ports.Blobs, ctx context.Context, contentRef string) map[string]string {
	t.Helper()
	bundleBytes := readBlobBytes(t, blobs, ctx, contentRef)
	var manifest struct {
		Files []struct {
			Path    string `json:"path"`
			BlobSHA string `json:"blob_sha"`
		} `json:"files"`
	}
	if err := json.Unmarshal(bundleBytes, &manifest); err != nil {
		t.Fatalf("decode skill bundle manifest: %v", err)
	}
	out := make(map[string]string, len(manifest.Files))
	for _, f := range manifest.Files {
		out[f.Path] = string(readBlobBytes(t, blobs, ctx, f.BlobSHA))
	}
	return out
}

func (f failingCommands) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, f.err
}

type transientSkillRepo struct {
	ports.SkillRepo[mcpskills.Skill]
	getErr error
}

func (r transientSkillRepo) Get(ctx context.Context, id string) (mcpskills.Skill, error) {
	if r.getErr != nil {
		return mcpskills.Skill{}, r.getErr
	}
	return r.SkillRepo.Get(ctx, id)
}

// TestBugbotFindings_CloudHandlers covers Round 1 Bugbot findings #1 through #9.
func TestBugbotFindings_CloudHandlers(t *testing.T) {
	t.Run("finding1_fail_closed_authz_nil_enforcer_missing_principal_platform_op_and_audit", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ctx := context.Background()

		// Handler without Enforcer fails closed with 503.
		hNoEnf, err := teach.NewHandler(teach.Config{
			Recordings:     env.mcpStore.TeachRecordings(),
			Skills:         env.mcpStore.Skills(),
			SkillRevisions: env.mcpStore.SkillRevisions(),
			Bots:           env.botsStore.Bots(),
			Forwarder:      env.forwarder,
			Auditor:        env.auditor,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		ownerCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			AccountID: acmeAccountID,
		})
		resp, err := hNoEnf.GetTeachDraft(ownerCtx, gen.GetTeachDraftRequestObject{SessionId: "01J00000000000000000000999"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, ok := resp.(gen.GetTeachDraft503ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("nil enforcer returned %T, want 503", resp)
		}

		// Missing principal fails closed with 401.
		resp401, err := env.handler.GetTeachDraft(ports.WithAccount(ctx, acmeAccountID), gen.GetTeachDraftRequestObject{SessionId: "01J00000000000000000000999"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, ok := resp401.(gen.GetTeachDraft401ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("missing principal returned %T, want 401", resp401)
		}

		// Platform operator with empty AccountID fails closed with 403 and records refusal audit.
		beforeAudits := len(env.auditor.Events())
		platCtx := enforcer.WithPrincipal(ctx, enforcer.Principal{
			Subject: enforcer.SubjectForUser(acmeOwnerID),
		})
		respPlat, err := env.handler.GetTeachDraft(platCtx, gen.GetTeachDraftRequestObject{SessionId: "01J00000000000000000000999"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, ok := respPlat.(gen.GetTeachDraft403ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("platform operator empty AccountID returned %T, want 403", respPlat)
		}
		if len(env.auditor.Events()) <= beforeAudits {
			t.Fatalf("expected refusal audit for empty-account platform operator")
		}

		// Direct handler Casbin deny (approver) returns 403 and records refusal audit.
		beforeDeny := len(env.auditor.Events())
		approverCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeApproverID),
			AccountID: acmeAccountID,
		})
		resp403, err := env.handler.GetTeachDraft(approverCtx, gen.GetTeachDraftRequestObject{SessionId: "01J00000000000000000000999"})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, ok := resp403.(gen.GetTeachDraft403ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("approver direct handler call returned %T, want 403", resp403)
		}
		if len(env.auditor.Events()) <= beforeDeny {
			t.Fatalf("expected refusal audit on direct Casbin deny")
		}
	})

	t.Run("finding2_cross_tenant_skill_id_404_not_409_and_transient_skills_get_error", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ctx := context.Background()
		now := env.clock.Now().UTC()

		// Seed a Globex skill with known ID.
		globexSkillID := mcpskills.NewULID()
		if err := env.mcpStore.Skills().Put(ports.WithAccount(ctx, globexAccountID), mcpskills.Skill{
			ID: globexSkillID, AccountID: globexAccountID, Name: "globex-secret-skill", Description: "Globex private", Source: "teach", Revision: 1, Digest: "sha256:00", ContentRef: "blob:globex", Enabled: true,
		}); err != nil {
			t.Fatalf("seed globex skill: %v", err)
		}

		// Seed a drafted Acme teach session.
		draftID := mcpskills.NewULID()
		if err := env.mcpStore.TeachRecordings().Put(ports.WithAccount(ctx, acmeAccountID), mcpskills.TeachRecording{
			ID: draftID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Acme save test", Status: teach.StatusDrafted, StartedAt: now.Add(-time.Minute), StoppedAt: &now,
		}); err != nil {
			t.Fatalf("seed acme draft: %v", err)
		}

		beforeAudits := len(env.auditor.Events())
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		saveRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+draftID+"/save", ownerTok, map[string]any{
			"name":     "overwrite-attempt",
			"skill_id": globexSkillID,
		}, nil)
		if saveRec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant skill_id save status = %d, want 404 (not 409 oracle); body=%s", saveRec.Code, saveRec.Body.String())
		}
		if len(env.auditor.Events()) <= beforeAudits {
			t.Fatalf("expected cross-tenant refusal audit for skill_id collision")
		}

		// Transient error from skills.Get must return 500 rather than silently overwriting revision 1.
		hTransient, err := teach.NewHandler(teach.Config{
			Recordings:     env.mcpStore.TeachRecordings(),
			Skills:         transientSkillRepo{SkillRepo: env.mcpStore.Skills(), getErr: errors.New("db timeout")},
			SkillRevisions: env.mcpStore.SkillRevisions(),
			Bots:           env.botsStore.Bots(),
			Computers:      env.compStore.Computers(),
			BotLeases:      env.devStore.BotLeases,
			Devices:        env.devStore.Devices,
			Blobs:          env.blobs,
			Commands:       env.commands,
			Forwarder:      env.forwarder,
			Tx:             env.mcpStore,
			Enforcer:       env.enforcer,
			Auditor:        env.auditor,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler transient: %v", err)
		}
		ownerCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			AccountID: acmeAccountID,
		})
		rawBody := gen.SaveTeachDraftJSONRequestBody{
			"name":     "transient-check",
			"skill_id": mcpskills.NewULID(),
		}
		resp, err := hTransient.SaveTeachDraft(ownerCtx, gen.SaveTeachDraftRequestObject{SessionId: draftID, Body: &rawBody})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if _, ok := resp.(gen.SaveTeachDraft500ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("transient skills.Get error returned %T, want 500", resp)
		}
	})

	t.Run("finding3_idempotency_scoped_per_principal_and_deep_copied", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		now := env.clock.Now().UTC()

		// Seed two bots so owner and admin can each start a session with the SAME Idempotency-Key.
		secondBotID := mcpskills.NewULID()
		if err := env.botsStore.Bots().Put(ctx, bots.Bot{
			ID: secondBotID, AccountID: acmeAccountID, Name: "atlas-2", Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1,
		}); err != nil {
			t.Fatalf("seed second bot: %v", err)
		}
		if err := env.devStore.BotLeases.Put(ctx, devices.BotLease{
			BotID: secondBotID, AccountID: acmeAccountID, DeviceID: acmeDeviceID, Fence: 1, ExpiresAt: now.Add(time.Hour),
		}); err != nil {
			t.Fatalf("seed second bot lease: %v", err)
		}

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		adminTok := mintToken(t, "admin@acme.test", "acme")

		rOwner := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{"goal": "Owner goal"}, map[string]string{"Idempotency-Key": "shared-key-1"})
		if rOwner.Code != http.StatusOK {
			t.Fatalf("owner start status=%d body=%s", rOwner.Code, rOwner.Body.String())
		}
		// Admin using the exact same Idempotency-Key on a different bot/payload MUST NOT collide with owner's entry!
		rAdmin := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+secondBotID+"/teach/sessions", adminTok, map[string]any{"goal": "Admin goal"}, map[string]string{"Idempotency-Key": "shared-key-1"})
		if rAdmin.Code != http.StatusOK {
			t.Fatalf("admin start with same Idempotency-Key status=%d, want 200 (principal-scoped); body=%s", rAdmin.Code, rAdmin.Body.String())
		}
		var sOwner, sAdmin gen.TeachSession
		_ = json.Unmarshal(rOwner.Body.Bytes(), &sOwner)
		_ = json.Unmarshal(rAdmin.Body.Bytes(), &sAdmin)
		if *sOwner.Id == *sAdmin.Id {
			t.Fatalf("principals shared idempotency response id=%s", *sOwner.Id)
		}
	})

	t.Run("finding4_device_resolution_computer_device_no_unrelated_fallback_and_revoked_409", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		now := env.clock.Now().UTC()

		// 1. Bot with NO lease and NO computer MUST fail 503 bot_offline (never route to acmeDeviceID!).
		unpairedBotID := mcpskills.NewULID()
		if err := env.botsStore.Bots().Put(ctx, bots.Bot{
			ID: unpairedBotID, AccountID: acmeAccountID, Name: "unpaired", Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1,
		}); err != nil {
			t.Fatalf("seed unpaired bot: %v", err)
		}
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		unpairedRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+unpairedBotID+"/teach/sessions", ownerTok, map[string]any{"goal": "Should not route to unrelated device"}, nil)
		if unpairedRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("unpaired bot start status=%d, want 503 bot_offline; body=%s", unpairedRec.Code, unpairedRec.Body.String())
		}

		// 2. Bot with ComputerID resolves computers.Get -> comp.DeviceID (NOT raw computerID!).
		compID := mcpskills.NewULID()
		compBotID := mcpskills.NewULID()
		devIDCopy := acmeDeviceID
		if err := env.compStore.Computers().Put(ctx, computers.Computer{
			ID: compID, AccountID: acmeAccountID, DeviceID: &devIDCopy, Name: "desk-1", Provider: "host", Size: "small", State: "running", Role: "host", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed computer: %v", err)
		}
		if err := env.botsStore.Bots().Put(ctx, bots.Bot{
			ID: compBotID, AccountID: acmeAccountID, Name: "computer-backed", ComputerID: &compID, Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1,
		}); err != nil {
			t.Fatalf("seed computer-backed bot: %v", err)
		}
		compRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+compBotID+"/teach/sessions", ownerTok, map[string]any{"goal": "Computer device resolution"}, nil)
		if compRec.Code != http.StatusOK {
			t.Fatalf("computer-backed bot start status=%d, want 200; body=%s", compRec.Code, compRec.Body.String())
		}

		// 3. Explicit revoked device_id returns 409 Conflict.
		revokedDevID := mcpskills.NewULID()
		revokedAt := now.Add(-time.Minute)
		if err := env.devStore.Devices.Put(ctx, devices.Device{
			ID: revokedDevID, AccountID: acmeAccountID, Name: "revoked-host", Kind: devices.DeviceKindDesktop, PublicKey: []byte("pk-revoked"), RevokedAt: &revokedAt, CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed revoked device: %v", err)
		}
		revRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+unpairedBotID+"/teach/sessions", ownerTok, map[string]any{
			"goal":      "Attempt revoked device",
			"device_id": revokedDevID,
		}, nil)
		if revRec.Code != http.StatusConflict {
			t.Fatalf("revoked device_id status=%d, want 409; body=%s", revRec.Code, revRec.Body.String())
		}
	})

	t.Run("finding5_nil_forwarder_returns_503_and_concurrent_recording_returns_409", func(t *testing.T) {
		// Nil forwarder MUST return 503 bot_offline on Start and Stop.
		envNilFwd := setupTeachTestEnvOpts(t, nil, true, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		rNilStart := envNilFwd.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{"goal": "Offline nil forwarder"}, nil)
		if rNilStart.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil forwarder start status=%d, want 503; body=%s", rNilStart.Code, rNilStart.Body.String())
		}

		// Concurrent active recording on the same bot MUST return 409 Conflict.
		env := setupTeachTestEnv(t, nil)
		r1 := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{"goal": "First active session"}, nil)
		if r1.Code != http.StatusOK {
			t.Fatalf("first start status=%d body=%s", r1.Code, r1.Body.String())
		}
		r2 := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{"goal": "Concurrent second session"}, nil)
		if r2.Code != http.StatusConflict {
			t.Fatalf("concurrent start on same bot status=%d, want 409; body=%s", r2.Code, r2.Body.String())
		}
	})

	t.Run("finding6_compiling_409_atomic_rollback_on_enqueue_fail_and_expired_lease_queues_202", func(t *testing.T) {
		// 1. Enqueue failure rolls back skill, skill_revision, and teach_recording status inside InTx!
		envFail := setupTeachTestEnvOpts(t, nil, false, failingCommands{err: errors.New("queue unavailable")})
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		now := envFail.clock.Now().UTC()
		draftID := mcpskills.NewULID()
		if err := envFail.mcpStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: draftID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Rollback check", Status: teach.StatusDrafted, StartedAt: now.Add(-time.Minute), StoppedAt: &now,
		}); err != nil {
			t.Fatalf("seed draft: %v", err)
		}
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		failRec := envFail.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+draftID+"/save", ownerTok, map[string]any{"name": "should-rollback"}, nil)
		if failRec.Code != http.StatusInternalServerError {
			t.Fatalf("enqueue failure status=%d, want 500; body=%s", failRec.Code, failRec.Body.String())
		}
		// Recording MUST still be drafted (NOT saved), and 0 skills persisted!
		recAfter, err := envFail.mcpStore.TeachRecordings().Get(ctx, draftID)
		if err != nil {
			t.Fatalf("get recording after rollback: %v", err)
		}
		if recAfter.Status != teach.StatusDrafted {
			t.Fatalf("recording status=%q after enqueue failure, want %q (tx rollback)", recAfter.Status, teach.StatusDrafted)
		}
		skillsAfter, err := envFail.mcpStore.Skills().List(ctx, ports.ListOpts{Limit: 10})
		if err != nil || len(skillsAfter.Items) != 0 {
			t.Fatalf("expected 0 skills after rollback, got %+v err=%v", skillsAfter.Items, err)
		}

		// 2. StatusCompiling rejects SaveTeachDraft with 409.
		env := setupTeachTestEnv(t, nil)
		compilingID := mcpskills.NewULID()
		_ = env.mcpStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: compilingID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Still compiling", Status: teach.StatusCompiling, StartedAt: now.Add(-time.Minute),
		})
		compSaveRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+compilingID+"/save", ownerTok, map[string]any{"name": "compiling-skill"}, nil)
		if compSaveRec.Code != http.StatusConflict {
			t.Fatalf("save from StatusCompiling status=%d, want 409; body=%s", compSaveRec.Code, compSaveRec.Body.String())
		}

		// 3. Expired lease still preserves unrevoked device_id for offline command queueing and returns 202 Accepted!
		_ = env.devStore.BotLeases.Put(ctx, devices.BotLease{
			BotID: acmeBotAtlasID, AccountID: acmeAccountID, DeviceID: acmeDeviceID, Fence: 2, ExpiresAt: now.Add(-5 * time.Minute),
		})
		expiredLeaseDraftID := mcpskills.NewULID()
		_ = env.mcpStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: expiredLeaseDraftID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Expired lease save", Status: teach.StatusDrafted, StartedAt: now.Add(-2 * time.Minute), StoppedAt: &now,
		})
		saveExpRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+expiredLeaseDraftID+"/save", ownerTok, map[string]any{"name": "expired-lease-skill"}, nil)
		if saveExpRec.Code != http.StatusAccepted {
			t.Fatalf("save with expired lease status=%d, want 202 Accepted; body=%s", saveExpRec.Code, saveExpRec.Body.String())
		}
		pending := env.commands.List(acmeAccountID, acmeDeviceID)
		if len(pending) != 1 || pending[0].Type != teach.CmdTeachDraftSave {
			t.Fatalf("expected 1 queued teach.draft.save command for expired-lease device, got %+v", pending)
		}
	})

	t.Run("finding7_cold_replica_preserves_cap_and_forwards_stop_on_timeout", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		var stopForwarded int
		innerFwd := env.forwarder
		spyFwd := funcForwarder{
			fn: func(w http.ResponseWriter, r *http.Request, deviceID string) error {
				if strings.HasSuffix(r.URL.Path, "/stop") {
					stopForwarded++
				}
				return innerFwd.Forward(w, r, deviceID)
			},
		}

		// Start with custom 60s max_duration_seconds on replica 1.
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		startRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{
			"goal":                 "Short 60s cap",
			"max_duration_seconds": 60,
		}, nil)
		if startRec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", startRec.Code, startRec.Body.String())
		}
		var started gen.TeachSession
		_ = json.Unmarshal(startRec.Body.Bytes(), &started)
		sessionID := *started.Id

		// Construct a brand-new cold replica Handler sharing Recordings + Blobs (empty replica-local meta!).
		replica2, err := teach.NewHandler(teach.Config{
			Recordings:     env.mcpStore.TeachRecordings(),
			Skills:         env.mcpStore.Skills(),
			SkillRevisions: env.mcpStore.SkillRevisions(),
			Bots:           env.botsStore.Bots(),
			Computers:      env.compStore.Computers(),
			BotLeases:      env.devStore.BotLeases,
			Devices:        env.devStore.Devices,
			Blobs:          env.blobs,
			Commands:       env.commands,
			Forwarder:      spyFwd,
			Bus:            env.bus,
			Tx:             env.mcpStore,
			Enforcer:       env.enforcer,
			Auditor:        env.auditor,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler replica2: %v", err)
		}

		// Advance clock 90s (> 60s custom cap, < 10m default cap).
		env.clock.Advance(90 * time.Second)
		ownerCtx := enforcer.WithPrincipal(ports.WithAccount(context.Background(), acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			AccountID: acmeAccountID,
		})
		stopBody := gen.StopTeachSessionJSONRequestBody{"reason": "completed"}
		resp, err := replica2.StopTeachSession(ownerCtx, gen.StopTeachSessionRequestObject{SessionId: sessionID, Body: &stopBody})
		if err != nil {
			t.Fatalf("replica2 StopTeachSession err: %v", err)
		}
		if _, ok := resp.(gen.StopTeachSession409ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("cold replica stop past 60s cap returned %T, want 409", resp)
		}
		if stopForwarded != 1 {
			t.Fatalf("expected timeout stop forwarded to hugod to halt recorder, got stopForwarded=%d", stopForwarded)
		}
	})

	t.Run("finding8_secret_scrubbing_forwarded_draft_start_url_and_secret_name_422", func(t *testing.T) {
		// Inject a mock forwarder that returns an unsanitized draft containing secrets.
		leakySecretJWT := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
		leakyFwd := funcForwarder{
			fn: func(w http.ResponseWriter, r *http.Request, _ string) error {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				if strings.HasSuffix(r.URL.Path, "/stop") {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id":     "01J00000000000000000000888",
						"bot_id": acmeBotAtlasID,
						"status": teach.StatusDrafted,
						"goal":   "Use key hugo_sk_1234567890abcdef and ghs_1234567890abcdef1234",
						"draft": map[string]any{
							"name":        "draft-with-sk_live_1234567890abcdef",
							"description": "token " + leakySecretJWT,
							"skill_md":    "Use rk_live_1234567890abcdef and github_pat_1234567890abcdef123456",
							"replay_yaml": "steps:\n  - note: ghr_1234567890abcdef1234\n",
							"steps_count": 1,
						},
					})
					return nil
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":        "01J00000000000000000000888",
					"bot_id":    acmeBotAtlasID,
					"status":    teach.StatusRecording,
					"goal":      "Sync with hugo_sk_1234567890abcdef",
					"start_url": "https://user:pass@app.acme.test/login?token=sk_live_1234567890abcdef#jwt=" + leakySecretJWT,
				})
				return nil
			},
		}
		env := setupTeachTestEnv(t, leakyFwd)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		// Client start_url with embedded credentials is rejected 422, while query/fragment secrets
		// and forwarded start_url credentials/query/fragment are stripped before persist/return.
		startRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{
			"goal":      "Sync with hugo_sk_1234567890abcdef",
			"start_url": "https://app.acme.test/login?token=sk_live_1234567890abcdef#jwt=" + leakySecretJWT,
		}, nil)
		if startRec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", startRec.Code, startRec.Body.String())
		}
		for _, secret := range []string{"hugo_sk_1234567890abcdef", "sk_live_1234567890abcdef", "user:pass", leakySecretJWT} {
			if strings.Contains(startRec.Body.String(), secret) {
				t.Fatalf("start response leaked secret %q: %s", secret, startRec.Body.String())
			}
		}

		var started gen.TeachSession
		_ = json.Unmarshal(startRec.Body.Bytes(), &started)
		stopRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*started.Id+"/stop", ownerTok, map[string]any{"reason": "completed"}, nil)
		if stopRec.Code != http.StatusOK {
			t.Fatalf("stop status=%d body=%s", stopRec.Code, stopRec.Body.String())
		}
		for _, secret := range []string{
			"hugo_sk_1234567890abcdef",
			"sk_live_1234567890abcdef",
			"rk_live_1234567890abcdef",
			"ghs_1234567890abcdef1234",
			"ghr_1234567890abcdef1234",
			"github_pat_1234567890abcdef123456",
			leakySecretJWT,
		} {
			if strings.Contains(stopRec.Body.String(), secret) {
				t.Fatalf("stop response leaked secret %q: %s", secret, stopRec.Body.String())
			}
		}

		// Secret-bearing skill name MUST be rejected with 422 on /name.
		badNameRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*started.Id+"/save", ownerTok, map[string]any{
			"name": "my-skill-hugo_sk_1234567890abcdef",
		}, nil)
		if badNameRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("secret-bearing name status=%d, want 422; body=%s", badNameRec.Code, badNameRec.Body.String())
		}
	})

	t.Run("finding9_canonical_asyncapi_bus_events_encoded_via_EventEnvelope", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		sRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{"goal": "Event envelope check"}, nil)
		if sRec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", sRec.Code, sRec.Body.String())
		}
		var started gen.TeachSession
		_ = json.Unmarshal(sRec.Body.Bytes(), &started)
		stopRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*started.Id+"/stop", ownerTok, map[string]any{
			"reason": "completed",
			"events": []map[string]any{{"kind": "click", "target": "Run"}},
		}, nil)
		if stopRec.Code != http.StatusOK {
			t.Fatalf("stop status=%d body=%s", stopRec.Code, stopRec.Body.String())
		}
		saveRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*started.Id+"/save", ownerTok, map[string]any{"name": "event-check-skill"}, nil)
		if saveRec.Code != http.StatusAccepted {
			t.Fatalf("save status=%d body=%s", saveRec.Code, saveRec.Body.String())
		}

		for _, topic := range []string{
			string(gen.EventTypeTeachStarted),
			string(gen.EventTypeTeachStopped),
			string(gen.EventTypeTeachDrafted),
			string(gen.EventTypeSkillSaved),
		} {
			msgs := env.bus.Published(topic)
			if len(msgs) != 1 {
				t.Fatalf("topic %s count = %d, want 1", topic, len(msgs))
			}
			ev, typed, err := gen.DecodeEventEnvelope(msgs[0].Payload)
			if err != nil {
				t.Fatalf("topic %s payload failed DecodeEventEnvelope: %v", topic, err)
			}
			if typed == nil || ev.Type != topic || ev.AccountID != acmeAccountID || ev.BotID != acmeBotAtlasID {
				t.Fatalf("topic %s envelope mismatch: env=%+v typed=%T", topic, ev, typed)
			}
		}
	})
}

// TestBugbotFindings_LocalAppliers covers Round 1 Bugbot findings #10 through #13.
func TestBugbotFindings_LocalAppliers(t *testing.T) {
	t.Run("finding10_local_save_preserves_skill_md_and_replay_yaml_compiled_steps", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ctx := context.Background()

		localHandler, err := teach.NewLocalHandler(env.localSvc)
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}
		localRouter := chi.NewRouter()
		localRouter.Use(botapi.WithLoopbackTransport)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

		// Start -> Stop with 2 deterministic events -> Save (omitting skill_md/replay_yaml overrides).
		doLocal := func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
			var rdr io.Reader
			if body != nil {
				b, _ := json.Marshal(body)
				rdr = bytes.NewReader(b)
			}
			req := httptest.NewRequest(method, path, rdr)
			req.Header.Set("Content-Type", "application/json")
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			localRouter.ServeHTTP(rec, req)
			return rec
		}

		startRec := doLocal(http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", map[string]any{"goal": "Export ledger"}, nil)
		if startRec.Code != http.StatusOK {
			t.Fatalf("local start status=%d body=%s", startRec.Code, startRec.Body.String())
		}
		var started gen.TeachSession
		_ = json.Unmarshal(startRec.Body.Bytes(), &started)
		sessionID := *started.Id

		stopRec := doLocal(http.MethodPost, "/api/v1/teach/sessions/"+sessionID+"/stop", map[string]any{
			"reason": "completed",
			"events": []map[string]any{
				{"kind": "navigate", "url": "https://ledger.acme.test"},
				{"kind": "click", "target": "Download CSV"},
			},
		}, nil)
		if stopRec.Code != http.StatusOK {
			t.Fatalf("local stop status=%d body=%s", stopRec.Code, stopRec.Body.String())
		}

		saveRec := doLocal(http.MethodPost, "/api/v1/teach/sessions/"+sessionID+"/save", map[string]any{
			"name": "export-ledger-csv",
		}, nil)
		if saveRec.Code != http.StatusOK {
			t.Fatalf("local save status=%d body=%s", saveRec.Code, saveRec.Body.String())
		}
		var saved gen.TeachSession
		_ = json.Unmarshal(saveRec.Body.Bytes(), &saved)
		if saved.Draft == nil || saved.Draft.ReplayYaml == nil || !strings.Contains(*saved.Draft.ReplayYaml, "Download CSV") {
			t.Fatalf("local save lost compiled replay.yaml steps: %+v", saved.Draft)
		}

		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		revs, err := env.localStore.SkillRevisions().ListBySkill(acmeCtx, *saved.SkillId, ports.ListOpts{Limit: 10})
		if err != nil || len(revs.Items) != 1 {
			t.Fatalf("expected 1 local skill revision, got %+v err=%v", revs.Items, err)
		}
		files := readSkillBundleFiles(t, env.localBlobs, acmeCtx, revs.Items[0].ContentRef)
		if !strings.Contains(files["replay.yaml"], "Download CSV") {
			t.Fatalf("expected stored replay.yaml blob with compiled step, got %q", files["replay.yaml"])
		}
		if !strings.Contains(files["SKILL.md"], "Download CSV") || !strings.Contains(files["SKILL.md"], "## Safety and Limits") {
			t.Fatalf("expected stored compiled SKILL.md blob, got %q", files["SKILL.md"])
		}
	})

	t.Run("finding11_spoofed_headers_ignored_off_tunnel_and_casbin_enforced_fail_closed", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		localHandler, err := teach.NewLocalHandler(env.localSvc)
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}

		// 1. Loopback transport MUST ignore spoofed X-Hugo-Account / X-Hugo-Actor!
		loopbackRouter := chi.NewRouter()
		loopbackRouter.Use(botapi.WithLoopbackTransport)
		loopbackRouter.Use(teach.TunnelAccountMiddleware)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), loopbackRouter)

		b, _ := json.Marshal(map[string]any{"goal": "Loopback spoof test"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", bytes.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Hugo-Account", globexAccountID)
		req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(globexOwnerID))
		rec := httptest.NewRecorder()
		loopbackRouter.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("loopback start status=%d body=%s", rec.Code, rec.Body.String())
		}
		var started gen.TeachSession
		_ = json.Unmarshal(rec.Body.Bytes(), &started)
		// Session MUST be stored under DefaultAccountID (acmeAccountID), NOT spoofed globexAccountID!
		if _, err := env.localStore.TeachRecordings().Get(ports.WithAccount(context.Background(), acmeAccountID), *started.Id); err != nil {
			t.Fatalf("expected session in default acme account, got err=%v", err)
		}
		if _, err := env.localStore.TeachRecordings().Get(ports.WithAccount(context.Background(), globexAccountID), *started.Id); err == nil {
			t.Fatalf("spoofed X-Hugo-Account wrote session into globex account!")
		}

		// 2. Tunnel transport MUST enforce Casbin (approver -> 403) and fail closed 503 when Enforcer is nil!
		tunnelRouter := chi.NewRouter()
		tunnelRouter.Use(botapi.WithTunnelTransport)
		tunnelRouter.Use(teach.TunnelAccountMiddleware)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), tunnelRouter)

		reqDenied := httptest.NewRequest(http.MethodGet, "/api/v1/teach/sessions/"+*started.Id+"/draft", nil)
		reqDenied.Header.Set("X-Hugo-Account", acmeAccountID)
		reqDenied.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeApproverID))
		recDenied := httptest.NewRecorder()
		tunnelRouter.ServeHTTP(recDenied, reqDenied)
		if recDenied.Code != http.StatusForbidden {
			t.Fatalf("tunnel approver getTeachDraft status=%d, want 403; body=%s", recDenied.Code, recDenied.Body.String())
		}

		// Missing actor on tunnel -> 401!
		reqNoActor := httptest.NewRequest(http.MethodGet, "/api/v1/teach/sessions/"+*started.Id+"/draft", nil)
		reqNoActor.Header.Set("X-Hugo-Account", acmeAccountID)
		recNoActor := httptest.NewRecorder()
		tunnelRouter.ServeHTTP(recNoActor, reqNoActor)
		if recNoActor.Code != http.StatusUnauthorized {
			t.Fatalf("tunnel missing X-Hugo-Actor status=%d, want 401; body=%s", recNoActor.Code, recNoActor.Body.String())
		}

		// LocalService with nil Enforcer fails closed 503 on tunnel callers!
		noEnfSvc, err := teach.NewLocalService(teach.LocalConfig{
			Recordings:     env.localStore.TeachRecordings(),
			Skills:         env.localStore.Skills(),
			SkillRevisions: env.localStore.SkillRevisions(),
			Blobs:          env.localBlobs,
			Tx:             env.localStore,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewLocalService noEnf: %v", err)
		}
		noEnfHandler, _ := teach.NewLocalHandler(noEnfSvc)
		noEnfRouter := chi.NewRouter()
		noEnfRouter.Use(botapi.WithTunnelTransport)
		noEnfRouter.Use(teach.TunnelAccountMiddleware)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, noEnfHandler), noEnfRouter)

		reqNoEnf := httptest.NewRequest(http.MethodGet, "/api/v1/teach/sessions/"+*started.Id+"/draft", nil)
		reqNoEnf.Header.Set("X-Hugo-Account", acmeAccountID)
		reqNoEnf.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		recNoEnf := httptest.NewRecorder()
		noEnfRouter.ServeHTTP(recNoEnf, reqNoEnf)
		if recNoEnf.Code != http.StatusServiceUnavailable {
			t.Fatalf("tunnel with nil local enforcer status=%d, want 503; body=%s", recNoEnf.Code, recNoEnf.Body.String())
		}
	})

	t.Run("finding12_local_handler_enforces_max_duration_cap_and_concurrent_recording", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		localHandler, _ := teach.NewLocalHandler(env.localSvc)
		localRouter := chi.NewRouter()
		localRouter.Use(botapi.WithLoopbackTransport)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

		doLocal := func(method, path string, body any) *httptest.ResponseRecorder {
			b, _ := json.Marshal(body)
			req := httptest.NewRequest(method, path, bytes.NewReader(b))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			localRouter.ServeHTTP(rec, req)
			return rec
		}

		// Start with 60s max_duration_seconds.
		r1 := doLocal(http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", map[string]any{
			"goal":                 "Local cap check",
			"max_duration_seconds": 60,
		})
		if r1.Code != http.StatusOK {
			t.Fatalf("local start status=%d body=%s", r1.Code, r1.Body.String())
		}
		var s1 gen.TeachSession
		_ = json.Unmarshal(r1.Body.Bytes(), &s1)

		// Concurrent recording on same bot -> 409 Conflict.
		rConc := doLocal(http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", map[string]any{"goal": "Concurrent local"})
		if rConc.Code != http.StatusConflict {
			t.Fatalf("concurrent local start status=%d, want 409; body=%s", rConc.Code, rConc.Body.String())
		}

		// Advance clock 65s -> local StopTeachSession returns 409 and marks expired!
		env.clock.Advance(65 * time.Second)
		rStop := doLocal(http.MethodPost, "/api/v1/teach/sessions/"+*s1.Id+"/stop", map[string]any{"reason": "completed"})
		if rStop.Code != http.StatusConflict {
			t.Fatalf("expired local stop status=%d, want 409; body=%s", rStop.Code, rStop.Body.String())
		}
		recRow, err := env.localStore.TeachRecordings().Get(ports.WithAccount(context.Background(), acmeAccountID), *s1.Id)
		if err != nil || recRow.Status != teach.StatusExpired {
			t.Fatalf("expected local recording status=expired, got %+v err=%v", recRow, err)
		}
	})

	t.Run("finding13_local_http_idempotency_isolates_by_path_and_caller", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		localHandler, _ := teach.NewLocalHandler(env.localSvc)
		tunnelRouter := chi.NewRouter()
		tunnelRouter.Use(botapi.WithTunnelTransport)
		tunnelRouter.Use(teach.TunnelAccountMiddleware)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), tunnelRouter)

		doTunnel := func(method, path, actor, idemKey string, body any) *httptest.ResponseRecorder {
			b, _ := json.Marshal(body)
			req := httptest.NewRequest(method, path, bytes.NewReader(b))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-Hugo-Account", acmeAccountID)
			req.Header.Set("X-Hugo-Actor", actor)
			if idemKey != "" {
				req.Header.Set("Idempotency-Key", idemKey)
			}
			rec := httptest.NewRecorder()
			tunnelRouter.ServeHTTP(rec, req)
			return rec
		}

		// Seed two separate drafted sessions in localStore.
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		now := env.clock.Now().UTC()
		s1ID := mcpskills.NewULID()
		s2ID := mcpskills.NewULID()
		_ = env.localStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: s1ID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Session 1", Status: teach.StatusRecording, StartedAt: now,
		})
		_ = env.localStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: s2ID, AccountID: acmeAccountID, BotID: mcpskills.NewULID(), Goal: "Session 2", Status: teach.StatusRecording, StartedAt: now,
		})

		ownerSub := enforcer.SubjectForUser(acmeOwnerID)
		adminSub := enforcer.SubjectForUser(acmeAdminID)

		// Stop s1 with key "stop-k1".
		r1 := doTunnel(http.MethodPost, "/api/v1/teach/sessions/"+s1ID+"/stop", ownerSub, "stop-k1", map[string]any{"reason": "completed"})
		if r1.Code != http.StatusOK {
			t.Fatalf("stop s1 status=%d body=%s", r1.Code, r1.Body.String())
		}
		// Stop DIFFERENT session s2 with SAME key "stop-k1" and SAME body -> MUST stop s2 (not replay s1)!
		r2 := doTunnel(http.MethodPost, "/api/v1/teach/sessions/"+s2ID+"/stop", ownerSub, "stop-k1", map[string]any{"reason": "completed"})
		if r2.Code != http.StatusOK {
			t.Fatalf("stop s2 with same key status=%d body=%s", r2.Code, r2.Body.String())
		}
		var out1, out2 gen.TeachSession
		_ = json.Unmarshal(r1.Body.Bytes(), &out1)
		_ = json.Unmarshal(r2.Body.Bytes(), &out2)
		if *out1.Id != s1ID || *out2.Id != s2ID {
			t.Fatalf("path was ignored in local idempotency key: got %s and %s, want %s and %s", *out1.Id, *out2.Id, s1ID, s2ID)
		}

		// Different caller (admin) using same key on s1 with different payload MUST NOT hit owner's 409 idempotency entry (hits normal state machine 409 or independent key).
		s3ID := mcpskills.NewULID()
		_ = env.localStore.TeachRecordings().Put(ctx, mcpskills.TeachRecording{
			ID: s3ID, AccountID: acmeAccountID, BotID: mcpskills.NewULID(), Goal: "Session 3", Status: teach.StatusRecording, StartedAt: now,
		})
		rAdmin := doTunnel(http.MethodPost, "/api/v1/teach/sessions/"+s3ID+"/stop", adminSub, "stop-k1", map[string]any{"reason": "cancelled"})
		if rAdmin.Code != http.StatusOK {
			t.Fatalf("admin stop s3 with same key status=%d body=%s", rAdmin.Code, rAdmin.Body.String())
		}
	})
}

// TestBugbotRound2Findings covers all 4 Round 2 Bugbot findings.
func TestBugbotRound2Findings(t *testing.T) {
	t.Run("r2_finding1_sqlite_single_conn_wireapp_commands_and_compensating_rollback", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "r2_sqlite_max1.db")
		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("migrate.OpenBot Up: %v", err)
		}
		_ = runner.Close()

		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
		logger := slog.New(slog.NewJSONHandler(&syncBuffer{}, &slog.HandlerOptions{Level: slog.LevelInfo}))
		cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath, Clock: clk, Logger: logger})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		if err := cs.Migrate(ctx); err != nil {
			t.Fatalf("corestore.Migrate: %v", err)
		}
		sqlDB, err := cs.DB().DB()
		if err != nil {
			t.Fatalf("cs.DB().DB(): %v", err)
		}
		// Force single open connection to verify SaveTeachDraft never deadlocks
		// across mcp-skills Tx and devices.CommandRepo on SQLite!
		sqlDB.SetMaxOpenConns(1)
		if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
			t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
		}
		if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
			t.Fatalf("LoadDefault policy: %v", err)
		}
		if _, err := approvals.OpenGORM(cs.DB()); err != nil {
			t.Fatalf("approvals.OpenGORM: %v", err)
		}

		now := clk.Now().UTC()
		_ = cs.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now})
		ownerName := "Owner Acme"
		_ = cs.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: now})

		bs, _ := bots.New(cs.DB(), bots.DialectSQLite, bots.WithClock(clk))
		ds, _ := devices.NewStore(cs.DB(), devices.DialectSQLite, devices.WithClock(clk))
		ms, _ := mcpskills.NewFromGORM(mcpskills.DialectSQLite, cs.DB(), mcpskills.WithClock(clk))

		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		_ = bs.Bots().Put(acmeCtx, bots.Bot{ID: acmeBotAtlasID, AccountID: acmeAccountID, Name: "atlas", Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1})
		_ = ds.Devices.Put(acmeCtx, devices.Device{ID: acmeDeviceID, AccountID: acmeAccountID, Name: "atlas-host", Kind: devices.DeviceKindDesktop, PublicKey: []byte("pk"), LastSeenAt: &now, CreatedAt: now})
		_ = ds.BotLeases.Put(acmeCtx, devices.BotLease{BotID: acmeBotAtlasID, AccountID: acmeAccountID, DeviceID: acmeDeviceID, Fence: 1, ExpiresAt: now.Add(time.Hour)})

		draftID := mcpskills.NewULID()
		_ = ms.TeachRecordings().Put(acmeCtx, mcpskills.TeachRecording{
			ID: draftID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "SQLite durable queue check", Status: teach.StatusDrafted, StartedAt: now.Add(-time.Minute), StoppedAt: &now,
		})

		secrets := fakes.NewMemorySecrets()
		_ = secrets.Put(ctx, "env:SESSION_SIGNING_KEY", testSigningKeyHex)

		// Notice cloudApp.Commands is left nil: WireApp MUST wire durable
		// lease.NewCommandAdapter(ds.Commands) even on SQLite!
		cloudApp, err := app.New(
			ctx,
			app.Config{Role: app.RoleAPI, Env: "local"},
			app.WithClock(clk),
			app.WithSecrets(secrets),
			app.WithPlannedSpec(loadSpec(t)),
			app.WithRegistrations(
				func(a *app.App) {
					a.Logger = logger
					a.Repos.Register("core.store", cs)
				},
				enforcer.WireApp,
				teach.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

		rawEnf, _ := cloudApp.Repos.Lookup("authz.enforcer")
		enf := rawEnf.(*enforcer.Enforcer)
		_, _ = enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID))

		ownerTok := mintToken(t, "owner@acme.test", "acme")
		bodyBytes, _ := json.Marshal(map[string]any{"name": "sqlite-durable-skill"})
		req := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/teach/sessions/"+draftID+"/save", bytes.NewReader(bodyBytes))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)

		if rec.Code != http.StatusAccepted {
			t.Fatalf("SQLite WireApp saveTeachDraft status = %d, want 202 Accepted; body=%s", rec.Code, rec.Body.String())
		}
		var saved gen.TeachSession
		_ = json.Unmarshal(rec.Body.Bytes(), &saved)
		if saved.Queued == nil || !*saved.Queued || saved.CommandId == nil || *saved.CommandId == "" {
			t.Fatalf("expected queued=true and non-empty command_id on SQLite WireApp, got %+v", saved)
		}
		pending, err := ds.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
		if err != nil || len(pending) != 1 || pending[0].Type != teach.CmdTeachDraftSave {
			t.Fatalf("expected 1 durable SQLite command in devices.Commands, got %+v err=%v", pending, err)
		}

		// Compensating rollback test on existing skill update (rev 1 -> failed rev 2):
		// verify skills row reverts to rev 1, rev 2 is deleted, and recording reverts to drafted!
		envFail := setupTeachTestEnvOpts(t, nil, false, failingCommands{err: errors.New("queue down")})
		fNow := envFail.clock.Now().UTC()
		existingSkillID := mcpskills.NewULID()
		_ = envFail.mcpStore.Skills().Put(acmeCtx, mcpskills.Skill{
			ID: existingSkillID, AccountID: acmeAccountID, Name: "orig-skill-name", Description: "orig desc", Source: "teach", Revision: 1, Digest: "sha256:orig", ContentRef: "sha256:orig", Enabled: true,
		})
		_ = envFail.mcpStore.SkillRevisions().Put(acmeCtx, mcpskills.SkillRevision{
			SkillID: existingSkillID, Revision: 1, AccountID: acmeAccountID, Digest: "sha256:orig", ContentRef: "sha256:orig", Author: "owner", CreatedAt: fNow.Add(-time.Hour),
		})
		updDraftID := mcpskills.NewULID()
		_ = envFail.mcpStore.TeachRecordings().Put(acmeCtx, mcpskills.TeachRecording{
			ID: updDraftID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Update skill rollback", Status: teach.StatusDrafted, StartedAt: fNow.Add(-time.Minute), StoppedAt: &fNow,
		})

		failRec := envFail.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+updDraftID+"/save", ownerTok, map[string]any{
			"name":     "mutated-skill-name",
			"skill_id": existingSkillID,
		}, nil)
		if failRec.Code != http.StatusInternalServerError {
			t.Fatalf("expected 500 on enqueue failure, got %d; body=%s", failRec.Code, failRec.Body.String())
		}
		skAfter, err := envFail.mcpStore.Skills().Get(acmeCtx, existingSkillID)
		if err != nil || skAfter.Revision != 1 || skAfter.Name != "orig-skill-name" {
			t.Fatalf("expected compensating rollback to restore skill rev 1, got %+v err=%v", skAfter, err)
		}
		revsAfter, err := envFail.mcpStore.SkillRevisions().ListBySkill(acmeCtx, existingSkillID, ports.ListOpts{Limit: 10})
		if err != nil || len(revsAfter.Items) != 1 || revsAfter.Items[0].Revision != 1 {
			t.Fatalf("expected rev 2 deleted and rev 1 preserved, got %+v err=%v", revsAfter.Items, err)
		}
		recAfter, err := envFail.mcpStore.TeachRecordings().Get(acmeCtx, updDraftID)
		if err != nil || recAfter.Status != teach.StatusDrafted || recAfter.SkillID != nil {
			t.Fatalf("expected recording restored to drafted with nil skill_id, got %+v err=%v", recAfter, err)
		}
	})

	t.Run("r2_finding2_teach_stopped_event_status_matches_asyncapi_enum", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		startPath := "/api/v1/bots/" + acmeBotAtlasID + "/teach/sessions"

		cases := []struct {
			name        string
			stopBody    map[string]any
			wantStatus  string
			wantRecStat string
		}{
			{
				name:        "completed_compiled_drafted_maps_to_stopped",
				stopBody:    map[string]any{"reason": "completed", "compile": true},
				wantStatus:  "stopped",
				wantRecStat: teach.StatusDrafted,
			},
			{
				name:        "completed_uncompiled_compiling_maps_to_stopped",
				stopBody:    map[string]any{"reason": "completed", "compile": false},
				wantStatus:  "stopped",
				wantRecStat: teach.StatusCompiling,
			},
			{
				name:        "cancelled_maps_to_cancelled",
				stopBody:    map[string]any{"reason": "cancelled", "compile": false},
				wantStatus:  "cancelled",
				wantRecStat: teach.StatusExpired,
			},
			{
				name:        "timeout_maps_to_expired",
				stopBody:    map[string]any{"reason": "timeout", "compile": false},
				wantStatus:  "expired",
				wantRecStat: teach.StatusExpired,
			},
		}

		for i, tc := range cases {
			sRec := env.doJSON(t, http.MethodPost, startPath, ownerTok, map[string]any{"goal": "Enum case " + tc.name}, nil)
			if sRec.Code != http.StatusOK {
				t.Fatalf("%s start status=%d body=%s", tc.name, sRec.Code, sRec.Body.String())
			}
			var started gen.TeachSession
			_ = json.Unmarshal(sRec.Body.Bytes(), &started)

			stopRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*started.Id+"/stop", ownerTok, tc.stopBody, nil)
			if stopRec.Code != http.StatusOK {
				t.Fatalf("%s stop status=%d body=%s", tc.name, stopRec.Code, stopRec.Body.String())
			}
			var stopped gen.TeachSession
			_ = json.Unmarshal(stopRec.Body.Bytes(), &stopped)
			if deref := stopped.Status; deref == nil || *deref != tc.wantRecStat {
				t.Fatalf("%s recording status = %v, want %q", tc.name, deref, tc.wantRecStat)
			}

			msgs := env.bus.Published(string(gen.EventTypeTeachStopped))
			if len(msgs) != i+1 {
				t.Fatalf("%s published count = %d, want %d", tc.name, len(msgs), i+1)
			}
			_, typed, err := gen.DecodeEventEnvelope(msgs[i].Payload)
			if err != nil {
				t.Fatalf("%s DecodeEventEnvelope: %v", tc.name, err)
			}
			ev, ok := typed.(*gen.TeachStoppedEvent)
			if !ok {
				t.Fatalf("%s decoded type %T, want *gen.TeachStoppedEvent", tc.name, typed)
			}
			if ev.Status != tc.wantStatus {
				t.Fatalf("%s TeachStoppedEvent.Status = %q, want AsyncAPI enum value %q", tc.name, ev.Status, tc.wantStatus)
			}
		}
	})

	t.Run("r2_finding3_timeout_stop_expires_lagging_hugod_session_and_applier", func(t *testing.T) {
		ctx := context.Background()
		t0 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)

		// Build a hugod LocalService with an independent clock that lags behind cloud!
		localDBPath := filepath.Join(t.TempDir(), "lagging_hugod.db")
		localRunner, err := migrate.OpenBot(ctx, localDBPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot local: %v", err)
		}
		_, _ = localRunner.Up(ctx)
		_ = localRunner.Close()
		localStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, localDBPath)
		if err != nil {
			t.Fatalf("mcpskills.Open local: %v", err)
		}
		t.Cleanup(func() { _ = localStore.Close() })

		localClock := fakes.NewFakeClock(t0)
		env := setupTeachTestEnv(t, nil)

		localSvc, err := teach.NewLocalService(teach.LocalConfig{
			Recordings:       localStore.TeachRecordings(),
			Skills:           localStore.Skills(),
			SkillRevisions:   localStore.SkillRevisions(),
			Blobs:            fakes.NewMemoryBlobs(localClock),
			Tx:               localStore,
			Enforcer:         env.enforcer,
			DefaultAccountID: acmeAccountID,
			Clock:            localClock,
		})
		if err != nil {
			t.Fatalf("NewLocalService: %v", err)
		}
		localHandler, _ := teach.NewLocalHandler(localSvc)
		localRouter := chi.NewRouter()
		localRouter.Use(botapi.WithTunnelTransport)
		localRouter.Use(teach.TunnelAccountMiddleware)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

		lagFwd := fakes.NewFakeForwarder()
		lagFwd.RegisterDevice(acmeDeviceID, localRouter)

		// Wire cloud handler sharing env stores but pointing to lagFwd.
		cloudH, err := teach.NewHandler(teach.Config{
			Recordings:     env.mcpStore.TeachRecordings(),
			Skills:         env.mcpStore.Skills(),
			SkillRevisions: env.mcpStore.SkillRevisions(),
			Bots:           env.botsStore.Bots(),
			Computers:      env.compStore.Computers(),
			BotLeases:      env.devStore.BotLeases,
			Devices:        env.devStore.Devices,
			Blobs:          env.blobs,
			Commands:       env.commands,
			Forwarder:      lagFwd,
			Bus:            env.bus,
			Tx:             env.mcpStore,
			Enforcer:       env.enforcer,
			Auditor:        env.auditor,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		ownerCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			AccountID: acmeAccountID,
		})
		startBody := gen.StartTeachSessionJSONRequestBody{
			"goal":                 "Clock skew timeout test",
			"max_duration_seconds": 60,
		}
		startResp, err := cloudH.StartTeachSession(ownerCtx, gen.StartTeachSessionRequestObject{BotId: acmeBotAtlasID, Body: &startBody})
		if err != nil {
			t.Fatalf("StartTeachSession err: %v", err)
		}
		okStart, ok := startResp.(gen.StartTeachSession200JSONResponse)
		if !ok {
			t.Fatalf("StartTeachSession returned %T, want 200", startResp)
		}
		sessionID := *okStart.Body.Id

		// Advance cloud clock to +65s (> 60s cap) while hugod clock only advances to +55s (< 60s cap)!
		env.clock.Advance(65 * time.Second)
		localClock.Advance(55 * time.Second)

		stopBody := gen.StopTeachSessionJSONRequestBody{"reason": "completed"}
		stopResp, err := cloudH.StopTeachSession(ownerCtx, gen.StopTeachSessionRequestObject{SessionId: sessionID, Body: &stopBody})
		if err != nil {
			t.Fatalf("StopTeachSession err: %v", err)
		}
		if _, ok := stopResp.(gen.StopTeachSession409ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("expected 409 expired on cloud, got %T", stopResp)
		}

		// Verify hugod local recording transitioned to StatusExpired (NOT StatusCompiling)!
		localRec, err := localStore.TeachRecordings().Get(ports.WithAccount(ctx, acmeAccountID), sessionID)
		if err != nil {
			t.Fatalf("load lagging hugod recording: %v", err)
		}
		if localRec.Status != teach.StatusExpired {
			t.Fatalf("lagging hugod recording status = %q, want %q", localRec.Status, teach.StatusExpired)
		}

		// Also verify applyStopCommand with reason="timeout", compile=false expires cleanly.
		appliers := fakes.NewMemoryAppliers()
		if err := teach.RegisterAppliers(appliers, localSvc); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		cmdSessionID := mcpskills.NewULID()
		_ = localStore.TeachRecordings().Put(ports.WithAccount(ctx, acmeAccountID), mcpskills.TeachRecording{
			ID: cmdSessionID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Applier timeout test", Status: teach.StatusRecording, StartedAt: localClock.Now().UTC(),
		})
		compileFalse := false
		cmdPayload, _ := json.Marshal(teach.StopSessionCommand{
			SessionID: cmdSessionID,
			Reason:    "timeout",
			Compile:   &compileFalse,
		})
		res, err := appliers.Apply(ports.WithAccount(ctx, acmeAccountID), ports.Command{
			AccountID: acmeAccountID,
			DeviceID:  acmeDeviceID,
			CSeq:      1,
			Type:      teach.CmdTeachSessionStop,
			Payload:   cmdPayload,
		})
		if err != nil || res.Rejected {
			t.Fatalf("apply timeout stop command failed: res=%+v err=%v", res, err)
		}
		cmdRec, err := localStore.TeachRecordings().Get(ports.WithAccount(ctx, acmeAccountID), cmdSessionID)
		if err != nil || cmdRec.Status != teach.StatusExpired {
			t.Fatalf("applier timeout stop status = %q, want %q (err=%v)", cmdRec.Status, teach.StatusExpired, err)
		}
	})

	t.Run("r2_finding4_stop_preserves_caller_and_bot_events_ref_without_inline_events", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		// Subcase A: Caller provides events_ref without inline events -> Stop AND Save preserve it!
		envA := setupTeachTestEnv(t, nil)
		startA := envA.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{"goal": "Caller events_ref check"}, nil)
		var startedA gen.TeachSession
		_ = json.Unmarshal(startA.Body.Bytes(), &startedA)
		callerRef := "sha256:caller-supplied-events-ref-123456"

		stopA := envA.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*startedA.Id+"/stop", ownerTok, map[string]any{
			"reason":     "completed",
			"events_ref": callerRef,
		}, nil)
		if stopA.Code != http.StatusOK {
			t.Fatalf("stopA status=%d body=%s", stopA.Code, stopA.Body.String())
		}
		var stoppedA gen.TeachSession
		_ = json.Unmarshal(stopA.Body.Bytes(), &stoppedA)
		if stoppedA.EventsRef == nil || *stoppedA.EventsRef != callerRef {
			t.Fatalf("stopA response EventsRef = %v, want %q", stoppedA.EventsRef, callerRef)
		}
		recA, err := envA.mcpStore.TeachRecordings().Get(ctx, *startedA.Id)
		if err != nil || recA.EventsRef == nil || *recA.EventsRef != callerRef {
			t.Fatalf("stopA persisted rec.EventsRef = %v, want %q (err=%v)", recA.EventsRef, callerRef, err)
		}

		// SaveTeachDraft must also preserve callerRef when meta.events is empty!
		saveA := envA.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+*startedA.Id+"/save", ownerTok, map[string]any{"name": "preserve-ref-skill"}, nil)
		if saveA.Code != http.StatusAccepted {
			t.Fatalf("saveA status=%d body=%s", saveA.Code, saveA.Body.String())
		}
		recASaved, err := envA.mcpStore.TeachRecordings().Get(ctx, *startedA.Id)
		if err != nil || recASaved.EventsRef == nil || *recASaved.EventsRef != callerRef {
			t.Fatalf("saveA clobbered rec.EventsRef = %v, want %q (err=%v)", recASaved.EventsRef, callerRef, err)
		}

		// Subcase B: Bot (hugod) returns its own EventsRef without inline events from caller -> preserved!
		botRef := "sha256:bot-recorded-events-ref-999999"
		botSessionID := mcpskills.NewULID()
		botFwd := funcForwarder{
			fn: func(w http.ResponseWriter, r *http.Request, _ string) error {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				if strings.HasSuffix(r.URL.Path, "/stop") {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"id":         botSessionID,
						"bot_id":     acmeBotAtlasID,
						"status":     teach.StatusDrafted,
						"goal":       "Bot events_ref check",
						"events_ref": botRef,
						"draft": map[string]any{
							"name":        "bot-draft",
							"description": "Compiled on bot",
							"skill_md":    "# bot-draft\n",
							"replay_yaml": "steps: []\n",
							"steps_count": 3,
						},
					})
					return nil
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":     botSessionID,
					"bot_id": acmeBotAtlasID,
					"status": teach.StatusRecording,
					"goal":   "Bot events_ref check",
				})
				return nil
			},
		}
		envB := setupTeachTestEnv(t, botFwd)
		startB := envB.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{"goal": "Bot events_ref check"}, nil)
		if startB.Code != http.StatusOK {
			t.Fatalf("startB status=%d body=%s", startB.Code, startB.Body.String())
		}
		stopB := envB.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+botSessionID+"/stop", ownerTok, map[string]any{"reason": "completed"}, nil)
		if stopB.Code != http.StatusOK {
			t.Fatalf("stopB status=%d body=%s", stopB.Code, stopB.Body.String())
		}
		var stoppedB gen.TeachSession
		_ = json.Unmarshal(stopB.Body.Bytes(), &stoppedB)
		if stoppedB.EventsRef == nil || *stoppedB.EventsRef != botRef {
			t.Fatalf("stopB response EventsRef = %v, want %q", stoppedB.EventsRef, botRef)
		}
		recB, err := envB.mcpStore.TeachRecordings().Get(ctx, botSessionID)
		if err != nil || recB.EventsRef == nil || *recB.EventsRef != botRef {
			t.Fatalf("stopB persisted rec.EventsRef = %v, want %q (err=%v)", recB.EventsRef, botRef, err)
		}
	})
}

// TestBugbotRound3_FreshReplicaArtifactSyncWithoutInlineEvents verifies that
// cloud-managed teachArtifact refs written on StartTeachSession are refreshed
// by StopTeachSession and SaveTeachDraft even when meta.events is empty and no
// external events_ref is supplied, so cold replicas / evicted caches observe
// the latest compiled and saved drafts.
func TestBugbotRound3_FreshReplicaArtifactSyncWithoutInlineEvents(t *testing.T) {
	env := setupTeachTestEnv(t, nil)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	ownerCtx := enforcer.WithPrincipal(acmeCtx, enforcer.Principal{
		Subject:   enforcer.SubjectForUser(acmeOwnerID),
		AccountID: acmeAccountID,
	})

	newColdReplica := func() *teach.Handler {
		h, err := teach.NewHandler(teach.Config{
			Recordings:     env.mcpStore.TeachRecordings(),
			Skills:         env.mcpStore.Skills(),
			SkillRevisions: env.mcpStore.SkillRevisions(),
			Bots:           env.botsStore.Bots(),
			Computers:      env.compStore.Computers(),
			BotLeases:      env.devStore.BotLeases,
			Devices:        env.devStore.Devices,
			Blobs:          env.blobs,
			Commands:       env.commands,
			Forwarder:      env.forwarder,
			Bus:            env.bus,
			Tx:             env.mcpStore,
			Enforcer:       env.enforcer,
			Auditor:        env.auditor,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler cold replica: %v", err)
		}
		return h
	}

	// 1. StartTeachSession writes the initial cloud-owned nil-draft teachArtifact.
	startRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{
		"goal":                 "Export daily ERP orders",
		"max_duration_seconds": 180,
		"start_url":            "https://erp.acme.test/orders",
	}, nil)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	var started gen.TeachSession
	_ = json.Unmarshal(startRec.Body.Bytes(), &started)
	sessionID := *started.Id
	startRow, err := env.mcpStore.TeachRecordings().Get(acmeCtx, sessionID)
	if err != nil || startRow.EventsRef == nil || *startRow.EventsRef == "" {
		t.Fatalf("expected cloud start artifact ref, got %+v err=%v", startRow, err)
	}
	startArtifactRef := *startRow.EventsRef

	// 2. StopTeachSession WITHOUT inline events and WITHOUT external events_ref
	//    must advance rec.EventsRef from the stale nil-draft start artifact.
	stopRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+sessionID+"/stop", ownerTok, map[string]any{
		"reason":  "completed",
		"compile": true,
	}, nil)
	if stopRec.Code != http.StatusOK {
		t.Fatalf("stop status=%d body=%s", stopRec.Code, stopRec.Body.String())
	}
	stopRow, err := env.mcpStore.TeachRecordings().Get(acmeCtx, sessionID)
	if err != nil || stopRow.EventsRef == nil || *stopRow.EventsRef == "" {
		t.Fatalf("expected updated cloud stop artifact ref, got %+v err=%v", stopRow, err)
	}
	if *stopRow.EventsRef == startArtifactRef {
		t.Fatalf("StopTeachSession left stale nil-draft start artifact ref %q unchanged", startArtifactRef)
	}
	stopArtifactRef := *stopRow.EventsRef

	// Fresh cold replica #1 reads GetTeachDraft after StopTeachSession.
	cold1Resp, err := newColdReplica().GetTeachDraft(ownerCtx, gen.GetTeachDraftRequestObject{SessionId: sessionID})
	if err != nil {
		t.Fatalf("cold1 GetTeachDraft err: %v", err)
	}
	cold1OK, ok := cold1Resp.(gen.GetTeachDraft200JSONResponse)
	if !ok {
		t.Fatalf("cold1 GetTeachDraft returned %T, want 200", cold1Resp)
	}
	if cold1OK.Body.MaxDurationSeconds == nil || *cold1OK.Body.MaxDurationSeconds != 180 {
		t.Fatalf("cold1 lost max_duration_seconds: got %v, want 180", cold1OK.Body.MaxDurationSeconds)
	}
	if cold1OK.Body.Draft == nil || cold1OK.Body.Draft.SkillMd == nil || !strings.Contains(*cold1OK.Body.Draft.SkillMd, "Export daily ERP orders") {
		t.Fatalf("cold1 did not load compiled draft from cloud teachArtifact: %+v", cold1OK.Body.Draft)
	}

	// 3. SaveTeachDraft with edited draft fields (still no inline meta.events)
	//    must write a fresh cloud teachArtifact and update rec.EventsRef.
	customSkillMD := "# custom-erp-orders\n\n## Purpose\nCustom edited ERP order export workflow\n"
	customReplay := "version: 1\nfallback: guided\nsteps:\n  - kind: custom_erp_step\n"
	saveRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+sessionID+"/save", ownerTok, map[string]any{
		"name":        "custom-erp-orders",
		"description": "Edited ERP order export",
		"skill_md":    customSkillMD,
		"replay_yaml": customReplay,
		"enabled":     true,
	}, nil)
	if saveRec.Code != http.StatusAccepted {
		t.Fatalf("save status=%d body=%s", saveRec.Code, saveRec.Body.String())
	}
	saveRow, err := env.mcpStore.TeachRecordings().Get(acmeCtx, sessionID)
	if err != nil || saveRow.EventsRef == nil || *saveRow.EventsRef == "" {
		t.Fatalf("expected updated cloud save artifact ref, got %+v err=%v", saveRow, err)
	}
	if *saveRow.EventsRef == stopArtifactRef || *saveRow.EventsRef == startArtifactRef {
		t.Fatalf("SaveTeachDraft left stale artifact ref %q unchanged", *saveRow.EventsRef)
	}

	// 4. Fresh cold replica #2 (evicted cache) reads GetTeachDraft after SaveTeachDraft
	//    and MUST observe the exact edited/saved draft rather than a stale artifact!
	cold2Resp, err := newColdReplica().GetTeachDraft(ownerCtx, gen.GetTeachDraftRequestObject{SessionId: sessionID})
	if err != nil {
		t.Fatalf("cold2 GetTeachDraft err: %v", err)
	}
	cold2OK, ok := cold2Resp.(gen.GetTeachDraft200JSONResponse)
	if !ok {
		t.Fatalf("cold2 GetTeachDraft returned %T, want 200", cold2Resp)
	}
	if cold2OK.Body.Draft == nil {
		t.Fatalf("cold2 expected saved draft, got nil")
	}
	if cold2OK.Body.Draft.Name == nil || *cold2OK.Body.Draft.Name != "custom-erp-orders" {
		t.Fatalf("cold2 draft name = %v, want custom-erp-orders", cold2OK.Body.Draft.Name)
	}
	if cold2OK.Body.Draft.Description == nil || *cold2OK.Body.Draft.Description != "Edited ERP order export" {
		t.Fatalf("cold2 draft description = %v, want Edited ERP order export", cold2OK.Body.Draft.Description)
	}
	if cold2OK.Body.Draft.SkillMd == nil || *cold2OK.Body.Draft.SkillMd != customSkillMD {
		t.Fatalf("cold2 draft skill_md = %v, want %q", cold2OK.Body.Draft.SkillMd, customSkillMD)
	}
	if cold2OK.Body.Draft.ReplayYaml == nil || *cold2OK.Body.Draft.ReplayYaml != customReplay {
		t.Fatalf("cold2 draft replay_yaml = %v, want %q", cold2OK.Body.Draft.ReplayYaml, customReplay)
	}
	if cold2OK.Body.MaxDurationSeconds == nil || *cold2OK.Body.MaxDurationSeconds != 180 {
		t.Fatalf("cold2 lost max_duration_seconds: got %v, want 180", cold2OK.Body.MaxDurationSeconds)
	}
}

// TestBugbotRound4Findings covers the 2 Round 4 Bugbot findings.
func TestBugbotRound4Findings(t *testing.T) {
	t.Run("r4_finding1_external_json_blob_in_ports_blobs_not_clobbered_on_save", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ctx := context.Background()
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		ownerCtx := enforcer.WithPrincipal(acmeCtx, enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			AccountID: acmeAccountID,
		})

		// Put a genuine external JSON events blob (with version=1 and events,
		// but WITHOUT cloud_managed=true) directly into ports.Blobs!
		extPayload := []byte(`{"version":1,"events":[{"kind":"click","target":"Approve Wire"}]}`)
		info, err := env.blobs.Put(acmeCtx, bytes.NewReader(extPayload), "application/json")
		if err != nil {
			t.Fatalf("blobs.Put external json: %v", err)
		}
		extRef := "sha256:" + info.SHA256

		startRec := env.doJSON(t, http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", ownerTok, map[string]any{
			"goal": "Preserve external JSON blob in ports.Blobs",
		}, nil)
		if startRec.Code != http.StatusOK {
			t.Fatalf("start status=%d body=%s", startRec.Code, startRec.Body.String())
		}
		var started gen.TeachSession
		_ = json.Unmarshal(startRec.Body.Bytes(), &started)
		sessionID := *started.Id

		// Stop passing the external events_ref (no inline events).
		stopRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+sessionID+"/stop", ownerTok, map[string]any{
			"reason":     "completed",
			"events_ref": extRef,
		}, nil)
		if stopRec.Code != http.StatusOK {
			t.Fatalf("stop status=%d body=%s", stopRec.Code, stopRec.Body.String())
		}
		var stopped gen.TeachSession
		_ = json.Unmarshal(stopRec.Body.Bytes(), &stopped)
		if stopped.EventsRef == nil || *stopped.EventsRef != extRef {
			t.Fatalf("stop response EventsRef = %v, want %q", stopped.EventsRef, extRef)
		}

		// Save on a brand-new cold replica (empty in-memory meta) so
		// loadSessionState reads extRef from env.blobs. Must NOT clobber extRef!
		coldReplica, err := teach.NewHandler(teach.Config{
			Recordings:     env.mcpStore.TeachRecordings(),
			Skills:         env.mcpStore.Skills(),
			SkillRevisions: env.mcpStore.SkillRevisions(),
			Bots:           env.botsStore.Bots(),
			Computers:      env.compStore.Computers(),
			BotLeases:      env.devStore.BotLeases,
			Devices:        env.devStore.Devices,
			Blobs:          env.blobs,
			Commands:       env.commands,
			Forwarder:      env.forwarder,
			Bus:            env.bus,
			Tx:             env.mcpStore,
			Enforcer:       env.enforcer,
			Auditor:        env.auditor,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler coldReplica: %v", err)
		}
		saveBody := gen.SaveTeachDraftJSONRequestBody{
			"name":        "external-blob-preserved-skill",
			"description": "Must keep external events_ref",
		}
		saveResp, err := coldReplica.SaveTeachDraft(ownerCtx, gen.SaveTeachDraftRequestObject{SessionId: sessionID, Body: &saveBody})
		if err != nil {
			t.Fatalf("coldReplica SaveTeachDraft err: %v", err)
		}
		save202, ok := saveResp.(gen.SaveTeachDraft202JSONResponse)
		if !ok {
			t.Fatalf("coldReplica SaveTeachDraft returned %T, want 202", saveResp)
		}
		if save202.Body.EventsRef == nil || *save202.Body.EventsRef != extRef {
			t.Fatalf("save response EventsRef = %v, want preserved %q", save202.Body.EventsRef, extRef)
		}
		recAfter, err := env.mcpStore.TeachRecordings().Get(acmeCtx, sessionID)
		if err != nil || recAfter.EventsRef == nil || *recAfter.EventsRef != extRef {
			t.Fatalf("persisted rec.EventsRef clobbered: got %v, want %q (err=%v)", recAfter.EventsRef, extRef, err)
		}
	})

	t.Run("r4_finding2_stop_response_includes_persisted_events_ref_locally_and_on_cloud", func(t *testing.T) {
		env := setupTeachTestEnv(t, nil)
		ctx := context.Background()
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)

		// Subcase A: Direct local hugod HTTP on loopback (non-tunnel) returns
		// persisted EventsRef on StopTeachSession (even with no inline events).
		localHandler, err := teach.NewLocalHandler(env.localSvc)
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}
		localRouter := chi.NewRouter()
		localRouter.Use(botapi.WithLoopbackTransport)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

		doLocal := func(method, path string, body any) *httptest.ResponseRecorder {
			b, _ := json.Marshal(body)
			req := httptest.NewRequest(method, path, bytes.NewReader(b))
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			localRouter.ServeHTTP(rec, req)
			return rec
		}

		lStart := doLocal(http.MethodPost, "/api/v1/bots/"+acmeBotAtlasID+"/teach/sessions", map[string]any{"goal": "Local stop EventsRef check"})
		if lStart.Code != http.StatusOK {
			t.Fatalf("local start status=%d body=%s", lStart.Code, lStart.Body.String())
		}
		var lStarted gen.TeachSession
		_ = json.Unmarshal(lStart.Body.Bytes(), &lStarted)

		lStop := doLocal(http.MethodPost, "/api/v1/teach/sessions/"+*lStarted.Id+"/stop", map[string]any{"reason": "completed"})
		if lStop.Code != http.StatusOK {
			t.Fatalf("local stop status=%d body=%s", lStop.Code, lStop.Body.String())
		}
		var lStopped gen.TeachSession
		_ = json.Unmarshal(lStop.Body.Bytes(), &lStopped)
		lRow, err := env.localStore.TeachRecordings().Get(acmeCtx, *lStarted.Id)
		if err != nil || lRow.EventsRef == nil || *lRow.EventsRef == "" {
			t.Fatalf("expected persisted local rec.EventsRef, got %+v err=%v", lRow, err)
		}
		if lStopped.EventsRef == nil || *lStopped.EventsRef != *lRow.EventsRef {
			t.Fatalf("local stop response EventsRef = %v, want persisted %q", lStopped.EventsRef, *lRow.EventsRef)
		}

		// Subcase B: Cloud Handler.StopTeachSession with blobs==nil and an already
		// persisted rec.EventsRef copies rec.EventsRef onto the returned/cached response
		// when hugod returns EventsRef==nil.
		persistedRef := "sha256:preexisting-cloud-events-ref-42"
		sessionID := mcpskills.NewULID()
		now := env.clock.Now().UTC()
		_ = env.mcpStore.TeachRecordings().Put(acmeCtx, mcpskills.TeachRecording{
			ID: sessionID, AccountID: acmeAccountID, BotID: acmeBotAtlasID, Goal: "Cloud stop ref sync", Status: teach.StatusRecording, EventsRef: &persistedRef, StartedAt: now,
		})
		nilRefFwd := funcForwarder{
			fn: func(w http.ResponseWriter, _ *http.Request, _ string) error {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"id":     sessionID,
					"bot_id": acmeBotAtlasID,
					"status": teach.StatusDrafted,
					"goal":   "Cloud stop ref sync",
				})
				return nil
			},
		}
		cloudNoBlobs, err := teach.NewHandler(teach.Config{
			Recordings:     env.mcpStore.TeachRecordings(),
			Skills:         env.mcpStore.Skills(),
			SkillRevisions: env.mcpStore.SkillRevisions(),
			Bots:           env.botsStore.Bots(),
			Computers:      env.compStore.Computers(),
			BotLeases:      env.devStore.BotLeases,
			Devices:        env.devStore.Devices,
			Blobs:          nil,
			Commands:       env.commands,
			Forwarder:      nilRefFwd,
			Tx:             env.mcpStore,
			Enforcer:       env.enforcer,
			Auditor:        env.auditor,
			Clock:          env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler cloudNoBlobs: %v", err)
		}
		ownerCtx := enforcer.WithPrincipal(acmeCtx, enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			AccountID: acmeAccountID,
		})
		idem := "r4-stop-ref-sync"
		stopBody := gen.StopTeachSessionJSONRequestBody{"reason": "completed"}
		resp1, err := cloudNoBlobs.StopTeachSession(ownerCtx, gen.StopTeachSessionRequestObject{
			SessionId: sessionID,
			Params:    gen.StopTeachSessionParams{IdempotencyKey: &idem},
			Body:      &stopBody,
		})
		if err != nil {
			t.Fatalf("cloudNoBlobs StopTeachSession err: %v", err)
		}
		ok1, ok := resp1.(gen.StopTeachSession200JSONResponse)
		if !ok {
			t.Fatalf("cloudNoBlobs StopTeachSession returned %T, want 200", resp1)
		}
		if ok1.Body.EventsRef == nil || *ok1.Body.EventsRef != persistedRef {
			t.Fatalf("cloud stop response EventsRef = %v, want persisted %q", ok1.Body.EventsRef, persistedRef)
		}
		// Idempotent replay must also return persistedRef!
		resp2, err := cloudNoBlobs.StopTeachSession(ownerCtx, gen.StopTeachSessionRequestObject{
			SessionId: sessionID,
			Params:    gen.StopTeachSessionParams{IdempotencyKey: &idem},
			Body:      &stopBody,
		})
		if err != nil {
			t.Fatalf("cloudNoBlobs StopTeachSession replay err: %v", err)
		}
		ok2, ok := resp2.(gen.StopTeachSession200JSONResponse)
		if !ok || ok2.Body.EventsRef == nil || *ok2.Body.EventsRef != persistedRef {
			t.Fatalf("cloud stop idempotent replay EventsRef = %v, want %q", ok2.Body.EventsRef, persistedRef)
		}
	})
}
