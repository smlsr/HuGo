package signin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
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
	"gorm.io/gorm"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	apisignin "github.com/hugo-ai/hugo/internal/cloud/api/signin"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

const (
	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	acmeAccountID   = "01J00000000000000000ACME01"
	globexAccountID = "01J00000000000000000GBEX01"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeAdminID    = "01J00000000000000000000002"
	acmeMemberID   = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	acmeApproverID = "01J00000000000000000000005"
	acmeOperatorID = "01J00000000000000000000006"
	globexOwnerID  = "01J00000000000000000000007"

	acmeBotID         = "01J00000000000000000000101"
	globexBotID       = "01J00000000000000000000102"
	acmeComputerID    = "01J00000000000000000000201"
	globexComputerID  = "01J00000000000000000000202"
	acmeDeviceID      = "01J00000000000000000000301"
	globexDeviceID    = "01J00000000000000000000302"
	acmeSignInID1     = "01J00000000000000000000401"
	acmeSignInID2     = "01J00000000000000000000402"
	acmeSignInID3     = "01J00000000000000000000403"
	globexSignInID1   = "01J00000000000000000000499"
	missingULID       = "01J00000000000000000000501"
	acmeVaultSecretID = "01J00000000000000000000601"
	acmePolicyID1     = "01J00000000000000000000701"
)

type testFixture struct {
	t           *testing.T
	db          *gorm.DB
	core        *corestore.Store
	computers   *computers.Store
	backends    *browserbackends.Store
	prodcap     *prodcapstore.Store
	approvals   *approvals.Store
	auditor     enforcer.AuditRecorder
	enforcer    *enforcer.Enforcer
	auth        enforcer.Authenticator
	mfaBroker   *prodcapfake.MemoryMFABroker
	bus         *corefakes.MemoryBus
	commands    *corefakes.MemoryCommands
	forwarder   *corefakes.FakeForwarder
	clock       *corefakes.FakeClock
	secrets     *corefakes.MemorySecrets
	idemRepo    *corefakes.MemoryRepo[httpx.IdempotencyRecord]
	logBuf      *lockedBuffer
	logger      *slog.Logger
	spec        *openapi3.T
	specRouter  routers.Router
	handler     *apisignin.Handler
	server      *httptest.Server
	baseURL     string
	forbidden   []string
	refreshFunc apisignin.LiveViewRefreshFunc
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type fixtureOpts struct {
	useEphemeralBroker bool
	wireForwarder      bool
	wireCommands       bool
	wireIdempotency    bool
	forbiddenSecrets   []string
	refreshFunc        apisignin.LiveViewRefreshFunc
	botActions         apisignin.BotActions
}

func setupTestFixture(t *testing.T, opts fixtureOpts) *testFixture {
	t.Helper()
	ctx := context.Background()

	root := findRepoRoot(t)
	logBuf := &lockedBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)

	dbPath := filepath.Join(t.TempDir(), "signin_test.sqlite")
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

	compStore, err := computers.NewStore(core.DB(), computers.DialectSQLite, computers.WithLogger(logger))
	if err != nil {
		t.Fatalf("computers.NewStore: %v", err)
	}

	secStore := corefakes.NewMemorySecrets(map[string]string{
		browserbackends.DefaultKMSKeySecretRef: strings.Repeat("42", 32),
	})
	wrapper, err := browserbackends.NewSecretKMSWrapper(secStore, browserbackends.DefaultKMSKeySecretRef)
	if err != nil {
		t.Fatalf("NewSecretKMSWrapper: %v", err)
	}
	cipher, err := browserbackends.NewEnvelopeCipher(wrapper)
	if err != nil {
		t.Fatalf("NewEnvelopeCipher: %v", err)
	}
	bStore, err := browserbackends.NewStore(core.DB(), browserbackends.DialectSQLite,
		browserbackends.WithLogger(logger),
		browserbackends.WithClock(clk),
		browserbackends.WithCipher(cipher),
	)
	if err != nil {
		t.Fatalf("browserbackends.NewStore: %v", err)
	}

	pStore, err := prodcapstore.NewFromGORM(core.DB(), prodcapstore.DialectSQLite,
		prodcapstore.WithLogger(logger),
		prodcapstore.WithClock(clk),
	)
	if err != nil {
		t.Fatalf("prodcap.NewFromGORM: %v", err)
	}

	appStore, err := approvals.OpenGORM(core.DB(), approvals.WithLogger(logger), approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	auditor := enforcer.NewAuditChainAdapter(appStore.AuditChain())

	// Load canonical Casbin p rows from config/casbin/policy.csv.
	if _, err := authzload.NewLoader(core, logger).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     core.DB(),
		Logger: logger,
		Clock:  clk,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	// Seed accounts, users, Casbin g role grants, bots, and computers.
	seedTenantFixtures(t, ctx, core, compStore, enf, now)

	auth, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      core,
		Clock:      clk,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	specPath := filepath.Join(root, "api", "openapi", "hugo.v1.yaml")
	specLoader := openapi3.NewLoader()
	specLoader.IsExternalRefsAllowed = true
	specDoc, err := specLoader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := specDoc.Validate(ctx, openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}

	bus := corefakes.NewMemoryBus(clk)
	cmds := corefakes.NewMemoryCommands(clk)
	fwd := corefakes.NewFakeForwarder()
	idemRepo := corefakes.NewMemoryRepo[httpx.IdempotencyRecord](func(r httpx.IdempotencyRecord) string { return r.ID })

	var broker portprodcap.MFABroker
	fakeBroker := prodcapfake.NewMFABroker(clk)
	if opts.useEphemeralBroker {
		broker = apisignin.NewEphemeralHITLMFABroker(pStore.MFASitePolicies(), clk)
	} else {
		broker = fakeBroker
	}

	hCfg := apisignin.HandlerConfig{
		SignInRequests:  compStore.SignInRequests(),
		Computers:       compStore.Computers(),
		LiveViews:       bStore.SignInLiveViews(),
		MFAPolicies:     pStore.MFASitePolicies(),
		MFABroker:       broker,
		Bus:             bus,
		Clock:           clk,
		Logger:          logger,
		Enforcer:        enf,
		Auditor:         auditor,
		LiveViewRefresh: opts.refreshFunc,
		BotActions:      opts.botActions,
		CrossTenantChecker: func(ctx context.Context, resource, id, callerAccountID string) bool {
			var owner string
			_ = core.DB().WithContext(ctx).Table(resource).Select("account_id").Where("id = ?", id).Limit(1).Scan(&owner).Error
			return owner != "" && owner != callerAccountID
		},
	}
	if opts.wireForwarder {
		hCfg.Forwarder = fwd
	}
	if opts.wireCommands {
		hCfg.Commands = cmds
	}
	if opts.wireIdempotency {
		hCfg.IdempotencyRepo = idemRepo
	}
	if len(opts.forbiddenSecrets) > 0 {
		hCfg.ForbiddenSecrets = func(context.Context) []string { return opts.forbiddenSecrets }
	}

	handler := apisignin.NewHandler(hCfg)

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: auth,
		Spec:          specDoc,
		Auditor:       auditor,
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RequestID)
	gen.MountPlanned(
		r,
		apisignin.WrapServer(gen.Unimplemented{}, handler),
		gen.WithPlannedSpec(specDoc),
		gen.WithPlannedMiddlewares(mw.Handler),
	)

	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)

	return &testFixture{
		t:           t,
		db:          core.DB(),
		core:        core,
		computers:   compStore,
		backends:    bStore,
		prodcap:     pStore,
		approvals:   appStore,
		auditor:     auditor,
		enforcer:    enf,
		auth:        auth,
		mfaBroker:   fakeBroker,
		bus:         bus,
		commands:    cmds,
		forwarder:   fwd,
		clock:       clk,
		secrets:     secStore,
		idemRepo:    idemRepo,
		logBuf:      logBuf,
		logger:      logger,
		spec:        specDoc,
		specRouter:  newChiSpecRouter(specDoc),
		handler:     handler,
		server:      srv,
		baseURL:     srv.URL,
		forbidden:   opts.forbiddenSecrets,
		refreshFunc: opts.refreshFunc,
	}
}

func seedTenantFixtures(t *testing.T, ctx context.Context, core *corestore.Store, compStore *computers.Store, enf *enforcer.Enforcer, now time.Time) {
	t.Helper()

	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Slug: "acme", Name: "Acme Corp", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Slug: "globex", Name: "Globex Corp", PlanID: "pro", CreatedAt: now},
	} {
		if err := core.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	users := []struct {
		id, email, name, accountID, role string
	}{
		{acmeOwnerID, "owner@acme.test", "Acme Owner", acmeAccountID, "owner"},
		{acmeAdminID, "admin@acme.test", "Acme Admin", acmeAccountID, "admin"},
		{acmeMemberID, "member@acme.test", "Acme Member", acmeAccountID, "member"},
		{acmeViewerID, "viewer@acme.test", "Acme Viewer", acmeAccountID, "viewer"},
		{acmeApproverID, "approver@acme.test", "Acme Approver", acmeAccountID, "approver"},
		{acmeOperatorID, "operator@acme.test", "Acme Operator", acmeAccountID, "operator"},
		{globexOwnerID, "owner@globex.test", "Globex Owner", globexAccountID, "owner"},
	}
	for _, u := range users {
		name := u.name
		if err := core.Users().Put(ctx, corestore.User{
			ID: u.id, Email: u.email, DisplayName: &name, AuthType: "sso", Status: "active", CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
		if enf != nil {
			if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(u.id), "role:"+u.role, enforcer.DomainForAccount(u.accountID)); err != nil {
				t.Fatalf("seed casbin grouping policy %s: %v", u.email, err)
			}
		} else {
			v0 := enforcer.SubjectForUser(u.id)
			v1 := "role:" + u.role
			v2 := enforcer.DomainForAccount(u.accountID)
			if _, err := core.CasbinRules().Add(ctx, corestore.CasbinRule{
				PType: "g",
				V0:    &v0,
				V1:    &v1,
				V2:    &v2,
			}); err != nil {
				t.Fatalf("seed casbin g %s: %v", u.email, err)
			}
		}
	}

	// Seed bots directly via SQL for FK satisfaction.
	for _, row := range []struct {
		id, accountID, name string
	}{
		{acmeBotID, acmeAccountID, "Atlas"},
		{globexBotID, globexAccountID, "Orion"},
	} {
		if err := core.DB().WithContext(ctx).Exec(
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, '', '{}', 'cloud', 'supervised', 1, 1, ?)`,
			row.id, row.accountID, row.name, now,
		).Error; err != nil {
			t.Fatalf("seed bot %s: %v", row.name, err)
		}
	}

	acmeDev := acmeDeviceID
	globexDev := globexDeviceID
	if err := compStore.Computers().Put(ports.WithAccount(ctx, acmeAccountID), computers.Computer{
		ID: acmeComputerID, AccountID: acmeAccountID, Name: "atlas-box", Provider: "docker", Size: "small", State: "running", Role: "workspace", DeviceID: &acmeDev, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme computer: %v", err)
	}
	if err := compStore.Computers().Put(ports.WithAccount(ctx, globexAccountID), computers.Computer{
		ID: globexComputerID, AccountID: globexAccountID, Name: "orion-box", Provider: "docker", Size: "small", State: "running", Role: "workspace", DeviceID: &globexDev, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex computer: %v", err)
	}
}

func (fx *testFixture) seedSignIn(accountID, id, botID, computerID, site, status string, handoff *ports.LiveViewHandoff) {
	fx.t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	reason := "Login verification required"
	if err := fx.computers.SignInRequests().Put(ctx, computers.SignInRequest{
		ID:         id,
		AccountID:  accountID,
		BotID:      botID,
		ComputerID: computerID,
		Site:       site,
		Reason:     &reason,
		Status:     status,
		CreatedAt:  fx.clock.Now().UTC(),
	}); err != nil {
		fx.t.Fatalf("seed sign-in %s: %v", id, err)
	}
	if handoff != nil {
		if err := fx.backends.SignInLiveViews().SetLiveViewHandoff(ctx, id, *handoff); err != nil {
			fx.t.Fatalf("seed live view %s: %v", id, err)
		}
	}
}

func (fx *testFixture) seedMFAPolicy(accountID, id string, botID *string, domain string, maxAttempts int) {
	fx.t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	vRef := acmeVaultSecretID
	if err := fx.prodcap.MFASitePolicies().Put(ctx, prodcapstore.MFASitePolicy{
		ID:                     id,
		AccountID:              accountID,
		BotID:                  botID,
		Domain:                 domain,
		PreferLocalHostProfile: true,
		VaultTOTPSecretID:      &vRef,
		AllowMailOTPMatch:      true,
		AllowSMSOTPMatch:       false,
		OTPSenderAllowlist:     prodcapstore.JSONText(`["security@example.test"]`),
		OTPWindowSec:           120,
		MaxAttempts:            maxAttempts,
		UpdatedAt:              fx.clock.Now().UTC(),
	}); err != nil {
		fx.t.Fatalf("seed mfa policy %s: %v", id, err)
	}
}

func (fx *testFixture) doReq(method, path, token string, body any, headers map[string]string) (*http.Request, *http.Response, []byte) {
	fx.t.Helper()
	var bodyReader io.Reader
	if body != nil {
		switch v := body.(type) {
		case string:
			bodyReader = strings.NewReader(v)
		case []byte:
			bodyReader = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				fx.t.Fatalf("marshal body: %v", err)
			}
			bodyReader = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequest(method, fx.baseURL+path, bodyReader)
	if err != nil {
		fx.t.Fatalf("NewRequest: %v", err)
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
	resp, err := fx.server.Client().Do(req)
	if err != nil {
		fx.t.Fatalf("Do(%s %s): %v", method, path, err)
	}
	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		fx.t.Fatalf("read resp body: %v", err)
	}
	_ = resp.Body.Close()
	return req, resp, respBytes
}

func (fx *testFixture) validateOpenAPIResponse(req *http.Request, resp *http.Response, body []byte) {
	fx.t.Helper()
	route, pathParams, err := fx.specRouter.FindRoute(req)
	if err != nil {
		fx.t.Fatalf("FindRoute(%s %s): %v", req.Method, req.URL.Path, err)
	}
	reqInput := &openapi3filter.RequestValidationInput{
		Request:    req,
		PathParams: pathParams,
		Route:      route,
		Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 resp.StatusCode,
		Header:                 resp.Header.Clone(),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
			MultiError:            true,
			AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
		},
	}
	respInput.SetBodyBytes(body)
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		fx.t.Fatalf("kin-openapi ValidateResponse failed for %s %s (%d): %v\nbody=%s", req.Method, req.URL.Path, resp.StatusCode, err, string(body))
	}
}

func mintTestToken(t *testing.T, email, accountSlug string, now time.Time) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    accountSlug,
		Env:        "local",
		SigningKey: testSigningKeyHex,
		Now:        func() time.Time { return now },
		TTL:        5 * time.Minute,
	})
	if err != nil {
		t.Fatalf("MintToken(%s, %s): %v", email, accountSlug, err)
	}
	return tok
}

// --- AC-1: All 7 operations + CR-007 Live View + CR-009 MFA quick-entry & site policies ---

func TestAC1_AllOperationsMatchOpenAPIContract(t *testing.T) {
	fx := setupTestFixture(t, fixtureOpts{
		useEphemeralBroker: false,
		wireCommands:       true,
		forbiddenSecrets:   []string{"super-secret-provider-key"},
	})

	liveURL := "https://live.browserbase.example.test/sessions/sess_abc123?sig=shortlived999"
	expiresAt := fx.clock.Now().UTC().Add(15 * time.Minute)
	fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "accounts.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
		Mode:        ports.LiveViewModeProviderLiveView,
		BackendKind: ports.BrowserBackendBrowserbaseMCP,
		URL:         liveURL,
		ExpiresAt:   expiresAt,
	})
	fx.seedSignIn(acmeAccountID, acmeSignInID2, acmeBotID, acmeComputerID, "billing.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
		Mode:        ports.LiveViewModeBoxScreencast,
		BackendKind: ports.BrowserBackendBoxChromeDP,
	})
	// Seed a second tenant's row to verify strict isolation during list.
	fx.seedSignIn(globexAccountID, globexSignInID1, globexBotID, globexComputerID, "globex.example.test", apisignin.StatusPending, nil)

	ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())
	sub, err := fx.bus.Subscribe(context.Background(), string(gen.EventTypeSigninFinished))
	if err != nil {
		t.Fatalf("subscribe bus: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	// 1. GET /api/v1/sign-in-requests: returns Live View metadata, NEVER live_view_url.
	req, resp, body := fx.doReq(http.MethodGet, "/api/v1/sign-in-requests?status=pending", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listSignInRequests status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	fx.validateOpenAPIResponse(req, resp, body)
	if strings.Contains(string(body), liveURL) || strings.Contains(string(body), "live_view_url") {
		t.Fatalf("CR-007 security violation: listSignInRequests leaked live_view_url: %s", string(body))
	}
	var listResp struct {
		Items []gen.SignInRequest `json:"items"`
	}
	if err := json.Unmarshal(body, &listResp); err != nil {
		t.Fatalf("unmarshal listSignInRequests: %v", err)
	}
	if len(listResp.Items) != 2 {
		t.Fatalf("listSignInRequests returned %d items, want 2 (acme only)", len(listResp.Items))
	}
	var foundProvider bool
	for _, item := range listResp.Items {
		if item.Id != nil && *item.Id == acmeSignInID1 {
			foundProvider = true
			if item.HandoffMode == nil || *item.HandoffMode != gen.SignInRequestHandoffModeProviderLiveView {
				t.Errorf("handoff_mode = %v, want provider_live_view", item.HandoffMode)
			}
			if item.BackendKind == nil || *item.BackendKind != gen.BrowserbaseMcp {
				t.Errorf("backend_kind = %v, want browserbase-mcp", item.BackendKind)
			}
			if item.LiveViewExpiresAt == nil || !item.LiveViewExpiresAt.Equal(expiresAt) {
				t.Errorf("live_view_expires_at = %v, want %v", item.LiveViewExpiresAt, expiresAt)
			}
			if item.LiveViewUrl != nil {
				t.Errorf("live_view_url must be nil on list, got %q", *item.LiveViewUrl)
			}
		}
	}
	if !foundProvider {
		t.Fatalf("expected seeded provider_live_view sign-in request %s in list", acmeSignInID1)
	}

	// 2. POST /api/v1/sign-in-requests/{id}/take-over: decrypts & returns live_view_url ONLY here.
	req, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{
		"handoff_mode": "provider_live_view",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("takeOverSignIn status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	fx.validateOpenAPIResponse(req, resp, body)
	var takeResp gen.SignInRequest
	if err := json.Unmarshal(body, &takeResp); err != nil {
		t.Fatalf("unmarshal takeOverSignIn: %v", err)
	}
	if takeResp.Status == nil || *takeResp.Status != apisignin.StatusTakenOver {
		t.Fatalf("takeOverSignIn status field = %v, want taken_over", takeResp.Status)
	}
	if takeResp.LiveViewUrl == nil || *takeResp.LiveViewUrl != liveURL {
		t.Fatalf("takeOverSignIn live_view_url = %v, want %q", takeResp.LiveViewUrl, liveURL)
	}
	if takeResp.TakeoverHolder == nil || *takeResp.TakeoverHolder == "" {
		t.Fatalf("takeOverSignIn takeover_holder must be populated")
	}
	// Verify live_view_url is NEVER in enqueued command payloads.
	for _, cmd := range fx.commands.List(acmeAccountID, acmeDeviceID) {
		if strings.Contains(string(cmd.Payload), liveURL) {
			t.Fatalf("CR-007 security violation: command payload contains live_view_url: %s", string(cmd.Payload))
		}
	}

	// 3. PUT /api/v1/mfa/site-policies & GET /api/v1/mfa/site-policies (CR-009 D-056).
	req, resp, body = fx.doReq(http.MethodPut, "/api/v1/mfa/site-policies", ownerTok, map[string]any{
		"domain":                    "Accounts.Example.Test.",
		"prefer_local_host_profile": true,
		"vault_totp_secret_id":      acmeVaultSecretID,
		"allow_mail_otp_match":      true,
		"allow_sms_otp_match":       false,
		"otp_sender_allowlist":      []string{"security@example.test"},
		"otp_window_sec":            120,
		"max_attempts":              2,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("putMFASitePolicy status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	fx.validateOpenAPIResponse(req, resp, body)
	var polResp gen.MFASitePolicy
	if err := json.Unmarshal(body, &polResp); err != nil {
		t.Fatalf("unmarshal putMFASitePolicy: %v", err)
	}
	if polResp.Domain != "accounts.example.test" || !polResp.HasVaultTotp || polResp.MaxAttempts != 2 {
		t.Fatalf("unexpected MFASitePolicy: %+v", polResp)
	}

	req, resp, body = fx.doReq(http.MethodGet, "/api/v1/mfa/site-policies?domain=accounts.example.test", ownerTok, nil, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("listMFASitePolicies status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	fx.validateOpenAPIResponse(req, resp, body)

	// 4. POST /api/v1/sign-in-requests/{id}/mfa-code (CR-009 D-056): zero persistence/logging/echo of code!
	const sentinelCode = "739284"
	fx.mfaBroker.SetPolicy(prodcapfake.MFAPolicySpec{
		AccountID:   acmeAccountID,
		Domain:      "accounts.example.test",
		MaxAttempts: 2,
	})
	req, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", ownerTok, map[string]any{
		"code":         sentinelCode,
		"challenge_id": acmeSignInID1,
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("submitSignInMFACode status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	fx.validateOpenAPIResponse(req, resp, body)
	if strings.Contains(string(body), sentinelCode) {
		t.Fatalf("CR-009 security violation: MFA code echoed in HTTP response: %s", string(body))
	}
	var mfaResp gen.SignInMFACodeResult
	if err := json.Unmarshal(body, &mfaResp); err != nil {
		t.Fatalf("unmarshal SignInMFACodeResult: %v", err)
	}
	if !mfaResp.Accepted || mfaResp.Attempt != 1 || mfaResp.AttemptsRemaining != 1 || mfaResp.RequestId != acmeSignInID1 {
		t.Fatalf("unexpected SignInMFACodeResult: %+v", mfaResp)
	}

	// Second attempt succeeds (attempts_remaining=0).
	_, resp2, body2 := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", ownerTok, map[string]any{
		"code":         "618492",
		"challenge_id": acmeSignInID1,
	}, nil)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("2nd submitSignInMFACode status = %d, want 200; body=%s", resp2.StatusCode, string(body2))
	}
	var mfaResp2 gen.SignInMFACodeResult
	_ = json.Unmarshal(body2, &mfaResp2)
	if mfaResp2.Attempt != 2 || mfaResp2.AttemptsRemaining != 0 {
		t.Fatalf("2nd SignInMFACodeResult = %+v, want attempt=2 attempts_remaining=0", mfaResp2)
	}

	// Verify anti-lockout cap (409 Conflict) with EphemeralHITLMFABroker enforcing mfa_site_policies.max_attempts.
	t.Run("ephemeral_broker_enforces_attempt_cap_409", func(t *testing.T) {
		fxCap := setupTestFixture(t, fixtureOpts{useEphemeralBroker: true})
		fxCap.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "cap.example.test", apisignin.StatusPending, nil)
		fxCap.seedMFAPolicy(acmeAccountID, acmePolicyID1, nil, "cap.example.test", 2)
		tok := mintTestToken(t, "owner@acme.test", "acme", fxCap.clock.Now())
		for i := 1; i <= 2; i++ {
			_, r, b := fxCap.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", tok, map[string]any{
				"code":         "445566",
				"challenge_id": acmeSignInID1,
			}, nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("attempt %d status = %d, want 200; body=%s", i, r.StatusCode, string(b))
			}
		}
		req3, resp3, body3 := fxCap.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", tok, map[string]any{
			"code":         "501234",
			"challenge_id": acmeSignInID1,
		}, nil)
		if resp3.StatusCode != http.StatusConflict {
			t.Fatalf("3rd submitSignInMFACode status = %d, want 409 conflict; body=%s", resp3.StatusCode, string(body3))
		}
		fxCap.validateOpenAPIResponse(req3, resp3, body3)
		if strings.Contains(fxCap.logBuf.String(), "445566") || strings.Contains(fxCap.logBuf.String(), "501234") {
			t.Fatalf("CR-009 security violation: MFA code leaked into ephemeral broker logs")
		}
	})

	// 5. POST /api/v1/sign-in-requests/{id}/finish: marks finished, emits event, NEVER returns live_view_url.
	req, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", ownerTok, map[string]any{
		"note": "Signed in via Live View",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("finishSignIn status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	fx.validateOpenAPIResponse(req, resp, body)
	if strings.Contains(string(body), liveURL) || strings.Contains(string(body), "live_view_url") {
		t.Fatalf("CR-007 security violation: finishSignIn leaked live_view_url: %s", string(body))
	}

	// Verify signin.finished bus event emitted cleanly without live_view_url or MFA code.
	select {
	case msg := <-sub.Messages():
		if strings.Contains(string(msg.Payload), liveURL) || strings.Contains(string(msg.Payload), sentinelCode) {
			t.Fatalf("bus event leaked secret material: %s", string(msg.Payload))
		}
		var ev gen.SigninFinishedEvent
		if err := json.Unmarshal(msg.Payload, &ev); err != nil {
			t.Fatalf("unmarshal SigninFinishedEvent: %v", err)
		}
		if ev.RequestID != acmeSignInID1 || ev.Status != apisignin.StatusFinished {
			t.Fatalf("unexpected SigninFinishedEvent: %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for signin.finished event")
	}

	// 6. POST /api/v1/sign-in-requests/{id}/cancel: marks cancelled, NEVER returns live_view_url.
	req, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID2+"/cancel", ownerTok, map[string]any{
		"reason": "User cancelled",
	}, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("cancelSignIn status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	fx.validateOpenAPIResponse(req, resp, body)

	// Re-taking over or finishing a closed sign-in request returns 409 Conflict.
	reqClosed, respClosed, bodyClosed := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{}, nil)
	if respClosed.StatusCode != http.StatusConflict {
		t.Fatalf("closed takeOverSignIn status = %d, want 409; body=%s", respClosed.StatusCode, string(bodyClosed))
	}
	fx.validateOpenAPIResponse(reqClosed, respClosed, bodyClosed)

	// 7. CR-007 expired Live View URL refused (409) & credential-leak URL blocked (500).
	expiredID := computers.NewULID()
	fx.seedSignIn(acmeAccountID, expiredID, acmeBotID, acmeComputerID, "expired.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
		Mode:        ports.LiveViewModeProviderLiveView,
		BackendKind: ports.BrowserBackendBrowserbaseMCP,
		URL:         "https://live.browserbase.example.test/sessions/expired",
		ExpiresAt:   fx.clock.Now().UTC().Add(-time.Minute),
	})
	_, respExp, bodyExp := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+expiredID+"/take-over", ownerTok, map[string]any{}, nil)
	if respExp.StatusCode != http.StatusConflict {
		t.Fatalf("expired Live View takeOver status = %d, want 409; body=%s", respExp.StatusCode, string(bodyExp))
	}

	leakID := computers.NewULID()
	fx.seedSignIn(acmeAccountID, leakID, acmeBotID, acmeComputerID, "leak.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
		Mode:        ports.LiveViewModeProviderLiveView,
		BackendKind: ports.BrowserBackendBrowserbaseMCP,
		URL:         "https://live.browserbase.example.test/sessions/s1?k=super-secret-provider-key",
		ExpiresAt:   fx.clock.Now().UTC().Add(10 * time.Minute),
	})
	_, respLeak, bodyLeak := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+leakID+"/take-over", ownerTok, map[string]any{}, nil)
	if respLeak.StatusCode != http.StatusInternalServerError {
		t.Fatalf("credential-leak Live View takeOver status = %d, want 500; body=%s", respLeak.StatusCode, string(bodyLeak))
	}
	if strings.Contains(string(bodyLeak), "super-secret-provider-key") {
		t.Fatalf("credential secret leaked in error response: %s", string(bodyLeak))
	}

	// 8. Global zero-secret-leak assertion across logs and SQLite tables.
	logs := fx.logBuf.String()
	for _, secret := range []string{liveURL, sentinelCode, "618492", "501234", "super-secret-provider-key"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("security violation: secret %q appeared in structured logs", secret)
		}
	}
	if !strings.Contains(logs, `"msg":"`+apisignin.LogEvent+`"`) {
		t.Fatalf("expected structured log event %q in logs", apisignin.LogEvent)
	}
	assertSQLiteContainsNoSubstring(t, fx.db, sentinelCode)
}

// --- AC-2: Validation errors return 422 Problem Details with exact JSON pointer ---

func TestAC2_ValidationErrorsReturn422WithJSONPointer(t *testing.T) {
	fx := setupTestFixture(t, fixtureOpts{useEphemeralBroker: true})
	fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "accounts.example.test", apisignin.StatusPending, nil)
	ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())

	cases := []struct {
		name        string
		method      string
		path        string
		body        any
		wantPointer string
		neverEcho   string
	}{
		{
			name:        "list_invalid_bot_id",
			method:      http.MethodGet,
			path:        "/api/v1/sign-in-requests?bot_id=not-a-ulid",
			wantPointer: "/query/bot_id",
		},
		{
			name:        "list_invalid_status",
			method:      http.MethodGet,
			path:        "/api/v1/sign-in-requests?status=bogus",
			wantPointer: "/query/status",
		},
		{
			name:        "takeover_invalid_request_id",
			method:      http.MethodPost,
			path:        "/api/v1/sign-in-requests/bad-id/take-over",
			body:        map[string]any{},
			wantPointer: "/path/requestId",
		},
		{
			name:        "takeover_invalid_handoff_mode",
			method:      http.MethodPost,
			path:        "/api/v1/sign-in-requests/" + acmeSignInID1 + "/take-over",
			body:        map[string]any{"handoff_mode": "invalid_mode"},
			wantPointer: "/handoff_mode",
		},
		{
			name:        "takeover_rejects_plaintext_password",
			method:      http.MethodPost,
			path:        "/api/v1/sign-in-requests/" + acmeSignInID1 + "/take-over",
			body:        map[string]any{"password": "hunter2"},
			wantPointer: "/password",
			neverEcho:   "hunter2",
		},
		{
			name:        "finish_rejects_plaintext_cookies",
			method:      http.MethodPost,
			path:        "/api/v1/sign-in-requests/" + acmeSignInID1 + "/finish",
			body:        map[string]any{"cookies": "session=abc"},
			wantPointer: "/cookies",
			neverEcho:   "session=abc",
		},
		{
			name:        "cancel_too_long_reason",
			method:      http.MethodPost,
			path:        "/api/v1/sign-in-requests/" + acmeSignInID1 + "/cancel",
			body:        map[string]any{"reason": strings.Repeat("x", 501)},
			wantPointer: "/reason",
		},
		{
			name:        "mfa_code_missing",
			method:      http.MethodPost,
			path:        "/api/v1/sign-in-requests/" + acmeSignInID1 + "/mfa-code",
			body:        map[string]any{},
			wantPointer: "/code",
		},
		{
			name:        "mfa_code_invalid_chars_never_echoed",
			method:      http.MethodPost,
			path:        "/api/v1/sign-in-requests/" + acmeSignInID1 + "/mfa-code",
			body:        map[string]any{"code": "99-88-77"},
			wantPointer: "/code",
			neverEcho:   "99-88-77",
		},
		{
			name:        "mfa_policy_rejects_plaintext_totp_seed",
			method:      http.MethodPut,
			path:        "/api/v1/mfa/site-policies",
			body:        map[string]any{"domain": "accounts.example.test", "totp_seed": "JBSWY3DPEHPK3PXP"},
			wantPointer: "/totp_seed",
			neverEcho:   "JBSWY3DPEHPK3PXP",
		},
		{
			name:        "mfa_policy_rejects_non_ulid_vault_secret_ref",
			method:      http.MethodPut,
			path:        "/api/v1/mfa/site-policies",
			body:        map[string]any{"domain": "accounts.example.test", "vault_totp_secret_id": "JBSWY3DPEHPK3PXP"},
			wantPointer: "/vault_totp_secret_id",
			neverEcho:   "JBSWY3DPEHPK3PXP",
		},
		{
			name:        "mfa_policy_invalid_domain_url",
			method:      http.MethodPut,
			path:        "/api/v1/mfa/site-policies",
			body:        map[string]any{"domain": "https://accounts.example.test/login"},
			wantPointer: "/domain",
		},
		{
			name:        "mfa_policy_invalid_otp_window_sec",
			method:      http.MethodPut,
			path:        "/api/v1/mfa/site-policies",
			body:        map[string]any{"domain": "accounts.example.test", "otp_window_sec": 601},
			wantPointer: "/otp_window_sec",
		},
		{
			name:        "mfa_policy_invalid_max_attempts",
			method:      http.MethodPut,
			path:        "/api/v1/mfa/site-policies",
			body:        map[string]any{"domain": "accounts.example.test", "max_attempts": 11},
			wantPointer: "/max_attempts",
		},
		{
			name:        "mfa_policy_list_invalid_domain",
			method:      http.MethodGet,
			path:        "/api/v1/mfa/site-policies?domain=https://bad.test",
			wantPointer: "/query/domain",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, resp, body := fx.doReq(tc.method, tc.path, ownerTok, tc.body, nil)
			if resp.StatusCode != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", resp.StatusCode, string(body))
			}
			if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
				t.Fatalf("Content-Type = %q, want application/problem+json", ct)
			}
			fx.validateOpenAPIResponse(req, resp, body)
			var prob gen.Problem
			if err := json.Unmarshal(body, &prob); err != nil {
				t.Fatalf("unmarshal Problem: %v", err)
			}
			if prob.Code != httpx.CodeValidationFailed {
				t.Errorf("problem.code = %q, want %q", prob.Code, httpx.CodeValidationFailed)
			}
			if prob.Pointer == nil || *prob.Pointer != tc.wantPointer {
				t.Errorf("problem.pointer = %v, want %q; body=%s", prob.Pointer, tc.wantPointer, string(body))
			}
			if tc.neverEcho != "" && strings.Contains(string(body), tc.neverEcho) {
				t.Fatalf("secret/invalid value %q echoed in 422 response: %s", tc.neverEcho, string(body))
			}
		})
	}
}

// --- AC-3: OpenAPI x-status: implemented, x-ticket: API-SIGNIN, and x-authz parity ---

func TestAC3_OpenAPISyncStatusAndContractParity(t *testing.T) {
	root := findRepoRoot(t)
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(filepath.Join(root, "api", "openapi", "hugo.v1.yaml"))
	if err != nil {
		t.Fatalf("load hugo.v1.yaml: %v", err)
	}

	expected := []struct {
		method string
		path   string
		opID   string
		obj    string
		act    string
	}{
		{http.MethodGet, "/api/v1/sign-in-requests", "listSignInRequests", "sign_in", "read"},
		{http.MethodPost, "/api/v1/sign-in-requests/{requestId}/take-over", "takeOverSignIn", "sign_in", "write"},
		{http.MethodPost, "/api/v1/sign-in-requests/{requestId}/finish", "finishSignIn", "sign_in", "write"},
		{http.MethodPost, "/api/v1/sign-in-requests/{requestId}/cancel", "cancelSignIn", "sign_in", "write"},
		{http.MethodPost, "/api/v1/sign-in-requests/{requestId}/mfa-code", "submitSignInMFACode", "signin", "write"},
		{http.MethodGet, "/api/v1/mfa/site-policies", "listMFASitePolicies", "mfa_policy", "read"},
		{http.MethodPut, "/api/v1/mfa/site-policies", "putMFASitePolicy", "mfa_policy", "admin"},
	}

	table, err := enforcer.DefaultOperationAuthTable()
	if err != nil {
		t.Fatalf("DefaultOperationAuthTable: %v", err)
	}

	for _, exp := range expected {
		pi := doc.Paths.Find(exp.path)
		if pi == nil {
			t.Fatalf("missing OpenAPI path %s", exp.path)
		}
		op := pi.GetOperation(exp.method)
		if op == nil {
			t.Fatalf("missing OpenAPI operation %s %s", exp.method, exp.path)
		}
		if op.OperationID != exp.opID {
			t.Errorf("%s %s operationId = %q, want %q", exp.method, exp.path, op.OperationID, exp.opID)
		}
		if got, _ := op.Extensions["x-status"].(string); got != "implemented" {
			t.Errorf("%s x-status = %q, want implemented", exp.opID, got)
		}
		if got, _ := op.Extensions["x-ticket"].(string); got != "API-SIGNIN" {
			t.Errorf("%s x-ticket = %q, want API-SIGNIN", exp.opID, got)
		}
		authzExt, _ := op.Extensions["x-authz"].(map[string]any)
		if authzExt == nil || authzExt["obj"] != exp.obj || authzExt["act"] != exp.act {
			t.Errorf("%s x-authz = %#v, want {%s, %s}", exp.opID, op.Extensions["x-authz"], exp.obj, exp.act)
		}
		genEntry, ok := gen.LookupOperationAuthz(exp.opID)
		if !ok || genEntry.Obj != exp.obj || genEntry.Act != exp.act {
			t.Errorf("gen.LookupOperationAuthz(%q) = (%+v, %v), want %s:%s", exp.opID, genEntry, ok, exp.obj, exp.act)
		}
		concretePath := strings.ReplaceAll(exp.path, "{requestId}", acmeSignInID1)
		if lookup, _, ok := table.Lookup(httptest.NewRequest(exp.method, concretePath, nil)); !ok || lookup.Obj != exp.obj || lookup.Act != exp.act {
			t.Errorf("DefaultOperationAuthTable.Lookup(%s %s) = (%+v, %v), want %s:%s", exp.method, concretePath, lookup, ok, exp.obj, exp.act)
		}
	}
}

// --- AC-4: Casbin enforcer allows every authorized seeded persona ---

func TestAC4_CasbinEnforcerAllowsSeededPersonas(t *testing.T) {
	fx := setupTestFixture(t, fixtureOpts{useEphemeralBroker: true})
	fx.seedMFAPolicy(acmeAccountID, acmePolicyID1, nil, "accounts.example.test", 10)
	now := fx.clock.Now()

	// Personas allowed per config/casbin/policy.csv:
	// - sign_in:read    -> owner, admin, member, viewer
	// - sign_in:write   -> owner, admin, member
	// - signin:write    -> owner, admin, member, approver
	// - mfa_policy:read -> owner, admin, member, approver
	// - mfa_policy:admin -> owner, admin
	for _, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "viewer@acme.test"} {
		tok := mintTestToken(t, email, "acme", now)
		req, resp, body := fx.doReq(http.MethodGet, "/api/v1/sign-in-requests", tok, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s GET /sign-in-requests = %d, want 200; body=%s", email, resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)
	}

	for _, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test"} {
		id := computers.NewULID()
		fx.seedSignIn(acmeAccountID, id, acmeBotID, acmeComputerID, "accounts.example.test", apisignin.StatusPending, nil)
		tok := mintTestToken(t, email, "acme", now)
		for _, suffix := range []string{"/take-over", "/finish"} {
			req, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+id+suffix, tok, map[string]any{}, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("%s POST %s = %d, want 200; body=%s", email, suffix, resp.StatusCode, string(body))
			}
			fx.validateOpenAPIResponse(req, resp, body)
		}
	}

	for _, email := range []string{"owner@acme.test", "admin@acme.test", "member@acme.test", "approver@acme.test"} {
		id := computers.NewULID()
		fx.seedSignIn(acmeAccountID, id, acmeBotID, acmeComputerID, "accounts.example.test", apisignin.StatusPending, nil)
		tok := mintTestToken(t, email, "acme", now)

		req, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+id+"/mfa-code", tok, map[string]any{
			"code":         "123456",
			"challenge_id": id,
		}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s POST /mfa-code = %d, want 200; body=%s", email, resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)

		req, resp, body = fx.doReq(http.MethodGet, "/api/v1/mfa/site-policies", tok, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s GET /mfa/site-policies = %d, want 200; body=%s", email, resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)
	}

	for _, email := range []string{"owner@acme.test", "admin@acme.test"} {
		tok := mintTestToken(t, email, "acme", now)
		req, resp, body := fx.doReq(http.MethodPut, "/api/v1/mfa/site-policies", tok, map[string]any{
			"domain":       "sso.example.test",
			"max_attempts": 3,
		}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("%s PUT /mfa/site-policies = %d, want 200; body=%s", email, resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)
	}
}

// --- AC-5: Casbin deny (403) + cross-tenant isolation (404 + audited refusal) ---

func TestAC5_CasbinDeny403AndCrossTenant404(t *testing.T) {
	fx := setupTestFixture(t, fixtureOpts{useEphemeralBroker: true})
	fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "secret-acme-bank.example.test", apisignin.StatusPending, nil)
	fx.seedMFAPolicy(acmeAccountID, acmePolicyID1, nil, "secret-acme-bank.example.test", 3)
	now := fx.clock.Now()

	// 1. Unauthenticated requests return 401.
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, "/api/v1/sign-in-requests", nil},
		{http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/take-over", map[string]any{}},
		{http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/finish", map[string]any{}},
		{http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/cancel", map[string]any{}},
		{http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/mfa-code", map[string]any{"code": "123456"}},
		{http.MethodGet, "/api/v1/mfa/site-policies", nil},
		{http.MethodPut, "/api/v1/mfa/site-policies", map[string]any{"domain": "accounts.example.test"}},
	} {
		req, resp, body := fx.doReq(tc.method, tc.path, "", tc.body, nil)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("unauth %s %s = %d, want 401; body=%s", tc.method, tc.path, resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)
	}

	// 2. Denied roles receive 403 forbidden.
	denyCases := []struct {
		name, email, method, path string
		body                      any
	}{
		{"approver_list_sign_in", "approver@acme.test", http.MethodGet, "/api/v1/sign-in-requests", nil},
		{"approver_take_over", "approver@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/take-over", map[string]any{}},
		{"approver_finish", "approver@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/finish", map[string]any{}},
		{"approver_cancel", "approver@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/cancel", map[string]any{}},
		{"approver_put_mfa_policy", "approver@acme.test", http.MethodPut, "/api/v1/mfa/site-policies", map[string]any{"domain": "accounts.example.test"}},
		{"viewer_take_over", "viewer@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/take-over", map[string]any{}},
		{"viewer_finish", "viewer@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/finish", map[string]any{}},
		{"viewer_cancel", "viewer@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/cancel", map[string]any{}},
		{"viewer_mfa_code", "viewer@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/mfa-code", map[string]any{"code": "123456"}},
		{"viewer_list_mfa_policy", "viewer@acme.test", http.MethodGet, "/api/v1/mfa/site-policies", nil},
		{"viewer_put_mfa_policy", "viewer@acme.test", http.MethodPut, "/api/v1/mfa/site-policies", map[string]any{"domain": "accounts.example.test"}},
		{"member_put_mfa_policy", "member@acme.test", http.MethodPut, "/api/v1/mfa/site-policies", map[string]any{"domain": "accounts.example.test"}},
		{"operator_list_sign_in", "operator@acme.test", http.MethodGet, "/api/v1/sign-in-requests", nil},
		{"operator_mfa_code", "operator@acme.test", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID1 + "/mfa-code", map[string]any{"code": "123456"}},
	}
	for _, tc := range denyCases {
		t.Run(tc.name, func(t *testing.T) {
			tok := mintTestToken(t, tc.email, "acme", now)
			req, resp, body := fx.doReq(tc.method, tc.path, tok, tc.body, nil)
			if resp.StatusCode != http.StatusForbidden {
				t.Fatalf("%s = %d, want 403; body=%s", tc.name, resp.StatusCode, string(body))
			}
			fx.validateOpenAPIResponse(req, resp, body)
			var prob gen.Problem
			if err := json.Unmarshal(body, &prob); err != nil {
				t.Fatalf("unmarshal Problem: %v", err)
			}
			if prob.Code != httpx.CodeForbidden {
				t.Errorf("code = %q, want %q", prob.Code, httpx.CodeForbidden)
			}
			if strings.Contains(string(body), tc.email) {
				t.Errorf("auth refusal body leaked email %q", tc.email)
			}
		})
	}

	// 3. Cross-tenant access by owner@globex.test to acme resources MUST return 404
	//    indistinguishable from a genuinely missing ID, and record an audit refusal.
	globexTok := mintTestToken(t, "owner@globex.test", "globex", now)

	// Cross-tenant list returns empty (zero acme rows).
	_, respList, bodyList := fx.doReq(http.MethodGet, "/api/v1/sign-in-requests", globexTok, nil, nil)
	if respList.StatusCode != http.StatusOK || strings.Contains(string(bodyList), acmeSignInID1) {
		t.Fatalf("globex list leaked acme sign-in request: status=%d body=%s", respList.StatusCode, string(bodyList))
	}
	_, respPolList, bodyPolList := fx.doReq(http.MethodGet, "/api/v1/mfa/site-policies", globexTok, nil, nil)
	if respPolList.StatusCode != http.StatusOK || strings.Contains(string(bodyPolList), acmePolicyID1) {
		t.Fatalf("globex list leaked acme mfa policy: status=%d body=%s", respPolList.StatusCode, string(bodyPolList))
	}

	for _, suffix := range []struct {
		path string
		body any
	}{
		{"/take-over", map[string]any{}},
		{"/finish", map[string]any{}},
		{"/cancel", map[string]any{}},
		{"/mfa-code", map[string]any{"code": "123456"}},
	} {
		reqCross, respCross, bodyCross := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+suffix.path, globexTok, suffix.body, nil)
		if respCross.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-tenant POST %s status = %d, want 404; body=%s", suffix.path, respCross.StatusCode, string(bodyCross))
		}
		fx.validateOpenAPIResponse(reqCross, respCross, bodyCross)

		_, respMissing, bodyMissing := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+missingULID+suffix.path, globexTok, suffix.body, nil)
		if respMissing.StatusCode != http.StatusNotFound {
			t.Fatalf("missing POST %s status = %d, want 404", suffix.path, respMissing.StatusCode)
		}

		// Compare Problem shape (code, title, status, detail) — indistinguishable!
		var pCross, pMissing gen.Problem
		_ = json.Unmarshal(bodyCross, &pCross)
		_ = json.Unmarshal(bodyMissing, &pMissing)
		if pCross.Code != pMissing.Code || pCross.Title != pMissing.Title || pCross.Status != pMissing.Status ||
			safeStr(pCross.Detail) != safeStr(pMissing.Detail) {
			t.Fatalf("cross-tenant 404 differs from missing 404 on %s: cross=%+v missing=%+v", suffix.path, pCross, pMissing)
		}
		if strings.Contains(string(bodyCross), "secret-acme-bank") || strings.Contains(string(bodyCross), "acme") {
			t.Fatalf("cross-tenant 404 leaked target metadata: %s", string(bodyCross))
		}
	}

	// Cross-tenant PUT /api/v1/mfa/site-policies with acme's policy ID returns 404 (not 409!).
	reqPolCross, respPolCross, bodyPolCross := fx.doReq(http.MethodPut, "/api/v1/mfa/site-policies", globexTok, map[string]any{
		"id":     acmePolicyID1,
		"domain": "globex.example.test",
	}, nil)
	if respPolCross.StatusCode != http.StatusNotFound {
		t.Fatalf("cross-tenant PUT /mfa/site-policies status = %d, want 404; body=%s", respPolCross.StatusCode, string(bodyPolCross))
	}
	fx.validateOpenAPIResponse(reqPolCross, respPolCross, bodyPolCross)

	// Verify audit chain recorded globex cross-tenant refusals without leaking target site name or email.
	var refusalCount int64
	if err := fx.db.Table("audit_events").
		Where("account_id = ? AND outcome = ? AND rule_id = ?", globexAccountID, "deny", "cross_tenant").
		Count(&refusalCount).Error; err != nil {
		t.Fatalf("count audit_events: %v", err)
	}
	if refusalCount < 5 {
		t.Fatalf("expected >= 5 cross-tenant refusal audit rows for globex, got %d", refusalCount)
	}
	assertSQLiteContainsNoSubstringInTable(t, fx.db, "audit_events", "owner@globex.test")
	assertSQLiteContainsNoSubstringInTable(t, fx.db, "audit_events", "secret-acme-bank")
}

// --- AC-6: Verify end-to-end WireApp flow, offline behavior, idempotency, and bot appliers ---

func TestAC6_VerifyIngressFlowOfflineIdempotencyAndAppliers(t *testing.T) {
	// Part A: Offline behavior, 503 bot_offline for live takeover, 202 queued for finish/cancel, Idempotency-Key.
	t.Run("offline_and_idempotency", func(t *testing.T) {
		fx := setupTestFixture(t, fixtureOpts{
			useEphemeralBroker: true,
			wireForwarder:      true,
			wireCommands:       true,
			wireIdempotency:    true,
		})
		// Leave acmeDeviceID offline (not registered on fx.forwarder).
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "offline-box.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		})
		fx.seedSignIn(acmeAccountID, acmeSignInID2, acmeBotID, acmeComputerID, "offline-cancel.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		})
		ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())

		// 1. Offline reads still succeed with 200.
		req, resp, body := fx.doReq(http.MethodGet, "/api/v1/sign-in-requests", ownerTok, nil, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("offline list status = %d, want 200; body=%s", resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)

		// 2. Live box screencast takeover while bot is offline returns 503 bot_offline.
		req, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{}, nil)
		if resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("offline live takeOver status = %d, want 503; body=%s", resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)
		var prob gen.Problem
		_ = json.Unmarshal(body, &prob)
		if prob.Code != httpx.CodeBotOffline {
			t.Fatalf("offline takeOver problem.code = %q, want %q", prob.Code, httpx.CodeBotOffline)
		}

		// 3. Finish while bot is offline enqueues signin.finish and returns 202 Accepted + command_cseq.
		idemHeaders := map[string]string{"Idempotency-Key": "idem-finish-001"}
		req, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", ownerTok, map[string]any{"note": "done offline"}, idemHeaders)
		if resp.StatusCode != http.StatusAccepted {
			t.Fatalf("offline finish status = %d, want 202; body=%s", resp.StatusCode, string(body))
		}
		fx.validateOpenAPIResponse(req, resp, body)
		var finishDTO gen.SignInRequest
		if err := json.Unmarshal(body, &finishDTO); err != nil {
			t.Fatalf("unmarshal 202 finish: %v", err)
		}
		if finishDTO.Queued == nil || !*finishDTO.Queued || finishDTO.CommandCseq == nil || *finishDTO.CommandCseq <= 0 {
			t.Fatalf("expected queued=true and positive command_cseq, got %+v", finishDTO)
		}

		// 4. Idempotency replay with same key + same body returns cached 202 with zero extra command.
		cmdCountBefore := len(fx.commands.List(acmeAccountID, acmeDeviceID))
		_, respReplay, bodyReplay := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", ownerTok, map[string]any{"note": "done offline"}, idemHeaders)
		if respReplay.StatusCode != http.StatusAccepted || string(bodyReplay) != string(body) {
			t.Fatalf("idempotency replay mismatch: status=%d body=%s", respReplay.StatusCode, string(bodyReplay))
		}
		if len(fx.commands.List(acmeAccountID, acmeDeviceID)) != cmdCountBefore {
			t.Fatalf("idempotency replay enqueued duplicate command")
		}

		// 5. Idempotency conflict with same key + different body returns 409 Conflict.
		_, respConflict, _ := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", ownerTok, map[string]any{"note": "different note"}, idemHeaders)
		if respConflict.StatusCode != http.StatusConflict {
			t.Fatalf("idempotency conflict status = %d, want 409", respConflict.StatusCode)
		}

		// 6. Cancel while offline returns 202 Accepted + enqueues signin.cancel.
		reqC, respC, bodyC := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID2+"/cancel", ownerTok, map[string]any{"reason": "abort"}, nil)
		if respC.StatusCode != http.StatusAccepted {
			t.Fatalf("offline cancel status = %d, want 202; body=%s", respC.StatusCode, string(bodyC))
		}
		fx.validateOpenAPIResponse(reqC, respC, bodyC)
	})

	// Part B: Full hugo-cloud app.App wiring via WireApp (as registered in cmd/hugo-cloud/wire.go).
	t.Run("full_app_wire_verify", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "wire_verify.sqlite")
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
		compStore, err := computers.NewStore(core.DB(), computers.DialectSQLite)
		if err != nil {
			t.Fatalf("computers.NewStore: %v", err)
		}
		now := time.Now().UTC().Truncate(time.Second)
		if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
			t.Fatalf("LoadDefault policy: %v", err)
		}
		seedTenantFixtures(t, ctx, core, compStore, nil, now)

		reason := "SSO re-auth"
		if err := compStore.SignInRequests().Put(ports.WithAccount(ctx, acmeAccountID), computers.SignInRequest{
			ID: acmeSignInID3, AccountID: acmeAccountID, BotID: acmeBotID, ComputerID: acmeComputerID, Site: "verify.example.test", Reason: &reason, Status: apisignin.StatusPending, CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed sign-in: %v", err)
		}

		t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
		t.Setenv("KMS_KEY_TOKENS", strings.Repeat("42", 32))

		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
			ServiceName: "hugo-cloud-api",
		},
			app.WithRegistrations(
				func(a *app.App) {
					a.Repos.Register("core.store", core)
				},
				prodcapstore.WireCloud,
				enforcer.WireApp,
				apisignin.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })

		srv := httptest.NewServer(a.Router)
		defer srv.Close()

		ownerTok := mintTestToken(t, "owner@acme.test", "acme", now)
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/sign-in-requests", nil)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET /api/v1/sign-in-requests: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), acmeSignInID3) {
			t.Fatalf("wired GET /api/v1/sign-in-requests status=%d body=%s", resp.StatusCode, string(body))
		}
		if resp.Header.Get("X-Hugo-Version") == "" {
			t.Fatalf("missing X-Hugo-Version header on wired response")
		}
	})

	// Part C: Bot-side CommandAppliers + Local hugod handler + TunnelHeaderMiddleware.
	t.Run("bot_appliers_and_local_handler", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acmeAccountID)
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		bus := corefakes.NewMemoryBus(clk)
		signInRepo := corefakes.NewMemoryRepo[computers.SignInRequest](func(r computers.SignInRequest) string { return r.ID })

		if err := signInRepo.Put(ctx, computers.SignInRequest{
			ID: acmeSignInID1, AccountID: acmeAccountID, BotID: acmeBotID, ComputerID: acmeComputerID, Site: "local.example.test", Status: apisignin.StatusPending, CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("seed local sign-in: %v", err)
		}

		var takeOvers, finishes, cancels int
		actions := apisignin.BotActionsFunc{
			TakeOver: func(context.Context, computers.SignInRequest, string, gen.SignInTakeOverInput) error {
				takeOvers++
				return nil
			},
			Finish: func(context.Context, computers.SignInRequest, string, string) error {
				finishes++
				return nil
			},
			Cancel: func(context.Context, computers.SignInRequest, string, string) error {
				cancels++
				return nil
			},
		}

		appliers := corefakes.NewMemoryAppliers()
		deps := apisignin.BotDeps{
			SignInRequests: signInRepo,
			Bus:            bus,
			Clock:          clk,
			Actions:        actions,
		}
		if err := apisignin.RegisterAppliers(appliers, deps); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		// Apply signin.take_over, then signin.finish, then replay signin.finish (idempotent), then contradictory signin.cancel (rejected).
		payloadTake, _ := json.Marshal(map[string]any{"request_id": acmeSignInID1, "actor": "user:owner"})
		res, err := appliers.Apply(ctx, ports.Command{AccountID: acmeAccountID, Type: apisignin.CommandTypeSignInTakeOver, Payload: payloadTake})
		if err != nil || res.Rejected || takeOvers != 1 {
			t.Fatalf("apply take_over: res=%+v err=%v takeOvers=%d", res, err, takeOvers)
		}

		payloadFinish, _ := json.Marshal(map[string]any{"request_id": acmeSignInID1, "actor": "user:owner", "note": "ok"})
		res, err = appliers.Apply(ctx, ports.Command{AccountID: acmeAccountID, Type: apisignin.CommandTypeSignInFinish, Payload: payloadFinish})
		if err != nil || res.Rejected || finishes != 1 {
			t.Fatalf("apply finish: res=%+v err=%v finishes=%d", res, err, finishes)
		}
		// Idempotent replay does NOT double-invoke BotActions.
		res, err = appliers.Apply(ctx, ports.Command{AccountID: acmeAccountID, Type: apisignin.CommandTypeSignInFinish, Payload: payloadFinish})
		if err != nil || res.Rejected || finishes != 1 {
			t.Fatalf("idempotent replay finish: res=%+v err=%v finishes=%d", res, err, finishes)
		}
		// Contradictory cancel after finish is permanently rejected.
		res, err = appliers.Apply(ctx, ports.Command{AccountID: acmeAccountID, Type: apisignin.CommandTypeSignInCancel, Payload: payloadFinish})
		if err != nil || !res.Rejected || cancels != 0 {
			t.Fatalf("contradictory cancel after finish should be rejected: res=%+v err=%v cancels=%d", res, err, cancels)
		}

		// Mount local hugod HTTP handler with TunnelHeaderMiddleware.
		localH := apisignin.NewLocalHandler(deps)
		r := chi.NewRouter()
		r.Use(apisignin.TunnelHeaderMiddleware)
		if err := apisignin.MountLocal(r, localH); err != nil {
			t.Fatalf("MountLocal: %v", err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), acmeSignInID1) {
			t.Fatalf("local hugod GET /sign-in-requests status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
}

// --- AC-7: NFR-1 static compliance checks (no forbidden SDKs, no role checks, no hand-written API types) ---

func TestAC7_NFR1NoForbiddenSDKsRoleChecksOrHandWrittenTypes(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}

	forbiddenImports := []string{"statsd", "dd-trace", "datadog", "prometheus"}
	fset := token.NewFileSet()
	sawLogEvent := false

	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		fullPath := filepath.Join(dir, e.Name())
		srcBytes, err := os.ReadFile(fullPath)
		if err != nil {
			t.Fatalf("ReadFile %s: %v", fullPath, err)
		}
		src := string(srcBytes)
		if strings.Contains(src, `"api.api_signin"`) {
			sawLogEvent = true
		}
		if strings.Contains(src, "role ==") || strings.Contains(src, "role !=") {
			t.Errorf("%s contains forbidden inline role comparison", e.Name())
		}
		if strings.Contains(src, "/metrics") {
			t.Errorf("%s references forbidden /metrics endpoint", e.Name())
		}

		file, err := parser.ParseFile(fset, fullPath, srcBytes, parser.ParseComments)
		if err != nil {
			t.Fatalf("ParseFile %s: %v", e.Name(), err)
		}
		for _, imp := range file.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbiddenImports {
				if strings.Contains(strings.ToLower(impPath), bad) {
					t.Errorf("%s imports forbidden package %q", e.Name(), impPath)
				}
			}
		}

		// Verify no exported hand-written HTTP request/response JSON structs exist.
		for _, decl := range file.Decls {
			genDecl, ok := decl.(*ast.GenDecl)
			if !ok || genDecl.Tok != token.TYPE {
				continue
			}
			for _, spec := range genDecl.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ts.Name.IsExported() {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, field := range st.Fields.List {
					if field.Tag != nil && strings.Contains(field.Tag.Value, `json:"`) {
						t.Errorf("%s declares exported JSON struct %s (must use api/gen types only)", e.Name(), ts.Name.Name)
					}
				}
			}
		}
	}

	if !sawLogEvent {
		t.Errorf("expected structured log event name %q in package signin", apisignin.LogEvent)
	}
}

// --- Test utilities ---

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate repo root from %s", dir)
		}
		dir = parent
	}
}

func assertSQLiteContainsNoSubstring(t *testing.T, db *gorm.DB, needle string) {
	t.Helper()
	for _, table := range []string{"sign_in_requests", "mfa_site_policies", "audit_events"} {
		assertSQLiteContainsNoSubstringInTable(t, db, table, needle)
	}
}

func assertSQLiteContainsNoSubstringInTable(t *testing.T, db *gorm.DB, table, needle string) {
	t.Helper()
	rows, err := db.Raw("SELECT * FROM " + table).Rows()
	if err != nil {
		return
	}
	defer func() { _ = rows.Close() }()
	cols, _ := rows.Columns()
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			continue
		}
		for _, v := range vals {
			switch s := v.(type) {
			case string:
				if strings.Contains(s, needle) {
					t.Fatalf("security violation: table %q contains forbidden value %q", table, needle)
				}
			case []byte:
				if strings.Contains(string(s), needle) {
					t.Fatalf("security violation: table %q contains forbidden value %q", table, needle)
				}
			}
		}
	}
}

func safeStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

type chiSpecRouter struct {
	doc *openapi3.T
	mux *chi.Mux
}

func newChiSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	for pathTemplate, pi := range doc.Paths.Map() {
		for method := range pi.Operations() {
			p := pathTemplate
			mux.Method(method, p, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		}
	}
	return &chiSpecRouter{doc: doc, mux: mux}
}

func (r *chiSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, req.Method, req.URL.Path) {
		return nil, nil, routers.ErrPathNotFound
	}
	pattern := rctx.RoutePattern()
	pi := r.doc.Paths.Find(pattern)
	if pi == nil {
		return nil, nil, routers.ErrPathNotFound
	}
	op := pi.GetOperation(req.Method)
	if op == nil {
		return nil, nil, routers.ErrMethodNotAllowed
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      pattern,
		PathItem:  pi,
		Method:    req.Method,
		Operation: op,
	}, params, nil
}
