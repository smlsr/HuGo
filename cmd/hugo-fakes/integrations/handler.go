// Package integrations implements deterministic, zero-network offline doubles
// for all 20 HuGo baked-in default integrations mounted at /fake/integrations/{id}.
// Payloads are loaded exclusively from fixtures/data/integrations/top20/*.json.
package integrations

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/buildinfo"
)

const (
	// ProtocolVersion is the MCP Streamable HTTP JSON-RPC protocol version served.
	ProtocolVersion = "2025-03-26"

	maxRequestBodyBytes = 4 << 20 // 4 MiB
)

// CanonicalTop20IDs lists all 20 baked-in integration connector IDs in rank order.
var CanonicalTop20IDs = []string{
	"mail",
	"web",
	"calendar",
	"slack",
	"teams",
	"github",
	"jira",
	"confluence",
	"linear",
	"notion",
	"google-workspace",
	"microsoft-365",
	"crm",
	"zendesk",
	"stripe",
	"meetings",
	"discord",
	"cloud-storage",
	"vault-mfa",
	"research-news",
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

// ToolAnnotations represents explicit MCP tool safety hints in fixture JSON.
type ToolAnnotations struct {
	ReadOnlyHint    *bool `json:"readOnlyHint"`
	DestructiveHint *bool `json:"destructiveHint"`
	OpenWorldHint   *bool `json:"openWorldHint"`
	IdempotentHint  *bool `json:"idempotentHint"`
}

// ToolFixture describes one deterministic tool advertised by a fake integration.
type ToolFixture struct {
	Name          string          `json:"name"`
	Title         string          `json:"title"`
	Description   string          `json:"description"`
	InputSchema   map[string]any  `json:"inputSchema"`
	Annotations   ToolAnnotations `json:"annotations"`
	PolicyDefault string          `json:"policy_default"`
	SampleResult  map[string]any  `json:"sample_result"`
}

// ConnectorFixture is the deterministic offline fixture loaded from
// fixtures/data/integrations/top20/<id>.json.
type ConnectorFixture struct {
	ID              string         `json:"id"`
	Rank            int            `json:"rank"`
	DisplayName     string         `json:"display_name"`
	VendorName      string         `json:"vendor_name"`
	Category        string         `json:"category"`
	AuthMethod      string         `json:"auth_method"`
	ProtocolVersion string         `json:"protocol_version"`
	Status          string         `json:"status"`
	SampleData      map[string]any `json:"sample_data"`
	Tools           []ToolFixture  `json:"tools"`
}

// Handler serves deterministic offline REST and MCP Streamable-HTTP responses
// for all 20 baked-in Top-20 integrations under /fake/integrations/{id}.
type Handler struct {
	ordered  []ConnectorFixture
	byID     map[string]ConnectorFixture
	mu       sync.RWMutex
	sessions map[string]string // sessionID -> connectorID
}

// NewHandlerFromDir loads all 20 connector fixtures from dir/integrations/top20,
// dir/top20, or dir directly, validating canonical coverage and schema integrity.
func NewHandlerFromDir(dir string) (*Handler, error) {
	candidates := []string{
		filepath.Join(dir, "integrations", "top20"),
		filepath.Join(dir, "top20"),
		dir,
	}
	var resolved string
	for _, cand := range candidates {
		info, err := os.Stat(cand)
		if err == nil && info.IsDir() {
			if _, err := os.Stat(filepath.Join(cand, "stripe.json")); err == nil {
				resolved = cand
				break
			}
		}
	}
	if resolved == "" {
		return nil, fmt.Errorf("fake integrations: fixtures directory %q missing integrations/top20/*.json", dir)
	}
	root, err := os.OpenRoot(resolved)
	if err != nil {
		return nil, fmt.Errorf("fake integrations: open root %q: %w", resolved, err)
	}
	defer func() { _ = root.Close() }()
	return NewHandlerFromFS(root.FS())
}

// NewHandlerFromFS loads and validates all 20 Top-20 JSON fixtures from fsys.
func NewHandlerFromFS(fsys fs.FS) (*Handler, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("fake integrations: read dir: %w", err)
	}

	ordered := make([]ConnectorFixture, 0, len(CanonicalTop20IDs))
	byID := make(map[string]ConnectorFixture, len(CanonicalTop20IDs))
	seenRanks := make(map[int]string, len(CanonicalTop20IDs))

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			return nil, fmt.Errorf("fake integrations: read %s: %w", entry.Name(), err)
		}
		if strings.Contains(strings.ToLower(string(raw)), "human"+"ify") {
			return nil, fmt.Errorf("fake integrations: %s contains forbidden legacy branding", entry.Name())
		}
		var fx ConnectorFixture
		if err := json.Unmarshal(raw, &fx); err != nil {
			return nil, fmt.Errorf("fake integrations: parse %s: %w", entry.Name(), err)
		}
		if err := validateFixture(fx, entry.Name()); err != nil {
			return nil, err
		}
		if _, dup := byID[fx.ID]; dup {
			return nil, fmt.Errorf("fake integrations: duplicate fixture id %q", fx.ID)
		}
		if prev, dup := seenRanks[fx.Rank]; dup {
			return nil, fmt.Errorf("fake integrations: duplicate rank %d (%s, %s)", fx.Rank, prev, fx.ID)
		}
		seenRanks[fx.Rank] = fx.ID
		byID[fx.ID] = fx
		ordered = append(ordered, fx)
	}

	for _, id := range CanonicalTop20IDs {
		if _, ok := byID[id]; !ok {
			return nil, fmt.Errorf("fake integrations: missing canonical Top-20 fixture %q", id)
		}
	}
	if len(ordered) != len(CanonicalTop20IDs) {
		return nil, fmt.Errorf("fake integrations: loaded %d fixtures, want %d", len(ordered), len(CanonicalTop20IDs))
	}

	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].Rank < ordered[j].Rank
	})

	return &Handler{
		ordered:  ordered,
		byID:     byID,
		sessions: make(map[string]string),
	}, nil
}

func validateFixture(fx ConnectorFixture, fileName string) error {
	if !idPattern.MatchString(fx.ID) {
		return fmt.Errorf("fake integrations: %s invalid id %q", fileName, fx.ID)
	}
	if fileName != fx.ID+".json" {
		return fmt.Errorf("fake integrations: filename %q must match id %q", fileName, fx.ID+".json")
	}
	if fx.Rank < 1 || fx.Rank > len(CanonicalTop20IDs) {
		return fmt.Errorf("fake integrations: %s rank %d out of range", fileName, fx.Rank)
	}
	if strings.TrimSpace(fx.DisplayName) == "" || strings.TrimSpace(fx.VendorName) == "" || strings.TrimSpace(fx.Category) == "" {
		return fmt.Errorf("fake integrations: %s missing display_name, vendor_name, or category", fileName)
	}
	if len(fx.Tools) == 0 {
		return fmt.Errorf("fake integrations: %s must declare at least one tool", fileName)
	}
	for _, t := range fx.Tools {
		if strings.TrimSpace(t.Name) == "" || strings.TrimSpace(t.Description) == "" {
			return fmt.Errorf("fake integrations: %s tool missing name or description", fileName)
		}
		if t.Annotations.ReadOnlyHint == nil ||
			t.Annotations.DestructiveHint == nil ||
			t.Annotations.OpenWorldHint == nil ||
			t.Annotations.IdempotentHint == nil {
			return fmt.Errorf("fake integrations: %s tool %q missing explicit annotations", fileName, t.Name)
		}
	}
	return nil
}

// ServeHTTP dispatches /fake/integrations (after http.StripPrefix) requests.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	clean := strings.TrimPrefix(r.URL.Path, "/")
	clean = strings.TrimSuffix(clean, "/")

	if clean == "" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
			return
		}
		h.serveIndex(w)
		return
	}

	if strings.Contains(clean, "..") || strings.Contains(clean, "\\") {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}

	parts := strings.Split(clean, "/")
	id := parts[0]
	if !idPattern.MatchString(id) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}
	fx, ok := h.byID[id]
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found", "connector": id})
		return
	}

	if handled := h.maybeInjectFault(w, r); handled {
		return
	}
	if handled := h.maybeEnforceAuth(w, r, fx); handled {
		return
	}

	sub := ""
	if len(parts) == 2 {
		sub = parts[1]
	} else if len(parts) > 2 {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not_found"})
		return
	}

	switch {
	case sub == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		h.serveConnector(w, fx)
	case sub == "healthz" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		writeJSON(w, http.StatusOK, map[string]any{
			"status":    "ok",
			"connector": fx.ID,
			"offline":   true,
		})
	case sub == "tools" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		writeJSON(w, http.StatusOK, map[string]any{
			"connector": fx.ID,
			"tools":     fx.Tools,
		})
	case (sub == "" || sub == "mcp") && r.Method == http.MethodPost:
		h.serveMCPJSONRPC(w, r, fx)
	case (sub == "" || sub == "mcp") && r.Method == http.MethodDelete:
		sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		if sid != "" {
			h.mu.Lock()
			delete(h.sessions, sid)
			h.mu.Unlock()
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method_not_allowed"})
	}
}

func (h *Handler) serveIndex(w http.ResponseWriter) {
	type summary struct {
		ID          string `json:"id"`
		Rank        int    `json:"rank"`
		DisplayName string `json:"display_name"`
		VendorName  string `json:"vendor_name"`
		Category    string `json:"category"`
		AuthMethod  string `json:"auth_method"`
		Endpoint    string `json:"endpoint"`
		ToolCount   int    `json:"tool_count"`
	}
	items := make([]summary, len(h.ordered))
	for i, fx := range h.ordered {
		items[i] = summary{
			ID:          fx.ID,
			Rank:        fx.Rank,
			DisplayName: fx.DisplayName,
			VendorName:  fx.VendorName,
			Category:    fx.Category,
			AuthMethod:  fx.AuthMethod,
			Endpoint:    "/fake/integrations/" + fx.ID,
			ToolCount:   len(fx.Tools),
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"offline":      true,
		"count":        len(items),
		"integrations": items,
	})
}

func (h *Handler) serveConnector(w http.ResponseWriter, fx ConnectorFixture) {
	writeJSON(w, http.StatusOK, map[string]any{
		"id":               fx.ID,
		"rank":             fx.Rank,
		"display_name":     fx.DisplayName,
		"vendor_name":      fx.VendorName,
		"category":         fx.Category,
		"auth_method":      fx.AuthMethod,
		"protocol_version": ProtocolVersion,
		"status":           fx.Status,
		"offline":          true,
		"sample_data":      fx.SampleData,
		"tools":            fx.Tools,
	})
}

func (h *Handler) maybeInjectFault(w http.ResponseWriter, r *http.Request) bool {
	switch strings.TrimSpace(r.URL.Query().Get("fault")) {
	case "429":
		w.Header().Set("Retry-After", "1")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error":   "rate_limited",
			"offline": true,
		})
		return true
	case "503":
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"error":   "service_unavailable",
			"offline": true,
		})
		return true
	default:
		return false
	}
}

func (h *Handler) maybeEnforceAuth(w http.ResponseWriter, r *http.Request, fx ConnectorFixture) bool {
	mode := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("auth")))
	if mode == "" {
		return false
	}
	var token string
	switch mode {
	case "bearer", "oauth":
		raw := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(strings.ToLower(raw), "bearer ") {
			w.Header().Set("WWW-Authenticate", `Bearer realm="hugo-fake-integrations"`)
			writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "connector": fx.ID})
			return true
		}
		token = strings.TrimSpace(raw[len("bearer "):])
	case "api_key":
		token = strings.TrimSpace(r.Header.Get("X-Api-Key"))
		if token == "" {
			raw := strings.TrimSpace(r.Header.Get("Authorization"))
			if sp := strings.IndexByte(raw, ' '); sp > 0 {
				token = strings.TrimSpace(raw[sp+1:])
			}
		}
	default:
		return false
	}
	lower := strings.ToLower(token)
	if token == "" || lower == "invalid" || lower == "expired" || lower == "revoked" || lower == "bad" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "unauthorized", "connector": fx.ID})
		return true
	}
	return false
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (h *Handler) serveMCPJSONRPC(w http.ResponseWriter, r *http.Request, fx ConnectorFixture) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > maxRequestBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32600, Message: "request body exceeds maximum size"},
		})
		return
	}

	var req rpcRequest
	if err := json.Unmarshal(body, &req); err != nil || req.JSONRPC != "2.0" || strings.TrimSpace(req.Method) == "" {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32600, Message: "invalid JSON-RPC 2.0 request"},
		})
		return
	}

	if req.Method == "notifications/initialized" || len(req.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	var resp rpcResponse
	resp.JSONRPC = "2.0"
	resp.ID = req.ID

	switch req.Method {
	case "initialize":
		sid := newSessionID(fx.ID)
		h.mu.Lock()
		h.sessions[sid] = fx.ID
		h.mu.Unlock()
		w.Header().Set("Mcp-Session-Id", sid)
		resp.Result = map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
			"serverInfo": map[string]any{
				"name":    "hugo-fake-integration-" + fx.ID,
				"version": buildinfo.FullVersion(),
			},
		}
	case "ping":
		resp.Result = map[string]any{}
	case "tools/list":
		tools := make([]map[string]any, len(fx.Tools))
		for i, t := range fx.Tools {
			tools[i] = map[string]any{
				"name":        t.Name,
				"title":       t.Title,
				"description": t.Description,
				"inputSchema": t.InputSchema,
				"annotations": t.Annotations,
			}
		}
		resp.Result = map[string]any{"tools": tools}
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.Name) == "" {
			resp.Error = &rpcError{Code: -32602, Message: "invalid tools/call params"}
			break
		}
		tool, found := findTool(fx, params.Name)
		if !found {
			resp.Error = &rpcError{Code: -32602, Message: fmt.Sprintf("unknown tool %q for connector %q", params.Name, fx.ID)}
			break
		}
		payload := map[string]any{
			"connector":      fx.ID,
			"tool":           tool.Name,
			"offline":        true,
			"policy_default": tool.PolicyDefault,
			"result":         tool.SampleResult,
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			resp.Error = &rpcError{Code: -32603, Message: "failed to encode fixture result"}
			break
		}
		resp.Result = map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": string(encoded)},
			},
			"structuredContent": payload,
			"isError":           false,
		}
	default:
		resp.Error = &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)}
	}

	if wantsSSE(r) {
		writeSSE(w, resp)
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func findTool(fx ConnectorFixture, name string) (ToolFixture, bool) {
	for _, t := range fx.Tools {
		if t.Name == name {
			return t, true
		}
	}
	return ToolFixture{}, false
}

func wantsSSE(r *http.Request) bool {
	if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("stream")), "sse") {
		return true
	}
	accept := strings.ToLower(r.Header.Get("Accept"))
	return strings.Contains(accept, "text/event-stream") && !strings.Contains(accept, "application/json")
}

func writeSSE(w http.ResponseWriter, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "encode_failed"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	_, _ = fmt.Fprintf(w, "event: message\ndata: %s\n\n", encoded)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"encode_failed"}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(encoded)
}

func newSessionID(connectorID string) string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "sess-" + connectorID + "-fallback"
	}
	return "sess-" + connectorID + "-" + hex.EncodeToString(b[:])
}

// ErrMissingFixtures is returned when a fixtures directory lacks required files.
var ErrMissingFixtures = errors.New("fake integrations: missing fixtures")
