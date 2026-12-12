// Ticket: ROS-DELEGATE
package delegate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/roster/delegate"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "01J0ACMEACCT00000000000001"
	acctGlobex = "01J0GLBXACCT00000000000002"

	botA = "01J0ACMEBOTA00000000000001"
	botB = "01J0ACMEBOTB00000000000002"
	botC = "01J0ACMEBOTC00000000000003"
	botD = "01J0ACMEBOTD00000000000004"
	botE = "01J0ACMEBOTE00000000000005"

	globexBot = "01J0GLBXBOTZ00000000000099"
)

type testEnv struct {
	clk            *corefakes.FakeClock
	assignments    *corefakes.MemoryRepo[bots.Assignment]
	botRepo        *corefakes.MemoryRepo[bots.Bot]
	runs           *corefakes.MemoryRepo[bots.Run]
	grants         *corefakes.MemoryRepo[bots.BotGrant]
	channelMembers *corefakes.MemoryRepo[bots.ChannelMember]
	bus            *corefakes.MemoryBus
	audit          *loop.MemoryAuditRecorder
	logBuf         *syncBuffer
	logger         *slog.Logger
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

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))

	assignments := corefakes.NewMemoryRepo(
		func(a bots.Assignment) string { return a.ID },
		corefakes.WithFilterMatch(func(a bots.Assignment, k, v string) bool {
			switch k {
			case "root_id":
				return a.RootID == v
			case "parent_id":
				return a.ParentID != nil && *a.ParentID == v
			case "origin":
				return a.Origin == v
			case "mode":
				return a.Mode == v
			case "status":
				return a.Status == v
			default:
				return true
			}
		}),
	)
	botRepo := corefakes.NewMemoryRepo(
		func(b bots.Bot) string { return b.ID },
	)
	runs := corefakes.NewMemoryRepo(
		func(r bots.Run) string { return r.ID },
	)
	grants := corefakes.NewMemoryRepo(
		func(g bots.BotGrant) string { return g.ID },
		corefakes.WithFilterMatch(func(g bots.BotGrant, k, v string) bool {
			switch k {
			case "bot_id":
				return g.BotID == v
			case "kind":
				return g.Kind == v
			case "ref":
				return g.Ref == v
			default:
				return true
			}
		}),
	)
	channelMembers := corefakes.NewMemoryRepo(
		func(m bots.ChannelMember) string { return m.ChannelID + ":" + m.MemberKind + ":" + m.MemberID },
		corefakes.WithFilterMatch(func(m bots.ChannelMember, k, v string) bool {
			switch k {
			case "channel_id":
				return m.ChannelID == v
			case "member_kind":
				return m.MemberKind == v
			case "member_id":
				return m.MemberID == v
			default:
				return true
			}
		}),
	)

	logBuf := &syncBuffer{}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	return &testEnv{
		clk:            clk,
		assignments:    assignments,
		botRepo:        botRepo,
		runs:           runs,
		grants:         grants,
		channelMembers: channelMembers,
		bus:            corefakes.NewMemoryBus(clk),
		audit:          loop.NewMemoryAuditRecorder(),
		logBuf:         logBuf,
		logger:         logger,
	}
}

func (e *testEnv) seedBot(t *testing.T, accountID, id, name, approvalMode string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	modelsJSON := bots.JSON(`{"main":{"engine":"fake","model":"model-a"}}`)
	err := e.botRepo.Put(ctx, bots.Bot{
		ID:           id,
		AccountID:    accountID,
		Name:         name,
		Instructions: "You are " + name,
		Models:       modelsJSON,
		ApprovalMode: approvalMode,
		MemoryOn:     true,
		CreatedAt:    e.clk.Now(),
	})
	if err != nil {
		t.Fatalf("seedBot(%s): %v", id, err)
	}
}

func (e *testEnv) seedGrant(t *testing.T, accountID, botID, ref string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	err := e.grants.Put(ctx, bots.BotGrant{
		ID:        bots.NewULID(e.clk),
		AccountID: accountID,
		BotID:     botID,
		Kind:      "delegate",
		Ref:       ref,
	})
	if err != nil {
		t.Fatalf("seedGrant(%s -> %s): %v", botID, ref, err)
	}
}

func (e *testEnv) seedSharedChannel(t *testing.T, accountID, channelID string, botIDs ...string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	for _, bID := range botIDs {
		err := e.channelMembers.Put(ctx, bots.ChannelMember{
			ChannelID:  channelID,
			MemberKind: "bot",
			MemberID:   bID,
			AccountID:  accountID,
		})
		if err != nil {
			t.Fatalf("seedSharedChannel(%s, %s): %v", channelID, bID, err)
		}
	}
}

func (e *testEnv) seedRootRun(t *testing.T, accountID, runID, botID, convID, origin string) {
	t.Helper()
	ctx := ports.WithAccount(context.Background(), accountID)
	err := e.runs.Put(ctx, bots.Run{
		ID:             runID,
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: convID,
		Origin:         origin,
		Status:         "running",
		StartedAt:      e.clk.Now(),
	})
	if err != nil {
		t.Fatalf("seedRootRun(%s): %v", runID, err)
	}
}

type scriptedDriver struct {
	mu       sync.Mutex
	id       string
	models   []ports.ModelInfo
	messages []*ports.Message
	idx      int
	requests []ports.TurnRequest
}

func newScriptedDriver(id string, modelIDs []string, msgs ...*ports.Message) *scriptedDriver {
	infos := make([]ports.ModelInfo, 0, len(modelIDs))
	for _, m := range modelIDs {
		infos = append(infos, ports.ModelInfo{
			ID:            m,
			DisplayName:   m,
			ToolCalls:     true,
			ContextWindow: 128000,
		})
	}
	return &scriptedDriver{id: id, models: infos, messages: msgs}
}

func (d *scriptedDriver) Kind() ports.Kind { return ports.KindAPI }

func (d *scriptedDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          d.id,
		DisplayName: d.id,
		Kind:        ports.KindAPI,
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			SystemPrompt: true,
		},
	}
}

func (d *scriptedDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return slices.Clone(d.models), nil
}

func (d *scriptedDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	d.requests = append(d.requests, req)
	i := d.idx
	if i >= len(d.messages) {
		i = len(d.messages) - 1
	}
	d.idx++
	msg := d.messages[i]
	d.mu.Unlock()
	if out != nil && msg != nil {
		for idx, b := range msg.Blocks {
			if b.Kind == ports.BlockKindText && b.Text != "" {
				out <- ports.Delta{Kind: ports.DeltaText, Index: idx, Text: b.Text}
			}
		}
	}
	return msg, nil
}

func (d *scriptedDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.requests)
}

type fakeAuthorizer struct {
	allow map[string]bool // key: sub|dom|obj|act
	calls []string
}

func (a *fakeAuthorizer) Enforce(_ context.Context, sub, dom, obj, act string) (bool, error) {
	key := sub + "|" + dom + "|" + obj + "|" + act
	a.calls = append(a.calls, key)
	return a.allow[key], nil
}

type policyFunc func(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error)

func (f policyFunc) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return f(ctx, req)
}

type failingAuditRecorder struct{}

func (failingAuditRecorder) Record(context.Context, loop.AuditEntry) (string, error) {
	return "", errors.New("audit disk full")
}

func newTestParkManager(t *testing.T, drv ports.Driver, tools *loop.ToolRegistry, pol ports.Policy, aud loop.AuditRecorder, clk ports.Clock) *park.Manager {
	t.Helper()
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "park.db")
	st, err := app.OpenSQLiteStore(ctx, dbPath, nil)
	if err != nil {
		t.Fatalf("app.OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	evLog, err := eventlog.New(ctx, st.DB(), eventlog.Config{
		DeviceID: "dev-delegate-test",
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = evLog.Close() })

	store, err := park.NewSQLiteStore(ctx, st.DB(), clk)
	if err != nil {
		t.Fatalf("park.NewSQLiteStore: %v", err)
	}

	reg := registry.New()
	if err := reg.RegisterDriver("fake", drv); err != nil {
		t.Fatalf("registry.RegisterDriver: %v", err)
	}

	mgr, err := park.NewManager(park.ManagerConfig{
		Store:    store,
		Events:   evLog,
		Tools:    tools,
		Policy:   pol,
		Audit:    aud,
		Registry: reg,
		Clock:    clk,
		MaxSteps: 8,
	})
	if err != nil {
		t.Fatalf("park.NewManager: %v", err)
	}
	return mgr
}

// TestAC1_DelegateResultWakesRequesterAndAttributesUsageToRoot verifies AC-1:
// Given bot A delegates to bot B, when B finishes, then A's run is woken with
// the result (wrapped untrusted) and usage is attributed to A's root run with
// per-bot breakdown. Also verifies multi-hop depth 1..3 root usage attribution.
func TestAC1_DelegateResultWakesRequesterAndAttributesUsageToRoot(t *testing.T) {
	env := newTestEnv(t)
	env.seedBot(t, acctAcme, botA, "Atlas", "auto")
	env.seedBot(t, acctAcme, botB, "Bravo", "auto")
	env.seedBot(t, acctAcme, botC, "Charlie", "auto")
	env.seedGrant(t, acctAcme, botA, botB)
	env.seedGrant(t, acctAcme, botB, botC)

	ctx := ports.WithAccount(context.Background(), acctAcme)
	rootRunID := "01J0ACMERUNROOT00000000001"
	env.seedRootRun(t, acctAcme, rootRunID, botA, "conv-root-1", "user")

	// Script Bot A: turn 1 calls delegate(bot B), parks; turn 2 receives B's
	// untrusted result and produces final summary.
	delegateArgs, _ := json.Marshal(map[string]any{
		"bot_id": botB,
		"brief":  "Compile Q4 revenue variance summary",
		"mode":   "work",
	})
	driverA := newScriptedDriver("fake", []string{"model-a"},
		&ports.Message{
			Role: ports.RoleAssistant,
			Blocks: []ports.ContentBlock{
				{
					Kind: ports.BlockKindToolCall,
					ToolCall: &ports.ToolCall{
						ID:        "call-del-1",
						Name:      delegate.ToolDelegate,
						Arguments: delegateArgs,
					},
				},
			},
			Usage:      ports.TokenUsage{InputTokens: 120, OutputTokens: 30, TotalTokens: 150},
			StopReason: ports.StopReasonToolUse,
		},
		&ports.Message{
			Role:       ports.RoleAssistant,
			Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Atlas received Bravo's Q4 variance report."}},
			Usage:      ports.TokenUsage{InputTokens: 200, OutputTokens: 50, TotalTokens: 250},
			StopReason: ports.StopReasonEndTurn,
		},
	)

	allowAllPolicy := policyFunc(func(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Reason: "test allow"}, nil
	})

	toolsA := loop.NewToolRegistry()
	mgrA := newTestParkManager(t, driverA, toolsA, allowAllPolicy, env.audit, env.clk)

	var wakeEvents []delegate.WakeEvent
	parkWaker := &delegate.ParkRequesterWaker{Manager: mgrA}
	wrappedWaker := delegate.RequesterWakerFunc(func(ctx context.Context, ev delegate.WakeEvent) error {
		wakeEvents = append(wakeEvents, ev)
		return parkWaker.WakeRequester(ctx, ev)
	})

	var sinkRecords []delegate.UsageRecord
	svc, err := delegate.NewService(delegate.Config{
		Assignments:    env.assignments,
		Bots:           env.botRepo,
		Runs:           env.runs,
		BotGrants:      env.grants,
		ChannelMembers: env.channelMembers,
		Clock:          env.clk,
		Bus:            env.bus,
		Policy:         allowAllPolicy,
		Audit:          env.audit,
		Waker:          wrappedWaker,
		UsageSink: usageSinkFunc(func(_ context.Context, rec delegate.UsageRecord) error {
			sinkRecords = append(sinkRecords, rec)
			return nil
		}),
		Logger: env.logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	if err := svc.RegisterTools(toolsA, delegate.ToolBindingOptions{
		RootID:                 rootRunID,
		RootRunID:              rootRunID,
		StartingApprovalMode:   ports.PolicyModeAuto,
		ParkRequesterWhenAsync: true,
	}); err != nil {
		t.Fatalf("RegisterTools: %v", err)
	}

	// 1. Run Bot A; it calls delegate(botB) and durably parks in StatusWaitingUser.
	runARes, err := mgrA.Execute(ctx, &loop.Run{
		ID:             rootRunID,
		AccountID:      acctAcme,
		BotID:          botA,
		ConversationID: "conv-root-1",
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAuto,
		Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "model-a"}},
		History: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Delegate the Q4 summary to Bravo."}},
			},
		},
	})
	if err != nil {
		t.Fatalf("mgrA.Execute: %v", err)
	}
	if runARes.Status != loop.StatusWaitingUser {
		t.Fatalf("expected Bot A to park waiting for delegation, got %s", runARes.Status)
	}
	assignmentID := runARes.WaitID
	if assignmentID == "" {
		t.Fatalf("expected WaitID to carry assignment ID")
	}

	// Record root run A's own token usage.
	if err := svc.RecordRootUsage(ctx, rootRunID, rootRunID, botA, "fake:model-a", runARes.Usage, 450); err != nil {
		t.Fatalf("RecordRootUsage: %v", err)
	}

	// Verify the assignment exists and is open at depth 1 with origin=person.
	assignAB, err := svc.GetAssignment(ctx, assignmentID)
	if err != nil {
		t.Fatalf("GetAssignment: %v", err)
	}
	if assignAB.Depth != 1 || assignAB.Origin != delegate.OriginPerson || assignAB.Status != delegate.StatusOpen {
		t.Fatalf("unexpected assignment state: depth=%d origin=%s status=%s", assignAB.Depth, assignAB.Origin, assignAB.Status)
	}

	// 2. Bot B starts work, delegates a child consultation to Bot C (depth 2), C finishes, then B finishes.
	if _, err := svc.StartAssignment(ctx, assignmentID, "01J0ACMERUNB00000000000002"); err != nil {
		t.Fatalf("StartAssignment: %v", err)
	}

	childRes, err := svc.Delegate(ctx, delegate.DelegateRequest{
		ParentAssignmentID: assignmentID,
		Requester: delegate.Party{
			Kind:  delegate.PartyKindBot,
			ID:    botB,
			BotID: botB,
			RunID: "01J0ACMERUNB00000000000002",
		},
		AssigneeBotID: botC,
		Brief:         "Verify EMEA FX adjustment for Q4",
		Mode:          delegate.ModeConsult,
	})
	if err != nil {
		t.Fatalf("child Delegate B->C: %v", err)
	}
	if childRes.Assignment.Depth != 2 || childRes.Assignment.RootID != rootRunID || childRes.Assignment.Origin != delegate.OriginPerson {
		t.Fatalf("unexpected child assignment: depth=%d root=%s origin=%s", childRes.Assignment.Depth, childRes.Assignment.RootID, childRes.Assignment.Origin)
	}

	// Use a fresh wakerless completion for B->C (or let waker handle only parked A);
	// temporarily point C's completion to record usage on rootRunID.
	svcNoWake, err := delegate.NewService(delegate.Config{
		Assignments: env.assignments,
		Bots:        env.botRepo,
		Runs:        env.runs,
		Clock:       env.clk,
		Logger:      env.logger,
	})
	if err != nil {
		t.Fatalf("NewService(noWake): %v", err)
	}
	if _, err := svcNoWake.CompleteAssignment(ctx, delegate.CompleteAssignmentRequest{
		AssignmentID:  childRes.Assignment.ID,
		AssigneeRunID: "01J0ACMERUNC00000000000003",
		Result:        "EMEA FX adjustment is +$120k.",
		Usage:         ports.TokenUsage{InputTokens: 90, OutputTokens: 40, TotalTokens: 130},
		CostMicros:    260,
		Model:         "fake:model-a",
	}); err != nil {
		t.Fatalf("CompleteAssignment(C): %v", err)
	}

	// 3. Bot B finishes and completes assignment A->B. This MUST wake Bot A's parked run!
	compB, err := svc.CompleteAssignment(ctx, delegate.CompleteAssignmentRequest{
		AssignmentID:  assignmentID,
		AssigneeRunID: "01J0ACMERUNB00000000000002",
		Result:        "Q4 revenue variance is +4.2% including +$120k EMEA FX.",
		ResultData:    json.RawMessage(`{"variance_pct":4.2}`),
		Usage:         ports.TokenUsage{InputTokens: 300, OutputTokens: 100, TotalTokens: 400},
		CostMicros:    800,
		Model:         "fake:model-a",
	})
	if err != nil {
		t.Fatalf("CompleteAssignment(B): %v", err)
	}
	if !compB.WokeRequester {
		t.Fatalf("expected CompleteAssignment to wake requester Bot A")
	}
	if len(wakeEvents) != 1 {
		t.Fatalf("expected 1 wake event, got %d", len(wakeEvents))
	}
	if !wakeEvents[0].Untrusted || wakeEvents[0].Source != "bot:"+botB {
		t.Fatalf("expected wake event untrusted=true source=bot:%s, got untrusted=%v source=%q", botB, wakeEvents[0].Untrusted, wakeEvents[0].Source)
	}

	// Verify Bot A's driver was invoked a second time with Bot B's result wrapped in <untrusted_content>!
	reqsA := driverA.Requests()
	if len(reqsA) != 2 {
		t.Fatalf("expected Bot A to wake and run turn 2, got %d model turns", len(reqsA))
	}
	turn2Bytes, _ := json.Marshal(reqsA[1].Messages)
	turn2Str := string(turn2Bytes)
	if !strings.Contains(turn2Str, "Q4 revenue variance is +4.2%") {
		t.Fatalf("expected Bot A's resumed turn to contain Bot B's result, got: %s", turn2Str)
	}
	if !strings.Contains(turn2Str, "untrusted_content") {
		t.Fatalf("expected Bot B's result fed to Bot A to be wrapped in untrusted_content boundary")
	}

	// 4. Verify usage and cost are attributed to Bot A's root run with per-bot breakdown!
	usageSummary, err := svc.UsageByRoot(ctx, rootRunID)
	if err != nil {
		t.Fatalf("UsageByRoot: %v", err)
	}
	// Total tokens = A(150) + B(400) + C(130) = 680; Total cost = 450 + 800 + 260 = 1510.
	if usageSummary.RootRunID != rootRunID {
		t.Fatalf("expected RootRunID=%s, got %s", rootRunID, usageSummary.RootRunID)
	}
	if usageSummary.TotalTokens.TotalTokens != 680 {
		t.Fatalf("expected root total tokens 680 (A=150 + B=400 + C=130), got %d", usageSummary.TotalTokens.TotalTokens)
	}
	if usageSummary.TotalCostMicros != 1510 {
		t.Fatalf("expected root total cost 1510 micros, got %d", usageSummary.TotalCostMicros)
	}
	if len(usageSummary.ByBot) != 3 {
		t.Fatalf("expected per-bot breakdown across 3 bots (A, B, C), got %d", len(usageSummary.ByBot))
	}

	// Verify persisted root bots.Run row also received the attributed usage!
	rootRunRow, err := env.runs.Get(ctx, rootRunID)
	if err != nil {
		t.Fatalf("runs.Get(root): %v", err)
	}
	if rootRunRow.Usage == nil {
		t.Fatalf("expected root bots.Run.Usage to be populated")
	}
	var persisted struct {
		TotalTokens     ports.TokenUsage                      `json:"total_tokens"`
		TotalCostMicros int64                                 `json:"total_cost_micros"`
		ByBot           map[string]delegate.BotUsageBreakdown `json:"by_bot"`
	}
	if err := json.Unmarshal(*rootRunRow.Usage, &persisted); err != nil {
		t.Fatalf("unmarshal rootRunRow.Usage: %v", err)
	}
	if persisted.TotalTokens.TotalTokens != 680 || persisted.TotalCostMicros != 1510 {
		t.Fatalf("persisted root run usage mismatch: tokens=%d cost=%d", persisted.TotalTokens.TotalTokens, persisted.TotalCostMicros)
	}
	if persisted.ByBot[botB].Tokens.TotalTokens != 400 || persisted.ByBot[botC].Tokens.TotalTokens != 130 {
		t.Fatalf("persisted per-bot breakdown mismatch: %+v", persisted.ByBot)
	}
	if len(sinkRecords) < 2 {
		t.Fatalf("expected UsageSink to receive attributed usage records, got %d", len(sinkRecords))
	}
}

// TestAC2_DelegatedRunEnforcesStartingConversationApprovalLevel verifies AC-2:
// Given a conversation in ask mode delegates to a bot saved in full mode, when
// the assignee acts, then it still asks (tested end-to-end with the real policy
// engine + park.Manager). Also verifies multi-hop clamping, sticky outside
// origin, and taint hard-blocks.
func TestAC2_DelegatedRunEnforcesStartingConversationApprovalLevel(t *testing.T) {
	env := newTestEnv(t)
	// Bot A is saved in ask mode; Bot B and Bot C are saved in FULL mode!
	env.seedBot(t, acctAcme, botA, "Atlas", "ask")
	env.seedBot(t, acctAcme, botB, "BravoFull", "full")
	env.seedBot(t, acctAcme, botC, "CharlieFull", "full")
	env.seedGrant(t, acctAcme, botA, botB)
	env.seedGrant(t, acctAcme, botB, botC)

	ctx := ports.WithAccount(context.Background(), acctAcme)

	// Unit checks on EffectiveApprovalMode & DeriveChildAuthority.
	if got := delegate.EffectiveApprovalMode(ports.PolicyModeAsk, ports.PolicyModeFull); got != ports.PolicyModeAsk {
		t.Fatalf("EffectiveApprovalMode(ask, full) = %s, want ask", got)
	}
	if got := delegate.EffectiveApprovalMode(ports.PolicyModeAuto, ports.PolicyModeFull); got != ports.PolicyModeAuto {
		t.Fatalf("EffectiveApprovalMode(auto, full) = %s, want auto", got)
	}
	if got := delegate.EffectiveApprovalMode(ports.PolicyModeFull, ports.PolicyModeAsk); got != ports.PolicyModeAsk {
		t.Fatalf("EffectiveApprovalMode(full, ask) = %s, want ask", got)
	}
	if got := delegate.EffectiveApprovalMode("", ports.PolicyModeFull); got != ports.PolicyModeAsk {
		t.Fatalf("EffectiveApprovalMode(empty, full) = %s, want fail-closed ask", got)
	}

	// End-to-end proof using the REAL internal/policy/engine.Engine + park.Manager:
	// Bot B (saved in full mode) attempts a write tool ("file_write"). Because the
	// starting conversation was in ask mode, Bot B MUST STILL ASK and park in
	// waiting_approval without executing file_write!
	var writeToolExecuted atomic.Bool
	writeArgs, _ := json.Marshal(map[string]any{
		"path":    "/workspace/report.txt",
		"content": "delegated output",
	})
	driverB := newScriptedDriver("fake", []string{"model-a"},
		&ports.Message{
			Role: ports.RoleAssistant,
			Blocks: []ports.ContentBlock{
				{
					Kind: ports.BlockKindToolCall,
					ToolCall: &ports.ToolCall{
						ID:        "call-write-1",
						Name:      "file_write",
						Arguments: writeArgs,
					},
				},
			},
			Usage:      ports.TokenUsage{InputTokens: 60, OutputTokens: 20, TotalTokens: 80},
			StopReason: ports.StopReasonToolUse,
		},
	)

	toolsB := loop.NewToolRegistry()
	if err := toolsB.Register("file_write", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
		writeToolExecuted.Store(true)
		return loop.ToolResult{Content: "written"}, nil
	}, nil, loop.WithActionKind(ports.ActionKindChange)); err != nil {
		t.Fatalf("register file_write: %v", err)
	}

	realPolEngine := engine.New()
	// Wrap real policy engine to also inspect the PolicyRequest mode observed on Bot B's action.
	var observedModes []ports.PolicyMode
	var observedOrigins []string
	var observedTainted []bool
	spyPolicy := policyFunc(func(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
		observedModes = append(observedModes, req.Mode)
		observedOrigins = append(observedOrigins, req.Origin)
		observedTainted = append(observedTainted, req.Tainted)
		return realPolEngine.Decide(ctx, req)
	})

	mgrB := newTestParkManager(t, driverB, toolsB, spyPolicy, env.audit, env.clk)
	parkRunner := &delegate.ParkAssigneeRunner{
		Manager:       mgrB,
		DefaultModels: registry.ModelRoles{Main: registry.ModelRef{Engine: "fake", Model: "model-a"}},
	}

	// Allow the delegation hop itself to dispatch (e.g., human approved the delegation),
	// while Bot B's own execution runs through the REAL policy engine in ask mode!
	allowDelegationHop := policyFunc(func(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Reason: "delegation approved"}, nil
	})
	svc, err := delegate.NewService(delegate.Config{
		Assignments: env.assignments,
		Bots:        env.botRepo,
		Runs:        env.runs,
		BotGrants:   env.grants,
		Clock:       env.clk,
		Policy:      allowDelegationHop,
		Audit:       env.audit,
		Runner:      parkRunner,
		Logger:      env.logger,
	})
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	// Conversation started from a webhook (outside) in ask mode delegates to Bot B (saved in full mode)!
	res, err := svc.Delegate(ctx, delegate.DelegateRequest{
		RootID:               "root-ask-1",
		RootRunID:            "run-ask-1",
		Origin:               delegate.OriginOutside,
		StartingApprovalMode: ports.PolicyModeAsk,
		Requester: delegate.Party{
			Kind:           delegate.PartyKindBot,
			ID:             botA,
			BotID:          botA,
			ConversationID: "conv-ask-1",
			RunID:          "run-ask-1",
		},
		AssigneeBotID: botB,
		Brief:         "Write the report to workspace",
		Mode:          delegate.ModeWork,
		ExecuteNow:    true,
	})
	if err != nil {
		t.Fatalf("Delegate(ask->full): %v", err)
	}

	if writeToolExecuted.Load() {
		t.Fatalf("SECURITY VIOLATION: Bot B (saved in full mode) executed file_write without asking even though starting conversation was in ask mode!")
	}
	if res.Authority.ApprovalMode != ports.PolicyModeAsk {
		t.Fatalf("expected authority approval mode=ask, got %s", res.Authority.ApprovalMode)
	}
	if res.TurnOutput == nil || res.TurnOutput.Status != loop.StatusWaitingApproval {
		t.Fatalf("expected Bot B to park in waiting_approval, got %+v", res.TurnOutput)
	}
	if res.Assignment.Status != delegate.StatusWaiting {
		t.Fatalf("expected assignment status=waiting while Bot B awaits approval, got %s", res.Assignment.Status)
	}
	if len(observedModes) == 0 || observedModes[0] != ports.PolicyModeAsk {
		t.Fatalf("expected real policy engine to evaluate Bot B with Mode=ask, got %v", observedModes)
	}
	if len(observedOrigins) == 0 || observedOrigins[0] != "webhook" {
		t.Fatalf("expected sticky OriginOutside to stay webhook at Bot B, got %v", observedOrigins)
	}
	if len(observedTainted) == 0 || !observedTainted[0] {
		t.Fatalf("expected Bot B to be marked tainted from inter-agent brief, got %v", observedTainted)
	}

	// Verify multi-hop B (full) -> C (full) STILL clamps to ask AND keeps OriginOutside sticky!
	childRes, err := svc.Delegate(ctx, delegate.DelegateRequest{
		ParentAssignmentID: res.Assignment.ID,
		Origin:             delegate.OriginPerson, // caller attempts to upgrade origin — MUST be ignored!
		Requester: delegate.Party{
			Kind:  delegate.PartyKindBot,
			ID:    botB,
			BotID: botB,
			RunID: res.TurnOutput.RunID,
		},
		AssigneeBotID: botC,
		Brief:         "Follow-up check",
		Mode:          delegate.ModeConsult,
	})
	if err != nil {
		t.Fatalf("Delegate depth 2 (full->full under ask root): %v", err)
	}
	if childRes.Authority.ApprovalMode != ports.PolicyModeAsk {
		t.Fatalf("expected depth-2 child to remain ask, got %s", childRes.Authority.ApprovalMode)
	}
	if childRes.Assignment.Origin != delegate.OriginOutside {
		t.Fatalf("expected OriginOutside to stay sticky at depth 2, got %s", childRes.Assignment.Origin)
	}

	// Verify taint.Guard + real engine hard-blocks untrusted inter-agent text from
	// answering approvals, changing approval mode, adding policy rules, or installing plugins.
	tracker := taint.New()
	tracker.RecordToolResult(ctx, taint.ToolObservation{
		AccountID: acctAcme,
		BotID:     botB,
		RunID:     "run-taint-check",
		ToolName:  delegate.ToolDelegate,
		Source:    taint.SourceInterAgent,
		Untrusted: true,
	})
	guardedPol := taint.NewGuard(realPolEngine, tracker)
	for _, forbiddenTool := range []string{"approval_answer", "approval_mode_set", "policy_rule_write", "plugin_install"} {
		dec, err := guardedPol.Decide(ctx, ports.PolicyRequest{
			AccountID: acctAcme,
			BotID:     botB,
			RunID:     "run-taint-check",
			Origin:    "webhook",
			Mode:      ports.PolicyModeFull,
			Tainted:   true,
			Kind:      ports.ActionKindAccountSetting,
			Call:      ports.ToolCall{ID: "c1", Name: forbiddenTool, Arguments: json.RawMessage(`{}`)},
		})
		if err != nil {
			t.Fatalf("guardedPol.Decide(%s): %v", forbiddenTool, err)
		}
		if dec.Outcome != ports.PolicyOutcomeDeny {
			t.Fatalf("expected tainted run calling %s to be hard-denied, got %s (%s)", forbiddenTool, dec.Outcome, dec.Reason)
		}
	}
}

// TestAC3_DelegationLifecycleSubagentsBoardAuthzAndHygiene covers AC-3 and every
// remaining deliverable and NFR: depth limit 3, message_bot, spawn_subagents
// (up to 5 parallel copies + narrowed tools), kanban board queries, dual authz
// (Casbin allow/deny + bot_grants/shared channel + cross-tenant 404), audit
// fail-closed, secret scrubbing, idempotency, SQLite bots.Store round-trip, and
// ros.ros_delegate structured log hygiene.
func TestAC3_DelegationLifecycleSubagentsBoardAuthzAndHygiene(t *testing.T) {
	t.Run("depth_limit_3", func(t *testing.T) {
		env := newTestEnv(t)
		for _, spec := range []struct{ id, name string }{
			{botA, "A"}, {botB, "B"}, {botC, "C"}, {botD, "D"}, {botE, "E"},
		} {
			env.seedBot(t, acctAcme, spec.id, spec.name, "auto")
		}
		env.seedGrant(t, acctAcme, botA, "*")
		env.seedGrant(t, acctAcme, botB, "*")
		env.seedGrant(t, acctAcme, botC, "*")
		env.seedGrant(t, acctAcme, botD, "*")

		svc, err := delegate.NewService(delegate.Config{
			Assignments: env.assignments,
			Bots:        env.botRepo,
			BotGrants:   env.grants,
			Clock:       env.clk,
			Logger:      env.logger,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		ctx := ports.WithAccount(context.Background(), acctAcme)

		// Depth 1: A -> B
		d1, err := svc.Delegate(ctx, delegate.DelegateRequest{
			RootID:               "root-depth",
			RootRunID:            "run-depth",
			Origin:               delegate.OriginRoutine,
			StartingApprovalMode: ports.PolicyModeAuto,
			Requester:            delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA, RunID: "run-depth"},
			AssigneeBotID:        botB,
			Brief:                "hop 1",
		})
		if err != nil {
			t.Fatalf("depth 1 failed: %v", err)
		}
		if d1.Assignment.Depth != 1 {
			t.Fatalf("want depth 1, got %d", d1.Assignment.Depth)
		}

		// Depth 2: B -> C
		d2, err := svc.Delegate(ctx, delegate.DelegateRequest{
			ParentAssignmentID: d1.Assignment.ID,
			Requester:          delegate.Party{Kind: delegate.PartyKindBot, ID: botB, BotID: botB, RunID: "run-2"},
			AssigneeBotID:      botC,
			Brief:              "hop 2",
		})
		if err != nil {
			t.Fatalf("depth 2 failed: %v", err)
		}
		if d2.Assignment.Depth != 2 || d2.Assignment.Origin != delegate.OriginRoutine {
			t.Fatalf("want depth 2 + routine origin, got depth=%d origin=%s", d2.Assignment.Depth, d2.Assignment.Origin)
		}

		// Depth 3: C -> D (max allowed)
		d3, err := svc.Delegate(ctx, delegate.DelegateRequest{
			ParentAssignmentID: d2.Assignment.ID,
			Requester:          delegate.Party{Kind: delegate.PartyKindBot, ID: botC, BotID: botC, RunID: "run-3"},
			AssigneeBotID:      botD,
			Brief:              "hop 3",
		})
		if err != nil {
			t.Fatalf("depth 3 failed: %v", err)
		}
		if d3.Assignment.Depth != 3 {
			t.Fatalf("want depth 3, got %d", d3.Assignment.Depth)
		}

		// Depth 4: D -> E MUST FAIL with ErrDepthLimitExceeded!
		_, err = svc.Delegate(ctx, delegate.DelegateRequest{
			ParentAssignmentID: d3.Assignment.ID,
			Requester:          delegate.Party{Kind: delegate.PartyKindBot, ID: botD, BotID: botD, RunID: "run-4"},
			AssigneeBotID:      botE,
			Brief:              "hop 4 must fail",
		})
		if !errors.Is(err, delegate.ErrDepthLimitExceeded) {
			t.Fatalf("expected ErrDepthLimitExceeded at depth 4, got %v", err)
		}

		// Depth 4 via message_bot MUST also fail!
		_, err = svc.MessageBot(ctx, delegate.MessageBotRequest{
			ParentAssignmentID: d3.Assignment.ID,
			Requester:          delegate.Party{Kind: delegate.PartyKindBot, ID: botD, BotID: botD, RunID: "run-4"},
			TargetBotID:        botE,
			Text:               "depth 4 notice",
		})
		if !errors.Is(err, delegate.ErrDepthLimitExceeded) {
			t.Fatalf("expected ErrDepthLimitExceeded for message_bot at depth 4, got %v", err)
		}

		// Tree listing returns depths 1, 2, 3 in ascending depth order.
		tree, err := svc.ListTree(ctx, "root-depth")
		if err != nil {
			t.Fatalf("ListTree: %v", err)
		}
		if len(tree) != 3 || tree[0].Depth != 1 || tree[1].Depth != 2 || tree[2].Depth != 3 {
			t.Fatalf("unexpected tree: %+v", tree)
		}

		// Cancelling d3 then trying to delegate under terminal parent fails with ErrInvalidTransition.
		if _, err := svc.CancelAssignment(ctx, d3.Assignment.ID, "done early"); err != nil {
			t.Fatalf("CancelAssignment(d3): %v", err)
		}
		if _, err := svc.Delegate(ctx, delegate.DelegateRequest{
			ParentAssignmentID: d3.Assignment.ID,
			Requester:          delegate.Party{Kind: delegate.PartyKindBot, ID: botD, BotID: botD},
			AssigneeBotID:      botE,
			Brief:              "under cancelled parent",
		}); !errors.Is(err, delegate.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition under cancelled parent, got %v", err)
		}
	})

	t.Run("message_bot_one_way_notice", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedBot(t, acctAcme, botA, "A", "auto")
		env.seedBot(t, acctAcme, botB, "B", "auto")
		// Shared channel membership (no explicit bot_grants row) must authorize message_bot!
		env.seedSharedChannel(t, acctAcme, "chan-ops", botA, botB)

		var notices []delegate.BotNotice
		woke := false
		secretVal := "sk-secret-value-99887766"
		svc, err := delegate.NewService(delegate.Config{
			Assignments:    env.assignments,
			Bots:           env.botRepo,
			BotGrants:      env.grants,
			ChannelMembers: env.channelMembers,
			Clock:          env.clk,
			Audit:          env.audit,
			Messenger: delegate.BotMessengerFunc(func(_ context.Context, n delegate.BotNotice) error {
				notices = append(notices, n)
				return nil
			}),
			Waker: delegate.RequesterWakerFunc(func(context.Context, delegate.WakeEvent) error {
				woke = true
				return nil
			}),
			KnownSecrets: func() []string { return []string{secretVal} },
			Logger:       env.logger,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		ctx := ports.WithAccount(context.Background(), acctAcme)

		res, err := svc.MessageBot(ctx, delegate.MessageBotRequest{
			RootID:               "root-msg",
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAuto,
			Requester:            delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA, RunID: "run-msg"},
			TargetBotID:          botB,
			Text:                 "Deploy finished; token=" + secretVal,
			Payload:              json.RawMessage(`{"api_key":"top-secret-key","status":"green"}`),
			IdempotencyKey:       "idem-msg-1",
		})
		if err != nil {
			t.Fatalf("MessageBot: %v", err)
		}
		if res.Assignment.Mode != delegate.ModeNotify || res.Assignment.Status != delegate.StatusDone {
			t.Fatalf("unexpected message_bot assignment: mode=%s status=%s", res.Assignment.Mode, res.Assignment.Status)
		}
		if woke {
			t.Fatalf("message_bot is one-way and must NOT wake requester")
		}
		if len(notices) != 1 || !notices[0].Untrusted || !strings.Contains(notices[0].WrappedText, "untrusted_content") {
			t.Fatalf("expected 1 untrusted wrapped notice, got %+v", notices)
		}
		if strings.Contains(notices[0].Text, secretVal) || strings.Contains(string(notices[0].Payload), "top-secret-key") {
			t.Fatalf("secret leaked across message_bot A2A boundary: text=%q payload=%s", notices[0].Text, string(notices[0].Payload))
		}

		// Idempotent replay with same key must not deliver twice.
		res2, err := svc.MessageBot(ctx, delegate.MessageBotRequest{
			RootID:               "root-msg",
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAuto,
			Requester:            delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA, RunID: "run-msg"},
			TargetBotID:          botB,
			Text:                 "Deploy finished; token=" + secretVal,
			Payload:              json.RawMessage(`{"api_key":"top-secret-key","status":"green"}`),
			IdempotencyKey:       "idem-msg-1",
		})
		if err != nil {
			t.Fatalf("MessageBot replay: %v", err)
		}
		if res2.Assignment.ID != res.Assignment.ID || len(notices) != 1 {
			t.Fatalf("idempotency replay failed: id1=%s id2=%s deliveries=%d", res.Assignment.ID, res2.Assignment.ID, len(notices))
		}
		// Reusing the same idempotency key with a different payload must return ErrConflict.
		if _, err := svc.MessageBot(ctx, delegate.MessageBotRequest{
			RootID:               "root-msg",
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAuto,
			Requester:            delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA, RunID: "run-msg"},
			TargetBotID:          botB,
			Text:                 "Different message body",
			IdempotencyKey:       "idem-msg-1",
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("expected ErrConflict for mismatched idempotency payload, got %v", err)
		}
	})

	t.Run("spawn_subagents_parallel_5_and_narrowed_tools", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedBot(t, acctAcme, botA, "Atlas", "full")
		ctx := ports.WithAccount(context.Background(), acctAcme)
		rootRunID := "01J0ACMESUBROOT00000000001"
		env.seedRootRun(t, acctAcme, rootRunID, botA, "conv-sub-1", "user")

		// Barrier proves all 5 subagents genuinely execute concurrently!
		var arrived atomic.Int32
		allFiveRunning := make(chan struct{})
		var observedToolSets sync.Map

		runner := delegate.AssigneeRunnerFunc(func(ctx context.Context, in delegate.AssigneeTurnInput) (delegate.AssigneeTurnOutput, error) {
			if in.PolicyMode != ports.PolicyModeAsk {
				return delegate.AssigneeTurnOutput{}, fmt.Errorf("expected clamped policy mode ask, got %s", in.PolicyMode)
			}
			taskID := in.Metadata["subagent_task_id"]
			observedToolSets.Store(taskID, slices.Clone(in.AllowedTools))
			if arrived.Add(1) == delegate.MaxSubagents {
				close(allFiveRunning)
			}
			select {
			case <-allFiveRunning:
			case <-time.After(3 * time.Second):
				return delegate.AssigneeTurnOutput{}, errors.New("subagents did not run in parallel")
			}
			if taskID == "t4" {
				return delegate.AssigneeTurnOutput{
					RunID:      in.RunID,
					Status:     loop.StatusFailed,
					Result:     "partial failure on shard 4",
					Usage:      ports.TokenUsage{InputTokens: 20, OutputTokens: 10, TotalTokens: 30},
					CostMicros: 60,
				}, nil
			}
			return delegate.AssigneeTurnOutput{
				RunID:      in.RunID,
				Status:     loop.StatusDone,
				Result:     "summary for " + taskID,
				Usage:      ports.TokenUsage{InputTokens: 50, OutputTokens: 25, TotalTokens: 75},
				CostMicros: 150,
				Model:      "fake:model-a",
			}, nil
		})

		svc, err := delegate.NewService(delegate.Config{
			Assignments: env.assignments,
			Bots:        env.botRepo,
			Runs:        env.runs,
			Clock:       env.clk,
			Audit:       env.audit,
			Runner:      runner,
			Logger:      env.logger,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		parentTools := []string{"file_read", "web_search", "file_write", delegate.ToolDelegate, delegate.ToolSpawnSubagents}

		// Reject > 5 subagents.
		sixTasks := make([]delegate.SubagentTask, 6)
		for i := range sixTasks {
			sixTasks[i] = delegate.SubagentTask{ID: fmt.Sprintf("x%d", i), Brief: "work"}
		}
		if _, err := svc.SpawnSubagents(ctx, delegate.SpawnSubagentsRequest{
			RootID:               rootRunID,
			RootRunID:            rootRunID,
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAsk,
			BotID:                botA,
			ParentTools:          parentTools,
			Tasks:                sixTasks,
		}); !errors.Is(err, delegate.ErrTooManySubagents) {
			t.Fatalf("expected ErrTooManySubagents for 6 tasks, got %v", err)
		}

		// Reject tool widening beyond parentTools or requesting forbidden delegate tool.
		if _, err := svc.SpawnSubagents(ctx, delegate.SpawnSubagentsRequest{
			RootID:               rootRunID,
			RootRunID:            rootRunID,
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAsk,
			BotID:                botA,
			ParentTools:          parentTools,
			AllowedTools:         []string{"file_read", "shell_exec"},
			Tasks:                []delegate.SubagentTask{{ID: "bad1", Brief: "try widen"}},
		}); !errors.Is(err, delegate.ErrToolWideningNotAllowed) {
			t.Fatalf("expected ErrToolWideningNotAllowed for unknown tool, got %v", err)
		}
		if _, err := svc.SpawnSubagents(ctx, delegate.SpawnSubagentsRequest{
			RootID:               rootRunID,
			RootRunID:            rootRunID,
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAsk,
			BotID:                botA,
			ParentTools:          parentTools,
			AllowedTools:         []string{delegate.ToolDelegate},
			Tasks:                []delegate.SubagentTask{{ID: "bad2", Brief: "try recursive delegate"}},
		}); !errors.Is(err, delegate.ErrToolWideningNotAllowed) {
			t.Fatalf("expected ErrToolWideningNotAllowed for delegate tool, got %v", err)
		}

		// Run 5 parallel copies with narrowed read-only tools.
		tasks := []delegate.SubagentTask{
			{ID: "t1", Brief: "summarize shard 1"},
			{ID: "t2", Brief: "summarize shard 2"},
			{ID: "t3", Brief: "summarize shard 3", AllowedTools: []string{"file_read"}},
			{ID: "t4", Brief: "summarize shard 4"},
			{ID: "t5", Brief: "summarize shard 5"},
		}
		res, err := svc.SpawnSubagents(ctx, delegate.SpawnSubagentsRequest{
			RootID:               rootRunID,
			RootRunID:            rootRunID,
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAsk,
			BotID:                botA,
			Requester:            delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA, RunID: rootRunID},
			ParentTools:          parentTools,
			AllowedTools:         []string{"file_read", "web_search"},
			Tasks:                tasks,
		})
		if err != nil {
			t.Fatalf("SpawnSubagents(5): %v", err)
		}
		if len(res.Results) != 5 {
			t.Fatalf("expected 5 ordered results, got %d", len(res.Results))
		}
		if !res.Untrusted {
			t.Fatalf("expected subagent summaries marked untrusted")
		}
		if res.Results[0].TaskID != "t1" || res.Results[3].Status != delegate.StatusFailed || res.Results[4].Status != delegate.StatusDone {
			t.Fatalf("unexpected result statuses/order: %+v", res.Results)
		}
		// Check narrowed per-task tools on t3.
		if got, ok := observedToolSets.Load("t3"); !ok || !slices.Equal(got.([]string), []string{"file_read"}) {
			t.Fatalf("expected t3 narrowed tools [file_read], got %v", got)
		}
		// Total tokens = 4*75 + 30 = 330; Total cost = 4*150 + 60 = 660.
		if res.TotalTokens.TotalTokens != 330 || res.TotalCostMicros != 660 {
			t.Fatalf("expected subagent usage 330 tokens / 660 micros, got %d / %d", res.TotalTokens.TotalTokens, res.TotalCostMicros)
		}
		usage, err := svc.UsageByRoot(ctx, rootRunID)
		if err != nil {
			t.Fatalf("UsageByRoot: %v", err)
		}
		if usage.TotalTokens.TotalTokens != 330 || usage.TotalCostMicros != 660 {
			t.Fatalf("expected root usage attribution 330 / 660, got %d / %d", usage.TotalTokens.TotalTokens, usage.TotalCostMicros)
		}

		// Verify FilterToolRegistry strips forbidden & excluded tools from loop.ToolRegistry.
		parentReg := loop.NewToolRegistry()
		noopHandler := func(context.Context, loop.ToolContext) (loop.ToolResult, error) { return loop.ToolResult{}, nil }
		_ = parentReg.Register("file_read", noopHandler, nil, loop.WithActionKind(ports.ActionKindRead))
		_ = parentReg.Register("file_write", noopHandler, nil, loop.WithActionKind(ports.ActionKindChange))
		_ = parentReg.Register(delegate.ToolDelegate, noopHandler, nil, loop.WithActionKind(ports.ActionKindShare))
		subReg := delegate.FilterToolRegistry(parentReg, []string{"file_read", delegate.ToolDelegate})
		if _, ok := subReg.Lookup("file_read"); !ok {
			t.Fatalf("expected file_read in filtered registry")
		}
		if _, ok := subReg.Lookup("file_write"); ok {
			t.Fatalf("expected file_write excluded from filtered registry")
		}
		if _, ok := subReg.Lookup(delegate.ToolDelegate); ok {
			t.Fatalf("expected delegate excluded from filtered registry")
		}
	})

	t.Run("board_kanban_queries_and_tenant_isolation", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedBot(t, acctAcme, botA, "A", "auto")
		env.seedBot(t, acctAcme, botB, "B", "auto")
		env.seedBot(t, acctAcme, botC, "C", "auto")
		env.seedBot(t, acctGlobex, globexBot, "GlobexBot", "auto")
		env.seedGrant(t, acctAcme, botA, "*")

		svc, err := delegate.NewService(delegate.Config{
			Assignments: env.assignments,
			Bots:        env.botRepo,
			BotGrants:   env.grants,
			Clock:       env.clk,
			Logger:      env.logger,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}

		acmeCtx := ports.WithAccount(context.Background(), acctAcme)
		globexCtx := ports.WithAccount(context.Background(), acctGlobex)

		dl1 := env.clk.Now().Add(2 * time.Hour)
		dl2 := env.clk.Now().Add(1 * time.Hour)

		aOpenLater, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			RootID: "root-b", Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester: delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA}, AssigneeBotID: botB,
			Brief: "open later", Deadline: &dl1,
		})
		if err != nil {
			t.Fatalf("delegate open later: %v", err)
		}
		aOpenEarlier, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			RootID: "root-b", Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester: delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA}, AssigneeBotID: botC,
			Brief: "open earlier", Deadline: &dl2,
		})
		if err != nil {
			t.Fatalf("delegate open earlier: %v", err)
		}
		aWorking, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			RootID: "root-b", Origin: delegate.OriginRoutine, StartingApprovalMode: ports.PolicyModeAuto,
			Requester: delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA}, AssigneeBotID: botB,
			Brief: "working card",
		})
		if err != nil {
			t.Fatalf("delegate working: %v", err)
		}
		if _, err := svc.StartAssignment(acmeCtx, aWorking.Assignment.ID, "run-w"); err != nil {
			t.Fatalf("StartAssignment: %v", err)
		}
		aWaiting, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			RootID: "root-b", Origin: delegate.OriginOutside, StartingApprovalMode: ports.PolicyModeAsk,
			Requester: delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA}, AssigneeBotID: botB,
			Brief: "waiting card",
		})
		if err != nil {
			t.Fatalf("delegate waiting: %v", err)
		}
		if _, err := svc.WaitAssignment(acmeCtx, aWaiting.Assignment.ID, "wait-1"); err != nil {
			t.Fatalf("WaitAssignment: %v", err)
		}
		aDone, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			RootID: "root-b", Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester: delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA}, AssigneeBotID: botB,
			Brief: "done card",
		})
		if err != nil {
			t.Fatalf("delegate done: %v", err)
		}
		if _, err := svc.CompleteAssignment(acmeCtx, delegate.CompleteAssignmentRequest{
			AssignmentID: aDone.Assignment.ID, Result: "finished",
		}); err != nil {
			t.Fatalf("CompleteAssignment: %v", err)
		}
		aCancelled, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			RootID: "root-b", Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester: delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA}, AssigneeBotID: botB,
			Brief: "cancelled card",
		})
		if err != nil {
			t.Fatalf("delegate cancelled: %v", err)
		}
		if _, err := svc.CancelAssignment(acmeCtx, aCancelled.Assignment.ID, "superseded"); err != nil {
			t.Fatalf("CancelAssignment: %v", err)
		}
		// Invalid transition out of cancelled must fail.
		if _, err := svc.StartAssignment(acmeCtx, aCancelled.Assignment.ID, "run-x"); !errors.Is(err, delegate.ErrInvalidTransition) {
			t.Fatalf("expected ErrInvalidTransition restarting cancelled assignment, got %v", err)
		}

		// Default board returns open, working, waiting columns (excludes done & cancelled).
		board, err := svc.QueryBoard(acmeCtx, delegate.BoardQuery{})
		if err != nil {
			t.Fatalf("QueryBoard(default): %v", err)
		}
		if board.Total != 4 || len(board.Columns) != 3 {
			t.Fatalf("expected 4 open assignments across 3 columns, got total=%d cols=%d", board.Total, len(board.Columns))
		}
		if len(board.ByStatus[delegate.StatusOpen]) != 2 ||
			board.ByStatus[delegate.StatusOpen][0].ID != aOpenEarlier.Assignment.ID ||
			board.ByStatus[delegate.StatusOpen][1].ID != aOpenLater.Assignment.ID {
			t.Fatalf("expected open column sorted by earliest deadline first, got %+v", board.ByStatus[delegate.StatusOpen])
		}
		if len(board.ByStatus[delegate.StatusWorking]) != 1 || len(board.ByStatus[delegate.StatusWaiting]) != 1 {
			t.Fatalf("expected 1 working and 1 waiting, got working=%d waiting=%d",
				len(board.ByStatus[delegate.StatusWorking]), len(board.ByStatus[delegate.StatusWaiting]))
		}

		// IncludeClosed includes done & cancelled too.
		fullBoard, err := svc.QueryBoard(acmeCtx, delegate.BoardQuery{IncludeClosed: true})
		if err != nil {
			t.Fatalf("QueryBoard(IncludeClosed): %v", err)
		}
		if fullBoard.Total != 6 || len(fullBoard.Columns) != 6 {
			t.Fatalf("expected 6 total across 6 columns, got total=%d cols=%d", fullBoard.Total, len(fullBoard.Columns))
		}

		// Filter by AssigneeBotID.
		botCBoard, err := svc.QueryBoard(acmeCtx, delegate.BoardQuery{AssigneeBotID: botC})
		if err != nil {
			t.Fatalf("QueryBoard(botC): %v", err)
		}
		if botCBoard.Total != 1 || botCBoard.ByStatus[delegate.StatusOpen][0].ID != aOpenEarlier.Assignment.ID {
			t.Fatalf("expected 1 open assignment for botC, got %+v", botCBoard)
		}

		// Cross-tenant isolation: Globex sees 0 Acme cards and gets 404 on Acme assignment ID.
		globexBoard, err := svc.QueryBoard(globexCtx, delegate.BoardQuery{IncludeClosed: true})
		if err != nil {
			t.Fatalf("QueryBoard(globex): %v", err)
		}
		if globexBoard.Total != 0 {
			t.Fatalf("TENANT LEAK: Globex saw %d Acme board assignments", globexBoard.Total)
		}
		if _, err := svc.GetAssignment(globexCtx, aOpenEarlier.Assignment.ID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ErrNotFound (404) for cross-tenant GetAssignment, got %v", err)
		}
	})

	t.Run("dual_authz_cross_tenant_audit_fail_closed_and_log_hygiene", func(t *testing.T) {
		env := newTestEnv(t)
		env.seedBot(t, acctAcme, botA, "A", "auto")
		env.seedBot(t, acctAcme, botB, "B", "auto")
		env.seedBot(t, acctGlobex, globexBot, "Globex", "auto")

		authz := &fakeAuthorizer{
			allow: map[string]bool{
				"user:owner|acct:" + acctAcme + "|bot|delegate":      true,
				"user:owner|acct:" + acctAcme + "|assignment|write":  true,
				"user:owner|acct:" + acctAcme + "|assignment|read":   true,
				"user:viewer|acct:" + acctAcme + "|assignment|read":  true,
				"user:viewer|acct:" + acctAcme + "|bot|delegate":     false,
				"user:viewer|acct:" + acctAcme + "|assignment|write": false,
			},
		}

		svc, err := delegate.NewService(delegate.Config{
			Assignments:    env.assignments,
			Bots:           env.botRepo,
			BotGrants:      env.grants,
			ChannelMembers: env.channelMembers,
			Clock:          env.clk,
			Audit:          env.audit,
			Authorizer:     authz,
			Logger:         env.logger,
		})
		if err != nil {
			t.Fatalf("NewService: %v", err)
		}
		acmeCtx := ports.WithAccount(context.Background(), acctAcme)

		// 1. Cross-tenant target bot MUST return 404 (ports.ErrNotFound), NOT 403!
		_, err = svc.Delegate(acmeCtx, delegate.DelegateRequest{
			Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester:     delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA},
			AssigneeBotID: globexBot,
			Brief:         "cross tenant probe",
			ActorSubject:  "user:viewer",
		})
		if !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("expected ports.ErrNotFound (404) for cross-tenant target bot, got %v", err)
		}

		// 2. Same-tenant Casbin deny returns ErrForbidden (403).
		_, err = svc.Delegate(acmeCtx, delegate.DelegateRequest{
			Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester:     delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA},
			AssigneeBotID: botB,
			Brief:         "viewer attempt",
			ActorSubject:  "user:viewer",
		})
		if !errors.Is(err, delegate.ErrForbidden) {
			t.Fatalf("expected ErrForbidden (403) for Casbin deny, got %v", err)
		}

		// 3. Same-tenant Casbin allow, but NO bot_grants and NO shared channel -> ErrDelegationNotGranted!
		_, err = svc.Delegate(acmeCtx, delegate.DelegateRequest{
			Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester:     delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA},
			AssigneeBotID: botB,
			Brief:         "owner without grant",
			ActorSubject:  "user:owner",
		})
		if !errors.Is(err, delegate.ErrDelegationNotGranted) {
			t.Fatalf("expected ErrDelegationNotGranted without grant/channel, got %v", err)
		}

		// 4. Add bot_grants(kind='delegate', ref=botB) -> owner succeeds!
		env.seedGrant(t, acctAcme, botA, botB)
		secretBrief := "NEVER_LOG_THIS_SECRET_BRIEF_CONTENT_XYZ"
		res, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester:     delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA, RunID: "run-log-check"},
			AssigneeBotID: botB,
			Brief:         secretBrief,
			ActorSubject:  "user:owner",
		})
		if err != nil {
			t.Fatalf("expected authorized delegate to succeed, got %v", err)
		}

		// 5. Viewer can QueryBoard (assignment:read allowed); unknown subject denied.
		if _, err := svc.QueryBoard(acmeCtx, delegate.BoardQuery{ActorSubject: "user:viewer"}); err != nil {
			t.Fatalf("viewer assignment:read should be allowed: %v", err)
		}
		if _, err := svc.QueryBoard(acmeCtx, delegate.BoardQuery{ActorSubject: "user:nobody"}); !errors.Is(err, delegate.ErrForbidden) {
			t.Fatalf("expected ErrForbidden for unauthorized board read, got %v", err)
		}

		// 6. Audit persistence failure MUST fail closed without persisting assignment!
		svcFailAudit, err := delegate.NewService(delegate.Config{
			Assignments: env.assignments,
			Bots:        env.botRepo,
			BotGrants:   env.grants,
			Clock:       env.clk,
			Audit:       failingAuditRecorder{},
			Logger:      env.logger,
		})
		if err != nil {
			t.Fatalf("NewService(failAudit): %v", err)
		}
		if _, err := svcFailAudit.Delegate(acmeCtx, delegate.DelegateRequest{
			ID:     "01J0FAILAUDIT0000000000001",
			Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester:     delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA},
			AssigneeBotID: botB,
			Brief:         "should not persist",
		}); !errors.Is(err, delegate.ErrAuditFailed) {
			t.Fatalf("expected ErrAuditFailed when audit fails, got %v", err)
		}
		if _, err := svcFailAudit.GetAssignment(acmeCtx, "01J0FAILAUDIT0000000000001"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("assignment persisted despite audit failure!")
		}

		// 7. Policy deny prevents dispatch and writes audit row.
		denyPol := policyFunc(func(_ context.Context, _ ports.PolicyRequest) (ports.PolicyDecision, error) {
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny, Reason: "blocked by cel"}, nil
		})
		denyAudit := loop.NewMemoryAuditRecorder()
		svcDeny, err := delegate.NewService(delegate.Config{
			Assignments: env.assignments,
			Bots:        env.botRepo,
			BotGrants:   env.grants,
			Clock:       env.clk,
			Policy:      denyPol,
			Audit:       denyAudit,
			Logger:      env.logger,
		})
		if err != nil {
			t.Fatalf("NewService(deny): %v", err)
		}
		if _, err := svcDeny.Delegate(acmeCtx, delegate.DelegateRequest{
			ID:     "01J0POLICDENY0000000000001",
			Origin: delegate.OriginPerson, StartingApprovalMode: ports.PolicyModeAuto,
			Requester:     delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA},
			AssigneeBotID: botB,
			Brief:         "denied brief",
		}); !errors.Is(err, delegate.ErrPolicyDenied) {
			t.Fatalf("expected ErrPolicyDenied, got %v", err)
		}
		if len(denyAudit.Entries()) != 1 || denyAudit.Entries()[0].Outcome != "denied" {
			t.Fatalf("expected 1 denied audit entry before refusal, got %+v", denyAudit.Entries())
		}

		// 8. Structured log hygiene: ros.ros_delegate present with required fields, ZERO brief/secret content!
		logs := env.logBuf.String()
		if !strings.Contains(logs, `"msg":"ros.ros_delegate"`) {
			t.Fatalf("expected ros.ros_delegate log event, got: %s", logs)
		}
		for _, field := range []string{`"account_id":"` + acctAcme + `"`, `"bot_id":"` + botA + `"`, `"run_id":"run-log-check"`, `"outcome":"delegated"`} {
			if !strings.Contains(logs, field) {
				t.Fatalf("expected log field %s in ros.ros_delegate logs: %s", field, logs)
			}
		}
		if strings.Contains(logs, secretBrief) {
			t.Fatalf("LOG HYGIENE VIOLATION: brief content leaked into structured logs: %s", logs)
		}
		_ = res
	})

	t.Run("sqlite_bots_store_roundtrip", func(t *testing.T) {
		ctx := context.Background()
		dbFile := filepath.Join(t.TempDir(), "hugo-delegate-bots.db")
		runner, err := migrate.OpenBot(ctx, dbFile)
		if err != nil {
			t.Fatalf("migrate.OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("migrate.Up: %v", err)
		}
		_ = runner.Close()

		clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC))
		st, err := bots.Open(ctx, bots.DialectSQLite, dbFile, bots.WithClock(clk))
		if err != nil {
			t.Fatalf("bots.Open: %v", err)
		}
		t.Cleanup(func() { _ = st.Close() })

		acmeCtx := ports.WithAccount(ctx, acctAcme)
		for _, spec := range []struct{ id, name, mode string }{
			{botA, "Atlas", "ask"},
			{botB, "Bravo", "full"},
		} {
			if err := st.Bots().Put(acmeCtx, bots.Bot{
				ID:           spec.id,
				AccountID:    acctAcme,
				Name:         spec.name,
				Instructions: "hi",
				Models:       bots.JSON(`{"main":{"engine":"fake","model":"m"}}`),
				ApprovalMode: spec.mode,
				MemoryOn:     true,
				CreatedAt:    clk.Now(),
			}); err != nil {
				t.Fatalf("create bot %s: %v", spec.id, err)
			}
		}
		if err := st.BotGrants().Put(acmeCtx, bots.BotGrant{
			ID:        bots.NewULID(clk),
			AccountID: acctAcme,
			BotID:     botA,
			Kind:      "delegate",
			Ref:       botB,
		}); err != nil {
			t.Fatalf("create grant: %v", err)
		}
		botAPtr := botA
		titlePtr := "Root DM"
		if err := st.Conversations().Put(acmeCtx, bots.Conversation{
			ID:        "01J0ACMECNV000000000000001",
			AccountID: acctAcme,
			BotID:     &botAPtr,
			Kind:      "dm",
			Title:     &titlePtr,
			CreatedAt: clk.Now(),
		}); err != nil {
			t.Fatalf("create conversation: %v", err)
		}
		rootRunID := "01J0ACMESQLRUN000000000001"
		if err := st.Runs().Put(acmeCtx, bots.Run{
			ID:             rootRunID,
			AccountID:      acctAcme,
			BotID:          botA,
			ConversationID: "01J0ACMECNV000000000000001",
			Origin:         "user",
			Status:         "running",
			StartedAt:      clk.Now(),
		}); err != nil {
			t.Fatalf("create root run: %v", err)
		}

		svc, err := delegate.NewService(delegate.Config{
			Assignments:    st.Assignments(),
			Bots:           st.Bots(),
			Runs:           st.Runs(),
			BotGrants:      st.BotGrants(),
			ChannelMembers: st.ChannelMembers(),
			Tx:             st,
			Clock:          clk,
		})
		if err != nil {
			t.Fatalf("NewService(sqlite): %v", err)
		}

		del, err := svc.Delegate(acmeCtx, delegate.DelegateRequest{
			RootID:               rootRunID,
			RootRunID:            rootRunID,
			Origin:               delegate.OriginPerson,
			StartingApprovalMode: ports.PolicyModeAsk,
			Requester:            delegate.Party{Kind: delegate.PartyKindBot, ID: botA, BotID: botA, RunID: rootRunID},
			AssigneeBotID:        botB,
			Brief:                "SQLite persisted assignment",
			ArtifactRefs: []delegate.ArtifactRef{
				{BlobID: "blob-1", SHA256: strings.Repeat("a", 64), Name: "spec.txt", SizeBytes: 42},
			},
		})
		if err != nil {
			t.Fatalf("Delegate(sqlite): %v", err)
		}

		board, err := svc.QueryBoard(acmeCtx, delegate.BoardQuery{})
		if err != nil {
			t.Fatalf("QueryBoard(sqlite): %v", err)
		}
		if board.Total != 1 || board.ByStatus[delegate.StatusOpen][0].ID != del.Assignment.ID {
			t.Fatalf("unexpected sqlite board: %+v", board)
		}

		if _, err := svc.CompleteAssignment(acmeCtx, delegate.CompleteAssignmentRequest{
			AssignmentID: del.Assignment.ID,
			Result:       "sqlite ok",
			Usage:        ports.TokenUsage{InputTokens: 40, OutputTokens: 10, TotalTokens: 50},
			CostMicros:   100,
		}); err != nil {
			t.Fatalf("CompleteAssignment(sqlite): %v", err)
		}

		summary, err := svc.UsageByRoot(acmeCtx, rootRunID)
		if err != nil {
			t.Fatalf("UsageByRoot(sqlite): %v", err)
		}
		if summary.TotalTokens.TotalTokens != 50 || summary.TotalCostMicros != 100 {
			t.Fatalf("unexpected sqlite root usage: %+v", summary)
		}
	})
}

type usageSinkFunc func(ctx context.Context, rec delegate.UsageRecord) error

func (f usageSinkFunc) RecordDelegatedUsage(ctx context.Context, rec delegate.UsageRecord) error {
	return f(ctx, rec)
}
