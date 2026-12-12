package cloudmcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	mcpProtocolVersion   = "2025-03-26"
	maxResponseBodyBytes = 16 << 20 // 16 MiB cap on remote MCP responses
	maxWSFrameBytes      = 16 << 20 // 16 MiB cap on remote CDP WS frames
)

var (
	// ErrRateLimited indicates the remote cloud browser provider returned HTTP 429.
	ErrRateLimited = fmt.Errorf("%w: provider rate limited", ports.ErrBackendUnavailable)
	// ErrAuthFailed indicates the remote cloud browser provider rejected credentials (401/403).
	ErrAuthFailed = fmt.Errorf("%w: provider authentication failed", ports.ErrBackendUnavailable)
	// ErrSignInChallenge indicates the remote page presented a CAPTCHA or login
	// challenge requiring human takeover via LiveView(). The signed Live View
	// URL is intentionally omitted from Error() so it never leaks into logs.
	ErrSignInChallenge = errors.New("cloudmcp: sign-in challenge requires live view handoff")
)

// ProviderError carries structured, secret-scrubbed failure metadata from a
// remote cloud browser provider so routers can implement failover/backoff.
type ProviderError struct {
	BackendKind ports.BrowserBackendKind
	Operation   string
	StatusCode  int
	RetryAfter  time.Duration
	Message     string
	Err         error
}

func (e *ProviderError) Error() string {
	if e == nil {
		return ""
	}
	var parts []string
	parts = append(parts, fmt.Sprintf("cloudmcp(%s) %s", e.BackendKind, e.Operation))
	if e.StatusCode > 0 {
		parts = append(parts, fmt.Sprintf("http %d", e.StatusCode))
	}
	if e.Message != "" {
		parts = append(parts, e.Message)
	} else if e.Err != nil {
		parts = append(parts, e.Err.Error())
	}
	return strings.Join(parts, ": ")
}

func (e *ProviderError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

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
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcErrorObj    `json:"error,omitempty"`
}

type mcpContentItem struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

type mcpToolCallResult struct {
	Content           []mcpContentItem `json:"content,omitempty"`
	StructuredContent map[string]any   `json:"structuredContent,omitempty"`
	IsError           bool             `json:"isError,omitempty"`
}

type mcpInitializeResult struct {
	ProtocolVersion string         `json:"protocolVersion"`
	Capabilities    map[string]any `json:"capabilities,omitempty"`
	ServerInfo      map[string]any `json:"serverInfo,omitempty"`
	Hugo            map[string]any `json:"hugo,omitempty"`
}

type mcpClient struct {
	kind         ports.BrowserBackendKind
	endpointURL  string
	httpClient   *http.Client
	creds        resolvedCredentials
	scrubber     *SecretScrubber
	extraHeaders map[string]string
	reqSeq       atomic.Int64

	mu        sync.RWMutex
	sessionID string
}

func newMCPClient(
	kind ports.BrowserBackendKind,
	endpointURL string,
	httpClient *http.Client,
	creds resolvedCredentials,
	scrubber *SecretScrubber,
	extraHeaders map[string]string,
) *mcpClient {
	return &mcpClient{
		kind:         kind,
		endpointURL:  endpointURL,
		httpClient:   httpClient,
		creds:        creds,
		scrubber:     scrubber,
		extraHeaders: extraHeaders,
	}
}

func (c *mcpClient) SessionID() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.sessionID
}

func (c *mcpClient) SetSessionID(id string) {
	if strings.TrimSpace(id) == "" {
		return
	}
	c.mu.Lock()
	c.sessionID = strings.TrimSpace(id)
	c.mu.Unlock()
}

func (c *mcpClient) Initialize(ctx context.Context, params map[string]any) (mcpInitializeResult, string, error) {
	if params == nil {
		params = map[string]any{}
	}
	params["protocolVersion"] = mcpProtocolVersion
	if _, ok := params["capabilities"]; !ok {
		params["capabilities"] = map[string]any{}
	}
	if _, ok := params["clientInfo"]; !ok {
		params["clientInfo"] = map[string]any{
			"name":    "hugo-cloudmcp",
			"version": "1.0",
		}
	}

	raw, headerSessID, err := c.callRPC(ctx, "initialize", params, true)
	if err != nil {
		return mcpInitializeResult{}, "", err
	}
	var res mcpInitializeResult
	if len(raw) > 0 {
		if uErr := json.Unmarshal(raw, &res); uErr != nil {
			return mcpInitializeResult{}, "", &ProviderError{
				BackendKind: c.kind,
				Operation:   "initialize",
				Message:     c.scrubber.Scrub("invalid initialize response payload"),
				Err:         ports.ErrBackendUnavailable,
			}
		}
	}
	if headerSessID != "" {
		c.SetSessionID(headerSessID)
	}
	// Best-effort MCP notifications/initialized handshake.
	_ = c.notify(ctx, "notifications/initialized", map[string]any{})
	return res, c.SessionID(), nil
}

func (c *mcpClient) Ping(ctx context.Context) error {
	_, _, err := c.callRPC(ctx, "ping", map[string]any{}, false)
	return err
}

func (c *mcpClient) CallTool(ctx context.Context, name string, args map[string]any) (mcpToolCallResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, headerSessID, err := c.callRPC(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	}, true)
	if headerSessID != "" && c.SessionID() == "" {
		c.SetSessionID(headerSessID)
	}
	if err != nil {
		return mcpToolCallResult{}, err
	}
	var res mcpToolCallResult
	if len(raw) > 0 {
		if uErr := json.Unmarshal(raw, &res); uErr != nil {
			return mcpToolCallResult{}, &ProviderError{
				BackendKind: c.kind,
				Operation:   name,
				Message:     c.scrubber.Scrub("invalid tool result payload"),
				Err:         ports.ErrBackendUnavailable,
			}
		}
	}
	if res.StructuredContent == nil {
		for _, item := range res.Content {
			if item.Type == "text" && strings.HasPrefix(strings.TrimSpace(item.Text), "{") {
				var parsed map[string]any
				if json.Unmarshal([]byte(item.Text), &parsed) == nil {
					res.StructuredContent = parsed
					break
				}
			}
		}
	}
	if res.IsError {
		msg := "remote tool returned error"
		for _, item := range res.Content {
			if strings.TrimSpace(item.Text) != "" {
				msg = item.Text
				break
			}
		}
		scrubbed := c.scrubber.Scrub(msg)
		if strings.Contains(strings.ToLower(scrubbed), "unknown ref") {
			return mcpToolCallResult{}, fmt.Errorf("%w: %s", ports.ErrUnknownElementRef, scrubbed)
		}
		return mcpToolCallResult{}, &ProviderError{
			BackendKind: c.kind,
			Operation:   name,
			Message:     scrubbed,
			Err:         ports.ErrBackendUnavailable,
		}
	}
	return res, nil
}

func (c *mcpClient) DeleteSession(ctx context.Context) error {
	sid := c.SessionID()
	if sid == "" {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.endpointURL, nil)
	if err != nil {
		return err
	}
	c.applyCommonHeaders(req.Header, sid)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

func (c *mcpClient) notify(ctx context.Context, method string, params any) error {
	payload, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpointURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	c.applyCommonHeaders(req.Header, c.SessionID())
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return nil
}

func (c *mcpClient) applyCommonHeaders(h http.Header, sessionID string) {
	h.Set("Content-Type", "application/json")
	h.Set("Accept", "application/json, text/event-stream")
	h.Set("MCP-Protocol-Version", mcpProtocolVersion)
	if sessionID != "" {
		h.Set("Mcp-Session-Id", sessionID)
	}
	for k, v := range c.extraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			h.Set(k, v)
		}
	}
	c.creds.applyHeaders(h, c.kind)
}

func (c *mcpClient) callRPC(ctx context.Context, method string, params any, attachSession bool) (json.RawMessage, string, error) {
	id := c.reqSeq.Add(1)
	payload, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return nil, "", fmt.Errorf("%w: marshal rpc request", ports.ErrInvalidInput)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpointURL, bytes.NewReader(payload))
	if err != nil {
		return nil, "", &ProviderError{
			BackendKind: c.kind,
			Operation:   method,
			Message:     c.scrubber.Scrub(err.Error()),
			Err:         ports.ErrInvalidInput,
		}
	}
	sid := ""
	if attachSession {
		sid = c.SessionID()
	}
	c.applyCommonHeaders(req.Header, sid)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		if errors.Is(err, ErrSSRFBlocked) {
			return nil, "", err
		}
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, "", &ProviderError{
				BackendKind: c.kind,
				Operation:   method,
				Message:     "request timed out",
				Err:         fmt.Errorf("%w: %w", ports.ErrBackendUnavailable, context.DeadlineExceeded),
			}
		}
		if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
			return nil, "", ctx.Err()
		}
		return nil, "", &ProviderError{
			BackendKind: c.kind,
			Operation:   method,
			Message:     c.scrubber.Scrub(err.Error()),
			Err:         ports.ErrBackendUnavailable,
		}
	}
	defer resp.Body.Close()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes+1))
	if readErr != nil {
		return nil, "", &ProviderError{
			BackendKind: c.kind,
			Operation:   method,
			StatusCode:  resp.StatusCode,
			Message:     c.scrubber.Scrub(readErr.Error()),
			Err:         ports.ErrBackendUnavailable,
		}
	}
	if len(body) > maxResponseBodyBytes {
		return nil, "", &ProviderError{
			BackendKind: c.kind,
			Operation:   method,
			StatusCode:  resp.StatusCode,
			Message:     "response body exceeded maximum allowed size",
			Err:         ports.ErrBackendUnavailable,
		}
	}

	headerSessID := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id"))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, headerSessID, c.mapHTTPError(method, resp.StatusCode, resp.Header, body)
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	var rpcResp rpcResponse
	if strings.Contains(contentType, "text/event-stream") {
		parsed, sseErr := decodeSSERPCResponse(body, id)
		if sseErr != nil {
			return nil, headerSessID, &ProviderError{
				BackendKind: c.kind,
				Operation:   method,
				StatusCode:  resp.StatusCode,
				Message:     c.scrubber.Scrub(sseErr.Error()),
				Err:         ports.ErrBackendUnavailable,
			}
		}
		rpcResp = parsed
	} else {
		if uErr := json.Unmarshal(body, &rpcResp); uErr != nil {
			return nil, headerSessID, &ProviderError{
				BackendKind: c.kind,
				Operation:   method,
				StatusCode:  resp.StatusCode,
				Message:     "malformed JSON-RPC response",
				Err:         ports.ErrBackendUnavailable,
			}
		}
	}

	if rpcResp.Error != nil {
		scrubbed := c.scrubber.Scrub(rpcResp.Error.Message)
		lower := strings.ToLower(scrubbed)
		if strings.Contains(lower, "unknown ref") {
			return nil, headerSessID, fmt.Errorf("%w: %s", ports.ErrUnknownElementRef, scrubbed)
		}
		if strings.Contains(lower, "unknown") && strings.Contains(lower, "tool") {
			return nil, headerSessID, &ProviderError{
				BackendKind: c.kind,
				Operation:   method,
				StatusCode:  rpcResp.Error.Code,
				Message:     scrubbed,
				Err:         ports.ErrNotFound,
			}
		}
		return nil, headerSessID, &ProviderError{
			BackendKind: c.kind,
			Operation:   method,
			Message:     fmt.Sprintf("rpc error %d: %s", rpcResp.Error.Code, scrubbed),
			Err:         ports.ErrBackendUnavailable,
		}
	}
	return rpcResp.Result, headerSessID, nil
}

func (c *mcpClient) mapHTTPError(op string, status int, hdr http.Header, body []byte) error {
	snippet := strings.TrimSpace(string(body))
	if len(snippet) > 512 {
		snippet = snippet[:512]
	}
	scrubbed := c.scrubber.Scrub(snippet)

	switch status {
	case http.StatusTooManyRequests:
		return &ProviderError{
			BackendKind: c.kind,
			Operation:   op,
			StatusCode:  status,
			RetryAfter:  parseRetryAfter(hdr.Get("Retry-After")),
			Message:     scrubbed,
			Err:         ErrRateLimited,
		}
	case http.StatusUnauthorized, http.StatusForbidden:
		return &ProviderError{
			BackendKind: c.kind,
			Operation:   op,
			StatusCode:  status,
			Message:     scrubbed,
			Err:         ErrAuthFailed,
		}
	case http.StatusGatewayTimeout, http.StatusRequestTimeout:
		return &ProviderError{
			BackendKind: c.kind,
			Operation:   op,
			StatusCode:  status,
			Message:     scrubbed,
			Err:         fmt.Errorf("%w: %w", ports.ErrBackendUnavailable, context.DeadlineExceeded),
		}
	default:
		return &ProviderError{
			BackendKind: c.kind,
			Operation:   op,
			StatusCode:  status,
			Message:     scrubbed,
			Err:         ports.ErrBackendUnavailable,
		}
	}
}

func parseRetryAfter(raw string) time.Duration {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	if secs, err := strconv.Atoi(trimmed); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(trimmed); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func decodeSSERPCResponse(body []byte, wantID int64) (rpcResponse, error) {
	scanner := bufio.NewScanner(bytes.NewReader(body))
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, maxResponseBodyBytes)

	var dataLines []string
	var lastValid *rpcResponse
	flush := func() (*rpcResponse, bool) {
		if len(dataLines) == 0 {
			return nil, false
		}
		joined := strings.TrimSpace(strings.Join(dataLines, "\n"))
		dataLines = dataLines[:0]
		if joined == "" || joined == "[DONE]" {
			return nil, false
		}
		var resp rpcResponse
		if err := json.Unmarshal([]byte(joined), &resp); err != nil {
			return nil, false
		}
		if resp.JSONRPC != "2.0" {
			return nil, false
		}
		lastValid = &resp
		if len(resp.ID) > 0 {
			var gotID int64
			if json.Unmarshal(resp.ID, &gotID) == nil && gotID == wantID {
				return &resp, true
			}
		}
		return nil, false
	}

	for scanner.Scan() {
		line := strings.TrimRight(scanner.Text(), "\r")
		if line == "" {
			if match, ok := flush(); ok {
				return *match, nil
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if match, ok := flush(); ok {
		return *match, nil
	}
	if lastValid != nil {
		return *lastValid, nil
	}
	return rpcResponse{}, errors.New("SSE stream contained no JSON-RPC response frame")
}

// remoteCDPClient provides a minimal, stdlib-only authenticated remote CDP
// WebSocket transport for custom-mcp-browser endpoints that use ws:// or wss://.
type remoteCDPClient struct {
	conn     net.Conn
	br       *bufio.Reader
	scrubber *SecretScrubber
	mu       sync.Mutex
	closed   bool
	nextID   atomic.Int64
}

func dialRemoteCDP(
	ctx context.Context,
	rawURL string,
	allowPrivate bool,
	resolver Resolver,
	timeout time.Duration,
	creds resolvedCredentials,
	scrubber *SecretScrubber,
	extraHeaders map[string]string,
) (*remoteCDPClient, error) {
	conn, u, err := dialSafeWebSocketConn(ctx, rawURL, allowPrivate, resolver, timeout)
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else if timeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}

	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		_ = conn.Close()
		return nil, err
	}
	wsKey := base64.StdEncoding.EncodeToString(keyBytes)

	hdr := make(http.Header)
	hdr.Set("Upgrade", "websocket")
	hdr.Set("Connection", "Upgrade")
	hdr.Set("Sec-WebSocket-Key", wsKey)
	hdr.Set("Sec-WebSocket-Version", "13")
	for k, v := range extraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			hdr.Set(k, v)
		}
	}
	creds.applyHeaders(hdr, ports.BrowserBackendCustomMCP)

	reqURI := u.RequestURI()
	if reqURI == "" {
		reqURI = "/"
	}
	var reqBuf bytes.Buffer
	fmt.Fprintf(&reqBuf, "GET %s HTTP/1.1\r\nHost: %s\r\n", reqURI, u.Host)
	for k, vals := range hdr {
		for _, v := range vals {
			fmt.Fprintf(&reqBuf, "%s: %s\r\n", k, v)
		}
	}
	reqBuf.WriteString("\r\n")
	if _, err := conn.Write(reqBuf.Bytes()); err != nil {
		_ = conn.Close()
		return nil, &ProviderError{
			BackendKind: ports.BrowserBackendCustomMCP,
			Operation:   "cdp.handshake",
			Message:     scrubber.Scrub(err.Error()),
			Err:         ports.ErrBackendUnavailable,
		}
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodGet})
	if err != nil {
		_ = conn.Close()
		return nil, &ProviderError{
			BackendKind: ports.BrowserBackendCustomMCP,
			Operation:   "cdp.handshake",
			Message:     scrubber.Scrub(err.Error()),
			Err:         ports.ErrBackendUnavailable,
		}
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusSwitchingProtocols {
		_ = conn.Close()
		errSentinel := ports.ErrBackendUnavailable
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			errSentinel = ErrAuthFailed
		} else if resp.StatusCode == http.StatusTooManyRequests {
			errSentinel = ErrRateLimited
		}
		return nil, &ProviderError{
			BackendKind: ports.BrowserBackendCustomMCP,
			Operation:   "cdp.handshake",
			StatusCode:  resp.StatusCode,
			Message:     fmt.Sprintf("websocket upgrade rejected (%d)", resp.StatusCode),
			Err:         errSentinel,
		}
	}
	expectedAccept := computeWSAccept(wsKey)
	if !strings.EqualFold(strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Accept")), expectedAccept) {
		_ = conn.Close()
		return nil, &ProviderError{
			BackendKind: ports.BrowserBackendCustomMCP,
			Operation:   "cdp.handshake",
			Message:     "invalid Sec-WebSocket-Accept header",
			Err:         ports.ErrBackendUnavailable,
		}
	}
	_ = conn.SetDeadline(time.Time{})

	return &remoteCDPClient{
		conn:     conn,
		br:       br,
		scrubber: scrubber,
	}, nil
}

func computeWSAccept(wsKey string) string {
	const wsGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
	sum := sha1.Sum([]byte(wsKey + wsGUID))
	return base64.StdEncoding.EncodeToString(sum[:])
}

func (c *remoteCDPClient) Call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, ports.ErrBrowserSessionClosed
	}

	id := c.nextID.Add(1)
	body, err := json.Marshal(map[string]any{
		"id":     id,
		"method": method,
		"params": params,
	})
	if err != nil {
		return nil, err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = c.conn.SetDeadline(deadline)
		defer func() { _ = c.conn.SetDeadline(time.Time{}) }()
	}
	if err := writeMaskedWSFrame(c.conn, 0x1, body); err != nil {
		return nil, &ProviderError{
			BackendKind: ports.BrowserBackendCustomMCP,
			Operation:   method,
			Message:     c.scrubber.Scrub(err.Error()),
			Err:         ports.ErrBackendUnavailable,
		}
	}

	for {
		op, payload, err := readWSFrame(c.br)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, &ProviderError{
					BackendKind: ports.BrowserBackendCustomMCP,
					Operation:   method,
					Message:     "cdp call timed out",
					Err:         fmt.Errorf("%w: %w", ports.ErrBackendUnavailable, context.DeadlineExceeded),
				}
			}
			return nil, &ProviderError{
				BackendKind: ports.BrowserBackendCustomMCP,
				Operation:   method,
				Message:     c.scrubber.Scrub(err.Error()),
				Err:         ports.ErrBackendUnavailable,
			}
		}
		switch op {
		case 0x8: // close
			return nil, ports.ErrBrowserSessionClosed
		case 0x9: // ping
			_ = writeMaskedWSFrame(c.conn, 0xA, payload)
			continue
		case 0xA: // pong
			continue
		case 0x1, 0x2:
			var msg struct {
				ID     int64           `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *rpcErrorObj    `json:"error"`
			}
			if json.Unmarshal(payload, &msg) != nil || msg.ID != id {
				// Ignore unrelated asynchronous CDP events.
				continue
			}
			if msg.Error != nil {
				return nil, &ProviderError{
					BackendKind: ports.BrowserBackendCustomMCP,
					Operation:   method,
					Message:     c.scrubber.Scrub(msg.Error.Message),
					Err:         ports.ErrBackendUnavailable,
				}
			}
			return msg.Result, nil
		}
	}
}

func (c *remoteCDPClient) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	_ = c.conn.SetWriteDeadline(time.Now().Add(500 * time.Millisecond))
	_ = writeMaskedWSFrame(c.conn, 0x8, nil)
	return c.conn.Close()
}

func writeMaskedWSFrame(w io.Writer, opcode byte, payload []byte) error {
	var mask [4]byte
	if _, err := rand.Read(mask[:]); err != nil {
		return err
	}
	header := make([]byte, 0, 14)
	header = append(header, 0x80|opcode)
	n := len(payload)
	switch {
	case n < 126:
		header = append(header, 0x80|byte(n))
	case n <= 65535:
		header = append(header, 0x80|126, byte(n>>8), byte(n))
	default:
		header = append(header, 0x80|127,
			byte(uint64(n)>>56), byte(uint64(n)>>48), byte(uint64(n)>>40), byte(uint64(n)>>32),
			byte(uint64(n)>>24), byte(uint64(n)>>16), byte(uint64(n)>>8), byte(n))
	}
	header = append(header, mask[:]...)
	masked := make([]byte, n)
	for i := 0; i < n; i++ {
		masked[i] = payload[i] ^ mask[i%4]
	}
	if _, err := w.Write(header); err != nil {
		return err
	}
	if n > 0 {
		_, err := w.Write(masked)
		return err
	}
	return nil
}

func readWSFrame(r *bufio.Reader) (byte, []byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	opcode := hdr[0] & 0x0f
	masked := (hdr[1] & 0x80) != 0
	length := uint64(hdr[1] & 0x7f)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	if length > maxWSFrameBytes {
		return 0, nil, errors.New("websocket frame exceeds maximum size")
	}
	var maskKey [4]byte
	if masked {
		if _, err := io.ReadFull(r, maskKey[:]); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, length)
	if length > 0 {
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}
	}
	return opcode, payload, nil
}
