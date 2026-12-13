// Package load implements the deterministic, hermetic Go load/soak harness and
// threshold evaluator for Ticket: VER-LOAD alongside the k6 scripts in tests/load/*.js.
package load

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/go-chi/chi/v5"
	"github.com/hashicorp/yamux"
	"go.yaml.in/yaml/v3"

	"github.com/hugo-ai/hugo/api/gen"
	fakellm "github.com/hugo-ai/hugo/cmd/hugo-fakes/llm"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/cloud/inference/proxy"
	"github.com/hugo-ai/hugo/internal/cloud/inference/upstream"
	storebilling "github.com/hugo-ai/hugo/internal/store/billing"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tunnel/forward"
	tunnelhub "github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	loadAccountID = "01J0000000000000000000ACME"
	loadUserID    = "01J00000000000000000ACME01"
	loadBotID     = "01J0SEED0000000000000B0T01"
	loadConvID    = "01J0SEED000000000000C0NV01"
)

// Thresholds models tests/load/thresholds.yaml.
type Thresholds struct {
	SchemaVersion int           `yaml:"schema_version" json:"schema_version"`
	Ticket        string        `yaml:"ticket" json:"ticket"`
	Targets       TargetSpecs   `yaml:"targets" json:"targets"`
	Hermetic      HermeticSpecs `yaml:"hermetic" json:"hermetic"`
}

type TargetSpecs struct {
	Tunnel    TunnelTarget    `yaml:"tunnel" json:"tunnel"`
	Stream    StreamTarget    `yaml:"stream" json:"stream"`
	Inference InferenceTarget `yaml:"inference" json:"inference"`
}

type TunnelTarget struct {
	Devices             int     `yaml:"devices" json:"devices"`
	ForwardsPerSec      int     `yaml:"forwards_per_sec" json:"forwards_per_sec"`
	P95ForwardLatencyMS float64 `yaml:"p95_forward_latency_ms" json:"p95_forward_latency_ms"`
	MaxErrorRate        float64 `yaml:"max_error_rate" json:"max_error_rate"`
}

type StreamTarget struct {
	Subscribers        int     `yaml:"subscribers" json:"subscribers"`
	ReplayEvents       int     `yaml:"replay_events" json:"replay_events"`
	P95ReplayLatencyMS float64 `yaml:"p95_replay_latency_ms" json:"p95_replay_latency_ms"`
	MaxErrorRate       float64 `yaml:"max_error_rate" json:"max_error_rate"`
}

type InferenceTarget struct {
	ConcurrentStreams   int     `yaml:"concurrent_streams" json:"concurrent_streams"`
	P95FirstChunkMS     float64 `yaml:"p95_first_chunk_ms" json:"p95_first_chunk_ms"`
	P95StreamDurationMS float64 `yaml:"p95_stream_duration_ms" json:"p95_stream_duration_ms"`
	MaxErrorRate        float64 `yaml:"max_error_rate" json:"max_error_rate"`
}

type HermeticSpecs struct {
	Tunnel    HermeticTunnel    `yaml:"tunnel" json:"tunnel"`
	Stream    HermeticStream    `yaml:"stream" json:"stream"`
	Inference HermeticInference `yaml:"inference" json:"inference"`
}

type HermeticTunnel struct {
	Devices             int     `yaml:"devices" json:"devices"`
	Forwards            int     `yaml:"forwards" json:"forwards"`
	Concurrency         int     `yaml:"concurrency" json:"concurrency"`
	P95ForwardLatencyMS float64 `yaml:"p95_forward_latency_ms" json:"p95_forward_latency_ms"`
	MaxErrorRate        float64 `yaml:"max_error_rate" json:"max_error_rate"`
}

type HermeticStream struct {
	Subscribers        int     `yaml:"subscribers" json:"subscribers"`
	SeedEvents         int     `yaml:"seed_events" json:"seed_events"`
	LiveEvents         int     `yaml:"live_events" json:"live_events"`
	P95ReplayLatencyMS float64 `yaml:"p95_replay_latency_ms" json:"p95_replay_latency_ms"`
	MaxErrorRate       float64 `yaml:"max_error_rate" json:"max_error_rate"`
}

type HermeticInference struct {
	ConcurrentStreams   int     `yaml:"concurrent_streams" json:"concurrent_streams"`
	TotalRequests       int     `yaml:"total_requests" json:"total_requests"`
	P95FirstChunkMS     float64 `yaml:"p95_first_chunk_ms" json:"p95_first_chunk_ms"`
	P95StreamDurationMS float64 `yaml:"p95_stream_duration_ms" json:"p95_stream_duration_ms"`
	MaxErrorRate        float64 `yaml:"max_error_rate" json:"max_error_rate"`
}

// SuiteMetrics records observed metrics for one load suite run.
type SuiteMetrics struct {
	Suite      string             `json:"suite"`
	Ticket     string             `json:"ticket"`
	Version    string             `json:"version"`
	RecordedAt string             `json:"recorded_at"`
	Samples    int                `json:"samples"`
	Errors     int                `json:"errors"`
	ErrorRate  float64            `json:"error_rate"`
	Metrics    map[string]float64 `json:"metrics"`
	Passed     bool               `json:"passed"`
}

// MetricBreach identifies one metric that exceeded its configured threshold.
type MetricBreach struct {
	Suite     string  `json:"suite"`
	Metric    string  `json:"metric"`
	Observed  float64 `json:"observed"`
	Threshold float64 `json:"threshold"`
}

// ThresholdBreachError is returned by EvaluateThresholds when one or more
// metrics exceed their NFR limits, explicitly naming every breached metric.
type ThresholdBreachError struct {
	Breaches []MetricBreach
}

func (e *ThresholdBreachError) Error() string {
	var b strings.Builder
	b.WriteString("load threshold breach:")
	for _, br := range e.Breaches {
		fmt.Fprintf(&b, " [%s.%s observed=%.3f > threshold=%.3f]", br.Suite, br.Metric, br.Observed, br.Threshold)
	}
	return b.String()
}

// LoadThresholds parses tests/load/thresholds.yaml.
func LoadThresholds(path string) (Thresholds, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Thresholds{}, fmt.Errorf("read thresholds %s: %w", path, err)
	}
	var cfg Thresholds
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return Thresholds{}, fmt.Errorf("parse thresholds %s: %w", path, err)
	}
	return cfg, nil
}

// ReadRepoVersion resolves the canonical five-part stamped version
// (Major.Minor.Rel.Build.Hash) via HUGO_VERSION or scripts/buildinfo.sh.
// It never falls back to a hard-coded version string (see docs/spec/VERSIONING.md).
func ReadRepoVersion(repoRoot string) (string, error) {
	if envV := strings.TrimSpace(os.Getenv("HUGO_VERSION")); envV != "" {
		return envV, nil
	}
	scriptPath := filepath.Join(repoRoot, "scripts", "buildinfo.sh")
	if _, err := os.Stat(scriptPath); err != nil {
		return "", fmt.Errorf("resolve stamped version: %w", err)
	}
	cmd := exec.Command("bash", scriptPath, "--version")
	cmd.Dir = repoRoot
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("run scripts/buildinfo.sh --version: %w", err)
	}
	v := strings.TrimSpace(string(out))
	if v == "" {
		return "", fmt.Errorf("scripts/buildinfo.sh --version returned empty version")
	}
	return v, nil
}

// Percentile computes the p-th percentile (0..100) of values in milliseconds.
func Percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	cp := append([]float64(nil), values...)
	sort.Float64s(cp)
	idx := int(math.Ceil((p/100.0)*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

// EvaluateThresholds validates observed suite metrics against configured limits.
func EvaluateThresholds(cfg HermeticSpecs, tunnelRes, streamRes, inferRes SuiteMetrics) error {
	var breaches []MetricBreach
	check := func(suite, metric string, observed, limit float64) {
		if observed > limit {
			breaches = append(breaches, MetricBreach{
				Suite:     suite,
				Metric:    metric,
				Observed:  observed,
				Threshold: limit,
			})
		}
	}

	check("tunnel", "p95_forward_latency_ms", tunnelRes.Metrics["p95_forward_latency_ms"], cfg.Tunnel.P95ForwardLatencyMS)
	check("tunnel", "error_rate", tunnelRes.ErrorRate, cfg.Tunnel.MaxErrorRate)

	check("stream", "p95_replay_latency_ms", streamRes.Metrics["p95_replay_latency_ms"], cfg.Stream.P95ReplayLatencyMS)
	check("stream", "error_rate", streamRes.ErrorRate, cfg.Stream.MaxErrorRate)

	check("inference", "p95_first_chunk_ms", inferRes.Metrics["p95_first_chunk_ms"], cfg.Inference.P95FirstChunkMS)
	check("inference", "p95_stream_duration_ms", inferRes.Metrics["p95_stream_duration_ms"], cfg.Inference.P95StreamDurationMS)
	check("inference", "error_rate", inferRes.ErrorRate, cfg.Inference.MaxErrorRate)

	if len(breaches) > 0 {
		return &ThresholdBreachError{Breaches: breaches}
	}
	return nil
}

// findRepoRoot walks upward from the current working directory until it
// locates go.mod, returning the repository root directory (or "" if outside a
// Go module).
func findRepoRoot() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// ResolveResultsDir returns the canonical leaf output directory for load
// results, matching make/verify/suites.mk and tests/load/*.js:
//   - When HUGO_LOAD_RESULTS_DIR is set and absolute, returns that exact leaf directory.
//   - When HUGO_LOAD_RESULTS_DIR is set and relative, anchors it to the repository
//     root (so `go test ./tests/load/...`, whose cwd is tests/load, matches repo-root
//     relative paths passed from Make or the CLI).
//   - Otherwise returns <defaultBaseDir>/<version>/load.
func ResolveResultsDir(defaultBaseDir, version string) string {
	if envDir := strings.TrimSpace(os.Getenv("HUGO_LOAD_RESULTS_DIR")); envDir != "" {
		if filepath.IsAbs(envDir) {
			return filepath.Clean(envDir)
		}
		if root := findRepoRoot(); root != "" {
			return filepath.Clean(filepath.Join(root, envDir))
		}
		return filepath.Clean(envDir)
	}
	return filepath.Join(defaultBaseDir, version, "load")
}

// WriteResultsToDir writes per-suite JSON artifacts and summary.json directly
// into outDir (creating parent directories as needed).
func WriteResultsToDir(outDir, version string, suites ...SuiteMetrics) (string, error) {
	loadDir := filepath.Clean(outDir)
	if err := os.MkdirAll(loadDir, 0o755); err != nil {
		return "", fmt.Errorf("mkdir %s: %w", loadDir, err)
	}
	for _, s := range suites {
		raw, err := json.MarshalIndent(s, "", "  ")
		if err != nil {
			return "", fmt.Errorf("marshal %s: %w", s.Suite, err)
		}
		if err := os.WriteFile(filepath.Join(loadDir, s.Suite+".json"), raw, 0o644); err != nil {
			return "", fmt.Errorf("write %s.json: %w", s.Suite, err)
		}
	}
	summary := map[string]any{
		"ticket":  "VER-LOAD",
		"version": version,
		"suites":  suites,
	}
	raw, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal summary: %w", err)
	}
	if err := os.WriteFile(filepath.Join(loadDir, "summary.json"), raw, 0o644); err != nil {
		return "", fmt.Errorf("write summary.json: %w", err)
	}
	return loadDir, nil
}

// WriteVersionedResults writes per-suite JSON artifacts and summary.json under
// <baseDir>/<version>/load/.
func WriteVersionedResults(baseDir, version string, suites ...SuiteMetrics) (string, error) {
	return WriteResultsToDir(filepath.Join(baseDir, version, "load"), version, suites...)
}

// --- Hermetic Tunnel Load Benchmark (real tunnel/hub + yamux + forward) ---

type loadDeviceLookup struct {
	mu      sync.RWMutex
	devices map[string]devicesstore.Device
}

func (l *loadDeviceLookup) GetDeviceByID(_ context.Context, deviceID string) (devicesstore.Device, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	d, ok := l.devices[deviceID]
	if !ok {
		return devicesstore.Device{}, ports.ErrNotFound
	}
	return d, nil
}

type yamuxListener struct {
	ymx *yamux.Session
}

func (l *yamuxListener) Accept() (net.Conn, error) { return l.ymx.Accept() }
func (l *yamuxListener) Close() error              { return l.ymx.Close() }
func (l *yamuxListener) Addr() net.Addr            { return l.ymx.LocalAddr() }

// RunTunnelBenchmark attaches `spec.Devices` real WebSocket+Ed25519+yamux tunnels to
// an in-process tunnelhub.Hub and drives `spec.Forwards` concurrent HTTP forwards.
func RunTunnelBenchmark(ctx context.Context, version string, spec HermeticTunnel) (SuiteMetrics, error) {
	lookup := &loadDeviceLookup{devices: make(map[string]devicesstore.Device, spec.Devices)}
	verifier := authdevices.NewVerifier(lookup, nil)
	hub := tunnelhub.New(tunnelhub.Config{
		Verifier:   verifier,
		ServerName: "hugo.localtest.me",
		ReplicaID:  "load-hub-1",
	})
	defer func() { _ = hub.Close() }()

	mux := http.NewServeMux()
	mux.Handle("/api/v1/tunnel", hub)
	hubSrv := httptest.NewServer(mux)
	defer hubSrv.Close()

	deviceHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"path":"` + r.URL.Path + `"}`))
	})

	wsURL := "ws" + strings.TrimPrefix(hubSrv.URL, "http") + "/api/v1/tunnel"
	deviceIDs := make([]string, 0, spec.Devices)
	var closeFns []func()
	defer func() {
		for _, fn := range closeFns {
			fn()
		}
	}()

	ver := version + ".0.load"
	for i := 0; i < spec.Devices; i++ {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return SuiteMetrics{}, fmt.Errorf("generate ed25519 key: %w", err)
		}
		devID := fmt.Sprintf("01J0L0AD000000000000DEV%03d", i)
		lookup.mu.Lock()
		lookup.devices[devID] = devicesstore.Device{
			ID:        devID,
			AccountID: loadAccountID,
			Name:      fmt.Sprintf("load-host-%03d", i),
			Kind:      devicesstore.DeviceKindDesktop,
			PublicKey: pub,
			Version:   &ver,
			CreatedAt: time.Now().UTC(),
		}
		lookup.mu.Unlock()

		dialCtx, dialCancel := context.WithTimeout(ctx, 5*time.Second)
		wsConn, _, err := websocket.Dial(dialCtx, wsURL, &websocket.DialOptions{
			Subprotocols: []string{tunnelhub.Subprotocol},
		})
		if err != nil {
			dialCancel()
			return SuiteMetrics{}, fmt.Errorf("dial tunnel %s: %w", devID, err)
		}
		_, rawChallenge, err := wsConn.Read(dialCtx)
		if err != nil {
			dialCancel()
			_ = wsConn.Close(websocket.StatusInternalError, "read_challenge")
			return SuiteMetrics{}, fmt.Errorf("read challenge %s: %w", devID, err)
		}
		var ch tunnelhub.ChallengeFrame
		if err := json.Unmarshal(rawChallenge, &ch); err != nil {
			dialCancel()
			_ = wsConn.Close(websocket.StatusInternalError, "parse_challenge")
			return SuiteMetrics{}, fmt.Errorf("unmarshal challenge %s: %w", devID, err)
		}
		nonce, err := base64.StdEncoding.DecodeString(ch.Nonce)
		if err != nil {
			dialCancel()
			_ = wsConn.Close(websocket.StatusInternalError, "decode_nonce")
			return SuiteMetrics{}, fmt.Errorf("decode nonce %s: %w", devID, err)
		}
		sig, err := authdevices.SignChallenge(priv, nonce, devID, ch.ServerName)
		if err != nil {
			dialCancel()
			_ = wsConn.Close(websocket.StatusInternalError, "sign")
			return SuiteMetrics{}, fmt.Errorf("sign challenge %s: %w", devID, err)
		}
		authBytes, _ := json.Marshal(tunnelhub.AuthFrame{
			Type:      "auth",
			DeviceID:  devID,
			Signature: base64.StdEncoding.EncodeToString(sig),
			Version:   ver,
			Platform:  string(prodcap.PlatformHugod),
		})
		if err := wsConn.Write(dialCtx, websocket.MessageText, authBytes); err != nil {
			dialCancel()
			_ = wsConn.Close(websocket.StatusInternalError, "write_auth")
			return SuiteMetrics{}, fmt.Errorf("write auth %s: %w", devID, err)
		}
		_, rawReady, err := wsConn.Read(dialCtx)
		dialCancel()
		if err != nil {
			_ = wsConn.Close(websocket.StatusInternalError, "read_ready")
			return SuiteMetrics{}, fmt.Errorf("read ready %s: %w", devID, err)
		}
		var ready tunnelhub.ReadyFrame
		if err := json.Unmarshal(rawReady, &ready); err != nil || ready.Type != "ready" {
			_ = wsConn.Close(websocket.StatusInternalError, "bad_ready")
			return SuiteMetrics{}, fmt.Errorf("unexpected ready frame %s: %s", devID, string(rawReady))
		}

		wsConn.SetReadLimit(-1)
		connCtx, connCancel := context.WithCancel(context.Background())
		netConn := websocket.NetConn(connCtx, wsConn, websocket.MessageBinary)
		ymxCfg := yamux.DefaultConfig()
		ymxCfg.LogOutput = io.Discard
		ymx, err := yamux.Server(netConn, ymxCfg)
		if err != nil {
			connCancel()
			_ = wsConn.Close(websocket.StatusInternalError, "yamux")
			return SuiteMetrics{}, fmt.Errorf("yamux.Server %s: %w", devID, err)
		}
		devSrv := &http.Server{Handler: deviceHandler}
		go func(s *http.Server, y *yamux.Session) {
			_ = s.Serve(&yamuxListener{ymx: y})
		}(devSrv, ymx)
		closeFns = append(closeFns, func() {
			_ = devSrv.Close()
			_ = ymx.Close()
			_ = wsConn.Close(websocket.StatusNormalClosure, "load_done")
			connCancel()
		})
		deviceIDs = append(deviceIDs, devID)
	}

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		allUp := true
		for _, id := range deviceIDs {
			if sess, err := hub.Sessions().GetForAccount(loadAccountID, id); err != nil || sess == nil || sess.IsClosed() {
				allUp = false
				break
			}
		}
		if allUp {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}

	fwd, err := forward.New(forward.Config{
		Sessions: hub.Sessions(),
		ScopeResolver: func(_ context.Context, _ enforcer.Principal) ([]string, error) {
			return []string{"bot:read"}, nil
		},
	})
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("forward.New: %w", err)
	}

	latencies := make([]float64, spec.Forwards)
	var errCount atomic.Int64
	workCh := make(chan int, spec.Forwards)
	for i := 0; i < spec.Forwards; i++ {
		workCh <- i
	}
	close(workCh)

	var wg sync.WaitGroup
	workers := spec.Concurrency
	if workers <= 0 {
		workers = 8
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range workCh {
				devID := deviceIDs[idx%len(deviceIDs)]
				req := httptest.NewRequest(http.MethodGet, "https://hugo.localtest.me/api/v1/bots", nil)
				reqCtx := ports.WithAccount(ctx, loadAccountID)
				reqCtx = enforcer.WithPrincipal(reqCtx, enforcer.Principal{
					Subject:   "user:" + loadUserID,
					UserID:    loadUserID,
					AccountID: loadAccountID,
					Email:     "owner@acme.test",
				})
				req = req.WithContext(reqCtx)
				rec := httptest.NewRecorder()
				start := time.Now()
				err := fwd.Forward(rec, req, devID)
				elapsedMS := float64(time.Since(start).Microseconds()) / 1000.0
				latencies[idx] = elapsedMS
				if err != nil || rec.Code != http.StatusOK {
					errCount.Add(1)
				}
			}
		}()
	}
	wg.Wait()

	errs := int(errCount.Load())
	errRate := float64(errs) / float64(max(1, spec.Forwards))
	p95 := Percentile(latencies, 95)
	return SuiteMetrics{
		Suite:      "tunnel",
		Ticket:     "VER-LOAD",
		Version:    version,
		RecordedAt: time.Now().UTC().Format(time.RFC3339),
		Samples:    spec.Forwards,
		Errors:     errs,
		ErrorRate:  errRate,
		Metrics: map[string]float64{
			"connected_devices":      float64(len(deviceIDs)),
			"p50_forward_latency_ms": Percentile(latencies, 50),
			"p95_forward_latency_ms": p95,
			"p99_forward_latency_ms": Percentile(latencies, 99),
		},
		Passed: p95 <= spec.P95ForwardLatencyMS && errRate <= spec.MaxErrorRate,
	}, nil
}

// --- Hermetic Event Stream Replay Benchmark (real SQLite eventlog) ---

// RunStreamBenchmark seeds `spec.SeedEvents` into real SQLite eventlog, attaches
// `spec.Subscribers` concurrent cursor-replay subscribers (`AfterSeq: 0`), appends
// `spec.LiveEvents`, and verifies ordered delivery + p95 replay latency.
func RunStreamBenchmark(ctx context.Context, tempDir, version string, spec HermeticStream) (SuiteMetrics, error) {
	logger := telemetry.NewLogger("ver-load-stream", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	sqlStore, err := botapp.OpenSQLiteStore(ctx, filepath.Join(tempDir, "load-stream.db"), logger)
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("OpenSQLiteStore: %w", err)
	}
	defer func() { _ = sqlStore.Close() }()

	evLog, err := eventlog.New(ctx, sqlStore.DB(), eventlog.Config{
		DeviceID: "01J0L0AD000000000000DEV000",
		Logger:   logger,
	})
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("eventlog.New: %w", err)
	}
	defer func() { _ = evLog.Close() }()

	acctCtx := ports.WithAccount(ctx, loadAccountID)
	appendOne := func(idx int) error {
		_, err := evLog.Append(acctCtx, eventlog.AppendRequest{
			BotID:          loadBotID,
			ConversationID: loadConvID,
			Event: gen.ToolStartedEvent{
				CallID:   fmt.Sprintf("load-call-%04d", idx),
				Tool:     "fs_read",
				Kind:     "read",
				Summary:  "load tick",
				Decision: "allow",
			},
		})
		return err
	}

	for i := 0; i < spec.SeedEvents; i++ {
		if err := appendOne(i); err != nil {
			return SuiteMetrics{}, fmt.Errorf("seed append %d: %w", i, err)
		}
	}

	totalExpected := spec.SeedEvents + spec.LiveEvents
	firstEventLatencies := make([]float64, spec.Subscribers)
	replayLatencies := make([]float64, spec.Subscribers)
	var errCount atomic.Int64

	subs := make([]*eventlog.Subscription, spec.Subscribers)
	var subsMu sync.Mutex
	defer func() {
		subsMu.Lock()
		defer subsMu.Unlock()
		for _, sub := range subs {
			if sub != nil {
				sub.Close()
			}
		}
	}()

	replayTarget := spec.SeedEvents
	if replayTarget <= 0 {
		replayTarget = 1
	}

	var replayWG sync.WaitGroup
	var wg sync.WaitGroup
	for i := 0; i < spec.Subscribers; i++ {
		replayWG.Add(1)
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			firstRecorded := false
			replaySignaled := false
			markFirst := func(startedAt time.Time) {
				if !firstRecorded {
					firstEventLatencies[idx] = float64(time.Since(startedAt).Microseconds()) / 1000.0
					firstRecorded = true
				}
			}
			markReplayDone := func(startedAt time.Time) {
				markFirst(startedAt)
				if !replaySignaled {
					replayLatencies[idx] = float64(time.Since(startedAt).Microseconds()) / 1000.0
					replaySignaled = true
					replayWG.Done()
				}
			}

			startedAt := time.Now()
			s, err := evLog.Subscribe(acctCtx, eventlog.Filter{
				ConversationID: loadConvID,
				SinceSeq:       0,
			})
			if err != nil {
				errCount.Add(1)
				markReplayDone(startedAt)
				return
			}
			subsMu.Lock()
			subs[idx] = s
			subsMu.Unlock()

			seen := 0
			var lastSeq int64
			timer := time.NewTimer(5 * time.Second)
			defer timer.Stop()
			for seen < totalExpected {
				select {
				case ev, ok := <-s.Events():
					if !ok {
						errCount.Add(1)
						markReplayDone(startedAt)
						return
					}
					if ev.Seq <= lastSeq {
						errCount.Add(1)
						markReplayDone(startedAt)
						return
					}
					lastSeq = ev.Seq
					seen++
					if seen == 1 {
						markFirst(startedAt)
					}
					if seen >= replayTarget {
						markReplayDone(startedAt)
					}
				case <-timer.C:
					errCount.Add(1)
					markReplayDone(startedAt)
					return
				case <-ctx.Done():
					errCount.Add(1)
					markReplayDone(startedAt)
					return
				}
			}
			markReplayDone(startedAt)
		}(i)
	}

	replayWG.Wait()

	for i := 0; i < spec.LiveEvents; i++ {
		if err := appendOne(spec.SeedEvents + i); err != nil {
			return SuiteMetrics{}, fmt.Errorf("live append %d: %w", i, err)
		}
	}
	wg.Wait()

	errs := int(errCount.Load())
	errRate := float64(errs) / float64(max(1, spec.Subscribers))
	p95First := Percentile(firstEventLatencies, 95)
	p95Replay := Percentile(replayLatencies, 95)
	return SuiteMetrics{
		Suite:      "stream",
		Ticket:     "VER-LOAD",
		Version:    version,
		RecordedAt: time.Now().UTC().Format(time.RFC3339),
		Samples:    spec.Subscribers,
		Errors:     errs,
		ErrorRate:  errRate,
		Metrics: map[string]float64{
			"subscribers":           float64(spec.Subscribers),
			"events_per_subscriber": float64(totalExpected),
			"p50_first_event_ms":    Percentile(firstEventLatencies, 50),
			"p95_first_event_ms":    p95First,
			"p99_first_event_ms":    Percentile(firstEventLatencies, 99),
			"p50_replay_latency_ms": Percentile(replayLatencies, 50),
			"p95_replay_latency_ms": p95Replay,
			"p99_replay_latency_ms": Percentile(replayLatencies, 99),
		},
		Passed: p95Replay <= spec.P95ReplayLatencyMS && errRate <= spec.MaxErrorRate,
	}, nil
}

// --- Hermetic Inference Streaming Benchmark (real INFER-PROXY + hugo-fakes/llm) ---

// RunInferenceBenchmark boots real internal/cloud/inference/proxy backed by
// cmd/hugo-fakes/llm and SQLite billing/meter, driving concurrent SSE streaming
// completions and measuring p95 first-chunk latency & stream completion latency.
func RunInferenceBenchmark(ctx context.Context, tempDir, version string, spec HermeticInference) (SuiteMetrics, error) {
	logger := telemetry.NewLogger("ver-load-inference", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())

	billStore, err := storebilling.Open(ctx, storebilling.DialectSQLite, filepath.Join(tempDir, "load-billing.db"))
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("storebilling.Open: %w", err)
	}
	defer func() { _ = billStore.Close() }()
	if err := billStore.MigrateSQLite(ctx); err != nil {
		return SuiteMetrics{}, fmt.Errorf("billing MigrateSQLite: %w", err)
	}
	_ = billStore.DB().Exec("PRAGMA synchronous = NORMAL;").Error
	if err := meter.ApplySQLiteSchema(ctx, billStore.DB()); err != nil {
		return SuiteMetrics{}, fmt.Errorf("meter ApplySQLiteSchema: %w", err)
	}
	if err := proxy.ApplyCatalogSQLiteSchema(ctx, billStore.DB()); err != nil {
		return SuiteMetrics{}, fmt.Errorf("proxy ApplyCatalogSQLiteSchema: %w", err)
	}
	acctCtx := ports.WithAccount(ctx, loadAccountID)
	if err := billStore.BalanceLedger().Credit(acctCtx, 100_000_000_000); err != nil {
		return SuiteMetrics{}, fmt.Errorf("seed credit balance: %w", err)
	}
	if err := billStore.DB().Exec(`
		INSERT INTO price_list (
			model, input_per_mtok_micros, output_per_mtok_micros, embedding_per_mtok_micros,
			upstream_model, enabled, sku_kind, provider, unit_kind, markup_bps,
			rate_card_version, effective_from, aliases, cost_tier, supports_reasoning_effort, router_eligible
		) VALUES ('fake-fast', 100000, 200000, 0, 'fake-fast', 1, 'llm', 'fake', 'token', 0, 'v1', '2025-01-01T00:00:00Z', '["fast"]', 'economy', 0, 1)
	`).Error; err != nil {
		return SuiteMetrics{}, fmt.Errorf("seed price_list: %w", err)
	}
	usageMeter, err := meter.New(billStore)
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("meter.New: %w", err)
	}

	llmCat := &enginefake.Catalog{
		Models: []ports.ModelInfo{{ID: "fake-fast", DisplayName: "Fake Fast", ContextWindow: 128000}},
		Scripts: []enginefake.Script{
			{
				Name:  "load-stream",
				Steps: []enginefake.ScriptStep{{Text: "hello world streaming chunk response from hugo-fakes"}},
			},
		},
	}
	llmBackend := fakellm.NewHandler(llmCat)
	var vkSeq atomic.Int32
	upstreamSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == upstream.DefaultGovernanceVirtualKeysPath {
			seq := vkSeq.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"virtual_key": map[string]any{
					"id":    fmt.Sprintf("vk_load_%d", seq),
					"value": fmt.Sprintf("vk-load-key-%d", seq),
					"name":  "hugo-load-acct",
				},
			})
			return
		}
		llmBackend.ServeHTTP(w, r)
	}))
	defer upstreamSrv.Close()

	bifrostClient, err := upstream.NewBifrostClient(upstream.Config{
		BaseURL:     upstreamSrv.URL,
		VKHeader:    upstream.DefaultVKHeader,
		AdminKey:    "load-test-admin",
		Logger:      logger,
		ServiceName: "ver-load-inference",
	})
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("NewBifrostClient: %w", err)
	}

	kek := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, kek); err != nil {
		return SuiteMetrics{}, fmt.Errorf("generate kek: %w", err)
	}
	kw, err := upstream.NewStaticKMSWrapper(kek)
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("NewStaticKMSWrapper: %w", err)
	}
	ciph, err := upstream.NewEnvelopeCipher(kw)
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("NewEnvelopeCipher: %w", err)
	}
	vkm, err := upstream.NewVirtualKeyManager(upstream.VirtualKeyManagerConfig{
		Upstream:    bifrostClient,
		Repo:        billStore.VirtualKeys(),
		Cipher:      ciph,
		Logger:      logger,
		ServiceName: "ver-load-inference",
	})
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("NewVirtualKeyManager: %w", err)
	}

	proxyHandler, err := proxy.New(proxy.Config{
		DB:           billStore.DB(),
		Dialect:      storebilling.DialectSQLite,
		PriceCatalog: usageMeter,
		Ledger:       billStore.BalanceLedger(),
		Meter:        usageMeter,
		Forwarder:    vkm,
		Limits: proxy.LimitsConfig{
			AccountRequests: 100000,
			AccountWindow:   time.Minute,
			AccountBurst:    100000,
			KeyRequests:     100000,
			KeyWindow:       time.Minute,
			KeyBurst:        100000,
		},
		Logger:      logger,
		ServiceName: "ver-load-inference",
	})
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("proxy.New: %w", err)
	}

	router := chi.NewRouter()
	router.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := ports.WithAccount(r.Context(), loadAccountID)
			c = enforcer.WithPrincipal(c, enforcer.Principal{
				Subject:   "user:" + loadUserID,
				UserID:    loadUserID,
				AccountID: loadAccountID,
				Email:     "owner@acme.test",
			})
			next.ServeHTTP(w, r.WithContext(c))
		})
	})
	gen.HandlerFromMux(proxy.WrapServer(gen.Unimplemented{}, proxyHandler), router)
	proxySrv := httptest.NewServer(router)
	defer proxySrv.Close()

	firstChunkMS := make([]float64, spec.TotalRequests)
	totalDurMS := make([]float64, spec.TotalRequests)
	var errCount atomic.Int64

	workCh := make(chan int, spec.TotalRequests)
	for i := 0; i < spec.TotalRequests; i++ {
		workCh <- i
	}
	close(workCh)

	var firstErr atomic.Value
	recordErr := func(msg string) {
		errCount.Add(1)
		firstErr.CompareAndSwap(nil, msg)
	}
	client := &http.Client{Timeout: 10 * time.Second}
	// Warm up virtual key provisioning and HTTP connection pool once before measuring steady-state latency.
	warmReq, err := http.NewRequestWithContext(ctx, http.MethodPost, proxySrv.URL+"/api/v1/inference/chat/completions", bytes.NewBufferString(`{"model":"fake-fast","stream":true,"messages":[{"role":"user","content":"warmup"}]}`))
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("warmup request: %w", err)
	}
	warmReq.Header.Set("Content-Type", "application/json")
	warmReq.Header.Set("Accept", "text/event-stream")
	warmResp, err := client.Do(warmReq)
	if err != nil {
		return SuiteMetrics{}, fmt.Errorf("warmup do: %w", err)
	}
	_, _ = io.Copy(io.Discard, warmResp.Body)
	_ = warmResp.Body.Close()
	if warmResp.StatusCode != http.StatusOK {
		return SuiteMetrics{}, fmt.Errorf("warmup returned status %d", warmResp.StatusCode)
	}

	var wg sync.WaitGroup
	workers := spec.ConcurrentStreams
	if workers <= 0 {
		workers = 8
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range workCh {
				body := fmt.Sprintf(`{"model":"fake-fast","stream":true,"messages":[{"role":"user","content":"load-%d"}]}`, idx)
				req, err := http.NewRequestWithContext(ctx, http.MethodPost, proxySrv.URL+"/api/v1/inference/chat/completions", bytes.NewBufferString(body))
				if err != nil {
					recordErr("newreq: " + err.Error())
					continue
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Accept", "text/event-stream")

				start := time.Now()
				resp, err := client.Do(req)
				if err != nil {
					recordErr("do: " + err.Error())
					continue
				}
				if resp.StatusCode != http.StatusOK {
					b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
					_ = resp.Body.Close()
					recordErr(fmt.Sprintf("status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(b))))
					continue
				}

				scanner := bufio.NewScanner(resp.Body)
				gotFirst := false
				for scanner.Scan() {
					line := scanner.Text()
					if strings.HasPrefix(line, "data:") && !gotFirst {
						firstChunkMS[idx] = float64(time.Since(start).Microseconds()) / 1000.0
						gotFirst = true
					}
				}
				_ = resp.Body.Close()
				totalDurMS[idx] = float64(time.Since(start).Microseconds()) / 1000.0
				if !gotFirst || scanner.Err() != nil {
					recordErr(fmt.Sprintf("gotFirst=%v scanErr=%v", gotFirst, scanner.Err()))
				}
			}
		}()
	}
	wg.Wait()
	if v := firstErr.Load(); v != nil {
		return SuiteMetrics{}, fmt.Errorf("inference benchmark sample failure (%d/%d failed): %v", errCount.Load(), spec.TotalRequests, v)
	}

	errs := int(errCount.Load())
	errRate := float64(errs) / float64(max(1, spec.TotalRequests))
	p95First := Percentile(firstChunkMS, 95)
	p95Total := Percentile(totalDurMS, 95)
	return SuiteMetrics{
		Suite:      "inference",
		Ticket:     "VER-LOAD",
		Version:    version,
		RecordedAt: time.Now().UTC().Format(time.RFC3339),
		Samples:    spec.TotalRequests,
		Errors:     errs,
		ErrorRate:  errRate,
		Metrics: map[string]float64{
			"concurrent_streams":     float64(spec.ConcurrentStreams),
			"p50_first_chunk_ms":     Percentile(firstChunkMS, 50),
			"p95_first_chunk_ms":     p95First,
			"p95_stream_duration_ms": p95Total,
		},
		Passed: p95First <= spec.P95FirstChunkMS && p95Total <= spec.P95StreamDurationMS && errRate <= spec.MaxErrorRate,
	}, nil
}
