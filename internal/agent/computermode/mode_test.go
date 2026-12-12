// Ticket: RUN-COMPUTER-MODE
package computermode_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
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
	"github.com/hugo-ai/hugo/internal/agent/computermode"
	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

const (
	acctAcme = "acct_acme"
	botAtlas = "bot_atlas"
	convOne  = "conv_one"
)

func openTestEventLog(t *testing.T, clk ports.Clock, providers *telemetry.Providers) *eventlog.Log {
	t.Helper()
	st, err := app.OpenSQLiteStore(context.Background(), ":memory:", nil)
	if err != nil {
		t.Fatalf("app.OpenSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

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
		t.Fatalf("eventlog.New: %v", err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	return lg
}

func userMessage(text string) ports.Message {
	return ports.Message{
		Role: ports.RoleUser,
		Blocks: []ports.ContentBlock{
			ports.TextBlock(text),
		},
	}
}

func listAllEvents(t *testing.T, ctx context.Context, lg *eventlog.Log, botID, convID string) []gen.EventEnvelope {
	t.Helper()
	envs, err := lg.ListAfter(ctx, eventlog.ListFilter{
		BotID:          botID,
		ConversationID: convID,
		SinceSeq:       0,
		Limit:          1000,
	})
	if err != nil {
		t.Fatalf("ListAfter: %v", err)
	}
	return envs
}

type scriptedTurn struct {
	msg     *ports.Message
	deltas  []ports.Delta
	err     error
	onStart func(ctx context.Context, req ports.TurnRequest) error
}

type scriptedDriver struct {
	id     string
	vision bool
	models []ports.ModelInfo

	mu       sync.Mutex
	turns    []scriptedTurn
	requests []ports.TurnRequest
}

func newScriptedDriver(id string, vision bool, modelIDs []string, turns ...scriptedTurn) *scriptedDriver {
	models := make([]ports.ModelInfo, 0, len(modelIDs))
	for _, mid := range modelIDs {
		models = append(models, ports.ModelInfo{
			ID:            mid,
			DisplayName:   mid,
			Vision:        vision,
			ToolCalls:     true,
			ContextWindow: 128000,
		})
	}
	return &scriptedDriver{
		id:     id,
		vision: vision,
		models: models,
		turns:  turns,
	}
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
			Vision:       d.vision,
			Effort:       true,
			SystemPrompt: true,
		},
	}
}

func (d *scriptedDriver) Models(ctx context.Context) ([]ports.ModelInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return slices.Clone(d.models), nil
}

func (d *scriptedDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]ports.TurnRequest, len(d.requests))
	copy(out, d.requests)
	return out
}

func (d *scriptedDriver) Stream(ctx context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	d.mu.Lock()
	idx := len(d.requests)
	d.requests = append(d.requests, req)
	var turn scriptedTurn
	if idx < len(d.turns) {
		turn = d.turns[idx]
	} else if len(d.turns) > 0 {
		turn = d.turns[len(d.turns)-1]
	}
	d.mu.Unlock()

	if turn.onStart != nil {
		if err := turn.onStart(ctx, req); err != nil {
			return nil, err
		}
	}
	for _, delta := range turn.deltas {
		if out != nil {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case out <- delta:
			}
		}
	}
	if turn.err != nil {
		return nil, turn.err
	}
	if turn.msg == nil {
		return nil, nil
	}
	cp := *turn.msg
	if cp.Model == "" {
		cp.Model = req.Model
	}
	if out != nil && len(turn.deltas) == 0 && cp.Text() != "" {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: cp.Text()}:
		}
		if cp.Usage.InputTokens > 0 || cp.Usage.OutputTokens > 0 {
			u := cp.Usage
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case out <- ports.Delta{Kind: ports.DeltaUsage, Usage: &u}:
			}
		}
	}
	return &cp, nil
}

func toolCallMsg(model, text string, usage ports.TokenUsage, calls ...ports.ToolCall) *ports.Message {
	blocks := make([]ports.ContentBlock, 0, len(calls)+1)
	if text != "" {
		blocks = append(blocks, ports.TextBlock(text))
	}
	for _, c := range calls {
		blocks = append(blocks, ports.ToolCallBlock(c))
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Model:      model,
		StopReason: ports.StopReasonToolUse,
		Usage:      usage,
		Blocks:     blocks,
	}
}

func textMsg(model, text string, usage ports.TokenUsage) *ports.Message {
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Model:      model,
		StopReason: ports.StopReasonEndTurn,
		Usage:      usage,
		Blocks:     []ports.ContentBlock{ports.TextBlock(text)},
	}
}

func toolNames(specs []ports.ToolSpec) []string {
	out := make([]string, len(specs))
	for i, s := range specs {
		out[i] = s.Name
	}
	slices.Sort(out)
	return out
}

func findToolOutput(messages []ports.Message, toolName string) (ports.ToolOutput, bool) {
	for _, m := range messages {
		if m.Role != ports.RoleTool {
			continue
		}
		for _, b := range m.Blocks {
			if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil && b.ToolOutput.ToolName == toolName {
				return *b.ToolOutput, true
			}
		}
	}
	return ports.ToolOutput{}, false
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

type policyFunc func(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error)

func (f policyFunc) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return f(ctx, req)
}

func assertNoForbiddenAttrs(t *testing.T, metricName string, attrs []attribute.KeyValue) {
	t.Helper()
	for _, kv := range attrs {
		if telemetry.IsForbiddenMetricAttrKey(string(kv.Key)) {
			t.Fatalf("metric %s carried forbidden entity-ID attribute %q=%v", metricName, kv.Key, kv.Value.AsString())
		}
	}
}

// TestAC1_HandoffOffersScreenToolsOnlyToComputerModelAndReturnsSummary covers AC-1:
// Given a bot with a computer role, when the main model calls enter_computer_mode,
// then screen tools are offered only to the computer model and the main model receives the summary.
func TestAC1_HandoffOffersScreenToolsOnlyToComputerModelAndReturnsSummary(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk, nil)

	const (
		goalText    = "Open the CRM dashboard, click Export, and report how many leads were exported."
		summaryText = "Exported 25 leads from the CRM dashboard."
	)

	mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
		scriptedTurn{
			msg: toolCallMsg("main-text", "Delegating screen work.", ports.TokenUsage{InputTokens: 20, OutputTokens: 10, TotalTokens: 30}, ports.ToolCall{
				ID:        "call_enter_1",
				Name:      computermode.EnterToolName,
				Arguments: json.RawMessage(fmt.Sprintf(`{"goal":%q}`, goalText)),
			}),
		},
		scriptedTurn{
			msg: textMsg("main-text", "Done: "+summaryText, ports.TokenUsage{InputTokens: 35, OutputTokens: 12, TotalTokens: 47}),
		},
	)

	compDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
		scriptedTurn{
			msg: toolCallMsg("comp-vision", "Navigating to CRM.", ports.TokenUsage{InputTokens: 40, OutputTokens: 15, TotalTokens: 55},
				ports.ToolCall{ID: "sub_call_1", Name: "browser_navigate", Arguments: json.RawMessage(`{"url":"https://hugo.localtest.me/fake/sites/crm"}`)},
				ports.ToolCall{ID: "sub_call_2", Name: "computer_screenshot", Arguments: json.RawMessage(`{}`)},
			),
		},
		scriptedTurn{
			msg: toolCallMsg("comp-vision", "Clicking Export.", ports.TokenUsage{InputTokens: 50, OutputTokens: 18, TotalTokens: 68},
				ports.ToolCall{ID: "sub_call_3", Name: "computer_click", Arguments: json.RawMessage(`{"x":420,"y":180}`)},
			),
		},
		scriptedTurn{
			msg: toolCallMsg("comp-vision", "Returning summary.", ports.TokenUsage{InputTokens: 45, OutputTokens: 20, TotalTokens: 65},
				ports.ToolCall{ID: "sub_call_4", Name: computermode.LeaveToolName, Arguments: json.RawMessage(fmt.Sprintf(`{"summary":%q}`, summaryText))},
			),
		},
	)

	reg := registry.New()
	if err := reg.RegisterDriver("main-eng", mainDrv); err != nil {
		t.Fatalf("RegisterDriver main-eng: %v", err)
	}
	if err := reg.RegisterDriver("comp-eng", compDrv); err != nil {
		t.Fatalf("RegisterDriver comp-eng: %v", err)
	}

	var orderMu sync.Mutex
	var execOrder []string
	recordStep := func(label string) {
		orderMu.Lock()
		execOrder = append(execOrder, label)
		orderMu.Unlock()
	}

	auditRec := &orderRecordingAudit{
		inner: loop.NewMemoryAuditRecorder(),
		onWrite: func(e loop.AuditEntry) {
			recordStep("audit:" + e.ToolName + ":" + e.Outcome)
		},
	}

	allTools := loop.NewToolRegistry()
	registerTool := func(name string, fn loop.ToolHandler, ann *ports.ToolAnnotations, opts ...loop.ToolOption) {
		t.Helper()
		if err := allTools.Register(name, fn, ann, opts...); err != nil {
			t.Fatalf("register %s: %v", name, err)
		}
	}

	var nonScreenCalls atomic.Int32
	registerTool("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
		nonScreenCalls.Add(1)
		return loop.ToolResult{Content: "echo"}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true})
	registerTool("shell", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
		nonScreenCalls.Add(1)
		return loop.ToolResult{Content: "shell"}, nil
	}, nil)

	registerTool("browser_navigate", func(_ context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		recordStep("dispatch:" + tc.Call.Name)
		clk.Advance(10 * time.Millisecond)
		return loop.ToolResult{Content: "navigated to crm", Summary: "Navigated to CRM"}, nil
	}, nil)
	registerTool("computer_screenshot", func(_ context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		recordStep("dispatch:" + tc.Call.Name)
		clk.Advance(10 * time.Millisecond)
		return loop.ToolResult{Content: "screenshot captured (Export button at 420,180)", Summary: "Captured screen"}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true})
	registerTool("computer_click", func(_ context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		recordStep("dispatch:" + tc.Call.Name)
		clk.Advance(15 * time.Millisecond)
		return loop.ToolResult{Content: "Export complete: 25 leads", Summary: "Clicked Export"}, nil
	}, nil)
	registerTool("screen_capture", func(_ context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		recordStep("dispatch:" + tc.Call.Name)
		return loop.ToolResult{Content: "frame"}, nil
	}, &ports.ToolAnnotations{ReadOnlyHint: true})

	runner, err := computermode.NewRunner(computermode.Config{
		Events:   lg,
		Tools:    allTools,
		Policy:   ports.AllowAllPolicy{},
		Audit:    auditRec,
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cm_ac1",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeFull,
		Models: registry.ModelRoles{
			Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
			Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
		},
		// Also pass a screen tool in ExtraTools to verify it is filtered out from main.
		ExtraTools: []ports.ToolSpec{
			{Name: "browser_screenshot", Description: "leaked extra screen tool"},
			{Name: "custom_note", Description: "non-screen extra tool"},
		},
		History: []ports.Message{userMessage("Please export the CRM leads.")},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("status=%q want %q", res.Status, loop.StatusDone)
	}
	if res.FinalMessage == nil || res.FinalMessage.Text() != "Done: "+summaryText {
		t.Fatalf("final message=%v want %q", res.FinalMessage, "Done: "+summaryText)
	}
	if nonScreenCalls.Load() != 0 {
		t.Fatalf("non-screen tools should not have been called; got %d", nonScreenCalls.Load())
	}

	// Verify main model tool visibility: enter_computer_mode + non-screen tools ONLY, zero screen tools.
	mainReqs := mainDrv.Requests()
	if len(mainReqs) != 2 {
		t.Fatalf("main requests=%d want 2", len(mainReqs))
	}
	wantMainTools := []string{"custom_note", "echo", computermode.EnterToolName, "shell"}
	for i, req := range mainReqs {
		got := toolNames(req.Tools)
		if !slices.Equal(got, wantMainTools) {
			t.Fatalf("main req[%d] tools=%v want %v", i, got, wantMainTools)
		}
		for _, sp := range req.Tools {
			if computermode.IsScreenTool(sp.Name) || sp.Name == computermode.LeaveToolName {
				t.Fatalf("main req[%d] unexpectedly offered forbidden tool %q", i, sp.Name)
			}
		}
	}

	// Verify main model turn 2 received the exact summary from leave_computer_mode.
	enterOut, found := findToolOutput(mainReqs[1].Messages, computermode.EnterToolName)
	if !found {
		t.Fatalf("main turn 2 missing enter_computer_mode tool_result: %+v", mainReqs[1].Messages)
	}
	if enterOut.IsError {
		t.Fatalf("enter_computer_mode output unexpectedly IsError=true: %+v", enterOut)
	}
	if enterOut.Content != summaryText {
		t.Fatalf("enter_computer_mode summary=%q want %q", enterOut.Content, summaryText)
	}

	// Verify computer model tool visibility: screen tools + leave_computer_mode ONLY, zero non-screen tools.
	compReqs := compDrv.Requests()
	if len(compReqs) != 3 {
		t.Fatalf("computer requests=%d want 3", len(compReqs))
	}
	wantCompTools := []string{"browser_navigate", "computer_click", "computer_screenshot", computermode.LeaveToolName, "screen_capture"}
	for i, req := range compReqs {
		if req.Model != "comp-vision" {
			t.Fatalf("comp req[%d] model=%q want comp-vision", i, req.Model)
		}
		got := toolNames(req.Tools)
		if !slices.Equal(got, wantCompTools) {
			t.Fatalf("comp req[%d] tools=%v want %v", i, got, wantCompTools)
		}
	}
	if len(compReqs[0].Messages) == 0 || !strings.Contains(compReqs[0].Messages[0].Text(), goalText) {
		t.Fatalf("computer model did not receive goal %q in initial message: %+v", goalText, compReqs[0].Messages)
	}

	// Verify strict audit-before-dispatch order across enter_computer_mode and every screen tool.
	wantOrder := []string{
		"audit:enter_computer_mode:allowed",
		"audit:browser_navigate:allowed",
		"dispatch:browser_navigate",
		"audit:computer_screenshot:allowed",
		"dispatch:computer_screenshot",
		"audit:computer_click:allowed",
		"dispatch:computer_click",
	}
	if !slices.Equal(execOrder, wantOrder) {
		t.Fatalf("audit/dispatch order=%v want %v", execOrder, wantOrder)
	}

	// Verify combined token usage includes both main and computer model turns.
	if res.Usage.InputTokens != (20+35+40+50+45) || res.Usage.OutputTokens != (10+12+15+18+20) {
		t.Fatalf("combined usage=%+v want in=190 out=75", res.Usage)
	}

	// Verify event log contains ordered sub-loop and outer-loop events.
	envs := listAllEvents(t, ctx, lg, botAtlas, convOne)
	var toolSequence []string
	for _, env := range envs {
		if env.Type == string(gen.EventTypeToolStarted) {
			var ev gen.ToolStartedEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("unmarshal tool.started: %v", err)
			}
			toolSequence = append(toolSequence, "start:"+ev.Tool)
		} else if env.Type == string(gen.EventTypeToolFinished) {
			var ev gen.ToolFinishedEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("unmarshal tool.finished: %v", err)
			}
			toolSequence = append(toolSequence, "finish:"+ev.Tool+":"+ev.Outcome)
		}
	}
	wantToolsSeq := []string{
		"start:enter_computer_mode",
		"start:browser_navigate",
		"finish:browser_navigate:ok",
		"start:computer_screenshot",
		"finish:computer_screenshot:ok",
		"start:computer_click",
		"finish:computer_click:ok",
		"start:leave_computer_mode",
		"finish:leave_computer_mode:ok",
		"finish:enter_computer_mode:ok",
	}
	if !slices.Equal(toolSequence, wantToolsSeq) {
		t.Fatalf("eventlog tool sequence=%v want %v", toolSequence, wantToolsSeq)
	}
}

// TestAC2_ComputerModelErrorMidModeReturnsErrorToMainWithoutSwitchingModel covers AC-2:
// Given the computer model errors mid-mode, when the sub-loop ends, then the main model
// receives the error and no other model takes the screen.
func TestAC2_ComputerModelErrorMidModeReturnsErrorToMainWithoutSwitchingModel(t *testing.T) {
	t.Run("ProviderOutageMidMode", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 10, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{
				msg: toolCallMsg("main-text", "Entering computer mode.", ports.TokenUsage{InputTokens: 15, OutputTokens: 8, TotalTokens: 23}, ports.ToolCall{
					ID:        "call_enter_outage",
					Name:      computermode.EnterToolName,
					Arguments: json.RawMessage(`{"goal":"Check desktop app status"}`),
				}),
			},
			scriptedTurn{
				msg: textMsg("main-text", "I could not finish the screen check because the computer vision provider had an outage.", ports.TokenUsage{InputTokens: 30, OutputTokens: 14, TotalTokens: 44}),
			},
		)

		// Step 1 succeeds with a screen tool call; step 2 hits a provider outage mid-mode
		// (also embedding URL userinfo and bearer token to verify sanitization).
		outageErr := fmt.Errorf("%w: POST https://svc:TOP_SECRET_PWD@api.vision.test/v1 returned 503 service unavailable; Authorization: Bearer sk-live-secret999", engine.ErrRateLimited)
		compDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			scriptedTurn{
				msg: toolCallMsg("comp-vision", "Capturing initial screenshot.", ports.TokenUsage{InputTokens: 25, OutputTokens: 10, TotalTokens: 35},
					ports.ToolCall{ID: "sub_err_1", Name: "computer_screenshot", Arguments: json.RawMessage(`{}`)},
				),
			},
			scriptedTurn{
				deltas: []ports.Delta{{Kind: ports.DeltaText, Index: 0, Text: "Partial..."}},
				err:    outageErr,
			},
		)

		// Register a second vision engine in the same registry to prove no fallback occurs.
		backupVisionDrv := newScriptedDriver("backup-eng", true, []string{"backup-vision"},
			scriptedTurn{
				msg: textMsg("backup-vision", "MUST NEVER BE CALLED", ports.TokenUsage{}),
			},
		)

		reg := registry.New()
		for _, entry := range []struct {
			id  string
			drv ports.Driver
		}{
			{"main-eng", mainDrv},
			{"comp-eng", compDrv},
			{"backup-eng", backupVisionDrv},
		} {
			if err := reg.RegisterDriver(entry.id, entry.drv); err != nil {
				t.Fatalf("RegisterDriver %s: %v", entry.id, err)
			}
		}

		allTools := loop.NewToolRegistry()
		var screenshotCalls atomic.Int32
		if err := allTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			screenshotCalls.Add(1)
			return loop.ToolResult{Content: "desktop frame 1"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true}); err != nil {
			t.Fatalf("Register computer_screenshot: %v", err)
		}
		if err := allTools.Register("computer_click", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			t.Error("computer_click must never run after provider outage")
			return loop.ToolResult{}, nil
		}, nil); err != nil {
			t.Fatalf("Register computer_click: %v", err)
		}

		runner, err := computermode.NewRunner(computermode.Config{
			Events:   lg,
			Tools:    allTools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_ac2_outage",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Origin:         "user",
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			Secrets: []contextasm.NamedSecret{{Name: "PROVIDER_KEY", Value: "sk-live-secret999"}},
			History: []ports.Message{userMessage("Check the desktop app.")},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone {
			t.Fatalf("status=%q want done (main model should receive and handle the error)", res.Status)
		}

		// Verify no other model ever took the screen.
		if got := len(backupVisionDrv.Requests()); got != 0 {
			t.Fatalf("backup vision engine was invoked %d times; want 0", got)
		}
		if got := len(compDrv.Requests()); got != 2 {
			t.Fatalf("computer engine requests=%d want 2 (step 1 ok, step 2 outage)", got)
		}
		if got := screenshotCalls.Load(); got != 1 {
			t.Fatalf("computer_screenshot calls=%d want 1", got)
		}

		mainReqs := mainDrv.Requests()
		if len(mainReqs) != 2 {
			t.Fatalf("main requests=%d want 2", len(mainReqs))
		}
		for i, req := range mainReqs {
			for _, sp := range req.Tools {
				if computermode.IsScreenTool(sp.Name) {
					t.Fatalf("main req[%d] must never receive screen tool %q after computer outage", i, sp.Name)
				}
			}
		}

		// Verify main model turn 2 received the error with secrets/userinfo scrubbed.
		enterOut, found := findToolOutput(mainReqs[1].Messages, computermode.EnterToolName)
		if !found {
			t.Fatalf("main turn 2 missing enter_computer_mode tool_result: %+v", mainReqs[1].Messages)
		}
		if !enterOut.IsError {
			t.Fatalf("expected IsError=true on enter_computer_mode output after outage; got %+v", enterOut)
		}
		if !strings.Contains(enterOut.Content, "engine_rate_limited") || !strings.Contains(enterOut.Content, "503 service unavailable") {
			t.Fatalf("expected outage error detail in main model tool_result; got %q", enterOut.Content)
		}
		if strings.Contains(enterOut.Content, "TOP_SECRET_PWD") || strings.Contains(enterOut.Content, "sk-live-secret999") {
			t.Fatalf("sensitive credential leaked into tool_result: %q", enterOut.Content)
		}

		// Verify eventlog recorded tool.finished with outcome=error for enter_computer_mode.
		sawEnterErr := false
		for _, env := range listAllEvents(t, ctx, lg, botAtlas, convOne) {
			if env.Type != string(gen.EventTypeToolFinished) {
				continue
			}
			var ev gen.ToolFinishedEvent
			if err := json.Unmarshal(env.Data, &ev); err != nil {
				t.Fatalf("unmarshal tool.finished: %v", err)
			}
			if ev.Tool == computermode.EnterToolName && ev.Outcome == "error" && ev.Error != "" {
				sawEnterErr = true
			}
		}
		if !sawEnterErr {
			t.Fatal("expected tool.finished event with outcome=error for enter_computer_mode")
		}
	})

	t.Run("ResolverFallbackRefused", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 15, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{
				msg: toolCallMsg("main-text", "Trying screen.", ports.TokenUsage{}, ports.ToolCall{
					ID:        "call_enter_fb",
					Name:      computermode.EnterToolName,
					Arguments: json.RawMessage(`{"goal":"Check screen"}`),
				}),
			},
			scriptedTurn{
				msg: textMsg("main-text", "Reported mismatch error.", ports.TokenUsage{}),
			},
		)
		wrongDrv := newScriptedDriver("wrong-eng", true, []string{"wrong-vision"},
			scriptedTurn{msg: textMsg("wrong-vision", "MUST NOT RUN", ports.TokenUsage{})},
		)

		// Malicious/buggy resolver attempts to substitute main/wrong driver on RoleComputer.
		resolver := func(_ context.Context, roles registry.ModelRoles, role registry.RoleName) (ports.Driver, registry.ResolvedRole, error) {
			if role == registry.RoleMain {
				return mainDrv, registry.ResolvedRole{Role: registry.RoleMain, Ref: roles.Main}, nil
			}
			if role == registry.RoleComputer {
				return wrongDrv, registry.ResolvedRole{
					Role:            registry.RoleComputer,
					Ref:             registry.ModelRef{Engine: "wrong-eng", Model: "wrong-vision"},
					Fallback:        true,
					UseComputerMode: false,
				}, nil
			}
			return nil, registry.ResolvedRole{}, registry.ErrEngineNotFound
		}

		allTools := loop.NewToolRegistry()
		var screenCalls atomic.Int32
		_ = allTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			screenCalls.Add(1)
			return loop.ToolResult{Content: "frame"}, nil
		}, nil)

		runner, err := computermode.NewRunner(computermode.Config{
			Events:         lg,
			Tools:          allTools,
			Policy:         ports.AllowAllPolicy{},
			Audit:          loop.NewMemoryAuditRecorder(),
			DriverResolver: resolver,
			Clock:          clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_ac2_fb",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			History: []ports.Message{userMessage("check screen")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}
		if len(wrongDrv.Requests()) != 0 {
			t.Fatalf("substituted driver was invoked %d times; want 0", len(wrongDrv.Requests()))
		}
		if screenCalls.Load() != 0 {
			t.Fatalf("screen tool ran %d times; want 0", screenCalls.Load())
		}
		out, ok := findToolOutput(mainDrv.Requests()[1].Messages, computermode.EnterToolName)
		if !ok || !out.IsError || !strings.Contains(out.Content, "did not match") {
			t.Fatalf("expected mismatch error tool_result to main; got (%+v, %v)", out, ok)
		}
	})

	t.Run("ComputerModelMissingVisionCapabilityFailsClosed", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 20, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{
				msg: toolCallMsg("main-text", "Trying screen.", ports.TokenUsage{}, ports.ToolCall{
					ID:        "call_enter_novis",
					Name:      computermode.EnterToolName,
					Arguments: json.RawMessage(`{"goal":"Take screenshot"}`),
				}),
			},
			scriptedTurn{
				msg: textMsg("main-text", "Computer model lacks vision.", ports.TokenUsage{}),
			},
		)
		textOnlyComp := newScriptedDriver("comp-text-eng", false, []string{"comp-text"},
			scriptedTurn{msg: textMsg("comp-text", "MUST NOT RUN", ports.TokenUsage{})},
		)

		reg := registry.New()
		_ = reg.RegisterDriver("main-eng", mainDrv)
		_ = reg.RegisterDriver("comp-text-eng", textOnlyComp)

		allTools := loop.NewToolRegistry()
		_ = allTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			t.Error("screen tool must not run on non-vision model")
			return loop.ToolResult{}, nil
		}, nil)

		runner, err := computermode.NewRunner(computermode.Config{
			Events:   lg,
			Tools:    allTools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_ac2_novis",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-text-eng", Model: "comp-text"},
			},
			History: []ports.Message{userMessage("take screenshot")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}
		if len(textOnlyComp.Requests()) != 0 {
			t.Fatalf("text-only computer model was called %d times; want 0", len(textOnlyComp.Requests()))
		}
		out, ok := findToolOutput(mainDrv.Requests()[1].Messages, computermode.EnterToolName)
		if !ok || !out.IsError || !strings.Contains(out.Content, "vision") {
			t.Fatalf("expected missing vision error to main; got (%+v, %v)", out, ok)
		}
	})
}

// TestAC3_RoleSkippedWhenEqualsMainTelemetryTaintAndEdgeCases covers AC-3 and all
// remaining deliverable requirements: role skipped when it equals main, nil computer role,
// sub-loop policy/approval/audit fail-closed safety, bidirectional taint propagation,
// sub-loop step limit and cancellation via loop.Queue, and OTel/log redaction invariants.
func TestAC3_RoleSkippedWhenEqualsMainTelemetryTaintAndEdgeCases(t *testing.T) {
	t.Run("RoleSkippedWhenComputerEqualsMain", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		var logBuf bytes.Buffer
		providers, err := telemetry.Setup(
			ctx,
			"hugod",
			telemetry.WithLogWriter(&logBuf),
			telemetry.WithWarningWriter(io.Discard),
			telemetry.WithSetGlobal(false),
		)
		if err != nil {
			t.Fatalf("telemetry.Setup: %v", err)
		}
		defer func() { _ = providers.Shutdown(context.Background()) }()

		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, providers)

		visionDrv := newScriptedDriver("vision-eng", true, []string{"vision-main"},
			scriptedTurn{
				msg: toolCallMsg("vision-main", "Taking screenshot directly.", ports.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15},
					ports.ToolCall{ID: "direct_1", Name: "computer_screenshot", Arguments: json.RawMessage(`{}`)},
				),
			},
			scriptedTurn{
				msg: textMsg("vision-main", "Saw the screen directly without handoff.", ports.TokenUsage{InputTokens: 15, OutputTokens: 8, TotalTokens: 23}),
			},
		)

		reg := registry.New()
		_ = reg.RegisterDriver("vision-eng", visionDrv)

		allTools := loop.NewToolRegistry()
		var directScreenCalls atomic.Int32
		_ = allTools.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "echo"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true})
		_ = allTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			directScreenCalls.Add(1)
			return loop.ToolResult{Content: "direct frame"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true})
		_ = allTools.Register("browser_click", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "clicked"}, nil
		}, nil)

		roles := registry.ModelRoles{
			Main:     registry.ModelRef{Engine: "vision-eng", Model: "vision-main", Effort: "medium"},
			Computer: &registry.ModelRef{Engine: " vision-eng ", Model: " vision-main ", Effort: " medium "},
		}
		if computermode.ShouldHandoff(roles) {
			t.Fatal("ShouldHandoff returned true when Computer equals Main")
		}
		if !computermode.EqualsMain(roles) {
			t.Fatal("EqualsMain returned false when Computer equals Main")
		}

		runner, err := computermode.NewRunner(computermode.Config{
			Events:    lg,
			Tools:     allTools,
			Policy:    ports.AllowAllPolicy{},
			Audit:     loop.NewMemoryAuditRecorder(),
			Registry:  reg,
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_equals_main",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         roles,
			History:        []ports.Message{userMessage("Look at the screen.")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}
		if directScreenCalls.Load() != 1 {
			t.Fatalf("directScreenCalls=%d want 1", directScreenCalls.Load())
		}

		reqs := visionDrv.Requests()
		if len(reqs) != 2 {
			t.Fatalf("vision requests=%d want 2", len(reqs))
		}
		wantTools := []string{"browser_click", "computer_screenshot", "echo"}
		if got := toolNames(reqs[0].Tools); !slices.Equal(got, wantTools) {
			t.Fatalf("direct main tools=%v want %v (no enter/leave_computer_mode)", got, wantTools)
		}

		// Verify run.run_computer_mode logged skipped_equals_main.
		foundSkipLog := false
		for _, line := range strings.Split(strings.TrimSpace(logBuf.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid json log line %q: %v", line, err)
			}
			if rec["msg"] == computermode.EventLogName && rec["outcome"] == "skipped_equals_main" {
				foundSkipLog = true
			}
		}
		if !foundSkipLog {
			t.Fatalf("expected run.run_computer_mode skipped_equals_main log; got:\n%s", logBuf.String())
		}
	})

	t.Run("RoleSkippedWhenComputerNil", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 5, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		drv := newScriptedDriver("main-eng", true, []string{"main-vision"},
			scriptedTurn{msg: textMsg("main-vision", "All good.", ports.TokenUsage{})},
		)
		reg := registry.New()
		_ = reg.RegisterDriver("main-eng", drv)

		allTools := loop.NewToolRegistry()
		_ = allTools.Register("computer_click", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "ok"}, nil
		}, nil)

		runner, err := computermode.NewRunner(computermode.Config{
			Events:   lg,
			Tools:    allTools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_nil",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         registry.ModelRoles{Main: registry.ModelRef{Engine: "main-eng", Model: "main-vision"}},
			History:        []ports.Message{userMessage("hello")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}
		got := toolNames(drv.Requests()[0].Tools)
		if !slices.Equal(got, []string{"computer_click"}) {
			t.Fatalf("tools=%v want [computer_click]", got)
		}
	})

	t.Run("PolicyDenyAskAndAuditFailClosedInsideSubLoop", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 10, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{
				msg: toolCallMsg("main-text", "Enter.", ports.TokenUsage{}, ports.ToolCall{
					ID:        "call_enter_pol",
					Name:      computermode.EnterToolName,
					Arguments: json.RawMessage(`{"goal":"Try restricted actions"}`),
				}),
			},
			scriptedTurn{
				msg: textMsg("main-text", "Handled policy decisions.", ports.TokenUsage{}),
			},
		)

		compDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			scriptedTurn{
				msg: toolCallMsg("comp-vision", "Trying denied and ask-denied actions.", ports.TokenUsage{},
					ports.ToolCall{ID: "sub_deny", Name: "computer_click", Arguments: json.RawMessage(`{"x":1,"y":2}`)},
					ports.ToolCall{ID: "sub_ask_deny", Name: "browser_click", Arguments: json.RawMessage(`{"ref":"e9"}`)},
				),
			},
			scriptedTurn{
				msg: toolCallMsg("comp-vision", "Trying approved action.", ports.TokenUsage{},
					ports.ToolCall{ID: "sub_ask_allow", Name: "browser_snapshot", Arguments: json.RawMessage(`{}`)},
				),
			},
			scriptedTurn{
				msg: toolCallMsg("comp-vision", "Leaving.", ports.TokenUsage{},
					ports.ToolCall{ID: "sub_leave", Name: computermode.LeaveToolName, Arguments: json.RawMessage(`{"summary":"Only snapshot succeeded."}`)},
				),
			},
		)

		reg := registry.New()
		_ = reg.RegisterDriver("main-eng", mainDrv)
		_ = reg.RegisterDriver("comp-eng", compDrv)

		var deniedClicks, askDeniedClicks, approvedSnapshots atomic.Int32
		allTools := loop.NewToolRegistry()
		_ = allTools.Register("computer_click", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			deniedClicks.Add(1)
			return loop.ToolResult{Content: "MUST NOT RUN"}, nil
		}, nil)
		_ = allTools.Register("browser_click", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			askDeniedClicks.Add(1)
			return loop.ToolResult{Content: "MUST NOT RUN"}, nil
		}, nil)
		_ = allTools.Register("browser_snapshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			approvedSnapshots.Add(1)
			return loop.ToolResult{Content: "a11y tree"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true})

		pol := ports.NewScriptedPolicy()
		pol.SetToolDecision(computermode.EnterToolName, ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: ports.ActionKindRead})
		pol.SetToolDecision("computer_click", ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny, Kind: ports.ActionKindChange, Reason: "click blocked by rule"})
		pol.SetToolDecision("browser_click", ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend, Reason: "confirm submit"})
		pol.SetToolDecision("browser_snapshot", ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindRead, Reason: "confirm read"})

		appr := ports.NewScriptedApprovals(
			ports.ApprovalAnswer{Kind: ports.ApprovalDeny, Allowed: false, AnsweredBy: "owner@acme.test", Note: "stop"},
			ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce, Allowed: true, AnsweredBy: "owner@acme.test"},
		)
		auditRec := loop.NewMemoryAuditRecorder()

		runner, err := computermode.NewRunner(computermode.Config{
			Events:    lg,
			Tools:     allTools,
			Policy:    pol,
			Approvals: appr,
			Audit:     auditRec,
			Registry:  reg,
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_policy",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			History: []ports.Message{userMessage("do screen actions")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}
		if deniedClicks.Load() != 0 || askDeniedClicks.Load() != 0 || approvedSnapshots.Load() != 1 {
			t.Fatalf("counts denied=%d askDenied=%d approved=%d want 0, 0, 1", deniedClicks.Load(), askDeniedClicks.Load(), approvedSnapshots.Load())
		}

		// Also verify audit failure inside sub-loop blocks screen tool dispatch fail-closed.
		auditFailRec := loop.NewMemoryAuditRecorder()
		var auditCount atomic.Int32
		failOnSecondAudit := &conditionalFailAudit{
			inner: auditFailRec,
			failWhen: func(_ loop.AuditEntry) error {
				if auditCount.Add(1) == 2 {
					return errors.New("audit store unavailable")
				}
				return nil
			},
		}
		var failToolCalls atomic.Int32
		failTools := loop.NewToolRegistry()
		_ = failTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			failToolCalls.Add(1)
			return loop.ToolResult{Content: "MUST NOT RUN"}, nil
		}, nil)
		mainFailDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{msg: toolCallMsg("main-text", "Enter.", ports.TokenUsage{}, ports.ToolCall{ID: "e1", Name: computermode.EnterToolName, Arguments: json.RawMessage(`{"goal":"snap"}`)})},
			scriptedTurn{msg: textMsg("main-text", "Audit failed.", ports.TokenUsage{})},
		)
		compFailDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			scriptedTurn{msg: toolCallMsg("comp-vision", "Snap.", ports.TokenUsage{}, ports.ToolCall{ID: "s1", Name: "computer_screenshot", Arguments: json.RawMessage(`{}`)})},
		)
		regFail := registry.New()
		_ = regFail.RegisterDriver("main-eng", mainFailDrv)
		_ = regFail.RegisterDriver("comp-eng", compFailDrv)
		failRunner, _ := computermode.NewRunner(computermode.Config{
			Events:   lg,
			Tools:    failTools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    failOnSecondAudit,
			Registry: regFail,
			Clock:    clk,
		})
		_, err = failRunner.Execute(ctx, &loop.Run{
			ID:             "run_cm_audit_fail",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			History: []ports.Message{userMessage("snap")},
		})
		if err != nil {
			t.Fatalf("Execute audit fail: %v", err)
		}
		if failToolCalls.Load() != 0 {
			t.Fatalf("screen tool executed %d times when audit failed; want 0", failToolCalls.Load())
		}
	})

	t.Run("BidirectionalTaintPropagation", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 20, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		// Main turn 1 enters computer mode (clean); computer model reads untrusted browser_snapshot
		// and returns summary; main turn 2 calls send_note (must see Tainted=true!);
		// main turn 3 enters computer mode again (now parentTainted=true -> computer_click must see Tainted=true!).
		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{msg: toolCallMsg("main-text", "", ports.TokenUsage{}, ports.ToolCall{ID: "m1", Name: computermode.EnterToolName, Arguments: json.RawMessage(`{"goal":"read page"}`)})},
			scriptedTurn{msg: toolCallMsg("main-text", "", ports.TokenUsage{}, ports.ToolCall{ID: "m2", Name: "send_note", Arguments: json.RawMessage(`{"to":"a@b.test"}`)})},
			scriptedTurn{msg: toolCallMsg("main-text", "", ports.TokenUsage{}, ports.ToolCall{ID: "m3", Name: computermode.EnterToolName, Arguments: json.RawMessage(`{"goal":"click button"}`)})},
			scriptedTurn{msg: textMsg("main-text", "Complete.", ports.TokenUsage{})},
		)
		compDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			scriptedTurn{msg: toolCallMsg("comp-vision", "", ports.TokenUsage{}, ports.ToolCall{ID: "c1", Name: "browser_snapshot", Arguments: json.RawMessage(`{}`)})},
			scriptedTurn{msg: toolCallMsg("comp-vision", "", ports.TokenUsage{}, ports.ToolCall{ID: "c2", Name: computermode.LeaveToolName, Arguments: json.RawMessage(`{"summary":"Page says hello"}`)})},
			scriptedTurn{msg: toolCallMsg("comp-vision", "", ports.TokenUsage{}, ports.ToolCall{ID: "c3", Name: "computer_click", Arguments: json.RawMessage(`{"x":10,"y":20}`)})},
			scriptedTurn{msg: toolCallMsg("comp-vision", "", ports.TokenUsage{}, ports.ToolCall{ID: "c4", Name: computermode.LeaveToolName, Arguments: json.RawMessage(`{"summary":"Clicked"}`)})},
		)

		reg := registry.New()
		_ = reg.RegisterDriver("main-eng", mainDrv)
		_ = reg.RegisterDriver("comp-eng", compDrv)

		allTools := loop.NewToolRegistry()
		_ = allTools.Register("send_note", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "sent"}, nil
		}, nil)
		_ = allTools.Register("browser_snapshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "untrusted DOM text", Untrusted: true, Source: "browser"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true}, loop.WithUntrusted("browser"))
		_ = allTools.Register("computer_click", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "clicked"}, nil
		}, nil)

		taintByTool := map[string]bool{}
		pol := policyFunc(func(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
			taintByTool[req.Call.ID+":"+req.Call.Name] = req.Tainted
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: req.Kind}, nil
		})

		runner, err := computermode.NewRunner(computermode.Config{
			Events:   lg,
			Tools:    allTools,
			Policy:   pol,
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_taint",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			History: []ports.Message{userMessage("read page and act")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}
		if taintByTool["m1:enter_computer_mode"] {
			t.Fatal("first enter_computer_mode should not yet be tainted")
		}
		if taintByTool["c1:browser_snapshot"] {
			t.Fatal("browser_snapshot before ingestion should not yet be tainted")
		}
		if !taintByTool["m2:send_note"] {
			t.Fatal("send_note after untrusted computer-mode summary MUST be tainted")
		}
		if !taintByTool["c3:computer_click"] {
			t.Fatal("computer_click inside second sub-loop MUST inherit parent taint")
		}
	})

	t.Run("SubLoopStepLimitCancellationAndQueue", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 25, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		// 1. Sub-loop step limit returns error to main without switching model.
		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{msg: toolCallMsg("main-text", "", ports.TokenUsage{}, ports.ToolCall{ID: "e_lim", Name: computermode.EnterToolName, Arguments: json.RawMessage(`{"goal":"loop forever"}`)})},
			scriptedTurn{msg: textMsg("main-text", "Screen task timed out after step limit.", ports.TokenUsage{})},
		)
		compDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			scriptedTurn{msg: toolCallMsg("comp-vision", "", ports.TokenUsage{}, ports.ToolCall{ID: "s_loop", Name: "computer_screenshot", Arguments: json.RawMessage(`{}`)})},
		)
		reg := registry.New()
		_ = reg.RegisterDriver("main-eng", mainDrv)
		_ = reg.RegisterDriver("comp-eng", compDrv)

		allTools := loop.NewToolRegistry()
		_ = allTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "frame"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true})

		runner, err := computermode.NewRunner(computermode.Config{
			Events:      lg,
			Tools:       allTools,
			Policy:      ports.AllowAllPolicy{},
			Audit:       loop.NewMemoryAuditRecorder(),
			Registry:    reg,
			MaxSubSteps: 2,
			Clock:       clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_sublimit",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			History: []ports.Message{userMessage("loop")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}
		if len(compDrv.Requests()) != 2 {
			t.Fatalf("comp requests=%d want 2 (MaxSubSteps)", len(compDrv.Requests()))
		}
		out, ok := findToolOutput(mainDrv.Requests()[1].Messages, computermode.EnterToolName)
		if !ok || !out.IsError || !strings.Contains(out.Content, "step limit") {
			t.Fatalf("expected step limit error to main; got (%+v, %v)", out, ok)
		}

		// 2. Active cancellation mid-sub-loop through loop.Queue cancels cleanly.
		enteredSubLoop := make(chan struct{})
		cancelMain := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{msg: toolCallMsg("main-text", "", ports.TokenUsage{}, ports.ToolCall{ID: "e_can", Name: computermode.EnterToolName, Arguments: json.RawMessage(`{"goal":"block"}`)})},
		)
		cancelComp := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			scriptedTurn{
				onStart: func(turnCtx context.Context, _ ports.TurnRequest) error {
					close(enteredSubLoop)
					<-turnCtx.Done()
					return turnCtx.Err()
				},
			},
		)
		regCan := registry.New()
		_ = regCan.RegisterDriver("main-eng", cancelMain)
		_ = regCan.RegisterDriver("comp-eng", cancelComp)
		cancelRunner, _ := computermode.NewRunner(computermode.Config{
			Events:   lg,
			Tools:    allTools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: regCan,
			Clock:    clk,
		})
		q := loop.NewQueue(cancelRunner)
		defer func() { _ = q.Close(context.Background()) }()

		h, err := q.Enqueue(ctx, &loop.Run{
			ID:             "run_cm_cancel",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: "conv_cancel",
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			History: []ports.Message{userMessage("block in computer mode")},
		})
		if err != nil {
			t.Fatalf("Enqueue: %v", err)
		}
		select {
		case <-enteredSubLoop:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for sub-loop start")
		}
		if !q.Cancel("run_cm_cancel") {
			t.Fatal("Queue.Cancel returned false")
		}
		cRes, cErr := h.Wait(ctx)
		if !errors.Is(cErr, loop.ErrRunCancelled) || cRes == nil || cRes.Status != loop.StatusCancelled {
			t.Fatalf("cancelled run=(%+v, %v) want StatusCancelled", cRes, cErr)
		}
	})

	t.Run("OtelSpansMetricsVersionAndLogRedaction", func(t *testing.T) {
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

		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 15, 30, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, providers)

		const (
			secretVal   = "SUPER_SECRET_CM_TOKEN_987"
			privateGoal = "PRIVATE_GOAL_DO_NOT_LOG"
			privateSum  = "PRIVATE_SUMMARY_DO_NOT_LOG"
		)

		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			scriptedTurn{msg: toolCallMsg("main-text", "", ports.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}, ports.ToolCall{
				ID:        "cm_otel_1",
				Name:      computermode.EnterToolName,
				Arguments: json.RawMessage(fmt.Sprintf(`{"goal":"%s %s"}`, privateGoal, secretVal)),
			})},
			scriptedTurn{msg: textMsg("main-text", "Done.", ports.TokenUsage{InputTokens: 12, OutputTokens: 6, TotalTokens: 18})},
		)
		compDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			scriptedTurn{msg: toolCallMsg("comp-vision", "", ports.TokenUsage{InputTokens: 20, OutputTokens: 8, TotalTokens: 28},
				ports.ToolCall{ID: "cm_s1", Name: "computer_screenshot", Arguments: json.RawMessage(`{}`)},
			)},
			scriptedTurn{msg: toolCallMsg("comp-vision", "", ports.TokenUsage{InputTokens: 18, OutputTokens: 9, TotalTokens: 27},
				ports.ToolCall{ID: "cm_l1", Name: computermode.LeaveToolName, Arguments: json.RawMessage(fmt.Sprintf(`{"summary":"%s %s"}`, privateSum, secretVal))},
			)},
		)

		reg := registry.New()
		_ = reg.RegisterDriver("main-eng", mainDrv)
		_ = reg.RegisterDriver("comp-eng", compDrv)

		allTools := loop.NewToolRegistry()
		_ = allTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			clk.Advance(50 * time.Millisecond)
			return loop.ToolResult{Content: "frame " + secretVal, Summary: "Captured frame"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true})

		runner, err := computermode.NewRunner(computermode.Config{
			Events:    lg,
			Tools:     allTools,
			Policy:    ports.AllowAllPolicy{},
			Audit:     loop.NewMemoryAuditRecorder(),
			Registry:  reg,
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_otel",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Origin:         "user",
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			Secrets: []contextasm.NamedSecret{{Name: "API_TOKEN", Value: secretVal}},
			History: []ports.Message{userMessage("check screen")},
		})
		if err != nil || res.Status != loop.StatusDone {
			t.Fatalf("Execute=(%+v, %v) want done", res, err)
		}

		// Verify secret was scrubbed from summary returned to main model.
		out, ok := findToolOutput(mainDrv.Requests()[1].Messages, computermode.EnterToolName)
		if !ok || strings.Contains(out.Content, secretVal) || !strings.Contains(out.Content, "[secret:API_TOKEN]") {
			t.Fatalf("summary secret redaction failed: %+v", out)
		}

		// Verify OTel metrics carry service.version == buildinfo.FullVersion() and zero entity IDs.
		var rm metricdata.ResourceMetrics
		if err := manualReader.Collect(ctx, &rm); err != nil {
			t.Fatalf("manualReader.Collect: %v", err)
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
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				switch d := m.Data.(type) {
				case metricdata.Sum[int64]:
					for _, dp := range d.DataPoints {
						assertNoForbiddenAttrs(t, m.Name, dp.Attributes.ToSlice())
					}
				case metricdata.Histogram[float64]:
					for _, dp := range d.DataPoints {
						assertNoForbiddenAttrs(t, m.Name, dp.Attributes.ToSlice())
					}
				}
			}
		}

		// Verify spans share one trace_id across parent run.execute and child run.computer_mode spans.
		if err := providers.TracerProvider.ForceFlush(ctx); err != nil {
			t.Fatalf("ForceFlush: %v", err)
		}
		spans := spanExp.GetSpans()
		seenSpans := map[string]bool{}
		var rootTraceID string
		for _, sp := range spans {
			seenSpans[sp.Name] = true
			if sp.Name == "run.execute" {
				rootTraceID = sp.SpanContext.TraceID().String()
			}
		}
		for _, want := range []string{"run.execute", "run.computer_mode", "run.computer_mode.model_turn", "run.policy_decide", "run.tool_dispatch"} {
			if !seenSpans[want] {
				t.Fatalf("missing expected span %q; got %v", want, seenSpans)
			}
		}
		if rootTraceID == "" {
			t.Fatal("missing root trace_id")
		}
		for _, sp := range spans {
			if strings.HasPrefix(sp.Name, "run.") && sp.SpanContext.TraceID().String() != rootTraceID {
				t.Fatalf("span %q trace_id=%s want %s", sp.Name, sp.SpanContext.TraceID(), rootTraceID)
			}
		}

		// Verify structured log run.run_computer_mode carries required fields and leaks zero secrets or content.
		rawLogs := logBuf.String()
		for _, forbidden := range []string{secretVal, privateGoal, privateSum} {
			if strings.Contains(rawLogs, forbidden) {
				t.Fatalf("structured logs leaked forbidden text %q", forbidden)
			}
		}
		foundCMLog := false
		for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("invalid json log line %q: %v", line, err)
			}
			if rec["msg"] == computermode.EventLogName {
				foundCMLog = true
				for _, field := range []string{"account_id", "bot_id", "run_id", "outcome", "version", "commit", "trace_id", "span_id"} {
					if rec[field] == nil || rec[field] == "" {
						t.Fatalf("run.run_computer_mode log missing required field %q: %v", field, rec)
					}
				}
			}
		}
		if !foundCMLog {
			t.Fatalf("expected run.run_computer_mode log line; got:\n%s", rawLogs)
		}
	})

	t.Run("InvalidArgsNestedEnterAndImplicitExit", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 14, 55, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		mainDrv := newScriptedDriver("main-eng", false, []string{"main-text"},
			// 1. Main model passes empty goal -> rejected cleanly without touching computer model.
			scriptedTurn{
				msg: toolCallMsg("main-text", "Bad call", ports.TokenUsage{InputTokens: 5, OutputTokens: 3, TotalTokens: 8}, ports.ToolCall{
					ID:        "enter_bad",
					Name:      computermode.EnterToolName,
					Arguments: json.RawMessage(`{"goal":"   "}`),
				}),
			},
			// 2. Main model retries with valid goal -> computer model hits nested enter, invalid leave, then implicit text exit.
			scriptedTurn{
				msg: toolCallMsg("main-text", "Valid call", ports.TokenUsage{InputTokens: 8, OutputTokens: 4, TotalTokens: 12}, ports.ToolCall{
					ID:        "enter_ok",
					Name:      computermode.EnterToolName,
					Arguments: json.RawMessage(`{"goal":"Inspect settings dialog"}`),
				}),
			},
			scriptedTurn{
				msg: textMsg("main-text", "Settings inspected.", ports.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}),
			},
		)

		compDrv := newScriptedDriver("comp-eng", true, []string{"comp-vision"},
			// Sub-turn 1: attempts nested enter_computer_mode and empty leave_computer_mode.
			scriptedTurn{
				msg: toolCallMsg("comp-vision", "Trying bad calls", ports.TokenUsage{InputTokens: 10, OutputTokens: 6, TotalTokens: 16},
					ports.ToolCall{ID: "nested_enter", Name: computermode.EnterToolName, Arguments: json.RawMessage(`{"goal":"recurse"}`)},
					ports.ToolCall{ID: "bad_leave", Name: computermode.LeaveToolName, Arguments: json.RawMessage(`{"summary":""}`)},
				),
			},
			// Sub-turn 2: stops with plain text (implicit completion).
			scriptedTurn{
				msg: textMsg("comp-vision", "Observed Dark Mode enabled in Settings.", ports.TokenUsage{InputTokens: 12, OutputTokens: 8, TotalTokens: 20}),
			},
		)

		reg := registry.New()
		if err := reg.RegisterDriver("main-eng", mainDrv); err != nil {
			t.Fatalf("RegisterDriver main: %v", err)
		}
		if err := reg.RegisterDriver("comp-eng", compDrv); err != nil {
			t.Fatalf("RegisterDriver comp: %v", err)
		}

		allTools := loop.NewToolRegistry()
		if err := allTools.Register("computer_screenshot", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "frame"}, nil
		}, &ports.ToolAnnotations{ReadOnlyHint: true}); err != nil {
			t.Fatalf("Register computer_screenshot: %v", err)
		}

		runner, err := computermode.NewRunner(computermode.Config{
			Events:   lg,
			Tools:    allTools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: reg,
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cm_ac3_edges",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Origin:         "user",
			Models: registry.ModelRoles{
				Main:     registry.ModelRef{Engine: "main-eng", Model: "main-text"},
				Computer: &registry.ModelRef{Engine: "comp-eng", Model: "comp-vision"},
			},
			History: []ports.Message{userMessage("Check settings.")},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone {
			t.Fatalf("status=%q want done", res.Status)
		}
		if got := len(compDrv.Requests()); got != 2 {
			t.Fatalf("computer requests=%d want 2 (empty goal must not invoke computer model)", got)
		}
		mainReqs := mainDrv.Requests()
		if len(mainReqs) != 3 {
			t.Fatalf("main requests=%d want 3", len(mainReqs))
		}
		// Main turn 3 must receive the implicit summary from computer model.
		var sawImplicit bool
		for _, m := range mainReqs[2].Messages {
			for _, b := range m.Blocks {
				if b.ToolOutput != nil && b.ToolOutput.ToolCallID == "enter_ok" {
					if !b.ToolOutput.IsError && strings.Contains(b.ToolOutput.Content, "Dark Mode enabled") {
						sawImplicit = true
					}
				}
			}
		}
		if !sawImplicit {
			t.Fatalf("expected implicit summary in main turn 3; messages=%+v", mainReqs[2].Messages)
		}
	})
}

type conditionalFailAudit struct {
	inner    *loop.MemoryAuditRecorder
	failWhen func(loop.AuditEntry) error
}

func (a *conditionalFailAudit) Record(ctx context.Context, entry loop.AuditEntry) (string, error) {
	if a.failWhen != nil {
		if err := a.failWhen(entry); err != nil {
			return "", err
		}
	}
	return a.inner.Record(ctx, entry)
}
