package runs

import (
	"context"
	"testing"

	"github.com/hugo-ai/hugo/internal/cloud/jev"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type spyJevDecider struct {
	calls []jev.DecideInput
}

func (s *spyJevDecider) Decide(_ context.Context, in jev.DecideInput) (jev.DecideResult, error) {
	s.calls = append(s.calls, in)
	return jev.DecideResult{
		SelectionMode: in.SelectionMode,
		JevInvoked:    in.SelectionMode != jev.SelectionModeDirect,
		ResolvedModel: "openai/gpt-4o-mini",
		DipBilled:     in.SelectionMode != jev.SelectionModeDirect,
		DipCostMicros: 520,
	}, nil
}

func TestCR037_CloudExecutor_ResolveWithJevIfConfigured(t *testing.T) {
	spy := &spyJevDecider{}
	exec := &CloudExecutor{}
	exec.SetJevDecider(spy)

	history := []ports.Message{{Role: "user", Blocks: []ports.ContentBlock{{Text: "Draft a concise incident summary."}}}}
	conv := bots.Conversation{ID: "01JCNV00000000000000000001"}
	run := bots.Run{ID: "01JRUN00000000000000000001", AccountID: "01JACC00000000000000000001"}

	// 1. Direct/manual selection bypasses JEV completely (0 calls, 0 dips).
	manualBot := bots.Bot{
		ID:     "01JBOT00000000000000000001",
		Models: []byte(`{"_default_selection":{"mode":"manual","model_ref":"cloud:google/gemini-2.5-flash"}}`),
	}
	if got := exec.resolveWithJevIfConfigured(context.Background(), manualBot, conv, run, history); got != "cloud:google/gemini-2.5-flash" {
		t.Fatalf("manual selection got=%q, want direct model_ref cloud:google/gemini-2.5-flash", got)
	}
	if len(spy.calls) != 0 {
		t.Fatalf("manual selection must not invoke JEV, got %d calls", len(spy.calls))
	}

	// 2. Cloud Auto selection invokes JEV in ModeAuto.
	autoBot := bots.Bot{
		ID:     "01JBOT00000000000000000002",
		Models: []byte(`{"_default_selection":{"mode":"cloud"}}`),
	}
	if got := exec.resolveWithJevIfConfigured(context.Background(), autoBot, conv, run, history); got != "openai/gpt-4o-mini" {
		t.Fatalf("auto selection resolved=%q, want openai/gpt-4o-mini", got)
	}
	if len(spy.calls) != 1 || spy.calls[0].SelectionMode != jev.SelectionModeAuto {
		t.Fatalf("expected 1 auto JEV call, got %+v", spy.calls)
	}

	// 3. Custom Profile selection invokes JEV in ModeProfile with profile_id.
	profBot := bots.Bot{
		ID:     "01JBOT00000000000000000003",
		Models: []byte(`{"_default_selection":{"mode":"profile","profile_id":"01J0000000000000000JEV0002"}}`),
	}
	if got := exec.resolveWithJevIfConfigured(context.Background(), profBot, conv, run, history); got != "openai/gpt-4o-mini" {
		t.Fatalf("profile selection resolved=%q, want openai/gpt-4o-mini", got)
	}
	if len(spy.calls) != 2 || spy.calls[1].SelectionMode != jev.SelectionModeProfile || spy.calls[1].ProfileID != "01J0000000000000000JEV0002" {
		t.Fatalf("expected profile JEV call with profile_id, got %+v", spy.calls)
	}
}
