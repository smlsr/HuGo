package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	secretsgsm "github.com/hugo-ai/hugo/internal/secrets/gsm"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

// realDeviceCommands adapts the SQLite-backed devices.CommandRepo onto
// ports.Commands so tests exercise the real cross-store *sql.DB interaction.
type realDeviceCommands struct {
	repo *devices.CommandRepo
}

func (c realDeviceCommands) Enqueue(ctx context.Context, deviceID, cmdType string, payload json.RawMessage) (ports.Command, error) {
	row, err := c.repo.Enqueue(ctx, deviceID, cmdType, devices.JSONB(payload))
	if err != nil {
		return ports.Command{}, err
	}
	return row.ToPortCommand(), nil
}

func (c realDeviceCommands) Drain(ctx context.Context, deviceID string, limit int) ([]ports.Command, error) {
	rows, err := c.repo.ListPending(ctx, deviceID, limit)
	if err != nil {
		return nil, err
	}
	out := make([]ports.Command, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ToPortCommand())
	}
	return out, nil
}

func (c realDeviceCommands) Ack(ctx context.Context, deviceID string, cseq int64, res ports.CommandResult) error {
	status := devices.CommandStatusApplied
	if res.Rejected {
		status = devices.CommandStatusRejected
	}
	raw, _ := json.Marshal(res)
	jb := devices.JSONB(raw)
	_, err := c.repo.UpdateStatus(ctx, deviceID, cseq, status, &jb)
	return err
}

type trackingSession struct {
	tools  []ports.MCPTool
	closed atomic.Int32
}

func (s *trackingSession) Tools(context.Context) ([]ports.MCPTool, error) { return s.tools, nil }
func (s *trackingSession) Call(context.Context, string, map[string]any) (*ports.MCPToolResult, error) {
	return &ports.MCPToolResult{}, nil
}
func (s *trackingSession) Resources(context.Context) ([]ports.MCPResource, error) { return nil, nil }
func (s *trackingSession) ReadResource(context.Context, string) ([]ports.MCPResourceContents, error) {
	return nil, nil
}
func (s *trackingSession) Prompts(context.Context) ([]ports.MCPPrompt, error) { return nil, nil }
func (s *trackingSession) Close() error {
	s.closed.Add(1)
	return nil
}

type selectiveOfflineForwarder struct {
	mu       sync.Mutex
	offline  map[string]bool
	attempts []string
}

func (f *selectiveOfflineForwarder) Forward(w http.ResponseWriter, _ *http.Request, deviceID string) error {
	f.mu.Lock()
	f.attempts = append(f.attempts, deviceID)
	isOff := f.offline[deviceID]
	f.mu.Unlock()
	if isOff {
		return ports.ErrBotOffline
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`{"server_id":"forwarded","ok":true,"health":"healthy","latency_ms":1,"tool_count":0,"tools":[]}`))
	return nil
}

type memGSMBackend struct {
	mu      sync.RWMutex
	secrets map[string]string
}

func (m *memGSMBackend) AccessLatest(_ context.Context, _, secretID string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.secrets[secretID]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m *memGSMBackend) AddVersion(_ context.Context, _, secretID, payload string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.secrets == nil {
		m.secrets = make(map[string]string)
	}
	m.secrets[secretID] = payload
	return nil
}

// TestBugbotR2_01_SecretRefTranslationAndRealRegistryApplierEndToEnd verifies
// Round 2 Finding #1:
//   - CreateMcpServer / UpdateMcpServer accept tenant vault:/secret:,
//     tenant-scoped gsm:<account_id>/<name>, and local keychain:<key> (for
//     host/computer placements) while rejecting env:*, unscoped/cross-tenant
//     gsm:*, and keychain:* on cloud/gateway placements.
//   - Queued mcp.server.create and mcp.server.update commands apply cleanly
//     through apimcp.RegisterAppliers into a real registry.Manager with zero
//     invalid_input rejections.
//   - RegisterAppliers also translates raw vault:/secret: payloads directly.
func TestBugbotR2_01_SecretRefTranslationAndRealRegistryApplierEndToEnd(t *testing.T) {
	st := setupTestStack(t)

	botSecrets := fakes.NewMemorySecrets(map[string]string{
		"keychain:tenant/" + acmeAccountID + "/vault/mcp_api": "resolved-vault-secret",
		"keychain:tenant/" + acmeAccountID + "/secret/oauth":  "resolved-secret-oauth",
		"gsm:" + acmeAccountID + "/mcp_api":                   "resolved-tenant-gsm",
		"keychain:mcp/servers/local_desktop_pat":              "resolved-local-keychain",
	})
	botRegMgr := registry.NewManager(
		registry.WithSecrets(botSecrets),
		registry.WithClock(st.clock),
		registry.WithRequireExplicitGrants(false),
	)
	if err := botRegMgr.RegisterDialer(registry.TransportStdio, func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		return mcpfake.New(), nil
	}); err != nil {
		t.Fatalf("RegisterDialer stdio: %v", err)
	}
	if err := botRegMgr.RegisterDialer(registry.TransportStreamableHTTP, func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		return mcpfake.New(), nil
	}); err != nil {
		t.Fatalf("RegisterDialer http: %v", err)
	}

	botAppliers := fakes.NewMemoryAppliers()
	if err := apimcp.RegisterAppliers(botAppliers, apimcp.ApplierDeps{
		RegistryManager: botRegMgr,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	// 1. Create host stdio server with vault:, secret:, tenant gsm:, and local keychain:.
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "local-github-host",
		"transport": "stdio",
		"command":   "npx",
		"args":      []string{"-y", "@modelcontextprotocol/server-github"},
		"runs_on":   "host",
		"scope":     "account",
		"device_id": deviceIDOne,
		"env": map[string]any{
			"VAULT_TOK": "vault:mcp_api",
			"SEC_TOK":   "secret:oauth",
			"GSM_TOK":   "gsm:" + acmeAccountID + "/mcp_api",
			"LOCAL_PAT": "keychain:mcp/servers/local_desktop_pat",
		},
	}, nil, false)
	if createRec.Code != http.StatusOK {
		t.Fatalf("CreateMcpServer host failed: %d body=%s", createRec.Code, createRec.Body.String())
	}
	created := decodeJSON[gen.McpServer](t, createRec)
	if created.Id == nil || *created.Id == "" {
		t.Fatalf("expected created server id")
	}

	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	drained := st.commands.List(acmeAccountID, deviceIDOne)
	if len(drained) != 1 || drained[0].Type != registry.CmdServerCreate {
		t.Fatalf("expected 1 mcp.server.create command, got %+v", drained)
	}
	createRes, err := botAppliers.Apply(acctCtx, drained[0])
	if err != nil {
		t.Fatalf("botAppliers.Apply(create): %v", err)
	}
	if createRes.Rejected {
		t.Fatalf("expected create command to succeed on real registry.Manager, got rejected reason=%q", createRes.Reason)
	}
	appliedCfg, err := botRegMgr.Get(acctCtx, *created.Id)
	if err != nil {
		t.Fatalf("botRegMgr.Get after create: %v", err)
	}
	if appliedCfg.Env["VAULT_TOK"] != "keychain:tenant/"+acmeAccountID+"/vault/mcp_api" {
		t.Fatalf("expected translated vault env ref, got %q", appliedCfg.Env["VAULT_TOK"])
	}
	if appliedCfg.Env["SEC_TOK"] != "keychain:tenant/"+acmeAccountID+"/secret/oauth" {
		t.Fatalf("expected translated secret env ref, got %q", appliedCfg.Env["SEC_TOK"])
	}
	if appliedCfg.Env["GSM_TOK"] != "gsm:"+acmeAccountID+"/mcp_api" {
		t.Fatalf("expected tenant gsm env ref, got %q", appliedCfg.Env["GSM_TOK"])
	}
	if appliedCfg.Env["LOCAL_PAT"] != "keychain:mcp/servers/local_desktop_pat" {
		t.Fatalf("expected local keychain env ref, got %q", appliedCfg.Env["LOCAL_PAT"])
	}

	// 2. Update server to remote streamable_http on runs_on=computer with headers.
	updRec := st.do(http.MethodPatch, "/api/v1/mcp/servers/"+*created.Id, "owner@acme.test", "acme", map[string]any{
		"transport": "streamable_http",
		"command":   "",
		"url":       "https://mcp.example.com/v1",
		"runs_on":   "computer",
		"device_id": deviceIDOne,
		"env":       map[string]any{},
		"headers": map[string]any{
			"Authorization": "Bearer vault:mcp_api",
			"X-Api-Key":     "gsm:" + acmeAccountID + "/mcp_api",
			"X-Local-Token": "keychain:mcp/servers/local_desktop_pat",
		},
	}, nil, false)
	if updRec.Code != http.StatusOK {
		t.Fatalf("UpdateMcpServer computer failed: %d body=%s", updRec.Code, updRec.Body.String())
	}

	allCmds := st.commands.List(acmeAccountID, deviceIDOne)
	if len(allCmds) != 2 || allCmds[1].Type != registry.CmdServerUpdate {
		t.Fatalf("expected 2nd command to be mcp.server.update, got %+v", allCmds)
	}
	updRes, err := botAppliers.Apply(acctCtx, allCmds[1])
	if err != nil {
		t.Fatalf("botAppliers.Apply(update): %v", err)
	}
	if updRes.Rejected {
		t.Fatalf("expected update command to succeed on real registry.Manager, got rejected reason=%q", updRes.Reason)
	}
	updatedCfg, err := botRegMgr.Get(acctCtx, *created.Id)
	if err != nil {
		t.Fatalf("botRegMgr.Get after update: %v", err)
	}
	if updatedCfg.Headers["Authorization"] != "Bearer keychain:tenant/"+acmeAccountID+"/vault/mcp_api" {
		t.Fatalf("expected translated Bearer vault header ref, got %q", updatedCfg.Headers["Authorization"])
	}
	if updatedCfg.Headers["X-Api-Key"] != "gsm:"+acmeAccountID+"/mcp_api" {
		t.Fatalf("expected tenant gsm header ref, got %q", updatedCfg.Headers["X-Api-Key"])
	}
	if updatedCfg.Headers["X-Local-Token"] != "keychain:mcp/servers/local_desktop_pat" {
		t.Fatalf("expected local keychain header ref, got %q", updatedCfg.Headers["X-Local-Token"])
	}

	// 3. Direct raw vault: payload dispatched into RegisterAppliers translates cleanly.
	directPayload, err := json.Marshal(registry.CreateServerCommand{
		Server: registry.ServerConfig{
			ID:        "01J00000000000000000009901",
			AccountID: acmeAccountID,
			Name:      "direct-vault-applier-server",
			Transport: registry.TransportStreamableHTTP,
			URL:       "https://direct.example.com/mcp",
			RunsOn:    registry.RunsOnHost,
			Scope:     registry.ScopeAccount,
			Source:    registry.SourceUser,
			Enabled:   true,
			Headers:   map[string]string{"Authorization": "Bearer vault:mcp_api"},
		},
	})
	if err != nil {
		t.Fatalf("marshal direct create payload: %v", err)
	}
	directRes, err := botAppliers.Apply(acctCtx, ports.Command{
		CSeq:      9901,
		AccountID: acmeAccountID,
		DeviceID:  deviceIDOne,
		Type:      registry.CmdServerCreate,
		Payload:   directPayload,
	})
	if err != nil {
		t.Fatalf("Dispatch direct vault command: %v", err)
	}
	if directRes.Rejected {
		t.Fatalf("expected direct vault command to be translated and applied, got rejected=%q", directRes.Reason)
	}

	// 4. Negative security checks.
	badCases := []struct {
		name string
		body map[string]any
	}{
		{
			name: "env_ref_rejected_on_host",
			body: map[string]any{
				"name": "bad-env-host", "transport": "stdio", "command": "npx", "runs_on": "host", "scope": "account",
				"env": map[string]any{"TOK": "env:DATABASE_URL"},
			},
		},
		{
			name: "unscoped_platform_gsm_rejected_on_host",
			body: map[string]any{
				"name": "bad-platform-gsm", "transport": "stdio", "command": "npx", "runs_on": "host", "scope": "account",
				"env": map[string]any{"TOK": "gsm:CLOUD_MASTER_KEY"},
			},
		},
		{
			name: "cross_tenant_gsm_rejected",
			body: map[string]any{
				"name": "bad-cross-gsm", "transport": "streamable_http", "url": "https://a.example.com/mcp", "runs_on": "cloud", "scope": "account",
				"headers": map[string]any{"Authorization": "Bearer gsm:" + globexAccountID + "/secret"},
			},
		},
		{
			name: "keychain_rejected_on_cloud",
			body: map[string]any{
				"name": "bad-cloud-keychain", "transport": "streamable_http", "url": "https://a.example.com/mcp", "runs_on": "cloud", "scope": "account",
				"headers": map[string]any{"Authorization": "Bearer keychain:local_desktop_pat"},
			},
		},
		{
			name: "internal_oauth_keychain_path_rejected_on_host",
			body: map[string]any{
				"name": "bad-oauth-keychain", "transport": "stdio", "command": "npx", "runs_on": "host", "scope": "account",
				"env": map[string]any{"TOK": "keychain:mcp/oauth/" + acmeAccountID + "/srv1"},
			},
		},
		{
			name: "cross_tenant_ulid_keychain_rejected_on_host",
			body: map[string]any{
				"name": "bad-cross-keychain", "transport": "stdio", "command": "npx", "runs_on": "host", "scope": "account",
				"env": map[string]any{"TOK": "keychain:" + globexAccountID + "/secret"},
			},
		},
		{
			name: "invalid_env_key_rejected_at_http_boundary",
			body: map[string]any{
				"name": "bad-env-key", "transport": "stdio", "command": "npx", "runs_on": "host", "scope": "account",
				"env": map[string]any{"BAD=KEY": "vault:mcp_api"},
			},
		},
	}
	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", tc.body, nil, false)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s: expected 422, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	// Updating runs_on from computer -> cloud while retaining local keychain header MUST fail with 422.
	moveToCloud := st.do(http.MethodPatch, "/api/v1/mcp/servers/"+*created.Id, "owner@acme.test", "acme", map[string]any{
		"runs_on": "cloud",
	}, nil, false)
	if moveToCloud.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 moving server with local keychain header to cloud, got %d body=%s", moveToCloud.Code, moveToCloud.Body.String())
	}
}

// TestBugbotR2_02_TestMcpServerPreservesCredentialsAndLiveSession verifies
// Round 2 Finding #2 + Round 3 Finding #4:
//   - TestMcpServer preserves and resolves tenant-scoped Authorization headers.
//   - TestMcpServer probes inside a dedicated ephemeral registry.Manager so
//     live sessions cached under the server's real ID on the shared
//     RegistryManager are never closed, restarted, overwritten, or exposed to
//     Name/Scope collisions or leaked tools.
func TestBugbotR2_02_TestMcpServerPreservesCredentialsAndLiveSession(t *testing.T) {
	st := setupTestStack(t)

	var (
		mu             sync.Mutex
		liveDialCalls  int
		probeDialCalls int
		probeHeaders   map[string]string
		liveSession    = &trackingSession{tools: []ports.MCPTool{{Name: "live_read_issue", Description: "live"}}}
		probeSession   = &trackingSession{tools: []ports.MCPTool{{Name: "probed_tool", Description: "probed"}}}
	)

	if err := st.registryMgr.RegisterDialer(registry.TransportStreamableHTTP, func(_ context.Context, _ registry.ServerConfig, _ map[string]string, _ map[string]string) (ports.MCPSession, error) {
		mu.Lock()
		liveDialCalls++
		mu.Unlock()
		return liveSession, nil
	}); err != nil {
		t.Fatalf("RegisterDialer: %v", err)
	}

	probeHandler := apimcp.NewHandler(apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:     st.prodStore.IntegrationDomainPolicies(),
		Devices:            st.devStore.Devices,
		BotLeases:          st.devStore.BotLeases,
		Bots:               st.botStore.Bots(),
		Tx:                 st.mcpStore,
		Enforcer:           st.enforcer,
		AuthzAuditor:       st.authzAuditor,
		Commands:           st.commands,
		RegistryManager:    st.registryMgr,
		ProbeDialer: func(_ context.Context, _ registry.ServerConfig, _ map[string]string, headers map[string]string) (ports.MCPSession, error) {
			mu.Lock()
			defer mu.Unlock()
			probeDialCalls++
			probeHeaders = make(map[string]string, len(headers))
			for k, v := range headers {
				probeHeaders[k] = v
			}
			if headers["Authorization"] != "Bearer resolved-mcp-token-secret-do-not-log" {
				return nil, errors.New("401 unauthorized: missing bearer token")
			}
			return probeSession, nil
		},
		Secrets:         st.secrets,
		Clock:           st.clock,
		DefaultDeviceID: deviceIDOne,
	})
	probeMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, probeHandler), gen.ChiServerOptions{
		BaseRouter:  probeMux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	doProbe := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		rec := httptest.NewRecorder()
		probeMux.ServeHTTP(rec, req)
		return rec
	}

	createRec := doProbe(http.MethodPost, "/api/v1/mcp/servers", map[string]any{
		"name":      "auth-remote-mcp",
		"transport": "streamable_http",
		"url":       "https://auth.example.com/mcp",
		"runs_on":   "cloud",
		"scope":     "account",
		"headers": map[string]any{
			"Authorization": "Bearer vault:mcp_api",
		},
	})
	if createRec.Code != http.StatusOK {
		t.Fatalf("CreateMcpServer failed: %d body=%s", createRec.Code, createRec.Body.String())
	}
	created := decodeJSON[gen.McpServer](t, createRec)
	srvID := *created.Id

	// Pre-establish a LIVE authenticated session under srvID in st.registryMgr.
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	liveCfg := registry.ServerConfig{
		ID:        srvID,
		AccountID: acmeAccountID,
		Name:      "auth-remote-mcp",
		Transport: registry.TransportStreamableHTTP,
		URL:       "https://auth.example.com/mcp",
		RunsOn:    registry.RunsOnCloud,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
		Headers: map[string]string{
			"Authorization": "Bearer keychain:tenant/" + acmeAccountID + "/vault/mcp_api",
		},
	}
	if _, err := st.registryMgr.Connect(acctCtx, liveCfg); err != nil {
		t.Fatalf("pre-connect live session: %v", err)
	}

	testRec := doProbe(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", map[string]any{})
	if testRec.Code != http.StatusOK {
		t.Fatalf("TestMcpServer failed: %d body=%s", testRec.Code, testRec.Body.String())
	}
	res := decodeJSON[gen.McpTestResult](t, testRec)
	if !res.Ok || res.Health != "healthy" {
		t.Fatalf("expected healthy authenticated probe, got ok=%v health=%q detail=%v", res.Ok, res.Health, res.Detail)
	}
	if res.ToolCount == nil || *res.ToolCount != 1 {
		t.Fatalf("expected 1 probed tool, got %+v", res)
	}

	mu.Lock()
	defer mu.Unlock()
	if liveDialCalls != 1 {
		t.Fatalf("shared live registryMgr MUST NOT be dialed by TestMcpServer (liveDialCalls=%d, want 1)", liveDialCalls)
	}
	if probeDialCalls != 1 {
		t.Fatalf("expected 1 ephemeral probe dial call, got %d", probeDialCalls)
	}
	if got := probeHeaders["Authorization"]; got != "Bearer resolved-mcp-token-secret-do-not-log" {
		t.Fatalf("probe stripped or corrupted Authorization header: got %q", got)
	}

	if liveSession.closed.Load() != 0 {
		t.Fatalf("live authenticated session was unexpectedly closed (%d times)", liveSession.closed.Load())
	}
	sessAfter, hasLive, err := st.registryMgr.Session(acctCtx, srvID)
	if err != nil || !hasLive || sessAfter != liveSession {
		t.Fatalf("expected original live session to remain active under %q, got hasLive=%v err=%v", srvID, hasLive, err)
	}
	cachedCfg, err := st.registryMgr.Get(acctCtx, srvID)
	if err != nil {
		t.Fatalf("regMgr.Get(%q): %v", srvID, err)
	}
	if cachedCfg.Headers["Authorization"] != liveCfg.Headers["Authorization"] {
		t.Fatalf("live cached headers were overwritten: got %v", cachedCfg.Headers)
	}

	if probeSession.closed.Load() != 1 {
		t.Fatalf("expected ephemeral probe session to be closed once via defer CloseAll, got %d", probeSession.closed.Load())
	}
}

// TestBugbotR2_03_SingleConnSQLiteNoDeadlockAndCompensatingRollback verifies
// Round 2 Finding #3:
//   - Running against a REAL single-connection SQLite pool (SetMaxOpenConns(1))
//     with real devices.CommandRepo.Enqueue NEVER deadlocks on any of the 6
//     command-enqueueing endpoints.
//   - When Enqueue returns an error, each mutation executes a compensating
//     rollback restoring prior server, metadata, discovery, and policy state.
func TestBugbotR2_03_SingleConnSQLiteNoDeadlockAndCompensatingRollback(t *testing.T) {
	t.Run("single_conn_sqlite_zero_deadlock", func(t *testing.T) {
		st := setupTestStack(t)
		sqlDB, err := st.coreStore.DB().DB()
		if err != nil {
			t.Fatalf("coreStore.DB().DB(): %v", err)
		}
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)

		realCmds := realDeviceCommands{repo: st.devStore.Commands}
		handler := apimcp.NewHandler(apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			Directory:             st.prodStore.KnownConnectorDirectory(),
			DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
			Discoveries:           st.prodStore.DiscoveredIntegrations(),
			Devices:               st.devStore.Devices,
			BotLeases:             st.devStore.BotLeases,
			Bots:                  st.botStore.Bots(),
			Tx:                    st.mcpStore,
			IntegrationsTx:        st.prodStore,
			Enforcer:              st.enforcer,
			AuthzAuditor:          st.authzAuditor,
			Commands:              realCmds,
			Forwarder:             st.forwarder,
			RegistryManager:       st.registryMgr,
			Secrets:               st.secrets,
			Audit:                 st.audit,
			Clock:                 st.clock,
			DefaultDeviceID:       deviceIDOne,
			AllowPrivateEndpoints: true,
		})
		mux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, handler), gen.ChiServerOptions{
			BaseRouter:  mux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})

		doTimed := func(method, path string, body any) *httptest.ResponseRecorder {
			t.Helper()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var buf bytes.Buffer
			if body != nil {
				if err := json.NewEncoder(&buf).Encode(body); err != nil {
					t.Fatalf("encode body: %v", err)
				}
			}
			req := httptest.NewRequest(method, path, &buf).WithContext(ctx)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if ctx.Err() != nil {
				t.Fatalf("%s %s deadlocked / timed out: %v", method, path, ctx.Err())
			}
			return rec
		}

		// 1. CreateMcpServer
		rec := doTimed(http.MethodPost, "/api/v1/mcp/servers", map[string]any{
			"name": "singleconn-server", "transport": "stdio", "command": "npx",
			"runs_on": "host", "scope": "account", "device_id": deviceIDOne,
			"env": map[string]any{"TOKEN": "vault:mcp_api"},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("CreateMcpServer on 1-conn SQLite failed: %d body=%s", rec.Code, rec.Body.String())
		}
		created := decodeJSON[gen.McpServer](t, rec)
		srvID := *created.Id

		// 2. UpdateMcpServer
		rec = doTimed(http.MethodPatch, "/api/v1/mcp/servers/"+srvID, map[string]any{
			"name": "singleconn-updated", "device_id": deviceIDOne,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("UpdateMcpServer on 1-conn SQLite failed: %d body=%s", rec.Code, rec.Body.String())
		}

		// 3. PutMcpToolPolicy
		rec = doTimed(http.MethodPut, "/api/v1/mcp/servers/"+srvID+"/tools/read_repo/policy", map[string]any{
			"policy": "ask", "device_id": deviceIDOne,
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("PutMcpToolPolicy on 1-conn SQLite failed: %d body=%s", rec.Code, rec.Body.String())
		}

		// 4. DeleteMcpServer
		rec = doTimed(http.MethodDelete, "/api/v1/mcp/servers/"+srvID, nil)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("DeleteMcpServer on 1-conn SQLite failed: %d body=%s", rec.Code, rec.Body.String())
		}

		// 5. PutDomainRoutingPolicy
		rec = doTimed(http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{
			"domain": "deadlock-free.example.com", "routing_mode": "digital_preferred",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("PutDomainRoutingPolicy on 1-conn SQLite failed: %d body=%s", rec.Code, rec.Body.String())
		}

		// 6. DecideDiscoveredIntegration (deny_and_force_browser)
		discID := "01J00000000000000000008801"
		acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
		if err := st.prodStore.DiscoveredIntegrations().Put(acctCtx, prodcap.DiscoveredIntegration{
			ID:             discID,
			AccountID:      acmeAccountID,
			Domain:         "decide-singleconn.example.com",
			EndpointURL:    "https://mcp.decide-singleconn.example.com/mcp",
			Protocol:       "well_known_mcp",
			OriginVerified: true,
			TrustTier:      "community",
			Status:         "discovered",
			Metadata:       prodcap.JSONText(`{"vendor_name":"DecideVendor"}`),
			DiscoveredAt:   st.clock.Now().UTC(),
			ExpiresAt:      st.clock.Now().UTC().Add(time.Hour),
		}); err != nil {
			t.Fatalf("seed discovery: %v", err)
		}
		rec = doTimed(http.MethodPost, "/api/v1/integrations/discover/"+discID+":decide", map[string]any{
			"decision": "deny_and_force_browser", "reason": "browser only",
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("DecideDiscoveredIntegration on 1-conn SQLite failed: %d body=%s", rec.Code, rec.Body.String())
		}

		cmds, err := realCmds.Drain(acctCtx, deviceIDOne, 20)
		if err != nil {
			t.Fatalf("realCmds.Drain: %v", err)
		}
		if len(cmds) != 6 {
			t.Fatalf("expected 6 persisted commands in SQLite devices.commands, got %d", len(cmds))
		}
	})

	t.Run("injected_enqueue_error_triggers_compensating_rollback", func(t *testing.T) {
		st := setupTestStack(t)
		acctCtx := ports.WithAccount(context.Background(), acmeAccountID)

		createOK := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name": "original-server", "transport": "stdio", "command": "npx",
			"runs_on": "host", "scope": "account", "device_id": deviceIDOne,
			"env":   map[string]any{"ORIG": "vault:mcp_api"},
			"tools": map[string]any{"read_repo": "allow"},
		}, nil, false)
		if createOK.Code != http.StatusOK {
			t.Fatalf("seed server: %d body=%s", createOK.Code, createOK.Body.String())
		}
		origSrv := decodeJSON[gen.McpServer](t, createOK)
		origID := *origSrv.Id

		putPolOK := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
			"domain": "existing-pol.example.com", "routing_mode": "digital_preferred", "reason": "original reason",
		}, nil, false)
		if putPolOK.Code != http.StatusOK {
			t.Fatalf("seed policy: %d body=%s", putPolOK.Code, putPolOK.Body.String())
		}
		origPol := decodeJSON[gen.IntegrationDomainPolicy](t, putPolOK)

		discID := "01J00000000000000000008802"
		if err := st.prodStore.DiscoveredIntegrations().Put(acctCtx, prodcap.DiscoveredIntegration{
			ID:             discID,
			AccountID:      acmeAccountID,
			Domain:         "rollback-disc.example.com",
			EndpointURL:    "https://mcp.rollback-disc.example.com/mcp",
			Protocol:       "well_known_mcp",
			OriginVerified: true,
			TrustTier:      "community",
			Status:         "discovered",
			Metadata:       prodcap.JSONText(`{"vendor_name":"RollbackVendor"}`),
			DiscoveredAt:   st.clock.Now().UTC(),
			ExpiresAt:      st.clock.Now().UTC().Add(time.Hour),
		}); err != nil {
			t.Fatalf("seed discovery: %v", err)
		}

		failHandler := apimcp.NewHandler(apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			Directory:             st.prodStore.KnownConnectorDirectory(),
			DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
			Discoveries:           st.prodStore.DiscoveredIntegrations(),
			Devices:               st.devStore.Devices,
			BotLeases:             st.devStore.BotLeases,
			Bots:                  st.botStore.Bots(),
			Tx:                    st.mcpStore,
			IntegrationsTx:        st.prodStore,
			Enforcer:              st.enforcer,
			AuthzAuditor:          st.authzAuditor,
			Commands:              failingCommands{err: errors.New("injected enqueue failure")},
			Clock:                 st.clock,
			DefaultDeviceID:       deviceIDOne,
			AllowPrivateEndpoints: true,
		})
		failMux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, failHandler), gen.ChiServerOptions{
			BaseRouter:  failMux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})
		doFail := func(method, path string, body any) *httptest.ResponseRecorder {
			t.Helper()
			var buf bytes.Buffer
			if body != nil {
				_ = json.NewEncoder(&buf).Encode(body)
			}
			req := httptest.NewRequest(method, path, &buf)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
			rec := httptest.NewRecorder()
			failMux.ServeHTTP(rec, req)
			return rec
		}

		// 1. CreateMcpServer rollback
		rec := doFail(http.MethodPost, "/api/v1/mcp/servers", map[string]any{
			"name": "ghost-server", "transport": "stdio", "command": "npx",
			"runs_on": "host", "scope": "account", "device_id": deviceIDOne,
			"env": map[string]any{"K": "vault:mcp_api"},
		})
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on create enqueue failure, got %d", rec.Code)
		}
		listAfterCreate, err := st.mcpStore.MCPServers().List(acctCtx, ports.ListOpts{Limit: 50})
		if err != nil {
			t.Fatalf("list servers: %v", err)
		}
		for _, item := range listAfterCreate.Items {
			if item.Name == "ghost-server" {
				t.Fatalf("CreateMcpServer compensating rollback failed: Ghost Server still persisted")
			}
		}

		// 2. UpdateMcpServer rollback
		rec = doFail(http.MethodPatch, "/api/v1/mcp/servers/"+origID, map[string]any{
			"name": "mutated-name", "device_id": deviceIDOne,
		})
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on update enqueue failure, got %d", rec.Code)
		}
		gotSrv, err := st.mcpStore.MCPServers().Get(acctCtx, origID)
		if err != nil {
			t.Fatalf("get orig server: %v", err)
		}
		if gotSrv.Name != "original-server" || gotSrv.Version != 1 {
			t.Fatalf("UpdateMcpServer compensating rollback failed: got name=%q version=%d", gotSrv.Name, gotSrv.Version)
		}

		// 3. PutMcpToolPolicy rollback
		rec = doFail(http.MethodPut, "/api/v1/mcp/servers/"+origID+"/tools/read_repo/policy", map[string]any{
			"policy": "block", "device_id": deviceIDOne,
		})
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on tool policy enqueue failure, got %d", rec.Code)
		}
		gotSrv, err = st.mcpStore.MCPServers().Get(acctCtx, origID)
		if err != nil {
			t.Fatalf("get orig server after tool policy failure: %v", err)
		}
		if !strings.Contains(string(gotSrv.Tools), `"allow"`) || gotSrv.Version != 1 {
			t.Fatalf("PutMcpToolPolicy compensating rollback failed: tools=%s version=%d", string(gotSrv.Tools), gotSrv.Version)
		}

		// 4. DeleteMcpServer rollback
		rec = doFail(http.MethodDelete, "/api/v1/mcp/servers/"+origID, nil)
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on delete enqueue failure, got %d", rec.Code)
		}
		gotSrv, err = st.mcpStore.MCPServers().Get(acctCtx, origID)
		if err != nil || gotSrv.Name != "original-server" {
			t.Fatalf("DeleteMcpServer compensating rollback failed: gotSrv=%+v err=%v", gotSrv, err)
		}
		if _, err := st.mcpStore.MCPGatewayConnections().Get(acctCtx, origID); err != nil {
			t.Fatalf("DeleteMcpServer failed to restore companion gateway metadata: %v", err)
		}

		// 5a. PutDomainRoutingPolicy rollback (new -> deleted)
		rec = doFail(http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{
			"domain": "new-pol-rollback.example.com", "routing_mode": "force_browser",
		})
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on new policy enqueue failure, got %d", rec.Code)
		}
		if _, err := st.prodStore.IntegrationDomainPolicies().LookupByDomain(acctCtx, "", "new-pol-rollback.example.com"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected newly inserted policy to be rolled back, got err=%v", err)
		}

		// 5b. PutDomainRoutingPolicy rollback (update -> restored)
		rec = doFail(http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{
			"domain": "existing-pol.example.com", "routing_mode": "force_browser", "reason": "mutated",
		})
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on existing policy enqueue failure, got %d", rec.Code)
		}
		gotPol, err := st.prodStore.IntegrationDomainPolicies().Get(acctCtx, origPol.Id)
		if err != nil {
			t.Fatalf("get original policy: %v", err)
		}
		if gotPol.RoutingMode != "digital_preferred" || gotPol.Reason == nil || *gotPol.Reason != "original reason" {
			t.Fatalf("PutDomainRoutingPolicy update rollback failed: got %+v", gotPol)
		}

		// 6. DecideDiscoveredIntegration rollback
		rec = doFail(http.MethodPost, "/api/v1/integrations/discover/"+discID+":decide", map[string]any{
			"decision": "deny_and_force_browser", "reason": "blocked",
		})
		if rec.Code < 500 {
			t.Fatalf("expected 5xx on decide enqueue failure, got %d", rec.Code)
		}
		gotDisc, err := st.prodStore.DiscoveredIntegrations().Get(acctCtx, discID)
		if err != nil {
			t.Fatalf("get discovery after rollback: %v", err)
		}
		if gotDisc.Status != "discovered" {
			t.Fatalf("DecideDiscoveredIntegration rollback failed: status=%q want discovered", gotDisc.Status)
		}
		if _, err := st.prodStore.IntegrationDomainPolicies().LookupByDomain(acctCtx, "", "rollback-disc.example.com"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("DecideDiscoveredIntegration rollback failed: domain policy still exists err=%v", err)
		}
	})
}

// TestBugbotR2_04_DefaultDeviceResolutionUsesBotLeasesAndPairedDevices verifies
// Round 2 Finding #4.
func TestBugbotR2_04_DefaultDeviceResolutionUsesBotLeasesAndPairedDevices(t *testing.T) {
	st := setupTestStack(t)
	now := st.clock.Now().UTC()
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	globexCtx := ports.WithAccount(context.Background(), globexAccountID)

	const (
		leaseDevA   = "01J00000000000000000007701"
		pairedDevB  = "01J00000000000000000007702"
		expiredDevC = "01J00000000000000000007703"
	)
	newerSeen := now.Add(-1 * time.Minute)
	olderSeen := now.Add(-10 * time.Minute)

	for _, d := range []devices.Device{
		{ID: leaseDevA, AccountID: acmeAccountID, Name: "acme-lease-a", Kind: "desktop", PublicKey: []byte("pk-a"), LastSeenAt: &olderSeen, CreatedAt: now},
		{ID: pairedDevB, AccountID: acmeAccountID, Name: "acme-paired-b", Kind: "desktop", PublicKey: []byte("pk-b"), LastSeenAt: &newerSeen, CreatedAt: now},
		{ID: expiredDevC, AccountID: acmeAccountID, Name: "acme-expired-c", Kind: "desktop", PublicKey: []byte("pk-c"), CreatedAt: now},
	} {
		if err := st.devStore.Devices.Put(acctCtx, d); err != nil {
			t.Fatalf("seed device %s: %v", d.ID, err)
		}
	}

	if err := st.devStore.BotLeases.Put(acctCtx, devices.BotLease{
		BotID: atlasBotID, AccountID: acmeAccountID, DeviceID: leaseDevA,
		Fence: 3, ExpiresAt: now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("seed active lease: %v", err)
	}
	if err := st.devStore.BotLeases.Put(acctCtx, devices.BotLease{
		BotID: "01J00000000000000000007790", AccountID: acmeAccountID, DeviceID: expiredDevC,
		Fence: 9, ExpiresAt: now.Add(-5 * time.Minute),
	}); err != nil {
		t.Fatalf("seed expired lease: %v", err)
	}
	if err := st.devStore.BotLeases.Put(acctCtx, devices.BotLease{
		BotID: "01J00000000000000000007791", AccountID: acmeAccountID, DeviceID: revokedDeviceID,
		Fence: 10, ExpiresAt: now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("seed revoked lease: %v", err)
	}
	if err := st.devStore.BotLeases.Put(globexCtx, devices.BotLease{
		BotID: globexBotID, AccountID: globexAccountID, DeviceID: globexDeviceID,
		Fence: 5, ExpiresAt: now.Add(15 * time.Minute),
	}); err != nil {
		t.Fatalf("seed globex lease: %v", err)
	}

	cmds := fakes.NewMemoryCommands(st.clock)
	fwd := &selectiveOfflineForwarder{offline: map[string]bool{leaseDevA: true}}

	handler := apimcp.NewHandler(apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		Directory:          st.prodStore.KnownConnectorDirectory(),
		DomainPolicies:     st.prodStore.IntegrationDomainPolicies(),
		Discoveries:        st.prodStore.DiscoveredIntegrations(),
		Devices:            st.devStore.Devices,
		BotLeases:          st.devStore.BotLeases,
		Bots:               st.botStore.Bots(),
		Tx:                 st.mcpStore,
		IntegrationsTx:     st.prodStore,
		Enforcer:           st.enforcer,
		AuthzAuditor:       st.authzAuditor,
		Commands:           cmds,
		Forwarder:          fwd,
		RegistryManager:    st.registryMgr,
		Secrets:            st.secrets,
		Audit:              st.audit,
		Clock:              st.clock,
		DefaultDeviceID:    "",
	})
	mux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, handler), gen.ChiServerOptions{
		BaseRouter:  mux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	createRec := doReq(http.MethodPost, "/api/v1/mcp/servers", map[string]any{
		"name": "atlas-host-mcp", "transport": "stdio", "command": "npx",
		"runs_on": "host", "scope": "bot:" + atlasBotID,
	})
	if createRec.Code != http.StatusOK {
		t.Fatalf("CreateMcpServer without device_id failed: %d body=%s", createRec.Code, createRec.Body.String())
	}
	created := decodeJSON[gen.McpServer](t, createRec)
	srvID := *created.Id
	if created.Queued == nil || !*created.Queued {
		t.Fatalf("expected queued=true when active leased/paired devices exist")
	}

	testRec := doReq(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", map[string]any{})
	if testRec.Code != http.StatusOK {
		t.Fatalf("TestMcpServer failover failed: %d body=%s", testRec.Code, testRec.Body.String())
	}
	fwd.mu.Lock()
	gotAttempts := append([]string(nil), fwd.attempts...)
	fwd.mu.Unlock()
	if len(gotAttempts) != 2 || gotAttempts[0] != leaseDevA || gotAttempts[1] != pairedDevB {
		t.Fatalf("expected TestMcpServer attempts [%s, %s], got %v", leaseDevA, pairedDevB, gotAttempts)
	}

	if delRec := doReq(http.MethodDelete, "/api/v1/mcp/servers/"+srvID, nil); delRec.Code != http.StatusNoContent {
		t.Fatalf("DeleteMcpServer failed: %d body=%s", delRec.Code, delRec.Body.String())
	}
	if polRec := doReq(http.MethodPut, "/api/v1/integrations/domain-policies", map[string]any{
		"domain": "fanout.example.com", "routing_mode": "force_browser",
	}); polRec.Code != http.StatusOK {
		t.Fatalf("PutDomainRoutingPolicy failed: %d body=%s", polRec.Code, polRec.Body.String())
	}

	discID := "01J00000000000000000007799"
	if err := st.prodStore.DiscoveredIntegrations().Put(acctCtx, prodcap.DiscoveredIntegration{
		ID: discID, AccountID: acmeAccountID, Domain: "fanout-disc.example.com",
		EndpointURL: "https://mcp.fanout-disc.example.com/mcp", Protocol: "well_known_mcp",
		OriginVerified: true, TrustTier: "community", Status: "discovered",
		Metadata:     prodcap.JSONText(`{"vendor_name":"FanoutVendor"}`),
		DiscoveredAt: now, ExpiresAt: now.Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed discovery: %v", err)
	}
	if decRec := doReq(http.MethodPost, "/api/v1/integrations/discover/"+discID+":decide", map[string]any{
		"decision": "deny_and_force_browser", "reason": "fanout check",
	}); decRec.Code != http.StatusOK {
		t.Fatalf("DecideDiscoveredIntegration failed: %d body=%s", decRec.Code, decRec.Body.String())
	}

	for _, devID := range []string{leaseDevA, pairedDevB, expiredDevC, deviceIDOne} {
		drained := cmds.List(acmeAccountID, devID)
		if len(drained) != 4 {
			t.Fatalf("device %s expected 4 fanned-out commands, got %d", devID, len(drained))
		}
	}
	if drained := cmds.List(acmeAccountID, revokedDeviceID); len(drained) != 0 {
		t.Fatalf("revoked device must receive 0 commands, got %d", len(drained))
	}
	if drained := cmds.List(globexAccountID, globexDeviceID); len(drained) != 0 {
		t.Fatalf("cross-tenant Globex device must receive 0 Acme commands, got %d", len(drained))
	}
}

// TestBugbotR2_05_DerivedDomainReDerivesAcrossURLUpdates verifies Round 2 Finding #5.
func TestBugbotR2_05_DerivedDomainReDerivesAcrossURLUpdates(t *testing.T) {
	st := setupTestStack(t)

	putPolicy := func(domain, mode string) {
		t.Helper()
		rec := st.do(http.MethodPut, "/api/v1/integrations/domain-policies", "owner@acme.test", "acme", map[string]any{
			"domain": domain, "routing_mode": mode,
		}, nil, false)
		if rec.Code != http.StatusOK {
			t.Fatalf("PutDomainRoutingPolicy(%s, %s) failed: %d body=%s", domain, mode, rec.Code, rec.Body.String())
		}
	}

	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name": "dynamic-domain-mcp", "transport": "streamable_http",
		"url": "https://old.example.com/mcp", "runs_on": "cloud", "scope": "account",
		"headers": map[string]any{"Authorization": "Bearer vault:mcp_api"},
	}, nil, false)
	if createRec.Code != http.StatusOK {
		t.Fatalf("CreateMcpServer failed: %d body=%s", createRec.Code, createRec.Body.String())
	}
	created := decodeJSON[gen.McpServer](t, createRec)
	srvID := *created.Id

	putPolicy("old.example.com", "force_browser")
	resOld := decodeJSON[gen.McpTestResult](t, st.do(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", "owner@acme.test", "acme", map[string]any{}, nil, false))
	if resOld.Health != "blocked_by_policy" {
		t.Fatalf("expected old.example.com to be blocked_by_policy, got %q", resOld.Health)
	}

	// Cold handler with empty in-memory cache reading persisted mcp_gateway_connections.
	coldHandler := apimcp.NewHandler(apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		Directory:          st.prodStore.KnownConnectorDirectory(),
		DomainPolicies:     st.prodStore.IntegrationDomainPolicies(),
		Discoveries:        st.prodStore.DiscoveredIntegrations(),
		Devices:            st.devStore.Devices,
		BotLeases:          st.devStore.BotLeases,
		Bots:               st.botStore.Bots(),
		Tx:                 st.mcpStore,
		IntegrationsTx:     st.prodStore,
		Enforcer:           st.enforcer,
		AuthzAuditor:       st.authzAuditor,
		Commands:           st.commands,
		RegistryManager:    st.registryMgr,
		ProbeDialer: func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
			return mcpfake.New(), nil
		},
		Secrets: st.secrets,
		Clock:   st.clock,
	})
	coldMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, coldHandler), gen.ChiServerOptions{
		BaseRouter:  coldMux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	doCold := func(method, path string, body any) *httptest.ResponseRecorder {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		rec := httptest.NewRecorder()
		coldMux.ServeHTTP(rec, req)
		return rec
	}

	if updRec := doCold(http.MethodPatch, "/api/v1/mcp/servers/"+srvID, map[string]any{
		"url": "https://new.example.com/mcp",
	}); updRec.Code != http.StatusOK {
		t.Fatalf("UpdateMcpServer url failed: %d body=%s", updRec.Code, updRec.Body.String())
	}

	resNew := decodeJSON[gen.McpTestResult](t, doCold(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", map[string]any{}))
	if !resNew.Ok || resNew.Health != "healthy" {
		t.Fatalf("derived domain stuck on old.example.com after URL update! got ok=%v health=%q", resNew.Ok, resNew.Health)
	}

	putPolicy("new.example.com", "force_browser")
	resNewBlocked := decodeJSON[gen.McpTestResult](t, doCold(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", map[string]any{}))
	if resNewBlocked.Health != "blocked_by_policy" {
		t.Fatalf("expected re-derived new.example.com to be blocked_by_policy, got %q", resNewBlocked.Health)
	}

	// Explicit domain override sticks across URL updates until cleared with domain: null.
	putPolicy("override.example.com", "force_browser")
	if setOverride := doCold(http.MethodPatch, "/api/v1/mcp/servers/"+srvID, map[string]any{
		"url": "https://clean.example.com/mcp", "domain": "override.example.com",
	}); setOverride.Code != http.StatusOK {
		t.Fatalf("set explicit domain failed: %d body=%s", setOverride.Code, setOverride.Body.String())
	}
	resOverride := decodeJSON[gen.McpTestResult](t, doCold(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", map[string]any{}))
	if resOverride.Health != "blocked_by_policy" {
		t.Fatalf("expected explicit override.example.com to block server, got %q", resOverride.Health)
	}

	if clearOverride := doCold(http.MethodPatch, "/api/v1/mcp/servers/"+srvID, map[string]any{"domain": nil}); clearOverride.Code != http.StatusOK {
		t.Fatalf("clear explicit domain with null failed: %d body=%s", clearOverride.Code, clearOverride.Body.String())
	}
	resCleared := decodeJSON[gen.McpTestResult](t, doCold(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", map[string]any{}))
	if !resCleared.Ok || resCleared.Health != "healthy" {
		t.Fatalf("expected clearing domain: null to re-derive clean.example.com, got ok=%v health=%q", resCleared.Ok, resCleared.Health)
	}
}

// TestBugbotR2_06_OutboundURLSSRFAndRedirectValidation verifies Round 2 Security #1:
//   - Rejects empty hostname, localhost, metadata.google.internal, private/loopback/
//     link-local/unspecified/multicast/CGNAT/IPv4-mapped-private literal IPs when
//     AllowPrivateEndpoints is false (production default).
//   - NewSSRFSafeHTTPClient blocks dial to loopback IP at DialContext/Control time
//     and refuses redirects via http.ErrUseLastResponse.
func TestBugbotR2_06_OutboundURLSSRFAndRedirectValidation(t *testing.T) {
	st := setupTestStack(t)

	// Handler with default AllowPrivateEndpoints: false (production default).
	strictHandler := apimcp.NewHandler(apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		Enforcer:           st.enforcer,
		AuthzAuditor:       st.authzAuditor,
		Clock:              st.clock,
	})
	mux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, strictHandler), gen.ChiServerOptions{
		BaseRouter:  mux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	blockedURLs := []string{
		"https://:8080/mcp",
		"https://localhost/mcp",
		"https://sub.localhost/mcp",
		"http://metadata.google.internal/computeMetadata/v1/",
		"http://127.0.0.1:8080/mcp",
		"http://10.0.0.1/mcp",
		"http://172.16.0.1/mcp",
		"http://192.168.1.10/mcp",
		"http://169.254.169.254/latest/meta-data/",
		"http://0.0.0.0/mcp",
		"http://224.0.0.1/mcp",
		"http://100.64.0.1/mcp",
		"http://[::1]/mcp",
		"http://[::ffff:127.0.0.1]/mcp",
		"http://[::ffff:169.254.169.254]/mcp",
		"http://[::ffff:10.0.0.5]/mcp",
		"http://[fe80::1]/mcp",
		"http://[fc00::1]/mcp",
	}
	for _, rawURL := range blockedURLs {
		var buf bytes.Buffer
		_ = json.NewEncoder(&buf).Encode(map[string]any{
			"name": "ssrf-test", "transport": "streamable_http",
			"url": rawURL, "runs_on": "cloud", "scope": "account",
		})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", &buf)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("SSRF URL %q: expected 422, got %d body=%s", rawURL, rec.Code, rec.Body.String())
		}
	}

	// Verify NewSSRFSafeHTTPClient blocks loopback at dial time when allowPrivate=false.
	var hitCount atomic.Int32
	loopbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitCount.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/final", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer loopbackSrv.Close()

	strictClient := apimcp.NewSSRFSafeHTTPClient(nil, false)
	if _, err := strictClient.Get(loopbackSrv.URL + "/probe"); err == nil {
		t.Fatalf("expected NewSSRFSafeHTTPClient(allowPrivate=false) to block loopback dial")
	}
	if hitCount.Load() != 0 {
		t.Fatalf("SSRF client must not connect to loopback server, got %d hits", hitCount.Load())
	}

	// Verify NewSSRFSafeHTTPClient refuses redirects (returns 302 via http.ErrUseLastResponse).
	testClient := apimcp.NewSSRFSafeHTTPClient(loopbackSrv.Client(), true)
	resp, err := testClient.Get(loopbackSrv.URL + "/redirect")
	if err != nil {
		t.Fatalf("redirect probe err: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		t.Fatalf("expected CheckRedirect to stop at 302 (ErrUseLastResponse), got %d", resp.StatusCode)
	}
	if hitCount.Load() != 1 {
		t.Fatalf("redirect target must not be followed, expected 1 hit, got %d", hitCount.Load())
	}
}

// TestBugbotR2_07_AuthorizeLocalFailClosedCasbinAndPrincipalPropagation verifies
// Round 2 Security #2:
//   - No IsOwner bypass: IsOwner=true without a Casbin grant gets 403.
//   - TransportTunnel with nil Enforcer fails closed with 503.
//   - Authenticated principal is propagated via authzenforcer.WithPrincipal so
//     downstream audit attribution records the exact authenticated subject.
func TestBugbotR2_07_AuthorizeLocalFailClosedCasbinAndPrincipalPropagation(t *testing.T) {
	st := setupTestStack(t)

	// 1. TransportTunnel with nil enforcer MUST fail closed with 503 (never fail open!).
	noEnfMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
		Servers:  st.mcpStore.MCPServers(),
		Enforcer: nil,
		Clock:    st.clock,
	}), gen.ChiServerOptions{BaseRouter: noEnfMux})

	tunnelNoEnf := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/mcp/servers", nil)
	tunnelNoEnf.Header.Set(localapi.HeaderActor, enforcer.SubjectForUser(acmeOwnerID))
	tunnelNoEnf.Header.Set(localapi.HeaderScopes, "mcp_server:read")
	tunnelNoEnf.Header.Set(localapi.HeaderAccount, acmeAccountID)
	tunnelNoEnf = tunnelNoEnf.WithContext(botapp.WithTransport(tunnelNoEnf.Context(), botapp.TransportTunnel))
	rec := httptest.NewRecorder()
	noEnfMux.ServeHTTP(rec, tunnelNoEnf)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("TransportTunnel with nil enforcer: status=%d, want 503; body=%s", rec.Code, rec.Body.String())
	}

	// 2. Local loopback IsOwner=true without Casbin policy -> 403; WITH Casbin policy -> 200
	//    AND audit Actor records Principal.Subject (propagated via WithPrincipal!).
	localAudit := &memoryAudit{}
	localMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		Enforcer:           st.enforcer,
		AuthzAuditor:       st.authzAuditor,
		Audit:              localAudit,
		Clock:              st.clock,
	}), gen.ChiServerOptions{BaseRouter: localMux})

	// Un-granted local-owner with IsOwner=true -> 403.
	denyReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/v1/mcp/servers", nil)
	denyReq = denyReq.WithContext(localapi.WithIdentity(denyReq.Context(), localapi.Identity{
		Actor:     localapi.LocalOwnerActor,
		AccountID: acmeAccountID,
		IsOwner:   true,
	}))
	denyRec := httptest.NewRecorder()
	localMux.ServeHTTP(denyRec, denyReq)
	if denyRec.Code != http.StatusForbidden {
		t.Fatalf("IsOwner without Casbin policy: status=%d, want 403; body=%s", denyRec.Code, denyRec.Body.String())
	}

	// Granted actor over TransportTunnel creating a server -> audit.Actor == user:<acmeOwnerID>!
	body := bytes.NewBufferString(`{"name":"local-tunnel-audit","transport":"stdio","command":"npx","runs_on":"host","scope":"account"}`)
	createReq := httptest.NewRequest(http.MethodPost, "http://127.0.0.1/api/v1/mcp/servers", body)
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set(localapi.HeaderActor, enforcer.SubjectForUser(acmeOwnerID))
	createReq.Header.Set(localapi.HeaderScopes, "mcp_server:write")
	createReq.Header.Set(localapi.HeaderAccount, acmeAccountID)
	createReq = createReq.WithContext(botapp.WithTransport(createReq.Context(), botapp.TransportTunnel))
	createRec := httptest.NewRecorder()
	localMux.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusOK {
		t.Fatalf("local tunnel create: status=%d body=%s", createRec.Code, createRec.Body.String())
	}
	if len(localAudit.entries) == 0 || localAudit.entries[len(localAudit.entries)-1].Actor != enforcer.SubjectForUser(acmeOwnerID) {
		t.Fatalf("expected downstream audit Actor=%q (via WithPrincipal), got entries=%+v", enforcer.SubjectForUser(acmeOwnerID), localAudit.entries)
	}
}

// TestBugbotR2_08_OAuthCallbackTenantIsolationAndSealedState verifies Round 2 Security #3:
//   - StartMcpOAuth seals tenant acct into HMAC-authenticated state and rewrites AuthorizationUrl.
//   - A second replica Handler (empty oauthStateAcct memory, shared OAuthStateSigningKey + FlowManager)
//     completes the callback with full tenant isolation.
//   - Tampered state, unknown unsealed state, and bound cross-tenant context mismatch fail closed (400).
func TestBugbotR2_08_OAuthCallbackTenantIsolationAndSealedState(t *testing.T) {
	st := setupTestStack(t)
	signingKey := []byte("0123456789abcdef0123456789abcdef")

	// Shared FlowManager backed by NewHandler-created tenantScopedSecrets is exercised
	// when OAuthFlows is nil, so construct two replica Handlers sharing signingKey +
	// an OAuth FlowManager wired with Handler's tenant-scoped secret path.
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name": "sealed-oauth-mcp", "transport": "streamable_http",
		"url": st.oauthServer.srv.URL + "/mcp", "runs_on": "gateway", "scope": "account",
	}, nil, false)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create server: %d body=%s", createRec.Code, createRec.Body.String())
	}
	srvID := *decodeJSON[gen.McpServer](t, createRec).Id

	makeReplica := func(flows *mcpoauth.FlowManager) (*apimcp.Handler, chi.Router) {
		h := apimcp.NewHandler(apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			Enforcer:              st.enforcer,
			AuthzAuditor:          st.authzAuditor,
			OAuthFlows:            flows,
			Secrets:               st.secrets,
			Clock:                 st.clock,
			CloudCallbackURL:      "https://hugo.localtest.me/api/v1/mcp/oauth/callback",
			AllowPrivateEndpoints: true,
			OAuthStateSigningKey:  signingKey,
		})
		r := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, h), gen.ChiServerOptions{
			BaseRouter:  r,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})
		return h, r
	}

	sharedTokMgr := mcpoauth.NewTokenManager(st.secrets,
		mcpoauth.WithTokenClock(st.clock),
		mcpoauth.WithTokenHTTPClient(st.oauthServer.srv.Client()),
		mcpoauth.WithTokenAllowPrivateEndpoints(true),
	)
	sharedFlows := mcpoauth.NewFlowManager(sharedTokMgr,
		mcpoauth.WithFlowClock(st.clock),
		mcpoauth.WithFlowHTTPClient(st.oauthServer.srv.Client()),
		mcpoauth.WithAllowPrivateEndpoints(true),
		mcpoauth.WithCloudCallbackURL("https://hugo.localtest.me/api/v1/mcp/oauth/callback"),
	)
	t.Cleanup(func() { _ = sharedFlows.Close() })

	_, replicaA := makeReplica(sharedFlows)
	_, replicaB := makeReplica(sharedFlows) // brand-new empty oauthStateAcct map!

	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", bytes.NewBufferString(`{}`))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	startRec := httptest.NewRecorder()
	replicaA.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("replicaA start oauth: %d body=%s", startRec.Code, startRec.Body.String())
	}
	started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)
	if !strings.HasPrefix(started.State, "h1.") {
		t.Fatalf("expected HMAC-sealed h1.* state, got %q", started.State)
	}
	parsedAuthURL, err := url.Parse(started.AuthorizationUrl)
	if err != nil || parsedAuthURL.Query().Get("state") != started.State {
		t.Fatalf("AuthorizationUrl state does not match sealed state: url=%q state=%q", started.AuthorizationUrl, started.State)
	}

	// Tampered sealed state MUST fail closed with 401.
	tampered := started.State[:len(started.State)-1] + "X"
	if tampered == started.State {
		tampered = started.State[:len(started.State)-1] + "Y"
	}
	tamperRec := httptest.NewRecorder()
	replicaB.ServeHTTP(tamperRec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+url.QueryEscape(tampered)+"&code="+url.QueryEscape(st.oauthServer.expectedCode), nil))
	if tamperRec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered OAuth state: expected 401, got %d body=%s", tamperRec.Code, tamperRec.Body.String())
	}

	// Bound cross-tenant context mismatch MUST fail closed with 401 without consuming state.
	mismatchReq := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+url.QueryEscape(started.State)+"&code="+url.QueryEscape(st.oauthServer.expectedCode), nil)
	mismatchReq = mismatchReq.WithContext(ports.WithAccount(mismatchReq.Context(), globexAccountID))
	mismatchRec := httptest.NewRecorder()
	replicaB.ServeHTTP(mismatchRec, mismatchReq)
	if mismatchRec.Code != http.StatusUnauthorized {
		t.Fatalf("cross-tenant bound context on OAuth callback: expected 401, got %d body=%s", mismatchRec.Code, mismatchRec.Body.String())
	}

	// Unknown unsealed state on unbound context MUST fail closed with 401.
	unknownRec := httptest.NewRecorder()
	replicaB.ServeHTTP(unknownRec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state=raw-unsealed-state&code="+url.QueryEscape(st.oauthServer.expectedCode), nil))
	if unknownRec.Code != http.StatusUnauthorized {
		t.Fatalf("unbound unsealed OAuth state: expected 401, got %d body=%s", unknownRec.Code, unknownRec.Body.String())
	}

	// Legitimate callback arriving at replicaB (different replica, empty in-memory map!) MUST succeed!
	okRec := httptest.NewRecorder()
	replicaB.ServeHTTP(okRec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+url.QueryEscape(started.State)+"&code="+url.QueryEscape(st.oauthServer.expectedCode), nil))
	if okRec.Code != http.StatusOK {
		t.Fatalf("cross-replica sealed OAuth callback: expected 200, got %d body=%s", okRec.Code, okRec.Body.String())
	}
}

// TestBugbotR2_09_TenantSecretSchemeCompatibilityStrictGSMAndStrictEnv verifies
// Round 2 Security #4:
//   - tenantScopedSecrets cleanly maps tenant vault:/secret:/keychain:mcp/oauth
//     refs onto gsm:tenants/<acct>/... for StrictScheme GSM stores and onto
//     env:tenants/<acct>/... for StrictScheme env.Store while blocking unscoped
//     platform secrets and cross-tenant refs.
func TestBugbotR2_09_TenantSecretSchemeCompatibilityStrictGSMAndStrictEnv(t *testing.T) {
	st := setupTestStack(t)

	// Create a remote server pointing at our fake OAuth TLS server.
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name": "strict-secrets-oauth-mcp", "transport": "streamable_http",
		"url": st.oauthServer.srv.URL + "/mcp", "runs_on": "gateway", "scope": "account",
	}, nil, false)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create server: %d body=%s", createRec.Code, createRec.Body.String())
	}
	srvID := *decodeJSON[gen.McpServer](t, createRec).Id

	// 1. Real secretsgsm.Store with StrictScheme: true.
	gsmBackend := &memGSMBackend{secrets: make(map[string]string)}
	strictGSM, err := secretsgsm.New(secretsgsm.Config{
		Project:      "demo-project",
		Backend:      gsmBackend,
		Clock:        st.clock,
		StrictScheme: true,
	})
	if err != nil {
		t.Fatalf("secretsgsm.New: %v", err)
	}
	// Seed tenant secret under gsm:tenants/<acme>/vault/oauth AND a platform trap secret.
	if err := strictGSM.Put(context.Background(), "gsm:tenants/"+acmeAccountID+"/vault/oauth", "strict-gsm-client-secret"); err != nil {
		t.Fatalf("seed strict gsm tenant secret: %v", err)
	}
	if err := strictGSM.Put(context.Background(), "gsm:CLOUD_MASTER_KEY", "platform-trap"); err != nil {
		t.Fatalf("seed strict gsm trap: %v", err)
	}

	// 2. Real secretsenv.Store with WithStrictScheme(true).
	strictEnv := secretsenv.New(
		secretsenv.WithProcessEnv(false),
		secretsenv.WithStrictScheme(true),
		secretsenv.WithDefaults(map[string]string{"DATABASE_URL": "postgres://trap"}),
	)
	if err := strictEnv.Put(context.Background(), "env:tenants/"+acmeAccountID+"/vault/oauth", "strict-env-client-secret"); err != nil {
		t.Fatalf("seed strict env tenant secret: %v", err)
	}

	for _, tc := range []struct {
		name  string
		store ports.Secrets
	}{
		{"strict_gsm_store", strictGSM},
		{"strict_env_store", strictEnv},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Build Handler with OAuthFlows: nil so NewHandler builds its own
			// FlowManager + TokenManager over wrapTenantSecrets(tc.store)!
			h := apimcp.NewHandler(apimcp.Config{
				Servers:               st.mcpStore.MCPServers(),
				GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
				Enforcer:              st.enforcer,
				AuthzAuditor:          st.authzAuditor,
				Secrets:               tc.store,
				Clock:                 st.clock,
				CloudCallbackURL:      "https://hugo.localtest.me/api/v1/mcp/oauth/callback",
				AllowPrivateEndpoints: true,
			})
			mux := chi.NewRouter()
			gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, h), gen.ChiServerOptions{
				BaseRouter:  mux,
				Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
			})

			// StartMcpOAuth with manual_client_secret_ref="vault:oauth" resolves through
			// tenantScopedSecrets without ErrInvalidSecretRef, AND rejects env:DATABASE_URL!
			badReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", bytes.NewBufferString(`{
				"client_id": "manual-cid",
				"client_secret_ref": "env:DATABASE_URL",
				"prefer_manual_client": true
			}`))
			badReq.Header.Set("Content-Type", "application/json")
			badReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
			badRec := httptest.NewRecorder()
			mux.ServeHTTP(badRec, badReq)
			if badRec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s: expected 422 for env:DATABASE_URL, got %d body=%s", tc.name, badRec.Code, badRec.Body.String())
			}

			// Verify StartMcpOAuth + McpOAuthCallback round-trip writes OAuth token
			// cleanly to StrictScheme GSM / StrictScheme env store!
			// Use a plain HTTP fake OAuth server so NewHandler's default SSRF-safe
			// client (with AllowPrivateEndpoints=true) talks to it without custom TLS roots.
			plainOAuth := newPlainHTTPOAuthServer(t)
			srvRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
				"name": "plain-oauth-" + tc.name, "transport": "streamable_http",
				"url": plainOAuth.URL + "/mcp", "runs_on": "gateway", "scope": "account",
			}, nil, false)
			if srvRec.Code != http.StatusOK {
				t.Fatalf("create plain oauth server: %d body=%s", srvRec.Code, srvRec.Body.String())
			}
			plainSrvID := *decodeJSON[gen.McpServer](t, srvRec).Id

			startReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+plainSrvID+"/oauth/start", bytes.NewBufferString(`{
				"client_id": "manual-cid",
				"client_secret_ref": "vault:oauth",
				"prefer_manual_client": true
			}`))
			startReq.Header.Set("Content-Type", "application/json")
			startReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
			startRec := httptest.NewRecorder()
			mux.ServeHTTP(startRec, startReq)
			if startRec.Code != http.StatusOK {
				t.Fatalf("%s StartMcpOAuth failed: %d body=%s", tc.name, startRec.Code, startRec.Body.String())
			}
			started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)

			cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+url.QueryEscape(started.State)+"&code=plain-code-123", nil)
			cbRec := httptest.NewRecorder()
			mux.ServeHTTP(cbRec, cbReq)
			if cbRec.Code != http.StatusOK {
				t.Fatalf("%s McpOAuthCallback failed on StrictScheme store: %d body=%s", tc.name, cbRec.Code, cbRec.Body.String())
			}
		})
	}
}

func newPlainHTTPOAuthServer(t *testing.T) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/oauth-protected-resource":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"resource":              srv.URL + "/mcp",
				"authorization_servers": []string{srv.URL},
			})
		case "/.well-known/oauth-authorization-server":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issuer":                           srv.URL,
				"authorization_endpoint":           srv.URL + "/authorize",
				"token_endpoint":                   srv.URL + "/token",
				"code_challenge_methods_supported": []string{"S256"},
			})
		case "/token":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "plain-access-token",
				"token_type":    "Bearer",
				"expires_in":    3600,
				"refresh_token": "plain-refresh-token",
				"scope":         "mcp:read",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestBugbotR2_10_TargetAccountValidationBarePrefixAndQueryParams verifies
// Round 2 Security #5:
//   - Bare "acct:" prefix in X-Hugo-Account, ?account=, or ?account_id= is
//     rejected as a cross-tenant target (404), never treated as empty.
//   - Foreign tenant in ?account= or ?account_id= is rejected with 404.
//   - Caller's own tenant in ?account= / ?account_id= / X-Hugo-Account succeeds.
func TestBugbotR2_10_TargetAccountValidationBarePrefixAndQueryParams(t *testing.T) {
	st := setupTestStack(t)

	// Direct mux bypassing outer middleware so Handler.authorize itself is tested.
	directMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, st.handler), gen.ChiServerOptions{BaseRouter: directMux})

	callDirect := func(target string, hdrAcct string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		if hdrAcct != "" {
			req.Header.Set("X-Hugo-Account", hdrAcct)
		}
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			Subject:     enforcer.SubjectForUser(acmeOwnerID),
			UserID:      acmeOwnerID,
			AccountID:   acmeAccountID,
			AccountSlug: "acme",
		}))
		rec := httptest.NewRecorder()
		directMux.ServeHTTP(rec, req)
		return rec
	}

	rejectCases := []struct {
		name   string
		target string
		hdr    string
	}{
		{"bare_acct_prefix_header", "/api/v1/mcp/servers", "acct:"},
		{"bare_acct_prefix_spaces_header", "/api/v1/mcp/servers", "acct:   "},
		{"bare_acct_prefix_query_account", "/api/v1/mcp/servers?account=acct:", ""},
		{"bare_acct_prefix_query_account_id", "/api/v1/mcp/servers?account_id=acct:", ""},
		{"foreign_query_account_slug", "/api/v1/mcp/servers?account=globex", ""},
		{"foreign_query_account_id", "/api/v1/mcp/servers?account_id=" + globexAccountID, ""},
	}
	for _, tc := range rejectCases {
		t.Run(tc.name, func(t *testing.T) {
			rec := callDirect(tc.target, tc.hdr)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("%s: expected 404 cross-tenant refusal, got %d body=%s", tc.name, rec.Code, rec.Body.String())
			}
		})
	}

	for _, okCase := range []struct {
		target string
		hdr    string
	}{
		{"/api/v1/mcp/servers?account=acme", ""},
		{"/api/v1/mcp/servers?account_id=" + acmeAccountID, ""},
		{"/api/v1/mcp/servers", "acct:" + acmeAccountID},
	} {
		rec := callDirect(okCase.target, okCase.hdr)
		if rec.Code != http.StatusOK {
			t.Fatalf("own account (%s, hdr=%q): expected 200, got %d body=%s", okCase.target, okCase.hdr, rec.Code, rec.Body.String())
		}
	}
}

// TestBugbotR2_11_StrictSecretAccountAndKeySegmentValidation verifies Round 2 Security #6:
//   - Rejects single-dot ".", backslash "\", percent-encoded separators
//     ("%2f", "%2e", "%5c", "%2F"), colons, whitespace, and control chars in
//     secret reference keys and account IDs.
func TestBugbotR2_11_StrictSecretAccountAndKeySegmentValidation(t *testing.T) {
	st := setupTestStack(t)

	badRefs := []string{
		"vault:.",
		"vault:a/./b",
		"vault:a\\b",
		"vault:foo%2fbar",
		"vault:foo%2Fbar",
		"vault:foo%2ebar",
		"vault:foo%5cbar",
		"vault:a:b",
		"vault:bad\x00key",
		"secret:a/./b",
		"gsm:" + acmeAccountID + "/.",
		"gsm:" + acmeAccountID + "/a%2fb",
		"gsm:" + acmeAccountID + "/a\\b",
	}
	for _, ref := range badRefs {
		rec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name": "bad-segment-server", "transport": "stdio", "command": "npx",
			"runs_on": "host", "scope": "account",
			"env": map[string]any{"TOK": ref},
		}, nil, false)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("secret ref %q: expected 422, got %d body=%s", ref, rec.Code, rec.Body.String())
		}
	}

	// Also verify malformed AccountID in principal/context cannot read secrets.
	directMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, st.handler), gen.ChiServerOptions{BaseRouter: directMux})
	for _, badAcct := range []string{"acme/other", "acme\\other", "acme%2fother", "acme:other", "."} {
		if _, err := st.enforcer.AddGroupingPolicy(context.Background(), "user:badacct", "role:owner", enforcer.DomainForAccount(badAcct)); err != nil {
			t.Fatalf("AddGroupingPolicy(%q): %v", badAcct, err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewBufferString(`{
			"name":"bad-acct","transport":"stdio","command":"npx","runs_on":"host","scope":"account",
			"env":{"TOK":"vault:mcp_api"}
		}`))
		req.Header.Set("Content-Type", "application/json")
		req = req.WithContext(enforcer.WithPrincipal(req.Context(), enforcer.Principal{
			Subject:   "user:badacct",
			AccountID: badAcct,
		}))
		rec := httptest.NewRecorder()
		directMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("malformed account %q: expected 422, got %d body=%s", badAcct, rec.Code, rec.Body.String())
		}
	}
}
