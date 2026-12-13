// Load and soak verification suite for Ticket: VER-LOAD.
package load

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
)

func withEnvOverrides(base []string, overrides ...string) []string {
	overrideKeys := make(map[string]struct{}, len(overrides))
	for _, kv := range overrides {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overrideKeys[k] = struct{}{}
		}
	}
	out := make([]string, 0, len(base)+len(overrides))
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok {
			if _, replaced := overrideKeys[k]; replaced {
				continue
			}
		}
		out = append(out, kv)
	}
	return append(out, overrides...)
}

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
// and writes version-stamped JSON results under <resultsDir>/<version>/load/*.json
// (or directly into HUGO_LOAD_RESULTS_DIR when set, matching suites.mk and k6 scripts).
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

	targetDir := ResolveResultsDir(t.TempDir(), version)
	outDir, err := WriteResultsToDir(targetDir, version, tunnelRes, streamRes, inferRes)
	if err != nil {
		t.Fatalf("WriteResultsToDir: %v", err)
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
// pass `k6 inspect`, and enforce strict SSE replay & tunnel Ed25519 auth semantics.
func TestVerLoad_AC3_K6ScriptsValidAndInspectable(t *testing.T) {
	scripts := []struct {
		file           string
		requiredTokens []string
	}{
		{
			file:           "tunnel.js",
			requiredTokens: []string{"export const options", "thresholds", "tunnel_forward_latency_ms", "handleSummary", "/api/v1/tunnel", "hugo.tunnel.v1", "01J0SEED000000000000DEV001", "/api/v1/bots/", "HUGO_TUNNEL_SIGNER_URL", "readyReceived === true", "closeCode !== 4401", "2000", "200"},
		},
		{
			file:           "stream.js",
			requiredTokens: []string{"export const options", "thresholds:", "stream_replay_latency_ms", "handleSummary", "/api/v1/runs/", "/events?cursor=", "01J0SEED000000000000RVN001", "isValidSSEBody", "text/event-stream", "5000"},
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

	t.Run("HUGO_LOAD_RESULTS_DIR_leaf_semantics_match_make_and_k6", func(t *testing.T) {
		const ver = "0.1.0.99.abcdef123"
		base := t.TempDir()
		leaf := filepath.Join(base, "tests", "plan", "results", ver, "load")

		// Unset -> appends <version>/load to default base.
		t.Setenv("HUGO_LOAD_RESULTS_DIR", "")
		if got, want := ResolveResultsDir(filepath.Join(base, "tests", "plan", "results"), ver), leaf; got != want {
			t.Fatalf("ResolveResultsDir(unset) = %q, want %q", got, want)
		}

		// Set (absolute) -> treated as exact leaf output directory (no double <version>/load nesting).
		t.Setenv("HUGO_LOAD_RESULTS_DIR", leaf)
		resolved := ResolveResultsDir(t.TempDir(), ver)
		if resolved != leaf {
			t.Fatalf("ResolveResultsDir(set abs) = %q, want exact leaf %q", resolved, leaf)
		}
		writtenDir, err := WriteResultsToDir(resolved, ver, SuiteMetrics{Suite: "tunnel", Version: ver, Metrics: map[string]float64{"p95_forward_latency_ms": 1}})
		if err != nil {
			t.Fatalf("WriteResultsToDir: %v", err)
		}
		if writtenDir != leaf {
			t.Fatalf("writtenDir = %q, want %q", writtenDir, leaf)
		}
		if _, err := os.Stat(filepath.Join(leaf, "tunnel.json")); err != nil {
			t.Fatalf("expected tunnel.json directly in leaf %s: %v", leaf, err)
		}
		if _, err := os.Stat(filepath.Join(leaf, ver, "load", "tunnel.json")); !os.IsNotExist(err) {
			t.Fatalf("unexpected nested versioned dir inside leaf %s", leaf)
		}

		// Set (relative) -> anchored at repository root, NOT tests/load cwd.
		rel := filepath.Join("tests", "plan", "results", ver, "load")
		t.Setenv("HUGO_LOAD_RESULTS_DIR", rel)
		wantRelAnchored := filepath.Join(repoRoot(t), rel)
		if got := ResolveResultsDir(t.TempDir(), ver); got != wantRelAnchored {
			t.Fatalf("ResolveResultsDir(set rel=%q) = %q, want repo-root-anchored %q", rel, got, wantRelAnchored)
		}
	})

	if k6Err != nil || k6Path == "" {
		return
	}

	t.Run("stream_js_accepts_empty_200_sse_and_valid_frames", func(t *testing.T) {
		sseSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			// Return empty body when cursor > 0 (legitimate writeTerminalRunSSE
			// behavior when no newer device_events exist) and valid SSE frame on cursor=0.
			if r.URL.Query().Get("cursor") == "0" {
				_, _ = fmt.Fprint(w, "id: 1\nevent: run.done\ndata: {\"status\":\"done\"}\n\n")
			}
		}))
		defer sseSrv.Close()

		outDir := t.TempDir()
		cmd := exec.Command(k6Path, "run", "--quiet", "stream.js")
		cmd.Env = withEnvOverrides(os.Environ(),
			"HUGO_STACK_URL="+sseSrv.URL,
			"HUGO_VERSION=0.1.0.1.deadbeef0",
			"HUGO_LOAD_RESULTS_DIR="+outDir,
			"HUGO_STREAM_REQUIRE_EVENTS=0",
			"HUGO_STREAM_SUBSCRIBERS=1",
			"HUGO_LOAD_DURATION=1s",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("k6 run stream.js failed on valid empty+framed SSE: %v\n%s", err, string(out))
		}
		if _, err := os.Stat(filepath.Join(outDir, "stream.json")); err != nil {
			t.Fatalf("expected k6 handleSummary stream.json in exact HUGO_LOAD_RESULTS_DIR %s: %v", outDir, err)
		}

		// Negative control: malformed non-SSE body MUST fail stream.js checks/thresholds.
		badSSESrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w, "not valid sse framing\n\n")
		}))
		defer badSSESrv.Close()

		badOutDir := t.TempDir()
		badCmd := exec.Command(k6Path, "run", "--quiet", "stream.js")
		badCmd.Env = withEnvOverrides(os.Environ(),
			"HUGO_STACK_URL="+badSSESrv.URL,
			"HUGO_VERSION=0.1.0.1.deadbeef0",
			"HUGO_LOAD_RESULTS_DIR="+badOutDir,
			"HUGO_STREAM_REQUIRE_EVENTS=0",
			"HUGO_STREAM_SUBSCRIBERS=1",
			"HUGO_LOAD_DURATION=1s",
		)
		if out, err := badCmd.CombinedOutput(); err == nil {
			t.Fatalf("expected k6 stream.js to FAIL on malformed SSE body, got exit 0:\n%s", string(out))
		}
	})

	t.Run("tunnel_js_ws_probe_signs_live_challenge_and_fails_4401", func(t *testing.T) {
		const deviceID = "01J0SEED000000000000DEV001"
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatalf("ed25519.GenerateKey: %v", err)
		}
		lookup := &loadDeviceLookup{
			devices: map[string]devicesstore.Device{
				deviceID: {
					ID:        deviceID,
					AccountID: "01J0000000000000000000ACME",
					Name:      "k6-probe-device",
					Kind:      "desktop",
					PublicKey: append([]byte(nil), pub...),
					CreatedAt: time.Now().UTC(),
				},
			},
		}
		hub := tunnelhub.New(tunnelhub.Config{
			Verifier:          authdevices.NewVerifier(lookup, nil),
			ServerName:        "hub.hugo.test",
			ReplicaID:         "k6-probe-hub",
			HandshakeTimeout:  3 * time.Second,
			KeepAliveInterval: 10 * time.Second,
		})
		t.Cleanup(func() { _ = hub.Close() })

		hubSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/tunnel" {
				hub.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}))
		defer hubSrv.Close()

		signerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				Nonce      string `json:"nonce"`
				DeviceID   string `json:"device_id"`
				ServerName string `json:"server_name"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			rawNonce, err := base64.StdEncoding.DecodeString(req.Nonce)
			if err != nil {
				http.Error(w, "bad nonce", http.StatusBadRequest)
				return
			}
			sig, err := authdevices.SignChallenge(priv, rawNonce, req.DeviceID, req.ServerName)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{
				"signature": base64.StdEncoding.EncodeToString(sig),
			})
		}))
		defer signerSrv.Close()

		// 1. Positive control: live challenge signed with registered Ed25519 key -> readyReceived === true -> exit 0.
		okDir := t.TempDir()
		okCmd := exec.Command(k6Path, "run", "--quiet", "tunnel.js")
		okCmd.Env = withEnvOverrides(os.Environ(),
			"HUGO_STACK_URL="+hubSrv.URL,
			"HUGO_VERSION=0.1.0.1.deadbeef0",
			"HUGO_LOAD_RESULTS_DIR="+okDir,
			"HUGO_TUNNEL_HTTP=0",
			"HUGO_TUNNEL_WS_PROBE=1",
			"HUGO_TUNNEL_SIGNER_URL="+signerSrv.URL,
			"HUGO_TUNNEL_SIGNATURE=",
			"HUGO_TARGET_DEVICE_ID="+deviceID,
			"HUGO_LOAD_DURATION=1s",
		)
		if out, err := okCmd.CombinedOutput(); err != nil {
			t.Fatalf("k6 tunnel.js WS probe failed with valid Ed25519 signer: %v\n%s", err, string(out))
		}

		// 2. Negative control: missing signer -> hub closes 4401 -> MUST fail k6 (never masked by HTTP 101!).
		badDir := t.TempDir()
		badCmd := exec.Command(k6Path, "run", "--quiet", "tunnel.js")
		badCmd.Env = withEnvOverrides(os.Environ(),
			"HUGO_STACK_URL="+hubSrv.URL,
			"HUGO_VERSION=0.1.0.1.deadbeef0",
			"HUGO_LOAD_RESULTS_DIR="+badDir,
			"HUGO_TUNNEL_HTTP=0",
			"HUGO_TUNNEL_WS_PROBE=1",
			"HUGO_TUNNEL_SIGNER_URL=",
			"HUGO_TUNNEL_SIGNATURE=",
			"HUGO_TARGET_DEVICE_ID="+deviceID,
			"HUGO_LOAD_DURATION=1s",
		)
		if out, err := badCmd.CombinedOutput(); err == nil {
			t.Fatalf("expected k6 tunnel.js WS probe to FAIL on 4401 auth rejection, got exit 0:\n%s", string(out))
		}
	})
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
