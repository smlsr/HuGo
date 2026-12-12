// Tests for BOX-CHROME (hugo-boxd service: Chrome per bot profile over CDP).
package chrome_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/box/chrome"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	compfake "github.com/hugo-ai/hugo/pkg/ports/computer/fake"
)

const helperChromeEnv = "HUGO_BOX_CHROME_HELPER"

// TestHelperChromeProcess is an OS subprocess speaking Chromium's exact
// `--remote-debugging-pipe` protocol (NUL-delimited JSON on fd 3 read / fd 4 write).
// It runs only when HUGO_BOX_CHROME_HELPER=1 is set by helperCommandFactory.
func TestHelperChromeProcess(t *testing.T) {
	if os.Getenv(helperChromeEnv) != "1" {
		return
	}

	var userDataDir string
	hasPipeFlag := false
	for _, arg := range os.Args {
		if arg == "--remote-debugging-pipe" {
			hasPipeFlag = true
		}
		if strings.HasPrefix(arg, "--user-data-dir=") {
			userDataDir = strings.TrimPrefix(arg, "--user-data-dir=")
		}
	}
	if !hasPipeFlag || userDataDir == "" {
		_, _ = fmt.Fprintf(os.Stderr, "missing required flags: pipe=%v user-data-dir=%q\n", hasPipeFlag, userDataDir)
		os.Exit(2)
	}

	// Simulate Chromium's SingletonLock and persistent profile directory files.
	_ = os.MkdirAll(userDataDir, 0o700)
	_ = os.WriteFile(filepath.Join(userDataDir, "SingletonLock"), []byte(fmt.Sprintf("%d", os.Getpid())), 0o600)
	_ = os.WriteFile(filepath.Join(userDataDir, "Local State"), []byte(fmt.Sprintf(`{"pid":%d}`, os.Getpid())), 0o600)

	inPipe := os.NewFile(3, "cdp-in")
	outPipe := os.NewFile(4, "cdp-out")
	defer func() {
		_ = inPipe.Close()
		_ = outPipe.Close()
	}()

	var writeMu sync.Mutex
	writeFrame := func(v any) error {
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		raw = append(raw, 0)
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = outPipe.Write(raw)
		return err
	}

	pid := os.Getpid()
	currentURL := "about:blank"
	br := bufio.NewReaderSize(inPipe, 64*1024)

	for {
		line, err := br.ReadBytes(0)
		if err != nil {
			os.Exit(0)
		}
		if len(line) > 0 && line[len(line)-1] == 0 {
			line = line[:len(line)-1]
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}

		var req struct {
			ID        json.RawMessage `json:"id"`
			Method    string          `json:"method"`
			Params    json.RawMessage `json:"params"`
			SessionID string          `json:"sessionId"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}

		var result any
		var eventToEmit map[string]any

		switch req.Method {
		case "Browser.getVersion":
			result = map[string]any{
				"protocolVersion": "1.3",
				"product":         fmt.Sprintf("HelperChrome/%d", pid),
				"userDataDir":     userDataDir,
				"pid":             pid,
			}
		case "Target.createTarget":
			var p struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.URL != "" {
				currentURL = p.URL
			}
			result = map[string]any{
				"targetId": fmt.Sprintf("target-%d", pid),
			}
		case "Target.attachToTarget":
			result = map[string]any{
				"sessionId": fmt.Sprintf("session-%d", pid),
			}
		case "Page.navigate":
			var p struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(req.Params, &p)
			currentURL = p.URL
			result = map[string]any{
				"frameId": fmt.Sprintf("frame-%d", pid),
			}
			eventToEmit = map[string]any{
				"method":    "Page.loadEventFired",
				"sessionId": req.SessionID,
				"params": map[string]any{
					"url":         currentURL,
					"pid":         pid,
					"userDataDir": userDataDir,
				},
			}
		case "Runtime.evaluate":
			result = map[string]any{
				"result": map[string]any{
					"type":  "string",
					"value": fmt.Sprintf("pid=%d|dir=%s|url=%s", pid, userDataDir, currentURL),
				},
			}
		default:
			result = map[string]any{"ok": true}
		}

		resp := map[string]any{
			"id":     req.ID,
			"result": result,
		}
		if req.SessionID != "" {
			resp["sessionId"] = req.SessionID
		}
		if err := writeFrame(resp); err != nil {
			os.Exit(0)
		}
		if eventToEmit != nil {
			_ = writeFrame(eventToEmit)
		}
	}
}

func helperCommandFactory(t *testing.T) chrome.ProcessCommandFunc {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	return func(_ context.Context, _ string, args []string) (*exec.Cmd, error) {
		cmdArgs := append([]string{"-test.run=^TestHelperChromeProcess$", "--"}, args...)
		cmd := exec.Command(exe, cmdArgs...)
		cmd.Env = append(os.Environ(), helperChromeEnv+"=1")
		return cmd, nil
	}
}

type recordingBus struct {
	mu       sync.Mutex
	messages []ports.BusMessage
}

func (b *recordingBus) Publish(_ context.Context, topic string, payload []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = append(b.messages, ports.BusMessage{
		Topic:       topic,
		Payload:     append([]byte(nil), payload...),
		PublishedAt: time.Now().UTC(),
	})
	return nil
}

func (b *recordingBus) Subscribe(_ context.Context, _ string) (ports.Subscription, error) {
	return nil, errors.New("not implemented")
}

func (b *recordingBus) snapshot() []ports.BusMessage {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]ports.BusMessage, len(b.messages))
	copy(out, b.messages)
	return out
}

func wsCDPCommand(t *testing.T, ctx context.Context, ws *websocket.Conn, id int, method string, params any, sessionID string) map[string]any {
	t.Helper()
	msg := map[string]any{
		"id":     id,
		"method": method,
	}
	if params != nil {
		msg["params"] = params
	}
	if sessionID != "" {
		msg["sessionId"] = sessionID
	}
	encoded, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal cdp command: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, encoded); err != nil {
		t.Fatalf("ws write %s: %v", method, err)
	}
	for {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("ws read response for %s: %v", method, err)
		}
		var env map[string]any
		if err := json.Unmarshal(data, &env); err != nil {
			t.Fatalf("unmarshal cdp message: %v", err)
		}
		rawID, hasID := env["id"]
		if !hasID {
			// Skip async CDP events while waiting for our matching command id.
			continue
		}
		if num, ok := rawID.(float64); ok && int(num) == id {
			if errObj, hasErr := env["error"]; hasErr && errObj != nil {
				t.Fatalf("cdp %s returned error: %v", method, errObj)
			}
			return env
		}
	}
}

// TestAC1_TwoBotsSeparateChromeProcessesAndProfiles covers BOX-CHROME AC-1:
// Given two bots, when both open a page, then they run separate Chrome processes
// with separate profile directories.
func TestAC1_TwoBotsSeparateChromeProcessesAndProfiles(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	homeDir := t.TempDir()
	mgr, err := chrome.NewManager(chrome.Config{
		HomeDir:        homeDir,
		ComputerID:     "comp-ac1",
		AccountID:      "acct-acme",
		CommandFactory: helperCommandFactory(t),
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	atlas, err := mgr.Ensure(ctx, ports.BrowserEnsureRequest{BotID: "atlas", Headless: true})
	if err != nil {
		t.Fatalf("Ensure(atlas): %v", err)
	}
	scout, err := mgr.Ensure(ctx, ports.BrowserEnsureRequest{BotID: "scout", Headless: true})
	if err != nil {
		t.Fatalf("Ensure(scout): %v", err)
	}

	if atlas.PID <= 0 || scout.PID <= 0 {
		t.Fatalf("expected positive PIDs, got atlas=%d scout=%d", atlas.PID, scout.PID)
	}
	if atlas.PID == scout.PID {
		t.Fatalf("two bots must run separate Chrome processes, both got PID %d", atlas.PID)
	}
	if atlas.ProfileDir == "" || scout.ProfileDir == "" {
		t.Fatalf("expected non-empty profile dirs: atlas=%q scout=%q", atlas.ProfileDir, scout.ProfileDir)
	}
	if atlas.ProfileDir == scout.ProfileDir {
		t.Fatalf("two bots must use separate profile directories, both got %q", atlas.ProfileDir)
	}
	if atlas.CDPEndpoint == scout.CDPEndpoint {
		t.Fatalf("two bots must expose separate proxied CDP endpoints")
	}
	if !atlas.Alive || !scout.Alive {
		t.Fatalf("both browsers must be alive: atlas=%v scout=%v", atlas.Alive, scout.Alive)
	}

	// Verify 0700 isolation on profile directories.
	if runtime.GOOS != "windows" {
		for name, dir := range map[string]string{"atlas": atlas.ProfileDir, "scout": scout.ProfileDir} {
			st, err := os.Stat(dir)
			if err != nil {
				t.Fatalf("stat %s profile dir: %v", name, err)
			}
			if perm := st.Mode().Perm(); perm != 0o700 {
				t.Fatalf("%s profile dir permissions = %o, want 0700", name, perm)
			}
		}
	}

	// Both bots open a page over their proxied WebSocket CDP endpoints.
	wsAtlas, _, err := websocket.Dial(ctx, atlas.CDPEndpoint, nil)
	if err != nil {
		t.Fatalf("dial atlas CDP proxy: %v", err)
	}
	defer func() { _ = wsAtlas.Close(websocket.StatusNormalClosure, "") }()

	wsScout, _, err := websocket.Dial(ctx, scout.CDPEndpoint, nil)
	if err != nil {
		t.Fatalf("dial scout CDP proxy: %v", err)
	}
	defer func() { _ = wsScout.Close(websocket.StatusNormalClosure, "") }()

	_ = wsCDPCommand(t, ctx, wsAtlas, 10, "Page.navigate", map[string]any{"url": "https://atlas.acme.test/page"}, "")
	_ = wsCDPCommand(t, ctx, wsScout, 10, "Page.navigate", map[string]any{"url": "https://scout.acme.test/page"}, "")

	evalAtlas := wsCDPCommand(t, ctx, wsAtlas, 11, "Runtime.evaluate", map[string]any{"expression": "location.href"}, "")
	evalScout := wsCDPCommand(t, ctx, wsScout, 11, "Runtime.evaluate", map[string]any{"expression": "location.href"}, "")

	atlasVal := evalAtlas["result"].(map[string]any)["result"].(map[string]any)["value"].(string)
	scoutVal := evalScout["result"].(map[string]any)["result"].(map[string]any)["value"].(string)

	if !strings.Contains(atlasVal, fmt.Sprintf("pid=%d", atlas.PID)) || !strings.Contains(atlasVal, atlas.ProfileDir) || !strings.Contains(atlasVal, "atlas.acme.test") {
		t.Fatalf("atlas CDP session routed to unexpected browser: %q", atlasVal)
	}
	if !strings.Contains(scoutVal, fmt.Sprintf("pid=%d", scout.PID)) || !strings.Contains(scoutVal, scout.ProfileDir) || !strings.Contains(scoutVal, "scout.acme.test") {
		t.Fatalf("scout CDP session routed to unexpected browser: %q", scoutVal)
	}

	// When a real Chromium/Chrome binary is available (computer image / Linux CI),
	// also prove two real Chromium processes open distinct pages over --remote-debugging-pipe.
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("real_chromium", func(t *testing.T) {
			realCtx, realCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer realCancel()

			realMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    t.TempDir(),
				ComputerID: "comp-ac1-real",
				ChromeBin:  chromeBin,
			})
			if err != nil {
				t.Fatalf("NewManager(real): %v", err)
			}
			defer func() { _ = realMgr.Close() }()

			b1, err := realMgr.Ensure(realCtx, ports.BrowserEnsureRequest{BotID: "atlas", Headless: true})
			if err != nil {
				t.Fatalf("Ensure(real atlas): %v", err)
			}
			b2, err := realMgr.Ensure(realCtx, ports.BrowserEnsureRequest{BotID: "scout", Headless: true})
			if err != nil {
				t.Fatalf("Ensure(real scout): %v", err)
			}
			if b1.PID == b2.PID || b1.ProfileDir == b2.ProfileDir {
				t.Fatalf("real Chromium instances must have distinct PIDs and profile dirs: b1=%+v b2=%+v", b1, b2)
			}

			openRealPage := func(endpoint, title string) string {
				ws, _, dialErr := websocket.Dial(realCtx, endpoint, nil)
				if dialErr != nil {
					t.Fatalf("dial real CDP proxy: %v", dialErr)
				}
				defer func() { _ = ws.Close(websocket.StatusNormalClosure, "") }()

				url := "data:text/html,<title>" + title + "</title><h1>" + title + "</h1>"
				created := wsCDPCommand(t, realCtx, ws, 1, "Target.createTarget", map[string]any{"url": url}, "")
				targetID := created["result"].(map[string]any)["targetId"].(string)
				attached := wsCDPCommand(t, realCtx, ws, 2, "Target.attachToTarget", map[string]any{"targetId": targetID, "flatten": true}, "")
				sessionID := attached["result"].(map[string]any)["sessionId"].(string)

				// Poll document.title briefly for the data URL to commit.
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					eval := wsCDPCommand(t, realCtx, ws, 3, "Runtime.evaluate", map[string]any{
						"expression":    "document.title",
						"returnByValue": true,
					}, sessionID)
					if res, ok := eval["result"].(map[string]any); ok {
						if inner, ok := res["result"].(map[string]any); ok {
							if v, ok := inner["value"].(string); ok && v == title {
								return v
							}
						}
					}
					time.Sleep(50 * time.Millisecond)
				}
				t.Fatalf("real Chromium page did not load title %q", title)
				return ""
			}

			if got := openRealPage(b1.CDPEndpoint, "ATLAS-PAGE-OK"); got != "ATLAS-PAGE-OK" {
				t.Fatalf("bot 1 title = %q, want ATLAS-PAGE-OK", got)
			}
			if got := openRealPage(b2.CDPEndpoint, "SCOUT-PAGE-OK"); got != "SCOUT-PAGE-OK" {
				t.Fatalf("bot 2 title = %q, want SCOUT-PAGE-OK", got)
			}
		})
	}
}

// TestAC2_SIGSTOPThreeLivenessFailuresRestartAndThrottle covers BOX-CHROME AC-2:
// Given Chrome is SIGSTOPped, when three liveness checks fail, then it is killed
// and restarted on the same profile and `computer.browser_restarted` is emitted;
// a second hang inside 10 minutes fails the screen instead.
func TestAC2_SIGSTOPThreeLivenessFailuresRestartAndThrottle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Fatal("SIGSTOP test requires a Unix platform")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	clk := compfake.NewClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	bus := &recordingBus{}

	var (
		mu             sync.Mutex
		restartEvents  []chrome.BrowserRestartedEvent
		screenFailures []chrome.ScreenFailedEvent
	)

	mgr, err := chrome.NewManager(chrome.Config{
		HomeDir:                  t.TempDir(),
		ComputerID:               "comp-ac2",
		AccountID:                "acct-acme",
		DeviceID:                 "dev-comp-1",
		LivenessTimeout:          120 * time.Millisecond,
		LivenessFailureThreshold: 3,
		RestartThrottle:          10 * time.Minute,
		Clock:                    clk,
		Bus:                      bus,
		CommandFactory:           helperCommandFactory(t),
		OnBrowserRestarted: func(_ context.Context, ev chrome.BrowserRestartedEvent) {
			mu.Lock()
			restartEvents = append(restartEvents, ev)
			mu.Unlock()
		},
		OnScreenFailed: func(_ context.Context, ev chrome.ScreenFailedEvent) {
			mu.Lock()
			screenFailures = append(screenFailures, ev)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	// 1. Start browser for atlas and persist a profile marker file inside its profile dir.
	initial, err := mgr.Ensure(ctx, ports.BrowserEnsureRequest{BotID: "atlas", Headless: true})
	if err != nil {
		t.Fatalf("Ensure(initial): %v", err)
	}
	markerPath := filepath.Join(initial.ProfileDir, "cookies-marker.txt")
	if err := os.WriteFile(markerPath, []byte("session-cookie-persisted"), 0o600); err != nil {
		t.Fatalf("write profile marker: %v", err)
	}

	// 2. SIGSTOP Chrome to simulate a hung browser process.
	if err := syscall.Kill(initial.PID, syscall.SIGSTOP); err != nil {
		t.Fatalf("SIGSTOP initial PID %d: %v", initial.PID, err)
	}

	// 3. First two liveness checks fail without restarting yet.
	for attempt := 1; attempt <= 2; attempt++ {
		start := time.Now()
		_, err := mgr.CheckLiveness(ctx, "atlas")
		elapsed := time.Since(start)
		if !errors.Is(err, chrome.ErrLivenessFailed) {
			t.Fatalf("liveness check %d error = %v, want ErrLivenessFailed", attempt, err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("liveness check %d exceeded 2s bound: %v", attempt, elapsed)
		}
		if msgs := bus.snapshot(); len(msgs) != 0 {
			t.Fatalf("browser restarted prematurely after %d failure(s)", attempt)
		}
	}

	// 4. Third consecutive liveness failure kills and restarts Chrome on the exact same profile.
	restarted, err := mgr.CheckLiveness(ctx, "atlas")
	if err != nil {
		t.Fatalf("3rd liveness check should recover by restarting, got error: %v", err)
	}
	if restarted.PID == initial.PID || restarted.PID <= 0 {
		t.Fatalf("expected new PID after restart, old=%d new=%d", initial.PID, restarted.PID)
	}
	if restarted.ProfileDir != initial.ProfileDir {
		t.Fatalf("restarted profile dir changed: got %q, want %q", restarted.ProfileDir, initial.ProfileDir)
	}
	if !restarted.Alive || restarted.RestartCount != 1 {
		t.Fatalf("unexpected restarted session info: %+v", restarted)
	}
	// Profile state must survive the restart untouched.
	markerData, err := os.ReadFile(markerPath)
	if err != nil || string(markerData) != "session-cookie-persisted" {
		t.Fatalf("persistent profile data lost across restart: data=%q err=%v", string(markerData), err)
	}

	// Verify canonical AsyncAPI `computer.browser_restarted` event emitted to ports.Bus.
	msgs := bus.snapshot()
	if len(msgs) != 1 {
		t.Fatalf("bus messages = %d, want 1 computer.browser_restarted event", len(msgs))
	}
	if msgs[0].Topic != string(gen.EventTypeComputerBrowserRestarted) {
		t.Fatalf("bus topic = %q, want %q", msgs[0].Topic, gen.EventTypeComputerBrowserRestarted)
	}
	env, decoded, err := gen.DecodeEventEnvelope(msgs[0].Payload)
	if err != nil {
		t.Fatalf("DecodeEventEnvelope: %v", err)
	}
	if env.Type != string(gen.EventTypeComputerBrowserRestarted) || env.BotID != "atlas" || env.AccountID != "acct-acme" {
		t.Fatalf("unexpected event envelope: %+v", env)
	}
	ev, ok := decoded.(*gen.ComputerBrowserRestartedEvent)
	if !ok {
		t.Fatalf("decoded event type = %T, want *gen.ComputerBrowserRestartedEvent", decoded)
	}
	if ev.ComputerID != "comp-ac2" || ev.State != string(ports.StateRunning) || ev.Reason != "liveness_failed" || ev.RestartCount == nil || *ev.RestartCount != 1 {
		t.Fatalf("unexpected ComputerBrowserRestartedEvent payload: %+v", ev)
	}

	mu.Lock()
	if len(restartEvents) != 1 || restartEvents[0].OldPID != initial.PID || restartEvents[0].NewPID != restarted.PID {
		mu.Unlock()
		t.Fatalf("unexpected OnBrowserRestarted callback events: %+v", restartEvents)
	}
	mu.Unlock()

	// 5. Advance 3 minutes (< 10-minute throttle window) and SIGSTOP the restarted Chrome.
	clk.Advance(3 * time.Minute)
	if err := syscall.Kill(restarted.PID, syscall.SIGSTOP); err != nil {
		t.Fatalf("SIGSTOP restarted PID %d: %v", restarted.PID, err)
	}

	for attempt := 1; attempt <= 2; attempt++ {
		_, err := mgr.CheckLiveness(ctx, "atlas")
		if !errors.Is(err, chrome.ErrLivenessFailed) {
			t.Fatalf("second hang check %d error = %v, want ErrLivenessFailed", attempt, err)
		}
	}

	// 6. Third liveness failure inside 10 minutes must fail the screen instead of restarting.
	_, err = mgr.CheckLiveness(ctx, "atlas")
	if !errors.Is(err, chrome.ErrScreenFailed) || !errors.Is(err, chrome.ErrRestartThrottled) {
		t.Fatalf("second hang inside 10m error = %v, want ErrScreenFailed + ErrRestartThrottled", err)
	}
	failed, reason := mgr.ScreenFailed("atlas")
	if !failed || reason == "" {
		t.Fatalf("ScreenFailed(atlas) = (%v, %q), want (true, non-empty)", failed, reason)
	}

	// Must NOT emit a second computer.browser_restarted event.
	if got := len(bus.snapshot()); got != 1 {
		t.Fatalf("second hang inside 10m must not emit another restart event; got %d events", got)
	}
	mu.Lock()
	if len(screenFailures) != 1 || screenFailures[0].BotID != "atlas" {
		mu.Unlock()
		t.Fatalf("expected 1 OnScreenFailed callback for atlas, got %+v", screenFailures)
	}
	mu.Unlock()

	// Subsequent Ensure inside the 10-minute window must NOT bypass the throttle.
	if _, err := mgr.Ensure(ctx, ports.BrowserEnsureRequest{BotID: "atlas", Headless: true}); !errors.Is(err, chrome.ErrScreenFailed) {
		t.Fatalf("Ensure during throttled screen failure error = %v, want ErrScreenFailed", err)
	}

	// Explicit Restart inside the 10-minute window reports Throttled: true without restarting.
	rr, err := mgr.Restart(ctx, ports.BrowserRestartRequest{BotID: "atlas", Reason: "manual_retry"})
	if err != nil {
		t.Fatalf("Restart during throttle returned unexpected error: %v", err)
	}
	if rr.Restarted || !rr.Throttled {
		t.Fatalf("Restart during throttle = %+v, want Restarted=false Throttled=true", rr)
	}

	// 7. After the 10-minute window expires, Ensure recovers on the exact same persistent profile.
	clk.Advance(8 * time.Minute) // total 11 minutes since first restart
	recovered, err := mgr.Ensure(ctx, ports.BrowserEnsureRequest{BotID: "atlas", Headless: true})
	if err != nil {
		t.Fatalf("Ensure after 10m throttle window error = %v", err)
	}
	if !recovered.Alive || recovered.ProfileDir != initial.ProfileDir || recovered.PID == restarted.PID {
		t.Fatalf("unexpected recovered session after throttle window: %+v", recovered)
	}
	if failedAfter, _ := mgr.ScreenFailed("atlas"); failedAfter {
		t.Fatalf("expected ScreenFailed(atlas) to clear after post-throttle recovery")
	}
	markerData, err = os.ReadFile(markerPath)
	if err != nil || string(markerData) != "session-cookie-persisted" {
		t.Fatalf("persistent profile data lost after recovery: data=%q err=%v", string(markerData), err)
	}

	// When real Chromium/Chrome is available, also verify SIGSTOP + 3-strike restart on real Chromium.
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("real_chromium_sigstop", func(t *testing.T) {
			realCtx, realCancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer realCancel()

			realClk := compfake.NewClock(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC))
			realBus := &recordingBus{}
			realMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:                  t.TempDir(),
				ComputerID:               "comp-ac2-real",
				ChromeBin:                chromeBin,
				LivenessTimeout:          250 * time.Millisecond,
				LivenessFailureThreshold: 3,
				RestartThrottle:          10 * time.Minute,
				Clock:                    realClk,
				Bus:                      realBus,
			})
			if err != nil {
				t.Fatalf("NewManager(real): %v", err)
			}
			defer func() { _ = realMgr.Close() }()

			first, err := realMgr.Ensure(realCtx, ports.BrowserEnsureRequest{BotID: "atlas", Headless: true})
			if err != nil {
				t.Fatalf("Ensure(real): %v", err)
			}
			if err := syscall.Kill(-first.PID, syscall.SIGSTOP); err != nil {
				t.Fatalf("SIGSTOP real Chrome pgid -%d: %v", first.PID, err)
			}
			for i := 1; i <= 2; i++ {
				if _, err := realMgr.CheckLiveness(realCtx, "atlas"); !errors.Is(err, chrome.ErrLivenessFailed) {
					t.Fatalf("real Chrome liveness %d error = %v, want ErrLivenessFailed", i, err)
				}
			}
			second, err := realMgr.CheckLiveness(realCtx, "atlas")
			if err != nil {
				t.Fatalf("real Chrome 3rd liveness restart failed: %v", err)
			}
			if second.PID == first.PID || second.ProfileDir != first.ProfileDir || !second.Alive || second.RestartCount != 1 {
				t.Fatalf("unexpected real Chrome restarted session: first=%+v second=%+v", first, second)
			}
			if len(realBus.snapshot()) != 1 {
				t.Fatalf("expected 1 real computer.browser_restarted event, got %d", len(realBus.snapshot()))
			}
		})
	}
}

// TestAC3_BoxProtoRPCEndToEndHealthAndSecurity covers BOX-CHROME AC-3:
// Clean-checkout verification of full boxproto JSON-RPC integration (Ensure, Status,
// Restart, Health, browser.cdp.call, browser.cdp.subscribe), path/symlink confinement,
// cross-bot profile conflict enforcement, caller cancellation safety, log redaction,
// and concurrent access under -race.
func TestAC3_BoxProtoRPCEndToEndHealthAndSecurity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	const boxToken = "box_tok_ac3_chrome_secret_774411"
	homeDir := t.TempDir()
	outsideDir := t.TempDir()

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger(
		"hugo-boxd",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	clk := compfake.NewClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	bus := &recordingBus{}
	mgr, err := chrome.NewManager(chrome.Config{
		HomeDir:        homeDir,
		ComputerID:     "comp-ac3",
		AccountID:      "acct-acme",
		Clock:          clk,
		Bus:            bus,
		CommandFactory: helperCommandFactory(t),
		Logger:         logger,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	srv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:   boxToken,
		HomeDir: homeDir,
		Clock:   clk,
		Logger:  logger,
	})
	if err != nil {
		t.Fatalf("boxproto.NewServer: %v", err)
	}
	mgr.Register(srv)

	ts := httptest.NewServer(srv.Handler())
	defer func() {
		_ = srv.Close()
		ts.Close()
	}()

	client, err := boxproto.Dial(ctx, boxproto.ClientConfig{
		ComputerID: "comp-ac3",
		Endpoint:   ports.Endpoint{URL: ts.URL},
		Token:      boxToken,
	})
	if err != nil {
		t.Fatalf("boxproto.Dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	// 1. Before any browser starts, Status reports Alive=false and Health reports ChromeAlive=false.
	stBefore, err := client.Browser().Status(ctx, ports.BrowserStatusRequest{BotID: "atlas"})
	if err != nil {
		t.Fatalf("Status(before): %v", err)
	}
	if stBefore.Alive {
		t.Fatalf("expected Alive=false before Ensure, got %+v", stBefore)
	}
	hBefore, err := client.Health(ctx)
	if err != nil {
		t.Fatalf("Health(before): %v", err)
	}
	if hBefore.ChromeAlive {
		t.Fatalf("expected ChromeAlive=false before Ensure, got %+v", hBefore)
	}

	// 2. Ensure via boxproto RPC starts Chrome and reports healthy in Health & Status.
	ensured, err := client.Browser().Ensure(ctx, ports.BrowserEnsureRequest{BotID: "atlas", Headless: true})
	if err != nil {
		t.Fatalf("Browser().Ensure(atlas): %v", err)
	}
	if !ensured.Alive || ensured.PID <= 0 || !strings.HasPrefix(ensured.CDPEndpoint, "ws://127.0.0.1:") {
		t.Fatalf("unexpected Ensure result: %+v", ensured)
	}

	stAfter, err := client.Browser().Status(ctx, ports.BrowserStatusRequest{BotID: "atlas"})
	if err != nil {
		t.Fatalf("Status(after): %v", err)
	}
	if !stAfter.Alive || stAfter.PID != ensured.PID {
		t.Fatalf("unexpected Status(after): %+v", stAfter)
	}

	hAfter, err := client.Health(ctx)
	if err != nil {
		t.Fatalf("Health(after): %v", err)
	}
	if !hAfter.ChromeAlive || !hAfter.ChromeByBot["atlas"] {
		t.Fatalf("expected Health ChromeAlive=true & ChromeByBot[atlas]=true, got %+v", hAfter)
	}

	// 3. Proxy CDP commands over boxproto unary RPC (browser.cdp.call).
	var cdpResp chrome.CDPCallResponse
	if err := client.Call(ctx, chrome.BoxMethodBrowserCDPCall, chrome.CDPCallRequest{
		BotID:  "atlas",
		Method: "Page.navigate",
		Params: json.RawMessage(`{"url":"https://rpc.acme.test/dashboard"}`),
	}, &cdpResp); err != nil {
		t.Fatalf("browser.cdp.call Page.navigate: %v", err)
	}
	if !strings.Contains(string(cdpResp.Result), fmt.Sprintf("frame-%d", ensured.PID)) {
		t.Fatalf("unexpected Page.navigate result: %s", string(cdpResp.Result))
	}

	// 4. Restart via boxproto RPC succeeds once, then throttles inside 10 minutes.
	rr1, err := client.Browser().Restart(ctx, ports.BrowserRestartRequest{BotID: "atlas", Reason: "user_requested"})
	if err != nil {
		t.Fatalf("Browser().Restart(1): %v", err)
	}
	if !rr1.Restarted || rr1.Throttled || rr1.Session.PID == ensured.PID || rr1.Session.RestartCount != 1 {
		t.Fatalf("unexpected first Restart result: %+v", rr1)
	}

	rr2, err := client.Browser().Restart(ctx, ports.BrowserRestartRequest{BotID: "atlas", Reason: "too_soon"})
	if err != nil {
		t.Fatalf("Browser().Restart(2): %v", err)
	}
	if rr2.Restarted || !rr2.Throttled || rr2.Session.PID != rr1.Session.PID {
		t.Fatalf("expected throttled second Restart inside 10m, got %+v", rr2)
	}

	// 5. Path-escape and symlink confinement checks.
	if _, err := client.Browser().Ensure(ctx, ports.BrowserEnsureRequest{
		BotID:      "atlas",
		ProfileDir: "../../etc/passwd",
	}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Ensure(../../etc/passwd) error = %v, want ErrPathEscape", err)
	}
	if _, err := client.Browser().Ensure(ctx, ports.BrowserEnsureRequest{
		BotID:      "../escape",
		ProfileDir: "",
	}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("Ensure(botID=../escape) error = %v, want ErrPathEscape", err)
	}
	if runtime.GOOS != "windows" {
		symPath := filepath.Join(homeDir, "escape-link")
		if err := os.Symlink(outsideDir, symPath); err != nil {
			t.Fatalf("create escape symlink: %v", err)
		}
		if _, err := client.Browser().Ensure(ctx, ports.BrowserEnsureRequest{
			BotID:      "symbot",
			ProfileDir: "escape-link/profile",
		}); !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("Ensure(symlink outside home) error = %v, want ErrPathEscape", err)
		}
	}

	// 6. Two bots cannot claim the same ProfileDir.
	if _, err := mgr.Ensure(ctx, ports.BrowserEnsureRequest{
		BotID:      "scout",
		ProfileDir: rr1.Session.ProfileDir,
		Headless:   true,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("second bot claiming atlas profile dir error = %v, want ErrConflict", err)
	}

	// 7. Unknown WebSocket capability token returns 404.
	badURL := strings.Replace(rr1.Session.CDPEndpoint, "ws://", "http://", 1)
	badURL = badURL[:strings.LastIndex(badURL, "/")+1] + "00000000000000000000000000000000"
	resp, err := http.Get(badURL)
	if err != nil {
		t.Fatalf("HTTP GET bad CDP token: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("bad CDP token status = %d, want 404", resp.StatusCode)
	}

	// 8. Caller context cancellation must not corrupt liveness state.
	canceledCtx, cancelNow := context.WithCancel(ctx)
	cancelNow()
	if _, err := mgr.CheckLiveness(canceledCtx, "atlas"); !errors.Is(err, context.Canceled) {
		t.Fatalf("CheckLiveness(canceled) error = %v, want context.Canceled", err)
	}
	if _, err := mgr.CheckLiveness(ctx, "atlas"); err != nil {
		t.Fatalf("CheckLiveness(healthy after canceled caller) error = %v", err)
	}

	// 9. Concurrent multi-bot Ensure + CallCDP under -race.
	var wg sync.WaitGroup
	errs := make(chan error, 6)
	for _, id := range []string{"worker-a", "worker-b", "worker-c"} {
		wg.Add(1)
		go func(botID string) {
			defer wg.Done()
			if _, ensureErr := mgr.Ensure(ctx, ports.BrowserEnsureRequest{BotID: botID, Headless: true}); ensureErr != nil {
				errs <- ensureErr
				return
			}
			if _, callErr := mgr.CallCDP(ctx, chrome.CDPCallRequest{BotID: botID, Method: "Browser.getVersion"}); callErr != nil {
				errs <- callErr
			}
		}(id)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent bot operation failed: %v", e)
	}

	// 10. Structured logs must emit box.box_chrome and never leak boxToken or CDP capability token.
	logs := logBuf.String()
	if !strings.Contains(logs, "box.box_chrome") {
		t.Fatalf("expected structured box.box_chrome log events, got:\n%s", logs)
	}
	if strings.Contains(logs, boxToken) {
		t.Fatalf("logs leaked HUGO_BOX_TOKEN:\n%s", logs)
	}
	cdpTok := rr1.Session.CDPEndpoint[strings.LastIndex(rr1.Session.CDPEndpoint, "/")+1:]
	if cdpTok != "" && strings.Contains(logs, cdpTok) {
		t.Fatalf("logs leaked CDP proxy capability token %q:\n%s", cdpTok, logs)
	}
}
