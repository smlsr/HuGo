// Package mcphttp implements the Streamable HTTP (MCP 2025-03-26) and legacy
// HTTP+SSE (MCP 2024-11-05) client transports for HUGO's MCP host (ticket MCP-HTTP).
//
// Sessions implement ports.MCPSession, resolve header secret references via
// ports.Secrets without leaking secret material into errors or logs, enforce a
// 30 s default call timeout, and classify failures into auth_required,
// unreachable, timeout, and protocol.
package mcphttp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultTimeout is the default connect and per-RPC timeout (30 s).
	DefaultTimeout = 30 * time.Second

	// DefaultProtocolVersion is the MCP protocol version advertised during initialize.
	DefaultProtocolVersion = "2025-03-26"

	// LegacySSEProtocolVersion is the MCP protocol version advertised for legacy SSE.
	LegacySSEProtocolVersion = "2024-11-05"

	// ClientName is the clientInfo.name sent during MCP initialize.
	ClientName = "hugo"

	// LogEvent is the canonical structured log event name for MCP-HTTP.
	LogEvent = "mcp.mcp_http"

	// MaxResponseBytes caps any single HTTP/SSE response payload read from a remote MCP server.
	MaxResponseBytes = 16 << 20 // 16 MiB

	maxErrorBodyBytes  = 4 << 10 // 4 KiB
	maxPaginationPages = 100
	maxRedirects       = 5
	closeDeleteTimeout = 2 * time.Second

	headerSessionID       = "Mcp-Session-Id"
	headerProtocolVersion = "MCP-Protocol-Version"
)

// ErrorClass categorizes remote MCP transport failures for UI fix actions,
// reconnect handling, and OAuth discovery.
type ErrorClass string

const (
	// ErrorClassAuthRequired indicates HTTP 401/403 or missing credential secret.
	ErrorClassAuthRequired ErrorClass = "auth_required"
	// ErrorClassUnreachable indicates network/connection refusal, DNS failure, or 502/503.
	ErrorClassUnreachable ErrorClass = "unreachable"
	// ErrorClassTimeout indicates a connect or RPC deadline expiration or 408/504.
	ErrorClassTimeout ErrorClass = "timeout"
	// ErrorClassProtocol indicates malformed JSON-RPC/SSE framing, invalid URL/redirect, or unexpected status.
	ErrorClassProtocol ErrorClass = "protocol"
)

// FixAction values recommended to UI/CLI callers on classified transport errors.
const (
	FixActionFixKeys  = "fix_keys"
	FixActionSignIn   = "sign_in"
	FixActionTryAgain = "try_again"
)

var (
	// ErrAuthRequired matches any TransportError with Class == ErrorClassAuthRequired.
	ErrAuthRequired = errors.New("mcp http: auth_required")
	// ErrUnreachable matches any TransportError with Class == ErrorClassUnreachable.
	ErrUnreachable = errors.New("mcp http: unreachable")
	// ErrTimeout matches any TransportError with Class == ErrorClassTimeout.
	ErrTimeout = errors.New("mcp http: timeout")
	// ErrProtocol matches any TransportError with Class == ErrorClassProtocol.
	ErrProtocol = errors.New("mcp http: protocol")
)

// TransportError describes a classified remote MCP transport failure.
// HeaderNames lists header keys the caller/operator should inspect or refresh;
// header values and secrets are never included.
type TransportError struct {
	Class            ErrorClass
	StatusCode       int
	HeaderNames      []string
	WWWAuthenticate  string
	ResourceMetadata string
	FixAction        string
	Message          string
	Err              error
}

// Error implements the error interface without ever exposing secret values.
func (e *TransportError) Error() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("mcp http: ")
	if e.Class != "" {
		b.WriteString(string(e.Class))
	} else {
		b.WriteString(string(ErrorClassProtocol))
	}
	if e.StatusCode > 0 {
		fmt.Fprintf(&b, " (HTTP %d)", e.StatusCode)
	}
	if e.Message != "" {
		b.WriteString(": ")
		b.WriteString(e.Message)
	}
	if len(e.HeaderNames) > 0 {
		fmt.Fprintf(&b, " [check headers: %s]", strings.Join(e.HeaderNames, ", "))
	}
	return b.String()
}

// Unwrap allows errors.Is matching against both the class sentinel
// (ErrAuthRequired, ErrUnreachable, ErrTimeout, ErrProtocol) and underlying
// errors (such as context.DeadlineExceeded or ports.ErrUnknownTool).
func (e *TransportError) Unwrap() []error {
	if e == nil {
		return nil
	}
	var out []error
	if sentinel := classSentinel(e.Class); sentinel != nil {
		out = append(out, sentinel)
	}
	if e.Err != nil {
		out = append(out, e.Err)
	}
	return out
}

func classSentinel(c ErrorClass) error {
	switch c {
	case ErrorClassAuthRequired:
		return ErrAuthRequired
	case ErrorClassUnreachable:
		return ErrUnreachable
	case ErrorClassTimeout:
		return ErrTimeout
	case ErrorClassProtocol:
		return ErrProtocol
	default:
		return nil
	}
}

// AsTransportError extracts the first *TransportError in err's chain.
func AsTransportError(err error) (*TransportError, bool) {
	var te *TransportError
	if errors.As(err, &te) && te != nil {
		return te, true
	}
	return nil, false
}

// Classify returns the ErrorClass for err. When err already wraps a
// *TransportError, its Class is returned directly; otherwise standard Go
// timeout, network, and protocol errors are classified deterministically.
func Classify(err error) ErrorClass {
	if err == nil {
		return ""
	}
	if te, ok := AsTransportError(err); ok && te.Class != "" {
		return te.Class
	}
	switch {
	case errors.Is(err, ErrAuthRequired):
		return ErrorClassAuthRequired
	case errors.Is(err, ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		return ErrorClassTimeout
	case errors.Is(err, ErrUnreachable):
		return ErrorClassUnreachable
	case errors.Is(err, ErrProtocol):
		return ErrorClassProtocol
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		if netErr.Timeout() {
			return ErrorClassTimeout
		}
		return ErrorClassUnreachable
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return ErrorClassUnreachable
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsTimeout {
			return ErrorClassTimeout
		}
		return ErrorClassUnreachable
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if urlErr.Timeout() {
			return ErrorClassTimeout
		}
		if errors.Is(urlErr.Err, context.DeadlineExceeded) {
			return ErrorClassTimeout
		}
		if te, ok := AsTransportError(urlErr.Err); ok {
			return te.Class
		}
		return ErrorClassUnreachable
	}
	return ErrorClassProtocol
}

// ServerInfo describes the server metadata returned during MCP initialize.
type ServerInfo struct {
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
}

// Option customizes Connect, DialStreamableHTTP, DialSSE, and NewDialer.
type Option func(*dialOptions)

type dialOptions struct {
	httpClient      *http.Client
	secrets         ports.Secrets
	resolvedHeaders map[string]string
	hasResolvedHdrs bool
	timeout         time.Duration
	logger          *slog.Logger
	tracer          trace.Tracer
	accountID       string
	botID           string
	runID           string
}

// WithHTTPClient overrides the underlying *http.Client used for MCP requests.
// The provided client is shallow-copied so caller state is never mutated;
// redirect origin/scheme safety is still enforced.
func WithHTTPClient(c *http.Client) Option {
	return func(o *dialOptions) {
		if c != nil {
			o.httpClient = c
		}
	}
}

// WithSecrets supplies a ports.Secrets store used to resolve secret references
// in ServerConfig.Headers when already-resolved headers are not provided.
func WithSecrets(s ports.Secrets) Option {
	return func(o *dialOptions) {
		o.secrets = s
	}
}

// WithHeaders provides already-resolved HTTP headers for the session (for
// example, headers resolved by registry.Manager or an OAuth token provider).
func WithHeaders(headers map[string]string) Option {
	return func(o *dialOptions) {
		o.hasResolvedHdrs = true
		if len(headers) == 0 {
			o.resolvedHeaders = nil
			return
		}
		cp := make(map[string]string, len(headers))
		for k, v := range headers {
			cp[k] = v
		}
		o.resolvedHeaders = cp
	}
}

// WithTimeout overrides the connect and per-call timeout. Defaults to
// cfg.Timeout when positive, otherwise DefaultTimeout (30 s).
func WithTimeout(d time.Duration) Option {
	return func(o *dialOptions) {
		if d > 0 {
			o.timeout = d
		}
	}
}

// WithLogger injects the structured logger used for mcp.mcp_http events.
func WithLogger(l *slog.Logger) Option {
	return func(o *dialOptions) {
		o.logger = l
	}
}

// WithTracer injects an OpenTelemetry tracer for MCP HTTP spans.
func WithTracer(tr trace.Tracer) Option {
	return func(o *dialOptions) {
		if tr != nil {
			o.tracer = tr
		}
	}
}

// WithLogContext attaches optional non-secret correlation IDs (account, bot, run)
// emitted on structured mcp.mcp_http log records.
func WithLogContext(accountID, botID, runID string) Option {
	return func(o *dialOptions) {
		o.accountID = strings.TrimSpace(accountID)
		o.botID = strings.TrimSpace(botID)
		o.runID = strings.TrimSpace(runID)
	}
}

// NewDialer returns a registry.Dialer capable of opening both streamable-http
// and sse MCP sessions using the resolved headers supplied by registry.Manager.
func NewDialer(opts ...Option) registry.Dialer {
	baseOpts := append([]Option(nil), opts...)
	return func(ctx context.Context, cfg registry.ServerConfig, _ map[string]string, headers map[string]string) (ports.MCPSession, error) {
		callOpts := make([]Option, 0, len(baseOpts)+1)
		callOpts = append(callOpts, baseOpts...)
		callOpts = append(callOpts, WithHeaders(headers))
		return Connect(ctx, cfg, callOpts...)
	}
}

// Register binds the MCP-HTTP dialer onto mgr for both streamable-http and sse
// transports.
func Register(mgr *registry.Manager, opts ...Option) error {
	if mgr == nil {
		return fmt.Errorf("%w: manager must not be nil", ports.ErrInvalidInput)
	}
	d := NewDialer(opts...)
	if err := mgr.RegisterDialer(registry.TransportStreamableHTTP, d); err != nil {
		return err
	}
	return mgr.RegisterDialer(registry.TransportSSE, d)
}

// DialStreamableHTTP connects to cfg using the Streamable HTTP transport.
func DialStreamableHTTP(ctx context.Context, cfg registry.ServerConfig, opts ...Option) (*Session, error) {
	cfg.Transport = registry.TransportStreamableHTTP
	return Connect(ctx, cfg, opts...)
}

// DialSSE connects to cfg using the legacy HTTP+SSE transport.
func DialSSE(ctx context.Context, cfg registry.ServerConfig, opts ...Option) (*Session, error) {
	cfg.Transport = registry.TransportSSE
	return Connect(ctx, cfg, opts...)
}

// Session is a live client session to a remote MCP server over either
// Streamable HTTP or legacy HTTP+SSE. It implements ports.MCPSession and is
// safe for concurrent use.
type Session struct {
	transport       registry.Transport
	endpointURL     *url.URL
	postURL         *url.URL
	redactedURL     string
	headers         http.Header
	authHeaderNames []string
	secretValues    []string
	timeout         time.Duration
	client          *http.Client
	logger          *slog.Logger
	tracer          trace.Tracer
	accountID       string
	botID           string
	runID           string

	nextID atomic.Int64

	mu              sync.RWMutex
	closed          bool
	sessionID       string
	protocolVersion string
	serverInfo      ServerInfo

	// Legacy SSE stream state (populated only when transport == TransportSSE).
	sseMu     sync.Mutex
	sseCancel context.CancelFunc
	sseBody   io.ReadCloser
	sseDone   chan struct{}
	sseErr    error
	pending   map[int64]chan rpcOutcome
}

var _ ports.MCPSession = (*Session)(nil)

type rpcOutcome struct {
	resp *jsonRPCResponse
	err  error
}

type jsonRPCRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      *int64 `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type jsonRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *jsonRPCError   `json:"error,omitempty"`
}

type jsonRPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// Connect dials a remote MCP server using cfg.Transport ("streamable-http" or
// "sse"), resolves header secret references if needed, completes the MCP
// initialize + notifications/initialized handshake, and returns an active
// *Session implementing ports.MCPSession.
func Connect(ctx context.Context, cfg registry.ServerConfig, opts ...Option) (*Session, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	o := dialOptions{
		tracer: otel.Tracer("github.com/hugo-ai/hugo/internal/mcp/http"),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}

	transport := cfg.Transport
	if transport == "" {
		transport = registry.TransportStreamableHTTP
	}
	if transport != registry.TransportStreamableHTTP && transport != registry.TransportSSE {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: fmt.Sprintf("unsupported remote HTTP transport %q", transport),
			Err:     registry.ErrTransportUnsupported,
		}
	}

	endpointURL, err := parseAndValidateEndpointURL(cfg.URL)
	if err != nil {
		return nil, err
	}

	timeout := resolveTimeout(cfg.Timeout, o.timeout)
	accountID := o.accountID
	if accountID == "" {
		accountID = strings.TrimSpace(cfg.AccountID)
	}
	if accountID == "" {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			accountID = acct
		}
	}

	resolvedMap, secretValues, headerNames, err := resolveSessionHeaders(ctx, cfg, o)
	if err != nil {
		emitLog(ctx, o.logger, accountID, o.botID, o.runID, "connect_failed", transport, "connect", redactURL(endpointURL), Classify(err))
		return nil, err
	}

	hdrs, err := buildHTTPHeader(resolvedMap)
	if err != nil {
		emitLog(ctx, o.logger, accountID, o.botID, o.runID, "connect_failed", transport, "connect", redactURL(endpointURL), Classify(err))
		return nil, err
	}

	httpClient := buildHTTPClient(o.httpClient, endpointURL)

	ctx, span := o.tracer.Start(ctx, "mcp.http.connect",
		trace.WithAttributes(
			attribute.String("mcp.transport", string(transport)),
		),
	)
	defer span.End()

	s := &Session{
		transport:       transport,
		endpointURL:     endpointURL,
		postURL:         endpointURL,
		redactedURL:     redactURL(endpointURL),
		headers:         hdrs,
		authHeaderNames: headerNames,
		secretValues:    secretValues,
		timeout:         timeout,
		client:          httpClient,
		logger:          o.logger,
		tracer:          o.tracer,
		accountID:       accountID,
		botID:           o.botID,
		runID:           o.runID,
	}

	connectCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	if transport == registry.TransportSSE {
		if err := s.openSSEStream(connectCtx); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, string(Classify(err)))
			s.logEvent(ctx, "connect_failed", "connect", Classify(err))
			return nil, err
		}
	}

	if err := s.handshake(connectCtx); err != nil {
		_ = s.Close()
		span.RecordError(err)
		span.SetStatus(codes.Error, string(Classify(err)))
		s.logEvent(ctx, "connect_failed", "connect", Classify(err))
		return nil, err
	}

	s.logEvent(ctx, "connected", "connect", "")
	return s, nil
}

// SessionID returns the Mcp-Session-Id assigned by the remote server, if any.
func (s *Session) SessionID() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sessionID
}

// ProtocolVersion returns the negotiated MCP protocol version.
func (s *Session) ProtocolVersion() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.protocolVersion
}

// ServerInfo returns the server metadata negotiated during initialize.
func (s *Session) ServerInfo() ServerInfo {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.serverInfo
}

// Timeout returns the effective per-call timeout configured on the session.
func (s *Session) Timeout() time.Duration {
	return s.timeout
}

// Ping sends an MCP JSON-RPC ping to verify session liveness.
func (s *Session) Ping(ctx context.Context) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}
	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	_, err := s.rpcCall(callCtx, "ping", nil)
	return err
}

// Tools returns all tools advertised by the remote MCP server, following
// MCP cursor pagination when nextCursor is returned.
func (s *Session) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "mcp.http.tools_list",
		trace.WithAttributes(attribute.String("mcp.transport", string(s.transport))),
	)
	defer span.End()

	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	all := make([]ports.MCPTool, 0)
	var cursor string
	for page := 0; ; page++ {
		if page >= maxPaginationPages {
			pErr := s.protocolErr("tools/list pagination exceeded maximum page limit", nil)
			span.RecordError(pErr)
			span.SetStatus(codes.Error, string(ErrorClassProtocol))
			s.logEvent(ctx, "tools_list_failed", "tools/list", ErrorClassProtocol)
			return nil, pErr
		}
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		raw, err := s.rpcCall(callCtx, "tools/list", params)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, string(Classify(err)))
			s.logEvent(ctx, "tools_list_failed", "tools/list", Classify(err))
			return nil, err
		}
		var result struct {
			Tools      []ports.MCPTool `json:"tools"`
			NextCursor string          `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			pErr := s.protocolErr("invalid tools/list result payload", err)
			span.RecordError(pErr)
			span.SetStatus(codes.Error, string(ErrorClassProtocol))
			s.logEvent(ctx, "tools_list_failed", "tools/list", ErrorClassProtocol)
			return nil, pErr
		}
		all = append(all, result.Tools...)
		if strings.TrimSpace(result.NextCursor) == "" || result.NextCursor == cursor {
			break
		}
		cursor = result.NextCursor
	}
	s.logEvent(ctx, "tools_list_ok", "tools/list", "")
	return all, nil
}

// Call invokes a remote MCP tool with args under the configured call timeout.
func (s *Session) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(name) == "" {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "tool name must be non-empty",
			Err:     ports.ErrInvalidInput,
		}
	}
	if args == nil {
		args = map[string]any{}
	}

	ctx, span := s.tracer.Start(ctx, "mcp.http.tools_call",
		trace.WithAttributes(attribute.String("mcp.transport", string(s.transport))),
	)
	defer span.End()

	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	raw, err := s.rpcCall(callCtx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, string(Classify(err)))
		s.logEvent(ctx, "tools_call_failed", "tools/call", Classify(err))
		return nil, err
	}

	var res ports.MCPToolResult
	if err := json.Unmarshal(raw, &res); err != nil {
		pErr := s.protocolErr("invalid tools/call result payload", err)
		span.RecordError(pErr)
		span.SetStatus(codes.Error, string(ErrorClassProtocol))
		s.logEvent(ctx, "tools_call_failed", "tools/call", ErrorClassProtocol)
		return nil, pErr
	}
	s.logEvent(ctx, "tools_call_ok", "tools/call", "")
	return &res, nil
}

// Resources returns all resources exposed by the remote MCP server.
func (s *Session) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "mcp.http.resources_list",
		trace.WithAttributes(attribute.String("mcp.transport", string(s.transport))),
	)
	defer span.End()

	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	all := make([]ports.MCPResource, 0)
	var cursor string
	for page := 0; ; page++ {
		if page >= maxPaginationPages {
			pErr := s.protocolErr("resources/list pagination exceeded maximum page limit", nil)
			span.RecordError(pErr)
			span.SetStatus(codes.Error, string(ErrorClassProtocol))
			s.logEvent(ctx, "resources_list_failed", "resources/list", ErrorClassProtocol)
			return nil, pErr
		}
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		raw, err := s.rpcCall(callCtx, "resources/list", params)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, string(Classify(err)))
			s.logEvent(ctx, "resources_list_failed", "resources/list", Classify(err))
			return nil, err
		}
		var result struct {
			Resources  []ports.MCPResource `json:"resources"`
			NextCursor string              `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			pErr := s.protocolErr("invalid resources/list result payload", err)
			span.RecordError(pErr)
			span.SetStatus(codes.Error, string(ErrorClassProtocol))
			s.logEvent(ctx, "resources_list_failed", "resources/list", ErrorClassProtocol)
			return nil, pErr
		}
		all = append(all, result.Resources...)
		if strings.TrimSpace(result.NextCursor) == "" || result.NextCursor == cursor {
			break
		}
		cursor = result.NextCursor
	}
	s.logEvent(ctx, "resources_list_ok", "resources/list", "")
	return all, nil
}

// ReadResource fetches the contents of the resource identified by uri.
func (s *Session) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(uri) == "" {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "resource uri must be non-empty",
			Err:     ports.ErrInvalidInput,
		}
	}
	ctx, span := s.tracer.Start(ctx, "mcp.http.resources_read",
		trace.WithAttributes(attribute.String("mcp.transport", string(s.transport))),
	)
	defer span.End()

	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	raw, err := s.rpcCall(callCtx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, string(Classify(err)))
		s.logEvent(ctx, "resources_read_failed", "resources/read", Classify(err))
		return nil, err
	}
	var result struct {
		Contents []ports.MCPResourceContents `json:"contents"`
	}
	if err := json.Unmarshal(raw, &result); err != nil {
		pErr := s.protocolErr("invalid resources/read result payload", err)
		span.RecordError(pErr)
		span.SetStatus(codes.Error, string(ErrorClassProtocol))
		s.logEvent(ctx, "resources_read_failed", "resources/read", ErrorClassProtocol)
		return nil, pErr
	}
	s.logEvent(ctx, "resources_read_ok", "resources/read", "")
	return result.Contents, nil
}

// Prompts returns all prompt templates advertised by the remote MCP server.
func (s *Session) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	ctx, span := s.tracer.Start(ctx, "mcp.http.prompts_list",
		trace.WithAttributes(attribute.String("mcp.transport", string(s.transport))),
	)
	defer span.End()

	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	all := make([]ports.MCPPrompt, 0)
	var cursor string
	for page := 0; ; page++ {
		if page >= maxPaginationPages {
			pErr := s.protocolErr("prompts/list pagination exceeded maximum page limit", nil)
			span.RecordError(pErr)
			span.SetStatus(codes.Error, string(ErrorClassProtocol))
			s.logEvent(ctx, "prompts_list_failed", "prompts/list", ErrorClassProtocol)
			return nil, pErr
		}
		var params any
		if cursor != "" {
			params = map[string]any{"cursor": cursor}
		}
		raw, err := s.rpcCall(callCtx, "prompts/list", params)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, string(Classify(err)))
			s.logEvent(ctx, "prompts_list_failed", "prompts/list", Classify(err))
			return nil, err
		}
		var result struct {
			Prompts    []ports.MCPPrompt `json:"prompts"`
			NextCursor string            `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			pErr := s.protocolErr("invalid prompts/list result payload", err)
			span.RecordError(pErr)
			span.SetStatus(codes.Error, string(ErrorClassProtocol))
			s.logEvent(ctx, "prompts_list_failed", "prompts/list", ErrorClassProtocol)
			return nil, pErr
		}
		all = append(all, result.Prompts...)
		if strings.TrimSpace(result.NextCursor) == "" || result.NextCursor == cursor {
			break
		}
		cursor = result.NextCursor
	}
	s.logEvent(ctx, "prompts_list_ok", "prompts/list", "")
	return all, nil
}

// Close terminates the session and releases all underlying network resources.
// Close is safe to call concurrently and is idempotent.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	sid := s.sessionID
	s.mu.Unlock()

	if s.transport == registry.TransportSSE {
		s.sseMu.Lock()
		cancel := s.sseCancel
		body := s.sseBody
		done := s.sseDone
		s.sseCancel = nil
		s.sseBody = nil
		if s.sseErr == nil {
			s.sseErr = ports.ErrMCPSessionClosed
		}
		s.failAllPendingLocked(ports.ErrMCPSessionClosed)
		s.sseMu.Unlock()

		if cancel != nil {
			cancel()
		}
		if body != nil {
			_ = body.Close()
		}
		if done != nil {
			<-done
		}
		s.logEvent(context.Background(), "closed", "close", "")
		return nil
	}

	if sid != "" {
		delCtx, cancel := context.WithTimeout(context.Background(), closeDeleteTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(delCtx, http.MethodDelete, s.endpointURL.String(), nil)
		if err == nil {
			s.applyHeaders(req, false)
			req.Header.Set(headerSessionID, sid)
			if resp, doErr := s.client.Do(req); doErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
				_ = resp.Body.Close()
			}
		}
	}

	s.logEvent(context.Background(), "closed", "close", "")
	return nil
}

func (s *Session) checkOpen(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return &TransportError{
					Class:     ErrorClassTimeout,
					FixAction: FixActionTryAgain,
					Message:   "context deadline exceeded",
					Err:       context.DeadlineExceeded,
				}
			}
			return err
		}
	}
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return ports.ErrMCPSessionClosed
	}
	return nil
}

func (s *Session) handshake(ctx context.Context) error {
	protoVer := DefaultProtocolVersion
	if s.transport == registry.TransportSSE {
		protoVer = LegacySSEProtocolVersion
	}

	raw, err := s.rpcCall(ctx, "initialize", map[string]any{
		"protocolVersion": protoVer,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    ClientName,
			"version": buildinfo.FullVersion(),
		},
	})
	if err != nil {
		return err
	}

	var initRes struct {
		ProtocolVersion string     `json:"protocolVersion"`
		ServerInfo      ServerInfo `json:"serverInfo"`
	}
	if err := json.Unmarshal(raw, &initRes); err != nil {
		return s.protocolErr("invalid initialize result payload", err)
	}
	negotiated := strings.TrimSpace(initRes.ProtocolVersion)
	if negotiated == "" {
		negotiated = protoVer
	}

	s.mu.Lock()
	s.protocolVersion = negotiated
	s.serverInfo = initRes.ServerInfo
	s.mu.Unlock()

	return s.rpcNotify(ctx, "notifications/initialized", nil)
}

func (s *Session) rpcCall(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := s.nextID.Add(1)
	reqBody := jsonRPCRequest{
		JSONRPC: "2.0",
		ID:      &id,
		Method:  method,
		Params:  params,
	}

	var (
		rpcResp *jsonRPCResponse
		err     error
	)
	switch s.transport {
	case registry.TransportStreamableHTTP:
		rpcResp, err = s.doStreamableCall(ctx, id, reqBody)
	case registry.TransportSSE:
		rpcResp, err = s.doSSECall(ctx, id, reqBody)
	default:
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: fmt.Sprintf("unsupported transport %q", s.transport),
			Err:     registry.ErrTransportUnsupported,
		}
	}
	if err != nil {
		return nil, err
	}

	return s.extractRPCResult(method, rpcResp)
}

func (s *Session) rpcNotify(ctx context.Context, method string, params any) error {
	payload := jsonRPCRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  params,
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return s.protocolErr("marshal JSON-RPC notification", err)
	}

	targetURL := s.postURL.String()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(raw))
	if err != nil {
		return s.protocolErr("build JSON-RPC notification request", err)
	}
	s.applyHeaders(req, true)

	resp, err := s.client.Do(req)
	if err != nil {
		return s.classifyRequestError(ctx, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
	}()

	s.captureSessionID(resp)

	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
		return nil
	}
	return s.classifyHTTPStatus(resp)
}

func (s *Session) doStreamableCall(ctx context.Context, reqID int64, payload jsonRPCRequest) (*jsonRPCResponse, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, s.protocolErr("marshal JSON-RPC request", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.postURL.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, s.protocolErr("build JSON-RPC HTTP request", err)
	}
	s.applyHeaders(req, true)

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, s.classifyRequestError(ctx, err)
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
	}()

	s.captureSessionID(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, s.classifyHTTPStatus(resp)
	}
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		return nil, s.protocolErr(fmt.Sprintf("unexpected HTTP %d with no JSON-RPC response body", resp.StatusCode), nil)
	}

	mediaType := parseMediaType(resp.Header.Get("Content-Type"))
	switch mediaType {
	case "application/json", "":
		return s.decodeJSONBody(resp.Body, reqID)
	case "text/event-stream":
		return s.decodeSSEResponseBody(ctx, resp.Body, reqID)
	default:
		return nil, s.protocolErr(fmt.Sprintf("unexpected Content-Type %q", mediaType), nil)
	}
}

func (s *Session) openSSEStream(connectCtx context.Context) error {
	streamCtx, streamCancel := context.WithCancel(context.Background())

	// Cancel the GET handshake if connectCtx expires before headers + endpoint arrive.
	// Using context.AfterFunc guarantees that once stopWatch() returns true, the
	// callback will never fire and cannot cancel the established SSE stream.
	var timedOut atomic.Bool
	stopWatch := context.AfterFunc(connectCtx, func() {
		timedOut.Store(true)
		streamCancel()
	})

	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, s.endpointURL.String(), nil)
	if err != nil {
		stopWatch()
		streamCancel()
		return s.protocolErr("build SSE GET request", err)
	}
	s.applyHeaders(req, false)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Cache-Control", "no-cache")

	resp, err := s.client.Do(req)
	if err != nil {
		stopWatch()
		streamCancel()
		if timedOut.Load() || connectCtx.Err() != nil {
			return s.classifyRequestError(connectCtx, connectCtx.Err())
		}
		return s.classifyRequestError(connectCtx, err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		stopWatch()
		streamCancel()
		defer func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
			_ = resp.Body.Close()
		}()
		return s.classifyHTTPStatus(resp)
	}

	mediaType := parseMediaType(resp.Header.Get("Content-Type"))
	if mediaType != "text/event-stream" {
		stopWatch()
		streamCancel()
		_ = resp.Body.Close()
		return s.protocolErr(fmt.Sprintf("SSE endpoint returned unexpected Content-Type %q", mediaType), nil)
	}

	endpointCh := make(chan string, 1)
	doneCh := make(chan struct{})

	s.sseMu.Lock()
	s.sseCancel = streamCancel
	s.sseBody = resp.Body
	s.sseDone = doneCh
	s.pending = make(map[int64]chan rpcOutcome)
	s.sseMu.Unlock()

	go s.readSSELoop(resp.Body, endpointCh, doneCh)

	var rawEndpoint string
	select {
	case ep, ok := <-endpointCh:
		if !stopWatch() {
			_ = s.Close()
			return s.classifyRequestError(connectCtx, connectCtx.Err())
		}
		if !ok || strings.TrimSpace(ep) == "" {
			_ = s.Close()
			if timedOut.Load() || connectCtx.Err() != nil {
				return s.classifyRequestError(connectCtx, connectCtx.Err())
			}
			s.sseMu.Lock()
			sseErr := s.sseErr
			s.sseMu.Unlock()
			if sseErr != nil {
				return sseErr
			}
			return s.protocolErr("SSE stream closed before sending endpoint event", nil)
		}
		rawEndpoint = ep
	case <-connectCtx.Done():
		stopWatch()
		_ = s.Close()
		return s.classifyRequestError(connectCtx, connectCtx.Err())
	}

	resolvedPostURL, err := resolveSameOriginEndpoint(s.endpointURL, rawEndpoint)
	if err != nil {
		_ = s.Close()
		return err
	}
	s.postURL = resolvedPostURL
	return nil
}

func (s *Session) readSSELoop(body io.ReadCloser, endpointCh chan<- string, doneCh chan<- struct{}) {
	defer close(doneCh)
	defer func() { _ = body.Close() }()

	endpointSent := false
	sendEndpoint := func(val string) {
		if endpointSent {
			return
		}
		endpointSent = true
		endpointCh <- val
		close(endpointCh)
	}

	reader := bufio.NewReaderSize(body, 32*1024)
	err := readSSEEvents(reader, MaxResponseBytes, func(ev sseEvent) error {
		eventName := strings.ToLower(strings.TrimSpace(ev.Event))
		if eventName == "endpoint" {
			sendEndpoint(strings.TrimSpace(ev.Data))
			return nil
		}
		if eventName != "" && eventName != "message" {
			return nil
		}
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			return nil
		}
		var resp jsonRPCResponse
		if err := json.Unmarshal([]byte(data), &resp); err != nil {
			// Ignore non-JSON-RPC keepalives only if no ID; malformed JSON breaks protocol.
			return s.protocolErr("malformed JSON-RPC event on SSE stream", err)
		}
		id, hasID, err := parseRPCID(resp.ID)
		if err != nil || !hasID {
			// Server-initiated notification (no ID).
			return nil
		}
		s.deliverSSEOutcome(id, rpcOutcome{resp: &resp})
		return nil
	})

	if !endpointSent {
		close(endpointCh)
	}

	var termErr error
	if err != nil && !errors.Is(err, io.EOF) {
		if _, ok := AsTransportError(err); ok {
			termErr = err
		} else {
			termErr = &TransportError{
				Class:   ErrorClassUnreachable,
				Message: s.scrubText("SSE stream disconnected: "+err.Error(), false),
				Err:     err,
			}
		}
	} else if !endpointSent {
		termErr = s.protocolErr("SSE stream closed before sending endpoint event", nil)
	} else {
		termErr = &TransportError{
			Class:   ErrorClassUnreachable,
			Message: "SSE stream closed by server",
		}
	}

	s.sseMu.Lock()
	s.sseErr = termErr
	s.failAllPendingLocked(termErr)
	s.sseMu.Unlock()
}

func (s *Session) deliverSSEOutcome(id int64, outcome rpcOutcome) {
	s.sseMu.Lock()
	ch, ok := s.pending[id]
	if ok {
		delete(s.pending, id)
	}
	s.sseMu.Unlock()
	if ok {
		ch <- outcome
	}
}

func (s *Session) failAllPendingLocked(err error) {
	for id, ch := range s.pending {
		delete(s.pending, id)
		select {
		case ch <- rpcOutcome{err: err}:
		default:
		}
	}
}

func (s *Session) doSSECall(ctx context.Context, reqID int64, payload jsonRPCRequest) (*jsonRPCResponse, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, s.protocolErr("marshal JSON-RPC request", err)
	}

	ch := make(chan rpcOutcome, 1)
	s.sseMu.Lock()
	if s.sseErr != nil {
		err := s.sseErr
		s.sseMu.Unlock()
		return nil, err
	}
	s.pending[reqID] = ch
	s.sseMu.Unlock()

	cleanup := func() {
		s.sseMu.Lock()
		delete(s.pending, reqID)
		s.sseMu.Unlock()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.postURL.String(), bytes.NewReader(raw))
	if err != nil {
		cleanup()
		return nil, s.protocolErr("build SSE POST request", err)
	}
	s.applyHeaders(req, true)

	resp, err := s.client.Do(req)
	if err != nil {
		cleanup()
		return nil, s.classifyRequestError(ctx, err)
	}

	s.captureSessionID(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		cleanup()
		defer func() {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
			_ = resp.Body.Close()
		}()
		return nil, s.classifyHTTPStatus(resp)
	}

	// Standard legacy SSE servers return 202 Accepted / 204 No Content and deliver
	// the JSON-RPC response asynchronously on the GET SSE stream.
	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()

		select {
		case out := <-ch:
			if out.err != nil {
				return nil, out.err
			}
			if out.resp == nil {
				return nil, s.protocolErr("empty JSON-RPC outcome from SSE stream", nil)
			}
			if err := s.validateRPCResponse(out.resp, reqID); err != nil {
				return nil, err
			}
			return out.resp, nil
		case <-ctx.Done():
			cleanup()
			return nil, s.classifyRequestError(ctx, ctx.Err())
		}
	}

	// Hybrid server returned 200 OK inline on the POST response.
	cleanup()
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorBodyBytes))
		_ = resp.Body.Close()
	}()
	mediaType := parseMediaType(resp.Header.Get("Content-Type"))
	switch mediaType {
	case "application/json", "":
		return s.decodeJSONBody(resp.Body, reqID)
	case "text/event-stream":
		return s.decodeSSEResponseBody(ctx, resp.Body, reqID)
	default:
		return nil, s.protocolErr(fmt.Sprintf("unexpected Content-Type %q on SSE POST", mediaType), nil)
	}
}

func (s *Session) decodeJSONBody(r io.Reader, expectedID int64) (*jsonRPCResponse, error) {
	body, err := io.ReadAll(io.LimitReader(r, MaxResponseBytes+1))
	if err != nil {
		return nil, s.protocolErr("read JSON-RPC response body", err)
	}
	if len(body) > MaxResponseBytes {
		return nil, s.protocolErr("JSON-RPC response exceeds maximum allowed size", nil)
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, s.protocolErr("empty JSON-RPC response body", nil)
	}

	var resp jsonRPCResponse
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return nil, s.protocolErr("invalid JSON-RPC response JSON", err)
	}
	if err := s.validateRPCResponse(&resp, expectedID); err != nil {
		return nil, err
	}
	return &resp, nil
}

func (s *Session) decodeSSEResponseBody(ctx context.Context, r io.Reader, expectedID int64) (*jsonRPCResponse, error) {
	reader := bufio.NewReaderSize(r, 32*1024)
	var matched *jsonRPCResponse

	err := readSSEEvents(reader, MaxResponseBytes, func(ev sseEvent) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		eventName := strings.ToLower(strings.TrimSpace(ev.Event))
		if eventName != "" && eventName != "message" {
			return nil
		}
		data := strings.TrimSpace(ev.Data)
		if data == "" {
			return nil
		}
		var resp jsonRPCResponse
		if err := json.Unmarshal([]byte(data), &resp); err != nil {
			return s.protocolErr("invalid JSON-RPC payload inside SSE event", err)
		}
		id, hasID, err := parseRPCID(resp.ID)
		if err != nil || !hasID {
			// Skip server-initiated notifications in the stream.
			return nil
		}
		if id != expectedID {
			return nil
		}
		if err := s.validateRPCResponse(&resp, expectedID); err != nil {
			return err
		}
		matched = &resp
		return errStopSSEScan
	})
	if err != nil && !errors.Is(err, errStopSSEScan) {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, s.classifyRequestError(ctx, context.DeadlineExceeded)
		}
		if _, ok := AsTransportError(err); ok {
			return nil, err
		}
		return nil, s.protocolErr("read SSE JSON-RPC response stream", err)
	}
	if matched == nil {
		return nil, s.protocolErr("SSE stream ended without matching JSON-RPC response", nil)
	}
	return matched, nil
}

func (s *Session) validateRPCResponse(resp *jsonRPCResponse, expectedID int64) error {
	if resp.JSONRPC != "2.0" {
		return s.protocolErr(fmt.Sprintf("invalid jsonrpc version %q", resp.JSONRPC), nil)
	}
	id, hasID, err := parseRPCID(resp.ID)
	if err != nil || !hasID {
		return s.protocolErr("JSON-RPC response missing valid numeric id", err)
	}
	if id != expectedID {
		return s.protocolErr(fmt.Sprintf("JSON-RPC response id %d does not match request id %d", id, expectedID), nil)
	}
	if resp.Error == nil && len(bytes.TrimSpace(resp.Result)) == 0 {
		return s.protocolErr("JSON-RPC response missing both result and error", nil)
	}
	return nil
}

func (s *Session) extractRPCResult(method string, resp *jsonRPCResponse) (json.RawMessage, error) {
	if resp.Error != nil {
		msg := s.scrubText(strings.TrimSpace(resp.Error.Message), false)
		lower := strings.ToLower(msg)
		if method == "tools/call" && (strings.Contains(lower, strings.ToLower(ports.ErrUnknownTool.Error())) ||
			(resp.Error.Code == -32602 && strings.Contains(lower, "unknown") && strings.Contains(lower, "tool"))) {
			return nil, &TransportError{
				Class:   ErrorClassProtocol,
				Message: msg,
				Err:     fmt.Errorf("%w: %s", ports.ErrUnknownTool, msg),
			}
		}
		if method == "resources/read" && (resp.Error.Code == -32002 ||
			strings.Contains(lower, strings.ToLower(ports.ErrUnknownResource.Error())) ||
			(strings.Contains(lower, "unknown") && strings.Contains(lower, "resource"))) {
			return nil, &TransportError{
				Class:   ErrorClassProtocol,
				Message: msg,
				Err:     fmt.Errorf("%w: %s", ports.ErrUnknownResource, msg),
			}
		}
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: fmt.Sprintf("JSON-RPC error %d for %s: %s", resp.Error.Code, method, msg),
		}
	}
	return resp.Result, nil
}

func (s *Session) applyHeaders(req *http.Request, isJSONPost bool) {
	for k, vals := range s.headers {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	if isJSONPost {
		req.Header.Set("Content-Type", "application/json")
		if req.Header.Get("Accept") == "" {
			req.Header.Set("Accept", "application/json, text/event-stream")
		}
	}
	s.mu.RLock()
	sid := s.sessionID
	protoVer := s.protocolVersion
	s.mu.RUnlock()
	if sid != "" {
		req.Header.Set(headerSessionID, sid)
	}
	if protoVer != "" {
		req.Header.Set(headerProtocolVersion, protoVer)
	}
}

func (s *Session) captureSessionID(resp *http.Response) {
	if sid := strings.TrimSpace(resp.Header.Get(headerSessionID)); sid != "" {
		s.mu.Lock()
		s.sessionID = sid
		s.mu.Unlock()
	}
}

func (s *Session) classifyHTTPStatus(resp *http.Response) error {
	status := resp.StatusCode
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		wwwValues := resp.Header.Values("WWW-Authenticate")
		meta := parseWWWAuthenticate(wwwValues)
		hdrNames := authHeadersToCheck(s.authHeaderNames, meta.HasChallenge)
		fixAction := FixActionFixKeys
		if meta.ResourceMetadata != "" {
			fixAction = FixActionSignIn
		}
		msg := "authentication required by remote MCP server"
		if status == http.StatusForbidden {
			msg = "access forbidden by remote MCP server"
		}
		return &TransportError{
			Class:            ErrorClassAuthRequired,
			StatusCode:       status,
			HeaderNames:      hdrNames,
			WWWAuthenticate:  meta.SafeSummary,
			ResourceMetadata: meta.ResourceMetadata,
			FixAction:        fixAction,
			Message:          msg,
		}

	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return &TransportError{
			Class:      ErrorClassTimeout,
			StatusCode: status,
			FixAction:  FixActionTryAgain,
			Message:    fmt.Sprintf("remote MCP server timed out (%s)", http.StatusText(status)),
		}

	case http.StatusBadGateway, http.StatusServiceUnavailable:
		return &TransportError{
			Class:      ErrorClassUnreachable,
			StatusCode: status,
			FixAction:  FixActionTryAgain,
			Message:    fmt.Sprintf("remote MCP server unavailable (%s)", http.StatusText(status)),
		}

	default:
		snippet := readScrubbedErrorSnippet(resp.Body, s.secretValues)
		msg := fmt.Sprintf("unexpected HTTP status %d", status)
		if snippet != "" {
			msg = fmt.Sprintf("unexpected HTTP status %d: %s", status, snippet)
		}
		return &TransportError{
			Class:      ErrorClassProtocol,
			StatusCode: status,
			Message:    msg,
		}
	}
}

func (s *Session) classifyRequestError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if te, ok := AsTransportError(err); ok {
		return te
	}
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return &TransportError{
			Class:     ErrorClassTimeout,
			FixAction: FixActionTryAgain,
			Message:   fmt.Sprintf("request timed out after %s", s.timeout),
			Err:       context.DeadlineExceeded,
		}
	}
	if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
		return context.Canceled
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return &TransportError{
			Class:     ErrorClassTimeout,
			FixAction: FixActionTryAgain,
			Message:   "network timeout contacting remote MCP server",
			Err:       context.DeadlineExceeded,
		}
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if te, ok := AsTransportError(urlErr.Err); ok {
			return te
		}
		if urlErr.Timeout() {
			return &TransportError{
				Class:     ErrorClassTimeout,
				FixAction: FixActionTryAgain,
				Message:   "network timeout contacting remote MCP server",
				Err:       context.DeadlineExceeded,
			}
		}
	}
	return &TransportError{
		Class:     ErrorClassUnreachable,
		FixAction: FixActionTryAgain,
		Message:   s.scrubText("failed to reach remote MCP server: "+err.Error(), false),
		Err:       err,
	}
}

func (s *Session) protocolErr(msg string, cause error) error {
	safeMsg := s.scrubText(msg, false)
	return &TransportError{
		Class:   ErrorClassProtocol,
		Message: safeMsg,
		Err:     cause,
	}
}

func (s *Session) scrubText(text string, redactEmails bool) string {
	return scrubWithSecrets(text, s.secretValues, redactEmails)
}

func (s *Session) logEvent(ctx context.Context, outcome, op string, errClass ErrorClass) {
	emitLog(ctx, s.logger, s.accountID, s.botID, s.runID, outcome, s.transport, op, s.redactedURL, errClass)
}

func emitLog(ctx context.Context, logger *slog.Logger, accountID, botID, runID, outcome string, transport registry.Transport, op, redactedURL string, errClass ErrorClass) {
	if logger == nil {
		return
	}
	attrs := []any{
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("transport", string(transport)),
		slog.String("op", op),
		slog.String("url", redactedURL),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	}
	if errClass != "" {
		attrs = append(attrs, slog.String("error_class", string(errClass)))
	}
	logger.InfoContext(ctx, LogEvent, attrs...)
}

// --- SSE framing parser (supports \r\n, \n, multi-line data, bounded size) ---

type sseEvent struct {
	Event string
	Data  string
	ID    string
}

var errStopSSEScan = errors.New("mcp http: stop sse scan")

func readSSEEvents(r *bufio.Reader, maxEventBytes int, onEvent func(sseEvent) error) error {
	var (
		eventName string
		eventID   string
		dataLines []string
		eventSize int
	)

	flush := func() error {
		if len(dataLines) == 0 && eventName == "" {
			return nil
		}
		ev := sseEvent{
			Event: eventName,
			Data:  strings.Join(dataLines, "\n"),
			ID:    eventID,
		}
		eventName = ""
		eventID = ""
		dataLines = dataLines[:0]
		eventSize = 0
		if ev.Data == "" && ev.Event == "" {
			return nil
		}
		return onEvent(ev)
	}

	for {
		line, err := readBoundedSSELine(r, maxEventBytes)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}

		if line == "" {
			if fErr := flush(); fErr != nil {
				return fErr
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			continue
		}

		if strings.HasPrefix(line, ":") {
			if errors.Is(err, io.EOF) {
				return flush()
			}
			continue
		}

		field, value, hasColon := strings.Cut(line, ":")
		if hasColon && strings.HasPrefix(value, " ") {
			value = value[1:]
		}

		switch field {
		case "event":
			eventName = value
		case "data":
			eventSize += len(value) + 1
			if eventSize > maxEventBytes {
				return &TransportError{
					Class:   ErrorClassProtocol,
					Message: "SSE event exceeds maximum allowed size",
				}
			}
			dataLines = append(dataLines, value)
		case "id":
			eventID = value
		}

		if errors.Is(err, io.EOF) {
			return flush()
		}
	}
}

func readBoundedSSELine(r *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if len(frag) > 0 {
			if len(buf)+len(frag) > maxBytes {
				return "", &TransportError{
					Class:   ErrorClassProtocol,
					Message: "SSE line exceeds maximum allowed size",
				}
			}
			buf = append(buf, frag...)
		}
		if err != nil {
			return string(buf), err
		}
		if !isPrefix {
			return string(buf), nil
		}
	}
}

// --- URL, header, WWW-Authenticate, and secret-scrubbing helpers ---

var (
	placeholderRe    = regexp.MustCompile(`\$\{[^}]+\}`)
	headerKeyInvalid = regexp.MustCompile(`[\r\n\t :]`)
	wwwParamRe       = regexp.MustCompile(`(?i)\b([a-z0-9_-]+)\s*=\s*(?:"([^"]*)"|([^\s,]+))`)
)

func parseAndValidateEndpointURL(raw string) (*url.URL, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "remote MCP endpoint url is required",
			Err:     ports.ErrInvalidInput,
		}
	}
	if placeholderRe.MatchString(trimmed) {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "remote MCP endpoint url must not contain placeholder syntax",
			Err:     ports.ErrInvalidInput,
		}
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "invalid remote MCP endpoint url",
			Err:     ports.ErrInvalidInput,
		}
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: fmt.Sprintf("endpoint url scheme must be http or https, got %q", u.Scheme),
			Err:     ports.ErrInvalidInput,
		}
	}
	if u.Host == "" {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "endpoint url must include host",
			Err:     ports.ErrInvalidInput,
		}
	}
	if u.User != nil {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "endpoint url must not embed credentials; configure headers with secret refs",
			Err:     ports.ErrInvalidInput,
		}
	}
	return u, nil
}

func resolveSameOriginEndpoint(base *url.URL, rawEndpoint string) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawEndpoint)
	if trimmed == "" {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "SSE endpoint event had empty target",
		}
	}
	ref, err := url.Parse(trimmed)
	if err != nil {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "SSE endpoint event contained invalid url",
		}
	}
	resolved := base.ResolveReference(ref)
	if resolved.User != nil {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "SSE endpoint url must not embed credentials",
		}
	}
	if !sameOrigin(base, resolved) {
		return nil, &TransportError{
			Class:   ErrorClassProtocol,
			Message: "SSE endpoint url must match initial server origin",
		}
	}
	return resolved, nil
}

func sameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	if !strings.EqualFold(a.Scheme, b.Scheme) {
		return false
	}
	if !strings.EqualFold(a.Hostname(), b.Hostname()) {
		return false
	}
	return effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func buildHTTPClient(base *http.Client, origin *url.URL) *http.Client {
	var c http.Client
	if base != nil {
		c = *base
	} else {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext
		tr.TLSHandshakeTimeout = 10 * time.Second
		c.Transport = tr
	}
	// Per-request context deadlines enforce timeouts without aborting long-lived SSE GET streams.
	c.Timeout = 0

	callerRedirect := c.CheckRedirect
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxRedirects {
			return &TransportError{
				Class:   ErrorClassProtocol,
				Message: "too many HTTP redirects",
			}
		}
		if req.URL.User != nil {
			return &TransportError{
				Class:   ErrorClassProtocol,
				Message: "redirect url must not embed credentials",
			}
		}
		if origin.Scheme == "https" && !strings.EqualFold(req.URL.Scheme, "https") {
			return &TransportError{
				Class:   ErrorClassProtocol,
				Message: "refused HTTPS to HTTP redirect downgrade",
			}
		}
		if !sameOrigin(origin, req.URL) {
			return &TransportError{
				Class:   ErrorClassProtocol,
				Message: "refused cross-origin HTTP redirect",
			}
		}
		if callerRedirect != nil {
			return callerRedirect(req, via)
		}
		return nil
	}
	return &c
}

func resolveTimeout(cfgTimeout, optTimeout time.Duration) time.Duration {
	if optTimeout > 0 {
		return optTimeout
	}
	if cfgTimeout > 0 {
		return cfgTimeout
	}
	return DefaultTimeout
}

func resolveSessionHeaders(ctx context.Context, cfg registry.ServerConfig, o dialOptions) (map[string]string, []string, []string, error) {
	headerNameSet := make(map[string]struct{})
	addCandidateName := func(k string, sensitive bool) {
		ck := http.CanonicalHeaderKey(strings.TrimSpace(k))
		if ck == "" {
			return
		}
		if sensitive || isSensitiveHeader(ck) {
			headerNameSet[ck] = struct{}{}
		}
	}

	secretRefHeaders := make(map[string]struct{})
	for k, v := range cfg.Headers {
		_, _, hasRef := extractHeaderSecretRef(v)
		if hasRef {
			secretRefHeaders[http.CanonicalHeaderKey(strings.TrimSpace(k))] = struct{}{}
		}
		addCandidateName(k, hasRef)
	}

	if o.hasResolvedHdrs {
		secrets := make([]string, 0, len(o.resolvedHeaders))
		for k, v := range o.resolvedHeaders {
			ck := http.CanonicalHeaderKey(strings.TrimSpace(k))
			_, wasRef := secretRefHeaders[ck]
			addCandidateName(k, wasRef)
			if isSensitiveHeader(k) || wasRef {
				secrets = appendSecretTokens(secrets, v)
			}
		}
		return o.resolvedHeaders, secrets, sortedKeys(headerNameSet), nil
	}

	// Direct Connect path without pre-resolved headers: validate and resolve secret refs.
	resolved := make(map[string]string, len(cfg.Headers))
	secrets := make([]string, 0, len(cfg.Headers))
	for k, raw := range cfg.Headers {
		if strings.TrimSpace(k) == "" || headerKeyInvalid.MatchString(k) {
			return nil, nil, nil, &TransportError{
				Class:   ErrorClassProtocol,
				Message: fmt.Sprintf("invalid header name %q", k),
				Err:     ports.ErrInvalidInput,
			}
		}
		if strings.ContainsAny(raw, "\r\n") {
			return nil, nil, nil, &TransportError{
				Class:   ErrorClassProtocol,
				Message: fmt.Sprintf("header %q must not contain CR/LF", k),
				Err:     ports.ErrInvalidInput,
			}
		}
		if placeholderRe.MatchString(raw) {
			return nil, nil, nil, &TransportError{
				Class:   ErrorClassProtocol,
				Message: fmt.Sprintf("header %q must use a secret ref (keychain:/gsm:/env:), not placeholder syntax", k),
				Err:     ports.ErrInvalidInput,
			}
		}
		prefix, ref, hasRef := extractHeaderSecretRef(raw)
		if !hasRef {
			if isSensitiveHeader(k) {
				return nil, nil, nil, &TransportError{
					Class:       ErrorClassAuthRequired,
					HeaderNames: []string{http.CanonicalHeaderKey(strings.TrimSpace(k))},
					FixAction:   FixActionFixKeys,
					Message:     fmt.Sprintf("sensitive header %q must use a secret ref or WithHeaders", k),
					Err:         ports.ErrInvalidInput,
				}
			}
			resolved[k] = raw
			continue
		}
		if o.secrets == nil {
			return nil, nil, nil, &TransportError{
				Class:       ErrorClassAuthRequired,
				HeaderNames: []string{http.CanonicalHeaderKey(strings.TrimSpace(k))},
				FixAction:   FixActionFixKeys,
				Message:     fmt.Sprintf("secrets store is required to resolve header %q", k),
				Err:         ports.ErrInvalidInput,
			}
		}
		val, err := o.secrets.Get(ctx, ref)
		if err != nil {
			return nil, nil, nil, &TransportError{
				Class:       ErrorClassAuthRequired,
				HeaderNames: []string{http.CanonicalHeaderKey(strings.TrimSpace(k))},
				FixAction:   FixActionFixKeys,
				Message:     fmt.Sprintf("failed to resolve secret for header %q", k),
				Err:         sanitizeSecretErr(err),
			}
		}
		fullVal := prefix + val
		resolved[k] = fullVal
		secrets = appendSecretTokens(secrets, val)
		secrets = appendSecretTokens(secrets, fullVal)
	}

	return resolved, secrets, sortedKeys(headerNameSet), nil
}

func buildHTTPHeader(resolved map[string]string) (http.Header, error) {
	h := make(http.Header, len(resolved))
	for k, v := range resolved {
		name := strings.TrimSpace(k)
		if name == "" || headerKeyInvalid.MatchString(name) {
			return nil, &TransportError{
				Class:   ErrorClassProtocol,
				Message: fmt.Sprintf("invalid header name %q", name),
				Err:     ports.ErrInvalidInput,
			}
		}
		if strings.ContainsAny(v, "\r\n") {
			return nil, &TransportError{
				Class:   ErrorClassProtocol,
				Message: fmt.Sprintf("header %q value must not contain CR/LF", http.CanonicalHeaderKey(name)),
				Err:     ports.ErrInvalidInput,
			}
		}
		h.Set(name, v)
	}
	return h, nil
}

type wwwAuthMeta struct {
	HasChallenge     bool
	Scheme           string
	Realm            string
	ResourceMetadata string
	ErrorCode        string
	SafeSummary      string
}

func parseWWWAuthenticate(values []string) wwwAuthMeta {
	var meta wwwAuthMeta
	for _, raw := range values {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		meta.HasChallenge = true
		if meta.Scheme == "" {
			scheme, _, _ := strings.Cut(trimmed, " ")
			scheme = strings.TrimRight(strings.TrimSpace(scheme), ",")
			if scheme != "" && !strings.Contains(scheme, "=") {
				meta.Scheme = scheme
			}
		}
		for _, m := range wwwParamRe.FindAllStringSubmatch(trimmed, -1) {
			if len(m) < 4 {
				continue
			}
			key := strings.ToLower(m[1])
			val := m[2]
			if val == "" {
				val = m[3]
			}
			switch key {
			case "realm":
				if meta.Realm == "" {
					meta.Realm = telemetry.ScrubString(val, true)
				}
			case "resource_metadata":
				if meta.ResourceMetadata == "" {
					if u, err := url.Parse(strings.TrimSpace(val)); err == nil &&
						(u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.User == nil {
						meta.ResourceMetadata = u.String()
					}
				}
			case "error":
				if meta.ErrorCode == "" {
					meta.ErrorCode = telemetry.ScrubString(val, true)
				}
			}
		}
	}

	if meta.HasChallenge {
		parts := make([]string, 0, 3)
		scheme := meta.Scheme
		if scheme == "" {
			scheme = "Bearer"
		}
		if meta.Realm != "" {
			parts = append(parts, fmt.Sprintf(`realm="%s"`, meta.Realm))
		}
		if meta.ResourceMetadata != "" {
			parts = append(parts, fmt.Sprintf(`resource_metadata="%s"`, meta.ResourceMetadata))
		}
		if meta.ErrorCode != "" {
			parts = append(parts, fmt.Sprintf(`error="%s"`, meta.ErrorCode))
		}
		if len(parts) > 0 {
			meta.SafeSummary = scheme + " " + strings.Join(parts, ", ")
		} else {
			meta.SafeSummary = scheme
		}
	}
	return meta
}

func authHeadersToCheck(configured []string, hasWWWChallenge bool) []string {
	set := make(map[string]struct{}, len(configured)+1)
	for _, h := range configured {
		if ck := http.CanonicalHeaderKey(strings.TrimSpace(h)); ck != "" {
			set[ck] = struct{}{}
		}
	}
	if hasWWWChallenge || len(set) == 0 {
		set["Authorization"] = struct{}{}
	}
	return sortedKeys(set)
}

func isSensitiveHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "x-auth-token", "x-hugo-token", "x-bf-vk":
		return true
	}
	return strings.HasSuffix(lower, "-key") ||
		strings.HasSuffix(lower, "-token") ||
		strings.HasSuffix(lower, "-secret") ||
		strings.HasSuffix(lower, "-password")
}

func extractHeaderSecretRef(raw string) (prefix, ref string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if _, err := ports.ParseSecretRef(trimmed); err == nil {
		return "", trimmed, true
	}
	if sp := strings.IndexByte(trimmed, ' '); sp > 0 && sp < len(trimmed)-1 {
		scheme := trimmed[:sp]
		rest := strings.TrimSpace(trimmed[sp+1:])
		if _, err := ports.ParseSecretRef(rest); err == nil {
			return scheme + " ", rest, true
		}
	}
	return "", "", false
}

func appendSecretTokens(dst []string, raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) < 4 {
		return dst
	}
	dst = append(dst, trimmed)
	if _, token, ok := strings.Cut(trimmed, " "); ok {
		token = strings.TrimSpace(token)
		if len(token) >= 4 {
			dst = append(dst, token)
		}
	}
	return dst
}

func scrubWithSecrets(text string, secrets []string, redactEmails bool) string {
	out := telemetry.ScrubString(text, redactEmails)
	for _, sec := range secrets {
		if len(sec) >= 4 && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, telemetry.RedactedPlaceholder)
		}
	}
	return out
}

func readScrubbedErrorSnippet(r io.Reader, secrets []string) string {
	if r == nil {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxErrorBodyBytes))
	if err != nil || len(raw) == 0 {
		return ""
	}
	collapsed := strings.Join(strings.Fields(string(raw)), " ")
	if len(collapsed) > 256 {
		collapsed = collapsed[:256] + "..."
	}
	return scrubWithSecrets(collapsed, secrets, true)
}

func parseMediaType(contentType string) string {
	if strings.TrimSpace(contentType) == "" {
		return ""
	}
	mt, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	}
	return strings.ToLower(mt)
}

func parseRPCID(raw json.RawMessage) (int64, bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false, nil
	}
	var id int64
	if err := json.Unmarshal(trimmed, &id); err != nil {
		return 0, false, err
	}
	return id, true, nil
}

func redactURL(u *url.URL) string {
	if u == nil {
		return ""
	}
	cp := *u
	cp.User = nil
	cp.RawQuery = ""
	cp.Fragment = ""
	return cp.String()
}

func sanitizeSecretErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrInvalidSecretRef):
		return ports.ErrInvalidSecretRef
	case errors.Is(err, ports.ErrMissingAccount):
		return ports.ErrMissingAccount
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return errors.New("secret lookup failed")
	}
}

func sortedKeys(m map[string]struct{}) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
