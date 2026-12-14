package forward

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/internal/tunnel/routing"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Compile-time interface assertions.
var _ ports.Forwarder = (*Forwarder)(nil)

// Cloud-to-bot identity headers trusted by hugod on app.TransportTunnel
// (internal/bot/api/identity.go). All client-supplied X-Hugo-* headers are
// unconditionally stripped before these headers are stamped.
const (
	HeaderActor   = "X-Hugo-Actor"
	HeaderScopes  = "X-Hugo-Scopes"
	HeaderAccount = "X-Hugo-Account"

	untrustedHugoHeaderPrefix = "x-hugo-"

	// RepoNameForwarder is the a.Repos registry key for *Forwarder.
	RepoNameForwarder = "tunnel.forwarder"
	// RepoNameTargetResolver is the a.Repos registry key for *TargetResolver.
	RepoNameTargetResolver = "tunnel.target_resolver"

	// DefaultResponseHeaderTimeout bounds how long the cloud waits for a bot
	// to write HTTP response headers over a yamux stream. Streaming bodies
	// are unbounded once headers arrive.
	DefaultResponseHeaderTimeout = 30 * time.Second

	// Bounded op_class values for hugo.tunnel.forward.latency (never entity IDs).
	OpClassLive     = "live"
	OpClassStream   = "stream"
	OpClassMessage  = "message"
	OpClassApproval = "approval"
	OpClassConfig   = "config"
	OpClassRPC      = "rpc"
)

// ErrMissingActor is returned when RequireActor is enabled and no verified
// cloud actor identity is available on the request context.
var ErrMissingActor = errors.New("tunnel forward: verified actor identity required")

// ErrUpstreamClosed indicates the bot's yamux stream closed or dropped after
// the stream was opened and handed to the HTTP transport (so request bytes may
// already have been sent and r.Body may be partially or fully consumed).
// It wraps ports.ErrUpstreamUnavailable so both direct ForwardHTTP calls and
// cross-replica routing.Hopper.ServeHTTP (via httpx.FromError) map it to HTTP
// 502 Bad Gateway (upstream_unavailable) without falling back to a peer
// replica or invoking QueueHook.
var ErrUpstreamClosed = fmt.Errorf("%w: tunnel forward: upstream stream closed after send", ports.ErrUpstreamUnavailable)

// Identity holds the cloud-verified caller identity stamped onto forwarded
// bot tunnel requests.
type Identity struct {
	Actor     string
	Scopes    []string
	AccountID string
}

// ForwardMeta carries optional low-cardinality operation classification and
// structured-log correlation fields (never emitted as metric attributes).
type ForwardMeta struct {
	BotID   string
	RunID   string
	OpClass string
}

// OfflineContext describes the target and request metadata handed to a
// QueueHook when a queueable operation encounters an offline bot.
type OfflineContext struct {
	AccountID string
	BotID     string
	DeviceID  string
	OpClass   string
}

// QueueHook handles a queueable request when the target bot or device is
// offline (for example enqueueing a command and responding HTTP 202 Accepted).
type QueueHook func(w http.ResponseWriter, r *http.Request, info OfflineContext) error

// IdentityResolver extracts the cloud-verified identity to stamp on forwarded
// bot requests.
type IdentityResolver func(ctx context.Context, r *http.Request) (Identity, error)

// ScopeResolver resolves the granted Casbin scopes ("obj:act") for an
// authenticated principal.
type ScopeResolver func(ctx context.Context, principal enforcer.Principal) ([]string, error)

// SessionLookup abstracts local yamux session lookup (satisfied by *hub.Registry).
type SessionLookup interface {
	Get(deviceID string) (*hub.Session, bool)
	GetForAccount(accountID, deviceID string) (*hub.Session, error)
}

// RouteOptions configures forwarding middleware or HTTP helper behavior for a
// specific cloud route.
type RouteOptions struct {
	// OpClass classifies the operation for hugo.tunnel.forward.latency.
	// Sanitized against the bounded OpClass* allowlist.
	OpClass string

	// Queueable allows falling back to QueueHook when the target bot/device is
	// offline instead of responding 503 bot_offline.
	Queueable bool

	// QueueHook is invoked on offline when Queueable is true. Falls back to
	// Forwarder's DefaultQueueHook if nil.
	QueueHook QueueHook

	// BotIDExtractor returns the target bot_id for Middleware/Handler requests.
	// Defaults to Chi URL params "botId" / "bot_id".
	BotIDExtractor func(r *http.Request) string

	// DeviceIDExtractor returns an explicit target device_id (taking precedence
	// over TargetResolver when non-empty). Defaults to Chi URL params
	// "deviceId" / "device_id".
	DeviceIDExtractor func(r *http.Request) string
}

// Config configures a Forwarder.
type Config struct {
	// Sessions provides local yamux tunnel sessions (typically *hub.Registry).
	// May be nil on RoleAPI instances that forward exclusively via RemoteForwarder.
	Sessions SessionLookup

	// RemoteForwarder forwards requests for devices hosted on peer replicas
	// (typically *routing.Hopper implementing ports.Forwarder).
	RemoteForwarder ports.Forwarder

	// TargetResolver resolves a bot_id to a target device_id from placement
	// and active HA lease.
	TargetResolver *TargetResolver

	// Enforcer optionally supplies granted permissions (X-Hugo-Scopes) for
	// requests carrying an enforcer.Principal on context.
	Enforcer *enforcer.Enforcer

	// IdentityResolver overrides default Principal/Context identity extraction.
	IdentityResolver IdentityResolver

	// ScopeResolver overrides default Enforcer.AllowedPermissions scope lookup.
	ScopeResolver ScopeResolver

	// RequireActor rejects requests that have no cloud-verified actor identity
	// instead of forwarding with an empty X-Hugo-Actor header.
	RequireActor bool

	// DefaultQueueHook is invoked for Queueable routes when RouteOptions.QueueHook
	// is nil.
	DefaultQueueHook QueueHook

	// ResponseHeaderTimeout bounds waiting for upstream bot response headers.
	ResponseHeaderTimeout time.Duration

	// LatencyHistogram is the cataloged hugo.tunnel.forward.latency instrument.
	// When zero and MeterProvider is provided, Forwarder constructs it via
	// telemetry.NewTunnelForwardLatency.
	LatencyHistogram telemetry.Float64Histogram

	// MeterProvider optionally constructs hugo.tunnel.forward.latency when
	// LatencyHistogram is nil.
	MeterProvider metric.MeterProvider

	// TracerProvider optionally enables tunnel.forward child spans.
	TracerProvider trace.TracerProvider

	// Propagator injects W3C traceparent/tracestate onto outbound tunnel
	// requests. Defaults to TraceContext + Baggage composite propagator.
	Propagator propagation.TextMapPropagator

	// Logger emits structured tun.tun_forward operational logs (never secrets,
	// tokens, cookies, or message bodies).
	Logger *slog.Logger

	// Clock overrides time measurement (defaults to ports.RealClock{}).
	Clock ports.Clock
}

type identityContextKey struct{}
type metaContextKey struct{}

// WithIdentity attaches a cloud-verified Identity to ctx for forwarding.
func WithIdentity(ctx context.Context, id Identity) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, identityContextKey{}, id)
}

// IdentityFromContext returns an explicitly attached Identity if present.
func IdentityFromContext(ctx context.Context) (Identity, bool) {
	if ctx == nil {
		return Identity{}, false
	}
	id, ok := ctx.Value(identityContextKey{}).(Identity)
	return id, ok
}

// WithForwardMeta attaches correlation metadata (bot_id, run_id, op_class) to
// ctx for tun.tun_forward logs and hugo.tunnel.forward.latency classification.
func WithForwardMeta(ctx context.Context, meta ForwardMeta) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, metaContextKey{}, meta)
}

// ForwardMetaFromContext extracts ForwardMeta from ctx when present.
func ForwardMetaFromContext(ctx context.Context) ForwardMeta {
	if ctx == nil {
		return ForwardMeta{}
	}
	meta, _ := ctx.Value(metaContextKey{}).(ForwardMeta)
	return meta
}

// Forwarder proxies cloud HTTP requests (including unbuffered SSE streams)
// over a device's yamux tunnel session or via a cross-replica RemoteForwarder,
// enforcing identity header hygiene, W3C trace propagation, offline/queue
// semantics, structured logging, and OTel latency histograms.
type Forwarder struct {
	mu                    sync.RWMutex
	sessions              SessionLookup
	remoteForwarder       ports.Forwarder
	targetResolver        *TargetResolver
	enforcer              *enforcer.Enforcer
	identityResolver      IdentityResolver
	scopeResolver         ScopeResolver
	requireActor          bool
	defaultQueueHook      QueueHook
	responseHeaderTimeout time.Duration
	latencyHist           telemetry.Float64Histogram
	tracer                trace.Tracer
	propagator            propagation.TextMapPropagator
	logger                *slog.Logger
	clock                 ports.Clock
}

// New constructs a Forwarder from cfg.
func New(cfg Config) (*Forwarder, error) {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	headerTimeout := cfg.ResponseHeaderTimeout
	if headerTimeout <= 0 {
		headerTimeout = DefaultResponseHeaderTimeout
	}
	prop := cfg.Propagator
	if prop == nil {
		prop = propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		)
	}

	hist := cfg.LatencyHistogram
	if hist.Name() == "" && cfg.MeterProvider != nil {
		meter := cfg.MeterProvider.Meter(telemetry.InstrumentationName)
		created, err := telemetry.NewTunnelForwardLatency(meter)
		if err != nil {
			return nil, fmt.Errorf("tunnel forward: init latency histogram: %w", err)
		}
		hist = created
	}

	var tracer trace.Tracer
	if cfg.TracerProvider != nil {
		tracer = cfg.TracerProvider.Tracer(telemetry.InstrumentationName)
	}

	return &Forwarder{
		sessions:              cfg.Sessions,
		remoteForwarder:       cfg.RemoteForwarder,
		targetResolver:        cfg.TargetResolver,
		enforcer:              cfg.Enforcer,
		identityResolver:      cfg.IdentityResolver,
		scopeResolver:         cfg.ScopeResolver,
		requireActor:          cfg.RequireActor,
		defaultQueueHook:      cfg.DefaultQueueHook,
		responseHeaderTimeout: headerTimeout,
		latencyHist:           hist,
		tracer:                tracer,
		propagator:            prop,
		logger:                logger,
		clock:                 clk,
	}, nil
}

// SetRemoteForwarder updates the cross-replica forwarder (typically *routing.Hopper)
// used when a device session is not hosted locally.
func (f *Forwarder) SetRemoteForwarder(remote ports.Forwarder) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.remoteForwarder = remote
}

// TargetResolver returns the configured TargetResolver, if any.
func (f *Forwarder) TargetResolver() *TargetResolver {
	if f == nil {
		return nil
	}
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.targetResolver
}

// LocalForwarder returns a ports.Forwarder view that proxies ONLY to local
// yamux sessions and never hops to peer replicas. Pass this as
// routing.HopConfig.LocalForwarder to prevent hop loops while preserving
// verified cloud identity headers carried over HMAC-authenticated internal hops.
func (f *Forwarder) LocalForwarder() ports.Forwarder {
	return &localHopForwarder{parent: f}
}

// Forward proxies r to deviceID, implementing pkg/ports.Forwarder.
//
// Contract:
//   - Empty deviceID returns ports.ErrInvalidInput without writing to w.
//   - Missing/offline session (local and remote) returns ports.ErrBotOffline
//     without writing to w, allowing callers to respond 503 bot_offline or
//     enqueue a command.
//   - All client-supplied X-Hugo-* headers, Authorization, and Cookie headers
//     are stripped and replaced with cloud-verified X-Hugo-Actor, X-Hugo-Scopes,
//     X-Hugo-Account, and W3C trace context.
func (f *Forwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	return f.forward(w, r, deviceID, false)
}

func (f *Forwarder) forward(w http.ResponseWriter, r *http.Request, deviceID string, trustedHop bool) error {
	if f == nil || w == nil || r == nil {
		return fmt.Errorf("%w: forwarder, response writer, and request are required", ports.ErrInvalidInput)
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}

	ctx := r.Context()
	if trustedHop && !trace.SpanContextFromContext(ctx).IsValid() {
		ctx = f.propagator.Extract(ctx, propagation.HeaderCarrier(r.Header))
	}
	meta := ForwardMetaFromContext(ctx)
	opClass := inferOpClass(meta.OpClass, r)
	start := f.clock.Now()

	var span trace.Span
	if f.tracer != nil {
		ctx, span = f.tracer.Start(ctx, "tunnel.forward", trace.WithSpanKind(trace.SpanKindClient))
		span.SetAttributes(
			attribute.String("op_class", opClass),
			attribute.String("device_id", deviceID),
		)
		if meta.BotID != "" {
			span.SetAttributes(attribute.String("bot_id", meta.BotID))
		}
		if meta.RunID != "" {
			span.SetAttributes(attribute.String("run_id", meta.RunID))
		}
		defer span.End()
	}

	ident, err := f.resolveIdentity(ctx, r, trustedHop)
	if err != nil {
		f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "local", 0, "identity_error", err, span)
		return err
	}
	if ident.AccountID != "" {
		ctx = ports.WithAccount(ctx, ident.AccountID)
		if span != nil {
			span.SetAttributes(attribute.String("account_id", ident.AccountID))
		}
	}

	// 1. Try local yamux session first.
	sess, sessErr := f.lookupLocalSession(ident.AccountID, deviceID)
	if sessErr != nil {
		// Cross-tenant session lookup must fail closed as offline/unavailable.
		f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "local", 0, "tenant_mismatch", ports.ErrBotOffline, span)
		return ports.ErrBotOffline
	}

	if sess != nil {
		status, err := f.forwardLocal(ctx, w, r, sess, ident)
		if err == nil {
			f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "local", status, "forwarded", nil, span)
			return nil
		}
		if errors.Is(err, http.ErrAbortHandler) {
			f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "local", status, "stream_aborted", http.ErrAbortHandler, span)
			panic(http.ErrAbortHandler)
		}
		// Only pre-send session-open failures return ports.ErrBotOffline (r.Body
		// is untouched), making fallback to a peer replica safe in case the
		// device reconnected there. Post-send EOFs return ErrUpstreamClosed and
		// never fall through to remote hop.
		if !errors.Is(err, ports.ErrBotOffline) || trustedHop {
			outcome := outcomeForError(err)
			f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "local", status, outcome, err, span)
			return err
		}
	}

	// 2. If not local (and not already executing an internal hop), delegate to
	// RemoteForwarder (e.g. *routing.Hopper) with sanitized headers + trace ctx.
	if !trustedHop {
		remote := f.getRemoteForwarder()
		if remote != nil {
			hopReq := f.prepareHopRequest(ctx, r, ident)
			capW := &responseTracker{ResponseWriter: w}
			err, aborted := callForwardCatchAbort(remote, capW, hopReq, deviceID)
			if aborted {
				f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "hop", capW.statusCode(), "stream_aborted", http.ErrAbortHandler, span)
				panic(http.ErrAbortHandler)
			}
			if err == nil {
				f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "hop", capW.statusCode(), "forwarded_hop", nil, span)
				return nil
			}
			outcome := outcomeForError(err)
			f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "hop", capW.statusCode(), outcome, err, span)
			return err
		}
	}

	// 3. No local session and no remote session -> return ErrBotOffline without
	// writing to w so callers can respond 503 bot_offline or enqueue a command.
	f.recordTelemetry(ctx, start, opClass, ident.AccountID, meta, "none", 0, "bot_offline", ports.ErrBotOffline, span)
	return ports.ErrBotOffline
}

// ForwardHTTP forwards r to deviceID and maps errors to RFC 9457 Problem JSON
// (including 503 bot_offline), or invokes a QueueHook when opts.Queueable is
// true and the device is offline. If response headers or body chunks have
// already been committed to w before an error is returned, ForwardHTTP avoids
// corrupting the stream with a Problem JSON payload.
func (f *Forwarder) ForwardHTTP(w http.ResponseWriter, r *http.Request, deviceID string, opts ...RouteOptions) {
	var opt RouteOptions
	if len(opts) > 0 {
		opt = opts[0]
	}

	ctx := r.Context()
	meta := ForwardMetaFromContext(ctx)
	if opt.OpClass != "" {
		meta.OpClass = opt.OpClass
	}
	meta.OpClass = inferOpClass(meta.OpClass, r)
	r = r.WithContext(WithForwardMeta(ctx, meta))

	tw := &responseTracker{ResponseWriter: w}
	err := f.Forward(tw, r, deviceID)
	if err == nil || tw.isCommitted() {
		return
	}
	f.writeForwardError(tw, r, err, OfflineContext{
		AccountID: resolveAccountForOffline(r.Context()),
		BotID:     meta.BotID,
		DeviceID:  strings.TrimSpace(deviceID),
		OpClass:   meta.OpClass,
	}, opt)
}

// ForwardForBot resolves the target device for botID via TargetResolver and
// forwards r to it, mapping offline targets to 503 bot_offline or QueueHook.
func (f *Forwarder) ForwardForBot(w http.ResponseWriter, r *http.Request, botID string, opts ...RouteOptions) {
	var opt RouteOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest,
			fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput))
		return
	}

	ctx := r.Context()
	meta := ForwardMetaFromContext(ctx)
	meta.BotID = botID
	if opt.OpClass != "" {
		meta.OpClass = opt.OpClass
	}
	meta.OpClass = inferOpClass(meta.OpClass, r)
	r = r.WithContext(WithForwardMeta(ctx, meta))

	tw := &responseTracker{ResponseWriter: w}
	resolver := f.TargetResolver()
	if resolver == nil {
		f.writeForwardError(tw, r, ports.ErrBotOffline, OfflineContext{
			AccountID: resolveAccountForOffline(r.Context()),
			BotID:     botID,
			OpClass:   meta.OpClass,
		}, opt)
		return
	}

	target, err := resolver.Resolve(r.Context(), botID)
	if err != nil {
		f.writeForwardError(tw, r, err, OfflineContext{
			AccountID: resolveAccountForOffline(r.Context()),
			BotID:     botID,
			DeviceID:  strings.TrimSpace(target.DeviceID),
			OpClass:   meta.OpClass,
		}, opt)
		return
	}

	f.ForwardHTTP(w, r, target.DeviceID, opt)
}

// Middleware returns a Chi-compatible HTTP middleware that intercepts requests
// with a target device or bot and forwards them over the tunnel. If neither
// DeviceIDExtractor nor BotIDExtractor yields a target, the request falls
// through to next.
func (f *Forwarder) Middleware(opts RouteOptions) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if devID := extractDeviceID(r, opts.DeviceIDExtractor); devID != "" {
				f.ForwardHTTP(w, r, devID, opts)
				return
			}
			if botID := extractBotID(r, opts.BotIDExtractor); botID != "" {
				f.ForwardForBot(w, r, botID, opts)
				return
			}
			if next != nil {
				next.ServeHTTP(w, r)
				return
			}
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest,
				fmt.Errorf("%w: target bot_id or device_id is required", ports.ErrInvalidInput))
		})
	}
}

// Handler returns an http.Handler that always forwards requests using opts.
func (f *Forwarder) Handler(opts RouteOptions) http.Handler {
	return f.Middleware(opts)(nil)
}

func (f *Forwarder) writeForwardError(w *responseTracker, r *http.Request, err error, info OfflineContext, opt RouteOptions) {
	if w.isCommitted() {
		return
	}
	ctx := r.Context()
	switch {
	case errors.Is(err, ports.ErrBotOffline):
		if opt.Queueable {
			hook := opt.QueueHook
			if hook == nil {
				hook = f.defaultQueueHook
			}
			if hook != nil {
				if hookErr := hook(w, r, info); hookErr != nil {
					if !w.isCommitted() {
						httpx.FromError(w, r, hookErr)
					}
					return
				}
				f.logger.InfoContext(ctx, "tun.tun_forward",
					slog.String("account_id", info.AccountID),
					slog.String("bot_id", info.BotID),
					slog.String("run_id", ForwardMetaFromContext(ctx).RunID),
					slog.String("outcome", "queued"),
					slog.String("op_class", info.OpClass),
				)
				return
			}
		}
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
	case errors.Is(err, ErrUpstreamClosed):
		httpx.ErrorContext(w, ctx, http.StatusBadGateway, httpx.CodeUpstreamUnavailable, err)
	case errors.Is(err, hub.ErrBodyTooLarge):
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, err)
	case errors.Is(err, hub.ErrStreamLimitExceeded):
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
	case errors.Is(err, ErrMissingActor):
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, err)
	case errors.Is(err, ports.ErrMissingAccount):
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, err)
	default:
		httpx.FromError(w, r, err)
	}
}

func (f *Forwarder) lookupLocalSession(accountID, deviceID string) (*hub.Session, error) {
	if f.sessions == nil {
		return nil, nil
	}
	if accountID != "" {
		sess, err := f.sessions.GetForAccount(accountID, deviceID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return nil, nil
			}
			return nil, err
		}
		if sess != nil && sess.IsClosed() {
			return nil, nil
		}
		return sess, nil
	}
	sess, ok := f.sessions.Get(deviceID)
	if !ok || sess == nil || sess.IsClosed() {
		return nil, nil
	}
	return sess, nil
}

func (f *Forwarder) forwardLocal(
	ctx context.Context,
	w http.ResponseWriter,
	r *http.Request,
	sess *hub.Session,
	ident Identity,
) (int, error) {
	maxBody := sess.MaxBodyBytes()
	if maxBody > 0 && r.ContentLength > maxBody {
		return 0, hub.ErrBodyTooLarge
	}

	stream, err := sess.OpenStream(ctx)
	if err != nil {
		if errors.Is(err, hub.ErrSessionClosed) {
			return 0, ports.ErrBotOffline
		}
		return 0, err
	}

	var (
		dialMu          sync.Mutex
		consumed        bool
		streamHandedOff atomic.Bool
	)
	defer func() {
		dialMu.Lock()
		wasConsumed := consumed
		dialMu.Unlock()
		if !wasConsumed {
			_ = stream.Close()
		}
	}()

	transport := &http.Transport{
		Proxy: nil,
		DialContext: func(_ context.Context, _, _ string) (net.Conn, error) {
			dialMu.Lock()
			defer dialMu.Unlock()
			if consumed {
				return nil, hub.ErrSessionClosed
			}
			consumed = true
			streamHandedOff.Store(true)
			return stream, nil
		},
		DisableKeepAlives:     true,
		DisableCompression:    true,
		ForceAttemptHTTP2:     false,
		ResponseHeaderTimeout: f.responseHeaderTimeout,
	}
	defer transport.CloseIdleConnections()

	var (
		upstreamStatus int
		proxyErr       error
	)

	targetURL := &url.URL{
		Scheme: "http",
		Host:   "hugod.tunnel",
	}

	proxy := &httputil.ReverseProxy{
		Transport:     transport,
		FlushInterval: -1, // Unbuffered SSE / streaming delivery (AC-1).
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.Out.URL.Scheme = targetURL.Scheme
			pr.Out.URL.Host = targetURL.Host
			pr.Out.Host = targetURL.Host
			pr.Out.URL.Path = pr.In.URL.Path
			pr.Out.URL.RawPath = pr.In.URL.RawPath
			pr.Out.URL.RawQuery = pr.In.URL.RawQuery

			// Strip all untrusted client X-Hugo-* headers, hop-by-hop Connection
			// directives, and credentials before injecting cloud-verified identity
			// and W3C trace context.
			stripUntrustedHeaders(pr.Out.Header)
			stampIdentityHeaders(pr.Out.Header, ident)
			injectTraceHeaders(ctx, f.propagator, pr.Out.Header)

			if pr.Out.Body != nil && maxBody > 0 {
				pr.Out.Body = sess.LimitBody(pr.Out.Body)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			upstreamStatus = resp.StatusCode
			return nil
		},
		ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, err error) {
			proxyErr = classifyProxyError(ctx, sess, streamHandedOff.Load(), err)
		},
	}

	// Ensure ReverseProxy uses our span-enriched context without mutating caller's r.
	reqIn := r.WithContext(ctx)
	aborted := serveProxyCatchAbort(proxy, w, reqIn)
	if aborted {
		return upstreamStatus, http.ErrAbortHandler
	}
	if proxyErr != nil {
		return 0, proxyErr
	}
	if upstreamStatus == 0 {
		upstreamStatus = http.StatusOK
	}
	return upstreamStatus, nil
}

func (f *Forwarder) prepareHopRequest(ctx context.Context, r *http.Request, ident Identity) *http.Request {
	hopReq := r.Clone(ctx)
	stripUntrustedHeaders(hopReq.Header)
	stampIdentityHeaders(hopReq.Header, ident)
	injectTraceHeaders(ctx, f.propagator, hopReq.Header)
	return hopReq
}

func (f *Forwarder) resolveIdentity(ctx context.Context, r *http.Request, trustedHop bool) (Identity, error) {
	// 1. Explicit cloud-verified Identity attached to context takes precedence.
	if id, ok := IdentityFromContext(ctx); ok {
		id.Actor = strings.TrimSpace(id.Actor)
		id.AccountID = strings.TrimSpace(id.AccountID)
		if id.AccountID == "" {
			id.AccountID = accountFromCtx(ctx)
		}
		id.Scopes = sanitizeScopes(id.Scopes)
		if f.requireActor && id.Actor == "" {
			return Identity{}, ErrMissingActor
		}
		return id, nil
	}

	// 2. Custom IdentityResolver if configured.
	if f.identityResolver != nil {
		id, err := f.identityResolver(ctx, r)
		if err != nil {
			return Identity{}, err
		}
		id.Actor = strings.TrimSpace(id.Actor)
		id.AccountID = strings.TrimSpace(id.AccountID)
		if id.AccountID == "" {
			id.AccountID = accountFromCtx(ctx)
		}
		id.Scopes = sanitizeScopes(id.Scopes)
		if f.requireActor && id.Actor == "" {
			return Identity{}, ErrMissingActor
		}
		return id, nil
	}

	// 3. Authenticated enforcer.Principal from cloud auth middleware.
	if principal, ok := enforcer.PrincipalFromContext(ctx); ok {
		actor := strings.TrimSpace(principal.Subject)
		if actor == "" {
			actor = strings.TrimSpace(principal.UserID)
		}
		accountID := strings.TrimSpace(principal.AccountID)
		if accountID == "" {
			accountID = accountFromCtx(ctx)
		}
		var scopes []string
		if f.scopeResolver != nil {
			resolved, err := f.scopeResolver(ctx, principal)
			if err != nil {
				return Identity{}, err
			}
			scopes = sanitizeScopes(resolved)
		} else if f.enforcer != nil && actor != "" && principal.Domain() != "" {
			perms, err := f.enforcer.AllowedPermissions(ctx, actor, principal.Domain())
			if err != nil {
				return Identity{}, err
			}
			scopes = formatPermissions(perms)
		}
		if f.requireActor && actor == "" {
			return Identity{}, ErrMissingActor
		}
		return Identity{
			Actor:     actor,
			Scopes:    scopes,
			AccountID: accountID,
		}, nil
	}

	// 4. Verified internal replica hop (already authenticated via X-Hugo-Hop-Auth
	// HMAC-SHA256 by routing.Hopper.ServeHTTP): trust ONLY the three stamped
	// identity headers carried across the hop.
	if trustedHop && r != nil {
		actor := strings.TrimSpace(r.Header.Get(HeaderActor))
		scopes := sanitizeScopes(strings.Fields(r.Header.Get(HeaderScopes)))
		accountID := accountFromCtx(ctx)
		if accountID == "" {
			accountID = strings.TrimSpace(r.Header.Get(HeaderAccount))
		}
		if f.requireActor && actor == "" {
			return Identity{}, ErrMissingActor
		}
		return Identity{
			Actor:     actor,
			Scopes:    scopes,
			AccountID: accountID,
		}, nil
	}

	// 5. Fallback: no cloud principal. Untrusted client headers are NEVER used.
	if f.requireActor {
		return Identity{}, ErrMissingActor
	}
	return Identity{
		AccountID: accountFromCtx(ctx),
	}, nil
}

func (f *Forwarder) getRemoteForwarder() ports.Forwarder {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.remoteForwarder
}

func (f *Forwarder) recordTelemetry(
	ctx context.Context,
	start time.Time,
	opClass string,
	accountID string,
	meta ForwardMeta,
	routeMode string,
	status int,
	outcome string,
	err error,
	span trace.Span,
) {
	elapsed := f.clock.Now().Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	ms := float64(elapsed.Microseconds()) / 1000.0

	// Strictly bounded op_class attribute only; zero entity IDs on metrics.
	f.latencyHist.Record(ctx, ms, attribute.String("op_class", opClass))

	if span != nil {
		span.SetAttributes(
			attribute.String("route_mode", routeMode),
			attribute.String("outcome", outcome),
		)
		if status > 0 {
			span.SetAttributes(attribute.Int("http.response.status_code", status))
		}
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, outcome)
		}
	}

	level := slog.LevelInfo
	if err != nil && !errors.Is(err, ports.ErrBotOffline) {
		level = slog.LevelWarn
	}
	f.logger.Log(ctx, level, "tun.tun_forward",
		slog.String("account_id", accountID),
		slog.String("bot_id", meta.BotID),
		slog.String("run_id", meta.RunID),
		slog.String("outcome", outcome),
		slog.String("op_class", opClass),
		slog.String("route_mode", routeMode),
		slog.Int("status", status),
	)
}

type localHopForwarder struct {
	parent *Forwarder
}

func (l *localHopForwarder) Forward(w http.ResponseWriter, r *http.Request, deviceID string) error {
	if l == nil || l.parent == nil {
		return ports.ErrBotOffline
	}
	return l.parent.forward(w, r, deviceID, true)
}

type responseTracker struct {
	http.ResponseWriter
	committed bool
	hijacked  bool
	status    int
}

var (
	_ http.Flusher  = (*responseTracker)(nil)
	_ http.Hijacker = (*responseTracker)(nil)
)

func (s *responseTracker) WriteHeader(code int) {
	if !s.committed && (code >= 200 || code == http.StatusSwitchingProtocols) {
		s.committed = true
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *responseTracker) Write(p []byte) (int, error) {
	if !s.committed {
		s.committed = true
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(p)
}

func (s *responseTracker) Flush() {
	_ = s.FlushError()
}

func (s *responseTracker) FlushError() error {
	err := http.NewResponseController(s.ResponseWriter).Flush()
	if !errors.Is(err, http.ErrNotSupported) {
		if !s.committed {
			s.committed = true
			if s.status == 0 {
				s.status = http.StatusOK
			}
		}
	}
	return err
}

func (s *responseTracker) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(s.ResponseWriter).Hijack()
	if err == nil {
		s.committed = true
		s.hijacked = true
	}
	return conn, rw, err
}

func (s *responseTracker) Unwrap() http.ResponseWriter {
	return s.ResponseWriter
}

func (s *responseTracker) isCommitted() bool {
	return s.committed || s.hijacked
}

func (s *responseTracker) statusCode() int {
	return s.status
}

func serveProxyCatchAbort(proxy *httputil.ReverseProxy, w http.ResponseWriter, r *http.Request) (aborted bool) {
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				aborted = true
				return
			}
			panic(p)
		}
	}()
	proxy.ServeHTTP(w, r)
	return false
}

func callForwardCatchAbort(remote ports.Forwarder, w http.ResponseWriter, r *http.Request, deviceID string) (err error, aborted bool) {
	defer func() {
		if p := recover(); p != nil {
			if p == http.ErrAbortHandler {
				aborted = true
				return
			}
			panic(p)
		}
	}()
	return remote.Forward(w, r, deviceID), false
}

// stripUntrustedHeaders removes client-supplied hop-by-hop headers (including
// Connection and every header nominated by Connection, except a valid
// Upgrade: websocket handshake), all X-Hugo-* headers, Authorization,
// Proxy-Authorization, and Cookie. It iterates the map directly with
// case-insensitive matching and delete(h, k) so non-canonical map keys cannot
// bypass stripping.
func stripUntrustedHeaders(h http.Header) {
	if h == nil {
		return
	}

	nominated := make(map[string]struct{})
	hasUpgradeToken := false
	hasWebSocketUpgrade := false

	for k, vals := range h {
		if strings.EqualFold(k, "Connection") {
			for _, v := range vals {
				for _, tok := range strings.Split(v, ",") {
					t := strings.ToLower(strings.TrimSpace(tok))
					if t == "" {
						continue
					}
					if t == "upgrade" {
						hasUpgradeToken = true
					}
					nominated[t] = struct{}{}
				}
			}
		} else if strings.EqualFold(k, "Upgrade") {
			for _, v := range vals {
				for _, tok := range strings.Split(v, ",") {
					if strings.EqualFold(strings.TrimSpace(tok), "websocket") {
						hasWebSocketUpgrade = true
					}
				}
			}
		}
	}

	keepWebSocketUpgrade := hasUpgradeToken && hasWebSocketUpgrade

	for k := range h {
		lower := strings.ToLower(k)
		if strings.HasPrefix(lower, untrustedHugoHeaderPrefix) ||
			lower == "authorization" ||
			lower == "proxy-authorization" ||
			lower == "cookie" ||
			lower == "connection" ||
			lower == "keep-alive" ||
			lower == "proxy-authenticate" ||
			lower == "proxy-connection" ||
			lower == "te" ||
			lower == "trailers" ||
			lower == "transfer-encoding" ||
			lower == "upgrade" {
			delete(h, k)
			continue
		}
		if _, strip := nominated[lower]; strip {
			delete(h, k)
		}
	}

	if keepWebSocketUpgrade {
		h.Set("Connection", "Upgrade")
		h.Set("Upgrade", "websocket")
	}
}

func stampIdentityHeaders(h http.Header, ident Identity) {
	if h == nil {
		return
	}
	if ident.Actor != "" {
		h.Set(HeaderActor, ident.Actor)
	}
	if len(ident.Scopes) > 0 {
		h.Set(HeaderScopes, strings.Join(ident.Scopes, " "))
	}
	if ident.AccountID != "" {
		h.Set(HeaderAccount, ident.AccountID)
	}
}

func injectTraceHeaders(ctx context.Context, prop propagation.TextMapPropagator, h http.Header) {
	if prop == nil || h == nil {
		return
	}
	if trace.SpanContextFromContext(ctx).IsValid() {
		for k := range h {
			if strings.EqualFold(k, "traceparent") || strings.EqualFold(k, "tracestate") {
				delete(h, k)
			}
		}
	}
	prop.Inject(ctx, propagation.HeaderCarrier(h))
}

func sanitizeScopes(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		for _, tok := range strings.Fields(s) {
			if tok == "" {
				continue
			}
			if _, dup := seen[tok]; dup {
				continue
			}
			seen[tok] = struct{}{}
			out = append(out, tok)
		}
	}
	sort.Strings(out)
	return out
}

func formatPermissions(perms []enforcer.Permission) []string {
	if len(perms) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(perms))
	out := make([]string, 0, len(perms))
	for _, p := range perms {
		obj := strings.TrimSpace(p.Obj)
		act := strings.TrimSpace(p.Act)
		if obj == "" || act == "" {
			continue
		}
		tok := obj + ":" + act
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	sort.Strings(out)
	return out
}

func inferOpClass(explicit string, r *http.Request) string {
	switch strings.ToLower(strings.TrimSpace(explicit)) {
	case OpClassLive:
		return OpClassLive
	case OpClassStream:
		return OpClassStream
	case OpClassMessage:
		return OpClassMessage
	case OpClassApproval:
		return OpClassApproval
	case OpClassConfig:
		return OpClassConfig
	case OpClassRPC:
		return OpClassRPC
	}
	if r != nil {
		if strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream") ||
			strings.HasSuffix(r.URL.Path, "/events") {
			return OpClassStream
		}
	}
	return OpClassLive
}

func classifyProxyError(ctx context.Context, sess *hub.Session, streamHandedOff bool, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, hub.ErrBodyTooLarge) {
		return hub.ErrBodyTooLarge
	}
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	// Once the yamux stream has been handed to http.Transport, request headers
	// and body bytes may already have been transmitted (draining r.Body). Do not
	// classify post-send stream closures or EOFs as ports.ErrBotOffline, so
	// callers never retry via RemoteForwarder or enqueue an exhausted body.
	if streamHandedOff {
		if (sess != nil && sess.IsClosed()) ||
			errors.Is(err, hub.ErrSessionClosed) ||
			errors.Is(err, io.EOF) ||
			errors.Is(err, io.ErrUnexpectedEOF) ||
			errors.Is(err, net.ErrClosed) {
			return fmt.Errorf("%w: %v", ErrUpstreamClosed, err)
		}
		return err
	}
	if (sess != nil && sess.IsClosed()) || errors.Is(err, hub.ErrSessionClosed) {
		return ports.ErrBotOffline
	}
	return err
}

func outcomeForError(err error) string {
	switch {
	case errors.Is(err, ports.ErrBotOffline):
		return "bot_offline"
	case errors.Is(err, ErrUpstreamClosed):
		return "upstream_closed"
	case errors.Is(err, http.ErrAbortHandler):
		return "stream_aborted"
	case errors.Is(err, hub.ErrBodyTooLarge):
		return "body_too_large"
	case errors.Is(err, hub.ErrStreamLimitExceeded):
		return "stream_limit_exceeded"
	case errors.Is(err, ErrMissingActor):
		return "missing_actor"
	case errors.Is(err, context.Canceled):
		return "client_canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "proxy_error"
	}
}

func extractDeviceID(r *http.Request, custom func(*http.Request) string) string {
	if custom != nil {
		return strings.TrimSpace(custom(r))
	}
	for _, param := range []string{"deviceId", "device_id"} {
		if v := strings.TrimSpace(chi.URLParam(r, param)); v != "" {
			return v
		}
	}
	return ""
}

func extractBotID(r *http.Request, custom func(*http.Request) string) string {
	if custom != nil {
		return strings.TrimSpace(custom(r))
	}
	for _, param := range []string{"botId", "bot_id"} {
		if v := strings.TrimSpace(chi.URLParam(r, param)); v != "" {
			return v
		}
	}
	return ""
}

func accountFromCtx(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if acc, ok := ports.AccountFromContext(ctx); ok {
		return strings.TrimSpace(acc)
	}
	return ""
}

func resolveAccountForOffline(ctx context.Context) string {
	if acc := accountFromCtx(ctx); acc != "" {
		return acc
	}
	if principal, ok := enforcer.PrincipalFromContext(ctx); ok {
		return strings.TrimSpace(principal.AccountID)
	}
	return ""
}

// WireApp attaches the tunnel Forwarder (and TargetResolver when store repos
// are registered) to cloud API and Hub instances. Registered append-only from
// cmd/hugo-cloud/wire.go.
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	if a.Config.Role != app.RoleHub && a.Config.Role != app.RoleAPI {
		return
	}

	var (
		sessions   SessionLookup
		hopper     *routing.Hopper
		routingReg *routing.Registry
		enf        *enforcer.Enforcer
	)
	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup(hub.RepoNameSessions); ok {
			if reg, ok := raw.(SessionLookup); ok {
				sessions = reg
			}
		}
		if raw, ok := a.Repos.Lookup(routing.RepoNameHopper); ok {
			if h, ok := raw.(*routing.Hopper); ok {
				hopper = h
			}
		}
		if raw, ok := a.Repos.Lookup(routing.RepoNameRegistry); ok {
			if r, ok := raw.(*routing.Registry); ok {
				routingReg = r
			}
		}
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if e, ok := raw.(*enforcer.Enforcer); ok {
				enf = e
			}
		}
	}

	resolver := wireTargetResolver(a, sessions, routingReg)

	var (
		latencyHist    telemetry.Float64Histogram
		tracerProvider trace.TracerProvider
	)
	if a.Telemetry != nil {
		if a.Telemetry.Instruments != nil {
			latencyHist = a.Telemetry.Instruments.TunnelForwardLatency
		}
		tracerProvider = a.Telemetry.TracerProvider
	}

	var remoteFwd ports.Forwarder
	if hopper != nil {
		remoteFwd = hopper
	}

	fwd, err := New(Config{
		Sessions:         sessions,
		RemoteForwarder:  remoteFwd,
		TargetResolver:   resolver,
		Enforcer:         enf,
		LatencyHistogram: latencyHist,
		TracerProvider:   tracerProvider,
		Logger:           a.Logger,
		Clock:            a.Clock,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.Warn("tun.tun_forward", slog.String("outcome", "wire_error"))
		}
		return
	}

	// On RoleHub, bind the routing Hopper's LocalForwarder to fwd.LocalForwarder()
	// so inbound cross-replica hops proxy directly into local yamux sessions.
	if a.Config.Role == app.RoleHub && routingReg != nil && a.Secrets != nil {
		if secret, ok := lookupSecret(context.Background(), a.Secrets, "HUGO_TUNNEL_HOP_SECRET"); ok {
			hubHopper, hopErr := routing.NewHopper(routing.HopConfig{
				Registry:       routingReg,
				SharedSecret:   []byte(secret),
				LocalForwarder: fwd.LocalForwarder(),
				Clock:          a.Clock,
				Logger:         a.Logger,
				TracerProvider: tracerProvider,
			})
			if hopErr == nil {
				fwd.SetRemoteForwarder(hubHopper)
				if a.Repos != nil {
					a.Repos.Register(routing.RepoNameHopper, hubHopper)
				}
			}
		}
	}

	a.Forwarder = fwd
	if a.Repos != nil {
		a.Repos.Register(RepoNameForwarder, fwd)
		if resolver != nil {
			a.Repos.Register(RepoNameTargetResolver, resolver)
		}
	}
}

func wireTargetResolver(a *app.App, sessions SessionLookup, routingReg *routing.Registry) *TargetResolver {
	if a == nil || a.Repos == nil {
		return nil
	}

	var (
		botRepo      ports.BotRepo[bots.Bot]
		leaseRepo    ports.BotLeaseRepo[devices.BotLease]
		deviceRepo   ports.DeviceRepo[devices.Device]
		computerRepo ports.ComputerRepo[computers.Computer]
	)

	if raw, ok := a.Repos.Lookup("bots.store"); ok {
		if s, ok := raw.(*bots.Store); ok && s != nil {
			botRepo = s.Bots()
		}
	}
	if raw, ok := a.Repos.Lookup("devices.store"); ok {
		if s, ok := raw.(*devices.Store); ok && s != nil {
			deviceRepo = s.Devices
			leaseRepo = s.BotLeases
		}
	}
	if leaseRepo == nil {
		if raw, ok := a.Repos.Lookup("devices.bot_leases"); ok {
			if r, ok := raw.(ports.BotLeaseRepo[devices.BotLease]); ok {
				leaseRepo = r
			}
		}
	}
	if raw, ok := a.Repos.Lookup("computers.computers"); ok {
		if r, ok := raw.(ports.ComputerRepo[computers.Computer]); ok {
			computerRepo = r
		}
	} else if raw, ok := a.Repos.Lookup("computers.store"); ok {
		if s, ok := raw.(*computers.Store); ok && s != nil {
			computerRepo = s.Computers()
		}
	}

	if botRepo == nil {
		return nil
	}

	var online OnlineChecker
	if sessions != nil || routingReg != nil {
		online = OnlineCheckerFunc(func(ctx context.Context, accountID, deviceID string) bool {
			if sessions != nil {
				if sess, err := sessions.GetForAccount(accountID, deviceID); err == nil && sess != nil && !sess.IsClosed() {
					return true
				}
			}
			if routingReg != nil {
				if _, err := routingReg.LookupForAccount(ctx, accountID, deviceID); err == nil {
					return true
				}
			}
			return false
		})
	}

	resolver, err := NewTargetResolver(TargetResolverConfig{
		Bots:      botRepo,
		Leases:    leaseRepo,
		Computers: computerRepo,
		Devices:   deviceRepo,
		Online:    online,
		Clock:     a.Clock,
	})
	if err != nil {
		return nil
	}
	return resolver
}

func lookupSecret(ctx context.Context, secrets ports.Secrets, key string) (string, bool) {
	if secrets == nil {
		return "", false
	}
	for _, ref := range []string{"env:" + key, key} {
		val, err := secrets.Get(ctx, ref)
		if err == nil && strings.TrimSpace(val) != "" {
			return strings.TrimSpace(val), true
		}
	}
	return "", false
}
