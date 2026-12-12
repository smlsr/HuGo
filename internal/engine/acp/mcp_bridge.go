package acp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	mcpProtocolVersion = "2025-03-26"
	mcpBridgeName      = "hugo-acp-mcp-bridge"
	maxMCPBodyBytes    = 4 << 20 // 4 MiB
)

// MCPToolHandler optionally executes an MCP tools/call invoked by the ACP agent.
// When nil (the default), the bridge captures tool invocations and returns a
// deferred response so HUGO's F1/F2 policy gate owns execution on the next loop step.
type MCPToolHandler func(ctx context.Context, call ports.ToolCall) (*ports.MCPToolResult, error)

type mcpToolCallEvent struct {
	ID        string
	Name      string
	Arguments json.RawMessage
}

type mcpRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type mcpRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpRPCError    `json:"error,omitempty"`
}

type mcpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpBridge struct {
	server    *http.Server
	listener  net.Listener
	url       string
	token     string
	tools     []ports.ToolSpec
	toolIndex map[string]ports.ToolSpec
	eventsCh  chan<- mcpToolCallEvent
	turnDone  <-chan struct{}
	handler   MCPToolHandler

	callSeq   atomic.Int64
	closeOnce sync.Once
}

func startMCPBridge(
	tools []ports.ToolSpec,
	eventsCh chan<- mcpToolCallEvent,
	turnDone <-chan struct{},
	handler MCPToolHandler,
) (*mcpBridge, error) {
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("acp: generate mcp bridge token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("acp: listen loopback mcp bridge: %w", err)
	}

	copied := make([]ports.ToolSpec, len(tools))
	idx := make(map[string]ports.ToolSpec, len(tools))
	for i, spec := range tools {
		sc := spec
		if len(spec.InputSchema) > 0 {
			sc.InputSchema = append(json.RawMessage(nil), spec.InputSchema...)
		}
		copied[i] = sc
		idx[sc.Name] = sc
	}

	b := &mcpBridge{
		listener:  ln,
		url:       "http://" + ln.Addr().String() + "/mcp",
		token:     token,
		tools:     copied,
		toolIndex: idx,
		eventsCh:  eventsCh,
		turnDone:  turnDone,
		handler:   handler,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", b.handleHTTP)

	b.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		_ = b.server.Serve(ln)
	}()

	return b, nil
}

func (b *mcpBridge) ACPServerConfig() acpMCPServer {
	return acpMCPServer{
		Name: "hugo-tools",
		Type: "http",
		URL:  b.url,
		Headers: []acpHTTPHeader{
			{Name: "Authorization", Value: "Bearer " + b.token},
		},
	}
}

func (b *mcpBridge) Close() {
	b.closeOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = b.server.Shutdown(ctx)
		_ = b.listener.Close()
	})
}

func (b *mcpBridge) authorize(r *http.Request) bool {
	raw := strings.TrimSpace(r.Header.Get("Authorization"))
	if raw == "" {
		return false
	}
	parts := strings.SplitN(raw, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return false
	}
	provided := strings.TrimSpace(parts[1])
	if len(provided) != len(b.token) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(b.token)) == 1
}

func (b *mcpBridge) handleHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeMCPJSON(w, http.StatusMethodNotAllowed, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32600, Message: "method not allowed"},
		})
		return
	}
	if !b.authorize(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="hugo-acp-mcp"`)
		writeMCPJSON(w, http.StatusUnauthorized, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32001, Message: "unauthorized"},
		})
		return
	}

	body, err := io.ReadAll(io.LimitReader(r.Body, maxMCPBodyBytes+1))
	if err != nil {
		writeMCPJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32700, Message: "failed to read request body"},
		})
		return
	}
	if len(body) > maxMCPBodyBytes {
		writeMCPJSON(w, http.StatusRequestEntityTooLarge, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32600, Message: "request body exceeds size limit"},
		})
		return
	}

	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		writeMCPJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32700, Message: "empty JSON-RPC payload"},
		})
		return
	}

	if strings.HasPrefix(trimmed, "[") {
		var batch []mcpRPCRequest
		if err := json.Unmarshal([]byte(trimmed), &batch); err != nil || len(batch) == 0 {
			writeMCPJSON(w, http.StatusBadRequest, mcpRPCResponse{
				JSONRPC: "2.0",
				Error:   &mcpRPCError{Code: -32700, Message: "invalid JSON-RPC batch"},
			})
			return
		}
		var resps []mcpRPCResponse
		for _, req := range batch {
			if resp, ok := b.dispatch(r.Context(), req); ok {
				resps = append(resps, resp)
			}
		}
		if len(resps) == 0 {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		writeMCPJSON(w, http.StatusOK, resps)
		return
	}

	var req mcpRPCRequest
	if err := json.Unmarshal([]byte(trimmed), &req); err != nil {
		writeMCPJSON(w, http.StatusBadRequest, mcpRPCResponse{
			JSONRPC: "2.0",
			Error:   &mcpRPCError{Code: -32700, Message: "parse error: invalid JSON"},
		})
		return
	}

	resp, hasResp := b.dispatch(r.Context(), req)
	if !hasResp {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeMCPJSON(w, http.StatusOK, resp)
}

func (b *mcpBridge) dispatch(ctx context.Context, req mcpRPCRequest) (mcpRPCResponse, bool) {
	isNotification := len(strings.TrimSpace(string(req.ID))) == 0 || strings.TrimSpace(string(req.ID)) == "null"

	switch req.Method {
	case "initialize":
		return mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": mcpProtocolVersion,
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    mcpBridgeName,
					"version": buildinfo.FullVersion(),
				},
			},
		}, !isNotification

	case "notifications/initialized":
		return mcpRPCResponse{}, false

	case "ping":
		return mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{},
		}, !isNotification

	case "tools/list":
		listed := make([]map[string]any, 0, len(b.tools))
		for _, spec := range b.tools {
			schema := spec.InputSchema
			if len(strings.TrimSpace(string(schema))) == 0 {
				schema = json.RawMessage(`{"type":"object"}`)
			}
			item := map[string]any{
				"name":        spec.Name,
				"inputSchema": json.RawMessage(schema),
			}
			if spec.Description != "" {
				item["description"] = spec.Description
			}
			listed = append(listed, item)
		}
		return mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": listed,
			},
		}, !isNotification

	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments,omitempty"`
			Meta      struct {
				ToolCallID string `json:"toolCallId,omitempty"`
			} `json:"_meta,omitempty"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil || strings.TrimSpace(p.Name) == "" {
			return mcpRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &mcpRPCError{Code: -32602, Message: "invalid tools/call params"},
			}, !isNotification
		}
		if _, known := b.toolIndex[p.Name]; !known {
			return mcpRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &mcpRPCError{Code: -32602, Message: fmt.Sprintf("unknown tool %q", p.Name)},
			}, !isNotification
		}
		args, err := normalizeJSONObject(p.Arguments)
		if err != nil {
			return mcpRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &mcpRPCError{Code: -32602, Message: "invalid tool arguments JSON"},
			}, !isNotification
		}

		callID := strings.TrimSpace(p.Meta.ToolCallID)
		if callID == "" {
			callID = fmt.Sprintf("mcp_call_%d", b.callSeq.Add(1))
		}

		if b.handler != nil {
			res, err := b.handler(ctx, ports.ToolCall{
				ID:        callID,
				Name:      p.Name,
				Arguments: args,
			})
			if err != nil {
				msg := "tool execution failed"
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					msg = "tool execution cancelled"
				}
				return mcpRPCResponse{
					JSONRPC: "2.0",
					ID:      req.ID,
					Result: ports.MCPToolResult{
						Content: []ports.MCPContent{{Type: "text", Text: msg}},
						IsError: true,
					},
				}, !isNotification
			}
			if res == nil {
				res = &ports.MCPToolResult{}
			}
			return mcpRPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result:  res,
			}, !isNotification
		}

		// Default policy-safe mode: capture the call for HUGO's F1/F2 policy gate
		// without executing any side effect inside the MCP bridge.
		if b.eventsCh != nil {
			select {
			case b.eventsCh <- mcpToolCallEvent{ID: callID, Name: p.Name, Arguments: args}:
			case <-b.turnDone:
			case <-ctx.Done():
			}
		}

		payload, _ := json.Marshal(map[string]string{
			"status":       "deferred_to_host_policy_gate",
			"tool_call_id": callID,
		})
		return mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]string{
					{"type": "text", "text": string(payload)},
				},
				"isError": false,
			},
		}, !isNotification

	default:
		if isNotification {
			return mcpRPCResponse{}, false
		}
		return mcpRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &mcpRPCError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}, true
	}
}

func writeMCPJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
