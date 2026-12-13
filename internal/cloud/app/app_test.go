package app

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	secretsgsm "github.com/hugo-ai/hugo/internal/secrets/gsm"
	"github.com/hugo-ai/hugo/internal/store/migrate"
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
	plannedSpec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec (planned): %v", err)
	}
	if pi := plannedSpec.Paths.Find("/api/v1/platform/otel/status"); pi != nil && pi.Get != nil {
		if pi.Get.Extensions == nil {
			pi.Get.Extensions = map[string]any{}
		}
		pi.Get.Extensions["x-status"] = gen.StatusPlanned
		pi.Get.Extensions["x-ticket"] = "CR-014"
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
			a.PlannedSpec = plannedSpec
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

	// Verify planned GET /api/v1/platform/otel/status returns 501 application/problem+json with x-ticket: CR-014.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/platform/otel/status", nil)
	rec := httptest.NewRecorder()
	application.Router.ServeHTTP(rec, req)

	if !middlewareCalled.Load() {
		t.Errorf("expected APIMiddlewares registered via wire callback to execute")
	}
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("GET /api/v1/platform/otel/status status = %d, want 501 (body=%s)", rec.Code, rec.Body.String())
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
	if got := rec.Header().Get("X-Ticket"); got != "CR-014" {
		t.Errorf("X-Ticket = %q, want CR-014", got)
	}
	var problem map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil {
		t.Fatalf("unmarshal 501 problem: %v", err)
	}
	if problem["code"] != "not_implemented" || problem["x-ticket"] != "CR-014" {
		t.Errorf("problem payload = %#v, want code=not_implemented x-ticket=CR-014", problem)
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
	waitServe := sync.OnceValue(func() error {
		select {
		case err := <-done:
			return err
		case <-time.After(3 * time.Second):
			return errors.New("timed out waiting for graceful shutdown")
		}
	})
	t.Cleanup(func() {
		cancel()
		_ = ln.Close()
		_ = waitServe()
	})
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
	if serveErr := waitServe(); serveErr != nil {
		t.Fatalf("ServeListener returned error on graceful shutdown: %v", serveErr)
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

type fakeGSMBackend struct {
	secrets map[string]string
	denied  map[string]error
	calls   []string
}

func (f *fakeGSMBackend) AccessLatest(_ context.Context, _, secretID string) (string, error) {
	f.calls = append(f.calls, secretID)
	if err, ok := f.denied[secretID]; ok {
		return "", err
	}
	if v, ok := f.secrets[secretID]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (f *fakeGSMBackend) AddVersion(_ context.Context, _, secretID, payload string) error {
	if f.secrets == nil {
		f.secrets = make(map[string]string)
	}
	f.secrets[secretID] = payload
	return nil
}

func TestLoadConfigGSMResolution(t *testing.T) {
	t.Run("gke_secret_ids_json_populates_database_and_redis_urls", func(t *testing.T) {
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": "postgres://hugo:gsm-db-pass@10.20.0.2:5432/hugo?sslmode=require",
				"hugo-redis-url":    "rediss://:gsm-redis-pass@10.20.0.3:6378/0",
			},
		}
		cfg, _, err := LoadConfigWithOptions(
			context.Background(),
			ConfigFlags{Role: "api"},
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url","REDIS_URL":"hugo-redis-url"}`,
				"REDIS_HOST":           "10.0.0.99",
				"REDIS_PORT":           "6379",
			}),
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("LoadConfigWithOptions: %v", err)
		}
		if cfg.DatabaseURL != "postgres://hugo:gsm-db-pass@10.20.0.2:5432/hugo?sslmode=require" {
			t.Errorf("DatabaseURL = %q, want GSM value", cfg.DatabaseURL)
		}
		if cfg.RedisURL != "rediss://:gsm-redis-pass@10.20.0.3:6378/0" {
			t.Errorf("RedisURL = %q, want GSM value (must beat plaintext REDIS_HOST)", cfg.RedisURL)
		}
	})

	t.Run("gke_manifest_alias_keys_resolved", func(t *testing.T) {
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"hugo-postgres-url": "postgres://hugo:alias-db@10.20.0.4:5432/hugo",
				"hugo-redis-url":    "rediss://:alias-redis@10.20.0.5:6378/0",
			},
		}
		cfg, _, err := LoadConfigWithOptions(
			context.Background(),
			ConfigFlags{Role: "worker"},
			mapLookup(map[string]string{
				"HUGO_ENV":             "staging",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"postgres_url":"hugo-postgres-url","redis_url":"hugo-redis-url"}`,
			}),
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("LoadConfigWithOptions: %v", err)
		}
		if cfg.DatabaseURL != "postgres://hugo:alias-db@10.20.0.4:5432/hugo" {
			t.Errorf("DatabaseURL = %q, want alias GSM value", cfg.DatabaseURL)
		}
		if cfg.RedisURL != "rediss://:alias-redis@10.20.0.5:6378/0" {
			t.Errorf("RedisURL = %q, want alias GSM value", cfg.RedisURL)
		}
	})

	t.Run("hub_role_skips_database_url_gsm_lookup", func(t *testing.T) {
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"hugo-redis-url": "rediss://:hub-redis@10.20.0.6:6378/0",
			},
			denied: map[string]error{
				"hugo-database-url": errors.New("403 permission denied"),
			},
		}
		cfg, _, err := LoadConfigWithOptions(
			context.Background(),
			ConfigFlags{Role: "hub"},
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url","REDIS_URL":"hugo-redis-url"}`,
			}),
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("LoadConfigWithOptions(hub): %v", err)
		}
		if cfg.DatabaseURL != "" {
			t.Errorf("hub DatabaseURL = %q, want empty", cfg.DatabaseURL)
		}
		if cfg.RedisURL != "rediss://:hub-redis@10.20.0.6:6378/0" {
			t.Errorf("hub RedisURL = %q, want GSM value", cfg.RedisURL)
		}
	})

	t.Run("explicit_gsm_ref_in_env_resolved", func(t *testing.T) {
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"custom-db-secret":    "postgres://hugo:ref-db@10.20.0.7:5432/hugo",
				"custom-redis-secret": "rediss://:ref-redis@10.20.0.8:6378/0",
			},
		}
		cfg, _, err := LoadConfigWithOptions(
			context.Background(),
			ConfigFlags{Role: "scheduler"},
			mapLookup(map[string]string{
				"HUGO_ENV":             "prod",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"DATABASE_URL":         "gsm:custom-db-secret",
				"REDIS_URL":            "gsm:custom-redis-secret",
			}),
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("LoadConfigWithOptions(gsm refs): %v", err)
		}
		if cfg.DatabaseURL != "postgres://hugo:ref-db@10.20.0.7:5432/hugo" {
			t.Errorf("DatabaseURL = %q, want resolved gsm ref", cfg.DatabaseURL)
		}
		if cfg.RedisURL != "rediss://:ref-redis@10.20.0.8:6378/0" {
			t.Errorf("RedisURL = %q, want resolved gsm ref", cfg.RedisURL)
		}
	})

	t.Run("gsm_fetch_error_fails_loudly", func(t *testing.T) {
		backend := &fakeGSMBackend{secrets: map[string]string{}}
		_, _, err := LoadConfigWithOptions(
			context.Background(),
			ConfigFlags{Role: "api"},
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"REDIS_URL":"hugo-redis-url"}`,
				"REDIS_HOST":           "10.0.0.99",
			}),
			WithGSMBackend(backend),
		)
		if err == nil {
			t.Fatalf("expected error when mapped GSM secret is missing")
		}
	})

	t.Run("redis_ca_cert_resolved_from_gsm_ref_and_secret_ids_json", func(t *testing.T) {
		const fakePEM = "-----BEGIN CERTIFICATE-----\nTESTCERTDATA\n-----END CERTIFICATE-----"
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"hugo-redis-url":     "rediss://:pass@10.20.0.9:6378/0",
				"hugo-redis-ca-cert": fakePEM,
				"custom-redis-ca":    fakePEM,
			},
		}

		// Resolved via HUGO_SECRET_IDS_JSON ("REDIS_CA_CERT").
		cfg, _, err := LoadConfigWithOptions(
			context.Background(),
			ConfigFlags{Role: "hub"},
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"REDIS_URL":"hugo-redis-url","REDIS_CA_CERT":"hugo-redis-ca-cert"}`,
			}),
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("LoadConfigWithOptions(REDIS_CA_CERT map): %v", err)
		}
		if cfg.RedisTLSCAPEM != fakePEM {
			t.Errorf("RedisTLSCAPEM = %q, want GSM PEM", cfg.RedisTLSCAPEM)
		}

		// Resolved via HUGO_SECRET_IDS_JSON lowercase alias ("redis_ca_cert").
		cfgAlias, _, err := LoadConfigWithOptions(
			context.Background(),
			ConfigFlags{Role: "api"},
			mapLookup(map[string]string{
				"HUGO_ENV":             "staging",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"redis_url":"hugo-redis-url","redis_ca_cert":"hugo-redis-ca-cert"}`,
			}),
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("LoadConfigWithOptions(redis_ca_cert alias): %v", err)
		}
		if cfgAlias.RedisTLSCAPEM != fakePEM {
			t.Errorf("RedisTLSCAPEM (alias) = %q, want GSM PEM", cfgAlias.RedisTLSCAPEM)
		}

		// Resolved via explicit gsm:<id> in REDIS_CA_CERT and REDIS_CA_PEM.
		for _, envKey := range []string{"REDIS_CA_CERT", "REDIS_CA_PEM"} {
			cfgRef, _, err := LoadConfigWithOptions(
				context.Background(),
				ConfigFlags{Role: "worker"},
				mapLookup(map[string]string{
					"HUGO_ENV":             "prod",
					"GOOGLE_CLOUD_PROJECT": "demo-project",
					"REDIS_URL":            "gsm:hugo-redis-url",
					envKey:                 "gsm:custom-redis-ca",
				}),
				WithGSMBackend(backend),
			)
			if err != nil {
				t.Fatalf("LoadConfigWithOptions(%s=gsm:...): %v", envKey, err)
			}
			if cfgRef.RedisTLSCAPEM != fakePEM {
				t.Errorf("%s gsm ref RedisTLSCAPEM = %q, want GSM PEM", envKey, cfgRef.RedisTLSCAPEM)
			}
		}
	})
}

func TestReadyzPendingMigrations(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "readyz-migrations.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	t.Cleanup(func() { _ = runner.Close() })

	application, err := New(
		ctx,
		Config{Role: RoleAPI, Env: "test"},
		WithTelemetry(testTelemetry(t, "hugo-cloud-api", nil)),
		WithRegistrations(func(a *App) {
			a.AddReadinessCheck("postgres", func(checkCtx context.Context) error {
				return checkMigrationsReady(checkCtx, runner)
			})
		}),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	// Before migrations run: /readyz must fail with 503.
	recPending := httptest.NewRecorder()
	application.Router.ServeHTTP(recPending, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recPending.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET /readyz with pending migrations = %d, want 503 (body=%s)", recPending.Code, recPending.Body.String())
	}
	var pendingPayload map[string]any
	if err := json.Unmarshal(recPending.Body.Bytes(), &pendingPayload); err != nil {
		t.Fatalf("unmarshal pending readyz: %v", err)
	}
	if pendingPayload["status"] != "not_ready" {
		t.Errorf("readyz status with pending migrations = %v, want not_ready", pendingPayload["status"])
	}

	// Apply migrations: /readyz must flip to 200 OK.
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("runner.Up: %v", err)
	}
	recApplied := httptest.NewRecorder()
	application.Router.ServeHTTP(recApplied, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if recApplied.Code != http.StatusOK {
		t.Fatalf("GET /readyz after migrations applied = %d, want 200 (body=%s)", recApplied.Code, recApplied.Body.String())
	}
}

func TestUninterceptedRouteUsesConcreteUnimplementedNoPanic(t *testing.T) {
	spec, err := gen.GetSpec()
	if err != nil {
		t.Fatalf("gen.GetSpec: %v", err)
	}
	// Deep-copy via JSON round-trip so mutating x-status never touches the cached spec.
	raw, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	specCopy := *spec
	if err := json.Unmarshal(raw, &specCopy); err != nil {
		t.Fatalf("unmarshal spec copy: %v", err)
	}
	botsItem := specCopy.Paths.Find("/api/v1/bots")
	if botsItem == nil || botsItem.Get == nil {
		t.Fatalf("expected GET /api/v1/bots in spec")
	}
	if botsItem.Get.Extensions == nil {
		botsItem.Get.Extensions = map[string]any{}
	}
	botsItem.Get.Extensions["x-status"] = "implemented"

	application, err := New(
		context.Background(),
		Config{Role: RoleAPI, Env: "test"},
		WithTelemetry(testTelemetry(t, "hugo-cloud-api", nil)),
		WithPlannedSpec(&specCopy),
	)
	if err != nil {
		t.Fatalf("app.New: %v", err)
	}

	rec := httptest.NewRecorder()
	application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/bots", nil))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("unintercepted route status = %d, want 501 (must not panic to 500; body=%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}
	if got := rec.Header().Get("X-Ticket"); got != "" {
		t.Errorf("X-Ticket = %q, want empty (gen.PlannedMiddleware must not have answered)", got)
	}
	if ct := rec.Header().Get("Content-Type"); strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("Content-Type = %q, want the concrete gen.Unimplemented response, not the planned problem+json", ct)
	}
	if strings.Contains(rec.Body.String(), "x-ticket") {
		t.Errorf("body carries the planned x-ticket marker: %s", rec.Body.String())
	}
}

func TestPingRedisTLSWithPrivateCA(t *testing.T) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate CA key: %v", err)
	}
	now := time.Now()
	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "hugo-test-memorystore-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create CA cert: %v", err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatalf("parse CA cert: %v", err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caFile := filepath.Join(t.TempDir(), "memorystore-ca.pem")
	if err := os.WriteFile(caFile, caPEM, 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}

	srvKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate server key: %v", err)
	}
	srvTemplate := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "redis.internal"},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"redis.internal"},
	}
	srvDER, err := x509.CreateCertificate(rand.Reader, srvTemplate, caCert, &srvKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create server cert: %v", err)
	}
	srvCert := tls.Certificate{
		Certificate: [][]byte{srvDER},
		PrivateKey:  srvKey,
	}

	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{srvCert},
		MinVersion:   tls.VersionTLS12,
	})
	if err != nil {
		t.Fatalf("tls.Listen: %v", err)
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
						_, _ = c.Write([]byte("+OK\r\n"))
					case "PING":
						_, _ = c.Write([]byte("+PONG\r\n"))
						return
					}
				}
			}(conn)
		}
	}()

	baseURL := "rediss://:memstore-auth@" + ln.Addr().String() + "/0"

	// Without custom CA, verification must fail.
	if err := pingRedisWithTLS(context.Background(), baseURL, "", ""); err == nil {
		t.Fatalf("expected rediss:// handshake without custom private CA to fail")
	}

	// Inline PEM (REDIS_CA_CERT) must succeed.
	if err := pingRedisWithTLS(context.Background(), baseURL, "", string(caPEM)); err != nil {
		t.Errorf("pingRedisWithTLS(inline PEM) failed: %v", err)
	}

	// Escaped single-line PEM (REDIS_CA_PEM) must succeed.
	escapedPEM := strings.ReplaceAll(string(caPEM), "\n", `\n`)
	if err := pingRedisWithTLS(context.Background(), baseURL, "", escapedPEM); err != nil {
		t.Errorf("pingRedisWithTLS(escaped PEM) failed: %v", err)
	}

	// CA file path (REDIS_TLS_CA_FILE) must succeed.
	if err := pingRedisWithTLS(context.Background(), baseURL, caFile, ""); err != nil {
		t.Errorf("pingRedisWithTLS(CA file) failed: %v", err)
	}

	// URL ?cacert= query param must succeed.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert="+url.QueryEscape(caFile), "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?cacert) failed: %v", err)
	}

	// URL ?sslrootcert=&servername= query params must succeed.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?sslrootcert="+url.QueryEscape(caFile)+"&servername=redis.internal", "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?sslrootcert&servername) failed: %v", err)
	}

	// Zero-disk-file options for readOnlyRootFilesystem: true containers:
	caB64Std := base64.StdEncoding.EncodeToString(caPEM)
	caB64URL := base64.RawURLEncoding.EncodeToString(caPEM)

	// ?cacert_b64= with standard base64 (percent-escaped) and raw unescaped '+' forms.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert_b64="+url.QueryEscape(caB64Std), "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?cacert_b64 std) failed: %v", err)
	}
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert_b64="+caB64Std, "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?cacert_b64 unescaped) failed: %v", err)
	}
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert_b64="+caB64URL, "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?cacert_b64 rawurl) failed: %v", err)
	}

	// ?cacert_pem= inline PEM with zero disk files.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert_pem="+url.QueryEscape(string(caPEM)), "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?cacert_pem) failed: %v", err)
	}

	// Auto-detect inline PEM and base64 PEM inside ?cacert= / ?sslrootcert= without disk files.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert="+url.QueryEscape(string(caPEM)), "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?cacert inline PEM) failed: %v", err)
	}
	if err := pingRedisWithTLS(context.Background(), baseURL+"?sslrootcert="+caB64URL, "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?sslrootcert base64 PEM) failed: %v", err)
	}

	// Base64-encoded PEM via REDIS_CA_CERT / REDIS_CA_PEM (e.g. from Secret Manager).
	if err := pingRedisWithTLS(context.Background(), baseURL, "", caB64Std); err != nil {
		t.Errorf("pingRedisWithTLS(env base64 PEM) failed: %v", err)
	}

	// Explicit ?insecure_skip_verify=true and ?sslmode=require (no CA) must succeed.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?insecure_skip_verify=true", "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?insecure_skip_verify=true) failed: %v", err)
	}
	if err := pingRedisWithTLS(context.Background(), baseURL+"?sslmode=require", "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?sslmode=require) failed: %v", err)
	}

	// ?sslmode=verify-ca verifies the CA chain without requiring hostname match.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert_b64="+caB64URL+"&sslmode=verify-ca&servername=other.internal", "", ""); err != nil {
		t.Errorf("pingRedisWithTLS(?sslmode=verify-ca) failed: %v", err)
	}
	// ?sslmode=verify-ca without a trusted CA must still reject untrusted certs.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?sslmode=verify-ca", "", ""); err == nil {
		t.Errorf("expected ?sslmode=verify-ca without trusted CA to fail")
	}

	// Invalid ?cacert_b64= and nonexistent file path must fail cleanly.
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert_b64=not-valid-base64!!!", "", ""); err == nil {
		t.Errorf("expected invalid ?cacert_b64 to fail")
	}
	if err := pingRedisWithTLS(context.Background(), baseURL+"?cacert=/nonexistent/ca.pem", "", ""); err == nil {
		t.Errorf("expected missing ?cacert file path to fail")
	}
}

func TestResolveDatabaseURLSafetyAndDotenv(t *testing.T) {
	ctx := context.Background()

	t.Run("unset_hugo_env_defaults_to_local_and_skips_gsm", func(t *testing.T) {
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": "postgres://hugo:cloud-pass@10.20.0.2:5432/hugo",
			},
		}
		got, err := ResolveDatabaseURL(
			ctx,
			mapLookup(map[string]string{
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			"", "",
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("ResolveDatabaseURL: %v", err)
		}
		if got != "" {
			t.Errorf("ResolveDatabaseURL with unset HUGO_ENV = %q, want empty", got)
		}
		if len(backend.calls) != 0 {
			t.Errorf("expected 0 GSM calls when HUGO_ENV is unset (defaults to local), got %v", backend.calls)
		}
	})

	t.Run("env_override_local_beats_caller_dev_and_skips_gsm", func(t *testing.T) {
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": "postgres://hugo:cloud-pass@10.20.0.2:5432/hugo",
			},
		}
		got, err := ResolveDatabaseURL(
			ctx,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			"local", "",
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("ResolveDatabaseURL: %v", err)
		}
		if got != "" {
			t.Errorf("ResolveDatabaseURL(envOverride=local) = %q, want empty", got)
		}
		if len(backend.calls) != 0 {
			t.Errorf("expected 0 GSM calls when --env local overrides HUGO_ENV=dev, got %v", backend.calls)
		}
	})

	t.Run("env_override_dev_beats_caller_local_and_resolves_gsm", func(t *testing.T) {
		const want = "postgres://hugo:dev-pass@10.20.0.3:5432/hugo?sslmode=require"
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": want,
			},
		}
		got, err := ResolveDatabaseURL(
			ctx,
			mapLookup(map[string]string{
				"HUGO_ENV":             "local",
				"GOOGLE_CLOUD_PROJECT": "demo-project",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			"dev", "",
			WithGSMBackend(backend),
		)
		if err != nil {
			t.Fatalf("ResolveDatabaseURL: %v", err)
		}
		if got != want {
			t.Errorf("ResolveDatabaseURL(envOverride=dev) = %q, want %q", got, want)
		}
	})

	t.Run("dotenv_gsm_ref_and_project_expanded_via_env_file_and_hugo_env_file", func(t *testing.T) {
		const want = "postgres://hugo:dotenv-gsm@10.20.0.4:5432/hugo?sslmode=require"
		envFile := filepath.Join(t.TempDir(), "cloud.env")
		content := "GOOGLE_CLOUD_PROJECT=dotenv-project\nDATABASE_URL=gsm:dotenv-db-secret\n"
		if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
			t.Fatalf("write envFile: %v", err)
		}
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"dotenv-db-secret": want,
			},
		}

		// Via explicit envFileOverride (--env-file).
		got, err := ResolveDatabaseURL(ctx, mapLookup(nil), "", envFile, WithGSMBackend(backend))
		if err != nil {
			t.Fatalf("ResolveDatabaseURL(--env-file): %v", err)
		}
		if got != want {
			t.Errorf("ResolveDatabaseURL(--env-file) = %q, want %q", got, want)
		}

		// Via HUGO_ENV_FILE environment variable.
		gotEnvFile, err := ResolveDatabaseURL(ctx, mapLookup(map[string]string{
			"HUGO_ENV_FILE": envFile,
		}), "", "", WithGSMBackend(backend))
		if err != nil {
			t.Fatalf("ResolveDatabaseURL(HUGO_ENV_FILE): %v", err)
		}
		if gotEnvFile != want {
			t.Errorf("ResolveDatabaseURL(HUGO_ENV_FILE) = %q, want %q", gotEnvFile, want)
		}
	})

	t.Run("dotenv_non_local_env_and_secret_ids_resolves_gsm", func(t *testing.T) {
		const want = "postgres://hugo:dotenv-mapped@10.20.0.5:5432/hugo"
		envFile := filepath.Join(t.TempDir(), "dev.env")
		content := "HUGO_ENV=dev\nGOOGLE_CLOUD_PROJECT=dotenv-project\nHUGO_SECRET_IDS_JSON={\"DATABASE_URL\":\"dotenv-mapped-db\"}\n"
		if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
			t.Fatalf("write envFile: %v", err)
		}
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"dotenv-mapped-db": want,
			},
		}
		got, err := ResolveDatabaseURL(ctx, mapLookup(nil), "", envFile, WithGSMBackend(backend))
		if err != nil {
			t.Fatalf("ResolveDatabaseURL(dotenv secret_ids): %v", err)
		}
		if got != want {
			t.Errorf("ResolveDatabaseURL(dotenv secret_ids) = %q, want %q", got, want)
		}
	})

	t.Run("dotenv_plaintext_database_url_returned_without_gsm_call", func(t *testing.T) {
		const want = "postgres://hugo:plain@10.20.0.6:5432/hugo"
		envFile := filepath.Join(t.TempDir(), "plain.env")
		content := "HUGO_ENV=dev\nGOOGLE_CLOUD_PROJECT=dotenv-project\nHUGO_SECRET_IDS_JSON={\"DATABASE_URL\":\"should-not-call\"}\nDATABASE_URL=" + want + "\n"
		if err := os.WriteFile(envFile, []byte(content), 0o600); err != nil {
			t.Fatalf("write envFile: %v", err)
		}
		backend := &fakeGSMBackend{
			secrets: map[string]string{
				"should-not-call": "postgres://wrong",
			},
		}
		got, err := ResolveDatabaseURL(ctx, mapLookup(nil), "", envFile, WithGSMBackend(backend))
		if err != nil {
			t.Fatalf("ResolveDatabaseURL(dotenv plaintext): %v", err)
		}
		if got != want {
			t.Errorf("ResolveDatabaseURL(dotenv plaintext) = %q, want %q", got, want)
		}
		if len(backend.calls) != 0 {
			t.Errorf("expected 0 GSM calls when dotenv supplies plaintext DATABASE_URL, got %v", backend.calls)
		}
	})
}

// fakeSecretsStore is an injected ports.Secrets: env: refs read env, gsm: refs
// read gsm and are recorded.
type fakeSecretsStore struct {
	env      map[string]string
	gsm      map[string]string
	gsmCalls []string
}

func (f *fakeSecretsStore) Get(_ context.Context, ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == ports.SecretSchemeGSM {
		f.gsmCalls = append(f.gsmCalls, parsed.Key)
		if v, ok := f.gsm[parsed.Key]; ok {
			return v, nil
		}
		return "", ports.ErrNotFound
	}
	if v, ok := f.env[parsed.Key]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (f *fakeSecretsStore) Put(context.Context, string, string) error { return nil }

func TestLoadConfigRoleGuardsAndExplicitGSMRefs(t *testing.T) {
	ctx := context.Background()

	t.Run("AC1_hub_ignores_database_url_gsm_ref_and_plaintext", func(t *testing.T) {
		backend := &fakeGSMBackend{
			secrets: map[string]string{"hugo-redis-url": "rediss://:hub@10.20.0.6:6378/0"},
			denied:  map[string]error{"hub-db": errors.New("permission denied")},
		}
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{
			"HUGO_ENV":             "dev",
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
			"DATABASE_URL":         "gsm:hub-db",
			"REDIS_URL":            "gsm:hugo-redis-url",
		}), WithGSMBackend(backend))
		if err != nil {
			t.Fatalf("LoadConfigWithOptions(hub): %v", err)
		}
		if cfg.DatabaseURL != "" {
			t.Errorf("hub DatabaseURL must stay empty")
		}
		if cfg.RedisURL != "rediss://:hub@10.20.0.6:6378/0" {
			t.Errorf("hub RedisURL not resolved from gsm ref")
		}
		for _, id := range backend.calls {
			if id == "hub-db" {
				t.Errorf("hub must never query Secret Manager for DATABASE_URL, calls=%v", backend.calls)
			}
		}

		cfg, _, err = LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{
			"DATABASE_URL": "postgres://u:p@db:5432/hugo",
		}))
		if err != nil || cfg.DatabaseURL != "" {
			t.Errorf("hub with plaintext DATABASE_URL: err=%v DatabaseURL set=%v, want empty", err, cfg.DatabaseURL != "")
		}
	})

	t.Run("AC1_hub_gsm_database_url_without_project_is_not_an_error", func(t *testing.T) {
		if _, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{
			"DATABASE_URL": "gsm:DATABASE_URL",
		})); err != nil {
			t.Errorf("hub never reads DATABASE_URL, got err=%v", err)
		}
	})

	t.Run("AC2_gsm_ref_without_project_fails_loudly", func(t *testing.T) {
		for _, tc := range []struct {
			role, key string
		}{
			{"api", "DATABASE_URL"},
			{"worker", "DATABASE_URL"},
			{"hub", "REDIS_URL"},
			{"api", "REDIS_CA_PEM"},
		} {
			for _, env := range []string{"local", "dev"} {
				_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: tc.role, EnvName: env}, mapLookup(map[string]string{
					tc.key: "gsm:" + tc.key,
				}))
				if err == nil || !strings.Contains(err.Error(), "GOOGLE_CLOUD_PROJECT") || !strings.Contains(err.Error(), tc.key) {
					t.Errorf("%s/%s/%s: err=%v, want a GOOGLE_CLOUD_PROJECT error naming %s", tc.role, env, tc.key, err, tc.key)
				}
			}
		}
	})

	t.Run("AC2_gsm_ref_in_dotenv_without_project_fails_loudly", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "local.env")
		if err := os.WriteFile(envFile, []byte("DATABASE_URL=gsm:DATABASE_URL\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvFile: envFile}, mapLookup(nil))
		if err == nil || !strings.Contains(err.Error(), "GOOGLE_CLOUD_PROJECT") {
			t.Errorf("err=%v, want a GOOGLE_CLOUD_PROJECT error", err)
		}
	})

	t.Run("AC2_explicit_gsm_ref_resolves_under_env_local_with_project", func(t *testing.T) {
		backend := &fakeGSMBackend{secrets: map[string]string{
			"local-db":          "postgres://hugo:pw@10.20.0.9:5432/hugo",
			"hugo-database-url": "postgres://mapped@10.20.0.10/hugo",
			"hugo-redis-url":    "redis://mapped:6379/0",
		}}
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvName: "local"}, mapLookup(map[string]string{
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
			"DATABASE_URL":         "gsm:local-db",
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url","REDIS_URL":"hugo-redis-url"}`,
		}), WithGSMBackend(backend))
		if err != nil {
			t.Fatalf("LoadConfigWithOptions: %v", err)
		}
		if cfg.DatabaseURL != "postgres://hugo:pw@10.20.0.9:5432/hugo" {
			t.Errorf("explicit gsm: DATABASE_URL not resolved under --env local")
		}
		if cfg.RedisURL != "" {
			t.Errorf("--env local must not use the HUGO_SECRET_IDS_JSON fallback for REDIS_URL")
		}
		if len(backend.calls) != 1 || backend.calls[0] != "local-db" {
			t.Errorf("GSM calls = %v, want only local-db", backend.calls)
		}
	})

	t.Run("AC2_env_local_with_injected_store_skips_implicit_fallback", func(t *testing.T) {
		store := &fakeSecretsStore{
			env: map[string]string{},
			gsm: map[string]string{"hugo-database-url": "postgres://mapped@10.20.0.11/hugo"},
		}
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvName: "local"}, mapLookup(map[string]string{
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
		}), WithLoadSecretsStore(store))
		if err != nil {
			t.Fatalf("LoadConfigWithOptions: %v", err)
		}
		if cfg.DatabaseURL != "" || len(store.gsmCalls) != 0 {
			t.Errorf("--env local + WithLoadSecretsStore: DatabaseURL set=%v gsmCalls=%v, want no fallback", cfg.DatabaseURL != "", store.gsmCalls)
		}

		store.env["DATABASE_URL"] = "gsm:explicit-db"
		store.gsm["explicit-db"] = "postgres://explicit@10.20.0.12/hugo"
		cfg, _, err = LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvName: "local"}, mapLookup(map[string]string{
			"DATABASE_URL": "gsm:explicit-db",
		}), WithLoadSecretsStore(store))
		if err != nil || cfg.DatabaseURL != "postgres://explicit@10.20.0.12/hugo" {
			t.Errorf("--env local + injected store explicit ref: err=%v resolved=%v", err, cfg.DatabaseURL == "postgres://explicit@10.20.0.12/hugo")
		}

		cfg, _, err = LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvName: "dev"}, mapLookup(map[string]string{
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
		}), WithLoadSecretsStore(&fakeSecretsStore{gsm: map[string]string{"hugo-database-url": "postgres://mapped@10.20.0.11/hugo"}}))
		if err != nil || cfg.DatabaseURL != "postgres://mapped@10.20.0.11/hugo" {
			t.Errorf("--env dev + injected store must keep the fallback: err=%v", err)
		}
	})

	t.Run("AC2_unexpanded_gsm_value_is_rejected", func(t *testing.T) {
		store := &fakeSecretsStore{
			env: map[string]string{"REDIS_URL": "gsm:outer"},
			gsm: map[string]string{"outer": "gsm:inner"},
		}
		_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub", EnvName: "dev"}, mapLookup(map[string]string{
			"REDIS_URL": "gsm:outer",
		}), WithLoadSecretsStore(store))
		if err == nil || !strings.Contains(err.Error(), "REDIS_URL") || strings.Contains(err.Error(), "inner") {
			t.Errorf("err=%v, want an unresolved-reference error naming REDIS_URL without the value", err)
		}
	})
}

func TestResolveDatabaseURLPrecedenceTiers(t *testing.T) {
	ctx := context.Background()
	writeEnv := func(t *testing.T, contents string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "x.env")
		if err := os.WriteFile(p, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	cloud := func(extra map[string]string) func(string) (string, bool) {
		m := map[string]string{
			"HUGO_ENV":             "dev",
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
		}
		for k, v := range extra {
			m[k] = v
		}
		return mapLookup(m)
	}
	newBackend := func() *fakeGSMBackend {
		return &fakeGSMBackend{secrets: map[string]string{
			"hugo-database-url": "postgres://mapped@10.0.0.3/hugo",
			"dotenv-db":         "postgres://dotenv@10.0.0.2/hugo",
		}}
	}

	t.Run("AC3b_caller_postgres_beats_dotenv_gsm_and_secret_ids", func(t *testing.T) {
		backend := newBackend()
		got, err := ResolveDatabaseURL(ctx, cloud(map[string]string{"POSTGRES_HOST": "10.9.8.7"}), "", writeEnv(t, "DATABASE_URL=gsm:dotenv-db\n"), WithGSMBackend(backend))
		if err != nil || got != "" || len(backend.calls) != 0 {
			t.Errorf("got=%q err=%v calls=%v, want empty with no GSM call", got, err, backend.calls)
		}
	})

	t.Run("AC3b_dotenv_gsm_ref_beats_dotenv_postgres", func(t *testing.T) {
		backend := newBackend()
		got, err := ResolveDatabaseURL(ctx, cloud(nil), "", writeEnv(t, "POSTGRES_HOST=10.1.1.1\nDATABASE_URL=gsm:dotenv-db\n"), WithGSMBackend(backend))
		if err != nil || got != "postgres://dotenv@10.0.0.2/hugo" {
			t.Errorf("got=%q err=%v, want the dotenv gsm: reference expanded", got, err)
		}
	})

	t.Run("AC3b_dotenv_postgres_beats_plaintext_dotenv_database_url_and_gsm_fallback", func(t *testing.T) {
		backend := newBackend()
		got, err := ResolveDatabaseURL(ctx, cloud(nil), "", writeEnv(t, "POSTGRES_HOST=10.1.1.1\nDATABASE_URL=postgres://u@postgres/hugo\n"), WithGSMBackend(backend))
		if err != nil || got != "" || len(backend.calls) != 0 {
			t.Errorf("got=%q err=%v calls=%v, want empty with no GSM call", got, err, backend.calls)
		}
	})

	t.Run("AC3b_plaintext_dotenv_database_url_beats_gsm_fallback", func(t *testing.T) {
		backend := newBackend()
		got, err := ResolveDatabaseURL(ctx, cloud(nil), "", writeEnv(t, "DATABASE_URL=postgres://u@file/hugo\n"), WithGSMBackend(backend))
		if err != nil || got != "postgres://u@file/hugo" || len(backend.calls) != 0 {
			t.Errorf("got=%q err=%v calls=%v", got, err, backend.calls)
		}
	})

	t.Run("AC3b_gsm_fallback_only_outside_local", func(t *testing.T) {
		backend := newBackend()
		got, err := ResolveDatabaseURL(ctx, cloud(nil), "", "", WithGSMBackend(backend))
		if err != nil || got != "postgres://mapped@10.0.0.3/hugo" {
			t.Errorf("dev fallback got=%q err=%v", got, err)
		}
		got, err = ResolveDatabaseURL(ctx, cloud(nil), "LOCAL", "", WithLoadSecretsStore(&fakeSecretsStore{gsm: backend.secrets}))
		if err != nil || got != "" {
			t.Errorf("--env LOCAL with injected store got=%q err=%v, want empty", got, err)
		}
	})

	t.Run("AC2_gsm_database_url_without_project_fails_loudly", func(t *testing.T) {
		_, err := ResolveDatabaseURL(ctx, mapLookup(map[string]string{"DATABASE_URL": "gsm:DATABASE_URL"}), "", "")
		if err == nil || !strings.Contains(err.Error(), "GOOGLE_CLOUD_PROJECT") {
			t.Errorf("err=%v, want a GOOGLE_CLOUD_PROJECT error", err)
		}
	})

	t.Run("AC2_unexpanded_gsm_result_is_rejected", func(t *testing.T) {
		store := &fakeSecretsStore{env: map[string]string{"DATABASE_URL": "gsm:outer"}, gsm: map[string]string{"outer": "gsm:inner"}}
		_, err := ResolveDatabaseURL(ctx, mapLookup(map[string]string{"DATABASE_URL": "gsm:outer"}), "", "", WithLoadSecretsStore(store))
		if err == nil || !strings.Contains(err.Error(), "unresolved gsm reference") {
			t.Errorf("err=%v, want an unresolved-reference error", err)
		}
	})
}

func startFakeRedisPONG(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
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
					if strings.EqualFold(cmd[0], "PING") {
						_, _ = c.Write([]byte("+PONG\r\n"))
						return
					}
					_, _ = c.Write([]byte("+OK\r\n"))
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func TestNewWithAutoDeps(t *testing.T) {
	t.Run("hub_reaches_ready_with_redis_and_no_database_url", func(t *testing.T) {
		redisAddr := startFakeRedisPONG(t)
		application, err := New(context.Background(), Config{
			Role:        RoleHub,
			Env:         "test",
			RedisURL:    "redis://" + redisAddr + "/0",
			DatabaseURL: "postgres://hugo:unused@127.0.0.1:1/hugo?sslmode=disable",
		}, WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)), WithAutoDeps(true))
		if err != nil {
			t.Fatalf("New(hub, WithAutoDeps): %v", err)
		}
		t.Cleanup(func() { _ = application.Close(context.Background()) })

		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("hub /readyz = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		var body struct {
			Status string            `json:"status"`
			Checks map[string]string `json:"checks"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode /readyz: %v", err)
		}
		if body.Checks["redis"] != "ok" {
			t.Errorf("hub redis check = %q, want ok", body.Checks["redis"])
		}
		if _, ok := body.Checks["postgres"]; ok {
			t.Errorf("hub must not register a postgres check, checks=%v", body.Checks)
		}
	})

	t.Run("hub_unreachable_redis_reports_503_without_credentials", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		deadAddr := ln.Addr().String()
		_ = ln.Close()

		application, err := New(context.Background(), Config{
			Role:             RoleHub,
			Env:              "test",
			RedisURL:         "redis://:RedisSecretPw@" + deadAddr + "/0",
			ReadinessTimeout: time.Second,
		}, WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)), WithAutoDeps(true))
		if err != nil {
			t.Fatalf("New(hub) must not dial Redis at startup: %v", err)
		}
		t.Cleanup(func() { _ = application.Close(context.Background()) })

		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("hub /readyz with dead Redis = %d, want 503", rec.Code)
		}
		if strings.Contains(rec.Body.String(), "RedisSecretPw") || strings.Contains(rec.Body.String(), deadAddr) {
			t.Errorf("/readyz leaked Redis endpoint or credentials: %s", rec.Body.String())
		}
	})

	t.Run("api_postgres_failure_returns_scrubbed_error_and_releases_connection", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
		released := make(chan struct{}, 8)
		accepted := make(chan struct{}, 8)
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				accepted <- struct{}{}
				go func(c net.Conn) {
					defer func() { _ = c.Close() }()
					// Never answer the startup message; the client must give up
					// and close its socket.
					_, _ = io.Copy(io.Discard, c)
					released <- struct{}{}
				}(conn)
			}
		}()

		application, err := New(context.Background(), Config{
			Role:        RoleAPI,
			Env:         "test",
			DatabaseURL: "postgres://hugo:PgSecretPw@" + ln.Addr().String() + "/hugo?sslmode=disable&connect_timeout=1",
			RedisURL:    "redis://" + startFakeRedisPONG(t) + "/0",
		}, WithTelemetry(testTelemetry(t, "hugo-cloud-api", nil)), WithAutoDeps(true))
		if err == nil {
			_ = application.Close(context.Background())
			t.Fatalf("New(api) with unanswering Postgres succeeded, want an error")
		}
		if application != nil {
			t.Errorf("New returned a non-nil App alongside error %v", err)
		}
		if strings.Contains(err.Error(), "PgSecretPw") {
			t.Errorf("dependency error leaked the Postgres password: %v", err)
		}

		select {
		case <-accepted:
		default:
			t.Fatalf("initDependencies never dialed Postgres")
		}
		select {
		case <-released:
		case <-time.After(5 * time.Second):
			t.Errorf("Postgres connection still open after New returned its error")
		}
	})

	t.Run("api_check_failure_after_open_closes_runner_and_every_socket", func(t *testing.T) {
		pg := startFakePostgres(t, false)
		application, err := New(context.Background(), Config{
			Role:        RoleAPI,
			Env:         "test",
			DatabaseURL: "postgres://hugo:PgCheckPw@" + pg.addr() + "/hugo?sslmode=disable&connect_timeout=5",
			RedisURL:    "redis://" + startFakeRedisPONG(t) + "/0",
		}, WithTelemetry(testTelemetry(t, "hugo-cloud-api", nil)), WithAutoDeps(true))
		if err == nil {
			_ = application.Close(context.Background())
			t.Fatalf("New(api) succeeded although the migration check fails")
		}
		if strings.Contains(err.Error(), "PgCheckPw") {
			t.Errorf("startup error leaked the Postgres password: %v", err)
		}
		if pg.queries.Load() == 0 {
			t.Fatalf("OpenCloud never completed the handshake and queried; runner.Close was not exercised (err=%v)", err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && pg.released.Load() != pg.accepted.Load() {
			time.Sleep(10 * time.Millisecond)
		}
		if accepted, released := pg.accepted.Load(), pg.released.Load(); accepted == 0 || accepted != released {
			t.Errorf("fake Postgres accepted %d connections and saw %d closed, want all closed", accepted, released)
		}
	})
}

// fakePostgres speaks just enough of the Postgres wire protocol for
// migrate.OpenCloud to connect and ping. With versionTableAbsent it answers
// the migration check's pg_tables EXISTS query with false (schema version 0),
// so New succeeds with the runner open; every other statement fails.
type fakePostgres struct {
	ln                 net.Listener
	versionTableAbsent bool
	accepted           atomic.Int32
	released           atomic.Int32
	queries            atomic.Int32
}

func startFakePostgres(t *testing.T, versionTableAbsent bool) *fakePostgres {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	pg := &fakePostgres{ln: ln, versionTableAbsent: versionTableAbsent}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			pg.accepted.Add(1)
			go pg.serve(conn)
		}
	}()
	return pg
}

func (pg *fakePostgres) addr() string { return pg.ln.Addr().String() }

func (pg *fakePostgres) serve(c net.Conn) {
	defer func() {
		_ = c.Close()
		pg.released.Add(1)
	}()
	r := bufio.NewReader(c)
	send := func(typ byte, body []byte) {
		msg := []byte{typ, 0, 0, 0, 0}
		binary.BigEndian.PutUint32(msg[1:], uint32(len(body)+4))
		_, _ = c.Write(append(msg, body...))
	}
	cstr := func(parts ...string) []byte {
		var b []byte
		for _, p := range parts {
			b = append(append(b, p...), 0)
		}
		return b
	}
	readBody := func() ([]byte, error) {
		var n [4]byte
		if _, err := io.ReadFull(r, n[:]); err != nil {
			return nil, err
		}
		body := make([]byte, binary.BigEndian.Uint32(n[:])-4)
		_, err := io.ReadFull(r, body)
		return body, err
	}
	for {
		body, err := readBody()
		if err != nil || len(body) < 4 {
			return
		}
		if code := binary.BigEndian.Uint32(body[:4]); code == 80877103 || code == 80877104 {
			_, _ = c.Write([]byte{'N'})
			continue
		}
		break
	}
	send('R', []byte{0, 0, 0, 0})
	for _, kv := range [][2]string{{"server_version", "16.0"}, {"client_encoding", "UTF8"}, {"standard_conforming_strings", "on"}, {"DateStyle", "ISO, MDY"}, {"integer_datetimes", "on"}} {
		send('S', cstr(kv[0], kv[1]))
	}
	send('K', []byte{0, 0, 0, 1, 0, 0, 0, 2})
	send('Z', []byte{'I'})
	fail := func() {
		send('E', append(cstr("SERROR", "VERROR", "CXX000", "Mfake failure"), 0))
		send('Z', []byte{'I'})
	}
	resultBinary := func(b []byte) bool {
		i := bytes.IndexByte(b, 0) + 1
		i += bytes.IndexByte(b[i:], 0) + 1
		i += 2 + 2*int(binary.BigEndian.Uint16(b[i:]))
		params := int(binary.BigEndian.Uint16(b[i:]))
		i += 2
		for range params {
			n := int32(binary.BigEndian.Uint32(b[i:]))
			i += 4 + int(max(n, 0))
		}
		return binary.BigEndian.Uint16(b[i:]) > 0 && binary.BigEndian.Uint16(b[i+2:]) == 1
	}
	boolRow := []byte{0, 1}
	boolRow = append(append(boolRow, cstr("exists")...), 0, 0, 0, 0, 0, 0, 0, 0, 0, 16, 0, 1, 0xff, 0xff, 0xff, 0xff, 0, 0)
	skipToSync, binaryResult := false, false
	for {
		typ, err := r.ReadByte()
		if err != nil {
			return
		}
		body, err := readBody()
		if err != nil {
			return
		}
		if typ == 'X' {
			return
		}
		if skipToSync && typ != 'S' {
			continue
		}
		switch typ {
		case 'Q':
			if q := strings.TrimRight(string(body), "\x00"); strings.Contains(q, "ping") || strings.Trim(q, "; ") == "" {
				send('I', nil)
				send('Z', []byte{'I'})
				continue
			}
			pg.queries.Add(1)
			fail()
		case 'P':
			if _, query, _ := bytes.Cut(body, []byte{0}); pg.versionTableAbsent && bytes.Contains(query, []byte("pg_tables")) {
				send('1', nil)
				continue
			}
			skipToSync = true
		case 'B':
			binaryResult = resultBinary(body)
			send('2', nil)
		case 'D':
			if len(body) > 0 && body[0] == 'S' {
				send('t', []byte{0, 1, 0, 0, 0, 25})
			}
			send('T', boolRow)
		case 'E':
			value := byte('f')
			if binaryResult {
				value = 0
			}
			send('D', []byte{0, 1, 0, 0, 0, 1, value})
			send('C', cstr("SELECT 1"))
		case 'C':
			send('3', nil)
		case 'S':
			if skipToSync || !pg.versionTableAbsent {
				skipToSync = false
				pg.queries.Add(1)
				fail()
				continue
			}
			send('Z', []byte{'I'})
		}
	}
}

func TestSecretErrorsAndGSMPrefixHandling(t *testing.T) {
	ctx := context.Background()
	cloudEnv := func(extra map[string]string) func(string) (string, bool) {
		m := map[string]string{"HUGO_ENV": "dev", "GOOGLE_CLOUD_PROJECT": "demo-proj"}
		for k, v := range extra {
			m[k] = v
		}
		return mapLookup(m)
	}

	t.Run("prod1_backend_error_text_is_not_echoed", func(t *testing.T) {
		backend := &fakeGSMBackend{denied: map[string]error{
			"db-secret": errors.New("rpc error: Bearer ya29.LeakedToken for postgres://u:BackendPw@h/db"),
		}}
		_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, cloudEnv(map[string]string{
			"DATABASE_URL": "gsm:db-secret",
		}), WithGSMBackend(backend))
		if err == nil {
			t.Fatal("want an access error")
		}
		for _, leak := range []string{"LeakedToken", "BackendPw", "db-secret", "rpc error"} {
			if strings.Contains(err.Error(), leak) {
				t.Errorf("error %q leaked %q", err, leak)
			}
		}
		if !strings.Contains(err.Error(), "DATABASE_URL") || !strings.Contains(err.Error(), "access failed") {
			t.Errorf("error %q should name DATABASE_URL and a fixed reason", err)
		}
	})

	t.Run("prod1_misconfigured_gsm_dsn_is_not_echoed_and_sentinels_survive", func(t *testing.T) {
		_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, cloudEnv(map[string]string{
			"DATABASE_URL": "gsm:postgres://user:DsnSecretPw@db:5432/hugo",
		}), WithGSMBackend(&fakeGSMBackend{}))
		if err == nil || strings.Contains(err.Error(), "DsnSecretPw") || strings.Contains(err.Error(), "postgres://") {
			t.Errorf("err=%v, want an error without the raw reference", err)
		}

		_, _, err = LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, cloudEnv(map[string]string{
			"DATABASE_URL": "gsm:missing-db",
		}), WithGSMBackend(&fakeGSMBackend{}))
		if !errors.Is(err, ports.ErrNotFound) || strings.Contains(err.Error(), "missing-db") {
			t.Errorf("err=%v, want errors.Is(ports.ErrNotFound) without the secret id", err)
		}
	})

	t.Run("prod3_bare_gsm_prefix_is_rejected", func(t *testing.T) {
		for _, raw := range []string{"gsm:", "gsm:   ", "GSM:"} {
			_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, cloudEnv(map[string]string{
				"DATABASE_URL": raw,
			}), WithGSMBackend(&fakeGSMBackend{}))
			if !errors.Is(err, ports.ErrInvalidSecretRef) {
				t.Errorf("DATABASE_URL=%q: err=%v, want ports.ErrInvalidSecretRef", raw, err)
			}
			_, _, err = LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, mapLookup(map[string]string{"DATABASE_URL": raw}))
			if err == nil || !strings.Contains(err.Error(), "GOOGLE_CLOUD_PROJECT") {
				t.Errorf("DATABASE_URL=%q without project: err=%v, want a GOOGLE_CLOUD_PROJECT error", raw, err)
			}
			if _, err := ResolveDatabaseURL(ctx, cloudEnv(map[string]string{"DATABASE_URL": raw}), "", "", WithGSMBackend(&fakeGSMBackend{})); !errors.Is(err, ports.ErrInvalidSecretRef) {
				t.Errorf("ResolveDatabaseURL(%q): err=%v, want ports.ErrInvalidSecretRef", raw, err)
			}
		}
	})

	t.Run("prod3_uppercase_gsm_prefix_resolves", func(t *testing.T) {
		backend := &fakeGSMBackend{secrets: map[string]string{
			"upper-db":    "postgres://hugo:pw@10.0.0.5:5432/hugo",
			"upper-redis": "redis://10.0.0.6:6379/0",
		}}
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, cloudEnv(map[string]string{
			"DATABASE_URL": "GSM: upper-db",
			"REDIS_URL":    "Gsm:upper-redis",
		}), WithGSMBackend(backend))
		if err != nil || cfg.DatabaseURL != "postgres://hugo:pw@10.0.0.5:5432/hugo" || cfg.RedisURL != "redis://10.0.0.6:6379/0" {
			t.Errorf("err=%v db=%v redis=%v, want both uppercase refs resolved", err, cfg.DatabaseURL != "", cfg.RedisURL != "")
		}
		got, err := ResolveDatabaseURL(ctx, cloudEnv(map[string]string{"DATABASE_URL": "GSM:upper-db"}), "", "", WithGSMBackend(backend))
		if err != nil || got != "postgres://hugo:pw@10.0.0.5:5432/hugo" {
			t.Errorf("ResolveDatabaseURL(GSM:) got=%v err=%v", got != "", err)
		}
	})

	t.Run("prod4_serve_config_honors_hugo_env_file", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "custom.env")
		if err := os.WriteFile(envFile, []byte("HUGO_BASE_URL=https://from-hugo-env-file.test\nPORT=9191\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{"HUGO_ENV_FILE": envFile}))
		if err != nil {
			t.Fatalf("LoadConfigWithOptions: %v", err)
		}
		if cfg.BaseURL != "https://from-hugo-env-file.test" || cfg.ListenAddr != ":9191" {
			t.Errorf("BaseURL=%q ListenAddr=%q, want values from HUGO_ENV_FILE", cfg.BaseURL, cfg.ListenAddr)
		}

		flagFile := filepath.Join(t.TempDir(), "flag.env")
		if err := os.WriteFile(flagFile, []byte("PORT=9292\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg, _, err = LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub", EnvFile: flagFile}, mapLookup(map[string]string{"HUGO_ENV_FILE": envFile}))
		if err != nil || cfg.ListenAddr != ":9292" {
			t.Errorf("--env-file must beat HUGO_ENV_FILE: err=%v ListenAddr=%q", err, cfg.ListenAddr)
		}

		if _, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "hub"}, mapLookup(map[string]string{"HUGO_ENV_FILE": filepath.Join(t.TempDir(), "missing.env")})); err == nil {
			t.Errorf("a missing HUGO_ENV_FILE must fail")
		}
	})

	t.Run("prod5_sqlite_lookup_ignores_postgres_env", func(t *testing.T) {
		backend := &fakeGSMBackend{secrets: map[string]string{"sqlite-db": "/var/lib/hugo/bot.db"}}
		env := mapLookup(map[string]string{"DATABASE_URL": "gsm:sqlite-db", "POSTGRES_HOST": "10.9.8.7", "GOOGLE_CLOUD_PROJECT": "demo-proj"})
		got, err := ResolveDatabaseURL(ctx, env, "", "", WithGSMBackend(backend), WithoutPostgresEnvPrecedence())
		if err != nil || got != "/var/lib/hugo/bot.db" {
			t.Errorf("caller gsm: DATABASE_URL got=%q err=%v", got, err)
		}

		envFile := filepath.Join(t.TempDir(), "x.env")
		if err := os.WriteFile(envFile, []byte("POSTGRES_HOST=10.1.1.1\nDATABASE_URL=gsm:sqlite-db\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err = ResolveDatabaseURL(ctx, mapLookup(map[string]string{"POSTGRES_HOST": "10.9.8.7"}), "", envFile, WithoutPostgresEnvPrecedence())
		if err == nil || got != "" {
			t.Errorf("dotenv gsm: without project under SQLite: got=%q err=%v, want an error, never a literal gsm: value", got, err)
		}
	})
}

func TestScrubError(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		leaks []string
		keeps []string
	}{
		{"postgres_url", errors.New("connect postgres (postgres://hugo:PgPw@db.internal:5432/hugo?sslmode=disable&password=Q): refused"),
			[]string{"PgPw", "password=Q"}, []string{"postgres://hugo:REDACTED@db.internal:5432/hugo", "): refused"}},
		{"already_redacted_dsn_keeps_host", errors.New("connect postgres (postgres://hugo:REDACTED@127.0.0.1:1/hugo?sslmode=disable): connection refused"),
			nil, []string{"127.0.0.1:1/hugo"}},
		{"postgresql_and_rediss", errors.New("a postgresql://u:P1@h/d b rediss://:R1@cache:6378/0?cacert_b64=QUJD"),
			[]string{"P1", "R1", "QUJD"}, []string{"rediss://:REDACTED@cache:6378/0"}},
		{"http_userinfo", errors.New("fetch https://svc:HttpPw@api.test/v1"), []string{"HttpPw"}, []string{"https://svc:REDACTED@api.test/v1"}},
		{"gsm_ref", errors.New("bad ref gsm:projects/p/secrets/db-pass"), []string{"db-pass"}, []string{"gsm:REDACTED"}},
		{"bearer", errors.New("auth Bearer eyJhbGciOi.payload.sig failed"), []string{"eyJhbGciOi"}, []string{"Bearer REDACTED"}},
		{"assignments", errors.New("POSTGRES_PASSWORD=hunter2 api_key = k-123 password=\"q w\""), []string{"hunter2", "k-123", "q w"}, []string{"POSTGRES_PASSWORD=REDACTED"}},
		{"plain_message_untouched", errors.New("resolve secret DATABASE_URL: value is an unresolved gsm reference"), nil,
			[]string{"resolve secret DATABASE_URL: value is an unresolved gsm reference"}},
		{"path_error_with_secret_token", &fs.PathError{Op: "open", Path: "TokenLikeSecret", Err: fs.ErrNotExist}, []string{"TokenLikeSecret"}, []string{"open [REDACTED]"}},
		{"path_error_with_plain_path", &fs.PathError{Op: "open", Path: "config/dev.env", Err: fs.ErrNotExist}, nil, []string{"open config/dev.env"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubError(tc.err)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("ScrubError = %q, leaked %q", got, leak)
				}
			}
			for _, keep := range tc.keeps {
				if !strings.Contains(got, keep) {
					t.Errorf("ScrubError = %q, want it to contain %q", got, keep)
				}
			}
		})
	}

	t.Run("env_file_parse_error_with_dsn_path", func(t *testing.T) {
		_, _, err := LoadConfigWithOptions(context.Background(), ConfigFlags{Role: "hub", EnvFile: "postgres://u:EnvFilePw@db/hugo"}, mapLookup(nil))
		if err == nil || strings.Contains(ScrubError(err), "EnvFilePw") {
			t.Errorf("ScrubError(%v) leaked the --env-file value", err)
		}
	})

	t.Run("listen_error_with_secret_address", func(t *testing.T) {
		application, err := New(context.Background(), Config{Role: RoleHub, Env: "test", ListenAddr: "ListenSecretToken"},
			WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)))
		if err != nil {
			t.Fatal(err)
		}
		serveErr := application.Serve(context.Background())
		if serveErr == nil || strings.Contains(ScrubError(serveErr), "ListenSecretToken") {
			t.Errorf("ScrubError(%v) leaked the listen address", serveErr)
		}
		if got := SafeAddrLabel("0.0.0.0:8080"); got != "0.0.0.0:8080" {
			t.Errorf("SafeAddrLabel(0.0.0.0:8080) = %q", got)
		}
		if got := SafeAddrLabel("[::1]:8080"); got != "[::1]:8080" {
			t.Errorf("SafeAddrLabel([::1]:8080) = %q", got)
		}
	})
}

func TestScrubMalformedURLsDNSAndSpacedGSM(t *testing.T) {
	_, invalidPortErr := url.Parse("postgres://u:UrlErrPw@h:notaport/d")
	if invalidPortErr == nil {
		t.Fatal("want a url.Parse error")
	}
	cases := []struct {
		name  string
		err   error
		leaks []string
		keeps []string
	}{
		{"prod1_password_with_slash", errors.New("dial postgres://user:pa/SlashPw@host:5432/db failed"),
			[]string{"SlashPw", "pa/", "host:5432"}, []string{"postgres://[REDACTED] failed"}},
		{"prod1_password_with_query_and_fragment", errors.New("dial postgres://user:p?Q1#FragPw@host/db"),
			[]string{"Q1", "FragPw"}, []string{"postgres://[REDACTED]"}},
		{"prod1_text_url_stops_at_whitespace", errors.New(`bad dsn "postgres://u:SpPw a)b@h/d" here`),
			[]string{"SpPw"}, []string{`"postgres://[REDACTED] a)b@h/d" here`}},
		{"prod1_url_error_password_with_space_and_paren", &url.Error{Op: "parse", URL: "postgres://u:SpPw a)ParenPw@h/d", Err: errors.New("invalid character")},
			[]string{"SpPw", "ParenPw"}, []string{`parse "postgres://[REDACTED]": invalid URL`}},
		{"prod1_angle_wrapped_password", errors.New("see <redis://:Ang>lePw@cache:6379/0> now"),
			[]string{"Ang", "lePw"}, []string{"<redis://:REDACTED@cache:6379/0> now"}},
		{"prod1_url_error_invalid_port", invalidPortErr, []string{"UrlErrPw", "notaport"}, []string{"invalid URL"}},
		{"prod1_url_error_without_scheme", &url.Error{Op: "parse", URL: "SchemelessSecret", Err: errors.New("bad SchemelessSecret")},
			[]string{"SchemelessSecret"}, []string{`"[REDACTED]"`}},
		{"prod1_unsafe_host_redacts_rest", errors.New("dial redis://cache!HostPw/x?y"), []string{"HostPw"}, []string{"redis://"}},
		{"prod2_dns_error_name", &net.DNSError{Err: "no such host", Name: "DnsSecretToken"}, []string{"DnsSecretToken"}, []string{"[REDACTED]: no such host"}},
		{"prod2_spaced_gsm_ref", errors.New("bad ref gsm: projects/p/secrets/SpacedRef end"), []string{"SpacedRef"}, []string{"gsm:REDACTED end"}},
		{"prod2_tab_uppercase_gsm_ref", errors.New("bad ref GSM:\tTabRef"), []string{"TabRef"}, []string{"gsm:REDACTED"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubError(tc.err)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("ScrubError = %q, leaked %q", got, leak)
				}
			}
			for _, keep := range tc.keeps {
				if !strings.Contains(got, keep) {
					t.Errorf("ScrubError = %q, want it to contain %q", got, keep)
				}
			}
		})
	}

	t.Run("prod2_listen_dns_error_hides_hostname", func(t *testing.T) {
		listen := func(network, addr string) (net.Listener, error) {
			return nil, &net.OpError{Op: "listen", Net: network, Err: &net.DNSError{Err: "no such host", Name: "dns-secret-host"}}
		}
		application, err := New(context.Background(), Config{Role: RoleHub, Env: "test", ListenAddr: "dns-secret-host:8080"},
			WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)), WithListenFunc(listen))
		if err != nil {
			t.Fatal(err)
		}
		serveErr := application.Serve(context.Background())
		var dnsErr *net.DNSError
		if !errors.As(serveErr, &dnsErr) {
			t.Fatalf("Serve error %v does not carry the injected DNSError", serveErr)
		}
		if serveErr == nil || strings.Contains(ScrubError(serveErr), "dns-secret-host") {
			t.Errorf("ScrubError(%v) leaked the listen hostname", serveErr)
		}
		for addr, want := range map[string]string{"hunter2:5432": "[REDACTED]", "localhost:8080": "localhost:8080", ":8080": ":8080", "1.2.3.4": "[REDACTED]"} {
			if got := SafeAddrLabel(addr); got != want {
				t.Errorf("SafeAddrLabel(%q) = %q, want %q", addr, got, want)
			}
		}
	})

	t.Run("prod5_scrub_writer_scrubs_lines_and_flushes", func(t *testing.T) {
		var out bytes.Buffer
		w := NewScrubWriter(&out)
		_, _ = io.WriteString(w, "seed: connect postgres://u:Wr")
		_, _ = io.WriteString(w, "iterPw@db/hugo\ntail gsm:TailRef")
		if strings.Contains(out.String(), "tail") {
			t.Errorf("partial line written before Flush: %q", out.String())
		}
		if err := w.Flush(); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); strings.Contains(got, "WriterPw") || strings.Contains(got, "TailRef") || !strings.Contains(got, "postgres://u:REDACTED@db/hugo\n") {
			t.Errorf("ScrubWriter output = %q", got)
		}
	})
}

type gsmOnlySecretsStore struct {
	secrets map[string]string
	envErr  error
	calls   []string
}

func (s *gsmOnlySecretsStore) Get(_ context.Context, ref string) (string, error) {
	s.calls = append(s.calls, ref)
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	if parsed.Scheme != ports.SecretSchemeGSM {
		if s.envErr != nil {
			return "", s.envErr
		}
		return "", fmt.Errorf("strict gsm store: %w", ports.ErrInvalidSecretRef)
	}
	if v, ok := s.secrets[parsed.Key]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (s *gsmOnlySecretsStore) Put(context.Context, string, string) error { return nil }

func TestSecretResolutionBlankEmptyAndInjectedStores(t *testing.T) {
	ctx := context.Background()
	writeEnv := func(t *testing.T, body string) string {
		t.Helper()
		p := filepath.Join(t.TempDir(), "x.env")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	t.Run("prod3_whitespace_process_env_falls_back_to_dotenv", func(t *testing.T) {
		envFile := writeEnv(t, "DATABASE_URL=postgres://hugo:pw@10.0.0.5:5432/hugo\nREDIS_URL=redis://10.0.0.6:6379/0\n")
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvFile: envFile}, mapLookup(map[string]string{
			"DATABASE_URL": "   ",
			"REDIS_URL":    "\t",
		}))
		if err != nil || cfg.DatabaseURL != "postgres://hugo:pw@10.0.0.5:5432/hugo" || cfg.RedisURL != "redis://10.0.0.6:6379/0" {
			t.Errorf("err=%v db=%q redis=%q, want the dotenv values", err, cfg.DatabaseURL, cfg.RedisURL)
		}
		got, err := ResolveDatabaseURL(ctx, mapLookup(map[string]string{"DATABASE_URL": "  "}), "", envFile)
		if err != nil || got != "postgres://hugo:pw@10.0.0.5:5432/hugo" {
			t.Errorf("ResolveDatabaseURL got=%q err=%v, want the dotenv value", got, err)
		}
	})

	t.Run("prod3_empty_gsm_secret_fails_closed", func(t *testing.T) {
		backend := &fakeGSMBackend{secrets: map[string]string{"empty-db": "  \n"}}
		env := map[string]string{"HUGO_ENV": "dev", "GOOGLE_CLOUD_PROJECT": "demo-proj", "DATABASE_URL": "gsm:empty-db"}
		_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, mapLookup(env), WithGSMBackend(backend))
		if !errors.Is(err, ports.ErrInvalidInput) || !strings.Contains(err.Error(), "empty secret value") || strings.Contains(err.Error(), "empty-db") {
			t.Errorf("explicit ref: err=%v, want a scrubbed empty-secret error", err)
		}
		if _, err := ResolveDatabaseURL(ctx, mapLookup(env), "", "", WithGSMBackend(backend)); !errors.Is(err, ports.ErrInvalidInput) {
			t.Errorf("ResolveDatabaseURL err=%v, want ports.ErrInvalidInput", err)
		}
		lookup := NewDatabaseURLLookup(ctx, mapLookup(env), "", "", WithGSMBackend(backend))
		if v, _ := lookup.Lookup("DATABASE_URL"); v == "" || !errors.Is(lookup.Err(), ports.ErrInvalidInput) {
			t.Errorf("DatabaseURLLookup: value=%q Err=%v, want a sentinel value and Err set", v, lookup.Err())
		}

		mapped := map[string]string{"HUGO_ENV": "dev", "GOOGLE_CLOUD_PROJECT": "demo-proj", "HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"empty-db"}`}
		if _, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, mapLookup(mapped), WithGSMBackend(backend)); !errors.Is(err, ports.ErrInvalidInput) {
			t.Errorf("mapped fallback: err=%v, want ports.ErrInvalidInput", err)
		}
	})

	t.Run("prod3_env_read_errors_are_not_swallowed", func(t *testing.T) {
		for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
			store := &gsmOnlySecretsStore{envErr: fmt.Errorf("env read: %w", want)}
			_, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, mapLookup(map[string]string{"DATABASE_URL": "postgres://h/db"}), WithLoadSecretsStore(store))
			if !errors.Is(err, want) {
				t.Errorf("env: read failing with %v: err=%v, want it propagated", want, err)
			}
		}
	})

	t.Run("prod4_injected_gsm_only_store_with_dotenv_gsm_ref", func(t *testing.T) {
		envFile := writeEnv(t, "DATABASE_URL=gsm:dotenv-db\nREDIS_URL=redis://10.0.0.6:6379/0\n")
		store := &gsmOnlySecretsStore{secrets: map[string]string{"dotenv-db": "postgres://hugo:pw@10.0.0.7:5432/hugo"}}
		cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api", EnvFile: envFile}, mapLookup(nil), WithLoadSecretsStore(store))
		if err != nil || cfg.DatabaseURL != "postgres://hugo:pw@10.0.0.7:5432/hugo" || cfg.RedisURL != "redis://10.0.0.6:6379/0" {
			t.Errorf("LoadConfig err=%v db=%q redis=%q, want the dotenv gsm: ref resolved through the injected store", err, cfg.DatabaseURL, cfg.RedisURL)
		}
		got, err := ResolveDatabaseURL(ctx, mapLookup(nil), "", envFile, WithLoadSecretsStore(store))
		if err != nil || got != "postgres://hugo:pw@10.0.0.7:5432/hugo" {
			t.Errorf("ResolveDatabaseURL got=%q err=%v", got, err)
		}
		var gsmCalls int
		for _, c := range store.calls {
			if strings.HasPrefix(c, "gsm:") {
				gsmCalls++
			}
		}
		if gsmCalls < 2 {
			t.Errorf("injected store gsm: calls = %v, want the gsm: refs routed to it", store.calls)
		}
	})
}

func TestScrubWholeTokenURLsWrappedURLErrorsAndQuotedGSM(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		leaks []string
		keeps []string
	}{
		{"v7_1_path_colon_action_and_query", errors.New("dial https://h.test/a:SecretAction?tok=QueryPw next"),
			[]string{"SecretAction", "QueryPw"}, []string{"https://h.test/REDACTED next"}},
		{"v7_1_path_matrix_param", errors.New("dial postgres://db/hugo;password=MatrixPw ok"),
			[]string{"MatrixPw"}, []string{"postgres://db/REDACTED ok"}},
		{"v7_1_path_comma_then_sentence_period", errors.New("got https://h.test/a,CommaPw."),
			[]string{"CommaPw"}, []string{"https://h.test/REDACTED."}},
		{"v7_1_path_at_sign_after_punctuation", errors.New("open sftp://h.test/x;user:AtPw@ ok"),
			[]string{"AtPw", "h.test"}, []string{"open sftp://[REDACTED] ok"}},
		{"v7_1_query_with_parens_and_brackets", errors.New("GET https://h.test/p?q=(ParenPw)&x=[BrkPw]&y={BracePw} done"),
			[]string{"ParenPw", "BrkPw", "BracePw"}, []string{"https://h.test/p?REDACTED done"}},
		{"v7_1_fragment_with_quotes", errors.New("see https://h.test/p#frag'QuotePw'x end"),
			[]string{"QuotePw"}, []string{"https://h.test/p#REDACTED end"}},
		{"v7_1_unmatched_closer_is_peeled", errors.New("(see https://h.test/p?a=b)CloserPw))"),
			[]string{"CloserPw"}, []string{"(see https://h.test/p?REDACTED))"}},
		{"v7_1_wrapped_url_keeps_wrappers", errors.New(`at (https://u:WrapPw@h.test/d), "redis://:QPw@cache:6379/0".`),
			[]string{"WrapPw", "QPw"}, []string{"(https://u:REDACTED@h.test/d),", `"redis://:REDACTED@cache:6379/0".`}},
		{"v7_2_wrapped_url_error_with_dns_error", fmt.Errorf("fetch config: %w", &url.Error{Op: "Get", URL: "https://u:UrlUserPw@api.test/x?k=UrlQueryPw",
			Err: &net.DNSError{Err: "no such host", Name: "DnsWrappedHost"}}),
			[]string{"UrlUserPw", "UrlQueryPw", "DnsWrappedHost"}, []string{`fetch config: Get "https://api.test": lookup [REDACTED]: no such host`}},
		{"v7_2_url_error_with_path_error", &url.Error{Op: "Get", URL: "file://h.test/x", Err: &fs.PathError{Op: "open", Path: "PathSecretTok", Err: fs.ErrNotExist}},
			[]string{"PathSecretTok"}, []string{`Get "file://h.test": open [REDACTED]: file does not exist`}},
		{"v7_2_multiline_url_error", &url.Error{Op: "Post", URL: "https://api.test/x\nnext MultiLinePw@evil", Err: errors.New("bad gateway")},
			[]string{"MultiLinePw", "evil"}, []string{`Post "https://[REDACTED]": bad gateway`}},
		{"v7_2_schemeless_url_error", &url.Error{Op: "parse", URL: "SchemelessTok value", Err: errors.New("invalid SchemelessTok")},
			[]string{"SchemelessTok"}, []string{`parse "[REDACTED]": invalid URL`}},
		{"v7_3_gsm_double_quoted", errors.New(`bad ref gsm:"DoubleQuotedRef" x`), []string{"DoubleQuotedRef"}, []string{"gsm:REDACTED x"}},
		{"v7_3_gsm_single_quoted_with_space", errors.New(`bad ref gsm: 'Single Ref' x`), []string{"Single", "Ref'"}, []string{"gsm:REDACTED x"}},
		{"v7_3_gsm_parenthesized", errors.New(`bad ref gsm:(ParenRef) x`), []string{"ParenRef"}, []string{"gsm:REDACTED x"}},
		{"v7_3_gsm_angle_bracketed", errors.New(`bad ref GSM:<AngleRef> x`), []string{"AngleRef"}, []string{"gsm:REDACTED x"}},
		{"v7_3_gsm_unterminated_quote", errors.New(`bad ref gsm:"Unterminated ref`), []string{"Unterminated"}, []string{"gsm:REDACTED"}},
		{"v7_5_open_unsafe_operand_in_text", errors.New("error: seed: open SchemelessTextTok: no such file or directory"),
			[]string{"SchemelessTextTok"}, []string{"open [REDACTED]: no such file"}},
		{"v7_5_stat_quoted_operand_in_text", errors.New(`stat "Quoted Tok": bad; lstat plain/path.env: ok`),
			[]string{"Quoted Tok"}, []string{`stat "[REDACTED]": bad`, "lstat plain/path.env: ok"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubError(tc.err)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("ScrubError = %q, leaked %q", got, leak)
				}
			}
			for _, keep := range tc.keeps {
				if !strings.Contains(got, keep) {
					t.Errorf("ScrubError = %q, want it to contain %q", got, keep)
				}
			}
		})
	}
}

func TestInjectedNonStrictGSMStoreSkipsEnvKeysSetLocally(t *testing.T) {
	ctx := context.Background()
	backend := &fakeGSMBackend{secrets: map[string]string{
		"env--DATABASE_URL": "postgres://from-gsm@10.9.9.9/hugo",
		"env--REDIS_URL":    "redis://10.9.9.10:6379/0",
	}}
	store, err := secretsgsm.New(secretsgsm.Config{Project: "demo-proj", Backend: backend, StrictScheme: false, TTL: -1})
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, mapLookup(map[string]string{
		"HUGO_ENV":     "local",
		"DATABASE_URL": "postgres://hugo:pw@127.0.0.1:5432/hugo",
		"REDIS_URL":    "redis://127.0.0.1:6379/0",
	}), WithLoadSecretsStore(store))
	if err != nil || cfg.DatabaseURL != "postgres://hugo:pw@127.0.0.1:5432/hugo" || cfg.RedisURL != "redis://127.0.0.1:6379/0" {
		t.Fatalf("LoadConfig err=%v db=%q redis=%q, want the locally set values", err, cfg.DatabaseURL, cfg.RedisURL)
	}
	for _, id := range backend.calls {
		if id == "env--DATABASE_URL" || id == "env--REDIS_URL" {
			t.Errorf("Secret Manager was asked for %q although the key is set locally (calls=%v)", id, backend.calls)
		}
	}

	paired, _, err := selectSecretsStore(loadOptions{secretsStore: store}, "", nil, mapLookup(nil), nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := paired.Put(ctx, "gsm:written-secret", "v1"); err != nil || backend.secrets["written-secret"] != "v1" {
		t.Errorf("Put(gsm:) err=%v, want it written through the injected store", err)
	}
	if err := paired.Put(ctx, "env:LOCAL_ONLY", "v2"); err != nil {
		t.Errorf("Put(env:) err=%v", err)
	}
	if _, ok := backend.secrets["env--LOCAL_ONLY"]; ok {
		t.Errorf("Put(env:) reached Secret Manager, want it kept in the env store")
	}
	if got, err := paired.Get(ctx, "env:LOCAL_ONLY"); err != nil || got != "v2" {
		t.Errorf("Get(env:LOCAL_ONLY) = %q, %v; want the env-store value", got, err)
	}
}

func TestBugbotV8ScrubConfigVersionAndServe(t *testing.T) {
	scrubCases := []struct {
		name  string
		err   error
		leaks []string
		keeps []string
	}{
		{"v8_1a_separate_at_tokens_on_one_line", errors.New("GET https://api.example.com/v1 failed password=SepPw@host notify bob@acme.test"),
			[]string{"SepPw"}, []string{"GET https://api.example.com/v1 failed", "bob@acme.test"}},
		{"v9_2a_at_in_query_trusts_neither_side", errors.New("cb https://api.example.com/cb?email=alice@secret.internal ok"),
			[]string{"secret.internal", "alice", "api.example.com"}, []string{"cb https://[REDACTED] ok"}},
		{"v9_2a_at_in_path_trusts_neither_side", errors.New("cb https://api.example.com/u/@secret.internal ok"),
			[]string{"secret.internal", "api.example.com"}, []string{"cb https://[REDACTED] ok"}},
		{"v9_2a_at_in_fragment_trusts_neither_side", errors.New("cb https://api.example.com#x@secret.internal ok"),
			[]string{"secret.internal", "api.example.com"}, []string{"cb https://[REDACTED] ok"}},
		{"v8_1b_ambiguous_authority_is_fully_redacted", errors.New("cb https://u:AmbPw@api.test:8443/cb?e=a@secret.internal ok"),
			[]string{"AmbPw", "secret.internal", "api.test"}, []string{"https://[REDACTED] ok"}},
		{"v8_1b_url_error_with_query_at", &url.Error{Op: "Get", URL: "https://api.example.com/cb?email=alice@secret.internal", Err: errors.New("EOF")},
			[]string{"secret.internal", "alice", "api.example.com"}, []string{`Get "https://[REDACTED]": EOF`}},
		{"v8_1c_errors_join_scrubs_every_url_error_and_carrier", fmt.Errorf("startup: %w", errors.Join(
			&url.Error{Op: "Get", URL: "https://u:JoinPwA@a.test/x", Err: &net.DNSError{Err: "no such host", Name: "JoinHostA"}},
			&url.Error{Op: "Post", URL: "https://b.test/y?k=JoinQueryB", Err: errors.New("EOF")},
			&fs.PathError{Op: "open", Path: "JoinPathTok", Err: fs.ErrNotExist})),
			[]string{"JoinPwA", "JoinHostA", "JoinQueryB", "JoinPathTok"},
			[]string{`Get "https://a.test": lookup [REDACTED]: no such host`, `Post "https://b.test": EOF`}},
		{"v8_1c_wrapper_repeating_the_raw_url", fmt.Errorf("fetch %s failed: %w", "https://api.test/x?k=a RepeatPw",
			&url.Error{Op: "Get", URL: "https://api.test/x?k=a RepeatPw", Err: errors.New("EOF")}),
			[]string{"RepeatPw"}, []string{`fetch https://[REDACTED] failed: Get "https://[REDACTED]": EOF`}},
	}
	for _, tc := range scrubCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubError(tc.err)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("ScrubError leaked %q: %s", leak, got)
				}
			}
			for _, keep := range tc.keeps {
				if !strings.Contains(got, keep) {
					t.Errorf("ScrubError = %s, want it to contain %q", got, keep)
				}
			}
		})
	}

	ctx := context.Background()

	t.Run("v8_2a_non_strict_gsm_store_gets_no_env_probes", func(t *testing.T) {
		t.Chdir(t.TempDir())
		backend := &fakeGSMBackend{secrets: map[string]string{}}
		store, err := secretsgsm.New(secretsgsm.Config{Project: "demo-proj", Backend: backend, StrictScheme: false, TTL: -1})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := LoadConfigWithOptions(ctx, ConfigFlags{Role: "api"}, mapLookup(map[string]string{
			"HUGO_ENV":     "local",
			"DATABASE_URL": "postgres://hugo:pw@127.0.0.1:5432/hugo",
			"REDIS_URL":    "redis://127.0.0.1:6379/0",
		}), WithLoadSecretsStore(store)); err != nil {
			t.Fatalf("LoadConfig: %v", err)
		}
		if got, err := ResolveDatabaseURL(ctx, mapLookup(map[string]string{"HUGO_ENV": "local"}), "", "", WithLoadSecretsStore(store)); err != nil || got != "" {
			t.Errorf("ResolveDatabaseURL = %q, %v; want empty with no error", got, err)
		}
		if len(backend.calls) != 0 {
			t.Errorf("Secret Manager was called for env: keys (REDIS_CA_CERT, DATABASE_URL, ...): %v", backend.calls)
		}
	})

	t.Run("v8_2b_resolve_database_url_reads_injected_store", func(t *testing.T) {
		t.Chdir(t.TempDir())
		injected := &fakeSecretsStore{env: map[string]string{"DATABASE_URL": "postgres://hugo@10.1.1.1:5432/hugo"}}
		got, err := ResolveDatabaseURL(ctx, mapLookup(map[string]string{"HUGO_ENV": "local"}), "", "", WithLoadSecretsStore(injected))
		if err != nil || got != "postgres://hugo@10.1.1.1:5432/hugo" {
			t.Errorf("ResolveDatabaseURL = %q, %v; want the injected store's DATABASE_URL", got, err)
		}
	})

	t.Run("v8_3b_version_head_and_405", func(t *testing.T) {
		origBase, origBuild := buildinfo.BaseVersion, buildinfo.BuildNumber
		buildinfo.BaseVersion, buildinfo.BuildNumber = "  ", ""
		t.Cleanup(func() { buildinfo.BaseVersion, buildinfo.BuildNumber = origBase, origBuild })
		application, err := New(ctx, Config{Role: RoleHub, Env: "test"}, WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = application.Close(context.Background()) })

		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/version", nil))
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body["baseVersion"] != "0.0.0" || body["build"] != "0" {
			t.Errorf("GET /version = %s (err=%v), want blank buildinfo normalized to 0.0.0 / 0", rec.Body.String(), err)
		}

		head := httptest.NewRecorder()
		application.Router.ServeHTTP(head, httptest.NewRequest(http.MethodHead, "/version", nil))
		if head.Code != http.StatusOK || head.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("HEAD /version = %d (Cache-Control %q), want 200 no-store", head.Code, head.Header().Get("Cache-Control"))
		}
		for _, path := range []string{"/version", "/readyz"} {
			post := httptest.NewRecorder()
			application.Router.ServeHTTP(post, httptest.NewRequest(http.MethodPost, path, nil))
			if post.Code != http.StatusMethodNotAllowed || post.Header().Get("Allow") != "GET, HEAD" || post.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("POST %s = %d Allow=%q Cache-Control=%q, want 405 \"GET, HEAD\" no-store",
					path, post.Code, post.Header().Get("Allow"), post.Header().Get("Cache-Control"))
			}
		}
	})

	t.Run("v8_3a_serve_listen_failure_closes_runner_sockets", func(t *testing.T) {
		pg := startFakePostgres(t, true)
		application, err := New(ctx, Config{
			Role:        RoleAPI,
			Env:         "test",
			ListenAddr:  "127.0.0.1:0",
			DatabaseURL: "postgres://hugo:ServePw@" + pg.addr() + "/hugo?sslmode=disable&connect_timeout=5",
			RedisURL:    "redis://" + startFakeRedisPONG(t) + "/0",
		}, WithTelemetry(testTelemetry(t, "hugo-cloud-api", nil)), WithAutoDeps(true),
			WithListenFunc(func(string, string) (net.Listener, error) { return nil, errors.New("listen refused") }))
		if err != nil {
			t.Fatalf("New(api) against a schema-v0 fake Postgres: %v", err)
		}
		if pg.accepted.Load() == 0 || pg.released.Load() == pg.accepted.Load() {
			t.Fatalf("want an open runner connection before Serve (accepted=%d released=%d)", pg.accepted.Load(), pg.released.Load())
		}
		serveErr := application.Serve(ctx)
		if serveErr == nil || !strings.Contains(serveErr.Error(), "listen refused") || strings.Contains(serveErr.Error(), "ServePw") {
			t.Fatalf("Serve err = %v, want the listen failure without the password", serveErr)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && pg.released.Load() != pg.accepted.Load() {
			time.Sleep(10 * time.Millisecond)
		}
		if accepted, released := pg.accepted.Load(), pg.released.Load(); accepted != released {
			t.Errorf("fake Postgres accepted %d connections and saw %d closed after Serve failed, want all closed", accepted, released)
		}
	})
}

func TestBugbotV9ScrubSegmentsAndVersionHead(t *testing.T) {
	cases := []struct {
		name  string
		err   error
		leaks []string
		keeps []string
	}{
		{"v9_2a_colonless_userinfo_with_slash", errors.New("dial postgres://secretTok/part2@db.internal:5432/hugo failed"),
			[]string{"secretTok", "part2"}, []string{"dial postgres://[REDACTED] failed"}},
		{"v9_2a_colonless_userinfo_with_query_and_hash", errors.New("dial redis://tok?a#b@cache:6379/0 failed"),
			[]string{"tok?a", "cache"}, []string{"dial redis://[REDACTED] failed"}},
		{"v9_2a_url_error_colonless_userinfo", &url.Error{Op: "Get", URL: "postgres://secretTok/part2@db.internal:5432/hugo", Err: errors.New("EOF")},
			[]string{"secretTok", "part2"}, []string{`Get "postgres://[REDACTED]": EOF`}},
		{"v9_2b_inner_scheme_in_password", errors.New("dial postgres://user:pw-sub://x@db:5432/app failed"),
			[]string{"pw-sub", "user:pw", "x@db"}, []string{"dial postgres://[REDACTED] failed"}},
		{"v9_2b_inner_scheme_in_query", errors.New("GET https://h.test/cb?redirect=tok://InnerSecret ok"),
			[]string{"tok:", "InnerSecret"}, []string{"GET https://h.test/cb?REDACTED ok"}},
		{"v9_2b_mid_word_scheme_is_redacted", errors.New("error:postgres://u:MidPw@h/db end"),
			[]string{"MidPw", "postgres", "error:"}, []string{"[REDACTED] end"}},
		{"v9_2b_scheme_after_underscore_is_redacted", errors.New("x_pw://u:UnderPw@h end"),
			[]string{"UnderPw", "pw://", "x_"}, []string{"[REDACTED] end"}},
		{"v9_2b_scheme_after_assignment", errors.New("got password=pw-sub://x@db next"),
			[]string{"pw-sub", "x@db"}, []string{"got password=REDACTED next"}},
		{"v9_2c_digit_carrier_does_not_hit_url_error_text", errors.Join(
			&url.Error{Op: "Get", URL: "https://a.test/x", Err: errors.New("EOF 0")},
			&net.DNSError{Name: "0", Err: "no such host"}),
			[]string{"\x00"}, []string{`Get "https://a.test": EOF 0`, "lookup [REDACTED]: no such host"}},
		{"v9_2c_carrier_equal_to_url_error_word", errors.Join(
			&url.Error{Op: "Get", URL: "https://a.test/x", Err: errors.New("EOF")},
			&fs.PathError{Op: "open", Path: "Get", Err: fs.ErrNotExist}),
			[]string{"\x00", "open Get"}, []string{`Get "https://a.test": EOF`, "open [REDACTED]: file does not exist"}},
		{"v9_2c_short_value_leaves_unrelated_words", fmt.Errorf("a wrapper around: %w", &fs.PathError{Op: "open", Path: "a", Err: fs.ErrNotExist}),
			[]string{"\x00", "open a:"}, []string{"a wrapper around: open [REDACTED]: file does not exist"}},
		{"v9_2c_repeated_value_is_word_bounded", fmt.Errorf("reading SecretPathTok failed, SecretPathTokens kept: %w", &fs.PathError{Op: "open", Path: "SecretPathTok", Err: fs.ErrPermission}),
			[]string{"\x00", "reading SecretPathTok "}, []string{"reading [REDACTED] failed", "open [REDACTED]: permission denied"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ScrubError(tc.err)
			for _, leak := range tc.leaks {
				if strings.Contains(got, leak) {
					t.Errorf("ScrubError leaked %q: %q", leak, got)
				}
			}
			for _, keep := range tc.keeps {
				if !strings.Contains(got, keep) {
					t.Errorf("ScrubError = %q, want it to contain %q", got, keep)
				}
			}
		})
	}

	t.Run("v9_1_head_version_has_headers_and_no_body", func(t *testing.T) {
		application, err := New(context.Background(), Config{Role: RoleHub, Env: "test"}, WithTelemetry(testTelemetry(t, "hugo-cloud-hub", nil)))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = application.Close(context.Background()) })
		rec := httptest.NewRecorder()
		application.Router.ServeHTTP(rec, httptest.NewRequest(http.MethodHead, "/version", nil))
		if rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("Content-Type") != httpx.ContentTypeJSON ||
			rec.Header().Get(buildinfo.HeaderVersion) == "" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("HEAD /version = %d body=%q headers=%v, want 200, empty body, JSON content type, version header, no-store", rec.Code, rec.Body.String(), rec.Header())
		}
	})
}
