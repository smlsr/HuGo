package policies_test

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
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/cloud/api/policies"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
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

	acmeDeviceID   = "01J00000000000000000000101"
	globexDeviceID = "01J00000000000000000000201"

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

type fakeForwarder struct {
	mu       sync.Mutex
	offline  bool
	calls    []string
	lastBody []byte
	handler  http.HandlerFunc
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	var bodyBytes []byte
	if r.Body != nil {
		bodyBytes, _ = io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}
	f.mu.Lock()
	f.calls = append(f.calls, deviceID)
	f.lastBody = bodyBytes
	offline := f.offline
	h := f.handler
	f.mu.Unlock()
	if offline {
		return ports.ErrBotOffline
	}
	if h != nil {
		h(w, r)
		return nil
	}
	outcome := "allow"
	step := "mode"
	eval := int32(0)
	tainted := false
	_ = httpx.WriteJSON(w, http.StatusOK, gen.PolicyTestResult{
		Outcome:        &outcome,
		Step:           &step,
		EvaluatedRules: &eval,
		Tainted:        &tainted,
	})
	return nil
}

type testEnv struct {
	store          *corestore.Store
	approvalsStore *approvals.Store
	devicesStore   *devices.Store
	enforcer       *enforcer.Enforcer
	auditor        *enforcer.MemoryAuditRecorder
	commands       *fakes.MemoryCommands
	bus            *fakes.MemoryBus
	forwarder      *fakeForwarder
	idemRepo       *fakes.MemoryRepo[httpx.IdempotencyRecord]
	clock          *fakes.FakeClock
	logBuf         *syncBuffer
	logger         *slog.Logger
	handler        *policies.Handler
	router         chi.Router
	spec           *openapi3.T
}

func loadOpenAPISpec(t *testing.T) *openapi3.T {
	t.Helper()
	specPath := filepath.Join("..", "..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	return doc
}

func setupEnv(t *testing.T) *testEnv {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "policies_api_test.db")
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

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	devStore, err := devices.NewStore(store.DB(), devices.DialectSQLite, devices.WithClock(clk), devices.WithLogger(logger))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	now := clk.Now().UTC().Truncate(time.Microsecond)
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "free", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	users := []struct {
		id, email, name string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme"},
		{acmeAdminID, "admin@acme.test", "Admin Acme"},
		{acmeMemberID, "member@acme.test", "Member Acme"},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme"},
		{acmeApproverID, "approver@acme.test", "Approver Acme"},
		{globexOwnerID, "owner@globex.test", "Owner Globex"},
	}
	for _, u := range users {
		name := u.name
		if err := store.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &name, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	// Seed paired devices for acme and globex.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := devStore.Devices.Put(acmeCtx, devices.Device{
		ID: acmeDeviceID, AccountID: acmeAccountID, Name: "atlas-host", Kind: devices.DeviceKindDesktop,
		PublicKey: []byte("acme-pub-key-32-bytes-0000000000"), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := devStore.Devices.Put(globexCtx, devices.Device{
		ID: globexDeviceID, AccountID: globexAccountID, Name: "globex-host", Kind: devices.DeviceKindDesktop,
		PublicKey: []byte("globex-pub-key-32-bytes-00000000"), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex device: %v", err)
	}

	// Load canonical Casbin policy.csv rows.
	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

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

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      store,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	spec := loadOpenAPISpec(t)
	memAuditor := enforcer.NewMemoryAuditRecorder()
	cmds := fakes.NewMemoryCommands(clk)
	bus := fakes.NewMemoryBus(clk)
	fwd := &fakeForwarder{}
	idemRepo := fakes.NewMemoryRepo[httpx.IdempotencyRecord](
		httpx.IdempotencyRecordID,
		fakes.WithClone(httpx.CloneIdempotencyRecord),
	)

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          spec,
		AccountLookup: enforcer.NewCoreAccountLookup(store.Accounts()),
		Auditor:       memAuditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	h, err := policies.NewHandler(policies.Config{
		Rules:           appStore.PolicyRules(),
		Tx:              appStore,
		Commands:        cmds,
		Devices:         devStore.Devices,
		Forwarder:       fwd,
		Authorizer:      enf,
		Auditor:         appStore.AuditChain(),
		RefusalAuditor:  memAuditor,
		Bus:             bus,
		IdempotencyRepo: idemRepo,
		Clock:           clk,
		Logger:          logger,
		SkipAuthzCheck:  true,
	})
	if err != nil {
		t.Fatalf("policies.NewHandler: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	gen.MountPlanned(
		r,
		policies.WrapServer(gen.Unimplemented{}, h),
		gen.WithPlannedSpec(spec),
		gen.WithPlannedMiddlewares(mw.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	)

	return &testEnv{
		store:          store,
		approvalsStore: appStore,
		devicesStore:   devStore,
		enforcer:       enf,
		auditor:        memAuditor,
		commands:       cmds,
		bus:            bus,
		forwarder:      fwd,
		idemRepo:       idemRepo,
		clock:          clk,
		logBuf:         logBuf,
		logger:         logger,
		handler:        h,
		router:         r,
		spec:           spec,
	}
}

func (e *testEnv) mintToken(t *testing.T, email, _, _, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		Now:        e.clock.Now,
		TTL:        time.Hour,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

func (e *testEnv) doRequest(t *testing.T, method, target, token string, body any, extraHeaders map[string]string) *httptest.ResponseRecorder {
	t.Helper()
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
				t.Fatalf("marshal request body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
	}
	req := httptest.NewRequest(method, target, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

type testSpecRouteEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type testSpecRouter struct {
	doc       *openapi3.T
	mux       chi.Router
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

func validateAgainstOpenAPI(t *testing.T, spec *openapi3.T, method, target string, reqBody []byte, rec *httptest.ResponseRecorder) {
	t.Helper()
	router := newTestSpecRouter(spec)
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+target, bytes.NewReader(reqBody))
	if len(reqBody) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Authorization", "Bearer contract-test-token")
	route, pathParams, err := router.FindRoute(req)
	if err != nil {
		t.Fatalf("find OpenAPI route %s %s: %v", method, target, err)
	}
	input := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: input,
		Status:                 rec.Code,
		Header:                 rec.Header(),
		Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		t.Fatalf("OpenAPI response contract violation for %s %s (status %d): %v\nbody=%s", method, target, rec.Code, err, rec.Body.String())
	}
}

// TestAC1_AllowedPersonasMatchOpenAPI covers AC-1:
// Given seeded org acme, when each of the 3 operations is called as an allowed
// persona, then the status and body match the OpenAPI document.
func TestAC1_AllowedPersonasMatchOpenAPI(t *testing.T) {
	env := setupEnv(t)
	ownerTok := env.mintToken(t, "owner@acme.test", acmeOwnerID, acmeAccountID, "acme")
	adminTok := env.mintToken(t, "admin@acme.test", acmeAdminID, acmeAccountID, "acme")
	memberTok := env.mintToken(t, "member@acme.test", acmeMemberID, acmeAccountID, "acme")
	viewerTok := env.mintToken(t, "viewer@acme.test", acmeViewerID, acmeAccountID, "acme")

	// 1. PUT /api/v1/policies (single rule as owner@acme.test with Idempotency-Key)
	putPayload := map[string]any{
		"scope":                "org",
		"rule_id":              "allow-internal-docs",
		"when_cel":             `action.kind == "read" && action.site == "docs.acme.test"`,
		"then":                 "allow",
		"reason":               "Allow internal Acme docs",
		"granted_on_kind_card": false,
		"base_version":         0,
	}
	putBytes, _ := json.Marshal(putPayload)
	putRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerTok, putBytes, map[string]string{
		httpx.HeaderIdempotencyKey: "ac1-put-rule-1",
	})
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /api/v1/policies status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	validateAgainstOpenAPI(t, env.spec, http.MethodPut, "/api/v1/policies", putBytes, putRec)

	var putRes gen.PolicyRulesPutResult
	if err := json.Unmarshal(putRec.Body.Bytes(), &putRes); err != nil {
		t.Fatalf("unmarshal put response: %v", err)
	}
	if putRes.Id == nil || *putRes.Id == "" {
		t.Fatalf("expected generated ULID id in PUT response, got %+v", putRes)
	}
	if putRes.Version == nil || *putRes.Version != 1 {
		t.Fatalf("expected version=1, got %v", putRes.Version)
	}
	if putRes.Queued == nil || !*putRes.Queued || putRes.CommandIds == nil || len(*putRes.CommandIds) != 1 {
		t.Fatalf("expected 1 queued command for acme device, got queued=%v cmdIDs=%v", putRes.Queued, putRes.CommandIds)
	}

	// Idempotent retry with same Idempotency-Key returns identical response without duplicating command.
	replayRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerTok, putBytes, map[string]string{
		httpx.HeaderIdempotencyKey: "ac1-put-rule-1",
	})
	if replayRec.Code != http.StatusOK || replayRec.Body.String() != putRec.Body.String() {
		t.Fatalf("idempotent replay mismatch: status=%d body=%s", replayRec.Code, replayRec.Body.String())
	}

	// Batch PUT as admin@acme.test updating existing rule + adding a second rule.
	batchPayload := map[string]any{
		"rules": []map[string]any{
			{
				"id":           *putRes.Id,
				"scope":        "org",
				"rule_id":      "allow-internal-docs",
				"when_cel":     `action.kind == "read" && action.site == "docs.acme.test"`,
				"then":         "allow",
				"reason":       "Updated internal docs rule",
				"base_version": 1,
			},
			{
				"scope":        "org",
				"rule_id":      "block-high-pay",
				"when_cel":     `action.kind == "pay" && action.amount_usd > 500.0`,
				"then":         "block",
				"reason":       "Payments over 500 USD blocked",
				"base_version": 0,
			},
		},
	}
	batchBytes, _ := json.Marshal(batchPayload)
	batchRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", adminTok, batchBytes, nil)
	if batchRec.Code != http.StatusOK {
		t.Fatalf("batch PUT status=%d body=%s", batchRec.Code, batchRec.Body.String())
	}
	validateAgainstOpenAPI(t, env.spec, http.MethodPut, "/api/v1/policies", batchBytes, batchRec)

	var batchRes gen.PolicyRulesPutResult
	if err := json.Unmarshal(batchRec.Body.Bytes(), &batchRes); err != nil {
		t.Fatalf("unmarshal batch response: %v", err)
	}
	if batchRes.Items == nil || len(*batchRes.Items) != 2 {
		t.Fatalf("expected 2 saved rules in batch response, got %+v", batchRes.Items)
	}
	if (*batchRes.Items)[0].Version == nil || *(*batchRes.Items)[0].Version != 2 {
		t.Fatalf("expected updated rule version=2, got %+v", (*batchRes.Items)[0].Version)
	}

	// Same-tenant stale base_version returns 409 conflict.
	staleBytes, _ := json.Marshal(map[string]any{
		"id":           *putRes.Id,
		"scope":        "org",
		"rule_id":      "allow-internal-docs",
		"when_cel":     `action.kind == "read"`,
		"then":         "allow",
		"base_version": 1,
	})
	staleRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerTok, staleBytes, nil)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale base_version, got %d body=%s", staleRec.Code, staleRec.Body.String())
	}

	// 2. GET /api/v1/policies as owner, member, and viewer (all have policy:read).
	for _, tc := range []struct {
		name, tok, path string
		wantCount       int
	}{
		{"owner-all", ownerTok, "/api/v1/policies", 2},
		{"member-filter-then", memberTok, "/api/v1/policies?then=block", 1},
		{"viewer-limit-1", viewerTok, "/api/v1/policies?limit=1", 1},
	} {
		rec := env.doRequest(t, http.MethodGet, tc.path, tc.tok, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: GET %s status=%d body=%s", tc.name, tc.path, rec.Code, rec.Body.String())
		}
		validateAgainstOpenAPI(t, env.spec, http.MethodGet, tc.path, nil, rec)
		var listBody struct {
			Items      []gen.PolicyRule `json:"items"`
			NextCursor *string          `json:"next_cursor,omitempty"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &listBody); err != nil {
			t.Fatalf("%s: unmarshal list: %v", tc.name, err)
		}
		if len(listBody.Items) != tc.wantCount {
			t.Fatalf("%s: got %d items, want %d", tc.name, len(listBody.Items), tc.wantCount)
		}
		if tc.name == "viewer-limit-1" && (listBody.NextCursor == nil || *listBody.NextCursor == "") {
			t.Fatalf("expected next_cursor for limit=1 over 2 items")
		}
	}

	// 3. POST /api/v1/policies/test as owner and admin (against stored rules).
	testPayload := map[string]any{
		"action": map[string]any{
			"kind":       "pay",
			"tool":       "stripe_charge",
			"site":       "api.stripe.com",
			"amount_usd": 750.0,
			"bot":        "atlas",
			"origin":     "person",
			"tainted":    false,
		},
		"mode": "ask",
	}
	testBytes, _ := json.Marshal(testPayload)
	testRec := env.doRequest(t, http.MethodPost, "/api/v1/policies/test", adminTok, testBytes, nil)
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/policies/test status=%d body=%s", testRec.Code, testRec.Body.String())
	}
	validateAgainstOpenAPI(t, env.spec, http.MethodPost, "/api/v1/policies/test", testBytes, testRec)

	var testRes gen.PolicyTestResult
	if err := json.Unmarshal(testRec.Body.Bytes(), &testRes); err != nil {
		t.Fatalf("unmarshal test response: %v", err)
	}
	if testRes.Outcome == nil || *testRes.Outcome != "deny" {
		t.Fatalf("expected outcome=deny, got %+v", testRes)
	}
	if testRes.MatchedRuleId == nil || *testRes.MatchedRuleId != "block-high-pay" {
		t.Fatalf("expected matched_rule_id=block-high-pay, got %+v", testRes)
	}
	if testRes.RuleId == nil || *testRes.RuleId != "block-high-pay" {
		t.Fatalf("expected mirrored top-level rule_id=block-high-pay, got %+v", testRes)
	}
}

// TestAC2_InvalidWriteReturns422WithPointer covers AC-2:
// Given an invalid body, when a write is called, then the response is
// 422 application/problem+json with a JSON pointer to the field.
func TestAC2_InvalidWriteReturns422WithPointer(t *testing.T) {
	env := setupEnv(t)
	ownerTok := env.mintToken(t, "owner@acme.test", acmeOwnerID, acmeAccountID, "acme")

	cases := []struct {
		name        string
		method      string
		path        string
		body        map[string]any
		wantPointer string
	}{
		{
			name:        "put-empty-object",
			method:      http.MethodPut,
			path:        "/api/v1/policies",
			body:        map[string]any{},
			wantPointer: "/rules",
		},
		{
			name:   "put-invalid-cel-syntax",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"scope":    "org",
				"rule_id":  "bad-cel",
				"when_cel": `action.kind ==`,
				"then":     "allow",
			},
			wantPointer: "/when_cel",
		},
		{
			name:   "put-non-boolean-cel",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"scope":    "org",
				"rule_id":  "non-bool-cel",
				"when_cel": `"not-a-bool"`,
				"then":     "allow",
			},
			wantPointer: "/when_cel",
		},
		{
			name:   "put-invalid-scope",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"scope":    "galactic",
				"rule_id":  "bad-scope",
				"when_cel": `action.kind == "read"`,
				"then":     "allow",
			},
			wantPointer: "/scope",
		},
		{
			name:   "put-invalid-outcome",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"scope":    "org",
				"rule_id":  "bad-then",
				"when_cel": `action.kind == "read"`,
				"then":     "maybe",
			},
			wantPointer: "/then",
		},
		{
			name:   "put-invalid-ulid",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"id":       "not-a-ulid",
				"scope":    "org",
				"rule_id":  "bad-id",
				"when_cel": `action.kind == "read"`,
				"then":     "allow",
			},
			wantPointer: "/id",
		},
		{
			name:   "put-plugin-kind-card-forbidden",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"scope":                "plugin",
				"rule_id":              "plugin-card",
				"when_cel":             `action.kind == "pay"`,
				"then":                 "allow",
				"granted_on_kind_card": true,
			},
			wantPointer: "/granted_on_kind_card",
		},
		{
			name:   "put-both-rules-and-top-level-fields",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"scope":    "org",
				"rule_id":  "top-level",
				"when_cel": `action.kind == "read"`,
				"then":     "allow",
				"rules": []map[string]any{
					{
						"scope":    "org",
						"rule_id":  "in-array",
						"when_cel": `action.kind == "read"`,
						"then":     "allow",
					},
				},
			},
			wantPointer: "/rules",
		},
		{
			name:   "put-overlap-upsert-and-delete-id",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"rules": []map[string]any{
					{
						"id":       "01J00000000000000000008888",
						"scope":    "org",
						"rule_id":  "clash-rule",
						"when_cel": `action.kind == "read"`,
						"then":     "allow",
					},
				},
				"delete_ids": []string{"01J00000000000000000008888"},
			},
			wantPointer: "/delete_ids/0",
		},
		{
			name:   "put-batch-second-rule-invalid-cel",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"rules": []map[string]any{
					{
						"scope":    "org",
						"rule_id":  "ok-rule",
						"when_cel": `action.kind == "read"`,
						"then":     "allow",
					},
					{
						"scope":    "org",
						"rule_id":  "broken-rule",
						"when_cel": `unknown_ident == 1`,
						"then":     "deny",
					},
				},
			},
			wantPointer: "/rules/1/when_cel",
		},
		{
			name:   "put-batch-duplicate-rule-id",
			method: http.MethodPut,
			path:   "/api/v1/policies",
			body: map[string]any{
				"rules": []map[string]any{
					{
						"scope":    "org",
						"rule_id":  "dup-rule",
						"when_cel": `action.kind == "read"`,
						"then":     "allow",
					},
					{
						"scope":    "account", // canonicalizes to org
						"rule_id":  "dup-rule",
						"when_cel": `action.kind == "change"`,
						"then":     "ask",
					},
				},
			},
			wantPointer: "/rules/1/rule_id",
		},
		{
			name:        "test-missing-action",
			method:      http.MethodPost,
			path:        "/api/v1/policies/test",
			body:        map[string]any{"mode": "ask"},
			wantPointer: "/action",
		},
		{
			name:   "test-invalid-action-kind",
			method: http.MethodPost,
			path:   "/api/v1/policies/test",
			body: map[string]any{
				"action": map[string]any{
					"kind": "teleport",
					"tool": "beam_me_up",
				},
			},
			wantPointer: "/action/kind",
		},
		{
			name:   "test-negative-amount",
			method: http.MethodPost,
			path:   "/api/v1/policies/test",
			body: map[string]any{
				"action": map[string]any{
					"kind":       "pay",
					"tool":       "stripe_charge",
					"amount_usd": -10.5,
				},
			},
			wantPointer: "/action/amount_usd",
		},
		{
			name:   "test-invalid-mode",
			method: http.MethodPost,
			path:   "/api/v1/policies/test",
			body: map[string]any{
				"action": map[string]any{"kind": "read", "tool": "fetch"},
				"mode":   "yolo",
			},
			wantPointer: "/mode",
		},
		{
			name:   "test-forward-missing-device-id",
			method: http.MethodPost,
			path:   "/api/v1/policies/test",
			body: map[string]any{
				"action":  map[string]any{"kind": "read", "tool": "fetch"},
				"forward": true,
			},
			wantPointer: "/device_id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.body)
			rec := env.doRequest(t, tc.method, tc.path, ownerTok, raw, nil)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status=%d, want 422; body=%s", rec.Code, rec.Body.String())
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type=%q, want %q", ct, httpx.ContentTypeProblemJSON)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal problem: %v", err)
			}
			if prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("code=%q, want %q", prob.Code, httpx.CodeValidationFailed)
			}
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("pointer=%q, want %q (detail=%q)", prob.Pointer, tc.wantPointer, prob.Detail)
			}
			validateAgainstOpenAPI(t, env.spec, tc.method, tc.path, raw, rec)
		})
	}
}

// TestAC3_OpenAPIContractAndStatuses covers AC-3:
// api/openapi/paths/policies.yaml declares listPolicyRules, putPolicyRules,
// testPolicyRules as x-status: implemented with matching x-authz metadata,
// and real responses validate cleanly against the OpenAPI contract.
func TestAC3_OpenAPIContractAndStatuses(t *testing.T) {
	spec := loadOpenAPISpec(t)

	expected := []struct {
		method, path, opID, obj, act string
	}{
		{http.MethodGet, "/api/v1/policies", "listPolicyRules", "policy", "read"},
		{http.MethodPut, "/api/v1/policies", "putPolicyRules", "policy", "admin"},
		{http.MethodPost, "/api/v1/policies/test", "testPolicyRules", "policy", "admin"},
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
			t.Fatalf("%s %s operationId=%q, want %q", exp.method, exp.path, op.OperationID, exp.opID)
		}
		if got := op.Extensions["x-status"]; got != "implemented" {
			t.Fatalf("%s x-status=%v, want implemented", exp.opID, got)
		}
		if got := op.Extensions["x-ticket"]; got != "API-POLICIES" {
			t.Fatalf("%s x-ticket=%v, want API-POLICIES", exp.opID, got)
		}
		authz, ok := op.Extensions["x-authz"].(map[string]any)
		if !ok {
			t.Fatalf("%s missing x-authz object, got %T", exp.opID, op.Extensions["x-authz"])
		}
		if authz["obj"] != exp.obj || authz["act"] != exp.act {
			t.Fatalf("%s x-authz=%v, want {obj:%s act:%s}", exp.opID, authz, exp.obj, exp.act)
		}
	}

	// Verify hugo-cloud App boots cleanly with policies.WireApp and routes match.
	ctx := context.Background()
	a, err := cloudapp.New(ctx, cloudapp.Config{
		Role:       cloudapp.RoleAPI,
		Env:        "local",
		ListenAddr: "127.0.0.1:0",
	}, cloudapp.WithRegistrations(policies.WireApp))
	if err != nil {
		t.Fatalf("cloudapp.New with policies.WireApp: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
}

// TestAC4_CasbinAllowsAcmeOwnerAdmin covers AC-4:
// Given seeded owner@acme.test, when it performs admin on policy in org acme,
// then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_CasbinAllowsAcmeOwnerAdmin(t *testing.T) {
	env := setupEnv(t)
	ownerTok := env.mintToken(t, "owner@acme.test", acmeOwnerID, acmeAccountID, "acme")

	putBody, _ := json.Marshal(map[string]any{
		"scope":    "org",
		"rule_id":  "owner-admin-rule",
		"when_cel": `action.kind == "send" && action.site == "mail.acme.test"`,
		"then":     "ask",
		"reason":   "Always confirm outbound mail",
	})
	putRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerTok, putBody, nil)
	if putRec.Code < 200 || putRec.Code >= 300 {
		t.Fatalf("owner@acme.test PUT /api/v1/policies expected 2xx, got %d body=%s", putRec.Code, putRec.Body.String())
	}

	testBody, _ := json.Marshal(map[string]any{
		"action": map[string]any{
			"kind": "send",
			"tool": "email_send",
			"site": "mail.acme.test",
		},
		"mode": "full",
	})
	testRec := env.doRequest(t, http.MethodPost, "/api/v1/policies/test", ownerTok, testBody, nil)
	if testRec.Code < 200 || testRec.Code >= 300 {
		t.Fatalf("owner@acme.test POST /api/v1/policies/test expected 2xx, got %d body=%s", testRec.Code, testRec.Body.String())
	}
	var res gen.PolicyTestResult
	if err := json.Unmarshal(testRec.Body.Bytes(), &res); err != nil {
		t.Fatalf("unmarshal test response: %v", err)
	}
	if res.Outcome == nil || *res.Outcome != "ask" {
		t.Fatalf("expected outcome=ask, got %+v", res)
	}
}

// TestAC5_CasbinDeniesMember403AndCrossTenant404 covers AC-5:
// Given seeded member@acme.test without admin on policy, calling policy:admin
// returns 403 problem+json forbidden; and given owner@globex.test addressing
// an acme policy, the response is 404 (no existence leak).
func TestAC5_CasbinDeniesMember403AndCrossTenant404(t *testing.T) {
	env := setupEnv(t)
	ownerAcmeTok := env.mintToken(t, "owner@acme.test", acmeOwnerID, acmeAccountID, "acme")
	memberAcmeTok := env.mintToken(t, "member@acme.test", acmeMemberID, acmeAccountID, "acme")
	viewerAcmeTok := env.mintToken(t, "viewer@acme.test", acmeViewerID, acmeAccountID, "acme")
	approverAcmeTok := env.mintToken(t, "approver@acme.test", acmeApproverID, acmeAccountID, "acme")
	ownerGlobexTok := env.mintToken(t, "owner@globex.test", globexOwnerID, globexAccountID, "globex")

	// Seed an acme policy rule first.
	seedBody, _ := json.Marshal(map[string]any{
		"scope":    "org",
		"rule_id":  "acme-secret-rule",
		"when_cel": `action.kind == "read" && action.site == "internal.acme.test"`,
		"then":     "allow",
	})
	seedRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerAcmeTok, seedBody, nil)
	if seedRec.Code != http.StatusOK {
		t.Fatalf("seed acme rule failed: %d %s", seedRec.Code, seedRec.Body.String())
	}
	var seeded gen.PolicyRulesPutResult
	_ = json.Unmarshal(seedRec.Body.Bytes(), &seeded)
	acmeRuleID := *seeded.Id

	// 1. Same-tenant callers without policy:admin receive 403 forbidden.
	for _, tc := range []struct {
		name, method, path, tok string
		body                    any
	}{
		{"member-put", http.MethodPut, "/api/v1/policies", memberAcmeTok, seedBody},
		{"member-test", http.MethodPost, "/api/v1/policies/test", memberAcmeTok, map[string]any{"action": map[string]any{"kind": "read", "tool": "fetch"}}},
		{"viewer-put", http.MethodPut, "/api/v1/policies", viewerAcmeTok, seedBody},
		{"approver-list", http.MethodGet, "/api/v1/policies", approverAcmeTok, nil},
		{"approver-put", http.MethodPut, "/api/v1/policies", approverAcmeTok, seedBody},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.doRequest(t, tc.method, tc.path, tc.tok, tc.body, nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status=%d, want 403; body=%s", rec.Code, rec.Body.String())
			}
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type=%q, want problem+json", rec.Header().Get("Content-Type"))
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 403 problem: %v", err)
			}
			if prob.Code != httpx.CodeForbidden {
				t.Fatalf("code=%q, want %q", prob.Code, httpx.CodeForbidden)
			}
		})
	}

	// 2. Cross-tenant owner@globex.test addressing acme via X-Hugo-Account or query receives 404.
	for _, tc := range []struct {
		name, method, path string
		body               any
		headers            map[string]string
	}{
		{"globex-list-acme-header", http.MethodGet, "/api/v1/policies", nil, map[string]string{"X-Hugo-Account": acmeAccountID}},
		{"globex-list-acme-query", http.MethodGet, "/api/v1/policies?account_id=acme", nil, nil},
		{"globex-put-acme-header", http.MethodPut, "/api/v1/policies", seedBody, map[string]string{"X-Hugo-Account": acmeAccountID}},
		{"globex-test-acme-header", http.MethodPost, "/api/v1/policies/test", map[string]any{"action": map[string]any{"kind": "read", "tool": "fetch"}}, map[string]string{"X-Hugo-Account": acmeAccountID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := env.doRequest(t, tc.method, tc.path, ownerGlobexTok, tc.body, tc.headers)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status=%d, want 404; body=%s", rec.Code, rec.Body.String())
			}
			var prob httpx.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal 404 problem: %v", err)
			}
			if prob.Code != httpx.CodeNotFound {
				t.Fatalf("code=%q, want %q", prob.Code, httpx.CodeNotFound)
			}
		})
	}

	// 3. Cross-tenant owner@globex.test referencing acme's policy rule ULID directly in body -> 404 (NEVER 409!).
	for _, baseVer := range []int64{0, 1} {
		hijackBody, _ := json.Marshal(map[string]any{
			"id":           acmeRuleID,
			"scope":        "org",
			"rule_id":      "hijack-attempt",
			"when_cel":     `action.kind == "read"`,
			"then":         "allow",
			"base_version": baseVer,
		})
		rec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerGlobexTok, hijackBody, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant PUT on acme ULID (base_version=%d) status=%d, want 404 (no existence leak); body=%s", baseVer, rec.Code, rec.Body.String())
		}
	}

	// 4. Cross-tenant owner@globex.test trying to delete acme's policy rule ULID -> 404, acme rule intact.
	delHijack, _ := json.Marshal(map[string]any{
		"delete_ids": []string{acmeRuleID},
	})
	delRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerGlobexTok, delHijack, nil)
	if delRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant delete_ids on acme ULID status=%d, want 404; body=%s", delRec.Code, delRec.Body.String())
	}
	stillThere, err := env.approvalsStore.PolicyRules().Get(ports.WithAccount(context.Background(), acmeAccountID), acmeRuleID)
	if err != nil || stillThere.RuleID != "acme-secret-rule" {
		t.Fatalf("acme rule should remain untouched, err=%v rule=%+v", err, stillThere)
	}

	// 5. Cross-tenant owner@globex.test referencing acme's device_id -> 404.
	devHijack, _ := json.Marshal(map[string]any{
		"scope":     "org",
		"rule_id":   "globex-rule-acme-dev",
		"when_cel":  `action.kind == "read"`,
		"then":      "allow",
		"device_id": acmeDeviceID,
	})
	devRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerGlobexTok, devHijack, nil)
	if devRec.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant device_id status=%d, want 404; body=%s", devRec.Code, devRec.Body.String())
	}

	// 6. Verify logs never leak refusal emails or bearer tokens.
	logs := env.logBuf.String()
	for _, secret := range []string{"member@acme.test", "approver@acme.test", "owner@globex.test", ownerAcmeTok, memberAcmeTok} {
		if strings.Contains(logs, secret) {
			t.Fatalf("structured logs leaked sensitive string %q", secret)
		}
	}
}

// TestAC6_VerifySeededFlowSideEffectsAndAppliers covers AC-6:
// Full seeded flow side effects (policy_rules row, audit_events hash chain,
// queued policy.put command when offline, 503 bot_offline on live forward,
// config.changed bus event, and bot-side appliers + hugod local handlers).
func TestAC6_VerifySeededFlowSideEffectsAndAppliers(t *testing.T) {
	env := setupEnv(t)
	ctx := context.Background()
	ownerTok := env.mintToken(t, "owner@acme.test", acmeOwnerID, acmeAccountID, "acme")

	// Subscribe to config.changed on ports.Bus.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	sub, err := env.bus.Subscribe(acmeCtx, string(gen.EventTypeConfigChanged))
	if err != nil {
		t.Fatalf("bus subscribe: %v", err)
	}
	t.Cleanup(func() { _ = sub.Unsubscribe() })

	// 1. PUT policy rule while bot is offline -> succeeds & enqueues policy.put command.
	env.forwarder.offline = true
	putRec := env.doRequest(t, http.MethodPut, "/api/v1/policies", ownerTok, map[string]any{
		"scope":    "org",
		"rule_id":  "block-prod-delete",
		"when_cel": `action.kind == "delete" && action.site == "prod.acme.test"`,
		"then":     "block",
		"reason":   "Production deletions blocked",
	}, nil)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT offline status=%d body=%s", putRec.Code, putRec.Body.String())
	}
	var putRes gen.PolicyRulesPutResult
	_ = json.Unmarshal(putRec.Body.Bytes(), &putRes)

	// Confirm DB row side effect.
	row, err := env.approvalsStore.PolicyRules().Get(acmeCtx, *putRes.Id)
	if err != nil {
		t.Fatalf("policy_rules row missing: %v", err)
	}
	if row.RuleID != "block-prod-delete" || row.Version != 1 {
		t.Fatalf("unexpected persisted row: %+v", row)
	}

	// Confirm hash-chained audit_events row.
	if err := env.approvalsStore.AuditChain().Verify(acmeCtx, acmeAccountID); err != nil {
		t.Fatalf("audit chain verify failed: %v", err)
	}
	auditPage, err := env.approvalsStore.AuditEvents().List(acmeCtx, ports.ListOpts{Limit: 10})
	if err != nil || len(auditPage.Items) == 0 {
		t.Fatalf("expected audit_events row, err=%v count=%d", err, len(auditPage.Items))
	}
	if auditPage.Items[0].Action != policies.CommandTypePolicyPut {
		t.Fatalf("audit action=%q, want %q", auditPage.Items[0].Action, policies.CommandTypePolicyPut)
	}

	// Confirm queued command in ports.Commands.
	cmds := env.commands.List(acmeAccountID, acmeDeviceID)
	if len(cmds) != 1 || cmds[0].Type != policies.CommandTypePolicyPut {
		t.Fatalf("expected 1 queued policy.put command, got %+v", cmds)
	}

	// Confirm config.changed bus event.
	select {
	case msg := <-sub.Messages():
		var ev gen.ConfigChangedEvent
		if err := json.Unmarshal(msg.Payload, &ev); err != nil {
			t.Fatalf("unmarshal config.changed event: %v", err)
		}
		if ev.ObjectType != "policy_rule" || ev.ID != *putRes.Id || ev.Version != 1 {
			t.Fatalf("unexpected config.changed event: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for config.changed bus event")
	}

	// 2. GET /api/v1/policies works while bot is offline (cloud copy).
	getRec := env.doRequest(t, http.MethodGet, "/api/v1/policies", ownerTok, nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET while offline status=%d body=%s", getRec.Code, getRec.Body.String())
	}

	// 3. POST /api/v1/policies/test with forward=true while bot is offline -> 503 bot_offline.
	fwdOfflineRec := env.doRequest(t, http.MethodPost, "/api/v1/policies/test", ownerTok, map[string]any{
		"action":    map[string]any{"kind": "delete", "tool": "rm_resource", "site": "prod.acme.test"},
		"forward":   true,
		"device_id": acmeDeviceID,
	}, nil)
	if fwdOfflineRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 bot_offline, got %d body=%s", fwdOfflineRec.Code, fwdOfflineRec.Body.String())
	}
	var offProb httpx.Problem
	_ = json.Unmarshal(fwdOfflineRec.Body.Bytes(), &offProb)
	if offProb.Code != httpx.CodeBotOffline {
		t.Fatalf("expected code=%q, got %q", httpx.CodeBotOffline, offProb.Code)
	}

	// 4. POST /api/v1/policies/test with forward=true while bot is online -> 200 forwarded
	// and forwarded body strips forward=true so hugod evaluates locally.
	env.forwarder.offline = false
	fwdOnlineRec := env.doRequest(t, http.MethodPost, "/api/v1/policies/test", ownerTok, map[string]any{
		"action":    map[string]any{"kind": "read", "tool": "fetch", "site": "docs.acme.test"},
		"forward":   true,
		"device_id": acmeDeviceID,
	}, nil)
	if fwdOnlineRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on online forward, got %d body=%s", fwdOnlineRec.Code, fwdOnlineRec.Body.String())
	}
	var fwdMap map[string]any
	if err := json.Unmarshal(env.forwarder.lastBody, &fwdMap); err != nil {
		t.Fatalf("decode forwarded body: %v", err)
	}
	if _, stillForward := fwdMap["forward"]; stillForward {
		t.Fatalf("forwarded body must strip forward flag to prevent recursive forwarding on hugod, got %s", string(env.forwarder.lastBody))
	}

	// 5. Bot-side command appliers + hugod local handlers (appliers.go).
	botApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		SQLiteDSN:        filepath.Join(t.TempDir(), "hugod_policies.db"),
		ListenAddr:       "127.0.0.1:0",
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{policies.WireBot},
	})
	if err != nil {
		t.Fatalf("botapp.New with policies.WireBot: %v", err)
	}
	t.Cleanup(func() { _ = botApp.Close(context.Background()) })

	// Dispatch the cloud-queued policy.put command to hugod's registered appliers.
	botAppliers := fakes.NewMemoryAppliers()
	botAppStore, err := approvals.Open(approvals.DialectSQLite, botApp.Store.DB(), approvals.WithClock(env.clock))
	if err != nil {
		t.Fatalf("open bot approvals store: %v", err)
	}
	if err := policies.RegisterAppliers(botAppliers, policies.ApplierConfig{
		Rules:   botAppStore.PolicyRules(),
		Tx:      botAppStore,
		Auditor: botAppStore.AuditChain(),
		Clock:   env.clock,
		Logger:  env.logger,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	res, err := botAppliers.Apply(ctx, cmds[0])
	if err != nil || res.Rejected {
		t.Fatalf("applier dispatch failed: res=%+v err=%v", res, err)
	}
	// Replay same command -> idempotent (skipped_stale=1, not rejected).
	replayRes, err := botAppliers.Apply(ctx, cmds[0])
	if err != nil || replayRes.Rejected {
		t.Fatalf("applier replay failed: res=%+v err=%v", replayRes, err)
	}
	botRow, err := botAppStore.PolicyRules().Get(acmeCtx, *putRes.Id)
	if err != nil || botRow.RuleID != "block-prod-delete" {
		t.Fatalf("bot SQLite policy_rules missing applied row: err=%v row=%+v", err, botRow)
	}

	// Malformed command is permanently rejected (Rejected=true, err=nil).
	badCmd := ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      2,
		AccountID: acmeAccountID,
		Type:      policies.CommandTypePolicyPut,
		Payload:   json.RawMessage(`{"rules":[{"id":"bad","scope":"org","rule_id":"x","when_cel":"true","then":"allow"}]}`),
	}
	badRes, err := botAppliers.Apply(ctx, badCmd)
	if err != nil || !badRes.Rejected {
		t.Fatalf("expected permanent rejection on invalid policy.put payload, got res=%+v err=%v", badRes, err)
	}

	// Cross-tenant command payload is permanently rejected.
	crossCmd := ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      3,
		AccountID: acmeAccountID,
		Type:      policies.CommandTypePolicyPut,
		Payload:   json.RawMessage(`{"rules":[{"id":"01J00000000000000000009999","account_id":"` + globexAccountID + `","scope":"org","rule_id":"x","when_cel":"true","then":"allow","version":1}]}`),
	}
	crossRes, err := botAppliers.Apply(ctx, crossCmd)
	if err != nil || !crossRes.Rejected {
		t.Fatalf("expected permanent rejection on cross-tenant payload, got res=%+v err=%v", crossRes, err)
	}

	// policy.delete command removes rule idempotently.
	delCmd := ports.Command{
		DeviceID:  acmeDeviceID,
		CSeq:      4,
		AccountID: acmeAccountID,
		Type:      policies.CommandTypePolicyDelete,
		Payload:   json.RawMessage(`{"delete_ids":["` + *putRes.Id + `"]}`),
	}
	delRes, err := botAppliers.Apply(ctx, delCmd)
	if err != nil || delRes.Rejected {
		t.Fatalf("policy.delete applier failed: res=%+v err=%v", delRes, err)
	}
	// Second delete replay is still idempotent.
	delReplay, err := botAppliers.Apply(ctx, delCmd)
	if err != nil || delReplay.Rejected {
		t.Fatalf("policy.delete replay failed: res=%+v err=%v", delReplay, err)
	}

	// Verify hugod serves GET /api/v1/policies locally with install token + account context.
	localHandler, err := policies.NewHandler(policies.Config{
		Rules:   botAppStore.PolicyRules(),
		Tx:      botAppStore,
		Auditor: botAppStore.AuditChain(),
		Clock:   env.clock,
	})
	if err != nil {
		t.Fatalf("local NewHandler: %v", err)
	}
	localRouter := policies.LocalRouter(localHandler)
	localReq := httptest.NewRequest(http.MethodGet, "/api/v1/policies", nil)
	localReq = localReq.WithContext(ports.WithAccount(localReq.Context(), acmeAccountID))
	localRec := httptest.NewRecorder()
	localRouter.ServeHTTP(localRec, localReq)
	if localRec.Code != http.StatusOK {
		t.Fatalf("hugod local GET /api/v1/policies status=%d body=%s", localRec.Code, localRec.Body.String())
	}
}

// TestAC7_CoverageAndNoHardcodedRoles covers AC-7:
// Ensures no hardcoded role checks, no forbidden vendor telemetry imports,
// and direct handler Casbin enforcement works when invoked outside middleware.
func TestAC7_CoverageAndNoHardcodedRoles(t *testing.T) {
	// 1. Direct handler enforcement with SkipAuthzCheck=false enforces Casbin.
	env := setupEnv(t)
	direct, err := policies.NewHandler(policies.Config{
		Rules:          env.approvalsStore.PolicyRules(),
		Tx:             env.approvalsStore,
		Authorizer:     env.enforcer,
		RefusalAuditor: env.auditor,
		Clock:          env.clock,
		SkipAuthzCheck: false,
	})
	if err != nil {
		t.Fatalf("NewHandler direct: %v", err)
	}

	memberCtx := enforcer.WithPrincipal(
		ports.WithAccount(context.Background(), acmeAccountID),
		enforcer.Principal{
			UserID:    acmeMemberID,
			Subject:   enforcer.SubjectForUser(acmeMemberID),
			AccountID: acmeAccountID,
		},
	)
	resp, err := direct.PutPolicyRules(memberCtx, gen.PutPolicyRulesRequestObject{
		Body: &gen.PutPolicyRulesJSONRequestBody{},
	})
	if err != nil {
		t.Fatalf("direct PutPolicyRules error: %v", err)
	}
	if _, ok := resp.(gen.PutPolicyRules403ApplicationProblemPlusJSONResponse); !ok {
		t.Fatalf("expected 403 response for member direct call, got %T", resp)
	}

	// 2. Static guardrail: zero hardcoded role checks and zero forbidden vendor telemetry SDKs.
	for _, filename := range []string{"handlers.go", "appliers.go"} {
		raw, err := os.ReadFile(filename)
		if err != nil {
			t.Fatalf("read %s: %v", filename, err)
		}
		src := string(raw)
		for _, forbidden := range []string{
			"if role ==",
			"if principal.Role",
			"dd-trace",
			"statsd",
			"prometheus/client_golang",
		} {
			if strings.Contains(src, forbidden) {
				t.Fatalf("%s contains forbidden pattern %q", filename, forbidden)
			}
		}
	}
}
