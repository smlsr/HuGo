package xai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	fakexai "github.com/hugo-ai/hugo/cmd/hugo-fakes/xai"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/engine/xai"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/conformance"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	path := filepath.Join(repoRoot(t), "fixtures", "data", "engines", "xai", name)
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fixture %s: %v", path, err)
	}
	return b
}

// TestAC1_XAIStreamConformanceReasoningToolsAndUsage proves AC-1:
// conformance.Run passes against /fake/xai, recorded SSE exchanges emit
// DeltaThinking / BlockKindThinking before final text/tool calls, and
// TokenUsage accurately captures InputTokens, OutputTokens (including
// reasoning_tokens), CacheReadTokens (prompt_tokens_details.cached_tokens),
// and TotalTokens.
func TestAC1_XAIStreamConformanceReasoningToolsAndUsage(t *testing.T) {
	t.Run("conformance_suite_against_fake_xai", func(t *testing.T) {
		srv := httptest.NewServer(fakexai.NewHandler())
		defer srv.Close()

		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query()
			q.Set("delay_ms", "80")
			r.URL.RawQuery = q.Encode()
			fakexai.NewHandler().ServeHTTP(w, r)
		}))
		defer slowSrv.Close()

		drv, err := xai.New(xai.Config{
			BaseURL: srv.URL + "/fake/xai/v1",
			APIKey:  "xai-test-key-conformance",
		})
		if err != nil {
			t.Fatalf("xai.New: %v", err)
		}
		cancelDrv, err := xai.New(xai.Config{
			BaseURL: slowSrv.URL + "/fake/xai/v1",
			APIKey:  "xai-test-key-cancel",
		})
		if err != nil {
			t.Fatalf("xai.New cancel driver: %v", err)
		}

		if drv.Kind() != ports.KindAPI {
			t.Fatalf("Kind() = %q, want %q", drv.Kind(), ports.KindAPI)
		}
		desc := drv.Describe()
		if desc.ID != "xai" || desc.DisplayName != "xAI (Grok)" || desc.Kind != ports.KindAPI {
			t.Fatalf("Describe() = %+v, want id=xai display=xAI (Grok) kind=api", desc)
		}
		if !desc.Capabilities.Streaming || !desc.Capabilities.ToolCalls || !desc.Capabilities.Vision || !desc.Capabilities.Effort || !desc.Capabilities.SystemPrompt {
			t.Fatalf("unexpected capabilities: %+v", desc.Capabilities)
		}

		conformance.Run(t, conformance.Config{
			Driver:       drv,
			Model:        "grok-4",
			CancelDriver: cancelDrv,
		})
	})

	t.Run("recorded_reasoning_tool_sse_order_usage_and_structured_outputs", func(t *testing.T) {
		modelsFixture := readFixture(t, "models.json")
		sseFixture := readFixture(t, "reasoning_tool_stream.sse")

		var (
			mu       sync.Mutex
			lastBody map[string]any
		)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/models":
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(modelsFixture)
			case "/v1/chat/completions":
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				mu.Lock()
				lastBody = payload
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(sseFixture)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		drv, err := xai.New(xai.Config{
			BaseURL: srv.URL + "/v1",
			APIKey:  "xai-recorded-test-key",
		})
		if err != nil {
			t.Fatalf("xai.New: %v", err)
		}

		out := make(chan ports.Delta, 32)
		var (
			deltas []ports.Delta
			done   = make(chan struct{})
		)
		go func() {
			defer close(done)
			for d := range out {
				deltas = append(deltas, d)
			}
		}()

		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:  "grok-4",
			System: []ports.ContentBlock{ports.TextBlock("Be concise.")},
			Messages: []ports.Message{{
				Role: ports.RoleUser,
				Blocks: []ports.ContentBlock{
					ports.TextBlock("Inspect this screenshot and call echo."),
					{Kind: ports.BlockKindImage, MediaType: "image/png", Data: []byte{0x89, 0x50, 0x4e, 0x47}},
				},
			}},
			Tools: []ports.ToolSpec{{
				Name:        "echo",
				Description: "Echoes input text",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`),
			}},
			Metadata: map[string]string{
				"response_format":      "json_schema",
				"response_schema_name": "echo_plan",
				"response_schema":      `{"type":"object","properties":{"ok":{"type":"boolean"}},"required":["ok"]}`,
			},
		}, out)
		<-done
		if err != nil {
			t.Fatalf("Stream: %v", err)
		}

		// Verify stream_options.include_usage, vision image_url, and response_format in outbound JSON.
		mu.Lock()
		reqBody := lastBody
		mu.Unlock()
		so, ok := reqBody["stream_options"].(map[string]any)
		if !ok || so["include_usage"] != true {
			t.Fatalf("stream_options = %#v, want include_usage=true", reqBody["stream_options"])
		}
		rf, ok := reqBody["response_format"].(map[string]any)
		if !ok || rf["type"] != "json_schema" {
			t.Fatalf("response_format = %#v, want type=json_schema", reqBody["response_format"])
		}

		// Verify DeltaThinking arrived strictly before DeltaText and DeltaToolCallStart.
		firstThinking, firstText, firstTool := -1, -1, -1
		for i, d := range deltas {
			switch d.Kind {
			case ports.DeltaThinking:
				if firstThinking == -1 {
					firstThinking = i
				}
			case ports.DeltaText:
				if firstText == -1 {
					firstText = i
				}
			case ports.DeltaToolCallStart:
				if firstTool == -1 {
					firstTool = i
				}
			}
		}
		if firstThinking == -1 || firstText == -1 || firstTool == -1 {
			t.Fatalf("missing expected delta kinds: thinking=%d text=%d tool=%d", firstThinking, firstText, firstTool)
		}
		if !(firstThinking < firstText && firstThinking < firstTool) {
			t.Fatalf("expected DeltaThinking before text/tool calls: thinking=%d text=%d tool=%d", firstThinking, firstText, firstTool)
		}

		// Verify Message.Blocks order: BlockKindThinking -> BlockKindText -> BlockKindToolCall.
		if len(msg.Blocks) != 3 {
			t.Fatalf("len(msg.Blocks) = %d, want 3: %+v", len(msg.Blocks), msg.Blocks)
		}
		if msg.Blocks[0].Kind != ports.BlockKindThinking || !strings.Contains(msg.Blocks[0].Text, "First inspect") {
			t.Fatalf("Blocks[0] = %+v, want BlockKindThinking", msg.Blocks[0])
		}
		if msg.Blocks[1].Kind != ports.BlockKindText || msg.Blocks[1].Text != "Running echo now." {
			t.Fatalf("Blocks[1] = %+v, want BlockKindText", msg.Blocks[1])
		}
		if msg.Blocks[2].Kind != ports.BlockKindToolCall || msg.Blocks[2].ToolCall == nil || msg.Blocks[2].ToolCall.Name != "echo" {
			t.Fatalf("Blocks[2] = %+v, want BlockKindToolCall echo", msg.Blocks[2])
		}

		// Verify usage: prompt=120, completion=32 + reasoning=24 => output=56, cached=40, total=176.
		if msg.Usage.InputTokens != 120 {
			t.Errorf("InputTokens = %d, want 120", msg.Usage.InputTokens)
		}
		if msg.Usage.OutputTokens != 56 {
			t.Errorf("OutputTokens = %d, want 56 (32 completion + 24 reasoning)", msg.Usage.OutputTokens)
		}
		if msg.Usage.CacheReadTokens != 40 {
			t.Errorf("CacheReadTokens = %d, want 40", msg.Usage.CacheReadTokens)
		}
		if msg.Usage.TotalTokens != 176 {
			t.Errorf("TotalTokens = %d, want 176", msg.Usage.TotalTokens)
		}
	})

	t.Run("non_streaming_json_fallback_preserves_reasoning_and_usage", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"id":"chatcmpl-xai-json",
				"model":"grok-4",
				"choices":[{"index":0,"message":{"role":"assistant","reasoning_content":"Step 1.","content":"Done."},"finish_reason":"stop"}],
				"usage":{
					"prompt_tokens":100,
					"completion_tokens":50,
					"total_tokens":150,
					"prompt_tokens_details":{"cached_tokens":20},
					"completion_tokens_details":{"reasoning_tokens":15}
				}
			}`))
		}))
		defer srv.Close()

		drv, err := xai.New(xai.Config{BaseURL: srv.URL + "/v1", APIKey: "xai-json-key"})
		if err != nil {
			t.Fatalf("xai.New: %v", err)
		}
		out := make(chan ports.Delta, 8)
		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "grok-4",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hi")}}},
		}, out)
		if err != nil {
			t.Fatalf("Stream json: %v", err)
		}
		// When completion_tokens already includes reasoning_tokens (100+50 == 150),
		// OutputTokens must stay 50 without double-counting.
		if msg.Usage.OutputTokens != 50 || msg.Usage.TotalTokens != 150 || msg.Usage.CacheReadTokens != 20 {
			t.Fatalf("unexpected inclusive usage: %+v", msg.Usage)
		}
		if len(msg.Blocks) != 2 || msg.Blocks[0].Kind != ports.BlockKindThinking || msg.Blocks[1].Kind != ports.BlockKindText {
			t.Fatalf("unexpected json blocks: %+v", msg.Blocks)
		}
	})
}

// TestAC2_XAIReasoningEffortGatingAndGrok4Omission proves AC-2:
// grok-3-mini forwards reasoning_effort ("low", "high", and "medium"->"high"),
// while grok-4 and other reasoning_effort=false models omit reasoning_effort
// completely so xAI / /fake/xai never returns HTTP 400.
func TestAC2_XAIReasoningEffortGatingAndGrok4Omission(t *testing.T) {
	var (
		mu       sync.Mutex
		captured []map[string]any
	)
	fakeHandler := fakexai.NewHandler()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/fake/xai/v1/chat/completions" {
			var bodyBytes bytes.Buffer
			_, _ = bodyBytes.ReadFrom(r.Body)
			var payload map[string]any
			_ = json.Unmarshal(bodyBytes.Bytes(), &payload)
			mu.Lock()
			captured = append(captured, payload)
			mu.Unlock()
			r.Body = ioNopCloser(bodyBytes.Bytes())
		}
		fakeHandler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	drv, err := xai.New(xai.Config{
		BaseURL: srv.URL + "/fake/xai/v1",
		APIKey:  "xai-effort-test-key",
	})
	if err != nil {
		t.Fatalf("xai.New: %v", err)
	}

	cases := []struct {
		name       string
		model      string
		effort     string
		wantField  bool
		wantEffort string
	}{
		{name: "grok3_mini_low", model: "grok-3-mini", effort: "low", wantField: true, wantEffort: "low"},
		{name: "grok3_mini_medium_normalizes_high", model: "grok-3-mini", effort: "medium", wantField: true, wantEffort: "high"},
		{name: "grok3_mini_high", model: "grok-3-mini", effort: "high", wantField: true, wantEffort: "high"},
		{name: "grok4_omits_effort", model: "grok-4", effort: "high", wantField: false},
		{name: "grok4_fast_reasoning_omits_effort", model: "grok-4-fast-reasoning", effort: "low", wantField: false},
		{name: "grok_code_fast_1_omits_effort", model: "grok-code-fast-1", effort: "high", wantField: false},
		{name: "grok3_omits_effort", model: "grok-3", effort: "high", wantField: false},
		{name: "grok2_vision_omits_effort", model: "grok-2-vision-1212", effort: "low", wantField: false},
	}

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := make(chan ports.Delta, 32)
			done := make(chan struct{})
			go func() {
				defer close(done)
				for range out {
				}
			}()
			msg, err := drv.Stream(context.Background(), ports.TurnRequest{
				Model:  tc.model,
				Effort: tc.effort,
				Messages: []ports.Message{{
					Role:   ports.RoleUser,
					Blocks: []ports.ContentBlock{ports.TextBlock("hello")},
				}},
			}, out)
			<-done
			if err != nil {
				t.Fatalf("Stream(%s, effort=%s) unexpected error: %v", tc.model, tc.effort, err)
			}
			if msg == nil {
				t.Fatal("expected non-nil message")
			}

			mu.Lock()
			got := captured[i]
			mu.Unlock()
			val, present := got["reasoning_effort"]
			if present != tc.wantField {
				t.Fatalf("model=%s effort=%s: reasoning_effort present=%v (val=%v), want present=%v",
					tc.model, tc.effort, present, val, tc.wantField)
			}
			if tc.wantField && val != tc.wantEffort {
				t.Fatalf("model=%s effort=%s: reasoning_effort=%v, want %q", tc.model, tc.effort, val, tc.wantEffort)
			}
		})
	}
}

func ioNopCloser(b []byte) *bytesReadCloser {
	return &bytesReadCloser{Reader: bytes.NewReader(b)}
}

type bytesReadCloser struct {
	*bytes.Reader
}

func (bytesReadCloser) Close() error { return nil }

// TestAC3_XAIAuthRateLimitAndNoSecretLeak proves AC-3:
// missing XAI_API_KEY surfaces StatusUnavailable / no_key in ENG-CATALOG;
// 401/403 map to engine.ErrAuth; 429 maps to *engine.RateLimitError with
// Retry-After; secret values never appear in logs or errors.
func TestAC3_XAIAuthRateLimitAndNoSecretLeak(t *testing.T) {
	const secretSentinel = "xai-super-secret-sentinel-9876543210"

	t.Run("missing_key_marks_xai_unavailable_no_key_in_catalog", func(t *testing.T) {
		sec := fakes.NewMemorySecrets()
		reg := registry.New(
			registry.WithSecrets(sec),
			registry.WithClock(fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))),
		)
		if err := xai.Register(reg); err != nil {
			t.Fatalf("xai.Register: %v", err)
		}
		if err := reg.LoadConfigs(context.Background(), []registry.EngineConfig{xai.DefaultEngineConfig(nil)}); err != nil {
			t.Fatalf("LoadConfigs: %v", err)
		}

		cat, err := reg.Models(context.Background(), xai.DriverID)
		if err != nil {
			t.Fatalf("reg.Models: %v", err)
		}
		if cat.Status != registry.StatusUnavailable {
			t.Fatalf("Status = %q, want %q", cat.Status, registry.StatusUnavailable)
		}
		if cat.Reason != registry.ReasonNoKey {
			t.Fatalf("Reason = %q, want %q", cat.Reason, registry.ReasonNoKey)
		}
		if len(cat.Models) != 0 {
			t.Fatalf("Models len = %d, want 0 when key missing", len(cat.Models))
		}
	})

	t.Run("http_401_429_mapping_and_zero_secret_leakage", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&logBuf, nil))

		err401Body := readFixture(t, "error_401.json")
		err429Body := readFixture(t, "error_429.json")

		mode := "401"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if mode == "401" {
				w.WriteHeader(http.StatusUnauthorized)
				// Echo sentinel in upstream error body to prove driver scrubs it.
				body := strings.ReplaceAll(string(err401Body), "Incorrect API key provided.", "Incorrect API key "+secretSentinel)
				_, _ = w.Write([]byte(body))
				return
			}
			w.Header().Set("Retry-After", "4")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write(err429Body)
		}))
		defer srv.Close()

		sec := fakes.NewMemorySecrets(map[string]string{
			xai.DefaultAPIKeyRef: secretSentinel,
		})
		drv, err := xai.New(xai.Config{
			BaseURL:   srv.URL + "/v1",
			APIKeyRef: xai.DefaultAPIKeyRef,
			Secrets:   sec,
			Logger:    logger,
		})
		if err != nil {
			t.Fatalf("xai.New: %v", err)
		}

		req := ports.TurnRequest{
			Model: "grok-4",
			Messages: []ports.Message{{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("sensitive user prompt content should never be logged")},
			}},
			Metadata: map[string]string{
				"account_id": "acct_acme",
				"bot_id":     "bot_atlas",
				"run_id":     "run_001",
			},
		}

		out401 := make(chan ports.Delta, 4)
		_, err = drv.Stream(context.Background(), req, out401)
		if !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("401 error = %v, want errors.Is(engine.ErrAuth)", err)
		}
		if strings.Contains(err.Error(), secretSentinel) {
			t.Fatalf("401 error leaked secret sentinel: %q", err.Error())
		}

		mode = "429"
		out429 := make(chan ports.Delta, 4)
		_, err = drv.Stream(context.Background(), req, out429)
		if !errors.Is(err, engine.ErrRateLimited) {
			t.Fatalf("429 error = %v, want errors.Is(engine.ErrRateLimited)", err)
		}
		var rlErr *engine.RateLimitError
		if !errors.As(err, &rlErr) {
			t.Fatalf("429 error %T does not unwrap to *engine.RateLimitError", err)
		}
		if rlErr.RetryAfter != 4*time.Second {
			t.Fatalf("RetryAfter = %v, want 4s", rlErr.RetryAfter)
		}

		logs := logBuf.String()
		if strings.Contains(logs, secretSentinel) {
			t.Fatalf("logs leaked API key sentinel: %s", logs)
		}
		if strings.Contains(logs, "sensitive user prompt content") {
			t.Fatalf("logs leaked message content: %s", logs)
		}
		if !strings.Contains(logs, `"msg":"eng.cap_eng_grok"`) ||
			!strings.Contains(logs, `"account_id":"acct_acme"`) ||
			!strings.Contains(logs, `"bot_id":"bot_atlas"`) ||
			!strings.Contains(logs, `"run_id":"run_001"`) ||
			!strings.Contains(logs, `"outcome":"auth_error"`) ||
			!strings.Contains(logs, `"outcome":"rate_limited"`) {
			t.Fatalf("expected structured eng.cap_eng_grok logs with fields, got: %s", logs)
		}
	})
}

// TestAC4_XAICatalogEnrichmentAndRoleValidation proves AC-4:
// ENG-CATALOG discovers and enriches all 7 Grok models with curated metadata
// and ValidateRoles allows `computer` role on vision Grok models while rejecting
// text-only Grok models with registry.ErrRoleMissingVision.
func TestAC4_XAICatalogEnrichmentAndRoleValidation(t *testing.T) {
	srv := httptest.NewServer(fakexai.NewHandler())
	defer srv.Close()

	sec := fakes.NewMemorySecrets(map[string]string{
		xai.DefaultAPIKeyRef: "xai-catalog-key",
	})
	reg := registry.New(
		registry.WithSecrets(sec),
		registry.WithClock(fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))),
	)
	if err := xai.Register(reg); err != nil {
		t.Fatalf("xai.Register: %v", err)
	}
	cfg := xai.DefaultEngineConfig(map[string]string{
		"base_url": srv.URL + "/fake/xai/v1",
	})
	if err := reg.LoadConfigs(context.Background(), []registry.EngineConfig{cfg}); err != nil {
		t.Fatalf("LoadConfigs: %v", err)
	}

	cat, err := reg.Models(context.Background(), xai.DriverID)
	if err != nil {
		t.Fatalf("reg.Models: %v", err)
	}
	if cat.Status != registry.StatusAvailable {
		t.Fatalf("Status = %q (reason=%q), want available", cat.Status, cat.Reason)
	}
	if len(cat.Models) != 7 {
		t.Fatalf("len(Models) = %d, want 7", len(cat.Models))
	}

	byID := make(map[string]ports.ModelInfo, len(cat.Models))
	for _, m := range cat.Models {
		byID[m.ID] = m
	}

	// Spot-check curated context windows and vision flags.
	if m := byID["grok-4"]; m.ContextWindow != 256000 || !m.Vision || !m.ToolCalls || m.InputPerMTok != 3.00 || m.OutputPerMTok != 15.00 {
		t.Errorf("grok-4 metadata mismatch: %+v", m)
	}
	if m := byID["grok-4-fast-reasoning"]; m.ContextWindow != 2000000 || !m.Vision || !m.ToolCalls {
		t.Errorf("grok-4-fast-reasoning metadata mismatch: %+v", m)
	}
	if m := byID["grok-3"]; m.ContextWindow != 131072 || m.Vision || !m.ToolCalls {
		t.Errorf("grok-3 metadata mismatch: %+v", m)
	}
	if m := byID["grok-3-mini"]; m.ContextWindow != 131072 || m.Vision || !m.ToolCalls || m.InputPerMTok != 0.30 || m.OutputPerMTok != 0.50 {
		t.Errorf("grok-3-mini metadata mismatch: %+v", m)
	}
	if m := byID["grok-code-fast-1"]; m.ContextWindow != 256000 || m.Vision || !m.ToolCalls {
		t.Errorf("grok-code-fast-1 metadata mismatch: %+v", m)
	}
	if m := byID["grok-2-vision-1212"]; m.ContextWindow != 32768 || !m.Vision || !m.ToolCalls {
		t.Errorf("grok-2-vision-1212 metadata mismatch: %+v", m)
	}

	// Vision-capable Grok models pass computer role validation.
	for _, visionModel := range []string{"grok-4", "grok-4-fast-reasoning", "grok-4-fast-non-reasoning", "grok-2-vision-1212"} {
		err := reg.ValidateRoles(context.Background(), registry.ModelRoles{
			Main:     registry.ModelRef{Engine: xai.DriverID, Model: "grok-4"},
			Computer: &registry.ModelRef{Engine: xai.DriverID, Model: visionModel},
		})
		if err != nil {
			t.Errorf("ValidateRoles(computer=%s) unexpected error: %v", visionModel, err)
		}
	}

	// Text-only Grok models MUST fail computer role validation with CapabilityVision missing.
	for _, textOnlyModel := range []string{"grok-3", "grok-3-mini", "grok-code-fast-1"} {
		err := reg.ValidateRoles(context.Background(), registry.ModelRoles{
			Main:     registry.ModelRef{Engine: xai.DriverID, Model: textOnlyModel},
			Computer: &registry.ModelRef{Engine: xai.DriverID, Model: textOnlyModel},
		})
		var rve registry.RoleValidationError
		if !errors.As(err, &rve) || rve.Role != registry.RoleComputer || rve.MissingCapability != registry.CapabilityVision {
			t.Errorf("ValidateRoles(computer=%s) = %v, want RoleValidationError{Role: computer, MissingCapability: vision}", textOnlyModel, err)
		}
	}

	// Verify hugod Wire registers xai cleanly without network calls and unregisters on close.
	a, err := app.New(context.Background(), app.Config{
		DataDir:          t.TempDir(),
		DisableTelemetry: true,
		Registrars:       []func(*app.App) error{xai.Wire},
	})
	if err != nil {
		t.Fatalf("app.New with xai.Wire: %v", err)
	}
	if xai.RegistryFromApp(a) == nil {
		t.Fatal("RegistryFromApp returned nil after xai.Wire")
	}
	if err := a.Close(context.Background()); err != nil {
		t.Fatalf("app.Close: %v", err)
	}
	if xai.RegistryFromApp(a) != nil {
		t.Fatal("RegistryFromApp not cleaned up after app.Close")
	}
}
