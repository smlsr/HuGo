package runs

import (
	"context"
	"errors"
	"testing"

	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/jev"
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
		Models: []byte(`{"_default_selection":{"mode":"manual","model_ref":"cloud:google/gemini-2.5-flash"}}`),
	}
	got, err := exec.resolveWithJevIfConfigured(ctx, manualBot, conv, run, history)
	if err != nil || got != "cloud:google/gemini-2.5-flash" {
		t.Fatalf("manual selection got=(%q, %v), want (cloud:google/gemini-2.5-flash, nil)", got, err)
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
	if err != nil || got != "team_byok:openai/gpt-4.1-mini" {
		t.Fatalf("auto selection got=(%q, %v), want (team_byok:openai/gpt-4.1-mini, nil)", got, err)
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
	if err != nil || got != "team_byok:openai/gpt-4.1-mini" {
		t.Fatalf("profile selection got=(%q, %v), want (team_byok:openai/gpt-4.1-mini, nil)", got, err)
	}
	if len(spy.calls) != 2 || spy.calls[1].SelectionMode != jev.SelectionModeProfile || spy.calls[1].ProfileID != "01J0000000000000000JEV0002" || spy.calls[1].UserID != "01JUSR00000000000000000001" {
		t.Fatalf("expected profile JEV call with profile_id and UserID, got %+v", spy.calls)
	}

	// 4. JEV failure fails closed (must not silently fall back to an unbilled model).
	spy.err = jev.ErrJevDisabled
	got, err = exec.resolveWithJevIfConfigured(ctx, autoBot, conv, run, history)
	if !errors.Is(err, jev.ErrJevDisabled) || got != "" {
		t.Fatalf("JEV error must fail closed: got=(%q, %v), want ('', ErrJevDisabled)", got, err)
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
