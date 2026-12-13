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

	appStore, err := approvals.OpenGORM(core.DB(), approvals.WithClock(clk), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	auditRec := audit.New(appStore.AuditChain(), audit.WithClock(clk), audit.WithLogger(logger))

	// Seed accounts and users.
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
		Tx:             prodStore,
		Blobs:          blobs,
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
	if canceled.Status != gen.Failed {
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
	if after.Status == gen.Failed {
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
	if bOnline.DispatchMode == nil || *bOnline.DispatchMode != gen.Forwarded {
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
	if bOffline.DispatchMode == nil || *bOffline.DispatchMode != gen.Queued {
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
