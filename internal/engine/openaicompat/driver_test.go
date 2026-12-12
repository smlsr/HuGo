package openaicompat_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/cmd/hugo-fakes/llm"
	"github.com/hugo-ai/hugo/internal/engine/openaicompat"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	dir := wd
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatalf("go.mod not found above %s", wd)
		}
		dir = parent
	}
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join(repoRoot(t), "fixtures", "data", "engines", "openaicompat", name)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return data
}

func newRecordedServer(t *testing.T, chunkDelay time.Duration) *httptest.Server {
	t.Helper()
	modelsJSON := readFixture(t, "models.json")
	textSSE := readFixture(t, "chat_text_stream.sse")
	toolSSE := readFixture(t, "chat_tool_call_stream.sse")

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(modelsJSON)
			return

		case r.Method == http.MethodPost && r.URL.Path == "/v1/chat/completions":
			var req struct {
				Model string `json:"model"`
				Tools []any  `json:"tools"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}
			sse := textSSE
			if len(req.Tools) > 0 {
				sse = toolSSE
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			frames := strings.Split(string(sse), "\n\n")
			for _, frame := range frames {
				frame = strings.TrimSpace(frame)
				if frame == "" {
					continue
				}
				if chunkDelay > 0 {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(chunkDelay):
					}
				}
				_, _ = fmt.Fprintf(w, "%s\n\n", frame)
				if flusher != nil {
					flusher.Flush()
				}
			}
			return

		default:
			http.NotFound(w, r)
		}
	}))
}

// TestAC1_RecordedExchangeConformanceAndUsage verifies AC-1:
// Given the recorded exchange, when the OpenAI-compatible driver streams a turn
// with one tool, then the conformance suite passes and usage is reported.
func TestAC1_RecordedExchangeConformanceAndUsage(t *testing.T) {
	srv := newRecordedServer(t, 0)
	defer srv.Close()

	slowSrv := newRecordedServer(t, 25*time.Millisecond)
	defer slowSrv.Close()

	drv, err := openaicompat.New(openaicompat.Config{
		BaseURL: srv.URL,
	})
	if err != nil {
		t.Fatalf("openaicompat.New: %v", err)
	}
	cancelDrv, err := openaicompat.New(openaicompat.Config{
		BaseURL: slowSrv.URL,
	})
	if err != nil {
		t.Fatalf("openaicompat.New cancel: %v", err)
	}

	conformance.Run(t, conformance.Config{
		Driver:       drv,
		CancelDriver: cancelDrv,
		Model:        "qwen2.5-coder:7b",
	})

	// Explicitly verify recorded tool-call turn usage and streamed deltas.
	out := make(chan ports.Delta, 32)
	msg, err := drv.Stream(context.Background(), ports.TurnRequest{
		Model: "qwen2.5-coder:7b",
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")}},
		},
		Tools: []ports.ToolSpec{
			{
				Name:        "echo",
				Description: "Echoes text.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
			},
		},
	}, out)
	if err != nil {
		t.Fatalf("Stream tool turn failed: %v", err)
	}

	var deltaUsage *ports.TokenUsage
	for d := range out {
		if d.Kind == ports.DeltaUsage && d.Usage != nil {
			u := *d.Usage
			deltaUsage = &u
		}
	}
	if msg.Usage.InputTokens != 24 || msg.Usage.OutputTokens != 11 || msg.Usage.TotalTokens != 35 {
		t.Fatalf("usage = %+v, want 24/11/35", msg.Usage)
	}
	if deltaUsage == nil || *deltaUsage != msg.Usage {
		t.Fatalf("delta usage = %+v, want %+v", deltaUsage, msg.Usage)
	}

	// Also verify interoperability against hugo-fakes /fake/llm.
	t.Run("HugoFakesLLMInterop", func(t *testing.T) {
		h, err := llm.NewHandlerFromDir(filepath.Join(repoRoot(t), "fixtures", "data", "llm"))
		if err != nil {
			t.Fatalf("llm.NewHandlerFromDir: %v", err)
		}
		fakeSrv := httptest.NewServer(h)
		defer fakeSrv.Close()

		fakeDrv, err := openaicompat.New(openaicompat.Config{
			BaseURL: fakeSrv.URL + "/fake/llm",
		})
		if err != nil {
			t.Fatalf("openaicompat.New hugo-fakes: %v", err)
		}
		models, err := fakeDrv.Models(context.Background())
		if err != nil || len(models) < 2 {
			t.Fatalf("Models() = %+v, err=%v; want >= 2 models", models, err)
		}
		ch := make(chan ports.Delta, 32)
		got, err := fakeDrv.Stream(context.Background(), ports.TurnRequest{
			Model: "fake-fast",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")}},
			},
			Tools: []ports.ToolSpec{
				{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)},
			},
		}, ch)
		if err != nil {
			t.Fatalf("Stream against hugo-fakes failed: %v", err)
		}
		for range ch {
		}
		if got.Usage.InputTokens != 12 || got.Usage.OutputTokens != 7 || got.Usage.TotalTokens != 19 {
			t.Fatalf("hugo-fakes usage = %+v, want 12/7/19", got.Usage)
		}
		if calls := got.ToolCalls(); len(calls) != 1 || calls[0].Name != "echo" {
			t.Fatalf("hugo-fakes tool calls = %+v, want echo", calls)
		}
	})
}

// TestAC2_NoToolSupportReturnsErrNoToolSupportBeforeStreaming verifies AC-2:
// Given a server without tool-call support, when a turn with tools is sent,
// then the driver returns engine.ErrNoToolSupport before streaming.
func TestAC2_NoToolSupportReturnsErrNoToolSupportBeforeStreaming(t *testing.T) {
	toolReq := ports.TurnRequest{
		Model: "tinyllama:1.1b",
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("call echo")}},
		},
		Tools: []ports.ToolSpec{
			{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)},
		},
	}

	t.Run("DriverCapabilitiesToolCallsFalse", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			hits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		drv, err := openaicompat.New(openaicompat.Config{
			BaseURL: srv.URL,
			Capabilities: &ports.EngineCapabilities{
				Streaming:    true,
				ToolCalls:    false,
				Vision:       false,
				SystemPrompt: true,
			},
		})
		if err != nil {
			t.Fatalf("openaicompat.New: %v", err)
		}

		out := make(chan ports.Delta, 8)
		msg, err := drv.Stream(context.Background(), toolReq, out)
		if !errors.Is(err, engine.ErrNoToolSupport) {
			t.Fatalf("err = %v, want engine.ErrNoToolSupport", err)
		}
		if msg != nil {
			t.Fatalf("msg = %+v, want nil", msg)
		}
		if hits.Load() != 0 {
			t.Fatalf("HTTP hits = %d, want 0 before streaming", hits.Load())
		}
		var deltas int
		for range out {
			deltas++
		}
		if deltas != 0 {
			t.Fatalf("deltas emitted = %d, want 0", deltas)
		}
	})

	t.Run("ModelCatalogAdvertisesNoToolCalls", func(t *testing.T) {
		modelsJSON := readFixture(t, "models.json")
		var chatHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/v1/models" {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(modelsJSON)
				return
			}
			chatHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer srv.Close()

		drv, err := openaicompat.New(openaicompat.Config{BaseURL: srv.URL})
		if err != nil {
			t.Fatalf("openaicompat.New: %v", err)
		}
		models, err := drv.Models(context.Background())
		if err != nil {
			t.Fatalf("Models: %v", err)
		}
		foundTiny := false
		for _, m := range models {
			if m.ID == "tinyllama:1.1b" {
				foundTiny = true
				if m.ToolCalls {
					t.Fatalf("tinyllama:1.1b ToolCalls = true, want false")
				}
			}
		}
		if !foundTiny {
			t.Fatalf("tinyllama:1.1b missing from Models()")
		}

		out := make(chan ports.Delta, 8)
		msg, err := drv.Stream(context.Background(), toolReq, out)
		if !errors.Is(err, engine.ErrNoToolSupport) {
			t.Fatalf("err = %v, want engine.ErrNoToolSupport", err)
		}
		if msg != nil {
			t.Fatalf("msg = %+v, want nil", msg)
		}
		if chatHits.Load() != 0 {
			t.Fatalf("/v1/chat/completions hits = %d, want 0", chatHits.Load())
		}
		for d := range out {
			t.Fatalf("unexpected delta emitted before error: %+v", d)
		}
	})

	t.Run("ServerRejectsToolsWith400BeforeStreaming", func(t *testing.T) {
		errJSON := readFixture(t, "chat_no_tool_support_error.json")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write(errJSON)
		}))
		defer srv.Close()

		drv, err := openaicompat.New(openaicompat.Config{BaseURL: srv.URL})
		if err != nil {
			t.Fatalf("openaicompat.New: %v", err)
		}

		out := make(chan ports.Delta, 8)
		msg, err := drv.Stream(context.Background(), toolReq, out)
		if !errors.Is(err, engine.ErrNoToolSupport) {
			t.Fatalf("err = %v, want engine.ErrNoToolSupport", err)
		}
		if msg != nil {
			t.Fatalf("msg = %+v, want nil", msg)
		}
		for d := range out {
			t.Fatalf("unexpected delta emitted on 400: %+v", d)
		}
	})
}

// TestAC3_MappingAuthRateLimitAndSecretHygiene verifies AC-3:
// request/response mapping (system, text, images, tool calls/results, thinking,
// usage), base URL normalization, optional key via ports.Secrets, auth/rate-limit
// error mapping, and zero secret/content leakage in logs or errors.
func TestAC3_MappingAuthRateLimitAndSecretHygiene(t *testing.T) {
	t.Run("RequestMappingImagesToolsAndThinking", func(t *testing.T) {
		var capturedBody map[string]any
		var capturedAuth string
		var capturedReferer string

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedAuth = r.Header.Get("Authorization")
			capturedReferer = r.Header.Get("HTTP-Referer")
			if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprint(w,
				"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"model\":\"deepseek-r1\",\"choices\":[{\"index\":0,\"delta\":{\"reasoning_content\":\"thinking...\"},\"finish_reason\":null}]}\n\n"+
					"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"model\":\"deepseek-r1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"done\"},\"finish_reason\":\"stop\"}]}\n\n"+
					"data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"model\":\"deepseek-r1\",\"choices\":[],\"usage\":{\"prompt_tokens\":30,\"completion_tokens\":10,\"total_tokens\":40,\"prompt_tokens_details\":{\"cached_tokens\":12}}}\n\n"+
					"data: [DONE]\n\n",
			)
		}))
		defer srv.Close()

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		drv, err := openaicompat.New(openaicompat.Config{
			BaseURL: srv.URL + "/v1/",
			Headers: map[string]string{"HTTP-Referer": "https://hugo.localtest.me"},
			Logger:  logger,
		})
		if err != nil {
			t.Fatalf("openaicompat.New: %v", err)
		}

		out := make(chan ports.Delta, 16)
		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:  "deepseek-r1",
			System: []ports.ContentBlock{ports.TextBlock("You are Atlas.")},
			Messages: []ports.Message{
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						ports.TextBlock("inspect this screenshot"),
						{Kind: ports.BlockKindImage, MediaType: "image/png", Data: []byte("PNGDATA")},
						{Kind: ports.BlockKindImage, URL: "https://example.test/pic.jpg"},
					},
				},
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "call_img_1",
							Name:      "echo",
							Arguments: json.RawMessage(`{"text":"ok"}`),
						}),
					},
				},
				{
					Role: ports.RoleTool,
					Blocks: []ports.ContentBlock{
						ports.ToolOutputBlock(ports.ToolOutput{
							ToolCallID: "call_img_1",
							ToolName:   "echo",
							Content:    `{"echo":"ok"}`,
						}),
					},
				},
			},
			Tools: []ports.ToolSpec{
				{Name: "echo", Description: "Echo", InputSchema: json.RawMessage(`{"type":"object"}`)},
			},
			MaxOut: 512,
			Effort: "medium",
			Metadata: map[string]string{
				"account_id": "acct_acme",
				"bot_id":     "bot_atlas",
				"run_id":     "run_123",
			},
		}, out)
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}

		var gotThinking bool
		for d := range out {
			if d.Kind == ports.DeltaThinking && d.Text == "thinking..." {
				gotThinking = true
			}
		}
		if !gotThinking {
			t.Fatalf("expected DeltaThinking")
		}
		if capturedAuth != "" {
			t.Fatalf("expected no Authorization header when key unset, got %q", capturedAuth)
		}
		if capturedReferer != "https://hugo.localtest.me" {
			t.Fatalf("HTTP-Referer = %q, want https://hugo.localtest.me", capturedReferer)
		}
		if msg.Usage.CacheReadTokens != 12 {
			t.Fatalf("CacheReadTokens = %d, want 12", msg.Usage.CacheReadTokens)
		}
		if msg.Text() != "done" {
			t.Fatalf("msg.Text() = %q, want done", msg.Text())
		}

		// Check mapped request structure (system + multipart user + assistant + tool).
		rawMsgs, ok := capturedBody["messages"].([]any)
		if !ok || len(rawMsgs) != 4 {
			t.Fatalf("messages len = %d, want 4 (%v)", len(rawMsgs), capturedBody["messages"])
		}
		userMsg := rawMsgs[1].(map[string]any)
		parts, ok := userMsg["content"].([]any)
		if !ok || len(parts) != 3 {
			t.Fatalf("user multipart content len = %d, want 3", len(parts))
		}
		imgPart := parts[1].(map[string]any)["image_url"].(map[string]any)["url"].(string)
		if !strings.HasPrefix(imgPart, "data:image/png;base64,") {
			t.Fatalf("inline image url = %q, want data:image/png;base64,...", imgPart)
		}
		if capturedBody["max_tokens"].(float64) != 512 {
			t.Fatalf("max_tokens = %v, want 512", capturedBody["max_tokens"])
		}
		if capturedBody["reasoning_effort"] != "medium" {
			t.Fatalf("reasoning_effort = %v, want medium", capturedBody["reasoning_effort"])
		}

		// Verify structured eng.eng_compat log contains IDs and outcome, never message content.
		logLine := logBuf.String()
		if !strings.Contains(logLine, `"msg":"eng.eng_compat"`) || !strings.Contains(logLine, `"outcome":"ok"`) {
			t.Fatalf("expected eng.eng_compat log with outcome=ok, got %s", logLine)
		}
		if strings.Contains(logLine, "inspect this screenshot") {
			t.Fatalf("message content leaked into log: %s", logLine)
		}
	})

	t.Run("SecretsAuth401AndRateLimit429", func(t *testing.T) {
		const secretKey = "sk-openrouter-super-secret-value-999"
		secrets := fakes.NewMemorySecrets()
		if err := secrets.Put(context.Background(), "env:OPENROUTER_API_KEY", secretKey); err != nil {
			t.Fatalf("secrets.Put: %v", err)
		}

		var statusToReturn atomic.Int32
		statusToReturn.Store(http.StatusUnauthorized)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+secretKey {
				http.Error(w, "missing key", http.StatusBadRequest)
				return
			}
			code := int(statusToReturn.Load())
			if code == http.StatusTooManyRequests {
				w.Header().Set("Retry-After", "3")
				w.WriteHeader(code)
				_, _ = fmt.Fprintf(w, `{"error":{"message":"rate limit hit for key %s"}}`, secretKey)
				return
			}
			w.WriteHeader(code)
			_, _ = fmt.Fprintf(w, `{"error":{"message":"invalid api key %s"}}`, secretKey)
		}))
		defer srv.Close()

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		drv, err := openaicompat.New(openaicompat.Config{
			BaseURL:   srv.URL,
			APIKeyRef: "env:OPENROUTER_API_KEY",
			Secrets:   secrets,
			Logger:    logger,
		})
		if err != nil {
			t.Fatalf("openaicompat.New: %v", err)
		}

		req := ports.TurnRequest{
			Model:    "qwen2.5-coder:7b",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}

		// 401 -> engine.ErrAuth, zero secret leakage.
		_, err = drv.Stream(context.Background(), req, nil)
		if !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("401 err = %v, want engine.ErrAuth", err)
		}
		if strings.Contains(err.Error(), secretKey) || strings.Contains(logBuf.String(), secretKey) {
			t.Fatalf("secret leaked on 401: err=%q log=%q", err.Error(), logBuf.String())
		}

		// 429 -> engine.ErrRateLimited with RetryAfter == 3s, zero secret leakage.
		statusToReturn.Store(http.StatusTooManyRequests)
		_, err = drv.Stream(context.Background(), req, nil)
		if !errors.Is(err, engine.ErrRateLimited) {
			t.Fatalf("429 err = %v, want engine.ErrRateLimited", err)
		}
		var rle *engine.RateLimitError
		if !errors.As(err, &rle) || rle.RetryAfter != 3*time.Second {
			t.Fatalf("429 RateLimitError = %+v, want RetryAfter=3s", rle)
		}
		if strings.Contains(err.Error(), secretKey) || strings.Contains(logBuf.String(), secretKey) {
			t.Fatalf("secret leaked on 429: err=%q log=%q", err.Error(), logBuf.String())
		}

		// 402 -> engine.ErrNoCredit.
		statusToReturn.Store(http.StatusPaymentRequired)
		_, err = drv.Stream(context.Background(), req, nil)
		if !errors.Is(err, engine.ErrNoCredit) {
			t.Fatalf("402 err = %v, want engine.ErrNoCredit", err)
		}
	})
}
