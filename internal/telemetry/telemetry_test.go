package telemetry

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"go.opentelemetry.io/otel/attribute"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/resource"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	colmetricspb "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protojson"
)

const (
	helperEnvKey      = "HUGO_TELEMETRY_OTLP_HELPER"
	helperEndpointKey = "HUGO_TELEMETRY_OTLP_ENDPOINT"
)

func TestMain(m *testing.M) {
	if os.Getenv(helperEnvKey) == "1" {
		if err := runOTLPHelper(); err != nil {
			fmt.Fprintf(os.Stderr, "telemetry helper error: %v\n", err)
			os.Exit(1)
		}
		return
	}
	os.Exit(m.Run())
}

func runOTLPHelper() error {
	endpoint := os.Getenv(helperEndpointKey)
	if endpoint == "" {
		return errors.New("missing " + helperEndpointKey)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	p, err := Setup(
		ctx,
		"hugo-cloud-api",
		WithEndpoint(endpoint),
		WithEnvironment("local"),
		WithInstanceID("stamped-helper-1"),
		WithExportTimeout(3*time.Second),
		WithLogWriter(io.Discard),
		WithWarningWriter(io.Discard),
	)
	if err != nil {
		return err
	}

	r := chi.NewRouter()
	r.Use(Middleware("hugo-cloud-api"))
	r.Get("/api/v1/bots/{id}", func(w http.ResponseWriter, req *http.Request) {
		p.Logger.InfoContext(req.Context(), "bot read", "bot_id", chi.URLParam(req, "id"))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_01JSTAMPED", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		return fmt.Errorf("unexpected status %d", rec.Code)
	}

	if err := p.ForceFlush(ctx); err != nil {
		return err
	}
	return p.Shutdown(ctx)
}

func saveBuildInfo(t *testing.T) {
	t.Helper()
	origVersion := buildinfo.Version
	origBase := buildinfo.BaseVersion
	origBuild := buildinfo.BuildNumber
	origCommit := buildinfo.CommitHash
	origDate := buildinfo.BuildDate
	t.Cleanup(func() {
		buildinfo.Version = origVersion
		buildinfo.BaseVersion = origBase
		buildinfo.BuildNumber = origBuild
		buildinfo.CommitHash = origCommit
		buildinfo.BuildDate = origDate
	})
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", ".."))
	for _, rel := range []string{"VERSION", "Makefile", filepath.Join("docs", "spec", "OBSERVABILITY.md")} {
		if _, err := os.Stat(filepath.Join(root, rel)); err != nil {
			t.Fatalf("expected %s at repo root %s: %v", rel, root, err)
		}
	}
	return root
}

func cleanSubprocessEnv() []string {
	drop := map[string]struct{}{
		"GIT_DIR":                          {},
		"GIT_WORK_TREE":                    {},
		"GIT_INDEX_FILE":                   {},
		"GIT_OBJECT_DIRECTORY":             {},
		"GIT_ALTERNATE_OBJECT_DIRECTORIES": {},
		"GIT_COMMON_DIR":                   {},
		"MAKEFLAGS":                        {},
		"MFLAGS":                           {},
		"MAKEOVERRIDES":                    {},
		"BUILDINFO_ROOT":                   {},
		"BUILD_NUMBER":                     {},
		"GITHUB_RUN_NUMBER":                {},
		"RELEASE_SHA":                      {},
		"COMMIT_HASH":                      {},
		"GITHUB_SHA":                       {},
		"BUILD_DATE":                       {},
	}
	env := os.Environ()
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if _, skip := drop[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	return out
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *lockedBuffer) Reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf.Reset()
}

type inMemoryLogExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
}

func (e *inMemoryLogExporter) Export(_ context.Context, records []sdklog.Record) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, r := range records {
		e.records = append(e.records, r.Clone())
	}
	return nil
}

func (e *inMemoryLogExporter) Shutdown(context.Context) error   { return nil }
func (e *inMemoryLogExporter) ForceFlush(context.Context) error { return nil }

func (e *inMemoryLogExporter) Records() []sdklog.Record {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]sdklog.Record, len(e.records))
	copy(out, e.records)
	return out
}

func resourceAttrMap(res *resource.Resource) map[string]string {
	m := make(map[string]string)
	if res == nil {
		return m
	}
	for _, kv := range res.Attributes() {
		m[string(kv.Key)] = kv.Value.Emit()
	}
	return m
}

func attrSetMap(set attribute.Set) map[string]attribute.Value {
	m := make(map[string]attribute.Value)
	iter := set.Iter()
	for iter.Next() {
		kv := iter.Attribute()
		m[string(kv.Key)] = kv.Value
	}
	return m
}

func TestAC1_SetupRequestSpanAndLogShareTraceIDAndVersion(t *testing.T) {
	saveBuildInfo(t)
	buildinfo.Version = "0.1.0.42.a1b2c3d4e"
	buildinfo.BaseVersion = "0.1.0"
	buildinfo.BuildNumber = "42"
	buildinfo.CommitHash = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
	buildinfo.BuildDate = "2026-12-10T12:00:00Z"

	wantVersion := buildinfo.FullVersion()
	wantCommit := buildinfo.ShortHash()

	spanExp := tracetest.NewInMemoryExporter()
	metricReader := sdkmetric.NewManualReader()
	logExp := &inMemoryLogExporter{}
	var logBuf lockedBuffer

	ctx := context.Background()
	p, err := Setup(
		ctx,
		"hugo-cloud-api",
		WithEnvironment("staging"),
		WithInstanceID("api-pod-01"),
		WithSpanExporter(spanExp),
		WithMetricReader(metricReader),
		WithLogExporter(logExp),
		WithLogWriter(&logBuf),
	)
	if err != nil {
		t.Fatalf("Setup failed: %v", err)
	}
	t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

	resAttrs := resourceAttrMap(p.Resource)
	for k, want := range map[string]string{
		"service.name":           "hugo-cloud-api",
		"service.version":        wantVersion,
		"service.instance.id":    "api-pod-01",
		"deployment.environment": "staging",
	} {
		if got := resAttrs[k]; got != want {
			t.Errorf("resource[%q] = %q, want %q", k, got, want)
		}
	}

	r := chi.NewRouter()
	r.Use(Middleware("hugo-cloud-api"))
	r.Get("/api/v1/bots/{id}", func(w http.ResponseWriter, req *http.Request) {
		p.Logger.InfoContext(req.Context(), "bot retrieved", "bot_id", chi.URLParam(req, "id"), "outcome", "ok")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"id":"bot_01JXYZ"}`))
	})

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_01JXYZ", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if err := p.ForceFlush(ctx); err != nil {
		t.Fatalf("ForceFlush failed: %v", err)
	}

	// Assert exactly 1 server span with valid trace_id and resource service.version.
	spans := spanExp.GetSpans()
	if len(spans) != 1 {
		t.Fatalf("span count = %d, want 1", len(spans))
	}
	span := spans[0]
	if span.SpanKind != trace.SpanKindServer {
		t.Errorf("span kind = %v, want SpanKindServer", span.SpanKind)
	}
	if !span.SpanContext.TraceID().IsValid() || !span.SpanContext.SpanID().IsValid() {
		t.Fatalf("span has invalid trace/span IDs: trace=%s span=%s", span.SpanContext.TraceID(), span.SpanContext.SpanID())
	}
	if span.Name != "GET /api/v1/bots/{id}" {
		t.Errorf("span name = %q, want %q", span.Name, "GET /api/v1/bots/{id}")
	}
	spanRes := resourceAttrMap(span.Resource)
	if got := spanRes["service.version"]; got != wantVersion {
		t.Errorf("span resource service.version = %q, want %q", got, wantVersion)
	}

	wantTraceID := span.SpanContext.TraceID().String()
	wantSpanID := span.SpanContext.SpanID().String()

	// Assert exactly 1 JSON log line with all required fields and matching trace_id/span_id/version.
	lines := strings.Split(strings.TrimSpace(logBuf.String()), "\n")
	if len(lines) != 1 {
		t.Fatalf("json log line count = %d, want 1; raw:\n%s", len(lines), logBuf.String())
	}
	var entry map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &entry); err != nil {
		t.Fatalf("decode JSON log line: %v; line=%s", err, lines[0])
	}
	requiredFields := []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id"}
	for _, field := range requiredFields {
		v, ok := entry[field]
		if !ok {
			t.Errorf("JSON log missing required field %q", field)
			continue
		}
		if s, isStr := v.(string); !isStr || s == "" {
			t.Errorf("JSON log field %q = %#v, want non-empty string", field, v)
		}
	}
	if got := entry["trace_id"]; got != wantTraceID {
		t.Errorf("JSON log trace_id = %v, want %q", got, wantTraceID)
	}
	if got := entry["span_id"]; got != wantSpanID {
		t.Errorf("JSON log span_id = %v, want %q", got, wantSpanID)
	}
	if got := entry["version"]; got != wantVersion {
		t.Errorf("JSON log version = %v, want %q", got, wantVersion)
	}
	if got := entry["commit"]; got != wantCommit {
		t.Errorf("JSON log commit = %v, want %q", got, wantCommit)
	}
	if got := entry["service"]; got != "hugo-cloud-api" {
		t.Errorf("JSON log service = %v, want hugo-cloud-api", got)
	}
	if tsStr, ok := entry["ts"].(string); ok {
		if _, err := time.Parse(time.RFC3339Nano, tsStr); err != nil {
			t.Errorf("JSON log ts %q invalid RFC3339Nano: %v", tsStr, err)
		}
	}

	// Assert bridged OTel log record carries exact same trace_id, span_id, and resource service.version.
	otelLogs := logExp.Records()
	if len(otelLogs) != 1 {
		t.Fatalf("OTel log count = %d, want 1", len(otelLogs))
	}
	lrec := otelLogs[0]
	if got := lrec.TraceID().String(); got != wantTraceID {
		t.Errorf("OTel log trace_id = %q, want %q", got, wantTraceID)
	}
	if got := lrec.SpanID().String(); got != wantSpanID {
		t.Errorf("OTel log span_id = %q, want %q", got, wantSpanID)
	}
	logRes := resourceAttrMap(lrec.Resource())
	if got := logRes["service.version"]; got != wantVersion {
		t.Errorf("OTel log resource service.version = %q, want %q", got, wantVersion)
	}

	// Verify instrumented HTTP client propagates W3C trace context across HTTP boundary.
	t.Run("instrumented_http_client_propagates_trace_context", func(t *testing.T) {
		spanExp.Reset()
		logBuf.Reset()

		srv := httptest.NewServer(r)
		defer srv.Close()

		client := p.HTTPClient(WithHTTPClientTimeout(5 * time.Second))
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/bots/bot_01JCLIENT", nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("client.Do failed: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d, want 200", resp.StatusCode)
		}
		gotSpans := spanExp.GetSpans()
		if len(gotSpans) != 2 {
			t.Fatalf("client+server span count = %d, want 2", len(gotSpans))
		}
		var clientSpan, serverSpan *tracetest.SpanStub
		for i := range gotSpans {
			switch gotSpans[i].SpanKind {
			case trace.SpanKindClient:
				clientSpan = &gotSpans[i]
			case trace.SpanKindServer:
				serverSpan = &gotSpans[i]
			}
		}
		if clientSpan == nil || serverSpan == nil {
			t.Fatalf("expected both client and server spans, got %+v", gotSpans)
		}
		if clientSpan.SpanContext.TraceID() != serverSpan.SpanContext.TraceID() {
			t.Errorf("trace IDs differ: client=%s server=%s",
				clientSpan.SpanContext.TraceID(), serverSpan.SpanContext.TraceID())
		}
		if serverSpan.Parent.SpanID() != clientSpan.SpanContext.SpanID() {
			t.Errorf("server span parent = %s, want client span %s",
				serverSpan.Parent.SpanID(), clientSpan.SpanContext.SpanID())
		}
	})
}

func TestAC2_UnreachableCollectorStartsAndDropsWithRateLimitedWarning(t *testing.T) {
	saveBuildInfo(t)
	buildinfo.Version = "0.1.0.55.deadbeef1"
	buildinfo.CommitHash = "deadbeef1234567890abcdef1234567890abcdef"

	// Acquire and immediately close an ephemeral TCP port so dials deterministically fail.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen ephemeral: %v", err)
	}
	closedAddr := ln.Addr().String()
	_ = ln.Close()

	var (
		clockMu sync.Mutex
		now     = time.Date(2026, 12, 10, 18, 0, 0, 0, time.UTC)
	)
	fakeClock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advanceClock := func(d time.Duration) {
		clockMu.Lock()
		defer clockMu.Unlock()
		now = now.Add(d)
	}

	var warnBuf lockedBuffer
	ctx := context.Background()

	start := time.Now()
	p, err := Setup(
		ctx,
		"hugo-cloud-api",
		WithEndpoint("http://"+closedAddr),
		WithEnvironment("local"),
		WithExportTimeout(150*time.Millisecond),
		WithDisableRetry(),
		WithWarningInterval(10*time.Second),
		WithWarningWriter(&warnBuf),
		WithLogWriter(io.Discard),
		withClock(fakeClock),
	)
	setupElapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Setup with unreachable collector returned error: %v", err)
	}
	if setupElapsed > 2*time.Second {
		t.Errorf("Setup blocked for %v with unreachable collector, want non-blocking startup", setupElapsed)
	}
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = p.Shutdown(shutCtx)
	})

	r := chi.NewRouter()
	r.Use(p.Middleware())
	r.Get("/api/v1/ping", func(w http.ResponseWriter, req *http.Request) {
		p.Logger.InfoContext(req.Context(), "ping ok")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("pong"))
	})

	// Serve multiple requests and force multiple flushes inside one warning window.
	for range 6 {
		for range 3 {
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("request failed while collector unreachable: status=%d", rec.Code)
			}
		}
		flushCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
		_ = p.ForceFlush(flushCtx)
		cancel()
	}

	droppedBefore := p.DroppedExports()
	if droppedBefore < 3 {
		t.Fatalf("DroppedExports = %d, want >= 3 failed export batches dropped", droppedBefore)
	}
	if got := p.WarningsEmitted(); got != 1 {
		t.Fatalf("WarningsEmitted within rate-limit window = %d, want 1 (dropped=%d)\nwarnings:\n%s",
			got, droppedBefore, warnBuf.String())
	}

	// Verify warning line is structured JSON with required fields.
	warnLines := strings.Split(strings.TrimSpace(warnBuf.String()), "\n")
	if len(warnLines) != 1 {
		t.Fatalf("warning line count = %d, want 1; raw:\n%s", len(warnLines), warnBuf.String())
	}
	var wEntry map[string]any
	if err := json.Unmarshal([]byte(warnLines[0]), &wEntry); err != nil {
		t.Fatalf("decode warning JSON: %v; raw=%s", err, warnLines[0])
	}
	for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id"} {
		if _, ok := wEntry[field]; !ok {
			t.Errorf("warning JSON missing required field %q", field)
		}
	}
	if wEntry["level"] != "WARN" {
		t.Errorf("warning level = %v, want WARN", wEntry["level"])
	}
	if wEntry["version"] != buildinfo.FullVersion() {
		t.Errorf("warning version = %v, want %q", wEntry["version"], buildinfo.FullVersion())
	}

	// Advance clock past the rate-limit interval and trigger another drop.
	advanceClock(15 * time.Second)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("request after interval failed: status=%d", rec.Code)
	}
	flushCtx, cancel := context.WithTimeout(ctx, 1*time.Second)
	_ = p.ForceFlush(flushCtx)
	cancel()

	if got := p.WarningsEmitted(); got != 2 {
		t.Errorf("WarningsEmitted after interval elapsed = %d, want 2\nwarnings:\n%s", got, warnBuf.String())
	}
	warnLines = strings.Split(strings.TrimSpace(warnBuf.String()), "\n")
	if len(warnLines) == 2 {
		var second map[string]any
		if err := json.Unmarshal([]byte(warnLines[1]), &second); err != nil {
			t.Fatalf("decode second warning JSON: %v", err)
		}
		if suppressed, ok := second["dropped_since_last"].(float64); !ok || suppressed <= 0 {
			t.Errorf("second warning dropped_since_last = %v, want > 0", second["dropped_since_last"])
		}
	}

	// Shutdown must return cleanly and quickly even when collector is unreachable.
	shutStart := time.Now()
	shutCtx, shutCancel := context.WithTimeout(ctx, 2*time.Second)
	defer shutCancel()
	if err := p.Shutdown(shutCtx); err != nil {
		t.Errorf("Shutdown returned unexpected error: %v", err)
	}
	if time.Since(shutStart) > 2*time.Second {
		t.Errorf("Shutdown took too long (%v) with unreachable collector", time.Since(shutStart))
	}

	// Also verify schemeless unreachable address (e.g. 127.0.0.1:1) starts immediately
	// and global otel.Handle routes internal SDK errors through the rate-limited warner.
	t.Run("schemeless_unreachable_port_1_and_global_error_handler", func(t *testing.T) {
		var wbuf lockedBuffer
		p2, err := Setup(
			ctx,
			"hugod",
			WithEndpoint("127.0.0.1:1"),
			WithInsecure(true),
			WithExportTimeout(100*time.Millisecond),
			WithMetricInterval(time.Hour),
			WithDisableRetry(),
			WithWarningInterval(time.Hour),
			WithWarningWriter(&wbuf),
			WithLogWriter(io.Discard),
		)
		if err != nil {
			t.Fatalf("Setup(127.0.0.1:1) failed: %v", err)
		}
		globalErrorDispatcher{}.Handle(errors.New("synthetic otel error with Bearer secret_tok_999"))
		globalErrorDispatcher{}.Handle(errors.New("second synthetic error suppressed"))
		if got := p2.WarningsEmitted(); got != 1 {
			t.Errorf("WarningsEmitted after 2 global errors = %d, want 1", got)
		}
		if strings.Contains(wbuf.String(), "secret_tok_999") {
			t.Errorf("warning output leaked Bearer token: %s", wbuf.String())
		}
		sCtx, sCancel := context.WithTimeout(ctx, 2*time.Second)
		defer sCancel()
		_ = p2.Shutdown(sCtx)
	})
}

type mockOTLPCollector struct {
	colmetricspb.UnimplementedMetricsServiceServer
	coltracepb.UnimplementedTraceServiceServer
	collogspb.UnimplementedLogsServiceServer

	mu      sync.Mutex
	metrics []*colmetricspb.ExportMetricsServiceRequest
	traces  []*coltracepb.ExportTraceServiceRequest
	logs    []*collogspb.ExportLogsServiceRequest
}

func (c *mockOTLPCollector) Export(ctx context.Context, req *colmetricspb.ExportMetricsServiceRequest) (*colmetricspb.ExportMetricsServiceResponse, error) {
	c.mu.Lock()
	c.metrics = append(c.metrics, req)
	c.mu.Unlock()
	return &colmetricspb.ExportMetricsServiceResponse{}, nil
}

type mockTraceServer struct {
	coltracepb.UnimplementedTraceServiceServer
	parent *mockOTLPCollector
}

func (s *mockTraceServer) Export(_ context.Context, req *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	s.parent.mu.Lock()
	s.parent.traces = append(s.parent.traces, req)
	s.parent.mu.Unlock()
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

type mockLogsServer struct {
	collogspb.UnimplementedLogsServiceServer
	parent *mockOTLPCollector
}

func (s *mockLogsServer) Export(_ context.Context, req *collogspb.ExportLogsServiceRequest) (*collogspb.ExportLogsServiceResponse, error) {
	s.parent.mu.Lock()
	s.parent.logs = append(s.parent.logs, req)
	s.parent.mu.Unlock()
	return &collogspb.ExportLogsServiceResponse{}, nil
}

func TestAC3_HTTPServerDurationMatchesMakeVersionAndOTLPExport(t *testing.T) {
	root := repoRoot(t)
	env := cleanSubprocessEnv()

	makeCmd := exec.Command("make", "--no-print-directory", "version")
	makeCmd.Dir = root
	makeCmd.Env = env
	makeOut, err := makeCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make version failed: %v\n%s", err, makeOut)
	}
	wantVersion := strings.TrimSpace(string(makeOut))
	if wantVersion == "" || wantVersion == "0.0.0.0.dev" || len(strings.Split(wantVersion, ".")) != 5 {
		t.Fatalf("unexpected 5-part make version: %q", wantVersion)
	}

	t.Run("in_memory_histogram_low_cardinality_route", func(t *testing.T) {
		saveBuildInfo(t)
		buildinfo.Version = wantVersion

		spanExp := tracetest.NewInMemoryExporter()
		reader := sdkmetric.NewManualReader()
		logExp := &inMemoryLogExporter{}

		ctx := context.Background()
		p, err := Setup(
			ctx,
			"hugo-cloud-api",
			WithEnvironment("local"),
			WithInstanceID("local-1"),
			WithSpanExporter(spanExp),
			WithMetricReader(reader),
			WithLogExporter(logExp),
			WithLogWriter(io.Discard),
		)
		if err != nil {
			t.Fatalf("Setup failed: %v", err)
		}
		t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

		r := chi.NewRouter()
		r.Use(Middleware("hugo-cloud-api"))
		r.Route("/api/v1", func(r chi.Router) {
			r.Get("/bots/{id}", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusOK)
			})
			r.Post("/bots/{id}/runs", func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusCreated)
			})
		})

		// Serve multiple distinct raw IDs under the same Chi route template plus an unmatched 404.
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_01JRAWID_A", nil))
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_01JRAWID_B", nil))
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/v1/bots/bot_01JRAWID_C/runs", nil))
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/does/not/exist/user_9999", nil))

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("Collect failed: %v", err)
		}

		resAttrs := resourceAttrMap(rm.Resource)
		if got := resAttrs["service.version"]; got != wantVersion {
			t.Errorf("ResourceMetrics service.version = %q, want %q", got, wantVersion)
		}

		var foundDuration *metricdata.Metrics
		for i := range rm.ScopeMetrics {
			for j := range rm.ScopeMetrics[i].Metrics {
				m := &rm.ScopeMetrics[i].Metrics[j]
				if _, known := LookupInstrument(m.Name); !known {
					t.Errorf("unexpected uncatalogued metric emitted: %q", m.Name)
				}
				if m.Name == MetricHTTPServerDuration {
					foundDuration = m
				}
			}
		}
		if foundDuration == nil {
			t.Fatalf("metric %q not found in collected ResourceMetrics", MetricHTTPServerDuration)
		}
		if foundDuration.Unit != "ms" {
			t.Errorf("metric unit = %q, want %q", foundDuration.Unit, "ms")
		}
		hist, ok := foundDuration.Data.(metricdata.Histogram[float64])
		if !ok {
			t.Fatalf("metric data type = %T, want metricdata.Histogram[float64]", foundDuration.Data)
		}
		if len(hist.DataPoints) != 3 {
			t.Fatalf("histogram datapoint series = %d, want 3 (GET /api/v1/bots/{id}, POST /api/v1/bots/{id}/runs, unmatched)", len(hist.DataPoints))
		}

		seenRoutes := make(map[string]uint64)
		for _, dp := range hist.DataPoints {
			attrs := attrSetMap(dp.Attributes)
			route := attrs["route"].AsString()
			method := attrs["http.request.method"].AsString()
			status := attrs["http.response.status_code"].AsInt64()
			statusCls := attrs["status_class"].AsString()

			if strings.Contains(route, "bot_01JRAWID") || strings.Contains(route, "user_9999") {
				t.Errorf("raw path ID leaked into route metric attribute: %q", route)
			}
			for k := range attrs {
				if IsForbiddenMetricAttrKey(k) {
					t.Errorf("forbidden ID key %q found on metric datapoint", k)
				}
			}
			if attrs["method"].AsString() != method {
				t.Errorf("method=%q != http.request.method=%q", attrs["method"].AsString(), method)
			}
			key := fmt.Sprintf("%s %s %d %s", method, route, status, statusCls)
			seenRoutes[key] = dp.Count
		}

		if seenRoutes["GET /api/v1/bots/{id} 200 2xx"] != 2 {
			t.Errorf("GET /api/v1/bots/{id} count = %d, want 2 (all datapoints: %v)",
				seenRoutes["GET /api/v1/bots/{id} 200 2xx"], seenRoutes)
		}
		if seenRoutes["POST /api/v1/bots/{id}/runs 201 2xx"] != 1 {
			t.Errorf("POST /api/v1/bots/{id}/runs count = %d, want 1 (all datapoints: %v)",
				seenRoutes["POST /api/v1/bots/{id}/runs 201 2xx"], seenRoutes)
		}
		if seenRoutes["GET unmatched 404 4xx"] != 1 {
			t.Errorf("GET unmatched 404 count = %d, want 1 (all datapoints: %v)",
				seenRoutes["GET unmatched 404 4xx"], seenRoutes)
		}
	})

	t.Run("stamped_binary_otlp_grpc_export_matches_make_version", func(t *testing.T) {
		ldCmd := exec.Command(filepath.Join(root, "scripts", "buildinfo.sh"), "--ldflags")
		ldCmd.Dir = root
		ldCmd.Env = env
		ldOut, err := ldCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("scripts/buildinfo.sh --ldflags failed: %v\n%s", err, ldOut)
		}
		ldflags := strings.TrimSpace(string(ldOut))

		goBin := os.Getenv("GO")
		if goBin == "" {
			goBin = "go"
		}
		binPath := filepath.Join(t.TempDir(), "telemetry-stamped.test")
		buildCmd := exec.Command(goBin, "test", "-c", "-trimpath", "-ldflags", ldflags, "-o", binPath, "./internal/telemetry")
		buildCmd.Dir = root
		buildCmd.Env = env
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("build stamped test binary failed: %v\n%s", err, out)
		}

		// Start a real local OTLP gRPC collector server to verify wire-level OTLP export.
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen mock collector: %v", err)
		}
		collector := &mockOTLPCollector{}
		grpcSrv := grpc.NewServer()
		colmetricspb.RegisterMetricsServiceServer(grpcSrv, collector)
		coltracepb.RegisterTraceServiceServer(grpcSrv, &mockTraceServer{parent: collector})
		collogspb.RegisterLogsServiceServer(grpcSrv, &mockLogsServer{parent: collector})
		go func() { _ = grpcSrv.Serve(ln) }()
		t.Cleanup(func() { grpcSrv.Stop() })

		runCmd := exec.Command(binPath)
		runCmd.Dir = root
		runCmd.Env = append(
			append([]string(nil), env...),
			helperEnvKey+"=1",
			helperEndpointKey+"=http://"+ln.Addr().String(),
		)
		if out, err := runCmd.CombinedOutput(); err != nil {
			t.Fatalf("stamped helper run failed: %v\n%s", err, out)
		}

		collector.mu.Lock()
		metricReqs := append([]*colmetricspb.ExportMetricsServiceRequest(nil), collector.metrics...)
		traceReqs := append([]*coltracepb.ExportTraceServiceRequest(nil), collector.traces...)
		logReqs := append([]*collogspb.ExportLogsServiceRequest(nil), collector.logs...)
		collector.mu.Unlock()

		if len(metricReqs) == 0 {
			t.Fatalf("mock OTLP collector received 0 metric export requests")
		}
		if len(traceReqs) == 0 {
			t.Fatalf("mock OTLP collector received 0 trace export requests")
		}
		if len(logReqs) == 0 {
			t.Fatalf("mock OTLP collector received 0 log export requests")
		}

		// Inspect OTLP metrics serialized via protojson (collector file-exporter JSONL format).
		var foundMetric, foundMetricVersion bool
		for _, req := range metricReqs {
			rawJSON, err := protojson.Marshal(req)
			if err != nil {
				t.Fatalf("protojson.Marshal metrics: %v", err)
			}
			var doc map[string]any
			if err := json.Unmarshal(rawJSON, &doc); err != nil {
				t.Fatalf("unmarshal metrics OTLP JSON: %v", err)
			}
			for _, rm := range req.GetResourceMetrics() {
				attrs := otlpAttrsToMap(rm.GetResource().GetAttributes())
				if attrs["service.version"] == wantVersion &&
					attrs["service.name"] == "hugo-cloud-api" &&
					attrs["service.instance.id"] == "stamped-helper-1" &&
					attrs["deployment.environment"] == "local" {
					foundMetricVersion = true
				}
				for _, sm := range rm.GetScopeMetrics() {
					for _, m := range sm.GetMetrics() {
						if m.GetName() == MetricHTTPServerDuration && m.GetUnit() == "ms" && m.GetHistogram() != nil {
							for _, dp := range m.GetHistogram().GetDataPoints() {
								dpAttrs := otlpAttrsToMap(dp.GetAttributes())
								if dpAttrs["route"] == "/api/v1/bots/{id}" &&
									dpAttrs["http.request.method"] == "GET" &&
									dpAttrs["status_class"] == "2xx" {
									foundMetric = true
								}
							}
						}
					}
				}
			}
		}
		if !foundMetricVersion {
			t.Errorf("OTLP metric export missing resource with service.version == %q", wantVersion)
		}
		if !foundMetric {
			t.Errorf("OTLP metric export missing %q (unit=ms) histogram datapoint with route=/api/v1/bots/{id}", MetricHTTPServerDuration)
		}

		// Verify OTLP trace and OTLP log share trace_id and service.version == make version.
		var spanTraceID string
		for _, req := range traceReqs {
			for _, rs := range req.GetResourceSpans() {
				attrs := otlpAttrsToMap(rs.GetResource().GetAttributes())
				if attrs["service.version"] != wantVersion {
					t.Errorf("OTLP trace resource service.version = %q, want %q", attrs["service.version"], wantVersion)
				}
				for _, ss := range rs.GetScopeSpans() {
					for _, sp := range ss.GetSpans() {
						spanTraceID = hex.EncodeToString(sp.GetTraceId())
					}
				}
			}
		}
		if spanTraceID == "" {
			t.Fatalf("no trace span received over OTLP gRPC")
		}

		var matchedLogTrace bool
		for _, req := range logReqs {
			for _, rl := range req.GetResourceLogs() {
				attrs := otlpAttrsToMap(rl.GetResource().GetAttributes())
				if attrs["service.version"] != wantVersion {
					t.Errorf("OTLP log resource service.version = %q, want %q", attrs["service.version"], wantVersion)
				}
				for _, sl := range rl.GetScopeLogs() {
					for _, lr := range sl.GetLogRecords() {
						if hex.EncodeToString(lr.GetTraceId()) == spanTraceID {
							matchedLogTrace = true
						}
					}
				}
			}
		}
		if !matchedLogTrace {
			t.Errorf("OTLP log record did not share trace_id %q with server span", spanTraceID)
		}
	})
}

func otlpAttrsToMap[T interface {
	GetKey() string
	GetValue() V
}, V interface {
	GetStringValue() string
}](kvs []T) map[string]string {
	m := make(map[string]string, len(kvs))
	for _, kv := range kvs {
		m[kv.GetKey()] = kv.GetValue().GetStringValue()
	}
	return m
}

type secretValuer struct {
	secret string
	email  string
}

func (s secretValuer) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("api_key", s.secret),
		slog.String("email", s.email),
		slog.String("safe", "kept"),
	)
}

type secretStringer string

func (s secretStringer) String() string { return string(s) }

type panicOnNilError struct {
	msg string
}

func (e *panicOnNilError) Error() string { return e.msg }

type panicOnNilStringer struct {
	text string
}

func (s *panicOnNilStringer) String() string { return s.text }

type panicOnNilValuer struct {
	code string
}

func (v *panicOnNilValuer) LogValue() slog.Value {
	return slog.GroupValue(slog.String("code", v.code))
}

type authEventStruct struct {
	Outcome string `json:"outcome"`
	Email   string `json:"email"`
	Tenant  string `json:"tenant"`
}

type statusEventStruct struct {
	Status int    `json:"status"`
	Email  string `json:"email"`
}

type customNamedBytes []byte

type loginPayload struct {
	Password string `json:"password"`
	Email    string `json:"email"`
	Tenant   string `json:"tenant"`
}

func TestAC4_CatalogInstrumentsNoIDsRedactionAndNoForbiddenImports(t *testing.T) {
	t.Run("catalog_matches_observability_spec_and_all_construct", func(t *testing.T) {
		specPath := filepath.Join(repoRoot(t), "docs", "spec", "OBSERVABILITY.md")
		f, err := os.Open(specPath)
		if err != nil {
			t.Fatalf("open OBSERVABILITY.md: %v", err)
		}
		defer f.Close()

		type row struct {
			name string
			kind InstrumentKind
			unit string
		}
		var specRows []row
		inTable := false
		scanner := bufio.NewScanner(f)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if strings.HasPrefix(line, "## Instrument catalog") {
				inTable = true
				continue
			}
			if inTable && strings.HasPrefix(line, "## ") {
				break
			}
			if !inTable || !strings.HasPrefix(line, "| `hugo.") {
				continue
			}
			parts := strings.Split(line, "|")
			if len(parts) < 5 {
				continue
			}
			name := strings.Trim(strings.TrimSpace(parts[1]), "`")
			kind := InstrumentKind(strings.TrimSpace(parts[2]))
			unit := strings.TrimSpace(parts[3])
			specRows = append(specRows, row{name: name, kind: kind, unit: unit})
		}
		if err := scanner.Err(); err != nil {
			t.Fatalf("scan OBSERVABILITY.md: %v", err)
		}

		catalog := Catalog()
		if len(catalog) != len(specRows) {
			t.Fatalf("Catalog() length = %d, OBSERVABILITY.md rows = %d", len(catalog), len(specRows))
		}
		for i, want := range specRows {
			got := catalog[i]
			if got.Name != want.name || got.Kind != want.kind || got.Unit != want.unit {
				t.Errorf("catalog[%d] = {%q, %q, %q}, OBSERVABILITY.md = {%q, %q, %q}",
					i, got.Name, got.Kind, got.Unit, want.name, want.kind, want.unit)
			}
		}

		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

		inst, err := NewInstruments(mp.Meter(InstrumentationName))
		if err != nil {
			t.Fatalf("NewInstruments failed: %v", err)
		}

		ctx := context.Background()
		inst.HTTPServerDuration.Record(ctx, 12.5, attribute.String("route", "/healthz"), attribute.String("method", "GET"), attribute.String("status_class", "2xx"))
		inst.FleetVersionMatch.Record(ctx, 1, attribute.String("service", "hugo-cloud-api"), attribute.Bool("upgrade_window", false))
		inst.AuthzDecisions.Add(ctx, 1, attribute.String("outcome", "allow"), attribute.String("obj", "bot"), attribute.String("act", "read"))
		inst.AuthLogins.Add(ctx, 1, attribute.String("outcome", "ok"), attribute.String("idp", "google"))
		inst.Runs.Add(ctx, 1, attribute.String("status", "ok"), attribute.String("origin", "chat"))
		inst.RunDuration.Record(ctx, 1.2, attribute.String("origin", "chat"))
		inst.ToolCalls.Add(ctx, 1, attribute.String("tool_class", "mcp"), attribute.String("outcome", "ok"))
		inst.PolicyDecisions.Add(ctx, 1, attribute.String("outcome", "allow"), attribute.String("kind", "http"), attribute.String("step", "pre"))
		inst.Approvals.Add(ctx, 1, attribute.String("kind", "tool"), attribute.String("answer", "allow"))
		inst.ApprovalWait.Record(ctx, 3.5, attribute.String("kind", "tool"))
		inst.TunnelSessions.Record(ctx, 4, attribute.String("replica", "hub-0"))
		inst.TunnelReconnects.Add(ctx, 1, attribute.String("reason", "network"))
		inst.TunnelForwardLatency.Record(ctx, 18.2, attribute.String("op_class", "rpc"))
		inst.SyncEvents.Add(ctx, 2, attribute.String("type_class", "run"))
		inst.SyncLagSeconds.Record(ctx, 0.25)
		inst.EventsConnections.Record(ctx, 7, attribute.String("replica", "api-0"))
		inst.ComputerState.Record(ctx, 2, attribute.String("provider", "docker"), attribute.String("state", "running"))
		inst.ComputerWakeDuration.Record(ctx, 2.4, attribute.String("provider", "docker"))
		inst.BrowserFrames.Add(ctx, 10)
		inst.BrowserRouteDecisions.Add(ctx, 1, attribute.String("tier", "tier1_stateless"), attribute.String("backend_kind", "playwright-mcp"), attribute.String("outcome", "ok"))
		inst.MCPServerHealth.Record(ctx, 1, attribute.String("placement", "cloud"), attribute.String("state", "healthy"))
		inst.RoutineFires.Add(ctx, 1, attribute.String("result", "ok"), attribute.String("trigger_kind", "cron"))
		inst.RoutineFireLateness.Record(ctx, 0.4, attribute.String("trigger_kind", "cron"))
		inst.LeaseTakeovers.Add(ctx, 1, attribute.String("reason", "expired"))
		inst.InferenceTokens.Add(ctx, 512, attribute.String("model", "gemini"), attribute.String("direction", "in"))
		inst.InferenceCostMicros.Add(ctx, 250, attribute.String("model", "gemini"))
		inst.UsageEvents.Add(ctx, 1, attribute.String("kind", "llm"), attribute.String("call_kind", "turn"), attribute.String("hosted_by", "hugo_cloud"), attribute.String("provider", "openai"), attribute.String("outcome", "ok"))
		inst.UsageBilledCostMicros.Add(ctx, 1200, attribute.String("kind", "llm"), attribute.String("call_kind", "turn"), attribute.String("provider", "openai"), attribute.String("hosted_by", "hugo_cloud"))
		inst.UsageEstimatedCostMicros.Add(ctx, 800, attribute.String("kind", "llm"), attribute.String("call_kind", "turn"), attribute.String("provider", "anthropic"), attribute.String("hosted_by", "byok"))
		inst.UsageTokens.Add(ctx, 400, attribute.String("model", "gpt-5"), attribute.String("provider", "openai"), attribute.String("call_kind", "turn"), attribute.String("hosted_by", "hugo_cloud"), attribute.String("token_kind", "uncached_input"))
		inst.UsageLatency.Record(ctx, 215.5, attribute.String("kind", "llm"), attribute.String("call_kind", "turn"), attribute.String("provider", "openai"), attribute.String("hosted_by", "hugo_cloud"), attribute.String("outcome", "ok"))
		inst.UsageRuntimeSeconds.Add(ctx, 60, attribute.String("kind", "computer"), attribute.String("provider", "fly"), attribute.String("hosted_by", "hugo_cloud"))
		inst.UsageStorageBytes.Add(ctx, 4096, attribute.String("op", "upload"), attribute.String("provider", "gcs"), attribute.String("hosted_by", "hugo_cloud"))
		inst.BillingBudgetEvents.Add(ctx, 1, attribute.String("event", "threshold"), attribute.Bool("hard_stop", false))
		inst.BillingReconDriftBPS.Record(ctx, 12, attribute.String("kind", "llm"))
		inst.InferenceStageOps.Add(ctx, 1, attribute.String("op", "put"))
		inst.InferenceSelections.Add(ctx, 1, attribute.String("mode", "profile"), attribute.String("provider_scope", "cloud"), attribute.String("decision_source", "router_fast"), attribute.String("outcome", "ok"))
		inst.InferenceSelectorDuration.Record(ctx, 42.5, attribute.String("mode", "profile"), attribute.String("decision_source", "router_fast"))
		inst.PipelineStageDuration.Record(ctx, 8.5, attribute.String("stage", "hydrate"), attribute.String("outcome", "ok"))
		inst.PipelineSideCalls.Add(ctx, 1, attribute.String("caller", "autoreview"), attribute.String("outcome", "ok"))
		inst.PromptPackBytes.Record(ctx, 2048, attribute.String("placement", "system_stable"))
		inst.PromptOverridesActive.Record(ctx, 4, attribute.String("scope_kind", "bot"))
		inst.RunSentinels.Add(ctx, 1, attribute.String("sentinel", "silent"), attribute.String("origin", "routine"))
		inst.AttachmentsBytes.Add(ctx, 1024, attribute.String("direction", "input"), attribute.String("source", "user"))
		inst.TransferEvents.Add(ctx, 1, attribute.String("mode", "checkpoint"), attribute.String("status", "resumed"))
		inst.TransferDuration.Record(ctx, 3.2, attribute.String("mode", "checkpoint"))
		inst.KVOps.Add(ctx, 1, attribute.String("op", "set"), attribute.String("outcome", "ok"))
		inst.CalendarWakes.Add(ctx, 1, attribute.String("kind", "reminder"), attribute.Bool("late", false))
		inst.PeerDeliveries.Add(ctx, 1, attribute.String("channel", "direct_message"), attribute.String("outcome", "delivered"))
		inst.PeerRequestsDecided.Add(ctx, 1, attribute.String("decision", "always_allow"))
		inst.PeerGuardTripped.Add(ctx, 1, attribute.String("guard", "hop"))
		inst.BoardPosts.Add(ctx, 1, attribute.String("tier", "org_all"), attribute.String("kind", "discussion"), attribute.String("delivery", "delivered"))
		inst.HTTPServerRequests.Add(ctx, 1, attribute.String("api_category", APICategoryHealthPublic), attribute.String("http_method", "GET"), attribute.String("route_pattern", "/healthz"), attribute.Int("status_code", 200), attribute.String("status_class", "2xx"))
		inst.HTTPServerInFlight.Add(ctx, 1, attribute.String("api_category", APICategoryHealthPublic), attribute.String("http_method", "GET"))
		inst.HTTPServerInFlight.Add(ctx, -1, attribute.String("api_category", APICategoryHealthPublic), attribute.String("http_method", "GET"))
		inst.HTTPServerSLABreaches.Add(ctx, 1, attribute.String("api_category", APICategoryBots), attribute.String("http_method", "GET"), attribute.String("route_pattern", "/api/v1/bots"), attribute.String("sla_bucket", SLABucketLatencySLO), attribute.String("status_class", "2xx"))
		inst.ModelSelections.Add(ctx, 1, attribute.String("selection_mode", "profile"), attribute.String("inference_tier", "cloud_bifrost"), attribute.String("provider", "google"), attribute.String("model", "gemini-3-flash-preview"), attribute.String("outcome", "ok"))
		inst.ModelRoutingDuration.Record(ctx, 18.5, attribute.String("selection_mode", "profile"), attribute.String("inference_tier", "cloud_bifrost"), attribute.String("outcome", "ok"))
		inst.ModelFallbacks.Add(ctx, 1, attribute.String("provider", "openai"), attribute.String("model", "gpt-5"), attribute.String("inference_tier", "cloud_bifrost"), attribute.String("reason", "rate_limit"))
		inst.LLMTokens.Add(ctx, 250, attribute.String("token_kind", "input"), attribute.String("provider", "google"), attribute.String("model", "gemini-3-flash-preview"), attribute.String("inference_tier", "cloud_bifrost"))
		inst.LLMInferenceDuration.Record(ctx, 840.2, attribute.String("provider", "google"), attribute.String("model", "gemini-3-flash-preview"), attribute.String("inference_tier", "cloud_bifrost"), attribute.Bool("streaming", true), attribute.String("outcome", "ok"))
		inst.LLMTTFT.Record(ctx, 180.5, attribute.String("provider", "google"), attribute.String("model", "gemini-3-flash-preview"), attribute.String("inference_tier", "cloud_bifrost"), attribute.Bool("streaming", true))
		inst.RuntimeRunDuration.Record(ctx, 4.2, attribute.String("runtime_target", "cloud"), attribute.String("trigger_kind", "interactive"), attribute.String("outcome", "done"))
		inst.RuntimeComputeSeconds.Add(ctx, 4.2, attribute.String("runtime_target", "cloud"), attribute.String("trigger_kind", "interactive"), attribute.String("outcome", "done"))
		inst.ToolDuration.Record(ctx, 32.0, attribute.String("tool_kind", "mcp"), attribute.String("outcome", "ok"))
		inst.SessionsActive.Add(ctx, 1, attribute.String("endpoint_kind", "hugod"))
		inst.SessionsActive.Add(ctx, -1, attribute.String("endpoint_kind", "hugod"))
		inst.SessionsDuration.Record(ctx, 120.5, attribute.String("endpoint_kind", "hugod"), attribute.String("outcome", "normal"))
		inst.QuotaChecks.Add(ctx, 1, attribute.String("limit_kind", "plan_quota"), attribute.String("action", "allow"))
		inst.AuthDecisions.Add(ctx, 1, attribute.String("flow", "casbin_authz"), attribute.String("outcome", "allow"))
		inst.WorkerJobs.Add(ctx, 1, attribute.String("worker_kind", "cloud_scheduler"), attribute.String("outcome", "ok"))
		inst.WorkerJobDuration.Record(ctx, 15.0, attribute.String("worker_kind", "cloud_scheduler"), attribute.String("outcome", "ok"))
		inst.RuntimeErrors.Add(ctx, 1, attribute.String("component", "upstream"), attribute.String("error_kind", "timeout"))
		inst.PipelineStageHits.Add(ctx, 1, attribute.String("stage", "plan"), attribute.String("outcome", "ok"), attribute.Bool("is_followup", false))
		inst.PipelineSteps.Record(ctx, 3, attribute.String("mode", "multi_step"), attribute.String("concluded_by", "threshold_met"))
		inst.PipelinePercentComplete.Record(ctx, 100, attribute.String("phase", "final"))
		inst.PipelineConfidencePct.Record(ctx, 94, attribute.String("phase", "final"))

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("Collect failed: %v", err)
		}

		collected := make(map[string]metricdata.Metrics)
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				collected[m.Name] = m
			}
		}
		if len(collected) != len(specRows) {
			t.Fatalf("collected %d metrics, want %d", len(collected), len(specRows))
		}
		for _, want := range specRows {
			m, ok := collected[want.name]
			if !ok {
				t.Errorf("missing collected metric %q", want.name)
				continue
			}
			if m.Unit != want.unit {
				t.Errorf("metric %q unit = %q, want %q", want.name, m.Unit, want.unit)
			}
			switch want.kind {
			case KindCounter:
				isI64, isF64 := false, false
				if s, ok := m.Data.(metricdata.Sum[int64]); ok && s.IsMonotonic {
					isI64 = true
				}
				if s, ok := m.Data.(metricdata.Sum[float64]); ok && s.IsMonotonic {
					isF64 = true
				}
				if !isI64 && !isF64 {
					t.Errorf("counter %q exported as %T, want monotonic Sum[int64|float64]", want.name, m.Data)
				}
			case KindUpDownCounter:
				s, ok := m.Data.(metricdata.Sum[int64])
				if !ok || s.IsMonotonic {
					t.Errorf("updowncounter %q exported as %T (monotonic=%v), want non-monotonic Sum[int64]", want.name, m.Data, s.IsMonotonic)
				}
			case KindHistogram:
				if _, ok := m.Data.(metricdata.Histogram[float64]); !ok {
					t.Errorf("histogram %q exported as %T, want Histogram[float64]", want.name, m.Data)
				}
			case KindGauge:
				_, isI64 := m.Data.(metricdata.Gauge[int64])
				_, isF64 := m.Data.(metricdata.Gauge[float64])
				if !isI64 && !isF64 {
					t.Errorf("gauge %q exported as %T, want Gauge", want.name, m.Data)
				}
			}
		}
	})

	t.Run("no_ids_in_metric_attributes", func(t *testing.T) {
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

		inst, err := NewInstruments(mp.Meter(InstrumentationName))
		if err != nil {
			t.Fatalf("NewInstruments failed: %v", err)
		}

		ctx := context.Background()
		forbidden := []attribute.KeyValue{
			attribute.String("account_id", "acct_123"),
			attribute.String("user_id", "usr_123"),
			attribute.String("bot_id", "bot_123"),
			attribute.String("run_id", "run_123"),
			attribute.String("conversation_id", "conv_123"),
			attribute.String("device_id", "dev_123"),
			attribute.String("account.id", "acct_dot"),
			attribute.String("custom_id", "custom_999"),
			attribute.String("id", "raw_id"),
		}

		inst.AuthLogins.Add(ctx, 1, append(forbidden, attribute.String("outcome", "ok"), attribute.String("idp", "okta"))...)
		inst.HTTPServerDuration.Record(ctx, 9.5, append(forbidden, attribute.String("route", "/api/v1/bots"), attribute.String("method", "GET"), attribute.String("status_class", "2xx"))...)
		inst.TunnelSessions.Record(ctx, 3, append(forbidden, attribute.String("replica", "hub-1"))...)
		inst.SyncLagSeconds.Record(ctx, 1.5, forbidden...)

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("Collect failed: %v", err)
		}

		checkAttrs := func(metricName string, set attribute.Set) {
			attrs := attrSetMap(set)
			for k := range attrs {
				if IsForbiddenMetricAttrKey(k) {
					t.Errorf("metric %q leaked forbidden ID attribute %q", metricName, k)
				}
			}
			if metricName == MetricAuthLogins {
				if attrs["idp"].AsString() != "okta" || attrs["outcome"].AsString() != "ok" {
					t.Errorf("metric %q dropped valid attributes: %v", metricName, attrs)
				}
			}
		}

		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				switch d := m.Data.(type) {
				case metricdata.Sum[int64]:
					for _, dp := range d.DataPoints {
						checkAttrs(m.Name, dp.Attributes)
					}
				case metricdata.Histogram[float64]:
					for _, dp := range d.DataPoints {
						checkAttrs(m.Name, dp.Attributes)
					}
				case metricdata.Gauge[int64]:
					for _, dp := range d.DataPoints {
						checkAttrs(m.Name, dp.Attributes)
					}
				case metricdata.Gauge[float64]:
					for _, dp := range d.DataPoints {
						checkAttrs(m.Name, dp.Attributes)
					}
				}
			}
		}
	})

	t.Run("never_log_redaction_recursive_and_auth_refusal", func(t *testing.T) {
		saveBuildInfo(t)
		buildinfo.Version = "0.1.0.77.cafe12345"
		buildinfo.CommitHash = "cafe1234567890abcdef1234567890abcdef1234"

		logExp := &inMemoryLogExporter{}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logExp)))
		t.Cleanup(func() { _ = lp.Shutdown(context.Background()) })

		var buf lockedBuffer
		logger := NewLogger(
			"hugo-cloud-api",
			WithLogOutput(&buf),
			WithLogMinLevel(slog.LevelDebug),
			WithOTelLoggerProvider(lp),
		)

		jwt := "eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ1c3JfMSJ9.c2lnbmF0dXJlMTIz"
		bearerVal := "Bearer super_secret_bearer_token_999"
		skVal := "sk-proj-LiveSecretKey987654321"
		hugoTok := "hugo_live_998877665544"
		pwVal := "Hunter2!SuperSecret"
		dbURL := "postgres://hugo:DbPass999!@postgres:5432/hugo"
		pemKey := "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQE\n-----END PRIVATE KEY-----"
		msgContent := "TOP SECRET CHAT CONTENT DO NOT LOG"
		authEmail := "owner@acme.test"
		refusalEmail2 := "intruder@globex.test"

		ctx := context.Background()

		// 1. Tokens, secrets, passwords, message content across flat attrs, groups, maps, slices, errors, and structs.
		logger.InfoContext(
			ctx,
			fmt.Sprintf("call used %s and %s and %s and %s and password=%s", bearerVal, skVal, hugoTok, jwt, pwVal),
			"authorization", bearerVal,
			"access_token", "tok_plain_access_value",
			"refresh_token", "tok_plain_refresh_value",
			"client_secret", "client_secret_value_abc",
			"password", pwVal,
			"api_key", "raw_api_key_value",
			"message_content", msgContent,
			"prompt", "secret llm prompt text",
			"tool_arguments", `{"file":"/etc/passwd"}`,
			"dsn", dbURL,
			"pem", pemKey,
			"err", errors.New("upstream failed with "+bearerVal+" and "+skVal),
			"stringer", secretStringer("wrapped "+hugoTok),
			"nested_group", slog.GroupValue(
				slog.String("password", pwVal),
				slog.String("secret", "group_secret_xyz"),
				slog.String("content", "group chat body"),
				slog.String("safe", "group_safe_val"),
			),
			"nested_map", map[string]any{
				"token": "map_token_val",
				"deep": map[string]any{
					"api_key": "deep_api_key_val",
					"items":   []any{"ok", bearerVal, jwt},
				},
			},
			"nested_slice", []string{"benign", "Bearer slice_tok_888", skVal},
			"version", "spoofed-version",
		)

		// 2. Auth refusal via message + attributes + LogValuer + struct + WithGroup.
		logger.WarnContext(
			ctx,
			"auth refused for "+authEmail+" with "+bearerVal,
			"email", authEmail,
			"user_email", refusalEmail2,
			"outcome", "deny",
			"status", 401,
			"valuer", secretValuer{secret: "valuer_secret_val", email: "valuer@acme.test"},
			"payload", loginPayload{Password: "struct_pass_val", Email: "struct@acme.test", Tenant: "acme"},
			"meta", map[string]any{
				"contact": map[string]any{"email": "nested_map@acme.test", "note": "denied " + refusalEmail2},
			},
		)

		// 3. Auth refusal triggered by WithGroup("auth") + refusal message; root fields must stay top-level.
		logger.WithGroup("auth").With("provider", "google").WarnContext(
			ctx,
			"login denied",
			"email", "grouped@acme.test",
		)

		rawOut := buf.String()
		mustNotContain := []string{
			"super_secret_bearer_token_999",
			skVal,
			hugoTok,
			jwt,
			pwVal,
			"DbPass999!",
			"MIIEvQIBADANBgkqhkiG9w0BAQE",
			"tok_plain_access_value",
			"tok_plain_refresh_value",
			"client_secret_value_abc",
			"raw_api_key_value",
			msgContent,
			"secret llm prompt text",
			"/etc/passwd",
			"group_secret_xyz",
			"group chat body",
			"map_token_val",
			"deep_api_key_val",
			"slice_tok_888",
			authEmail,
			refusalEmail2,
			"valuer_secret_val",
			"valuer@acme.test",
			"struct_pass_val",
			"struct@acme.test",
			"nested_map@acme.test",
			"grouped@acme.test",
			"spoofed-version",
		}
		for _, secret := range mustNotContain {
			if strings.Contains(rawOut, secret) {
				t.Errorf("JSON log output leaked sensitive value %q!\noutput:\n%s", secret, rawOut)
			}
		}

		// Verify OTel bridged log records also never contain any leaked secret.
		var otelDump strings.Builder
		for _, r := range logExp.Records() {
			otelDump.WriteString(r.Body().Emit())
			otelDump.WriteByte('\n')
			r.WalkAttributes(func(kv attribute.KeyValue) bool {
				otelDump.WriteString(string(kv.Key))
				otelDump.WriteByte('=')
				otelDump.WriteString(kv.Value.Emit())
				otelDump.WriteByte('\n')
				return true
			})
		}
		otelStr := otelDump.String()
		for _, secret := range mustNotContain {
			if strings.Contains(otelStr, secret) {
				t.Errorf("OTel bridged log leaked sensitive value %q!\ndump:\n%s", secret, otelStr)
			}
		}

		// Verify WithGroup kept required fields at root and preserved grouped attrs.
		lines := strings.Split(strings.TrimSpace(rawOut), "\n")
		if len(lines) != 3 {
			t.Fatalf("expected 3 log lines, got %d", len(lines))
		}
		var groupedLine map[string]any
		if err := json.Unmarshal([]byte(lines[2]), &groupedLine); err != nil {
			t.Fatalf("decode grouped log line: %v", err)
		}
		for _, reqKey := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id"} {
			if _, ok := groupedLine[reqKey]; !ok {
				t.Errorf("WithGroup line missing root field %q: %v", reqKey, groupedLine)
			}
		}
		if groupedLine["version"] != buildinfo.FullVersion() {
			t.Errorf("root version = %v, want %q", groupedLine["version"], buildinfo.FullVersion())
		}
		authGroup, ok := groupedLine["auth"].(map[string]any)
		if !ok {
			t.Fatalf("expected nested auth group in line 3, got %v", groupedLine)
		}
		if authGroup["provider"] != "google" || authGroup["email"] != RedactedPlaceholder {
			t.Errorf("unexpected auth group contents: %v", authGroup)
		}
	})

	t.Run("concurrent_middleware_and_logging_race_safe", func(t *testing.T) {
		spanExp := tracetest.NewInMemoryExporter()
		reader := sdkmetric.NewManualReader()
		logExp := &inMemoryLogExporter{}
		var logBuf lockedBuffer

		ctx := context.Background()
		p, err := Setup(
			ctx,
			"hugo-cloud-hub",
			WithSetGlobal(false),
			WithSpanExporter(spanExp),
			WithMetricReader(reader),
			WithLogExporter(logExp),
			WithLogWriter(&logBuf),
		)
		if err != nil {
			t.Fatalf("Setup failed: %v", err)
		}
		t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

		r := chi.NewRouter()
		r.Use(p.Middleware())
		r.Get("/api/v1/items/{id}", func(w http.ResponseWriter, req *http.Request) {
			p.Logger.With("route", "items").InfoContext(req.Context(), "served", "item", chi.URLParam(req, "id"))
			w.WriteHeader(http.StatusOK)
		})

		var wg sync.WaitGroup
		for i := range 24 {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/v1/items/item_%d", n), nil)
				r.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("concurrent request %d status = %d", n, rec.Code)
				}
			}(i)
		}
		wg.Wait()

		if got := len(spanExp.GetSpans()); got != 24 {
			t.Errorf("concurrent span count = %d, want 24", got)
		}
		if got := len(logExp.Records()); got != 24 {
			t.Errorf("concurrent log count = %d, want 24", got)
		}
	})

	t.Run("http_middleware_servemux_panic_status_classes_and_options", func(t *testing.T) {
		spanExp := tracetest.NewInMemoryExporter()
		reader := sdkmetric.NewManualReader()
		logExp := &inMemoryLogExporter{}

		ctx := context.Background()
		p, err := Setup(
			ctx,
			"hugo-cloud-api",
			WithEnvironment("dev"),
			WithLogLevel(slog.LevelDebug),
			WithSpanExporter(spanExp),
			WithMetricReader(reader),
			WithLogExporter(logExp),
			WithLogWriter(io.Discard),
		)
		if err != nil {
			t.Fatalf("Setup failed: %v", err)
		}
		t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

		mux := http.NewServeMux()
		mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, _ *http.Request) {
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			_, _ = w.Write([]byte("ok"))
		})
		mux.HandleFunc("GET /redirect", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusFound)
		})
		mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) {
			panic("boom")
		})

		h := Middleware("hugo-cloud-api")(mux)
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/items/raw_999", nil))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/redirect", nil))

		func() {
			defer func() {
				if rec := recover(); rec == nil {
					t.Errorf("expected panic to propagate from handler")
				}
			}()
			h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/boom", nil))
		}()

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("Collect failed: %v", err)
		}
		classes := make(map[string]string)
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != MetricHTTPServerDuration {
					continue
				}
				hist := m.Data.(metricdata.Histogram[float64])
				for _, dp := range hist.DataPoints {
					a := attrSetMap(dp.Attributes)
					classes[a["route"].AsString()] = a["status_class"].AsString()
				}
			}
		}
		if classes["/items/{id}"] != "2xx" || classes["/redirect"] != "3xx" || classes["/boom"] != "5xx" {
			t.Errorf("unexpected ServeMux route/status_class map: %v", classes)
		}
		if statusClass(101) != "1xx" || statusClass(999) != "other" {
			t.Errorf("unexpected statusClass edge values: 101=%q 999=%q", statusClass(101), statusClass(999))
		}

		// Verify NewHTTPClient with default global propagator and custom transport.
		srv := httptest.NewServer(h)
		defer srv.Close()
		c := NewHTTPClient(
			WithHTTPClientTimeout(3*time.Second),
			WithHTTPClientTransport(http.DefaultTransport),
		)
		resp, err := c.Get(srv.URL + "/items/client_42")
		if err != nil {
			t.Fatalf("NewHTTPClient Get failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Errorf("status = %d, want 200", resp.StatusCode)
		}
	})

	t.Run("log_handler_attr_triggered_refusals_levels_and_types", func(t *testing.T) {
		logExp := &inMemoryLogExporter{}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logExp)))
		t.Cleanup(func() { _ = lp.Shutdown(context.Background()) })

		var buf lockedBuffer
		logger := NewLogger(
			"hugo-cloud-api",
			WithLogOutput(&buf),
			WithLogMinLevel(slog.LevelDebug),
			WithOTelLoggerProvider(lp),
		)

		ctx := context.Background()
		logger.DebugContext(ctx, "request finished",
			"status", 403,
			"email", "forbidden@acme.test",
			"elapsed", 42*time.Millisecond,
			"at", time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC),
			"ratio", 0.75,
			"ok", false,
			"count", uint64(3),
			"labels", map[string]string{"env": "local", "api_key": "k_secret_map"},
			"raw_bytes", []byte("Bearer raw_bytes_tok"),
		)
		logger.ErrorContext(ctx, "done",
			"auth_refusal", true,
			"detail", map[string]any{"code": "invalid_credentials", "actor_email": "boolflag@acme.test"},
		)
		logger.InfoContext(ctx, "normal operational event",
			"account_id", "acct_acme",
			"bot_id", "bot_atlas",
			"run_id", "run_01",
			"outcome", "allow",
		)

		out := buf.String()
		for _, bad := range []string{"forbidden@acme.test", "k_secret_map", "raw_bytes_tok", "boolflag@acme.test"} {
			if strings.Contains(out, bad) {
				t.Errorf("log output leaked %q:\n%s", bad, out)
			}
		}
		for _, good := range []string{"acct_acme", "bot_atlas", "run_01"} {
			if !strings.Contains(out, good) {
				t.Errorf("operational log dropped allowed id %q:\n%s", good, out)
			}
		}
		if len(logExp.Records()) != 3 {
			t.Errorf("bridged OTel log count = %d, want 3", len(logExp.Records()))
		}

		// Verify WithDisableOTelLogBridge writes JSON without emitting to OTel.
		var bridgeOffBuf lockedBuffer
		bridgeOff := NewLogger("hugo-cloud-api", WithLogOutput(&bridgeOffBuf), WithDisableOTelLogBridge())
		bridgeOff.InfoContext(ctx, "json only")
		if !strings.Contains(bridgeOffBuf.String(), "json only") {
			t.Errorf("bridge-off logger did not write JSON")
		}
		if len(logExp.Records()) != 3 {
			t.Errorf("bridge-off logger emitted to OTel unexpectedly")
		}

		// Verify instrument accessor methods and zero-value nil safety.
		var nilProviders *Providers
		_ = nilProviders.ForceFlush(ctx)
		_ = nilProviders.Shutdown(ctx)
		if nilProviders.DroppedExports() != 0 || nilProviders.WarningsEmitted() != 0 {
			t.Errorf("nil Providers counters should be 0")
		}
		if (Int64Counter{}).Name() != "" || (Float64Histogram{}).Unit() != "" {
			t.Errorf("zero-value instruments should have empty metadata")
		}
		(Int64Counter{}).Add(ctx, 1)
		(Float64Histogram{}).Record(ctx, 1)
		(Int64Gauge{}).Record(ctx, 1)
		(Float64Gauge{}).Record(ctx, 1)
		if _, err := NewInstruments(nil); err == nil {
			t.Errorf("NewInstruments(nil) expected error")
		}
	})

	t.Run("typed_nil_interfaces_and_time_pointers", func(t *testing.T) {
		logExp := &inMemoryLogExporter{}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logExp)))
		t.Cleanup(func() { _ = lp.Shutdown(context.Background()) })

		var buf lockedBuffer
		logger := NewLogger("hugo-cloud-api", WithLogOutput(&buf), WithOTelLoggerProvider(lp))

		var (
			nilErr      *panicOnNilError
			nilStringer *panicOnNilStringer
			nilValuer   *panicOnNilValuer
			nilTime     *time.Time
			nilDur      *time.Duration
		)
		nonNilTime := time.Date(2026, 12, 10, 15, 30, 0, 0, time.UTC)
		nonNilDur := 250 * time.Millisecond

		// None of these typed-nil pointers may panic in auth-refusal detection or redaction.
		logger.InfoContext(context.Background(), "typed nil check",
			"nil_err", nilErr,
			"nil_stringer", nilStringer,
			"nil_valuer", nilValuer,
			"nil_time", nilTime,
			"nil_dur", nilDur,
			"ts_ptr", &nonNilTime,
			"dur_ptr", &nonNilDur,
			"nested", map[string]any{
				"err": nilErr,
				"ts":  &nonNilTime,
			},
		)

		var line map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(buf.String())), &line); err != nil {
			t.Fatalf("unmarshal typed nil log line: %v\nraw=%s", err, buf.String())
		}
		if line["nil_err"] != nil || line["nil_stringer"] != nil || line["nil_valuer"] != nil || line["nil_time"] != nil || line["nil_dur"] != nil {
			t.Errorf("expected nil values for typed-nil pointers, got: %v", line)
		}
		if got, ok := line["ts_ptr"].(string); !ok || got != "2026-12-10T15:30:00Z" {
			t.Errorf("ts_ptr = %#v, want RFC3339 %q", line["ts_ptr"], "2026-12-10T15:30:00Z")
		}
		if got, ok := line["dur_ptr"].(float64); !ok || int64(got) != int64(nonNilDur) {
			t.Errorf("dur_ptr = %#v, want duration nanos %d", line["dur_ptr"], int64(nonNilDur))
		}
	})

	t.Run("json_encoded_secrets_and_named_byte_slices", func(t *testing.T) {
		rawJSON := `{"password":"secret","client_secret":"xyz","api_key":"k1","safe":"ok"}`
		scrubbed := ScrubString(rawJSON, false)
		for _, leak := range []string{`"secret"`, `"xyz"`, `"k1"`} {
			if strings.Contains(scrubbed, leak) {
				t.Errorf("ScrubString leaked %s in %s", leak, scrubbed)
			}
		}
		var parsed map[string]any
		if err := json.Unmarshal([]byte(scrubbed), &parsed); err != nil {
			t.Fatalf("scrubbed JSON is no longer valid JSON: %v\nscrubbed=%s", err, scrubbed)
		}
		if parsed["password"] != RedactedPlaceholder || parsed["client_secret"] != RedactedPlaceholder ||
			parsed["api_key"] != RedactedPlaceholder || parsed["safe"] != "ok" {
			t.Errorf("unexpected scrubbed JSON values: %v", parsed)
		}

		// Named byte slices (json.RawMessage, customNamedBytes) must be scrubbed as strings,
		// never boxed into []uint8 numeric arrays.
		var buf lockedBuffer
		logger := NewLogger("hugo-cloud-api", WithLogOutput(&buf), WithDisableOTelLogBridge())
		logger.WarnContext(context.Background(), "auth refused",
			"raw_json", json.RawMessage(`{"password":"raw_secret_val","api_key":"raw_api_k1","email":"raw@acme.test"}`),
			"custom_bytes", customNamedBytes(`token=named_byte_tok_999 email=custom@acme.test`),
		)

		out := buf.String()
		for _, leak := range []string{"raw_secret_val", "raw_api_k1", "raw@acme.test", "named_byte_tok_999", "custom@acme.test"} {
			if strings.Contains(out, leak) {
				t.Errorf("named byte slice log leaked %q:\n%s", leak, out)
			}
		}
		var entry map[string]any
		if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &entry); err != nil {
			t.Fatalf("decode named byte slice log: %v\nraw=%s", err, out)
		}
		if _, isStr := entry["raw_json"].(string); !isStr {
			t.Errorf("raw_json should serialize as scrubbed string, got %T (%v)", entry["raw_json"], entry["raw_json"])
		}
		if _, isStr := entry["custom_bytes"].(string); !isStr {
			t.Errorf("custom_bytes should serialize as scrubbed string, got %T (%v)", entry["custom_bytes"], entry["custom_bytes"])
		}
	})

	t.Run("struct_slice_and_nested_logvaluer_trigger_auth_refusal_email_redaction", func(t *testing.T) {
		var buf lockedBuffer
		logger := NewLogger("hugo-cloud-api", WithLogOutput(&buf), WithDisableOTelLogBridge())
		ctx := context.Background()

		// 1. Struct attribute carrying outcome="deny".
		logger.InfoContext(ctx, "event recorded",
			"ev", authEventStruct{Outcome: "deny", Email: "struct_outcome@acme.test", Tenant: "acme"},
			"actor_email", "top_level@acme.test",
		)
		// 2. Typed slice of structs carrying status=401.
		logger.InfoContext(ctx, "batch recorded",
			"events", []statusEventStruct{{Status: 401, Email: "slice_status@acme.test"}},
		)
		// 3. Nested slog.LogValuer inside map carrying code="invalid_credentials".
		logger.InfoContext(ctx, "map recorded",
			"nested", map[string]any{
				"detail": &panicOnNilValuer{code: "invalid_credentials"},
				"email":  "nested_valuer@acme.test",
			},
		)

		out := buf.String()
		for _, leak := range []string{"struct_outcome@acme.test", "top_level@acme.test", "slice_status@acme.test", "nested_valuer@acme.test"} {
			if strings.Contains(out, leak) {
				t.Errorf("auth refusal in struct/slice/LogValuer leaked email %q:\n%s", leak, out)
			}
		}
	})

	t.Run("outer_middleware_wrapping_chi_mux_preserves_route_pattern", func(t *testing.T) {
		spanExp := tracetest.NewInMemoryExporter()
		reader := sdkmetric.NewManualReader()
		logExp := &inMemoryLogExporter{}

		ctx := context.Background()
		p, err := Setup(
			ctx,
			"hugo-cloud-api",
			WithSetGlobal(false),
			WithSpanExporter(spanExp),
			WithMetricReader(reader),
			WithLogExporter(logExp),
			WithLogWriter(io.Discard),
		)
		if err != nil {
			t.Fatalf("Setup failed: %v", err)
		}
		t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

		mux := chi.NewRouter()
		mux.Get("/widgets/{id}", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(chi.URLParam(r, "id")))
		})

		// Wrap chi.Mux from the OUTSIDE rather than calling mux.Use(...).
		outer := p.Middleware()(mux)
		rec := httptest.NewRecorder()
		outer.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/widgets/w_42", nil))
		if rec.Code != http.StatusOK || rec.Body.String() != "w_42" {
			t.Fatalf("outer chi response = %d %q, want 200 %q", rec.Code, rec.Body.String(), "w_42")
		}

		spans := spanExp.GetSpans()
		if len(spans) != 1 {
			t.Fatalf("span count = %d, want 1", len(spans))
		}
		if spans[0].Name != "GET /widgets/{id}" {
			t.Errorf("outer chi span name = %q, want %q", spans[0].Name, "GET /widgets/{id}")
		}

		var rm metricdata.ResourceMetrics
		if err := reader.Collect(ctx, &rm); err != nil {
			t.Fatalf("Collect failed: %v", err)
		}
		var gotRoute string
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != MetricHTTPServerDuration {
					continue
				}
				hist := m.Data.(metricdata.Histogram[float64])
				for _, dp := range hist.DataPoints {
					gotRoute = attrSetMap(dp.Attributes)["route"].AsString()
				}
			}
		}
		if gotRoute != "/widgets/{id}" {
			t.Errorf("outer chi metric route = %q, want %q", gotRoute, "/widgets/{id}")
		}
	})

	t.Run("defined_scalar_types_scrubbed_and_detected_as_auth_refusal", func(t *testing.T) {
		type myToken string
		type myNote string
		type myOutcome string
		type myStatusCode int
		type myStatusUint uint16
		type myAuthFlag bool
		type myScore float64
		type scalarEvent struct {
			Note   myNote
			Status myStatusCode
			Email  myNote
		}

		var buf bytes.Buffer
		logExp := &inMemoryLogExporter{}
		lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(logExp)))
		t.Cleanup(func() { _ = lp.Shutdown(context.Background()) })

		logger := NewLogger("hugo-cloud-api", WithLogOutput(&buf), WithOTelLoggerProvider(lp))

		// Defined string scalar values must be scrubbed even under neutral keys.
		logger.Info("request handled",
			slog.Any("header", myToken("Bearer secret-defined-tok-123")),
			slog.Any("notes", []myNote{myNote("sk-live-defined999999")}),
			slog.Any("score", myScore(42.5)),
		)
		// Defined int/uint/bool/string scalars must trigger auth-refusal email redaction.
		logger.Warn("check result",
			slog.Any("status", myStatusCode(401)),
			slog.Any("contact", myNote("int_scalar@acme.test")),
		)
		logger.Warn("check result",
			slog.Any("http_status", myStatusUint(403)),
			slog.String("email", "uint_scalar@acme.test"),
		)
		logger.Warn("check result",
			slog.Any("auth_refusal", myAuthFlag(true)),
			slog.String("email", "bool_scalar@acme.test"),
		)
		logger.Warn("check result",
			slog.Any("outcome", myOutcome("denied")),
			slog.String("email", "string_scalar@acme.test"),
		)
		logger.Warn("struct scalar",
			slog.Any("event", scalarEvent{
				Note:   myNote("Bearer struct-scalar-tok"),
				Status: myStatusCode(401),
				Email:  myNote("struct_scalar@acme.test"),
			}),
		)

		out := buf.String()
		for _, leak := range []string{
			"secret-defined-tok-123",
			"sk-live-defined999999",
			"struct-scalar-tok",
			"int_scalar@acme.test",
			"uint_scalar@acme.test",
			"bool_scalar@acme.test",
			"string_scalar@acme.test",
			"struct_scalar@acme.test",
		} {
			if strings.Contains(out, leak) {
				t.Errorf("defined scalar test leaked %q:\n%s", leak, out)
			}
		}

		// Verify bridged OTel log preserves typed defined scalars and scrubbed strings.
		recs := logExp.Records()
		if len(recs) != 6 {
			t.Fatalf("bridged OTel log count = %d, want 6", len(recs))
		}
		var sawFloat, sawInt, sawBool bool
		for _, rec := range recs {
			rec.WalkAttributes(func(kv attribute.KeyValue) bool {
				valStr := kv.Value.Emit()
				for _, leak := range []string{"secret-defined-tok-123", "int_scalar@acme.test", "bool_scalar@acme.test"} {
					if strings.Contains(valStr, leak) {
						t.Errorf("bridged OTel log attr %q leaked %q", kv.Key, leak)
					}
				}
				if kv.Key == "score" && kv.Value.Type() == attribute.FLOAT64 && kv.Value.AsFloat64() == 42.5 {
					sawFloat = true
				}
				if kv.Key == "status" && kv.Value.Type() == attribute.INT64 && kv.Value.AsInt64() == 401 {
					sawInt = true
				}
				if kv.Key == "auth_refusal" && kv.Value.Type() == attribute.BOOL && kv.Value.AsBool() {
					sawBool = true
				}
				return true
			})
		}
		if !sawFloat || !sawInt || !sawBool {
			t.Errorf("expected typed OTel bridged scalar attrs (float=%v int=%v bool=%v)", sawFloat, sawInt, sawBool)
		}
	})

	t.Run("camel_and_pascal_case_key_normalization_in_logs_and_metrics", func(t *testing.T) {
		normCases := map[string]string{
			"clientSecret":           "client_secret",
			"ClientSecret":           "client_secret",
			"accessToken":            "access_token",
			"UserEmail":              "user_email",
			"AuthRefusal":            "auth_refusal",
			"sessionId":              "session_id",
			"SessionID":              "session_id",
			"WorkspaceID":            "workspace_id",
			"tenantId":               "tenant_id",
			"APIKey":                 "api_key",
			"HTTPStatus":             "http_status",
			"HTTPResponseStatusCode": "http_response_status_code",
			"v2APIKey":               "v2_api_key",
			"user/id":                "user_id",
			"X-API-Key":              "x_api_key",
		}
		for in, want := range normCases {
			if got := normalizeKey(in); got != want {
				t.Errorf("normalizeKey(%q) = %q, want %q", in, got, want)
			}
		}

		// Metric cardinality budget must reject camelCase/PascalCase/slash ID keys.
		for _, banned := range []string{
			"sessionId", "SessionID", "WorkspaceID", "tenantId",
			"AccountID", "userId", "HTTPRequestID", "v2DeviceID", "user/id",
		} {
			if !IsForbiddenMetricAttrKey(banned) {
				t.Errorf("IsForbiddenMetricAttrKey(%q) = false, want true", banned)
			}
		}
		for _, allowed := range []string{"statusClass", "HTTPMethod", "provider", "valid", "grid"} {
			if IsForbiddenMetricAttrKey(allowed) {
				t.Errorf("IsForbiddenMetricAttrKey(%q) = true, want false", allowed)
			}
		}
		sanitized := SanitizeMetricAttributes(
			attribute.String("sessionId", "sess_1"),
			attribute.String("WorkspaceID", "ws_1"),
			attribute.String("tenantId", "ten_1"),
			attribute.String("statusClass", "2xx"),
		)
		if len(sanitized) != 1 || string(sanitized[0].Key) != "statusClass" {
			t.Errorf("SanitizeMetricAttributes kept %v, want only statusClass", sanitized)
		}

		// Log handler must redact camelCase/PascalCase secret and auth-refusal email keys.
		type camelPayload struct {
			ClientSecret string
			AccessToken  string
			APIKey       string
			UserEmail    string
			HTTPStatus   int
		}
		var buf bytes.Buffer
		logger := NewLogger("hugo-cloud-api", WithLogOutput(&buf), WithDisableOTelLogBridge())
		logger.Warn("camel check",
			slog.String("clientSecret", "cs-secret-1"),
			slog.String("accessToken", "at-secret-2"),
			slog.Bool("AuthRefusal", true),
			slog.String("UserEmail", "camel_top@acme.test"),
		)
		logger.Warn("pascal struct check",
			slog.Any("payload", camelPayload{
				ClientSecret: "cs-struct-3",
				AccessToken:  "at-struct-4",
				APIKey:       "ak-struct-5",
				UserEmail:    "pascal_struct@acme.test",
				HTTPStatus:   401,
			}),
		)

		out := buf.String()
		for _, leak := range []string{
			"cs-secret-1", "at-secret-2", "camel_top@acme.test",
			"cs-struct-3", "at-struct-4", "ak-struct-5", "pascal_struct@acme.test",
		} {
			if strings.Contains(out, leak) {
				t.Errorf("camel/Pascal redaction leaked %q:\n%s", leak, out)
			}
		}
	})

	t.Run("with_insecure_false_overrides_otel_exporter_otlp_insecure_env", func(t *testing.T) {
		t.Setenv("OTEL_EXPORTER_OTLP_INSECURE", "true")

		captureAllSignals := func(t *testing.T, insecureOpt *bool) [][]byte {
			t.Helper()
			lis, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatalf("listen: %v", err)
			}
			t.Cleanup(func() { _ = lis.Close() })

			ch := make(chan []byte, 8)
			go func() {
				for {
					conn, err := lis.Accept()
					if err != nil {
						return
					}
					go func(c net.Conn) {
						defer func() { _ = c.Close() }()
						_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
						buf := make([]byte, 5)
						n, _ := io.ReadFull(c, buf)
						if n > 0 {
							select {
							case ch <- buf[:n]:
							default:
							}
						}
					}(conn)
				}
			}()

			opts := []Option{
				WithSetGlobal(false),
				WithEndpoint(lis.Addr().String()),
				WithExportTimeout(400 * time.Millisecond),
				WithDisableRetry(),
				WithLogWriter(io.Discard),
				WithWarningWriter(io.Discard),
			}
			if insecureOpt != nil {
				opts = append(opts, WithInsecure(*insecureOpt))
			}

			ctx := context.Background()
			p, err := Setup(ctx, "hugo-cloud-api", opts...)
			if err != nil {
				t.Fatalf("Setup failed: %v", err)
			}
			defer func() { _ = p.Shutdown(context.Background()) }()

			_, span := p.TracerProvider.Tracer("test").Start(ctx, "probe")
			span.End()
			p.Instruments.HTTPServerDuration.Record(ctx, 1.0, attribute.String("route", "/probe"))
			p.Logger.InfoContext(ctx, "probe log")

			flushCtx, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
			defer cancel()
			_ = p.ForceFlush(flushCtx)

			// All three OTLP gRPC exporters (traces, metrics, logs) establish a connection.
			out := make([][]byte, 0, 3)
			deadline := time.After(1 * time.Second)
			for len(out) < 3 {
				select {
				case got := <-ch:
					out = append(out, got)
				case <-deadline:
					t.Fatalf("timed out waiting for all 3 OTLP gRPC exporter dials (got %d)", len(out))
				}
			}
			return out
		}

		// Control: without WithInsecure(false), env OTEL_EXPORTER_OTLP_INSECURE=true uses plaintext HTTP/2 ("PRI *").
		for i, got := range captureAllSignals(t, nil) {
			if string(got) != "PRI *" {
				t.Fatalf("exporter #%d control without WithInsecure(false) sent %x (%q), want plaintext HTTP/2 preface \"PRI *\"", i, got, string(got))
			}
		}

		// WithInsecure(false) MUST override OTEL_EXPORTER_OTLP_INSECURE=true and send TLS ClientHello (0x16 0x03) on all 3 exporters.
		forceTLS := false
		for i, got := range captureAllSignals(t, &forceTLS) {
			if len(got) < 2 || got[0] != 0x16 || got[1] != 0x03 {
				t.Fatalf("exporter #%d WithInsecure(false) with OTEL_EXPORTER_OTLP_INSECURE=true sent %x (%q), want TLS ClientHello (0x16 0x03 ...)", i, got, string(got))
			}
		}
	})

	t.Run("providers_middleware_honors_with_http_meter_provider_override", func(t *testing.T) {
		spanExp := tracetest.NewInMemoryExporter()
		primaryReader := sdkmetric.NewManualReader()
		logExp := &inMemoryLogExporter{}

		ctx := context.Background()
		p, err := Setup(
			ctx,
			"hugo-cloud-api",
			WithSetGlobal(false),
			WithSpanExporter(spanExp),
			WithMetricReader(primaryReader),
			WithLogExporter(logExp),
			WithLogWriter(io.Discard),
		)
		if err != nil {
			t.Fatalf("Setup failed: %v", err)
		}
		t.Cleanup(func() { _ = p.Shutdown(context.Background()) })

		overrideReader := sdkmetric.NewManualReader()
		overrideMP := sdkmetric.NewMeterProvider(sdkmetric.WithReader(overrideReader))
		t.Cleanup(func() { _ = overrideMP.Shutdown(context.Background()) })

		mux := chi.NewRouter()
		mux.Use(p.Middleware(WithHTTPMeterProvider(overrideMP)))
		mux.Get("/items/{id}", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})

		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/items/it_7", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}

		countDurationPoints := func(r *sdkmetric.ManualReader) (int, string) {
			var rm metricdata.ResourceMetrics
			if err := r.Collect(ctx, &rm); err != nil {
				t.Fatalf("Collect failed: %v", err)
			}
			var count int
			var route string
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					if m.Name != MetricHTTPServerDuration {
						continue
					}
					hist := m.Data.(metricdata.Histogram[float64])
					for _, dp := range hist.DataPoints {
						count += int(dp.Count)
						route = attrSetMap(dp.Attributes)["route"].AsString()
					}
				}
			}
			return count, route
		}

		primaryCount, _ := countDurationPoints(primaryReader)
		overrideCount, overrideRoute := countDurationPoints(overrideReader)
		if primaryCount != 0 {
			t.Errorf("primary MeterProvider recorded %d duration points, want 0 when overridden", primaryCount)
		}
		if overrideCount != 1 || overrideRoute != "/items/{id}" {
			t.Errorf("override MeterProvider recorded count=%d route=%q, want count=1 route=%q", overrideCount, overrideRoute, "/items/{id}")
		}

		// A subsequent WithHTTPDurationHistogram after WithHTTPMeterProvider still wins.
		customReader := sdkmetric.NewManualReader()
		customMP := sdkmetric.NewMeterProvider(sdkmetric.WithReader(customReader))
		t.Cleanup(func() { _ = customMP.Shutdown(context.Background()) })
		customHist, err := NewHTTPServerDuration(customMP.Meter(InstrumentationName))
		if err != nil {
			t.Fatalf("NewHTTPServerDuration: %v", err)
		}
		mux2 := chi.NewRouter()
		mux2.Use(p.Middleware(WithHTTPMeterProvider(overrideMP), WithHTTPDurationHistogram(customHist)))
		mux2.Get("/custom/{id}", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		mux2.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/custom/99", nil))
		customCount, customRoute := countDurationPoints(customReader)
		if customCount != 1 || customRoute != "/custom/{id}" {
			t.Errorf("custom duration histogram recorded count=%d route=%q, want count=1 route=%q", customCount, customRoute, "/custom/{id}")
		}
	})

	t.Run("no_forbidden_vendor_telemetry_imports_or_metrics_endpoint", func(t *testing.T) {
		root := repoRoot(t)
		forbidden := []string{
			"statsd",
			"dd-trace",
			"datadog",
			"github.com/prometheus/",
			"promhttp",
		}
		goModBytes, err := os.ReadFile(filepath.Join(root, "go.mod"))
		if err != nil {
			t.Fatalf("read go.mod: %v", err)
		}
		goModLower := strings.ToLower(string(goModBytes))
		for _, bad := range forbidden {
			if strings.Contains(goModLower, bad) {
				t.Errorf("go.mod contains forbidden vendor telemetry dependency %q", bad)
			}
		}

		matches, err := filepath.Glob(filepath.Join(root, "internal", "telemetry", "*.go"))
		if err != nil {
			t.Fatalf("glob telemetry files: %v", err)
		}
		for _, file := range matches {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatalf("read %s: %v", file, err)
			}
			src := strings.ToLower(string(data))
			for _, bad := range append(append([]string(nil), forbidden...), `"/metrics"`) {
				if strings.Contains(src, bad) {
					t.Errorf("%s references forbidden telemetry symbol/route %q", filepath.Base(file), bad)
				}
			}
		}
	})
}

func TestCR042_OTELSDKDisabledAndWithNoExportSuppressDropWarnings(t *testing.T) {
	saveBuildInfo(t)
	buildinfo.Version = "0.1.0.55.deadbeef1"
	buildinfo.CommitHash = "deadbeef1234567890abcdef1234567890abcdef"

	for _, tc := range []struct {
		name      string
		envVal    string
		extraOpts []Option
	}{
		{
			name:   "OTEL_SDK_DISABLED_true",
			envVal: "true",
		},
		{
			name:   "OTEL_SDK_DISABLED_1",
			envVal: "1",
		},
		{
			name:      "WithNoExport_option",
			envVal:    "",
			extraOpts: []Option{WithNoExport()},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OTEL_SDK_DISABLED", tc.envVal)
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:1")

			var warnBuf, logBuf lockedBuffer
			opts := append([]Option{
				WithEnvironment("local"),
				WithWarningWriter(&warnBuf),
				WithLogWriter(&logBuf),
				WithSetGlobal(false),
				WithExportTimeout(50 * time.Millisecond),
				WithDisableRetry(),
			}, tc.extraOpts...)

			p, err := Setup(context.Background(), "hugod", opts...)
			if err != nil {
				t.Fatalf("Setup: %v", err)
			}
			defer func() { _ = p.Shutdown(context.Background()) }()

			if p.Instruments == nil || p.Logger == nil || p.TracerProvider == nil || p.MeterProvider == nil {
				t.Fatalf("expected all non-nil providers/instruments/logger with no-export mode")
			}

			r := chi.NewRouter()
			r.Use(p.Middleware())
			r.Get("/api/v1/ping", func(w http.ResponseWriter, req *http.Request) {
				p.Logger.InfoContext(req.Context(), "standalone ping ok")
				w.WriteHeader(http.StatusOK)
			})
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/ping", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("request status=%d, want 200", rec.Code)
			}

			flushCtx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			if err := p.ForceFlush(flushCtx); err != nil {
				t.Fatalf("ForceFlush: %v", err)
			}

			if got := p.DroppedExports(); got != 0 {
				t.Fatalf("DroppedExports=%d, want 0", got)
			}
			if got := p.WarningsEmitted(); got != 0 {
				t.Fatalf("WarningsEmitted=%d, want 0 (warnings=%q)", got, warnBuf.String())
			}
			if strings.TrimSpace(warnBuf.String()) != "" {
				t.Fatalf("unexpected warning output: %q", warnBuf.String())
			}
			if !strings.Contains(logBuf.String(), "standalone ping ok") {
				t.Fatalf("expected structured JSON log to still be written, got %q", logBuf.String())
			}
		})
	}
}

func TestAC2_CR052_DefaultInstanceIDUniquePerBootPreservingExplicitOverride(t *testing.T) {
	saveBuildInfo(t)
	buildinfo.Version = "0.1.0.55.deadbeef1"
	buildinfo.CommitHash = "deadbeef1234567890abcdef1234567890abcdef"

	getInstanceID := func(t *testing.T, opts ...Option) string {
		t.Helper()
		base := []Option{
			WithEnvironment("dev"),
			WithNoExport(),
			WithSetGlobal(false),
		}
		p, err := Setup(context.Background(), "hugo-cloud-api", append(base, opts...)...)
		if err != nil {
			t.Fatalf("Setup: %v", err)
		}
		defer func() { _ = p.Shutdown(context.Background()) }()
		for _, kv := range p.Resource.Attributes() {
			if kv.Key == "service.instance.id" {
				return kv.Value.AsString()
			}
		}
		t.Fatalf("service.instance.id attribute missing from resource")
		return ""
	}

	id1 := getInstanceID(t)
	id2 := getInstanceID(t)
	if id1 == "" || id2 == "" {
		t.Fatalf("expected non-empty default service.instance.id, got %q and %q", id1, id2)
	}
	if id1 == id2 {
		t.Fatalf("expected distinct default service.instance.id across process boots, both were %q", id1)
	}

	host := strings.TrimSpace(buildinfo.Hostname())
	if host != "" && host != "unknown" {
		prefix := host + "-"
		for _, id := range []string{id1, id2} {
			if !strings.HasPrefix(id, prefix) {
				t.Fatalf("default service.instance.id %q does not start with %q", id, prefix)
			}
			suffix := strings.TrimPrefix(id, prefix)
			if len(suffix) != 8 {
				t.Fatalf("default service.instance.id %q suffix %q length = %d, want 8", id, suffix, len(suffix))
			}
			for _, ch := range suffix {
				if !((ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f')) {
					t.Fatalf("default service.instance.id %q suffix %q contains non-hex char %q", id, suffix, ch)
				}
			}
		}
	}

	explicit := getInstanceID(t, WithInstanceID("explicit-pod-42"))
	if explicit != "explicit-pod-42" {
		t.Fatalf("explicit service.instance.id = %q, want %q", explicit, "explicit-pod-42")
	}
}
