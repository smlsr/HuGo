package browsermcp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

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

type rpcDispatcher func(r *http.Request, req jsonRPCRequest) (resp jsonRPCResponse, sessionID string, hasResp bool)

func handleStreamableMCP(w http.ResponseWriter, r *http.Request, serverName string, onDelete func(sessionID string), dispatch rpcDispatcher) {
	switch r.Method {
	case http.MethodPost:
		handleJSONRPCBody(w, r, dispatch)
	case http.MethodGet:
		handleSSEStream(w, r, serverName)
	case http.MethodDelete:
		if sid := strings.TrimSpace(r.Header.Get(headerMCPSessionID)); sid != "" && onDelete != nil {
			onDelete(sid)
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

func handleJSONRPCBody(w http.ResponseWriter, r *http.Request, dispatch rpcDispatcher) {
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
			resp, sid, hasResp := dispatch(r, req)
			if sid != "" {
				sessionID = sid
			}
			if hasResp {
				responses = append(responses, resp)
			}
		}
		if sessionID != "" {
			w.Header().Set(headerMCPSessionID, sessionID)
		}
		if len(responses) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeRPCOutput(w, r, responses)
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

	resp, sessionID, hasResp := dispatch(r, req)
	if sessionID != "" {
		w.Header().Set(headerMCPSessionID, sessionID)
	}
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeRPCOutput(w, r, resp)
}

func writeRPCOutput(w http.ResponseWriter, r *http.Request, payload any) {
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
	return strings.Contains(accept, "text/event-stream") &&
		!strings.Contains(accept, "application/json") &&
		!strings.Contains(accept, "*/*")
}

func handleSSEStream(w http.ResponseWriter, r *http.Request, serverName string) {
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
	_, _ = fmt.Fprintf(w, ": %s stream connected\n\n", serverName)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	<-r.Context().Done()
}

func isNotification(id json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(id))
	return trimmed == "" || trimmed == "null"
}

func rpcError(id json.RawMessage, code int, msg string) jsonRPCResponse {
	return jsonRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &jsonRPCError{Code: code, Message: msg},
	}
}

func mcpInitializeResult(protocolVersion, serverName string, extra map[string]any) map[string]any {
	pv := strings.TrimSpace(protocolVersion)
	if pv == "" {
		pv = defaultProtocolVersion
	}
	serverInfo := map[string]any{
		"name":    serverName,
		"version": buildinfo.FullVersion(),
	}
	res := map[string]any{
		"protocolVersion": pv,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo": serverInfo,
	}
	for k, v := range extra {
		res[k] = v
	}
	return res
}

func mcpTextResult(text string, structured map[string]any) map[string]any {
	out := map[string]any{
		"content": []map[string]any{
			{
				"type": "text",
				"text": text,
			},
		},
		"isError": false,
	}
	if structured != nil {
		out["structuredContent"] = structured
	}
	return out
}

func mcpJSONTextResult(structured map[string]any) map[string]any {
	raw, err := json.Marshal(structured)
	if err != nil {
		raw = []byte("{}")
	}
	return mcpTextResult(string(raw), structured)
}

func mcpImageResult(base64PNG string, meta map[string]any) map[string]any {
	content := []map[string]any{
		{
			"type":     "image",
			"mimeType": "image/png",
			"data":     base64PNG,
		},
	}
	if meta != nil {
		if raw, err := json.Marshal(meta); err == nil {
			content = append(content, map[string]any{
				"type": "text",
				"text": string(raw),
			})
		}
	}
	out := map[string]any{
		"content": content,
		"isError": false,
	}
	if meta != nil {
		out["structuredContent"] = meta
	}
	return out
}

func checkOptionalAuth(w http.ResponseWriter, r *http.Request, realm string) bool {
	authMode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("auth")))
	if authMode == "" || authMode == "none" {
		return true
	}

	switch authMode {
	case "bearer":
		raw := strings.TrimSpace(r.Header.Get("Authorization"))
		parts := strings.SplitN(raw, " ", 2)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") && !isNegativeAuthValue(strings.TrimSpace(parts[1])) {
			return true
		}
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s"`, realm))
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error":   "unauthorized",
			"message": "valid bearer token required",
		})
		return false

	case "apikey":
		candidates := []string{
			r.Header.Get("X-BB-API-Key"),
			r.Header.Get("X-Kernel-API-Key"),
			r.Header.Get("X-Api-Key"),
		}
		if raw := strings.TrimSpace(r.Header.Get("Authorization")); raw != "" {
			if parts := strings.SplitN(raw, " ", 2); len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
				candidates = append(candidates, parts[1])
			}
		}
		for _, c := range candidates {
			if !isNegativeAuthValue(strings.TrimSpace(c)) {
				return true
			}
		}
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error":   "unauthorized",
			"message": "valid provider API key required",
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

func isNegativeAuthValue(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "", "invalid", "expired", "revoked", "bad":
		return true
	default:
		return false
	}
}

func hasAnySensitiveHeader(h http.Header) bool {
	for k := range h {
		if isSensitiveHeaderName(k) {
			return true
		}
	}
	return false
}

func isSensitiveHeaderName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	for _, needle := range []string{"auth", "key", "token", "secret", "cookie", "password", "credential", "x-bf-vk"} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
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

func stringArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := args[k]; ok {
			if s, ok := v.(string); ok {
				if trimmed := strings.TrimSpace(s); trimmed != "" {
					return trimmed
				}
			}
		}
	}
	return ""
}

func boolArg(args map[string]any, defaultVal bool, keys ...string) bool {
	for _, k := range keys {
		if v, ok := args[k]; ok {
			if b, ok := v.(bool); ok {
				return b
			}
		}
	}
	return defaultVal
}
