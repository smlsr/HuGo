package browsermcp

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

type cloudProviderSpec struct {
	Provider       string // "browserbase" | "kernel"
	BackendKind    string // "browserbase-mcp" | "kernel-mcp"
	ServerName     string
	SessionPrefix  string
	ContextPrefix  string
	ProfilePrefix  string
	DefaultProxyIP string
	StealthProfile string
	DefaultURL     string
}

var (
	browserbaseSpec = cloudProviderSpec{
		Provider:       "browserbase",
		BackendKind:    "browserbase-mcp",
		ServerName:     "hugo-fake-browserbase-mcp",
		SessionPrefix:  "bb_sess",
		ContextPrefix:  "bb_ctx",
		ProfilePrefix:  "bb_prof",
		DefaultProxyIP: "198.51.100.42", // RFC 5737 TEST-NET-2
		StealthProfile: "browserbase-residential-stealth-v1",
		DefaultURL:     "https://portal.strict-partner.test/orders",
	}
	kernelSpec = cloudProviderSpec{
		Provider:       "kernel",
		BackendKind:    "kernel-mcp",
		ServerName:     "hugo-fake-kernel-mcp",
		SessionPrefix:  "krn_sess",
		ContextPrefix:  "krn_ctx",
		ProfilePrefix:  "krn_prof",
		DefaultProxyIP: "203.0.113.77", // RFC 5737 TEST-NET-3
		StealthProfile: "kernel-stealth-v1",
		DefaultURL:     "https://portal.strict-partner.test/orders",
	}
)

// ProxyMetadata describes the deterministic sticky residential proxy metadata
// returned by the Browserbase and Kernel doubles.
type ProxyMetadata struct {
	Sticky  bool   `json:"sticky"`
	Type    string `json:"type"`
	Country string `json:"country"`
	Region  string `json:"region"`
	IP      string `json:"ip"`
}

// StealthMetadata describes managed stealth posture metadata. HUGO never ships
// CAPTCHA solving, so SolveCaptchas is always false.
type StealthMetadata struct {
	Enabled       bool   `json:"enabled"`
	Profile       string `json:"profile"`
	SolveCaptchas bool   `json:"solve_captchas"`
}

// CloudContext models a persistent remote browser context/profile shared across
// sessions for a (bot_id, site_origin) or explicit context_id.
type CloudContext struct {
	ContextID     string            `json:"context_id"`
	ProfileID     string            `json:"profile_id"`
	Provider      string            `json:"provider"`
	ContextKey    string            `json:"context_key,omitempty"`
	ProxyCountry  string            `json:"proxy_country"`
	ProxyRegion   string            `json:"proxy_region"`
	Authenticated bool              `json:"authenticated"`
	Cookies       map[string]string `json:"-"`
	TypedValues   map[string]string `json:"-"`
	CreatedAt     string            `json:"created_at"`
}

// CloudSession models a mock Browserbase or Kernel remote browser session.
type CloudSession struct {
	ID                string          `json:"id"`
	SessionID         string          `json:"session_id"`
	ContextID         string          `json:"context_id"`
	ProfileID         string          `json:"profile_id"`
	Provider          string          `json:"provider"`
	BackendKind       string          `json:"backend_kind"`
	Status            string          `json:"status"` // "running" | "challenge_required" | "closed"
	URL               string          `json:"url"`
	Proxy             ProxyMetadata   `json:"proxy"`
	Stealth           StealthMetadata `json:"stealth"`
	HandoffMode       string          `json:"handoff_mode"`
	LiveViewURL       string          `json:"live_view_url"`
	LiveViewExpiresAt string          `json:"live_view_expires_at"`
	ConnectURL        string          `json:"connect_url"`
	Authenticated     bool            `json:"authenticated"`
	CreatedAt         string          `json:"created_at"`
}

func (h *Handler) serveCloudProvider(w http.ResponseWriter, r *http.Request, spec cloudProviderSpec, subPath string) {
	if h.handleTransportFault(w, r, spec.BackendKind) {
		return
	}
	if !checkOptionalAuth(w, r, spec.ServerName) {
		return
	}

	clean := strings.TrimRight(subPath, "/")
	switch {
	case clean == "" || clean == "/mcp":
		handleStreamableMCP(
			w,
			r,
			spec.ServerName,
			func(sid string) {
				h.mu.Lock()
				if s, ok := h.cloudSessions[sid]; ok && s.Provider == spec.Provider {
					s.Status = "closed"
				}
				h.mu.Unlock()
			},
			func(req *http.Request, rpcReq jsonRPCRequest) (jsonRPCResponse, string, bool) {
				return h.dispatchCloudRPC(req, spec, rpcReq)
			},
		)

	case strings.HasPrefix(clean, "/cdp/"):
		sessID := strings.TrimPrefix(clean, "/cdp/")
		h.handleCloudCDPWebSocket(w, r, spec, sessID)

	case clean == "/v1/sessions" || clean == "/sessions" || clean == "/v1/browsers" || clean == "/browsers":
		h.handleCloudSessionsCollection(w, r, spec)

	case strings.HasPrefix(clean, "/v1/sessions/"):
		h.handleCloudSessionItem(w, r, spec, strings.TrimPrefix(clean, "/v1/sessions/"))

	case strings.HasPrefix(clean, "/sessions/"):
		h.handleCloudSessionItem(w, r, spec, strings.TrimPrefix(clean, "/sessions/"))

	case strings.HasPrefix(clean, "/v1/browsers/"):
		h.handleCloudSessionItem(w, r, spec, strings.TrimPrefix(clean, "/v1/browsers/"))

	case strings.HasPrefix(clean, "/browsers/"):
		h.handleCloudSessionItem(w, r, spec, strings.TrimPrefix(clean, "/browsers/"))

	case clean == "/v1/contexts" || clean == "/contexts" || clean == "/v1/profiles" || clean == "/profiles":
		h.handleCloudContextsCollection(w, r, spec)

	case strings.HasPrefix(clean, "/v1/contexts/"):
		h.handleCloudContextItem(w, r, spec, strings.TrimPrefix(clean, "/v1/contexts/"))

	case strings.HasPrefix(clean, "/contexts/"):
		h.handleCloudContextItem(w, r, spec, strings.TrimPrefix(clean, "/contexts/"))

	case strings.HasPrefix(clean, "/v1/profiles/"):
		h.handleCloudContextItem(w, r, spec, strings.TrimPrefix(clean, "/v1/profiles/"))

	case strings.HasPrefix(clean, "/profiles/"):
		h.handleCloudContextItem(w, r, spec, strings.TrimPrefix(clean, "/profiles/"))

	default:
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "not_found",
			"message": fmt.Sprintf("unknown %s fixture path", spec.Provider),
		})
	}
}

func (h *Handler) handleCloudCDPWebSocket(w http.ResponseWriter, r *http.Request, spec cloudProviderSpec, sessID string) {
	if err := validateSafeID(sessID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_session_id", "message": err.Error()})
		return
	}
	h.mu.RLock()
	sess, ok := h.cloudSessions[sessID]
	valid := ok && sess.Provider == spec.Provider && sess.Status != "closed"
	h.mu.RUnlock()
	if !valid {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "session not found"})
		return
	}
	conn, err := upgradeWebSocket(w, r)
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	h.serveCDPLoop(conn, "cloud", sessID)
}

func (h *Handler) handleCloudSessionsCollection(w http.ResponseWriter, r *http.Request, spec cloudProviderSpec) {
	switch r.Method {
	case http.MethodPost:
		var body map[string]any
		if err := decodeOptionalJSONBody(r, &body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
			return
		}
		sess, challenge, err := h.createCloudSession(r, spec, body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "message": err.Error()})
			return
		}
		if challenge != nil {
			writeJSON(w, http.StatusCreated, challenge)
			return
		}
		writeJSON(w, http.StatusCreated, sess)

	case http.MethodGet:
		h.mu.RLock()
		out := make([]CloudSession, 0)
		for _, s := range h.cloudSessions {
			if s.Provider != spec.Provider {
				continue
			}
			cp := *s
			if ctx, ok := h.cloudContexts[cp.ContextID]; ok {
				cp.Authenticated = ctx.Authenticated
			}
			out = append(out, cp)
		}
		h.mu.RUnlock()
		sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
		writeJSON(w, http.StatusOK, out)

	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
	}
}

func (h *Handler) handleCloudSessionItem(w http.ResponseWriter, r *http.Request, spec cloudProviderSpec, tail string) {
	sessID, sub, hasSub := strings.Cut(tail, "/")
	if err := validateSafeID(sessID); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_session_id", "message": err.Error()})
		return
	}

	if hasSub {
		switch sub {
		case "debug", "live-view":
			if r.Method != http.MethodGet && r.Method != http.MethodPost {
				w.Header().Set("Allow", "GET, POST")
				writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
				return
			}
			h.mu.Lock()
			sess, ok := h.cloudSessions[sessID]
			if !ok || sess.Provider != spec.Provider {
				h.mu.Unlock()
				writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "session not found"})
				return
			}
			lvURL, exp := h.mintLiveViewLocked(r, spec.Provider, spec.BackendKind, sess.SessionID, sess.ContextID)
			sess.LiveViewURL = lvURL
			sess.LiveViewExpiresAt = exp
			auth := false
			if ctx, exists := h.cloudContexts[sess.ContextID]; exists {
				auth = ctx.Authenticated
			}
			resp := map[string]any{
				"session_id":            sess.SessionID,
				"context_id":            sess.ContextID,
				"profile_id":            sess.ProfileID,
				"provider":              spec.Provider,
				"backend_kind":          spec.BackendKind,
				"handoff_mode":          "provider_live_view",
				"live_view_url":         lvURL,
				"debuggerFullscreenUrl": lvURL,
				"live_view_expires_at":  exp,
				"authenticated":         auth,
			}
			h.mu.Unlock()
			writeJSON(w, http.StatusOK, resp)
			return

		default:
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "unknown session subpath"})
			return
		}
	}

	switch r.Method {
	case http.MethodGet:
		h.mu.RLock()
		sess, ok := h.cloudSessions[sessID]
		if !ok || sess.Provider != spec.Provider {
			h.mu.RUnlock()
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "session not found"})
			return
		}
		cp := *sess
		if ctx, exists := h.cloudContexts[cp.ContextID]; exists {
			cp.Authenticated = ctx.Authenticated
		}
		h.mu.RUnlock()
		writeJSON(w, http.StatusOK, cp)

	case http.MethodPost, http.MethodPatch:
		var body map[string]any
		if err := decodeOptionalJSONBody(r, &body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
			return
		}
		h.mu.Lock()
		sess, ok := h.cloudSessions[sessID]
		if !ok || sess.Provider != spec.Provider {
			h.mu.Unlock()
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "session not found"})
			return
		}
		if status := strings.ToLower(stringArg(body, "status")); status == "request_release" || status == "closed" || status == "completed" {
			sess.Status = "closed"
		}
		cp := *sess
		h.mu.Unlock()
		writeJSON(w, http.StatusOK, cp)

	case http.MethodDelete:
		h.mu.Lock()
		sess, ok := h.cloudSessions[sessID]
		if !ok || sess.Provider != spec.Provider {
			h.mu.Unlock()
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "session not found"})
			return
		}
		sess.Status = "closed"
		h.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)

	default:
		w.Header().Set("Allow", "GET, POST, PATCH, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
	}
}

func (h *Handler) handleCloudContextsCollection(w http.ResponseWriter, r *http.Request, spec cloudProviderSpec) {
	switch r.Method {
	case http.MethodPost:
		var body map[string]any
		if err := decodeOptionalJSONBody(r, &body); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_json", "message": err.Error()})
			return
		}
		h.mu.Lock()
		ctxObj, err := h.resolveOrCreateCloudContextLocked(spec, body)
		if err != nil {
			h.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "message": err.Error()})
			return
		}
		cp := *ctxObj
		h.mu.Unlock()
		writeJSON(w, http.StatusCreated, cp)

	case http.MethodGet:
		h.mu.RLock()
		out := make([]CloudContext, 0)
		for _, c := range h.cloudContexts {
			if c.Provider == spec.Provider {
				out = append(out, *c)
			}
		}
		h.mu.RUnlock()
		sort.Slice(out, func(i, j int) bool { return out[i].ContextID < out[j].ContextID })
		writeJSON(w, http.StatusOK, out)

	default:
		w.Header().Set("Allow", "GET, POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
	}
}

func (h *Handler) handleCloudContextItem(w http.ResponseWriter, r *http.Request, spec cloudProviderSpec, id string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	h.mu.RLock()
	var found *CloudContext
	if c, ok := h.cloudContexts[id]; ok && c.Provider == spec.Provider {
		found = c
	} else {
		for _, c := range h.cloudContexts {
			if c.Provider == spec.Provider && c.ProfileID == id {
				found = c
				break
			}
		}
	}
	if found == nil {
		h.mu.RUnlock()
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "message": "context not found"})
		return
	}
	cp := *found
	h.mu.RUnlock()
	writeJSON(w, http.StatusOK, cp)
}

func (h *Handler) createCloudSession(r *http.Request, spec cloudProviderSpec, args map[string]any) (CloudSession, map[string]any, error) {
	if args == nil {
		args = map[string]any{}
	}

	h.mu.Lock()
	defer h.mu.Unlock()

	ctxObj, err := h.resolveOrCreateCloudContextLocked(spec, args)
	if err != nil {
		return CloudSession{}, nil, err
	}

	sticky := boolArg(args, true, "sticky_proxy", "sticky")
	country := strings.ToUpper(stringArg(args, "proxy_country", "country"))
	if country == "" {
		country = ctxObj.ProxyCountry
	}
	region := stringArg(args, "proxy_region", "region")
	if region == "" {
		region = ctxObj.ProxyRegion
	}
	startURL := stringArg(args, "url")
	if startURL == "" {
		startURL = spec.DefaultURL
	}

	sessID := h.nextIDLocked(spec.SessionPrefix)
	lvURL, exp := h.mintLiveViewLocked(r, spec.Provider, spec.BackendKind, sessID, ctxObj.ContextID)
	connectURL := fmt.Sprintf("%s/%s/cdp/%s", h.externalWSBaseURL(r), spec.Provider, sessID)

	status := "running"
	captchaActive := requestedFault(r) == faultCaptcha && (isFaultForced(r) || !ctxObj.Authenticated)
	if captchaActive {
		status = "challenge_required"
	}

	sess := &CloudSession{
		ID:          sessID,
		SessionID:   sessID,
		ContextID:   ctxObj.ContextID,
		ProfileID:   ctxObj.ProfileID,
		Provider:    spec.Provider,
		BackendKind: spec.BackendKind,
		Status:      status,
		URL:         startURL,
		Proxy: ProxyMetadata{
			Sticky:  sticky,
			Type:    "residential",
			Country: country,
			Region:  region,
			IP:      spec.DefaultProxyIP,
		},
		Stealth: StealthMetadata{
			Enabled:       boolArg(args, true, "stealth", "stealth_enabled"),
			Profile:       spec.StealthProfile,
			SolveCaptchas: false,
		},
		HandoffMode:       "provider_live_view",
		LiveViewURL:       lvURL,
		LiveViewExpiresAt: exp,
		ConnectURL:        connectURL,
		Authenticated:     ctxObj.Authenticated,
		CreatedAt:         h.now().Format("2006-01-02T15:04:05Z"),
	}
	h.cloudSessions[sessID] = sess

	if captchaActive {
		challenge := structToMap(*sess)
		challenge["challenge_required"] = true
		challenge["reason"] = "captcha"
		challenge["action"] = "request_sign_in"
		challenge["tainted"] = true
		return *sess, challenge, nil
	}
	return *sess, nil, nil
}

func (h *Handler) resolveOrCreateCloudContextLocked(spec cloudProviderSpec, args map[string]any) (*CloudContext, error) {
	explicitCtx := stringArg(args, "context_id", "remote_context_id", "profile_id")
	if explicitCtx != "" {
		if err := validateSafeID(explicitCtx); err != nil {
			return nil, err
		}
		if existing, ok := h.cloudContexts[explicitCtx]; ok && existing.Provider == spec.Provider {
			return existing, nil
		}
		for _, c := range h.cloudContexts {
			if c.Provider == spec.Provider && c.ProfileID == explicitCtx {
				return c, nil
			}
		}
		country := strings.ToUpper(stringArg(args, "proxy_country", "country"))
		if country == "" {
			country = "US"
		}
		region := stringArg(args, "proxy_region", "region")
		if region == "" {
			region = "us-east"
		}
		ctxObj := &CloudContext{
			ContextID:    explicitCtx,
			ProfileID:    explicitCtx,
			Provider:     spec.Provider,
			ProxyCountry: country,
			ProxyRegion:  region,
			Cookies:      make(map[string]string),
			TypedValues:  make(map[string]string),
			CreatedAt:    h.now().Format("2006-01-02T15:04:05Z"),
		}
		h.cloudContexts[ctxObj.ContextID] = ctxObj
		return ctxObj, nil
	}

	persistent := boolArg(args, true, "persistent_context", "persist")
	contextKey := stringArg(args, "context_key")
	if contextKey == "" {
		botID := stringArg(args, "bot_id")
		origin := stringArg(args, "site_origin", "origin")
		if botID != "" || origin != "" {
			contextKey = botID + "|" + origin
		}
	}
	if persistent && contextKey != "" {
		mapKey := spec.Provider + ":" + contextKey
		if existingID, ok := h.cloudContextByKey[mapKey]; ok {
			if existing, exists := h.cloudContexts[existingID]; exists {
				return existing, nil
			}
		}
	}

	country := strings.ToUpper(stringArg(args, "proxy_country", "country"))
	if country == "" {
		country = "US"
	}
	region := stringArg(args, "proxy_region", "region")
	if region == "" {
		region = "us-east"
	}

	ctxID := h.nextIDLocked(spec.ContextPrefix)
	profID := h.nextIDLocked(spec.ProfilePrefix)
	ctxObj := &CloudContext{
		ContextID:    ctxID,
		ProfileID:    profID,
		Provider:     spec.Provider,
		ContextKey:   contextKey,
		ProxyCountry: country,
		ProxyRegion:  region,
		Cookies:      make(map[string]string),
		TypedValues:  make(map[string]string),
		CreatedAt:    h.now().Format("2006-01-02T15:04:05Z"),
	}
	h.cloudContexts[ctxID] = ctxObj
	if persistent && contextKey != "" {
		h.cloudContextByKey[spec.Provider+":"+contextKey] = ctxID
	}
	return ctxObj, nil
}

func (h *Handler) dispatchCloudRPC(r *http.Request, spec cloudProviderSpec, req jsonRPCRequest) (resp jsonRPCResponse, sessionID string, hasResp bool) {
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
			ContextID       string         `json:"context_id"`
			ProxyCountry    string         `json:"proxy_country"`
			ProxyRegion     string         `json:"proxy_region"`
			BotID           string         `json:"bot_id"`
			SiteOrigin      string         `json:"site_origin"`
			Capabilities    map[string]any `json:"capabilities"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		sess, _, err := h.createCloudSession(r, spec, map[string]any{
			"context_id":    params.ContextID,
			"proxy_country": params.ProxyCountry,
			"proxy_region":  params.ProxyRegion,
			"bot_id":        params.BotID,
			"site_origin":   params.SiteOrigin,
		})
		if err != nil {
			return rpcError(req.ID, -32602, err.Error()), "", true
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: mcpInitializeResult(params.ProtocolVersion, spec.ServerName, map[string]any{
				"hugo": map[string]any{
					"provider":             spec.Provider,
					"backend_kind":         spec.BackendKind,
					"session_id":           sess.SessionID,
					"context_id":           sess.ContextID,
					"profile_id":           sess.ProfileID,
					"proxy":                sess.Proxy,
					"stealth":              sess.Stealth,
					"handoff_mode":         sess.HandoffMode,
					"live_view_url":        sess.LiveViewURL,
					"live_view_expires_at": sess.LiveViewExpiresAt,
					"connect_url":          sess.ConnectURL,
					"authenticated":        sess.Authenticated,
				},
			}),
		}, sess.SessionID, true

	case "ping":
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}, "", true

	case "tools/list":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": cloudWireTools(spec)},
		}, "", true

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return rpcError(req.ID, -32602, "invalid params: tool name is required"), "", true
		}
		res, rpcErr := h.callCloudTool(r, spec, params.Name, params.Arguments)
		if rpcErr != nil {
			return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Error: rpcErr}, "", true
		}
		return jsonRPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res}, "", true

	default:
		return rpcError(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method)), "", true
	}
}

func (h *Handler) callCloudTool(r *http.Request, spec cloudProviderSpec, name string, args map[string]any) (map[string]any, *jsonRPCError) {
	if args == nil {
		args = map[string]any{}
	}

	switch name {
	case "session_create", "browserbase_session_create", "kernel_browser_create":
		sess, challenge, err := h.createCloudSession(r, spec, args)
		if err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		if challenge != nil {
			return mcpJSONTextResult(challenge), nil
		}
		return mcpJSONTextResult(structToMap(sess)), nil

	case "session_status", "browserbase_session_status", "kernel_browser_status":
		sess, err := h.resolveCloudSession(r, spec, args)
		if err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		return mcpJSONTextResult(structToMap(sess)), nil

	case "session_close", "browserbase_session_close", "kernel_browser_delete":
		sid := stringArg(args, "session_id")
		if sid == "" {
			sid = strings.TrimSpace(r.Header.Get(headerMCPSessionID))
		}
		h.mu.Lock()
		if sess, ok := h.cloudSessions[sid]; ok && sess.Provider == spec.Provider {
			sess.Status = "closed"
		}
		h.mu.Unlock()
		return mcpJSONTextResult(map[string]any{
			"ok":           true,
			"closed":       true,
			"session_id":   sid,
			"provider":     spec.Provider,
			"backend_kind": spec.BackendKind,
		}), nil

	case "browser_live_view", "browserbase_live_view", "kernel_live_view":
		sess, err := h.resolveCloudSession(r, spec, args)
		if err != nil {
			return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
		}
		h.mu.Lock()
		lvURL, exp := h.mintLiveViewLocked(r, spec.Provider, spec.BackendKind, sess.SessionID, sess.ContextID)
		if liveSess, ok := h.cloudSessions[sess.SessionID]; ok {
			liveSess.LiveViewURL = lvURL
			liveSess.LiveViewExpiresAt = exp
		}
		auth := false
		if ctxObj, ok := h.cloudContexts[sess.ContextID]; ok {
			auth = ctxObj.Authenticated
		}
		h.mu.Unlock()
		return mcpJSONTextResult(map[string]any{
			"provider":             spec.Provider,
			"backend_kind":         spec.BackendKind,
			"session_id":           sess.SessionID,
			"context_id":           sess.ContextID,
			"profile_id":           sess.ProfileID,
			"handoff_mode":         "provider_live_view",
			"live_view_url":        lvURL,
			"live_view_expires_at": exp,
			"authenticated":        auth,
		}), nil
	}

	// Browser interaction tools operate on the resolved cloud session/context.
	sess, err := h.resolveCloudSession(r, spec, args)
	if err != nil {
		return nil, &jsonRPCError{Code: -32602, Message: err.Error()}
	}

	// Captcha fault injection returns a deterministic sign-in challenge payload
	// bound to the session's persistent context unless that context has already
	// completed /live-view/{token} authentication.
	if requestedFault(r) == faultCaptcha && (isFaultForced(r) || !sess.Authenticated) {
		h.mu.Lock()
		lvURL, exp := h.mintLiveViewLocked(r, spec.Provider, spec.BackendKind, sess.SessionID, sess.ContextID)
		if liveSess, ok := h.cloudSessions[sess.SessionID]; ok {
			liveSess.Status = "challenge_required"
			liveSess.LiveViewURL = lvURL
			liveSess.LiveViewExpiresAt = exp
		}
		h.mu.Unlock()
		return mcpJSONTextResult(map[string]any{
			"challenge_required":   true,
			"reason":               "captcha",
			"action":               "request_sign_in",
			"provider":             spec.Provider,
			"backend_kind":         spec.BackendKind,
			"session_id":           sess.SessionID,
			"context_id":           sess.ContextID,
			"profile_id":           sess.ProfileID,
			"handoff_mode":         "provider_live_view",
			"live_view_url":        lvURL,
			"live_view_expires_at": exp,
			"authenticated":        false,
			"tainted":              true,
		}), nil
	}

	switch name {
	case "browser_navigate":
		targetURL := stringArg(args, "url")
		if targetURL == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "url is required"}
		}
		h.mu.Lock()
		liveSess, ok := h.cloudSessions[sess.SessionID]
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32603, Message: "session no longer exists"}
		}
		ctxObj, ok := h.cloudContexts[liveSess.ContextID]
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32603, Message: "context no longer exists"}
		}
		liveSess.URL = targetURL
		title, nodes := buildFixtureSnapshot(liveSess.URL, ctxObj.TypedValues, ctxObj.Authenticated)
		snap := PageSnapshot{
			URL:           liveSess.URL,
			Title:         title,
			BackendKind:   spec.BackendKind,
			Mode:          "cloud_stealth",
			ProfileID:     liveSess.ProfileID,
			SessionID:     liveSess.SessionID,
			ContextID:     liveSess.ContextID,
			Authenticated: ctxObj.Authenticated,
			Tainted:       true,
			SnapshotFirst: true,
			Nodes:         nodes,
			CompactTree:   renderCompactTree(liveSess.URL, title, nodes),
		}
		h.mu.Unlock()
		return mcpTextResult(snap.CompactTree, structToMap(snap)), nil

	case "browser_snapshot":
		h.mu.Lock()
		liveSess, ok := h.cloudSessions[sess.SessionID]
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32603, Message: "session no longer exists"}
		}
		ctxObj, ok := h.cloudContexts[liveSess.ContextID]
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32603, Message: "context no longer exists"}
		}
		if u := stringArg(args, "url"); u != "" {
			liveSess.URL = u
		}
		title, nodes := buildFixtureSnapshot(liveSess.URL, ctxObj.TypedValues, ctxObj.Authenticated)
		snap := PageSnapshot{
			URL:           liveSess.URL,
			Title:         title,
			BackendKind:   spec.BackendKind,
			Mode:          "cloud_stealth",
			ProfileID:     liveSess.ProfileID,
			SessionID:     liveSess.SessionID,
			ContextID:     liveSess.ContextID,
			Authenticated: ctxObj.Authenticated,
			Tainted:       true,
			SnapshotFirst: true,
			Nodes:         nodes,
			CompactTree:   renderCompactTree(liveSess.URL, title, nodes),
		}
		h.mu.Unlock()
		return mcpTextResult(snap.CompactTree, structToMap(snap)), nil

	case "browser_click":
		ref := normalizeRef(stringArg(args, "ref", "element"))
		if ref == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		h.mu.RLock()
		liveSess, ok := h.cloudSessions[sess.SessionID]
		if !ok {
			h.mu.RUnlock()
			return nil, &jsonRPCError{Code: -32603, Message: "session no longer exists"}
		}
		ctxObj, ok := h.cloudContexts[liveSess.ContextID]
		if !ok {
			h.mu.RUnlock()
			return nil, &jsonRPCError{Code: -32603, Message: "context no longer exists"}
		}
		title, nodes := buildFixtureSnapshot(liveSess.URL, ctxObj.TypedValues, ctxObj.Authenticated)
		node, ok := findNodeByRef(nodes, ref)
		urlNow := liveSess.URL
		authNow := ctxObj.Authenticated
		h.mu.RUnlock()
		if !ok {
			return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown ref %q on %s", ref, title)}
		}
		return mcpJSONTextResult(map[string]any{
			"ok":            true,
			"action":        "click",
			"ref":           node.Ref,
			"element_name":  node.Name,
			"url":           urlNow,
			"provider":      spec.Provider,
			"backend_kind":  spec.BackendKind,
			"session_id":    sess.SessionID,
			"context_id":    sess.ContextID,
			"authenticated": authNow,
			"tainted":       true,
		}), nil

	case "browser_type":
		ref := normalizeRef(stringArg(args, "ref", "element"))
		if ref == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		text, _ := args["text"].(string)
		h.mu.Lock()
		liveSess, ok := h.cloudSessions[sess.SessionID]
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32603, Message: "session no longer exists"}
		}
		ctxObj, ok := h.cloudContexts[liveSess.ContextID]
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32603, Message: "context no longer exists"}
		}
		title, nodes := buildFixtureSnapshot(liveSess.URL, ctxObj.TypedValues, ctxObj.Authenticated)
		node, ok := findNodeByRef(nodes, ref)
		if !ok {
			h.mu.Unlock()
			return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown ref %q on %s", ref, title)}
		}
		if !node.Sensitive {
			ctxObj.TypedValues[node.Ref] = text
		}
		h.mu.Unlock()
		return mcpJSONTextResult(map[string]any{
			"ok":           true,
			"action":       "type",
			"ref":          node.Ref,
			"element_name": node.Name,
			"sensitive":    node.Sensitive,
			"redacted":     node.Sensitive,
			"provider":     spec.Provider,
			"backend_kind": spec.BackendKind,
			"session_id":   sess.SessionID,
			"context_id":   sess.ContextID,
			"tainted":      true,
		}), nil

	case "browser_select", "browser_select_option":
		ref := normalizeRef(stringArg(args, "ref", "element"))
		val := stringArg(args, "value")
		if ref == "" {
			return nil, &jsonRPCError{Code: -32602, Message: "ref is required"}
		}
		h.mu.Lock()
		if ctxObj, ok := h.cloudContexts[sess.ContextID]; ok {
			ctxObj.TypedValues[ref] = val
		}
		h.mu.Unlock()
		return mcpJSONTextResult(map[string]any{
			"ok":           true,
			"action":       "select",
			"ref":          ref,
			"value":        val,
			"provider":     spec.Provider,
			"backend_kind": spec.BackendKind,
			"session_id":   sess.SessionID,
			"context_id":   sess.ContextID,
			"tainted":      true,
		}), nil

	case "browser_press", "browser_press_key":
		key := stringArg(args, "key")
		if key == "" {
			key = "Enter"
		}
		return mcpJSONTextResult(map[string]any{
			"ok":           true,
			"action":       "press",
			"key":          key,
			"provider":     spec.Provider,
			"backend_kind": spec.BackendKind,
			"session_id":   sess.SessionID,
			"context_id":   sess.ContextID,
			"tainted":      true,
		}), nil

	case "browser_extract":
		h.mu.RLock()
		liveSess, ok := h.cloudSessions[sess.SessionID]
		if !ok {
			h.mu.RUnlock()
			return nil, &jsonRPCError{Code: -32603, Message: "session no longer exists"}
		}
		ctxObj, ok := h.cloudContexts[liveSess.ContextID]
		if !ok {
			h.mu.RUnlock()
			return nil, &jsonRPCError{Code: -32603, Message: "context no longer exists"}
		}
		title, nodes := buildFixtureSnapshot(liveSess.URL, ctxObj.TypedValues, ctxObj.Authenticated)
		text := renderCompactTree(liveSess.URL, title, nodes)
		h.mu.RUnlock()
		return mcpJSONTextResult(map[string]any{
			"url":          sess.URL,
			"title":        title,
			"provider":     spec.Provider,
			"backend_kind": spec.BackendKind,
			"session_id":   sess.SessionID,
			"context_id":   sess.ContextID,
			"text":         text,
			"tainted":      true,
		}), nil

	case "browser_screenshot", "browser_take_screenshot":
		encoded := base64.StdEncoding.EncodeToString(h.pngFixture)
		return mcpImageResult(encoded, map[string]any{
			"url":          sess.URL,
			"provider":     spec.Provider,
			"backend_kind": spec.BackendKind,
			"session_id":   sess.SessionID,
			"context_id":   sess.ContextID,
			"mime_type":    "image/png",
			"bytes":        len(h.pngFixture),
			"on_demand":    true,
			"tainted":      true,
		}), nil

	default:
		return nil, &jsonRPCError{Code: -32602, Message: fmt.Sprintf("unknown %s tool: %s", spec.Provider, name)}
	}
}

func (h *Handler) resolveCloudSession(r *http.Request, spec cloudProviderSpec, args map[string]any) (CloudSession, error) {
	sid := stringArg(args, "session_id")
	if sid == "" {
		sid = strings.TrimSpace(r.Header.Get(headerMCPSessionID))
	}
	if sid != "" {
		h.mu.RLock()
		if sess, ok := h.cloudSessions[sid]; ok && sess.Provider == spec.Provider && sess.Status != "closed" {
			cp := *sess
			if ctxObj, exists := h.cloudContexts[cp.ContextID]; exists {
				cp.Authenticated = ctxObj.Authenticated
			}
			h.mu.RUnlock()
			return cp, nil
		}
		h.mu.RUnlock()
	}

	// Automatically provision a session (reusing any explicit context_id /
	// (bot_id, site_origin)) so callers can issue single-shot MCP tool calls.
	sess, _, err := h.createCloudSession(r, spec, args)
	return sess, err
}

func cloudWireTools(spec cloudProviderSpec) []wireMCPTool {
	createTool := "browserbase_session_create"
	statusTool := "browserbase_session_status"
	closeTool := "browserbase_session_close"
	liveViewTool := "browserbase_live_view"
	if spec.Provider == "kernel" {
		createTool = "kernel_browser_create"
		statusTool = "kernel_browser_status"
		closeTool = "kernel_browser_delete"
		liveViewTool = "kernel_live_view"
	}

	return []wireMCPTool{
		{
			Name:        createTool,
			Description: fmt.Sprintf("Create a managed %s stealth browser session with sticky proxy and persistent context.", spec.Provider),
			InputSchema: json.RawMessage(`{"type":"object","properties":{"context_id":{"type":"string"},"bot_id":{"type":"string"},"site_origin":{"type":"string"},"proxy_country":{"type":"string"},"proxy_region":{"type":"string"},"sticky_proxy":{"type":"boolean"},"persistent_context":{"type":"boolean"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        statusTool,
			Description: fmt.Sprintf("Inspect %s session, context authentication, proxy, and Live View metadata.", spec.Provider),
			InputSchema: json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string"},"context_id":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        closeTool,
			Description: fmt.Sprintf("Close an active %s browser session.", spec.Provider),
			InputSchema: json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        liveViewTool,
			Description: fmt.Sprintf("Mint a short-lived signed Live View URL for human sign-in takeover on %s.", spec.Provider),
			InputSchema: json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string"},"context_id":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "browser_navigate",
			Description: "Navigate the managed remote browser to a URL and return its accessibility snapshot.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"session_id":{"type":"string"},"context_id":{"type":"string"}},"required":["url"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_snapshot",
			Description: "Return a compact accessibility-tree snapshot with stable refs and sensitive fields masked.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"session_id":{"type":"string"},"context_id":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
		{
			Name:        "browser_click",
			Description: "Click an element by stable accessibility ref.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"session_id":{"type":"string"}},"required":["ref"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_type",
			Description: "Type text into an element ref (sensitive inputs are redacted).",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"text":{"type":"string"},"session_id":{"type":"string"}},"required":["ref","text"]}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: false, DestructiveHint: false, OpenWorldHint: true},
		},
		{
			Name:        "browser_screenshot",
			Description: "Capture an on-demand PNG screenshot fixture.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"session_id":{"type":"string"}}}`),
			Annotations: &wireToolAnnotations{ReadOnlyHint: true, DestructiveHint: false, OpenWorldHint: false},
		},
	}
}

func decodeOptionalJSONBody(r *http.Request, dst *map[string]any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return fmt.Errorf("failed to read request body")
	}
	if len(raw) > maxRequestBodyBytes {
		return fmt.Errorf("request body exceeds size limit")
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		*dst = map[string]any{}
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(trimmed), &m); err != nil {
		return fmt.Errorf("invalid JSON request body")
	}
	*dst = m
	return nil
}
