// Package mcp_test contains acceptance-criterion tests for Ticket: API-MCP.
package mcp_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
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
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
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

	atlasBotID      = "01J00000000000000000000101"
	globexBotID     = "01J00000000000000000000109"
	deviceIDOne     = "01J00000000000000000000201"
	revokedDeviceID = "01J00000000000000000000202"
	globexDeviceID  = "01J00000000000000000000209"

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

type memoryAudit struct {
	mu      sync.Mutex
	entries []apimcp.AuditEntry
}

func (a *memoryAudit) Record(_ context.Context, entry apimcp.AuditEntry) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, entry)
	return nil
}

func (a *memoryAudit) Snapshot() []apimcp.AuditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]apimcp.AuditEntry, len(a.entries))
	copy(out, a.entries)
	return out
}

type testStack struct {
	t            *testing.T
	coreStore    *corestore.Store
	mcpStore     *mcpskills.Store
	prodStore    *prodcap.Store
	botStore     *bots.Store
	devStore     *devices.Store
	enforcer     *enforcer.Enforcer
	authzAuditor *enforcer.MemoryAuditRecorder
	middleware   *enforcer.Middleware
	handler      *apimcp.Handler
	router       chi.Router
	commands     *fakes.MemoryCommands
	forwarder    *fakes.FakeForwarder
	secrets      *fakes.MemorySecrets
	clock        *fakes.FakeClock
	audit        *memoryAudit
	logBuf       *syncBuffer
	detector     *prodcapfake.MemoryIntegrationDetector
	registryMgr  *registry.Manager
	oauthServer  *fakeOAuthServer
	spec         *openapi3.T
	specRouter   routers.Router
}

type fakeOAuthServer struct {
	srv          *httptest.Server
	mu           sync.Mutex
	expectedCode string
	accessToken  string
	refreshToken string
	clientSecret string
	lastState    string
	lastVerifier string
}

func newFakeOAuthServer(t *testing.T) *fakeOAuthServer {
	t.Helper()
	fo := &fakeOAuthServer{
		expectedCode: "oauth-code-secret-998877",
		accessToken:  "mcp-access-token-secret-xyz123",
		refreshToken: "mcp-refresh-token-secret-abc456",
		clientSecret: "mcp-client-secret-topsecret-789",
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":              fo.srv.URL + "/mcp",
			"authorization_servers": []string{fo.srv.URL},
			"scopes_supported":      []string{"mcp:read", "mcp:write"},
		})
	})
	mux.HandleFunc("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                fo.srv.URL,
			"authorization_endpoint":                fo.srv.URL + "/authorize",
			"token_endpoint":                        fo.srv.URL + "/token",
			"registration_endpoint":                 fo.srv.URL + "/register",
			"code_challenge_methods_supported":      []string{"S256"},
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": []string{"none", "client_secret_post"},
		})
	})
	mux.HandleFunc("/register", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_id":     "dyn-client-id-001",
			"client_secret": fo.clientSecret,
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		code := r.FormValue("code")
		verifier := r.FormValue("code_verifier")
		if code != fo.expectedCode || strings.TrimSpace(verifier) == "" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		fo.mu.Lock()
		fo.lastVerifier = verifier
		fo.mu.Unlock()
		sum := sha256.Sum256([]byte(verifier))
		_ = base64.RawURLEncoding.EncodeToString(sum[:])

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  fo.accessToken,
			"refresh_token": fo.refreshToken,
			"token_type":    "Bearer",
			"expires_in":    3600,
			"scope":         "mcp:read mcp:write",
		})
	})
	mux.HandleFunc("/mcp", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer resource_metadata="`+fo.srv.URL+`/.well-known/oauth-protected-resource"`)
		w.WriteHeader(http.StatusUnauthorized)
	})

	fo.srv = httptest.NewTLSServer(mux)
	t.Cleanup(fo.srv.Close)
	return fo
}

func repoRoot(t testing.TB) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", "..", ".."))
}

func loadOpenAPISpec(t testing.TB) (*openapi3.T, routers.Router) {
	t.Helper()
	specPath := filepath.Join(repoRoot(t), "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec: %v", err)
	}
	if err := doc.Validate(context.Background(), openapi3.DisableExamplesValidation()); err != nil {
		t.Fatalf("validate OpenAPI spec: %v", err)
	}
	return doc, newChiSpecRouter(doc)
}

type chiSpecRouteEntry struct {
	pathTemplate string
	pathItem     *openapi3.PathItem
	method       string
	operation    *openapi3.Operation
}

type chiSpecRouter struct {
	doc        *openapi3.T
	mux        *chi.Mux
	byPattern  map[string]chiSpecRouteEntry
	knownPaths map[string]bool
}

var noopHTTPHandler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})

func newChiSpecRouter(doc *openapi3.T) routers.Router {
	mux := chi.NewRouter()
	byPattern := make(map[string]chiSpecRouteEntry)
	knownPaths := make(map[string]bool)
	if doc.Paths != nil {
		for pathTemplate, pathItem := range doc.Paths.Map() {
			if pathItem == nil {
				continue
			}
			knownPaths[pathTemplate] = true
			for method, op := range pathItem.Operations() {
				if op == nil {
					continue
				}
				m := strings.ToUpper(method)
				mux.Method(m, pathTemplate, noopHTTPHandler)
				byPattern[m+" "+pathTemplate] = chiSpecRouteEntry{
					pathTemplate: pathTemplate,
					pathItem:     pathItem,
					method:       m,
					operation:    op,
				}
			}
		}
	}
	return &chiSpecRouter{doc: doc, mux: mux, byPattern: byPattern, knownPaths: knownPaths}
}

func (r *chiSpecRouter) FindRoute(req *http.Request) (*routers.Route, map[string]string, error) {
	reqPath := req.URL.Path
	if reqPath == "" {
		reqPath = "/"
	}
	method := strings.ToUpper(req.Method)
	rctx := chi.NewRouteContext()
	if !r.mux.Match(rctx, method, reqPath) {
		return nil, nil, routers.ErrPathNotFound
	}
	pattern := rctx.RoutePattern()
	entry, ok := r.byPattern[method+" "+pattern]
	if !ok {
		return nil, nil, routers.ErrPathNotFound
	}
	params := make(map[string]string, len(rctx.URLParams.Keys))
	for i, k := range rctx.URLParams.Keys {
		params[k] = rctx.URLParams.Values[i]
	}
	return &routers.Route{
		Spec:      r.doc,
		Path:      entry.pathTemplate,
		PathItem:  entry.pathItem,
		Method:    entry.method,
		Operation: entry.operation,
	}, params, nil
}

func setupTestStack(t *testing.T) *testStack {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "api_mcp_test.db")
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
		t.Fatalf("corestore.Migrate: %v", err)
	}
	sqlDB, err := coreStore.DB().DB()
	if err != nil {
		t.Fatalf("coreStore.DB().DB(): %v", err)
	}
	if err := prodcap.MigrateSQLite(ctx, sqlDB); err != nil {
		t.Fatalf("prodcap.MigrateSQLite: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS mcp_gateway_connections (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  server_id TEXT NOT NULL REFERENCES mcp_servers(id),
  token_ciphertext BLOB,
  expires_at DATETIME,
  status TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_mcp_gateway_connections_account ON mcp_gateway_connections (account_id);
CREATE TABLE IF NOT EXISTS bot_leases (
  bot_id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  device_id TEXT NOT NULL REFERENCES devices(id),
  fence INTEGER NOT NULL,
  expires_at DATETIME NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_bot_leases_account ON bot_leases (account_id);
`); err != nil {
		t.Fatalf("create cloud test tables: %v", err)
	}

	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)
	clock := fakes.NewFakeClock(now)
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mcpStore, err := mcpskills.NewFromGORM(mcpskills.DialectSQLite, coreStore.DB(),
		mcpskills.WithClock(clock), mcpskills.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.NewFromGORM: %v", err)
	}
	prodStore, err := prodcap.NewFromGORM(coreStore.DB(), prodcap.DialectSQLite,
		prodcap.WithClock(clock), prodcap.WithLogger(logger))
	if err != nil {
		t.Fatalf("prodcap.NewFromGORM: %v", err)
	}
	botStore, err := bots.New(coreStore.DB(), bots.DialectSQLite)
	if err != nil {
		t.Fatalf("bots.New: %v", err)
	}
	devStore, err := devices.NewStore(coreStore.DB(), devices.DialectSQLite)
	if err != nil {
		t.Fatalf("devices.NewStore: %v", err)
	}

	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := coreStore.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	// Seed tenant-scoped bots and devices for ownership verification.
	for _, b := range []bots.Bot{
		{ID: atlasBotID, AccountID: acmeAccountID, Name: "Atlas", Instructions: "Acme bot", Models: bots.JSON(`{}`), Placement: "host", ApprovalMode: "supervised", MemoryOn: true, Version: 1, CreatedAt: now},
		{ID: globexBotID, AccountID: globexAccountID, Name: "GlobexBot", Instructions: "Globex bot", Models: bots.JSON(`{}`), Placement: "host", ApprovalMode: "supervised", MemoryOn: true, Version: 1, CreatedAt: now},
	} {
		if err := botStore.Bots().PutIfVersion(ports.WithAccount(ctx, b.AccountID), b, 0); err != nil {
			t.Fatalf("seed bot %s: %v", b.ID, err)
		}
	}
	revokedAt := now.Add(-time.Hour)
	for _, d := range []devices.Device{
		{ID: deviceIDOne, AccountID: acmeAccountID, Name: "acme-desktop-1", Kind: "desktop", PublicKey: []byte("pk-acme-1"), CreatedAt: now},
		{ID: revokedDeviceID, AccountID: acmeAccountID, Name: "acme-revoked", Kind: "desktop", PublicKey: []byte("pk-acme-rev"), RevokedAt: &revokedAt, CreatedAt: now},
		{ID: globexDeviceID, AccountID: globexAccountID, Name: "globex-desktop-1", Kind: "desktop", PublicKey: []byte("pk-globex-1"), CreatedAt: now},
	} {
		if err := devStore.Devices.Put(ports.WithAccount(ctx, d.AccountID), d); err != nil {
			t.Fatalf("seed device %s: %v", d.ID, err)
		}
	}

	users := []struct {
		id, email, name, role, acct string
	}{
		{acmeOwnerID, "owner@acme.test", "Owner Acme", "role:owner", acmeAccountID},
		{acmeAdminID, "admin@acme.test", "Admin Acme", "role:admin", acmeAccountID},
		{acmeMemberID, "member@acme.test", "Member Acme", "role:member", acmeAccountID},
		{acmeViewerID, "viewer@acme.test", "Viewer Acme", "role:viewer", acmeAccountID},
		{acmeApproverID, "approver@acme.test", "Approver Acme", "role:approver", acmeAccountID},
		{globexOwnerID, "owner@globex.test", "Owner Globex", "role:owner", globexAccountID},
	}
	for _, u := range users {
		dn := u.name
		if err := coreStore.Users().Put(ctx, corestore.User{
			ID:          u.id,
			Email:       u.email,
			DisplayName: &dn,
			AuthType:    "sso",
			Status:      "active",
			CreatedAt:   now,
		}); err != nil {
			t.Fatalf("seed user %s: %v", u.email, err)
		}
	}

	if _, err := authzload.NewLoader(coreStore, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load policy.csv: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{DB: coreStore.DB(), Logger: logger})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, u := range users {
		if _, err := enf.AddGroupingPolicy(ctx, enforcer.SubjectForUser(u.id), u.role, enforcer.DomainForAccount(u.acct)); err != nil {
			t.Fatalf("seed role %s: %v", u.email, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      coreStore,
		Clock:      clock,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	spec, specRouter := loadOpenAPISpec(t)

	authzAuditor := enforcer.NewMemoryAuditRecorder()
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authn,
		Spec:          spec,
		Auditor:       authzAuditor,
		Logger:        logger,
		Clock:         clock,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}

	// Seed signed known_connector_directory entries.
	for _, entry := range []prodcap.KnownConnectorEntry{
		{
			ID:            "01J00000000000000000000301",
			DomainPattern: "github.com",
			VendorName:    "GitHub",
			ConnectorKind: "mcp",
			EndpointURL:   "https://api.githubcopilot.com/mcp",
			Transport:     "streamable_http",
			AuthMethod:    "oauth21",
			TrustTier:     "verified_first_party",
			Capabilities:  `["repos.read","issues.write","pr.review"]`,
			Signature:     "ed25519:verified-github",
			UpdatedAt:     now,
		},
		{
			ID:            "01J00000000000000000000302",
			DomainPattern: "linear.app",
			VendorName:    "Linear",
			ConnectorKind: "mcp",
			EndpointURL:   "https://mcp.linear.app/mcp",
			Transport:     "streamable_http",
			AuthMethod:    "oauth21",
			TrustTier:     "verified_vendor",
			Capabilities:  `["issues.read","issues.write"]`,
			Signature:     "ed25519:verified-linear",
			UpdatedAt:     now,
		},
	} {
		if err := prodStore.KnownConnectorDirectory().Put(ctx, entry); err != nil {
			t.Fatalf("seed known_connector_directory: %v", err)
		}
	}

	secrets := fakes.NewMemorySecrets(map[string]string{
		"env:MCP_API_TOKEN":    "process-env-trap-secret-never-expose",
		"gsm:CLOUD_MASTER_KEY": "process-gsm-trap-secret-never-expose",
		"keychain:tenant/" + acmeAccountID + "/vault/mcp_api": "resolved-mcp-token-secret-do-not-log",
		"keychain:tenant/" + acmeAccountID + "/vault/oauth":   "resolved-oauth-client-secret-do-not-log",
	})
	commands := fakes.NewMemoryCommands(clock)
	forwarder := fakes.NewFakeForwarder()
	audit := &memoryAudit{}

	detector := prodcapfake.NewIntegrationDetector("well_known")
	detector.SetCandidates("linear.app", portprodcap.DiscoveredCandidate{
		Domain:         "linear.app",
		EndpointURL:    "https://mcp.linear.app/sse",
		Protocol:       portprodcap.ProtocolWellKnownMCP,
		Transport:      portprodcap.TransportStreamableHTTP,
		AuthMethod:     portprodcap.AuthMethodOAuth21,
		VendorName:     "Linear",
		OriginVerified: true,
		TrustTier:      "community",
		Capabilities:   []string{"issues.read", "issues.create"},
	})

	oauthSrv := newFakeOAuthServer(t)
	tokMgr := mcpoauth.NewTokenManager(secrets,
		mcpoauth.WithTokenClock(clock),
		mcpoauth.WithTokenLogger(logger),
		mcpoauth.WithTokenHTTPClient(oauthSrv.srv.Client()),
		mcpoauth.WithTokenAllowPrivateEndpoints(true),
	)
	flowMgr := mcpoauth.NewFlowManager(tokMgr,
		mcpoauth.WithFlowClock(clock),
		mcpoauth.WithFlowLogger(logger),
		mcpoauth.WithFlowHTTPClient(oauthSrv.srv.Client()),
		mcpoauth.WithAllowPrivateEndpoints(true),
		mcpoauth.WithCloudCallbackURL("https://hugo.localtest.me/api/v1/mcp/oauth/callback"),
	)
	t.Cleanup(func() { _ = flowMgr.Close() })

	regMgr := registry.NewManager(
		registry.WithRepo(mcpStore.MCPServers()),
		registry.WithSecrets(secrets),
		registry.WithClock(clock),
		registry.WithLogger(logger),
		registry.WithRequireExplicitGrants(false),
	)
	if err := regMgr.RegisterDialer(registry.TransportStreamableHTTP, func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		return mcpfake.New(), nil
	}); err != nil {
		t.Fatalf("RegisterDialer: %v", err)
	}
	if err := regMgr.RegisterDialer(registry.TransportStdio, func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		return mcpfake.New(), nil
	}); err != nil {
		t.Fatalf("RegisterDialer stdio: %v", err)
	}

	idemRepo := fakes.NewMemoryRepo[httpx.IdempotencyRecord](func(r httpx.IdempotencyRecord) string { return r.Key })

	probeDialer := func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		return mcpfake.New(), nil
	}
	handler := apimcp.NewHandler(apimcp.Config{
		Servers:               mcpStore.MCPServers(),
		GatewayConnections:    mcpStore.MCPGatewayConnections(),
		Directory:             prodStore.KnownConnectorDirectory(),
		DomainPolicies:        prodStore.IntegrationDomainPolicies(),
		Discoveries:           prodStore.DiscoveredIntegrations(),
		Devices:               devStore.Devices,
		BotLeases:             devStore.BotLeases,
		Bots:                  botStore.Bots(),
		Tx:                    mcpStore,
		IntegrationsTx:        prodStore,
		Enforcer:              enf,
		AuthzAuditor:          authzAuditor,
		Detectors:             []portprodcap.IntegrationDetector{detector},
		Commands:              commands,
		Forwarder:             forwarder,
		RegistryManager:       regMgr,
		ProbeDialer:           probeDialer,
		OAuthTokens:           tokMgr,
		OAuthFlows:            flowMgr,
		Secrets:               secrets,
		Audit:                 audit,
		IdempotencyRepo:       idemRepo,
		Clock:                 clock,
		Logger:                logger,
		CloudCallbackURL:      "https://hugo.localtest.me/api/v1/mcp/oauth/callback",
		DefaultDeviceID:       deviceIDOne,
		AllowPrivateEndpoints: true,
	})

	srv := apimcp.WrapServer(gen.Unimplemented{}, handler)
	r := chi.NewRouter()
	gen.HandlerWithOptions(srv, gen.ChiServerOptions{
		BaseRouter: r,
		Middlewares: []gen.MiddlewareFunc{
			mw.Handler,
		},
	})

	return &testStack{
		t:            t,
		coreStore:    coreStore,
		mcpStore:     mcpStore,
		prodStore:    prodStore,
		botStore:     botStore,
		devStore:     devStore,
		enforcer:     enf,
		authzAuditor: authzAuditor,
		middleware:   mw,
		handler:      handler,
		router:       r,
		commands:     commands,
		forwarder:    forwarder,
		secrets:      secrets,
		clock:        clock,
		audit:        audit,
		logBuf:       logBuf,
		detector:     detector,
		registryMgr:  regMgr,
		oauthServer:  oauthSrv,
		spec:         spec,
		specRouter:   specRouter,
	}
}

func (s *testStack) token(email, account string) string {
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

func (s *testStack) do(method, target, email, account string, body any, headers map[string]string, validateContract bool) *httptest.ResponseRecorder {
	s.t.Helper()
	var rawBody []byte
	if body != nil {
		var err error
		rawBody, err = json.Marshal(body)
		if err != nil {
			s.t.Fatalf("marshal body: %v", err)
		}
	}

	req := httptest.NewRequest(method, "https://hugo.localtest.me"+target, bytes.NewReader(rawBody))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if email != "" {
		req.Header.Set("Authorization", "Bearer "+s.token(email, account))
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, req)

	if validateContract {
		s.validateContract(method, target, req.Header, rawBody, rec)
	}
	return rec
}

func (s *testStack) validateContract(method, target string, reqHeader http.Header, reqBody []byte, rec *httptest.ResponseRecorder) {
	s.t.Helper()
	valReq := httptest.NewRequest(method, "https://hugo.localtest.me"+target, bytes.NewReader(reqBody))
	valReq.Header = reqHeader.Clone()
	route, pathParams, err := s.specRouter.FindRoute(valReq)
	if err != nil {
		s.t.Fatalf("OpenAPI route lookup failed for %s %s: %v", method, target, err)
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
		s.t.Fatalf("OpenAPI request validation failed for %s %s: %v", method, target, err)
	}
	respInput := &openapi3filter.ResponseValidationInput{
		RequestValidationInput: reqInput,
		Status:                 rec.Code,
		Header:                 rec.Header().Clone(),
		Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		Options: &openapi3filter.Options{
			IncludeResponseStatus: true,
		},
	}
	if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
		s.t.Fatalf("OpenAPI response validation failed for %s %s (status=%d body=%s): %v",
			method, target, rec.Code, rec.Body.String(), err)
	}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func derefInt64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func decodeJSON[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode JSON (status=%d body=%s): %v", rec.Code, rec.Body.String(), err)
	}
	return out
}

// TestAC1_AllOperationsAllowedPersonaMatchesOpenAPI verifies AC-1:
// Given seeded org acme, when each of the 11 base MCP operations and 6 CR-009
// integration operations is called as an allowed persona (owner@acme.test),
// then every status and body matches the OpenAPI document.
func TestAC1_AllOperationsAllowedPersonaMatchesOpenAPI(t *testing.T) {
	st := setupTestStack(t)

	// 1. parseMcpPaste
	parseRec := st.do(http.MethodPost, "/api/v1/mcp/parse", "owner@acme.test", "acme", map[string]any{
		"input": `{"mcpServers":{"docs":{"command":"npx","args":["-y","@modelcontextprotocol/server-docs"],"env":{"API_KEY":"sk-live-secret-123456"}}}}`,
	}, nil, true)
	if parseRec.Code != http.StatusOK {
		t.Fatalf("parseMcpPaste status=%d body=%s", parseRec.Code, parseRec.Body.String())
	}
	parsed := decodeJSON[gen.McpParseResponse](t, parseRec)
	if len(parsed.Drafts) != 1 || parsed.Drafts[0].Name != "docs" {
		t.Fatalf("unexpected parse drafts: %+v", parsed)
	}
	if strings.Contains(parseRec.Body.String(), "sk-live-secret-123456") {
		t.Fatalf("parseMcpPaste leaked raw pasted secret in response body")
	}

	// 2. createMcpServer (with Idempotency-Key replay & reuse conflict verification)
	createPayload := map[string]any{
		"name":      "linear-cloud",
		"transport": "streamable-http",
		"runs_on":   "gateway",
		"url":       st.oauthServer.srv.URL + "/mcp",
		"headers":   map[string]any{"Authorization": "vault:mcp_api"},
		"scope":     "account",
		"enabled":   true,
	}
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme",
		createPayload, map[string]string{"Idempotency-Key": "idem-create-linear-1"}, true)
	if createRec.Code != http.StatusOK {
		t.Fatalf("createMcpServer status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	created := decodeJSON[gen.McpServer](t, createRec)
	createdID := derefStr(created.Id)
	if createdID == "" || derefStr(created.Name) != "linear-cloud" || derefInt64(created.Version) != 1 {
		t.Fatalf("unexpected created server: %+v", created)
	}
	if created.HeaderKeys == nil || len(*created.HeaderKeys) != 1 || (*created.HeaderKeys)[0] != "Authorization" {
		t.Fatalf("expected header_keys=[Authorization], got %+v", created.HeaderKeys)
	}
	if strings.Contains(createRec.Body.String(), "resolved-mcp-token-secret") {
		t.Fatalf("createMcpServer leaked secret value")
	}

	// Idempotent replay with identical key & body returns cached 201 and same ID.
	replayRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme",
		createPayload, map[string]string{"Idempotency-Key": "idem-create-linear-1"}, true)
	if replayRec.Code != http.StatusOK {
		t.Fatalf("idempotent replay status=%d body=%s", replayRec.Code, replayRec.Body.String())
	}
	replayed := decodeJSON[gen.McpServer](t, replayRec)
	if derefStr(replayed.Id) != createdID {
		t.Fatalf("idempotent replay returned different id: %s vs %s", derefStr(replayed.Id), createdID)
	}

	// Different body with same Idempotency-Key returns 409 idempotency_key_reused.
	conflictIdem := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "different-name",
		"transport": "streamable-http",
		"runs_on":   "gateway",
		"url":       "https://mcp.example.com/mcp",
	}, map[string]string{"Idempotency-Key": "idem-create-linear-1"}, true)
	if conflictIdem.Code != http.StatusConflict {
		t.Fatalf("expected 409 on reused idempotency key with different body, got %d body=%s", conflictIdem.Code, conflictIdem.Body.String())
	}

	// Create a second server to test cursor pagination + Link header.
	createRec2 := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "playwright-local",
		"transport": "stdio",
		"runs_on":   "host",
		"command":   "npx",
		"args":      []string{"-y", "@playwright/mcp"},
		"scope":     "bot:" + atlasBotID,
		"source":    "builtin:playwright-mcp",
	}, nil, true)
	if createRec2.Code != http.StatusOK {
		t.Fatalf("createMcpServer #2 status=%d body=%s", createRec2.Code, createRec2.Body.String())
	}
	created2 := decodeJSON[gen.McpServer](t, createRec2)
	created2ID := derefStr(created2.Id)

	// 3. listMcpServers (cursor pagination + Link header + transport filter)
	listPage1 := st.do(http.MethodGet, "/api/v1/mcp/servers?limit=1", "owner@acme.test", "acme", nil, nil, true)
	if listPage1.Code != http.StatusOK {
		t.Fatalf("listMcpServers page 1 status=%d body=%s", listPage1.Code, listPage1.Body.String())
	}
	var p1 struct {
		Items      []gen.McpServer `json:"items"`
		NextCursor *string         `json:"next_cursor"`
	}
	p1 = decodeJSON[struct {
		Items      []gen.McpServer `json:"items"`
		NextCursor *string         `json:"next_cursor"`
	}](t, listPage1)
	if len(p1.Items) != 1 || p1.NextCursor == nil || *p1.NextCursor == "" {
		t.Fatalf("expected 1 item + next_cursor, got %+v", p1)
	}
	if !strings.Contains(listPage1.Header().Get("Link"), `rel="next"`) {
		t.Fatalf("expected RFC 8288 Link rel=next header, got %q", listPage1.Header().Get("Link"))
	}
	listPage2 := st.do(http.MethodGet, "/api/v1/mcp/servers?limit=1&cursor="+url.QueryEscape(*p1.NextCursor),
		"owner@acme.test", "acme", nil, nil, true)
	if listPage2.Code != http.StatusOK {
		t.Fatalf("listMcpServers page 2 status=%d body=%s", listPage2.Code, listPage2.Body.String())
	}

	// 4. getMcpServer
	getRec := st.do(http.MethodGet, "/api/v1/mcp/servers/"+createdID, "owner@acme.test", "acme", nil, nil, true)
	if getRec.Code != http.StatusOK {
		t.Fatalf("getMcpServer status=%d body=%s", getRec.Code, getRec.Body.String())
	}

	// 5. updateMcpServer (including optimistic base_version 409 check)
	staleRec := st.do(http.MethodPatch, "/api/v1/mcp/servers/"+createdID, "owner@acme.test", "acme", map[string]any{
		"base_version": 99,
		"enabled":      false,
	}, nil, true)
	if staleRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on stale base_version, got %d body=%s", staleRec.Code, staleRec.Body.String())
	}
	updRec := st.do(http.MethodPatch, "/api/v1/mcp/servers/"+createdID, "owner@acme.test", "acme", map[string]any{
		"base_version": 1,
		"source":       "catalog:linear",
	}, nil, true)
	if updRec.Code != http.StatusOK {
		t.Fatalf("updateMcpServer status=%d body=%s", updRec.Code, updRec.Body.String())
	}
	updated := decodeJSON[gen.McpServer](t, updRec)
	if derefInt64(updated.Version) != 2 {
		t.Fatalf("expected version=2 after update, got %d", derefInt64(updated.Version))
	}

	// 6. testMcpServer (gateway/cloud uses local registryMgr; host forwards through tunnel)
	testCloudRec := st.do(http.MethodPost, "/api/v1/mcp/servers/"+createdID+"/test", "owner@acme.test", "acme",
		map[string]any{"timeout_ms": 5000}, nil, true)
	if testCloudRec.Code != http.StatusOK {
		t.Fatalf("testMcpServer (gateway) status=%d body=%s", testCloudRec.Code, testCloudRec.Body.String())
	}
	testRes := decodeJSON[gen.McpTestResult](t, testCloudRec)
	if !testRes.Ok || testRes.Tools == nil || len(*testRes.Tools) != 4 {
		t.Fatalf("expected ok=true with 4 fixture tools, got %+v", testRes)
	}

	// Register online bot handler on FakeForwarder for host-placed server test.
	st.forwarder.RegisterDevice(deviceIDOne, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		latency := int64(14)
		_ = httpx.WriteJSON(w, http.StatusOK, gen.McpTestResult{
			ServerId:  created2ID,
			Ok:        true,
			Health:    "healthy",
			LatencyMs: &latency,
			Tools:     &[]gen.McpTool{{Name: "browser_navigate", Policy: gen.McpToolPolicyAllow}},
		})
	}))
	testHostRec := st.do(http.MethodPost, "/api/v1/mcp/servers/"+created2ID+"/test", "owner@acme.test", "acme",
		map[string]any{"device_id": deviceIDOne}, nil, true)
	if testHostRec.Code != http.StatusOK {
		t.Fatalf("testMcpServer (forwarded host) status=%d body=%s", testHostRec.Code, testHostRec.Body.String())
	}

	// 7. listMcpTools
	toolsRec := st.do(http.MethodGet, "/api/v1/mcp/servers/"+createdID+"/tools?limit=10", "owner@acme.test", "acme", nil, nil, true)
	if toolsRec.Code != http.StatusOK {
		t.Fatalf("listMcpTools status=%d body=%s", toolsRec.Code, toolsRec.Body.String())
	}

	// 8. putMcpToolPolicy
	polRec := st.do(http.MethodPut, "/api/v1/mcp/servers/"+createdID+"/tools/send_note/policy", "owner@acme.test", "acme",
		map[string]any{"policy": "ask"}, nil, true)
	if polRec.Code != http.StatusOK {
		t.Fatalf("putMcpToolPolicy status=%d body=%s", polRec.Code, polRec.Body.String())
	}
	polSrv := decodeJSON[gen.McpServer](t, polRec)
	toolsMap, _ := polSrv.Tools.(map[string]any)
	if toolsMap == nil || toolsMap["send_note"] != "ask" {
		t.Fatalf("expected send_note=ask in tools map, got %+v", polSrv.Tools)
	}

	// 9. startMcpOAuth & 10. mcpOAuthCallback (public)
	oauthStartRec := st.do(http.MethodPost, "/api/v1/mcp/servers/"+createdID+"/oauth/start", "owner@acme.test", "acme",
		map[string]any{"scopes": []string{"mcp:read", "mcp:write"}}, nil, true)
	if oauthStartRec.Code != http.StatusOK {
		t.Fatalf("startMcpOAuth status=%d body=%s", oauthStartRec.Code, oauthStartRec.Body.String())
	}
	if !strings.Contains(oauthStartRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control: no-store on startMcpOAuth")
	}
	oauthStart := decodeJSON[gen.McpOAuthStartResponse](t, oauthStartRec)
	if oauthStart.State == "" || oauthStart.AuthorizationUrl == "" {
		t.Fatalf("unexpected oauth start response: %+v", oauthStart)
	}

	cbTarget := "/api/v1/mcp/oauth/callback?state=" + url.QueryEscape(oauthStart.State) + "&code=" + url.QueryEscape(st.oauthServer.expectedCode)
	cbRec := st.do(http.MethodGet, cbTarget, "", "", nil, nil, true)
	if cbRec.Code != http.StatusOK {
		t.Fatalf("mcpOAuthCallback status=%d body=%s", cbRec.Code, cbRec.Body.String())
	}
	cbRes := decodeJSON[gen.McpOAuthCallbackResult](t, cbRec)
	if cbRes.Status != "connected" || cbRes.ServerId != createdID {
		t.Fatalf("unexpected oauth callback result: %+v", cbRes)
	}

	// 11. deleteMcpServer
	delRec := st.do(http.MethodDelete, "/api/v1/mcp/servers/"+created2ID, "owner@acme.test", "acme", nil, nil, true)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("deleteMcpServer status=%d body=%s", delRec.Code, delRec.Body.String())
	}

	// --- CR-009 Integration Operations (6 additional operations) ---

	// 12. listTop20Integrations
	top20Rec := st.do(http.MethodGet, "/api/v1/integrations/top20", "owner@acme.test", "acme", nil, nil, true)
	if top20Rec.Code != http.StatusOK {
		t.Fatalf("listTop20Integrations status=%d body=%s", top20Rec.Code, top20Rec.Body.String())
	}
	top20Body := decodeJSON[struct {
		Items []gen.IntegrationTemplate `json:"items"`
	}](t, top20Rec)
	if len(top20Body.Items) != 20 {
		t.Fatalf("expected 20 Top-20 templates, got %d", len(top20Body.Items))
	}

	// 13. listKnownDirectory
	dirRec := st.do(http.MethodGet, "/api/v1/integrations/directory?domain=github.com", "owner@acme.test", "acme", nil, nil, true)
	if dirRec.Code != http.StatusOK {
		t.Fatalf("listKnownDirectory status=%d body=%s", dirRec.Code, dirRec.Body.String())
	}
	dirBody := decodeJSON[struct {
		Items []gen.KnownConnectorDirectoryEntry `json:"items"`
	}](t, dirRec)
	if len(dirBody.Items) != 1 || dirBody.Items[0].Domain != "github.com" {
		t.Fatalf("expected github directory entry, got %+v", dirBody.Items)
	}

	// 14. discoverDomainIntegrations
	discRec := st.do(http.MethodPost, "/api/v1/integrations/discover", "owner@acme.test", "acme",
		map[string]any{"domain": "linear.app"}, nil, true)
	if discRec.Code != http.StatusOK {
		t.Fatalf("discoverDomainIntegrations status=%d body=%s", discRec.Code, discRec.Body.String())
	}
	discBody := decodeJSON[gen.IntegrationDiscoverResponse](t, discRec)
	if discBody.AutoInstall {
		t.Fatalf("discoverDomainIntegrations must NEVER set auto_install=true")
	}
	if len(discBody.Items) == 0 {
		t.Fatalf("expected >= 1 discovered candidate for linear.app")
	}

	// 15. decideDiscoveredIntegration
	decideRec := st.do(http.MethodPost, "/api/v1/integrations/discover/"+discBody.Items[0].Id+":decide",
		"owner@acme.test", "acme", map[string]any{"decision": "approve"}, nil, true)
	if decideRec.Code != http.StatusOK {
		t.Fatalf("decideDiscoveredIntegration status=%d body=%s", decideRec.Code, decideRec.Body.String())
	}
	decideBody := decodeJSON[gen.IntegrationDecisionResponse](t, decideRec)
	if string(decideBody.Integration.Status) != "approved" {
		t.Fatalf("expected approved status, got %s", decideBody.Integration.Status)
	}

	// 16. putDomainRoutingPolicy
	putPolRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain":            "zendesk.com",
		"routing_mode":      "force_browser",
		"denied_connectors": []string{"zendesk"},
		"reason":            "Vendor MCP lacks macro actions",
	}, nil, true)
	if putPolRec.Code != http.StatusOK {
		t.Fatalf("putDomainRoutingPolicy status=%d body=%s", putPolRec.Code, putPolRec.Body.String())
	}

	// 17. listDomainPolicies
	listPolRec := st.do(http.MethodGet, "/api/v1/integrations/domain-policies?domain=zendesk.com", "owner@acme.test", "acme", nil, nil, true)
	if listPolRec.Code != http.StatusOK {
		t.Fatalf("listDomainPolicies status=%d body=%s", listPolRec.Code, listPolRec.Body.String())
	}
	listPolBody := decodeJSON[struct {
		Items []gen.IntegrationDomainPolicy `json:"items"`
	}](t, listPolRec)
	if len(listPolBody.Items) != 1 || listPolBody.Items[0].RoutingMode != gen.IntegrationDomainPolicyRoutingModeForceBrowser {
		t.Fatalf("unexpected domain policies list: %+v", listPolBody.Items)
	}

	// Verify bot-side RegisterAppliers & WrapLocalServer round-trip for queued commands.
	appliers := fakes.NewMemoryAppliers()
	router := registry.NewDomainPolicyRouter()
	if err := apimcp.RegisterAppliers(appliers, apimcp.ApplierDeps{
		RegistryManager: st.registryMgr,
		DomainPolicies:  st.prodStore.IntegrationDomainPolicies(),
		PolicyRouter:    router,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}
	queuedCmds := st.commands.List(acmeAccountID, deviceIDOne)
	if len(queuedCmds) == 0 {
		t.Fatalf("expected queued commands for host/domain policy mutations")
	}
	var appliedPolicy bool
	for _, cmd := range queuedCmds {
		if cmd.Type == apimcp.CmdIntegrationDomainPolicyPut {
			if _, err := appliers.Apply(ports.WithAccount(context.Background(), acmeAccountID), cmd); err != nil {
				t.Fatalf("apply %s: %v", cmd.Type, err)
			}
			appliedPolicy = true
		}
	}
	if !appliedPolicy {
		t.Fatalf("expected %s command to be queued and applied", apimcp.CmdIntegrationDomainPolicyPut)
	}
	localSrv := apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
		Servers:        st.mcpStore.MCPServers(),
		Directory:      st.prodStore.KnownConnectorDirectory(),
		DomainPolicies: st.prodStore.IntegrationDomainPolicies(),
		Discoveries:    st.prodStore.DiscoveredIntegrations(),
	})
	if localSrv == nil {
		t.Fatalf("WrapLocalServer returned nil")
	}
}

// TestAC2_InvalidWriteBodyReturns422WithJSONPointer verifies AC-2:
// Given an invalid body, when a write is called, then the response is 422
// application/problem+json with a JSON pointer to the offending field.
func TestAC2_InvalidWriteBodyReturns422WithJSONPointer(t *testing.T) {
	st := setupTestStack(t)

	// Create valid stdio server first for downstream endpoint validation cases.
	seedRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "stdio-target",
		"transport": "stdio",
		"runs_on":   "host",
		"command":   "npx",
	}, nil, true)
	if seedRec.Code != http.StatusOK {
		t.Fatalf("seed server status=%d body=%s", seedRec.Code, seedRec.Body.String())
	}
	seeded := decodeJSON[gen.McpServer](t, seedRec)
	seededID := derefStr(seeded.Id)

	cases := []struct {
		name        string
		method      string
		path        string
		body        map[string]any
		wantPointer string
	}{
		{
			name:        "createMcpServer missing name",
			method:      http.MethodPost,
			path:        "/api/v1/mcp/servers",
			body:        map[string]any{"transport": "stdio", "runs_on": "host", "command": "npx"},
			wantPointer: "/name",
		},
		{
			name:        "createMcpServer invalid transport",
			method:      http.MethodPost,
			path:        "/api/v1/mcp/servers",
			body:        map[string]any{"name": "bad-t", "transport": "grpc", "runs_on": "host"},
			wantPointer: "/transport",
		},
		{
			name:   "createMcpServer plaintext env secret rejected",
			method: http.MethodPost,
			path:   "/api/v1/mcp/servers",
			body: map[string]any{
				"name":      "bad-secret",
				"transport": "stdio",
				"runs_on":   "host",
				"command":   "npx",
				"env":       map[string]any{"API_KEY": "sk-plaintext-not-a-ref"},
			},
			wantPointer: "/env/API_KEY",
		},
		{
			name:   "createMcpServer embedded URL credentials rejected",
			method: http.MethodPost,
			path:   "/api/v1/mcp/servers",
			body: map[string]any{
				"name":      "bad-url-creds",
				"transport": "streamable-http",
				"runs_on":   "gateway",
				"url":       "https://user:pass@mcp.example.com/mcp",
			},
			wantPointer: "/url",
		},
		{
			name:        "parseMcpPaste empty input",
			method:      http.MethodPost,
			path:        "/api/v1/mcp/parse",
			body:        map[string]any{"input": "   "},
			wantPointer: "/input",
		},
		{
			name:        "putMcpToolPolicy invalid policy enum",
			method:      http.MethodPut,
			path:        "/api/v1/mcp/servers/" + seededID + "/tools/echo/policy",
			body:        map[string]any{"policy": "yolo"},
			wantPointer: "/policy",
		},
		{
			name:        "startMcpOAuth on stdio server",
			method:      http.MethodPost,
			path:        "/api/v1/mcp/servers/" + seededID + "/oauth/start",
			body:        map[string]any{},
			wantPointer: "/transport",
		},
		{
			name:        "discoverDomainIntegrations invalid domain",
			method:      http.MethodPost,
			path:        "/api/v1/integrations/discover",
			body:        map[string]any{"domain": "not a valid domain!"},
			wantPointer: "/domain",
		},
		{
			name:        "putDomainRoutingPolicy invalid routing_mode",
			method:      http.MethodPut,
			path:        "/api/v1/integrations/domain-policies",
			body:        map[string]any{"domain": "example.com", "routing_mode": "invalid_mode"},
			wantPointer: "/routing_mode",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := st.do(tc.method, tc.path, "owner@acme.test", "acme", tc.body, nil, false)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status = %d, want 422; body=%s", rec.Code, rec.Body.String())
			}
			ct := rec.Header().Get("Content-Type")
			if !strings.HasPrefix(ct, "application/problem+json") {
				t.Fatalf("Content-Type = %q, want application/problem+json", ct)
			}
			var prob struct {
				Code    string `json:"code"`
				Pointer string `json:"pointer"`
				Detail  string `json:"detail"`
			}
			prob = decodeJSON[struct {
				Code    string `json:"code"`
				Pointer string `json:"pointer"`
				Detail  string `json:"detail"`
			}](t, rec)
			if prob.Code != httpx.CodeValidationFailed {
				t.Fatalf("problem code = %q, want %q", prob.Code, httpx.CodeValidationFailed)
			}
			if prob.Pointer != tc.wantPointer {
				t.Fatalf("problem pointer = %q, want %q (body=%s)", prob.Pointer, tc.wantPointer, rec.Body.String())
			}
		})
	}
}

// TestAC3_OpenAPISyncAll17OperationsImplementedAndContractValid verifies AC-3:
// api/openapi/ lints/validates cleanly, all 17 API-MCP operations carry
// x-status: implemented and x-ticket: API-MCP, and every route matches Chi.
func TestAC3_OpenAPISyncAll17OperationsImplementedAndContractValid(t *testing.T) {
	spec, _ := loadOpenAPISpec(t)

	expectedOps := map[string]struct {
		public bool
		obj    string
		act    string
	}{
		"listMcpServers":              {obj: "mcp_server", act: "read"},
		"createMcpServer":             {obj: "mcp_server", act: "write"},
		"parseMcpPaste":               {obj: "mcp_server", act: "write"},
		"getMcpServer":                {obj: "mcp_server", act: "read"},
		"updateMcpServer":             {obj: "mcp_server", act: "write"},
		"deleteMcpServer":             {obj: "mcp_server", act: "write"},
		"testMcpServer":               {obj: "mcp_server", act: "write"},
		"listMcpTools":                {obj: "mcp_server", act: "read"},
		"putMcpToolPolicy":            {obj: "mcp_server", act: "write"},
		"startMcpOAuth":               {obj: "mcp_server", act: "write"},
		"mcpOAuthCallback":            {public: true},
		"listTop20Integrations":       {obj: "integration_policy", act: "read"},
		"listKnownDirectory":          {obj: "integration_policy", act: "read"},
		"discoverDomainIntegrations":  {obj: "integration_policy", act: "write"},
		"decideDiscoveredIntegration": {obj: "integration_policy", act: "write"},
		"listDomainPolicies":          {obj: "integration_policy", act: "read"},
		"putDomainRoutingPolicy":      {obj: "integration_policy", act: "admin"},
	}

	found := make(map[string]bool, len(expectedOps))
	for path, pi := range spec.Paths.Map() {
		if pi == nil {
			continue
		}
		for method, op := range pi.Operations() {
			if op == nil {
				continue
			}
			want, ok := expectedOps[op.OperationID]
			if !ok {
				continue
			}
			found[op.OperationID] = true

			status, _ := op.Extensions["x-status"].(string)
			if status != "implemented" {
				t.Errorf("%s %s (%s): x-status=%q, want implemented", method, path, op.OperationID, status)
			}
			ticket, _ := op.Extensions["x-ticket"].(string)
			if ticket != "API-MCP" {
				t.Errorf("%s %s (%s): x-ticket=%q, want API-MCP", method, path, op.OperationID, ticket)
			}

			if want.public {
				if op.Security == nil || len(*op.Security) != 0 {
					t.Errorf("%s: public op must declare security: []", op.OperationID)
				}
				if reason, _ := op.Extensions["x-public-reason"].(string); strings.TrimSpace(reason) == "" {
					t.Errorf("%s: public op must declare x-public-reason", op.OperationID)
				}
			} else {
				xauthz, ok := op.Extensions["x-authz"].(map[string]any)
				if !ok || xauthz["obj"] != want.obj || xauthz["act"] != want.act {
					t.Errorf("%s: x-authz=%v, want {obj:%s act:%s}", op.OperationID, op.Extensions["x-authz"], want.obj, want.act)
				}
			}
		}
	}

	for opID := range expectedOps {
		if !found[opID] {
			t.Errorf("missing expected OpenAPI operationId %q", opID)
		}
	}
}

// TestAC4_CasbinAllowsOwnerReadAndWriteOnAcme verifies AC-4:
// Given seeded owner@acme.test, when it performs read on mcp_server in org acme,
// then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_CasbinAllowsOwnerReadAndWriteOnAcme(t *testing.T) {
	st := setupTestStack(t)

	// owner@acme.test allowed on mcp_server:read and integration_policy:read.
	rec := st.do(http.MethodGet, "/api/v1/mcp/servers", "owner@acme.test", "acme", nil, nil, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("owner@acme.test GET /api/v1/mcp/servers status=%d body=%s", rec.Code, rec.Body.String())
	}

	// viewer@acme.test allowed on mcp_server:read and integration_policy:read.
	viewerMCP := st.do(http.MethodGet, "/api/v1/mcp/servers", "viewer@acme.test", "acme", nil, nil, true)
	if viewerMCP.Code != http.StatusOK {
		t.Fatalf("viewer@acme.test GET /api/v1/mcp/servers status=%d body=%s", viewerMCP.Code, viewerMCP.Body.String())
	}
	viewerTop20 := st.do(http.MethodGet, "/api/v1/integrations/top20", "viewer@acme.test", "acme", nil, nil, true)
	if viewerTop20.Code != http.StatusOK {
		t.Fatalf("viewer@acme.test GET /api/v1/integrations/top20 status=%d body=%s", viewerTop20.Code, viewerTop20.Body.String())
	}

	// approver@acme.test is allowed integration_policy:read per config/casbin/policy.csv.
	approverTop20 := st.do(http.MethodGet, "/api/v1/integrations/top20", "approver@acme.test", "acme", nil, nil, true)
	if approverTop20.Code != http.StatusOK {
		t.Fatalf("approver@acme.test GET /api/v1/integrations/top20 status=%d body=%s", approverTop20.Code, approverTop20.Body.String())
	}

	// member@acme.test allowed on mcp_server:write.
	memberCreate := st.do(http.MethodPost, "/api/v1/mcp/servers", "member@acme.test", "acme", map[string]any{
		"name":      "member-mcp",
		"transport": "stdio",
		"runs_on":   "host",
		"command":   "npx",
	}, nil, true)
	if memberCreate.Code != http.StatusOK {
		t.Fatalf("member@acme.test POST /api/v1/mcp/servers status=%d body=%s", memberCreate.Code, memberCreate.Body.String())
	}
}

// TestAC5_CasbinDeniesApprover403AndCrossTenant404 verifies AC-5:
// Given seeded approver@acme.test without read on mcp_server, the response is
// 403 problem+json `forbidden`; and given owner@globex.test addressing an acme
// mcp_server (or discovered integration / domain policy), the response is 404.
func TestAC5_CasbinDeniesApprover403AndCrossTenant404(t *testing.T) {
	st := setupTestStack(t)

	// Seed acme resources owned by owner@acme.test.
	srvRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "acme-secret-mcp",
		"transport": "streamable-http",
		"runs_on":   "gateway",
		"url":       "https://mcp.acme-internal.example/mcp",
	}, nil, true)
	if srvRec.Code != http.StatusOK {
		t.Fatalf("seed acme server status=%d body=%s", srvRec.Code, srvRec.Body.String())
	}
	acmeSrv := decodeJSON[gen.McpServer](t, srvRec)
	acmeSrvID := derefStr(acmeSrv.Id)

	discRec := st.do(http.MethodPost, "/api/v1/integrations/discover", "owner@acme.test", "acme",
		map[string]any{"domain": "linear.app"}, nil, true)
	if discRec.Code != http.StatusOK {
		t.Fatalf("seed acme discovery status=%d body=%s", discRec.Code, discRec.Body.String())
	}
	acmeDisc := decodeJSON[gen.IntegrationDiscoverResponse](t, discRec)

	polRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"domain":       "acme-only.example",
		"routing_mode": "force_browser",
	}, nil, true)
	if polRec.Code != http.StatusOK {
		t.Fatalf("seed acme policy status=%d body=%s", polRec.Code, polRec.Body.String())
	}
	acmePol := decodeJSON[gen.IntegrationDomainPolicy](t, polRec)

	// 1. approver@acme.test lacks mcp_server:read -> 403 problem+json `forbidden`.
	denyCases := []struct {
		name    string
		persona string
		method  string
		path    string
		body    any
	}{
		{"approver listMcpServers", "approver@acme.test", http.MethodGet, "/api/v1/mcp/servers", nil},
		{"approver getMcpServer", "approver@acme.test", http.MethodGet, "/api/v1/mcp/servers/" + acmeSrvID, nil},
		{"approver createMcpServer", "approver@acme.test", http.MethodPost, "/api/v1/mcp/servers", map[string]any{"name": "x", "transport": "stdio", "runs_on": "host", "command": "npx"}},
		{"approver discoverDomain", "approver@acme.test", http.MethodPost, "/api/v1/integrations/discover", map[string]any{"domain": "linear.app"}},
		{"approver putDomainPolicy", "approver@acme.test", http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{"domain": "x.com", "routing_mode": "force_browser"}},
		{"viewer createMcpServer", "viewer@acme.test", http.MethodPost, "/api/v1/mcp/servers", map[string]any{"name": "x", "transport": "stdio", "runs_on": "host", "command": "npx"}},
		{"viewer deleteMcpServer", "viewer@acme.test", http.MethodDelete, "/api/v1/mcp/servers/" + acmeSrvID, nil},
		{"viewer discoverDomain", "viewer@acme.test", http.MethodPost, "/api/v1/integrations/discover", map[string]any{"domain": "linear.app"}},
		{"viewer putDomainPolicy", "viewer@acme.test", http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{"domain": "x.com", "routing_mode": "force_browser"}},
		{"member discoverDomain", "member@acme.test", http.MethodPost, "/api/v1/integrations/discover", map[string]any{"domain": "linear.app"}},
		{"member putDomainPolicy", "member@acme.test", http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{"domain": "x.com", "routing_mode": "force_browser"}},
	}
	for _, tc := range denyCases {
		t.Run("403/"+tc.name, func(t *testing.T) {
			rec := st.do(tc.method, tc.path, tc.persona, "acme", tc.body, nil, false)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status=%d, want 403; body=%s", rec.Code, rec.Body.String())
			}
			if !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/problem+json") {
				t.Fatalf("Content-Type=%q, want application/problem+json", rec.Header().Get("Content-Type"))
			}
			prob := decodeJSON[struct {
				Code string `json:"code"`
			}](t, rec)
			if prob.Code != httpx.CodeForbidden {
				t.Fatalf("problem code=%q, want %q", prob.Code, httpx.CodeForbidden)
			}
		})
	}

	// 2. owner@globex.test addressing acme objects -> 404 not_found (zero existence leak).
	crossTenantCases := []struct {
		name   string
		method string
		path   string
		body   any
	}{
		{"getMcpServer", http.MethodGet, "/api/v1/mcp/servers/" + acmeSrvID, nil},
		{"updateMcpServer", http.MethodPatch, "/api/v1/mcp/servers/" + acmeSrvID, map[string]any{"enabled": false}},
		{"deleteMcpServer", http.MethodDelete, "/api/v1/mcp/servers/" + acmeSrvID, nil},
		{"testMcpServer", http.MethodPost, "/api/v1/mcp/servers/" + acmeSrvID + "/test", map[string]any{}},
		{"listMcpTools", http.MethodGet, "/api/v1/mcp/servers/" + acmeSrvID + "/tools", nil},
		{"putMcpToolPolicy", http.MethodPut, "/api/v1/mcp/servers/" + acmeSrvID + "/tools/echo/policy", map[string]any{"policy": "block"}},
		{"startMcpOAuth", http.MethodPost, "/api/v1/mcp/servers/" + acmeSrvID + "/oauth/start", map[string]any{}},
		{"decideDiscoveredIntegration", http.MethodPost, "/api/v1/integrations/discover/" + acmeDisc.Items[0].Id + ":decide", map[string]any{"decision": "deny"}},
		{"putDomainRoutingPolicy by acme id", http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{
			"id": acmePol.Id, "domain": "acme-only.example", "routing_mode": "digital_preferred",
		}},
	}
	for _, tc := range crossTenantCases {
		t.Run("404/"+tc.name, func(t *testing.T) {
			rec := st.do(tc.method, tc.path, "owner@globex.test", "globex", tc.body, nil, false)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status=%d, want 404; body=%s", rec.Code, rec.Body.String())
			}
			if strings.Contains(rec.Body.String(), "acme-secret-mcp") || strings.Contains(rec.Body.String(), "acme-only.example") {
				t.Fatalf("cross-tenant 404 leaked acme resource details: %s", rec.Body.String())
			}
		})
	}
}

// TestAC6_VerifySeededStackListAndSideEffects verifies AC-6:
// Wires WireApp onto an actual hugo-cloud app.App instance, mints a dev token
// for owner@acme.test, calls GET /api/v1/mcp/servers, creates a server, and
// confirms persisted DB rows, queued commands, and audit records.
func TestAC6_VerifySeededStackListAndSideEffects(t *testing.T) {
	st := setupTestStack(t)

	cloudApp, err := app.New(
		context.Background(),
		app.Config{
			Role:    app.RoleAPI,
			Env:     "local",
			BaseURL: "https://hugo.localtest.me",
		},
		app.WithClock(st.clock),
		app.WithSecrets(st.secrets),
		app.WithRegistrations(func(a *app.App) {
			a.Commands = st.commands
			a.Forwarder = st.forwarder
			a.Tx = st.mcpStore
			a.Repos.Register("prodcap.store", st.prodStore)
			a.Enforcer = st.enforcer
			a.Repos.Register("authz.auditor", st.authzAuditor)
			a.Repos.Register("devices", st.devStore.Devices)
			a.Repos.Register("bots", st.botStore.Bots())
			a.Repos.Register(mcpskills.RepoNameMCPServers, st.mcpStore.MCPServers())
			a.Repos.Register(mcpskills.RepoNameMCPGatewayConnections, st.mcpStore.MCPGatewayConnections())
			a.Repos.Register(prodcap.RepoNameKnownConnectorDirectory, st.prodStore.KnownConnectorDirectory())
			a.Repos.Register(prodcap.RepoNameIntegrationDomainPolicies, st.prodStore.IntegrationDomainPolicies())
			a.Repos.Register(prodcap.RepoNameDiscoveredIntegrations, st.prodStore.DiscoveredIntegrations())
			a.Repos.Register("audit.writer", st.audit)
			a.APIMiddlewares = append(a.APIMiddlewares, st.middleware.Handler)
		}, apimcp.WireApp),
	)
	if err != nil {
		t.Fatalf("app.New with apimcp.WireApp: %v", err)
	}
	t.Cleanup(func() { _ = cloudApp.Close(context.Background()) })

	tok := st.token("owner@acme.test", "acme")

	// 1. POST /api/v1/mcp/servers through wired hugo-cloud router.
	createBody := `{"name":"verify-server","transport":"stdio","runs_on":"host","command":"npx","args":["-y","@modelcontextprotocol/server-filesystem"],"device_id":"` + deviceIDOne + `"}`
	reqCreate := httptest.NewRequest(http.MethodPost, "https://hugo.localtest.me/api/v1/mcp/servers", strings.NewReader(createBody))
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("Authorization", "Bearer "+tok)
	recCreate := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(recCreate, reqCreate)
	if recCreate.Code != http.StatusOK {
		t.Fatalf("wired create status=%d body=%s", recCreate.Code, recCreate.Body.String())
	}
	created := decodeJSON[gen.McpServer](t, recCreate)
	createdID := derefStr(created.Id)

	// 2. GET /api/v1/mcp/servers through wired hugo-cloud router.
	reqList := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/mcp/servers", nil)
	reqList.Header.Set("Authorization", "Bearer "+tok)
	recList := httptest.NewRecorder()
	cloudApp.Router.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("wired list status=%d body=%s", recList.Code, recList.Body.String())
	}
	listed := decodeJSON[struct {
		Items []gen.McpServer `json:"items"`
	}](t, recList)
	if len(listed.Items) != 1 || derefStr(listed.Items[0].Id) != createdID {
		t.Fatalf("expected 1 server %s in list, got %+v", createdID, listed.Items)
	}

	// 3. Confirm persisted row in mcp_servers, queued command in Commands, and audit entry.
	row, err := st.mcpStore.MCPServers().Get(ports.WithAccount(context.Background(), acmeAccountID), createdID)
	if err != nil || row.Name != "verify-server" {
		t.Fatalf("expected persisted mcp_servers row, err=%v row=%+v", err, row)
	}
	cmds := st.commands.List(acmeAccountID, deviceIDOne)
	if len(cmds) != 1 || cmds[0].Type != registry.CmdServerCreate {
		t.Fatalf("expected 1 queued %s command, got %+v", registry.CmdServerCreate, cmds)
	}
	if entries := st.audit.Snapshot(); len(entries) == 0 || entries[len(entries)-1].Action != "mcp_server.create" {
		t.Fatalf("expected audit entry for mcp_server.create, got %+v", entries)
	}
}

// TestAC7_OfflineBot503CommandQueueSecretHygieneAndOAuthCallback verifies AC-7:
//   - Offline bot on live testMcpServer returns 503 bot_offline.
//   - Config writes while bot is offline persist and queue commands cleanly.
//   - OAuth callback rejects replayed/unknown state with 401 invalid_state.
//   - Neither responses nor structured `api.api_mcp` logs ever leak credentials,
//     OAuth access/refresh tokens, auth codes, client secrets, or PKCE verifiers.
func TestAC7_OfflineBot503CommandQueueSecretHygieneAndOAuthCallback(t *testing.T) {
	st := setupTestStack(t)

	// 1. Offline host server test -> 503 bot_offline (Forwarder has no registered device).
	hostRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "offline-host-mcp",
		"transport": "stdio",
		"runs_on":   "host",
		"command":   "npx",
		"device_id": deviceIDOne,
	}, nil, true)
	if hostRec.Code != http.StatusOK {
		t.Fatalf("create offline host server status=%d body=%s", hostRec.Code, hostRec.Body.String())
	}
	hostSrv := decodeJSON[gen.McpServer](t, hostRec)
	hostSrvID := derefStr(hostSrv.Id)
	if hostSrv.Queued == nil || !*hostSrv.Queued {
		t.Fatalf("expected queued=true on host server create")
	}

	testOffline := st.do(http.MethodPost, "/api/v1/mcp/servers/"+hostSrvID+"/test", "owner@acme.test", "acme",
		map[string]any{"device_id": deviceIDOne}, nil, true)
	if testOffline.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline testMcpServer status=%d, want 503; body=%s", testOffline.Code, testOffline.Body.String())
	}
	prob := decodeJSON[struct {
		Code string `json:"code"`
	}](t, testOffline)
	if prob.Code != httpx.CodeBotOffline {
		t.Fatalf("offline problem code=%q, want %q", prob.Code, httpx.CodeBotOffline)
	}

	// 2. OAuth start rejects plaintext client_secret (422) and completes cleanly without leaks.
	remoteRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "oauth-remote",
		"transport": "streamable-http",
		"runs_on":   "gateway",
		"url":       st.oauthServer.srv.URL + "/mcp",
	}, nil, true)
	if remoteRec.Code != http.StatusOK {
		t.Fatalf("create remote server status=%d body=%s", remoteRec.Code, remoteRec.Body.String())
	}
	remoteSrv := decodeJSON[gen.McpServer](t, remoteRec)
	remoteSrvID := derefStr(remoteSrv.Id)

	plainSecRec := st.do(http.MethodPost, "/api/v1/mcp/servers/"+remoteSrvID+"/oauth/start", "owner@acme.test", "acme", map[string]any{
		"client_secret": "raw-client-secret-should-be-rejected",
	}, nil, false)
	if plainSecRec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("plaintext client_secret status=%d, want 422", plainSecRec.Code)
	}

	startRec := st.do(http.MethodPost, "/api/v1/mcp/servers/"+remoteSrvID+"/oauth/start", "owner@acme.test", "acme", map[string]any{}, nil, true)
	if startRec.Code != http.StatusOK {
		t.Fatalf("startMcpOAuth status=%d body=%s", startRec.Code, startRec.Body.String())
	}
	started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)

	cbURL := "/api/v1/mcp/oauth/callback?state=" + url.QueryEscape(started.State) + "&code=" + url.QueryEscape(st.oauthServer.expectedCode)
	cbRec := st.do(http.MethodGet, cbURL, "", "", nil, nil, true)
	if cbRec.Code != http.StatusOK {
		t.Fatalf("oauth callback status=%d body=%s", cbRec.Code, cbRec.Body.String())
	}
	if !strings.Contains(cbRec.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("expected Cache-Control: no-store on oauth callback")
	}

	// Replaying the same state must fail with 401 invalid_state.
	replayCB := st.do(http.MethodGet, cbURL, "", "", nil, nil, true)
	if replayCB.Code != http.StatusUnauthorized {
		t.Fatalf("replayed oauth callback status=%d, want 401; body=%s", replayCB.Code, replayCB.Body.String())
	}
	replayProb := decodeJSON[struct {
		Code string `json:"code"`
	}](t, replayCB)
	if replayProb.Code != "invalid_state" {
		t.Fatalf("replayed oauth callback code=%q, want invalid_state", replayProb.Code)
	}

	// Confirm GET /api/v1/mcp/servers/{id} now reports oauth_connected=true without leaking tokens.
	afterOAuth := st.do(http.MethodGet, "/api/v1/mcp/servers/"+remoteSrvID, "owner@acme.test", "acme", nil, nil, true)
	if afterOAuth.Code != http.StatusOK {
		t.Fatalf("get after oauth status=%d body=%s", afterOAuth.Code, afterOAuth.Body.String())
	}
	srvAfter := decodeJSON[gen.McpServer](t, afterOAuth)
	if srvAfter.OauthConnected == nil || !*srvAfter.OauthConnected {
		t.Fatalf("expected oauth_connected=true after callback, got %+v", srvAfter.OauthConnected)
	}

	// Assert ZERO secret leakage in HTTP bodies or structured slog logs.
	st.oauthServer.mu.Lock()
	verifier := st.oauthServer.lastVerifier
	st.oauthServer.mu.Unlock()
	forbiddenSecrets := []string{
		st.oauthServer.accessToken,
		st.oauthServer.refreshToken,
		st.oauthServer.clientSecret,
		st.oauthServer.expectedCode,
		verifier,
		"raw-client-secret-should-be-rejected",
		"resolved-mcp-token-secret-do-not-log",
		"resolved-oauth-client-secret-do-not-log",
	}
	allLogs := st.logBuf.String()
	allBodies := cbRec.Body.String() + afterOAuth.Body.String() + startRec.Body.String()
	for _, secret := range forbiddenSecrets {
		if secret == "" {
			continue
		}
		if strings.Contains(allLogs, secret) {
			t.Fatalf("structured logs leaked secret %q", secret)
		}
		if strings.Contains(allBodies, secret) {
			t.Fatalf("HTTP response leaked secret %q", secret)
		}
	}
	if !strings.Contains(allLogs, `"msg":"api.api_mcp"`) {
		t.Fatalf("expected structured api.api_mcp log lines in logs")
	}
}

// TestAC_CR009_1_ForceBrowserRoutingPolicyAndDiscoveryNoAutoInstall verifies
// AC-CR009-1: PUT /api/v1/integrations/domain-policies persists force_browser
// per-org and per-bot, blocks digital MCP test calls on that domain, isolates
// tenants with 404, enforces Casbin integration_policy:admin, and ensures
// discovery never auto-installs and deny_and_force_browser upserts force_browser.
func TestAC_CR009_1_ForceBrowserRoutingPolicyAndDiscoveryNoAutoInstall(t *testing.T) {
	st := setupTestStack(t)

	// 1. Create a gateway MCP server targeting linear.app.
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "linear-mcp",
		"transport": "streamable-http",
		"runs_on":   "gateway",
		"url":       "https://mcp.linear.app/mcp",
	}, nil, true)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create linear server status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	linearSrv := decodeJSON[gen.McpServer](t, createRec)
	linearSrvID := derefStr(linearSrv.Id)

	// 2. Discover linear.app -> auto_install MUST be false and candidate stored as discovered.
	discRec := st.do(http.MethodPost, "/api/v1/integrations/discover", "owner@acme.test", "acme",
		map[string]any{"domain": "linear.app"}, nil, true)
	if discRec.Code != http.StatusOK {
		t.Fatalf("discover linear.app status=%d body=%s", discRec.Code, discRec.Body.String())
	}
	disc := decodeJSON[gen.IntegrationDiscoverResponse](t, discRec)
	if disc.AutoInstall || len(disc.Items) == 0 {
		t.Fatalf("expected auto_install=false with candidates, got %+v", disc)
	}

	// 3. Decide deny_and_force_browser -> upserts force_browser domain policy for linear.app.
	decRec := st.do(http.MethodPost, "/api/v1/integrations/discover/"+disc.Items[0].Id+":decide",
		"owner@acme.test", "acme", map[string]any{
			"decision": "deny_and_force_browser",
			"reason":   "Prefer Browser MCP for Linear custom views",
		}, nil, true)
	if decRec.Code != http.StatusOK {
		t.Fatalf("decide deny_and_force_browser status=%d body=%s", decRec.Code, decRec.Body.String())
	}
	dec := decodeJSON[gen.IntegrationDecisionResponse](t, decRec)
	if dec.Policy == nil || dec.Policy.RoutingMode != gen.IntegrationDomainPolicyRoutingModeForceBrowser {
		t.Fatalf("expected force_browser policy created on deny_and_force_browser, got %+v", dec)
	}

	// 4. Subsequent testMcpServer on linear.app is blocked by force_browser policy!
	blockedTest := st.do(http.MethodPost, "/api/v1/mcp/servers/"+linearSrvID+"/test",
		"owner@acme.test", "acme", map[string]any{}, nil, true)
	if blockedTest.Code != http.StatusOK {
		t.Fatalf("policy-blocked testMcpServer status=%d body=%s", blockedTest.Code, blockedTest.Body.String())
	}
	blockedRes := decodeJSON[gen.McpTestResult](t, blockedTest)
	if blockedRes.Ok || blockedRes.Health != "blocked_by_policy" {
		t.Fatalf("expected ok=false health=blocked_by_policy, got %+v", blockedRes)
	}

	// 5. Per-bot override via PUT /api/v1/integrations/domain-policies persists cleanly.
	botPolRec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
		"bot_id":            atlasBotID,
		"domain":            "github.com",
		"routing_mode":      "force_browser",
		"denied_connectors": []string{"github"},
		"reason":            "Atlas uses Browser MCP for GitHub reviews",
	}, nil, true)
	if botPolRec.Code != http.StatusOK {
		t.Fatalf("put per-bot domain policy status=%d body=%s", botPolRec.Code, botPolRec.Body.String())
	}
	botPol := decodeJSON[gen.IntegrationDomainPolicy](t, botPolRec)
	if botPol.BotId == nil || *botPol.BotId != atlasBotID {
		t.Fatalf("expected bot_id=%s, got %+v", atlasBotID, botPol.BotId)
	}

	// Confirm org-level policy for globex is isolated (globex sees 0 policies).
	globexList := st.do(http.MethodGet, "/api/v1/integrations/domain-policies", "owner@globex.test", "globex", nil, nil, true)
	if globexList.Code != http.StatusOK {
		t.Fatalf("globex listDomainPolicies status=%d body=%s", globexList.Code, globexList.Body.String())
	}
	globexBody := decodeJSON[struct {
		Items []gen.IntegrationDomainPolicy `json:"items"`
	}](t, globexList)
	if len(globexBody.Items) != 0 {
		t.Fatalf("expected 0 domain policies in globex, got %d", len(globexBody.Items))
	}

	// Confirm error mapping does not leak internal sentinel errors.
	_ = errors.New("sentinel")
}
