package memory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	legacyrouter "github.com/getkin/kin-openapi/routers/legacy"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudmemory "github.com/hugo-ai/hugo/internal/cloud/api/memory"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	harnessapi "github.com/hugo-ai/hugo/tests/harness/api"
)

const (
	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J0000000000000000000ACME"
	globexAccountID = "01J0000000000000000000G1BX"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	globexOwnerID  = "01J00000000000000000000006"

	atlasBotID     = "01J000000000000000000AT1AS"
	quietBotID     = "01J000000000000000000Q1ET0"
	globexBotID    = "01J000000000000000000G1BT0"
	acmeDeviceID   = "01J00000000000000000DEVACM"
	globexDeviceID = "01J00000000000000000DEVGBX"
	sampleRunID1   = "01J000000000000000000RN001"
	sampleRunID2   = "01J000000000000000000RN002"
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

type fakeApplierRegistry struct {
	mu   sync.Mutex
	fns  map[string]ports.CommandApplier
	seqs []string
}

func newFakeApplierRegistry() *fakeApplierRegistry {
	return &fakeApplierRegistry{fns: make(map[string]ports.CommandApplier)}
}

func (r *fakeApplierRegistry) Register(cmdType string, fn ports.CommandApplier) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fns[cmdType] = fn
	r.seqs = append(r.seqs, cmdType)
	return nil
}

func (r *fakeApplierRegistry) Dispatch(ctx context.Context, cmd ports.Command) (ports.CommandResult, error) {
	r.mu.Lock()
	fn, ok := r.fns[cmd.Type]
	r.mu.Unlock()
	if !ok {
		return ports.CommandResult{Rejected: true, Reason: "unregistered"}, nil
	}
	return fn(ctx, cmd)
}

type testFixture struct {
	t          *testing.T
	dbPath     string
	coreStore  *corestore.Store
	botsStore  *bots.Store
	devStore   *devices.Store
	enforcer   *authzenforcer.Enforcer
	auditor    *authzenforcer.MemoryAuditRecorder
	handler    *cloudmemory.Handler
	server     *httptest.Server
	spec       *openapi3.T
	specRouter routers.Router
	logBuf     *syncBuffer
	logger     *slog.Logger
	seededJID  string
	globexJID  string
	quietJID   string
	now        time.Time
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod above %s", dir)
		}
		dir = parent
	}
}

func loadOpenAPIDoc(t *testing.T) *openapi3.T {
	t.Helper()
	specPath := filepath.Join(findRepoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	return doc
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)

	dbPath := filepath.Join(t.TempDir(), "api_memory_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cStore, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := cStore.DB().DB()
	if err != nil {
		t.Fatalf("cStore.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}

	if _, err := approvals.OpenGORM(cStore.DB()); err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	bStore, err := bots.New(cStore.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	dStore, err := devices.NewStore(cStore.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	// Seed accounts acme & globex.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := cStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	// Seed personas across roles.
	seedUser := func(id, email, name string) {
		n := name
		if err := cStore.Users().Put(ctx, corestore.User{
			ID: id, Email: email, DisplayName: &n, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", email, err)
		}
	}
	seedUser(acmeOwnerID, "owner@acme.test", "Owner Acme")
	seedUser(acmeAdminID, "admin@acme.test", "Admin Acme")
	seedUser(acmeMemberID, "member@acme.test", "Member Acme")
	seedUser(acmeViewerID, "viewer@acme.test", "Viewer Acme")
	seedUser(acmeApproverID, "approver@acme.test", "Approver Acme")
	seedUser(globexOwnerID, "owner@globex.test", "Owner Globex")

	// Load canonical Casbin policy rows from config/casbin/policy.csv.
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	enf, err := authzenforcer.New(authzenforcer.Config{
		DB:     cStore.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, grant := range [][3]string{
		{authzenforcer.SubjectForUser(acmeOwnerID), "role:owner", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeAdminID), "role:admin", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeMemberID), "role:member", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeViewerID), "role:viewer", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(acmeApproverID), "role:approver", authzenforcer.DomainForAccount(acmeAccountID)},
		{authzenforcer.SubjectForUser(globexOwnerID), "role:owner", authzenforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", grant, err)
		}
	}

	// Seed bots & devices & leases.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	for _, b := range []bots.Bot{
		{ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas", Placement: "local", ApprovalMode: "supervised", MemoryOn: true, CreatedAt: now},
		{ID: quietBotID, AccountID: acmeAccountID, Name: "quiet", Placement: "local", ApprovalMode: "supervised", MemoryOn: false, CreatedAt: now},
	} {
		if err := bStore.Bots().Put(acmeCtx, b); err != nil {
			t.Fatalf("seed acme bot %s: %v", b.Name, err)
		}
	}
	if err := bStore.Bots().Put(globexCtx, bots.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "globex-atlas", Placement: "local", ApprovalMode: "supervised", MemoryOn: true, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	if err := dStore.Devices.Put(acmeCtx, devices.Device{
		ID: acmeDeviceID, AccountID: acmeAccountID, Name: "acme-laptop",
		Kind: devices.DeviceKindDesktop, PublicKey: []byte("0123456789abcdef0123456789abcdef"), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}
	if err := dStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: atlasBotID, AccountID: acmeAccountID, DeviceID: acmeDeviceID,
		Fence: 1, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed acme bot lease: %v", err)
	}
	if err := dStore.Devices.Put(globexCtx, devices.Device{
		ID: globexDeviceID, AccountID: globexAccountID, Name: "globex-laptop",
		Kind: devices.DeviceKindDesktop, PublicKey: []byte("fedcba9876543210fedcba9876543210"), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex device: %v", err)
	}

	// Seed initial memory files and journal rows via FileStore so revisions & journal match production.
	fileStore, err := memstore.New(memstore.Config{
		Tx:          bStore,
		MemoryFiles: bStore.MemoryFiles(),
		Journal:     bStore.MemoryJournal(),
		BotRepo:     bStore.Bots(),
	})
	if err != nil {
		t.Fatalf("memstore.New: %v", err)
	}

	actor := memstore.Actor{Kind: memstore.ActorPerson, ID: acmeOwnerID, RunID: sampleRunID1}
	if _, err := fileStore.Write(acmeCtx, atlasBotID, "MEMORY.md", "# Atlas Memory\nInitial facts.\n", 0, actor); err != nil {
		t.Fatalf("seed atlas MEMORY.md: %v", err)
	}
	if _, err := fileStore.Write(acmeCtx, atlasBotID, "SOUL.md", "# Atlas Soul\nHelpful and direct.\n", 0, actor); err != nil {
		t.Fatalf("seed atlas SOUL.md: %v", err)
	}
	if _, err := fileStore.Write(acmeCtx, atlasBotID, "memory/plan.md", "# Q4 Plan\nShip API-MEMORY.\n", 0, memstore.Actor{Kind: memstore.ActorBot, ID: atlasBotID, RunID: sampleRunID2}); err != nil {
		t.Fatalf("seed atlas memory/plan.md: %v", err)
	}
	if _, err := fileStore.Write(acmeCtx, memstore.SharedBotID, "shared/MEMORY.md", "# Acme Shared Memory\nOrg guidelines.\n", 0, actor); err != nil {
		t.Fatalf("seed acme shared/MEMORY.md: %v", err)
	}
	if _, err := fileStore.Write(acmeCtx, quietBotID, "SOUL.md", "# Quiet Soul\n", 0, actor); err != nil {
		t.Fatalf("seed quiet SOUL.md: %v", err)
	}
	if _, err := fileStore.Write(globexCtx, globexBotID, "MEMORY.md", "# Globex Secret Memory\nTop secret.\n", 0, memstore.Actor{Kind: memstore.ActorPerson, ID: globexOwnerID}); err != nil {
		t.Fatalf("seed globex MEMORY.md: %v", err)
	}
	if _, err := fileStore.Write(globexCtx, memstore.SharedBotID, "shared/MEMORY.md", "# Globex Shared Memory\nPrivate.\n", 0, memstore.Actor{Kind: memstore.ActorPerson, ID: globexOwnerID}); err != nil {
		t.Fatalf("seed globex shared/MEMORY.md: %v", err)
	}

	acmeJournal, err := bStore.MemoryJournal().ListByBotPath(acmeCtx, atlasBotID, "MEMORY.md", ports.ListOpts{Limit: 10})
	if err != nil || len(acmeJournal.Items) == 0 {
		t.Fatalf("read seeded acme journal: items=%d err=%v", len(acmeJournal.Items), err)
	}
	quietJournal, err := bStore.MemoryJournal().ListByBotPath(acmeCtx, quietBotID, "SOUL.md", ports.ListOpts{Limit: 10})
	if err != nil || len(quietJournal.Items) == 0 {
		t.Fatalf("read seeded quiet journal: items=%d err=%v", len(quietJournal.Items), err)
	}
	globexJournal, err := bStore.MemoryJournal().ListByBotPath(globexCtx, globexBotID, "MEMORY.md", ports.ListOpts{Limit: 10})
	if err != nil || len(globexJournal.Items) == 0 {
		t.Fatalf("read seeded globex journal: items=%d err=%v", len(globexJournal.Items), err)
	}

	doc := loadOpenAPIDoc(t)
	auditor := authzenforcer.NewMemoryAuditRecorder()

	authn, err := authzenforcer.NewJWTAuthenticator(authzenforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      cStore,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}
	mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          doc,
		Auditor:       auditor,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	h, err := cloudmemory.NewHandler(cloudmemory.Config{
		Store:       fileStore,
		Bots:        bStore.Bots(),
		MemoryFiles: bStore.MemoryFiles(),
		Journal:     bStore.MemoryJournal(),
		Commands:    newTestCommandAdapter(dStore.Commands),
		BotLeases:   dStore.BotLeases,
		Devices:     dStore.Devices,
		Enforcer:    enf,
		Auditor:     auditor,
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("cloudmemory.NewHandler: %v", err)
	}

	router := chi.NewRouter()
	router.Use(httpx.VersionHeaders)
	router.Use(httpx.RequestID)
	gen.MountPlanned(
		router,
		cloudmemory.WrapServer(gen.Unimplemented{}, h),
		gen.WithPlannedSpec(doc),
		gen.WithPlannedMiddlewares(mw.Handler),
	)

	srv := httptest.NewServer(router)
	t.Cleanup(srv.Close)

	docClone := *doc
	docClone.Servers = openapi3.Servers{{URL: srv.URL}}
	specRouter, err := legacyrouter.NewRouter(&docClone)
	if err != nil {
		t.Fatalf("legacyrouter.NewRouter: %v", err)
	}

	return &testFixture{
		t:          t,
		dbPath:     dbPath,
		coreStore:  cStore,
		botsStore:  bStore,
		devStore:   dStore,
		enforcer:   enf,
		auditor:    auditor,
		handler:    h,
		server:     srv,
		spec:       doc,
		specRouter: specRouter,
		logBuf:     logBuf,
		logger:     logger,
		seededJID:  acmeJournal.Items[0].ID,
		quietJID:   quietJournal.Items[0].ID,
		globexJID:  globexJournal.Items[0].ID,
		now:        now,
	}
}

type testCommandAdapter struct {
	repo *devices.CommandRepo
}

func newTestCommandAdapter(repo *devices.CommandRepo) ports.Commands {
	return &testCommandAdapter{repo: repo}
}

func (a *testCommandAdapter) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	row, err := a.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	var res json.RawMessage
	if row.Result != nil {
		res = json.RawMessage(*row.Result)
	}
	return ports.Command{
		DeviceID:  row.DeviceID,
		CSeq:      row.CSeq,
		AccountID: row.AccountID,
		Type:      row.Type,
		Payload:   json.RawMessage(row.Payload),
		Status:    ports.CommandStatus(row.Status),
		Result:    res,
		CreatedAt: row.CreatedAt,
	}, nil
}

func (fx *testFixture) mintToken(email, account string) string {
	fx.t.Helper()
	tok, err := hugodev.MintToken(hugodev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		fx.t.Fatalf("MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

func (fx *testFixture) doAndValidate(
	method, path, token string,
	body any,
	headers map[string]string,
	validateOpenAPI bool,
) (*http.Response, []byte) {
	fx.t.Helper()

	var bodyBytes []byte
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyBytes = []byte(v)
		case []byte:
			bodyBytes = v
		default:
			var err error
			bodyBytes, err = json.Marshal(v)
			if err != nil {
				fx.t.Fatalf("marshal request body: %v", err)
			}
		}
	}

	var reqReader io.Reader
	if bodyBytes != nil {
		reqReader = bytes.NewReader(bodyBytes)
	}
	req, err := http.NewRequest(method, fx.server.URL+path, reqReader)
	if err != nil {
		fx.t.Fatalf("NewRequest(%s %s): %v", method, path, err)
	}
	if bodyBytes != nil {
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
		fx.t.Fatalf("Do(%s %s): %v", method, path, err)
	}
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		fx.t.Fatalf("read response body: %v", err)
	}
	_ = resp.Body.Close()

	if validateOpenAPI {
		fx.validateAgainstOpenAPI(method, path, req.Header, bodyBytes, resp, respBytes)
	}
	return resp, respBytes
}

func (fx *testFixture) validateAgainstOpenAPI(
	method, path string,
	reqHeaders http.Header,
	reqBody []byte,
	resp *http.Response,
	respBody []byte,
) {
	fx.t.Helper()

	valReq, err := http.NewRequest(method, fx.server.URL+path, bytes.NewReader(reqBody))
	if err != nil {
		fx.t.Fatalf("build validation request: %v", err)
	}
	valReq.Header = reqHeaders.Clone()

	route, pathParams, err := fx.specRouter.FindRoute(valReq)
	if err != nil {
		fx.t.Fatalf("OpenAPI FindRoute(%s %s): %v", method, path, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    valReq,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
		fx.t.Fatalf("OpenAPI ValidateRequest(%s %s) failed: %v", method, path, err)
	}

	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 resp.StatusCode,
		Header:                 resp.Header,
		Body:                   io.NopCloser(bytes.NewReader(respBody)),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		fx.t.Fatalf("OpenAPI ValidateResponse(%s %s -> %d) failed: %v\nbody=%s", method, path, resp.StatusCode, err, string(respBody))
	}
}

func decodeProblem(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		t.Fatalf("unmarshal problem+json (%s): %v", string(body), err)
	}
	return m
}

// TestAC1_AllSevenMemoryOperationsHappyPathAndOpenAPIContract verifies AC-1 and the
// capability overlay AC for listMemoryJournal: all 7 operations return OpenAPI-valid
// 2xx responses for allowed personas, with pagination, filtering, undo, and shared scope.
func TestAC1_AllSevenMemoryOperationsHappyPathAndOpenAPIContract(t *testing.T) {
	fx := newTestFixture(t)
	tok := fx.mintToken("owner@acme.test", "acme")

	// 1. listMemoryFiles (with pagination limit=2 + cursor + Link header, and lookup by bot name "atlas").
	resp, body := fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory?limit=2", tok, nil, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMemoryFiles status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var page1 struct {
		Items      []gen.MemoryFile `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &page1); err != nil {
		t.Fatalf("decode page1: %v", err)
	}
	if len(page1.Items) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("expected 2 items and non-empty next_cursor, got len=%d next=%v", len(page1.Items), page1.NextCursor)
	}
	if link := resp.Header.Get("Link"); !strings.Contains(link, `rel="next"`) {
		t.Fatalf("expected Link rel=next header, got %q", link)
	}
	if resp.Header.Get("X-Hugo-Version") == "" || resp.Header.Get("X-Hugo-Commit") == "" {
		t.Fatalf("expected X-Hugo-Version and X-Hugo-Commit headers")
	}

	resp, body = fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory?limit=2&cursor="+url.QueryEscape(*page1.NextCursor), tok, nil, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMemoryFiles page2 status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var page2 struct {
		Items      []gen.MemoryFile `json:"items"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &page2); err != nil {
		t.Fatalf("decode page2: %v", err)
	}
	if len(page2.Items) != 1 || page2.NextCursor != nil {
		t.Fatalf("expected 1 remaining item and nil next_cursor, got len=%d next=%v", len(page2.Items), page2.NextCursor)
	}

	// Lookup by bot name ("atlas") resolves to the tenant-owned bot seamlessly.
	resp, body = fx.doAndValidate(http.MethodGet, "/api/v1/bots/atlas/memory", tok, nil, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMemoryFiles by name status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	// 2. readMemoryFile (default MEMORY.md + explicit path).
	resp, body = fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/file", tok, nil, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readMemoryFile default status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var mf gen.MemoryFile
	if err := json.Unmarshal(body, &mf); err != nil {
		t.Fatalf("decode MemoryFile: %v", err)
	}
	if mf.Path != "MEMORY.md" || mf.Rev != 1 || mf.BotId != atlasBotID || !strings.Contains(mf.Content, "Initial facts") {
		t.Fatalf("unexpected default MEMORY.md: %+v", mf)
	}

	resp, body = fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/file?path=SOUL.md", tok, nil, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("readMemoryFile SOUL.md status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var soul gen.MemoryFile
	_ = json.Unmarshal(body, &soul)
	if soul.Path != "SOUL.md" || !strings.Contains(soul.Content, "Atlas Soul") {
		t.Fatalf("unexpected SOUL.md: %+v", soul)
	}

	// Missing memory file returns 404 problem+json.
	resp, _ = fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/file?path=memory/missing.md", tok, nil, nil, true)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("readMemoryFile missing status = %d, want 404", resp.StatusCode)
	}

	// 3. writeMemoryFile (update existing MEMORY.md with run_id + Idempotency-Key, and create new file).
	resp, body = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+atlasBotID+"/memory/file",
		tok,
		map[string]any{
			"path":     "MEMORY.md",
			"content":  "# Atlas Memory\nUpdated facts v2.\n",
			"base_rev": 1,
			"run_id":   sampleRunID2,
		},
		map[string]string{"Idempotency-Key": "idem-mem-write-1"},
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("writeMemoryFile status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var updated gen.MemoryFile
	_ = json.Unmarshal(body, &updated)
	if updated.Rev != 2 || !strings.Contains(updated.Content, "Updated facts v2") {
		t.Fatalf("unexpected updated MemoryFile: %+v", updated)
	}

	// Idempotent retry with same Idempotency-Key replays the exact 200 response without bumping rev.
	respReplay, bodyReplay := fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+atlasBotID+"/memory/file",
		tok,
		map[string]any{
			"path":     "MEMORY.md",
			"content":  "# Atlas Memory\nUpdated facts v2.\n",
			"base_rev": 1,
			"run_id":   sampleRunID2,
		},
		map[string]string{"Idempotency-Key": "idem-mem-write-1"},
		true,
	)
	if respReplay.StatusCode != http.StatusOK || string(bodyReplay) != string(body) {
		t.Fatalf("idempotent replay mismatch: status=%d body=%s want=%s", respReplay.StatusCode, bodyReplay, body)
	}

	// Create a brand new note file (base_rev=0 -> rev=1).
	resp, body = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+atlasBotID+"/memory/file",
		tok,
		map[string]any{
			"path":     "memory/ephemeral.md",
			"content":  "# Ephemeral note\n",
			"base_rev": 0,
		},
		nil,
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("writeMemoryFile create status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	// 4. listMemoryJournal (7th overlay operation: chronologically ordered revisions with before/after/run_id/actor + filters + pagination).
	resp, body = fx.doAndValidate(
		http.MethodGet,
		"/api/v1/bots/"+atlasBotID+"/memory/journal?path=MEMORY.md&limit=1",
		tok,
		nil,
		nil,
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMemoryJournal status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var jPage1 struct {
		Items      []gen.MemoryJournalEntry `json:"items"`
		NextCursor *string                  `json:"next_cursor"`
	}
	if err := json.Unmarshal(body, &jPage1); err != nil {
		t.Fatalf("decode journal page1: %v", err)
	}
	if len(jPage1.Items) != 1 || jPage1.NextCursor == nil || *jPage1.NextCursor == "" {
		t.Fatalf("expected 1 journal item with next_cursor, got len=%d next=%v", len(jPage1.Items), jPage1.NextCursor)
	}
	firstEntry := jPage1.Items[0]
	if firstEntry.Path != "MEMORY.md" || firstEntry.BotId != atlasBotID {
		t.Fatalf("unexpected first journal entry metadata: %+v", firstEntry)
	}
	if firstEntry.Before != nil {
		t.Fatalf("expected initial creation journal entry with nil before, got %v", *firstEntry.Before)
	}
	if firstEntry.After == nil || !strings.Contains(*firstEntry.After, "Initial facts") {
		t.Fatalf("expected initial journal after to contain Initial facts, got %v", firstEntry.After)
	}

	// Second journal page returns the v2 update entry (chronological ULID order: firstEntry.Id < latestEntry.Id).
	resp, body = fx.doAndValidate(
		http.MethodGet,
		"/api/v1/bots/"+atlasBotID+"/memory/journal?path=MEMORY.md&limit=5&cursor="+url.QueryEscape(*jPage1.NextCursor),
		tok,
		nil,
		nil,
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMemoryJournal page2 status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var jPage2 struct {
		Items []gen.MemoryJournalEntry `json:"items"`
	}
	if err := json.Unmarshal(body, &jPage2); err != nil {
		t.Fatalf("decode journal page2: %v", err)
	}
	if len(jPage2.Items) != 1 {
		t.Fatalf("expected 1 update journal entry on page2, got %d", len(jPage2.Items))
	}
	latestEntry := jPage2.Items[0]
	if !(firstEntry.Id < latestEntry.Id) {
		t.Fatalf("expected chronological ULID order firstEntry.Id (%s) < latestEntry.Id (%s)", firstEntry.Id, latestEntry.Id)
	}
	if latestEntry.Before == nil || !strings.Contains(*latestEntry.Before, "Initial facts") {
		t.Fatalf("expected journal before to contain Initial facts, got %v", latestEntry.Before)
	}
	if latestEntry.After == nil || !strings.Contains(*latestEntry.After, "Updated facts v2") {
		t.Fatalf("expected journal after to contain Updated facts v2, got %v", latestEntry.After)
	}
	if latestEntry.RunId == nil || *latestEntry.RunId != sampleRunID2 {
		t.Fatalf("expected journal run_id=%s, got %v", sampleRunID2, latestEntry.RunId)
	}
	if !strings.HasPrefix(latestEntry.Actor, "person:") {
		t.Fatalf("expected journal actor prefix person:, got %q", latestEntry.Actor)
	}

	// Filter listMemoryJournal by run_id.
	resp, body = fx.doAndValidate(
		http.MethodGet,
		"/api/v1/bots/"+atlasBotID+"/memory/journal?run_id="+sampleRunID2,
		tok,
		nil,
		nil,
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMemoryJournal run_id filter status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var jByRun struct {
		Items []gen.MemoryJournalEntry `json:"items"`
	}
	_ = json.Unmarshal(body, &jByRun)
	if len(jByRun.Items) < 2 {
		t.Fatalf("expected >= 2 journal entries for run_id=%s, got %d", sampleRunID2, len(jByRun.Items))
	}
	for _, it := range jByRun.Items {
		if it.RunId == nil || *it.RunId != sampleRunID2 {
			t.Fatalf("run_id filter leaked entry with run_id=%v", it.RunId)
		}
	}

	// 5. undoMemoryChange (undo update restores Initial facts at rev=3).
	resp, body = fx.doAndValidate(
		http.MethodPost,
		"/api/v1/bots/"+atlasBotID+"/memory/undo",
		tok,
		map[string]any{"journal_id": latestEntry.Id},
		map[string]string{"Idempotency-Key": "idem-mem-undo-1"},
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("undoMemoryChange status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var undone gen.MemoryFile
	_ = json.Unmarshal(body, &undone)
	if undone.Rev != 3 || !strings.Contains(undone.Content, "Initial facts") {
		t.Fatalf("expected undo to restore rev=3 Initial facts, got %+v", undone)
	}

	// Undo file creation removes memory/ephemeral.md cleanly.
	resp, body = fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/journal?path=memory/ephemeral.md", tok, nil, nil, true)
	var ephJournal struct {
		Items []gen.MemoryJournalEntry `json:"items"`
	}
	_ = json.Unmarshal(body, &ephJournal)
	if len(ephJournal.Items) != 1 {
		t.Fatalf("expected 1 journal row for memory/ephemeral.md, got %d", len(ephJournal.Items))
	}
	resp, body = fx.doAndValidate(
		http.MethodPost,
		"/api/v1/bots/"+atlasBotID+"/memory/undo",
		tok,
		map[string]any{"journal_id": ephJournal.Items[0].Id},
		nil,
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("undoMemoryChange creation status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var deletedFile gen.MemoryFile
	_ = json.Unmarshal(body, &deletedFile)
	if deletedFile.Rev != 0 || deletedFile.Content != "" {
		t.Fatalf("expected deleted file rev=0 empty content, got %+v", deletedFile)
	}
	resp, _ = fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/file?path=memory/ephemeral.md", tok, nil, nil, true)
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 after undoing creation, got %d", resp.StatusCode)
	}

	// 6. getSharedMemory.
	resp, body = fx.doAndValidate(http.MethodGet, "/api/v1/memory/shared", tok, nil, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("getSharedMemory status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var shared gen.MemoryFile
	_ = json.Unmarshal(body, &shared)
	if shared.Path != "shared/MEMORY.md" || shared.Rev != 1 || !strings.Contains(shared.Content, "Acme Shared Memory") {
		t.Fatalf("unexpected shared memory: %+v", shared)
	}

	// 7. putSharedMemory.
	resp, body = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/memory/shared",
		tok,
		map[string]any{
			"path":     "shared/MEMORY.md",
			"content":  "# Acme Shared Memory\nUpdated org guidelines.\n",
			"base_rev": 1,
			"run_id":   sampleRunID2,
		},
		map[string]string{"Idempotency-Key": "idem-shared-1"},
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("putSharedMemory status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var sharedUpdated gen.MemoryFile
	_ = json.Unmarshal(body, &sharedUpdated)
	if sharedUpdated.Path != "shared/MEMORY.md" || sharedUpdated.Rev != 2 || !strings.Contains(sharedUpdated.Content, "Updated org guidelines") {
		t.Fatalf("unexpected updated shared memory: %+v", sharedUpdated)
	}
}

// TestAC2_InvalidWriteBodiesReturn422WithJSONPointer verifies AC-2: invalid write bodies
// return 422 application/problem+json with an RFC 6901 JSON pointer to the offending field,
// and path traversal attempts return 400 path_escape with pointer /path.
func TestAC2_InvalidWriteBodiesReturn422WithJSONPointer(t *testing.T) {
	fx := newTestFixture(t)
	tok := fx.mintToken("owner@acme.test", "acme")

	cases := []struct {
		name        string
		method      string
		path        string
		body        any
		wantStatus  int
		wantCode    string
		wantPointer string
	}{
		{
			name:        "writeMemoryFile empty object missing path",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/path",
		},
		{
			name:        "writeMemoryFile missing content",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{"path": "MEMORY.md", "base_rev": 1},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/content",
		},
		{
			name:        "writeMemoryFile missing base_rev",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{"path": "MEMORY.md", "content": "hi"},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/base_rev",
		},
		{
			name:        "writeMemoryFile negative base_rev",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{"path": "MEMORY.md", "content": "hi", "base_rev": -1},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/base_rev",
		},
		{
			name:        "writeMemoryFile float base_rev",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{"path": "MEMORY.md", "content": "hi", "base_rev": 1.5},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/base_rev",
		},
		{
			name:        "writeMemoryFile shared path on bot endpoint",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{"path": "shared/MEMORY.md", "content": "hi", "base_rev": 0},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/path",
		},
		{
			name:        "writeMemoryFile path traversal returns 400 path_escape",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{"path": "../etc/passwd", "content": "hi", "base_rev": 0},
			wantStatus:  http.StatusBadRequest,
			wantCode:    httpx.CodePathEscape,
			wantPointer: "/path",
		},
		{
			name:        "writeMemoryFile invalid run_id ULID",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        map[string]any{"path": "MEMORY.md", "content": "hi", "base_rev": 1, "run_id": "not-a-ulid"},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/run_id",
		},
		{
			name:        "writeMemoryFile malformed JSON",
			method:      http.MethodPut,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file",
			body:        "{invalid-json",
			wantStatus:  http.StatusBadRequest,
			wantCode:    httpx.CodeInvalidRequest,
			wantPointer: "",
		},
		{
			name:        "undoMemoryChange missing journal_id",
			method:      http.MethodPost,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/undo",
			body:        map[string]any{},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/journal_id",
		},
		{
			name:        "undoMemoryChange non-string journal_id",
			method:      http.MethodPost,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/undo",
			body:        map[string]any{"journal_id": 12345},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/journal_id",
		},
		{
			name:        "putSharedMemory non-shared path",
			method:      http.MethodPut,
			path:        "/api/v1/memory/shared",
			body:        map[string]any{"path": "MEMORY.md", "content": "wrong", "base_rev": 0},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/path",
		},
		{
			name:        "putSharedMemory missing content",
			method:      http.MethodPut,
			path:        "/api/v1/memory/shared",
			body:        map[string]any{"path": "shared/MEMORY.md", "base_rev": 1},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/content",
		},
		{
			name:        "putSharedMemory missing base_rev",
			method:      http.MethodPut,
			path:        "/api/v1/memory/shared",
			body:        map[string]any{"path": "shared/MEMORY.md", "content": "ok"},
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/base_rev",
		},
		{
			name:        "readMemoryFile path traversal returns 400 path_escape",
			method:      http.MethodGet,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/file?path=../../secret.md",
			body:        nil,
			wantStatus:  http.StatusBadRequest,
			wantCode:    httpx.CodePathEscape,
			wantPointer: "/query/path",
		},
		{
			name:        "listMemoryJournal invalid run_id query returns 422",
			method:      http.MethodGet,
			path:        "/api/v1/bots/" + atlasBotID + "/memory/journal?run_id=bad",
			body:        nil,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/query/run_id",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			validateOpenAPI := tc.name != "writeMemoryFile malformed JSON"
			resp, body := fx.doAndValidate(tc.method, tc.path, tok, tc.body, nil, validateOpenAPI)
			if resp.StatusCode != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, tc.wantStatus, body)
			}
			if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
				t.Fatalf("Content-Type = %q, want application/problem+json", ct)
			}
			prob := decodeProblem(t, body)
			if prob["code"] != tc.wantCode {
				t.Errorf("problem.code = %v, want %q; body=%s", prob["code"], tc.wantCode, body)
			}
			if tc.wantPointer != "" && prob["pointer"] != tc.wantPointer {
				t.Errorf("problem.pointer = %v, want %q; body=%s", prob["pointer"], tc.wantPointer, body)
			}
		})
	}
}

// TestAC3_OpenAPISyncStatusAuthzAndContractCases verifies AC-3: all 7 memory operations
// are x-status: implemented in api/openapi/, match api/gen/authz.gen.go and policy.csv,
// and tests/plan/cases/api/memory.yaml parses and expands cleanly for all 7 operations.
func TestAC3_OpenAPISyncStatusAuthzAndContractCases(t *testing.T) {
	doc := loadOpenAPIDoc(t)

	expectedOps := []struct {
		method string
		path   string
		opID   string
		obj    string
		act    string
	}{
		{http.MethodGet, "/api/v1/bots/{botId}/memory", "listMemoryFiles", "memory", "read"},
		{http.MethodGet, "/api/v1/bots/{botId}/memory/file", "readMemoryFile", "memory", "read"},
		{http.MethodPut, "/api/v1/bots/{botId}/memory/file", "writeMemoryFile", "memory", "write"},
		{http.MethodPost, "/api/v1/bots/{botId}/memory/undo", "undoMemoryChange", "memory", "write"},
		{http.MethodGet, "/api/v1/bots/{botId}/memory/journal", "listMemoryJournal", "knowledge", "read"},
		{http.MethodGet, "/api/v1/memory/shared", "getSharedMemory", "memory", "read"},
		{http.MethodPut, "/api/v1/memory/shared", "putSharedMemory", "memory", "write"},
	}

	policyRows, err := authzload.ParseDefaultPolicy()
	if err != nil {
		t.Fatalf("ParseDefaultPolicy: %v", err)
	}
	hasPolicy := func(obj, act string) bool {
		for _, r := range policyRows {
			if r.Obj == obj && r.Act == act && r.Eft == "allow" {
				return true
			}
		}
		return false
	}

	for _, want := range expectedOps {
		pi := doc.Paths.Find(want.path)
		if pi == nil {
			t.Fatalf("OpenAPI missing path %s", want.path)
		}
		op := pi.GetOperation(want.method)
		if op == nil {
			t.Fatalf("OpenAPI missing %s %s", want.method, want.path)
		}
		if op.OperationID != want.opID {
			t.Errorf("%s %s operationId = %q, want %q", want.method, want.path, op.OperationID, want.opID)
		}
		if status, _ := op.Extensions["x-status"].(string); status != "implemented" {
			t.Errorf("%s x-status = %q, want implemented", want.opID, status)
		}
		ext, _ := op.Extensions["x-authz"].(map[string]any)
		if ext == nil || ext["obj"] != want.obj || ext["act"] != want.act {
			t.Errorf("%s x-authz = %#v, want {%s, %s}", want.opID, op.Extensions["x-authz"], want.obj, want.act)
		}
		genEntry, ok := gen.LookupOperationAuthz(want.opID)
		if !ok || genEntry.Obj != want.obj || genEntry.Act != want.act || genEntry.Path != want.path {
			t.Errorf("gen.LookupOperationAuthz(%q) = (%+v, %v), want %s:%s %s", want.opID, genEntry, ok, want.obj, want.act, want.path)
		}
		if !hasPolicy(want.obj, want.act) {
			t.Errorf("config/casbin/policy.csv missing allow rule for %s:%s", want.obj, want.act)
		}
	}

	// Verify tests/plan/cases/api/memory.yaml loads and covers all 7 operations.
	root := findRepoRoot(t)
	specs, err := harnessapi.LoadCasesFile(filepath.Join(root, "tests", "plan", "cases", "api", "memory.yaml"))
	if err != nil {
		t.Fatalf("LoadCasesFile(memory.yaml): %v", err)
	}
	expanded, total, err := harnessapi.ExpandCasesWithSpec(
		specs,
		doc,
		filepath.Join(root, "fixtures", "data", "idp", "users.yaml"),
		"memory",
		"",
	)
	if err != nil {
		t.Fatalf("ExpandCasesWithSpec(memory.yaml): %v", err)
	}
	if total == 0 || len(expanded) == 0 {
		t.Fatalf("expected non-empty expanded cases from memory.yaml")
	}
	seenOps := make(map[string]bool)
	for _, c := range expanded {
		seenOps[c.OperationID] = true
	}
	for _, want := range expectedOps {
		if !seenOps[want.opID] {
			t.Errorf("tests/plan/cases/api/memory.yaml missing operation %q", want.opID)
		}
	}
}

// TestAC4_CasbinEnforcerAllowsSeededAcmePersonas verifies AC-4: Casbin allows
// owner, admin, member on all 7 operations and viewer on all 4 read operations.
func TestAC4_CasbinEnforcerAllowsSeededAcmePersonas(t *testing.T) {
	fx := newTestFixture(t)

	readOps := []string{
		"/api/v1/bots/" + atlasBotID + "/memory",
		"/api/v1/bots/" + atlasBotID + "/memory/file?path=MEMORY.md",
		"/api/v1/bots/" + atlasBotID + "/memory/journal",
		"/api/v1/memory/shared",
	}

	for _, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "viewer@acme.test"} {
		tok := fx.mintToken(email, "acme")
		for _, p := range readOps {
			resp, body := fx.doAndValidate(http.MethodGet, p, tok, nil, nil, true)
			if resp.StatusCode != http.StatusOK {
				t.Errorf("persona %s GET %s status = %d, want 200; body=%s", email, p, resp.StatusCode, body)
			}
		}
	}

	// Verify owner, admin, member can execute memory:write mutations.
	for i, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test"} {
		tok := fx.mintToken(email, "acme")
		notePath := "memory/role-write-" + email[:5] + ".md"
		resp, body := fx.doAndValidate(
			http.MethodPut,
			"/api/v1/bots/"+atlasBotID+"/memory/file",
			tok,
			map[string]any{"path": notePath, "content": "written by " + email, "base_rev": 0},
			nil,
			true,
		)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("persona %s writeMemoryFile status = %d, want 200; body=%s", email, resp.StatusCode, body)
		}
		sharedPath := "shared/role-write-" + email[:5] + ".md"
		resp, body = fx.doAndValidate(
			http.MethodPut,
			"/api/v1/memory/shared",
			tok,
			map[string]any{"path": sharedPath, "content": "shared by " + email, "base_rev": 0},
			nil,
			true,
		)
		if resp.StatusCode != http.StatusOK {
			t.Errorf("persona %s putSharedMemory #%d status = %d, want 200; body=%s", email, i, resp.StatusCode, body)
		}
	}
}

// TestAC5_CasbinDeny403AndCrossTenantGlobex404NoExistenceLeak verifies AC-5 and the
// overlay cross-tenant journal AC: approver gets 403 on all 7 ops, viewer gets 403 on
// writes/undo, unauthenticated gets 401, and owner@globex.test gets 404 (no existence
// leak, audited without target tenant or email) when addressing acme's bot memory.
func TestAC5_CasbinDeny403AndCrossTenantGlobex404NoExistenceLeak(t *testing.T) {
	fx := newTestFixture(t)
	approverTok := fx.mintToken("approver@acme.test", "acme")
	viewerTok := fx.mintToken("viewer@acme.test", "acme")
	globexTok := fx.mintToken("owner@globex.test", "globex")
	acmeTok := fx.mintToken("owner@acme.test", "acme")

	allOps := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"listMemoryFiles", http.MethodGet, "/api/v1/bots/" + atlasBotID + "/memory", nil},
		{"readMemoryFile", http.MethodGet, "/api/v1/bots/" + atlasBotID + "/memory/file", nil},
		{"writeMemoryFile", http.MethodPut, "/api/v1/bots/" + atlasBotID + "/memory/file", map[string]any{"path": "MEMORY.md", "content": "x", "base_rev": 1}},
		{"undoMemoryChange", http.MethodPost, "/api/v1/bots/" + atlasBotID + "/memory/undo", map[string]any{"journal_id": fx.seededJID}},
		{"listMemoryJournal", http.MethodGet, "/api/v1/bots/" + atlasBotID + "/memory/journal", nil},
		{"getSharedMemory", http.MethodGet, "/api/v1/memory/shared", nil},
		{"putSharedMemory", http.MethodPut, "/api/v1/memory/shared", map[string]any{"path": "shared/MEMORY.md", "content": "x", "base_rev": 1}},
	}

	// 1. approver@acme.test is denied 403 forbidden on every memory operation.
	for _, op := range allOps {
		resp, body := fx.doAndValidate(op.method, op.path, approverTok, op.body, nil, true)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("approver %s status = %d, want 403; body=%s", op.name, resp.StatusCode, body)
		}
		prob := decodeProblem(t, body)
		if prob["code"] != httpx.CodeForbidden {
			t.Errorf("approver %s code = %v, want %q", op.name, prob["code"], httpx.CodeForbidden)
		}
	}

	// 2. viewer@acme.test is denied 403 forbidden on writeMemoryFile, undoMemoryChange, putSharedMemory.
	for _, op := range allOps {
		if op.method == http.MethodGet {
			continue
		}
		resp, body := fx.doAndValidate(op.method, op.path, viewerTok, op.body, nil, true)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("viewer %s status = %d, want 403; body=%s", op.name, resp.StatusCode, body)
		}
		if decodeProblem(t, body)["code"] != httpx.CodeForbidden {
			t.Errorf("viewer %s expected code=forbidden", op.name)
		}
	}

	// 3. Unauthenticated request receives 401.
	resp, _ := fx.doAndValidate(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory", "", nil, nil, true)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated listMemoryFiles status = %d, want 401", resp.StatusCode)
	}

	// 4. Cross-tenant: owner@globex.test addressing acme's bot gets 404 (identical to unknown bot, no leak).
	beforeAudit := len(fx.auditor.Events())
	botScopedOps := allOps[:5]
	for _, op := range botScopedOps {
		resp, body := fx.doAndValidate(op.method, op.path, globexTok, op.body, nil, true)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("cross-tenant globex %s status = %d, want 404; body=%s", op.name, resp.StatusCode, body)
		}
		prob := decodeProblem(t, body)
		if prob["code"] != httpx.CodeNotFound {
			t.Errorf("cross-tenant globex %s code = %v, want not_found", op.name, prob["code"])
		}
		if strings.Contains(strings.ToLower(string(body)), "acme") || strings.Contains(strings.ToLower(string(body)), "atlas") {
			t.Errorf("cross-tenant 404 body leaked target tenant/bot: %s", string(body))
		}
	}
	if afterAudit := len(fx.auditor.Events()); afterAudit < beforeAudit+len(botScopedOps) {
		t.Errorf("expected cross-tenant refusal audit events recorded: before=%d after=%d", beforeAudit, afterAudit)
	}
	for _, ev := range fx.auditor.Events()[beforeAudit:] {
		if strings.Contains(ev.Reason, "acme") || strings.Contains(ev.Target, "acme") || strings.Contains(ev.Actor, "@") {
			t.Errorf("refusal audit leaked tenant or email: %+v", ev)
		}
	}

	// 5. Cross-bot journal undo isolation: owner@acme.test cannot undo globex's or quietBot's journal on atlas.
	for _, foreignJID := range []string{fx.globexJID, fx.quietJID} {
		resp, body := fx.doAndValidate(
			http.MethodPost,
			"/api/v1/bots/"+atlasBotID+"/memory/undo",
			acmeTok,
			map[string]any{"journal_id": foreignJID},
			nil,
			true,
		)
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("undo foreign journal %s on atlas status = %d, want 404; body=%s", foreignJID, resp.StatusCode, body)
		}
	}

	// 6. Shared memory tenant isolation: owner@globex.test only reads globex's shared/MEMORY.md.
	resp, body := fx.doAndValidate(http.MethodGet, "/api/v1/memory/shared", globexTok, nil, nil, true)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("globex getSharedMemory status = %d, want 200", resp.StatusCode)
	}
	if strings.Contains(string(body), "Acme Shared Memory") || !strings.Contains(string(body), "Globex Shared Memory") {
		t.Fatalf("shared memory tenant isolation failed: %s", string(body))
	}

	// 7. Never log email addresses on auth refusals.
	logs := fx.logBuf.String()
	for _, email := range []string{"approver@acme.test", "viewer@acme.test", "owner@globex.test"} {
		if strings.Contains(logs, email) {
			t.Errorf("structured logs leaked email %q on refusal", email)
		}
	}
}

// TestAC6_VerifyDevTokenEndToEndAndSideEffects verifies AC-6: full WireApp composition
// (`corestore` + `authzload` + `authzenforcer` + `cloudmemory`) using a `hugo dev token`
// Bearer JWT, asserting 2xx responses AND persisted SQL rows + queued cloud-to-bot commands.
func TestAC6_VerifyDevTokenEndToEndAndSideEffects(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_app_memory.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	// Pre-migrate & seed SQLite DB with accounts, users, Casbin grants, bot atlas, and an offline device.
	cStore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	if err := cStore.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := cStore.DB().DB()
	if err != nil {
		t.Fatalf("cStore.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	bStore, err := bots.New(cStore.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	dStore, err := devices.NewStore(cStore.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := cStore.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now}); err != nil {
		t.Fatalf("seed acme: %v", err)
	}
	ownerName := "Owner Acme"
	if err := cStore.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: now}); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := bStore.Bots().Put(acmeCtx, bots.Bot{ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas", Placement: "local", ApprovalMode: "supervised", MemoryOn: true, CreatedAt: now}); err != nil {
		t.Fatalf("seed atlas: %v", err)
	}
	if err := dStore.Devices.Put(acmeCtx, devices.Device{
		ID: acmeDeviceID, AccountID: acmeAccountID, Name: "atlas-offline-host",
		Kind: devices.DeviceKindDesktop, PublicKey: []byte("0123456789abcdef0123456789abcdef"), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed device: %v", err)
	}
	if err := dStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: atlasBotID, AccountID: acmeAccountID, DeviceID: acmeDeviceID,
		Fence: 1, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed lease: %v", err)
	}
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	t.Setenv("HUGO_ENV", "local")

	a, err := cloudapp.New(
		ctx,
		cloudapp.Config{Role: cloudapp.RoleAPI, ServiceName: "hugo-cloud", Env: "local", ListenAddr: "127.0.0.1:0"},
		cloudapp.WithRegistrations(
			func(a *cloudapp.App) {
				a.Repos.Register("core.store", cStore)
			},
			authzload.WireApp,
			authzenforcer.WireApp,
			cloudmemory.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New: %v", err)
	}
	t.Cleanup(func() {
		_ = a.Close(context.Background())
		_ = cStore.Close()
	})

	// Grant owner role to acmeOwnerID on the wired enforcer.
	rawEnf, ok := a.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("expected authz.enforcer registered by authzenforcer.WireApp")
	}
	enf := rawEnf.(*authzenforcer.Enforcer)
	if _, err := enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(acmeOwnerID), "role:owner", authzenforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	srv := httptest.NewServer(a.Router)
	defer srv.Close()

	tok, err := hugodev.MintToken(hugodev.MintOptions{
		User:       "owner@acme.test",
		Account:    "acme",
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("hugo dev token mint: %v", err)
	}

	doReq := func(method, path string, payload any) (*http.Response, []byte) {
		var r io.Reader
		if payload != nil {
			b, _ := json.Marshal(payload)
			r = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, srv.URL+path, r)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if payload != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("Do(%s %s): %v", method, path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		return resp, body
	}

	// Write MEMORY.md while bot device is offline -> persists in SQL & queues memory.write command.
	resp, body := doReq(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file", map[string]any{
		"path":     "MEMORY.md",
		"content":  "# Atlas\nQueued while offline.\n",
		"base_rev": 0,
		"run_id":   sampleRunID1,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("WireApp writeMemoryFile status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	// List memory files through the wired app (AC-6 Verify endpoint).
	resp, body = doReq(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("WireApp listMemoryFiles status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), "Queued while offline") {
		t.Fatalf("expected persisted MEMORY.md in listMemoryFiles response, got: %s", string(body))
	}

	// Read memory journal and verify the journal entry exists.
	resp, body = doReq(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/journal", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("WireApp listMemoryJournal status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	var jResp struct {
		Items []gen.MemoryJournalEntry `json:"items"`
	}
	_ = json.Unmarshal(body, &jResp)
	if len(jResp.Items) != 1 {
		t.Fatalf("expected 1 journal row, got %d", len(jResp.Items))
	}

	// Put shared memory -> queues memory.shared.write command.
	resp, body = doReq(http.MethodPut, "/api/v1/memory/shared", map[string]any{
		"path":     "shared/MEMORY.md",
		"content":  "# Shared Acme\nSynced offline.\n",
		"base_rev": 0,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("WireApp putSharedMemory status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	// Undo MEMORY.md -> queues memory.undo command.
	resp, body = doReq(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/memory/undo", map[string]any{
		"journal_id": jResp.Items[0].Id,
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("WireApp undoMemoryChange status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	// Confirm the side effects directly in the SQL database: commands queued in order!
	queued, err := dStore.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
	if err != nil {
		t.Fatalf("ListPending queued commands: %v", err)
	}
	if len(queued) != 3 {
		t.Fatalf("expected 3 queued cloud-to-bot commands, got %d", len(queued))
	}
	wantTypes := []string{
		cloudmemory.CommandTypeMemoryWrite,
		cloudmemory.CommandTypeSharedMemoryWrite,
		cloudmemory.CommandTypeMemoryUndo,
	}
	for i, want := range wantTypes {
		if queued[i].Type != want {
			t.Errorf("command[%d].Type = %q, want %q", i, queued[i].Type, want)
		}
	}
}

// TestAC7_ConflictsMemoryOffIdempotencyScrubbingLogsAppliersAndLocalHugod verifies AC-7
// and NFR-1: optimistic concurrency 409, MemoryOn=false guard, Idempotency-Key reuse 409,
// secret scrubbing & structured api.api_memory logging without secret/content leaks,
// bot-side command appliers (including replicated undo & idempotent replay), and local hugod handler.
func TestAC7_ConflictsMemoryOffIdempotencyScrubbingLogsAppliersAndLocalHugod(t *testing.T) {
	fx := newTestFixture(t)
	tok := fx.mintToken("owner@acme.test", "acme")

	// 1. Optimistic concurrency conflict -> 409 conflict with pointer /base_rev.
	resp, body := fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+atlasBotID+"/memory/file",
		tok,
		map[string]any{"path": "MEMORY.md", "content": "stale write", "base_rev": 99},
		nil,
		true,
	)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("stale base_rev status = %d, want 409; body=%s", resp.StatusCode, body)
	}
	prob := decodeProblem(t, body)
	if prob["code"] != httpx.CodeConflict || prob["pointer"] != "/base_rev" {
		t.Fatalf("expected 409 conflict /base_rev, got %+v", prob)
	}

	// 2. MemoryOn == false bot rejects MEMORY.md writes with 409, still allows SOUL.md.
	resp, body = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+quietBotID+"/memory/file",
		tok,
		map[string]any{"path": "MEMORY.md", "content": "blocked", "base_rev": 0},
		nil,
		true,
	)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("memory_on=false MEMORY.md status = %d, want 409; body=%s", resp.StatusCode, body)
	}
	resp, body = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+quietBotID+"/memory/file",
		tok,
		map[string]any{"path": "SOUL.md", "content": "# Updated Quiet Soul\n", "base_rev": 1},
		nil,
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("memory_on=false SOUL.md status = %d, want 200; body=%s", resp.StatusCode, body)
	}

	// 3. Idempotency-Key reuse with a different payload -> 409 idempotency_key_reuse.
	resp, _ = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+atlasBotID+"/memory/file",
		tok,
		map[string]any{"path": "memory/idem.md", "content": "first", "base_rev": 0},
		map[string]string{"Idempotency-Key": "idem-reuse-check"},
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("initial idem write status = %d, want 200", resp.StatusCode)
	}
	resp, body = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+atlasBotID+"/memory/file",
		tok,
		map[string]any{"path": "memory/idem.md", "content": "DIFFERENT PAYLOAD", "base_rev": 0},
		map[string]string{"Idempotency-Key": "idem-reuse-check"},
		true,
	)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("reused Idempotency-Key with different payload status = %d, want 409; body=%s", resp.StatusCode, body)
	}
	if decodeProblem(t, body)["code"] != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("expected idempotency_key_reuse, got %s", string(body))
	}

	// 4. Secret scrubbing on writes, reads, journal, commands, AND zero secret/content leakage in api.api_memory logs.
	secretToken := "sk-supersecretapikey1234567890abcdef"
	secretMarker := "UNIQUE_PRIVATE_MEMORY_BODY_MARKER_9911"
	resp, body = fx.doAndValidate(
		http.MethodPut,
		"/api/v1/bots/"+atlasBotID+"/memory/file",
		tok,
		map[string]any{
			"path":     "memory/scrub.md",
			"content":  secretMarker + " key=" + secretToken + "\n",
			"base_rev": 0,
			"run_id":   sampleRunID1,
		},
		nil,
		true,
	)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("scrub write status = %d, want 200; body=%s", resp.StatusCode, body)
	}
	if strings.Contains(string(body), secretToken) || !strings.Contains(string(body), "[REDACTED]") {
		t.Fatalf("expected secret scrubbed in response, got: %s", string(body))
	}
	// Verify queued commands also contain zero raw secret.
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	cmds, err := fx.devStore.Commands.ListPending(acmeCtx, acmeDeviceID, 50)
	if err != nil {
		t.Fatalf("ListPending commands: %v", err)
	}
	for _, c := range cmds {
		if strings.Contains(string(c.Payload), secretToken) {
			t.Fatalf("queued command cseq=%d leaked raw secret: %s", c.CSeq, string(c.Payload))
		}
	}
	// Verify structured api.api_memory log events contain required fields and zero secret/content.
	logs := fx.logBuf.String()
	if !strings.Contains(logs, `"msg":"api.api_memory"`) {
		t.Fatalf("expected structured api.api_memory log entries, got: %s", logs)
	}
	if !strings.Contains(logs, `"account_id":"`+acmeAccountID+`"`) || !strings.Contains(logs, `"outcome":`) {
		t.Fatalf("expected account_id and outcome fields in api.api_memory logs")
	}
	if strings.Contains(logs, secretToken) || strings.Contains(logs, secretMarker) {
		t.Fatalf("api.api_memory logs leaked secret or memory file content!")
	}

	// 5. Bot-side RegisterAppliers: replicate cloud-queued write, update, undo, and shared write onto a separate bot FileStore!
	botStoreDir := t.TempDir()
	botFileStore, err := memstore.New(memstore.Config{
		DataDir:          botStoreDir,
		DefaultAccountID: acmeAccountID,
	})
	if err != nil {
		t.Fatalf("bot memstore.New: %v", err)
	}
	reg := newFakeApplierRegistry()
	if err := cloudmemory.RegisterAppliers(reg, botFileStore, fx.logger); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	// Apply memory.write (v1 -> rev 1).
	w1Payload, _ := json.Marshal(cloudmemory.MemoryWriteCommand{
		BotID: atlasBotID, Path: "MEMORY.md", Content: "# Bot V1\n", BaseRev: 0, Rev: 1, RunID: sampleRunID1, Actor: "person:" + acmeOwnerID,
	})
	res, err := reg.Dispatch(context.Background(), ports.Command{DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID, Type: cloudmemory.CommandTypeMemoryWrite, Payload: w1Payload})
	if err != nil || res.Rejected {
		t.Fatalf("apply memory.write v1: res=%+v err=%v", res, err)
	}
	// Idempotent replay of the exact same command succeeds without conflict!
	res, err = reg.Dispatch(context.Background(), ports.Command{DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID, Type: cloudmemory.CommandTypeMemoryWrite, Payload: w1Payload})
	if err != nil || res.Rejected {
		t.Fatalf("idempotent replay memory.write v1: res=%+v err=%v", res, err)
	}

	// Apply memory.write (v2 -> rev 2).
	w2Payload, _ := json.Marshal(cloudmemory.MemoryWriteCommand{
		BotID: atlasBotID, Path: "MEMORY.md", Content: "# Bot V2\n", BaseRev: 1, Rev: 2, Actor: "person:" + acmeOwnerID,
	})
	res, err = reg.Dispatch(context.Background(), ports.Command{DeviceID: acmeDeviceID, CSeq: 2, AccountID: acmeAccountID, Type: cloudmemory.CommandTypeMemoryWrite, Payload: w2Payload})
	if err != nil || res.Rejected {
		t.Fatalf("apply memory.write v2: res=%+v err=%v", res, err)
	}

	// Apply memory.undo with a cloud journal ULID not in the local bot DB (replicated convergence!).
	restoredV1 := "# Bot V1\n"
	undoPayload, _ := json.Marshal(cloudmemory.MemoryUndoCommand{
		BotID:           atlasBotID,
		JournalID:       "01J00000000000000000CLOUDJ",
		Path:            "MEMORY.md",
		BaseRev:         2,
		TargetRev:       3,
		RestoredContent: &restoredV1,
		HasTargetState:  true,
		Actor:           "person:" + acmeOwnerID,
	})
	res, err = reg.Dispatch(context.Background(), ports.Command{DeviceID: acmeDeviceID, CSeq: 3, AccountID: acmeAccountID, Type: cloudmemory.CommandTypeMemoryUndo, Payload: undoPayload})
	if err != nil || res.Rejected {
		t.Fatalf("apply replicated memory.undo: res=%+v err=%v", res, err)
	}
	gotBotFile, err := botFileStore.ReadFile(acmeCtx, atlasBotID, "MEMORY.md")
	if err != nil || gotBotFile.Content != restoredV1 || gotBotFile.Rev != 3 {
		t.Fatalf("after replicated undo bot MEMORY.md = (%+v, %v), want rev=3 content=%q", gotBotFile, err, restoredV1)
	}

	// Apply memory.shared.write + idempotent replay.
	swPayload, _ := json.Marshal(cloudmemory.SharedMemoryWriteCommand{
		Path: "shared/MEMORY.md", Content: "# Shared Bot Copy\n", BaseRev: 0, Rev: 1, Actor: "person:" + acmeOwnerID,
	})
	res, err = reg.Dispatch(context.Background(), ports.Command{DeviceID: acmeDeviceID, CSeq: 4, AccountID: acmeAccountID, Type: cloudmemory.CommandTypeSharedMemoryWrite, Payload: swPayload})
	if err != nil || res.Rejected {
		t.Fatalf("apply memory.shared.write: res=%+v err=%v", res, err)
	}
	res, err = reg.Dispatch(context.Background(), ports.Command{DeviceID: acmeDeviceID, CSeq: 4, AccountID: acmeAccountID, Type: cloudmemory.CommandTypeSharedMemoryWrite, Payload: swPayload})
	if err != nil || res.Rejected {
		t.Fatalf("idempotent replay memory.shared.write: res=%+v err=%v", res, err)
	}
	gotShared, err := botFileStore.ReadFile(acmeCtx, memstore.SharedBotID, "shared/MEMORY.md")
	if err != nil || gotShared.Content != "# Shared Bot Copy\n" {
		t.Fatalf("bot shared/MEMORY.md = (%+v, %v)", gotShared, err)
	}

	// Invalid payload & path escape are permanently rejected (Rejected=true, err=nil so bot acks and advances seq).
	res, err = reg.Dispatch(context.Background(), ports.Command{DeviceID: acmeDeviceID, CSeq: 5, AccountID: acmeAccountID, Type: cloudmemory.CommandTypeMemoryWrite, Payload: []byte(`{"bot_id":"` + atlasBotID + `","path":"../escape.md","content":"x","base_rev":0}`)})
	if err != nil || !res.Rejected || res.Reason != "invalid_path" {
		t.Fatalf("expected permanent invalid_path rejection, got res=%+v err=%v", res, err)
	}

	// 6. Local hugod HTTP handler (NewLocalHandler + WireHugod): serves all 7 memory ops with local Identity + scope checks.
	localH, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
		Handler:          fx.handler,
		DefaultAccountID: acmeAccountID,
		Logger:           fx.logger,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}

	// Unauthenticated local request -> 401.
	w := httptest.NewRecorder()
	localH.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory", nil))
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("local unauth status = %d, want 401", w.Code)
	}

	// Local owner identity -> 200 on listMemoryFiles & listMemoryJournal.
	ownerReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory", nil)
	ownerReq = ownerReq.WithContext(localapi.WithIdentity(ownerReq.Context(), localapi.Identity{
		Actor: "owner", AccountID: acmeAccountID, Transport: botapp.TransportLoopback, IsOwner: true,
	}))
	w = httptest.NewRecorder()
	localH.ServeHTTP(w, ownerReq)
	if w.Code != http.StatusOK {
		t.Fatalf("local owner listMemoryFiles status = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	// Scoped tunnel caller with only memory:read -> 200 on read, 403 on write.
	tunnelReadReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	tunnelReadReq = tunnelReadReq.WithContext(localapi.WithIdentity(tunnelReadReq.Context(), localapi.Identity{
		Actor: "user:tunnel-1", AccountID: acmeAccountID, Transport: botapp.TransportTunnel, Scopes: []string{"memory:read"},
	}))
	w = httptest.NewRecorder()
	localH.ServeHTTP(w, tunnelReadReq)
	if w.Code != http.StatusOK {
		t.Fatalf("local tunnel memory:read status = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	tunnelWriteReq := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared", strings.NewReader(`{"path":"shared/MEMORY.md","content":"nope","base_rev":1}`))
	tunnelWriteReq.Header.Set("Content-Type", "application/json")
	tunnelWriteReq = tunnelWriteReq.WithContext(localapi.WithIdentity(tunnelWriteReq.Context(), localapi.Identity{
		Actor: "user:tunnel-1", AccountID: acmeAccountID, Transport: botapp.TransportTunnel, Scopes: []string{"memory:read"},
	}))
	w = httptest.NewRecorder()
	localH.ServeHTTP(w, tunnelWriteReq)
	if w.Code != http.StatusForbidden {
		t.Fatalf("local tunnel missing memory:write status = %d, want 403; body=%s", w.Code, w.Body.String())
	}

	// Verify WireHugod bootstraps cleanly on a fresh botapp.App.
	ba, err := botapp.New(context.Background(), botapp.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{cloudmemory.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New(WireHugod): %v", err)
	}
	_ = ba.Close(context.Background())
}
