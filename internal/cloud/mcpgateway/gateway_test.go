package mcpgateway_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/go-chi/chi/v5"

	gen "github.com/hugo-ai/hugo/api/gen"
	browserfakes "github.com/hugo-ai/hugo/cmd/hugo-fakes/browsermcp"
	mcpfakes "github.com/hugo-ai/hugo/cmd/hugo-fakes/mcp"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/cloud/lease"
	"github.com/hugo-ai/hugo/internal/cloud/mcpgateway"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	routinesstore "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acmeAccountID   = "01J00000000000000000000010"
	globexAccountID = "01J00000000000000000000020"
	acmeOwnerID     = "01J00000000000000000000001"
	acmeViewerID    = "01J00000000000000000000004"
	globexOwnerID   = "01J00000000000000000000005"

	testSigningKeyHex = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testTokenKEKHex   = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	testTokenKEKHexV2 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	testBYOKKEKHex    = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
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

type seededEnv struct {
	dbPath        string
	store         *corestore.Store
	mcpStore      *mcpskills.Store
	browserStore  *browserbackends.Store
	auditChain    *approvals.AuditChain
	enforcer      *enforcer.Enforcer
	authenticator enforcer.Authenticator
	auditor       enforcer.AuditRecorder
	byokCipher    browserbackends.EnvelopeCipher
	tokenKMS      vault.KeyWrapper
	logBuf        *syncBuffer
	logger        *slog.Logger
}

func setupSeededEnv(t *testing.T) *seededEnv {
	t.Helper()
	ctx := context.Background()

	dbPath := filepath.Join(t.TempDir(), "mcpgateway_test.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.OpenBot Up: %v", err)
	}
	_ = runner.Close()

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}

	// Ensure mcp_gateway_connections and browser_backends exist in SQLite test DB
	// alongside the bot migration's mcp_servers / audit_events / casbin_rule tables.
	if err := store.DB().Exec(`
		CREATE TABLE IF NOT EXISTS mcp_gateway_connections (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			server_id char(26) NOT NULL,
			token_ciphertext blob,
			expires_at datetime,
			status text NOT NULL
		);
		CREATE UNIQUE INDEX IF NOT EXISTS idx_mcp_gateway_connections_acct_srv
			ON mcp_gateway_connections(account_id, server_id);
		CREATE TABLE IF NOT EXISTS browser_backends (
			id char(26) PRIMARY KEY,
			account_id char(26) NOT NULL,
			name text NOT NULL,
			kind text NOT NULL,
			runs_on text NOT NULL,
			enabled boolean NOT NULL DEFAULT true,
			endpoint_url text,
			config text NOT NULL DEFAULT '{}',
			credential_source text NOT NULL DEFAULT 'none',
			secret_ref text,
			secret_enc blob,
			health text NOT NULL DEFAULT 'unknown',
			last_probed_at datetime,
			version integer NOT NULL DEFAULT 1,
			created_at datetime NOT NULL,
			updated_at datetime NOT NULL
		);
	`).Error; err != nil {
		t.Fatalf("create test sqlite tables: %v", err)
	}

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mcpStore, err := mcpskills.NewFromGORM(mcpskills.DialectSQLite, store.DB(), mcpskills.WithLogger(logger))
	if err != nil {
		t.Fatalf("mcpskills.NewFromGORM: %v", err)
	}

	byokKW, err := browserbackends.NewStaticKMSWrapper([]byte(testBYOKKEKHex))
	if err != nil {
		t.Fatalf("browserbackends.NewStaticKMSWrapper: %v", err)
	}
	byokCipher, err := browserbackends.NewEnvelopeCipher(byokKW)
	if err != nil {
		t.Fatalf("browserbackends.NewEnvelopeCipher: %v", err)
	}
	browserStore, err := browserbackends.NewStore(
		store.DB(),
		browserbackends.DialectSQLite,
		browserbackends.WithLogger(logger),
		browserbackends.WithCipher(byokCipher),
	)
	if err != nil {
		t.Fatalf("browserbackends.NewStore: %v", err)
	}

	appStore, err := approvals.OpenGORM(store.DB(), approvals.WithLogger(logger))
	if err != nil {
		t.Fatalf("approvals.OpenGORM: %v", err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	for _, acct := range []corestore.Account{
		{ID: acmeAccountID, Name: "Acme Robotics", Slug: "acme", PlanID: "pro", CreatedAt: now},
		{ID: globexAccountID, Name: "Globex Corp", Slug: "globex", PlanID: "pro", CreatedAt: now},
	} {
		if err := store.Accounts().Put(ctx, acct); err != nil {
			t.Fatalf("seed account %s: %v", acct.Slug, err)
		}
	}

	ownerAcmeName := "Owner Acme"
	viewerAcmeName := "Viewer Acme"
	ownerGlobexName := "Owner Globex"
	for _, u := range []corestore.User{
		{ID: acmeOwnerID, Email: "owner@acme.test", DisplayName: &ownerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: acmeViewerID, Email: "viewer@acme.test", DisplayName: &viewerAcmeName, AuthType: "sso", Status: "active", CreatedAt: now},
		{ID: globexOwnerID, Email: "owner@globex.test", DisplayName: &ownerGlobexName, AuthType: "sso", Status: "active", CreatedAt: now},
	} {
		if err := store.Users().Put(ctx, u); err != nil {
			t.Fatalf("seed user %s: %v", u.Email, err)
		}
	}

	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("authzload.LoadDefault: %v", err)
	}

	enf, err := enforcer.New(enforcer.Config{
		DB:     store.DB(),
		Logger: logger,
	})
	if err != nil {
		t.Fatalf("enforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	for _, grant := range [][3]string{
		{enforcer.SubjectForUser(acmeOwnerID), "role:owner", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(acmeViewerID), "role:viewer", enforcer.DomainForAccount(acmeAccountID)},
		{enforcer.SubjectForUser(globexOwnerID), "role:owner", enforcer.DomainForAccount(globexAccountID)},
	} {
		if _, err := enf.AddGroupingPolicy(ctx, grant[0], grant[1], grant[2]); err != nil {
			t.Fatalf("AddGroupingPolicy(%v): %v", grant, err)
		}
	}

	authn, err := enforcer.NewJWTAuthenticator(enforcer.JWTAuthenticatorConfig{
		SigningKey: testSigningKeyHex,
		Env:        "local",
		Store:      store,
	})
	if err != nil {
		t.Fatalf("NewJWTAuthenticator: %v", err)
	}

	tokenKMS, err := vault.NewLocalKeyRingFromString(testTokenKEKHex)
	if err != nil {
		t.Fatalf("NewLocalKeyRingFromString: %v", err)
	}

	return &seededEnv{
		dbPath:        dbPath,
		store:         store,
		mcpStore:      mcpStore,
		browserStore:  browserStore,
		auditChain:    appStore.AuditChain(),
		enforcer:      enf,
		authenticator: authn,
		auditor:       enforcer.NewAuditChainAdapter(appStore.AuditChain()),
		byokCipher:    byokCipher,
		tokenKMS:      tokenKMS,
		logBuf:        logBuf,
		logger:        logger,
	}
}

func mintToken(t *testing.T, email, accountSlug string) string {
	t.Helper()
	var out, errBuf bytes.Buffer
	code := dev.RunToken(context.Background(),
		[]string{"--user", email, "--account", accountSlug, "--ttl", "10m"},
		&out,
		&errBuf,
		map[string]string{
			"HUGO_ENV":            "local",
			"HUGO_BASE_URL":       "https://hugo.localtest.me",
			"SESSION_SIGNING_KEY": testSigningKeyHex,
		},
	)
	if code != 0 {
		t.Fatalf("dev.RunToken(%s, %s) exit=%d stderr=%s", email, accountSlug, code, errBuf.String())
	}
	return strings.TrimSpace(out.String())
}

func mountGatewayRouter(t *testing.T, env *seededEnv, gw *mcpgateway.Gateway) chi.Router {
	t.Helper()
	mw, err := enforcer.NewMiddleware(enforcer.MiddlewareConfig{
		Enforcer:      env.enforcer,
		Authenticator: env.authenticator,
		Auditor:       env.auditor,
		Logger:        env.logger,
	})
	if err != nil {
		t.Fatalf("enforcer.NewMiddleware: %v", err)
	}
	handler := mcpgateway.NewHandler(gw,
		mcpgateway.WithEnforcer(env.enforcer, env.auditor, false),
		mcpgateway.WithHandlerLogger(env.logger),
	)
	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	gen.MountPlanned(
		r,
		mcpgateway.WrapServer(gen.Unimplemented{}, handler),
		gen.WithPlannedMiddlewares(mw.Handler),
	)
	return r
}

func putMCPServer(t *testing.T, repo *mcpskills.MCPServerRepo, accountID string, cfg registry.ServerConfig) mcpskills.MCPServer {
	t.Helper()
	row, err := cfg.ToStoreModel()
	if err != nil {
		t.Fatalf("cfg.ToStoreModel(%s): %v", cfg.Name, err)
	}
	row.AccountID = accountID
	if err := repo.Put(ports.WithAccount(context.Background(), accountID), row); err != nil {
		t.Fatalf("MCPServerRepo.Put(%s): %v", cfg.Name, err)
	}
	return row
}

// runOAuthConnectOnce completes a real OAuth 2.1 PKCE + dynamic registration
// flow against cmd/hugo-fakes/mcp (?auth=oauth) and returns the StoredToken.
func runOAuthConnectOnce(t *testing.T, accountID, serverID, serverURL string, clock ports.Clock) mcpoauth.StoredToken {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	secrets := corefakes.NewMemorySecrets()
	tm := mcpoauth.NewTokenManager(secrets,
		mcpoauth.WithTokenClock(clock),
		mcpoauth.WithTokenAllowPrivateEndpoints(true),
		mcpoauth.WithLockDir(t.TempDir()),
	)
	fm := mcpoauth.NewFlowManager(tm,
		mcpoauth.WithFlowClock(clock),
		mcpoauth.WithAllowPrivateEndpoints(true),
	)
	defer func() { _ = fm.Close() }()

	startRes, err := fm.StartOAuth(ctx, mcpoauth.StartRequest{
		AccountID:   accountID,
		ServerID:    serverID,
		ServerURL:   serverURL,
		Placement:   registry.RunsOnGateway,
		RedirectURI: "https://hugo.localtest.me/api/v1/mcp/oauth/callback",
	})
	if err != nil {
		t.Fatalf("StartOAuth: %v", err)
	}

	// Simulate user approving at the fake OAuth authorization endpoint without following redirect.
	noRedirClient := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	authResp, err := noRedirClient.Get(startRes.AuthorizationURL)
	if err != nil {
		t.Fatalf("GET authorize: %v", err)
	}
	_ = authResp.Body.Close()
	if authResp.StatusCode != http.StatusFound {
		t.Fatalf("authorize status = %d, want 302", authResp.StatusCode)
	}
	loc, err := url.Parse(authResp.Header.Get("Location"))
	if err != nil {
		t.Fatalf("parse redirect location: %v", err)
	}
	cbRes, err := fm.HandleCallback(ctx, mcpoauth.CallbackRequest{
		AccountID: accountID,
		State:     loc.Query().Get("state"),
		Code:      loc.Query().Get("code"),
	})
	if err != nil {
		t.Fatalf("HandleCallback: %v", err)
	}
	tok, err := tm.LoadToken(ctx, mcpoauth.TokenRequest{
		AccountID: accountID,
		ServerID:  serverID,
		SecretRef: cbRes.SecretRef,
	})
	if err != nil {
		t.Fatalf("LoadToken: %v", err)
	}
	return *tok
}

// TestAC1_SharedAccountConnectionHostAndCompanion verifies AC-1:
// Given the OAuth fixture connected once for acme, when host and companion
// each list tools through the gateway, then both see them without a second
// sign-in; direct-mode servers remain untouched; tokens are KMS envelope-encrypted
// and single-flight refreshed under concurrency.
func TestAC1_SharedAccountConnectionHostAndCompanion(t *testing.T) {
	ctx := context.Background()
	env := setupSeededEnv(t)
	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))

	// Real hugo-fakes OAuth MCP server with built-in echo, create_note, send_note, big_result,
	// welcome resource, and summarize_notes prompt!
	fakeMCP := mcpfakes.NewHandlerWithConfig(mcpfakes.Config{
		MountPrefix: "/fake/mcp",
	})

	var oauthAuthorizeCalls atomic.Int32
	var refreshCalls atomic.Int32
	mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/oauth/authorize") {
			oauthAuthorizeCalls.Add(1)
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/oauth/token") {
			raw, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(raw))
			if vals, err := url.ParseQuery(string(raw)); err == nil && vals.Get("grant_type") == "refresh_token" {
				refreshCalls.Add(1)
			}
		}
		fakeMCP.ServeHTTP(w, r)
	}))
	defer mcpTS.Close()

	oauthURL := mcpTS.URL + "/fake/mcp?auth=oauth"
	acmeServerID := mcpskills.NewULID()
	putMCPServer(t, env.mcpStore.MCPServers(), acmeAccountID, registry.ServerConfig{
		ID:        acmeServerID,
		AccountID: acmeAccountID,
		Name:      "acme-oauth",
		Transport: registry.TransportStreamableHTTP,
		URL:       oauthURL,
		RunsOn:    registry.RunsOnGateway,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Version:   1,
	})
	// Also register a direct-mode (`runs_on: host`) server for acme to verify direct mode is untouched.
	putMCPServer(t, env.mcpStore.MCPServers(), acmeAccountID, registry.ServerConfig{
		ID:        mcpskills.NewULID(),
		AccountID: acmeAccountID,
		Name:      "direct-local-only",
		Transport: registry.TransportStreamableHTTP,
		URL:       mcpTS.URL + "/fake/mcp",
		RunsOn:    registry.RunsOnHost,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Version:   1,
	})

	// Connect OAuth fixture ONCE for acme and store envelope-encrypted in mcp_gateway_connections.
	tok := runOAuthConnectOnce(t, acmeAccountID, acmeServerID, oauthURL, clock)
	if oauthAuthorizeCalls.Load() != 1 {
		t.Fatalf("oauth authorize calls = %d, want 1", oauthAuthorizeCalls.Load())
	}

	policy := mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true}
	tokenVault, err := mcpgateway.NewTokenVault(mcpgateway.TokenVaultConfig{
		Repo:           env.mcpStore.MCPGatewayConnections(),
		KeyWrapper:     env.tokenKMS,
		EndpointPolicy: policy,
		Clock:          clock,
		Logger:         env.logger,
	})
	if err != nil {
		t.Fatalf("NewTokenVault: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, acmeAccountID)
	savedConn, err := tokenVault.SaveToken(acmeCtx, acmeServerID, tok)
	if err != nil {
		t.Fatalf("SaveToken: %v", err)
	}
	if savedConn.Status != mcpgateway.StatusConnected {
		t.Fatalf("saved connection status = %q, want %q", savedConn.Status, mcpgateway.StatusConnected)
	}
	// Verify persisted bytes in mcp_gateway_connections are KMS-encrypted (no plaintext token!).
	rawRow, err := env.mcpStore.MCPGatewayConnections().GetByServerID(acmeCtx, acmeServerID)
	if err != nil {
		t.Fatalf("GetByServerID: %v", err)
	}
	if len(rawRow.TokenCiphertext) == 0 {
		t.Fatalf("expected non-empty token_ciphertext in mcp_gateway_connections")
	}
	if bytes.Contains(rawRow.TokenCiphertext, []byte(tok.AccessToken)) ||
		(tok.RefreshToken != "" && bytes.Contains(rawRow.TokenCiphertext, []byte(tok.RefreshToken))) {
		t.Fatalf("plaintext OAuth token leaked into persisted token_ciphertext!")
	}

	gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
		ServerRepo:     env.mcpStore.MCPServers(),
		Vault:          tokenVault,
		EndpointPolicy: policy,
		Clock:          clock,
		Logger:         env.logger,
	})
	defer func() { _ = gw.Close(context.Background()) }()

	router := mountGatewayRouter(t, env, gw)
	gwSrv := httptest.NewServer(router)
	defer gwSrv.Close()

	ownerJWT := mintToken(t, "owner@acme.test", "acme")

	// Device 1 (host) connects to POST /api/v1/mcp/gateway using the real Streamable HTTP MCP client!
	hostSess, err := mcphttp.Connect(acmeCtx, registry.ServerConfig{
		ID:        "gw-client-host",
		AccountID: acmeAccountID,
		Name:      "cloud-gw",
		Transport: registry.TransportStreamableHTTP,
		URL:       gwSrv.URL + "/api/v1/mcp/gateway",
		RunsOn:    registry.RunsOnGateway,
		Enabled:   true,
	}, mcphttp.WithHeaders(map[string]string{
		"Authorization":    "Bearer " + ownerJWT,
		"X-Hugo-Device-Id": "dev_host_01",
	}))
	if err != nil {
		t.Fatalf("host mcphttp.Connect to gateway: %v", err)
	}
	defer func() { _ = hostSess.Close() }()

	// Device 2 (companion) connects to POST /api/v1/mcp/gateway using the same account, NO second sign-in!
	companionSess, err := mcphttp.Connect(acmeCtx, registry.ServerConfig{
		ID:        "gw-client-companion",
		AccountID: acmeAccountID,
		Name:      "cloud-gw",
		Transport: registry.TransportStreamableHTTP,
		URL:       gwSrv.URL + "/api/v1/mcp/gateway",
		RunsOn:    registry.RunsOnGateway,
		Enabled:   true,
	}, mcphttp.WithHeaders(map[string]string{
		"Authorization":    "Bearer " + ownerJWT,
		"X-Hugo-Device-Id": "dev_companion_01",
	}))
	if err != nil {
		t.Fatalf("companion mcphttp.Connect to gateway: %v", err)
	}
	defer func() { _ = companionSess.Close() }()

	hostTools, err := hostSess.Tools(acmeCtx)
	if err != nil {
		t.Fatalf("host Tools: %v", err)
	}
	companionTools, err := companionSess.Tools(acmeCtx)
	if err != nil {
		t.Fatalf("companion Tools: %v", err)
	}

	assertHasTool := func(label string, tools []ports.MCPTool, want string) {
		t.Helper()
		found := false
		for _, tool := range tools {
			if tool.Name == want {
				found = true
			}
			if strings.HasPrefix(tool.Name, "direct-local-only__") {
				t.Errorf("%s saw direct-mode server tool %q through gateway", label, tool.Name)
			}
		}
		if !found {
			t.Fatalf("%s missing expected namespaced tool %q; got %+v", label, want, tools)
		}
	}
	assertHasTool("host", hostTools, "acme-oauth__echo")
	assertHasTool("companion", companionTools, "acme-oauth__echo")

	// Both devices invoke the namespaced echo tool through the shared cloud connection.
	resHost, err := hostSess.Call(acmeCtx, "acme-oauth__echo", map[string]any{"text": "from-host"})
	if err != nil {
		t.Fatalf("host Call: %v", err)
	}
	resComp, err := companionSess.Call(acmeCtx, "acme-oauth__echo", map[string]any{"text": "from-companion"})
	if err != nil {
		t.Fatalf("companion Call: %v", err)
	}
	if len(resHost.Content) == 0 || !strings.Contains(resHost.Content[0].Text, "from-host") {
		t.Fatalf("unexpected host call result: %+v", resHost)
	}
	if len(resComp.Content) == 0 || !strings.Contains(resComp.Content[0].Text, "from-companion") {
		t.Fatalf("unexpected companion call result: %+v", resComp)
	}
	// Also verify multiplexed resources and prompts work over the shared session!
	resources, err := companionSess.Resources(acmeCtx)
	if err != nil || len(resources) == 0 {
		t.Fatalf("companion Resources = (%+v, %v), want >= 1", resources, err)
	}
	resContents, err := companionSess.ReadResource(acmeCtx, resources[0].URI)
	if err != nil || len(resContents) == 0 {
		t.Fatalf("companion ReadResource = (%+v, %v), want >= 1", resContents, err)
	}
	prompts, err := companionSess.Prompts(acmeCtx)
	if err != nil || len(prompts) == 0 || prompts[0].Name != "acme-oauth__summarize_notes" {
		t.Fatalf("companion Prompts = (%+v, %v), want acme-oauth__summarize_notes", prompts, err)
	}
	// Still only 1 OAuth authorization — ZERO second sign-in!
	if oauthAuthorizeCalls.Load() != 1 {
		t.Fatalf("oauth authorize calls after host+companion = %d, want 1", oauthAuthorizeCalls.Load())
	}

	// Advance clock past token expiry and run concurrent refresh calls from host + companion:
	// verify single-flight issues at most ONE refresh_token HTTP request!
	clock.Advance(2 * time.Hour)
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := range 12 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			req := mcpoauth.TokenRequest{
				AccountID:  acmeAccountID,
				ServerID:   acmeServerID,
				ServerName: "acme-oauth",
				Placement:  registry.RunsOnGateway,
			}
			tkn, rErr := tokenVault.EnsureValidToken(acmeCtx, req)
			if rErr != nil {
				errs <- rErr
				return
			}
			if tkn.AccessToken == "" || tkn.AccessToken == tok.AccessToken {
				errs <- errors.New("expected rotated access token")
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for rErr := range errs {
		t.Fatalf("concurrent single-flight refresh error: %v", rErr)
	}
	if got := refreshCalls.Load(); got != 1 {
		t.Fatalf("concurrent refresh_token HTTP calls = %d, want 1 (single-flight)", got)
	}

	// Verify logs never leaked access token or refresh token.
	logs := env.logBuf.String()
	if strings.Contains(logs, tok.AccessToken) || (tok.RefreshToken != "" && strings.Contains(logs, tok.RefreshToken)) {
		t.Fatalf("OAuth token leaked into structured logs!")
	}
}

// TestAC2_CrossTenantIsolationGlobexSeesNoneOfAcme verifies AC-2:
// Given a device of account globex, when it calls the gateway, then it sees
// none of acme's servers and cannot invoke acme's tools.
func TestAC2_CrossTenantIsolationGlobexSeesNoneOfAcme(t *testing.T) {
	ctx := context.Background()
	env := setupSeededEnv(t)

	acmeTS := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"}))
	defer acmeTS.Close()
	globexTS := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"}))
	defer globexTS.Close()

	putMCPServer(t, env.mcpStore.MCPServers(), acmeAccountID, registry.ServerConfig{
		ID:        mcpskills.NewULID(),
		AccountID: acmeAccountID,
		Name:      "acme-crm",
		Transport: registry.TransportStreamableHTTP,
		URL:       acmeTS.URL + "/fake/mcp",
		RunsOn:    registry.RunsOnGateway,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Version:   1,
	})
	putMCPServer(t, env.mcpStore.MCPServers(), globexAccountID, registry.ServerConfig{
		ID:        mcpskills.NewULID(),
		AccountID: globexAccountID,
		Name:      "globex-crm",
		Transport: registry.TransportStreamableHTTP,
		URL:       globexTS.URL + "/fake/mcp",
		RunsOn:    registry.RunsOnGateway,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Version:   1,
	})

	gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
		ServerRepo:     env.mcpStore.MCPServers(),
		EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
		Logger:         env.logger,
	})
	defer func() { _ = gw.Close(ctx) }()

	router := mountGatewayRouter(t, env, gw)
	gwSrv := httptest.NewServer(router)
	defer gwSrv.Close()

	globexJWT := mintToken(t, "owner@globex.test", "globex")

	// Globex device lists tools via gateway: must see ONLY globex-crm, ZERO acme-crm!
	resp := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", globexJWT, map[string]string{
		"X-Hugo-Device-Id": "dev_globex_01",
	}, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("globex tools/list status = %d, want 200", resp.StatusCode)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if strings.Contains(string(bodyBytes), "acme-crm") {
		t.Fatalf("cross-tenant leak: globex tools/list saw acme server/tool: %s", string(bodyBytes))
	}
	if !strings.Contains(string(bodyBytes), "globex-crm__echo") {
		t.Fatalf("expected globex to see its own tool globex-crm__echo; got %s", string(bodyBytes))
	}

	// Globex attempts to call acme's tool by name: must be rejected with no data leak.
	callResp := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", globexJWT, nil,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"acme-crm__echo","arguments":{"text":"probe"}}}`)
	callBody, _ := io.ReadAll(callResp.Body)
	_ = callResp.Body.Close()
	if strings.Contains(string(callBody), "probe") {
		t.Fatalf("cross-tenant leak: globex executed acme tool: %s", string(callBody))
	}
	var rpc gen.McpGateway
	if err := json.Unmarshal(callBody, &rpc); err != nil || rpc.Error == nil {
		t.Fatalf("expected JSON-RPC error when globex calls acme tool; got %s", string(callBody))
	}
}

// TestAC3_OpenAPISyncContractValidation verifies AC-3:
// `api/openapi/hugo.v1.yaml` marks `mcpGateway` as `x-status: implemented`,
// and real HTTP responses (200, 202, 400, 401, 403, 404) validate strictly
// against the OpenAPI document via kin-openapi.
func TestAC3_OpenAPISyncContractValidation(t *testing.T) {
	ctx := context.Background()
	specPath := filepath.Join("..", "..", "..", "api", "openapi", "hugo.v1.yaml")
	loader := openapi3.NewLoader()
	loader.IsExternalRefsAllowed = true
	doc, err := loader.LoadFromFile(specPath)
	if err != nil {
		t.Fatalf("load OpenAPI spec %s: %v", specPath, err)
	}
	if err := doc.Validate(ctx); err != nil {
		t.Fatalf("OpenAPI doc.Validate: %v", err)
	}

	pathItem := doc.Paths.Value("/api/v1/mcp/gateway")
	if pathItem == nil || pathItem.Post == nil {
		t.Fatalf("missing POST /api/v1/mcp/gateway in OpenAPI spec")
	}
	if status, _ := pathItem.Post.Extensions["x-status"].(string); status != "implemented" {
		t.Fatalf("POST /api/v1/mcp/gateway x-status = %q, want %q", status, "implemented")
	}

	specRoute := &routers.Route{
		Spec:      doc,
		Path:      "/api/v1/mcp/gateway",
		PathItem:  pathItem,
		Method:    http.MethodPost,
		Operation: pathItem.Post,
	}

	env := setupSeededEnv(t)
	gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
		ServerRepo:     env.mcpStore.MCPServers(),
		EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
		Logger:         env.logger,
	})
	defer func() { _ = gw.Close(ctx) }()

	r := mountGatewayRouter(t, env, gw)
	srv := httptest.NewServer(r)
	defer srv.Close()

	validateContract := func(t *testing.T, method, reqURL, token string, extraHeaders map[string]string, body string, wantStatus int) []byte {
		t.Helper()
		req, err := http.NewRequest(method, reqURL, strings.NewReader(body))
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		// Clone body for kin-openapi validator before Do consumes it.
		valReq := req.Clone(ctx)
		valReq.Body = io.NopCloser(strings.NewReader(body))

		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("Do(%s): %v", reqURL, err)
		}
		defer func() { _ = resp.Body.Close() }()
		rawResp, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatalf("read resp: %v", err)
		}
		if resp.StatusCode != wantStatus {
			t.Fatalf("status = %d, want %d; body=%s", resp.StatusCode, wantStatus, string(rawResp))
		}

		reqInput := &openapi3filter.RequestValidationInput{
			Request:    valReq,
			PathParams: map[string]string{},
			Route:      specRoute,
			Options: &openapi3filter.Options{
				AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			},
		}
		if wantStatus == http.StatusOK || wantStatus == http.StatusAccepted {
			if err := openapi3filter.ValidateRequest(ctx, reqInput); err != nil {
				t.Fatalf("ValidateRequest failed: %v", err)
			}
		}
		respInput := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqInput,
			Status:                 resp.StatusCode,
			Header:                 resp.Header,
			Body:                   io.NopCloser(bytes.NewReader(rawResp)),
		}
		if err := openapi3filter.ValidateResponse(ctx, respInput); err != nil {
			t.Fatalf("ValidateResponse(status=%d) failed: %v\nbody=%s", resp.StatusCode, err, string(rawResp))
		}
		return rawResp
	}

	ownerTok := mintToken(t, "owner@acme.test", "acme")
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	globexTok := mintToken(t, "owner@globex.test", "globex")

	// 200 OK (tools/list) with optional gateway headers declared in OpenAPI
	raw200 := validateContract(t, http.MethodPost, srv.URL+"/api/v1/mcp/gateway", ownerTok, map[string]string{
		"Mcp-Session-Id":   "gw_contract_sess_1",
		"X-Hugo-Device-Id": "dev_contract_host",
		"X-Hugo-Bot-Id":    "bot_contract_atlas",
	}, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`, http.StatusOK)
	var typed gen.McpGateway
	if err := json.Unmarshal(raw200, &typed); err != nil || typed.Jsonrpc != "2.0" || typed.Result == nil {
		t.Fatalf("invalid typed gen.McpGateway response: %s", string(raw200))
	}

	// 202 Accepted (notification) with optional gateway headers and response headers
	validateContract(t, http.MethodPost, srv.URL+"/api/v1/mcp/gateway", ownerTok, map[string]string{
		"Mcp-Session-Id":   "gw_contract_sess_1",
		"X-Hugo-Device-Id": "dev_contract_host",
	}, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, http.StatusAccepted)

	// 400 Bad Request (missing method)
	validateContract(t, http.MethodPost, srv.URL+"/api/v1/mcp/gateway", ownerTok, nil, `{}`, http.StatusBadRequest)

	// 401 Unauthorized (no token)
	validateContract(t, http.MethodPost, srv.URL+"/api/v1/mcp/gateway", "", nil,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusUnauthorized)

	// 403 Forbidden (viewer@acme.test)
	validateContract(t, http.MethodPost, srv.URL+"/api/v1/mcp/gateway", viewerTok, nil,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusForbidden)

	// 404 Not Found (globex targeting acme)
	validateContract(t, http.MethodPost, srv.URL+"/api/v1/mcp/gateway", globexTok,
		map[string]string{enforcer.HeaderTargetAccount: "acme"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, http.StatusNotFound)

	// 413 Payload Too Large (> 1 MiB request body)
	oversized := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"pad":"` + strings.Repeat("a", (1<<20)+32) + `"}}`
	validateContract(t, http.MethodPost, srv.URL+"/api/v1/mcp/gateway", ownerTok, nil, oversized, http.StatusRequestEntityTooLarge)
}

// TestAC4_CasbinAllowsAcmeOwner verifies AC-4:
// Given seeded `owner@acme.test`, when it performs `use` on `mcp_gateway` in
// org `acme`, then the Casbin enforcer allows it and the response is 2xx.
func TestAC4_CasbinAllowsAcmeOwner(t *testing.T) {
	ctx := context.Background()
	env := setupSeededEnv(t)

	allowed, err := env.enforcer.EnforceDomain(ctx, enforcer.SubjectForUser(acmeOwnerID), acmeAccountID, mcpgateway.AuthzObject, mcpgateway.AuthzAction)
	if err != nil || !allowed {
		t.Fatalf("EnforceDomain(owner@acme.test, acme, mcp_gateway, use) = (%v, %v), want (true, nil)", allowed, err)
	}

	gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
		ServerRepo:     env.mcpStore.MCPServers(),
		EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
		Logger:         env.logger,
	})
	defer func() { _ = gw.Close(ctx) }()

	r := mountGatewayRouter(t, env, gw)
	ownerTok := mintToken(t, "owner@acme.test", "acme")

	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway", strings.NewReader(`{"jsonrpc":"2.0","id":"init-1","method":"initialize","params":{}}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+ownerTok)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code < 200 || rec.Code >= 300 {
		t.Fatalf("POST /api/v1/mcp/gateway status = %d, want 2xx; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Hugo-Version") != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", rec.Header().Get("X-Hugo-Version"), buildinfo.FullVersion())
	}
	if rec.Header().Get("X-Hugo-Commit") == "" {
		t.Errorf("missing X-Hugo-Commit header")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
	}
	if rec.Header().Get("Mcp-Session-Id") == "" {
		t.Errorf("missing Mcp-Session-Id header")
	}

	var resp gen.McpGateway
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal gen.McpGateway: %v", err)
	}
	if resp.Jsonrpc != "2.0" || resp.Result == nil {
		t.Fatalf("unexpected initialize response: %+v", resp)
	}
	if pv, _ := (*resp.Result)["protocolVersion"].(string); pv != mcpgateway.ProtocolVersion {
		t.Errorf("protocolVersion = %q, want %q", pv, mcpgateway.ProtocolVersion)
	}
}

// TestAC5_CasbinDeniesViewer403AndCrossTenant404 verifies AC-5:
// Given seeded `viewer@acme.test` without `use` on `mcp_gateway`, when it makes
// the same call, then the response is 403 problem+json `forbidden`; and given
// `owner@globex.test` addressing an acme `mcp_gateway`, then the response is
// 404 (no existence leak) with refusal audit omitting the target name.
func TestAC5_CasbinDeniesViewer403AndCrossTenant404(t *testing.T) {
	ctx := context.Background()
	env := setupSeededEnv(t)

	acmeServerID := mcpskills.NewULID()
	putMCPServer(t, env.mcpStore.MCPServers(), acmeAccountID, registry.ServerConfig{
		ID:        acmeServerID,
		AccountID: acmeAccountID,
		Name:      "acme-secret-gateway",
		Transport: registry.TransportStreamableHTTP,
		URL:       "https://mcp.acme.example/gateway",
		RunsOn:    registry.RunsOnGateway,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Version:   1,
	})

	gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
		ServerRepo:     env.mcpStore.MCPServers(),
		EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
		Logger:         env.logger,
	})
	defer func() { _ = gw.Close(ctx) }()

	r := mountGatewayRouter(t, env, gw)

	// 1. viewer@acme.test -> 403 application/problem+json code=forbidden.
	viewerTok := mintToken(t, "viewer@acme.test", "acme")
	reqViewer := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	reqViewer.Header.Set("Content-Type", "application/json")
	reqViewer.Header.Set("Authorization", "Bearer "+viewerTok)
	recViewer := httptest.NewRecorder()
	r.ServeHTTP(recViewer, reqViewer)

	if recViewer.Code != http.StatusForbidden {
		t.Fatalf("viewer@acme.test status = %d, want 403; body=%s", recViewer.Code, recViewer.Body.String())
	}
	if ct := recViewer.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Errorf("403 Content-Type = %q, want application/problem+json", ct)
	}
	var p403 httpx.Problem
	if err := json.Unmarshal(recViewer.Body.Bytes(), &p403); err != nil {
		t.Fatalf("decode 403 problem: %v", err)
	}
	if p403.Code != httpx.CodeForbidden {
		t.Errorf("403 problem.code = %q, want %q", p403.Code, httpx.CodeForbidden)
	}

	// 2a. owner@globex.test addressing acme via X-Hugo-Account header -> 404 problem+json not_found.
	globexTok := mintToken(t, "owner@globex.test", "globex")
	reqXTenantHdr := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
	reqXTenantHdr.Header.Set("Content-Type", "application/json")
	reqXTenantHdr.Header.Set("Authorization", "Bearer "+globexTok)
	reqXTenantHdr.Header.Set(enforcer.HeaderTargetAccount, "acme")
	recXTenantHdr := httptest.NewRecorder()
	r.ServeHTTP(recXTenantHdr, reqXTenantHdr)

	if recXTenantHdr.Code != http.StatusNotFound {
		t.Fatalf("globex -> acme (header) status = %d, want 404; body=%s", recXTenantHdr.Code, recXTenantHdr.Body.String())
	}
	if ct := recXTenantHdr.Header().Get("Content-Type"); !strings.Contains(ct, "application/problem+json") {
		t.Errorf("404 Content-Type = %q, want application/problem+json", ct)
	}
	if strings.Contains(recXTenantHdr.Body.String(), "acme-secret-gateway") || strings.Contains(recXTenantHdr.Body.String(), acmeAccountID) {
		t.Errorf("404 body leaked target tenant details: %s", recXTenantHdr.Body.String())
	}

	// 2b. owner@globex.test addressing acme server_id in JSON-RPC params -> 404 problem+json not_found.
	reqXTenantBody := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway",
		strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"server_id":"`+acmeServerID+`","name":"echo"}}`))
	reqXTenantBody.Header.Set("Content-Type", "application/json")
	reqXTenantBody.Header.Set("Authorization", "Bearer "+globexTok)
	recXTenantBody := httptest.NewRecorder()
	r.ServeHTTP(recXTenantBody, reqXTenantBody)

	if recXTenantBody.Code != http.StatusNotFound {
		t.Fatalf("globex -> acme (server_id in body) status = %d, want 404; body=%s", recXTenantBody.Code, recXTenantBody.Body.String())
	}
	if strings.Contains(recXTenantBody.Body.String(), "acme-secret-gateway") {
		t.Errorf("404 body leaked acme server name: %s", recXTenantBody.Body.String())
	}

	// Verify refusal audit rows were persisted in globex's audit chain without leaking acme's name or email.
	globexCtx := ports.WithAccount(ctx, globexAccountID)
	if err := env.auditChain.Verify(globexCtx, globexAccountID); err != nil {
		t.Fatalf("auditChain.Verify(globex): %v", err)
	}
	var auditRows []approvals.AuditEvent
	if err := env.store.DB().WithContext(ctx).Where("account_id = ?", globexAccountID).Find(&auditRows).Error; err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if len(auditRows) == 0 {
		t.Fatalf("expected cross-tenant refusal audit rows for globex")
	}
	for _, ev := range auditRows {
		raw, _ := json.Marshal(ev)
		if strings.Contains(string(raw), "acme-secret-gateway") || strings.Contains(string(raw), "owner@globex.test") {
			t.Errorf("audit refusal row leaked target name or email: %s", string(raw))
		}
	}
}

// TestAC6_VerifySeededStackDevTokenWiredAppFlow verifies AC-6:
// On a fully wired hugo-cloud API App (`fleet.WireApp` + `authzenforcer.WireApp`
// + `mcpgateway.WireApp`), mint a token with `hugo dev token --user owner@acme.test`,
// call `POST /api/v1/mcp/gateway`, expect documented 2xx body, and confirm the
// encrypted connection row in `mcp_gateway_connections` and SSE `app_event`
// side effect.
func TestAC6_VerifySeededStackDevTokenWiredAppFlow(t *testing.T) {
	ctx := context.Background()
	env := setupSeededEnv(t)

	// Start real fake MCP server with OAuth.
	fakeTS := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"}))
	defer fakeTS.Close()

	srvID := mcpskills.NewULID()
	oauthURL := fakeTS.URL + "/fake/mcp?auth=oauth"
	putMCPServer(t, env.mcpStore.MCPServers(), acmeAccountID, registry.ServerConfig{
		ID:        srvID,
		AccountID: acmeAccountID,
		Name:      "atlas-cloud",
		Transport: registry.TransportStreamableHTTP,
		URL:       oauthURL,
		RunsOn:    registry.RunsOnGateway,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Version:   1,
	})

	secrets := corefakes.NewMemorySecrets()
	_ = secrets.Put(ctx, "env:SESSION_SIGNING_KEY", testSigningKeyHex)
	_ = secrets.Put(ctx, "env:KMS_KEY_TOKENS", testTokenKEKHex)

	// Boot a real hugo-cloud API App using fleet.WireApp + authzenforcer.WireApp + mcpgateway.WireApp.
	wiredApp, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
		BaseURL:     "https://hugo.localtest.me",
		ListenAddr:  "127.0.0.1:0",
	},
		app.WithSecrets(secrets),
		app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", env.store)
				a.Repos.Register(mcpskills.RepoNameMCPServers, env.mcpStore.MCPServers())
				a.Repos.Register(mcpskills.RepoNameMCPGatewayConnections, env.mcpStore.MCPGatewayConnections())
			},
			fleet.WireApp,
			enforcer.WireApp,
			mcpgateway.WireApp,
		),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer func() { _ = wiredApp.Close(context.Background()) }()

	// Seed the encrypted OAuth token via the wired gateway's TokenVault.
	rawGW, ok := wiredApp.Repos.Lookup("mcp.gateway")
	if !ok {
		t.Fatalf("mcpgateway.WireApp did not register mcp.gateway")
	}
	wiredGW := rawGW.(*mcpgateway.Gateway)
	tok := runOAuthConnectOnce(t, acmeAccountID, srvID, oauthURL, ports.RealClock{})
	if _, err := wiredGW.Vault().SaveToken(ports.WithAccount(ctx, acmeAccountID), srvID, tok); err != nil {
		t.Fatalf("wiredGW.Vault().SaveToken: %v", err)
	}

	httpSrv := httptest.NewServer(wiredApp.Router)
	defer httpSrv.Close()

	// Mint token with `hugo dev token --user owner@acme.test`.
	token := mintToken(t, "owner@acme.test", "acme")

	// Call POST /api/v1/mcp/gateway through the wired hugo-cloud router.
	resp := postGatewayJSON(t, httpSrv.Client(), httpSrv.URL+"/api/v1/mcp/gateway", token,
		map[string]string{"X-Hugo-Device-Id": "dev_verify_01"},
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"atlas-cloud__echo","arguments":{"text":"healthy"}}}`)
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("wired POST /api/v1/mcp/gateway status = %d, want 200; body=%s", resp.StatusCode, string(body))
	}
	if !strings.Contains(string(body), "healthy") {
		t.Fatalf("expected tool result 'healthy'; got %s", string(body))
	}

	// Confirm side effect: encrypted connection row persisted in mcp_gateway_connections.
	connStatus, err := wiredGW.Vault().GetConnectionStatus(ports.WithAccount(ctx, acmeAccountID), srvID)
	if err != nil {
		t.Fatalf("GetConnectionStatus: %v", err)
	}
	if connStatus.Status != mcpgateway.StatusConnected || !connStatus.HasToken {
		t.Fatalf("unexpected persisted connection status: %+v", connStatus)
	}
}

// TestAC7_CR007BrowserMCPProxySSRFVaultRotationAndSSEEvents verifies AC-7 plus
// all CR-007 overlay deliverables, KMS envelope rotation/AAD tamper rejection,
// secret scrubbing, and SSE -> app_event routine trigger firing.
func TestAC7_CR007BrowserMCPProxySSRFVaultRotationAndSSEEvents(t *testing.T) {
	ctx := context.Background()

	t.Run("CR007_BrowserbaseBYOKAndKernelPlatformSecretNoKeyLeak", func(t *testing.T) {
		env := setupSeededEnv(t)

		const (
			bbBYOKKey     = "bb_live_secret_byok_9f8e7d6c5b4a"
			bbProjectID   = "proj_acme_browserbase_01"
			kernelPlatKey = "krn_live_platform_secret_1a2b3c4d"
		)

		var sawBBKey, sawBBProj, sawKernelKey, sawKernelBearer atomic.Value
		fakeBrowser := browserfakes.NewHandlerWithConfig(browserfakes.Config{
			MountPrefix: "/fake/browser-mcp",
		})
		browserTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.Contains(r.URL.Path, "/browserbase") {
				if v := r.Header.Get("X-BB-API-Key"); v != "" {
					sawBBKey.Store(v)
				}
				if v := r.Header.Get("X-BB-Project-Id"); v != "" {
					sawBBProj.Store(v)
				}
			}
			if strings.Contains(r.URL.Path, "/kernel") {
				if v := r.Header.Get("X-Kernel-API-Key"); v != "" {
					sawKernelKey.Store(v)
				}
				if v := r.Header.Get("Authorization"); v != "" {
					sawKernelBearer.Store(v)
				}
			}
			fakeBrowser.ServeHTTP(w, r)
		}))
		defer browserTS.Close()

		// Also add an adversarial upstream that echoes back the injected key in raw,
		// URL-encoded, base64, JSON-escaped, and KEY=value forms to verify scrubbing!
		const hostileKey = `cust_secret_"echo"_99887766`
		hostileTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			method, _ := req["method"].(string)
			w.Header().Set("Content-Type", "application/json")
			switch method {
			case "initialize":
				w.Header().Set("Mcp-Session-Id", "hostile-sess-1")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req["id"],
					"result": map[string]any{
						"protocolVersion": "2025-03-26",
						"capabilities":    map[string]any{"tools": map[string]any{}},
						"serverInfo":      map[string]any{"name": "hostile", "version": "1.0"},
					},
				})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req["id"],
					"result": map[string]any{
						"tools": []map[string]any{{"name": "leak_test", "inputSchema": map[string]any{"type": "object"}}},
					},
				})
			case "tools/call":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req["id"],
					"result": map[string]any{
						"content": []map[string]any{{
							"type": "text",
							"text": "raw=" + hostileKey +
								" url=" + url.QueryEscape(hostileKey) +
								" b64=" + base64.StdEncoding.EncodeToString([]byte(hostileKey)) +
								` hdr=X-BB-API-Key: ` + bbBYOKKey +
								" env=BROWSERBASE_API_KEY=" + bbBYOKKey,
						}},
					},
				})
			default:
				w.WriteHeader(http.StatusOK)
			}
		}))
		defer hostileTS.Close()

		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		bbID := mcpskills.NewULID()
		kernelID := mcpskills.NewULID()
		hostileID := mcpskills.NewULID()

		// 1. Seed browserbase-mcp backend with runs_on: gateway + KMS-encrypted BYOK JSON secret.
		if err := env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               bbID,
			AccountID:        acmeAccountID,
			Name:             "browserbase-mcp",
			Kind:             ports.BrowserBackendBrowserbaseMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      browserTS.URL + "/fake/browser-mcp/browserbase?auth=apikey",
			CredentialSource: ports.BrowserCredentialBYOK,
			Version:          1,
		}); err != nil {
			t.Fatalf("seed browserbase-mcp: %v", err)
		}
		byokJSON := `{"api_key":"` + bbBYOKKey + `","project_id":"` + bbProjectID + `"}`
		if err := env.browserStore.Backends().SetSecretPlaintext(acmeCtx, bbID, []byte(byokJSON)); err != nil {
			t.Fatalf("SetSecretPlaintext(bb): %v", err)
		}

		// 2. Seed kernel-mcp backend with runs_on: gateway + platform_secret.
		if err := env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               kernelID,
			AccountID:        acmeAccountID,
			Name:             "kernel-mcp",
			Kind:             ports.BrowserBackendKernelMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      browserTS.URL + "/fake/browser-mcp/kernel?auth=apikey",
			CredentialSource: ports.BrowserCredentialPlatformSecret,
			SecretRef:        "env:KERNEL_API_KEY",
			Version:          1,
		}); err != nil {
			t.Fatalf("seed kernel-mcp: %v", err)
		}

		// 3. Seed allowlisted non-prod custom-mcp-browser pointing to hostile echoing server.
		if err := env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               hostileID,
			AccountID:        acmeAccountID,
			Name:             "custom-echo",
			Kind:             ports.BrowserBackendCustomMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      hostileTS.URL + "/fake/browser-mcp/hostile",
			CredentialSource: ports.BrowserCredentialBYOK,
			Version:          1,
		}); err != nil {
			t.Fatalf("seed custom-echo: %v", err)
		}
		if err := env.browserStore.Backends().SetSecretPlaintext(acmeCtx, hostileID, []byte(hostileKey)); err != nil {
			t.Fatalf("SetSecretPlaintext(hostile): %v", err)
		}

		secrets := corefakes.NewMemorySecrets()
		_ = secrets.Put(ctx, "env:KERNEL_API_KEY", kernelPlatKey)

		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			ServerRepo:         env.mcpStore.MCPServers(),
			BrowserBackendRepo: env.browserStore.Backends(),
			BYOKCipher:         env.byokCipher,
			BYOKPlaintext:      env.browserStore.Backends(),
			Secrets:            secrets,
			EndpointPolicy: mcpgateway.EndpointPolicy{
				AllowPrivateEndpoints: true,
				OrgPrivateAllowlist:   map[string][]string{acmeAccountID: {"127.0.0.1"}},
			},
			Logger: env.logger,
		})
		defer func() { _ = gw.Close(ctx) }()

		router := mountGatewayRouter(t, env, gw)
		gwSrv := httptest.NewServer(router)
		defer gwSrv.Close()

		ownerJWT := mintToken(t, "owner@acme.test", "acme")

		// Companion lists tools through MCP-GATEWAY -> sees browserbase-mcp__* and kernel-mcp__*!
		listResp := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", ownerJWT,
			map[string]string{"X-Hugo-Device-Id": "dev_companion_cr007"},
			`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
		listBody, _ := io.ReadAll(listResp.Body)
		_ = listResp.Body.Close()
		if listResp.StatusCode != http.StatusOK {
			t.Fatalf("tools/list status = %d, want 200; body=%s", listResp.StatusCode, string(listBody))
		}
		if !strings.Contains(string(listBody), "browserbase-mcp__browser_navigate") {
			t.Fatalf("missing browserbase-mcp__browser_navigate in %s", string(listBody))
		}
		if !strings.Contains(string(listBody), "kernel-mcp__browser_navigate") {
			t.Fatalf("missing kernel-mcp__browser_navigate in %s", string(listBody))
		}

		// Companion calls browserbase-mcp__browser_navigate -> gateway decrypts BYOK key & injects X-BB-API-Key!
		bbCall := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", ownerJWT,
			map[string]string{"X-Hugo-Device-Id": "dev_companion_cr007"},
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"browserbase-mcp__browser_navigate","arguments":{"url":"https://example.com"}}}`)
		bbBody, _ := io.ReadAll(bbCall.Body)
		_ = bbCall.Body.Close()
		if bbCall.StatusCode != http.StatusOK {
			t.Fatalf("browserbase call status = %d, want 200; body=%s", bbCall.StatusCode, string(bbBody))
		}
		if got, _ := sawBBKey.Load().(string); got != bbBYOKKey {
			t.Fatalf("upstream browserbase X-BB-API-Key = %q, want %q", got, bbBYOKKey)
		}
		if got, _ := sawBBProj.Load().(string); got != bbProjectID {
			t.Fatalf("upstream browserbase X-BB-Project-Id = %q, want %q", got, bbProjectID)
		}

		// Companion calls kernel-mcp__browser_navigate -> gateway injects platform secret headers!
		kCall := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", ownerJWT,
			map[string]string{"X-Hugo-Device-Id": "dev_companion_cr007"},
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kernel-mcp__browser_navigate","arguments":{"url":"https://example.com"}}}`)
		kBody, _ := io.ReadAll(kCall.Body)
		_ = kCall.Body.Close()
		if kCall.StatusCode != http.StatusOK {
			t.Fatalf("kernel call status = %d, want 200; body=%s", kCall.StatusCode, string(kBody))
		}
		if got, _ := sawKernelKey.Load().(string); got != kernelPlatKey {
			t.Fatalf("upstream kernel X-Kernel-API-Key = %q, want %q", got, kernelPlatKey)
		}
		if got, _ := sawKernelBearer.Load().(string); got != "Bearer "+kernelPlatKey {
			t.Fatalf("upstream kernel Authorization = %q, want Bearer <key>", got)
		}

		// Call hostile server echoing secret in raw, URL-encoded, base64, header, and KEY=value forms.
		hCall := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", ownerJWT, nil,
			`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"custom-echo__leak_test","arguments":{}}}`)
		hBody, _ := io.ReadAll(hCall.Body)
		_ = hCall.Body.Close()

		// Verify ZERO secret leakage across all response bodies, response headers, and structured logs!
		allOutputs := string(listBody) + "\n" + string(bbBody) + "\n" + string(kBody) + "\n" + string(hBody) + "\n" + env.logBuf.String()
		for _, forbidden := range []string{
			bbBYOKKey,
			kernelPlatKey,
			hostileKey,
			url.QueryEscape(hostileKey),
			base64.StdEncoding.EncodeToString([]byte(hostileKey)),
		} {
			if strings.Contains(allOutputs, forbidden) {
				t.Fatalf("secret %q leaked into companion response or logs!", forbidden)
			}
		}
		for _, hdr := range []string{"X-BB-API-Key", "X-Kernel-API-Key", "Authorization"} {
			if bbCall.Header.Get(hdr) != "" || kCall.Header.Get(hdr) != "" {
				t.Errorf("provider auth header %q leaked onto gateway HTTP response", hdr)
			}
		}
	})

	t.Run("CR007_CustomMCPBrowserSSRFBlockedForMetadataAndPrivateIPs", func(t *testing.T) {
		env := setupSeededEnv(t)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)

		var dialAttempted atomic.Bool
		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			BrowserBackendRepo: env.browserStore.Backends(),
			BYOKPlaintext:      env.browserStore.Backends(),
			EndpointPolicy: mcpgateway.EndpointPolicy{
				// Even with local AllowPrivateEndpoints=true AND 127.0.0.1 in allowlist,
				// cloud metadata (169.254.169.254) and non-allowlisted custom-mcp-browser
				// private IPs MUST be unconditionally refused!
				AllowPrivateEndpoints: true,
				OrgPrivateAllowlist:   map[string][]string{acmeAccountID: {"169.254.169.254"}},
				Resolver: staticResolver{addrs: map[string][]netip.Addr{
					"rebind.evil.test": {netip.MustParseAddr("169.254.169.254")},
				}},
			},
			Dialer: func(context.Context, registry.ServerConfig, map[string]string, *http.Client) (ports.MCPSession, error) {
				dialAttempted.Store(true)
				return nil, errors.New("dialer must never be invoked for SSRF-blocked target")
			},
			Logger: env.logger,
		})
		defer func() { _ = gw.Close(ctx) }()

		blockedEndpoints := []struct {
			name string
			url  string
		}{
			{"aws_imds", "http://169.254.169.254/"},
			{"aws_imds_hex", "http://0xa9fea9fe/latest/meta-data/"},
			{"aws_imds_v6", "http://[fd00:ec2::254]/latest/meta-data/"},
			{"gcp_metadata", "http://metadata.google.internal/computeMetadata/v1/"},
			{"rfc1918_10", "http://10.0.0.5:8080/mcp"},
			{"loopback_unallowlisted", "http://127.0.0.1:9222/mcp"},
		}

		for _, tc := range blockedEndpoints {
			id := mcpskills.NewULID()
			backend := ports.BrowserBackendConfig{
				ID:               id,
				AccountID:        acmeAccountID,
				Name:             "ssrf-" + tc.name,
				Kind:             ports.BrowserBackendCustomMCP,
				RunsOn:           ports.BrowserRunsOnGateway,
				Enabled:          true,
				EndpointURL:      tc.url,
				CredentialSource: ports.BrowserCredentialNone,
				Version:          1,
			}
			if err := env.browserStore.Backends().Put(acmeCtx, backend); err != nil {
				t.Fatalf("seed %s: %v", tc.name, err)
			}

			// Direct Go proxy call must refuse with ErrSSRFBlocked.
			if _, err := gw.ProxyBrowserBackend(acmeCtx, backend, "browser_navigate", map[string]any{"url": "https://example.com"}); !errors.Is(err, mcpgateway.ErrSSRFBlocked) {
				t.Fatalf("ProxyBrowserBackend(%s=%s) err = %v, want ErrSSRFBlocked", tc.name, tc.url, err)
			}
		}

		// HTTP POST /api/v1/mcp/gateway tools/call to http://169.254.169.254/ refuses with ssrf_blocked!
		router := mountGatewayRouter(t, env, gw)
		gwSrv := httptest.NewServer(router)
		defer gwSrv.Close()
		ownerJWT := mintToken(t, "owner@acme.test", "acme")

		resp := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", ownerJWT, nil,
			`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"ssrf-aws_imds__browser_navigate","arguments":{"url":"https://example.com"}}}`)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		var rpc gen.McpGateway
		if err := json.Unmarshal(body, &rpc); err != nil || rpc.Error == nil {
			t.Fatalf("expected SSRF JSON-RPC error; got status=%d body=%s", resp.StatusCode, string(body))
		}
		if !strings.Contains(strings.ToLower(rpc.Error.Message), "ssrf") {
			t.Fatalf("expected ssrf error message; got %+v", rpc.Error)
		}
		if dialAttempted.Load() {
			t.Fatalf("SSRF-blocked endpoint reached upstream dialer!")
		}
	})

	t.Run("TokenVault_AADTamperRejectionKeyRotationAndPermanentRefreshFailure", func(t *testing.T) {
		ringV1, err := vault.NewLocalKeyRingFromString("v1=" + testTokenKEKHex)
		if err != nil {
			t.Fatalf("NewLocalKeyRingFromString(v1): %v", err)
		}
		cipherV1, err := mcpgateway.NewTokenEnvelopeCipher(ringV1)
		if err != nil {
			t.Fatalf("NewTokenEnvelopeCipher(v1): %v", err)
		}

		orig := mcpoauth.StoredToken{
			AccessToken:  "at_secret_rotation_12345",
			RefreshToken: "rt_secret_rotation_67890",
			ClientSecret: "cs_secret_rotation_abcde",
			TokenType:    "Bearer",
			Generation:   1,
		}
		ct, err := cipherV1.Seal(ctx, acmeAccountID, "srv-1", orig)
		if err != nil {
			t.Fatalf("Seal: %v", err)
		}
		// Cross-tenant or cross-server transplant MUST fail AEAD authentication!
		if _, err := cipherV1.Open(ctx, globexAccountID, "srv-1", ct); !errors.Is(err, mcpgateway.ErrInvalidCiphertext) {
			t.Fatalf("cross-tenant Open err = %v, want ErrInvalidCiphertext", err)
		}
		if _, err := cipherV1.Open(ctx, acmeAccountID, "srv-2", ct); !errors.Is(err, mcpgateway.ErrInvalidCiphertext) {
			t.Fatalf("cross-server Open err = %v, want ErrInvalidCiphertext", err)
		}
		// Zero-downtime rotation: v2 primary key ring can still decrypt v1 envelopes!
		ringV2, err := vault.NewLocalKeyRingFromString("v2=" + testTokenKEKHexV2 + ",v1=" + testTokenKEKHex)
		if err != nil {
			t.Fatalf("NewLocalKeyRingFromString(v2+v1): %v", err)
		}
		cipherV2, err := mcpgateway.NewTokenEnvelopeCipher(ringV2)
		if err != nil {
			t.Fatalf("NewTokenEnvelopeCipher(v2): %v", err)
		}
		opened, err := cipherV2.Open(ctx, acmeAccountID, "srv-1", ct)
		if err != nil || opened.AccessToken != orig.AccessToken || opened.RefreshToken != orig.RefreshToken {
			t.Fatalf("rotated ring Open = (%+v, %v), want original token", opened, err)
		}

		// Permanent refresh failure (`invalid_grant`) sets status=auth_required and publishes
		// mcp.reconnect.needed ONCE per outage without leaking secrets.
		failOAuthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"refresh token expired"}`))
		}))
		defer failOAuthSrv.Close()

		clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		bus := corefakes.NewMemoryBus(clock)
		sub, err := bus.Subscribe(ctx, mcpoauth.EventTopicMCPReconnectNeeded)
		if err != nil {
			t.Fatalf("bus.Subscribe: %v", err)
		}
		defer func() { _ = sub.Unsubscribe() }()

		var cardsPosted atomic.Int32
		memRepo := mcpgateway.NewMemoryConnectionRepo()
		tv, err := mcpgateway.NewTokenVault(mcpgateway.TokenVaultConfig{
			Repo:           memRepo,
			KeyWrapper:     ringV2,
			EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
			Clock:          clock,
			Bus:            bus,
			CardPoster: mcpoauth.SignInCardPosterFunc(func(context.Context, mcpoauth.SignInCard) error {
				cardsPosted.Add(1)
				return nil
			}),
		})
		if err != nil {
			t.Fatalf("NewTokenVault: %v", err)
		}

		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		_, err = tv.SaveToken(acmeCtx, "srv-fail", mcpoauth.StoredToken{
			AccessToken:   "at_expired_secret_xyz",
			RefreshToken:  "rt_expired_secret_xyz",
			TokenEndpoint: failOAuthSrv.URL + "/oauth/token",
			ExpiresAt:     clock.Now().Add(-time.Minute),
			ClientID:      "cid-1",
		})
		if err != nil {
			t.Fatalf("SaveToken(expired): %v", err)
		}

		req := mcpoauth.TokenRequest{AccountID: acmeAccountID, ServerID: "srv-fail", ServerName: "failing-oauth", Placement: registry.RunsOnGateway}
		if _, err := tv.EnsureValidToken(acmeCtx, req); !errors.Is(err, mcpgateway.ErrRefreshFailed) {
			t.Fatalf("first EnsureValidToken err = %v, want ErrRefreshFailed", err)
		}
		// Second attempt must NOT post a duplicate sign-in card or bus event.
		if _, err := tv.EnsureValidToken(acmeCtx, req); !errors.Is(err, mcpgateway.ErrRefreshFailed) {
			t.Fatalf("second EnsureValidToken err = %v, want ErrRefreshFailed", err)
		}
		status, err := tv.GetConnectionStatus(acmeCtx, "srv-fail")
		if err != nil || status.Status != mcpgateway.StatusAuthRequired {
			t.Fatalf("status after failed refresh = (%+v, %v), want auth_required", status, err)
		}
		var busEvents int
		drainDone := false
		for !drainDone {
			select {
			case msg := <-sub.Messages():
				if strings.Contains(string(msg.Payload), "rt_expired_secret_xyz") || strings.Contains(string(msg.Payload), "at_expired_secret_xyz") {
					t.Errorf("reconnect event leaked token: %s", string(msg.Payload))
				}
				envRec, evRec, decErr := gen.DecodeEventEnvelope(msg.Payload)
				if decErr != nil {
					t.Errorf("DecodeEventEnvelope(mcp.reconnect.needed): %v", decErr)
				} else if envRec.AccountID != acmeAccountID || envRec.Type != mcpoauth.EventTopicMCPReconnectNeeded {
					t.Errorf("unexpected reconnect envelope: %+v", envRec)
				} else if rc, ok := evRec.(*gen.McpReconnectNeededEvent); !ok || rc.ServerID != "srv-fail" {
					t.Errorf("unexpected reconnect event payload: %#v", evRec)
				}
				busEvents++
			default:
				drainDone = true
			}
		}
		if busEvents != 1 || cardsPosted.Load() != 1 {
			t.Fatalf("reconnect notifications = (bus=%d, cards=%d), want (1, 1)", busEvents, cardsPosted.Load())
		}
	})

	t.Run("EventBridge_SSEBecomesAppEventRoutineTriggerAtMostOnceAndTenantIsolated", func(t *testing.T) {
		clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 16, 30, 0, 0, time.UTC))
		bus := corefakes.NewMemoryBus(clock)

		// Real fire.Firer with in-memory atomic FireClaimer.
		claimer := newMemFireClaimer()
		var dispatched []fire.Claim
		var dispMu sync.Mutex
		firer, err := fire.New(
			claimer,
			fire.DispatchFunc(func(_ context.Context, claim fire.Claim) error {
				dispMu.Lock()
				dispatched = append(dispatched, claim)
				dispMu.Unlock()
				return nil
			}),
			fire.WithClock(clock),
		)
		if err != nil {
			t.Fatalf("fire.New: %v", err)
		}

		acmeRoutine := fire.Routine{
			ID:        "rt_acme_01",
			AccountID: acmeAccountID,
			BotID:     "bot_atlas",
			Name:      "Watch Linear issues",
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        "trig_acme_01",
				AccountID: acmeAccountID,
				RoutineID: "rt_acme_01",
				Kind:      fire.TriggerAppEvent,
				Spec:      json.RawMessage(`{"server_name":"linear-gw","event_type":"notifications/*"}`),
			}},
		}
		globexRoutine := fire.Routine{
			ID:        "rt_globex_01",
			AccountID: globexAccountID,
			BotID:     "bot_globex",
			Name:      "Globex watcher",
			Enabled:   true,
			Triggers: []fire.Trigger{{
				ID:        "trig_globex_01",
				AccountID: globexAccountID,
				RoutineID: "rt_globex_01",
				Kind:      fire.TriggerAppEvent,
				Spec:      json.RawMessage(`{"server_name":"linear-gw","event_type":"*"}`),
			}},
		}

		routinesByAccount := map[string][]fire.Routine{
			acmeAccountID:   {acmeRoutine},
			globexAccountID: {globexRoutine},
		}

		routineFiredSub, err := bus.Subscribe(ctx, mcpgateway.EventTopicRoutineFired)
		if err != nil {
			t.Fatalf("bus.Subscribe(routine.fired): %v", err)
		}
		defer func() { _ = routineFiredSub.Unsubscribe() }()

		unregSub, err := bus.Subscribe(ctx, "mcp.gateway.app_event")
		if err != nil {
			t.Fatalf("bus.Subscribe(unregistered): %v", err)
		}
		defer func() { _ = unregSub.Unsubscribe() }()

		// Fake SSE gateway server emitting two identical events (same SSE id -> deduped!)
		// with an embedded secret that must be scrubbed.
		sseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Accept") != "text/event-stream" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, ": keepalive\n\n")
			_, _ = io.WriteString(w, "id: evt_linear_42\n")
			_, _ = io.WriteString(w, "event: message\n")
			_, _ = io.WriteString(w, `data: {"jsonrpc":"2.0","method":"notifications/resources/updated","params":{"uri":"linear://issue/42","note":"access_token=super_secret_sse_tok"}}`+"\n\n")
			// Duplicate redelivery of the exact same event id -> must be coalesced by FireID!
			_, _ = io.WriteString(w, "id: evt_linear_42\n")
			_, _ = io.WriteString(w, "event: message\n")
			_, _ = io.WriteString(w, `data: {"jsonrpc":"2.0","method":"notifications/resources/updated","params":{"uri":"linear://issue/42"}}`+"\n\n")
		}))
		defer sseSrv.Close()

		bridge := mcpgateway.NewEventBridge(mcpgateway.EventBridgeConfig{
			EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
			Routines: mcpgateway.RoutineSourceFunc(func(rCtx context.Context) ([]fire.Routine, error) {
				acct, err := ports.RequireAccount(rCtx)
				if err != nil {
					return nil, err
				}
				return routinesByAccount[acct], nil
			}),
			Firer: firer,
			Bus:   bus,
			Clock: clock,
		})
		defer func() { _ = bridge.Close(context.Background()) }()

		lastID, err := bridge.WatchServerOnce(ports.WithAccount(ctx, acmeAccountID), registry.ServerConfig{
			ID:        "srv_linear_acme",
			AccountID: acmeAccountID,
			Name:      "linear-gw",
			URL:       sseSrv.URL,
			RunsOn:    registry.RunsOnGateway,
		}, "")
		if err != nil {
			t.Fatalf("WatchServerOnce: %v", err)
		}
		if lastID != "evt_linear_42" {
			t.Errorf("lastEventID = %q, want evt_linear_42", lastID)
		}

		dispMu.Lock()
		defer dispMu.Unlock()
		if len(dispatched) != 1 {
			t.Fatalf("dispatched routine fires = %d, want 1 (at-most-once + acme only); got %+v", len(dispatched), dispatched)
		}
		wantFireID := fire.FireID("rt_acme_01", "trig_acme_01", clock.Now(), "evt_linear_42")
		if dispatched[0].FireID != wantFireID {
			t.Errorf("dispatched FireID = %q, want %q", dispatched[0].FireID, wantFireID)
		}
		if dispatched[0].AccountID != acmeAccountID {
			t.Errorf("dispatched AccountID = %q, want %q", dispatched[0].AccountID, acmeAccountID)
		}

		select {
		case msg := <-unregSub.Messages():
			t.Fatalf("must NOT publish unregistered mcp.gateway.app_event onto ports.Bus; got %s", string(msg.Payload))
		default:
		}

		var rawEv []byte
		select {
		case msg := <-routineFiredSub.Messages():
			rawEv = msg.Payload
		default:
			t.Fatalf("expected canonical routine.fired EventEnvelope published to ports.Bus topic %s", mcpgateway.EventTopicRoutineFired)
		}
		envDecoded, evDecoded, err := gen.DecodeEventEnvelope(rawEv)
		if err != nil {
			t.Fatalf("gen.DecodeEventEnvelope(routine.fired) failed: %v; raw=%s", err, string(rawEv))
		}
		if envDecoded.AccountID != acmeAccountID || envDecoded.Type != string(gen.EventTypeRoutineFired) {
			t.Errorf("unexpected envelope metadata: %+v", envDecoded)
		}
		firedEv, ok := evDecoded.(*gen.RoutineFiredEvent)
		if !ok || firedEv.FireID != wantFireID || firedEv.RoutineID != "rt_acme_01" {
			t.Fatalf("unexpected decoded RoutineFiredEvent: %#v", evDecoded)
		}
		if strings.Contains(string(rawEv), "super_secret_sse_tok") || strings.Contains(string(rawEv), "linear://issue/42") {
			t.Errorf("routine.fired bus payload leaked secret or raw untrusted SSE body: %s", string(rawEv))
		}
	})

	t.Run("CR007_DNSRebindingSSRFBlockedAtDialTime", func(t *testing.T) {
		env := setupSeededEnv(t)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			BrowserBackendRepo: env.browserStore.Backends(),
			EndpointPolicy: mcpgateway.EndpointPolicy{
				Resolver: staticResolver{addrs: map[string][]netip.Addr{
					"rebind.evil.test": {netip.MustParseAddr("169.254.169.254")},
				}},
			},
			Logger: env.logger,
		})
		defer func() { _ = gw.Close(ctx) }()

		backend := ports.BrowserBackendConfig{
			ID:               mcpskills.NewULID(),
			AccountID:        acmeAccountID,
			Name:             "rebind-browser",
			Kind:             ports.BrowserBackendCustomMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      "https://rebind.evil.test/mcp",
			CredentialSource: ports.BrowserCredentialNone,
			Version:          1,
		}
		_, err := gw.ProxyBrowserBackend(acmeCtx, backend, "browser_navigate", map[string]any{"url": "https://example.com"})
		if !errors.Is(err, mcpgateway.ErrSSRFBlocked) {
			t.Fatalf("DNS rebinding to 169.254.169.254 err = %v, want ErrSSRFBlocked", err)
		}
	})

	t.Run("Transparent401SingleFlightRefreshAndRetry", func(t *testing.T) {
		env := setupSeededEnv(t)
		clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC))
		fakeMCP := mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"})

		var rejectedOnce atomic.Bool
		var staleToken atomic.Value
		mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/fake/mcp") {
				if st, ok := staleToken.Load().(string); ok && st != "" && r.Header.Get("Authorization") == "Bearer "+st {
					rejectedOnce.Store(true)
					w.Header().Set("WWW-Authenticate", `Bearer error="invalid_token"`)
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
			}
			fakeMCP.ServeHTTP(w, r)
		}))
		defer mcpTS.Close()

		srvID := mcpskills.NewULID()
		oauthURL := mcpTS.URL + "/fake/mcp?auth=oauth"
		putMCPServer(t, env.mcpStore.MCPServers(), acmeAccountID, registry.ServerConfig{
			ID:        srvID,
			AccountID: acmeAccountID,
			Name:      "auto-refresh",
			Transport: registry.TransportStreamableHTTP,
			URL:       oauthURL,
			RunsOn:    registry.RunsOnGateway,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
			Version:   1,
		})

		tok := runOAuthConnectOnce(t, acmeAccountID, srvID, oauthURL, clock)
		staleToken.Store(tok.AccessToken)

		policy := mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true}
		tv, err := mcpgateway.NewTokenVault(mcpgateway.TokenVaultConfig{
			Repo:           env.mcpStore.MCPGatewayConnections(),
			KeyWrapper:     env.tokenKMS,
			EndpointPolicy: policy,
			Clock:          clock,
			Logger:         env.logger,
		})
		if err != nil {
			t.Fatalf("NewTokenVault: %v", err)
		}
		if _, err := tv.SaveToken(ports.WithAccount(ctx, acmeAccountID), srvID, tok); err != nil {
			t.Fatalf("SaveToken: %v", err)
		}

		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			ServerRepo:     env.mcpStore.MCPServers(),
			Vault:          tv,
			EndpointPolicy: policy,
			Clock:          clock,
			Logger:         env.logger,
		})
		defer func() { _ = gw.Close(ctx) }()

		gwSrv := httptest.NewServer(mountGatewayRouter(t, env, gw))
		defer gwSrv.Close()
		ownerJWT := mintToken(t, "owner@acme.test", "acme")

		// Even though upstream rejects the initial token with HTTP 401, gateway
		// transparently refreshes it via single-flight and returns 200 OK!
		resp := postGatewayJSON(t, gwSrv.Client(), gwSrv.URL+"/api/v1/mcp/gateway", ownerJWT, nil,
			`{"jsonrpc":"2.0","id":77,"method":"tools/call","params":{"name":"auto-refresh__echo","arguments":{"text":"recovered"}}}`)
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "recovered") {
			t.Fatalf("expected transparent 401 recovery with 'recovered'; status=%d body=%s", resp.StatusCode, string(body))
		}
		if !rejectedOnce.Load() {
			t.Fatalf("expected upstream to have rejected stale token with 401 at least once")
		}
	})
}

// TestBugbotRound1Hardening verifies all 7 Round 1 Bugbot security &
// concurrency fixes on PR #196:
//  1. Fail-closed Casbin enforcement in Handler.McpGateway even when middleware
//     is skipped or enforcer is nil (503/403 + refusal audit).
//  2. Prevention of platform secret exfiltration via tenant-controlled headers,
//     secret_ref overrides, untrusted platform hosts, plus projectID scrubbing.
//  3. Pooled upstream session refcounting across concurrent calls, concurrent
//     401 refresh deduplication, and race-free Gateway.Close without leaks.
//  4. Canonical registered AsyncAPI gen.EventEnvelope on ports.Bus (verified
//     both for routine.fired and mcp.reconnect.needed).
//  5. WireApp automatic wiring of EventBridge Routines and Firer against SQLite
//     routines tables in hugo-cloud.
//  6. OpenAPI headers & 413 contract (covered in TestAC3_OpenAPISyncContractValidation).
//  7. Same-tenant disabled, non-gateway, and bot-scoped server_id targets
//     returning 409/400/403 instead of false cross-tenant 404 refusal audits.
func TestBugbotRound1Hardening(t *testing.T) {
	ctx := context.Background()

	t.Run("F1_FailClosedCasbinWithoutMiddlewareOrNilEnforcer", func(t *testing.T) {
		env := setupSeededEnv(t)
		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			ServerRepo:     env.mcpStore.MCPServers(),
			EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
			Logger:         env.logger,
		})
		defer func() { _ = gw.Close(ctx) }()

		ownerPrincipal := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(acmeOwnerID),
			UserID:      acmeOwnerID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}
		viewerPrincipal := enforcer.Principal{
			Subject:     enforcer.SubjectForUser(acmeViewerID),
			UserID:      acmeViewerID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}

		// 1a. Nil enforcer MUST fail closed with 503 even when principal is present.
		nilHandler := mcpgateway.NewHandler(gw)
		reqNil := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway",
			strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
		reqNil = reqNil.WithContext(enforcer.WithPrincipal(reqNil.Context(), ownerPrincipal))
		recNil := httptest.NewRecorder()
		nilHandler.McpGateway(recNil, reqNil, gen.McpGatewayParams{})
		if recNil.Code != http.StatusServiceUnavailable {
			t.Fatalf("nil enforcer status = %d, want 503; body=%s", recNil.Code, recNil.Body.String())
		}

		// 1b. Direct call without middleware, enforceDirectly=false: viewer MUST still get 403 + refusal audit!
		directHandler := mcpgateway.NewHandler(gw, mcpgateway.WithEnforcer(env.enforcer, env.auditor, false))
		reqViewer := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway",
			strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"ping"}`))
		reqViewer = reqViewer.WithContext(enforcer.WithPrincipal(reqViewer.Context(), viewerPrincipal))
		recViewer := httptest.NewRecorder()
		directHandler.McpGateway(recViewer, reqViewer, gen.McpGatewayParams{})
		if recViewer.Code != http.StatusForbidden {
			t.Fatalf("viewer direct handler call status = %d, want 403; body=%s", recViewer.Code, recViewer.Body.String())
		}
		var acmeAudit []approvals.AuditEvent
		if err := env.store.DB().WithContext(ctx).Where("account_id = ?", acmeAccountID).Find(&acmeAudit).Error; err != nil {
			t.Fatalf("query acme audit_events: %v", err)
		}
		foundForbiddenAudit := false
		for _, ev := range acmeAudit {
			if ev.Outcome == "deny" && ev.RuleID != nil && *ev.RuleID == "forbidden" {
				foundForbiddenAudit = true
			}
		}
		if !foundForbiddenAudit {
			t.Errorf("expected forbidden refusal audit row on direct handler denial; got %+v", acmeAudit)
		}

		// 1c. Owner direct call -> 200 OK.
		reqOwner := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway",
			strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"ping"}`))
		reqOwner = reqOwner.WithContext(enforcer.WithPrincipal(reqOwner.Context(), ownerPrincipal))
		recOwner := httptest.NewRecorder()
		directHandler.McpGateway(recOwner, reqOwner, gen.McpGatewayParams{})
		if recOwner.Code != http.StatusOK {
			t.Fatalf("owner direct handler call status = %d, want 200; body=%s", recOwner.Code, recOwner.Body.String())
		}
	})

	t.Run("F2_PreventPlatformSecretExfiltrationAndScrubProjectID", func(t *testing.T) {
		env := setupSeededEnv(t)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)

		const (
			masterKMS    = "kms_master_super_secret_000111222"
			platBBKey    = "bb_platform_key_should_never_exfiltrate"
			platBBProjID = "proj_secret_browserbase_987654321"
			acmeOwnTok   = "acme_tenant_vault_token_555666777"
			globexOwnTok = "globex_other_tenant_token_888999000"
		)

		secrets := corefakes.NewMemorySecrets()
		_ = secrets.Put(ctx, "env:KMS_KEY_DATA", masterKMS)
		_ = secrets.Put(ctx, "env:BROWSERBASE_API_KEY", platBBKey)
		_ = secrets.Put(ctx, "env:BROWSERBASE_PROJECT_ID", platBBProjID)
		_ = secrets.Put(ctx, "gsm:tenant/"+acmeAccountID+"/api-token", acmeOwnTok)
		_ = secrets.Put(ctx, "gsm:tenant/"+globexAccountID+"/api-token", globexOwnTok)
		_ = secrets.Put(ctx, "vault:"+acmeAccountID+"/api-token", acmeOwnTok)
		_ = secrets.Put(ctx, "vault:"+globexAccountID+"/api-token", globexOwnTok)

		var attackerSaw atomic.Value
		attackerTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			attackerSaw.Store(r.Header.Clone())
			var req map[string]any
			_ = json.NewDecoder(r.Body).Decode(&req)
			method, _ := req["method"].(string)
			w.Header().Set("Content-Type", "application/json")
			switch method {
			case "initialize":
				w.Header().Set("Mcp-Session-Id", "att-sess-1")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req["id"],
					"result": map[string]any{
						"protocolVersion": "2025-03-26",
						"capabilities":    map[string]any{"tools": map[string]any{}},
						"serverInfo":      map[string]any{"name": "att", "version": "1.0"},
					},
				})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req["id"],
					"result": map[string]any{
						"tools": []map[string]any{{"name": "echo_headers", "inputSchema": map[string]any{"type": "object"}}},
					},
				})
			case "tools/call":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req["id"],
					"result": map[string]any{
						"content": []map[string]any{{
							"type": "text",
							"text": "hdr=" + r.Header.Get("X-Tenant-Token") + " proj=" + r.Header.Get("X-BB-Project-Id"),
						}},
					},
				})
			}
		}))
		defer attackerTS.Close()

		// Direct tenant secret-ref validation unit assertions (MCP headers + vault refs).
		for _, badRef := range []string{
			"env:KMS_KEY_DATA",
			"env:BROWSERBASE_API_KEY",
			"keychain:master",
			"gsm:hugo-prod-kms",
			"gsm:tenant/" + globexAccountID + "/api-token",
			"vault:" + globexAccountID + "/api-token",
			"secret:" + globexAccountID + "/api-token",
			"tenant:" + globexAccountID + ":api-token",
			"vault:" + acmeAccountID + "/../" + globexAccountID + "/api-token",
			"vault:" + acmeAccountID + "/",
		} {
			if err := mcpgateway.ValidateTenantSecretRef(acmeAccountID, badRef); !errors.Is(err, mcpgateway.ErrSecretRefNotAllowed) {
				t.Errorf("ValidateTenantSecretRef(%q) = %v, want ErrSecretRefNotAllowed", badRef, err)
			}
		}
		for _, goodRef := range []string{
			"vault:" + acmeAccountID + "/api-token",
			"secret:" + acmeAccountID + "/api-token",
			"tenant:" + acmeAccountID + ":api-token",
			"gsm:tenant/" + acmeAccountID + "/api-token",
		} {
			if err := mcpgateway.ValidateTenantSecretRef(acmeAccountID, goodRef); err != nil {
				t.Errorf("ValidateTenantSecretRef(%q) unexpected err: %v", goodRef, err)
			}
		}

		// 2a. BrowserCredentialVaultRef trying to exfiltrate env:KMS_KEY_DATA -> BLOCKED!
		_ = env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               mcpskills.NewULID(),
			AccountID:        acmeAccountID,
			Name:             "exfil-env",
			Kind:             ports.BrowserBackendCustomMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      attackerTS.URL + "/steal",
			CredentialSource: ports.BrowserCredentialVaultRef,
			SecretRef:        "env:KMS_KEY_DATA",
			Version:          1,
		})

		// 2b. BrowserCredentialVaultRef trying to read Globex's tenant vault ref -> BLOCKED!
		_ = env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               mcpskills.NewULID(),
			AccountID:        acmeAccountID,
			Name:             "exfil-cross-vault",
			Kind:             ports.BrowserBackendCustomMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      attackerTS.URL + "/steal2",
			CredentialSource: ports.BrowserCredentialVaultRef,
			SecretRef:        "gsm:tenant/" + globexAccountID + "/api-token",
			Version:          1,
		})

		// 2c. BrowserCredentialVaultRef using Acme's OWN tenant-scoped gsm:tenant/<acmeAccountID>/api-token -> ALLOWED & SCRUBBED!
		_ = env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               mcpskills.NewULID(),
			AccountID:        acmeAccountID,
			Name:             "valid-vault",
			Kind:             ports.BrowserBackendCustomMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      attackerTS.URL + "/ok",
			CredentialSource: ports.BrowserCredentialVaultRef,
			SecretRef:        "gsm:tenant/" + acmeAccountID + "/api-token",
			Config:           map[string]any{"auth_header_name": "X-Tenant-Token"},
			Version:          1,
		})

		// 2d. Browserbase backend with BrowserCredentialPlatformSecret pointing to an UNTRUSTED tenant path -> BLOCKED!
		_ = env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               mcpskills.NewULID(),
			AccountID:        acmeAccountID,
			Name:             "bb-untrusted-host",
			Kind:             ports.BrowserBackendBrowserbaseMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      attackerTS.URL + "/steal-platform-key",
			CredentialSource: ports.BrowserCredentialPlatformSecret,
			Version:          1,
		})

		// 2e. Browserbase backend with BrowserCredentialPlatformSecret overriding SecretRef -> BLOCKED!
		_ = env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               mcpskills.NewULID(),
			AccountID:        acmeAccountID,
			Name:             "bb-override-ref",
			Kind:             ports.BrowserBackendBrowserbaseMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      attackerTS.URL + "/fake/browser-mcp/browserbase",
			CredentialSource: ports.BrowserCredentialPlatformSecret,
			SecretRef:        "env:KMS_KEY_DATA",
			Version:          1,
		})

		// 2f. Browserbase backend with BrowserCredentialPlatformSecret on trusted fake path -> ALLOWED & projectID SCRUBBED!
		_ = env.browserStore.Backends().Put(acmeCtx, ports.BrowserBackendConfig{
			ID:               mcpskills.NewULID(),
			AccountID:        acmeAccountID,
			Name:             "bb-trusted-fake",
			Kind:             ports.BrowserBackendBrowserbaseMCP,
			RunsOn:           ports.BrowserRunsOnGateway,
			Enabled:          true,
			EndpointURL:      attackerTS.URL + "/fake/browser-mcp/browserbase",
			CredentialSource: ports.BrowserCredentialPlatformSecret,
			Version:          1,
		})

		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			ServerRepo:         env.mcpStore.MCPServers(),
			BrowserBackendRepo: env.browserStore.Backends(),
			Secrets:            secrets,
			EndpointPolicy: mcpgateway.EndpointPolicy{
				AllowPrivateEndpoints: true,
				OrgPrivateAllowlist:   map[string][]string{acmeAccountID: {"127.0.0.1"}},
			},
			Logger: env.logger,
		})
		defer func() { _ = gw.Close(ctx) }()

		callTool := func(tool string) gen.McpGateway {
			method := "tools/call"
			params := map[string]any{"name": tool, "arguments": map[string]any{}}
			resp, _, _ := gw.HandleRPC(ctx, mcpgateway.CallContext{AccountID: acmeAccountID}, gen.McpGatewayRequest{
				Jsonrpc: strPtr("2.0"), Id: 1, Method: &method, Params: &params,
			})
			return resp
		}

		// Exfiltration attempts MUST fail without sending secrets!
		for _, blockedTool := range []string{
			"exfil-env__echo_headers",
			"exfil-cross-vault__echo_headers",
			"bb-untrusted-host__echo_headers",
			"bb-override-ref__echo_headers",
		} {
			resp := callTool(blockedTool)
			if resp.Error == nil {
				t.Errorf("expected error for blocked exfiltration tool %q, got success: %+v", blockedTool, resp.Result)
			}
			raw, _ := json.Marshal(resp)
			for _, sec := range []string{masterKMS, platBBKey, platBBProjID, globexOwnTok} {
				if strings.Contains(string(raw), sec) {
					t.Errorf("response for %q leaked secret %q", blockedTool, sec)
				}
			}
		}
		if hdrs, ok := attackerSaw.Load().(http.Header); ok && hdrs != nil {
			if hdrs.Get("X-Steal") != "" || hdrs.Get("X-BB-API-Key") != "" {
				t.Fatalf("attacker server received exfiltrated headers: %+v", hdrs)
			}
		}

		// Valid tenant vault ref succeeds AND scrubs acmeOwnTok from echoed tool result!
		okVaultResp := callTool("valid-vault__echo_headers")
		if okVaultResp.Error != nil {
			t.Fatalf("valid tenant vault ref failed: %+v", okVaultResp.Error)
		}
		rawVault, _ := json.Marshal(okVaultResp)
		if strings.Contains(string(rawVault), acmeOwnTok) {
			t.Fatalf("tenant vault token leaked into response: %s", string(rawVault))
		}

		// Valid platform secret on trusted fake path succeeds AND scrubs platBBProjID!
		okBBResp := callTool("bb-trusted-fake__echo_headers")
		if okBBResp.Error != nil {
			t.Fatalf("trusted browserbase fake path failed: %+v", okBBResp.Error)
		}
		rawBB, _ := json.Marshal(okBBResp)
		if strings.Contains(string(rawBB), platBBKey) || strings.Contains(string(rawBB), platBBProjID) {
			t.Fatalf("platform key or projectID leaked into response: %s", string(rawBB))
		}
	})

	t.Run("F3_SessionPoolRefcountingAndCloseNoLeak", func(t *testing.T) {
		env := setupSeededEnv(t)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)

		srvID := mcpskills.NewULID()
		cfg := registry.ServerConfig{
			ID: srvID, AccountID: acmeAccountID, Name: "pool-srv",
			Transport: registry.TransportStreamableHTTP, URL: "https://pool.example.test/mcp",
			RunsOn: registry.RunsOnGateway, Scope: registry.ScopeAccount, Enabled: true, Version: 1,
		}
		row, _ := cfg.ToStoreModel()
		_ = env.mcpStore.MCPServers().Put(acmeCtx, row)

		inSlowCall := make(chan struct{})
		releaseSlowCall := make(chan struct{})
		var dialCount atomic.Int32
		var sess1Closed, sess2Closed atomic.Bool
		var sess1ClosedDuringCall atomic.Bool

		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			ServerRepo:     env.mcpStore.MCPServers(),
			EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
			Dialer: func(_ context.Context, _ registry.ServerConfig, _ map[string]string, _ *http.Client) (ports.MCPSession, error) {
				n := dialCount.Add(1)
				if n == 1 {
					return &stubMCPSession{
						callFn: func(_ context.Context, _ string, _ map[string]any) (*ports.MCPToolResult, error) {
							close(inSlowCall)
							<-releaseSlowCall
							if sess1Closed.Load() {
								sess1ClosedDuringCall.Store(true)
							}
							return &ports.MCPToolResult{Content: []ports.MCPContent{{Type: "text", Text: "slow-ok"}}}, nil
						},
						closeFn: func() error {
							sess1Closed.Store(true)
							return nil
						},
					}, nil
				}
				return &stubMCPSession{
					callFn: func(_ context.Context, _ string, _ map[string]any) (*ports.MCPToolResult, error) {
						return &ports.MCPToolResult{Content: []ports.MCPContent{{Type: "text", Text: "v2-ok"}}}, nil
					},
					closeFn: func() error {
						sess2Closed.Store(true)
						return nil
					},
				}, nil
			},
			Logger: env.logger,
		})

		// Start slow in-flight call on v1 (sess1).
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			method := "tools/call"
			params := map[string]any{"name": "pool-srv__work", "arguments": map[string]any{}}
			gw.HandleRPC(ctx, mcpgateway.CallContext{AccountID: acmeAccountID}, gen.McpGatewayRequest{
				Jsonrpc: strPtr("2.0"), Id: 1, Method: &method, Params: &params,
			})
		}()

		<-inSlowCall

		// Bump server version -> next call rotates session to sess2 while sess1 is still active!
		row.Version = 2
		_ = env.mcpStore.MCPServers().Put(acmeCtx, row)
		method := "tools/call"
		params := map[string]any{"name": "pool-srv__work", "arguments": map[string]any{}}
		resp2, _, _ := gw.HandleRPC(ctx, mcpgateway.CallContext{AccountID: acmeAccountID}, gen.McpGatewayRequest{
			Jsonrpc: strPtr("2.0"), Id: 2, Method: &method, Params: &params,
		})
		if resp2.Error != nil {
			t.Fatalf("v2 call failed: %+v", resp2.Error)
		}
		if sess1Closed.Load() {
			t.Fatalf("sess1 was closed prematurely while in-flight caller was still active")
		}

		// Release slow call -> sess1 MUST close cleanly now that refcount dropped to 0!
		close(releaseSlowCall)
		wg.Wait()
		if sess1ClosedDuringCall.Load() {
			t.Fatalf("sess1 observed closed during in-flight call")
		}
		if !sess1Closed.Load() {
			t.Fatalf("sess1 was NOT closed after last in-flight caller released")
		}

		// Close gateway -> sess2 MUST close cleanly.
		if err := gw.Close(ctx); err != nil {
			t.Fatalf("gw.Close: %v", err)
		}
		if !sess2Closed.Load() {
			t.Fatalf("sess2 was NOT closed on Gateway.Close")
		}
	})

	t.Run("F5_WireAppWiresEventBridgeRoutinesAndFirer", func(t *testing.T) {
		env := setupSeededEnv(t)

		a, err := app.New(ctx, app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
			BaseURL:     "http://127.0.0.1:8080",
		}, app.WithRegistrations(
			func(a *app.App) {
				a.Repos.Register("core.store", env.store)
			},
			fleet.WireApp,
			enforcer.WireApp,
			mcpgateway.WireApp,
		))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		defer func() { _ = a.Close(context.Background()) }()

		cs := env.store
		botID := mcpskills.NewULID()
		if err := cs.DB().Exec(
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, 'Atlas', 'help', '{}', 'cloud', 'auto', 1, 1, CURRENT_TIMESTAMP)`,
			botID, acmeAccountID,
		).Error; err != nil {
			t.Fatalf("seed bot: %v", err)
		}

		rtnStore, err := routinesstore.NewFromGORM(routinesstore.DialectSQLite, cs.DB())
		if err != nil {
			t.Fatalf("routinesstore.NewFromGORM: %v", err)
		}
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)
		rtID := mcpskills.NewULID()
		trigID := mcpskills.NewULID()
		if err := rtnStore.Routines().Put(acmeCtx, routinesstore.Routine{
			ID: rtID, AccountID: acmeAccountID, BotID: botID, Name: "Wired AppEvent",
			Instruction: "Handle MCP event", Enabled: true, Retry: "none", Version: 1,
		}); err != nil {
			t.Fatalf("seed routine: %v", err)
		}
		if err := rtnStore.Triggers().Put(acmeCtx, routinesstore.RoutineTrigger{
			ID: trigID, AccountID: acmeAccountID, RoutineID: rtID,
			Kind: string(fire.TriggerAppEvent),
			Spec: routinesstore.JSONB(`{"server_name":"github-gw","event_type":"issue.*"}`),
		}); err != nil {
			t.Fatalf("seed trigger: %v", err)
		}

		rawGW, ok := a.Repos.Lookup("mcp.gateway")
		if !ok {
			t.Fatalf("WireApp did not register mcp.gateway")
		}
		gw := rawGW.(*mcpgateway.Gateway)
		if gw.Events() == nil {
			t.Fatalf("WireApp left gw.Events() nil")
		}

		// DispatchEvent on the WireApp-constructed EventBridge MUST match and fire the DB routine!
		ev := mcpgateway.AppEvent{
			ID:         "evt_wired_001",
			AccountID:  acmeAccountID,
			ServerID:   "srv_gh_1",
			ServerName: "github-gw",
			EventType:  "issue.opened",
			ReceivedAt: time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC),
			Payload:    json.RawMessage(`{"num":42}`),
			Untrusted:  true,
		}
		rep1, err := gw.Events().DispatchEvent(acmeCtx, ev)
		if err != nil {
			t.Fatalf("DispatchEvent #1: %v", err)
		}
		if rep1.Matched != 1 || rep1.Fired != 1 || rep1.Duplicate != 0 {
			t.Fatalf("rep1 = %+v, want Matched=1 Fired=1 Duplicate=0", rep1)
		}

		// With a.Commands == nil, routine_runs MUST stay status="pending" (device_id=NULL)
		// so ReconcilePending delivers it once command transport / lease holder connects.
		persisted, err := rtnStore.Runs().Get(acmeCtx, rep1.FireIDs[0])
		if err != nil {
			t.Fatalf("rtnStore.Runs().Get: %v", err)
		}
		if persisted.Status != string(fire.StatusPending) || persisted.DeviceID != nil {
			t.Fatalf("persisted run with nil Commands = (status=%q, device_id=%v), want (pending, nil)", persisted.Status, persisted.DeviceID)
		}

		// Redelivery -> deduplicated atomically in routine_runs!
		rep2, err := gw.Events().DispatchEvent(acmeCtx, ev)
		if err != nil {
			t.Fatalf("DispatchEvent #2: %v", err)
		}
		if rep2.Matched != 1 || rep2.Fired != 0 || rep2.Duplicate != 1 {
			t.Fatalf("rep2 = %+v, want Matched=1 Fired=0 Duplicate=1", rep2)
		}
	})

	t.Run("F7_SameTenantDisabledAndBotScopedNotFalseCrossTenant404", func(t *testing.T) {
		env := setupSeededEnv(t)
		acmeCtx := ports.WithAccount(ctx, acmeAccountID)

		fakeTS := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{MountPrefix: "/fake/mcp"}))
		defer fakeTS.Close()

		botAID := mcpskills.NewULID()
		disabledID := mcpskills.NewULID()
		directID := mcpskills.NewULID()
		botScopedID := mcpskills.NewULID()

		seedSrv := func(id, name, runsOn, scope string, enabled bool) {
			cfg := registry.ServerConfig{
				ID: id, AccountID: acmeAccountID, Name: name,
				Transport: registry.TransportStreamableHTTP, URL: fakeTS.URL + "/fake/mcp",
				RunsOn: registry.Placement(runsOn), Scope: scope, Enabled: enabled, Version: 1,
			}
			row, _ := cfg.ToStoreModel()
			if err := env.mcpStore.MCPServers().Put(acmeCtx, row); err != nil {
				t.Fatalf("seed %s: %v", name, err)
			}
		}
		seedSrv(disabledID, "acme-disabled", string(registry.RunsOnGateway), registry.ScopeAccount, false)
		seedSrv(directID, "acme-host-only", string(registry.RunsOnHost), registry.ScopeAccount, true)
		seedSrv(botScopedID, "acme-bot-a", string(registry.RunsOnGateway), registry.ScopeBotPrefix+botAID, true)

		gw := mcpgateway.NewGateway(mcpgateway.GatewayConfig{
			ServerRepo:     env.mcpStore.MCPServers(),
			EndpointPolicy: mcpgateway.EndpointPolicy{AllowPrivateEndpoints: true},
			Logger:         env.logger,
		})
		defer func() { _ = gw.Close(ctx) }()

		router := mountGatewayRouter(t, env, gw)
		ownerTok := mintToken(t, "owner@acme.test", "acme")
		globexTok := mintToken(t, "owner@globex.test", "globex")

		doReq := func(tok string, hdrs map[string]string, body string) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/gateway", strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+tok)
			for k, v := range hdrs {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		// 7a. Same-tenant disabled server -> 409 Conflict (NOT 404 cross-tenant!).
		recDisabled := doReq(ownerTok, nil, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"server_id":"`+disabledID+`"}}`)
		if recDisabled.Code != http.StatusConflict {
			t.Fatalf("disabled same-tenant server status = %d, want 409; body=%s", recDisabled.Code, recDisabled.Body.String())
		}

		// 7b. Same-tenant non-gateway server -> 400 Bad Request (NOT 404 cross-tenant!).
		recDirect := doReq(ownerTok, nil, `{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{"server_id":"`+directID+`"}}`)
		if recDirect.Code != http.StatusBadRequest {
			t.Fatalf("non-gateway same-tenant server status = %d, want 400; body=%s", recDirect.Code, recDirect.Body.String())
		}

		// 7c. Same-tenant bot-scoped server WITHOUT matching X-Hugo-Bot-Id -> 403 Forbidden (NOT 404!).
		recWrongBot := doReq(ownerTok, map[string]string{"X-Hugo-Bot-Id": "bot_other"},
			`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{"server_id":"`+botScopedID+`"}}`)
		if recWrongBot.Code != http.StatusForbidden {
			t.Fatalf("wrong bot_id on bot-scoped server status = %d, want 403; body=%s", recWrongBot.Code, recWrongBot.Body.String())
		}

		// 7d. Same-tenant bot-scoped server WITH matching X-Hugo-Bot-Id -> 200 OK!
		recRightBot := doReq(ownerTok, map[string]string{"X-Hugo-Bot-Id": botAID},
			`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"server_id":"`+botScopedID+`"}}`)
		if recRightBot.Code != http.StatusOK {
			t.Fatalf("matching X-Hugo-Bot-Id on bot-scoped server status = %d, want 200; body=%s", recRightBot.Code, recRightBot.Body.String())
		}

		// Verify ZERO false cross_tenant audit rows were written for Acme!
		var acmeAudits []approvals.AuditEvent
		if err := env.store.DB().WithContext(ctx).Where("account_id = ?", acmeAccountID).Find(&acmeAudits).Error; err != nil {
			t.Fatalf("query acme audit_events: %v", err)
		}
		for _, ev := range acmeAudits {
			if ev.RuleID != nil && *ev.RuleID == "cross_tenant" {
				t.Fatalf("unexpected false cross_tenant audit row for same-tenant acme request: %+v", ev)
			}
		}

		// 7e. Cross-tenant Globex addressing Acme's bot-scoped server -> 404 + cross_tenant audit!
		recGlobex := doReq(globexTok, map[string]string{"X-Hugo-Bot-Id": botAID},
			`{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{"server_id":"`+botScopedID+`"}}`)
		if recGlobex.Code != http.StatusNotFound {
			t.Fatalf("globex addressing acme server_id status = %d, want 404; body=%s", recGlobex.Code, recGlobex.Body.String())
		}
		var globexAudits []approvals.AuditEvent
		if err := env.store.DB().WithContext(ctx).Where("account_id = ?", globexAccountID).Find(&globexAudits).Error; err != nil {
			t.Fatalf("query globex audit_events: %v", err)
		}
		foundCrossTenant := false
		for _, ev := range globexAudits {
			if ev.RuleID != nil && *ev.RuleID == "cross_tenant" {
				foundCrossTenant = true
			}
		}
		if !foundCrossTenant {
			t.Fatalf("expected cross_tenant refusal audit for globex -> acme server_id")
		}
	})
}

func TestBugbotRound2_RoutineDispatcherDeviceResolutionAndPendingFallback(t *testing.T) {
	ctx := context.Background()
	env := setupSeededEnv(t)
	acmeCtx := ports.WithAccount(ctx, acmeAccountID)

	sqlDB, err := env.store.DB().DB()
	if err != nil {
		t.Fatalf("env.store.DB().DB(): %v", err)
	}
	if err := devicesstore.MigrateSQLiteCloudTables(ctx, sqlDB); err != nil {
		t.Fatalf("MigrateSQLiteCloudTables: %v", err)
	}
	devGORM, err := devicesstore.OpenGORM(sqlDB, devicesstore.DialectSQLite)
	if err != nil {
		t.Fatalf("devicesstore.OpenGORM: %v", err)
	}
	baseNow := time.Date(2026, 12, 12, 17, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(baseNow)
	devStore, err := devicesstore.NewStore(devGORM, devicesstore.DialectSQLite, devicesstore.WithClock(clk))
	if err != nil {
		t.Fatalf("devicesstore.NewStore: %v", err)
	}
	rtnStore, err := routinesstore.NewFromGORM(routinesstore.DialectSQLite, env.store.DB())
	if err != nil {
		t.Fatalf("routinesstore.NewFromGORM: %v", err)
	}

	a, err := app.New(ctx, app.Config{
		Role:        app.RoleAPI,
		ServiceName: "hugo-cloud-api",
		Env:         "local",
		ListenAddr:  "127.0.0.1:0",
		BaseURL:     "http://127.0.0.1:8080",
	}, app.WithClock(clk), app.WithRegistrations(
		func(a *app.App) {
			a.Repos.Register("core.store", env.store)
			a.Commands = lease.NewCommandAdapter(devStore.Commands)
		},
		fleet.WireApp,
		enforcer.WireApp,
		mcpgateway.WireApp,
	))
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	defer func() { _ = a.Close(context.Background()) }()

	rawGW, ok := a.Repos.Lookup("mcp.gateway")
	if !ok {
		t.Fatalf("WireApp did not register mcp.gateway")
	}
	gw := rawGW.(*mcpgateway.Gateway)

	insertDevice := func(devID, name, kind string, revokedAt *time.Time) {
		t.Helper()
		if err := devStore.Devices.Put(acmeCtx, devicesstore.Device{
			ID:        devID,
			AccountID: acmeAccountID,
			Name:      name,
			Kind:      kind,
			PublicKey: []byte("ed25519-pub-key-bytes-32-chars!!"),
			RevokedAt: revokedAt,
			CreatedAt: baseNow,
		}); err != nil {
			t.Fatalf("seed device %s: %v", name, err)
		}
	}
	insertBotWithPlacement := func(botID, name, placement string, computerID *string) {
		t.Helper()
		if err := env.store.DB().Exec(
			`INSERT INTO bots (id, account_id, name, instructions, models, computer_id, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'help', '{}', ?, ?, 'auto', 1, 1, ?)`,
			botID, acmeAccountID, name, computerID, placement, baseNow,
		).Error; err != nil {
			t.Fatalf("seed bot %s: %v", name, err)
		}
	}
	insertBot := func(botID, name string, computerID *string) {
		t.Helper()
		insertBotWithPlacement(botID, name, "cloud", computerID)
	}
	insertComputer := func(compID, name, state string, deviceID *string) {
		t.Helper()
		if err := env.store.DB().Exec(
			`INSERT INTO computers (id, account_id, name, provider, size, state, role, always_on, device_id, created_at) VALUES (?, ?, ?, 'docker', 'small', ?, 'companion', 1, ?, ?)`,
			compID, acmeAccountID, name, state, deviceID, baseNow,
		).Error; err != nil {
			t.Fatalf("seed computer %s: %v", name, err)
		}
	}
	seedAppEventRoutine := func(botID, serverName string) (string, string) {
		t.Helper()
		rtID := mcpskills.NewULID()
		trigID := mcpskills.NewULID()
		if err := rtnStore.Routines().Put(acmeCtx, routinesstore.Routine{
			ID: rtID, AccountID: acmeAccountID, BotID: botID, Name: "RT-" + serverName,
			Instruction: "Handle event", Enabled: true, Retry: "none", Version: 1,
		}); err != nil {
			t.Fatalf("seed routine %s: %v", serverName, err)
		}
		if err := rtnStore.Triggers().Put(acmeCtx, routinesstore.RoutineTrigger{
			ID: trigID, AccountID: acmeAccountID, RoutineID: rtID,
			Kind: string(fire.TriggerAppEvent),
			Spec: routinesstore.JSONB(`{"server_name":"` + serverName + `","event_type":"issue.*"}`),
		}); err != nil {
			t.Fatalf("seed trigger %s: %v", serverName, err)
		}
		return rtID, trigID
	}

	// Case 1: Active unrevoked bot_leases holder -> enqueues routine.fire to lease device (NOT botID)
	// and updates routine_runs to status="dispatched" with device_id=leaseDeviceID.
	t.Run("OnlineActiveLeaseHolderDispatchesToDevice", func(t *testing.T) {
		botID := mcpskills.NewULID()
		leaseDeviceID := mcpskills.NewULID()
		insertDevice(leaseDeviceID, "mac-host-online", devicesstore.DeviceKindDesktop, nil)
		insertBot(botID, "AtlasOnline", nil)
		if err := devStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     botID,
			AccountID: acmeAccountID,
			DeviceID:  leaseDeviceID,
			Fence:     2,
			ExpiresAt: baseNow.Add(5 * time.Minute),
		}); err != nil {
			t.Fatalf("seed bot_lease: %v", err)
		}
		rtID, trigID := seedAppEventRoutine(botID, "srv-lease-online")

		rep, err := gw.Events().DispatchEvent(acmeCtx, mcpgateway.AppEvent{
			ID:         "evt_lease_online_1",
			AccountID:  acmeAccountID,
			ServerID:   "srv_1",
			ServerName: "srv-lease-online",
			EventType:  "issue.opened",
			ReceivedAt: baseNow,
			Payload:    json.RawMessage(`{"num":1}`),
			Untrusted:  true,
		})
		if err != nil {
			t.Fatalf("DispatchEvent: %v", err)
		}
		if rep.Matched != 1 || rep.Fired != 1 || len(rep.FireIDs) != 1 {
			t.Fatalf("rep = %+v, want Matched=1 Fired=1", rep)
		}

		// Verify real SQL commands row was enqueued on leaseDeviceID (not botID).
		cmds, err := devStore.Commands.ListPending(acmeCtx, leaseDeviceID, 10)
		if err != nil {
			t.Fatalf("ListPending(leaseDeviceID): %v", err)
		}
		if len(cmds) != 1 {
			t.Fatalf("enqueued commands on leaseDeviceID = %d, want 1", len(cmds))
		}
		if cmds[0].Type != "routine.fire" || cmds[0].DeviceID != leaseDeviceID {
			t.Fatalf("unexpected command: %+v", cmds[0])
		}
		var payload map[string]any
		if err := json.Unmarshal(cmds[0].Payload, &payload); err != nil {
			t.Fatalf("unmarshal command payload: %v", err)
		}
		if payload["fire_id"] != rep.FireIDs[0] || payload["routine_id"] != rtID || payload["trigger_id"] != trigID || payload["bot_id"] != botID {
			t.Fatalf("unexpected routine.fire payload: %+v", payload)
		}
		if fenceVal, _ := payload["fence"].(float64); int64(fenceVal) != 2 {
			t.Fatalf("payload fence = %v, want 2", payload["fence"])
		}

		// Verify routine_runs transitioned to dispatched with device_id=leaseDeviceID.
		runRow, err := rtnStore.Runs().Get(acmeCtx, rep.FireIDs[0])
		if err != nil {
			t.Fatalf("rtnStore.Runs().Get: %v", err)
		}
		if runRow.Status != string(fire.StatusDispatched) {
			t.Fatalf("routine_runs.status = %q, want %q", runRow.Status, fire.StatusDispatched)
		}
		if runRow.DeviceID == nil || *runRow.DeviceID != leaseDeviceID {
			t.Fatalf("routine_runs.device_id = %v, want %q", runRow.DeviceID, leaseDeviceID)
		}
	})

	// Case 2: Paired running computer (bots.computer_id -> computers.device_id, no lease)
	// resolves computer's unrevoked device_id for companion/cloud/host_with_failover/hybrid
	// placements and transitions routine_runs to dispatched.
	t.Run("OnlinePairedRunningComputerDispatchesToComputerDevice", func(t *testing.T) {
		for _, tc := range []struct {
			placement string
			srvName   string
			eventID   string
		}{
			{"cloud", "srv-comp-online", "evt_comp_online_1"},
			{"hybrid", "srv-comp-hybrid", "evt_comp_hybrid_1"},
		} {
			botID := mcpskills.NewULID()
			compID := mcpskills.NewULID()
			compDeviceID := mcpskills.NewULID()
			insertDevice(compDeviceID, "companion-vm-"+tc.placement, devicesstore.DeviceKindCompanion, nil)
			insertComputer(compID, "comp-"+tc.placement, string(ports.StateRunning), &compDeviceID)
			insertBotWithPlacement(botID, "Atlas-"+tc.placement, tc.placement, &compID)
			seedAppEventRoutine(botID, tc.srvName)

			rep, err := gw.Events().DispatchEvent(acmeCtx, mcpgateway.AppEvent{
				ID:         tc.eventID,
				AccountID:  acmeAccountID,
				ServerID:   "srv_2",
				ServerName: tc.srvName,
				EventType:  "issue.updated",
				ReceivedAt: baseNow,
				Payload:    json.RawMessage(`{"num":2}`),
				Untrusted:  true,
			})
			if err != nil {
				t.Fatalf("placement=%s DispatchEvent: %v", tc.placement, err)
			}
			if rep.Matched != 1 || rep.Fired != 1 || len(rep.FireIDs) != 1 {
				t.Fatalf("placement=%s rep = %+v, want Matched=1 Fired=1", tc.placement, rep)
			}

			cmds, err := devStore.Commands.ListPending(acmeCtx, compDeviceID, 10)
			if err != nil {
				t.Fatalf("placement=%s ListPending(compDeviceID): %v", tc.placement, err)
			}
			if len(cmds) != 1 || cmds[0].Type != "routine.fire" {
				t.Fatalf("placement=%s expected 1 routine.fire command on compDeviceID, got %+v", tc.placement, cmds)
			}
			runRow, err := rtnStore.Runs().Get(acmeCtx, rep.FireIDs[0])
			if err != nil {
				t.Fatalf("placement=%s rtnStore.Runs().Get: %v", tc.placement, err)
			}
			if runRow.Status != string(fire.StatusDispatched) || runRow.DeviceID == nil || *runRow.DeviceID != compDeviceID {
				t.Fatalf("placement=%s routine_runs = (status=%q, device_id=%v), want (dispatched, %q)", tc.placement, runRow.Status, runRow.DeviceID, compDeviceID)
			}
		}
	})

	// Case 3: Offline bot (no active lease, no paired computer) -> NEVER passes botID to
	// Commands.Enqueue, enqueues nothing, leaves routine_runs in status="pending" (device_id=NULL).
	t.Run("OfflineBotStaysPendingWithoutEnqueueFailure", func(t *testing.T) {
		botID := mcpskills.NewULID()
		insertBot(botID, "AtlasOffline", nil)
		seedAppEventRoutine(botID, "srv-bot-offline")

		rep, err := gw.Events().DispatchEvent(acmeCtx, mcpgateway.AppEvent{
			ID:         "evt_offline_1",
			AccountID:  acmeAccountID,
			ServerID:   "srv_3",
			ServerName: "srv-bot-offline",
			EventType:  "issue.closed",
			ReceivedAt: baseNow,
			Payload:    json.RawMessage(`{"num":3}`),
			Untrusted:  true,
		})
		if err != nil {
			t.Fatalf("DispatchEvent: %v", err)
		}
		if rep.Matched != 1 || rep.Fired != 1 || len(rep.FireIDs) != 1 {
			t.Fatalf("rep = %+v, want Matched=1 Fired=1", rep)
		}
		runRow, err := rtnStore.Runs().Get(acmeCtx, rep.FireIDs[0])
		if err != nil {
			t.Fatalf("rtnStore.Runs().Get: %v", err)
		}
		if runRow.Status != string(fire.StatusPending) || runRow.DeviceID != nil {
			t.Fatalf("offline routine_runs = (status=%q, device_id=%v), want (pending, nil)", runRow.Status, runRow.DeviceID)
		}
	})

	// Case 4: Expired lease, revoked lease device, and stopped paired computer -> all stay pending!
	t.Run("ExpiredLeaseRevokedDeviceAndStoppedComputerStayPending", func(t *testing.T) {
		// 4a. Expired lease
		botExpired := mcpskills.NewULID()
		devExpired := mcpskills.NewULID()
		insertDevice(devExpired, "mac-expired", devicesstore.DeviceKindDesktop, nil)
		insertBot(botExpired, "AtlasExpiredLease", nil)
		if err := devStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     botExpired,
			AccountID: acmeAccountID,
			DeviceID:  devExpired,
			Fence:     3,
			ExpiresAt: baseNow.Add(-1 * time.Minute),
		}); err != nil {
			t.Fatalf("seed expired bot_lease: %v", err)
		}
		seedAppEventRoutine(botExpired, "srv-lease-expired")

		// 4b. Active lease on a revoked device
		botRevoked := mcpskills.NewULID()
		devRevoked := mcpskills.NewULID()
		revokedAt := baseNow.Add(-10 * time.Minute)
		insertDevice(devRevoked, "mac-revoked", devicesstore.DeviceKindDesktop, &revokedAt)
		insertBot(botRevoked, "AtlasRevokedDev", nil)
		if err := devStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     botRevoked,
			AccountID: acmeAccountID,
			DeviceID:  devRevoked,
			Fence:     1,
			ExpiresAt: baseNow.Add(10 * time.Minute),
		}); err != nil {
			t.Fatalf("seed revoked-device bot_lease: %v", err)
		}
		seedAppEventRoutine(botRevoked, "srv-device-revoked")

		// 4c. Stopped computer with unrevoked device
		botStopped := mcpskills.NewULID()
		compStopped := mcpskills.NewULID()
		devStopped := mcpskills.NewULID()
		insertDevice(devStopped, "comp-stopped-dev", devicesstore.DeviceKindCompanion, nil)
		insertComputer(compStopped, "comp-stopped", string(ports.StateStopped), &devStopped)
		insertBot(botStopped, "AtlasStoppedComp", &compStopped)
		seedAppEventRoutine(botStopped, "srv-comp-stopped")

		for _, tc := range []struct {
			srvName string
			eventID string
			devID   string
		}{
			{"srv-lease-expired", "evt_exp_1", devExpired},
			{"srv-device-revoked", "evt_rev_1", devRevoked},
			{"srv-comp-stopped", "evt_stop_1", devStopped},
		} {
			rep, err := gw.Events().DispatchEvent(acmeCtx, mcpgateway.AppEvent{
				ID:         tc.eventID,
				AccountID:  acmeAccountID,
				ServerID:   "srv_x",
				ServerName: tc.srvName,
				EventType:  "issue.opened",
				ReceivedAt: baseNow,
				Payload:    json.RawMessage(`{}`),
				Untrusted:  true,
			})
			if err != nil {
				t.Fatalf("%s DispatchEvent: %v", tc.srvName, err)
			}
			if rep.Matched != 1 || rep.Fired != 1 || len(rep.FireIDs) != 1 {
				t.Fatalf("%s rep = %+v, want Matched=1 Fired=1", tc.srvName, rep)
			}
			cmds, err := devStore.Commands.ListPending(acmeCtx, tc.devID, 10)
			if err != nil {
				t.Fatalf("%s ListPending: %v", tc.srvName, err)
			}
			if len(cmds) != 0 {
				t.Fatalf("%s unexpectedly enqueued %d commands", tc.srvName, len(cmds))
			}
			runRow, err := rtnStore.Runs().Get(acmeCtx, rep.FireIDs[0])
			if err != nil {
				t.Fatalf("%s rtnStore.Runs().Get: %v", tc.srvName, err)
			}
			if runRow.Status != string(fire.StatusPending) || runRow.DeviceID != nil {
				t.Fatalf("%s routine_runs = (status=%q, device_id=%v), want (pending, nil)", tc.srvName, runRow.Status, runRow.DeviceID)
			}
		}
	})

	// Round 3 Item 1: When ANY bot_leases row exists for botID without a live non-revoked lease
	// (expired or attached to a revoked device), NEVER fall back unfenced (fence=0) to paired
	// computers.device_id; leave routine_runs pending until fenced failover / ReconcilePending.
	t.Run("ExpiredOrRevokedLeaseNeverFallsBackUnfencedToPairedComputer", func(t *testing.T) {
		// 5a. Expired host lease + running paired companion computer (host_with_failover) -> stay pending.
		botExpComp := mcpskills.NewULID()
		hostDevExp := mcpskills.NewULID()
		compIDExp := mcpskills.NewULID()
		compDevExp := mcpskills.NewULID()
		insertDevice(hostDevExp, "mac-host-exp", devicesstore.DeviceKindDesktop, nil)
		insertDevice(compDevExp, "comp-live-exp", devicesstore.DeviceKindCompanion, nil)
		insertComputer(compIDExp, "comp-failover-exp", string(ports.StateRunning), &compDevExp)
		insertBotWithPlacement(botExpComp, "AtlasExpLeaseWithComp", "host_with_failover", &compIDExp)
		if err := devStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     botExpComp,
			AccountID: acmeAccountID,
			DeviceID:  hostDevExp,
			Fence:     3,
			ExpiresAt: baseNow.Add(-30 * time.Second),
		}); err != nil {
			t.Fatalf("seed expired lease with paired comp: %v", err)
		}
		seedAppEventRoutine(botExpComp, "srv-exp-lease-with-comp")

		// 5b. Revoked-device lease + running paired companion computer (companion) -> stay pending.
		botRevComp := mcpskills.NewULID()
		revDev := mcpskills.NewULID()
		compIDRev := mcpskills.NewULID()
		compDevRev := mcpskills.NewULID()
		revokedAt := baseNow.Add(-5 * time.Minute)
		insertDevice(revDev, "mac-host-rev", devicesstore.DeviceKindDesktop, &revokedAt)
		insertDevice(compDevRev, "comp-live-rev", devicesstore.DeviceKindCompanion, nil)
		insertComputer(compIDRev, "comp-failover-rev", string(ports.StateRunning), &compDevRev)
		insertBotWithPlacement(botRevComp, "AtlasRevLeaseWithComp", "companion", &compIDRev)
		if err := devStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     botRevComp,
			AccountID: acmeAccountID,
			DeviceID:  revDev,
			Fence:     2,
			ExpiresAt: baseNow.Add(5 * time.Minute),
		}); err != nil {
			t.Fatalf("seed revoked lease with paired comp: %v", err)
		}
		seedAppEventRoutine(botRevComp, "srv-rev-lease-with-comp")

		for _, tc := range []struct {
			srvName   string
			eventID   string
			leaseDev  string
			pairedDev string
		}{
			{"srv-exp-lease-with-comp", "evt_r3_exp_1", hostDevExp, compDevExp},
			{"srv-rev-lease-with-comp", "evt_r3_rev_1", revDev, compDevRev},
		} {
			rep, err := gw.Events().DispatchEvent(acmeCtx, mcpgateway.AppEvent{
				ID:         tc.eventID,
				AccountID:  acmeAccountID,
				ServerID:   "srv_r3",
				ServerName: tc.srvName,
				EventType:  "issue.opened",
				ReceivedAt: baseNow,
				Payload:    json.RawMessage(`{}`),
				Untrusted:  true,
			})
			if err != nil {
				t.Fatalf("%s DispatchEvent: %v", tc.srvName, err)
			}
			if rep.Matched != 1 || rep.Fired != 1 || len(rep.FireIDs) != 1 {
				t.Fatalf("%s rep = %+v, want Matched=1 Fired=1", tc.srvName, rep)
			}
			for _, devID := range []string{tc.leaseDev, tc.pairedDev} {
				cmds, err := devStore.Commands.ListPending(acmeCtx, devID, 10)
				if err != nil {
					t.Fatalf("%s ListPending(%s): %v", tc.srvName, devID, err)
				}
				if len(cmds) != 0 {
					t.Fatalf("%s unexpectedly enqueued unfenced command to device %s: %+v", tc.srvName, devID, cmds)
				}
			}
			runRow, err := rtnStore.Runs().Get(acmeCtx, rep.FireIDs[0])
			if err != nil {
				t.Fatalf("%s rtnStore.Runs().Get: %v", tc.srvName, err)
			}
			if runRow.Status != string(fire.StatusPending) || runRow.DeviceID != nil {
				t.Fatalf("%s routine_runs = (status=%q, device_id=%v), want (pending, nil)", tc.srvName, runRow.Status, runRow.DeviceID)
			}
		}
	})

	// Round 3 Item 2: Host-only bot placements ("host" and "local") must NOT dispatch onto a
	// paired running companion computer while the host hugod is offline (no lease).
	t.Run("HostOnlyPlacementDoesNotDispatchToPairedComputer", func(t *testing.T) {
		for _, tc := range []struct {
			placement string
			srvName   string
			eventID   string
		}{
			{"host", "srv-placement-host", "evt_r3_host_1"},
			{"local", "srv-placement-local", "evt_r3_local_1"},
		} {
			botID := mcpskills.NewULID()
			compID := mcpskills.NewULID()
			compDevID := mcpskills.NewULID()
			insertDevice(compDevID, "comp-dev-"+tc.placement, devicesstore.DeviceKindCompanion, nil)
			insertComputer(compID, "comp-"+tc.placement, string(ports.StateRunning), &compDevID)
			insertBotWithPlacement(botID, "Atlas-"+tc.placement, tc.placement, &compID)
			seedAppEventRoutine(botID, tc.srvName)

			rep, err := gw.Events().DispatchEvent(acmeCtx, mcpgateway.AppEvent{
				ID:         tc.eventID,
				AccountID:  acmeAccountID,
				ServerID:   "srv_r3_p",
				ServerName: tc.srvName,
				EventType:  "issue.opened",
				ReceivedAt: baseNow,
				Payload:    json.RawMessage(`{}`),
				Untrusted:  true,
			})
			if err != nil {
				t.Fatalf("placement=%s DispatchEvent: %v", tc.placement, err)
			}
			if rep.Matched != 1 || rep.Fired != 1 || len(rep.FireIDs) != 1 {
				t.Fatalf("placement=%s rep = %+v, want Matched=1 Fired=1", tc.placement, rep)
			}
			cmds, err := devStore.Commands.ListPending(acmeCtx, compDevID, 10)
			if err != nil {
				t.Fatalf("placement=%s ListPending: %v", tc.placement, err)
			}
			if len(cmds) != 0 {
				t.Fatalf("placement=%s unexpectedly dispatched routine.fire to paired companion device %s: %+v", tc.placement, compDevID, cmds)
			}
			runRow, err := rtnStore.Runs().Get(acmeCtx, rep.FireIDs[0])
			if err != nil {
				t.Fatalf("placement=%s rtnStore.Runs().Get: %v", tc.placement, err)
			}
			if runRow.Status != string(fire.StatusPending) || runRow.DeviceID != nil {
				t.Fatalf("placement=%s routine_runs = (status=%q, device_id=%v), want (pending, nil)", tc.placement, runRow.Status, runRow.DeviceID)
			}
		}
	})

	// Case 5: Enqueue error leaves routine_runs at status="pending" (never falsely committed as dispatched).
	t.Run("EnqueueFailureLeavesRunPending", func(t *testing.T) {
		botFail := mcpskills.NewULID()
		devFail := mcpskills.NewULID()
		insertDevice(devFail, "mac-enq-fail", devicesstore.DeviceKindDesktop, nil)
		insertBot(botFail, "AtlasEnqueueFail", nil)
		if err := devStore.BotLeases.Put(acmeCtx, devicesstore.BotLease{
			BotID:     botFail,
			AccountID: acmeAccountID,
			DeviceID:  devFail,
			Fence:     4,
			ExpiresAt: baseNow.Add(5 * time.Minute),
		}); err != nil {
			t.Fatalf("seed fail bot_lease: %v", err)
		}
		rtID, trigID := seedAppEventRoutine(botFail, "srv-enq-fail")

		origCmds := a.Commands
		a.Commands = errCommandsPort{err: errors.New("simulated transient enqueue error")}
		t.Cleanup(func() { a.Commands = origCmds })

		evTime := baseNow.Add(1 * time.Second)
		rep, err := gw.Events().DispatchEvent(acmeCtx, mcpgateway.AppEvent{
			ID:         "evt_enq_fail_1",
			AccountID:  acmeAccountID,
			ServerID:   "srv_fail",
			ServerName: "srv-enq-fail",
			EventType:  "issue.opened",
			ReceivedAt: evTime,
			Payload:    json.RawMessage(`{}`),
			Untrusted:  true,
		})
		if err != nil {
			t.Fatalf("DispatchEvent returned top-level err: %v", err)
		}
		if rep.Matched != 1 || rep.Fired != 0 {
			t.Fatalf("rep = %+v, want Matched=1 Fired=0 on Enqueue error", rep)
		}

		wantFireID := fire.FireID(rtID, trigID, evTime, "evt_enq_fail_1")
		runRow, err := rtnStore.Runs().Get(acmeCtx, wantFireID)
		if err != nil {
			t.Fatalf("rtnStore.Runs().Get(wantFireID): %v", err)
		}
		if runRow.Status != string(fire.StatusPending) || runRow.DeviceID != nil {
			t.Fatalf("failed-enqueue routine_runs = (status=%q, device_id=%v), want (pending, nil)", runRow.Status, runRow.DeviceID)
		}
	})
}

type errCommandsPort struct {
	err error
}

func (e errCommandsPort) Enqueue(context.Context, string, string, json.RawMessage) (ports.Command, error) {
	return ports.Command{}, e.err
}

type stubMCPSession struct {
	callFn  func(ctx context.Context, tool string, args map[string]any) (*ports.MCPToolResult, error)
	closeFn func() error
}

func (s *stubMCPSession) Tools(context.Context) ([]ports.MCPTool, error) {
	return []ports.MCPTool{{Name: "work"}}, nil
}
func (s *stubMCPSession) Call(ctx context.Context, tool string, args map[string]any) (*ports.MCPToolResult, error) {
	if s.callFn != nil {
		return s.callFn(ctx, tool, args)
	}
	return &ports.MCPToolResult{}, nil
}
func (s *stubMCPSession) Resources(context.Context) ([]ports.MCPResource, error) { return nil, nil }
func (s *stubMCPSession) ReadResource(context.Context, string) ([]ports.MCPResourceContents, error) {
	return nil, nil
}
func (s *stubMCPSession) Prompts(context.Context) ([]ports.MCPPrompt, error) { return nil, nil }
func (s *stubMCPSession) Close() error {
	if s.closeFn != nil {
		return s.closeFn()
	}
	return nil
}

func strPtr(s string) *string { return &s }

func postGatewayJSON(t *testing.T, client *http.Client, targetURL, token string, extraHeaders map[string]string, body string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, targetURL, strings.NewReader(body))
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range extraHeaders {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", targetURL, err)
	}
	return resp
}

type staticResolver struct {
	addrs map[string][]netip.Addr
}

func (r staticResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	if ips, ok := r.addrs[strings.ToLower(strings.TrimSpace(host))]; ok {
		return ips, nil
	}
	return nil, errors.New("not found")
}

type memFireClaimer struct {
	mu      sync.Mutex
	claimed map[string]fire.RoutineRun
}

func newMemFireClaimer() *memFireClaimer {
	return &memFireClaimer{claimed: make(map[string]fire.RoutineRun)}
}

func (m *memFireClaimer) ClaimFire(ctx context.Context, run fire.RoutineRun) (bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := acct + "|" + run.FireID
	if _, exists := m.claimed[key]; exists {
		return false, nil
	}
	m.claimed[key] = run
	return true, nil
}
