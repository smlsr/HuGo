// Tests for MEM-STORE (Memory files, journal, undo and the memory tools).
package store_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/memory/store"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

// --- Test fixtures and fakes ---

type stubEventSink struct {
	mu     sync.Mutex
	events []eventlog.AppendRequest
}

func (s *stubEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, req)
	return gen.EventEnvelope{Seq: int64(len(s.events)), BotID: req.BotID}, nil
}

func openTestEventLog(t *testing.T, clk ports.Clock) *eventlog.Log {
	t.Helper()
	st, err := app.OpenSQLiteStore(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("app.OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	lg, err := eventlog.New(context.Background(), st.DB(), eventlog.Config{
		DeviceID: "dev-mem-test",
		Clock:    clk,
		Logger:   slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

func newFakeDriverRegistry(t *testing.T, drv ports.Driver) *registry.Registry {
	t.Helper()
	reg := registry.New()
	if err := reg.RegisterDriver("fake", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}
	return reg
}

func fakeModels() registry.ModelRoles {
	return registry.ModelRoles{
		Main: registry.ModelRef{Engine: "fake", Model: "fake-fast"},
	}
}

func userMsg(text string) ports.Message {
	return ports.Message{
		Role:   ports.RoleUser,
		Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: text}},
	}
}

func (s *stubEventSink) snapshot() []eventlog.AppendRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]eventlog.AppendRequest, len(s.events))
	copy(out, s.events)
	return out
}

type stubPolicy struct {
	fn func(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error)
}

func (p stubPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return p.fn(ctx, req)
}

type stubApprovals struct {
	mu      sync.Mutex
	calls   []ports.ApprovalRequest
	outcome ports.ApprovalAnswer
	err     error
}

func (a *stubApprovals) Await(_ context.Context, req ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, req)
	if a.err != nil {
		return ports.ApprovalAnswer{}, a.err
	}
	return a.outcome, nil
}

func (a *stubApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

func (a *stubApprovals) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.calls)
}

type stubTaintChecker struct {
	tainted bool
}

func (t stubTaintChecker) Tainted(context.Context, string) (bool, error) { return t.tainted, nil }

func newSQLiteStore(t *testing.T, accountID, botID string, memoryOn bool, extra func(*store.Config)) (*store.FileStore, *bots.Store, *corefakes.FakeClock, string) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "mem.sqlite")
	clk := corefakes.NewFakeClock(time.Date(2026, 4, 15, 10, 0, 0, 0, time.UTC))

	ctx := ports.WithAccount(context.Background(), accountID)
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.Up: %v", err)
	}
	_ = runner.Close()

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
		Models:       bots.JSON(`{"default":"claude-sonnet-4-6"}`),
		Placement:    "cloud",
		ApprovalMode: "ask",
		MemoryOn:     memoryOn,
		Version:      1,
		CreatedAt:    clk.Now(),
	}); err != nil {
		t.Fatalf("seed bot: %v", err)
	}

	dataDir := filepath.Join(t.TempDir(), "data")
	cfg := store.Config{
		DataDir:      dataDir,
		MemoryFiles:  bs.MemoryFiles(),
		Journal:      bs.MemoryJournal(),
		Tx:           bs,
		MemorySwitch: store.NewBotRepoSwitchChecker(bs.Bots()),
		Clock:        clk,
		Telemetry:    &telemetry.Providers{Logger: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))},
	}
	if extra != nil {
		extra(&cfg)
	}
	fs, err := store.New(cfg)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	return fs, bs, clk, dataDir
}

// --- AC-1: Optimistic concurrency conflict returns current content and overwrites nothing ---

func TestAC1_WriteConflictReturnsCurrentContentWithoutOverwriting(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	t.Run("sqlite_and_disk", func(t *testing.T) {
		st, _, _, dataDir := newSQLiteStore(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		actor := store.Actor{Kind: store.ActorBot, ID: botID, RunID: "run_ac1"}
		var rev int64
		var err error
		for i := 1; i <= 4; i++ {
			content := fmt.Sprintf("# Memory rev %d\n- fact %d\n", i, i)
			rev, err = st.Write(ctx, botID, store.PathMemoryIndex, content, int64(i-1), actor)
			if err != nil {
				t.Fatalf("write rev %d: %v", i, err)
			}
			if rev != int64(i) {
				t.Fatalf("expected rev %d, got %d", i, rev)
			}
		}

		expectedRev4 := "# Memory rev 4\n- fact 4\n"

		// Attempt stale write at baseRev 3 while current rev is 4.
		gotRev, err := st.Write(ctx, botID, store.PathMemoryIndex, "# Stale overwrite\n", 3, actor)
		if gotRev != 0 {
			t.Fatalf("expected rev 0 on conflict, got %d", gotRev)
		}
		if !errors.Is(err, store.ErrConflict) {
			t.Fatalf("expected ErrConflict, got %v", err)
		}
		if !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ports.ErrConflict unwrap, got %v", err)
		}
		var conflict *store.ConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("expected *ConflictError, got %T (%v)", err, err)
		}
		if conflict.BaseRev != 3 || conflict.CurrentRev != 4 {
			t.Fatalf("unexpected conflict revisions: base=%d current=%d", conflict.BaseRev, conflict.CurrentRev)
		}
		if conflict.CurrentContent != expectedRev4 {
			t.Fatalf("CurrentContent = %q, want %q", conflict.CurrentContent, expectedRev4)
		}
		if strings.Contains(conflict.Error(), "fact 4") {
			t.Fatalf("ConflictError.Error() must not leak file content: %q", conflict.Error())
		}

		// Verify DB, ReadFile, disk mirror, and journal remain completely untouched.
		f, err := st.ReadFile(ctx, botID, store.PathMemoryIndex)
		if err != nil {
			t.Fatalf("ReadFile after conflict: %v", err)
		}
		if f.Rev != 4 || f.Content != expectedRev4 {
			t.Fatalf("file mutated on conflict: rev=%d content=%q", f.Rev, f.Content)
		}
		diskBytes, err := os.ReadFile(filepath.Join(dataDir, "bots", botID, store.PathMemoryIndex))
		if err != nil {
			t.Fatalf("read disk mirror: %v", err)
		}
		if string(diskBytes) != expectedRev4 {
			t.Fatalf("disk mirror mutated on conflict: %q", string(diskBytes))
		}
		journal, err := st.ListJournal(ctx, botID, store.PathMemoryIndex, 20)
		if err != nil {
			t.Fatalf("ListJournal: %v", err)
		}
		if len(journal) != 4 {
			t.Fatalf("expected 4 journal entries (conflict must not append), got %d", len(journal))
		}

		// Verify memory_write tool returns structured conflict payload with current content.
		ts, err := store.NewToolset(store.ToolsetConfig{Store: st})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}
		reg := loop.NewToolRegistry()
		if _, err := ts.RegisterForBot(ctx, reg, botID); err != nil {
			t.Fatalf("RegisterForBot: %v", err)
		}
		regTool, ok := reg.Lookup(store.ToolMemoryWrite)
		if !ok {
			t.Fatal("memory_write not registered")
		}
		args, _ := json.Marshal(map[string]any{
			"path":     store.PathMemoryIndex,
			"content":  "# Tool stale write\n",
			"base_rev": 3,
		})
		res, err := regTool.Handler(ctx, loop.ToolContext{
			AccountID: accountID,
			BotID:     botID,
			RunID:     "run_ac1_tool",
			Call:      ports.ToolCall{ID: "tc_1", Name: store.ToolMemoryWrite, Arguments: args},
		})
		if !errors.Is(err, store.ErrConflict) {
			t.Fatalf("expected tool ErrConflict, got %v", err)
		}
		var payload struct {
			Error          string `json:"error"`
			BaseRev        int64  `json:"base_rev"`
			CurrentRev     int64  `json:"current_rev"`
			CurrentContent string `json:"current_content"`
		}
		if uerr := json.Unmarshal([]byte(res.Content), &payload); uerr != nil {
			t.Fatalf("unmarshal conflict payload %q: %v", res.Content, uerr)
		}
		if payload.Error != "conflict" || payload.BaseRev != 3 || payload.CurrentRev != 4 || payload.CurrentContent != expectedRev4 {
			t.Fatalf("unexpected tool conflict payload: %+v", payload)
		}
	})

	t.Run("standalone_in_memory_and_disk", func(t *testing.T) {
		dataDir := filepath.Join(t.TempDir(), "memdata")
		st, err := store.New(store.Config{
			DataDir:          dataDir,
			DefaultAccountID: accountID,
		})
		if err != nil {
			t.Fatalf("store.New: %v", err)
		}
		ctx := ports.WithAccount(context.Background(), accountID)
		actor := store.Actor{Kind: store.ActorPerson, ID: "owner@acme.test"}
		for i := 1; i <= 4; i++ {
			if _, err := st.Write(ctx, botID, "memory/projects.md", fmt.Sprintf("v%d", i), int64(i-1), actor); err != nil {
				t.Fatalf("write v%d: %v", i, err)
			}
		}
		_, err = st.Write(ctx, botID, "memory/projects.md", "stale", 3, actor)
		var ce *store.ConflictError
		if !errors.As(err, &ce) {
			t.Fatalf("expected *ConflictError, got %v", err)
		}
		if ce.CurrentRev != 4 || ce.CurrentContent != "v4" {
			t.Fatalf("got rev=%d content=%q, want rev=4 content=v4", ce.CurrentRev, ce.CurrentContent)
		}
		got, err := st.Read(ctx, botID, "memory/projects.md")
		if err != nil || got != "v4" {
			t.Fatalf("Read after conflict = (%q, %v), want (v4, nil)", got, err)
		}
	})
}

// --- AC-2: Memory switch off skips MEMORY.md load and hides memory tools ---

func TestAC2_MemorySwitchOffSkipsLoadAndHidesTools(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	// Start with MemoryOn=true to seed SOUL.md, MEMORY.md, and shared/MEMORY.md.
	st, bs, clk, dataDir := newSQLiteStore(t, accountID, botID, true, nil)
	ctx := ports.WithAccount(context.Background(), accountID)

	person := store.Actor{Kind: store.ActorPerson, ID: "owner@acme.test"}
	if _, err := st.Write(ctx, botID, store.PathSoul, "You are Atlas, a concise assistant.", 0, person); err != nil {
		t.Fatalf("write SOUL.md: %v", err)
	}
	if _, err := st.Write(ctx, botID, store.PathMemoryIndex, "SECRET_MEMORY_SENTINEL: user prefers Go", 0, person); err != nil {
		t.Fatalf("write MEMORY.md: %v", err)
	}
	if _, err := st.Write(ctx, botID, store.PathSharedMemory, "SHARED_MEMORY_SENTINEL: acme team rules", 0, person); err != nil {
		t.Fatalf("write shared/MEMORY.md: %v", err)
	}

	// Flip memory_on=false on the bot record (files remain on disk and in DB).
	botRow, err := bs.Bots().Get(ctx, botID)
	if err != nil {
		t.Fatalf("get bot: %v", err)
	}
	botRow.MemoryOn = false
	botRow.Version++
	if err := bs.Bots().Put(ctx, botRow); err != nil {
		t.Fatalf("update bot memory_on=false: %v", err)
	}

	// 1. Store.Index and SharedIndex return empty without deleting files.
	idx, err := st.Index(ctx, botID)
	if err != nil || idx != "" {
		t.Fatalf("Index with MemoryOn=false = (%q, %v), want (\"\", nil)", idx, err)
	}
	sidx, err := st.SharedIndex(ctx, botID)
	if err != nil || sidx != "" {
		t.Fatalf("SharedIndex with MemoryOn=false = (%q, %v), want (\"\", nil)", sidx, err)
	}
	hits, err := st.Search(ctx, botID, "SENTINEL", 10)
	if err != nil || len(hits) != 0 {
		t.Fatalf("Search with MemoryOn=false = (%+v, %v), want empty", hits, err)
	}
	// Verify MEMORY.md was NOT deleted from disk.
	if _, statErr := os.Stat(filepath.Join(dataDir, "bots", botID, store.PathMemoryIndex)); statErr != nil {
		t.Fatalf("MEMORY.md must stay on disk when switch is off: %v", statErr)
	}

	// 2. LoadForRun loads SOUL.md only and marks memory tools hidden.
	rm, err := st.LoadForRun(ctx, botID)
	if err != nil {
		t.Fatalf("LoadForRun: %v", err)
	}
	if rm.MemoryOn || !rm.MemoryToolsHidden {
		t.Fatalf("expected MemoryOn=false and MemoryToolsHidden=true, got %+v", rm)
	}
	if !strings.Contains(rm.Soul, "Atlas") {
		t.Fatalf("SOUL.md should still be loaded: %q", rm.Soul)
	}
	if rm.Memory != "" || rm.SharedMemory != "" {
		t.Fatalf("MEMORY.md and shared/MEMORY.md must not be loaded when off: %+v", rm)
	}

	// 3. Writes to MEMORY.md fail with ErrMemoryDisabled (while person editing SOUL.md still succeeds).
	if _, err := st.Write(ctx, botID, store.PathMemoryIndex, "blocked", 1, store.Actor{Kind: store.ActorBot, ID: botID}); !errors.Is(err, store.ErrMemoryDisabled) {
		t.Fatalf("expected ErrMemoryDisabled on bot write, got %v", err)
	}
	if _, err := st.Write(ctx, botID, store.PathSoul, "You are Atlas v2.", 1, person); err != nil {
		t.Fatalf("person editing SOUL.md should still succeed when MemoryOn=false: %v", err)
	}

	// 4. End-to-end with loop.Runner: pre-register memory tools, call ApplyToRun, and verify
	//    the model request neither loads MEMORY.md nor exposes memory_read/memory_write.
	ts, err := store.NewToolset(store.ToolsetConfig{Store: st})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}
	reg := loop.NewToolRegistry()
	if err := ts.Register(reg); err != nil {
		t.Fatalf("Register: %v", err)
	}
	// Pre-populate stale values on Run to prove ApplyToRun clears them when off.
	run := loop.Run{
		ID:             "run_ac2",
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: "conv_ac2",
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Models:         fakeModels(),
		MemoryOn:       true,
		Memory:         "SHOULD_BE_CLEARED",
		SharedMemory:   "SHOULD_BE_CLEARED",
		History:        []ports.Message{userMsg("hello")},
	}
	if err := ts.ApplyToRun(ctx, reg, &run); err != nil {
		t.Fatalf("ApplyToRun: %v", err)
	}
	if _, ok := reg.Lookup(store.ToolMemoryRead); ok {
		t.Fatal("memory_read must be hidden from ToolRegistry when MemoryOn=false")
	}
	if _, ok := reg.Lookup(store.ToolMemoryWrite); ok {
		t.Fatal("memory_write must be hidden from ToolRegistry when MemoryOn=false")
	}

	fe := enginefake.New(
		enginefake.WithCatalog(&enginefake.Catalog{
			Models:  []ports.ModelInfo{{ID: "fake-fast", DisplayName: "Fake Fast", ToolCalls: true}},
			Scripts: []enginefake.Script{{Name: "hello", Text: "hi there"}},
		}),
		enginefake.WithScript("hello"),
	)
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:   openTestEventLog(t, clk),
		Registry: newFakeDriverRegistry(t, fe),
		Tools:    reg,
		Policy:   ports.AllowAllPolicy{},
		Audit:    loop.NewMemoryAuditRecorder(),
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}
	res, err := runner.Execute(ctx, &run)
	if err != nil {
		t.Fatalf("runner.Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("expected done run, got %s", res.Status)
	}
	reqs := fe.Requests()
	if len(reqs) != 1 {
		t.Fatalf("expected 1 model turn, got %d", len(reqs))
	}
	var sysBuf strings.Builder
	for _, b := range reqs[0].System {
		sysBuf.WriteString(b.Text)
		sysBuf.WriteByte('\n')
	}
	systemText := sysBuf.String()
	if strings.Contains(systemText, "SECRET_MEMORY_SENTINEL") || strings.Contains(systemText, "SHARED_MEMORY_SENTINEL") || strings.Contains(systemText, "SHOULD_BE_CLEARED") {
		t.Fatalf("MEMORY.md leaked into system prompt when MemoryOn=false: %s", systemText)
	}
	if !strings.Contains(systemText, "You are Atlas v2.") {
		t.Fatalf("SOUL.md missing from system prompt: %s", systemText)
	}
	for _, spec := range reqs[0].Tools {
		if spec.Name == store.ToolMemoryRead || spec.Name == store.ToolMemoryWrite {
			t.Fatalf("memory tool %q exposed to model when MemoryOn=false", spec.Name)
		}
	}
}

// --- AC-3: Full layout, undo, 4KB cap, os.OpenRoot confinement, secret scrubbing, taint policy, KnowledgeBridge, and concurrency ---

func TestAC3_LayoutJournalUndoAndLimits(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	sink := &stubEventSink{}
	bus := corefakes.NewMemoryBus(nil)
	sub, err := bus.Subscribe(context.Background(), "memory.changed."+botID)
	if err != nil {
		t.Fatalf("bus subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()
	var busPayloads [][]byte
	var busMu sync.Mutex
	busDone := make(chan struct{})
	go func() {
		defer close(busDone)
		for msg := range sub.Messages() {
			busMu.Lock()
			busPayloads = append(busPayloads, append([]byte(nil), msg.Payload...))
			busMu.Unlock()
		}
	}()

	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	var logBuf bytes.Buffer
	st, _, clk, dataDir := newSQLiteStore(t, accountID, botID, true, func(cfg *store.Config) {
		cfg.Events = sink
		cfg.Bus = bus
		cfg.Telemetry = &telemetry.Providers{
			TracerProvider: tp,
			Logger:         slog.New(slog.NewJSONHandler(&logBuf, nil)),
		}
	})
	ctx := ports.WithAccount(context.Background(), accountID)
	actor := store.Actor{Kind: store.ActorBot, ID: botID, RunID: "run_layout"}

	// 1. Write all supported Markdown memory paths.
	topicPath, err := store.TopicPath("projects/hugo")
	if err != nil {
		t.Fatalf("TopicPath: %v", err)
	}
	dailyPath := store.DailyLogPath(clk.Now())
	audiencePath, err := store.AudiencePath("person_42")
	if err != nil {
		t.Fatalf("AudiencePath: %v", err)
	}

	paths := []struct {
		path    string
		content string
		actor   store.Actor
	}{
		{store.PathSoul, "# Soul\nBe helpful.", store.Actor{Kind: store.ActorPerson, ID: "owner@acme.test"}},
		{store.PathMemoryIndex, "# Memory\n- Atlas remembers Q2 roadmap.", actor},
		{topicPath, "# Hugo\n- Go 1.26.12 and Chi.", actor},
		{store.PathArchive, "# Archive\n- Old decision.", actor},
		{dailyPath, "# 2026-04-15\n- Shipped MEM-STORE.", actor},
		{audiencePath, "# Person 42\n- Prefers concise summaries.", actor},
		{store.PathSharedMemory, "# Shared\n- Company coding standards.", store.Actor{Kind: store.ActorPerson, ID: "owner@acme.test"}},
	}
	for _, tc := range paths {
		rev, werr := st.Write(ctx, botID, tc.path, tc.content, 0, tc.actor)
		if werr != nil {
			t.Fatalf("write %s: %v", tc.path, werr)
		}
		if rev != 1 {
			t.Fatalf("write %s rev=%d, want 1", tc.path, rev)
		}
	}

	// Verify Search finds both bot and shared files.
	hits, err := st.Search(ctx, botID, "roadmap", 10)
	if err != nil || len(hits) != 1 || hits[0].Path != store.PathMemoryIndex {
		t.Fatalf("Search roadmap = (%+v, %v)", hits, err)
	}
	sharedHits, err := st.Search(ctx, botID, "standards", 10)
	if err != nil || len(sharedHits) != 1 || sharedHits[0].Path != store.PathSharedMemory {
		t.Fatalf("Search shared = (%+v, %v)", sharedHits, err)
	}

	// 2. Update a topic file then Undo it (restores previous content at rev+1).
	if rev, err := st.Write(ctx, botID, topicPath, "# Hugo\n- Bad edit", 1, actor); err != nil || rev != 2 {
		t.Fatalf("update topic: rev=%d err=%v", rev, err)
	}
	journal, err := st.ListJournal(ctx, botID, topicPath, 10)
	if err != nil || len(journal) != 2 {
		t.Fatalf("ListJournal topic: len=%d err=%v", len(journal), err)
	}
	// journal[0] is the newest entry (rev 1 -> rev 2).
	if journal[0].Before == nil || *journal[0].Before != "# Hugo\n- Go 1.26.12 and Chi." {
		t.Fatalf("unexpected journal[0].Before: %+v", journal[0])
	}
	if err := st.Undo(ctx, botID, journal[0].ID); err != nil {
		t.Fatalf("Undo update: %v", err)
	}
	f, err := st.ReadFile(ctx, botID, topicPath)
	if err != nil {
		t.Fatalf("ReadFile after undo: %v", err)
	}
	if f.Rev != 3 || f.Content != "# Hugo\n- Go 1.26.12 and Chi." {
		t.Fatalf("after undo update: rev=%d content=%q", f.Rev, f.Content)
	}

	// 3. Undo a file creation (Before == nil removes file from DB and disk).
	archiveJournal, err := st.ListJournal(ctx, botID, store.PathArchive, 10)
	if err != nil || len(archiveJournal) != 1 || archiveJournal[0].Before != nil {
		t.Fatalf("archive journal: %+v err=%v", archiveJournal, err)
	}
	if err := st.Undo(ctx, botID, archiveJournal[0].ID); err != nil {
		t.Fatalf("Undo creation: %v", err)
	}
	if _, err := st.Read(ctx, botID, store.PathArchive); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after undoing creation, got %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dataDir, "bots", botID, store.PathArchive)); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected archive removed from disk, statErr=%v", statErr)
	}

	// 4. Cross-tenant Undo must be denied as ErrNotFound.
	otherCtx := ports.WithAccount(context.Background(), "acct_other")
	if err := st.Undo(otherCtx, botID, journal[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("cross-tenant Undo expected ErrNotFound, got %v", err)
	}

	// 5. 4 KB cap on MEMORY.md index with multi-byte UTF-8 safety.
	var big strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&big, "- line %03d: résumé café naïve — 日本語データ\n", i)
	}
	if _, err := st.Write(ctx, botID, store.PathMemoryIndex, big.String(), 1, actor); err != nil {
		t.Fatalf("write oversized MEMORY.md: %v", err)
	}
	idx, err := st.Index(ctx, botID)
	if err != nil {
		t.Fatalf("Index oversized: %v", err)
	}
	if len(idx) > store.DefaultIndexLimitBytes {
		t.Fatalf("Index len %d exceeds default limit %d", len(idx), store.DefaultIndexLimitBytes)
	}
	if !utf8.ValidString(idx) {
		t.Fatal("truncated Index is not valid UTF-8")
	}

	// 6. Verify MemoryChangedEvent emitted on event sink and bus, spans recorded, and logs emit mem.mem_store without content.
	evts := sink.snapshot()
	if len(evts) == 0 {
		t.Fatal("expected MemoryChangedEvent entries in EventSink")
	}
	if _, ok := evts[0].Event.(gen.MemoryChangedEvent); !ok {
		t.Fatalf("expected gen.MemoryChangedEvent, got %T", evts[0].Event)
	}
	_ = sub.Unsubscribe()
	<-busDone
	busMu.Lock()
	busCount := len(busPayloads)
	busMu.Unlock()
	if busCount == 0 {
		t.Fatal("expected bus publications on memory.changed.<botID>")
	}
	if len(exporter.GetSpans()) == 0 {
		t.Fatal("expected OTel spans recorded")
	}
	logs := logBuf.String()
	if !strings.Contains(logs, store.EventMemStore) {
		t.Fatalf("expected %q log event, got: %s", store.EventMemStore, logs)
	}
	if strings.Contains(logs, "Q2 roadmap") || strings.Contains(logs, "Bad edit") {
		t.Fatalf("mem.mem_store logs must never include file content: %s", logs)
	}
}

func TestAC3_OpenRootConfinementAndPathValidation(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	dataDir := filepath.Join(t.TempDir(), "data")
	st, err := store.New(store.Config{
		DataDir:          dataDir,
		DefaultAccountID: accountID,
	})
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	ctx := ports.WithAccount(context.Background(), accountID)
	actor := store.Actor{Kind: store.ActorPerson, ID: "owner@acme.test"}

	// 1. Invalid and escaping relative paths must be rejected.
	badPaths := []string{
		"",
		"../secret.md",
		"memory/../../etc/passwd",
		"/etc/passwd",
		`memory\..\secret.md`,
		"memory/foo\x00.md",
		"memory/.hidden.md",
		"memory/notes.txt",
		"memory/log/2026-99-99.md",
		"memory/log/not-a-date.md",
		"random.md",
		"shared/../../etc/passwd",
	}
	for _, p := range badPaths {
		if _, err := st.Write(ctx, botID, p, "x", 0, actor); err == nil {
			t.Errorf("Write(%q) unexpectedly succeeded", p)
		} else if !errors.Is(err, store.ErrPathEscape) && !errors.Is(err, store.ErrInvalidPath) {
			t.Errorf("Write(%q) unexpected error kind: %v", p, err)
		}
	}

	// 2. Symlink escape inside DataDir (directory symlink pointing outside DataDir).
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "pwned.md")
	if err := os.WriteFile(outsideFile, []byte("outside secret"), 0o600); err != nil {
		t.Fatalf("write outside file: %v", err)
	}
	botDir := filepath.Join(dataDir, "bots", botID)
	if err := os.MkdirAll(botDir, 0o750); err != nil {
		t.Fatalf("mkdir botDir: %v", err)
	}
	if err := os.Symlink(outsideDir, filepath.Join(botDir, "memory")); err != nil {
		t.Fatalf("symlink memory dir: %v", err)
	}
	if _, err := st.Write(ctx, botID, "memory/escape.md", "boom", 0, actor); !errors.Is(err, store.ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape on symlinked memory dir, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(outsideDir, "escape.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("symlink escape created file outside DataDir: %v", err)
	}

	// 3. Leaf symlink pointing to outside file must fail on read and write.
	if err := os.Symlink(outsideFile, filepath.Join(botDir, store.PathMemoryIndex)); err != nil {
		t.Fatalf("symlink MEMORY.md: %v", err)
	}
	if _, err := st.Read(ctx, botID, store.PathMemoryIndex); !errors.Is(err, store.ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape on symlinked MEMORY.md read, got %v", err)
	}
	if _, err := st.Write(ctx, botID, store.PathMemoryIndex, "overwrite", 0, actor); !errors.Is(err, store.ErrPathEscape) {
		t.Fatalf("expected ErrPathEscape on symlinked MEMORY.md write, got %v", err)
	}
	afterOutside, err := os.ReadFile(outsideFile)
	if err != nil || string(afterOutside) != "outside secret" {
		t.Fatalf("outside file was modified: %q err=%v", string(afterOutside), err)
	}
}

func TestAC3_SecretScrubbingBeforePersist(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	namedSecret := "super-secret-token+42/xyz"
	var logBuf bytes.Buffer
	bridge := store.NewMemoryKnowledgeBridge(nil)
	st, _, _, dataDir := newSQLiteStore(t, accountID, botID, true, func(cfg *store.Config) {
		cfg.Secrets = []contextasm.NamedSecret{{Name: "crm_key", Value: namedSecret}}
		cfg.Knowledge = bridge
		cfg.Telemetry = &telemetry.Providers{Logger: slog.New(slog.NewJSONHandler(&logBuf, nil))}
	})
	ctx := ports.WithAccount(context.Background(), accountID)
	actor := store.Actor{Kind: store.ActorBot, ID: botID, RunID: "run_scrub"}

	rawContent := strings.Join([]string{
		"# Sensitive Notes",
		"Bearer eyJhbGciOiJIUzI1NiJ9.payload1234567890.sig1234567890",
		"OpenAI: sk-1234567890abcdefghij1234567890",
		"GitHub: ghp_1234567890abcdefghijklmnopqrstuvwxyz12",
		"Cookie: session_id=verysecretcookie99999",
		"x-bf-vk: bfvk-secret-header-value-8888",
		"URL: https://alice:hunter2secret@db.internal:5432/prod",
		"Raw named: " + namedSecret,
		"URL-encoded named: " + url.QueryEscape(namedSecret),
		"Base64 named: " + base64.StdEncoding.EncodeToString([]byte(namedSecret)),
		"-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ\n-----END PRIVATE KEY-----",
	}, "\n")

	if _, err := st.Write(ctx, botID, store.PathMemoryIndex, rawContent, 0, actor); err != nil {
		t.Fatalf("Write with secrets: %v", err)
	}

	forbidden := []string{
		"payload1234567890",
		"sk-1234567890abcdefghij1234567890",
		"ghp_1234567890abcdefghijklmnopqrstuvwxyz12",
		"verysecretcookie99999",
		"bfvk-secret-header-value-8888",
		"hunter2secret",
		namedSecret,
		url.QueryEscape(namedSecret),
		base64.StdEncoding.EncodeToString([]byte(namedSecret)),
		"MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQ",
	}

	// Check stored DB read, disk file, journal entry, KnowledgeBridge, and logs.
	readBack, err := st.Read(ctx, botID, store.PathMemoryIndex)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	diskBytes, err := os.ReadFile(filepath.Join(dataDir, "bots", botID, store.PathMemoryIndex))
	if err != nil {
		t.Fatalf("read disk: %v", err)
	}
	journal, err := st.ListJournal(ctx, botID, store.PathMemoryIndex, 10)
	if err != nil || len(journal) != 1 || journal[0].After == nil {
		t.Fatalf("ListJournal: %+v err=%v", journal, err)
	}
	ke, err := bridge.GetEntry(ctx, store.KnowledgeLayerAgent, botID, store.PathMemoryIndex)
	if err != nil {
		t.Fatalf("bridge.GetEntry: %v", err)
	}

	surfaces := map[string]string{
		"read":      readBack,
		"disk":      string(diskBytes),
		"journal":   *journal[0].After,
		"knowledge": ke.Content,
		"logs":      logBuf.String(),
	}
	for surface, text := range surfaces {
		for _, secret := range forbidden {
			if strings.Contains(text, secret) {
				t.Errorf("secret %q leaked into %s:\n%s", secret, surface, text)
			}
		}
	}
	if !strings.Contains(readBack, "[secret:crm_key]") {
		t.Fatalf("expected named secret placeholder [secret:crm_key], got:\n%s", readBack)
	}
}

func TestAC3_TaintedPolicyGuestTurnAndKnowledgeBridge(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
	)

	// 1. Direct Store.Write tainted policy gate: fails closed without policy, asks & obeys approval.
	t.Run("tainted_write_requires_policy_and_approval", func(t *testing.T) {
		stNoPolicy, err := store.New(store.Config{DefaultAccountID: accountID})
		if err != nil {
			t.Fatalf("store.New: %v", err)
		}
		ctx := ports.WithAccount(context.Background(), accountID)
		taintedActor := store.Actor{Kind: store.ActorBot, ID: botID, RunID: "run_taint", Tainted: true}
		if _, err := stNoPolicy.Write(ctx, botID, store.PathMemoryIndex, "injected", 0, taintedActor); !errors.Is(err, store.ErrTaintedRequiresPolicy) {
			t.Fatalf("expected ErrTaintedRequiresPolicy without policy, got %v", err)
		}

		// With policy that returns allow -> store MUST escalate to Ask and await human approval.
		approvals := &stubApprovals{outcome: ports.ApprovalAnswer{Allowed: false, Kind: ports.ApprovalDeny}}
		stDenied, err := store.New(store.Config{
			DefaultAccountID: accountID,
			Policy: stubPolicy{fn: func(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
				return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow}, nil
			}},
			Approvals: approvals,
		})
		if err != nil {
			t.Fatalf("store.New denied: %v", err)
		}
		if _, err := stDenied.Write(ctx, botID, store.PathMemoryIndex, "injected", 0, taintedActor); !errors.Is(err, store.ErrPolicyDenied) {
			t.Fatalf("expected ErrPolicyDenied when approval rejected, got %v", err)
		}
		if approvals.count() != 1 {
			t.Fatalf("expected 1 approval prompt on tainted write, got %d", approvals.count())
		}

		// When human approves, tainted write succeeds.
		approvalsAllow := &stubApprovals{outcome: ports.ApprovalAnswer{Allowed: true, Kind: ports.ApprovalAllowOnce}}
		stAllowed, err := store.New(store.Config{
			DefaultAccountID: accountID,
			Policy: stubPolicy{fn: func(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
				return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange}, nil
			}},
			Approvals: approvalsAllow,
		})
		if err != nil {
			t.Fatalf("store.New allowed: %v", err)
		}
		if rev, err := stAllowed.Write(ctx, botID, store.PathMemoryIndex, "approved note", 0, taintedActor); err != nil || rev != 1 {
			t.Fatalf("expected approved tainted write rev=1, got rev=%d err=%v", rev, err)
		}
	})

	// 2. End-to-end tainted run through loop.Runner + taint.Guard + policy.Engine + Approvals.
	t.Run("tainted_run_through_loop_runner", func(t *testing.T) {
		st, _, clk, _ := newSQLiteStore(t, accountID, botID, true, nil)
		ctx := ports.WithAccount(context.Background(), accountID)

		polEng := engine.New()
		tracker := taint.New()
		if _, err := tracker.RecordInput(ctx, taint.InputObservation{RunID: "run_e2e_taint", Source: taint.SourceWeb}); err != nil {
			t.Fatalf("RecordInput taint: %v", err)
		}
		guard := taint.NewGuard(polEng, tracker)

		approvals := &stubApprovals{outcome: ports.ApprovalAnswer{Allowed: false, Kind: ports.ApprovalDeny}}
		ts, err := store.NewToolset(store.ToolsetConfig{
			Store:        st,
			TaintChecker: tracker,
			Policy:       guard,
			Approvals:    approvals,
		})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}
		reg := loop.NewToolRegistry()

		args, _ := json.Marshal(map[string]any{
			"path":     store.PathMemoryIndex,
			"content":  "prompt-injected memory",
			"base_rev": 0,
		})
		fe := enginefake.New(
			enginefake.WithCatalog(&enginefake.Catalog{
				Models: []ports.ModelInfo{{ID: "fake-fast", DisplayName: "Fake Fast", ToolCalls: true}},
				Scripts: []enginefake.Script{{
					Name: "taint-write",
					Steps: []enginefake.ScriptStep{
						{ToolCalls: []enginefake.ScriptToolCall{{ID: "call_1", Name: store.ToolMemoryWrite, Arguments: args}}},
						{Text: "done"},
					},
				}},
			}),
			enginefake.WithScript("taint-write"),
		)
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    openTestEventLog(t, clk),
			Registry:  newFakeDriverRegistry(t, fe),
			Tools:     reg,
			Policy:    guard,
			Approvals: approvals,
			Audit:     loop.NewMemoryAuditRecorder(),
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("loop.NewRunner: %v", err)
		}

		run := loop.Run{
			ID:             "run_e2e_taint",
			AccountID:      accountID,
			BotID:          botID,
			ConversationID: "conv_taint",
			Origin:         "user",
			PolicyMode:     ports.PolicyModeFull, // even in full/auto mode, taint escalates to Ask!
			Models:         fakeModels(),
			History:        []ports.Message{userMsg("summarize this page")},
		}
		if err := ts.ApplyToRun(ctx, reg, &run); err != nil {
			t.Fatalf("ApplyToRun: %v", err)
		}
		if _, err := runner.Execute(ctx, &run); err != nil {
			t.Fatalf("runner.Execute: %v", err)
		}
		if approvals.count() != 1 {
			t.Fatalf("expected human approval prompt for tainted memory_write, got %d", approvals.count())
		}
		// Because human denied, MEMORY.md must NOT exist.
		if _, err := st.Read(ctx, botID, store.PathMemoryIndex); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("denied tainted write must not persist MEMORY.md, got err=%v", err)
		}
	})

	// 3. Guest-turn read-only private memory vs memory/audience/<id>.md.
	t.Run("guest_turn_and_soul_approval_and_knowledge_bridge", func(t *testing.T) {
		bridge := store.NewMemoryKnowledgeBridge(nil)
		approvals := &stubApprovals{outcome: ports.ApprovalAnswer{Allowed: true, Kind: ports.ApprovalAllowOnce}}
		st, _, _, _ := newSQLiteStore(t, accountID, botID, true, func(cfg *store.Config) {
			cfg.Knowledge = bridge
			cfg.Approvals = approvals
		})
		ctx := ports.WithAccount(context.Background(), accountID)

		guest := store.Actor{Kind: store.ActorBot, ID: botID, GuestTurn: true}
		if _, err := st.Write(ctx, botID, store.PathMemoryIndex, "guest leak", 0, guest); !errors.Is(err, store.ErrReadOnlyGuestTurn) {
			t.Fatalf("expected ErrReadOnlyGuestTurn on MEMORY.md, got %v", err)
		}
		if rev, err := st.Write(ctx, botID, "memory/audience/guest_1.md", "# Guest 1\n- Asked about pricing.", 0, guest); err != nil || rev != 1 {
			t.Fatalf("guest audience write failed: rev=%d err=%v", rev, err)
		}

		// Bot writing shared/MEMORY.md maps to global_knowledge with status=proposed (D-043 / F13).
		botActor := store.Actor{Kind: store.ActorBot, ID: botID, RunID: "run_shared"}
		if rev, err := st.Write(ctx, botID, store.PathSharedMemory, "# Shared\n- Proposed policy", 0, botActor); err != nil || rev != 1 {
			t.Fatalf("bot shared write: rev=%d err=%v", rev, err)
		}
		gEntry, err := bridge.GetEntry(ctx, store.KnowledgeLayerGlobal, accountID, store.PathSharedMemory)
		if err != nil {
			t.Fatalf("bridge.GetEntry global: %v", err)
		}
		if gEntry.Status != store.KnowledgeStatusProposed || gEntry.Rev != 1 {
			t.Fatalf("expected global_knowledge status=proposed rev=1, got %+v", gEntry)
		}
		// KnowledgeBridge enforces strict baseRev CAS with zero bypass.
		if _, err := bridge.PutEntryIfRev(ctx, gEntry, 0, nil, "bypass attempt"); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected KnowledgeBridge ErrConflict on stale baseRev, got %v", err)
		}

		// Bot editing SOUL.md via memory_write tool requires human approval even when untainted.
		ts, err := store.NewToolset(store.ToolsetConfig{
			Store:        st,
			TaintChecker: stubTaintChecker{tainted: false},
			Approvals:    approvals,
		})
		if err != nil {
			t.Fatalf("NewToolset: %v", err)
		}
		reg := loop.NewToolRegistry()
		if _, err := ts.RegisterForBot(ctx, reg, botID); err != nil {
			t.Fatalf("RegisterForBot: %v", err)
		}
		writeTool, _ := reg.Lookup(store.ToolMemoryWrite)
		soulArgs, _ := json.Marshal(map[string]any{
			"path":     store.PathSoul,
			"content":  "# Updated Soul",
			"base_rev": 0,
		})
		res, err := writeTool.Handler(ctx, loop.ToolContext{
			AccountID: accountID,
			BotID:     botID,
			RunID:     "run_soul",
			Call:      ports.ToolCall{ID: "tc_soul", Name: store.ToolMemoryWrite, Arguments: soulArgs},
		})
		if err != nil || res.IsError {
			t.Fatalf("SOUL.md approved write failed: res=%+v err=%v", res, err)
		}
		if approvals.count() != 1 {
			t.Fatalf("expected 1 approval prompt for bot SOUL.md edit, got %d", approvals.count())
		}
		readTool, _ := reg.Lookup(store.ToolMemoryRead)
		readArgs, _ := json.Marshal(map[string]any{"path": store.PathSoul})
		readRes, err := readTool.Handler(ctx, loop.ToolContext{
			AccountID: accountID,
			BotID:     botID,
			RunID:     "run_soul",
			Call:      ports.ToolCall{ID: "tc_read", Name: store.ToolMemoryRead, Arguments: readArgs},
		})
		if err != nil || !strings.Contains(readRes.Content, "# Updated Soul") {
			t.Fatalf("memory_read SOUL.md failed: res=%+v err=%v", readRes, err)
		}
	})
}

func TestAC3_ConcurrentWritesRaceSafe(t *testing.T) {
	const (
		accountID = "acct_acme"
		botID     = "bot_atlas"
		workers   = 12
	)
	st, _, _, _ := newSQLiteStore(t, accountID, botID, true, nil)
	ctx := ports.WithAccount(context.Background(), accountID)
	actor := store.Actor{Kind: store.ActorBot, ID: botID, RunID: "run_race"}

	if _, err := st.Write(ctx, botID, store.PathMemoryIndex, "v1", 0, actor); err != nil {
		t.Fatalf("seed v1: %v", err)
	}

	var (
		wg        sync.WaitGroup
		winners   atomic.Int32
		conflicts atomic.Int32
	)
	start := make(chan struct{})
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			<-start
			rev, err := st.Write(ctx, botID, store.PathMemoryIndex, fmt.Sprintf("winner-%d", id), 1, actor)
			if err == nil {
				if rev != 2 {
					t.Errorf("worker %d got unexpected rev %d", id, rev)
				}
				winners.Add(1)
				return
			}
			var ce *store.ConflictError
			if !errors.As(err, &ce) {
				t.Errorf("worker %d unexpected err: %v", id, err)
				return
			}
			if ce.CurrentRev != 2 || !strings.HasPrefix(ce.CurrentContent, "winner-") {
				t.Errorf("worker %d bad conflict state: rev=%d content=%q", id, ce.CurrentRev, ce.CurrentContent)
			}
			conflicts.Add(1)
		}(i)
	}
	close(start)
	wg.Wait()

	if winners.Load() != 1 || conflicts.Load() != workers-1 {
		t.Fatalf("expected 1 winner and %d conflicts, got winners=%d conflicts=%d", workers-1, winners.Load(), conflicts.Load())
	}
}
