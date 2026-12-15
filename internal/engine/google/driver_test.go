package google

import (
	"bytes"
	"context"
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

	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
	"google.golang.org/genai"
)

func fixtureDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "fixtures", "data", "engines", "google")
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir(t), name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func newRecordedGeminiServer(t *testing.T, streamDelay time.Duration) *httptest.Server {
	t.Helper()
	modelsPayload := readFixture(t, "models.json")
	textSSE := readFixture(t, "text_stream.sse")
	toolSSE := readFixture(t, "tool_call_stream.sse")

	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-goog-api-key") == "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"missing api key","status":"UNAUTHENTICATED"}}`))
			return
		}

		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(modelsPayload)
			return
		}

		if r.Method == http.MethodPost && strings.Contains(r.URL.Path, ":streamGenerateContent") {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			var payload map[string]any
			_ = json.Unmarshal(body, &payload)

			sse := textSSE
			if tools, ok := payload["tools"].([]any); ok && len(tools) > 0 {
				sse = toolSSE
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			events := strings.Split(string(sse), "\n\n")
			for _, ev := range events {
				trimmed := strings.TrimSpace(ev)
				if trimmed == "" {
					continue
				}
				if _, err := w.Write([]byte(trimmed + "\n\n")); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
				if streamDelay > 0 {
					select {
					case <-r.Context().Done():
						return
					case <-time.After(streamDelay):
					}
				}
			}
			return
		}

		http.NotFound(w, r)
	}))
}

func TestAC1_GoogleDriverConformanceAndToolUsage(t *testing.T) {
	srv := newRecordedGeminiServer(t, 0)
	defer srv.Close()

	slowSrv := newRecordedGeminiServer(t, 250*time.Millisecond)
	defer slowSrv.Close()

	ctx := context.Background()
	drv, err := New(ctx, Config{
		APIKey:  "test-gemini-key",
		BaseURL: srv.URL + "/",
	})
	if err != nil {
		t.Fatalf("New(drv) failed: %v", err)
	}

	cancelDrv, err := New(ctx, Config{
		APIKey:  "test-gemini-key",
		BaseURL: slowSrv.URL + "/",
	})
	if err != nil {
		t.Fatalf("New(cancelDrv) failed: %v", err)
	}

	conformance.Run(t, conformance.Config{
		Driver:       drv,
		CancelDriver: cancelDrv,
		Model:        "gemini-2.5-flash",
	})

	models, err := drv.Models(ctx)
	if err != nil {
		t.Fatalf("Models() failed: %v", err)
	}
	if len(models) != 2 || models[0].ID != "gemini-2.5-flash" || models[1].ID != "gemini-2.5-pro" {
		t.Errorf("Models() = %+v, want [gemini-2.5-flash, gemini-2.5-pro] (filtering out embed-only model)", models)
	}

	// Explicitly verify recorded single-tool turn and token usage accounting.
	out := make(chan ports.Delta, 32)
	var deltas []ports.Delta
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range out {
			deltas = append(deltas, d)
		}
	}()

	msg, err := drv.Stream(ctx, ports.TurnRequest{
		Model: "gemini-2.5-flash",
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
	}, out)
	if err != nil {
		t.Fatalf("Stream(tool) failed: %v", err)
	}
	<-done

	if msg.StopReason != ports.StopReasonToolUse {
		t.Fatalf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
	}
	calls := msg.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("len(ToolCalls) = %d, want 1", len(calls))
	}
	if calls[0].ID != "call_gemini_1" || calls[0].Name != "echo" {
		t.Errorf("ToolCalls[0] = %+v, want id=call_gemini_1 name=echo", calls[0])
	}
	if msg.Usage.InputTokens != 24 || msg.Usage.OutputTokens != 11 || msg.Usage.TotalTokens != 35 {
		t.Errorf("Usage = %+v, want Input=24 Output=11 Total=35", msg.Usage)
	}
	if len(deltas) == 0 {
		t.Error("expected streamed deltas for recorded tool turn")
	}
}

func TestAC2_GoogleDriverSafetyBlockStopsBlockedWithoutPartialToolCall(t *testing.T) {
	cases := []struct {
		name    string
		fixture string
	}{
		{name: "PromptFeedbackSafety", fixture: "safety_block_prompt.sse"},
		{name: "CandidateFinishReasonSafetyNoPartialToolCall", fixture: "safety_block_candidate.sse"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sse := readFixture(t, tc.fixture)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(sse)
			}))
			defer srv.Close()

			ctx := context.Background()
			drv, err := New(ctx, Config{
				APIKey:  "test-gemini-key",
				BaseURL: srv.URL + "/",
			})
			if err != nil {
				t.Fatalf("New() failed: %v", err)
			}

			out := make(chan ports.Delta, 32)
			var received []ports.Delta
			done := make(chan struct{})
			go func() {
				defer close(done)
				for d := range out {
					received = append(received, d)
				}
			}()

			msg, err := drv.Stream(ctx, ports.TurnRequest{
				Model: "gemini-2.5-flash",
				Messages: []ports.Message{
					{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("trigger safety filter")}},
				},
				Tools: []ports.ToolSpec{
					{
						Name:        "send_note",
						Description: "Sends a note.",
						InputSchema: json.RawMessage(`{"type":"object","properties":{"to":{"type":"string"}}}`),
					},
				},
			}, out)
			if err != nil {
				t.Fatalf("Stream() returned unexpected error on safety block: %v", err)
			}
			<-done

			if msg == nil {
				t.Fatal("Stream() returned nil message on safety block")
			}
			if msg.StopReason != ports.StopReasonBlocked {
				t.Errorf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonBlocked)
			}
			if calls := msg.ToolCalls(); len(calls) != 0 {
				t.Errorf("expected no partial tool calls on safety block, got %+v", calls)
			}
			for _, d := range received {
				if d.Kind == ports.DeltaToolCallStart || d.Kind == ports.DeltaToolCallArgs || d.Kind == ports.DeltaToolCallEnd {
					t.Errorf("unexpected tool call delta emitted on safety block: %+v", d)
				}
			}
		})
	}
}

func TestAC3_GoogleDriverRequestMappingErrorsAndTelemetry(t *testing.T) {
	t.Run("RequestMapping", func(t *testing.T) {
		req := ports.TurnRequest{
			Model: "models/gemini-2.5-pro",
			System: []ports.ContentBlock{
				ports.TextBlock("You are Atlas."),
			},
			Messages: []ports.Message{
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						ports.TextBlock("Inspect this screenshot."),
						{Kind: ports.BlockKindImage, MediaType: "image/png", Data: []byte{0x89, 0x50, 0x4e, 0x47}},
						{Kind: ports.BlockKindImage, MediaType: "image/jpeg", URL: "https://example.test/img.jpg"},
					},
				},
				{
					Role: ports.RoleAssistant,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindThinking, Text: "Checking tool."},
						ports.ToolCallBlock(ports.ToolCall{
							ID:        "call_1",
							Name:      "echo",
							Arguments: json.RawMessage(`{"text":"hi"}`),
						}),
					},
				},
				{
					Role: ports.RoleTool,
					Blocks: []ports.ContentBlock{
						ports.ToolOutputBlock(ports.ToolOutput{
							ToolCallID: "call_1",
							Content:    "hi",
						}),
					},
				},
				{
					Role: ports.RoleTool,
					Blocks: []ports.ContentBlock{
						ports.ToolOutputBlock(ports.ToolOutput{
							ToolCallID: "call_2",
							ToolName:   "send_note",
							Content:    "denied by policy",
							IsError:    true,
						}),
					},
				},
			},
			Tools: []ports.ToolSpec{
				{
					Name:        "echo",
					Description: "Echoes text.",
					InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
				},
			},
			Effort: "high",
			MaxOut: 2048,
		}

		modelID, contents, cfg, err := mapTurnRequest(req)
		if err != nil {
			t.Fatalf("mapTurnRequest failed: %v", err)
		}
		if modelID != "gemini-2.5-pro" {
			t.Errorf("modelID = %q, want gemini-2.5-pro", modelID)
		}
		if cfg.SystemInstruction == nil || len(cfg.SystemInstruction.Parts) != 1 || cfg.SystemInstruction.Parts[0].Text != "You are Atlas." {
			t.Errorf("unexpected SystemInstruction: %+v", cfg.SystemInstruction)
		}
		if cfg.MaxOutputTokens != 2048 {
			t.Errorf("MaxOutputTokens = %d, want 2048", cfg.MaxOutputTokens)
		}
		if cfg.ThinkingConfig == nil || !cfg.ThinkingConfig.IncludeThoughts || cfg.ThinkingConfig.ThinkingBudget == nil || *cfg.ThinkingConfig.ThinkingBudget <= 0 {
			t.Errorf("unexpected ThinkingConfig for gemini-2.5-pro: %+v", cfg.ThinkingConfig)
		}
		g3Req := req
		g3Req.Model = "gemini-3-flash-preview"
		_, _, g3Cfg, err := mapTurnRequest(g3Req)
		if err != nil {
			t.Fatalf("mapTurnRequest(gemini-3-flash-preview) failed: %v", err)
		}
		if g3Cfg.ThinkingConfig == nil || !g3Cfg.ThinkingConfig.IncludeThoughts || g3Cfg.ThinkingConfig.ThinkingLevel != genai.ThinkingLevelHigh {
			t.Errorf("unexpected ThinkingConfig for gemini-3-flash-preview: %+v", g3Cfg.ThinkingConfig)
		}
		if len(cfg.Tools) != 1 || len(cfg.Tools[0].FunctionDeclarations) != 1 {
			t.Fatalf("unexpected Tools: %+v", cfg.Tools)
		}
		if cfg.Tools[0].FunctionDeclarations[0].ParametersJsonSchema == nil {
			t.Error("expected ParametersJsonSchema to be populated")
		}
		// User, Model, Coalesced User (2 tool results) => 3 turns.
		if len(contents) != 3 {
			t.Fatalf("len(contents) = %d, want 3", len(contents))
		}
		if len(contents[0].Parts) != 3 {
			t.Errorf("user turn parts = %d, want 3 (text + inline image + uri image)", len(contents[0].Parts))
		}
		if contents[1].Role != genai.RoleModel || len(contents[1].Parts) != 2 {
			t.Errorf("model turn = role:%q parts:%d, want model/2", contents[1].Role, len(contents[1].Parts))
		}
		if contents[2].Role != genai.RoleUser || len(contents[2].Parts) != 2 {
			t.Fatalf("coalesced tool turn = role:%q parts:%d, want user/2", contents[2].Role, len(contents[2].Parts))
		}
		if fr := contents[2].Parts[0].FunctionResponse; fr == nil || fr.Name != "echo" || fr.Response["output"] != "hi" {
			t.Errorf("first FunctionResponse = %+v, want resolved name=echo output=hi", fr)
		}
		if fr := contents[2].Parts[1].FunctionResponse; fr == nil || fr.Name != "send_note" || fr.Response["error"] != "denied by policy" {
			t.Errorf("second FunctionResponse = %+v, want name=send_note error='denied by policy'", fr)
		}
	})

	t.Run("AuthAndRateLimitErrorsNeverLeakKey", func(t *testing.T) {
		secretKey := "AIzaSySecretKeyValue1234567890abcdef"
		if _, err := New(context.Background(), Config{APIKey: ""}); !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("New(empty key) err = %v, want engine.ErrAuth", err)
		}

		srv401 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"code":401,"message":"API key not valid: ` + secretKey + `","status":"UNAUTHENTICATED"}}`))
		}))
		defer srv401.Close()

		drv401, err := New(context.Background(), Config{APIKey: secretKey, BaseURL: srv401.URL + "/"})
		if err != nil {
			t.Fatalf("New(401) failed: %v", err)
		}
		_, err = drv401.Stream(context.Background(), ports.TurnRequest{
			Model:    "gemini-2.5-flash",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, nil)
		if !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("401 err = %v, want engine.ErrAuth", err)
		}
		if strings.Contains(err.Error(), secretKey) {
			t.Errorf("401 error leaked API key: %v", err)
		}

		srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Retry-After", "3")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"code":429,"message":"quota exceeded for ` + secretKey + `","status":"RESOURCE_EXHAUSTED"}}`))
		}))
		defer srv429.Close()

		drv429, err := New(context.Background(), Config{APIKey: secretKey, BaseURL: srv429.URL + "/"})
		if err != nil {
			t.Fatalf("New(429) failed: %v", err)
		}
		_, err = drv429.Stream(context.Background(), ports.TurnRequest{
			Model:    "gemini-2.5-flash",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, nil)
		if !errors.Is(err, engine.ErrRateLimited) {
			t.Fatalf("429 err = %v, want engine.ErrRateLimited", err)
		}
		var rlErr *engine.RateLimitError
		if !errors.As(err, &rlErr) || rlErr.RetryAfter != 3*time.Second {
			t.Fatalf("429 RateLimitError = %+v, want RetryAfter=3s", rlErr)
		}
		if strings.Contains(err.Error(), secretKey) {
			t.Errorf("429 error leaked API key: %v", err)
		}
	})

	t.Run("StructuredLogScrubbing", func(t *testing.T) {
		srv := newRecordedGeminiServer(t, 0)
		defer srv.Close()

		var logBuf bytes.Buffer
		logger := telemetry.NewLogger("hugod",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)
		secretKey := "AIzaSyLogScrubCheck1234567890abcdef"
		secretPrompt := "top-secret-user-prompt-never-log"

		drv, err := New(context.Background(), Config{
			APIKey:  secretKey,
			BaseURL: srv.URL + "/",
			Logger:  logger,
		})
		if err != nil {
			t.Fatalf("New() failed: %v", err)
		}
		_, err = drv.Stream(context.Background(), ports.TurnRequest{
			Model: "gemini-2.5-flash",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock(secretPrompt)}},
			},
			Metadata: map[string]string{
				"account_id": "acct_acme",
				"bot_id":     "bot_atlas",
				"run_id":     "run_123",
			},
		}, nil)
		if err != nil {
			t.Fatalf("Stream() failed: %v", err)
		}

		logged := logBuf.String()
		if !strings.Contains(logged, `"msg":"eng.eng_google"`) {
			t.Errorf("expected eng.eng_google log line, got: %s", logged)
		}
		if !strings.Contains(logged, `"account_id":"acct_acme"`) || !strings.Contains(logged, `"bot_id":"bot_atlas"`) || !strings.Contains(logged, `"run_id":"run_123"`) {
			t.Errorf("expected correlation IDs in log line, got: %s", logged)
		}
		if strings.Contains(logged, secretKey) || strings.Contains(logged, secretPrompt) {
			t.Errorf("log line leaked secret key or prompt content: %s", logged)
		}
	})
}
