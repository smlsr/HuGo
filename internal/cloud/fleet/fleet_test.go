package fleet_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testRefVersion = "0.1.0.184.9d6463c87"
	testRefShort   = "9d6463c87"
	testRefHash    = "9d6463c87ba2689428e5228e939e458c44136826"
)

func testBuildIdentity() fleet.BuildIdentity {
	return fleet.BuildIdentity{
		Service:     fleet.ServiceCloudAPI,
		Version:     testRefVersion,
		BaseVersion: "0.1.0",
		Build:       "184",
		Hash:        testRefHash,
		ShortHash:   testRefShort,
		BuildDate:   "2026-12-11T17:00:00Z",
		GoVersion:   "go1.26.12",
		StartedAt:   time.Date(2026, 12, 11, 17, 5, 0, 0, time.UTC),
	}
}

func startFakeHealthServer(t *testing.T, fn http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(fn)
	t.Cleanup(srv.Close)
	return srv
}

func writeHealthyJSON(w http.ResponseWriter, svc, version, shortHash, runtimeLabel string) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Hugo-Version", version)
	w.Header().Set("X-Hugo-Commit", shortHash)
	w.Header().Set("Cache-Control", "no-store")
	payload := map[string]any{
		"status":      "ok",
		"service":     svc,
		"version":     version,
		"baseVersion": "0.1.0",
		"build":       "184",
		"hash":        testRefHash,
		"shortHash":   shortHash,
		"buildDate":   "2026-12-11T17:00:00Z",
		"startedAt":   "2026-12-11T17:05:00Z",
		"uptimeSec":   "120",
	}
	if strings.HasPrefix(runtimeLabel, "nginx") {
		payload["runtime"] = runtimeLabel
	} else {
		payload["go"] = runtimeLabel
	}
	_ = json.NewEncoder(w).Encode(payload)
}

func newTestAppWithFleet(
	t *testing.T,
	prober *fleet.Prober,
	publicDetail bool,
	isAdmin func(*http.Request) bool,
	clk *fakes.FakeClock,
	trustedProxies []*net.IPNet,
) *app.App {
	t.Helper()
	handler := fleet.NewHandler(fleet.HandlerConfig{
		Prober:         prober,
		PublicDetail:   publicDetail,
		IsAdmin:        isAdmin,
		Clock:          clk,
		TrustedProxies: trustedProxies,
	})
	a, err := app.New(
		context.Background(),
		app.Config{
			Role:               app.RoleAPI,
			ServiceName:        fleet.ServiceCloudAPI,
			Env:                "local",
			HealthPublicDetail: publicDetail,
			OTLPEndpoint:       "http://127.0.0.1:1",
		},
		app.WithClock(clk),
		app.WithRegistrations(func(a *app.App) {
			a.Server = fleet.WrapServer(a.Server, handler)
		}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() {
		_ = a.Close(context.Background())
	})
	return a
}

// waitForWaiters blocks until want callers are waiting on prober's in-flight probe.
func waitForWaiters(t *testing.T, prober *fleet.Prober, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for prober.InflightWaiters() != want {
		if time.Now().After(deadline) {
			t.Fatalf("in-flight waiters = %d, want %d", prober.InflightWaiters(), want)
		}
		runtime.Gosched()
	}
}

func TestAC1_AllServicesOneBuildAligned(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))

	peerServices := []struct {
		name    string
		runtime string
	}{
		{fleet.ServiceCloudHub, "go1.26.12"},
		{fleet.ServiceCloudScheduler, "go1.26.12"},
		{fleet.ServiceCloudWorker, "go1.26.12"},
		{fleet.ServiceWeb, "nginx/1.27.5"},
		{fleet.ServiceBifrost, "go1.26.12"},
		{fleet.ServiceOTelCollector, "go1.26.12"},
		{fleet.ServiceFakes, "go1.26.12"},
	}

	var peerHits atomic.Int64
	endpoints := make(map[string]string, len(peerServices)+1)
	endpoints[fleet.ServiceCloudAPI] = "http://hugo-cloud-api:8080"

	for _, ps := range peerServices {
		svcName := ps.name
		rt := ps.runtime
		srv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/healthz" {
				http.NotFound(w, r)
				return
			}
			peerHits.Add(1)
			writeHealthyJSON(w, svcName, testRefVersion, testRefShort, rt)
		})
		endpoints[svcName] = srv.URL
	}

	rawEndpoints, err := json.Marshal(endpoints)
	if err != nil {
		t.Fatalf("marshal endpoints: %v", err)
	}

	reg, err := fleet.NewRegistry(fleet.RegistryConfig{
		Env:          "local",
		SelfService:  fleet.ServiceCloudAPI,
		EndpointsRaw: string(rawEndpoints),
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	prober := fleet.NewProber(
		reg,
		fleet.WithClock(clk),
		fleet.WithBuildIdentity(testBuildIdentity()),
		fleet.WithSchemaVersionProvider(func(context.Context) (string, error) {
			return "0008", nil
		}),
	)
	a := newTestAppWithFleet(t, prober, true, nil, clk, nil)

	// Plain GET /api/v1/healthz must return self-only FleetReport without probing peers.
	selfReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	selfReq.RemoteAddr = "198.51.100.10:12345"
	selfRec := httptest.NewRecorder()
	a.Router.ServeHTTP(selfRec, selfReq)

	if selfRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/healthz status = %d, want 200; body=%s", selfRec.Code, selfRec.Body.String())
	}
	if peerHits.Load() != 0 {
		t.Fatalf("plain GET /api/v1/healthz made %d peer probes, want 0", peerHits.Load())
	}
	if got := selfRec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := selfRec.Header().Get("X-Hugo-Version"); got == "" {
		t.Fatalf("X-Hugo-Version header missing")
	}
	if got := selfRec.Header().Get("X-Hugo-Commit"); got == "" {
		t.Fatalf("X-Hugo-Commit header missing")
	}

	var selfReport gen.FleetReport
	if err := json.Unmarshal(selfRec.Body.Bytes(), &selfReport); err != nil {
		t.Fatalf("unmarshal self FleetReport: %v", err)
	}
	if selfReport.TotalServices != 1 || selfReport.UpServices != 1 || selfReport.MatchedServices != 1 {
		t.Fatalf("self report counts = (%d,%d,%d), want (1,1,1)", selfReport.TotalServices, selfReport.UpServices, selfReport.MatchedServices)
	}
	if !selfReport.AllUp || !selfReport.AllVersionMatch || selfReport.Status != fleet.StatusOK {
		t.Fatalf("self report rollup unexpected: %+v", selfReport)
	}

	// GET /api/v1/healthz?all=true probes every registered fleet service concurrently.
	for _, query := range []string{"?all=true", "?all=1"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz"+query, nil)
		req.RemoteAddr = "198.51.100.10:12345"
		rec := httptest.NewRecorder()
		a.Router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("GET /api/v1/healthz%s status = %d, want 200; body=%s", query, rec.Code, rec.Body.String())
		}

		var report gen.FleetReport
		if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
			t.Fatalf("unmarshal fleet report: %v", err)
		}
		if report.Status != fleet.StatusOK || !report.AllUp || !report.AllVersionMatch {
			t.Fatalf("expected allUp & allVersionMatch true, got status=%q allUp=%v allVersionMatch=%v",
				report.Status, report.AllUp, report.AllVersionMatch)
		}
		if report.TotalServices != 8 || report.UpServices != 8 || report.MatchedServices != 8 {
			t.Fatalf("counts = (%d,%d,%d), want (8,8,8)", report.TotalServices, report.UpServices, report.MatchedServices)
		}
		if report.SchemaVersion == nil || *report.SchemaVersion != "0008" {
			t.Fatalf("schemaVersion = %v, want 0008", report.SchemaVersion)
		}

		wantOrder := []string{
			fleet.ServiceCloudAPI,
			fleet.ServiceCloudHub,
			fleet.ServiceCloudScheduler,
			fleet.ServiceCloudWorker,
			fleet.ServiceWeb,
			fleet.ServiceBifrost,
			fleet.ServiceOTelCollector,
			fleet.ServiceFakes,
		}
		for i, wantSvc := range wantOrder {
			row := report.Services[i]
			if row.Service != wantSvc {
				t.Errorf("services[%d].service = %q, want %q", i, row.Service, wantSvc)
			}
			if len(strings.Split(row.Version, ".")) != 5 {
				t.Errorf("services[%d] (%s) version %q is not 5-part", i, row.Service, row.Version)
			}
			if !row.VersionMatch || row.Status != fleet.StatusOK {
				t.Errorf("services[%d] (%s) status=%q match=%v, want ok/true", i, row.Service, row.Status, row.VersionMatch)
			}
			if row.Service == fleet.ServiceWeb && (row.Go == nil || *row.Go != "nginx/1.27.5") {
				t.Errorf("hugo-web runtime not mapped to go field: %v", row.Go)
			}
		}
	}

	// Second query (?all=1) hit the 5s cache, so total peer probes stay at 7.
	if peerHits.Load() != 7 {
		t.Fatalf("expected 7 peer hits (cached across ?all=true and ?all=1), got %d", peerHits.Load())
	}
}

func TestAC2_WorkerStoppedDegradedStillHTTP200(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))

	okSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeHealthyJSON(w, "peer", testRefVersion, testRefShort, "go1.26.12")
	})
	// Start and immediately close a server to simulate a stopped hugo-cloud-worker.
	stoppedWorker := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	stoppedWorkerURL := stoppedWorker.URL
	stoppedWorker.Close()

	// Optional otel returns 503 -> must be omitted, not cause failure on its own.
	downOtel := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	reg, err := fleet.NewRegistry(fleet.RegistryConfig{
		Env:         "local",
		SelfService: fleet.ServiceCloudAPI,
		EndpointOverrides: map[string]string{
			fleet.ServiceCloudHub:       okSrv.URL,
			fleet.ServiceCloudScheduler: okSrv.URL,
			fleet.ServiceCloudWorker:    stoppedWorkerURL,
			fleet.ServiceWeb:            okSrv.URL,
			fleet.ServiceBifrost:        okSrv.URL,
			fleet.ServiceOTelCollector:  downOtel.URL,
			fleet.ServiceFakes:          "", // optional unconfigured -> omitted
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	prober := fleet.NewProber(
		reg,
		fleet.WithClock(clk),
		fleet.WithBuildIdentity(testBuildIdentity()),
	)
	a := newTestAppWithFleet(t, prober, true, nil, clk, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil)
	req.RemoteAddr = "198.51.100.20:5000"
	rec := httptest.NewRecorder()
	a.Router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 even when degraded; body=%s", rec.Code, rec.Body.String())
	}

	var report gen.FleetReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if report.Status != fleet.StatusDegraded {
		t.Fatalf("status = %q, want %q", report.Status, fleet.StatusDegraded)
	}
	if report.AllUp {
		t.Fatalf("allUp = true, want false")
	}
	if report.AllVersionMatch {
		t.Fatalf("allVersionMatch = true, want false")
	}
	// 6 required services remain; both optional services (down otel + empty fakes) are omitted.
	if report.TotalServices != 6 || report.UpServices != 5 || report.MatchedServices != 5 {
		t.Fatalf("counts = (%d,%d,%d), want (6,5,5)", report.TotalServices, report.UpServices, report.MatchedServices)
	}

	var workerRow *gen.FleetServiceRow
	for i := range report.Services {
		s := report.Services[i]
		if s.Service == fleet.ServiceOTelCollector || s.Service == fleet.ServiceFakes {
			t.Fatalf("optional failed/unconfigured target %q must be omitted", s.Service)
		}
		if s.Service == fleet.ServiceCloudWorker {
			workerRow = &report.Services[i]
		}
	}
	if workerRow == nil {
		t.Fatalf("missing hugo-cloud-worker row")
	}
	if workerRow.Status != fleet.StatusDown || workerRow.Version != fleet.VersionUnreachable || workerRow.VersionMatch {
		t.Fatalf("worker row = %+v, want status=down version=unreachable versionMatch=false", *workerRow)
	}

	// Drift case: all services UP, one service runs an older commit hash.
	driftedSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeHealthyJSON(w, fleet.ServiceBifrost, "0.1.0.183.1a2b3c4d5", "1a2b3c4d5", "go1.26.12")
	})
	driftReg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceBifrost, Program: "AI", Module: "GATEWAY", Kind: fleet.KindEngine, Endpoint: driftedSrv.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	driftProber := fleet.NewProber(driftReg, fleet.WithClock(clk), fleet.WithBuildIdentity(testBuildIdentity()))
	driftReport, err := driftProber.ProbeAll(context.Background())
	if err != nil {
		t.Fatalf("drift ProbeAll: %v", err)
	}
	if !driftReport.AllUp || driftReport.AllVersionMatch || driftReport.MatchedServices != 1 {
		t.Fatalf("drift report = allUp:%v allVersionMatch:%v matched:%d, want true/false/1",
			driftReport.AllUp, driftReport.AllVersionMatch, driftReport.MatchedServices)
	}

	// Total prober failure -> HTTP 503 FLEET_UNAVAILABLE.
	unavailApp := newTestAppWithFleet(t, fleet.NewUnavailableProber(fleet.ErrInvalidFleetEndpoints), false, nil, clk, nil)
	uReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil)
	uReq.RemoteAddr = "198.51.100.21:5000"
	uRec := httptest.NewRecorder()
	unavailApp.Router.ServeHTTP(uRec, uReq)

	if uRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable status = %d, want 503", uRec.Code)
	}
	var prob httpx.Problem
	if err := json.Unmarshal(uRec.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal 503 problem: %v", err)
	}
	if prob.Code != fleet.CodeFleetUnavailable || prob.Status != http.StatusServiceUnavailable {
		t.Fatalf("503 problem = %+v, want code=%s status=503", prob, fleet.CodeFleetUnavailable)
	}
}

func TestAC3_RateLimit61stAnonymousCallReturns429WithRetryAfter(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))

	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	prober := fleet.NewProber(reg, fleet.WithClock(clk), fleet.WithBuildIdentity(testBuildIdentity()))
	a := newTestAppWithFleet(t, prober, false, nil, clk, nil)

	const clientIP = "203.0.113.10:44321"
	for i := 1; i <= 60; i++ {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
		req.RemoteAddr = clientIP
		rec := httptest.NewRecorder()
		a.Router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("call %d status = %d, want 200", i, rec.Code)
		}
		if got := rec.Header().Get(httpx.HeaderRateLimitRemaining); got == "" {
			t.Fatalf("call %d missing %s header", i, httpx.HeaderRateLimitRemaining)
		}
	}

	// 61st call within the same minute must receive 429 RATE_LIMITED with Retry-After.
	req61 := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	req61.RemoteAddr = clientIP
	rec61 := httptest.NewRecorder()
	a.Router.ServeHTTP(rec61, req61)

	if rec61.Code != http.StatusTooManyRequests {
		t.Fatalf("61st call status = %d, want 429", rec61.Code)
	}
	if ct := rec61.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Fatalf("429 Content-Type = %q, want %q", ct, httpx.ContentTypeProblemJSON)
	}
	if ra := rec61.Header().Get(httpx.HeaderRetryAfter); ra == "" || ra == "0" {
		t.Fatalf("429 Retry-After = %q, want positive integer seconds", ra)
	}
	if rem := rec61.Header().Get(httpx.HeaderRateLimitRemaining); rem != "0" {
		t.Fatalf("429 X-RateLimit-Remaining = %q, want 0", rem)
	}
	if cc := rec61.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("429 Cache-Control = %q, want no-store", cc)
	}

	var prob httpx.Problem
	if err := json.Unmarshal(rec61.Body.Bytes(), &prob); err != nil {
		t.Fatalf("unmarshal 429 problem: %v", err)
	}
	if prob.Code != httpx.CodeRateLimited || prob.Status != http.StatusTooManyRequests {
		t.Fatalf("429 problem = %+v, want code=%s status=429", prob, httpx.CodeRateLimited)
	}

	// Spoofing X-Forwarded-For from the same untrusted RemoteAddr must NOT bypass the rate limit.
	spoofReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	spoofReq.RemoteAddr = clientIP
	spoofReq.Header.Set("X-Forwarded-For", "198.51.100.99")
	spoofRec := httptest.NewRecorder()
	a.Router.ServeHTTP(spoofRec, spoofReq)
	if spoofRec.Code != http.StatusTooManyRequests {
		t.Fatalf("spoofed XFF status = %d, want 429", spoofRec.Code)
	}

	// A different IP has its own independent bucket.
	otherReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	otherReq.RemoteAddr = "203.0.113.11:10001"
	otherRec := httptest.NewRecorder()
	a.Router.ServeHTTP(otherRec, otherReq)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("other IP status = %d, want 200", otherRec.Code)
	}

	// Advancing fake clock refills tokens cleanly.
	clk.Advance(2 * time.Second)
	afterReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	afterReq.RemoteAddr = clientIP
	afterRec := httptest.NewRecorder()
	a.Router.ServeHTTP(afterRec, afterReq)
	if afterRec.Code != http.StatusOK {
		t.Fatalf("after token refill status = %d, want 200", afterRec.Code)
	}

	// Verify TrustedProxies selects rightmost untrusted XFF IP (immune to client-prepended spoofing).
	_, proxyNet, err := net.ParseCIDR("172.18.0.0/16")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	proxiedHandler := fleet.NewHandler(fleet.HandlerConfig{
		Prober:              prober,
		Clock:               clk,
		RateLimitRequests:   1,
		RateLimitWindow:     time.Minute,
		MaxRateLimitBuckets: 4,
		TrustedProxies:      []*net.IPNet{proxyNet},
	})
	pReq1 := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	pReq1.RemoteAddr = "172.18.0.2:41234"
	pReq1.Header.Set("X-Forwarded-For", "1.1.1.1, 203.0.113.77")
	pRec1 := httptest.NewRecorder()
	proxiedHandler.GetFleetHealth(pRec1, pReq1, gen.GetFleetHealthParams{})
	if pRec1.Code != http.StatusOK {
		t.Fatalf("proxied req1 status = %d, want 200", pRec1.Code)
	}
	// Client changes prepended spoofed IP ("2.2.2.2") while rightmost real client IP remains 203.0.113.77 -> 429.
	pReq2 := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
	pReq2.RemoteAddr = "172.18.0.2:41235"
	pReq2.Header.Set("X-Forwarded-For", "2.2.2.2, 203.0.113.77")
	pRec2 := httptest.NewRecorder()
	proxiedHandler.GetFleetHealth(pRec2, pReq2, gen.GetFleetHealthParams{})
	if pRec2.Code != http.StatusTooManyRequests {
		t.Fatalf("proxied req2 with changed spoof prefix status = %d, want 429", pRec2.Code)
	}
}

func TestAC4_OpenAPIContractAndRealResponses(t *testing.T) {
	doc, err := gen.GetSwagger()
	if err != nil {
		t.Fatalf("gen.GetSwagger: %v", err)
	}
	doc.Servers = nil

	pathItem := doc.Paths.Find("/api/v1/healthz")
	if pathItem == nil || pathItem.Get == nil {
		t.Fatalf("GET /api/v1/healthz missing from OpenAPI spec")
	}
	if got, _ := pathItem.Get.Extensions["x-status"].(string); got != "implemented" {
		t.Fatalf("getFleetHealth x-status = %q, want %q", got, "implemented")
	}
	if pathItem.Get.Security == nil || len(*pathItem.Get.Security) != 0 {
		t.Fatalf("getFleetHealth must declare public security: []")
	}
	if reason, _ := pathItem.Get.Extensions["x-public-reason"].(string); strings.TrimSpace(reason) == "" {
		t.Fatalf("getFleetHealth missing x-public-reason")
	}

	planned, err := gen.PlannedOperations()
	if err != nil {
		t.Fatalf("gen.PlannedOperations: %v", err)
	}
	if _, stillPlanned := planned[gen.OperationKey{Method: http.MethodGet, Path: "/api/v1/healthz"}]; stillPlanned {
		t.Fatalf("GET /api/v1/healthz must not appear in PlannedOperations once implemented")
	}

	route := &routers.Route{
		Spec:      doc,
		Path:      "/api/v1/healthz",
		PathItem:  pathItem,
		Method:    http.MethodGet,
		Operation: pathItem.Get,
	}

	validateExchange := func(name string, req *http.Request, rec *httptest.ResponseRecorder) {
		t.Helper()
		reqVal := &openapi3filter.RequestValidationInput{
			Request:    req,
			PathParams: map[string]string{},
			Route:      route,
			Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
		}
		if err := openapi3filter.ValidateRequest(context.Background(), reqVal); err != nil {
			t.Fatalf("%s: ValidateRequest failed: %v", name, err)
		}
		respVal := &openapi3filter.ResponseValidationInput{
			RequestValidationInput: reqVal,
			Status:                 rec.Code,
			Header:                 rec.Header().Clone(),
			Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
		}
		if err := openapi3filter.ValidateResponse(context.Background(), respVal); err != nil {
			t.Fatalf("%s: ValidateResponse (%d) failed: %v\nbody=%s", name, rec.Code, err, rec.Body.String())
		}
	}

	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))
	peerSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeHealthyJSON(w, fleet.ServiceCloudWorker, testRefVersion, testRefShort, "go1.26.12")
	})
	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudWorker, Program: "Platform", Module: "WORKER", Kind: fleet.KindWorker, Endpoint: peerSrv.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	prober := fleet.NewProber(reg, fleet.WithClock(clk), fleet.WithBuildIdentity(testBuildIdentity()))
	h := fleet.NewHandler(fleet.HandlerConfig{
		Prober:            prober,
		PublicDetail:      false,
		Clock:             clk,
		RateLimitRequests: 2,
		RateLimitWindow:   time.Minute,
	})
	a, err := app.New(
		context.Background(),
		app.Config{Role: app.RoleAPI, Env: "local", OTLPEndpoint: "http://127.0.0.1:1"},
		app.WithClock(clk),
		app.WithRegistrations(func(a *app.App) {
			a.Server = fleet.WrapServer(a.Server, h)
		}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	// 200 plain /api/v1/healthz
	reqSelf := httptest.NewRequest(http.MethodGet, "http://api.hugo.test/api/v1/healthz", nil)
	reqSelf.RemoteAddr = "198.51.100.30:1000"
	recSelf := httptest.NewRecorder()
	a.Router.ServeHTTP(recSelf, reqSelf)
	if recSelf.Code != http.StatusOK {
		t.Fatalf("plain status = %d, want 200", recSelf.Code)
	}
	validateExchange("200-self", reqSelf, recSelf)

	// 200 ?all=true
	reqAll := httptest.NewRequest(http.MethodGet, "http://api.hugo.test/api/v1/healthz?all=true", nil)
	reqAll.RemoteAddr = "198.51.100.30:1001"
	recAll := httptest.NewRecorder()
	a.Router.ServeHTTP(recAll, reqAll)
	if recAll.Code != http.StatusOK {
		t.Fatalf("all=true status = %d, want 200", recAll.Code)
	}
	validateExchange("200-all", reqAll, recAll)

	// 429 RATE_LIMITED (3rd call exceeds limit of 2)
	req429 := httptest.NewRequest(http.MethodGet, "http://api.hugo.test/api/v1/healthz?all=true", nil)
	req429.RemoteAddr = "198.51.100.30:1002"
	rec429 := httptest.NewRecorder()
	a.Router.ServeHTTP(rec429, req429)
	if rec429.Code != http.StatusTooManyRequests {
		t.Fatalf("rate-limited status = %d, want 429", rec429.Code)
	}
	validateExchange("429-rate-limited", req429, rec429)

	// 503 FLEET_UNAVAILABLE
	uApp := newTestAppWithFleet(t, fleet.NewUnavailableProber(errors.New("broken")), false, nil, clk, nil)
	req503 := httptest.NewRequest(http.MethodGet, "http://api.hugo.test/api/v1/healthz?all=true", nil)
	req503.RemoteAddr = "198.51.100.31:1000"
	rec503 := httptest.NewRecorder()
	uApp.Router.ServeHTTP(rec503, req503)
	if rec503.Code != http.StatusServiceUnavailable {
		t.Fatalf("unavailable status = %d, want 503", rec503.Code)
	}
	validateExchange("503-unavailable", req503, rec503)
}

func TestAC5_OTelFleetVersionMatchMetricRecorded(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))

	alignedSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeHealthyJSON(w, fleet.ServiceCloudHub, testRefVersion, testRefShort, "go1.26.12")
	})
	driftedSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		writeHealthyJSON(w, fleet.ServiceBifrost, "0.1.0.180.deadbeef0", "deadbeef0", "go1.26.12")
	})
	downSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})

	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudHub, Program: "Platform", Module: "TUNNEL", Kind: fleet.KindWorker, Endpoint: alignedSrv.URL},
		{Service: fleet.ServiceBifrost, Program: "AI", Module: "GATEWAY", Kind: fleet.KindEngine, Endpoint: driftedSrv.URL},
		{Service: fleet.ServiceCloudWorker, Program: "Platform", Module: "WORKER", Kind: fleet.KindWorker, Endpoint: downSrv.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	var logBuf syncBuffer
	var inUpgrade atomic.Bool
	inUpgrade.Store(true)

	a, err := app.New(
		context.Background(),
		app.Config{
			Role:         app.RoleAPI,
			ServiceName:  fleet.ServiceCloudAPI,
			Env:          "local",
			OTLPEndpoint: "http://127.0.0.1:1",
		},
		app.WithClock(clk),
		app.WithTelemetryOptions(
			telemetry.WithMetricReader(reader),
			telemetry.WithSpanExporter(tracetest.NewInMemoryExporter()),
			telemetry.WithLogExporter(&discardLogExporter{}),
			telemetry.WithLogWriter(&logBuf),
		),
		app.WithRegistrations(func(a *app.App) {
			prober := fleet.NewProber(
				reg,
				fleet.WithClock(a.Clock),
				fleet.WithBuildIdentity(testBuildIdentity()),
				fleet.WithVersionMatchGauge(a.Telemetry.Instruments.FleetVersionMatch),
				fleet.WithMetricFlusher(a.Telemetry.MeterProvider),
				fleet.WithUpgradeWindow(inUpgrade.Load),
				fleet.WithLogger(a.Logger),
			)
			a.AddCloser(prober.Close)
			a.Server = fleet.WrapServer(a.Server, fleet.NewHandler(fleet.HandlerConfig{
				Prober:       prober,
				PublicDetail: true,
				Clock:        a.Clock,
			}))
		}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })

	srv := httptest.NewServer(a.Router)
	t.Cleanup(srv.Close)

	resp, err := srv.Client().Get(srv.URL + "/api/v1/healthz?all=true")
	if err != nil {
		t.Fatalf("GET /api/v1/healthz?all=true: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/healthz?all=true status = %d, want 200", resp.StatusCode)
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	if v, ok := rm.Resource.Set().Value("service.version"); !ok || v.AsString() != buildinfo.FullVersion() {
		t.Fatalf("resource service.version = %q (present=%v), want %q", v.AsString(), ok, buildinfo.FullVersion())
	}
	if v, ok := rm.Resource.Set().Value("service.name"); !ok || v.AsString() != fleet.ServiceCloudAPI {
		t.Fatalf("resource service.name = %q (present=%v), want %q", v.AsString(), ok, fleet.ServiceCloudAPI)
	}

	forbiddenIDs := map[string]bool{
		"account_id": true, "user_id": true, "bot_id": true,
		"run_id": true, "conversation_id": true, "device_id": true,
	}

	seen := make(map[string]int64)
	upgradeSeen := make(map[string]string)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricFleetVersionMatch {
				continue
			}
			if m.Unit != "1" {
				t.Fatalf("metric unit = %q, want 1", m.Unit)
			}
			g, ok := m.Data.(metricdata.Gauge[int64])
			if !ok {
				t.Fatalf("metric data type = %T, want Gauge[int64]", m.Data)
			}
			for _, dp := range g.DataPoints {
				var svc, upg string
				iter := dp.Attributes.Iter()
				for iter.Next() {
					kv := iter.Attribute()
					k := string(kv.Key)
					if forbiddenIDs[k] {
						t.Fatalf("forbidden entity ID attribute %q on %s", k, telemetry.MetricFleetVersionMatch)
					}
					switch k {
					case "service":
						svc = kv.Value.AsString()
					case "upgrade_window":
						upg = kv.Value.AsString()
					default:
						t.Fatalf("unexpected attribute %q on %s", k, telemetry.MetricFleetVersionMatch)
					}
				}
				seen[svc] = dp.Value
				upgradeSeen[svc] = upg
			}
		}
	}

	wantVals := map[string]int64{
		fleet.ServiceCloudAPI:    1,
		fleet.ServiceCloudHub:    1,
		fleet.ServiceBifrost:     0,
		fleet.ServiceCloudWorker: 0,
	}
	for svc, want := range wantVals {
		got, ok := seen[svc]
		if !ok {
			t.Fatalf("missing %s datapoint for service %q", telemetry.MetricFleetVersionMatch, svc)
		}
		if got != want {
			t.Errorf("%s{service=%q} = %d, want %d", telemetry.MetricFleetVersionMatch, svc, got, want)
		}
		if upgradeSeen[svc] != "true" {
			t.Errorf("%s{service=%q} upgrade_window = %q, want true during an upgrade window", telemetry.MetricFleetVersionMatch, svc, upgradeSeen[svc])
		}
	}

	var fleetLine map[string]any
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(line), &m) == nil && m["msg"] == "inf.inf_fleet" {
			fleetLine = m
		}
	}
	if fleetLine == nil {
		t.Fatalf("no inf.inf_fleet log line in:\n%s", logBuf.String())
	}
	for _, k := range []string{"account_id", "bot_id", "run_id", "outcome", "version", "commit", "trace_id", "span_id"} {
		if _, ok := fleetLine[k]; !ok {
			t.Errorf("inf.inf_fleet log line missing key %q", k)
		}
	}
}

// syncBuffer is a goroutine-safe bytes.Buffer for capturing slog output.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type discardLogExporter struct{}

func (*discardLogExporter) Export(context.Context, []sdklog.Record) error { return nil }
func (*discardLogExporter) Shutdown(context.Context) error                { return nil }
func (*discardLogExporter) ForceFlush(context.Context) error              { return nil }

func TestAC6_PublicDetailRedactionCacheSingleflightAndHeartbeats(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))

	// Down service returns body containing an internal URL + bearer token so we test both
	// public_detail=false full redaction AND public_detail=true secret scrubbing.
	leakyDownSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "down",
			"message": "dial https://admin:supersecret@db.internal:5432/prod failed with Bearer tok_secret_1234567890",
		})
	})

	var probeCalls atomic.Int64
	var peerCanceled atomic.Bool
	gate := make(chan struct{})
	firstEntered := make(chan struct{})
	var enterOnce sync.Once
	syncedPeer := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		probeCalls.Add(1)
		enterOnce.Do(func() { close(firstEntered) })
		select {
		case <-gate:
		case <-r.Context().Done():
			peerCanceled.Store(true)
			return
		}
		writeHealthyJSON(w, fleet.ServiceCloudHub, testRefVersion, testRefShort, "go1.26.12")
	})

	hbSrc := fleet.HeartbeatSourceFunc(func(context.Context) ([]fleet.HeartbeatAgent, error) {
		now := clk.Now().UTC()
		return []fleet.HeartbeatAgent{
			{
				Service:   "lab-sip-01.internal",
				Program:   "Clients",
				Module:    "DAEMON",
				Kind:      fleet.KindAgent,
				Version:   testRefVersion,
				ShortHash: testRefShort,
				LastSeen:  now.Add(-15 * time.Second), // fresh (< 60s) -> ok
			},
			{
				Service:   "stale-box-02.internal",
				Program:   "Runner",
				Module:    "BOXD",
				Kind:      fleet.KindAgent,
				Version:   testRefVersion,
				ShortHash: testRefShort,
				LastSeen:  now.Add(-90 * time.Second), // stale (>= 60s) -> down
			},
		}, nil
	})

	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudHub, Program: "Platform", Module: "TUNNEL", Kind: fleet.KindWorker, Endpoint: syncedPeer.URL},
		{Service: fleet.ServiceCloudWorker, Program: "Platform", Module: "WORKER", Kind: fleet.KindWorker, Endpoint: leakyDownSrv.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}

	prober := fleet.NewProber(
		reg,
		fleet.WithClock(clk),
		fleet.WithBuildIdentity(testBuildIdentity()),
		fleet.WithHeartbeatSource(hbSrc),
	)

	// Singleflight: the leader starts the probe, 6 followers join it, then the
	// LEADER's context is canceled. The outbound peer probe is detached from the
	// leader's context, so it keeps running and every follower gets the healthy
	// result from that one probe.
	leaderCtx, cancelLeader := context.WithCancel(context.Background())
	leaderDone := make(chan error, 1)
	go func() {
		_, err := prober.ProbeAll(leaderCtx)
		leaderDone <- err
	}()
	<-firstEntered

	const followers = 6
	results := make(chan *gen.FleetReport, followers)
	errs := make(chan error, followers)
	for i := 0; i < followers; i++ {
		go func() {
			rep, err := prober.ProbeAll(context.Background())
			if err != nil {
				errs <- err
				return
			}
			results <- rep
		}()
	}
	waitForWaiters(t, prober, 1+followers)

	cancelLeader()
	if err := <-leaderDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("leader err = %v, want context.Canceled", err)
	}
	if got := prober.InflightWaiters(); got != followers {
		t.Fatalf("waiters after leader cancel = %d, want %d (flight must survive)", got, followers)
	}
	if peerCanceled.Load() {
		t.Fatal("canceling the leader canceled the outbound peer probe")
	}

	close(gate)
	var firstReport *gen.FleetReport
	for i := 0; i < followers; i++ {
		select {
		case err := <-errs:
			t.Fatalf("follower failed: %v", err)
		case rep := <-results:
			if firstReport == nil {
				firstReport = rep
			}
		}
	}
	if probeCalls.Load() != 1 {
		t.Fatalf("singleflight probeCalls = %d, want 1", probeCalls.Load())
	}
	if peerCanceled.Load() {
		t.Fatal("outbound peer probe was canceled")
	}

	// Heartbeat agents appear in Runnerd and are excluded from Services rollups (D-V6).
	if firstReport.TotalServices != 3 || firstReport.UpServices != 2 || firstReport.MatchedServices != 2 {
		t.Fatalf("services rollup must exclude runnerd; got (%d,%d,%d)",
			firstReport.TotalServices, firstReport.UpServices, firstReport.MatchedServices)
	}
	if len(firstReport.Runnerd) != 2 {
		t.Fatalf("len(runnerd) = %d, want 2", len(firstReport.Runnerd))
	}
	if firstReport.Runnerd[0].Status != fleet.StatusOK || !firstReport.Runnerd[0].VersionMatch {
		t.Fatalf("fresh runnerd[0] = %+v, want ok/true", firstReport.Runnerd[0])
	}
	if firstReport.Runnerd[1].Status != fleet.StatusDown || firstReport.Runnerd[1].VersionMatch {
		t.Fatalf("stale runnerd[1] = %+v, want down/false", firstReport.Runnerd[1])
	}

	// Handler redaction when health.public_detail=false: anonymous gets NO messages or hostnames;
	// admin gets scrubbed detail (zero secrets!) and real runnerd hostnames from the SAME 5s cache.
	isAdmin := func(r *http.Request) bool { return r.Header.Get("X-Test-Admin") == "1" }
	a := newTestAppWithFleet(t, prober, false, isAdmin, clk, nil)

	anonReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil)
	anonReq.RemoteAddr = "198.51.100.40:9000"
	anonRec := httptest.NewRecorder()
	a.Router.ServeHTTP(anonRec, anonReq)
	if anonRec.Code != http.StatusOK {
		t.Fatalf("anon status = %d, want 200", anonRec.Code)
	}
	anonBody := anonRec.Body.String()
	for _, forbidden := range []string{"supersecret", "tok_secret_1234567890", "db.internal", "lab-sip-01.internal", "stale-box-02.internal"} {
		if strings.Contains(anonBody, forbidden) {
			t.Fatalf("anonymous response leaked %q: %s", forbidden, anonBody)
		}
	}
	var anonReport gen.FleetReport
	if err := json.Unmarshal(anonRec.Body.Bytes(), &anonReport); err != nil {
		t.Fatalf("unmarshal anon report: %v", err)
	}
	for _, row := range anonReport.Services {
		if row.Message != nil {
			t.Fatalf("anonymous service %q has non-nil message %q", row.Service, *row.Message)
		}
	}
	if anonReport.Runnerd[0].Service != "agent-1" || anonReport.Runnerd[1].Service != "agent-2" {
		t.Fatalf("anonymous runnerd names = %q, %q; want agent-1, agent-2",
			anonReport.Runnerd[0].Service, anonReport.Runnerd[1].Service)
	}

	// Admin caller gets real runnerd name and scrubbed message (never raw credentials/tokens!).
	adminReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil)
	adminReq.RemoteAddr = "198.51.100.41:9000"
	adminReq.Header.Set("X-Test-Admin", "1")
	adminRec := httptest.NewRecorder()
	a.Router.ServeHTTP(adminRec, adminReq)
	adminBody := adminRec.Body.String()
	for _, secret := range []string{"supersecret", "tok_secret_1234567890"} {
		if strings.Contains(adminBody, secret) {
			t.Fatalf("admin response leaked secret %q: %s", secret, adminBody)
		}
	}
	var adminReport gen.FleetReport
	if err := json.Unmarshal(adminRec.Body.Bytes(), &adminReport); err != nil {
		t.Fatalf("unmarshal admin report: %v", err)
	}
	if adminReport.Runnerd[0].Service != "lab-sip-01.internal" {
		t.Fatalf("admin runnerd[0].Service = %q, want lab-sip-01.internal", adminReport.Runnerd[0].Service)
	}
	var workerMsg *string
	for _, s := range adminReport.Services {
		if s.Service == fleet.ServiceCloudWorker {
			workerMsg = s.Message
		}
	}
	if workerMsg == nil || *workerMsg == "" {
		t.Fatalf("admin caller expected scrubbed error message on down worker")
	}

	// health.public_detail=true: anonymous callers get detail, but embedded URL
	// credentials and bearer tokens are still scrubbed.
	pubApp := newTestAppWithFleet(t, prober, true, nil, clk, nil)
	pubReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil)
	pubReq.RemoteAddr = "198.51.100.42:9000"
	pubRec := httptest.NewRecorder()
	pubApp.Router.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("public_detail=true anon status = %d, want 200", pubRec.Code)
	}
	pubBody := pubRec.Body.String()
	for _, secret := range []string{"supersecret", "tok_secret_1234567890"} {
		if strings.Contains(pubBody, secret) {
			t.Fatalf("public_detail=true anonymous response leaked %q: %s", secret, pubBody)
		}
	}
	var pubReport gen.FleetReport
	if err := json.Unmarshal(pubRec.Body.Bytes(), &pubReport); err != nil {
		t.Fatalf("unmarshal public_detail=true report: %v", err)
	}
	var pubWorkerMsg string
	for _, row := range pubReport.Services {
		if row.Service == fleet.ServiceCloudWorker && row.Message != nil {
			pubWorkerMsg = *row.Message
		}
	}
	if !strings.Contains(pubWorkerMsg, "REDACTED") {
		t.Fatalf("public_detail=true worker message = %q, want scrubbed [REDACTED] detail", pubWorkerMsg)
	}
	if pubReport.Runnerd[0].Service != "lab-sip-01.internal" {
		t.Fatalf("public_detail=true runnerd[0].Service = %q, want real hostname", pubReport.Runnerd[0].Service)
	}

	// Still cached within 5s window -> probeCalls remains 1.
	if probeCalls.Load() != 1 {
		t.Fatalf("cache miss within 5s window: probeCalls = %d, want 1", probeCalls.Load())
	}

	// Advance clock by 5s -> cache expires and next ProbeAll re-probes.
	clk.Advance(fleet.DefaultCacheTTL)
	if _, err := prober.ProbeAll(context.Background()); err != nil {
		t.Fatalf("ProbeAll after TTL: %v", err)
	}
	if probeCalls.Load() != 2 {
		t.Fatalf("expected re-probe after 5s TTL, probeCalls = %d, want 2", probeCalls.Load())
	}

	// Sole caller cancellation must NOT cache the canceled probe result.
	var soleCalls atomic.Int64
	soleStarted := make(chan struct{})
	solePeer := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		n := soleCalls.Add(1)
		if n == 1 {
			close(soleStarted)
			<-r.Context().Done()
			return
		}
		writeHealthyJSON(w, fleet.ServiceCloudHub, testRefVersion, testRefShort, "go1.26.12")
	})
	soleReg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudHub, Program: "Platform", Module: "TUNNEL", Kind: fleet.KindWorker, Endpoint: solePeer.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	soleProber := fleet.NewProber(soleReg, fleet.WithClock(clk), fleet.WithBuildIdentity(testBuildIdentity()))

	cCtx, cCancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() {
		_, err := soleProber.ProbeAll(cCtx)
		doneCh <- err
	}()
	<-soleStarted
	cCancel()
	if err := <-doneCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("sole cancel err = %v, want context.Canceled", err)
	}

	// Subsequent fresh call must re-probe (nothing cached from canceled call) and succeed.
	freshRep, err := soleProber.ProbeAll(context.Background())
	if err != nil {
		t.Fatalf("fresh ProbeAll after cancel: %v", err)
	}
	if !freshRep.AllUp || soleCalls.Load() != 2 {
		t.Fatalf("expected fresh re-probe to succeed (calls=%d, allUp=%v)", soleCalls.Load(), freshRep.AllUp)
	}

	// Per-target timeout marks slow required target down without failing fast peers.
	slowSrv := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(500 * time.Millisecond):
			writeHealthyJSON(w, fleet.ServiceCloudWorker, testRefVersion, testRefShort, "go1.26.12")
		case <-r.Context().Done():
		}
	})
	toReg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudWorker, Program: "Platform", Module: "WORKER", Kind: fleet.KindWorker, Endpoint: slowSrv.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	toProber := fleet.NewProber(
		toReg,
		fleet.WithClock(clk),
		fleet.WithBuildIdentity(testBuildIdentity()),
		fleet.WithProbeTimeout(40*time.Millisecond),
	)
	toRep, err := toProber.ProbeAll(context.Background())
	if err != nil {
		t.Fatalf("timeout ProbeAll: %v", err)
	}
	if toRep.Status != fleet.StatusDegraded || toRep.Services[1].Status != fleet.StatusDown || toRep.Services[1].Version != fleet.VersionUnreachable {
		t.Fatalf("timed out target row unexpected: status=%q row=%+v", toRep.Status, toRep.Services[1])
	}
}

func TestAC7_VersionMatchRollupAndRegistryEdgeCases(t *testing.T) {
	strPtr := func(s string) *string { return &s }

	cases := []struct {
		name     string
		row      gen.FleetServiceRow
		refVer   string
		refShort string
		want     bool
	}{
		{
			name:     "exact_5_part_match",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindWorker, Version: "0.1.0.184.9d6463c87", ShortHash: strPtr("9d6463c87")},
			refVer:   "0.1.0.184.9d6463c87",
			refShort: "9d6463c87",
			want:     true,
		},
		{
			name:     "short_hash_parity_different_build",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindWorker, Version: "0.1.0.183.9d6463c87", ShortHash: strPtr("9d6463c87")},
			refVer:   "0.1.0.184.9d6463c87",
			refShort: "9d6463c87",
			want:     true,
		},
		{
			name:     "different_hash_drift",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindWorker, Version: "0.1.0.184.1a2b3c4d5", ShortHash: strPtr("1a2b3c4d5")},
			refVer:   "0.1.0.184.9d6463c87",
			refShort: "9d6463c87",
			want:     false,
		},
		{
			name:     "never_match_by_dev_shorthash",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindWorker, Version: "0.1.0.1.dev", ShortHash: strPtr("dev")},
			refVer:   "0.1.0.2.dev",
			refShort: "dev",
			want:     false,
		},
		{
			name:     "never_match_literal_dev_version",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindWorker, Version: "dev", ShortHash: strPtr("dev")},
			refVer:   "dev",
			refShort: "dev",
			want:     false,
		},
		{
			name:     "unreachable_never_matches",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindWorker, Version: fleet.VersionUnreachable, ShortHash: strPtr("9d6463c87")},
			refVer:   "0.1.0.184.9d6463c87",
			refShort: "9d6463c87",
			want:     false,
		},
		{
			name:     "dash_shorthash_never_matches",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindWorker, Version: "0.1.0.183.unknown", ShortHash: strPtr("—")},
			refVer:   "0.1.0.184.unknown",
			refShort: "—",
			want:     false,
		},
		{
			name:     "down_status_never_matches",
			row:      gen.FleetServiceRow{Status: "down", Kind: fleet.KindWorker, Version: "0.1.0.184.9d6463c87", ShortHash: strPtr("9d6463c87")},
			refVer:   "0.1.0.184.9d6463c87",
			refShort: "9d6463c87",
			want:     false,
		},
		{
			name:     "corpus_matches_commit_shorthash",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindCorpus, Version: "0.1.0.180.9d6463c87", ShortHash: strPtr("9d6463c87")},
			refVer:   "0.1.0.184.9d6463c87",
			refShort: "9d6463c87",
			want:     true,
		},
		{
			name:     "corpus_never_matches_dev",
			row:      gen.FleetServiceRow{Status: "ok", Kind: fleet.KindCorpus, Version: "0.0.0.0.dev", ShortHash: strPtr("dev")},
			refVer:   "0.0.0.0.dev",
			refShort: "dev",
			want:     false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fleet.VersionMatch(tc.row, tc.refVer, tc.refShort); got != tc.want {
				t.Fatalf("VersionMatch = %v, want %v", got, tc.want)
			}
		})
	}

	// Production omits NonProdOnly hugo-fakes even if overridden in FLEET_ENDPOINTS.
	prodReg, err := fleet.NewRegistry(fleet.RegistryConfig{
		Env:          "prod",
		EndpointsRaw: `{"hugo-fakes":"http://hugo-fakes:8080","hugo-otel-collector":""}`,
	})
	if err != nil {
		t.Fatalf("prod NewRegistry: %v", err)
	}
	for _, tgt := range prodReg.Targets() {
		if tgt.Service == fleet.ServiceFakes || tgt.Service == fleet.ServiceOTelCollector {
			t.Fatalf("prod registry must omit %q", tgt.Service)
		}
	}
	if len(prodReg.Targets()) != 6 {
		t.Fatalf("prod target count = %d, want 6", len(prodReg.Targets()))
	}

	// Invalid FLEET_ENDPOINTS must fail closed without echoing raw secret-like input.
	badInputs := []string{
		`not-json-secret-sk_live_abc123`,
		`null`,
		`["http://hugo-web:8080"]`,
		`{"hugo-web":"file:///etc/passwd"}`,
		`{"hugo-web":"http://user:supersecret@hugo-web:8080"}`,
		`{"hugo-web":"http://hugo-web:8080?token=secret123"}`,
		`{"hugo-cloud-worker":""}`,
		`{"hugo-web":"http://hugo-web:8080"} trailing`,
		`{"hugo-web":"http://hugo-web:8080"}}`,
		`{"hugo-web":"http://hugo-web:8080"}]`,
		`{"hugo-web":"http://hugo-web:8080"} {}`,
		`{"hugo-web":"http://hugo-web:8080?"}`,
		`{"hugo-web":"http://hugo-web:8080#"}`,
	}
	for _, raw := range badInputs {
		_, err := fleet.NewRegistry(fleet.RegistryConfig{Env: "local", EndpointsRaw: raw})
		if !errors.Is(err, fleet.ErrInvalidFleetEndpoints) {
			t.Errorf("NewRegistry(%q) err = %v, want ErrInvalidFleetEndpoints", raw, err)
		}
		if err != nil && (strings.Contains(err.Error(), "supersecret") || strings.Contains(err.Error(), "sk_live_abc123") || strings.Contains(err.Error(), "secret123")) {
			t.Errorf("error leaked raw config input: %v", err)
		}
	}

	// Trailing whitespace after the object stays valid.
	if _, err := fleet.ParseEndpointOverrides("{\"hugo-web\":\"http://hugo-web:8080\"}\n\t "); err != nil {
		t.Errorf("ParseEndpointOverrides with trailing whitespace err = %v, want nil", err)
	}
	for _, raw := range []string{"http://hugo-web:8080?", "http://hugo-web:8080/?", "http://hugo-web:8080#"} {
		if _, err := fleet.ValidateEndpointURL(raw); !errors.Is(err, fleet.ErrInvalidFleetEndpoints) {
			t.Errorf("ValidateEndpointURL(%q) err = %v, want ErrInvalidFleetEndpoints", raw, err)
		}
	}
	if got, err := fleet.ValidateEndpointURL("http://hugo-web:8080/"); err != nil || fleet.ProbeURL(got) != "http://hugo-web:8080/healthz" {
		t.Errorf("ValidateEndpointURL(trailing slash) = %q, %v; want probe URL http://hugo-web:8080/healthz", got, err)
	}
}

// strictBotsServer implements only ListBots; any other strict operation panics,
// which the test never reaches.
type strictBotsServer struct {
	gen.StrictServerInterface
}

func (strictBotsServer) ListBots(context.Context, gen.ListBotsRequestObject) (gen.ListBotsResponseObject, error) {
	resp := gen.ListBots200JSONResponse{}
	resp.Body.Items = []gen.Bot{}
	return resp, nil
}

func TestAC4_WireAppKeepsStrictServerInBothRegistrationOrders(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	bots := spec.Paths.Find("/api/v1/bots")
	if bots == nil || bots.Get == nil {
		t.Fatal("spec is missing GET /api/v1/bots")
	}
	bots.Get.Extensions["x-status"] = "implemented"

	strictMW := func(next gen.StrictHandlerFunc, operationID string) gen.StrictHandlerFunc {
		return func(ctx context.Context, w http.ResponseWriter, r *http.Request, request interface{}) (interface{}, error) {
			w.Header().Set("X-Strict-Middleware", operationID)
			return next(ctx, w, r, request)
		}
	}
	setStrict := func(a *app.App) {
		a.StrictServer = strictBotsServer{}
		a.StrictMiddlewares = append(a.StrictMiddlewares, strictMW)
	}

	cases := []struct {
		name string
		opts []app.Option
	}{
		{
			name: "strict_server_set_before_WireApp",
			opts: []app.Option{
				app.WithStrictServer(strictBotsServer{}, strictMW),
				app.WithRegistrations(fleet.WireApp),
			},
		},
		{
			name: "strict_server_set_after_WireApp",
			opts: []app.Option{
				app.WithRegistrations(fleet.WireApp, setStrict),
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			opts := append([]app.Option{app.WithPlannedSpec(spec)}, tc.opts...)
			a, err := app.New(context.Background(), app.Config{
				Role:         app.RoleAPI,
				ServiceName:  fleet.ServiceCloudAPI,
				Env:          "local",
				OTLPEndpoint: "http://127.0.0.1:1",
			}, opts...)
			if err != nil {
				t.Fatalf("app.New: %v", err)
			}
			t.Cleanup(func() { _ = a.Close(context.Background()) })

			botsRec := httptest.NewRecorder()
			a.Router.ServeHTTP(botsRec, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
			if botsRec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/bots status = %d, want 200 from StrictServer (body=%s)", botsRec.Code, botsRec.Body.String())
			}
			if got := botsRec.Header().Get("X-Strict-Middleware"); got != "ListBots" {
				t.Fatalf("X-Strict-Middleware = %q, want ListBots (StrictMiddlewares not applied)", got)
			}

			healthRec := httptest.NewRecorder()
			healthReq := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
			healthReq.RemoteAddr = "198.51.100.60:1234"
			a.Router.ServeHTTP(healthRec, healthReq)
			if healthRec.Code != http.StatusOK {
				t.Fatalf("GET /api/v1/healthz status = %d, want 200 from fleet handler", healthRec.Code)
			}
			var rep gen.FleetReport
			if err := json.Unmarshal(healthRec.Body.Bytes(), &rep); err != nil || rep.TotalServices != 1 {
				t.Fatalf("GET /api/v1/healthz body = %s (err=%v), want self FleetReport", healthRec.Body.String(), err)
			}

			badRec := httptest.NewRecorder()
			a.Router.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/api/v1/bots?limit=not-a-number", nil))
			if badRec.Code != http.StatusBadRequest {
				t.Fatalf("GET /api/v1/bots?limit=not-a-number status = %d, want 400", badRec.Code)
			}
		})
	}

	t.Run("no_server_falls_back_to_unimplemented", func(t *testing.T) {
		a, err := app.New(context.Background(), app.Config{
			Role:         app.RoleAPI,
			ServiceName:  fleet.ServiceCloudAPI,
			Env:          "local",
			OTLPEndpoint: "http://127.0.0.1:1",
		}, app.WithPlannedSpec(spec), app.WithRegistrations(fleet.WireApp))
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		t.Cleanup(func() { _ = a.Close(context.Background()) })
		rec := httptest.NewRecorder()
		a.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
		if rec.Code != http.StatusNotImplemented {
			t.Fatalf("GET /api/v1/bots status = %d, want 501", rec.Code)
		}
	})
}

func TestAC3_MultiLineXForwardedForCannotBypassRateLimit(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))
	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	prober := fleet.NewProber(reg, fleet.WithClock(clk), fleet.WithBuildIdentity(testBuildIdentity()))
	_, proxyNet, err := net.ParseCIDR("172.18.0.0/16")
	if err != nil {
		t.Fatalf("ParseCIDR: %v", err)
	}
	h := fleet.NewHandler(fleet.HandlerConfig{
		Prober:            prober,
		Clock:             clk,
		RateLimitRequests: 1,
		RateLimitWindow:   time.Minute,
		TrustedProxies:    []*net.IPNet{proxyNet},
	})
	call := func(xff ...string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
		req.RemoteAddr = "172.18.0.2:41234"
		for _, v := range xff {
			req.Header.Add("X-Forwarded-For", v)
		}
		rec := httptest.NewRecorder()
		h.GetFleetHealth(rec, req, gen.GetFleetHealthParams{})
		return rec.Code
	}

	// The client sends its own spoofed header line; the trusted proxy appends a
	// second line with the real client IP. The real IP is the key.
	if code := call("1.1.1.1", "203.0.113.90"); code != http.StatusOK {
		t.Fatalf("first multi-line call status = %d, want 200", code)
	}
	if code := call("2.2.2.2", "203.0.113.90"); code != http.StatusTooManyRequests {
		t.Fatalf("rotated spoofed first line status = %d, want 429 (keyed on appended real IP)", code)
	}
	if code := call("3.3.3.3, 4.4.4.4", "203.0.113.90, 172.18.0.9"); code != http.StatusTooManyRequests {
		t.Fatalf("trusted hop after real IP status = %d, want 429", code)
	}
	if code := call("203.0.113.91"); code != http.StatusOK {
		t.Fatalf("different real client status = %d, want 200", code)
	}

	// Without TrustedProxies, header lines are ignored and RemoteAddr is the key.
	plain := fleet.NewHandler(fleet.HandlerConfig{Prober: prober, Clock: clk, RateLimitRequests: 1, RateLimitWindow: time.Minute})
	for i, xff := range [][]string{{"9.9.9.1"}, {"9.9.9.2", "9.9.9.3"}} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz", nil)
		req.RemoteAddr = "203.0.113.200:5000"
		for _, v := range xff {
			req.Header.Add("X-Forwarded-For", v)
		}
		rec := httptest.NewRecorder()
		plain.GetFleetHealth(rec, req, gen.GetFleetHealthParams{})
		want := http.StatusOK
		if i > 0 {
			want = http.StatusTooManyRequests
		}
		if rec.Code != want {
			t.Fatalf("untrusted call %d status = %d, want %d", i, rec.Code, want)
		}
	}
}

func TestAC2_CanceledOrExpiredRequestContextReturns503(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 11, 18, 0, 0, 0, time.UTC))
	entered := make(chan struct{}, 4)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	slowPeer := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		entered <- struct{}{}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		writeHealthyJSON(w, fleet.ServiceCloudHub, testRefVersion, testRefShort, "go1.26.12")
	})
	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudHub, Program: "Platform", Module: "TUNNEL", Kind: fleet.KindWorker, Endpoint: slowPeer.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	prober := fleet.NewProber(reg, fleet.WithClock(clk), fleet.WithBuildIdentity(testBuildIdentity()))
	t.Cleanup(func() { _ = prober.Close(context.Background()) })
	h := fleet.NewHandler(fleet.HandlerConfig{Prober: prober, Clock: clk})
	all := true

	assert503 := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s status = %d, want 503", name, rec.Code)
		}
		var prob httpx.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &prob); err != nil {
			t.Fatalf("%s: unmarshal problem: %v", name, err)
		}
		if prob.Code != fleet.CodeFleetUnavailable {
			t.Fatalf("%s problem code = %q, want %s", name, prob.Code, fleet.CodeFleetUnavailable)
		}
	}

	t.Run("deadline_exceeded", func(t *testing.T) {
		ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil).WithContext(ctx)
		req.RemoteAddr = "198.51.100.70:1000"
		rec := httptest.NewRecorder()
		h.GetFleetHealth(rec, req, gen.GetFleetHealthParams{All: &all})
		assert503("deadline_exceeded", rec)
	})

	t.Run("canceled_mid_probe", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/api/v1/healthz?all=true", nil).WithContext(ctx)
		req.RemoteAddr = "198.51.100.71:1000"
		rec := httptest.NewRecorder()
		done := make(chan struct{})
		go func() {
			defer close(done)
			h.GetFleetHealth(rec, req, gen.GetFleetHealthParams{All: &all})
		}()
		<-entered
		cancel()
		<-done
		assert503("canceled_mid_probe", rec)
	})
}

type countingFlusher struct {
	calls     atomic.Int64
	afterStop atomic.Int64
	stopped   atomic.Bool
}

func (f *countingFlusher) ForceFlush(ctx context.Context) error {
	f.calls.Add(1)
	if f.stopped.Load() {
		f.afterStop.Add(1)
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestAC6_CloseRacesSelfReportAndProbeAll(t *testing.T) {
	peer := startFakeHealthServer(t, func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(20 * time.Millisecond):
			writeHealthyJSON(w, fleet.ServiceCloudHub, testRefVersion, testRefShort, "go1.26.12")
		case <-r.Context().Done():
		}
	})
	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudHub, Program: "Platform", Module: "TUNNEL", Kind: fleet.KindWorker, Endpoint: peer.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}

	for round := 0; round < 20; round++ {
		flusher := &countingFlusher{}
		var schemaAfterClose atomic.Int64
		var closed atomic.Bool
		reader := sdkmetric.NewManualReader()
		mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
		inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
		if err != nil {
			t.Fatalf("NewInstruments: %v", err)
		}
		prober := fleet.NewProber(
			reg,
			fleet.WithBuildIdentity(testBuildIdentity()),
			fleet.WithCacheTTL(0),
			fleet.WithVersionMatchGauge(inst.FleetVersionMatch),
			fleet.WithMetricFlusher(flusher),
			fleet.WithSchemaVersionProvider(func(ctx context.Context) (string, error) {
				if closed.Load() {
					schemaAfterClose.Add(1)
				}
				<-ctx.Done()
				return "", ctx.Err()
			}),
		)

		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, _ = prober.SelfReport(context.Background())
			}()
			go func() {
				defer wg.Done()
				<-start
				_, _ = prober.ProbeAll(context.Background())
			}()
		}
		close(start)
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		if err := prober.Close(closeCtx); err != nil {
			cancel()
			t.Fatalf("round %d Close: %v", round, err)
		}
		cancel()
		closed.Store(true)
		flusher.stopped.Store(true)
		wg.Wait()

		if _, err := prober.ProbeAll(context.Background()); !errors.Is(err, fleet.ErrProberUnavailable) {
			t.Fatalf("round %d ProbeAll after Close err = %v, want ErrProberUnavailable", round, err)
		}
		if _, err := prober.SelfReport(context.Background()); err != nil {
			t.Fatalf("round %d SelfReport after Close: %v", round, err)
		}
		if n := flusher.afterStop.Load(); n != 0 {
			t.Fatalf("round %d: %d metric flushes started after Close returned", round, n)
		}
		if n := schemaAfterClose.Load(); n != 0 {
			t.Fatalf("round %d: %d schema lookups started after Close returned", round, n)
		}
		_ = mp.Shutdown(context.Background())
	}
}

func TestAC1_SchemaVersionReportedWhenDatabaseAheadOfBinary(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "rolling.db")
	newerFS := fstest.MapFS{
		"0001_init.sql":   &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE items (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE items;\n")},
		"0002_expand.sql": &fstest.MapFile{Data: []byte("-- +goose Up\nALTER TABLE items ADD COLUMN label TEXT;\n-- +goose Down\nSELECT 1;\n")},
	}
	newer, err := migrate.OpenBot(ctx, dbFile, migrate.WithFS(newerFS))
	if err != nil {
		t.Fatalf("OpenBot newer: %v", err)
	}
	if _, err := newer.Up(ctx); err != nil {
		_ = newer.Close()
		t.Fatalf("newer Up: %v", err)
	}
	_ = newer.Close()

	// An older replica still running during an expand-only rolling upgrade only
	// embeds 0001 while the database is already at 0002.
	var migrateLog syncBuffer
	older, err := migrate.OpenBot(ctx, dbFile,
		migrate.WithFS(fstest.MapFS{"0001_init.sql": newerFS["0001_init.sql"]}),
		migrate.WithLogger(slog.New(slog.NewJSONHandler(&migrateLog, nil))),
	)
	if err != nil {
		t.Fatalf("OpenBot older: %v", err)
	}
	t.Cleanup(func() { _ = older.Close() })
	if older.TargetVersion() >= 2 {
		t.Fatalf("older TargetVersion = %d, want < 2", older.TargetVersion())
	}

	got, err := fleet.SchemaVersion(ctx, older)
	if err != nil || got != "0002" {
		t.Fatalf("SchemaVersion = %q, %v; want 0002, nil", got, err)
	}
	if strings.Contains(migrateLog.String(), "refused_schema_newer") || strings.Contains(migrateLog.String(), `"level":"ERROR"`) {
		t.Fatalf("SchemaVersion logged a migration error: %s", migrateLog.String())
	}

	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	prober := fleet.NewProber(reg,
		fleet.WithBuildIdentity(testBuildIdentity()),
		fleet.WithSchemaVersionProvider(func(ctx context.Context) (string, error) {
			return fleet.SchemaVersion(ctx, older)
		}),
	)
	t.Cleanup(func() { _ = prober.Close(context.Background()) })
	rep, err := prober.ProbeAll(ctx)
	if err != nil {
		t.Fatalf("ProbeAll: %v", err)
	}
	if rep.SchemaVersion == nil || *rep.SchemaVersion != "0002" {
		t.Fatalf("report schemaVersion = %v, want 0002", rep.SchemaVersion)
	}

	// The Status path the lookup used to call refuses this same database.
	if _, err := older.Status(ctx); !errors.Is(err, migrate.ErrSchemaNewer) {
		t.Fatalf("older Status err = %v, want ErrSchemaNewer", err)
	}
}

type immediateCountingFlusher struct {
	calls atomic.Int64
	done  chan struct{}
}

func (f *immediateCountingFlusher) ForceFlush(context.Context) error {
	f.calls.Add(1)
	select {
	case f.done <- struct{}{}:
	default:
	}
	return nil
}

func TestAC2_CR052_FleetProberMetricFlushThrottlePreventsDuplicateBatches(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 22, 0, 0, 0, time.UTC))
	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })
	inst, err := telemetry.NewInstruments(mp.Meter(telemetry.InstrumentationName))
	if err != nil {
		t.Fatalf("NewInstruments: %v", err)
	}

	flusher := &immediateCountingFlusher{done: make(chan struct{}, 8)}
	prober := fleet.NewProber(
		reg,
		fleet.WithClock(clk),
		fleet.WithBuildIdentity(testBuildIdentity()),
		fleet.WithCacheTTL(0),
		fleet.WithVersionMatchGauge(inst.FleetVersionMatch),
		fleet.WithMetricFlusher(flusher),
	)
	t.Cleanup(func() { _ = prober.Close(context.Background()) })

	// First probe flushes immediately.
	if _, err := prober.ProbeAll(ctx); err != nil {
		t.Fatalf("ProbeAll(t=0): %v", err)
	}
	select {
	case <-flusher.done:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for initial ForceFlush")
	}
	if got := flusher.calls.Load(); got != 1 {
		t.Fatalf("ForceFlush calls at t=0 = %d, want 1", got)
	}

	// Probes within the 15s throttle window must NOT trigger ForceFlush.
	for _, step := range []time.Duration{2 * time.Second, 3 * time.Second, 9 * time.Second} {
		clk.Advance(step)
		if _, err := prober.ProbeAll(ctx); err != nil {
			t.Fatalf("ProbeAll(+%s): %v", step, err)
		}
	}
	if err := prober.Close(context.Background()); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := flusher.calls.Load(); got != 1 {
		t.Fatalf("ForceFlush calls inside 15s window = %d, want 1", got)
	}

	// A fresh prober advancing >= 15s between probes triggers a second ForceFlush.
	flusher2 := &immediateCountingFlusher{done: make(chan struct{}, 8)}
	prober2 := fleet.NewProber(
		reg,
		fleet.WithClock(clk),
		fleet.WithBuildIdentity(testBuildIdentity()),
		fleet.WithCacheTTL(0),
		fleet.WithVersionMatchGauge(inst.FleetVersionMatch),
		fleet.WithMetricFlusher(flusher2),
	)
	t.Cleanup(func() { _ = prober2.Close(context.Background()) })

	if _, err := prober2.ProbeAll(ctx); err != nil {
		t.Fatalf("prober2 ProbeAll(0): %v", err)
	}
	select {
	case <-flusher2.done:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for prober2 first ForceFlush")
	}
	clk.Advance(15 * time.Second)
	if _, err := prober2.ProbeAll(ctx); err != nil {
		t.Fatalf("prober2 ProbeAll(+15s): %v", err)
	}
	select {
	case <-flusher2.done:
	case <-time.After(time.Second):
		t.Fatalf("timed out waiting for prober2 second ForceFlush at +15s")
	}
	if got := flusher2.calls.Load(); got != 2 {
		t.Fatalf("prober2 ForceFlush calls at +15s = %d, want 2", got)
	}
}
