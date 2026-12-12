package mcp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

// TestBugbotR3_01_StrictKeychainAllowlist verifies Round 3 Finding #1:
//   - On host/computer placements (allowLocalKeychain == true), ONLY explicit
//     MCP user keychain prefixes (keychain:mcp/servers/<name> and
//     keychain:mcp/user/<name>) are allowed.
//   - Privileged hugod/hugo/engine paths, internal mcp/oauth paths, bare root
//     keys, traversal segments, and cross-tenant ULID segments are rejected
//     fail-closed.
//   - On cloud/gateway placements (allowLocalKeychain == false), local MCP
//     keychain prefixes are also rejected fail-closed.
func TestBugbotR3_01_StrictKeychainAllowlist(t *testing.T) {
	st := setupTestStack(t)

	// Allowed local keychain prefixes on host and computer placements.
	allowedCases := []struct {
		name   string
		runsOn string
		ref    string
	}{
		{"host_mcp_servers", "host", "keychain:mcp/servers/linear_pat"},
		{"host_mcp_user", "host", "keychain:mcp/user/personal_token"},
		{"computer_mcp_servers_nested", "computer", "keychain:mcp/servers/github/pat"},
		{"computer_mcp_user_tenant_ulid", "computer", "keychain:mcp/user/" + acmeAccountID + "/pat"},
	}
	for _, tc := range allowedCases {
		t.Run("allow_"+tc.name, func(t *testing.T) {
			rec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
				"name":      "ok-" + tc.name,
				"transport": "stdio",
				"command":   "npx",
				"runs_on":   tc.runsOn,
				"scope":     "account",
				"device_id": deviceIDOne,
				"env":       map[string]any{"TOKEN": tc.ref},
			}, nil, false)
			if rec.Code != http.StatusOK {
				t.Fatalf("%s (%q): expected 200, got %d body=%s", tc.name, tc.ref, rec.Code, rec.Body.String())
			}
		})
	}

	// Disallowed keychain paths MUST be rejected fail-closed even on host.
	blockedHostRefs := []struct {
		name string
		ref  string
	}{
		{"hugod_install_token", "keychain:hugod/install_token"},
		{"hugo_internal", "keychain:hugo/config_secret"},
		{"engine_internal", "keychain:engine/provider_key"},
		{"mcp_oauth_internal", "keychain:mcp/oauth/" + acmeAccountID + "/srv1"},
		{"bare_root_key", "keychain:local_desktop_pat"},
		{"empty_servers_suffix", "keychain:mcp/servers/"},
		{"empty_user_suffix", "keychain:mcp/user/"},
		{"uppercase_prefix", "keychain:MCP/servers/linear_pat"},
		{"traversal_dotdot", "keychain:mcp/servers/../hugod/install_token"},
		{"traversal_percent_encoded", "keychain:mcp/servers/%2e%2e/hugod/install_token"},
		{"cross_tenant_ulid", "keychain:mcp/servers/" + globexAccountID + "/pat"},
		{"arbitrary_prefix", "keychain:system/root_secret"},
	}
	for _, tc := range blockedHostRefs {
		t.Run("deny_host_"+tc.name, func(t *testing.T) {
			rec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
				"name":      "deny-" + tc.name,
				"transport": "stdio",
				"command":   "npx",
				"runs_on":   "host",
				"scope":     "account",
				"device_id": deviceIDOne,
				"env":       map[string]any{"TOKEN": tc.ref},
			}, nil, false)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("%s (%q): expected 422, got %d body=%s", tc.name, tc.ref, rec.Code, rec.Body.String())
			}
		})
	}

	// Local MCP keychain prefixes MUST be rejected on cloud and gateway placements.
	for _, placement := range []string{"cloud", "gateway"} {
		for _, ref := range []string{"keychain:mcp/servers/linear_pat", "keychain:mcp/user/my_pat"} {
			rec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
				"name":      "deny-" + placement,
				"transport": "streamable_http",
				"url":       "https://mcp.example.com/v1",
				"runs_on":   placement,
				"scope":     "account",
				"headers":   map[string]any{"Authorization": "Bearer " + ref},
			}, nil, false)
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("placement=%s ref=%q: expected 422, got %d body=%s", placement, ref, rec.Code, rec.Body.String())
			}
		}
	}
}

// TestBugbotR3_02_IdempotentTranslatedTenantKeychainRevalidation verifies
// Round 3 Finding #2:
//   - Already-translated keychain:tenant/<acct>/(vault|secret)/<name> and
//     keychain:tenants/<acct>/(vault|secret)/<name> refs pass re-validation
//     idempotently even when allowLocalKeychain == false (cloud/gateway).
//   - wrapRegistryServerApplier succeeds on cloud/gateway CreateServerCommand
//     and UpdateServerCommand carrying already-translated tenant keychain refs.
//   - Cross-tenant <acct> and non-vault/secret sub-paths fail closed.
func TestBugbotR3_02_IdempotentTranslatedTenantKeychainRevalidation(t *testing.T) {
	st := setupTestStack(t)

	botSecrets := fakes.NewMemorySecrets(map[string]string{
		"keychain:tenant/" + acmeAccountID + "/vault/mcp_api": "resolved-vault-secret",
		"keychain:tenants/" + acmeAccountID + "/secret/oauth": "resolved-secret-oauth",
	})
	botRegMgr := registry.NewManager(
		registry.WithSecrets(botSecrets),
		registry.WithClock(st.clock),
		registry.WithRequireExplicitGrants(false),
	)
	if err := botRegMgr.RegisterDialer(registry.TransportStreamableHTTP, func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		return mcpfake.New(), nil
	}); err != nil {
		t.Fatalf("RegisterDialer: %v", err)
	}
	botAppliers := fakes.NewMemoryAppliers()
	if err := apimcp.RegisterAppliers(botAppliers, apimcp.ApplierDeps{
		RegistryManager: botRegMgr,
	}); err != nil {
		t.Fatalf("RegisterAppliers: %v", err)
	}

	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)

	// 1. Cloud & gateway CreateServerCommand / UpdateServerCommand with ALREADY-translated
	//    keychain:tenant/<acct>/vault/... and keychain:tenants/<acct>/secret/... refs MUST succeed idempotently!
	for i, placement := range []registry.Placement{registry.RunsOnCloud, registry.RunsOnGateway} {
		srvID := "01J0000000000000000009910" + string(rune('1' + i))[:1]
		srvID = srvID[:26]
		createPayload, err := json.Marshal(registry.CreateServerCommand{
			Server: registry.ServerConfig{
				ID:        srvID,
				AccountID: acmeAccountID,
				Name:      "revalidated-" + string(placement),
				Transport: registry.TransportStreamableHTTP,
				URL:       "https://mcp.example.com/v1",
				RunsOn:    placement,
				Scope:     registry.ScopeAccount,
				Source:    registry.SourceUser,
				Enabled:   true,
				Env: map[string]string{
					"V": "keychain:tenant/" + acmeAccountID + "/vault/mcp_api",
					"S": "keychain:tenants/" + acmeAccountID + "/secret/oauth",
				},
				Headers: map[string]string{
					"Authorization": "Bearer keychain:tenant/" + acmeAccountID + "/vault/mcp_api",
				},
			},
		})
		if err != nil {
			t.Fatalf("marshal create: %v", err)
		}
		res, err := botAppliers.Apply(acctCtx, ports.Command{
			CSeq:      int64(9910 + i),
			AccountID: acmeAccountID,
			DeviceID:  deviceIDOne,
			Type:      registry.CmdServerCreate,
			Payload:   createPayload,
		})
		if err != nil {
			t.Fatalf("apply create (%s): %v", placement, err)
		}
		if res.Rejected {
			t.Fatalf("expected translated cloud/gateway create (%s) to pass idempotently, got rejected reason=%q", placement, res.Reason)
		}
		gotCfg, err := botRegMgr.Get(acctCtx, srvID)
		if err != nil {
			t.Fatalf("botRegMgr.Get(%s): %v", srvID, err)
		}
		if gotCfg.Env["V"] != "keychain:tenant/"+acmeAccountID+"/vault/mcp_api" {
			t.Fatalf("expected unchanged translated env ref, got %q", gotCfg.Env["V"])
		}
		if gotCfg.Headers["Authorization"] != "Bearer keychain:tenant/"+acmeAccountID+"/vault/mcp_api" {
			t.Fatalf("expected unchanged translated header ref, got %q", gotCfg.Headers["Authorization"])
		}

		// Re-validate via UpdateServerCommand as well.
		updPayload, err := json.Marshal(registry.UpdateServerCommand{
			Server: gotCfg,
		})
		if err != nil {
			t.Fatalf("marshal update: %v", err)
		}
		updRes, err := botAppliers.Apply(acctCtx, ports.Command{
			CSeq:      int64(9920 + i),
			AccountID: acmeAccountID,
			DeviceID:  deviceIDOne,
			Type:      registry.CmdServerUpdate,
			Payload:   updPayload,
		})
		if err != nil {
			t.Fatalf("apply update (%s): %v", placement, err)
		}
		if updRes.Rejected {
			t.Fatalf("expected translated cloud/gateway update (%s) to pass idempotently, got rejected reason=%q", placement, updRes.Reason)
		}
	}

	// 2. Cross-tenant and malformed tenant keychain refs MUST be rejected fail-closed!
	badTenantRefs := []string{
		"keychain:tenant/" + globexAccountID + "/vault/mcp_api",
		"keychain:tenants/" + globexAccountID + "/secret/oauth",
		"keychain:TENANT/" + acmeAccountID + "/vault/mcp_api",
		"keychain:tenant/" + acmeAccountID + "/mcp/oauth/srv1",
		"keychain:tenant/" + acmeAccountID + "/hugod/install_token",
	}
	for i, badRef := range badTenantRefs {
		payload, _ := json.Marshal(registry.CreateServerCommand{
			Server: registry.ServerConfig{
				ID:        "01J0000000000000000009920" + string(rune('1'+i)),
				AccountID: acmeAccountID,
				Name:      "bad-tenant-ref",
				Transport: registry.TransportStreamableHTTP,
				URL:       "https://mcp.example.com/v1",
				RunsOn:    registry.RunsOnCloud,
				Scope:     registry.ScopeAccount,
				Source:    registry.SourceUser,
				Enabled:   true,
				Headers:   map[string]string{"Authorization": "Bearer " + badRef},
			},
		})
		res, err := botAppliers.Apply(acctCtx, ports.Command{
			CSeq:      int64(9930 + i),
			AccountID: acmeAccountID,
			DeviceID:  deviceIDOne,
			Type:      registry.CmdServerCreate,
			Payload:   payload,
		})
		if err != nil {
			t.Fatalf("apply badRef %q unexpected err: %v", badRef, err)
		}
		if !res.Rejected {
			t.Fatalf("expected cross-tenant/invalid ref %q to be rejected fail-closed, got accepted", badRef)
		}
	}
}

type recordingKeychainBackend struct {
	mu   sync.Mutex
	vals map[string]string
	puts []string
	gets []string
}

func (b *recordingKeychainBackend) Get(_ context.Context, _, account string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gets = append(b.gets, account)
	v, ok := b.vals[account]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (b *recordingKeychainBackend) Put(_ context.Context, _, account, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.vals == nil {
		b.vals = make(map[string]string)
	}
	b.vals[account] = value
	b.puts = append(b.puts, account)
	return nil
}

type recordingCloudSecrets struct {
	mu            sync.Mutex
	vals          map[string]string
	getRefs       []string
	putRefs       []string
	rejectSchemes map[ports.SecretScheme]bool
}

func (s *recordingCloudSecrets) Get(_ context.Context, ref string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.getRefs = append(s.getRefs, ref)
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if s.rejectSchemes[parsed.Scheme] {
		return "", ports.ErrInvalidSecretRef
	}
	v, ok := s.vals[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (s *recordingCloudSecrets) Put(_ context.Context, ref, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.putRefs = append(s.putRefs, ref)
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if s.rejectSchemes[parsed.Scheme] {
		return ports.ErrInvalidSecretRef
	}
	if s.vals == nil {
		s.vals = make(map[string]string)
	}
	s.vals[ref] = value
	return nil
}

// TestBugbotR3_03_TenantScopedSecretsExplicitCloudModeAndKeychainStore verifies
// Round 3 Finding #3:
//   - On hugod (LocalMode == true -> cloudMode == false), tenantScopedSecrets
//     uses ONLY keychain:... candidates so OAuth tokens persist into the real
//     botapp.KeychainStore backend instead of falling into volatile secretsenv
//     via gsm:... writes.
//   - On cloud (LocalMode == false -> cloudMode == true), tenantScopedSecrets
//     tries gsm:tenants/... first and falls back to keychain:... ONLY on
//     ports.ErrInvalidSecretRef.
func TestBugbotR3_03_TenantScopedSecretsExplicitCloudModeAndKeychainStore(t *testing.T) {
	t.Run("local_mode_persists_to_keychain_store_never_gsm", func(t *testing.T) {
		st := setupTestStack(t)
		backend := &recordingKeychainBackend{
			vals: map[string]string{
				"tenant/" + acmeAccountID + "/vault/oauth": "local-oauth-client-secret",
			},
		}
		ks := botapp.NewKeychainStore(t.TempDir(), botapp.WithKeychainBackend(backend), botapp.WithDisableFileFallback())

		localMux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			Tx:                    st.mcpStore,
			Enforcer:              st.enforcer,
			Secrets:               ks,
			Clock:                 st.clock,
			AllowPrivateEndpoints: true,
			OAuthStateSigningKey:  []byte("r3-local-mode-state-signing-key-32b"),
		}), gen.ChiServerOptions{
			BaseRouter:  localMux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})

		plainOAuth := newPlainHTTPOAuthServer(t)

		// Create server in acme.
		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "local-oauth-srv",
			"transport": "streamable_http",
			"url":       plainOAuth.URL + "/mcp",
			"runs_on":   "cloud",
			"scope":     "account",
		}, nil, false)
		if createRec.Code != http.StatusOK {
			t.Fatalf("create server: %d %s", createRec.Code, createRec.Body.String())
		}
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		// Start OAuth on LocalMode handler using client_secret_ref="vault:oauth"
		// (must read keychain:tenant/<acct>/vault/oauth from KeychainStore!).
		startReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", bytes.NewBufferString(`{
			"client_id": "local-client",
			"client_secret_ref": "vault:oauth",
			"prefer_manual_client": true
		}`))
		startReq.Header.Set("Content-Type", "application/json")
		startReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		startRec := httptest.NewRecorder()
		localMux.ServeHTTP(startRec, startReq)
		if startRec.Code != http.StatusOK {
			t.Fatalf("local StartMcpOAuth: %d body=%s", startRec.Code, startRec.Body.String())
		}
		started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)

		// Complete OAuth callback on LocalMode handler.
		cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+started.State+"&code="+st.oauthServer.expectedCode, nil)
		cbRec := httptest.NewRecorder()
		localMux.ServeHTTP(cbRec, cbReq)
		if cbRec.Code != http.StatusOK {
			t.Fatalf("local McpOAuthCallback: %d body=%s", cbRec.Code, cbRec.Body.String())
		}

		// Verify token was persisted directly in KeychainStore backend under
		// "mcp/oauth/<acct>/<srvID>" (NOT swallowed by volatile fallback via gsm:)!
		wantKey := "mcp/oauth/" + acmeAccountID + "/" + srvID
		persisted, err := ks.Get(context.Background(), "keychain:"+wantKey)
		if err != nil || persisted == "" {
			t.Fatalf("expected OAuth token persisted in KeychainStore under keychain:%s, got err=%v", wantKey, err)
		}
		backend.mu.Lock()
		gotInBackend := backend.vals[wantKey]
		backend.mu.Unlock()
		if gotInBackend == "" {
			t.Fatalf("KeychainStore backend did NOT receive Put for %q (wrote to volatile fallback instead!)", wantKey)
		}
	})

	t.Run("cloud_mode_prefers_gsm_and_falls_back_to_keychain_on_invalid_scheme", func(t *testing.T) {
		st := setupTestStack(t)
		recSec := &recordingCloudSecrets{
			vals: map[string]string{
				"keychain:tenant/" + acmeAccountID + "/vault/oauth": "cloud-keychain-fallback-secret",
			},
			rejectSchemes: map[ports.SecretScheme]bool{
				ports.SecretSchemeGSM: true,
			},
		}

		cloudMux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, apimcp.NewHandler(apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			Tx:                    st.mcpStore,
			Enforcer:              st.enforcer,
			Secrets:               recSec,
			Clock:                 st.clock,
			AllowPrivateEndpoints: true,
			OAuthStateSigningKey:  []byte("r3-cloud-mode-state-signing-key-32b"),
		})), gen.ChiServerOptions{
			BaseRouter:  cloudMux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})

		plainOAuth := newPlainHTTPOAuthServer(t)
		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "cloud-oauth-srv",
			"transport": "streamable_http",
			"url":       plainOAuth.URL + "/mcp",
			"runs_on":   "cloud",
			"scope":     "account",
		}, nil, false)
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		startReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", bytes.NewBufferString(`{
			"client_id": "cloud-client",
			"client_secret_ref": "vault:oauth",
			"prefer_manual_client": true
		}`))
		startReq.Header.Set("Content-Type", "application/json")
		startReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		startRec := httptest.NewRecorder()
		cloudMux.ServeHTTP(startRec, startReq)
		if startRec.Code != http.StatusOK {
			t.Fatalf("cloud StartMcpOAuth: %d body=%s", startRec.Code, startRec.Body.String())
		}
		started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)

		cbRec := httptest.NewRecorder()
		cloudMux.ServeHTTP(cbRec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+started.State+"&code="+st.oauthServer.expectedCode, nil))
		if cbRec.Code != http.StatusOK {
			t.Fatalf("cloud McpOAuthCallback: %d body=%s", cbRec.Code, cbRec.Body.String())
		}

		recSec.mu.Lock()
		defer recSec.mu.Unlock()
		wantGSM := "gsm:tenants/" + acmeAccountID + "/mcp/oauth/" + srvID
		wantKC := "keychain:mcp/oauth/" + acmeAccountID + "/" + srvID
		if len(recSec.putRefs) < 2 || recSec.putRefs[0] != wantGSM || recSec.putRefs[1] != wantKC {
			t.Fatalf("cloud Put order = %v, want [%s, %s, ...]", recSec.putRefs, wantGSM, wantKC)
		}
	})
}

// TestBugbotR3_04_EphemeralRegistryManagerForTestMcpServer verifies Round 3
// Finding #4:
//   - TestMcpServer probes using a dedicated ephemeral registry.NewManager
//     wired with read-only secrets and the SSRF-safe HTTP transport, NEVER
//     mutating or calling Connect/Delete/Close on the shared h.registryMgr.
//   - No Name/Scope collision occurs when the shared h.registryMgr already has
//     a live server with the exact same Name and Scope, and live bots never
//     observe probe tools on the shared manager.
//   - Default SSRF guard blocks loopback probes when AllowPrivateEndpoints is false.
func TestBugbotR3_04_EphemeralRegistryManagerForTestMcpServer(t *testing.T) {
	st := setupTestStack(t)

	// Real Streamable HTTP MCP test server checking Authorization header.
	var authHits atomic.Int32
	mcpHTTPServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer resolved-mcp-token-secret-do-not-log" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var req struct {
			JSONRPC string `json:"jsonrpc"`
			ID      any    `json:"id"`
			Method  string `json:"method"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.Method {
		case "initialize":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "probe-fixture", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "ephemeral_probe_tool", "description": "from real http server", "inputSchema": map[string]any{"type": "object"}},
					},
				},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
		}
	}))
	defer mcpHTTPServer.Close()

	// Shared live RegistryManager with a live session under the EXACT same Name/Scope.
	var sharedDialCalls atomic.Int32
	liveSession := &trackingSession{tools: []ports.MCPTool{{Name: "live_only_tool", Description: "live"}}}
	sharedMgr := registry.NewManager(
		registry.WithSecrets(st.secrets),
		registry.WithClock(st.clock),
		registry.WithRequireExplicitGrants(false),
	)
	if err := sharedMgr.RegisterDialer(registry.TransportStreamableHTTP, func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
		sharedDialCalls.Add(1)
		return liveSession, nil
	}); err != nil {
		t.Fatalf("RegisterDialer: %v", err)
	}

	// Handler with ProbeDialer == nil so TestMcpServer uses its real built-in
	// ephemeral registry.NewManager + mcphttp.NewDialer + NewSSRFSafeHTTPClient + readOnlySecrets!
	hRealProbe := apimcp.NewHandler(apimcp.Config{
		Servers:               st.mcpStore.MCPServers(),
		GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
		Devices:               st.devStore.Devices,
		BotLeases:             st.devStore.BotLeases,
		Bots:                  st.botStore.Bots(),
		Tx:                    st.mcpStore,
		Enforcer:              st.enforcer,
		AuthzAuditor:          st.authzAuditor,
		RegistryManager:       sharedMgr,
		Secrets:               st.secrets,
		Clock:                 st.clock,
		AllowPrivateEndpoints: true,
	})
	muxReal := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hRealProbe), gen.ChiServerOptions{
		BaseRouter:  muxReal,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	// Create server pointing to the real httptest Streamable HTTP MCP server.
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "shared-name-server",
		"transport": "streamable_http",
		"url":       mcpHTTPServer.URL,
		"runs_on":   "cloud",
		"scope":     "account",
		"headers":   map[string]any{"Authorization": "Bearer vault:mcp_api"},
	}, nil, false)
	if createRec.Code != http.StatusOK {
		t.Fatalf("create server: %d %s", createRec.Code, createRec.Body.String())
	}
	srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

	// Pre-connect live session with SAME ID, Name, and Scope on sharedMgr.
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if _, err := sharedMgr.Connect(acctCtx, registry.ServerConfig{
		ID:        srvID,
		AccountID: acmeAccountID,
		Name:      "shared-name-server",
		Transport: registry.TransportStreamableHTTP,
		URL:       mcpHTTPServer.URL,
		RunsOn:    registry.RunsOnCloud,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
	}); err != nil {
		t.Fatalf("sharedMgr.Connect: %v", err)
	}

	// Execute TestMcpServer through hRealProbe.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	rec := httptest.NewRecorder()
	muxReal.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("TestMcpServer: %d body=%s", rec.Code, rec.Body.String())
	}
	res := decodeJSON[gen.McpTestResult](t, rec)
	if !res.Ok || res.Health != "healthy" || res.ToolCount == nil || *res.ToolCount != 1 {
		t.Fatalf("expected real ephemeral HTTP probe healthy with 1 tool, got %+v", res)
	}

	// Verify sharedMgr was NEVER touched by TestMcpServer!
	if sharedDialCalls.Load() != 1 {
		t.Fatalf("sharedMgr must not be dialed during TestMcpServer: got %d calls, want 1", sharedDialCalls.Load())
	}
	if liveSession.closed.Load() != 0 {
		t.Fatalf("sharedMgr live session was closed!")
	}
	liveTools, err := sharedMgr.ListBotTools(acctCtx, atlasBotID)
	if err != nil {
		t.Fatalf("sharedMgr.ListBotTools: %v", err)
	}
	for _, tl := range liveTools {
		if strings.Contains(tl.QualifiedName, "ephemeral_probe_tool") {
			t.Fatalf("ephemeral probe tool leaked into sharedMgr live bot tools: %+v", liveTools)
		}
	}

	// Now verify AllowPrivateEndpoints=false blocks the loopback MCP server via NewSSRFSafeHTTPClient!
	hitsBefore := authHits.Load()
	hSSRF := apimcp.NewHandler(apimcp.Config{
		Servers:               st.mcpStore.MCPServers(),
		GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
		Enforcer:              st.enforcer,
		Secrets:               st.secrets,
		Clock:                 st.clock,
		AllowPrivateEndpoints: false,
	})
	muxSSRF := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, hSSRF), gen.ChiServerOptions{
		BaseRouter:  muxSSRF,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	ssrfReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{}`))
	ssrfReq.Header.Set("Content-Type", "application/json")
	ssrfReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	ssrfRec := httptest.NewRecorder()
	muxSSRF.ServeHTTP(ssrfRec, ssrfReq)
	if ssrfRec.Code != http.StatusOK {
		t.Fatalf("SSRF TestMcpServer status=%d body=%s", ssrfRec.Code, ssrfRec.Body.String())
	}
	ssrfRes := decodeJSON[gen.McpTestResult](t, ssrfRec)
	if ssrfRes.Ok || ssrfRes.Health != "unhealthy" {
		t.Fatalf("expected SSRF-blocked probe to fail closed, got %+v", ssrfRes)
	}
	if authHits.Load() != hitsBefore {
		t.Fatalf("SSRF guard failed to block dial to loopback MCP server! hits=%d -> %d", hitsBefore, authHits.Load())
	}
}

type blockingSecrets struct {
	mu           sync.Mutex
	sawDeadlines []bool
	blockUntil   chan struct{}
}

func (b *blockingSecrets) Get(ctx context.Context, _ string) (string, error) {
	_, hasDeadline := ctx.Deadline()
	b.mu.Lock()
	b.sawDeadlines = append(b.sawDeadlines, hasDeadline)
	b.mu.Unlock()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-b.blockUntil:
		return "", ports.ErrNotFound
	}
}

func (b *blockingSecrets) Put(context.Context, string, string) error {
	return errors.New("not supported")
}

// TestBugbotR3_05_BoundedOAuthStateKeyDerivation verifies Round 3 Finding #5a:
//   - WireApp bounds secret lookups with a 2-second context deadline (never
//     unbounded context.Background()).
//   - When HUGO_MCP_OAUTH_STATE_KEY is unset, two independent WireApp replicas
//     sharing SESSION_HMAC_SECRET (or HUGO_SESSION_SECRET) deterministically
//     derive the exact same HMAC-SHA256("hugo.mcp.oauth.state.v1") state signing
//     key so cross-replica OAuth callbacks verify cleanly.
func TestBugbotR3_05_BoundedOAuthStateKeyDerivation(t *testing.T) {
	t.Run("bounded_timeout_prevents_startup_hang", func(t *testing.T) {
		st := setupTestStack(t)
		blk := &blockingSecrets{blockUntil: make(chan struct{})}
		defer close(blk.blockUntil)

		cloudApp, err := app.New(context.Background(), app.Config{Role: app.RoleAPI}, app.WithSecrets(blk))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		cloudApp.Repos.Register(mcpskills.RepoNameMCPServers, st.mcpStore.MCPServers())

		start := time.Now()
		apimcp.WireApp(cloudApp)
		elapsed := time.Since(start)
		if elapsed > 3500*time.Millisecond {
			t.Fatalf("WireApp exceeded bounded timeout: elapsed=%v", elapsed)
		}
		blk.mu.Lock()
		defer blk.mu.Unlock()
		if len(blk.sawDeadlines) == 0 {
			t.Fatalf("expected WireApp to invoke Secrets.Get")
		}
		for i, has := range blk.sawDeadlines {
			if !has {
				t.Fatalf("Secrets.Get call %d had NO context deadline (unbounded context.Background())", i)
			}
		}
	})

	t.Run("multi_replica_derives_shared_key_from_SESSION_HMAC_SECRET", func(t *testing.T) {
		st := setupTestStack(t)

		// Shared FlowManager (simulating shared state store) and shared SESSION_HMAC_SECRET,
		// with HUGO_MCP_OAUTH_STATE_KEY intentionally unset.
		sharedSec := fakes.NewMemorySecrets(map[string]string{
			"env:SESSION_HMAC_SECRET": "shared-cloud-session-hmac-secret-prod-42",
		})
		sharedTM := mcpoauth.NewTokenManager(sharedSec,
			mcpoauth.WithTokenHTTPClient(st.oauthServer.srv.Client()),
			mcpoauth.WithTokenAllowPrivateEndpoints(true),
		)
		sharedFlows := mcpoauth.NewFlowManager(sharedTM,
			mcpoauth.WithFlowHTTPClient(st.oauthServer.srv.Client()),
			mcpoauth.WithAllowPrivateEndpoints(true),
			mcpoauth.WithCloudCallbackURL("https://hugo.localtest.me/api/v1/mcp/oauth/callback"),
			mcpoauth.WithFlowSecrets(sharedSec),
		)

		wireReplica := func() http.Handler {
			a, err := app.New(context.Background(), app.Config{Role: app.RoleAPI}, app.WithSecrets(sharedSec))
			if err != nil {
				t.Fatalf("app.New: %v", err)
			}
			a.Enforcer = st.enforcer
			a.Repos.Register(mcpskills.RepoNameMCPServers, st.mcpStore.MCPServers())
			a.Repos.Register(mcpskills.RepoNameMCPGatewayConnections, st.mcpStore.MCPGatewayConnections())
			a.Repos.Register("mcp.oauth.flow_manager", sharedFlows)
			apimcp.WireApp(a)
			mux := chi.NewRouter()
			gen.HandlerWithOptions(a.Server, gen.ChiServerOptions{
				BaseRouter:  mux,
				Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
			})
			return mux
		}

		replicaA := wireReplica()
		replicaB := wireReplica()

		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "derived-key-oauth-srv",
			"transport": "streamable_http",
			"url":       st.oauthServer.srv.URL + "/mcp",
			"runs_on":   "cloud",
			"scope":     "account",
		}, nil, false)
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		startReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", bytes.NewBufferString(`{}`))
		startReq.Header.Set("Content-Type", "application/json")
		startReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		startRec := httptest.NewRecorder()
		replicaA.ServeHTTP(startRec, startReq)
		if startRec.Code != http.StatusOK {
			t.Fatalf("replicaA start oauth: %d body=%s", startRec.Code, startRec.Body.String())
		}
		started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)

		// Callback hitting replicaB MUST verify replicaA's sealed state using
		// the deterministically derived HMAC-SHA256("hugo.mcp.oauth.state.v1") key!
		cbRec := httptest.NewRecorder()
		replicaB.ServeHTTP(cbRec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+started.State+"&code="+st.oauthServer.expectedCode, nil))
		if cbRec.Code != http.StatusOK {
			t.Fatalf("replicaB derived-key OAuth callback: expected 200, got %d body=%s", cbRec.Code, cbRec.Body.String())
		}
	})
}

// TestBugbotR3_06_OAuthCallbackPeekBeforeDelete verifies Round 3 Finding #5b:
//   - McpOAuthCallback peeks stateAcct FIRST, checks ctxAcct == "" || ctxAcct == stateAcct,
//     and ONLY deletes/consumes the in-memory state binding AFTER tenant check passes.
//   - A cross-tenant callback attempt (ctxAcct != stateAcct) returns 401 and MUST NOT
//     burn/delete the legitimate tenant's in-flight OAuth state (for BOTH sealed and
//     unsealed state tokens).
func TestBugbotR3_06_OAuthCallbackPeekBeforeDelete(t *testing.T) {
	st := setupTestStack(t)

	h := apimcp.NewHandler(apimcp.Config{
		Servers:               st.mcpStore.MCPServers(),
		GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
		Tx:                    st.mcpStore,
		Enforcer:              st.enforcer,
		Secrets:               st.secrets,
		Clock:                 st.clock,
		AllowPrivateEndpoints: true,
		OAuthStateSigningKey:  []byte("r3-peek-before-delete-signing-key-32b"),
	})
	mux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, h), gen.ChiServerOptions{
		BaseRouter:  mux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	plainOAuth := newPlainHTTPOAuthServer(t)
	createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "peek-oauth-srv",
		"transport": "streamable_http",
		"url":       plainOAuth.URL + "/mcp",
		"runs_on":   "cloud",
		"scope":     "account",
	}, nil, false)
	srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

	startReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", bytes.NewBufferString(`{
		"client_id": "peek-client",
		"prefer_manual_client": true
	}`))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	startRec := httptest.NewRecorder()
	mux.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("start oauth: %d body=%s", startRec.Code, startRec.Body.String())
	}
	started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)

	// Extract the raw inner state from the h1.<b64acct>.<b64rawstate>.<exp>.<mac> token
	// so we can ALSO test the unsealed h.oauthStateAcct path directly!
	parts := strings.Split(strings.TrimPrefix(started.State, "h1."), ".")
	if len(parts) != 4 {
		t.Fatalf("unexpected sealed state format: %q", started.State)
	}
	rawStateBytes, err := decodeBase64URL(parts[1])
	if err != nil {
		t.Fatalf("decode rawState: %v", err)
	}
	rawState := string(rawStateBytes)

	// 1. Cross-tenant callback with UNSEALED rawState MUST fail 401 AND NOT delete h.oauthStateAcct[rawState].
	badUnsealed := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+rawState+"&code="+st.oauthServer.expectedCode, nil)
	badUnsealed = badUnsealed.WithContext(ports.WithAccount(badUnsealed.Context(), globexAccountID))
	badUnsealedRec := httptest.NewRecorder()
	mux.ServeHTTP(badUnsealedRec, badUnsealed)
	if badUnsealedRec.Code != http.StatusUnauthorized {
		t.Fatalf("cross-tenant unsealed callback: expected 401, got %d body=%s", badUnsealedRec.Code, badUnsealedRec.Body.String())
	}

	// 2. Cross-tenant callback with SEALED state MUST also fail 401 AND NOT delete h.oauthStateAcct[rawState].
	badSealed := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+started.State+"&code="+st.oauthServer.expectedCode, nil)
	badSealed = badSealed.WithContext(ports.WithAccount(badSealed.Context(), globexAccountID))
	badSealedRec := httptest.NewRecorder()
	mux.ServeHTTP(badSealedRec, badSealed)
	if badSealedRec.Code != http.StatusUnauthorized {
		t.Fatalf("cross-tenant sealed callback: expected 401, got %d body=%s", badSealedRec.Code, badSealedRec.Body.String())
	}

	// 3. Legitimate public callback with UNSEALED rawState MUST still find the intact
	//    in-memory state binding (proving neither cross-tenant attempt deleted it!) and succeed 200!
	okRec := httptest.NewRecorder()
	mux.ServeHTTP(okRec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+rawState+"&code="+st.oauthServer.expectedCode, nil))
	if okRec.Code != http.StatusOK {
		t.Fatalf("legitimate callback after cross-tenant attempts: expected 200, got %d body=%s", okRec.Code, okRec.Body.String())
	}

	// 4. Replay after successful consumption MUST fail closed with 401!
	replayRec := httptest.NewRecorder()
	mux.ServeHTTP(replayRec, httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+rawState+"&code="+st.oauthServer.expectedCode, nil))
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed callback after consumption: expected 401, got %d body=%s", replayRec.Code, replayRec.Body.String())
	}
}

func decodeBase64URL(s string) ([]byte, error) {
	// Standard raw URL base64 decoder helper without adding an extra import alias.
	pad := (4 - len(s)%4) % 4
	padded := s + strings.Repeat("=", pad)
	padded = strings.ReplaceAll(strings.ReplaceAll(padded, "-", "+"), "_", "/")
	var out []byte
	err := json.Unmarshal([]byte(`"`+padded+`"`), &out)
	return out, err
}
