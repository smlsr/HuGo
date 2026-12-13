package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatalf("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func testTelemetryProviders(t *testing.T, service string, logBuf io.Writer) *telemetry.Providers {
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
		t.Fatalf("telemetry.Setup(%s): %v", service, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = p.Shutdown(ctx)
	})
	return p
}

// syncBuffer is a bytes.Buffer safe for the server goroutine to write while a
// test reads it.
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

type runningRole struct {
	baseURL  string
	cancel   context.CancelFunc
	done     chan int
	stopOnce sync.Once
	exitCode int
	stdout   *syncBuffer
	stderr   *syncBuffer
	logs     *syncBuffer
}

// stop cancels the server and waits for runCLIWithOpts to return, so no
// goroutine still writes to the buffers or uses telemetry afterwards.
func (r *runningRole) stop(t *testing.T) int {
	t.Helper()
	r.stopOnce.Do(func() {
		r.cancel()
		select {
		case r.exitCode = <-r.done:
		case <-time.After(10 * time.Second):
			t.Errorf("timed out waiting for graceful shutdown")
			r.exitCode = -1
		}
	})
	return r.exitCode
}

func startCloudRole(t *testing.T, role string, extraEnv map[string]string, appOpts ...app.Option) *runningRole {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("net.Listen: %v", err)
	}

	rr := &runningRole{done: make(chan int, 1), stdout: &syncBuffer{}, stderr: &syncBuffer{}, logs: &syncBuffer{}}
	ready := make(chan string, 1)
	providers := testTelemetryProviders(t, "hugo-cloud-"+role, rr.logs)

	opts := append([]app.Option{
		app.WithTelemetry(providers),
		app.WithOnReady(func(addr string) { ready <- addr }),
	}, appOpts...)

	ctx, cancel := context.WithCancel(context.Background())
	rr.cancel = cancel

	args := []string{"serve", "--role", role}
	go func() {
		rr.done <- runCLIWithOpts(ctx, args, rr.stdout, rr.stderr, mapLookup(extraEnv), cliRuntimeOpts{
			appOpts:         opts,
			disableAutoDeps: true,
			listener:        ln,
		})
	}()
	// Registered after the telemetry, Chdir and registration cleanups of the
	// caller, so it runs first and the server is gone before they unwind.
	t.Cleanup(func() { rr.stop(t) })

	select {
	case addr := <-ready:
		rr.baseURL = "http://" + addr
	case code := <-rr.done:
		rr.stopOnce.Do(func() { rr.exitCode = code })
		t.Fatalf("hugo-cloud serve --role %s exited prematurely (code=%d): stderr=%s", role, code, rr.stderr.String())
	case <-time.After(5 * time.Second):
		rr.stop(t)
		t.Fatalf("timed out waiting for hugo-cloud serve --role %s", role)
	}
	return rr
}

// TestAC1_PlannedBotsReturns501ProblemJSON covers INF-CLOUD-SKELETON AC-1:
// Given hugo-cloud starts with --role api, planned operations return 501
// application/problem+json code=not_implemented with x-ticket, and unintercepted
// cloud API routes (/api/v1/bots before API-BOTS lands) return 501 with version headers.
func TestAC1_PlannedBotsReturns501ProblemJSON(t *testing.T) {
	t.Chdir(t.TempDir())
	api := startCloudRole(t, "api", map[string]string{"HUGO_ENV": "local"})

	resp, err := http.Get(api.baseURL + "/api/v1/billing/balance")
	if err != nil {
		t.Fatalf("GET /api/v1/billing/balance: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()

	if resp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("GET /api/v1/billing/balance status = %d, want 501 (body=%s)", resp.StatusCode, string(body))
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, httpx.ContentTypeProblemJSON) {
		t.Errorf("Content-Type = %q, want %s", ct, httpx.ContentTypeProblemJSON)
	}
	if got := resp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}
	if got := resp.Header.Get(buildinfo.HeaderCommit); got != buildinfo.ShortHash() {
		t.Errorf("X-Hugo-Commit = %q, want %q", got, buildinfo.ShortHash())
	}
	if got := resp.Header.Get("X-Ticket"); got != "INFER-CREDITS" {
		t.Errorf("X-Ticket = %q, want INFER-CREDITS", got)
	}
	if got := resp.Header.Get(httpx.HeaderRequestID); got == "" {
		t.Errorf("expected non-empty X-Request-Id header")
	}

	var problem map[string]any
	if err := json.Unmarshal(body, &problem); err != nil {
		t.Fatalf("unmarshal 501 body: %v (raw=%s)", err, string(body))
	}
	if problem["code"] != "not_implemented" {
		t.Errorf("problem.code = %v, want not_implemented", problem["code"])
	}
	if problem["x-ticket"] != "INFER-CREDITS" {
		t.Errorf("problem.x-ticket = %v, want INFER-CREDITS", problem["x-ticket"])
	}
	if problem["status"] != float64(http.StatusNotImplemented) {
		t.Errorf("problem.status = %v, want 501", problem["status"])
	}

	// Verify /api/v1/bots (without DATABASE_URL, botsapi.WireApp leaves the planned fallback active) answers 501 with version headers.
	botsResp, err := http.Get(api.baseURL + "/api/v1/bots")
	if err != nil {
		t.Fatalf("GET /api/v1/bots: %v", err)
	}
	_ = botsResp.Body.Close()
	if botsResp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("GET /api/v1/bots status = %d, want 501", botsResp.StatusCode)
	}
	if got := botsResp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("GET /api/v1/bots X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}

	// Verify hub role answers plain HTTP GET /api/v1/tunnel with implemented 400 Problem JSON (TUN-HUB).
	hub := startCloudRole(t, "hub", map[string]string{"HUGO_ENV": "local"})
	hubResp, err := http.Get(hub.baseURL + "/api/v1/tunnel")
	if err != nil {
		t.Fatalf("GET /api/v1/tunnel on hub: %v", err)
	}
	hubBody, _ := io.ReadAll(hubResp.Body)
	_ = hubResp.Body.Close()
	if hubResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("GET /api/v1/tunnel status = %d, want 400 (body=%s)", hubResp.StatusCode, string(hubBody))
	}
	if ct := hubResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/problem+json") {
		t.Errorf("GET /api/v1/tunnel Content-Type = %q, want application/problem+json", ct)
	}
	if !strings.Contains(string(hubBody), `"code":"invalid_request"`) {
		t.Errorf("GET /api/v1/tunnel body = %s, want code=invalid_request", string(hubBody))
	}
	if got := hubResp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Errorf("GET /api/v1/tunnel X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}

	// Verify graceful shutdown exits 0 and emits inf.inf_cloud_skeleton logs.
	if code := api.stop(t); code != 0 {
		t.Errorf("graceful shutdown exit code = %d, want 0 (stderr=%s)", code, api.stderr.String())
	}
	logs := api.logs.String()
	for _, want := range []string{`"msg":"inf.inf_cloud_skeleton"`, `"service":"hugo-cloud-api"`, `"outcome":"listening"`, `"outcome":"shutdown"`, `"account_id"`, `"bot_id"`, `"run_id"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("structured logs missing %s:\n%s", want, logs)
		}
	}
}

// TestAC2_UnknownRoleExits2ListingValidRoles covers INF-CLOUD-SKELETON AC-2:
// Given hugo-cloud starts with an unknown or missing --role, it exits 2 listing
// the valid roles (api, hub, scheduler, worker) without echoing secrets (G-024).
func TestAC2_UnknownRoleExits2ListingValidRoles(t *testing.T) {
	t.Chdir(t.TempDir())
	const secretToken = "roleSecretPassword123"
	cases := [][]string{
		{"serve", "--role", "unknown"},
		{"serve", "--role", "postgres://user:" + secretToken + "@host/db"},
		{"serve", "--role", secretToken},
		{"serve", "--role=" + secretToken},
		{"serve"},
	}

	for _, args := range cases {
		var stdout, stderr bytes.Buffer
		code := runCLI(context.Background(), args, &stdout, &stderr, mapLookup(nil))
		if code != 2 {
			t.Errorf("runCLI(%q) exit code = %d, want 2 (stderr=%s)", args, code, stderr.String())
		}
		errOut := stderr.String()
		for _, role := range []string{"api", "hub", "scheduler", "worker"} {
			if !strings.Contains(errOut, role) {
				t.Errorf("runCLI(%q) stderr missing valid role %q: %s", args, role, errOut)
			}
		}
		if strings.Contains(stdout.String()+errOut, secretToken) {
			t.Errorf("runCLI(%q) echoed secret token in output: %s", args, errOut)
		}
	}
}

// TestAC3_HealthRowHugoCloudAPIFleetParityContract covers INF-CLOUD-SKELETON AC-3:
// Verifies /healthz on hugo-cloud-api (and all 4 roles) satisfies VERSIONING.md V3/V4/V8.4
// UP + MATCH parity, web /health fleet registry registration (health-row-hugo-cloud-api),
// and Compose service/pre-start migration wiring in deploy/compose/services.d/cloud.yaml.
func TestAC3_HealthRowHugoCloudAPIFleetParityContract(t *testing.T) {
	t.Chdir(t.TempDir())
	wantVersion := buildinfo.FullVersion()
	wantCommit := buildinfo.ShortHash()

	for _, role := range []string{"api", "hub", "scheduler", "worker"} {
		t.Run("role_"+role, func(t *testing.T) {
			srv := startCloudRole(t, role, map[string]string{"HUGO_ENV": "local"})
			resp, err := http.Get(srv.baseURL + "/healthz")
			if err != nil {
				t.Fatalf("GET /healthz on %s: %v", role, err)
			}
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()

			if resp.StatusCode != http.StatusOK {
				t.Fatalf("GET /healthz status = %d, want 200", resp.StatusCode)
			}
			if got := resp.Header.Get(buildinfo.HeaderVersion); got != wantVersion {
				t.Errorf("X-Hugo-Version = %q, want %q", got, wantVersion)
			}
			if got := resp.Header.Get(buildinfo.HeaderCommit); got != wantCommit {
				t.Errorf("X-Hugo-Commit = %q, want %q", got, wantCommit)
			}
			if cc := resp.Header.Get("Cache-Control"); !strings.Contains(strings.ToLower(cc), "no-store") {
				t.Errorf("Cache-Control = %q, want no-store", cc)
			}

			var info map[string]string
			if err := json.Unmarshal(body, &info); err != nil {
				t.Fatalf("unmarshal /healthz body: %v", err)
			}
			if info["status"] != "ok" {
				t.Errorf("status = %q, want ok (UP)", info["status"])
			}
			if info["service"] != "hugo-cloud-"+role {
				t.Errorf("service = %q, want hugo-cloud-%s", info["service"], role)
			}
			if info["version"] != wantVersion {
				t.Errorf("version = %q, want %q (MATCH)", info["version"], wantVersion)
			}
			if info["shortHash"] != wantCommit {
				t.Errorf("shortHash = %q, want %q (MATCH)", info["shortHash"], wantCommit)
			}

			// Verify --healthcheck CLI probe passes against the running role.
			var hcOut, hcErr bytes.Buffer
			hcCode := runCLI(context.Background(), []string{
				"--healthcheck",
				"--healthcheck-url", srv.baseURL + "/healthz",
				"--expect-service", "hugo-cloud-" + role,
				"--expect-version", wantVersion,
			}, &hcOut, &hcErr, mapLookup(nil))
			if hcCode != 0 {
				t.Errorf("--healthcheck exited %d, want 0 (stderr=%s)", hcCode, hcErr.String())
			}
		})
	}

	root := repoRoot(t)

	// Verify /health page renders health-row-hugo-cloud-api from FLEET_TARGETS.
	webBuildinfo, err := os.ReadFile(filepath.Join(root, "apps", "web", "src", "lib", "buildinfo.ts"))
	if err != nil {
		t.Fatalf("read apps/web/src/lib/buildinfo.ts: %v", err)
	}
	for _, svc := range []string{"hugo-cloud-api", "hugo-cloud-hub", "hugo-cloud-scheduler", "hugo-cloud-worker"} {
		if !strings.Contains(string(webBuildinfo), "'"+svc+"'") {
			t.Errorf("apps/web/src/lib/buildinfo.ts FLEET_TARGETS missing %q", svc)
		}
	}
	healthPage, err := os.ReadFile(filepath.Join(root, "apps", "web", "src", "pages", "HealthPage.tsx"))
	if err != nil {
		t.Fatalf("read apps/web/src/pages/HealthPage.tsx: %v", err)
	}
	if !strings.Contains(string(healthPage), "health-row-${row.service}") {
		t.Errorf("apps/web/src/pages/HealthPage.tsx missing health-row-${row.service} test id")
	}

	// Verify deploy/compose/services.d/cloud.yaml registers migrate + 4 roles with least-privilege env.
	composeBytes, err := os.ReadFile(filepath.Join(root, "deploy", "compose", "services.d", "cloud.yaml"))
	if err != nil {
		t.Fatalf("read deploy/compose/services.d/cloud.yaml: %v", err)
	}
	compose := string(composeBytes)
	for _, want := range []string{
		"dockerfile: deploy/docker/go.Dockerfile",
		"BIN: hugo-cloud",
		"hugo-cloud-migrate:",
		`command: ["migrate", "up"]`,
		"hugo-cloud-api:",
		`command: ["serve", "--role", "api"]`,
		"hugo-cloud-hub:",
		`command: ["serve", "--role", "hub"]`,
		"hugo-cloud-scheduler:",
		`command: ["serve", "--role", "scheduler"]`,
		"hugo-cloud-worker:",
		`command: ["serve", "--role", "worker"]`,
		"service_completed_successfully",
		"--healthcheck",
	} {
		if !strings.Contains(compose, want) {
			t.Errorf("deploy/compose/services.d/cloud.yaml missing %q", want)
		}
	}
	// Ensure hugo-cloud-hub section does not receive DATABASE_URL (least privilege per secrets manifest).
	if idxHub := strings.Index(compose, "hugo-cloud-hub:"); idxHub >= 0 {
		rest := compose[idxHub:]
		if idxSched := strings.Index(rest, "hugo-cloud-scheduler:"); idxSched > 0 {
			hubBlock := rest[:idxSched]
			if strings.Contains(hubBlock, "DATABASE_URL") {
				t.Errorf("hugo-cloud-hub compose service must not receive DATABASE_URL")
			}
		}
	}
}

// TestAC4_VerifyContractIngressAndReadyScript covers INF-CLOUD-SKELETON AC-4 (Verify):
// Boots all four roles behind an ingress proxy mirroring Caddyfile and runs
// scripts/ready.d/10-cloud.sh plus direct /api/v1/bots (501) and /healthz checks.
func TestAC4_VerifyContractIngressAndReadyScript(t *testing.T) {
	t.Chdir(t.TempDir())
	api := startCloudRole(t, "api", map[string]string{"HUGO_ENV": "local"})
	hub := startCloudRole(t, "hub", map[string]string{"HUGO_ENV": "local"})
	scheduler := startCloudRole(t, "scheduler", map[string]string{"HUGO_ENV": "local"})
	worker := startCloudRole(t, "worker", map[string]string{"HUGO_ENV": "local"})

	apiURL, _ := url.Parse(api.baseURL)
	hubURL, _ := url.Parse(hub.baseURL)
	apiProxy := httputil.NewSingleHostReverseProxy(apiURL)
	hubProxy := httputil.NewSingleHostReverseProxy(hubURL)

	ingress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/v1/tunnel":
			hubProxy.ServeHTTP(w, r)
		case strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/scim/"):
			apiProxy.ServeHTTP(w, r)
		default:
			apiProxy.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(ingress.Close)

	// Direct Verify criterion check through ingress.
	botsResp, err := http.Get(ingress.URL + "/api/v1/bots")
	if err != nil {
		t.Fatalf("GET ingress /api/v1/bots: %v", err)
	}
	_ = botsResp.Body.Close()
	if botsResp.StatusCode != http.StatusNotImplemented {
		t.Fatalf("ingress GET /api/v1/bots status = %d, want 501", botsResp.StatusCode)
	}

	healthResp, err := http.Get(ingress.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET ingress /healthz: %v", err)
	}
	_ = healthResp.Body.Close()
	if got := healthResp.Header.Get(buildinfo.HeaderVersion); got != buildinfo.FullVersion() {
		t.Fatalf("ingress /healthz X-Hugo-Version = %q, want %q", got, buildinfo.FullVersion())
	}

	// Execute scripts/ready.d/10-cloud.sh against the four running roles and ingress.
	scriptPath := filepath.Join(repoRoot(t), "scripts", "ready.d", "10-cloud.sh")
	cmd := exec.Command("bash", scriptPath)
	cmd.Env = append(cleanReadyEnv(),
		"ENV=local",
		"HUGO_BASE_URL="+ingress.URL,
		"HUGO_API_URL="+ingress.URL,
		"CLOUD_API_URL="+api.baseURL,
		"CLOUD_HUB_URL="+hub.baseURL,
		"CLOUD_SCHEDULER_URL="+scheduler.baseURL,
		"CLOUD_WORKER_URL="+worker.baseURL,
		"EXPECTED_VERSION="+buildinfo.FullVersion(),
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("scripts/ready.d/10-cloud.sh failed: %v\noutput:\n%s", err, string(out))
	}

	wantIDs := map[string]bool{
		"cloud-api-healthz":       false,
		"cloud-api-readyz":        false,
		"cloud-hub-healthz":       false,
		"cloud-hub-readyz":        false,
		"cloud-scheduler-healthz": false,
		"cloud-scheduler-readyz":  false,
		"cloud-worker-healthz":    false,
		"cloud-worker-readyz":     false,
		"api-planned":             false,
		"public-platform-status":  false,
		"hub-tunnel":              false,
	}

	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry struct {
			ID     string `json:"id"`
			OK     bool   `json:"ok"`
			Status string `json:"status"`
			Detail string `json:"detail"`
			Fix    string `json:"fix"`
		}
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatalf("10-cloud.sh emitted invalid JSON line %q: %v", line, err)
		}
		if !entry.OK {
			t.Errorf("check %q failed: status=%q detail=%q fix=%q", entry.ID, entry.Status, entry.Detail, entry.Fix)
		}
		if _, known := wantIDs[entry.ID]; known {
			wantIDs[entry.ID] = true
		}
	}

	for id, seen := range wantIDs {
		if !seen {
			t.Errorf("10-cloud.sh did not emit expected check %q\nfull output:\n%s", id, string(out))
		}
	}

	t.Run("cloud_env_resolves_api_from_tf_outputs_and_never_uses_web_base_url", func(t *testing.T) {
		tfFile := filepath.Join(t.TempDir(), "tf-outputs.json")
		tfJSON := `{"edge_hosts":{"value":{"app":"https://app.dev.example.invalid","api":"` + ingress.URL + `"}}}`
		if err := os.WriteFile(tfFile, []byte(tfJSON), 0o600); err != nil {
			t.Fatalf("write tf outputs: %v", err)
		}
		cloudCmd := exec.Command("bash", scriptPath)
		cloudCmd.Env = append(cleanReadyEnv(),
			"ENV=dev",
			"HUGO_BASE_URL=https://app.dev.example.invalid",
			"HUGO_API_URL=",
			"HUGO_API_BASE_URL=",
			"EDGE_API_URL=",
			"EDGE_TF_OUTPUTS_JSON="+tfFile,
			"CLOUD_API_URL="+api.baseURL,
			"CLOUD_HUB_URL="+hub.baseURL,
			"CLOUD_SCHEDULER_URL="+scheduler.baseURL,
			"CLOUD_WORKER_URL="+worker.baseURL,
			"EXPECTED_VERSION="+buildinfo.FullVersion(),
		)
		cloudOut, err := cloudCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("10-cloud.sh ENV=dev with TF outputs failed: %v\noutput:\n%s", err, string(cloudOut))
		}
		if strings.Contains(string(cloudOut), "app.dev.example.invalid") || strings.Contains(string(cloudOut), "hugo.localtest.me") {
			t.Errorf("10-cloud.sh ENV=dev must not probe web HUGO_BASE_URL or hugo.localtest.me:\n%s", string(cloudOut))
		}
	})

	t.Run("cloud_env_resolves_api_from_env_yaml", func(t *testing.T) {
		yamlFile := filepath.Join(t.TempDir(), "dev.yaml")
		yamlBody := "edge:\n  domain: dev.example.invalid\n  hosts:\n    api: \"" + ingress.URL + "\"\n"
		if err := os.WriteFile(yamlFile, []byte(yamlBody), 0o600); err != nil {
			t.Fatalf("write env yaml: %v", err)
		}
		cloudCmd := exec.Command("bash", scriptPath)
		cloudCmd.Env = append(cleanReadyEnv(),
			"ENV=dev",
			"HUGO_BASE_URL=https://app.dev.example.invalid",
			"HUGO_API_URL=",
			"HUGO_API_BASE_URL=",
			"EDGE_API_URL=",
			"EDGE_TF_OUTPUTS_JSON=",
			"TF_ENVS_DIR="+t.TempDir(),
			"CLOUD_ENV_CONFIG="+yamlFile,
			"CLOUD_API_URL="+api.baseURL,
			"CLOUD_HUB_URL="+hub.baseURL,
			"CLOUD_SCHEDULER_URL="+scheduler.baseURL,
			"CLOUD_WORKER_URL="+worker.baseURL,
			"EXPECTED_VERSION="+buildinfo.FullVersion(),
		)
		cloudOut, err := cloudCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("10-cloud.sh ENV=dev with env yaml failed: %v\noutput:\n%s", err, string(cloudOut))
		}
	})

	t.Run("cloud_env_without_api_url_fails_closed_without_falling_back_to_web_or_local", func(t *testing.T) {
		cloudCmd := exec.Command("bash", scriptPath)
		cloudCmd.Env = append(cleanReadyEnv(),
			"ENV=dev",
			"HUGO_BASE_URL=https://app.dev.example.invalid",
			"HUGO_API_URL=",
			"HUGO_API_BASE_URL=",
			"EDGE_API_URL=",
			"EDGE_TF_OUTPUTS_JSON=",
			"TF_ENVS_DIR="+t.TempDir(),
			"CLOUD_ENV_CONFIG="+filepath.Join(t.TempDir(), "missing.yaml"),
			"CLOUD_API_URL="+api.baseURL,
			"CLOUD_HUB_URL="+hub.baseURL,
			"CLOUD_SCHEDULER_URL="+scheduler.baseURL,
			"CLOUD_WORKER_URL="+worker.baseURL,
			"EXPECTED_VERSION="+buildinfo.FullVersion(),
		)
		cloudOut, err := cloudCmd.CombinedOutput()
		if err == nil {
			t.Fatalf("expected 10-cloud.sh ENV=dev with unconfigured API URL to exit non-zero:\n%s", string(cloudOut))
		}
		if !strings.Contains(string(cloudOut), `"id":"api-planned","ok":false,"status":"unconfigured"`) {
			t.Errorf("expected unconfigured api-planned check, got:\n%s", string(cloudOut))
		}
	})
}

// TestAC5_G024ZeroEchoWireAndNFRCompliance covers INF-CLOUD-SKELETON AC-5, G-024,
// wire.go registration hook, seed command placeholder, and NFR-1 source hygiene.
func TestAC5_G024ZeroEchoWireAndNFRCompliance(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Run("G024_zero_echo_across_all_commands", func(t *testing.T) {
		const secret = "dsnSecretToken987654"
		cases := [][]string{
			{"postgres://hugo:" + secret + "@postgres:5432/hugo"},
			{"--" + secret + "=value"},
			{"serve", "--role", "api", "postgres://hugo:" + secret + "@postgres:5432/hugo"},
			{"serve", "--" + secret + "=1"},
			{"seed", "postgres://hugo:" + secret + "@postgres:5432/hugo"},
			{"seed", "--" + secret + "=1"},
			{"version", "postgres://hugo:" + secret + "@postgres:5432/hugo"},
			{"version", "--" + secret + "=1"},
			{"help", "postgres://hugo:" + secret + "@postgres:5432/hugo"},
			{secret},
			{"serve", "--role", "api", secret},
			{"serve", secret},
			{"seed", secret},
			{"seed", "--env", "local", secret},
			{"seed", "-" + secret},
			{"version", secret},
			{"help", secret},
		}
		for _, args := range cases {
			var stdout, stderr bytes.Buffer
			code := runCLI(context.Background(), args, &stdout, &stderr, mapLookup(nil))
			if code != 2 {
				t.Errorf("runCLI(%q) exit code = %d, want 2 (stderr=%s)", args, code, stderr.String())
			}
			if combined := stdout.String() + stderr.String(); strings.Contains(combined, secret) {
				t.Errorf("G-024 violation: runCLI(%q) echoed secret:\n%s", args, combined)
			}
		}
	})

	t.Run("version_subcommand_and_seed_prod_guard", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := runCLI(context.Background(), []string{"version"}, &stdout, &stderr, mapLookup(nil)); code != 0 {
			t.Fatalf("version exit = %d, want 0", code)
		}
		if got := strings.TrimSpace(stdout.String()); got != buildinfo.FullVersion() {
			t.Errorf("version stdout = %q, want %q", got, buildinfo.FullVersion())
		}

		for _, helpArgs := range [][]string{{"seed", "--help"}, {"help", "seed"}} {
			stdout.Reset()
			stderr.Reset()
			if code := runCLI(context.Background(), helpArgs, &stdout, &stderr, mapLookup(nil)); code != 0 {
				t.Fatalf("%v exit = %d, stderr=%s", helpArgs, code, stderr.String())
			}
			for _, wantFlag := range []string{"--reset", "--dir", "--dsn", "--env", "--env-file", "--json"} {
				if !strings.Contains(stdout.String(), wantFlag) {
					t.Errorf("%v missing flag %q (internal/seed wired via wire.go):\n%s", helpArgs, wantFlag, stdout.String())
				}
			}
		}

		stdout.Reset()
		stderr.Reset()
		code := runCLI(context.Background(), []string{"seed"}, &stdout, &stderr, mapLookup(map[string]string{
			"HUGO_ENV": "prod",
		}))
		if code != 1 || !strings.Contains(stderr.String(), "SEED_DEMO=1") {
			t.Errorf("seed in prod = (code=%d, stderr=%q), want exit 1 mentioning SEED_DEMO=1", code, stderr.String())
		}

		// Verify registerSeedRunner hook overrides the default seed runner cleanly.
		prevSeed := seedRunner
		t.Cleanup(func() { seedRunner = prevSeed })
		registerSeedRunner(func(_ context.Context, args []string, out, _ io.Writer, _ func(string) (string, bool)) int {
			_, _ = io.WriteString(out, "seeded:"+strings.Join(args, ","))
			return 0
		})
		stdout.Reset()
		stderr.Reset()
		if code := runCLI(context.Background(), []string{"seed", "--reset"}, &stdout, &stderr, mapLookup(nil)); code != 0 {
			t.Fatalf("registered seedRunner exit = %d, stderr=%s", code, stderr.String())
		}
		if stdout.String() != "seeded:--reset" {
			t.Errorf("registered seedRunner stdout = %q, want seeded:--reset", stdout.String())
		}
	})

	t.Run("wire_register_invoked_on_serve", func(t *testing.T) {
		prev := append([]app.Registration(nil), registrations...)
		t.Cleanup(func() { registrations = prev })

		var called bool
		register(func(a *App) {
			called = true
			a.Repos.Register("wire-check", true)
		})
		srv := startCloudRole(t, "scheduler", map[string]string{"HUGO_ENV": "local"})
		srv.stop(t)
		if !called {
			t.Errorf("expected wire.go register(func(*App)) callback to run during serve")
		}
	})

	t.Run("NFR1_no_forbidden_imports_or_role_checks", func(t *testing.T) {
		root := repoRoot(t)
		sourceFiles := []string{
			filepath.Join(root, "cmd", "hugo-cloud", "main.go"),
			filepath.Join(root, "cmd", "hugo-cloud", "wire.go"),
			filepath.Join(root, "internal", "cloud", "app", "app.go"),
			filepath.Join(root, "internal", "cloud", "app", "config.go"),
		}
		forbidden := []string{
			"statsd",
			"dd-trace",
			"datadog",
			"prometheus/client_golang",
			`"/metrics"`,
			"if role ==",
		}
		for _, path := range sourceFiles {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}
			content := string(data)
			for _, bad := range forbidden {
				if strings.Contains(content, bad) {
					t.Errorf("%s contains forbidden pattern %q (NFR-1)", path, bad)
				}
			}
		}
	})
}

type fakeCLIGSMBackend struct {
	mu      sync.Mutex
	secrets map[string]string
	calls   []string
}

func (f *fakeCLIGSMBackend) AccessLatest(_ context.Context, _, secretID string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, secretID)
	if v, ok := f.secrets[secretID]; ok {
		return v, nil
	}
	return "", ports.ErrNotFound
}

func (f *fakeCLIGSMBackend) AddVersion(_ context.Context, _, secretID, payload string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.secrets == nil {
		f.secrets = make(map[string]string)
	}
	f.secrets[secretID] = payload
	return nil
}

func (f *fakeCLIGSMBackend) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type fakeSeedStore struct{}

func (fakeSeedStore) InTx(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func (fakeSeedStore) Upsert(_ context.Context, _ seed.Section, _ seed.Record) (bool, error) {
	return false, nil
}

func (fakeSeedStore) Reset(_ context.Context, _ string, _ bool) (int, error) {
	return 0, nil
}

func TestMigrateAndSeedGSMResolution(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()

	// Prepare a real temporary SQLite database for migrate tests.
	dbPath := filepath.Join(t.TempDir(), "gke-migrate.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("runner.Up: %v", err)
	}
	_ = runner.Close()

	// Prepare a minimal valid manifests directory for seed tests.
	manifestsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(manifestsDir, "000-index.yaml"), []byte("version: 1\nmanifests: []\n"), 0o600); err != nil {
		t.Fatalf("write 000-index.yaml: %v", err)
	}

	t.Run("migrate_status_resolves_database_url_from_secret_ids_json", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": dbPath,
			},
		}
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"migrate", "status", "--dialect", "sqlite"},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
			},
		)
		if code != 0 {
			t.Fatalf("migrate status exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "0 pending") {
			t.Errorf("migrate status stdout = %q, want '0 pending'", stdout.String())
		}
		if backend.callCount() != 1 {
			t.Errorf("GSM call count = %d, want 1", backend.callCount())
		}
	})

	t.Run("migrate_status_resolves_explicit_gsm_ref", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"custom-migrate-db": dbPath,
			},
		}
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"migrate", "status", "--dialect", "sqlite"},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "staging",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"DATABASE_URL":         "gsm:custom-migrate-db",
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
			},
		)
		if code != 0 {
			t.Fatalf("migrate status (gsm ref) exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if backend.callCount() != 1 {
			t.Errorf("GSM call count = %d, want 1", backend.callCount())
		}
	})

	t.Run("migrate_help_and_dsn_flag_skip_gsm", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{secrets: map[string]string{}}
		env := mapLookup(map[string]string{
			"HUGO_ENV":             "dev",
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"missing-secret"}`,
		})
		for _, args := range [][]string{
			{"migrate", "--help"},
			{"migrate", "status", "--dialect", "sqlite", "--dsn", dbPath},
		} {
			var stdout, stderr bytes.Buffer
			code := runCLIWithOpts(ctx, args, &stdout, &stderr, env, cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
			})
			if code != 0 {
				t.Fatalf("runCLI(%v) exit = %d, want 0 (stderr=%s)", args, code, stderr.String())
			}
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM call count = %d, want 0 for --help and explicit --dsn", backend.callCount())
		}
	})

	t.Run("migrate_gsm_error_fails_loudly_without_default_dsn_fallback", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{secrets: map[string]string{}}
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"migrate", "status"},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"missing-db-secret"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
			},
		)
		if code != 1 {
			t.Fatalf("migrate status with missing GSM secret exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "Secret Manager") {
			t.Errorf("expected Secret Manager error in stderr, got: %s", stderr.String())
		}
	})

	t.Run("seed_resolves_database_url_from_secret_ids_json", func(t *testing.T) {
		const wantDSN = "postgres://hugo:gsm-seed-pass@10.20.0.10:5432/hugo?sslmode=require"
		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": wantDSN,
			},
		}
		var gotDSN string
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"seed", "--dir", manifestsDir},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
					gotDSN = dsn
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if code != 0 {
			t.Fatalf("seed exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if gotDSN != wantDSN {
			t.Errorf("seed StoreFactory DSN = %q, want %q", gotDSN, wantDSN)
		}
		if backend.callCount() != 1 {
			t.Errorf("GSM call count = %d, want 1", backend.callCount())
		}
	})

	t.Run("seed_resolves_explicit_gsm_ref", func(t *testing.T) {
		const wantDSN = "postgres://hugo:ref-seed-pass@10.20.0.11:5432/hugo?sslmode=require"
		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"custom-seed-db": wantDSN,
			},
		}
		var gotDSN string
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"seed", "--dir", manifestsDir},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"DATABASE_URL":         "gsm:custom-seed-db",
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
					gotDSN = dsn
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if code != 0 {
			t.Fatalf("seed (gsm ref) exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if gotDSN != wantDSN {
			t.Errorf("seed StoreFactory DSN = %q, want %q", gotDSN, wantDSN)
		}
	})

	t.Run("seed_prod_guard_refuses_before_gsm_or_db", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": "postgres://hugo:prod-pass@10.20.0.12:5432/hugo",
			},
		}
		storeCalled := false
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"seed", "--dir", manifestsDir},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "prod",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, _ string) (seed.Store, func() error, error) {
					storeCalled = true
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if code != 1 {
			t.Fatalf("seed in prod exit = %d, want 1 (stderr=%s)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "SEED_DEMO=1") {
			t.Errorf("expected SEED_DEMO=1 refusal in stderr, got: %s", stderr.String())
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM called %d times on prod refusal, want 0", backend.callCount())
		}
		if storeCalled {
			t.Errorf("seed StoreFactory must not be called when prod guard refuses")
		}
	})

	t.Run("seed_help_skips_gsm", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{secrets: map[string]string{}}
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"seed", "--help"},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"missing-secret"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
			},
		)
		if code != 0 {
			t.Fatalf("seed --help exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM call count = %d, want 0 for seed --help", backend.callCount())
		}
	})

	t.Run("seed_gsm_error_fails_loudly_before_db", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{secrets: map[string]string{}}
		storeCalled := false
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"seed", "--dir", manifestsDir},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"missing-seed-secret"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, _ string) (seed.Store, func() error, error) {
					storeCalled = true
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if code != 1 {
			t.Fatalf("seed with missing GSM secret exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "Secret Manager") {
			t.Errorf("expected Secret Manager error in stderr, got: %s", stderr.String())
		}
		if storeCalled {
			t.Errorf("seed StoreFactory must not be called when GSM lookup fails")
		}
	})

	t.Run("seed_env_local_reset_with_dev_shell_env_never_calls_gsm", func(t *testing.T) {
		workDir := t.TempDir()
		cfgDir := filepath.Join(workDir, "config")
		if err := os.MkdirAll(cfgDir, 0o755); err != nil {
			t.Fatalf("mkdir config: %v", err)
		}
		localEnv := "POSTGRES_HOST=127.0.0.1\nPOSTGRES_PORT=5432\nPOSTGRES_USER=hugo\nPOSTGRES_PASSWORD=hugo\nPOSTGRES_DB=hugo\nDATABASE_URL=postgres://hugo:hugo@postgres:5432/hugo?sslmode=disable\n"
		if err := os.WriteFile(filepath.Join(cfgDir, "local.env"), []byte(localEnv), 0o600); err != nil {
			t.Fatalf("write config/local.env: %v", err)
		}
		t.Chdir(workDir)

		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": "postgres://hugo:LIVE-DEV-CLOUD@10.99.0.1:5432/hugo?sslmode=require",
			},
		}
		var gotDSN string
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"seed", "--env", "local", "--reset", "--dir", manifestsDir},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "dev",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
					gotDSN = dsn
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if code != 0 {
			t.Fatalf("seed --env local --reset exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM called %d times for seed --env local --reset, want 0", backend.callCount())
		}
		if strings.Contains(gotDSN, "LIVE-DEV-CLOUD") || !strings.Contains(gotDSN, "127.0.0.1:5432") {
			t.Errorf("seed --env local --reset resolved DSN = %q, want host-local 127.0.0.1:5432 from config/local.env", gotDSN)
		}
	})

	t.Run("seed_env_dev_with_local_shell_env_resolves_gsm", func(t *testing.T) {
		const wantDSN = "postgres://hugo:dev-cloud-pass@10.20.0.20:5432/hugo?sslmode=require"
		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": wantDSN,
			},
		}
		var gotDSN string
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(
			ctx,
			[]string{"seed", "--env", "dev", "--dir", manifestsDir},
			&stdout, &stderr,
			mapLookup(map[string]string{
				"HUGO_ENV":             "local",
				"SEED_DEMO":            "1",
				"GOOGLE_CLOUD_PROJECT": "demo-proj",
				"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
			}),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
					gotDSN = dsn
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if code != 0 {
			t.Fatalf("seed --env dev exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if gotDSN != wantDSN {
			t.Errorf("seed --env dev DSN = %q, want %q", gotDSN, wantDSN)
		}
		if backend.callCount() != 1 {
			t.Errorf("GSM call count = %d, want 1", backend.callCount())
		}
	})

	t.Run("unset_hugo_env_defaults_to_local_and_skips_gsm_on_migrate_and_seed", func(t *testing.T) {
		t.Chdir(t.TempDir())
		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"hugo-database-url": "postgres://hugo:cloud@10.20.0.21:5432/hugo",
			},
		}
		env := mapLookup(map[string]string{
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
		})
		const wantErr = "database DSN not configured"

		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(ctx, []string{"migrate", "status"}, &stdout, &stderr, env, cliRuntimeOpts{
			loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
		})
		if code != 1 || !strings.Contains(stderr.String(), wantErr) {
			t.Errorf("migrate status exit=%d stderr=%q, want 1 with %q (DSN resolution reached, GSM fallback skipped)", code, stderr.String(), wantErr)
		}

		stdout.Reset()
		stderr.Reset()
		storeCalled := false
		code = runCLIWithOpts(ctx, []string{"seed", "--dir", manifestsDir}, &stdout, &stderr, env, cliRuntimeOpts{
			loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
			seedStoreFactory: func(_ context.Context, _ string) (seed.Store, func() error, error) {
				storeCalled = true
				return fakeSeedStore{}, nil, nil
			},
		})
		if code != 1 || !strings.Contains(stderr.String(), wantErr) {
			t.Errorf("seed exit=%d stderr=%q, want 1 with %q (DSN resolution reached, GSM fallback skipped)", code, stderr.String(), wantErr)
		}
		if storeCalled {
			t.Errorf("seed StoreFactory called without a configured DSN")
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM called %d times when HUGO_ENV is unset (defaults to local), want 0", backend.callCount())
		}
	})

	t.Run("env_file_expands_gsm_database_url_and_project_on_migrate_and_seed", func(t *testing.T) {
		const wantSeedDSN = "postgres://hugo:dotenv-seed@10.20.0.22:5432/hugo?sslmode=require"
		migrateEnvFile := filepath.Join(t.TempDir(), "migrate.env")
		if err := os.WriteFile(migrateEnvFile, []byte("GOOGLE_CLOUD_PROJECT=dotenv-proj\nDATABASE_URL=gsm:dotenv-migrate-db\n"), 0o600); err != nil {
			t.Fatalf("write migrate.env: %v", err)
		}
		seedEnvFile := filepath.Join(t.TempDir(), "seed.env")
		if err := os.WriteFile(seedEnvFile, []byte("GOOGLE_CLOUD_PROJECT=dotenv-proj\nDATABASE_URL=gsm:dotenv-seed-db\n"), 0o600); err != nil {
			t.Fatalf("write seed.env: %v", err)
		}

		backend := &fakeCLIGSMBackend{
			secrets: map[string]string{
				"dotenv-migrate-db": dbPath,
				"dotenv-seed-db":    wantSeedDSN,
			},
		}

		var stdout, stderr bytes.Buffer
		migCode := runCLIWithOpts(
			ctx,
			[]string{"migrate", "status", "--dialect", "sqlite", "--env-file", migrateEnvFile},
			&stdout, &stderr,
			mapLookup(nil),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
			},
		)
		if migCode != 0 {
			t.Fatalf("migrate --env-file gsm expansion exit = %d, want 0 (stderr=%s)", migCode, stderr.String())
		}

		var gotSeedDSN string
		stdout.Reset()
		stderr.Reset()
		seedCode := runCLIWithOpts(
			ctx,
			[]string{"seed", "--dir", manifestsDir, "--env-file=" + seedEnvFile},
			&stdout, &stderr,
			mapLookup(nil),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
					gotSeedDSN = dsn
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if seedCode != 0 {
			t.Fatalf("seed --env-file gsm expansion exit = %d, want 0 (stderr=%s)", seedCode, stderr.String())
		}
		if gotSeedDSN != wantSeedDSN {
			t.Errorf("seed --env-file GSM DSN = %q, want %q", gotSeedDSN, wantSeedDSN)
		}
		if backend.callCount() != 2 {
			t.Errorf("GSM call count = %d, want 2", backend.callCount())
		}

		// Also verify config/<env>.env resolution via --env <name> (no --env-file).
		workDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(workDir, "config"), 0o755); err != nil {
			t.Fatalf("mkdir config: %v", err)
		}
		if err := os.WriteFile(filepath.Join(workDir, "config", "dev.env"), []byte("GOOGLE_CLOUD_PROJECT=dotenv-proj\nDATABASE_URL=gsm:dotenv-seed-db\n"), 0o600); err != nil {
			t.Fatalf("write config/dev.env: %v", err)
		}
		t.Chdir(workDir)

		gotSeedDSN = ""
		stdout.Reset()
		stderr.Reset()
		envCode := runCLIWithOpts(
			ctx,
			[]string{"seed", "--dir", manifestsDir, "--env", "dev"},
			&stdout, &stderr,
			mapLookup(nil),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
					gotSeedDSN = dsn
					return fakeSeedStore{}, nil, nil
				},
			},
		)
		if envCode != 0 || gotSeedDSN != wantSeedDSN {
			t.Fatalf("seed --env dev (config/dev.env gsm expansion) = (code=%d, dsn=%q, stderr=%s), want (0, %q)", envCode, gotSeedDSN, stderr.String(), wantSeedDSN)
		}
	})

	t.Run("parse_seed_flags_stops_at_double_dash", func(t *testing.T) {
		f := parseSeedFlags([]string{"--dir", "--env", "--env", "local", "--env-file=config/local.env", "--", "--env", "dev", "--env-file", "config/dev.env"})
		if !errors.Is(f.parseErr, errSeedPositionalArgs) || f.env != "local" || f.envFile != "config/local.env" || f.dir != "--env" {
			t.Errorf("parseSeedFlags = %+v, want env=local env-file=config/local.env dir=--env and the words after -- routed to seed as positional arguments", f)
		}
	})

	t.Run("v8_4c_parse_seed_flags_last_occurrence_and_skips_values", func(t *testing.T) {
		f := parseSeedFlags([]string{"--dir", "seed/manifests", "--env", "--help", "--dir=SecretTok", "--reset=false", "--dsn", "-h"})
		if f.parseErr != nil || f.dir != "SecretTok" || f.env != "--help" || f.help || f.reset {
			t.Errorf("parseSeedFlags = %+v, want the last --dir, flag values not read as --help/-h, reset=false", f)
		}
		if !parseSeedFlags([]string{"--env", "prod", "-h"}).help || !parseSeedFlags([]string{"--reset"}).reset {
			t.Errorf("-h and bare --reset must be detected")
		}
	})

	t.Run("v9_3a_parse_seed_flags_matches_pflag", func(t *testing.T) {
		for _, tc := range []struct {
			args []string
			help bool
		}{
			{[]string{"-h=false"}, false},
			{[]string{"--help", "-h=false"}, false},
			{[]string{"-h=true"}, true},
			{[]string{"--help=false", "-h"}, true},
		} {
			if f := parseSeedFlags(tc.args); f.parseErr != nil || f.help != tc.help {
				t.Errorf("%v: help=%v err=%v, want help=%v", tc.args, f.help, f.parseErr, tc.help)
			}
		}
		f := parseSeedFlags([]string{"--env-file=", "--dir=  ", "--env", ""})
		if f.parseErr != nil || !f.envFileSet || f.envFile != "" || !f.dirSet || f.dir != "  " || !f.envSet {
			t.Errorf("explicit empty values = %+v, want them recorded as set and kept untrimmed", f)
		}
		if f := parseSeedFlags([]string{"--dir= foo "}); f.dir != " foo " {
			t.Errorf("--dir value = %q, want it untrimmed as internal/seed sees it", f.dir)
		}
		for _, args := range [][]string{{"--unknown", "--help"}, {"--dir"}, {"-x"}, {"--reset=maybe"}} {
			if parseSeedFlags(args).parseErr == nil {
				t.Errorf("%v: want a parse error", args)
			}
		}
	})
}

func writeDotenv(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

// localEnvWithComposeDatabaseURL mirrors config/local.env.example: an
// in-network Compose DATABASE_URL next to host POSTGRES_* keys. Port 1 keeps
// any accidental connect attempt fast and refused.
const localEnvWithComposeDatabaseURL = "POSTGRES_USER=hugo\nPOSTGRES_PASSWORD=hugo\nPOSTGRES_DB=hugo\nPOSTGRES_PORT=1\n" +
	"DATABASE_URL=postgres://hugo:hugo@postgres:5432/hugo?sslmode=disable\n"

func TestMigrateAndSeedDSNPrecedence(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()
	cloudShell := map[string]string{
		"GOOGLE_CLOUD_PROJECT": "demo-proj",
		"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
	}

	t.Run("AC3a_migrate_status_zero_flags_reads_config_local_env_postgres", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeDotenv(t, filepath.Join("config", "local.env"), localEnvWithComposeDatabaseURL)
		backend := &fakeCLIGSMBackend{secrets: map[string]string{"hugo-database-url": "postgres://gsm@10.0.0.1/hugo"}}
		loadOpts := []app.LoadOption{app.WithGSMBackend(backend)}

		_, opts, _, err := parseMigrateArgs([]string{"status"})
		if err != nil {
			t.Fatal(err)
		}
		dsn, err := resolveMigrateDSN(ctx, opts, migrate.DialectPostgres, mapLookup(cloudShell), loadOpts...)
		if err != nil {
			t.Fatalf("resolveMigrateDSN: %v", err)
		}
		if !strings.Contains(dsn, "@127.0.0.1:1/hugo") {
			t.Errorf("zero-flag DSN host = %q, want config/local.env POSTGRES_* on 127.0.0.1:1", migrate.RedactDSN(dsn))
		}

		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(ctx, []string{"migrate", "status"}, &stdout, &stderr, mapLookup(cloudShell), cliRuntimeOpts{loadOpts: loadOpts})
		if code != 1 || !strings.Contains(stderr.String(), "127.0.0.1:1/hugo") {
			t.Errorf("hugo-cloud migrate status exit=%d stderr=%q, want a refused connect to 127.0.0.1:1", code, stderr.String())
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM call count = %d, want 0 for local dotenv POSTGRES_*", backend.callCount())
		}
	})

	t.Run("AC3a_migrate_uppercase_env_local_reads_config_local_env", func(t *testing.T) {
		t.Chdir(t.TempDir())
		writeDotenv(t, filepath.Join("config", "local.env"), localEnvWithComposeDatabaseURL)
		_, opts, _, err := parseMigrateArgs([]string{"status", "--env", "LOCAL"})
		if err != nil {
			t.Fatal(err)
		}
		dsn, err := resolveMigrateDSN(ctx, opts, migrate.DialectPostgres, mapLookup(nil))
		if err != nil {
			t.Fatalf("resolveMigrateDSN: %v", err)
		}
		if !strings.Contains(dsn, "@127.0.0.1:1/hugo") {
			t.Errorf("--env LOCAL DSN = %q, want config/local.env POSTGRES_*", migrate.RedactDSN(dsn))
		}
	})

	t.Run("AC3b_caller_postgres_env_beats_dotenv_gsm_and_secret_ids", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "dev.env")
		writeDotenv(t, envFile, "DATABASE_URL=gsm:dotenv-db\n")
		backend := &fakeCLIGSMBackend{secrets: map[string]string{
			"dotenv-db":         "postgres://dotenv@10.0.0.2/hugo",
			"hugo-database-url": "postgres://mapped@10.0.0.3/hugo",
		}}
		shell := map[string]string{"HUGO_ENV": "dev", "POSTGRES_HOST": "10.9.8.7"}
		for k, v := range cloudShell {
			shell[k] = v
		}
		_, opts, _, err := parseMigrateArgs([]string{"status", "--env-file", envFile})
		if err != nil {
			t.Fatal(err)
		}
		dsn, err := resolveMigrateDSN(ctx, opts, migrate.DialectPostgres, mapLookup(shell), app.WithGSMBackend(backend))
		if err != nil {
			t.Fatalf("resolveMigrateDSN: %v", err)
		}
		if !strings.Contains(dsn, "@10.9.8.7:5432/") {
			t.Errorf("DSN = %q, want caller POSTGRES_HOST", migrate.RedactDSN(dsn))
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM call count = %d, want 0 when caller POSTGRES_* is set", backend.callCount())
		}
	})

	t.Run("AC3b_caller_database_url_gsm_beats_caller_postgres_env", func(t *testing.T) {
		const wantDSN = "postgres://hugo:pw@10.0.0.4:5432/hugo"
		backend := &fakeCLIGSMBackend{secrets: map[string]string{"explicit-db": wantDSN}}
		shell := map[string]string{"DATABASE_URL": "gsm:explicit-db", "POSTGRES_HOST": "10.9.8.7", "GOOGLE_CLOUD_PROJECT": "demo-proj"}
		_, opts, _, err := parseMigrateArgs([]string{"status"})
		if err != nil {
			t.Fatal(err)
		}
		dsn, err := resolveMigrateDSN(ctx, opts, migrate.DialectPostgres, mapLookup(shell), app.WithGSMBackend(backend))
		if err != nil || dsn != wantDSN {
			t.Errorf("DSN = %q err=%v, want the expanded caller gsm: reference", migrate.RedactDSN(dsn), err)
		}
	})

	t.Run("AC2_migrate_gsm_database_url_without_project_fails_loudly", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(ctx, []string{"migrate", "status"}, &stdout, &stderr,
			mapLookup(map[string]string{"DATABASE_URL": "gsm:DATABASE_URL"}), cliRuntimeOpts{})
		if code != 1 || !strings.Contains(stderr.String(), "GOOGLE_CLOUD_PROJECT") {
			t.Errorf("exit=%d stderr=%q, want a GOOGLE_CLOUD_PROJECT error", code, stderr.String())
		}
	})

	t.Run("AC3a_seed_zero_flags_reads_config_local_env_postgres", func(t *testing.T) {
		manifestsDir := t.TempDir()
		writeDotenv(t, filepath.Join(manifestsDir, "000-index.yaml"), "version: 1\nmanifests: []\n")
		t.Chdir(t.TempDir())
		writeDotenv(t, filepath.Join("config", "local.env"), localEnvWithComposeDatabaseURL)
		backend := &fakeCLIGSMBackend{secrets: map[string]string{}}

		var gotDSN string
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(ctx, []string{"seed", "--dir", manifestsDir}, &stdout, &stderr, mapLookup(cloudShell),
			cliRuntimeOpts{
				loadOpts: []app.LoadOption{app.WithGSMBackend(backend)},
				seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
					gotDSN = dsn
					return fakeSeedStore{}, nil, nil
				},
			})
		if code != 0 {
			t.Fatalf("seed exit = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if !strings.Contains(gotDSN, "@127.0.0.1:1/hugo") {
			t.Errorf("seed DSN = %q, want config/local.env POSTGRES_*", migrate.RedactDSN(gotDSN))
		}
		if backend.callCount() != 0 {
			t.Errorf("GSM call count = %d, want 0", backend.callCount())
		}
	})
}

func TestSeedArgsWithEnvFile(t *testing.T) {
	t.Chdir(t.TempDir())
	args := []string{"--reset"}
	if got := seedArgsWithEnvFile(args, "", "x.env", mapLookup(nil)); len(got) != 1 {
		t.Errorf("explicit --env-file must not be changed, got %v", got)
	}
	if got := seedArgsWithEnvFile(args, "dev", "", mapLookup(nil)); len(got) != 1 {
		t.Errorf("--env dev already maps to config/dev.env in internal/seed, got %v", got)
	}
	got := seedArgsWithEnvFile(args, "LOCAL", "", mapLookup(nil))
	if len(got) != 3 || got[1] != filepath.Join("config", "local.env") {
		t.Errorf("--env LOCAL should pass config/local.env, got %v", got)
	}
	got = seedArgsWithEnvFile(args, "", "", mapLookup(map[string]string{"HUGO_ENV_FILE": "/tmp/h.env"}))
	if len(got) != 3 || got[0] != "--env-file" || got[1] != "/tmp/h.env" {
		t.Errorf("HUGO_ENV_FILE should be passed to seed, got %v", got)
	}
}

func TestCLIStderrScrubsCredentials(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()

	t.Run("prod2_migrate_env_file_dsn_is_not_echoed", func(t *testing.T) {
		for _, path := range []string{"postgres://u:CliEnvFilePw@db/hugo", "CliEnvFilePw", "u:CliEnvFilePw@db"} {
			var stdout, stderr bytes.Buffer
			code := runCLIWithOpts(ctx, []string{"migrate", "status", "--env-file", path}, &stdout, &stderr, mapLookup(nil), cliRuntimeOpts{})
			if code != 1 || stdout.Len() != 0 || strings.Contains(stderr.String(), "CliEnvFilePw") || !strings.Contains(stderr.String(), "[REDACTED]") {
				t.Errorf("--env-file %d chars: exit=%d stdout=%q stderr=%q, want exit 1, no stdout and the path redacted", len(path), code, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("prod2_prod4_serve_hugo_env_file_dsn_is_not_echoed", func(t *testing.T) {
		for _, path := range []string{"postgres://u:ServeEnvFilePw@db/hugo", "ServeEnvFilePw", "u:ServeEnvFilePw@db"} {
			var stdout, stderr bytes.Buffer
			code := runCLIWithOpts(ctx, []string{"serve", "--role", "hub"}, &stdout, &stderr,
				mapLookup(map[string]string{"HUGO_ENV_FILE": path}), cliRuntimeOpts{disableAutoDeps: true})
			if code != 1 || stdout.Len() != 0 || strings.Contains(stderr.String(), "ServeEnvFilePw") || !strings.Contains(stderr.String(), "[REDACTED]") {
				t.Errorf("HUGO_ENV_FILE %d chars: exit=%d stdout=%q stderr=%q, want exit 1, no stdout and the path redacted", len(path), code, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("prod2_migrate_gsm_dsn_typo_is_not_echoed", func(t *testing.T) {
		env := mapLookup(map[string]string{
			"DATABASE_URL":         "gsm:postgres://user:GsmTypoPw@db/hugo",
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
		})
		store := &leakyCLISecrets{}
		backend := &leakyCLIGSMBackend{}
		for name, opts := range map[string]cliRuntimeOpts{
			"injected_store": {loadOpts: []app.LoadOption{app.WithLoadSecretsStore(store)}},
			"gsm_backend":    {loadOpts: []app.LoadOption{app.WithGSMBackend(backend)}},
		} {
			var stdout, stderr bytes.Buffer
			code := runCLIWithOpts(ctx, []string{"migrate", "status"}, &stdout, &stderr, env, opts)
			for _, leak := range []string{"GsmTypoPw", "GsmPayloadPw", "postgres://user", "BareBackendTok"} {
				if strings.Contains(stdout.String()+stderr.String(), leak) {
					t.Errorf("%s: stdout=%q stderr=%q leaked %q", name, stdout.String(), stderr.String(), leak)
				}
			}
			if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "resolve secret DATABASE_URL") {
				t.Errorf("%s: exit=%d stderr=%q, want 1 with a scrubbed secret error", name, code, stderr.String())
			}
		}
		if store.gsmCalls() == 0 {
			t.Errorf("injected store was never asked for the gsm: reference; the test would not exercise store.Get")
		}
	})

	t.Run("prod5_seed_stderr_is_scrubbed", func(t *testing.T) {
		prevSeed := seedRunner
		t.Cleanup(func() { seedRunner = prevSeed })
		registerSeedRunner(func(_ context.Context, _ []string, _, errOut io.Writer, _ func(string) (string, bool)) int {
			_, _ = io.WriteString(errOut, "seed: connect postgres://u:SeedPw@db/hugo failed\n")
			_, _ = io.WriteString(errOut, "seed: bad ref gsm: SeedRef")
			return 1
		})
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(ctx, []string{"seed"}, &stdout, &stderr, mapLookup(map[string]string{"HUGO_ENV": "local"}), cliRuntimeOpts{})
		got := stderr.String()
		if code != 1 || strings.Contains(got, "SeedPw") || strings.Contains(got, "SeedRef") ||
			!strings.Contains(got, "postgres://u:REDACTED@db/hugo failed") || !strings.Contains(got, "gsm:REDACTED") {
			t.Errorf("seed exit=%d stderr=%q, want scrubbed lines including the unterminated last one", code, got)
		}
	})
}

type leakyCLISecrets struct {
	mu    sync.Mutex
	calls []string
}

func (s *leakyCLISecrets) Get(_ context.Context, ref string) (string, error) {
	s.mu.Lock()
	s.calls = append(s.calls, ref)
	s.mu.Unlock()
	if strings.HasPrefix(ref, "gsm:") {
		return "", fmt.Errorf("access %s denied; cached payload postgres://user:GsmPayloadPw@db/hugo; raw BareBackendTok", ref)
	}
	return "", ports.ErrNotFound
}

func (s *leakyCLISecrets) Put(context.Context, string, string) error { return nil }

func (s *leakyCLISecrets) gsmCalls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if strings.HasPrefix(c, "gsm:") {
			n++
		}
	}
	return n
}

type leakyCLIGSMBackend struct{}

func (leakyCLIGSMBackend) AccessLatest(_ context.Context, project, secretID string) (string, error) {
	return "", fmt.Errorf("projects/%s/secrets/%s: payload postgres://user:GsmPayloadPw@db/hugo raw BareBackendTok", project, secretID)
}

func (leakyCLIGSMBackend) AddVersion(context.Context, string, string, string) error { return nil }

// cleanReadyEnv is os.Environ() without the variables that steer
// scripts/ready.d/10-cloud.sh (edge URLs, env config, tool binaries, ready
// overrides) or route its curl calls through a proxy, so the host running the
// tests cannot change what the script probes.
func cleanReadyEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		upper := strings.ToUpper(name)
		if strings.HasPrefix(upper, "EDGE_") || strings.HasPrefix(upper, "READY_") {
			continue
		}
		switch upper {
		case "CLOUD_ENV_CONFIG", "KUBECTL_BIN", "TERRAFORM_BIN", "TF_BIN", "GCLOUD_BIN", "TF_ENVS_DIR",
			"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func TestReadyScriptVersionsAndImpersonation(t *testing.T) {
	root := repoRoot(t)
	scriptPath := filepath.Join(root, "scripts", "ready.d", "10-cloud.sh")
	version := buildinfo.FullVersion()

	bin := t.TempDir()
	writeExec := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec(filepath.Join(bin, "kubectl"), `#!/usr/bin/env bash
svc="$(printf '%s' "$3" | sed -E 's#.*http:([^:]+):8080.*#\1#')"
ver="$FAKE_HEALTHZ_VERSION"
case "$3" in */readyz) ver="$FAKE_READYZ_VERSION" ;; esac
printf '{"service":"%s","status":"ok","version":"%s"}' "$svc" "$ver"
`)
	writeExec(filepath.Join(bin, "terraform"), `#!/usr/bin/env bash
printf '%s' "${GOOGLE_IMPERSONATE_SERVICE_ACCOUNT-<unset>}" > "$FAKE_TF_RECORD"
printf '{"edge_hosts":{"value":{"api":"http://127.0.0.1:1"}}}'
`)
	tfEnvs := t.TempDir()
	if err := os.MkdirAll(filepath.Join(tfEnvs, "dev"), 0o755); err != nil {
		t.Fatal(err)
	}
	backendSA := "hugo-installer@demo-proj.iam.gserviceaccount.com"
	writeExec(filepath.Join(tfEnvs, "dev", "backend.hcl"), "bucket = \"b\"\nimpersonate_service_account = \""+backendSA+"\"\n")

	run := func(t *testing.T, script string, extra ...string) (string, string, error) {
		t.Helper()
		record := filepath.Join(t.TempDir(), "tf-record")
		cmd := exec.Command("bash", script)
		cmd.Env = append(cleanReadyEnv(),
			"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
			"ENV=dev",
			"HUGO_API_URL=", "HUGO_API_BASE_URL=", "EDGE_API_URL=", "EDGE_TF_OUTPUTS_JSON=",
			"CLOUD_API_URL=", "CLOUD_HUB_URL=", "CLOUD_SCHEDULER_URL=", "CLOUD_WORKER_URL=",
			"CLOUD_ENV_CONFIG="+filepath.Join(t.TempDir(), "missing.yaml"),
			"TF_ENVS_DIR="+tfEnvs,
			"TERRAFORM_BIN="+filepath.Join(bin, "terraform"),
			"FAKE_TF_RECORD="+record,
			"FAKE_HEALTHZ_VERSION="+version,
			"FAKE_READYZ_VERSION="+version,
			"EXPECTED_VERSION="+version,
			"HUGO_EXPECTED_VERSION=",
			"NO_IMPERSONATE=", "IMPERSONATE_SA=",
			"GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=", "CLOUDSDK_AUTH_IMPERSONATE_SERVICE_ACCOUNT=",
		)
		cmd.Env = append(cmd.Env, extra...)
		out, err := cmd.CombinedOutput()
		recorded, _ := os.ReadFile(record)
		return string(out), string(recorded), err
	}

	writeExec(filepath.Join(bin, "docker"), `#!/usr/bin/env bash
case "$1" in
  ps) echo fakecid ;;
  exec) if [ "$3 $4 $5" = "/usr/local/bin/hugo-cloud migrate status" ]; then printf '%s\n' "$FAKE_MIGRATE_OUT"; else exit 1; fi ;;
esac
`)
	var tunnelStatus atomic.Int32
	tunnelStatus.Store(http.StatusBadRequest)
	ingress := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(buildinfo.HeaderVersion, version)
		w.Header().Set(buildinfo.HeaderCommit, buildinfo.ShortHash())
		if r.URL.Path == "/api/v1/public/platform-status" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"schemaVersion":1,"cloud":{"status":"operational"}}`))
			return
		}
		if r.URL.Path == "/api/v1/tunnel" {
			w.WriteHeader(int(tunnelStatus.Load()))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(ingress.Close)
	local := func(t *testing.T, extra ...string) string {
		t.Helper()
		out, _, _ := run(t, scriptPath, append([]string{"ENV=local", "HUGO_API_URL=" + ingress.URL, "HUGO_BASE_URL=" + ingress.URL, "FAKE_MIGRATE_OUT=0 pending"}, extra...)...)
		return out
	}

	t.Run("v10_3a_hub_tunnel_accepts_spec_400", func(t *testing.T) {
		for status, ok := range map[int]bool{http.StatusBadRequest: true, http.StatusSwitchingProtocols: true, http.StatusUnauthorized: true, http.StatusUpgradeRequired: true, http.StatusInternalServerError: false} {
			tunnelStatus.Store(int32(status))
			out := local(t)
			want := fmt.Sprintf(`"id":"hub-tunnel","ok":%v,"status":"%d"`, ok, status)
			if !strings.Contains(out, want) {
				t.Errorf("tunnel HTTP %d: want %s in:\n%s", status, want, out)
			}
		}
		tunnelStatus.Store(http.StatusBadRequest)
	})

	t.Run("v10_3b_migrations_require_exactly_zero_pending", func(t *testing.T) {
		for migrateOut, ok := range map[string]bool{
			"0 pending":                   true,
			"applied 12, 0 pending":       true,
			"10 pending":                  false,
			"applied 2, 20 pending":       false,
			"migrations: 100 pending (x)": false,
		} {
			out := local(t, "FAKE_MIGRATE_OUT="+migrateOut)
			want := fmt.Sprintf(`"id":"migrations","ok":%v`, ok)
			if !strings.Contains(out, want) {
				t.Errorf("migrate status %q: want %s in:\n%s", migrateOut, want, out)
			}
		}
	})

	t.Run("v10_4b_ambient_ready_env_is_stripped", func(t *testing.T) {
		for _, kv := range [][2]string{
			{"EDGE_API_URL", "http://ambient.invalid"}, {"edge_tf_outputs_json", "{}"}, {"CLOUD_ENV_CONFIG", "/ambient.yaml"},
			{"READY_TIMEOUT", "1"}, {"KUBECTL_BIN", "/ambient/kubectl"}, {"TERRAFORM_BIN", "/ambient/tf"}, {"TF_BIN", "/ambient/tf"},
			{"GCLOUD_BIN", "/ambient/gcloud"}, {"TF_ENVS_DIR", "/ambient"}, {"HTTPS_PROXY", "http://127.0.0.1:1"}, {"http_proxy", "http://127.0.0.1:1"},
			{"ALL_PROXY", "http://127.0.0.1:1"}, {"no_proxy", "none"},
		} {
			t.Setenv(kv[0], kv[1])
		}
		t.Setenv("HUGO_KEEP_ME", "1")
		env := strings.Join(cleanReadyEnv(), "\n")
		for _, name := range []string{"EDGE_API_URL", "edge_tf_outputs_json", "CLOUD_ENV_CONFIG", "READY_TIMEOUT", "KUBECTL_BIN", "TERRAFORM_BIN", "TF_BIN", "GCLOUD_BIN", "TF_ENVS_DIR", "HTTPS_PROXY", "http_proxy", "ALL_PROXY", "no_proxy"} {
			if strings.Contains("\n"+env, "\n"+name+"=") {
				t.Errorf("cleanReadyEnv kept %s", name)
			}
		}
		if !strings.Contains(env, "HUGO_KEEP_ME=1") {
			t.Errorf("cleanReadyEnv dropped an unrelated variable")
		}
		tunnelStatus.Store(http.StatusBadRequest)
		if out := local(t); !strings.Contains(out, `"id":"hub-tunnel","ok":true`) {
			t.Errorf("ambient proxy/edge env changed the probe:\n%s", out)
		}
	})

	t.Run("prod6_kubectl_readyz_version_mismatch_fails", func(t *testing.T) {
		out, _, err := run(t, scriptPath, "FAKE_READYZ_VERSION=0.0.0-stale")
		if err == nil {
			t.Fatalf("want a non-zero exit:\n%s", out)
		}
		if !strings.Contains(out, `"id":"cloud-api-readyz","ok":false,"status":"version-mismatch"`) {
			t.Errorf("want cloud-api-readyz version-mismatch:\n%s", out)
		}
		if !strings.Contains(out, `"id":"cloud-api-healthz","ok":true`) {
			t.Errorf("want cloud-api-healthz ok with the expected version:\n%s", out)
		}
	})

	t.Run("prod7_empty_buildinfo_fails_closed", func(t *testing.T) {
		for name, buildinfoBody := range map[string]string{
			"buildinfo_fails":        "#!/usr/bin/env bash\nexit 1\n",
			"buildinfo_prints_empty": "#!/usr/bin/env bash\nexit 0\n",
		} {
			fakeRoot := t.TempDir()
			if err := os.MkdirAll(filepath.Join(fakeRoot, "scripts", "ready.d"), 0o755); err != nil {
				t.Fatal(err)
			}
			body, err := os.ReadFile(scriptPath)
			if err != nil {
				t.Fatal(err)
			}
			fakeScript := filepath.Join(fakeRoot, "scripts", "ready.d", "10-cloud.sh")
			writeExec(fakeScript, string(body))
			writeExec(filepath.Join(fakeRoot, "scripts", "buildinfo.sh"), buildinfoBody)

			out, _, err := run(t, fakeScript, "EXPECTED_VERSION=")
			if err == nil || !strings.Contains(out, `"id":"cloud-expected-version","ok":false`) {
				t.Errorf("%s: err=%v, want a failing cloud-expected-version check:\n%s", name, err, out)
			}
			if strings.Contains(out, `"ok":true`) {
				t.Errorf("%s: no probe may pass without an expected version:\n%s", name, out)
			}
		}
	})

	t.Run("prod8_impersonation_from_backend_hcl_by_default", func(t *testing.T) {
		_, recorded, _ := run(t, scriptPath)
		if recorded != backendSA {
			t.Errorf("terraform GOOGLE_IMPERSONATE_SERVICE_ACCOUNT = %q, want %q from backend.hcl", recorded, backendSA)
		}
	})

	t.Run("prod8_no_impersonate_and_sentinels_skip_impersonation", func(t *testing.T) {
		for _, extra := range [][]string{
			{"NO_IMPERSONATE=1", "GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=someone@demo-proj.iam.gserviceaccount.com"},
			{"NO_IMPERSONATE=true"},
			{"NO_IMPERSONATE=YES"},
			{"IMPERSONATE_SA=none"},
			{"IMPERSONATE_SA=false"},
			{"IMPERSONATE_SA=0"},
			{"IMPERSONATE_SA=-"},
		} {
			_, recorded, _ := run(t, scriptPath, extra...)
			if recorded != "<unset>" {
				t.Errorf("%v: terraform saw GOOGLE_IMPERSONATE_SERVICE_ACCOUNT=%q, want it unset", extra, recorded)
			}
		}
	})
}

func TestResolveMigrateDSNSQLiteIgnoresPostgresEnv(t *testing.T) {
	ctx := context.Background()
	envFile := filepath.Join(t.TempDir(), "x.env")
	writeDotenv(t, envFile, "POSTGRES_HOST=10.1.1.1\nDATABASE_URL=gsm:sqlite-db\n")
	_, opts, _, err := parseMigrateArgs([]string{"status", "--dialect", "sqlite", "--env-file", envFile})
	if err != nil {
		t.Fatal(err)
	}

	backend := &fakeCLIGSMBackend{secrets: map[string]string{"sqlite-db": "/var/lib/hugo/bot.db"}}
	shell := mapLookup(map[string]string{"POSTGRES_HOST": "10.9.8.7", "GOOGLE_CLOUD_PROJECT": "demo-proj"})
	dsn, err := resolveMigrateDSN(ctx, opts, migrate.DialectSQLite, shell, app.WithGSMBackend(backend))
	if err != nil || dsn != "/var/lib/hugo/bot.db" {
		t.Errorf("sqlite DSN = %q err=%v, want the expanded dotenv gsm: reference", dsn, err)
	}

	dsn, err = resolveMigrateDSN(ctx, opts, migrate.DialectSQLite, mapLookup(map[string]string{"POSTGRES_HOST": "10.9.8.7"}))
	if err == nil || strings.HasPrefix(dsn, "gsm:") {
		t.Errorf("sqlite without project: dsn=%q err=%v, want an error and never a literal gsm: DSN", dsn, err)
	}
}

func TestSeedTypedPathScrubbingAndDotenvEnvGuard(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()

	t.Run("v7_5_schemeless_secret_paths_are_scrubbed", func(t *testing.T) {
		for name, tc := range map[string]struct {
			args []string
			env  map[string]string
		}{
			"env_file_flag": {args: []string{"seed", "--env-file", "SchemelessSeedTok"}, env: map[string]string{"HUGO_ENV": "local"}},
			"hugo_env_file": {args: []string{"seed"}, env: map[string]string{"HUGO_ENV": "local", "HUGO_ENV_FILE": "SchemelessSeedTok"}},
			"dir_flag":      {args: []string{"seed", "--dir", "SchemelessSeedTok"}, env: map[string]string{"HUGO_ENV": "local"}},
		} {
			var stdout, stderr bytes.Buffer
			code := runCLIWithOpts(ctx, tc.args, &stdout, &stderr, mapLookup(tc.env), cliRuntimeOpts{})
			if code == 0 || strings.Contains(stderr.String()+stdout.String(), "SchemelessSeedTok") || !strings.Contains(stderr.String(), "[REDACTED]") {
				t.Errorf("%s: exit=%d stderr=%q, want a failure with the path redacted", name, code, stderr.String())
			}
		}
	})

	t.Run("v7_5_lookup_error_is_scrubbed", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		store := &leakyCLISecrets{}
		code := runCLIWithOpts(ctx, []string{"seed"}, &stdout, &stderr, mapLookup(map[string]string{
			"HUGO_ENV":             "local",
			"DATABASE_URL":         "gsm:seed-db-SeedRefTok",
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
		}), cliRuntimeOpts{
			loadOpts: []app.LoadOption{app.WithLoadSecretsStore(store)},
			seedStoreFactory: func(context.Context, string) (seed.Store, func() error, error) {
				return fakeSeedStore{}, nil, nil
			},
		})
		got := stdout.String() + stderr.String()
		if code == 0 || stdout.Len() != 0 || strings.Contains(got, "SeedRefTok") || strings.Contains(got, "GsmPayloadPw") || strings.Contains(got, "BareBackendTok") ||
			!strings.Contains(stderr.String(), "resolve secret DATABASE_URL") {
			t.Errorf("exit=%d stdout=%q stderr=%q, want only the scrubbed secret error", code, stdout.String(), stderr.String())
		}
	})

	prodEnvFile := filepath.Join(t.TempDir(), "prod.env")
	writeDotenv(t, prodEnvFile, "HUGO_ENV=prod\nDATABASE_URL=postgres://hugo:ProdDotenvPw@10.0.0.9:5432/hugo\n")
	runSeedStreams := func(args []string, env map[string]string) (code int, stdout, stderr string, opened int) {
		var outBuf, errBuf bytes.Buffer
		code = runCLIWithOpts(ctx, args, &outBuf, &errBuf, mapLookup(env), cliRuntimeOpts{
			seedStoreFactory: func(context.Context, string) (seed.Store, func() error, error) {
				opened++
				return fakeSeedStore{}, nil, nil
			},
		})
		return code, outBuf.String(), errBuf.String(), opened
	}
	// runSeed returns the exit code, stderr followed by stdout (so every leak
	// check covers both streams, including --json output), and how many
	// stores were opened.
	runSeed := func(args []string, env map[string]string) (int, string, int) {
		code, stdout, stderr, opened := runSeedStreams(args, env)
		return code, stderr + stdout, opened
	}

	manifestDir := t.TempDir()
	writeDotenv(t, filepath.Join(manifestDir, "000-index.yaml"), "version: 1\nmanifests: []\n")
	prodDemoEnvFile := filepath.Join(t.TempDir(), "prod-demo.env")
	writeDotenv(t, prodDemoEnvFile, "HUGO_ENV=prod\nSEED_DEMO=1\nDATABASE_URL=postgres://hugo:ProdDotenvPw@10.0.0.9:5432/hugo\n")

	t.Run("v7_6_hugo_env_file_prod_with_local_env_needs_seed_demo", func(t *testing.T) {
		cases := map[string]struct {
			args []string
			env  map[string]string
		}{
			"seed_env_local":   {args: []string{"seed", "--env", "local"}, env: map[string]string{"HUGO_ENV_FILE": prodEnvFile}},
			"caller_env_local": {args: []string{"seed"}, env: map[string]string{"HUGO_ENV_FILE": prodEnvFile, "HUGO_ENV": "local"}},
			"env_file_flag":    {args: []string{"seed", "--env", "local", "--env-file", prodEnvFile}, env: nil},
			"dotenv_demo_line": {args: []string{"seed", "--env", "local"}, env: map[string]string{"HUGO_ENV_FILE": prodDemoEnvFile}},
		}
		for name, tc := range cases {
			code, out, opened := runSeed(tc.args, tc.env)
			if code == 0 || opened != 0 || !strings.Contains(out, "refused") || strings.Contains(out, "ProdDotenvPw") {
				t.Errorf("%s: exit=%d opened=%d out=%q, want a refusal before any DB connection", name, code, opened, out)
			}
		}

		for _, demo := range []string{"1", " TRUE ", "true"} {
			for _, args := range [][]string{{"seed", "--env", "local", "--dir", manifestDir}, {"seed", "--dir", manifestDir}} {
				code, out, opened := runSeed(args, map[string]string{"HUGO_ENV_FILE": prodEnvFile, "SEED_DEMO": demo})
				if code != 0 || opened != 1 {
					t.Errorf("SEED_DEMO=%q %v: exit=%d opened=%d out=%q, want the guard to pass and seed to finish", demo, args, code, opened, out)
				}
			}
		}
	})

	t.Run("v8_5_seed_store_factory_errors_are_scrubbed", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLIWithOpts(ctx, []string{"seed", "--dir", manifestDir}, &stdout, &stderr, mapLookup(map[string]string{
			"HUGO_ENV":     "local",
			"DATABASE_URL": "postgres://hugo:FactoryDsnPw@10.0.0.9:5432/hugo",
		}), cliRuntimeOpts{
			seedStoreFactory: func(_ context.Context, dsn string) (seed.Store, func() error, error) {
				return nil, nil, errors.Join(fmt.Errorf("dial %s failed", dsn), &fs.PathError{Op: "open", Path: "FactoryPathTok", Err: fs.ErrPermission},
					errors.New("driver said BareFactoryTok"))
			},
		})
		got := stderr.String() + stdout.String()
		if code == 0 || strings.Contains(got, "FactoryDsnPw") || strings.Contains(got, "FactoryPathTok") || strings.Contains(got, "BareFactoryTok") ||
			!strings.Contains(stderr.String(), "seed: open store failed") {
			t.Errorf("exit=%d output=%q, want a scrubbed store-factory failure", code, got)
		}
	})

	t.Run("v8_4b_help_skips_guards_and_path_checks", func(t *testing.T) {
		for name, env := range map[string]map[string]string{
			"hugo_env_prod":         {"HUGO_ENV": "prod"},
			"missing_hugo_env_file": {"HUGO_ENV": "local", "HUGO_ENV_FILE": filepath.Join(t.TempDir(), "MissingHelpTok.env")},
		} {
			for _, args := range [][]string{{"seed", "--help"}, {"seed", "-h"}, {"seed", "--env", "prod", "--reset", "--help"}} {
				code, stdout, stderr, opened := runSeedStreams(args, env)
				if code != 0 || opened != 0 || stderr != "" || !strings.Contains(stdout, "Usage:") || !strings.Contains(stdout, "--env-file") ||
					strings.Contains(stdout, "refused") || strings.Contains(stdout, "MissingHelpTok") {
					t.Errorf("%s %v: exit=%d opened=%d stdout=%q stderr=%q, want seed help on stdout with exit 0", name, args, code, opened, stdout, stderr)
				}
			}
		}
		if code, _, opened := runSeed([]string{"seed", "--env", "--help"}, map[string]string{"HUGO_ENV": "local"}); code == 0 || opened != 0 {
			t.Errorf("--env --help: exit=%d opened=%d, want --help read as the --env value and rejected", code, opened)
		}
	})

	t.Run("v8_4c_last_dir_env_name_and_index_are_checked", func(t *testing.T) {
		notDir := filepath.Join(t.TempDir(), "FileDirTok")
		writeDotenv(t, notDir, "x=1\n")
		cases := map[string]struct {
			args []string
			want string
		}{
			"repeated_dir_last_wins":     {[]string{"seed", "--dir", manifestDir, "--dir", "SecretTok"}, "--dir [REDACTED]: no such file or directory"},
			"repeated_dir_equals_form":   {[]string{"seed", "--dir=" + manifestDir, "--dir=postgres://u:SecretTok@h/db"}, "--dir [REDACTED]"},
			"dir_is_a_file":              {[]string{"seed", "--dir", notDir}, "--dir [REDACTED]: not a directory"},
			"dir_without_index":          {[]string{"seed", "--dir", t.TempDir()}, "--dir [REDACTED]/000-index.yaml: no such file or directory"},
			"env_name_with_path_chars":   {[]string{"seed", "--env", "../SecretTok"}, "invalid --env value"},
			"env_name_with_secret_chars": {[]string{"seed", "--env=pw:SecretTok@x"}, "invalid --env value"},
		}
		for name, tc := range cases {
			code, out, opened := runSeed(tc.args, map[string]string{"HUGO_ENV": "local"})
			if code == 0 || opened != 0 || !strings.Contains(out, tc.want) || strings.Contains(out, "SecretTok") || strings.Contains(out, "FileDirTok") {
				t.Errorf("%s: exit=%d opened=%d out=%q, want %q without the value", name, code, opened, out, tc.want)
			}
		}
		if code, out, opened := runSeed([]string{"seed", "--dir", "SecretTok", "--dir", manifestDir}, map[string]string{"HUGO_ENV": "local", "DATABASE_URL": "postgres://hugo@127.0.0.1/hugo"}); code != 0 || opened != 1 {
			t.Errorf("--dir bad --dir good: exit=%d opened=%d out=%q, want the last --dir used", code, opened, out)
		}
	})

	t.Run("v9_4a_seed_demo_true_with_direct_prod", func(t *testing.T) {
		for _, demo := range []string{"true", " TRUE ", "True\t"} {
			for name, tc := range map[string]struct {
				args []string
				env  map[string]string
			}{
				"caller_hugo_env_prod": {[]string{"seed", "--dir", manifestDir}, map[string]string{"HUGO_ENV": "prod", "SEED_DEMO": demo, "DATABASE_URL": "postgres://hugo@127.0.0.1:5432/hugo"}},
				"env_flag_prod":        {[]string{"seed", "--env", "prod", "--dir", manifestDir}, map[string]string{"SEED_DEMO": demo, "DATABASE_URL": "postgres://hugo@127.0.0.1:5432/hugo"}},
			} {
				code, out, opened := runSeed(tc.args, tc.env)
				if code != 0 || opened != 1 {
					t.Errorf("%s SEED_DEMO=%q: exit=%d opened=%d out=%q, want the guard to pass", name, demo, code, opened, out)
				}
			}
		}

		prevSeed := seedRunner
		t.Cleanup(func() { seedRunner = prevSeed })
		var gotDemo string
		var gotArgs []string
		registerSeedRunner(func(_ context.Context, args []string, _, _ io.Writer, lookupEnv func(string) (string, bool)) int {
			gotDemo, _ = lookupEnv("SEED_DEMO")
			gotArgs = args
			return 0
		})
		for _, env := range []map[string]string{{"HUGO_ENV": "prod", "SEED_DEMO": " TRUE "}, {"SEED_DEMO": "true"}} {
			gotDemo = ""
			args := []string{"seed", "--dir", manifestDir}
			if env["HUGO_ENV"] == "" {
				args = append(args, "--env", "prod")
			}
			var stdout, stderr bytes.Buffer
			if code := runCLIWithOpts(ctx, args, &stdout, &stderr, mapLookup(env), cliRuntimeOpts{}); code != 0 || gotDemo != "1" {
				t.Errorf("%v %v: exit=%d seedRunner saw SEED_DEMO=%q, want 1 (stderr=%q)", args, env, code, gotDemo, stderr.String())
			}
		}

		var stdout, stderr bytes.Buffer
		helpArgs := []string{"seed", "--env", "prod", "--reset", "--help"}
		if code := runCLIWithOpts(ctx, helpArgs, &stdout, &stderr, mapLookup(map[string]string{"HUGO_ENV": "prod"}), cliRuntimeOpts{}); code != 0 ||
			strings.Join(gotArgs, " ") != strings.Join(helpArgs[1:], " ") {
			t.Errorf("help: exit=%d seedRunner args=%q, want the original args delegated", code, gotArgs)
		}
	})

	demoOnlyEnvFile := filepath.Join(t.TempDir(), "demo-only.env")
	writeDotenv(t, demoOnlyEnvFile, "SEED_DEMO=1\nDATABASE_URL=postgres://hugo:DemoOnlyPw@10.0.0.9:5432/hugo\n")

	t.Run("v9_4b_dotenv_seed_demo_rejected_under_caller_prod", func(t *testing.T) {
		for name, tc := range map[string]struct {
			args []string
			env  map[string]string
		}{
			"caller_prod_hugo_env_file": {[]string{"seed", "--dir", manifestDir}, map[string]string{"HUGO_ENV": "prod", "HUGO_ENV_FILE": demoOnlyEnvFile}},
			"caller_prod_env_file_flag": {[]string{"seed", "--dir", manifestDir, "--env-file", demoOnlyEnvFile}, map[string]string{"HUGO_ENV": "prod"}},
			"env_flag_prod_env_file":    {[]string{"seed", "--env", "prod", "--dir", manifestDir, "--env-file", demoOnlyEnvFile}, nil},
			"env_flag_prod_hugo_file":   {[]string{"seed", "--env", "prod", "--dir", manifestDir}, map[string]string{"HUGO_ENV_FILE": demoOnlyEnvFile}},
		} {
			code, out, opened := runSeed(tc.args, tc.env)
			if code == 0 || opened != 0 || !strings.Contains(out, "refused") || strings.Contains(out, "DemoOnlyPw") {
				t.Errorf("%s: exit=%d opened=%d out=%q, want a refusal before any DB connection", name, code, opened, out)
			}
		}
	})

	t.Run("v9_3a_help_and_flag_errors_are_delegated_with_seed_status", func(t *testing.T) {
		local := map[string]string{"HUGO_ENV": "local", "DATABASE_URL": "postgres://hugo@127.0.0.1:5432/hugo"}
		for _, args := range [][]string{{"seed", "--unknown", "--help"}, {"seed", "--reset=SecretTok"}, {"seed", "--dir"}, {"seed", "-x", "-h"}} {
			code, out, opened := runSeed(args, local)
			if code != 2 || opened != 0 || strings.Contains(out, "SecretTok") || !strings.Contains(out, "invalid seed flags") {
				t.Errorf("%v: exit=%d opened=%d out=%q, want seed's fixed flag error and exit 2", args, code, opened, out)
			}
		}
		for _, args := range [][]string{{"seed", "--unknown"}, {"seed", "--env", "../x", "--unknown"}, {"seed", "--dir=", "-x"}} {
			code, out, opened := runSeed(args, map[string]string{"HUGO_ENV": "prod"})
			if code != 2 || opened != 0 || !strings.Contains(out, "invalid seed flags") {
				t.Errorf("%v under prod: exit=%d opened=%d out=%q, want the flag error (exit 2) ahead of the guards", args, code, opened, out)
			}
		}
		for _, args := range [][]string{{"seed", "-h=false", "--dir", manifestDir}, {"seed", "--help", "-h=false", "--dir", manifestDir}} {
			if code, out, opened := runSeed(args, local); code != 0 || opened != 1 {
				t.Errorf("%v: exit=%d opened=%d out=%q, want a normal seed run", args, code, opened, out)
			}
		}
		if code, out, opened := runSeed([]string{"seed", "-h=false", "--env", "local", "--dir", manifestDir}, map[string]string{"HUGO_ENV_FILE": prodEnvFile}); code == 0 || opened != 0 || !strings.Contains(out, "refused") {
			t.Errorf("-h=false with a prod HUGO_ENV_FILE: exit=%d opened=%d out=%q, want the dotenv guard to refuse", code, opened, out)
		}
		for _, args := range [][]string{{"seed", "--env-file="}, {"seed", "--env-file", "  "}, {"seed", "--dir="}, {"seed", "--dir", " \t"}} {
			flag := strings.SplitN(strings.TrimPrefix(args[1], "--"), "=", 2)[0]
			code, out, opened := runSeed(args, local)
			if code != 1 || opened != 0 || !strings.Contains(out, "--"+flag+" [REDACTED]: empty path") {
				t.Errorf("%q: exit=%d opened=%d out=%q, want an empty-path refusal before any store", args, code, opened, out)
			}
		}
	})

	t.Run("v9_3b_env_files_and_index_must_be_readable_regular_files", func(t *testing.T) {
		t.Chdir(t.TempDir())
		local := map[string]string{"HUGO_ENV": "local", "DATABASE_URL": "postgres://hugo@127.0.0.1:5432/hugo"}
		dirEnvFile := filepath.Join(t.TempDir(), "DirEnvTok.env")
		if err := os.Mkdir(dirEnvFile, 0o755); err != nil {
			t.Fatal(err)
		}
		dirIndex := t.TempDir()
		if err := os.Mkdir(filepath.Join(dirIndex, "000-index.yaml"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join("config", "staging.env"), 0o755); err != nil {
			t.Fatal(err)
		}
		cases := map[string]struct {
			args []string
			env  map[string]string
			want string
		}{
			"env_file_flag_dir": {[]string{"seed", "--env-file", dirEnvFile, "--dir", manifestDir}, local, "--env-file [REDACTED]: is a directory"},
			"hugo_env_file_dir": {[]string{"seed", "--dir", manifestDir}, map[string]string{"HUGO_ENV_FILE": dirEnvFile, "DATABASE_URL": local["DATABASE_URL"]}, "HUGO_ENV_FILE [REDACTED]: is a directory"},
			"fallback_dir":      {[]string{"seed", "--env", "staging", "--dir", manifestDir}, map[string]string{"SEED_DEMO": "1", "DATABASE_URL": local["DATABASE_URL"]}, "env file [REDACTED]: is a directory"},
			"index_is_dir":      {[]string{"seed", "--dir", dirIndex}, local, "--dir [REDACTED]/000-index.yaml: is a directory"},
		}
		if os.Geteuid() != 0 {
			unreadableEnv := filepath.Join(t.TempDir(), "NoReadTok.env")
			writeDotenv(t, unreadableEnv, "HUGO_ENV=local\n")
			unreadableIndexDir := t.TempDir()
			writeDotenv(t, filepath.Join(unreadableIndexDir, "000-index.yaml"), "version: 1\nmanifests: []\n")
			writeDotenv(t, filepath.Join("config", "qa.env"), "HUGO_ENV=qa\n")
			for _, p := range []string{unreadableEnv, filepath.Join(unreadableIndexDir, "000-index.yaml"), filepath.Join("config", "qa.env")} {
				if err := os.Chmod(p, 0); err != nil {
					t.Fatal(err)
				}
			}
			cases["env_file_flag_unreadable"] = struct {
				args []string
				env  map[string]string
				want string
			}{[]string{"seed", "--env-file", unreadableEnv, "--dir", manifestDir}, local, "--env-file [REDACTED]: permission denied"}
			cases["index_unreadable"] = struct {
				args []string
				env  map[string]string
				want string
			}{[]string{"seed", "--dir", unreadableIndexDir}, local, "--dir [REDACTED]/000-index.yaml: permission denied"}
			cases["fallback_unreadable"] = struct {
				args []string
				env  map[string]string
				want string
			}{[]string{"seed", "--dir", manifestDir}, map[string]string{"HUGO_ENV": "qa", "SEED_DEMO": "1", "DATABASE_URL": local["DATABASE_URL"]}, "env file [REDACTED]: permission denied"}
		}
		for name, tc := range cases {
			code, out, opened := runSeed(tc.args, tc.env)
			if code != 1 || opened != 0 || !strings.Contains(out, tc.want) || strings.Contains(out, "Tok") || strings.Contains(out, "config/") {
				t.Errorf("%s: exit=%d opened=%d out=%q, want %q before any store", name, code, opened, out, tc.want)
			}
		}
	})

	t.Run("v10_4d_reset_refused_for_direct_and_implicit_prod_aliases", func(t *testing.T) {
		db := "postgres://hugo:ResetDbPw@127.0.0.1:5432/hugo"
		for _, demo := range []string{"1", "true", " TRUE "} {
			for _, prod := range []string{"prod", "PROD", "production", " Production "} {
				for name, tc := range map[string]struct {
					args []string
					env  map[string]string
				}{
					"caller_hugo_env": {[]string{"seed", "--reset", "--dir", manifestDir}, map[string]string{"HUGO_ENV": prod, "SEED_DEMO": demo, "DATABASE_URL": db}},
					"env_flag":        {[]string{"seed", "--env", strings.TrimSpace(prod), "--reset=true", "--dir", manifestDir}, map[string]string{"SEED_DEMO": demo, "DATABASE_URL": db}},
				} {
					code, out, opened := runSeed(tc.args, tc.env)
					if code == 0 || opened != 0 || !strings.Contains(out, "--reset refused in prod") || strings.Contains(out, "ResetDbPw") {
						t.Errorf("%s HUGO_ENV=%q SEED_DEMO=%q: exit=%d opened=%d out=%q, want --reset refused", name, prod, demo, code, opened, out)
					}
				}
			}
		}

		t.Chdir(t.TempDir())
		if err := os.MkdirAll("config", 0o755); err != nil {
			t.Fatal(err)
		}
		writeDotenv(t, filepath.Join("config", "local.env"), "HUGO_ENV=production\nDATABASE_URL="+db+"\n")
		writeDotenv(t, filepath.Join("config", "staging.env"), "HUGO_ENV=PROD\nDATABASE_URL="+db+"\n")
		for name, tc := range map[string]struct {
			args []string
			env  map[string]string
		}{
			"default_local_fallback_declares_production": {[]string{"seed", "--reset", "--dir", manifestDir}, map[string]string{"SEED_DEMO": "1"}},
			"caller_staging_fallback_declares_prod":      {[]string{"seed", "--reset", "--dir", manifestDir}, map[string]string{"HUGO_ENV": "staging", "SEED_DEMO": "true"}},
			"env_flag_staging_fallback_declares_prod":    {[]string{"seed", "--env", "staging", "--reset", "--dir", manifestDir}, map[string]string{"SEED_DEMO": "1"}},
		} {
			code, out, opened := runSeed(tc.args, tc.env)
			if code == 0 || opened != 0 || !strings.Contains(out, "--reset refused in prod") || strings.Contains(out, "ResetDbPw") {
				t.Errorf("%s: exit=%d opened=%d out=%q, want --reset refused from the implicit config/<env>.env", name, code, opened, out)
			}
		}

		for name, tc := range map[string]struct {
			args []string
			env  map[string]string
		}{
			"caller_PROD_without_demo":    {[]string{"seed", "--dir", manifestDir}, map[string]string{"HUGO_ENV": "PROD", "DATABASE_URL": db}},
			"env_flag_PRODUCTION_no_demo": {[]string{"seed", "--env", "PRODUCTION", "--dir", manifestDir}, map[string]string{"DATABASE_URL": db}},
			"fallback_production_no_demo": {[]string{"seed", "--dir", manifestDir}, nil},
		} {
			code, out, opened := runSeed(tc.args, tc.env)
			if code == 0 || opened != 0 || !strings.Contains(out, "refused") || strings.Contains(out, "ResetDbPw") {
				t.Errorf("%s: exit=%d opened=%d out=%q, want the prod guard to refuse", name, code, opened, out)
			}
		}
	})

	t.Run("v10_4c_json_output_never_echoes_secrets", func(t *testing.T) {
		for name, tc := range map[string]struct {
			args []string
			env  map[string]string
		}{
			"refused":        {[]string{"seed", "--json", "--dir", manifestDir}, map[string]string{"HUGO_ENV_FILE": prodEnvFile}},
			"bad_env_file":   {[]string{"seed", "--json", "--env-file", "/run/JsonPathTok/x.env"}, map[string]string{"HUGO_ENV": "local"}},
			"bad_flag_value": {[]string{"seed", "--json", "--reset=JsonFlagTok"}, nil},
		} {
			code, stdout, stderr, opened := runSeedStreams(tc.args, tc.env)
			for _, leak := range []string{"ProdDotenvPw", "JsonPathTok", "JsonFlagTok"} {
				if strings.Contains(stdout+stderr, leak) {
					t.Errorf("%s: stdout=%q stderr=%q leaked %q", name, stdout, stderr, leak)
				}
			}
			if code == 0 || opened != 0 {
				t.Errorf("%s: exit=%d opened=%d, want a failure before any store", name, code, opened)
			}
		}
	})

	t.Run("v7_6_reset_is_refused_in_prod_even_with_seed_demo", func(t *testing.T) {
		for _, args := range [][]string{{"seed", "--env", "local", "--reset"}, {"seed", "--env", "local", "--reset=true"}} {
			code, out, opened := runSeed(args, map[string]string{"HUGO_ENV_FILE": prodEnvFile, "SEED_DEMO": "1"})
			if code == 0 || opened != 0 || !strings.Contains(out, "--reset refused in prod") {
				t.Errorf("%v: exit=%d opened=%d out=%q, want --reset refused", args, code, opened, out)
			}
		}
	})
}
