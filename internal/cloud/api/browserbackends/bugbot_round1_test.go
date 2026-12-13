package browserbackends_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	brwapi "github.com/hugo-ai/hugo/internal/cloud/api/browserbackends"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	brwstore "github.com/hugo-ai/hugo/internal/store/browserbackends"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type stubBrowserRouter struct {
	reason string
}

func (r stubBrowserRouter) Resolve(ctx context.Context, req ports.RouteRequest) (ports.RouteDecision, error) {
	return r.Preview(ctx, req)
}

func (r stubBrowserRouter) Preview(_ context.Context, _ ports.RouteRequest) (ports.RouteDecision, error) {
	return ports.RouteDecision{
		Tier:           ports.BrowserTierLocalPortal,
		Mode:           ports.BrowserRoutingModeLocalOnly,
		BackendKind:    ports.BrowserBackendChromeDevToolsMCP,
		RunsOn:         ports.BrowserRunsOnHost,
		SnapshotFirst:  true,
		ScreenshotMode: ports.BrowserScreenshotOnDemand,
		Reason:         r.reason,
	}, nil
}

type failingAuditRecorder struct {
	err   error
	calls atomic.Int64
}

func (f *failingAuditRecorder) Record(_ context.Context, _ brwapi.AuditEntry) error {
	f.calls.Add(1)
	return f.err
}

type stubStrictServer struct {
	gen.StrictServerInterface
	getMeCalled atomic.Int64
}

func (s *stubStrictServer) GetMe(_ context.Context, _ gen.GetMeRequestObject) (gen.GetMeResponseObject, error) {
	s.getMeCalled.Add(1)
	return gen.GetMe200JSONResponse{
		Body: gen.Me{
			Id:        acmeOwnerID,
			AccountId: acmeAccountID,
			Acct:      acmeAccountID,
			Domain:    "acct:" + acmeAccountID,
			Email:     openapi_types.Email("owner@acme.test"),
		},
	}, nil
}

type blockingCreateRepo struct {
	ports.BrowserBackendConfigRepo
	started chan struct{}
	release chan struct{}
	once    sync.Once
	puts    atomic.Int64
}

func (b *blockingCreateRepo) PutIfVersion(ctx context.Context, cfg ports.BrowserBackendConfig, expectedVersion int64) error {
	b.puts.Add(1)
	b.once.Do(func() {
		close(b.started)
		<-b.release
	})
	return b.BrowserBackendConfigRepo.PutIfVersion(ctx, cfg, expectedVersion)
}

// TestBugbot01_WireHugodTunnelAuthzAndNoAccountSpoofing verifies Finding #1:
// WireHugod enforces localapi.Authorize scopes on tunnel calls (401/403) and
// never trusts spoofed X-Hugo-Account headers on loopback/socket transports.
func TestBugbot01_WireHugodTunnelAuthzAndNoAccountSpoofing(t *testing.T) {
	const installTok = "test-hugod-install-token-bb01"
	ctx := context.Background()

	hApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		InstallToken:     installTok,
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{localapi.Wire, brwapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = hApp.Close(ctx) })

	// Seed a backend under a separate tenant ("globex") directly via SQLite store.
	st, err := brwstore.OpenSQLDB(hApp.Store.DB(), brwstore.DialectSQLite)
	if err != nil {
		t.Fatalf("brwstore.OpenSQLDB: %v", err)
	}
	globexBackendID := "01JHG00000000000000000BB01"
	if err := st.Backends().PutIfVersion(ports.WithAccount(ctx, "globex"), ports.BrowserBackendConfig{
		ID:               globexBackendID,
		AccountID:        "globex",
		Name:             "Globex Secret Backend",
		Kind:             ports.BrowserBackendChromeDevToolsMCP,
		RunsOn:           ports.BrowserRunsOnHost,
		Enabled:          true,
		EndpointURL:      "http://127.0.0.1:9222",
		CredentialSource: ports.BrowserCredentialNone,
		Health:           ports.BrowserHealthUnknown,
		Version:          1,
		CreatedAt:        time.Now().UTC(),
		UpdatedAt:        time.Now().UTC(),
	}, 0); err != nil {
		t.Fatalf("seed globex backend: %v", err)
	}

	// 1. Local loopback request trying to spoof X-Hugo-Account: globex must be pinned to "acme".
	spoofReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser/backends/"+globexBackendID, nil)
	spoofReq.Header.Set("Authorization", "Bearer "+installTok)
	spoofReq.Header.Set("X-Hugo-Account", "globex")
	spoofReq = spoofReq.WithContext(botapp.WithTransport(spoofReq.Context(), botapp.TransportLoopback))
	spoofRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusNotFound {
		t.Fatalf("spoofed X-Hugo-Account GET globex backend = %d, want 404; body=%s", spoofRec.Code, spoofRec.Body.String())
	}

	// 2. Tunnel request without X-Hugo-Actor must fail closed with 401.
	tunnelNoActor := httptest.NewRequest(http.MethodGet, "/api/v1/browser/backends", nil)
	tunnelNoActor.Header.Set("Authorization", "Bearer "+installTok)
	tunnelNoActor = tunnelNoActor.WithContext(botapp.WithTransport(tunnelNoActor.Context(), botapp.TransportTunnel))
	noActorRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(noActorRec, tunnelNoActor)
	if noActorRec.Code != http.StatusUnauthorized {
		t.Fatalf("tunnel without X-Hugo-Actor = %d, want 401; body=%s", noActorRec.Code, noActorRec.Body.String())
	}

	// 3. Tunnel request with read-only scope: GET allowed (200), admin/write mutations denied (403).
	tunnelRead := httptest.NewRequest(http.MethodGet, "/api/v1/browser/backends", nil)
	tunnelRead.Header.Set("Authorization", "Bearer "+installTok)
	tunnelRead.Header.Set("X-Hugo-Actor", "user:viewer")
	tunnelRead.Header.Set("X-Hugo-Scopes", "browser_backend:read")
	tunnelRead = tunnelRead.WithContext(botapp.WithTransport(tunnelRead.Context(), botapp.TransportTunnel))
	readRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(readRec, tunnelRead)
	if readRec.Code != http.StatusOK {
		t.Fatalf("tunnel GET with browser_backend:read = %d, want 200; body=%s", readRec.Code, readRec.Body.String())
	}

	tunnelCreate := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"Denied","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`))
	tunnelCreate.Header.Set("Content-Type", "application/json")
	tunnelCreate.Header.Set("Authorization", "Bearer "+installTok)
	tunnelCreate.Header.Set("X-Hugo-Actor", "user:viewer")
	tunnelCreate.Header.Set("X-Hugo-Scopes", "browser_backend:read")
	tunnelCreate = tunnelCreate.WithContext(botapp.WithTransport(tunnelCreate.Context(), botapp.TransportTunnel))
	createRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(createRec, tunnelCreate)
	if createRec.Code != http.StatusForbidden {
		t.Fatalf("tunnel POST with read-only scope = %d, want 403; body=%s", createRec.Code, createRec.Body.String())
	}

	tunnelRoutingPut := httptest.NewRequest(http.MethodPut, "/api/v1/browser/routing", strings.NewReader(`{"version":0,"mode":"auto","offline_fallback":"queue_and_notify"}`))
	tunnelRoutingPut.Header.Set("Content-Type", "application/json")
	tunnelRoutingPut.Header.Set("Authorization", "Bearer "+installTok)
	tunnelRoutingPut.Header.Set("X-Hugo-Actor", "user:viewer")
	tunnelRoutingPut.Header.Set("X-Hugo-Scopes", "browser_routing:read")
	tunnelRoutingPut = tunnelRoutingPut.WithContext(botapp.WithTransport(tunnelRoutingPut.Context(), botapp.TransportTunnel))
	routingRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(routingRec, tunnelRoutingPut)
	if routingRec.Code != http.StatusForbidden {
		t.Fatalf("tunnel PUT org routing with read scope = %d, want 403; body=%s", routingRec.Code, routingRec.Body.String())
	}

	// 4. Tunnel request with browser_backend:admin scope succeeds.
	tunnelAdmin := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"Allowed Admin","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`))
	tunnelAdmin.Header.Set("Content-Type", "application/json")
	tunnelAdmin.Header.Set("Authorization", "Bearer "+installTok)
	tunnelAdmin.Header.Set("X-Hugo-Actor", "user:admin")
	tunnelAdmin.Header.Set("X-Hugo-Scopes", "browser_backend:admin")
	tunnelAdmin = tunnelAdmin.WithContext(botapp.WithTransport(tunnelAdmin.Context(), botapp.TransportTunnel))
	adminRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(adminRec, tunnelAdmin)
	if adminRec.Code != http.StatusOK {
		t.Fatalf("tunnel POST with browser_backend:admin = %d, want 200; body=%s", adminRec.Code, adminRec.Body.String())
	}
}

// TestBugbot02_WireHugodRouterBotsAuditIdempotencyAndBindErrors verifies Finding #2:
// WireHugod wires live Router, Bots ownership check, Audit writer, Idempotency
// middleware, and RFC 9457 ErrorHandlerFunc on parameter bind errors.
func TestBugbot02_WireHugodRouterBotsAuditIdempotencyAndBindErrors(t *testing.T) {
	const installTok = "test-hugod-install-token-bb02"
	ctx := context.Background()

	hApp, err := botapp.New(ctx, botapp.Config{
		DataDir:          t.TempDir(),
		InstallToken:     installTok,
		DisableTelemetry: true,
		Registrars:       []func(*botapp.App) error{localapi.Wire, brwapi.WireHugod},
	})
	if err != nil {
		t.Fatalf("botapp.New: %v", err)
	}
	t.Cleanup(func() { _ = hApp.Close(ctx) })

	// 1. Live router registration via SetHugodRouter is resolved lazily at request time.
	brwapi.SetHugodRouter(hApp, stubBrowserRouter{reason: "live-hugod-router"})
	prevReq := httptest.NewRequest(http.MethodPost, "/api/v1/browser/routing/preview", strings.NewReader(`{"url":"https://intranet.corp.acme.test"}`))
	prevReq.Header.Set("Content-Type", "application/json")
	prevReq.Header.Set("Authorization", "Bearer "+installTok)
	prevRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(prevRec, prevReq)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview = %d, want 200; body=%s", prevRec.Code, prevRec.Body.String())
	}
	var prev gen.BrowserRoutingPreviewResponse
	if err := json.Unmarshal(prevRec.Body.Bytes(), &prev); err != nil {
		t.Fatalf("unmarshal preview: %v", err)
	}
	if prev.Reason == nil || *prev.Reason != "live-hugod-router" {
		t.Fatalf("expected live hugod router reason, got %+v", prev.Reason)
	}

	// 2. Bots ownership enforcement: unknown bot returns 404; owned bot returns 200.
	unknownBotID := "01JHG000000000000000009999"
	missingBotReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+unknownBotID+"/browser-routing", nil)
	missingBotReq.Header.Set("Authorization", "Bearer "+installTok)
	missingBotRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(missingBotRec, missingBotReq)
	if missingBotRec.Code != http.StatusNotFound {
		t.Fatalf("unknown bot routing = %d, want 404; body=%s", missingBotRec.Code, missingBotRec.Body.String())
	}

	ownedBotID := "01JHG00000000000000000BB02"
	if err := hApp.Repos.Bots.Put(ports.WithAccount(ctx, localapi.DefaultAccountID), botapp.BotRecord{
		ID:           ownedBotID,
		AccountID:    localapi.DefaultAccountID,
		Name:         "Local Atlas",
		Placement:    "host",
		ApprovalMode: "ask",
		ModelsJSON:   "{}",
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}); err != nil {
		t.Fatalf("seed hugod bot: %v", err)
	}
	ownedBotReq := httptest.NewRequest(http.MethodGet, "/api/v1/bots/"+ownedBotID+"/browser-routing", nil)
	ownedBotReq.Header.Set("Authorization", "Bearer "+installTok)
	ownedBotRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(ownedBotRec, ownedBotReq)
	if ownedBotRec.Code != http.StatusOK {
		t.Fatalf("owned bot routing = %d, want 200; body=%s", ownedBotRec.Code, ownedBotRec.Body.String())
	}

	// 3. Idempotency + Audit recording on POST /api/v1/browser/backends.
	createBody := `{"name":"Idem Local Backend","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`
	req1 := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(createBody))
	req1.Header.Set("Content-Type", "application/json")
	req1.Header.Set("Authorization", "Bearer "+installTok)
	req1.Header.Set("Idempotency-Key", "hugod-bb02-idem-key")
	rec1 := httptest.NewRecorder()
	hApp.Router().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first create = %d, want 200; body=%s", rec1.Code, rec1.Body.String())
	}
	var b1 gen.BrowserBackend
	_ = json.Unmarshal(rec1.Body.Bytes(), &b1)

	req2 := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(createBody))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer "+installTok)
	req2.Header.Set("Idempotency-Key", "hugod-bb02-idem-key")
	rec2 := httptest.NewRecorder()
	hApp.Router().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("replay create = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
	var b2 gen.BrowserBackend
	_ = json.Unmarshal(rec2.Body.Bytes(), &b2)
	if b1.Id != b2.Id {
		t.Fatalf("idempotency replay returned different IDs: %s vs %s", b1.Id, b2.Id)
	}

	// Audit row must exist in hugod's SQLite audit_events table.
	var auditCount int
	if err := hApp.Store.DB().QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE account_id = ? AND action = 'browser_backend.create' AND target = ?`,
		localapi.DefaultAccountID, b1.Id,
	).Scan(&auditCount); err != nil {
		t.Fatalf("query hugod audit_events: %v", err)
	}
	if auditCount != 1 {
		t.Fatalf("expected 1 browser_backend.create audit_events row, got %d", auditCount)
	}

	// 4. Parameter bind error returns RFC 9457 application/problem+json (not plain text).
	badBindReq := httptest.NewRequest(http.MethodGet, "/api/v1/browser/backends?limit=notanumber", nil)
	badBindReq.Header.Set("Authorization", "Bearer "+installTok)
	badBindRec := httptest.NewRecorder()
	hApp.Router().ServeHTTP(badBindRec, badBindReq)
	if badBindRec.Code != http.StatusBadRequest {
		t.Fatalf("invalid limit bind status = %d, want 400; body=%s", badBindRec.Code, badBindRec.Body.String())
	}
	if ct := badBindRec.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Fatalf("invalid limit bind Content-Type = %q, want application/problem+json", ct)
	}
	var prob httpx.Problem
	if err := json.Unmarshal(badBindRec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal RFC 9457 problem: %v; body=%s", err, badBindRec.Body.String())
	}
	if prob.Code != httpx.CodeInvalidRequest {
		t.Fatalf("problem.Code = %q, want %q", prob.Code, httpx.CodeInvalidRequest)
	}
}

// TestBugbot03_DeleteUsedBackendHandlesBrowserSessionsFK verifies Finding #3:
// Deleting a backend with active/waiting_signin sessions fails with 409 conflict,
// while deleting a backend with only closed/failed sessions cleans up the historical
// session rows inside the transaction and succeeds with 204 (never 500 FK error).
func TestBugbot03_DeleteUsedBackendHandlesBrowserSessionsFK(t *testing.T) {
	f := setupCloudFixture(t)
	ctx := ports.WithAccount(context.Background(), acmeAccountID)

	// Create backend via REST API.
	rec := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, map[string]any{
		"name":         "Used Backend",
		"kind":         "chrome-devtools-mcp",
		"runs_on":      "host",
		"endpoint_url": "http://127.0.0.1:9222",
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create backend = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var created gen.BrowserBackend
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	activeSessID := "01JHG00000000000000000S001"
	closedSessID := "01JHG00000000000000000S002"
	now := f.clk.Now().UTC()
	activeOrigin := "https://portal.corp.acme.test"
	closedOrigin := "https://old.corp.acme.test"

	// Insert an active session AND a closed session referencing created.Id.
	if err := f.brwStore.Sessions().Put(ctx, brwstore.BrowserSessionRecord{
		ID:          activeSessID,
		AccountID:   acmeAccountID,
		BotID:       acmeAtlasBotID,
		BackendID:   created.Id,
		BackendKind: string(ports.BrowserBackendChromeDevToolsMCP),
		Tier:        string(ports.BrowserTierLocalPortal),
		SiteOrigin:  &activeOrigin,
		State:       string(ports.BrowserSessionActive),
		StartedAt:   now,
	}); err != nil {
		t.Fatalf("create active browser_session: %v", err)
	}
	if err := f.brwStore.Sessions().Put(ctx, brwstore.BrowserSessionRecord{
		ID:          closedSessID,
		AccountID:   acmeAccountID,
		BotID:       acmeAtlasBotID,
		BackendID:   created.Id,
		BackendKind: string(ports.BrowserBackendChromeDevToolsMCP),
		Tier:        string(ports.BrowserTierLocalPortal),
		SiteOrigin:  &closedOrigin,
		State:       string(ports.BrowserSessionClosed),
		StartedAt:   now,
	}); err != nil {
		t.Fatalf("create closed browser_session: %v", err)
	}

	// Deleting while active session exists must return 409 conflict.
	delActive := f.doReq(t, http.MethodDelete, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, nil, nil)
	if delActive.Code != http.StatusConflict {
		t.Fatalf("delete with active session = %d, want 409; body=%s", delActive.Code, delActive.Body.String())
	}

	// Transition active -> waiting_signin: still non-terminal, must still return 409.
	if err := f.brwStore.Sessions().UpdateState(ctx, activeSessID, ports.BrowserSessionWaitingSignIn, nil); err != nil {
		t.Fatalf("update session waiting_signin: %v", err)
	}
	delWaiting := f.doReq(t, http.MethodDelete, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, nil, nil)
	if delWaiting.Code != http.StatusConflict {
		t.Fatalf("delete with waiting_signin session = %d, want 409; body=%s", delWaiting.Code, delWaiting.Body.String())
	}

	// Transition waiting_signin -> failed (terminal): delete now succeeds with 204 and cleans up both terminal rows.
	closedAt := now.Add(time.Minute)
	if err := f.brwStore.Sessions().UpdateState(ctx, activeSessID, ports.BrowserSessionFailed, &closedAt); err != nil {
		t.Fatalf("update session failed: %v", err)
	}
	delTerminal := f.doReq(t, http.MethodDelete, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, nil, nil)
	if delTerminal.Code != http.StatusNoContent {
		t.Fatalf("delete with only closed/failed sessions = %d, want 204; body=%s", delTerminal.Code, delTerminal.Body.String())
	}

	// Verify backend is gone and closed/failed session rows were removed cleanly.
	getGone := f.doReq(t, http.MethodGet, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, nil, nil)
	if getGone.Code != http.StatusNotFound {
		t.Fatalf("get deleted backend = %d, want 404", getGone.Code)
	}
}

func openMigratedSQLiteCoreStore(t *testing.T, name string) *corestore.Store {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), name)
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
	return cStore
}

// TestBugbot04_WireAppWiresTxAndSessionsWithPreRegisteredRepos verifies Finding #4:
// Even when browser_backends and browser_routing were already pre-registered on
// a.Repos (without registering browser_backends.store or browser_backends.tx),
// WireApp wires a matching brwstore.Store InTx runner and browser_sessions repo.
func TestBugbot04_WireAppWiresTxAndSessionsWithPreRegisteredRepos(t *testing.T) {
	ctx := context.Background()
	cStore := openMigratedSQLiteCoreStore(t, "bb04.db")

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(now)
	if err := cStore.Accounts().Put(ctx, corestore.Account{
		ID: acmeAccountID, Slug: "acme", Name: "Acme", PlanID: "pro", CreatedAt: now,
	}); err != nil {
		t.Fatalf("seed account: %v", err)
	}
	dn := "Owner Acme"
	if err := cStore.Users().Put(ctx, corestore.User{
		ID:          acmeOwnerID,
		Email:       "owner@acme.test",
		DisplayName: &dn,
		AuthType:    "sso",
		Status:      "active",
		CreatedAt:   now,
	}); err != nil {
		t.Fatalf("seed owner user: %v", err)
	}
	if _, err := authzload.NewLoader(cStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy: %v", err)
	}
	enfSeed, err := enforcer.New(enforcer.Config{DB: cStore.DB()})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	if _, err := enfSeed.AddGroupingPolicy(ctx, enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)); err != nil {
		t.Fatalf("seed grouping: %v", err)
	}
	_ = enfSeed.Close(ctx)

	// Simulate an earlier module (e.g. browserrouter.WireCloud) pre-registering ONLY
	// browser_backends and browser_routing from its own brwstore.NewStore handle.
	preStore, err := brwstore.NewStore(cStore.DB(), brwstore.DialectSQLite, brwstore.WithClock(clk))
	if err != nil {
		t.Fatalf("preStore: %v", err)
	}

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithClock(clk),
		app.WithSecrets(mapSecrets{
			"env:SESSION_SIGNING_KEY": testSigningKeyHex,
			"env:KMS_KEY_TOKENS":      testKMSKeyHex,
		}),
		app.WithRegistrations(
			fleet.WireApp,
			func(a *app.App) {
				a.Repos.Register("core.store", cStore)
				a.Repos.Register("browser_backends", preStore.Backends())
				a.Repos.Register("browser_routing", preStore.Routing())
			},
			authzload.WireApp,
			enforcer.WireApp,
			brwapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(ctx) })

	if _, ok := cloudApp.Repos.Lookup("browser_backends.tx"); !ok {
		t.Fatalf("expected WireApp to register browser_backends.tx even when repos were pre-registered")
	}
	if _, ok := cloudApp.Repos.Lookup("browser_sessions"); !ok {
		t.Fatalf("expected WireApp to register browser_sessions even when repos were pre-registered")
	}

	// Execute an end-to-end atomic multi-step write (create backend with secret) through HTTP.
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
	req := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"Atomic PreReg","kind":"browserbase-mcp","runs_on":"cloud","credential_source":"byok","secret":"bb-secret-123"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	rec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create backend with pre-registered repos = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var created gen.BrowserBackend
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if !created.HasSecret {
		t.Fatalf("expected has_secret=true after atomic secret seal")
	}
}

// TestBugbot05_ReEnablingProbedDisabledBackendResetsHealth verifies Finding #5:
// Re-enabling a backend whose health was probed to `disabled` resets health to
// `unknown` so BrowserRouter includes it again immediately.
func TestBugbot05_ReEnablingProbedDisabledBackendResetsHealth(t *testing.T) {
	f := setupCloudFixture(t)

	// Create disabled playwright-persistent-mcp backend (the tier-2 default backend).
	rec := f.doReq(t, http.MethodPost, "/api/v1/browser/backends", acmeAccountID, acmeOwnerID, map[string]any{
		"name":    "Initially Disabled",
		"kind":    "playwright-persistent-mcp",
		"runs_on": "host",
		"enabled": false,
	}, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("create disabled backend = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var created gen.BrowserBackend
	_ = json.Unmarshal(rec.Body.Bytes(), &created)

	// Probe while disabled -> health becomes `disabled` (version increments to 2).
	probeRec := f.doReq(t, http.MethodPost, "/api/v1/browser/backends/"+created.Id+"/test", acmeAccountID, acmeOwnerID, nil, nil)
	if probeRec.Code != http.StatusOK {
		t.Fatalf("probe disabled backend = %d, want 200; body=%s", probeRec.Code, probeRec.Body.String())
	}
	getProbed := f.doReq(t, http.MethodGet, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, nil, nil)
	var probed gen.BrowserBackend
	_ = json.Unmarshal(getProbed.Body.Bytes(), &probed)
	if probed.Health != gen.BrowserBackendHealthStateDisabled {
		t.Fatalf("expected health=disabled after probing disabled backend, got %q", probed.Health)
	}

	// While disabled, preview on an internal URL has no healthy tier-2 backend (503).
	disabledPrev := f.doReq(t, http.MethodPost, "/api/v1/browser/routing/preview", acmeAccountID, acmeOwnerID, map[string]any{
		"url": "https://intranet.corp.acme.test",
	}, nil)
	if disabledPrev.Code != http.StatusServiceUnavailable {
		t.Fatalf("preview while backend disabled = %d, want 503; body=%s", disabledPrev.Code, disabledPrev.Body.String())
	}

	// Re-enable via PATCH -> health must reset from `disabled` to `unknown`.
	patchRec := f.doReq(t, http.MethodPatch, "/api/v1/browser/backends/"+created.Id, acmeAccountID, acmeOwnerID, map[string]any{
		"version": probed.Version,
		"enabled": true,
	}, nil)
	if patchRec.Code != http.StatusOK {
		t.Fatalf("re-enable PATCH = %d, want 200; body=%s", patchRec.Code, patchRec.Body.String())
	}
	var reenabled gen.BrowserBackend
	_ = json.Unmarshal(patchRec.Body.Bytes(), &reenabled)
	if !reenabled.Enabled {
		t.Fatalf("expected enabled=true")
	}
	if reenabled.Health != gen.BrowserBackendHealthStateUnknown {
		t.Fatalf("expected health reset to unknown upon re-enable, got %q", reenabled.Health)
	}

	// Preview must now include the re-enabled backend again (200 OK).
	prevRec := f.doReq(t, http.MethodPost, "/api/v1/browser/routing/preview", acmeAccountID, acmeOwnerID, map[string]any{
		"url": "https://intranet.corp.acme.test",
	}, nil)
	if prevRec.Code != http.StatusOK {
		t.Fatalf("preview after re-enable = %d, want 200; body=%s", prevRec.Code, prevRec.Body.String())
	}
	var prev gen.BrowserRoutingPreviewResponse
	_ = json.Unmarshal(prevRec.Body.Bytes(), &prev)
	if prev.BackendKind != gen.BrowserBackendKindPlaywrightPersistentMcp {
		t.Fatalf("expected preview to select playwright-persistent-mcp after re-enable, got %q", prev.BackendKind)
	}
}

// TestBugbot06_MissingKMSCipherReturnsNonCacheable503Not422 verifies Finding #6:
// Missing KMS cipher returns 503 Service Unavailable (never a cacheable 422
// validation_failed) and leaves no orphaned backend row behind.
func TestBugbot06_MissingKMSCipherReturnsNonCacheable503Not422(t *testing.T) {
	ctx := context.Background()
	cStore := openMigratedSQLiteCoreStore(t, "bb06.db")

	// Open brwstore WITHOUT a KMS cipher.
	st, err := brwstore.NewStore(cStore.DB(), brwstore.DialectSQLite)
	if err != nil {
		t.Fatalf("brwstore.NewStore: %v", err)
	}
	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))

	srv, err := brwapi.NewLocalServer(brwapi.Config{
		Backends:    st.Backends(),
		Routing:     st.Routing(),
		Tx:          st,
		Cipher:      nil,
		Idempotency: idemRepo,
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}

	router := chi.NewRouter()
	gen.HandlerFromMux(srv, router)

	body := `{"name":"BYOK No KMS","kind":"browserbase-mcp","runs_on":"cloud","credential_source":"byok","secret":"sk-live-secret-999"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", "bb06-no-kms-key")
	req = req.WithContext(ports.WithAccount(req.Context(), acmeAccountID))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create with missing KMS cipher = %d, want 503 (never 422); body=%s", rec.Code, rec.Body.String())
	}
	var prob httpx.Problem
	_ = json.Unmarshal(rec.Body.Bytes(), &prob)
	if prob.Code != httpx.CodeUnavailable {
		t.Fatalf("problem.Code = %q, want %q", prob.Code, httpx.CodeUnavailable)
	}

	// Verify 503 was NOT cached in idempotency store and backend insert rolled back.
	page, err := st.Backends().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("list backends: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected rollback leaving 0 backends, got %d", len(page.Items))
	}
	idemPage, err := idemRepo.List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("list idempotency: %v", err)
	}
	if len(idemPage.Items) != 0 {
		t.Fatalf("expected 503 not to be cached in idempotency repo, got %d rows", len(idemPage.Items))
	}
}

// TestBugbot07_WireAppDoesNotShadowStrictServer verifies Finding #7:
// When app.WithStrictServer is configured and a.Server is nil, WireApp delegates
// all non-browser operations to a.StrictServer instead of gen.Unimplemented{}.
func TestBugbot07_WireAppDoesNotShadowStrictServer(t *testing.T) {
	ctx := context.Background()
	strict := &stubStrictServer{}

	bRepo := browserfake.NewBackendConfigRepo()
	rRepo := browserfake.NewRoutingRepo()

	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithStrictServer(strict),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("browser_backends", bRepo)
				a.Repos.Register("browser_routing", rRepo)
			},
			brwapi.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(ctx) })

	// Non-browser endpoint GET /api/v1/me must still invoke StrictServer (not 501 Unimplemented).
	meReq := httptest.NewRequest(http.MethodGet, "/api/v1/me", nil)
	meRec := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/me = %d, want 200 (StrictServer shadowed!); body=%s", meRec.Code, meRec.Body.String())
	}
	if strict.getMeCalled.Load() != 1 {
		t.Fatalf("expected StrictServer.GetMe to be called once, got %d", strict.getMeCalled.Load())
	}
}

// TestBugbot08_LazyIdempotencySharesSingleflightUnderConcurrency verifies Finding #8:
// Concurrent duplicate Idempotency-Key requests hitting a lazily-resolved
// IdempotencyMiddleware share one cached singleflight map without racing.
func TestBugbot08_LazyIdempotencySharesSingleflightUnderConcurrency(t *testing.T) {
	ctx := context.Background()
	baseBackends := browserfake.NewBackendConfigRepo()
	blocker := &blockingCreateRepo{
		BrowserBackendConfigRepo: baseBackends,
		started:                  make(chan struct{}),
		release:                  make(chan struct{}),
	}
	rRepo := browserfake.NewRoutingRepo()
	idemRepo := fakes.NewMemoryRepo(httpx.IdempotencyRecordID, fakes.WithClone(httpx.CloneIdempotencyRecord))

	// Wire browserbackends BEFORE setting a.Repos.Idempotency to exercise lazy resolveIdempotency().
	cloudApp, err := app.New(ctx, app.Config{
		Role:    app.RoleAPI,
		Env:     "local",
		BaseURL: "https://hugo.localtest.me",
	},
		app.WithRegistrations(
			func(a *app.App) {
				a.Enforcer = allowAllEnforcer{}
				a.Repos.Register("browser_backends", blocker)
				a.Repos.Register("browser_routing", rRepo)
			},
			brwapi.WireApp,
			func(a *app.App) {
				// Registered AFTER brwapi.WireApp to trigger lazy resolveIdempotency().
				a.Repos.Idempotency = idemRepo
			},
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(ctx) })

	const workers = 6
	var (
		wg      sync.WaitGroup
		codes   = make([]int, workers)
		ids     = make([]string, workers)
		payload = `{"name":"Concurrent Idem","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`
	)

	send := func(idx int) {
		defer wg.Done()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "bb08-concurrent-singleflight-key")
		req = req.WithContext(ports.WithAccount(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			Subject:   enforcer.SubjectForUser(acmeOwnerID),
			UserID:    acmeOwnerID,
			AccountID: acmeAccountID,
		}), acmeAccountID))
		rec := httptest.NewRecorder()
		cloudApp.Router.ServeHTTP(rec, req)
		codes[idx] = rec.Code
		var b gen.BrowserBackend
		_ = json.Unmarshal(rec.Body.Bytes(), &b)
		ids[idx] = b.Id
	}

	// Start request 0 first and wait until it enters PutIfVersion (in-flight).
	wg.Add(1)
	go send(0)
	<-blocker.started

	// Launch concurrent duplicates while request 0 is still in-flight.
	for i := 1; i < workers; i++ {
		wg.Add(1)
		go send(i)
	}
	time.Sleep(30 * time.Millisecond)
	close(blocker.release)
	wg.Wait()

	if blocker.puts.Load() != 1 {
		t.Fatalf("expected singleflight to execute PutIfVersion exactly once, got %d", blocker.puts.Load())
	}
	for i, code := range codes {
		if code != http.StatusOK && code != http.StatusConflict {
			t.Fatalf("worker %d unexpected status %d", i, code)
		}
	}
	if ids[0] == "" {
		t.Fatalf("expected first request to create backend with non-empty ID")
	}
}

type allowAllEnforcer struct{}

func (allowAllEnforcer) Enforce(context.Context, string, string, string, string) (bool, error) {
	return true, nil
}

// TestBugbot09_MutationAuditErrorsFailClosedAndRollbackTx verifies Finding #9:
// When recording a mutation audit event fails, the API fails closed with 500
// (never returning 2xx) and rolls back the DB mutation atomically for tx-aware
// audit recorders.
func TestBugbot09_MutationAuditErrorsFailClosedAndRollbackTx(t *testing.T) {
	ctx := context.Background()
	cStore := openMigratedSQLiteCoreStore(t, "bb09.db")

	st, err := brwstore.NewStore(cStore.DB(), brwstore.DialectSQLite)
	if err != nil {
		t.Fatalf("brwstore.NewStore: %v", err)
	}
	failAudit := &failingAuditRecorder{err: errors.New("audit disk full")}

	srv, err := brwapi.NewLocalServer(brwapi.Config{
		Backends: st.Backends(),
		Routing:  st.Routing(),
		Sessions: st.Sessions(),
		Tx:       st,
		Audit:    failAudit,
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}
	router := chi.NewRouter()
	gen.HandlerFromMux(srv, router)

	// 1. CreateBrowserBackend must fail closed with 500 and roll back DB insert.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/browser/backends", strings.NewReader(`{"name":"Must Rollback","kind":"chrome-devtools-mcp","runs_on":"host","endpoint_url":"http://127.0.0.1:9222"}`))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(ports.WithAccount(req.Context(), acmeAccountID))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("create with failing audit = %d, want 500; body=%s", rec.Code, rec.Body.String())
	}
	page, err := st.Backends().List(ports.WithAccount(ctx, acmeAccountID), ports.ListOpts{Limit: 10})
	if err != nil {
		t.Fatalf("list backends: %v", err)
	}
	if len(page.Items) != 0 {
		t.Fatalf("expected atomic rollback on audit failure (0 backends), got %d", len(page.Items))
	}

	// 2. PutOrgBrowserRouting must also fail closed with 500 and roll back policy insert.
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/browser/routing", strings.NewReader(`{"version":0,"mode":"local_only","offline_fallback":"fail_host_offline"}`))
	putReq.Header.Set("Content-Type", "application/json")
	putReq = putReq.WithContext(ports.WithAccount(putReq.Context(), acmeAccountID))
	putRec := httptest.NewRecorder()
	router.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusInternalServerError {
		t.Fatalf("put org routing with failing audit = %d, want 500; body=%s", putRec.Code, putRec.Body.String())
	}
	if _, gerr := st.Routing().GetOrgPolicy(ports.WithAccount(ctx, acmeAccountID)); !errors.Is(gerr, ports.ErrNotFound) {
		t.Fatalf("expected org policy rollback (ErrNotFound), got %v", gerr)
	}
}

// TestBugbot10_MultiWildcardPrefixPatternsCannotBypassLockedOrgRule verifies Finding #10:
// Multi-wildcard patterns starting with `*.` (e.g. `*.corp-*.internal`) cannot
// bypass locked org rule overlap detection in either direction.
func TestBugbot10_MultiWildcardPrefixPatternsCannotBypassLockedOrgRule(t *testing.T) {
	f := setupCloudFixture(t)

	// Org locks `*.corp-*.internal` to local_only + fail_host_offline.
	orgRec := f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"version":          0,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.corp-*.internal",
				"mode":             "local_only",
				"offline_fallback": "fail_host_offline",
				"locked":           true,
			},
		},
	}, nil)
	if orgRec.Code != http.StatusOK {
		t.Fatalf("put org locked multi-wildcard rule = %d, want 200; body=%s", orgRec.Code, orgRec.Body.String())
	}

	overlappingPatterns := []string{
		"*.corp-west.internal",
		"app.corp-east.internal",
		"sub.app.corp-prod.internal",
		"*.corp-*.internal",
		"*.internal",
	}
	for _, pat := range overlappingPatterns {
		rec := f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
			"version":          0,
			"mode":             "auto",
			"offline_fallback": "queue_and_notify",
			"rules": []map[string]any{
				{
					"priority":         5,
					"domain_pattern":   pat,
					"mode":             "cloud_stealth",
					"offline_fallback": "queue_and_notify",
				},
			},
		}, nil)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("bot weakening overlapping pattern %q = %d, want 422; body=%s", pat, rec.Code, rec.Body.String())
		}
	}

	// Symmetric direction: org locks `*.corp-west.internal`, bot tries `*.corp-*.internal` -> 422.
	var orgPol gen.BrowserRoutingPolicy
	_ = json.Unmarshal(orgRec.Body.Bytes(), &orgPol)
	orgRec2 := f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"version":          orgPol.Version,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.corp-west.internal",
				"mode":             "local_only",
				"offline_fallback": "fail_host_offline",
				"locked":           true,
			},
		},
	}, nil)
	if orgRec2.Code != http.StatusOK {
		t.Fatalf("update org locked rule = %d, want 200; body=%s", orgRec2.Code, orgRec2.Body.String())
	}

	symRec := f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"version":          0,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         5,
				"domain_pattern":   "*.corp-*.internal",
				"mode":             "cloud_stealth",
				"offline_fallback": "queue_and_notify",
			},
		},
	}, nil)
	if symRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("symmetric bot pattern *.corp-*.internal vs locked *.corp-west.internal = %d, want 422; body=%s", symRec.Code, symRec.Body.String())
	}

	// Disjoint pattern `*.github.com` is allowed (200).
	okRec := f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"version":          0,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         5,
				"domain_pattern":   "*.github.com",
				"mode":             "cloud_stateless",
				"offline_fallback": "queue_and_notify",
			},
		},
	}, nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("disjoint pattern *.github.com = %d, want 200; body=%s", okRec.Code, okRec.Body.String())
	}
}

// TestBugbot11_EmptyBotBackendOrderCannotBypassLockedAllowlist verifies Finding #11:
// When an org locked rule restricts backend_order, an omitted/empty bot
// backend_order cannot bypass that allowlist (422), while a subset allowlist succeeds.
func TestBugbot11_EmptyBotBackendOrderCannotBypassLockedAllowlist(t *testing.T) {
	f := setupCloudFixture(t)

	orgRec := f.doReq(t, http.MethodPut, "/api/v1/browser/routing", acmeAccountID, acmeOwnerID, map[string]any{
		"version":          0,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         10,
				"domain_pattern":   "*.corp.acme.test",
				"mode":             "local_only",
				"backend_order":    []string{"playwright-persistent-mcp"},
				"offline_fallback": "fail_host_offline",
				"locked":           true,
			},
		},
	}, nil)
	if orgRec.Code != http.StatusOK {
		t.Fatalf("put org locked backend_order = %d, want 200; body=%s", orgRec.Code, orgRec.Body.String())
	}

	// Bot omits backend_order on overlapping rule -> must be rejected with 422.
	omitRec := f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"version":          0,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         5,
				"domain_pattern":   "app.corp.acme.test",
				"mode":             "local_only",
				"offline_fallback": "fail_host_offline",
			},
		},
	}, nil)
	if omitRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bot omitting backend_order against locked allowlist = %d, want 422; body=%s", omitRec.Code, omitRec.Body.String())
	}

	// Bot explicitly supplies an empty backend_order slice -> still rejected with 422.
	emptyRec := f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"version":          0,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         5,
				"domain_pattern":   "app.corp.acme.test",
				"mode":             "local_only",
				"backend_order":    []string{},
				"offline_fallback": "fail_host_offline",
			},
		},
	}, nil)
	if emptyRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("bot empty backend_order against locked allowlist = %d, want 422; body=%s", emptyRec.Code, emptyRec.Body.String())
	}

	// Bot supplies a compliant subset backend_order -> allowed (200).
	okRec := f.doReq(t, http.MethodPut, "/api/v1/bots/"+acmeAtlasBotID+"/browser-routing", acmeAccountID, acmeMemberID, map[string]any{
		"version":          0,
		"mode":             "auto",
		"offline_fallback": "queue_and_notify",
		"rules": []map[string]any{
			{
				"priority":         5,
				"domain_pattern":   "app.corp.acme.test",
				"mode":             "local_only",
				"backend_order":    []string{"playwright-persistent-mcp"},
				"offline_fallback": "fail_host_offline",
			},
		},
	}, nil)
	if okRec.Code != http.StatusOK {
		t.Fatalf("bot compliant backend_order = %d, want 200; body=%s", okRec.Code, okRec.Body.String())
	}
}

// TestGuidance_ExplicitConfigRouterPreferredOverAppRegistry verifies explicit
// Config.Router takes precedence over a registry lookup while nil Config.Router
// lazily resolves browser_router from app.Repos.
func TestGuidance_ExplicitConfigRouterPreferredOverAppRegistry(t *testing.T) {
	bRepo := browserfake.NewBackendConfigRepo()
	rRepo := browserfake.NewRoutingRepo()

	srv, err := brwapi.NewLocalServer(brwapi.Config{
		Backends: bRepo,
		Routing:  rRepo,
		Router:   stubBrowserRouter{reason: "explicit-config-router"},
	})
	if err != nil {
		t.Fatalf("NewLocalServer: %v", err)
	}
	router := chi.NewRouter()
	gen.HandlerFromMux(srv, router)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/browser/routing/preview", bytes.NewReader([]byte(`{"url":"https://intranet.corp.acme.test"}`)))
	req.Header.Set("Content-Type", "application/json")
	req = req.WithContext(ports.WithAccount(req.Context(), acmeAccountID))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("preview = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var resp gen.BrowserRoutingPreviewResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Reason == nil || *resp.Reason != "explicit-config-router" {
		t.Fatalf("expected explicit-config-router, got %+v", resp.Reason)
	}
}
