package devtools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	maxCDPHTTPBodyBytes = 4 << 20 // 4 MiB
	maxCDPWSReadBytes   = 8 << 20 // 8 MiB
)

// cdpTarget models a single Chrome DevTools target returned by /json/list.
type cdpTarget struct {
	ID                   string `json:"id"`
	Type                 string `json:"type"`
	Title                string `json:"title"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// cdpVersion models the non-secret response from /json/version.
type cdpVersion struct {
	Browser              string `json:"Browser"`
	ProtocolVersion      string `json:"Protocol-Version"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type cdpRPCRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type cdpRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type cdpRPCResponse struct {
	ID     int64           `json:"id"`
	Method string          `json:"method,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *cdpRPCError    `json:"error,omitempty"`
}

// cdpTransport sends Chrome DevTools Protocol commands over either a loopback
// WebSocket connection or Chrome's `--remote-debugging-pipe` channel.
type cdpTransport interface {
	Call(ctx context.Context, method string, params any, out any) error
	Close() error
}

// PipeOpener opens a `--remote-debugging-pipe` duplex stream (null-delimited
// CDP JSON-RPC frames) for local Chrome process launches.
type PipeOpener func(ctx context.Context) (io.ReadWriteCloser, error)

// wsCDPTransport speaks CDP over a loopback-validated WebSocket connection.
type wsCDPTransport struct {
	conn   *websocket.Conn
	callMu sync.Mutex
	nextID atomic.Int64
	closed atomic.Bool
}

func dialLoopbackCDPWebSocket(ctx context.Context, httpClient *http.Client, wsURL string) (*wsCDPTransport, error) {
	if _, err := parseLoopbackEndpoint(wsURL); err != nil {
		return nil, err
	}
	ws, resp, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPClient: httpClient,
	})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		if errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: cdp websocket dial failed", ports.ErrBackendUnavailable)
	}
	ws.SetReadLimit(maxCDPWSReadBytes)
	return &wsCDPTransport{conn: ws}, nil
}

func (t *wsCDPTransport) Call(ctx context.Context, method string, params any, out any) error {
	if t.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}
	t.callMu.Lock()
	defer t.callMu.Unlock()

	if t.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}
	id := t.nextID.Add(1)
	rawReq, err := json.Marshal(cdpRPCRequest{
		ID:     id,
		Method: method,
		Params: params,
	})
	if err != nil {
		return fmt.Errorf("devtools: marshal cdp request: %w", err)
	}
	if err := t.conn.Write(ctx, websocket.MessageText, rawReq); err != nil {
		if t.closed.Load() {
			return ports.ErrBrowserSessionClosed
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%w: cdp write failed", ports.ErrBackendUnavailable)
	}

	// Read frames until we see the response matching id (skipping async CDP events).
	for {
		_, payload, err := t.conn.Read(ctx)
		if err != nil {
			if t.closed.Load() {
				return ports.ErrBrowserSessionClosed
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("%w: cdp read failed", ports.ErrBackendUnavailable)
		}
		var resp cdpRPCResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			continue
		}
		if resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return fmt.Errorf("devtools: cdp %s error (%d)", method, resp.Error.Code)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("devtools: decode cdp %s result: %w", method, err)
			}
		}
		return nil
	}
}

func (t *wsCDPTransport) Close() error {
	if t.closed.Swap(true) {
		return nil
	}
	err := t.conn.Close(websocket.StatusNormalClosure, "detached")
	if err == nil {
		return nil
	}
	switch websocket.CloseStatus(err) {
	case websocket.StatusNormalClosure, websocket.StatusGoingAway, websocket.StatusNoStatusRcvd:
		return nil
	}
	if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) || errors.Is(err, context.Canceled) {
		return nil
	}
	_ = t.conn.CloseNow()
	return nil
}

// pipeCDPTransport speaks Chrome `--remote-debugging-pipe` (null-byte `\x00`
// delimited JSON-RPC frames over a local pipe).
type pipeCDPTransport struct {
	rwc    io.ReadWriteCloser
	reader *bufio.Reader
	callMu sync.Mutex
	nextID atomic.Int64
	closed atomic.Bool
}

func newPipeCDPTransport(rwc io.ReadWriteCloser) *pipeCDPTransport {
	return &pipeCDPTransport{
		rwc:    rwc,
		reader: bufio.NewReaderSize(rwc, 64*1024),
	}
}

func (t *pipeCDPTransport) Call(ctx context.Context, method string, params any, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}
	t.callMu.Lock()
	defer t.callMu.Unlock()

	if t.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}
	id := t.nextID.Add(1)
	rawReq, err := json.Marshal(cdpRPCRequest{
		ID:     id,
		Method: method,
		Params: params,
	})
	if err != nil {
		return fmt.Errorf("devtools: marshal cdp pipe request: %w", err)
	}
	frame := append(rawReq, 0)
	if _, err := t.rwc.Write(frame); err != nil {
		if t.closed.Load() {
			return ports.ErrBrowserSessionClosed
		}
		return fmt.Errorf("%w: cdp pipe write failed", ports.ErrBackendUnavailable)
	}

	type readResult struct {
		line []byte
		err  error
	}
	for {
		ch := make(chan readResult, 1)
		go func() {
			line, rErr := t.reader.ReadBytes(0)
			ch <- readResult{line: line, err: rErr}
		}()

		var payload []byte
		select {
		case <-ctx.Done():
			_ = t.Close()
			return ctx.Err()
		case res := <-ch:
			if res.err != nil {
				if t.closed.Load() {
					return ports.ErrBrowserSessionClosed
				}
				return fmt.Errorf("%w: cdp pipe read failed", ports.ErrBackendUnavailable)
			}
			payload = bytes.TrimSuffix(res.line, []byte{0})
		}

		var resp cdpRPCResponse
		if err := json.Unmarshal(payload, &resp); err != nil {
			continue
		}
		if resp.ID != id {
			continue
		}
		if resp.Error != nil {
			return fmt.Errorf("devtools: cdp %s error (%d)", method, resp.Error.Code)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("devtools: decode cdp %s result: %w", method, err)
			}
		}
		return nil
	}
}

func (t *pipeCDPTransport) Close() error {
	if t.closed.Swap(true) {
		return nil
	}
	return t.rwc.Close()
}

// fetchCDPJSONList queries GET <baseHTTPURL>/json/list over the loopback HTTP client.
func fetchCDPJSONList(ctx context.Context, client *http.Client, baseHTTPURL string) ([]cdpTarget, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseHTTPURL+"/json/list", nil)
	if err != nil {
		return nil, fmt.Errorf("%w: build json/list request", ports.ErrBackendUnavailable)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("%w: cdp json/list failed", ports.ErrBackendUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusForbidden {
		return nil, ports.ErrNonLoopbackDevToolsRefused
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: cdp json/list returned status %d", ports.ErrBackendUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCDPHTTPBodyBytes+1))
	if err != nil || len(body) > maxCDPHTTPBodyBytes {
		return nil, fmt.Errorf("%w: cdp json/list body unreadable", ports.ErrBackendUnavailable)
	}
	var targets []cdpTarget
	if err := json.Unmarshal(body, &targets); err != nil {
		return nil, fmt.Errorf("%w: cdp json/list decode failed", ports.ErrBackendUnavailable)
	}
	return targets, nil
}

// fetchCDPVersion queries GET <baseHTTPURL>/json/version over the loopback HTTP client.
func fetchCDPVersion(ctx context.Context, client *http.Client, baseHTTPURL string) (cdpVersion, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseHTTPURL+"/json/version", nil)
	if err != nil {
		return cdpVersion{}, fmt.Errorf("%w: build json/version request", ports.ErrBackendUnavailable)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) {
			return cdpVersion{}, err
		}
		if ctx.Err() != nil {
			return cdpVersion{}, ctx.Err()
		}
		return cdpVersion{}, fmt.Errorf("%w: cdp json/version failed", ports.ErrBackendUnavailable)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusForbidden {
		return cdpVersion{}, ports.ErrNonLoopbackDevToolsRefused
	}
	if resp.StatusCode != http.StatusOK {
		return cdpVersion{}, fmt.Errorf("%w: cdp json/version returned status %d", ports.ErrBackendUnavailable, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCDPHTTPBodyBytes+1))
	if err != nil || len(body) > maxCDPHTTPBodyBytes {
		return cdpVersion{}, fmt.Errorf("%w: cdp json/version body unreadable", ports.ErrBackendUnavailable)
	}
	var v cdpVersion
	if err := json.Unmarshal(body, &v); err != nil {
		return cdpVersion{}, fmt.Errorf("%w: cdp json/version decode failed", ports.ErrBackendUnavailable)
	}
	return v, nil
}

func activateCDPTab(ctx context.Context, client *http.Client, baseHTTPURL, tabID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseHTTPURL+"/json/activate/"+url.PathEscape(tabID), nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	return resp.Body.Close()
}

// CDP Accessibility.getFullAXTree wire structures.
type cdpAXValue struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
}

type cdpAXProperty struct {
	Name  string     `json:"name"`
	Value cdpAXValue `json:"value"`
}

type cdpAXNode struct {
	NodeID     string          `json:"nodeId"`
	Ignored    bool            `json:"ignored,omitempty"`
	Role       cdpAXValue      `json:"role"`
	Name       cdpAXValue      `json:"name"`
	Value      cdpAXValue      `json:"value"`
	Properties []cdpAXProperty `json:"properties,omitempty"`
}

type cdpAXTreeResult struct {
	Nodes []cdpAXNode `json:"nodes"`
}

func axString(v cdpAXValue) string {
	switch val := v.Value.(type) {
	case string:
		return val
	default:
		return ""
	}
}

func normalizeAXTree(raw []cdpAXNode) (title string, nodes []ports.BrowserNode) {
	out := make([]ports.BrowserNode, 0, len(raw))
	seq := 0
	for _, n := range raw {
		if n.Ignored {
			continue
		}
		role := strings.TrimSpace(axString(n.Role))
		name := axString(n.Name)
		val := axString(n.Value)

		if strings.EqualFold(role, "RootWebArea") {
			if name != "" {
				title = name
			}
			continue
		}

		ref := strings.TrimSpace(n.NodeID)
		if ref == "" {
			seq++
			ref = fmt.Sprintf("e%d", seq)
		}
		bn := ports.BrowserNode{
			Ref:   ref,
			Role:  role,
			Name:  name,
			Value: val,
		}
		for _, prop := range n.Properties {
			switch strings.ToLower(strings.TrimSpace(prop.Name)) {
			case "disabled":
				if b, ok := prop.Value.Value.(bool); ok {
					bn.Disabled = b
				}
			case "checked":
				if b, ok := prop.Value.Value.(bool); ok {
					v := b
					bn.Checked = &v
				}
			}
		}
		if ports.IsSensitiveBrowserNode(bn) {
			bn.Sensitive = true
			if bn.InputType == "" && strings.Contains(strings.ToLower(bn.Name), "password") {
				bn.InputType = "password"
			}
			bn.Value = ""
		}
		out = append(out, bn)
	}
	return title, ports.MaskSensitiveBrowserNodes(out)
}
