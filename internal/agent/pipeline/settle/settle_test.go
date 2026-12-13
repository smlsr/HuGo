package settle_test

import (
	"context"
	"strings"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/settle"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/run"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type fixedLoopExecutor struct {
	reply   string
	lastRun *loop.Run
}

func (f *fixedLoopExecutor) Execute(_ context.Context, r *loop.Run) (*loop.RunResult, error) {
	cp := *r
	f.lastRun = &cp
	return &loop.RunResult{
		RunID:  r.ID,
		Status: loop.StatusDone,
		FinalMessage: &ports.Message{
			Role:   ports.RoleAssistant,
			Blocks: []ports.ContentBlock{ports.TextBlock(f.reply)},
		},
	}, nil
}

type recordingReporter struct {
	reports []run.ChatReport
}

func (r *recordingReporter) ReportToChat(_ context.Context, rep run.ChatReport) error {
	r.reports = append(r.reports, rep)
	return nil
}

type recordingRunStore struct {
	last fire.RoutineRun
}

func (s *recordingRunStore) Put(_ context.Context, row fire.RoutineRun) error {
	s.last = row
	return nil
}

// TestAC1_SilentSentinelSuppressesDelivery verifies AC1 (G6): a routine run
// whose model returns `[SILENT]` suppresses delivery to the creating chat,
// records `reply_sentinel = "silent"` on `routine_runs`, and increments OTel
// `hugo.run.sentinels` with ONLY `sentinel` and `origin` attributes (zero IDs).
func TestAC1_SilentSentinelSuppressesDelivery(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	clk := corefakes.NewFakeClock(now)
	loopExec := &fixedLoopExecutor{reply: "[SILENT]"}
	reporter := &recordingReporter{}
	runStore := &recordingRunStore{}

	exec, err := run.NewExecutor(run.Config{
		Loop:     loopExec,
		Runs:     runStore,
		Reporter: reporter,
		Clock:    clk,
		Telemetry: &telemetry.Providers{
			MeterProvider: mp,
		},
	})
	if err != nil {
		t.Fatalf("NewExecutor: %v", err)
	}

	ctx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	res, err := exec.Execute(ctx, run.Request{
		FireID: "fire_silent_01",
		Routine: fire.Routine{
			ID:          "01J0SEED000000000000RTN001",
			AccountID:   "01J0000000000000000000ACME",
			BotID:       "01J0SEED0000000000000B0T01",
			Name:        "morning-brief",
			Instruction: "Report only if new alerts arrived.",
			Enabled:     true,
		},
		Trigger: fire.Trigger{
			ID:        "01J0SEED000000000000TRG001",
			RoutineID: "01J0SEED000000000000RTN001",
			Kind:      fire.TriggerSchedule,
		},
		ScheduledAt:    now,
		CreatingChatID: "01J0CONV000000000000000001",
		BaseModels: registry.ModelRoles{
			Main: registry.ModelRef{Engine: "fake", Model: "fake-fast"},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != fire.StatusDone {
		t.Fatalf("status = %s, want done", res.Status)
	}
	if res.ReportedToChat || len(reporter.reports) != 0 {
		t.Fatalf("[SILENT] MUST suppress creating-chat delivery; ReportedToChat=%v reports=%d", res.ReportedToChat, len(reporter.reports))
	}
	if res.ReplySentinel != settle.SentinelSilent {
		t.Fatalf("res.ReplySentinel = %q, want silent", res.ReplySentinel)
	}
	if runStore.last.ReplySentinel != "silent" {
		t.Fatalf("persisted routine_runs.reply_sentinel = %q, want silent", runStore.last.ReplySentinel)
	}

	// Verify OTel hugo.run.sentinels carries ONLY sentinel & origin (zero IDs).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect: %v", err)
	}
	found := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricRunSentinels {
				continue
			}
			found = true
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if k != "sentinel" && k != "origin" {
						t.Errorf("forbidden metric attr %q on %s", k, m.Name)
					}
				}
			}
		}
	}
	if !found {
		t.Fatalf("metric %s not recorded", telemetry.MetricRunSentinels)
	}
}

// TestAC2_RoutineLateThreshold15Minutes verifies AC2 (G5): a routine started
// 20 minutes after due_at injects `routine.late`, whereas one started 5 minutes
// late does NOT.
func TestAC2_RoutineLateThreshold15Minutes(t *testing.T) {
	settler := settle.New(settle.Config{})
	due := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)

	// 5 minutes late (< 15m default threshold) -> NO routine.late.
	onTime, err := settler.FrameUnattended(context.Background(), collab.PromptScope{}, settle.UnattendedInput{
		RoutineName: "morning-brief",
		TriggerKind: "schedule",
		ScheduledAt: due,
		StartedAt:   due.Add(5 * time.Minute),
	})
	if err != nil {
		t.Fatalf("FrameUnattended 5m: %v", err)
	}
	if onTime.LateEmitted {
		t.Fatalf("routine.late should NOT be emitted at 5m delay")
	}
	for _, sl := range onTime.Slots {
		if sl.SlotID == "routine.late" {
			t.Fatalf("unexpected routine.late slot at 5m delay")
		}
	}

	// 20 minutes late (>= 15m default threshold) -> routine.late MUST be emitted.
	late, err := settler.FrameUnattended(context.Background(), collab.PromptScope{}, settle.UnattendedInput{
		RoutineName: "morning-brief",
		TriggerKind: "schedule",
		ScheduledAt: due,
		StartedAt:   due.Add(20 * time.Minute),
	})
	if err != nil {
		t.Fatalf("FrameUnattended 20m: %v", err)
	}
	if !late.LateEmitted || late.MinutesLate != 20 {
		t.Fatalf("expected LateEmitted=true MinutesLate=20, got %v / %d", late.LateEmitted, late.MinutesLate)
	}
	foundLate := false
	for _, sl := range late.Slots {
		if sl.SlotID == "routine.late" && strings.Contains(sl.Text, "20 minutes") {
			foundLate = true
		}
	}
	if !foundLate {
		t.Fatalf("routine.late slot missing 20-minute notice")
	}

	// Also verify NEEDS INPUT: and [RUN_FAILURE] sentinel parsing.
	ni := settle.ParseOutput("NEEDS INPUT: Approve budget increase to $500?")
	if ni.Sentinel != settle.SentinelNeedsInput || !ni.NeedsFollowup || ni.SuppressDelivery {
		t.Fatalf("NEEDS INPUT parse mismatch: %+v", ni)
	}
	rf := settle.ParseOutput("[RUN_FAILURE] Upstream CRM returned 503")
	if rf.Sentinel != settle.SentinelRunFailure || !rf.Failed {
		t.Fatalf("[RUN_FAILURE] parse mismatch: %+v", rf)
	}
}
