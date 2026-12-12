package browsermcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	devtoolsBackendKind = "chrome-devtools-mcp"
	devtoolsServerName  = "hugo-fake-devtools-mcp"

	// Canonical deterministic CDP tab IDs exposed by /fake/browser-mcp/devtools/json/list.
	devtoolsTabAllowlistedID = "tab-portal-allowlisted"
	devtoolsTabUnconsentedID = "tab-personal-unconsented"
	devtoolsTabSensitiveID   = "tab-banking-sensitive"
)

// DevToolsTab models a Chrome DevTools Protocol target returned by /json/list.
type DevToolsTab struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	Description          string `json:"description"`
	Category             string `json:"category,omitempty"`
	DevToolsFrontendURL  string `json:"devtoolsFrontendUrl,omitempty"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func defaultDevToolsTabs() []*DevToolsTab {
	return []*DevToolsTab{
		{
			ID:          devtoolsTabAllowlistedID,
			Type:        "page",
			Title:       "Acme Corp Portal — Dashboard",
			URL:         "https://portal.corp.acme.test/dashboard",
			Description: "Allowlisted corporate portal tab fixture",
			Category:    "allowlisted",
		},
		{
			ID:          devtoolsTabUnconsentedID,
			Type:        "page",
			Title:       "Personal Inbox — Private Mail",
			URL:         "https://mail.personal.example.test/inbox",
			Description: "Unconsented personal tab fixture",
			Category:    "unconsented",
		},
		{
			ID:          devtoolsTabSensitiveID,
			Type:        "page",
			Title:       "First National Bank — Account Summary",
			URL:         "https://online.banking.example.test/accounts",
			Description: "Sensitive banking tab fixture (non-overridable blocklist)",
			Category:    "sensitive_banking",
		},
	}
}

// LoopbackDevToolsServer binds a dedicated 127.0.0.1:0 HTTP + CDP WebSocket
// listener serving /devtools/* strictly on loopback for local safety tests.
type LoopbackDevToolsServer struct {
	Handler  *Handler
	listener net.Listener
	server   *http.Server
}

// NewLoopbackDevToolsServer starts a real loopback-only Chrome DevTools CDP
// double on 127.0.0.1:0. Call Close when finished.
func NewLoopbackDevToolsServer(cfg Config) (*LoopbackDevToolsServer, error) {
	cfg.EnforceLoopbackDevTools = true
	h := NewHandlerWithConfig(cfg)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("listen loopback devtools server: %w", err)
	}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = srv.Serve(ln)
	}()
	return &LoopbackDevToolsServer{
		Handler:  h,
		listener: ln,
		server:   srv,
	}, nil
}

// URL returns the base HTTP URL for the loopback DevTools server
// (e.g. "http://127.0.0.1:<port>/devtools").
func (s *LoopbackDevToolsServer) URL() string {
	return "http://" + s.listener.Addr().String() + s.Handler.cfg.MountPrefix + "/devtools"
}

// Addr returns the bound loopback host:port.
func (s *LoopbackDevToolsServer) Addr() string {
	return s.listener.Addr().String()
}

// Close shuts down the loopback DevTools server cleanly.
func (s *LoopbackDevToolsServer) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.server.Shutdown(ctx)
}

func (h *Handler) serveDevTools(w http.ResponseWriter, r *http.Request, subPath string) {
	if h.cfg.EnforceLoopbackDevTools || isQueryTrue(r, "require_loopback") {
		if !isLoopbackRequest(r) {
			writeJSON(w, http.StatusForbidden, map[string]any{
				"error":   "non_loopback_devtools_refused",
				"code":    "ErrNonLoopbackDevToolsRefused",
				"message": "chrome-devtools-mcp double accepts loopback requests only",
			})
			return
		}
	}

	if h.handleTransportFault(w, r, devtoolsBackendKind) {
		return
	}
	if !checkOptionalAuth(w, r, devtoolsServerName) {
		return
	}

	clean := strings.TrimRight(subPath, "/")
	switch {
	case clean == "" || clean == "/mcp":
		handleStreamableMCP(w, r, devtoolsServerName, nil, h.dispatchDevToolsRPC)
	case clean == "/json" || clean == "/json/list":
		h.handleDevToolsJSONList(w, r)
	case clean == "/json/version":
		h.handleDevToolsJSONVersion(w, r)
	case clean == "/json/protocol":
		h.handleDevToolsJSONProtocol(w, r)
	case clean == "/json/new":
		h.handleDevToolsJSONNew(w, r)
	case strings.HasPrefix(clean, "/json/activate/"):
		h.handleDevToolsJSONActivate(w, r, strings.TrimPrefix(clean, "/json/activate/"))
	case strings.HasPrefix(clean, "/json/close/"):
		h.handleDevToolsJSONClose(w, r, strings.TrimPrefix(clean, "/json/close/"))
	case strings.HasPrefix(clean, "/devtools/page/"):
		h.handleDevToolsWebSocket(w, r, "page", strings.TrimPrefix(clean, "/devtools/page/"))
	case strings.HasPrefix(clean, "/devtools/browser/"):
		h.handleDevToolsWebSocket(w, r, "browser", strings.TrimPrefix(clean, "/devtools/browser/"))
	case strings.HasPrefix(clean, "/page/"):
		h.handleDevToolsWebSocket(w, r, "page", strings.TrimPrefix(clean, "/page/"))
	case strings.HasPrefix(clean, "/browser/"):
		h.handleDevToolsWebSocket(w, r, "browser", strings.TrimPrefix(clean, "/browser/"))
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "not_found",
			"message": "unknown chrome-devtools-mcp fixture path",
		})
	}
}

func (h *Handler) handleDevToolsJSONList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	wsBase := h.externalWSBaseURL(r) + "/devtools"
	h.mu.RLock()
	out := make([]DevToolsTab, len(h.devtoolsTabs))
	for i, tab := range h.devtoolsTabs {
		cp := *tab
		cp.WebSocketDebuggerURL = wsBase + "/devtools/page/" + cp.ID
		wsTarget := strings.TrimPrefix(strings.TrimPrefix(cp.WebSocketDebuggerURL, "wss://"), "ws://")
		cp.DevToolsFrontendURL = "/devtools/inspector.html?ws=" + url.QueryEscape(wsTarget)
		out[i] = cp
	}
	h.mu.RUnlock()

	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) handleDevToolsJSONVersion(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	wsBase := h.externalWSBaseURL(r) + "/devtools"
	writeJSON(w, http.StatusOK, map[string]any{
		"Browser":              "Chrome/134.0.0.0 (hugo-fakes)",
		"Protocol-Version":     "1.3",
		"User-Agent":           "Mozilla/5.0 hugo-fakes/devtools",
		"V8-Version":           "13.4.0",
		"WebKit-Version":       "537.36",
		"webSocketDebuggerUrl": wsBase + "/devtools/browser/main",
	})
}

func (h *Handler) handleDevToolsJSONProtocol(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version": map[string]string{"major": "1", "minor": "3"},
		"domains": []map[string]string{
			{"domain": "Browser"},
			{"domain": "Target"},
			{"domain": "Page"},
			{"domain": "Accessibility"},
			{"domain": "DOM"},
			{"domain": "Runtime"},
			{"domain": "Input"},
		},
	})
}

func (h *Handler) handleDevToolsJSONNew(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, PUT, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	targetURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if targetURL == "" {
		rawQ := strings.TrimSpace(r.URL.RawQuery)
		if strings.HasPrefix(rawQ, "http://") || strings.HasPrefix(rawQ, "https://") || strings.HasPrefix(rawQ, "about:") {
			targetURL = rawQ
		}
	}
	if targetURL == "" {
		targetURL = "about:blank"
	}

	wsBase := h.externalWSBaseURL(r) + "/devtools"
	h.mu.Lock()
	id := h.nextIDLocked("tab-dynamic")
	tab := &DevToolsTab{
		ID:          id,
		Type:        "page",
		Title:       "New Tab — " + targetURL,
		URL:         targetURL,
		Description: "Dynamically opened mock tab",
		Category:    "dynamic",
	}
	h.devtoolsTabs = append(h.devtoolsTabs, tab)
	cp := *tab
	cp.WebSocketDebuggerURL = wsBase + "/devtools/page/" + cp.ID
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, cp)
}

func (h *Handler) handleDevToolsJSONActivate(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	h.mu.Lock()
	found := false
	for _, tab := range h.devtoolsTabs {
		if tab.ID == id {
			h.devtoolsActiveTab = id
			found = true
			break
		}
	}
	h.mu.Unlock()
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "tab not found"})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "Target activated")
}

func (h *Handler) handleDevToolsJSONClose(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet && r.Method != http.MethodDelete && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, DELETE, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	h.mu.Lock()
	found := false
	for i, tab := range h.devtoolsTabs {
		if tab.ID == id {
			h.devtoolsTabs = append(h.devtoolsTabs[:i], h.devtoolsTabs[i+1:]...)
			found = true
			break
		}
	}
	h.mu.Unlock()
	if !found {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "tab not found"})
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, "Target is closing")
}

type cdpRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type cdpResponse struct {
	ID     json.RawMessage `json:"id"`
	Result any             `json:"result,omitempty"`
	Error  *jsonRPCError   `json:"error,omitempty"`
}

func (h *Handler) handleDevToolsWebSocket(w http.ResponseWriter, r *http.Request, targetKind, targetID string) {
	if err := validateSafeID(targetID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_target_id", "message": err.Error()})
		return
	}
	if targetKind == "page" {
		h.mu.RLock()
		_, ok := h.findDevToolsTabLocked(targetID)
		h.mu.RUnlock()
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "CDP target not found"})
			return
		}
	}

	conn, err := upgradeWebSocket(w, r)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()

	h.serveCDPLoop(conn, targetKind, targetID)
}

func (h *Handler) serveCDPLoop(conn *wsConn, targetKind, targetID string) {
	for {
		_, payload, err := conn.ReadMessage()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return
			}
			return
		}

		var req cdpRequest
		if err := json.Unmarshal(payload, &req); err != nil {
			resp := cdpResponse{
				ID:    json.RawMessage("null"),
				Error: &jsonRPCError{Code: -32700, Message: "invalid CDP JSON frame"},
			}
			if raw, mErr := json.Marshal(resp); mErr == nil {
				_ = conn.WriteText(raw)
			}
			continue
		}

		resp := h.handleCDPCommand(targetKind, targetID, req)
		raw, err := json.Marshal(resp)
		if err != nil {
			continue
		}
		if err := conn.WriteText(raw); err != nil {
			return
		}
	}
}

func (h *Handler) handleCDPCommand(targetKind, targetID string, req cdpRequest) cdpResponse {
	id := req.ID
	if len(id) == 0 {
		id = json.RawMessage("0")
	}

	switch req.Method {
	case "Browser.getVersion":
		return cdpResponse{
			ID: id,
			Result: map[string]any{
				"protocolVersion": "1.3",
				"product":         "Chrome/134.0.0.0 (hugo-fakes)",
				"userAgent":       "Mozilla/5.0 hugo-fakes/cdp",
			},
		}

	case "Target.getTargets":
		h.mu.RLock()
		targets := make([]map[string]any, len(h.devtoolsTabs))
		for i, tab := range h.devtoolsTabs {
			targets[i] = map[string]any{
				"targetId": tab.ID,
				"type":     tab.Type,
				"title":    tab.Title,
				"url":      tab.URL,
				"attached": tab.ID == targetID,
			}
		}
		h.mu.RUnlock()
		return cdpResponse{ID: id, Result: map[string]any{"targetInfos": targets}}

	case "Page.enable", "Runtime.enable", "Accessibility.enable", "DOM.enable", "Network.enable", "Target.setDiscoverTargets":
		return cdpResponse{ID: id, Result: map[string]any{}}

	case "Page.navigate":
		var params struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(req.Params, &params)
		if strings.TrimSpace(params.URL) == "" {
			return cdpResponse{ID: id, Error: &jsonRPCError{Code: -32602, Message: "url is required"}}
		}
		h.mu.Lock()
		if tab, ok := h.findDevToolsTabLocked(targetID); ok {
			tab.URL = params.URL
			title, _ := buildFixtureSnapshot(params.URL, nil, false)
			tab.Title = title
		} else if sess, ok := h.cloudSessions[targetID]; ok {
			sess.URL = params.URL
		}
		h.mu.Unlock()
		return cdpResponse{
			ID: id,
			Result: map[string]any{
				"frameId":  "frame-main-" + targetID,
				"loaderId": "loader-1",
			},
		}

	case "Accessibility.getFullAXTree":
		pageURL, authenticated := h.lookupCDPTargetURL(targetKind, targetID)
		title, nodes := buildFixtureSnapshot(pageURL, nil, authenticated)
		axNodes := make([]map[string]any, 0, len(nodes)+1)
		axNodes = append(axNodes, map[string]any{
			"nodeId": "root",
			"role":   map[string]any{"type": "role", "value": "RootWebArea"},
			"name":   map[string]any{"type": "computedString", "value": title},
		})
		for _, n := range nodes {
			axNodes = append(axNodes, map[string]any{
				"nodeId": n.Ref,
				"role":   map[string]any{"type": "role", "value": n.Role},
				"name":   map[string]any{"type": "computedString", "value": n.Name},
				"value":  map[string]any{"type": "string", "value": n.Value},
			})
		}
		return cdpResponse{ID: id, Result: map[string]any{"nodes": axNodes}}

	case "DOM.getDocument":
		pageURL, _ := h.lookupCDPTargetURL(targetKind, targetID)
		return cdpResponse{
			ID: id,
			Result: map[string]any{
				"root": map[string]any{
					"nodeId":      1,
					"nodeType":    9,
					"nodeName":    "#document",
					"documentURL": pageURL,
				},
			},
		}

	case "Runtime.evaluate":
		pageURL, _ := h.lookupCDPTargetURL(targetKind, targetID)
		var params struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(req.Params, &params)
		val := pageURL
		if strings.Contains(params.Expression, "document.title") {
			title, _ := buildFixtureSnapshot(pageURL, nil, false)
			val = title
		}
		return cdpResponse{
			ID: id,
			Result: map[string]any{
				"result": map[string]any{
					"type":  "string",
					"value": val,
				},
			},
		}

	case "Page.captureScreenshot":
		return cdpResponse{
			ID: id,
			Result: map[string]any{
				"data": base64.StdEncoding.EncodeToString(h.pngFixture),
			},
		}

	case "Input.dispatchMouseEvent", "Input.dispatchKeyEvent", "Input.insertText":
		return cdpResponse{ID: id, Result: map[string]any{}}

	default:
		return cdpResponse{
			ID:    id,
			Error: &jsonRPCError{Code: -32601, Message: fmt.Sprintf("CDP method not found: %s", req.Method)},
		}
	}
}

func (h *Handler) lookupCDPTargetURL(targetKind, targetID string) (pageURL string, authenticated bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	if targetKind == "cloud" {
		if sess, ok := h.cloudSessions[targetID]; ok {
			auth := false
			if ctx, exists := h.cloudContexts[sess.ContextID]; exists {
				auth = ctx.Authenticated
			}
			return sess.URL, auth
		}
		return defaultPlaywrightURL, false
	}
	if tab, ok := h.findDevToolsTabLocked(targetID); ok {
		return tab.URL, false
	}
	return "https://portal.corp.acme.test/dashboard", false
}

func (h *Handler) findDevToolsTabLocked(id string) (*DevToolsTab, bool) {
	for _, tab := range h.devtoolsTabs {
		if tab.ID == id {
			return tab, true
		}
	}
	return nil, false
}

func (h *Handler) dispatchDevToolsRPC(r *http.Request, req jsonRPCRequest) (resp jsonRPCResponse, sessionID string, hasResp bool) {
	if req.JSONRPC != "2.0" || req.Method == "" {
		return rpcError(req.ID, -32600, "invalid JSON-RPC 2.0 request"), "", true
	}
	if req.Method == "notifications/initialized" || (strings.HasPrefix(req.Method, "notifications/") && isNotification(req.ID)) {
		return jsonRPCResponse{}, "", false
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		h.mu.Lock()
		sid := h.nextIDLocked("dt_sess")
		h.mu.Unlock()
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: mcpInitializeResult(params.ProtocolVersion, devtoolsServerName, map[string]any{
				"hugo": map[string]any{
					"backend_kind": devtoolsBackendKind,
					"loopback":     true,
					"session_id":   sid,
				},
			}),
		}, sid, true

	case "ping":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, "", true

	case "tools/list":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": devtoolsWireTools()},
		}, "", true

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return rpcError(req.ID, -32602, "invalid params: tool name is required"), "", true
		}
		res, rpcErr := h.callDevToolsTool(r, params.Name, params.Arguments)
		if rpcErr != nil {
			return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}, "", true
		}
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, "", true

	default:
		return rpcError(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method)), "", true
	}
}

func (h *Handler) callDevToolsTool(r *http.Request, name string, args map[string]any) (map[string]any, *jsonRPCError) {
	if args == nil {
		args = map[string]any{}
	}

	if requestedFault(r) == faultCaptcha {
		h.mu.Lock()
		sid := stringArg(args, "session_id")
		if sid == "" {
			sid = h.nextIDLocked("dt_sess")
		}
		lvURL, exp := h.mintLiveViewLocked(r, "devtools", devtoolsBackendKind, sid, "dt_ctx:"+sid)
		h.mu.Unlock()
		return mcpJSONTextResult(map[string]any{
			"challenge_required":   true,
			"reason":               "captcha",
			"action":               "request_sign_in",
			"backend_kind":         devtoolsBackendKind,
			"handoff_mode":         "local_host_window",
			"session_id":           sid,
			"live_view_url":        lvURL,
			"live_view_expires_at": exp,
			"tainted":              true,
		}), nil
	}

	switch name {
	case "list_pages", "browser_tabs":
		wsBase := h.externalWSBaseURL(r) + "/devtools"
		h.mu.RLock()
		tabs := make([]DevToolsTab, len(h.devtoolsTabs))
		for i, tab := range h.devtoolsTabs {
			cp := *tab
			cp.WebSocketDebuggerURL = wsBase + "/devtools/page/" + cp.ID
			tabs[i] = cp
		}
		active := h.devtoolsActiveTab
		h.mu.RUnlock()
		return mcpJSONTextResult(map[string]any{
			"backend_kind": devtoolsBackendKind,
			"active_tab":   active,
			"tabs":         tabs,
			"tainted":      true,
		}), nil

	case "select_page":
		tabID := stringArg(args, "tab_id", "page_id", "id")
		if tabID == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "tab_id is required"}
		}
		h.mu.Lock()
		tab, ok := h.findDevToolsTabLocked(tabID)
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown tab_id %q", tabID)}
		}
		h.devtoolsActiveTab = tab.ID
		res := map[string]any{
			"ok":           true,
			"backend_kind": devtoolsBackendKind,
			"tab_id":       tab.ID,
			"url":          tab.URL,
			"title":        tab.Title,
			"category":     tab.Category,
			"tainted":      true,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "navigate_page", "browser_navigate":
		targetURL := stringArg(args, "url")
		if targetURL == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "url is required"}
		}
		h.mu.Lock()
		tabID := stringArg(args, "tab_id", "page_id")
		if tabID == "" {
			tabID = h.devtoolsActiveTab
		}
		tab, ok := h.findDevToolsTabLocked(tabID)
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown tab_id %q", tabID)}
		}
		tab.URL = targetURL
		title, nodes := buildFixtureSnapshot(tab.URL, nil, false)
		tab.Title = title
		snap := PageSnapshot{
			URL:           tab.URL,
			Title:         title,
			BackendKind:   devtoolsBackendKind,
			Mode:          "devtools",
			TabID:         tab.ID,
			Tainted:       true,
			SnapshotFirst: true,
			Nodes:         nodes,
			CompactTree:   renderCompactTree(tab.URL, title, nodes),
		}
		h.mu.Unlock()
		return mcpTextResult(snap.CompactTree, structToMap(snap)), nil

	case "take_snapshot", "browser_snapshot":
		h.mu.RLock()
		tabID := stringArg(args, "tab_id", "page_id")
		if tabID == "" {
			tabID = h.devtoolsActiveTab
		}
		tab, ok := h.findDevToolsTabLocked(tabID)
		if !ok {
			h.mu.RUnlock()
			return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown tab_id %q", tabID)}
		}
		tabURL := tab.URL
		resolvedID := tab.ID
		h.mu.RUnlock()

		title, nodes := buildFixtureSnapshot(tabURL, nil, false)
		snap := PageSnapshot{
			URL:           tabURL,
			Title:         title,
			BackendKind:   devtoolsBackendKind,
			Mode:          "devtools",
			TabID:         resolvedID,
			Tainted:       true,
			SnapshotFirst: true,
			Nodes:         nodes,
			CompactTree:   renderCompactTree(tabURL, title, nodes),
		}
		return mcpTextResult(snap.CompactTree, structToMap(snap)), nil

	case "take_screenshot", "browser_screenshot":
		encoded := base64.StdEncoding.EncodeToString(h.pngFixture)
		return mcpImageResult(encoded, map[string]any{
			"backend_kind": devtoolsBackendKind,
			"mime_type":    "image/png",
			"bytes":        len(h.pngFixture),
			"on_demand":    true,
			"tainted":      true,
		}), nil

	case "click", "browser_click":
		ref := normalizeRef(stringArg(args, "ref", "uid"))
		if ref == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		return mcpJSONTextResult(map[string]any{
			"ok":           true,
			"action":       "click",
			"ref":          ref,
			"backend_kind": devtoolsBackendKind,
			"tainted":      true,
		}), nil

	case "fill", "browser_type":
		ref := normalizeRef(stringArg(args, "ref", "uid"))
		if ref == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		// Never echo filled values in case the caller typed a credential.
		return mcpJSONTextResult(map[string]any{
			"ok":           true,
			"action":       "fill",
			"ref":          ref,
			"backend_kind": devtoolsBackendKind,
			"tainted":      true,
		}), nil

	default:
		return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown devtools tool: %s", name)}
	}
}

func devtoolsWireTools() []wireMCPTool {
	return []wireMCPTool{
		{
			Name:        "list_pages",
			Description: "List open Chrome DevTools tab targets.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "select_page",
			Description: "Select a Chrome DevTools tab by ID.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"tab_id":{"type":"string"}},"required":["tab_id"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "navigate_page",
			Description: "Navigate the selected tab to a URL.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"tab_id":{"type":"string"}},"required":["url"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "take_snapshot",
			Description: "Take an accessibility snapshot of the selected tab.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"tab_id":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "take_screenshot",
			Description: "Take an on-demand PNG screenshot fixture.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"tab_id":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "click",
			Description: "Click an element ref in the selected tab.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"}},"required":["ref"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "fill",
			Description: "Fill an input ref in the selected tab.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"value":{"type":"string"}},"required":["ref","value"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
	}
}

func isQueryTrue(r *http.Request, key string) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key)))
	return v == "true" || v == "1"
}

func isLoopbackRequest(r *http.Request) bool {
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		first := strings.TrimSpace(strings.Split(xff, ",")[0])
		ip := net.ParseIP(strings.Trim(first, "[]"))
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	if r.RemoteAddr != "" {
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		ip := net.ParseIP(strings.Trim(host, "[]"))
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	if r.Host != "" {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
		if host == "localhost" {
			return true
		}
		ip := net.ParseIP(host)
		if ip == nil || !ip.IsLoopback() {
			return false
		}
	}
	return true
}
