package playwright

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	mcpProtocolVersion     = "2025-03-26"
	headerMCPSessionID     = "Mcp-Session-Id"
	headerBrowserProfile   = "X-Hugo-Browser-Profile"
	maxMCPResponseBytes    = 16 << 20 // 16 MiB
	defaultHTTPDialTimeout = 15 * time.Second
	closeHTTPTimeout       = 2 * time.Second
)

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcErrorObj struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErrorObj    `json:"error,omitempty"`
}

// HTTPMCPConfig configures a Streamable-HTTP MCP client session.
type HTTPMCPConfig struct {
	EndpointURL string
	Mode        string // "stateless" | "persistent"
	ProfileID   string
	Headers     map[string]string
	HTTPClient  *http.Client
}

// HTTPMCPSession implements ports.MCPSession over Streamable-HTTP JSON-RPC 2.0
// (with transparent JSON and text/event-stream SSE response decoding).
type HTTPMCPSession struct {
	endpointURL string
	mode        string
	profileID   string
	headers     map[string]string
	client      *http.Client

	nextID atomic.Int64

	mu              sync.RWMutex
	sessionID       string
	remoteProfileID string
	closed          bool
}

var _ ports.MCPSession = (*HTTPMCPSession)(nil)

// DialHTTP establishes and initializes a Streamable-HTTP ports.MCPSession.
func DialHTTP(ctx context.Context, cfg HTTPMCPConfig) (*HTTPMCPSession, DialMeta, error) {
	if err := ctx.Err(); err != nil {
		return nil, DialMeta{}, err
	}
	endpoint := strings.TrimSpace(cfg.EndpointURL)
	if endpoint == "" {
		return nil, DialMeta{}, fmt.Errorf("%w: http endpoint URL is required", ports.ErrInvalidInput)
	}
	if _, err := url.ParseRequestURI(endpoint); err != nil {
		return nil, DialMeta{}, fmt.Errorf("%w: invalid http endpoint URL", ports.ErrInvalidInput)
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPDialTimeout}
	}

	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		headers[k] = v
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = "stateless"
	}

	s := &HTTPMCPSession{
		endpointURL: endpoint,
		mode:        mode,
		profileID:   strings.TrimSpace(cfg.ProfileID),
		headers:     headers,
		client:      httpClient,
	}

	initParams := map[string]any{
		"protocolVersion": mcpProtocolVersion,
		"mode":            s.mode,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    "hugo-playwright-adapter",
			"version": "1.0.0",
		},
	}
	if s.profileID != "" {
		initParams["profile_id"] = s.profileID
		initParams["profile"] = s.profileID
	}

	resultRaw, hdrSessionID, err := s.roundTripRPC(ctx, "initialize", initParams, true)
	if err != nil {
		return nil, DialMeta{}, err
	}

	meta := extractInitDialMeta(resultRaw, hdrSessionID, s.profileID)
	s.mu.Lock()
	s.sessionID = meta.RemoteSessionID
	s.remoteProfileID = meta.RemoteContextID
	s.mu.Unlock()

	// Complete MCP handshake per Streamable-HTTP spec.
	_, _, _ = s.roundTripRPC(ctx, "notifications/initialized", nil, false)

	return s, meta, nil
}

// ProbeHTTP executes a non-mutating JSON-RPC ping against a Streamable-HTTP MCP
// endpoint for Backend.Health without creating or mutating browser sessions.
func ProbeHTTP(ctx context.Context, endpointURL string, headers map[string]string, client *http.Client) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	endpoint := strings.TrimSpace(endpointURL)
	if endpoint == "" {
		return fmt.Errorf("%w: http endpoint URL is required", ports.ErrInvalidInput)
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	probe := &HTTPMCPSession{
		endpointURL: endpoint,
		headers:     headers,
		client:      client,
	}
	_, _, err := probe.roundTripRPC(ctx, "ping", map[string]any{}, true)
	return err
}

// SessionID returns the Mcp-Session-Id negotiated during initialize.
func (s *HTTPMCPSession) SessionID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionID
}

// Tools implements ports.MCPSession.
func (s *HTTPMCPSession) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	raw, _, err := s.roundTripRPC(ctx, "tools/list", map[string]any{}, true)
	if err != nil {
		return nil, err
	}
	return decodeMCPTools(raw)
}

// Call implements ports.MCPSession.
func (s *HTTPMCPSession) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, fmt.Errorf("%w: tool name is required", ports.ErrInvalidInput)
	}
	if args == nil {
		args = map[string]any{}
	}
	raw, _, err := s.roundTripRPC(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	}, true)
	if err != nil {
		return nil, err
	}
	return decodeMCPToolResult(raw)
}

// Resources implements ports.MCPSession.
func (s *HTTPMCPSession) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	raw, _, err := s.roundTripRPC(ctx, "resources/list", map[string]any{}, true)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Resources []ports.MCPResource `json:"resources"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode resources/list: %w", err)
	}
	return payload.Resources, nil
}

// ReadResource implements ports.MCPSession.
func (s *HTTPMCPSession) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	raw, _, err := s.roundTripRPC(ctx, "resources/read", map[string]any{"uri": uri}, true)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Contents []ports.MCPResourceContents `json:"contents"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode resources/read: %w", err)
	}
	return payload.Contents, nil
}

// Prompts implements ports.MCPSession.
func (s *HTTPMCPSession) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	raw, _, err := s.roundTripRPC(ctx, "prompts/list", map[string]any{}, true)
	if err != nil {
		return nil, err
	}
	var payload struct {
		Prompts []ports.MCPPrompt `json:"prompts"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode prompts/list: %w", err)
	}
	return payload.Prompts, nil
}

// Close implements ports.MCPSession and is idempotent.
func (s *HTTPMCPSession) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sid := s.sessionID
	s.mu.Unlock()

	if sid == "" {
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), closeHTTPTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, s.endpointURL, nil)
	if err != nil {
		return nil
	}
	s.applyHeaders(req, sid)
	resp, err := s.client.Do(req)
	if err == nil && resp != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}
	return nil
}

func (s *HTTPMCPSession) checkOpen(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return ports.ErrMCPSessionClosed
	}
	return nil
}

func (s *HTTPMCPSession) applyHeaders(req *http.Request, sid string) {
	for k, v := range s.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sid != "" {
		req.Header.Set(headerMCPSessionID, sid)
	}
	if s.profileID != "" {
		req.Header.Set(headerBrowserProfile, s.profileID)
	}
}

func (s *HTTPMCPSession) roundTripRPC(ctx context.Context, method string, params any, expectResp bool) (json.RawMessage, string, error) {
	payload := rpcRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	if expectResp {
		payload.ID = s.nextID.Add(1)
	}

	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, "", fmt.Errorf("playwright mcp: encode request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.endpointURL, bytes.NewReader(bodyBytes))
	if err != nil {
		return nil, "", fmt.Errorf("%w: build request failed", ports.ErrBackendUnavailable)
	}
	s.applyHeaders(req, s.SessionID())

	resp, err := s.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, "", ctx.Err()
		}
		return nil, "", fmt.Errorf("%w: %s", ports.ErrBackendUnavailable, telemetry.ScrubString(err.Error(), false))
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
	}()

	hdrSessionID := strings.TrimSpace(resp.Header.Get(headerMCPSessionID))
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, maxMCPResponseBytes+1))
	if err != nil {
		return nil, hdrSessionID, fmt.Errorf("%w: read response failed", ports.ErrBackendUnavailable)
	}
	if len(rawBody) > maxMCPResponseBytes {
		return nil, hdrSessionID, fmt.Errorf("%w: response exceeded %d byte cap", ports.ErrBackendUnavailable, maxMCPResponseBytes)
	}

	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500 {
		return nil, hdrSessionID, fmt.Errorf("%w: upstream status %d", ports.ErrBackendUnavailable, resp.StatusCode)
	}
	if resp.StatusCode == http.StatusBadRequest {
		var errBody struct {
			Error   string `json:"error"`
			Message string `json:"message"`
		}
		if json.Unmarshal(rawBody, &errBody) == nil && errBody.Error == "invalid_profile_id" {
			return nil, hdrSessionID, fmt.Errorf("%w: %s", ports.ErrPathEscape, telemetry.ScrubString(errBody.Message, false))
		}
		return nil, hdrSessionID, fmt.Errorf("%w: upstream rejected request (status 400)", ports.ErrInvalidInput)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, hdrSessionID, fmt.Errorf("%w: upstream auth rejected (status %d)", ports.ErrBackendUnavailable, resp.StatusCode)
	}
	if !expectResp && (resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK) {
		return nil, hdrSessionID, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, hdrSessionID, fmt.Errorf("%w: unexpected status %d", ports.ErrBackendUnavailable, resp.StatusCode)
	}

	jsonPayload := rawBody
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "text/event-stream") {
		extracted, sseErr := extractFirstSSEData(rawBody)
		if sseErr != nil {
			return nil, hdrSessionID, fmt.Errorf("%w: %v", ports.ErrBackendUnavailable, sseErr)
		}
		jsonPayload = extracted
	}

	var rpcResp rpcResponse
	if err := json.Unmarshal(jsonPayload, &rpcResp); err != nil {
		return nil, hdrSessionID, fmt.Errorf("%w: invalid json-rpc response", ports.ErrBackendUnavailable)
	}
	if rpcResp.Error != nil {
		return nil, hdrSessionID, mapRPCError(rpcResp.Error)
	}
	return rpcResp.Result, hdrSessionID, nil
}

func extractFirstSSEData(raw []byte) ([]byte, error) {
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), maxMCPResponseBytes)
	var dataLines []string
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if len(dataLines) > 0 {
				return []byte(strings.Join(dataLines, "\n")), nil
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if len(dataLines) > 0 {
		return []byte(strings.Join(dataLines, "\n")), nil
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("empty SSE stream payload")
}

func extractInitDialMeta(resultRaw json.RawMessage, hdrSessionID, fallbackProfileID string) DialMeta {
	meta := DialMeta{
		RemoteSessionID: strings.TrimSpace(hdrSessionID),
		RemoteContextID: strings.TrimSpace(fallbackProfileID),
	}
	if len(resultRaw) == 0 {
		return meta
	}
	var parsed struct {
		Hugo struct {
			SessionID string `json:"session_id"`
			ProfileID string `json:"profile_id"`
			Mode      string `json:"mode"`
		} `json:"hugo"`
	}
	if json.Unmarshal(resultRaw, &parsed) == nil {
		if meta.RemoteSessionID == "" && parsed.Hugo.SessionID != "" {
			meta.RemoteSessionID = parsed.Hugo.SessionID
		}
		if parsed.Hugo.ProfileID != "" {
			meta.RemoteContextID = parsed.Hugo.ProfileID
		}
	}
	return meta
}

func mapRPCError(e *rpcErrorObj) error {
	if e == nil {
		return nil
	}
	msg := telemetry.ScrubString(e.Message, false)
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "unknown ref"):
		return fmt.Errorf("%w: %s", ports.ErrUnknownElementRef, msg)
	case strings.Contains(low, "unknown") && strings.Contains(low, "tool"):
		return fmt.Errorf("%w: %s", ports.ErrUnknownTool, msg)
	case strings.Contains(low, "path traversal") || strings.Contains(low, "forbidden character"):
		return fmt.Errorf("%w: %s", ports.ErrPathEscape, msg)
	case e.Code == -32602:
		return fmt.Errorf("%w: %s", ports.ErrInvalidInput, msg)
	default:
		return fmt.Errorf("playwright mcp rpc error (%d): %s", e.Code, msg)
	}
}

func decodeMCPTools(raw json.RawMessage) ([]ports.MCPTool, error) {
	var payload struct {
		Tools []ports.MCPTool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode tools/list: %w", err)
	}
	return payload.Tools, nil
}

func decodeMCPToolResult(raw json.RawMessage) (*ports.MCPToolResult, error) {
	var wire struct {
		Content []struct {
			Type     string                     `json:"type"`
			Text     string                     `json:"text,omitempty"`
			Data     string                     `json:"data,omitempty"`
			MIMEType string                     `json:"mimeType,omitempty"`
			Resource *ports.MCPResourceContents `json:"resource,omitempty"`
		} `json:"content"`
		StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
		IsError           bool            `json:"isError,omitempty"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return nil, fmt.Errorf("playwright mcp: decode tools/call result: %w", err)
	}

	out := &ports.MCPToolResult{
		Content:           make([]ports.MCPContent, 0, len(wire.Content)),
		StructuredContent: wire.StructuredContent,
		IsError:           wire.IsError,
	}
	for _, item := range wire.Content {
		mc := ports.MCPContent{
			Type:     item.Type,
			Text:     item.Text,
			MIMEType: item.MIMEType,
			Resource: item.Resource,
		}
		if item.Data != "" {
			if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(item.Data)); err == nil {
				mc.Data = decoded
			} else {
				mc.Data = []byte(item.Data)
			}
		}
		out.Content = append(out.Content, mc)
	}
	return out, nil
}
