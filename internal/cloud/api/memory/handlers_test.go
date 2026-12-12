package memory_test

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
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	legacyrouter "github.com/getkin/kin-openapi/routers/legacy"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	hugodev "github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	cloudmemory "github.com/hugo-ai/hugo/internal/cloud/api/memory"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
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
		Fence: 1, ExpiresAt: time.Now().UTC().Add(time.Hour),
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
		Fence: 1, ExpiresAt: time.Now().UTC().Add(time.Hour),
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

	// 6. Local hugod HTTP handler (NewLocalHandler + WireHugod): serves all 7 memory ops with local Identity + Casbin + scope checks.
	if _, err := fx.enforcer.AddGroupingPolicy(context.Background(), "user:tunnel-1", "role:member", authzenforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("grant role:member to user:tunnel-1: %v", err)
	}
	localH, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
		Handler:          fx.handler,
		Authorizer:       cloudmemory.NewCasbinLocalAuthorizer(fx.enforcer),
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

	// Scoped tunnel caller (on verified TransportTunnel) with only memory:read -> 200 on read, 403 on write.
	tunnelReadReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	tunnelReadCtx := botapp.WithTransport(tunnelReadReq.Context(), botapp.TransportTunnel)
	tunnelReadReq = tunnelReadReq.WithContext(localapi.WithIdentity(tunnelReadCtx, localapi.Identity{
		Actor: "user:tunnel-1", AccountID: acmeAccountID, Transport: botapp.TransportTunnel, Scopes: []string{"memory:read"},
	}))
	w = httptest.NewRecorder()
	localH.ServeHTTP(w, tunnelReadReq)
	if w.Code != http.StatusOK {
		t.Fatalf("local tunnel memory:read status = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	tunnelWriteReq := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared", strings.NewReader(`{"path":"shared/MEMORY.md","content":"nope","base_rev":1}`))
	tunnelWriteReq.Header.Set("Content-Type", "application/json")
	tunnelWriteCtx := botapp.WithTransport(tunnelWriteReq.Context(), botapp.TransportTunnel)
	tunnelWriteReq = tunnelWriteReq.WithContext(localapi.WithIdentity(tunnelWriteCtx, localapi.Identity{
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

// --- Round 1 Bugbot Regression Tests (Defects 1–7) ---

type spyLocalAuthorizer struct {
	mu     sync.Mutex
	calls  [][4]string
	allow  bool
	retErr error
}

func (s *spyLocalAuthorizer) Can(_ context.Context, sub, dom, obj, act string) (bool, error) {
	s.mu.Lock()
	s.calls = append(s.calls, [4]string{sub, dom, obj, act})
	s.mu.Unlock()
	return s.allow, s.retErr
}

type flakyCommands struct {
	failRemaining atomic.Int32
	delegate      ports.Commands
	failErr       error
}

func (f *flakyCommands) Enqueue(ctx context.Context, deviceID string, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if f.failRemaining.Add(-1) >= 0 {
		if f.failErr != nil {
			return ports.Command{}, f.failErr
		}
		return ports.Command{}, errors.New("injected command enqueue failure")
	}
	return f.delegate.Enqueue(ctx, deviceID, cmdType, payload)
}

type fixedClock struct {
	now time.Time
}

func (c fixedClock) Now() time.Time                         { return c.now }
func (c fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// TestBugbot1_HandlerFailClosedCasbinAndLazyWireApp verifies Defect 1:
// Handler fails closed on nil/typed-nil Casbin enforcer (503), missing Principal (401),
// cross-tenant mismatch (404 + audit), same-tenant deny (403 + audit), and WireApp
// lazily resolves a.Enforcer / authz.enforcer regardless of registration order.
func TestBugbot1_HandlerFailClosedCasbinAndLazyWireApp(t *testing.T) {
	fx := newTestFixture(t)

	// 1. Direct Handler with nil Enforcer fails closed with 503.
	nilEnfHandler, err := cloudmemory.NewHandler(cloudmemory.Config{
		Bots:        fx.botsStore.Bots(),
		MemoryFiles: fx.botsStore.MemoryFiles(),
		Journal:     fx.botsStore.MemoryJournal(),
		Logger:      fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler(nil enforcer): %v", err)
	}
	ownerPrincipal := authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(acmeOwnerID),
		UserID:    acmeOwnerID,
		AccountID: acmeAccountID,
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory", nil)
	req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
	w := httptest.NewRecorder()
	nilEnfHandler.ListMemoryFiles(w, req, atlasBotID, gen.ListMemoryFilesParams{})
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil enforcer status = %d, want 503; body=%s", w.Code, w.Body.String())
	}

	// 2. Typed-nil *authzenforcer.Enforcer in EnforcerInterface also fails closed with 503.
	var typedNil *authzenforcer.Enforcer
	typedNilHandler, err := cloudmemory.NewHandler(cloudmemory.Config{
		Bots:              fx.botsStore.Bots(),
		MemoryFiles:       fx.botsStore.MemoryFiles(),
		Journal:           fx.botsStore.MemoryJournal(),
		EnforcerInterface: typedNil,
		Logger:            fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler(typed nil enforcer): %v", err)
	}
	w = httptest.NewRecorder()
	typedNilHandler.GetSharedMemory(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("typed-nil enforcer status = %d, want 503; body=%s", w.Code, w.Body.String())
	}

	// 3. Missing Principal returns 401 even when context carries an account ID.
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	unauthReq = unauthReq.WithContext(ports.WithAccount(unauthReq.Context(), acmeAccountID))
	w = httptest.NewRecorder()
	fx.handler.GetSharedMemory(w, unauthReq)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("missing principal status = %d, want 401; body=%s", w.Code, w.Body.String())
	}

	// 4. Direct Handler invocation (no upstream Casbin middleware) enforces Casbin fail-closed:
	// viewer denied 403 + refusal audit on writeMemoryFile.
	beforeAudits := len(fx.auditor.Events())
	viewerPrincipal := authzenforcer.Principal{
		Subject:   authzenforcer.SubjectForUser(acmeViewerID),
		UserID:    acmeViewerID,
		AccountID: acmeAccountID,
	}
	denyReq := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
		strings.NewReader(`{"path":"MEMORY.md","content":"nope","base_rev":1}`))
	denyReq.Header.Set("Content-Type", "application/json")
	denyReq = denyReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(denyReq.Context(), acmeAccountID), viewerPrincipal))
	w = httptest.NewRecorder()
	fx.handler.WriteMemoryFile(w, denyReq, atlasBotID, gen.WriteMemoryFileParams{})
	if w.Code != http.StatusForbidden {
		t.Fatalf("direct handler viewer write status = %d, want 403; body=%s", w.Code, w.Body.String())
	}
	if len(fx.auditor.Events()) <= beforeAudits {
		t.Fatalf("expected refusal audit event on direct 403 deny")
	}

	// 5. Cross-tenant mismatch via X-Hugo-Account header, query account_id, and context account -> 404 + audit.
	for _, tc := range []struct {
		name string
		req  func() *http.Request
	}{
		{
			name: "header_mismatch",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
				r.Header.Set(authzenforcer.HeaderTargetAccount, globexAccountID)
				return r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
			},
		},
		{
			name: "query_mismatch",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared?account_id="+globexAccountID, nil)
				return r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
			},
		},
		{
			name: "context_mismatch",
			req: func() *http.Request {
				r := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
				return r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), globexAccountID), ownerPrincipal))
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := len(fx.auditor.Events())
			rec := httptest.NewRecorder()
			fx.handler.GetSharedMemory(rec, tc.req())
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s status = %d, want 404; body=%s", tc.name, rec.Code, rec.Body.String())
			}
			if len(fx.auditor.Events()) <= prev {
				t.Fatalf("%s expected cross-tenant refusal audit event", tc.name)
			}
		})
	}

	// 6. WireApp registered BEFORE authzenforcer.WireApp lazily resolves the enforcer.
	t.Setenv("HUGO_JWT_SECRET", testSigningKeyHex)
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_lazy_enf.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cStore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	if err := cStore.Migrate(ctx); err != nil {
		_ = cStore.Close()
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, _ := cStore.DB().DB()
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		_ = cStore.Close()
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}
	if _, err := approvals.OpenGORM(cStore.DB()); err != nil {
		_ = cStore.Close()
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	now := time.Now().UTC()
	_ = cStore.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now})
	ownerName, viewerName := "Owner", "Viewer"
	_ = cStore.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerName, AuthType: "sso", Status: "active", CreatedAt: now})
	_ = cStore.Users().Put(ctx, corestore.User{ID: acmeViewerID, Email: "viewer@acme.test", DisplayName: &viewerName, AuthType: "sso", Status: "active", CreatedAt: now})
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		_ = cStore.Close()
		t.Fatalf("LoadDefault policy.csv: %v", err)
	}

	a, err := cloudapp.New(
		ctx,
		cloudapp.Config{Role: cloudapp.RoleAPI, ServiceName: "hugo-cloud", Env: "local", ListenAddr: "127.0.0.1:0"},
		cloudapp.WithRegistrations(
			func(a *cloudapp.App) { a.Repos.Register("core.store", cStore) },
			authzload.WireApp,
			cloudmemory.WireApp,   // registered BEFORE authzenforcer.WireApp!
			authzenforcer.WireApp, // populates a.Enforcer + authz.enforcer later!
		),
	)
	if err != nil {
		_ = cStore.Close()
		t.Fatalf("cloudapp.New: %v", err)
	}
	t.Cleanup(func() {
		_ = a.Close(context.Background())
		_ = cStore.Close()
	})

	rawEnf, ok := a.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatalf("expected authz.enforcer")
	}
	enf := rawEnf.(*authzenforcer.Enforcer)
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(acmeOwnerID), "role:owner", authzenforcer.DomainForAccount(acmeAccountID))
	_, _ = enf.AddGroupingPolicy(ctx, authzenforcer.SubjectForUser(acmeViewerID), "role:viewer", authzenforcer.DomainForAccount(acmeAccountID))

	rawMemH, ok := a.Repos.Lookup("api.memory")
	if !ok {
		t.Fatalf("expected api.memory handler registered")
	}
	wiredH := rawMemH.(*cloudmemory.Handler)

	// Owner succeeds on lazily resolved enforcer.
	okReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	okReq = okReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(okReq.Context(), acmeAccountID), ownerPrincipal))
	rec := httptest.NewRecorder()
	wiredH.GetSharedMemory(rec, okReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("lazy WireApp owner getSharedMemory = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// Viewer denied on lazily resolved enforcer (direct call bypassing middleware).
	vReq := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared", strings.NewReader(`{"path":"shared/MEMORY.md","content":"x","base_rev":0}`))
	vReq.Header.Set("Content-Type", "application/json")
	vReq = vReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(vReq.Context(), acmeAccountID), viewerPrincipal))
	rec = httptest.NewRecorder()
	wiredH.PutSharedMemory(rec, vReq, gen.PutSharedMemoryParams{})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("lazy WireApp viewer putSharedMemory = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}

	// 7. WireApp WITHOUT authzenforcer.WireApp fails closed with 503.
	aNoEnf, err := cloudapp.New(
		ctx,
		cloudapp.Config{Role: cloudapp.RoleAPI, ServiceName: "hugo-cloud", Env: "local", ListenAddr: "127.0.0.1:0"},
		cloudapp.WithRegistrations(
			func(a *cloudapp.App) { a.Repos.Register("core.store", cStore) },
			cloudmemory.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("cloudapp.New(without enforcer): %v", err)
	}
	t.Cleanup(func() { _ = aNoEnf.Close(context.Background()) })
	rawNoEnfH, ok := aNoEnf.Repos.Lookup("api.memory")
	if !ok {
		t.Fatalf("expected api.memory registered")
	}
	rec = httptest.NewRecorder()
	rawNoEnfH.(*cloudmemory.Handler).GetSharedMemory(rec, okReq)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("WireApp without enforcer status = %d, want 503; body=%s", rec.Code, rec.Body.String())
	}
}

// TestBugbot2_LocalHandlerAndWireHugodCasbinStrictTransport verifies Defect 2:
// LocalHandler requires a non-nil Authorizer (fail-closed 503 if unset), applies
// defaultAccountID BEFORE authorizeLocal, trusts X-Hugo-* headers ONLY over verified
// TransportTunnel (stripping/ignoring them on loopback), and WireHugod wires real Casbin.
func TestBugbot2_LocalHandlerAndWireHugodCasbinStrictTransport(t *testing.T) {
	fx := newTestFixture(t)

	// 1. Nil and typed-nil Authorizer rejected at construction.
	if _, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{Handler: fx.handler}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewLocalHandler(nil authorizer) err = %v, want ErrInvalidInput", err)
	}
	var typedNilAuth *cloudmemory.CasbinLocalAuthorizer
	if _, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{Handler: fx.handler, Authorizer: typedNilAuth}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("NewLocalHandler(typed nil authorizer) err = %v, want ErrInvalidInput", err)
	}

	// 2. Zero-value LocalHandler and NewCasbinLocalAuthorizer(nil) fail closed with 503.
	var zeroLH cloudmemory.LocalHandler
	w := httptest.NewRecorder()
	zeroLH.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("zero LocalHandler status = %d, want 503", w.Code)
	}

	nilEnfLH, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
		Handler:          fx.handler,
		Authorizer:       cloudmemory.NewCasbinLocalAuthorizer(nil),
		DefaultAccountID: acmeAccountID,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler(NewCasbinLocalAuthorizer(nil)): %v", err)
	}
	ownerReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	ownerReq = ownerReq.WithContext(localapi.WithIdentity(ownerReq.Context(), localapi.Identity{
		Actor: "owner", Transport: botapp.TransportLoopback, IsOwner: true,
	}))
	w = httptest.NewRecorder()
	nilEnfLH.ServeHTTP(w, ownerReq)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("CasbinLocalAuthorizer(nil) status = %d, want 503; body=%s", w.Code, w.Body.String())
	}

	// 3. defaultAccountID fallback is applied BEFORE calling authorizeLocal.
	spy := &spyLocalAuthorizer{allow: true}
	spyLH, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
		Handler:          fx.handler,
		Authorizer:       spy,
		DefaultAccountID: acmeAccountID,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler(spy): %v", err)
	}
	emptyAcctReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	emptyAcctReq = emptyAcctReq.WithContext(localapi.WithIdentity(emptyAcctReq.Context(), localapi.Identity{
		Actor: "owner", AccountID: "", Transport: botapp.TransportLoopback, IsOwner: true,
	}))
	w = httptest.NewRecorder()
	spyLH.ServeHTTP(w, emptyAcctReq)
	if w.Code != http.StatusOK {
		t.Fatalf("spy LocalHandler status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	if len(spy.calls) != 1 || spy.calls[0][1] != acmeAccountID {
		t.Fatalf("expected authorizeLocal called with defaulted dom=%q, got calls=%v", acmeAccountID, spy.calls)
	}

	// 4. X-Hugo-* headers are IGNORED and STRIPPED on non-tunnel transports (loopback/socket).
	casbinLH, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
		Handler:          fx.handler,
		Authorizer:       cloudmemory.NewCasbinLocalAuthorizer(fx.enforcer),
		DefaultAccountID: acmeAccountID,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler(casbin): %v", err)
	}

	// 4a. Unauthenticated loopback request with spoofed X-Hugo-Actor/Scopes/Account -> 401.
	spoofUnauth := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	spoofUnauth.Header.Set(localapi.HeaderActor, "role:owner")
	spoofUnauth.Header.Set(localapi.HeaderScopes, "memory:read,memory:write")
	spoofUnauth.Header.Set(localapi.HeaderAccount, acmeAccountID)
	w = httptest.NewRecorder()
	casbinLH.ServeHTTP(w, spoofUnauth)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("spoofed loopback X-Hugo-* unauth status = %d, want 401; body=%s", w.Code, w.Body.String())
	}

	// 4b. Authenticated loopback owner with spoofed X-Hugo-Account: globex -> headers stripped, stays in acme (200).
	spoofLoopbackOwner := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	spoofLoopbackOwner.Header.Set(localapi.HeaderActor, "role:viewer")
	spoofLoopbackOwner.Header.Set(localapi.HeaderAccount, globexAccountID)
	spoofLoopbackOwner = spoofLoopbackOwner.WithContext(localapi.WithIdentity(spoofLoopbackOwner.Context(), localapi.Identity{
		Actor: "owner", AccountID: acmeAccountID, Transport: botapp.TransportLoopback, IsOwner: true,
	}))
	w = httptest.NewRecorder()
	casbinLH.ServeHTTP(w, spoofLoopbackOwner)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Acme Shared Memory") {
		t.Fatalf("loopback owner with spoofed headers = (%d, %s), want 200 Acme Shared Memory", w.Code, w.Body.String())
	}

	// 4c. Verified TransportTunnel trusts X-Hugo-* headers AND enforces BOTH Casbin AND X-Hugo-Scopes.
	viewerSub := authzenforcer.SubjectForUser(acmeViewerID)
	tunnelViewerWrite := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
		strings.NewReader(`{"path":"shared/MEMORY.md","content":"bypass","base_rev":1}`))
	tunnelViewerWrite.Header.Set("Content-Type", "application/json")
	tunnelViewerWrite.Header.Set(localapi.HeaderActor, viewerSub)
	tunnelViewerWrite.Header.Set(localapi.HeaderScopes, "memory:write") // spoofed scope; Casbin viewer has no memory:write!
	tunnelViewerWrite.Header.Set(localapi.HeaderAccount, acmeAccountID)
	tunnelViewerWrite = tunnelViewerWrite.WithContext(botapp.WithTransport(tunnelViewerWrite.Context(), botapp.TransportTunnel))
	w = httptest.NewRecorder()
	casbinLH.ServeHTTP(w, tunnelViewerWrite)
	if w.Code != http.StatusForbidden {
		t.Fatalf("tunnel viewer with memory:write scope must be denied by Casbin -> got %d, want 403; body=%s", w.Code, w.Body.String())
	}

	// Verified TransportTunnel with Casbin member + memory:write scope succeeds.
	memberSub := authzenforcer.SubjectForUser(acmeMemberID)
	tunnelMemberWrite := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
		strings.NewReader(`{"path":"shared/MEMORY.md","content":"# Tunnel Member Update\n","base_rev":1}`))
	tunnelMemberWrite.Header.Set("Content-Type", "application/json")
	tunnelMemberWrite.Header.Set(localapi.HeaderActor, memberSub)
	tunnelMemberWrite.Header.Set(localapi.HeaderScopes, "memory:write")
	tunnelMemberWrite.Header.Set(localapi.HeaderAccount, acmeAccountID)
	tunnelMemberWrite = tunnelMemberWrite.WithContext(botapp.WithTransport(tunnelMemberWrite.Context(), botapp.TransportTunnel))
	w = httptest.NewRecorder()
	casbinLH.ServeHTTP(w, tunnelMemberWrite)
	if w.Code != http.StatusOK {
		t.Fatalf("tunnel member with memory:write scope = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	// 5. WireHugod end-to-end HTTP check: real Casbin enforcer allows local install owner and denies tunnel viewer write.
	ba, err := botapp.New(context.Background(), botapp.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{cloudmemory.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New(WireHugod): %v", err)
	}
	t.Cleanup(func() { _ = ba.Close(context.Background()) })

	hugodRead := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	hugodRead.Header.Set("Authorization", "Bearer "+ba.InstallToken())
	w = httptest.NewRecorder()
	ba.Router().ServeHTTP(w, hugodRead)
	if w.Code != http.StatusOK {
		t.Fatalf("WireHugod loopback GET /api/v1/memory/shared = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	hugodTunnelDeny := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
		strings.NewReader(`{"path":"shared/MEMORY.md","content":"nope","base_rev":0}`))
	hugodTunnelDeny.Header.Set("Content-Type", "application/json")
	hugodTunnelDeny.Header.Set("Authorization", "Bearer "+ba.InstallToken())
	hugodTunnelDeny.Header.Set(localapi.HeaderActor, "role:viewer")
	hugodTunnelDeny.Header.Set(localapi.HeaderScopes, "memory:write")
	hugodTunnelDeny = hugodTunnelDeny.WithContext(botapp.WithTransport(hugodTunnelDeny.Context(), botapp.TransportTunnel))
	w = httptest.NewRecorder()
	ba.Router().ServeHTTP(w, hugodTunnelDeny)
	if w.Code != http.StatusForbidden {
		t.Fatalf("WireHugod tunnel viewer PUT /api/v1/memory/shared = %d, want 403; body=%s", w.Code, w.Body.String())
	}
}

// TestBugbot3_IdempotencyScopedPerPrincipalAfterCasbin verifies Defect 3:
// Casbin runs BEFORE idempotency lookup, and Idempotency-Key is strictly scoped by
// (accountID, principal.Subject, method, path, key) so same-tenant principals never
// replay or collide on one another's keys.
func TestBugbot3_IdempotencyScopedPerPrincipalAfterCasbin(t *testing.T) {
	fx := newTestFixture(t)

	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}
	memberPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeMemberID), UserID: acmeMemberID, AccountID: acmeAccountID,
	}
	viewerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeViewerID), UserID: acmeViewerID, AccountID: acmeAccountID,
	}

	const sharedKey = "same-tenant-shared-key-001"
	doDirectWrite := func(p authzenforcer.Principal, body, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		if key != "" {
			r.Header.Set(httpx.HeaderIdempotencyKey, key)
		}
		r = r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), p))
		rec := httptest.NewRecorder()
		fx.handler.WriteMemoryFile(rec, r, atlasBotID, gen.WriteMemoryFileParams{})
		return rec
	}

	// 1. Owner writes rev 1 with sharedKey -> 200.
	ownerBody := `{"path":"memory/scoped.md","content":"owner v1","base_rev":0}`
	w := doDirectWrite(ownerPrincipal, ownerBody, sharedKey)
	if w.Code != http.StatusOK {
		t.Fatalf("owner write status = %d, want 200; body=%s", w.Code, w.Body.String())
	}

	// 2. Unauthorized viewer in the SAME tenant with the EXACT same Idempotency-Key & body -> 403 (never replays owner's 200!).
	w = doDirectWrite(viewerPrincipal, ownerBody, sharedKey)
	if w.Code != http.StatusForbidden {
		t.Fatalf("viewer same Idempotency-Key status = %d, want 403; body=%s", w.Code, w.Body.String())
	}

	// 3. Authorized member in the SAME tenant using the SAME Idempotency-Key with a new body -> 200 (no 409 collision, no owner replay!).
	memberBody := `{"path":"memory/scoped.md","content":"member v2","base_rev":1}`
	w = doDirectWrite(memberPrincipal, memberBody, sharedKey)
	if w.Code != http.StatusOK {
		t.Fatalf("member same Idempotency-Key status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var memberFile gen.MemoryFile
	if err := json.Unmarshal(w.Body.Bytes(), &memberFile); err != nil || memberFile.Rev != 2 || memberFile.Content != "member v2" {
		t.Fatalf("expected member rev=2 content='member v2', got %+v err=%v", memberFile, err)
	}

	// 4. Owner replaying their own key with original body gets their original rev=1 response (not member's rev=2!).
	w = doDirectWrite(ownerPrincipal, ownerBody, sharedKey)
	if w.Code != http.StatusOK {
		t.Fatalf("owner replay status = %d, want 200; body=%s", w.Code, w.Body.String())
	}
	var ownerReplay gen.MemoryFile
	if err := json.Unmarshal(w.Body.Bytes(), &ownerReplay); err != nil || ownerReplay.Rev != 1 || ownerReplay.Content != "owner v1" {
		t.Fatalf("expected owner replay rev=1 content='owner v1', got %+v err=%v", ownerReplay, err)
	}

	// 5. Owner reusing their own key with a DIFFERENT body on the same path -> 409 idempotency_key_reuse.
	w = doDirectWrite(ownerPrincipal, `{"path":"memory/scoped.md","content":"different","base_rev":2}`, sharedKey)
	if w.Code != http.StatusConflict || decodeProblem(t, w.Body.Bytes())["code"] != httpx.CodeIdempotencyKeyReuse {
		t.Fatalf("owner reuse different body = (%d, %s), want 409 idempotency_key_reuse", w.Code, w.Body.String())
	}

	// 6. Owner using the same Idempotency-Key on a DIFFERENT path (/api/v1/memory/shared) -> 200 (path-scoped!).
	sharedReq := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
		strings.NewReader(`{"path":"shared/MEMORY.md","content":"shared with same key","base_rev":1}`))
	sharedReq.Header.Set("Content-Type", "application/json")
	sharedReq.Header.Set(httpx.HeaderIdempotencyKey, sharedKey)
	sharedReq = sharedReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(sharedReq.Context(), acmeAccountID), ownerPrincipal))
	rec := httptest.NewRecorder()
	fx.handler.PutSharedMemory(rec, sharedReq, gen.PutSharedMemoryParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("owner same key on different path status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	// 7. Whitespace-only Idempotency-Key -> 400 invalid_request with pointer /header/Idempotency-Key.
	w = doDirectWrite(ownerPrincipal, `{"path":"memory/ws.md","content":"x","base_rev":0}`, "   ")
	if w.Code != http.StatusBadRequest || decodeProblem(t, w.Body.Bytes())["pointer"] != "/header/Idempotency-Key" {
		t.Fatalf("whitespace Idempotency-Key = (%d, %s), want 400 /header/Idempotency-Key", w.Code, w.Body.String())
	}
}

// TestBugbot4_ResolveBotDevicesLeaseValidityPairedComputerNoBroadcast verifies Defect 4:
// Expired/released/zero-fence/revoked leases are ignored, paired bot.ComputerID ->
// computer.DeviceID is resolved strictly without broadcast, single-bot commands are never
// broadcast across multi-device accounts, and PutSharedMemory still fans out to all active devices.
func TestBugbot4_ResolveBotDevicesLeaseValidityPairedComputerNoBroadcast(t *testing.T) {
	fx := newTestFixture(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	fixedNow := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	compStore, err := computers.NewStore(fx.coreStore.DB(), computers.DialectSQLite)
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}

	const (
		dev2ID   = "01J00000000000000000DEVAC2"
		devRevID = "01J00000000000000000DEVREV"
		comp1ID  = "01J00000000000000000CMP001"
		compRev  = "01J00000000000000000CMPREV"
	)
	revTime := fixedNow.Add(-time.Hour)
	_ = fx.devStore.Devices.Put(acmeCtx, devices.Device{
		ID: dev2ID, AccountID: acmeAccountID, Name: "acme-second",
		Kind: devices.DeviceKindDesktop, PublicKey: []byte("11111111111111111111111111111111"), CreatedAt: fixedNow,
	})
	_ = fx.devStore.Devices.Put(acmeCtx, devices.Device{
		ID: devRevID, AccountID: acmeAccountID, Name: "acme-revoked",
		Kind: devices.DeviceKindDesktop, PublicKey: []byte("22222222222222222222222222222222"), RevokedAt: &revTime, CreatedAt: fixedNow,
	})
	dev2Ptr := dev2ID
	devRevPtr := devRevID
	_ = compStore.Computers().Put(acmeCtx, computers.Computer{
		ID: comp1ID, AccountID: acmeAccountID, Name: "comp-1", Provider: "local", Size: "s", State: "running", Role: "companion",
		DeviceID: &dev2Ptr, CreatedAt: fixedNow,
	})
	_ = compStore.Computers().Put(acmeCtx, computers.Computer{
		ID: compRev, AccountID: acmeAccountID, Name: "comp-rev", Provider: "local", Size: "s", State: "running", Role: "companion",
		DeviceID: &devRevPtr, CreatedAt: fixedNow,
	})

	h, err := cloudmemory.NewHandler(cloudmemory.Config{
		Bots:        fx.botsStore.Bots(),
		MemoryFiles: fx.botsStore.MemoryFiles(),
		Journal:     fx.botsStore.MemoryJournal(),
		Tx:          fx.botsStore,
		DB:          fx.coreStore.DB(),
		BotLeases:   fx.devStore.BotLeases,
		Devices:     fx.devStore.Devices,
		Computers:   compStore.Computers(),
		Enforcer:    fx.enforcer,
		Auditor:     fx.auditor,
		Clock:       fixedClock{now: fixedNow},
		Logger:      fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}
	countCmds := func(devID string) int {
		list, err := fx.devStore.Commands.ListPending(acmeCtx, devID, 100)
		if err != nil {
			t.Fatalf("ListPending(%s): %v", devID, err)
		}
		return len(list)
	}
	writeBotFile := func(botID, path, content string, baseRev int64) {
		t.Helper()
		payload, _ := json.Marshal(map[string]any{"path": path, "content": content, "base_rev": baseRev})
		r := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+botID+"/memory/file", bytes.NewReader(payload))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
		rec := httptest.NewRecorder()
		h.WriteMemoryFile(rec, r, botID, gen.WriteMemoryFileParams{})
		if rec.Code != http.StatusOK {
			t.Fatalf("writeBotFile(%s, %s) = %d; body=%s", botID, path, rec.Code, rec.Body.String())
		}
	}

	// 1. Expired lease (ExpiresAt <= now) without ComputerID -> 0 commands enqueued anywhere!
	_ = fx.devStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: atlasBotID, AccountID: acmeAccountID, DeviceID: acmeDeviceID,
		Fence: 2, ExpiresAt: fixedNow.Add(-time.Second),
	})
	writeBotFile(atlasBotID, "memory/lease-expired.md", "v1", 0)
	if countCmds(acmeDeviceID) != 0 || countCmds(dev2ID) != 0 || countCmds(devRevID) != 0 {
		t.Fatalf("expired lease must enqueue 0 commands; got dev1=%d dev2=%d rev=%d",
			countCmds(acmeDeviceID), countCmds(dev2ID), countCmds(devRevID))
	}

	// 2. Released Unix-epoch sentinel lease (1970-01-01) -> 0 commands enqueued!
	_ = fx.devStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: atlasBotID, AccountID: acmeAccountID, DeviceID: acmeDeviceID,
		Fence: 3, ExpiresAt: time.Unix(0, 0).UTC(),
	})
	writeBotFile(atlasBotID, "memory/lease-released.md", "v1", 0)
	if countCmds(acmeDeviceID) != 0 || countCmds(dev2ID) != 0 {
		t.Fatalf("released sentinel lease must enqueue 0 commands; got dev1=%d dev2=%d",
			countCmds(acmeDeviceID), countCmds(dev2ID))
	}

	// 3. Active lease pointing at a REVOKED device -> 0 commands enqueued!
	_ = fx.devStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: atlasBotID, AccountID: acmeAccountID, DeviceID: devRevID,
		Fence: 4, ExpiresAt: fixedNow.Add(time.Hour),
	})
	writeBotFile(atlasBotID, "memory/lease-revoked.md", "v1", 0)
	if countCmds(acmeDeviceID) != 0 || countCmds(dev2ID) != 0 || countCmds(devRevID) != 0 {
		t.Fatalf("revoked leased device must enqueue 0 commands; got dev1=%d dev2=%d rev=%d",
			countCmds(acmeDeviceID), countCmds(dev2ID), countCmds(devRevID))
	}

	// 4. Expired lease + paired ComputerID -> routes STRICTLY to paired computer's unrevoked device (dev2ID only!).
	_ = fx.devStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID: atlasBotID, AccountID: acmeAccountID, DeviceID: acmeDeviceID,
		Fence: 5, ExpiresAt: time.Unix(0, 0).UTC(),
	})
	atlasBot, _ := fx.botsStore.Bots().Get(acmeCtx, atlasBotID)
	comp1Ptr := comp1ID
	atlasBot.ComputerID = &comp1Ptr
	if err := fx.botsStore.Bots().Put(acmeCtx, atlasBot); err != nil {
		t.Fatalf("pair atlasBot to comp1: %v", err)
	}
	writeBotFile(atlasBotID, "memory/paired-comp.md", "v1", 0)
	if countCmds(dev2ID) != 1 || countCmds(acmeDeviceID) != 0 {
		t.Fatalf("paired computer must route ONLY to dev2ID; got dev1=%d dev2=%d",
			countCmds(acmeDeviceID), countCmds(dev2ID))
	}

	// 5. Paired ComputerID whose device is REVOKED -> 0 commands (never leaks to acmeDeviceID!).
	compRevPtr := compRev
	atlasBot.ComputerID = &compRevPtr
	_ = fx.botsStore.Bots().Put(acmeCtx, atlasBot)
	writeBotFile(atlasBotID, "memory/paired-revoked.md", "v1", 0)
	if countCmds(dev2ID) != 1 || countCmds(acmeDeviceID) != 0 || countCmds(devRevID) != 0 {
		t.Fatalf("revoked paired computer must enqueue 0 new commands; got dev1=%d dev2=%d rev=%d",
			countCmds(acmeDeviceID), countCmds(dev2ID), countCmds(devRevID))
	}

	// 6. Unpaired bot with NO lease on multi-device account -> NEVER broadcasts single-bot write!
	writeBotFile(quietBotID, "SOUL.md", "# Quiet Soul Updated\n", 1)
	if countCmds(acmeDeviceID) != 0 || countCmds(dev2ID) != 1 {
		t.Fatalf("unpaired bot must NOT broadcast across account devices; got dev1=%d dev2=%d",
			countCmds(acmeDeviceID), countCmds(dev2ID))
	}

	// 7. Account-wide PutSharedMemory STILL fans out to ALL active unrevoked devices (dev1 + dev2, NOT devRevID!).
	sharedReq := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
		strings.NewReader(`{"path":"shared/MEMORY.md","content":"# Broadcast Shared\n","base_rev":1}`))
	sharedReq.Header.Set("Content-Type", "application/json")
	sharedReq = sharedReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(sharedReq.Context(), acmeAccountID), ownerPrincipal))
	rec := httptest.NewRecorder()
	h.PutSharedMemory(rec, sharedReq, gen.PutSharedMemoryParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("PutSharedMemory = %d; body=%s", rec.Code, rec.Body.String())
	}
	if countCmds(acmeDeviceID) != 1 || countCmds(dev2ID) != 2 || countCmds(devRevID) != 0 {
		t.Fatalf("PutSharedMemory must fan out to all active devices (dev1=1, dev2=2, rev=0); got dev1=%d dev2=%d rev=%d",
			countCmds(acmeDeviceID), countCmds(dev2ID), countCmds(devRevID))
	}

	// 8. Single-bot, single-device account with NO lease and NO ComputerID -> resolves lone host device (globex has 1 bot, 1 device, 0 leases).
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	globexPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(globexOwnerID), UserID: globexOwnerID, AccountID: globexAccountID,
	}
	gReq := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+globexBotID+"/memory/file",
		strings.NewReader(`{"path":"memory/solo.md","content":"solo host","base_rev":0}`))
	gReq.Header.Set("Content-Type", "application/json")
	gReq = gReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(gReq.Context(), globexAccountID), globexPrincipal))
	rec = httptest.NewRecorder()
	h.WriteMemoryFile(rec, gReq, globexBotID, gen.WriteMemoryFileParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("single-bot host write = %d; body=%s", rec.Code, rec.Body.String())
	}
	gCmds, err := fx.devStore.Commands.ListPending(globexCtx, globexDeviceID, 10)
	if err != nil || len(gCmds) != 1 {
		t.Fatalf("single-bot host expected 1 queued command on globexDeviceID, got len=%d err=%v", len(gCmds), err)
	}
}

// TestBugbot5_ScrubTextPreservesSecretPlaceholdersAndApplierReplay verifies Defect 5:
// scrubText preserves [secret:<name>], {{secret:<name>}}, and [REDACTED:secret:<name>]
// placeholders without mangling them into [secret:[REDACTED]], while still scrubbing real
// secrets, and bot-side applier idempotent replay matches cleanly.
func TestBugbot5_ScrubTextPreservesSecretPlaceholdersAndApplierReplay(t *testing.T) {
	fx := newTestFixture(t)
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	const namedSecretVal = "crm-super-live-secret-99887766"
	fileStore, err := memstore.New(memstore.Config{
		Tx:          fx.botsStore,
		MemoryFiles: fx.botsStore.MemoryFiles(),
		Journal:     fx.botsStore.MemoryJournal(),
		BotRepo:     fx.botsStore.Bots(),
		Secrets: []contextasm.NamedSecret{
			{Name: "crm_key", Value: namedSecretVal},
		},
	})
	if err != nil {
		t.Fatalf("memstore.New(with NamedSecret): %v", err)
	}

	h, err := cloudmemory.NewHandler(cloudmemory.Config{
		Store:       fileStore,
		Bots:        fx.botsStore.Bots(),
		MemoryFiles: fx.botsStore.MemoryFiles(),
		Journal:     fx.botsStore.MemoryJournal(),
		Tx:          fx.botsStore,
		Commands:    newTestCommandAdapter(fx.devStore.Commands),
		BotLeases:   fx.devStore.BotLeases,
		Devices:     fx.devStore.Devices,
		Enforcer:    fx.enforcer,
		Logger:      fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}
	inputContent := "CRM uses " + namedSecretVal +
		"\nKeep [secret:crm_key]" +
		"\nRaw api_key=sk-1234567890abcdef1234567890" +
		"\nx-api-key: rawhdrvalue999\n"
	bodyBytes, _ := json.Marshal(map[string]any{
		"path":     "memory/placeholders.md",
		"content":  inputContent,
		"base_rev": 0,
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file", bytes.NewReader(bodyBytes))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
	rec := httptest.NewRecorder()
	h.WriteMemoryFile(rec, req, atlasBotID, gen.WriteMemoryFileParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("WriteMemoryFile = %d; body=%s", rec.Code, rec.Body.String())
	}

	var wrote gen.MemoryFile
	if err := json.Unmarshal(rec.Body.Bytes(), &wrote); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if strings.Contains(wrote.Content, namedSecretVal) || strings.Contains(wrote.Content, "sk-1234567890") || strings.Contains(wrote.Content, "rawhdrvalue999") {
		t.Fatalf("real secret leaked in response content: %q", wrote.Content)
	}
	if strings.Contains(wrote.Content, "[secret:[REDACTED]]") {
		t.Fatalf("placeholder was mangled into [secret:[REDACTED]]: %q", wrote.Content)
	}
	if strings.Count(wrote.Content, "[secret:crm_key]") != 2 {
		t.Fatalf("expected 2 intact [secret:crm_key] placeholders, got: %q", wrote.Content)
	}

	// ReadMemoryFile also preserves [secret:crm_key] verbatim.
	readReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/file?path=memory/placeholders.md", nil)
	readReq = readReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(readReq.Context(), acmeAccountID), ownerPrincipal))
	p := "memory/placeholders.md"
	rec = httptest.NewRecorder()
	h.ReadMemoryFile(rec, readReq, atlasBotID, gen.ReadMemoryFileParams{Path: &p})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "[secret:crm_key]") || strings.Contains(rec.Body.String(), "[secret:[REDACTED]]") {
		t.Fatalf("ReadMemoryFile mangled placeholder: (%d, %s)", rec.Code, rec.Body.String())
	}

	// Verify handlers.go's scrubText aligns strictly with memstore.FileStore:
	// [secret:<name>] and [REDACTED] are preserved verbatim while raw inline
	// secrets (and non-bracket forms like {{secret:...}}) are redacted identically.
	allContent := "A=[secret:crm_key] B=[REDACTED] C={{secret:stripe_key}} D=[REDACTED:secret:openai_key] raw_secret=supersecretval99"
	wantAll := "A=[secret:crm_key] B=[REDACTED] C={{secret:[REDACTED]}} D=[REDACTED:secret:[REDACTED]] raw_secret=[REDACTED]"
	_ = fx.botsStore.MemoryFiles().Put(acmeCtx, bots.MemoryFile{
		AccountID: acmeAccountID,
		BotID:     atlasBotID,
		Path:      "memory/all-placeholders.md",
		Content:   allContent,
		Rev:       1,
		UpdatedAt: time.Now().UTC(),
	})
	_ = fx.botsStore.MemoryJournal().Put(acmeCtx, bots.MemoryJournal{
		ID:        "01J00000000000000000JRNPLC",
		AccountID: acmeAccountID,
		BotID:     atlasBotID,
		Path:      "memory/all-placeholders.md",
		After:     &allContent,
		Actor:     "person:" + acmeOwnerID,
		CreatedAt: time.Now().UTC(),
	})

	listReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory", nil)
	listReq = listReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(listReq.Context(), acmeAccountID), ownerPrincipal))
	rec = httptest.NewRecorder()
	h.ListMemoryFiles(rec, listReq, atlasBotID, gen.ListMemoryFilesParams{})
	if rec.Code != http.StatusOK {
		t.Fatalf("ListMemoryFiles = %d; body=%s", rec.Code, rec.Body.String())
	}
	var listResp struct {
		Items []gen.MemoryFile `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	foundAll := false
	for _, it := range listResp.Items {
		if it.Path == "memory/all-placeholders.md" {
			foundAll = true
			if it.Content != wantAll {
				t.Fatalf("ListMemoryFiles all-placeholders content = %q, want %q", it.Content, wantAll)
			}
		}
	}
	if !foundAll {
		t.Fatalf("expected memory/all-placeholders.md in ListMemoryFiles response")
	}

	jPath := "memory/all-placeholders.md"
	jReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/journal?path="+jPath, nil)
	jReq = jReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(jReq.Context(), acmeAccountID), ownerPrincipal))
	rec = httptest.NewRecorder()
	h.ListMemoryJournal(rec, jReq, atlasBotID, gen.ListMemoryJournalParams{Path: &jPath})
	if rec.Code != http.StatusOK {
		t.Fatalf("ListMemoryJournal = %d; body=%s", rec.Code, rec.Body.String())
	}
	var jResp struct {
		Items []gen.MemoryJournalEntry `json:"items"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &jResp)
	if len(jResp.Items) != 1 || jResp.Items[0].After == nil || *jResp.Items[0].After != wantAll {
		t.Fatalf("ListMemoryJournal all-placeholders = %+v, want After=%q", jResp.Items, wantAll)
	}

	// Bot-side applier applies & idempotently replays MemoryWriteCommand containing [secret:crm_key]!
	queued, err := fx.devStore.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
	if err != nil || len(queued) != 1 {
		t.Fatalf("expected 1 queued command, got len=%d err=%v", len(queued), err)
	}
	botDBPath := filepath.Join(t.TempDir(), "bot_placeholders.db")
	botRunner, err := migrate.OpenBot(ctx, botDBPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	_, _ = botRunner.Up(ctx)
	_ = botRunner.Close()
	botCore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: botDBPath})
	if err != nil {
		t.Fatalf("corestore.Open(bot): %v", err)
	}
	t.Cleanup(func() { _ = botCore.Close() })
	botBots, _ := bots.New(botCore.DB(), bots.DialectSQLite)
	_ = botBots.Bots().Put(acmeCtx, bots.Bot{ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas", Placement: "local", ApprovalMode: "supervised", MemoryOn: true, CreatedAt: fx.now})
	botFileStore, _ := memstore.New(memstore.Config{
		Tx: botBots, MemoryFiles: botBots.MemoryFiles(), Journal: botBots.MemoryJournal(), BotRepo: botBots.Bots(),
	})
	reg := newFakeApplierRegistry()
	if err := cloudmemory.RegisterAppliers(reg, botFileStore, fx.logger); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	// First apply + idempotent replay must BOTH succeed without revision_conflict!
	for attempt := 1; attempt <= 2; attempt++ {
		res, dispErr := reg.Dispatch(ctx, queued[0].ToPortCommand())
		if dispErr != nil || res.Rejected {
			t.Fatalf("applier attempt %d failed: res=%+v err=%v", attempt, res, dispErr)
		}
	}
	applied, err := botFileStore.ReadFile(acmeCtx, atlasBotID, "memory/placeholders.md")
	if err != nil || strings.Count(applied.Content, "[secret:crm_key]") != 2 {
		t.Fatalf("bot applied content = (%+v, %v), want 2 [secret:crm_key] placeholders", applied, err)
	}
}

// TestBugbot6_AtomicCommandEnqueueRollbackAndRetry verifies Defect 6:
// Memory write/undo and command enqueue execute atomically (via shared SQL tx when DB is
// wired, or compensating rollback when a custom Commands fake fails), so retrying with the
// same base_rev + Idempotency-Key succeeds with 200 instead of hitting a spurious 409 conflict.
func TestBugbot6_AtomicCommandEnqueueRollbackAndRetry(t *testing.T) {
	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}

	// Subtest A: Shared SQL transaction rollback when INSERT INTO commands fails.
	t.Run("shared_sql_tx_rollback_and_retry", func(t *testing.T) {
		fx := newTestFixture(t)
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

		h, err := cloudmemory.NewHandler(cloudmemory.Config{
			Bots:        fx.botsStore.Bots(),
			MemoryFiles: fx.botsStore.MemoryFiles(),
			Journal:     fx.botsStore.MemoryJournal(),
			Tx:          fx.botsStore,
			DB:          fx.coreStore.DB(),
			Enforcer:    fx.enforcer,
			Logger:      fx.logger,
		})
		if err != nil {
			t.Fatalf("NewHandler(with DB): %v", err)
		}

		// Install SQLite trigger forcing commands INSERT to fail mid-transaction.
		if err := fx.coreStore.DB().Exec(`CREATE TRIGGER fail_cmd_insert BEFORE INSERT ON commands BEGIN SELECT RAISE(ABORT, 'simulated enqueue failure'); END;`).Error; err != nil {
			t.Fatalf("create trigger: %v", err)
		}

		const idemKey = "atomic-sql-write-1"
		writeBody := `{"path":"memory/atomic-sql.md","content":"atomic v1","base_rev":0}`
		doWrite := func() *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file", strings.NewReader(writeBody))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
			r = r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
			rec := httptest.NewRecorder()
			h.WriteMemoryFile(rec, r, atlasBotID, gen.WriteMemoryFileParams{})
			return rec
		}

		rec := doWrite()
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on failed SQL enqueue, got %d; body=%s", rec.Code, rec.Body.String())
		}
		if _, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "memory/atomic-sql.md")); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected memory_files row rolled back, got err=%v", err)
		}
		jPage, _ := fx.botsStore.MemoryJournal().ListByBotPath(acmeCtx, atlasBotID, "memory/atomic-sql.md", ports.ListOpts{Limit: 10})
		if len(jPage.Items) != 0 {
			t.Fatalf("expected 0 journal rows after tx rollback, got %d", len(jPage.Items))
		}

		// Drop trigger and retry the EXACT same request (base_rev=0 + same Idempotency-Key) -> 200 OK!
		if err := fx.coreStore.DB().Exec(`DROP TRIGGER fail_cmd_insert;`).Error; err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
		rec = doWrite()
		if rec.Code != http.StatusOK {
			t.Fatalf("retry after SQL rollback = %d, want 200 (no spurious 409!); body=%s", rec.Code, rec.Body.String())
		}
		cmds, _ := fx.devStore.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
		if len(cmds) != 1 || cmds[0].Type != cloudmemory.CommandTypeMemoryWrite {
			t.Fatalf("expected 1 queued memory.write command after retry, got %+v", cmds)
		}
	})

	// Subtest B: Compensating rollback with injected flaky ports.Commands on write, undo, and shared write.
	t.Run("compensating_rollback_on_flaky_commands", func(t *testing.T) {
		fx := newTestFixture(t)
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

		flaky := &flakyCommands{delegate: newTestCommandAdapter(fx.devStore.Commands)}
		h, err := cloudmemory.NewHandler(cloudmemory.Config{
			Bots:        fx.botsStore.Bots(),
			MemoryFiles: fx.botsStore.MemoryFiles(),
			Journal:     fx.botsStore.MemoryJournal(),
			Tx:          fx.botsStore,
			Commands:    flaky,
			BotLeases:   fx.devStore.BotLeases,
			Devices:     fx.devStore.Devices,
			Enforcer:    fx.enforcer,
			Logger:      fx.logger,
		})
		if err != nil {
			t.Fatalf("NewHandler(flaky): %v", err)
		}

		// 1. WriteMemoryFile (update existing rev=1 -> rev=2): first fails, rollback restores rev=1, retry succeeds 200!
		flaky.failRemaining.Store(1)
		writeReq := func() *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
				strings.NewReader(`{"path":"MEMORY.md","content":"updated after retry","base_rev":1}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set(httpx.HeaderIdempotencyKey, "flaky-write-1")
			r = r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
			rec := httptest.NewRecorder()
			h.WriteMemoryFile(rec, r, atlasBotID, gen.WriteMemoryFileParams{})
			return rec
		}
		if rec := writeReq(); rec.Code < 500 {
			t.Fatalf("first flaky write = %d, want 5xx", rec.Code)
		}
		cur, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "MEMORY.md"))
		if err != nil || cur.Rev != 1 {
			t.Fatalf("expected MEMORY.md rolled back to rev=1, got (%+v, %v)", cur, err)
		}
		if rec := writeReq(); rec.Code != http.StatusOK {
			t.Fatalf("retry flaky write = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 2. UndoMemoryChange: first fails, rollback restores rev=2, retry succeeds 200!
		jPage, _ := fx.botsStore.MemoryJournal().ListByBotPath(acmeCtx, atlasBotID, "MEMORY.md", ports.ListOpts{Limit: 10})
		latestJID := jPage.Items[0].ID
		flaky.failRemaining.Store(1)
		undoReq := func() *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/memory/undo",
				strings.NewReader(fmt.Sprintf(`{"journal_id":%q}`, latestJID)))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set(httpx.HeaderIdempotencyKey, "flaky-undo-1")
			r = r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
			rec := httptest.NewRecorder()
			h.UndoMemoryChange(rec, r, atlasBotID, gen.UndoMemoryChangeParams{})
			return rec
		}
		if rec := undoReq(); rec.Code < 500 {
			t.Fatalf("first flaky undo = %d, want 5xx", rec.Code)
		}
		cur, _ = fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "MEMORY.md"))
		if cur.Rev != 2 {
			t.Fatalf("expected MEMORY.md rolled back to rev=2 after undo enqueue fail, got rev=%d", cur.Rev)
		}
		if rec := undoReq(); rec.Code != http.StatusOK {
			t.Fatalf("retry flaky undo = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 3. PutSharedMemory: first fails, rollback restores rev=1, retry succeeds 200!
		flaky.failRemaining.Store(1)
		sharedReq := func() *httptest.ResponseRecorder {
			r := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
				strings.NewReader(`{"path":"shared/MEMORY.md","content":"shared after retry","base_rev":1}`))
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set(httpx.HeaderIdempotencyKey, "flaky-shared-1")
			r = r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
			rec := httptest.NewRecorder()
			h.PutSharedMemory(rec, r, gen.PutSharedMemoryParams{})
			return rec
		}
		if rec := sharedReq(); rec.Code < 500 {
			t.Fatalf("first flaky shared write = %d, want 5xx", rec.Code)
		}
		curShared, _ := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(acmeAccountID, "shared/MEMORY.md"))
		if curShared.Rev != 1 {
			t.Fatalf("expected shared/MEMORY.md rolled back to rev=1, got rev=%d", curShared.Rev)
		}
		if rec := sharedReq(); rec.Code != http.StatusOK {
			t.Fatalf("retry flaky shared write = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
	})
}

// TestBugbot7_ReplicatedUndoCreationPaginationAndDiskBootstrapped verifies Defect 7:
// applyReplicatedMemoryUndo reverts file creation (RestoredContent == nil) even when
// a file has > 50 or > 200 revisions (paginated journal lookup) OR was disk-bootstrapped
// with 0 local journal rows, while rejecting revision_conflict if local rev diverged.
func TestBugbot7_ReplicatedUndoCreationPaginationAndDiskBootstrapped(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	now := time.Now().UTC()

	setupBotStore := func(t *testing.T) (*bots.Store, *memstore.FileStore, string) {
		t.Helper()
		dataDir := t.TempDir()
		dbPath := filepath.Join(dataDir, "bot.db")
		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("migrate.OpenBot Up: %v", err)
		}
		_ = runner.Close()
		cStore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
		if err != nil {
			t.Fatalf("corestore.Open: %v", err)
		}
		t.Cleanup(func() { _ = cStore.Close() })
		bStore, err := bots.New(cStore.DB(), bots.DialectSQLite)
		if err != nil {
			t.Fatalf("bots.New: %v", err)
		}
		if err := bStore.Bots().Put(acmeCtx, bots.Bot{
			ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas",
			Placement: "local", ApprovalMode: "supervised", MemoryOn: true, CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed bot: %v", err)
		}
		fs, err := memstore.New(memstore.Config{
			DataDir:          dataDir,
			DefaultAccountID: acmeAccountID,
			Tx:               bStore,
			MemoryFiles:      bStore.MemoryFiles(),
			Journal:          bStore.MemoryJournal(),
			BotRepo:          bStore.Bots(),
		})
		if err != nil {
			t.Fatalf("memstore.New: %v", err)
		}
		return bStore, fs, dataDir
	}

	// Subtest A: 215 revisions (> 50 AND > MaxPageLimit 200!) with WithApplierRepos paginates to creation row.
	t.Run("paginates_past_200_revisions", func(t *testing.T) {
		bStore, fs, dataDir := setupBotStore(t)
		actor := memstore.Actor{Kind: memstore.ActorPerson, ID: acmeOwnerID}
		for rev := int64(0); rev < 215; rev++ {
			if _, err := fs.Write(acmeCtx, atlasBotID, "memory/deep.md", fmt.Sprintf("rev %d", rev+1), rev, actor); err != nil {
				t.Fatalf("write rev %d: %v", rev+1, err)
			}
		}

		reg := newFakeApplierRegistry()
		if err := cloudmemory.RegisterAppliers(
			reg, fs, slog.New(slog.DiscardHandler),
			cloudmemory.WithApplierRepos(bStore.MemoryFiles(), bStore.MemoryJournal(), bStore, dataDir),
		); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		undoPayload, _ := json.Marshal(cloudmemory.MemoryUndoCommand{
			BotID:           atlasBotID,
			JournalID:       "01J00000000000000000CLDJRN", // unknown cloud journal ID
			Path:            "memory/deep.md",
			BaseRev:         215,
			TargetRev:       0,
			RestoredContent: nil,
			HasTargetState:  true,
			Actor:           "person:" + acmeOwnerID,
		})
		res, err := reg.Dispatch(ctx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID,
			Type: cloudmemory.CommandTypeMemoryUndo, Payload: undoPayload,
		})
		if err != nil || res.Rejected {
			t.Fatalf("replicated undo across 215 revisions failed: res=%+v err=%v", res, err)
		}
		if _, readErr := fs.ReadFile(acmeCtx, atlasBotID, "memory/deep.md"); !errors.Is(readErr, memstore.ErrNotFound) {
			t.Fatalf("expected memory/deep.md deleted after creation undo, got err=%v", readErr)
		}
		// Replay is idempotent.
		res, err = reg.Dispatch(ctx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID,
			Type: cloudmemory.CommandTypeMemoryUndo, Payload: undoPayload,
		})
		if err != nil || res.Rejected {
			t.Fatalf("replicated undo idempotent replay failed: res=%+v err=%v", res, err)
		}
	})

	// Subtest B: 60 revisions (> 50) without WithApplierRepos (default 3-arg RegisterAppliers) still succeeds!
	t.Run("over_50_revisions_without_opts", func(t *testing.T) {
		_, fs, _ := setupBotStore(t)
		actor := memstore.Actor{Kind: memstore.ActorPerson, ID: acmeOwnerID}
		for rev := int64(0); rev < 60; rev++ {
			if _, err := fs.Write(acmeCtx, atlasBotID, "memory/sixty.md", fmt.Sprintf("rev %d", rev+1), rev, actor); err != nil {
				t.Fatalf("write rev %d: %v", rev+1, err)
			}
		}

		reg := newFakeApplierRegistry()
		if err := cloudmemory.RegisterAppliers(reg, fs, slog.New(slog.DiscardHandler)); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		undoPayload, _ := json.Marshal(cloudmemory.MemoryUndoCommand{
			BotID:           atlasBotID,
			JournalID:       "01J00000000000000000CLD060",
			Path:            "memory/sixty.md",
			BaseRev:         60,
			TargetRev:       0,
			RestoredContent: nil,
			HasTargetState:  true,
			Actor:           "person:" + acmeOwnerID,
		})
		res, err := reg.Dispatch(ctx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID,
			Type: cloudmemory.CommandTypeMemoryUndo, Payload: undoPayload,
		})
		if err != nil || res.Rejected {
			t.Fatalf("replicated undo across 60 revisions failed: res=%+v err=%v", res, err)
		}
		if _, readErr := fs.ReadFile(acmeCtx, atlasBotID, "memory/sixty.md"); !errors.Is(readErr, memstore.ErrNotFound) {
			t.Fatalf("expected memory/sixty.md deleted, got err=%v", readErr)
		}
	})

	// Subtest C: Disk-bootstrapped file with ZERO local journal entries.
	t.Run("disk_bootstrapped_file_direct_delete_and_conflict_guard", func(t *testing.T) {
		bStore, fs, dataDir := setupBotStore(t)

		// Seed both SQL memory_files row (rev=3, NO journal rows!) and on-disk file.
		diskPath := filepath.Join(dataDir, "bots", atlasBotID, "memory", "bootstrapped.md")
		if err := os.MkdirAll(filepath.Dir(diskPath), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(diskPath, []byte("# Bootstrapped from disk\n"), 0o600); err != nil {
			t.Fatalf("write disk file: %v", err)
		}
		if err := bStore.MemoryFiles().Put(acmeCtx, bots.MemoryFile{
			AccountID: acmeAccountID,
			BotID:     atlasBotID,
			Path:      "memory/bootstrapped.md",
			Content:   "# Bootstrapped from disk\n",
			Rev:       3,
			UpdatedAt: now,
		}); err != nil {
			t.Fatalf("seed memory_files row: %v", err)
		}

		reg := newFakeApplierRegistry()
		if err := cloudmemory.RegisterAppliers(
			reg, fs, slog.New(slog.DiscardHandler),
			cloudmemory.WithApplierRepos(bStore.MemoryFiles(), bStore.MemoryJournal(), bStore, dataDir),
		); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		// Mismatched BaseRev -> rejected with revision_conflict, file stays intact.
		badPayload, _ := json.Marshal(cloudmemory.MemoryUndoCommand{
			BotID:           atlasBotID,
			JournalID:       "01J00000000000000000CLDBST",
			Path:            "memory/bootstrapped.md",
			BaseRev:         99,
			TargetRev:       0,
			RestoredContent: nil,
			HasTargetState:  true,
		})
		res, err := reg.Dispatch(ctx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID,
			Type: cloudmemory.CommandTypeMemoryUndo, Payload: badPayload,
		})
		if err != nil || !res.Rejected || res.Reason != "revision_conflict" {
			t.Fatalf("mismatched BaseRev on bootstrapped file: res=%+v err=%v, want revision_conflict", res, err)
		}

		// Matching BaseRev -> removes SQL row + disk file cleanly without journal_not_found!
		okPayload, _ := json.Marshal(cloudmemory.MemoryUndoCommand{
			BotID:           atlasBotID,
			JournalID:       "01J00000000000000000CLDBST",
			Path:            "memory/bootstrapped.md",
			BaseRev:         3,
			TargetRev:       0,
			RestoredContent: nil,
			HasTargetState:  true,
		})
		res, err = reg.Dispatch(ctx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 2, AccountID: acmeAccountID,
			Type: cloudmemory.CommandTypeMemoryUndo, Payload: okPayload,
		})
		if err != nil || res.Rejected {
			t.Fatalf("matching BaseRev undo on bootstrapped file failed: res=%+v err=%v", res, err)
		}
		if _, readErr := fs.ReadFile(acmeCtx, atlasBotID, "memory/bootstrapped.md"); !errors.Is(readErr, memstore.ErrNotFound) {
			t.Fatalf("expected memory/bootstrapped.md deleted from FileStore, got err=%v", readErr)
		}
		if _, statErr := os.Stat(diskPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected disk file removed, stat err=%v", statErr)
		}
	})
}

// --- Round 2 Bugbot Regression Tests (Items 1–3) ---

type recordingMemorySwitch struct {
	mu      sync.Mutex
	enabled map[string]bool
	calls   int
}

func (s *recordingMemorySwitch) IsMemoryEnabled(_ context.Context, botID string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls++
	if v, ok := s.enabled[botID]; ok {
		return v, nil
	}
	return true, nil
}

type recordingEventSink struct {
	mu     sync.Mutex
	events []string
}

func (s *recordingEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	evType := fmt.Sprintf("%T", req.Event)
	s.events = append(s.events, evType)
	return gen.EventEnvelope{Seq: int64(len(s.events)), Type: evType}, nil
}

type recordingKnowledgeBridge struct {
	mu       sync.Mutex
	synced   []string
	archived []string
}

func (b *recordingKnowledgeBridge) GetEntry(_ context.Context, _ memstore.KnowledgeLayer, _, _ string) (memstore.KnowledgeEntry, error) {
	return memstore.KnowledgeEntry{}, ports.ErrNotFound
}

func (b *recordingKnowledgeBridge) PutEntryIfRev(_ context.Context, entry memstore.KnowledgeEntry, _ int64, _ *string, _ string) (memstore.KnowledgeEntry, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.synced = append(b.synced, entry.Key)
	return entry, nil
}

func (b *recordingKnowledgeBridge) ListRevisions(_ context.Context, _ memstore.KnowledgeLayer, _, _ string) ([]memstore.KnowledgeRevision, error) {
	return nil, nil
}

func (b *recordingKnowledgeBridge) ArchiveEntry(_ context.Context, _ memstore.KnowledgeLayer, _, key string, _ int64, _ *string, _, _, _ string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.archived = append(b.archived, key)
	return nil
}

type tenantAwareSpyAuthorizer struct {
	mu    sync.Mutex
	calls [][4]string
	allow bool
}

func (s *tenantAwareSpyAuthorizer) Can(_ context.Context, sub, dom, obj, act string) (bool, error) {
	s.mu.Lock()
	s.calls = append(s.calls, [4]string{sub, dom, obj, act})
	s.mu.Unlock()
	if dom == authzenforcer.PlatformDomain {
		return false, nil
	}
	return s.allow, nil
}

// TestBugbotR2_1_WireHugodTunneledUsersAndCustomLocalAuthorizer verifies Round 2 Item 1:
// WireHugod serves verified TransportTunnel requests for user subjects (X-Hugo-Actor: user:<id>)
// using cloud-forwarded X-Hugo-Scopes / X-Hugo-Role against Casbin policy.csv (allowing authorized
// reads/writes, denying missing scopes, viewer writes, and cross-tenant escapes), and LocalHandler
// delegates cleanly to custom LocalConfig.Authorizer implementations without downstream mismatch.
func TestBugbotR2_1_WireHugodTunneledUsersAndCustomLocalAuthorizer(t *testing.T) {
	ctx := context.Background()

	t.Run("WireHugod_verified_tunnel_user_requests", func(t *testing.T) {
		ba, err := botapp.New(ctx, botapp.Config{
			DataDir:          t.TempDir(),
			DisableTelemetry: true,
			Registrars:       []func(*botapp.App) error{localapi.Wire, cloudmemory.WireHugod},
		})
		if err != nil {
			t.Fatalf("botapp.New(localapi.Wire, WireHugod): %v", err)
		}
		t.Cleanup(func() { _ = ba.Close(context.Background()) })

		// Seed a local bot under hugod's default account.
		bStore, err := bots.NewFromSQL(ba.Store.DB(), bots.DialectSQLite)
		if err != nil {
			t.Fatalf("bots.NewFromSQL: %v", err)
		}
		defaultCtx := ports.WithAccount(ctx, localapi.DefaultAccountID)
		if err := bStore.Bots().Put(defaultCtx, bots.Bot{
			ID: atlasBotID, AccountID: localapi.DefaultAccountID, Name: "atlas",
			Placement: "local", ApprovalMode: "supervised", MemoryOn: true, CreatedAt: time.Now().UTC(),
		}); err != nil {
			t.Fatalf("seed hugod bot: %v", err)
		}

		doTunnel := func(method, path, body, actor, scopes, role, acct string) *httptest.ResponseRecorder {
			var r io.Reader
			if body != "" {
				r = strings.NewReader(body)
			}
			req := httptest.NewRequest(method, path, r)
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			if actor != "" {
				req.Header.Set(localapi.HeaderActor, actor)
			}
			if scopes != "" {
				req.Header.Set(localapi.HeaderScopes, scopes)
			}
			if role != "" {
				req.Header.Set("X-Hugo-Role", role)
			}
			if acct != "" {
				req.Header.Set(localapi.HeaderAccount, acct)
			}
			req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
			rec := httptest.NewRecorder()
			ba.Router().ServeHTTP(rec, req)
			return rec
		}

		const tunnelUser = "user:01J00000000000000000000003"

		// 1. Tunneled user with memory:read succeeds on bot & shared reads, denied on write & journal.
		if rec := doTunnel(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory", "", tunnelUser, "memory:read", "", ""); rec.Code != http.StatusOK {
			t.Fatalf("tunnel user memory:read listMemoryFiles = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodGet, "/api/v1/memory/shared", "", tunnelUser, "memory:read", "", ""); rec.Code != http.StatusOK {
			t.Fatalf("tunnel user memory:read getSharedMemory = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodPut, "/api/v1/memory/shared", `{"path":"shared/MEMORY.md","content":"blocked","base_rev":0}`, tunnelUser, "memory:read", "", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("tunnel user missing memory:write = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/journal", "", tunnelUser, "memory:read", "", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("tunnel user missing knowledge:read = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}

		// 2. Tunneled user with memory:read memory:write knowledge:read succeeds on writes & journal.
		if rec := doTunnel(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file", `{"path":"MEMORY.md","content":"# Tunnel User Write\n","base_rev":0}`, tunnelUser, "memory:read memory:write", "", ""); rec.Code != http.StatusOK {
			t.Fatalf("tunnel user memory:write bot file = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodPut, "/api/v1/memory/shared", `{"path":"shared/MEMORY.md","content":"# Tunnel Shared\n","base_rev":0}`, tunnelUser, "memory:write", "", ""); rec.Code != http.StatusOK {
			t.Fatalf("tunnel user memory:write shared = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodGet, "/api/v1/bots/"+atlasBotID+"/memory/journal", "", tunnelUser, "knowledge:read", "", ""); rec.Code != http.StatusOK {
			t.Fatalf("tunnel user knowledge:read journal = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 3. Tunneled user with X-Hugo-Role: viewer is allowed read, DENIED write even with memory:write scope!
		if rec := doTunnel(http.MethodGet, "/api/v1/memory/shared", "", tunnelUser, "memory:read", "viewer", ""); rec.Code != http.StatusOK {
			t.Fatalf("tunnel viewer read = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodPut, "/api/v1/memory/shared", `{"path":"shared/MEMORY.md","content":"nope","base_rev":1}`, tunnelUser, "memory:write", "viewer", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("tunnel X-Hugo-Role=viewer write must be denied by Casbin -> got %d, want 403; body=%s", rec.Code, rec.Body.String())
		}

		// 4. Tunneled user with X-Hugo-Role: member + memory:write scope succeeds,
		//    while X-Hugo-Role: member without memory:write scope is still denied!
		if rec := doTunnel(http.MethodPut, "/api/v1/memory/shared", `{"path":"shared/MEMORY.md","content":"# Blocked No Scope\n","base_rev":1}`, tunnelUser, "memory:read", "member", ""); rec.Code != http.StatusForbidden {
			t.Fatalf("tunnel X-Hugo-Role=member without memory:write scope = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodPut, "/api/v1/memory/shared", `{"path":"shared/MEMORY.md","content":"# Member Role Write\n","base_rev":1}`, tunnelUser, "memory:write", "member", ""); rec.Code != http.StatusOK {
			t.Fatalf("tunnel X-Hugo-Role=member write = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// 5. Tunneled user attempting cross-tenant query escape -> 404 (never granted platform "*" domain).
		if rec := doTunnel(http.MethodGet, "/api/v1/memory/shared?account_id=globex", "", tunnelUser, "memory:read", "owner", localapi.DefaultAccountID); rec.Code != http.StatusNotFound {
			t.Fatalf("tunnel cross-tenant escape = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}

		// 6. Loopback caller without install token trying to spoof X-Hugo-Role + X-Hugo-Actor -> 401.
		spoof := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
		spoof.Header.Set(localapi.HeaderActor, tunnelUser)
		spoof.Header.Set("X-Hugo-Role", "owner")
		spoof.Header.Set(localapi.HeaderScopes, "memory:read")
		rec := httptest.NewRecorder()
		ba.Router().ServeHTTP(rec, spoof)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("loopback spoofed X-Hugo-Role without token = %d, want 401; body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("LocalHandler_custom_Authorizer_works_end_to_end_for_non_owner", func(t *testing.T) {
		fx := newTestFixture(t)
		// Note: "user:custom-tunnel-actor" has ZERO g role-binding rows in fx.enforcer!
		customAuth := &tenantAwareSpyAuthorizer{allow: true}
		lh, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
			Handler:          fx.handler,
			Authorizer:       customAuth,
			DefaultAccountID: acmeAccountID,
			Logger:           fx.logger,
		})
		if err != nil {
			t.Fatalf("NewLocalHandler(customAuth): %v", err)
		}

		// Read approved by custom Authorizer succeeds 200 (not rejected by fx.handler's separate enforcer!).
		readReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
		readReq.Header.Set(localapi.HeaderActor, "user:custom-tunnel-actor")
		readReq.Header.Set(localapi.HeaderScopes, "memory:read")
		readReq = readReq.WithContext(botapp.WithTransport(readReq.Context(), botapp.TransportTunnel))
		rec := httptest.NewRecorder()
		lh.ServeHTTP(rec, readReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("custom Authorizer non-owner read = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		if len(customAuth.calls) != 1 || customAuth.calls[0][0] != "user:custom-tunnel-actor" || customAuth.calls[0][1] != acmeAccountID {
			t.Fatalf("expected 1 customAuth call with defaulted acct, got %v", customAuth.calls)
		}

		// Write approved by custom Authorizer + matching scope succeeds 200.
		writeReq := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
			strings.NewReader(`{"path":"shared/MEMORY.md","content":"# Custom Authz Write\n","base_rev":1}`))
		writeReq.Header.Set("Content-Type", "application/json")
		writeReq.Header.Set(localapi.HeaderActor, "user:custom-tunnel-actor")
		writeReq.Header.Set(localapi.HeaderScopes, "memory:write")
		writeReq = writeReq.WithContext(botapp.WithTransport(writeReq.Context(), botapp.TransportTunnel))
		rec = httptest.NewRecorder()
		lh.ServeHTTP(rec, writeReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("custom Authorizer non-owner write = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// Cross-tenant query param STILL fails closed with 404 inside inner Handler.authorizeOperation!
		xtReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared?account_id="+globexAccountID, nil)
		xtReq.Header.Set(localapi.HeaderActor, "user:custom-tunnel-actor")
		xtReq.Header.Set(localapi.HeaderScopes, "memory:read")
		xtReq = xtReq.WithContext(botapp.WithTransport(xtReq.Context(), botapp.TransportTunnel))
		rec = httptest.NewRecorder()
		lh.ServeHTTP(rec, xtReq)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("custom Authorizer cross-tenant query = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}

		// Custom Authorizer deny -> 403.
		customAuth.allow = false
		rec = httptest.NewRecorder()
		lh.ServeHTTP(rec, readReq)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("custom Authorizer deny = %d, want 403; body=%s", rec.Code, rec.Body.String())
		}
	})
}

// TestBugbotR2_2_NonBracketSecretPlaceholdersIdempotentReplay verifies Round 2 Item 2:
// Idempotent applier replay succeeds for bracketed ([secret:foo]), curly-brace ({{secret:foo}}),
// nested redacted ([REDACTED:secret:foo]), and raw-secret payloads across memory.write,
// memory.shared.write, and memory.undo without spurious revision_conflict, while mismatched
// payloads still fail with revision_conflict.
func TestBugbotR2_2_NonBracketSecretPlaceholdersIdempotentReplay(t *testing.T) {
	ctx := context.Background()
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	now := time.Now().UTC()

	dbPath := filepath.Join(t.TempDir(), "r2_replay.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	_, _ = runner.Up(ctx)
	_ = runner.Close()
	cStore, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cStore.Close() })
	bStore, err := bots.New(cStore.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	_ = bStore.Bots().Put(acmeCtx, bots.Bot{
		ID: atlasBotID, AccountID: acmeAccountID, Name: "atlas",
		Placement: "local", ApprovalMode: "supervised", MemoryOn: true, CreatedAt: now,
	})
	fs, err := memstore.New(memstore.Config{
		Tx: bStore, MemoryFiles: bStore.MemoryFiles(), Journal: bStore.MemoryJournal(), BotRepo: bStore.Bots(),
	})
	if err != nil {
		t.Fatalf("memstore.New: %v", err)
	}
	reg := newFakeApplierRegistry()
	if err := cloudmemory.RegisterAppliers(reg, fs, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	cases := []struct {
		name    string
		path    string
		content string
		diff    string
	}{
		{
			name:    "bracket_placeholder",
			path:    "memory/bracket.md",
			content: "Use [secret:crm_key] for CRM.",
			diff:    "Use [secret:other_key] for CRM.",
		},
		{
			name:    "curly_brace_placeholder",
			path:    "memory/curly.md",
			content: "Use {{secret:stripe_key}} for Stripe.",
			diff:    "Use {{secret:stripe_key}} for Billing.",
		},
		{
			name:    "nested_redacted_placeholder",
			path:    "memory/redacted.md",
			content: "Use [REDACTED:secret:openai_key] for OpenAI.",
			diff:    "Use [REDACTED:secret:openai_key] for Anthropic.",
		},
		{
			name:    "raw_inline_and_header_secrets",
			path:    "memory/raw.md",
			content: "api_key=sk-1234567890abcdef1234567890\nx-api-key: rawhdr999\n",
			diff:    "api_key=sk-1234567890abcdef1234567890\nchanged line\n",
		},
	}

	var cseq int64
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cseq++
			payload, _ := json.Marshal(cloudmemory.MemoryWriteCommand{
				BotID: atlasBotID, Path: tc.path, Content: tc.content, BaseRev: 0, Rev: 1, Actor: "person:" + acmeOwnerID,
			})
			cmd := ports.Command{
				DeviceID: acmeDeviceID, CSeq: cseq, AccountID: acmeAccountID,
				Type: cloudmemory.CommandTypeMemoryWrite, Payload: payload,
			}
			// Attempt 1 (apply) + Attempt 2 & 3 (idempotent replays) must all succeed!
			for attempt := 1; attempt <= 3; attempt++ {
				res, err := reg.Dispatch(ctx, cmd)
				if err != nil || res.Rejected {
					t.Fatalf("%s memory.write attempt %d failed: res=%+v err=%v", tc.name, attempt, res, err)
				}
			}

			// Mismatched content at same rev MUST still reject with revision_conflict.
			badPayload, _ := json.Marshal(cloudmemory.MemoryWriteCommand{
				BotID: atlasBotID, Path: tc.path, Content: tc.diff, BaseRev: 0, Rev: 1, Actor: "person:" + acmeOwnerID,
			})
			badRes, err := reg.Dispatch(ctx, ports.Command{
				DeviceID: acmeDeviceID, CSeq: cseq, AccountID: acmeAccountID,
				Type: cloudmemory.CommandTypeMemoryWrite, Payload: badPayload,
			})
			if err != nil || !badRes.Rejected || badRes.Reason != "revision_conflict" {
				t.Fatalf("%s mismatched replay got res=%+v err=%v, want revision_conflict", tc.name, badRes, err)
			}

			// Replicated memory.undo with RestoredContent containing the same placeholder shape replays cleanly.
			restored := tc.content
			undoPayload, _ := json.Marshal(cloudmemory.MemoryUndoCommand{
				BotID: atlasBotID, JournalID: "01J00000000000000000CLDUND", Path: tc.path,
				BaseRev: 1, TargetRev: 2, RestoredContent: &restored, HasTargetState: true, Actor: "person:" + acmeOwnerID,
			})
			undoCmd := ports.Command{
				DeviceID: acmeDeviceID, CSeq: cseq + 100, AccountID: acmeAccountID,
				Type: cloudmemory.CommandTypeMemoryUndo, Payload: undoPayload,
			}
			for attempt := 1; attempt <= 2; attempt++ {
				res, err := reg.Dispatch(ctx, undoCmd)
				if err != nil || res.Rejected {
					t.Fatalf("%s memory.undo attempt %d failed: res=%+v err=%v", tc.name, attempt, res, err)
				}
			}
		})
	}

	// Shared memory write + replay with curly-brace and nested redacted placeholders.
	shPayload, _ := json.Marshal(cloudmemory.SharedMemoryWriteCommand{
		Path: "shared/MEMORY.md", Content: "S1={{secret:stripe_key}} S2=[REDACTED:secret:openai_key] S3=[secret:crm_key]",
		BaseRev: 0, Rev: 1, Actor: "person:" + acmeOwnerID,
	})
	shCmd := ports.Command{
		DeviceID: acmeDeviceID, CSeq: 900, AccountID: acmeAccountID,
		Type: cloudmemory.CommandTypeSharedMemoryWrite, Payload: shPayload,
	}
	for attempt := 1; attempt <= 3; attempt++ {
		res, err := reg.Dispatch(ctx, shCmd)
		if err != nil || res.Rejected {
			t.Fatalf("memory.shared.write attempt %d failed: res=%+v err=%v", attempt, res, err)
		}
	}
}

// TestBugbotR2_3_SharedSQLTxPreservesConfiguredFileStore verifies Round 2 Item 3:
// (a) When Config.Store AND Config.DB are both supplied, Handler invokes Config.Store
// without bypassing its configured Secrets/Scrub/MemorySwitch/Events/Knowledge (while
// still rolling back cleanly on command enqueue failure).
// (b) When Config.StoreConfig AND Config.DB are supplied (Config.Store == nil),
// runInSharedSQLTx copies every non-repo FileStore dependency into the tx-bound store
// and commits/rolls back memory + commands in a single SQL transaction.
func TestBugbotR2_3_SharedSQLTxPreservesConfiguredFileStore(t *testing.T) {
	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}

	t.Run("explicit_Config_Store_with_DB_is_never_bypassed", func(t *testing.T) {
		fx := newTestFixture(t)
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

		sw := &recordingMemorySwitch{enabled: map[string]bool{atlasBotID: false}}
		evSink := &recordingEventSink{}
		kBridge := &recordingKnowledgeBridge{}
		customStore, err := memstore.New(memstore.Config{
			Tx:           fx.botsStore,
			MemoryFiles:  fx.botsStore.MemoryFiles(),
			Journal:      fx.botsStore.MemoryJournal(),
			BotRepo:      fx.botsStore.Bots(),
			MemorySwitch: sw,
			Events:       evSink,
			Knowledge:    kBridge,
			Secrets:      []contextasm.NamedSecret{{Name: "billing_key", Value: "billing-secret-xyz987"}},
			Scrub: func(s string) string {
				return strings.ReplaceAll(s, "INTERNAL_TAG", "[SCRUBBED_TAG]")
			},
		})
		if err != nil {
			t.Fatalf("memstore.New(custom): %v", err)
		}

		h, err := cloudmemory.NewHandler(cloudmemory.Config{
			Store:       customStore,
			Bots:        fx.botsStore.Bots(),
			MemoryFiles: fx.botsStore.MemoryFiles(),
			Journal:     fx.botsStore.MemoryJournal(),
			Tx:          fx.botsStore,
			DB:          fx.coreStore.DB(),
			Enforcer:    fx.enforcer,
			Logger:      fx.logger,
		})
		if err != nil {
			t.Fatalf("NewHandler(Store + DB): %v", err)
		}

		// 1. Custom MemorySwitch disables MEMORY.md even though SQL bots.memory_on=true -> 409!
		r := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
			strings.NewReader(`{"path":"MEMORY.md","content":"blocked by custom switch","base_rev":1}`))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(r.Context(), acmeAccountID), ownerPrincipal))
		rec := httptest.NewRecorder()
		h.WriteMemoryFile(rec, r, atlasBotID, gen.WriteMemoryFileParams{})
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected custom MemorySwitch 409, got %d; body=%s", rec.Code, rec.Body.String())
		}

		// 2. SOUL.md write exercises custom Secrets, Scrub, Events, and Knowledge AND enqueues command!
		soulReq := func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
				strings.NewReader(`{"path":"SOUL.md","content":"Key billing-secret-xyz987 and INTERNAL_TAG","base_rev":1}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(httpx.HeaderIdempotencyKey, "r2-custom-store-1")
			req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
			w := httptest.NewRecorder()
			h.WriteMemoryFile(w, req, atlasBotID, gen.WriteMemoryFileParams{})
			return w
		}

		// First trigger command enqueue failure -> rolls back SOUL.md to rev=1 cleanly!
		if err := fx.coreStore.DB().Exec(`CREATE TRIGGER fail_cmd_r2a BEFORE INSERT ON commands BEGIN SELECT RAISE(ABORT, 'fail'); END;`).Error; err != nil {
			t.Fatalf("create trigger: %v", err)
		}
		if rec = soulReq(); rec.Code < 500 {
			t.Fatalf("expected 5xx on enqueue fail, got %d", rec.Code)
		}
		curSoul, _ := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "SOUL.md"))
		if curSoul.Rev != 1 {
			t.Fatalf("expected SOUL.md rolled back to rev=1, got rev=%d", curSoul.Rev)
		}

		// Drop trigger and retry with same base_rev=1 + Idempotency-Key -> 200 with custom scrubbing preserved!
		if err := fx.coreStore.DB().Exec(`DROP TRIGGER fail_cmd_r2a;`).Error; err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
		rec = soulReq()
		if rec.Code != http.StatusOK {
			t.Fatalf("retry SOUL.md with custom Store = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var out gen.MemoryFile
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Content != "Key [secret:billing_key] and [SCRUBBED_TAG]" {
			t.Fatalf("custom Store Secrets/Scrub dropped: got %q", out.Content)
		}
		if len(evSink.events) == 0 || len(kBridge.synced) == 0 {
			t.Fatalf("expected custom Events (%d) and Knowledge (%d) invoked", len(evSink.events), len(kBridge.synced))
		}
	})

	t.Run("StoreConfig_with_DB_preserves_all_deps_inside_shared_SQL_tx", func(t *testing.T) {
		fx := newTestFixture(t)
		acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

		sw := &recordingMemorySwitch{enabled: map[string]bool{atlasBotID: true}}
		evSink := &recordingEventSink{}
		kBridge := &recordingKnowledgeBridge{}

		h, err := cloudmemory.NewHandler(cloudmemory.Config{
			StoreConfig: &memstore.Config{
				MemorySwitch: sw,
				Events:       evSink,
				Knowledge:    kBridge,
				Secrets:      []contextasm.NamedSecret{{Name: "tx_secret", Value: "tx-live-secret-554433"}},
				Scrub: func(s string) string {
					return strings.ReplaceAll(s, "TX_CUSTOM", "[TX_SCRUBBED]")
				},
			},
			Bots:        fx.botsStore.Bots(),
			MemoryFiles: fx.botsStore.MemoryFiles(),
			Journal:     fx.botsStore.MemoryJournal(),
			Tx:          fx.botsStore,
			DB:          fx.coreStore.DB(),
			Enforcer:    fx.enforcer,
			Logger:      fx.logger,
		})
		if err != nil {
			t.Fatalf("NewHandler(StoreConfig + DB): %v", err)
		}

		doTxWrite := func() *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
				strings.NewReader(`{"path":"memory/tx-deps.md","content":"Val tx-live-secret-554433 and TX_CUSTOM","base_rev":0}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(httpx.HeaderIdempotencyKey, "r2-storecfg-tx-1")
			req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
			w := httptest.NewRecorder()
			h.WriteMemoryFile(w, req, atlasBotID, gen.WriteMemoryFileParams{})
			return w
		}

		// Force SQL command insert abort -> entire SQL tx rolls back cleanly.
		if err := fx.coreStore.DB().Exec(`CREATE TRIGGER fail_cmd_r2b BEFORE INSERT ON commands BEGIN SELECT RAISE(ABORT, 'fail tx'); END;`).Error; err != nil {
			t.Fatalf("create trigger: %v", err)
		}
		if rec := doTxWrite(); rec.Code < 500 {
			t.Fatalf("expected 5xx on tx abort, got %d", rec.Code)
		}
		if _, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "memory/tx-deps.md")); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected SQL tx rollback of memory/tx-deps.md, got err=%v", err)
		}

		// Drop trigger and retry -> commits atomically with ALL StoreConfig deps intact!
		if err := fx.coreStore.DB().Exec(`DROP TRIGGER fail_cmd_r2b;`).Error; err != nil {
			t.Fatalf("drop trigger: %v", err)
		}
		rec := doTxWrite()
		if rec.Code != http.StatusOK {
			t.Fatalf("retry StoreConfig tx write = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}
		var out gen.MemoryFile
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Content != "Val [secret:tx_secret] and [TX_SCRUBBED]" {
			t.Fatalf("StoreConfig Secrets/Scrub dropped inside SQL tx: got %q", out.Content)
		}
		if sw.calls == 0 || len(evSink.events) == 0 || len(kBridge.synced) == 0 {
			t.Fatalf("expected StoreConfig MemorySwitch (%d), Events (%d), Knowledge (%d) invoked inside SQL tx",
				sw.calls, len(evSink.events), len(kBridge.synced))
		}
		cmds, _ := fx.devStore.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
		if len(cmds) != 1 {
			t.Fatalf("expected 1 queued command after atomic tx commit, got %d", len(cmds))
		}
	})
}

// --- Round 3 Bugbot Regression Tests (Items 1–3) ---

type allowAllSpyAuthorizer struct {
	mu           sync.Mutex
	seenDomains  []string
	seenSubjects []string
}

func (a *allowAllSpyAuthorizer) Can(_ context.Context, sub, dom, _, _ string) (bool, error) {
	a.mu.Lock()
	a.seenDomains = append(a.seenDomains, dom)
	a.seenSubjects = append(a.seenSubjects, sub)
	a.mu.Unlock()
	return true, nil
}

// TestBugbotR3_1_SharedSQLTxDefersNonTransactionalSideEffects verifies Round 3 Item 1:
// runInSharedSQLTx zeroes Bus, Events, Knowledge, and DataDir on txStoreCfg and
// applies them ONLY after h.sqlDB.Transaction commits. When commands.Enqueue fails
// inside the SQL transaction, ZERO Knowledge rev bumps, ZERO phantom Events rows,
// and ZERO DataDir disk mutations leak, and retrying with the original base_rev
// succeeds cleanly (200 OK, no 409 wedge) across bot write, bot undo, and shared write.
func TestBugbotR3_1_SharedSQLTxDefersNonTransactionalSideEffects(t *testing.T) {
	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}
	fx := newTestFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	dataDir := t.TempDir()
	kBridge := memstore.NewMemoryKnowledgeBridge(nil)
	evSink := &recordingEventSink{}

	h, err := cloudmemory.NewHandler(cloudmemory.Config{
		StoreConfig: &memstore.Config{
			DataDir:   dataDir,
			Knowledge: kBridge,
			Events:    evSink,
			Secrets:   []contextasm.NamedSecret{{Name: "r3_key", Value: "r3-live-secret-9988"}},
		},
		Bots:        fx.botsStore.Bots(),
		MemoryFiles: fx.botsStore.MemoryFiles(),
		Journal:     fx.botsStore.MemoryJournal(),
		Tx:          fx.botsStore,
		DB:          fx.coreStore.DB(),
		Enforcer:    fx.enforcer,
		Logger:      fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler(StoreConfig + DB): %v", err)
	}

	// 1. Bot write: abort command enqueue -> ZERO Knowledge/Events/DataDir leaks -> retry base_rev=0 succeeds 200!
	doBotWrite := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
			strings.NewReader(`{"path":"memory/r3-atomic.md","content":"Token r3-live-secret-9988","base_rev":0}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(httpx.HeaderIdempotencyKey, "r3-bot-write-1")
		req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
		w := httptest.NewRecorder()
		h.WriteMemoryFile(w, req, atlasBotID, gen.WriteMemoryFileParams{})
		return w
	}

	if err := fx.coreStore.DB().Exec(`CREATE TRIGGER fail_cmd_r3a BEFORE INSERT ON commands BEGIN SELECT RAISE(ABORT, 'fail r3a'); END;`).Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if rec := doBotWrite(); rec.Code < 500 {
		t.Fatalf("expected 5xx when commands insert fails, got %d; body=%s", rec.Code, rec.Body.String())
	}

	// Assert ZERO side-effect leaks after SQL rollback!
	botDiskPath := filepath.Join(dataDir, "bots", atlasBotID, "memory", "r3-atomic.md")
	if _, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "memory/r3-atomic.md")); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected SQL memory_files rolled back, got err=%v", err)
	}
	if _, err := kBridge.GetEntry(acmeCtx, memstore.KnowledgeLayerAgent, atlasBotID, "memory/r3-atomic.md"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("KnowledgeBridge leaked entry on rolled-back tx: err=%v", err)
	}
	if len(evSink.events) != 0 {
		t.Fatalf("Events leaked %d phantom rows on rolled-back tx: %v", len(evSink.events), evSink.events)
	}
	if _, err := os.Stat(botDiskPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DataDir leaked disk file on rolled-back tx: stat err=%v", err)
	}

	// Drop trigger and retry with original base_rev=0 -> MUST succeed 200 (not 409!).
	if err := fx.coreStore.DB().Exec(`DROP TRIGGER fail_cmd_r3a;`).Error; err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	rec := doBotWrite()
	if rec.Code != http.StatusOK {
		t.Fatalf("retry after rollback = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	kEntry, err := kBridge.GetEntry(acmeCtx, memstore.KnowledgeLayerAgent, atlasBotID, "memory/r3-atomic.md")
	if err != nil || kEntry.Rev != 1 || kEntry.Content != "Token [secret:r3_key]" {
		t.Fatalf("post-commit KnowledgeBridge entry = (%+v, %v), want rev=1 scrubbed", kEntry, err)
	}
	if len(evSink.events) != 1 {
		t.Fatalf("expected exactly 1 post-commit event, got %d", len(evSink.events))
	}
	diskBytes, err := os.ReadFile(botDiskPath)
	if err != nil || string(diskBytes) != "Token [secret:r3_key]" {
		t.Fatalf("post-commit DataDir file = (%q, %v), want scrubbed content", string(diskBytes), err)
	}

	// 2. Bot undo (deletion undo): abort command enqueue -> ZERO archive/event/unlink leaks -> retry succeeds 200!
	jRows, err := fx.botsStore.MemoryJournal().List(acmeCtx, ports.ListOpts{Limit: 50})
	if err != nil {
		t.Fatalf("list journal: %v", err)
	}
	journalID := ""
	for _, j := range jRows.Items {
		if j.BotID == atlasBotID && j.Path == "memory/r3-atomic.md" {
			journalID = j.ID
		}
	}
	if journalID == "" {
		t.Fatalf("expected journal entry for memory/r3-atomic.md")
	}

	doBotUndo := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/memory/undo",
			strings.NewReader(fmt.Sprintf(`{"journal_id":%q}`, journalID)))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(httpx.HeaderIdempotencyKey, "r3-bot-undo-1")
		req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
		w := httptest.NewRecorder()
		h.UndoMemoryChange(w, req, atlasBotID, gen.UndoMemoryChangeParams{})
		return w
	}

	if err := fx.coreStore.DB().Exec(`CREATE TRIGGER fail_cmd_r3b BEFORE INSERT ON commands BEGIN SELECT RAISE(ABORT, 'fail r3b'); END;`).Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if rec = doBotUndo(); rec.Code < 500 {
		t.Fatalf("expected 5xx on undo enqueue abort, got %d; body=%s", rec.Code, rec.Body.String())
	}
	if cur, err := kBridge.GetEntry(acmeCtx, memstore.KnowledgeLayerAgent, atlasBotID, "memory/r3-atomic.md"); err != nil || cur.Rev != 1 {
		t.Fatalf("KnowledgeBridge mutated on rolled-back undo: (%+v, %v)", cur, err)
	}
	if len(evSink.events) != 1 {
		t.Fatalf("Events leaked on rolled-back undo: got %d events", len(evSink.events))
	}
	if _, err := os.Stat(botDiskPath); err != nil {
		t.Fatalf("DataDir file removed on rolled-back undo: stat err=%v", err)
	}

	if err := fx.coreStore.DB().Exec(`DROP TRIGGER fail_cmd_r3b;`).Error; err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if rec = doBotUndo(); rec.Code != http.StatusOK {
		t.Fatalf("retry undo after rollback = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if _, err := kBridge.GetEntry(acmeCtx, memstore.KnowledgeLayerAgent, atlasBotID, "memory/r3-atomic.md"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected KnowledgeBridge entry archived after committed undo, got err=%v", err)
	}
	if len(evSink.events) != 2 {
		t.Fatalf("expected 2 events after committed undo, got %d", len(evSink.events))
	}
	if _, err := os.Stat(botDiskPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected DataDir file removed after committed undo, stat err=%v", err)
	}

	// 3. Shared write: seed KnowledgeBridge in sync with shared/MEMORY.md rev=1,
	//    abort command enqueue -> ZERO leaks -> retry succeeds 200 and advances KnowledgeBridge to rev=2!
	if _, err := kBridge.PutEntryIfRev(acmeCtx, memstore.KnowledgeEntry{
		AccountID: acmeAccountID,
		Layer:     memstore.KnowledgeLayerGlobal,
		ScopeID:   acmeAccountID,
		Key:       "shared/MEMORY.md",
		Title:     "shared/MEMORY.md",
		Content:   "# Shared Acme Memory\n- Default region: us-east-1\n",
		Status:    memstore.KnowledgeStatusActive,
		Rev:       1,
		UpdatedBy: "seed",
	}, 0, nil, "seed"); err != nil {
		t.Fatalf("seed KnowledgeBridge shared/MEMORY.md: %v", err)
	}
	doSharedWrite := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
			strings.NewReader(`{"path":"shared/MEMORY.md","content":"# R3 Shared r3-live-secret-9988","base_rev":1}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set(httpx.HeaderIdempotencyKey, "r3-shared-write-1")
		req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
		w := httptest.NewRecorder()
		h.PutSharedMemory(w, req, gen.PutSharedMemoryParams{})
		return w
	}

	if err := fx.coreStore.DB().Exec(`CREATE TRIGGER fail_cmd_r3c BEFORE INSERT ON commands BEGIN SELECT RAISE(ABORT, 'fail r3c'); END;`).Error; err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	if rec = doSharedWrite(); rec.Code < 500 {
		t.Fatalf("expected 5xx on shared enqueue abort, got %d; body=%s", rec.Code, rec.Body.String())
	}
	sharedDiskPath := filepath.Join(dataDir, "shared", "MEMORY.md")
	if kShared, err := kBridge.GetEntry(acmeCtx, memstore.KnowledgeLayerGlobal, acmeAccountID, "shared/MEMORY.md"); err != nil || kShared.Rev != 1 {
		t.Fatalf("KnowledgeBridge mutated global entry on rolled-back shared tx: (%+v, %v)", kShared, err)
	}
	if len(evSink.events) != 2 {
		t.Fatalf("Events leaked on rolled-back shared tx: got %d", len(evSink.events))
	}
	if _, err := os.Stat(sharedDiskPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("DataDir leaked shared/MEMORY.md on rolled-back tx: err=%v", err)
	}

	if err := fx.coreStore.DB().Exec(`DROP TRIGGER fail_cmd_r3c;`).Error; err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if rec = doSharedWrite(); rec.Code != http.StatusOK {
		t.Fatalf("retry shared write after rollback = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if kShared, err := kBridge.GetEntry(acmeCtx, memstore.KnowledgeLayerGlobal, acmeAccountID, "shared/MEMORY.md"); err != nil || kShared.Rev != 2 || kShared.Content != "# R3 Shared [secret:r3_key]" {
		t.Fatalf("post-commit KnowledgeBridge shared entry = (%+v, %v), want rev=2 scrubbed", kShared, err)
	}
	if len(evSink.events) != 3 {
		t.Fatalf("expected 3 events after committed shared write, got %d", len(evSink.events))
	}
	sharedDiskBytes, err := os.ReadFile(sharedDiskPath)
	if err != nil || string(sharedDiskBytes) != "# R3 Shared [secret:r3_key]" {
		t.Fatalf("post-commit shared disk file = (%q, %v)", string(sharedDiskBytes), err)
	}
}

// TestBugbotR3_2_PlatformDomainRejectedBeforeLocalAuthorizerAndCasbin verifies Round 3 Item 2:
// PlatformDomain ("*") is rejected immediately before delegating to LocalConfig.Authorizer
// or Casbin, preventing cross-tenant leakage even with a naive allow-all local authorizer
// or local owner against wildcard-domain policy.csv rules.
func TestBugbotR3_2_PlatformDomainRejectedBeforeLocalAuthorizerAndCasbin(t *testing.T) {
	ctx := context.Background()

	t.Run("LocalHandler_naive_allow_all_authorizer_never_receives_PlatformDomain", func(t *testing.T) {
		fx := newTestFixture(t)
		spy := &allowAllSpyAuthorizer{}
		lh, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
			Handler:          fx.handler,
			Authorizer:       spy,
			DefaultAccountID: acmeAccountID,
			Logger:           fx.logger,
		})
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}

		// Same-tenant owner request succeeds 200.
		okReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
		okReq = okReq.WithContext(botapp.WithTransport(okReq.Context(), botapp.TransportSocket))
		okReq = okReq.WithContext(botapp.WithCaller(okReq.Context(), botapp.CallerIdentity{IsOwner: true}))
		rec := httptest.NewRecorder()
		lh.ServeHTTP(rec, okReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("same-tenant owner read = %d, want 200; body=%s", rec.Code, rec.Body.String())
		}

		// Cross-tenant owner request MUST return 404 (not 200!), and spy MUST NEVER see "*".
		xtOwner := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared?account_id="+globexAccountID, nil)
		xtOwner = xtOwner.WithContext(botapp.WithTransport(xtOwner.Context(), botapp.TransportSocket))
		xtOwner = xtOwner.WithContext(botapp.WithCaller(xtOwner.Context(), botapp.CallerIdentity{IsOwner: true}))
		rec = httptest.NewRecorder()
		lh.ServeHTTP(rec, xtOwner)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant owner with allow-all authorizer = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}

		// Cross-tenant tunnel user request MUST also return 404, and spy MUST NEVER see "*".
		xtTunnel := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared?account_id="+globexAccountID, nil)
		xtTunnel.Header.Set(localapi.HeaderActor, "user:01J00000000000000000000003")
		xtTunnel.Header.Set(localapi.HeaderScopes, "memory:read")
		xtTunnel = xtTunnel.WithContext(botapp.WithTransport(xtTunnel.Context(), botapp.TransportTunnel))
		rec = httptest.NewRecorder()
		lh.ServeHTTP(rec, xtTunnel)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-tenant tunnel user with allow-all authorizer = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}

		for _, dom := range spy.seenDomains {
			if dom == authzenforcer.PlatformDomain {
				t.Fatalf("local Authorizer must NEVER be called with PlatformDomain (*); seen=%v", spy.seenDomains)
			}
		}
	})

	t.Run("WireHugod_local_owner_cross_tenant_returns_404", func(t *testing.T) {
		ba, err := botapp.New(ctx, botapp.Config{
			DataDir:          t.TempDir(),
			DisableTelemetry: true,
			Registrars:       []func(*botapp.App) error{localapi.Wire, cloudmemory.WireHugod},
		})
		if err != nil {
			t.Fatalf("botapp.New: %v", err)
		}
		t.Cleanup(func() { _ = ba.Close(context.Background()) })

		// Authenticated local owner requesting another tenant's account_id MUST get 404!
		req := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared?account_id="+globexAccountID, nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportSocket))
		req.Header.Set("Authorization", "Bearer "+ba.InstallToken())
		rec := httptest.NewRecorder()
		ba.Router().ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("WireHugod local owner cross-tenant = %d, want 404; body=%s", rec.Code, rec.Body.String())
		}

		// CasbinLocalAuthorizer directly also refuses PlatformDomain (*).
		fx := newTestFixture(t)
		allowed, err := cloudmemory.NewCasbinLocalAuthorizer(fx.enforcer).Can(ctx, "role:owner", authzenforcer.PlatformDomain, "memory", "read")
		if err != nil || allowed {
			t.Fatalf("CasbinLocalAuthorizer.Can(role:owner, *) = (%v, %v), want (false, nil)", allowed, err)
		}
	})
}

// TestBugbotR3_3_TunnelRoleMixedCaseAndDomainMismatchRejected verifies Round 3 Item 3:
// Mixed-case role:* subjects (Role:viewer, ROLE:viewer, Role:owner) cannot skip the
// role: guard or escalate to role:member on verified TransportTunnel requests.
func TestBugbotR3_3_TunnelRoleMixedCaseAndDomainMismatchRejected(t *testing.T) {
	ctx := context.Background()
	ba, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{localapi.Wire, cloudmemory.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = ba.Close(context.Background()) })

	doTunnel := func(method, path, body, actor, scopes string) *httptest.ResponseRecorder {
		var r io.Reader
		if body != "" {
			r = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, path, r)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		req.Header.Set(localapi.HeaderActor, actor)
		req.Header.Set(localapi.HeaderScopes, scopes)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		rec := httptest.NewRecorder()
		ba.Router().ServeHTTP(rec, req)
		return rec
	}

	// Mixed-case Role:viewer / ROLE:viewer / Role:owner MUST be rejected with 403!
	for _, badActor := range []string{"Role:viewer", "ROLE:viewer", "Role:owner", "RoLe:member"} {
		if rec := doTunnel(http.MethodPut, "/api/v1/memory/shared",
			`{"path":"shared/MEMORY.md","content":"escalated","base_rev":0}`,
			badActor, "memory:read memory:write"); rec.Code != http.StatusForbidden {
			t.Fatalf("mixed-case actor %q PUT shared = %d, want 403; body=%s", badActor, rec.Code, rec.Body.String())
		}
		if rec := doTunnel(http.MethodGet, "/api/v1/memory/shared", "", badActor, "memory:read"); rec.Code != http.StatusForbidden {
			t.Fatalf("mixed-case actor %q GET shared = %d, want 403; body=%s", badActor, rec.Code, rec.Body.String())
		}
	}

	// Canonical lowercase role:viewer obeys policy.csv: read 200, write 403.
	if rec := doTunnel(http.MethodGet, "/api/v1/memory/shared", "", "role:viewer", "memory:read"); rec.Code != http.StatusOK {
		t.Fatalf("canonical role:viewer GET shared = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec := doTunnel(http.MethodPut, "/api/v1/memory/shared",
		`{"path":"shared/MEMORY.md","content":"blocked","base_rev":0}`,
		"role:viewer", "memory:write"); rec.Code != http.StatusForbidden {
		t.Fatalf("canonical role:viewer PUT shared = %d, want 403; body=%s", rec.Code, rec.Body.String())
	}
}

// --- Round 4 Bugbot Regression Tests (Items 1–3) ---

type gatingKnowledgeBridge struct {
	inner    *memstore.MemoryKnowledgeBridge
	gateOnce sync.Once
	entered  chan struct{}
	release  chan struct{}
	revsMu   sync.Mutex
	putRevs  []int64
}

func (g *gatingKnowledgeBridge) GetEntry(ctx context.Context, layer memstore.KnowledgeLayer, scopeID, key string) (memstore.KnowledgeEntry, error) {
	return g.inner.GetEntry(ctx, layer, scopeID, key)
}

func (g *gatingKnowledgeBridge) PutEntryIfRev(ctx context.Context, entry memstore.KnowledgeEntry, baseRev int64, before *string, summary string) (memstore.KnowledgeEntry, error) {
	g.gateOnce.Do(func() {
		close(g.entered)
		<-g.release
	})
	out, err := g.inner.PutEntryIfRev(ctx, entry, baseRev, before, summary)
	if err == nil {
		g.revsMu.Lock()
		g.putRevs = append(g.putRevs, out.Rev)
		g.revsMu.Unlock()
	}
	return out, err
}

func (g *gatingKnowledgeBridge) ListRevisions(ctx context.Context, layer memstore.KnowledgeLayer, scopeID, key string) ([]memstore.KnowledgeRevision, error) {
	return g.inner.ListRevisions(ctx, layer, scopeID, key)
}

func (g *gatingKnowledgeBridge) ArchiveEntry(ctx context.Context, layer memstore.KnowledgeLayer, scopeID, key string, baseRev int64, before *string, actor, runID, summary string) error {
	return g.inner.ArchiveEntry(ctx, layer, scopeID, key, baseRev, before, actor, runID, summary)
}

type revRecordingEventSink struct {
	mu   sync.Mutex
	revs []int64
}

func (s *revRecordingEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev, ok := req.Event.(gen.MemoryChangedEvent); ok {
		s.revs = append(s.revs, ev.Rev)
	}
	return gen.EventEnvelope{Seq: int64(len(s.revs)), Type: "memory.changed"}, nil
}

// TestBugbotR4_1_ConcurrentMutationsSerializedAcrossSQLAndPostCommit verifies Round 4 Item 1:
// Handler.writeMu serializes pre-check -> runInSharedSQLTx -> post-commit side effects so a
// second concurrent write on the same file cannot overtake the first between SQL commit and
// DataDir / KnowledgeBridge / Events updates (and never deadlocks SQLite single-conn pool).
func TestBugbotR4_1_ConcurrentMutationsSerializedAcrossSQLAndPostCommit(t *testing.T) {
	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}
	fx := newTestFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	dataDir := t.TempDir()
	bridge := &gatingKnowledgeBridge{
		inner:   memstore.NewMemoryKnowledgeBridge(nil),
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	evSink := &revRecordingEventSink{}

	h, err := cloudmemory.NewHandler(cloudmemory.Config{
		StoreConfig: &memstore.Config{
			DataDir:   dataDir,
			Knowledge: bridge,
			Events:    evSink,
		},
		Bots:        fx.botsStore.Bots(),
		MemoryFiles: fx.botsStore.MemoryFiles(),
		Journal:     fx.botsStore.MemoryJournal(),
		Tx:          fx.botsStore,
		DB:          fx.coreStore.DB(),
		Enforcer:    fx.enforcer,
		Logger:      fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	write1Done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
			strings.NewReader(`{"path":"memory/r4-serial.md","content":"rev1 content","base_rev":0}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
		w := httptest.NewRecorder()
		h.WriteMemoryFile(w, req, atlasBotID, gen.WriteMemoryFileParams{})
		write1Done <- w.Code
	}()

	// Wait until write #1 has committed SQL and paused inside post-commit KnowledgeBridge sync.
	<-bridge.entered

	write2Done := make(chan int, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
			strings.NewReader(`{"path":"memory/r4-serial.md","content":"rev2 content","base_rev":1}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
		w := httptest.NewRecorder()
		h.WriteMemoryFile(w, req, atlasBotID, gen.WriteMemoryFileParams{})
		write2Done <- w.Code
	}()

	// While write #1 is mid-post-commit, write #2 MUST stay blocked on writeMu!
	select {
	case code := <-write2Done:
		t.Fatalf("write #2 overtook write #1 before post-commit finished (code=%d)", code)
	case <-time.After(60 * time.Millisecond):
	}

	close(bridge.release)

	if code1 := <-write1Done; code1 != http.StatusOK {
		t.Fatalf("write #1 status = %d, want 200", code1)
	}
	if code2 := <-write2Done; code2 != http.StatusOK {
		t.Fatalf("write #2 status = %d, want 200", code2)
	}

	// Verify SQL, DataDir, KnowledgeBridge, and Events all converged cleanly in monotonic order [1, 2]!
	sqlRow, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "memory/r4-serial.md"))
	if err != nil || sqlRow.Rev != 2 || sqlRow.Content != "rev2 content" {
		t.Fatalf("SQL row = (%+v, %v), want rev=2 rev2 content", sqlRow, err)
	}
	diskBytes, err := os.ReadFile(filepath.Join(dataDir, "bots", atlasBotID, "memory", "r4-serial.md"))
	if err != nil || string(diskBytes) != "rev2 content" {
		t.Fatalf("DataDir = (%q, %v), want rev2 content (must not be clobbered by write #1)", string(diskBytes), err)
	}
	kEntry, err := bridge.GetEntry(acmeCtx, memstore.KnowledgeLayerAgent, atlasBotID, "memory/r4-serial.md")
	if err != nil || kEntry.Rev != 2 || kEntry.Content != "rev2 content" {
		t.Fatalf("KnowledgeBridge = (%+v, %v), want rev=2 rev2 content", kEntry, err)
	}
	if len(bridge.putRevs) != 2 || bridge.putRevs[0] != 1 || bridge.putRevs[1] != 2 {
		t.Fatalf("KnowledgeBridge put order = %v, want [1 2]", bridge.putRevs)
	}
	if len(evSink.revs) != 2 || evSink.revs[0] != 1 || evSink.revs[1] != 2 {
		t.Fatalf("EventSink rev order = %v, want [1 2]", evSink.revs)
	}
}

// TestBugbotR4_2_PreCommitKnowledgeBridgeConflictPreventsSQLCommit verifies Round 4 Item 2:
// When KnowledgeBridge already holds a conflicting/diverged revision, bot write, shared write,
// and bot undo all return 409 Conflict BEFORE running/committing SQL (zero SQL/command/disk/event mutations).
func TestBugbotR4_2_PreCommitKnowledgeBridgeConflictPreventsSQLCommit(t *testing.T) {
	ownerPrincipal := authzenforcer.Principal{
		Subject: authzenforcer.SubjectForUser(acmeOwnerID), UserID: acmeOwnerID, AccountID: acmeAccountID,
	}
	fx := newTestFixture(t)
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)

	dataDir := t.TempDir()
	kBridge := memstore.NewMemoryKnowledgeBridge(nil)
	evSink := &recordingEventSink{}

	h, err := cloudmemory.NewHandler(cloudmemory.Config{
		StoreConfig: &memstore.Config{
			DataDir:   dataDir,
			Knowledge: kBridge,
			Events:    evSink,
		},
		Bots:        fx.botsStore.Bots(),
		MemoryFiles: fx.botsStore.MemoryFiles(),
		Journal:     fx.botsStore.MemoryJournal(),
		Tx:          fx.botsStore,
		DB:          fx.coreStore.DB(),
		Enforcer:    fx.enforcer,
		Logger:      fx.logger,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	// 1. Bot write: write rev 1 cleanly, then externally advance KnowledgeBridge to rev 2 (diverged!).
	doBotWrite := func(path, content string, baseRev int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/bots/"+atlasBotID+"/memory/file",
			strings.NewReader(fmt.Sprintf(`{"path":%q,"content":%q,"base_rev":%d}`, path, content, baseRev)))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), ownerPrincipal))
		w := httptest.NewRecorder()
		h.WriteMemoryFile(w, req, atlasBotID, gen.WriteMemoryFileParams{})
		return w
	}

	if rec := doBotWrite("memory/r4-diverge.md", "v1", 0); rec.Code != http.StatusOK {
		t.Fatalf("initial write = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if _, err := kBridge.PutEntryIfRev(acmeCtx, memstore.KnowledgeEntry{
		AccountID: acmeAccountID, Layer: memstore.KnowledgeLayerAgent, ScopeID: atlasBotID,
		Key: "memory/r4-diverge.md", Title: "memory/r4-diverge.md", Content: "external-v2",
		Status: memstore.KnowledgeStatusActive, Rev: 2, UpdatedBy: "external",
	}, 1, nil, "external"); err != nil {
		t.Fatalf("advance KnowledgeBridge: %v", err)
	}

	// Now SQL is rev=1 while KnowledgeBridge is rev=2 -> base_rev=1 MUST fail 409 BEFORE SQL commits!
	rec := doBotWrite("memory/r4-diverge.md", "would-corrupt-sql", 1)
	if rec.Code != http.StatusConflict {
		t.Fatalf("diverged KnowledgeBridge bot write = %d, want 409; body=%s", rec.Code, rec.Body.String())
	}
	sqlRow, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "memory/r4-diverge.md"))
	if err != nil || sqlRow.Rev != 1 || sqlRow.Content != "v1" {
		t.Fatalf("SQL must remain at rev=1 after pre-commit KnowledgeBridge 409: (%+v, %v)", sqlRow, err)
	}
	if len(evSink.events) != 1 {
		t.Fatalf("Events must not receive write event on pre-commit 409; got %d", len(evSink.events))
	}

	// 2. Shared write: SQL seeded shared/MEMORY.md at rev=1 while KnowledgeBridge has rev=0 -> MUST fail 409 BEFORE SQL commits!
	shReq := httptest.NewRequest(http.MethodPut, "/api/v1/memory/shared",
		strings.NewReader(`{"path":"shared/MEMORY.md","content":"shared-conflict","base_rev":1}`))
	shReq.Header.Set("Content-Type", "application/json")
	shReq = shReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(shReq.Context(), acmeAccountID), ownerPrincipal))
	shRec := httptest.NewRecorder()
	h.PutSharedMemory(shRec, shReq, gen.PutSharedMemoryParams{})
	if shRec.Code != http.StatusConflict {
		t.Fatalf("diverged KnowledgeBridge shared write = %d, want 409; body=%s", shRec.Code, shRec.Body.String())
	}
	shRow, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(acmeAccountID, "shared/MEMORY.md"))
	if err != nil || shRow.Rev != 1 {
		t.Fatalf("SQL shared/MEMORY.md must remain rev=1 after pre-commit 409: (%+v, %v)", shRow, err)
	}

	// 3. Bot undo: write v1->v2 cleanly, diverge KnowledgeBridge to rev=3 -> Undo MUST fail 409 BEFORE SQL commits!
	if rec := doBotWrite("memory/r4-undo.md", "u1", 0); rec.Code != http.StatusOK {
		t.Fatalf("undo setup v1 = %d", rec.Code)
	}
	if rec := doBotWrite("memory/r4-undo.md", "u2", 1); rec.Code != http.StatusOK {
		t.Fatalf("undo setup v2 = %d", rec.Code)
	}
	if _, err := kBridge.PutEntryIfRev(acmeCtx, memstore.KnowledgeEntry{
		AccountID: acmeAccountID, Layer: memstore.KnowledgeLayerAgent, ScopeID: atlasBotID,
		Key: "memory/r4-undo.md", Title: "memory/r4-undo.md", Content: "external-u3",
		Status: memstore.KnowledgeStatusActive, Rev: 3, UpdatedBy: "external",
	}, 2, nil, "external"); err != nil {
		t.Fatalf("advance KnowledgeBridge for undo: %v", err)
	}
	jPage, _ := fx.botsStore.MemoryJournal().List(acmeCtx, ports.ListOpts{Limit: 100})
	undoJID := ""
	for _, j := range jPage.Items {
		if j.BotID == atlasBotID && j.Path == "memory/r4-undo.md" && j.Before != nil {
			undoJID = j.ID
		}
	}
	if undoJID == "" {
		t.Fatalf("expected restore journal row for memory/r4-undo.md")
	}
	uReq := httptest.NewRequest(http.MethodPost, "/api/v1/bots/"+atlasBotID+"/memory/undo",
		strings.NewReader(fmt.Sprintf(`{"journal_id":%q}`, undoJID)))
	uReq.Header.Set("Content-Type", "application/json")
	uReq = uReq.WithContext(authzenforcer.WithPrincipal(ports.WithAccount(uReq.Context(), acmeAccountID), ownerPrincipal))
	uRec := httptest.NewRecorder()
	h.UndoMemoryChange(uRec, uReq, atlasBotID, gen.UndoMemoryChangeParams{})
	if uRec.Code != http.StatusConflict {
		t.Fatalf("diverged KnowledgeBridge undo = %d, want 409; body=%s", uRec.Code, uRec.Body.String())
	}
	uRow, err := fx.botsStore.MemoryFiles().Get(acmeCtx, bots.MemoryFileKey(atlasBotID, "memory/r4-undo.md"))
	if err != nil || uRow.Rev != 2 || uRow.Content != "u2" {
		t.Fatalf("SQL memory/r4-undo.md must remain rev=2 after pre-commit undo 409: (%+v, %v)", uRow, err)
	}
}

// TestBugbotR4_3_StrictAccountDomainHeaderFailsClosed verifies Round 4 Item 3:
// Malformed or wildcard X-Hugo-Account domains ("*", "acct:*", "acct:", "account:*",
// "account:") fail closed with 403 BEFORE LocalConfig.Authorizer.Can is ever called.
func TestBugbotR4_3_StrictAccountDomainHeaderFailsClosed(t *testing.T) {
	fx := newTestFixture(t)
	spy := &allowAllSpyAuthorizer{}
	lh, err := cloudmemory.NewLocalHandler(cloudmemory.LocalConfig{
		Handler:          fx.handler,
		Authorizer:       spy,
		DefaultAccountID: acmeAccountID,
		Logger:           fx.logger,
	})
	if err != nil {
		t.Fatalf("NewLocalHandler: %v", err)
	}

	for _, badAcct := range []string{"*", "acct:*", "acct:", "acct:acct:*", "account:*", "account:"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
		req.Header.Set(localapi.HeaderActor, "user:01J00000000000000000000003")
		req.Header.Set(localapi.HeaderScopes, "memory:read")
		req.Header.Set(localapi.HeaderAccount, badAcct)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		rec := httptest.NewRecorder()
		lh.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("X-Hugo-Account=%q status = %d, want 403; body=%s", badAcct, rec.Code, rec.Body.String())
		}
	}
	if len(spy.seenDomains) != 0 {
		t.Fatalf("allowAllSpyAuthorizer.Can must NEVER be called for malformed/wildcard domains; seen=%v", spy.seenDomains)
	}

	// Valid prefixed X-Hugo-Account ("acct:<acme>") normalizes cleanly and succeeds 200!
	okReq := httptest.NewRequest(http.MethodGet, "/api/v1/memory/shared", nil)
	okReq.Header.Set(localapi.HeaderActor, "user:01J00000000000000000000003")
	okReq.Header.Set(localapi.HeaderScopes, "memory:read")
	okReq.Header.Set(localapi.HeaderAccount, authzenforcer.DomainForAccount(acmeAccountID))
	okReq = okReq.WithContext(botapp.WithTransport(okReq.Context(), botapp.TransportTunnel))
	rec := httptest.NewRecorder()
	lh.ServeHTTP(rec, okReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid prefixed X-Hugo-Account=%q status = %d, want 200; body=%s", authzenforcer.DomainForAccount(acmeAccountID), rec.Code, rec.Body.String())
	}
}
