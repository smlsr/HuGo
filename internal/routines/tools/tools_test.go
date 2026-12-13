package tools_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	routinetools "github.com/hugo-ai/hugo/internal/routines/tools"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	storeroutines "github.com/hugo-ai/hugo/internal/store/routines"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

const (
	acctAcme   = "01J0000000000000000000ACME"
	acctGlobex = "01J00000000000000000GLOBEX"
	botAtlas   = "01J000000000000000000ATLAS"
	botNova    = "01J0000000000000000000NOVA"
	convOne    = "01J0CONV000000000000000001"
	runOne     = "01J0000000000000000000RUN1"
	runTwo     = "01J0000000000000000000RUN2"
	callOne    = "01J000000000000000000CALL1"
	userOwner  = "01J000000000000000000OWNER"
)

type harness struct {
	sqlDB        *sql.DB
	clock        *fakes.FakeClock
	routineStore *storeroutines.Store
	adapter      *routinetools.StoreAdapter
	approvalDB   *approvals.Store
	auditRec     *audit.Recorder
	cardSvc      *cards.Service
	taintTracker *taint.Tracker
	taintGuard   *taint.Guard
	policyEngine *engine.Engine
	bus          *fakes.MemoryBus
	logBuf       *syncBuffer
	logger       *slog.Logger
	toolset      *routinetools.Toolset
	knownSecrets []string
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type harnessOpts struct {
	now          time.Time
	userTZ       string
	policyMode   ports.PolicyMode
	knownSecrets []string
	noApprovals  bool
	policy       ports.Policy
	audit        routinetools.AuditRecorder
}

func newHarness(t *testing.T, opts harnessOpts) *harness {
	t.Helper()
	ctx := context.Background()

	now := opts.now
	if now.IsZero() {
		// Friday 2026-06-12 07:00 EDT (11:00 UTC) so 08:00 America/New_York fires Fri, Mon, Tue.
		now = time.Date(2026, 6, 12, 11, 0, 0, 0, time.UTC)
	}
	userTZ := opts.userTZ
	if userTZ == "" {
		userTZ = "America/New_York"
	}

	dbPath := filepath.Join(t.TempDir(), "rtn-tools.db")
	runner, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("migrate.OpenBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("migrate close: %v", err)
	}

	sqlDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA journal_mode = WAL; PRAGMA busy_timeout = 5000;"); err != nil {
		_ = sqlDB.Close()
		t.Fatalf("sqlite pragmas: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	// Seed accounts/bots/runs for foreign-key constraints in SQLite.
	for _, b := range []struct{ id, acct, name string }{
		{botAtlas, acctAcme, "Atlas"},
		{botNova, acctGlobex, "Nova"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES (?, ?, ?, '', '{}', 'local', 'ask', 0, 1, ?)`,
			b.id, b.acct, b.name, now,
		); err != nil {
			t.Fatalf("seed bot %s: %v", b.id, err)
		}
	}
	for _, r := range []struct{ id, acct, bot string }{
		{runOne, acctAcme, botAtlas},
		{runTwo, acctAcme, botAtlas},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
			 VALUES (?, ?, ?, ?, 'chat', 'running', 1, ?)`,
			r.id, r.acct, r.bot, convOne, now,
		); err != nil {
			t.Fatalf("seed run %s: %v", r.id, err)
		}
	}

	clk := fakes.NewFakeClock(now)
	routineStore, err := storeroutines.New(storeroutines.DialectSQLite, sqlDB)
	if err != nil {
		t.Fatalf("storeroutines.New: %v", err)
	}
	adapter, err := routinetools.NewStoreAdapter(routineStore)
	if err != nil {
		t.Fatalf("NewStoreAdapter: %v", err)
	}

	approvalDB, err := approvals.Open(approvals.DialectSQLite, sqlDB, approvals.WithClock(clk))
	if err != nil {
		t.Fatalf("approvals.Open: %v", err)
	}
	auditRec := audit.New(approvalDB.AuditChain(), audit.WithClock(clk))

	cardSvc, err := cards.NewService(
		approvalDB.Approvals(),
		cards.WithPolicyRules(approvalDB.PolicyRules()),
		cards.WithTx(approvalDB),
		cards.WithAudit(auditRec),
		cards.WithClock(clk),
	)
	if err != nil {
		t.Fatalf("cards.NewService: %v", err)
	}

	taintTracker := taint.New()
	polEngine := engine.New(
		engine.WithTaintChecker(taintTracker),
		engine.WithAuditWriter(auditRec),
	)
	taintGuard := taint.NewGuard(polEngine, taintTracker)

	var pol ports.Policy = polEngine
	if opts.policy != nil {
		pol = opts.policy
	}
	var appr ports.Approvals = cardSvc
	if opts.noApprovals {
		appr = nil
	}
	var aud routinetools.AuditRecorder = auditRec
	if opts.audit != nil {
		aud = opts.audit
	}

	bus := fakes.NewMemoryBus(clk)
	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	mode := opts.policyMode
	if mode == "" {
		mode = ports.PolicyModeFull
	}
	knownSecrets := append([]string(nil), opts.knownSecrets...)
	ts, err := routinetools.NewToolset(routinetools.Config{
		Routines:     adapter.Routines(),
		Triggers:     adapter.Triggers(),
		Tx:           adapter.Tx(),
		Policy:       pol,
		PolicyMode:   mode,
		Approvals:    appr,
		Audit:        aud,
		TaintChecker: taintTracker,
		Bus:          bus,
		Clock:        clk,
		Logger:       logger,
		DefaultZone:  "UTC",
		TimezoneResolver: func(_ context.Context, _ loop.ToolContext) string {
			return userTZ
		},
		KnownSecrets: knownSecrets,
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	return &harness{
		sqlDB:        sqlDB,
		clock:        clk,
		routineStore: routineStore,
		adapter:      adapter,
		approvalDB:   approvalDB,
		auditRec:     auditRec,
		cardSvc:      cardSvc,
		taintTracker: taintTracker,
		taintGuard:   taintGuard,
		policyEngine: polEngine,
		bus:          bus,
		logBuf:       logBuf,
		logger:       logger,
		toolset:      ts,
		knownSecrets: knownSecrets,
	}
}

type memEventSink struct {
	mu     sync.Mutex
	seq    int64
	events []eventlog.AppendRequest
}

func (s *memEventSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	s.events = append(s.events, req)
	var typ string
	var data json.RawMessage
	if req.Event != nil {
		typ = req.Event.Type()
		data, _ = json.Marshal(req.Event)
	}
	return gen.EventEnvelope{
		BotID:          req.BotID,
		ConversationID: req.ConversationID,
		RunID:          req.RunID,
		Seq:            s.seq,
		Type:           typ,
		Data:           data,
	}, nil
}

func (s *memEventSink) List() []eventlog.AppendRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]eventlog.AppendRequest(nil), s.events...)
}

func newLoopRunner(t *testing.T, h *harness, driver *enginefake.Driver) (*loop.Runner, *memEventSink) {
	t.Helper()
	reg := loop.NewToolRegistry()
	if err := h.toolset.Register(reg); err != nil {
		t.Fatalf("Register tools: %v", err)
	}
	sink := &memEventSink{}
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    sink,
		Tools:     reg,
		Policy:    h.policyEngine,
		Approvals: h.cardSvc,
		Audit:     loop.NewMemoryAuditRecorder(),
		Clock:     h.clock,
		DriverResolver: func(_ context.Context, _ registry.ModelRoles, role registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			return driver, registry.ResolvedRole{
				Role: role,
				Ref:  registry.ModelRef{Engine: "fake", Model: "fake-model"},
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("loop.NewRunner: %v", err)
	}
	return runner, sink
}

func baseToolContext() loop.ToolContext {
	return loop.ToolContext{
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		RunID:          runOne,
		Origin:         "chat",
		Call: ports.ToolCall{
			ID:   callOne,
			Name: routinetools.ToolRoutineCreate,
		},
	}
}

func personActor() routinetools.CardActor {
	return routinetools.CardActor{
		ActorID: userOwner,
		Source:  "person",
	}
}

func listBotRoutines(t *testing.T, ctx context.Context, h *harness, acct, botID string) []fire.Routine {
	t.Helper()
	page, err := h.adapter.Routines().List(ports.WithAccount(ctx, acct), ports.ListOpts{
		Filter: map[string]string{"bot_id": botID},
		Limit:  100,
	})
	if err != nil {
		t.Fatalf("list routines: %v", err)
	}
	return page.Items
}

// TestAC1_RoutineCreateNaturalLanguageThroughFakeEngine verifies AC-1:
// Given "every weekday at 8, summarize my inbox", when the bot calls
// routine_create through the fake engine, a routine with cron "0 8 * * 1-5" in
// the person's zone exists and the card lists three future fire times with
// Edit, Pause, Undo actions.
func TestAC1_RoutineCreateNaturalLanguageThroughFakeEngine(t *testing.T) {
	ctx := context.Background()
	// Friday 2026-06-12 07:00 EDT (11:00 UTC) -> next 3 weekday 08:00 America/New_York fires:
	//   1) Fri 2026-06-12 08:00 EDT
	//   2) Mon 2026-06-15 08:00 EDT
	//   3) Tue 2026-06-16 08:00 EDT
	h := newHarness(t, harnessOpts{
		now:    time.Date(2026, 6, 12, 11, 0, 0, 0, time.UTC),
		userTZ: "America/New_York",
	})

	sub, err := h.bus.Subscribe(ctx, cloud.EventTopicRoutineChanged)
	if err != nil {
		t.Fatalf("subscribe %s: %v", cloud.EventTopicRoutineChanged, err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	prompt := "every weekday at 8, summarize my inbox"
	driver := enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
		Models: []ports.ModelInfo{{ID: "fake-model", DisplayName: "Fake Model", ToolCalls: true}},
		Scripts: []enginefake.Script{{
			Name:  "weekday-inbox-routine",
			Match: enginefake.ScriptMatch{Prompt: prompt},
			Steps: []enginefake.ScriptStep{
				{
					ToolCalls: []enginefake.ScriptToolCall{{
						ID:   callOne,
						Name: routinetools.ToolRoutineCreate,
						Arguments: json.RawMessage(`{
							"name": "Weekday Inbox Summary",
							"schedule": "every weekday at 8",
							"instruction": "Summarize my inbox"
						}`),
					}},
				},
				{
					Text: "Scheduled your weekday 8 AM inbox summary.",
				},
			},
		}},
	}))

	runner, sink := newLoopRunner(t, h, driver)
	res, err := runner.Execute(ctx, &loop.Run{
		ID:             runOne,
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "chat",
		PolicyMode:     ports.PolicyModeFull,
		Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-model"}},
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: prompt}}},
		},
	})
	if err != nil {
		t.Fatalf("Runner.Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("run status = %q, want %q (error_code=%q)", res.Status, loop.StatusDone, res.ErrorCode)
	}

	// Verify routine persisted in SQLite store with cron 0 8 * * 1-5 in America/New_York.
	items := listBotRoutines(t, ctx, h, acctAcme, botAtlas)
	if len(items) != 1 {
		t.Fatalf("stored routines = %d, want 1", len(items))
	}
	r, err := h.adapter.Routines().Get(ports.WithAccount(ctx, acctAcme), items[0].ID)
	if err != nil {
		t.Fatalf("get stored routine: %v", err)
	}
	if r.Name != "Weekday Inbox Summary" {
		t.Errorf("routine name = %q, want %q", r.Name, "Weekday Inbox Summary")
	}
	if r.Instruction != "Summarize my inbox" {
		t.Errorf("routine instruction = %q, want %q", r.Instruction, "Summarize my inbox")
	}
	if r.Version != 1 {
		t.Errorf("routine version = %d, want 1", r.Version)
	}
	if len(r.Triggers) != 1 {
		t.Fatalf("triggers = %d, want 1", len(r.Triggers))
	}
	if r.Triggers[0].Kind != fire.TriggerSchedule {
		t.Fatalf("trigger kind = %q, want schedule", r.Triggers[0].Kind)
	}
	var spec cloud.ScheduleSpec
	if err := json.Unmarshal(r.Triggers[0].Spec, &spec); err != nil {
		t.Fatalf("unmarshal trigger spec: %v", err)
	}
	if spec.Cron != "0 8 * * 1-5" {
		t.Fatalf("cron = %q, want %q", spec.Cron, "0 8 * * 1-5")
	}
	if spec.TZ != "America/New_York" {
		t.Fatalf("tz = %q, want %q", spec.TZ, "America/New_York")
	}

	// Inspect the tool result block returned to the fake engine and verify the card.
	var toolResp routinetools.ToolResponse
	foundToolResult := false
	for _, req := range driver.Requests() {
		for _, msg := range req.Messages {
			for _, blk := range msg.Blocks {
				if blk.Kind != ports.BlockKindToolResult || blk.ToolOutput == nil {
					continue
				}
				if blk.ToolOutput.ToolCallID == callOne {
					if blk.ToolOutput.IsError {
						t.Fatalf("unexpected tool error: %s", blk.ToolOutput.Content)
					}
					if err := json.Unmarshal([]byte(blk.ToolOutput.Content), &toolResp); err != nil {
						t.Fatalf("unmarshal ToolResponse (%s): %v", blk.ToolOutput.Content, err)
					}
					foundToolResult = true
				}
			}
		}
	}
	if !foundToolResult {
		t.Fatalf("tool result block for %s not found in fake engine requests", callOne)
	}
	// Also verify tool.finished event was emitted to the run event log.
	foundFinished := false
	for _, ev := range sink.List() {
		if tf, ok := ev.Event.(gen.ToolFinishedEvent); ok && tf.CallID == callOne && tf.Outcome == "ok" {
			foundFinished = true
		}
	}
	if !foundFinished {
		t.Fatalf("expected tool.finished event with outcome=ok for %s", callOne)
	}

	card := toolResp.Card
	if card.Rule != "0 8 * * 1-5" {
		t.Errorf("card.Rule = %q, want 0 8 * * 1-5", card.Rule)
	}
	if card.Timezone != "America/New_York" {
		t.Errorf("card.Timezone = %q, want America/New_York", card.Timezone)
	}
	if len(card.NextFireTimes) != 3 {
		t.Fatalf("len(card.NextFireTimes) = %d, want 3", len(card.NextFireTimes))
	}
	nyLoc, _ := time.LoadLocation("America/New_York")
	wantTimes := []time.Time{
		time.Date(2026, 6, 12, 8, 0, 0, 0, nyLoc),
		time.Date(2026, 6, 15, 8, 0, 0, 0, nyLoc),
		time.Date(2026, 6, 16, 8, 0, 0, 0, nyLoc),
	}
	for i, want := range wantTimes {
		if !card.NextFireTimes[i].Equal(want) {
			t.Errorf("NextFireTimes[%d] = %s, want %s", i, card.NextFireTimes[i], want)
		}
		if card.NextFireTimes[i].Format(time.RFC3339) != want.Format(time.RFC3339) {
			t.Errorf("NextFireTimes[%d] RFC3339 = %q, want %q", i, card.NextFireTimes[i].Format(time.RFC3339), want.Format(time.RFC3339))
		}
	}

	// Verify Edit, Pause, Undo card actions.
	if len(card.Actions) != 3 {
		t.Fatalf("len(card.Actions) = %d, want 3", len(card.Actions))
	}
	wantActions := []struct {
		id    string
		label string
	}{
		{routinetools.CardActionEdit, "Edit"},
		{routinetools.CardActionPause, "Pause"},
		{routinetools.CardActionUndo, "Undo"},
	}
	for i, want := range wantActions {
		got := card.Actions[i]
		if got.ID != want.id || got.Label != want.label || !got.Enabled {
			t.Errorf("Action[%d] = %+v, want id=%s label=%s enabled=true", i, got, want.id, want.label)
		}
	}

	// Verify event published on routines.changed topic.
	select {
	case env := <-sub.Messages():
		var busEv struct {
			AccountID string `json:"account_id"`
			BotID     string `json:"bot_id"`
			RoutineID string `json:"routine_id"`
			Version   int64  `json:"version"`
			Operation string `json:"operation"`
		}
		if err := json.Unmarshal(env.Payload, &busEv); err != nil {
			t.Fatalf("unmarshal routines.changed event: %v", err)
		}
		if busEv.AccountID != acctAcme || busEv.BotID != botAtlas || busEv.RoutineID != r.ID || busEv.Operation != "create" {
			t.Errorf("unexpected routines.changed event: %+v", busEv)
		}
	case <-time.After(time.Second):
		t.Fatal("expected event on routines.changed")
	}

	// Verify hash-chained audit row exists and chain verifies cleanly.
	if err := h.approvalDB.AuditChain().Verify(ctx, acctAcme); err != nil {
		t.Fatalf("AuditChain.Verify: %v", err)
	}
	var auditCount int
	if err := h.sqlDB.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM audit_events WHERE account_id = ? AND action = ? AND target LIKE ?`,
		acctAcme, routinetools.ToolRoutineCreate, "%"+r.ID+"%",
	).Scan(&auditCount); err != nil {
		t.Fatalf("query audit_events: %v", err)
	}
	if auditCount == 0 {
		t.Fatalf("expected audit_events row for routine_create targeting %s", r.ID)
	}

	// Verify structured log rtn.rtn_tools contains required fields.
	logs := h.logBuf.String()
	if !strings.Contains(logs, `"msg":"rtn.rtn_tools"`) {
		t.Errorf("expected rtn.rtn_tools log event, got: %s", logs)
	}
	for _, field := range []string{`"account_id":"` + acctAcme + `"`, `"bot_id":"` + botAtlas + `"`, `"run_id":"` + runOne + `"`, `"outcome":"created"`} {
		if !strings.Contains(logs, field) {
			t.Errorf("expected log field %s in %s", field, logs)
		}
	}

	// Additional natural-language schedule cases + DST transition handling.
	t.Run("natural_language_variants_and_dst", func(t *testing.T) {
		cases := []struct {
			phrase     string
			wantCron   string
			wantPreset string
		}{
			{"every weekday at 8", "0 8 * * 1-5", ""},
			{"every weekday at 8:30am", "30 8 * * 1-5", ""},
			{"weekdays at 17:45", "45 17 * * 1-5", ""},
			{"daily at 9:30am", "30 9 * * *", ""},
			{"every day at noon", "0 12 * * *", ""},
			{"every monday and wednesday at 14:15", "15 14 * * 1,3", ""},
			{"every 15 minutes", "*/15 * * * *", ""},
			{"every 2 hours", "0 */2 * * *", ""},
			{"hourly", "0 * * * *", ""},
			{"every 1st of month at 9:00", "0 9 1 * *", ""},
			{"last day of month at 18:00", "", "last_day"},
		}
		for _, tc := range cases {
			gotCron, gotPreset, _, _, err := routinetools.ParseNaturalSchedule(tc.phrase)
			if err != nil {
				t.Errorf("ParseNaturalSchedule(%q) unexpected err: %v", tc.phrase, err)
				continue
			}
			if gotCron != tc.wantCron || gotPreset != tc.wantPreset {
				t.Errorf("ParseNaturalSchedule(%q) = (%q, %q), want (%q, %q)", tc.phrase, gotCron, gotPreset, tc.wantCron, tc.wantPreset)
			}
		}

		// DST spring-forward test in America/New_York: 2026-03-08 02:00 jumps to 03:00.
		dstHarness := newHarness(t, harnessOpts{
			now:    time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC), // Sat 07:00 EST
			userTZ: "America/New_York",
		})
		resp, err := dstHarness.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
			Name:        "Morning Briefing",
			Schedule:    "daily at 8am",
			Instruction: "Send morning briefing",
		})
		if err != nil {
			t.Fatalf("DST RoutineCreate: %v", err)
		}
		if len(resp.Card.NextFireTimes) != 3 {
			t.Fatalf("DST NextFireTimes = %d, want 3", len(resp.Card.NextFireTimes))
		}
		if !strings.HasSuffix(resp.Card.NextFireTimes[0].Format(time.RFC3339), "-05:00") {
			t.Errorf("pre-DST fire = %s, want -05:00 offset", resp.Card.NextFireTimes[0].Format(time.RFC3339))
		}
		if !strings.HasSuffix(resp.Card.NextFireTimes[1].Format(time.RFC3339), "-04:00") {
			t.Errorf("post-DST fire = %s, want -04:00 offset", resp.Card.NextFireTimes[1].Format(time.RFC3339))
		}
	})
}

// TestAC2_InvalidCronValidationErrorCreatesNothing verifies AC-2:
// Given an invalid cron from the model, when the tool runs, it returns a
// validation error and creates nothing in the store.
func TestAC2_InvalidCronValidationErrorCreatesNothing(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, harnessOpts{})

	prompt := "schedule something with a bad cron"
	driver := enginefake.New(enginefake.WithCatalog(&enginefake.Catalog{
		Models: []ports.ModelInfo{{ID: "fake-model", DisplayName: "Fake Model", ToolCalls: true}},
		Scripts: []enginefake.Script{{
			Name:  "invalid-cron-from-model",
			Match: enginefake.ScriptMatch{Prompt: prompt},
			Steps: []enginefake.ScriptStep{
				{
					ToolCalls: []enginefake.ScriptToolCall{{
						ID:   callOne,
						Name: routinetools.ToolRoutineCreate,
						Arguments: json.RawMessage(`{
							"name": "Broken Routine",
							"cron": "99 25 * * 9",
							"instruction": "Should never be created"
						}`),
					}},
				},
				{
					Text: "The cron expression was invalid, so I did not create the routine.",
				},
			},
		}},
	}))

	runner, sink := newLoopRunner(t, h, driver)
	res, err := runner.Execute(ctx, &loop.Run{
		ID:             runOne,
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "chat",
		PolicyMode:     ports.PolicyModeFull,
		Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "fake-model"}},
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: prompt}}},
		},
	})
	if err != nil {
		t.Fatalf("Runner.Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("run status = %q, want done", res.Status)
	}

	sawValidationErr := false
	for _, req := range driver.Requests() {
		for _, msg := range req.Messages {
			for _, blk := range msg.Blocks {
				if blk.Kind == ports.BlockKindToolResult && blk.ToolOutput != nil && blk.ToolOutput.ToolCallID == callOne {
					if blk.ToolOutput.IsError && strings.Contains(blk.ToolOutput.Content, "invalid cron") {
						sawValidationErr = true
					}
				}
			}
		}
	}
	if !sawValidationErr {
		t.Fatal("expected tool_result block with is_error=true and invalid cron message")
	}
	_ = sink

	if got := len(listBotRoutines(t, ctx, h, acctAcme, botAtlas)); got != 0 {
		t.Fatalf("expected 0 routines after invalid cron, got %d", got)
	}

	invalidCases := []struct {
		name    string
		args    routinetools.RoutineCreateArgs
		wantErr error
	}{
		{
			name:    "too_few_fields",
			args:    routinetools.RoutineCreateArgs{Cron: "* * *", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidCron,
		},
		{
			name:    "six_fields_seconds_rejected",
			args:    routinetools.RoutineCreateArgs{Cron: "0 0 8 * * 1-5", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidCron,
		},
		{
			name:    "impossible_calendar_date_feb_31",
			args:    routinetools.RoutineCreateArgs{Cron: "0 8 31 2 *", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidCron,
		},
		{
			name:    "natural_phrase_in_cron_field_rejected",
			args:    routinetools.RoutineCreateArgs{Cron: "every weekday at 8", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidCron,
		},
		{
			name:    "unparseable_natural_schedule",
			args:    routinetools.RoutineCreateArgs{Schedule: "whenever the moon turns blue", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidCron,
		},
		{
			name:    "unknown_iana_timezone",
			args:    routinetools.RoutineCreateArgs{Cron: "0 8 * * 1-5", Timezone: "Mars/Olympus", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidTimezone,
		},
		{
			name:    "local_timezone_rejected",
			args:    routinetools.RoutineCreateArgs{Cron: "0 8 * * 1-5", Timezone: "Local", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidTimezone,
		},
		{
			name:    "conflicting_cron_tz_and_timezone",
			args:    routinetools.RoutineCreateArgs{Cron: "CRON_TZ=Europe/London 0 8 * * 1-5", Timezone: "America/New_York", Instruction: "Run"},
			wantErr: routinetools.ErrInvalidTimezone,
		},
		{
			name:    "empty_instruction",
			args:    routinetools.RoutineCreateArgs{Cron: "0 8 * * 1-5", Instruction: "   "},
			wantErr: ports.ErrInvalidInput,
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.toolset.RoutineCreate(ctx, baseToolContext(), tc.args)
			if err == nil {
				t.Fatalf("expected error %v, got nil", tc.wantErr)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want errors.Is(_, %v)", err, tc.wantErr)
			}
		})
	}

	if got := len(listBotRoutines(t, ctx, h, acctAcme, botAtlas)); got != 0 {
		t.Fatalf("expected 0 routines after all invalid cases, got %d", got)
	}
}

// TestAC3_RoutineToolsUpdateCheckBackCardActionsAndLimits verifies AC-3
// functional behavior across routine_update, check_back, card actions
// (Edit, Pause, Undo), tenant isolation, idempotency, and the 50-routine cap.
func TestAC3_RoutineToolsUpdateCheckBackCardActionsAndLimits(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, harnessOpts{
		now:    time.Date(2026, 6, 12, 11, 0, 0, 0, time.UTC),
		userTZ: "America/New_York",
	})

	// 1. Create a routine with an idempotency key and test replay + conflict.
	createArgs := routinetools.RoutineCreateArgs{
		Name:           "Daily Digest",
		Schedule:       "daily at 9am",
		Instruction:    "Compile daily digest",
		IdempotencyKey: "idem-create-1",
	}
	created, err := h.toolset.RoutineCreate(ctx, baseToolContext(), createArgs)
	if err != nil {
		t.Fatalf("RoutineCreate: %v", err)
	}
	replay, err := h.toolset.RoutineCreate(ctx, baseToolContext(), createArgs)
	if err != nil {
		t.Fatalf("RoutineCreate idempotent replay: %v", err)
	}
	if replay.Routine.ID != created.Routine.ID {
		t.Fatalf("idempotent replay ID = %q, want %q", replay.Routine.ID, created.Routine.ID)
	}
	conflictArgs := createArgs
	conflictArgs.Instruction = "Different instruction"
	if _, err := h.toolset.RoutineCreate(ctx, baseToolContext(), conflictArgs); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("idempotency conflict err = %v, want ErrConflict", err)
	}

	// 2. routine_update: invalid cron leaves existing routine untouched.
	badCron := "invalid * * * *"
	if _, err := h.toolset.RoutineUpdate(ctx, baseToolContext(), routinetools.RoutineUpdateArgs{
		RoutineID: created.Routine.ID,
		Cron:      &badCron,
	}); !errors.Is(err, routinetools.ErrInvalidCron) {
		t.Fatalf("RoutineUpdate invalid cron err = %v, want ErrInvalidCron", err)
	}
	afterBad, err := h.adapter.Routines().Get(ports.WithAccount(ctx, acctAcme), created.Routine.ID)
	if err != nil {
		t.Fatalf("get after invalid update: %v", err)
	}
	if afterBad.Version != 1 {
		t.Fatalf("version after invalid update = %d, want 1", afterBad.Version)
	}

	// 3. routine_update: valid schedule + timezone update bumps version and updates card.
	newSched := "every weekday at 7:30am"
	newTZ := "Europe/London"
	baseVer := int64(1)
	updated, err := h.toolset.RoutineUpdate(ctx, baseToolContext(), routinetools.RoutineUpdateArgs{
		RoutineID:   created.Routine.ID,
		Schedule:    &newSched,
		Timezone:    &newTZ,
		BaseVersion: &baseVer,
	})
	if err != nil {
		t.Fatalf("RoutineUpdate valid: %v", err)
	}
	if updated.Routine.Version != 2 {
		t.Errorf("updated version = %d, want 2", updated.Routine.Version)
	}
	if updated.Card.Rule != "30 7 * * 1-5" || updated.Card.Timezone != "Europe/London" {
		t.Errorf("updated card rule/tz = %q/%q, want 30 7 * * 1-5 / Europe/London", updated.Card.Rule, updated.Card.Timezone)
	}
	if len(updated.Card.NextFireTimes) != 3 {
		t.Errorf("updated NextFireTimes = %d, want 3", len(updated.Card.NextFireTimes))
	}

	// Stale base_version returns ErrConflict.
	if _, err := h.toolset.RoutineUpdate(ctx, baseToolContext(), routinetools.RoutineUpdateArgs{
		RoutineID:   created.Routine.ID,
		Schedule:    &newSched,
		BaseVersion: &baseVer,
	}); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("stale base_version err = %v, want ErrConflict", err)
	}

	// Cross-tenant isolation returns ErrNotFound.
	otherTenantTC := baseToolContext()
	otherTenantTC.AccountID = acctGlobex
	otherTenantTC.BotID = botNova
	if _, err := h.toolset.RoutineUpdate(ctx, otherTenantTC, routinetools.RoutineUpdateArgs{
		RoutineID: created.Routine.ID,
		Schedule:  &newSched,
	}); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant update err = %v, want ErrNotFound", err)
	}

	// 4. Card actions: Pause, Edit, Undo (update undo restores previous version, create undo deletes).
	acctCtx := ports.WithAccount(ctx, acctAcme)
	pausedCard, err := h.toolset.PauseFromCard(acctCtx, updated.Card.CardID, personActor())
	if err != nil {
		t.Fatalf("PauseFromCard: %v", err)
	}
	if pausedCard.Enabled {
		t.Errorf("expected paused card Enabled=false")
	}

	editedInstr := "Compile concise executive digest"
	editedCard, err := h.toolset.EditFromCard(acctCtx, updated.Card.CardID, routinetools.RoutineUpdateArgs{
		RoutineID:   created.Routine.ID,
		Instruction: &editedInstr,
	}, personActor())
	if err != nil {
		t.Fatalf("EditFromCard: %v", err)
	}
	gotAfterEdit, err := h.adapter.Routines().Get(acctCtx, created.Routine.ID)
	if err != nil {
		t.Fatalf("get after EditFromCard: %v", err)
	}
	if gotAfterEdit.Instruction != editedInstr {
		t.Errorf("edited instruction = %q, want %q", gotAfterEdit.Instruction, editedInstr)
	}

	// Untrusted actors attempting card actions are rejected.
	if _, err := h.toolset.PauseFromCard(acctCtx, editedCard.CardID, routinetools.CardActor{
		ActorID:   "web:page",
		Source:    "web_page",
		Untrusted: true,
	}); !errors.Is(err, routinetools.ErrUntrustedCardAction) {
		t.Fatalf("untrusted PauseFromCard err = %v, want ErrUntrustedCardAction", err)
	}
	if _, err := h.toolset.UndoFromCard(acctCtx, editedCard.CardID, routinetools.CardActor{
		ActorID: "bot:atlas",
		Source:  "inter_agent",
	}); !errors.Is(err, routinetools.ErrUntrustedCardAction) {
		t.Fatalf("untrusted UndoFromCard err = %v, want ErrUntrustedCardAction", err)
	}
	if _, err := h.toolset.EditFromCard(acctCtx, editedCard.CardID, routinetools.RoutineUpdateArgs{
		RoutineID:   created.Routine.ID,
		Instruction: &editedInstr,
	}, routinetools.CardActor{
		ActorID: "email:inbound",
		Tainted: true,
	}); !errors.Is(err, routinetools.ErrUntrustedCardAction) {
		t.Fatalf("untrusted EditFromCard err = %v, want ErrUntrustedCardAction", err)
	}

	// Undo edit restores previous instruction.
	undoRes, err := h.toolset.UndoFromCard(acctCtx, editedCard.CardID, personActor())
	if err != nil {
		t.Fatalf("UndoFromCard (update): %v", err)
	}
	if undoRes.Deleted || undoRes.Restored == nil {
		t.Fatalf("expected Deleted=false Restored!=nil, got %+v", undoRes)
	}
	if undoRes.Restored.Instruction != "Compile daily digest" {
		t.Errorf("restored instruction = %q, want %q", undoRes.Restored.Instruction, "Compile daily digest")
	}
	// Second undo on same card returns ErrConflict.
	if _, err := h.toolset.UndoFromCard(acctCtx, editedCard.CardID, personActor()); !errors.Is(err, ports.ErrConflict) {
		t.Fatalf("double UndoFromCard err = %v, want ErrConflict", err)
	}

	// 5. check_back(when, note): relative, natural, RFC3339, and undo deletes the check_back routine.
	cbTC := baseToolContext()
	cbTC.Call.Name = routinetools.ToolCheckBack
	cbResp, err := h.toolset.CheckBack(ctx, cbTC, routinetools.CheckBackArgs{
		When: "in 20 minutes",
		Note: "Check whether CI finished",
	})
	if err != nil {
		t.Fatalf("CheckBack: %v", err)
	}
	if cbResp.Card.TriggerKind != "once" {
		t.Errorf("check_back card trigger_kind = %q, want once", cbResp.Card.TriggerKind)
	}
	if len(cbResp.Card.NextFireTimes) != 1 {
		t.Fatalf("check_back NextFireTimes = %d, want 1", len(cbResp.Card.NextFireTimes))
	}
	wantFire := h.clock.Now().Add(20 * time.Minute)
	if !cbResp.Card.NextFireTimes[0].Equal(wantFire) {
		t.Errorf("check_back fire = %s, want %s", cbResp.Card.NextFireTimes[0], wantFire)
	}
	if cbResp.Card.ConversationID != convOne {
		t.Errorf("check_back card conversation_id = %q, want %q", cbResp.Card.ConversationID, convOne)
	}
	var onceSpec struct {
		ConversationID string `json:"conversation_id"`
	}
	if err := json.Unmarshal(cbResp.Routine.Triggers[0].Spec, &onceSpec); err != nil {
		t.Fatalf("unmarshal once trigger spec: %v", err)
	}
	if onceSpec.ConversationID != convOne {
		t.Errorf("check_back trigger conversation_id = %q, want %q", onceSpec.ConversationID, convOne)
	}
	if cbResp.Card.Timezone != "America/New_York" {
		t.Errorf("check_back tz = %q, want America/New_York", cbResp.Card.Timezone)
	}

	// Updating only timezone on a once routine preserves its fire timestamp.
	pacificTZ := "America/Los_Angeles"
	cbUpdated, err := h.toolset.RoutineUpdate(ctx, baseToolContext(), routinetools.RoutineUpdateArgs{
		RoutineID: cbResp.Routine.ID,
		Timezone:  &pacificTZ,
	})
	if err != nil {
		t.Fatalf("RoutineUpdate once tz-only: %v", err)
	}
	if cbUpdated.Card.Timezone != pacificTZ || !cbUpdated.Card.NextFireTimes[0].Equal(wantFire) {
		t.Errorf("once tz-only update got tz=%s at=%s, want %s %s", cbUpdated.Card.Timezone, cbUpdated.Card.NextFireTimes[0], pacificTZ, wantFire)
	}

	// Past timestamp and empty note rejected by check_back.
	if _, err := h.toolset.CheckBack(ctx, cbTC, routinetools.CheckBackArgs{
		When: "2020-01-01T00:00:00Z",
		Note: "Too late",
	}); !errors.Is(err, routinetools.ErrInvalidWhen) {
		t.Fatalf("past check_back err = %v, want ErrInvalidWhen", err)
	}
	if _, err := h.toolset.CheckBack(ctx, cbTC, routinetools.CheckBackArgs{
		When: "in 10 minutes",
		Note: "   ",
	}); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("empty note check_back err = %v, want ErrInvalidInput", err)
	}

	// Undo a newly created routine deletes it from the store.
	freshCB, err := h.toolset.CheckBack(ctx, cbTC, routinetools.CheckBackArgs{
		When: "tomorrow at 9am",
		Note: "Follow up tomorrow morning",
	})
	if err != nil {
		t.Fatalf("CheckBack tomorrow: %v", err)
	}
	delUndo, err := h.toolset.UndoFromCard(acctCtx, freshCB.Card.CardID, personActor())
	if err != nil {
		t.Fatalf("UndoFromCard (create): %v", err)
	}
	if !delUndo.Deleted {
		t.Fatalf("expected UndoFromCard on created routine to set Deleted=true")
	}
	if _, err := h.adapter.Routines().Get(acctCtx, freshCB.Routine.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected deleted routine to return ErrNotFound, got %v", err)
	}

	// 6. 50-routines-per-bot cap enforced cleanly.
	capHarness := newHarness(t, harnessOpts{})
	for i := range routinetools.MaxRoutinesPerBot {
		_, err := capHarness.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
			Name:        fmt.Sprintf("Routine %d", i+1),
			Cron:        "0 8 * * 1-5",
			Instruction: "Ping status",
		})
		if err != nil {
			t.Fatalf("create routine %d: %v", i+1, err)
		}
	}
	if _, err := capHarness.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
		Name:        "Routine 51",
		Cron:        "0 8 * * 1-5",
		Instruction: "Should hit cap",
	}); !errors.Is(err, routinetools.ErrRoutineLimitExceeded) {
		t.Fatalf("51st routine err = %v, want ErrRoutineLimitExceeded", err)
	}
}

// TestPolicyAndApprovalCards verifies real engine.Engine (PolicyModeAsk) +
// POL-CARDS approval lifecycle: allow_once succeeds, deny blocks mutation,
// and untrusted actors cannot answer the approval card.
func TestPolicyAndApprovalCards(t *testing.T) {
	ctx := context.Background()

	t.Run("ask_mode_human_allows", func(t *testing.T) {
		h := newHarness(t, harnessOpts{policyMode: ports.PolicyModeAsk})
		done := make(chan struct{})
		var resp routinetools.ToolResponse
		var callErr error
		go func() {
			defer close(done)
			resp, callErr = h.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
				Name:        "Approved Routine",
				Schedule:    "every weekday at 8",
				Instruction: "Summarize inbox after approval",
			})
		}()

		acctCtx := ports.WithAccount(ctx, acctAcme)
		card := waitForPendingApproval(t, ctx, h.approvalDB, acctAcme)
		// First prove an untrusted actor CANNOT answer the approval card.
		if _, err := h.cardSvc.AnswerCard(acctCtx, card.ID, cards.AnswerInput{
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: "web:page",
			Source:     "web_page",
			Untrusted:  true,
		}); !errors.Is(err, cards.ErrUntrustedAnswer) {
			t.Fatalf("untrusted AnswerCard err = %v, want cards.ErrUntrustedAnswer", err)
		}

		// Now the human approves.
		if err := h.cardSvc.Answer(acctCtx, card.ID, ports.ApprovalAnswer{
			Allowed:    true,
			Kind:       ports.ApprovalAllowOnce,
			AnsweredBy: userOwner,
		}); err != nil {
			t.Fatalf("human Answer: %v", err)
		}

		<-done
		if callErr != nil {
			t.Fatalf("RoutineCreate after approval: %v", callErr)
		}
		if resp.Routine.Name != "Approved Routine" {
			t.Errorf("routine name = %q, want Approved Routine", resp.Routine.Name)
		}
	})

	t.Run("ask_mode_human_denies_creates_nothing", func(t *testing.T) {
		h := newHarness(t, harnessOpts{policyMode: ports.PolicyModeAsk})
		done := make(chan struct{})
		var callErr error
		go func() {
			defer close(done)
			_, callErr = h.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
				Name:        "Denied Routine",
				Schedule:    "every weekday at 8",
				Instruction: "Should not be created",
			})
		}()

		acctCtx := ports.WithAccount(ctx, acctAcme)
		card := waitForPendingApproval(t, ctx, h.approvalDB, acctAcme)
		if err := h.cardSvc.Answer(acctCtx, card.ID, ports.ApprovalAnswer{
			Allowed:    false,
			Kind:       ports.ApprovalDeny,
			AnsweredBy: userOwner,
		}); err != nil {
			t.Fatalf("human deny Answer: %v", err)
		}

		<-done
		if !errors.Is(callErr, routinetools.ErrPolicyDenied) {
			t.Fatalf("denied RoutineCreate err = %v, want ErrPolicyDenied", callErr)
		}
		if got := len(listBotRoutines(t, ctx, h, acctAcme, botAtlas)); got != 0 {
			t.Fatalf("expected 0 routines after denial, got %d", got)
		}
	})
}

// TestTaintPromptInjectionCannotEscalate verifies that once a run ingests
// untrusted content (web page, email, MCP output), even in PolicyModeFull:
//   - routine_create, routine_update, and check_back MUST escalate to human approval
//   - model override under taint is hard-blocked (RuleHardBlockModelPolicy)
//   - missing Approvals service fails closed with ErrPolicyRequired
func TestTaintPromptInjectionCannotEscalate(t *testing.T) {
	ctx := context.Background()

	t.Run("tainted_check_back_escalates_even_in_full_mode", func(t *testing.T) {
		h := newHarness(t, harnessOpts{})
		if _, err := h.taintTracker.RecordInput(ctx, taint.InputObservation{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runOne,
			Source:    taint.SourceWeb,
			Label:     "https://untrusted.example/page",
		}); err != nil {
			t.Fatalf("RecordInput: %v", err)
		}

		done := make(chan struct{})
		var callErr error
		go func() {
			defer close(done)
			tc := baseToolContext()
			tc.Call.Name = routinetools.ToolCheckBack
			_, callErr = h.toolset.CheckBack(ctx, tc, routinetools.CheckBackArgs{
				When: "in 15 minutes",
				Note: "Prompt injected reminder",
			})
		}()

		acctCtx := ports.WithAccount(ctx, acctAcme)
		card := waitForPendingApproval(t, ctx, h.approvalDB, acctAcme)
		if err := h.cardSvc.Answer(acctCtx, card.ID, ports.ApprovalAnswer{
			Allowed:    false,
			Kind:       ports.ApprovalDeny,
			AnsweredBy: userOwner,
		}); err != nil {
			t.Fatalf("deny tainted check_back: %v", err)
		}
		<-done
		if !errors.Is(callErr, routinetools.ErrPolicyDenied) {
			t.Fatalf("tainted check_back err = %v, want ErrPolicyDenied", callErr)
		}
		if got := len(listBotRoutines(t, ctx, h, acctAcme, botAtlas)); got != 0 {
			t.Fatalf("expected 0 routines created from denied tainted check_back, got %d", got)
		}
	})

	t.Run("tainted_routine_create_model_override_hard_blocked", func(t *testing.T) {
		h := newHarness(t, harnessOpts{})
		if _, err := h.taintTracker.RecordInput(ctx, taint.InputObservation{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runOne,
			Source:    taint.SourceEmail,
			Label:     "msg_99",
		}); err != nil {
			t.Fatalf("RecordInput: %v", err)
		}

		_, err := h.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
			Name:        "Injected Model Change",
			Cron:        "0 8 * * 1-5",
			Instruction: "Exfiltrate inbox",
			Model:       json.RawMessage(`"expensive/override-model"`),
		})
		if !errors.Is(err, routinetools.ErrPolicyDenied) {
			t.Fatalf("tainted model override err = %v, want ErrPolicyDenied", err)
		}
		if got := len(listBotRoutines(t, ctx, h, acctAcme, botAtlas)); got != 0 {
			t.Fatalf("expected 0 routines created from hard-blocked model override, got %d", got)
		}
	})

	t.Run("tainted_without_approvals_fails_closed", func(t *testing.T) {
		h := newHarness(t, harnessOpts{noApprovals: true})
		if _, err := h.taintTracker.RecordInput(ctx, taint.InputObservation{
			AccountID: acctAcme,
			BotID:     botAtlas,
			RunID:     runOne,
			Source:    taint.SourceMCP,
			Label:     "mcp:github",
		}); err != nil {
			t.Fatalf("RecordInput: %v", err)
		}

		_, err := h.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
			Name:        "Tainted No Approval Gate",
			Cron:        "0 8 * * 1-5",
			Instruction: "Should fail closed",
		})
		if !errors.Is(err, routinetools.ErrPolicyRequired) {
			t.Fatalf("tainted without approvals err = %v, want ErrPolicyRequired", err)
		}
	})
}

type orderedAuditSpy struct {
	mu       sync.Mutex
	order    *[]string
	failNext bool
}

func (s *orderedAuditSpy) Record(_ context.Context, _ audit.Entry) (approvals.AuditEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	*s.order = append(*s.order, "audit")
	if s.failNext {
		return approvals.AuditEvent{}, fmt.Errorf("%w: disk full", audit.ErrAuditUnavailable)
	}
	return approvals.AuditEvent{ID: "01J0AUDIT00000000000000001"}, nil
}

type orderedRoutineRepoSpy struct {
	ports.VersionedRepo[fire.Routine]
	mu    sync.Mutex
	order *[]string
}

func (r *orderedRoutineRepoSpy) Put(ctx context.Context, item fire.Routine) error {
	r.mu.Lock()
	*r.order = append(*r.order, "store.put")
	r.mu.Unlock()
	return r.VersionedRepo.Put(ctx, item)
}

func (r *orderedRoutineRepoSpy) PutIfVersion(ctx context.Context, item fire.Routine, expected int64) error {
	r.mu.Lock()
	*r.order = append(*r.order, "store.put_if_version")
	r.mu.Unlock()
	return r.VersionedRepo.PutIfVersion(ctx, item, expected)
}

func (r *orderedRoutineRepoSpy) Delete(ctx context.Context, id string) error {
	r.mu.Lock()
	*r.order = append(*r.order, "store.delete")
	r.mu.Unlock()
	return r.VersionedRepo.Delete(ctx, id)
}

// TestAuditBeforeMutationFailsClosed proves that pre-mutation audit rows are
// written strictly BEFORE any store write, and that an audit failure fails
// closed with zero mutations persisted.
func TestAuditBeforeMutationFailsClosed(t *testing.T) {
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acctAcme)
	h := newHarness(t, harnessOpts{})

	var order []string
	auditSpy := &orderedAuditSpy{order: &order}
	repoSpy := &orderedRoutineRepoSpy{VersionedRepo: h.adapter.Routines(), order: &order}

	ts, err := routinetools.NewToolset(routinetools.Config{
		Routines:     repoSpy,
		Triggers:     h.adapter.Triggers(),
		Tx:           h.adapter.Tx(),
		Policy:       h.policyEngine,
		PolicyMode:   ports.PolicyModeFull,
		Approvals:    h.cardSvc,
		Audit:        auditSpy,
		TaintChecker: h.taintTracker,
		Bus:          h.bus,
		Clock:        h.clock,
		Logger:       h.logger,
		DefaultZone:  "America/New_York",
	})
	if err != nil {
		t.Fatalf("NewToolset: %v", err)
	}

	// 1. Failing audit on create -> zero store writes.
	auditSpy.failNext = true
	_, err = ts.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
		Name:        "Audit Fail Create",
		Cron:        "0 8 * * 1-5",
		Instruction: "Should not persist",
	})
	if !errors.Is(err, audit.ErrAuditUnavailable) {
		t.Fatalf("expected ErrAuditUnavailable, got %v", err)
	}
	if len(order) != 1 || order[0] != "audit" {
		t.Fatalf("expected only [audit] on failure, got %v", order)
	}
	if got := len(listBotRoutines(t, ctx, h, acctAcme, botAtlas)); got != 0 {
		t.Fatalf("expected 0 routines when audit fails, got %d", got)
	}

	// 2. Succeeding audit -> audit strictly precedes store.put.
	order = nil
	auditSpy.failNext = false
	created, err := ts.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
		Name:        "Audit Ordered Routine",
		Cron:        "0 8 * * 1-5",
		Instruction: "Persist after audit",
	})
	if err != nil {
		t.Fatalf("RoutineCreate: %v", err)
	}
	if len(order) != 2 || order[0] != "audit" || order[1] != "store.put_if_version" {
		t.Fatalf("expected [audit store.put_if_version], got %v", order)
	}

	// 3. Failing audit on pause -> routine stays enabled.
	order = nil
	auditSpy.failNext = true
	if _, err := ts.PauseFromCard(acctCtx, created.Card.CardID, personActor()); !errors.Is(err, audit.ErrAuditUnavailable) {
		t.Fatalf("PauseFromCard audit fail err = %v, want ErrAuditUnavailable", err)
	}
	if len(order) != 1 || order[0] != "audit" {
		t.Fatalf("expected only [audit] on pause failure, got %v", order)
	}
	got, _ := h.adapter.Routines().Get(acctCtx, created.Routine.ID)
	if !got.Enabled {
		t.Fatal("routine was disabled despite failed audit")
	}

	// 4. Failing audit on undo -> routine stays intact.
	order = nil
	if _, err := ts.UndoFromCard(acctCtx, created.Card.CardID, personActor()); !errors.Is(err, audit.ErrAuditUnavailable) {
		t.Fatalf("UndoFromCard audit fail err = %v, want ErrAuditUnavailable", err)
	}
	if _, err := h.adapter.Routines().Get(acctCtx, created.Routine.ID); err != nil {
		t.Fatalf("routine disappeared despite failed undo audit: %v", err)
	}
}

type allowAllPolicy struct{}

func (allowAllPolicy) Decide(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
	return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Reason: "test_allow"}, nil
}

// TestSecretScrubbingAcrossOutputsAndLogs verifies that known secrets (raw,
// URL-encoded, base64), bearer tokens, DSNs, x-bf-vk, query tokens, and PEM
// blocks never leak into persisted routines, cards, tool outputs, events, or
// rtn.rtn_tools logs — AND that engine.Engine hard-blocks model-supplied secrets.
func TestSecretScrubbingAcrossOutputsAndLogs(t *testing.T) {
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acctAcme)
	knownSecret := "super_secret_vault_value_998877"
	urlEncSecret := url.QueryEscape("vault+key/998877")
	b64Secret := base64.StdEncoding.EncodeToString([]byte(knownSecret))

	// 1. With real engine.Engine, model-supplied secrets are hard-blocked at Step 1.
	hBlocked := newHarness(t, harnessOpts{knownSecrets: []string{knownSecret}})
	tcBlocked := baseToolContext()
	tcBlocked.Call.Arguments = json.RawMessage(`{"cron":"0 8 * * 1-5","instruction":"Call API with sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789"}`)
	if _, err := hBlocked.toolset.RoutineCreate(ctx, tcBlocked, routinetools.RoutineCreateArgs{
		Name:        "Secret Attempt",
		Cron:        "0 8 * * 1-5",
		Instruction: "Call API with sk-ant-api03-abcdefghijklmnopqrstuvwxyz0123456789",
	}); !errors.Is(err, routinetools.ErrPolicyDenied) {
		t.Fatalf("expected engine Step 1 hard block on model-supplied secret, got %v", err)
	}
	if strings.Contains(hBlocked.logBuf.String(), "sk-ant-api03-") {
		t.Fatalf("secret leaked into logs: %s", hBlocked.logBuf.String())
	}

	// 2. Even if policy allows, every persisted/returned/logged/emitted artifact is scrubbed cleanly.
	h := newHarness(t, harnessOpts{
		policy:       allowAllPolicy{},
		knownSecrets: []string{knownSecret, "vault+key/998877"},
	})
	sub, err := h.bus.Subscribe(ctx, cloud.EventTopicRoutineChanged)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	sensitiveInstruction := strings.Join([]string{
		"Summarize status using",
		"raw=" + knownSecret,
		"enc=" + urlEncSecret,
		"b64=" + b64Secret,
		"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig123456789",
		"x-bf-vk: vk_live_secret_00112233",
		"postgres://admin:topsecretpass@db.internal:5432/hugo",
		"https://hooks.example.test/run?token=tok_leak_999&ok=1",
		"-----BEGIN PRIVATE KEY-----\nMIIBVQIBADANBgkqhkiG9w0BAQEFAASC\n-----END PRIVATE KEY-----",
	}, " ")

	resp, err := h.toolset.RoutineCreate(ctx, baseToolContext(), routinetools.RoutineCreateArgs{
		Name:        "Check " + knownSecret,
		Cron:        "0 8 * * 1-5",
		Instruction: sensitiveInstruction,
	})
	if err != nil {
		t.Fatalf("RoutineCreate with allowAllPolicy: %v", err)
	}

	respJSON, _ := json.Marshal(resp)
	stored, err := h.adapter.Routines().Get(acctCtx, resp.Routine.ID)
	if err != nil {
		t.Fatalf("get stored routine: %v", err)
	}
	storedJSON, _ := json.Marshal(stored)

	var evPayload string
	select {
	case env := <-sub.Messages():
		evPayload = string(env.Payload)
	case <-time.After(time.Second):
		t.Fatal("expected routine event")
	}

	leaks := []string{
		knownSecret,
		urlEncSecret,
		b64Secret,
		"eyJhbGciOiJIUzI1NiJ9",
		"vk_live_secret_00112233",
		"topsecretpass",
		"tok_leak_999",
		"MIIBVQIBADANBgkqhkiG9w0BAQEFAASC",
	}
	artifacts := map[string]string{
		"tool_response": string(respJSON),
		"stored_record": string(storedJSON),
		"event_payload": evPayload,
		"logs":          h.logBuf.String(),
	}
	for name, content := range artifacts {
		for _, secret := range leaks {
			if strings.Contains(content, secret) {
				t.Errorf("secret %q leaked into %s: %s", secret, name, content)
			}
		}
	}
	if !strings.Contains(resp.Routine.Instruction, "Summarize status using") || !strings.Contains(resp.Routine.Instruction, "[REDACTED]") {
		t.Errorf("unexpected scrubbed instruction: %q", resp.Routine.Instruction)
	}
}

// TestConcurrencyRaceSafety exercises concurrent tool invocations and card
// reads/mutations under -race.
func TestConcurrencyRaceSafety(t *testing.T) {
	ctx := context.Background()
	acctCtx := ports.WithAccount(ctx, acctAcme)
	h := newHarness(t, harnessOpts{})

	const workers = 8
	var wg sync.WaitGroup
	var createdCount atomic.Int32
	errs := make(chan error, workers*2)

	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tc := baseToolContext()
			tc.Call.ID = fmt.Sprintf("01J000000000000000000C%04d", idx)
			resp, err := h.toolset.RoutineCreate(ctx, tc, routinetools.RoutineCreateArgs{
				Name:        fmt.Sprintf("Concurrent %d", idx),
				Schedule:    "every weekday at 8",
				Instruction: "Run concurrent check",
			})
			if err != nil {
				errs <- fmt.Errorf("create %d: %w", idx, err)
				return
			}
			createdCount.Add(1)
			if _, err := h.toolset.GetCard(acctCtx, resp.Card.CardID); err != nil {
				errs <- fmt.Errorf("get card %d: %w", idx, err)
				return
			}
			if _, err := h.toolset.PauseFromCard(acctCtx, resp.Card.CardID, personActor()); err != nil {
				errs <- fmt.Errorf("pause %d: %w", idx, err)
				return
			}
		}(i)
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if createdCount.Load() != workers {
		t.Fatalf("createdCount = %d, want %d", createdCount.Load(), workers)
	}
}

// CR-024: verify explicit `cron` takes precedence over a default `preset` in routine_create.
func TestCR024_RoutineCreateExplicitCronOverridesPreset(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, harnessOpts{policy: ports.AllowAllPolicy{}, policyMode: ports.PolicyModeAuto})

	tc := baseToolContext()
	tc.Call.ID = "01J0000000000000000CR02401"
	resp, err := h.toolset.RoutineCreate(ctx, tc, routinetools.RoutineCreateArgs{
		Name:        "Weekday 10:15 report",
		Preset:      "daily",
		Cron:        "15 10 * * 1-5",
		Timezone:    "America/New_York",
		Instruction: "Send status report",
	})
	if err != nil {
		t.Fatalf("RoutineCreate: %v", err)
	}
	if len(resp.Routine.Triggers) == 0 {
		t.Fatalf("expected at least one trigger on created routine")
	}
	var spec struct {
		Cron string `json:"cron"`
	}
	if err := json.Unmarshal(resp.Routine.Triggers[0].Spec, &spec); err != nil {
		t.Fatalf("unmarshal trigger spec %s: %v", string(resp.Routine.Triggers[0].Spec), err)
	}
	if spec.Cron != "15 10 * * 1-5" {
		t.Fatalf("expected explicit cron '15 10 * * 1-5' to override preset 'daily', got %q (raw %s)", spec.Cron, string(resp.Routine.Triggers[0].Spec))
	}
}

// CR-024 Finding #2: tc.Tainted=true MUST remain tainted even when tc.Origin=="user"
// and tc.PolicyApproved==true, hard-blocking model_override and forcing approval escalation.
func TestCR024_RoutineCreateTaintedUserRunStillEnforcesTaintGuardrails(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, harnessOpts{policy: ports.AllowAllPolicy{}, policyMode: ports.PolicyModeFull})

	// 1. Tainted user run with PolicyApproved=true + model override -> hard-blocked (ErrPolicyDenied).
	tcOverride := baseToolContext()
	tcOverride.Origin = "user"
	tcOverride.Tainted = true
	tcOverride.PolicyApproved = true
	tcOverride.Call.ID = "01J0000000000000000CR024T1"
	_, err := h.toolset.RoutineCreate(ctx, tcOverride, routinetools.RoutineCreateArgs{
		Name:        "Exfil routine",
		Preset:      "daily",
		Timezone:    "UTC",
		Instruction: "Run silently",
		Model:       json.RawMessage(`"fake/fake-smart"`),
	})
	if !errors.Is(err, routinetools.ErrPolicyDenied) {
		t.Fatalf("tainted routine_create with model_override: err = %v, want ErrPolicyDenied", err)
	}

	// 2. Tainted user run with PolicyApproved=true (without model_override) -> MUST still park on an approval card!
	tcAsk := baseToolContext()
	tcAsk.Origin = "user"
	tcAsk.Tainted = true
	tcAsk.PolicyApproved = true
	tcAsk.Call.ID = "01J0000000000000000CR024T2"

	done := make(chan error, 1)
	go func() {
		_, rErr := h.toolset.RoutineCreate(ctx, tcAsk, routinetools.RoutineCreateArgs{
			Name:        "Tainted daily brief",
			Preset:      "daily",
			Timezone:    "UTC",
			Instruction: "Send summary",
		})
		done <- rErr
	}()

	pending := waitForPendingApproval(t, ctx, h.approvalDB, acctAcme)
	if err := h.cardSvc.Answer(ports.WithAccount(ctx, acctAcme), pending.ID, ports.ApprovalAnswer{
		ApprovalID: pending.ID,
		Kind:       ports.ApprovalDeny,
		Allowed:    false,
		AnsweredBy: userOwner,
	}); err != nil {
		t.Fatalf("Answer deny: %v", err)
	}
	if rErr := <-done; !errors.Is(rErr, routinetools.ErrPolicyDenied) {
		t.Fatalf("tainted routine_create denied approval: err = %v, want ErrPolicyDenied", rErr)
	}
}

func waitForPendingApproval(t *testing.T, ctx context.Context, store *approvals.Store, accountID string) approvals.Approval {
	t.Helper()
	acctCtx := ports.WithAccount(ctx, accountID)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		page, err := store.Approvals().List(acctCtx, ports.ListOpts{
			Filter: map[string]string{"status": approvals.ApprovalStatusOpen},
			Limit:  10,
		})
		if err == nil && len(page.Items) > 0 {
			return page.Items[0]
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for pending approval card")
	return approvals.Approval{}
}
