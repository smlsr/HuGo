package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploggrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetricgrpc"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	otellogglobal "go.opentelemetry.io/otel/log/global"
	"go.opentelemetry.io/otel/propagation"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"google.golang.org/grpc/credentials"
)

const (
	defaultOTLPEndpoint    = "http://hugo-otel-collector:4317"
	defaultEnvironment     = "local"
	defaultExportTimeout   = 2 * time.Second
	defaultMetricInterval  = 30 * time.Second
	defaultWarningInterval = 30 * time.Second
	defaultShutdownTimeout = 5 * time.Second
)

// Option configures telemetry.Setup.
type Option func(*setupConfig)

type setupConfig struct {
	endpoint        string
	endpointSet     bool
	insecure        *bool
	environment     string
	instanceID      string
	exportTimeout   time.Duration
	metricInterval  time.Duration
	warningInterval time.Duration
	warningWriter   io.Writer
	logWriter       io.Writer
	logLevel        slog.Leveler
	setGlobal       bool
	disableRetry    bool
	noExport        bool
	clock           func() time.Time

	spanExporter   sdktrace.SpanExporter
	spanProcessor  sdktrace.SpanProcessor
	metricExporter sdkmetric.Exporter
	metricReader   sdkmetric.Reader
	logExporter    sdklog.Exporter
	logProcessor   sdklog.Processor
}

// WithEndpoint overrides the OTLP gRPC collector endpoint (accepts either a
// scheme-qualified URL like "http://127.0.0.1:4317" or bare "host:port").
func WithEndpoint(endpoint string) Option {
	return func(c *setupConfig) {
		c.endpoint = strings.TrimSpace(endpoint)
		c.endpointSet = true
	}
}

// WithInsecure explicitly enables or disables plaintext gRPC when using a
// schemeless endpoint.
func WithInsecure(insecure bool) Option {
	return func(c *setupConfig) {
		c.insecure = &insecure
	}
}

// WithEnvironment sets the deployment.environment resource attribute
// (defaults to HUGO_ENV, then "local").
func WithEnvironment(env string) Option {
	return func(c *setupConfig) {
		c.environment = strings.TrimSpace(env)
	}
}

// WithInstanceID sets the service.instance.id resource attribute
// (defaults to a per-boot "<hostname>-<8hex>" identifier, or a generated UUID
// if the hostname is unavailable, so container restarts inside the same
// Kubernetes pod never collide on Cloud Monitoring time series; CR-052).
func WithInstanceID(id string) Option {
	return func(c *setupConfig) {
		c.instanceID = strings.TrimSpace(id)
	}
}

// WithExportTimeout bounds each OTLP export attempt (default 2s).
func WithExportTimeout(d time.Duration) Option {
	return func(c *setupConfig) {
		if d > 0 {
			c.exportTimeout = d
		}
	}
}

// WithMetricInterval sets the PeriodicReader export interval for OTLP metrics
// (default 30s).
func WithMetricInterval(d time.Duration) Option {
	return func(c *setupConfig) {
		if d > 0 {
			c.metricInterval = d
		}
	}
}

// WithWarningInterval sets the minimum interval between dropped-export warning
// log lines when the collector is unreachable (default 30s).
func WithWarningInterval(d time.Duration) Option {
	return func(c *setupConfig) {
		if d > 0 {
			c.warningInterval = d
		}
	}
}

// WithWarningWriter sets the destination for rate-limited export drop warnings
// (default os.Stderr). Warnings are never bridged back into OTel logs.
func WithWarningWriter(w io.Writer) Option {
	return func(c *setupConfig) {
		c.warningWriter = w
	}
}

// WithLogWriter sets the JSON output writer for Providers.Logger (default os.Stdout).
func WithLogWriter(w io.Writer) Option {
	return func(c *setupConfig) {
		c.logWriter = w
	}
}

// WithLogLevel sets the minimum log level for Providers.Logger (default slog.LevelInfo).
func WithLogLevel(level slog.Leveler) Option {
	return func(c *setupConfig) {
		c.logLevel = level
	}
}

// WithSetGlobal controls whether Setup registers the created providers and
// propagators as process-wide OpenTelemetry globals (default true).
func WithSetGlobal(v bool) Option {
	return func(c *setupConfig) {
		c.setGlobal = v
	}
}

// WithDisableRetry disables OTLP gRPC exporter retries so unreachable endpoints
// fail immediately.
func WithDisableRetry() Option {
	return func(c *setupConfig) {
		c.disableRetry = true
	}
}

// WithNoExport disables OTLP gRPC exporter setup while keeping structured JSON
// logging, resource attributes, trace context propagation, and in-process
// instruments active. Equivalent to setting OTEL_SDK_DISABLED=true.
func WithNoExport() Option {
	return func(c *setupConfig) {
		c.noExport = true
	}
}

func isOTELSDKDisabled() bool {
	v := strings.TrimSpace(os.Getenv("OTEL_SDK_DISABLED"))
	if v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	return err == nil && b
}

// WithSpanExporter injects a custom trace exporter (e.g. tracetest.InMemoryExporter)
// using a synchronous span processor for deterministic testing.
func WithSpanExporter(exp sdktrace.SpanExporter) Option {
	return func(c *setupConfig) {
		c.spanExporter = exp
	}
}

// WithSpanProcessor injects a custom trace SpanProcessor.
func WithSpanProcessor(sp sdktrace.SpanProcessor) Option {
	return func(c *setupConfig) {
		c.spanProcessor = sp
	}
}

// WithMetricExporter injects a custom metric Exporter wrapped in a PeriodicReader.
func WithMetricExporter(exp sdkmetric.Exporter) Option {
	return func(c *setupConfig) {
		c.metricExporter = exp
	}
}

// WithMetricReader injects a custom metric Reader (e.g. sdkmetric.NewManualReader()).
func WithMetricReader(r sdkmetric.Reader) Option {
	return func(c *setupConfig) {
		c.metricReader = r
	}
}

// WithLogExporter injects a custom log Exporter using a SimpleProcessor for
// deterministic testing.
func WithLogExporter(exp sdklog.Exporter) Option {
	return func(c *setupConfig) {
		c.logExporter = exp
	}
}

// WithLogProcessor injects a custom log Processor.
func WithLogProcessor(p sdklog.Processor) Option {
	return func(c *setupConfig) {
		c.logProcessor = p
	}
}

func withClock(fn func() time.Time) Option {
	return func(c *setupConfig) {
		c.clock = fn
	}
}

// Providers holds the OpenTelemetry SDK providers, catalog instruments, and
// structured logger initialized by Setup.
type Providers struct {
	Service        string
	Resource       *resource.Resource
	TracerProvider *sdktrace.TracerProvider
	MeterProvider  *sdkmetric.MeterProvider
	LoggerProvider *sdklog.LoggerProvider
	Instruments    *Instruments
	Logger         *slog.Logger

	warner       *rateLimitedWarner
	shutdownOnce sync.Once
	shutdownErr  error
}

// Middleware returns HTTP server middleware bound to this Providers instance.
func (p *Providers) Middleware(opts ...HTTPMiddlewareOption) func(http.Handler) http.Handler {
	base := []HTTPMiddlewareOption{
		WithHTTPTracerProvider(p.TracerProvider),
		WithHTTPMeterProvider(p.MeterProvider),
		WithHTTPPropagator(propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		)),
	}
	if p.Instruments != nil {
		base = append(base, WithHTTPInstruments(p.Instruments))
	}
	base = append(base, opts...)
	return Middleware(p.Service, base...)
}

// HTTPClient returns an instrumented *http.Client bound to this Providers instance.
func (p *Providers) HTTPClient(opts ...HTTPClientOption) *http.Client {
	base := []HTTPClientOption{
		WithHTTPClientTracerProvider(p.TracerProvider),
		WithHTTPClientPropagator(propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		)),
	}
	base = append(base, opts...)
	return NewHTTPClient(base...)
}

// DroppedExports returns the total number of telemetry export batches dropped
// due to collector export errors.
func (p *Providers) DroppedExports() int64 {
	if p == nil || p.warner == nil {
		return 0
	}
	return p.warner.TotalDropped()
}

// WarningsEmitted returns the number of rate-limited drop warning lines written.
func (p *Providers) WarningsEmitted() int64 {
	if p == nil || p.warner == nil {
		return 0
	}
	return p.warner.WarningsEmitted()
}

// ForceFlush flushes all telemetry providers.
func (p *Providers) ForceFlush(ctx context.Context) error {
	if p == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var errs []error
	if p.TracerProvider != nil {
		if err := p.TracerProvider.ForceFlush(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.MeterProvider != nil {
		if err := p.MeterProvider.ForceFlush(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if p.LoggerProvider != nil {
		if err := p.LoggerProvider.ForceFlush(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Shutdown flushes and shuts down all telemetry providers once.
func (p *Providers) Shutdown(ctx context.Context) error {
	if p == nil {
		return nil
	}
	p.shutdownOnce.Do(func() {
		if ctx == nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(context.Background(), defaultShutdownTimeout)
			defer cancel()
		}
		var errs []error
		if p.TracerProvider != nil {
			if err := p.TracerProvider.Shutdown(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		if p.MeterProvider != nil {
			if err := p.MeterProvider.Shutdown(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		if p.LoggerProvider != nil {
			if err := p.LoggerProvider.Shutdown(ctx); err != nil {
				errs = append(errs, err)
			}
		}
		p.shutdownErr = errors.Join(errs...)
	})
	return p.shutdownErr
}

type errorHandlerBox struct {
	h otel.ErrorHandler
}

var (
	globalErrHandlerOnce sync.Once
	activeErrHandler     atomic.Pointer[errorHandlerBox]
)

type globalErrorDispatcher struct{}

func (globalErrorDispatcher) Handle(err error) {
	if err == nil {
		return
	}
	if box := activeErrHandler.Load(); box != nil && box.h != nil {
		box.h.Handle(err)
	}
}

func installGlobalErrorHandler(h otel.ErrorHandler) {
	activeErrHandler.Store(&errorHandlerBox{h: h})
	globalErrHandlerOnce.Do(func() {
		otel.SetErrorHandler(globalErrorDispatcher{})
	})
}

// Setup builds OpenTelemetry tracer, meter, and logger providers for service
// over OTLP gRPC with resource attributes service.name, service.version
// (buildinfo.FullVersion()), service.instance.id, and deployment.environment.
//
// Connection setup is non-blocking; if the collector endpoint is unreachable at
// startup or runtime, Setup still succeeds and failed export batches are dropped
// with a rate-limited structured warning.
func Setup(ctx context.Context, service string, opts ...Option) (*Providers, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cfg := setupConfig{
		exportTimeout:   defaultExportTimeout,
		metricInterval:  defaultMetricInterval,
		warningInterval: defaultWarningInterval,
		warningWriter:   os.Stderr,
		logWriter:       os.Stdout,
		logLevel:        slog.LevelInfo,
		setGlobal:       true,
		clock:           time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	service = strings.TrimSpace(service)
	if service == "" {
		service = "hugo-unknown"
	}

	env := cfg.environment
	if env == "" {
		env = strings.TrimSpace(os.Getenv("HUGO_ENV"))
	}
	if env == "" {
		env = defaultEnvironment
	}

	instanceID := cfg.instanceID
	if instanceID == "" {
		instanceID = defaultInstanceID()
	}

	res := buildResource(service, instanceID, env)

	warner := newRateLimitedWarner(cfg.warningWriter, service, cfg.warningInterval, cfg.clock)
	noExport := cfg.noExport || isOTELSDKDisabled()

	var traceOpts []sdktrace.TracerProviderOption
	traceOpts = append(traceOpts, sdktrace.WithResource(res))
	switch {
	case cfg.spanProcessor != nil:
		traceOpts = append(traceOpts, sdktrace.WithSpanProcessor(cfg.spanProcessor))
	case cfg.spanExporter != nil:
		traceOpts = append(traceOpts, sdktrace.WithSyncer(cfg.spanExporter))
	case noExport:
	default:
		exp, err := newOTLPTraceExporter(ctx, &cfg)
		if err != nil {
			warner.Warn("traces", err)
		} else {
			wrapped := &droppingSpanExporter{
				inner:   exp,
				warner:  warner,
				timeout: cfg.exportTimeout,
			}
			traceOpts = append(traceOpts, sdktrace.WithBatcher(
				wrapped,
				sdktrace.WithExportTimeout(cfg.exportTimeout),
			))
		}
	}
	tp := sdktrace.NewTracerProvider(traceOpts...)

	var metricOpts []sdkmetric.Option
	metricOpts = append(metricOpts, sdkmetric.WithResource(res))
	switch {
	case cfg.metricReader != nil:
		metricOpts = append(metricOpts, sdkmetric.WithReader(cfg.metricReader))
	case cfg.metricExporter != nil:
		metricOpts = append(metricOpts, sdkmetric.WithReader(
			sdkmetric.NewPeriodicReader(
				cfg.metricExporter,
				sdkmetric.WithInterval(cfg.metricInterval),
				sdkmetric.WithTimeout(cfg.exportTimeout),
			),
		))
	case noExport:
	default:
		exp, err := newOTLPMetricExporter(ctx, &cfg)
		if err != nil {
			warner.Warn("metrics", err)
		} else {
			wrapped := &droppingMetricExporter{
				inner:   exp,
				warner:  warner,
				timeout: cfg.exportTimeout,
			}
			metricOpts = append(metricOpts, sdkmetric.WithReader(
				sdkmetric.NewPeriodicReader(
					wrapped,
					sdkmetric.WithInterval(cfg.metricInterval),
					sdkmetric.WithTimeout(cfg.exportTimeout),
				),
			))
		}
	}
	mp := sdkmetric.NewMeterProvider(metricOpts...)

	var logOpts []sdklog.LoggerProviderOption
	logOpts = append(logOpts, sdklog.WithResource(res))
	switch {
	case cfg.logProcessor != nil:
		logOpts = append(logOpts, sdklog.WithProcessor(cfg.logProcessor))
	case cfg.logExporter != nil:
		logOpts = append(logOpts, sdklog.WithProcessor(sdklog.NewSimpleProcessor(cfg.logExporter)))
	case noExport:
	default:
		exp, err := newOTLPLogExporter(ctx, &cfg)
		if err != nil {
			warner.Warn("logs", err)
		} else {
			wrapped := &droppingLogExporter{
				inner:   exp,
				warner:  warner,
				timeout: cfg.exportTimeout,
			}
			logOpts = append(logOpts, sdklog.WithProcessor(
				sdklog.NewBatchProcessor(
					wrapped,
					sdklog.WithExportTimeout(cfg.exportTimeout),
				),
			))
		}
	}
	lp := sdklog.NewLoggerProvider(logOpts...)

	instruments, err := NewInstruments(mp.Meter(InstrumentationName))
	if err != nil {
		_ = tp.Shutdown(ctx)
		_ = mp.Shutdown(ctx)
		_ = lp.Shutdown(ctx)
		return nil, err
	}

	loggerOpts := []LogHandlerOption{
		WithLogOutput(cfg.logWriter),
		WithLogMinLevel(cfg.logLevel),
	}
	if noExport && cfg.logProcessor == nil && cfg.logExporter == nil {
		loggerOpts = append(loggerOpts, WithDisableOTelLogBridge())
	} else {
		loggerOpts = append(loggerOpts, WithOTelLoggerProvider(lp))
	}
	logger := NewLogger(service, loggerOpts...)

	if cfg.setGlobal {
		installGlobalErrorHandler(warner)
		otel.SetTracerProvider(tp)
		otel.SetMeterProvider(mp)
		otellogglobal.SetLoggerProvider(lp)
		otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
			propagation.TraceContext{},
			propagation.Baggage{},
		))
	}

	return &Providers{
		Service:        service,
		Resource:       res,
		TracerProvider: tp,
		MeterProvider:  mp,
		LoggerProvider: lp,
		Instruments:    instruments,
		Logger:         logger,
		warner:         warner,
	}, nil
}

func defaultInstanceID() string {
	bootSuffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:8]
	host := strings.TrimSpace(buildinfo.Hostname())
	if host != "" && host != "unknown" {
		return host + "-" + bootSuffix
	}
	return uuid.NewString()
}

func buildResource(service, instanceID, env string) *resource.Resource {
	required := resource.NewSchemaless(
		attribute.String("service.name", service),
		attribute.String("service.version", buildinfo.FullVersion()),
		attribute.String("service.instance.id", instanceID),
		attribute.String("deployment.environment", env),
	)
	merged, err := resource.Merge(resource.Default(), required)
	if err != nil {
		return required
	}
	return merged
}

func resolveEndpoint(cfg *setupConfig, signalEnvKey string) (raw string, explicit bool) {
	if cfg.endpointSet {
		if cfg.endpoint == "" {
			return defaultOTLPEndpoint, true
		}
		return cfg.endpoint, true
	}
	if v := strings.TrimSpace(os.Getenv(signalEnvKey)); v != "" {
		return v, false
	}
	if v := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")); v != "" {
		return v, false
	}
	return defaultOTLPEndpoint, true
}

func retryBounds(cfg *setupConfig) (enabled bool, initial, maxInt, maxElapsed time.Duration) {
	if cfg.disableRetry {
		return false, 0, 0, 0
	}
	maxElapsed = min(cfg.exportTimeout, time.Second)
	if maxElapsed <= 200*time.Millisecond {
		return false, 0, 0, 0
	}
	return true, 50 * time.Millisecond, 250 * time.Millisecond, maxElapsed
}

func newOTLPTraceExporter(ctx context.Context, cfg *setupConfig) (sdktrace.SpanExporter, error) {
	var opts []otlptracegrpc.Option
	raw, _ := resolveEndpoint(cfg, "OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")
	if strings.Contains(raw, "://") {
		opts = append(opts, otlptracegrpc.WithEndpointURL(raw))
	} else {
		opts = append(opts, otlptracegrpc.WithEndpoint(raw))
	}
	if cfg.insecure != nil {
		if *cfg.insecure {
			opts = append(opts, otlptracegrpc.WithInsecure())
		} else {
			opts = append(opts, otlptracegrpc.WithTLSCredentials(credentials.NewClientTLSFromCert(nil, "")))
		}
	}
	opts = append(opts, otlptracegrpc.WithTimeout(cfg.exportTimeout))
	enabled, initial, maxInt, maxElapsed := retryBounds(cfg)
	opts = append(opts, otlptracegrpc.WithRetry(otlptracegrpc.RetryConfig{
		Enabled:         enabled,
		InitialInterval: initial,
		MaxInterval:     maxInt,
		MaxElapsedTime:  maxElapsed,
	}))
	return otlptracegrpc.New(ctx, opts...)
}

func newOTLPMetricExporter(ctx context.Context, cfg *setupConfig) (sdkmetric.Exporter, error) {
	var opts []otlpmetricgrpc.Option
	raw, _ := resolveEndpoint(cfg, "OTEL_EXPORTER_OTLP_METRICS_ENDPOINT")
	if strings.Contains(raw, "://") {
		opts = append(opts, otlpmetricgrpc.WithEndpointURL(raw))
	} else {
		opts = append(opts, otlpmetricgrpc.WithEndpoint(raw))
	}
	if cfg.insecure != nil {
		if *cfg.insecure {
			opts = append(opts, otlpmetricgrpc.WithInsecure())
		} else {
			opts = append(opts, otlpmetricgrpc.WithTLSCredentials(credentials.NewClientTLSFromCert(nil, "")))
		}
	}
	opts = append(opts, otlpmetricgrpc.WithTimeout(cfg.exportTimeout))
	enabled, initial, maxInt, maxElapsed := retryBounds(cfg)
	opts = append(opts, otlpmetricgrpc.WithRetry(otlpmetricgrpc.RetryConfig{
		Enabled:         enabled,
		InitialInterval: initial,
		MaxInterval:     maxInt,
		MaxElapsedTime:  maxElapsed,
	}))
	return otlpmetricgrpc.New(ctx, opts...)
}

func newOTLPLogExporter(ctx context.Context, cfg *setupConfig) (sdklog.Exporter, error) {
	var opts []otlploggrpc.Option
	raw, _ := resolveEndpoint(cfg, "OTEL_EXPORTER_OTLP_LOGS_ENDPOINT")
	if strings.Contains(raw, "://") {
		opts = append(opts, otlploggrpc.WithEndpointURL(raw))
	} else {
		opts = append(opts, otlploggrpc.WithEndpoint(raw))
	}
	if cfg.insecure != nil {
		if *cfg.insecure {
			opts = append(opts, otlploggrpc.WithInsecure())
		} else {
			opts = append(opts, otlploggrpc.WithTLSCredentials(credentials.NewClientTLSFromCert(nil, "")))
		}
	}
	opts = append(opts, otlploggrpc.WithTimeout(cfg.exportTimeout))
	enabled, initial, maxInt, maxElapsed := retryBounds(cfg)
	opts = append(opts, otlploggrpc.WithRetry(otlploggrpc.RetryConfig{
		Enabled:         enabled,
		InitialInterval: initial,
		MaxInterval:     maxInt,
		MaxElapsedTime:  maxElapsed,
	}))
	return otlploggrpc.New(ctx, opts...)
}

type rateLimitedWarner struct {
	mu               sync.Mutex
	w                io.Writer
	service          string
	interval         time.Duration
	now              func() time.Time
	lastWarn         time.Time
	droppedSinceLast int64
	totalDropped     int64
	warnEmitted      int64
}

func newRateLimitedWarner(w io.Writer, service string, interval time.Duration, clock func() time.Time) *rateLimitedWarner {
	if w == nil {
		w = io.Discard
	}
	if interval <= 0 {
		interval = defaultWarningInterval
	}
	if clock == nil {
		clock = time.Now
	}
	return &rateLimitedWarner{
		w:        w,
		service:  service,
		interval: interval,
		now:      clock,
	}
}

func (r *rateLimitedWarner) Handle(err error) {
	if err == nil {
		return
	}
	r.Warn("otel", err)
}

func (r *rateLimitedWarner) Warn(signal string, err error) {
	if err == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	r.totalDropped++
	now := r.now().UTC()
	if !r.lastWarn.IsZero() && now.Sub(r.lastWarn) < r.interval {
		r.droppedSinceLast++
		return
	}

	suppressed := r.droppedSinceLast
	r.droppedSinceLast = 0
	r.lastWarn = now
	r.warnEmitted++

	line := map[string]any{
		"ts":                    now.Format(time.RFC3339Nano),
		"level":                 "WARN",
		"msg":                   "telemetry export dropped; collector unreachable",
		"service":               r.service,
		"version":               buildinfo.FullVersion(),
		"commit":                buildinfo.ShortHash(),
		"trace_id":              "",
		"span_id":               "",
		"signal":                signal,
		"dropped_since_last":    suppressed,
		"total_dropped_exports": r.totalDropped,
		"error":                 ScrubString(err.Error(), false),
	}
	data, mErr := json.Marshal(line)
	if mErr != nil {
		return
	}
	_, _ = r.w.Write(append(data, '\n'))
}

func (r *rateLimitedWarner) TotalDropped() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.totalDropped
}

func (r *rateLimitedWarner) WarningsEmitted() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.warnEmitted
}

type droppingSpanExporter struct {
	inner   sdktrace.SpanExporter
	warner  *rateLimitedWarner
	timeout time.Duration
}

func (e *droppingSpanExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	if len(spans) == 0 {
		return nil
	}
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.ExportSpans(expCtx, spans); err != nil {
		e.warner.Warn("traces", err)
		return nil
	}
	return nil
}

func (e *droppingSpanExporter) Shutdown(ctx context.Context) error {
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.Shutdown(expCtx); err != nil {
		e.warner.Warn("traces", err)
	}
	return nil
}

type droppingMetricExporter struct {
	inner   sdkmetric.Exporter
	warner  *rateLimitedWarner
	timeout time.Duration
}

func (e *droppingMetricExporter) Temporality(k sdkmetric.InstrumentKind) metricdata.Temporality {
	return e.inner.Temporality(k)
}

func (e *droppingMetricExporter) Aggregation(k sdkmetric.InstrumentKind) sdkmetric.Aggregation {
	return e.inner.Aggregation(k)
}

func (e *droppingMetricExporter) Export(ctx context.Context, rm *metricdata.ResourceMetrics) error {
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.Export(expCtx, rm); err != nil {
		e.warner.Warn("metrics", err)
		return nil
	}
	return nil
}

func (e *droppingMetricExporter) ForceFlush(ctx context.Context) error {
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.ForceFlush(expCtx); err != nil {
		e.warner.Warn("metrics", err)
		return nil
	}
	return nil
}

func (e *droppingMetricExporter) Shutdown(ctx context.Context) error {
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.Shutdown(expCtx); err != nil {
		e.warner.Warn("metrics", err)
	}
	return nil
}

type droppingLogExporter struct {
	inner   sdklog.Exporter
	warner  *rateLimitedWarner
	timeout time.Duration
}

func (e *droppingLogExporter) Export(ctx context.Context, records []sdklog.Record) error {
	if len(records) == 0 {
		return nil
	}
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.Export(expCtx, records); err != nil {
		e.warner.Warn("logs", err)
		return nil
	}
	return nil
}

func (e *droppingLogExporter) ForceFlush(ctx context.Context) error {
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.ForceFlush(expCtx); err != nil {
		e.warner.Warn("logs", err)
		return nil
	}
	return nil
}

func (e *droppingLogExporter) Shutdown(ctx context.Context) error {
	expCtx, cancel := context.WithTimeout(ctx, e.timeout)
	defer cancel()
	if err := e.inner.Shutdown(expCtx); err != nil {
		e.warner.Warn("logs", err)
	}
	return nil
}
