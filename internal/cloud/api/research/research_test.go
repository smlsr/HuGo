package research_test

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
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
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
	"github.com/hugo-ai/hugo/internal/cloud/api/research"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/research/gatherer"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storebots "github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	acmeAccountID   = "01J0ACME000000000000000001"
	globexAccountID = "01J0GLBX000000000000000002"

	acmeBotID   = "01J0ATLS000000000000000001"
	globexBotID = "01J0GBOT000000000000000002"

	acmeDeviceID        = "01J0DEV0000000000000000001"
	acmeSecondDeviceID  = "01J0DEV0000000000000000002"
	acmeRevokedDeviceID = "01J0DEV0000000000000000003"
	globexDeviceID      = "01J0GDEV000000000000000001"

	acmeOwnerID    = "01J0USER000000000000000001"
	acmeAdminID    = "01J0USER000000000000000002"
	acmeMemberID   = "01J0USER000000000000000003"
	acmeApproverID = "01J0USER000000000000000004"
	acmeViewerID   = "01J0USER000000000000000005"
	acmeOperatorID = "01J0USER000000000000000006"
	globexOwnerID  = "01J0USER000000000000000007"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
)

type testFixture struct {
	coreStore      *corestore.Store
	prodStore      *storeprodcap.Store
	botStore       *storebots.Store
	devStore       *devices.Store
	approvalStore  *approvals.Store
	auditRecorder  *audit.Recorder
	refusalAuditor *enforcer.MemoryAuditRecorder
	enforcer       *enforcer.Enforcer
	blobs          *fakes.MemoryBlobs
	bus            *fakes.MemoryBus
	clock          *fakes.FakeClock
	gathererSvc    *gatherer.Service
	handler        *research.Handler
	router         chi.Router
	specDoc        *openapi3.T
}

type fixtureFetcher struct {
	name    string
	kind    portprodcap.SourceKind
	sources []gatherer.FetchedSource
}

func (f *fixtureFetcher) Name() string                 { return f.name }
func (f *fixtureFetcher) Kind() portprodcap.SourceKind { return f.kind }
func (f *fixtureFetcher) ReadOnly() bool               { return true }
func (f *fixtureFetcher) Fetch(_ context.Context, _ gatherer.FetchQuery) ([]gatherer.FetchedSource, error) {
	return f.sources, nil
}

func newTestFixture(t *testing.T, opts ...func(*research.Config)) *testFixture {
	t.Helper()
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fixedNow)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	dbPath := filepath.Join(t.TempDir(), "research_api_test.db")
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
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, err := core.DB().DB()
	if err != nil {
		t.Fatalf("core.DB().DB(): %v", err)
	}
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}

	prodStore, err := storeprodcap.NewFromGORM(core.DB(), storeprodcap.DialectSQLite, storeprodcap.WithClock(clk), storeprodcap.WithLogger(logger))
	if err != nil {
		t.Fatalf("prodcap.NewFromGORM: %v", err)
	}

	botStore, err := storebots.New(core.DB(), storebots.DialectSQLite, storebots.WithClock(clk), storebots.WithLogger(logger))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	devStore, err := devices.NewStore(core.DB(), devices.DialectSQLite, devices.WithClock(clk), devices.WithLogger(logger))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	appStore, err := approvals.OpenGORM(core.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	auditRec := audit.New(appStore.AuditChain(), audit.WithClock(clk), audit.WithLogger(logger))

	// Seed accounts, users, bots, and devices across Acme and Globex.
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: fixedNow},
	} {
		if err := core.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}
	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: acmeAdminID, Email: "admin@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: acmeMemberID, Email: "member@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: acmeApproverID, Email: "approver@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: acmeViewerID, Email: "viewer@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: acmeOperatorID, Email: "operator@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow},
		{ID: globexOwnerID, Email: "owner@globex.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow},
	} {
		if err := core.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := botStore.Bots().Put(acmeCtx, storebots.Bot{
		ID: acmeBotID, AccountID: acmeAccountID, Name: "Atlas", Instructions: "Research bot",
		Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("seed acme bot: %v", err)
	}
	if err := botStore.Bots().Put(globexCtx, storebots.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "Globex Bot", Instructions: "Research bot",
		Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}

	revokedAt := fixedNow.Add(-time.Hour)
	for _, seedDev := range []struct {
		acctCtx context.Context
		dev     devices.Device
	}{
		{
			acctCtx: acmeCtx,
			dev: devices.Device{
				ID: acmeDeviceID, AccountID: acmeAccountID, Name: "acme-companion-1",
				Kind: devices.DeviceKindCompanion, PublicKey: []byte("acme-pub-1"), CreatedAt: fixedNow,
			},
		},
		{
			acctCtx: acmeCtx,
			dev: devices.Device{
				ID: acmeSecondDeviceID, AccountID: acmeAccountID, Name: "acme-desktop-2",
				Kind: devices.DeviceKindDesktop, PublicKey: []byte("acme-pub-2"), CreatedAt: fixedNow,
			},
		},
		{
			acctCtx: acmeCtx,
			dev: devices.Device{
				ID: acmeRevokedDeviceID, AccountID: acmeAccountID, Name: "acme-revoked",
				Kind: devices.DeviceKindCompanion, PublicKey: []byte("acme-pub-3"), RevokedAt: &revokedAt, CreatedAt: fixedNow,
			},
		},
		{
			acctCtx: globexCtx,
			dev: devices.Device{
				ID: globexDeviceID, AccountID: globexAccountID, Name: "globex-companion-1",
				Kind: devices.DeviceKindCompanion, PublicKey: []byte("globex-pub-1"), CreatedAt: fixedNow,
			},
		},
	} {
		if err := devStore.Devices.Put(seedDev.acctCtx, seedDev.dev); err != nil {
			t.Fatalf("seed device %s: %v", seedDev.dev.ID, err)
		}
	}

	// Seed canonical Casbin policy rows from config/casbin/policy.csv.
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{DB: core.DB(), Logger: logger})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeAdminID), "role:admin", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeMemberID), "role:member", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeOperatorID), "role:operator", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", g, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      core,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	blobs := fakes.NewMemoryBlobs(clk)
	bus := fakes.NewMemoryBus(clk)
	refusalAud := enforcer.NewMemoryAuditRecorder()

	v120 := 120.0
	v85 := 85.0
	gSvc := gatherer.New(gatherer.Config{
		Store: gatherer.NewProdcapStore(prodStore),
		Blobs: blobs,
		Clock: clk,
		Fetchers: []gatherer.SourceFetcher{
			&fixtureFetcher{
				name: "web-fixture",
				kind: portprodcap.SourceKindWeb,
				sources: []gatherer.FetchedSource{
					{
						SourceKind:  portprodcap.SourceKindWeb,
						URI:         "https://news.competitor-alpha.example/q4-results",
						Title:       "Competitor Alpha Q4 Press Release",
						ContentType: "text/plain",
						RawContent:  []byte("Competitor Alpha Q4 revenue reached $120M."),
						Excerpt:     "Competitor Alpha Q4 press release states $120M revenue.",
						ReadOnly:    true,
						Claims: []gatherer.ExtractedClaim{
							{
								Topic:      "Q4 Revenue",
								Claim:      "Competitor Alpha Q4 revenue reached $120M.",
								Excerpt:    "Competitor Alpha Q4 press release states $120M revenue.",
								Metric:     "q4_revenue",
								Value:      &v120,
								Unit:       "USD_M",
								Confidence: portprodcap.NoteConfidenceHigh,
							},
						},
					},
					{
						SourceKind:  portprodcap.SourceKindDoc,
						URI:         "doc://acme/research/q4-analyst-filing.pdf",
						Title:       "Independent Analyst Q4 Filing",
						ContentType: "text/plain",
						RawContent:  []byte("Independent analyst filing estimates Competitor Alpha Q4 revenue at $85M."),
						Excerpt:     "Independent filing estimates Q4 revenue at $85M.",
						ReadOnly:    true,
						Claims: []gatherer.ExtractedClaim{
							{
								Topic:      "Q4 Revenue",
								Claim:      "Independent analyst filing estimates Competitor Alpha Q4 revenue at $85M.",
								Excerpt:    "Independent filing estimates Q4 revenue at $85M.",
								Metric:     "q4_revenue",
								Value:      &v85,
								Unit:       "USD_M",
								Confidence: portprodcap.NoteConfidenceHigh,
							},
						},
					},
				},
			},
		},
		Events: gatherer.NewBusEventPublisher(bus, gatherer.EventSubjectResearchBundleUpdated, clk),
		Logger: logger,
	})

	cfg := research.Config{
		Bundles:        prodStore.ResearchBundles(),
		Sources:        prodStore.GathererSources(),
		Notes:          prodStore.GathererNotes(),
		Bots:           botStore.Bots(),
		Devices:        devStore.Devices,
		Tx:             prodStore,
		Blobs:          blobs,
		BlobMeta:       devStore.Blobs,
		Bus:            bus,
		Gatherer:       gSvc,
		Enforcer:       enf,
		RefusalAuditor: refusalAud,
		Audit:          auditRec,
		Clock:          clk,
		Logger:         logger,
		DownloadSigner: func(_ context.Context, accountID, sha string, ttl time.Duration) (ports.SignedURL, error) {
			return ports.SignedURL{
				URL:       "https://storage.example/accounts/" + accountID + "/blobs/" + sha + "?sig=test",
				Method:    http.MethodGet,
				ExpiresAt: clk.Now().UTC().Add(ttl),
			}, nil
		},
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	h, err := research.NewHandler(cfg)
	if err != nil {
		t.Fatalf("research.NewHandler: %v", err)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Auditor:       refusalAud,
		Logger:        logger,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RequestID)
	r.Use(mw.Handler)
	gen.HandlerFromMux(research.WrapServer(gen.Unimplemented{}, h), r)

	_, file, _, _ := runtime.Caller(0)
	specPath := filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "api", "openapi", "hugo.v1.yaml"))
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	specDoc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}

	return &testFixture{
		coreStore:      core,
		prodStore:      prodStore,
		botStore:       botStore,
		devStore:       devStore,
		approvalStore:  appStore,
		auditRecorder:  auditRec,
		refusalAuditor: refusalAud,
		enforcer:       enf,
		blobs:          blobs,
		bus:            bus,
		clock:          clk,
		gathererSvc:    gSvc,
		handler:        h,
		router:         r,
		specDoc:        specDoc,
	}
}

func mintToken(t *testing.T, _, email, _, accountSlug string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		TTL:        time.Hour,
	})
	if err != nil {
		t.Fatalf("dev.MintToken(%s): %v", email, err)
	}
	return tok
}

func (fx *testFixture) doJSON(t *testing.T, method, path, token string, headers map[string]string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reqBody []byte
	if body != nil {
		var err error
		reqBody, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, bytes.NewReader(reqBody))
	if body != nil {
		req.Header.Set("Content-Type", httpx.ContentTypeJSON)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	fx.router.ServeHTTP(rec, req)
	return rec
}

func (fx *testFixture) validateContract(t *testing.T, method, specPath string, pathParams map[string]string, actualPath string, reqBody []byte, rec *httptest.ResponseRecorder) {
	t.Helper()
	item := fx.specDoc.Paths.Find(specPath)
	if item == nil {
		t.Fatalf("path %s not found in OpenAPI spec", specPath)
	}
	op := item.GetOperation(method)
	if op == nil {
		t.Fatalf("operation %s %s not found in OpenAPI spec", method, specPath)
	}
	route := &routers.Route{
		Spec:      fx.specDoc,
		Path:      specPath,
		PathItem:  item,
		Method:    method,
		Operation: op,
	}
	req := httptest.NewRequest(method, "https://hugo.localtest.me"+actualPath, bytes.NewReader(reqBody))
	if len(reqBody) > 0 {
		req.Header.Set("Content-Type", httpx.ContentTypeJSON)
	}
	req.Header.Set("Authorization", "Bearer test-token")
	reqVal := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options: &openapi3filter.Options{
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
		},
	}
	if err := openapi3filter.ValidateRequest(context.Background(), reqVal); err != nil {
		t.Fatalf("OpenAPI request validation failed (%s %s): %v", method, actualPath, err)
	}
	respVal := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqVal,
		Status:                 rec.Code,
		Header:                 rec.Header().Clone(),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	respVal.SetBodyBytes(rec.Body.Bytes())
	if err := openapi3filter.ValidateResponse(context.Background(), respVal); err != nil {
		t.Fatalf("OpenAPI response validation failed (%s %s -> %d): %v\nbody=%s", method, actualPath, rec.Code, err, rec.Body.String())
	}
}

// TestAC1_CreateInspectListCancelExportHappyPath covers CAP-RESEARCH-API AC-1:
// POST creates & dispatches a bundle, GET returns sub-questions, sources, notes,
// and contradictions, GET /export?format=md|html|pdf streams compiled cited
// deliverables (plus optional signed 302 redirect), and DELETE cancels the bundle.
func TestAC1_CreateInspectListCancelExportHappyPath(t *testing.T) {
	fx := newTestFixture(t)
	ownerTok := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")

	createPayload := map[string]any{
		"bot_id":          acmeBotID,
		"title":           "Q4 Competitive Landscape",
		"query":           "Compare Q4 enterprise revenue and compliance posture.",
		"artifact_format": "md",
		"storage_tier":    "cloud",
	}
	rawCreate, _ := json.Marshal(createPayload)
	createRec := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerTok, nil, createPayload)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("POST /api/v1/research/bundles status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	fx.validateContract(t, http.MethodPost, "/api/v1/research/bundles", nil, "/api/v1/research/bundles", rawCreate, createRec)

	var created gen.ResearchBundleDetail
	if err := json.Unmarshal(createRec.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created bundle: %v", err)
	}
	if created.Id == "" {
		t.Fatal("expected non-empty bundle id")
	}
	if loc := createRec.Header().Get("Location"); loc != "/api/v1/research/bundles/"+created.Id {
		t.Fatalf("unexpected Location header: %q", loc)
	}
	if len(created.SubQuestions) == 0 {
		t.Fatal("expected decomposed sub_questions")
	}
	if len(created.Sources) < 2 {
		t.Fatalf("expected >= 2 tainted sources, got %d", len(created.Sources))
	}
	for _, s := range created.Sources {
		if !s.Tainted {
			t.Fatalf("source %s must have tainted=true", s.Id)
		}
	}
	if len(created.Notes) < 2 {
		t.Fatalf("expected >= 2 extracted notes, got %d", len(created.Notes))
	}
	if len(created.Contradictions) == 0 {
		t.Fatal("expected contradiction cross-check to flag $120M vs $85M revenue discrepancy")
	}

	// Verify immutable hash-chained audit row was persisted.
	if err := fx.approvalStore.AuditChain().Verify(context.Background(), acmeAccountID); err != nil {
		t.Fatalf("audit chain verification failed: %v", err)
	}

	// List bundles (with filter).
	listRec := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles?limit=10&bot_id="+acmeBotID, ownerTok, nil, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/research/bundles status=%d body=%s", listRec.Code, listRec.Body.String())
	}
	fx.validateContract(t, http.MethodGet, "/api/v1/research/bundles", nil, "/api/v1/research/bundles?limit=10&bot_id="+acmeBotID, nil, listRec)
	var listResp gen.ResearchBundleList
	if err := json.Unmarshal(listRec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Id != created.Id {
		t.Fatalf("expected 1 bundle (%s), got %+v", created.Id, listResp.Items)
	}

	// Inspect bundle detail.
	getPath := "/api/v1/research/bundles/" + created.Id
	getRec := fx.doJSON(t, http.MethodGet, getPath, ownerTok, nil, nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%s", getPath, getRec.Code, getRec.Body.String())
	}
	fx.validateContract(t, http.MethodGet, "/api/v1/research/bundles/{id}", map[string]string{"id": created.Id}, getPath, nil, getRec)
	var detail gen.ResearchBundleDetail
	if err := json.Unmarshal(getRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if detail.ExportUrl == nil || !strings.HasPrefix(*detail.ExportUrl, "https://storage.example/") {
		t.Fatalf("expected signed Cloud export_url, got %v", detail.ExportUrl)
	}
	if len(detail.Sources) < 2 || len(detail.Notes) < 2 || len(detail.Contradictions) == 0 {
		t.Fatalf("expected full source/note/contradiction detail, got sources=%d notes=%d contradictions=%d",
			len(detail.Sources), len(detail.Notes), len(detail.Contradictions))
	}

	// Export Markdown deliverable.
	mdPath := getPath + "/export?format=md"
	mdRec := fx.doJSON(t, http.MethodGet, mdPath, ownerTok, nil, nil)
	if mdRec.Code != http.StatusOK {
		t.Fatalf("GET %s status=%d body=%s", mdPath, mdRec.Code, mdRec.Body.String())
	}
	if ct := mdRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/markdown") {
		t.Fatalf("expected text/markdown, got %q", ct)
	}
	if mdRec.Header().Get("X-Hugo-Artifact-Sha256") == "" {
		t.Fatal("expected X-Hugo-Artifact-Sha256 header")
	}
	mdBody := mdRec.Body.String()
	if !strings.Contains(mdBody, "Q4 Competitive Landscape") || !strings.Contains(mdBody, "[1]") {
		t.Fatalf("expected compiled cited markdown deliverable, got:\n%s", mdBody)
	}

	// Export HTML deliverable.
	htmlRec := fx.doJSON(t, http.MethodGet, getPath+"/export?format=html", ownerTok, nil, nil)
	if htmlRec.Code != http.StatusOK {
		t.Fatalf("export html status=%d body=%s", htmlRec.Code, htmlRec.Body.String())
	}
	if ct := htmlRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("expected text/html, got %q", ct)
	}
	if !strings.Contains(htmlRec.Body.String(), "<html") {
		t.Fatalf("expected valid HTML output, got %q", htmlRec.Body.String())
	}

	// Export PDF deliverable.
	pdfRec := fx.doJSON(t, http.MethodGet, getPath+"/export?format=pdf", ownerTok, nil, nil)
	if pdfRec.Code != http.StatusOK {
		t.Fatalf("export pdf status=%d body=%s", pdfRec.Code, pdfRec.Body.String())
	}
	if ct := pdfRec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/pdf") {
		t.Fatalf("expected application/pdf, got %q", ct)
	}
	if !strings.HasPrefix(pdfRec.Body.String(), "%PDF-1.4") {
		t.Fatalf("expected PDF 1.4 header, got %q", pdfRec.Body.String()[:min(16, pdfRec.Body.Len())])
	}

	// Export signed Cloud 302 redirect.
	redirRec := fx.doJSON(t, http.MethodGet, getPath+"/export?format=md&redirect=true", ownerTok, nil, nil)
	if redirRec.Code != http.StatusFound {
		t.Fatalf("export redirect status=%d body=%s", redirRec.Code, redirRec.Body.String())
	}
	if loc := redirRec.Header().Get("Location"); !strings.HasPrefix(loc, "https://storage.example/") {
		t.Fatalf("expected signed Location header, got %q", loc)
	}

	// Cancel bundle.
	delRec := fx.doJSON(t, http.MethodDelete, getPath, ownerTok, nil, nil)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE %s status=%d body=%s", getPath, delRec.Code, delRec.Body.String())
	}
	fx.validateContract(t, http.MethodDelete, "/api/v1/research/bundles/{id}", map[string]string{"id": created.Id}, getPath, nil, delRec)
	var canceled gen.ResearchBundle
	if err := json.Unmarshal(delRec.Body.Bytes(), &canceled); err != nil {
		t.Fatalf("decode canceled bundle: %v", err)
	}
	if canceled.Status != gen.ResearchStatusFailed {
		t.Fatalf("expected canceled status=failed, got %q", canceled.Status)
	}
}

// TestAC2_CasbinAllowDenyAndCrossTenant404Isolation covers CAP-RESEARCH-API AC-2:
// Viewer/approver personas receive 403 + refusal audit on POST/DELETE (research:write),
// operator receives 403 on read/write, and owner@globex.test receives 404 on Acme's
// bundle without leaking existence.
func TestAC2_CasbinAllowDenyAndCrossTenant404Isolation(t *testing.T) {
	fx := newTestFixture(t)
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	adminAcme := mintToken(t, acmeAdminID, "admin@acme.test", acmeAccountID, "acme")
	memberAcme := mintToken(t, acmeMemberID, "member@acme.test", acmeAccountID, "acme")
	approverAcme := mintToken(t, acmeApproverID, "approver@acme.test", acmeAccountID, "acme")
	viewerAcme := mintToken(t, acmeViewerID, "viewer@acme.test", acmeAccountID, "acme")
	operatorAcme := mintToken(t, acmeOperatorID, "operator@acme.test", acmeAccountID, "acme")
	ownerGlobex := mintToken(t, globexOwnerID, "owner@globex.test", globexAccountID, "globex")

	// Seed one Acme bundle as owner@acme.test.
	createRec := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
		"bot_id": acmeBotID,
		"title":  "Acme Secret Strategy",
		"query":  "Analyze Q4 proprietary market entry options.",
	})
	if createRec.Code != http.StatusCreated {
		t.Fatalf("seed Acme bundle failed: status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	var acmeBundle gen.ResearchBundleDetail
	_ = json.Unmarshal(createRec.Body.Bytes(), &acmeBundle)

	// Allowed read roles: owner, admin, member, approver, viewer.
	for _, tc := range []struct {
		role string
		tok  string
	}{
		{"owner", ownerAcme},
		{"admin", adminAcme},
		{"member", memberAcme},
		{"approver", approverAcme},
		{"viewer", viewerAcme},
	} {
		rec := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+acmeBundle.Id, tc.tok, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("role %s GET bundle expected 200, got %d: %s", tc.role, rec.Code, rec.Body.String())
		}
		expRec := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+acmeBundle.Id+"/export?format=md", tc.tok, nil, nil)
		if expRec.Code != http.StatusOK {
			t.Fatalf("role %s GET export expected 200, got %d: %s", tc.role, expRec.Code, expRec.Body.String())
		}
	}

	// Operator denied on read AND write.
	if rec := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles", operatorAcme, nil, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("operator GET list expected 403, got %d", rec.Code)
	}

	// Viewer and Approver denied (403) with refusal audit on POST & DELETE (research:write).
	refusalsBefore := len(fx.refusalAuditor.Events())
	for _, tc := range []struct {
		role string
		tok  string
	}{
		{"viewer", viewerAcme},
		{"approver", approverAcme},
		{"operator", operatorAcme},
	} {
		postRec := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", tc.tok, nil, map[string]any{
			"bot_id": acmeBotID,
			"title":  "Unauthorized attempt",
			"query":  "Should be forbidden",
		})
		if postRec.Code != http.StatusForbidden {
			t.Fatalf("role %s POST expected 403, got %d: %s", tc.role, postRec.Code, postRec.Body.String())
		}
		delRec := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+acmeBundle.Id, tc.tok, nil, nil)
		if delRec.Code != http.StatusForbidden {
			t.Fatalf("role %s DELETE expected 403, got %d: %s", tc.role, delRec.Code, delRec.Body.String())
		}
	}
	if len(fx.refusalAuditor.Events()) <= refusalsBefore {
		t.Fatal("expected Casbin refusal audit events to be recorded for 403 denials")
	}

	// Member allowed on POST (research:write).
	memberCreate := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", memberAcme, nil, map[string]any{
		"bot_id": acmeBotID,
		"title":  "Member Research Bundle",
		"query":  "Compare latency metrics.",
	})
	if memberCreate.Code != http.StatusCreated {
		t.Fatalf("member POST expected 201, got %d: %s", memberCreate.Code, memberCreate.Body.String())
	}

	// Cross-tenant isolation: owner@globex.test MUST receive 404 (never 200 or 403) on Acme's bundle.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/research/bundles/" + acmeBundle.Id},
		{http.MethodDelete, "/api/v1/research/bundles/" + acmeBundle.Id},
		{http.MethodGet, "/api/v1/research/bundles/" + acmeBundle.Id + "/export?format=md"},
	} {
		rec := fx.doJSON(t, tc.method, tc.path, ownerGlobex, nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("globex %s %s expected 404 cross-tenant isolation, got %d: %s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), acmeAccountID) || strings.Contains(rec.Body.String(), "Acme") {
			t.Fatalf("cross-tenant 404 leaked tenant data: %s", rec.Body.String())
		}
	}

	// Globex list must not return any Acme bundles.
	globexList := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles", ownerGlobex, nil, nil)
	if globexList.Code != http.StatusOK {
		t.Fatalf("globex GET list status=%d", globexList.Code)
	}
	var gl gen.ResearchBundleList
	_ = json.Unmarshal(globexList.Body.Bytes(), &gl)
	if len(gl.Items) != 0 {
		t.Fatalf("expected 0 bundles for globex, got %d", len(gl.Items))
	}

	// Verify Acme's bundle was NOT canceled by Globex's DELETE attempt.
	acmeVerify := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+acmeBundle.Id, ownerAcme, nil, nil)
	var after gen.ResearchBundleDetail
	_ = json.Unmarshal(acmeVerify.Body.Bytes(), &after)
	if after.Status == gen.ResearchStatusFailed {
		t.Fatal("Acme bundle should not have been canceled by cross-tenant DELETE")
	}
}

// TestAC3_PrincipalScopedIdempotencyAndAuthzOrdering verifies:
//   - sha256(subject|method|path|key) replay on identical payload (Idempotency-Replayed: true)
//   - 409 Conflict on same principal + same key + different payload
//   - distinct principals do not collide on the same Idempotency-Key
//   - authz (403) and validation (422) execute strictly BEFORE idempotency replay
func TestAC3_PrincipalScopedIdempotencyAndAuthzOrdering(t *testing.T) {
	fx := newTestFixture(t)
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	adminAcme := mintToken(t, acmeAdminID, "admin@acme.test", acmeAccountID, "acme")
	viewerAcme := mintToken(t, acmeViewerID, "viewer@acme.test", acmeAccountID, "acme")

	payloadA := map[string]any{
		"bot_id": acmeBotID,
		"title":  "Idempotent Bundle A",
		"query":  "Query A for idempotency check.",
	}
	payloadB := map[string]any{
		"bot_id": acmeBotID,
		"title":  "Idempotent Bundle B",
		"query":  "Different query B with same key.",
	}
	hdr := map[string]string{"Idempotency-Key": "idem-research-key-1"}

	// First request creates bundle.
	r1 := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, hdr, payloadA)
	if r1.Code != http.StatusCreated {
		t.Fatalf("first POST status=%d body=%s", r1.Code, r1.Body.String())
	}
	var b1 gen.ResearchBundleDetail
	_ = json.Unmarshal(r1.Body.Bytes(), &b1)

	// Replay same principal + same key + same payload → exact replay.
	r2 := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, hdr, payloadA)
	if r2.Code != http.StatusCreated {
		t.Fatalf("replay POST status=%d body=%s", r2.Code, r2.Body.String())
	}
	if r2.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("expected Idempotency-Replayed: true, got %q", r2.Header().Get("Idempotency-Replayed"))
	}
	var b2 gen.ResearchBundleDetail
	_ = json.Unmarshal(r2.Body.Bytes(), &b2)
	if b2.Id != b1.Id {
		t.Fatalf("expected replayed bundle id %s, got %s", b1.Id, b2.Id)
	}

	// Same principal + same key + DIFFERENT payload → 409 Conflict.
	rConflict := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, hdr, payloadB)
	if rConflict.Code != http.StatusConflict {
		t.Fatalf("payload mismatch expected 409, got %d: %s", rConflict.Code, rConflict.Body.String())
	}

	// Authz MUST run BEFORE idempotency replay: viewer with Owner's key gets 403.
	rViewer := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", viewerAcme, hdr, payloadA)
	if rViewer.Code != http.StatusForbidden {
		t.Fatalf("viewer with existing Idempotency-Key expected 403 before replay, got %d", rViewer.Code)
	}

	// Validation MUST run BEFORE idempotency replay: invalid payload with existing key gets 422.
	rInvalid := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, hdr, map[string]any{
		"bot_id": "not-a-ulid",
		"title":  "",
		"query":  "",
	})
	if rInvalid.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid payload with existing Idempotency-Key expected 422 before replay, got %d: %s", rInvalid.Code, rInvalid.Body.String())
	}

	// Different principal (admin@acme.test) with SAME Idempotency-Key succeeds with a new bundle.
	rAdmin := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", adminAcme, hdr, payloadB)
	if rAdmin.Code != http.StatusCreated {
		t.Fatalf("different principal with same Idempotency-Key expected 201, got %d: %s", rAdmin.Code, rAdmin.Body.String())
	}
	var bAdmin gen.ResearchBundleDetail
	_ = json.Unmarshal(rAdmin.Body.Bytes(), &bAdmin)
	if bAdmin.Id == b1.Id {
		t.Fatal("different principal must not receive owner's replayed bundle")
	}

	// DELETE idempotency replay.
	delHdr := map[string]string{"Idempotency-Key": "idem-cancel-1"}
	d1 := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+b1.Id, ownerAcme, delHdr, nil)
	if d1.Code != http.StatusOK {
		t.Fatalf("first DELETE status=%d body=%s", d1.Code, d1.Body.String())
	}
	d2 := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+b1.Id, ownerAcme, delHdr, nil)
	if d2.Code != http.StatusOK || d2.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay DELETE expected 200 + Idempotency-Replayed:true, got status=%d header=%q", d2.Code, d2.Header().Get("Idempotency-Replayed"))
	}
}

type stubPolicy struct {
	outcome ports.PolicyOutcome
	err     error
}

func (s stubPolicy) Decide(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if s.err != nil {
		return ports.PolicyDecision{}, s.err
	}
	return ports.PolicyDecision{Outcome: s.outcome, Kind: req.Kind, RuleID: "test-rule"}, nil
}

type failingAudit struct {
	err error
}

func (f failingAudit) Record(_ context.Context, _ audit.Entry) (approvals.AuditEvent, error) {
	return approvals.AuditEvent{}, f.err
}

type orderTrackingAudit struct {
	mu    *sync.Mutex
	order *[]string
	inner research.MutationAuditor
}

func (o orderTrackingAudit) Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error) {
	o.mu.Lock()
	*o.order = append(*o.order, "audit:"+entry.Tool)
	o.mu.Unlock()
	return o.inner.Record(ctx, entry)
}

type orderTrackingBundles struct {
	mu    *sync.Mutex
	order *[]string
	inner research.BundleRepo
}

func (o orderTrackingBundles) Get(ctx context.Context, id string) (storeprodcap.ResearchBundle, error) {
	return o.inner.Get(ctx, id)
}
func (o orderTrackingBundles) List(ctx context.Context, opts ports.ListOpts) (ports.Page[storeprodcap.ResearchBundle], error) {
	return o.inner.List(ctx, opts)
}
func (o orderTrackingBundles) Put(ctx context.Context, v storeprodcap.ResearchBundle) error {
	o.mu.Lock()
	*o.order = append(*o.order, "db:put")
	o.mu.Unlock()
	return o.inner.Put(ctx, v)
}
func (o orderTrackingBundles) Delete(ctx context.Context, id string) error {
	return o.inner.Delete(ctx, id)
}

// TestAuditFirstAndPolicyFailClosed proves that Policy.Decide and immutable
// audit persistence execute strictly BEFORE DB commit and fail closed on deny/error.
func TestAuditFirstAndPolicyFailClosed(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")

	t.Run("policy_deny_aborts_before_db_commit", func(t *testing.T) {
		fx := newTestFixture(t, func(cfg *research.Config) {
			cfg.Policy = stubPolicy{outcome: ports.PolicyOutcomeDeny}
			cfg.Gatherer = nil
		})
		rec := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
			"bot_id": acmeBotID,
			"title":  "Blocked by Policy",
			"query":  "Should not be committed.",
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 on policy deny, got %d: %s", rec.Code, rec.Body.String())
		}
		page, err := fx.prodStore.ResearchBundles().List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 10})
		if err != nil {
			t.Fatalf("list bundles: %v", err)
		}
		if len(page.Items) != 0 {
			t.Fatalf("expected 0 committed bundles after policy deny, got %d", len(page.Items))
		}
	})

	t.Run("audit_failure_fails_closed_before_db_commit", func(t *testing.T) {
		fx := newTestFixture(t, func(cfg *research.Config) {
			cfg.Audit = failingAudit{err: errors.New("audit db down")}
			cfg.Gatherer = nil
		})
		rec := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
			"bot_id": acmeBotID,
			"title":  "Must Fail Closed",
			"query":  "Audit failure must block commit.",
		})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 audit_unavailable, got %d: %s", rec.Code, rec.Body.String())
		}
		page, _ := fx.prodStore.ResearchBundles().List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 10})
		if len(page.Items) != 0 {
			t.Fatalf("expected 0 committed bundles after audit failure, got %d", len(page.Items))
		}
	})

	t.Run("audit_written_strictly_before_db_put", func(t *testing.T) {
		var mu sync.Mutex
		var order []string
		fx := newTestFixture(t, func(cfg *research.Config) {
			cfg.Gatherer = nil
			cfg.Audit = orderTrackingAudit{mu: &mu, order: &order, inner: cfg.Audit}
			cfg.Bundles = orderTrackingBundles{mu: &mu, order: &order, inner: cfg.Bundles}
		})
		rec := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
			"bot_id": acmeBotID,
			"title":  "Order Verification",
			"query":  "Verify audit precedes DB write.",
		})
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
		if len(order) < 2 || order[0] != "audit:research.bundle.create" || order[1] != "db:put" {
			t.Fatalf("expected [audit:research.bundle.create db:put], got %v", order)
		}
	})
}

type stubForwarder struct {
	mu       sync.Mutex
	offline  bool
	requests []string
}

func (f *stubForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	f.requests = append(f.requests, r.Method+" "+r.URL.Path+"@"+deviceID)
	offline := f.offline
	f.mu.Unlock()
	if offline {
		return ports.ErrBotOffline
	}
	w.WriteHeader(http.StatusAccepted)
	return nil
}

type stubCommands struct {
	mu       sync.Mutex
	enqueued []ports.Command
}

func (c *stubCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	acct, _ := ports.RequireAccount(ctx)
	c.mu.Lock()
	defer c.mu.Unlock()
	cmd := ports.Command{
		DeviceID:  deviceID,
		CSeq:      int64(len(c.enqueued) + 1),
		AccountID: acct,
		Type:      cmdType,
		Payload:   payload,
		Status:    ports.CommandStatusPending,
	}
	c.enqueued = append(c.enqueued, cmd)
	return cmd, nil
}

type staticDeviceResolver struct {
	deviceID string
}

func (r staticDeviceResolver) ResolveDevice(_ context.Context, _, _ string) (string, error) {
	return r.deviceID, nil
}

// TestCompanionForwardAndOfflineCommandQueueFallback verifies live tunnel
// forwarding to an active companion and graceful fallback to ports.Commands
// when Forwarder reports ports.ErrBotOffline.
func TestCompanionForwardAndOfflineCommandQueueFallback(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	deviceID := "01J0DEV0000000000000000001"

	fwd := &stubForwarder{offline: false}
	cmds := &stubCommands{}
	fx := newTestFixture(t, func(cfg *research.Config) {
		cfg.Gatherer = nil
		cfg.Forwarder = fwd
		cfg.Commands = cmds
		cfg.DeviceResolver = staticDeviceResolver{deviceID: deviceID}
	})

	// Online companion → forwarded.
	rOnline := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
		"bot_id":    acmeBotID,
		"device_id": deviceID,
		"title":     "Forwarded Bundle",
		"query":     "Run on active companion.",
	})
	if rOnline.Code != http.StatusCreated {
		t.Fatalf("online forward expected 201, got %d: %s", rOnline.Code, rOnline.Body.String())
	}
	var bOnline gen.ResearchBundleDetail
	_ = json.Unmarshal(rOnline.Body.Bytes(), &bOnline)
	if bOnline.DispatchMode == nil || *bOnline.DispatchMode != gen.ResearchBundleDetailDispatchModeForwarded {
		t.Fatalf("expected dispatch_mode=forwarded, got %v", bOnline.DispatchMode)
	}

	// Offline companion → queued via ports.Commands.
	fwd.offline = true
	rOffline := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
		"bot_id": acmeBotID,
		"title":  "Queued Offline Bundle",
		"query":  "Queue for offline companion.",
	})
	if rOffline.Code != http.StatusCreated {
		t.Fatalf("offline queue expected 201, got %d: %s", rOffline.Code, rOffline.Body.String())
	}
	var bOffline gen.ResearchBundleDetail
	_ = json.Unmarshal(rOffline.Body.Bytes(), &bOffline)
	if bOffline.DispatchMode == nil || *bOffline.DispatchMode != gen.ResearchBundleDetailDispatchModeQueued {
		t.Fatalf("expected dispatch_mode=queued, got %v", bOffline.DispatchMode)
	}
	if len(cmds.enqueued) != 1 || cmds.enqueued[0].Type != "research.bundle.start" {
		t.Fatalf("expected research.bundle.start command queued, got %+v", cmds.enqueued)
	}

	// Cancel while offline → enqueues research.bundle.cancel.
	delRec := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+bOffline.Id, ownerAcme, nil, nil)
	if delRec.Code != http.StatusOK {
		t.Fatalf("cancel offline expected 200, got %d", delRec.Code)
	}
	if len(cmds.enqueued) != 2 || cmds.enqueued[1].Type != "research.bundle.cancel" {
		t.Fatalf("expected research.bundle.cancel queued, got %+v", cmds.enqueued)
	}
}

// TestWireAppIntegration verifies research.WireApp mounts cleanly onto hugo-cloud's
// app.App alongside corestore and authzenforcer without clobbering sibling handlers.
func TestWireAppIntegration(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "wire_app_test.db")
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
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, _ := core.DB().DB()
	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if _, err := approvals.OpenGORM(core.DB()); err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	now := time.Now().UTC()
	_ = core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: now})
	_ = core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: now})

	a, err := app.New(
		ctx,
		app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
			BaseURL:     "https://hugo.localtest.me",
		},
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", core)
			},
			enforcer.WireApp,
			research.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	// Verify WireApp registered research.handler.
	if _, ok := a.Repos.Lookup("research.handler"); !ok {
		t.Fatal("expected research.WireApp to register research.handler")
	}

	// Unauthenticated request to /api/v1/research/bundles must be rejected with 401 (not 501 planned!).
	req := httptest.NewRequest(http.MethodGet, "/api/v1/research/bundles", nil)
	rec := httptest.NewRecorder()
	a.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on unauthenticated GET /api/v1/research/bundles, got %d: %s", rec.Code, rec.Body.String())
	}
}

type spyForeignTx struct {
	inner ports.Tx
	calls atomic.Int64
}

func (s *spyForeignTx) InTx(ctx context.Context, fn func(context.Context) error) error {
	s.calls.Add(1)
	if s.inner != nil {
		return s.inner.InTx(ctx, fn)
	}
	return fn(ctx)
}

type failingIdemPutRepo struct {
	ports.Repo[httpx.IdempotencyRecord]
	putErr   error
	putCalls atomic.Int64
}

func (f *failingIdemPutRepo) Put(ctx context.Context, v httpx.IdempotencyRecord) error {
	f.putCalls.Add(1)
	if f.putErr != nil {
		return f.putErr
	}
	return f.Repo.Put(ctx, v)
}

// TestTargetOwnershipAndRevokedDeviceRejection verifies Finding 1:
// cross-tenant or nonexistent bot_id/device_id are rejected with 404 and
// revoked tenant devices are rejected with 409 strictly before policy, audit,
// DB commit, or companion forward/queue dispatch.
func TestTargetOwnershipAndRevokedDeviceRejection(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	nonexistentULID := "01J0ZZZZZZZZZZZZZZZZZZZZZZ"

	fwd := &stubForwarder{}
	cmds := &stubCommands{}
	var mu sync.Mutex
	var auditCalls []string

	fx := newTestFixture(t, func(cfg *research.Config) {
		cfg.Gatherer = nil
		cfg.Forwarder = fwd
		cfg.Commands = cmds
		cfg.Audit = orderTrackingAudit{mu: &mu, order: &auditCalls, inner: cfg.Audit}
	})

	cases := []struct {
		name       string
		body       map[string]any
		wantStatus int
	}{
		{
			name: "cross_tenant_bot_id_returns_404",
			body: map[string]any{
				"bot_id": globexBotID,
				"title":  "Cross-tenant bot",
				"query":  "Must not pass ownership check.",
			},
			wantStatus: http.StatusNotFound,
		},
		{
			name: "nonexistent_bot_id_returns_404",
			body: map[string]any{
				"bot_id": nonexistentULID,
				"title":  "Missing bot",
				"query":  "Must return 404.",
			},
			wantStatus: http.StatusNotFound,
		},
		{
			name: "cross_tenant_device_id_returns_404",
			body: map[string]any{
				"bot_id":    acmeBotID,
				"device_id": globexDeviceID,
				"title":     "Cross-tenant device hijack",
				"query":     "Must never reach Forwarder.Forward.",
			},
			wantStatus: http.StatusNotFound,
		},
		{
			name: "nonexistent_device_id_returns_404",
			body: map[string]any{
				"bot_id":    acmeBotID,
				"device_id": nonexistentULID,
				"title":     "Missing device",
				"query":     "Must return 404.",
			},
			wantStatus: http.StatusNotFound,
		},
		{
			name: "revoked_tenant_device_id_returns_409",
			body: map[string]any{
				"bot_id":    acmeBotID,
				"device_id": acmeRevokedDeviceID,
				"title":     "Revoked device target",
				"query":     "Revoked device must be rejected.",
			},
			wantStatus: http.StatusConflict,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("%s: expected %d, got %d: %s", tc.name, tc.wantStatus, rec.Code, rec.Body.String())
			}
		})
	}

	// Verify ZERO audit rows, ZERO DB bundles, ZERO forwards, and ZERO commands were executed.
	mu.Lock()
	gotAudits := append([]string(nil), auditCalls...)
	mu.Unlock()
	if len(gotAudits) != 0 {
		t.Fatalf("expected 0 audit calls for rejected targets, got %v", gotAudits)
	}
	if len(fwd.requests) != 0 {
		t.Fatalf("expected 0 forwarded requests for rejected targets, got %v", fwd.requests)
	}
	if len(cmds.enqueued) != 0 {
		t.Fatalf("expected 0 queued commands for rejected targets, got %+v", cmds.enqueued)
	}
	page, err := fx.prodStore.ResearchBundles().List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("list bundles: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected 0 committed bundles, got %d", len(page.Items))
	}

	// Explicit device_id when Devices repo is unwired must fail closed (503) without forwarding.
	t.Run("explicit_device_id_fails_closed_when_device_repo_nil", func(t *testing.T) {
		fwdNil := &stubForwarder{}
		fxNil := newTestFixture(t, func(cfg *research.Config) {
			cfg.Gatherer = nil
			cfg.Devices = nil
			cfg.Forwarder = fwdNil
		})
		rec := fxNil.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
			"bot_id":    acmeBotID,
			"device_id": acmeDeviceID,
			"title":     "Fail closed check",
			"query":     "Should never forward unverified device_id.",
		})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("expected 503 when Devices repo nil, got %d: %s", rec.Code, rec.Body.String())
		}
		if len(fwdNil.requests) != 0 {
			t.Fatalf("expected 0 forwards when Devices repo nil, got %v", fwdNil.requests)
		}
	})
}

// TestWireAppDefaultDeviceResolverAndCancelDispatch verifies Finding 2:
// WireApp wires a default StoreDeviceResolver (backed by bot_leases / bots /
// devices) and default Commands adapter so start & cancel dispatch over
// Forwarder with Commands.Enqueue fallback even when no custom resolver is
// registered in a.Repos, AND explicit device_id at creation is targeted on cancel.
func TestWireAppDefaultDeviceResolverAndCancelDispatch(t *testing.T) {
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fixedNow)

	dbPath := filepath.Join(t.TempDir(), "wire_resolver_test.db")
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
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, _ := core.DB().DB()
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if _, err := approvals.OpenGORM(core.DB()); err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	_ = core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow})
	_ = core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow})
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}

	botStore, err := storebots.New(core.DB(), storebots.DialectSQLite, storebots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	devStore, err := devices.NewStore(core.DB(), devices.DialectSQLite, devices.WithClock(clk))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	if err := botStore.Bots().Put(acmeCtx, storebots.Bot{
		ID: acmeBotID, AccountID: acmeAccountID, Name: "Atlas", Instructions: "Research",
		Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}
	for _, d := range []devices.Device{
		{ID: acmeDeviceID, AccountID: acmeAccountID, Name: "leased-companion", Kind: devices.DeviceKindCompanion, PublicKey: []byte("k1"), CreatedAt: fixedNow},
		{ID: acmeSecondDeviceID, AccountID: acmeAccountID, Name: "explicit-desktop", Kind: devices.DeviceKindDesktop, PublicKey: []byte("k2"), CreatedAt: fixedNow},
	} {
		if err := devStore.Devices.Put(acmeCtx, d); err != nil {
			t.Fatalf("seed device %s: %v", d.ID, err)
		}
	}
	if err := devStore.BotLeases.Put(acmeCtx, devices.BotLease{
		BotID:     acmeBotID,
		AccountID: acmeAccountID,
		DeviceID:  acmeDeviceID,
		Fence:     1,
		ExpiresAt: fixedNow.Add(time.Minute),
	}); err != nil {
		t.Fatalf("seed bot lease: %v", err)
	}

	// Wire app.App WITHOUT manually registering "research.device_resolver" or a.Commands!
	fwd := &stubForwarder{offline: false}
	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	a, err := app.New(
		ctx,
		app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
			BaseURL:     "https://hugo.localtest.me",
		},
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", core)
				a.Forwarder = fwd
			},
			enforcer.WireApp,
			research.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	// Grant owner role on the wired enforcer.
	rawEnf, ok := a.Repos.Lookup("authz.enforcer")
	if !ok {
		t.Fatal("expected authz.enforcer registered")
	}
	wiredEnf := rawEnf.(*enforcer.Enforcer)
	if _, err := wiredEnf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}

	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	sendReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var raw []byte
		if body != nil {
			raw, _ = json.Marshal(body)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+ownerAcme)
		if body != nil {
			req.Header.Set("Content-Type", httpx.ContentTypeJSON)
		}
		rec := httptest.NewRecorder()
		a.Router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create WITHOUT explicit device_id -> default StoreDeviceResolver resolves leased acmeDeviceID and forwards!
	r1 := sendReq(http.MethodPost, "/api/v1/research/bundles", map[string]any{
		"bot_id": acmeBotID,
		"title":  "Default Resolver Forward",
		"query":  "Should resolve leased companion automatically.",
	})
	if r1.Code != http.StatusCreated {
		t.Fatalf("create without device_id expected 201, got %d: %s", r1.Code, r1.Body.String())
	}
	var b1 gen.ResearchBundleDetail
	_ = json.Unmarshal(r1.Body.Bytes(), &b1)
	if b1.DispatchMode == nil || *b1.DispatchMode != gen.ResearchBundleDetailDispatchModeForwarded {
		t.Fatalf("expected dispatch_mode=forwarded via default resolver, got %v", b1.DispatchMode)
	}
	if len(fwd.requests) != 1 || !strings.HasSuffix(fwd.requests[0], "@"+acmeDeviceID) {
		t.Fatalf("expected forward to %s, got %v", acmeDeviceID, fwd.requests)
	}

	// 2. Create WITH explicit acmeSecondDeviceID, then cancel -> cancel MUST target acmeSecondDeviceID!
	r2 := sendReq(http.MethodPost, "/api/v1/research/bundles", map[string]any{
		"bot_id":    acmeBotID,
		"device_id": acmeSecondDeviceID,
		"title":     "Explicit Device Target",
		"query":     "Should start and cancel on explicit desktop device.",
	})
	if r2.Code != http.StatusCreated {
		t.Fatalf("create with explicit device_id expected 201, got %d: %s", r2.Code, r2.Body.String())
	}
	var b2 gen.ResearchBundleDetail
	_ = json.Unmarshal(r2.Body.Bytes(), &b2)
	if len(fwd.requests) != 2 || !strings.HasSuffix(fwd.requests[1], "@"+acmeSecondDeviceID) {
		t.Fatalf("expected start forward to %s, got %v", acmeSecondDeviceID, fwd.requests)
	}

	// Cancel b2 -> must forward DELETE to acmeSecondDeviceID!
	c2 := sendReq(http.MethodDelete, "/api/v1/research/bundles/"+b2.Id, nil)
	if c2.Code != http.StatusOK {
		t.Fatalf("cancel explicit-device bundle expected 200, got %d: %s", c2.Code, c2.Body.String())
	}
	if len(fwd.requests) != 3 || fwd.requests[2] != "DELETE /api/v1/research/bundles/"+b2.Id+"@"+acmeSecondDeviceID {
		t.Fatalf("expected cancel forward to %s, got %v", acmeSecondDeviceID, fwd.requests)
	}

	// 3. Offline Forwarder -> falls back to default wired devices.CommandRepo (commands table)!
	fwd.offline = true
	r3 := sendReq(http.MethodPost, "/api/v1/research/bundles", map[string]any{
		"bot_id": acmeBotID,
		"title":  "Offline Default Queue",
		"query":  "Should queue start and cancel into commands table.",
	})
	if r3.Code != http.StatusCreated {
		t.Fatalf("offline create expected 201, got %d: %s", r3.Code, r3.Body.String())
	}
	var b3 gen.ResearchBundleDetail
	_ = json.Unmarshal(r3.Body.Bytes(), &b3)
	if b3.DispatchMode == nil || *b3.DispatchMode != gen.ResearchBundleDetailDispatchModeQueued {
		t.Fatalf("expected dispatch_mode=queued via default devices.CommandRepo, got %v", b3.DispatchMode)
	}

	c3 := sendReq(http.MethodDelete, "/api/v1/research/bundles/"+b3.Id, nil)
	if c3.Code != http.StatusOK {
		t.Fatalf("offline cancel expected 200, got %d: %s", c3.Code, c3.Body.String())
	}
	pending, err := devStore.Commands.ListPending(acmeCtx, acmeDeviceID, 10)
	if err != nil {
		t.Fatalf("ListPending commands: %v", err)
	}
	if len(pending) != 2 || pending[0].Type != "research.bundle.start" || pending[1].Type != "research.bundle.cancel" {
		t.Fatalf("expected [research.bundle.start research.bundle.cancel] in commands table, got %+v", pending)
	}
}

// TestSharedIdempotencyRepoContractAndErrorHandling verifies Finding 3:
// storeIdempotency populates IdempotencyRecord.ID matching lookupIdempotency
// so shared ports.Repo[httpx.IdempotencyRecord] implementations (keyed by
// httpx.IdempotencyRecordID) replay and detect conflicts on BOTH create & cancel.
func TestSharedIdempotencyRepoContractAndErrorHandling(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	adminAcme := mintToken(t, acmeAdminID, "admin@acme.test", acmeAccountID, "acme")

	sharedRepo := fakes.NewMemoryRepo[httpx.IdempotencyRecord](
		httpx.IdempotencyRecordID,
		fakes.WithClone(httpx.CloneIdempotencyRecord),
	)
	fx := newTestFixture(t, func(cfg *research.Config) {
		cfg.Gatherer = nil
		cfg.IdempotencyRepo = sharedRepo
	})

	// 1. CreateResearchBundle with shared MemoryRepo -> replay + 409 conflict + principal isolation.
	payload := map[string]any{
		"bot_id": acmeBotID,
		"title":  "Shared Idempotency Bundle",
		"query":  "Verify IdempotencyRecord.ID is populated for shared repos.",
	}
	r1 := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, map[string]string{"Idempotency-Key": "shared-create-1"}, payload)
	if r1.Code != http.StatusCreated {
		t.Fatalf("first create expected 201, got %d: %s", r1.Code, r1.Body.String())
	}
	var b1 gen.ResearchBundleDetail
	_ = json.Unmarshal(r1.Body.Bytes(), &b1)

	// Confirm the stored record in sharedRepo has non-empty ID == Key.
	page, err := sharedRepo.List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("sharedRepo.List: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].ID == "" || page.Items[0].ID != page.Items[0].Key {
		t.Fatalf("expected 1 record with ID == Key, got %+v", page.Items)
	}

	r2 := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, map[string]string{"Idempotency-Key": "shared-create-1"}, payload)
	if r2.Code != http.StatusCreated || r2.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("create replay failed: status=%d replayed=%q", r2.Code, r2.Header().Get("Idempotency-Replayed"))
	}
	var b2 gen.ResearchBundleDetail
	_ = json.Unmarshal(r2.Body.Bytes(), &b2)
	if b2.Id != b1.Id {
		t.Fatalf("create replay returned different bundle id: %s vs %s", b2.Id, b1.Id)
	}

	// Payload mismatch -> 409 Conflict.
	rConflict := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, map[string]string{"Idempotency-Key": "shared-create-1"}, map[string]any{
		"bot_id": acmeBotID,
		"title":  "Different Title",
		"query":  "Must trigger 409.",
	})
	if rConflict.Code != http.StatusConflict {
		t.Fatalf("expected 409 on payload mismatch, got %d", rConflict.Code)
	}

	// Different principal in same tenant reusing the same key -> isolated (new bundle).
	rAdmin := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", adminAcme, map[string]string{"Idempotency-Key": "shared-create-1"}, payload)
	if rAdmin.Code != http.StatusCreated || rAdmin.Header().Get("Idempotency-Replayed") == "true" {
		t.Fatalf("expected isolated create for admin, got status=%d replayed=%q", rAdmin.Code, rAdmin.Header().Get("Idempotency-Replayed"))
	}

	// 2. CancelResearchBundle with shared MemoryRepo -> replay returns Idempotency-Replayed: true.
	c1 := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+b1.Id, ownerAcme, map[string]string{"Idempotency-Key": "shared-cancel-1"}, nil)
	if c1.Code != http.StatusOK {
		t.Fatalf("first cancel expected 200, got %d: %s", c1.Code, c1.Body.String())
	}
	c2 := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+b1.Id, ownerAcme, map[string]string{"Idempotency-Key": "shared-cancel-1"}, nil)
	if c2.Code != http.StatusOK || c2.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("cancel replay failed: status=%d replayed=%q", c2.Code, c2.Header().Get("Idempotency-Replayed"))
	}

	// 3. Failing Put on IdempotencyRepo is handled gracefully without panicking or failing committed create.
	failRepo := &failingIdemPutRepo{Repo: sharedRepo, putErr: errors.New("idempotency store unavailable")}
	fxFail := newTestFixture(t, func(cfg *research.Config) {
		cfg.Gatherer = nil
		cfg.IdempotencyRepo = failRepo
	})
	rFail := fxFail.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, map[string]string{"Idempotency-Key": "put-fail-1"}, payload)
	if rFail.Code != http.StatusCreated {
		t.Fatalf("expected 201 even when post-commit idempotency Put fails, got %d", rFail.Code)
	}
	if failRepo.putCalls.Load() != 1 {
		t.Fatalf("expected 1 Put attempt on IdempotencyRepo, got %d", failRepo.putCalls.Load())
	}
}

// TestWireAppProdcapTxIsolationFromForeignTx verifies Finding 4:
// When an earlier registration (such as mcpskills.WireCloud) already owns a.Tx
// and prodcapstore.WireCloud registered concrete *prodcap.ResearchBundleRepo,
// research.WireApp pairs prodcap repos with their own *prodcap.Store transaction
// manager rather than executing inside the foreign a.Tx (preventing Postgres
// RLS bypass and SQLite single-connection pool deadlocks).
func TestWireAppProdcapTxIsolationFromForeignTx(t *testing.T) {
	ctx := context.Background()
	fixedNow := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(fixedNow)

	dbPath := filepath.Join(t.TempDir(), "wire_tx_isolation.db")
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
		t.Fatalf("core.Migrate: %v", err)
	}
	sqlDB, _ := core.DB().DB()
	sqlDB.SetMaxOpenConns(1) // Enforce SQLite single-connection pool to catch any foreign-Tx deadlock immediately.
	if err := devices.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devices.MigrateSQLiteCloudTables: %v", err)
	}
	if err := storeprodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if _, err := approvals.OpenGORM(core.DB()); err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	_ = core.Accounts().Put(ctx, corestore.Account{ID: acmeAccountID, Name: "Acme", Slug: "acme", PlanID: "pro", CreatedAt: fixedNow})
	_ = core.Users().Put(ctx, corestore.User{ID: acmeOwnerID, Email: "owner@acme.test", AuthType: "sso", Status: "active", CreatedAt: fixedNow})
	if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("LoadDefault: %v", err)
	}
	botStore, err := storebots.New(core.DB(), storebots.DialectSQLite, storebots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	if err := botStore.Bots().Put(ports.WithAccount(ctx, acmeAccountID), storebots.Bot{
		ID: acmeBotID, AccountID: acmeAccountID, Name: "Atlas", Instructions: "Research",
		Models: storebots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	// Simulate mcpskills.WireCloud owning a.Tx AND prodcapstore.WireCloud registering
	// its repos onto a.Repos without overwriting a.Tx!
	foreignTx := &spyForeignTx{inner: core}
	separateProd, err := storeprodcap.NewFromGORM(core.DB(), storeprodcap.DialectSQLite, storeprodcap.WithClock(clk))
	if err != nil {
		t.Fatalf("prodcap.NewFromGORM: %v", err)
	}

	t.Setenv("HUGO_ENV", "local")
	t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
	a, err := app.New(
		ctx,
		app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
			BaseURL:     "https://hugo.localtest.me",
		},
		app.WithClock(clk),
		app.WithRegistrations(
			func(a *app.App) {
				a.Tx = foreignTx
				a.Repos.Register("core.store", core)
				a.Repos.Register(storeprodcap.RepoNameResearchBundles, separateProd.ResearchBundles())
				a.Repos.Register(storeprodcap.RepoNameGathererSources, separateProd.GathererSources())
				a.Repos.Register(storeprodcap.RepoNameGathererNotes, separateProd.GathererNotes())
			},
			enforcer.WireApp,
			research.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	// WireApp must have registered a paired *prodcap.Store as "prodcap.store".
	rawPS, ok := a.Repos.Lookup("prodcap.store")
	if !ok {
		t.Fatal("expected WireApp to register paired *prodcap.Store as prodcap.store")
	}
	if _, ok := rawPS.(*storeprodcap.Store); !ok {
		t.Fatalf("expected *prodcap.Store, got %T", rawPS)
	}

	rawEnf, _ := a.Repos.Lookup("authz.enforcer")
	wiredEnf := rawEnf.(*enforcer.Enforcer)
	if _, err := wiredEnf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("AddGroupingPolicy: %v", err)
	}
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")

	// Execute create + get + cancel against single-conn SQLite. If WireApp had paired
	// prodcap repos with foreignTx, SQLite would deadlock and foreignTx.calls would be > 0.
	rawBody, _ := json.Marshal(map[string]any{
		"bot_id": acmeBotID,
		"title":  "Tx Isolation Bundle",
		"query":  "Must run inside prodcap.Store.InTx, never foreign a.Tx.",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/research/bundles", bytes.NewReader(rawBody))
	req.Header.Set("Authorization", "Bearer "+ownerAcme)
	req.Header.Set("Content-Type", httpx.ContentTypeJSON)
	rec := httptest.NewRecorder()
	a.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var created gen.ResearchBundleDetail
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	delReq := httptest.NewRequest(http.MethodDelete, "/api/v1/research/bundles/"+created.Id, nil)
	delReq.Header.Set("Authorization", "Bearer "+ownerAcme)
	delRec := httptest.NewRecorder()
	a.Router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE expected 200, got %d: %s", delRec.Code, delRec.Body.String())
	}

	if foreignTx.calls.Load() != 0 {
		t.Fatalf("foreign a.Tx must NEVER be invoked for prodcap writes, got %d calls", foreignTx.calls.Load())
	}
}

// TestSignedExportURLRespectsStorageTierAndBlobExistence verifies Finding 5:
// signed Cloud download URLs and 302 redirects are emitted ONLY when
// storage_tier == "cloud" AND the artifact blob exists in Cloud storage.
func TestSignedExportURLRespectsStorageTierAndBlobExistence(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	fx := newTestFixture(t, func(cfg *research.Config) {
		cfg.Gatherer = nil
	})
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	now := fx.clock.Now().UTC()

	// Upload one real artifact blob into Cloud MemoryBlobs.
	info, err := fx.blobs.Put(acctCtx, bytes.NewReader([]byte("# Uploaded Cloud Deliverable\n")), "text/markdown")
	if err != nil {
		t.Fatalf("blobs.Put: %v", err)
	}
	uploadedSHA := "sha256:" + info.SHA256
	missingSHA := "sha256:" + strings.Repeat("a", 64)

	// 1. host-tier bundle (even with SHA matching a blob) -> NO export_url, redirect=true streams 200 compiled MD.
	hostID := storeprodcap.NewULID()
	if err := fx.prodStore.ResearchBundles().Put(acctCtx, storeprodcap.ResearchBundle{
		ID:              hostID,
		AccountID:       acmeAccountID,
		BotID:           acmeBotID,
		Title:           "Host Tier Bundle",
		Query:           "Local host deliverable only.",
		Status:          string(portprodcap.ResearchStatusDone),
		SubQuestions:    storeprodcap.JSONText(`["Q1"]`),
		Contradictions:  storeprodcap.JSONText(`[]`),
		ArtifactBlobSHA: &uploadedSHA,
		ArtifactFormat:  string(portprodcap.ArtifactFormatMD),
		StorageTier:     string(portprodcap.StorageTierHost),
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("put host bundle: %v", err)
	}

	getHost := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+hostID, ownerAcme, nil, nil)
	if getHost.Code != http.StatusOK {
		t.Fatalf("GET host bundle expected 200, got %d", getHost.Code)
	}
	var hostDetail gen.ResearchBundleDetail
	_ = json.Unmarshal(getHost.Body.Bytes(), &hostDetail)
	if hostDetail.ExportUrl != nil || hostDetail.ExportExpiresAt != nil {
		t.Fatalf("host-tier bundle must NOT emit export_url, got url=%v exp=%v", hostDetail.ExportUrl, hostDetail.ExportExpiresAt)
	}
	expHost := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+hostID+"/export?format=md&redirect=true", ownerAcme, nil, nil)
	if expHost.Code != http.StatusOK {
		t.Fatalf("host-tier redirect=true must fall through to 200 compiled deliverable, got %d", expHost.Code)
	}
	if !strings.Contains(expHost.Body.String(), "Host Tier Bundle") {
		t.Fatalf("expected compiled host-tier markdown, got %q", expHost.Body.String())
	}

	// 2. cloud-tier bundle whose ArtifactBlobSHA was NOT uploaded to GCS -> NO export_url, redirect=true streams 200.
	missingID := storeprodcap.NewULID()
	if err := fx.prodStore.ResearchBundles().Put(acctCtx, storeprodcap.ResearchBundle{
		ID:              missingID,
		AccountID:       acmeAccountID,
		BotID:           acmeBotID,
		Title:           "Unuploaded Cloud Bundle",
		Query:           "Artifact not yet synced to GCS.",
		Status:          string(portprodcap.ResearchStatusDone),
		SubQuestions:    storeprodcap.JSONText(`["Q1"]`),
		Contradictions:  storeprodcap.JSONText(`[]`),
		ArtifactBlobSHA: &missingSHA,
		ArtifactFormat:  string(portprodcap.ArtifactFormatMD),
		StorageTier:     string(portprodcap.StorageTierCloud),
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("put missing-blob bundle: %v", err)
	}

	getMissing := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+missingID, ownerAcme, nil, nil)
	if getMissing.Code != http.StatusOK {
		t.Fatalf("GET missing-blob bundle expected 200, got %d", getMissing.Code)
	}
	var missingDetail gen.ResearchBundleDetail
	_ = json.Unmarshal(getMissing.Body.Bytes(), &missingDetail)
	if missingDetail.ExportUrl != nil || missingDetail.ExportExpiresAt != nil {
		t.Fatalf("unuploaded cloud bundle must NOT emit export_url, got url=%v", missingDetail.ExportUrl)
	}
	expMissing := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+missingID+"/export?format=md&redirect=true", ownerAcme, nil, nil)
	if expMissing.Code != http.StatusOK {
		t.Fatalf("unuploaded cloud redirect=true must fall through to 200 compiled deliverable, got %d", expMissing.Code)
	}

	// 3. cloud-tier bundle with uploaded blob -> emits export_url AND returns 302 on redirect=true.
	readyID := storeprodcap.NewULID()
	if err := fx.prodStore.ResearchBundles().Put(acctCtx, storeprodcap.ResearchBundle{
		ID:              readyID,
		AccountID:       acmeAccountID,
		BotID:           acmeBotID,
		Title:           "Uploaded Cloud Bundle",
		Query:           "Artifact present in GCS.",
		Status:          string(portprodcap.ResearchStatusDone),
		SubQuestions:    storeprodcap.JSONText(`["Q1"]`),
		Contradictions:  storeprodcap.JSONText(`[]`),
		ArtifactBlobSHA: &uploadedSHA,
		ArtifactFormat:  string(portprodcap.ArtifactFormatMD),
		StorageTier:     string(portprodcap.StorageTierCloud),
		CreatedAt:       now,
		UpdatedAt:       now,
	}); err != nil {
		t.Fatalf("put ready cloud bundle: %v", err)
	}

	getReady := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+readyID, ownerAcme, nil, nil)
	if getReady.Code != http.StatusOK {
		t.Fatalf("GET ready bundle expected 200, got %d", getReady.Code)
	}
	var readyDetail gen.ResearchBundleDetail
	_ = json.Unmarshal(getReady.Body.Bytes(), &readyDetail)
	if readyDetail.ExportUrl == nil || !strings.Contains(*readyDetail.ExportUrl, info.SHA256) {
		t.Fatalf("expected signed export_url for uploaded cloud bundle, got %v", readyDetail.ExportUrl)
	}
	expReady := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+readyID+"/export?format=md&redirect=true", ownerAcme, nil, nil)
	if expReady.Code != http.StatusFound || !strings.Contains(expReady.Header().Get("Location"), info.SHA256) {
		t.Fatalf("expected 302 redirect for uploaded cloud bundle, got status=%d location=%q", expReady.Code, expReady.Header().Get("Location"))
	}
}

// TestIdempotencyReplayRefreshesExpiredSignedExportURL verifies Finding 6:
// Replaying CreateResearchBundle within the 24h idempotency window after the
// 5-minute signed URL TTL elapses re-signs export_url and export_expires_at
// freshly instead of serving an expired signed URL from the cached payload.
func TestIdempotencyReplayRefreshesExpiredSignedExportURL(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	fx := newTestFixture(t)

	reqBody := map[string]any{
		"bot_id":          acmeBotID,
		"title":           "Idempotent Signed Export Bundle",
		"query":           "Compare Q4 revenue figures.",
		"artifact_format": "md",
		"storage_tier":    "cloud",
	}

	t0 := fx.clock.Now().UTC()
	r1 := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, map[string]string{"Idempotency-Key": "resign-test-1"}, reqBody)
	if r1.Code != http.StatusCreated {
		t.Fatalf("initial create expected 201, got %d: %s", r1.Code, r1.Body.String())
	}
	var first gen.ResearchBundleDetail
	_ = json.Unmarshal(r1.Body.Bytes(), &first)
	if first.ExportUrl == nil || first.ExportExpiresAt == nil {
		t.Fatalf("expected initial signed export_url and export_expires_at, got %+v", first)
	}
	if !first.ExportExpiresAt.Equal(t0.Add(5 * time.Minute)) {
		t.Fatalf("expected initial export_expires_at=%v, got %v", t0.Add(5*time.Minute), *first.ExportExpiresAt)
	}

	// Advance clock by 1 hour (past 5-minute URL TTL, well inside 24h idempotency window).
	fx.clock.Advance(time.Hour)
	t1 := fx.clock.Now().UTC()

	r2 := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, map[string]string{"Idempotency-Key": "resign-test-1"}, reqBody)
	if r2.Code != http.StatusCreated || r2.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatalf("replay expected 201 + Idempotency-Replayed=true, got %d (%q)", r2.Code, r2.Header().Get("Idempotency-Replayed"))
	}
	var replayed gen.ResearchBundleDetail
	_ = json.Unmarshal(r2.Body.Bytes(), &replayed)
	if replayed.Id != first.Id {
		t.Fatalf("expected same bundle id %s, got %s", first.Id, replayed.Id)
	}
	if replayed.ExportUrl == nil || replayed.ExportExpiresAt == nil {
		t.Fatalf("expected freshly signed export_url on replay, got %+v", replayed)
	}
	if !replayed.ExportExpiresAt.After(t1) || !replayed.ExportExpiresAt.Equal(t1.Add(5*time.Minute)) {
		t.Fatalf("replay returned stale/expired export_expires_at=%v at now=%v (want %v)", *replayed.ExportExpiresAt, t1, t1.Add(5*time.Minute))
	}
}

// TestBusEventsUseCanonicalEventEnvelope verifies Finding 7:
// publishBundleEvent encodes research.bundle.updated events with
// gen.EncodeEventEnvelope so downstream subscribers decode them cleanly via
// gen.DecodeEventEnvelope.
func TestBusEventsUseCanonicalEventEnvelope(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	fx := newTestFixture(t, func(cfg *research.Config) {
		cfg.Gatherer = nil
	})

	sub, err := fx.bus.Subscribe(context.Background(), gatherer.EventSubjectResearchBundleUpdated)
	if err != nil {
		t.Fatalf("bus.Subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	// Create bundle (non-gatherer path publishes decomposing event).
	rCreate := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
		"bot_id": acmeBotID,
		"title":  "Event Envelope Test",
		"query":  "Verify canonical AsyncAPI event envelope.",
	})
	if rCreate.Code != http.StatusCreated {
		t.Fatalf("create expected 201, got %d: %s", rCreate.Code, rCreate.Body.String())
	}
	var created gen.ResearchBundleDetail
	_ = json.Unmarshal(rCreate.Body.Bytes(), &created)

	// Cancel bundle (publishes failed event).
	rCancel := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+created.Id, ownerAcme, nil, nil)
	if rCancel.Code != http.StatusOK {
		t.Fatalf("cancel expected 200, got %d: %s", rCancel.Code, rCancel.Body.String())
	}

	wantStatuses := []string{string(portprodcap.ResearchStatusDecomposing), string(portprodcap.ResearchStatusFailed)}
	for i, wantStatus := range wantStatuses {
		select {
		case msg := <-sub.Messages():
			env, decoded, err := gen.DecodeEventEnvelope(msg.Payload)
			if err != nil {
				t.Fatalf("event[%d] gen.DecodeEventEnvelope failed: %v (raw=%s)", i, err, string(msg.Payload))
			}
			if env.Type != string(gen.EventTypeResearchBundleUpdated) {
				t.Fatalf("event[%d] env.Type = %q, want %q", i, env.Type, gen.EventTypeResearchBundleUpdated)
			}
			if env.AccountID != acmeAccountID {
				t.Fatalf("event[%d] env.AccountID = %q, want %q", i, env.AccountID, acmeAccountID)
			}
			if env.BotID != acmeBotID {
				t.Fatalf("event[%d] env.BotID = %q, want %q", i, env.BotID, acmeBotID)
			}
			if env.At.IsZero() {
				t.Fatalf("event[%d] env.At must not be zero", i)
			}
			if env.Seq <= 0 {
				t.Fatalf("event[%d] env.Seq must be > 0, got %d", i, env.Seq)
			}
			ev, ok := decoded.(*gen.ResearchBundleUpdatedEvent)
			if !ok {
				t.Fatalf("event[%d] decoded type = %T, want *gen.ResearchBundleUpdatedEvent", i, decoded)
			}
			if ev.BundleID != created.Id || ev.Status != wantStatus {
				t.Fatalf("event[%d] payload = {bundle:%s status:%s}, want {bundle:%s status:%s}", i, ev.BundleID, ev.Status, created.Id, wantStatus)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("timed out waiting for event[%d] (%s)", i, wantStatus)
		}
	}
}

type stubComputerRepo struct {
	items map[string]computers.Computer
}

func (s *stubComputerRepo) Get(_ context.Context, id string) (computers.Computer, error) {
	if c, ok := s.items[id]; ok {
		return c, nil
	}
	return computers.Computer{}, ports.ErrNotFound
}

// TestStoreDeviceResolverStrictBotScopingAndExpiredLease verifies Bugbot Round 2
// Finding 1 & Round 3 Finding 1:
//   - StoreDeviceResolver never scans or falls back to unrelated tenant devices;
//   - cloud-placed bots always return "" (executing h.gatherer.StartBundle in cloud);
//   - host/local bots accept desktop/server leases (live or expired) and REJECT
//     stale companion failover leases;
//   - companion bots accept companion-kind leases (matching bot.ComputerID when
//     bound) and fall through stale desktop or mismatched leases to bot.ComputerID;
//   - hybrid bots prefer a live non-revoked lease, then bot.ComputerID on expired/
//     absent lease, else fall back to the bot's own non-revoked leased device.
func TestStoreDeviceResolverStrictBotScopingAndExpiredLease(t *testing.T) {
	const (
		cloudBotID             = "01J0CLDB000000000000000001"
		unleasedHostBotID      = "01J0HSTB000000000000000002"
		expiredCompLeaseBotID  = "01J0EXPB000000000000000003"
		revokedLeaseBotID      = "01J0REVB000000000000000004"
		unleasedCompBotID      = "01J0CMPB000000000000000005"
		boundCompBotID         = "01J0BCMB000000000000000006"
		hostStaleCompLeaseID   = "01J0HSTC000000000000000007"
		localDesktopLeaseID    = "01J0LOCD000000000000000008"
		compStaleDeskNoCompID  = "01J0CSDN000000000000000009"
		compStaleDeskWithCmpID = "01J0CSDW000000000000000010"
		compMismatchedLeaseID  = "01J0CMIS000000000000000011"
		hybridLiveDesktopID    = "01J0HYBL000000000000000012"
		hybridExpWithCompID    = "01J0HYBE000000000000000013"
		hybridNoLeaseCompID    = "01J0HYBN000000000000000014"
		hybridExpNoCompID      = "01J0HYBF000000000000000015"
		compGoneCompID         = "01J0CGON000000000000000016"
		compGoneWithLeaseID    = "01J0CGOL000000000000000017"
		compHostRoleCompID     = "01J0CHST000000000000000018"
		compDesktopDevCompID   = "01J0CDSK000000000000000019"
		hybridGoneCompID       = "01J0HGON000000000000000020"
		hybridGoneWithLeaseID  = "01J0HGOL000000000000000021"
		hybridHostRoleCompID   = "01J0HHST000000000000000022"
		hybridDesktopDevCompID = "01J0HDSK000000000000000023"
		hybridReboundLiveID    = "01J0HRBL000000000000000024"
		hybridReboundExpID     = "01J0HRBE000000000000000025"
		hybridClearedLiveID    = "01J0HCLL000000000000000026"
		failoverClearedExpID   = "01J0FCLE000000000000000027"
		failoverMatchingLiveID = "01J0FMAT000000000000000028"
		hybridExpDeskGoneCmpID = "01J0HEDG000000000000000029"

		boundComputerID      = "01J0COMP000000000000000001"
		goneComputerID       = "01J0COMP000000000000000002"
		hostRoleComputerID   = "01J0COMP000000000000000003"
		desktopDevComputerID = "01J0COMP000000000000000004"
		unrelatedTenantDevID = acmeDeviceID
		desktopDevID         = acmeSecondDeviceID
		botSpecificCompanion = "01J0DEV0000000000000000009"
	)

	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	fwd := &stubForwarder{offline: true}
	cmds := &stubCommands{}
	compDev := botSpecificCompanion
	desktopDev := desktopDevID
	compID := boundComputerID
	goneCompID := goneComputerID
	hostRoleCompID := hostRoleComputerID
	desktopDevCompID := desktopDevComputerID

	fx := newTestFixture(t, func(cfg *research.Config) {
		cfg.Forwarder = fwd
		cfg.Commands = cmds
	})
	fixedNow := fx.clock.Now().UTC()
	compRepo := &stubComputerRepo{
		items: map[string]computers.Computer{
			boundComputerID: {
				ID:        boundComputerID,
				AccountID: acmeAccountID,
				Name:      "atlas-box",
				Provider:  "fly",
				Size:      "standard",
				State:     "running",
				Role:      "companion",
				DeviceID:  &compDev,
				CreatedAt: fixedNow,
			},
			goneComputerID: {
				ID:        goneComputerID,
				AccountID: acmeAccountID,
				Name:      "destroyed-box",
				Provider:  "fly",
				Size:      "standard",
				State:     string(ports.StateGone),
				Role:      "companion",
				DeviceID:  &compDev,
				CreatedAt: fixedNow,
			},
			hostRoleComputerID: {
				ID:        hostRoleComputerID,
				AccountID: acmeAccountID,
				Name:      "host-role-box",
				Provider:  "fly",
				Size:      "standard",
				State:     "running",
				Role:      "host",
				DeviceID:  &compDev,
				CreatedAt: fixedNow,
			},
			desktopDevComputerID: {
				ID:        desktopDevComputerID,
				AccountID: acmeAccountID,
				Name:      "desktop-backed-box",
				Provider:  "fly",
				Size:      "standard",
				State:     "running",
				Role:      "companion",
				DeviceID:  &desktopDev,
				CreatedAt: fixedNow,
			},
		},
	}
	devStoreRef := fx.devStore
	botStoreRef := fx.botStore

	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	// Seed a dedicated companion-kind device (acmeSecondDeviceID is desktop-kind).
	if err := devStoreRef.Devices.Put(acmeCtx, devices.Device{
		ID: botSpecificCompanion, AccountID: acmeAccountID, Name: "atlas-companion-box",
		Kind: devices.DeviceKindCompanion, PublicKey: []byte("atlas-comp-pub"), CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("seed botSpecificCompanion: %v", err)
	}

	for _, b := range []storebots.Bot{
		{ID: cloudBotID, AccountID: acmeAccountID, Name: "CloudBot", Instructions: "Cloud", Models: storebots.JSON(`{}`), Placement: "cloud", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: unleasedHostBotID, AccountID: acmeAccountID, Name: "HostUnleased", Instructions: "Host", Models: storebots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: expiredCompLeaseBotID, AccountID: acmeAccountID, Name: "OfflineCompBot", Instructions: "Offline", Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: revokedLeaseBotID, AccountID: acmeAccountID, Name: "RevokedLeaseBot", Instructions: "Revoked", Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: unleasedCompBotID, AccountID: acmeAccountID, Name: "UnleasedCompBot", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: boundCompBotID, AccountID: acmeAccountID, Name: "BoundCompBot", Instructions: "BoundComp", Models: storebots.JSON(`{}`), Placement: "companion", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hostStaleCompLeaseID, AccountID: acmeAccountID, Name: "HostStaleComp", Instructions: "Host", Models: storebots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: localDesktopLeaseID, AccountID: acmeAccountID, Name: "LocalDesktop", Instructions: "Local", Models: storebots.JSON(`{}`), Placement: "local", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: compStaleDeskNoCompID, AccountID: acmeAccountID, Name: "CompStaleDeskNoComp", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: compStaleDeskWithCmpID, AccountID: acmeAccountID, Name: "CompStaleDeskWithComp", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: compMismatchedLeaseID, AccountID: acmeAccountID, Name: "CompMismatch", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridLiveDesktopID, AccountID: acmeAccountID, Name: "HybridLive", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridExpWithCompID, AccountID: acmeAccountID, Name: "HybridExpComp", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridNoLeaseCompID, AccountID: acmeAccountID, Name: "HybridNoLease", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridExpNoCompID, AccountID: acmeAccountID, Name: "HybridExpFallback", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		// Round 4 Finding 1: gone / host-role / non-companion computer devices MUST NOT be resolved.
		{ID: compGoneCompID, AccountID: acmeAccountID, Name: "CompGone", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ComputerID: &goneCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: compGoneWithLeaseID, AccountID: acmeAccountID, Name: "CompGoneLease", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ComputerID: &goneCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: compHostRoleCompID, AccountID: acmeAccountID, Name: "CompHostRole", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ComputerID: &hostRoleCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: compDesktopDevCompID, AccountID: acmeAccountID, Name: "CompDesktopDev", Instructions: "Comp", Models: storebots.JSON(`{}`), Placement: "companion", ComputerID: &desktopDevCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridGoneCompID, AccountID: acmeAccountID, Name: "HybridGone", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &goneCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridGoneWithLeaseID, AccountID: acmeAccountID, Name: "HybridGoneLease", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &goneCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridHostRoleCompID, AccountID: acmeAccountID, Name: "HybridHostRole", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &hostRoleCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridDesktopDevCompID, AccountID: acmeAccountID, Name: "HybridDesktopDev", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &desktopDevCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		// Round 4 Finding 2: hybrid / host_with_failover companion leases must match bot.ComputerID.
		{ID: hybridReboundLiveID, AccountID: acmeAccountID, Name: "HybridReboundLive", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridReboundExpID, AccountID: acmeAccountID, Name: "HybridReboundExp", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridClearedLiveID, AccountID: acmeAccountID, Name: "HybridClearedLive", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: failoverClearedExpID, AccountID: acmeAccountID, Name: "FailoverClearedExp", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "host_with_failover", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: failoverMatchingLiveID, AccountID: acmeAccountID, Name: "FailoverMatchLive", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "host_with_failover", ComputerID: &compID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: hybridExpDeskGoneCmpID, AccountID: acmeAccountID, Name: "HybridExpDeskGone", Instructions: "Hybrid", Models: storebots.JSON(`{}`), Placement: "hybrid", ComputerID: &goneCompID, ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
	} {
		if err := botStoreRef.Bots().Put(acmeCtx, b); err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}

	for _, l := range []devices.BotLease{
		{BotID: cloudBotID, AccountID: acmeAccountID, DeviceID: unrelatedTenantDevID, Fence: 1, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: expiredCompLeaseBotID, AccountID: acmeAccountID, DeviceID: botSpecificCompanion, Fence: 3, ExpiresAt: fixedNow.Add(-10 * time.Minute)},
		{BotID: revokedLeaseBotID, AccountID: acmeAccountID, DeviceID: acmeRevokedDeviceID, Fence: 2, ExpiresAt: fixedNow.Add(time.Hour)},
		// Stale companion failover lease on a host-placed bot -> MUST be rejected!
		{BotID: hostStaleCompLeaseID, AccountID: acmeAccountID, DeviceID: unrelatedTenantDevID, Fence: 2, ExpiresAt: fixedNow.Add(time.Hour)},
		// Expired desktop lease on a local-placed bot -> MUST route to desktopDevID!
		{BotID: localDesktopLeaseID, AccountID: acmeAccountID, DeviceID: desktopDevID, Fence: 2, ExpiresAt: fixedNow.Add(-5 * time.Minute)},
		// Stale desktop lease on companion-placed bots -> MUST NOT route to desktopDevID!
		{BotID: compStaleDeskNoCompID, AccountID: acmeAccountID, DeviceID: desktopDevID, Fence: 2, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: compStaleDeskWithCmpID, AccountID: acmeAccountID, DeviceID: desktopDevID, Fence: 2, ExpiresAt: fixedNow.Add(time.Hour)},
		// Mismatched companion lease (unrelatedTenantDevID != bound botSpecificCompanion) -> falls through to bot.ComputerID!
		{BotID: compMismatchedLeaseID, AccountID: acmeAccountID, DeviceID: unrelatedTenantDevID, Fence: 2, ExpiresAt: fixedNow.Add(time.Hour)},
		// Hybrid placement cases:
		{BotID: hybridLiveDesktopID, AccountID: acmeAccountID, DeviceID: desktopDevID, Fence: 5, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: hybridExpWithCompID, AccountID: acmeAccountID, DeviceID: desktopDevID, Fence: 5, ExpiresAt: fixedNow.Add(-5 * time.Minute)},
		{BotID: hybridExpNoCompID, AccountID: acmeAccountID, DeviceID: desktopDevID, Fence: 5, ExpiresAt: fixedNow.Add(-5 * time.Minute)},
		// Round 4 cases: leftover companion leases on gone/rebound/cleared bots:
		{BotID: compGoneWithLeaseID, AccountID: acmeAccountID, DeviceID: botSpecificCompanion, Fence: 6, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: hybridGoneWithLeaseID, AccountID: acmeAccountID, DeviceID: botSpecificCompanion, Fence: 6, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: hybridReboundLiveID, AccountID: acmeAccountID, DeviceID: unrelatedTenantDevID, Fence: 6, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: hybridReboundExpID, AccountID: acmeAccountID, DeviceID: unrelatedTenantDevID, Fence: 6, ExpiresAt: fixedNow.Add(-5 * time.Minute)},
		{BotID: hybridClearedLiveID, AccountID: acmeAccountID, DeviceID: unrelatedTenantDevID, Fence: 6, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: failoverClearedExpID, AccountID: acmeAccountID, DeviceID: unrelatedTenantDevID, Fence: 6, ExpiresAt: fixedNow.Add(-5 * time.Minute)},
		{BotID: failoverMatchingLiveID, AccountID: acmeAccountID, DeviceID: botSpecificCompanion, Fence: 6, ExpiresAt: fixedNow.Add(time.Hour)},
		{BotID: hybridExpDeskGoneCmpID, AccountID: acmeAccountID, DeviceID: desktopDevID, Fence: 6, ExpiresAt: fixedNow.Add(-5 * time.Minute)},
	} {
		if err := devStoreRef.BotLeases.Put(acmeCtx, l); err != nil {
			t.Fatalf("seed lease %s: %v", l.BotID, err)
		}
	}

	resolver := research.NewStoreDeviceResolver(botStoreRef.Bots(), devStoreRef.Devices, devStoreRef.BotLeases, compRepo, fx.clock)

	cases := []struct {
		name   string
		botID  string
		wantID string
	}{
		{name: "cloud_placed_returns_empty_even_with_live_lease_and_computer", botID: cloudBotID, wantID: ""},
		{name: "unleased_host_bot_never_jumps_to_unrelated_tenant_device", botID: unleasedHostBotID, wantID: ""},
		{name: "host_bot_rejects_stale_companion_failover_lease", botID: hostStaleCompLeaseID, wantID: ""},
		{name: "local_bot_routes_to_non_companion_desktop_lease_even_when_expired", botID: localDesktopLeaseID, wantID: desktopDevID},
		{name: "companion_expired_companion_lease_keeps_routing_to_own_companion", botID: expiredCompLeaseBotID, wantID: botSpecificCompanion},
		{name: "companion_rejects_stale_desktop_lease_when_unbound", botID: compStaleDeskNoCompID, wantID: ""},
		{name: "companion_falls_through_stale_desktop_lease_to_bound_computer", botID: compStaleDeskWithCmpID, wantID: botSpecificCompanion},
		{name: "companion_falls_through_mismatched_companion_lease_to_bound_computer", botID: compMismatchedLeaseID, wantID: botSpecificCompanion},
		{name: "revoked_leased_device_never_falls_back_to_other_device", botID: revokedLeaseBotID, wantID: ""},
		{name: "companion_without_lease_or_computer_returns_empty", botID: unleasedCompBotID, wantID: ""},
		{name: "companion_with_bound_computer_resolves_its_own_device", botID: boundCompBotID, wantID: botSpecificCompanion},
		{name: "hybrid_prefers_live_desktop_lease_over_bound_computer", botID: hybridLiveDesktopID, wantID: desktopDevID},
		{name: "hybrid_fails_over_to_bound_computer_when_lease_expired", botID: hybridExpWithCompID, wantID: botSpecificCompanion},
		{name: "hybrid_resolves_bound_computer_when_no_lease_exists", botID: hybridNoLeaseCompID, wantID: botSpecificCompanion},
		{name: "hybrid_falls_back_to_expired_non_revoked_lease_when_no_computer", botID: hybridExpNoCompID, wantID: desktopDevID},
		{name: "companion_rejects_gone_computer", botID: compGoneCompID, wantID: ""},
		{name: "companion_rejects_live_lease_when_bound_computer_is_gone", botID: compGoneWithLeaseID, wantID: ""},
		{name: "companion_rejects_host_role_computer", botID: compHostRoleCompID, wantID: ""},
		{name: "companion_rejects_computer_backed_by_desktop_device", botID: compDesktopDevCompID, wantID: ""},
		{name: "hybrid_rejects_gone_computer", botID: hybridGoneCompID, wantID: ""},
		{name: "hybrid_rejects_live_lease_when_bound_computer_is_gone", botID: hybridGoneWithLeaseID, wantID: ""},
		{name: "hybrid_rejects_host_role_computer", botID: hybridHostRoleCompID, wantID: ""},
		{name: "hybrid_rejects_computer_backed_by_desktop_device", botID: hybridDesktopDevCompID, wantID: ""},
		{name: "hybrid_ignores_live_stale_companion_lease_and_uses_rebound_computer", botID: hybridReboundLiveID, wantID: botSpecificCompanion},
		{name: "hybrid_ignores_expired_stale_companion_lease_and_uses_rebound_computer", botID: hybridReboundExpID, wantID: botSpecificCompanion},
		{name: "hybrid_rejects_live_companion_lease_when_computer_id_cleared", botID: hybridClearedLiveID, wantID: ""},
		{name: "host_with_failover_rejects_expired_companion_lease_when_computer_id_cleared", botID: failoverClearedExpID, wantID: ""},
		{name: "host_with_failover_accepts_live_companion_lease_matching_bound_computer", botID: failoverMatchingLiveID, wantID: botSpecificCompanion},
		{name: "hybrid_with_gone_computer_still_falls_back_to_expired_desktop_lease", botID: hybridExpDeskGoneCmpID, wantID: desktopDevID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := resolver.ResolveDevice(context.Background(), acmeAccountID, tc.botID)
			if err != nil {
				t.Fatalf("ResolveDevice(%s): %v", tc.botID, err)
			}
			if got != tc.wantID {
				t.Fatalf("ResolveDevice(%s) = %q, want %q", tc.botID, got, tc.wantID)
			}
		})
	}

	// End-to-end handler check with StoreDeviceResolver + local Gatherer + offline Forwarder + Commands:
	// 1. Cloud-placed bot runs h.gatherer.StartBundle directly in cloud (dispatch_mode=local, status=done, zero forwards/queues).
	// 2. Unleased host bot also runs h.gatherer.StartBundle directly in cloud (dispatch_mode=local, zero forwards/queues).
	// 3. Disconnected companion bot with EXPIRED companion lease routes to Forwarder -> ErrBotOffline -> Commands.Enqueue on botSpecificCompanion!
	var e2eResolver research.DeviceResolver
	e2e := newTestFixture(t, func(cfg *research.Config) {
		cfg.Forwarder = fwd
		cfg.Commands = cmds
		cfg.DeviceResolver = funcDeviceResolver(func(ctx context.Context, acctID, bID string) (string, error) {
			return e2eResolver.ResolveDevice(ctx, acctID, bID)
		})
	})
	e2eResolver = research.NewStoreDeviceResolver(e2e.botStore.Bots(), e2e.devStore.Devices, e2e.devStore.BotLeases, compRepo, e2e.clock)
	e2eAcmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if err := e2e.devStore.Devices.Put(e2eAcmeCtx, devices.Device{
		ID: botSpecificCompanion, AccountID: acmeAccountID, Name: "atlas-companion-box",
		Kind: devices.DeviceKindCompanion, PublicKey: []byte("atlas-comp-pub"), CreatedAt: fixedNow,
	}); err != nil {
		t.Fatalf("seed e2e botSpecificCompanion: %v", err)
	}
	for _, b := range []storebots.Bot{
		{ID: cloudBotID, AccountID: acmeAccountID, Name: "CloudBot", Instructions: "Cloud", Models: storebots.JSON(`{}`), Placement: "cloud", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: unleasedHostBotID, AccountID: acmeAccountID, Name: "HostUnleased", Instructions: "Host", Models: storebots.JSON(`{}`), Placement: "host", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
		{ID: expiredCompLeaseBotID, AccountID: acmeAccountID, Name: "OfflineBot", Instructions: "Offline", Models: storebots.JSON(`{}`), Placement: "companion", ApprovalMode: "auto", MemoryOn: true, Version: 1, CreatedAt: fixedNow},
	} {
		if err := e2e.botStore.Bots().Put(e2eAcmeCtx, b); err != nil {
			t.Fatalf("seed e2e bot %s: %v", b.ID, err)
		}
	}
	if err := e2e.devStore.BotLeases.Put(e2eAcmeCtx, devices.BotLease{
		BotID:     expiredCompLeaseBotID,
		AccountID: acmeAccountID,
		DeviceID:  botSpecificCompanion,
		Fence:     4,
		ExpiresAt: fixedNow.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("seed expired lease: %v", err)
	}

	// Cloud-placed bot -> runs local gatherer in cloud!
	rCloud := e2e.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{"bot_id": cloudBotID, "title": "Cloud Bot Run", "query": "Run locally in cloud."})
	if rCloud.Code != http.StatusCreated {
		t.Fatalf("cloud bot create expected 201, got %d: %s", rCloud.Code, rCloud.Body.String())
	}
	var bCloud gen.ResearchBundleDetail
	_ = json.Unmarshal(rCloud.Body.Bytes(), &bCloud)
	if bCloud.DispatchMode == nil || *bCloud.DispatchMode != gen.ResearchBundleDetailDispatchModeLocal || bCloud.Status != gen.ResearchStatusDone {
		t.Fatalf("cloud bot expected dispatch_mode=local status=done, got mode=%v status=%s", bCloud.DispatchMode, bCloud.Status)
	}
	if len(fwd.requests) != 0 || len(cmds.enqueued) != 0 {
		t.Fatalf("cloud bot must not forward or queue to any device, got fwd=%v cmds=%v", fwd.requests, cmds.enqueued)
	}

	// Unleased host bot -> also runs local gatherer in cloud, never misroutes to unrelatedTenantDevID!
	rHost := e2e.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{"bot_id": unleasedHostBotID, "title": "Unleased Host Run", "query": "Must not jump to another bot device."})
	if rHost.Code != http.StatusCreated {
		t.Fatalf("unleased host bot create expected 201, got %d: %s", rHost.Code, rHost.Body.String())
	}
	var bHost gen.ResearchBundleDetail
	_ = json.Unmarshal(rHost.Body.Bytes(), &bHost)
	if bHost.DispatchMode == nil || *bHost.DispatchMode != gen.ResearchBundleDetailDispatchModeLocal || bHost.Status != gen.ResearchStatusDone {
		t.Fatalf("unleased host bot expected dispatch_mode=local status=done, got mode=%v status=%s", bHost.DispatchMode, bHost.Status)
	}
	if len(fwd.requests) != 0 || len(cmds.enqueued) != 0 {
		t.Fatalf("unleased host bot must not forward or queue to any device, got fwd=%v cmds=%v", fwd.requests, cmds.enqueued)
	}

	// Expired-lease companion bot -> forwards to botSpecificCompanion -> ErrBotOffline -> enqueues research.bundle.start on botSpecificCompanion!
	rExp := e2e.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{"bot_id": expiredCompLeaseBotID, "title": "Offline Companion Run", "query": "Queue to bot own device despite expired lease."})
	if rExp.Code != http.StatusCreated {
		t.Fatalf("expired-lease bot create expected 201, got %d: %s", rExp.Code, rExp.Body.String())
	}
	var bExp gen.ResearchBundleDetail
	_ = json.Unmarshal(rExp.Body.Bytes(), &bExp)
	if bExp.DispatchMode == nil || *bExp.DispatchMode != gen.ResearchBundleDetailDispatchModeQueued {
		t.Fatalf("expired-lease bot expected dispatch_mode=queued, got %v", bExp.DispatchMode)
	}
	if len(cmds.enqueued) != 1 || cmds.enqueued[0].DeviceID != botSpecificCompanion || cmds.enqueued[0].Type != "research.bundle.start" {
		t.Fatalf("expected queued start on %s, got %+v", botSpecificCompanion, cmds.enqueued)
	}
}

type funcDeviceResolver func(ctx context.Context, accountID, botID string) (string, error)

func (f funcDeviceResolver) ResolveDevice(ctx context.Context, accountID, botID string) (string, error) {
	return f(ctx, accountID, botID)
}

// TestCancelPinnedRevokedDeviceDoesNotFallbackToOtherDevice verifies Bugbot Round 2
// Finding 3: when a bundle was pinned to a specific device at create time and that
// device is subsequently revoked, CancelResearchBundle marks the bundle failed and
// returns immediately without falling back to DeviceResolver or sending a cancel to
// an unrelated device that never hosted the bundle.
func TestCancelPinnedRevokedDeviceDoesNotFallbackToOtherDevice(t *testing.T) {
	ownerAcme := mintToken(t, acmeOwnerID, "owner@acme.test", acmeAccountID, "acme")
	fwd := &stubForwarder{offline: false}
	cmds := &stubCommands{}

	var fx *testFixture
	fx = newTestFixture(t, func(cfg *research.Config) {
		cfg.Gatherer = nil
		cfg.Forwarder = fwd
		cfg.Commands = cmds
		// DeviceResolver resolves acmeBotID to active acmeDeviceID (different from explicit target acmeSecondDeviceID).
		cfg.DeviceResolver = funcDeviceResolver(func(context.Context, string, string) (string, error) {
			return acmeDeviceID, nil
		})
	})

	// 1. Create bundle explicitly pinned to acmeSecondDeviceID -> forwarded to acmeSecondDeviceID.
	rCreate := fx.doJSON(t, http.MethodPost, "/api/v1/research/bundles", ownerAcme, nil, map[string]any{
		"bot_id":    acmeBotID,
		"device_id": acmeSecondDeviceID,
		"title":     "Pinned Target Bundle",
		"query":     "Verify cancel does not fallback after pinned device revocation.",
	})
	if rCreate.Code != http.StatusCreated {
		t.Fatalf("create expected 201, got %d: %s", rCreate.Code, rCreate.Body.String())
	}
	var created gen.ResearchBundleDetail
	_ = json.Unmarshal(rCreate.Body.Bytes(), &created)
	if len(fwd.requests) != 1 || !strings.HasSuffix(fwd.requests[0], "@"+acmeSecondDeviceID) {
		t.Fatalf("expected initial start forward to %s, got %v", acmeSecondDeviceID, fwd.requests)
	}

	// 2. Revoke acmeSecondDeviceID while acmeDeviceID (DeviceResolver target) stays active!
	acmeCtx := ports.WithAccount(context.Background(), acmeAccountID)
	now := fx.clock.Now().UTC()
	revokedAt := now.Add(time.Minute)
	if err := fx.devStore.Devices.Put(acmeCtx, devices.Device{
		ID:        acmeSecondDeviceID,
		AccountID: acmeAccountID,
		Name:      "acme-second-revoked",
		Kind:      devices.DeviceKindDesktop,
		PublicKey: []byte("pk-acme-2"),
		CreatedAt: now,
		RevokedAt: &revokedAt,
	}); err != nil {
		t.Fatalf("revoke acmeSecondDeviceID: %v", err)
	}

	// 3. Cancel bundle -> must succeed with status=failed and MUST NOT forward or enqueue cancel to acmeDeviceID!
	rCancel := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+created.Id, ownerAcme, nil, nil)
	if rCancel.Code != http.StatusOK {
		t.Fatalf("cancel expected 200, got %d: %s", rCancel.Code, rCancel.Body.String())
	}
	var cancelled gen.ResearchBundle
	_ = json.Unmarshal(rCancel.Body.Bytes(), &cancelled)
	if cancelled.Status != gen.ResearchStatusFailed {
		t.Fatalf("cancelled status = %s, want failed", cancelled.Status)
	}

	// 4. Observe terminal bundle via GET/LIST and call DELETE a second time: pin must stay
	//    retained AND already-terminal cancel must still NEVER fallback to acmeDeviceID!
	if rGet := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles/"+created.Id, ownerAcme, nil, nil); rGet.Code != http.StatusOK {
		t.Fatalf("get expected 200, got %d", rGet.Code)
	}
	if rList := fx.doJSON(t, http.MethodGet, "/api/v1/research/bundles", ownerAcme, nil, nil); rList.Code != http.StatusOK {
		t.Fatalf("list expected 200, got %d", rList.Code)
	}
	if rCancel2 := fx.doJSON(t, http.MethodDelete, "/api/v1/research/bundles/"+created.Id, ownerAcme, nil, nil); rCancel2.Code != http.StatusOK {
		t.Fatalf("second cancel expected 200, got %d: %s", rCancel2.Code, rCancel2.Body.String())
	}
	if len(fwd.requests) != 1 {
		t.Fatalf("cancel after pinned device revocation MUST NOT forward to fallback device; got forwards=%v", fwd.requests)
	}
	if len(cmds.enqueued) != 0 {
		t.Fatalf("cancel after pinned device revocation MUST NOT enqueue to fallback device; got enqueued=%+v", cmds.enqueued)
	}
}
