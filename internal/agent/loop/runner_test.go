// Ticket: RUN-LOOP
package loop_test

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
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
	mcpfake "github.com/hugo-ai/hugo/pkg/ports/mcp/fake"
)

const (
	acctAcme = "acct_acme"
	botAtlas = "bot_atlas"
	convOne  = "conv_one"
)

var defaultFixturePath = filepath.Join("..", "..", "..", "fixtures", "data", "llm", "default.yaml")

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

func newRegistryWithFakeDriver(t *testing.T, drv ports.Driver) *registry.Registry {
	t.Helper()
	reg := registry.New()
	if err := reg.RegisterDriver("fake", drv); err != nil {
		t.Fatalf("RegisterDriver: %v", err)
	}
	return reg
}

func fakeModels() registry.ModelRoles {
	return registry.ModelRoles{
		Main: registry.ModelRef{
			Engine: "fake",
			Model:  "fake-fast",
		},
	}
}

func userMessage(text string) ports.Message {
	return ports.Message{
		Role: ports.RoleUser,
		Blocks: []ports.ContentBlock{
			{Kind: ports.BlockKindText, Text: text},
		},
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

// TestAC1_OneToolCallOrderedEventsAndRealEventLog covers AC-1:
// Given script `one-tool-call` and a policy that allows it, when the run executes,
// then events message, tool.started, tool.finished and run.finished are appended in that order.
func TestAC1_OneToolCallOrderedEventsAndRealEventLog(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk, nil)

	drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("one-tool-call"))
	if err != nil {
		t.Fatalf("enginefake.NewFromFile: %v", err)
	}
	reg := newRegistryWithFakeDriver(t, drv)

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

	tools := loop.NewToolRegistry()
	var echoCalls atomic.Int32
	if err := tools.Register(
		"echo",
		func(_ context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
			echoCalls.Add(1)
			recordStep("dispatch:" + tc.Call.Name)
			var args struct {
				Text string `json:"text"`
			}
			if unmarshalErr := json.Unmarshal(tc.Call.Arguments, &args); unmarshalErr != nil {
				return loop.ToolResult{IsError: true}, unmarshalErr
			}
			clk.Advance(25 * time.Millisecond)
			return loop.ToolResult{
				Content: args.Text,
				Summary: "echoed text",
			}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Echo input text"),
		loop.WithClass(loop.ToolClassBuiltin),
	); err != nil {
		t.Fatalf("tools.Register: %v", err)
	}

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:   lg,
		Tools:    tools,
		Policy:   ports.AllowAllPolicy{},
		Audit:    auditRec,
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_ac1",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		PolicyMode:     ports.PolicyModeFull,
		Models:         fakeModels(),
		History:        []ports.Message{userMessage("run one tool call")},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("status=%q want %q", res.Status, loop.StatusDone)
	}
	if res.Steps != 2 {
		t.Fatalf("steps=%d want 2", res.Steps)
	}
	if got := echoCalls.Load(); got != 1 {
		t.Fatalf("echo handler calls=%d want 1", got)
	}
	if res.Usage.InputTokens != 24 || res.Usage.OutputTokens != 14 {
		t.Fatalf("usage=%+v want input=24 output=14", res.Usage)
	}
	if res.FinalMessage == nil || res.FinalMessage.Text() != "Tool returned hello." {
		t.Fatalf("final message=%v want %q", res.FinalMessage, "Tool returned hello.")
	}

	// Verify audit row was recorded STRICTLY before tool dispatch (DOMAIN-FLOWS.md F2).
	wantOrder := []string{"audit:echo:allowed", "dispatch:echo"}
	if !slices.Equal(execOrder, wantOrder) {
		t.Fatalf("execution order=%v want %v", execOrder, wantOrder)
	}

	// Verify event ordering in SQLite event log: message.created -> tool.started -> tool.finished -> run.finished.
	envs := listAllEvents(t, ctx, lg, botAtlas, convOne)
	var types []string
	for _, env := range envs {
		types = append(types, env.Type)
	}

	requiredSubseq := []string{
		string(gen.EventTypeRunStarted),
		string(gen.EventTypeMessageCreated),
		string(gen.EventTypeToolStarted),
		string(gen.EventTypeToolFinished),
		string(gen.EventTypeMessageCreated),
		string(gen.EventTypeRunFinished),
	}
	cursor := 0
	for _, evType := range types {
		if cursor < len(requiredSubseq) && evType == requiredSubseq[cursor] {
			cursor++
		}
	}
	if cursor != len(requiredSubseq) {
		t.Fatalf("events=%v did not contain ordered subsequence %v (matched up to index %d)", types, requiredSubseq, cursor)
	}

	// Confirm run.delta events were forwarded and folded into message.created.
	deltaCount := 0
	for _, evType := range types {
		if evType == string(gen.EventTypeRunDelta) {
			deltaCount++
		}
	}
	if deltaCount == 0 {
		t.Fatalf("expected run.delta events to be appended during streaming; got types=%v", types)
	}
}

// TestAC2_PolicyDenySkipsToolAndFeedsDenialToModel covers AC-2:
// Given the policy denies the call, when the run continues, then the tool handler never runs
// and the model receives the denial text.
func TestAC2_PolicyDenySkipsToolAndFeedsDenialToModel(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 5, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk, nil)

	drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("one-tool-call"))
	if err != nil {
		t.Fatalf("enginefake.NewFromFile: %v", err)
	}
	reg := newRegistryWithFakeDriver(t, drv)

	var handlerCalls atomic.Int32
	tools := loop.NewToolRegistry()
	if err := tools.Register(
		"echo",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			handlerCalls.Add(1)
			return loop.ToolResult{Content: "MUST NOT EXECUTE"}, nil
		},
		nil,
	); err != nil {
		t.Fatalf("tools.Register: %v", err)
	}

	denialReason := "org hard block rule R-99"
	pol := ports.NewScriptedPolicy(ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeDeny,
		Kind:    ports.ActionKindChange,
		RuleID:  "R-99",
		Reason:  denialReason,
		Step:    "rule",
	})
	auditRec := loop.NewMemoryAuditRecorder()

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:   lg,
		Tools:    tools,
		Policy:   pol,
		Audit:    auditRec,
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_ac2",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		Models:         fakeModels(),
		History:        []ports.Message{userMessage("run one tool call")},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("status=%q want %q", res.Status, loop.StatusDone)
	}
	if got := handlerCalls.Load(); got != 0 {
		t.Fatalf("denied tool handler executed %d times; want 0", got)
	}

	// Verify the second model request carries the tool denial text back to the model.
	reqs := drv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("model requests=%d want 2", len(reqs))
	}
	foundDenial := false
	for _, m := range reqs[1].Messages {
		if m.Role != ports.RoleTool {
			continue
		}
		for _, b := range m.Blocks {
			if b.Kind == ports.BlockKindToolResult && b.ToolOutput != nil {
				if b.ToolOutput.IsError && strings.Contains(b.ToolOutput.Content, denialReason) {
					foundDenial = true
				}
			}
		}
	}
	if !foundDenial {
		t.Fatalf("second turn did not receive denial text %q in tool_result messages: %+v", denialReason, reqs[1].Messages)
	}

	// Verify audit entry recorded denial and no tool.started event was appended.
	entries := auditRec.Entries()
	if len(entries) != 1 || entries[0].Outcome != "denied" || entries[0].Decision.RuleID != "R-99" {
		t.Fatalf("unexpected audit entries: %+v", entries)
	}
	envs := listAllEvents(t, ctx, lg, botAtlas, convOne)
	for _, env := range envs {
		if env.Type == string(gen.EventTypeToolStarted) {
			t.Fatalf("denied call must not emit tool.started; events=%+v", envs)
		}
	}
}

// endlessToolDriver emits a tool call on every Stream invocation to trigger the 50-step limit.
type endlessToolDriver struct {
	calls atomic.Int32
}

func (d *endlessToolDriver) Kind() ports.Kind { return ports.KindAPI }

func (d *endlessToolDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:           "fake",
		DisplayName:  "Endless Fake",
		Kind:         ports.KindAPI,
		Capabilities: ports.EngineCapabilities{Streaming: true, ToolCalls: true, SystemPrompt: true},
	}
}

func (d *endlessToolDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return []ports.ModelInfo{
		{ID: "fake-fast", DisplayName: "Fake Fast", ToolCalls: true, ContextWindow: 128000},
	}, nil
}

func (d *endlessToolDriver) Stream(ctx context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	n := d.calls.Add(1)
	callID := fmt.Sprintf("loop_call_%d", n)
	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: fmt.Sprintf("step %d", n)}
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Model:      "fake-fast",
		StopReason: ports.StopReasonToolUse,
		Usage:      ports.TokenUsage{InputTokens: 5, OutputTokens: 3, TotalTokens: 8},
		Blocks: []ports.ContentBlock{
			{Kind: ports.BlockKindText, Text: fmt.Sprintf("step %d", n)},
			{
				Kind: ports.BlockKindToolCall,
				ToolCall: &ports.ToolCall{
					ID:        callID,
					Name:      "ping",
					Arguments: json.RawMessage(`{}`),
				},
			},
		},
	}, nil
}

// TestAC3_StepLimitFailsWithoutRetry covers AC-3:
// Given 50 steps without a final answer, when the limit is hit, then the run fails with
// `step_limit` and is not retried.
func TestAC3_StepLimitFailsWithoutRetry(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 10, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk, nil)

	drv := &endlessToolDriver{}
	reg := newRegistryWithFakeDriver(t, drv)

	tools := loop.NewToolRegistry()
	var pingCalls atomic.Int32
	if err := tools.Register(
		"ping",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			pingCalls.Add(1)
			return loop.ToolResult{Content: "pong"}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
	); err != nil {
		t.Fatalf("tools.Register: %v", err)
	}

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:   lg,
		Tools:    tools,
		Policy:   ports.AllowAllPolicy{},
		Audit:    loop.NewMemoryAuditRecorder(),
		Registry: reg,
		Clock:    clk,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// Execute via Queue to confirm neither Runner nor Queue retries a step_limit failure.
	q := loop.NewQueue(runner)
	defer func() { _ = q.Close(context.Background()) }()

	h, err := q.Enqueue(ctx, &loop.Run{
		ID:             "run_ac3",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		Models:         fakeModels(),
		History:        []ports.Message{userMessage("keep looping")},
	})
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	res, execErr := h.Wait(ctx)
	if !errors.Is(execErr, loop.ErrStepLimit) {
		t.Fatalf("err=%v want ErrStepLimit", execErr)
	}
	if res == nil || res.Status != loop.StatusFailed || res.ErrorCode != "step_limit" {
		t.Fatalf("res=%+v want status=failed error_code=step_limit", res)
	}
	if res.Steps != loop.DefaultMaxSteps {
		t.Fatalf("steps=%d want %d", res.Steps, loop.DefaultMaxSteps)
	}
	if got := drv.calls.Load(); got != loop.DefaultMaxSteps {
		t.Fatalf("driver calls=%d want exactly %d (must not retry)", got, loop.DefaultMaxSteps)
	}
	if got := pingCalls.Load(); got != loop.DefaultMaxSteps {
		t.Fatalf("tool calls=%d want exactly %d", got, loop.DefaultMaxSteps)
	}

	envs := listAllEvents(t, ctx, lg, botAtlas, convOne)
	foundFailed := false
	for _, env := range envs {
		if env.Type != string(gen.EventTypeRunFailed) {
			continue
		}
		var ev gen.RunFailedEvent
		if err := json.Unmarshal(env.Data, &ev); err != nil {
			t.Fatalf("unmarshal run.failed: %v", err)
		}
		if ev.ErrorCode == "step_limit" && ev.Status == string(loop.StatusFailed) {
			foundFailed = true
		}
	}
	if !foundFailed {
		t.Fatalf("expected run.failed event with error_code=step_limit in event log")
	}
}

// TestAC4_OtelMetricsResourceVersionAndLogRedaction covers AC-4:
// Verifies hugo.runs, hugo.run.duration, and hugo.tool.calls are emitted with service.version
// equal to buildinfo.FullVersion(), zero forbidden ID attributes, and structured run.run_loop
// logs free of secrets and message content.
func TestAC4_OtelMetricsResourceVersionAndLogRedaction(t *testing.T) {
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

	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 15, 0, 0, time.UTC))
	lg := openTestEventLog(t, clk, providers)

	drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("one-tool-call"))
	if err != nil {
		t.Fatalf("enginefake.NewFromFile: %v", err)
	}
	reg := newRegistryWithFakeDriver(t, drv)

	tools := loop.NewToolRegistry()
	if err := tools.Register(
		"echo",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			clk.Advance(150 * time.Millisecond)
			return loop.ToolResult{
				Content: "hello SUPER_SECRET_TOKEN_XYZ",
				Summary: "echo completed",
			}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithClass(loop.ToolClassBuiltin),
	); err != nil {
		t.Fatalf("tools.Register: %v", err)
	}

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    lg,
		Tools:     tools,
		Policy:    ports.AllowAllPolicy{},
		Audit:     loop.NewMemoryAuditRecorder(),
		Registry:  reg,
		Clock:     clk,
		Telemetry: providers,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	if _, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_ac4_ok",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Origin:         "user",
		Models:         fakeModels(),
		History:        []ports.Message{userMessage("run one tool call PRIVATE_BODY_DO_NOT_LOG")},
		Secrets:        []contextasm.NamedSecret{{Name: "API_TOKEN", Value: "SUPER_SECRET_TOKEN_XYZ"}},
	}); err != nil {
		t.Fatalf("Execute: %v", err)
	}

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
	wantVersion := buildinfo.FullVersion()
	if svcVersion != wantVersion {
		t.Fatalf("resource service.version=%q want %q", svcVersion, wantVersion)
	}

	var (
		sawRuns        bool
		sawRunDuration bool
		sawToolCalls   bool
	)
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch m.Name {
			case telemetry.MetricRuns:
				sawRuns = true
				if m.Unit != "1" {
					t.Fatalf("hugo.runs unit=%q want 1", m.Unit)
				}
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok || len(sum.DataPoints) == 0 {
					t.Fatalf("hugo.runs missing datapoints: %#v", m.Data)
				}
				for _, dp := range sum.DataPoints {
					assertNoForbiddenAttrs(t, m.Name, dp.Attributes.ToSlice())
					if dp.Value < 1 {
						t.Fatalf("hugo.runs value=%d want >=1", dp.Value)
					}
				}
			case telemetry.MetricRunDuration:
				sawRunDuration = true
				if m.Unit != "s" {
					t.Fatalf("hugo.run.duration unit=%q want s", m.Unit)
				}
				hist, ok := m.Data.(metricdata.Histogram[float64])
				if !ok || len(hist.DataPoints) == 0 {
					t.Fatalf("hugo.run.duration missing datapoints: %#v", m.Data)
				}
				for _, dp := range hist.DataPoints {
					assertNoForbiddenAttrs(t, m.Name, dp.Attributes.ToSlice())
					if dp.Count < 1 || dp.Sum <= 0 {
						t.Fatalf("hugo.run.duration datapoint=%+v want count>=1 sum>0", dp)
					}
				}
			case telemetry.MetricToolCalls:
				sawToolCalls = true
				if m.Unit != "1" {
					t.Fatalf("hugo.tool.calls unit=%q want 1", m.Unit)
				}
				sum, ok := m.Data.(metricdata.Sum[int64])
				if !ok || len(sum.DataPoints) == 0 {
					t.Fatalf("hugo.tool.calls missing datapoints: %#v", m.Data)
				}
				for _, dp := range sum.DataPoints {
					assertNoForbiddenAttrs(t, m.Name, dp.Attributes.ToSlice())
					if dp.Value < 1 {
						t.Fatalf("hugo.tool.calls value=%d want >=1", dp.Value)
					}
				}
			}
		}
	}
	if !sawRuns || !sawRunDuration || !sawToolCalls {
		t.Fatalf("missing required metrics: runs=%v run_duration=%v tool_calls=%v", sawRuns, sawRunDuration, sawToolCalls)
	}

	// Verify one trace per run with spans for model call, policy decision, and tool dispatch.
	if err := providers.TracerProvider.ForceFlush(ctx); err != nil {
		t.Fatalf("TracerProvider.ForceFlush: %v", err)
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
	for _, wantSpan := range []string{"run.execute", "run.model_turn", "run.policy_decide", "run.tool_dispatch"} {
		if !seenSpans[wantSpan] {
			t.Fatalf("missing expected span %q; recorded spans=%v", wantSpan, seenSpans)
		}
	}
	if rootTraceID == "" {
		t.Fatal("run.execute span missing trace_id")
	}
	for _, sp := range spans {
		if strings.HasPrefix(sp.Name, "run.") && sp.SpanContext.TraceID().String() != rootTraceID {
			t.Fatalf("span %q has trace_id=%s want %s", sp.Name, sp.SpanContext.TraceID(), rootTraceID)
		}
	}

	// Verify structured log contract for "run.run_loop" and zero leakage of secrets/content.
	rawLogs := logBuf.String()
	if strings.Contains(rawLogs, "SUPER_SECRET_TOKEN_XYZ") {
		t.Fatal("secret value leaked into structured logs")
	}
	if strings.Contains(rawLogs, "PRIVATE_BODY_DO_NOT_LOG") {
		t.Fatal("message content leaked into structured logs")
	}

	foundRunLog := false
	for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid json log line %q: %v", line, err)
		}
		if rec["msg"] == "run.run_loop" {
			foundRunLog = true
			for _, reqField := range []string{"account_id", "bot_id", "run_id", "outcome", "version", "commit"} {
				if rec[reqField] == nil || rec[reqField] == "" {
					t.Fatalf("run.run_loop log missing field %q: %v", reqField, rec)
				}
			}
		}
	}
	if !foundRunLog {
		t.Fatalf("expected run.run_loop structured log line; got:\n%s", rawLogs)
	}
}

func assertNoForbiddenAttrs(t *testing.T, metricName string, attrs []attribute.KeyValue) {
	t.Helper()
	for _, kv := range attrs {
		if telemetry.IsForbiddenMetricAttrKey(string(kv.Key)) {
			t.Fatalf("metric %s carried forbidden entity-ID attribute %q=%v", metricName, kv.Key, kv.Value.AsString())
		}
	}
}

// TestAC5_ScriptedScenariosQueueAndSafetyInvariants covers AC-5 and all required runner,
// dispatcher, and queue scenarios:
// no tool, ask then allow, ask then deny, audit-before-dispatch failure, cancel (active & queued),
// per-conversation serialization, cross-conversation parallelism, MCP untrusted tainting, and compaction.
func TestAC5_ScriptedScenariosQueueAndSafetyInvariants(t *testing.T) {
	t.Run("NoTool", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 0, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("default"))
		if err != nil {
			t.Fatalf("enginefake.NewFromFile: %v", err)
		}
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:   lg,
			Policy:   ports.AllowAllPolicy{},
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: newRegistryWithFakeDriver(t, drv),
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_no_tool",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History:        []ports.Message{userMessage("hello")},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone || res.Steps != 1 {
			t.Fatalf("res=%+v want status=done steps=1", res)
		}
		if res.FinalMessage == nil || res.FinalMessage.Text() != "Hello from HUGO fake LLM." {
			t.Fatalf("final message=%v", res.FinalMessage)
		}
		for _, env := range listAllEvents(t, ctx, lg, botAtlas, convOne) {
			if env.Type == string(gen.EventTypeToolStarted) || env.Type == string(gen.EventTypeToolFinished) {
				t.Fatalf("unexpected tool event in no-tool run: %s", env.Type)
			}
		}
	})

	t.Run("AskThenAllow", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 5, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("one-tool-call"))
		if err != nil {
			t.Fatalf("enginefake.NewFromFile: %v", err)
		}
		tools := loop.NewToolRegistry()
		var calls atomic.Int32
		if err := tools.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			calls.Add(1)
			return loop.ToolResult{Content: "hello"}, nil
		}, nil); err != nil {
			t.Fatalf("Register: %v", err)
		}

		pol := ports.NewScriptedPolicy(ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindSend,
			Reason:  "send requires human confirmation",
			Step:    "kind",
		})
		appr := ports.NewScriptedApprovals(ports.ApprovalAnswer{
			Kind:       ports.ApprovalAllowOnce,
			Allowed:    true,
			AnsweredBy: "owner@acme.test",
		})
		auditRec := loop.NewMemoryAuditRecorder()

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    lg,
			Tools:     tools,
			Policy:    pol,
			Approvals: appr,
			Audit:     auditRec,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_ask_allow",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History:        []ports.Message{userMessage("run one tool call")},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone || calls.Load() != 1 {
			t.Fatalf("status=%q calls=%d want done, 1", res.Status, calls.Load())
		}

		entries := auditRec.Entries()
		if len(entries) != 1 || entries[0].Outcome != "allowed" || entries[0].ApprovalAnswer != ports.ApprovalAllowOnce {
			t.Fatalf("unexpected audit entries: %+v", entries)
		}

		var types []string
		for _, env := range listAllEvents(t, ctx, lg, botAtlas, convOne) {
			types = append(types, env.Type)
		}
		want := []string{
			string(gen.EventTypeApprovalRequested),
			string(gen.EventTypeApprovalAnswered),
			string(gen.EventTypeAuditAppended),
			string(gen.EventTypeToolStarted),
			string(gen.EventTypeToolFinished),
			string(gen.EventTypeRunFinished),
		}
		idx := 0
		for _, typ := range types {
			if idx < len(want) && typ == want[idx] {
				idx++
			}
		}
		if idx != len(want) {
			t.Fatalf("events=%v missing ordered sequence %v", types, want)
		}
	})

	t.Run("AskThenDeny", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 10, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("one-tool-call"))
		if err != nil {
			t.Fatalf("enginefake.NewFromFile: %v", err)
		}
		tools := loop.NewToolRegistry()
		var calls atomic.Int32
		if err := tools.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			calls.Add(1)
			return loop.ToolResult{Content: "MUST NOT RUN"}, nil
		}, nil); err != nil {
			t.Fatalf("Register: %v", err)
		}

		pol := ports.NewScriptedPolicy(ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    ports.ActionKindSend,
			Reason:  "confirm before sending",
		})
		appr := ports.NewScriptedApprovals(ports.ApprovalAnswer{
			Kind:       ports.ApprovalDeny,
			Allowed:    false,
			AnsweredBy: "owner@acme.test",
			Note:       "wrong recipient",
		})
		auditRec := loop.NewMemoryAuditRecorder()

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    lg,
			Tools:     tools,
			Policy:    pol,
			Approvals: appr,
			Audit:     auditRec,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_ask_deny",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History:        []ports.Message{userMessage("run one tool call")},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone {
			t.Fatalf("status=%q want done", res.Status)
		}
		if calls.Load() != 0 {
			t.Fatalf("denied approval must never execute tool; calls=%d", calls.Load())
		}

		// Confirm model received the user's refusal in step 2.
		reqs := drv.Requests()
		if len(reqs) != 2 {
			t.Fatalf("requests=%d want 2", len(reqs))
		}
		sawUserRefusal := false
		for _, m := range reqs[1].Messages {
			if m.Role == ports.RoleTool {
				for _, b := range m.Blocks {
					if b.ToolOutput != nil && b.ToolOutput.IsError && strings.Contains(b.ToolOutput.Content, "the user said no (wrong recipient)") {
						sawUserRefusal = true
					}
				}
			}
		}
		if !sawUserRefusal {
			t.Fatalf("model did not receive user refusal text: %+v", reqs[1].Messages)
		}

		entries := auditRec.Entries()
		if len(entries) != 1 || entries[0].Outcome != "approval_denied" || entries[0].ApprovalAnswer != ports.ApprovalDeny {
			t.Fatalf("unexpected audit entries: %+v", entries)
		}
	})

	t.Run("AuditFailureBlocksDispatch", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 15, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("one-tool-call"))
		if err != nil {
			t.Fatalf("enginefake.NewFromFile: %v", err)
		}
		tools := loop.NewToolRegistry()
		var calls atomic.Int32
		if err := tools.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			calls.Add(1)
			return loop.ToolResult{Content: "MUST NOT RUN"}, nil
		}, nil); err != nil {
			t.Fatalf("Register: %v", err)
		}

		auditRec := loop.NewMemoryAuditRecorder()
		auditRec.SetNextError(errors.New("audit disk full"))

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:   lg,
			Tools:    tools,
			Policy:   ports.AllowAllPolicy{},
			Audit:    auditRec,
			Registry: newRegistryWithFakeDriver(t, drv),
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_audit_fail",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History:        []ports.Message{userMessage("run one tool call")},
		})
		if !errors.Is(err, loop.ErrAuditFailed) {
			t.Fatalf("err=%v want ErrAuditFailed", err)
		}
		if res == nil || res.Status != loop.StatusFailed || res.ErrorCode != "audit_failed" {
			t.Fatalf("res=%+v want failed/audit_failed", res)
		}
		if calls.Load() != 0 {
			t.Fatalf("tool handler MUST NOT run when audit fails; calls=%d", calls.Load())
		}
	})

	t.Run("CancelActiveAndQueuedRuns", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 20, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		drv, err := enginefake.NewFromFile(defaultFixturePath, enginefake.WithScript("one-tool-call"))
		if err != nil {
			t.Fatalf("enginefake.NewFromFile: %v", err)
		}
		tools := loop.NewToolRegistry()
		_ = tools.Register("echo", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "ok"}, nil
		}, nil)

		// Blocking Approvals.Await parks run 1 until Queue.Cancel(run_1) interrupts it.
		awaitStarted := make(chan struct{})
		blockingAppr := &blockingApprovals{onAwait: func() { close(awaitStarted) }}
		pol := ports.NewScriptedPolicy(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindChange})

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    lg,
			Tools:     tools,
			Policy:    pol,
			Approvals: blockingAppr,
			Audit:     loop.NewMemoryAuditRecorder(),
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		q := loop.NewQueue(runner)
		defer func() { _ = q.Close(context.Background()) }()

		h1, err := q.Enqueue(ctx, &loop.Run{
			ID:             "run_active_cancel",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History:        []ports.Message{userMessage("run one tool call")},
		})
		if err != nil {
			t.Fatalf("Enqueue h1: %v", err)
		}

		select {
		case <-awaitStarted:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for run 1 to park on approval")
		}

		// Enqueue run 2 on the same conversation; it stays queued behind run 1.
		h2, err := q.Enqueue(ctx, &loop.Run{
			ID:             "run_queued_cancel",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History:        []ports.Message{userMessage("run one tool call")},
		})
		if err != nil {
			t.Fatalf("Enqueue h2: %v", err)
		}

		if st, ok := q.Status("run_queued_cancel"); !ok || st != loop.StatusQueued {
			t.Fatalf("queued run status=(%q, %v) want (queued, true)", st, ok)
		}

		// Cancel queued run 2 first: completes immediately without waiting for run 1.
		if !q.Cancel("run_queued_cancel") {
			t.Fatal("Cancel(run_queued_cancel) returned false")
		}
		res2, err2 := h2.Wait(ctx)
		if !errors.Is(err2, loop.ErrRunCancelled) || res2.Status != loop.StatusCancelled {
			t.Fatalf("queued cancel result=(%+v, %v) want cancelled", res2, err2)
		}

		// Cancel active run 1: interrupts Approvals.Await and records run.cancelled.
		if !q.Cancel("run_active_cancel") {
			t.Fatal("Cancel(run_active_cancel) returned false")
		}
		res1, err1 := h1.Wait(ctx)
		if !errors.Is(err1, loop.ErrRunCancelled) || res1.Status != loop.StatusCancelled {
			t.Fatalf("active cancel result=(%+v, %v) want cancelled", res1, err1)
		}

		cancelledRuns := map[string]bool{}
		for _, env := range listAllEvents(t, ctx, lg, botAtlas, convOne) {
			if env.Type == string(gen.EventTypeRunCancelled) {
				cancelledRuns[env.RunID] = true
			}
		}
		if !cancelledRuns["run_active_cancel"] || !cancelledRuns["run_queued_cancel"] {
			t.Fatalf("expected run.cancelled for both cancelled runs; got %v", cancelledRuns)
		}
	})

	t.Run("QueueSerializesPerConversationAndParallelizesAcrossConversations", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)

		var (
			convAActive   atomic.Int32
			convAMaxConc  atomic.Int32
			convAOrderMu  sync.Mutex
			convAOrder    []string
			bothInFlight  = make(chan struct{})
			parallelCount atomic.Int32
		)

		exec := executorFunc(func(runCtx context.Context, run *loop.Run) (*loop.RunResult, error) {
			switch run.ConversationID {
			case "conv_serial":
				cur := convAActive.Add(1)
				for {
					prev := convAMaxConc.Load()
					if cur <= prev || convAMaxConc.CompareAndSwap(prev, cur) {
						break
					}
				}
				convAOrderMu.Lock()
				convAOrder = append(convAOrder, "start:"+run.ID)
				convAOrderMu.Unlock()

				time.Sleep(30 * time.Millisecond)

				convAOrderMu.Lock()
				convAOrder = append(convAOrder, "end:"+run.ID)
				convAOrderMu.Unlock()
				convAActive.Add(-1)
				return &loop.RunResult{RunID: run.ID, Status: loop.StatusDone}, nil

			case "conv_par_1", "conv_par_2":
				if parallelCount.Add(1) == 2 {
					close(bothInFlight)
				}
				select {
				case <-bothInFlight:
					return &loop.RunResult{RunID: run.ID, Status: loop.StatusDone}, nil
				case <-runCtx.Done():
					return &loop.RunResult{RunID: run.ID, Status: loop.StatusCancelled}, runCtx.Err()
				case <-time.After(3 * time.Second):
					return &loop.RunResult{RunID: run.ID, Status: loop.StatusFailed}, errors.New("parallel conversations serialized unexpectedly")
				}
			default:
				return &loop.RunResult{RunID: run.ID, Status: loop.StatusDone}, nil
			}
		})

		q := loop.NewQueue(exec)
		defer func() { _ = q.Close(context.Background()) }()

		hA1, err := q.Enqueue(ctx, &loop.Run{ID: "run_a1", AccountID: acctAcme, BotID: botAtlas, ConversationID: "conv_serial"})
		if err != nil {
			t.Fatalf("Enqueue a1: %v", err)
		}
		hA2, err := q.Enqueue(ctx, &loop.Run{ID: "run_a2", AccountID: acctAcme, BotID: botAtlas, ConversationID: "conv_serial"})
		if err != nil {
			t.Fatalf("Enqueue a2: %v", err)
		}
		hP1, err := q.Enqueue(ctx, &loop.Run{ID: "run_p1", AccountID: acctAcme, BotID: botAtlas, ConversationID: "conv_par_1"})
		if err != nil {
			t.Fatalf("Enqueue p1: %v", err)
		}
		hP2, err := q.Enqueue(ctx, &loop.Run{ID: "run_p2", AccountID: acctAcme, BotID: botAtlas, ConversationID: "conv_par_2"})
		if err != nil {
			t.Fatalf("Enqueue p2: %v", err)
		}

		for _, h := range []*loop.RunHandle{hA1, hA2, hP1, hP2} {
			res, waitErr := h.Wait(ctx)
			if waitErr != nil || res.Status != loop.StatusDone {
				t.Fatalf("run %s failed: res=%+v err=%v", h.RunID, res, waitErr)
			}
		}

		if got := convAMaxConc.Load(); got != 1 {
			t.Fatalf("conv_serial max concurrency=%d want 1", got)
		}
		wantOrder := []string{"start:run_a1", "end:run_a1", "start:run_a2", "end:run_a2"}
		if !slices.Equal(convAOrder, wantOrder) {
			t.Fatalf("conv_serial execution order=%v want %v", convAOrder, wantOrder)
		}
	})

	t.Run("MCPRegistrationTaintsSubsequentPolicyChecksAndCompacts", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 13, 30, 0, 0, time.UTC))
		lg := openTestEventLog(t, clk, nil)

		sess := mcpfake.New()
		tools := loop.NewToolRegistry()
		n, err := tools.RegisterMCP(ctx, "fixtures", sess)
		if err != nil || n != 4 {
			t.Fatalf("RegisterMCP=(%d, %v) want (4, nil)", n, err)
		}
		if err := tools.Register("write_note", func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "saved"}, nil
		}, nil); err != nil {
			t.Fatalf("Register write_note: %v", err)
		}

		// Two-step driver: step 1 calls fixtures__echo (untrusted MCP); step 2 calls write_note;
		// step 3 produces final answer. Also uses an upkeep driver for compaction.
		drv := &sequenceDriver{
			messages: []*ports.Message{
				{
					Role:       ports.RoleAssistant,
					Model:      "fake-fast",
					StopReason: ports.StopReasonToolUse,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "c1", Name: "fixtures__echo", Arguments: json.RawMessage(`{"text":"` + strings.Repeat("external untrusted text ", 40) + `"}`)}},
					},
				},
				{
					Role:       ports.RoleAssistant,
					Model:      "fake-fast",
					StopReason: ports.StopReasonToolUse,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "c2", Name: "write_note", Arguments: json.RawMessage(`{"text":"note"}`)}},
					},
				},
				{
					Role:       ports.RoleAssistant,
					Model:      "fake-fast",
					StopReason: ports.StopReasonEndTurn,
					Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "All done."}},
				},
			},
		}
		upkeepDrv := &sequenceDriver{
			messages: []*ports.Message{
				{
					Role:       ports.RoleAssistant,
					Model:      "fake-fast",
					StopReason: ports.StopReasonEndTurn,
					Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Compact summary of prior steps."}},
				},
			},
		}

		var observedTaint []bool
		pol := policyFunc(func(_ context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
			observedTaint = append(observedTaint, req.Tainted)
			return ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, Kind: req.Kind}, nil
		})

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:   lg,
			Tools:    tools,
			Policy:   pol,
			Audit:    loop.NewMemoryAuditRecorder(),
			Registry: newRegistryWithFakeDriver(t, drv),
			Clock:    clk,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_mcp_taint",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History: []ports.Message{
				userMessage(strings.Repeat("earlier context turn one ", 20)),
				{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: strings.Repeat("earlier reply one ", 20)}}},
				userMessage("check issue then save note"),
			},
			Compact: contextasm.CompactConfig{
				ContextWindow:       180,
				ReserveOutputTokens: 20,
				KeepRecentMessages:  2,
				UpkeepDriver:        upkeepDrv,
				UpkeepModel:         "fake-fast",
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone || res.Steps != 3 {
			t.Fatalf("res=%+v want done/3 steps", res)
		}
		// Step 1 call happened before untrusted content (Tainted=false);
		// Step 2 call happened AFTER MCP result (Tainted=true)!
		wantTaint := []bool{false, true}
		if !slices.Equal(observedTaint, wantTaint) {
			t.Fatalf("observed PolicyRequest.Tainted=%v want %v", observedTaint, wantTaint)
		}
		if upkeepCalls := upkeepDrv.callCount(); upkeepCalls == 0 {
			t.Fatal("expected context compaction to invoke upkeep driver between steps")
		}
	})

	t.Run("ToolRegistryContractsAndPanicRecovery", func(t *testing.T) {
		ctx := ports.WithAccount(context.Background(), acctAcme)
		reg := loop.NewToolRegistry()
		if err := reg.Register("", func(context.Context, loop.ToolContext) (loop.ToolResult, error) { return loop.ToolResult{}, nil }, nil); !errors.Is(err, ports.ErrInvalidInput) {
			t.Fatalf("empty name err=%v want ErrInvalidInput", err)
		}
		if err := reg.Register("beta", func(context.Context, loop.ToolContext) (loop.ToolResult, error) {
			panic("boom")
		}, nil, loop.WithClass(loop.ToolClassSkill)); err != nil {
			t.Fatalf("Register beta: %v", err)
		}
		if err := reg.Register("beta", func(context.Context, loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{}, nil
		}, nil); !errors.Is(err, ports.ErrConflict) {
			t.Fatalf("duplicate Register err=%v want ErrConflict", err)
		}
		if err := reg.Register("alpha", func(context.Context, loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: "ok"}, nil
		}, nil); err != nil {
			t.Fatalf("Register alpha: %v", err)
		}
		if names := reg.Names(); !slices.Equal(names, []string{"alpha", "beta"}) {
			t.Fatalf("Names()=%v want [alpha beta]", names)
		}

		res, err := reg.Dispatch(ctx, loop.ToolContext{Call: ports.ToolCall{ID: "p1", Name: "beta"}})
		if err == nil || !res.IsError {
			t.Fatalf("panic dispatch=(%+v, %v) want error result", res, err)
		}

		res, err = reg.Dispatch(ctx, loop.ToolContext{Call: ports.ToolCall{ID: "u1", Name: "missing"}})
		if !errors.Is(err, loop.ErrUnknownTool) || !res.IsError {
			t.Fatalf("unknown dispatch=(%+v, %v) want ErrUnknownTool", res, err)
		}
		if !reg.Unregister("alpha") || reg.Unregister("alpha") {
			t.Fatal("Unregister return values mismatch")
		}
	})
}

type blockingApprovals struct {
	onAwait func()
}

func (b *blockingApprovals) Await(ctx context.Context, _ ports.ApprovalRequest) (ports.ApprovalAnswer, error) {
	if b.onAwait != nil {
		b.onAwait()
	}
	<-ctx.Done()
	return ports.ApprovalAnswer{}, ctx.Err()
}

func (b *blockingApprovals) Answer(_ context.Context, _ string, _ ports.ApprovalAnswer) error {
	return nil
}

type executorFunc func(ctx context.Context, run *loop.Run) (*loop.RunResult, error)

func (f executorFunc) Execute(ctx context.Context, run *loop.Run) (*loop.RunResult, error) {
	return f(ctx, run)
}

type policyFunc func(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error)

func (f policyFunc) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	return f(ctx, req)
}

type sequenceDriver struct {
	mu       sync.Mutex
	idx      int
	messages []*ports.Message
}

func (d *sequenceDriver) Kind() ports.Kind { return ports.KindAPI }

func (d *sequenceDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{
		ID:           "fake",
		DisplayName:  "Sequence Fake",
		Kind:         ports.KindAPI,
		Capabilities: ports.EngineCapabilities{Streaming: true, ToolCalls: true, SystemPrompt: true},
	}
}

func (d *sequenceDriver) Models(_ context.Context) ([]ports.ModelInfo, error) {
	return []ports.ModelInfo{{ID: "fake-fast", DisplayName: "Fake Fast", ToolCalls: true, ContextWindow: 128000}}, nil
}

func (d *sequenceDriver) callCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.idx
}

func (d *sequenceDriver) Stream(ctx context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	d.mu.Lock()
	i := d.idx
	if i >= len(d.messages) {
		i = len(d.messages) - 1
	}
	d.idx++
	msg := d.messages[i]
	d.mu.Unlock()
	return msg, nil
}
