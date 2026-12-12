// Tests for RUN-CLI
package core

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

var updateGolden = flag.Bool("update", false, "update golden test files in testdata/")

type fakeServer struct {
	t *testing.T

	mu                 sync.Mutex
	serverVersion      string
	serverShortHash    string
	fleetAllMatch      bool
	expectedBearer     string
	bots               []gen.Bot
	runs               map[string]gen.Run
	streamMode         string // "sse", "ndjson", "failed", "queued"
	pollAttempts       int
	pollApproveAfter   int
	lastAuthHeader     string
	lastIdempotencyKey string
	logoutCalled       bool
	verifiedDeviceKey  ed25519.PublicKey
	startDevicePubKey  string
	onPollPending      func()
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	t1 := time.Date(2026, 12, 10, 12, 0, 5, 0, time.UTC)
	return &fakeServer{
		t:                t,
		serverVersion:    buildinfo.FullVersion(),
		serverShortHash:  buildinfo.ShortHash(),
		fleetAllMatch:    true,
		expectedBearer:   "test-install-token-secret-xyz",
		streamMode:       "sse",
		pollApproveAfter: 2,
		bots: []gen.Bot{
			makeBot("01JFA0000000000000000ATLAS", "atlas", "host", "ask", true, 3, "Primary engineering assistant", t0),
			makeBot("01JFA0000000000000000SCOUT", "scout", "host_with_failover", "ask", true, 2, "Research assistant", t0),
			makeBot("01JFA000000000000000LEDGER", "ledger", "companion", "auto", false, 1, "Finance tracker", t0),
			makeBot("01JFA0000000000000000RELAY", "relay", "host", "ask", true, 1, "Operations relay", t0),
		},
		runs: map[string]gen.Run{
			"01JFR0000000000000000RUN01": {
				Id:             strPtr("01JFR0000000000000000RUN01"),
				BotId:          strPtr("01JFA0000000000000000ATLAS"),
				ConversationId: strPtr("01JFC000000000000000CONV01"),
				Status:         strPtr("running"),
				Origin:         strPtr("cli"),
				Fence:          int64Ptr(4),
				StartedAt:      &t0,
				EndedAt:        &t1,
			},
		},
	}
}

func makeBot(id, name, placement, approval string, mem bool, ver int64, instr string, created time.Time) gen.Bot {
	return gen.Bot{
		Id:           strPtr(id),
		Name:         strPtr(name),
		Placement:    strPtr(placement),
		ApprovalMode: strPtr(approval),
		MemoryOn:     boolPtr(mem),
		Version:      int64Ptr(ver),
		Instructions: strPtr(instr),
		CreatedAt:    &created,
	}
}

func (f *fakeServer) startHTTP() *httptest.Server {
	f.t.Helper()
	srv := httptest.NewServer(f.handler())
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *fakeServer) startSocket() string {
	f.t.Helper()
	if runtime.GOOS == "windows" {
		f.t.Skip("unix socket test runs on Unix platforms")
	}
	dir, err := os.MkdirTemp("", "hugo-core-sock-")
	if err != nil {
		f.t.Fatalf("MkdirTemp: %v", err)
	}
	f.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sockPath := filepath.Join(dir, "hugod.sock")
	ln, cleanup, err := ipc.Listen(sockPath)
	if err != nil {
		f.t.Fatalf("ipc.Listen: %v", err)
	}
	f.t.Cleanup(cleanup)

	srv := &http.Server{Handler: f.handler()}
	go func() { _ = srv.Serve(ln) }()
	f.t.Cleanup(func() { _ = srv.Close() })
	return sockPath
}

func (f *fakeServer) handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		ver, sh := f.serverVersion, f.serverShortHash
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(buildinfo.HeaderVersion, ver)
		w.Header().Set(buildinfo.HeaderCommit, sh)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"service":   "hugod",
			"status":    "ok",
			"version":   ver,
			"shortHash": sh,
		})
	})

	mux.HandleFunc("/api/v1/healthz", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		ver, sh, match := f.serverVersion, f.serverShortHash, f.fleetAllMatch
		f.mu.Unlock()
		matched := 6
		if !match {
			matched = 5
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set(buildinfo.HeaderVersion, ver)
		w.Header().Set(buildinfo.HeaderCommit, sh)
		_ = json.NewEncoder(w).Encode(gen.FleetReport{
			Service:         "hugo-cloud-api",
			Status:          "ok",
			Mode:            "fleet",
			Version:         ver,
			ShortHash:       strPtr(sh),
			CheckedAt:       "2026-12-10T12:00:00Z",
			AllUp:           true,
			AllVersionMatch: match,
			UpServices:      6,
			MatchedServices: matched,
			TotalServices:   6,
			Services:        []gen.FleetServiceRow{},
			Runnerd:         []gen.FleetServiceRow{},
		})
	})

	mux.HandleFunc("/api/v1/bots", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			f.mu.Lock()
			items := make([]gen.Bot, len(f.bots))
			copy(items, f.bots)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		case http.MethodPost:
			f.recordIdem(r)
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			t0 := time.Date(2026, 12, 10, 12, 1, 0, 0, time.UTC)
			name := firstStringField(body, "name")
			placement := firstStringField(body, "placement")
			if placement == "" {
				placement = "host"
			}
			approval := firstStringField(body, "approval_mode")
			if approval == "" {
				approval = "ask"
			}
			mem := true
			if v, ok := body["memory_on"].(bool); ok {
				mem = v
			}
			bot := makeBot("01JFA0000000000000000NEW01", name, placement, approval, mem, 1, firstStringField(body, "instructions"), t0)
			f.mu.Lock()
			f.bots = append(f.bots, bot)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(bot)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	})

	mux.HandleFunc("/api/v1/bots/", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/bots/")
		if strings.HasSuffix(rest, "/conversations") && r.Method == http.MethodPost {
			f.recordIdem(r)
			botID := strings.TrimSuffix(rest, "/conversations")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(gen.Conversation{
				Id:    strPtr("01JFC000000000000000CONV01"),
				BotId: strPtr(botID),
				Kind:  strPtr("direct"),
			})
			return
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		for _, b := range f.bots {
			if derefString(b.Id) == rest {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(b)
				return
			}
		}
		writeProblem(w, http.StatusNotFound, "not_found", "Not Found", "bot not found")
	})

	mux.HandleFunc("/api/v1/conversations/", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		if strings.HasSuffix(r.URL.Path, "/messages") && r.Method == http.MethodPost {
			f.recordIdem(r)
			f.mu.Lock()
			mode := f.streamMode
			f.mu.Unlock()
			if mode == "queued" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(map[string]any{"status": "queued"})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Hugo-Run-Id", "01JFR0000000000000000RUN01")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     "01JFC000000000000000CONV01",
				"run_id": "01JFR0000000000000000RUN01",
			})
			return
		}
		writeProblem(w, http.StatusNotFound, "not_found", "Not Found", "conversation not found")
	})

	mux.HandleFunc("/api/v1/runs/", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/runs/")
		if strings.HasSuffix(rest, "/events") && r.Method == http.MethodGet {
			runID := strings.TrimSuffix(rest, "/events")
			f.serveRunEvents(w, runID)
			return
		}
		if strings.HasSuffix(rest, "/cancel") && r.Method == http.MethodPost {
			f.recordIdem(r)
			runID := strings.TrimSuffix(rest, "/cancel")
			f.mu.Lock()
			run, ok := f.runs[runID]
			if ok {
				run.Status = strPtr("cancelled")
				f.runs[runID] = run
			}
			f.mu.Unlock()
			if !ok {
				writeProblem(w, http.StatusNotFound, "not_found", "Not Found", "run not found")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(run)
			return
		}
		f.mu.Lock()
		run, ok := f.runs[rest]
		f.mu.Unlock()
		if !ok {
			writeProblem(w, http.StatusNotFound, "not_found", "Not Found", "run not found")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(run)
	})

	mux.HandleFunc("/api/v1/devices/link/start", func(w http.ResponseWriter, r *http.Request) {
		f.recordIdem(r)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.startDevicePubKey = firstStringField(body, "public_key")
		f.pollAttempts = 0
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":               "01JFD000000000000000DEV001",
			"device_code":      "devcode-fixed-01",
			"user_code":        "ABCD-1234",
			"verification_url": "https://hugo.localtest.me/link?code=ABCD-1234",
			"kind":             firstStringField(body, "kind"),
			"name":             firstStringField(body, "name"),
		})
	})

	mux.HandleFunc("/api/v1/devices/link/poll", func(w http.ResponseWriter, r *http.Request) {
		f.recordIdem(r)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		pubB64 := firstStringField(body, "public_key")
		proofB64 := firstStringField(body, "proof")
		deviceCode := firstStringField(body, "device_code")
		pubBytes, err := base64.RawURLEncoding.DecodeString(pubB64)
		sigBytes, sigErr := base64.RawURLEncoding.DecodeString(proofB64)
		if err != nil || sigErr != nil || len(pubBytes) != ed25519.PublicKeySize || !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(deviceCode), sigBytes) {
			writeProblem(w, http.StatusUnauthorized, "invalid_proof", "Unauthorized", "invalid ed25519 signature")
			return
		}

		f.mu.Lock()
		f.verifiedDeviceKey = ed25519.PublicKey(pubBytes)
		f.pollAttempts++
		attempt := f.pollAttempts
		approveAfter := f.pollApproveAfter
		cb := f.onPollPending
		f.mu.Unlock()

		if attempt < approveAfter {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "authorization_pending"})
			if cb != nil {
				go cb()
			}
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":        "approved",
			"id":            "01JFD000000000000000DEV001",
			"device_id":     "01JFD000000000000000DEV001",
			"account_id":    "01JFA0000000000000000ACME1",
			"name":          "workstation",
			"kind":          "host",
			"access_token":  "secret-session-jwt-never-print-9911",
			"refresh_token": "secret-refresh-token-never-print-8822",
			"credential":    "secret-device-cred-never-print-7733",
		})
	})

	mux.HandleFunc("/api/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		f.recordIdem(r)
		f.mu.Lock()
		f.logoutCalled = true
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "revoked"})
	})

	return mux
}

func (f *fakeServer) checkAuth(w http.ResponseWriter, r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	f.mu.Lock()
	f.lastAuthHeader = auth
	expected := f.expectedBearer
	f.mu.Unlock()
	if expected != "" && auth != "Bearer "+expected {
		writeProblem(w, http.StatusUnauthorized, "unauthorized", "Unauthorized", "bearer token invalid for owner@acme.test: Bearer secret-leaked-tok")
		return false
	}
	return true
}

func (f *fakeServer) recordIdem(r *http.Request) {
	f.mu.Lock()
	f.lastIdempotencyKey = r.Header.Get("Idempotency-Key")
	f.mu.Unlock()
}

func (f *fakeServer) serveRunEvents(w http.ResponseWriter, runID string) {
	f.mu.Lock()
	mode := f.streamMode
	f.mu.Unlock()

	t0 := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	mkEnv := func(seq int64, ev gen.HugoEvent) []byte {
		raw, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
			Type:           ev.Type(),
			AccountID:      "01JFA0000000000000000ACME1",
			DeviceID:       "01JFD000000000000000DEV001",
			Seq:            seq,
			Fence:          4,
			At:             t0.Add(time.Duration(seq) * time.Second),
			BotID:          "01JFA0000000000000000ATLAS",
			ConversationID: "01JFC000000000000000CONV01",
			RunID:          runID,
		}, ev)
		if err != nil {
			f.t.Fatalf("EncodeEventEnvelope: %v", err)
		}
		return raw
	}

	var frames [][]byte
	switch mode {
	case "failed":
		frames = [][]byte{
			mkEnv(1, gen.RunStartedEvent{RunID: runID, Status: "running", Origin: "cli"}),
			mkEnv(2, gen.RunFailedEvent{RunID: runID, Status: "failed", ErrorCode: "provider_error", ErrorMessage: "upstream timeout with Authorization: Bearer topsecret123"}),
		}
	default:
		frames = [][]byte{
			mkEnv(1, gen.RunStartedEvent{RunID: runID, Status: "running", Origin: "cli"}),
			mkEnv(2, gen.RunDeltaEvent{RunID: runID, Status: "running", Kind: "text", Text: "Hello"}),
			mkEnv(3, gen.RunDeltaEvent{RunID: runID, Status: "running", Kind: "text", Text: " from"}),
			mkEnv(4, gen.RunDeltaEvent{RunID: runID, Status: "running", Kind: "text", Text: " Atlas!"}),
			mkEnv(5, gen.RunFinishedEvent{RunID: runID, Status: "finished", Usage: gen.EventRunUsage{InputTokens: 12, OutputTokens: 4}}),
		}
	}

	if mode == "ndjson" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		for _, frame := range frames {
			_, _ = w.Write(frame)
			_, _ = w.Write([]byte("\n"))
		}
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	for _, frame := range frames {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", frame)
	}
}

func writeProblem(w http.ResponseWriter, status int, code, title, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(gen.Problem{
		Type:   "https://hugo.localtest.me/problems/" + code,
		Title:  title,
		Status: status,
		Code:   code,
		Detail: &detail,
	})
}

func runCLI(t *testing.T, deps *Deps, args ...string) (string, string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if deps == nil {
		deps = &Deps{}
	}
	deps.Stdout = &stdout
	deps.Stderr = &stderr
	if deps.Options == nil {
		deps.Options = &Options{}
	}
	if deps.IdempotencyKeyFn == nil {
		deps.IdempotencyKeyFn = func() string { return "idem-fixed-001" }
	}
	if deps.HostnameFn == nil {
		deps.HostnameFn = func() string { return "workstation" }
	}

	root := &cobra.Command{
		Use:                "hugo",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
	}
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &UsageError{Msg: "invalid flag"}
	})
	root.PersistentFlags().StringVar(&deps.Options.Socket, "socket", "", "")
	root.PersistentFlags().StringVar(&deps.Options.Cloud, "cloud", "", "")
	root.PersistentFlags().BoolVar(&deps.Options.JSON, "json", false, "")
	root.PersistentFlags().StringVar(&deps.Options.Token, "token", "", "")
	root.PersistentFlags().StringVar(&deps.Options.DataDir, "data-dir", "", "")
	root.PersistentFlags().BoolVar(&deps.Options.Insecure, "insecure", false, "")
	root.AddCommand(
		NewVersionCommand(deps),
		NewLoginCommand(deps),
		NewLinkCommand(deps),
		NewLogoutCommand(deps),
		NewBotsCommand(deps),
		NewChatCommand(deps),
		NewRunsCommand(deps),
	)
	root.SetArgs(args)

	err := root.ExecuteContext(context.Background())
	if err == nil {
		return stdout.String(), stderr.String(), 0
	}
	var exitErr *ExitError
	if errors.As(err, &exitErr) {
		if exitErr.Msg != "" {
			_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", telemetry.ScrubString(exitErr.Msg, false))
		}
		return stdout.String(), stderr.String(), exitErr.Code
	}
	var usageErr *UsageError
	if errors.As(err, &usageErr) {
		_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", usageErr.Msg)
		return stdout.String(), stderr.String(), 2
	}
	_, _ = fmt.Fprintf(&stderr, "hugo: %s\n", telemetry.ScrubString(err.Error(), false))
	return stdout.String(), stderr.String(), 1
}

func assertGolden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *updateGolden {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("MkdirAll: %v", err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("WriteFile(%s): %v", path, err)
		}
		return
	}
	wantBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v (run with -update to generate)", path, err)
	}
	if string(wantBytes) != got {
		t.Fatalf("golden mismatch for %s:\n--- want ---\n%s--- got ---\n%s", name, string(wantBytes), got)
	}
}

func normalizeClientVersion(s string) string {
	s = strings.ReplaceAll(s, buildinfo.FullVersion(), "<CLIENT_VERSION>")
	s = strings.ReplaceAll(s, `"shortHash":"`+buildinfo.ShortHash()+`"`, `"shortHash":"<CLIENT_SHORT>"`)
	return s
}

func TestRUNCLI_AC1_BotsListSocketJSON(t *testing.T) {
	fs := newFakeServer(t)
	sockPath := fs.startSocket()

	secrets := fakes.NewMemorySecrets(map[string]string{
		InstallTokenSecretRef: fs.expectedBearer,
	})

	out, errOut, code := runCLI(t, &Deps{Secrets: secrets}, "--socket", sockPath, "bots", "list", "--json")
	if code != 0 {
		t.Fatalf("bots list --json exit = %d, want 0; stderr=%s", code, errOut)
	}
	if fs.lastAuthHeader != "Bearer "+fs.expectedBearer {
		t.Fatalf("Authorization header = %q, want Bearer install token", fs.lastAuthHeader)
	}

	var parsed struct {
		Items []gen.Bot `json:"items"`
	}
	if err := json.Unmarshal([]byte(out), &parsed); err != nil {
		t.Fatalf("decode bots list json: %v\nraw=%s", err, out)
	}
	if len(parsed.Items) != 4 {
		t.Fatalf("len(items) = %d, want 4 seeded bots", len(parsed.Items))
	}
	if derefString(parsed.Items[0].Name) != "atlas" {
		t.Fatalf("first bot = %q, want atlas", derefString(parsed.Items[0].Name))
	}
	assertGolden(t, "bots_list.json.golden", out)

	// Human table output matches golden as well.
	tableOut, tableErr, tableCode := runCLI(t, &Deps{Secrets: secrets}, "--socket", sockPath, "bots", "list")
	if tableCode != 0 {
		t.Fatalf("bots list table exit = %d, want 0; stderr=%s", tableCode, tableErr)
	}
	assertGolden(t, "bots_list.txt.golden", tableOut)
}

func TestRUNCLI_AC2_VersionDrift(t *testing.T) {
	t.Run("socket_drift_exits_0", func(t *testing.T) {
		fs := newFakeServer(t)
		fs.serverVersion = "9.9.9.999.abcdef123"
		fs.serverShortHash = "abcdef123"
		sockPath := fs.startSocket()

		out, errOut, code := runCLI(t, &Deps{}, "--socket", sockPath, "version")
		if code != 0 {
			t.Fatalf("version drift exit = %d, want 0; stderr=%s", code, errOut)
		}
		if !strings.Contains(out, buildinfo.FullVersion()) || !strings.Contains(out, "9.9.9.999.abcdef123") || !strings.Contains(out, "DRIFT") {
			t.Fatalf("stdout = %q, want client version, server version, and DRIFT", out)
		}
		assertGolden(t, "version_drift.txt.golden", normalizeClientVersion(out))
	})

	t.Run("cloud_fleet_drift_and_match", func(t *testing.T) {
		fs := newFakeServer(t)
		fs.serverVersion = "9.9.9.999.abcdef123"
		fs.serverShortHash = "abcdef123"
		fs.fleetAllMatch = false
		srv := fs.startHTTP()

		out, errOut, code := runCLI(t, &Deps{}, "--cloud", srv.URL, "version")
		if code != 0 {
			t.Fatalf("cloud version drift exit = %d, want 0; stderr=%s", code, errOut)
		}
		if !strings.Contains(out, buildinfo.FullVersion()) || !strings.Contains(out, "9.9.9.999.abcdef123") || !strings.Contains(out, "DRIFT") {
			t.Fatalf("cloud stdout = %q, want both versions and DRIFT", out)
		}

		jsonOut, jsonErr, jsonCode := runCLI(t, &Deps{}, "--cloud", srv.URL, "version", "--json")
		if jsonCode != 0 {
			t.Fatalf("cloud version --json exit = %d, want 0; stderr=%s", jsonCode, jsonErr)
		}
		assertGolden(t, "version_drift_cloud.json.golden", normalizeClientVersion(jsonOut))

		// Matching server version with full fleet parity reports MATCH.
		fs.mu.Lock()
		fs.serverVersion = buildinfo.FullVersion()
		fs.serverShortHash = buildinfo.ShortHash()
		fs.fleetAllMatch = true
		fs.mu.Unlock()

		matchOut, matchErr, matchCode := runCLI(t, &Deps{}, "--cloud", srv.URL, "version")
		if matchCode != 0 {
			t.Fatalf("cloud version match exit = %d, want 0; stderr=%s", matchCode, matchErr)
		}
		if !strings.Contains(matchOut, "MATCH") || strings.Contains(matchOut, "DRIFT") {
			t.Fatalf("match stdout = %q, want MATCH without DRIFT", matchOut)
		}
	})
}

func TestRUNCLI_AC3_CoreCommandsGolden(t *testing.T) {
	t.Run("bots_create_and_show", func(t *testing.T) {
		fs := newFakeServer(t)
		srv := fs.startHTTP()
		secrets := fakes.NewMemorySecrets(map[string]string{
			SessionTokenSecretRef: fs.expectedBearer,
		})

		createOut, errOut, code := runCLI(t, &Deps{Secrets: secrets},
			"--cloud", srv.URL, "bots", "create",
			"--name", "nova",
			"--placement", "host",
			"--approval-mode", "ask",
			"--instructions", "Assist with deploys",
		)
		if code != 0 {
			t.Fatalf("bots create exit = %d, want 0; stderr=%s", code, errOut)
		}
		if fs.lastIdempotencyKey != "idem-fixed-001" {
			t.Fatalf("Idempotency-Key = %q, want idem-fixed-001", fs.lastIdempotencyKey)
		}
		assertGolden(t, "bots_create.txt.golden", createOut)

		// Show by friendly slug resolves via ListBots -> GetBot.
		showOut, showErr, showCode := runCLI(t, &Deps{Secrets: secrets}, "--cloud", srv.URL, "bots", "show", "atlas")
		if showCode != 0 {
			t.Fatalf("bots show atlas exit = %d, want 0; stderr=%s", showCode, showErr)
		}
		assertGolden(t, "bots_show.txt.golden", showOut)

		showJSON, _, showJSONCode := runCLI(t, &Deps{Secrets: secrets}, "--cloud", srv.URL, "bots", "show", "01JFA0000000000000000ATLAS", "--json")
		if showJSONCode != 0 {
			t.Fatalf("bots show --json exit = %d, want 0", showJSONCode)
		}
		assertGolden(t, "bots_show.json.golden", showJSON)
	})

	t.Run("chat_streaming_sse_and_ndjson", func(t *testing.T) {
		fs := newFakeServer(t)
		sockPath := fs.startSocket()
		secrets := fakes.NewMemorySecrets(map[string]string{
			InstallTokenSecretRef: fs.expectedBearer,
		})

		out, errOut, code := runCLI(t, &Deps{Secrets: secrets}, "--socket", sockPath, "chat", "atlas", "hello")
		if code != 0 {
			t.Fatalf("chat sse exit = %d, want 0; stderr=%s", code, errOut)
		}
		assertGolden(t, "chat_stream.txt.golden", out)

		// --json emits deterministic NDJSON envelopes.
		jsonOut, jsonErr, jsonCode := runCLI(t, &Deps{Secrets: secrets}, "--socket", sockPath, "chat", "atlas", "hello", "--json")
		if jsonCode != 0 {
			t.Fatalf("chat --json exit = %d, want 0; stderr=%s", jsonCode, jsonErr)
		}
		assertGolden(t, "chat_stream.ndjson.golden", jsonOut)

		// NDJSON stream transport produces identical plain text output.
		fs.mu.Lock()
		fs.streamMode = "ndjson"
		fs.mu.Unlock()
		ndOut, ndErr, ndCode := runCLI(t, &Deps{Secrets: secrets}, "--socket", sockPath, "chat", "atlas", "hello")
		if ndCode != 0 {
			t.Fatalf("chat ndjson exit = %d, want 0; stderr=%s", ndCode, ndErr)
		}
		if ndOut != out {
			t.Fatalf("ndjson output = %q, want %q", ndOut, out)
		}

		// Failed run exits 1 and scrubs secret tokens from error message.
		fs.mu.Lock()
		fs.streamMode = "failed"
		fs.mu.Unlock()
		_, failErr, failCode := runCLI(t, &Deps{Secrets: secrets}, "--socket", sockPath, "chat", "atlas", "hello")
		if failCode != 1 {
			t.Fatalf("failed chat exit = %d, want 1", failCode)
		}
		if strings.Contains(failErr, "topsecret123") {
			t.Fatalf("stderr leaked bearer secret: %q", failErr)
		}

		// Queued offline 202 exits 0 cleanly.
		fs.mu.Lock()
		fs.streamMode = "queued"
		fs.mu.Unlock()
		qOut, qErr, qCode := runCLI(t, &Deps{Secrets: secrets}, "--socket", sockPath, "chat", "atlas", "hello")
		if qCode != 0 {
			t.Fatalf("queued chat exit = %d, want 0; stderr=%s", qCode, qErr)
		}
		if !strings.Contains(qOut, "Message queued") {
			t.Fatalf("queued output = %q, want Message queued", qOut)
		}
	})

	t.Run("runs_show_and_cancel", func(t *testing.T) {
		fs := newFakeServer(t)
		srv := fs.startHTTP()
		secrets := fakes.NewMemorySecrets(map[string]string{
			SessionTokenSecretRef: fs.expectedBearer,
		})

		showOut, showErr, showCode := runCLI(t, &Deps{Secrets: secrets}, "--cloud", srv.URL, "runs", "show", "01JFR0000000000000000RUN01")
		if showCode != 0 {
			t.Fatalf("runs show exit = %d, want 0; stderr=%s", showCode, showErr)
		}
		assertGolden(t, "runs_show.txt.golden", showOut)

		cancelOut, cancelErr, cancelCode := runCLI(t, &Deps{Secrets: secrets},
			"--cloud", srv.URL, "runs", "cancel", "01JFR0000000000000000RUN01", "--reason", "operator stop",
		)
		if cancelCode != 0 {
			t.Fatalf("runs cancel exit = %d, want 0; stderr=%s", cancelCode, cancelErr)
		}
		if fs.lastIdempotencyKey != "idem-fixed-001" {
			t.Fatalf("cancel Idempotency-Key = %q, want idem-fixed-001", fs.lastIdempotencyKey)
		}
		assertGolden(t, "runs_cancel.txt.golden", cancelOut)
	})

	t.Run("auth_login_link_logout_with_fakes", func(t *testing.T) {
		fs := newFakeServer(t)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC))
		fs.onPollPending = func() {
			time.Sleep(5 * time.Millisecond)
			clk.Advance(3 * time.Second)
		}
		srv := fs.startHTTP()

		secrets := fakes.NewMemorySecrets()
		var openedURLs []string
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugo", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		deps := &Deps{
			Secrets: secrets,
			Clock:   clk,
			Logger:  logger,
			BrowserOpener: func(_ context.Context, rawURL string) error {
				openedURLs = append(openedURLs, rawURL)
				return nil
			},
		}

		// 1. hugo login (device-code browser flow)
		loginOut, loginErr, loginCode := runCLI(t, deps, "--cloud", srv.URL, "login", "--poll-interval", "2s", "--json")
		if loginCode != 0 {
			t.Fatalf("login exit = %d, want 0; stderr=%s", loginCode, loginErr)
		}
		if len(openedURLs) != 1 || !strings.Contains(openedURLs[0], "ABCD-1234") {
			t.Fatalf("openedURLs = %v, want verification URL with ABCD-1234", openedURLs)
		}
		if !strings.Contains(loginErr, "ABCD-1234") {
			t.Fatalf("login stderr = %q, want user code prompt", loginErr)
		}
		// Never leak token or refresh token to stdout, stderr, or structured logs.
		for _, leaked := range []string{"secret-session-jwt-never-print-9911", "secret-refresh-token-never-print-8822"} {
			if strings.Contains(loginOut, leaked) || strings.Contains(loginErr, leaked) || strings.Contains(logBuf.String(), leaked) {
				t.Fatalf("secret %q leaked during login", leaked)
			}
		}
		storedTok, err := secrets.Get(context.Background(), SessionTokenSecretRef)
		if err != nil || storedTok != "secret-session-jwt-never-print-9911" {
			t.Fatalf("stored session token = %q, err=%v", storedTok, err)
		}
		assertGolden(t, "login.json.golden", strings.ReplaceAll(loginOut, srv.URL, "<CLOUD_URL>"))

		// 2. hugo link (Ed25519 device keygen + signed proof)
		linkOut, linkErr, linkCode := runCLI(t, deps, "--cloud", srv.URL, "link", "--name", "workstation", "--no-browser", "--poll-interval", "2s")
		if linkCode != 0 {
			t.Fatalf("link exit = %d, want 0; stderr=%s", linkCode, linkErr)
		}
		if len(fs.verifiedDeviceKey) != ed25519.PublicKeySize {
			t.Fatalf("fake server did not verify Ed25519 proof on device link")
		}
		storedKey, err := secrets.Get(context.Background(), DevicePrivateKeySecretRef)
		if err != nil || storedKey == "" {
			t.Fatalf("device private key not stored: err=%v", err)
		}
		storedCred, err := secrets.Get(context.Background(), DeviceCredentialSecretRef)
		if err != nil || storedCred != "secret-device-cred-never-print-7733" {
			t.Fatalf("device credential = %q, err=%v", storedCred, err)
		}
		for _, leaked := range []string{storedKey, storedCred} {
			if strings.Contains(linkOut, leaked) || strings.Contains(linkErr, leaked) || strings.Contains(logBuf.String(), leaked) {
				t.Fatalf("device secret leaked during link")
			}
		}
		assertGolden(t, "link.txt.golden", linkOut)

		// 3. hugo logout (revokes remote session & clears local session secret)
		fs.mu.Lock()
		fs.expectedBearer = "secret-session-jwt-never-print-9911"
		fs.mu.Unlock()
		logoutOut, logoutErr, logoutCode := runCLI(t, deps, "--cloud", srv.URL, "logout")
		if logoutCode != 0 {
			t.Fatalf("logout exit = %d, want 0; stderr=%s", logoutCode, logoutErr)
		}
		if !fs.logoutCalled {
			t.Fatalf("expected POST /api/v1/auth/logout to be called")
		}
		if _, ok := deps.getSecret(context.Background(), SessionTokenSecretRef); ok {
			t.Fatalf("session token still active after logout")
		}
		assertGolden(t, "logout.txt.golden", logoutOut)

		// 4. Verify structured telemetry log emitted run.run_cli with required fields.
		var foundEvent bool
		for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid telemetry JSON log line %q: %v", line, err)
			}
			if rec["msg"] == "run.run_cli" && rec["outcome"] == "login_ok" {
				foundEvent = true
				for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
					if _, ok := rec[field]; !ok {
						t.Fatalf("telemetry log missing required field %q: %v", field, rec)
					}
				}
			}
		}
		if !foundEvent {
			t.Fatalf("expected run.run_cli login_ok telemetry record in %s", logBuf.String())
		}
	})

	t.Run("security_error_hygiene_and_local_keychain", func(t *testing.T) {
		fs := newFakeServer(t)
		srv := fs.startHTTP()

		// Mutually exclusive --socket and --cloud -> exit 2.
		_, errOut, code := runCLI(t, &Deps{}, "--socket", "/tmp/a.sock", "--cloud", srv.URL, "version")
		if code != 2 {
			t.Fatalf("both --socket and --cloud exit = %d, want 2", code)
		}
		if !strings.Contains(errOut, "cannot specify both") {
			t.Fatalf("stderr = %q, want mutual exclusion message", errOut)
		}

		// Embedded URL credentials rejected without echoing secret.
		const credSentinel = "super_secret_cloud_pass_42"
		_, errOut, code = runCLI(t, &Deps{}, "--cloud", "https://user:"+credSentinel+"@hugo.localtest.me", "version")
		if code != 2 {
			t.Fatalf("embedded creds exit = %d, want 2", code)
		}
		if strings.Contains(errOut, credSentinel) {
			t.Fatalf("stderr echoed embedded credential: %q", errOut)
		}

		// 401 auth refusal scrubs email and bearer token from problem detail.
		_, errOut, code = runCLI(t, &Deps{}, "--cloud", srv.URL, "--token", "wrong-token", "bots", "list")
		if code != 1 {
			t.Fatalf("401 bots list exit = %d, want 1", code)
		}
		if strings.Contains(errOut, "owner@acme.test") || strings.Contains(errOut, "secret-leaked-tok") {
			t.Fatalf("401 stderr leaked email or bearer token: %q", errOut)
		}

		// localKeychainStore persists 0600 files and Delete removes them cleanly.
		ks := &localKeychainStore{dir: filepath.Join(t.TempDir(), "keychain")}
		if err := ks.Put(context.Background(), SessionTokenSecretRef, "tok-abc"); err != nil {
			t.Fatalf("localKeychainStore.Put: %v", err)
		}
		got, err := ks.Get(context.Background(), SessionTokenSecretRef)
		if err != nil || got != "tok-abc" {
			t.Fatalf("localKeychainStore.Get = %q, err=%v", got, err)
		}
		if err := ks.Delete(context.Background(), SessionTokenSecretRef); err != nil {
			t.Fatalf("localKeychainStore.Delete: %v", err)
		}
		if _, err := ks.Get(context.Background(), SessionTokenSecretRef); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("after Delete, Get err = %v, want ErrNotFound", err)
		}
	})
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func int64Ptr(n int64) *int64 { return &n }
