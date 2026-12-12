package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/api/gen"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestBugbotR4StdioHelper acts as a tiny real stdio MCP server when invoked as
// a subprocess by TestBugbotR4_01_TestMcpServerProbeOAuthAndStdioDialers.
func TestBugbotR4StdioHelper(t *testing.T) {
	if os.Getenv("HUGO_R4_STDIO_HELPER") != "1" {
		return
	}
	secretVal := os.Getenv("HUGO_STDIO_SECRET")
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	enc := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string `json:"jsonrpc"`
			ID      any    `json:"id"`
			Method  string `json:"method"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		switch req.Method {
		case "initialize":
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "r4-stdio-helper", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			// Notification — no response.
		case "tools/list":
			desc := "missing_secret"
			if secretVal == "resolved-mcp-token-secret-do-not-log" {
				desc = "secret_resolved_ok"
			}
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{
							"name":        "local_stdio_probed_tool",
							"description": desc,
							"inputSchema": map[string]any{"type": "object"},
						},
					},
				},
			})
		default:
			if req.ID != nil {
				_ = enc.Encode(map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]any{},
				})
			}
		}
	}
	os.Exit(0)
}

// TestBugbotR4_01_TestMcpServerProbeOAuthAndStdioDialers verifies Round 4
// Finding #1:
//   - TestMcpServer wires its ephemeral probeMgr with an OAuth-aware HTTP
//     dialer (mcpoauth.TokenManager) that injects the stored OAuth Bearer token
//     and safely refreshes an expired token on probe!
//   - In LocalMode (WrapLocalServer), TestMcpServer wires mcpstdio.NewDialer so
//     local stdio MCP servers probe accurately (with read-only secret env
//     resolution), and custom Config.ProbeDialers overrides are respected.
func TestBugbotR4_01_TestMcpServerProbeOAuthAndStdioDialers(t *testing.T) {
	t.Run("oauth_bearer_injection_and_expired_token_refresh", func(t *testing.T) {
		st := setupTestStack(t)

		var refreshCalls atomic.Int32
		tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := r.ParseForm(); err != nil {
				http.Error(w, "bad form", http.StatusBadRequest)
				return
			}
			if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "r4-refresh-tok" {
				http.Error(w, "invalid grant", http.StatusBadRequest)
				return
			}
			refreshCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "r4-fresh-access-token",
				"token_type":    "Bearer",
				"refresh_token": "r4-rotated-refresh-tok",
				"expires_in":    3600,
			})
		}))
		defer tokenSrv.Close()

		var sawAuthHeader atomic.Value
		mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			sawAuthHeader.Store(auth)
			if auth != "Bearer r4-fresh-access-token" {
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
						"serverInfo":      map[string]any{"name": "oauth-mcp-fixture", "version": "1.0.0"},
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
							{"name": "oauth_probed_tool", "description": "requires oauth bearer", "inputSchema": map[string]any{"type": "object"}},
						},
					},
				})
			default:
				_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			}
		}))
		defer mcpSrv.Close()

		// Create remote MCP server with NO static Authorization header (relies on OAuth).
		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "oauth-remote-probe-srv",
			"transport": "streamable_http",
			"url":       mcpSrv.URL,
			"runs_on":   "cloud",
			"scope":     "account",
		}, nil, false)
		if createRec.Code != http.StatusOK {
			t.Fatalf("create server: %d %s", createRec.Code, createRec.Body.String())
		}
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		// Seed an EXPIRED OAuth token for (acmeAccountID, srvID) in st.secrets.
		expiredTok := mcpoauth.StoredToken{
			AccessToken:   "r4-stale-access-token",
			TokenType:     "Bearer",
			RefreshToken:  "r4-refresh-tok",
			ExpiresAt:     st.clock.Now().Add(-5 * time.Minute),
			IssuedAt:      st.clock.Now().Add(-1 * time.Hour),
			ClientID:      "r4-client",
			TokenEndpoint: tokenSrv.URL + "/token",
		}
		rawTok, err := json.Marshal(expiredTok)
		if err != nil {
			t.Fatalf("marshal StoredToken: %v", err)
		}
		tokKey := "gsm:tenants/" + acmeAccountID + "/mcp/oauth/" + srvID
		if err := st.secrets.Put(context.Background(), tokKey, string(rawTok)); err != nil {
			t.Fatalf("seed expired OAuth token: %v", err)
		}
		// Persist connected gateway metadata matching McpOAuthCallback so
		// TestMcpServer recognizes this server as OAuth-connected.
		if err := st.mcpStore.MCPGatewayConnections().Put(ports.WithAccount(context.Background(), acmeAccountID), mcpskills.MCPGatewayConnection{
			ID:              srvID,
			AccountID:       acmeAccountID,
			ServerID:        srvID,
			TokenCiphertext: []byte(`{"oauth_connected":true}`),
			Status:          "connected",
		}); err != nil {
			t.Fatalf("seed gateway connection metadata: %v", err)
		}

		// Real handler with ProbeDialer == nil (uses built-in OAuth-aware probe dialer).
		h := apimcp.NewHandler(apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
			Tx:                    st.mcpStore,
			Enforcer:              st.enforcer,
			AuthzAuditor:          st.authzAuditor,
			Secrets:               st.secrets,
			Clock:                 st.clock,
			AllowPrivateEndpoints: true,
		})
		mux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, h), gen.ChiServerOptions{
			BaseRouter:  mux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})

		req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("TestMcpServer status=%d body=%s", rec.Code, rec.Body.String())
		}
		res := decodeJSON[gen.McpTestResult](t, rec)
		if !res.Ok || res.Health != "healthy" || res.ToolCount == nil || *res.ToolCount != 1 {
			t.Fatalf("expected OAuth probe healthy with 1 tool, got %+v", res)
		}
		if res.Tools == nil || len(*res.Tools) != 1 || (*res.Tools)[0].Name != "oauth_probed_tool" {
			t.Fatalf("unexpected tools from OAuth probe: %+v", res.Tools)
		}
		if refreshCalls.Load() != 1 {
			t.Fatalf("expected 1 OAuth token refresh during probe, got %d", refreshCalls.Load())
		}
		if got, _ := sawAuthHeader.Load().(string); got != "Bearer r4-fresh-access-token" {
			t.Fatalf("MCP server saw Authorization=%q, want Bearer r4-fresh-access-token", got)
		}
		// Verify rotated token was safely persisted back into the secret store.
		updatedRaw, err := st.secrets.Get(context.Background(), tokKey)
		if err != nil {
			t.Fatalf("read refreshed token: %v", err)
		}
		var updated mcpoauth.StoredToken
		if err := json.Unmarshal([]byte(updatedRaw), &updated); err != nil {
			t.Fatalf("unmarshal refreshed token: %v", err)
		}
		if updated.AccessToken != "r4-fresh-access-token" || updated.RefreshToken != "r4-rotated-refresh-tok" {
			t.Fatalf("expected rotated OAuth token persisted, got access=%q refresh=%q", updated.AccessToken, updated.RefreshToken)
		}
	})

	t.Run("local_mode_stdio_probe_and_custom_probe_dialers", func(t *testing.T) {
		st := setupTestStack(t)

		exe, err := os.Executable()
		if err != nil {
			t.Fatalf("os.Executable: %v", err)
		}

		// LocalMode handler with ProbeDialer == nil so TestMcpServer uses its
		// built-in local mcpstdio.NewDialer for transport=stdio!
		localMux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
			Tx:                    st.mcpStore,
			Enforcer:              st.enforcer,
			AuthzAuditor:          st.authzAuditor,
			Secrets:               st.secrets,
			Clock:                 st.clock,
			AllowPrivateEndpoints: true,
		}), gen.ChiServerOptions{
			BaseRouter:  localMux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})

		// Seed local tenant secrets for stdio env resolution (API-MCP rejects
		// plaintext env values; every env entry must be a secret reference).
		if err := st.secrets.Put(context.Background(), "keychain:tenant/"+acmeAccountID+"/vault/helper_flag", "1"); err != nil {
			t.Fatalf("seed helper flag secret: %v", err)
		}
		if err := st.secrets.Put(context.Background(), "keychain:tenant/"+acmeAccountID+"/vault/mcp_api", "resolved-mcp-token-secret-do-not-log"); err != nil {
			t.Fatalf("seed local vault secret: %v", err)
		}

		// Create host stdio server using this test binary's stdio MCP helper.
		createBody, _ := json.Marshal(map[string]any{
			"name":      "local-stdio-helper-srv",
			"transport": "stdio",
			"command":   exe,
			"args":      []string{"-test.run=^TestBugbotR4StdioHelper$"},
			"env": map[string]any{
				"HUGO_R4_STDIO_HELPER": "vault:helper_flag",
				"HUGO_STDIO_SECRET":    "vault:mcp_api",
			},
			"runs_on": "host",
			"scope":   "account",
		})
		createReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewReader(createBody))
		createReq.Header.Set("Content-Type", "application/json")
		createReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		createRec := httptest.NewRecorder()
		localMux.ServeHTTP(createRec, createReq)
		if createRec.Code != http.StatusOK {
			t.Fatalf("create local stdio server: %d body=%s", createRec.Code, createRec.Body.String())
		}
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		probeReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{"timeout_ms":10000}`))
		probeReq.Header.Set("Content-Type", "application/json")
		probeReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		probeRec := httptest.NewRecorder()
		localMux.ServeHTTP(probeRec, probeReq)
		if probeRec.Code != http.StatusOK {
			t.Fatalf("local stdio TestMcpServer: %d body=%s", probeRec.Code, probeRec.Body.String())
		}
		res := decodeJSON[gen.McpTestResult](t, probeRec)
		if !res.Ok || res.Health != "healthy" || res.ToolCount == nil || *res.ToolCount != 1 {
			t.Fatalf("expected local stdio probe healthy with 1 tool, got %+v", res)
		}
		if res.Tools == nil || len(*res.Tools) != 1 || (*res.Tools)[0].Name != "local_stdio_probed_tool" {
			t.Fatalf("unexpected tools from local stdio probe: %+v", res.Tools)
		}
		if derefStr((*res.Tools)[0].Description) != "secret_resolved_ok" {
			t.Fatalf("stdio subprocess did not receive resolved secret env var: description=%q", derefStr((*res.Tools)[0].Description))
		}

		// Also verify custom Config.ProbeDialers[registry.TransportStdio] takes precedence.
		var customCalled atomic.Int32
		customMux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
			Servers:            st.mcpStore.MCPServers(),
			GatewayConnections: st.mcpStore.MCPGatewayConnections(),
			DomainPolicies:     st.prodStore.IntegrationDomainPolicies(),
			Tx:                 st.mcpStore,
			Enforcer:           st.enforcer,
			Secrets:            st.secrets,
			Clock:              st.clock,
			ProbeDialers: map[registry.Transport]registry.Dialer{
				registry.TransportStdio: func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
					customCalled.Add(1)
					return &trackingSession{tools: []ports.MCPTool{{Name: "custom_stdio_dialer_tool", Description: "custom"}}}, nil
				},
			},
		}), gen.ChiServerOptions{
			BaseRouter:  customMux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})
		customReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{}`))
		customReq.Header.Set("Content-Type", "application/json")
		customReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		customRec := httptest.NewRecorder()
		customMux.ServeHTTP(customRec, customReq)
		if customRec.Code != http.StatusOK {
			t.Fatalf("custom ProbeDialers TestMcpServer: %d body=%s", customRec.Code, customRec.Body.String())
		}
		customRes := decodeJSON[gen.McpTestResult](t, customRec)
		if !customRes.Ok || customCalled.Load() != 1 || customRes.Tools == nil || len(*customRes.Tools) != 1 || (*customRes.Tools)[0].Name != "custom_stdio_dialer_tool" {
			t.Fatalf("custom ProbeDialers[stdio] not used: calls=%d res=%+v", customCalled.Load(), customRes)
		}
	})
}

// collectHealthGauge reads all (placement, state) -> value data points for
// hugo.mcp.server.health from a ManualReader.
func collectHealthGauge(t *testing.T, reader *sdkmetric.ManualReader) map[string]int64 {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	out := make(map[string]int64)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "hugo.mcp.server.health" {
				continue
			}
			gauge, ok := m.Data.(metricdata.Gauge[int64])
			if !ok {
				continue
			}
			for _, dp := range gauge.DataPoints {
				pVal, _ := dp.Attributes.Value(attribute.Key("placement"))
				sVal, _ := dp.Attributes.Value(attribute.Key("state"))
				out[pVal.AsString()+"/"+sVal.AsString()] = dp.Value
			}
		}
	}
	return out
}

// TestBugbotR4_02_TestMcpServerProbeDoesNotClobberGlobalHealthGauge verifies
// Round 4 Finding #2:
//   - TestMcpServer passes an isolated no-op OpenTelemetry meter via
//     registry.WithMeter(noop.NewMeterProvider().Meter("mcp-probe")) to its
//     ephemeral probeMgr so per-request probes NEVER overwrite the live
//     RegistryManager's process-global hugo.mcp.server.health gauge!
func TestBugbotR4_02_TestMcpServerProbeDoesNotClobberGlobalHealthGauge(t *testing.T) {
	prevProvider := otel.GetMeterProvider()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	otel.SetMeterProvider(mp)
	t.Cleanup(func() {
		otel.SetMeterProvider(prevProvider)
		_ = mp.Shutdown(context.Background())
	})

	st := setupTestStack(t)

	// Live RegistryManager registered on the process-global MeterProvider with
	// 1 healthy cloud server.
	liveMgr := registry.NewManager(
		registry.WithClock(st.clock),
		registry.WithSecrets(st.secrets),
		registry.WithDialer(func(context.Context, registry.ServerConfig, map[string]string, map[string]string) (ports.MCPSession, error) {
			return &trackingSession{tools: []ports.MCPTool{{Name: "live_tool"}}}, nil
		}),
	)
	acctCtx := ports.WithAccount(context.Background(), acmeAccountID)
	if _, err := liveMgr.Connect(acctCtx, registry.ServerConfig{
		ID:        "live-srv-1",
		AccountID: acmeAccountID,
		Name:      "live-cloud-srv",
		Transport: registry.TransportStreamableHTTP,
		URL:       "https://live.example.com/mcp",
		RunsOn:    registry.RunsOnCloud,
		Scope:     registry.ScopeAccount,
		Source:    registry.SourceUser,
		Enabled:   true,
	}); err != nil {
		t.Fatalf("liveMgr.Connect: %v", err)
	}
	defer func() { _ = liveMgr.CloseAll(acctCtx) }()

	before := collectHealthGauge(t, reader)
	if before["cloud/healthy"] != 1 {
		t.Fatalf("expected live hugo.mcp.server.health{cloud/healthy}=1 before probe, got %v", before)
	}

	// Handler with real ephemeral probeMgr (ProbeDialer == nil).
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "probe-gauge-fixture", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []map[string]any{{"name": "ok_tool", "inputSchema": map[string]any{"type": "object"}}}},
			})
		}
	}))
	defer mcpSrv.Close()

	h := apimcp.NewHandler(apimcp.Config{
		Servers:               st.mcpStore.MCPServers(),
		GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
		Tx:                    st.mcpStore,
		Enforcer:              st.enforcer,
		RegistryManager:       liveMgr,
		Secrets:               st.secrets,
		Clock:                 st.clock,
		AllowPrivateEndpoints: true,
	})
	mux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, h), gen.ChiServerOptions{
		BaseRouter:  mux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	createOK := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
		"name":      "probe-gauge-ok",
		"transport": "streamable_http",
		"url":       mcpSrv.URL,
		"runs_on":   "cloud",
		"scope":     "account",
	}, nil, false)
	okID := derefStr(decodeJSON[gen.McpServer](t, createOK).Id)

	// Run probe on healthy server (which calls probeMgr.Connect -> probeMgr.CloseAll!).
	req := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+okID+"/test", bytes.NewBufferString(`{}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !decodeJSON[gen.McpTestResult](t, rec).Ok {
		t.Fatalf("expected healthy probe, got %d %s", rec.Code, rec.Body.String())
	}

	// Verify liveMgr's global hugo.mcp.server.health{cloud/healthy} is STILL 1
	// (NOT overwritten to 0 by probeMgr.CloseAll!) and no disconnected/unhealthy
	// gauge sample leaked from probeMgr.
	after := collectHealthGauge(t, reader)
	if after["cloud/healthy"] != 1 {
		t.Fatalf("ephemeral probeMgr clobbered global hugo.mcp.server.health{cloud/healthy}: got %v, want 1", after)
	}
	if _, leaked := after["cloud/disconnected"]; leaked {
		t.Fatalf("ephemeral probeMgr leaked cloud/disconnected into global gauge: %v", after)
	}
	if _, leaked := after["cloud/unhealthy"]; leaked {
		t.Fatalf("ephemeral probeMgr leaked cloud/unhealthy into global gauge: %v", after)
	}
}

type orderedSpySecrets struct {
	mu       sync.Mutex
	vals     map[string]string
	slowRefs map[string]time.Duration
	lookups  []string
}

func (s *orderedSpySecrets) Get(ctx context.Context, ref string) (string, error) {
	s.mu.Lock()
	s.lookups = append(s.lookups, ref)
	delay := s.slowRefs[ref]
	val, ok := s.vals[ref]
	s.mu.Unlock()
	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}
	if !ok {
		return "", ports.ErrNotFound
	}
	return val, nil
}

func (s *orderedSpySecrets) Put(_ context.Context, ref, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.vals == nil {
		s.vals = make(map[string]string)
	}
	s.vals[ref] = value
	return nil
}

// TestBugbotR4_03_DeriveOAuthStateSigningKeyGSMDereferenceAndOrder verifies
// Round 4 Finding #3:
//   - WireApp checks SESSION_SIGNING_KEY (env:SESSION_SIGNING_KEY, then
//     gsm:SESSION_SIGNING_KEY) FIRST right after env:HUGO_MCP_OAUTH_STATE_KEY,
//     before any unprovisioned gsm: keys, with per-call bounded timeouts.
//   - gsm: pointers returned from env: lookups are dereferenced via Secrets.Get
//     and never hashed verbatim as a static HMAC key.
//   - Unexpanded __GENERATE*__ placeholders are rejected.
func TestBugbotR4_03_DeriveOAuthStateSigningKeyGSMDereferenceAndOrder(t *testing.T) {
	newSharedFlows := func(st *testStack) *mcpoauth.FlowManager {
		flowSec := fakes.NewMemorySecrets()
		tm := mcpoauth.NewTokenManager(flowSec,
			mcpoauth.WithTokenClock(st.clock),
			mcpoauth.WithTokenHTTPClient(st.oauthServer.srv.Client()),
			mcpoauth.WithTokenAllowPrivateEndpoints(true),
		)
		return mcpoauth.NewFlowManager(tm,
			mcpoauth.WithFlowClock(st.clock),
			mcpoauth.WithFlowHTTPClient(st.oauthServer.srv.Client()),
			mcpoauth.WithAllowPrivateEndpoints(true),
			mcpoauth.WithCloudCallbackURL("https://hugo.localtest.me/api/v1/mcp/oauth/callback"),
			mcpoauth.WithFlowSecrets(flowSec),
		)
	}

	buildReplica := func(t *testing.T, st *testStack, sec ports.Secrets, flows *mcpoauth.FlowManager, secretIDs map[string]string) (*chi.Mux, time.Duration) {
		t.Helper()
		cloudApp, err := app.New(context.Background(), app.Config{
			Role:      app.RoleAPI,
			SecretIDs: secretIDs,
		}, app.WithSecrets(sec), app.WithClock(st.clock))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		cloudApp.Enforcer = st.enforcer
		cloudApp.Tx = st.mcpStore
		cloudApp.Repos.Register(mcpskills.RepoNameMCPServers, st.mcpStore.MCPServers())
		cloudApp.Repos.Register(mcpskills.RepoNameMCPGatewayConnections, st.mcpStore.MCPGatewayConnections())
		cloudApp.Repos.Register("mcp.oauth.flow_manager", flows)
		wireStart := time.Now()
		apimcp.WireApp(cloudApp)
		wireElapsed := time.Since(wireStart)

		m := chi.NewRouter()
		gen.HandlerWithOptions(cloudApp.Server, gen.ChiServerOptions{
			BaseRouter:  m,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})
		return m, wireElapsed
	}

	verifyCrossReplicaOAuth := func(t *testing.T, st *testStack, startMux, cbMux *chi.Mux, srvID string) int {
		t.Helper()
		startReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/oauth/start", bytes.NewBufferString(`{}`))
		startReq.Header.Set("Content-Type", "application/json")
		startReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
		startRec := httptest.NewRecorder()
		startMux.ServeHTTP(startRec, startReq)
		if startRec.Code != http.StatusOK {
			t.Fatalf("StartMcpOAuth failed: %d body=%s", startRec.Code, startRec.Body.String())
		}
		started := decodeJSON[gen.McpOAuthStartResponse](t, startRec)

		cbReq := httptest.NewRequest(http.MethodGet, "/api/v1/mcp/oauth/callback?state="+started.State+"&code="+st.oauthServer.expectedCode, nil)
		cbRec := httptest.NewRecorder()
		cbMux.ServeHTTP(cbRec, cbReq)
		return cbRec.Code
	}

	t.Run("checks_SESSION_SIGNING_KEY_before_unprovisioned_gsm_keys", func(t *testing.T) {
		st := setupTestStack(t)
		spy := &orderedSpySecrets{
			vals: map[string]string{
				"gsm:SESSION_SIGNING_KEY": "manifest-provisioned-session-signing-key",
			},
			slowRefs: map[string]time.Duration{
				"gsm:HUGO_MCP_OAUTH_STATE_KEY": 10 * time.Second,
				"gsm:SESSION_HMAC_SECRET":      10 * time.Second,
				"gsm:HUGO_SESSION_SECRET":      10 * time.Second,
			},
		}

		flows := newSharedFlows(st)
		muxA, wireA := buildReplica(t, st, spy, flows, nil)
		muxB, wireB := buildReplica(t, st, spy, flows, nil)
		if wireA+wireB > 250*time.Millisecond {
			t.Fatalf("WireApp stalled on unprovisioned gsm: keys instead of checking SESSION_SIGNING_KEY first: wireA=%v wireB=%v", wireA, wireB)
		}

		spy.mu.Lock()
		gotLookups := append([]string(nil), spy.lookups...)
		spy.mu.Unlock()
		wantExact := []string{
			"env:HUGO_MCP_OAUTH_STATE_KEY", "env:SESSION_SIGNING_KEY", "gsm:SESSION_SIGNING_KEY",
			"env:HUGO_MCP_OAUTH_STATE_KEY", "env:SESSION_SIGNING_KEY", "gsm:SESSION_SIGNING_KEY",
		}
		if len(gotLookups) != len(wantExact) {
			t.Fatalf("unexpected lookups: got %v, want %v", gotLookups, wantExact)
		}
		for i, want := range wantExact {
			if gotLookups[i] != want {
				t.Fatalf("lookup[%d] = %q, want %q (all=%v)", i, gotLookups[i], want, gotLookups)
			}
		}

		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name": "r4-order-oauth", "transport": "streamable_http",
			"url": st.oauthServer.srv.URL + "/mcp", "runs_on": "cloud", "scope": "account",
		}, nil, false)
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)
		if code := verifyCrossReplicaOAuth(t, st, muxA, muxB, srvID); code != http.StatusOK {
			t.Fatalf("cross-replica OAuth callback failed with status %d", code)
		}
	})

	t.Run("dereferences_gsm_pointer_and_rejects_placeholders_and_missing_gsm_target", func(t *testing.T) {
		st := setupTestStack(t)

		// Replica 1: env:SESSION_SIGNING_KEY is a gsm: pointer to the real secret.
		secPtr := &orderedSpySecrets{
			vals: map[string]string{
				"env:HUGO_MCP_OAUTH_STATE_KEY":      "__GENERATE_HEX32__",
				"env:SESSION_SIGNING_KEY":           "gsm:hugo-prod-session-signing-key",
				"gsm:hugo-prod-session-signing-key": "real-dereferenced-session-secret",
			},
		}
		// Replica 2: holds the resolved secret directly under gsm:SESSION_SIGNING_KEY.
		secDirect := &orderedSpySecrets{
			vals: map[string]string{
				"env:SESSION_SIGNING_KEY": "__GENERATE_SECRET__",
				"gsm:SESSION_SIGNING_KEY": "real-dereferenced-session-secret",
			},
		}
		flows := newSharedFlows(st)
		muxPtr, _ := buildReplica(t, st, secPtr, flows, nil)
		muxDirect, _ := buildReplica(t, st, secDirect, flows, nil)

		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name": "r4-deref-oauth", "transport": "streamable_http",
			"url": st.oauthServer.srv.URL + "/mcp", "runs_on": "cloud", "scope": "account",
		}, nil, false)
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		if code := verifyCrossReplicaOAuth(t, st, muxPtr, muxDirect, srvID); code != http.StatusOK {
			t.Fatalf("expected env gsm: pointer to dereference to same key as direct gsm secret (got status %d)", code)
		}

		// Two replicas where env:SESSION_SIGNING_KEY points to a MISSING gsm:
		// secret MUST NOT hash the literal pointer "gsm:missing-secret" into a
		// shared static HMAC key!
		secDangling := &orderedSpySecrets{
			vals: map[string]string{
				"env:SESSION_SIGNING_KEY": "gsm:missing-secret",
			},
		}
		muxDanglingA, _ := buildReplica(t, st, secDangling, flows, nil)
		muxDanglingB, _ := buildReplica(t, st, secDangling, flows, nil)
		if code := verifyCrossReplicaOAuth(t, st, muxDanglingA, muxDanglingB, srvID); code != http.StatusUnauthorized {
			t.Fatalf("dangling gsm: pointer MUST NOT derive a static shared key across replicas (got status %d, want 401)", code)
		}
	})

	t.Run("per_call_timeout_isolates_slow_candidate_before_fallback", func(t *testing.T) {
		st := setupTestStack(t)

		// Slow gsm: pointer target stalls past its per-call 500ms budget,
		// then gsm:SESSION_SIGNING_KEY still gets a fresh per-call budget and succeeds!
		secSlowPtr := &orderedSpySecrets{
			vals: map[string]string{
				"env:SESSION_SIGNING_KEY": "gsm:stalled-secret-id",
				"gsm:SESSION_SIGNING_KEY": "recovered-after-per-call-timeout",
			},
			slowRefs: map[string]time.Duration{
				"gsm:stalled-secret-id": 5 * time.Second,
			},
		}
		secDirect := &orderedSpySecrets{
			vals: map[string]string{
				"gsm:SESSION_SIGNING_KEY": "recovered-after-per-call-timeout",
			},
		}

		flows := newSharedFlows(st)
		muxSlow, wireSlow := buildReplica(t, st, secSlowPtr, flows, nil)
		if wireSlow > 1200*time.Millisecond {
			t.Fatalf("expected stalled gsm: lookup to trip per-call timeout quickly, wireSlow=%v", wireSlow)
		}
		muxDirect, _ := buildReplica(t, st, secDirect, flows, nil)

		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name": "r4-percall-oauth", "transport": "streamable_http",
			"url": st.oauthServer.srv.URL + "/mcp", "runs_on": "cloud", "scope": "account",
		}, nil, false)
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		if code := verifyCrossReplicaOAuth(t, st, muxSlow, muxDirect, srvID); code != http.StatusOK {
			t.Fatalf("expected fallback gsm:SESSION_SIGNING_KEY to succeed with fresh per-call budget (got status %d)", code)
		}
	})
}

// TestBugbotR4_04_TenantScopedSecretsLocalGSMGetAndPluralKeychainFallback
// verifies Round 4 Finding #4 end-to-end through LocalMode WrapLocalServer:
//   - LocalMode allows tenant-scoped gsm:<acct>/<name> on Get (delegating
//     through KeychainStore's WithSecretFallback).
//   - LocalMode resolves secrets stored under BOTH plural
//     keychain:tenants/<acct>/(vault|secret)/<name> AND singular
//     keychain:tenant/<acct>/(vault|secret)/<name>.
func TestBugbotR4_04_TenantScopedSecretsLocalGSMGetAndPluralKeychainFallback(t *testing.T) {
	st := setupTestStack(t)

	// Keychain backend holds a secret ONLY under the plural "tenants/" prefix,
	// while the fallback store holds a tenant-scoped "gsm:" secret.
	backend := &recordingKeychainBackend{
		vals: map[string]string{
			"tenants/" + acmeAccountID + "/vault/plural_only": "from-plural-keychain-secret",
		},
	}
	gsmFallback := fakes.NewMemorySecrets()
	if err := gsmFallback.Put(context.Background(), "gsm:tenants/"+acmeAccountID+"/local_gsm_token", "from-local-gsm-fallback"); err != nil {
		t.Fatalf("seed gsmFallback: %v", err)
	}
	ks := botapp.NewKeychainStore(
		t.TempDir(),
		botapp.WithKeychainBackend(backend),
		botapp.WithDisableFileFallback(),
		botapp.WithSecretFallback(gsmFallback),
	)

	var seenHeaders sync.Map
	mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenHeaders.Store(r.URL.Path, r.Header.Get("Authorization"))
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
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "r4-sec-fixture", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req.ID,
				"result": map[string]any{"tools": []map[string]any{{"name": "sec_tool", "inputSchema": map[string]any{"type": "object"}}}},
			})
		}
	}))
	defer mcpSrv.Close()

	localMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
		Servers:               st.mcpStore.MCPServers(),
		GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
		Tx:                    st.mcpStore,
		Enforcer:              st.enforcer,
		Secrets:               ks,
		Clock:                 st.clock,
		AllowPrivateEndpoints: true,
	}), gen.ChiServerOptions{
		BaseRouter:  localMux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	cases := []struct {
		name       string
		path       string
		authHeader string
		wantAuth   string
	}{
		{
			name:       "local_gsm_get_via_fallback",
			path:       "/gsm-check",
			authHeader: fmt.Sprintf("Bearer gsm:%s/local_gsm_token", acmeAccountID),
			wantAuth:   "Bearer from-local-gsm-fallback",
		},
		{
			name:       "plural_keychain_tenants_fallback",
			path:       "/plural-check",
			authHeader: "Bearer vault:plural_only",
			wantAuth:   "Bearer from-plural-keychain-secret",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{
				"name":      "r4-" + tc.name,
				"transport": "streamable_http",
				"url":       mcpSrv.URL + tc.path,
				"runs_on":   "cloud",
				"scope":     "account",
				"headers":   map[string]any{"Authorization": tc.authHeader},
			})
			cReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewReader(body))
			cReq.Header.Set("Content-Type", "application/json")
			cReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
			cRec := httptest.NewRecorder()
			localMux.ServeHTTP(cRec, cReq)
			if cRec.Code != http.StatusOK {
				t.Fatalf("create server %s: %d body=%s", tc.name, cRec.Code, cRec.Body.String())
			}
			srvID := derefStr(decodeJSON[gen.McpServer](t, cRec).Id)

			pReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{}`))
			pReq.Header.Set("Content-Type", "application/json")
			pReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
			pRec := httptest.NewRecorder()
			localMux.ServeHTTP(pRec, pReq)
			if pRec.Code != http.StatusOK {
				t.Fatalf("TestMcpServer %s: %d body=%s", tc.name, pRec.Code, pRec.Body.String())
			}
			res := decodeJSON[gen.McpTestResult](t, pRec)
			if !res.Ok || res.Health != "healthy" {
				t.Fatalf("expected healthy probe for %s, got %+v", tc.name, res)
			}
			got, _ := seenHeaders.Load(tc.path)
			if got != tc.wantAuth {
				t.Fatalf("server %s saw Authorization=%q, want %q", tc.path, got, tc.wantAuth)
			}
		})
	}
}
