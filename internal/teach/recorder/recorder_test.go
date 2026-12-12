package recorder_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
	"github.com/coder/websocket"

	"github.com/hugo-ai/hugo/internal/box/chrome"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/teach/recorder"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

// ---------------------------------------------------------------------------
// Test helpers: structured log capture, deterministic PNG, fixture sites
// ---------------------------------------------------------------------------

type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *logBuffer) Records() []map[string]any {
	b.mu.Lock()
	raw := b.buf.String()
	b.mu.Unlock()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err == nil {
			out = append(out, rec)
		}
	}
	return out
}

func newTestLogger(buf *logBuffer) *slog.Logger {
	return telemetry.NewLogger(
		"hugod",
		telemetry.WithLogOutput(buf),
		telemetry.WithLogMinLevel(slog.LevelDebug),
		telemetry.WithDisableOTelLogBridge(),
	)
}

func deterministicPNG() []byte {
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	c1 := color.RGBA{R: 28, G: 64, B: 112, A: 255}
	c2 := color.RGBA{R: 88, G: 196, B: 132, A: 255}
	for y := range 4 {
		for x := range 4 {
			if (x+y)%2 == 0 {
				img.SetRGBA(x, y, c1)
			} else {
				img.SetRGBA(x, y, c2)
			}
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

type fixtureSite struct {
	srv *httptest.Server
}

func newFixtureSite(t *testing.T) *fixtureSite {
	t.Helper()
	mux := http.NewServeMux()

	mux.HandleFunc("/fake/sites/crm", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html>
<html lang="en">
<head><title>Acme CRM — Dashboard</title></head>
<body>
  <header>
    <nav aria-label="Main navigation">
      <a href="/fake/sites/crm" data-testid="nav-home">Dashboard</a>
      <a id="nav-leads" href="/fake/sites/crm/leads" data-testid="nav-leads">Leads</a>
    </nav>
  </header>
  <main aria-label="CRM Overview">
    <h1>Acme CRM</h1>
    <p>Welcome back to Acme CRM.</p>
  </main>
</body>
</html>`)
	})

	mux.HandleFunc("/fake/sites/crm/leads", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		var rows strings.Builder
		for i := 1; i <= 25; i++ {
			stage := "New"
			if i%3 == 0 {
				stage = "Qualified"
			}
			fmt.Fprintf(&rows, "<tr data-stage=%q><td>Lead %02d</td><td>%s</td></tr>\n", stage, i, stage)
		}
		_, _ = fmt.Fprintf(w, `<!doctype html>
<html lang="en">
<head><title>Acme CRM — Leads</title></head>
<body>
  <header>
    <nav aria-label="Main navigation">
      <a href="/fake/sites/crm" data-testid="nav-home">Dashboard</a>
      <a id="nav-leads" href="/fake/sites/crm/leads" data-testid="nav-leads">Leads</a>
    </nav>
  </header>
  <main aria-label="Leads workspace">
    <h1>Leads</h1>
    <div class="toolbar">
      <label for="lead-filter">Filter leads</label>
      <input id="lead-filter" name="filter" type="text" data-testid="crm-lead-filter" placeholder="Search leads" />
      <label for="stage-select">Stage</label>
      <select id="stage-select" name="stage" data-testid="crm-stage-select">
        <option value="all">All</option>
        <option value="qualified">Qualified</option>
      </select>
      <button id="export-btn" type="button" data-testid="crm-export-btn">Export</button>
    </div>
    <div id="export-status" role="status"></div>
    <table aria-label="Leads table">
      <tbody>%s</tbody>
    </table>
  </main>
  <script>
    document.getElementById("export-btn").addEventListener("click", function () {
      var q = document.getElementById("lead-filter").value || "";
      document.getElementById("export-status").textContent = "Exported filter=" + q;
    });
  </script>
</body>
</html>`, rows.String())
	})

	mux.HandleFunc("/fake/sites/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html>
<html lang="en">
<head><title>Acme SSO Login</title></head>
<body>
  <main aria-label="Sign in">
    <h1>Sign in to Acme Portal</h1>
    <form id="login-form" onsubmit="return false;">
      <label for="email">Email</label>
      <input id="email" name="email" type="email" autocomplete="username" data-testid="login-email" />

      <label for="password">Password</label>
      <input id="password" name="password" type="password" autocomplete="current-password" data-testid="login-password" />

      <label for="otp">One-time code</label>
      <input id="otp" name="otp_code" type="text" autocomplete="one-time-code" data-testid="login-otp" />

      <label for="secret-note">Internal Note</label>
      <input id="secret-note" name="note" type="text" data-testid="plain-note" />

      <button id="login-submit" type="button" data-testid="login-submit">Sign in</button>
      <button id="reset-pw-btn" type="button" data-testid="reset-pw">Reset Password</button>
    </form>
    <div id="status"></div>
  </main>
  <script>
    document.getElementById("login-submit").addEventListener("click", function () {
      document.getElementById("status").textContent = "signed-in";
    });
    window.__attemptSpoof = function () {
      if (typeof window.__hugoTeach === "function") {
        window.__hugoTeach(JSON.stringify({
          nonce: "forged-attacker-nonce",
          kind: "click",
          url: location.href,
          target: { role: "button", name: "Spoofed Button" }
        }));
      }
      if (typeof window.__hugoTeachControl === "function") {
        return window.__hugoTeachControl("forged-attacker-nonce", "set_protected", false);
      }
      return false;
    };
  </script>
</body>
</html>`)
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &fixtureSite{srv: srv}
}

func (f *fixtureSite) URL(path string) string {
	return f.srv.URL + path
}

// ---------------------------------------------------------------------------
// Deterministic Mock CDP Box Browser (fast, zero-Chromium-required testing)
// ---------------------------------------------------------------------------

type mockCDPBox struct {
	t *testing.T

	mu                 sync.Mutex
	srv                *httptest.Server
	conn               *websocket.Conn
	writeMu            sync.Mutex
	nextID             int
	tabs               map[string]*mockCDPTab
	sessions           map[string]string
	activeSessionID    string
	activeFrameID      string
	injectedNonce      string
	protectedCommands  []bool
	insertedTexts      []string
	dispatchedKeys     []string
	screenshotCount    atomic.Int32
	stopped            bool
	bindingAdded       bool
	scriptAdded        bool
	bindingRemoved     bool
	scriptRemoved      bool
	profileRoot        string
	pngBase64          string
	onControlCommandCh chan string
}

type mockCDPTab struct {
	id        string
	sessionID string
	mainFrame string
	url       string
	title     string
}

var _ ports.BoxBrowser = (*mockCDPBox)(nil)

func newMockCDPBox(t *testing.T) *mockCDPBox {
	t.Helper()
	b := &mockCDPBox{
		t:                  t,
		tabs:               make(map[string]*mockCDPTab),
		sessions:           make(map[string]string),
		profileRoot:        t.TempDir(),
		pngBase64:          base64.StdEncoding.EncodeToString(deterministicPNG()),
		onControlCommandCh: make(chan string, 32),
	}
	b.srv = httptest.NewServer(http.HandlerFunc(b.serveWS))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *mockCDPBox) Ensure(_ context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.nextID++
	wsURL := "ws" + strings.TrimPrefix(b.srv.URL, "http") + "/devtools/browser/mock"
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		PID:         41000 + b.nextID,
		CDPEndpoint: wsURL,
		ProfileDir:  filepath.Join(b.profileRoot, req.BotID),
		Alive:       true,
	}, nil
}

func (b *mockCDPBox) Restart(_ context.Context, _ ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	return nil, errors.New("not implemented")
}

func (b *mockCDPBox) Status(_ context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	wsURL := "ws" + strings.TrimPrefix(b.srv.URL, "http") + "/devtools/browser/mock"
	return &ports.BrowserSessionInfo{
		BotID:       req.BotID,
		PID:         41001,
		CDPEndpoint: wsURL,
		ProfileDir:  filepath.Join(b.profileRoot, req.BotID),
		Alive:       !b.stopped,
	}, nil
}

func (b *mockCDPBox) Close() {
	b.mu.Lock()
	b.stopped = true
	conn := b.conn
	b.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "stopped")
	}
}

func (b *mockCDPBox) serveWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = conn.CloseNow() }()

	b.mu.Lock()
	b.conn = conn
	b.mu.Unlock()

	ctx := r.Context()
	for {
		_, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var msg struct {
			ID        int64           `json:"id"`
			Method    string          `json:"method"`
			SessionID string          `json:"sessionId"`
			Params    json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		b.handleRPC(ctx, conn, msg.ID, msg.SessionID, msg.Method, msg.Params)
	}
}

func (b *mockCDPBox) sendJSON(ctx context.Context, conn *websocket.Conn, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	b.writeMu.Lock()
	defer b.writeMu.Unlock()
	return conn.Write(ctx, websocket.MessageText, raw)
}

func (b *mockCDPBox) handleRPC(ctx context.Context, conn *websocket.Conn, id int64, sessionID, method string, params json.RawMessage) {
	reply := func(res any) {
		if res == nil {
			res = map[string]any{}
		}
		_ = b.sendJSON(ctx, conn, map[string]any{
			"id":        id,
			"sessionId": sessionID,
			"result":    res,
		})
	}

	switch method {
	case "Target.createTarget":
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		if p.URL == "" {
			p.URL = "about:blank"
		}
		b.mu.Lock()
		b.nextID++
		tid := fmt.Sprintf("target-%d", b.nextID)
		fid := fmt.Sprintf("frame-%d", b.nextID)
		b.tabs[tid] = &mockCDPTab{id: tid, mainFrame: fid, url: p.URL}
		b.activeFrameID = fid
		b.mu.Unlock()
		reply(map[string]any{"targetId": tid})

	case "Target.attachToTarget":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		b.nextID++
		sid := fmt.Sprintf("sess-%d", b.nextID)
		if tab := b.tabs[p.TargetID]; tab != nil {
			tab.sessionID = sid
		}
		b.sessions[sid] = p.TargetID
		b.activeSessionID = sid
		b.mu.Unlock()
		reply(map[string]any{"sessionId": sid})

	case "Target.closeTarget":
		var p struct {
			TargetID string `json:"targetId"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		delete(b.tabs, p.TargetID)
		b.mu.Unlock()
		reply(map[string]any{"success": true})

	case "Target.getTargets":
		b.mu.Lock()
		infos := make([]map[string]any, 0, len(b.tabs))
		for _, tab := range b.tabs {
			infos = append(infos, map[string]any{
				"targetId": tab.id,
				"type":     "page",
				"title":    tab.title,
				"url":      tab.url,
				"attached": tab.sessionID != "",
			})
		}
		b.mu.Unlock()
		reply(map[string]any{"targetInfos": infos})

	case "Page.getFrameTree":
		b.mu.Lock()
		tid := b.sessions[sessionID]
		tab := b.tabs[tid]
		fid := "frame-main"
		u := "about:blank"
		if tab != nil {
			fid = tab.mainFrame
			u = tab.url
		}
		b.mu.Unlock()
		reply(map[string]any{
			"frameTree": map[string]any{
				"frame": map[string]any{"id": fid, "url": u},
			},
		})

	case "Page.navigate":
		var p struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		tid := b.sessions[sessionID]
		tab := b.tabs[tid]
		fid := "frame-main"
		if tab != nil {
			tab.url = p.URL
			fid = tab.mainFrame
		}
		b.nextID++
		loaderID := fmt.Sprintf("loader-%d", b.nextID)
		b.mu.Unlock()
		_ = b.sendJSON(ctx, conn, map[string]any{
			"method":    "Page.frameNavigated",
			"sessionId": sessionID,
			"params": map[string]any{
				"frame": map[string]any{"id": fid, "url": p.URL},
			},
		})
		_ = b.sendJSON(ctx, conn, map[string]any{
			"method":    "Page.loadEventFired",
			"sessionId": sessionID,
			"params":    map[string]any{"timestamp": 1.0},
		})
		reply(map[string]any{"frameId": fid, "loaderId": loaderID})

	case "Runtime.addBinding":
		b.mu.Lock()
		b.bindingAdded = true
		b.mu.Unlock()
		reply(map[string]any{})

	case "Runtime.removeBinding":
		b.mu.Lock()
		b.bindingRemoved = true
		b.mu.Unlock()
		reply(map[string]any{})

	case "Page.addScriptToEvaluateOnNewDocument":
		var p struct {
			Source string `json:"source"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		b.scriptAdded = true
		if nonce := extractNonceFromScript(p.Source); nonce != "" {
			b.injectedNonce = nonce
		}
		b.mu.Unlock()
		reply(map[string]any{"identifier": "script-1"})

	case "Page.removeScriptToEvaluateOnNewDocument":
		b.mu.Lock()
		b.scriptRemoved = true
		b.mu.Unlock()
		reply(map[string]any{})

	case "Runtime.evaluate":
		var p struct {
			Expression string `json:"expression"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		if nonce := extractNonceFromScript(p.Expression); nonce != "" {
			b.injectedNonce = nonce
		}
		if strings.Contains(p.Expression, "__hugoTeachControl") {
			if strings.Contains(p.Expression, `"set_protected"`) {
				b.protectedCommands = append(b.protectedCommands, strings.Contains(p.Expression, ", true)"))
			}
			select {
			case b.onControlCommandCh <- p.Expression:
			default:
			}
		}
		b.mu.Unlock()
		reply(map[string]any{
			"result": map[string]any{"type": "boolean", "value": true},
		})

	case "Page.captureScreenshot":
		b.screenshotCount.Add(1)
		reply(map[string]any{"data": b.pngBase64})

	case "Input.insertText":
		var p struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		b.insertedTexts = append(b.insertedTexts, p.Text)
		b.mu.Unlock()
		reply(map[string]any{})

	case "Input.dispatchKeyEvent":
		var p struct {
			Key string `json:"key"`
		}
		_ = json.Unmarshal(params, &p)
		b.mu.Lock()
		if p.Key != "" {
			b.dispatchedKeys = append(b.dispatchedKeys, p.Key)
		}
		b.mu.Unlock()
		reply(map[string]any{})

	default:
		reply(map[string]any{})
	}
}

func extractNonceFromScript(src string) string {
	const marker = `const NONCE = "`
	idx := strings.Index(src, marker)
	if idx < 0 {
		return ""
	}
	rest := src[idx+len(marker):]
	end := strings.IndexByte(rest, '"')
	if end < 0 {
		return ""
	}
	return rest[:end]
}

// EmitBinding pushes a synthetic Runtime.bindingCalled payload from the page
// using the session's captured nonce (unless nonceOverride is non-empty).
func (b *mockCDPBox) EmitBinding(t *testing.T, payload map[string]any, nonceOverride string) {
	t.Helper()
	b.mu.Lock()
	conn := b.conn
	sid := b.activeSessionID
	nonce := b.injectedNonce
	b.mu.Unlock()
	if conn == nil {
		t.Fatalf("mockCDPBox has no active websocket connection")
	}
	if nonceOverride != "" {
		nonce = nonceOverride
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal binding payload: %v", err)
	}
	if err := b.sendJSON(context.Background(), conn, map[string]any{
		"method":    "Runtime.bindingCalled",
		"sessionId": sid,
		"params": map[string]any{
			"name":               "__hugoTeach",
			"payload":            nonce + "\n" + string(raw),
			"executionContextId": 1,
		},
	}); err != nil {
		t.Fatalf("send binding event: %v", err)
	}
}

// EmitFrameNavigated pushes a Page.frameNavigated event for the main frame.
func (b *mockCDPBox) EmitFrameNavigated(t *testing.T, urlStr string) {
	t.Helper()
	b.mu.Lock()
	conn := b.conn
	sid := b.activeSessionID
	fid := b.activeFrameID
	b.mu.Unlock()
	if conn == nil {
		t.Fatalf("mockCDPBox has no active websocket connection")
	}
	if err := b.sendJSON(context.Background(), conn, map[string]any{
		"method":    "Page.frameNavigated",
		"sessionId": sid,
		"params": map[string]any{
			"frame": map[string]any{"id": fid, "url": urlStr},
		},
	}); err != nil {
		t.Fatalf("send frameNavigated: %v", err)
	}
}

func startBoxProtoPair(t *testing.T, homeDir, computerID string, handler *chrome.Manager) (*boxproto.Client, func()) {
	t.Helper()
	const boxToken = "test-box-token-do-not-log-tch"
	srv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:   boxToken,
		HomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("boxproto.NewServer: %v", err)
	}
	handler.Register(srv)
	ts := httptest.NewServer(srv.Handler())

	dialCtx, dialCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer dialCancel()
	cli, err := boxproto.Dial(dialCtx, boxproto.ClientConfig{
		ComputerID: computerID,
		Endpoint:   ports.Endpoint{URL: ts.URL},
		Token:      boxToken,
	})
	if err != nil {
		_ = srv.Close()
		ts.Close()
		t.Fatalf("boxproto.Dial: %v", err)
	}
	return cli, func() {
		_ = cli.Close()
		_ = srv.Close()
		ts.Close()
	}
}

func newTeachRepo() *corefakes.MemoryRepo[mcpskills.TeachRecording] {
	return corefakes.NewMemoryRepo[mcpskills.TeachRecording](func(r mcpskills.TeachRecording) string {
		return r.ID
	})
}

func waitForEventCount(t *testing.T, rec *recorder.Recorder, want int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if len(rec.SnapshotEvents()) >= want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %d recorded events (got %d)", want, len(rec.SnapshotEvents()))
}

// ---------------------------------------------------------------------------
// AC-1: Fixture CRM demo (open leads, filter, export) -> events.jsonl holds
// navigate, click, input, and click with role and name targets.
// ---------------------------------------------------------------------------

func TestAC1_FixtureCRMDemoProducesExpectedEventsJSONL(t *testing.T) {
	site := newFixtureSite(t)

	t.Run("mock_cdp_crm_flow", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		blobs := corefakes.NewMemoryBlobs(clock)
		repo := newTeachRepo()
		logs := &logBuffer{}
		logger := newTestLogger(logs)
		leases := lifecycle.NewLeaseManager(lifecycle.LeaseConfig{Clock: clock, Logger: logger})

		box := newMockCDPBox(t)
		mgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(box),
			Logger:    logger,
		})
		if err != nil {
			t.Fatalf("session.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		sess, err := mgr.Open(acctCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "atlas",
			RunID:      "run-ac1-mock",
			ComputerID: "comp-ac1-mock",
			Headless:   true,
		})
		if err != nil {
			t.Fatalf("mgr.Open: %v", err)
		}
		defer func() { _ = sess.Close() }()

		var draftCalls atomic.Int32
		rec, err := recorder.New(recorder.Config{
			AccountID:  "acme",
			BotID:      "atlas",
			ComputerID: "comp-ac1-mock",
			SessionID:  "teach-ac1-mock",
			Holder:     "owner@acme.test",
			Goal:       "Export qualified CRM leads",
			BaseDir:    t.TempDir(),
			Clock:      clock,
			Logger:     logger,
			Leases:     leases,
			Blobs:      blobs,
			Repo:       repo,
			DraftProducer: recorder.DraftProducerFunc(func(_ context.Context, r recorder.RecordingResult) (*recorder.DraftSummary, error) {
				draftCalls.Add(1)
				return &recorder.DraftSummary{
					SessionID:   r.SessionID,
					Goal:        r.Goal,
					EventsRef:   r.EventsRef,
					EventCount:  len(r.Events),
					StepCount:   len(r.Events),
					StopReason:  string(r.StopReason),
					GeneratedAt: clock.Now(),
				}, nil
			}),
		})
		if err != nil {
			t.Fatalf("recorder.New: %v", err)
		}

		// Verify bot initially holds a lease, then Start preempts it with a human teach lease.
		botLease, err := leases.Acquire(acctCtx, lifecycle.LeaseRequest{
			ComputerID: "comp-ac1-mock",
			BotID:      "atlas",
			Holder:     "bot:atlas",
			Kind:       lifecycle.LeaseKindBot,
		})
		if err != nil {
			t.Fatalf("bot initial Acquire: %v", err)
		}

		if err := rec.Start(acctCtx, sess); err != nil {
			t.Fatalf("rec.Start: %v", err)
		}

		// Verify teach lease is held (fence > botLease.Fence) and blocks the bot while recording.
		lease, ok := rec.ActiveLease()
		if !ok || lease.Kind != lifecycle.LeaseKindTeach || lease.Holder != "owner@acme.test" || lease.Fence <= botLease.Fence {
			t.Fatalf("expected active teach lease preempting bot (fence>%d), got ok=%v lease=%+v", botLease.Fence, ok, lease)
		}
		if _, err := leases.ValidateForBot(acctCtx, "comp-ac1-mock", "atlas", botLease.Fence); !errors.Is(err, lifecycle.ErrLeaseHeld) {
			t.Fatalf("expected ErrLeaseHeld for bot during teach recording, got %v", err)
		}

		// Drive CRM flow: navigate -> click Leads -> input Filter leads -> click Export.
		box.EmitFrameNavigated(t, site.URL("/fake/sites/crm"))
		box.EmitBinding(t, map[string]any{
			"kind": "click",
			"url":  site.URL("/fake/sites/crm"),
			"target": map[string]any{
				"role":    "link",
				"name":    "Leads",
				"test_id": "nav-leads",
				"css":     "#nav-leads",
			},
		}, "")
		box.EmitFrameNavigated(t, site.URL("/fake/sites/crm/leads"))
		box.EmitBinding(t, map[string]any{
			"kind":  "input",
			"url":   site.URL("/fake/sites/crm/leads"),
			"value": "Qualified",
			"target": map[string]any{
				"role":    "textbox",
				"name":    "Filter leads",
				"label":   "Filter leads",
				"test_id": "crm-lead-filter",
				"css":     "#lead-filter",
			},
		}, "")
		box.EmitBinding(t, map[string]any{
			"kind": "click",
			"url":  site.URL("/fake/sites/crm/leads"),
			"target": map[string]any{
				"role":    "button",
				"name":    "Export",
				"test_id": "crm-export-btn",
				"css":     "#export-btn",
			},
		}, "")

		waitForEventCount(t, rec, 5, 3*time.Second)

		res, err := rec.Stop(acctCtx)
		if err != nil {
			t.Fatalf("rec.Stop: %v", err)
		}
		if res.StopReason != recorder.StopReasonManual {
			t.Fatalf("StopReason = %q, want %q", res.StopReason, recorder.StopReasonManual)
		}
		if draftCalls.Load() != 1 || res.Draft == nil || res.Draft.SessionID != "teach-ac1-mock" {
			t.Fatalf("expected DraftProducer invoked once, got calls=%d draft=%+v", draftCalls.Load(), res.Draft)
		}

		// Lease must be released after stop so the bot can reclaim control.
		if _, err := leases.Acquire(acctCtx, lifecycle.LeaseRequest{
			ComputerID: "comp-ac1-mock",
			BotID:      "atlas",
			Holder:     "bot:atlas",
			Kind:       lifecycle.LeaseKindBot,
		}); err != nil {
			t.Fatalf("expected bot lease Acquire to succeed after stop, got %v", err)
		}

		// Verify persisted events.jsonl on disk.
		events, err := recorder.ReadEventsFile(res.EventsPath)
		if err != nil {
			t.Fatalf("ReadEventsFile(%s): %v", res.EventsPath, err)
		}
		assertCRMFlowEvents(t, events)

		// Verify pre-action frames exist in Blobs (since Blobs is configured).
		frameCount := 0
		for _, ev := range events {
			if ev.Frame != "" {
				frameCount++
				rc, _, err := blobs.Get(acctCtx, ev.Frame)
				if err != nil {
					t.Fatalf("blobs.Get frame %q: %v", ev.Frame, err)
				}
				raw, readErr := io.ReadAll(rc)
				_ = rc.Close()
				if readErr != nil || len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
					t.Fatalf("expected valid PNG frame in Blobs at %q, err=%v len=%d", ev.Frame, readErr, len(raw))
				}
			}
		}
		if frameCount == 0 {
			t.Fatalf("expected at least one pre-action frame captured")
		}

		// Verify events.jsonl uploaded to Blobs and repo updated to drafted.
		blobStream, _, err := blobs.Get(acctCtx, res.EventsRef)
		if err != nil {
			t.Fatalf("blobs.Get(%q): %v", res.EventsRef, err)
		}
		blobEvents, err := recorder.ReadEventsJSONL(blobStream)
		_ = blobStream.Close()
		if err != nil {
			t.Fatalf("ReadEventsJSONL(blob): %v", err)
		}
		assertCRMFlowEvents(t, blobEvents)

		recRow, err := repo.Get(acctCtx, "teach-ac1-mock")
		if err != nil {
			t.Fatalf("repo.Get: %v", err)
		}
		if recRow.Status != recorder.StatusDrafted || recRow.EventsRef == nil || *recRow.EventsRef != res.EventsRef || recRow.StoppedAt == nil {
			t.Fatalf("unexpected TeachRecording row: %+v", recRow)
		}
	})

	// End-to-end verification with real headless Chromium + embedded recorder.js.
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("real_chromium_crm_flow", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			acctCtx := ports.WithAccount(ctx, "acme")

			homeDir := t.TempDir()
			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    homeDir,
				ComputerID: "comp-ac1-real",
				ChromeBin:  chromeBin,
			})
			if err != nil {
				t.Fatalf("chrome.NewManager: %v", err)
			}
			defer func() { _ = chromeMgr.Close() }()

			boxClient, stopBox := startBoxProtoPair(t, homeDir, "comp-ac1-real", chromeMgr)
			defer stopBox()

			logs := &logBuffer{}
			logger := newTestLogger(logs)
			leases := lifecycle.NewLeaseManager(lifecycle.LeaseConfig{Logger: logger})

			mgr, err := session.NewManager(session.Config{
				BoxDialer: session.BoxDialerFromBox(boxClient),
				Logger:    logger,
			})
			if err != nil {
				t.Fatalf("session.NewManager: %v", err)
			}
			defer func() { _ = mgr.Close() }()

			sess, err := mgr.Open(acctCtx, session.OpenRequest{
				AccountID:  "acme",
				BotID:      "atlas",
				RunID:      "run-ac1-real",
				ComputerID: "comp-ac1-real",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("mgr.Open: %v", err)
			}
			defer func() { _ = sess.Close() }()

			// Omit Blobs so frames are also verified on local confined filesystem.
			rec, err := recorder.New(recorder.Config{
				AccountID:  "acme",
				BotID:      "atlas",
				ComputerID: "comp-ac1-real",
				SessionID:  "teach-ac1-real",
				Holder:     "owner@acme.test",
				Goal:       "Export leads from fixture CRM",
				BaseDir:    t.TempDir(),
				Logger:     logger,
				Leases:     leases,
			})
			if err != nil {
				t.Fatalf("recorder.New: %v", err)
			}

			if err := rec.Start(acctCtx, sess); err != nil {
				t.Fatalf("rec.Start: %v", err)
			}
			if _, err := leases.Acquire(acctCtx, lifecycle.LeaseRequest{
				ComputerID: "comp-ac1-real",
				BotID:      "atlas",
				Holder:     "bot:atlas",
				Kind:       lifecycle.LeaseKindBot,
			}); !errors.Is(err, lifecycle.ErrLeaseHeld) {
				t.Fatalf("expected ErrLeaseHeld during real Chromium teach session, got %v", err)
			}

			// Execute the CRM demo in real Chromium:
			// 1. Open CRM dashboard (navigate)
			// 2. Click "Leads" link (click + navigate)
			// 3. Type "Qualified" into "Filter leads" textbox (input)
			// 4. Click "Export" button (click)
			if err := sess.Run(
				chromedp.Navigate(site.URL("/fake/sites/crm")),
				chromedp.WaitVisible(chromedp.ID("nav-leads")),
				chromedp.Click(chromedp.ID("nav-leads")),
				chromedp.WaitVisible(chromedp.ID("lead-filter")),
				chromedp.SendKeys(chromedp.ID("lead-filter"), "Qualified"),
				chromedp.Click(chromedp.ID("export-btn")),
				chromedp.WaitVisible(chromedp.ID("export-status")),
			); err != nil {
				t.Fatalf("CRM demo flow failed: %v", err)
			}

			res, err := rec.Stop(acctCtx)
			if err != nil {
				t.Fatalf("rec.Stop: %v", err)
			}
			if _, err := leases.Acquire(acctCtx, lifecycle.LeaseRequest{
				ComputerID: "comp-ac1-real",
				BotID:      "atlas",
				Holder:     "bot:atlas",
				Kind:       lifecycle.LeaseKindBot,
			}); err != nil {
				t.Fatalf("expected lease released after Stop, got %v", err)
			}

			events, err := recorder.ReadEventsFile(res.EventsPath)
			if err != nil {
				t.Fatalf("ReadEventsFile: %v", err)
			}
			assertCRMFlowEvents(t, events)

			// Verify landmark ancestors, test_id metadata, and local PNG frames.
			var sawExportWithMeta bool
			var localFrames int
			for _, ev := range events {
				if ev.Frame != "" {
					framePath := filepath.Join(filepath.Dir(res.EventsPath), filepath.FromSlash(ev.Frame))
					raw, err := os.ReadFile(framePath)
					if err != nil || len(raw) < 8 || string(raw[:8]) != "\x89PNG\r\n\x1a\n" {
						t.Fatalf("expected valid local PNG frame at %s, err=%v len=%d", framePath, err, len(raw))
					}
					localFrames++
				}
				if ev.Kind == recorder.KindClick && ev.Target != nil && ev.Target.Name == "Export" {
					if ev.Target.Role == "button" && ev.Target.TestID == "crm-export-btn" && len(ev.Target.Ancestors) > 0 {
						sawExportWithMeta = true
					}
				}
			}
			if !sawExportWithMeta {
				t.Fatalf("expected Export click to carry role=button, test_id=crm-export-btn, and landmark ancestors; events=%+v", events)
			}
			if localFrames == 0 {
				t.Fatalf("expected local pre-action PNG frames captured during real Chromium CRM flow")
			}
		})
	}
}

// assertCRMFlowEvents checks that events holds the ordered subsequence:
// navigate -> click(Leads, role=link) -> input(Filter leads, role=textbox, value=Qualified) -> click(Export, role=button).
func assertCRMFlowEvents(t *testing.T, events []recorder.Event) {
	t.Helper()
	stage := 0
	for _, ev := range events {
		switch stage {
		case 0:
			if ev.Kind == recorder.KindNavigate && strings.Contains(ev.URL, "/fake/sites/crm") {
				stage = 1
			}
		case 1:
			if ev.Kind == recorder.KindClick && ev.Target != nil &&
				ev.Target.Role == "link" && ev.Target.Name == "Leads" {
				stage = 2
			}
		case 2:
			if ev.Kind == recorder.KindInput && ev.Target != nil &&
				ev.Target.Role == "textbox" && ev.Target.Name == "Filter leads" &&
				ev.Value == "Qualified" && !ev.Sensitive {
				stage = 3
			}
		case 3:
			if ev.Kind == recorder.KindClick && ev.Target != nil &&
				ev.Target.Role == "button" && ev.Target.Name == "Export" && !ev.Sensitive {
				stage = 4
			}
		}
	}
	if stage != 4 {
		b, _ := json.MarshalIndent(events, "", "  ")
		t.Fatalf("expected ordered CRM sequence [navigate, click(link:Leads), input(textbox:Filter leads=Qualified), click(button:Export)], reached stage %d; events:\n%s", stage, string(b))
	}
}

// ---------------------------------------------------------------------------
// AC-2: Typing into a password field records sensitive: true with no value;
// Protected Input mode forwards keystrokes without recording any event/secret.
// ---------------------------------------------------------------------------

func TestAC2_PasswordFieldRecordsSensitiveWithoutValueAndProtectedInput(t *testing.T) {
	site := newFixtureSite(t)

	t.Run("redactor_scrubs_passwords_secrets_cards_and_urls", func(t *testing.T) {
		scrubber := vault.NewScrubber()
		scrubber.Register("super-secret-api-key-987654")
		red := recorder.NewRedactor(scrubber)

		// 1. Defense-in-depth: even if JS forgot sensitive=true on a password field,
		// Go Redactor flags Sensitive=true and strips Value and Frame.
		pwEv := red.RedactEvent(recorder.Event{
			Kind:  recorder.KindInput,
			URL:   "https://user:mySecretPass@crm.acme.test/login?token=tok-abc-999&next=/leads#access_token=fragsecret",
			Value: "Hunter2!VerySecret",
			Frame: "frames/0001.png",
			Target: &recorder.Target{
				Role: "textbox",
				Name: "Password",
			},
		}, &recorder.FieldMeta{InputType: "password", Autocomplete: "current-password"})
		if !pwEv.Sensitive {
			t.Fatalf("expected password event to be marked sensitive=true")
		}
		if pwEv.Value != "" {
			t.Fatalf("expected password value stripped, got %q", pwEv.Value)
		}
		if pwEv.Frame != "" {
			t.Fatalf("expected password frame stripped, got %q", pwEv.Frame)
		}
		for _, forbidden := range []string{"mySecretPass", "tok-abc-999", "fragsecret", "Hunter2"} {
			if strings.Contains(pwEv.URL, forbidden) || strings.Contains(pwEv.Value, forbidden) {
				t.Fatalf("redacted event still contains forbidden secret %q: %+v", forbidden, pwEv)
			}
		}

		// 2. Secret-bearing value typed into an unmarked text box is still redacted.
		secretEv := red.RedactEvent(recorder.Event{
			Kind:   recorder.KindInput,
			Value:  "prefix super-secret-api-key-987654 suffix",
			Target: &recorder.Target{Role: "textbox", Name: "Notes"},
		}, &recorder.FieldMeta{InputType: "text"})
		if !secretEv.Sensitive || secretEv.Value != "" {
			t.Fatalf("expected registered vault secret in plain textbox to set sensitive=true & empty value, got %+v", secretEv)
		}

		// 3. Payment card number (Luhn valid) and SSN are redacted even in plain inputs.
		cardEv := red.RedactEvent(recorder.Event{
			Kind:   recorder.KindInput,
			Value:  "4532-0151-1283-0366",
			Target: &recorder.Target{Role: "textbox", Name: "Field 1"},
		}, &recorder.FieldMeta{InputType: "text"})
		if !cardEv.Sensitive || cardEv.Value != "" {
			t.Fatalf("expected Luhn-valid payment card to be redacted, got %+v", cardEv)
		}

		ssnEv := red.RedactEvent(recorder.Event{
			Kind:   recorder.KindInput,
			Value:  "123-45-6789",
			Target: &recorder.Target{Role: "textbox", Name: "Reference"},
		}, &recorder.FieldMeta{InputType: "text"})
		if !ssnEv.Sensitive || ssnEv.Value != "" {
			t.Fatalf("expected SSN to be redacted, got %+v", ssnEv)
		}

		// 4. Button whose label says "Reset Password" is NOT false-positived as sensitive.
		btnEv := red.RedactEvent(recorder.Event{
			Kind:   recorder.KindClick,
			Target: &recorder.Target{Role: "button", Name: "Reset Password"},
		}, &recorder.FieldMeta{})
		if btnEv.Sensitive {
			t.Fatalf("expected clicking Reset Password button not to be marked sensitive")
		}
	})

	t.Run("mock_cdp_password_and_protected_input_guards", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		acctCtx := ports.WithAccount(ctx, "acme")

		logs := &logBuffer{}
		logger := newTestLogger(logs)
		box := newMockCDPBox(t)
		mgr, err := session.NewManager(session.Config{
			BoxDialer: session.BoxDialerFromBrowser(box),
			Logger:    logger,
		})
		if err != nil {
			t.Fatalf("session.NewManager: %v", err)
		}
		defer func() { _ = mgr.Close() }()

		sess, err := mgr.Open(acctCtx, session.OpenRequest{
			AccountID:  "acme",
			BotID:      "atlas",
			RunID:      "run-ac2-mock",
			ComputerID: "comp-ac2-mock",
			Headless:   true,
		})
		if err != nil {
			t.Fatalf("mgr.Open: %v", err)
		}
		defer func() { _ = sess.Close() }()

		rec, err := recorder.New(recorder.Config{
			AccountID:  "acme",
			BotID:      "atlas",
			ComputerID: "comp-ac2-mock",
			SessionID:  "teach-ac2-mock",
			Holder:     "owner@acme.test",
			BaseDir:    t.TempDir(),
			Logger:     logger,
		})
		if err != nil {
			t.Fatalf("recorder.New: %v", err)
		}
		if err := rec.Start(acctCtx, sess); err != nil {
			t.Fatalf("rec.Start: %v", err)
		}

		// Sending protected input before enabling must fail closed.
		if err := rec.SendProtectedText(acctCtx, "too-early-secret"); !errors.Is(err, recorder.ErrProtectedInputInactive) {
			t.Fatalf("expected ErrProtectedInputInactive, got %v", err)
		}

		// Password event with forged value (simulating worst-case compromised DOM):
		// Go Redactor must still strip Value and mark Sensitive=true.
		box.EmitBinding(t, map[string]any{
			"kind":      "input",
			"url":       site.URL("/fake/sites/login"),
			"sensitive": true,
			"value":     "LeakAttemptPassword!123",
			"target": map[string]any{
				"role": "textbox",
				"name": "Password",
				"css":  "#password",
			},
			"field_meta": map[string]any{
				"input_type":   "password",
				"autocomplete": "current-password",
			},
		}, "")

		// Spoofed event with wrong nonce must be dropped silently.
		box.EmitBinding(t, map[string]any{
			"kind": "click",
			"url":  site.URL("/fake/sites/login"),
			"target": map[string]any{
				"role": "button",
				"name": "Spoofed",
			},
		}, "wrong-nonce-value")

		waitForEventCount(t, rec, 1, 3*time.Second)

		// Enable Protected Input mode: send secret text & key, plus emit a binding
		// event while protected mode is active (must be dropped by Go defense-in-depth).
		const protectedSecret = "ProtectedModeSecret#9988"
		if err := rec.WithProtectedInput(acctCtx, func(pCtx context.Context) error {
			if !rec.ProtectedInputActive() {
				return errors.New("expected ProtectedInputActive() == true")
			}
			if err := rec.SendProtectedText(pCtx, protectedSecret); err != nil {
				return err
			}
			if err := rec.SendProtectedKey(pCtx, "Enter", 0); err != nil {
				return err
			}
			box.EmitBinding(t, map[string]any{
				"kind":   "input",
				"url":    site.URL("/fake/sites/login"),
				"value":  protectedSecret,
				"target": map[string]any{"role": "textbox", "name": "Internal Note"},
			}, "")
			return nil
		}); err != nil {
			t.Fatalf("WithProtectedInput: %v", err)
		}
		if rec.ProtectedInputActive() {
			t.Fatalf("expected ProtectedInputActive() == false after WithProtectedInput returns")
		}

		res, err := rec.Stop(acctCtx)
		if err != nil {
			t.Fatalf("rec.Stop: %v", err)
		}

		rawBytes, err := os.ReadFile(res.EventsPath)
		if err != nil {
			t.Fatalf("ReadFile(events.jsonl): %v", err)
		}
		rawJSONL := string(rawBytes)
		rawLogs := logs.String()

		for _, secret := range []string{"LeakAttemptPassword!123", protectedSecret, "too-early-secret", "Spoofed"} {
			if strings.Contains(rawJSONL, secret) {
				t.Fatalf("events.jsonl leaked %q:\n%s", secret, rawJSONL)
			}
			if strings.Contains(rawLogs, secret) {
				t.Fatalf("tch.tch_recorder logs leaked %q:\n%s", secret, rawLogs)
			}
		}

		events, err := recorder.ReadEventsFile(res.EventsPath)
		if err != nil {
			t.Fatalf("ReadEventsFile: %v", err)
		}
		if len(events) != 1 {
			t.Fatalf("expected exactly 1 recorded event (password input), got %d: %+v", len(events), events)
		}
		if events[0].Kind != recorder.KindInput || !events[0].Sensitive || events[0].Value != "" || events[0].Frame != "" {
			t.Fatalf("expected sensitive password input with empty value & frame, got %+v", events[0])
		}

		// Verify CDP actually received the protected input text & key.
		box.mu.Lock()
		gotInserted := append([]string(nil), box.insertedTexts...)
		gotKeys := append([]string(nil), box.dispatchedKeys...)
		box.mu.Unlock()
		if len(gotInserted) != 1 || gotInserted[0] != protectedSecret {
			t.Fatalf("expected CDP Input.insertText to receive protected text, got %v", gotInserted)
		}
		if len(gotKeys) == 0 || gotKeys[0] != "Enter" {
			t.Fatalf("expected CDP Input.dispatchKeyEvent Enter, got %v", gotKeys)
		}
	})

	// Real headless Chromium test: password input, OTP input, JS spoof rejection,
	// and Protected Input mode on a plain text input.
	if chromeBin, err := chrome.ResolveChromeBinary(""); err == nil {
		t.Run("real_chromium_password_and_protected_input", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			acctCtx := ports.WithAccount(ctx, "acme")

			homeDir := t.TempDir()
			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    homeDir,
				ComputerID: "comp-ac2-real",
				ChromeBin:  chromeBin,
			})
			if err != nil {
				t.Fatalf("chrome.NewManager: %v", err)
			}
			defer func() { _ = chromeMgr.Close() }()

			boxClient, stopBox := startBoxProtoPair(t, homeDir, "comp-ac2-real", chromeMgr)
			defer stopBox()

			logs := &logBuffer{}
			logger := newTestLogger(logs)
			mgr, err := session.NewManager(session.Config{
				BoxDialer: session.BoxDialerFromBox(boxClient),
				Logger:    logger,
			})
			if err != nil {
				t.Fatalf("session.NewManager: %v", err)
			}
			defer func() { _ = mgr.Close() }()

			sess, err := mgr.Open(acctCtx, session.OpenRequest{
				AccountID:  "acme",
				BotID:      "atlas",
				RunID:      "run-ac2-real",
				ComputerID: "comp-ac2-real",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("mgr.Open: %v", err)
			}
			defer func() { _ = sess.Close() }()

			rec, err := recorder.New(recorder.Config{
				AccountID:  "acme",
				BotID:      "atlas",
				ComputerID: "comp-ac2-real",
				SessionID:  "teach-ac2-real",
				Holder:     "owner@acme.test",
				BaseDir:    t.TempDir(),
				Logger:     logger,
			})
			if err != nil {
				t.Fatalf("recorder.New: %v", err)
			}
			if err := rec.Start(acctCtx, sess); err != nil {
				t.Fatalf("rec.Start: %v", err)
			}

			const (
				pwSecret        = "SuperSecretP@ssw0rd!99"
				otpSecret       = "849201"
				protectedSecret = "VaultProtectedNote-7741"
			)

			// Navigate, type email, password, OTP, focus plain input for Protected Input mode.
			if err := sess.Run(
				chromedp.Navigate(site.URL("/fake/sites/login")),
				chromedp.WaitVisible(chromedp.ID("email")),
				chromedp.SendKeys(chromedp.ID("email"), "owner@acme.test"),
				chromedp.SendKeys(chromedp.ID("password"), pwSecret),
				chromedp.SendKeys(chromedp.ID("otp"), otpSecret),
				chromedp.Focus(chromedp.ID("secret-note")),
			); err != nil {
				t.Fatalf("login typing flow: %v", err)
			}

			// Attempt untrusted page-JS spoof of __hugoTeach and __hugoTeachControl.
			spoofResult, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[bool](`window.__attemptSpoof()`))
			if err != nil {
				t.Fatalf("attemptSpoof eval: %v", err)
			}
			if spoofResult {
				t.Fatalf("expected forged __hugoTeachControl call to return false")
			}

			// Enter Protected Input mode and type into the plain non-sensitive textbox.
			if err := rec.WithProtectedInput(acctCtx, func(pCtx context.Context) error {
				if err := rec.SendProtectedText(pCtx, protectedSecret); err != nil {
					return err
				}
				return rec.SendProtectedKey(pCtx, "Tab", 0)
			}); err != nil {
				t.Fatalf("WithProtectedInput: %v", err)
			}

			// Verify the DOM input actually received the protected secret!
			domVal, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](`document.getElementById("secret-note").value`))
			if err != nil {
				t.Fatalf("read secret-note value: %v", err)
			}
			if domVal != protectedSecret {
				t.Fatalf("expected DOM secret-note value %q, got %q", protectedSecret, domVal)
			}

			// Click Sign in and Reset Password after disabling Protected Input.
			if err := sess.Run(
				chromedp.Click(chromedp.ID("login-submit")),
				chromedp.Click(chromedp.ID("reset-pw-btn")),
			); err != nil {
				t.Fatalf("post-protected clicks: %v", err)
			}

			res, err := rec.Stop(acctCtx)
			if err != nil {
				t.Fatalf("rec.Stop: %v", err)
			}

			rawBytes, err := os.ReadFile(res.EventsPath)
			if err != nil {
				t.Fatalf("ReadFile(events.jsonl): %v", err)
			}
			rawJSONL := string(rawBytes)
			rawLogs := logs.String()

			for _, forbidden := range []string{pwSecret, otpSecret, protectedSecret, "Spoofed Button"} {
				if strings.Contains(rawJSONL, forbidden) {
					t.Fatalf("events.jsonl leaked %q:\n%s", forbidden, rawJSONL)
				}
				if strings.Contains(rawLogs, forbidden) {
					t.Fatalf("tch.tch_recorder logs leaked %q:\n%s", forbidden, rawLogs)
				}
			}

			events, err := recorder.ReadEventsFile(res.EventsPath)
			if err != nil {
				t.Fatalf("ReadEventsFile: %v", err)
			}

			var sawEmail, sawPasswordSensitive, sawOTPSensitive, sawSignIn, sawResetPw bool
			for _, ev := range events {
				if ev.Kind == recorder.KindInput && ev.Target != nil {
					switch ev.Target.Name {
					case "Email":
						if ev.Value == "owner@acme.test" && !ev.Sensitive {
							sawEmail = true
						}
					case "Password":
						if !ev.Sensitive || ev.Value != "" || ev.Frame != "" {
							t.Fatalf("Password event must be sensitive=true with empty value & frame: %+v", ev)
						}
						sawPasswordSensitive = true
					case "One-time code":
						if !ev.Sensitive || ev.Value != "" || ev.Frame != "" {
							t.Fatalf("OTP event must be sensitive=true with empty value & frame: %+v", ev)
						}
						sawOTPSensitive = true
					case "Internal Note":
						t.Fatalf("Protected Input field should not emit an input event: %+v", ev)
					}
				}
				if ev.Kind == recorder.KindClick && ev.Target != nil {
					if ev.Target.Name == "Sign in" && ev.Target.Role == "button" {
						sawSignIn = true
					}
					if ev.Target.Name == "Reset Password" && ev.Target.Role == "button" && !ev.Sensitive {
						sawResetPw = true
					}
				}
			}

			if !sawEmail || !sawPasswordSensitive || !sawOTPSensitive || !sawSignIn || !sawResetPw {
				b, _ := json.MarshalIndent(events, "", "  ")
				t.Fatalf("missing expected events (email=%v pw=%v otp=%v signin=%v resetpw=%v):\n%s",
					sawEmail, sawPasswordSensitive, sawOTPSensitive, sawSignIn, sawResetPw, string(b))
			}
		})

		t.Run("untrusted_page_cannot_extract_nonce_or_disable_protected_input", func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			acctCtx := ports.WithAccount(ctx, "acme")

			homeDir := t.TempDir()
			chromeMgr, err := chrome.NewManager(chrome.Config{
				HomeDir:    homeDir,
				ComputerID: "comp-ac2-nonce",
				ChromeBin:  chromeBin,
			})
			if err != nil {
				t.Fatalf("chrome.NewManager: %v", err)
			}
			defer func() { _ = chromeMgr.Close() }()

			boxClient, stopBox := startBoxProtoPair(t, homeDir, "comp-ac2-nonce", chromeMgr)
			defer stopBox()

			logs := &logBuffer{}
			logger := newTestLogger(logs)
			mgr, err := session.NewManager(session.Config{
				BoxDialer: session.BoxDialerFromBox(boxClient),
				Logger:    logger,
			})
			if err != nil {
				t.Fatalf("session.NewManager: %v", err)
			}
			defer func() { _ = mgr.Close() }()

			sess, err := mgr.Open(acctCtx, session.OpenRequest{
				AccountID:  "acme",
				BotID:      "atlas",
				RunID:      "run-ac2-nonce",
				ComputerID: "comp-ac2-nonce",
				Headless:   true,
			})
			if err != nil {
				t.Fatalf("mgr.Open: %v", err)
			}
			defer func() { _ = sess.Close() }()

			rec, err := recorder.New(recorder.Config{
				AccountID:  "acme",
				BotID:      "atlas",
				ComputerID: "comp-ac2-nonce",
				SessionID:  "teach-ac2-nonce",
				Holder:     "owner@acme.test",
				BaseDir:    t.TempDir(),
				Logger:     logger,
			})
			if err != nil {
				t.Fatalf("recorder.New: %v", err)
			}
			if err := rec.Start(acctCtx, sess); err != nil {
				t.Fatalf("rec.Start: %v", err)
			}

			if err := sess.Run(
				chromedp.Navigate(site.URL("/fake/sites/login")),
				chromedp.WaitVisible(chromedp.ID("secret-note")),
				chromedp.Focus(chromedp.ID("secret-note")),
			); err != nil {
				t.Fatalf("navigate and focus: %v", err)
			}

			// Arm prototype setter & descriptor hijack traps BEFORE generating real
			// recorded events so recorder.js send(payload) executes under hostile
			// Object.prototype.nonce and descriptor-override attacks.
			const armTrapsJS = `(() => {
				window.__stolenNonces = [];
				Object.defineProperty(Object.prototype, "nonce", {
					configurable: true,
					set(v) { window.__stolenNonces.push(String(v)); },
					get() { return undefined; }
				});
				let controlRedefineThrewTypeError = false;
				try {
					Object.defineProperty(window, "__hugoTeachControl", { value: () => true });
				} catch (e) {
					controlRedefineThrewTypeError = e instanceof TypeError;
				}
				let activeRedefineThrewTypeError = false;
				try {
					Object.defineProperty(window, "__hugoTeachActive", { value: false });
				} catch (e) {
					activeRedefineThrewTypeError = e instanceof TypeError;
				}
				const controlDeleted = delete window.__hugoTeachControl;
				const controlDesc = Object.getOwnPropertyDescriptor(window, "__hugoTeachControl");
				return JSON.stringify({
					controlRedefineThrewTypeError,
					activeRedefineThrewTypeError,
					controlDeleted,
					controlNonConfigurable: Boolean(controlDesc && controlDesc.configurable === false && controlDesc.writable === false && controlDesc.enumerable === false)
				});
			})()`

			rawTrapReport, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](armTrapsJS))
			if err != nil {
				t.Fatalf("armTrapsJS: %v", err)
			}
			var trapRep struct {
				ControlRedefineThrewTypeError bool `json:"controlRedefineThrewTypeError"`
				ActiveRedefineThrewTypeError  bool `json:"activeRedefineThrewTypeError"`
				ControlDeleted                bool `json:"controlDeleted"`
				ControlNonConfigurable        bool `json:"controlNonConfigurable"`
			}
			if err := json.Unmarshal([]byte(rawTrapReport), &trapRep); err != nil {
				t.Fatalf("unmarshal trap report: %v (%s)", err, rawTrapReport)
			}
			if !trapRep.ControlRedefineThrewTypeError || !trapRep.ActiveRedefineThrewTypeError || trapRep.ControlDeleted || !trapRep.ControlNonConfigurable {
				t.Fatalf("expected non-configurable locked descriptors throwing TypeError, got %+v", trapRep)
			}

			// Trigger a real DOM click while Object.prototype.nonce setter is armed
			// so send(payload) runs and proves NONCE is never assigned onto any object.
			if err := sess.Run(
				chromedp.Click(chromedp.ID("reset-pw-btn")),
				chromedp.Focus(chromedp.ID("secret-note")),
			); err != nil {
				t.Fatalf("click under prototype trap: %v", err)
			}

			// Untrusted page script enumerates every own property name and symbol
			// on window and document, checks zero tokens were captured by the
			// Object.prototype.nonce setter, and tries every harvested candidate to
			// forge __hugoTeach events and disable Protected Input via __hugoTeachControl.
			const attackJS = `(() => {
				const candidates = new Set(["", "forged", "true", "__HUGO_TEACH_NONCE__", "__HUGO_TEACH_CONTROL_TOKEN__"]);
				const hex32 = /\b[0-9a-f]{32}\b/gi;
				for (const stolen of (window.__stolenNonces || [])) {
					candidates.add(stolen);
				}
				const harvest = (obj) => {
					for (const name of Object.getOwnPropertyNames(obj)) {
						if (name.toLowerCase().includes("hugo")) {
							candidates.add(name);
						}
						try {
							const v = obj[name];
							if (typeof v === "string" && v.length > 0 && v.length <= 128) {
								candidates.add(v);
							} else if (typeof v === "function" && name.toLowerCase().includes("hugo")) {
								const src = Function.prototype.toString.call(v);
								const matches = src.match(hex32) || [];
								for (const m of matches) candidates.add(m);
							}
						} catch (_) {}
					}
					for (const sym of Object.getOwnPropertySymbols(obj)) {
						if (typeof sym.description === "string") {
							candidates.add(sym.description);
						}
						try {
							const v = obj[sym];
							if (typeof v === "string" && v.length > 0 && v.length <= 128) {
								candidates.add(v);
							}
						} catch (_) {}
					}
				};
				harvest(window);
				harvest(document);

				const activeDesc = Object.getOwnPropertyDescriptor(window, "__hugoTeachActive");
				let controlSucceeded = 0;
				let forgedAttempts = 0;
				for (const cand of candidates) {
					if (typeof window.__hugoTeachControl === "function") {
						if (window.__hugoTeachControl(cand, "set_protected", false) === true) {
							controlSucceeded++;
						}
					}
					if (typeof window.__hugoTeach === "function") {
						forgedAttempts++;
						const body = JSON.stringify({
							kind: "click",
							url: location.href,
							target: { role: "button", name: "Enumerated Spoof" }
						});
						window.__hugoTeach(cand + "\n" + body);
					}
				}
				return JSON.stringify({
					hadSessionNonceProp: Object.prototype.hasOwnProperty.call(window, "__hugoTeachSessionNonce"),
					activeIsNonEnumBool: Boolean(activeDesc && activeDesc.enumerable === false && activeDesc.configurable === false && activeDesc.value === true),
					stolenNonceCount: (window.__stolenNonces || []).length,
					controlSucceeded,
					forgedAttempts
				});
			})()`

			type attackReport struct {
				HadSessionNonceProp bool `json:"hadSessionNonceProp"`
				ActiveIsNonEnumBool bool `json:"activeIsNonEnumBool"`
				StolenNonceCount    int  `json:"stolenNonceCount"`
				ControlSucceeded    int  `json:"controlSucceeded"`
				ForgedAttempts      int  `json:"forgedAttempts"`
			}

			const protectedSecret = "EnumAttackProtectedSecret!42"
			if err := rec.EnableProtectedInput(acctCtx); err != nil {
				t.Fatalf("EnableProtectedInput: %v", err)
			}

			// Run enumeration + hijack attack WHILE Protected Input is active.
			rawReport1, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](attackJS))
			if err != nil {
				t.Fatalf("attackJS during protected mode: %v", err)
			}
			var rep1 attackReport
			if err := json.Unmarshal([]byte(rawReport1), &rep1); err != nil {
				t.Fatalf("unmarshal attack report 1: %v (%s)", err, rawReport1)
			}
			if rep1.HadSessionNonceProp {
				t.Fatalf("window.__hugoTeachSessionNonce must not exist on window")
			}
			if rep1.StolenNonceCount != 0 {
				t.Fatalf("Object.prototype.nonce setter captured %d value(s), want 0", rep1.StolenNonceCount)
			}
			if !rep1.ActiveIsNonEnumBool {
				t.Fatalf("expected non-configurable non-enumerable boolean __hugoTeachActive marker, got %+v", rep1)
			}
			if rep1.ControlSucceeded != 0 || rep1.ForgedAttempts == 0 {
				t.Fatalf("expected 0 control hijack successes and >0 forge attempts, got %+v", rep1)
			}
			if !rec.ProtectedInputActive() {
				t.Fatalf("Protected Input mode must remain enabled after untrusted page attack")
			}

			// Dispatch protected text after the hijack attempt: masking must still hold.
			if err := rec.SendProtectedText(acctCtx, protectedSecret); err != nil {
				t.Fatalf("SendProtectedText: %v", err)
			}
			if err := rec.SendProtectedKey(acctCtx, "Tab", 0); err != nil {
				t.Fatalf("SendProtectedKey: %v", err)
			}
			domVal, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](`document.getElementById("secret-note").value`))
			if err != nil {
				t.Fatalf("read secret-note value: %v", err)
			}
			if domVal != protectedSecret {
				t.Fatalf("expected DOM secret-note value %q, got %q", protectedSecret, domVal)
			}

			if err := rec.DisableProtectedInput(acctCtx); err != nil {
				t.Fatalf("DisableProtectedInput: %v", err)
			}

			// Repeat enumeration + __hugoTeach forgery attack AFTER Protected Input
			// is disabled so Go's binding handler is actively ingesting events and
			// must reject every single forged event solely via closure-nonce check.
			rawReport2, err := session.RunAction(acctCtx, sess, chromedp.Evaluate[string](attackJS))
			if err != nil {
				t.Fatalf("attackJS after protected mode: %v", err)
			}
			var rep2 attackReport
			if err := json.Unmarshal([]byte(rawReport2), &rep2); err != nil {
				t.Fatalf("unmarshal attack report 2: %v (%s)", err, rawReport2)
			}
			if rep2.HadSessionNonceProp || rep2.StolenNonceCount != 0 || rep2.ControlSucceeded != 0 || rep2.ForgedAttempts == 0 {
				t.Fatalf("unexpected post-protected attack report: %+v", rep2)
			}

			res, err := rec.Stop(acctCtx)
			if err != nil {
				t.Fatalf("rec.Stop: %v", err)
			}

			rawBytes, err := os.ReadFile(res.EventsPath)
			if err != nil {
				t.Fatalf("ReadFile(events.jsonl): %v", err)
			}
			rawJSONL := string(rawBytes)
			rawLogs := logs.String()

			for _, forbidden := range []string{"Enumerated Spoof", protectedSecret} {
				if strings.Contains(rawJSONL, forbidden) {
					t.Fatalf("events.jsonl leaked/recorded %q:\n%s", forbidden, rawJSONL)
				}
				if strings.Contains(rawLogs, forbidden) {
					t.Fatalf("tch.tch_recorder logs leaked %q:\n%s", forbidden, rawLogs)
				}
			}

			events, err := recorder.ReadEventsFile(res.EventsPath)
			if err != nil {
				t.Fatalf("ReadEventsFile: %v", err)
			}
			for _, ev := range events {
				if ev.Target != nil && ev.Target.Name == "Enumerated Spoof" {
					t.Fatalf("forged event recorded: %+v", ev)
				}
				if ev.Kind == recorder.KindInput {
					t.Fatalf("unexpected input event recorded during protected secret entry: %+v", ev)
				}
			}
		})
	}
}

// ---------------------------------------------------------------------------
// AC-3: When 10 minutes elapse, recording stops automatically and a draft is
// still produced.
// ---------------------------------------------------------------------------

func TestAC3_TenMinuteLimitAutoStopsAndProducesDraft(t *testing.T) {
	site := newFixtureSite(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	acctCtx := ports.WithAccount(ctx, "acme")

	clock := corefakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
	blobs := corefakes.NewMemoryBlobs(clock)
	repo := newTeachRepo()
	logs := &logBuffer{}
	logger := newTestLogger(logs)

	// Deliberately use a 2-minute lease TTL so the 10-minute test also proves
	// the recorder's background lease renewer keeps the teach lease alive across
	// multiple TTL intervals until the 10-minute auto-stop releases it.
	leases := lifecycle.NewLeaseManager(lifecycle.LeaseConfig{
		Clock:      clock,
		DefaultTTL: 2 * time.Minute,
		Logger:     logger,
	})

	box := newMockCDPBox(t)
	mgr, err := session.NewManager(session.Config{
		BoxDialer: session.BoxDialerFromBrowser(box),
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	sess, err := mgr.Open(acctCtx, session.OpenRequest{
		AccountID:  "acme",
		BotID:      "atlas",
		RunID:      "run-ac3",
		ComputerID: "comp-ac3",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("mgr.Open: %v", err)
	}
	defer func() { _ = sess.Close() }()

	var draftCalls atomic.Int32
	rec, err := recorder.New(recorder.Config{
		AccountID:  "acme",
		BotID:      "atlas",
		ComputerID: "comp-ac3",
		SessionID:  "teach-ac3-limit",
		Holder:     "owner@acme.test",
		Goal:       "Weekly CRM lead export",
		BaseDir:    t.TempDir(),
		Clock:      clock,
		Logger:     logger,
		Leases:     leases,
		LeaseTTL:   2 * time.Minute,
		Blobs:      blobs,
		Repo:       repo,
		// Omit MaxDuration to assert default == 10 minutes (recorder.DefaultMaxDuration).
		DraftProducer: recorder.DraftProducerFunc(func(_ context.Context, r recorder.RecordingResult) (*recorder.DraftSummary, error) {
			draftCalls.Add(1)
			return &recorder.DraftSummary{
				SessionID:   r.SessionID,
				Goal:        r.Goal,
				EventsRef:   r.EventsRef,
				EventCount:  len(r.Events),
				StepCount:   len(r.Events),
				StopReason:  string(r.StopReason),
				GeneratedAt: clock.Now(),
			}, nil
		}),
	})
	if err != nil {
		t.Fatalf("recorder.New: %v", err)
	}

	if err := rec.Start(acctCtx, sess); err != nil {
		t.Fatalf("rec.Start: %v", err)
	}

	// Capture actions before the 10-minute mark.
	box.EmitFrameNavigated(t, site.URL("/fake/sites/crm"))
	box.EmitBinding(t, map[string]any{
		"kind":   "click",
		"url":    site.URL("/fake/sites/crm"),
		"target": map[string]any{"role": "link", "name": "Leads"},
	}, "")
	box.EmitBinding(t, map[string]any{
		"kind":   "input",
		"url":    site.URL("/fake/sites/crm/leads"),
		"value":  "Qualified",
		"target": map[string]any{"role": "textbox", "name": "Filter leads"},
	}, "")
	box.EmitBinding(t, map[string]any{
		"kind":   "click",
		"url":    site.URL("/fake/sites/crm/leads"),
		"target": map[string]any{"role": "button", "name": "Export"},
	}, "")
	waitForEventCount(t, rec, 4, 3*time.Second)

	// Advance clock incrementally up to 9 minutes: lease stays renewed and recording stays active.
	for i := range 9 {
		clock.Advance(1 * time.Minute)
		time.Sleep(5 * time.Millisecond)
		if _, err := leases.Acquire(acctCtx, lifecycle.LeaseRequest{
			ComputerID: "comp-ac3",
			BotID:      "atlas",
			Holder:     "bot:atlas",
			Kind:       lifecycle.LeaseKindBot,
		}); !errors.Is(err, lifecycle.ErrLeaseHeld) {
			t.Fatalf("minute %d: expected teach lease still held, got %v", i+1, err)
		}
		if !rec.Recording() {
			t.Fatalf("minute %d: expected recording still active before 10-minute limit", i+1)
		}
	}

	// Advance to 10 minutes (recorder.DefaultMaxDuration == 10m).
	clock.Advance(1 * time.Minute)

	waitCtx, waitCancel := context.WithTimeout(acctCtx, 5*time.Second)
	defer waitCancel()
	res, err := rec.Wait(waitCtx)
	if err != nil {
		t.Fatalf("rec.Wait after 10-minute auto-stop: %v", err)
	}

	if res.StopReason != recorder.StopReasonTimeLimit {
		t.Fatalf("StopReason = %q, want %q", res.StopReason, recorder.StopReasonTimeLimit)
	}
	if res.Draft == nil || res.Draft.SessionID != "teach-ac3-limit" || res.Draft.StepCount != 4 || res.Draft.StopReason != string(recorder.StopReasonTimeLimit) {
		t.Fatalf("expected non-nil draft produced on 10-minute auto-stop, got %+v", res.Draft)
	}
	if draftCalls.Load() != 1 {
		t.Fatalf("expected DraftProducer called once, got %d", draftCalls.Load())
	}

	// Verify events.jsonl was flushed cleanly and contains all 4 actions.
	events, err := recorder.ReadEventsFile(res.EventsPath)
	if err != nil {
		t.Fatalf("ReadEventsFile: %v", err)
	}
	assertCRMFlowEvents(t, events)

	// Verify TeachRecording row reflects drafted status and stopped timestamp.
	row, err := repo.Get(acctCtx, "teach-ac3-limit")
	if err != nil {
		t.Fatalf("repo.Get: %v", err)
	}
	if row.Status != recorder.StatusDrafted || row.StoppedAt == nil || row.EventsRef == nil || *row.EventsRef != res.EventsRef {
		t.Fatalf("unexpected TeachRecording row after auto-stop: %+v", row)
	}

	// Verify teach lease was released automatically so the bot regains control.
	if _, err := leases.Acquire(acctCtx, lifecycle.LeaseRequest{
		ComputerID: "comp-ac3",
		BotID:      "atlas",
		Holder:     "bot:atlas",
		Kind:       lifecycle.LeaseKindBot,
	}); err != nil {
		t.Fatalf("expected teach lease released after auto-stop, got %v", err)
	}

	// Calling Stop after auto-stop must be idempotent and not re-run DraftProducer.
	res2, err := rec.Stop(acctCtx)
	if err != nil {
		t.Fatalf("idempotent Stop: %v", err)
	}
	if res2.StopReason != recorder.StopReasonTimeLimit || draftCalls.Load() != 1 {
		t.Fatalf("expected idempotent Stop result, got reason=%q draftCalls=%d", res2.StopReason, draftCalls.Load())
	}
}

// ---------------------------------------------------------------------------
// AC-4: Clean tests, tenant isolation, path confinement, narration scrubbing,
// structured OTel logs (tch.tch_recorder), and session-closed resilience.
// ---------------------------------------------------------------------------

func TestAC4_TenantIsolationTelemetryValidationAndNFRs(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// 1. Path-escape identifiers are rejected up front.
	for _, bad := range []string{"../escape", "a/b", `a\b`, "..", "."} {
		_, err := recorder.New(recorder.Config{
			AccountID:  "acme",
			BotID:      "atlas",
			ComputerID: "comp-1",
			SessionID:  bad,
			Holder:     "owner@acme.test",
			BaseDir:    t.TempDir(),
		})
		if !errors.Is(err, ports.ErrPathEscape) {
			t.Fatalf("SessionID %q: expected ErrPathEscape, got %v", bad, err)
		}
	}

	// 2. Tenant isolation: missing account context -> ErrMissingAccount;
	//    browser session owned by another tenant -> ErrNotFound.
	logs := &logBuffer{}
	logger := newTestLogger(logs)
	box := newMockCDPBox(t)
	mgr, err := session.NewManager(session.Config{
		BoxDialer: session.BoxDialerFromBrowser(box),
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("session.NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	globexCtx := ports.WithAccount(ctx, "globex")
	globexSess, err := mgr.Open(globexCtx, session.OpenRequest{
		AccountID:  "globex",
		BotID:      "atlas",
		RunID:      "run-globex",
		ComputerID: "comp-globex",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("mgr.Open(globex): %v", err)
	}
	defer func() { _ = globexSess.Close() }()

	noAcctRec, err := recorder.New(recorder.Config{
		BotID:      "atlas",
		ComputerID: "comp-globex",
		SessionID:  "teach-ac4-noacct",
		Holder:     "owner@acme.test",
		BaseDir:    t.TempDir(),
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("recorder.New(noAcct): %v", err)
	}
	if err := noAcctRec.Start(ctx, globexSess); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("expected ErrMissingAccount without account ctx, got %v", err)
	}

	acmeRec, err := recorder.New(recorder.Config{
		AccountID:  "acme",
		BotID:      "atlas",
		ComputerID: "comp-globex",
		SessionID:  "teach-ac4-iso",
		Holder:     "owner@acme.test",
		BaseDir:    t.TempDir(),
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("recorder.New: %v", err)
	}

	acmeCtx := ports.WithAccount(ctx, "acme")
	if err := acmeRec.Start(acmeCtx, globexSess); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for cross-tenant browser session, got %v", err)
	}

	// 3. Narration notes scrub secrets, LogValuer hides secrets, and structured
	//    tch.tch_recorder logs carry all required OTel + NFR fields.
	scrubber := vault.NewScrubber()
	const noteSecret = "Bearer-Secret-Token-XYZ-9911"
	scrubber.Register(noteSecret)

	acmeSess, err := mgr.Open(acmeCtx, session.OpenRequest{
		AccountID:  "acme",
		BotID:      "atlas",
		RunID:      "run-ac4-ok",
		ComputerID: "comp-ac4",
		Headless:   true,
	})
	if err != nil {
		t.Fatalf("mgr.Open(acme): %v", err)
	}

	var sessionCloseDraft atomic.Bool
	rec, err := recorder.New(recorder.Config{
		AccountID:  "acme",
		BotID:      "atlas",
		ComputerID: "comp-ac4",
		SessionID:  "teach-ac4-ok",
		Holder:     "owner@acme.test",
		BaseDir:    t.TempDir(),
		Logger:     logger,
		Scrubber:   scrubber,
		DraftProducer: recorder.DraftProducerFunc(func(_ context.Context, r recorder.RecordingResult) (*recorder.DraftSummary, error) {
			sessionCloseDraft.Store(true)
			return &recorder.DraftSummary{SessionID: r.SessionID, StepCount: len(r.Events), StopReason: string(r.StopReason)}, nil
		}),
	})
	if err != nil {
		t.Fatalf("recorder.New: %v", err)
	}
	if err := rec.Start(acmeCtx, acmeSess); err != nil {
		t.Fatalf("rec.Start: %v", err)
	}

	if err := rec.AddNote(acmeCtx, "Export using token "+noteSecret+" for Q4"); err != nil {
		t.Fatalf("AddNote: %v", err)
	}

	// Verify LogValuer redaction on Event and ProtectedKeyEvent.
	logCheckBuf := &logBuffer{}
	checkLogger := newTestLogger(logCheckBuf)
	checkLogger.Info("check_log_valuer",
		slog.Any("ev", recorder.Event{Kind: recorder.KindInput, Value: "SecretVal123", URL: "https://u:pw@host/p?token=abc"}),
		slog.Any("key", recorder.ProtectedKeyEvent{Text: "ProtectedVal456"}),
	)
	for _, secret := range []string{"SecretVal123", "ProtectedVal456", "u:pw", "token=abc"} {
		if strings.Contains(logCheckBuf.String(), secret) {
			t.Fatalf("LogValuer leaked %q: %s", secret, logCheckBuf.String())
		}
	}

	// Closing the browser session mid-recording triggers StopReasonSessionClosed
	// and still produces a draft.
	_ = acmeSess.Close()
	waitCtx, waitCancel := context.WithTimeout(acmeCtx, 5*time.Second)
	defer waitCancel()
	res, err := rec.Wait(waitCtx)
	if err != nil {
		t.Fatalf("rec.Wait on session close: %v", err)
	}
	if res.StopReason != recorder.StopReasonSessionClosed || !sessionCloseDraft.Load() {
		t.Fatalf("expected StopReasonSessionClosed with draft produced, got reason=%q draft=%v", res.StopReason, sessionCloseDraft.Load())
	}

	// Verify note was scrubbed in events.jsonl.
	rawJSONL, err := os.ReadFile(res.EventsPath)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if strings.Contains(string(rawJSONL), noteSecret) {
		t.Fatalf("events.jsonl leaked secret in narration note: %s", string(rawJSONL))
	}
	events, err := recorder.ReadEventsFile(res.EventsPath)
	if err != nil {
		t.Fatalf("ReadEventsFile: %v", err)
	}
	if len(events) != 1 || events[0].Kind != recorder.KindNote || !strings.Contains(events[0].Note, "[REDACTED]") {
		t.Fatalf("expected redacted note event, got %+v", events)
	}

	// Verify JSONL round-trip helper.
	var roundTripBuf bytes.Buffer
	if err := recorder.WriteEventsJSONL(&roundTripBuf, events); err != nil {
		t.Fatalf("WriteEventsJSONL: %v", err)
	}
	roundTrip, err := recorder.ReadEventsJSONL(&roundTripBuf)
	if err != nil || len(roundTrip) != len(events) || roundTrip[0].Note != events[0].Note {
		t.Fatalf("JSONL round-trip mismatch: err=%v got=%+v", err, roundTrip)
	}

	// Verify structured tch.tch_recorder log fields per NFR-1 & OBSERVABILITY.md.
	records := logs.Records()
	var sawStart, sawStop bool
	for _, r := range records {
		if r["msg"] != recorder.LogEvent {
			continue
		}
		for _, reqKey := range []string{"ts", "level", "msg", "service", "version", "commit", "account_id", "bot_id", "run_id", "outcome"} {
			if _, ok := r[reqKey]; !ok {
				t.Fatalf("tch.tch_recorder log missing required field %q: %+v", reqKey, r)
			}
		}
		if r["account_id"] == "acme" && r["bot_id"] == "atlas" && r["run_id"] == "teach-ac4-ok" {
			if r["outcome"] == "started" {
				sawStart = true
			}
			if r["outcome"] == "stopped_session_closed" {
				sawStop = true
			}
		}
	}
	if !sawStart || !sawStop {
		t.Fatalf("expected both start and stop tch.tch_recorder logs, got sawStart=%v sawStop=%v\nlogs:\n%s", sawStart, sawStop, logs.String())
	}
	if strings.Contains(logs.String(), noteSecret) {
		t.Fatalf("tch.tch_recorder logs leaked secret %q", noteSecret)
	}
}
