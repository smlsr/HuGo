// Acceptance tests for MCP-HTTP (streamable HTTP and legacy SSE transports).
package mcphttp_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	mcpfakes "github.com/hugo-ai/hugo/cmd/hugo-fakes/mcp"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/mcp/conformance"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

// memSecrets is a minimal in-memory ports.Secrets test double.
type memSecrets struct {
	mu     sync.RWMutex
	values map[string]string
}

func newMemSecrets(initial map[string]string) *memSecrets {
	cp := make(map[string]string, len(initial))
	for k, v := range initial {
		cp[k] = v
	}
	return &memSecrets{values: cp}
}

func (m *memSecrets) Get(_ context.Context, ref string) (string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.values[ref]
	if !ok {
		return "", ports.ErrNotFound
	}
	return v, nil
}

func (m *memSecrets) Put(_ context.Context, ref, value string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.values[ref] = value
	return nil
}

func (m *memSecrets) Delete(_ context.Context, ref string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.values, ref)
	return nil
}

// legacySSEServer is an in-process MCP 2024-11-05 HTTP+SSE fixture server
// backed by pkg/ports/mcp/fake for deterministic offline testing.
type legacySSEServer struct {
	session     *mcpfake.Session
	requireAuth string // if non-empty, requires "Bearer <requireAuth>"
	postAuthErr bool   // if true, returns 401 on POST /messages
	endpoint    string // overrides emitted endpoint event if non-empty
	callDelay   time.Duration

	mu      sync.Mutex
	streams map[string]chan []byte
}

func newLegacySSEServer(requireAuth string) *legacySSEServer {
	return &legacySSEServer{
		session:     mcpfake.New(),
		requireAuth: requireAuth,
		streams:     make(map[string]chan []byte),
	}
}

func (s *legacySSEServer) checkAuth(w http.ResponseWriter, r *http.Request) bool {
	if s.requireAuth == "" {
		return true
	}
	got := strings.TrimSpace(r.Header.Get("Authorization"))
	if got == "Bearer "+s.requireAuth {
		return true
	}
	w.Header().Set("WWW-Authenticate", `Bearer realm="legacy-sse-fixture"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
	return false
}

func (s *legacySSEServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodGet && (r.URL.Path == "/sse" || r.URL.Path == "/"):
		if !s.checkAuth(w, r) {
			return
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		sid := fmt.Sprintf("sse-%d", time.Now().UnixNano())
		ch := make(chan []byte, 32)
		s.mu.Lock()
		s.streams[sid] = ch
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.streams, sid)
			s.mu.Unlock()
		}()

		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)

		ep := s.endpoint
		if ep == "" {
			ep = "/messages?sessionId=" + sid
		}
		_, _ = fmt.Fprintf(w, "event: endpoint\ndata: %s\n\n", ep)
		flusher.Flush()

		for {
			select {
			case <-r.Context().Done():
				return
			case msg := <-ch:
				_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", msg)
				flusher.Flush()
			}
		}

	case r.Method == http.MethodPost && r.URL.Path == "/messages":
		if s.postAuthErr {
			w.Header().Set("WWW-Authenticate", `Bearer realm="legacy-sse-fixture", error="invalid_token"`)
			http.Error(w, "unauthorized on post", http.StatusUnauthorized)
			return
		}
		if !s.checkAuth(w, r) {
			return
		}
		sid := r.URL.Query().Get("sessionId")
		s.mu.Lock()
		ch := s.streams[sid]
		s.mu.Unlock()
		if ch == nil {
			http.Error(w, "unknown session", http.StatusNotFound)
			return
		}

		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id,omitempty"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params,omitempty"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		if req.Method == "notifications/initialized" || len(bytes.TrimSpace(req.ID)) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}

		w.WriteHeader(http.StatusAccepted)

		go func() {
			if req.Method == "tools/call" && s.callDelay > 0 {
				time.Sleep(s.callDelay)
			}
			resp := s.dispatch(context.Background(), req.ID, req.Method, req.Params)
			raw, _ := json.Marshal(resp)
			select {
			case ch <- raw:
			case <-time.After(2 * time.Second):
			}
		}()

	default:
		http.NotFound(w, r)
	}
}

func (s *legacySSEServer) dispatch(ctx context.Context, id json.RawMessage, method string, params json.RawMessage) map[string]any {
	okResp := func(res any) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": id, "result": res}
	}
	errResp := func(code int, msg string) map[string]any {
		return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": msg}}
	}

	switch method {
	case "initialize":
		return okResp(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}, "resources": map[string]any{}, "prompts": map[string]any{}},
			"serverInfo":      map[string]any{"name": "legacy-sse-fixture", "version": "1.0.0"},
		})
	case "ping":
		return okResp(map[string]any{})
	case "tools/list":
		tools, err := s.session.Tools(ctx)
		if err != nil {
			return errResp(-32603, err.Error())
		}
		return okResp(map[string]any{"tools": tools})
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return errResp(-32602, "invalid params")
		}
		res, err := s.session.Call(ctx, p.Name, p.Arguments)
		if err != nil {
			if errors.Is(err, ports.ErrUnknownTool) {
				return errResp(-32602, err.Error())
			}
			return errResp(-32603, err.Error())
		}
		return okResp(res)
	case "resources/list":
		res, err := s.session.Resources(ctx)
		if err != nil {
			return errResp(-32603, err.Error())
		}
		return okResp(map[string]any{"resources": res})
	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return errResp(-32602, "invalid params")
		}
		res, err := s.session.ReadResource(ctx, p.URI)
		if err != nil {
			if errors.Is(err, ports.ErrUnknownResource) {
				return errResp(-32002, err.Error())
			}
			return errResp(-32603, err.Error())
		}
		return okResp(map[string]any{"contents": res})
	case "prompts/list":
		res, err := s.session.Prompts(ctx)
		if err != nil {
			return errResp(-32603, err.Error())
		}
		return okResp(map[string]any{"prompts": res})
	default:
		return errResp(-32601, "method not found: "+method)
	}
}

// AC-1: Given the fixture server with a bearer header, when connected, then
// four tools are listed. Also verifies plain fixture server, SSE-framed POST
// responses, legacy SSE transport, registry.Manager integration, and full
// ports.MCPSession conformance.
func TestAC1_FixtureServerPlainAndBearerFourTools(t *testing.T) {
	t.Run("streamable_http_plain_fixture", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandler())
		defer srv.Close()

		cfg := registry.ServerConfig{
			ID:        "srv-plain",
			Name:      "fixture",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL,
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		}

		sess, err := mcphttp.Connect(context.Background(), cfg)
		if err != nil {
			t.Fatalf("Connect plain fixture failed: %v", err)
		}
		defer func() { _ = sess.Close() }()

		if sess.SessionID() == "" {
			t.Errorf("expected non-empty Mcp-Session-Id after initialize")
		}
		if sess.ProtocolVersion() != mcphttp.DefaultProtocolVersion {
			t.Errorf("ProtocolVersion = %q, want %q", sess.ProtocolVersion(), mcphttp.DefaultProtocolVersion)
		}
		if sess.Timeout() != mcphttp.DefaultTimeout {
			t.Errorf("Timeout = %s, want %s", sess.Timeout(), mcphttp.DefaultTimeout)
		}
		if err := sess.Ping(context.Background()); err != nil {
			t.Fatalf("Ping() failed: %v", err)
		}

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() failed: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("Tools() len = %d, want 4", len(tools))
		}

		bigRes, err := sess.Call(context.Background(), "big_result", nil)
		if err != nil {
			t.Fatalf("Call(big_result) failed: %v", err)
		}
		if len(bigRes.Content) != 1 || len(bigRes.Content[0].Text) < mcpfake.BigResultBytes {
			t.Fatalf("big_result len = %d, want >= %d", len(bigRes.Content[0].Text), mcpfake.BigResultBytes)
		}

		if err := sess.Close(); err != nil {
			t.Fatalf("Close() failed: %v", err)
		}
		if _, err := sess.Tools(context.Background()); !errors.Is(err, ports.ErrMCPSessionClosed) {
			t.Fatalf("Tools() after Close() err = %v, want ports.ErrMCPSessionClosed", err)
		}
	})

	t.Run("streamable_http_bearer_resolved_secret_ref_lists_four_tools", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{
			BearerToken: "fixture-secret-bearer-token-99",
		}))
		defer srv.Close()

		secrets := newMemSecrets(map[string]string{
			"keychain:mcp/fixture/token": "fixture-secret-bearer-token-99",
		})
		cfg := registry.ServerConfig{
			ID:        "srv-bearer",
			Name:      "fixture-bearer",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL + "/?auth=bearer",
			Headers: map[string]string{
				"Authorization": "Bearer keychain:mcp/fixture/token",
				"X-Tenant":      "acme",
			},
			RunsOn:  registry.RunsOnCloud,
			Scope:   registry.ScopeAccount,
			Enabled: true,
		}

		sess, err := mcphttp.DialStreamableHTTP(context.Background(), cfg, mcphttp.WithSecrets(secrets))
		if err != nil {
			t.Fatalf("DialStreamableHTTP bearer failed: %v", err)
		}
		defer func() { _ = sess.Close() }()

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() failed: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("Tools() count = %d, want 4", len(tools))
		}
		names := make([]string, len(tools))
		for i, tool := range tools {
			names[i] = tool.Name
		}
		for _, want := range []string{"echo", "create_note", "send_note", "big_result"} {
			if !slices.Contains(names, want) {
				t.Errorf("Tools() missing %q (got %v)", want, names)
			}
		}

		res, err := sess.Call(context.Background(), "echo", map[string]any{"text": "bearer-ok"})
		if err != nil {
			t.Fatalf("Call(echo) failed: %v", err)
		}
		if len(res.Content) != 1 || res.Content[0].Text != "bearer-ok" {
			t.Fatalf("Call(echo) = %+v, want text bearer-ok", res)
		}
	})

	t.Run("streamable_http_sse_framed_post_responses", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{
			BearerToken: "sse-stream-bearer-token-42",
		}))
		defer srv.Close()

		secrets := newMemSecrets(map[string]string{
			"env:MCP_SSE_TOKEN": "sse-stream-bearer-token-42",
		})
		cfg := registry.ServerConfig{
			ID:        "srv-stream-sse",
			Name:      "fixture-stream-sse",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL + "/?auth=bearer&stream=sse",
			Headers: map[string]string{
				"Authorization": "Bearer env:MCP_SSE_TOKEN",
			},
			RunsOn:  registry.RunsOnCloud,
			Scope:   registry.ScopeAccount,
			Enabled: true,
		}

		sess, err := mcphttp.Connect(context.Background(), cfg, mcphttp.WithSecrets(secrets))
		if err != nil {
			t.Fatalf("Connect stream=sse failed: %v", err)
		}
		defer func() { _ = sess.Close() }()

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("Tools() over SSE-framed POST failed: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("Tools() count = %d, want 4", len(tools))
		}

		bigRes, err := sess.Call(context.Background(), "big_result", nil)
		if err != nil {
			t.Fatalf("Call(big_result) over SSE-framed POST failed: %v", err)
		}
		if len(bigRes.Content) != 1 || len(bigRes.Content[0].Text) < mcpfake.BigResultBytes {
			t.Fatalf("big_result len = %d, want >= %d", len(bigRes.Content[0].Text), mcpfake.BigResultBytes)
		}
	})

	t.Run("legacy_sse_transport_bearer_lists_four_tools", func(t *testing.T) {
		sseHandler := newLegacySSEServer("legacy-sse-secret-77")
		srv := httptest.NewServer(sseHandler)
		defer srv.Close()

		secrets := newMemSecrets(map[string]string{
			"keychain:mcp/legacy/token": "legacy-sse-secret-77",
		})
		cfg := registry.ServerConfig{
			ID:        "srv-legacy-sse",
			Name:      "legacy-sse",
			Transport: registry.TransportSSE,
			URL:       srv.URL + "/sse",
			Headers: map[string]string{
				"Authorization": "Bearer keychain:mcp/legacy/token",
			},
			RunsOn:  registry.RunsOnCloud,
			Scope:   registry.ScopeAccount,
			Enabled: true,
		}

		sess, err := mcphttp.DialSSE(context.Background(), cfg, mcphttp.WithSecrets(secrets))
		if err != nil {
			t.Fatalf("DialSSE failed: %v", err)
		}
		defer func() { _ = sess.Close() }()

		tools, err := sess.Tools(context.Background())
		if err != nil {
			t.Fatalf("SSE Tools() failed: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("SSE Tools() count = %d, want 4", len(tools))
		}

		bigRes, err := sess.Call(context.Background(), "big_result", nil)
		if err != nil {
			t.Fatalf("SSE Call(big_result) failed: %v", err)
		}
		if len(bigRes.Content) != 1 || len(bigRes.Content[0].Text) < mcpfake.BigResultBytes {
			t.Fatalf("SSE big_result len = %d, want >= %d", len(bigRes.Content[0].Text), mcpfake.BigResultBytes)
		}
	})

	t.Run("registry_manager_integration_with_bearer_header", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{
			BearerToken: "registry-bearer-secret-55",
		}))
		defer srv.Close()

		secrets := newMemSecrets(map[string]string{
			"keychain:mcp/acme/token": "registry-bearer-secret-55",
		})
		mgr := registry.NewManager(registry.WithSecrets(secrets))
		if err := mcphttp.Register(mgr); err != nil {
			t.Fatalf("mcphttp.Register failed: %v", err)
		}
		defer func() { _ = mgr.CloseAll(context.Background()) }()

		ctx := ports.WithAccount(context.Background(), "acme")
		cfg := registry.ServerConfig{
			ID:        "srv-acme-http",
			Name:      "acme_mcp",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL + "/?auth=bearer",
			Headers: map[string]string{
				"Authorization": "Bearer keychain:mcp/acme/token",
			},
			RunsOn:  registry.RunsOnCloud,
			Scope:   registry.ScopeAccount,
			Enabled: true,
		}
		if _, err := mgr.Create(ctx, cfg); err != nil {
			t.Fatalf("mgr.Create failed: %v", err)
		}
		if err := mgr.GrantBot(ctx, "atlas", "srv-acme-http"); err != nil {
			t.Fatalf("mgr.GrantBot failed: %v", err)
		}

		tools, err := mgr.ListBotTools(ctx, "atlas")
		if err != nil {
			t.Fatalf("mgr.ListBotTools failed: %v", err)
		}
		if len(tools) != 4 {
			t.Fatalf("mgr.ListBotTools count = %d, want 4", len(tools))
		}
	})

	t.Run("ports_conformance_streamable_http", func(t *testing.T) {
		conformance.RunSessionSuite(t, func(t *testing.T) ports.MCPSession {
			srv := httptest.NewServer(mcpfakes.NewHandler())
			t.Cleanup(srv.Close)
			sess, err := mcphttp.DialStreamableHTTP(context.Background(), registry.ServerConfig{
				ID:        "conf-http",
				Name:      "conf_http",
				Transport: registry.TransportStreamableHTTP,
				URL:       srv.URL,
				RunsOn:    registry.RunsOnCloud,
				Scope:     registry.ScopeAccount,
				Enabled:   true,
			})
			if err != nil {
				t.Fatalf("DialStreamableHTTP conformance setup failed: %v", err)
			}
			return sess
		})
	})

	t.Run("ports_conformance_legacy_sse", func(t *testing.T) {
		conformance.RunSessionSuite(t, func(t *testing.T) ports.MCPSession {
			srv := httptest.NewServer(newLegacySSEServer(""))
			t.Cleanup(srv.Close)
			sess, err := mcphttp.DialSSE(context.Background(), registry.ServerConfig{
				ID:        "conf-sse",
				Name:      "conf_sse",
				Transport: registry.TransportSSE,
				URL:       srv.URL + "/sse",
				RunsOn:    registry.RunsOnCloud,
				Scope:     registry.ScopeAccount,
				Enabled:   true,
			})
			if err != nil {
				t.Fatalf("DialSSE conformance setup failed: %v", err)
			}
			return sess
		})
	})
}

// AC-2: Given a 401, when connect returns, then the class is `auth_required`
// and the header names to check are included. Also covers OAuth resource
// metadata discovery, custom auth headers, 403 forbidden, SSE 401, missing
// secret refs, and strict secret/email redaction on auth refusals.
func TestAC2_Unauthorized401ClassificationAndHeaderNames(t *testing.T) {
	t.Run("streamable_http_401_missing_bearer_includes_authorization_header", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandler())
		defer srv.Close()

		_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-401",
			Name:      "unauth",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL + "/?auth=bearer",
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		if err == nil {
			t.Fatalf("expected 401 connect error, got nil")
		}
		if !errors.Is(err, mcphttp.ErrAuthRequired) {
			t.Fatalf("errors.Is(err, ErrAuthRequired) = false; err=%v", err)
		}
		if got := mcphttp.Classify(err); got != mcphttp.ErrorClassAuthRequired {
			t.Fatalf("Classify(err) = %q, want %q", got, mcphttp.ErrorClassAuthRequired)
		}
		te, ok := mcphttp.AsTransportError(err)
		if !ok {
			t.Fatalf("expected *TransportError, got %T", err)
		}
		if te.StatusCode != http.StatusUnauthorized {
			t.Errorf("StatusCode = %d, want 401", te.StatusCode)
		}
		if !slices.Contains(te.HeaderNames, "Authorization") {
			t.Errorf("HeaderNames = %v, want Authorization included", te.HeaderNames)
		}
		if te.FixAction != mcphttp.FixActionFixKeys {
			t.Errorf("FixAction = %q, want %q", te.FixAction, mcphttp.FixActionFixKeys)
		}
		if !strings.Contains(err.Error(), "auth_required") || !strings.Contains(err.Error(), "Authorization") {
			t.Errorf("error string %q should mention auth_required and Authorization", err.Error())
		}
	})

	t.Run("streamable_http_401_includes_all_configured_auth_header_names_without_leaking_secrets", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{
			BearerToken: "expected-other-token",
		}))
		defer srv.Close()

		const badSecret = "super-secret-bad-token-xyz123"
		const apiKeyVal = "sk-live-secret-key-987654321"
		secrets := newMemSecrets(map[string]string{
			"keychain:mcp/bad/bearer": badSecret,
			"keychain:mcp/bad/apikey": apiKeyVal,
		})

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugo-mcp-http-test",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-401-multi",
			Name:      "unauth_multi",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL + "/?auth=bearer",
			Headers: map[string]string{
				"Authorization": "Bearer keychain:mcp/bad/bearer",
				"X-Api-Key":     "keychain:mcp/bad/apikey",
			},
			RunsOn:  registry.RunsOnCloud,
			Scope:   registry.ScopeAccount,
			Enabled: true,
		}, mcphttp.WithSecrets(secrets), mcphttp.WithLogger(logger))
		if err == nil {
			t.Fatalf("expected 401 error, got nil")
		}

		te, ok := mcphttp.AsTransportError(err)
		if !ok || te.Class != mcphttp.ErrorClassAuthRequired {
			t.Fatalf("expected auth_required TransportError, got %v", err)
		}
		for _, hdr := range []string{"Authorization", "X-Api-Key"} {
			if !slices.Contains(te.HeaderNames, hdr) {
				t.Errorf("HeaderNames = %v, missing %q", te.HeaderNames, hdr)
			}
		}

		// Neither error text nor logs may leak resolved secret values.
		for _, secret := range []string{badSecret, apiKeyVal} {
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaked secret %q: %s", secret, err.Error())
			}
			if strings.Contains(logBuf.String(), secret) {
				t.Errorf("logs leaked secret %q: %s", secret, logBuf.String())
			}
		}
	})

	t.Run("streamable_http_401_oauth_extracts_resource_metadata_and_sign_in_action", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandler())
		defer srv.Close()

		_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-oauth-401",
			Name:      "oauth_srv",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL + "/?auth=oauth",
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		if err == nil {
			t.Fatalf("expected 401 OAuth error, got nil")
		}
		te, ok := mcphttp.AsTransportError(err)
		if !ok || te.Class != mcphttp.ErrorClassAuthRequired {
			t.Fatalf("expected auth_required, got %v", err)
		}
		wantMeta := srv.URL + "/.well-known/oauth-protected-resource"
		if te.ResourceMetadata != wantMeta {
			t.Errorf("ResourceMetadata = %q, want %q", te.ResourceMetadata, wantMeta)
		}
		if te.FixAction != mcphttp.FixActionSignIn {
			t.Errorf("FixAction = %q, want %q", te.FixAction, mcphttp.FixActionSignIn)
		}
		if !slices.Contains(te.HeaderNames, "Authorization") {
			t.Errorf("HeaderNames = %v, want Authorization", te.HeaderNames)
		}
	})

	t.Run("http_403_forbidden_classified_auth_required_and_redacts_email", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="owner@acme.test", error="insufficient_scope"`)
			http.Error(w, "forbidden for owner@acme.test", http.StatusForbidden)
		}))
		defer srv.Close()

		_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-403",
			Name:      "forbidden",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL,
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		if err == nil {
			t.Fatalf("expected 403 error, got nil")
		}
		te, ok := mcphttp.AsTransportError(err)
		if !ok || te.Class != mcphttp.ErrorClassAuthRequired || te.StatusCode != http.StatusForbidden {
			t.Fatalf("expected auth_required 403, got %+v", te)
		}
		if strings.Contains(err.Error(), "owner@acme.test") || strings.Contains(te.WWWAuthenticate, "owner@acme.test") {
			t.Errorf("auth refusal leaked email: err=%q www=%q", err.Error(), te.WWWAuthenticate)
		}
	})

	t.Run("legacy_sse_401_on_stream_and_on_post", func(t *testing.T) {
		// 401 on initial SSE GET stream.
		srv := httptest.NewServer(newLegacySSEServer("sse-valid-tok"))
		defer srv.Close()

		_, err := mcphttp.DialSSE(context.Background(), registry.ServerConfig{
			ID:        "sse-401-get",
			Name:      "sse_401_get",
			Transport: registry.TransportSSE,
			URL:       srv.URL + "/sse",
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		if !errors.Is(err, mcphttp.ErrAuthRequired) {
			t.Fatalf("SSE GET 401 err = %v, want ErrAuthRequired", err)
		}
		if te, ok := mcphttp.AsTransportError(err); !ok || !slices.Contains(te.HeaderNames, "Authorization") {
			t.Fatalf("SSE GET 401 missing Authorization in HeaderNames: %+v", te)
		}

		// 401 on subsequent SSE POST /messages.
		postFailSrv := newLegacySSEServer("")
		postFailSrv.postAuthErr = true
		srv2 := httptest.NewServer(postFailSrv)
		defer srv2.Close()

		_, err = mcphttp.DialSSE(context.Background(), registry.ServerConfig{
			ID:        "sse-401-post",
			Name:      "sse_401_post",
			Transport: registry.TransportSSE,
			URL:       srv2.URL + "/sse",
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		if !errors.Is(err, mcphttp.ErrAuthRequired) {
			t.Fatalf("SSE POST 401 err = %v, want ErrAuthRequired", err)
		}
	})

	t.Run("missing_secret_ref_classified_auth_required", func(t *testing.T) {
		srv := httptest.NewServer(mcpfakes.NewHandler())
		defer srv.Close()

		_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-missing-sec",
			Name:      "missing_sec",
			Transport: registry.TransportStreamableHTTP,
			URL:       srv.URL + "/?auth=bearer",
			Headers: map[string]string{
				"X-Auth-Token": "keychain:mcp/missing/key",
			},
			RunsOn:  registry.RunsOnCloud,
			Scope:   registry.ScopeAccount,
			Enabled: true,
		}, mcphttp.WithSecrets(newMemSecrets(nil)))
		if !errors.Is(err, mcphttp.ErrAuthRequired) {
			t.Fatalf("missing secret ref err = %v, want ErrAuthRequired", err)
		}
		te, ok := mcphttp.AsTransportError(err)
		if !ok || !slices.Contains(te.HeaderNames, "X-Auth-Token") {
			t.Fatalf("missing secret ref HeaderNames = %+v, want X-Auth-Token", te)
		}
	})
}

// AC-3: Test: `go test ./internal/mcp/http/...` exits 0 from a clean checkout
// and covers timeout (30 s default + fast override), unreachable, protocol,
// security guards (SSRF/redirect/CRLF/userinfo), concurrency under -race, and
// structured mcp.mcp_http logging without secret leakage.
func TestAC3_TimeoutsErrorClassesSecurityAndCleanCheckoutNFR(t *testing.T) {
	if mcphttp.DefaultTimeout != 30*time.Second {
		t.Fatalf("DefaultTimeout = %s, want 30s", mcphttp.DefaultTimeout)
	}

	t.Run("streamable_http_connect_and_call_timeout", func(t *testing.T) {
		// Connect timeout against slow server.
		slowConnect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(500 * time.Millisecond):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		}))
		defer slowConnect.Close()

		_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-slow-conn",
			Name:      "slow_conn",
			Transport: registry.TransportStreamableHTTP,
			URL:       slowConnect.URL,
			Timeout:   60 * time.Millisecond,
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		if !errors.Is(err, mcphttp.ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("slow connect err = %v, want ErrTimeout + DeadlineExceeded", err)
		}
		if got := mcphttp.Classify(err); got != mcphttp.ErrorClassTimeout {
			t.Fatalf("Classify = %q, want %q", got, mcphttp.ErrorClassTimeout)
		}

		// Call timeout after fast handshake.
		base := mcpfakes.NewHandler()
		slowCall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			if strings.Contains(string(body), `"tools/call"`) {
				select {
				case <-time.After(500 * time.Millisecond):
				case <-r.Context().Done():
					return
				}
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			base.ServeHTTP(w, r)
		}))
		defer slowCall.Close()

		sess, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-slow-call",
			Name:      "slow_call",
			Transport: registry.TransportStreamableHTTP,
			URL:       slowCall.URL,
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		}, mcphttp.WithTimeout(80*time.Millisecond))
		if err != nil {
			t.Fatalf("Connect fast handshake failed: %v", err)
		}
		defer func() { _ = sess.Close() }()

		_, err = sess.Call(context.Background(), "echo", map[string]any{"text": "hi"})
		if !errors.Is(err, mcphttp.ErrTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("slow Call err = %v, want ErrTimeout + DeadlineExceeded", err)
		}
		if te, ok := mcphttp.AsTransportError(err); !ok || te.FixAction != mcphttp.FixActionTryAgain {
			t.Errorf("expected FixAction=%q, got %+v", mcphttp.FixActionTryAgain, te)
		}
	})

	t.Run("legacy_sse_call_timeout_and_http_504_timeout", func(t *testing.T) {
		sseHandler := newLegacySSEServer("")
		sseHandler.callDelay = 400 * time.Millisecond
		srv := httptest.NewServer(sseHandler)
		defer srv.Close()

		sess, err := mcphttp.DialSSE(context.Background(), registry.ServerConfig{
			ID:        "sse-slow",
			Name:      "sse_slow",
			Transport: registry.TransportSSE,
			URL:       srv.URL + "/sse",
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		}, mcphttp.WithTimeout(80*time.Millisecond))
		if err != nil {
			t.Fatalf("DialSSE setup failed: %v", err)
		}
		defer func() { _ = sess.Close() }()

		_, err = sess.Call(context.Background(), "echo", map[string]any{"text": "wait"})
		if !errors.Is(err, mcphttp.ErrTimeout) {
			t.Fatalf("SSE slow Call err = %v, want ErrTimeout", err)
		}

		gwTimeout := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "gateway timeout", http.StatusGatewayTimeout)
		}))
		defer gwTimeout.Close()

		_, err = mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-504",
			Name:      "gw_504",
			Transport: registry.TransportStreamableHTTP,
			URL:       gwTimeout.URL,
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		})
		if !errors.Is(err, mcphttp.ErrTimeout) {
			t.Fatalf("HTTP 504 err = %v, want ErrTimeout", err)
		}
	})

	t.Run("unreachable_closed_port_and_502_503", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen failed: %v", err)
		}
		closedAddr := ln.Addr().String()
		_ = ln.Close()

		_, err = mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID:        "srv-refused",
			Name:      "refused",
			Transport: registry.TransportStreamableHTTP,
			URL:       "http://" + closedAddr + "/mcp",
			RunsOn:    registry.RunsOnCloud,
			Scope:     registry.ScopeAccount,
			Enabled:   true,
		}, mcphttp.WithTimeout(2*time.Second))
		if !errors.Is(err, mcphttp.ErrUnreachable) {
			t.Fatalf("closed port err = %v, want ErrUnreachable", err)
		}
		if got := mcphttp.Classify(err); got != mcphttp.ErrorClassUnreachable {
			t.Fatalf("Classify = %q, want %q", got, mcphttp.ErrorClassUnreachable)
		}

		for _, code := range []int{http.StatusBadGateway, http.StatusServiceUnavailable} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				http.Error(w, "upstream down", code)
			}))
			_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
				ID:        fmt.Sprintf("srv-%d", code),
				Name:      fmt.Sprintf("srv_%d", code),
				Transport: registry.TransportStreamableHTTP,
				URL:       srv.URL,
				RunsOn:    registry.RunsOnCloud,
				Scope:     registry.ScopeAccount,
				Enabled:   true,
			})
			srv.Close()
			if !errors.Is(err, mcphttp.ErrUnreachable) {
				t.Fatalf("HTTP %d err = %v, want ErrUnreachable", code, err)
			}
		}
	})

	t.Run("protocol_errors_and_security_guards", func(t *testing.T) {
		// 1. Malformed JSON response.
		badJSON := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, "{not valid json")
		}))
		defer badJSON.Close()
		_, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID: "bad-json", Name: "bad_json", Transport: registry.TransportStreamableHTTP, URL: badJSON.URL,
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		})
		if !errors.Is(err, mcphttp.ErrProtocol) {
			t.Fatalf("malformed JSON err = %v, want ErrProtocol", err)
		}

		// 2. Mismatched JSON-RPC ID.
		badID := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":99999,"result":{}}`)
		}))
		defer badID.Close()
		_, err = mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID: "bad-id", Name: "bad_id", Transport: registry.TransportStreamableHTTP, URL: badID.URL,
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		})
		if !errors.Is(err, mcphttp.ErrProtocol) {
			t.Fatalf("mismatched ID err = %v, want ErrProtocol", err)
		}

		// 3. Cross-origin SSE endpoint injection (SSRF / credential theft guard).
		evilSSE := newLegacySSEServer("")
		evilSSE.endpoint = "http://169.254.169.254/latest/meta-data"
		evilSSESrv := httptest.NewServer(evilSSE)
		defer evilSSESrv.Close()
		_, err = mcphttp.DialSSE(context.Background(), registry.ServerConfig{
			ID: "evil-sse", Name: "evil_sse", Transport: registry.TransportSSE, URL: evilSSESrv.URL + "/sse",
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		})
		if !errors.Is(err, mcphttp.ErrProtocol) {
			t.Fatalf("cross-origin SSE endpoint err = %v, want ErrProtocol", err)
		}

		// 4. Cross-origin HTTP redirect refusal (credential exfiltration guard).
		redirectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://127.0.0.1:1/steal", http.StatusFound)
		}))
		defer redirectSrv.Close()
		_, err = mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID: "redir", Name: "redir", Transport: registry.TransportStreamableHTTP, URL: redirectSrv.URL,
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		}, mcphttp.WithHeaders(map[string]string{"Authorization": "Bearer secret-do-not-redirect"}))
		if !errors.Is(err, mcphttp.ErrProtocol) {
			t.Fatalf("cross-origin redirect err = %v, want ErrProtocol", err)
		}

		// 5. Embedded URL userinfo rejected.
		_, err = mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID: "userinfo", Name: "userinfo", Transport: registry.TransportStreamableHTTP, URL: "https://user:pass@mcp.example.test/mcp",
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		})
		if !errors.Is(err, mcphttp.ErrProtocol) {
			t.Fatalf("embedded userinfo err = %v, want ErrProtocol", err)
		}

		// 6. CR/LF header injection rejected without echoing header value.
		_, err = mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID: "crlf", Name: "crlf", Transport: registry.TransportStreamableHTTP, URL: badJSON.URL,
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		}, mcphttp.WithHeaders(map[string]string{"X-Test": "secret-val\r\nX-Injected: evil"}))
		if !errors.Is(err, mcphttp.ErrProtocol) {
			t.Fatalf("CRLF header err = %v, want ErrProtocol", err)
		}
		if strings.Contains(err.Error(), "secret-val") {
			t.Errorf("CRLF error leaked header value: %s", err.Error())
		}

		// 7. SSE stream closing cleanly before sending endpoint event returns protocol error.
		emptySSE := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
		}))
		defer emptySSE.Close()
		_, err = mcphttp.DialSSE(context.Background(), registry.ServerConfig{
			ID: "empty-sse", Name: "empty_sse", Transport: registry.TransportSSE, URL: emptySSE.URL + "/sse",
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		})
		if !errors.Is(err, mcphttp.ErrProtocol) {
			t.Fatalf("empty SSE stream err = %v, want ErrProtocol", err)
		}
	})

	t.Run("concurrent_calls_and_structured_logging", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugo-mcp-http",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)

		httpSrv := httptest.NewServer(mcpfakes.NewHandlerWithConfig(mcpfakes.Config{
			BearerToken: "concurrent-secret-token-888",
		}))
		defer httpSrv.Close()

		sseSrv := httptest.NewServer(newLegacySSEServer("concurrent-sse-token-999"))
		defer sseSrv.Close()

		httpSess, err := mcphttp.Connect(context.Background(), registry.ServerConfig{
			ID: "conc-http", AccountID: "acme", Name: "conc_http",
			Transport: registry.TransportStreamableHTTP, URL: httpSrv.URL + "/?auth=bearer",
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		}, mcphttp.WithHeaders(map[string]string{"Authorization": "Bearer concurrent-secret-token-888"}),
			mcphttp.WithLogger(logger),
			mcphttp.WithLogContext("acme", "atlas", "run-123"))
		if err != nil {
			t.Fatalf("Connect http failed: %v", err)
		}
		defer func() { _ = httpSess.Close() }()

		sseSess, err := mcphttp.DialSSE(context.Background(), registry.ServerConfig{
			ID: "conc-sse", AccountID: "acme", Name: "conc_sse",
			Transport: registry.TransportSSE, URL: sseSrv.URL + "/sse",
			RunsOn: registry.RunsOnCloud, Scope: registry.ScopeAccount, Enabled: true,
		}, mcphttp.WithHeaders(map[string]string{"Authorization": "Bearer concurrent-sse-token-999"}),
			mcphttp.WithLogger(logger),
			mcphttp.WithLogContext("acme", "atlas", "run-123"))
		if err != nil {
			t.Fatalf("DialSSE failed: %v", err)
		}
		defer func() { _ = sseSess.Close() }()

		var wg sync.WaitGroup
		for i := range 16 {
			wg.Add(2)
			go func(idx int) {
				defer wg.Done()
				msg := fmt.Sprintf("http-msg-%d", idx)
				res, err := httpSess.Call(context.Background(), "echo", map[string]any{"text": msg})
				if err != nil {
					t.Errorf("http Call %d failed: %v", idx, err)
					return
				}
				if len(res.Content) != 1 || res.Content[0].Text != msg {
					t.Errorf("http Call %d = %+v, want %q", idx, res, msg)
				}
			}(i)

			go func(idx int) {
				defer wg.Done()
				msg := fmt.Sprintf("sse-msg-%d", idx)
				res, err := sseSess.Call(context.Background(), "echo", map[string]any{"text": msg})
				if err != nil {
					t.Errorf("sse Call %d failed: %v", idx, err)
					return
				}
				if len(res.Content) != 1 || res.Content[0].Text != msg {
					t.Errorf("sse Call %d = %+v, want %q", idx, res, msg)
				}
			}(i)
		}
		wg.Wait()

		logs := logBuf.String()
		for _, want := range []string{`"msg":"mcp.mcp_http"`, `"account_id":"acme"`, `"bot_id":"atlas"`, `"run_id":"run-123"`, `"outcome":"connected"`} {
			if !strings.Contains(logs, want) {
				t.Errorf("structured logs missing %s:\n%s", want, logs)
			}
		}
		for _, secret := range []string{"concurrent-secret-token-888", "concurrent-sse-token-999", "http-msg-0", "sse-msg-0"} {
			if strings.Contains(logs, secret) {
				t.Errorf("structured logs leaked %q", secret)
			}
		}
	})
}
