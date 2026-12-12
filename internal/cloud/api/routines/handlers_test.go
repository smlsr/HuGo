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
	cloudlease "github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/httpx"
	cloudsched "github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	storecomputers "github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	storedevices "github.com/hugo-ai/hugo/internal/store/devices"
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

// --- Round 1 Bugbot regression tests (defects #1-#7) ---

type stubEnforcer struct {
	allow bool
	err   error
	calls int
}

func (s *stubEnforcer) Enforce(_ context.Context, _, _, _, _ string) (bool, error) {
	s.calls++
	return s.allow, s.err
}

type mutableClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *mutableClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *mutableClock) After(d time.Duration) <-chan time.Time {
	return time.After(d)
}

func (c *mutableClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

type recordingFireRunner struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, cmd cloudsched.RoutineFireCommand) error
}

func (r *recordingFireRunner) RunFire(ctx context.Context, cmd cloudsched.RoutineFireCommand) error {
	r.mu.Lock()
	r.calls++
	fn := r.fn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, cmd)
	}
	return nil
}

func (r *recordingFireRunner) Calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// TestBugbot1_CloudAuthzFailClosedAndLazyWireApp verifies defect #1:
// - Cloud mode fails closed with 503 when Enforcer is nil (never fails open).
// - Missing Principal in cloud mode returns 401.
// - Principal.AccountID != context account returns 404 + cross-tenant refusal audit.
// - WireApp resolves app.Enforcer lazily even if routinesapi.WireApp runs before enforcer registration.
func TestBugbot1_CloudAuthzFailClosedAndLazyWireApp(t *testing.T) {
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})

	// 1. Nil enforcer in cloud mode fails closed (503) even with a valid Principal on context.
	nilEnfHandler, err := routinesapi.NewHandler(routinesapi.Config{
		Routines:  fx.routinesStore.Routines(),
		Triggers:  fx.routinesStore.Triggers(),
		Runs:      fx.routinesStore.Runs(),
		Bots:      fx.botsStore.Bots(),
		Workflows: fx.prodcapStore.RoutineWorkflows(),
		Steps:     fx.prodcapStore.RoutineSteps(),
		StepRuns:  fx.prodcapStore.RoutineStepRuns(),
		Tx:        fx.routinesStore,
		Auditor:   fx.auditor,
		Clock:     fx.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	ownerPrincipal := authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(acmeOwnerID),
		AccountID: acmeAccountID,
	}

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines", nil)
	listReq = listReq.WithContext(ports.WithAccount(authzenforcer.WithPrincipal(listReq.Context(), ownerPrincipal), acmeAccountID))
	listRec := httptest.NewRecorder()
	nilEnfHandler.ListRoutines(listRec, listReq, atlasBotID, gen.ListRoutinesParams{})
	if listRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil enforcer ListRoutines: expected 503, got %d (%s)", listRec.Code, listRec.Body.String())
	}
	if p := mustDecodeJSON[httpx.Problem](t, listRec); p.Code != httpx.CodeUnavailable {
		t.Fatalf("nil enforcer ListRoutines code = %q, want %q", p.Code, httpx.CodeUnavailable)
	}

	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", strings.NewReader(`{"name":"Fail Closed","instruction":"noop"}`))
	createReq = createReq.WithContext(ports.WithAccount(authzenforcer.WithPrincipal(createReq.Context(), ownerPrincipal), acmeAccountID))
	createRec := httptest.NewRecorder()
	nilEnfHandler.CreateRoutine(createRec, createReq, atlasBotID, gen.CreateRoutineParams{})
	if createRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil enforcer CreateRoutine: expected 503, got %d (%s)", createRec.Code, createRec.Body.String())
	}

	// 2. Enforcer present + missing Principal -> 401.
	stub := &stubEnforcer{allow: true}
	enfHandler, err := routinesapi.NewHandler(routinesapi.Config{
		Routines:  fx.routinesStore.Routines(),
		Triggers:  fx.routinesStore.Triggers(),
		Runs:      fx.routinesStore.Runs(),
		Bots:      fx.botsStore.Bots(),
		Workflows: fx.prodcapStore.RoutineWorkflows(),
		Steps:     fx.prodcapStore.RoutineSteps(),
		StepRuns:  fx.prodcapStore.RoutineStepRuns(),
		Tx:        fx.routinesStore,
		Enforcer:  stub,
		Auditor:   fx.auditor,
		Clock:     fx.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler with stub enforcer: %v", err)
	}

	noPrinReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines", nil)
	noPrinReq = noPrinReq.WithContext(ports.WithAccount(noPrinReq.Context(), acmeAccountID))
	noPrinRec := httptest.NewRecorder()
	enfHandler.ListRoutines(noPrinRec, noPrinReq, atlasBotID, gen.ListRoutinesParams{})
	if noPrinRec.Code != http.StatusUnauthorized {
		t.Fatalf("missing principal: expected 401, got %d (%s)", noPrinRec.Code, noPrinRec.Body.String())
	}

	// 3. Cross-tenant mismatch: principal.AccountID (acme) != context account (globex) -> 404 + refusal audit.
	beforeAudits := len(fx.auditor.Events())
	mismatchReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+globexBotID+"/routines", nil)
	mismatchReq = mismatchReq.WithContext(ports.WithAccount(authzenforcer.WithPrincipal(mismatchReq.Context(), ownerPrincipal), globexAccountID))
	mismatchRec := httptest.NewRecorder()
	enfHandler.ListRoutines(mismatchRec, mismatchReq, globexBotID, gen.ListRoutinesParams{})
	if mismatchRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant context mismatch: expected 404, got %d (%s)", mismatchRec.Code, mismatchRec.Body.String())
	}
	events := fx.auditor.Events()
	if len(events) <= beforeAudits {
		t.Fatalf("cross-tenant context mismatch: expected refusal audit event to be recorded")
	}
	lastEv := events[len(events)-1]
	if lastEv.Reason != "cross_tenant" || lastEv.Status != http.StatusNotFound {
		t.Fatalf("unexpected refusal audit event: %+v", lastEv)
	}

	// 4. WireApp lazy EnforcerResolver: WireApp runs BEFORE a.Enforcer is populated.
	a := &app.App{
		Config: app.Config{Role: app.RoleAPI},
		Repos:  app.NewRepos(),
		Clock:  fx.clock,
		Logger: fx.logger,
	}
	a.Repos.Register("core.store", fx.coreStore)
	routinesapi.WireApp(a)

	rawH, ok := a.Repos.Lookup("routines.handler")
	if !ok {
		t.Fatalf("WireApp did not register routines.handler")
	}
	wiredH := rawH.(*routinesapi.Handler)

	// Before a.Enforcer is assigned, cloud handler fails closed with 503.
	preReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines", nil)
	preReq = preReq.WithContext(authzenforcer.WithPrincipal(preReq.Context(), ownerPrincipal))
	preRec := httptest.NewRecorder()
	wiredH.ListRoutines(preRec, preReq, atlasBotID, gen.ListRoutinesParams{})
	if preRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("WireApp before enforcer registered: expected 503, got %d", preRec.Code)
	}

	// Assign a.Enforcer AFTER WireApp (simulating out-of-order registration) — now resolves lazily!
	lateStub := &stubEnforcer{allow: true}
	a.Enforcer = lateStub
	postReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/routines", nil)
	postReq = postReq.WithContext(authzenforcer.WithPrincipal(postReq.Context(), ownerPrincipal))
	postRec := httptest.NewRecorder()
	wiredH.ListRoutines(postRec, postReq, atlasBotID, gen.ListRoutinesParams{})
	if postRec.Code != http.StatusOK {
		t.Fatalf("WireApp after lazy enforcer set: expected 200, got %d (%s)", postRec.Code, postRec.Body.String())
	}
	if lateStub.calls == 0 {
		t.Fatalf("expected lazy enforcer Enforce() to be invoked")
	}
}

// TestBugbot2_MutatingHandlersEnforcePrincipalScopedIdempotency verifies defect #2:
// All 4 mutating handlers (CreateRoutine, UpdateRoutine, DeleteRoutine, RunRoutineNow)
// enforce Idempotency-Key deduplication and 409 idempotency_key_reuse AFTER Casbin authz,
// scoped by (accountID, principal.Subject, method, path, key) with bounded TTL and size,
// without relying on any outer httpx.Idempotency middleware.
func TestBugbot2_MutatingHandlersEnforcePrincipalScopedIdempotency(t *testing.T) {
	// Notice withIdemp: false — proves Handler itself enforces Idempotency-Key!
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true, withIdemp: false})
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	adminTok := mintToken(t, "admin@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")

	// 1. CreateRoutine: authz runs BEFORE idempotency (viewer gets 403 and does not poison key).
	sharedKey := "idem-create-principal-test"
	viewerCreate := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", viewerTok, map[string]any{
		"name":        "Viewer Attempt",
		"instruction": "Should fail 403 before idempotency",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedKey}, true)
	if viewerCreate.Code != http.StatusForbidden {
		t.Fatalf("viewer create: expected 403, got %d", viewerCreate.Code)
	}

	// Owner creates routine with sharedKey.
	ownerCreate1 := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Owner Routine",
		"instruction": "Summarize inbox",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedKey}, true)
	if ownerCreate1.Code != http.StatusOK {
		t.Fatalf("owner create1: expected 200, got %d (%s)", ownerCreate1.Code, ownerCreate1.Body.String())
	}
	dto1 := mustDecodeJSON[gen.Routine](t, ownerCreate1)

	// Replay with identical payload (different whitespace/key order via raw bytes) returns same routine ID.
	replayReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
		strings.NewReader(`{ "instruction": "Summarize inbox", "name": "Owner Routine" }`))
	replayReq.Header.Set("Authorization", "Bearer "+ownerTok)
	replayReq.Header.Set("Content-Type", "application/json")
	replayReq.Header.Set(httpx.HeaderIdempotencyKey, sharedKey)
	ownerCreate2 := httptest.NewRecorder()
	fx.router.ServeHTTP(ownerCreate2, replayReq)
	if ownerCreate2.Code != http.StatusOK {
		t.Fatalf("owner create replay: expected 200, got %d (%s)", ownerCreate2.Code, ownerCreate2.Body.String())
	}
	dto2 := mustDecodeJSON[gen.Routine](t, ownerCreate2)
	if *dto2.Id != *dto1.Id {
		t.Fatalf("create replay returned new id %q, want %q", *dto2.Id, *dto1.Id)
	}
	if got := len(fx.commands.List()); got != 1 {
		t.Fatalf("expected 1 enqueued create command after replay, got %d", got)
	}

	// Same principal + same key + different payload -> 409 idempotency_key_reuse.
	conflictCreate := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Different Name",
		"instruction": "Summarize inbox",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedKey}, true)
	if conflictCreate.Code != http.StatusConflict {
		t.Fatalf("create payload conflict: expected 409, got %d (%s)", conflictCreate.Code, conflictCreate.Body.String())
	}
	if p := mustDecodeJSON[httpx.Problem](t, conflictCreate); p.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("create conflict code = %q, want %q", p.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Different principal in SAME account (admin@acme.test) with SAME key -> independent scope!
	adminCreate := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", adminTok, map[string]any{
		"name":        "Admin Separate Routine",
		"instruction": "Check alerts",
	}, map[string]string{httpx.HeaderIdempotencyKey: sharedKey}, true)
	if adminCreate.Code != http.StatusOK {
		t.Fatalf("admin create with same key: expected 200 (distinct principal scope), got %d (%s)", adminCreate.Code, adminCreate.Body.String())
	}
	adminDTO := mustDecodeJSON[gen.Routine](t, adminCreate)
	if *adminDTO.Id == *dto1.Id {
		t.Fatalf("admin received owner's cached routine id %q!", *dto1.Id)
	}

	routineID := *dto1.Id

	// 2. UpdateRoutine idempotency replay + 409 payload conflict.
	updKey := "idem-update-1"
	upd1 := fx.do(t, http.MethodPatch, "/api/v1/routines/"+routineID, ownerTok, map[string]any{
		"name": "Owner Routine v2",
	}, map[string]string{httpx.HeaderIdempotencyKey: updKey}, true)
	if upd1.Code != http.StatusOK {
		t.Fatalf("update1: expected 200, got %d (%s)", upd1.Code, upd1.Body.String())
	}
	updDTO1 := mustDecodeJSON[gen.Routine](t, upd1)
	if *updDTO1.Version != 2 {
		t.Fatalf("update1 version = %d, want 2", *updDTO1.Version)
	}
	upd2 := fx.do(t, http.MethodPatch, "/api/v1/routines/"+routineID, ownerTok, map[string]any{
		"name": "Owner Routine v2",
	}, map[string]string{httpx.HeaderIdempotencyKey: updKey}, true)
	if upd2.Code != http.StatusOK {
		t.Fatalf("update replay: expected 200, got %d", upd2.Code)
	}
	updDTO2 := mustDecodeJSON[gen.Routine](t, upd2)
	if *updDTO2.Version != 2 {
		t.Fatalf("update replay mutated version to %d, want 2", *updDTO2.Version)
	}
	updConflict := fx.do(t, http.MethodPatch, "/api/v1/routines/"+routineID, ownerTok, map[string]any{
		"name": "Owner Routine v3",
	}, map[string]string{httpx.HeaderIdempotencyKey: updKey}, true)
	if updConflict.Code != http.StatusConflict {
		t.Fatalf("update conflict: expected 409, got %d", updConflict.Code)
	}
	if p := mustDecodeJSON[httpx.Problem](t, updConflict); p.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("update conflict code = %q, want %q", p.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// 3. RunRoutineNow idempotency replay + 409 conflict + 5xx not cached.
	runKey := "idem-run-1"
	cmdsBeforeRun := len(fx.commands.List())
	run1 := fx.do(t, http.MethodPost, "/api/v1/routines/"+routineID+"/run", ownerTok, map[string]any{
		"payload": map[string]any{"source": "ui"},
	}, map[string]string{httpx.HeaderIdempotencyKey: runKey}, true)
	if run1.Code != http.StatusOK {
		t.Fatalf("run1: expected 200, got %d (%s)", run1.Code, run1.Body.String())
	}
	runDTO1 := mustDecodeJSON[gen.Routine](t, run1)
	run2 := fx.do(t, http.MethodPost, "/api/v1/routines/"+routineID+"/run", ownerTok, map[string]any{
		"payload": map[string]any{"source": "ui"},
	}, map[string]string{httpx.HeaderIdempotencyKey: runKey}, true)
	if run2.Code != http.StatusOK {
		t.Fatalf("run replay: expected 200, got %d", run2.Code)
	}
	runDTO2 := mustDecodeJSON[gen.Routine](t, run2)
	if *runDTO2.FireId != *runDTO1.FireId {
		t.Fatalf("run replay fire_id = %q, want %q", *runDTO2.FireId, *runDTO1.FireId)
	}
	if len(fx.commands.List()) != cmdsBeforeRun+1 {
		t.Fatalf("run replay enqueued extra command: got %d, want %d", len(fx.commands.List()), cmdsBeforeRun+1)
	}
	runConflict := fx.do(t, http.MethodPost, "/api/v1/routines/"+routineID+"/run", ownerTok, map[string]any{
		"payload": map[string]any{"source": "cli"},
	}, map[string]string{httpx.HeaderIdempotencyKey: runKey}, true)
	if runConflict.Code != http.StatusConflict {
		t.Fatalf("run conflict: expected 409, got %d", runConflict.Code)
	}
	if p := mustDecodeJSON[httpx.Problem](t, runConflict); p.Code != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("run conflict code = %q, want %q", p.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Verify 503 bot_offline is NOT cached on RunRoutineNow.
	retryKey := "idem-run-retry-503"
	fx.leaseErr = ports.ErrNotFound
	fail503 := fx.do(t, http.MethodPost, "/api/v1/routines/"+routineID+"/run", ownerTok, map[string]any{}, map[string]string{
		httpx.HeaderIdempotencyKey: retryKey,
	}, true)
	if fail503.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline run: expected 503, got %d (%s)", fail503.Code, fail503.Body.String())
	}
	fx.leaseErr = nil
	recoverOK := fx.do(t, http.MethodPost, "/api/v1/routines/"+routineID+"/run", ownerTok, map[string]any{}, map[string]string{
		httpx.HeaderIdempotencyKey: retryKey,
	}, true)
	if recoverOK.Code != http.StatusOK {
		t.Fatalf("retry after 503: expected 200 (5xx must not be cached), got %d (%s)", recoverOK.Code, recoverOK.Body.String())
	}

	// 4. DeleteRoutine idempotency replay: second DELETE with same key replays 204 instead of 404!
	delKey := "idem-delete-1"
	cmdsBeforeDel := len(fx.commands.List())
	del1 := fx.do(t, http.MethodDelete, "/api/v1/routines/"+routineID, ownerTok, nil, map[string]string{
		httpx.HeaderIdempotencyKey: delKey,
	}, true)
	if del1.Code != http.StatusNoContent {
		t.Fatalf("delete1: expected 204, got %d (%s)", del1.Code, del1.Body.String())
	}
	del2 := fx.do(t, http.MethodDelete, "/api/v1/routines/"+routineID, ownerTok, nil, map[string]string{
		httpx.HeaderIdempotencyKey: delKey,
	}, true)
	if del2.Code != http.StatusNoContent {
		t.Fatalf("delete replay: expected 204, got %d (%s)", del2.Code, del2.Body.String())
	}
	if len(fx.commands.List()) != cmdsBeforeDel+1 {
		t.Fatalf("delete replay enqueued extra delete command: got %d, want %d", len(fx.commands.List()), cmdsBeforeDel+1)
	}

	// 5. Bounded size & TTL eviction on handler's internal idempotency cache.
	mclk := &mutableClock{now: fx.clock.Now()}
	boundedH, err := routinesapi.NewHandler(routinesapi.Config{
		Routines:              fx.routinesStore.Routines(),
		Triggers:              fx.routinesStore.Triggers(),
		Runs:                  fx.routinesStore.Runs(),
		Bots:                  fx.botsStore.Bots(),
		Workflows:             fx.prodcapStore.RoutineWorkflows(),
		Steps:                 fx.prodcapStore.RoutineSteps(),
		StepRuns:              fx.prodcapStore.RoutineStepRuns(),
		Tx:                    fx.routinesStore,
		Enforcer:              fx.enforcer,
		Clock:                 mclk,
		IdempotencyTTL:        2 * time.Minute,
		IdempotencyMaxEntries: 2,
	})
	if err != nil {
		t.Fatalf("NewHandler bounded: %v", err)
	}
	ownerPrin := authzenforcer.Principal{Subject: authzenforcer.SubjectForUser(acmeOwnerID), AccountID: acmeAccountID}
	callCreate := func(key, name string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
			strings.NewReader(fmt.Sprintf(`{"name":%q,"instruction":"x"}`, name)))
		req = req.WithContext(ports.WithAccount(authzenforcer.WithPrincipal(req.Context(), ownerPrin), acmeAccountID))
		req.Header.Set(httpx.HeaderIdempotencyKey, key)
		rec := httptest.NewRecorder()
		boundedH.CreateRoutine(rec, req, atlasBotID, gen.CreateRoutineParams{})
		if rec.Code != http.StatusOK {
			t.Fatalf("bounded create %s: got %d (%s)", key, rec.Code, rec.Body.String())
		}
		return *mustDecodeJSON[gen.Routine](t, rec).Id
	}
	idA := callCreate("k-a", "A")
	_ = callCreate("k-b", "B")
	_ = callCreate("k-c", "C") // Evicts k-a because maxEntries == 2.
	idA2 := callCreate("k-a", "A")
	if idA2 == idA {
		t.Fatalf("expected k-a to be evicted after maxEntries=2 exceeded, still got %q", idA)
	}
	// Advance past TTL: k-c expires and creates fresh routine.
	mclk.Advance(3 * time.Minute)
	idCBefore := callCreate("k-ttl", "TTL")
	mclk.Advance(3 * time.Minute)
	idCAfter := callCreate("k-ttl", "TTL")
	if idCAfter == idCBefore {
		t.Fatalf("expected k-ttl to expire after 2m TTL, still got %q", idCBefore)
	}
}

// TestBugbot3_LeaseFallbackRevocationAndAtomicTx verifies defect #3:
//   - Revoked leased devices are NEVER returned by ResolveLease or queued onto.
//   - Fallback resolves bots.computer_id -> computers.device_id (unrevoked) and
//     active unrevoked host devices (revoked="false").
//   - NEVER reports queued:true / 202 when zero commands were enqueued; RunRoutineNow
//     returns 503 bot_offline when unrouteable.
//   - Sync command enqueue executes atomically inside the routine mutation transaction
//     so an enqueue failure rolls back DB writes cleanly.
func TestBugbot3_LeaseFallbackRevocationAndAtomicTx(t *testing.T) {
	ctx := context.Background()
	fx := setupCloudFixture(t, fixtureOpts{online: false, withLease: true, withCommands: true})
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	sqlDB, err := fx.coreStore.DB().DB()
	if err != nil {
		t.Fatalf("coreStore.DB().DB(): %v", err)
	}
	if err := storedevices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("storedevices.MigrateSQLiteCloudTables: %v", err)
	}

	dStore, err := storedevices.NewStore(fx.coreStore.DB(), storedevices.DialectSQLite, storedevices.WithLogger(fx.logger), storedevices.WithClock(fx.clock))
	if err != nil {
		t.Fatalf("storedevices.NewStore: %v", err)
	}
	cStore, err := storecomputers.NewStore(fx.coreStore.DB(), storecomputers.DialectSQLite, storecomputers.WithLogger(fx.logger))
	if err != nil {
		t.Fatalf("storecomputers.NewStore: %v", err)
	}

	resolver := routinesapi.NewDevicesLeaseResolver(routinesapi.DevicesLeaseConfig{
		Leases:    dStore.BotLeases,
		Devices:   dStore.Devices,
		Bots:      fx.botsStore.Bots(),
		Computers: cStore.Computers(),
		Clock:     fx.clock,
	})

	// 1. With ZERO devices in the tenant, ResolveLease returns ErrNotFound.
	if _, err := resolver.ResolveLease(acmeCtx, atlasBotID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("zero devices ResolveLease: expected ErrNotFound, got %v", err)
	}

	// 2. Seed a REVOKED device + active bot_lease pointing to it -> MUST be rejected!
	revokedAt := fx.clock.Now().Add(-time.Minute)
	revokedDevID := "01JDEVREVOKED0000000000001"
	if err := dStore.Devices.Put(acmeCtx, storedevices.Device{
		ID:        revokedDevID,
		AccountID: acmeAccountID,
		Name:      "Revoked Laptop",
		Kind:      storedevices.DeviceKindDesktop,
		PublicKey: []byte("pk-revoked"),
		RevokedAt: &revokedAt,
	}); err != nil {
		t.Fatalf("seed revoked device: %v", err)
	}
	if err := dStore.BotLeases.Put(acmeCtx, storedevices.BotLease{
		BotID:     atlasBotID,
		AccountID: acmeAccountID,
		DeviceID:  revokedDevID,
		Fence:     9,
		ExpiresAt: fx.clock.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("seed revoked bot lease: %v", err)
	}
	if lease, err := resolver.ResolveLease(acmeCtx, atlasBotID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("revoked lease ResolveLease: expected ErrNotFound, got lease=%+v err=%v", lease, err)
	}

	// 3. Fallback to active unrevoked host device (revoked="false") when lease is revoked/missing.
	hostDevID := "01JDEVHOST0000000000000002"
	seenHost := fx.clock.Now().Add(-30 * time.Second)
	if err := dStore.Devices.Put(acmeCtx, storedevices.Device{
		ID:         hostDevID,
		AccountID:  acmeAccountID,
		Name:       "Active Host",
		Kind:       storedevices.DeviceKindServer,
		PublicKey:  []byte("pk-host"),
		LastSeenAt: &seenHost,
	}); err != nil {
		t.Fatalf("seed host device: %v", err)
	}
	fallbackHost, err := resolver.ResolveLease(acmeCtx, atlasBotID)
	if err != nil {
		t.Fatalf("host fallback ResolveLease: %v", err)
	}
	if fallbackHost.DeviceID != hostDevID || fallbackHost.Online {
		t.Fatalf("host fallback = %+v, want device=%s online=false", fallbackHost, hostDevID)
	}

	// 4. Fallback prefers bots.computer_id -> computers.device_id (unrevoked) over generic host device.
	compDevID := "01JDEVCOMP0000000000000003"
	if err := dStore.Devices.Put(acmeCtx, storedevices.Device{
		ID:        compDevID,
		AccountID: acmeAccountID,
		Name:      "Companion Computer Device",
		Kind:      storedevices.DeviceKindCompanion,
		PublicKey: []byte("pk-comp"),
	}); err != nil {
		t.Fatalf("seed companion device: %v", err)
	}
	compID := "01JCOMP0000000000000000001"
	if err := cStore.Computers().Put(acmeCtx, storecomputers.Computer{
		ID:        compID,
		AccountID: acmeAccountID,
		Name:      "Mac Studio",
		Provider:  "local",
		Size:      "small",
		State:     "stopped",
		Role:      "companion",
		DeviceID:  &compDevID,
	}); err != nil {
		t.Fatalf("seed computer: %v", err)
	}
	botRow, err := fx.botsStore.Bots().Get(acmeCtx, atlasBotID)
	if err != nil {
		t.Fatalf("get atlas bot: %v", err)
	}
	botRow.ComputerID = &compID
	if err := fx.botsStore.Bots().Put(acmeCtx, botRow); err != nil {
		t.Fatalf("bind computer to atlas bot: %v", err)
	}
	fallbackComp, err := resolver.ResolveLease(acmeCtx, atlasBotID)
	if err != nil {
		t.Fatalf("computer fallback ResolveLease: %v", err)
	}
	if fallbackComp.DeviceID != compDevID || fallbackComp.Online {
		t.Fatalf("computer fallback = %+v, want device=%s online=false", fallbackComp, compDevID)
	}

	// 5. Handler behavior when unrouteable (no lease / no unrevoked device):
	//    Create/Update MUST NOT report queued:true / 202; Delete MUST NOT set X-Hugo-Queued;
	//    RunRoutineNow MUST return 503 bot_offline with zero routine_runs claimed.
	ownerTok := mintToken(t, "owner@acme.test", "acme")
	fx.leaseErr = ports.ErrNotFound
	unrouteableCreate := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Unpaired Cloud Routine",
		"instruction": "Wait for device pairing",
	}, nil, true)
	if unrouteableCreate.Code != http.StatusOK {
		t.Fatalf("unrouteable create: expected 200 (never 202 with 0 commands), got %d (%s)", unrouteableCreate.Code, unrouteableCreate.Body.String())
	}
	uDTO := mustDecodeJSON[gen.Routine](t, unrouteableCreate)
	if uDTO.Queued == nil || *uDTO.Queued {
		t.Fatalf("unrouteable create queued = %v, want false", uDTO.Queued)
	}
	if uDTO.CommandSeq != nil {
		t.Fatalf("unrouteable create command_seq = %v, want nil", uDTO.CommandSeq)
	}
	if len(fx.commands.List()) != 0 {
		t.Fatalf("expected 0 commands enqueued when unrouteable, got %d", len(fx.commands.List()))
	}

	unrouteableRun := fx.do(t, http.MethodPost, "/api/v1/routines/"+*uDTO.Id+"/run", ownerTok, map[string]any{}, nil, true)
	if unrouteableRun.Code != http.StatusServiceUnavailable {
		t.Fatalf("unrouteable RunRoutineNow: expected 503 bot_offline, got %d (%s)", unrouteableRun.Code, unrouteableRun.Body.String())
	}
	if p := mustDecodeJSON[httpx.Problem](t, unrouteableRun); p.Code != httpx.CodeBotOffline {
		t.Fatalf("unrouteable RunRoutineNow code = %q, want %q", p.Code, httpx.CodeBotOffline)
	}
	runsPage, err := fx.routinesStore.Runs().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"routine_id": *uDTO.Id}})
	if err != nil {
		t.Fatalf("list runs: %v", err)
	}
	if len(runsPage.Items) != 0 {
		t.Fatalf("expected 0 claimed runs for unrouteable RunRoutineNow, got %d", len(runsPage.Items))
	}

	unrouteableDel := fx.do(t, http.MethodDelete, "/api/v1/routines/"+*uDTO.Id, ownerTok, nil, nil, true)
	if unrouteableDel.Code != http.StatusNoContent {
		t.Fatalf("unrouteable delete: expected 204, got %d", unrouteableDel.Code)
	}
	if q := unrouteableDel.Header().Get(routinesapi.HeaderQueued); q != "" {
		t.Fatalf("unrouteable delete unexpectedly set X-Hugo-Queued=%q with 0 commands", q)
	}

	// 6. Atomic rollback: when Commands.Enqueue fails inside CreateRoutine, the routine row MUST roll back!
	fx.leaseErr = nil
	fx.lease = routinesapi.DeviceLease{DeviceID: hostDevID, Fence: 1, Online: true}
	fx.commands.err = errors.New("simulated command queue failure")
	beforeList, err := fx.routinesStore.Routines().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"bot_id": atlasBotID}})
	if err != nil {
		t.Fatalf("list routines before rollback test: %v", err)
	}
	failCreate := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":        "Must Roll Back",
		"instruction": "Should never commit without command",
		"triggers":    []map[string]any{{"kind": "manual", "spec": map[string]any{}}},
	}, nil, true)
	if failCreate.Code < 500 {
		t.Fatalf("failing enqueue create: expected 5xx, got %d (%s)", failCreate.Code, failCreate.Body.String())
	}
	afterList, err := fx.routinesStore.Routines().List(acmeCtx, ports.ListOpts{Filter: map[string]string{"bot_id": atlasBotID}})
	if err != nil {
		t.Fatalf("list routines after rollback test: %v", err)
	}
	if len(afterList.Items) != len(beforeList.Items) {
		t.Fatalf("transaction did not roll back on command enqueue failure: before=%d after=%d", len(beforeList.Items), len(afterList.Items))
	}

	// 7. End-to-end WireApp with real storedevices.Commands + fallback computer device:
	//    enqueues routine.create atomically inside ONE GORM transaction onto compDevID (offline -> 202 + cseq=1).
	wiredApp := &app.App{
		Config:   app.Config{Role: app.RoleAPI},
		Repos:    app.NewRepos(),
		Enforcer: fx.enforcer,
		Clock:    fx.clock,
		Logger:   fx.logger,
	}
	wiredApp.Repos.Register("core.store", fx.coreStore)
	routinesapi.WireApp(wiredApp)
	rawWiredH, ok := wiredApp.Repos.Lookup("routines.handler")
	if !ok {
		t.Fatalf("WireApp did not register routines.handler")
	}
	wiredH := rawWiredH.(*routinesapi.Handler)

	ownerPrin := authzenforcer.Principal{Subject: authzenforcer.SubjectForUser(acmeOwnerID), AccountID: acmeAccountID}
	wiredCreateReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
		strings.NewReader(`{"name":"Wired Fallback Queued","instruction":"sync on reconnect"}`))
	wiredCreateReq = wiredCreateReq.WithContext(ports.WithAccount(authzenforcer.WithPrincipal(ctx, ownerPrin), acmeAccountID))
	wiredCreateRec := httptest.NewRecorder()
	wiredH.CreateRoutine(wiredCreateRec, wiredCreateReq, atlasBotID, gen.CreateRoutineParams{})
	if wiredCreateRec.Code != http.StatusAccepted {
		t.Fatalf("WireApp offline fallback create: expected 202, got %d (%s)", wiredCreateRec.Code, wiredCreateRec.Body.String())
	}
	wDTO := mustDecodeJSON[gen.Routine](t, wiredCreateRec)
	if wDTO.Queued == nil || !*wDTO.Queued || wDTO.CommandSeq == nil || *wDTO.CommandSeq != 1 {
		t.Fatalf("WireApp offline fallback create: queued=%v command_seq=%v, want true & 1", wDTO.Queued, wDTO.CommandSeq)
	}
	var cmdCount int64
	if err := fx.coreStore.DB().Table("commands").Where("device_id = ? AND type = ?", compDevID, routinesapi.CommandTypeRoutineCreate).Count(&cmdCount).Error; err != nil {
		t.Fatalf("count persisted commands: %v", err)
	}
	if cmdCount != 1 {
		t.Fatalf("expected 1 persisted routine.create command on %s, got %d", compDevID, cmdCount)
	}
}

// TestBugbot4_ApplyFirePreservesRunnerStateAndRetriesTransientFailures verifies defect #4:
//   - appliers.applyFire re-reads the persisted routine_runs row after RunFire and NEVER
//     clobbers RunFire's RunID or terminal status (e.g. no_changes).
//   - When ClaimFire sees an existing non-terminal or transiently failed row, applyFire
//     allows retry execution instead of falsely acking, while deduping truly terminal rows.
func TestBugbot4_ApplyFirePreservesRunnerStateAndRetriesTransientFailures(t *testing.T) {
	ctx := context.Background()
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	// Seed a routine row for applyFire.
	routineID := storeroutines.NewULID()
	if err := fx.routinesStore.Routines().Put(acmeCtx, storeroutines.Routine{
		ID:          routineID,
		AccountID:   acmeAccountID,
		BotID:       atlasBotID,
		Name:        "Applier Fire Test",
		Instruction: "Run checks",
		Enabled:     true,
		Retry:       "none",
		Version:     1,
	}); err != nil {
		t.Fatalf("seed routine: %v", err)
	}

	// Case A: RunFire writes RunID + terminal status "no_changes" -> must be preserved!
	wantRunID := "01JRUNNER00000000000000001"
	runnerA := &recordingFireRunner{
		fn: func(runCtx context.Context, cmd cloudsched.RoutineFireCommand) error {
			row, err := fx.routinesStore.Runs().Get(runCtx, cmd.FireID)
			if err != nil {
				return err
			}
			rid := wantRunID
			row.RunID = &rid
			row.Status = string(fire.StatusNoChanges)
			return fx.routinesStore.Runs().Put(runCtx, row)
		},
	}

	regA := newFakeApplierRegistry()
	if err := routinesapi.RegisterAppliers(regA, routinesapi.ApplierConfig{
		Routines:   fx.routinesStore.Routines(),
		Triggers:   fx.routinesStore.Triggers(),
		Runs:       fx.routinesStore.Runs(),
		Workflows:  fx.prodcapStore.RoutineWorkflows(),
		Steps:      fx.prodcapStore.RoutineSteps(),
		StepRuns:   fx.prodcapStore.RoutineStepRuns(),
		Tx:         fx.routinesStore,
		FireRunner: runnerA,
		Clock:      fx.clock,
	}); err != nil {
		t.Fatalf("RegisterAppliers A: %v", err)
	}

	fireIDA := fire.FireID(routineID, routineID, fx.clock.Now(), "ev-preserve")
	payloadA, _ := json.Marshal(cloudsched.RoutineFireCommand{
		FireID:      fireIDA,
		RoutineID:   routineID,
		TriggerID:   routineID,
		BotID:       atlasBotID,
		TriggerKind: fire.TriggerManual,
		ScheduledAt: fx.clock.Now(),
		EventID:     "ev-preserve",
	})
	resA, err := regA.handlers[routinesapi.CommandTypeRoutineFire](acmeCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		AccountID: acmeAccountID,
		Type:      routinesapi.CommandTypeRoutineFire,
		Payload:   payloadA,
	})
	if err != nil || resA.Rejected {
		t.Fatalf("applyFire A failed: res=%+v err=%v", resA, err)
	}
	gotRowA, err := fx.routinesStore.Runs().Get(acmeCtx, fireIDA)
	if err != nil {
		t.Fatalf("get persisted run A: %v", err)
	}
	if gotRowA.RunID == nil || *gotRowA.RunID != wantRunID {
		t.Fatalf("applyFire clobbered RunID: got %v, want %q", gotRowA.RunID, wantRunID)
	}
	if gotRowA.Status != string(fire.StatusNoChanges) {
		t.Fatalf("applyFire clobbered Status: got %q, want %q", gotRowA.Status, fire.StatusNoChanges)
	}

	// Case B: Transient RunFire error marks failed & returns error; retry executes and succeeds;
	//         subsequent redelivery after terminal done dedupes without re-running!
	wantRetryRunID := "01JRUNNER00000000000000002"
	attempts := 0
	runnerB := &recordingFireRunner{
		fn: func(runCtx context.Context, cmd cloudsched.RoutineFireCommand) error {
			attempts++
			if attempts == 1 {
				return errors.New("transient llm outage")
			}
			row, err := fx.routinesStore.Runs().Get(runCtx, cmd.FireID)
			if err != nil {
				return err
			}
			rid := wantRetryRunID
			row.RunID = &rid
			row.Status = string(fire.StatusDone)
			return fx.routinesStore.Runs().Put(runCtx, row)
		},
	}

	regB := newFakeApplierRegistry()
	if err := routinesapi.RegisterAppliers(regB, routinesapi.ApplierConfig{
		Routines:   fx.routinesStore.Routines(),
		Triggers:   fx.routinesStore.Triggers(),
		Runs:       fx.routinesStore.Runs(),
		Workflows:  fx.prodcapStore.RoutineWorkflows(),
		Steps:      fx.prodcapStore.RoutineSteps(),
		StepRuns:   fx.prodcapStore.RoutineStepRuns(),
		Tx:         fx.routinesStore,
		FireRunner: runnerB,
		Clock:      fx.clock,
	}); err != nil {
		t.Fatalf("RegisterAppliers B: %v", err)
	}

	fireIDB := fire.FireID(routineID, routineID, fx.clock.Now(), "ev-retry")
	payloadB, _ := json.Marshal(cloudsched.RoutineFireCommand{
		FireID:      fireIDB,
		RoutineID:   routineID,
		TriggerID:   routineID,
		BotID:       atlasBotID,
		TriggerKind: fire.TriggerManual,
		ScheduledAt: fx.clock.Now(),
		EventID:     "ev-retry",
	})
	cmdB := ports.Command{
		DeviceID:  acmeDeviceID,
		AccountID: acmeAccountID,
		Type:      routinesapi.CommandTypeRoutineFire,
		Payload:   payloadB,
	}

	// Attempt 1: transient failure -> must return error (NOT ack) and record failed.
	if _, err := regB.handlers[routinesapi.CommandTypeRoutineFire](acmeCtx, cmdB); err == nil {
		t.Fatalf("expected transient error on attempt 1, got nil")
	}
	failedRow, err := fx.routinesStore.Runs().Get(acmeCtx, fireIDB)
	if err != nil || failedRow.Status != string(fire.StatusFailed) {
		t.Fatalf("after transient failure: row=%+v err=%v, want status=failed", failedRow, err)
	}

	// Attempt 2: retry with SAME fire_id -> MUST execute RunFire (not falsely ack duplicate) and succeed!
	resB2, err := regB.handlers[routinesapi.CommandTypeRoutineFire](acmeCtx, cmdB)
	if err != nil || resB2.Rejected {
		t.Fatalf("attempt 2 retry failed: res=%+v err=%v", resB2, err)
	}
	if runnerB.Calls() != 2 {
		t.Fatalf("expected RunFire to be called twice (fail + retry), got %d", runnerB.Calls())
	}
	doneRow, err := fx.routinesStore.Runs().Get(acmeCtx, fireIDB)
	if err != nil {
		t.Fatalf("get done row B: %v", err)
	}
	if doneRow.RunID == nil || *doneRow.RunID != wantRetryRunID || doneRow.Status != string(fire.StatusDone) {
		t.Fatalf("after retry: got run_id=%v status=%q, want run_id=%q status=done", doneRow.RunID, doneRow.Status, wantRetryRunID)
	}

	// Attempt 3: redelivery AFTER terminal done -> MUST dedupe cleanly without invoking RunFire again!
	resB3, err := regB.handlers[routinesapi.CommandTypeRoutineFire](acmeCtx, cmdB)
	if err != nil || resB3.Rejected {
		t.Fatalf("attempt 3 duplicate failed: res=%+v err=%v", resB3, err)
	}
	if runnerB.Calls() != 2 {
		t.Fatalf("terminal duplicate re-invoked RunFire: calls=%d, want 2", runnerB.Calls())
	}
}

// TestBugbot5_LocalRunRoutineNowPreservesRunnerRunIDAndStatus verifies defect #5:
// Local-mode Handler.RunRoutineNow re-reads the updated routine_runs row after
// h.fireRunner.RunFire instead of clobbering it back to dispatched with RunID=nil.
func TestBugbot5_LocalRunRoutineNowPreservesRunnerRunIDAndStatus(t *testing.T) {
	ctx := context.Background()
	fx := setupCloudFixture(t, fixtureOpts{online: true})
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	wantRunID := "01JLOCALRUN000000000000001"
	localRunner := &recordingFireRunner{
		fn: func(runCtx context.Context, cmd cloudsched.RoutineFireCommand) error {
			row, err := fx.routinesStore.Runs().Get(runCtx, cmd.FireID)
			if err != nil {
				return err
			}
			rid := wantRunID
			row.RunID = &rid
			row.Status = string(fire.StatusDone)
			return fx.routinesStore.Runs().Put(runCtx, row)
		},
	}

	localH, err := routinesapi.NewLocalHandler(routinesapi.LocalConfig{
		Routines:   fx.routinesStore.Routines(),
		Triggers:   fx.routinesStore.Triggers(),
		Runs:       fx.routinesStore.Runs(),
		Bots:       fx.botsStore.Bots(),
		Workflows:  fx.prodcapStore.RoutineWorkflows(),
		Steps:      fx.prodcapStore.RoutineSteps(),
		StepRuns:   fx.prodcapStore.RoutineStepRuns(),
		Tx:         fx.routinesStore,
		FireRunner: localRunner,
		Clock:      fx.clock,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}

	// Create routine via local handler.
	createReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
		strings.NewReader(`{"name":"Local Runner Check","instruction":"Do work"}`))
	createReq = createReq.WithContext(acmeCtx)
	createRec := httptest.NewRecorder()
	localH.CreateRoutine(createRec, createReq, atlasBotID, gen.CreateRoutineParams{})
	if createRec.Code != http.StatusOK {
		t.Fatalf("local create: expected 200, got %d (%s)", createRec.Code, createRec.Body.String())
	}
	routineID := *mustDecodeJSON[gen.Routine](t, createRec).Id

	// Trigger manual run via local handler.
	runReq := httptest.NewRequest(http.MethodPost, "/api/v1/routines/"+routineID+"/run", strings.NewReader(`{}`))
	runReq = runReq.WithContext(acmeCtx)
	runRec := httptest.NewRecorder()
	localH.RunRoutineNow(runRec, runReq, routineID, gen.RunRoutineNowParams{})
	if runRec.Code != http.StatusOK {
		t.Fatalf("local RunRoutineNow: expected 200, got %d (%s)", runRec.Code, runRec.Body.String())
	}
	runDTO := mustDecodeJSON[gen.Routine](t, runRec)
	if runDTO.RunId == nil || *runDTO.RunId != wantRunID {
		t.Fatalf("local RunRoutineNow response run_id = %v, want %q", runDTO.RunId, wantRunID)
	}
	if runDTO.Status == nil || *runDTO.Status != string(fire.StatusDone) {
		t.Fatalf("local RunRoutineNow response status = %v, want %q", runDTO.Status, fire.StatusDone)
	}

	// Verify persisted DB row was NOT clobbered either!
	persisted, err := fx.routinesStore.Runs().Get(acmeCtx, *runDTO.FireId)
	if err != nil {
		t.Fatalf("get persisted local run: %v", err)
	}
	if persisted.RunID == nil || *persisted.RunID != wantRunID {
		t.Fatalf("persisted local run RunID = %v, want %q", persisted.RunID, wantRunID)
	}
	if persisted.Status != string(fire.StatusDone) {
		t.Fatalf("persisted local run Status = %q, want %q", persisted.Status, fire.StatusDone)
	}
}

// TestBugbot6_UpdateRoutineAndApplierPreserveStepIDsUnderFK verifies defect #6:
// With SQLite PRAGMA foreign_keys = ON, UpdateRoutine and appliers.applyUpdate
// update preserved step IDs in place inside ONE single transaction (never deleting
// preserved steps referenced by routine_step_runs.step_id) and cleanly delete
// dependent routine_step_runs for removed steps inside the same transaction.
func TestBugbot6_UpdateRoutineAndApplierPreserveStepIDsUnderFK(t *testing.T) {
	ctx := context.Background()
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Enable SQLite FK enforcement so any FK violation fails immediately!
	if err := fx.coreStore.DB().Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatalf("enable PRAGMA foreign_keys: %v", err)
	}

	// 1. Create a 2-step DAG routine.
	createRec := fx.do(t, http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", ownerTok, map[string]any{
		"name":          "FK Protected DAG",
		"workflow_mode": "dag",
		"steps": []map[string]any{
			{"step_key": "fetch", "title": "Fetch v1", "depends_on": []string{}},
			{"step_key": "summarize", "title": "Summarize v1", "depends_on": []string{"fetch"}},
		},
	}, nil, true)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create DAG: expected 200, got %d (%s)", createRec.Code, createRec.Body.String())
	}
	dagDTO := mustDecodeJSON[gen.Routine](t, createRec)
	dagID := *dagDTO.Id
	if dagDTO.Steps == nil || len(*dagDTO.Steps) != 2 {
		t.Fatalf("expected 2 steps, got %+v", dagDTO.Steps)
	}
	stepFetchID := *(*dagDTO.Steps)[0].Id
	stepSumID := *(*dagDTO.Steps)[1].Id

	// 2. Seed a routine_runs row and routine_step_runs referencing BOTH stepFetchID and stepSumID.
	fireID := fire.FireID(dagID, dagID, fx.clock.Now(), "ev-fk")
	if _, err := fx.routinesStore.Runs().ClaimFire(acmeCtx, storeroutines.RoutineRun{
		FireID:      fireID,
		AccountID:   acmeAccountID,
		RoutineID:   dagID,
		TriggerID:   dagID,
		ScheduledAt: fx.clock.Now(),
		Status:      string(fire.StatusDone),
		CreatedAt:   fx.clock.Now(),
	}); err != nil {
		t.Fatalf("seed routine_run: %v", err)
	}
	srFetchID := storeroutines.NewULID()
	srSumID := storeroutines.NewULID()
	for _, sr := range []prodcapstore.RoutineStepRun{
		{ID: srFetchID, AccountID: acmeAccountID, FireID: fireID, RoutineID: dagID, StepID: stepFetchID, Status: string(portprodcap.StepRunDone), Attempt: 1},
		{ID: srSumID, AccountID: acmeAccountID, FireID: fireID, RoutineID: dagID, StepID: stepSumID, Status: string(portprodcap.StepRunDone), Attempt: 1},
	} {
		if err := fx.prodcapStore.RoutineStepRuns().Put(acmeCtx, sr); err != nil {
			t.Fatalf("seed step run %s: %v", sr.ID, err)
		}
	}

	// 3. PATCH updating step "fetch" in place (preserving stepFetchID), removing "summarize",
	//    and adding "brief" — MUST succeed under PRAGMA foreign_keys = ON!
	patch1 := fx.do(t, http.MethodPatch, "/api/v1/routines/"+dagID, ownerTok, map[string]any{
		"steps": []map[string]any{
			{"id": stepFetchID, "step_key": "fetch", "title": "Fetch v2", "depends_on": []string{}},
			{"step_key": "brief", "title": "Brief v1", "depends_on": []string{"fetch"}},
		},
	}, nil, true)
	if patch1.Code != http.StatusOK {
		t.Fatalf("PATCH preserved+removed steps under FK: expected 200, got %d (%s)", patch1.Code, patch1.Body.String())
	}
	patchedDTO := mustDecodeJSON[gen.Routine](t, patch1)
	if patchedDTO.Steps == nil || len(*patchedDTO.Steps) != 2 {
		t.Fatalf("expected 2 steps after patch, got %+v", patchedDTO.Steps)
	}
	if *(*patchedDTO.Steps)[0].Id != stepFetchID || *(*patchedDTO.Steps)[0].Title != "Fetch v2" {
		t.Fatalf("preserved step was not updated in place: got %+v", (*patchedDTO.Steps)[0])
	}
	stepBriefID := *(*patchedDTO.Steps)[1].Id

	// Historical routine_step_runs for preserved stepFetchID MUST still exist!
	if _, err := fx.prodcapStore.RoutineStepRuns().Get(acmeCtx, srFetchID); err != nil {
		t.Fatalf("historical step run for preserved step was deleted or lost: %v", err)
	}
	// Removed step's routine_step_runs MUST be cleanly deleted.
	if _, err := fx.prodcapStore.RoutineStepRuns().Get(acmeCtx, srSumID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected removed step's step_run to be deleted, got err=%v", err)
	}

	// 4. PATCH swapping step_keys between preserved stepFetchID and stepBriefID (UNIQUE key swap!).
	swapPatch := fx.do(t, http.MethodPatch, "/api/v1/routines/"+dagID, ownerTok, map[string]any{
		"steps": []map[string]any{
			{"id": stepFetchID, "step_key": "brief", "title": "Swapped To Brief", "depends_on": []string{}},
			{"id": stepBriefID, "step_key": "fetch", "title": "Swapped To Fetch", "depends_on": []string{"brief"}},
		},
	}, nil, true)
	if swapPatch.Code != http.StatusOK {
		t.Fatalf("PATCH swapping step_keys under FK+UNIQUE: expected 200, got %d (%s)", swapPatch.Code, swapPatch.Body.String())
	}

	// 5. Bot-side appliers.applyUpdate with preserved step ID under PRAGMA foreign_keys = ON!
	reg := newFakeApplierRegistry()
	if err := routinesapi.RegisterAppliers(reg, routinesapi.ApplierConfig{
		Routines:  fx.routinesStore.Routines(),
		Triggers:  fx.routinesStore.Triggers(),
		Runs:      fx.routinesStore.Runs(),
		Workflows: fx.prodcapStore.RoutineWorkflows(),
		Steps:     fx.prodcapStore.RoutineSteps(),
		StepRuns:  fx.prodcapStore.RoutineStepRuns(),
		Tx:        fx.routinesStore,
		Clock:     fx.clock,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}
	curRoutine, err := fx.routinesStore.Routines().Get(acmeCtx, dagID)
	if err != nil {
		t.Fatalf("get routine for applier update: %v", err)
	}
	curRoutine.Version++
	syncPayload, _ := json.Marshal(routinesapi.RoutineSyncPayload{
		Routine:      curRoutine,
		WorkflowMode: portprodcap.WorkflowModeDAG,
		Steps: []prodcapstore.RoutineStep{
			{
				ID:           stepFetchID,
				AccountID:    acmeAccountID,
				RoutineID:    dagID,
				StepKey:      "brief",
				Title:        "Applier Updated In Place",
				StepOrder:    0,
				DependsOn:    "[]",
				ToolOrPrompt: `{"kind":"prompt","prompt":"run"}`,
				TimeoutSec:   60,
				RetryPolicy:  "{}",
				OnFailure:    string(portprodcap.StepFailureAbort),
			},
		},
	})
	apRes, apErr := reg.handlers[routinesapi.CommandTypeRoutineUpdate](acmeCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		AccountID: acmeAccountID,
		Type:      routinesapi.CommandTypeRoutineUpdate,
		Payload:   syncPayload,
	})
	if apErr != nil || apRes.Rejected {
		t.Fatalf("appliers.applyUpdate under FK failed: res=%+v err=%v", apRes, apErr)
	}
	if _, err := fx.prodcapStore.RoutineStepRuns().Get(acmeCtx, srFetchID); err != nil {
		t.Fatalf("appliers.applyUpdate lost historical step run for preserved step: %v", err)
	}
}

// TestBugbot7_DeleteRoutineCascadesAllChildTablesAtomically verifies defect #7:
// DeleteRoutine (and appliers.applyDelete) delete routine_step_runs, routine_steps,
// webhook_endpoints, routine_items, routine_triggers, routine_runs, and routines
// all inside ONE single transaction in child-first FK order under PRAGMA foreign_keys = ON.
func TestBugbot7_DeleteRoutineCascadesAllChildTablesAtomically(t *testing.T) {
	ctx := context.Background()
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: true})
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// Create Postgres-compatible webhook_endpoints table with FK -> routines(id) and enable FKs!
	if err := fx.coreStore.DB().Exec(`
		CREATE TABLE IF NOT EXISTS webhook_endpoints (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			routine_id char(26) NOT NULL REFERENCES routines(id),
			secret_hash text NOT NULL,
			created_at timestamp NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create webhook_endpoints table: %v", err)
	}
	if err := fx.coreStore.DB().Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatalf("enable PRAGMA foreign_keys: %v", err)
	}

	// Re-create handler after webhook_endpoints table exists so txCoordinator binds Webhooks repo.
	h, err := routinesapi.NewHandler(routinesapi.Config{
		Routines:  fx.routinesStore.Routines(),
		Triggers:  fx.routinesStore.Triggers(),
		Runs:      fx.routinesStore.Runs(),
		Items:     fx.routinesStore.Items(),
		Webhooks:  fx.routinesStore.Webhooks(),
		Bots:      fx.botsStore.Bots(),
		Workflows: fx.prodcapStore.RoutineWorkflows(),
		Steps:     fx.prodcapStore.RoutineSteps(),
		StepRuns:  fx.prodcapStore.RoutineStepRuns(),
		Tx:        fx.routinesStore,
		Commands:  fx.commands,
		Leases: routinesapi.LeaseResolverFunc(func(_ context.Context, _ string) (routinesapi.DeviceLease, error) {
			if fx.leaseErr != nil {
				return routinesapi.DeviceLease{}, fx.leaseErr
			}
			return fx.lease, nil
		}),
		Enforcer: fx.enforcer,
		Auditor:  fx.auditor,
		Clock:    fx.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler with webhooks/items: %v", err)
	}

	ownerPrin := authzenforcer.Principal{Subject: authzenforcer.SubjectForUser(acmeOwnerID), AccountID: acmeAccountID}
	authCtx := ports.WithAccount(authzenforcer.WithPrincipal(ctx, ownerPrin), acmeAccountID)

	// Helper to create a fully populated routine across ALL 7 tables.
	seedFullRoutine := func(name string) (string, string, string) {
		createReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines", strings.NewReader(fmt.Sprintf(`{
			"name": %q,
			"workflow_mode": "dag",
			"triggers": [{"kind": "manual", "spec": {}}],
			"steps": [{"step_key": "s1", "title": "Step 1", "depends_on": []}]
		}`, name)))
		createReq = createReq.WithContext(authCtx)
		createRec := httptest.NewRecorder()
		h.CreateRoutine(createRec, createReq, atlasBotID, gen.CreateRoutineParams{})
		if createRec.Code != http.StatusOK {
			t.Fatalf("create full routine: expected 200, got %d (%s)", createRec.Code, createRec.Body.String())
		}
		dto := mustDecodeJSON[gen.Routine](t, createRec)
		rid := *dto.Id
		stepID := *(*dto.Steps)[0].Id

		// Seed routine_runs + routine_step_runs + routine_items + webhook_endpoints.
		fid := fire.FireID(rid, rid, fx.clock.Now(), "ev-"+name)
		if _, err := fx.routinesStore.Runs().ClaimFire(acmeCtx, storeroutines.RoutineRun{
			FireID:      fid,
			AccountID:   acmeAccountID,
			RoutineID:   rid,
			TriggerID:   rid,
			ScheduledAt: fx.clock.Now(),
			Status:      string(fire.StatusDone),
			CreatedAt:   fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed run: %v", err)
		}
		if err := fx.prodcapStore.RoutineStepRuns().Put(acmeCtx, prodcapstore.RoutineStepRun{
			ID:        storeroutines.NewULID(),
			AccountID: acmeAccountID,
			FireID:    fid,
			RoutineID: rid,
			StepID:    stepID,
			Status:    string(portprodcap.StepRunDone),
			Attempt:   1,
		}); err != nil {
			t.Fatalf("seed step run: %v", err)
		}
		if err := fx.routinesStore.Items().Put(acmeCtx, storeroutines.RoutineItem{
			RoutineID: rid,
			ItemKey:   "msg:42",
			AccountID: acmeAccountID,
			SeenAt:    fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed routine item: %v", err)
		}
		whID := storeroutines.NewULID()
		if err := fx.routinesStore.Webhooks().Put(acmeCtx, storeroutines.WebhookEndpoint{
			ID:         whID,
			AccountID:  acmeAccountID,
			RoutineID:  rid,
			SecretHash: "sha256:test-secret-hash",
			CreatedAt:  fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed webhook endpoint: %v", err)
		}
		return rid, fid, whID
	}

	assertAllDeleted := func(rid string) {
		t.Helper()
		checks := []struct {
			table string
			col   string
		}{
			{"routine_step_runs", "routine_id"},
			{"routine_steps", "routine_id"},
			{"webhook_endpoints", "routine_id"},
			{"routine_items", "routine_id"},
			{"routine_triggers", "routine_id"},
			{"routine_runs", "routine_id"},
			{"routines", "id"},
		}
		for _, c := range checks {
			var cnt int64
			if err := fx.coreStore.DB().Table(c.table).Where(c.col+" = ?", rid).Count(&cnt).Error; err != nil {
				t.Fatalf("count %s: %v", c.table, err)
			}
			if cnt != 0 {
				t.Fatalf("table %s still has %d rows for deleted routine %s", c.table, cnt, rid)
			}
		}
	}

	// 1. Delete via HTTP Handler.DeleteRoutine.
	rid1, _, _ := seedFullRoutine("Delete HTTP")
	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/routines/"+rid1, nil)
	delReq = delReq.WithContext(authCtx)
	delRec := httptest.NewRecorder()
	h.DeleteRoutine(delRec, delReq, rid1, gen.DeleteRoutineParams{})
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("DeleteRoutine with webhooks+items+steps+runs: expected 204, got %d (%s)", delRec.Code, delRec.Body.String())
	}
	assertAllDeleted(rid1)

	// 2. Delete via bot-side appliers.applyDelete.
	rid2, _, _ := seedFullRoutine("Delete Applier")
	reg := newFakeApplierRegistry()
	if err := routinesapi.RegisterAppliers(reg, routinesapi.ApplierConfig{
		Routines:  fx.routinesStore.Routines(),
		Triggers:  fx.routinesStore.Triggers(),
		Runs:      fx.routinesStore.Runs(),
		Items:     fx.routinesStore.Items(),
		Webhooks:  fx.routinesStore.Webhooks(),
		Workflows: fx.prodcapStore.RoutineWorkflows(),
		Steps:     fx.prodcapStore.RoutineSteps(),
		StepRuns:  fx.prodcapStore.RoutineStepRuns(),
		Tx:        fx.routinesStore,
		Clock:     fx.clock,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}
	delPayload, _ := json.Marshal(routinesapi.RoutineDeletePayload{RoutineID: rid2, BotID: atlasBotID})
	apRes, apErr := reg.handlers[routinesapi.CommandTypeRoutineDelete](acmeCtx, ports.Command{
		DeviceID:  acmeDeviceID,
		AccountID: acmeAccountID,
		Type:      routinesapi.CommandTypeRoutineDelete,
		Payload:   delPayload,
	})
	if apErr != nil || apRes.Rejected {
		t.Fatalf("appliers.applyDelete with webhooks+items+steps+runs failed: res=%+v err=%v", apRes, apErr)
	}
	assertAllDeleted(rid2)
	_ = ownerTok
}

// --- Round 2 Bugbot regression tests ---

type externalSQLCommandsWrapper struct {
	repo  *storedevices.CommandRepo
	calls int
}

func (w *externalSQLCommandsWrapper) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	w.calls++
	row, err := w.repo.Enqueue(ctx, deviceID, cmdType, storedevices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return row.ToPortCommand(), nil
}

// TestBugbotR2_1_ExternalSQLCommandsBindToSingleConnTx verifies Round 2 defect #1:
// Both WireApp (with non-nil a.Commands such as *lease.CommandRepoAdapter or another
// external SQL ports.Commands) and direct NewHandler with *lease.CommandRepoAdapter
// rebind tr.commands to txDevicesCommandAdapter on the active GORM transaction,
// preventing single-connection SQLite deadlocks (SetMaxOpenConns(1)), preserving
// transactional atomicity, and enforcing the revoked_at guard inside tx.
func TestBugbotR2_1_ExternalSQLCommandsBindToSingleConnTx(t *testing.T) {
	ctx := context.Background()
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: true, withCommands: false})
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	sqlDB, err := fx.coreStore.DB().DB()
	if err != nil {
		t.Fatalf("coreStore.DB().DB(): %v", err)
	}
	if err := storedevices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("storedevices.MigrateSQLiteCloudTables: %v", err)
	}

	dStore, err := storedevices.NewStore(fx.coreStore.DB(), storedevices.DialectSQLite, storedevices.WithLogger(fx.logger), storedevices.WithClock(fx.clock))
	if err != nil {
		t.Fatalf("storedevices.NewStore: %v", err)
	}

	// Seed an active online device + bot lease, plus a revoked device for revocation rollback checks.
	liveDevID := "01JDEVLIVE0000000000000001"
	if err := dStore.Devices.Put(acmeCtx, storedevices.Device{
		ID:        liveDevID,
		AccountID: acmeAccountID,
		Name:      "Single-Conn Desktop",
		Kind:      storedevices.DeviceKindDesktop,
		PublicKey: []byte("pk-live"),
	}); err != nil {
		t.Fatalf("seed live device: %v", err)
	}
	if err := dStore.BotLeases.Put(acmeCtx, storedevices.BotLease{
		BotID:     atlasBotID,
		AccountID: acmeAccountID,
		DeviceID:  liveDevID,
		Fence:     1,
		ExpiresAt: fx.clock.Now().Add(10 * time.Minute),
	}); err != nil {
		t.Fatalf("seed live lease: %v", err)
	}

	revokedAt := fx.clock.Now().Add(-time.Minute)
	revokedDevID := "01JDEVREVOKED0000000000009"
	if err := dStore.Devices.Put(acmeCtx, storedevices.Device{
		ID:        revokedDevID,
		AccountID: acmeAccountID,
		Name:      "Revoked Device",
		Kind:      storedevices.DeviceKindDesktop,
		PublicKey: []byte("pk-rev"),
		RevokedAt: &revokedAt,
	}); err != nil {
		t.Fatalf("seed revoked device: %v", err)
	}

	// Clamp SQLite pool to ONE single open connection so any out-of-tx root-pool
	// query inside txCoordinator.run deadlocks immediately until ctx timeout.
	sqlDB.SetMaxOpenConns(1)
	sqlDB.SetMaxIdleConns(1)

	ownerPrin := authzenforcer.Principal{Subject: authzenforcer.SubjectForUser(acmeOwnerID), AccountID: acmeAccountID}
	runCRUDCycle := func(t *testing.T, h *routinesapi.Handler, prefix string, startCSeq int64) {
		t.Helper()
		opCtx, cancel := context.WithTimeout(ports.WithAccount(authzenforcer.WithPrincipal(ctx, ownerPrin), acmeAccountID), 5*time.Second)
		defer cancel()

		// CreateRoutine
		cReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
			strings.NewReader(fmt.Sprintf(`{"name":%q,"instruction":"single conn check"}`, prefix+" Routine")))
		cReq = cReq.WithContext(opCtx)
		cRec := httptest.NewRecorder()
		h.CreateRoutine(cRec, cReq, atlasBotID, gen.CreateRoutineParams{})
		if cRec.Code != http.StatusOK {
			t.Fatalf("%s create: expected 200, got %d (%s)", prefix, cRec.Code, cRec.Body.String())
		}
		cDTO := mustDecodeJSON[gen.Routine](t, cRec)
		if cDTO.CommandSeq == nil || *cDTO.CommandSeq != startCSeq {
			t.Fatalf("%s create command_seq = %v, want %d", prefix, cDTO.CommandSeq, startCSeq)
		}
		rid := *cDTO.Id

		// UpdateRoutine
		uReq := httptest.NewRequest(http.MethodPatch, "/api/v1/routines/"+rid,
			strings.NewReader(fmt.Sprintf(`{"name":%q}`, prefix+" Routine v2")))
		uReq = uReq.WithContext(opCtx)
		uRec := httptest.NewRecorder()
		h.UpdateRoutine(uRec, uReq, rid, gen.UpdateRoutineParams{})
		if uRec.Code != http.StatusOK {
			t.Fatalf("%s update: expected 200, got %d (%s)", prefix, uRec.Code, uRec.Body.String())
		}
		uDTO := mustDecodeJSON[gen.Routine](t, uRec)
		if uDTO.CommandSeq == nil || *uDTO.CommandSeq != startCSeq+1 {
			t.Fatalf("%s update command_seq = %v, want %d", prefix, uDTO.CommandSeq, startCSeq+1)
		}

		// RunRoutineNow
		rReq := httptest.NewRequest(http.MethodPost, "/api/v1/routines/"+rid+"/run", strings.NewReader(`{}`))
		rReq = rReq.WithContext(opCtx)
		rRec := httptest.NewRecorder()
		h.RunRoutineNow(rRec, rReq, rid, gen.RunRoutineNowParams{})
		if rRec.Code != http.StatusOK {
			t.Fatalf("%s run: expected 200, got %d (%s)", prefix, rRec.Code, rRec.Body.String())
		}
		rDTO := mustDecodeJSON[gen.Routine](t, rRec)
		if rDTO.CommandSeq == nil || *rDTO.CommandSeq != startCSeq+2 {
			t.Fatalf("%s run command_seq = %v, want %d", prefix, rDTO.CommandSeq, startCSeq+2)
		}

		// DeleteRoutine
		dReq := httptest.NewRequest(http.MethodDelete, "/api/v1/routines/"+rid, nil)
		dReq = dReq.WithContext(opCtx)
		dRec := httptest.NewRecorder()
		h.DeleteRoutine(dRec, dReq, rid, gen.DeleteRoutineParams{})
		if dRec.Code != http.StatusNoContent {
			t.Fatalf("%s delete: expected 204, got %d (%s)", prefix, dRec.Code, dRec.Body.String())
		}
	}

	// Subtest A: WireApp with non-nil a.Commands = *lease.CommandRepoAdapter on SetMaxOpenConns(1).
	t.Run("WireApp_with_lease_CommandRepoAdapter", func(t *testing.T) {
		a := &app.App{
			Config:   app.Config{Role: app.RoleAPI},
			Repos:    app.NewRepos(),
			Enforcer: fx.enforcer,
			Commands: cloudlease.NewCommandAdapter(dStore.Commands),
			Clock:    fx.clock,
			Logger:   fx.logger,
		}
		a.Repos.Register("core.store", fx.coreStore)
		routinesapi.WireApp(a)
		rawH, ok := a.Repos.Lookup("routines.handler")
		if !ok {
			t.Fatalf("WireApp did not register routines.handler")
		}
		runCRUDCycle(t, rawH.(*routinesapi.Handler), "WireLeaseAdapter", 1)
	})

	// Subtest B: WireApp with an arbitrary external SQL ports.Commands wrapper on SetMaxOpenConns(1).
	t.Run("WireApp_with_custom_external_SQL_wrapper", func(t *testing.T) {
		wrapper := &externalSQLCommandsWrapper{repo: dStore.Commands}
		a := &app.App{
			Config:   app.Config{Role: app.RoleAPI},
			Repos:    app.NewRepos(),
			Enforcer: fx.enforcer,
			Commands: wrapper,
			Clock:    fx.clock,
			Logger:   fx.logger,
		}
		a.Repos.Register("core.store", fx.coreStore)
		routinesapi.WireApp(a)
		rawH, ok := a.Repos.Lookup("routines.handler")
		if !ok {
			t.Fatalf("WireApp did not register routines.handler")
		}
		runCRUDCycle(t, rawH.(*routinesapi.Handler), "WireCustomSQL", 5)
		if wrapper.calls != 0 {
			t.Fatalf("expected WireApp tx to rebind onto txDevicesCommandAdapter without calling outer root-pool wrapper, got %d calls", wrapper.calls)
		}
	})

	// Subtest C: Direct NewHandler with *lease.CommandRepoAdapter (no WireApp, SQLCommands unset)
	//            verifying both single-conn tx execution AND revoked_at rollback guard.
	t.Run("NewHandler_with_lease_CommandRepoAdapter_and_revoked_guard", func(t *testing.T) {
		directH, err := routinesapi.NewHandler(routinesapi.Config{
			Routines:  fx.routinesStore.Routines(),
			Triggers:  fx.routinesStore.Triggers(),
			Runs:      fx.routinesStore.Runs(),
			Bots:      fx.botsStore.Bots(),
			Workflows: fx.prodcapStore.RoutineWorkflows(),
			Steps:     fx.prodcapStore.RoutineSteps(),
			StepRuns:  fx.prodcapStore.RoutineStepRuns(),
			Tx:        fx.routinesStore,
			Commands:  cloudlease.NewCommandAdapter(dStore.Commands),
			Leases: routinesapi.NewDevicesLeaseResolver(routinesapi.DevicesLeaseConfig{
				Leases:  dStore.BotLeases,
				Devices: dStore.Devices,
				Bots:    fx.botsStore.Bots(),
				Clock:   fx.clock,
			}),
			Enforcer: fx.enforcer,
			Clock:    fx.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}
		runCRUDCycle(t, directH, "DirectLeaseAdapter", 9)

		// Verify txDevicesCommandAdapter enforces revoked_at guard and rolls back routine creation.
		revokedH, err := routinesapi.NewHandler(routinesapi.Config{
			Routines:  fx.routinesStore.Routines(),
			Triggers:  fx.routinesStore.Triggers(),
			Runs:      fx.routinesStore.Runs(),
			Bots:      fx.botsStore.Bots(),
			Workflows: fx.prodcapStore.RoutineWorkflows(),
			Steps:     fx.prodcapStore.RoutineSteps(),
			StepRuns:  fx.prodcapStore.RoutineStepRuns(),
			Tx:        fx.routinesStore,
			Commands:  cloudlease.NewCommandAdapter(dStore.Commands),
			Leases: routinesapi.LeaseResolverFunc(func(_ context.Context, _ string) (routinesapi.DeviceLease, error) {
				return routinesapi.DeviceLease{DeviceID: revokedDevID, Fence: 1, Online: true}, nil
			}),
			Enforcer: fx.enforcer,
			Clock:    fx.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler revoked: %v", err)
		}
		opCtx, cancel := context.WithTimeout(ports.WithAccount(authzenforcer.WithPrincipal(ctx, ownerPrin), acmeAccountID), 5*time.Second)
		defer cancel()
		beforePage, err := fx.routinesStore.Routines().List(opCtx, ports.ListOpts{Filter: map[string]string{"bot_id": atlasBotID}})
		if err != nil {
			t.Fatalf("list before revoked check: %v", err)
		}
		revReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
			strings.NewReader(`{"name":"Must Rollback On Revoked","instruction":"nope"}`))
		revReq = revReq.WithContext(opCtx)
		revRec := httptest.NewRecorder()
		revokedH.CreateRoutine(revRec, revReq, atlasBotID, gen.CreateRoutineParams{})
		if revRec.Code != http.StatusServiceUnavailable {
			t.Fatalf("concurrently revoked device create: expected 503 bot_offline, got %d (%s)", revRec.Code, revRec.Body.String())
		}
		if p := mustDecodeJSON[httpx.Problem](t, revRec); p.Code != httpx.CodeBotOffline {
			t.Fatalf("revoked device code = %q, want %q", p.Code, httpx.CodeBotOffline)
		}
		afterPage, err := fx.routinesStore.Routines().List(opCtx, ports.ListOpts{Filter: map[string]string{"bot_id": atlasBotID}})
		if err != nil {
			t.Fatalf("list after revoked check: %v", err)
		}
		if len(afterPage.Items) != len(beforePage.Items) {
			t.Fatalf("routine was not rolled back on revoked device guard: before=%d after=%d", len(beforePage.Items), len(afterPage.Items))
		}
	})
}

// TestBugbotR2_2_LazyWebhookWiringWithoutStartupHasTable verifies Round 2 defect #2:
//   - WireApp and NewHandler perform ZERO startup HasTable queries (safe for lazy DBs / pending migrations).
//   - Deleting before webhook_endpoints exists succeeds and NEVER permanently caches false.
//   - Creating webhook_endpoints AFTER NewHandler/WireApp construction (with FK -> routines(id))
//     allows the SAME pre-constructed handlers to delete routines and cascade webhook_endpoints cleanly.
func TestBugbotR2_2_LazyWebhookWiringWithoutStartupHasTable(t *testing.T) {
	ctx := context.Background()
	fx := setupCloudFixture(t, fixtureOpts{online: true, withLease: false, withCommands: false})
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	ownerPrin := authzenforcer.Principal{Subject: authzenforcer.SubjectForUser(acmeOwnerID), AccountID: acmeAccountID}
	authCtx := ports.WithAccount(authzenforcer.WithPrincipal(ctx, ownerPrin), acmeAccountID)

	// Ensure cloud devices tables exist for WireApp's lease resolver, while
	// webhook_endpoints does NOT exist at handler construction time.
	sqlDB, err := fx.coreStore.DB().DB()
	if err != nil {
		t.Fatalf("coreStore.DB().DB(): %v", err)
	}
	if err := storedevices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("storedevices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := fx.coreStore.DB().Exec("DROP TABLE IF EXISTS webhook_endpoints").Error; err != nil {
		t.Fatalf("drop webhook_endpoints: %v", err)
	}

	// Construct BOTH a WireApp handler and a direct NewHandler BEFORE webhook_endpoints exists!
	a := &app.App{
		Config:   app.Config{Role: app.RoleAPI},
		Repos:    app.NewRepos(),
		Enforcer: fx.enforcer,
		Clock:    fx.clock,
		Logger:   fx.logger,
	}
	a.Repos.Register("core.store", fx.coreStore)
	routinesapi.WireApp(a)
	rawWired, ok := a.Repos.Lookup("routines.handler")
	if !ok {
		t.Fatalf("WireApp did not register routines.handler")
	}
	wiredH := rawWired.(*routinesapi.Handler)

	directH, err := routinesapi.NewHandler(routinesapi.Config{
		Routines:  fx.routinesStore.Routines(),
		Triggers:  fx.routinesStore.Triggers(),
		Runs:      fx.routinesStore.Runs(),
		Bots:      fx.botsStore.Bots(),
		Workflows: fx.prodcapStore.RoutineWorkflows(),
		Steps:     fx.prodcapStore.RoutineSteps(),
		StepRuns:  fx.prodcapStore.RoutineStepRuns(),
		Tx:        fx.routinesStore,
		Enforcer:  fx.enforcer,
		Clock:     fx.clock,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	createOne := func(h *routinesapi.Handler, name string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/routines",
			strings.NewReader(fmt.Sprintf(`{"name":%q,"instruction":"lazy webhook test"}`, name)))
		req = req.WithContext(authCtx)
		rec := httptest.NewRecorder()
		h.CreateRoutine(rec, req, atlasBotID, gen.CreateRoutineParams{})
		if rec.Code != http.StatusOK {
			t.Fatalf("create %s: expected 200, got %d (%s)", name, rec.Code, rec.Body.String())
		}
		return *mustDecodeJSON[gen.Routine](t, rec).Id
	}
	deleteOne := func(h *routinesapi.Handler, rid, label string) {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/routines/"+rid, nil)
		req = req.WithContext(authCtx)
		rec := httptest.NewRecorder()
		h.DeleteRoutine(rec, req, rid, gen.DeleteRoutineParams{})
		if rec.Code != http.StatusNoContent {
			t.Fatalf("delete %s (%s): expected 204, got %d (%s)", label, rid, rec.Code, rec.Body.String())
		}
	}

	// 1. Delete via BOTH handlers while webhook_endpoints is STILL absent — must succeed
	//    and MUST NOT cache false permanently!
	preWiredID := createOne(wiredH, "Pre-Migration Wired")
	deleteOne(wiredH, preWiredID, "pre-migration wired")
	preDirectID := createOne(directH, "Pre-Migration Direct")
	deleteOne(directH, preDirectID, "pre-migration direct")

	// 2. Now run the migration creating webhook_endpoints with FK -> routines(id) AFTER construction!
	if err := fx.coreStore.DB().Exec(`
		CREATE TABLE webhook_endpoints (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			routine_id char(26) NOT NULL REFERENCES routines(id),
			secret_hash text NOT NULL,
			created_at timestamp NOT NULL
		)
	`).Error; err != nil {
		t.Fatalf("create webhook_endpoints after construction: %v", err)
	}
	if err := fx.coreStore.DB().Exec("PRAGMA foreign_keys = ON").Error; err != nil {
		t.Fatalf("enable PRAGMA foreign_keys: %v", err)
	}

	// 3. Create routines + webhook_endpoints rows and delete using the SAME pre-constructed handlers!
	for _, tc := range []struct {
		name string
		h    *routinesapi.Handler
	}{
		{name: "Post-Migration Wired", h: wiredH},
		{name: "Post-Migration Direct", h: directH},
	} {
		rid := createOne(tc.h, tc.name)
		if err := fx.routinesStore.Webhooks().Put(acmeCtx, storeroutines.WebhookEndpoint{
			ID:         storeroutines.NewULID(),
			AccountID:  acmeAccountID,
			RoutineID:  rid,
			SecretHash: "sha256:post-migration-secret",
			CreatedAt:  fx.clock.Now(),
		}); err != nil {
			t.Fatalf("seed webhook for %s: %v", tc.name, err)
		}
		deleteOne(tc.h, rid, tc.name)

		var whCnt, rCnt int64
		if err := fx.coreStore.DB().Table("webhook_endpoints").Where("routine_id = ?", rid).Count(&whCnt).Error; err != nil {
			t.Fatalf("count webhooks %s: %v", tc.name, err)
		}
		if err := fx.coreStore.DB().Table("routines").Where("id = ?", rid).Count(&rCnt).Error; err != nil {
			t.Fatalf("count routines %s: %v", tc.name, err)
		}
		if whCnt != 0 || rCnt != 0 {
			t.Fatalf("%s left rows behind: webhooks=%d routines=%d", tc.name, whCnt, rCnt)
		}
	}

	// 4. Verify WireApp and NewHandler issue ZERO SQL queries at construction time
	//    (closing the underlying *sql.DB beforehand proves construction succeeds without touching DB).
	lazyPath := filepath.Join(t.TempDir(), "lazy_startup_test.db")
	lazyCore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: lazyPath})
	if err != nil {
		t.Fatalf("open lazy corestore: %v", err)
	}
	lazySQL, err := lazyCore.DB().DB()
	if err != nil {
		t.Fatalf("lazy corestore DB(): %v", err)
	}
	if err := lazySQL.Close(); err != nil {
		t.Fatalf("close lazy sql.DB before WireApp: %v", err)
	}
	lazyApp := &app.App{
		Config:   app.Config{Role: app.RoleAPI},
		Repos:    app.NewRepos(),
		Enforcer: fx.enforcer,
		Clock:    fx.clock,
		Logger:   fx.logger,
	}
	lazyApp.Repos.Register("core.store", lazyCore)
	routinesapi.WireApp(lazyApp)
	if _, ok := lazyApp.Repos.Lookup("routines.handler"); !ok {
		t.Fatalf("WireApp failed when DB was unreachable/closed at construction time (must perform zero startup DB I/O)")
	}
}
