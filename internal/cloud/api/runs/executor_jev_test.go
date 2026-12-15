package runs

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/jev"
	engregistry "github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type spyJevDecider struct {
	calls []jev.DecideInput
	err   error
}

func (s *spyJevDecider) Decide(_ context.Context, in jev.DecideInput) (jev.DecideResult, error) {
	s.calls = append(s.calls, in)
	if s.err != nil {
		return jev.DecideResult{}, s.err
	}
	return jev.DecideResult{
		SelectionMode: in.SelectionMode,
		JevInvoked:    in.SelectionMode != jev.SelectionModeDirect,
		ResolvedModel: "team_byok:openai/gpt-4.1-mini",
		DipBilled:     in.SelectionMode != jev.SelectionModeDirect,
		DipCostMicros: 520,
	}, nil
}

func TestCR037_CloudExecutor_ResolveWithJevIfConfigured(t *testing.T) {
	spy := &spyJevDecider{}
	exec := &CloudExecutor{}
	exec.SetJevDecider(spy)

	ctx := enforcer.WithPrincipal(context.Background(), enforcer.Principal{
		AccountID: "01JACC00000000000000000001",
		UserID:    "01JUSR00000000000000000001",
		Subject:   "user:01JUSR00000000000000000001",
	})

	history := []ports.Message{{Role: "user", Blocks: []ports.ContentBlock{{Text: "Draft a concise incident summary."}}}}
	conv := bots.Conversation{ID: "01JCNV00000000000000000001"}
	run := bots.Run{ID: "01JRUN00000000000000000001", AccountID: "01JACC00000000000000000001"}

	// 1. Direct/manual selection bypasses JEV completely (0 calls, 0 dips).
	manualBot := bots.Bot{
		ID:     "01JBOT00000000000000000001",
		Models: []byte(`{"_default_selection":{"mode":"manual","model_ref":"cloud:google/gemini-3-flash-preview"}}`),
	}
	got, err := exec.resolveWithJevIfConfigured(ctx, manualBot, conv, run, history)
	if err != nil || got.ResolvedModel != "cloud:google/gemini-3-flash-preview" || got.SelectionMode != "manual" {
		t.Fatalf("manual selection got=(%+v, %v), want ({cloud:google/gemini-3-flash-preview manual ''}, nil)", got, err)
	}
	if len(spy.calls) != 0 {
		t.Fatalf("manual selection must not invoke JEV, got %d calls", len(spy.calls))
	}

	// 2. Cloud Auto selection invokes JEV in ModeAuto and forwards UserID.
	autoBot := bots.Bot{
		ID:     "01JBOT00000000000000000002",
		Models: []byte(`{"_default_selection":{"mode":"cloud"}}`),
	}
	got, err = exec.resolveWithJevIfConfigured(ctx, autoBot, conv, run, history)
	if err != nil || got.ResolvedModel != "team_byok:openai/gpt-4.1-mini" || got.SelectionMode != "cloud" {
		t.Fatalf("auto selection got=(%+v, %v), want ({team_byok:openai/gpt-4.1-mini cloud ''}, nil)", got, err)
	}
	if len(spy.calls) != 1 || spy.calls[0].SelectionMode != jev.SelectionModeAuto || spy.calls[0].UserID != "01JUSR00000000000000000001" {
		t.Fatalf("expected 1 auto JEV call with UserID, got %+v", spy.calls)
	}

	// 3. Custom Profile selection invokes JEV in ModeProfile with profile_id and UserID.
	profBot := bots.Bot{
		ID:     "01JBOT00000000000000000003",
		Models: []byte(`{"_default_selection":{"mode":"profile","profile_id":"01J0000000000000000JEV0002"}}`),
	}
	got, err = exec.resolveWithJevIfConfigured(ctx, profBot, conv, run, history)
	if err != nil || got.ResolvedModel != "team_byok:openai/gpt-4.1-mini" || got.SelectionMode != "profile" {
		t.Fatalf("profile selection got=(%+v, %v), want ({team_byok:openai/gpt-4.1-mini profile ...}, nil)", got, err)
	}
	if len(spy.calls) != 2 || spy.calls[1].SelectionMode != jev.SelectionModeProfile || spy.calls[1].ProfileID != "01J0000000000000000JEV0002" || spy.calls[1].UserID != "01JUSR00000000000000000001" {
		t.Fatalf("expected profile JEV call with profile_id and UserID, got %+v", spy.calls)
	}

	// 4. JEV failure fails closed (must not silently fall back to an unbilled model).
	spy.err = jev.ErrJevDisabled
	got, err = exec.resolveWithJevIfConfigured(ctx, autoBot, conv, run, history)
	if !errors.Is(err, jev.ErrJevDisabled) || got.ResolvedModel != "" {
		t.Fatalf("JEV error must fail closed: got=(%+v, %v), want ('', ErrJevDisabled)", got, err)
	}
}

func TestCR037_ParseModelRefString_StripsCanonicalBYOKPrefixes(t *testing.T) {
	cases := []struct {
		in     string
		engine string
		model  string
	}{
		{"cloud:google/gemini-2.5-flash", "google", "gemini-2.5-flash"},
		{"team_byok:openai/gpt-4.1-mini", "openai", "gpt-4.1-mini"},
		{"org_byok:anthropic/claude-sonnet-4-6", "anthropic", "claude-sonnet-4-6"},
		{"personal_byok:openai/gpt-4.1", "openai", "gpt-4.1"},
		{"user_byok:google/gemini-2.5-pro", "google", "gemini-2.5-pro"},
		{"team-byok:openai/gpt-4o-mini", "openai", "gpt-4o-mini"},
		{"personal-byok:anthropic/claude-3-5-haiku", "anthropic", "claude-3-5-haiku"},
		{"local:ollama/llama3", "ollama", "llama3"},
	}
	for _, tc := range cases {
		ref, ok := parseModelRefString(tc.in)
		if !ok || ref.Engine != tc.engine || ref.Model != tc.model {
			t.Errorf("parseModelRefString(%q) = (%+v, %v), want ({%s %s}, true)", tc.in, ref, ok, tc.engine, tc.model)
		}
	}
}

func TestCR045_CloudExecutor_ResolveCloudModels_VertexNormalizationAndRemap(t *testing.T) {
	t.Run("VertexOnlyDev_NormalizesGemini3AndRemapsUnconfiguredProviders", func(t *testing.T) {
		t.Setenv("XAI_API_KEY", "")
		exec := &CloudExecutor{
			env:             "dev",
			vertexProjectID: "hugo-517401",
			vertexRegion:    "us-central1",
		}
		cases := []struct {
			name       string
			pin        string
			wantEngine string
			wantModel  string
		}{
			{
				name:       "bare gemini-3-flash maps to preview",
				pin:        "cloud:google/gemini-3-flash",
				wantEngine: "google",
				wantModel:  "gemini-3-flash-preview",
			},
			{
				name:       "bare gemini-3.0-flash maps to preview",
				pin:        "cloud:google/gemini-3.0-flash",
				wantEngine: "google",
				wantModel:  "gemini-3-flash-preview",
			},
			{
				name:       "bare gemini-3.1-pro maps to preview",
				pin:        "cloud:google/gemini-3.1-pro",
				wantEngine: "google",
				wantModel:  "gemini-3.1-pro-preview",
			},
			{
				name:       "retired gemini-2.5-flash remaps to gemini-3-flash-preview",
				pin:        "cloud:google/gemini-2.5-flash",
				wantEngine: "google",
				wantModel:  "gemini-3-flash-preview",
			},
			{
				name:       "retired gemini-2.5-pro remaps to gemini-3.1-pro-preview",
				pin:        "cloud:google/gemini-2.5-pro",
				wantEngine: "google",
				wantModel:  "gemini-3.1-pro-preview",
			},
			{
				name:       "live gemini-3.1-flash-lite preserved verbatim",
				pin:        "cloud:google/gemini-3.1-flash-lite",
				wantEngine: "google",
				wantModel:  "gemini-3.1-flash-lite",
			},
			{
				name:       "unconfigured anthropic flagship remaps to gemini-3.1-pro-preview",
				pin:        "cloud:anthropic/claude-4.6-sonnet",
				wantEngine: "google",
				wantModel:  "gemini-3.1-pro-preview",
			},
			{
				name:       "unconfigured openai mini remaps to gemini-3-flash-preview",
				pin:        "cloud:openai/gpt-4.1-mini",
				wantEngine: "google",
				wantModel:  "gemini-3-flash-preview",
			},
			{
				name:       "unconfigured xai fast remaps to gemini-3-flash-preview",
				pin:        "cloud:xai/grok-4.1-fast",
				wantEngine: "google",
				wantModel:  "gemini-3-flash-preview",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := exec.resolveCloudModels(bots.Bot{}, tc.pin)
				if got.Main.Engine != tc.wantEngine || got.Main.Model != tc.wantModel {
					t.Fatalf("resolveCloudModels(%q).Main = {%s %s}, want {%s %s}", tc.pin, got.Main.Engine, got.Main.Model, tc.wantEngine, tc.wantModel)
				}
			})
		}
	})

	t.Run("ConfiguredXAI_AndExplicitDriver_PreserveSelectedProvider", func(t *testing.T) {
		t.Setenv("XAI_API_KEY", "xai-test-key")
		execWithXAI := &CloudExecutor{
			env:             "dev",
			vertexProjectID: "hugo-517401",
		}
		got := execWithXAI.resolveCloudModels(bots.Bot{}, "cloud:xai/grok-4.1-fast")
		if got.Main.Engine != "xai" || got.Main.Model != "grok-4.1-fast" {
			t.Fatalf("configured xai should stay xai, got %+v", got.Main)
		}

		execExplicit := &CloudExecutor{
			env:               "dev",
			vertexProjectID:   "hugo-517401",
			hasExplicitDriver: true,
		}
		got = execExplicit.resolveCloudModels(bots.Bot{}, "cloud:anthropic/claude-4.6-sonnet")
		if got.Main.Engine != "anthropic" || got.Main.Model != "claude-4.6-sonnet" {
			t.Fatalf("explicit driver should preserve anthropic, got %+v", got.Main)
		}
	})

	t.Run("BYOK_And_Local_Refs_NeverRemapToUnbilledVertexAI", func(t *testing.T) {
		t.Setenv("XAI_API_KEY", "")
		exec := &CloudExecutor{
			env:             "dev",
			vertexProjectID: "hugo-517401",
			vertexRegion:    "us-central1",
		}
		for _, tc := range []struct {
			pin        string
			wantEngine string
			wantModel  string
		}{
			{"team_byok:openai/gpt-4.1-mini", "openai", "gpt-4.1-mini"},
			{"org_byok:anthropic/claude-4.6-sonnet", "anthropic", "claude-4.6-sonnet"},
			{"personal_byok:openai/gpt-4.1", "openai", "gpt-4.1"},
			{"local:ollama/llama3", "ollama", "llama3"},
		} {
			got := exec.resolveCloudModels(bots.Bot{}, tc.pin)
			if got.Main.Engine != tc.wantEngine || got.Main.Model != tc.wantModel {
				t.Fatalf("resolveCloudModels(%q).Main = {%s %s}, want {%s %s} (must never remap BYOK/local to unbilled Vertex AI)", tc.pin, got.Main.Engine, got.Main.Model, tc.wantEngine, tc.wantModel)
			}
		}
	})
}

func TestCR046_CloudSelectionUsage_DeriveStatus_And_ResolveSelectionMeta(t *testing.T) {
	// 1. buildCloudSelectionUsageExtra stamps canonical cloud:google/gemini-3-flash-preview
	//    on run.Usage, overriding retired/unnormalized JEV refs with the executed Vertex model.
	extra := buildCloudSelectionUsageExtra(
		RunSelectionMeta{},
		"cloud:google/gemini-2.5-flash",
		"cloud",
		"01J0000000000000000JEV0001",
		engregistry.ModelRef{Engine: "google", Model: "gemini-3-flash-preview"},
	)
	if extra["resolved_model"] != "cloud:google/gemini-3-flash-preview" {
		t.Fatalf("resolved_model = %v, want cloud:google/gemini-3-flash-preview", extra["resolved_model"])
	}
	if extra["selection_mode"] != "cloud" || extra["profile_id"] != "01J0000000000000000JEV0001" {
		t.Fatalf("unexpected selection metadata: %+v", extra)
	}

	// 2. deriveCloudRunStatus propagates non-empty error_code when loop returns StatusFailed.
	status, errCode := deriveCloudRunStatus(context.Background(), nil, &loop.RunResult{Status: loop.StatusFailed, ErrorCode: "provider_http_404"}, nil)
	if status != loop.StatusFailed || errCode != "provider_http_404" {
		t.Fatalf("deriveCloudRunStatus(failed) = (%q, %q), want (failed, provider_http_404)", status, errCode)
	}
	status, errCode = deriveCloudRunStatus(context.Background(), nil, &loop.RunResult{Status: loop.StatusFailed}, nil)
	if status != loop.StatusFailed || errCode != "cloud_execution_failed" {
		t.Fatalf("deriveCloudRunStatus(failed empty code) = (%q, %q), want (failed, cloud_execution_failed)", status, errCode)
	}

	// 3. resolveSelectionMeta skips jev-decision-dip router items and falls back to run.Usage
	//    or non-router completion items (never reporting cloud:hugo/jev-decision-dip).
	usageBytes, _ := json.Marshal(extra)
	usageJSON := bots.JSON(usageBytes)
	receiptWithDipFirst := &ports.RunUsageReceipt{
		Items: []ports.UsageLedgerRecord{
			{
				Kind:     ports.UsageKindRouter,
				CallKind: ports.CallKindRouter,
				SKU:      "jev-decision-dip",
				ModelRef: "cloud:hugo/jev-decision-dip",
			},
			{
				Kind:     ports.UsageKindLLM,
				CallKind: ports.CallKindTurn,
				Provider: "google",
				Model:    "gemini-3-flash-preview",
				ModelRef: "google/gemini-3-flash-preview",
				HostedBy: ports.HostedByHugoCloud,
			},
		},
	}
	h := &Handler{}
	gotMeta := h.resolveSelectionMeta(context.Background(), bots.Run{Usage: &usageJSON}, receiptWithDipFirst)
	if gotMeta.ResolvedModel != "cloud:google/gemini-3-flash-preview" {
		t.Fatalf("resolveSelectionMeta(with usage) = %+v, want resolved_model=cloud:google/gemini-3-flash-preview", gotMeta)
	}

	// Even without run.Usage, resolveSelectionMeta skips jev-decision-dip and picks the LLM row.
	gotFromReceipt := h.resolveSelectionMeta(context.Background(), bots.Run{}, receiptWithDipFirst)
	if gotFromReceipt.ResolvedModel != "cloud:google/gemini-3-flash-preview" {
		t.Fatalf("resolveSelectionMeta(receipt only) = %+v, want resolved_model=cloud:google/gemini-3-flash-preview", gotFromReceipt)
	}

	// When ONLY a jev-decision-dip row exists (no LLM item and no usage), resolved_model stays empty.
	dipOnly := &ports.RunUsageReceipt{
		Items: []ports.UsageLedgerRecord{{
			Kind:     ports.UsageKindRouter,
			CallKind: ports.CallKindRouter,
			SKU:      "jev-decision-dip",
			ModelRef: "cloud:hugo/jev-decision-dip",
		}},
	}
	gotDipOnly := h.resolveSelectionMeta(context.Background(), bots.Run{}, dipOnly)
	if gotDipOnly.ResolvedModel != "" {
		t.Fatalf("resolveSelectionMeta(dip only) = %+v, want empty resolved_model (never jev-decision-dip)", gotDipOnly)
	}
}
