package api_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/hugo-ai/hugo/api/gen"
	hugocore "github.com/hugo-ai/hugo/cmd/hugo/core"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

type testHarness struct {
	t      *testing.T
	store  *app.SQLiteStore
	events *eventlog.Log
	server *localapi.Server
	logs   *syncBuffer
	token  string
}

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

func newTestHarness(t *testing.T, driver ports.Driver, installToken string) *testHarness {
	t.Helper()
	ctx := context.Background()

	logBuf := &syncBuffer{}
	logger := telemetry.NewLogger(
		app.ServiceName,
		telemetry.WithLogOutput(logBuf),
		telemetry.WithDisableOTelLogBridge(),
	)

	store, err := app.OpenSQLiteStore(ctx, ":memory:", logger)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	evLog, err := eventlog.New(ctx, store.DB(), eventlog.Config{
		DeviceID: "hugod-test",
		Logger:   logger,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = evLog.Close() })

	var reg *registry.Registry
	if driver != nil {
		reg = registry.New()
		if err := reg.RegisterDriver("fake", driver); err != nil {
			t.Fatalf("RegisterDriver: %v", err)
		}
	}

	srv, err := localapi.NewServer(ctx, localapi.Config{
		Store:             store,
		Events:            evLog,
		Registry:          reg,
		InstallToken:      installToken,
		HeartbeatInterval: 200 * time.Millisecond,
		Logger:            logger,
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = srv.Close(shutCtx)
	})

	return &testHarness{
		t:      t,
		store:  store,
		events: evLog,
		server: srv,
		logs:   logBuf,
		token:  installToken,
	}
}

func (h *testHarness) seedBot(accountID, id, name string) app.BotRecord {
	h.t.Helper()
	rec := app.BotRecord{
		ID:           id,
		AccountID:    accountID,
		Name:         name,
		Instructions: "You are " + name + ", a helpful local bot.",
		ModelsJSON:   `{"main":{"engine":"fake","model":"fake-fast"}}`,
		Placement:    "local",
		ApprovalMode: "normal",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    time.Now().UTC(),
	}
	if err := h.store.Repos().Bots.Put(ports.WithAccount(context.Background(), accountID), rec); err != nil {
		h.t.Fatalf("seedBot(%s/%s): %v", accountID, id, err)
	}
	return rec
}

func startUnixSocketServer(t *testing.T, handler http.Handler) (string, *http.Client) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix domain socket listener runs on Unix platforms")
	}
	// Use short path under os.TempDir to stay well within SUN_LEN (104 bytes).
	tmpDir, err := os.MkdirTemp("", "hugo-api-")
	if err != nil {
		t.Fatalf("MkdirTemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(tmpDir) })

	sockPath := filepath.Join(tmpDir, "hugod.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("net.Listen unix %s: %v", sockPath, err)
	}

	httpSrv := &http.Server{
		Handler:           localapi.WithSocketTransport(handler),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() { _ = httpSrv.Serve(ln) }()
	t.Cleanup(func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
		_ = ln.Close()
	})

	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, "unix", sockPath)
			},
		},
	}
	return sockPath, client
}

type sseFrame struct {
	ID    int64
	Event string
	Env   gen.EventEnvelope
	Data  gen.HugoEvent
}

func readSSEStream(t *testing.T, r io.Reader, stopAfter int) []sseFrame {
	t.Helper()
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64*1024), 4<<20)

	var (
		frames    []sseFrame
		curID     int64
		curEvent  string
		dataLines []string
	)
	flushFrame := func() bool {
		if len(dataLines) == 0 {
			curID = 0
			curEvent = ""
			return false
		}
		raw := strings.Join(dataLines, "\n")
		dataLines = nil
		env, ev, err := gen.DecodeEventEnvelope([]byte(raw))
		if err != nil {
			t.Fatalf("DecodeEventEnvelope(%s): %v", raw, err)
		}
		frames = append(frames, sseFrame{
			ID:    curID,
			Event: curEvent,
			Env:   env,
			Data:  ev,
		})
		curID = 0
		curEvent = ""
		return stopAfter > 0 && len(frames) >= stopAfter
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if flushFrame() {
				return frames
			}
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		switch {
		case strings.HasPrefix(line, "id:"):
			idStr := strings.TrimSpace(strings.TrimPrefix(line, "id:"))
			id, err := strconv.ParseInt(idStr, 10, 64)
			if err != nil {
				t.Fatalf("parse sse id %q: %v", idStr, err)
			}
			curID = id
		case strings.HasPrefix(line, "event:"):
			curEvent = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil && stopAfter == 0 {
		t.Fatalf("scan sse stream: %v", err)
	}
	flushFrame()
	return frames
}

// controlledDriver is a deterministic test ports.Driver allowing precise control
// over delta pacing and cancellation without external I/O or timing races.
type controlledDriver struct {
	models []ports.ModelInfo
	stream func(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error)
}

func (d *controlledDriver) Kind() ports.Kind {
	return ports.KindCompat
}

func (d *controlledDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          "fake",
		DisplayName: "Controlled Fake",
		Kind:        ports.KindCompat,
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			SystemPrompt: true,
		},
	}
}

func (d *controlledDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	if len(d.models) > 0 {
		return d.models, nil
	}
	return []ports.ModelInfo{{
		ID:            "fake-fast",
		DisplayName:   "Fake Fast",
		ToolCalls:     true,
		ContextWindow: 128000,
	}}, nil
}

func (d *controlledDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	return d.stream(ctx, req, out)
}

// TestAC1_SendMessageAndStreamEventsOverSocket verifies AC-1:
// Given the seeded bot, when a message is sent over the socket and events are
// streamed, then the scripted reply arrives as deltas followed by run.finished.
func TestAC1_SendMessageAndStreamEventsOverSocket(t *testing.T) {
	const installTok = "install-token-ac1-secret"
	h := newTestHarness(t, fake.New(), installTok)
	h.seedBot(localapi.DefaultAccountID, "atlas", "atlas")

	_, client := startUnixSocketServer(t, h.server.Handler())

	doJSON := func(method, path string, body any, headers map[string]string) (*http.Response, []byte) {
		var rdr io.Reader
		if body != nil {
			b, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			rdr = bytes.NewReader(b)
		}
		req, err := http.NewRequest(method, "http://hugod.local"+path, rdr)
		if err != nil {
			t.Fatalf("NewRequest: %v", err)
		}
		req.Header.Set("Authorization", "Bearer "+installTok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil {
			t.Fatalf("read body %s %s: %v", method, path, err)
		}
		return resp, raw
	}

	// 1. Create a conversation for the seeded bot `atlas` over the Unix socket.
	convResp, convBody := doJSON(http.MethodPost, "/api/v1/bots/atlas/conversations", map[string]any{
		"kind":  "direct",
		"title": "AC-1 socket chat",
	}, map[string]string{"Idempotency-Key": "ac1-conv-1"})
	if convResp.StatusCode != http.StatusOK {
		t.Fatalf("CreateConversation status = %d, want 200; body=%s", convResp.StatusCode, convBody)
	}
	var conv gen.Conversation
	if err := json.Unmarshal(convBody, &conv); err != nil {
		t.Fatalf("decode conversation: %v", err)
	}
	if conv.Id == nil || *conv.Id == "" {
		t.Fatalf("conversation id is empty: %s", convBody)
	}

	// 2. Send "hello" over the socket and verify X-Hugo-Run-Id is returned.
	sendResp, sendBody := doJSON(http.MethodPost, "/api/v1/conversations/"+*conv.Id+"/messages", map[string]any{
		"content": "hello",
		"blocks":  []map[string]any{{"kind": "text", "text": "hello"}},
	}, map[string]string{"Idempotency-Key": "ac1-msg-1"})
	if sendResp.StatusCode != http.StatusOK {
		t.Fatalf("SendMessage status = %d, want 200; body=%s", sendResp.StatusCode, sendBody)
	}
	runID := sendResp.Header.Get(localapi.HeaderRunID)
	if runID == "" {
		t.Fatalf("missing %s header on SendMessage response", localapi.HeaderRunID)
	}

	// 3. Stream SSE events for the run over the Unix socket.
	sseReq, err := http.NewRequest(http.MethodGet, "http://hugod.local/api/v1/runs/"+runID+"/events", nil)
	if err != nil {
		t.Fatalf("NewRequest SSE: %v", err)
	}
	sseReq.Header.Set("Authorization", "Bearer "+installTok)
	sseReq.Header.Set("Accept", "text/event-stream")

	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("StreamRunEvents: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()

	if sseResp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(sseResp.Body)
		t.Fatalf("StreamRunEvents status = %d, want 200; body=%s", sseResp.StatusCode, b)
	}
	if ct := sseResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	frames := readSSEStream(t, sseResp.Body, 0)
	if len(frames) == 0 {
		t.Fatalf("expected non-empty SSE frames")
	}

	var (
		deltas    []string
		prevSeq   int64
		finished  bool
		deltaSeen bool
	)
	for i, f := range frames {
		if f.ID <= prevSeq {
			t.Fatalf("frame[%d] seq %d not strictly greater than %d", i, f.ID, prevSeq)
		}
		prevSeq = f.ID
		if f.Env.RunID != runID {
			t.Fatalf("frame[%d] run_id = %q, want %q", i, f.Env.RunID, runID)
		}
		switch ev := f.Data.(type) {
		case *gen.RunDeltaEvent:
			if ev.Kind == "text" {
				deltaSeen = true
				deltas = append(deltas, ev.Text)
			}
		case *gen.RunFinishedEvent:
			if !deltaSeen {
				t.Fatalf("run.finished arrived before any run.delta")
			}
			if ev.Status != "done" {
				t.Fatalf("run.finished status = %q, want done", ev.Status)
			}
			finished = true
			if i != len(frames)-1 {
				t.Fatalf("run.finished at index %d, want last frame (%d)", i, len(frames)-1)
			}
		}
	}

	if !finished {
		t.Fatalf("SSE stream ended without run.finished; frames=%d", len(frames))
	}
	gotText := strings.Join(deltas, "")
	wantText := "Hello from the fake HUGO engine."
	if gotText != wantText {
		t.Fatalf("reassembled deltas = %q, want %q (deltas=%v)", gotText, wantText, deltas)
	}
	if len(deltas) < 2 {
		t.Fatalf("expected multiple streamed deltas, got %v", deltas)
	}

	// 4. Verify persisted run state and conversation messages in SQLite.
	runResp, runBody := doJSON(http.MethodGet, "/api/v1/runs/"+runID, nil, nil)
	if runResp.StatusCode != http.StatusOK {
		t.Fatalf("GetRun status = %d, want 200; body=%s", runResp.StatusCode, runBody)
	}
	var gotRun gen.Run
	if err := json.Unmarshal(runBody, &gotRun); err != nil {
		t.Fatalf("decode run: %v", err)
	}
	if gotRun.Status == nil || *gotRun.Status != "done" {
		got := "<nil>"
		if gotRun.Status != nil {
			got = *gotRun.Status
		}
		t.Fatalf("run status = %q, want done", got)
	}
	if gotRun.EndedAt == nil {
		t.Fatalf("expected non-nil ended_at for finished run")
	}

	msgsResp, msgsBody := doJSON(http.MethodGet, "/api/v1/conversations/"+*conv.Id+"/messages", nil, nil)
	if msgsResp.StatusCode != http.StatusOK {
		t.Fatalf("ListMessages status = %d, want 200; body=%s", msgsResp.StatusCode, msgsBody)
	}
	var msgList struct {
		Items []gen.Conversation `json:"items"`
	}
	if err := json.Unmarshal(msgsBody, &msgList); err != nil {
		t.Fatalf("decode ListMessages: %v", err)
	}
	if len(msgList.Items) < 2 {
		t.Fatalf("expected at least 2 messages (user + assistant), got %d (%s)", len(msgList.Items), msgsBody)
	}
}

// TestAC2_LoopbackIgnoresActorAndScopesHeaders verifies AC-2:
// Given X-Hugo-Actor on a loopback request, when received, then the header is
// ignored and the caller is the install owner; conversely, tunnel streams trust
// X-Hugo-Actor and X-Hugo-Scopes and fail closed on missing actor or scopes.
func TestAC2_LoopbackIgnoresActorAndScopesHeaders(t *testing.T) {
	const installTok = "install-token-ac2-secret"
	h := newTestHarness(t, fake.New(), installTok)
	h.seedBot(localapi.DefaultAccountID, "atlas", "atlas")
	h.seedBot("globex", "globex-bot", "globex-bot")

	// 1. Direct identity inspection on a loopback HTTP request carrying spoofed headers.
	var captured localapi.Identity
	var capturedCaller app.CallerIdentity
	var capturedAcct string

	inspectChain := localapi.WithLoopbackTransport(
		app.InstallTokenMiddleware(installTok, nil)(
			h.server.IdentityMiddleware()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				captured, _ = localapi.IdentityFromContext(r.Context())
				capturedCaller, _ = app.CallerFromContext(r.Context())
				capturedAcct, _ = ports.AccountFromContext(r.Context())
				w.WriteHeader(http.StatusNoContent)
			})),
		),
	)

	loopSrv := httptest.NewServer(inspectChain)
	defer loopSrv.Close()

	req, err := http.NewRequest(http.MethodGet, loopSrv.URL+"/api/v1/bots", nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	req.Header.Set("Authorization", "Bearer "+installTok)
	req.Header.Set(localapi.HeaderActor, "spoofed@evil.test")
	req.Header.Set(localapi.HeaderScopes, "bot:read")
	req.Header.Set(localapi.HeaderAccount, "globex")

	resp, err := loopSrv.Client().Do(req)
	if err != nil {
		t.Fatalf("loopback request: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("loopback inspect status = %d, want 204", resp.StatusCode)
	}
	if !captured.IsOwner || captured.Actor != localapi.LocalOwnerActor {
		t.Fatalf("loopback identity = %+v, want install owner %q", captured, localapi.LocalOwnerActor)
	}
	if captured.AccountID != localapi.DefaultAccountID || capturedAcct != localapi.DefaultAccountID {
		t.Fatalf("loopback account = %q/%q, want %q (spoofed X-Hugo-Account must be ignored)", captured.AccountID, capturedAcct, localapi.DefaultAccountID)
	}
	if len(captured.Scopes) != 0 {
		t.Fatalf("loopback scopes = %v, want nil (spoofed X-Hugo-Scopes must be ignored)", captured.Scopes)
	}
	if !capturedCaller.IsOwner || capturedCaller.Actor != localapi.LocalOwnerActor {
		t.Fatalf("loopback caller = %+v, want install owner", capturedCaller)
	}

	// 2. Full API router on loopback: even with X-Hugo-Scopes: bot:read and
	//    X-Hugo-Actor: viewer@acme.test, write & admin operations succeed as install owner.
	apiLoopSrv := httptest.NewServer(localapi.WithLoopbackTransport(h.server.Handler()))
	defer apiLoopSrv.Close()

	createBody := bytes.NewBufferString(`{"id":"bot-loopback-owner","name":"Loopback Owner Bot"}`)
	createReq, _ := http.NewRequest(http.MethodPost, apiLoopSrv.URL+"/api/v1/bots", createBody)
	createReq.Header.Set("Authorization", "Bearer "+installTok)
	createReq.Header.Set("Content-Type", "application/json")
	createReq.Header.Set(localapi.HeaderActor, "viewer@acme.test")
	createReq.Header.Set(localapi.HeaderScopes, "bot:read")
	createReq.Header.Set(localapi.HeaderAccount, "globex")

	createResp, err := apiLoopSrv.Client().Do(createReq)
	if err != nil {
		t.Fatalf("loopback CreateBot: %v", err)
	}
	rawCreate, _ := io.ReadAll(createResp.Body)
	_ = createResp.Body.Close()
	if createResp.StatusCode != http.StatusOK {
		t.Fatalf("loopback CreateBot status = %d, want 200 (must act as install owner); body=%s", createResp.StatusCode, rawCreate)
	}
	// Bot must be created in acme (not spoofed globex).
	if _, err := h.store.Repos().Bots.Get(ports.WithAccount(context.Background(), localapi.DefaultAccountID), "bot-loopback-owner"); err != nil {
		t.Fatalf("bot not stored under acme: %v", err)
	}

	// Loopback without install token MUST still fail 401 even when X-Hugo-Actor is sent.
	unauthReq, _ := http.NewRequest(http.MethodGet, apiLoopSrv.URL+"/api/v1/bots", nil)
	unauthReq.Header.Set(localapi.HeaderActor, "owner@acme.test")
	unauthReq.Header.Set(localapi.HeaderScopes, "bot:read")
	unauthResp, err := apiLoopSrv.Client().Do(unauthReq)
	if err != nil {
		t.Fatalf("loopback unauth: %v", err)
	}
	_ = unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("loopback unauth status = %d, want 401", unauthResp.StatusCode)
	}

	// 3. Tunnel transport: trusts X-Hugo-Actor and X-Hugo-Scopes (no install token needed),
	//    rejects missing actor with 401, denies missing scopes with 403, and enforces tenant 404.
	tunnelSrv := httptest.NewServer(h.server.TunnelHandler())
	defer tunnelSrv.Close()

	t.Run("tunnel_missing_actor_returns_401", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, tunnelSrv.URL+"/api/v1/bots", nil)
		req.Header.Set(localapi.HeaderScopes, "bot:read")
		resp, err := tunnelSrv.Client().Do(req)
		if err != nil {
			t.Fatalf("tunnel no actor: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", resp.StatusCode)
		}
	})

	t.Run("tunnel_scope_allow_and_deny", func(t *testing.T) {
		// Allow: bot:read permits GET /api/v1/bots.
		allowReq, _ := http.NewRequest(http.MethodGet, tunnelSrv.URL+"/api/v1/bots", nil)
		allowReq.Header.Set(localapi.HeaderActor, "viewer@acme.test")
		allowReq.Header.Set(localapi.HeaderScopes, "bot:read")
		allowResp, err := tunnelSrv.Client().Do(allowReq)
		if err != nil {
			t.Fatalf("tunnel allow GET: %v", err)
		}
		_ = allowResp.Body.Close()
		if allowResp.StatusCode != http.StatusOK {
			t.Fatalf("tunnel bot:read GET status = %d, want 200", allowResp.StatusCode)
		}

		// Deny: bot:read does NOT permit POST /api/v1/bots (requires bot:write).
		denyWriteReq, _ := http.NewRequest(http.MethodPost, tunnelSrv.URL+"/api/v1/bots", bytes.NewBufferString(`{"name":"denied"}`))
		denyWriteReq.Header.Set("Content-Type", "application/json")
		denyWriteReq.Header.Set(localapi.HeaderActor, "viewer@acme.test")
		denyWriteReq.Header.Set(localapi.HeaderScopes, "bot:read")
		denyWriteResp, err := tunnelSrv.Client().Do(denyWriteReq)
		if err != nil {
			t.Fatalf("tunnel deny POST: %v", err)
		}
		_ = denyWriteResp.Body.Close()
		if denyWriteResp.StatusCode != http.StatusForbidden {
			t.Fatalf("tunnel bot:read POST status = %d, want 403", denyWriteResp.StatusCode)
		}

		// Deny: bot:read bot:write does NOT permit DELETE /api/v1/bots/{id} (requires bot:admin).
		denyAdminReq, _ := http.NewRequest(http.MethodDelete, tunnelSrv.URL+"/api/v1/bots/atlas", nil)
		denyAdminReq.Header.Set(localapi.HeaderActor, "member@acme.test")
		denyAdminReq.Header.Set(localapi.HeaderScopes, "bot:read bot:write")
		denyAdminResp, err := tunnelSrv.Client().Do(denyAdminReq)
		if err != nil {
			t.Fatalf("tunnel deny DELETE: %v", err)
		}
		_ = denyAdminResp.Body.Close()
		if denyAdminResp.StatusCode != http.StatusForbidden {
			t.Fatalf("tunnel member DELETE status = %d, want 403", denyAdminResp.StatusCode)
		}
	})

	t.Run("tunnel_cross_tenant_returns_404", func(t *testing.T) {
		req, _ := http.NewRequest(http.MethodGet, tunnelSrv.URL+"/api/v1/bots/atlas", nil)
		req.Header.Set(localapi.HeaderActor, "owner@globex.test")
		req.Header.Set(localapi.HeaderAccount, "globex")
		req.Header.Set(localapi.HeaderScopes, "bot:read bot:write bot:admin")
		resp, err := tunnelSrv.Client().Do(req)
		if err != nil {
			t.Fatalf("tunnel cross-tenant GET: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Fatalf("cross-tenant GET acme bot as globex status = %d, want 404", resp.StatusCode)
		}
	})
}

// TestAC3_CLIChatOverSocketPrintsScriptedReply verifies AC-3:
// `hugo --socket <sock> chat atlas 'hello'` on the local stack prints the
// scripted reply cleanly with exit code 0.
func TestAC3_CLIChatOverSocketPrintsScriptedReply(t *testing.T) {
	const installTok = "install-token-ac3-cli"
	h := newTestHarness(t, fake.New(), installTok)
	h.seedBot(localapi.DefaultAccountID, "atlas", "atlas")

	sockPath, _ := startUnixSocketServer(t, h.server.Handler())

	runCLI := func(args ...string) (stdout, stderr string, err error) {
		var outBuf, errBuf bytes.Buffer
		deps := &hugocore.Deps{
			Stdout:  &outBuf,
			Stderr:  &errBuf,
			Options: &hugocore.Options{Token: installTok},
		}
		root := &cobra.Command{
			Use:                "hugo",
			SilenceErrors:      true,
			SilenceUsage:       true,
			DisableSuggestions: true,
		}
		root.SetOut(&outBuf)
		root.SetErr(&errBuf)
		root.PersistentFlags().StringVar(&deps.Options.Socket, "socket", "", "")
		root.PersistentFlags().StringVar(&deps.Options.Cloud, "cloud", "", "")
		root.PersistentFlags().BoolVar(&deps.Options.JSON, "json", false, "")
		root.PersistentFlags().StringVar(&deps.Options.Token, "token", installTok, "")
		root.PersistentFlags().StringVar(&deps.Options.DataDir, "data-dir", "", "")
		root.PersistentFlags().BoolVar(&deps.Options.Insecure, "insecure", false, "")
		root.AddCommand(
			hugocore.NewBotsCommand(deps),
			hugocore.NewChatCommand(deps),
			hugocore.NewRunsCommand(deps),
		)
		root.SetArgs(args)
		err = root.ExecuteContext(context.Background())
		return outBuf.String(), errBuf.String(), err
	}

	stdout, stderr, err := runCLI("--socket", sockPath, "chat", "atlas", "hello")
	if err != nil {
		t.Fatalf("hugo --socket %s chat atlas hello failed: %v (stdout=%q stderr=%q)", sockPath, err, stdout, stderr)
	}
	wantReply := "Hello from the fake HUGO engine."
	if strings.TrimSpace(stdout) != wantReply {
		t.Fatalf("hugo chat stdout = %q, want %q (stderr=%q)", stdout, wantReply, stderr)
	}

	// Verify `hugo --socket <sock> bots list --json` also works end-to-end.
	botsOut, botsErr, err := runCLI("--socket", sockPath, "bots", "list", "--json")
	if err != nil {
		t.Fatalf("hugo bots list failed: %v (stderr=%q)", err, botsErr)
	}
	if !strings.Contains(botsOut, `"atlas"`) {
		t.Fatalf("bots list JSON missing atlas: %s", botsOut)
	}
}

// TestAC4_LocalAPIContractsResumeCancelAuthzAndIdempotency verifies AC-4 and
// all remaining local API contracts: mid-stream Last-Event-ID resume, active
// and queued run cancellation, CRUD & pagination, idempotency replay/conflict,
// secret-safe structured run.run_localapi logging, and hugod App wiring.
func TestAC4_LocalAPIContractsResumeCancelAuthzAndIdempotency(t *testing.T) {
	t.Run("mid_stream_resume_by_last_event_id", func(t *testing.T) {
		firstSent := make(chan struct{})
		releaseRest := make(chan struct{})

		drv := &controlledDriver{
			stream: func(ctx context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
				out <- ports.Delta{Kind: ports.DeltaText, Text: "chunk-1 "}
				close(firstSent)
				select {
				case <-releaseRest:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				out <- ports.Delta{Kind: ports.DeltaText, Text: "chunk-2 "}
				out <- ports.Delta{Kind: ports.DeltaText, Text: "chunk-3"}
				return &ports.Message{
					Role:       ports.RoleAssistant,
					Blocks:     []ports.ContentBlock{ports.TextBlock("chunk-1 chunk-2 chunk-3")},
					StopReason: ports.StopReasonEndTurn,
					Usage:      ports.TokenUsage{InputTokens: 5, OutputTokens: 6, TotalTokens: 11},
				}, nil
			},
		}

		h := newTestHarness(t, drv, "")
		h.seedBot(localapi.DefaultAccountID, "atlas", "atlas")
		srv := httptest.NewServer(localapi.WithSocketTransport(h.server.Handler()))
		defer srv.Close()

		// Create conversation & send message.
		convResp, err := srv.Client().Post(srv.URL+"/api/v1/bots/atlas/conversations", "application/json", bytes.NewBufferString(`{"kind":"direct"}`))
		if err != nil {
			t.Fatalf("CreateConversation: %v", err)
		}
		var conv gen.Conversation
		_ = json.NewDecoder(convResp.Body).Decode(&conv)
		_ = convResp.Body.Close()

		sendResp, err := srv.Client().Post(srv.URL+"/api/v1/conversations/"+*conv.Id+"/messages", "application/json", bytes.NewBufferString(`{"content":"stream test"}`))
		if err != nil {
			t.Fatalf("SendMessage: %v", err)
		}
		runID := sendResp.Header.Get(localapi.HeaderRunID)
		_ = sendResp.Body.Close()
		if runID == "" {
			t.Fatalf("missing X-Hugo-Run-Id")
		}

		<-firstSent

		// Connect first SSE consumer and disconnect as soon as chunk-1 arrives.
		streamCtx, cancelStream := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelStream()
		req1, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/api/v1/runs/"+runID+"/events", nil)
		resp1, err := srv.Client().Do(req1)
		if err != nil {
			t.Fatalf("StreamRunEvents #1: %v", err)
		}

		var lastSeq int64
		var gotFirstDelta bool
		scanner := bufio.NewScanner(resp1.Body)
		scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
		var curID int64
		var dataLines []string
		for scanner.Scan() {
			line := scanner.Text()
			if line == "" && len(dataLines) > 0 {
				raw := strings.Join(dataLines, "\n")
				dataLines = nil
				_, ev, decErr := gen.DecodeEventEnvelope([]byte(raw))
				if decErr != nil {
					t.Fatalf("decode frame: %v", decErr)
				}
				lastSeq = curID
				if d, ok := ev.(*gen.RunDeltaEvent); ok && d.Text == "chunk-1 " {
					gotFirstDelta = true
					break
				}
				continue
			}
			if strings.HasPrefix(line, "id:") {
				curID, _ = strconv.ParseInt(strings.TrimSpace(strings.TrimPrefix(line, "id:")), 10, 64)
			} else if strings.HasPrefix(line, "data:") {
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
		cancelStream()
		_ = resp1.Body.Close()

		if !gotFirstDelta || lastSeq <= 0 {
			t.Fatalf("did not receive first delta (gotFirst=%v, lastSeq=%d)", gotFirstDelta, lastSeq)
		}

		// Let the remaining chunks and run.finished complete while disconnected.
		close(releaseRest)

		// Resume with Last-Event-ID: lastSeq and verify exact-once continuation.
		req2, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/runs/"+runID+"/events", nil)
		req2.Header.Set(localapi.HeaderLastEventID, strconv.FormatInt(lastSeq, 10))
		resp2, err := srv.Client().Do(req2)
		if err != nil {
			t.Fatalf("StreamRunEvents #2 resume: %v", err)
		}
		defer func() { _ = resp2.Body.Close() }()
		if resp2.StatusCode != http.StatusOK {
			t.Fatalf("resume status = %d, want 200", resp2.StatusCode)
		}

		resumed := readSSEStream(t, resp2.Body, 0)
		var remaining strings.Builder
		var finalSeq int64
		var sawFinished bool
		for _, f := range resumed {
			if f.ID <= lastSeq {
				t.Fatalf("duplicate replayed event seq=%d <= lastSeq=%d", f.ID, lastSeq)
			}
			finalSeq = f.ID
			switch ev := f.Data.(type) {
			case *gen.RunDeltaEvent:
				remaining.WriteString(ev.Text)
			case *gen.RunFinishedEvent:
				sawFinished = true
			}
		}
		if remaining.String() != "chunk-2 chunk-3" {
			t.Fatalf("resumed text = %q, want %q", remaining.String(), "chunk-2 chunk-3")
		}
		if !sawFinished {
			t.Fatalf("resumed stream missing run.finished")
		}

		// Resuming at or after the terminal event closes immediately with 0 frames.
		req3, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/runs/"+runID+"/events", nil)
		req3.Header.Set(localapi.HeaderLastEventID, strconv.FormatInt(finalSeq, 10))
		resp3, err := srv.Client().Do(req3)
		if err != nil {
			t.Fatalf("StreamRunEvents #3 post-terminal: %v", err)
		}
		defer func() { _ = resp3.Body.Close() }()
		afterTerm := readSSEStream(t, resp3.Body, 0)
		if len(afterTerm) != 0 {
			t.Fatalf("expected 0 frames after terminal seq %d, got %d", finalSeq, len(afterTerm))
		}
	})

	t.Run("cancel_active_and_queued_runs", func(t *testing.T) {
		started := make(chan struct{})
		drv := &controlledDriver{
			stream: func(ctx context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
				out <- ports.Delta{Kind: ports.DeltaText, Text: "working..."}
				select {
				case <-started:
				default:
					close(started)
				}
				<-ctx.Done()
				return nil, ctx.Err()
			},
		}

		h := newTestHarness(t, drv, "")
		h.seedBot(localapi.DefaultAccountID, "atlas", "atlas")
		srv := httptest.NewServer(localapi.WithSocketTransport(h.server.Handler()))
		defer srv.Close()

		convResp, _ := srv.Client().Post(srv.URL+"/api/v1/bots/atlas/conversations", "application/json", bytes.NewBufferString(`{"kind":"direct"}`))
		var conv gen.Conversation
		_ = json.NewDecoder(convResp.Body).Decode(&conv)
		_ = convResp.Body.Close()

		// Run 1 starts executing and blocks until cancelled.
		r1Resp, err := srv.Client().Post(srv.URL+"/api/v1/conversations/"+*conv.Id+"/messages", "application/json", bytes.NewBufferString(`{"content":"run 1"}`))
		if err != nil {
			t.Fatalf("send run 1: %v", err)
		}
		run1ID := r1Resp.Header.Get(localapi.HeaderRunID)
		_ = r1Resp.Body.Close()
		<-started

		// Run 2 queues behind Run 1 in the same conversation.
		r2Resp, err := srv.Client().Post(srv.URL+"/api/v1/conversations/"+*conv.Id+"/messages", "application/json", bytes.NewBufferString(`{"content":"run 2"}`))
		if err != nil {
			t.Fatalf("send run 2: %v", err)
		}
		run2ID := r2Resp.Header.Get(localapi.HeaderRunID)
		_ = r2Resp.Body.Close()

		// Cancel queued Run 2 first.
		c2Resp, err := srv.Client().Post(srv.URL+"/api/v1/runs/"+run2ID+"/cancel", "application/json", bytes.NewBufferString(`{"reason":"queued_cancel"}`))
		if err != nil {
			t.Fatalf("cancel run 2: %v", err)
		}
		var run2 gen.Run
		_ = json.NewDecoder(c2Resp.Body).Decode(&run2)
		_ = c2Resp.Body.Close()
		if c2Resp.StatusCode != http.StatusOK || run2.Status == nil || *run2.Status != "cancelled" {
			t.Fatalf("cancel queued run2: status=%d run.Status=%v", c2Resp.StatusCode, run2.Status)
		}

		// Cancel active Run 1.
		c1Resp, err := srv.Client().Post(srv.URL+"/api/v1/runs/"+run1ID+"/cancel", "application/json", nil)
		if err != nil {
			t.Fatalf("cancel run 1: %v", err)
		}
		var run1 gen.Run
		_ = json.NewDecoder(c1Resp.Body).Decode(&run1)
		_ = c1Resp.Body.Close()
		if c1Resp.StatusCode != http.StatusOK || run1.Status == nil || *run1.Status != "cancelled" {
			t.Fatalf("cancel active run1: status=%d run.Status=%v", c1Resp.StatusCode, run1.Status)
		}
		if run1.EndedAt == nil {
			t.Fatalf("cancelled run1 missing ended_at")
		}

		// Repeating cancel on already-cancelled run is idempotent (200 OK).
		c1Again, err := srv.Client().Post(srv.URL+"/api/v1/runs/"+run1ID+"/cancel", "application/json", nil)
		if err != nil {
			t.Fatalf("cancel run 1 repeat: %v", err)
		}
		_ = c1Again.Body.Close()
		if c1Again.StatusCode != http.StatusOK {
			t.Fatalf("repeat cancel status = %d, want 200", c1Again.StatusCode)
		}

		// Stream for Run 1 delivers run.cancelled and closes cleanly.
		s1Resp, err := srv.Client().Get(srv.URL + "/api/v1/runs/" + run1ID + "/events")
		if err != nil {
			t.Fatalf("stream cancelled run1: %v", err)
		}
		defer func() { _ = s1Resp.Body.Close() }()
		frames := readSSEStream(t, s1Resp.Body, 0)
		var sawCancelled bool
		for _, f := range frames {
			if _, ok := f.Data.(*gen.RunCancelledEvent); ok {
				sawCancelled = true
			}
		}
		if !sawCancelled {
			t.Fatalf("cancelled run1 stream missing run.cancelled (frames=%d)", len(frames))
		}
	})

	t.Run("bots_conversations_crud_pagination_grants_and_planned_fallback", func(t *testing.T) {
		h := newTestHarness(t, fake.New(), "")
		srv := httptest.NewServer(localapi.WithSocketTransport(h.server.Handler()))
		defer srv.Close()

		reqJSON := func(method, path string, body any) (*http.Response, []byte) {
			var rdr io.Reader
			if body != nil {
				b, _ := json.Marshal(body)
				rdr = bytes.NewReader(b)
			}
			req, _ := http.NewRequest(method, srv.URL+path, rdr)
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("%s %s: %v", method, path, err)
			}
			raw, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			return resp, raw
		}

		// Create 2 bots to test pagination + Link header.
		r1, b1 := reqJSON(http.MethodPost, "/api/v1/bots", map[string]any{"id": "bot-01", "name": "Alpha"})
		if r1.StatusCode != http.StatusOK {
			t.Fatalf("CreateBot 1 status=%d body=%s", r1.StatusCode, b1)
		}
		r2, b2 := reqJSON(http.MethodPost, "/api/v1/bots", map[string]any{"id": "bot-02", "name": "Beta"})
		if r2.StatusCode != http.StatusOK {
			t.Fatalf("CreateBot 2 status=%d body=%s", r2.StatusCode, b2)
		}

		// Validation error on empty name -> 422.
		rBad, _ := reqJSON(http.MethodPost, "/api/v1/bots", map[string]any{"name": "   "})
		if rBad.StatusCode != http.StatusUnprocessableEntity {
			t.Fatalf("empty name status = %d, want 422", rBad.StatusCode)
		}

		// ListBots with limit=1 returns 1 item, next_cursor, and RFC 8288 Link header.
		listResp, listBody := reqJSON(http.MethodGet, "/api/v1/bots?limit=1", nil)
		if listResp.StatusCode != http.StatusOK {
			t.Fatalf("ListBots status=%d body=%s", listResp.StatusCode, listBody)
		}
		var page1 struct {
			Items      []gen.Bot `json:"items"`
			NextCursor *string   `json:"next_cursor"`
		}
		_ = json.Unmarshal(listBody, &page1)
		if len(page1.Items) != 1 || page1.NextCursor == nil || *page1.NextCursor == "" {
			t.Fatalf("expected 1 item + next_cursor, got %s", listBody)
		}
		if !strings.Contains(listResp.Header.Get("Link"), `rel="next"`) {
			t.Fatalf("missing rel=next Link header: %q", listResp.Header.Get("Link"))
		}

		// UpdateBot with stale base_version -> 409; valid update bumps version.
		rStale, _ := reqJSON(http.MethodPatch, "/api/v1/bots/bot-01", map[string]any{"name": "Stale", "base_version": 99})
		if rStale.StatusCode != http.StatusConflict {
			t.Fatalf("stale version status = %d, want 409", rStale.StatusCode)
		}
		rUpd, bUpd := reqJSON(http.MethodPatch, "/api/v1/bots/bot-01", map[string]any{"name": "Alpha V2", "base_version": 1})
		if rUpd.StatusCode != http.StatusOK {
			t.Fatalf("UpdateBot status=%d body=%s", rUpd.StatusCode, bUpd)
		}
		var updBot gen.Bot
		_ = json.Unmarshal(bUpd, &updBot)
		if updBot.Version == nil || *updBot.Version != 2 || *updBot.Name != "Alpha V2" {
			t.Fatalf("unexpected updated bot: %s", bUpd)
		}

		// PutBotInstructions, PutBotGrants + GetBotGrants, SetBotPlacement, ExportBot, ImportBot.
		rIns, _ := reqJSON(http.MethodPut, "/api/v1/bots/bot-01/instructions", map[string]any{"instructions": "Be concise."})
		if rIns.StatusCode != http.StatusOK {
			t.Fatalf("PutBotInstructions status=%d", rIns.StatusCode)
		}
		rGrants, bGrants := reqJSON(http.MethodPut, "/api/v1/bots/bot-01/grants", map[string]any{
			"grants": []map[string]any{{"kind": "delegate", "ref": "bot-02"}},
		})
		if rGrants.StatusCode != http.StatusOK {
			t.Fatalf("PutBotGrants status=%d body=%s", rGrants.StatusCode, bGrants)
		}
		var grantCount int
		if err := h.store.DB().QueryRow(`SELECT COUNT(*) FROM bot_grants WHERE bot_id = 'bot-01'`).Scan(&grantCount); err != nil || grantCount != 1 {
			t.Fatalf("bot_grants count = %d (err=%v), want 1", grantCount, err)
		}
		rGetGrants, _ := reqJSON(http.MethodGet, "/api/v1/bots/bot-01/grants", nil)
		if rGetGrants.StatusCode != http.StatusOK {
			t.Fatalf("GetBotGrants status=%d", rGetGrants.StatusCode)
		}
		rPlace, bPlace := reqJSON(http.MethodPut, "/api/v1/bots/bot-01/placement", map[string]any{"placement": "hybrid"})
		if rPlace.StatusCode != http.StatusOK || !strings.Contains(string(bPlace), `"hybrid"`) {
			t.Fatalf("SetBotPlacement status=%d body=%s", rPlace.StatusCode, bPlace)
		}
		rExp, bExp := reqJSON(http.MethodPost, "/api/v1/bots/bot-01/export", map[string]any{})
		if rExp.StatusCode != http.StatusOK || !strings.Contains(string(bExp), `"Alpha V2"`) {
			t.Fatalf("ExportBot status=%d body=%s", rExp.StatusCode, bExp)
		}
		rImp, bImp := reqJSON(http.MethodPost, "/api/v1/bots/import", map[string]any{
			"bot":    map[string]any{"id": "bot-03", "name": "Imported"},
			"grants": []map[string]any{{"kind": "skill", "ref": "summary"}},
		})
		if rImp.StatusCode != http.StatusOK || !strings.Contains(string(bImp), `"bot-03"`) {
			t.Fatalf("ImportBot status=%d body=%s", rImp.StatusCode, bImp)
		}

		// Conversations CRUD on bot-01.
		rConv, bConv := reqJSON(http.MethodPost, "/api/v1/bots/bot-01/conversations", map[string]any{"title": "Daily sync"})
		if rConv.StatusCode != http.StatusOK {
			t.Fatalf("CreateConversation status=%d body=%s", rConv.StatusCode, bConv)
		}
		var conv gen.Conversation
		_ = json.Unmarshal(bConv, &conv)

		rListConv, _ := reqJSON(http.MethodGet, "/api/v1/bots/bot-01/conversations", nil)
		if rListConv.StatusCode != http.StatusOK {
			t.Fatalf("ListConversations status=%d", rListConv.StatusCode)
		}
		rGetConv, _ := reqJSON(http.MethodGet, "/api/v1/conversations/"+*conv.Id, nil)
		if rGetConv.StatusCode != http.StatusOK {
			t.Fatalf("GetConversation status=%d", rGetConv.StatusCode)
		}

		// DeleteBot -> 204, then GetBot -> 404.
		rDel, _ := reqJSON(http.MethodDelete, "/api/v1/bots/bot-02", nil)
		if rDel.StatusCode != http.StatusNoContent {
			t.Fatalf("DeleteBot status=%d, want 204", rDel.StatusCode)
		}
		rMissing, _ := reqJSON(http.MethodGet, "/api/v1/bots/bot-02", nil)
		if rMissing.StatusCode != http.StatusNotFound {
			t.Fatalf("GetBot after delete status=%d, want 404", rMissing.StatusCode)
		}

		// Unimplemented non-local planned route still returns 501 problem+json.
		rPlan, bPlan := reqJSON(http.MethodGet, "/api/v1/platform/otel/status", nil)
		if rPlan.StatusCode != http.StatusNotImplemented {
			t.Fatalf("planned platform otel status route status=%d, want 501; body=%s", rPlan.StatusCode, bPlan)
		}
	})

	t.Run("idempotency_key_replay_and_conflict", func(t *testing.T) {
		h := newTestHarness(t, fake.New(), "")
		h.seedBot(localapi.DefaultAccountID, "atlas", "atlas")
		srv := httptest.NewServer(localapi.WithSocketTransport(h.server.Handler()))
		defer srv.Close()

		convResp, _ := srv.Client().Post(srv.URL+"/api/v1/bots/atlas/conversations", "application/json", bytes.NewBufferString(`{"kind":"direct"}`))
		var conv gen.Conversation
		_ = json.NewDecoder(convResp.Body).Decode(&conv)
		_ = convResp.Body.Close()

		postMsg := func(idemKey, content string) *http.Response {
			req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/conversations/"+*conv.Id+"/messages", bytes.NewBufferString(fmt.Sprintf(`{"content":%q}`, content)))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(httpx.HeaderIdempotencyKey, idemKey)
			resp, err := srv.Client().Do(req)
			if err != nil {
				t.Fatalf("SendMessage: %v", err)
			}
			_, _ = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			return resp
		}

		resp1 := postMsg("idem-send-1", "hello")
		resp2 := postMsg("idem-send-1", "hello")
		if resp1.StatusCode != http.StatusOK || resp2.StatusCode != http.StatusOK {
			t.Fatalf("status1=%d status2=%d, want 200/200", resp1.StatusCode, resp2.StatusCode)
		}
		run1 := resp1.Header.Get(localapi.HeaderRunID)
		run2 := resp2.Header.Get(localapi.HeaderRunID)
		if run1 == "" || run1 != run2 {
			t.Fatalf("idempotent replay run IDs differ: %q vs %q", run1, run2)
		}

		// Reusing the same Idempotency-Key with a different payload must return 409.
		respConflict := postMsg("idem-send-1", "different payload")
		if respConflict.StatusCode != http.StatusConflict {
			t.Fatalf("idempotency reuse status = %d, want 409", respConflict.StatusCode)
		}
	})

	t.Run("structured_logging_no_secret_or_content_leak", func(t *testing.T) {
		const (
			secretToken  = "install-tok-super-secret-777"
			secretPrompt = "PRIVATE_MESSAGE_CONTENT_DO_NOT_LOG_999"
			refusedActor = "secret-refused-email@evil.test"
		)
		h := newTestHarness(t, fake.New(), secretToken)
		h.seedBot(localapi.DefaultAccountID, "atlas", "atlas")
		srv := httptest.NewServer(localapi.WithSocketTransport(h.server.Handler()))
		defer srv.Close()

		// Trigger an auth refusal on tunnel with malformed actor containing sensitive email.
		tunnelSrv := httptest.NewServer(h.server.TunnelHandler())
		defer tunnelSrv.Close()
		badReq, _ := http.NewRequest(http.MethodGet, tunnelSrv.URL+"/api/v1/bots", nil)
		badReq.Header.Set(localapi.HeaderActor, refusedActor+" with space")
		badResp, err := tunnelSrv.Client().Do(badReq)
		if err != nil {
			t.Fatalf("tunnel bad actor: %v", err)
		}
		_ = badResp.Body.Close()

		// Trigger a valid SendMessage carrying secretPrompt.
		cReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/bots/atlas/conversations", bytes.NewBufferString(`{"kind":"direct"}`))
		cReq.Header.Set("Authorization", "Bearer "+secretToken)
		cReq.Header.Set("Content-Type", "application/json")
		cResp, _ := srv.Client().Do(cReq)
		var conv gen.Conversation
		_ = json.NewDecoder(cResp.Body).Decode(&conv)
		_ = cResp.Body.Close()

		mReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/conversations/"+*conv.Id+"/messages", bytes.NewBufferString(fmt.Sprintf(`{"content":%q}`, secretPrompt)))
		mReq.Header.Set("Authorization", "Bearer "+secretToken)
		mReq.Header.Set("Content-Type", "application/json")
		mResp, _ := srv.Client().Do(mReq)
		runID := mResp.Header.Get(localapi.HeaderRunID)
		_ = mResp.Body.Close()

		// Drain SSE so run finishes cleanly before checking logs.
		sReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/runs/"+runID+"/events", nil)
		sReq.Header.Set("Authorization", "Bearer "+secretToken)
		sResp, _ := srv.Client().Do(sReq)
		_ = readSSEStream(t, sResp.Body, 0)
		_ = sResp.Body.Close()

		logDump := h.logs.String()
		for _, forbidden := range []string{secretToken, secretPrompt, refusedActor} {
			if strings.Contains(logDump, forbidden) {
				t.Fatalf("logs leaked forbidden value %q:\n%s", forbidden, logDump)
			}
		}

		// Verify run.run_localapi event emitted with required schema fields.
		var sawEvent bool
		for _, line := range strings.Split(strings.TrimSpace(logDump), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var entry map[string]any
			if err := json.Unmarshal([]byte(line), &entry); err != nil {
				continue
			}
			if entry["msg"] == localapi.LogEvent {
				for _, field := range []string{"account_id", "bot_id", "run_id", "outcome"} {
					if _, exists := entry[field]; !exists {
						t.Fatalf("log event %s missing field %q: %s", localapi.LogEvent, field, line)
					}
				}
				sawEvent = true
			}
		}
		if !sawEvent {
			t.Fatalf("expected at least one %q structured log record; got:\n%s", localapi.LogEvent, logDump)
		}
	})

	t.Run("wire_onto_hugod_app", func(t *testing.T) {
		ctx := context.Background()
		a, err := app.New(ctx, app.Config{
			DataDir:          t.TempDir(),
			SQLiteDSN:        ":memory:",
			DisableTelemetry: true,
			Logger:           slog.New(slog.NewJSONHandler(io.Discard, nil)),
			Registrars: []func(*app.App) error{
				eventlog.Wire,
				localapi.Wire,
			},
		})
		if err != nil {
			t.Fatalf("app.New with localapi.Wire: %v", err)
		}
		if localapi.FromApp(a) == nil {
			t.Fatalf("localapi.FromApp(a) = nil, want wired *Server")
		}

		// Without any custom OpenAPISpec override (matching real cmd/hugod boot),
		// GET /api/v1/bots over the Unix socket with the install token must return 200.
		listReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/bots", nil)
		listReq = listReq.WithContext(app.WithTransport(listReq.Context(), app.TransportSocket))
		listReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
		listRec := httptest.NewRecorder()
		a.Router().ServeHTTP(listRec, listReq)
		if listRec.Code != http.StatusOK {
			t.Fatalf("real app GET /api/v1/bots status = %d, want 200; body=%s", listRec.Code, listRec.Body.String())
		}

		// Creating a bot through a.Router() persists and is returned by subsequent GET /api/v1/bots.
		createReq := httptest.NewRequest(http.MethodPost, "http://hugod.local/api/v1/bots", bytes.NewBufferString(`{"id":"atlas","name":"Atlas"}`))
		createReq = createReq.WithContext(app.WithTransport(createReq.Context(), app.TransportSocket))
		createReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
		createReq.Header.Set("Content-Type", "application/json")
		createRec := httptest.NewRecorder()
		a.Router().ServeHTTP(createRec, createReq)
		if createRec.Code != http.StatusOK {
			t.Fatalf("real app POST /api/v1/bots status = %d, want 200; body=%s", createRec.Code, createRec.Body.String())
		}

		// Still-planned operations continue returning 501 problem+json not_implemented.
		plannedReq := httptest.NewRequest(http.MethodGet, "http://hugod.local/api/v1/platform/otel/status", nil)
		plannedReq = plannedReq.WithContext(app.WithTransport(plannedReq.Context(), app.TransportSocket))
		plannedReq.Header.Set("Authorization", "Bearer "+a.InstallToken())
		plannedRec := httptest.NewRecorder()
		a.Router().ServeHTTP(plannedRec, plannedReq)
		if plannedRec.Code != http.StatusNotImplemented {
			t.Fatalf("real app GET /api/v1/platform/otel/status status = %d, want 501; body=%s", plannedRec.Code, plannedRec.Body.String())
		}

		if err := a.Close(ctx); err != nil {
			t.Fatalf("a.Close: %v", err)
		}
		if localapi.FromApp(a) != nil {
			t.Fatalf("localapi.FromApp(a) not cleared after Close")
		}
	})
}
