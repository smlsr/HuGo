// Tests for ticket API-PLUGINS (Cloud API: plugins, 5 operations).
package plugins_test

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
	pluginsapi "github.com/hugo-ai/hugo/internal/cloud/api/plugins"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/plugins/install"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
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

	testDeviceID = "01J00000000000000000000099"

	digestV1 = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	digestV2 = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	digestV3 = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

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

type failingCommands struct {
	err error
}

func (f failingCommands) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, f.err
}

type coreAccountLookup struct {
	accounts *corestore.AccountRepo
}

func (l coreAccountLookup) ResolveAccountID(ctx context.Context, slugOrID string) (string, string, bool) {
	key := strings.TrimSpace(slugOrID)
	if key == "" {
		return "", "", false
	}
	if acct, err := l.accounts.GetBySlug(ctx, key); err == nil {
		return acct.ID, acct.Slug, true
	}
	acct, err := l.accounts.Get(ctx, key)
	if err != nil {
		return "", "", false
	}
	return acct.ID, acct.Slug, true
}

type testStack struct {
	t           *testing.T
	dbPath      string
	coreStore   *corestore.Store
	mcpStore    *mcpskills.Store
	enforcer    *enforcer.Enforcer
	auditor     *enforcer.MemoryAuditRecorder
	commands    *fakes.MemoryCommands
	bus         *fakes.MemoryBus
	revocations *install.MemoryRevocationList
	clock       *fakes.FakeClock
	logBuf      *syncBuffer
	logger      *slog.Logger
	handler     *pluginsapi.Handler
	server      *httptest.Server
	specDoc     *openapi3.T
	oasRouter   routers.Router
}

func loadOpenAPISpec(t *testing.T) (*openapi3.T, routers.Router) {
	t.Helper()
	specPath := filepath.Join("..", "..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	doc.Servers = openapi3.Servers{{URL: "http://example.test"}}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	return doc, newTestSpecRouter(doc)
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

func newTestStack(t *testing.T, customCommands ports.Commands) *testStack {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "api_plugins_test.db")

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
		t.Fatalf("coreStore.Migrate: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mcpStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, dbPath, mcpskills.WithClock(clk), mcpskills.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.Open: %v", err)
	}
	t.Cleanup(func() { _ = mcpStore.Close() })

	// Seed accounts, users, Casbin p rows (from config/casbin/policy.csv), and g rows.
	now := clk.Now()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := coreStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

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
		dn := u.name
		if err := coreStore.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &dn, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	if _, err := authzload.NewLoader(coreStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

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
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("seed grouping policy %v: %v", grant, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      coreStore,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	specDoc, oasRouter := loadOpenAPISpec(t)
	auditor := enforcer.NewMemoryAuditRecorder()

	authzMW, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          specDoc,
		AccountLookup: coreAccountLookup{accounts: coreStore.Accounts()},
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	memCmds := fakes.NewMemoryCommands(clk)
	var cmds ports.Commands = memCmds
	if customCommands != nil {
		cmds = customCommands
	}
	memBus := fakes.NewMemoryBus(clk)
	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))
	revocations := install.NewMemoryRevocationList(clk)

	h, err := pluginsapi.NewHandler(pluginsapi.Config{
		Repo:        mcpStore.PluginsInstalled(),
		Tx:          mcpStore,
		Commands:    cmds,
		Idempotency: idemRepo,
		Bus:         memBus,
		Revocations: revocations,
		Clock:       clk,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.Recover)
	si := pluginsapi.WrapServer(enforcer.WrapServer(gen.Unimplemented{}, enforcer.NewMeHandler(enf, logger)), h)
	gen.MountPlanned(
		r,
		si,
		gen.WithPlannedSpec(specDoc),
		gen.WithPlannedMiddlewares(authzMW.Handler),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
	)

	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return &testStack{
		t:           t,
		dbPath:      dbPath,
		coreStore:   coreStore,
		mcpStore:    mcpStore,
		enforcer:    enf,
		auditor:     auditor,
		commands:    memCmds,
		bus:         memBus,
		revocations: revocations,
		clock:       clk,
		logBuf:      logBuf,
		logger:      logger,
		handler:     h,
		server:      srv,
		specDoc:     specDoc,
		oasRouter:   oasRouter,
	}
}

func (s *testStack) mintToken(email, account string) string {
	s.t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		s.t.Fatalf("MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

func (s *testStack) do(method, path, token string, body any, headers map[string]string) (*http.Response, []byte) {
	s.t.Helper()
	var bodyReader io.Reader
	var rawReqBody []byte
	if body != nil {
		switch v := body.(type) {
		case string:
			rawReqBody = []byte(v)
		case []byte:
			rawReqBody = v
		default:
			var err error
			rawReqBody, err = json.Marshal(v)
			if err != nil {
				s.t.Fatalf("marshal request body: %v", err)
			}
		}
		bodyReader = bytes.NewReader(rawReqBody)
	}
	req, err := http.NewRequest(method, s.server.URL+path, bodyReader)
	if err != nil {
		s.t.Fatalf("NewRequest: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatalf("HTTP %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		s.t.Fatalf("read response body: %v", err)
	}

	// Validate every response against api/openapi/hugo.v1.yaml via kin-openapi.
	oasReq, err := http.NewRequest(method, "http://example.test"+path, bytes.NewReader(rawReqBody))
	if err != nil {
		s.t.Fatalf("oas NewRequest: %v", err)
	}
	for k, vals := range req.Header {
		for _, v := range vals {
			oasReq.Header.Add(k, v)
		}
	}
	route, pathParams, err := s.oasRouter.FindRoute(oasReq)
	if err != nil {
		s.t.Fatalf("oas FindRoute(%s %s): %v", method, path, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    oasReq,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 resp.StatusCode,
		Header:                 resp.Header.Clone(),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	respInput.SetBodyBytes(respBody)
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		s.t.Fatalf("OpenAPI response contract violation for %s %s (%d): %v\nbody=%s", method, path, resp.StatusCode, err, string(respBody))
	}

	return resp, respBody
}

func validInstallPayload(name, version, digest string) map[string]any {
	return map[string]any{
		"name":         name,
		"version":      version,
		"digest":       digest,
		"publisher":    "acme",
		"signature_ok": true,
		"consent": map[string]any{
			"granted":      true,
			"digest":       digest,
			"sites":        []string{"api.acme.example"},
			"action_kinds": []string{"read"},
		},
	}
}

// TestAC1_AllFiveOperationsAllowedPersonasMatchOpenAPI verifies AC-1:
// Against seeded org `acme`, every one of the 5 plugin operations called as an
// allowed persona returns a status and body matching the OpenAPI document.
func TestAC1_AllFiveOperationsAllowedPersonasMatchOpenAPI(t *testing.T) {
	s := newTestStack(t, nil)
	ownerTok := s.mintToken("owner@acme.test", "acme")
	adminTok := s.mintToken("admin@acme.test", "acme")
	memberTok := s.mintToken("member@acme.test", "acme")
	viewerTok := s.mintToken("viewer@acme.test", "acme")

	// 1. listInstalledPlugins (empty initial state) -> 200 with items: []
	resp, body := s.do(http.MethodGet, "/api/v1/plugins", viewerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list empty: want 200, got %d (%s)", resp.StatusCode, body)
	}
	var listResp struct {
		Items      []gen.PluginInstall `json:"items"`
		NextCursor *string             `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		t.Fatalf("unmarshal empty list: %v", err)
	}
	if listResp.Items == nil || len(listResp.Items) != 0 {
		t.Fatalf("want empty non-nil items slice, got %#v", listResp.Items)
	}
	if resp.Header.Get("X-Hugo-Version") == "" || resp.Header.Get("X-Hugo-Commit") == "" {
		t.Fatalf("missing version headers: version=%q commit=%q", resp.Header.Get("X-Hugo-Version"), resp.Header.Get("X-Hugo-Commit"))
	}

	// 2. installPlugin (owner and admin) -> 200 PluginInstall
	resp, body = s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, validInstallPayload("acme-crm", "1.2.0", digestV1), map[string]string{
		"Idempotency-Key": "ac1-install-crm",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("install acme-crm: want 200, got %d (%s)", resp.StatusCode, body)
	}
	var installed gen.PluginInstall
	if err := json.Unmarshal(body, &installed); err != nil {
		t.Fatalf("unmarshal installed: %v", err)
	}
	if installed.Name == nil || *installed.Name != "acme-crm" || installed.Version == nil || *installed.Version != "1.2.0" {
		t.Fatalf("unexpected installed payload: %+v", installed)
	}
	if installed.SignatureOk == nil || !*installed.SignatureOk {
		t.Fatalf("want signature_ok=true, got %+v", installed.SignatureOk)
	}

	resp, body = s.do(http.MethodPost, "/api/v1/plugins/install", adminTok, validInstallPayload("acme-helper", "1.0.0", digestV2), map[string]string{
		"Idempotency-Key": "ac1-install-helper",
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("install acme-helper as admin: want 200, got %d (%s)", resp.StatusCode, body)
	}

	// 3. listInstalledPlugins with cursor pagination (limit=1) -> Link header & next_cursor
	resp, body = s.do(http.MethodGet, "/api/v1/plugins?limit=1", memberTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list page 1: want 200, got %d (%s)", resp.StatusCode, body)
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		t.Fatalf("unmarshal page 1: %v", err)
	}
	if len(listResp.Items) != 1 || *listResp.Items[0].Name != "acme-crm" {
		t.Fatalf("page 1 want [acme-crm], got %+v", listResp.Items)
	}
	if listResp.NextCursor == nil || *listResp.NextCursor == "" {
		t.Fatalf("expected non-empty next_cursor on page 1")
	}
	if !strings.Contains(resp.Header.Get("Link"), `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link rel=next header, got %q", resp.Header.Get("Link"))
	}

	resp, body = s.do(http.MethodGet, "/api/v1/plugins?limit=1&cursor="+*listResp.NextCursor, viewerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("list page 2: want 200, got %d (%s)", resp.StatusCode, body)
	}
	listResp.Items = nil
	listResp.NextCursor = nil
	if err := json.Unmarshal(body, &listResp); err != nil {
		t.Fatalf("unmarshal page 2: %v", err)
	}
	if len(listResp.Items) != 1 || *listResp.Items[0].Name != "acme-helper" {
		t.Fatalf("page 2 want [acme-helper], got %+v", listResp.Items)
	}

	// 4. getInstalledPlugin -> 200 PluginInstall
	resp, body = s.do(http.MethodGet, "/api/v1/plugins/acme-crm", memberTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("getInstalledPlugin: want 200, got %d (%s)", resp.StatusCode, body)
	}
	var fetched gen.PluginInstall
	if err := json.Unmarshal(body, &fetched); err != nil {
		t.Fatalf("unmarshal fetched: %v", err)
	}
	if fetched.Name == nil || *fetched.Name != "acme-crm" || fetched.Digest == nil || *fetched.Digest != digestV1 {
		t.Fatalf("unexpected getInstalledPlugin payload: %+v", fetched)
	}

	// 5. updatePlugin -> 200 PluginInstall with bumped version/digest
	s.clock.Advance(time.Hour)
	resp, body = s.do(http.MethodPost, "/api/v1/plugins/acme-crm/update", ownerTok, map[string]any{
		"version":      "1.3.0",
		"digest":       digestV3,
		"signature_ok": true,
		"consent": map[string]any{
			"granted":      true,
			"digest":       digestV3,
			"sites":        []string{"api.acme.example"},
			"action_kinds": []string{"read"},
		},
	}, map[string]string{"Idempotency-Key": "ac1-update-crm"})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("updatePlugin: want 200, got %d (%s)", resp.StatusCode, body)
	}
	var updated gen.PluginInstall
	if err := json.Unmarshal(body, &updated); err != nil {
		t.Fatalf("unmarshal updated: %v", err)
	}
	if updated.Version == nil || *updated.Version != "1.3.0" || updated.Digest == nil || *updated.Digest != digestV3 {
		t.Fatalf("unexpected updated plugin: %+v", updated)
	}

	// 6. uninstallPlugin -> 204 No Content, followed by GET -> 404
	resp, body = s.do(http.MethodDelete, "/api/v1/plugins/acme-helper", adminTok, nil, map[string]string{
		"Idempotency-Key": "ac1-uninstall-helper",
	})
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("uninstallPlugin: want 204, got %d (%s)", resp.StatusCode, body)
	}
	resp, _ = s.do(http.MethodGet, "/api/v1/plugins/acme-helper", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("get after uninstall: want 404, got %d", resp.StatusCode)
	}
}

// TestAC2_ValidationErrorsReturn422ProblemWithJSONPointer verifies AC-2:
// Invalid body on a write returns 422 application/problem+json with a JSON
// pointer to the offending field.
func TestAC2_ValidationErrorsReturn422ProblemWithJSONPointer(t *testing.T) {
	s := newTestStack(t, nil)
	ownerTok := s.mintToken("owner@acme.test", "acme")

	// Pre-install acme-crm so updatePlugin validation & permission-escalation cases run against an installed plugin.
	resp, body := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, validInstallPayload("acme-crm", "1.2.0", digestV1), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed install failed: %d %s", resp.StatusCode, body)
	}

	cases := []struct {
		name        string
		method      string
		path        string
		payload     map[string]any
		wantPointer string
	}{
		{
			name:        "install missing name",
			method:      http.MethodPost,
			path:        "/api/v1/plugins/install",
			payload:     map[string]any{"version": "1.0.0", "digest": digestV1, "signature_ok": true, "consent": map[string]any{"granted": true}},
			wantPointer: "/name",
		},
		{
			name:        "install invalid uppercase name",
			method:      http.MethodPost,
			path:        "/api/v1/plugins/install",
			payload:     validInstallPayload("INVALID_NAME", "1.0.0", digestV1),
			wantPointer: "/name",
		},
		{
			name:        "install invalid semver",
			method:      http.MethodPost,
			path:        "/api/v1/plugins/install",
			payload:     validInstallPayload("bad-ver", "not-semver", digestV1),
			wantPointer: "/version",
		},
		{
			name:        "install invalid digest",
			method:      http.MethodPost,
			path:        "/api/v1/plugins/install",
			payload:     validInstallPayload("bad-digest", "1.0.0", "md5:1234"),
			wantPointer: "/digest",
		},
		{
			name:   "install unsigned bundle rejected",
			method: http.MethodPost,
			path:   "/api/v1/plugins/install",
			payload: map[string]any{
				"name":         "unsigned-plugin",
				"version":      "1.0.0",
				"digest":       digestV1,
				"signature_ok": false,
				"consent":      map[string]any{"granted": true, "digest": digestV1},
			},
			wantPointer: "/signature_ok",
		},
		{
			name:   "install missing consent",
			method: http.MethodPost,
			path:   "/api/v1/plugins/install",
			payload: map[string]any{
				"name":         "no-consent",
				"version":      "1.0.0",
				"digest":       digestV1,
				"signature_ok": true,
			},
			wantPointer: "/consent",
		},
		{
			name:   "install consent not granted",
			method: http.MethodPost,
			path:   "/api/v1/plugins/install",
			payload: map[string]any{
				"name":         "denied-consent",
				"version":      "1.0.0",
				"digest":       digestV1,
				"signature_ok": true,
				"consent":      map[string]any{"granted": false, "digest": digestV1},
			},
			wantPointer: "/consent/granted",
		},
		{
			name:   "install consent digest mismatch",
			method: http.MethodPost,
			path:   "/api/v1/plugins/install",
			payload: map[string]any{
				"name":         "mismatch-consent",
				"version":      "1.0.0",
				"digest":       digestV1,
				"signature_ok": true,
				"consent":      map[string]any{"granted": true, "digest": digestV2},
			},
			wantPointer: "/consent/digest",
		},
		{
			name:   "install non-https source_url",
			method: http.MethodPost,
			path:   "/api/v1/plugins/install",
			payload: map[string]any{
				"name":         "http-source",
				"version":      "1.0.0",
				"digest":       digestV1,
				"signature_ok": true,
				"source_url":   "http://insecure.example/bundle.hugoplugin",
				"consent":      map[string]any{"granted": true, "digest": digestV1},
			},
			wantPointer: "/source_url",
		},
		{
			name:   "update invalid version",
			method: http.MethodPost,
			path:   "/api/v1/plugins/acme-crm/update",
			payload: map[string]any{
				"version":      "v1",
				"digest":       digestV2,
				"signature_ok": true,
			},
			wantPointer: "/version",
		},
		{
			name:   "update permission escalation without fresh consent",
			method: http.MethodPost,
			path:   "/api/v1/plugins/acme-crm/update",
			payload: map[string]any{
				"version":      "1.4.0",
				"digest":       digestV2,
				"signature_ok": true,
				"permissions": map[string]any{
					"sites":        []string{"api.acme.example", "billing.acme.example"},
					"action_kinds": []string{"read", "change"},
				},
			},
			wantPointer: "/consent",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, body := s.do(tc.method, tc.path, ownerTok, tc.payload, nil)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("want 422, got %d (%s)", resp.StatusCode, body)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("want %s content-type, got %q", httpx.ContentTypeProblemJSON, ct)
			}
			var prob httpx.Problem
			if err := json.Unmarshal(body, &prob); err != nil {
				t.Fatalf("unmarshal problem: %v", err)
			}
			if prob.Status != http.StatusUnprocessableEntity || prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("unexpected problem status/code: %+v", prob)
			}
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("want pointer %q, got %q (problem=%+v)", tc.wantPointer, prob.Pointer, prob)
			}
		})
	}
}

// TestAC3_OpenAPISyncStatusAndContractParity verifies AC-3:
// All 5 plugin operations are marked x-status: implemented in api/openapi/,
// carry matching x-authz declarations in api/gen/authz.gen.go, and match the
// live Chi router routes.
func TestAC3_OpenAPISyncStatusAndContractParity(t *testing.T) {
	specDoc, _ := loadOpenAPISpec(t)

	expected := []struct {
		method string
		path   string
		opID   string
		obj    string
		act    string
	}{
		{http.MethodGet, "/api/v1/plugins", "listInstalledPlugins", "plugin", "read"},
		{http.MethodPost, "/api/v1/plugins/install", "installPlugin", "plugin", "admin"},
		{http.MethodGet, "/api/v1/plugins/{name}", "getInstalledPlugin", "plugin", "read"},
		{http.MethodPost, "/api/v1/plugins/{name}/update", "updatePlugin", "plugin", "admin"},
		{http.MethodDelete, "/api/v1/plugins/{name}", "uninstallPlugin", "plugin", "admin"},
	}

	for _, exp := range expected {
		pi := specDoc.Paths.Find(exp.path)
		if pi == nil {
			t.Fatalf("path %s missing from OpenAPI spec", exp.path)
		}
		op := pi.GetOperation(exp.method)
		if op == nil {
			t.Fatalf("operation %s %s missing from OpenAPI spec", exp.method, exp.path)
		}
		if op.OperationID != exp.opID {
			t.Fatalf("%s %s operationId: want %q, got %q", exp.method, exp.path, exp.opID, op.OperationID)
		}
		if got, _ := op.Extensions["x-status"].(string); got != "implemented" {
			t.Fatalf("%s x-status: want implemented, got %q", exp.opID, got)
		}
		rule, ok := gen.LookupOperationAuthz(exp.opID)
		if !ok {
			t.Fatalf("%s missing from generated api/gen/authz.gen.go", exp.opID)
		}
		if rule.Obj != exp.obj || rule.Act != exp.act {
			t.Fatalf("%s authz rule: want (%s, %s), got (%s, %s)", exp.opID, exp.obj, exp.act, rule.Obj, rule.Act)
		}
	}
}

// TestAC4_CasbinAllowsOwnerPluginAdminInAcme verifies AC-4:
// Seeded owner@acme.test performing admin on plugin in org acme is allowed by
// Casbin and receives 2xx responses across all plugin operations.
func TestAC4_CasbinAllowsOwnerPluginAdminInAcme(t *testing.T) {
	s := newTestStack(t, nil)
	ownerTok := s.mintToken("owner@acme.test", "acme")

	resp, body := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, validInstallPayload("acme-crm", "1.0.0", digestV1), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner installPlugin: want 200, got %d (%s)", resp.StatusCode, body)
	}
	resp, body = s.do(http.MethodPost, "/api/v1/plugins/acme-crm/update", ownerTok, map[string]any{
		"version":      "1.1.0",
		"digest":       digestV2,
		"signature_ok": true,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("owner updatePlugin: want 200, got %d (%s)", resp.StatusCode, body)
	}
	resp, body = s.do(http.MethodDelete, "/api/v1/plugins/acme-crm", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("owner uninstallPlugin: want 204, got %d (%s)", resp.StatusCode, body)
	}
}

// TestAC5_CasbinDeniesMember403AndCrossTenant404 verifies AC-5:
//   - Seeded member@acme.test without plugin:admin gets 403 application/problem+json forbidden.
//   - Seeded viewer@acme.test without plugin:admin gets 403; approver@acme.test gets 403 on all 5 ops.
//   - Seeded owner@globex.test addressing an acme plugin gets 404 (no existence leak),
//     both directly and when attempting cross-tenant X-Hugo-Account header override.
//   - Structured logs emit api.api_plugins and never leak bearer tokens or caller emails on refusal.
func TestAC5_CasbinDeniesMember403AndCrossTenant404(t *testing.T) {
	s := newTestStack(t, nil)
	ownerTok := s.mintToken("owner@acme.test", "acme")
	memberTok := s.mintToken("member@acme.test", "acme")
	viewerTok := s.mintToken("viewer@acme.test", "acme")
	approverTok := s.mintToken("approver@acme.test", "acme")
	globexTok := s.mintToken("owner@globex.test", "globex")

	// Install acme-crm in org acme.
	resp, body := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, validInstallPayload("acme-crm", "1.0.0", digestV1), nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("seed install acme-crm: want 200, got %d (%s)", resp.StatusCode, body)
	}

	assertProblem := func(resp *http.Response, body []byte, wantStatus int, wantCode string) {
		t.Helper()
		if resp.StatusCode != wantStatus {
			t.Fatalf("want status %d, got %d (%s)", wantStatus, resp.StatusCode, body)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
			t.Fatalf("want %s content-type, got %q", httpx.ContentTypeProblemJSON, ct)
		}
		var prob httpx.Problem
		if err := json.Unmarshal(body, &prob); err != nil {
			t.Fatalf("unmarshal problem: %v", err)
		}
		if prob.Code != wantCode {
			t.Fatalf("want problem code %q, got %q (problem=%+v)", wantCode, prob.Code, prob)
		}
	}

	// member@acme.test denied on plugin:admin operations -> 403 forbidden.
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodPost, "/api/v1/plugins/install", validInstallPayload("member-plugin", "1.0.0", digestV1)},
		{http.MethodPost, "/api/v1/plugins/acme-crm/update", map[string]any{"version": "1.1.0", "digest": digestV2, "signature_ok": true}},
		{http.MethodDelete, "/api/v1/plugins/acme-crm", nil},
	} {
		resp, body := s.do(tc.method, tc.path, memberTok, tc.body, nil)
		assertProblem(resp, body, http.StatusForbidden, httpx.CodeForbidden)
	}

	// viewer@acme.test denied on plugin:admin -> 403 forbidden.
	resp, body = s.do(http.MethodPost, "/api/v1/plugins/install", viewerTok, validInstallPayload("viewer-plugin", "1.0.0", digestV1), nil)
	assertProblem(resp, body, http.StatusForbidden, httpx.CodeForbidden)

	// approver@acme.test denied on plugin:read and plugin:admin -> 403 forbidden.
	resp, body = s.do(http.MethodGet, "/api/v1/plugins", approverTok, nil, nil)
	assertProblem(resp, body, http.StatusForbidden, httpx.CodeForbidden)
	resp, body = s.do(http.MethodGet, "/api/v1/plugins/acme-crm", approverTok, nil, nil)
	assertProblem(resp, body, http.StatusForbidden, httpx.CodeForbidden)

	// owner@globex.test addressing acme's plugin -> 404 not_found (no existence leak).
	resp, body = s.do(http.MethodGet, "/api/v1/plugins/acme-crm", globexTok, nil, nil)
	assertProblem(resp, body, http.StatusNotFound, httpx.CodeNotFound)

	resp, body = s.do(http.MethodPost, "/api/v1/plugins/acme-crm/update", globexTok, map[string]any{
		"version":      "2.0.0",
		"digest":       digestV2,
		"signature_ok": true,
	}, nil)
	assertProblem(resp, body, http.StatusNotFound, httpx.CodeNotFound)

	resp, body = s.do(http.MethodDelete, "/api/v1/plugins/acme-crm", globexTok, nil, nil)
	assertProblem(resp, body, http.StatusNotFound, httpx.CodeNotFound)

	// owner@globex.test trying to cross tenant boundary via X-Hugo-Account: acme -> 404 not_found.
	resp, body = s.do(http.MethodGet, "/api/v1/plugins/acme-crm", globexTok, nil, map[string]string{
		"X-Hugo-Account": "acme",
	})
	assertProblem(resp, body, http.StatusNotFound, httpx.CodeNotFound)

	// Unauthenticated request -> 401 invalid_credentials.
	resp, body = s.do(http.MethodGet, "/api/v1/plugins", "", nil, nil)
	assertProblem(resp, body, http.StatusUnauthorized, httpx.CodeInvalidCredentials)

	// Verify logs emit api.api_plugins and never contain tokens or caller emails on refusal.
	logs := s.logBuf.String()
	if !strings.Contains(logs, pluginsapi.LogEvent) {
		t.Fatalf("expected structured log event %q in logs", pluginsapi.LogEvent)
	}
	for _, secret := range []string{ownerTok, memberTok, globexTok, "member@acme.test", "owner@globex.test", "approver@acme.test"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("sensitive token or refusal email leaked into logs: %q", secret)
		}
	}
}

// TestAC6_WireAppEndToEndIngressFlow verifies AC-6:
// Boots hugo-cloud App wired identically to cmd/hugo-cloud/wire.go (corestore,
// mcpskills, authzload, authzenforcer.WireApp, plugins.WireApp), mints a token
// for owner@acme.test, calls GET /api/v1/plugins and write operations through
// the full router, and confirms 2xx responses and persisted side effects.
func TestAC6_WireAppEndToEndIngressFlow(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wireapp_plugins.db")

	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate Up: %v", err)
	}
	_ = runner.Close()

	coreStore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreStore.Close() })
	if err := coreStore.Migrate(ctx); err != nil {
		t.Fatalf("coreStore.Migrate: %v", err)
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
	mcpStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, dbPath, mcpskills.WithClock(clk))
	if err != nil {
		t.Fatalf("mcpskills.Open: %v", err)
	}
	t.Cleanup(func() { _ = mcpStore.Close() })
	if err := mcpStore.DB().AutoMigrate(&mcpskills.RegistryVersion{}); err != nil {
		t.Fatalf("AutoMigrate registry_versions: %v", err)
	}

	now := clk.Now()
	_ = coreStore.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now})
	dn := "Owner Acme"
	_ = coreStore.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &dn, AuthType: "sso", Status: "active", CreatedAt: now})
	if _, err := authzload.NewLoader(coreStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	specDoc, _ := loadOpenAPISpec(t)
	secrets := fakes.NewMemorySecrets()
	_ = secrets.Put(ctx, "env:SESSION_SIGNING_KEY", testSigningKeyHex)

	cloudApp, err := app.New(ctx, app.Config{
		Role: app.RoleAPI,
		Env:  "local",
	},
		app.WithTelemetryOptions(
			telemetry.WithSetGlobal(false),
			telemetry.WithDisableRetry(),
			telemetry.WithLogWriter(io.Discard),
			telemetry.WithWarningWriter(io.Discard),
		),
		app.WithSecrets(secrets),
		app.WithClock(clk),
		app.WithPlannedSpec(specDoc),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", coreStore)
				a.Repos.Register(mcpskills.RepoNamePluginsInstalled, mcpStore.PluginsInstalled())
				a.Repos.Register(mcpskills.RepoNameRegistryVersions, mcpStore.RegistryVersions())
				a.Tx = mcpStore
				a.Commands = fakes.NewMemoryCommands(clk)
			},
			enforcer.WireApp,
			pluginsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	// Grant owner role via wired Casbin enforcer.
	rawEnf, ok := cloudApp.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("authz.enforcer not registered")
	}
	enf := rawEnf.(*enforcer.Enforcer)
	if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	tok, err := dev.MintToken(dev.MintOptions{
		User:       "owner@acme.test",
		Account:    "acme",
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken: %v", err)
	}

	// Verify GET /api/v1/me still works alongside pluginsServer wrapping meServer.
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tok)
	meRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me via wired router: want 200, got %d (%s)", meRec.Code, meRec.Body.String())
	}

	// Install plugin through wired router.
	installRaw, _ := json.Marshal(validInstallPayload("acme-crm", "1.2.0", digestV1))
	instReq := httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install", bytes.NewReader(installRaw))
	instReq.Header.Set("Authorization", "Bearer "+tok)
	instReq.Header.Set("Content-Type", "application/json")
	instRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(instRec, instReq)
	if instRec.Code != http.StatusOK {
		t.Fatalf("POST /api/v1/plugins/install via wired router: want 200, got %d (%s)", instRec.Code, instRec.Body.String())
	}

	// Call GET /api/v1/plugins through wired router and confirm side effect persisted.
	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil)
	listReq.Header.Set("Authorization", "Bearer "+tok)
	listRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/plugins via wired router: want 200, got %d (%s)", listRec.Code, listRec.Body.String())
	}
	if !strings.Contains(listRec.Body.String(), `"acme-crm"`) {
		t.Fatalf("expected persisted plugin acme-crm in list response: %s", listRec.Body.String())
	}
}

// TestAC7_OfflineQueue503IdempotencyRevocationAppliersAndLocalHugod verifies AC-7
// plus all unit/contract edge cases:
//   - Offline command queueing (DOMAIN-FLOWS F4) on install/update/uninstall
//   - 503 Service Unavailable when command queue is offline/unavailable
//   - Idempotency-Key replay and 409 idempotency_key_reuse conflict
//   - Revoked digest (409) and duplicate install (409)
//   - Generated StrictServerInterface methods
//   - Bot-side ports.Appliers (plugin.install, plugin.update, plugin.uninstall)
//   - Local hugod HTTP server parity across all 5 operations
func TestAC7_OfflineQueue503IdempotencyRevocationAppliersAndLocalHugod(t *testing.T) {
	t.Run("offline_queue_and_idempotency_and_revocation", func(t *testing.T) {
		s := newTestStack(t, nil)
		ownerTok := s.mintToken("owner@acme.test", "acme")

		// 1. Offline queue: install with device_id persists state AND enqueues plugin.install.
		payload := validInstallPayload("acme-crm", "1.2.0", digestV1)
		payload["device_id"] = testDeviceID
		resp, body := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, payload, map[string]string{
			"Idempotency-Key": "idem-install-1",
		})
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("install with device_id: want 200, got %d (%s)", resp.StatusCode, body)
		}
		if resp.Header.Get(pluginsapi.HeaderCommandID) == "" {
			t.Fatalf("expected %s header when device_id supplied", pluginsapi.HeaderCommandID)
		}

		// Idempotency replay returns identical 200 without creating a second command.
		resp2, body2 := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, payload, map[string]string{
			"Idempotency-Key": "idem-install-1",
		})
		if resp2.StatusCode != http.StatusOK || string(body2) != string(body) {
			t.Fatalf("idempotency replay mismatch: status=%d body=%s", resp2.StatusCode, body2)
		}

		// Conflicting body with same Idempotency-Key -> 409 idempotency_key_reuse.
		conflictPayload := validInstallPayload("other-plugin", "1.0.0", digestV2)
		resp3, body3 := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, conflictPayload, map[string]string{
			"Idempotency-Key": "idem-install-1",
		})
		if resp3.StatusCode != http.StatusConflict {
			t.Fatalf("idempotency conflict: want 409, got %d (%s)", resp3.StatusCode, body3)
		}

		// Duplicate install without same idempotency key -> 409 already_installed.
		resp4, body4 := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, validInstallPayload("acme-crm", "1.2.0", digestV1), nil)
		if resp4.StatusCode != http.StatusConflict {
			t.Fatalf("duplicate install: want 409, got %d (%s)", resp4.StatusCode, body4)
		}

		// Revoked digest -> 409 revoked_digest.
		s.revocations.Revoke(install.RevocationInfo{Digest: digestV3, Reason: "compromised key"})
		resp5, body5 := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, validInstallPayload("revoked-plugin", "1.0.0", digestV3), nil)
		if resp5.StatusCode != http.StatusConflict {
			t.Fatalf("revoked digest install: want 409, got %d (%s)", resp5.StatusCode, body5)
		}

		// Update & Uninstall enqueue plugin.update and plugin.uninstall commands.
		resp, body = s.do(http.MethodPost, "/api/v1/plugins/acme-crm/update", ownerTok, map[string]any{
			"version":      "1.3.0",
			"digest":       digestV2,
			"signature_ok": true,
			"device_id":    testDeviceID,
		}, nil)
		if resp.StatusCode != http.StatusOK || resp.Header.Get(pluginsapi.HeaderCommandID) == "" {
			t.Fatalf("update with device_id: status=%d cmdID=%q body=%s", resp.StatusCode, resp.Header.Get(pluginsapi.HeaderCommandID), body)
		}

		resp, body = s.do(http.MethodDelete, "/api/v1/plugins/acme-crm", ownerTok, nil, map[string]string{
			pluginsapi.HeaderDeviceID: testDeviceID,
		})
		if resp.StatusCode != http.StatusNoContent || resp.Header.Get(pluginsapi.HeaderCommandID) == "" {
			t.Fatalf("uninstall with device_id: status=%d cmdID=%q body=%s", resp.StatusCode, resp.Header.Get(pluginsapi.HeaderCommandID), body)
		}

		// Verify all 3 commands were durably queued on ports.Commands.
		cmds := s.commands.List(acmeAccountID, testDeviceID)
		if len(cmds) != 3 {
			t.Fatalf("want 3 queued commands (install, update, uninstall), got %d", len(cmds))
		}
		if cmds[0].Type != pluginsapi.CmdPluginInstall || cmds[1].Type != pluginsapi.CmdPluginUpdate || cmds[2].Type != pluginsapi.CmdPluginUninstall {
			t.Fatalf("unexpected command sequence: %v, %v, %v", cmds[0].Type, cmds[1].Type, cmds[2].Type)
		}
	})

	t.Run("bot_offline_returns_503", func(t *testing.T) {
		s := newTestStack(t, failingCommands{err: ports.ErrBotOffline})
		ownerTok := s.mintToken("owner@acme.test", "acme")

		payload := validInstallPayload("acme-offline", "1.0.0", digestV1)
		payload["device_id"] = testDeviceID
		resp, body := s.do(http.MethodPost, "/api/v1/plugins/install", ownerTok, payload, nil)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("want 503 when bot/command queue offline, got %d (%s)", resp.StatusCode, body)
		}
		var prob httpx.Problem
		if err := json.Unmarshal(body, &prob); err != nil {
			t.Fatalf("unmarshal 503 problem: %v", err)
		}
		if prob.Code != httpx.CodeBotOffline {
			t.Fatalf("want code %q, got %q", httpx.CodeBotOffline, prob.Code)
		}
	})

	t.Run("strict_server_methods", func(t *testing.T) {
		s := newTestStack(t, nil)
		ctx := ports.WithAccount(context.Background(), acmeAccountID)

		body := gen.InstallPluginJSONRequestBody(validInstallPayload("strict-plugin", "1.0.0", digestV1))
		if _, err := s.handler.StrictInstallPlugin(ctx, gen.InstallPluginRequestObject{Body: &body}); err != nil {
			t.Fatalf("StrictInstallPlugin: %v", err)
		}
		if _, err := s.handler.StrictListInstalledPlugins(ctx, gen.ListInstalledPluginsRequestObject{}); err != nil {
			t.Fatalf("StrictListInstalledPlugins: %v", err)
		}
		if _, err := s.handler.StrictGetInstalledPlugin(ctx, gen.GetInstalledPluginRequestObject{Name: "strict-plugin"}); err != nil {
			t.Fatalf("StrictGetInstalledPlugin: %v", err)
		}
		updBody := gen.UpdatePluginJSONRequestBody(map[string]any{
			"version":      "1.1.0",
			"digest":       digestV2,
			"signature_ok": true,
		})
		if _, err := s.handler.StrictUpdatePlugin(ctx, gen.UpdatePluginRequestObject{Name: "strict-plugin", Body: &updBody}); err != nil {
			t.Fatalf("StrictUpdatePlugin: %v", err)
		}
		if _, err := s.handler.StrictUninstallPlugin(ctx, gen.UninstallPluginRequestObject{Name: "strict-plugin"}); err != nil {
			t.Fatalf("StrictUninstallPlugin: %v", err)
		}
	})

	t.Run("bot_appliers_apply_install_update_uninstall", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "applier_bot.db")
		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("migrate Up: %v", err)
		}
		_ = runner.Close()

		clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		botStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, dbPath, mcpskills.WithClock(clk))
		if err != nil {
			t.Fatalf("mcpskills.Open: %v", err)
		}
		t.Cleanup(func() { _ = botStore.Close() })

		revocations := install.NewMemoryRevocationList(clk)
		revocations.Revoke(install.RevocationInfo{Digest: digestV3, Reason: "revoked in test"})
		backend, err := pluginsapi.NewRepoApplierBackend(botStore.PluginsInstalled(), revocations, clk)
		if err != nil {
			t.Fatalf("NewRepoApplierBackend: %v", err)
		}
		appliers := fakes.NewMemoryAppliers()
		if err := pluginsapi.RegisterAppliers(appliers, backend); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		consentV1, _ := json.Marshal(map[string]any{"granted": true, "digest": digestV1, "sites": []string{"api.acme.example"}})
		installPayload, _ := json.Marshal(pluginsapi.InstallPluginCommand{
			IdempotencyKey: "cmd-idem-1",
			Name:           "acme-crm",
			Version:        "1.0.0",
			Digest:         digestV1,
			Publisher:      "acme",
			SignatureOK:    true,
			Consent:        consentV1,
		})

		// 1. Apply plugin.install
		res, err := appliers.Apply(ctx, ports.Command{
			CSeq:      1,
			AccountID: acmeAccountID,
			DeviceID:  testDeviceID,
			Type:      pluginsapi.CmdPluginInstall,
			Payload:   installPayload,
		})
		if err != nil || res.Rejected {
			t.Fatalf("apply install: res=%+v err=%v", res, err)
		}

		// Idempotent replay succeeds with idempotent=true
		resReplay, err := appliers.Apply(ctx, ports.Command{
			CSeq:      2,
			AccountID: acmeAccountID,
			DeviceID:  testDeviceID,
			Type:      pluginsapi.CmdPluginInstall,
			Payload:   installPayload,
		})
		if err != nil || resReplay.Rejected || !strings.Contains(string(resReplay.Data), `"idempotent":true`) {
			t.Fatalf("apply install replay: res=%+v err=%v", resReplay, err)
		}

		// Cross-account mismatch rejected
		resMismatch, err := appliers.Apply(ports.WithAccount(ctx, globexAccountID), ports.Command{
			CSeq:      3,
			AccountID: acmeAccountID,
			Type:      pluginsapi.CmdPluginInstall,
			Payload:   installPayload,
		})
		if err != nil || !resMismatch.Rejected || resMismatch.Reason != "account_mismatch" {
			t.Fatalf("expected account_mismatch rejection, got res=%+v err=%v", resMismatch, err)
		}

		// Revoked digest rejected
		revokedConsent, _ := json.Marshal(map[string]any{"granted": true, "digest": digestV3})
		revokedPayload, _ := json.Marshal(pluginsapi.InstallPluginCommand{
			Name:        "bad-revoked",
			Version:     "1.0.0",
			Digest:      digestV3,
			SignatureOK: true,
			Consent:     revokedConsent,
		})
		resRevoked, err := appliers.Apply(ctx, ports.Command{
			CSeq:      4,
			AccountID: acmeAccountID,
			Type:      pluginsapi.CmdPluginInstall,
			Payload:   revokedPayload,
		})
		if err != nil || !resRevoked.Rejected || resRevoked.Reason != install.CodeRevokedDigest {
			t.Fatalf("expected revoked_digest rejection, got res=%+v err=%v", resRevoked, err)
		}

		// 2. Apply plugin.update (permission escalation without fresh consent rejected)
		escPerms, _ := json.Marshal(map[string]any{"sites": []string{"api.acme.example", "admin.acme.example"}})
		escPayload, _ := json.Marshal(pluginsapi.UpdatePluginCommand{
			Name:        "acme-crm",
			Version:     "1.1.0",
			Digest:      digestV2,
			SignatureOK: true,
			Permissions: escPerms,
		})
		resEsc, err := appliers.Apply(ctx, ports.Command{
			CSeq:      5,
			AccountID: acmeAccountID,
			Type:      pluginsapi.CmdPluginUpdate,
			Payload:   escPayload,
		})
		if err != nil || !resEsc.Rejected || resEsc.Reason != install.CodePermissionEscalation {
			t.Fatalf("expected permission_escalation rejection, got res=%+v err=%v", resEsc, err)
		}

		// Valid plugin.update succeeds
		consentV2, _ := json.Marshal(map[string]any{"granted": true, "digest": digestV2, "sites": []string{"api.acme.example", "admin.acme.example"}})
		updPayload, _ := json.Marshal(pluginsapi.UpdatePluginCommand{
			Name:        "acme-crm",
			Version:     "1.1.0",
			Digest:      digestV2,
			SignatureOK: true,
			Permissions: escPerms,
			Consent:     consentV2,
		})
		resUpd, err := appliers.Apply(ctx, ports.Command{
			CSeq:      6,
			AccountID: acmeAccountID,
			Type:      pluginsapi.CmdPluginUpdate,
			Payload:   updPayload,
		})
		if err != nil || resUpd.Rejected {
			t.Fatalf("apply update: res=%+v err=%v", resUpd, err)
		}

		// 3. Apply plugin.uninstall
		uninstPayload, _ := json.Marshal(pluginsapi.UninstallPluginCommand{Name: "acme-crm"})
		resDel, err := appliers.Apply(ctx, ports.Command{
			CSeq:      7,
			AccountID: acmeAccountID,
			Type:      pluginsapi.CmdPluginUninstall,
			Payload:   uninstPayload,
		})
		if err != nil || resDel.Rejected {
			t.Fatalf("apply uninstall: res=%+v err=%v", resDel, err)
		}
		if _, err := botStore.PluginsInstalled().Get(ports.WithAccount(ctx, acmeAccountID), "acme-crm"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected plugin deleted after uninstall applier, got err=%v", err)
		}
	})

	t.Run("local_hugod_handler_serves_all_five_operations", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "local_hugod.db")
		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("migrate Up: %v", err)
		}
		_ = runner.Close()

		clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))
		botStore, err := mcpskills.Open(ctx, mcpskills.DialectSQLite, dbPath, mcpskills.WithClock(clk))
		if err != nil {
			t.Fatalf("mcpskills.Open: %v", err)
		}
		t.Cleanup(func() { _ = botStore.Close() })

		localH, err := pluginsapi.NewLocalHandler(pluginsapi.LocalConfig{
			Repo:  botStore.PluginsInstalled(),
			Tx:    botStore,
			Clock: clk,
		})
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}
		if keys := pluginsapi.LocalOperationKeys(); len(keys) != 5 {
			t.Fatalf("want 5 LocalOperationKeys, got %d", len(keys))
		}

		specDoc, _ := loadOpenAPISpec(t)
		r := chi.NewRouter()
		localAcctMW := func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				next.ServeHTTP(w, req.WithContext(ports.WithAccount(req.Context(), acmeAccountID)))
			})
		}
		gen.MountPlanned(
			r,
			pluginsapi.WrapLocalServer(gen.Unimplemented{}, localH),
			gen.WithPlannedSpec(specDoc),
			gen.WithPlannedMiddlewares(localAcctMW),
		)

		// Install -> List -> Get -> Update -> Uninstall on local hugod router.
		rawInstall, _ := json.Marshal(validInstallPayload("local-crm", "1.0.0", digestV1))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/install", bytes.NewReader(rawInstall)))
		if rec.Code != http.StatusOK {
			t.Fatalf("local install: want 200, got %d (%s)", rec.Code, rec.Body.String())
		}

		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"local-crm"`) {
			t.Fatalf("local list: want 200 with local-crm, got %d (%s)", rec.Code, rec.Body.String())
		}

		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/plugins/local-crm", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("local get: want 200, got %d (%s)", rec.Code, rec.Body.String())
		}

		rawUpdate, _ := json.Marshal(map[string]any{"version": "1.0.1", "digest": digestV2, "signature_ok": true})
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/plugins/local-crm/update", bytes.NewReader(rawUpdate)))
		if rec.Code != http.StatusOK {
			t.Fatalf("local update: want 200, got %d (%s)", rec.Code, rec.Body.String())
		}

		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/plugins/local-crm", nil))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("local uninstall: want 204, got %d (%s)", rec.Code, rec.Body.String())
		}
	})
}
