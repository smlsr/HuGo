// Tests for MCP-SERVE
package serve

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/bot/app/ipc"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fakeAPIServer struct {
	t *testing.T

	mu                 sync.Mutex
	expectedBearer     string
	scriptedReply      []string
	streamMode         string // "sse", "ndjson", "failed", "queued"
	lastIdempotencyKey string
	lastMessageText    string
	triggeredRoutineID string
	bots               []gen.Bot
	routines           map[string][]gen.Routine
}

func newFakeAPIServer(t *testing.T) *fakeAPIServer {
	t.Helper()
	t0 := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	return &fakeAPIServer{
		t:              t,
		expectedBearer: "mcp-test-bearer-token-999",
		scriptedReply:  []string{"Hello from ", "Atlas via MCP!"},
		streamMode:     "sse",
		bots: []gen.Bot{
			{
				Id:           strPtr("01JFA0000000000000000ATLAS"),
				Name:         strPtr("atlas"),
				Placement:    strPtr("host"),
				ApprovalMode: strPtr("ask"),
				MemoryOn:     boolPtr(true),
				Version:      int64Ptr(3),
				CreatedAt:    &t0,
			},
			{
				Id:           strPtr("01JFA0000000000000000SCOUT"),
				Name:         strPtr("scout"),
				Placement:    strPtr("host_with_failover"),
				ApprovalMode: strPtr("ask"),
				MemoryOn:     boolPtr(true),
				Version:      int64Ptr(1),
				CreatedAt:    &t0,
			},
		},
		routines: map[string][]gen.Routine{
			"01JFA0000000000000000ATLAS": {
				{
					Id:          strPtr("01JFRTN00000000000000RTN01"),
					BotId:       strPtr("01JFA0000000000000000ATLAS"),
					Name:        strPtr("daily-digest"),
					Enabled:     boolPtr(true),
					Instruction: strPtr("Summarize open PRs"),
					Version:     int64Ptr(1),
				},
			},
		},
	}
}

func (f *fakeAPIServer) startHTTP() *httptest.Server {
	f.t.Helper()
	srv := httptest.NewServer(f.handler())
	f.t.Cleanup(srv.Close)
	return srv
}

func (f *fakeAPIServer) startSocket() string {
	f.t.Helper()
	if runtime.GOOS == "windows" {
		f.t.Skip("unix socket test runs on Unix platforms")
	}
	dir, err := os.MkdirTemp("", "hugo-mcp-sock-")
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

func (f *fakeAPIServer) handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("/api/v1/bots", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		f.mu.Lock()
		items := make([]gen.Bot, len(f.bots))
		copy(items, f.bots)
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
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
		if strings.HasSuffix(rest, "/routines") && r.Method == http.MethodGet {
			botID := strings.TrimSuffix(rest, "/routines")
			f.mu.Lock()
			items := f.routines[botID]
			f.mu.Unlock()
			if items == nil {
				items = []gen.Routine{}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
			return
		}
		writeProblem(w, http.StatusNotFound, "not_found", "Not Found", "route not found")
	})

	mux.HandleFunc("/api/v1/conversations/", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/conversations/")
		if strings.HasSuffix(rest, "/messages") {
			convID := strings.TrimSuffix(rest, "/messages")
			switch r.Method {
			case http.MethodGet:
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{
						{"id": "01JFM000000000000000MSG001", "conversation_id": convID, "role": "user", "text": "hello"},
						{"id": "01JFM000000000000000MSG002", "conversation_id": convID, "role": "assistant", "text": "Hello from Atlas via MCP!"},
					},
				})
				return
			case http.MethodPost:
				f.recordIdem(r)
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				f.mu.Lock()
				f.lastMessageText = firstStringField(body, "content")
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
					"id":     convID,
					"run_id": "01JFR0000000000000000RUN01",
				})
				return
			}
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
		writeProblem(w, http.StatusNotFound, "not_found", "Not Found", "run not found")
	})

	mux.HandleFunc("/api/v1/routines/", func(w http.ResponseWriter, r *http.Request) {
		if !f.checkAuth(w, r) {
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, "/api/v1/routines/")
		if strings.HasSuffix(rest, "/run") && r.Method == http.MethodPost {
			f.recordIdem(r)
			routineID := strings.TrimSuffix(rest, "/run")
			f.mu.Lock()
			f.triggeredRoutineID = routineID
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"routine_id": routineID,
				"run_id":     "01JFR000000000000000RTNR01",
				"status":     "dispatched",
			})
			return
		}
		writeProblem(w, http.StatusNotFound, "not_found", "Not Found", "routine not found")
	})

	return mux
}

func (f *fakeAPIServer) checkAuth(w http.ResponseWriter, r *http.Request) bool {
	f.mu.Lock()
	expected := f.expectedBearer
	f.mu.Unlock()
	if expected != "" && r.Header.Get("Authorization") != "Bearer "+expected {
		writeProblem(w, http.StatusUnauthorized, "unauthorized", "Unauthorized", "invalid token for owner@acme.test: Bearer leaked-tok-secret")
		return false
	}
	return true
}

func (f *fakeAPIServer) recordIdem(r *http.Request) {
	f.mu.Lock()
	f.lastIdempotencyKey = r.Header.Get("Idempotency-Key")
	f.mu.Unlock()
}

func (f *fakeAPIServer) serveRunEvents(w http.ResponseWriter, runID string) {
	f.mu.Lock()
	mode := f.streamMode
	deltas := append([]string(nil), f.scriptedReply...)
	f.mu.Unlock()

	t0 := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	mkEnv := func(seq int64, ev gen.HugoEvent) []byte {
		raw, err := gen.EncodeEventEnvelope(gen.EventEnvelope{
			Type:           ev.Type(),
			AccountID:      "01JFA0000000000000000ACME1",
			DeviceID:       "01JFD000000000000000DEV001",
			Seq:            seq,
			Fence:          1,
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
	if mode == "failed" {
		frames = [][]byte{
			mkEnv(1, gen.RunStartedEvent{RunID: runID, Status: "running", Origin: "mcp"}),
			mkEnv(2, gen.RunFailedEvent{RunID: runID, Status: "failed", ErrorCode: "upstream_error", ErrorMessage: "upstream failed with Authorization: Bearer supersecret999"}),
		}
	} else {
		frames = append(frames, mkEnv(1, gen.RunStartedEvent{RunID: runID, Status: "running", Origin: "mcp"}))
		seq := int64(2)
		for _, chunk := range deltas {
			frames = append(frames, mkEnv(seq, gen.RunDeltaEvent{RunID: runID, Status: "running", Kind: "text", Text: chunk}))
			seq++
		}
		frames = append(frames, mkEnv(seq, gen.RunFinishedEvent{
			RunID:  runID,
			Status: "finished",
			Usage:  gen.EventRunUsage{InputTokens: 8, OutputTokens: 6},
		}))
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

func newTestClient(t *testing.T, baseURL, bearer string) *gen.ClientWithResponses {
	t.Helper()
	client, err := gen.NewClientWithResponses(baseURL, gen.WithRequestEditorFn(func(_ context.Context, req *http.Request) error {
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		return nil
	}))
	if err != nil {
		t.Fatalf("NewClientWithResponses: %v", err)
	}
	return client
}

type stdioClient struct {
	t      *testing.T
	inW    *io.PipeWriter
	outR   *bufio.Reader
	doneCh chan error
}

func startStdioSession(t *testing.T, srv *Server) *stdioClient {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())

	doneCh := make(chan error, 1)
	go func() {
		err := srv.Serve(ctx, inR, outW)
		_ = outW.Close()
		doneCh <- err
	}()

	sc := &stdioClient{
		t:      t,
		inW:    inW,
		outR:   bufio.NewReader(outR),
		doneCh: doneCh,
	}
	t.Cleanup(func() {
		cancel()
		_ = inW.Close()
		<-doneCh
	})
	return sc
}

func (c *stdioClient) send(req map[string]any) jsonRPCResponse {
	c.t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		c.t.Fatalf("marshal request: %v", err)
	}
	raw = append(raw, '\n')
	if _, err := c.inW.Write(raw); err != nil {
		c.t.Fatalf("write request: %v", err)
	}
	line, err := c.outR.ReadBytes('\n')
	if err != nil {
		c.t.Fatalf("read response: %v", err)
	}
	var resp jsonRPCResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		c.t.Fatalf("unmarshal response %q: %v", string(line), err)
	}
	return resp
}

func (c *stdioClient) notify(req map[string]any) {
	c.t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		c.t.Fatalf("marshal notification: %v", err)
	}
	raw = append(raw, '\n')
	if _, err := c.inW.Write(raw); err != nil {
		c.t.Fatalf("write notification: %v", err)
	}
}

func TestMCPSERVE_AC1_SendMessageForAtlasReturnsScriptedReply(t *testing.T) {
	fs := newFakeAPIServer(t)
	httpSrv := fs.startHTTP()
	client := newTestClient(t, httpSrv.URL, fs.expectedBearer)

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugo-mcp", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())
	srv := NewServer(NewAPIBackend(client, client, func() string { return "idem-mcp-001" }), WithLogger(logger))
	sc := startStdioSession(t, srv)

	// Handshake: initialize + notifications/initialized.
	initResp := sc.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params":  map[string]any{"protocolVersion": DefaultProtocolVersion},
	})
	if initResp.Error != nil {
		t.Fatalf("initialize error: %+v", initResp.Error)
	}
	initResult, _ := initResp.Result.(map[string]any)
	serverInfo, _ := initResult["serverInfo"].(map[string]any)
	if serverInfo["version"] != buildinfo.FullVersion() {
		t.Fatalf("serverInfo.version = %v, want %q", serverInfo["version"], buildinfo.FullVersion())
	}
	sc.notify(map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})

	// Call send_message for bot atlas.
	const userPrompt = "please do not log this private prompt content"
	callResp := sc.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name": ToolSendMessage,
			"arguments": map[string]any{
				"bot":  "atlas",
				"text": userPrompt,
			},
		},
	})
	if callResp.Error != nil {
		t.Fatalf("send_message RPC error: %+v", callResp.Error)
	}

	rawRes, _ := json.Marshal(callResp.Result)
	var toolRes ports.MCPToolResult
	if err := json.Unmarshal(rawRes, &toolRes); err != nil {
		t.Fatalf("decode MCPToolResult: %v", err)
	}
	if toolRes.IsError {
		t.Fatalf("send_message returned IsError=true: %+v", toolRes)
	}
	if len(toolRes.Content) != 1 || toolRes.Content[0].Text != "Hello from Atlas via MCP!" {
		t.Fatalf("send_message content = %+v, want scripted reply %q", toolRes.Content, "Hello from Atlas via MCP!")
	}
	if fs.lastIdempotencyKey != "idem-mcp-001" {
		t.Fatalf("Idempotency-Key = %q, want idem-mcp-001", fs.lastIdempotencyKey)
	}

	// Verify structured mcp.mcp_serve log carries required fields and never logs message content.
	if strings.Contains(logBuf.String(), userPrompt) || strings.Contains(logBuf.String(), "Hello from Atlas") {
		t.Fatalf("structured log leaked message content: %s", logBuf.String())
	}
	var foundSendLog bool
	for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid telemetry JSON line %q: %v", line, err)
		}
		if rec["msg"] == "mcp.mcp_serve" && rec["outcome"] == "send_message_ok" {
			foundSendLog = true
			for _, field := range []string{"ts", "level", "msg", "service", "version", "commit", "trace_id", "span_id", "account_id", "bot_id", "run_id", "outcome"} {
				if _, ok := rec[field]; !ok {
					t.Fatalf("log missing required field %q: %v", field, rec)
				}
			}
		}
	}
	if !foundSendLog {
		t.Fatalf("expected mcp.mcp_serve send_message_ok record in %s", logBuf.String())
	}
}

func TestMCPSERVE_AC2_ToolListIsStrictlyAllowedSetWithoutApprovalsOrSecrets(t *testing.T) {
	fs := newFakeAPIServer(t)
	httpSrv := fs.startHTTP()
	client := newTestClient(t, httpSrv.URL, fs.expectedBearer)
	srv := NewServer(NewAPIBackend(client, client, nil))
	sc := startStdioSession(t, srv)

	listResp := sc.send(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	})
	if listResp.Error != nil {
		t.Fatalf("tools/list error: %+v", listResp.Error)
	}

	raw, _ := json.Marshal(listResp.Result)
	var parsed struct {
		Tools []ports.MCPTool `json:"tools"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("decode tools/list: %v", err)
	}

	wantOrder := []string{
		ToolListBots,
		ToolSendMessage,
		ToolReadTranscript,
		ToolListRoutines,
		ToolRunRoutine,
	}
	if len(parsed.Tools) != len(wantOrder) {
		t.Fatalf("len(tools) = %d, want exactly %d (%v)", len(parsed.Tools), len(wantOrder), wantOrder)
	}

	forbiddenKeywords := []string{
		"approv", "secret", "credential", "token", "keychain", "password",
		"delete", "remove", "destroy", "setting", "config", "policy", "plugin",
	}
	for i, tool := range parsed.Tools {
		if tool.Name != wantOrder[i] {
			t.Fatalf("tool[%d].Name = %q, want %q", i, tool.Name, wantOrder[i])
		}
		if tool.Annotations == nil || tool.Annotations.IsDestructive() {
			t.Fatalf("tool %q must declare non-destructive annotations", tool.Name)
		}
		combined := strings.ToLower(tool.Name + " " + tool.Description + " " + string(tool.InputSchema))
		for _, kw := range forbiddenKeywords {
			if strings.Contains(combined, kw) {
				t.Fatalf("tool %q mentions forbidden capability %q", tool.Name, kw)
			}
		}
	}

	// Explicitly verify calling disallowed tools is rejected with -32602 (ErrUnknownTool).
	disallowed := []string{
		"answer_approval",
		"approve",
		"read_secret",
		"get_secret",
		"request_secret",
		"get_credentials",
		"delete_bot",
		"update_settings",
	}
	for idx, name := range disallowed {
		resp := sc.send(map[string]any{
			"jsonrpc": "2.0",
			"id":      100 + idx,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": map[string]any{}},
		})
		if resp.Error == nil || resp.Error.Code != -32602 {
			t.Fatalf("disallowed tool %q returned %+v, want JSON-RPC -32602", name, resp)
		}
	}
}

func TestMCPSERVE_AC3_AllAllowedToolsErrorsAndCompiledHugoMCPServe(t *testing.T) {
	t.Run("all_allowed_tools_and_error_scrubbing", func(t *testing.T) {
		fs := newFakeAPIServer(t)
		httpSrv := fs.startHTTP()
		client := newTestClient(t, httpSrv.URL, fs.expectedBearer)
		srv := NewServer(NewAPIBackend(client, client, func() string { return "idem-fixed" }))
		sc := startStdioSession(t, srv)

		// 1. list_bots
		resp := sc.send(map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": ToolListBots, "arguments": map[string]any{"limit": 10}},
		})
		if resp.Error != nil {
			t.Fatalf("list_bots error: %+v", resp.Error)
		}
		if !strings.Contains(mustMarshal(t, resp.Result), `"atlas"`) {
			t.Fatalf("list_bots missing atlas: %+v", resp.Result)
		}

		// 2. read_transcript
		resp = sc.send(map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "tools/call",
			"params": map[string]any{"name": ToolReadTranscript, "arguments": map[string]any{"conversation_id": "01JFC000000000000000CONV01"}},
		})
		if resp.Error != nil || !strings.Contains(mustMarshal(t, resp.Result), "01JFM000000000000000MSG002") {
			t.Fatalf("read_transcript unexpected response: %+v", resp)
		}

		// 3. list_routines (resolving bot by slug "atlas")
		resp = sc.send(map[string]any{
			"jsonrpc": "2.0", "id": 3, "method": "tools/call",
			"params": map[string]any{"name": ToolListRoutines, "arguments": map[string]any{"bot": "atlas"}},
		})
		if resp.Error != nil || !strings.Contains(mustMarshal(t, resp.Result), "daily-digest") {
			t.Fatalf("list_routines unexpected response: %+v", resp)
		}

		// 4. run_routine (with explicit idempotency_key)
		resp = sc.send(map[string]any{
			"jsonrpc": "2.0", "id": 4, "method": "tools/call",
			"params": map[string]any{"name": ToolRunRoutine, "arguments": map[string]any{
				"routine_id":      "01JFRTN00000000000000RTN01",
				"idempotency_key": "caller-idem-42",
			}},
		})
		if resp.Error != nil || fs.triggeredRoutineID != "01JFRTN00000000000000RTN01" || fs.lastIdempotencyKey != "caller-idem-42" {
			t.Fatalf("run_routine unexpected result=%+v routine=%q idem=%q", resp, fs.triggeredRoutineID, fs.lastIdempotencyKey)
		}

		// 5. send_message offline 202 queued
		fs.mu.Lock()
		fs.streamMode = "queued"
		fs.mu.Unlock()
		resp = sc.send(map[string]any{
			"jsonrpc": "2.0", "id": 5, "method": "tools/call",
			"params": map[string]any{"name": ToolSendMessage, "arguments": map[string]any{"bot": "atlas", "text": "offline test"}},
		})
		if resp.Error != nil || !strings.Contains(mustMarshal(t, resp.Result), "Message queued") {
			t.Fatalf("queued send_message unexpected: %+v", resp)
		}

		// 6. send_message failed run scrubs bearer token from tool error text
		fs.mu.Lock()
		fs.streamMode = "failed"
		fs.mu.Unlock()
		resp = sc.send(map[string]any{
			"jsonrpc": "2.0", "id": 6, "method": "tools/call",
			"params": map[string]any{"name": ToolSendMessage, "arguments": map[string]any{"bot": "atlas", "text": "fail test"}},
		})
		if resp.Error != nil {
			t.Fatalf("failed run should return tool IsError, not JSON-RPC error: %+v", resp.Error)
		}
		resJSON := mustMarshal(t, resp.Result)
		if !strings.Contains(resJSON, `"isError":true`) || strings.Contains(resJSON, "supersecret999") {
			t.Fatalf("failed run result must set isError and scrub bearer token: %s", resJSON)
		}

		// 7. Unknown parameter rejected with -32602; unknown method rejected with -32601; ping works.
		badArgResp := sc.send(map[string]any{
			"jsonrpc": "2.0", "id": 7, "method": "tools/call",
			"params": map[string]any{"name": ToolListBots, "arguments": map[string]any{"secret": "nope"}},
		})
		if badArgResp.Error == nil || badArgResp.Error.Code != -32602 {
			t.Fatalf("unknown arg expected -32602, got %+v", badArgResp)
		}
		unknownMethod := sc.send(map[string]any{"jsonrpc": "2.0", "id": 8, "method": "secrets/read"})
		if unknownMethod.Error == nil || unknownMethod.Error.Code != -32601 {
			t.Fatalf("unknown method expected -32601, got %+v", unknownMethod)
		}
		pingResp := sc.send(map[string]any{"jsonrpc": "2.0", "id": 9, "method": "ping"})
		if pingResp.Error != nil {
			t.Fatalf("ping error: %+v", pingResp.Error)
		}

		// 8. 401 auth refusal scrubs email and token.
		badClient := newTestClient(t, httpSrv.URL, "wrong-token")
		badSrv := NewServer(NewAPIBackend(badClient, badClient, nil))
		badSC := startStdioSession(t, badSrv)
		unauthResp := badSC.send(map[string]any{
			"jsonrpc": "2.0", "id": 10, "method": "tools/call",
			"params": map[string]any{"name": ToolListBots, "arguments": map[string]any{}},
		})
		unauthJSON := mustMarshal(t, unauthResp.Result)
		if strings.Contains(unauthJSON, "owner@acme.test") || strings.Contains(unauthJSON, "leaked-tok-secret") {
			t.Fatalf("401 tool error leaked email or bearer token: %s", unauthJSON)
		}
	})

	t.Run("compiled_hugo_mcp_serve_over_unix_socket", func(t *testing.T) {
		fs := newFakeAPIServer(t)
		sockPath := fs.startSocket()

		repoRoot := findRepoRoot(t)
		binPath := filepath.Join(t.TempDir(), "hugo")
		if runtime.GOOS == "windows" {
			binPath += ".exe"
		}
		buildCmd := exec.Command("go", "build", "-o", binPath, "./cmd/hugo")
		buildCmd.Dir = repoRoot
		if out, err := buildCmd.CombinedOutput(); err != nil {
			t.Fatalf("go build ./cmd/hugo: %v\n%s", err, out)
		}

		input := strings.Join([]string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`,
			`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
			`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"send_message","arguments":{"bot":"atlas","text":"ping"}}}`,
		}, "\n") + "\n"

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binPath, "--socket", sockPath, "--token", fs.expectedBearer, "mcp", "serve")
		cmd.Stdin = strings.NewReader(input)
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("hugo mcp serve failed: %v\nstderr=%s\nstdout=%s", err, stderr.String(), stdout.String())
		}

		lines := strings.Split(strings.TrimSpace(stdout.String()), "\n")
		if len(lines) != 3 {
			t.Fatalf("expected 3 JSON-RPC response lines (initialize, tools/list, tools/call), got %d:\n%s", len(lines), stdout.String())
		}
		if !strings.Contains(lines[2], "Hello from Atlas via MCP!") {
			t.Fatalf("send_message response missing scripted reply: %s", lines[2])
		}
	})
}

func mustMarshal(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}

func findRepoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("could not locate go.mod from %s", wd)
		}
		dir = parent
	}
}

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }
func int64Ptr(n int64) *int64 { return &n }
