package assignments_test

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
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/cloud/api/assignments"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/roster/delegate"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/capabilities"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J0ACCT000000000000000001"
	globexAccountID = "01J0ACCT000000000000000002"

	acmeOwnerID    = "01J0USER000000000000000001"
	acmeViewerID   = "01J0USER000000000000000002"
	acmeApproverID = "01J0USER000000000000000003"
	globexOwnerID  = "01J0USER000000000000000004"

	atlasBotID  = "01J0BOT0000000000000000001"
	scoutBotID  = "01J0BOT0000000000000000002"
	relayBotID  = "01J0BOT0000000000000000003"
	globexBotID = "01J0BOT0000000000000000004"

	atlasDeviceID  = "01J0DEV0000000000000000001"
	scoutDeviceID  = "01J0DEV0000000000000000002"
	globexDeviceID = "01J0DEV0000000000000000003"

	validSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testSecret  = "sk-live-super-secret-value-998877"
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

type testAuditLoopAdapter struct {
	rec *audit.Recorder
}

func (a testAuditLoopAdapter) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	ev, err := a.rec.Record(ctx, audit.Entry{
		AccountID: entry.AccountID,
		At:        entry.At,
		Actor:     entry.Origin,
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Tool:      entry.ToolName,
		Kind:      entry.Kind,
		Target:    "assignment",
		RuleID:    entry.Decision.RuleID,
		Outcome:   entry.Outcome,
	})
	if err != nil {
		return "", err
	}
	return ev.ID, nil
}

type testEnv struct {
	t           *testing.T
	clock       *fakes.FakeClock
	coreStore   *corestore.Store
	botStore    *bots.Store
	devStore    *devices.Store
	capStore    *capabilities.Store
	appStore    *approvals.Store
	auditChain  *approvals.AuditChain
	policyAudit *audit.Recorder
	enforcer    *enforcer.Enforcer
	leaseMgr    *lease.Manager
	delegateSvc *delegate.Service
	handler     *assignments.Handler
	bus         *fakes.MemoryBus
	commands    *fakes.MemoryCommands
	router      chi.Router
	specRouter  routers.Router
	logBuf      *syncBuffer
	personas    map[string]enforcer.Principal
}

func setupTestEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	dbPath := filepath.Join(t.TempDir(), "assignments_api_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	coreStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreStore.Close() })
	if err := coreStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	sqlDB, err := coreStore.DB().DB()
	if err != nil {
		t.Fatalf("coreStore.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	botStore, err := bots.New(coreStore.DB(), bots.DialectSQLite, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	devStore, err := devices.NewStore(coreStore.DB(), devices.DialectSQLite, devices.WithClock(clk))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	capStore, err := capabilities.NewFromGORM(coreStore.DB(), capabilities.DialectSQLite, capabilities.WithClock(clk))
	if err != nil {
		t.Fatalf("capabilities.NewFromGORM: %v", err)
	}
	appStore, err := approvals.OpenGORM(coreStore.DB(), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	// Seed accounts, users, and Casbin policies from config/casbin/policy.csv.
	now := clk.Now().UTC()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := coreStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeViewerID, Email: "viewer@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeApproverID, Email: "approver@acme.test", AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := coreStore.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	if _, err := authzload.NewLoader(coreStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	enf, err := enforcer.New(enforcer.Config{
		DB:     coreStore.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", grant, err)
		}
	}

	// Seed bots in acme (atlas, scout, relay) and globex (globex-bot).
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	for _, b := range []bots.Bot{
		{ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas", ApprovalMode: "auto", Placement: "local", Version: 1, CreatedAt: now},
		{ID: scoutBotID, AccountID: acmeAccountID, Name: "scout", ApprovalMode: "auto", Placement: "companion", Version: 1, CreatedAt: now},
		{ID: relayBotID, AccountID: acmeAccountID, Name: "relay", ApprovalMode: "auto", Placement: "local", Version: 1, CreatedAt: now},
	} {
		if err := botStore.Bots().Put(acmeCtx, b); err != nil {
			t.Fatalf("seed acme bot %s: %v", b.Name, err)
		}
	}
	if err := botStore.Bots().Put(globexCtx, bots.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "globex-bot", ApprovalMode: "auto", Placement: "local", Version: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	// Grant atlas -> scout delegation (and scout -> atlas for depth-2 child tests).
	// Deliberately leave atlas -> relay WITHOUT grant or shared channel for AC-3.
	for _, g := range []bots.BotGrant{
		{BotID: atlasBotID, Kind: "delegate", Ref: scoutBotID, AccountID: acmeAccountID},
		{BotID: scoutBotID, Kind: "delegate", Ref: atlasBotID, AccountID: acmeAccountID},
	} {
		if err := botStore.BotGrants().Put(acmeCtx, g); err != nil {
			t.Fatalf("seed bot grant %+v: %v", g, err)
		}
	}

	// Seed devices and active lease for scout (on scoutDeviceID) and atlas (on atlasDeviceID).
	nowPtr := &now
	for _, d := range []devices.Device{
		{ID: atlasDeviceID, AccountID: acmeAccountID, Name: "atlas-laptop", Kind: devices.DeviceKindDesktop, PublicKey: []byte("pub-atlas-01"), LastSeenAt: nowPtr, CreatedAt: now},
		{ID: scoutDeviceID, AccountID: acmeAccountID, Name: "scout-companion", Kind: devices.DeviceKindCompanion, PublicKey: []byte("pub-scout-01"), LastSeenAt: nowPtr, CreatedAt: now},
	} {
		if err := devStore.Devices.Put(acmeCtx, d); err != nil {
			t.Fatalf("seed acme device %s: %v", d.Name, err)
		}
	}
	if err := devStore.Devices.Put(globexCtx, devices.Device{
		ID: globexDeviceID, AccountID: globexAccountID, Name: "globex-host", Kind: devices.DeviceKindServer, PublicKey: []byte("pub-globex-01"), LastSeenAt: nowPtr, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex device: %v", err)
	}

	bus := fakes.NewMemoryBus(clk)
	cmds := fakes.NewMemoryCommands(clk)

	leaseMgr, err := lease.NewManager(lease.Config{
		Repo:     devStore.BotLeases,
		Tx:       devStore.Tx,
		Commands: cmds,
		Devices:  devStore.Devices,
		Bus:      bus,
		Clock:    clk,
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("lease.NewManager: %v", err)
	}
	if _, err := leaseMgr.Grant(acmeCtx, scoutBotID, scoutDeviceID); err != nil {
		t.Fatalf("grant scout lease: %v", err)
	}
	if _, err := leaseMgr.Grant(acmeCtx, atlasBotID, atlasDeviceID); err != nil {
		t.Fatalf("grant atlas lease: %v", err)
	}

	policyAudit := audit.New(appStore.AuditChain(), audit.WithClock(clk), audit.WithLogger(logger), audit.WithKnownSecrets(testSecret))

	delegateSvc, err := delegate.NewService(delegate.Config{
		Assignments:    botStore.Assignments(),
		Bots:           botStore.Bots(),
		Runs:           botStore.Runs(),
		BotGrants:      botStore.BotGrants(),
		ChannelMembers: botStore.ChannelMembers(),
		Tx:             botStore,
		Clock:          clk,
		Bus:            bus,
		Audit:          testAuditLoopAdapter{rec: policyAudit},
		Authorizer:     enf,
		Logger:         logger,
		KnownSecrets:   func() []string { return []string{testSecret} },
	})
	if err != nil {
		t.Fatalf("delegate.NewService: %v", err)
	}

	handler, err := assignments.NewHandler(assignments.Config{
		Enforcer:     enf,
		Delegate:     delegateSvc,
		Payloads:     capStore.AssignmentPayloads(),
		Leases:       leaseMgr,
		Commands:     cmds,
		Bus:          bus,
		PolicyAudit:  policyAudit,
		Clock:        clk,
		Logger:       logger,
		KnownSecrets: func() []string { return []string{testSecret} },
	})
	if err != nil {
		t.Fatalf("assignments.NewHandler: %v", err)
	}

	personas := map[string]enforcer.Principal{
		"owner@acme.test": {
			Subject:     enforcer.SubjectForUser(acmeOwnerID),
			UserID:      acmeOwnerID,
			Email:       "owner@acme.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
			AuthMethod:  "session",
		},
		"viewer@acme.test": {
			Subject:     enforcer.SubjectForUser(acmeViewerID),
			UserID:      acmeViewerID,
			Email:       "viewer@acme.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
			AuthMethod:  "session",
		},
		"approver@acme.test": {
			Subject:     enforcer.SubjectForUser(acmeApproverID),
			UserID:      acmeApproverID,
			Email:       "approver@acme.test",
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
			AuthMethod:  "session",
		},
		"owner@globex.test": {
			Subject:     enforcer.SubjectForUser(globexOwnerID),
			UserID:      globexOwnerID,
			Email:       "owner@globex.test",
			AccountID:   globexAccountID,
			AccountSlug: "globex",
			AuthMethod:  "session",
		},
	}

	authn := enforcer.AuthenticatorFunc(func(_ context.Context, r *http.Request) (enforcer.Principal, error) {
		auth := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(auth, "Bearer ") {
			return enforcer.Principal{}, enforcer.ErrUnauthenticated
		}
		tok := strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
		p, ok := personas[tok]
		if !ok {
			return enforcer.Principal{}, enforcer.ErrUnauthenticated
		}
		return p, nil
	})

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		AccountLookup: enforcer.NewCoreAccountLookup(coreStore.Accounts()),
		Auditor:       enforcer.NewAuditChainAdapter(appStore.AuditChain()),
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RateLimit(httpx.RateLimitConfig{Requests: 1000, Window: time.Minute, Clock: clk}))
	r.Use(mw.Handler)
	gen.HandlerFromMux(assignments.WrapServer(gen.Unimplemented{}, handler), r)

	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	specRouter := newTestSpecRouter(spec)

	return &testEnv{
		t:           t,
		clock:       clk,
		coreStore:   coreStore,
		botStore:    botStore,
		devStore:    devStore,
		capStore:    capStore,
		appStore:    appStore,
		auditChain:  appStore.AuditChain(),
		policyAudit: policyAudit,
		enforcer:    enf,
		leaseMgr:    leaseMgr,
		delegateSvc: delegateSvc,
		handler:     handler,
		bus:         bus,
		commands:    cmds,
		router:      r,
		specRouter:  specRouter,
		logBuf:      logBuf,
		personas:    personas,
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

// doRequest executes an HTTP request through the full Chi + Casbin router and
// validates BOTH the request and response against api/openapi/hugo.v1.yaml via
// kin-openapi/openapi3filter when validateContract is true.
func (e *testEnv) doRequest(method, path, persona string, body any, headers map[string]string, validateContract bool) *httptest.ResponseRecorder {
	e.t.Helper()
	var reqBytes []byte
	if body != nil {
		var err error
		reqBytes, err = json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal request body: %v", err)
		}
	}

	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, bytes.NewReader(reqBytes))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if persona != "" {
		req.Header.Set("Authorization", "Bearer "+persona)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	var reqValidationInput *openapi3filter.RequestValidationInput
	if validateContract {
		route, pathParams, err := e.specRouter.FindRoute(req)
		if err != nil {
			e.t.Fatalf("kin-openapi FindRoute(%s %s): %v", method, path, err)
		}
		reqForVal := req.Clone(context.Background())
		reqForVal.Body = io.NopCloser(bytes.NewReader(reqBytes))
		reqValidationInput = &openapi3filter.RequestValidationInput{
			Request:    reqForVal,
			PathParams: pathParams,
			Route:      route,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqValidationInput); err != nil {
			e.t.Fatalf("kin-openapi ValidateRequest(%s %s) failed: %v", method, path, err)
		}
	}

	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)

	if validateContract && reqValidationInput != nil {
		respValidationInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqValidationInput,
			Status:                 rec.Code,
			Header:                 rec.Header(),
			Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			Options: &openapi3filter.Options{
				IncludeResponseStatus: true,
			},
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respValidationInput); err != nil {
			e.t.Fatalf("kin-openapi ValidateResponse(%s %s -> %d) failed: %v\nbody=%s", method, path, rec.Code, err, rec.Body.String())
		}
	}

	return rec
}

// TestAC1_CreateAndQueryAssignmentWithPayloadArtifactsEventAndRouting verifies AC-1:
// owner@acme.test creates and queries an A2A assignment between granted bots
// atlas and scout with JSON payload and artifact_refs, passing kin-openapi
// validation, emitting canonical assignment.created (and assignment.updated on
// cancel), and routing commands to scout's active lease holder.
func TestAC1_CreateAndQueryAssignmentWithPayloadArtifactsEventAndRouting(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	createPayload := map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Summarize the Q4 customer renewals spreadsheet",
		"mode":             "work",
		"origin":           "person",
		"payload": map[string]any{
			"quarter":       "Q4",
			"include_churn": true,
			"limit":         25,
		},
		"artifact_refs": []map[string]any{
			{
				"blob_id":    "blob-q4-renewals",
				"sha256":     validSHA256,
				"mime_type":  "text/csv",
				"filename":   "q4-renewals.csv",
				"size_bytes": 4096,
			},
		},
	}

	// 1. POST /api/v1/assignments with kin-openapi request & response validation.
	rec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", createPayload, map[string]string{
		"Idempotency-Key": "ac1-create-1",
	}, true)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/assignments status = %d, want 201: %s", rec.Code, rec.Body.String())
	}

	var created gen.Assignment
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created assignment: %v", err)
	}
	if created.Id == "" || created.RootId == "" {
		t.Fatalf("expected non-empty id and root_id, got %+v", created)
	}
	if created.Depth != 1 || created.Origin != "person" || created.Mode != "work" || created.Status != "open" {
		t.Fatalf("unexpected assignment core fields: depth=%d origin=%s mode=%s status=%s", created.Depth, created.Origin, created.Mode, created.Status)
	}
	if created.RoutedDeviceId == nil || *created.RoutedDeviceId != scoutDeviceID {
		t.Fatalf("expected routed_device_id=%s, got %v", scoutDeviceID, created.RoutedDeviceId)
	}
	if created.RoutedCommandId == nil || *created.RoutedCommandId == "" {
		t.Fatalf("expected non-empty routed_command_id, got %v", created.RoutedCommandId)
	}
	if created.Payload == nil || (*created.Payload)["quarter"] != "Q4" {
		t.Fatalf("expected structured payload with quarter=Q4, got %+v", created.Payload)
	}
	if created.ArtifactRefs == nil || len(*created.ArtifactRefs) != 1 || (*created.ArtifactRefs)[0].BlobId != "blob-q4-renewals" {
		t.Fatalf("expected 1 artifact_ref blob-q4-renewals, got %+v", created.ArtifactRefs)
	}

	// Verify expand-only columns were persisted into capabilities.AssignmentPayloadRepo.
	storedPayload, err := env.capStore.AssignmentPayloads().Get(acmeCtx, created.Id)
	if err != nil {
		t.Fatalf("AssignmentPayloads.Get(%s): %v", created.Id, err)
	}
	if len(storedPayload.Payload) == 0 || len(storedPayload.ArtifactRefs) == 0 {
		t.Fatalf("expected persisted payload and artifact_refs columns, got %+v", storedPayload)
	}
	if storedPayload.DelegatedByUserID == nil || *storedPayload.DelegatedByUserID != acmeOwnerID {
		t.Fatalf("expected delegated_by_user_id=%s, got %v", acmeOwnerID, storedPayload.DelegatedByUserID)
	}

	// Verify AsyncAPI assignment.created envelope emitted and decodes via gen.DecodeEventEnvelope.
	createdMsgs := env.bus.Published(assignments.TopicAssignmentCreated)
	if len(createdMsgs) == 0 {
		t.Fatalf("expected assignment.created event on ports.Bus, got 0")
	}
	envObj, decodedEv, err := gen.DecodeEventEnvelope(createdMsgs[len(createdMsgs)-1].Payload)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope(assignment.created): %v", err)
	}
	if envObj.Type != assignments.TopicAssignmentCreated || envObj.AccountID != acmeAccountID {
		t.Fatalf("unexpected event envelope: %+v", envObj)
	}
	evData, ok := decodedEv.(*gen.AssignmentCreatedEvent)
	if !ok {
		t.Fatalf("expected *gen.AssignmentCreatedEvent, got %T", decodedEv)
	}
	if evData.AssignmentID != created.Id || evData.RequesterBotID != atlasBotID || evData.AssigneeBotID != scoutBotID || evData.ArtifactCount != 1 {
		t.Fatalf("unexpected AssignmentCreatedEvent data: %+v", evData)
	}
	if evData.RoutedDeviceID == nil || *evData.RoutedDeviceID != scoutDeviceID {
		t.Fatalf("expected event routed_device_id=%s, got %v", scoutDeviceID, evData.RoutedDeviceID)
	}

	// Verify cloud-to-bot command routed to scout's active lease holder device.
	routedCmds := env.commands.List(acmeAccountID, scoutDeviceID)
	foundCreateCmd := false
	for _, c := range routedCmds {
		if c.Type == assignments.CommandAssignmentCreated {
			var wire map[string]any
			if err := json.Unmarshal(c.Payload, &wire); err != nil {
				t.Fatalf("unmarshal routed command payload: %v", err)
			}
			if wire["assignment_id"] == created.Id && wire["assignee_bot_id"] == scoutBotID {
				foundCreateCmd = true
			}
		}
	}
	if !foundCreateCmd {
		t.Fatalf("expected assignment.created command routed to scout device %s, got %+v", scoutDeviceID, routedCmds)
	}

	// 2. Idempotency replay with same key & payload returns same ID without re-enqueueing command.
	replayRec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", createPayload, map[string]string{
		"Idempotency-Key": "ac1-create-1",
	}, true)
	if replayRec.Code != http.StatusCreated {
		t.Fatalf("idempotent replay status = %d, want 201", replayRec.Code)
	}
	var replayed gen.Assignment
	if err := json.Unmarshal(replayRec.Body.Bytes(), &replayed); err != nil {
		t.Fatalf("decode replay: %v", err)
	}
	if replayed.Id != created.Id {
		t.Fatalf("idempotent replay returned different id: got %s, want %s", replayed.Id, created.Id)
	}
	// Idempotency key reused with a different payload must return 409 Conflict.
	diffPayload := map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Different brief with reused key",
		"mode":             "work",
	}
	conflictRec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", diffPayload, map[string]string{
		"Idempotency-Key": "ac1-create-1",
	}, true)
	if conflictRec.Code != http.StatusConflict {
		t.Fatalf("idempotency mismatch status = %d, want 409", conflictRec.Code)
	}

	// 3. GET /api/v1/assignments/{id} with kin-openapi validation.
	getRec := env.doRequest(http.MethodGet, "/api/v1/assignments/"+created.Id, "owner@acme.test", nil, nil, true)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assignments/%s status = %d, want 200: %s", created.Id, getRec.Code, getRec.Body.String())
	}
	var fetched gen.Assignment
	if err := json.Unmarshal(getRec.Body.Bytes(), &fetched); err != nil {
		t.Fatalf("decode getAssignment: %v", err)
	}
	if fetched.Id != created.Id || fetched.Payload == nil || (*fetched.Payload)["quarter"] != "Q4" {
		t.Fatalf("unexpected getAssignment response: %+v", fetched)
	}

	// 4. GET /api/v1/assignments board query with filters + kin-openapi validation.
	listRec := env.doRequest(http.MethodGet, "/api/v1/assignments?status=open&assignee_bot_id="+scoutBotID, "owner@acme.test", nil, nil, true)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/assignments status = %d, want 200: %s", listRec.Code, listRec.Body.String())
	}
	var board gen.AssignmentListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &board); err != nil {
		t.Fatalf("decode listAssignments: %v", err)
	}
	if len(board.Items) != 1 || board.Items[0].Id != created.Id || len(board.Columns.Open) != 1 {
		t.Fatalf("expected 1 open assignment on board, got items=%d open=%d", len(board.Items), len(board.Columns.Open))
	}

	// 5. Create depth-2 child assignment (scout -> atlas) and cancel parent to verify cascade + event + routing.
	childRec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id":     scoutBotID,
		"assignee_bot_id":      atlasBotID,
		"parent_assignment_id": created.Id,
		"brief":                "Cross-check Q4 churn numbers",
		"mode":                 "consult",
	}, nil, true)
	if childRec.Code != http.StatusCreated {
		t.Fatalf("create child status = %d, want 201: %s", childRec.Code, childRec.Body.String())
	}
	var child gen.Assignment
	if err := json.Unmarshal(childRec.Body.Bytes(), &child); err != nil {
		t.Fatalf("decode child: %v", err)
	}
	if child.Depth != 2 || child.ParentId == nil || *child.ParentId != created.Id || child.RootId != created.RootId {
		t.Fatalf("unexpected child delegation tree metadata: %+v", child)
	}

	cancelRec := env.doRequest(http.MethodPost, "/api/v1/assignments/"+created.Id+"/cancel", "owner@acme.test", map[string]any{
		"reason": "Superseded by updated request",
	}, map[string]string{
		"Idempotency-Key": "ac1-cancel-1",
	}, true)
	if cancelRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/assignments/%s/cancel status = %d, want 200: %s", created.Id, cancelRec.Code, cancelRec.Body.String())
	}
	var cancelled gen.Assignment
	if err := json.Unmarshal(cancelRec.Body.Bytes(), &cancelled); err != nil {
		t.Fatalf("decode cancelled: %v", err)
	}
	if cancelled.Status != "cancelled" {
		t.Fatalf("expected status=cancelled, got %s", cancelled.Status)
	}

	// Verify child assignment was cascade-cancelled.
	childAfter := env.doRequest(http.MethodGet, "/api/v1/assignments/"+child.Id, "owner@acme.test", nil, nil, true)
	var childCancelled gen.Assignment
	if err := json.Unmarshal(childAfter.Body.Bytes(), &childCancelled); err != nil {
		t.Fatalf("decode child after cancel: %v", err)
	}
	if childCancelled.Status != "cancelled" {
		t.Fatalf("expected cascaded child status=cancelled, got %s", childCancelled.Status)
	}

	// Verify assignment.updated AsyncAPI event was published.
	updatedMsgs := env.bus.Published(assignments.TopicAssignmentUpdated)
	if len(updatedMsgs) == 0 {
		t.Fatalf("expected assignment.updated event on ports.Bus, got 0")
	}
	updEnv, updDecoded, err := gen.DecodeEventEnvelope(updatedMsgs[0].Payload)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope(assignment.updated): %v", err)
	}
	if updEnv.Type != assignments.TopicAssignmentUpdated {
		t.Fatalf("expected assignment.updated, got %s", updEnv.Type)
	}
	updData, ok := updDecoded.(*gen.AssignmentUpdatedEvent)
	if !ok || updData.Status != "cancelled" || updData.PreviousStatus != "open" {
		t.Fatalf("unexpected AssignmentUpdatedEvent: %+v", updDecoded)
	}

	// Verify assignment.cancelled command was enqueued for scout's active lease holder.
	afterCancelCmds := env.commands.List(acmeAccountID, scoutDeviceID)
	foundCancelCmd := false
	for _, c := range afterCancelCmds {
		if c.Type == assignments.CommandAssignmentCancelled {
			foundCancelCmd = true
		}
	}
	if !foundCancelCmd {
		t.Fatalf("expected assignment.cancelled command routed to scout device %s", scoutDeviceID)
	}
}

// TestAC2_CasbinRoleMatrixAndCrossTenant404Isolation verifies AC-2:
// viewer@acme.test receives 403 from Casbin on POST /api/v1/assignments and
// cancelAssignment (while GET is allowed), and owner@globex.test requesting an
// acme assignment ID or targeting an acme bot receives 404 with zero leakage.
func TestAC2_CasbinRoleMatrixAndCrossTenant404Isolation(t *testing.T) {
	env := setupTestEnv(t)

	// Seed one acme assignment as owner@acme.test.
	createRec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Acme confidential Q4 brief",
		"mode":             "work",
	}, nil, true)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("seed acme assignment status = %d, want 201: %s", createRec.Code, createRec.Body.String())
	}
	var acmeAssign gen.Assignment
	if err := json.Unmarshal(createRec.Body.Bytes(), &acmeAssign); err != nil {
		t.Fatalf("decode acme assignment: %v", err)
	}

	// 1. Unauthenticated -> 401.
	unauthRec := env.doRequest(http.MethodGet, "/api/v1/assignments", "", nil, nil, true)
	if unauthRec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", unauthRec.Code)
	}

	// 2. viewer@acme.test: GET allowed (200), POST create & POST cancel denied by Casbin (403).
	viewerList := env.doRequest(http.MethodGet, "/api/v1/assignments", "viewer@acme.test", nil, nil, true)
	if viewerList.Code != http.StatusOK {
		t.Fatalf("viewer GET /api/v1/assignments status = %d, want 200", viewerList.Code)
	}
	viewerGet := env.doRequest(http.MethodGet, "/api/v1/assignments/"+acmeAssign.Id, "viewer@acme.test", nil, nil, true)
	if viewerGet.Code != http.StatusOK {
		t.Fatalf("viewer GET /api/v1/assignments/{id} status = %d, want 200", viewerGet.Code)
	}
	viewerCreate := env.doRequest(http.MethodPost, "/api/v1/assignments", "viewer@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Viewer should not create assignments",
		"mode":             "work",
	}, nil, true)
	if viewerCreate.Code != http.StatusForbidden {
		t.Fatalf("viewer POST /api/v1/assignments status = %d, want 403: %s", viewerCreate.Code, viewerCreate.Body.String())
	}
	viewerCancel := env.doRequest(http.MethodPost, "/api/v1/assignments/"+acmeAssign.Id+"/cancel", "viewer@acme.test", map[string]any{
		"reason": "Viewer cannot cancel",
	}, nil, true)
	if viewerCancel.Code != http.StatusForbidden {
		t.Fatalf("viewer POST /api/v1/assignments/{id}/cancel status = %d, want 403: %s", viewerCancel.Code, viewerCancel.Body.String())
	}

	// 3. approver@acme.test: GET allowed (200), write operations denied by Casbin (403).
	approverCreate := env.doRequest(http.MethodPost, "/api/v1/assignments", "approver@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Approver cannot create assignments",
		"mode":             "work",
	}, nil, true)
	if approverCreate.Code != http.StatusForbidden {
		t.Fatalf("approver POST /api/v1/assignments status = %d, want 403", approverCreate.Code)
	}

	// 4. owner@globex.test cross-tenant isolation -> 404 with zero existence/data leakage.
	globexGet := env.doRequest(http.MethodGet, "/api/v1/assignments/"+acmeAssign.Id, "owner@globex.test", nil, nil, true)
	if globexGet.Code != http.StatusNotFound {
		t.Fatalf("globex GET acme assignment status = %d, want 404: %s", globexGet.Code, globexGet.Body.String())
	}
	if strings.Contains(globexGet.Body.String(), "Acme") || strings.Contains(globexGet.Body.String(), acmeAssign.Id) {
		t.Fatalf("cross-tenant 404 leaked acme metadata: %s", globexGet.Body.String())
	}

	globexCancel := env.doRequest(http.MethodPost, "/api/v1/assignments/"+acmeAssign.Id+"/cancel", "owner@globex.test", map[string]any{
		"reason": "cross-tenant cancel attempt",
	}, nil, true)
	if globexCancel.Code != http.StatusNotFound {
		t.Fatalf("globex cancel acme assignment status = %d, want 404: %s", globexCancel.Code, globexCancel.Body.String())
	}

	// Targeting an acme bot from globex must return 404 with zero leakage.
	globexTargetAcmeBot := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@globex.test", map[string]any{
		"requester_bot_id": globexBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Cross-tenant bot target",
		"mode":             "work",
	}, nil, true)
	if globexTargetAcmeBot.Code != http.StatusNotFound {
		t.Fatalf("globex targeting acme assignee bot status = %d, want 404: %s", globexTargetAcmeBot.Code, globexTargetAcmeBot.Body.String())
	}
	if strings.Contains(globexTargetAcmeBot.Body.String(), scoutBotID) || strings.Contains(globexTargetAcmeBot.Body.String(), "scout") {
		t.Fatalf("cross-tenant bot 404 leaked bot details: %s", globexTargetAcmeBot.Body.String())
	}

	globexFromAcmeBot := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@globex.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  globexBotID,
		"brief":            "Cross-tenant requester bot",
		"mode":             "work",
	}, nil, true)
	if globexFromAcmeBot.Code != http.StatusNotFound {
		t.Fatalf("globex using acme requester bot status = %d, want 404: %s", globexFromAcmeBot.Code, globexFromAcmeBot.Body.String())
	}

	// Globex list must never return acme assignments.
	globexList := env.doRequest(http.MethodGet, "/api/v1/assignments", "owner@globex.test", nil, nil, true)
	if globexList.Code != http.StatusOK {
		t.Fatalf("globex GET /api/v1/assignments status = %d, want 200", globexList.Code)
	}
	var globexBoard gen.AssignmentListResponse
	if err := json.Unmarshal(globexList.Body.Bytes(), &globexBoard); err != nil {
		t.Fatalf("decode globex list: %v", err)
	}
	if len(globexBoard.Items) != 0 {
		t.Fatalf("expected 0 items for globex, got %d", len(globexBoard.Items))
	}

	// Addressing acme account via X-Hugo-Account header returns 404.
	globexHeader := env.doRequest(http.MethodGet, "/api/v1/assignments", "owner@globex.test", nil, map[string]string{
		enforcer.HeaderTargetAccount: "acme",
	}, true)
	if globexHeader.Code != http.StatusNotFound {
		t.Fatalf("globex with X-Hugo-Account: acme status = %d, want 404", globexHeader.Code)
	}

	// Confirm acme assignment was untouched (still open).
	verifyAcme := env.doRequest(http.MethodGet, "/api/v1/assignments/"+acmeAssign.Id, "owner@acme.test", nil, nil, true)
	var stillOpen gen.Assignment
	if err := json.Unmarshal(verifyAcme.Body.Bytes(), &stillOpen); err != nil {
		t.Fatalf("decode verifyAcme: %v", err)
	}
	if stillOpen.Status != "open" {
		t.Fatalf("acme assignment status changed after cross-tenant attempts: got %s, want open", stillOpen.Status)
	}
}

// TestAC3_UnauthorizedBotPairRefusal403WithAuditRow verifies AC-3:
// an assignment request between two bots in the same tenant without a delegate
// grant or shared channel is refused with 403 AND writes a valid hash-chained
// audit row (and succeeds once they share a channel).
func TestAC3_UnauthorizedBotPairRefusal403WithAuditRow(t *testing.T) {
	env := setupTestEnv(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	beforePage, err := env.appStore.AuditEvents().List(acmeCtx, ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list audit events before: %v", err)
	}
	beforeCount := len(beforePage.Items)

	// atlas -> relay has NO bot_grants(kind='delegate') and NO shared channel.
	refusedRec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  relayBotID,
		"brief":            "Unauthorized bot-pair handoff containing " + testSecret,
		"mode":             "work",
	}, nil, true)
	if refusedRec.Code != http.StatusForbidden {
		t.Fatalf("unauthorized bot pair status = %d, want 403: %s", refusedRec.Code, refusedRec.Body.String())
	}

	// Verify an audit row was written to the hash-chained audit_events table.
	afterPage, err := env.appStore.AuditEvents().List(acmeCtx, ports.ListOpts{Limit: 100})
	if err != nil {
		t.Fatalf("list audit events after: %v", err)
	}
	if len(afterPage.Items) <= beforeCount {
		t.Fatalf("expected audit row written on unauthorized bot-pair refusal: before=%d after=%d", beforeCount, len(afterPage.Items))
	}

	foundAudit := false
	for _, ev := range afterPage.Items {
		if ev.Outcome == "deny" && ev.RuleID != nil && *ev.RuleID == "delegation_not_granted" {
			foundAudit = true
			if ev.Action != "assignment.delegate" {
				t.Fatalf("expected audit action assignment.delegate, got %q", ev.Action)
			}
		}
		// Never leak secrets or emails into audit rows.
		if ev.Target != nil && strings.Contains(*ev.Target, testSecret) {
			t.Fatalf("audit row target leaked secret")
		}
	}
	if !foundAudit {
		t.Fatalf("expected deny audit row with rule_id=delegation_not_granted, got %+v", afterPage.Items)
	}
	if err := env.auditChain.Verify(acmeCtx, acmeAccountID); err != nil {
		t.Fatalf("audit chain verification failed after refusal row: %v", err)
	}

	// Verify no assignment was persisted for atlas -> relay.
	listRec := env.doRequest(http.MethodGet, "/api/v1/assignments?assignee_bot_id="+relayBotID, "owner@acme.test", nil, nil, true)
	var listResp gen.AssignmentListResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if len(listResp.Items) != 0 {
		t.Fatalf("expected 0 assignments for refused bot pair, got %d", len(listResp.Items))
	}

	// Now add atlas and relay to a shared channel in acme -> delegation succeeds (201).
	chanID := "01J0CHAN000000000000000001"
	if err := env.botStore.Channels().Put(acmeCtx, bots.Channel{
		ID: chanID, AccountID: acmeAccountID, Name: "ops", Routing: "lead", Version: 1,
	}); err != nil {
		t.Fatalf("seed shared channel: %v", err)
	}
	for _, member := range []bots.ChannelMember{
		{ChannelID: chanID, MemberKind: "bot", MemberID: atlasBotID, AccountID: acmeAccountID},
		{ChannelID: chanID, MemberKind: "bot", MemberID: relayBotID, AccountID: acmeAccountID},
	} {
		if err := env.botStore.ChannelMembers().Put(acmeCtx, member); err != nil {
			t.Fatalf("seed channel member %+v: %v", member, err)
		}
	}

	allowedRec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  relayBotID,
		"brief":            "Shared-channel authorized notify",
		"mode":             "notify",
	}, nil, true)
	if allowedRec.Code != http.StatusCreated {
		t.Fatalf("shared-channel bot pair status = %d, want 201: %s", allowedRec.Code, allowedRec.Body.String())
	}
}

// TestAC4_ValidationSecretScrubbingDepthLimitAndWireApp verifies AC-4 and NFR-1:
// validation (422), depth-3 enforcement, secret scrubbing, structured logging
// safety (zero secrets/emails on auth refusal), hugo-cloud WireApp composition,
// and absence of forbidden vendor telemetry imports or role-name checks.
func TestAC4_ValidationSecretScrubbingDepthLimitAndWireApp(t *testing.T) {
	env := setupTestEnv(t)

	// 1. Invalid artifact_refs (bad sha256) returns 422.
	badArtifact := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Bad artifact test",
		"mode":             "work",
		"artifact_refs": []map[string]any{
			{
				"blob_id": "blob-bad",
				"sha256":  "not-a-valid-hex-digest-00000000000000000000000000000000000000000",
			},
		},
	}, nil, false)
	if badArtifact.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid artifact_refs status = %d, want 422: %s", badArtifact.Code, badArtifact.Body.String())
	}

	// 2. Secret scrubbing in brief & payload + safe logging (never log secrets or email on auth refusal).
	scrubRec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Do not leak " + testSecret,
		"mode":             "work",
		"payload": map[string]any{
			"token_copy": testSecret,
			"safe_key":   "ok",
		},
	}, nil, true)
	if scrubRec.Code != http.StatusCreated {
		t.Fatalf("secret scrub create status = %d, want 201: %s", scrubRec.Code, scrubRec.Body.String())
	}
	if strings.Contains(scrubRec.Body.String(), testSecret) {
		t.Fatalf("response leaked known secret: %s", scrubRec.Body.String())
	}

	// Trigger a Casbin refusal for viewer@acme.test and verify logs never contain the email or secret.
	_ = env.doRequest(http.MethodPost, "/api/v1/assignments", "viewer@acme.test", map[string]any{
		"requester_bot_id": atlasBotID,
		"assignee_bot_id":  scoutBotID,
		"brief":            "Denied write",
		"mode":             "work",
	}, nil, true)

	logs := env.logBuf.String()
	if !strings.Contains(logs, assignments.LogEvent) {
		t.Fatalf("expected structured log event %q in logs", assignments.LogEvent)
	}
	if strings.Contains(logs, testSecret) {
		t.Fatalf("logs leaked secret value")
	}
	if strings.Contains(logs, "viewer@acme.test") {
		t.Fatalf("logs leaked caller email on auth refusal")
	}

	// 3. Depth limit (> MaxDelegationDepth = 3) returns 422.
	var d1 gen.Assignment
	if err := json.Unmarshal(scrubRec.Body.Bytes(), &d1); err != nil {
		t.Fatalf("decode d1: %v", err)
	}
	d2Rec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id":     scoutBotID,
		"assignee_bot_id":      atlasBotID,
		"parent_assignment_id": d1.Id,
		"brief":                "Depth 2 hop",
		"mode":                 "work",
	}, nil, true)
	if d2Rec.Code != http.StatusCreated {
		t.Fatalf("depth 2 status = %d, want 201", d2Rec.Code)
	}
	var d2 gen.Assignment
	_ = json.Unmarshal(d2Rec.Body.Bytes(), &d2)

	d3Rec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id":     atlasBotID,
		"assignee_bot_id":      scoutBotID,
		"parent_assignment_id": d2.Id,
		"brief":                "Depth 3 hop",
		"mode":                 "work",
	}, nil, true)
	if d3Rec.Code != http.StatusCreated {
		t.Fatalf("depth 3 status = %d, want 201", d3Rec.Code)
	}
	var d3 gen.Assignment
	_ = json.Unmarshal(d3Rec.Body.Bytes(), &d3)

	d4Rec := env.doRequest(http.MethodPost, "/api/v1/assignments", "owner@acme.test", map[string]any{
		"requester_bot_id":     scoutBotID,
		"assignee_bot_id":      atlasBotID,
		"parent_assignment_id": d3.Id,
		"brief":                "Depth 4 must be rejected",
		"mode":                 "work",
	}, nil, true)
	if d4Rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("depth 4 status = %d, want 422: %s", d4Rec.Code, d4Rec.Body.String())
	}

	// 4. Verify WireApp composes cleanly onto app.App with RoleAPI.
	cloudApp := &app.App{
		Config: app.Config{Role: app.RoleAPI},
		Repos:  app.NewRepos(),
		Clock:  env.clock,
		Bus:    env.bus,
		Logger: slog.New(slog.DiscardHandler),
	}
	cloudApp.Repos.Register("core.store", env.coreStore)
	cloudApp.Repos.Register("authz.enforcer", env.enforcer)
	cloudApp.Repos.Register(capabilities.RepoNameAssignmentPayloads, env.capStore.AssignmentPayloads())
	assignments.WireApp(cloudApp)

	if cloudApp.Server == nil {
		t.Fatalf("expected WireApp to install assignment server on cloudApp.Server")
	}
	if _, ok := cloudApp.Repos.Lookup(assignments.RepoNameHandler); !ok {
		t.Fatalf("expected WireApp to register %q on cloudApp.Repos", assignments.RepoNameHandler)
	}

	// Verify WireApp gracefully no-ops when core.store is absent (e.g. non-DB tests).
	emptyApp := &app.App{
		Config: app.Config{Role: app.RoleAPI},
		Repos:  app.NewRepos(),
	}
	assignments.WireApp(emptyApp)
	if emptyApp.Server != nil {
		t.Fatalf("expected WireApp to no-op without core.store")
	}

	// 5. NFR-1 source guard: no forbidden vendor telemetry imports or role-name checks in package.
	for _, fname := range []string{"handler.go", "wire.go"} {
		srcBytes, err := os.ReadFile(filepath.Join(".", fname))
		if err != nil {
			t.Fatalf("read %s: %v", fname, err)
		}
		src := string(srcBytes)
		for _, forbidden := range []string{
			"statsd",
			"dd-trace",
			"datadog",
			"prometheus",
			"if role ==",
			"role == \"owner\"",
		} {
			if strings.Contains(strings.ToLower(src), forbidden) {
				t.Fatalf("%s contains forbidden pattern %q", fname, forbidden)
			}
		}
	}
}
