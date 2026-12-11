package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func testTelemetry(t *testing.T, service string, logBuf *bytes.Buffer) *telemetry.Providers {
	t.Helper()
	if logBuf == nil {
		logBuf = &bytes.Buffer{}
	}
	p, err := telemetry.Setup(
		context.Background(),
		service,
		telemetry.WithEnvironment("test"),
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithExportTimeout(50*time.Millisecond),
		telemetry.WithMetricInterval(time.Hour),
		telemetry.WithLogWriter(logBuf),
		telemetry.WithWarningWriter(&bytes.Buffer{}),
		telemetry.WithSetGlobal(false),
		telemetry.WithDisableRetry(),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})
	return p
}

func mapLookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := m[k]
		return v, ok
	}
}

func TestParseRoleAndMetadata(t *testing.T) {
	for _, tc := range []struct {
		in      string
		want    Role
		svc     string
		usesPG  bool
		wantErr bool
	}{
		{in: "api", want: RoleAPI, svc: "hugo-cloud-api", usesPG: true},
		{in: " HUB ", want: RoleHub, svc: "hugo-cloud-hub", usesPG: false},
		{in: "scheduler", want: RoleScheduler, svc: "hugo-cloud-scheduler", usesPG: true},
		{in: "Worker", want: RoleWorker, svc: "hugo-cloud-worker", usesPG: true},
		{in: "", wantErr: true},
		{in: "bogus", wantErr: true},
		{in: "postgres://u:secret@db/h", wantErr: true},
	} {
		got, err := ParseRole(tc.in)
		if tc.wantErr {
			if !errors.Is(err, ErrInvalidRole) {
				t.Errorf("ParseRole(%q) err = %v, want ErrInvalidRole", tc.in, err)
			}
			if err != nil && strings.Contains(err.Error(), "secret") {
				t.Errorf("ParseRole error leaked input: %q", err.Error())
			}
			continue
		}
		if err != nil {
			t.Fatalf("ParseRole(%q) unexpected err: %v", tc.in, err)
		}
		if got != tc.want || got.ServiceName() != tc.svc || got.UsesPostgres() != tc.usesPG {
			t.Errorf("ParseRole(%q) = (%q, %q, pg=%v), want (%q, %q, pg=%v)",
				tc.in, got, got.ServiceName(), got.UsesPostgres(), tc.want, tc.svc, tc.usesPG)
		}
	}

	if names := strings.Join(ValidRoleNames(), ","); names != "api,hub,scheduler,worker" {
		t.Errorf("ValidRoleNames = %q, want api,hub,scheduler,worker", names)
	}
}

func TestLoadConfigPrecedenceAndSecrets(t *testing.T) {
	tmp := t.TempDir()
	envFile := filepath.Join(tmp, "local.env")
	content := strings.Join([]string{
		"HUGO_ENV=local",
		"HUGO_ROLE=worker",
		"LISTEN_ADDR=:9090",
		"DATABASE_URL=postgres://file:filesecret@postgres:5432/hugo?sslmode=disable",
		"REDIS_URL=redis://file-redis:6379/0",
		"BLOBS_BUCKET=file-blobs",
	}, "\n") + "\n"
	if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	t.Run("flag_beats_env_beats_file", func(t *testing.T) {
		cfg, sec, err := LoadConfig(context.Background(), ConfigFlags{
			Role:       "api",
			ListenAddr: ":8081",
			EnvFile:    envFile,
		}, mapLookup(map[string]string{
			"HUGO_ROLE":    "scheduler",
			"LISTEN_ADDR":  ":8082",
			"DATABASE_URL": "postgres://env:envsecret@postgres:5432/hugo?sslmode=disable",
		}))
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.Role != RoleAPI || cfg.ServiceName != "hugo-cloud-api" {
			t.Errorf("Role/ServiceName = (%q, %q), want (api, hugo-cloud-api)", cfg.Role, cfg.ServiceName)
		}
		if cfg.ListenAddr != ":8081" {
			t.Errorf("ListenAddr = %q, want :8081", cfg.ListenAddr)
		}
		if cfg.DatabaseURL != "postgres://env:envsecret@postgres:5432/hugo?sslmode=disable" {
			t.Errorf("DatabaseURL = %q, want env value", cfg.DatabaseURL)
		}
		if cfg.RedisURL != "redis://file-redis:6379/0" {
			t.Errorf("RedisURL = %q, want file value", cfg.RedisURL)
		}
		if cfg.BlobsBucket != "file-blobs" {
			t.Errorf("BlobsBucket = %q, want file-blobs", cfg.BlobsBucket)
		}

		gotDB, err := sec.Get(context.Background(), "env:DATABASE_URL")
		if err != nil || gotDB != cfg.DatabaseURL {
			t.Errorf("secrets.Get(env:DATABASE_URL) = (%q, %v)", gotDB, err)
		}

		// Secret fields must never marshal into JSON diagnostics.
		raw, err := json.Marshal(cfg)
		if err != nil {
			t.Fatalf("json.Marshal(cfg): %v", err)
		}
		if strings.Contains(string(raw), "envsecret") || strings.Contains(string(raw), "file-redis") {
			t.Errorf("Config JSON serialization leaked secret fields: %s", raw)
		}
	})

	t.Run("redis_host_port_fallback_and_port_env", func(t *testing.T) {
		cfg, _, err := LoadConfig(context.Background(), ConfigFlags{Role: "hub"}, mapLookup(map[string]string{
			"HUGO_ENV":   "dev",
			"PORT":       "8888",
			"REDIS_HOST": "10.0.0.5",
			"REDIS_PORT": "6380",
		}))
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.ListenAddr != ":8888" {
			t.Errorf("ListenAddr = %q, want :8888", cfg.ListenAddr)
		}
		if cfg.RedisURL != "redis://10.0.0.5:6380/0" {
			t.Errorf("RedisURL = %q, want redis://10.0.0.5:6380/0", cfg.RedisURL)
		}
	})

	t.Run("explicit_missing_env_file_errors", func(t *testing.T) {
		_, _, err := LoadConfig(context.Background(), ConfigFlags{
			Role:    "api",
			EnvFile: filepath.Join(tmp, "missing.env"),
		}, mapLookup(nil))
		if err == nil {
			t.Fatalf("expected error for missing explicit --env-file")
		}
	})

	t.Run("cloud_env_with_gcp_project_builds_gsm_router", func(t *testing.T) {
		cfg, sec, err := LoadConfig(context.Background(), ConfigFlags{Role: "api"}, mapLookup(map[string]string{
			"HUGO_ENV":             "dev",
			"GOOGLE_CLOUD_PROJECT": "demo-project",
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-dev-database-url"}`,
			"DATABASE_URL":         "postgres://u:p@127.0.0.1:5432/hugo",
		}))
		if err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if cfg.GCPProject != "demo-project" || cfg.SecretIDs["DATABASE_URL"] != "hugo-dev-database-url" {
			t.Errorf("GCPProject/SecretIDs = (%q, %v)", cfg.GCPProject, cfg.SecretIDs)
		}
		if _, ok := sec.(*routingSecrets); !ok {
			t.Errorf("expected *routingSecrets in non-local cloud env, got %T", sec)
		}
	})
}

func TestRouterMatchesOpenAPISpecAndStrictHandler(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}

	var middlewareCalled atomic.Bool
	application, err := New(
		context.Background(),
		Config{
			Role:              RoleAPI,
			Env:               "test",
			RateLimitRequests: 100,
			RateLimitWindow:   time.Minute,
		},
		WithTelemetry(testTelemetry(t, "hugo-cloud-api", nil)),
		WithRegistrations(func(a *App) {
			a.Repos.Register("bots", "fake-bots-repo")
			a.APIMiddlewares = append(a.APIMiddlewares, func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					middlewareCalled.Store(true)
					next.ServeHTTP(w, r)
				})
			})
		}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	if got, ok := application.Repos.Lookup("bots"); !ok || got != "fake-bots-repo" {
		t.Errorf("Repos.Lookup(bots) = (%v, %v), want (fake-bots-repo, true)", got, ok)
	}

	// Verify chi.Walk matches every OpenAPI primary route + {GET /healthz, /readyz, /version} with zero drift.
	mounted := make(map[string]bool)
	err = chi.Walk(application.Router, func(method, route string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		mounted[method+" "+route] = true
		return nil
	})
	if err != nil {
		t.Fatalf("chi.Walk: %v", err)
	}

	expected := map[string]bool{
		"GET /healthz": true,
		"GET /readyz":  true,
		"GET /version": true,
	}
	for path, item := range spec.Paths.Map() {
		for method := range item.Operations() {
			expected[strings.ToUpper(method)+" "+path] = true
		}
	}

	for key := range expected {
		if !mounted[key] {
			t.Errorf("missing expected OpenAPI/internal route on API router: %s", key)
		}
	}
	for key := range mounted {
		if !expected[key] {
			t.Errorf("undocumented extra route registered on API router: %s", key)
		}
	}

	// Verify GET /api/v1/bots returns 501 application/problem+json with x-ticket: API-BOTS.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil)
	rec := httptest.NewRecorder()
	application.Router.ServeHTTP(rec, req)

	if !middlewareCalled.Load() {
		t.Errorf("expected APIMiddlewares registered via wire callback to execute")
	}
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("GET /api/v1/bots status = %d, want 501 (body=%s)", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Errorf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
	}
	if got := rec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}
	if got := rec.Header().Get(buildinfo.HeaderCommit); got != buildinfo.ShortHash() {
		t.Errorf("X-Hugo-Commit = %q, want %q", got, buildinfo.ShortHash())
	}
	if got := rec.Header().Get("X-Ticket"); got != "API-BOTS" {
		t.Errorf("X-Ticket = %q, want API-BOTS", got)
	}
	var problem map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("unmarshal 501 problem: %v", err)
	}
	if problem["code"] != "not_implemented" || problem["x-ticket"] != "API-BOTS" {
		t.Errorf("problem payload = %#v, want code=not_implemented x-ticket=API-BOTS", problem)
	}

	// Verify custom 404 returns RFC 9457 application/problem+json.
	req404 := httptest.NewRequest(http.MethodGet, "/does-not-exist", nil)
	rec404 := httptest.NewRecorder()
	application.Router.ServeHTTP(rec404, req404)
	if rec404.Code != http.StatusNotFound {
		t.Errorf("404 status = %d, want 404", rec404.Code)
	}
	if ct := rec404.Header().Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Errorf("404 Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
	}

	// Verify HEAD /healthz (200) and POST /healthz (405).
	recHead := httptest.NewRecorder()
	application.Router.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/healthz", nil))
	if recHead.Code != http.StatusOK || recHead.Body.Len() != 0 {
		t.Errorf("HEAD /healthz = (%d, len=%d), want (200, 0)", recHead.Code, recHead.Body.Len())
	}
	recPost := httptest.NewRecorder()
	application.Router.ServeHTTP(recPost, httptest.NewRequest(http.MethodPost, "/healthz", nil))
	if recPost.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /healthz status = %d, want 405", recPost.Code)
	}

	// Verify panic recovery via httpx.RecoverWithLogger.
	application.Router.Get("/panic-test", func(http.ResponseWriter, *http.Request) {
		panic("boom-secret-value")
	})
	recPanic := httptest.NewRecorder()
	application.Router.ServeHTTP(recPanic, httptest.NewRequest(http.MethodGet, "/panic-test", nil))
	if recPanic.Code != http.StatusInternalServerError {
		t.Errorf("panic status = %d, want 500", recPanic.Code)
	}
	if strings.Contains(recPanic.Body.String(), "boom-secret-value") {
		t.Errorf("panic response leaked panic text: %s", recPanic.Body.String())
	}
}

func TestReadyzChecksAndRedisPing(t *testing.T) {
	t.Run("readyz_aggregates_checks_without_leaking_error_strings", func(t *testing.T) {
		var failCheck atomic.Bool
		application, err := New(
			context.Background(),
			Config{Role: RoleScheduler, Env: "test"},
			WithTelemetry(testTelemetry(t, "hugo-cloud-scheduler", nil)),
			WithRegistrations(func(a *App) {
				a.AddReadinessCheck("postgres", func(context.Context) error {
					if failCheck.Load() {
						return errors.New("postgres://hugo:topsecret@postgres:5432/hugo connection refused")
					}
					return nil
				})
				a.AddReadinessCheck("redis", func(context.Context) error { return nil })
			}),
		)
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}

		// Healthy case.
		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /readyz = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "no-store") {
			t.Errorf("Cache-Control = %q, want no-store", got)
		}

		// Unhealthy case must return 503 and never leak DSN/secret text.
		failCheck.Store(true)
		recFail := httptest.NewRecorder()
		application.Router.ServeHTTP(recFail, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if recFail.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET /readyz failing = %d, want 503", recFail.Code)
		}
		if strings.Contains(recFail.Body.String(), "topsecret") {
			t.Errorf("GET /readyz leaked error details: %s", recFail.Body.String())
		}
		var payload map[string]any
		if err := json.Unmarshal(recFail.Body.Bytes(), &payload); err != nil {
			t.Fatalf("unmarshal readyz: %v", err)
		}
		if payload["status"] != "not_ready" {
			t.Errorf("readyz status = %v, want not_ready", payload["status"])
		}

		// HEAD /readyz returns 503 with empty body.
		recHead := httptest.NewRecorder()
		application.Router.ServeHTTP(recHead, httptest.NewRequest(http.MethodHead, "/readyz", nil))
		if recHead.Code != http.StatusServiceUnavailable || recHead.Body.Len() != 0 {
			t.Errorf("HEAD /readyz = (%d, len=%d), want (503, 0)", recHead.Code, recHead.Body.Len())
		}
	})

	t.Run("pingRedis_resp_handshake_and_auth_redaction", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("net.Listen: %v", err)
		}
		defer func() { _ = ln.Close() }()

		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				go func(c net.Conn) {
					defer func() { _ = c.Close() }()
					r := bufio.NewReader(c)
					for {
						cmd, readErr := readRESPArray(r)
						if readErr != nil || len(cmd) == 0 {
							return
						}
						switch strings.ToUpper(cmd[0]) {
						case "AUTH":
							if len(cmd) >= 2 && cmd[len(cmd)-1] == "goodpass" {
								_, _ = c.Write([]byte("+OK\r\n"))
							} else {
								_, _ = c.Write([]byte("-WRONGPASS invalid\r\n"))
								return
							}
						case "PING":
							_, _ = c.Write([]byte("+PONG\r\n"))
							return
						}
					}
				}(conn)
			}
		}()

		if err := pingRedis(context.Background(), "redis://"+ln.Addr().String()+"/0"); err != nil {
			t.Errorf("pingRedis no-auth: %v", err)
		}
		if err := pingRedis(context.Background(), "redis://:goodpass@"+ln.Addr().String()+"/0"); err != nil {
			t.Errorf("pingRedis with auth: %v", err)
		}
		badErr := pingRedis(context.Background(), "redis://:SuperSecretBadPass@"+ln.Addr().String()+"/0")
		if badErr == nil {
			t.Fatalf("expected auth error for bad password")
		}
		if strings.Contains(badErr.Error(), "SuperSecretBadPass") {
			t.Errorf("pingRedis leaked password in error: %v", badErr)
		}
	})
}

func readRESPArray(r *bufio.Reader) ([]string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return nil, err
	}
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "*") {
		return nil, fmt.Errorf("unexpected header %q", line)
	}
	var count int
	if _, err := fmt.Sscanf(line[1:], "%d", &count); err != nil {
		return nil, err
	}
	out := make([]string, 0, count)
	for i := 0; i < count; i++ {
		if _, err := r.ReadString('\n'); err != nil {
			return nil, err
		}
		val, err := r.ReadString('\n')
		if err != nil {
			return nil, err
		}
		out = append(out, strings.TrimSuffix(strings.TrimSuffix(val, "\n"), "\r"))
	}
	return out, nil
}

func TestRoleRunnersAndGracefulShutdown(t *testing.T) {
	var logBuf bytes.Buffer
	runnerStarted := make(chan struct{})
	var runnerCanceled atomic.Bool
	var closerRan atomic.Bool

	application, err := New(
		context.Background(),
		Config{Role: RoleWorker, Env: "test"},
		WithTelemetry(testTelemetry(t, "hugo-cloud-worker", &logBuf)),
		WithClock(ports.RealClock{}),
		WithRegistrations(func(a *App) {
			a.AddRoleRunner(RoleWorker, func(ctx context.Context) error {
				close(runnerStarted)
				<-ctx.Done()
				runnerCanceled.Store(true)
				return ctx.Err()
			})
			a.AddCloser(func(context.Context) error {
				closerRan.Store(true)
				return nil
			})
		}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- application.ServeListener(ctx, ln)
	}()

	select {
	case <-runnerStarted:
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for RoleWorker runner to start")
	}

	resp, err := http.Get("http://" + ln.Addr().String() + "/version")
	if err != nil {
		t.Fatalf("GET /version: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("GET /version status = %d, want 200", resp.StatusCode)
	}

	cancel()
	select {
	case serveErr := <-done:
		if serveErr != nil {
			t.Fatalf("ServeListener returned error on graceful shutdown: %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("timed out waiting for graceful shutdown")
	}

	if !runnerCanceled.Load() {
		t.Errorf("expected worker RoleRunner to observe context cancellation")
	}
	if !closerRan.Load() {
		t.Errorf("expected registered Closer to run on shutdown")
	}

	logs := logBuf.String()
	if !strings.Contains(logs, `"msg":"inf.inf_cloud_skeleton"`) || !strings.Contains(logs, `"outcome":"listening"`) || !strings.Contains(logs, `"outcome":"shutdown"`) {
		t.Errorf("expected structured inf.inf_cloud_skeleton listening+shutdown logs, got:\n%s", logs)
	}
}
