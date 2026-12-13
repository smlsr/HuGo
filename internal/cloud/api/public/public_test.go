package public_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	authzload "github.com/hugo-ai/hugo/internal/authz/load"
	publicapi "github.com/hugo-ai/hugo/internal/cloud/api/public"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

type fixedClock struct {
	now time.Time
}

func (c fixedClock) Now() time.Time { return c.now }

func (c fixedClock) After(d time.Duration) <-chan time.Time {
	ch := make(chan time.Time, 1)
	ch <- c.now.Add(d)
	return ch
}

type fakeHeartbeatSource struct {
	records []fleet.HeartbeatAgent
}

func (f fakeHeartbeatSource) ListHeartbeats(context.Context) ([]fleet.HeartbeatAgent, error) {
	return f.records, nil
}

func mustCustomRegistry(t *testing.T, targets []fleet.Target) *fleet.Registry {
	t.Helper()
	reg, err := fleet.NewCustomRegistry(targets)
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}
	return reg
}

func newPeerServer(t *testing.T, statusCode int, body map[string]any) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(statusCode)
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestPublicApp(
	t *testing.T,
	env string,
	corsRaw string,
	prober *fleet.Prober,
	reg *fleet.Registry,
	extra ...app.Registration,
) *app.App {
	t.Helper()
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)
	regs := []app.Registration{
		func(a *app.App) {
			if prober != nil {
				a.Repos.Register("fleet.prober", prober)
			}
			if reg != nil {
				a.Repos.Register("fleet.registry", reg)
			}
		},
	}
	regs = append(regs, extra...)
	regs = append(regs, publicapi.WireApp)

	a, err := app.New(
		context.Background(),
		app.Config{
			Role:                   app.RoleAPI,
			ServiceName:            fleet.ServiceCloudAPI,
			Env:                    env,
			PublicPortalURL:        "https://hugoai.smldev.net",
			PublicDownloadsBaseURL: "https://downloads.hugoai.smldev.net",
			PublicCORSOrigins:      corsRaw,
		},
		app.WithClock(fixedClock{now: now}),
		app.WithRegistrations(regs...),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}
	t.Cleanup(func() { _ = a.Close(context.Background()) })
	return a
}

func TestAC1_PublicPlatformStatusUnauthenticatedAndCORS(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)
	id := fleet.BuildIdentity{
		Service:     fleet.ServiceCloudAPI,
		Version:     "0.1.0.184.9d6463c87",
		BaseVersion: "0.1.0",
		Build:       "184",
		ShortHash:   "9d6463c87",
		BuildDate:   "2026-12-12T17:00:00Z",
		StartedAt:   now.Add(-time.Hour),
	}
	reg := mustCustomRegistry(t, []fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
	})
	prober := fleet.NewProber(reg, fleet.WithBuildIdentity(id), fleet.WithClock(fixedClock{now: now}))
	t.Cleanup(func() { _ = prober.Close(context.Background()) })

	// Non-prod app: allows default https://hugo.smldev.net and https://*.pages.dev.
	devApp := newTestPublicApp(t, "dev", "", prober, reg)

	// 1. Unauthenticated GET with default allowed Origin.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/public/platform-status", nil)
	req.Header.Set("Origin", "https://hugo.smldev.net")
	rec := httptest.NewRecorder()
	devApp.Router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://hugo.smldev.net" {
		t.Fatalf("Access-Control-Allow-Origin = %q, want %q", got, "https://hugo.smldev.net")
	}
	if got := rec.Header().Get("Access-Control-Allow-Methods"); got != "GET, HEAD, OPTIONS" {
		t.Fatalf("Access-Control-Allow-Methods = %q, want GET, HEAD, OPTIONS", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Headers"); got != "Accept, Content-Type" {
		t.Fatalf("Access-Control-Allow-Headers = %q, want Accept, Content-Type", got)
	}
	if got := rec.Header().Get("Access-Control-Expose-Headers"); got != "X-Hugo-Version, X-Hugo-Commit" {
		t.Fatalf("Access-Control-Expose-Headers = %q, want X-Hugo-Version, X-Hugo-Commit", got)
	}
	if !strings.Contains(rec.Header().Get("Vary"), "Origin") {
		t.Fatalf("Vary = %q, want Origin", rec.Header().Get("Vary"))
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=30, stale-while-revalidate=60" {
		t.Fatalf("Cache-Control = %q", got)
	}

	// 2. HEAD returns 200 with headers and empty body.
	headReq := httptest.NewRequest(http.MethodHead, "/api/v1/public/platform-status", nil)
	headReq.Header.Set("Origin", "https://hugo.smldev.net")
	headRec := httptest.NewRecorder()
	devApp.Router.ServeHTTP(headRec, headReq)

	if headRec.Code != http.StatusOK {
		t.Fatalf("HEAD status = %d, want 200", headRec.Code)
	}
	if headRec.Body.Len() != 0 {
		t.Fatalf("HEAD body len = %d, want 0", headRec.Body.Len())
	}
	if got := headRec.Header().Get("Access-Control-Allow-Origin"); got != "https://hugo.smldev.net" {
		t.Fatalf("HEAD Access-Control-Allow-Origin = %q", got)
	}

	// 3. OPTIONS preflight allowed for default origin and non-prod *.pages.dev preview.
	for _, allowedOrigin := range []string{"https://hugo.smldev.net", "https://pr-42.hugo-marketing.pages.dev"} {
		optReq := httptest.NewRequest(http.MethodOptions, "/api/v1/public/platform-status", nil)
		optReq.Header.Set("Origin", allowedOrigin)
		optRec := httptest.NewRecorder()
		devApp.Router.ServeHTTP(optRec, optReq)
		if optRec.Code != http.StatusNoContent {
			t.Fatalf("OPTIONS (%s) status = %d, want 204", allowedOrigin, optRec.Code)
		}
		if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != allowedOrigin {
			t.Fatalf("OPTIONS (%s) ACAO = %q, want %q", allowedOrigin, got, allowedOrigin)
		}
	}

	// 4. OPTIONS preflight refused for disallowed origins (and wildcard bypass attempts).
	for _, badOrigin := range []string{
		"https://evil.example.com",
		"https://hugo.pages.dev.attacker.com",
		"http://hugo.smldev.net",
		"https://pages.dev",
	} {
		optReq := httptest.NewRequest(http.MethodOptions, "/api/v1/public/platform-status", nil)
		optReq.Header.Set("Origin", badOrigin)
		optRec := httptest.NewRecorder()
		devApp.Router.ServeHTTP(optRec, optReq)
		if optRec.Code != http.StatusForbidden {
			t.Fatalf("OPTIONS (%s) status = %d, want 403", badOrigin, optRec.Code)
		}
		if got := optRec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("OPTIONS (%s) leaked ACAO = %q", badOrigin, got)
		}
	}

	// 5. GET with disallowed origin omits Access-Control-Allow-Origin but retains Vary: Origin.
	badGet := httptest.NewRequest(http.MethodGet, "/api/v1/public/platform-status", nil)
	badGet.Header.Set("Origin", "https://evil.example.com")
	badGetRec := httptest.NewRecorder()
	devApp.Router.ServeHTTP(badGetRec, badGet)
	if badGetRec.Code != http.StatusOK {
		t.Fatalf("GET disallowed origin status = %d, want 200", badGetRec.Code)
	}
	if got := badGetRec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("GET disallowed origin leaked ACAO = %q", got)
	}
	if !strings.Contains(badGetRec.Header().Get("Vary"), "Origin") {
		t.Fatalf("GET disallowed origin missing Vary: Origin")
	}

	// 6. Prod environment rejects *.pages.dev unless explicitly configured.
	prodApp := newTestPublicApp(t, "prod", "https://hugo.smldev.net", prober, reg)
	prodOpt := httptest.NewRequest(http.MethodOptions, "/api/v1/public/platform-status", nil)
	prodOpt.Header.Set("Origin", "https://preview.pages.dev")
	prodRec := httptest.NewRecorder()
	prodApp.Router.ServeHTTP(prodRec, prodOpt)
	if prodRec.Code != http.StatusForbidden {
		t.Fatalf("prod OPTIONS (*.pages.dev) status = %d, want 403", prodRec.Code)
	}
}

func TestAC2_VersionAndCommitHeadersMatchPayload(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)
	id := fleet.BuildIdentity{
		Service:     fleet.ServiceCloudAPI,
		Version:     "0.2.3.412.abc123def",
		BaseVersion: "0.2.3",
		Build:       "412",
		ShortHash:   "abc123def",
		BuildDate:   "2026-12-12T17:15:00Z",
		StartedAt:   now.Add(-2 * time.Hour),
	}
	reg := mustCustomRegistry(t, []fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
	})
	prober := fleet.NewProber(reg, fleet.WithBuildIdentity(id), fleet.WithClock(fixedClock{now: now}))
	t.Cleanup(func() { _ = prober.Close(context.Background()) })

	h := publicapi.NewHandler(publicapi.HandlerConfig{
		Prober:            prober,
		Registry:          reg,
		BuildIdentityFunc: func() fleet.BuildIdentity { return id },
		Clock:             fixedClock{now: now},
	})

	req := httptest.NewRequest(http.MethodGet, "/api/v1/public/platform-status", nil)
	rec := httptest.NewRecorder()
	h.GetPublicPlatformStatus(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var payload gen.PublicPlatformStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}

	hdrVer := rec.Header().Get("X-Hugo-Version")
	hdrCommit := rec.Header().Get("X-Hugo-Commit")
	if hdrVer != id.Version || payload.Cloud.Version != hdrVer {
		t.Fatalf("version mismatch: header=%q cloud.version=%q want=%q", hdrVer, payload.Cloud.Version, id.Version)
	}
	if hdrCommit != id.ShortHash || payload.Cloud.ShortHash != hdrCommit {
		t.Fatalf("commit mismatch: header=%q cloud.shortHash=%q want=%q", hdrCommit, payload.Cloud.ShortHash, id.ShortHash)
	}
	if payload.Cloud.BaseVersion != "0.2.3" || payload.Cloud.Build != "412" {
		t.Fatalf("baseVersion=%q build=%q, want 0.2.3 / 412", payload.Cloud.BaseVersion, payload.Cloud.Build)
	}
}

func TestAC3_ProbedSummaryExcludesHeartbeatAgentsAndResilientOnDegradedDown(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)
	id := fleet.BuildIdentity{
		Service:     fleet.ServiceCloudAPI,
		Version:     "0.1.0.184.9d6463c87",
		BaseVersion: "0.1.0",
		Build:       "184",
		ShortHash:   "9d6463c87",
		BuildDate:   "2026-12-12T17:00:00Z",
		StartedAt:   now.Add(-time.Hour),
	}

	// Peer 1: drifted version -> causes cloud.status = "degraded", still HTTP 200.
	driftedPeer := newPeerServer(t, http.StatusOK, map[string]any{
		"status":    "ok",
		"service":   fleet.ServiceCloudHub,
		"version":   "0.1.0.183.111111111",
		"uptimeSec": "1200",
	})
	hbSource := fakeHeartbeatSource{
		records: []fleet.HeartbeatAgent{
			{Service: "hugod-laptop-1", Program: "Clients", Module: "DAEMON", Kind: fleet.KindAgent, Version: id.Version, LastSeen: now.Add(-10 * time.Second)},
			{Service: "hugod-laptop-2", Program: "Clients", Module: "DAEMON", Kind: fleet.KindAgent, Version: id.Version, LastSeen: now.Add(-15 * time.Second)},
			{Service: "hugo-boxd-sandbox-1", Program: "Clients", Module: "BOX", Kind: fleet.KindAgent, Version: id.Version, LastSeen: now.Add(-5 * time.Second)},
			// Stale heartbeat beyond 60s window must not count as online.
			{Service: "hugod-stale", Program: "Clients", Module: "DAEMON", Kind: fleet.KindAgent, Version: id.Version, LastSeen: now.Add(-5 * time.Minute)},
		},
	}

	regDegraded := mustCustomRegistry(t, []fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudHub, Program: "Platform", Module: "TUNNEL", Kind: fleet.KindWorker, Endpoint: driftedPeer.URL},
	})
	proberDegraded := fleet.NewProber(
		regDegraded,
		fleet.WithBuildIdentity(id),
		fleet.WithClock(fixedClock{now: now}),
		fleet.WithHeartbeatSource(hbSource),
	)
	t.Cleanup(func() { _ = proberDegraded.Close(context.Background()) })

	hDegraded := publicapi.NewHandler(publicapi.HandlerConfig{
		Prober:            proberDegraded,
		Registry:          regDegraded,
		BuildIdentityFunc: func() fleet.BuildIdentity { return id },
		Clock:             fixedClock{now: now},
	})

	rec := httptest.NewRecorder()
	hDegraded.GetPublicPlatformStatus(rec, httptest.NewRequest(http.MethodGet, "/api/v1/public/platform-status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("degraded status code = %d, want 200", rec.Code)
	}
	var p gen.PublicPlatformStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatalf("unmarshal degraded payload: %v", err)
	}
	// D-V6: probedSummary counts ONLY the 2 probed services, NEVER the 4 heartbeat agents!
	if p.Cloud.ProbedSummary.Total != 2 || p.Cloud.ProbedSummary.Up != 2 || p.Cloud.ProbedSummary.VersionMatched != 1 {
		t.Fatalf("probedSummary = %+v, want total=2 up=2 versionMatched=1", p.Cloud.ProbedSummary)
	}
	if p.Cloud.Status != gen.PublicCloudOverallStatusDegraded {
		t.Fatalf("cloud.status = %q, want degraded", p.Cloud.Status)
	}
	if p.Cloud.ConnectedAgentsSummary.HostsOnline != 2 || p.Cloud.ConnectedAgentsSummary.CompanionsOnline != 1 || p.Cloud.ConnectedAgentsSummary.HeartbeatWindowSeconds != 60 {
		t.Fatalf("connectedAgentsSummary = %+v, want hosts=2 companions=1 window=60", p.Cloud.ConnectedAgentsSummary)
	}

	// Peer 2: required service down -> HTTP 200 with cloud.status = "outage".
	downPeer := newPeerServer(t, http.StatusServiceUnavailable, map[string]any{
		"status":  "down",
		"service": fleet.ServiceCloudWorker,
	})
	regOutage := mustCustomRegistry(t, []fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudWorker, Program: "Platform", Module: "WORKER", Kind: fleet.KindWorker, Endpoint: downPeer.URL},
	})
	proberOutage := fleet.NewProber(regOutage, fleet.WithBuildIdentity(id), fleet.WithClock(fixedClock{now: now}))
	t.Cleanup(func() { _ = proberOutage.Close(context.Background()) })

	hOutage := publicapi.NewHandler(publicapi.HandlerConfig{
		Prober:            proberOutage,
		Registry:          regOutage,
		BuildIdentityFunc: func() fleet.BuildIdentity { return id },
		ConnectedAgents: func(context.Context) (int, int, int, error) {
			return 0, 0, 0, errors.New("db unavailable")
		},
		Clock: fixedClock{now: now},
	})
	outRec := httptest.NewRecorder()
	hOutage.GetPublicPlatformStatus(outRec, httptest.NewRequest(http.MethodGet, "/api/v1/public/platform-status", nil))
	if outRec.Code != http.StatusOK {
		t.Fatalf("outage status code = %d, want 200", outRec.Code)
	}
	var pOut gen.PublicPlatformStatus
	if err := json.Unmarshal(outRec.Body.Bytes(), &pOut); err != nil {
		t.Fatalf("unmarshal outage payload: %v", err)
	}
	if pOut.Cloud.Status != gen.PublicCloudOverallStatusOutage {
		t.Fatalf("cloud.status = %q, want outage", pOut.Cloud.Status)
	}
	if pOut.Cloud.ProbedSummary.Down != 1 || pOut.Cloud.AllUp {
		t.Fatalf("outage summary unexpected: %+v allUp=%v", pOut.Cloud.ProbedSummary, pOut.Cloud.AllUp)
	}
	// Failed ConnectedAgentsProvider must safely return zeros instead of failing request.
	if pOut.Cloud.ConnectedAgentsSummary.HostsOnline != 0 || pOut.Cloud.ConnectedAgentsSummary.CompanionsOnline != 0 {
		t.Fatalf("connectedAgentsSummary fallback = %+v, want 0/0", pOut.Cloud.ConnectedAgentsSummary)
	}
}

func TestAC4_ZeroPIISecretsOrPrivateHostnamesLeak(t *testing.T) {
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)
	id := fleet.BuildIdentity{
		Service:     fleet.ServiceCloudAPI,
		Version:     "0.1.0.184.9d6463c87",
		BaseVersion: "0.1.0",
		Build:       "184",
		ShortHash:   "9d6463c87",
		BuildDate:   "2026-12-12T17:00:00Z",
		StartedAt:   now.Add(-time.Hour),
	}

	leakyPeer := newPeerServer(t, http.StatusServiceUnavailable, map[string]any{
		"status":  "down",
		"service": fleet.ServiceCloudWorker,
		"message": "dial tcp 10.42.0.99:5432 postgres://admin:supersecret@10.42.0.99/hugo owner@acme.test pod=hugo-cloud-worker-7c9f8b9d5-x8q2z acct_01JXYZ99999999999999999999",
	})
	hbSource := fakeHeartbeatSource{
		records: []fleet.HeartbeatAgent{
			{
				Service:  "laptop-alice.corp.internal",
				Program:  "Clients",
				Module:   "DAEMON",
				Kind:     fleet.KindAgent,
				Version:  id.Version,
				LastSeen: now.Add(-5 * time.Second),
			},
		},
	}

	reg := mustCustomRegistry(t, []fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudWorker, Program: "Platform", Module: "WORKER", Kind: fleet.KindWorker, Endpoint: leakyPeer.URL},
	})
	prober := fleet.NewProber(
		reg,
		fleet.WithBuildIdentity(id),
		fleet.WithClock(fixedClock{now: now}),
		fleet.WithHeartbeatSource(hbSource),
	)
	t.Cleanup(func() { _ = prober.Close(context.Background()) })

	h := publicapi.NewHandler(publicapi.HandlerConfig{
		Prober:            prober,
		Registry:          reg,
		BuildIdentityFunc: func() fleet.BuildIdentity { return id },
		Clock:             fixedClock{now: now},
	})

	rec := httptest.NewRecorder()
	h.GetPublicPlatformStatus(rec, httptest.NewRequest(http.MethodGet, "/api/v1/public/platform-status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	rawBody := rec.Body.String()
	forbidden := []string{
		"10.42.0.99",
		"supersecret",
		"postgres://",
		"owner@acme.test",
		"hugo-cloud-worker-7c9f8b9d5",
		"acct_01JXYZ",
		"laptop-alice.corp.internal",
		leakyPeer.URL,
	}
	for _, needle := range forbidden {
		if strings.Contains(rawBody, needle) {
			t.Fatalf("public platform-status leaked sensitive string %q in body: %s", needle, rawBody)
		}
	}
}

func TestAC5_ClientReleasesManifestChangelogAndOpenAPIEndpoints(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 18, 30, 0, 0, time.UTC)
	id := fleet.BuildIdentity{
		Service:     fleet.ServiceCloudAPI,
		Version:     "0.1.0.210.fedcba987",
		BaseVersion: "0.1.0",
		Build:       "210",
		ShortHash:   "fedcba987",
		BuildDate:   "2026-12-12T17:30:00Z",
		StartedAt:   now.Add(-time.Hour),
	}

	// 1. Default embedded manifest stamps all 7 client platforms + changelog dynamically.
	m, err := publicapi.LoadStampedManifest("", id, "https://portal.custom.test", "https://cdn.custom.test", now)
	if err != nil {
		t.Fatalf("LoadStampedManifest default: %v", err)
	}
	clients := []struct {
		key string
		rel gen.PublicClientRelease
	}{
		{"macos", m.Clients.Macos},
		{"windows", m.Clients.Windows},
		{"linux", m.Clients.Linux},
		{"ios", m.Clients.Ios},
		{"android", m.Clients.Android},
		{"extension", m.Clients.Extension},
		{"cli", m.Clients.Cli},
	}
	for _, tc := range clients {
		if tc.rel.Platform != tc.key {
			t.Fatalf("clients.%s.platform = %q, want %q", tc.key, tc.rel.Platform, tc.key)
		}
		if tc.rel.Version != id.Version || tc.rel.BaseVersion != id.BaseVersion {
			t.Fatalf("clients.%s not dynamically stamped: version=%q baseVersion=%q", tc.key, tc.rel.Version, tc.rel.BaseVersion)
		}
		if len(tc.rel.Downloads) == 0 {
			t.Fatalf("clients.%s has no downloads", tc.key)
		}
		if !strings.HasPrefix(tc.rel.Downloads[0].Url, "https://cdn.custom.test/") {
			t.Fatalf("clients.%s download url = %q, expected https://cdn.custom.test/ prefix", tc.key, tc.rel.Downloads[0].Url)
		}
	}
	if len(m.Changelog) == 0 || m.Changelog[0].Version != "0.1.0" || len(m.Changelog[0].Highlights) == 0 {
		t.Fatalf("unexpected changelog: %+v", m.Changelog)
	}

	// 2. Custom manifest file override works cleanly.
	customFile := filepath.Join(t.TempDir(), "releases.yaml")
	customYAML := strings.Replace(
		string(mustReadRepoFile(t, "config/releases/manifest.yaml")),
		"HUGO Cloud Platform & Client Releases",
		"Custom Override Release Title",
		1,
	)
	if err := os.WriteFile(customFile, []byte(customYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	mOverride, err := publicapi.LoadStampedManifest(customFile, id, "https://hugoai.smldev.net", "https://downloads.hugoai.smldev.net", now)
	if err != nil {
		t.Fatalf("LoadStampedManifest override: %v", err)
	}
	if len(mOverride.Changelog) == 0 || mOverride.Changelog[0].Title != "Custom Override Release Title" {
		t.Fatalf("override changelog not applied: %+v", mOverride.Changelog)
	}

	// 3. Public & Private OpenAPI 3.1 endpoints through real Casbin Enforcer + Middleware + CORS middleware.
	dbPath := filepath.Join(t.TempDir(), "public_authz_test.db")
	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     dbPath,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("corestore.Migrate: %v", err)
	}
	if _, err := authzload.NewLoader(store, nil).LoadDefault(ctx); err != nil {
		t.Fatalf("load default policy.csv: %v", err)
	}
	// Seed Casbin role groupings: tenant owner in acct:acme, platform operator in "*".
	strPtr := func(s string) *string { return &s }
	for _, rule := range []corestore.CasbinRule{
		{PType: "g", V0: strPtr("user:owner1"), V1: strPtr("role:owner"), V2: strPtr("acct:acme")},
		{PType: "g", V0: strPtr("user:operator1"), V1: strPtr("role:operator"), V2: strPtr(authzenforcer.PlatformDomain)},
	} {
		if err := store.DB().WithContext(ctx).Create(&rule).Error; err != nil {
			t.Fatalf("seed casbin grouping %+v: %v", rule, err)
		}
	}

	enf, err := authzenforcer.New(authzenforcer.Config{DB: store.DB()})
	if err != nil {
		t.Fatalf("authzenforcer.New: %v", err)
	}
	t.Cleanup(func() { _ = enf.Close(context.Background()) })

	authenticator := authzenforcer.AuthenticatorFunc(func(_ context.Context, r *http.Request) (authzenforcer.Principal, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer owner-token":
			return authzenforcer.Principal{Subject: "user:owner1", AccountID: "acme"}, nil
		case "Bearer operator-global-token":
			return authzenforcer.Principal{Subject: "user:operator1", AccountID: ""}, nil
		case "Bearer operator-tenant-token":
			return authzenforcer.Principal{Subject: "user:operator1", AccountID: "acme"}, nil
		default:
			return authzenforcer.Principal{}, authzenforcer.ErrUnauthenticated
		}
	})

	mw, err := authzenforcer.NewMiddleware(authzenforcer.MiddlewareConfig{
		Enforcer:      enf,
		Authenticator: authenticator,
	})
	if err != nil {
		t.Fatalf("NewMiddleware: %v", err)
	}

	reg := mustCustomRegistry(t, []fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
	})
	prober := fleet.NewProber(reg, fleet.WithBuildIdentity(id), fleet.WithClock(fixedClock{now: now}))
	t.Cleanup(func() { _ = prober.Close(context.Background()) })

	wiredApp := newTestPublicApp(t, "dev", "", prober, reg, func(a *app.App) {
		a.Enforcer = enf
		a.Repos.Register("authz.enforcer", enf)
		a.APIMiddlewares = append(a.APIMiddlewares, mw.Handler)
	})

	// 3a. Public external OpenAPI JSON (unauthenticated + CORS).
	pubJSONReq := httptest.NewRequest(http.MethodGet, "/api/v1/public/openapi.json", nil)
	pubJSONReq.Header.Set("Origin", "https://hugo.smldev.net")
	pubJSONRec := httptest.NewRecorder()
	wiredApp.Router.ServeHTTP(pubJSONRec, pubJSONReq)
	if pubJSONRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/public/openapi.json = %d, want 200; body=%s", pubJSONRec.Code, pubJSONRec.Body.String())
	}
	if got := pubJSONRec.Header().Get("Access-Control-Allow-Origin"); got != "https://hugo.smldev.net" {
		t.Fatalf("public openapi.json ACAO = %q", got)
	}
	if got := pubJSONRec.Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Fatalf("public openapi.json Cache-Control = %q", got)
	}
	var extDoc map[string]any
	if err := json.Unmarshal(pubJSONRec.Body.Bytes(), &extDoc); err != nil {
		t.Fatalf("parse external openapi.json: %v", err)
	}
	extPaths := extDoc["paths"].(map[string]any)
	if _, ok := extPaths["/api/v1/public/platform-status"]; !ok {
		t.Fatal("external openapi.json missing /api/v1/public/platform-status")
	}
	if _, ok := extPaths["/api/v1/bots"]; !ok {
		t.Fatal("external openapi.json missing /api/v1/bots")
	}
	for _, stripped := range []string{"/api/v1/admin/fleet", "/api/v1/admin/plans", "/api/v1/tunnel", "/api/v1/openapi.json", "/healthz"} {
		if _, leaked := extPaths[stripped]; leaked {
			t.Fatalf("external openapi.json leaked internal/admin path %q", stripped)
		}
	}

	// 3b. Public external OpenAPI YAML (unauthenticated + CORS).
	pubYAMLReq := httptest.NewRequest(http.MethodGet, "/api/v1/public/openapi.yaml", nil)
	pubYAMLReq.Header.Set("Origin", "https://hugo.smldev.net")
	pubYAMLRec := httptest.NewRecorder()
	wiredApp.Router.ServeHTTP(pubYAMLRec, pubYAMLReq)
	if pubYAMLRec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/public/openapi.yaml = %d, want 200", pubYAMLRec.Code)
	}
	if !strings.Contains(pubYAMLRec.Header().Get("Content-Type"), "application/yaml") {
		t.Fatalf("public openapi.yaml Content-Type = %q", pubYAMLRec.Header().Get("Content-Type"))
	}
	var extYAMLDoc map[string]any
	if err := yaml.Unmarshal(pubYAMLRec.Body.Bytes(), &extYAMLDoc); err != nil {
		t.Fatalf("parse external openapi.yaml: %v", err)
	}
	if extYAMLDoc["openapi"] != "3.1.0" {
		t.Fatalf("external openapi.yaml version = %v, want 3.1.0", extYAMLDoc["openapi"])
	}

	// 3c. Private OpenAPI JSON & YAML: unauthenticated -> 401.
	for _, p := range []string{"/api/v1/openapi.json", "/api/v1/openapi.yaml"} {
		unauthRec := httptest.NewRecorder()
		wiredApp.Router.ServeHTTP(unauthRec, httptest.NewRequest(http.MethodGet, p, nil))
		if unauthRec.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", p, unauthRec.Code)
		}
	}

	// 3d. Private OpenAPI JSON & YAML: tenant owner without platform:read -> 403 DENY.
	for _, p := range []string{"/api/v1/openapi.json", "/api/v1/openapi.yaml"} {
		denyReq := httptest.NewRequest(http.MethodGet, p, nil)
		denyReq.Header.Set("Authorization", "Bearer owner-token")
		denyRec := httptest.NewRecorder()
		wiredApp.Router.ServeHTTP(denyRec, denyReq)
		if denyRec.Code != http.StatusForbidden {
			t.Fatalf("tenant owner GET %s = %d, want 403", p, denyRec.Code)
		}
	}

	// 3e. Private OpenAPI JSON & YAML: platform operator (global AND tenant-scoped session) -> 200 ALLOW.
	for _, token := range []string{"Bearer operator-global-token", "Bearer operator-tenant-token"} {
		privJSONReq := httptest.NewRequest(http.MethodGet, "/api/v1/openapi.json", nil)
		privJSONReq.Header.Set("Authorization", token)
		privJSONRec := httptest.NewRecorder()
		wiredApp.Router.ServeHTTP(privJSONRec, privJSONReq)
		if privJSONRec.Code != http.StatusOK {
			t.Fatalf("operator (%s) GET /api/v1/openapi.json = %d, want 200; body=%s", token, privJSONRec.Code, privJSONRec.Body.String())
		}
		if got := privJSONRec.Header().Get("Cache-Control"); got != "private, no-store" {
			t.Fatalf("private openapi.json Cache-Control = %q, want private, no-store", got)
		}
		var privDoc map[string]any
		if err := json.Unmarshal(privJSONRec.Body.Bytes(), &privDoc); err != nil {
			t.Fatalf("parse private openapi.json: %v", err)
		}
		privPaths := privDoc["paths"].(map[string]any)
		for _, required := range []string{
			"/api/v1/public/platform-status",
			"/api/v1/bots",
			"/api/v1/admin/fleet",
			"/api/v1/admin/plans",
			"/api/v1/tunnel",
			"/api/v1/openapi.json",
			"/api/v1/openapi.yaml",
			"/healthz",
		} {
			if _, ok := privPaths[required]; !ok {
				t.Fatalf("private openapi.json missing required path %q", required)
			}
		}

		privYAMLReq := httptest.NewRequest(http.MethodGet, "/api/v1/openapi.yaml", nil)
		privYAMLReq.Header.Set("Authorization", token)
		privYAMLRec := httptest.NewRecorder()
		wiredApp.Router.ServeHTTP(privYAMLRec, privYAMLReq)
		if privYAMLRec.Code != http.StatusOK {
			t.Fatalf("operator (%s) GET /api/v1/openapi.yaml = %d, want 200", token, privYAMLRec.Code)
		}
		var privYAMLDoc map[string]any
		if err := yaml.Unmarshal(privYAMLRec.Body.Bytes(), &privYAMLDoc); err != nil {
			t.Fatalf("parse private openapi.yaml: %v", err)
		}
		if privYAMLDoc["openapi"] != "3.1.0" {
			t.Fatalf("private openapi.yaml version = %v, want 3.1.0", privYAMLDoc["openapi"])
		}
	}
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("could not locate repo root go.mod")
		}
		dir = parent
	}
}

func mustReadRepoFile(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(findRepoRoot(t), rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return b
}
