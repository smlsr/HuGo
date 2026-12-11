// Package mcp provides a deterministic streamable-HTTP MCP (Model Context
// Protocol) fixture server mounted at /fake/mcp in hugo-fakes. It exposes the
// canonical four fixture tools (echo, create_note, send_note, big_result), one
// resource and one prompt backed by pkg/ports/mcp/fake, plus ?auth=bearer and
// ?auth=oauth variants for transport and OAuth 2.1 integration tests.
package mcp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

const (
	defaultProtocolVersion = "2025-03-26"
	serverName             = "hugo-fake-mcp"
	authRealm              = "hugo-fake-mcp"
	defaultOAuthToken      = "hugo-fake-oauth-token"
	maxRequestBodyBytes    = 4 << 20 // 4 MiB
	headerSessionID        = "Mcp-Session-Id"
)

// Config customizes the fake MCP HTTP server. Zero values use fixture defaults.
type Config struct {
	// BearerToken optionally pins the single accepted token for ?auth=bearer.
	// When empty, any non-empty bearer token except explicit negative fixture
	// values ("invalid", "expired", "revoked") is accepted.
	BearerToken string

	// Session optionally injects a pre-built fake MCP session.
	// When nil, mcpfake.New() is created.
	Session *mcpfake.Session

	// MountPrefix is the external URL path prefix under which this handler is
	// mounted (for example "/fake/mcp" inside hugo-fakes). When empty, emitted
	// OAuth discovery and endpoint URLs are rooted at "/".
	MountPrefix string
}

// Handler serves the streamable-HTTP MCP fixture server and its OAuth 2.1
// discovery/token helpers. Safe for concurrent use.
type Handler struct {
	cfg     Config
	session *mcpfake.Session

	mu            sync.RWMutex
	sessions      map[string]time.Time
	oauthClients  map[string]oauthClient
	authCodes     map[string]oauthAuthCode
	accessTokens  map[string]oauthTokenRecord
	refreshTokens map[string]oauthTokenRecord
	revokedTokens map[string]struct{}
}

type oauthClient struct {
	ClientID                string   `json:"client_id"`
	ClientSecret            string   `json:"client_secret,omitempty"`
	ClientName              string   `json:"client_name,omitempty"`
	RedirectURIs            []string `json:"redirect_uris"`
	GrantTypes              []string `json:"grant_types"`
	ResponseTypes           []string `json:"response_types"`
	TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
}

type oauthAuthCode struct {
	Code                string
	ClientID            string
	RedirectURI         string
	CodeChallenge       string
	CodeChallengeMethod string
	Scope               string
	ExpiresAt           time.Time
}

type oauthTokenRecord struct {
	Token     string
	ClientID  string
	Scope     string
	ExpiresAt time.Time
}

// NewHandler returns an HTTP handler with default fixture configuration.
func NewHandler() *Handler {
	return NewHandlerWithConfig(Config{})
}

// NewHandlerWithConfig returns an HTTP handler configured by cfg.
func NewHandlerWithConfig(cfg Config) *Handler {
	sess := cfg.Session
	if sess == nil {
		sess = mcpfake.New()
	}
	cfg.MountPrefix = normalizeMountPrefix(cfg.MountPrefix)
	return &Handler{
		cfg:           cfg,
		session:       sess,
		sessions:      make(map[string]time.Time),
		oauthClients:  make(map[string]oauthClient),
		authCodes:     make(map[string]oauthAuthCode),
		accessTokens:  make(map[string]oauthTokenRecord),
		refreshTokens: make(map[string]oauthTokenRecord),
		revokedTokens: make(map[string]struct{}),
	}
}

func normalizeMountPrefix(prefix string) string {
	p := strings.TrimSpace(prefix)
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

// ServeHTTP dispatches MCP JSON-RPC 2.0 streamable HTTP traffic on "/" and
// OAuth 2.1 fixture metadata/endpoints under "/.well-known/*" and "/oauth/*".
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	path := h.normalizeRequestPath(r.URL.Path)

	switch path {
	case "/.well-known/oauth-protected-resource":
		h.serveProtectedResourceMetadata(w, r)
		return
	case "/.well-known/oauth-authorization-server", "/.well-known/openid-configuration":
		h.serveAuthServerMetadata(w, r)
		return
	case "/oauth/register":
		h.serveOAuthRegister(w, r)
		return
	case "/oauth/authorize":
		h.serveOAuthAuthorize(w, r)
		return
	case "/oauth/token":
		h.serveOAuthToken(w, r)
		return
	case "/oauth/revoke":
		h.serveOAuthRevoke(w, r)
		return
	case "/":
		h.serveMCP(w, r)
		return
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "not_found",
			"message": "unknown MCP fixture path",
		})
	}
}

func (h *Handler) normalizeRequestPath(raw string) string {
	path := raw
	if path == "" {
		return "/"
	}

	// RFC 8414 / RFC 9728 path-inserted well-known discovery forms (including
	// optional trailing "/" for root-mounted endpoints):
	//   /.well-known/<kind>[/]
	//   /.well-known/<kind>/fake/mcp[/]
	//   /.well-known/<kind><MountPrefix>[/]
	trimmed := strings.TrimRight(path, "/")
	for _, wk := range []string{
		"/.well-known/oauth-protected-resource",
		"/.well-known/oauth-authorization-server",
		"/.well-known/openid-configuration",
	} {
		if trimmed == wk {
			return wk
		}
		if h.cfg.MountPrefix != "" && trimmed == wk+h.cfg.MountPrefix {
			return wk
		}
		if trimmed == wk+"/fake/mcp" {
			return wk
		}
	}

	// Strip configured MountPrefix or fallback /fake/mcp prefix when mounted
	// directly without an outer http.StripPrefix wrapper.
	for _, prefix := range []string{h.cfg.MountPrefix, "/fake/mcp"} {
		if prefix == "" {
			continue
		}
		if path == prefix {
			return "/"
		}
		if strings.HasPrefix(path, prefix+"/") {
			sub := strings.TrimPrefix(path, prefix)
			subTrimmed := strings.TrimRight(sub, "/")
			switch subTrimmed {
			case "/.well-known/oauth-protected-resource",
				"/.well-known/oauth-authorization-server",
				"/.well-known/openid-configuration":
				return subTrimmed
			}
			return sub
		}
	}

	return path
}

func (h *Handler) serveMCP(w http.ResponseWriter, r *http.Request) {
	if !h.authorize(w, r) {
		return
	}

	switch r.Method {
	case http.MethodPost:
		h.handleJSONRPC(w, r)
	case http.MethodGet:
		h.handleSSEStream(w, r)
	case http.MethodDelete:
		if sid := strings.TrimSpace(r.Header.Get(headerSessionID)); sid != "" {
			h.mu.Lock()
			delete(h.sessions, sid)
			h.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.Header().Set("Allow", "POST, GET, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error":   "method_not_allowed",
			"message": "MCP endpoint supports POST, GET, and DELETE",
		})
	}
}

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request) bool {
	authMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("auth")))
	if authMode == "" || authMode == "none" {
		return true
	}

	token, provided := extractBearerToken(r.Header.Get("Authorization"))

	switch authMode {
	case "bearer":
		if h.isValidBearerToken(token) {
			return true
		}
		www := fmt.Sprintf(`Bearer realm="%s"`, authRealm)
		if provided {
			www += `, error="invalid_token"`
		}
		w.Header().Set("WWW-Authenticate", www)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error":   "unauthorized",
			"message": "valid bearer token required",
		})
		return false

	case "oauth":
		if h.isValidOAuthToken(token) {
			return true
		}
		metaURL := h.externalBaseURL(r) + "/.well-known/oauth-protected-resource"
		www := fmt.Sprintf(`Bearer realm="%s", resource_metadata="%s"`, authRealm, metaURL)
		if provided {
			www += `, error="invalid_token"`
		}
		w.Header().Set("WWW-Authenticate", www)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error":   "unauthorized",
			"message": "valid OAuth bearer token required",
		})
		return false

	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"error":   "invalid_auth_mode",
			"message": fmt.Sprintf("unsupported auth mode %q", authMode),
		})
		return false
	}
}

func extractBearerToken(headerVal string) (token string, provided bool) {
	v := strings.TrimSpace(headerVal)
	if v == "" {
		return "", false
	}
	parts := strings.SplitN(v, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", true
	}
	return strings.TrimSpace(parts[1]), true
}

func isNegativeFixtureToken(token string) bool {
	switch strings.ToLower(token) {
	case "", "invalid", "expired", "revoked", "bad":
		return true
	default:
		return false
	}
}

func (h *Handler) isValidBearerToken(token string) bool {
	if token == "" {
		return false
	}
	if h.cfg.BearerToken != "" {
		return token == h.cfg.BearerToken
	}
	return !isNegativeFixtureToken(token)
}

func (h *Handler) isValidOAuthToken(token string) bool {
	if isNegativeFixtureToken(token) {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()

	if _, revoked := h.revokedTokens[token]; revoked {
		return false
	}
	if rec, ok := h.accessTokens[token]; ok {
		return time.Now().UTC().Before(rec.ExpiresAt)
	}
	return token == defaultOAuthToken || strings.HasPrefix(token, "oauth-valid-")
}

type jsonRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (h *Handler) handleJSONRPC(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > maxRequestBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: -32600, Message: "request body exceeds size limit"},
		})
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: -32700, Message: "empty JSON-RPC payload"},
		})
		return
	}

	// Support JSON-RPC batch arrays as well as single request objects.
	if strings.HasPrefix(trimmed, "[") {
		var batch []jsonRPCRequest
		if err := json.Unmarshal([]byte(trimmed), &batch); err != nil || len(batch) == 0 {
			writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32700, Message: "invalid JSON-RPC batch"},
			})
			return
		}
		var responses []jsonRPCResponse
		var sessionID string
		for _, req := range batch {
			resp, sid, hasResp := h.dispatchRPC(r, req)
			if sid != "" {
				sessionID = sid
			}
			if hasResp {
				responses = append(responses, resp)
			}
		}
		if sessionID != "" {
			w.Header().Set(headerSessionID, sessionID)
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		h.writeRPCOutput(w, r, responses)
		return
	}

	var req jsonRPCRequest
	if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
		writeJSON(w, http.StatusBadRequest, jsonRPCResponse{
			JSONRPC: "2.0",
			Error:   &jsonRPCError{Code: -32700, Message: "parse error: invalid JSON"},
		})
		return
	}

	resp, sessionID, hasResp := h.dispatchRPC(r, req)
	if sessionID != "" {
		w.Header().Set(headerSessionID, sessionID)
	}
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	h.writeRPCOutput(w, r, resp)
}

func (h *Handler) writeRPCOutput(w http.ResponseWriter, r *http.Request, payload any) {
	if wantsSSE(r) {
		raw, err := json.Marshal(payload)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, jsonRPCResponse{
				JSONRPC: "2.0",
				Error:   &jsonRPCError{Code: -32603, Message: "failed to encode SSE payload"},
			})
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", raw)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		return
	}

	writeJSON(w, http.StatusOK, payload)
}

func wantsSSE(r *http.Request) bool {
	if strings.EqualFold(r.URL.Query().Get("stream"), "sse") {
		return true
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/event-stream") && !strings.Contains(accept, "application/json") && !strings.Contains(accept, "*/*")
}

func (h *Handler) handleSSEStream(w http.ResponseWriter, r *http.Request) {
	accept := strings.ToLower(r.Header.Get("Accept"))
	if !strings.Contains(accept, "text/event-stream") {
		w.Header().Set("Allow", "POST, GET, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error":   "method_not_allowed",
			"message": "GET requires Accept: text/event-stream",
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": hugo-fake-mcp stream connected\n\n")
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	<-r.Context().Done()
}

func isNotification(id json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(id))
	return trimmed == "" || trimmed == "null"
}

func (h *Handler) dispatchRPC(r *http.Request, req jsonRPCRequest) (resp jsonRPCResponse, sessionID string, hasResp bool) {
	if req.JSONRPC != "2.0" || req.Method == "" {
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &jsonRPCError{Code: -32600, Message: "invalid JSON-RPC 2.0 request"},
		}, "", true
	}

	// Notifications do not expect a JSON-RPC response body.
	if req.Method == "notifications/initialized" || (strings.HasPrefix(req.Method, "notifications/") && isNotification(req.ID)) {
		return jsonRPCResponse{}, "", false
	}

	ctx := r.Context()

	switch req.Method {
	case "initialize":
		var params struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 {
			_ = json.Unmarshal(req.Params, &params)
		}
		protoVer := strings.TrimSpace(params.ProtocolVersion)
		if protoVer == "" {
			protoVer = defaultProtocolVersion
		}
		sid := "mcp-sess-" + randomHex(12)
		h.mu.Lock()
		h.sessions[sid] = time.Now().UTC()
		h.mu.Unlock()

		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protoVer,
				"capabilities": map[string]any{
					"tools":     map[string]any{"listChanged": false},
					"resources": map[string]any{"subscribe": false, "listChanged": false},
					"prompts":   map[string]any{"listChanged": false},
				},
				"serverInfo": map[string]any{
					"name":    serverName,
					"version": buildinfo.FullVersion(),
				},
			},
		}, sid, true

	case "ping":
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, "", true

	case "tools/list":
		tools, err := h.session.Tools(ctx)
		if err != nil {
			return rpcError(req.ID, -32603, err.Error()), "", true
		}
		wireTools := make([]wireMCPTool, len(tools))
		for i, t := range tools {
			wireTools[i] = toWireTool(t)
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": wireTools},
		}, "", true

	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return rpcError(req.ID, -32602, "invalid params: tool name is required"), "", true
		}
		res, err := h.session.Call(ctx, params.Name, params.Arguments)
		if err != nil {
			if errors.Is(err, ports.ErrUnknownTool) {
				return rpcError(req.ID, -32602, err.Error()), "", true
			}
			return rpcError(req.ID, -32603, err.Error()), "", true
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}, "", true

	case "resources/list":
		resources, err := h.session.Resources(ctx)
		if err != nil {
			return rpcError(req.ID, -32603, err.Error()), "", true
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"resources": resources},
		}, "", true

	case "resources/read":
		var params struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.URI) == "" {
			return rpcError(req.ID, -32602, "invalid params: resource uri is required"), "", true
		}
		contents, err := h.session.ReadResource(ctx, params.URI)
		if err != nil {
			if errors.Is(err, ports.ErrUnknownResource) {
				return rpcError(req.ID, -32002, err.Error()), "", true
			}
			return rpcError(req.ID, -32603, err.Error()), "", true
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"contents": contents},
		}, "", true

	case "prompts/list":
		prompts, err := h.session.Prompts(ctx)
		if err != nil {
			return rpcError(req.ID, -32603, err.Error()), "", true
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"prompts": prompts},
		}, "", true

	case "prompts/get":
		var params struct {
			Name      string            `json:"name"`
			Arguments map[string]string `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			return rpcError(req.ID, -32602, "invalid params: prompt name is required"), "", true
		}
		if params.Name != mcpfake.DefaultPromptName {
			return rpcError(req.ID, -32602, fmt.Sprintf("unknown prompt: %s", params.Name)), "", true
		}
		topic := strings.TrimSpace(params.Arguments["topic"])
		notesCount := len(h.session.Notes())
		text := fmt.Sprintf("Summarize the %d note(s) stored in the HUGO MCP fixture server.", notesCount)
		if topic != "" {
			text = fmt.Sprintf("Summarize the %d note(s) about %q stored in the HUGO MCP fixture server.", notesCount, topic)
		}
		return jsonRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"description": "Summarizes notes stored in the fixture MCP server.",
				"messages": []map[string]any{
					{
						"role": "user",
						"content": map[string]any{
							"type": "text",
							"text": text,
						},
					},
				},
			},
		}, "", true

	default:
		return rpcError(req.ID, -32601, fmt.Sprintf("method not found: %s", req.Method)), "", true
	}
}

type wireToolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint"`
	DestructiveHint bool   `json:"destructiveHint"`
	IdempotentHint  bool   `json:"idempotentHint"`
	OpenWorldHint   bool   `json:"openWorldHint"`
}

type wireMCPTool struct {
	Name        string               `json:"name"`
	Title       string               `json:"title,omitempty"`
	Description string               `json:"description,omitempty"`
	InputSchema json.RawMessage      `json:"inputSchema,omitempty"`
	Annotations *wireToolAnnotations `json:"annotations,omitempty"`
}

func toWireTool(t ports.MCPTool) wireMCPTool {
	wt := wireMCPTool{
		Name:        t.Name,
		Title:       t.Title,
		Description: t.Description,
		InputSchema: t.InputSchema,
	}
	if t.Annotations != nil {
		wt.Annotations = &wireToolAnnotations{
			Title:           t.Annotations.Title,
			ReadOnlyHint:    t.Annotations.ReadOnlyHint,
			DestructiveHint: t.Annotations.IsDestructive(),
			IdempotentHint:  t.Annotations.IdempotentHint,
			OpenWorldHint:   t.Annotations.IsOpenWorld(),
		}
	}
	return wt
}

func rpcError(id json.RawMessage, code int, msg string) jsonRPCResponse {
	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &jsonRPCError{Code: code, Message: msg},
	}
}

// --- OAuth 2.1 fixture endpoints (RFC 9728, RFC 8414, RFC 7591, PKCE S256) ---

func (h *Handler) serveProtectedResourceMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	base := h.externalBaseURL(r)
	resource := base + "?auth=oauth"
	if h.cfg.MountPrefix == "" {
		resource = base + "/?auth=oauth"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 resource,
		"authorization_servers":    []string{base},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         []string{"mcp:tools", "mcp:resources", "mcp:prompts"},
	})
}

func (h *Handler) serveAuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	base := h.externalBaseURL(r)
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                base,
		"authorization_endpoint":                base + "/oauth/authorize",
		"token_endpoint":                        base + "/oauth/token",
		"registration_endpoint":                 base + "/oauth/register",
		"revocation_endpoint":                   base + "/oauth/revoke",
		"response_types_supported":              []string{"code"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":      []string{"S256"},
		"token_endpoint_auth_methods_supported": []string{"none", "client_secret_post"},
		"scopes_supported":                      []string{"mcp:tools", "mcp:resources", "mcp:prompts"},
	})
}

func (h *Handler) serveOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	var req struct {
		ClientName              string   `json:"client_name"`
		RedirectURIs            []string `json:"redirect_uris"`
		GrantTypes              []string `json:"grant_types"`
		ResponseTypes           []string `json:"response_types"`
		TokenEndpointAuthMethod string   `json:"token_endpoint_auth_method"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64*1024)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_client_metadata"})
		return
	}
	if len(req.RedirectURIs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_redirect_uri"})
		return
	}
	if len(req.GrantTypes) == 0 {
		req.GrantTypes = []string{"authorization_code", "refresh_token"}
	}
	if len(req.ResponseTypes) == 0 {
		req.ResponseTypes = []string{"code"}
	}
	if req.TokenEndpointAuthMethod == "" {
		req.TokenEndpointAuthMethod = "none"
	}

	client := oauthClient{
		ClientID:                "mcp-client-" + randomHex(8),
		ClientName:              req.ClientName,
		RedirectURIs:            req.RedirectURIs,
		GrantTypes:              req.GrantTypes,
		ResponseTypes:           req.ResponseTypes,
		TokenEndpointAuthMethod: req.TokenEndpointAuthMethod,
	}
	if client.TokenEndpointAuthMethod != "none" {
		client.ClientSecret = "mcp-secret-" + randomHex(12)
	}

	h.mu.Lock()
	h.oauthClients[client.ClientID] = client
	h.mu.Unlock()

	writeJSON(w, http.StatusCreated, client)
}

func (h *Handler) serveOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	q := r.URL.Query()
	clientID := strings.TrimSpace(q.Get("client_id"))
	redirectURI := strings.TrimSpace(q.Get("redirect_uri"))
	responseType := strings.TrimSpace(q.Get("response_type"))
	codeChallenge := strings.TrimSpace(q.Get("code_challenge"))
	codeChallengeMethod := strings.TrimSpace(q.Get("code_challenge_method"))
	state := q.Get("state")
	scope := strings.TrimSpace(q.Get("scope"))
	if scope == "" {
		scope = "mcp:tools mcp:resources mcp:prompts"
	}

	if clientID == "" || redirectURI == "" || responseType != "code" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	if codeChallenge == "" || codeChallengeMethod != "S256" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request", "error_description": "PKCE S256 required"})
		return
	}
	parsedRedirect, err := url.Parse(redirectURI)
	if err != nil || (parsedRedirect.Scheme != "http" && parsedRedirect.Scheme != "https") || parsedRedirect.Host == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_redirect_uri"})
		return
	}

	h.mu.Lock()
	if client, ok := h.oauthClients[clientID]; ok {
		matched := false
		for _, allowed := range client.RedirectURIs {
			if allowed == redirectURI {
				matched = true
				break
			}
		}
		if !matched {
			h.mu.Unlock()
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_redirect_uri"})
			return
		}
	}
	code := "mcp-code-" + randomHex(12)
	h.authCodes[code] = oauthAuthCode{
		Code:                code,
		ClientID:            clientID,
		RedirectURI:         redirectURI,
		CodeChallenge:       codeChallenge,
		CodeChallengeMethod: codeChallengeMethod,
		Scope:               scope,
		ExpiresAt:           time.Now().UTC().Add(5 * time.Minute),
	}
	h.mu.Unlock()

	rq := parsedRedirect.Query()
	rq.Set("code", code)
	if state != "" {
		rq.Set("state", state)
	}
	parsedRedirect.RawQuery = rq.Encode()

	w.Header().Set("Location", parsedRedirect.String())
	w.WriteHeader(http.StatusFound)
}

func (h *Handler) serveOAuthToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}

	grantType := strings.TrimSpace(r.FormValue("grant_type"))
	switch grantType {
	case "authorization_code":
		code := strings.TrimSpace(r.FormValue("code"))
		clientID := strings.TrimSpace(r.FormValue("client_id"))
		redirectURI := strings.TrimSpace(r.FormValue("redirect_uri"))
		codeVerifier := strings.TrimSpace(r.FormValue("code_verifier"))

		h.mu.Lock()
		rec, ok := h.authCodes[code]
		if ok {
			delete(h.authCodes, code)
		}
		h.mu.Unlock()

		if !ok || time.Now().UTC().After(rec.ExpiresAt) || rec.ClientID != clientID || rec.RedirectURI != redirectURI {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		if !verifyPKCES256(codeVerifier, rec.CodeChallenge) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant", "error_description": "PKCE verification failed"})
			return
		}
		h.issueOAuthTokens(w, rec.ClientID, rec.Scope)

	case "refresh_token":
		rt := strings.TrimSpace(r.FormValue("refresh_token"))
		h.mu.Lock()
		_, revoked := h.revokedTokens[rt]
		rec, ok := h.refreshTokens[rt]
		if ok && !revoked {
			delete(h.refreshTokens, rt)
		}
		h.mu.Unlock()

		if !ok || revoked || time.Now().UTC().After(rec.ExpiresAt) {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_grant"})
			return
		}
		h.issueOAuthTokens(w, rec.ClientID, rec.Scope)

	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "unsupported_grant_type"})
	}
}

func (h *Handler) issueOAuthTokens(w http.ResponseWriter, clientID, scope string) {
	now := time.Now().UTC()
	accessToken := "oauth-at-" + randomHex(16)
	refreshToken := "oauth-rt-" + randomHex(16)

	h.mu.Lock()
	h.accessTokens[accessToken] = oauthTokenRecord{
		Token:     accessToken,
		ClientID:  clientID,
		Scope:     scope,
		ExpiresAt: now.Add(time.Hour),
	}
	h.refreshTokens[refreshToken] = oauthTokenRecord{
		Token:     refreshToken,
		ClientID:  clientID,
		Scope:     scope,
		ExpiresAt: now.Add(24 * time.Hour),
	}
	h.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  accessToken,
		"token_type":    "Bearer",
		"expires_in":    3600,
		"refresh_token": refreshToken,
		"scope":         scope,
	})
}

func (h *Handler) serveOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
		return
	}
	if err := r.ParseForm(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
		return
	}
	token := strings.TrimSpace(r.FormValue("token"))
	if token != "" {
		h.mu.Lock()
		h.revokedTokens[token] = struct{}{}
		delete(h.accessTokens, token)
		delete(h.refreshTokens, token)
		h.mu.Unlock()
	}
	w.WriteHeader(http.StatusOK)
}

func verifyPKCES256(verifier, challenge string) bool {
	if verifier == "" || challenge == "" {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	computed := base64.RawURLEncoding.EncodeToString(sum[:])
	return computed == challenge
}

func (h *Handler) externalBaseURL(r *http.Request) string {
	scheme := "http"
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = strings.Split(proto, ",")[0]
	} else if r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host == "" {
		host = r.Host
	}
	if host == "" {
		host = "hugo.localtest.me"
	}
	return fmt.Sprintf("%s://%s%s", scheme, host, h.cfg.MountPrefix)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "failed to encode JSON response", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
