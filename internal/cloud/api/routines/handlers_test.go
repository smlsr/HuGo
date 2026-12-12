package routines_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	routinesapi "github.com/hugo-ai/hugo/internal/cloud/api/routines"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	cloudsched "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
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

	atlasBotID  = "01J00000000000000000000100"
	globexBotID = "01J00000000000000000000200"

	acmeDeviceID = "01J00000000000000000000300"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

// --- Test doubles (fakes over pkg/ports interfaces) ---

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

type fakeCommands struct {
	mu       sync.Mutex
	seq      int64
	commands []ports.Command
	err      error
}

func (f *fakeCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return ports.Command{}, f.err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Command{}, err
	}
	f.seq++
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      f.seq,
		AccountID: acct,
		Type:      cmdType,
		Payload:   append(json.RawMessage(nil), payload...),
		Status:    ports.CommandStatusPending,
		CreatedAt: time.Now().UTC(),
	}
	f.commands = append(f.commands, cmd)
	return cmd, nil
}

func (f *fakeCommands) List() []ports.Command {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ports.Command, len(f.commands))
	copy(out, f.commands)
	return out
}

type fakeForwarder struct {
	mu       sync.Mutex
	calls    int
	err      error
	response func(w http.ResponseWriter, r *http.Request, deviceID string)
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	f.calls++
	err := f.err
	fn := f.response
	f.mu.Unlock()
	if err != nil {
		return err
	}
	if fn != nil {
		fn(w, r, deviceID)
	}
	return nil
}

type fakeBus struct {
	mu     sync.Mutex
	topics []string
}

func (b *fakeBus) Publish(_ context.Context, topic string, _ []byte) error {
	b.mu.Lock()
	b.topics = append(b.topics, topic)
	b.mu.Unlock()
	return nil
}

type fakeSub struct {
	ch chan ports.BusMessage
}

func (s *fakeSub) Messages() <-chan ports.BusMessage { return s.ch }

func (s *fakeSub) Unsubscribe() error {
	close(s.ch)
	return nil
}

func (b *fakeBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return &fakeSub{ch: make(chan ports.BusMessage)}, nil
}

func (b *fakeBus) Topics() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]string, len(b.topics))
	copy(out, b.topics)
	return out
}

type fakeApplierRegistry struct {
	mu       sync.Mutex
	handlers map[string]ports.CommandApplier
}

func newFakeApplierRegistry() *fakeApplierRegistry {
	return &fakeApplierRegistry{handlers: make(map[string]ports.CommandApplier)}
}

func (r *fakeApplierRegistry) Register(cmdType string, applier ports.CommandApplier) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if strings.TrimSpace(cmdType) == "" || applier == nil {
		return ports.ErrInvalidInput
	}
	if _, exists := r.handlers[cmdType]; exists {
		return ports.ErrConflict
	}
	r.handlers[cmdType] = applier
	return nil
}

func (r *fakeApplierRegistry) Dispatch(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	r.mu.Lock()
	fn, ok := r.handlers[cmd.Type]
	r.mu.Unlock()
	if !ok {
		return ports.CommandResult{}, ports.ErrUnknownCommand
	}
	return fn(ctx, cmd)
}

type fixedClock struct {
	now time.Time
}

func (c fixedClock) Now() time.Time { return c.now }

func (c fixedClock) After(_ time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.now
	return ch
}

// --- OpenAPI validator helper ---

type specValidator struct {
	doc    *openapi3.T
	router routers.Router
}

type chiRouteEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type chiOpenAPIRouter struct {
	doc       *openapi3.T
	mux       *chi.Mux
	byPattern map[string]chiRouteEntry
}

func loadOpenAPIValidator(t *testing.T) *specValidator {
	t.Helper()
	root := findRepoRoot(t)
	specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	mux := chi.NewRouter()
	byPattern := make(map[string]chiRouteEntry)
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
			byPattern[m+" "+pathTemplate] = chiRouteEntry{
				pathTemplate: pathTemplate,
				pathItem:     pathItem,
				method:       m,
				operation:    op,
			}
		}
	}
	return &specValidator{
		doc:    doc,
		router: &chiOpenAPIRouter{doc: doc, mux: mux, byPattern: byPattern},
	}
}

func (c *chiOpenAPIRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	if !c.mux.Match(rctx, req.Method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	pattern := rctx.RoutePattern()
	entry, ok := c.byPattern[strings.ToUpper(req.Method)+" "+pattern]
	if !ok {
		return nil, nil, routers.ErrMethodNotAllowed
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      c.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.operation,
	}, params, nil
}

func (v *specValidator) assertResponse(t *testing.T, req *http.Request, rec *httptest.ResponseRecorder) {
	t.Helper()
	route, pathParams, err := v.router.FindRoute(req)
	if err != nil {
		t.Fatalf("OpenAPI route lookup failed for %s %s: %v", req.Method, req.URL.Path, err)
	}
	res := rec.Result()
	defer res.Body.Close()
	bodyBytes, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read response body: %v", err)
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
		Status:                 res.StatusCode,
		Header:                 res.Header.Clone(),
		Body:                   io.NopCloser(bytes.NewReader(bodyBytes)),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
			AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		t.Fatalf("OpenAPI response contract violation for %s %s (status=%d, body=%s): %v",
			req.Method, req.URL.Path, res.StatusCode, string(bodyBytes), err)
	}
}

func findRepoRoot(t *testing.T) string {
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
			t.Fatalf("could not locate go.mod from %s", wd)
		}
		dir = parent
	}
}

// --- Full seeded cloud test harness ---

type cloudFixture struct {
	coreStore     *corestore.Store
	routinesStore *storeroutines.Store
	botsStore     *storebots.Store
	prodcapStore  *prodcapstore.Store
	enforcer      *authzenforcer.Enforcer
	auditor       *authzenforcer.MemoryAuditRecorder
	commands      *fakeCommands
	forwarder     *fakeForwarder
	bus           *fakeBus
	lease         routinesapi.DeviceLease
	leaseErr      error
	handler       *routinesapi.Handler
	router        chi.Router
	validator     *specValidator
	logBuf        *syncBuffer
	logger        *slog.Logger
	clock         fixedClock
}

type fixtureOpts struct {
	online        bool
	withLease     bool
	withCommands  bool
	withForwarder bool
	withIdemp     bool
	commandsErr   error
	forwarderErr  error
}

func setupCloudFixture(t *testing.T, opts fixtureOpts) *cloudFixture {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "api_routines_test.db")

	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	core, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	clk := fixedClock{now: time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)}

	rStore, err := storeroutines.NewFromGORM(storeroutines.DialectSQLite, core.DB(), storeroutines.WithLogger(logger))
	if err != nil {
		t.Fatalf("storeroutines.NewFromGORM: %v", err)
	}
	bStore, err := storebots.New(core.DB(), storebots.DialectSQLite, storebots.WithLogger(logger), storebots.WithClock(clk))
	if err != nil {
		t.Fatalf("storebots.New: %v", err)
	}
	pStore, err := prodcapstore.NewFromGORM(core.DB(), prodcapstore.DialectSQLite, prodcapstore.WithLogger(logger), prodcapstore.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcapstore.NewFromGORM: %v", err)
	}

	// Seed accounts acme + globex.
	now := clk.Now()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := core.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	// Seed personas across all 5 roles in acme + owner in globex.
	seedUsers := []struct {
		id    string
		email string
		name  string
		role  string
		acct  string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme", "role:owner", acmeAccountID},
		{acmeAdminID, "admin@acme.test", "Admin Acme", "role:admin", acmeAccountID},
		{acmeMemberID, "member@acme.test", "Member Acme", "role:member", acmeAccountID},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme", "role:viewer", acmeAccountID},
		{acmeApproverID, "approver@acme.test", "Approver Acme", "role:approver", acmeAccountID},
		{globexOwnerID, "owner@globex.test", "Owner Globex", "role:owner", globexAccountID},
	}
	for _, u := range seedUsers {
		dn := u.name
		if err := core.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &dn, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	// Load canonical Casbin policy.csv rules.
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}
	enf, err := authzenforcer.New(authzenforcer.Config{DB: core.DB(), Logger: logger, Clock: clk})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, u := range seedUsers {
		if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(u.id), u.role, authzenforcer.DomainForAccount(u.acct)); err != nil {
			t.Fatalf("seed grouping policy %s: %v", u.email, err)
		}
	}

	// Seed bots: atlas (acme) and globex bot.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := bStore.Bots().Put(acmeCtx, storebots.Bot{
		ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas", Version: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot atlas: %v", err)
	}
	if err := bStore.Bots().Put(globexCtx, storebots.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "globex-bot", Version: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed bot globex: %v", err)
	}

	authn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      core,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	auditor := authzenforcer.NewMemoryAuditRecorder()
	cmds := &fakeCommands{err: opts.commandsErr}
	fwd := &fakeForwarder{err: opts.forwarderErr}
	bus := &fakeBus{}

	fx := &cloudFixture{
		coreStore:     core,
		routinesStore: rStore,
		botsStore:     bStore,
		prodcapStore:  pStore,
		enforcer:      enf,
		auditor:       auditor,
		commands:      cmds,
		forwarder:     fwd,
		bus:           bus,
		lease:         routinesapi.DeviceLease{DeviceID: acmeDeviceID, Fence: 3, Online: opts.online},
		validator:     loadOpenAPIValidator(t),
		logBuf:        logBuf,
		logger:        logger,
		clock:         clk,
	}

	var cmdsPort ports.Commands
	if opts.withCommands {
		cmdsPort = cmds
	}
	var fwdPort ports.Forwarder
	if opts.withForwarder {
		fwdPort = fwd
	}
	var leaseRes routinesapi.LeaseResolver
	if opts.withLease {
		leaseRes = routinesapi.LeaseResolverFunc(func(_ context.Context, _ string) (routinesapi.DeviceLease, error) {
			if fx.leaseErr != nil {
				return routinesapi.DeviceLease{}, fx.leaseErr
			}
			return fx.lease, nil
		})
	}

	handler, err := routinesapi.NewHandler(routinesapi.Config{
		Routines:  rStore.Routines(),
		Triggers:  rStore.Triggers(),
		Runs:      rStore.Runs(),
		Bots:      bStore.Bots(),
		Workflows: pStore.RoutineWorkflows(),
		Steps:     pStore.RoutineSteps(),
		StepRuns:  pStore.RoutineStepRuns(),
		Tx:        rStore,
		Commands:  cmdsPort,
		Forwarder: fwdPort,
		Leases:    leaseRes,
		Bus:       bus,
		Enforcer:  enf,
		Auditor:   auditor,
		Clock:     clk,
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}
	fx.handler = handler

	authzMW, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	mws := []gen.MiddlewareFunc{
		httpx.RateLimit(httpx.RateLimitConfig{Requests: 1000, Window: time.Minute, Clock: clk}),
		authzMW.Handler,
	}
	if opts.withIdemp {
		idempRepo := corefakes.NewMemoryRepo(httpx.IdempotencyRecordID, corefakes.WithClone(httpx.CloneIdempotencyRecord))
		mws = append(mws, httpx.Idempotency(httpx.IdempotencyConfig{Repo: idempRepo, Clock: clk}))
	}

	r := chi.NewRouter()
	srv := routinesapi.WrapServer(gen.Unimplemented{}, handler)
	gen.MountPlanned(r, srv,
		gen.WithPlannedMiddlewares(mws...),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)
	fx.router = r
	return fx
}

func mintToken(t *testing.T, email, account string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        10 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

func (fx *cloudFixture) do(
	t *testing.T,
	method string,
	path string,
	token string,
	body any,
	headers map[string]string,
	validate bool,
) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			reader = strings.NewReader(v)
		case []byte:
			reader = bytes.NewReader(v)
		default:
			encoded, err := json.Marshal(v)
			if err != nil {
				t.Fatalf("marshal request body: %v", err)
			}
			reader = bytes.NewReader(encoded)
		}
	}
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+path, reader)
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
	fx.router.ServeHTTP(rec, req)
	if validate {
		fx.validator.assertResponse(t, req, rec)
	}
	return rec
}

func mustDecodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode JSON (status=%d, body=%s): %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

// --- AC-1: All 7 base operations + CR-009 step runs match OpenAPI status & body ---

func TestAC1_AllRoutineOperationsAllowedPersonas(t *testing.T) {
	fx := setupCloudFixture(t, fixtureOpts{
		online:       true,
		withLease:    true,
		withCommands: true,
	})
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	memberTok := mintToken(t, "member@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")

	// 1. createRoutine (POST /api/v1/bots/{botId}/routines)
	createRec := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":           "Morning brief",
		"instruction":    "Summarize calendar, inbox, and overnight alerts.",
		"enabled":        true,
		"remember_items": true,
		"retry":          "safe",
		"triggers": []map[string]any{
			{
				"kind": "schedule",
				"spec": map[string]any{"preset": "weekdays", "hour": 8, "minute": 0, "tz": "America/New_York"},
			},
		},
	}, nil, true)
	if createRec.Code != http.StatusOK {
		t.Fatalf("createRoutine: expected 200, got %d (%s)", createRec.Code, createRec.Body.String())
	}
	created := mustDecodeJSON[gen.Routine](t, createRec)
	if created.Id == nil || *created.Id == "" {
		t.Fatalf("createRoutine: expected non-empty id")
	}
	if created.Version == nil || *created.Version != 1 {
		t.Fatalf("createRoutine: expected version=1, got %v", created.Version)
	}
	if created.WorkflowMode == nil || *created.WorkflowMode != "single" {
		t.Fatalf("createRoutine: expected default workflow_mode=single, got %v", created.WorkflowMode)
	}
	if created.Triggers == nil || len(*created.Triggers) != 1 {
		t.Fatalf("createRoutine: expected 1 trigger, got %v", created.Triggers)
	}
	if created.CommandSeq == nil || *created.CommandSeq != 1 {
		t.Fatalf("createRoutine: expected command_seq=1, got %v", created.CommandSeq)
	}
	routineID := *created.Id

	// Create a second routine as member@acme.test to verify member write + cursor pagination.
	createRec2 := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", memberTok, map[string]any{
		"name":        "Build watch",
		"instruction": "Check CI status every 15 minutes.",
	}, nil, true)
	if createRec2.Code != http.StatusOK {
		t.Fatalf("member createRoutine: expected 200, got %d (%s)", createRec2.Code, createRec2.Body.String())
	}

	// 2. listRoutines with pagination (GET /api/v1/bots/{botId}/routines?limit=1) as viewer@acme.test
	listPage1 := fx.do(t, http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines?limit=1", viewerTok, nil, nil, true)
	if listPage1.Code != http.StatusOK {
		t.Fatalf("listRoutines page 1: expected 200, got %d (%s)", listPage1.Code, listPage1.Body.String())
	}
	var p1 struct {
		Items      []gen.Routine `json:"items"`
		NextCursor string        `json:"next_cursor"`
	}
	p1 = mustDecodeJSON[struct {
		Items      []gen.Routine `json:"items"`
		NextCursor string        `json:"next_cursor"`
	}](t, listPage1)
	if len(p1.Items) != 1 || p1.NextCursor == "" {
		t.Fatalf("listRoutines page 1: expected 1 item and next_cursor, got %d / %q", len(p1.Items), p1.NextCursor)
	}
	if link := listPage1.Header().Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("listRoutines page 1: expected RFC 8288 Link header, got %q", link)
	}
	listPage2 := fx.do(t, http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines?limit=1&cursor="+p1.NextCursor, viewerTok, nil, nil, true)
	if listPage2.Code != http.StatusOK {
		t.Fatalf("listRoutines page 2: expected 200, got %d", listPage2.Code)
	}

	// 3. getRoutine (GET /api/v1/routines/{routineId})
	getRec := fx.do(t, http.MethodGet, "/api/v1/routines/"+routineID, viewerTok, nil, nil, true)
	if getRec.Code != http.StatusOK {
		t.Fatalf("getRoutine: expected 200, got %d (%s)", getRec.Code, getRec.Body.String())
	}
	got := mustDecodeJSON[gen.Routine](t, getRec)
	if got.Name == nil || *got.Name != "Morning brief" {
		t.Fatalf("getRoutine: expected name 'Morning brief', got %v", got.Name)
	}

	// 4. updateRoutine (PATCH /api/v1/routines/{routineId}) + 409 on stale base_version
	updRec := fx.do(t, http.MethodPatch, "/api/v1/routines/"+routineID, ownerTok, map[string]any{
		"name":         "Morning brief v2",
		"enabled":      false,
		"base_version": 1,
	}, nil, true)
	if updRec.Code != http.StatusOK {
		t.Fatalf("updateRoutine: expected 200, got %d (%s)", updRec.Code, updRec.Body.String())
	}
	updated := mustDecodeJSON[gen.Routine](t, updRec)
	if updated.Version == nil || *updated.Version != 2 || updated.Enabled == nil || *updated.Enabled {
		t.Fatalf("updateRoutine: expected version=2 enabled=false, got v=%v enabled=%v", updated.Version, updated.Enabled)
	}

	staleRec := fx.do(t, http.MethodPatch, "/api/v1/routines/"+routineID, ownerTok, map[string]any{
		"name":         "Stale write",
		"base_version": 1,
	}, nil, true)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("stale updateRoutine: expected 409, got %d (%s)", staleRec.Code, staleRec.Body.String())
	}

	// 5. runRoutineNow (POST /api/v1/routines/{routineId}/run)
	runRec := fx.do(t, http.MethodPost, "/api/v1/routines/"+routineID+"/run", ownerTok, map[string]any{
		"event_id": "manual-ac1-001",
		"payload":  map[string]any{"reason": "ac1_test"},
	}, nil, true)
	if runRec.Code != http.StatusOK {
		t.Fatalf("runRoutineNow: expected 200, got %d (%s)", runRec.Code, runRec.Body.String())
	}
	runResp := mustDecodeJSON[gen.Routine](t, runRec)
	if runResp.FireId == nil || *runResp.FireId == "" || runResp.Status == nil || *runResp.Status != "dispatched" {
		t.Fatalf("runRoutineNow: expected fire_id and status=dispatched, got %+v", runResp)
	}
	fireID := *runResp.FireId

	// 6. listRoutineRuns (GET /api/v1/routines/{routineId}/runs)
	runsRec := fx.do(t, http.MethodGet, "/api/v1/routines/"+routineID+"/runs", viewerTok, nil, nil, true)
	if runsRec.Code != http.StatusOK {
		t.Fatalf("listRoutineRuns: expected 200, got %d (%s)", runsRec.Code, runsRec.Body.String())
	}
	runsBody := mustDecodeJSON[struct {
		Items []gen.Routine `json:"items"`
	}](t, runsRec)
	if len(runsBody.Items) != 1 || runsBody.Items[0].FireId == nil || *runsBody.Items[0].FireId != fireID {
		t.Fatalf("listRoutineRuns: expected 1 run with fire_id=%s, got %+v", fireID, runsBody.Items)
	}

	// 7. listRoutineRunSteps (GET /api/v1/routines/{routineId}/runs/{fireId}/steps)
	stepsRec := fx.do(t, http.MethodGet, "/api/v1/routines/"+routineID+"/runs/"+fireID+"/steps", viewerTok, nil, nil, true)
	if stepsRec.Code != http.StatusOK {
		t.Fatalf("listRoutineRunSteps: expected 200, got %d (%s)", stepsRec.Code, stepsRec.Body.String())
	}
	stepsBody := mustDecodeJSON[gen.RoutineRunStepsPage](t, stepsRec)
	if stepsBody.FireId != fireID || stepsBody.RoutineId != routineID || stepsBody.WorkflowMode != "single" {
		t.Fatalf("listRoutineRunSteps: unexpected page %+v", stepsBody)
	}

	// 8. deleteRoutine (DELETE /api/v1/routines/{routineId})
	delRec := fx.do(t, http.MethodDelete, "/api/v1/routines/"+routineID, ownerTok, nil, nil, true)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("deleteRoutine: expected 204, got %d (%s)", delRec.Code, delRec.Body.String())
	}
	afterDel := fx.do(t, http.MethodGet, "/api/v1/routines/"+routineID, ownerTok, nil, nil, true)
	if afterDel.Code != http.StatusNotFound {
		t.Fatalf("getRoutine after delete: expected 404, got %d", afterDel.Code)
	}

	// Verify cloud-to-bot sync commands were enqueued in order.
	cmds := fx.commands.List()
	wantTypes := []string{
		routinesapi.CommandTypeRoutineCreate,
		routinesapi.CommandTypeRoutineCreate,
		routinesapi.CommandTypeRoutineUpdate,
		routinesapi.CommandTypeRoutineFire,
		routinesapi.CommandTypeRoutineDelete,
	}
	if len(cmds) != len(wantTypes) {
		t.Fatalf("expected %d enqueued commands, got %d", len(wantTypes), len(cmds))
	}
	for i, wt := range wantTypes {
		if cmds[i].Type != wt {
			t.Fatalf("command[%d]: expected %s, got %s", i, wt, cmds[i].Type)
		}
	}
}

// --- AC-2: Invalid body on writes returns 422 application/problem+json with JSON pointer ---

func TestAC2_InvalidWriteBodiesReturn422WithJSONPointer(t *testing.T) {
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Create one valid routine to target with invalid PATCH and RUN bodies.
	rec := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Valid baseline",
		"instruction": "Do work",
	}, nil, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("seed valid routine: %d (%s)", rec.Code, rec.Body.String())
	}
	routineID := *mustDecodeJSON[gen.Routine](t, rec).Id

	cases := []struct {
		name        string
		method      string
		path        string
		body        any
		wantPointer string
	}{
		{
			name:        "create_missing_name",
			method:      http.MethodPost,
			path:        "/api/v1/bots/" + atlasBotID + "/routines",
			body:        map[string]any{"instruction": "hello"},
			wantPointer: "/name",
		},
		{
			name:        "create_missing_instruction_single",
			method:      http.MethodPost,
			path:        "/api/v1/bots/" + atlasBotID + "/routines",
			body:        map[string]any{"name": "No prompt"},
			wantPointer: "/instruction",
		},
		{
			name:        "create_invalid_retry",
			method:      http.MethodPost,
			path:        "/api/v1/bots/" + atlasBotID + "/routines",
			body:        map[string]any{"name": "Bad retry", "instruction": "x", "retry": "always"},
			wantPointer: "/retry",
		},
		{
			name:        "create_invalid_workflow_mode",
			method:      http.MethodPost,
			path:        "/api/v1/bots/" + atlasBotID + "/routines",
			body:        map[string]any{"name": "Bad mode", "instruction": "x", "workflow_mode": "mesh"},
			wantPointer: "/workflow_mode",
		},
		{
			name:   "create_invalid_trigger_kind",
			method: http.MethodPost,
			path:   "/api/v1/bots/" + atlasBotID + "/routines",
			body: map[string]any{
				"name":        "Bad trigger",
				"instruction": "x",
				"triggers":    []map[string]any{{"kind": "telepathy"}},
			},
			wantPointer: "/triggers/0/kind",
		},
		{
			name:   "create_watch_interval_below_minimum",
			method: http.MethodPost,
			path:   "/api/v1/bots/" + atlasBotID + "/routines",
			body: map[string]any{
				"name":        "Fast watch",
				"instruction": "x",
				"triggers":    []map[string]any{{"kind": "watch", "spec": map[string]any{"interval_seconds": 60}}},
			},
			wantPointer: "/triggers/0/spec/interval_seconds",
		},
		{
			name:        "update_empty_patch",
			method:      http.MethodPatch,
			path:        "/api/v1/routines/" + routineID,
			body:        map[string]any{},
			wantPointer: "/",
		},
		{
			name:        "update_bad_enabled_type",
			method:      http.MethodPatch,
			path:        "/api/v1/routines/" + routineID,
			body:        map[string]any{"enabled": "yes"},
			wantPointer: "/enabled",
		},
		{
			name:        "run_invalid_scheduled_at",
			method:      http.MethodPost,
			path:        "/api/v1/routines/" + routineID + "/run",
			body:        map[string]any{"scheduled_at": "not-a-timestamp"},
			wantPointer: "/scheduled_at",
		},
		{
			name:        "run_invalid_payload_type",
			method:      http.MethodPost,
			path:        "/api/v1/routines/" + routineID + "/run",
			body:        map[string]any{"payload": "must-be-object"},
			wantPointer: "/payload",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := fx.do(t, tc.method, tc.path, ownerTok, tc.body, nil, true)
			if resp.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s: expected 422, got %d (%s)", tc.name, resp.Code, resp.Body.String())
			}
			if ct := resp.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("%s: expected %s, got %q", tc.name, httpx.ContentTypeProblemJSON, ct)
			}
			prob := mustDecodeJSON[httpx.Problem](t, resp)
			if prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("%s: expected code %q, got %q", tc.name, httpx.CodeValidationFailed, prob.Code)
			}
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("%s: expected pointer %q, got %q (detail=%q)", tc.name, tc.wantPointer, prob.Pointer, prob.Detail)
			}
		})
	}

	// Enforce 50-routines-per-bot cap (1 already created above; seed 49 more).
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	for i := 0; i < fire.MaxRoutinesPerBot-1; i++ {
		if err := fx.routinesStore.Routines().Put(acmeCtx, storeroutines.Routine{
			ID:          storeroutines.NewULID(),
			AccountID:   acmeAccountID,
			BotID:       atlasBotID,
			Name:        fmt.Sprintf("Cap routine %02d", i),
			Instruction: "check",
			Enabled:     true,
			Retry:       "none",
			Version:     1,
		}); err != nil {
			t.Fatalf("seed cap routine %d: %v", i, err)
		}
	}
	overCap := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Routine 51",
		"instruction": "Should fail cap",
	}, nil, true)
	if overCap.Code != http.StatusUnprocessableEntity {
		t.Fatalf("51st routine: expected 422, got %d (%s)", overCap.Code, overCap.Body.String())
	}
	capProb := mustDecodeJSON[httpx.Problem](t, overCap)
	if capProb.Pointer != "/bot_id" {
		t.Fatalf("51st routine: expected pointer /bot_id, got %q", capProb.Pointer)
	}
}

// --- AC-3: OpenAPI metadata & contract validation for all 8 operations ---

func TestAC3_OpenAPIContractResponsesMatchSpec(t *testing.T) {
	v := loadOpenAPIValidator(t)

	expected := map[string]struct {
		method string
		path   string
		act    string
	}{
		"listRoutines":        {http.MethodGet, "/api/v1/bots/{botId}/routines", "read"},
		"createRoutine":       {http.MethodPost, "/api/v1/bots/{botId}/routines", "write"},
		"getRoutine":          {http.MethodGet, "/api/v1/routines/{routineId}", "read"},
		"updateRoutine":       {http.MethodPatch, "/api/v1/routines/{routineId}", "write"},
		"deleteRoutine":       {http.MethodDelete, "/api/v1/routines/{routineId}", "write"},
		"runRoutineNow":       {http.MethodPost, "/api/v1/routines/{routineId}/run", "write"},
		"listRoutineRuns":     {http.MethodGet, "/api/v1/routines/{routineId}/runs", "read"},
		"listRoutineRunSteps": {http.MethodGet, "/api/v1/routines/{routineId}/runs/{fireId}/steps", "read"},
	}

	for opID, want := range expected {
		pi := v.doc.Paths.Find(want.path)
		if pi == nil {
			t.Fatalf("OpenAPI spec missing path %s", want.path)
		}
		op := pi.GetOperation(want.method)
		if op == nil {
			t.Fatalf("OpenAPI spec missing %s %s", want.method, want.path)
		}
		if op.OperationID != opID {
			t.Fatalf("%s %s: expected operationId %q, got %q", want.method, want.path, opID, op.OperationID)
		}
		if status, _ := op.Extensions["x-status"].(string); status != "implemented" {
			t.Fatalf("%s: expected x-status=implemented, got %v", opID, op.Extensions["x-status"])
		}
		if ticket, _ := op.Extensions["x-ticket"].(string); ticket != "API-ROUTINES" {
			t.Fatalf("%s: expected x-ticket=API-ROUTINES, got %v", opID, op.Extensions["x-ticket"])
		}
		authz, ok := op.Extensions["x-authz"].(map[string]any)
		if !ok || authz["obj"] != "routine" || authz["act"] != want.act {
			t.Fatalf("%s: expected x-authz {obj:routine, act:%s}, got %v", opID, want.act, op.Extensions["x-authz"])
		}
	}
}

// --- AC-4: Seeded owner@acme.test performing read on routine in org acme is allowed ---

func TestAC4_CasbinAllowSeededOwnerAcmeReadRoutine(t *testing.T) {
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Seed a routine and run in acme.
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	rid := storeroutines.NewULID()
	tid := storeroutines.NewULID()
	fid := fire.FireID(rid, tid, fx.clock.Now(), "ac4")
	if err := fx.routinesStore.Routines().Put(acmeCtx, storeroutines.Routine{
		ID: rid, AccountID: acmeAccountID, BotID: atlasBotID, Name: "Morning brief", Instruction: "Check calendar", Enabled: true, Retry: "safe", Version: 1,
	}); err != nil {
		t.Fatalf("seed routine: %v", err)
	}
	if _, err := fx.routinesStore.Runs().ClaimFire(acmeCtx, storeroutines.RoutineRun{
		FireID: fid, AccountID: acmeAccountID, RoutineID: rid, TriggerID: tid, ScheduledAt: fx.clock.Now(), Status: "done", CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed run: %v", err)
	}

	for _, path := range []string{
		"/api/v1/bots/" + atlasBotID + "/routines",
		"/api/v1/routines/" + rid,
		"/api/v1/routines/" + rid + "/runs",
		"/api/v1/routines/" + rid + "/runs/" + fid + "/steps",
	} {
		rec := fx.do(t, http.MethodGet, path, ownerTok, nil, nil, true)
		if rec.Code != http.StatusOK {
			t.Fatalf("owner@acme.test GET %s: expected 200, got %d (%s)", path, rec.Code, rec.Body.String())
		}
	}
}

// --- AC-5: approver@acme.test gets 403 forbidden; owner@globex.test gets 404 cross-tenant ---

func TestAC5_CasbinDenyApprover403AndCrossTenantGlobex404(t *testing.T) {
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})
	approverTok := mintToken(t, "approver@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	// Seed an acme routine with a secret-looking name to confirm zero leakage in 404/audit/logs.
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	rid := storeroutines.NewULID()
	tid := storeroutines.NewULID()
	fid := fire.FireID(rid, tid, fx.clock.Now(), "ac5")
	secretRoutineName := "TopSecret-Acme-Routine-Name"
	secretInstruction := "DO_NOT_LOG_THIS_INSTRUCTION_CONTENT"
	if err := fx.routinesStore.Routines().Put(acmeCtx, storeroutines.Routine{
		ID: rid, AccountID: acmeAccountID, BotID: atlasBotID, Name: secretRoutineName, Instruction: secretInstruction, Enabled: true, Retry: "none", Version: 1,
	}); err != nil {
		t.Fatalf("seed acme routine: %v", err)
	}
	if _, err := fx.routinesStore.Runs().ClaimFire(acmeCtx, storeroutines.RoutineRun{
		FireID: fid, AccountID: acmeAccountID, RoutineID: rid, TriggerID: tid, ScheduledAt: fx.clock.Now(), Status: "done", CreatedAt: fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed acme run: %v", err)
	}

	// 1. approver@acme.test lacks routine:read and routine:write -> 403 forbidden everywhere.
	approverChecks := []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/v1/bots/" + atlasBotID + "/routines", nil},
		{http.MethodPost, "/api/v1/bots/" + atlasBotID + "/routines", map[string]any{"name": "x", "instruction": "y"}},
		{http.MethodGet, "/api/v1/routines/" + rid, nil},
		{http.MethodPatch, "/api/v1/routines/" + rid, map[string]any{"enabled": false}},
		{http.MethodDelete, "/api/v1/routines/" + rid, nil},
		{http.MethodPost, "/api/v1/routines/" + rid + "/run", map[string]any{}},
		{http.MethodGet, "/api/v1/routines/" + rid + "/runs", nil},
		{http.MethodGet, "/api/v1/routines/" + rid + "/runs/" + fid + "/steps", nil},
	}
	for _, tc := range approverChecks {
		rec := fx.do(t, tc.method, tc.path, approverTok, tc.body, nil, true)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("approver@acme.test %s %s: expected 403, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		prob := mustDecodeJSON[httpx.Problem](t, rec)
		if prob.Code != httpx.CodeForbidden {
			t.Fatalf("approver@acme.test %s %s: expected code=forbidden, got %q", tc.method, tc.path, prob.Code)
		}
	}

	// 2. viewer@acme.test has routine:read (200) but lacks routine:write -> 403 forbidden on writes.
	viewerRead := fx.do(t, http.MethodGet, "/api/v1/routines/"+rid, viewerTok, nil, nil, true)
	if viewerRead.Code != http.StatusOK {
		t.Fatalf("viewer@acme.test GET routine: expected 200, got %d", viewerRead.Code)
	}
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/bots/" + atlasBotID + "/routines", map[string]any{"name": "x", "instruction": "y"}},
		{http.MethodPatch, "/api/v1/routines/" + rid, map[string]any{"enabled": false}},
		{http.MethodDelete, "/api/v1/routines/" + rid, nil},
		{http.MethodPost, "/api/v1/routines/" + rid + "/run", map[string]any{}},
	} {
		rec := fx.do(t, tc.method, tc.path, viewerTok, tc.body, nil, true)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer@acme.test %s %s: expected 403, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	// 3. owner@globex.test addressing acme's bot/routine -> 404 not_found with zero existence leak.
	for _, tc := range approverChecks {
		rec := fx.do(t, tc.method, tc.path, globexTok, tc.body, nil, true)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("owner@globex.test %s %s: expected 404, got %d (%s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), secretRoutineName) {
			t.Fatalf("owner@globex.test 404 leaked target name in response body")
		}
	}

	// Confirm cross-tenant refusal audit rows exist and omit target name.
	audits := fx.auditor.Events()
	if len(audits) == 0 {
		t.Fatalf("expected refusal audit rows for cross-tenant 404 attempts")
	}
	for _, ev := range audits {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), secretRoutineName) {
			t.Fatalf("audit event leaked cross-tenant target name: %s", string(raw))
		}
	}

	// 4. Unauthenticated request -> 401 invalid_credentials.
	unauth := fx.do(t, http.MethodGet, "/api/v1/routines/"+rid, "", nil, nil, true)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET routine: expected 401, got %d", unauth.Code)
	}

	// 5. Log hygiene: never log tokens, emails on auth refusal, or instruction text.
	logs := fx.logBuf.String()
	for _, forbidden := range []string{approverTok, globexTok, secretInstruction, "approver@acme.test"} {
		if strings.Contains(logs, forbidden) {
			t.Fatalf("structured logs leaked sensitive string %q", forbidden)
		}
	}
}

// --- AC-6: Verify seeded flow, offline command queueing, 503 bot_offline, and Idempotency-Key ---

func TestAC6_VerifySeededIngressFlowAndOfflineBehaviors(t *testing.T) {
	// Part A: Online seeded flow matching the ticket's Verify AC + Idempotency-Key replay.
	fxOnline := setupCloudFixture(t, fixtureOpts{
		online:       true,
		withLease:    true,
		withCommands: true,
		withIdemp:    true,
	})
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Seed morning-brief on acme/atlas, verify GET /api/v1/bots/{botId}/routines returns documented 2xx.
	idempHeaders := map[string]string{"Idempotency-Key": "create-morning-brief-ac6"}
	c1 := fxOnline.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "morning-brief",
		"instruction": "Deliver daily executive brief",
	}, idempHeaders, true)
	if c1.Code != http.StatusOK {
		t.Fatalf("create morning-brief: expected 200, got %d (%s)", c1.Code, c1.Body.String())
	}
	r1 := mustDecodeJSON[gen.Routine](t, c1)

	// Replaying with the same Idempotency-Key returns identical routine ID without duplicating.
	c2 := fxOnline.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "morning-brief",
		"instruction": "Deliver daily executive brief",
	}, idempHeaders, true)
	if c2.Code != http.StatusOK {
		t.Fatalf("idempotent replay: expected 200, got %d", c2.Code)
	}
	r2 := mustDecodeJSON[gen.Routine](t, c2)
	if *r1.Id != *r2.Id {
		t.Fatalf("idempotent replay created duplicate routine: %s vs %s", *r1.Id, *r2.Id)
	}

	listRec := fxOnline.do(t, http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, nil, nil, true)
	if listRec.Code != http.StatusOK {
		t.Fatalf("Verify GET /api/v1/bots/{botId}/routines: expected 200, got %d", listRec.Code)
	}
	listed := mustDecodeJSON[struct {
		Items []gen.Routine `json:"items"`
	}](t, listRec)
	if len(listed.Items) != 1 || *listed.Items[0].Name != "morning-brief" {
		t.Fatalf("expected 1 morning-brief routine, got %+v", listed.Items)
	}

	// Part B: Offline bot queues config writes (202 queued:true) and runRoutineNow (202 pending, queued:true).
	fxOffline := setupCloudFixture(t, fixtureOpts{
		online:       false,
		withLease:    true,
		withCommands: true,
	})
	offCreate := fxOffline.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Offline queued routine",
		"instruction": "Run when back online",
	}, nil, true)
	if offCreate.Code != http.StatusAccepted {
		t.Fatalf("offline createRoutine: expected 202, got %d (%s)", offCreate.Code, offCreate.Body.String())
	}
	offRoutine := mustDecodeJSON[gen.Routine](t, offCreate)
	if offRoutine.Queued == nil || !*offRoutine.Queued {
		t.Fatalf("offline createRoutine: expected queued=true")
	}

	offUpd := fxOffline.do(t, http.MethodPatch, "/api/v1/routines/"+*offRoutine.Id, ownerTok, map[string]any{
		"name": "Offline updated routine",
	}, nil, true)
	if offUpd.Code != http.StatusAccepted {
		t.Fatalf("offline updateRoutine: expected 202, got %d (%s)", offUpd.Code, offUpd.Body.String())
	}

	offRun := fxOffline.do(t, http.MethodPost, "/api/v1/routines/"+*offRoutine.Id+"/run", ownerTok, map[string]any{
		"event_id": "offline-run-1",
	}, nil, true)
	if offRun.Code != http.StatusAccepted {
		t.Fatalf("offline runRoutineNow (queued): expected 202, got %d (%s)", offRun.Code, offRun.Body.String())
	}
	offRunBody := mustDecodeJSON[gen.Routine](t, offRun)
	if offRunBody.Queued == nil || !*offRunBody.Queued || offRunBody.Status == nil || *offRunBody.Status != "pending" {
		t.Fatalf("offline runRoutineNow: expected queued=true status=pending, got %+v", offRunBody)
	}

	// Explicit require_online:true returns 503 bot_offline.
	reqOnline := fxOffline.do(t, http.MethodPost, "/api/v1/routines/"+*offRoutine.Id+"/run", ownerTok, map[string]any{
		"require_online": true,
	}, nil, true)
	if reqOnline.Code != http.StatusServiceUnavailable {
		t.Fatalf("require_online offline run: expected 503, got %d (%s)", reqOnline.Code, reqOnline.Body.String())
	}
	if p := mustDecodeJSON[httpx.Problem](t, reqOnline); p.Code != httpx.CodeBotOffline {
		t.Fatalf("expected problem code bot_offline, got %q", p.Code)
	}

	offDel := fxOffline.do(t, http.MethodDelete, "/api/v1/routines/"+*offRoutine.Id, ownerTok, nil, nil, true)
	if offDel.Code != http.StatusNoContent || offDel.Header().Get(routinesapi.HeaderQueued) != "true" {
		t.Fatalf("offline deleteRoutine: expected 204 with X-Hugo-Queued=true, got %d / %q",
			offDel.Code, offDel.Header().Get(routinesapi.HeaderQueued))
	}

	// Part C: Live Forwarder returning ErrBotOffline without Commands returns 503 bot_offline.
	fxFwdOffline := setupCloudFixture(t, fixtureOpts{
		online:        true,
		withLease:     true,
		withCommands:  false,
		withForwarder: true,
		forwarderErr:  ports.ErrBotOffline,
	})
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	rid := storeroutines.NewULID()
	if err := fxFwdOffline.routinesStore.Routines().Put(acmeCtx, storeroutines.Routine{
		ID: rid, AccountID: acmeAccountID, BotID: atlasBotID, Name: "Live forward target", Instruction: "ping", Enabled: true, Retry: "none", Version: 1,
	}); err != nil {
		t.Fatalf("seed routine: %v", err)
	}
	fwd503 := fxFwdOffline.do(t, http.MethodPost, "/api/v1/routines/"+rid+"/run", ownerTok, map[string]any{}, nil, true)
	if fwd503.Code != http.StatusServiceUnavailable {
		t.Fatalf("forwarder ErrBotOffline: expected 503, got %d (%s)", fwd503.Code, fwd503.Body.String())
	}
	if p := mustDecodeJSON[httpx.Problem](t, fwd503); p.Code != httpx.CodeBotOffline {
		t.Fatalf("expected code bot_offline, got %q", p.Code)
	}
}

// --- AC-7: Bot-side appliers, local hugod handler, and hugo-cloud WireApp ---

func TestAC7_AppliersLocalHandlerAndWireApp(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "local_hugod_routines.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	core, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = core.Close() })
	if err := core.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	clk := fixedClock{now: time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)}
	rStore, err := storeroutines.NewFromGORM(storeroutines.DialectSQLite, core.DB())
	if err != nil {
		t.Fatalf("storeroutines.NewFromGORM: %v", err)
	}
	bStore, err := storebots.New(core.DB(), storebots.DialectSQLite, storebots.WithClock(clk))
	if err != nil {
		t.Fatalf("storebots.New: %v", err)
	}
	pStore, err := prodcapstore.NewFromGORM(core.DB(), prodcapstore.DialectSQLite, prodcapstore.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcapstore.NewFromGORM: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := bStore.Bots().Put(acmeCtx, storebots.Bot{
		ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas", Version: 1, CreatedAt: clk.Now(),
	}); err != nil {
		t.Fatalf("seed local bot: %v", err)
	}

	// 1. Test bot-side RegisterAppliers across all 4 command types.
	reg := newFakeApplierRegistry()
	bus := &fakeBus{}
	firedCount := 0
	if err := routinesapi.RegisterAppliers(reg, routinesapi.ApplierConfig{
		Routines:  rStore.Routines(),
		Triggers:  rStore.Triggers(),
		Runs:      rStore.Runs(),
		Workflows: pStore.RoutineWorkflows(),
		Steps:     pStore.RoutineSteps(),
		StepRuns:  pStore.RoutineStepRuns(),
		Tx:        rStore,
		Bus:       bus,
		FireRunner: routinesapi.FireRunnerFunc(func(_ context.Context, _ cloudsched.RoutineFireCommand) error {
			firedCount++
			return nil
		}),
		Clock: clk,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	rid := storeroutines.NewULID()
	tid := storeroutines.NewULID()
	createPayload, _ := json.Marshal(routinesapi.RoutineSyncPayload{
		Routine: storeroutines.Routine{
			ID: rid, AccountID: acmeAccountID, BotID: atlasBotID, Name: "Synced DAG", Instruction: "Brief", Enabled: true, Retry: "safe", Version: 1,
		},
		WorkflowMode: portprodcap.WorkflowModeDAG,
		Triggers:     []storeroutines.RoutineTrigger{{ID: tid, AccountID: acmeAccountID, RoutineID: rid, Kind: "manual", Spec: storeroutines.JSONB(`{}`)}},
		Steps: []prodcapstore.RoutineStep{
			{ID: storeroutines.NewULID(), AccountID: acmeAccountID, RoutineID: rid, StepKey: "fetch", Title: "Fetch", StepOrder: 1, DependsOn: "[]", ToolOrPrompt: "{}", TimeoutSec: 60, RetryPolicy: "{}", OnFailure: "abort"},
			{ID: storeroutines.NewULID(), AccountID: acmeAccountID, RoutineID: rid, StepKey: "compile", Title: "Compile", StepOrder: 2, DependsOn: `["fetch"]`, ToolOrPrompt: "{}", TimeoutSec: 60, RetryPolicy: "{}", OnFailure: "abort"},
		},
	})
	res, err := reg.Dispatch(acmeCtx, ports.Command{DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID, Type: routinesapi.CommandTypeRoutineCreate, Payload: createPayload})
	if err != nil || res.Rejected {
		t.Fatalf("applyCreate: err=%v rejected=%v reason=%s", err, res.Rejected, res.Reason)
	}

	// Reject cyclic DAG on applyUpdate.
	cyclicPayload, _ := json.Marshal(routinesapi.RoutineSyncPayload{
		Routine:      storeroutines.Routine{ID: rid, AccountID: acmeAccountID, BotID: atlasBotID, Name: "Cyclic", Version: 2},
		WorkflowMode: portprodcap.WorkflowModeDAG,
		BaseVersion:  1,
		Steps: []prodcapstore.RoutineStep{
			{ID: storeroutines.NewULID(), RoutineID: rid, StepKey: "a", Title: "A", StepOrder: 1, DependsOn: `["b"]`, ToolOrPrompt: "{}", TimeoutSec: 60, RetryPolicy: "{}", OnFailure: "abort"},
			{ID: storeroutines.NewULID(), RoutineID: rid, StepKey: "b", Title: "B", StepOrder: 2, DependsOn: `["a"]`, ToolOrPrompt: "{}", TimeoutSec: 60, RetryPolicy: "{}", OnFailure: "abort"},
		},
	})
	cycRes, err := reg.Dispatch(acmeCtx, ports.Command{DeviceID: acmeDeviceID, CSeq: 2, AccountID: acmeAccountID, Type: routinesapi.CommandTypeRoutineUpdate, Payload: cyclicPayload})
	if err != nil || !cycRes.Rejected || cycRes.Reason != "invalid_dag" {
		t.Fatalf("applyUpdate cyclic: expected rejected invalid_dag, got err=%v res=%+v", err, cycRes)
	}

	// Stale base_version rejected with version_conflict.
	staleUpd, _ := json.Marshal(routinesapi.RoutineSyncPayload{
		Routine:      storeroutines.Routine{ID: rid, AccountID: acmeAccountID, BotID: atlasBotID, Name: "Stale", Version: 3},
		WorkflowMode: portprodcap.WorkflowModeSingle,
		BaseVersion:  99,
	})
	staleRes, err := reg.Dispatch(acmeCtx, ports.Command{DeviceID: acmeDeviceID, CSeq: 3, AccountID: acmeAccountID, Type: routinesapi.CommandTypeRoutineUpdate, Payload: staleUpd})
	if err != nil || !staleRes.Rejected || staleRes.Reason != "version_conflict" {
		t.Fatalf("applyUpdate stale: expected version_conflict, got err=%v res=%+v", err, staleRes)
	}

	// routine.fire runs once and deduplicates replay on identical fire_id.
	fid := fire.FireID(rid, tid, clk.Now(), "ev-1")
	firePayload, _ := json.Marshal(cloudsched.RoutineFireCommand{
		FireID: fid, RoutineID: rid, TriggerID: tid, BotID: atlasBotID, TriggerKind: fire.TriggerManual, ScheduledAt: clk.Now(),
	})
	for attempt := 1; attempt <= 2; attempt++ {
		fRes, fErr := reg.Dispatch(acmeCtx, ports.Command{DeviceID: acmeDeviceID, CSeq: int64(3 + attempt), AccountID: acmeAccountID, Type: routinesapi.CommandTypeRoutineFire, Payload: firePayload})
		if fErr != nil || fRes.Rejected {
			t.Fatalf("applyFire attempt %d: err=%v res=%+v", attempt, fErr, fRes)
		}
	}
	if firedCount != 1 {
		t.Fatalf("expected routine.fire to execute exactly once across duplicate deliveries, got %d", firedCount)
	}

	// routine.delete removes routine and is idempotent on replay.
	delPayload, _ := json.Marshal(routinesapi.RoutineDeletePayload{RoutineID: rid, BotID: atlasBotID})
	for attempt := 1; attempt <= 2; attempt++ {
		dRes, dErr := reg.Dispatch(acmeCtx, ports.Command{DeviceID: acmeDeviceID, CSeq: int64(5 + attempt), AccountID: acmeAccountID, Type: routinesapi.CommandTypeRoutineDelete, Payload: delPayload})
		if dErr != nil || dRes.Rejected {
			t.Fatalf("applyDelete attempt %d: err=%v res=%+v", attempt, dErr, dRes)
		}
	}

	// 2. Test NewLocalHandler + WrapLocalServer serving hugod local HTTP requests.
	localFires := 0
	localHandler, err := routinesapi.NewLocalHandler(routinesapi.LocalConfig{
		Routines:  rStore.Routines(),
		Triggers:  rStore.Triggers(),
		Runs:      rStore.Runs(),
		Bots:      bStore.Bots(),
		Workflows: pStore.RoutineWorkflows(),
		Steps:     pStore.RoutineSteps(),
		StepRuns:  pStore.RoutineStepRuns(),
		Tx:        rStore,
		Bus:       bus,
		FireRunner: routinesapi.FireRunnerFunc(func(_ context.Context, _ cloudsched.RoutineFireCommand) error {
			localFires++
			return nil
		}),
		Clock: clk,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}
	localRouter := chi.NewRouter()
	gen.MountPlanned(localRouter, routinesapi.WrapLocalServer(gen.Unimplemented{}, localHandler),
		gen.WithPlannedMiddlewares(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				next.ServeHTTP(w, r.WithContext(ports.WithAccount(r.Context(), acmeAccountID)))
			})
		}),
	)

	reqCreate := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
		strings.NewReader(`{"name":"Local routine","instruction":"Check disk space"}`))
	reqCreate.Header.Set("Content-Type", "application/json")
	recCreate := httptest.NewRecorder()
	localRouter.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("local createRoutine: expected 200, got %d (%s)", recCreate.Code, recCreate.Body.String())
	}
	localRoutine := mustDecodeJSON[gen.Routine](t, recCreate)

	reqRun := httptest.NewRequest(http.MethodPost, "/api/v1/routines/"+*localRoutine.Id+"/run", strings.NewReader(`{}`))
	reqRun.Header.Set("Content-Type", "application/json")
	recRun := httptest.NewRecorder()
	localRouter.ServeHTTP(recRun, reqRun)
	if recRun.Code != http.StatusOK || localFires != 1 {
		t.Fatalf("local runRoutineNow: expected 200 and localFires=1, got %d / %d (%s)", recRun.Code, localFires, recRun.Body.String())
	}

	// 3. Test WireApp composition on *app.App alongside authzenforcer.WireApp.
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy for WireApp: %v", err)
	}
	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithAutoDeps(false),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", core)
				a.Repos.Register("routine_workflows", pStore.RoutineWorkflows())
				a.Repos.Register("routine_steps", pStore.RoutineSteps())
				a.Repos.Register("routine_step_runs", pStore.RoutineStepRuns())
			},
			authzenforcer.WireApp,
			routinesapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New with WireApp: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })
	if _, ok := cloudApp.Repos.Lookup("routines.handler"); !ok {
		t.Fatalf("WireApp did not register routines.handler on App.Repos")
	}
	// Verify unauthenticated request through wired cloudApp hits real authz middleware (401, not 501!).
	wRec := httptest.NewRecorder()
	wReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines", nil)
	cloudApp.Router.ServeHTTP(wRec, wReq)
	if wRec.Code != http.StatusUnauthorized {
		t.Fatalf("wired cloudApp unauthenticated GET routines: expected 401, got %d (%s)", wRec.Code, wRec.Body.String())
	}
}

// --- AC-CR009-1: single backward-compatibility, 12-step DAG creation + run steps + cycle rejection (422) ---

func TestACCR009_1_DAGWorkflow12StepsCycleRejectionAndRunSteps(t *testing.T) {
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 1. Existing single routine without workflow_mode remains 100% backward-compatible.
	singleRec := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Legacy single routine",
		"instruction": "Summarize inbox",
	}, nil, true)
	if singleRec.Code != http.StatusOK {
		t.Fatalf("legacy single routine: expected 200, got %d (%s)", singleRec.Code, singleRec.Body.String())
	}
	singleDTO := mustDecodeJSON[gen.Routine](t, singleRec)
	if singleDTO.WorkflowMode == nil || *singleDTO.WorkflowMode != "single" {
		t.Fatalf("legacy routine should default to workflow_mode=single, got %v", singleDTO.WorkflowMode)
	}

	// 2. Create a 12-step DAG routine ("My Morning Routine") with parallel waves -> 200 OK.
	twelveSteps := []map[string]any{
		{"step_key": "calendar", "title": "Fetch calendar", "step_order": 1, "depends_on": []string{}, "tool_or_prompt": map[string]any{"tool": "calendar.list"}, "timeout_sec": 60, "on_failure": "continue"},
		{"step_key": "inbox", "title": "Scan inbox", "step_order": 2, "depends_on": []string{}, "tool_or_prompt": map[string]any{"tool": "mail.unread"}, "timeout_sec": 60, "on_failure": "continue"},
		{"step_key": "slack", "title": "Digest Slack", "step_order": 3, "depends_on": []string{}, "tool_or_prompt": map[string]any{"tool": "slack.digest"}, "timeout_sec": 60, "on_failure": "continue"},
		{"step_key": "teams", "title": "Digest Teams", "step_order": 4, "depends_on": []string{}, "tool_or_prompt": map[string]any{"tool": "teams.digest"}, "timeout_sec": 60, "on_failure": "continue"},
		{"step_key": "jira", "title": "Jira sprint delta", "step_order": 5, "depends_on": []string{}, "tool_or_prompt": map[string]any{"tool": "jira.sprint"}, "timeout_sec": 90, "on_failure": "continue"},
		{"step_key": "github", "title": "PR review queue", "step_order": 6, "depends_on": []string{}, "tool_or_prompt": map[string]any{"tool": "github.prs"}, "timeout_sec": 90, "on_failure": "continue"},
		{"step_key": "weather", "title": "Local weather", "step_order": 7, "depends_on": []string{}, "tool_or_prompt": map[string]any{"tool": "weather.today"}, "timeout_sec": 30, "on_failure": "continue"},
		{"step_key": "commute", "title": "Commute estimate", "step_order": 8, "depends_on": []string{"weather", "calendar"}, "tool_or_prompt": map[string]any{"prompt": "Estimate commute"}, "timeout_sec": 45, "on_failure": "fallback"},
		{"step_key": "triage_comms", "title": "Triage communications", "step_order": 9, "depends_on": []string{"inbox", "slack", "teams"}, "tool_or_prompt": map[string]any{"prompt": "Rank urgent messages"}, "timeout_sec": 120, "on_failure": "continue"},
		{"step_key": "eng_status", "title": "Engineering status", "step_order": 10, "depends_on": []string{"jira", "github"}, "tool_or_prompt": map[string]any{"prompt": "Summarize sprint & PR blockers"}, "timeout_sec": 120, "on_failure": "continue"},
		{"step_key": "priority_alerts", "title": "Compute priority alerts", "step_order": 11, "depends_on": []string{"triage_comms", "eng_status", "commute"}, "tool_or_prompt": map[string]any{"prompt": "Highlight top 3 priorities"}, "timeout_sec": 90, "on_failure": "abort"},
		{"step_key": "compile_briefing", "title": "Compile morning briefing", "step_order": 12, "depends_on": []string{"calendar", "priority_alerts"}, "tool_or_prompt": map[string]any{"prompt": "Compile executive morning briefing"}, "timeout_sec": 180, "on_failure": "abort"},
	}

	dagRec := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":              "My Morning Routine",
		"instruction":       "Compile executive morning briefing",
		"workflow_mode":     "dag",
		"briefing_template": "morning-executive-v1",
		"steps":             twelveSteps,
	}, nil, true)
	if dagRec.Code != http.StatusOK {
		t.Fatalf("create 12-step DAG routine: expected 200, got %d (%s)", dagRec.Code, dagRec.Body.String())
	}
	dagDTO := mustDecodeJSON[gen.Routine](t, dagRec)
	if dagDTO.WorkflowMode == nil || *dagDTO.WorkflowMode != "dag" {
		t.Fatalf("expected workflow_mode=dag, got %v", dagDTO.WorkflowMode)
	}
	if dagDTO.BriefingTemplate == nil || *dagDTO.BriefingTemplate != "morning-executive-v1" {
		t.Fatalf("expected briefing_template=morning-executive-v1, got %v", dagDTO.BriefingTemplate)
	}
	if dagDTO.Steps == nil || len(*dagDTO.Steps) != 12 {
		t.Fatalf("expected 12 persisted DAG steps, got %d", len(*dagDTO.Steps))
	}
	dagID := *dagDTO.Id

	// Fire the 12-step DAG routine, record step runs including consolidated briefing blob SHA,
	// and verify GET /api/v1/routines/{routineId}/runs/{fireId}/steps returns all 12 + briefing_url!
	fireRec := fx.do(t, http.MethodPost, "/api/v1/routines/"+dagID+"/run", ownerTok, map[string]any{
		"event_id": "morning-dag-fire-1",
	}, nil, true)
	if fireRec.Code != http.StatusOK {
		t.Fatalf("run 12-step DAG: expected 200, got %d (%s)", fireRec.Code, fireRec.Body.String())
	}
	fireID := *mustDecodeJSON[gen.Routine](t, fireRec).FireId

	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	briefSHA := "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
	started := fx.clock.Now()
	finished := started.Add(3 * time.Second)
	for _, st := range *dagDTO.Steps {
		summary := fmt.Sprintf("Completed %s", *st.StepKey)
		var shaPtr *string
		if *st.StepKey == "compile_briefing" {
			s := briefSHA
			shaPtr = &s
		}
		if err := fx.prodcapStore.RoutineStepRuns().Put(acmeCtx, prodcapstore.RoutineStepRun{
			ID:            storeroutines.NewULID(),
			AccountID:     acmeAccountID,
			FireID:        fireID,
			RoutineID:     dagID,
			StepID:        *st.Id,
			Status:        string(portprodcap.StepRunDone),
			Attempt:       1,
			OutputBlobSHA: shaPtr,
			OutputSummary: &summary,
			StartedAt:     &started,
			FinishedAt:    &finished,
		}); err != nil {
			t.Fatalf("seed step run %s: %v", *st.StepKey, err)
		}
	}

	stepRunsRec := fx.do(t, http.MethodGet, "/api/v1/routines/"+dagID+"/runs/"+fireID+"/steps", ownerTok, nil, nil, true)
	if stepRunsRec.Code != http.StatusOK {
		t.Fatalf("listRoutineRunSteps: expected 200, got %d (%s)", stepRunsRec.Code, stepRunsRec.Body.String())
	}
	stepPage := mustDecodeJSON[gen.RoutineRunStepsPage](t, stepRunsRec)
	if len(stepPage.Items) != 12 {
		t.Fatalf("expected 12 step run items, got %d", len(stepPage.Items))
	}
	wantBriefingURL := "/api/v1/blobs/" + briefSHA
	if stepPage.BriefingUrl == nil || *stepPage.BriefingUrl != wantBriefingURL {
		t.Fatalf("expected briefing_url %q, got %v", wantBriefingURL, stepPage.BriefingUrl)
	}
	if stepPage.BriefingTemplate == nil || *stepPage.BriefingTemplate != "morning-executive-v1" {
		t.Fatalf("expected briefing_template morning-executive-v1, got %v", stepPage.BriefingTemplate)
	}

	// 3. Cyclic step graphs MUST fail with 422 application/problem+json and a JSON pointer.
	cyclicCases := []struct {
		name        string
		steps       []map[string]any
		wantPointer string
	}{
		{
			name: "self_cycle",
			steps: []map[string]any{
				{"step_key": "a", "title": "A", "depends_on": []string{"a"}},
			},
			wantPointer: "/steps/0/depends_on/0",
		},
		{
			name: "two_node_cycle",
			steps: []map[string]any{
				{"step_key": "a", "title": "A", "depends_on": []string{"b"}},
				{"step_key": "b", "title": "B", "depends_on": []string{"a"}},
			},
			wantPointer: "/steps/0/depends_on",
		},
		{
			name: "three_node_cycle_with_prefix",
			steps: []map[string]any{
				{"step_key": "root", "title": "Root", "depends_on": []string{}},
				{"step_key": "x", "title": "X", "depends_on": []string{"root", "z"}},
				{"step_key": "y", "title": "Y", "depends_on": []string{"x"}},
				{"step_key": "z", "title": "Z", "depends_on": []string{"y"}},
			},
			wantPointer: "/steps/1/depends_on",
		},
		{
			name: "unknown_dependency",
			steps: []map[string]any{
				{"step_key": "a", "title": "A", "depends_on": []string{}},
				{"step_key": "b", "title": "B", "depends_on": []string{"missing_step"}},
			},
			wantPointer: "/steps/1/depends_on/0",
		},
		{
			name:        "empty_steps_for_dag",
			steps:       []map[string]any{},
			wantPointer: "/steps",
		},
	}

	for _, tc := range cyclicCases {
		t.Run("create_"+tc.name, func(t *testing.T) {
			rec := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
				"name":          "Bad DAG " + tc.name,
				"workflow_mode": "dag",
				"steps":         tc.steps,
			}, nil, true)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s: expected 422, got %d (%s)", tc.name, rec.Code, rec.Body.String())
			}
			prob := mustDecodeJSON[httpx.Problem](t, rec)
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("%s: expected pointer %q, got %q (detail=%q)", tc.name, tc.wantPointer, prob.Pointer, prob.Detail)
			}
		})
	}

	// Updating an existing DAG routine with a cyclic step graph also returns 422.
	cycPatch := fx.do(t, http.MethodPatch, "/api/v1/routines/"+dagID, ownerTok, map[string]any{
		"steps": []map[string]any{
			{"step_key": "a", "title": "A", "depends_on": []string{"b"}},
			{"step_key": "b", "title": "B", "depends_on": []string{"a"}},
		},
	}, nil, true)
	if cycPatch.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cyclic PATCH: expected 422, got %d (%s)", cycPatch.Code, cycPatch.Body.String())
	}
	if p := mustDecodeJSON[httpx.Problem](t, cycPatch); p.Pointer != "/steps/0/depends_on" {
		t.Fatalf("cyclic PATCH: expected pointer /steps/0/depends_on, got %q", p.Pointer)
	}

	// Verify ValidateStoredStepsDAG wraps portprodcap.ErrCycleDetected.
	if err := routinesapi.ValidateStoredStepsDAG([]prodcapstore.RoutineStep{
		{StepKey: "a", Title: "A", DependsOn: `["b"]`},
		{StepKey: "b", Title: "B", DependsOn: `["a"]`},
	}); !errors.Is(err, portprodcap.ErrCycleDetected) {
		t.Fatalf("expected portprodcap.ErrCycleDetected, got %v", err)
	}

	// 4. Caller-supplied step IDs on create must never overwrite another routine's step.
	stolenStepID := *(*dagDTO.Steps)[0].Id
	otherDAGRec := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":          "Separate DAG",
		"workflow_mode": "dag",
		"steps": []map[string]any{
			{"id": stolenStepID, "step_key": "only", "title": "Only", "depends_on": []string{}},
		},
	}, nil, true)
	if otherDAGRec.Code != http.StatusOK {
		t.Fatalf("separate DAG create: expected 200, got %d (%s)", otherDAGRec.Code, otherDAGRec.Body.String())
	}
	otherDTO := mustDecodeJSON[gen.Routine](t, otherDAGRec)
	if otherDTO.Steps == nil || len(*otherDTO.Steps) != 1 || *(*otherDTO.Steps)[0].Id == stolenStepID {
		t.Fatalf("expected freshly minted step ID on create, got %+v", otherDTO.Steps)
	}
	origReload := fx.do(t, http.MethodGet, "/api/v1/routines/"+dagID, ownerTok, nil, nil, true)
	if origReload.Code != http.StatusOK {
		t.Fatalf("reload original DAG: expected 200, got %d", origReload.Code)
	}
	if reloaded := mustDecodeJSON[gen.Routine](t, origReload); reloaded.Steps == nil || len(*reloaded.Steps) != 12 {
		t.Fatalf("original DAG steps were mutated: got %v", reloaded.Steps)
	}
}
