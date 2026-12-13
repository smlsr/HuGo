package run_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/run"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fakeOutputHook struct {
	standing    run.StandingAttachments
	standingErr error
	prepFn      func(ctx context.Context, prep run.RoutineOutputPrepare) (run.RoutineOutputDecision, error)
	prepCalls   []run.RoutineOutputPrepare
	recordCalls []run.RoutineOutputRecord
	recordErr   error
}

func (f *fakeOutputHook) WithFireContext(ctx context.Context, _, _ string) context.Context {
	return ctx
}

func (f *fakeOutputHook) RenderStandingAttachments(_ context.Context, _ string, _ []string) (run.StandingAttachments, error) {
	return f.standing, f.standingErr
}

func (f *fakeOutputHook) PrepareRoutineOutput(ctx context.Context, prep run.RoutineOutputPrepare) (run.RoutineOutputDecision, error) {
	f.prepCalls = append(f.prepCalls, prep)
	if f.prepFn != nil {
		return f.prepFn(ctx, prep)
	}
	return run.RoutineOutputDecision{
		Sentinel:       "none",
		CleanedSummary: prep.FinalReply,
	}, nil
}

func (f *fakeOutputHook) RecordRoutineOutput(_ context.Context, rec run.RoutineOutputRecord) error {
	f.recordCalls = append(f.recordCalls, rec)
	return f.recordErr
}

func TestOutputHookStandingErrorFailsFireAndNotFoundContinues(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	routine := fire.Routine{
		ID:          routineID1,
		AccountID:   acctAcme,
		BotID:       botAtlas,
		Name:        "brief",
		Instruction: "Run brief",
		Enabled:     true,
		Retry:       "none",
		Version:     1,
	}
	trigger := fire.Trigger{
		ID:        triggerID1,
		AccountID: acctAcme,
		RoutineID: routineID1,
		Kind:      fire.TriggerSchedule,
		Spec:      json.RawMessage(`{"cron":"0 9 * * *"}`),
	}
	models := registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "m1"}}

	// #22: ErrNotFound means no standing attachments; execution proceeds.
	loopExec := &stubLoopExecutor{}
	notFoundHook := &fakeOutputHook{standingErr: ports.ErrNotFound}
	execOK, err := run.NewExecutor(run.Config{
		Loop:       loopExec,
		OutputHook: notFoundHook,
	})
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	res, err := execOK.Execute(ctx, run.Request{
		FireID:         "fire_notfound",
		Routine:        routine,
		Trigger:        trigger,
		CreatingChatID: creatingChat1,
		BaseModels:     models,
	})
	if err != nil || res.Status != fire.StatusDone {
		t.Fatalf("ErrNotFound should allow fire to succeed: res=%+v err=%v", res, err)
	}
	if loopExec.CallCount() != 1 {
		t.Fatalf("expected loop to execute once, got %d", loopExec.CallCount())
	}
	// #23: With no reporter configured, RecordRoutineOutput receives empty OutputMessageID & DeliveredTo.
	if len(notFoundHook.recordCalls) != 1 {
		t.Fatalf("expected 1 RecordRoutineOutput call, got %d", len(notFoundHook.recordCalls))
	}
	if notFoundHook.recordCalls[0].OutputMessageID != "" || len(notFoundHook.recordCalls[0].DeliveredTo) != 0 {
		t.Errorf("no-reporter run must NOT record delivery: got %+v", notFoundHook.recordCalls[0])
	}

	// #22: Non-ErrNotFound error fails the fire and logs rtn.standing_attachments_failed.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	loopErrExec := &stubLoopExecutor{}
	storeErrHook := &fakeOutputHook{standingErr: errors.New("sqlite disk I/O error")}
	execFail, err := run.NewExecutor(run.Config{
		Loop:       loopErrExec,
		OutputHook: storeErrHook,
		Logger:     logger,
	})
	if err != nil {
		t.Fatalf("NewExecutor fail: %v", err)
	}
	failRes, failErr := execFail.Execute(ctx, run.Request{
		FireID:         "fire_storeerr",
		Routine:        routine,
		Trigger:        trigger,
		CreatingChatID: creatingChat1,
		BaseModels:     models,
	})
	if failErr == nil || failRes.Status != fire.StatusFailed {
		t.Fatalf("expected non-ErrNotFound standing attachment error to fail fire: res=%+v err=%v", failRes, failErr)
	}
	if loopErrExec.CallCount() != 0 {
		t.Errorf("loop must NOT run when standing attachment loading fails")
	}
	if !strings.Contains(logBuf.String(), "rtn.standing_attachments_failed") {
		t.Errorf("expected rtn.standing_attachments_failed log, got: %s", logBuf.String())
	}

	// #23: Reporter failure prevents RecordRoutineOutput from recording fabricated delivery.
	reportFailHook := &fakeOutputHook{}
	execReportFail, err := run.NewExecutor(run.Config{
		Loop: &stubLoopExecutor{handler: func(_ context.Context, r *loop.Run) (*loop.RunResult, error) {
			return &loop.RunResult{
				RunID:  r.ID,
				Status: loop.StatusDone,
				FinalMessage: &ports.Message{
					Role:   ports.RoleAssistant,
					Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Done with Bearer topsecret_token_9999"}},
				},
			}, nil
		}},
		Reporter: run.ChatReportFunc(func(_ context.Context, _ run.ChatReport) error {
			return errors.New("chat delivery failed")
		}),
		OutputHook: reportFailHook,
	})
	if err != nil {
		t.Fatalf("NewExecutor reportFail: %v", err)
	}
	rfRes, rfErr := execReportFail.Execute(ctx, run.Request{
		FireID:         "fire_reportfail",
		Routine:        routine,
		Trigger:        trigger,
		CreatingChatID: creatingChat1,
		BaseModels:     models,
	})
	if rfErr == nil || rfRes.Status != fire.StatusFailed || rfRes.ReportedToChat {
		t.Fatalf("expected failed fire on reporter error: res=%+v err=%v", rfRes, rfErr)
	}
	if len(reportFailHook.recordCalls) != 0 {
		t.Errorf("RecordRoutineOutput must NOT be called when ReportToChat fails; got %+v", reportFailHook.recordCalls)
	}
	// #19: Verify PrepareRoutineOutput received scrubbed FinalReply (Bearer redacted).
	if len(reportFailHook.prepCalls) != 1 || strings.Contains(reportFailHook.prepCalls[0].FinalReply, "topsecret_token_9999") {
		t.Errorf("PrepareRoutineOutput received unscrubbed secret: %+v", reportFailHook.prepCalls)
	}
}

func TestOutputHookStandingTaintPropagatesUntrustedBlock(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	var observedBlock ports.ContentBlock
	loopExec := &stubLoopExecutor{
		handler: func(_ context.Context, r *loop.Run) (*loop.RunResult, error) {
			for _, msg := range r.History {
				for _, blk := range msg.Blocks {
					if blk.Source == "attachment" {
						observedBlock = blk
					}
				}
			}
			return &loop.RunResult{
				RunID:        r.ID,
				Status:       loop.StatusDone,
				FinalMessage: &ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "ok"}}},
			}, nil
		},
	}
	hook := &fakeOutputHook{
		standing: run.StandingAttachments{
			Text:    "## Turn Attachments\nexternal file",
			Tainted: true,
		},
	}
	exec, err := run.NewExecutor(run.Config{
		Loop:       loopExec,
		OutputHook: hook,
	})
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}
	res, err := exec.Execute(ctx, run.Request{
		FireID: "fire_tainted",
		Routine: fire.Routine{
			ID:        routineID1,
			AccountID: acctAcme,
			BotID:     botAtlas,
			Name:      "tainted-routine",
			Enabled:   true,
			Version:   1,
		},
		Trigger:    fire.Trigger{ID: triggerID1, AccountID: acctAcme, RoutineID: routineID1, Kind: fire.TriggerSchedule},
		BaseModels: registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "m1"}},
	})
	if err != nil || res.Status != fire.StatusDone {
		t.Fatalf("Execute: res=%+v err=%v", res, err)
	}
	if !observedBlock.Untrusted || observedBlock.Source != "attachment" {
		t.Errorf("standing attachment block = %+v, want Untrusted=true Source=attachment", observedBlock)
	}
}

func TestOutputHookTrustedStandingAttachmentDoesNotTaintContext(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)

	runCase := func(t *testing.T, tainted bool) ([]ports.Message, ports.ContentBlock) {
		t.Helper()
		var capturedHistory []ports.Message
		var found ports.ContentBlock
		loopExec := &stubLoopExecutor{
			handler: func(_ context.Context, r *loop.Run) (*loop.RunResult, error) {
				capturedHistory = append([]ports.Message(nil), r.History...)
				for _, msg := range r.History {
					for _, blk := range msg.Blocks {
						if strings.Contains(blk.Text, "standing doc body") {
							found = blk
						}
					}
				}
				return &loop.RunResult{
					RunID:        r.ID,
					Status:       loop.StatusDone,
					FinalMessage: &ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "ok"}}},
				}, nil
			},
		}
		hook := &fakeOutputHook{
			standing: run.StandingAttachments{
				Text:    "## Turn Attachments\nstanding doc body",
				Tainted: tainted,
			},
		}
		exec, err := run.NewExecutor(run.Config{
			Loop:       loopExec,
			OutputHook: hook,
		})
		if err != nil {
			t.Fatalf("NewExecutor: %v", err)
		}
		res, err := exec.Execute(ctx, run.Request{
			FireID: "fire_standing_case",
			Routine: fire.Routine{
				ID:        routineID1,
				AccountID: acctAcme,
				BotID:     botAtlas,
				Name:      "standing-routine",
				Enabled:   true,
				Version:   1,
			},
			Trigger:    fire.Trigger{ID: triggerID1, AccountID: acctAcme, RoutineID: routineID1, Kind: fire.TriggerSchedule},
			BaseModels: registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "m1"}},
		})
		if err != nil || res.Status != fire.StatusDone {
			t.Fatalf("Execute(tainted=%v): res=%+v err=%v", tainted, res, err)
		}
		return capturedHistory, found
	}

	trustedHistory, trustedBlk := runCase(t, false)
	if trustedBlk.Untrusted || trustedBlk.Source != "owner" {
		t.Fatalf("trusted standing block = %+v, want Untrusted=false Source=owner", trustedBlk)
	}
	tcTrusted, err := contextasm.Assemble(ctx, contextasm.Input{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: creatingChat1,
		RunID:          "run_trusted_standing",
		Model:          "m1",
		History:        trustedHistory,
	})
	if err != nil {
		t.Fatalf("contextasm.Assemble(trusted): %v", err)
	}
	if tcTrusted.Tainted() {
		t.Fatalf("trusted standing attachment MUST NOT taint assembled routine context")
	}

	untrustedHistory, untrustedBlk := runCase(t, true)
	if !untrustedBlk.Untrusted || untrustedBlk.Source != "attachment" {
		t.Fatalf("untrusted standing block = %+v, want Untrusted=true Source=attachment", untrustedBlk)
	}
	tcUntrusted, err := contextasm.Assemble(ctx, contextasm.Input{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: creatingChat1,
		RunID:          "run_untrusted_standing",
		Model:          "m1",
		History:        untrustedHistory,
	})
	if err != nil {
		t.Fatalf("contextasm.Assemble(untrusted): %v", err)
	}
	if !tcUntrusted.Tainted() {
		t.Fatalf("untrusted standing attachment MUST taint assembled routine context")
	}
}
