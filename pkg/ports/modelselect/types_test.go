package modelselect_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// TestAC1_ParseAndFormatModelRef verifies AC1:
// ParseModelRef accepts valid cloud:<provider>/<model> and local:<engine>/<model>
// identifiers and rejects un-namespaced, empty, or malformed refs with typed
// validation errors (*InvalidModelRefError wrapping ErrInvalidModelRef and ports.ErrInvalidInput).
func TestAC1_ParseAndFormatModelRef(t *testing.T) {
	validCases := []struct {
		raw      string
		scope    modelselect.ProviderScope
		provider string
		model    string
		modelID  string
	}{
		{
			raw:      "cloud:google/gemini-4-neon",
			scope:    modelselect.ProviderScopeCloud,
			provider: "google",
			model:    "gemini-4-neon",
			modelID:  "google/gemini-4-neon",
		},
		{
			raw:      "cloud:anthropic/claude-opus-4-6",
			scope:    modelselect.ProviderScopeCloud,
			provider: "anthropic",
			model:    "claude-opus-4-6",
			modelID:  "anthropic/claude-opus-4-6",
		},
		{
			raw:      "cloud:xai/grok-4",
			scope:    modelselect.ProviderScopeCloud,
			provider: "xai",
			model:    "grok-4",
			modelID:  "xai/grok-4",
		},
		{
			raw:      "cloud:hugo/smart",
			scope:    modelselect.ProviderScopeCloud,
			provider: "hugo",
			model:    "smart",
			modelID:  "hugo/smart",
		},
		{
			raw:      "local:anthropic/claude-opus-4-6",
			scope:    modelselect.ProviderScopeLocal,
			provider: "anthropic",
			model:    "claude-opus-4-6",
			modelID:  "anthropic/claude-opus-4-6",
		},
		{
			raw:      "local:ollama/qwen3-coder:32b",
			scope:    modelselect.ProviderScopeLocal,
			provider: "ollama",
			model:    "qwen3-coder:32b",
			modelID:  "ollama/qwen3-coder:32b",
		},
		{
			raw:      "local:vllm/meta-llama/Llama-3.3-70B-Instruct",
			scope:    modelselect.ProviderScopeLocal,
			provider: "vllm",
			model:    "meta-llama/Llama-3.3-70B-Instruct",
			modelID:  "vllm/meta-llama/Llama-3.3-70B-Instruct",
		},
		{
			raw:      "cloud:google/gemini-2.5-flash@001",
			scope:    modelselect.ProviderScopeCloud,
			provider: "google",
			model:    "gemini-2.5-flash@001",
			modelID:  "google/gemini-2.5-flash@001",
		},
	}

	for _, tc := range validCases {
		t.Run("valid/"+tc.raw, func(t *testing.T) {
			parsed, err := modelselect.ParseModelRef(tc.raw)
			if err != nil {
				t.Fatalf("ParseModelRef(%q) unexpected error: %v", tc.raw, err)
			}
			if parsed.Scope != tc.scope || parsed.Provider != tc.provider || parsed.Model != tc.model {
				t.Fatalf("ParseModelRef(%q) = %+v, want scope=%q provider=%q model=%q", tc.raw, parsed, tc.scope, tc.provider, tc.model)
			}
			if parsed.String() != tc.raw {
				t.Fatalf("String() = %q, want %q", parsed.String(), tc.raw)
			}
			if parsed.ModelID() != tc.modelID {
				t.Fatalf("ModelID() = %q, want %q", parsed.ModelID(), tc.modelID)
			}
			formatted, err := modelselect.FormatModelRef(tc.scope, tc.provider, tc.model)
			if err != nil || formatted != tc.raw {
				t.Fatalf("FormatModelRef() = (%q, %v), want (%q, nil)", formatted, err, tc.raw)
			}

			// Text/JSON round-trip as canonical string.
			encoded, err := json.Marshal(parsed)
			if err != nil {
				t.Fatalf("json.Marshal: %v", err)
			}
			if string(encoded) != `"`+tc.raw+`"` {
				t.Fatalf("json.Marshal = %s, want %q", encoded, tc.raw)
			}
			var decoded modelselect.NamespacedModelRef
			if err := json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatalf("json.Unmarshal: %v", err)
			}
			if decoded != parsed {
				t.Fatalf("json round-trip mismatch: got %+v, want %+v", decoded, parsed)
			}
		})
	}

	invalidCases := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"whitespace_only", "   "},
		{"unnamespaced_bare", "gemini-4-neon"},
		{"unnamespaced_provider_model", "google/gemini-4-neon"},
		{"unknown_scope", "remote:google/gemini-4-neon"},
		{"uppercase_scope", "CLOUD:google/gemini-4-neon"},
		{"missing_rest", "cloud:"},
		{"missing_slash", "cloud:google"},
		{"empty_provider", "cloud:/gemini-4-neon"},
		{"empty_model", "cloud:google/"},
		{"uppercase_provider", "cloud:Google/gemini-4-neon"},
		{"colon_in_provider", "cloud:google:v1/gemini"},
		{"leading_space", " cloud:google/gemini-4-neon"},
		{"trailing_space", "cloud:google/gemini-4-neon "},
		{"inner_space", "cloud:google/gemini 4 neon"},
		{"newline", "cloud:google/gemini\n4"},
		{"path_traversal_model", "cloud:google/../secret"},
		{"path_traversal_provider", "cloud:../gemini"},
		{"empty_segment", "cloud:google/a//b"},
		{"trailing_slash", "cloud:google/gemini-4-neon/"},
		{"leading_dash_provider", "cloud:-google/gemini-4-neon"},
		{"leading_dash_model", "cloud:google/-gemini"},
	}

	for _, tc := range invalidCases {
		t.Run("invalid/"+tc.name, func(t *testing.T) {
			_, err := modelselect.ParseModelRef(tc.raw)
			if err == nil {
				t.Fatalf("ParseModelRef(%q) succeeded, want error", tc.raw)
			}
			var typed *modelselect.InvalidModelRefError
			if !errors.As(err, &typed) {
				t.Fatalf("ParseModelRef(%q) error type = %T, want *InvalidModelRefError", tc.raw, err)
			}
			if !errors.Is(err, modelselect.ErrInvalidModelRef) {
				t.Fatalf("ParseModelRef(%q) error does not wrap ErrInvalidModelRef: %v", tc.raw, err)
			}
			if !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("ParseModelRef(%q) error does not wrap ports.ErrInvalidInput: %v", tc.raw, err)
			}
		})
	}

	if _, err := modelselect.FormatModelRef("bogus", "google", "gemini-4-neon"); !errors.Is(err, modelselect.ErrInvalidModelRef) {
		t.Fatalf("FormatModelRef invalid scope: want ErrInvalidModelRef, got %v", err)
	}
}

func TestStagedPromptAndRequestLogValuerRedactsPayload(t *testing.T) {
	const secretPrompt = "TOP_SECRET_USER_PROMPT_DO_NOT_LOG_987654321"
	const secretExcerpt = "EXCERPT_PRIVATE_TEXT_123456"
	const secretSample = "SAMPLE_PRIVATE_PROMPT_654321"

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))

	staged := modelselect.StagedPrompt{
		SelectionID:     "sel-log-1",
		AccountID:       "acct-acme",
		BotID:           "bot-atlas",
		ConversationID:  "conv-1",
		ActorUserID:     "user-owner",
		ModeRequested:   modelselect.SelectionModeProfile,
		ResolvedTarget:  "cloud:google/gemini-4-neon",
		ReasoningEffort: modelselect.ReasoningEffortHigh,
		PromptPayload:   []byte(secretPrompt),
		ExpiresAt:       time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC),
	}

	selReq := modelselect.SelectRequest{
		BotID:         "bot-atlas",
		ActorUserID:   "user-owner",
		Selection:     modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud},
		TaskExcerpt:   secretExcerpt,
		PromptPayload: []byte(secretPrompt),
		StagePrompt:   true,
	}

	testReq := modelselect.TestProfileRequest{
		BotID:        "bot-atlas",
		ActorUserID:  "user-owner",
		ProfileID:    "prof-1",
		SamplePrompt: secretSample,
	}

	logger.Info("staging_audit",
		slog.Any("staged_val", staged),
		slog.Any("staged_ptr", &staged),
		slog.Any("select_req", selReq),
		slog.Any("test_req", testReq),
	)

	logged := buf.String()
	for _, forbidden := range []string{secretPrompt, secretExcerpt, secretSample} {
		if strings.Contains(logged, forbidden) {
			t.Fatalf("slog output leaked prompt content %q: %s", forbidden, logged)
		}
	}
	if !strings.Contains(logged, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in slog output: %s", logged)
	}
	if !strings.Contains(logged, `"payload_bytes":43`) {
		t.Fatalf("expected payload_bytes length metadata in slog output: %s", logged)
	}
}

func TestValidationAndClampingHelpers(t *testing.T) {
	// ValidateModelSelection checks.
	if err := modelselect.ValidateModelSelection(modelselect.ModelSelection{Mode: modelselect.SelectionModeCloud}); err != nil {
		t.Fatalf("valid cloud selection: %v", err)
	}
	if err := modelselect.ValidateModelSelection(modelselect.ModelSelection{
		Mode:     modelselect.SelectionModeCloud,
		ModelRef: "cloud:google/gemini-4-neon",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("cloud mode with model_ref: want ErrInvalidInput, got %v", err)
	}
	if err := modelselect.ValidateModelSelection(modelselect.ModelSelection{
		Mode:        modelselect.SelectionModeProfile,
		ProfileID:   "p-1",
		ProfileText: "use neon",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("profile mode with both id and text: want ErrInvalidInput, got %v", err)
	}
	if err := modelselect.ValidateModelSelection(modelselect.ModelSelection{
		Mode: modelselect.SelectionModeProfile,
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("profile mode with neither id nor text: want ErrInvalidInput, got %v", err)
	}
	if err := modelselect.ValidateModelSelection(modelselect.ModelSelection{
		Mode:     modelselect.SelectionModeManual,
		ModelRef: "gpt-4o",
	}); !errors.Is(err, modelselect.ErrInvalidModelRef) {
		t.Fatalf("manual mode with un-namespaced ref: want ErrInvalidModelRef, got %v", err)
	}

	// ClampStageTTL checks.
	if got := modelselect.ClampStageTTL(0); got != modelselect.DefaultStageTTL {
		t.Fatalf("ClampStageTTL(0) = %v, want %v", got, modelselect.DefaultStageTTL)
	}
	if got := modelselect.ClampStageTTL(5 * time.Second); got != modelselect.MinStageTTL {
		t.Fatalf("ClampStageTTL(5s) = %v, want %v", got, modelselect.MinStageTTL)
	}
	if got := modelselect.ClampStageTTL(10 * time.Minute); got != modelselect.MaxStageTTL {
		t.Fatalf("ClampStageTTL(10m) = %v, want %v", got, modelselect.MaxStageTTL)
	}

	// ClampReasoningEffort checks.
	if got := modelselect.ClampReasoningEffort(modelselect.ReasoningEffortMax, modelselect.ReasoningEffortMedium); got != modelselect.ReasoningEffortMedium {
		t.Fatalf("ClampReasoningEffort(max, medium) = %q, want medium", got)
	}
	if got := modelselect.ClampReasoningEffort(modelselect.ReasoningEffortAuto, modelselect.ReasoningEffortNone); got != modelselect.ReasoningEffortNone {
		t.Fatalf("ClampReasoningEffort(auto, none) = %q, want none", got)
	}
	if got := modelselect.ClampReasoningEffort(modelselect.ReasoningEffortLow, modelselect.ReasoningEffortHigh); got != modelselect.ReasoningEffortLow {
		t.Fatalf("ClampReasoningEffort(low, high) = %q, want low", got)
	}
}
