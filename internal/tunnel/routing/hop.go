package routing

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Internal hop route path, authentication headers, and default bounds.
const (
	// InternalHopPath is the internal HTTP path peer replicas target when
	// hopping a forwarded request to the holding hub replica.
	InternalHopPath = "/internal/tunnel/hop"

	// HeaderHopAuth carries the HMAC-SHA256 hop authentication token:
	// "v1.<unix_seconds>.<hex_mac>".
	HeaderHopAuth = "X-Hugo-Hop-Auth"

	// HeaderHopDevice identifies the target device_id for the hopped request.
	HeaderHopDevice = "X-Hugo-Hop-Device"

	// HeaderHopAccount optionally carries the verified tenant account_id.
	HeaderHopAccount = "X-Hugo-Hop-Account"

	// HeaderHopFrom identifies the originating replica ID.
	HeaderHopFrom = "X-Hugo-Hop-From"

	// HeaderHopCount tracks how many internal hops the request has traversed.
	HeaderHopCount = "X-Hugo-Hop-Count"

	// HeaderHopTargetURI preserves the original request path and raw query
	// across the internal hop so the receiving replica restores r.URL verbatim.
	HeaderHopTargetURI = "X-Hugo-Hop-Target-URI"

	// HeaderHopResult is set on internal hop error responses (e.g. "bot_offline")
	// so the caller distinguishes an offline device from a bot-returned 503.
	HeaderHopResult = "X-Hugo-Hop-Result"

	hopResultBotOffline = "bot_offline"

	// DefaultHopDialTimeout bounds TCP connection establishment to a peer
	// replica so a dead holder fails fast instead of hanging.
	DefaultHopDialTimeout = 2 * time.Second

	// DefaultHopResponseHeaderTimeout bounds waiting for response headers from
	// a peer replica while leaving streaming response bodies unbounded.
	DefaultHopResponseHeaderTimeout = 15 * time.Second

	// DefaultHopMaxSkew bounds clock skew / replay window for hop signatures.
	DefaultHopMaxSkew = 30 * time.Second

	// DefaultMaxHops prevents routing loops across replicas.
	DefaultMaxHops = 1

	hopAuthVersion = "v1"
	streamBufSize  = 32 << 10
)

var defaultHopPropagator = propagation.NewCompositeTextMapPropagator(
	propagation.TraceContext{},
	propagation.Baggage{},
)

// HopConfig configures a Hopper for multi-replica request forwarding.
type HopConfig struct {
	// Registry resolves device_id -> holding replica address in Redis (required).
	Registry *Registry

	// LocalForwarder handles forwards for devices held locally on this replica.
	// When a device is not held locally, LocalForwarder.Forward must return
	// ports.ErrBotOffline without writing to w.
	LocalForwarder ports.Forwarder

	// LocalForwarderLookup optionally resolves a local ports.Forwarder lazily
	// (for example, from app.Repos) when LocalForwarder is not set explicitly.
	LocalForwarderLookup func() ports.Forwarder

	// SharedSecret authenticates internal hops between replicas using
	// HMAC-SHA256 (required, non-empty).
	SharedSecret []byte

	// Transport optionally overrides the HTTP RoundTripper used for peer hops.
	// When nil, a streaming-safe *http.Transport with DialTimeout and
	// ResponseHeaderTimeout (and no total body timeout) is constructed.
	Transport http.RoundTripper

	// DialTimeout bounds TCP dialing to peer replicas (defaults to 2 s).
	DialTimeout time.Duration

	// ResponseHeaderTimeout bounds waiting for peer response headers
	// (defaults to 15 s). Does not cut off long-lived streaming bodies.
	ResponseHeaderTimeout time.Duration

	// MaxSkew bounds HMAC timestamp replay tolerance (defaults to 30 s).
	MaxSkew time.Duration

	// MaxHops caps internal replica hops per request (defaults to 1).
	MaxHops int

	// Clock supplies timestamps for hop signing/verification (defaults to RealClock).
	Clock ports.Clock

	// Logger emits structured tun.tun_routing logs (zero secrets).
	Logger *slog.Logger

	// TracerProvider optionally enables OpenTelemetry spans.
	TracerProvider trace.TracerProvider

	// Propagator optionally overrides W3C trace/baggage propagation across hops.
	// When nil, uses otel.GetTextMapPropagator() if active, falling back to a
	// composite TraceContext + Baggage propagator so traceparent never drops
	// when telemetry.WithSetGlobal(false) is used.
	Propagator propagation.TextMapPropagator
}

// Hopper routes forwarded requests either to this replica's LocalForwarder or
// across an authenticated internal HTTP hop to the holding replica, preserving
// chunked / SSE streaming and HTTP/1.1 101 WebSocket upgrades without
// buffering. It also serves incoming internal hop requests on InternalHopPath.
type Hopper struct {
	registry   *Registry
	secret     []byte
	client     *http.Client
	maxSkew    time.Duration
	maxHops    int
	clock      ports.Clock
	logger     *slog.Logger
	tracer     trace.Tracer
	propagator propagation.TextMapPropagator

	localMu              sync.RWMutex
	localForwarder       ports.Forwarder
	localForwarderLookup func() ports.Forwarder
}

var _ ports.Forwarder = (*Hopper)(nil)

// NewHopper constructs a Hopper from cfg.
func NewHopper(cfg HopConfig) (*Hopper, error) {
	if cfg.Registry == nil {
		return nil, fmt.Errorf("%w: tunnel/routing: registry is required", ports.ErrInvalidInput)
	}
	if len(cfg.SharedSecret) == 0 {
		return nil, fmt.Errorf("%w: tunnel/routing: shared secret is required for authenticated hops", ports.ErrInvalidInput)
	}
	if hasGSMSchemePrefix(strings.TrimSpace(string(cfg.SharedSecret))) {
		return nil, fmt.Errorf("%w: tunnel/routing: unexpanded gsm secret reference cannot be used as hop shared secret", ports.ErrInvalidSecretRef)
	}
	dialTimeout := cfg.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = DefaultHopDialTimeout
	}
	respHeaderTimeout := cfg.ResponseHeaderTimeout
	if respHeaderTimeout <= 0 {
		respHeaderTimeout = DefaultHopResponseHeaderTimeout
	}
	maxSkew := cfg.MaxSkew
	if maxSkew <= 0 {
		maxSkew = DefaultHopMaxSkew
	}
	maxHops := cfg.MaxHops
	if maxHops <= 0 {
		maxHops = DefaultMaxHops
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-cloud-hub",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	var tracer trace.Tracer
	if cfg.TracerProvider != nil {
		tracer = cfg.TracerProvider.Tracer(telemetry.InstrumentationName)
	}

	transport := cfg.Transport
	if transport == nil {
		dialer := &net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}
		transport = &http.Transport{
			Proxy:                 nil, // internal replica hops never traverse external proxies
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     false,
			MaxIdleConns:          128,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       90 * time.Second,
			TLSHandshakeTimeout:   dialTimeout,
			ResponseHeaderTimeout: respHeaderTimeout,
			DisableCompression:    true,
		}
	}

	secretCopy := make([]byte, len(cfg.SharedSecret))
	copy(secretCopy, cfg.SharedSecret)

	return &Hopper{
		registry:             cfg.Registry,
		localForwarder:       cfg.LocalForwarder,
		localForwarderLookup: cfg.LocalForwarderLookup,
		secret:               secretCopy,
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxSkew:    maxSkew,
		maxHops:    maxHops,
		clock:      clk,
		logger:     logger,
		tracer:     tracer,
		propagator: cfg.Propagator,
	}, nil
}

// SetLocalForwarder installs or replaces the local ports.Forwarder used when a
// target device session is held on this replica. Safe for concurrent use.
func (h *Hopper) SetLocalForwarder(fwd ports.Forwarder) {
	h.localMu.Lock()
	h.localForwarder = fwd
	h.localMu.Unlock()
}

func (h *Hopper) resolveLocalForwarder() ports.Forwarder {
	h.localMu.RLock()
	fwd := h.localForwarder
	lookup := h.localForwarderLookup
	h.localMu.RUnlock()
	if fwd != nil {
		return fwd
	}
	if lookup != nil {
		return lookup()
	}
	return nil
}

func (h *Hopper) textMapPropagator() propagation.TextMapPropagator {
	if h.propagator != nil {
		return h.propagator
	}
	if gp := otel.GetTextMapPropagator(); gp != nil && len(gp.Fields()) > 0 {
		return gp
	}
	return defaultHopPropagator
}

// NewHubLocalForwarder returns a ports.Forwarder that proxies HTTP requests
// (including SSE streams and HTTP/1.1 101 WebSocket upgrades) directly over a
// locally held *hub.Hub yamux session, returning ports.ErrBotOffline without
// writing to w when deviceID is not held locally.
func NewHubLocalForwarder(h *hub.Hub) ports.Forwarder {
	return &hubLocalForwarder{hub: h}
}

type hubLocalForwarder struct {
	hub *hub.Hub
}

type hijackTrackingResponseWriter struct {
	http.ResponseWriter
	hijacked  atomic.Bool
	committed atomic.Bool
}

func (w *hijackTrackingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *hijackTrackingResponseWriter) WriteHeader(statusCode int) {
	if statusCode >= 200 || statusCode == http.StatusSwitchingProtocols {
		w.committed.Store(true)
	}
	w.ResponseWriter.WriteHeader(statusCode)
}

func (w *hijackTrackingResponseWriter) Write(p []byte) (int, error) {
	w.committed.Store(true)
	return w.ResponseWriter.Write(p)
}

func (w *hijackTrackingResponseWriter) Flush() {
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *hijackTrackingResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, brw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil {
		w.hijacked.Store(true)
	}
	return conn, brw, err
}

func (f *hubLocalForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	if w == nil || r == nil || strings.TrimSpace(deviceID) == "" {
		return fmt.Errorf("%w: tunnel/routing: response writer, request, and device_id are required", ports.ErrInvalidInput)
	}
	if f.hub == nil {
		return ports.ErrBotOffline
	}
	deviceID = strings.TrimSpace(deviceID)

	var (
		sess *hub.Session
		err  error
	)
	if acct, ok := ports.AccountFromContext(r.Context()); ok && strings.TrimSpace(acct) != "" {
		sess, err = f.hub.Sessions().GetForAccount(acct, deviceID)
		if err != nil {
			return ports.ErrBotOffline
		}
	} else {
		var found bool
		sess, found = f.hub.Sessions().Get(deviceID)
		if !found {
			return ports.ErrBotOffline
		}
	}
	if sess == nil || sess.IsClosed() {
		return ports.ErrBotOffline
	}

	outReq := r
	if isZeroLengthMethodWithoutBody(r) {
		cloned := r.Clone(r.Context())
		cloned.Body = http.NoBody
		cloned.ContentLength = 0
		outReq = cloned
	}

	var (
		dialMu      sync.Mutex
		dialAttempt bool
		dialed      bool
		dialErr     error
		dialedConns []net.Conn
		proxyErr    error
	)
	// Always close any dialed yamux streams before Forward returns so rejected
	// 101 Switching Protocols responses (where ReverseProxy leaves Response.Body
	// unclosed) never leak tracked streams or MaxStreams semaphore slots.
	defer func() {
		dialMu.Lock()
		conns := dialedConns
		dialedConns = nil
		dialMu.Unlock()
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	tw := &hijackTrackingResponseWriter{ResponseWriter: w}
	proxy := &httputil.ReverseProxy{
		Director: func(out *http.Request) {
			out.URL.Scheme = "http"
			out.URL.Host = "hugod.tunnel"
		},
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				conn, openErr := sess.OpenStream(ctx)
				dialMu.Lock()
				dialAttempt = true
				if openErr != nil {
					dialErr = openErr
				} else {
					dialed = true
					dialErr = nil
					dialedConns = append(dialedConns, conn)
				}
				dialMu.Unlock()
				return conn, openErr
			},
			ForceAttemptHTTP2:  false,
			DisableKeepAlives:  true,
			DisableCompression: true,
		},
		FlushInterval: -1,
		ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err error) {
			proxyErr = err
		},
	}
	proxy.ServeHTTP(tw, outReq)

	// Once the client connection has been hijacked or response headers have been
	// committed, never return a pre-response error that would cause callers
	// (Hopper.ForwardHTTP / Hopper.ServeHTTP) to call WriteHeader on w.
	if tw.hijacked.Load() || tw.committed.Load() {
		return nil
	}

	if proxyErr != nil {
		dialMu.Lock()
		attempted := dialAttempt
		wasDialed := dialed
		openErr := dialErr
		dialMu.Unlock()
		return classifyLocalProxyError(r.Context(), attempted, wasDialed, openErr, proxyErr)
	}
	return nil
}

func classifyLocalProxyError(ctx context.Context, dialAttempt, dialed bool, dialErr, proxyErr error) error {
	if proxyErr == nil {
		return nil
	}
	if httpx.IsBodyTooLarge(proxyErr) {
		return proxyErr
	}
	if errors.Is(proxyErr, hub.ErrStreamLimitExceeded) || errors.Is(dialErr, hub.ErrStreamLimitExceeded) {
		return fmt.Errorf("%w: %w", httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusTooManyRequests),
			Status: http.StatusTooManyRequests,
			Code:   httpx.CodeRateLimited,
			Detail: "device concurrent stream limit exceeded",
		}, hub.ErrStreamLimitExceeded)
	}
	if errors.Is(proxyErr, hub.ErrSessionClosed) || errors.Is(dialErr, hub.ErrSessionClosed) {
		return ports.ErrBotOffline
	}
	if errors.Is(proxyErr, context.Canceled) || errors.Is(proxyErr, context.DeadlineExceeded) {
		return proxyErr
	}
	if errors.Is(dialErr, context.Canceled) || errors.Is(dialErr, context.DeadlineExceeded) {
		return dialErr
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if !dialAttempt {
		// DialContext was never invoked: ReverseProxy or http.Transport rejected
		// an invalid client request (e.g. non-printable Upgrade, invalid method/
		// header tokens, or CONNECT) prior to dialing. Never report ErrBotOffline.
		return fmt.Errorf("%w: %w", httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "invalid request for tunnel forwarding",
		}, ports.ErrInvalidInput)
	}
	if !dialed {
		// Pre-commit dial (sess.OpenStream) failed because the tunnel session died
		// before any request bytes were dispatched.
		return ports.ErrBotOffline
	}
	// Request was sent over an open stream and upstream failed before committing
	// response headers -> 502 Bad Gateway (never misclassify as bot_offline).
	return fmt.Errorf("%w: %w", ports.ErrUpstreamUnavailable, proxyErr)
}

type ctxKeyHopCount struct{}

func withHopCount(ctx context.Context, count int) context.Context {
	return context.WithValue(ctx, ctxKeyHopCount{}, count)
}

func hopCountFromCtx(ctx context.Context) int {
	if ctx == nil {
		return 0
	}
	if n, ok := ctx.Value(ctxKeyHopCount{}).(int); ok && n > 0 {
		return n
	}
	return 0
}

// Forward implements ports.Forwarder. Invalid arguments (nil w, nil r, or empty
// deviceID) return ports.ErrInvalidInput before any local or network dispatch.
// If deviceID is held locally, it forwards directly via LocalForwarder.
// Otherwise it looks up the holding replica in Redis and hops the request over
// an authenticated internal HTTP request while streaming the response back
// chunk-by-chunk (or hijacking bidirectional 101 WebSocket upgrades).
//
// When no live holder exists (missing/expired TTL, dead peer, or loop limit),
// Forward returns ports.ErrBotOffline without writing to w, matching the
// ports.Forwarder contract.
func (h *Hopper) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	deviceID = strings.TrimSpace(deviceID)
	if w == nil || r == nil || deviceID == "" {
		return fmt.Errorf("%w: tunnel/routing: response writer, request, and device_id are required", ports.ErrInvalidInput)
	}
	ctx := r.Context()

	// 1. Try local session first (zero hop).
	if localFwd := h.resolveLocalForwarder(); localFwd != nil {
		err := localFwd.Forward(w, r, deviceID)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ports.ErrBotOffline) {
			return err
		}
	}

	// 2. Enforce hop loop guard using the authenticated context hop count
	// (never trusting untrusted client-supplied X-Hugo-Hop-Count headers).
	currentHops := hopCountFromCtx(ctx)
	if currentHops >= h.maxHops {
		h.logEvent(ctx, slog.LevelWarn, accountFromCtx(ctx), "bot_offline", "max_hops_exceeded")
		return ports.ErrBotOffline
	}

	// 3. Look up holding replica in Redis (tenant-scoped when account is on ctx).
	accountID := accountFromCtx(ctx)
	var (
		route Route
		err   error
	)
	if accountID != "" {
		route, err = h.registry.LookupForAccount(ctx, accountID, deviceID)
	} else {
		route, err = h.registry.Lookup(ctx, deviceID)
	}
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.logEvent(ctx, slog.LevelInfo, accountID, "bot_offline", "route_not_found")
			return ports.ErrBotOffline
		}
		h.logEvent(ctx, slog.LevelWarn, accountID, "bot_offline", "registry_lookup_error")
		return ports.ErrBotOffline
	}

	// 4. Stale self-route in Redis while local session is gone -> offline.
	if route.ReplicaID == h.registry.ReplicaID() ||
		(h.registry.ReplicaAddr() != "" && strings.TrimRight(route.Address, "/") == h.registry.ReplicaAddr()) {
		h.logEvent(ctx, slog.LevelInfo, accountID, "bot_offline", "stale_self_route")
		return ports.ErrBotOffline
	}

	// 5. Perform authenticated internal HTTP hop to the holding replica.
	return h.hopToReplica(w, r, route, accountID, currentHops+1)
}

// ForwardHTTP invokes Forward and writes a canonical RFC 9457 Problem JSON
// response (503 bot_offline when ports.ErrBotOffline) if Forward returns an error.
func (h *Hopper) ForwardHTTP(w http.ResponseWriter, r *http.Request, deviceID string) {
	if err := h.Forward(w, r, deviceID); err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		httpx.FromError(w, r, err)
	}
}

// ServeHTTP handles incoming authenticated internal hop requests on
// InternalHopPath. It verifies the HMAC-SHA256 hop token, restores the original
// target URI and account context, and dispatches strictly to LocalForwarder
// (never hopping a second time when MaxHops == 1).
func (h *Hopper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ctx = h.textMapPropagator().Extract(ctx, propagation.HeaderCarrier(r.Header))
	if h.tracer != nil {
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "tunnel.routing.serve_hop")
		defer span.End()
	}

	deviceID := strings.TrimSpace(r.Header.Get(HeaderHopDevice))
	accountID := strings.TrimSpace(r.Header.Get(HeaderHopAccount))
	targetURI := strings.TrimSpace(r.Header.Get(HeaderHopTargetURI))
	hopCountStr := strings.TrimSpace(r.Header.Get(HeaderHopCount))
	authHeader := strings.TrimSpace(r.Header.Get(HeaderHopAuth))

	if err := h.verifyHopAuth(authHeader, r.Method, targetURI, deviceID, accountID, hopCountStr); err != nil {
		h.logEvent(ctx, slog.LevelWarn, accountID, "hop_unauthorized", "invalid_hop_auth")
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("invalid internal hop authentication"))
		return
	}

	localFwd := h.resolveLocalForwarder()
	if localFwd == nil {
		w.Header().Set(HeaderHopResult, hopResultBotOffline)
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return
	}

	if accountID != "" {
		ctx = ports.WithAccount(ctx, accountID)
	}
	ctx = withHopCount(ctx, parseHopCount(hopCountStr))

	restored, err := restoreHoppedRequest(ctx, r, targetURI)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		return
	}

	if err := localFwd.Forward(w, restored, deviceID); err != nil {
		if errors.Is(err, ports.ErrBotOffline) {
			h.logEvent(ctx, slog.LevelInfo, accountID, "bot_offline", "local_session_missing")
			w.Header().Set(HeaderHopResult, hopResultBotOffline)
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
			return
		}
		httpx.FromError(w, restored, err)
		return
	}
	h.logEvent(ctx, slog.LevelInfo, accountID, "hop_served", "forwarded_local")
}

func (h *Hopper) hopToReplica(w http.ResponseWriter, r *http.Request, route Route, accountID string, nextHopCount int) error {
	ctx := r.Context()
	if h.tracer != nil {
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "tunnel.routing.hop")
		defer span.End()
		span.SetAttributes(attribute.Int("hop_count", nextHopCount))
	}

	hopURL := strings.TrimRight(route.Address, "/") + InternalHopPath
	targetURI := r.URL.RequestURI()
	if targetURI == "" {
		targetURI = "/"
	}

	var outBody io.Reader = r.Body
	if isZeroLengthMethodWithoutBody(r) {
		outBody = nil
	}

	outReq, err := http.NewRequestWithContext(ctx, r.Method, hopURL, outBody)
	if err != nil {
		return fmt.Errorf("tunnel/routing: build hop request: %w", err)
	}
	if outBody == nil {
		outReq.ContentLength = 0
	} else if r.ContentLength >= 0 {
		outReq.ContentLength = r.ContentLength
	}

	reqUpgrade := upgradeType(r.Header)
	copyHeadersForHop(outReq.Header, r.Header)
	if reqUpgrade != "" {
		outReq.Header.Set("Connection", "Upgrade")
		outReq.Header.Set("Upgrade", reqUpgrade)
	}

	hopCountStr := strconv.Itoa(nextHopCount)
	authToken := h.signHopAuth(r.Method, targetURI, route.DeviceID, accountID, hopCountStr)

	outReq.Header.Set(HeaderHopAuth, authToken)
	outReq.Header.Set(HeaderHopDevice, route.DeviceID)
	if accountID != "" {
		outReq.Header.Set(HeaderHopAccount, accountID)
	}
	outReq.Header.Set(HeaderHopFrom, h.registry.ReplicaID())
	outReq.Header.Set(HeaderHopCount, hopCountStr)
	outReq.Header.Set(HeaderHopTargetURI, targetURI)

	h.textMapPropagator().Inject(ctx, propagation.HeaderCarrier(outReq.Header))

	resp, err := h.client.Do(outReq)
	if err != nil {
		if httpx.IsBodyTooLarge(err) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h.logEvent(ctx, slog.LevelWarn, accountID, "bot_offline", "peer_unreachable")
		return ports.ErrBotOffline
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusServiceUnavailable &&
		strings.EqualFold(strings.TrimSpace(resp.Header.Get(HeaderHopResult)), hopResultBotOffline) {
		h.logEvent(ctx, slog.LevelInfo, accountID, "bot_offline", "peer_reported_offline")
		return ports.ErrBotOffline
	}

	if resp.StatusCode == http.StatusSwitchingProtocols {
		return h.handleUpgradeHop(ctx, w, resp, reqUpgrade, accountID)
	}

	copyResponseHeaders(w.Header(), resp.Header)
	announceTrailers(w.Header(), resp.Trailer)
	w.WriteHeader(resp.StatusCode)
	// Headers are now committed: flush immediately and never return a post-commit
	// error that could cause callers (e.g. ForwardHTTP) to write a second status
	// or append Problem JSON onto an active stream.
	rc := http.NewResponseController(w)
	flushWriter(rc, w)

	if err := streamCopyWithFlush(w, resp.Body, rc); err != nil {
		if ctx.Err() != nil {
			h.logEvent(ctx, slog.LevelInfo, accountID, "hop_stream_canceled", "client_context_done")
		} else {
			h.logEvent(ctx, slog.LevelWarn, accountID, "hop_stream_error", "body_copy_failed")
		}
		return nil
	}

	copyTrailers(w.Header(), resp.Trailer)
	h.logEvent(ctx, slog.LevelInfo, accountID, "hopped", "stream_complete")
	return nil
}

func (h *Hopper) handleUpgradeHop(ctx context.Context, w http.ResponseWriter, resp *http.Response, reqUpgrade, accountID string) error {
	if reqUpgrade == "" {
		_ = resp.Body.Close()
		h.logEvent(ctx, slog.LevelWarn, accountID, "hop_upgrade_rejected", "unsolicited_upgrade")
		return ports.ErrUpstreamUnavailable
	}
	respUpgrade := upgradeType(resp.Header)
	if respUpgrade == "" || !strings.EqualFold(reqUpgrade, respUpgrade) {
		_ = resp.Body.Close()
		h.logEvent(ctx, slog.LevelWarn, accountID, "hop_upgrade_rejected", "upgrade_protocol_mismatch")
		return ports.ErrUpstreamUnavailable
	}
	backConn, ok := resp.Body.(io.ReadWriteCloser)
	if !ok {
		_ = resp.Body.Close()
		h.logEvent(ctx, slog.LevelWarn, accountID, "hop_upgrade_rejected", "non_writable_upgrade_body")
		return ports.ErrUpstreamUnavailable
	}
	defer func() { _ = backConn.Close() }()

	copyResponseHeaders(w.Header(), resp.Header)
	w.Header().Set("Connection", "Upgrade")
	w.Header().Set("Upgrade", respUpgrade)

	rc := http.NewResponseController(w)
	clientConn, clientBRW, err := rc.Hijack()
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, accountID, "hop_upgrade_failed", "hijack_failed")
		return ports.ErrUpstreamUnavailable
	}
	defer func() { _ = clientConn.Close() }()

	// Write raw HTTP/1.1 101 Switching Protocols response directly to the
	// hijacked connection before splicing bidirectional traffic.
	var statusBuf strings.Builder
	statusBuf.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	if _, err := io.WriteString(clientBRW, statusBuf.String()); err != nil {
		return nil
	}
	if err := w.Header().Write(clientBRW); err != nil {
		return nil
	}
	if _, err := io.WriteString(clientBRW, "\r\n"); err != nil {
		return nil
	}
	if err := clientBRW.Flush(); err != nil {
		return nil
	}

	// Bidirectional splice: preserve any buffered client bytes in clientBRW.
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(backConn, clientBRW)
		if cw, ok := backConn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(clientConn, backConn)
		if cw, ok := clientConn.(interface{ CloseWrite() error }); ok {
			_ = cw.CloseWrite()
		}
		done <- struct{}{}
	}()

	select {
	case <-done:
		_ = backConn.Close()
		_ = clientConn.Close()
		<-done
	case <-ctx.Done():
		_ = backConn.Close()
		_ = clientConn.Close()
		<-done
		<-done
	}

	h.logEvent(ctx, slog.LevelInfo, accountID, "hopped_upgrade", "upgrade_complete")
	return nil
}

func (h *Hopper) signHopAuth(method, targetURI, deviceID, accountID, hopCount string) string {
	ts := strconv.FormatInt(h.clock.Now().UTC().Unix(), 10)
	mac := computeHopMAC(h.secret, ts, method, targetURI, deviceID, accountID, hopCount)
	return hopAuthVersion + "." + ts + "." + mac
}

func (h *Hopper) verifyHopAuth(header, method, targetURI, deviceID, accountID, hopCount string) error {
	if len(h.secret) == 0 {
		return errors.New("hop secret unconfigured")
	}
	if deviceID == "" || targetURI == "" || hopCount == "" {
		return errors.New("missing hop metadata headers")
	}
	parts := strings.Split(header, ".")
	if len(parts) != 3 || parts[0] != hopAuthVersion {
		return errors.New("malformed hop auth header")
	}
	ts, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return errors.New("invalid hop auth timestamp")
	}
	now := h.clock.Now().UTC()
	signedAt := time.Unix(ts, 0).UTC()
	skew := now.Sub(signedAt)
	if skew < 0 {
		skew = -skew
	}
	if skew > h.maxSkew {
		return errors.New("hop auth timestamp expired")
	}

	gotMAC, err := hex.DecodeString(parts[2])
	if err != nil {
		return errors.New("invalid hop auth signature encoding")
	}
	wantHex := computeHopMAC(h.secret, parts[1], method, targetURI, deviceID, accountID, hopCount)
	wantMAC, _ := hex.DecodeString(wantHex)
	if !hmac.Equal(gotMAC, wantMAC) {
		return errors.New("hop auth signature mismatch")
	}
	return nil
}

func computeHopMAC(secret []byte, ts, method, targetURI, deviceID, accountID, hopCount string) string {
	mac := hmac.New(sha256.New, secret)
	for _, field := range []string{hopAuthVersion, ts, method, targetURI, deviceID, accountID, hopCount} {
		_, _ = mac.Write([]byte(field))
		_, _ = mac.Write([]byte{0})
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func restoreHoppedRequest(ctx context.Context, r *http.Request, targetURI string) (*http.Request, error) {
	if !strings.HasPrefix(targetURI, "/") || strings.HasPrefix(targetURI, "//") {
		return nil, fmt.Errorf("invalid hop target URI")
	}
	parsed, err := url.ParseRequestURI(targetURI)
	if err != nil || parsed.Scheme != "" || parsed.Host != "" {
		return nil, fmt.Errorf("invalid hop target URI")
	}
	out := r.Clone(ctx)
	out.URL.Path = parsed.Path
	out.URL.RawPath = parsed.RawPath
	out.URL.RawQuery = parsed.RawQuery
	out.RequestURI = targetURI
	// Strip all internal hop headers before handing off to LocalForwarder;
	// the verified hop count is carried on ctx via withHopCount.
	out.Header.Del(HeaderHopAuth)
	out.Header.Del(HeaderHopDevice)
	out.Header.Del(HeaderHopAccount)
	out.Header.Del(HeaderHopFrom)
	out.Header.Del(HeaderHopCount)
	out.Header.Del(HeaderHopTargetURI)
	out.Header.Del(HeaderHopResult)
	return out, nil
}

func isZeroLengthMethodWithoutBody(r *http.Request) bool {
	if r == nil || r.Body == nil || r.Body == http.NoBody {
		return true
	}
	if r.ContentLength != 0 {
		return false
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodDelete, http.MethodOptions:
		return true
	default:
		return false
	}
}

func upgradeType(h http.Header) string {
	if len(h) == 0 {
		return ""
	}
	if _, ok := connectionHeaderTokens(h)["Upgrade"]; !ok {
		return ""
	}
	return strings.TrimSpace(h.Get("Upgrade"))
}

func flushWriter(rc *http.ResponseController, w http.ResponseWriter) {
	if rc != nil {
		if err := rc.Flush(); err == nil {
			return
		}
	}
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func streamCopyWithFlush(dst http.ResponseWriter, src io.Reader, rc *http.ResponseController) error {
	buf := make([]byte, streamBufSize)
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			flushWriter(rc, dst)
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return nil
			}
			return readErr
		}
	}
}

var hopByHopHeaders = map[string]struct{}{
	"Connection":          {},
	"Proxy-Connection":    {},
	"Keep-Alive":          {},
	"Proxy-Authenticate":  {},
	"Proxy-Authorization": {},
	"Te":                  {},
	"Trailer":             {},
	"Transfer-Encoding":   {},
	"Upgrade":             {},
}

func copyHeadersForHop(dst, src http.Header) {
	connTokens := connectionHeaderTokens(src)
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if _, skip := hopByHopHeaders[ck]; skip {
			continue
		}
		if _, skip := connTokens[ck]; skip {
			continue
		}
		// Never forward untrusted client-supplied internal hop headers.
		if strings.HasPrefix(strings.ToLower(ck), "x-hugo-hop-") {
			continue
		}
		for _, v := range vals {
			dst.Add(ck, v)
		}
	}
}

func copyResponseHeaders(dst, src http.Header) {
	connTokens := connectionHeaderTokens(src)
	for k, vals := range src {
		ck := http.CanonicalHeaderKey(k)
		if _, skip := hopByHopHeaders[ck]; skip {
			continue
		}
		if _, skip := connTokens[ck]; skip {
			continue
		}
		if strings.HasPrefix(strings.ToLower(ck), "x-hugo-hop-") {
			continue
		}
		for _, v := range vals {
			dst.Add(ck, v)
		}
	}
}

func announceTrailers(dst, trailers http.Header) {
	if len(trailers) == 0 {
		return
	}
	keys := make([]string, 0, len(trailers))
	for k := range trailers {
		keys = append(keys, http.CanonicalHeaderKey(k))
	}
	dst.Add("Trailer", strings.Join(keys, ", "))
}

func copyTrailers(dst, trailers http.Header) {
	for k, vals := range trailers {
		ck := http.CanonicalHeaderKey(k)
		for _, v := range vals {
			dst.Add(ck, v)
		}
	}
}

func connectionHeaderTokens(h http.Header) map[string]struct{} {
	var tokens map[string]struct{}
	for _, v := range h.Values("Connection") {
		for _, part := range strings.Split(v, ",") {
			if tok := strings.TrimSpace(part); tok != "" {
				if tokens == nil {
					tokens = make(map[string]struct{})
				}
				tokens[http.CanonicalHeaderKey(tok)] = struct{}{}
			}
		}
	}
	return tokens
}

func parseHopCount(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func accountFromCtx(ctx context.Context) string {
	acct, ok := ports.AccountFromContext(ctx)
	if !ok {
		return ""
	}
	return strings.TrimSpace(acct)
}

func (h *Hopper) logEvent(ctx context.Context, level slog.Level, accountID, outcome, reason string) {
	if h.logger == nil {
		return
	}
	if h.tracer != nil && level >= slog.LevelError {
		if span := trace.SpanFromContext(ctx); span != nil {
			span.SetStatus(codes.Error, reason)
		}
	}
	h.logger.Log(ctx, level, "tun.tun_routing",
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("reason", reason),
		slog.String("replica", h.registry.ReplicaID()),
	)
}
