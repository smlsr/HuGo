package signin_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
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
			if item.BackendKind == nil || *item.BackendKind != gen.SignInRequestBackendKindBrowserbaseMcp {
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
		// Spoofed headers without TransportTunnel MUST be rejected (401).
		spoofReq := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		spoofReq.Header.Set("X-Hugo-Account", acmeAccountID)
		spoofReq.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		spoofRec := httptest.NewRecorder()
		r.ServeHTTP(spoofRec, spoofReq)
		if spoofRec.Code != http.StatusUnauthorized {
			t.Fatalf("spoofed non-tunnel GET /sign-in-requests want 401, got %d body=%s", spoofRec.Code, spoofRec.Body.String())
		}

		// Authenticated TransportTunnel stream succeeds.
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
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

// --- Round 1 Bugbot Regression Suite (all 8 blocking defects) ---

type strictBotsStub struct {
	gen.StrictServerInterface
}

func (strictBotsStub) ListBots(context.Context, gen.ListBotsRequestObject) (gen.ListBotsResponseObject, error) {
	resp := gen.ListBots200JSONResponse{}
	resp.Body.Items = []gen.Bot{}
	return resp, nil
}

type failingCommands struct {
	ports.Commands
	failErr error
}

func (f *failingCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	if f.failErr != nil {
		return ports.Command{}, f.failErr
	}
	return f.Commands.Enqueue(ctx, deviceID, cmdType, payload)
}

func TestBugbotR1_AllEightBlockingDefects(t *testing.T) {
	t.Run("defect1_requireTenantAuth_fail_closed_and_tenant_binding", func(t *testing.T) {
		fx := setupTestFixture(t, fixtureOpts{})
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "acme.example.test", apisignin.StatusPending, nil)
		fx.seedSignIn(globexAccountID, globexSignInID1, globexBotID, globexComputerID, "globex.example.test", apisignin.StatusPending, nil)

		// 1a. Missing Principal in cloud mode MUST fail closed with 401 (never fail open even when Account is in context).
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(ports.WithAccount(req.Context(), acmeAccountID))
		fx.handler.ListSignInRequests(rec, req, gen.ListSignInRequestsParams{})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("missing principal must return 401, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 1b. Cloud handler without Enforcer MUST fail closed with 503.
		noEnfHandler := apisignin.NewHandler(apisignin.HandlerConfig{
			SignInRequests: fx.computers.SignInRequests(),
			Clock:          fx.clock,
			Logger:         fx.logger,
		})
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(enforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		}))
		noEnfHandler.ListSignInRequests(rec, req, gen.ListSignInRequestsParams{})
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("cloud handler with nil enforcer must return 503, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 1c. Cross-tenant mismatch: Principal in acme while context account is globex -> 404 + audited refusal.
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		ctxMismatch := ports.WithAccount(req.Context(), globexAccountID)
		ctxMismatch = enforcer.WithPrincipal(ctxMismatch, enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		})
		fx.handler.ListSignInRequests(rec, req.WithContext(ctxMismatch), gen.ListSignInRequestsParams{})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("principal/context cross-tenant mismatch must return 404, got %d body=%s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), globexSignInID1) {
			t.Fatalf("cross-tenant mismatch leaked globex row: %s", rec.Body.String())
		}

		// 1d. Cross-tenant mismatch via X-Hugo-Account header -> 404 + audited refusal.
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req.Header.Set(enforcer.HeaderTargetAccount, globexAccountID)
		ctxAcme := enforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		})
		fx.handler.ListSignInRequests(rec, req.WithContext(ctxAcme), gen.ListSignInRequestsParams{})
		if rec.Code != http.StatusNotFound {
			t.Fatalf("X-Hugo-Account cross-tenant mismatch must return 404, got %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("defect2_tunnel_header_middleware_transport_gating", func(t *testing.T) {
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		signInRepo := corefakes.NewMemoryRepo[computers.SignInRequest](func(r computers.SignInRequest) string { return r.ID })
		if err := signInRepo.Put(ports.WithAccount(context.Background(), acmeAccountID), computers.SignInRequest{
			ID: acmeSignInID1, AccountID: acmeAccountID, BotID: acmeBotID, ComputerID: acmeComputerID,
			Site: "tunnel.example.test", Status: apisignin.StatusPending, CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("seed: %v", err)
		}

		localH := apisignin.NewLocalHandler(apisignin.BotDeps{SignInRequests: signInRepo, Clock: clk})
		r := chi.NewRouter()
		r.Use(apisignin.TunnelHeaderMiddleware)
		if err := apisignin.MountLocal(r, localH); err != nil {
			t.Fatalf("MountLocal: %v", err)
		}

		// Loopback & socket transports MUST strip/ignore X-Hugo-Account and X-Hugo-Actor -> 401.
		for _, tr := range []botapp.TransportKind{"", botapp.TransportLoopback, botapp.TransportSocket} {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
			if tr != "" {
				req = req.WithContext(botapp.WithTransport(req.Context(), tr))
			}
			req.Header.Set("X-Hugo-Account", acmeAccountID)
			req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("transport=%q with spoofed headers must return 401, got %d body=%s", tr, rec.Code, rec.Body.String())
			}
		}

		// TransportTunnel missing actor header fails closed with 401.
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("tunnel missing X-Hugo-Actor must return 401, got %d", rec.Code)
		}

		// TransportTunnel with conflicting pre-existing account context fails closed with 401.
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(ports.WithAccount(botapp.WithTransport(req.Context(), botapp.TransportTunnel), globexAccountID))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("tunnel conflicting account must return 401, got %d", rec.Code)
		}

		// TransportTunnel with valid headers succeeds with 200.
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), acmeSignInID1) {
			t.Fatalf("valid tunnel request want 200, got %d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("defect3_mfa_binding_and_broker_eviction", func(t *testing.T) {
		fx := setupTestFixture(t, fixtureOpts{useEphemeralBroker: true})
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "bank.example.test", apisignin.StatusPending, nil)
		fx.seedMFAPolicy(acmeAccountID, acmePolicyID1, nil, "bank.example.test", 2)
		ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())

		// Mismatched challenge_id rejected with 422.
		_, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", ownerTok, map[string]any{
			"code":         "111111",
			"challenge_id": "forged-challenge-id",
		}, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("mismatched challenge_id want 422, got %d body=%s", resp.StatusCode, string(body))
		}

		// Mismatched domain rejected with 422.
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", ownerTok, map[string]any{
			"code":   "111111",
			"domain": "evil.example.test",
		}, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("mismatched domain want 422, got %d body=%s", resp.StatusCode, string(body))
		}

		// Valid submissions bind strictly to row.ID + row.Site and enforce max_attempts=2.
		for attempt := 1; attempt <= 2; attempt++ {
			_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", ownerTok, map[string]any{
				"code": "222222",
			}, nil)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("valid attempt %d want 200, got %d body=%s", attempt, resp.StatusCode, string(body))
			}
		}
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", ownerTok, map[string]any{
			"code": "333333",
		}, nil)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("3rd attempt past cap want 409, got %d body=%s", resp.StatusCode, string(body))
		}

		// Verify EphemeralHITLMFABroker evicts expired entries once TTL passes.
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		broker := apisignin.NewEphemeralHITLMFABroker(nil, clk)
		acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
		if _, err := broker.SubmitHITLCode(acctCtx, portprodcap.HITLCodeSubmission{
			AccountID: acmeAccountID, Domain: "bank.example.test", ChallengeID: "ch-1", Code: "123456",
		}); err != nil {
			t.Fatalf("SubmitHITLCode ch-1: %v", err)
		}
		if broker.AttemptEntryCount() != 1 {
			t.Fatalf("expected 1 tracked entry, got %d", broker.AttemptEntryCount())
		}
		clk.Advance(20 * time.Minute)
		if _, err := broker.SubmitHITLCode(acctCtx, portprodcap.HITLCodeSubmission{
			AccountID: acmeAccountID, Domain: "bank.example.test", ChallengeID: "ch-2", Code: "654321",
		}); err != nil {
			t.Fatalf("SubmitHITLCode ch-2: %v", err)
		}
		if broker.AttemptEntryCount() != 1 {
			t.Fatalf("expired entry ch-1 should be evicted, expected 1 entry got %d", broker.AttemptEntryCount())
		}
	})

	t.Run("defect4_idempotency_authz_order_scoping_and_no_plaintext_live_view_url", func(t *testing.T) {
		var takeOverCalls int
		fx := setupTestFixture(t, fixtureOpts{
			wireIdempotency: true,
			botActions: apisignin.BotActionsFunc{
				TakeOver: func(context.Context, computers.SignInRequest, string, gen.SignInTakeOverInput) error {
					takeOverCalls++
					return nil
				},
			},
		})
		liveURL := "https://live.provider.example.test/sessions/top-secret-url?sig=never-cache-me"
		expiresAt := fx.clock.Now().UTC().Add(10 * time.Minute)
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "cloud.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeProviderLiveView,
			BackendKind: ports.BrowserBackendBrowserbaseMCP,
			URL:         liveURL,
			ExpiresAt:   expiresAt,
		})

		ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())
		adminTok := mintTestToken(t, "admin@acme.test", "acme", fx.clock.Now())
		viewerTok := mintTestToken(t, "viewer@acme.test", "acme", fx.clock.Now())

		// First call by owner with Idempotency-Key returns live_view_url.
		_, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{}, map[string]string{
			httpx.HeaderIdempotencyKey: "takeover-key-1",
		})
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), liveURL) {
			t.Fatalf("owner first takeover want 200 with live_view_url, got %d body=%s", resp.StatusCode, string(body))
		}
		if takeOverCalls != 1 {
			t.Fatalf("expected 1 BotActions.OnTakeOver call, got %d", takeOverCalls)
		}

		// Inspect EVERY record stored in IdempotencyRepo: ZERO plaintext live_view_url!
		idemPage, err := fx.idemRepo.List(ports.WithAccount(context.Background(), acmeAccountID), ports.ListOpts{Limit: 100})
		if err != nil || len(idemPage.Items) == 0 {
			t.Fatalf("expected stored idempotency record: len=%d err=%v", len(idemPage.Items), err)
		}
		for _, rec := range idemPage.Items {
			if strings.Contains(string(rec.Body), liveURL) || strings.Contains(string(rec.Body), "live_view_url") {
				t.Fatalf("SECURITY VIOLATION: plaintext live_view_url persisted in IdempotencyRepo: %s", string(rec.Body))
			}
		}

		// Unauthorized viewer replaying the same Idempotency-Key MUST get 403 (Casbin runs BEFORE idempotency!).
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", viewerTok, map[string]any{}, map[string]string{
			httpx.HeaderIdempotencyKey: "takeover-key-1",
		})
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("viewer replay must return 403 before idempotency, got %d body=%s", resp.StatusCode, string(body))
		}
		if strings.Contains(string(body), liveURL) {
			t.Fatalf("viewer response leaked live_view_url: %s", string(body))
		}

		// Direct handler invocation (bypassing HTTP middleware) ALSO enforces Casbin BEFORE idempotency!
		rec := httptest.NewRecorder()
		directReq := httptest.NewRequest(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", strings.NewReader(`{}`))
		directReq.Header.Set("Content-Type", "application/json")
		directReq.Header.Set(httpx.HeaderIdempotencyKey, "takeover-key-1")
		directReq = directReq.WithContext(enforcer.WithPrincipal(ports.WithAccount(directReq.Context(), acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeViewerID),
			UserID:    acmeViewerID,
			AccountID: acmeAccountID,
		}))
		fx.handler.TakeOverSignIn(rec, directReq, acmeSignInID1, gen.TakeOverSignInParams{})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("direct handler viewer replay must return 403 before idempotency, got %d body=%s", rec.Code, rec.Body.String())
		}

		// Second authorized user (admin) using SAME Idempotency-Key does NOT hit owner's cache (principal-scoped) and gets 409 Conflict!
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", adminTok, map[string]any{}, map[string]string{
			httpx.HeaderIdempotencyKey: "takeover-key-1",
		})
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("admin using owner's Idempotency-Key must get 409, got %d body=%s", resp.StatusCode, string(body))
		}

		// Same owner replaying SAME key while unexpired dynamically re-decrypts live_view_url WITHOUT double-invoking BotActions.
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{}, map[string]string{
			httpx.HeaderIdempotencyKey: "takeover-key-1",
		})
		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), liveURL) {
			t.Fatalf("owner replay while unexpired want 200 with fresh live_view_url, got %d body=%s", resp.StatusCode, string(body))
		}
		if takeOverCalls != 1 {
			t.Fatalf("replay must not double-invoke BotActions, got %d calls", takeOverCalls)
		}

		// Advance clock past live_view_expires_at: replaying SAME key MUST refuse (409) instead of replaying expired URL!
		fx.clock.Advance(15 * time.Minute)
		freshOwnerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", freshOwnerTok, map[string]any{}, map[string]string{
			httpx.HeaderIdempotencyKey: "takeover-key-1",
		})
		if resp.StatusCode != http.StatusConflict || strings.Contains(string(body), liveURL) {
			t.Fatalf("replay after expiry must return 409 without URL, got %d body=%s", resp.StatusCode, string(body))
		}
	})

	t.Run("defect5_handoff_mode_override_and_offline_and_expiry_enforcement", func(t *testing.T) {
		fx := setupTestFixture(t, fixtureOpts{wireForwarder: true})
		expiredURL := "https://live.provider.example.test/sessions/expired-session?sig=stale"
		// Seed expired provider_live_view request.
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "expired.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeProviderLiveView,
			BackendKind: ports.BrowserBackendBrowserbaseMCP,
			URL:         expiredURL,
			ExpiresAt:   fx.clock.Now().UTC().Add(-2 * time.Minute),
		})
		// Seed box_screencast request while bot is offline (unregistered in FakeForwarder).
		fx.seedSignIn(acmeAccountID, acmeSignInID2, acmeBotID, acmeComputerID, "offline.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		})
		ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())

		// Attempt to downgrade provider_live_view -> box_screencast: rejected with 409 and never leaks expired URL.
		_, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{
			"handoff_mode": "box_screencast",
		}, nil)
		if resp.StatusCode != http.StatusConflict || strings.Contains(string(body), expiredURL) {
			t.Fatalf("mismatched handoff_mode override want 409 without URL, got %d body=%s", resp.StatusCode, string(body))
		}

		// Calling provider_live_view when expired with no refreshFunc: enforces ErrHandoffExpired -> 409, never leaks URL.
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{}, nil)
		if resp.StatusCode != http.StatusConflict || strings.Contains(string(body), expiredURL) {
			t.Fatalf("expired provider_live_view want 409 without URL, got %d body=%s", resp.StatusCode, string(body))
		}

		// Attempt to bypass box_screencast offline check by passing handoff_mode=provider_live_view: rejected with 409.
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID2+"/take-over", ownerTok, map[string]any{
			"handoff_mode": "provider_live_view",
		}, nil)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("box_screencast override to provider_live_view want 409, got %d body=%s", resp.StatusCode, string(body))
		}

		// Normal box_screencast takeover while bot is offline MUST return 503 bot_offline.
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID2+"/take-over", ownerTok, map[string]any{}, nil)
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), httpx.CodeBotOffline) {
			t.Fatalf("offline box_screencast takeover want 503 bot_offline, got %d body=%s", resp.StatusCode, string(body))
		}
	})

	t.Run("defect6_takeover_holder_spoofing_and_concurrent_hijack", func(t *testing.T) {
		fx := setupTestFixture(t, fixtureOpts{})
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "race.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		})
		// Seed a request already in taken_over state with no recorded holder lease in this handler instance.
		fx.seedSignIn(acmeAccountID, acmeSignInID2, acmeBotID, acmeComputerID, "unknown-holder.example.test", apisignin.StatusTakenOver, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		})

		ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())
		adminTok := mintTestToken(t, "admin@acme.test", "acme", fx.clock.Now())

		// Spoofed holder_id MUST be rejected with 422.
		_, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", ownerTok, map[string]any{
			"holder_id": "user:someone-else",
		}, nil)
		if resp.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("spoofed holder_id want 422, got %d body=%s", resp.StatusCode, string(body))
		}

		// Unknown holder on pre-existing taken_over row MUST return 409 Conflict.
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID2+"/take-over", ownerTok, map[string]any{}, nil)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("taken_over with unknown holder want 409, got %d body=%s", resp.StatusCode, string(body))
		}

		// Concurrent race between owner and admin on same pending request: exactly ONE 200 and ONE 409!
		type raceRes struct {
			who    string
			status int
			body   string
		}
		results := make(chan raceRes, 2)
		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(2)
		for _, tc := range []struct{ who, tok string }{
			{"owner", ownerTok},
			{"admin", adminTok},
		} {
			tc := tc
			go func() {
				defer wg.Done()
				<-start
				_, r, b := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", tc.tok, map[string]any{}, nil)
				results <- raceRes{who: tc.who, status: r.StatusCode, body: string(b)}
			}()
		}
		close(start)
		wg.Wait()
		close(results)

		var wins, conflicts int
		var winnerTok, loserTok string
		for r := range results {
			switch r.status {
			case http.StatusOK:
				wins++
				if r.who == "owner" {
					winnerTok, loserTok = ownerTok, adminTok
				} else {
					winnerTok, loserTok = adminTok, ownerTok
				}
			case http.StatusConflict:
				conflicts++
			default:
				t.Fatalf("unexpected race status from %s: %d body=%s", r.who, r.status, r.body)
			}
		}
		if wins != 1 || conflicts != 1 {
			t.Fatalf("concurrent hijack test want 1 win and 1 conflict, got wins=%d conflicts=%d", wins, conflicts)
		}

		// Loser retrying sequentially STILL gets 409 Conflict; winner re-entering succeeds with 200.
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", loserTok, map[string]any{}, nil)
		if resp.StatusCode != http.StatusConflict {
			t.Fatalf("second user sequential takeover want 409, got %d body=%s", resp.StatusCode, string(body))
		}
		_, resp, body = fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", winnerTok, map[string]any{}, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("same holder re-takeover want 200, got %d body=%s", resp.StatusCode, string(body))
		}
	})

	t.Run("defect7_wireapp_lazy_ports_mfa_forwarding_and_strict_server_chaining", func(t *testing.T) {
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "wire_lazy.sqlite")
		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("migrate Up: %v", err)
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
		compStore, err := computers.NewStore(core.DB(), computers.DialectSQLite)
		if err != nil {
			t.Fatalf("computers.NewStore: %v", err)
		}
		now := time.Now().UTC().Truncate(time.Second)
		if _, err := authzload.NewLoader(core, nil).LoadDefault(ctx); err != nil {
			t.Fatalf("LoadDefault policy: %v", err)
		}
		seedTenantFixtures(t, ctx, core, compStore, nil, now)
		if err := compStore.SignInRequests().Put(ports.WithAccount(ctx, acmeAccountID), computers.SignInRequest{
			ID: acmeSignInID1, AccountID: acmeAccountID, BotID: acmeBotID, ComputerID: acmeComputerID,
			Site: "mfa.example.test", Status: apisignin.StatusPending, CreatedAt: now,
		}); err != nil {
			t.Fatalf("seed sign-in: %v", err)
		}

		// Mark GET /api/v1/bots as implemented in cached spec copy for strict chaining check.
		spec, err := gen.GetSpec()
		if err != nil {
			t.Fatalf("gen.GetSpec: %v", err)
		}
		if botsPath := spec.Paths.Find("/api/v1/bots"); botsPath != nil && botsPath.Get != nil {
			prev := botsPath.Get.Extensions["x-status"]
			botsPath.Get.Extensions["x-status"] = "implemented"
			t.Cleanup(func() { botsPath.Get.Extensions["x-status"] = prev })
		}

		t.Setenv("SESSION_SIGNING_KEY", testSigningKeyHex)
		t.Setenv("KMS_KEY_TOKENS", strings.Repeat("42", 32))

		fwd := corefakes.NewFakeForwarder()
		var forwardedMFA int
		fwd.RegisterDevice(acmeDeviceID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			forwardedMFA++
			_ = httpx.WriteJSON(w, http.StatusOK, gen.SignInMFACodeResult{
				RequestId:         acmeSignInID1,
				Strategy:          string(portprodcap.MFAStrategyHITLQuickEntry),
				Accepted:          true,
				Attempt:           1,
				AttemptsRemaining: 2,
				ExpiresAt:         now.Add(60 * time.Second),
			})
		}))

		// Register apisignin.WireApp BEFORE setting a.Forwarder, a.StrictServer, and enforcer.WireApp!
		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
			ServiceName: "hugo-cloud-api",
		},
			app.WithRegistrations(
				func(a *app.App) { a.Repos.Register("core.store", core) },
				prodcapstore.WireCloud,
				apisignin.WireApp, // wired BEFORE StrictServer, Forwarder, and enforcer.WireApp!
				enforcer.WireApp,
				func(a *app.App) {
					// WireApp MUST NOT have registered a local fallback mfa.broker into a.Repos.
					if _, exists := a.Repos.Lookup(apisignin.RepoNameMFABroker); exists {
						t.Errorf("WireApp must not register fallback %s into a.Repos", apisignin.RepoNameMFABroker)
					}
					a.Forwarder = fwd
					a.StrictServer = strictBotsStub{}
				},
			),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })

		srv := httptest.NewServer(a.Router)
		defer srv.Close()
		ownerTok := mintTestToken(t, "owner@acme.test", "acme", now)

		// 7a. SubmitSignInMFACode lazily resolves late-wired a.Forwarder and forwards over tunnel to bot!
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", strings.NewReader(`{"code":"123456"}`))
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST mfa-code: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || forwardedMFA != 1 {
			t.Fatalf("MFA code must forward over late-wired Forwarder: status=%d forwarded=%d body=%s", resp.StatusCode, forwardedMFA, string(body))
		}

		// 7b. Non-signin route (GET /api/v1/bots) delegates to late-wired a.StrictServer (NOT shadowed with 501)!
		req, _ = http.NewRequest(http.MethodGet, srv.URL+"/api/v1/bots", nil)
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		resp, err = srv.Client().Do(req)
		if err != nil {
			t.Fatalf("GET /api/v1/bots: %v", err)
		}
		body, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("late-wired StrictServer route GET /api/v1/bots was shadowed: status=%d body=%s", resp.StatusCode, string(body))
		}

		// 7c. Registering CAP-MFA-BROKER into a.Repos later is resolved dynamically by SubmitSignInMFACode!
		lateBroker := prodcapfake.NewMFABroker(corefakes.NewFakeClock(now))
		a.Repos.Register(apisignin.RepoNameMFABroker, lateBroker)
		req, _ = http.NewRequest(http.MethodPost, srv.URL+"/api/v1/sign-in-requests/"+acmeSignInID1+"/mfa-code", strings.NewReader(`{"code":"654321"}`))
		req.Header.Set("Authorization", "Bearer "+ownerTok)
		req.Header.Set("Content-Type", "application/json")
		resp, err = srv.Client().Do(req)
		if err != nil {
			t.Fatalf("POST mfa-code with late broker: %v", err)
		}
		body, _ = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK || forwardedMFA != 1 {
			t.Fatalf("late-registered mfa.broker should be resolved dynamically: status=%d forwarded=%d body=%s", resp.StatusCode, forwardedMFA, string(body))
		}
	})

	t.Run("defect8_no_premature_status_persistence_on_downstream_or_enqueue_failure", func(t *testing.T) {
		fx := setupTestFixture(t, fixtureOpts{wireForwarder: true, wireCommands: true})
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "downstream-err.example.test", apisignin.StatusPending, &ports.LiveViewHandoff{
			Mode:        ports.LiveViewModeBoxScreencast,
			BackendKind: ports.BrowserBackendBoxChromeDP,
		})
		ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())
		acctCtx := ports.WithAccount(context.Background(), acmeAccountID)

		// 8a. Downstream 500 on forwarded TakeOver, Finish, and Cancel MUST NOT transition DB status or publish events!
		fx.forwarder.RegisterDevice(acmeDeviceID, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("bot boom"))
		}))
		for _, suffix := range []string{"/take-over", "/finish", "/cancel"} {
			_, resp, _ := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+suffix, ownerTok, map[string]any{}, nil)
			if resp.StatusCode != http.StatusInternalServerError {
				t.Fatalf("forwarded %s want 500, got %d", suffix, resp.StatusCode)
			}
			row, err := fx.computers.SignInRequests().Get(acctCtx, acmeSignInID1)
			if err != nil || row.Status != apisignin.StatusPending {
				t.Fatalf("after downstream 500 on %s, row status MUST stay pending, got %q err=%v", suffix, row.Status, err)
			}
		}
		if events := fx.bus.Published(string(gen.EventTypeSigninFinished)); len(events) != 0 {
			t.Fatalf("downstream 500 must publish 0 signin.finished events, got %d", len(events))
		}

		// 8b. Failed commands.Enqueue on offline Finish MUST NOT transition DB status so retry succeeds!
		fx.forwarder.UnregisterDevice(acmeDeviceID) // offline
		failCmds := &failingCommands{Commands: fx.commands, failErr: errors.New("command queue unavailable")}
		failHandler := apisignin.NewHandler(apisignin.HandlerConfig{
			SignInRequests: fx.computers.SignInRequests(),
			Computers:      fx.computers.Computers(),
			LiveViews:      fx.backends.SignInLiveViews(),
			Forwarder:      fx.forwarder,
			Commands:       failCmds,
			Bus:            fx.bus,
			Clock:          fx.clock,
			Logger:         fx.logger,
			Enforcer:       fx.enforcer,
			Auditor:        fx.auditor,
		})
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(enforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		}))
		failHandler.FinishSignIn(rec, req, acmeSignInID1, gen.FinishSignInParams{})
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("failed Enqueue want 500, got %d body=%s", rec.Code, rec.Body.String())
		}
		row, err := fx.computers.SignInRequests().Get(acctCtx, acmeSignInID1)
		if err != nil || row.Status != apisignin.StatusPending {
			t.Fatalf("after failed Enqueue, row status MUST stay pending, got %q err=%v", row.Status, err)
		}
		if events := fx.bus.Published(string(gen.EventTypeSigninFinished)); len(events) != 0 {
			t.Fatalf("failed Enqueue must publish 0 signin.finished events, got %d", len(events))
		}
		// Retry once command queue recovers -> succeeds with 202 and transitions to finished!
		failCmds.failErr = nil
		rec = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", strings.NewReader(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(enforcer.WithPrincipal(ports.WithAccount(req.Context(), acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		}))
		failHandler.FinishSignIn(rec, req, acmeSignInID1, gen.FinishSignInParams{})
		if rec.Code != http.StatusAccepted {
			t.Fatalf("retry after Enqueue recovery want 202, got %d body=%s", rec.Code, rec.Body.String())
		}
		row, _ = fx.computers.SignInRequests().Get(acctCtx, acmeSignInID1)
		if row.Status != apisignin.StatusFinished {
			t.Fatalf("after successful retry, row status want finished, got %q", row.Status)
		}

		// 8c. Transient BotActions failure in RegisterAppliers MUST NOT persist status prematurely so retry runs BotActions!
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		repo := corefakes.NewMemoryRepo[computers.SignInRequest](func(r computers.SignInRequest) string { return r.ID })
		_ = repo.Put(acctCtx, computers.SignInRequest{
			ID: acmeSignInID2, AccountID: acmeAccountID, BotID: acmeBotID, ComputerID: acmeComputerID,
			Site: "applier-retry.example.test", Status: apisignin.StatusPending, CreatedAt: clk.Now(),
		})
		failOnce := true
		finishApplied := 0
		appliers := corefakes.NewMemoryAppliers()
		if err := apisignin.RegisterAppliers(appliers, apisignin.BotDeps{
			SignInRequests: repo,
			Clock:          clk,
			Actions: apisignin.BotActionsFunc{
				Finish: func(context.Context, computers.SignInRequest, string, string) error {
					if failOnce {
						failOnce = false
						return errors.New("transient resume failure")
					}
					finishApplied++
					return nil
				},
			},
		}); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		payload, _ := json.Marshal(map[string]any{"request_id": acmeSignInID2, "actor": "user:owner"})
		if _, err := appliers.Apply(acctCtx, ports.Command{AccountID: acmeAccountID, Type: apisignin.CommandTypeSignInFinish, Payload: payload}); err == nil {
			t.Fatalf("expected transient BotActions error on first Apply")
		}
		r2, _ := repo.Get(acctCtx, acmeSignInID2)
		if r2.Status != apisignin.StatusPending {
			t.Fatalf("applier must not persist finished on BotActions error, got %q", r2.Status)
		}
		if res, err := appliers.Apply(acctCtx, ports.Command{AccountID: acmeAccountID, Type: apisignin.CommandTypeSignInFinish, Payload: payload}); err != nil || res.Rejected || finishApplied != 1 {
			t.Fatalf("retry after transient BotActions failure must succeed and invoke Finish once: res=%+v err=%v applied=%d", res, err, finishApplied)
		}
		r2, _ = repo.Get(acctCtx, acmeSignInID2)
		if r2.Status != apisignin.StatusFinished {
			t.Fatalf("applier retry want status=finished, got %q", r2.Status)
		}
	})
}

func TestBugbotR2_LocalInstallTokenAndIdempotencyKeyValidation(t *testing.T) {
	t.Run("r2_1_local_hugod_install_token_and_identity_middleware", func(t *testing.T) {
		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		signInRepo := corefakes.NewMemoryRepo[computers.SignInRequest](func(r computers.SignInRequest) string { return r.ID })
		if err := signInRepo.Put(ports.WithAccount(context.Background(), acmeAccountID), computers.SignInRequest{
			ID: acmeSignInID1, AccountID: acmeAccountID, BotID: acmeBotID, ComputerID: acmeComputerID,
			Site: "local-install.example.test", Status: apisignin.StatusPending, CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("seed local sign-in: %v", err)
		}

		const installTok = "test-install-token-secret-0123456789"
		localH := apisignin.NewLocalHandler(apisignin.BotDeps{
			SignInRequests: signInRepo,
			Clock:          clk,
		})

		// Standard hugod local stack: InstallTokenMiddleware + IdentityMiddleware + TunnelHeaderMiddleware.
		r := chi.NewRouter()
		r.Use(botapp.InstallTokenMiddleware(installTok, nil))
		r.Use(botapi.IdentityMiddleware(acmeAccountID, nil))
		r.Use(apisignin.TunnelHeaderMiddleware)
		if err := apisignin.MountLocal(r, localH); err != nil {
			t.Fatalf("MountLocal: %v", err)
		}

		// 1. Unauthenticated loopback request (even with spoofed headers) -> 401.
		req := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportLoopback))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated loopback request want 401, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 2. Authenticated loopback request via InstallTokenMiddleware + IdentityMiddleware -> 200 OK.
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportLoopback))
		req.Header.Set("Authorization", "Bearer "+installTok)
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), acmeSignInID1) {
			t.Fatalf("authenticated loopback GET want 200 with seeded item, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 3. Authenticated Unix-socket request via InstallTokenMiddleware + IdentityMiddleware -> 200 OK + holder=user:local-owner.
		req = httptest.NewRequest(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/take-over", strings.NewReader(`{}`))
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportSocket))
		req.Header.Set("Authorization", "Bearer "+installTok)
		req.Header.Set("Content-Type", "application/json")
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"takeover_holder":"user:local-owner"`) {
			t.Fatalf("authenticated socket take-over want 200 with takeover_holder=user:local-owner, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 4. TransportTunnel stream without enforcer.Principal (even if CallerIdentity is present) MUST fail closed with 401.
		tunnelOnly := chi.NewRouter()
		tunnelOnly.Use(botapi.IdentityMiddleware(acmeAccountID, nil))
		if err := apisignin.MountLocal(tunnelOnly, localH); err != nil {
			t.Fatalf("MountLocal tunnelOnly: %v", err)
		}
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		rec = httptest.NewRecorder()
		tunnelOnly.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("tunnel stream without enforcer.Principal want 401, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 5. TransportTunnel stream WITH TunnelHeaderMiddleware succeeds using enforcer.Principal.
		req = httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportTunnel))
		req.Header.Set("X-Hugo-Account", acmeAccountID)
		req.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeOwnerID))
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), acmeSignInID1) {
			t.Fatalf("authenticated tunnel GET want 200, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 6. Cloud handler (localMode=false) MUST NOT accept botapp.CallerIdentity without enforcer.Principal -> 401.
		fx := setupTestFixture(t, fixtureOpts{})
		rec = httptest.NewRecorder()
		cloudReq := httptest.NewRequest(http.MethodGet, "/api/v1/sign-in-requests", nil)
		cloudCtx := ports.WithAccount(botapp.WithTransport(cloudReq.Context(), botapp.TransportLoopback), acmeAccountID)
		cloudCtx = botapp.WithCaller(cloudCtx, botapp.CallerIdentity{
			Transport: botapp.TransportLoopback,
			IsOwner:   true,
			Actor:     "local-owner",
		})
		fx.handler.ListSignInRequests(rec, cloudReq.WithContext(cloudCtx), gen.ListSignInRequestsParams{})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("cloud handler with local CallerIdentity but no enforcer.Principal want 401, got %d body=%s", rec.Code, rec.Body.String())
		}

		// 7. Local hugod handler WITH a real Casbin Enforcer (loaded from config/casbin/{model.conf,policy.csv})
		// evaluates install-token local owner as "role:owner" -> 200 OK across sign-in and MFA endpoints,
		// while still denying unprivileged tunnel callers (viewer) with 403.
		fx.seedSignIn(acmeAccountID, acmeSignInID2, acmeBotID, acmeComputerID, "casbin-local.example.test", apisignin.StatusPending, nil)
		localWithEnf := apisignin.NewLocalHandler(apisignin.BotDeps{
			SignInRequests: fx.computers.SignInRequests(),
			MFAPolicies:    fx.prodcap.MFASitePolicies(),
			MFABroker:      fx.mfaBroker,
			Clock:          fx.clock,
			Logger:         fx.logger,
			Enforcer:       fx.enforcer,
			Auditor:        fx.auditor,
		})
		rEnf := chi.NewRouter()
		rEnf.Use(botapp.InstallTokenMiddleware(installTok, nil))
		rEnf.Use(botapi.IdentityMiddleware(acmeAccountID, nil))
		rEnf.Use(apisignin.TunnelHeaderMiddleware)
		if err := apisignin.MountLocal(rEnf, localWithEnf); err != nil {
			t.Fatalf("MountLocal with Casbin enforcer: %v", err)
		}

		for _, tc := range []struct {
			name   string
			method string
			path   string
			body   string
		}{
			{"list_sign_in", http.MethodGet, "/api/v1/sign-in-requests", ""},
			{"take_over", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID2 + "/take-over", `{}`},
			{"submit_mfa", http.MethodPost, "/api/v1/sign-in-requests/" + acmeSignInID2 + "/mfa-code", `{"code":"123456"}`},
			{"put_mfa_policy", http.MethodPut, "/api/v1/mfa/site-policies", `{"domain":"casbin-local.example.test","max_attempts":3}`},
		} {
			var bodyReader io.Reader
			if tc.body != "" {
				bodyReader = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, bodyReader)
			req = req.WithContext(botapp.WithTransport(req.Context(), botapp.TransportLoopback))
			req.Header.Set("Authorization", "Bearer "+installTok)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			rEnf.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("local hugod + real Casbin enforcer %s want 200, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
		}

		// Same router over TransportTunnel as viewer MUST still be denied 403 on write operations by Casbin.
		viewerTunnelReq := httptest.NewRequest(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID2+"/take-over", strings.NewReader(`{}`))
		viewerTunnelReq = viewerTunnelReq.WithContext(botapp.WithTransport(viewerTunnelReq.Context(), botapp.TransportTunnel))
		viewerTunnelReq.Header.Set("Content-Type", "application/json")
		viewerTunnelReq.Header.Set("X-Hugo-Account", acmeAccountID)
		viewerTunnelReq.Header.Set("X-Hugo-Actor", enforcer.SubjectForUser(acmeViewerID))
		viewerRec := httptest.NewRecorder()
		rEnf.ServeHTTP(viewerRec, viewerTunnelReq)
		if viewerRec.Code != http.StatusForbidden {
			t.Fatalf("tunnel viewer over local hugod + real Casbin want 403, got %d body=%s", viewerRec.Code, viewerRec.Body.String())
		}
	})

	t.Run("r2_2_idempotency_key_whitespace_and_ascii_bounds", func(t *testing.T) {
		var finishCalls int
		fx := setupTestFixture(t, fixtureOpts{
			wireIdempotency: true,
			botActions: apisignin.BotActionsFunc{
				Finish: func(context.Context, computers.SignInRequest, string, string) error {
					finishCalls++
					return nil
				},
			},
		})
		fx.seedSignIn(acmeAccountID, acmeSignInID1, acmeBotID, acmeComputerID, "idem.example.test", apisignin.StatusPending, nil)
		ownerTok := mintTestToken(t, "owner@acme.test", "acme", fx.clock.Now())

		// Reject interior-space, control-char, and >128/>255 keys over HTTP with 400 (must NOT hash into valid key).
		badKeys := []struct {
			name string
			key  string
		}{
			{"interior_space", "foo bar"},
			{"tab_char", "foo\tbar"},
			{"over_128", strings.Repeat("k", 129)},
			{"over_255", strings.Repeat("k", 256)},
		}
		for _, tc := range badKeys {
			t.Run(tc.name, func(t *testing.T) {
				for _, suffix := range []string{"/take-over", "/finish"} {
					_, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+suffix, ownerTok, map[string]any{}, map[string]string{
						httpx.HeaderIdempotencyKey: tc.key,
					})
					if resp.StatusCode != http.StatusBadRequest {
						t.Fatalf("%s on %s with key=%q want 400, got %d body=%s", tc.name, suffix, tc.key, resp.StatusCode, string(body))
					}
					if !strings.Contains(string(body), "/header/Idempotency-Key") {
						t.Fatalf("%s on %s want pointer /header/Idempotency-Key, got body=%s", tc.name, suffix, string(body))
					}
				}
			})
		}

		// Whitespace-only header value ("   ") delivered in-process MUST NOT be hashed into a valid key (400).
		t.Run("whitespace_only_direct", func(t *testing.T) {
			ownerCtx := enforcer.WithPrincipal(ports.WithAccount(context.Background(), acmeAccountID), enforcer.Principal{
				Subject:   enforcer.SubjectForUser(acmeOwnerID),
				UserID:    acmeOwnerID,
				AccountID: acmeAccountID,
			})
			for _, op := range []string{"take-over", "finish"} {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/"+op, strings.NewReader(`{}`))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set(httpx.HeaderIdempotencyKey, "   ")
				req = req.WithContext(ownerCtx)
				if op == "take-over" {
					fx.handler.TakeOverSignIn(rec, req, acmeSignInID1, gen.TakeOverSignInParams{})
				} else {
					fx.handler.FinishSignIn(rec, req, acmeSignInID1, gen.FinishSignInParams{})
				}
				if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "/header/Idempotency-Key") {
					t.Fatalf("whitespace-only key on %s want 400 /header/Idempotency-Key, got %d body=%s", op, rec.Code, rec.Body.String())
				}
			}
		})

		// Surrounding whitespace trims canonically to match httpx.IdempotencyMiddleware (in-process & HTTP).
		ownerCtx := enforcer.WithPrincipal(ports.WithAccount(context.Background(), acmeAccountID), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		})
		rec := httptest.NewRecorder()
		paddedReq := httptest.NewRequest(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", strings.NewReader(`{"note":"done"}`))
		paddedReq.Header.Set("Content-Type", "application/json")
		paddedReq.Header.Set(httpx.HeaderIdempotencyKey, "  trimmed-key-1  ")
		fx.handler.FinishSignIn(rec, paddedReq.WithContext(ownerCtx), acmeSignInID1, gen.FinishSignInParams{})
		if rec.Code != http.StatusOK || finishCalls != 1 {
			t.Fatalf("first finish with padded key want 200 and 1 call, got %d calls=%d body=%s", rec.Code, finishCalls, rec.Body.String())
		}
		_, resp, body := fx.doReq(http.MethodPost, "/api/v1/sign-in-requests/"+acmeSignInID1+"/finish", ownerTok, map[string]any{"note": "done"}, map[string]string{
			httpx.HeaderIdempotencyKey: "trimmed-key-1",
		})
		if resp.StatusCode != http.StatusOK || finishCalls != 1 {
			t.Fatalf("replay with canonical trimmed key must hit cache without re-running Finish: status=%d calls=%d body=%s", resp.StatusCode, finishCalls, string(body))
		}
	})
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
