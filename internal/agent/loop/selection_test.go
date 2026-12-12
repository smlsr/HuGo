package loop_test

import (
	"context"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

func TestPinnedSelectionTurnEffortMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		sel      *loop.PinnedSelection
		fallback string
		want     string
	}{
		{name: "nil uses fallback", sel: nil, fallback: "medium", want: "medium"},
		{name: "auto uses fallback", sel: &loop.PinnedSelection{ReasoningEffort: modelselect.ReasoningEffortAuto}, fallback: "low", want: "low"},
		{name: "none clears fallback", sel: &loop.PinnedSelection{ReasoningEffort: modelselect.ReasoningEffortNone}, fallback: "high", want: ""},
		{name: "low", sel: &loop.PinnedSelection{ReasoningEffort: modelselect.ReasoningEffortLow}, fallback: "high", want: "low"},
		{name: "medium", sel: &loop.PinnedSelection{ReasoningEffort: modelselect.ReasoningEffortMedium}, fallback: "low", want: "medium"},
		{name: "high", sel: &loop.PinnedSelection{ReasoningEffort: modelselect.ReasoningEffortHigh}, fallback: "", want: "high"},
		{name: "max maps to driver high", sel: &loop.PinnedSelection{ReasoningEffort: modelselect.ReasoningEffortMax}, fallback: "", want: "high"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.sel.TurnEffort(tc.fallback); got != tc.want {
				t.Fatalf("TurnEffort(%q) = %q, want %q", tc.fallback, got, tc.want)
			}
		})
	}
}

func TestPinnedSelectionForwardedToTurnRequestAndPreservedInSnapshot(t *testing.T) {
	t.Parallel()

	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	evLog := openTestEventLog(t, clk, nil)

	drv := enginefake.New(enginefake.WithCatalog(enginefake.DefaultCatalog()))
	reg := newRegistryWithFakeDriver(t, drv)

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:   evLog,
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}

	run := loop.Run{
		ID:             "run_pinned_01",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History:        []ports.Message{userMessage("hello")},
		Metadata:       map[string]string{"caller_tag": "keep"},
	}
	pinned := loop.PinnedSelection{
		SelectionID:     "sel_01JTEST",
		SelectionMode:   modelselect.SelectionModeProfile,
		ProfileID:       "prof_adaptive_neon",
		ResolvedModel:   "local:fake/fake-fast",
		ReasoningEffort: modelselect.ReasoningEffortMax,
	}
	loop.ApplyPinnedSelection(&run, pinned)

	res, err := runner.Execute(ctx, &run)
	if err != nil {
		t.Fatalf("runner.Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("status = %q, want %q", res.Status, loop.StatusDone)
	}
	if res.PinnedSelection == nil {
		t.Fatalf("res.PinnedSelection is nil")
	}
	if *res.PinnedSelection != pinned {
		t.Fatalf("res.PinnedSelection = %+v, want %+v", *res.PinnedSelection, pinned)
	}

	reqs := drv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("driver received %d requests, want 1", len(reqs))
	}
	gotReq := reqs[0]
	if gotReq.Effort != "high" {
		t.Fatalf("TurnRequest.Effort = %q, want %q", gotReq.Effort, "high")
	}
	wantMeta := map[string]string{
		"caller_tag":             "keep",
		loop.MetaConversationID:  convOne,
		loop.MetaSelectionID:     "sel_01JTEST",
		loop.MetaSelectionMode:   "profile",
		loop.MetaProfileID:       "prof_adaptive_neon",
		loop.MetaResolvedModel:   "local:fake/fake-fast",
		loop.MetaReasoningEffort: "max",
	}
	for k, want := range wantMeta {
		if got := gotReq.Metadata[k]; got != want {
			t.Fatalf("TurnRequest.Metadata[%q] = %q, want %q", k, got, want)
		}
	}

	// Verify contextasm Snapshot/Restore preserves effort and pinned selection metadata.
	tc, err := contextasm.Assemble(ctx, contextasm.Input{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		RunID:          run.ID,
		Model:          "fake-fast",
		Effort:         run.Models.Main.Effort,
		History:        run.History,
		Metadata:       run.Metadata,
	})
	if err != nil {
		t.Fatalf("contextasm.Assemble: %v", err)
	}
	restored, err := contextasm.Restore(tc.Snapshot(), contextasm.CompactConfig{}, nil)
	if err != nil {
		t.Fatalf("contextasm.Restore: %v", err)
	}
	resumedReq := restored.Request()
	if resumedReq.Effort != "high" {
		t.Fatalf("resumed TurnRequest.Effort = %q, want %q", resumedReq.Effort, "high")
	}
	recovered := loop.PinnedSelectionFromMetadata(resumedReq.Metadata)
	if recovered == nil || *recovered != pinned {
		t.Fatalf("PinnedSelectionFromMetadata(resumed) = %+v, want %+v", recovered, pinned)
	}

	// Verify ModelRoles with ApplyPinnedSelection remains valid under ENG-CATALOG role validation.
	if err := reg.ValidateRoles(ctx, run.Models); err != nil {
		t.Fatalf("ValidateRoles after ApplyPinnedSelection: %v", err)
	}
	_ = registry.RoleMain
}
