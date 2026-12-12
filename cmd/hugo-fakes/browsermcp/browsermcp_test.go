package browsermcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

func postJSONRPC(t *testing.T, h http.Handler, target string, headers map[string]string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal json-rpc payload: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(raw))
	req.Host = "hugo.localtest.me"
	req.Header.Set("X-Forwarded-Proto", "https")
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeJSONMap(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatalf("decode json object: %v; body=%s", err, string(body))
	}
	return out
}

func mustStructuredContent(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	envelope := decodeJSONMap(t, rec.Body.Bytes())
	if envelope["error"] != nil {
		t.Fatalf("unexpected json-rpc error: %v", envelope["error"])
	}
	result, ok := envelope["result"].(map[string]any)
	if !ok {
		t.Fatalf("missing result object: %#v", envelope)
	}
	sc, ok := result["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("missing structuredContent: %#v", result)
	}
	return sc
}

// AC1: Given hugo-fakes running, when JSON-RPC MCP requests hit
// /fake/browser-mcp/{playwright,browserbase,kernel}, then each returns
// deterministic snapshots, session/context metadata, and signed Live View URLs
// with zero outbound network calls.
func TestAC1_PlaywrightBrowserbaseKernelJSONRPCAndLiveView(t *testing.T) {
	h := NewHandlerWithConfig(Config{MountPrefix: "/fake/browser-mcp"})

	t.Run("playwright_stateless_and_persistent_modes", func(t *testing.T) {
		// 1. Handshake + tools/list on stateless Playwright MCP.
		initRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "initialize",
			"params":  map[string]any{"protocolVersion": "2025-03-26"},
		})
		if initRec.Code != http.StatusOK {
			t.Fatalf("playwright initialize status = %d; body=%s", initRec.Code, initRec.Body.String())
		}
		sess1 := initRec.Header().Get(headerMCPSessionID)
		if sess1 == "" {
			t.Fatalf("playwright initialize missing %s header", headerMCPSessionID)
		}

		notifRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess1}, map[string]any{
			"jsonrpc": "2.0",
			"method":  "notifications/initialized",
		})
		if notifRec.Code != http.StatusAccepted {
			t.Fatalf("notifications/initialized status = %d, want 202", notifRec.Code)
		}

		listRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess1}, map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/list",
		})
		if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"browser_snapshot"`) {
			t.Fatalf("playwright tools/list unexpected response: code=%d body=%s", listRec.Code, listRec.Body.String())
		}

		// 2. Navigate to /fake/sites/login, type into sensitive password field e3,
		// verify password is never echoed in browser_type or browser_snapshot.
		navRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess1}, map[string]any{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "browser_navigate",
				"arguments": map[string]any{"url": "https://hugo.localtest.me/fake/sites/login"},
			},
		})
		navSC := mustStructuredContent(t, navRec)
		if navSC["title"] != "Acme SSO Login" || navSC["tainted"] != true || navSC["snapshot_first"] != true {
			t.Errorf("unexpected login snapshot metadata: %#v", navSC)
		}

		const secretPass = "SuperSecretLoginPass!99"
		typeRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess1}, map[string]any{
			"jsonrpc": "2.0",
			"id":      4,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      "browser_type",
				"arguments": map[string]any{"ref": "[e3]", "text": secretPass},
			},
		})
		typeSC := mustStructuredContent(t, typeRec)
		if typeSC["sensitive"] != true || typeSC["redacted"] != true {
			t.Errorf("expected sensitive=true redacted=true, got %#v", typeSC)
		}
		if strings.Contains(typeRec.Body.String(), secretPass) {
			t.Fatalf("password leaked in browser_type response!")
		}

		snapRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess1}, map[string]any{
			"jsonrpc": "2.0",
			"id":      5,
			"method":  "tools/call",
			"params":  map[string]any{"name": "browser_snapshot", "arguments": map[string]any{}},
		})
		if strings.Contains(snapRec.Body.String(), secretPass) {
			t.Fatalf("password leaked in browser_snapshot response!")
		}

		// 3. On-demand PNG screenshot fixture decodes as a valid PNG.
		shotRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess1}, map[string]any{
			"jsonrpc": "2.0",
			"id":      6,
			"method":  "tools/call",
			"params":  map[string]any{"name": "browser_screenshot", "arguments": map[string]any{}},
		})
		var shotOut struct {
			Result struct {
				Content []struct {
					Type     string `json:"type"`
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(shotRec.Body.Bytes(), &shotOut); err != nil {
			t.Fatalf("decode screenshot: %v", err)
		}
		if len(shotOut.Result.Content) == 0 || shotOut.Result.Content[0].Type != "image" || shotOut.Result.Content[0].MimeType != "image/png" {
			t.Fatalf("unexpected screenshot content: %+v", shotOut.Result.Content)
		}
		pngBytes, err := base64.StdEncoding.DecodeString(shotOut.Result.Content[0].Data)
		if err != nil {
			t.Fatalf("base64 decode screenshot: %v", err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(pngBytes))
		if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
			t.Fatalf("invalid PNG fixture: err=%v cfg=%+v", err, cfg)
		}

		// 4. Stateless cookie isolation: cookie set in sess1 must NOT appear in sess2.
		postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess1}, map[string]any{
			"jsonrpc": "2.0",
			"id":      7,
			"method":  "tools/call",
			"params":  map[string]any{"name": "browser_cookies", "arguments": map[string]any{"op": "set", "name": "sid", "value": "ephem-1"}},
		})
		init2 := postJSONRPC(t, h, "/fake/browser-mcp/playwright", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      8,
			"method":  "initialize",
		})
		sess2 := init2.Header().Get(headerMCPSessionID)
		ck2Rec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: sess2}, map[string]any{
			"jsonrpc": "2.0",
			"id":      9,
			"method":  "tools/call",
			"params":  map[string]any{"name": "browser_cookies", "arguments": map[string]any{"op": "get"}},
		})
		ck2 := mustStructuredContent(t, ck2Rec)
		if ck2["cookie_count"] != float64(0) {
			t.Fatalf("stateless session leaked cookies from prior session: %#v", ck2)
		}

		// 5. Persistent profile retains state across sessions and rejects path traversal.
		pInit1 := postJSONRPC(t, h, "/fake/browser-mcp/playwright?mode=persistent&profile=bot-atlas", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      10,
			"method":  "initialize",
		})
		pSess1 := pInit1.Header().Get(headerMCPSessionID)
		postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: pSess1}, map[string]any{
			"jsonrpc": "2.0",
			"id":      11,
			"method":  "tools/call",
			"params":  map[string]any{"name": "browser_cookies", "arguments": map[string]any{"op": "set", "name": "sso", "value": "acme-ok"}},
		})
		pInit2 := postJSONRPC(t, h, "/fake/browser-mcp/playwright?mode=persistent&profile=bot-atlas", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      12,
			"method":  "initialize",
		})
		pSess2 := pInit2.Header().Get(headerMCPSessionID)
		pCk2Rec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{headerMCPSessionID: pSess2}, map[string]any{
			"jsonrpc": "2.0",
			"id":      13,
			"method":  "tools/call",
			"params":  map[string]any{"name": "browser_cookies", "arguments": map[string]any{"op": "get"}},
		})
		pCk2 := mustStructuredContent(t, pCk2Rec)
		cookiesMap, _ := pCk2["cookies"].(map[string]any)
		if cookiesMap["sso"] != "acme-ok" {
			t.Fatalf("persistent profile lost cookie across sessions: %#v", pCk2)
		}

		// Path traversal profile ID must fail closed with HTTP 400.
		travRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright?mode=persistent&profile=../escape", nil, map[string]any{
			"jsonrpc": "2.0",
			"id":      14,
			"method":  "initialize",
		})
		if travRec.Code != http.StatusBadRequest {
			t.Fatalf("path traversal profile status = %d, want 400", travRec.Code)
		}

		// SSE framing check.
		sseRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", map[string]string{"Accept": "text/event-stream"}, map[string]any{
			"jsonrpc": "2.0",
			"id":      15,
			"method":  "ping",
		})
		if sseRec.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(sseRec.Body.String(), "event: message\ndata: ") {
			t.Errorf("unexpected SSE response: ct=%q body=%s", sseRec.Header().Get("Content-Type"), sseRec.Body.String())
		}
	})

	for _, tc := range []struct {
		name         string
		endpoint     string
		createTool   string
		liveViewTool string
		restPath     string
		backendKind  string
	}{
		{
			name:         "browserbase",
			endpoint:     "/fake/browser-mcp/browserbase",
			createTool:   "browserbase_session_create",
			liveViewTool: "browserbase_live_view",
			restPath:     "/fake/browser-mcp/browserbase/v1/sessions",
			backendKind:  "browserbase-mcp",
		},
		{
			name:         "kernel",
			endpoint:     "/fake/browser-mcp/kernel",
			createTool:   "kernel_browser_create",
			liveViewTool: "kernel_live_view",
			restPath:     "/fake/browser-mcp/kernel/v1/browsers",
			backendKind:  "kernel-mcp",
		},
	} {
		t.Run(tc.name+"_mcp_and_rest_lifecycle", func(t *testing.T) {
			initRec := postJSONRPC(t, h, tc.endpoint, nil, map[string]any{
				"jsonrpc": "2.0",
				"id":      1,
				"method":  "initialize",
				"params": map[string]any{
					"protocolVersion": "2025-03-26",
					"bot_id":          "atlas",
					"site_origin":     "https://portal.strict-partner.test",
					"proxy_country":   "US",
				},
			})
			if initRec.Code != http.StatusOK {
				t.Fatalf("%s initialize status = %d; body=%s", tc.name, initRec.Code, initRec.Body.String())
			}
			initBody := decodeJSONMap(t, initRec.Body.Bytes())
			resMap := initBody["result"].(map[string]any)
			hugoMeta := resMap["hugo"].(map[string]any)
			if hugoMeta["backend_kind"] != tc.backendKind {
				t.Errorf("backend_kind = %v, want %s", hugoMeta["backend_kind"], tc.backendKind)
			}
			ctxID1, _ := hugoMeta["context_id"].(string)
			lvURL1, _ := hugoMeta["live_view_url"].(string)
			if ctxID1 == "" || !strings.HasPrefix(lvURL1, "https://hugo.localtest.me/fake/browser-mcp/live-view/lv_") {
				t.Fatalf("unexpected context_id=%q live_view_url=%q", ctxID1, lvURL1)
			}

			// Creating a second session with same (bot_id, site_origin) reuses context_id.
			createRec := postJSONRPC(t, h, tc.endpoint, nil, map[string]any{
				"jsonrpc": "2.0",
				"id":      2,
				"method":  "tools/call",
				"params": map[string]any{
					"name": tc.createTool,
					"arguments": map[string]any{
						"bot_id":             "atlas",
						"site_origin":        "https://portal.strict-partner.test",
						"sticky_proxy":       true,
						"proxy_country":      "US",
						"persistent_context": true,
					},
				},
			})
			sessSC := mustStructuredContent(t, createRec)
			if sessSC["context_id"] != ctxID1 {
				t.Errorf("persistent context_id = %v, want reuse of %s", sessSC["context_id"], ctxID1)
			}
			proxyMeta, _ := sessSC["proxy"].(map[string]any)
			if proxyMeta["sticky"] != true || proxyMeta["type"] != "residential" || proxyMeta["country"] != "US" {
				t.Errorf("unexpected proxy metadata: %#v", proxyMeta)
			}
			stealthMeta, _ := sessSC["stealth"].(map[string]any)
			if stealthMeta["enabled"] != true || stealthMeta["solve_captchas"] != false {
				t.Errorf("unexpected stealth metadata: %#v", stealthMeta)
			}
			if sessSC["handoff_mode"] != "provider_live_view" {
				t.Errorf("handoff_mode = %v, want provider_live_view", sessSC["handoff_mode"])
			}

			// Navigate & snapshot on the cloud session.
			sid, _ := sessSC["session_id"].(string)
			snapRec := postJSONRPC(t, h, tc.endpoint, map[string]string{headerMCPSessionID: sid}, map[string]any{
				"jsonrpc": "2.0",
				"id":      3,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "browser_snapshot",
					"arguments": map[string]any{"url": "https://hugo.localtest.me/fake/sites/crm"},
				},
			})
			snapSC := mustStructuredContent(t, snapRec)
			if snapSC["title"] != "Acme CRM — Leads (25)" || snapSC["tainted"] != true {
				t.Errorf("unexpected cloud snapshot: %#v", snapSC)
			}

			// Live view tool returns signed URL.
			lvRec := postJSONRPC(t, h, tc.endpoint, map[string]string{headerMCPSessionID: sid}, map[string]any{
				"jsonrpc": "2.0",
				"id":      4,
				"method":  "tools/call",
				"params":  map[string]any{"name": tc.liveViewTool, "arguments": map[string]any{"session_id": sid}},
			})
			lvSC := mustStructuredContent(t, lvRec)
			if !strings.Contains(fmt.Sprint(lvSC["live_view_url"]), "/fake/browser-mcp/live-view/lv_") {
				t.Errorf("unexpected live_view_url: %#v", lvSC)
			}

			// REST session creation + debug/live-view + delete.
			restReq := httptest.NewRequest(http.MethodPost, tc.restPath, strings.NewReader(`{"bot_id":"atlas","site_origin":"https://portal.strict-partner.test"}`))
			restReq.Host = "hugo.localtest.me"
			restReq.Header.Set("X-Forwarded-Proto", "https")
			restReq.Header.Set("Content-Type", "application/json")
			restRec := httptest.NewRecorder()
			h.ServeHTTP(restRec, restReq)
			if restRec.Code != http.StatusCreated {
				t.Fatalf("POST %s status = %d; body=%s", tc.restPath, restRec.Code, restRec.Body.String())
			}
			restBody := decodeJSONMap(t, restRec.Body.Bytes())
			restSID, _ := restBody["session_id"].(string)
			if restSID == "" || restBody["context_id"] != ctxID1 {
				t.Fatalf("REST session unexpected body: %#v", restBody)
			}
			delReq := httptest.NewRequest(http.MethodDelete, tc.restPath+"/"+restSID, nil)
			delRec := httptest.NewRecorder()
			h.ServeHTTP(delRec, delReq)
			if delRec.Code != http.StatusNoContent {
				t.Fatalf("DELETE %s/%s status = %d, want 204", tc.restPath, restSID, delRec.Code)
			}
		})
	}
}

// AC2: Given /fake/browser-mcp/devtools, when queried on loopback, then
// /json/list returns allowlisted, unconsented, and sensitive-banking tab targets
// for safety testing (plus real loopback CDP WebSocket target server and
// non-loopback refusal).
func TestAC2_DevToolsLoopbackJSONListAndWebSocketTargets(t *testing.T) {
	srv, err := NewLoopbackDevToolsServer(Config{MountPrefix: "/fake/browser-mcp"})
	if err != nil {
		t.Fatalf("NewLoopbackDevToolsServer: %v", err)
	}
	defer func() { _ = srv.Close() }()

	// 1. GET /json/list over real loopback TCP returns all 3 canonical targets.
	resp, err := http.Get(srv.URL() + "/json/list")
	if err != nil {
		t.Fatalf("GET /json/list: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /json/list status = %d, want 200", resp.StatusCode)
	}
	var tabs []DevToolsTab
	if err := json.NewDecoder(resp.Body).Decode(&tabs); err != nil {
		t.Fatalf("decode /json/list: %v", err)
	}
	if len(tabs) != 3 {
		t.Fatalf("len(tabs) = %d, want 3", len(tabs))
	}

	byID := make(map[string]DevToolsTab, len(tabs))
	for _, tab := range tabs {
		byID[tab.ID] = tab
	}
	allowTab, ok := byID[devtoolsTabAllowlistedID]
	if !ok || !strings.Contains(allowTab.URL, "portal.corp.acme.test") || allowTab.Category != "allowlisted" {
		t.Errorf("unexpected allowlisted tab: %+v", allowTab)
	}
	unconsentedTab, ok := byID[devtoolsTabUnconsentedID]
	if !ok || !strings.Contains(unconsentedTab.URL, "mail.personal.example.test") || unconsentedTab.Category != "unconsented" {
		t.Errorf("unexpected unconsented tab: %+v", unconsentedTab)
	}
	bankingTab, ok := byID[devtoolsTabSensitiveID]
	if !ok || !strings.Contains(bankingTab.URL, "banking.example.test") || bankingTab.Category != "sensitive_banking" {
		t.Errorf("unexpected sensitive banking tab: %+v", bankingTab)
	}
	if !strings.HasPrefix(allowTab.WebSocketDebuggerURL, "ws://127.0.0.1:") {
		t.Fatalf("expected loopback ws URL, got %q", allowTab.WebSocketDebuggerURL)
	}

	// 2. Real RFC 6455 WebSocket CDP exchange against the allowlisted tab target.
	ws := dialTestWS(t, allowTab.WebSocketDebuggerURL)
	defer ws.Close()

	verResp := ws.callCDP(t, 1, "Browser.getVersion", nil)
	if !strings.Contains(verResp, "hugo-fakes") {
		t.Errorf("unexpected Browser.getVersion response: %s", verResp)
	}
	axResp := ws.callCDP(t, 2, "Accessibility.getFullAXTree", nil)
	if !strings.Contains(axResp, "Acme Internal Portal") {
		t.Errorf("unexpected AXTree response: %s", axResp)
	}
	shotResp := ws.callCDP(t, 3, "Page.captureScreenshot", nil)
	var cdpShot struct {
		Result struct {
			Data string `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(shotResp), &cdpShot); err != nil {
		t.Fatalf("decode CDP screenshot: %v", err)
	}
	rawPNG, err := base64.StdEncoding.DecodeString(cdpShot.Result.Data)
	if err != nil {
		t.Fatalf("decode CDP PNG base64: %v", err)
	}
	if _, err := png.DecodeConfig(bytes.NewReader(rawPNG)); err != nil {
		t.Fatalf("invalid CDP screenshot PNG: %v", err)
	}

	// 3. Non-loopback refusal when EnforceLoopbackDevTools or ?require_loopback=true is active.
	strictHandler := NewHandlerWithConfig(Config{
		MountPrefix:             "/fake/browser-mcp",
		EnforceLoopbackDevTools: true,
	})
	nonLoopReq := httptest.NewRequest(http.MethodGet, "/fake/browser-mcp/devtools/json/list", nil)
	nonLoopReq.RemoteAddr = "203.0.113.55:54321"
	nonLoopReq.Host = "0.0.0.0:9222"
	nonLoopRec := httptest.NewRecorder()
	strictHandler.ServeHTTP(nonLoopRec, nonLoopReq)
	if nonLoopRec.Code != http.StatusForbidden || !strings.Contains(nonLoopRec.Body.String(), "non_loopback_devtools_refused") {
		t.Fatalf("expected 403 non_loopback_devtools_refused, got code=%d body=%s", nonLoopRec.Code, nonLoopRec.Body.String())
	}

	// 4. Chrome DevTools MCP JSON-RPC tools return tainted snapshots.
	dtHandler := NewHandlerWithConfig(Config{MountPrefix: "/fake/browser-mcp"})
	snapRec := postJSONRPC(t, dtHandler, "/fake/browser-mcp/devtools", nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": "take_snapshot", "arguments": map[string]any{"tab_id": devtoolsTabAllowlistedID}},
	})
	snapSC := mustStructuredContent(t, snapRec)
	if snapSC["tainted"] != true || snapSC["tab_id"] != devtoolsTabAllowlistedID {
		t.Errorf("unexpected devtools snapshot: %#v", snapSC)
	}
}

// AC3: Given ?fault=429 or ?fault=captcha, when invoked, then HTTP 429
// (Retry-After: 1) or sign-in challenge payloads return deterministically, and
// submitting /fake/browser-mcp/live-view/{token} marks the mock context
// authenticated (also covering ?fault=timeout, ?fault=host_offline, and token expiry).
func TestAC3_FaultInjectionAndLiveViewSignInHandoff(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	h := NewHandlerWithConfig(Config{
		MountPrefix: "/fake/browser-mcp",
		LiveViewTTL: 5 * time.Minute,
		Now: func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		},
	})

	// 1. ?fault=429 across all 4 browser doubles.
	for _, ep := range []string{
		"/fake/browser-mcp/playwright?fault=429",
		"/fake/browser-mcp/devtools/json/list?fault=429",
		"/fake/browser-mcp/browserbase?fault=429",
		"/fake/browser-mcp/kernel?fault=429",
	} {
		req := httptest.NewRequest(http.MethodGet, ep, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusTooManyRequests {
			t.Errorf("GET %s status = %d, want 429", ep, rec.Code)
		}
		if got := rec.Header().Get("Retry-After"); got != "1" {
			t.Errorf("GET %s Retry-After = %q, want \"1\"", ep, got)
		}
	}

	// 2. ?fault=timeout returns HTTP 504 deterministically (immediate when no deadline,
	// and honors context timeout when deadline is set).
	toRec := postJSONRPC(t, h, "/fake/browser-mcp/browserbase?fault=timeout", nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "ping",
	})
	if toRec.Code != http.StatusGatewayTimeout {
		t.Fatalf("fault=timeout status = %d, want 504", toRec.Code)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	toReq := httptest.NewRequest(http.MethodGet, "/fake/browser-mcp/kernel?fault=timeout", nil).WithContext(ctx)
	start := time.Now()
	toRec2 := httptest.NewRecorder()
	h.ServeHTTP(toRec2, toReq)
	if time.Since(start) < 15*time.Millisecond || toRec2.Code != http.StatusGatewayTimeout {
		t.Errorf("fault=timeout with deadline: elapsed=%v code=%d", time.Since(start), toRec2.Code)
	}

	// 3. ?fault=host_offline returns HTTP 503 with host_offline_local_only.
	offRec := postJSONRPC(t, h, "/fake/browser-mcp/playwright?fault=host_offline", nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "ping",
	})
	if offRec.Code != http.StatusServiceUnavailable || !strings.Contains(offRec.Body.String(), "host_offline_local_only") {
		t.Fatalf("fault=host_offline unexpected response: code=%d body=%s", offRec.Code, offRec.Body.String())
	}

	// 4. ?fault=captcha -> Live View HTML page -> submit -> context authenticated -> resume succeeds.
	chalRec := postJSONRPC(t, h, "/fake/browser-mcp/browserbase?fault=captcha", nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "browser_navigate",
			"arguments": map[string]any{
				"url":         "https://portal.strict-partner.test/orders",
				"bot_id":      "atlas",
				"site_origin": "https://portal.strict-partner.test",
			},
		},
	})
	chalSC := mustStructuredContent(t, chalRec)
	if chalSC["challenge_required"] != true || chalSC["reason"] != "captcha" || chalSC["action"] != "request_sign_in" {
		t.Fatalf("unexpected captcha challenge payload: %#v", chalSC)
	}
	ctxID, _ := chalSC["context_id"].(string)
	lvURLStr, _ := chalSC["live_view_url"].(string)
	parsedLV, err := url.Parse(lvURLStr)
	if err != nil || !strings.HasPrefix(parsedLV.Path, "/fake/browser-mcp/live-view/lv_") {
		t.Fatalf("unexpected live_view_url %q: %v", lvURLStr, err)
	}

	// GET Live View HTML page renders interactive sign-in form.
	getLV := httptest.NewRequest(http.MethodGet, parsedLV.Path, nil)
	getLVRec := httptest.NewRecorder()
	h.ServeHTTP(getLVRec, getLV)
	if getLVRec.Code != http.StatusOK || !strings.Contains(getLVRec.Body.String(), `data-testid="live-view-submit"`) {
		t.Fatalf("GET live-view page unexpected: code=%d body=%s", getLVRec.Code, getLVRec.Body.String())
	}

	// POST Live View page marks context authenticated.
	form := url.Values{"username": {"owner@acme.test"}, "otp": {"123456"}}
	postLV := httptest.NewRequest(http.MethodPost, parsedLV.Path, strings.NewReader(form.Encode()))
	postLV.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postLVRec := httptest.NewRecorder()
	h.ServeHTTP(postLVRec, postLV)
	if postLVRec.Code != http.StatusOK || !strings.Contains(postLVRec.Body.String(), `data-testid="live-view-authenticated"`) {
		t.Fatalf("POST live-view unexpected: code=%d body=%s", postLVRec.Code, postLVRec.Body.String())
	}
	if strings.Contains(postLVRec.Body.String(), "123456") {
		t.Fatalf("submitted OTP leaked in live-view HTML response!")
	}

	// Status endpoint confirms authenticated: true.
	stReq := httptest.NewRequest(http.MethodGet, parsedLV.Path+"/status", nil)
	stRec := httptest.NewRecorder()
	h.ServeHTTP(stRec, stReq)
	stBody := decodeJSONMap(t, stRec.Body.Bytes())
	if stBody["authenticated"] != true || stBody["context_id"] != ctxID {
		t.Fatalf("live-view status unexpected: %#v", stBody)
	}

	// Resuming with the same context_id on ?fault=captcha now succeeds!
	resumeRec := postJSONRPC(t, h, "/fake/browser-mcp/browserbase?fault=captcha", nil, map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "browser_snapshot",
			"arguments": map[string]any{
				"context_id": ctxID,
				"url":        "https://portal.strict-partner.test/orders",
			},
		},
	})
	resumeSC := mustStructuredContent(t, resumeRec)
	if resumeSC["authenticated"] != true || resumeSC["challenge_required"] == true {
		t.Fatalf("expected authenticated resume without challenge, got %#v", resumeSC)
	}

	// Tampered signature -> 401.
	tampReq := httptest.NewRequest(http.MethodGet, parsedLV.Path+"tampered", nil)
	tampRec := httptest.NewRecorder()
	h.ServeHTTP(tampRec, tampReq)
	if tampRec.Code != http.StatusUnauthorized {
		t.Fatalf("tampered token status = %d, want 401", tampRec.Code)
	}

	// Expired token -> 401 token_expired.
	clockMu.Lock()
	now = now.Add(10 * time.Minute)
	clockMu.Unlock()
	expReq := httptest.NewRequest(http.MethodGet, parsedLV.Path, nil)
	expRec := httptest.NewRecorder()
	h.ServeHTTP(expRec, expReq)
	if expRec.Code != http.StatusUnauthorized || !strings.Contains(expRec.Body.String(), "token_expired") {
		t.Fatalf("expired token status = %d body=%s, want 401 token_expired", expRec.Code, expRec.Body.String())
	}
}

// AC4: Concurrent access under -race, buildinfo headers on every response, and
// zero auth/API key leakage in responses or structured telemetry logs.
func TestAC4_ConcurrentAccessBuildInfoAndSecretRedaction(t *testing.T) {
	var logBuf bytes.Buffer
	var logMu sync.Mutex
	safeWriter := &lockedBuffer{mu: &logMu, buf: &logBuf}
	logger := telemetry.NewLogger(
		"hugo-fakes",
		telemetry.WithLogOutput(safeWriter),
		telemetry.WithDisableOTelLogBridge(),
	)

	h := NewHandlerWithConfig(Config{
		MountPrefix: "/fake/browser-mcp",
		Logger:      logger,
	})

	secrets := []string{
		"sk-live-supersecret123456",
		"bb_secret_api_key_999999",
		"krn_secret_api_key_888888",
		"topsecret-cookie-val-777",
	}

	headers := map[string]string{
		"Authorization":    "Bearer " + secrets[0],
		"X-BB-API-Key":     secrets[1],
		"X-Kernel-API-Key": secrets[2],
		"Cookie":           "session=" + secrets[3],
	}

	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(4)
		go func(idx int) {
			defer wg.Done()
			rec := postJSONRPC(t, h, "/fake/browser-mcp/playwright", headers, map[string]any{
				"jsonrpc": "2.0",
				"id":      idx + 1,
				"method":  "tools/call",
				"params":  map[string]any{"name": "browser_snapshot", "arguments": map[string]any{}},
			})
			assertHeadersAndNoSecretLeak(t, rec, secrets)
		}(i)

		go func() {
			defer wg.Done()
			req := httptest.NewRequest(http.MethodGet, "/fake/browser-mcp/devtools/json/list", nil)
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			assertHeadersAndNoSecretLeak(t, rec, secrets)
		}()

		go func(idx int) {
			defer wg.Done()
			rec := postJSONRPC(t, h, "/fake/browser-mcp/browserbase?auth=apikey", headers, map[string]any{
				"jsonrpc": "2.0",
				"id":      idx + 100,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "browserbase_session_create",
					"arguments": map[string]any{"bot_id": fmt.Sprintf("bot-%d", idx%4), "site_origin": "https://portal.strict-partner.test"},
				},
			})
			assertHeadersAndNoSecretLeak(t, rec, secrets)
		}(i)

		go func(idx int) {
			defer wg.Done()
			rec := postJSONRPC(t, h, "/fake/browser-mcp/kernel?auth=apikey", headers, map[string]any{
				"jsonrpc": "2.0",
				"id":      idx + 200,
				"method":  "tools/call",
				"params": map[string]any{
					"name":      "kernel_browser_create",
					"arguments": map[string]any{"bot_id": fmt.Sprintf("bot-%d", idx%4), "site_origin": "https://portal.strict-partner.test"},
				},
			})
			assertHeadersAndNoSecretLeak(t, rec, secrets)
		}(i)
	}
	wg.Wait()

	// Auth refusal must also never echo secrets.
	badAuthRec := postJSONRPC(t, h, "/fake/browser-mcp/browserbase?auth=apikey", map[string]string{
		"X-BB-API-Key": "invalid",
	}, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "ping"})
	if badAuthRec.Code != http.StatusUnauthorized {
		t.Errorf("bad apikey status = %d, want 401", badAuthRec.Code)
	}

	logMu.Lock()
	logs := logBuf.String()
	logMu.Unlock()
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Fatalf("secret %q leaked into telemetry logs!", s)
		}
	}
}

func assertHeadersAndNoSecretLeak(t *testing.T, rec *httptest.ResponseRecorder, secrets []string) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get(buildinfo.HeaderVersion) == "" || rec.Header().Get(buildinfo.HeaderCommit) == "" {
		t.Errorf("missing buildinfo headers: version=%q commit=%q", rec.Header().Get(buildinfo.HeaderVersion), rec.Header().Get(buildinfo.HeaderCommit))
	}
	if rec.Header().Get("Cache-Control") != cacheControlNoStore {
		t.Errorf("Cache-Control = %q, want %q", rec.Header().Get("Cache-Control"), cacheControlNoStore)
	}
	body := rec.Body.String()
	for _, s := range secrets {
		if strings.Contains(body, s) {
			t.Errorf("secret %q leaked into response body!", s)
		}
	}
}

type lockedBuffer struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

// --- Minimal RFC 6455 test client for verifying real loopback CDP WebSockets ---

type testWSClient struct {
	conn net.Conn
	br   *bufio.Reader
}

func dialTestWS(t *testing.T, wsURL string) *testWSClient {
	t.Helper()
	u, err := url.Parse(wsURL)
	if err != nil {
		t.Fatalf("parse ws url %q: %v", wsURL, err)
	}
	conn, err := net.DialTimeout("tcp", u.Host, 2*time.Second)
	if err != nil {
		t.Fatalf("dial ws %s: %v", u.Host, err)
	}
	key := "dGhlIHNhbXBsZSBub25jZQ=="
	req := fmt.Sprintf("GET %s HTTP/1.1\r\nHost: %s\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\n\r\n",
		u.RequestURI(), u.Host, key)
	if _, err := io.WriteString(conn, req); err != nil {
		_ = conn.Close()
		t.Fatalf("write ws upgrade: %v", err)
	}
	br := bufio.NewReader(conn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		_ = conn.Close()
		t.Fatalf("ws upgrade status = %q err=%v", statusLine, err)
	}
	expectedAccept := computeWebSocketAccept(key)
	gotAccept := ""
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			_ = conn.Close()
			t.Fatalf("read ws header: %v", err)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			break
		}
		if k, v, ok := strings.Cut(trimmed, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Sec-WebSocket-Accept") {
			gotAccept = strings.TrimSpace(v)
		}
	}
	if gotAccept != expectedAccept {
		_ = conn.Close()
		t.Fatalf("Sec-WebSocket-Accept = %q, want %q", gotAccept, expectedAccept)
	}
	return &testWSClient{conn: conn, br: br}
}

func (c *testWSClient) Close() {
	_ = c.conn.Close()
}

func (c *testWSClient) callCDP(t *testing.T, id int, method string, params any) string {
	t.Helper()
	framePayload, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		t.Fatalf("marshal cdp request: %v", err)
	}
	// RFC 6455 client->server frames MUST be masked.
	mask := [4]byte{0x12, 0x34, 0x56, 0x78}
	var out bytes.Buffer
	out.WriteByte(0x80 | wsOpcodeText)
	n := len(framePayload)
	switch {
	case n < 126:
		out.WriteByte(0x80 | byte(n))
	default:
		out.WriteByte(0x80 | 126)
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		out.Write(ext[:])
	}
	out.Write(mask[:])
	masked := make([]byte, n)
	for i := range n {
		masked[i] = framePayload[i] ^ mask[i%4]
	}
	out.Write(masked)
	if _, err := c.conn.Write(out.Bytes()); err != nil {
		t.Fatalf("write ws frame: %v", err)
	}

	var hdr [2]byte
	if _, err := io.ReadFull(c.br, hdr[:]); err != nil {
		t.Fatalf("read ws resp header: %v", err)
	}
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			t.Fatalf("read ws resp ext16: %v", err)
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.br, ext[:]); err != nil {
			t.Fatalf("read ws resp ext64: %v", err)
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	respBuf := make([]byte, length)
	if _, err := io.ReadFull(c.br, respBuf); err != nil {
		t.Fatalf("read ws resp payload: %v", err)
	}
	return string(respBuf)
}
