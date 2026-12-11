package telemetry

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	noopmetric "go.opentelemetry.io/otel/metric/noop"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

const (
	unmatchedRoute       = "unmatched"
	defaultClientTimeout = 30 * time.Second
)

// HTTPMiddlewareOption configures telemetry HTTP server middleware.
type HTTPMiddlewareOption func(*httpMiddlewareConfig)

type httpMiddlewareConfig struct {
	tracerProvider trace.TracerProvider
	meterProvider  metric.MeterProvider
	propagator     propagation.TextMapPropagator
	duration       *Float64Histogram
}

// WithHTTPTracerProvider overrides the TracerProvider used by Middleware.
func WithHTTPTracerProvider(tp trace.TracerProvider) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		c.tracerProvider = tp
	}
}

// WithHTTPMeterProvider overrides the MeterProvider used by Middleware to
// record hugo.http.server.duration. Any previously supplied duration histogram
// is cleared so the overridden MeterProvider is used instead.
func WithHTTPMeterProvider(mp metric.MeterProvider) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		c.meterProvider = mp
		c.duration = nil
	}
}

// WithHTTPPropagator overrides the TextMapPropagator used by Middleware.
func WithHTTPPropagator(p propagation.TextMapPropagator) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		c.propagator = p
	}
}

// WithHTTPDurationHistogram supplies a pre-built hugo.http.server.duration
// histogram instrument to Middleware.
func WithHTTPDurationHistogram(h Float64Histogram) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		c.duration = &h
	}
}

type dynamicPropagator struct{}

func (dynamicPropagator) Inject(ctx context.Context, carrier propagation.TextMapCarrier) {
	otel.GetTextMapPropagator().Inject(ctx, carrier)
}

func (dynamicPropagator) Extract(ctx context.Context, carrier propagation.TextMapCarrier) context.Context {
	return otel.GetTextMapPropagator().Extract(ctx, carrier)
}

func (dynamicPropagator) Fields() []string {
	return otel.GetTextMapPropagator().Fields()
}

type statusResponseWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.status = code
		w.wroteHeader = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.wroteHeader = true
	}
	return w.ResponseWriter.Write(p)
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("telemetry: underlying ResponseWriter does not support hijacking")
	}
	return h.Hijack()
}

func routePattern(r *http.Request) string {
	if r == nil {
		return unmatchedRoute
	}
	if rctx := chi.RouteContext(r.Context()); rctx != nil {
		if pat := strings.TrimSpace(rctx.RoutePattern()); pat != "" {
			return pat
		}
	}
	if pat := strings.TrimSpace(r.Pattern); pat != "" {
		// Go 1.22+ ServeMux patterns may be prefixed with a method, e.g. "GET /items/{id}".
		if _, rest, hasSpace := strings.Cut(pat, " "); hasSpace {
			pat = strings.TrimSpace(rest)
		}
		if pat != "" {
			return pat
		}
	}
	return unmatchedRoute
}

func statusClass(code int) string {
	switch {
	case code >= 100 && code < 200:
		return "1xx"
	case code >= 200 && code < 300:
		return "2xx"
	case code >= 300 && code < 400:
		return "3xx"
	case code >= 400 && code < 500:
		return "4xx"
	case code >= 500 && code < 600:
		return "5xx"
	default:
		return "other"
	}
}

func sameProvider(a, b any) bool {
	if a == nil || b == nil {
		return a == b
	}
	ta, tb := reflect.TypeOf(a), reflect.TypeOf(b)
	if ta != tb || !ta.Comparable() {
		return false
	}
	return a == b
}

// Middleware returns Chi-compatible otelhttp server middleware for service.
// It extracts incoming W3C trace context, starts a server span, updates the
// span name and http.route attribute with Chi's low-cardinality route template
// (never raw path IDs), and records the catalogued hugo.http.server.duration
// histogram in milliseconds.
func Middleware(service string, opts ...HTTPMiddlewareOption) func(http.Handler) http.Handler {
	var cfg httpMiddlewareConfig
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if strings.TrimSpace(service) == "" {
		service = "hugo-unknown"
	}

	return func(next http.Handler) http.Handler {
		var (
			mu         sync.RWMutex
			cachedTP   trace.TracerProvider
			cachedMP   metric.MeterProvider
			cachedHist Float64Histogram
			cachedH    http.Handler
		)

		resolve := func() (http.Handler, Float64Histogram) {
			tp := cfg.tracerProvider
			if tp == nil {
				tp = otel.GetTracerProvider()
			}
			mp := cfg.meterProvider
			if mp == nil {
				mp = otel.GetMeterProvider()
			}

			mu.RLock()
			if cachedH != nil && sameProvider(cachedTP, tp) && sameProvider(cachedMP, mp) {
				h, hist := cachedH, cachedHist
				mu.RUnlock()
				return h, hist
			}
			mu.RUnlock()

			mu.Lock()
			defer mu.Unlock()
			if cachedH != nil && sameProvider(cachedTP, tp) && sameProvider(cachedMP, mp) {
				return cachedH, cachedHist
			}

			var hist Float64Histogram
			if cfg.duration != nil {
				hist = *cfg.duration
			} else if mp != nil {
				if h, err := NewHTTPServerDuration(mp.Meter(InstrumentationName)); err == nil {
					hist = h
				}
			}

			prop := cfg.propagator
			if prop == nil {
				prop = dynamicPropagator{}
			}

			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start := time.Now()
				srw := &statusResponseWriter{
					ResponseWriter: w,
					status:         http.StatusOK,
				}
				panicked := true
				defer func() {
					status := srw.status
					if panicked && !srw.wroteHeader {
						status = http.StatusInternalServerError
					}
					route := routePattern(r)
					durationMs := float64(time.Since(start).Nanoseconds()) / float64(time.Millisecond)
					if durationMs < 0 {
						durationMs = 0
					}

					if span := trace.SpanFromContext(r.Context()); span.IsRecording() {
						if route != unmatchedRoute {
							span.SetAttributes(attribute.String("http.route", route))
							span.SetName(r.Method + " " + route)
						}
					}

					hist.Record(
						r.Context(),
						durationMs,
						attribute.String("route", route),
						attribute.String("method", r.Method),
						attribute.String("status_class", statusClass(status)),
						attribute.String("http.request.method", r.Method),
						attribute.Int("http.response.status_code", status),
					)
				}()

				next.ServeHTTP(srw, r)
				panicked = false
			})

			// Pass noopmetric to otelhttp so it does not emit uncatalogued
			// http.server.* metrics; hugo.http.server.duration is recorded above.
			wrapped := otelhttp.NewHandler(
				inner,
				service,
				otelhttp.WithTracerProvider(tp),
				otelhttp.WithMeterProvider(noopmetric.NewMeterProvider()),
				otelhttp.WithPropagators(prop),
				otelhttp.WithSpanNameFormatter(func(_ string, r *http.Request) string {
					if route := routePattern(r); route != unmatchedRoute {
						return r.Method + " " + route
					}
					return r.Method
				}),
			)

			cachedTP = tp
			cachedMP = mp
			cachedHist = hist
			cachedH = wrapped
			return wrapped, hist
		}

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if chi.RouteContext(r.Context()) == nil {
				rctx := chi.NewRouteContext()
				if routes, ok := next.(chi.Routes); ok {
					rctx.Routes = routes
				}
				r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
			}
			h, _ := resolve()
			h.ServeHTTP(w, r)
		})
	}
}

// HTTPClientOption configures NewHTTPClient.
type HTTPClientOption func(*httpClientConfig)

type httpClientConfig struct {
	timeout           time.Duration
	baseTransport     http.RoundTripper
	tracerProvider    trace.TracerProvider
	meterProvider     metric.MeterProvider
	propagator        propagation.TextMapPropagator
	spanNameFormatter func(string, *http.Request) string
}

// WithHTTPClientTimeout sets the timeout on the returned *http.Client.
func WithHTTPClientTimeout(d time.Duration) HTTPClientOption {
	return func(c *httpClientConfig) {
		c.timeout = d
	}
}

// WithHTTPClientTransport sets the base http.RoundTripper wrapped by otelhttp.
func WithHTTPClientTransport(rt http.RoundTripper) HTTPClientOption {
	return func(c *httpClientConfig) {
		c.baseTransport = rt
	}
}

// WithHTTPClientTracerProvider overrides the TracerProvider used by NewHTTPClient.
func WithHTTPClientTracerProvider(tp trace.TracerProvider) HTTPClientOption {
	return func(c *httpClientConfig) {
		c.tracerProvider = tp
	}
}

// WithHTTPClientMeterProvider overrides the MeterProvider passed to otelhttp.NewTransport.
func WithHTTPClientMeterProvider(mp metric.MeterProvider) HTTPClientOption {
	return func(c *httpClientConfig) {
		c.meterProvider = mp
	}
}

// WithHTTPClientPropagator overrides the TextMapPropagator used by NewHTTPClient.
func WithHTTPClientPropagator(p propagation.TextMapPropagator) HTTPClientOption {
	return func(c *httpClientConfig) {
		c.propagator = p
	}
}

// WithHTTPClientSpanNameFormatter overrides the client span name formatter.
func WithHTTPClientSpanNameFormatter(fn func(string, *http.Request) string) HTTPClientOption {
	return func(c *httpClientConfig) {
		c.spanNameFormatter = fn
	}
}

// NewHTTPClient returns an *http.Client instrumented with otelhttp for client
// span creation and W3C trace context propagation.
func NewHTTPClient(opts ...HTTPClientOption) *http.Client {
	cfg := httpClientConfig{
		timeout: defaultClientTimeout,
		spanNameFormatter: func(_ string, r *http.Request) string {
			return "HTTP " + r.Method
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	base := cfg.baseTransport
	if base == nil {
		base = http.DefaultTransport
	}

	tp := cfg.tracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}

	mp := cfg.meterProvider
	if mp == nil {
		mp = noopmetric.NewMeterProvider()
	}

	prop := cfg.propagator
	if prop == nil {
		prop = dynamicPropagator{}
	}

	transport := otelhttp.NewTransport(
		base,
		otelhttp.WithTracerProvider(tp),
		otelhttp.WithMeterProvider(mp),
		otelhttp.WithPropagators(prop),
		otelhttp.WithSpanNameFormatter(cfg.spanNameFormatter),
	)

	return &http.Client{
		Timeout:   cfg.timeout,
		Transport: transport,
	}
}
