// Tests for API-TEACH (Cloud API: teach — startTeachSession, stopTeachSession,
// getTeachDraft, saveTeachDraft) covering AC-1 through AC-7, Casbin RBAC,
// cross-tenant isolation, OpenAPI contract validation, tunnel forwarding /
// offline 503 / offline command queueing, and hugod bot-side appliers.
package teach_test

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/hugo-ai/hugo/internal/cloud/api/teach"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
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
	devStore   *devices.Store
	enforcer   *enforcer.Enforcer
	auditor    *enforcer.MemoryAuditRecorder
	blobs      *fakes.MemoryBlobs
	bus        *fakes.MemoryBus
	clock      *fakes.FakeClock
	commands   ports.Commands
	logBuf     *syncBuffer
	logger     *slog.Logger
	handler    *teach.Handler
	router     chi.Router
	spec       *openapi3.T
	specRouter routers.Router
}

func setupTeachTestEnv(t *testing.T, forwarder ports.Forwarder) *teachTestEnv {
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
	cmds := lease.NewCommandAdapter(ds.Commands)

	h, err := teach.NewHandler(teach.Config{
		Recordings:     ms.TeachRecordings(),
		Skills:         ms.Skills(),
		SkillRevisions: ms.SkillRevisions(),
		Bots:           bs.Bots(),
		BotLeases:      ds.BotLeases,
		Devices:        ds.Devices,
		Blobs:          blobs,
		Commands:       cmds,
		Forwarder:      forwarder,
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
		devStore:   ds,
		enforcer:   enf,
		auditor:    auditor,
		blobs:      blobs,
		bus:        bus,
		clock:      clk,
		commands:   cmds,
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
	if saveRec.Code != http.StatusOK {
		t.Fatalf("saveTeachDraft status = %d, want 200; body=%s", saveRec.Code, saveRec.Body.String())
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
	if err := bs.Bots().Put(ports.WithAccount(ctx, acmeAccountID), bots.Bot{
		ID: acmeBotAtlasID, AccountID: acmeAccountID, Name: "atlas", Placement: "host", ApprovalMode: "ask", MemoryOn: true, CreatedAt: now, Version: 1,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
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
//   - saveTeachDraft writes cloud rows and enqueues teach.draft.save while bot is offline.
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

		// 4. saveTeachDraft persists skill + enqueues teach.draft.save while bot is offline -> 200 OK queued=true.
		saveRec := env.doJSON(t, http.MethodPost, "/api/v1/teach/sessions/"+draftSessionID+"/save", ownerTok, map[string]any{
			"name": "offline-saved-invoice-skill",
		}, map[string]string{"Idempotency-Key": "offline-save-1"})
		if saveRec.Code != http.StatusOK {
			t.Fatalf("offline saveTeachDraft status = %d, want 200; body=%s", saveRec.Code, saveRec.Body.String())
		}
		var saved gen.TeachSession
		_ = json.Unmarshal(saveRec.Body.Bytes(), &saved)
		if saved.CommandId == nil || *saved.CommandId == "" || saved.Queued == nil || !*saved.Queued {
			t.Fatalf("expected queued=true and non-empty command_id on offline save, got %+v", saved)
		}

		// Verify durable command was enqueued in devices.CommandRepo.
		pending, err := env.devStore.Commands.ListPending(ctx, acmeDeviceID, 10)
		if err != nil {
			t.Fatalf("ListPending commands: %v", err)
		}
		if len(pending) != 1 || pending[0].Type != teach.CmdTeachDraftSave {
			t.Fatalf("expected 1 pending %s command, got %+v", teach.CmdTeachDraftSave, pending)
		}
	})

	t.Run("online_tunnel_forward_to_hugod_local_handler_and_appliers", func(t *testing.T) {
		ctx := context.Background()
		// Spin up an isolated SQLite DB for hugod's local store.
		localDBPath := filepath.Join(t.TempDir(), "hugod_local.db")
		localRunner, err := migrate.OpenBot(ctx, localDBPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot local: %v", err)
		}
		if _, err := localRunner.Up(ctx); err != nil {
			_ = localRunner.Close()
			t.Fatalf("migrate.OpenBot local Up: %v", err)
		}
		_ = localRunner.Close()

		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC))
		localStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, localDBPath, mcpskills.WithClock(clk))
		if err != nil {
			t.Fatalf("mcpskills.Open local: %v", err)
		}
		t.Cleanup(func() { _ = localStore.Close() })

		localBlobs := fakes.NewMemoryBlobs(clk)
		localSvc, err := teach.NewLocalService(teach.LocalConfig{
			Recordings:     localStore.TeachRecordings(),
			Skills:         localStore.Skills(),
			SkillRevisions: localStore.SkillRevisions(),
			Blobs:          localBlobs,
			Tx:             localStore,
			Clock:          clk,
		})
		if err != nil {
			t.Fatalf("NewLocalService: %v", err)
		}
		localHandler, err := teach.NewLocalHandler(localSvc)
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}

		// Mount hugod local router with TunnelAccountMiddleware.
		localRouter := chi.NewRouter()
		localRouter.Use(teach.TunnelAccountMiddleware)
		gen.HandlerFromMux(teach.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

		// Connect cloud Forwarder directly to hugod's localRouter.
		onlineFwd := funcForwarder{
			fn: func(w http.ResponseWriter, r *http.Request, deviceID string) error {
				if deviceID != acmeDeviceID {
					return ports.ErrBotOffline
				}
				localRouter.ServeHTTP(w, r)
				return nil
			},
		}

		env := setupTeachTestEnv(t, onlineFwd)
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
		if saveRec.Code != http.StatusOK {
			t.Fatalf("save status=%d body=%s", saveRec.Code, saveRec.Body.String())
		}

		appliers := fakes.NewMemoryAppliers()
		if err := teach.RegisterAppliers(appliers, localSvc); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		pending, err := env.devStore.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
		if err != nil || len(pending) == 0 {
			t.Fatalf("expected pending command, got len=%d err=%v", len(pending), err)
		}
		saveCmd := ports.Command{
			AccountID: pending[0].AccountID,
			DeviceID:  pending[0].DeviceID,
			CSeq:      pending[0].CSeq,
			Type:      pending[0].Type,
			Payload:   []byte(pending[0].Payload),
		}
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

		// Local hugod skill row materialized.
		skillsPage, err := localStore.Skills().List(acmeCtx, ports.ListOpts{Limit: 10})
		if err != nil || len(skillsPage.Items) != 1 || skillsPage.Items[0].Name != "submit-expense-report" {
			t.Fatalf("expected local saved skill, got %+v err=%v", skillsPage.Items, err)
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
