package routing

import (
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
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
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

// HopConfig configures a Hopper for multi-replica request forwarding.
type HopConfig struct {
	// Registry resolves device_id -> holding replica address in Redis (required).
	Registry *Registry

	// LocalForwarder handles forwards for devices held locally on this replica.
	// When a device is not held locally, LocalForwarder.Forward must return
	// ports.ErrBotOffline without writing to w.
	LocalForwarder ports.Forwarder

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
}

// Hopper routes forwarded requests either to this replica's LocalForwarder or
// across an authenticated internal HTTP hop to the holding replica, preserving
// chunked / SSE streaming without buffering. It also serves incoming internal
// hop requests on InternalHopPath.
type Hopper struct {
	registry       *Registry
	localForwarder ports.Forwarder
	secret         []byte
	client         *http.Client
	maxSkew        time.Duration
	maxHops        int
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer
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
		registry:       cfg.Registry,
		localForwarder: cfg.LocalForwarder,
		secret:         secretCopy,
		client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		maxSkew: maxSkew,
		maxHops: maxHops,
		clock:   clk,
		logger:  logger,
		tracer:  tracer,
	}, nil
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

// Forward implements ports.Forwarder. If deviceID is held locally, it forwards
// directly via LocalForwarder. Otherwise it looks up the holding replica in
// Redis and hops the request over an authenticated internal HTTP request while
// streaming the response back chunk-by-chunk.
//
// When no live holder exists (missing/expired TTL, dead peer, or loop limit),
// Forward returns ports.ErrBotOffline without writing to w, matching the
// ports.Forwarder contract.
func (h *Hopper) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	if r == nil {
		return fmt.Errorf("%w: tunnel/routing: request is required", ports.ErrInvalidInput)
	}
	ctx := r.Context()
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return ports.ErrBotOffline
	}

	// 1. Try local session first (zero hop).
	if h.localForwarder != nil {
		err := h.localForwarder.Forward(w, r, deviceID)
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
	ctx = otel.GetTextMapPropagator().Extract(ctx, propagation.HeaderCarrier(r.Header))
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

	if h.localForwarder == nil {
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

	if err := h.localForwarder.Forward(w, restored, deviceID); err != nil {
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

	outReq, err := http.NewRequestWithContext(ctx, r.Method, hopURL, r.Body)
	if err != nil {
		return fmt.Errorf("tunnel/routing: build hop request: %w", err)
	}
	if r.ContentLength >= 0 {
		outReq.ContentLength = r.ContentLength
	}
	copyHeadersForHop(outReq.Header, r.Header)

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

	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(outReq.Header))

	resp, err := h.client.Do(outReq)
	if err != nil {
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

	copyResponseHeaders(w.Header(), resp.Header)
	announceTrailers(w.Header(), resp.Trailer)
	w.WriteHeader(resp.StatusCode)

	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	if err := streamCopyWithFlush(w, resp.Body, flusher); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		h.logEvent(ctx, slog.LevelWarn, accountID, "hop_stream_error", "body_copy_failed")
		return nil // response headers/body already committed to client
	}

	copyTrailers(w.Header(), resp.Trailer)
	h.logEvent(ctx, slog.LevelInfo, accountID, "hopped", "stream_complete")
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

func streamCopyWithFlush(dst io.Writer, src io.Reader, flusher http.Flusher) error {
	buf := make([]byte, streamBufSize)
	for {
		n, readErr := src.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
			if flusher != nil {
				flusher.Flush()
			}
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
