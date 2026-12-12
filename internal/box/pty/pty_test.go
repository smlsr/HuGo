// Ticket: BOX-PTY
package pty_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/hugo-ai/hugo/internal/box/pty"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func testEnvForHugoWhoami(t *testing.T) map[string]string {
	t.Helper()
	env := map[string]string{
		"PS1": "$ ",
	}
	if u, err := user.Current(); err == nil && u.Username == "hugo" {
		return env
	}
	// Outside the hugo-computer container image (where USER hugo runs), provide
	// a deterministic whoami shim on PATH while still exercising a real OS PTY
	// and real shell execution.
	binDir := t.TempDir()
	whoamiPath := filepath.Join(binDir, "whoami")
	script := "#!/bin/sh\necho hugo\n"
	if err := os.WriteFile(whoamiPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write whoami shim: %v", err)
	}
	env["PATH"] = binDir + string(os.PathListSeparator) + os.Getenv("PATH")
	return env
}

func readUntilContains(t *testing.T, ch <-chan ports.PTYChunk, needle string, timeout time.Duration) string {
	t.Helper()
	var buf strings.Builder
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for {
		select {
		case chunk, ok := <-ch:
			if !ok {
				t.Fatalf("pty output closed before seeing %q; got %q", needle, buf.String())
			}
			buf.Write(chunk.Data)
			if strings.Contains(buf.String(), needle) {
				return buf.String()
			}
		case <-timer.C:
			t.Fatalf("timed out waiting for %q in pty output; got %q", needle, buf.String())
		}
	}
}

// TestAC1_PTYWhoamiEchoesHugo covers BOX-PTY AC-1:
// Given a PTY session, when `whoami` is typed, then `hugo` is echoed back.
// Also verifies live TIOCSWINSZ resize, HUGO_BOX_TOKEN stripping, structured
// audit start/end events with actor, and zero content leakage in logs.
func TestAC1_PTYWhoamiEchoesHugo(t *testing.T) {
	t.Setenv("HUGO_BOX_TOKEN", "box_tok_secret_must_not_leak_in_pty")

	homeDir := t.TempDir()
	audit := pty.NewMemoryAuditSink()
	var logBuf bytes.Buffer
	logger := telemetry.NewLogger(
		"hugo-boxd",
		telemetry.WithLogOutput(&logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	svc, err := pty.NewService(pty.Config{
		HomeDir:   homeDir,
		Shell:     []string{"/bin/sh"},
		Env:       testEnvForHugoWhoami(t),
		Audit:     audit,
		AccountID: "acct_acme",
		BotID:     "bot_atlas",
		RunID:     "run_01",
		Logger:    logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	ctx := context.Background()
	sess, err := svc.Open(ctx, ports.PTYOpenRequest{
		Actor: "owner@acme.test",
		Cols:  80,
		Rows:  24,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if _, err := sess.Write([]byte("whoami\n")); err != nil {
		t.Fatalf("Write whoami: %v", err)
	}
	out := readUntilContains(t, sess.Output(), "hugo", 5*time.Second)
	if !strings.Contains(out, "hugo") {
		t.Fatalf("expected hugo in PTY output, got %q", out)
	}

	// Verify HUGO_BOX_TOKEN was stripped from the PTY shell environment.
	if _, err := sess.Write([]byte("printf 'TOK=[%s]\\n' \"$HUGO_BOX_TOKEN\"\n")); err != nil {
		t.Fatalf("Write env check: %v", err)
	}
	readUntilContains(t, sess.Output(), "TOK=[]", 5*time.Second)

	// Verify live resize updates the kernel PTY dimensions (TIOCGWINSZ).
	res, err := svc.Resize(ctx, ports.PTYResizeRequest{
		SessionID: sess.ID(),
		Cols:      132,
		Rows:      40,
	})
	if err != nil {
		t.Fatalf("Resize: %v", err)
	}
	if res.Cols != 132 || res.Rows != 40 {
		t.Fatalf("Resize result = %dx%d, want 132x40", res.Cols, res.Rows)
	}
	gotCols, gotRows, err := sess.Size()
	if err != nil {
		t.Fatalf("Session.Size: %v", err)
	}
	if gotCols != 132 || gotRows != 40 {
		t.Fatalf("kernel PTY size = %dx%d, want 132x40", gotCols, gotRows)
	}

	if err := sess.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	events := audit.Events()
	if len(events) != 2 {
		t.Fatalf("audit event count = %d, want 2: %+v", len(events), events)
	}
	if events[0].Kind != pty.AuditKindStart || events[0].Action != pty.AuditActionStart || events[0].Actor != "owner@acme.test" {
		t.Fatalf("unexpected start audit event: %+v", events[0])
	}
	if events[1].Kind != pty.AuditKindEnd || events[1].Action != pty.AuditActionEnd || events[1].Actor != "owner@acme.test" {
		t.Fatalf("unexpected end audit event: %+v", events[1])
	}
	if events[1].Reason != pty.CloseReasonClientClose {
		t.Fatalf("end reason = %q, want %q", events[1].Reason, pty.CloseReasonClientClose)
	}

	logs := logBuf.String()
	if !strings.Contains(logs, "box.box_pty") {
		t.Fatalf("expected box.box_pty log entry, got %s", logs)
	}
	if strings.Contains(logs, "box_tok_secret_must_not_leak_in_pty") {
		t.Fatalf("secret token leaked into logs: %s", logs)
	}
}

// TestAC2_PTYIdleCloseAfter30MinutesWritesAuditEnd covers BOX-PTY AC-2:
// Given 30 idle minutes, when the timer fires, then the session closes and
// an audit end event is written.
func TestAC2_PTYIdleCloseAfter30MinutesWritesAuditEnd(t *testing.T) {
	homeDir := t.TempDir()
	start := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	clk := fakes.NewFakeClock(start)
	audit := pty.NewMemoryAuditSink()

	svc, err := pty.NewService(pty.Config{
		HomeDir: homeDir,
		Shell:   []string{"/bin/sh"},
		Clock:   clk,
		Audit:   audit,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := svc.Open(ctx, ports.PTYOpenRequest{
		Actor: "owner@acme.test",
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if svc.ActiveCount() != 1 {
		t.Fatalf("ActiveCount = %d, want 1", svc.ActiveCount())
	}

	// Wait for the initial 30-minute idle timer to arm on the fake clock.
	if err := clk.WaitForWaiters(ctx, 1); err != nil {
		t.Fatalf("WaitForWaiters(1): %v", err)
	}

	// Advance 20 minutes and send user activity: session must stay open and extend the deadline.
	clk.Advance(20 * time.Minute)
	if _, err := sess.Write([]byte("echo alive\n")); err != nil {
		t.Fatalf("Write activity: %v", err)
	}

	// Advance 10 minutes (30m since open, only 10m since last input): initial timer fires and
	// re-arms a single 20-minute timer without closing the session.
	clk.Advance(10 * time.Minute)
	if err := clk.WaitForWaiters(ctx, 1); err != nil {
		t.Fatalf("WaitForWaiters(1) after re-arm: %v", err)
	}
	if svc.ActiveCount() != 1 {
		t.Fatalf("ActiveCount after 10m post-activity = %d, want 1", svc.ActiveCount())
	}

	// Advance final 20 minutes to reach 30 idle minutes since last input.
	clk.Advance(20 * time.Minute)

	res := sess.Wait()
	if res.CloseReason != pty.CloseReasonIdleTimeout {
		t.Fatalf("CloseReason = %q, want %q", res.CloseReason, pty.CloseReasonIdleTimeout)
	}
	if svc.ActiveCount() != 0 {
		t.Fatalf("ActiveCount after idle close = %d, want 0", svc.ActiveCount())
	}

	events := audit.Events()
	if len(events) != 2 {
		t.Fatalf("audit event count = %d, want 2: %+v", len(events), events)
	}
	if events[0].Kind != pty.AuditKindStart || events[0].Actor != "owner@acme.test" {
		t.Fatalf("unexpected start audit event: %+v", events[0])
	}
	if events[1].Kind != pty.AuditKindEnd || events[1].Actor != "owner@acme.test" {
		t.Fatalf("unexpected end audit event: %+v", events[1])
	}
	if events[1].Reason != pty.CloseReasonIdleTimeout {
		t.Fatalf("audit end reason = %q, want %q", events[1].Reason, pty.CloseReasonIdleTimeout)
	}
	if events[1].DurationMs != int64((50 * time.Minute).Milliseconds()) {
		t.Fatalf("audit end duration_ms = %d, want %d", events[1].DurationMs, (50 * time.Minute).Milliseconds())
	}
}

type failingAuditSink struct {
	err error
}

func (f failingAuditSink) WriteAudit(_ context.Context, _ pty.AuditEvent) error {
	return f.err
}

// TestAC3_PTYRPCOverBoxTransportAndValidation covers BOX-PTY AC-3:
// Exercises the full pty.open / pty.input / pty.resize / pty.close RPC flow
// over boxproto.Server (WebSocket + yamux + JSON-RPC 2.0) as well as path
// confinement, input validation, and fail-closed audit start behavior.
func TestAC3_PTYRPCOverBoxTransportAndValidation(t *testing.T) {
	homeDir := t.TempDir()
	outsideDir := t.TempDir()
	escapeLink := filepath.Join(homeDir, "escape")
	if err := os.Symlink(outsideDir, escapeLink); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	audit := pty.NewMemoryAuditSink()
	svc, err := pty.NewService(pty.Config{
		HomeDir: homeDir,
		Shell:   []string{"/bin/sh"},
		Env:     testEnvForHugoWhoami(t),
		Audit:   audit,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })

	ctx := context.Background()

	// Validation & path confinement checks.
	if _, err := svc.Open(ctx, ports.PTYOpenRequest{Actor: "  "}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("empty actor err = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.Open(ctx, ports.PTYOpenRequest{Actor: "owner@acme.test", IdleTimeoutSeconds: -1}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("negative idle timeout err = %v, want ErrInvalidInput", err)
	}
	if _, err := svc.Open(ctx, ports.PTYOpenRequest{Actor: "owner@acme.test", Cwd: "../outside"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("relative escape err = %v, want ErrPathEscape", err)
	}
	if _, err := svc.Open(ctx, ports.PTYOpenRequest{Actor: "owner@acme.test", Cwd: outsideDir}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("absolute escape err = %v, want ErrPathEscape", err)
	}
	if _, err := svc.Open(ctx, ports.PTYOpenRequest{Actor: "owner@acme.test", Cwd: "escape"}); !errors.Is(err, ports.ErrPathEscape) {
		t.Fatalf("symlink escape err = %v, want ErrPathEscape", err)
	}
	if _, err := svc.Resize(ctx, ports.PTYResizeRequest{SessionID: "missing", Cols: 80, Rows: 24}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("missing session resize err = %v, want ErrNotFound", err)
	}

	// Audit start failure must fail closed and leak zero active sessions.
	failSvc, err := pty.NewService(pty.Config{
		HomeDir: homeDir,
		Shell:   []string{"/bin/sh"},
		Audit:   failingAuditSink{err: errors.New("audit disk full")},
	})
	if err != nil {
		t.Fatalf("NewService(failSvc): %v", err)
	}
	if _, err := failSvc.Open(ctx, ports.PTYOpenRequest{Actor: "owner@acme.test"}); err == nil {
		t.Fatalf("expected error when audit start fails")
	}
	if failSvc.ActiveCount() != 0 {
		t.Fatalf("failSvc.ActiveCount = %d, want 0", failSvc.ActiveCount())
	}

	// Full JSON-RPC 2.0 flow over boxproto.Server (WebSocket + yamux).
	const token = "box_tok_pty_rpc_test_12345"
	boxSrv, err := boxproto.NewServer(boxproto.ServerConfig{
		Token:   token,
		HomeDir: homeDir,
	})
	if err != nil {
		t.Fatalf("boxproto.NewServer: %v", err)
	}
	svc.Register(boxSrv)

	ts := httptest.NewServer(boxSrv.Handler())
	t.Cleanup(func() {
		_ = boxSrv.Close()
		ts.Close()
	})

	wsURL := "ws" + strings.TrimPrefix(ts.URL, "http") + "/box"
	sess := dialRawYamuxSession(t, wsURL, token)
	t.Cleanup(func() { _ = sess.Close() })

	// Open pty.open stream.
	openStream, err := sess.OpenStream()
	if err != nil {
		t.Fatalf("OpenStream(pty.open): %v", err)
	}
	defer func() { _ = openStream.Close() }()

	openParams, _ := json.Marshal(ports.PTYOpenRequest{
		Actor: "owner@acme.test",
		Cols:  80,
		Rows:  24,
	})
	writeTestFrame(t, openStream, ports.BoxRPCRequest{
		JSONRPC: ports.BoxRPCVersion,
		ID:      ports.NewBoxRPCNumberID(1),
		Method:  ports.BoxMethodPTYOpen,
		Params:  openParams,
	})

	// Read pty.started notification.
	startedFrame := readTestFrame(t, openStream)
	var startedNotif ports.BoxRPCRequest
	if err := json.Unmarshal(startedFrame, &startedNotif); err != nil {
		t.Fatalf("unmarshal pty.started: %v", err)
	}
	if startedNotif.Method != pty.NotifyPTYStarted {
		t.Fatalf("first notification method = %q, want %q", startedNotif.Method, pty.NotifyPTYStarted)
	}
	var info pty.SessionInfo
	if err := json.Unmarshal(startedNotif.Params, &info); err != nil {
		t.Fatalf("unmarshal SessionInfo: %v", err)
	}
	if info.SessionID == "" || info.Actor != "owner@acme.test" {
		t.Fatalf("unexpected SessionInfo: %+v", info)
	}

	// Collect streaming pty.chunk notifications asynchronously.
	var (
		outMu  sync.Mutex
		outBuf strings.Builder
	)
	hugoSeen := make(chan struct{})
	var hugoOnce sync.Once
	finalRespCh := make(chan ports.BoxRPCResponse, 1)

	go func() {
		for {
			raw, err := readTestFrameErr(openStream)
			if err != nil {
				return
			}
			var env struct {
				Method string          `json:"method"`
				ID     json.RawMessage `json:"id"`
			}
			if err := json.Unmarshal(raw, &env); err != nil {
				return
			}
			if env.Method == pty.NotifyPTYChunk && len(env.ID) == 0 {
				var notif ports.BoxRPCRequest
				if json.Unmarshal(raw, &notif) == nil {
					var chunk ports.PTYChunk
					if json.Unmarshal(notif.Params, &chunk) == nil {
						outMu.Lock()
						outBuf.Write(chunk.Data)
						if strings.Contains(outBuf.String(), "hugo") {
							hugoOnce.Do(func() { close(hugoSeen) })
						}
						outMu.Unlock()
					}
				}
				continue
			}
			var resp ports.BoxRPCResponse
			if json.Unmarshal(raw, &resp) == nil {
				finalRespCh <- resp
				return
			}
		}
	}()

	// Call pty.resize over a separate yamux stream.
	var resizeRes pty.ResizeResult
	callUnaryTestRPC(t, sess, ports.BoxMethodPTYResize, ports.PTYResizeRequest{
		SessionID: info.SessionID,
		Cols:      100,
		Rows:      30,
	}, &resizeRes)
	if resizeRes.Cols != 100 || resizeRes.Rows != 30 {
		t.Fatalf("pty.resize result = %+v, want 100x30", resizeRes)
	}

	// Call pty.input with `whoami\n`.
	var inputRes pty.InputResult
	callUnaryTestRPC(t, sess, pty.MethodPTYInput, ports.PTYChunk{
		SessionID: info.SessionID,
		Data:      []byte("whoami\n"),
	}, &inputRes)
	if inputRes.BytesWritten != len("whoami\n") {
		t.Fatalf("pty.input bytes_written = %d, want %d", inputRes.BytesWritten, len("whoami\n"))
	}

	select {
	case <-hugoSeen:
	case <-time.After(5 * time.Second):
		outMu.Lock()
		got := outBuf.String()
		outMu.Unlock()
		t.Fatalf("timed out waiting for hugo over pty.open stream; got %q", got)
	}

	// Call pty.close and verify terminal response on pty.open stream.
	var closeRes pty.SessionResult
	callUnaryTestRPC(t, sess, pty.MethodPTYClose, pty.CloseRequest{
		SessionID: info.SessionID,
	}, &closeRes)
	if closeRes.CloseReason != pty.CloseReasonClientClose {
		t.Fatalf("pty.close reason = %q, want %q", closeRes.CloseReason, pty.CloseReasonClientClose)
	}

	select {
	case resp := <-finalRespCh:
		if resp.Error != nil {
			t.Fatalf("pty.open terminal error: %v", resp.Error)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for pty.open terminal response")
	}
}

func dialRawYamuxSession(t *testing.T, wsURL, token string) *yamux.Session {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ws, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{
		HTTPHeader: map[string][]string{
			"Authorization": {"Bearer " + token},
		},
		Subprotocols: []string{boxproto.Subprotocol},
	})
	if err != nil {
		t.Fatalf("websocket.Dial: %v", err)
	}

	nonce, err := boxproto.GenerateNonce()
	if err != nil {
		t.Fatalf("GenerateNonce: %v", err)
	}
	hello, _ := json.Marshal(boxproto.HandshakeHello{
		Protocol: boxproto.ProtocolVersion,
		Nonce:    string(jsonBase64(t, nonce)),
	})
	if err := ws.Write(ctx, websocket.MessageBinary, hello); err != nil {
		t.Fatalf("write hello: %v", err)
	}
	if _, _, err := ws.Read(ctx); err != nil {
		t.Fatalf("read auth: %v", err)
	}

	connCtx, connCancel := context.WithCancel(context.Background())
	t.Cleanup(connCancel)
	conn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	sess, err := yamux.Client(conn, boxproto.YamuxConfig(5*time.Second))
	if err != nil {
		t.Fatalf("yamux.Client: %v", err)
	}
	return sess
}

func jsonBase64(t *testing.T, b []byte) []byte {
	t.Helper()
	raw, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal base64: %v", err)
	}
	return bytes.Trim(raw, "\"")
}

func writeTestFrame(t *testing.T, w io.Writer, v any) {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(data)))
	if _, err := w.Write(hdr[:]); err != nil {
		t.Fatalf("write frame hdr: %v", err)
	}
	if _, err := w.Write(data); err != nil {
		t.Fatalf("write frame body: %v", err)
	}
}

func readTestFrame(t *testing.T, r io.Reader) []byte {
	t.Helper()
	raw, err := readTestFrameErr(r)
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	return raw
}

func readTestFrameErr(r io.Reader) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(hdr[:])
	buf := make([]byte, n)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}

func callUnaryTestRPC(t *testing.T, sess *yamux.Session, method string, params any, out any) {
	t.Helper()
	st, err := sess.OpenStream()
	if err != nil {
		t.Fatalf("OpenStream(%s): %v", method, err)
	}
	defer func() { _ = st.Close() }()

	rawParams, err := json.Marshal(params)
	if err != nil {
		t.Fatalf("marshal %s params: %v", method, err)
	}
	writeTestFrame(t, st, ports.BoxRPCRequest{
		JSONRPC: ports.BoxRPCVersion,
		ID:      ports.NewBoxRPCStringID("req_" + method),
		Method:  method,
		Params:  rawParams,
	})
	raw := readTestFrame(t, st)
	var resp ports.BoxRPCResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("unmarshal %s response: %v", method, err)
	}
	if resp.Error != nil {
		t.Fatalf("%s returned RPC error: %v", method, resp.Error)
	}
	if out != nil {
		if err := json.Unmarshal(resp.Result, out); err != nil {
			t.Fatalf("unmarshal %s result: %v", method, err)
		}
	}
}
