package xai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	fakexai "github.com/hugo-ai/hugo/cmd/hugo-fakes/xai"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/pkg/ports"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

// TestAC6_FakeXAIModelsStreamReasoningFaultsAndVersionHeaders proves AC-6:
// /fake/xai serves the curated Grok catalog with X-Hugo-Version / X-Hugo-Commit,
// streams deterministic SSE with reasoning_content and usage (cached_tokens +
// reasoning_tokens), rejects reasoning_effort on grok-4 with HTTP 400, supports
// ?error=401 and ?ratelimit=N, and fixtures/data/llm/xai.yaml loads into
// pkg/ports/engine/fake without breaking default.yaml.
func TestAC6_FakeXAIModelsStreamReasoningFaultsAndVersionHeaders(t *testing.T) {
	h := fakexai.NewHandler()

	t.Run("models_catalog_and_version_headers", func(t *testing.T) {
		for _, path := range []string{"/fake/xai/v1/models", "/v1/models"} {
			req := httptest.NewRequest(http.MethodGet, path, nil)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("GET %s status = %d, want 200", path, rec.Code)
			}
			if v := rec.Header().Get(buildinfo.HeaderVersion); v == "" {
				t.Errorf("GET %s missing %s header", path, buildinfo.HeaderVersion)
			}
			if c := rec.Header().Get(buildinfo.HeaderCommit); c == "" {
				t.Errorf("GET %s missing %s header", path, buildinfo.HeaderCommit)
			}

			var body struct {
				Object string `json:"object"`
				Data   []struct {
					ID      string `json:"id"`
					OwnedBy string `json:"owned_by"`
				} `json:"data"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode models JSON: %v", err)
			}
			if body.Object != "list" || len(body.Data) != 7 {
				t.Fatalf("models body = %+v, want list of 7 Grok models", body)
			}
			seen := map[string]bool{}
			for _, m := range body.Data {
				seen[m.ID] = true
				if m.OwnedBy != "xai" {
					t.Errorf("model %s owned_by = %q, want xai", m.ID, m.OwnedBy)
				}
			}
			for _, want := range []string{
				"grok-4", "grok-4-fast-reasoning", "grok-4-fast-non-reasoning",
				"grok-code-fast-1", "grok-3", "grok-3-mini", "grok-2-vision-1212",
			} {
				if !seen[want] {
					t.Errorf("missing model %q in /fake/xai/v1/models", want)
				}
			}
		}
	})

	t.Run("streaming_sse_reasoning_and_usage_details", func(t *testing.T) {
		payload := map[string]any{
			"model":          "grok-4",
			"stream":         true,
			"stream_options": map[string]any{"include_usage": true},
			"messages":       []map[string]any{{"role": "user", "content": "hello"}},
		}
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/fake/xai/v1/chat/completions", bytes.NewReader(raw))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("POST stream status = %d, want 200 (body=%s)", rec.Code, rec.Body.String())
		}
		if v := rec.Header().Get(buildinfo.HeaderVersion); v == "" {
			t.Errorf("streaming response missing %s", buildinfo.HeaderVersion)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
			t.Fatalf("Content-Type = %q, want text/event-stream", ct)
		}
		sse := rec.Body.String()
		for _, want := range []string{
			`"reasoning_content"`,
			`"cached_tokens":40`,
			`"reasoning_tokens":24`,
			`"total_tokens":176`,
			"data: [DONE]",
		} {
			if !strings.Contains(sse, want) {
				t.Errorf("SSE output missing %q:\n%s", want, sse)
			}
		}
	})

	t.Run("reasoning_effort_rejected_on_grok4_accepted_on_grok3_mini", func(t *testing.T) {
		badPayload := `{"model":"grok-4","reasoning_effort":"high","stream":true,"messages":[{"role":"user","content":"hi"}]}`
		req := httptest.NewRequest(http.MethodPost, "/fake/xai/v1/chat/completions", strings.NewReader(badPayload))
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("grok-4 with reasoning_effort status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "reasoning_effort") {
			t.Fatalf("400 error body should mention reasoning_effort, got: %s", rec.Body.String())
		}

		goodPayload := `{"model":"grok-3-mini","reasoning_effort":"high","stream":false,"messages":[{"role":"user","content":"hi"}]}`
		req2 := httptest.NewRequest(http.MethodPost, "/fake/xai/v1/chat/completions", strings.NewReader(goodPayload))
		rec2 := httptest.NewRecorder()
		h.ServeHTTP(rec2, req2)
		if rec2.Code != http.StatusOK {
			t.Fatalf("grok-3-mini with reasoning_effort=high status = %d, want 200 (body=%s)", rec2.Code, rec2.Body.String())
		}
		if !strings.Contains(rec2.Body.String(), `"reasoning_content"`) {
			t.Fatalf("non-streaming grok-3-mini response missing reasoning_content: %s", rec2.Body.String())
		}
	})

	t.Run("fault_injection_error_401_and_ratelimit_N", func(t *testing.T) {
		req401 := httptest.NewRequest(http.MethodGet, "/fake/xai/v1/models?error=401", nil)
		req401.Header.Set("Authorization", "Bearer xai-do-not-echo-me")
		rec401 := httptest.NewRecorder()
		h.ServeHTTP(rec401, req401)
		if rec401.Code != http.StatusUnauthorized {
			t.Fatalf("?error=401 status = %d, want 401", rec401.Code)
		}
		if strings.Contains(rec401.Body.String(), "xai-do-not-echo-me") {
			t.Fatalf("401 response echoed Authorization header!")
		}

		hRL := fakexai.NewHandler()
		// With ratelimit=2, request 1 succeeds and request 2 returns 429 with Retry-After.
		r1 := httptest.NewRequest(http.MethodGet, "/fake/xai/v1/models?ratelimit=2&retry_after=5", nil)
		rec1 := httptest.NewRecorder()
		hRL.ServeHTTP(rec1, r1)
		if rec1.Code != http.StatusOK {
			t.Fatalf("ratelimit=2 call 1 status = %d, want 200", rec1.Code)
		}

		r2 := httptest.NewRequest(http.MethodGet, "/fake/xai/v1/models?ratelimit=2&retry_after=5", nil)
		rec2 := httptest.NewRecorder()
		hRL.ServeHTTP(rec2, r2)
		if rec2.Code != http.StatusTooManyRequests {
			t.Fatalf("ratelimit=2 call 2 status = %d, want 429", rec2.Code)
		}
		if ra := rec2.Header().Get("Retry-After"); ra != "5" {
			t.Fatalf("Retry-After = %q, want 5", ra)
		}
	})

	t.Run("fixtures_data_llm_xai_yaml_loads_into_engine_fake", func(t *testing.T) {
		llmDir := filepath.Join(repoRoot(t), "fixtures", "data", "llm")
		drv, err := enginefake.NewFromDir(llmDir)
		if err != nil {
			t.Fatalf("enginefake.NewFromDir(%s): %v", llmDir, err)
		}
		models, err := drv.Models(context.Background())
		if err != nil {
			t.Fatalf("drv.Models: %v", err)
		}
		seen := make(map[string]bool, len(models))
		for _, m := range models {
			seen[m.ID] = true
		}
		for _, want := range []string{"fake-fast", "fake-smart", "grok-4", "grok-3-mini", "grok-2-vision-1212"} {
			if !seen[want] {
				t.Errorf("model %q missing from fixtures/data/llm catalog", want)
			}
		}

		out := make(chan ports.Delta, 32)
		var sawThinking bool
		done := make(chan struct{})
		go func() {
			defer close(done)
			for d := range out {
				if d.Kind == ports.DeltaThinking {
					sawThinking = true
				}
			}
		}()
		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model: "grok-4",
			Messages: []ports.Message{{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("hello grok")},
			}},
		}, out)
		<-done
		if err != nil {
			t.Fatalf("fake Stream(hello grok): %v", err)
		}
		if !sawThinking {
			t.Fatal("expected DeltaThinking from xai-reasoning-chat fixture script")
		}
		if msg.Usage.CacheReadTokens != 40 || msg.Usage.TotalTokens != 176 {
			t.Fatalf("unexpected fixture usage: %+v", msg.Usage)
		}
	})
}
