package telemetry

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func collectMetricsByName(t *testing.T, reader *sdkmetric.ManualReader) map[string]metricdata.Metrics {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	out := make(map[string]metricdata.Metrics)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			out[m.Name] = m
		}
	}
	return out
}

func assertNoForbiddenAttrsInResourceMetrics(t *testing.T, reader *sdkmetric.ManualReader) {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	checkSet := func(metricName string, set attribute.Set) {
		iter := set.Iter()
		for iter.Next() {
			k := string(iter.Attribute().Key)
			if IsForbiddenMetricAttrKey(k) {
				t.Errorf("metric %q leaked forbidden attribute key %q (value=%q)", metricName, k, iter.Attribute().Value.Emit())
			}
		}
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					checkSet(m.Name, dp.Attributes)
				}
			case metricdata.Sum[float64]:
				for _, dp := range data.DataPoints {
					checkSet(m.Name, dp.Attributes)
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					checkSet(m.Name, dp.Attributes)
				}
			case metricdata.Histogram[int64]:
				for _, dp := range data.DataPoints {
					checkSet(m.Name, dp.Attributes)
				}
			case metricdata.Gauge[int64]:
				for _, dp := range data.DataPoints {
					checkSet(m.Name, dp.Attributes)
				}
			case metricdata.Gauge[float64]:
				for _, dp := range data.DataPoints {
					checkSet(m.Name, dp.Attributes)
				}
			}
		}
	}
}

func TestCR038_AC1_HTTPMiddlewareAPICategoriesAndSLAMonitoring(t *testing.T) {
	t.Run("ClassifyAPICategory covers all 13 bounded categories", func(t *testing.T) {
		cases := []struct {
			route string
			want  string
		}{
			{"/healthz", APICategoryHealthPublic},
			{"/readyz", APICategoryHealthPublic},
			{"/api/v1/health", APICategoryHealthPublic},
			{"/api/v1/auth/password/login", APICategoryAuth},
			{"/api/v1/me", APICategoryAuth},
			{"/api/v1/me/permissions", APICategoryAuth},
			{"/api/v1/scim/v2/Users", APICategoryAuth},
			{"/api/v1/bots/{bot_id}", APICategoryBots},
			{"/api/v1/conversations/{conversation_id}/messages", APICategoryRuns},
			{"/api/v1/runs/{run_id}", APICategoryRuns},
			{"/api/v1/bots/{bot_id}/runs", APICategoryRuns},
			{"/api/v1/routines/{routine_id}/fire", APICategoryRuns},
			{"/api/v1/inference/v1/chat/completions", APICategoryInference},
			{"/api/v1/inference-tiers/config", APICategoryInference},
			{"/api/v1/model-profiles/{profile_id}", APICategoryRoutingProfiles},
			{"/api/v1/routing-profiles", APICategoryRoutingProfiles},
			{"/api/v1/billing/usage", APICategoryBilling},
			{"/api/v1/credits/balance", APICategoryBilling},
			{"/api/v1/entitlements", APICategoryEntitlements},
			{"/api/v1/devices/{device_id}", APICategoryFleetDevices},
			{"/api/v1/computers/{computer_id}", APICategoryFleetDevices},
			{"/api/v1/tunnel", APICategoryFleetDevices},
			{"/api/v1/events", APICategoryFleetDevices},
			{"/api/v1/mcp/gateway", APICategoryMCPIntegrations},
			{"/api/v1/plugins/{plugin_id}", APICategoryMCPIntegrations},
			{"/api/v1/platform/orgs", APICategoryPlatformAdmin},
			{"/api/v1/org/members", APICategoryOrgPortal},
			{"/api/v1/accounts/current", APICategoryOrgPortal},
			{"/api/v1/some/unmapped/path", APICategoryOther},
		}
		for _, tc := range cases {
			if got := ClassifyAPICategory(tc.route); got != tc.want {
				t.Errorf("ClassifyAPICategory(%q) = %q, want %q", tc.route, got, tc.want)
			}
		}
	})

	t.Run("Middleware records requests, SLA duration buckets, balanced in-flight, and SLA breaches", func(t *testing.T) {
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()

		inst, err := NewInstruments(mp.Meter(InstrumentationName))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}

		r := chi.NewRouter()
		r.Use(Middleware("hugo-cloud-api",
			WithHTTPMeterProvider(mp),
			WithHTTPInstruments(inst),
			WithHTTPSLAThreshold(func(category string) float64 {
				if category == APICategoryInference {
					return 5.0 // 5ms threshold to deterministically trigger latency_slo
				}
				return 5000.0
			}),
		))

		r.Get("/api/v1/bots/{bot_id}", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
		r.Post("/api/v1/runs/{run_id}", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
		})
		r.Post("/api/v1/inference/v1/chat/completions", func(w http.ResponseWriter, _ *http.Request) {
			time.Sleep(15 * time.Millisecond)
			w.WriteHeader(http.StatusOK)
		})

		// Run concurrent requests to verify -race safety and balanced in-flight counter.
		var wg sync.WaitGroup
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				req := httptest.NewRequest(http.MethodGet, "/api/v1/bots/bot_secret_01HXYZ", nil)
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Errorf("GET bots status = %d, want 200", rec.Code)
				}
			}()
		}
		wg.Wait()

		// Availability 5xx breach with a path param containing a run ID.
		req503 := httptest.NewRequest(http.MethodPost, "/api/v1/runs/run_secret_999", nil)
		rec503 := httptest.NewRecorder()
		r.ServeHTTP(rec503, req503)
		if rec503.Code != http.StatusServiceUnavailable {
			t.Fatalf("POST runs status = %d, want 503", rec503.Code)
		}

		// Latency SLO breach on inference.
		reqSlow := httptest.NewRequest(http.MethodPost, "/api/v1/inference/v1/chat/completions", nil)
		recSlow := httptest.NewRecorder()
		r.ServeHTTP(recSlow, reqSlow)
		if recSlow.Code != http.StatusOK {
			t.Fatalf("POST inference status = %d, want 200", recSlow.Code)
		}

		assertNoForbiddenAttrsInResourceMetrics(t, reader)
		metrics := collectMetricsByName(t, reader)

		// 1. Requests counter: 4 bots + 1 runs + 1 inference = 6, with templated route_pattern.
		reqMetric, ok := metrics[MetricHTTPServerRequests]
		if !ok {
			t.Fatalf("missing metric %q", MetricHTTPServerRequests)
		}
		reqSum := reqMetric.Data.(metricdata.Sum[int64])
		var totalReqs int64
		for _, dp := range reqSum.DataPoints {
			totalReqs += dp.Value
			if v, ok := dp.Attributes.Value("route_pattern"); ok {
				s := v.AsString()
				if s == "/api/v1/bots/bot_secret_01HXYZ" || s == "/api/v1/runs/run_secret_999" {
					t.Fatalf("route_pattern leaked raw ID: %q", s)
				}
			} else {
				t.Errorf("request datapoint missing route_pattern attribute")
			}
		}
		if totalReqs != 6 {
			t.Fatalf("total %s = %d, want 6", MetricHTTPServerRequests, totalReqs)
		}

		// 2. Duration histogram has explicit SLA buckets.
		durMetric, ok := metrics[MetricHTTPServerDuration]
		if !ok {
			t.Fatalf("missing metric %q", MetricHTTPServerDuration)
		}
		durHist := durMetric.Data.(metricdata.Histogram[float64])
		if len(durHist.DataPoints) == 0 {
			t.Fatalf("%s has 0 data points", MetricHTTPServerDuration)
		}
		if len(durHist.DataPoints[0].Bounds) != len(HTTPServerSLABucketsMs) {
			t.Fatalf("%s bounds = %v, want %v", MetricHTTPServerDuration, durHist.DataPoints[0].Bounds, HTTPServerSLABucketsMs)
		}

		// 3. In-flight updowncounter returns strictly to 0 across all data points.
		inflightMetric, ok := metrics[MetricHTTPServerInFlight]
		if !ok {
			t.Fatalf("missing metric %q", MetricHTTPServerInFlight)
		}
		for _, dp := range inflightMetric.Data.(metricdata.Sum[int64]).DataPoints {
			if dp.Value != 0 {
				t.Errorf("in-flight gauge did not return to 0: got %d (%v)", dp.Value, dp.Attributes)
			}
		}

		// 4. SLA breaches recorded both availability_5xx and latency_slo.
		breachMetric, ok := metrics[MetricHTTPServerSLABreaches]
		if !ok {
			t.Fatalf("missing metric %q", MetricHTTPServerSLABreaches)
		}
		var gotAvail, gotLatency int64
		for _, dp := range breachMetric.Data.(metricdata.Sum[int64]).DataPoints {
			bucket, _ := dp.Attributes.Value("sla_bucket")
			switch bucket.AsString() {
			case "availability_5xx":
				gotAvail += dp.Value
			case "latency_slo":
				gotLatency += dp.Value
			}
		}
		if gotAvail != 1 || gotLatency != 1 {
			t.Fatalf("SLA breaches got availability_5xx=%d latency_slo=%d, want 1 and 1", gotAvail, gotLatency)
		}
	})

	t.Run("hijacked_websocket_and_sse_skip_latency_sla_breach", func(t *testing.T) {
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		defer func() { _ = mp.Shutdown(context.Background()) }()

		r := chi.NewRouter()
		r.Use(Middleware("hugo-cloud",
			WithHTTPMeterProvider(mp),
			WithHTTPSLAThreshold(func(string) float64 { return 5 }),
		))
		r.Get("/api/v1/tunnel", func(w http.ResponseWriter, _ *http.Request) {
			hj, ok := w.(http.Hijacker)
			if !ok {
				t.Errorf("ResponseWriter does not implement http.Hijacker")
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				t.Errorf("Hijack failed: %v", err)
				return
			}
			_ = conn.Close()
			time.Sleep(15 * time.Millisecond)
		})
		r.Get("/api/v1/events", func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			time.Sleep(15 * time.Millisecond)
		})

		// Simulate WebSocket hijack with an http.Hijacker ResponseWriter.
		c1, c2 := net.Pipe()
		defer func() { _ = c2.Close() }()
		hw := &hijackableRecorder{
			ResponseRecorder: httptest.NewRecorder(),
			conn:             c1,
		}
		r.ServeHTTP(hw, httptest.NewRequest(http.MethodGet, "/api/v1/tunnel", nil))
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v1/events", nil))

		metrics := collectMetricsByName(t, reader)
		if breaches, ok := metrics[MetricHTTPServerSLABreaches]; ok {
			for _, dp := range breaches.Data.(metricdata.Sum[int64]).DataPoints {
				if dp.Value > 0 {
					t.Errorf("unexpected SLA breach on hijacked/SSE stream: %v (val=%d)", dp.Attributes, dp.Value)
				}
			}
		}

		reqMetric, ok := metrics[MetricHTTPServerRequests]
		if !ok {
			t.Fatalf("missing %s", MetricHTTPServerRequests)
		}
		var saw101 bool
		for _, dp := range reqMetric.Data.(metricdata.Sum[int64]).DataPoints {
			rp, _ := dp.Attributes.Value("route_pattern")
			sc, _ := dp.Attributes.Value("status_code")
			cls, _ := dp.Attributes.Value("status_class")
			if rp.AsString() == "/api/v1/tunnel" {
				if sc.AsInt64() != http.StatusSwitchingProtocols || cls.AsString() != "1xx" {
					t.Errorf("hijacked tunnel got status_code=%d status_class=%q, want 101/1xx", sc.AsInt64(), cls.AsString())
				} else {
					saw101 = true
				}
			}
		}
		if !saw101 {
			t.Errorf("did not observe 101/1xx request metric for hijacked /api/v1/tunnel")
		}
	})
}

type hijackableRecorder struct {
	*httptest.ResponseRecorder
	conn net.Conn
}

func (h *hijackableRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	return h.conn, bufio.NewReadWriter(bufio.NewReader(h.conn), bufio.NewWriter(h.conn)), nil
}

func TestCR038_AC2_ModelSelectionsRoutingAndFallbacks(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	inst, err := NewInstruments(mp.Meter(InstrumentationName))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()

	inst.ModelSelections.Add(ctx, 1,
		attribute.String("selection_mode", "direct"),
		attribute.String("inference_tier", "cloud_bifrost"),
		attribute.String("provider", "google"),
		attribute.String("model", "gemini-2.5-flash"),
		attribute.String("outcome", "ok"),
	)
	inst.ModelSelections.Add(ctx, 1,
		attribute.String("selection_mode", "auto"),
		attribute.String("inference_tier", "team_byok"),
		attribute.String("provider", "anthropic"),
		attribute.String("model", "claude-sonnet-4-6"),
		attribute.String("outcome", "fallback"),
	)
	inst.ModelSelections.Add(ctx, 1,
		attribute.String("selection_mode", "profile"),
		attribute.String("inference_tier", "personal_byok"),
		attribute.String("provider", "openai"),
		attribute.String("model", "gpt-5.4"),
		attribute.String("outcome", "ok"),
	)
	inst.ModelRoutingDuration.Record(ctx, 12.5,
		attribute.String("selection_mode", "auto"),
		attribute.String("inference_tier", "cloud_bifrost"),
		attribute.String("outcome", "ok"),
	)
	inst.ModelFallbacks.Add(ctx, 1,
		attribute.String("provider", "anthropic"),
		attribute.String("model", "claude-sonnet-4-6"),
		attribute.String("inference_tier", "team_byok"),
		attribute.String("reason", "rate_limit"),
	)

	assertNoForbiddenAttrsInResourceMetrics(t, reader)
	metrics := collectMetricsByName(t, reader)

	var selTotal int64
	for _, dp := range metrics[MetricModelSelections].Data.(metricdata.Sum[int64]).DataPoints {
		selTotal += dp.Value
	}
	if selTotal != 3 {
		t.Fatalf("%s total = %d, want 3", MetricModelSelections, selTotal)
	}
	routeHist := metrics[MetricModelRoutingDuration].Data.(metricdata.Histogram[float64])
	if len(routeHist.DataPoints) != 1 || routeHist.DataPoints[0].Count != 1 {
		t.Fatalf("%s unexpected datapoints: %+v", MetricModelRoutingDuration, routeHist.DataPoints)
	}
	var fbTotal int64
	for _, dp := range metrics[MetricModelFallbacks].Data.(metricdata.Sum[int64]).DataPoints {
		fbTotal += dp.Value
	}
	if fbTotal != 1 {
		t.Fatalf("%s total = %d, want 1", MetricModelFallbacks, fbTotal)
	}
}

func TestCR038_AC3_TokenUsageInferenceLatencyAndTTFT(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	inst, err := NewInstruments(mp.Meter(InstrumentationName))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()

	tokenSamples := map[string]int64{
		"input":     1200,
		"output":    450,
		"cached":    800,
		"reasoning": 300,
	}
	for kind, n := range tokenSamples {
		inst.LLMTokens.Add(ctx, n,
			attribute.String("token_kind", kind),
			attribute.String("provider", "openai"),
			attribute.String("model", "gpt-5.4"),
			attribute.String("inference_tier", "cloud_bifrost"),
		)
	}
	inst.LLMInferenceDuration.Record(ctx, 1850.0,
		attribute.String("provider", "openai"),
		attribute.String("model", "gpt-5.4"),
		attribute.String("inference_tier", "cloud_bifrost"),
		attribute.Bool("streaming", true),
		attribute.String("outcome", "ok"),
	)
	inst.LLMTTFT.Record(ctx, 320.0,
		attribute.String("provider", "openai"),
		attribute.String("model", "gpt-5.4"),
		attribute.String("inference_tier", "cloud_bifrost"),
		attribute.Bool("streaming", true),
	)

	assertNoForbiddenAttrsInResourceMetrics(t, reader)
	metrics := collectMetricsByName(t, reader)

	gotTokens := make(map[string]int64)
	for _, dp := range metrics[MetricLLMTokens].Data.(metricdata.Sum[int64]).DataPoints {
		k, _ := dp.Attributes.Value("token_kind")
		gotTokens[k.AsString()] = dp.Value
	}
	for kind, want := range tokenSamples {
		if gotTokens[kind] != want {
			t.Errorf("token_kind=%q got %d, want %d", kind, gotTokens[kind], want)
		}
	}
	if metrics[MetricLLMInferenceDuration].Data.(metricdata.Histogram[float64]).DataPoints[0].Sum != 1850.0 {
		t.Errorf("unexpected inference duration sum")
	}
	if metrics[MetricLLMTTFT].Data.(metricdata.Histogram[float64]).DataPoints[0].Sum != 320.0 {
		t.Errorf("unexpected TTFT sum")
	}
}

func TestCR038_AC4_UsageTimePipelineToolsAndSessions(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	inst, err := NewInstruments(mp.Meter(InstrumentationName))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()

	inst.RuntimeRunDuration.Record(ctx, 14.2,
		attribute.String("runtime_target", "cloud"),
		attribute.String("trigger_kind", "interactive"),
		attribute.String("outcome", "done"),
	)
	inst.RuntimeComputeSeconds.Add(ctx, 14.2,
		attribute.String("runtime_target", "cloud"),
		attribute.String("trigger_kind", "interactive"),
		attribute.String("outcome", "done"),
	)
	for _, stage := range []string{"pre_ai", "context_assembly", "inference", "tool_dispatch", "compaction", "reflection"} {
		inst.PipelineStageDuration.Record(ctx, 25.0,
			attribute.String("stage", stage),
			attribute.String("outcome", "ok"),
		)
	}
	for _, tk := range []string{"builtin", "mcp", "plugin", "skill", "computer_use"} {
		inst.ToolDuration.Record(ctx, 42.0,
			attribute.String("tool_kind", tk),
			attribute.String("outcome", "ok"),
		)
	}
	inst.SessionsActive.Add(ctx, 1, attribute.String("endpoint_kind", "web"))
	inst.SessionsActive.Add(ctx, 1, attribute.String("endpoint_kind", "web"))
	inst.SessionsActive.Add(ctx, -1, attribute.String("endpoint_kind", "web"))
	inst.SessionsDuration.Record(ctx, 315.5,
		attribute.String("endpoint_kind", "web"),
		attribute.String("outcome", "normal"),
	)

	assertNoForbiddenAttrsInResourceMetrics(t, reader)
	metrics := collectMetricsByName(t, reader)

	compSum := metrics[MetricRuntimeComputeSeconds].Data.(metricdata.Sum[float64])
	if len(compSum.DataPoints) != 1 || compSum.DataPoints[0].Value != 14.2 {
		t.Fatalf("%s unexpected: %+v", MetricRuntimeComputeSeconds, compSum.DataPoints)
	}
	sessActive := metrics[MetricSessionsActive].Data.(metricdata.Sum[int64])
	if len(sessActive.DataPoints) != 1 || sessActive.DataPoints[0].Value != 1 {
		t.Fatalf("%s active sessions = %+v, want 1", MetricSessionsActive, sessActive.DataPoints)
	}
	if len(metrics[MetricPipelineStageDuration].Data.(metricdata.Histogram[float64]).DataPoints) != 6 {
		t.Fatalf("expected 6 pipeline stages")
	}
	if len(metrics[MetricToolDuration].Data.(metricdata.Histogram[float64]).DataPoints) != 5 {
		t.Fatalf("expected 5 tool_kind datapoints")
	}
}

func TestCR038_AC5_OperationalDebuggingAndZeroForbiddenIDs(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	defer func() { _ = mp.Shutdown(context.Background()) }()

	inst, err := NewInstruments(mp.Meter(InstrumentationName))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}
	ctx := context.Background()

	poisonAttrs := []attribute.KeyValue{
		attribute.String("account_id", "acct_01H"),
		attribute.String("user_id", "usr_01H"),
		attribute.String("org_id", "org_01H"),
		attribute.String("bot_id", "bot_01H"),
		attribute.String("run_id", "run_01H"),
		attribute.String("task_id", "task_01H"),
		attribute.String("device_id", "dev_01H"),
		attribute.String("key_id", "key_01H"),
		attribute.String("email", "owner@acme.test"),
		attribute.String("user_email", "owner@acme.test"),
		attribute.String("raw_path", "/api/v1/bots/bot_01H/runs/run_01H"),
		attribute.String("url_path", "/api/v1/bots/bot_01H"),
		attribute.String("request_uri", "/api/v1/bots/bot_01H?token=secret"),
		attribute.String("url_full", "https://hugo.localtest.me/api/v1/bots/bot_01H"),
	}

	inst.QuotaChecks.Add(ctx, 1, append([]attribute.KeyValue{
		attribute.String("limit_kind", "org_budget"),
		attribute.String("action", "hard_stop"),
	}, poisonAttrs...)...)
	inst.AuthDecisions.Add(ctx, 1, append([]attribute.KeyValue{
		attribute.String("flow", "casbin_authz"),
		attribute.String("outcome", "deny"),
	}, poisonAttrs...)...)
	inst.WorkerJobs.Add(ctx, 1, append([]attribute.KeyValue{
		attribute.String("worker_kind", "cloud_scheduler"),
		attribute.String("outcome", "ok"),
	}, poisonAttrs...)...)
	inst.WorkerJobDuration.Record(ctx, 88.0, append([]attribute.KeyValue{
		attribute.String("worker_kind", "cloud_scheduler"),
		attribute.String("outcome", "ok"),
	}, poisonAttrs...)...)
	inst.RuntimeErrors.Add(ctx, 1, append([]attribute.KeyValue{
		attribute.String("component", "db"),
		attribute.String("error_kind", "timeout"),
	}, poisonAttrs...)...)
	inst.RuntimeComputeSeconds.Add(ctx, 5.5, append([]attribute.KeyValue{
		attribute.String("runtime_target", "cloud"),
		attribute.String("trigger_kind", "scheduled"),
		attribute.String("outcome", "done"),
	}, poisonAttrs...)...)
	inst.SessionsActive.Add(ctx, 1, append([]attribute.KeyValue{
		attribute.String("endpoint_kind", "hugod"),
	}, poisonAttrs...)...)

	// Must strip 100% of forbidden ID/PII attributes across every instrument wrapper type!
	assertNoForbiddenAttrsInResourceMetrics(t, reader)

	metrics := collectMetricsByName(t, reader)
	for _, name := range []string{
		MetricQuotaChecks,
		MetricAuthDecisions,
		MetricWorkerJobs,
		MetricWorkerJobDuration,
		MetricRuntimeErrors,
		MetricRuntimeComputeSeconds,
		MetricSessionsActive,
	} {
		if _, ok := metrics[name]; !ok {
			t.Errorf("expected metric %q to be collected", name)
		}
	}
}
