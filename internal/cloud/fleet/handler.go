package fleet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CodeFleetUnavailable is the stable Problem code returned with HTTP 503
	// when the fleet prober fails as a whole (VERSIONING.md V4).
	CodeFleetUnavailable = "FLEET_UNAVAILABLE"

	// DefaultRateLimitRequests is the per-IP request budget per minute (VER-024).
	DefaultRateLimitRequests = 60

	// DefaultRateLimitWindow is the rate-limit window duration (VER-024).
	DefaultRateLimitWindow = time.Minute

	// DefaultMaxRateLimitBuckets bounds memory for per-IP rate-limit buckets.
	DefaultMaxRateLimitBuckets = 10000
)

// HandlerConfig configures the unauthenticated GET /api/v1/healthz handler.
type HandlerConfig struct {
	// Prober performs self and fleet health probes.
	Prober *Prober

	// PublicDetail controls whether anonymous callers see hostnames and error
	// messages (VER-024, HEALTH_PUBLIC_DETAIL). When false, anonymous responses
	// scrub error messages and runnerd hostnames.
	PublicDetail bool

	// IsAdmin reports whether the incoming request is authenticated as an admin
	// who receives unredacted detail even when PublicDetail is false.
	IsAdmin func(*http.Request) bool

	// Clock supplies deterministic time for rate limiting (defaults to ports.RealClock{}).
	Clock ports.Clock

	// RateLimitRequests overrides the 60 req/min default when > 0.
	RateLimitRequests int

	// RateLimitWindow overrides the 1m default when > 0.
	RateLimitWindow time.Duration

	// MaxRateLimitBuckets caps per-IP bucket map size (defaults to 10000).
	MaxRateLimitBuckets int

	// TrustedProxies optionally lists reverse-proxy CIDRs (e.g. ingress proxy)
	// from which X-Forwarded-For is consulted right-to-left for client IP. When
	// empty (default), only r.RemoteAddr (httpx.ClientIP) is used so callers
	// cannot spoof X-Forwarded-For to bypass the per-IP rate limit.
	TrustedProxies []*net.IPNet
}

// Handler serves GET /api/v1/healthz (operationId getFleetHealth).
type Handler struct {
	prober         *Prober
	publicDetail   bool
	isAdmin        func(*http.Request) bool
	limiter        *httpx.RateLimiter
	trustedProxies []*net.IPNet
}

// NewHandler constructs a Handler for GET /api/v1/healthz.
func NewHandler(cfg HandlerConfig) *Handler {
	reqs := cfg.RateLimitRequests
	if reqs <= 0 {
		reqs = DefaultRateLimitRequests
	}
	win := cfg.RateLimitWindow
	if win <= 0 {
		win = DefaultRateLimitWindow
	}
	maxBuckets := cfg.MaxRateLimitBuckets
	if maxBuckets <= 0 {
		maxBuckets = DefaultMaxRateLimitBuckets
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	trusted := append([]*net.IPNet(nil), cfg.TrustedProxies...)
	h := &Handler{
		prober:         cfg.Prober,
		publicDetail:   cfg.PublicDetail,
		isAdmin:        cfg.IsAdmin,
		trustedProxies: trusted,
	}
	h.limiter = httpx.NewRateLimiter(httpx.RateLimitConfig{
		Requests:   reqs,
		Window:     win,
		Clock:      clk,
		MaxBuckets: maxBuckets,
		KeyFunc:    h.rateLimitKey,
	})
	return h
}

// GetFleetHealth implements gen.ServerInterface for GET /api/v1/healthz.
func (h *Handler) GetFleetHealth(w http.ResponseWriter, r *http.Request, params gen.GetFleetHealthParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	key := h.rateLimitKey(r)
	allowed, remaining, retryAfter := h.limiter.Allow(key)
	w.Header().Set(httpx.HeaderRateLimitRemaining, strconv.Itoa(remaining))
	if !allowed {
		retrySeconds := int(math.Ceil(retryAfter.Seconds()))
		if retrySeconds < 1 {
			retrySeconds = 1
		}
		w.Header().Set(httpx.HeaderRetryAfter, strconv.Itoa(retrySeconds))
		httpx.ErrorContext(
			w,
			r.Context(),
			http.StatusTooManyRequests,
			httpx.CodeRateLimited,
			httpx.Problem{
				Status: http.StatusTooManyRequests,
				Code:   httpx.CodeRateLimited,
				Detail: "rate limit exceeded; retry after " + strconv.Itoa(retrySeconds) + "s",
			},
		)
		return
	}

	if h.prober == nil {
		h.writeUnavailable(w, r)
		return
	}

	probeAll := params.All != nil && *params.All
	var (
		report *gen.FleetReport
		err    error
	)
	if probeAll {
		report, err = h.prober.ProbeAll(r.Context())
	} else {
		report, err = h.prober.SelfReport(r.Context())
	}
	// getFleetHealth declares only 200/429/503, so a canceled or expired request
	// context is a whole-probe failure like any other (VERSIONING.md V4).
	if err != nil || report == nil {
		h.writeUnavailable(w, r)
		return
	}

	isAdmin := h.isAdmin != nil && h.isAdmin(r)
	if !h.publicDetail && !isAdmin {
		RedactReport(report)
	} else {
		scrubReportMessages(report)
	}

	_ = httpx.WriteJSON(w, http.StatusOK, report)
}

func (h *Handler) writeUnavailable(w http.ResponseWriter, r *http.Request) {
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusServiceUnavailable),
		Status:  http.StatusServiceUnavailable,
		Code:    CodeFleetUnavailable,
		Detail:  "fleet health prober unavailable",
		TraceID: httpx.TraceIDFromContext(r.Context()),
	})
}

func (h *Handler) rateLimitKey(r *http.Request) string {
	return "ip:" + h.clientIP(r)
}

// clientIP extracts the caller IP safely. By default (no TrustedProxies), it
// delegates strictly to httpx.ClientIP (r.RemoteAddr) so spoofed X-Forwarded-For
// headers cannot bypass per-IP rate limiting. When TrustedProxies is configured
// and r.RemoteAddr belongs to a trusted proxy, it selects the rightmost non-proxy
// IP from X-Forwarded-For.
func (h *Handler) clientIP(r *http.Request) string {
	remote := httpx.ClientIP(r)
	if r == nil || len(h.trustedProxies) == 0 {
		return remote
	}
	remoteIP := net.ParseIP(remote)
	if remoteIP == nil || !h.isTrustedProxy(remoteIP) {
		return remote
	}
	// Proxies may append a separate X-Forwarded-For line instead of extending
	// the first one, so walk every line and every entry from the right.
	lines := r.Header.Values("X-Forwarded-For")
	for li := len(lines) - 1; li >= 0; li-- {
		parts := strings.Split(lines[li], ",")
		for i := len(parts) - 1; i >= 0; i-- {
			cand := strings.TrimSpace(parts[i])
			if cand == "" {
				continue
			}
			ip := net.ParseIP(cand)
			if ip == nil {
				// Malformed XFF token: fall back to RemoteAddr rather than allowing spoofed keys.
				return remote
			}
			if !h.isTrustedProxy(ip) {
				return ip.String()
			}
		}
	}
	return remote
}

func (h *Handler) isTrustedProxy(ip net.IP) bool {
	for _, cidr := range h.trustedProxies {
		if cidr != nil && cidr.Contains(ip) {
			return true
		}
	}
	return false
}

// RedactReport strips error messages, internal URLs, and remote agent hostnames
// for anonymous callers when health.public_detail=false (VER-024).
func RedactReport(report *gen.FleetReport) {
	if report == nil {
		return
	}
	for i := range report.Services {
		report.Services[i].Message = nil
	}
	for i := range report.Runnerd {
		report.Runnerd[i].Message = nil
		report.Runnerd[i].Service = fmt.Sprintf("agent-%d", i+1)
	}
}

// scrubReportMessages guarantees credentials, tokens, or secret-bearing URLs
// never appear in error messages even when health.public_detail=true.
func scrubReportMessages(report *gen.FleetReport) {
	if report == nil {
		return
	}
	for i := range report.Services {
		if report.Services[i].Message != nil {
			scrubbed := app.ScrubText(*report.Services[i].Message)
			report.Services[i].Message = strPtrIfNotEmpty(scrubbed)
		}
	}
	for i := range report.Runnerd {
		if report.Runnerd[i].Message != nil {
			scrubbed := app.ScrubText(*report.Runnerd[i].Message)
			report.Runnerd[i].Message = strPtrIfNotEmpty(scrubbed)
		}
	}
}

// fleetServer serves GetFleetHealth from the fleet Handler and delegates every
// other operation to the embedded ServerInterface chosen by resolve.
type fleetServer struct {
	gen.ServerInterface
	handler *Handler

	// base is the non-fleet ServerInterface present when the wrapper was built.
	base gen.ServerInterface
	// app, when set, lets resolve fall back to App.StrictServer, which a wire.go
	// hook registered after WireApp may still assign before the router is built.
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so GetFleetHealth is served by h while all
// other operations delegate to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newFleetServer(base, h, nil)
	s.resolve()
	return s
}

func newFleetServer(base gen.ServerInterface, h *Handler, a *app.App) *fleetServer {
	if prev, ok := base.(*fleetServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &fleetServer{handler: h, base: base, app: a}
}

// resolve picks the delegate the App router itself would mount without the
// fleet wrapper: App.Server, else App.StrictServer through the generated strict
// handler with the App's error handlers, else gen.Unimplemented{}.
func (s *fleetServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

// resolveMiddleware resolves the delegate on the first API request, after every
// wire.go registration has run. Every generated operation passes through it
// before the promoted delegate methods are called, so the once.Do provides the
// happens-before edge for reading the embedded ServerInterface.
func (s *fleetServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *fleetServer) GetFleetHealth(w http.ResponseWriter, r *http.Request, params gen.GetFleetHealthParams) {
	s.handler.GetFleetHealth(w, r, params)
}

// WireApp registers the fleet prober and GET /api/v1/healthz handler onto a
// hugo-cloud API App from cmd/hugo-cloud/wire.go. Non-API roles are left untouched.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	reg, err := NewRegistry(RegistryConfig{
		Env:          a.Config.Env,
		SelfService:  a.Config.ServiceName,
		BifrostURL:   a.Config.BifrostURL,
		EndpointsRaw: a.Config.FleetEndpointsRaw,
	})

	var prober *Prober
	if err != nil {
		if a.Logger != nil {
			a.Logger.Error("inf.inf_fleet",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "invalid_fleet_endpoints"),
			)
		}
		prober = NewUnavailableProber(err)
	} else {
		corpus := NewManifestCorpusProvider(CorpusConfig{
			ServiceName: a.Config.ServiceName,
		})
		opts := []ProberOption{
			WithClock(a.Clock),
			WithLogger(a.Logger),
			WithCorpusProvider(corpus),
			WithSkillsBundleVersionProvider(corpus.SkillsBundleVersion),
		}
		if a.Telemetry != nil {
			opts = append(opts, WithVersionMatchGauge(a.Telemetry.Instruments.FleetVersionMatch))
			if a.Telemetry.MeterProvider != nil {
				opts = append(opts, WithMetricFlusher(a.Telemetry.MeterProvider))
			}
		}
		var lookup *schemaVersionLookup
		if strings.TrimSpace(a.Config.DatabaseURL) != "" {
			lookup = &schemaVersionLookup{
				dsn:         a.Config.DatabaseURL,
				serviceName: a.Config.ServiceName,
				logger:      a.Logger,
			}
			opts = append(opts, WithSchemaVersionProvider(lookup.Lookup))
		}
		prober = NewProber(reg, opts...)
		// Closers run in reverse order: the prober stops its probes before the
		// schema lookup closes the DB pool they may be reading.
		if lookup != nil {
			a.AddCloser(lookup.Close)
		}
		a.AddCloser(prober.Close)
	}

	if a.Repos != nil {
		a.Repos.Register("fleet.prober", prober)
		if reg != nil {
			a.Repos.Register("fleet.registry", reg)
		}
	}

	rateLimitReqs := 0
	if raw := strings.TrimSpace(os.Getenv("HUGO_HEALTH_RATE_LIMIT_REQUESTS")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			rateLimitReqs = parsed
		}
	}

	handler := NewHandler(HandlerConfig{
		Prober:            prober,
		PublicDetail:      a.Config.HealthPublicDetail,
		Clock:             a.Clock,
		RateLimitRequests: rateLimitReqs,
	})
	s := newFleetServer(a.Server, handler, a)
	if a.Server != nil {
		s.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, s.resolveMiddleware)
	}
	a.Server = s
}

// SchemaVersionReader reports the highest applied migration version without
// comparing it to the migrations embedded in the binary (*migrate.Runner).
type SchemaVersionReader interface {
	CurrentVersion(ctx context.Context) (int64, error)
}

// SchemaVersion formats the database's highest applied migration as
// FleetReport.schemaVersion ("0008"). It reads the version table directly, so
// an older replica serving during an expand-only rolling upgrade (database
// ahead of its embedded migrations) still reports the live schema instead of
// failing with migrate.ErrSchemaNewer.
func SchemaVersion(ctx context.Context, r SchemaVersionReader) (string, error) {
	if r == nil {
		return "", errors.New("schema version reader is nil")
	}
	v, err := r.CurrentVersion(ctx)
	if err != nil || v <= 0 {
		return "", err
	}
	return fmt.Sprintf("%04d", v), nil
}

type schemaVersionLookup struct {
	dsn         string
	serviceName string
	logger      *slog.Logger

	mu     sync.RWMutex
	runner *migrate.Runner
	closed bool
}

func (l *schemaVersionLookup) Lookup(ctx context.Context) (string, error) {
	l.mu.RLock()
	if l.closed {
		l.mu.RUnlock()
		return "", errors.New("schema lookup closed")
	}
	r := l.runner
	if r != nil {
		defer l.mu.RUnlock()
		return SchemaVersion(ctx, r)
	}
	l.mu.RUnlock()

	opened, err := migrate.OpenCloud(
		ctx,
		l.dsn,
		migrate.WithLogger(l.logger),
		migrate.WithServiceName(l.serviceName),
	)
	if err != nil {
		return "", err
	}

	l.mu.Lock()
	if l.closed {
		l.mu.Unlock()
		_ = opened.Close()
		return "", errors.New("schema lookup closed")
	}
	if l.runner == nil {
		l.runner = opened
	} else {
		_ = opened.Close()
	}
	l.mu.Unlock()

	l.mu.RLock()
	defer l.mu.RUnlock()
	if l.closed || l.runner == nil {
		return "", errors.New("schema lookup closed")
	}
	return SchemaVersion(ctx, l.runner)
}

func (l *schemaVersionLookup) Close(context.Context) error {
	l.mu.Lock()
	l.closed = true
	r := l.runner
	l.runner = nil
	l.mu.Unlock()
	if r != nil {
		return r.Close()
	}
	return nil
}
