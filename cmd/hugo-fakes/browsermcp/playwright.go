package browsermcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strings"
)

const (
	playwrightBackendKind           = "playwright-mcp"
	playwrightPersistentBackendKind = "playwright-persistent-mcp"
	playwrightServerName            = "hugo-fake-playwright-mcp"
	defaultPlaywrightURL            = "https://hugo.localtest.me/fake/sites/crm"
)

type playwrightSession struct {
	ID            string
	Mode          string // "stateless" | "persistent"
	ProfileID     string
	URL           string
	Cookies       map[string]string
	TypedValues   map[string]string
	Authenticated bool
	Closed        bool
}

type playwrightProfile struct {
	ID            string
	URL           string
	Cookies       map[string]string
	TypedValues   map[string]string
	Authenticated bool
}

func (h *Handler) servePlaywright(w http.ResponseWriter, r *http.Request, subPath string) {
	if subPath != "" && subPath != "/" && subPath != "/mcp" {
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "not_found",
			"message": "unknown playwright-mcp fixture path",
		})
		return
	}

	if h.handleTransportFault(w, r, playwrightBackendKind) {
		return
	}
	if !checkOptionalAuth(w, r, playwrightServerName) {
		return
	}

	// Validate any request-scoped profile identifier up front so path traversal
	// fails closed regardless of JSON-RPC method.
	if reqProfile := requestedPlaywrightProfile(r); reqProfile != "" {
		if err := validateSafeID(reqProfile); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"error":   "invalid_profile_id",
				"message": err.Error(),
			})
			return
		}
	}

	handleStreamableMCP(
		w,
		r,
		playwrightServerName,
		func(sid string) {
			h.mu.Lock()
			if s, ok := h.playwrightSessions[sid]; ok {
				s.Closed = true
				delete(h.playwrightSessions, sid)
			}
			h.mu.Unlock()
		},
		h.dispatchPlaywrightRPC,
	)
}

func requestedPlaywrightProfile(r *http.Request) string {
	if p := strings.TrimSpace(r.URL.Query().Get("profile")); p != "" {
		return p
	}
	return strings.TrimSpace(r.Header.Get(headerBrowserProfile))
}

func requestedPlaywrightMode(r *http.Request, args map[string]any) (mode, profile string, err error) {
	mode = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("mode")))
	profile = requestedPlaywrightProfile(r)
	if args != nil {
		if m := strings.ToLower(stringArg(args, "mode")); m != "" {
			mode = m
		}
		if p := stringArg(args, "profile", "profile_id", "user_data_dir"); p != "" {
			profile = p
		}
	}
	if profile != "" {
		if err := validateSafeID(profile); err != nil {
			return "", "", err
		}
		if mode == "" {
			mode = "persistent"
		}
	}
	if mode == "" {
		mode = "stateless"
	}
	if mode != "stateless" && mode != "persistent" {
		return "", "", fmt.Errorf("unsupported playwright mode %q", mode)
	}
	if mode == "persistent" && profile == "" {
		profile = "default"
	}
	return mode, profile, nil
}

func (h *Handler) dispatchPlaywrightRPC(r *http.Request, req jsonRPCRequest) (resp jsonRPCResponse, sessionID string, hasResp bool) {
	if req.JSONRPC != "2.0" || req.Method == "" {
		return rpcError(req.ID, -32600, "invalid JSON-RPC 2.0 request"), "", true
	}
	if req.Method == "notifications/initialized" || (strings.HasPrefix(req.Method, "notifications/") && isNotification(req.ID)) {
		return jsonRPCResponse{}, "", false
	}

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string         `json:"protocolVersion"`
			Mode            string         `json:"mode"`
			Profile         string         `json:"profile"`
			ProfileID       string         `json:"profile_id"`
			Capabilities    map[string]any `json:"capabilities"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		argMap := map[string]any{
			"mode":       params.Mode,
			"profile":    params.Profile,
			"profile_id": params.ProfileID,
		}
		mode, profile, err := requestedPlaywrightMode(r, argMap)
		if err != nil {
			return rpcError(req.ID, -32602, err.Error()), "", true
		}

		sess := h.createPlaywrightSession(mode, profile)
		backendKind := playwrightBackendKind
		if mode == "persistent" {
			backendKind = playwrightPersistentBackendKind
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: mcpInitializeResult(params.ProtocolVersion, playwrightServerName, map[string]any{
				"hugo": map[string]any{
					"backend_kind":   backendKind,
					"mode":           sess.Mode,
					"profile_id":     sess.ProfileID,
					"session_id":     sess.ID,
					"snapshot_first": true,
				},
			}),
		}, sess.ID, true

	case "ping":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, "", true

	case "tools/list":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": playwrightWireTools()},
		}, "", true

	case "resources/list":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"resources": []any{}}}, "", true

	case "prompts/list":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"prompts": []any{}}}, "", true

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return rpcError(req.ID, -32602, "invalid params: tool name is required"), "", true
		}
		res, rpcErr := h.callPlaywrightTool(r, params.Name, params.Arguments)
		if rpcErr != nil {
			return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}, "", true
		}
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, "", true

	default:
		return rpcError(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method)), "", true
	}
}

func (h *Handler) createPlaywrightSession(mode, profile string) *playwrightSession {
	h.mu.Lock()
	defer h.mu.Unlock()

	sid := h.nextIDLocked("pw_sess")
	sess := &playwrightSession{
		ID:          sid,
		Mode:        mode,
		ProfileID:   profile,
		URL:         defaultPlaywrightURL,
		Cookies:     make(map[string]string),
		TypedValues: make(map[string]string),
	}
	if mode == "persistent" {
		prof := h.getOrCreatePlaywrightProfileLocked(profile)
		sess.URL = prof.URL
		sess.Authenticated = prof.Authenticated
	}
	h.playwrightSessions[sid] = sess
	return sess
}

func (h *Handler) getOrCreatePlaywrightProfileLocked(profile string) *playwrightProfile {
	if p, ok := h.playwrightProfiles[profile]; ok {
		return p
	}
	p := &playwrightProfile{
		ID:          profile,
		URL:         defaultPlaywrightURL,
		Cookies:     make(map[string]string),
		TypedValues: make(map[string]string),
	}
	h.playwrightProfiles[profile] = p
	return p
}

func (h *Handler) resolvePlaywrightStateLocked(r *http.Request, args map[string]any) (
	sessionID string,
	mode string,
	profileID string,
	urlPtr *string,
	cookies map[string]string,
	typedValues map[string]string,
	authPtr *bool,
	err error,
) {
	sid := strings.TrimSpace(r.Header.Get(headerMCPSessionID))
	if sid == "" {
		sid = stringArg(args, "session_id")
	}
	if sid != "" {
		if sess, ok := h.playwrightSessions[sid]; ok && !sess.Closed {
			if sess.Mode == "persistent" {
				prof := h.getOrCreatePlaywrightProfileLocked(sess.ProfileID)
				return sess.ID, sess.Mode, prof.ID, &prof.URL, prof.Cookies, prof.TypedValues, &prof.Authenticated, nil
			}
			return sess.ID, sess.Mode, "", &sess.URL, sess.Cookies, sess.TypedValues, &sess.Authenticated, nil
		}
	}

	reqMode, reqProfile, err := requestedPlaywrightMode(r, args)
	if err != nil {
		return "", "", "", nil, nil, nil, nil, err
	}
	if reqMode == "persistent" {
		prof := h.getOrCreatePlaywrightProfileLocked(reqProfile)
		return sid, "persistent", prof.ID, &prof.URL, prof.Cookies, prof.TypedValues, &prof.Authenticated, nil
	}

	// Ephemeral stateless one-shot context: isolated from every other request.
	ephemeralURL := defaultPlaywrightURL
	ephemeralAuth := false
	return h.nextIDLocked("pw_ephem"), "stateless", "", &ephemeralURL, make(map[string]string), make(map[string]string), &ephemeralAuth, nil
}

func (h *Handler) callPlaywrightTool(r *http.Request, name string, args map[string]any) (map[string]any, *jsonRPCError) {
	if args == nil {
		args = map[string]any{}
	}

	h.mu.Lock()
	sid, mode, profileID, urlPtr, cookies, typedValues, authPtr, err := h.resolvePlaywrightStateLocked(r, args)
	if err != nil {
		h.mu.Unlock()
		return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
	}

	backendKind := playwrightBackendKind
	if mode == "persistent" {
		backendKind = playwrightPersistentBackendKind
	}

	// Captcha fault injection returns a deterministic sign-in challenge payload
	// with a signed live_view_url unless this context/profile already completed sign-in.
	if requestedFault(r) == faultCaptcha && (isFaultForced(r) || !*authPtr) {
		switch name {
		case "browser_navigate", "browser_snapshot", "browser_click", "browser_type":
			ctxKey := sid
			if mode == "persistent" {
				ctxKey = "pw_profile:" + profileID
			}
			lvURL, exp := h.mintLiveViewLocked(r, "playwright", backendKind, sid, ctxKey)
			h.mu.Unlock()
			return mcpJSONTextResult(map[string]any{
				"challenge_required":   true,
				"reason":               "captcha",
				"action":               "request_sign_in",
				"backend_kind":         backendKind,
				"mode":                 mode,
				"profile_id":           profileID,
				"session_id":           sid,
				"context_id":           ctxKey,
				"handoff_mode":         "local_host_window",
				"live_view_url":        lvURL,
				"live_view_expires_at": exp,
				"tainted":              true,
			}), nil
		}
	}

	switch name {
	case "browser_navigate":
		targetURL := stringArg(args, "url")
		if targetURL == "" {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: "url is required"}
		}
		*urlPtr = targetURL
		title, nodes := buildFixtureSnapshot(*urlPtr, typedValues, *authPtr)
		snap := PageSnapshot{
			URL:           *urlPtr,
			Title:         title,
			BackendKind:   backendKind,
			Mode:          mode,
			ProfileID:     profileID,
			SessionID:     sid,
			Authenticated: *authPtr,
			Tainted:       true,
			SnapshotFirst: true,
			Nodes:         nodes,
			CompactTree:   renderCompactTree(*urlPtr, title, nodes),
		}
		h.mu.Unlock()
		return mcpTextResult(snap.CompactTree, structToMap(snap)), nil

	case "browser_snapshot":
		if u := stringArg(args, "url"); u != "" {
			*urlPtr = u
		}
		title, nodes := buildFixtureSnapshot(*urlPtr, typedValues, *authPtr)
		snap := PageSnapshot{
			URL:           *urlPtr,
			Title:         title,
			BackendKind:   backendKind,
			Mode:          mode,
			ProfileID:     profileID,
			SessionID:     sid,
			Authenticated: *authPtr,
			Tainted:       true,
			SnapshotFirst: true,
			Nodes:         nodes,
			CompactTree:   renderCompactTree(*urlPtr, title, nodes),
		}
		h.mu.Unlock()
		return mcpTextResult(snap.CompactTree, structToMap(snap)), nil

	case "browser_click":
		ref := normalizeRef(stringArg(args, "ref", "element"))
		if ref == "" {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		title, nodes := buildFixtureSnapshot(*urlPtr, typedValues, *authPtr)
		node, ok := findNodeByRef(nodes, ref)
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown ref %q on %s", ref, title)}
		}
		if strings.EqualFold(node.Name, "Sign in") {
			*authPtr = true
		}
		res := map[string]any{
			"ok":            true,
			"action":        "click",
			"ref":           node.Ref,
			"element_name":  node.Name,
			"url":           *urlPtr,
			"backend_kind":  backendKind,
			"mode":          mode,
			"profile_id":    profileID,
			"session_id":    sid,
			"authenticated": *authPtr,
			"tainted":       true,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "browser_type":
		ref := normalizeRef(stringArg(args, "ref", "element"))
		if ref == "" {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		text, _ := args["text"].(string)
		title, nodes := buildFixtureSnapshot(*urlPtr, typedValues, *authPtr)
		node, ok := findNodeByRef(nodes, ref)
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown ref %q on %s", ref, title)}
		}
		// Never store or echo sensitive field values (passwords, OTPs, PINs).
		if !node.Sensitive {
			typedValues[node.Ref] = text
		}
		res := map[string]any{
			"ok":           true,
			"action":       "type",
			"ref":          node.Ref,
			"element_name": node.Name,
			"sensitive":    node.Sensitive,
			"redacted":     node.Sensitive,
			"backend_kind": backendKind,
			"mode":         mode,
			"profile_id":   profileID,
			"session_id":   sid,
			"tainted":      true,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "browser_select", "browser_select_option":
		ref := normalizeRef(stringArg(args, "ref", "element"))
		val := stringArg(args, "value")
		if ref == "" {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		typedValues[ref] = val
		res := map[string]any{
			"ok":           true,
			"action":       "select",
			"ref":          ref,
			"value":        val,
			"backend_kind": backendKind,
			"session_id":   sid,
			"tainted":      true,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "browser_press", "browser_press_key":
		key := stringArg(args, "key")
		if key == "" {
			key = "Enter"
		}
		res := map[string]any{
			"ok":           true,
			"action":       "press",
			"key":          key,
			"url":          *urlPtr,
			"backend_kind": backendKind,
			"session_id":   sid,
			"tainted":      true,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "browser_extract":
		title, nodes := buildFixtureSnapshot(*urlPtr, typedValues, *authPtr)
		res := map[string]any{
			"url":          *urlPtr,
			"title":        title,
			"backend_kind": backendKind,
			"session_id":   sid,
			"node_count":   len(nodes),
			"text":         renderCompactTree(*urlPtr, title, nodes),
			"tainted":      true,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "browser_screenshot", "browser_take_screenshot":
		encoded := base64.StdEncoding.EncodeToString(h.pngFixture)
		meta := map[string]any{
			"url":          *urlPtr,
			"backend_kind": backendKind,
			"mode":         mode,
			"profile_id":   profileID,
			"session_id":   sid,
			"mime_type":    "image/png",
			"bytes":        len(h.pngFixture),
			"on_demand":    true,
			"tainted":      true,
		}
		h.mu.Unlock()
		return mcpImageResult(encoded, meta), nil

	case "browser_cookies":
		op := strings.ToLower(stringArg(args, "op", "action"))
		if op == "set" {
			ckName := stringArg(args, "name")
			ckVal, _ := args["value"].(string)
			if ckName == "" {
				h.mu.Unlock()
				return nil, &jsonRPCError{Code: -32602, Message: "cookie name is required"}
			}
			cookies[ckName] = ckVal
		}
		snapshotCookies := make(map[string]string, len(cookies))
		maps.Copy(snapshotCookies, cookies)
		res := map[string]any{
			"mode":         mode,
			"profile_id":   profileID,
			"session_id":   sid,
			"cookie_count": len(snapshotCookies),
			"cookies":      snapshotCookies,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "browser_tabs":
		title, _ := buildFixtureSnapshot(*urlPtr, typedValues, *authPtr)
		res := map[string]any{
			"backend_kind": backendKind,
			"mode":         mode,
			"profile_id":   profileID,
			"session_id":   sid,
			"tabs": []map[string]any{
				{
					"id":     "tab-1",
					"url":    *urlPtr,
					"title":  title,
					"active": true,
				},
			},
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	case "browser_close":
		if sid != "" {
			if s, ok := h.playwrightSessions[sid]; ok {
				s.Closed = true
				delete(h.playwrightSessions, sid)
			}
		}
		res := map[string]any{
			"ok":           true,
			"closed":       true,
			"session_id":   sid,
			"backend_kind": backendKind,
		}
		h.mu.Unlock()
		return mcpJSONTextResult(res), nil

	default:
		h.mu.Unlock()
		return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown playwright tool: %s", name)}
	}
}

func playwrightWireTools() []wireMCPTool {
	return []wireMCPTool{
		{
			Name:        "browser_navigate",
			Description: "Navigate the Playwright context to a URL and return its accessibility snapshot.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}},"required":["url"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_snapshot",
			Description: "Return a compact accessibility-tree snapshot with stable refs and sensitive fields masked.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "browser_click",
			Description: "Click an element by stable accessibility ref.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"}},"required":["ref"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_type",
			Description: "Type text into an element ref (sensitive inputs are redacted).",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"text":{"type":"string"}},"required":["ref","text"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_select",
			Description: "Select an option value on an element ref.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"value":{"type":"string"}},"required":["ref","value"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_press",
			Description: "Press a keyboard key.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_extract",
			Description: "Extract deterministic structured text from the current page.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "browser_screenshot",
			Description: "Capture an on-demand PNG screenshot fixture.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "browser_cookies",
			Description: "Get or set cookies inside the current stateless or persistent context.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"op":{"type":"string"},"name":{"type":"string"},"value":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "browser_tabs",
			Description: "List open tabs in the Playwright session.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "browser_close",
			Description: "Close the Playwright session.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: false},
		},
	}
}

func structToMap(v any) map[string]any {
	raw, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		return map[string]any{}
	}
	return out
}
