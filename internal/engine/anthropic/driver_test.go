package anthropic_test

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
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/engine/anthropic"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "..", "fixtures", "data", "engines", "anthropic", name)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %s: %v", p, err)
	}
	return data
}

func writeSSEWithDelay(w http.ResponseWriter, r *http.Request, payload []byte, delay time.Duration) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	events := bytes.Split(payload, []byte("\n\n"))
	for i, ev := range events {
		if len(bytes.TrimSpace(ev)) == 0 {
			continue
		}
		if i > 0 && delay > 0 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(delay):
			}
		}
		_, _ = w.Write(ev)
		_, _ = w.Write([]byte("\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func newRecordedServer(t *testing.T, expectedKey string, chunkDelay time.Duration) *httptest.Server {
	t.Helper()
	textSSE := loadFixture(t, "text_turn.sse")
	toolSSE := loadFixture(t, "tool_call_turn.sse")
	modelsJSON := loadFixture(t, "models_list.json")
	err401 := loadFixture(t, "error_401.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gotKey := r.Header.Get("x-api-key"); gotKey != expectedKey {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write(err401)
			return
		}

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(modelsJSON)

		case r.Method == http.MethodPost && r.URL.Path == "/v1/messages":
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var decoded struct {
				Tools []json.RawMessage `json:"tools"`
			}
			_ = json.Unmarshal(body, &decoded)
			if len(decoded.Tools) > 0 {
				writeSSEWithDelay(w, r, toolSSE, chunkDelay)
				return
			}
			writeSSEWithDelay(w, r, textSSE, chunkDelay)

		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestAC1_RecordedExchangeConformanceAndUsage verifies AC-1: given the recorded
// Anthropic HTTP exchange, streaming a turn with one tool passes the full
// engine conformance suite and reports token usage.
func TestAC1_RecordedExchangeConformanceAndUsage(t *testing.T) {
	const testKey = "sk-ant-test-ac1-valid-key-12345678"
	fastSrv := newRecordedServer(t, testKey, 0)
	slowSrv := newRecordedServer(t, testKey, 25*time.Millisecond)

	secrets := corefakes.NewMemorySecrets(map[string]string{
		anthropic.DefaultSecretRef: testKey,
	})

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	drv, err := anthropic.New(anthropic.Config{
		Secrets:    secrets,
		BaseURL:    fastSrv.URL,
		HTTPClient: fastSrv.Client(),
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("anthropic.New: %v", err)
	}

	cancelDrv, err := anthropic.New(anthropic.Config{
		Secrets:    secrets,
		BaseURL:    slowSrv.URL,
		HTTPClient: slowSrv.Client(),
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("anthropic.New cancel driver: %v", err)
	}

	conformance.Run(t, conformance.Config{
		Driver:       drv,
		CancelDriver: cancelDrv,
	})

	// Explicit AC-1 assertion on one-tool-call recorded exchange, cache usage,
	// and structured eng.eng_anthropic logging.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out := make(chan ports.Delta, 32)
	var deltas []ports.Delta
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range out {
			deltas = append(deltas, d)
		}
	}()

	req := ports.TurnRequest{
		Model: "claude-sonnet-4-5-20250929",
		Messages: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")},
			},
		},
		Tools: []ports.ToolSpec{
			{
				Name:        "echo",
				Description: "Echoes back the provided text.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
			},
		},
		Metadata: map[string]string{
			"account_id": "acct_acme",
			"bot_id":     "bot_atlas",
			"run_id":     "run_01",
		},
	}

	msg, err := drv.Stream(ctx, req, out)
	if err != nil {
		t.Fatalf("Stream() tool turn failed: %v", err)
	}
	<-done

	if msg.StopReason != ports.StopReasonToolUse {
		t.Fatalf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ID != "toolu_01HugoEcho0001" || calls[0].Name != "echo" {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}
	if msg.Usage.InputTokens != 42 || msg.Usage.OutputTokens != 27 ||
		msg.Usage.CacheWriteTokens != 10 || msg.Usage.CacheReadTokens != 5 ||
		msg.Usage.TotalTokens != 84 {
		t.Fatalf("unexpected usage: %+v", msg.Usage)
	}

	var sawUsageDelta bool
	for _, d := range deltas {
		if d.Kind == ports.DeltaUsage && d.Usage != nil && d.Usage.TotalTokens == 84 {
			sawUsageDelta = true
		}
	}
	if !sawUsageDelta {
		t.Errorf("expected DeltaUsage with TotalTokens=84, got deltas=%+v", deltas)
	}

	logOutput := logBuf.String()
	if !strings.Contains(logOutput, `"msg":"eng.eng_anthropic"`) || !strings.Contains(logOutput, `"outcome":"ok"`) {
		t.Errorf("expected eng.eng_anthropic ok log line, got: %s", logOutput)
	}
	if strings.Contains(logOutput, testKey) {
		t.Errorf("API key leaked into success log output")
	}
}

// TestAC2_Auth401ReturnsErrAuthAndNeverLogsKey verifies AC-2: given a 401 from
// the provider, Stream returns engine.ErrAuth and the key value appears in no
// log line or error string.
func TestAC2_Auth401ReturnsErrAuthAndNeverLogsKey(t *testing.T) {
	const sentinelKey = "sk-ant-api03-SENTINEL-SECRET-DO-NOT-LOG-9876543210"
	err401 := loadFixture(t, "error_401.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write(err401)
	}))
	t.Cleanup(srv.Close)

	secrets := corefakes.NewMemorySecrets(map[string]string{
		anthropic.DefaultSecretRef: sentinelKey,
	})

	var logBuf bytes.Buffer
	logger := telemetry.NewLogger("hugod", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

	drv, err := anthropic.New(anthropic.Config{
		Secrets:    secrets,
		BaseURL:    srv.URL,
		HTTPClient: srv.Client(),
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("anthropic.New: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	out := make(chan ports.Delta, 8)
	msg, err := drv.Stream(ctx, ports.TurnRequest{
		Model: "claude-sonnet-4-5-20250929",
		Messages: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("hello")},
			},
		},
		Metadata: map[string]string{
			"account_id": "acct_acme",
			"bot_id":     "bot_atlas",
			"run_id":     "run_401",
		},
	}, out)

	if !errors.Is(err, engine.ErrAuth) {
		t.Fatalf("Stream() error = %v, want errors.Is(_, engine.ErrAuth)", err)
	}
	if msg != nil {
		t.Fatalf("Stream() returned non-nil message on 401: %+v", msg)
	}

	// Delta channel must be closed on error.
	select {
	case _, ok := <-out:
		if ok {
			t.Fatal("expected delta channel to be closed on 401 error")
		}
	default:
		t.Fatal("expected delta channel to be closed on 401 error, but it is still open")
	}

	if strings.Contains(err.Error(), sentinelKey) {
		t.Fatalf("API key leaked in error string: %q", err.Error())
	}
	logs := logBuf.String()
	if strings.Contains(logs, sentinelKey) {
		t.Fatalf("API key leaked in log output: %s", logs)
	}
	if !strings.Contains(logs, `"msg":"eng.eng_anthropic"`) || !strings.Contains(logs, `"outcome":"auth_error"`) {
		t.Errorf("expected eng.eng_anthropic auth_error log line, got: %s", logs)
	}

	// Models() must also map 401 to engine.ErrAuth without leaking the key.
	if _, err := drv.Models(ctx); !errors.Is(err, engine.ErrAuth) {
		t.Fatalf("Models() error = %v, want engine.ErrAuth", err)
	}
	if strings.Contains(logBuf.String(), sentinelKey) {
		t.Fatalf("API key leaked in log output after Models() 401")
	}
}

// TestAC3_RequestResponseMappingAndEdgeCases verifies AC-3: full request and
// response mapping (system prompts, RoleTool coalescing, vision images, MCP
// JSON Schema passthrough, effort, 0-arg tool synthetic args, 429 Retry-After,
// and strict ports.Secrets isolation from ambient ANTHROPIC_API_KEY).
func TestAC3_RequestResponseMappingAndEdgeCases(t *testing.T) {
	t.Run("WireRequestMappingVisionToolsEffortAndCoalescing", func(t *testing.T) {
		const testKey = "sk-ant-test-ac3-mapping-12345678"
		// Ensure ambient env vars cannot override ports.Secrets or BaseURL.
		t.Setenv("ANTHROPIC_API_KEY", "sk-ant-ambient-wrong-key-99999999")
		t.Setenv("ANTHROPIC_BASE_URL", "https://invalid.example.invalid")

		textSSE := loadFixture(t, "text_turn.sse")
		var capturedBody []byte
		var capturedKey string

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			capturedKey = r.Header.Get("x-api-key")
			capturedBody, _ = io.ReadAll(r.Body)
			writeSSEWithDelay(w, r, textSSE, 0)
		}))
		t.Cleanup(srv.Close)

		secrets := corefakes.NewMemorySecrets(map[string]string{
			anthropic.DefaultSecretRef: testKey,
		})
		drv, err := anthropic.New(anthropic.Config{
			Secrets:    secrets,
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("anthropic.New: %v", err)
		}

		imgBytes := []byte{0x89, 0x50, 0x4E, 0x47}
		req := ports.TurnRequest{
			Model:  "claude-sonnet-4-5-20250929",
			MaxOut: 1024,
			Effort: "high",
			System: []ports.ContentBlock{
				ports.TextBlock("You are Atlas."),
			},
			Messages: []ports.Message{
				{
					Role:   ports.RoleSystem,
					Blocks: []ports.ContentBlock{ports.TextBlock("Follow policy.")},
				},
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						ports.TextBlock("Inspect these images."),
						{Kind: ports.BlockKindImage, MediaType: "image/png", Data: imgBytes},
						{Kind: ports.BlockKindImage, URL: "https://example.test/chart.png"},
					},
				},
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{ID: "call_1", Name: "lookup", Arguments: json.RawMessage(`{"q":"a"}`)}),
						ports.ToolCallBlock(ports.ToolCall{ID: "call_2", Name: "lookup", Arguments: json.RawMessage(`{"q":"b"}`)}),
					},
				},
				{
					Role:   ports.RoleTool,
					Blocks: []ports.ContentBlock{ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "call_1", Content: "res1"})},
				},
				{
					Role:   ports.RoleTool,
					Blocks: []ports.ContentBlock{ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "call_2", Content: "err2", IsError: true})},
				},
			},
			Tools: []ports.ToolSpec{
				{
					Name:        "lookup",
					Description: "Look up an item.",
					InputSchema: json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"],"additionalProperties":false}`),
				},
			},
		}

		if _, err := drv.Stream(context.Background(), req, nil); err != nil {
			t.Fatalf("Stream() failed: %v", err)
		}
		if capturedKey != testKey {
			t.Fatalf("x-api-key = %q, want %q (ambient env leaked?)", capturedKey, testKey)
		}

		var wire map[string]any
		if err := json.Unmarshal(capturedBody, &wire); err != nil {
			t.Fatalf("unmarshal wire body: %v", err)
		}

		if wire["max_tokens"] != float64(1024) {
			t.Errorf("max_tokens = %v, want 1024", wire["max_tokens"])
		}
		outputCfg, _ := wire["output_config"].(map[string]any)
		if outputCfg["effort"] != "high" {
			t.Errorf("output_config.effort = %v, want high", outputCfg["effort"])
		}

		sysBlocks, _ := wire["system"].([]any)
		if len(sysBlocks) != 2 {
			t.Fatalf("expected 2 system blocks (TurnRequest.System + hoisted RoleSystem), got %d: %v", len(sysBlocks), sysBlocks)
		}

		// Two consecutive RoleTool messages must be coalesced into 1 user turn
		// with 2 tool_result blocks (total 3 messages: user, assistant, user).
		msgs, _ := wire["messages"].([]any)
		if len(msgs) != 3 {
			t.Fatalf("expected 3 wire messages after RoleTool coalescing, got %d: %s", len(msgs), string(capturedBody))
		}
		user0 := msgs[0].(map[string]any)["content"].([]any)
		if len(user0) != 3 {
			t.Fatalf("expected 3 blocks in first user message (text + base64 image + url image), got %d", len(user0))
		}
		base64Src := user0[1].(map[string]any)["source"].(map[string]any)
		if base64Src["data"] != base64.StdEncoding.EncodeToString(imgBytes) || base64Src["media_type"] != "image/png" {
			t.Errorf("unexpected base64 image source: %+v", base64Src)
		}
		urlSrc := user0[2].(map[string]any)["source"].(map[string]any)
		if urlSrc["url"] != "https://example.test/chart.png" {
			t.Errorf("unexpected url image source: %+v", urlSrc)
		}

		toolResultsTurn := msgs[2].(map[string]any)
		if toolResultsTurn["role"] != "user" {
			t.Errorf("coalesced tool result turn role = %v, want user", toolResultsTurn["role"])
		}
		trBlocks := toolResultsTurn["content"].([]any)
		if len(trBlocks) != 2 {
			t.Fatalf("expected 2 coalesced tool_result blocks, got %d", len(trBlocks))
		}

		// Verify MCP JSON Schema additionalProperties passthrough.
		tools := wire["tools"].([]any)
		schema := tools[0].(map[string]any)["input_schema"].(map[string]any)
		if schema["additionalProperties"] != false {
			t.Errorf("expected additionalProperties=false passthrough, got %+v", schema)
		}
	})

	t.Run("RateLimit429MapsToRateLimitErrorWithRetryAfter", func(t *testing.T) {
		err429 := loadFixture(t, "error_429.json")
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write(err429)
		}))
		t.Cleanup(srv.Close)

		secrets := corefakes.NewMemorySecrets(map[string]string{
			anthropic.DefaultSecretRef: "sk-ant-test-429-key-12345678",
		})
		drv, err := anthropic.New(anthropic.Config{
			Secrets:    secrets,
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("anthropic.New: %v", err)
		}

		_, err = drv.Stream(context.Background(), ports.TurnRequest{
			Model: "claude-sonnet-4-5-20250929",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hello")}},
			},
		}, nil)
		if !errors.Is(err, engine.ErrRateLimited) {
			t.Fatalf("Stream() error = %v, want engine.ErrRateLimited", err)
		}
		var rlErr *engine.RateLimitError
		if !errors.As(err, &rlErr) || rlErr.RetryAfter != 3*time.Second {
			t.Fatalf("RateLimitError = %+v, want RetryAfter=3s", rlErr)
		}
	})

	t.Run("ZeroArgToolCallEmitsSyntheticEmptyObjectDelta", func(t *testing.T) {
		zeroArgSSE := strings.Join([]string{
			`event: message_start`,
			`data: {"type":"message_start","message":{"id":"msg_zero","type":"message","role":"assistant","content":[],"model":"claude-sonnet-4-5-20250929","stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":10,"output_tokens":1}}}`,
			``,
			`event: content_block_start`,
			`data: {"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"toolu_zero","name":"ping","input":{}}}`,
			``,
			`event: content_block_stop`,
			`data: {"type":"content_block_stop","index":0}`,
			``,
			`event: message_delta`,
			`data: {"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"input_tokens":10,"output_tokens":5}}`,
			``,
			`event: message_stop`,
			`data: {"type":"message_stop"}`,
			``,
		}, "\n")

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeSSEWithDelay(w, r, []byte(zeroArgSSE), 0)
		}))
		t.Cleanup(srv.Close)

		secrets := corefakes.NewMemorySecrets(map[string]string{
			anthropic.DefaultSecretRef: "sk-ant-test-zero-arg-12345678",
		})
		drv, err := anthropic.New(anthropic.Config{
			Secrets:    secrets,
			BaseURL:    srv.URL,
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("anthropic.New: %v", err)
		}

		out := make(chan ports.Delta, 16)
		var deltas []ports.Delta
		done := make(chan struct{})
		go func() {
			defer close(done)
			for d := range out {
				deltas = append(deltas, d)
			}
		}()

		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "claude-sonnet-4-5-20250929",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("ping")}}},
			Tools:    []ports.ToolSpec{{Name: "ping", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		}, out)
		if err != nil {
			t.Fatalf("Stream() failed: %v", err)
		}
		<-done

		var sawArgs bool
		for _, d := range deltas {
			if d.Kind == ports.DeltaToolCallArgs && d.ToolCallID == "toolu_zero" && d.ArgumentsDelta == `{}` {
				sawArgs = true
			}
		}
		if !sawArgs {
			t.Fatalf("expected synthetic {} DeltaToolCallArgs for 0-arg tool, got deltas=%+v", deltas)
		}
		calls := msg.ToolCalls()
		if len(calls) != 1 || string(calls[0].Arguments) != `{}` {
			t.Fatalf("unexpected 0-arg tool calls: %+v", calls)
		}
	})

	t.Run("MissingSecretReturnsErrAuthAndStaticModelsFallback", func(t *testing.T) {
		secrets := corefakes.NewMemorySecrets()
		drv, err := anthropic.New(anthropic.Config{Secrets: secrets})
		if err != nil {
			t.Fatalf("anthropic.New: %v", err)
		}

		models, err := drv.Models(context.Background())
		if err != nil || len(models) == 0 {
			t.Fatalf("Models() without secret = (%v, %v), want static fallback catalog", models, err)
		}

		_, err = drv.Stream(context.Background(), ports.TurnRequest{
			Model:    models[0].ID,
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, nil)
		if !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("Stream() with missing secret error = %v, want engine.ErrAuth", err)
		}
	})
}
