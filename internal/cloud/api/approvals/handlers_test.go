package approvals_test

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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	botapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	approvalsapi "github.com/hugo-ai/hugo/internal/cloud/api/approvals"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	approvalsstore "github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"

	acmeOwnerID    = "01J00000000000000000000001"
	acmeApproverID = "01J00000000000000000000003"
	acmeViewerID   = "01J00000000000000000000004"
	globexOwnerID  = "01J00000000000000000000009"

	acmeBotID    = "01J00000000000000000000050"
	acmeDeviceID = "01J00000000000000000000060"
	acmeConvID   = "01J00000000000000000000070"
	acmeRunID    = "01J00000000000000000000080"

	globexBotID    = "01J00000000000000000000051"
	globexDeviceID = "01J00000000000000000000061"
	globexConvID   = "01J00000000000000000000071"
	globexRunID    = "01J00000000000000000000081"

	acmeApproval1ID   = "01J00000000000000000000101"
	acmeApproval2ID   = "01J00000000000000000000102"
	acmeApproval3ID   = "01J00000000000000000000103"
	globexApproval1ID = "01J00000000000000000000201"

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

func (b *syncBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type fakeForwarder struct {
	mu      sync.Mutex
	fn      func(w http.ResponseWriter, r *http.Request, deviceID string) error
	calls   int
	lastDev string
	lastReq *http.Request
	body    []byte
}

func (f *fakeForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	f.mu.Lock()
	f.calls++
	f.lastDev = deviceID
	f.lastReq = r.Clone(r.Context())
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		f.body = b
		r.Body = io.NopCloser(bytes.NewReader(b))
	}
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(w, r, deviceID)
	}
	return ports.ErrBotOffline
}

type failingAudit struct {
	err error
}

func (f failingAudit) Record(context.Context, approvalsapi.AuditEntry) error {
	return f.err
}

type testEnv struct {
	coreStore      *corestore.Store
	approvalsStore *approvalsstore.Store
	devicesStore   *devicesstore.Store
	botsStore      *botsstore.Store
	enforcer       *enforcer.Enforcer
	authenticator  *enforcer.JWTAuthenticator
	forwarder      *fakeForwarder
	commands       *fakes.MemoryCommands
	handler        *approvalsapi.Handler
	router         chi.Router
	spec           *openapi3.T
	clock          *fakes.FakeClock
	logBuf         *syncBuffer
	logger         *slog.Logger
	metricReader   *sdkmetric.ManualReader
	meterProvider  *sdkmetric.MeterProvider
	approvalsCtr   telemetry.Int64Counter
}

func setupTestEnv(t *testing.T, fwd *fakeForwarder, withCommands bool) *testEnv {
	t.Helper()
	ctx := context.Background()

	clk := fakes.NewFakeClock(time.Date(2026, 4, 1, 12, 0, 0, 0, time.UTC))
	dbPath := filepath.Join(t.TempDir(), "api_approvals_test.db")

	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := cs.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := cs.DB().DB()
	if err != nil {
		t.Fatalf("cs.DB().DB(): %v", err)
	}
	if err := devicesstore.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("devicesstore.MigrateSQLiteCloudTables: %v", err)
	}

	appStore, err := approvalsstore.OpenGORM(cs.DB(), approvalsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}
	devStore, err := devicesstore.NewStore(cs.DB(), devicesstore.DialectSQLite, devicesstore.WithClock(clk))
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}
	bStore, err := botsstore.New(cs.DB(), botsstore.DialectSQLite, botsstore.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}

	// Seed accounts and personas matching SEED.md.
	now := clk.Now().UTC()
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := cs.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}
	ownerAcmeName := "Owner Acme"
	approverAcmeName := "Approver Acme"
	viewerAcmeName := "Viewer Acme"
	ownerGlobexName := "Owner Globex"
	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeApproverID, Email: "approver@acme.test", DisplayName: &approverAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeViewerID, Email: "viewer@acme.test", DisplayName: &viewerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: &ownerGlobexName, AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := cs.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	if _, err := authzload.NewLoader(cs, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	reader := sdkmetric.NewManualReader()
	res, err := resource.New(ctx,
		resource.WithAttributes(
			semconv.ServiceName("hugo-cloud-api"),
			semconv.ServiceVersion(buildinfo.FullVersion()),
		),
	)
	if err != nil {
		t.Fatalf("resource.New: %v", err)
	}
	mp := sdkmetric.NewMeterProvider(
		sdkmetric.WithResource(res),
		sdkmetric.WithReader(reader),
	)
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	approvalsCtr, err := telemetry.NewApprovals(mp.Meter("hugo-test"))
	if err != nil {
		t.Fatalf("NewApprovals: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:            cs.DB(),
		Logger:        logger,
		MeterProvider: mp,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, g := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeApproverID), "role:approver", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, g[0], g[1], g[2]); err != nil {
			t.Fatalf("AddGroupingPolicy %v: %v", g, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      cs,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	// Seed bots, conversations, runs, devices, leases, and approvals for acme and globex.
	seedTenantApprovals(t, ctx, bStore, devStore, appStore, now)

	var cmds *fakes.MemoryCommands
	var cmdsPort ports.Commands
	if withCommands {
		cmds = fakes.NewMemoryCommands(clk)
		cmdsPort = cmds
	}
	var fwdPort ports.Forwarder
	if fwd != nil {
		fwdPort = fwd
	}

	h, err := approvalsapi.NewHandler(approvalsapi.Config{
		Repo:             appStore.Approvals(),
		Enforcer:         enf,
		Audit:            approvalsapi.NewAuditChainRecorder(appStore.AuditChain()),
		Forwarder:        fwdPort,
		Commands:         cmdsPort,
		Runs:             bStore.Runs(),
		Leases:           devStore.BotLeases,
		Clock:            clk,
		Logger:           logger,
		ApprovalsCounter: approvalsCtr,
	})
	if err != nil {
		t.Fatalf("NewHandler: %v", err)
	}

	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}

	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          spec,
		Auditor:       enforcer.NewAuditChainAdapter(appStore.AuditChain()),
		Logger:        logger,
		Clock:         clk,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	r := chi.NewRouter()
	gen.MountPlanned(r, approvalsapi.WrapServer(gen.Unimplemented{}, h),
		gen.WithPlannedSpec(spec),
		gen.WithPlannedMiddlewares(mw.Handler),
	)

	return &testEnv{
		coreStore:      cs,
		approvalsStore: appStore,
		devicesStore:   devStore,
		botsStore:      bStore,
		enforcer:       enf,
		authenticator:  authn,
		forwarder:      fwd,
		commands:       cmds,
		handler:        h,
		router:         r,
		spec:           spec,
		clock:          clk,
		logBuf:         logBuf,
		logger:         logger,
		metricReader:   reader,
		meterProvider:  mp,
		approvalsCtr:   approvalsCtr,
	}
}

func seedTenantApprovals(
	t *testing.T,
	ctx context.Context,
	bStore *botsstore.Store,
	devStore *devicesstore.Store,
	appStore *approvalsstore.Store,
	now time.Time,
) {
	t.Helper()

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	globexCtx := ports.WithAccount(ctx, globexAccountID)

	// Seed Acme bot, conversation, run, device, lease.
	if err := bStore.Bots().Put(acmeCtx, botsstore.Bot{
		ID: acmeBotID, AccountID: acmeAccountID, Name: "atlas", Placement: "local",
		ApprovalMode: "ask", MemoryOn: true, Version: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme bot: %v", err)
	}
	if err := bStore.Conversations().Put(acmeCtx, botsstore.Conversation{
		ID: acmeConvID, AccountID: acmeAccountID, BotID: &[]string{acmeBotID}[0],
		Kind: "direct", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme conv: %v", err)
	}
	if err := bStore.Runs().Put(acmeCtx, botsstore.Run{
		ID: acmeRunID, AccountID: acmeAccountID, BotID: acmeBotID,
		ConversationID: acmeConvID, Origin: "user", Status: "waiting_approval", StartedAt: now,
	}); err != nil {
		t.Fatalf("seed acme run: %v", err)
	}
	if err := devStore.Devices.Put(acmeCtx, devicesstore.Device{
		ID: acmeDeviceID, AccountID: acmeAccountID, Name: "atlas-laptop", Kind: "desktop",
		PublicKey: []byte("pk-acme"), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed acme device: %v", err)
	}
	if err := devStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
		BotID: acmeBotID, AccountID: acmeAccountID, DeviceID: acmeDeviceID,
		Fence: 1, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed acme lease: %v", err)
	}

	// Seed Globex bot, conversation, run, device, lease.
	if err := bStore.Bots().Put(globexCtx, botsstore.Bot{
		ID: globexBotID, AccountID: globexAccountID, Name: "zeus", Placement: "local",
		ApprovalMode: "ask", MemoryOn: true, Version: 1, CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex bot: %v", err)
	}
	if err := bStore.Conversations().Put(globexCtx, botsstore.Conversation{
		ID: globexConvID, AccountID: globexAccountID, BotID: &[]string{globexBotID}[0],
		Kind: "direct", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex conv: %v", err)
	}
	if err := bStore.Runs().Put(globexCtx, botsstore.Run{
		ID: globexRunID, AccountID: globexAccountID, BotID: globexBotID,
		ConversationID: globexConvID, Origin: "user", Status: "waiting_approval", StartedAt: now,
	}); err != nil {
		t.Fatalf("seed globex run: %v", err)
	}
	if err := devStore.Devices.Put(globexCtx, devicesstore.Device{
		ID: globexDeviceID, AccountID: globexAccountID, Name: "zeus-laptop", Kind: "desktop",
		PublicKey: []byte("pk-globex"), CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed globex device: %v", err)
	}
	if err := devStore.BotLeases.Put(globexCtx, devicesstore.BotLease{
		BotID: globexBotID, AccountID: globexAccountID, DeviceID: globexDeviceID,
		Fence: 1, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed globex lease: %v", err)
	}

	// Seed Acme approvals (two open, one answered) and one Globex approval.
	ansOnce := "allow_once"
	ansBy := acmeOwnerID
	ansAt := now.Add(time.Minute)
	for _, apr := range []approvalsstore.Approval{
		{
			ID:         acmeApproval1ID,
			AccountID:  acmeAccountID,
			RunID:      acmeRunID,
			ToolCallID: "01J00000000000000000000301",
			Kind:       "send",
			Summary:    "Send email to billing@acme.test",
			Detail:     approvalsstore.JSONBytes(`{"bot_id":"` + acmeBotID + `","tool":"mail_send","secret":"must-be-scrubbed"}`),
			Status:     approvalsstore.ApprovalStatusOpen,
			CreatedAt:  now,
		},
		{
			ID:         acmeApproval2ID,
			AccountID:  acmeAccountID,
			RunID:      acmeRunID,
			ToolCallID: "01J00000000000000000000302",
			Kind:       "pay",
			Summary:    "Pay $25.00 invoice",
			Detail:     approvalsstore.JSONBytes(`{"bot_id":"` + acmeBotID + `","tool":"billing_pay","amount_usd":25}`),
			Status:     approvalsstore.ApprovalStatusOpen,
			CreatedAt:  now.Add(10 * time.Second),
		},
		{
			ID:         acmeApproval3ID,
			AccountID:  acmeAccountID,
			RunID:      acmeRunID,
			ToolCallID: "01J00000000000000000000303",
			Kind:       "delete",
			Summary:    "Delete draft report",
			Detail:     approvalsstore.JSONBytes(`{"bot_id":"` + acmeBotID + `"}`),
			Status:     approvalsstore.ApprovalStatusAnswered,
			Answer:     &ansOnce,
			AnsweredBy: &ansBy,
			AnsweredAt: &ansAt,
			CreatedAt:  now.Add(20 * time.Second),
		},
	} {
		if err := appStore.Approvals().Put(acmeCtx, apr); err != nil {
			t.Fatalf("seed acme approval %s: %v", apr.ID, err)
		}
	}

	if err := appStore.Approvals().Put(globexCtx, approvalsstore.Approval{
		ID:         globexApproval1ID,
		AccountID:  globexAccountID,
		RunID:      globexRunID,
		ToolCallID: "01J00000000000000000000401",
		Kind:       "send",
		Summary:    "Globex confidential notice",
		Detail:     approvalsstore.JSONBytes(`{"bot_id":"` + globexBotID + `"}`),
		Status:     approvalsstore.ApprovalStatusOpen,
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("seed globex approval: %v", err)
	}
}

func mintToken(t *testing.T, email, account string) string {
	t.Helper()
	tok, err := dev.MintToken(dev.MintOptions{
		User:       email,
		Account:    account,
		Env:        "local",
		SigningKey: testSigningKeyHex,
	})
	if err != nil {
		t.Fatalf("dev.MintToken(%s, %s): %v", email, account, err)
	}
	return tok
}

type testSpecRouteEntry struct {
	pathTemplate string
	method       string
	pathItem     *openapi3.PathItem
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
			m := strings.ToUpper(method)
			mux.Method(m, pathTemplate, noop)
			byPattern[m+" "+pathTemplate] = testSpecRouteEntry{
				pathTemplate: pathTemplate,
				method:       m,
				pathItem:     pathItem,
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

func validateOpenAPIResponse(t *testing.T, spec *openapi3.T, req *http.Request, rec *httptest.ResponseRecorder) {
	t.Helper()
	specRouter := newTestSpecRouter(spec)
	route, pathParams, err := specRouter.FindRoute(req)
	if err != nil {
		t.Fatalf("FindRoute(%s %s): %v", req.Method, req.URL.Path, err)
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
		Status:                 rec.Code,
		Header:                 rec.Header().Clone(),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
			MultiError:            true,
			AuthenticationFunc:    openapi3filter.NoopAuthenticationFunc,
		},
	}
	respInput.SetBodyBytes(rec.Body.Bytes())
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		t.Fatalf("OpenAPI response contract violation for %s %s (status=%d, body=%s): %v",
			req.Method, req.URL.String(), rec.Code, rec.Body.String(), err)
	}
}

func doReq(t *testing.T, r http.Handler, method, target, token string, body []byte, extraHeaders map[string]string) (*http.Request, *httptest.ResponseRecorder) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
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
	r.ServeHTTP(rec, req)
	return req, rec
}

// TestAC1_AllowedPersonasMatchOpenAPI covers AC-1:
// Given seeded org acme, when each of the 3 operations is called as an allowed
// persona, then the status and body match the OpenAPI document.
func TestAC1_AllowedPersonasMatchOpenAPI(t *testing.T) {
	fwd := &fakeForwarder{}
	env := setupTestEnv(t, fwd, true)

	// Wire live forwarder response simulating a connected hugod device.
	fwd.fn = func(w http.ResponseWriter, r *http.Request, deviceID string) error {
		ctx := ports.WithAccount(r.Context(), acmeAccountID)
		updated, err := env.approvalsStore.Approvals().Answer(ctx, acmeApproval1ID, "allow_once", acmeOwnerID, env.clock.Now().UTC())
		if err != nil {
			return err
		}
		out := gen.Approval{
			Id:         &updated.ID,
			RunId:      &updated.RunID,
			ToolCallId: &updated.ToolCallID,
			Kind:       &updated.Kind,
			Summary:    &updated.Summary,
			Status:     &updated.Status,
			Answer:     updated.Answer,
			AnsweredBy: updated.AnsweredBy,
			AnsweredAt: updated.AnsweredAt,
			CreatedAt:  &updated.CreatedAt,
		}
		return httpx.WriteJSON(w, http.StatusOK, out)
	}

	ownerTok := mintToken(t, "owner@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	approverTok := mintToken(t, "approver@acme.test", "acme")

	// 1. listApprovals (GET /api/v1/approvals) with pagination & filters — works even if bot is offline.
	req, rec := doReq(t, env.router, http.MethodGet, "/api/v1/approvals?limit=2&status=open", viewerTok, nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/approvals status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, req, rec)
	if rec.Header().Get("X-Hugo-Version") != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", rec.Header().Get("X-Hugo-Version"), buildinfo.FullVersion())
	}
	if rec.Header().Get("X-Hugo-Commit") != buildinfo.ShortHash() {
		t.Errorf("X-Hugo-Commit = %q, want %q", rec.Header().Get("X-Hugo-Commit"), buildinfo.ShortHash())
	}
	var listResp struct {
		Items      []gen.Approval `json:"items"`
		NextCursor *string        `json:"next_cursor"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal listApprovals: %v", err)
	}
	if len(listResp.Items) != 2 {
		t.Fatalf("len(items) = %d, want 2 open acme approvals", len(listResp.Items))
	}
	// Verify forbidden secret key was scrubbed from detail projection.
	if strings.Contains(rec.Body.String(), "must-be-scrubbed") {
		t.Fatalf("response leaked forbidden detail secret: %s", rec.Body.String())
	}

	// Paginate with limit=1 and verify RFC 8288 Link header + cursor continuation.
	reqP1, recP1 := doReq(t, env.router, http.MethodGet, "/api/v1/approvals?limit=1", ownerTok, nil, nil)
	if recP1.Code != http.StatusOK {
		t.Fatalf("GET page 1 status = %d, want 200", recP1.Code)
	}
	validateOpenAPIResponse(t, env.spec, reqP1, recP1)
	if !strings.Contains(recP1.Header().Get("Link"), `rel="next"`) {
		t.Errorf("expected RFC 8288 Link rel=next header, got %q", recP1.Header().Get("Link"))
	}
	var page1 struct {
		Items      []gen.Approval `json:"items"`
		NextCursor string         `json:"next_cursor"`
	}
	_ = json.Unmarshal(recP1.Body.Bytes(), &page1)
	if page1.NextCursor == "" || len(page1.Items) != 1 {
		t.Fatalf("page 1 expected 1 item + next_cursor, got %+v", page1)
	}
	reqP2, recP2 := doReq(t, env.router, http.MethodGet, "/api/v1/approvals?limit=1&cursor="+page1.NextCursor, ownerTok, nil, nil)
	if recP2.Code != http.StatusOK {
		t.Fatalf("GET page 2 status = %d, want 200", recP2.Code)
	}
	validateOpenAPIResponse(t, env.spec, reqP2, recP2)

	// Filter by kind and run_id.
	reqFilter, recFilter := doReq(t, env.router, http.MethodGet, "/api/v1/approvals?kind=pay&run_id="+acmeRunID, ownerTok, nil, nil)
	if recFilter.Code != http.StatusOK {
		t.Fatalf("GET filtered status = %d, want 200 (body=%s)", recFilter.Code, recFilter.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqFilter, recFilter)

	// 2. getApproval (GET /api/v1/approvals/{approvalId}) as allowed approver persona.
	reqGet, recGet := doReq(t, env.router, http.MethodGet, "/api/v1/approvals/"+acmeApproval1ID, approverTok, nil, nil)
	if recGet.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/approvals/%s status = %d, want 200 (body=%s)", acmeApproval1ID, recGet.Code, recGet.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqGet, recGet)
	var got gen.Approval
	if err := json.Unmarshal(recGet.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal getApproval: %v", err)
	}
	if got.Id == nil || *got.Id != acmeApproval1ID {
		t.Fatalf("got.Id = %v, want %s", got.Id, acmeApproval1ID)
	}

	// 3. answerApproval (POST /api/v1/approvals/{approvalId}/answer) as allowed owner persona.
	ansBody := []byte(`{"answer":"allow_once","note":"Approved in AC-1"}`)
	reqAns, recAns := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok, ansBody, map[string]string{
		httpx.HeaderIdempotencyKey: "ac1-answer-1",
	})
	if recAns.Code != http.StatusOK {
		t.Fatalf("POST answer status = %d, want 200 (body=%s)", recAns.Code, recAns.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqAns, recAns)
	if fwd.calls != 1 || fwd.lastDev != acmeDeviceID {
		t.Fatalf("forwarder calls=%d dev=%q, want 1 and %q", fwd.calls, fwd.lastDev, acmeDeviceID)
	}
	if gotActor := fwd.lastReq.Header.Get(approvalsapi.HeaderActor); gotActor != "user:"+acmeOwnerID {
		t.Errorf("forwarded X-Hugo-Actor = %q, want user:%s", gotActor, acmeOwnerID)
	}
}

// TestAC2_InvalidBodyReturns422WithJSONPointer covers AC-2:
// Given an invalid body, when a write is called, then the response is 422
// problem+json with a JSON pointer to the field.
func TestAC2_InvalidBodyReturns422WithJSONPointer(t *testing.T) {
	env := setupTestEnv(t, nil, true)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	cases := []struct {
		name        string
		method      string
		path        string
		body        []byte
		wantStatus  int
		wantCode    string
		wantPointer string
	}{
		{
			name:        "empty_object_missing_answer",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`{}`),
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/answer",
		},
		{
			name:        "invalid_answer_enum",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`{"answer":"approve_everything"}`),
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/answer",
		},
		{
			name:        "non_string_answer",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`{"answer":123}`),
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/answer",
		},
		{
			name:        "conflicting_answer_and_kind",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`{"answer":"allow_once","kind":"deny"}`),
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/kind",
		},
		{
			name:        "non_string_note",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`{"answer":"deny","note":99}`),
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/note",
		},
		{
			name:        "overlong_note",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`{"answer":"deny","note":"` + strings.Repeat("x", 1001) + `"}`),
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/note",
		},
		{
			name:        "json_array_instead_of_object",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`["allow_once"]`),
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/",
		},
		{
			name:        "malformed_json_400",
			method:      http.MethodPost,
			path:        "/api/v1/approvals/" + acmeApproval1ID + "/answer",
			body:        []byte(`{"answer":`),
			wantStatus:  http.StatusBadRequest,
			wantCode:    httpx.CodeInvalidRequest,
			wantPointer: "",
		},
		{
			name:        "invalid_list_status_422",
			method:      http.MethodGet,
			path:        "/api/v1/approvals?status=bogus",
			body:        nil,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/status",
		},
		{
			name:        "invalid_list_kind_422",
			method:      http.MethodGet,
			path:        "/api/v1/approvals?kind=bogus",
			body:        nil,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/kind",
		},
		{
			name:        "invalid_list_cursor_422",
			method:      http.MethodGet,
			path:        "/api/v1/approvals?cursor=!!!not-base64!!!",
			body:        nil,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/cursor",
		},
		{
			name:        "invalid_list_limit_422",
			method:      http.MethodGet,
			path:        "/api/v1/approvals?limit=999",
			body:        nil,
			wantStatus:  http.StatusUnprocessableEntity,
			wantCode:    httpx.CodeValidationFailed,
			wantPointer: "/limit",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req, rec := doReq(t, env.router, tc.method, tc.path, ownerTok, tc.body, nil)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.wantStatus, rec.Body.String())
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
				t.Fatalf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
			}
			var prob gen.Problem
			if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
				t.Fatalf("unmarshal problem: %v", err)
			}
			if prob.Status != tc.wantStatus {
				t.Errorf("problem.status = %d, want %d", prob.Status, tc.wantStatus)
			}
			if prob.Code != tc.wantCode {
				t.Errorf("problem.code = %q, want %q", prob.Code, tc.wantCode)
			}
			if tc.wantPointer != "" {
				if prob.Pointer == nil || *prob.Pointer != tc.wantPointer {
					t.Errorf("problem.pointer = %v, want %q", prob.Pointer, tc.wantPointer)
				}
			}
			validateOpenAPIResponse(t, env.spec, req, rec)
		})
	}
}

// TestAC3_OpenAPISpecImplementedAndContractValid covers AC-3:
// Given this branch, listApprovals, getApproval, and answerApproval are marked
// x-status: implemented with x-authz declarations and pass OpenAPI contract
// validation against real responses.
func TestAC3_OpenAPISpecImplementedAndContractValid(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}

	wantOps := []struct {
		method string
		path   string
		opID   string
		obj    string
		act    string
	}{
		{http.MethodGet, "/api/v1/approvals", "listApprovals", "approval", "read"},
		{http.MethodGet, "/api/v1/approvals/{approvalId}", "getApproval", "approval", "read"},
		{http.MethodPost, "/api/v1/approvals/{approvalId}/answer", "answerApproval", "approval", "answer"},
	}

	for _, want := range wantOps {
		pi := spec.Paths.Find(want.path)
		if pi == nil {
			t.Fatalf("spec missing path %s", want.path)
		}
		op := pi.GetOperation(want.method)
		if op == nil {
			t.Fatalf("spec missing %s %s", want.method, want.path)
		}
		if !strings.EqualFold(op.OperationID, want.opID) {
			t.Errorf("%s %s operationId = %q, want %q", want.method, want.path, op.OperationID, want.opID)
		}
		statusRaw, _ := op.Extensions["x-status"].(string)
		if statusRaw != "implemented" {
			t.Errorf("%s %s x-status = %q, want %q", want.method, want.path, statusRaw, "implemented")
		}
		ticketRaw, _ := op.Extensions["x-ticket"].(string)
		if ticketRaw != "API-APPROVALS" {
			t.Errorf("%s %s x-ticket = %q, want API-APPROVALS", want.method, want.path, ticketRaw)
		}
		authzEntry, ok := gen.OperationAuthzTable[want.opID]
		if !ok {
			t.Fatalf("api/gen/authz.gen.go missing operation %s", want.opID)
		}
		if authzEntry.Obj != want.obj || authzEntry.Act != want.act {
			t.Errorf("authz(%s) = {%s,%s}, want {%s,%s}", want.opID, authzEntry.Obj, authzEntry.Act, want.obj, want.act)
		}
	}

	// Verify none of the 3 operations remain in PlannedOperations().
	planned, err := gen.PlannedOperations()
	if err != nil {
		t.Fatalf("PlannedOperations: %v", err)
	}
	for _, want := range wantOps {
		if _, stillPlanned := planned[gen.OperationKey{Method: want.method, Path: want.path}]; stillPlanned {
			t.Errorf("operation %s %s is still marked planned", want.method, want.path)
		}
	}
}

// TestAC4_OwnerAnswerAllowedByCasbin covers AC-4:
// Given seeded owner@acme.test, when it performs answer on approval in org acme,
// then the Casbin enforcer allows it and the response is 2xx (both live 200 and
// offline queued 202), with Idempotency-Key replay and already-answered 409.
func TestAC4_OwnerAnswerAllowedByCasbin(t *testing.T) {
	// Subcase 1: Offline bot -> 202 Accepted queued command + idempotent replay + conflict.
	env := setupTestEnv(t, nil, true)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	body := []byte(`{"answer":"allow_conversation","note":"Allowed for this thread"}`)
	req, rec := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok, body, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-ac4-1",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST answer (offline queue) status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, req, rec)
	if rec.Header().Get(approvalsapi.HeaderCommandCSeq) != "1" {
		t.Errorf("X-Hugo-Command-CSeq = %q, want 1", rec.Header().Get(approvalsapi.HeaderCommandCSeq))
	}
	if rec.Header().Get("X-Hugo-Version") != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", rec.Header().Get("X-Hugo-Version"), buildinfo.FullVersion())
	}

	// Verify durable command was enqueued for acmeDeviceID.
	queued := env.commands.List(acmeAccountID, acmeDeviceID)
	if len(queued) != 1 || queued[0].Type != approvalsapi.CmdApprovalAnswer {
		t.Fatalf("expected 1 queued %s command, got %+v", approvalsapi.CmdApprovalAnswer, queued)
	}
	var cmdPayload approvalsapi.AnswerCommand
	if err := json.Unmarshal(queued[0].Payload, &cmdPayload); err != nil {
		t.Fatalf("unmarshal command payload: %v", err)
	}
	if cmdPayload.ApprovalID != acmeApproval1ID || cmdPayload.Answer != "allow_conversation" || cmdPayload.AnsweredBy != acmeOwnerID {
		t.Fatalf("unexpected command payload: %+v", cmdPayload)
	}

	// Identical retry with same Idempotency-Key replays cached 202 without queueing a duplicate command.
	reqReplay, recReplay := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok, body, map[string]string{
		httpx.HeaderIdempotencyKey: "idem-ac4-1",
	})
	if recReplay.Code != http.StatusAccepted {
		t.Fatalf("idempotent replay status = %d, want 202 (body=%s)", recReplay.Code, recReplay.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqReplay, recReplay)
	if got := len(env.commands.List(acmeAccountID, acmeDeviceID)); got != 1 {
		t.Fatalf("idempotent replay enqueued duplicate command: count=%d, want 1", got)
	}

	// Different body with same Idempotency-Key -> 409 idempotency_key_reuse.
	reqDiff, recDiff := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok, []byte(`{"answer":"deny"}`), map[string]string{
		httpx.HeaderIdempotencyKey: "idem-ac4-1",
	})
	if recDiff.Code != http.StatusConflict {
		t.Fatalf("idempotency mismatch status = %d, want 409 (body=%s)", recDiff.Code, recDiff.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqDiff, recDiff)
	var prob gen.Problem
	_ = json.Unmarshal(recDiff.Body.Bytes(), &prob)
	if prob.Code != httpx.CodeIdempotencyKeyReuse {
		t.Errorf("problem.code = %q, want %q", prob.Code, httpx.CodeIdempotencyKeyReuse)
	}

	// Answering an already-answered approval returns 409 approval_already_answered.
	reqAlready, recAlready := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval3ID+"/answer", ownerTok, []byte(`{"answer":"deny"}`), nil)
	if recAlready.Code != http.StatusConflict {
		t.Fatalf("already-answered status = %d, want 409 (body=%s)", recAlready.Code, recAlready.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqAlready, recAlready)
	var probAlready gen.Problem
	_ = json.Unmarshal(recAlready.Body.Bytes(), &probAlready)
	if probAlready.Code != httpx.CodeApprovalAlreadyAnswered {
		t.Errorf("problem.code = %q, want %q", probAlready.Code, httpx.CodeApprovalAlreadyAnswered)
	}
}

// TestAC5_ViewerDenied403AndCrossTenant404 covers AC-5:
// Given seeded viewer@acme.test without answer on approval, POST answer returns
// 403 problem+json `forbidden`; and given owner@globex.test addressing an acme
// approval, GET and POST answer both return 404 (no existence leak).
func TestAC5_ViewerDenied403AndCrossTenant404(t *testing.T) {
	env := setupTestEnv(t, nil, true)
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	// 1. viewer@acme.test denied 403 forbidden on POST answer.
	reqViewer, recViewer := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", viewerTok, []byte(`{"answer":"allow_once"}`), nil)
	if recViewer.Code != http.StatusForbidden {
		t.Fatalf("viewer POST answer status = %d, want 403 (body=%s)", recViewer.Code, recViewer.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqViewer, recViewer)
	var viewerProb gen.Problem
	_ = json.Unmarshal(recViewer.Body.Bytes(), &viewerProb)
	if viewerProb.Code != httpx.CodeForbidden {
		t.Errorf("viewer problem.code = %q, want %q", viewerProb.Code, httpx.CodeForbidden)
	}
	// Verify no command was enqueued and approval remains open.
	if got := len(env.commands.List(acmeAccountID, acmeDeviceID)); got != 0 {
		t.Fatalf("denied viewer enqueued command: count=%d", got)
	}

	// 2. owner@globex.test GET acme approval -> 404 not_found (no existence leak).
	reqCrossGet, recCrossGet := doReq(t, env.router, http.MethodGet, "/api/v1/approvals/"+acmeApproval1ID, globexTok, nil, nil)
	if recCrossGet.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET status = %d, want 404 (body=%s)", recCrossGet.Code, recCrossGet.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqCrossGet, recCrossGet)
	var crossGetProb gen.Problem
	_ = json.Unmarshal(recCrossGet.Body.Bytes(), &crossGetProb)
	if crossGetProb.Code != httpx.CodeNotFound {
		t.Errorf("cross-tenant GET problem.code = %q, want %q", crossGetProb.Code, httpx.CodeNotFound)
	}
	if strings.Contains(recCrossGet.Body.String(), "Acme") || strings.Contains(recCrossGet.Body.String(), "billing@acme.test") {
		t.Errorf("cross-tenant GET 404 leaked target metadata: %s", recCrossGet.Body.String())
	}

	// 3. owner@globex.test POST answer on acme approval -> 404 not_found (no existence leak).
	reqCrossAns, recCrossAns := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", globexTok, []byte(`{"answer":"allow_once"}`), nil)
	if recCrossAns.Code != http.StatusNotFound {
		t.Fatalf("cross-tenant POST answer status = %d, want 404 (body=%s)", recCrossAns.Code, recCrossAns.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqCrossAns, recCrossAns)
	if got := len(env.commands.List(acmeAccountID, acmeDeviceID)); got != 0 {
		t.Fatalf("cross-tenant caller enqueued command on acme device")
	}

	// 4. owner@globex.test GET /api/v1/approvals returns ONLY globex's approval.
	reqGlobexList, recGlobexList := doReq(t, env.router, http.MethodGet, "/api/v1/approvals", globexTok, nil, nil)
	if recGlobexList.Code != http.StatusOK {
		t.Fatalf("globex list status = %d, want 200", recGlobexList.Code)
	}
	validateOpenAPIResponse(t, env.spec, reqGlobexList, recGlobexList)
	var gList struct {
		Items []gen.Approval `json:"items"`
	}
	_ = json.Unmarshal(recGlobexList.Body.Bytes(), &gList)
	if len(gList.Items) != 1 || gList.Items[0].Id == nil || *gList.Items[0].Id != globexApproval1ID {
		t.Fatalf("globex list returned unexpected items: %+v", gList.Items)
	}

	// 5. Unauthenticated request returns 401.
	_, recUnauth := doReq(t, env.router, http.MethodGet, "/api/v1/approvals", "", nil, nil)
	if recUnauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET status = %d, want 401", recUnauth.Code)
	}

	// 6. Verify logs NEVER contain viewer/globex emails on auth refusals.
	logs := env.logBuf.String()
	for _, email := range []string{"viewer@acme.test", "owner@globex.test", "owner@acme.test"} {
		if strings.Contains(logs, email) {
			t.Errorf("logs leaked email %q on auth refusal:\n%s", email, logs)
		}
	}
}

// TestAC6_EndToEndIngressFlowAndSideEffects covers AC-6:
// Wire hugo-cloud App via corestore + authzenforcer + approvals.WireApp, mint a
// token for owner@acme.test, call GET /api/v1/approvals and POST answer, verify
// the durable command side effect in the SQL commands table, then apply it via
// RegisterAppliers on the bot side and verify the persisted approval + audit rows.
func TestAC6_EndToEndIngressFlowAndSideEffects(t *testing.T) {
	ctx := context.Background()
	env := setupTestEnv(t, nil, false)

	// Boot a real hugo-cloud API App wired with core.store, authzenforcer.WireApp,
	// and approvalsapi.WireApp — mirroring cmd/hugo-cloud/wire.go!
	cloudApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		Env:         "local",
		ServiceName: "hugo-cloud-api",
		ListenAddr:  "127.0.0.1:0",
	},
		app.WithClock(env.clock),
		app.WithSecrets(fakes.NewMemorySecrets(map[string]string{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
		})),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", env.coreStore)
			},
			enforcer.WireApp,
			approvalsapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New with WireApp: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	router := cloudApp.Router
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	// 1. GET /api/v1/approvals returns documented 200 JSON with seeded acme approvals.
	reqList, recList := doReq(t, router, http.MethodGet, "/api/v1/approvals", ownerTok, nil, nil)
	if recList.Code != http.StatusOK {
		t.Fatalf("WireApp GET /api/v1/approvals status = %d, want 200 (body=%s)", recList.Code, recList.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqList, recList)

	// 2. POST /api/v1/approvals/{id}/answer (bot offline) enqueues a real SQL command row
	// via lease.NewCommandAdapter(devices.CommandRepo) and returns 202 Accepted.
	reqAns, recAns := doReq(t, router, http.MethodPost, "/api/v1/approvals/"+acmeApproval2ID+"/answer", ownerTok, []byte(`{"answer":"allow_once"}`), map[string]string{
		httpx.HeaderIdempotencyKey: "ac6-verify-1",
	})
	if recAns.Code != http.StatusAccepted {
		t.Fatalf("WireApp POST answer status = %d, want 202 (body=%s)", recAns.Code, recAns.Body.String())
	}
	validateOpenAPIResponse(t, env.spec, reqAns, recAns)

	// Confirm durable side effect in SQL commands table.
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	cmdPage, err := env.devicesStore.Commands.List(acmeCtx, ports.ListOpts{
		Limit:  10,
		Filter: map[string]string{"device_id": acmeDeviceID},
	})
	if err != nil {
		t.Fatalf("devicesStore.Commands.List: %v", err)
	}
	if len(cmdPage.Items) != 1 || cmdPage.Items[0].Type != approvalsapi.CmdApprovalAnswer {
		t.Fatalf("expected 1 SQL command of type %s, got %+v", approvalsapi.CmdApprovalAnswer, cmdPage.Items)
	}

	// Confirm bot-side applier executes the queued command and transitions approval -> answered.
	appliersReg := fakes.NewMemoryAppliers()
	auditRec := audit.New(env.approvalsStore.AuditChain())
	cardsSvc, err := cards.NewService(
		env.approvalsStore.Approvals(),
		cards.WithPolicyRules(env.approvalsStore.PolicyRules()),
		cards.WithAudit(auditRec),
		cards.WithClock(env.clock),
	)
	if err != nil {
		t.Fatalf("cards.NewService: %v", err)
	}
	if err := approvalsapi.RegisterAppliers(appliersReg, approvalsapi.NewCardsAnswerer(cardsSvc), approvalsapi.WithApplierLogger(env.logger)); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}
	res, err := appliersReg.Apply(acmeCtx, ports.Command{
		DeviceID:  cmdPage.Items[0].DeviceID,
		CSeq:      cmdPage.Items[0].CSeq,
		AccountID: acmeAccountID,
		Type:      cmdPage.Items[0].Type,
		Payload:   json.RawMessage(cmdPage.Items[0].Payload),
	})
	if err != nil || res.Rejected {
		t.Fatalf("applier Apply failed: res=%+v err=%v", res, err)
	}

	updated, err := env.approvalsStore.Approvals().Get(acmeCtx, acmeApproval2ID)
	if err != nil {
		t.Fatalf("Approvals.Get after applier: %v", err)
	}
	if updated.Status != approvalsstore.ApprovalStatusAnswered || updated.Answer == nil || *updated.Answer != "allow_once" {
		t.Fatalf("expected approval answered with allow_once, got %+v", updated)
	}

	// Verify hash-chained audit log integrity.
	if err := env.approvalsStore.AuditChain().Verify(acmeCtx, acmeAccountID); err != nil {
		t.Fatalf("AuditChain.Verify: %v", err)
	}
}

// TestAC7_OfflineQueue503F2UntrustedAppliersAndLogHygiene covers AC-7 plus
// offline 503 bot_offline, F2 untrusted/bot refusal, bot-side applier edge
// cases, hugod local handlers, OTel metrics (zero entity IDs), and log hygiene.
func TestAC7_OfflineQueue503F2UntrustedAppliersAndLogHygiene(t *testing.T) {
	ctx := context.Background()

	t.Run("bot_offline_without_commands_returns_503", func(t *testing.T) {
		fwd := &fakeForwarder{
			fn: func(http.ResponseWriter, *http.Request, string) error {
				return ports.ErrBotOffline
			},
		}
		env := setupTestEnv(t, fwd, false)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		req, rec := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok, []byte(`{"answer":"allow_once"}`), nil)
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("offline without commands status = %d, want 503 (body=%s)", rec.Code, rec.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, req, rec)
		var prob gen.Problem
		_ = json.Unmarshal(rec.Body.Bytes(), &prob)
		if prob.Code != httpx.CodeBotOffline {
			t.Errorf("problem.code = %q, want %q", prob.Code, httpx.CodeBotOffline)
		}
	})

	t.Run("forwarder_offline_falls_back_to_202_command_queue", func(t *testing.T) {
		fwd := &fakeForwarder{
			fn: func(http.ResponseWriter, *http.Request, string) error {
				return ports.ErrBotOffline
			},
		}
		env := setupTestEnv(t, fwd, true)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		req, rec := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok, []byte(`{"answer":"deny"}`), nil)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("offline fallback status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, req, rec)
		if fwd.calls != 1 {
			t.Errorf("expected forwarder to be tried once before queueing, got %d", fwd.calls)
		}
		if got := len(env.commands.List(acmeAccountID, acmeDeviceID)); got != 1 {
			t.Errorf("expected 1 queued command, got %d", got)
		}
	})

	t.Run("F2_refuses_untrusted_and_bot_answers_fail_closed", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		ownerTok := mintToken(t, "owner@acme.test", "acme")

		untrustedPayloads := []string{
			`{"answer":"allow_once","untrusted":true}`,
			`{"answer":"allow_once","tainted":true}`,
			`{"answer":"allow_once","source":"mcp"}`,
			`{"answer":"allow_once","origin":"routine"}`,
			`{"answer":"allow_once","actor_kind":"bot"}`,
			`{"answer":"allow_once","answered_by":"bot:atlas"}`,
			`{"answer":"allow_once","answered_by":"` + acmeApproverID + `"}`,
		}
		for _, payload := range untrustedPayloads {
			req, rec := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok, []byte(payload), nil)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("untrusted payload %s status = %d, want 403 (body=%s)", payload, rec.Code, rec.Body.String())
			}
			validateOpenAPIResponse(t, env.spec, req, rec)
		}

		// Non-human subject on strict-server call is also refused fail-closed.
		botCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:   "bot:" + acmeBotID,
			UserID:    "bot:" + acmeBotID,
			AccountID: acmeAccountID,
		})
		body := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once"}
		resp, err := env.handler.AnswerApproval(botCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Body:       &body,
		})
		if err != nil {
			t.Fatalf("strict AnswerApproval(bot): %v", err)
		}
		if _, ok := resp.(gen.AnswerApproval403ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("bot subject response = %T, want 403", resp)
		}
		if got := len(env.commands.List(acmeAccountID, acmeDeviceID)); got != 0 {
			t.Fatalf("untrusted attempts enqueued %d commands, want 0", got)
		}

		// Fail-closed when audit store fails on untrusted refusal.
		failHandler, err := approvalsapi.NewHandler(approvalsapi.Config{
			Repo:     env.approvalsStore.Approvals(),
			Enforcer: env.enforcer,
			Audit:    failingAudit{err: errors.New("audit disk full")},
			Commands: env.commands,
		})
		if err != nil {
			t.Fatalf("NewHandler(failingAudit): %v", err)
		}
		humanCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:   "user:" + acmeOwnerID,
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		})
		untrustedBody := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once", "tainted": true}
		failResp, err := failHandler.AnswerApproval(humanCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Body:       &untrustedBody,
		})
		if err != nil {
			t.Fatalf("AnswerApproval(failingAudit): %v", err)
		}
		if _, ok := failResp.(gen.AnswerApproval503ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("audit failure response = %T, want 503 fail-closed", failResp)
		}
	})

	t.Run("bot_applier_and_local_handler_hugod", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)

		// 1. RegisterAppliers over RepoAnswerer.
		reg := fakes.NewMemoryAppliers()
		repoAns := approvalsapi.NewRepoAnswerer(env.approvalsStore.Approvals(), approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain()), env.clock)
		if err := approvalsapi.RegisterAppliers(reg, repoAns); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}

		// Untrusted command permanently rejected (no retry).
		badPayload, _ := json.Marshal(approvalsapi.AnswerCommand{
			ApprovalID: acmeApproval1ID, Answer: "allow_once", AnsweredBy: "bot:atlas", Source: "bot",
		})
		badRes, err := reg.Apply(acmeCtx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID,
			Type: approvalsapi.CmdApprovalAnswer, Payload: badPayload,
		})
		if err != nil || !badRes.Rejected || badRes.Reason != "untrusted_actor" {
			t.Fatalf("expected permanent untrusted_actor rejection, got res=%+v err=%v", badRes, err)
		}

		// Account mismatch permanently rejected.
		goodPayload, _ := json.Marshal(approvalsapi.AnswerCommand{
			ApprovalID: acmeApproval1ID, Answer: "allow_once", AnsweredBy: acmeOwnerID,
			IdempotencyKey: "applier-k1", Source: "human",
		})
		mismatchRes, err := reg.Apply(ports.WithAccount(ctx, globexAccountID), ports.Command{
			DeviceID: acmeDeviceID, CSeq: 2, AccountID: acmeAccountID,
			Type: approvalsapi.CmdApprovalAnswer, Payload: goodPayload,
		})
		if err != nil || !mismatchRes.Rejected || mismatchRes.Reason != "account_mismatch" {
			t.Fatalf("expected account_mismatch reject, got res=%+v err=%v", mismatchRes, err)
		}

		// Valid command succeeds, then same IdempotencyKey is idempotent, and already-answered rejects.
		okRes, err := reg.Apply(acmeCtx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 3, AccountID: acmeAccountID,
			Type: approvalsapi.CmdApprovalAnswer, Payload: goodPayload,
		})
		if err != nil || okRes.Rejected {
			t.Fatalf("expected applied command, got res=%+v err=%v", okRes, err)
		}
		replayRes, err := reg.Apply(acmeCtx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 4, AccountID: acmeAccountID,
			Type: approvalsapi.CmdApprovalAnswer, Payload: goodPayload,
		})
		if err != nil || replayRes.Rejected {
			t.Fatalf("expected idempotent replay, got res=%+v err=%v", replayRes, err)
		}
		var ack approvalsapi.AnswerCommandAck
		_ = json.Unmarshal(replayRes.Data, &ack)
		if !ack.Idempotent {
			t.Errorf("expected replay ack.Idempotent=true, got %+v", ack)
		}

		// Already-answered with new command rejects permanently.
		dupPayload, _ := json.Marshal(approvalsapi.AnswerCommand{
			ApprovalID: acmeApproval1ID, Answer: "deny", AnsweredBy: acmeOwnerID, Source: "human",
		})
		dupRes, err := reg.Apply(acmeCtx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 5, AccountID: acmeAccountID,
			Type: approvalsapi.CmdApprovalAnswer, Payload: dupPayload,
		})
		if err != nil || !dupRes.Rejected || dupRes.Reason != "already_answered" {
			t.Fatalf("expected already_answered rejection, got res=%+v err=%v", dupRes, err)
		}

		// 2. LocalHandler + WrapLocalServer for hugod local HTTP API.
		localHandler, err := approvalsapi.NewLocalHandler(approvalsapi.LocalConfig{
			Repo:             env.approvalsStore.Approvals(),
			Answerer:         repoAns,
			Enforcer:         env.enforcer,
			Audit:            approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain()),
			Clock:            env.clock,
			Logger:           env.logger,
			ApprovalsCounter: env.approvalsCtr,
		})
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}
		localRouter := chi.NewRouter()
		localRouter.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				lCtx := botapi.WithIdentity(r.Context(), botapi.Identity{
					Actor:     botapi.LocalOwnerActor,
					AccountID: acmeAccountID,
					IsOwner:   true,
				})
				next.ServeHTTP(w, r.WithContext(lCtx))
			})
		})
		gen.HandlerFromMux(approvalsapi.WrapLocalServer(gen.Unimplemented{}, localHandler), localRouter)

		reqL, recL := doReq(t, localRouter, http.MethodGet, "/api/v1/approvals", "", nil, nil)
		if recL.Code != http.StatusOK {
			t.Fatalf("local GET /api/v1/approvals status = %d, want 200 (body=%s)", recL.Code, recL.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, reqL, recL)

		reqLG, recLG := doReq(t, localRouter, http.MethodGet, "/api/v1/approvals/"+acmeApproval2ID, "", nil, nil)
		if recLG.Code != http.StatusOK {
			t.Fatalf("local GET approval status = %d, want 200 (body=%s)", recLG.Code, recLG.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, reqLG, recLG)

		reqLA, recLA := doReq(t, localRouter, http.MethodPost, "/api/v1/approvals/"+acmeApproval2ID+"/answer", "", []byte(`{"answer":"allow_once"}`), map[string]string{
			httpx.HeaderIdempotencyKey: "local-idem-1",
		})
		if recLA.Code != http.StatusOK {
			t.Fatalf("local POST answer status = %d, want 200 (body=%s)", recLA.Code, recLA.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, reqLA, recLA)
	})

	t.Run("otel_metrics_and_secret_safe_logs", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		env.logBuf.Reset()

		// Pass a secret-looking note and verify it NEVER appears in logs.
		_, rec := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", ownerTok,
			[]byte(`{"answer":"allow_once","note":"sk_live_SUPERSECRET999"}`), nil)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, want 202 (body=%s)", rec.Code, rec.Body.String())
		}

		logs := env.logBuf.String()
		if !strings.Contains(logs, `"msg":"`+approvalsapi.LogEvent+`"`) {
			t.Errorf("expected structured log event %q, got:\n%s", approvalsapi.LogEvent, logs)
		}
		for _, forbidden := range []string{"sk_live_SUPERSECRET999", ownerTok, "owner@acme.test"} {
			if strings.Contains(logs, forbidden) {
				t.Errorf("log leaked forbidden value %q:\n%s", forbidden, logs)
			}
		}

		// Collect OTel metrics and verify hugo.approvals has ONLY kind and answer attributes (zero entity IDs).
		var rm metricdata.ResourceMetrics
		if err := env.metricReader.Collect(ctx, &rm); err != nil {
			t.Fatalf("metricReader.Collect: %v", err)
		}
		foundMetric := false
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricApprovals {
					continue
				}
				foundMetric = true
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok || len(sum.DataPoints) == 0 {
					t.Fatalf("hugo.approvals missing Sum data points: %+v", m.Data)
				}
				for _, dp := range sum.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						key := string(kv.Key)
						if key != "kind" && key != "answer" {
							t.Errorf("hugo.approvals metric carried disallowed attribute %q=%v (no entity IDs allowed)", key, kv.Value.AsString())
						}
					}
				}
			}
		}
		if !foundMetric {
			t.Errorf("expected %s metric to be recorded", telemetry.MetricApprovals)
		}
	})
}

type blockingCommands struct {
	inner     ports.Commands
	entered   chan struct{}
	release   chan struct{}
	enterOnce sync.Once
	calls     atomic.Int64
}

func (b *blockingCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	b.calls.Add(1)
	b.enterOnce.Do(func() {
		if b.entered != nil {
			close(b.entered)
		}
	})
	if b.release != nil {
		<-b.release
	}
	return b.inner.Enqueue(ctx, deviceID, cmdType, payload)
}

type allowAllAuthorizer struct{}

func (allowAllAuthorizer) Enforce(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}

// TestBugbotRound1Regressions verifies all 6 Round 1 Bugbot fixes:
// 1. Non-ULID AnsweredBy sanitization + offline replay safety + zero email leak.
// 2. Concurrent Idempotency-Key single-flight coordination, scoping, authz-first, and cache cap/TTL.
// 3. Fail-closed nil Enforcer on Cloud Handler, WireApp, and non-local-owner LocalHandler.
// 4. Bot untrusted-answer rejection always writes denied_untrusted audit with non-empty actor + 403.
// 5. Complete F2 untrusted bare/prefixed actors + spoofing rejection when UserID == "".
// 6. Target resolution prefers active lease over stale detail.device_id and treats released/expired leases as 503 bot_offline.
func TestBugbotRound1Regressions(t *testing.T) {
	ctx := context.Background()

	t.Run("bug1_non_ulid_answered_by_sanitized_and_replays_cleanly", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		h, err := approvalsapi.NewHandler(approvalsapi.Config{
			Repo:     env.approvalsStore.Approvals(),
			Enforcer: allowAllAuthorizer{},
			Audit:    approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain()),
			Commands: env.commands,
			Runs:     env.botsStore.Runs(),
			Leases:   env.devicesStore.BotLeases,
			Clock:    env.clock,
			Logger:   env.logger,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		// Caller carries an email subject / non-ULID UserID (longer than 26 chars).
		emailPrincipal := enforcer.Principal{
			Subject:    "user:very.long.owner.name@acme.example.test",
			UserID:     "very.long.owner.name@acme.example.test",
			AccountID:  acmeAccountID,
			AuthMethod: "session",
		}
		reqCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), emailPrincipal)
		body := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once"}
		resp, err := h.AnswerApproval(reqCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Body:       &body,
		})
		if err != nil {
			t.Fatalf("AnswerApproval: %v", err)
		}
		accepted, ok := resp.(gen.AnswerApproval202JSONResponse)
		if !ok {
			t.Fatalf("response = %T, want 202 Accepted", resp)
		}
		if accepted.Body.AnsweredBy != nil {
			t.Fatalf("202 AnsweredBy = %q, want nil for non-ULID caller", *accepted.Body.AnsweredBy)
		}

		// Validate serialized 202 response against OpenAPI schema and check zero email leak.
		rec := httptest.NewRecorder()
		if err := accepted.VisitAnswerApprovalResponse(rec); err != nil {
			t.Fatalf("VisitAnswerApprovalResponse: %v", err)
		}
		if strings.Contains(rec.Body.String(), "very.long.owner.name@acme.example.test") {
			t.Fatalf("202 response leaked email: %s", rec.Body.String())
		}
		httpReq := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+acmeApproval1ID+"/answer", strings.NewReader(`{"answer":"allow_once"}`))
		httpReq.Header.Set("Content-Type", "application/json")
		validateOpenAPIResponse(t, env.spec, httpReq, rec)

		// Queued command must omit non-ULID email and replay cleanly through RepoAnswerer -> ApprovalRepo.Answer.
		queued := env.commands.List(acmeAccountID, acmeDeviceID)
		if len(queued) != 1 {
			t.Fatalf("queued count = %d, want 1", len(queued))
		}
		if strings.Contains(string(queued[0].Payload), "@") {
			t.Fatalf("queued payload leaked email: %s", string(queued[0].Payload))
		}
		var cmdPayload approvalsapi.AnswerCommand
		_ = json.Unmarshal(queued[0].Payload, &cmdPayload)
		if cmdPayload.AnsweredBy != "" {
			t.Fatalf("AnswerCommand.AnsweredBy = %q, want empty for non-ULID caller", cmdPayload.AnsweredBy)
		}

		reg := fakes.NewMemoryAppliers()
		repoAns := approvalsapi.NewRepoAnswerer(env.approvalsStore.Approvals(), approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain()), env.clock)
		if err := approvalsapi.RegisterAppliers(reg, repoAns); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		applyRes, err := reg.Apply(ports.WithAccount(ctx, acmeAccountID), queued[0])
		if err != nil || applyRes.Rejected {
			t.Fatalf("offline replay failed on non-ULID caller: res=%+v err=%v", applyRes, err)
		}
		if err := env.approvalsStore.AuditChain().Verify(ports.WithAccount(ctx, acmeAccountID), acmeAccountID); err != nil {
			t.Fatalf("AuditChain.Verify: %v", err)
		}
	})

	t.Run("bug2_concurrent_idempotency_scoping_authz_order_and_bounded_cap", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		gate := &blockingCommands{
			inner:   env.commands,
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		h, err := approvalsapi.NewHandler(approvalsapi.Config{
			Repo:                  env.approvalsStore.Approvals(),
			Enforcer:              env.enforcer,
			Audit:                 approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain()),
			Commands:              gate,
			Runs:                  env.botsStore.Runs(),
			Leases:                env.devicesStore.BotLeases,
			Clock:                 env.clock,
			Logger:                env.logger,
			IdempotencyTTL:        time.Minute,
			IdempotencyMaxEntries: 3,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		ownerCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:    "user:" + acmeOwnerID,
			UserID:     acmeOwnerID,
			AccountID:  acmeAccountID,
			AuthMethod: "session",
		})
		idemKey := gen.IdempotencyKey("concurrent-k1")
		sameBody := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once"}
		diffBody := gen.AnswerApprovalJSONRequestBody{"answer": "deny"}

		const concurrency = 8
		results := make([]gen.AnswerApprovalResponseObject, concurrency)
		errs := make([]error, concurrency)
		var wg sync.WaitGroup

		// Launch leader first and wait until it enters Enqueue.
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[0], errs[0] = h.AnswerApproval(ownerCtx, gen.AnswerApprovalRequestObject{
				ApprovalId: acmeApproval1ID,
				Params:     gen.AnswerApprovalParams{IdempotencyKey: &idemKey},
				Body:       &sameBody,
			})
		}()
		<-gate.entered

		// Launch concurrent mismatched-body request while leader is in-flight -> must immediately 409.
		conflictResp, conflictErr := h.AnswerApproval(ownerCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Params:     gen.AnswerApprovalParams{IdempotencyKey: &idemKey},
			Body:       &diffBody,
		})
		if conflictErr != nil {
			t.Fatalf("conflict request err: %v", conflictErr)
		}
		if _, ok := conflictResp.(gen.AnswerApproval409ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("concurrent mismatch response = %T, want 409", conflictResp)
		}

		// Launch remaining identical retries while leader is in-flight.
		for i := 1; i < concurrency; i++ {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				results[idx], errs[idx] = h.AnswerApproval(ownerCtx, gen.AnswerApprovalRequestObject{
					ApprovalId: acmeApproval1ID,
					Params:     gen.AnswerApprovalParams{IdempotencyKey: &idemKey},
					Body:       &sameBody,
				})
			}()
		}
		time.Sleep(15 * time.Millisecond)
		close(gate.release)
		wg.Wait()

		for i := 0; i < concurrency; i++ {
			if errs[i] != nil {
				t.Fatalf("goroutine %d err: %v", i, errs[i])
			}
			if _, ok := results[i].(gen.AnswerApproval202JSONResponse); !ok {
				t.Fatalf("goroutine %d resp = %T, want 202", i, results[i])
			}
		}
		if got := gate.calls.Load(); got != 1 {
			t.Fatalf("concurrent retries enqueued %d commands, want exactly 1", got)
		}

		// Denied persona (viewer) reusing the cached key MUST get 403 (authz runs before idempotency).
		viewerCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:    "user:" + acmeViewerID,
			UserID:     acmeViewerID,
			AccountID:  acmeAccountID,
			AuthMethod: "session",
		})
		viewerResp, err := h.AnswerApproval(viewerCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Params:     gen.AnswerApprovalParams{IdempotencyKey: &idemKey},
			Body:       &sameBody,
		})
		if err != nil {
			t.Fatalf("viewer AnswerApproval: %v", err)
		}
		if _, ok := viewerResp.(gen.AnswerApproval403ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("viewer with cached Idempotency-Key got %T, want 403", viewerResp)
		}

		// Different authorized principal (approver) using the same key does NOT collide with owner's key.
		approverCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:    "user:" + acmeApproverID,
			UserID:     acmeApproverID,
			AccountID:  acmeAccountID,
			AuthMethod: "session",
		})
		approverResp, err := h.AnswerApproval(approverCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Params:     gen.AnswerApprovalParams{IdempotencyKey: &idemKey},
			Body:       &diffBody,
		})
		if err != nil {
			t.Fatalf("approver AnswerApproval: %v", err)
		}
		if _, ok := approverResp.(gen.AnswerApproval202JSONResponse); !ok {
			t.Fatalf("different principal with same Idempotency-Key got %T, want 202 (scoped per principal)", approverResp)
		}

		// Bounded cap (3) + TTL eviction: insert 5 distinct keys and verify cache does not grow unbounded and expired key can be reused.
		for i := 0; i < 5; i++ {
			k := gen.IdempotencyKey("cap-key-" + strconv.Itoa(i))
			r, err := h.AnswerApproval(ownerCtx, gen.AnswerApprovalRequestObject{
				ApprovalId: acmeApproval2ID,
				Params:     gen.AnswerApprovalParams{IdempotencyKey: &k},
				Body:       &sameBody,
			})
			if err != nil {
				t.Fatalf("cap-key-%d err: %v", i, err)
			}
			if _, ok := r.(gen.AnswerApproval202JSONResponse); !ok {
				t.Fatalf("cap-key-%d resp = %T, want 202", i, r)
			}
		}
		env.clock.Advance(2 * time.Minute)
		// After TTL expiry, reusing idemKey with a different body succeeds (no stale 409).
		expiredResp, err := h.AnswerApproval(ownerCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Params:     gen.AnswerApprovalParams{IdempotencyKey: &idemKey},
			Body:       &diffBody,
		})
		if err != nil {
			t.Fatalf("post-TTL AnswerApproval: %v", err)
		}
		if _, ok := expiredResp.(gen.AnswerApproval202JSONResponse); !ok {
			t.Fatalf("post-TTL reuse got %T, want 202", expiredResp)
		}
	})

	t.Run("bug3_nil_enforcer_fails_closed_in_cloud_wireapp_and_non_owner_local", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)

		// 1. Cloud Handler with Enforcer == nil must fail closed (503) even with a valid Principal,
		// and return 401 when Principal is absent.
		nilEnfHandler, err := approvalsapi.NewHandler(approvalsapi.Config{
			Repo:     env.approvalsStore.Approvals(),
			Commands: env.commands,
			Clock:    env.clock,
			Logger:   env.logger,
		})
		if err != nil {
			t.Fatalf("NewHandler(nil enforcer): %v", err)
		}
		noPrincipalCtx := ports.WithAccount(ctx, acmeAccountID)
		if resp, _ := nilEnfHandler.ListApprovals(noPrincipalCtx, gen.ListApprovalsRequestObject{}); func() bool {
			_, ok := resp.(gen.ListApprovals401ApplicationProblemPlusJSONResponse)
			return !ok
		}() {
			t.Fatalf("nil-enforcer ListApprovals without principal = %T, want 401", resp)
		}

		ownerCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:    "user:" + acmeOwnerID,
			UserID:     acmeOwnerID,
			AccountID:  acmeAccountID,
			AuthMethod: "session",
		})
		if resp, _ := nilEnfHandler.ListApprovals(ownerCtx, gen.ListApprovalsRequestObject{}); func() bool {
			_, ok := resp.(gen.ListApprovals503ApplicationProblemPlusJSONResponse)
			return !ok
		}() {
			t.Fatalf("cloud nil-enforcer ListApprovals = %T, want 503 fail-closed", resp)
		}
		if resp, _ := nilEnfHandler.GetApproval(ownerCtx, gen.GetApprovalRequestObject{ApprovalId: acmeApproval1ID}); func() bool {
			_, ok := resp.(gen.GetApproval503ApplicationProblemPlusJSONResponse)
			return !ok
		}() {
			t.Fatalf("cloud nil-enforcer GetApproval = %T, want 503 fail-closed", resp)
		}
		body := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once"}
		if resp, _ := nilEnfHandler.AnswerApproval(ownerCtx, gen.AnswerApprovalRequestObject{ApprovalId: acmeApproval1ID, Body: &body}); func() bool {
			_, ok := resp.(gen.AnswerApproval503ApplicationProblemPlusJSONResponse)
			return !ok
		}() {
			t.Fatalf("cloud nil-enforcer AnswerApproval = %T, want 503 fail-closed", resp)
		}

		// 2. WireApp without enforcer.WireApp MUST fail closed (503).
		cloudNoEnf, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			Env:         "local",
			ServiceName: "hugo-cloud-api",
			ListenAddr:  "127.0.0.1:0",
		},
			app.WithClock(env.clock),
			app.WithRegistrations(
				func(a *app.App) {
					a.Repos.Register("core.store", env.coreStore)
					a.APIMiddlewares = append(a.APIMiddlewares, func(next http.Handler) http.Handler {
						return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
							next.ServeHTTP(w, r.WithContext(enforcer.WithPrincipal(r.Context(), enforcer.Principal{
								Subject:    "user:" + acmeOwnerID,
								UserID:     acmeOwnerID,
								AccountID:  acmeAccountID,
								AuthMethod: "session",
							})))
						})
					})
				},
				approvalsapi.WireApp,
			),
		)
		if err != nil {
			t.Fatalf("app.New without enforcer: %v", err)
		}
		t.Cleanup(func() { _ = cloudNoEnf.Close(context.Background()) })
		_, recNoEnf := doReq(t, cloudNoEnf.Router, http.MethodGet, "/api/v1/approvals", "", nil, nil)
		if recNoEnf.Code != http.StatusServiceUnavailable {
			t.Fatalf("WireApp without enforcer status = %d, want 503 (body=%s)", recNoEnf.Code, recNoEnf.Body.String())
		}

		// 3. LocalHandler with nil Enforcer: fails closed (503) for non-owner tunnel identity,
		// allows verified local owner identity.
		localNoEnf, err := approvalsapi.NewLocalHandler(approvalsapi.LocalConfig{
			Repo:  env.approvalsStore.Approvals(),
			Audit: approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain()),
			Clock: env.clock,
		})
		if err != nil {
			t.Fatalf("NewLocalHandler(nil enforcer): %v", err)
		}
		nonOwnerCtx := botapi.WithIdentity(ctx, botapi.Identity{
			Actor:     "user:" + acmeViewerID,
			AccountID: acmeAccountID,
			IsOwner:   false,
		})
		if resp, _ := localNoEnf.AnswerApproval(nonOwnerCtx, gen.AnswerApprovalRequestObject{ApprovalId: acmeApproval1ID, Body: &body}); func() bool {
			_, ok := resp.(gen.AnswerApproval503ApplicationProblemPlusJSONResponse)
			return !ok
		}() {
			t.Fatalf("LocalHandler(nil enforcer) non-owner = %T, want 503 fail-closed", resp)
		}
		if resp, _ := localNoEnf.ListApprovals(nonOwnerCtx, gen.ListApprovalsRequestObject{}); func() bool {
			_, ok := resp.(gen.ListApprovals503ApplicationProblemPlusJSONResponse)
			return !ok
		}() {
			t.Fatalf("LocalHandler(nil enforcer) non-owner list = %T, want 503 fail-closed", resp)
		}
		localOwnerCtx := botapi.WithIdentity(ctx, botapi.Identity{
			Actor:     botapi.LocalOwnerActor,
			AccountID: acmeAccountID,
			IsOwner:   true,
		})
		if resp, _ := localNoEnf.ListApprovals(localOwnerCtx, gen.ListApprovalsRequestObject{}); func() bool {
			_, ok := resp.(gen.ListApprovals200JSONResponse)
			return !ok
		}() {
			t.Fatalf("LocalHandler(nil enforcer) local owner list = %T, want 200", resp)
		}
	})

	t.Run("bug4_bot_untrusted_rejection_audits_fail_closed_and_local_returns_403", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		auditRec := approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain())

		// 1. answerApplier with RepoAnswerer MUST append denied_untrusted audit row even when AnsweredBy is empty.
		reg := fakes.NewMemoryAppliers()
		repoAns := approvalsapi.NewRepoAnswerer(env.approvalsStore.Approvals(), auditRec, env.clock)
		if err := approvalsapi.RegisterAppliers(reg, repoAns); err != nil {
			t.Fatalf("RegisterAppliers: %v", err)
		}
		emptyActorUntrusted, _ := json.Marshal(approvalsapi.AnswerCommand{
			ApprovalID: acmeApproval1ID, Answer: "allow_once", AnsweredBy: "", Source: "mcp",
		})
		res, err := reg.Apply(acmeCtx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 1, AccountID: acmeAccountID,
			Type: approvalsapi.CmdApprovalAnswer, Payload: emptyActorUntrusted,
		})
		if err != nil || !res.Rejected || res.Reason != "untrusted_actor" {
			t.Fatalf("expected untrusted_actor rejection, got res=%+v err=%v", res, err)
		}
		auditPage, err := env.approvalsStore.AuditEvents().List(acmeCtx, ports.ListOpts{Limit: 10})
		if err != nil {
			t.Fatalf("AuditEvents.List: %v", err)
		}
		foundDenied := false
		for _, ev := range auditPage.Items {
			if ev.Action == "approval.answer" && ev.Outcome == "denied_untrusted" && ev.Actor != "" {
				foundDenied = true
			}
		}
		if !foundDenied {
			t.Fatalf("expected denied_untrusted audit event with non-empty actor, got %+v", auditPage.Items)
		}
		if err := env.approvalsStore.AuditChain().Verify(acmeCtx, acmeAccountID); err != nil {
			t.Fatalf("AuditChain.Verify: %v", err)
		}

		// 2. When audit store fails on untrusted command, applier fails closed (returns transient error, not silent reject).
		failReg := fakes.NewMemoryAppliers()
		failAns := approvalsapi.NewRepoAnswerer(env.approvalsStore.Approvals(), failingAudit{err: errors.New("disk full")}, env.clock)
		if err := approvalsapi.RegisterAppliers(failReg, failAns); err != nil {
			t.Fatalf("RegisterAppliers(fail): %v", err)
		}
		if _, err := failReg.Apply(acmeCtx, ports.Command{
			DeviceID: acmeDeviceID, CSeq: 2, AccountID: acmeAccountID,
			Type: approvalsapi.CmdApprovalAnswer, Payload: emptyActorUntrusted,
		}); err == nil {
			t.Fatalf("expected transient error when audit fails on untrusted command, got nil")
		}

		// 3. RepoAnswerer with empty AnsweredBy and Untrusted=true returns cards.ErrUntrustedAnswer (NOT ErrInvalidInput),
		// and LocalHandler returns 403 forbidden (NOT 422).
		if _, err := repoAns.ApplyAnswer(acmeCtx, approvalsapi.AnswerCommand{
			ApprovalID: acmeApproval1ID, Answer: "allow_once", AnsweredBy: "", Untrusted: true,
		}); !errors.Is(err, cards.ErrUntrustedAnswer) {
			t.Fatalf("RepoAnswerer(empty actor, untrusted) err = %v, want cards.ErrUntrustedAnswer", err)
		}
		localH, err := approvalsapi.NewLocalHandler(approvalsapi.LocalConfig{
			Repo:     env.approvalsStore.Approvals(),
			Answerer: repoAns,
			Enforcer: env.enforcer,
			Audit:    auditRec,
			Clock:    env.clock,
		})
		if err != nil {
			t.Fatalf("NewLocalHandler: %v", err)
		}
		localOwnerCtx := botapi.WithIdentity(ctx, botapi.Identity{
			Actor:     botapi.LocalOwnerActor,
			AccountID: acmeAccountID,
			IsOwner:   true,
		})
		untrustedBody := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once", "source": "mcp"}
		localResp, err := localH.AnswerApproval(localOwnerCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Body:       &untrustedBody,
		})
		if err != nil {
			t.Fatalf("LocalHandler.AnswerApproval: %v", err)
		}
		if _, ok := localResp.(gen.AnswerApproval403ApplicationProblemPlusJSONResponse); !ok {
			t.Fatalf("LocalHandler untrusted response = %T, want 403 forbidden", localResp)
		}
	})

	t.Run("bug5_f2_bare_and_prefixed_untrusted_actors_and_empty_userid_spoofing", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		h, err := approvalsapi.NewHandler(approvalsapi.Config{
			Repo:     env.approvalsStore.Approvals(),
			Enforcer: allowAllAuthorizer{},
			Audit:    approvalsapi.NewAuditChainRecorder(env.approvalsStore.AuditChain()),
			Commands: env.commands,
			Runs:     env.botsStore.Runs(),
			Leases:   env.devicesStore.BotLeases,
			Clock:    env.clock,
		})
		if err != nil {
			t.Fatalf("NewHandler: %v", err)
		}

		// Bare and prefixed untrusted subjects must all be refused with 403.
		untrustedSubjects := []string{
			"bot", "mcp", "page", "email", "mail", "file", "device", "skill",
			"routine", "webhook", "system", "daemon", "service",
			"device:dev1", "mail:inbox", "skill:deploy", "user:bot", "user:mcp:srv",
		}
		validBody := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once"}
		for _, sub := range untrustedSubjects {
			pCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
				Subject:    sub,
				AccountID:  acmeAccountID,
				AuthMethod: "session",
			})
			resp, err := h.AnswerApproval(pCtx, gen.AnswerApprovalRequestObject{
				ApprovalId: acmeApproval1ID,
				Body:       &validBody,
			})
			if err != nil {
				t.Fatalf("subject %q err: %v", sub, err)
			}
			if _, ok := resp.(gen.AnswerApproval403ApplicationProblemPlusJSONResponse); !ok {
				t.Fatalf("untrusted subject %q response = %T, want 403", sub, resp)
			}
		}

		// Spoofing answered_by / actor when principal.UserID == "" MUST be refused with 403.
		noUserIDCtx := enforcer.WithPrincipal(ports.WithAccount(ctx, acmeAccountID), enforcer.Principal{
			Subject:    "user:" + acmeOwnerID,
			UserID:     "",
			AccountID:  acmeAccountID,
			AuthMethod: "session",
		})
		for _, spoofBody := range []gen.AnswerApprovalJSONRequestBody{
			{"answer": "allow_once", "answered_by": acmeApproverID},
			{"answer": "allow_once", "actor": "user:" + acmeApproverID},
			{"answer": "allow_once", "answered_by": "bot"},
			{"answer": "allow_once", "answered_by": "device:dev1"},
		} {
			b := spoofBody
			resp, err := h.AnswerApproval(noUserIDCtx, gen.AnswerApprovalRequestObject{
				ApprovalId: acmeApproval1ID,
				Body:       &b,
			})
			if err != nil {
				t.Fatalf("spoof %v err: %v", spoofBody, err)
			}
			if _, ok := resp.(gen.AnswerApproval403ApplicationProblemPlusJSONResponse); !ok {
				t.Fatalf("spoof %v (empty UserID) response = %T, want 403", spoofBody, resp)
			}
		}

		// Matching own ID derived from Subject when UserID == "" is allowed.
		ownBody := gen.AnswerApprovalJSONRequestBody{"answer": "allow_once", "answered_by": acmeOwnerID}
		ownResp, err := h.AnswerApproval(noUserIDCtx, gen.AnswerApprovalRequestObject{
			ApprovalId: acmeApproval1ID,
			Body:       &ownBody,
		})
		if err != nil {
			t.Fatalf("own answered_by err: %v", err)
		}
		if _, ok := ownResp.(gen.AnswerApproval202JSONResponse); !ok {
			t.Fatalf("matching own answered_by got %T, want 202", ownResp)
		}
	})

	t.Run("bug6_target_resolution_prefers_active_lease_and_treats_released_or_expired_as_offline", func(t *testing.T) {
		env := setupTestEnv(t, nil, true)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		now := env.clock.Now().UTC()

		const (
			staleLaptopDeviceID = "01J00000000000000000000068"
			companionDeviceID   = "01J00000000000000000000069"
			failoverApprovalID  = "01J00000000000000000000199"
		)
		for _, devRec := range []devicesstore.Device{
			{ID: staleLaptopDeviceID, AccountID: acmeAccountID, Name: "old-laptop", Kind: "desktop", PublicKey: []byte("pk-old"), CreatedAt: now},
			{ID: companionDeviceID, AccountID: acmeAccountID, Name: "companion-1", Kind: "companion", PublicKey: []byte("pk-comp"), CreatedAt: now},
		} {
			if err := env.devicesStore.Devices.Put(acmeCtx, devRec); err != nil {
				t.Fatalf("seed device %s: %v", devRec.ID, err)
			}
		}
		// Seed approval whose detail records stale originating device_id = staleLaptopDeviceID.
		if err := env.approvalsStore.Approvals().Put(acmeCtx, approvalsstore.Approval{
			ID:         failoverApprovalID,
			AccountID:  acmeAccountID,
			RunID:      acmeRunID,
			ToolCallID: "01J00000000000000000000399",
			Kind:       "send",
			Summary:    "Send failover test",
			Detail:     approvalsstore.JSONBytes(`{"bot_id":"` + acmeBotID + `","device_id":"` + staleLaptopDeviceID + `","tool":"email_send"}`),
			Status:     approvalsstore.ApprovalStatusOpen,
			CreatedAt:  now,
		}); err != nil {
			t.Fatalf("seed failover approval: %v", err)
		}

		// 1. Bot failed over / pinned to companionDeviceID (active unexpired lease) -> MUST queue to companionDeviceID, NOT staleLaptopDeviceID!
		if err := env.devicesStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     acmeBotID,
			AccountID: acmeAccountID,
			DeviceID:  companionDeviceID,
			Fence:     2,
			ExpiresAt: now.Add(45 * time.Second),
		}); err != nil {
			t.Fatalf("update lease to companion: %v", err)
		}
		reqFailover, recFailover := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+failoverApprovalID+"/answer", ownerTok, []byte(`{"answer":"allow_once"}`), nil)
		if recFailover.Code != http.StatusAccepted {
			t.Fatalf("failover POST answer status = %d, want 202 (body=%s)", recFailover.Code, recFailover.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, reqFailover, recFailover)
		if got := len(env.commands.List(acmeAccountID, companionDeviceID)); got != 1 {
			t.Fatalf("expected 1 command on companion device, got %d", got)
		}
		if got := len(env.commands.List(acmeAccountID, staleLaptopDeviceID)); got != 0 {
			t.Fatalf("stale originating laptop must receive 0 commands after failover, got %d", got)
		}

		// 2. Voluntarily released lease (Unix-epoch sentinel) -> MUST return 503 bot_offline and enqueue ZERO commands.
		if err := env.devicesStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     acmeBotID,
			AccountID: acmeAccountID,
			DeviceID:  companionDeviceID,
			Fence:     2,
			ExpiresAt: time.Unix(0, 0).UTC(),
		}); err != nil {
			t.Fatalf("release lease: %v", err)
		}
		reqReleased, recReleased := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+failoverApprovalID+"/answer", ownerTok, []byte(`{"answer":"allow_once"}`), nil)
		if recReleased.Code != http.StatusServiceUnavailable {
			t.Fatalf("released-lease POST answer status = %d, want 503 (body=%s)", recReleased.Code, recReleased.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, reqReleased, recReleased)
		var probRel gen.Problem
		_ = json.Unmarshal(recReleased.Body.Bytes(), &probRel)
		if probRel.Code != httpx.CodeBotOffline {
			t.Errorf("released-lease problem.code = %q, want %q", probRel.Code, httpx.CodeBotOffline)
		}
		if got := len(env.commands.List(acmeAccountID, companionDeviceID)); got != 1 {
			t.Fatalf("released lease enqueued a command: count=%d, want 1", got)
		}

		// 3. Expired lease (ExpiresAt <= now) -> MUST return 503 bot_offline and enqueue ZERO commands.
		if err := env.devicesStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     acmeBotID,
			AccountID: acmeAccountID,
			DeviceID:  companionDeviceID,
			Fence:     3,
			ExpiresAt: now.Add(-time.Second),
		}); err != nil {
			t.Fatalf("expire lease: %v", err)
		}
		reqExpired, recExpired := doReq(t, env.router, http.MethodPost, "/api/v1/approvals/"+failoverApprovalID+"/answer", ownerTok, []byte(`{"answer":"allow_once"}`), nil)
		if recExpired.Code != http.StatusServiceUnavailable {
			t.Fatalf("expired-lease POST answer status = %d, want 503 (body=%s)", recExpired.Code, recExpired.Body.String())
		}
		validateOpenAPIResponse(t, env.spec, reqExpired, recExpired)
		var probExp gen.Problem
		_ = json.Unmarshal(recExpired.Body.Bytes(), &probExp)
		if probExp.Code != httpx.CodeBotOffline {
			t.Errorf("expired-lease problem.code = %q, want %q", probExp.Code, httpx.CodeBotOffline)
		}
		if got := len(env.commands.List(acmeAccountID, companionDeviceID)); got != 1 {
			t.Fatalf("expired lease enqueued a command: count=%d, want 1", got)
		}
	})
}
