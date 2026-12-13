// Load and soak verification suite for Ticket: VER-LOAD.
package load

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}

// TestVerLoad_AC1_AllLoadSuitesMeetThresholdsAndWriteVersionedJSON verifies VER-LOAD AC-1:
// runs tunnel, event-stream replay, and inference streaming load suites against real
// in-process HUGO subsystems, verifies every metric stays within thresholds.yaml,
// and writes version-stamped JSON results under <resultsDir>/<version>/load/*.json.
func TestVerLoad_AC1_AllLoadSuitesMeetThresholdsAndWriteVersionedJSON(t *testing.T) {
	root := repoRoot(t)
	cfg, err := LoadThresholds("thresholds.yaml")
	if err != nil {
		t.Fatalf("LoadThresholds: %v", err)
	}
	version, err := ReadRepoVersion(root)
	if err != nil {
		t.Fatalf("ReadRepoVersion(%q): %v", root, err)
	}
	if parts := strings.Split(version, "."); len(parts) < 5 {
		t.Fatalf("ReadRepoVersion(%q) = %q, want five-part stamped version (Major.Minor.Rel.Build.Hash)", root, version)
	}
	ctx := context.Background()

	tunnelRes, err := RunTunnelBenchmark(ctx, version, cfg.Hermetic.Tunnel)
	if err != nil {
		t.Fatalf("RunTunnelBenchmark: %v", err)
	}
	streamRes, err := RunStreamBenchmark(ctx, t.TempDir(), version, cfg.Hermetic.Stream)
	if err != nil {
		t.Fatalf("RunStreamBenchmark: %v", err)
	}
	if _, ok := streamRes.Metrics["p95_first_event_ms"]; !ok {
		t.Fatalf("RunStreamBenchmark missing p95_first_event_ms metric: %+v", streamRes.Metrics)
	}
	if _, ok := streamRes.Metrics["p95_replay_latency_ms"]; !ok {
		t.Fatalf("RunStreamBenchmark missing p95_replay_latency_ms metric: %+v", streamRes.Metrics)
	}
	inferRes, err := RunInferenceBenchmark(ctx, t.TempDir(), version, cfg.Hermetic.Inference)
	if err != nil {
		t.Fatalf("RunInferenceBenchmark: %v", err)
	}

	if err := EvaluateThresholds(cfg.Hermetic, tunnelRes, streamRes, inferRes); err != nil {
		t.Fatalf("EvaluateThresholds failed: %v", err)
	}

	resultsBase := strings.TrimSpace(os.Getenv("HUGO_LOAD_RESULTS_DIR"))
	if resultsBase == "" {
		resultsBase = t.TempDir()
	}
	outDir, err := WriteVersionedResults(resultsBase, version, tunnelRes, streamRes, inferRes)
	if err != nil {
		t.Fatalf("WriteVersionedResults: %v", err)
	}

	for _, name := range []string{"tunnel.json", "stream.json", "inference.json", "summary.json"} {
		info, err := os.Stat(filepath.Join(outDir, name))
		if err != nil {
			t.Errorf("expected versioned load result file %s: %v", name, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("expected non-empty load result file %s", name)
		}
	}
}

// TestVerLoad_AC2_ThresholdBreachFailsNamingBreachedMetric verifies VER-LOAD AC-2:
// lowering a threshold below observed values causes EvaluateThresholds to fail
// explicitly naming the breached suite and metric.
func TestVerLoad_AC2_ThresholdBreachFailsNamingBreachedMetric(t *testing.T) {
	cfg, err := LoadThresholds("thresholds.yaml")
	if err != nil {
		t.Fatalf("LoadThresholds: %v", err)
	}

	tunnelOK := SuiteMetrics{
		Suite:   "tunnel",
		Metrics: map[string]float64{"p95_forward_latency_ms": 12.5},
	}
	streamOK := SuiteMetrics{
		Suite:   "stream",
		Metrics: map[string]float64{"p95_replay_latency_ms": 8.0},
	}
	inferBreached := SuiteMetrics{
		Suite: "inference",
		Metrics: map[string]float64{
			"p95_first_chunk_ms":     185.4, // Exceeds 100ms NFR threshold!
			"p95_stream_duration_ms": 220.0,
		},
	}

	err = EvaluateThresholds(cfg.Hermetic, tunnelOK, streamOK, inferBreached)
	if err == nil {
		t.Fatalf("expected EvaluateThresholds to fail on breached inference.p95_first_chunk_ms, got nil")
	}
	var breachErr *ThresholdBreachError
	if !errors.As(err, &breachErr) {
		t.Fatalf("expected *ThresholdBreachError, got %T: %v", err, err)
	}
	if !strings.Contains(err.Error(), "inference.p95_first_chunk_ms") {
		t.Fatalf("expected error to name breached metric inference.p95_first_chunk_ms, got: %v", err)
	}
	if len(breachErr.Breaches) != 1 || breachErr.Breaches[0].Metric != "p95_first_chunk_ms" {
		t.Fatalf("unexpected breaches: %+v", breachErr.Breaches)
	}
}

// TestVerLoad_AC3_K6ScriptsValidAndInspectable verifies VER-LOAD AC-3:
// all three k6 scripts (tunnel.js, stream.js, inference.js) exist, declare NFR
// options.thresholds and handleSummary output to tests/plan/results/<version>/load/,
// and pass `k6 inspect` whenever k6 is installed on PATH.
func TestVerLoad_AC3_K6ScriptsValidAndInspectable(t *testing.T) {
	scripts := []struct {
		file           string
		requiredTokens []string
	}{
		{
			file:           "tunnel.js",
			requiredTokens: []string{"export const options", "thresholds:", "tunnel_forward_latency_ms", "handleSummary", "/api/v1/tunnel", "hugo.tunnel.v1", "01J0SEED000000000000DEV001", "/api/v1/bots/", "challenge", "2000", "200"},
		},
		{
			file:           "stream.js",
			requiredTokens: []string{"export const options", "thresholds:", "stream_replay_latency_ms", "handleSummary", "/api/v1/runs/", "/events?cursor=", "01J0SEED000000000000RVN001", "5000"},
		},
		{
			file:           "inference.js",
			requiredTokens: []string{"export const options", "thresholds:", "inference_first_chunk_ms", "handleSummary", "/api/v1/inference/chat/completions", "300", "p(95)<100"},
		},
	}

	k6Path, k6Err := exec.LookPath("k6")
	for _, sc := range scripts {
		raw, err := os.ReadFile(sc.file)
		if err != nil {
			t.Fatalf("read k6 script %s: %v", sc.file, err)
		}
		src := string(raw)
		for _, tok := range sc.requiredTokens {
			if !strings.Contains(src, tok) {
				t.Errorf("k6 script %s missing required token %q", sc.file, tok)
			}
		}
		if k6Err == nil && k6Path != "" {
			cmd := exec.Command(k6Path, "inspect", sc.file)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Errorf("k6 inspect %s failed: %v\n%s", sc.file, err, string(out))
			}
		}
	}
}

// TestVerLoad_AC4_ThresholdsCatalogAndStackModeSupport verifies VER-LOAD AC-4:
// thresholds.yaml encodes the 2,000-device tunnel, 5,000-subscriber stream, and
// 300-stream inference targets and supports live-stack verification via HUGO_STACK_URL.
func TestVerLoad_AC4_ThresholdsCatalogAndStackModeSupport(t *testing.T) {
	cfg, err := LoadThresholds("thresholds.yaml")
	if err != nil {
		t.Fatalf("LoadThresholds: %v", err)
	}
	if cfg.Targets.Tunnel.Devices != 2000 || cfg.Targets.Tunnel.ForwardsPerSec != 200 {
		t.Errorf("unexpected tunnel targets: %+v", cfg.Targets.Tunnel)
	}
	if cfg.Targets.Stream.Subscribers != 5000 {
		t.Errorf("unexpected stream subscribers target: %+v", cfg.Targets.Stream)
	}
	if cfg.Targets.Inference.ConcurrentStreams != 300 || cfg.Targets.Inference.P95FirstChunkMS > 100 {
		t.Errorf("unexpected inference targets: %+v", cfg.Targets.Inference)
	}
	if stackURL := strings.TrimSpace(os.Getenv("HUGO_STACK_URL")); stackURL != "" {
		resp, err := http.Get(strings.TrimRight(stackURL, "/") + "/healthz")
		if err != nil {
			t.Fatalf("live stack health probe failed: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode >= 500 {
			t.Fatalf("live stack healthz returned %d", resp.StatusCode)
		}
	}
}
