package pipeline_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/pipeline"
	"github.com/hugo-ai/hugo/internal/agent/pipeline/hydrate"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	memstore "github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/roster/channels"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type captureExecutor struct {
	mu   sync.Mutex
	runs []*loop.Run
}

func (c *captureExecutor) Execute(_ context.Context, run *loop.Run) (*loop.RunResult, error) {
	c.mu.Lock()
	cp := *run
	c.runs = append(c.runs, &cp)
	c.mu.Unlock()
	return &loop.RunResult{
		RunID:  run.ID,
		Status: loop.StatusDone,
		FinalMessage: &ports.Message{
			Role:   ports.RoleAssistant,
			Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "ok"}},
		},
	}, nil
}

type fakeKV struct{ entries []collab.KVEntry }

func (f fakeKV) Pinned(_ context.Context, _, _ string, _ int) (collab.KVPinned, error) {
	return collab.KVPinned{Entries: f.entries, SnapshotVersion: 1}, nil
}

func setupMemoryToolset(t *testing.T, accountID, botID, memContent string) (*memstore.FileStore, *memstore.Toolset, string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	dbPath := filepath.Join(t.TempDir(), "mem.sqlite")
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))

	m, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := m.Up(ctx); err != nil {
		_ = m.Close()
		t.Fatalf("migrate.Up: %v", err)
	}
	_ = m.Close()

	bs, err := bots.Open(ctx, bots.DialectSQLite, dbPath, bots.WithClock(clk))
	if err != nil {
		t.Fatalf("bots.Open: %v", err)
	}
	t.Cleanup(func() { _ = bs.Close() })

	if err := bs.Bots().Put(ctx, bots.Bot{
		ID:           botID,
		AccountID:    accountID,
		Name:         "Atlas",
		Instructions: "Be concise.",
		Models:       bots.JSON(`{"main":{"engine":"fake","model":"fake-fast"}}`),
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     true,
		Version:      1,
		CreatedAt:    clk.Now(),
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	dataDir := filepath.Join(t.TempDir(), "data")
	fs, err := memstore.New(memstore.Config{
		DataDir:      dataDir,
		MemoryFiles:  bs.MemoryFiles(),
		Journal:      bs.MemoryJournal(),
		Tx:           bs,
		MemorySwitch: memstore.NewBotRepoSwitchChecker(bs.Bots()),
		Clock:        clk,
	})
	if err != nil {
		t.Fatalf("memstore.New: %v", err)
	}

	if _, err := fs.Write(ctx, botID, memstore.PathMemoryIndex, memContent, 0, memstore.Actor{
		Kind: memstore.ActorPerson,
		ID:   "owner@acme.test",
	}); err != nil {
		t.Fatalf("fs.Write MEMORY.md: %v", err)
	}

	ts, err := memstore.NewToolset(memstore.ToolsetConfig{Store: fs})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	return fs, ts, ""
}

// TestAC1_ChatRunHydratesMemoryAndSkills proves AC1: a chat run with memory on
// and 2 enabled skills hydrates both MEMORY.md and skill summaries via the
// shared Hydrator.
func TestAC1_ChatRunHydratesMemoryAndSkills(t *testing.T) {
	const (
		accountID = "01J0000000000000000000ACME"
		botID     = "01J0SEED0000000000000B0T01"
	)
	_, ts, _ := setupMemoryToolset(t, accountID, botID, "# Atlas Memory\nAlways quote USD.\n")

	skills := hydrate.SkillsProviderFunc(func() []contextasm.SkillSummary {
		return []contextasm.SkillSummary{
			{Name: "export-leads", Description: "Export CRM leads"},
			{Name: "weekly-report", Description: "Build weekly report"},
		}
	})

	h := hydrate.New(hydrate.Config{
		Memory: ts,
		Skills: skills,
		KV:     fakeKV{entries: []collab.KVEntry{{Namespace: "bot", Key: "region", Value: []byte("us-east"), Version: 1}}},
	})

	run := &loop.Run{
		ID:             "01J0RUN0000000000000000001",
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: "01J0CONV000000000000000001",
		Origin:         "user",
	}
	snap, err := h.Hydrate(context.Background(), run, hydrate.Options{ConversationID: run.ConversationID})
	if err != nil {
		t.Fatalf("Hydrate: %v", err)
	}
	if !run.MemoryOn || !strings.Contains(run.Memory, "Always quote USD.") {
		t.Fatalf("expected MEMORY.md hydrated into chat run, got MemoryOn=%v Memory=%q", run.MemoryOn, run.Memory)
	}
	if len(run.Skills) != 2 {
		t.Fatalf("expected 2 skills hydrated, got %d", len(run.Skills))
	}
	if len(snap.KVPinned.Entries) != 1 || snap.KVPinned.Entries[0].Key != "region" {
		t.Fatalf("expected KV snapshot hydrated, got %+v", snap.KVPinned.Entries)
	}
}

// TestAC2_ChannelRunHydratesMemoryAndSkills proves AC2: a channel turn executed
// via LoopBotRunner hydrates MEMORY.md and skill summaries before loop.Execute.
func TestAC2_ChannelRunHydratesMemoryAndSkills(t *testing.T) {
	const (
		accountID = "01J0000000000000000000ACME"
		botID     = "01J0SEED0000000000000B0T01"
	)
	_, ts, _ := setupMemoryToolset(t, accountID, botID, "# Channel Memory\nEscalate P1 immediately.\n")

	skills := hydrate.SkillsProviderFunc(func() []contextasm.SkillSummary {
		return []contextasm.SkillSummary{
			{Name: "export-leads", Description: "Export CRM leads"},
			{Name: "triage-incident", Description: "Triage incident alerts"},
		}
	})

	exec := &captureExecutor{}
	runner := &channels.LoopBotRunner{
		Exec: exec,
		DefaultModels: registry.ModelRoles{
			Main: registry.ModelRef{Engine: "fake", Model: "fake-fast"},
		},
		Hydrator: hydrate.New(hydrate.Config{
			Memory: ts,
			Skills: skills,
		}),
	}

	_, err := runner.RunBotTurn(ports.WithAccount(context.Background(), accountID), channels.BotTurnInput{
		AccountID:      accountID,
		RunID:          "01J0RUN0000000000000000002",
		ConversationID: "01J0CONV000000000000000002",
		Channel: &channels.ChannelView{
			Channel: bots.Channel{ID: "01J0CHAN000000000000000001", Name: "ops"},
		},
		Bot: bots.Bot{
			ID:           botID,
			AccountID:    accountID,
			Name:         "Atlas",
			Instructions: "Be helpful.",
			MemoryOn:     true,
		},
		Origin: "user",
	})
	if err != nil {
		t.Fatalf("RunBotTurn: %v", err)
	}
	if len(exec.runs) != 1 {
		t.Fatalf("expected 1 executed run, got %d", len(exec.runs))
	}
	got := exec.runs[0]
	if !got.MemoryOn || !strings.Contains(got.Memory, "Escalate P1 immediately.") {
		t.Fatalf("channel run missing hydrated MEMORY.md: MemoryOn=%v Memory=%q", got.MemoryOn, got.Memory)
	}
	if len(got.Skills) != 2 {
		t.Fatalf("channel run missing hydrated skills: got %d", len(got.Skills))
	}
}

// TestAC3_MemorySnapshotFrozenUntilCompaction proves AC3 (G11): editing
// MEMORY.md mid-run does NOT alter the run's frozen snapshot on subsequent
// Hydrate calls until RefreshAfterCompaction runs at Stage 6 (`compact`).
func TestAC3_MemorySnapshotFrozenUntilCompaction(t *testing.T) {
	const (
		accountID = "01J0000000000000000000ACME"
		botID     = "01J0SEED0000000000000B0T01"
	)
	fs, ts, _ := setupMemoryToolset(t, accountID, botID, "Version 1 frozen rule.")
	h := hydrate.New(hydrate.Config{Memory: ts})

	run := &loop.Run{
		ID:        "01J0RUN0000000000000000003",
		AccountID: accountID,
		BotID:     botID,
	}
	snap1, err := h.Hydrate(context.Background(), run, hydrate.Options{})
	if err != nil {
		t.Fatalf("initial Hydrate: %v", err)
	}
	if snap1.Generation != 1 || !strings.Contains(run.Memory, "Version 1 frozen rule.") {
		t.Fatalf("unexpected initial snapshot: %+v", snap1)
	}

	// Mutate MEMORY.md mid-run.
	if _, err := fs.Write(ports.WithAccount(context.Background(), accountID), botID, memstore.PathMemoryIndex, "Version 2 post-compaction rule.", 1, memstore.Actor{
		Kind: memstore.ActorPerson,
		ID:   "owner@acme.test",
	}); err != nil {
		t.Fatalf("overwrite MEMORY.md: %v", err)
	}

	// Next Hydrate for the same run MUST return the frozen V1 snapshot.
	runTurn2 := &loop.Run{ID: run.ID, AccountID: accountID, BotID: botID}
	snap2, err := h.Hydrate(context.Background(), runTurn2, hydrate.Options{})
	if err != nil {
		t.Fatalf("second Hydrate: %v", err)
	}
	if snap2.Generation != 1 || !strings.Contains(runTurn2.Memory, "Version 1 frozen rule.") {
		t.Fatalf("memory snapshot changed before compaction! got gen=%d mem=%q", snap2.Generation, runTurn2.Memory)
	}

	// Stage 6 compact explicitly refreshes the frozen snapshot.
	snap3, err := h.RefreshAfterCompaction(context.Background(), runTurn2, hydrate.Options{})
	if err != nil {
		t.Fatalf("RefreshAfterCompaction: %v", err)
	}
	if snap3.Generation != 2 || !strings.Contains(runTurn2.Memory, "Version 2 post-compaction rule.") {
		t.Fatalf("expected refreshed V2 snapshot after compaction, got gen=%d mem=%q", snap3.Generation, runTurn2.Memory)
	}
}

// TestAC4_PipelineStageEventsAndOTelNoIDs proves AC4: every stage emits
// pipeline.stage.started and pipeline.stage.finished in canonical order, and
// OTel hugo.pipeline.stage.duration records ONLY stage and outcome (zero IDs).
func TestAC4_PipelineStageEventsAndOTelNoIDs(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	var events []pipeline.StageEvent
	runner := pipeline.NewRunner(pipeline.Config{
		Clock: clk,
		Telemetry: &telemetry.Providers{
			MeterProvider: mp,
		},
		Sink: pipeline.EventSinkFunc(func(_ context.Context, ev pipeline.StageEvent) {
			events = append(events, ev)
		}),
	})

	for _, st := range []pipeline.Stage{
		pipeline.StageAdmit,
		pipeline.StageHydrate,
		pipeline.StageAssemble,
		pipeline.StageAct,
		pipeline.StageSettle,
		pipeline.StageDeliver,
	} {
		stage := st
		runner.Register(stage, func(_ context.Context, _ *pipeline.State) (pipeline.StageResult, error) {
			clk.Advance(5 * time.Millisecond)
			return pipeline.StageResult{Outcome: pipeline.OutcomeOK, SlotCount: 2}, nil
		})
	}

	state := &pipeline.State{
		RunID:     "01J0RUN0000000000000000004",
		AccountID: "01J0000000000000000000ACME",
		BotID:     "01J0SEED0000000000000B0T01",
	}
	if err := runner.Execute(context.Background(), state); err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// All 10 stages emit started + finished = 20 events in exact canonical order.
	if len(events) != 20 {
		t.Fatalf("events count = %d, want 20", len(events))
	}
	if len(state.Traces) != 10 {
		t.Fatalf("traces count = %d, want 10", len(state.Traces))
	}
	for i, stage := range pipeline.AllStages {
		startEv := events[2*i]
		finEv := events[2*i+1]
		if startEv.Type != pipeline.EventStageStarted || startEv.Stage != stage {
			t.Fatalf("event %d = %+v, want started for %s", 2*i, startEv, stage)
		}
		if finEv.Type != pipeline.EventStageFinished || finEv.Stage != stage {
			t.Fatalf("event %d = %+v, want finished for %s", 2*i+1, finEv, stage)
		}
	}

	// Inspect every OTel metric data point: strictly ONLY stage and outcome (zero IDs).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		t.Fatalf("Collect metrics: %v", err)
	}
	foundMetric := false
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != telemetry.MetricPipelineStageDuration {
				continue
			}
			foundMetric = true
			hist, ok := m.Data.(metricdata.Histogram[float64])
			if !ok {
				t.Fatalf("unexpected metric data type %T", m.Data)
			}
			if len(hist.DataPoints) == 0 {
				t.Fatalf("expected non-empty histogram data points")
			}
			for _, dp := range hist.DataPoints {
				for _, kv := range dp.Attributes.ToSlice() {
					k := string(kv.Key)
					if k != "stage" && k != "outcome" {
						t.Errorf("forbidden attribute %q=%q on %s (no IDs allowed on metrics)", k, kv.Value.Emit(), m.Name)
					}
				}
			}
		}
	}
	if !foundMetric {
		t.Fatalf("metric %s not recorded", telemetry.MetricPipelineStageDuration)
	}
}

type blockingMemoryApplier struct {
	mu      sync.Mutex
	calls   int
	entered chan struct{}
	release chan struct{}
}

func (b *blockingMemoryApplier) ApplyToRun(_ context.Context, _ *loop.ToolRegistry, run *loop.Run) error {
	b.mu.Lock()
	b.calls++
	n := b.calls
	b.mu.Unlock()
	if n == 1 {
		close(b.entered)
		<-b.release
		run.Memory = "winner-snapshot-v1"
	} else {
		run.Memory = "loser-snapshot-v2"
	}
	return nil
}

func TestHydrateConcurrentDoesNotClobber(t *testing.T) {
	applier := &blockingMemoryApplier{
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
	h := hydrate.New(hydrate.Config{Memory: applier})

	const runID = "01J0RUN000000000000CONC001"
	run1 := &loop.Run{ID: runID, AccountID: "acct-1", BotID: "bot-1"}
	run2 := &loop.Run{ID: runID, AccountID: "acct-1", BotID: "bot-1"}

	var wg sync.WaitGroup
	var snap1, snap2 hydrate.FrozenSnapshot
	var err1, err2 error

	wg.Add(1)
	go func() {
		defer wg.Done()
		snap1, err1 = h.Hydrate(context.Background(), run1, hydrate.Options{})
	}()

	// Wait until goroutine 1 is inside loadFresh, then run goroutine 2 to completion first.
	<-applier.entered
	snap2, err2 = h.Hydrate(context.Background(), run2, hydrate.Options{})
	if err2 != nil {
		t.Fatalf("Hydrate #2: %v", err2)
	}
	// Release goroutine 1; it MUST adopt goroutine 2's frozen snapshot and never overwrite it.
	close(applier.release)
	wg.Wait()
	if err1 != nil {
		t.Fatalf("Hydrate #1: %v", err1)
	}

	if snap1.Memory != snap2.Memory || run1.Memory != run2.Memory {
		t.Fatalf("concurrent hydrate diverged: snap1=%q run1=%q vs snap2=%q run2=%q",
			snap1.Memory, run1.Memory, snap2.Memory, run2.Memory)
	}
	if snap1.Memory != "loser-snapshot-v2" {
		t.Fatalf("first writer did not win: got %q, want loser-snapshot-v2", snap1.Memory)
	}

	// Verify monotonic generation on RefreshAfterCompaction.
	ref1, err := h.RefreshAfterCompaction(context.Background(), run1, hydrate.Options{})
	if err != nil {
		t.Fatalf("RefreshAfterCompaction #1: %v", err)
	}
	ref2, err := h.RefreshAfterCompaction(context.Background(), run1, hydrate.Options{})
	if err != nil {
		t.Fatalf("RefreshAfterCompaction #2: %v", err)
	}
	if ref1.Generation != 2 || ref2.Generation != 3 {
		t.Fatalf("generations = %d, %d; want strictly monotonic 2, 3", ref1.Generation, ref2.Generation)
	}
	h.Release(runID)
}
