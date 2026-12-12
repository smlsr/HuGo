package openai_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/engine/openai"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
)

func fixturePath(t *testing.T, name string) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "fixtures", "data", "engines", "openai", name)
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(fixturePath(t, name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func serveSSE(w http.ResponseWriter, r *http.Request, payload []byte, frameDelay time.Duration) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	flusher, _ := w.(http.Flusher)
	frames := strings.Split(string(payload), "\n\n")
	for _, frame := range frames {
		if strings.TrimSpace(frame) == "" {
			continue
		}
		if frameDelay > 0 {
			timer := time.NewTimer(frameDelay)
			select {
			case <-r.Context().Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
		_, _ = io.WriteString(w, frame+"\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
}

// TestAC1_OpenAIDriverStreamsToolCallAndPassesConformance verifies AC-1:
// given the recorded Responses API SSE exchanges under fixtures/data/engines/openai/,
// the OpenAI driver passes the full engine conformance suite and reports usage and tool calls.
func TestAC1_OpenAIDriverStreamsToolCallAndPassesConformance(t *testing.T) {
	textSSE := readFixture(t, "text_stream.sse")
	toolSSE := readFixture(t, "tool_call_stream.sse")

	var (
		mu         sync.Mutex
		lastAuth   string
		lastPath   string
		lastReqRaw map[string]any
	)

	newServer := func(delay time.Duration) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "read body", http.StatusBadRequest)
				return
			}
			var decoded map[string]any
			if err := json.Unmarshal(body, &decoded); err != nil {
				http.Error(w, "bad json", http.StatusBadRequest)
				return
			}

			mu.Lock()
			lastAuth = r.Header.Get("Authorization")
			lastPath = r.URL.Path
			lastReqRaw = decoded
			mu.Unlock()

			if tools, ok := decoded["tools"].([]any); ok && len(tools) > 0 {
				serveSSE(w, r, toolSSE, delay)
				return
			}
			serveSSE(w, r, textSSE, delay)
		}))
	}

	srv := newServer(0)
	defer srv.Close()

	slowSrv := newServer(15 * time.Millisecond)
	defer slowSrv.Close()

	drv := openai.New(openai.Config{
		APIKey:  "sk-test-recorded-fixture-key",
		BaseURL: srv.URL + "/v1",
	})
	cancelDrv := openai.New(openai.Config{
		APIKey:  "sk-test-recorded-fixture-key",
		BaseURL: slowSrv.URL + "/v1",
	})

	conformance.Run(t, conformance.Config{
		Driver:       drv,
		CancelDriver: cancelDrv,
	})

	// Explicitly verify the recorded tool-call turn shape, usage, and wire request.
	out := make(chan ports.Delta, 32)
	var deltas []ports.Delta
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range out {
			deltas = append(deltas, d)
		}
	}()

	msg, err := drv.Stream(context.Background(), ports.TurnRequest{
		Model:  "gpt-4.1",
		System: []ports.ContentBlock{ports.TextBlock("You are Atlas.")},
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
	<-done

	if msg.StopReason != ports.StopReasonToolUse {
		t.Fatalf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ID != "call_openai_1" || calls[0].Name != "echo" {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}
	if string(calls[0].Arguments) != `{"text":"hello"}` {
		t.Fatalf("tool arguments = %s, want {\"text\":\"hello\"}", string(calls[0].Arguments))
	}
	if msg.Usage.InputTokens != 42 || msg.Usage.OutputTokens != 18 || msg.Usage.TotalTokens != 60 {
		t.Fatalf("unexpected usage: %+v", msg.Usage)
	}

	var sawUsageDelta bool
	for _, d := range deltas {
		if d.Kind == ports.DeltaUsage && d.Usage != nil && d.Usage.TotalTokens == 60 {
			sawUsageDelta = true
		}
	}
	if !sawUsageDelta {
		t.Fatalf("expected DeltaUsage with TotalTokens=60, got deltas %+v", deltas)
	}

	mu.Lock()
	defer mu.Unlock()
	if lastPath != "/v1/responses" {
		t.Errorf("request path = %q, want /v1/responses", lastPath)
	}
	if lastAuth != "Bearer sk-test-recorded-fixture-key" {
		t.Errorf("Authorization header = %q, want Bearer key", lastAuth)
	}
	if lastReqRaw["instructions"] != "You are Atlas." {
		t.Errorf("instructions = %v, want %q", lastReqRaw["instructions"], "You are Atlas.")
	}
	if streamFlag, _ := lastReqRaw["stream"].(bool); !streamFlag {
		t.Errorf("stream = %v, want true", lastReqRaw["stream"])
	}
}

// TestAC2_RateLimit429ReturnsErrRateLimitedWithRetryAfter verifies AC-2:
// given an HTTP 429 with Retry-After, Stream closes out and returns engine.ErrRateLimited
// wrapped in *engine.RateLimitError carrying the parsed delay.
func TestAC2_RateLimit429ReturnsErrRateLimitedWithRetryAfter(t *testing.T) {
	body429 := readFixture(t, "rate_limit_429.json")
	body401 := readFixture(t, "auth_401.json")

	t.Run("DeltaSeconds", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "7")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write(body429)
		}))
		defer srv.Close()

		drv := openai.New(openai.Config{
			APIKey:  "sk-test-rate-limit-key",
			BaseURL: srv.URL + "/v1",
		})
		out := make(chan ports.Delta, 4)
		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "gpt-4.1",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, out)
		if msg != nil {
			t.Fatalf("expected nil message on 429, got %+v", msg)
		}
		if !errors.Is(err, engine.ErrRateLimited) {
			t.Fatalf("error = %v, want errors.Is(_, engine.ErrRateLimited)", err)
		}
		var rl *engine.RateLimitError
		if !errors.As(err, &rl) {
			t.Fatalf("error = %T (%v), want *engine.RateLimitError", err, err)
		}
		if rl.RetryAfter != 7*time.Second {
			t.Fatalf("RetryAfter = %s, want 7s", rl.RetryAfter)
		}
		if _, open := <-out; open {
			t.Fatal("expected delta channel to be closed on 429")
		}
	})

	t.Run("HTTPDate", func(t *testing.T) {
		now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
		retryAt := now.Add(15 * time.Second).UTC().Format(http.TimeFormat)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", retryAt)
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write(body429)
		}))
		defer srv.Close()

		drv := openai.New(openai.Config{
			APIKey:  "sk-test-rate-limit-key",
			BaseURL: srv.URL + "/v1",
			Clock:   fakes.NewFakeClock(now),
		})
		_, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "gpt-4.1",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, nil)
		if !errors.Is(err, engine.ErrRateLimited) {
			t.Fatalf("error = %v, want engine.ErrRateLimited", err)
		}
		var rl *engine.RateLimitError
		if !errors.As(err, &rl) || rl.RetryAfter != 15*time.Second {
			t.Fatalf("RetryAfter = %v, want 15s (err=%v)", rl, err)
		}
	})

	t.Run("Auth401RedactsKey", func(t *testing.T) {
		secretKey := "sk-live-supersecretvalue12345"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write(body401)
		}))
		defer srv.Close()

		drv := openai.New(openai.Config{
			APIKey:  secretKey,
			BaseURL: srv.URL + "/v1",
		})
		_, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "gpt-4.1",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, nil)
		if !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("error = %v, want engine.ErrAuth", err)
		}
		if strings.Contains(err.Error(), secretKey) {
			t.Fatalf("error leaked secret API key: %v", err)
		}
	})
}

// TestAC3_MappingImagesReasoningSecretsAndLogging verifies AC-3:
// request/response wire mapping for images, tool outputs, effort, max_out, cached usage,
// reasoning deltas, incomplete stop reasons, ports.Secrets lookup, and redacted logging.
func TestAC3_MappingImagesReasoningSecretsAndLogging(t *testing.T) {
	pngBytes := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	expectedDataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)

	var captured map[string]any
	ssePayload := strings.Join([]string{
		`event: response.reasoning_summary_text.delta`,
		`data: {"type":"response.reasoning_summary_text.delta","sequence_number":0,"item_id":"rs_1","output_index":0,"summary_index":0,"delta":"thinking step"}`,
		``,
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_1","output_index":1,"content_index":0,"delta":"partial answer"}`,
		``,
		`event: response.incomplete`,
		`data: {"type":"response.incomplete","sequence_number":2,"response":{"id":"resp_inc_1","object":"response","created_at":1765500002,"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"model":"o4-mini","output":[],"usage":{"input_tokens":30,"input_tokens_details":{"cached_tokens":10},"output_tokens":50,"output_tokens_details":{"reasoning_tokens":5},"total_tokens":80}}}`,
		``,
		``,
	}, "\n")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &captured)
		serveSSE(w, r, []byte(ssePayload), 0)
	}))
	defer srv.Close()

	secrets := fakes.NewMemorySecrets()
	const secretVal = "sk-proj-secretFromMemoryStore9999"
	if err := secrets.Put(context.Background(), "env:OPENAI_API_KEY", secretVal); err != nil {
		t.Fatalf("secrets.Put: %v", err)
	}

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	drv := openai.New(openai.Config{
		APIKeyRef: "env:OPENAI_API_KEY",
		Secrets:   secrets,
		BaseURL:   srv.URL + "/v1",
		Logger:    logger,
	})

	out := make(chan ports.Delta, 16)
	var gotThinking string
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range out {
			if d.Kind == ports.DeltaThinking {
				gotThinking += d.Text
			}
		}
	}()

	msg, err := drv.Stream(context.Background(), ports.TurnRequest{
		Model:  "o4-mini",
		Effort: "high",
		MaxOut: 50,
		Metadata: map[string]string{
			"account_id": "acct_acme",
			"bot_id":     "bot_atlas",
			"run_id":     "run_123",
			"api_key":    "should_not_be_forwarded",
		},
		Messages: []ports.Message{
			{
				Role: ports.RoleUser,
				Blocks: []ports.ContentBlock{
					ports.TextBlock("inspect these screenshots"),
					{Kind: ports.BlockKindImage, MediaType: "image/png", Data: pngBytes},
					{Kind: ports.BlockKindImage, URL: "https://example.test/screen.png"},
				},
			},
			{
				Role: ports.RoleAssistant,
				Blocks: []ports.ContentBlock{
					ports.ToolCallBlock(ports.ToolCall{
						ID:        "call_prev_1",
						Name:      "echo",
						Arguments: json.RawMessage(`{"text":"ping"}`),
					}),
				},
			},
			{
				Role: ports.RoleTool,
				Blocks: []ports.ContentBlock{
					ports.ToolOutputBlock(ports.ToolOutput{
						ToolCallID: "call_prev_1",
						ToolName:   "echo",
						Content:    "pong",
					}),
				},
			},
		},
	}, out)
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	<-done

	if gotThinking != "thinking step" {
		t.Errorf("thinking delta = %q, want %q", gotThinking, "thinking step")
	}
	if msg.StopReason != ports.StopReasonMaxTokens {
		t.Errorf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonMaxTokens)
	}
	if msg.Usage.CacheReadTokens != 10 || msg.Usage.TotalTokens != 80 {
		t.Errorf("unexpected usage: %+v", msg.Usage)
	}
	if msg.Text() != "partial answer" {
		t.Errorf("msg.Text() = %q, want %q", msg.Text(), "partial answer")
	}

	rawJSON, _ := json.Marshal(captured)
	wire := string(rawJSON)
	if !strings.Contains(wire, expectedDataURL) {
		t.Errorf("wire request missing base64 data URL image: %s", wire)
	}
	if !strings.Contains(wire, "https://example.test/screen.png") {
		t.Errorf("wire request missing URL image: %s", wire)
	}
	if !strings.Contains(wire, `"type":"function_call"`) || !strings.Contains(wire, `"type":"function_call_output"`) {
		t.Errorf("wire request missing function_call / function_call_output items: %s", wire)
	}
	if !strings.Contains(wire, `"effort":"high"`) {
		t.Errorf("wire request missing reasoning effort: %s", wire)
	}
	if !strings.Contains(wire, `"max_output_tokens":50`) {
		t.Errorf("wire request missing max_output_tokens: %s", wire)
	}
	if strings.Contains(wire, "should_not_be_forwarded") {
		t.Errorf("wire request leaked secret-named metadata key: %s", wire)
	}

	logText := logBuf.String()
	if !strings.Contains(logText, `"msg":"eng.eng_openai"`) || !strings.Contains(logText, `"account_id":"acct_acme"`) || !strings.Contains(logText, `"outcome":"ok"`) {
		t.Errorf("structured log missing required eng.eng_openai fields: %s", logText)
	}
	if strings.Contains(logText, secretVal) || strings.Contains(logText, "inspect these screenshots") {
		t.Errorf("structured log leaked secret or prompt content: %s", logText)
	}

	// Missing key returns ErrAuth without making network calls.
	unauthDrv := openai.New(openai.Config{BaseURL: srv.URL + "/v1"})
	if _, err := unauthDrv.Stream(context.Background(), ports.TurnRequest{
		Model:    "gpt-4.1",
		Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
	}, nil); !errors.Is(err, engine.ErrAuth) {
		t.Fatalf("missing key error = %v, want engine.ErrAuth", err)
	}
}
