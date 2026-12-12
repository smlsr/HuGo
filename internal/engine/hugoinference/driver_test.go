package hugoinference_test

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/engine/hugoinference"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	p := filepath.Join("..", "..", "..", "fixtures", "data", "engines", "hugoinference", name)
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %q: %v", p, err)
	}
	return data
}

func TestAC1_StreamToolCallConformanceAndUsage(t *testing.T) {
	const (
		wantToken = "hugo_dev_tok_ac1_secret_value"
		wantRunID = "run_01JAC1TEST0000000000000001"
	)

	modelsBody := loadFixture(t, "models.json")
	textSSE := loadFixture(t, "stream_text.sse")
	toolSSE := loadFixture(t, "stream_tool_call.sse")

	var (
		mu             sync.Mutex
		seenAuth       []string
		seenRunHeaders []string
	)

	serveRecorded := func(slow bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seenAuth = append(seenAuth, r.Header.Get("Authorization"))
			if rh := r.Header.Get(hugoinference.HeaderHugoRun); rh != "" {
				seenRunHeaders = append(seenRunHeaders, rh)
			}
			mu.Unlock()

			if r.Header.Get("Authorization") != "Bearer "+wantToken {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"code":"invalid_credentials","detail":"bad token"}`)
				return
			}

			switch r.URL.Path {
			case "/api/v1/inference/models":
				if r.Method != http.MethodGet {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(modelsBody)

			case "/api/v1/inference/chat/completions":
				if r.Method != http.MethodPost {
					w.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				body, _ := io.ReadAll(r.Body)
				var req struct {
					Tools []json.RawMessage `json:"tools"`
				}
				_ = json.Unmarshal(body, &req)

				sse := textSSE
				if len(req.Tools) > 0 {
					sse = toolSSE
				}

				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				flusher, canFlush := w.(http.Flusher)

				lines := strings.Split(string(sse), "\n")
				for _, line := range lines {
					if slow && strings.HasPrefix(line, "data:") {
						select {
						case <-r.Context().Done():
							return
						case <-time.After(10 * time.Millisecond):
						}
					}
					_, _ = io.WriteString(w, line+"\n")
					if canFlush {
						flusher.Flush()
					}
				}

			default:
				w.WriteHeader(http.StatusNotFound)
			}
		}))
	}

	srv := serveRecorded(false)
	defer srv.Close()

	slowSrv := serveRecorded(true)
	defer slowSrv.Close()

	drv, err := hugoinference.New(hugoinference.Config{
		BaseURL:    srv.URL,
		Token:      wantToken,
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatalf("hugoinference.New: %v", err)
	}

	slowDrv, err := hugoinference.New(hugoinference.Config{
		BaseURL:    slowSrv.URL,
		Token:      wantToken,
		HTTPClient: slowSrv.Client(),
	})
	if err != nil {
		t.Fatalf("hugoinference.New (slow): %v", err)
	}

	textReq := &ports.TurnRequest{
		Model: "hugo/fast",
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hello")}},
		},
		Metadata: map[string]string{"run_id": wantRunID},
	}
	toolReq := &ports.TurnRequest{
		Model: "hugo/fast",
		Messages: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")}},
		},
		Tools: []ports.ToolSpec{
			{
				Name:        "echo",
				Description: "Echoes back the provided text.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
			},
		},
		Metadata: map[string]string{"run_id": wantRunID},
	}

	conformance.Run(t, conformance.Config{
		Driver:          drv,
		Model:           "hugo/fast",
		TextRequest:     textReq,
		ToolCallRequest: toolReq,
		CancelRequest:   textReq,
		CancelDriver:    slowDrv,
	})

	// Explicitly verify the recorded one-tool-call exchange usage and tool output shape.
	out := make(chan ports.Delta, 32)
	var deltas []ports.Delta
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range out {
			deltas = append(deltas, d)
		}
	}()

	msg, err := drv.Stream(context.Background(), *toolReq, out)
	if err != nil {
		t.Fatalf("Stream(toolReq) failed: %v", err)
	}
	<-done

	if msg.StopReason != ports.StopReasonToolUse {
		t.Errorf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
	}
	if msg.Usage.InputTokens != 24 || msg.Usage.OutputTokens != 15 || msg.Usage.TotalTokens != 39 {
		t.Errorf("Usage = %+v, want 24/15/39", msg.Usage)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 || calls[0].ID != "call_hugo_1" || calls[0].Name != "echo" {
		t.Fatalf("ToolCalls = %+v, want single echo call_hugo_1", calls)
	}

	var sawUsageDelta bool
	for _, d := range deltas {
		if d.Kind == ports.DeltaUsage && d.Usage != nil && d.Usage.TotalTokens == 39 {
			sawUsageDelta = true
		}
	}
	if !sawUsageDelta {
		t.Error("expected DeltaUsage with TotalTokens=39")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seenAuth) == 0 {
		t.Fatal("expected recorded server to receive requests")
	}
	for _, a := range seenAuth {
		if a != "Bearer "+wantToken {
			t.Errorf("Authorization header = %q, want Bearer token", a)
		}
	}
	if len(seenRunHeaders) == 0 {
		t.Fatal("expected X-Hugo-Run header on chat requests")
	}
	for _, rh := range seenRunHeaders {
		if rh != wantRunID {
			t.Errorf("X-Hugo-Run = %q, want %q", rh, wantRunID)
		}
	}
}

func TestAC2_InsufficientCreditReturnsErrNoCreditWithoutRetry(t *testing.T) {
	err402Body := loadFixture(t, "error_402_insufficient_credit.json")

	cases := []struct {
		name        string
		contentType string
		body        []byte
	}{
		{
			name:        "RFC9457ProblemJSON",
			contentType: "application/problem+json",
			body:        err402Body,
		},
		{
			name:        "OpenAIErrorEnvelope",
			contentType: "application/json",
			body:        []byte(`{"error":{"code":"insufficient_credit","type":"billing_error","message":"account balance depleted"}}`),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(http.StatusPaymentRequired)
				_, _ = w.Write(tc.body)
			}))
			defer srv.Close()

			var logBuf bytes.Buffer
			logger := telemetry.NewLogger("hugod-test", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

			drv, err := hugoinference.New(hugoinference.Config{
				BaseURL:    srv.URL,
				Token:      "hugo_dev_tok_ac2",
				HTTPClient: srv.Client(),
				Logger:     logger,
			})
			if err != nil {
				t.Fatalf("hugoinference.New: %v", err)
			}

			out := make(chan ports.Delta, 4)
			msg, err := drv.Stream(context.Background(), ports.TurnRequest{
				Model: "hugo/fast",
				Messages: []ports.Message{
					{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}},
				},
				Metadata: map[string]string{
					"account_id": "acc_acme",
					"bot_id":     "bot_atlas",
					"run_id":     "run_ac2",
				},
			}, out)

			if !errors.Is(err, engine.ErrNoCredit) {
				t.Fatalf("Stream() error = %v, want errors.Is(_, engine.ErrNoCredit)", err)
			}
			if msg != nil {
				t.Errorf("Stream() message = %+v, want nil", msg)
			}
			if got := attempts.Load(); got != 1 {
				t.Errorf("HTTP attempts = %d, want strictly 1 (no retry on 402)", got)
			}

			// Verify out channel is closed.
			select {
			case _, ok := <-out:
				if ok {
					t.Error("expected out channel to be closed without emitting deltas")
				}
			default:
				t.Error("expected out channel to be closed before Stream returned")
			}

			if !strings.Contains(logBuf.String(), `"outcome":"insufficient_credit"`) {
				t.Errorf("expected structured log outcome=insufficient_credit, got: %s", logBuf.String())
			}
		})
	}
}

func TestAC3_MappingErrorsAndSecretRedaction(t *testing.T) {
	t.Run("RequestMappingSystemImagesToolsAndToolResults", func(t *testing.T) {
		var captured map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/v1/inference/chat/completions" {
				t.Errorf("unexpected path %q", r.URL.Path)
			}
			raw, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(raw, &captured); err != nil {
				t.Errorf("unmarshal request: %v", err)
			}
			// Return non-SSE JSON response to also verify JSON fallback.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{
				"id":"chatcmpl-json-1",
				"object":"chat.completion",
				"model":"hugo/smart",
				"choices":[{
					"index":0,
					"message":{"role":"assistant","content":"Done analyzing image.","reasoning_content":"Checked pixels."},
					"finish_reason":"stop"
				}],
				"usage":{"prompt_tokens":30,"completion_tokens":10,"total_tokens":40,"prompt_tokens_details":{"cached_tokens":8}}
			}`)
		}))
		defer srv.Close()

		drv, err := hugoinference.New(hugoinference.Config{
			BaseURL:    srv.URL + "/api/v1/inference",
			HTTPClient: srv.Client(),
			TokenProvider: func(ctx context.Context) (string, error) {
				return "hugo_dynamic_tok_12345", nil
			},
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		pngBytes := []byte{0x89, 0x50, 0x4E, 0x47}
		req := ports.TurnRequest{
			Model:  "hugo/smart",
			System: []ports.ContentBlock{ports.TextBlock("You are Atlas.")},
			Messages: []ports.Message{
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						ports.TextBlock("Inspect these:"),
						{Kind: ports.BlockKindImage, MediaType: "image/png", Data: pngBytes},
						{Kind: ports.BlockKindImage, URL: "https://hugo.localtest.me/blobs/abc"},
					},
				},
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "call_img_1",
							Name:      "read_file",
							Arguments: json.RawMessage(`{"path":"notes.txt"}`),
						}),
					},
				},
				{
					Role: ports.RoleTool,
					Blocks: []ports.ContentBlock{
						ports.ToolOutputBlock(ports.ToolOutput{
							ToolCallID: "call_img_1",
							ToolName:   "read_file",
							Content:    "file contents",
						}),
					},
				},
			},
			Tools: []ports.ToolSpec{
				{
					Name:        "read_file",
					Description: "Reads a file.",
					InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
				},
			},
			MaxOut: 1024,
			Effort: "high",
		}

		out := make(chan ports.Delta, 16)
		msg, err := drv.Stream(context.Background(), req, out)
		if err != nil {
			t.Fatalf("Stream failed: %v", err)
		}
		if msg.Text() != "Done analyzing image." {
			t.Errorf("msg.Text() = %q, want %q", msg.Text(), "Done analyzing image.")
		}
		if msg.Usage.CacheReadTokens != 8 || msg.Usage.TotalTokens != 40 {
			t.Errorf("Usage = %+v, want CacheReadTokens=8 TotalTokens=40", msg.Usage)
		}

		if captured["stream"] != true {
			t.Errorf("stream = %v, want true", captured["stream"])
		}
		if captured["reasoning_effort"] != "high" {
			t.Errorf("reasoning_effort = %v, want high", captured["reasoning_effort"])
		}
		if captured["max_tokens"] != float64(1024) {
			t.Errorf("max_tokens = %v, want 1024", captured["max_tokens"])
		}
		msgs, ok := captured["messages"].([]any)
		if !ok || len(msgs) != 4 {
			t.Fatalf("messages count = %d, want 4 (system, user, assistant, tool)", len(msgs))
		}
		userMsg := msgs[1].(map[string]any)
		parts := userMsg["content"].([]any)
		if len(parts) != 3 {
			t.Fatalf("user multipart count = %d, want 3", len(parts))
		}
		imgPart := parts[1].(map[string]any)["image_url"].(map[string]any)
		wantDataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
		if imgPart["url"] != wantDataURL {
			t.Errorf("inline image url = %v, want %q", imgPart["url"], wantDataURL)
		}
		urlPart := parts[2].(map[string]any)["image_url"].(map[string]any)
		if urlPart["url"] != "https://hugo.localtest.me/blobs/abc" {
			t.Errorf("external image url = %v", urlPart["url"])
		}
		toolMsg := msgs[3].(map[string]any)
		if toolMsg["role"] != "tool" || toolMsg["tool_call_id"] != "call_img_1" {
			t.Errorf("tool message = %+v", toolMsg)
		}
	})

	t.Run("ErrorMappingAndSecretRedaction", func(t *testing.T) {
		const secretToken = "hugo_super_secret_device_token_99999"

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod-test", telemetry.WithLogOutput(&logBuf), telemetry.WithDisableOTelLogBridge())

		var statusToReturn atomic.Int32
		var bodyToReturn atomic.Value
		var retryAfterHeader atomic.Value

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if ra, ok := retryAfterHeader.Load().(string); ok && ra != "" {
				w.Header().Set("Retry-After", ra)
			}
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(int(statusToReturn.Load()))
			if b, ok := bodyToReturn.Load().(string); ok {
				_, _ = io.WriteString(w, b)
			}
		}))
		defer srv.Close()

		fixedNow := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
		drv, err := hugoinference.New(hugoinference.Config{
			BaseURL:    srv.URL,
			Token:      secretToken,
			HTTPClient: srv.Client(),
			Logger:     logger,
			Now:        func() time.Time { return fixedNow },
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}

		req := ports.TurnRequest{
			Model: "hugo/fast",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("secret prompt should not be logged")}},
			},
			Metadata: map[string]string{"account_id": "acc_acme", "bot_id": "bot_atlas", "run_id": "run_err"},
		}

		// 401 -> ErrAuth without leaking token.
		statusToReturn.Store(http.StatusUnauthorized)
		bodyToReturn.Store(`{"code":"invalid_credentials","detail":"rejected Bearer ` + secretToken + ` for owner@acme.test"}`)
		retryAfterHeader.Store("")
		_, err = drv.Stream(context.Background(), req, nil)
		if !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("401 error = %v, want engine.ErrAuth", err)
		}
		if strings.Contains(err.Error(), secretToken) || strings.Contains(logBuf.String(), secretToken) {
			t.Fatalf("secret token leaked in error or logs")
		}
		if strings.Contains(logBuf.String(), "secret prompt should not be logged") {
			t.Fatalf("message content leaked in logs")
		}

		// 429 with integer Retry-After -> RateLimitError.
		statusToReturn.Store(http.StatusTooManyRequests)
		bodyToReturn.Store(`{"code":"RATE_LIMITED","detail":"slow down"}`)
		retryAfterHeader.Store("3")
		_, err = drv.Stream(context.Background(), req, nil)
		var rle *engine.RateLimitError
		if !errors.Is(err, engine.ErrRateLimited) || !errors.As(err, &rle) {
			t.Fatalf("429 error = %v, want *engine.RateLimitError", err)
		}
		if rle.RetryAfter != 3*time.Second {
			t.Errorf("RetryAfter = %v, want 3s", rle.RetryAfter)
		}

		// 429 with HTTP-date Retry-After -> RateLimitError.
		retryAfterHeader.Store(fixedNow.Add(5 * time.Second).Format(http.TimeFormat))
		_, err = drv.Stream(context.Background(), req, nil)
		if !errors.As(err, &rle) || rle.RetryAfter != 5*time.Second {
			t.Errorf("HTTP-date RetryAfter = %v (err=%v), want 5s", rle.RetryAfter, err)
		}

		// 422 no_tool_support -> ErrNoToolSupport.
		statusToReturn.Store(http.StatusUnprocessableEntity)
		bodyToReturn.Store(`{"code":"no_tool_support","detail":"model does not support tools"}`)
		retryAfterHeader.Store("")
		_, err = drv.Stream(context.Background(), req, nil)
		if !errors.Is(err, engine.ErrNoToolSupport) {
			t.Fatalf("422 error = %v, want engine.ErrNoToolSupport", err)
		}
	})

	t.Run("ModelsPaginationAndOpenAIFallback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Query().Get("cursor") {
			case "":
				_, _ = io.WriteString(w, `{"items":[{"id":"hugo/fast","context_window":128000}],"next_cursor":"page2"}`)
			case "page2":
				_, _ = io.WriteString(w, `{"items":[{"id":"hugo/smart","context_window":200000}]}`)
			default:
				w.WriteHeader(http.StatusBadRequest)
			}
		}))
		defer srv.Close()

		drv, err := hugoinference.New(hugoinference.Config{
			BaseURL:    srv.URL,
			Token:      "hugo_tok_models",
			HTTPClient: srv.Client(),
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		models, err := drv.Models(context.Background())
		if err != nil {
			t.Fatalf("Models: %v", err)
		}
		if len(models) != 2 || models[0].ID != "hugo/fast" || models[1].ID != "hugo/smart" {
			t.Errorf("Models = %+v, want [hugo/fast, hugo/smart]", models)
		}

		// OpenAI {object:"list", data:[...]} fallback.
		oaiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"object":"list","data":[{"id":"fake-fast","object":"model"}]}`)
		}))
		defer oaiSrv.Close()

		oaiDrv, err := hugoinference.New(hugoinference.Config{
			BaseURL:    oaiSrv.URL,
			Token:      "hugo_tok_oai",
			HTTPClient: oaiSrv.Client(),
		})
		if err != nil {
			t.Fatalf("New (oai): %v", err)
		}
		oaiModels, err := oaiDrv.Models(context.Background())
		if err != nil {
			t.Fatalf("Models (oai): %v", err)
		}
		if len(oaiModels) != 1 || oaiModels[0].ID != "fake-fast" || oaiModels[0].ContextWindow != hugoinference.DefaultContextWindow {
			t.Errorf("oaiModels = %+v, want fake-fast with default context window", oaiModels)
		}
	})

	t.Run("ConfigValidation", func(t *testing.T) {
		if _, err := hugoinference.New(hugoinference.Config{BaseURL: "ftp://example.com"}); err == nil {
			t.Error("expected error for non-http scheme")
		}
		if _, err := hugoinference.New(hugoinference.Config{BaseURL: "https://user:pass@example.com"}); err == nil {
			t.Error("expected error for embedded URL credentials")
		}
	})
}
