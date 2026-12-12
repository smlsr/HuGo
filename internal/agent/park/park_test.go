// Ticket: RUN-PARK
package park_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	acctAcme   = "acct_acme"
	acctGlobex = "acct_globex"
	botAtlas   = "bot_atlas"
	convOne    = "conv_one"
)

type scriptedDriver struct {
	mu       sync.Mutex
	id       string
	kind     ports.Kind
	models   []ports.ModelInfo
	messages []*ports.Message
	idx      int
	requests []ports.TurnRequest
}

func newScriptedDriver(id string, kind ports.Kind, modelIDs []string, msgs ...*ports.Message) *scriptedDriver {
	infos := make([]ports.ModelInfo, 0, len(modelIDs))
	for _, m := range modelIDs {
		infos = append(infos, ports.ModelInfo{
			ID:            m,
			DisplayName:   m,
			ToolCalls:     true,
			Vision:        true,
			ContextWindow: 128000,
		})
	}
	return &scriptedDriver{
		id:       id,
		kind:     kind,
		models:   infos,
		messages: msgs,
	}
}

func (d *scriptedDriver) Kind() ports.Kind { return d.kind }

func (d *scriptedDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:          d.id,
		DisplayName: d.id,
		Kind:        d.kind,
		Capabilities: ports.EngineCapabilities{
			Streaming:    true,
			ToolCalls:    true,
			Vision:       true,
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
	if len(d.messages) == 0 {
		d.mu.Unlock()
		return nil, errors.New("scriptedDriver: no scripted messages remaining")
	}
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

func (d *scriptedDriver) Calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.requests)
}

func (d *scriptedDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.Clone(d.requests)
}

type policyFunc func(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error)

func (f policyFunc) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return f(ctx, req)
}

type orderRecordingAudit struct {
	mu      sync.Mutex
	onWrite func(loop.AuditEntry)
	inner   *loop.MemoryAuditRecorder
}

func (a *orderRecordingAudit) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	id, err := a.inner.Record(ctx, entry)
	if err == nil && a.onWrite != nil {
		a.mu.Lock()
		a.onWrite(entry)
		a.mu.Unlock()
	}
	return id, err
}

func openFileStack(t *testing.T, dbPath string, clk ports.Clock, providers *telemetry.Providers) (*app.SQLiteStore, *eventlog.Log, *park.SQLiteStore) {
	t.Helper()
	st, err := app.OpenSQLiteStore(context.Background(), dbPath, nil)
	if err != nil {
		t.Fatalf("app.OpenSQLiteStore(%s): %v", dbPath, err)
	}
	cfg := eventlog.Config{
		DeviceID:  "dev-test",
		Clock:     clk,
		Telemetry: providers,
	}
	if providers == nil {
		cfg.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	lg, err := eventlog.New(context.Background(), st.DB(), cfg)
	if err != nil {
		_ = st.Close()
		t.Fatalf("eventlog.New: %v", err)
	}
	cpStore, err := park.NewSQLiteStore(context.Background(), st.DB(), clk)
	if err != nil {
		_ = lg.Close()
		_ = st.Close()
		t.Fatalf("park.NewSQLiteStore: %v", err)
	}
	return st, lg, cpStore
}

func userMessage(text string) ports.Message {
	return ports.Message{
		Role:   ports.RoleUser,
		Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: text}},
	}
}

func assistantToolCallMsg(model string, usage ports.TokenUsage, calls ...ports.ToolCall) *ports.Message {
	blocks := make([]ports.ContentBlock, 0, len(calls)+1)
	blocks = append(blocks, ports.ContentBlock{Kind: ports.BlockKindText, Text: "Working on it."})
	for _, c := range calls {
		cc := c
		blocks = append(blocks, ports.ContentBlock{Kind: ports.BlockKindToolCall, ToolCall: &cc})
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Model:      model,
		StopReason: ports.StopReasonToolUse,
		Usage:      usage,
		Blocks:     blocks,
	}
}

func assistantFinalMsg(model, text string, usage ports.TokenUsage) *ports.Message {
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Model:      model,
		StopReason: ports.StopReasonEndTurn,
		Usage:      usage,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: text}},
	}
}

func listAllEvents(t *testing.T, ctx context.Context, lg *eventlog.Log, botID, convID string) []gen.EventEnvelope {
	t.Helper()
	envs, err := lg.ListAfter(ctx, eventlog.ListFilter{
		BotID:          botID,
		ConversationID: convID,
		SinceSeq:       0,
		Limit:          500,
	})
	if err != nil {
		t.Fatalf("ListAfter: %v", err)
	}
	return envs
}

func assertSubsequence(t *testing.T, got, want []string) {
	t.Helper()
	idx := 0
	for _, item := range got {
		if idx < len(want) && item == want[idx] {
			idx++
		}
	}
	if idx != len(want) {
		t.Fatalf("events=%v missing ordered subsequence %v (matched up to %d)", got, want, idx)
	}
}

// TestAC1_RestartBetweenAskAndAnswerResumesAndFinishes covers AC-1:
// Given a run parked on an approval and hugod restarts, when the answer arrives,
// then the run resumes from the checkpoint and finishes.
func TestAC1_RestartBetweenAskAndAnswerResumesAndFinishes(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	dbPath := filepath.Join(t.TempDir(), "hugod.db")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))

	// --- Boot 1: Execute until run parks on waiting_approval ---
	st1, lg1, cpStore1 := openFileStack(t, dbPath, clk, nil)

	drv1 := newScriptedDriver(
		"eng-pinned",
		ports.KindAPI,
		[]string{"pinned-v1"},
		assistantToolCallMsg(
			"pinned-v1",
			ports.TokenUsage{InputTokens: 12, OutputTokens: 8, TotalTokens: 20},
			ports.ToolCall{ID: "call_send_1", Name: "send_email", Arguments: json.RawMessage(`{"to":"ops@acme.test","body":"deploy ok"}`)},
		),
	)
	otherDrv1 := newScriptedDriver("eng-other", ports.KindHugo, []string{"other-v2"})

	reg1 := registry.New()
	if err := reg1.RegisterDriver("eng-pinned", drv1); err != nil {
		t.Fatalf("RegisterDriver pinned: %v", err)
	}
	if err := reg1.RegisterDriver("eng-other", otherDrv1); err != nil {
		t.Fatalf("RegisterDriver other: %v", err)
	}

	var preRestartCalls atomic.Int32
	tools1 := loop.NewToolRegistry()
	if err := tools1.Register("send_email", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
		preRestartCalls.Add(1)
		return loop.ToolResult{Content: "MUST NOT RUN BEFORE APPROVAL"}, nil
	}, nil, loop.WithActionKind(ports.ActionKindSend)); err != nil {
		t.Fatalf("tools1.Register: %v", err)
	}

	pol1 := ports.NewScriptedPolicy(ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeAsk,
		Kind:    ports.ActionKindSend,
		Reason:  "send requires human approval",
		Step:    "kind",
	})
	mgr1, err := park.NewManager(park.ManagerConfig{
		Store:    cpStore1,
		Events:   lg1,
		Tools:    tools1,
		Policy:   pol1,
		Audit:    loop.NewMemoryAuditRecorder(),
		Registry: reg1,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewManager boot 1: %v", err)
	}

	parkRes, err := mgr1.Execute(ctx, &loop.Run{
		ID:             "run_ac1_restart",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeAsk,
		Models: registry.ModelRoles{
			Main: registry.ModelRef{Engine: "eng-pinned", Model: "pinned-v1", Effort: "medium"},
		},
		Soul:    "Always confirm before sending email.",
		History: []ports.Message{userMessage("Email ops@acme.test that deploy succeeded")},
	})
	if err != nil {
		t.Fatalf("Execute boot 1: %v", err)
	}
	if parkRes.Status != loop.StatusWaitingApproval {
		t.Fatalf("status=%q want %q", parkRes.Status, loop.StatusWaitingApproval)
	}
	if parkRes.WaitID == "" {
		t.Fatal("expected non-empty WaitID when parked on approval")
	}
	if preRestartCalls.Load() != 0 {
		t.Fatalf("tool ran %d times before approval; want 0", preRestartCalls.Load())
	}

	// Simulate full hugod shutdown and restart: close eventlog and SQLite DB completely.
	if err := lg1.Close(); err != nil {
		t.Fatalf("lg1.Close: %v", err)
	}
	if err := st1.Close(); err != nil {
		t.Fatalf("st1.Close: %v", err)
	}

	// Advance clock across restart downtime before the person answers.
	clk.Advance(45 * time.Second)

	// --- Boot 2: Fresh SQLite handle, fresh eventlog, fresh registry, fresh Manager ---
	st2, lg2, cpStore2 := openFileStack(t, dbPath, clk, nil)
	t.Cleanup(func() {
		_ = lg2.Close()
		_ = st2.Close()
	})

	// Verify checkpoint survived the restart and retained pinned model + auth type.
	loadedCP, err := cpStore2.GetByWaitID(ctx, parkRes.WaitID)
	if err != nil {
		t.Fatalf("GetByWaitID after restart: %v", err)
	}
	if loadedCP.RunID != "run_ac1_restart" || loadedCP.Status != loop.StatusWaitingApproval || loadedCP.State != park.StateParked {
		t.Fatalf("loaded checkpoint mismatch: %+v", loadedCP)
	}
	if loadedCP.PinnedModels.Main.Engine != "eng-pinned" || loadedCP.PinnedModels.Main.Model != "pinned-v1" || loadedCP.PinnedModels.Main.Effort != "medium" {
		t.Fatalf("pinned model lost across restart: %+v", loadedCP.PinnedModels)
	}
	if loadedCP.AuthType != string(ports.KindAPI) {
		t.Fatalf("pinned auth type=%q want %q", loadedCP.AuthType, ports.KindAPI)
	}

	drv2 := newScriptedDriver(
		"eng-pinned",
		ports.KindAPI,
		[]string{"pinned-v1"},
		assistantFinalMsg("pinned-v1", "Email sent to ops@acme.test.", ports.TokenUsage{InputTokens: 18, OutputTokens: 7, TotalTokens: 25}),
	)
	otherDrv2 := newScriptedDriver("eng-other", ports.KindHugo, []string{"other-v2"})

	reg2 := registry.New()
	if err := reg2.RegisterDriver("eng-pinned", drv2); err != nil {
		t.Fatalf("RegisterDriver pinned boot 2: %v", err)
	}
	if err := reg2.RegisterDriver("eng-other", otherDrv2); err != nil {
		t.Fatalf("RegisterDriver other boot 2: %v", err)
	}

	var execOrder []string
	var orderMu sync.Mutex
	recordOrder := func(s string) {
		orderMu.Lock()
		execOrder = append(execOrder, s)
		orderMu.Unlock()
	}

	audit2 := &orderRecordingAudit{
		inner: loop.NewMemoryAuditRecorder(),
		onWrite: func(e loop.AuditEntry) {
			recordOrder("audit:" + e.ToolName + ":" + e.Outcome + ":" + string(e.ApprovalAnswer))
		},
	}

	var postRestartCalls atomic.Int32
	tools2 := loop.NewToolRegistry()
	if err := tools2.Register("send_email", func(_ context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		postRestartCalls.Add(1)
		recordOrder("dispatch:" + tc.Call.Name)
		clk.Advance(10 * time.Millisecond)
		return loop.ToolResult{Content: "sent:202", Summary: "Sent email to ops@acme.test"}, nil
	}, nil, loop.WithActionKind(ports.ActionKindSend)); err != nil {
		t.Fatalf("tools2.Register: %v", err)
	}

	mgr2, err := park.NewManager(park.ManagerConfig{
		Store:    cpStore2,
		Events:   lg2,
		Tools:    tools2,
		Policy:   ports.AllowAllPolicy{},
		Audit:    audit2,
		Registry: reg2,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewManager boot 2: %v", err)
	}

	finalRes, err := mgr2.Resume(ctx, park.ResumeRequest{
		WaitID:         parkRes.WaitID,
		IdempotencyKey: "idem-ac1-approve",
		Approval: &ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowOnce,
			Allowed:    true,
			AnsweredBy: "owner@acme.test",
		},
	})
	if err != nil {
		t.Fatalf("Resume boot 2: %v", err)
	}
	if finalRes.Status != loop.StatusDone {
		t.Fatalf("final status=%q want %q", finalRes.Status, loop.StatusDone)
	}
	if finalRes.Steps != 2 {
		t.Fatalf("steps=%d want 2", finalRes.Steps)
	}
	if finalRes.FinalMessage == nil || finalRes.FinalMessage.Text() != "Email sent to ops@acme.test." {
		t.Fatalf("final message=%v want %q", finalRes.FinalMessage, "Email sent to ops@acme.test.")
	}
	if finalRes.Usage.InputTokens != 30 || finalRes.Usage.OutputTokens != 15 || finalRes.Usage.TotalTokens != 45 {
		t.Fatalf("accumulated usage=%+v want in=30 out=15 total=45", finalRes.Usage)
	}
	if postRestartCalls.Load() != 1 {
		t.Fatalf("postRestartCalls=%d want 1", postRestartCalls.Load())
	}
	if otherDrv2.Calls() != 0 {
		t.Fatalf("non-pinned engine received %d calls; want 0", otherDrv2.Calls())
	}
	if drv2.Calls() != 1 {
		t.Fatalf("pinned engine boot 2 calls=%d want 1", drv2.Calls())
	}
	reqs := drv2.Requests()
	if reqs[0].Model != "pinned-v1" || reqs[0].Effort != "medium" {
		t.Fatalf("resumed TurnRequest model/effort=(%q, %q) want (pinned-v1, medium)", reqs[0].Model, reqs[0].Effort)
	}

	// Verify audit row was written strictly before tool dispatch on resume.
	wantOrder := []string{"audit:send_email:allowed:allow_once", "dispatch:send_email"}
	if !slices.Equal(execOrder, wantOrder) {
		t.Fatalf("execution order=%v want %v", execOrder, wantOrder)
	}

	// Verify full ordered event trail across the daemon restart.
	var types []string
	for _, env := range listAllEvents(t, ctx, lg2, botAtlas, convOne) {
		types = append(types, env.Type)
	}
	assertSubsequence(t, types, []string{
		string(gen.EventTypeRunStarted),
		string(gen.EventTypeMessageCreated),
		string(gen.EventTypeApprovalRequested),
		string(gen.EventTypeApprovalAnswered),
		string(gen.EventTypeAuditAppended),
		string(gen.EventTypeToolStarted),
		string(gen.EventTypeToolFinished),
		string(gen.EventTypeMessageCreated),
		string(gen.EventTypeRunFinished),
	})

	// Checkpoint is now terminal and no longer listed among parked runs.
	parked, err := cpStore2.ListParked(ctx, park.ListFilter{})
	if err != nil {
		t.Fatalf("ListParked: %v", err)
	}
	if len(parked) != 0 {
		t.Fatalf("expected 0 parked checkpoints after completion, got %d", len(parked))
	}
}

// TestAC2_PinnedEngineDeletedWhileParkedFailsWithPinnedModelUnavailable covers AC-2:
// Given the pinned engine was deleted while parked, when the answer arrives,
// then the run fails with `pinned_model_unavailable` and does not fall back silently.
func TestAC2_PinnedEngineDeletedWhileParkedFailsWithPinnedModelUnavailable(t *testing.T) {
	parkForAC2 := func(t *testing.T, dbPath string, clk ports.Clock, runID string, roles registry.ModelRoles, reg *registry.Registry) string {
		t.Helper()
		ctx := ports.WithAccount(context.Background(), acctAcme)
		st, lg, cpStore := openFileStack(t, dbPath, clk, nil)
		defer func() {
			_ = lg.Close()
			_ = st.Close()
		}()

		tools := loop.NewToolRegistry()
		_ = tools.Register("deploy", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "deployed"}, nil
		}, nil)

		pol := ports.NewScriptedPolicy(ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindChange,
			Reason:  "confirm deploy",
		})
		mgr, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore,
			Events:   lg,
			Tools:    tools,
			Policy:   pol,
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}
		res, err := mgr.Execute(ctx, &loop.Run{
			ID:             runID,
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Origin:         "user",
			PolicyMode:     ports.PolicyModeAsk,
			Models:         roles,
			History:        []ports.Message{userMessage("deploy release")},
		})
		if err != nil || res.Status != loop.StatusWaitingApproval {
			t.Fatalf("park Execute=(%+v, %v) want waiting_approval", res, err)
		}
		return res.WaitID
	}

	assertPinnedUnavailable := func(t *testing.T, dbPath string, clk ports.Clock, waitID string, regAfter *registry.Registry, fallbackDrv *scriptedDriver) {
		t.Helper()
		ctx := ports.WithAccount(context.Background(), acctAcme)
		st, lg, cpStore := openFileStack(t, dbPath, clk, nil)
		defer func() {
			_ = lg.Close()
			_ = st.Close()
		}()

		var toolRuns atomic.Int32
		tools := loop.NewToolRegistry()
		_ = tools.Register("deploy", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			toolRuns.Add(1)
			return loop.ToolResult{Content: "MUST NOT EXECUTE"}, nil
		}, nil)

		mgr, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore,
			Events:   lg,
			Tools:    tools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: regAfter,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager after restart: %v", err)
		}

		res, resumeErr := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:         waitID,
			IdempotencyKey: "idem-" + waitID,
			Approval: &ports.ApprovalAnswer{
				Kind:       ports.ApprovalAllowOnce,
				Allowed:    true,
				AnsweredBy: "owner@acme.test",
			},
		})
		if !errors.Is(resumeErr, park.ErrPinnedModelUnavailable) {
			t.Fatalf("Resume err=%v want ErrPinnedModelUnavailable", resumeErr)
		}
		if res == nil || res.Status != loop.StatusFailed || res.ErrorCode != park.ErrorCodePinnedModelUnavailable {
			t.Fatalf("Resume res=%+v want failed/%s", res, park.ErrorCodePinnedModelUnavailable)
		}
		if toolRuns.Load() != 0 {
			t.Fatalf("tool executed %d times despite pinned model unavailable; want 0", toolRuns.Load())
		}
		if fallbackDrv != nil && fallbackDrv.Calls() != 0 {
			t.Fatalf("fallback engine was called %d times; must NEVER fall back silently", fallbackDrv.Calls())
		}

		// Confirm run.failed with error_code=pinned_model_unavailable is recorded in event log.
		foundFailed := false
		for _, env := range listAllEvents(t, ctx, lg, botAtlas, convOne) {
			if env.Type != string(gen.EventTypeRunFailed) {
				continue
			}
			var ev gen.RunFailedEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("unmarshal run.failed: %v", err)
			}
			if ev.ErrorCode == park.ErrorCodePinnedModelUnavailable && ev.Status == string(loop.StatusFailed) {
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("expected run.failed event with error_code=%q", park.ErrorCodePinnedModelUnavailable)
		}

		// Idempotent retry with the same key returns the same failed result and error.
		retryRes, retryErr := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:         waitID,
			IdempotencyKey: "idem-" + waitID,
			Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		})
		if !errors.Is(retryErr, park.ErrPinnedModelUnavailable) || retryRes == nil || retryRes.ErrorCode != park.ErrorCodePinnedModelUnavailable {
			t.Fatalf("idempotent retry=(%+v, %v) want ErrPinnedModelUnavailable", retryRes, retryErr)
		}
	}

	t.Run("PinnedEngineDeleted", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "deleted.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 10, 0, 0, time.UTC))

		pinnedDrv := newScriptedDriver("eng-anthropic", ports.KindAPI, []string{"claude-4"},
			assistantToolCallMsg("claude-4", ports.TokenUsage{InputTokens: 10, OutputTokens: 5},
				ports.ToolCall{ID: "c1", Name: "deploy", Arguments: json.RawMessage(`{}`)}),
		)
		regBefore := registry.New()
		_ = regBefore.RegisterDriver("eng-anthropic", pinnedDrv)

		waitID := parkForAC2(t, dbPath, clk, "run_ac2_deleted", registry.ModelRoles{
			Main: registry.ModelRef{Engine: "eng-anthropic", Model: "claude-4"},
		}, regBefore)

		// After restart, eng-anthropic was deleted and only eng-fallback exists.
		fallbackDrv := newScriptedDriver("eng-fallback", ports.KindHugo, []string{"hugo/fast"},
			assistantFinalMsg("hugo/fast", "should never run", ports.TokenUsage{}),
		)
		regAfter := registry.New()
		_ = regAfter.RegisterDriver("eng-fallback", fallbackDrv)

		assertPinnedUnavailable(t, dbPath, clk, waitID, regAfter, fallbackDrv)
	})

	t.Run("PinnedModelRemovedFromEngineCatalog", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "model_removed.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 15, 0, 0, time.UTC))

		pinnedDrv := newScriptedDriver("eng-anthropic", ports.KindAPI, []string{"claude-4"},
			assistantToolCallMsg("claude-4", ports.TokenUsage{InputTokens: 10, OutputTokens: 5},
				ports.ToolCall{ID: "c1", Name: "deploy", Arguments: json.RawMessage(`{}`)}),
		)
		regBefore := registry.New()
		_ = regBefore.RegisterDriver("eng-anthropic", pinnedDrv)

		waitID := parkForAC2(t, dbPath, clk, "run_ac2_model_gone", registry.ModelRoles{
			Main: registry.ModelRef{Engine: "eng-anthropic", Model: "claude-4"},
		}, regBefore)

		// Same engine ID exists, but claude-4 was removed from its model catalog.
		replacementDrv := newScriptedDriver("eng-anthropic", ports.KindAPI, []string{"claude-5"},
			assistantFinalMsg("claude-5", "should never run", ports.TokenUsage{}),
		)
		regAfter := registry.New()
		_ = regAfter.RegisterDriver("eng-anthropic", replacementDrv)

		assertPinnedUnavailable(t, dbPath, clk, waitID, regAfter, replacementDrv)
	})

	t.Run("PinnedAuthTypeChangedWhileParked", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "auth_changed.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 20, 0, 0, time.UTC))

		pinnedDrv := newScriptedDriver("eng-primary", ports.KindAPI, []string{"model-x"},
			assistantToolCallMsg("model-x", ports.TokenUsage{InputTokens: 10, OutputTokens: 5},
				ports.ToolCall{ID: "c1", Name: "deploy", Arguments: json.RawMessage(`{}`)}),
		)
		regBefore := registry.New()
		_ = regBefore.RegisterDriver("eng-primary", pinnedDrv)

		waitID := parkForAC2(t, dbPath, clk, "run_ac2_auth_changed", registry.ModelRoles{
			Main: registry.ModelRef{Engine: "eng-primary", Model: "model-x"},
		}, regBefore)

		// Engine ID and model match, but auth type switched from KindAPI to KindSubscription.
		switchedDrv := newScriptedDriver("eng-primary", ports.KindSubscription, []string{"model-x"},
			assistantFinalMsg("model-x", "should never run", ports.TokenUsage{}),
		)
		regAfter := registry.New()
		_ = regAfter.RegisterDriver("eng-primary", switchedDrv)

		assertPinnedUnavailable(t, dbPath, clk, waitID, regAfter, switchedDrv)
	})

	t.Run("PinnedUpkeepEngineDeletedNoSilentFallback", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "upkeep_deleted.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 25, 0, 0, time.UTC))

		mainDrv := newScriptedDriver("eng-main", ports.KindAPI, []string{"main-1"},
			assistantToolCallMsg("main-1", ports.TokenUsage{InputTokens: 10, OutputTokens: 5},
				ports.ToolCall{ID: "c1", Name: "deploy", Arguments: json.RawMessage(`{}`)}),
		)
		upkeepDrv := newScriptedDriver("eng-cheap", ports.KindHugo, []string{"cheap-1"})
		regBefore := registry.New()
		_ = regBefore.RegisterDriver("eng-main", mainDrv)
		_ = regBefore.RegisterDriver("eng-cheap", upkeepDrv)

		waitID := parkForAC2(t, dbPath, clk, "run_ac2_upkeep_gone", registry.ModelRoles{
			Main:   registry.ModelRef{Engine: "eng-main", Model: "main-1"},
			Upkeep: &registry.ModelRef{Engine: "eng-cheap", Model: "cheap-1"},
		}, regBefore)

		// After restart, eng-main exists, but the explicitly pinned eng-cheap was deleted.
		mainDrvAfter := newScriptedDriver("eng-main", ports.KindAPI, []string{"main-1"},
			assistantFinalMsg("main-1", "should never run", ports.TokenUsage{}),
		)
		regAfter := registry.New()
		_ = regAfter.RegisterDriver("eng-main", mainDrvAfter)

		assertPinnedUnavailable(t, dbPath, clk, waitID, regAfter, mainDrvAfter)
	})
}

// TestAC3_SettingsChangedWaitingUserIdempotencyAndSafetyInvariants covers AC-3 and all
// remaining RUN-PARK deliverables and invariants:
// settings changed while parked, waiting_user (ask_user, request_secret without secret leakage,
// request_sign_in), approval denial across restart, multi-call chained parks, idempotency &
// concurrent resume race safety, tenant isolation, fail-closed audit, cancel while parked,
// step-limit preservation across restarts, and OTel metrics/traces/run.run_park logging.
func TestAC3_SettingsChangedWaitingUserIdempotencyAndSafetyInvariants(t *testing.T) {
	t.Run("SettingsChangedWhileParkedAreIgnoredByResumedRun", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		dbPath := filepath.Join(t.TempDir(), "settings_changed.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))

		// Boot 1: Save initial bot settings in SQLite bots repo and run until parked.
		st1, lg1, cpStore1 := openFileStack(t, dbPath, clk, nil)
		botRepo1 := st1.Repos().Bots
		if err := botRepo1.Put(ctx, app.BotRecord{
			ID:           botAtlas,
			AccountID:    acctAcme,
			Name:         "Atlas",
			Instructions: "ORIGINAL_PINNED_INSTRUCTIONS",
			ModelsJSON:   `{"main":{"engine":"eng-a","model":"model-a"}}`,
			ApprovalMode: string(ports.PolicyModeAsk),
			MemoryOn:     true,
			Version:      1,
		}); err != nil {
			t.Fatalf("botRepo1.Put: %v", err)
		}

		// Step 1 calls an untrusted tool (taints run), then calls send_msg (parks on approval).
		drvA1 := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 10, OutputTokens: 6},
				ports.ToolCall{ID: "c_fetch", Name: "fetch_page", Arguments: json.RawMessage(`{"url":"https://example.test"}`)},
				ports.ToolCall{ID: "c_send", Name: "send_msg", Arguments: json.RawMessage(`{"text":"hi"}`)},
			),
		)
		reg1 := registry.New()
		_ = reg1.RegisterDriver("eng-a", drvA1)

		tools1 := loop.NewToolRegistry()
		_ = tools1.Register("fetch_page", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "page body", Untrusted: true, Source: "browser"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true})
		_ = tools1.Register("send_msg", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "sent"}, nil
		}, nil, loop.WithActionKind(ports.ActionKindSend))

		pol1 := policyFunc(func(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
			if req.Call.Name == "send_msg" {
				return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend, Reason: "ask"}, nil
			}
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: req.Kind}, nil
		})

		mgr1, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore1,
			Events:   lg1,
			Tools:    tools1,
			Policy:   pol1,
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg1,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager boot 1: %v", err)
		}

		parkRes, err := mgr1.Execute(ctx, &loop.Run{
			ID:             "run_settings_change",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Origin:         "user",
			PolicyMode:     ports.PolicyModeAsk,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			Soul:           "ORIGINAL_PINNED_INSTRUCTIONS",
			History:        []ports.Message{userMessage("read page and send msg")},
		})
		if err != nil || parkRes.Status != loop.StatusWaitingApproval {
			t.Fatalf("Execute=(%+v, %v) want waiting_approval", parkRes, err)
		}

		// User changes ALL bot settings while run is parked: different engine/model,
		// different instructions, different approval mode (full!).
		if err := botRepo1.Put(ctx, app.BotRecord{
			ID:           botAtlas,
			AccountID:    acctAcme,
			Name:         "Atlas",
			Instructions: "NEW_UNPINNED_INSTRUCTIONS",
			ModelsJSON:   `{"main":{"engine":"eng-b","model":"model-b"}}`,
			ApprovalMode: string(ports.PolicyModeFull),
			MemoryOn:     false,
			Version:      2,
		}); err != nil {
			t.Fatalf("botRepo1.Put v2: %v", err)
		}

		_ = lg1.Close()
		_ = st1.Close()

		// Boot 2: Both eng-a and eng-b exist. Resumed run triggers one more tool call on step 2
		// so we can verify PolicyMode and sticky Tainted were preserved across restart.
		st2, lg2, cpStore2 := openFileStack(t, dbPath, clk, nil)
		defer func() {
			_ = lg2.Close()
			_ = st2.Close()
		}()

		drvA2 := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 15, OutputTokens: 5},
				ports.ToolCall{ID: "c_followup", Name: "write_note", Arguments: json.RawMessage(`{"text":"done"}`)},
			),
			assistantFinalMsg("model-a", "Finished on pinned settings.", ports.TokenUsage{InputTokens: 12, OutputTokens: 4}),
		)
		drvB2 := newScriptedDriver("eng-b", ports.KindHugo, []string{"model-b"},
			assistantFinalMsg("model-b", "MUST NOT BE CALLED", ports.TokenUsage{}),
		)
		reg2 := registry.New()
		_ = reg2.RegisterDriver("eng-a", drvA2)
		_ = reg2.RegisterDriver("eng-b", drvB2)

		tools2 := loop.NewToolRegistry()
		_ = tools2.Register("send_msg", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "sent"}, nil
		}, nil, loop.WithActionKind(ports.ActionKindSend))
		_ = tools2.Register("write_note", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "noted"}, nil
		}, nil)

		var observedMode ports.PolicyMode
		var observedTaint bool
		pol2 := policyFunc(func(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
			observedMode = req.Mode
			observedTaint = req.Tainted
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: req.Kind}, nil
		})

		mgr2, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore2,
			Events:   lg2,
			Tools:    tools2,
			Policy:   pol2,
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg2,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager boot 2: %v", err)
		}

		res2, err := mgr2.Resume(ctx, park.ResumeRequest{
			WaitID:   parkRes.WaitID,
			Approval: &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		})
		if err != nil || res2.Status != loop.StatusDone {
			t.Fatalf("Resume=(%+v, %v) want done", res2, err)
		}
		if drvB2.Calls() != 0 {
			t.Fatalf("updated bot engine eng-b received %d calls; want 0", drvB2.Calls())
		}
		if drvA2.Calls() != 2 {
			t.Fatalf("pinned engine eng-a calls=%d want 2", drvA2.Calls())
		}
		// Verify original standing instructions were preserved and new instructions were NOT loaded.
		var sysText strings.Builder
		for _, b := range drvA2.Requests()[0].System {
			sysText.WriteString(b.Text)
		}
		if !strings.Contains(sysText.String(), "ORIGINAL_PINNED_INSTRUCTIONS") {
			t.Fatalf("resumed system prompt lost original pinned instructions: %s", sysText.String())
		}
		if strings.Contains(sysText.String(), "NEW_UNPINNED_INSTRUCTIONS") {
			t.Fatalf("resumed system prompt picked up modified instructions: %s", sysText.String())
		}
		// Verify pinned PolicyMode (ask, NOT new full) and sticky Tainted=true survived restart.
		if observedMode != ports.PolicyModeAsk {
			t.Fatalf("resumed policy mode=%q want pinned %q", observedMode, ports.PolicyModeAsk)
		}
		if !observedTaint {
			t.Fatal("sticky taint was lost across park/restart/resume")
		}
	})

	t.Run("WaitingUserQuestionSecretAndSignInAcrossRestart", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		dbPath := filepath.Join(t.TempDir(), "waiting_user.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 10, 0, 0, time.UTC))

		// Sub-flow 1: ask_user + request_secret across restart; verify zero secret leakage.
		st1, lg1, cpStore1 := openFileStack(t, dbPath, clk, nil)
		drv1 := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 9, OutputTokens: 4},
				ports.ToolCall{ID: "q_call_1", Name: "request_secret", Arguments: json.RawMessage(`{"name":"STRIPE_KEY"}`)},
			),
		)
		reg1 := registry.New()
		_ = reg1.RegisterDriver("eng-a", drv1)

		tools1 := loop.NewToolRegistry()
		_ = tools1.Register("request_secret", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{}, park.NewWaitUserError(park.WaitUserRequest{
				WaitID: "q_secret_1",
				Kind:   park.WaitKindSecret,
				Prompt: "Enter STRIPE_KEY (do not reveal SUPER_SECRET_LIVE_999)",
			})
		}, nil)

		mgr1, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore1,
			Events:   lg1,
			Tools:    tools1,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg1,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		parkRes, err := mgr1.Execute(ctx, &loop.Run{
			ID:             "run_wait_user",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			History:        []ports.Message{userMessage("configure stripe with SUPER_SECRET_LIVE_999")},
			Secrets:        []contextasm.NamedSecret{{Name: "STRIPE_KEY", Value: "SUPER_SECRET_LIVE_999"}},
		})
		if err != nil || parkRes.Status != loop.StatusWaitingUser || parkRes.WaitID != "q_secret_1" {
			t.Fatalf("Execute=(%+v, %v) want waiting_user/q_secret_1", parkRes, err)
		}

		// Inspect raw SQLite row to guarantee the secret value was NEVER persisted in run_checkpoints.
		var rawPayload string
		if err := st1.DB().QueryRowContext(ctx, `SELECT payload_json FROM run_checkpoints WHERE run_id = ?1`, "run_wait_user").Scan(&rawPayload); err != nil {
			t.Fatalf("query raw payload: %v", err)
		}
		if strings.Contains(rawPayload, "SUPER_SECRET_LIVE_999") {
			t.Fatal("raw secret value leaked into persisted SQLite checkpoint payload")
		}

		_ = lg1.Close()
		_ = st1.Close()

		// Restart and resume with only the SecretRefName (never the secret value).
		st2, lg2, cpStore2 := openFileStack(t, dbPath, clk, nil)
		defer func() {
			_ = lg2.Close()
			_ = st2.Close()
		}()

		drv2 := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantFinalMsg("model-a", "Using stored secret reference STRIPE_KEY.", ports.TokenUsage{InputTokens: 11, OutputTokens: 6}),
		)
		reg2 := registry.New()
		_ = reg2.RegisterDriver("eng-a", drv2)

		mgr2, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore2,
			Events:   lg2,
			Tools:    loop.NewToolRegistry(),
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg2,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager boot 2: %v", err)
		}

		res2, err := mgr2.Resume(ctx, park.ResumeRequest{
			WaitID: "q_secret_1",
			User: &park.UserAnswer{
				SecretRefName: "STRIPE_KEY",
				AnsweredBy:    "owner@acme.test",
			},
			Secrets: []contextasm.NamedSecret{{Name: "STRIPE_KEY", Value: "SUPER_SECRET_LIVE_999"}},
		})
		if err != nil || res2.Status != loop.StatusDone {
			t.Fatalf("Resume=(%+v, %v) want done", res2, err)
		}

		var evTypes []string
		for _, env := range listAllEvents(t, ctx, lg2, botAtlas, convOne) {
			if strings.Contains(string(env.Data), "SUPER_SECRET_LIVE_999") {
				t.Fatalf("secret leaked into event %s", env.Type)
			}
			evTypes = append(evTypes, env.Type)
		}
		assertSubsequence(t, evTypes, []string{
			string(gen.EventTypeQuestionAsked),
			string(gen.EventTypeQuestionAnswered),
			string(gen.EventTypeToolFinished),
			string(gen.EventTypeRunFinished),
		})

		// Sub-flow 2: request_sign_in parks in waiting_user and emits signin.requested / signin.finished.
		signDrv := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 6, OutputTokens: 4},
				ports.ToolCall{ID: "signin_call_1", Name: "request_sign_in", Arguments: json.RawMessage(`{"site":"github.com"}`)},
			),
			assistantFinalMsg("model-a", "Signed in to github.com.", ports.TokenUsage{InputTokens: 8, OutputTokens: 4}),
		)
		signReg := registry.New()
		_ = signReg.RegisterDriver("eng-a", signDrv)
		signTools := loop.NewToolRegistry()
		_ = signTools.Register("request_sign_in", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{}, park.NewWaitUserError(park.WaitUserRequest{
				WaitID:     "signin_req_1",
				Kind:       park.WaitKindSignIn,
				Site:       "github.com",
				ComputerID: "comp_1",
				Summary:    "Sign in to GitHub",
			})
		}, nil)
		signMgr, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore2,
			Events:   lg2,
			Tools:    signTools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: signReg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager sign-in: %v", err)
		}
		signPark, err := signMgr.Execute(ctx, &loop.Run{
			ID: "run_signin", AccountID: acctAcme, BotID: botAtlas, ConversationID: "conv_signin",
			Models:  registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			History: []ports.Message{userMessage("open github")},
		})
		if err != nil || signPark.Status != loop.StatusWaitingUser || signPark.WaitKind != park.WaitKindSignIn {
			t.Fatalf("sign-in park=(%+v, %v)", signPark, err)
		}
		signDone, err := signMgr.Resume(ctx, park.ResumeRequest{
			RunID:          "run_signin",
			IdempotencyKey: "k-signin-1",
			User:           &park.UserAnswer{Text: "signed in", AnsweredBy: "owner@acme.test"},
		})
		if err != nil || signDone.Status != loop.StatusDone {
			t.Fatalf("sign-in resume=(%+v, %v)", signDone, err)
		}
		var signEvTypes []string
		for _, env := range listAllEvents(t, ctx, lg2, botAtlas, "conv_signin") {
			signEvTypes = append(signEvTypes, env.Type)
		}
		assertSubsequence(t, signEvTypes, []string{
			string(gen.EventTypeSigninRequested),
			string(gen.EventTypeSigninFinished),
			string(gen.EventTypeRunFinished),
		})
	})

	t.Run("ApprovalDeniedAndChainedThreeCallStepAcrossRestarts", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		dbPath := filepath.Join(t.TempDir(), "chained.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 20, 0, 0, time.UTC))

		st, lg, cpStore := openFileStack(t, dbPath, clk, nil)
		defer func() {
			_ = lg.Close()
			_ = st.Close()
		}()

		drv := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 10, OutputTokens: 10},
				ports.ToolCall{ID: "c1", Name: "op", Arguments: json.RawMessage(`{"n":1}`)},
				ports.ToolCall{ID: "c2", Name: "op", Arguments: json.RawMessage(`{"n":2}`)},
				ports.ToolCall{ID: "c3", Name: "op", Arguments: json.RawMessage(`{"n":3}`)},
			),
			assistantFinalMsg("model-a", "Handled 1 allowed, 2 denied, 3 allowed.", ports.TokenUsage{InputTokens: 10, OutputTokens: 5}),
		)
		reg := registry.New()
		_ = reg.RegisterDriver("eng-a", drv)

		var executed []string
		tools := loop.NewToolRegistry()
		_ = tools.Register("op", func(_ context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
			executed = append(executed, tc.Call.ID)
			return loop.ToolResult{Content: "ok:" + tc.Call.ID}, nil
		}, nil)

		pol := policyFunc(func(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange}, nil
		})
		auditRec := loop.NewMemoryAuditRecorder()

		mgr, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore,
			Events:   lg,
			Tools:    tools,
			Policy:   pol,
			Audit:    auditRec,
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		// Park 1 (c1)
		r1, err := mgr.Execute(ctx, &loop.Run{
			ID:             "run_chained",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			History:        []ports.Message{userMessage("run 3 ops")},
		})
		if err != nil || r1.Status != loop.StatusWaitingApproval {
			t.Fatalf("park 1=(%+v, %v)", r1, err)
		}

		// Resume 1 (allow c1) -> parks on c2 with unique WaitID
		r2, err := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:         r1.WaitID,
			IdempotencyKey: "k-c1",
			Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		})
		if err != nil || r2.Status != loop.StatusWaitingApproval || r2.WaitID == r1.WaitID {
			t.Fatalf("park 2=(%+v, %v) want distinct waiting_approval", r2, err)
		}

		// Idempotent retry of c1 while parked on c2 returns cached r2 without double-executing c1!
		r2Retry, err := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:         r1.WaitID,
			IdempotencyKey: "k-c1",
			Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		})
		if err != nil || r2Retry.WaitID != r2.WaitID {
			t.Fatalf("c1 idempotent retry=(%+v, %v) want waitID=%s", r2Retry, err, r2.WaitID)
		}

		// Resume 2 (deny c2) -> c2 must NOT run -> parks on c3 with distinct WaitID!
		r3, err := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:         r2.WaitID,
			IdempotencyKey: "k-c2",
			Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalDeny, Allowed: false, Note: "skip second"},
		})
		if err != nil || r3.Status != loop.StatusWaitingApproval || r3.WaitID == r2.WaitID || r3.WaitID == r1.WaitID {
			t.Fatalf("park 3=(%+v, %v) want third distinct waiting_approval", r3, err)
		}

		// Resume 3 (allow c3) -> finishes run!
		r4, err := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:         r3.WaitID,
			IdempotencyKey: "k-c3",
			Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		})
		if err != nil || r4.Status != loop.StatusDone {
			t.Fatalf("final resume=(%+v, %v) want done", r4, err)
		}

		wantExec := []string{"c1", "c3"}
		if !slices.Equal(executed, wantExec) {
			t.Fatalf("executed calls=%v want %v", executed, wantExec)
		}

		// Re-answering an already-answered wait with a different key returns ErrAlreadyResumed.
		if _, dupErr := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:         r1.WaitID,
			IdempotencyKey: "different-key",
			Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		}); !errors.Is(dupErr, park.ErrAlreadyResumed) {
			t.Fatalf("duplicate answer err=%v want ErrAlreadyResumed", dupErr)
		}
	})

	t.Run("ConcurrentResumeTenantIsolationCancelAuditFailAndStepLimit", func(t *testing.T) {
		ctxAcme := ports.WithAccount(context.Background(), acctAcme)
		ctxGlobex := ports.WithAccount(context.Background(), acctGlobex)
		dbPath := filepath.Join(t.TempDir(), "safety.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC))

		st, lg, cpStore := openFileStack(t, dbPath, clk, nil)
		defer func() {
			_ = lg.Close()
			_ = st.Close()
		}()

		drv := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 5, OutputTokens: 3},
				ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{}`)}),
			assistantFinalMsg("model-a", "done", ports.TokenUsage{InputTokens: 5, OutputTokens: 3}),
		)
		reg := registry.New()
		_ = reg.RegisterDriver("eng-a", drv)

		var toolCount atomic.Int32
		tools := loop.NewToolRegistry()
		_ = tools.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			toolCount.Add(1)
			return loop.ToolResult{Content: "pong"}, nil
		}, nil)

		pol := policyFunc(func(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange}, nil
		})
		auditRec := loop.NewMemoryAuditRecorder()

		mgr, err := park.NewManager(park.ManagerConfig{
			Store:    cpStore,
			Events:   lg,
			Tools:    tools,
			Policy:   pol,
			Audit:    auditRec,
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		// Park a run under acct_acme.
		rPark, err := mgr.Execute(ctxAcme, &loop.Run{
			ID:             "run_race",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			History:        []ports.Message{userMessage("ping")},
		})
		if err != nil || rPark.Status != loop.StatusWaitingApproval {
			t.Fatalf("Execute=(%+v, %v)", rPark, err)
		}

		// Cross-tenant isolation: acct_globex must see ErrNotFound (404), never acct_acme's checkpoint.
		if _, err := mgr.Get(ctxGlobex, "run_race"); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Get err=%v want ErrNotFound", err)
		}
		if _, err := mgr.GetByWaitID(ctxGlobex, rPark.WaitID); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant GetByWaitID err=%v want ErrNotFound", err)
		}
		if _, err := mgr.Resume(ctxGlobex, park.ResumeRequest{
			WaitID:   rPark.WaitID,
			Approval: &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		}); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("cross-tenant Resume err=%v want ErrNotFound", err)
		}
		// Cross-tenant Save with colliding run_id returns ErrConflict.
		if err := cpStore.Save(ctxGlobex, park.Checkpoint{
			RunID:          "run_race",
			AccountID:      acctGlobex,
			BotID:          "bot_globex",
			ConversationID: "conv_g",
			Status:         loop.StatusWaitingApproval,
			WaitID:         "wait_globex_1",
			PinnedModels:   registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			PendingCall:    ports.ToolCall{ID: "cg", Name: "echo"},
		}); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("cross-tenant Save err=%v want ErrConflict", err)
		}

		// Concurrent Resume race: 4 goroutines answer simultaneously; exactly 1 wins.
		var wg sync.WaitGroup
		var wins, conflicts atomic.Int32
		for i := 0; i < 4; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				res, rErr := mgr.Resume(ctxAcme, park.ResumeRequest{
					WaitID:         rPark.WaitID,
					IdempotencyKey: fmt.Sprintf("race-key-%d", idx),
					Approval:       &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
				})
				if rErr == nil && res != nil && res.Status == loop.StatusDone {
					wins.Add(1)
				} else if errors.Is(rErr, park.ErrAlreadyResumed) {
					conflicts.Add(1)
				} else {
					t.Errorf("goroutine %d unexpected result=(%+v, %v)", idx, res, rErr)
				}
			}(i)
		}
		wg.Wait()
		if wins.Load() != 1 || conflicts.Load() != 3 || toolCount.Load() != 1 {
			t.Fatalf("wins=%d conflicts=%d toolCount=%d want 1, 3, 1", wins.Load(), conflicts.Load(), toolCount.Load())
		}

		// Cancel while parked.
		drvCancel := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 4, OutputTokens: 2},
				ports.ToolCall{ID: "cc", Name: "echo", Arguments: json.RawMessage(`{}`)}),
		)
		regCancel := registry.New()
		_ = regCancel.RegisterDriver("eng-a", drvCancel)
		mgrCancel, _ := park.NewManager(park.ManagerConfig{
			Store: cpStore, Events: lg, Tools: tools, Policy: pol, Audit: auditRec, Registry: regCancel, Clock: clk,
		})
		rToCancel, err := mgrCancel.Execute(ctxAcme, &loop.Run{
			ID: "run_to_cancel", AccountID: acctAcme, BotID: botAtlas, ConversationID: convOne,
			Models:  registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			History: []ports.Message{userMessage("cancel me")},
		})
		if err != nil || rToCancel.Status != loop.StatusWaitingApproval {
			t.Fatalf("park for cancel=(%+v, %v)", rToCancel, err)
		}
		cRes, err := mgrCancel.Cancel(ctxAcme, "run_to_cancel", "user clicked cancel")
		if err != nil || cRes.Status != loop.StatusCancelled {
			t.Fatalf("Cancel=(%+v, %v) want cancelled", cRes, err)
		}
		if _, err := mgrCancel.Resume(ctxAcme, park.ResumeRequest{
			WaitID:   rToCancel.WaitID,
			Approval: &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		}); !errors.Is(err, park.ErrAlreadyResumed) {
			t.Fatalf("resume after cancel err=%v want ErrAlreadyResumed", err)
		}

		// Audit failure fail-closed on resume (tool MUST NOT execute).
		drvAudit := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 4, OutputTokens: 2},
				ports.ToolCall{ID: "ca", Name: "echo", Arguments: json.RawMessage(`{}`)}),
		)
		regAudit := registry.New()
		_ = regAudit.RegisterDriver("eng-a", drvAudit)
		auditFailRec := loop.NewMemoryAuditRecorder()
		var auditFailToolCalls atomic.Int32
		toolsAudit := loop.NewToolRegistry()
		_ = toolsAudit.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			auditFailToolCalls.Add(1)
			return loop.ToolResult{Content: "MUST NOT RUN"}, nil
		}, nil)
		mgrAudit, _ := park.NewManager(park.ManagerConfig{
			Store: cpStore, Events: lg, Tools: toolsAudit, Policy: pol, Audit: auditFailRec, Registry: regAudit, Clock: clk,
		})
		rAudit, err := mgrAudit.Execute(ctxAcme, &loop.Run{
			ID: "run_audit_fail", AccountID: acctAcme, BotID: botAtlas, ConversationID: convOne,
			Models:  registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			History: []ports.Message{userMessage("audit fail")},
		})
		if err != nil || rAudit.Status != loop.StatusWaitingApproval {
			t.Fatalf("park for audit fail=(%+v, %v)", rAudit, err)
		}
		auditFailRec.SetNextError(errors.New("disk full"))
		afRes, afErr := mgrAudit.Resume(ctxAcme, park.ResumeRequest{
			WaitID:   rAudit.WaitID,
			Approval: &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		})
		if !errors.Is(afErr, loop.ErrAuditFailed) || afRes == nil || afRes.ErrorCode != "audit_failed" {
			t.Fatalf("audit fail resume=(%+v, %v) want ErrAuditFailed", afRes, afErr)
		}
		if auditFailToolCalls.Load() != 0 {
			t.Fatalf("tool ran %d times when audit failed; want 0", auditFailToolCalls.Load())
		}

		// Step limit preserved across park/resume (MaxSteps=1: step 0 parks, resume exhausts step limit).
		drvLimit := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 4, OutputTokens: 2},
				ports.ToolCall{ID: "cl", Name: "echo", Arguments: json.RawMessage(`{}`)}),
		)
		regLimit := registry.New()
		_ = regLimit.RegisterDriver("eng-a", drvLimit)
		mgrLimit, _ := park.NewManager(park.ManagerConfig{
			Store: cpStore, Events: lg, Tools: tools, Policy: pol, Audit: loop.NewMemoryAuditRecorder(), Registry: regLimit, Clock: clk,
		})
		rLim, err := mgrLimit.Execute(ctxAcme, &loop.Run{
			ID: "run_step_limit", AccountID: acctAcme, BotID: botAtlas, ConversationID: convOne,
			Models:   registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			MaxSteps: 1,
			History:  []ports.Message{userMessage("one step max")},
		})
		if err != nil || rLim.Status != loop.StatusWaitingApproval {
			t.Fatalf("park for step limit=(%+v, %v)", rLim, err)
		}
		limRes, limErr := mgrLimit.Resume(ctxAcme, park.ResumeRequest{
			WaitID:   rLim.WaitID,
			Approval: &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
		})
		if !errors.Is(limErr, loop.ErrStepLimit) || limRes == nil || limRes.ErrorCode != "step_limit" {
			t.Fatalf("step limit resume=(%+v, %v) want ErrStepLimit", limRes, limErr)
		}
	})

	t.Run("TelemetryMetricsSpansAndStructuredRunParkLogs", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		manualReader := sdkmetric.NewManualReader()
		spanExp := tracetest.NewInMemoryExporter()
		var logBuf bytes.Buffer

		providers, err := telemetry.Setup(
			ctx,
			"hugod",
			telemetry.WithMetricReader(manualReader),
			telemetry.WithSpanExporter(spanExp),
			telemetry.WithLogWriter(&logBuf),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithSetGlobal(false),
		)
		if err != nil {
			t.Fatalf("telemetry.Setup: %v", err)
		}
		defer func() { _ = providers.Shutdown(context.Background()) }()

		dbPath := filepath.Join(t.TempDir(), "otel.db")
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 45, 0, 0, time.UTC))
		st, lg, cpStore := openFileStack(t, dbPath, clk, providers)
		defer func() {
			_ = lg.Close()
			_ = st.Close()
		}()

		drv := newScriptedDriver("eng-a", ports.KindAPI, []string{"model-a"},
			assistantToolCallMsg("model-a", ports.TokenUsage{InputTokens: 6, OutputTokens: 4},
				ports.ToolCall{ID: "c_otel", Name: "echo", Arguments: json.RawMessage(`{}`)}),
			assistantFinalMsg("model-a", "All done.", ports.TokenUsage{InputTokens: 8, OutputTokens: 3}),
		)
		reg := registry.New()
		_ = reg.RegisterDriver("eng-a", drv)

		tools := loop.NewToolRegistry()
		_ = tools.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			clk.Advance(100 * time.Millisecond)
			return loop.ToolResult{Content: "ok TOP_SECRET_KEY_12345"}, nil
		}, nil)

		pol := ports.NewScriptedPolicy(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange})
		mgr, err := park.NewManager(park.ManagerConfig{
			Store:     cpStore,
			Events:    lg,
			Tools:     tools,
			Policy:    pol,
			Audit:     loop.NewMemoryAuditRecorder(),
			Registry:  reg,
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("NewManager: %v", err)
		}

		pRes, err := mgr.Execute(ctx, &loop.Run{
			ID: "run_otel", AccountID: acctAcme, BotID: botAtlas, ConversationID: convOne,
			Models:  registry.ModelRoles{Main: registry.ModelRef{Engine: "eng-a", Model: "model-a"}},
			History: []ports.Message{userMessage("PRIVATE_MESSAGE_DO_NOT_LOG")},
			Secrets: []contextasm.NamedSecret{{Name: "API_KEY", Value: "TOP_SECRET_KEY_12345"}},
		})
		if err != nil || pRes.Status != loop.StatusWaitingApproval {
			t.Fatalf("Execute=(%+v, %v)", pRes, err)
		}

		fRes, err := mgr.Resume(ctx, park.ResumeRequest{
			WaitID:   pRes.WaitID,
			Approval: &ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true},
			Secrets:  []contextasm.NamedSecret{{Name: "API_KEY", Value: "TOP_SECRET_KEY_12345"}},
		})
		if err != nil || fRes.Status != loop.StatusDone {
			t.Fatalf("Resume=(%+v, %v)", fRes, err)
		}

		var rm metricdata.ResourceMetrics
		if err := manualReader.Collect(ctx, &rm); err != nil {
			t.Fatalf("Collect: %v", err)
		}
		var svcVersion string
		for _, kv := range rm.Resource.Attributes() {
			if kv.Key == attribute.Key("service.version") {
				svcVersion = kv.Value.AsString()
			}
		}
		if svcVersion != buildinfo.FullVersion() {
			t.Fatalf("service.version=%q want %q", svcVersion, buildinfo.FullVersion())
		}

		var sawRuns, sawDur, sawTools bool
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				switch m.Name {
				case telemetry.MetricRuns:
					sawRuns = true
					for _, dp := range m.Data.(metricdata.Sum[int64]).DataPoints {
						for _, kv := range dp.Attributes.ToSlice() {
							if telemetry.IsForbiddenMetricAttrKey(string(kv.Key)) {
								t.Fatalf("forbidden metric attr %q on %s", kv.Key, m.Name)
							}
						}
					}
				case telemetry.MetricRunDuration:
					sawDur = true
				case telemetry.MetricToolCalls:
					sawTools = true
				}
			}
		}
		if !sawRuns || !sawDur || !sawTools {
			t.Fatalf("missing metrics: runs=%v dur=%v tools=%v", sawRuns, sawDur, sawTools)
		}

		if err := providers.TracerProvider.ForceFlush(ctx); err != nil {
			t.Fatalf("ForceFlush: %v", err)
		}
		spans := map[string]bool{}
		for _, sp := range spanExp.GetSpans() {
			spans[sp.Name] = true
		}
		for _, want := range []string{"run.execute", "run.resume", "run.model_turn", "run.policy_decide", "run.tool_dispatch"} {
			if !spans[want] {
				t.Fatalf("missing span %q; got %v", want, spans)
			}
		}

		rawLogs := logBuf.String()
		if strings.Contains(rawLogs, "TOP_SECRET_KEY_12345") {
			t.Fatal("secret leaked into structured logs")
		}
		if strings.Contains(rawLogs, "PRIVATE_MESSAGE_DO_NOT_LOG") {
			t.Fatal("message content leaked into structured logs")
		}
		parkLogOutcomes := map[string]bool{}
		for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid json log line: %v", err)
			}
			if rec["msg"] == "run.run_park" {
				for _, field := range []string{"account_id", "bot_id", "run_id", "outcome", "version", "commit", "trace_id", "span_id"} {
					if rec[field] == nil || rec[field] == "" {
						t.Fatalf("run.run_park log missing %q: %v", field, rec)
					}
				}
				if o, ok := rec["outcome"].(string); ok {
					parkLogOutcomes[o] = true
				}
			}
		}
		if !parkLogOutcomes["parked_approval"] || !parkLogOutcomes["done"] {
			t.Fatalf("expected run.run_park outcomes parked_approval and done; got %v", parkLogOutcomes)
		}
	})
}
