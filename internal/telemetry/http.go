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

// Bounded API category labels emitted on HTTP SLA metrics (docs/spec/OBSERVABILITY.md).
const (
	APICategoryAuth            = "auth"
	APICategoryBots            = "bots"
	APICategoryRuns            = "runs"
	APICategoryInference       = "inference"
	APICategoryRoutingProfiles = "routing_profiles"
	APICategoryBilling         = "billing"
	APICategoryEntitlements    = "entitlements"
	APICategoryFleetDevices    = "fleet_devices"
	APICategoryMCPIntegrations = "mcp_integrations"
	APICategoryPlatformAdmin   = "platform_admin"
	APICategoryOrgPortal       = "org_portal"
	APICategoryHealthPublic    = "health_public"
	APICategoryOther           = "other"
)

// Bounded SLA breach bucket labels emitted on hugo.http.server.sla.breaches.
const (
	SLABucketLatencySLO      = "latency_slo"
	SLABucketAvailability5xx = "availability_5xx"
)

// ClassifyAPICategory maps a templated route pattern or request path to one of
// the 13 bounded API categories defined in docs/spec/OBSERVABILITY.md. Never
// returns raw path segments or entity IDs.
func ClassifyAPICategory(routeOrPath string) string {
	p := strings.ToLower(strings.TrimSpace(routeOrPath))
	if idx := strings.IndexByte(p, '?'); idx >= 0 {
		p = p[:idx]
	}
	if p == "" || p == unmatchedRoute {
		return APICategoryOther
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	p = strings.TrimSuffix(p, "/")
	if p == "" {
		return APICategoryHealthPublic
	}

	// Health & public endpoints.
	if p == "/healthz" || p == "/health" || p == "/readyz" || p == "/livez" || p == "/version" ||
		p == "/api/v1/health" || p == "/api/v1/healthz" || p == "/api/v1/readyz" || p == "/api/v1/version" ||
		p == "/api/v1/public" || strings.HasPrefix(p, "/api/v1/public/") ||
		strings.HasPrefix(p, "/api/v1/openapi") || strings.HasPrefix(p, "/openapi") {
		return APICategoryHealthPublic
	}

	// Platform Admin control plane.
	if p == "/api/v1/platform" || strings.HasPrefix(p, "/api/v1/platform/") ||
		p == "/admin/platform" || strings.HasPrefix(p, "/admin/platform/") {
		return APICategoryPlatformAdmin
	}

	// Authentication, identity, permissions, tokens, SCIM & SSO.
	if p == "/api/v1/auth" || strings.HasPrefix(p, "/api/v1/auth/") ||
		p == "/api/v1/me" || p == "/api/v1/me/permissions" || p == "/api/v1/me/profile" ||
		p == "/api/v1/me/password" || p == "/api/v1/me/auth-methods" ||
		p == "/api/v1/tokens" || strings.HasPrefix(p, "/api/v1/tokens/") ||
		p == "/api/v1/token-policies" || strings.HasPrefix(p, "/api/v1/token-policies/") ||
		p == "/api/v1/api-keys" || strings.HasPrefix(p, "/api/v1/api-keys/") ||
		p == "/scim" || strings.HasPrefix(p, "/scim/") ||
		p == "/api/v1/scim" || strings.HasPrefix(p, "/api/v1/scim/") ||
		p == "/oauth" || strings.HasPrefix(p, "/oauth/") {
		return APICategoryAuth
	}

	// Model routing, profiles, browser routing & prompt packs.
	if p == "/api/v1/inference/select" ||
		strings.HasPrefix(p, "/api/v1/model-profiles") ||
		strings.HasPrefix(p, "/api/v1/models/profiles") ||
		strings.HasPrefix(p, "/api/v1/routing") ||
		strings.HasPrefix(p, "/api/v1/browser-backends") ||
		strings.HasPrefix(p, "/api/v1/browser-routing") ||
		strings.HasPrefix(p, "/api/v1/prompts") ||
		strings.HasPrefix(p, "/api/v1/prompt-packs") ||
		(strings.HasPrefix(p, "/api/v1/bots/") && strings.HasSuffix(p, "/runs/select")) {
		return APICategoryRoutingProfiles
	}

	// Inference proxy, tiers & BYOK/available models.
	if p == "/api/v1/inference" || strings.HasPrefix(p, "/api/v1/inference/") ||
		p == "/api/v1/inference-tiers" || strings.HasPrefix(p, "/api/v1/inference-tiers/") ||
		strings.HasPrefix(p, "/v1/chat/") || strings.HasPrefix(p, "/v1/responses") ||
		strings.HasPrefix(p, "/v1/embeddings") || strings.HasPrefix(p, "/v1/models") ||
		strings.HasPrefix(p, "/api/v1/me/byok") || strings.HasPrefix(p, "/api/v1/me/available-models") {
		return APICategoryInference
	}

	// Billing, usage, credits & budgets.
	if p == "/api/v1/billing" || strings.HasPrefix(p, "/api/v1/billing/") ||
		p == "/api/v1/usage" || strings.HasPrefix(p, "/api/v1/usage/") ||
		p == "/api/v1/credits" || strings.HasPrefix(p, "/api/v1/credits/") ||
		p == "/api/v1/budgets" || strings.HasPrefix(p, "/api/v1/budgets/") ||
		p == "/api/v1/invoices" || strings.HasPrefix(p, "/api/v1/invoices/") ||
		p == "/api/v1/prices" || strings.HasPrefix(p, "/api/v1/prices/") {
		return APICategoryBilling
	}

	// Plans, entitlements & quotas.
	if p == "/api/v1/entitlements" || strings.HasPrefix(p, "/api/v1/entitlements/") ||
		p == "/api/v1/plans" || strings.HasPrefix(p, "/api/v1/plans/") ||
		p == "/api/v1/limits" || strings.HasPrefix(p, "/api/v1/limits/") ||
		p == "/api/v1/quotas" || strings.HasPrefix(p, "/api/v1/quotas/") {
		return APICategoryEntitlements
	}

	// MCP, integrations, plugins, connectors & credentials.
	if p == "/api/v1/mcp" || strings.HasPrefix(p, "/api/v1/mcp/") ||
		p == "/mcp" || strings.HasPrefix(p, "/mcp/") ||
		p == "/api/v1/integrations" || strings.HasPrefix(p, "/api/v1/integrations/") ||
		p == "/api/v1/connectors" || strings.HasPrefix(p, "/api/v1/connectors/") ||
		p == "/api/v1/plugins" || strings.HasPrefix(p, "/api/v1/plugins/") ||
		p == "/api/v1/credentials" || strings.HasPrefix(p, "/api/v1/credentials/") ||
		p == "/api/v1/tools" || strings.HasPrefix(p, "/api/v1/tools/") {
		return APICategoryMCPIntegrations
	}

	// Org / team portal, accounts, audit, policies & approvals.
	if p == "/api/v1/accounts" || strings.HasPrefix(p, "/api/v1/accounts/") ||
		p == "/api/v1/org" || strings.HasPrefix(p, "/api/v1/org/") ||
		p == "/api/v1/orgs" || strings.HasPrefix(p, "/api/v1/orgs/") ||
		p == "/api/v1/team" || strings.HasPrefix(p, "/api/v1/team/") ||
		p == "/api/v1/portal" || strings.HasPrefix(p, "/api/v1/portal/") ||
		p == "/api/v1/members" || strings.HasPrefix(p, "/api/v1/members/") ||
		p == "/api/v1/invites" || strings.HasPrefix(p, "/api/v1/invites/") ||
		p == "/api/v1/audit" || strings.HasPrefix(p, "/api/v1/audit/") ||
		p == "/api/v1/policies" || strings.HasPrefix(p, "/api/v1/policies/") ||
		p == "/api/v1/approvals" || strings.HasPrefix(p, "/api/v1/approvals/") ||
		p == "/api/v1/sso" || strings.HasPrefix(p, "/api/v1/sso/") {
		return APICategoryOrgPortal
	}

	// Fleet, devices, companions, computers, tunnel, realtime events, sync, storage & notifications.
	if p == "/api/v1/fleet" || strings.HasPrefix(p, "/api/v1/fleet/") ||
		p == "/api/v1/devices" || strings.HasPrefix(p, "/api/v1/devices/") ||
		p == "/api/v1/companions" || strings.HasPrefix(p, "/api/v1/companions/") ||
		p == "/api/v1/computers" || strings.HasPrefix(p, "/api/v1/computers/") ||
		p == "/api/v1/tunnel" || strings.HasPrefix(p, "/api/v1/tunnel/") ||
		p == "/tunnel" || strings.HasPrefix(p, "/tunnel/") ||
		p == "/api/v1/events" || strings.HasPrefix(p, "/api/v1/events/") ||
		p == "/api/v1/sync" || strings.HasPrefix(p, "/api/v1/sync/") ||
		p == "/api/v1/storage" || strings.HasPrefix(p, "/api/v1/storage/") ||
		p == "/api/v1/notifications" || strings.HasPrefix(p, "/api/v1/notifications/") ||
		p == "/api/v1/push" || strings.HasPrefix(p, "/api/v1/push/") {
		return APICategoryFleetDevices
	}

	// Runs, conversations, messages, routines, tasks, transfers & research.
	if p == "/api/v1/runs" || strings.HasPrefix(p, "/api/v1/runs/") ||
		p == "/api/v1/conversations" || strings.HasPrefix(p, "/api/v1/conversations/") ||
		p == "/api/v1/messages" || strings.HasPrefix(p, "/api/v1/messages/") ||
		p == "/api/v1/tasks" || strings.HasPrefix(p, "/api/v1/tasks/") ||
		p == "/api/v1/transfers" || strings.HasPrefix(p, "/api/v1/transfers/") ||
		p == "/api/v1/routines" || strings.HasPrefix(p, "/api/v1/routines/") ||
		p == "/api/v1/research" || strings.HasPrefix(p, "/api/v1/research/") ||
		(strings.HasPrefix(p, "/api/v1/bots/") && (strings.Contains(p, "/runs") || strings.Contains(p, "/conversations") || strings.Contains(p, "/tasks") || strings.Contains(p, "/routines"))) {
		return APICategoryRuns
	}

	// Bots, roster, memory, knowledge, KV, calendar, boards, DMs, skills & teach.
	if p == "/api/v1/bots" || strings.HasPrefix(p, "/api/v1/bots/") ||
		p == "/api/v1/roster" || strings.HasPrefix(p, "/api/v1/roster/") ||
		p == "/api/v1/memory" || strings.HasPrefix(p, "/api/v1/memory/") ||
		p == "/api/v1/knowledge" || strings.HasPrefix(p, "/api/v1/knowledge/") ||
		p == "/api/v1/kv" || strings.HasPrefix(p, "/api/v1/kv/") ||
		p == "/api/v1/calendar" || strings.HasPrefix(p, "/api/v1/calendar/") ||
		p == "/api/v1/boards" || strings.HasPrefix(p, "/api/v1/boards/") ||
		p == "/api/v1/dms" || strings.HasPrefix(p, "/api/v1/dms/") ||
		p == "/api/v1/channels" || strings.HasPrefix(p, "/api/v1/channels/") ||
		p == "/api/v1/assignments" || strings.HasPrefix(p, "/api/v1/assignments/") ||
		p == "/api/v1/attachments" || strings.HasPrefix(p, "/api/v1/attachments/") ||
		p == "/api/v1/skills" || strings.HasPrefix(p, "/api/v1/skills/") ||
		p == "/api/v1/teach" || strings.HasPrefix(p, "/api/v1/teach/") {
		return APICategoryBots
	}

	return APICategoryOther
}

// SLAThresholdMs returns the default p95/request latency SLO threshold in
// milliseconds for an API category. Requests exceeding this threshold increment
// hugo.http.server.sla.breaches with sla_bucket="latency_slo".
func SLAThresholdMs(apiCategory string) float64 {
	switch apiCategory {
	case APICategoryHealthPublic:
		return 250
	case APICategoryInference, APICategoryRuns, APICategoryMCPIntegrations:
		return 2500
	default:
		return 500
	}
}

// HTTPMiddlewareOption configures telemetry HTTP server middleware.
type HTTPMiddlewareOption func(*httpMiddlewareConfig)

type httpMiddlewareConfig struct {
	tracerProvider trace.TracerProvider
	meterProvider  metric.MeterProvider
	propagator     propagation.TextMapPropagator
	duration       *Float64Histogram
	requests       *Int64Counter
	inFlight       *Int64UpDownCounter
	slaBreaches    *Int64Counter
	slaThresholdFn func(string) float64
}

// WithHTTPTracerProvider overrides the TracerProvider used by Middleware.
func WithHTTPTracerProvider(tp trace.TracerProvider) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		c.tracerProvider = tp
	}
}

// WithHTTPMeterProvider overrides the MeterProvider used by Middleware to
// record HTTP SLA metrics. Any previously supplied pre-built HTTP instruments
// are cleared so the overridden MeterProvider is used instead.
func WithHTTPMeterProvider(mp metric.MeterProvider) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		c.meterProvider = mp
		c.duration = nil
		c.requests = nil
		c.inFlight = nil
		c.slaBreaches = nil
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

// WithHTTPInstruments supplies pre-built HTTP SLA instruments from an
// Instruments bundle to Middleware.
func WithHTTPInstruments(inst *Instruments) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		if inst == nil {
			return
		}
		dur := inst.HTTPServerDuration
		reqs := inst.HTTPServerRequests
		inFlight := inst.HTTPServerInFlight
		breaches := inst.HTTPServerSLABreaches
		c.duration = &dur
		c.requests = &reqs
		c.inFlight = &inFlight
		c.slaBreaches = &breaches
	}
}

// WithHTTPSLAThreshold overrides the per-category SLA latency threshold (in ms)
// used by Middleware to classify hugo.http.server.sla.breaches.
func WithHTTPSLAThreshold(fn func(apiCategory string) float64) HTTPMiddlewareOption {
	return func(c *httpMiddlewareConfig) {
		c.slaThresholdFn = fn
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
	hijacked    bool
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
	conn, rw, err := h.Hijack()
	if err == nil {
		w.hijacked = true
		if !w.wroteHeader {
			w.status = http.StatusSwitchingProtocols
			w.wroteHeader = true
		}
	}
	return conn, rw, err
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
			mu       sync.RWMutex
			cachedTP trace.TracerProvider
			cachedMP metric.MeterProvider
			cachedH  http.Handler
		)

		slaThreshold := cfg.slaThresholdFn
		if slaThreshold == nil {
			slaThreshold = SLAThresholdMs
		}

		resolve := func() http.Handler {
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
				h := cachedH
				mu.RUnlock()
				return h
			}
			mu.RUnlock()

			mu.Lock()
			defer mu.Unlock()
			if cachedH != nil && sameProvider(cachedTP, tp) && sameProvider(cachedMP, mp) {
				return cachedH
			}

			var (
				hist        Float64Histogram
				requests    Int64Counter
				inFlight    Int64UpDownCounter
				slaBreaches Int64Counter
			)
			var meter metric.Meter
			if mp != nil {
				meter = mp.Meter(InstrumentationName)
			}
			if cfg.duration != nil {
				hist = *cfg.duration
			} else if meter != nil {
				if h, err := NewHTTPServerDuration(meter); err == nil {
					hist = h
				}
			}
			if cfg.requests != nil {
				requests = *cfg.requests
			} else if meter != nil {
				if c, err := NewHTTPServerRequests(meter); err == nil {
					requests = c
				}
			}
			if cfg.inFlight != nil {
				inFlight = *cfg.inFlight
			} else if meter != nil {
				if ud, err := NewHTTPServerInFlight(meter); err == nil {
					inFlight = ud
				}
			}
			if cfg.slaBreaches != nil {
				slaBreaches = *cfg.slaBreaches
			} else if meter != nil {
				if c, err := NewHTTPServerSLABreaches(meter); err == nil {
					slaBreaches = c
				}
			}

			prop := cfg.propagator
			if prop == nil {
				prop = dynamicPropagator{}
			}

			inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				start := time.Now()
				rawPath := ""
				if r.URL != nil {
					rawPath = r.URL.Path
				}
				entryCategory := ClassifyAPICategory(rawPath)
				inFlight.Add(
					r.Context(),
					1,
					attribute.String("api_category", entryCategory),
					attribute.String("http_method", r.Method),
				)
				srw := &statusResponseWriter{
					ResponseWriter: w,
					status:         http.StatusOK,
				}
				panicked := true
				defer func() {
					inFlight.Add(
						r.Context(),
						-1,
						attribute.String("api_category", entryCategory),
						attribute.String("http_method", r.Method),
					)
					status := srw.status
					if panicked && !srw.wroteHeader {
						status = http.StatusInternalServerError
					}
					route := routePattern(r)
					cat := entryCategory
					if route != unmatchedRoute {
						cat = ClassifyAPICategory(route)
					}
					cls := statusClass(status)
					durationMs := float64(time.Since(start).Nanoseconds()) / float64(time.Millisecond)
					if durationMs < 0 {
						durationMs = 0
					}

					if span := trace.SpanFromContext(r.Context()); span.IsRecording() {
						span.SetAttributes(attribute.String("hugo.api_category", cat))
						if route != unmatchedRoute {
							span.SetAttributes(attribute.String("http.route", route))
							span.SetName(r.Method + " " + route)
						}
					}

					hist.Record(
						r.Context(),
						durationMs,
						attribute.String("api_category", cat),
						attribute.String("route_pattern", route),
						attribute.String("route", route),
						attribute.String("method", r.Method),
						attribute.String("status_class", cls),
						attribute.String("http.request.method", r.Method),
						attribute.Int("http.response.status_code", status),
					)

					requests.Add(
						r.Context(),
						1,
						attribute.String("api_category", cat),
						attribute.String("http_method", r.Method),
						attribute.String("route_pattern", route),
						attribute.Int("status_code", status),
						attribute.String("status_class", cls),
					)

					if status >= 500 {
						slaBreaches.Add(
							r.Context(),
							1,
							attribute.String("api_category", cat),
							attribute.String("http_method", r.Method),
							attribute.String("route_pattern", route),
							attribute.String("sla_bucket", SLABucketAvailability5xx),
							attribute.String("status_class", cls),
						)
					}
					isLongLivedStream := srw.hijacked || strings.HasPrefix(strings.ToLower(w.Header().Get("Content-Type")), "text/event-stream")
					if !isLongLivedStream {
						if threshold := slaThreshold(cat); threshold > 0 && durationMs > threshold {
							slaBreaches.Add(
								r.Context(),
								1,
								attribute.String("api_category", cat),
								attribute.String("http_method", r.Method),
								attribute.String("route_pattern", route),
								attribute.String("sla_bucket", SLABucketLatencySLO),
								attribute.String("status_class", cls),
							)
						}
					}
				}()

				next.ServeHTTP(srw, r)
				panicked = false
			})

			// Pass noopmetric to otelhttp so it does not emit uncatalogued
			// http.server.* metrics; catalogued hugo.http.server.* metrics are recorded above.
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
			cachedH = wrapped
			return wrapped
		}

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if chi.RouteContext(r.Context()) == nil {
				rctx := chi.NewRouteContext()
				if routes, ok := next.(chi.Routes); ok {
					rctx.Routes = routes
				}
				r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
			}
			resolve().ServeHTTP(w, r)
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
