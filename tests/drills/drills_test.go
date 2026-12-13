// Ticket: VER-DEPLOY-DRILLS
package drills_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/fleet"
	"github.com/hugo-ai/hugo/internal/cloud/versiongate"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapfake "github.com/hugo-ai/hugo/pkg/ports/prodcap/fake"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func runScript(t *testing.T, root, relPath string, env []string, args ...string) (int, string, string) {
	t.Helper()
	script := filepath.Join(root, relPath)
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), env...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("exec %s: %v", relPath, err)
		}
	}
	return exitCode, stdout.String(), stderr.String()
}

// TestVERDEPLOYDRILLS_AC1_InstallDrillZeroManualStepsAndGuaranteedTeardown
// verifies AC-1:
//  1. Default invocation (`bash tests/drills/install.sh --env ci`, matching matrix facet `install`)
//     runs safely in dry-run mode without invoking make or mutating cloud.
//  2. Live execution (`DRILL_LIVE=1` / `--live`) refuses shared environments (`dev`, `staging`,
//     `prod`, `production`, `qa`, `uat`) unless `DRILL_ALLOW_CLOUD_DOWN=1` is also set.
//  3. With `DRILL_LIVE=1` on an ephemeral env (`ci`), drives `cloud-up -> ready -> verify-smoke ->
//     cloud-down` with zero manual steps AND guarantees `cloud-down` teardown executes even when
//     `verify-smoke` fails mid-drill.
func TestVERDEPLOYDRILLS_AC1_InstallDrillZeroManualStepsAndGuaranteedTeardown(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	writeMockMake := func(t *testing.T, failStep string) (string, string) {
		t.Helper()
		dir := t.TempDir()
		logFile := filepath.Join(dir, "make.log")
		bin := filepath.Join(dir, "mock-make.sh")
		body := "#!/usr/bin/env bash\n" +
			"set -euo pipefail\n" +
			"printf '%s\\n' \"$*\" >> " + logFile + "\n" +
			"if [ -n \"" + failStep + "\" ] && [[ \"$*\" == *\"" + failStep + "\"* ]]; then\n" +
			"  echo \"simulated failure on " + failStep + "\" >&2\n" +
			"  exit 17\n" +
			"fi\n"
		if err := os.WriteFile(bin, []byte(body), 0o755); err != nil {
			t.Fatalf("write mock make: %v", err)
		}
		return bin, logFile
	}

	t.Run("default_invocation_is_safe_dry_run", func(t *testing.T) {
		t.Parallel()
		mockMake, logFile := writeMockMake(t, "")
		code, stdout, stderr := runScript(
			t,
			root,
			"tests/drills/install.sh",
			[]string{"INSTALL_MAKE_BIN=" + mockMake},
			"--env", "dev", "--json",
		)
		if code != 0 {
			t.Fatalf("default install.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		var res struct {
			OK     bool `json:"ok"`
			DryRun bool `json:"dry_run"`
		}
		if err := json.Unmarshal([]byte(stdout), &res); err != nil {
			t.Fatalf("decode install.sh json: %v\nraw:\n%s", err, stdout)
		}
		if !res.OK || !res.DryRun {
			t.Fatalf("expected default invocation to be dry_run=true, got %+v", res)
		}
		if _, err := os.Stat(logFile); err == nil {
			t.Fatal("default install.sh must not invoke make")
		}
	})

	t.Run("drill_dry_run_env_overrides_live_flag", func(t *testing.T) {
		t.Parallel()
		mockMake, logFile := writeMockMake(t, "")
		code, stdout, stderr := runScript(
			t,
			root,
			"tests/drills/install.sh",
			[]string{"INSTALL_MAKE_BIN=" + mockMake, "DRILL_DRY_RUN=1"},
			"--env", "ci", "--live", "--json",
		)
		if code != 0 {
			t.Fatalf("install.sh with DRILL_DRY_RUN=1 --live exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		var res struct {
			OK     bool `json:"ok"`
			DryRun bool `json:"dry_run"`
		}
		if err := json.Unmarshal([]byte(stdout), &res); err != nil {
			t.Fatalf("decode install.sh json: %v\nraw:\n%s", err, stdout)
		}
		if !res.OK || !res.DryRun {
			t.Fatalf("expected DRILL_DRY_RUN=1 to override --live with dry_run=true, got %+v", res)
		}
		if _, err := os.Stat(logFile); err == nil {
			t.Fatal("DRILL_DRY_RUN=1 --live must not invoke make")
		}
	})

	t.Run("live_shared_env_dev_refused_without_allow_cloud_down", func(t *testing.T) {
		t.Parallel()
		mockMake, logFile := writeMockMake(t, "")
		code, _, stderr := runScript(
			t,
			root,
			"tests/drills/install.sh",
			[]string{"INSTALL_MAKE_BIN=" + mockMake, "DRILL_LIVE=1"},
			"--env", "dev", "--project", "hugo-shared-dev",
		)
		if code != 2 {
			t.Fatalf("expected exit 2 refusing live drill against ENV=dev, got %d\nstderr:\n%s", code, stderr)
		}
		if !strings.Contains(stderr, "DRILL_ALLOW_CLOUD_DOWN=1") {
			t.Fatalf("expected error to mention DRILL_ALLOW_CLOUD_DOWN=1, got:\n%s", stderr)
		}
		if _, err := os.Stat(logFile); err == nil {
			t.Fatal("refused live drill against ENV=dev must not invoke make")
		}
	})

	t.Run("happy_path_runs_all_four_turnkey_steps", func(t *testing.T) {
		t.Parallel()
		mockMake, logFile := writeMockMake(t, "")
		code, stdout, stderr := runScript(
			t,
			root,
			"tests/drills/install.sh",
			[]string{"INSTALL_MAKE_BIN=" + mockMake, "DRILL_LIVE=1"},
			"--env", "ci", "--project", "hugo-clean-slate", "--rel", "latest", "--json",
		)
		if code != 0 {
			t.Fatalf("install.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}

		var res struct {
			OK             bool     `json:"ok"`
			DryRun         bool     `json:"dry_run"`
			StepsCompleted []string `json:"steps_completed"`
		}
		if err := json.Unmarshal([]byte(stdout), &res); err != nil {
			t.Fatalf("decode install.sh json: %v\nraw:\n%s", err, stdout)
		}
		if !res.OK || res.DryRun {
			t.Fatalf("unexpected install result: %+v", res)
		}

		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read mock make log: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(rawLog)), "\n")
		if len(lines) != 4 {
			t.Fatalf("expected 4 make invocations, got %d:\n%s", len(lines), string(rawLog))
		}
		wantSteps := []string{"cloud-up", "ready", "verify-smoke", "cloud-down"}
		for i, want := range wantSteps {
			if !strings.Contains(lines[i], want) {
				t.Errorf("step %d = %q, want substring %q", i+1, lines[i], want)
			}
		}
	})

	t.Run("failed_verify_smoke_still_triggers_cloud_down_cleanup", func(t *testing.T) {
		t.Parallel()
		mockMake, logFile := writeMockMake(t, "verify-smoke")
		code, _, _ := runScript(
			t,
			root,
			"tests/drills/install.sh",
			[]string{"INSTALL_MAKE_BIN=" + mockMake, "DRILL_LIVE=1"},
			"--env", "ci", "--project", "hugo-clean-slate",
		)
		if code == 0 {
			t.Fatal("expected install.sh to exit non-zero when verify-smoke fails")
		}

		rawLog, err := os.ReadFile(logFile)
		if err != nil {
			t.Fatalf("read mock make log: %v", err)
		}
		logText := string(rawLog)
		if !strings.Contains(logText, "cloud-up") || !strings.Contains(logText, "cloud-down") {
			t.Fatalf("expected guaranteed cloud-down cleanup after failure, got log:\n%s", logText)
		}
	})
}

// TestVERDEPLOYDRILLS_AC2_SingleServiceDriftShowsDriftAndRestoresParity
// verifies AC-2:
// Given one service running on another 5-part build version, GET /api/v1/healthz?all=true
// reports allVersionMatch=false and target row status=ok + versionMatch=false (DRIFT), the
// OTel gauge `hugo.fleet.version_match` transitions 1 -> 0 -> 1, and
// `tests/drills/drift.sh` confirms both drift detection and clean parity restore,
// while rejecting down-service false passes, `--service hugo-cloud-api`, and missing `--restore-cmd`.
func TestVERDEPLOYDRILLS_AC2_SingleServiceDriftShowsDriftAndRestoresParity(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	const (
		refVersion   = "0.1.0.210.111111111"
		refShort     = "111111111"
		driftVersion = "0.1.0.209.222222222"
		driftShort   = "222222222"
	)

	var workerDrifted atomic.Bool

	writeHealth := func(w http.ResponseWriter, service, ver, short string) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Hugo-Version", ver)
		w.Header().Set("X-Hugo-Commit", short)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"service":   service,
			"status":    "ok",
			"version":   ver,
			"commit":    short,
			"goVersion": runtime.Version(),
		})
	}

	hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeHealth(w, fleet.ServiceCloudHub, refVersion, refShort)
	}))
	defer hubSrv.Close()

	workerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if workerDrifted.Load() {
			writeHealth(w, fleet.ServiceCloudWorker, driftVersion, driftShort)
			return
		}
		writeHealth(w, fleet.ServiceCloudWorker, refVersion, refShort)
	}))
	defer workerSrv.Close()

	reg, err := fleet.NewCustomRegistry([]fleet.Target{
		{Service: fleet.ServiceCloudAPI, Program: "Platform", Module: "API", Kind: fleet.KindGateway, Self: true},
		{Service: fleet.ServiceCloudHub, Program: "Platform", Module: "TUNNEL", Kind: fleet.KindWorker, Endpoint: hubSrv.URL},
		{Service: fleet.ServiceCloudWorker, Program: "Platform", Module: "WORKER", Kind: fleet.KindWorker, Endpoint: workerSrv.URL},
	})
	if err != nil {
		t.Fatalf("NewCustomRegistry: %v", err)
	}

	reader := sdkmetric.NewManualReader()
	providers, err := telemetry.Setup(
		context.Background(),
		fleet.ServiceCloudAPI,
		telemetry.WithEnvironment("local"),
		telemetry.WithEndpoint("http://127.0.0.1:1"),
		telemetry.WithDisableRetry(),
		telemetry.WithMetricReader(reader),
	)
	if err != nil {
		t.Fatalf("telemetry.Setup: %v", err)
	}
	defer func() {
		_ = providers.Shutdown(context.Background())
	}()

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	prober := fleet.NewProber(
		reg,
		fleet.WithClock(clk),
		fleet.WithCacheTTL(time.Nanosecond),
		fleet.WithBuildIdentity(fleet.BuildIdentity{
			Service:   fleet.ServiceCloudAPI,
			Version:   refVersion,
			Hash:      refShort + "0000000000000000000000000000000",
			ShortHash: refShort,
			GoVersion: runtime.Version(),
		}),
		fleet.WithVersionMatchGauge(providers.Instruments.FleetVersionMatch),
		fleet.WithMetricFlusher(providers.MeterProvider),
	)
	defer func() {
		_ = prober.Close(context.Background())
	}()

	handler := fleet.NewHandler(fleet.HandlerConfig{
		Prober:       prober,
		PublicDetail: true,
		Clock:        clk,
	})

	var mu sync.Mutex
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/healthz":
			all := r.URL.Query().Get("all") == "true"
			mu.Lock()
			clk.Advance(time.Second)
			mu.Unlock()
			handler.GetFleetHealth(w, r, gen.GetFleetHealthParams{All: &all})
		case "/_drill/drift":
			workerDrifted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		case "/_drill/restore":
			workerDrifted.Store(false)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer apiSrv.Close()

	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<html><body><span data-testid="ui-version">` + driftVersion + `</span></body></html>`))
	}))
	defer webSrv.Close()

	readServiceGauge := func(t *testing.T, svcName string) int64 {
		t.Helper()
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatalf("collect metrics: %v", err)
		}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if m.Name != telemetry.MetricFleetVersionMatch {
					continue
				}
				if g, ok := m.Data.(metricdata.Gauge[int64]); ok {
					for _, dp := range g.DataPoints {
						iter := dp.Attributes.Iter()
						for iter.Next() {
							kv := iter.Attribute()
							if string(kv.Key) == "service" && kv.Value.AsString() == svcName {
								return dp.Value
							}
						}
					}
				}
			}
		}
		t.Fatalf("hugo.fleet.version_match gauge metric not recorded for service %q", svcName)
		return -1
	}

	// Guardrail checks: reject --service hugo-cloud-api and --deploy-cmd without --restore-cmd.
	if code, _, _ := runScript(t, root, "tests/drills/drift.sh", nil, "--service", "hugo-cloud-api", "--dry-run"); code != 2 {
		t.Fatalf("expected exit 2 for --service hugo-cloud-api, got %d", code)
	}
	if code, _, _ := runScript(t, root, "tests/drills/drift.sh", nil, "--api-url", apiSrv.URL, "--deploy-cmd", "true"); code != 2 {
		t.Fatalf("expected exit 2 when --deploy-cmd is given without --restore-cmd, got %d", code)
	}

	// Guardrail check: a DOWN/unreachable service MUST NOT falsely pass as version drift!
	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version":         refVersion,
			"allUp":           false,
			"allVersionMatch": false,
			"services": []map[string]any{
				{"service": fleet.ServiceCloudWorker, "status": "down", "version": "unreachable", "versionMatch": false},
			},
		})
	}))
	defer downSrv.Close()
	if code, _, stderr := runScript(
		t, root, "tests/drills/drift.sh", nil,
		"--api-url", downSrv.URL,
		"--service", fleet.ServiceCloudWorker,
		"--poll-timeout", "1",
		"--poll-interval", "0.2",
	); code == 0 || !strings.Contains(stderr, "not healthy") {
		t.Fatalf("expected drift.sh to refuse down service outage as drift, code=%d stderr=%s", code, stderr)
	}

	// Execute tests/drills/drift.sh end-to-end against our real fleet.Handler server!
	code, stdout, stderr := runScript(
		t,
		root,
		"tests/drills/drift.sh",
		nil,
		"--api-url", apiSrv.URL,
		"--web-url", webSrv.URL,
		"--service", fleet.ServiceCloudWorker,
		"--deploy-cmd", "curl -fsS -X POST "+apiSrv.URL+"/_drill/drift",
		"--restore-cmd", "curl -fsS -X POST "+apiSrv.URL+"/_drill/restore",
		"--poll-timeout", "10",
		"--poll-interval", "0.2",
		"--json",
	)
	if code != 0 {
		t.Fatalf("drift.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	var driftOut struct {
		OK                        bool   `json:"ok"`
		AllVersionMatch           bool   `json:"all_version_match"`
		DriftedService            string `json:"drifted_service"`
		DriftedServiceStatus      string `json:"drifted_service_status"`
		DriftedVersion            string `json:"drifted_service_version"`
		RestoredParity            bool   `json:"restored_parity"`
		UIReloadTriggered         bool   `json:"ui_reload_triggered"`
		UIReloadStatus            string `json:"ui_reload_status"`
		ExpectedGaugeDuringDrift  int    `json:"expected_gauge_during_drift"`
		ExpectedGaugeAfterRestore int    `json:"expected_gauge_after_restore"`
	}
	if err := json.Unmarshal([]byte(stdout), &driftOut); err != nil {
		t.Fatalf("unmarshal drift.sh json: %v\nraw:\n%s", err, stdout)
	}
	if !driftOut.OK || driftOut.AllVersionMatch || !driftOut.RestoredParity || !driftOut.UIReloadTriggered {
		t.Fatalf("unexpected drift result: %+v", driftOut)
	}
	if driftOut.DriftedService != fleet.ServiceCloudWorker || driftOut.DriftedVersion != driftVersion || driftOut.DriftedServiceStatus != "ok" {
		t.Fatalf("expected drifted worker=%s status=ok ver=%s, got %+v", fleet.ServiceCloudWorker, driftVersion, driftOut)
	}

	// After restore, the real OTel gauge for hugo-cloud-worker must be 1.
	if got := readServiceGauge(t, fleet.ServiceCloudWorker); got != 1 {
		t.Fatalf("hugo.fleet.version_match{service=%s} after restore = %d, want 1", fleet.ServiceCloudWorker, got)
	}

	// Flip back to drifted directly and confirm the real OTel gauge for hugo-cloud-worker records 0.
	workerDrifted.Store(true)
	mu.Lock()
	clk.Advance(time.Second)
	mu.Unlock()
	resp, err := http.Get(apiSrv.URL + "/api/v1/healthz?all=true")
	if err != nil {
		t.Fatalf("GET drifted fleet healthz: %v", err)
	}
	_ = resp.Body.Close()
	if got := readServiceGauge(t, fleet.ServiceCloudWorker); got != 0 {
		t.Fatalf("hugo.fleet.version_match{service=%s} during drift = %d, want 0", fleet.ServiceCloudWorker, got)
	}
}

// TestVERDEPLOYDRILLS_AC3_InstallFacetAndRollbackDrillAutomaticRestore verifies
// AC-3 + automatic rollback drill:
//  1. Matrix facet `install` exists and invokes `tests/drills/install.sh` (which
//     exits 0 safely in dry-run mode both with and without `DRILL_DRY_RUN=1`).
//  2. `tests/drills/rollback.sh --hermetic --json` executes the REAL
//     `scripts/deploy/deploy.sh` against a failing readiness probe and verifies
//     automatic `helm rollback` to the previous healthy 5-part version while
//     reporting both the failed and restored 5-part versions.
func TestVERDEPLOYDRILLS_AC3_InstallFacetAndRollbackDrillAutomaticRestore(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	// Verify matrix.yaml wires the `install` facet to tests/drills/install.sh.
	matrixBytes, err := os.ReadFile(filepath.Join(root, "tests", "plan", "runner", "matrix.yaml"))
	if err != nil {
		t.Fatalf("read matrix.yaml: %v", err)
	}
	if !strings.Contains(string(matrixBytes), "bash tests/drills/install.sh") {
		t.Fatalf("tests/plan/runner/matrix.yaml must wire facet `install` to `bash tests/drills/install.sh`")
	}

	// Run tests/drills/install.sh exactly as matrix.yaml invokes it (no --dry-run needed for safety).
	code, stdout, stderr := runScript(
		t, root, "tests/drills/install.sh",
		nil,
		"--env", "ci",
	)
	if code != 0 {
		t.Fatalf("install.sh --env ci exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	// Run hermetic automatic rollback drill using real scripts/deploy/deploy.sh.
	rbCode, rbOut, rbErr := runScript(
		t, root, "tests/drills/rollback.sh",
		nil,
		"--env", "ci", "--hermetic", "--json",
	)
	if rbCode != 0 {
		t.Fatalf("rollback.sh --hermetic exited %d\nstdout:\n%s\nstderr:\n%s", rbCode, rbOut, rbErr)
	}

	var rbRes struct {
		OK               bool   `json:"ok"`
		FailedVersion    string `json:"failed_version"`
		RestoredVersion  string `json:"restored_version"`
		RestoredRevision int    `json:"restored_revision"`
	}
	if err := json.Unmarshal([]byte(rbOut), &rbRes); err != nil {
		t.Fatalf("unmarshal rollback.sh json: %v\nraw:\n%s", err, rbOut)
	}
	if !rbRes.OK || rbRes.RestoredRevision != 1 || rbRes.FailedVersion == "" || rbRes.RestoredVersion == "" || rbRes.FailedVersion == rbRes.RestoredVersion {
		t.Fatalf("unexpected rollback drill result: %+v", rbRes)
	}
}

// TestVERDEPLOYDRILLS_AC4_DryRunAndOperationalDrillsBackupMigrationSecretUpgrade
// verifies AC-4 and exercises all 4 operational drills (backup-restore,
// migration-rollback, secret-rotation, upgrade) + drill_redact hardening via
// BOTH their shell scripts AND real in-process Go subsystems under `-race`.
func TestVERDEPLOYDRILLS_AC4_DryRunAndOperationalDrillsBackupMigrationSecretUpgrade(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	// 1. Clean-checkout --dry-run checks required by AC-4.
	dryRunScripts := []string{
		"tests/drills/install.sh",
		"tests/drills/drift.sh",
		"tests/drills/rollback.sh",
		"scripts/drills/backup_restore.sh",
		"scripts/drills/migration_rollback.sh",
		"scripts/drills/secret_rotation.sh",
		"scripts/drills/upgrade.sh",
		"scripts/drills/force_update.sh",
	}
	for _, rel := range dryRunScripts {
		rel := rel
		t.Run("dry_run_"+filepath.Base(rel), func(t *testing.T) {
			t.Parallel()
			code, stdout, stderr := runScript(t, root, rel, nil, "--dry-run", "--json")
			if code != 0 {
				t.Fatalf("%s --dry-run exited %d\nstdout:\n%s\nstderr:\n%s", rel, code, stdout, stderr)
			}
			var payload map[string]any
			if err := json.Unmarshal([]byte(stdout), &payload); err != nil {
				t.Fatalf("%s --dry-run --json invalid JSON: %v\nraw:\n%s", rel, err, stdout)
			}
			if ok, _ := payload["ok"].(bool); !ok {
				t.Fatalf("%s --dry-run reported ok=%v", rel, payload["ok"])
			}
		})
	}

	// 1b. Verify common.sh drill_redact scrubs all sensitive formats via stdin.
	t.Run("common_drill_redact_hardening", func(t *testing.T) {
		t.Parallel()
		sample := strings.Join([]string{
			"Authorization: Bearer topsecretbearer12345",
			"Basic dXNlcjpzZWNyZXQ=",
			"redis://:redispass123@cache.internal:6379/0",
			`--dsn postgres://admin:pgpass123@db.internal:5432/hugo`,
			`--token clitoken999`,
			`{"password": "space pass 42", "api_key": "k-secret-99"}`,
			"sk-live1234567890abcdef",
			"hugo_pat_secret987654321",
			"whsec_webhooksecret12345",
			"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ1c2VyIn0.signaturepart123",
			"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQE\n-----END PRIVATE KEY-----",
		}, "\n")
		cmd := exec.Command("bash", "-c", `source "$1/scripts/drills/common.sh" && drill_redact`, "_", root)
		cmd.Stdin = strings.NewReader(sample)
		outBytes, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("drill_redact failed: %v\n%s", err, string(outBytes))
		}
		out := string(outBytes)
		leaks := []string{
			"topsecretbearer12345",
			"dXNlcjpzZWNyZXQ=",
			"redispass123",
			"pgpass123",
			"clitoken999",
			"space pass 42",
			"k-secret-99",
			"sk-live1234567890abcdef",
			"hugo_pat_secret987654321",
			"whsec_webhooksecret12345",
			"signaturepart123",
			"MIIEvQIBADANBgkqhkiG9w0BAQE",
		}
		for _, secret := range leaks {
			if strings.Contains(out, secret) {
				t.Errorf("drill_redact leaked secret %q in output:\n%s", secret, out)
			}
		}
	})

	// 2. Live hermetic shell drills (backup_restore, migration_rollback, secret_rotation).
	t.Run("shell_backup_restore_sqlite", func(t *testing.T) {
		t.Parallel()
		code, stdout, stderr := runScript(t, root, "scripts/drills/backup_restore.sh", nil, "--mode", "sqlite", "--json")
		if code != 0 {
			t.Fatalf("backup_restore.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		var res struct {
			OK                bool     `json:"ok"`
			RestoredBots      []string `json:"restored_bots"`
			AuditRowsVerified int      `json:"audit_rows_verified"`
			AuditTipHash      string   `json:"audit_tip_hash"`
			BackupSHA256      string   `json:"backup_sha256"`
		}
		if err := json.Unmarshal([]byte(stdout), &res); err != nil {
			t.Fatalf("decode backup_restore json: %v\nraw:\n%s", err, stdout)
		}
		if !res.OK || len(res.RestoredBots) < 1 || res.AuditRowsVerified < 1 || res.AuditTipHash == "" || res.BackupSHA256 == "" {
			t.Fatalf("unexpected backup_restore result: %+v", res)
		}
	})

	t.Run("shell_backup_restore_postgres_dsn_and_ambient_pg_isolation", func(t *testing.T) {
		t.Parallel()
		makeMockPGTools := func(t *testing.T) (string, string) {
			t.Helper()
			dir := t.TempDir()
			binDir := filepath.Join(dir, "bin")
			if err := os.MkdirAll(binDir, 0o755); err != nil {
				t.Fatalf("mkdir bin: %v", err)
			}
			captureFile := filepath.Join(dir, "pg-capture.log")
			genesis := strings.Repeat("0", 64)
			hash1 := strings.Repeat("a", 64)
			hash2 := strings.Repeat("b", 64)

			psqlScript := "#!/usr/bin/env bash\n" +
				"set -euo pipefail\n" +
				"pass_mode=\"\"; pass_content=\"\"\n" +
				"if [ -n \"${PGPASSFILE:-}\" ] && [ -f \"${PGPASSFILE}\" ]; then\n" +
				"  pass_mode=\"$(stat -c '%a' \"${PGPASSFILE}\" 2>/dev/null || stat -f '%Lp' \"${PGPASSFILE}\")\"\n" +
				"  pass_content=\"$(cat \"${PGPASSFILE}\")\"\n" +
				"fi\n" +
				"printf 'CMD=psql ARGS=%s PGHOST=%s PGPORT=%s PGUSER=%s PGDATABASE=%s PGPASSWORD=%s PGSSLMODE=%s PGSSLROOTCERT=%s PGSSLCERT=%s PGSSLKEY=%s PGOPTIONS=%s PGPASS_MODE=%s PGPASS_CONTENT=%s\\n' " +
				"\"$*\" \"${PGHOST:-}\" \"${PGPORT:-}\" \"${PGUSER:-}\" \"${PGDATABASE:-}\" \"${PGPASSWORD:-}\" \"${PGSSLMODE:-}\" \"${PGSSLROOTCERT:-}\" \"${PGSSLCERT:-}\" \"${PGSSLKEY:-}\" \"${PGOPTIONS:-}\" \"$pass_mode\" \"$pass_content\" >> " + captureFile + "\n" +
				"case \"$*\" in\n" +
				"  *goose_db_version*) echo 7 ;;\n" +
				"  *COUNT\\(*audit_events*) echo 2 ;;\n" +
				"  *SELECT\\ account_id*) printf 'acct1\\t01J0001\\t" + genesis + "\\t" + hash1 + "\\nacct1\\t01J0002\\t" + hash1 + "\\t" + hash2 + "\\n' ;;\n" +
				"  *) : ;;\n" +
				"esac\n"

			pgDumpScript := "#!/usr/bin/env bash\n" +
				"set -euo pipefail\n" +
				"printf 'CMD=pg_dump ARGS=%s PGHOST=%s PGPORT=%s PGUSER=%s PGDATABASE=%s PGPASSWORD=%s PGSSLMODE=%s PGSSLROOTCERT=%s PGSSLCERT=%s PGSSLKEY=%s PGOPTIONS=%s\\n' " +
				"\"$*\" \"${PGHOST:-}\" \"${PGPORT:-}\" \"${PGUSER:-}\" \"${PGDATABASE:-}\" \"${PGPASSWORD:-}\" \"${PGSSLMODE:-}\" \"${PGSSLROOTCERT:-}\" \"${PGSSLCERT:-}\" \"${PGSSLKEY:-}\" \"${PGOPTIONS:-}\" >> " + captureFile + "\n" +
				"out=\"\"\n" +
				"for a in \"$@\"; do\n" +
				"  case \"$a\" in --file=*) out=\"${a#--file=}\" ;; esac\n" +
				"done\n" +
				"printf 'PGDMP-MOCK' > \"$out\"\n"

			pgRestoreScript := "#!/usr/bin/env bash\n" +
				"set -euo pipefail\n" +
				"printf 'CMD=pg_restore ARGS=%s PGHOST=%s PGDATABASE=%s PGPASSWORD=%s PGSSLMODE=%s\\n' " +
				"\"$*\" \"${PGHOST:-}\" \"${PGDATABASE:-}\" \"${PGPASSWORD:-}\" \"${PGSSLMODE:-}\" >> " + captureFile + "\n"

			for name, body := range map[string]string{
				"psql":       psqlScript,
				"pg_dump":    pgDumpScript,
				"pg_restore": pgRestoreScript,
			} {
				if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0o755); err != nil {
					t.Fatalf("write mock %s: %v", name, err)
				}
			}
			return binDir, captureFile
		}

		ambientHostile := []string{
			"PGHOST=ambient.invalid",
			"PGPORT=9999",
			"PGUSER=ambient_user",
			"PGPASSWORD=ambient_secret",
			"PGDATABASE=ambient_db",
			"PGSSLMODE=disable",
			"PGSSLROOTCERT=/ambient/ca.pem",
			"PGSSLCERT=/ambient/client.pem",
			"PGSSLKEY=/ambient/client.key",
			"PGOPTIONS=-c ambient_opt=1",
		}

		// Case 1: URI with query parameters (including host, port, ssl*, options) and percent-encoded secret.
		binURI, capURI := makeMockPGTools(t)
		uriEnv := append([]string{
			"PATH=" + binURI + string(os.PathListSeparator) + os.Getenv("PATH"),
			"DATABASE_URL=postgresql://uriuser:u%3Apass@/uridb?host=/cloudsql/proj:us-central1:inst&port=5433&sslmode=verify-full&sslrootcert=/etc/ca.pem&sslcert=/etc/client.pem&sslkey=/etc/client.key&options=-c%20search_path%3Dpublic",
		}, ambientHostile...)
		code, stdout, stderr := runScript(t, root, "scripts/drills/backup_restore.sh", uriEnv, "--mode", "postgres", "--json")
		if code != 0 {
			t.Fatalf("postgres URI drill exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		capTextBytes, err := os.ReadFile(capURI)
		if err != nil {
			t.Fatalf("read URI capture: %v", err)
		}
		capText := string(capTextBytes)
		for _, bad := range []string{"ambient.invalid", "ambient_user", "ambient_secret", "ambient_db", "/ambient/ca.pem", "ambient_opt", "u:pass"} {
			if strings.Contains(capText, bad) {
				t.Errorf("URI postgres drill leaked ambient/un-escaped token %q in capture:\n%s", bad, capText)
			}
		}
		for _, want := range []string{
			"PGHOST=/cloudsql/proj:us-central1:inst",
			"PGPORT=5433",
			"PGUSER=uriuser",
			"PGDATABASE=uridb",
			"PGPASSWORD= ",
			"PGSSLMODE=verify-full",
			"PGSSLROOTCERT=/etc/ca.pem",
			"PGSSLCERT=/etc/client.pem",
			"PGSSLKEY=/etc/client.key",
			"PGOPTIONS=-c search_path=public",
			"PGPASS_MODE=600",
			"PGPASS_CONTENT=*:*:*:*:u\\:pass",
		} {
			if !strings.Contains(capText, want) {
				t.Errorf("URI postgres drill missing %q in capture:\n%s", want, capText)
			}
		}

		// Case 2: Spaced keyword/value DSN with single-quoted password; ambient PG* must all be cleared.
		binKV, capKV := makeMockPGTools(t)
		kvEnv := append([]string{
			"PATH=" + binKV + string(os.PathListSeparator) + os.Getenv("PATH"),
			"DATABASE_URL=host = 10.20.30.40 port = 5434 user = kvuser password = 'kv pass' dbname = kvdb sslmode = require sslrootcert = /etc/kv-ca.pem",
		}, ambientHostile...)
		code, stdout, stderr = runScript(t, root, "scripts/drills/backup_restore.sh", kvEnv, "--mode", "postgres", "--json")
		if code != 0 {
			t.Fatalf("postgres KV drill exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		kvTextBytes, err := os.ReadFile(capKV)
		if err != nil {
			t.Fatalf("read KV capture: %v", err)
		}
		kvText := string(kvTextBytes)
		for _, bad := range []string{"ambient.invalid", "ambient_user", "ambient_secret", "ambient_db", "/ambient/ca.pem", "/ambient/client.pem", "/ambient/client.key", "ambient_opt"} {
			if strings.Contains(kvText, bad) {
				t.Errorf("KV postgres drill leaked ambient token %q in capture:\n%s", bad, kvText)
			}
		}
		for _, want := range []string{
			"PGHOST=10.20.30.40",
			"PGPORT=5434",
			"PGUSER=kvuser",
			"PGDATABASE=kvdb",
			"PGPASSWORD= ",
			"PGSSLMODE=require",
			"PGSSLROOTCERT=/etc/kv-ca.pem",
			"PGSSLCERT= ",
			"PGSSLKEY= ",
			"PGOPTIONS= ",
			"PGPASS_MODE=600",
			"PGPASS_CONTENT=*:*:*:*:kv pass",
		} {
			if !strings.Contains(kvText, want) {
				t.Errorf("KV postgres drill missing %q in capture:\n%s", want, kvText)
			}
		}

		// Case 3: RFC 3986 URI query decoding preserves literal '+' AND decodes '%2B' to '+' (never spaces).
		binPlus, capPlus := makeMockPGTools(t)
		plusEnv := append([]string{
			"PATH=" + binPlus + string(os.PathListSeparator) + os.Getenv("PATH"),
			"DATABASE_URL=postgresql://plususer@/plusdb?host=db+1.internal&password=p%2Bw+42&sslmode=verify-full&sslrootcert=/etc/ca+prod%2B1.pem&options=-c%20timezone%3DUTC+0%2B1&sslcert=",
		}, ambientHostile...)
		code, stdout, stderr = runScript(t, root, "scripts/drills/backup_restore.sh", plusEnv, "--mode", "postgres", "--json")
		if code != 0 {
			t.Fatalf("postgres '+' URI drill exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		plusTextBytes, err := os.ReadFile(capPlus)
		if err != nil {
			t.Fatalf("read plus capture: %v", err)
		}
		plusText := string(plusTextBytes)
		for _, want := range []string{
			"PGHOST=db+1.internal",
			"PGUSER=plususer",
			"PGDATABASE=plusdb",
			"PGSSLMODE=verify-full",
			"PGSSLROOTCERT=/etc/ca+prod+1.pem",
			"PGSSLCERT= ",
			"PGOPTIONS=-c timezone=UTC+0+1",
			"PGPASS_MODE=600",
			"PGPASS_CONTENT=*:*:*:*:p+w+42",
		} {
			if !strings.Contains(plusText, want) {
				t.Errorf("RFC3986 '+' URI postgres drill missing %q in capture:\n%s", want, plusText)
			}
		}
	})

	t.Run("shell_migration_rollback_sqlite", func(t *testing.T) {
		t.Parallel()
		code, stdout, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "sqlite", "--json")
		if code != 0 {
			t.Fatalf("migration_rollback.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		var res struct {
			OK                       bool `json:"ok"`
			ExpandOnlyViolations     int  `json:"expand_only_violations"`
			FailedTxRolledBack       bool `json:"failed_tx_rolled_back"`
			NMinus1Compatible        bool `json:"n_minus_1_compatible"`
			SchemaNewerGuardVerified bool `json:"schema_newer_guard_verified"`
		}
		if err := json.Unmarshal([]byte(stdout), &res); err != nil {
			t.Fatalf("decode migration_rollback json: %v\nraw:\n%s", err, stdout)
		}
		if !res.OK || res.ExpandOnlyViolations != 0 || !res.FailedTxRolledBack || !res.NMinus1Compatible || !res.SchemaNewerGuardVerified {
			t.Fatalf("unexpected migration_rollback result: %+v", res)
		}
	})

	t.Run("shell_migration_rollback_rejects_bare_truncate_and_preserves_quoted_dashes", func(t *testing.T) {
		t.Parallel()
		tmpMig := t.TempDir()
		if err := os.MkdirAll(filepath.Join(tmpMig, "bot"), 0o755); err != nil {
			t.Fatalf("mkdir bot: %v", err)
		}
		// Valid bot migration containing '--' inside a single-quoted string literal (must NOT be corrupted).
		validBotSQL := "-- +goose Up\nCREATE TABLE bots (id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT 'foo--bar');\nINSERT INTO bots(id, name) VALUES ('1', 'atlas--01');\n-- +goose Down\nDROP TABLE bots;\n"
		if err := os.WriteFile(filepath.Join(tmpMig, "bot", "0001_init.sql"), []byte(validBotSQL), 0o644); err != nil {
			t.Fatalf("write bot sql: %v", err)
		}
		// Safe cloud migration containing PostgreSQL E'...' literal with escaped \' and '-- DROP TABLE',
		// plus identifiers containing '$' and consecutive '$$' without falsely opening a dollar-quoted tag -> must pass!
		safeCloudSQL := "-- +goose Up\n" +
			"CREATE TABLE ok_tbl (id TEXT PRIMARY KEY, note TEXT DEFAULT E'it\\'s -- DROP TABLE safe');\n" +
			"CREATE TABLE foo$bar$baz (id TEXT PRIMARY KEY);\n" +
			"CREATE TABLE foo$$bar (id TEXT PRIMARY KEY);\n" +
			"CREATE TABLE foo$$bar$baz (id TEXT PRIMARY KEY);\n" +
			"SELECT 'DROP TABLE safe_literal' AS not_ddl;\n" +
			"CREATE TABLE qux$$bar$quux (id TEXT PRIMARY KEY);\n" +
			"SELECT '$unclosed$' AS tag_literal;\n"
		if err := os.WriteFile(filepath.Join(tmpMig, "0001_init.sql"), []byte(safeCloudSQL), 0o644); err != nil {
			t.Fatalf("write safe cloud sql: %v", err)
		}
		if code, stdout, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "sqlite", "--migrations-dir", tmpMig, "--json"); code != 0 {
			t.Fatalf("expected quoted '--', E'...', and '$' identifier migration to pass, code=%d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}

		badDoFile := filepath.Join(tmpMig, "0002_bad.sql")

		// Unmatched single quote inside dollar-quoted literal MUST NOT swallow outer DROP TABLE!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nINSERT INTO ok_tbl(id) VALUES ($$it's ok$$); DROP TABLE users;\n"), 0o644); err != nil {
			t.Fatalf("write unmatched-quote $$ sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected VALUES ($$it's ok$$); DROP TABLE users; to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Unclosed block comment inside dollar-quoted literal MUST NOT swallow outer DROP TABLE!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nINSERT INTO ok_tbl(id) VALUES ($$/* unclosed$$); DROP TABLE users;\n"), 0o644); err != nil {
			t.Fatalf("write unclosed-comment $$ sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected VALUES ($$/* unclosed$$); DROP TABLE users; to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Dynamic EXECUTE 'DROP TABLE x' inside PL/pgSQL dollar-quoted function body -> MUST fail closed!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nCREATE FUNCTION drop_it() RETURNS void LANGUAGE plpgsql AS $$ BEGIN EXECUTE 'DROP TABLE x'; END; $$;\n"), 0o644); err != nil {
			t.Fatalf("write EXECUTE DROP TABLE $$ sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected AS $$ BEGIN EXECUTE 'DROP TABLE x'; END; $$ to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Identifiers containing matching '$bar$' or consecutive '$$' substrings MUST NOT swallow DROP TABLE!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nCREATE TABLE foo$bar$baz (id INT); DROP TABLE foo$bar$baz;\n"), 0o644); err != nil {
			t.Fatalf("write dollar-ident sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected DROP TABLE between foo$bar$baz identifiers to fail closed, code=%d stderr=%s", code, stderr)
		}
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nCREATE TABLE foo$$bar (id INT); DROP TABLE foo$$bar;\n"), 0o644); err != nil {
			t.Fatalf("write double-dollar-ident sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected DROP TABLE between foo$$bar identifiers to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Lone unclosed $tag$ token (no closing delimiter) MUST NOT swallow following DROP TABLE!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nSELECT $unclosed$ + 1; DROP TABLE users;\n"), 0o644); err != nil {
			t.Fatalf("write lone $tag$ sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected DROP TABLE after unclosed $tag$ to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Destructive DDL inside PostgreSQL dollar-quoted DO $$ ... $$ block -> MUST fail closed!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nDO $$ BEGIN DROP TABLE ok_tbl; END $$;\n"), 0o644); err != nil {
			t.Fatalf("write DO $$ sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected DROP TABLE inside DO $$ ... $$ to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Destructive DDL inside tagged dollar-quoted $fn$ ... $fn$ block -> MUST fail closed!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nDO $fn$ BEGIN TRUNCATE ok_tbl; END $fn$;\n"), 0o644); err != nil {
			t.Fatalf("write $fn$ sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "TRUNCATE") {
			t.Fatalf("expected TRUNCATE inside $fn$ ... $fn$ to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Escaped trailing backslash inside E'...' followed by DROP TABLE -> MUST fail closed!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nSELECT E'safe\\\\'; DROP TABLE ok_tbl;\n"), 0o644); err != nil {
			t.Fatalf("write E-escape sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "DROP TABLE") {
			t.Fatalf("expected DROP TABLE after E'safe\\\\' to fail closed, code=%d stderr=%s", code, stderr)
		}

		// Bare PostgreSQL TRUNCATE in Up block -> drill MUST fail closed!
		if err := os.WriteFile(badDoFile, []byte("-- +goose Up\nTRUNCATE ok_tbl;\n"), 0o644); err != nil {
			t.Fatalf("write bad cloud sql: %v", err)
		}
		if code, _, stderr := runScript(t, root, "scripts/drills/migration_rollback.sh", nil, "--mode", "static", "--migrations-dir", tmpMig); code == 0 || !strings.Contains(stderr, "TRUNCATE") {
			t.Fatalf("expected bare TRUNCATE in Up migration to fail closed, code=%d stderr=%s", code, stderr)
		}
	})

	t.Run("shell_secret_rotation_local_and_cloud_fail_closed", func(t *testing.T) {
		t.Parallel()
		code, stdout, stderr := runScript(t, root, "scripts/drills/secret_rotation.sh", nil, "--mode", "local", "--json")
		if code != 0 {
			t.Fatalf("secret_rotation.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		var res struct {
			OK                       bool `json:"ok"`
			OverlapDecryptVerified   bool `json:"overlap_decrypt_verified"`
			DEKRewrapVerified        bool `json:"dek_rewrap_verified"`
			RetiredKeyFailClosed     bool `json:"retired_key_fail_closed"`
			CrossTenantAADFailClosed bool `json:"cross_tenant_aad_fail_closed"`
			PlaintextLeakDetected    bool `json:"plaintext_leak_detected"`
		}
		if err := json.Unmarshal([]byte(stdout), &res); err != nil {
			t.Fatalf("decode secret_rotation json: %v\nraw:\n%s", err, stdout)
		}
		if !res.OK || !res.OverlapDecryptVerified || !res.DEKRewrapVerified || !res.RetiredKeyFailClosed || !res.CrossTenantAADFailClosed || res.PlaintextLeakDetected {
			t.Fatalf("unexpected secret_rotation result: %+v", res)
		}

		// Live --mode cloud without --dry-run MUST fail closed (exit 2).
		if cCode, _, _ := runScript(t, root, "scripts/drills/secret_rotation.sh", nil, "--mode", "cloud"); cCode != 2 {
			t.Fatalf("expected exit 2 for unimplemented live --mode cloud secret rotation, got %d", cCode)
		}
		// --mode cloud --dry-run validates manifest and passes cleanly.
		if dCode, _, dErr := runScript(t, root, "scripts/drills/secret_rotation.sh", nil, "--mode", "cloud", "--dry-run", "--json"); dCode != 0 {
			t.Fatalf("expected --mode cloud --dry-run to exit 0, got %d\nstderr:\n%s", dCode, dErr)
		}
	})

	// 3. In-process Go -race verification of REAL internal/store/migrate forward-only + ErrSchemaNewer guard.
	t.Run("go_migrate_forward_and_err_schema_newer", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()
		dbPath := filepath.Join(t.TempDir(), "bot-drill.sqlite")

		runner, err := migrate.OpenBot(ctx, dbPath)
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		res, err := runner.Up(ctx)
		if err != nil {
			_ = runner.Close()
			t.Fatalf("runner.Up: %v", err)
		}
		if res.CurrentVersion <= 0 {
			_ = runner.Close()
			t.Fatalf("expected positive applied schema version, got %+v", res)
		}
		if err := runner.Close(); err != nil {
			t.Fatalf("close runner: %v", err)
		}

		olderFS := fstest.MapFS{
			"0001_bot_core.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nSELECT 1;\n"),
			},
		}
		olderRunner, err := migrate.OpenBot(ctx, dbPath, migrate.WithFS(olderFS))
		if err != nil {
			t.Fatalf("OpenBot older binary: %v", err)
		}
		defer func() { _ = olderRunner.Close() }()

		_, err = olderRunner.Up(ctx)
		if res.CurrentVersion > 1 {
			if !errors.Is(err, migrate.ErrSchemaNewer) {
				t.Fatalf("expected migrate.ErrSchemaNewer for older binary against schema v%d, got %v", res.CurrentVersion, err)
			}
		} else {
			futureFS := fstest.MapFS{
				"0001_init.sql":   &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE t1 (id INTEGER PRIMARY KEY);\n")},
				"0002_expand.sql": &fstest.MapFile{Data: []byte("-- +goose Up\nCREATE TABLE t2 (id INTEGER PRIMARY KEY);\n")},
			}
			db2 := filepath.Join(t.TempDir(), "future.sqlite")
			rNew, err := migrate.OpenBot(ctx, db2, migrate.WithFS(futureFS))
			if err != nil {
				t.Fatalf("OpenBot future: %v", err)
			}
			if _, err := rNew.Up(ctx); err != nil {
				_ = rNew.Close()
				t.Fatalf("rNew.Up: %v", err)
			}
			_ = rNew.Close()

			rOld, err := migrate.OpenBot(ctx, db2, migrate.WithFS(olderFS))
			if err != nil {
				t.Fatalf("OpenBot old: %v", err)
			}
			defer func() { _ = rOld.Close() }()
			if _, err := rOld.Up(ctx); !errors.Is(err, migrate.ErrSchemaNewer) {
				t.Fatalf("expected ErrSchemaNewer when schema is ahead of binary, got %v", err)
			}
		}
	})

	// 4. In-process Go -race verification of REAL internal/vault zero-downtime key rotation,
	//    cross-tenant AAD enforcement, retirement fail-closed, and zero plaintext leakage.
	t.Run("go_vault_zero_downtime_rotation_and_aad", func(t *testing.T) {
		t.Parallel()
		ctx := context.Background()

		kek1 := make([]byte, 32)
		kek2 := make([]byte, 32)
		if _, err := rand.Read(kek1); err != nil {
			t.Fatalf("rand kek1: %v", err)
		}
		if _, err := rand.Read(kek2); err != nil {
			t.Fatalf("rand kek2: %v", err)
		}

		ring, err := vault.NewLocalKeyRing("v1", map[string][]byte{"v1": kek1})
		if err != nil {
			t.Fatalf("NewLocalKeyRing: %v", err)
		}
		cipher, err := vault.NewEnvelopeCipher(ring)
		if err != nil {
			t.Fatalf("NewEnvelopeCipher: %v", err)
		}

		const secretValue = "sk-drill-do-not-leak-9f8e7d6c"
		sealedV1, err := cipher.Seal(ctx, "acct_acme", "cred_api", map[string]string{"api_key": secretValue})
		if err != nil {
			t.Fatalf("Seal v1: %v", err)
		}
		if sealedV1.KeyVersion != "v1" {
			t.Fatalf("sealedV1.KeyVersion = %q, want v1", sealedV1.KeyVersion)
		}
		if bytes.Contains(sealedV1.Ciphertext, []byte(secretValue)) || bytes.Contains(sealedV1.DEKWrapped, []byte(secretValue)) {
			t.Fatal("plaintext secret leaked into sealed ciphertext or wrapped DEK")
		}

		if err := ring.AddKey("v2", kek2, true); err != nil {
			t.Fatalf("AddKey v2: %v", err)
		}

		var wg sync.WaitGroup
		errCh := make(chan error, 8)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, openErr := cipher.Open(ctx, "acct_acme", "cred_api", sealedV1.KeyVersion, sealedV1.Ciphertext, sealedV1.DEKWrapped)
				if openErr != nil {
					errCh <- openErr
					return
				}
				if got["api_key"] != secretValue {
					errCh <- errors.New("decrypted value mismatch during overlap")
				}
			}()
		}
		wg.Wait()
		close(errCh)
		for openErr := range errCh {
			t.Fatalf("concurrent overlap read failed: %v", openErr)
		}

		wrappedV2, newVer, err := cipher.RewrapDEK(ctx, "acct_acme", "cred_api", sealedV1.KeyVersion, sealedV1.DEKWrapped)
		if err != nil {
			t.Fatalf("RewrapDEK: %v", err)
		}
		if newVer != "v2" {
			t.Fatalf("newVer = %q, want v2", newVer)
		}

		if _, err := cipher.Open(ctx, "acct_other", "cred_api", newVer, sealedV1.Ciphertext, wrappedV2); err == nil {
			t.Fatal("expected cross-tenant AAD unwrap failure, got nil")
		}

		if err := ring.RetireKey("v1"); err != nil {
			t.Fatalf("RetireKey v1: %v", err)
		}
		gotAfterRetire, err := cipher.Open(ctx, "acct_acme", "cred_api", newVer, sealedV1.Ciphertext, wrappedV2)
		if err != nil || gotAfterRetire["api_key"] != secretValue {
			t.Fatalf("Open under v2 after v1 retirement failed: val=%v err=%v", gotAfterRetire, err)
		}
		if _, err := cipher.Open(ctx, "acct_acme", "cred_api", "v1", sealedV1.Ciphertext, sealedV1.DEKWrapped); err == nil {
			t.Fatal("expected retired key v1 unwrap to fail closed, got nil")
		}
	})

	// 5. Verify upgrade.sh live parity check + explicit --rel requirement.
	t.Run("shell_upgrade_live_parity_check", func(t *testing.T) {
		t.Parallel()
		const (
			fullVersion = "0.1.0.210.4ec9fcc71"
			shortHash   = "4ec9fcc71"
			commitHash  = "4ec9fcc7103ba92c200e8b838233dc5bcba70c15"
		)
		mirrorDir := t.TempDir()
		relDir := filepath.Join(mirrorDir, "releases", fullVersion)
		if err := os.MkdirAll(relDir, 0o755); err != nil {
			t.Fatalf("mkdir mirror: %v", err)
		}
		digest := "sha256:" + strings.Repeat("a", 64)
		relDoc := map[string]any{
			"version":   fullVersion,
			"build":     210,
			"commit":    commitHash,
			"buildDate": "2026-12-12T00:00:00Z",
			"images": map[string]string{
				"hugo-cloud":      "us-central1-docker.pkg.dev/p/hugo/hugo-cloud@" + digest,
				"hugod":           "us-central1-docker.pkg.dev/p/hugo/hugod@" + digest,
				"hugo-boxd":       "us-central1-docker.pkg.dev/p/hugo/hugo-boxd@" + digest,
				"hugo-fakes":      "us-central1-docker.pkg.dev/p/hugo/hugo-fakes@" + digest,
				"hugo-healthshim": "us-central1-docker.pkg.dev/p/hugo/hugo-healthshim@" + digest,
				"web":             "us-central1-docker.pkg.dev/p/hugo/web@" + digest,
			},
		}
		rawRel, _ := json.Marshal(relDoc)
		if err := os.WriteFile(filepath.Join(relDir, "release.json"), rawRel, 0o644); err != nil {
			t.Fatalf("write release.json: %v", err)
		}
		ptrDoc, _ := json.Marshal(map[string]any{"version": fullVersion, "release": "releases/" + fullVersion + "/release.json"})
		if err := os.WriteFile(filepath.Join(mirrorDir, "releases", "latest"), ptrDoc, 0o644); err != nil {
			t.Fatalf("write latest: %v", err)
		}

		apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Hugo-Version", fullVersion)
			w.Header().Set("X-Hugo-Commit", shortHash)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"version":         fullVersion,
				"allUp":           true,
				"allVersionMatch": true,
				"services": []map[string]any{
					{"service": "hugo-cloud-api", "status": "ok", "version": fullVersion, "versionMatch": true},
				},
			})
		}))
		defer apiSrv.Close()

		webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Hugo-Version", fullVersion)
			w.Header().Set("X-Hugo-Commit", shortHash)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("<!doctype html><html><body>ok</body></html>"))
		}))
		defer webSrv.Close()

		// Live mode WITHOUT explicit --rel MUST fail closed (exit 2).
		if noRelCode, _, _ := runScript(t, root, "scripts/drills/upgrade.sh", nil, "--env", "ci", "--api-url", apiSrv.URL); noRelCode != 2 {
			t.Fatalf("expected exit 2 when live upgrade.sh omits --rel, got %d", noRelCode)
		}

		// Live mode with explicit 5-part --rel (no --local-dir) resolves directly and passes.
		if directCode, directOut, directErr := runScript(
			t, root, "scripts/drills/upgrade.sh", nil,
			"--env", "ci", "--rel", fullVersion,
			"--api-url", apiSrv.URL, "--web-url", webSrv.URL, "--json",
		); directCode != 0 {
			t.Fatalf("upgrade.sh with 5-part --rel exited %d\nstdout:\n%s\nstderr:\n%s", directCode, directOut, directErr)
		}

		code, stdout, stderr := runScript(
			t, root, "scripts/drills/upgrade.sh", nil,
			"--env", "ci", "--rel", "latest",
			"--local-dir", mirrorDir,
			"--api-url", apiSrv.URL,
			"--web-url", webSrv.URL,
			"--json",
		)
		if code != 0 {
			t.Fatalf("upgrade.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
		}
		var upRes struct {
			OK                  bool   `json:"ok"`
			TargetVersion       string `json:"target_version"`
			TargetVersionSource string `json:"target_version_source"`
		}
		if err := json.Unmarshal([]byte(stdout), &upRes); err != nil {
			t.Fatalf("decode upgrade.sh json: %v\nraw:\n%s", err, stdout)
		}
		if !upRes.OK || upRes.TargetVersion != fullVersion || upRes.TargetVersionSource != "local-dir" {
			t.Fatalf("unexpected upgrade result: %+v", upRes)
		}

		// Dry-run MUST stay strictly offline even when RELEASE_BUCKET / GCP_RELEASES_BUCKET / --bucket are set.
		failGcloud := filepath.Join(t.TempDir(), "fail-gcloud.sh")
		if err := os.WriteFile(failGcloud, []byte("#!/usr/bin/env bash\necho 'gcloud must not be invoked during --dry-run' >&2\nexit 99\n"), 0o755); err != nil {
			t.Fatalf("write fail-gcloud: %v", err)
		}
		dryCode, dryOut, dryErr := runScript(
			t, root, "scripts/drills/upgrade.sh",
			[]string{
				"RELEASE_BUCKET=gs://unreachable-env-bucket",
				"GCP_RELEASES_BUCKET=gs://unreachable-gcp-bucket",
				"GCLOUD_BIN=" + failGcloud,
			},
			"--env", "ci", "--bucket", "gs://unreachable-cli-bucket", "--dry-run", "--json",
		)
		if dryCode != 0 {
			t.Fatalf("upgrade.sh --dry-run with bucket env/flag exited %d\nstdout:\n%s\nstderr:\n%s", dryCode, dryOut, dryErr)
		}
		var dryRes struct {
			OK                  bool   `json:"ok"`
			DryRun              bool   `json:"dry_run"`
			TargetVersionSource string `json:"target_version_source"`
		}
		if err := json.Unmarshal([]byte(dryOut), &dryRes); err != nil {
			t.Fatalf("decode upgrade.sh dry-run json: %v\nraw:\n%s", err, dryOut)
		}
		if !dryRes.OK || !dryRes.DryRun || dryRes.TargetVersionSource != "local-buildinfo" {
			t.Fatalf("expected offline dry-run with local-buildinfo, got %+v", dryRes)
		}

		// Explicit CLI --bucket MUST clear ambient RELEASE_INDEX_LOCAL_DIR rather than silently using local mirror.
		mockGcloud := filepath.Join(t.TempDir(), "mock-gcloud.sh")
		mockGcloudBody := "#!/usr/bin/env bash\n" +
			"set -euo pipefail\n" +
			"case \"$*\" in\n" +
			"  *\"buckets describe gs://explicit-cli-bucket\"*)\n" +
			"    echo 'explicit-cli-bucket'\n" +
			"    exit 0\n" +
			"    ;;\n" +
			"  *\"gs://explicit-cli-bucket/releases/latest\"*)\n" +
			"    printf '%s' '" + string(ptrDoc) + "'\n" +
			"    exit 0\n" +
			"    ;;\n" +
			"  *\"gs://explicit-cli-bucket/releases/" + fullVersion + "/release.json\"*)\n" +
			"    printf '%s' '" + string(rawRel) + "'\n" +
			"    exit 0\n" +
			"    ;;\n" +
			"esac\n" +
			"echo \"unexpected gcloud args: $*\" >&2\n" +
			"exit 1\n"
		if err := os.WriteFile(mockGcloud, []byte(mockGcloudBody), 0o755); err != nil {
			t.Fatalf("write mock-gcloud: %v", err)
		}
		staleMirror := t.TempDir()
		bktCode, bktOut, bktErr := runScript(
			t, root, "scripts/drills/upgrade.sh",
			[]string{
				"RELEASE_INDEX_LOCAL_DIR=" + staleMirror,
				"GCLOUD_BIN=" + mockGcloud,
				"NO_IMPERSONATE=1",
			},
			"--env", "ci", "--rel", "latest",
			"--bucket", "gs://explicit-cli-bucket",
			"--api-url", apiSrv.URL,
			"--json",
		)
		if bktCode != 0 {
			t.Fatalf("upgrade.sh with explicit --bucket overriding RELEASE_INDEX_LOCAL_DIR exited %d\nstdout:\n%s\nstderr:\n%s", bktCode, bktOut, bktErr)
		}
		var bktRes struct {
			OK                  bool   `json:"ok"`
			TargetVersion       string `json:"target_version"`
			TargetVersionSource string `json:"target_version_source"`
		}
		if err := json.Unmarshal([]byte(bktOut), &bktRes); err != nil {
			t.Fatalf("decode bucket upgrade json: %v\nraw:\n%s", err, bktOut)
		}
		if !bktRes.OK || bktRes.TargetVersion != fullVersion || bktRes.TargetVersionSource != "gcs-bucket" {
			t.Fatalf("expected --bucket to resolve via gcs-bucket, got %+v", bktRes)
		}
	})
}

// TestVERDEPLOYDRILLS_AC_CR009_ForceUpdate426AndWS4426Drill verifies CR-009
// AC-CR009-1 end-to-end against the REAL `internal/cloud/versiongate.Gate`:
//   - Raises `min_supported_version` via PUT /api/v1/admin/client-version-policies/{platform}
//   - Outdated HTTP client receives RFC 9457 426 (`HUGO_FORCE_UPDATE_REQUIRED`)
//   - Exempt routes `/healthz`, `/api/v1/healthz`, and `/api/v1/client/version-policy` stay HTTP 200
//   - Outdated WebSocket tunnel client receives close code 4426 (exercised by BOTH force_update.sh --ws-url AND Go websocket.Dial)
//   - Updated client header (`min_supported_version`) succeeds on HTTP & WS
//   - Original policy is cleanly restored via force_update.sh.
func TestVERDEPLOYDRILLS_AC_CR009_ForceUpdate426AndWS4426Drill(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)

	store := prodcapfake.NewVersionPolicyStore(ports.RealClock{})
	origPolicy := prodcap.ClientVersionPolicy{
		Platform:            prodcap.PlatformWeb,
		MinSupportedVersion: "0.1.0",
		RecommendedVersion:  "0.1.0",
		ForceUpdate:         false,
		UpdateURL:           "https://hugo.localtest.me/",
		Message:             "Baseline policy",
		UpdatedBy:           "owner@acme.test",
	}
	if err := store.UpsertPolicy(context.Background(), origPolicy); err != nil {
		t.Fatalf("seed policy: %v", err)
	}

	enforce := true
	gate := versiongate.New(versiongate.Config{
		Store:    store,
		Env:      "staging",
		Enforce:  &enforce,
		CacheTTL: 50 * time.Millisecond,
	})

	router := chi.NewRouter()
	router.Group(func(api chi.Router) {
		api.Use(gate.Middleware())

		healthHandler := func(w http.ResponseWriter, r *http.Request) {
			buildinfo.WriteHealthHeader(w)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
		api.Get("/healthz", healthHandler)
		api.Get("/api/v1/healthz", healthHandler)
		api.Get("/api/v1/client/version-policy", func(w http.ResponseWriter, r *http.Request) {
			plat := prodcap.Platform(r.URL.Query().Get("platform"))
			pol, err := store.GetPolicy(r.Context(), plat)
			if err != nil {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(pol)
		})
		api.Put("/api/v1/admin/client-version-policies/{platform}", func(w http.ResponseWriter, r *http.Request) {
			plat := prodcap.Platform(chi.URLParam(r, "platform"))
			var req prodcap.ClientVersionPolicy
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			req.Platform = plat
			if req.UpdatedBy == "" {
				req.UpdatedBy = "owner@acme.test"
			}
			if err := store.UpsertPolicy(r.Context(), req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			saved, err := store.GetPolicy(r.Context(), plat)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			gate.NotifyPolicyUpdated(r.Context(), saved)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(saved)
		})
		api.Get("/api/v1/bots", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"items":[]}`))
		})
		api.Get("/api/v1/bots-auth", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		})
	})

	// Hub WebSocket tunnel route enforces versiongate after WS upgrade, closing with private code 4426.
	router.Get("/ws/tunnel", func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer func() { _ = ws.CloseNow() }()

		plat := prodcap.Platform(r.Header.Get(versiongate.HeaderClientPlatform))
		ver := r.Header.Get(versiongate.HeaderClientVersion)
		eval, evalErr := gate.Evaluate(r.Context(), plat, ver)
		if evalErr == nil && eval.Status == prodcap.VersionUpdateRequired && eval.ForceUpdate {
			_ = ws.Close(versiongate.CloseCodeForceUpdate, versiongate.CodeForceUpdateRequired)
			return
		}
		_ = ws.Write(r.Context(), websocket.MessageText, []byte(`{"status":"connected"}`))
		_ = ws.Close(websocket.StatusNormalClosure, "ok")
	})

	// Hub pre-upgrade chunked HTTP 426 tunnel route (simulating reverse-proxied Transfer-Encoding: chunked 426).
	router.Get("/ws/tunnel-chunked", func(w http.ResponseWriter, r *http.Request) {
		plat := prodcap.Platform(r.Header.Get(versiongate.HeaderClientPlatform))
		ver := r.Header.Get(versiongate.HeaderClientVersion)
		eval, evalErr := gate.Evaluate(r.Context(), plat, ver)
		if evalErr == nil && eval.Status == prodcap.VersionUpdateRequired && eval.ForceUpdate {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUpgradeRequired)
			if fl, ok := w.(http.Flusher); ok {
				_, _ = w.Write([]byte(`{"type":"about:blank","title":"Upgrade Required","status":426,`))
				fl.Flush()
				_, _ = w.Write([]byte(`"code":"HUGO_FORCE_UPDATE_REQUIRED"}`))
				fl.Flush()
				return
			}
			_, _ = w.Write([]byte(`{"code":"HUGO_FORCE_UPDATE_REQUIRED"}`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)
	})

	srv := httptest.NewServer(router)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/tunnel"
	chunkedWSURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws/tunnel-chunked"

	// 1. Run scripts/drills/force_update.sh WITH --ws-url against the real versiongate server!
	code, stdout, stderr := runScript(
		t, root, "tests/drills/force_update.sh", nil,
		"--api-url", srv.URL,
		"--ws-url", wsURL,
		"--platform", "web",
		"--outdated-version", "0.1.0.1.aaaaaaaaa",
		"--min-version", "0.2.0",
		"--protected-path", "/api/v1/bots",
		"--poll-timeout", "5",
		"--poll-interval", "0.2",
		"--json",
	)
	if code != 0 {
		t.Fatalf("force_update.sh exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	var fuRes struct {
		OK                     bool `json:"ok"`
		OutdatedHTTPStatus     int  `json:"outdated_http_status"`
		ExemptHealthzStatus    int  `json:"exempt_healthz_status"`
		ExemptAPIHealthzStatus int  `json:"exempt_api_healthz_status"`
		ExemptPolicyStatus     int  `json:"exempt_policy_status"`
		UpdatedHTTPStatus      int  `json:"updated_http_status"`
		PostRestoreHTTPStatus  int  `json:"post_restore_http_status"`
		WSChecked              bool `json:"ws_checked"`
		WSOutdated             struct {
			WSCloseCode int `json:"ws_close_code"`
		} `json:"ws_outdated"`
	}
	if err := json.Unmarshal([]byte(stdout), &fuRes); err != nil {
		t.Fatalf("decode force_update.sh json: %v\nraw:\n%s", err, stdout)
	}
	if !fuRes.OK || fuRes.OutdatedHTTPStatus != http.StatusUpgradeRequired {
		t.Fatalf("unexpected force_update result: %+v", fuRes)
	}
	if fuRes.ExemptHealthzStatus != http.StatusOK || fuRes.ExemptAPIHealthzStatus != http.StatusOK || fuRes.ExemptPolicyStatus != http.StatusOK || fuRes.UpdatedHTTPStatus != http.StatusOK || fuRes.PostRestoreHTTPStatus != http.StatusOK {
		t.Fatalf("exempt or updated checks failed: %+v", fuRes)
	}
	if !fuRes.WSChecked || fuRes.WSOutdated.WSCloseCode != int(versiongate.CloseCodeForceUpdate) {
		t.Fatalf("expected force_update.sh --ws-url to observe WS close 4426, got %+v", fuRes)
	}

	// 1b. Also verify unauthenticated 401 protected route passes when upgraded/restored (prod behavior)
	// and reverse-proxied Transfer-Encoding: chunked HTTP 426 on --ws-url parses cleanly via http.client.HTTPResponse.
	authCode, authOut, authErr := runScript(
		t, root, "tests/drills/force_update.sh", nil,
		"--api-url", srv.URL,
		"--ws-url", chunkedWSURL,
		"--platform", "web",
		"--outdated-version", "0.1.0.1.aaaaaaaaa",
		"--min-version", "0.2.0",
		"--protected-path", "/api/v1/bots-auth",
		"--poll-timeout", "5",
		"--poll-interval", "0.2",
		"--json",
	)
	if authCode != 0 {
		t.Fatalf("force_update.sh against 401-protected + chunked-426 WS route exited %d\nstdout:\n%s\nstderr:\n%s", authCode, authOut, authErr)
	}
	var chunkedRes struct {
		OK         bool `json:"ok"`
		WSChecked  bool `json:"ws_checked"`
		WSOutdated struct {
			HTTPStatus int    `json:"http_status"`
			ErrorCode  string `json:"error_code"`
		} `json:"ws_outdated"`
	}
	if err := json.Unmarshal([]byte(authOut), &chunkedRes); err != nil {
		t.Fatalf("decode chunked force_update.sh json: %v\nraw:\n%s", err, authOut)
	}
	if !chunkedRes.OK || !chunkedRes.WSChecked || chunkedRes.WSOutdated.HTTPStatus != http.StatusUpgradeRequired || chunkedRes.WSOutdated.ErrorCode != versiongate.CodeForceUpdateRequired {
		t.Fatalf("expected chunked 426 HUGO_FORCE_UPDATE_REQUIRED on --ws-url, got %+v", chunkedRes)
	}

	// Verify baseline policy (`0.1.0`) was restored cleanly.
	restored, err := store.GetPolicy(context.Background(), prodcap.PlatformWeb)
	if err != nil {
		t.Fatalf("GetPolicy after restore: %v", err)
	}
	if restored.MinSupportedVersion != origPolicy.MinSupportedVersion {
		t.Fatalf("policy not restored: got min=%q want %q", restored.MinSupportedVersion, origPolicy.MinSupportedVersion)
	}

	// 2. Also verify WebSocket close code 4426 directly in Go with coder/websocket.
	raised := origPolicy
	raised.MinSupportedVersion = "0.2.0"
	raised.RecommendedVersion = "0.2.0"
	raised.ForceUpdate = true
	if err := store.UpsertPolicy(context.Background(), raised); err != nil {
		t.Fatalf("raise policy for WS test: %v", err)
	}
	saved, err := store.GetPolicy(context.Background(), prodcap.PlatformWeb)
	if err != nil {
		t.Fatalf("get raised policy: %v", err)
	}
	gate.NotifyPolicyUpdated(context.Background(), saved)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	outdatedHeaders := http.Header{}
	outdatedHeaders.Set(versiongate.HeaderClientPlatform, string(prodcap.PlatformWeb))
	outdatedHeaders.Set(versiongate.HeaderClientVersion, "0.1.0.1.aaaaaaaaa")
	wsConn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: outdatedHeaders})
	if err != nil {
		t.Fatalf("dial outdated ws: %v", err)
	}
	_, _, readErr := wsConn.Read(ctx)
	_ = wsConn.CloseNow()
	if gotCode := websocket.CloseStatus(readErr); gotCode != versiongate.CloseCodeForceUpdate {
		t.Fatalf("outdated WS close code = %v (err=%v), want %v", gotCode, readErr, versiongate.CloseCodeForceUpdate)
	}

	goodHeaders := http.Header{}
	goodHeaders.Set(versiongate.HeaderClientPlatform, string(prodcap.PlatformWeb))
	goodHeaders.Set(versiongate.HeaderClientVersion, "0.2.0.1.bbbbbbbbb")
	goodConn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPHeader: goodHeaders})
	if err != nil {
		t.Fatalf("dial compliant ws: %v", err)
	}
	_, msg, err := goodConn.Read(ctx)
	_ = goodConn.CloseNow()
	if err != nil || !strings.Contains(string(msg), "connected") {
		t.Fatalf("compliant WS read = %q err=%v, want connected", string(msg), err)
	}

	if err := store.UpsertPolicy(context.Background(), origPolicy); err != nil {
		t.Fatalf("restore baseline policy: %v", err)
	}
	gate.NotifyPolicyUpdated(context.Background(), origPolicy)

	_ = ports.RealClock{}.Now()
}
