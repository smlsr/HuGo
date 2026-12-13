package mcp_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	apimcp "github.com/hugo-ai/hugo/internal/cloud/api/mcp"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// TestBugbotR5StdioSlowHelper acts as a tiny real stdio MCP server that sleeps
// briefly before answering initialize and tools/list so timeout_ms enforcement
// can be verified deterministically without long wall-clock sleeps.
func TestBugbotR5StdioSlowHelper(t *testing.T) {
	if os.Getenv("HUGO_R5_STDIO_SLOW_HELPER") != "1" {
		return
	}
	delay := 150 * time.Millisecond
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
			time.Sleep(delay)
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"protocolVersion": "2025-03-26",
					"capabilities":    map[string]any{"tools": map[string]any{}},
					"serverInfo":      map[string]any{"name": "r5-slow-stdio", "version": "1.0.0"},
				},
			})
		case "notifications/initialized":
			// Notification — no response.
		case "tools/list":
			time.Sleep(delay)
			_ = enc.Encode(map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"tools": []map[string]any{
						{"name": "slow_stdio_tool", "description": "slow init and tools/list", "inputSchema": map[string]any{"type": "object"}},
					},
				},
			})
		default:
			if req.ID != nil {
				_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": map[string]any{}})
			}
		}
	}
	os.Exit(0)
}

type gsmIAMDeniedOAuthSecrets struct {
	mu             sync.Mutex
	inner          ports.Secrets
	oauthGetCalls  []string
	putCalls       []string
	denyOAuthError error
}

func (s *gsmIAMDeniedOAuthSecrets) Get(ctx context.Context, ref string) (string, error) {
	if strings.Contains(ref, "mcp/oauth/") {
		s.mu.Lock()
		s.oauthGetCalls = append(s.oauthGetCalls, ref)
		err := s.denyOAuthError
		s.mu.Unlock()
		if err != nil {
			return "", err
		}
	}
	if s.inner == nil {
		return "", ports.ErrNotFound
	}
	return s.inner.Get(ctx, ref)
}

func (s *gsmIAMDeniedOAuthSecrets) Put(ctx context.Context, ref, value string) error {
	s.mu.Lock()
	s.putCalls = append(s.putCalls, ref)
	s.mu.Unlock()
	if s.inner == nil {
		return ports.ErrInvalidSecretRef
	}
	return s.inner.Put(ctx, ref, value)
}

// TestBugbotR5_01_NonOAuthProbeSkipsOAuthSecretUnderGSMIAM403 verifies Round 5
// Finding #1:
//   - Non-OAuth remote HTTP/SSE MCP servers (meta.oauthConnected == false)
//     without static Authorization headers NEVER query mcp/oauth/ secrets, so
//     GCP Secret Manager per-secret IAM 403 PERMISSION_DENIED on unprovisioned
//     OAuth secrets cannot break connectivity probes!
//   - When Config.OAuthFlows != nil && Config.OAuthTokens == nil, NewHandler
//     does NOT fabricate a second disconnected TokenManager; OAuth-connected
//     servers still probe read-only with their stored valid bearer token and
//     zero competing secret writes.
func TestBugbotR5_01_NonOAuthProbeSkipsOAuthSecretUnderGSMIAM403(t *testing.T) {
	t.Run("non_oauth_http_probe_never_touches_unprovisioned_oauth_gsm_secret", func(t *testing.T) {
		st := setupTestStack(t)

		mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" {
				http.Error(w, "unexpected Authorization header on non-oauth server", http.StatusBadRequest)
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
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"protocolVersion": "2025-03-26",
						"capabilities":    map[string]any{"tools": map[string]any{}},
						"serverInfo":      map[string]any{"name": "public-mcp", "version": "1.0.0"},
					},
				})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"tools": []map[string]any{
							{"name": "public_tool", "description": "no auth required", "inputSchema": map[string]any{"type": "object"}},
						},
					},
				})
			}
		}))
		defer mcpSrv.Close()

		// Simulate GCP Secret Manager per-secret IAM returning 403 PERMISSION_DENIED
		// (NOT ports.ErrNotFound) for unprovisioned mcp/oauth/ secrets!
		iamSec := &gsmIAMDeniedOAuthSecrets{
			inner:          st.secrets,
			denyOAuthError: errors.New("rpc error: code = PermissionDenied desc = HTTP 403 PERMISSION_DENIED"),
		}

		h := apimcp.NewHandler(apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
			Tx:                    st.mcpStore,
			Enforcer:              st.enforcer,
			AuthzAuditor:          st.authzAuditor,
			Secrets:               iamSec,
			Clock:                 st.clock,
			AllowPrivateEndpoints: true,
		})
		mux := chi.NewRouter()
		gen.HandlerWithOptions(apimcp.WrapServer(gen.Unimplemented{}, h), gen.ChiServerOptions{
			BaseRouter:  mux,
			Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
		})

		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "public-no-auth-http",
			"transport": "streamable_http",
			"url":       mcpSrv.URL,
			"runs_on":   "cloud",
			"scope":     "account",
		}, nil, false)
		if createRec.Code != http.StatusOK {
			t.Fatalf("create server: %d %s", createRec.Code, createRec.Body.String())
		}
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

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
			t.Fatalf("non-OAuth probe under GSM IAM 403 failed: %+v", res)
		}

		iamSec.mu.Lock()
		oauthCalls := append([]string(nil), iamSec.oauthGetCalls...)
		iamSec.mu.Unlock()
		if len(oauthCalls) != 0 {
			t.Fatalf("non-OAuth probe must NOT query mcp/oauth/ secrets, saw: %v", oauthCalls)
		}
	})

	t.Run("custom_oauth_flows_without_token_manager_uses_readonly_bearer_without_writes", func(t *testing.T) {
		st := setupTestStack(t)

		var sawAuth atomic.Value
		mcpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			auth := r.Header.Get("Authorization")
			sawAuth.Store(auth)
			if auth != "Bearer r5-custom-flows-token" {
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
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{
						"protocolVersion": "2025-03-26",
						"capabilities":    map[string]any{"tools": map[string]any{}},
						"serverInfo":      map[string]any{"name": "oauth-ro-mcp", "version": "1.0.0"},
					},
				})
			case "notifications/initialized":
				w.WriteHeader(http.StatusAccepted)
			case "tools/list":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"jsonrpc": "2.0", "id": req.ID,
					"result": map[string]any{"tools": []map[string]any{{"name": "ro_oauth_tool", "inputSchema": map[string]any{"type": "object"}}}},
				})
			}
		}))
		defer mcpSrv.Close()

		createRec := st.do(http.MethodPost, "/api/v1/mcp/servers", "owner@acme.test", "acme", map[string]any{
			"name":      "oauth-custom-flows-only",
			"transport": "streamable_http",
			"url":       mcpSrv.URL,
			"runs_on":   "cloud",
			"scope":     "account",
		}, nil, false)
		srvID := derefStr(decodeJSON[gen.McpServer](t, createRec).Id)

		backingSec := fakes.NewMemorySecrets()
		rawTok, _ := json.Marshal(mcpoauth.StoredToken{
			AccessToken: "r5-custom-flows-token",
			TokenType:   "bearer",
			ExpiresAt:   st.clock.Now().Add(1 * time.Hour),
		})
		_ = backingSec.Put(context.Background(), "gsm:tenants/"+acmeAccountID+"/mcp/oauth/"+srvID, string(rawTok))
		spySec := &gsmIAMDeniedOAuthSecrets{inner: backingSec}

		if err := st.mcpStore.MCPGatewayConnections().Put(ports.WithAccount(context.Background(), acmeAccountID), mcpskills.MCPGatewayConnection{
			ID:              srvID,
			AccountID:       acmeAccountID,
			ServerID:        srvID,
			TokenCiphertext: []byte(`{"oauth_connected":true}`),
			Status:          "connected",
		}); err != nil {
			t.Fatalf("seed gateway connection: %v", err)
		}

		// Supply custom OAuthFlows WITHOUT OAuthTokens!
		customTM := mcpoauth.NewTokenManager(backingSec, mcpoauth.WithTokenClock(st.clock), mcpoauth.WithTokenAllowPrivateEndpoints(true))
		customFlows := mcpoauth.NewFlowManager(customTM, mcpoauth.WithFlowClock(st.clock), mcpoauth.WithAllowPrivateEndpoints(true))
		t.Cleanup(func() { _ = customFlows.Close() })

		h := apimcp.NewHandler(apimcp.Config{
			Servers:               st.mcpStore.MCPServers(),
			GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
			DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
			Tx:                    st.mcpStore,
			Enforcer:              st.enforcer,
			OAuthFlows:            customFlows,
			Secrets:               spySec,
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
			t.Fatalf("expected healthy OAuth read-only probe, got %+v", res)
		}
		if got, _ := sawAuth.Load().(string); got != "Bearer r5-custom-flows-token" {
			t.Fatalf("server saw Authorization=%q, want Bearer r5-custom-flows-token", got)
		}
		spySec.mu.Lock()
		puts := append([]string(nil), spySec.putCalls...)
		spySec.mu.Unlock()
		if len(puts) != 0 {
			t.Fatalf("read-only fallback must not write secrets when OAuthTokens is omitted, got puts=%v", puts)
		}
	})
}

// TestBugbotR5_02_LocalStdioProbePropagatesCustomTimeoutMS verifies Round 5
// Finding #2:
//   - Custom timeout_ms (including values > 15s / > 30s up to 120s) propagates
//     to probeCfg.Timeout (mcpstdio CallTimeout) and mcpstdio.WithInitTimeout
//     as well as short timeouts bounding slow stdio initialize/tools/list.
func TestBugbotR5_02_LocalStdioProbePropagatesCustomTimeoutMS(t *testing.T) {
	st := setupTestStack(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	if err := st.secrets.Put(context.Background(), "keychain:tenant/"+acmeAccountID+"/vault/slow_flag", "1"); err != nil {
		t.Fatalf("seed slow_flag: %v", err)
	}

	localMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
		Servers:               st.mcpStore.MCPServers(),
		GatewayConnections:    st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:        st.prodStore.IntegrationDomainPolicies(),
		Tx:                    st.mcpStore,
		Enforcer:              st.enforcer,
		Secrets:               st.secrets,
		Clock:                 st.clock,
		AllowPrivateEndpoints: true,
	}), gen.ChiServerOptions{
		BaseRouter:  localMux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})

	createBody, _ := json.Marshal(map[string]any{
		"name":      "r5-slow-stdio-srv",
		"transport": "stdio",
		"command":   exe,
		"args":      []string{"-test.run=^TestBugbotR5StdioSlowHelper$"},
		"env":       map[string]any{"HUGO_R5_STDIO_SLOW_HELPER": "vault:slow_flag"},
		"runs_on":   "host",
		"scope":     "account",
	})
	cReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers", bytes.NewReader(createBody))
	cReq.Header.Set("Content-Type", "application/json")
	cReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	cRec := httptest.NewRecorder()
	localMux.ServeHTTP(cRec, cReq)
	if cRec.Code != http.StatusOK {
		t.Fatalf("create slow stdio server: %d %s", cRec.Code, cRec.Body.String())
	}
	srvID := derefStr(decodeJSON[gen.McpServer](t, cRec).Id)

	// 1. Short timeout_ms (80ms < 150ms initialize sleep) MUST time out.
	shortReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{"timeout_ms":80}`))
	shortReq.Header.Set("Content-Type", "application/json")
	shortReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	shortRec := httptest.NewRecorder()
	localMux.ServeHTTP(shortRec, shortReq)
	if shortRec.Code != http.StatusOK {
		t.Fatalf("short timeout probe status=%d body=%s", shortRec.Code, shortRec.Body.String())
	}
	shortRes := decodeJSON[gen.McpTestResult](t, shortRec)
	if shortRes.Ok || shortRes.Health != "unhealthy" {
		t.Fatalf("expected 80ms probe to time out against 150ms slow stdio helper, got %+v", shortRes)
	}

	// 2. Large custom timeout_ms (45000ms > 15s DefaultInitTimeout and > 30s DefaultCallTimeout) succeeds.
	longReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{"timeout_ms":45000}`))
	longReq.Header.Set("Content-Type", "application/json")
	longReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	longRec := httptest.NewRecorder()
	localMux.ServeHTTP(longRec, longReq)
	if longRec.Code != http.StatusOK {
		t.Fatalf("long timeout probe status=%d body=%s", longRec.Code, longRec.Body.String())
	}
	longRes := decodeJSON[gen.McpTestResult](t, longRec)
	if !longRes.Ok || longRes.Health != "healthy" || longRes.ToolCount == nil || *longRes.ToolCount != 1 {
		t.Fatalf("expected 45s timeout_ms probe to succeed, got %+v", longRes)
	}

	// 3. Verify probeCfg.Timeout receives the exact requested 45s (drives mcpstdio CallTimeout).
	var seenTimeout atomic.Int64
	spyMux := chi.NewRouter()
	gen.HandlerWithOptions(apimcp.WrapLocalServer(gen.Unimplemented{}, apimcp.Config{
		Servers:            st.mcpStore.MCPServers(),
		GatewayConnections: st.mcpStore.MCPGatewayConnections(),
		DomainPolicies:     st.prodStore.IntegrationDomainPolicies(),
		Tx:                 st.mcpStore,
		Enforcer:           st.enforcer,
		Secrets:            st.secrets,
		Clock:              st.clock,
		ProbeDialers: map[registry.Transport]registry.Dialer{
			registry.TransportStdio: func(_ context.Context, cfg registry.ServerConfig, _ map[string]string, _ map[string]string) (ports.MCPSession, error) {
				seenTimeout.Store(int64(cfg.Timeout))
				return &trackingSession{tools: []ports.MCPTool{{Name: "spy_tool"}}}, nil
			},
		},
	}), gen.ChiServerOptions{
		BaseRouter:  spyMux,
		Middlewares: []gen.MiddlewareFunc{st.middleware.Handler},
	})
	spyReq := httptest.NewRequest(http.MethodPost, "/api/v1/mcp/servers/"+srvID+"/test", bytes.NewBufferString(`{"timeout_ms":45000}`))
	spyReq.Header.Set("Content-Type", "application/json")
	spyReq.Header.Set("Authorization", "Bearer "+st.token("owner@acme.test", "acme"))
	spyRec := httptest.NewRecorder()
	spyMux.ServeHTTP(spyRec, spyReq)
	if spyRec.Code != http.StatusOK {
		t.Fatalf("spy timeout probe status=%d body=%s", spyRec.Code, spyRec.Body.String())
	}
	if got := time.Duration(seenTimeout.Load()); got != 45*time.Second {
		t.Fatalf("probeCfg.Timeout = %v, want 45s", got)
	}
}
