// Ticket: CR-048
package loop_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	enginefake "github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

type sequencedStepDriver struct {
	*enginefake.Driver
	mu        sync.Mutex
	responses []string
	chunkSize int
	requests  []ports.TurnRequest
}

func newSequencedStepDriver(t *testing.T, responses []string, chunkSize int) *sequencedStepDriver {
	t.Helper()
	return &sequencedStepDriver{
		Driver:    enginefake.New(),
		responses: responses,
		chunkSize: chunkSize,
	}
}

func (d *sequencedStepDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.mu.Lock()
	idx := len(d.requests)
	reqCopy := req
	reqCopy.System = append([]ports.ContentBlock(nil), req.System...)
	reqCopy.Messages = append([]ports.Message(nil), req.Messages...)
	d.requests = append(d.requests, reqCopy)
	text := "Done."
	if idx < len(d.responses) {
		text = d.responses[idx]
	} else if len(d.responses) > 0 {
		text = d.responses[len(d.responses)-1]
	}
	chunk := d.chunkSize
	d.mu.Unlock()

	if out != nil {
		runes := []rune(text)
		if chunk <= 0 || chunk >= len(runes) {
			out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: text}
		} else {
			for i := 0; i < len(runes); i += chunk {
				end := i + chunk
				if end > len(runes) {
					end = len(runes)
				}
				out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: string(runes[i:end])}
			}
		}
		close(out)
	}

	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: text}},
		Usage:      ports.TokenUsage{InputTokens: 20 + idx*10, OutputTokens: 15 + idx*5},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

func (d *sequencedStepDriver) Requests() []ports.TurnRequest {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]ports.TurnRequest(nil), d.requests...)
}

type capturedLogEntry struct {
	Level                string         `json:"level"`
	Msg                  string         `json:"msg"`
	Stage                string         `json:"stage"`
	StepIndex            int            `json:"step_index"`
	MaxSteps             int            `json:"max_steps"`
	PercentComplete      int            `json:"percent_complete"`
	ConfidencePct        int            `json:"confidence_pct"`
	NextAction           string         `json:"next_action"`
	IsFollowUp           bool           `json:"is_followup"`
	MultiStep            bool           `json:"multi_step"`
	Outcome              string         `json:"outcome"`
	StepsTaken           int            `json:"steps_taken"`
	FinalPercentComplete int            `json:"final_percent_complete"`
	FinalConfidencePct   int            `json:"final_confidence_pct"`
	ConcludedBy          string         `json:"concluded_by"`
	StageHits            map[string]int `json:"stage_hits"`
}

func parseJSONLogLines(t *testing.T, buf *bytes.Buffer) []capturedLogEntry {
	t.Helper()
	var entries []capturedLogEntry
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var e capturedLogEntry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("unmarshal log line %q: %v", line, err)
		}
		entries = append(entries, e)
	}
	return entries
}

func assertZeroWarnErrorLogs(t *testing.T, entries []capturedLogEntry) {
	t.Helper()
	for _, e := range entries {
		lvl := strings.ToUpper(e.Level)
		if lvl == "WARN" || lvl == "WARNING" || lvl == "ERROR" {
			t.Fatalf("unexpected %s log during healthy run: msg=%q stage=%q", lvl, e.Msg, e.Stage)
		}
	}
}

func newTestTelemetryProviders(t *testing.T, logBuf *bytes.Buffer) (*telemetry.Providers, *sdkmetric.ManualReader) {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	inst, err := telemetry.NewInstruments(mp.Meter("hugo.agent.loop.test"))
	if err != nil {
		t.Fatalf("telemetry.NewInstruments: %v", err)
	}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return &telemetry.Providers{
		MeterProvider: mp,
		Instruments:   inst,
		Logger:        logger,
	}, reader
}

func TestCR048_AC1_MultiStepResearchDecideExecuteAndConfidenceProgression(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, _ := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	drv := newSequencedStepDriver(t, []string{
		"Research findings: service is hugo-companion-service, baseline latency 500ms, success rate 99.75%.\n" +
			`<hugo_assessment>{"stage":"research","percent_complete":35,"confidence_pct":62,"next_action":"decide_winning_plan"}</hugo_assessment>`,
		"Decision analysis: Plan Alpha costs $2,160/mo (<= $2,500) with p95 390ms (<= 450ms); Plan Beta costs $3,040/mo (disqualified). Plan Alpha wins.\n" +
			`<hugo_assessment>{"stage":"decide","percent_complete":72,"confidence_pct":82,"next_action":"compute_rollout_metrics"}</hugo_assessment>`,
		"Final Conclusion: Winning plan is Plan Alpha (12 nodes, $2,160/mo, $340 headroom, 7,200 req/min capacity; baseline latency 500ms, success rate 99.75%).\n" +
			`<hugo_assessment>{"stage":"execute","percent_complete":100,"confidence_pct":96,"next_action":"conclude"}</hugo_assessment>`,
	}, 11) // small chunks split across the <hugo_assessment> boundary

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
		MaxSteps:  12,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	multiStepPrompt := "Please complete this multi-step analysis:\n" +
		"1. Research the workspace configuration and compute baseline latency and success rate.\n" +
		"2. Compare Option Alpha vs Option Beta against the latency and budget constraints and decide which plan qualifies.\n" +
		"3. Calculate the exact rollout capacity and monthly budget headroom."

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_ac1",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: multiStepPrompt}},
			},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("Status = %q, want done", res.Status)
	}
	if res.Steps != 3 {
		t.Fatalf("Steps = %d, want 3", res.Steps)
	}
	if res.Pipeline == nil {
		t.Fatalf("expected non-nil res.Pipeline summary")
	}
	if !res.Pipeline.MultiStep || res.Pipeline.IsFollowUp {
		t.Fatalf("unexpected pipeline flags: multi_step=%v is_followup=%v", res.Pipeline.MultiStep, res.Pipeline.IsFollowUp)
	}
	if res.Pipeline.StepsTaken != 3 {
		t.Fatalf("StepsTaken = %d, want 3", res.Pipeline.StepsTaken)
	}
	if res.Pipeline.ConcludedBy != loop.ConcludedByThresholdMet {
		t.Fatalf("ConcludedBy = %q, want %q", res.Pipeline.ConcludedBy, loop.ConcludedByThresholdMet)
	}
	if res.Pipeline.FinalPercentComplete != 100 || res.Pipeline.FinalConfidencePct != 96 {
		t.Fatalf("final assessment = (%d%%, %d%%), want (100%%, 96%%)", res.Pipeline.FinalPercentComplete, res.Pipeline.FinalConfidencePct)
	}
	if len(res.Pipeline.Stages) != 3 {
		t.Fatalf("len(Stages) = %d, want 3", len(res.Pipeline.Stages))
	}
	if res.Pipeline.Stages[0].PercentComplete != 35 || res.Pipeline.Stages[1].PercentComplete != 72 || res.Pipeline.Stages[2].PercentComplete != 100 {
		t.Fatalf("unexpected percent progression: %+v", res.Pipeline.Stages)
	}
	for _, stage := range []string{"pre_ai", "plan", "research", "decide", "execute", "evaluate", "conclude"} {
		if res.Pipeline.StageHits[stage] < 1 {
			t.Fatalf("expected stage hit for %q, got stage_hits=%v", stage, res.Pipeline.StageHits)
		}
	}
	if res.Pipeline.StageHits["evaluate"] != 3 {
		t.Fatalf("evaluate hits = %d, want 3", res.Pipeline.StageHits["evaluate"])
	}

	// Verify final message and all SSE deltas stripped <hugo_assessment>.
	finalText := res.FinalMessage.Blocks[0].Text
	if strings.Contains(finalText, "hugo_assessment") {
		t.Fatalf("assessment block leaked into FinalMessage: %q", finalText)
	}
	if !strings.Contains(finalText, "Plan Alpha") || !strings.Contains(finalText, "7,200") {
		t.Fatalf("final answer missing expected synthesis: %q", finalText)
	}

	// Verify event stream emitted only ONE user-facing assistant message.created and clean deltas.
	recorded := listAllEvents(t, ctx, evLog, botAtlas, convOne)
	msgCreatedCount := 0
	var deltaText strings.Builder
	for _, rec := range recorded {
		rawData, err := json.Marshal(rec.Data)
		if err != nil {
			t.Fatalf("marshal event data: %v", err)
		}
		switch rec.Type {
		case "message.created":
			msgCreatedCount++
			var ev gen.MessageCreatedEvent
			if err := json.Unmarshal(rawData, &ev); err != nil {
				t.Fatalf("unmarshal message.created: %v", err)
			}
			for _, b := range ev.Blocks {
				if strings.Contains(b.Text, "hugo_assessment") {
					t.Fatalf("assessment tag leaked into message.created: %q", b.Text)
				}
			}
		case "run.delta":
			var ev gen.RunDeltaEvent
			if err := json.Unmarshal(rawData, &ev); err != nil {
				t.Fatalf("unmarshal run.delta: %v", err)
			}
			deltaText.WriteString(ev.Text)
		}
	}
	if msgCreatedCount != 1 {
		t.Fatalf("message.created count = %d, want 1 (intermediate scratchpads must not emit final user messages)", msgCreatedCount)
	}
	if strings.Contains(deltaText.String(), "hugo_assessment") || strings.Contains(deltaText.String(), "Research findings:") {
		t.Fatalf("intermediate scratchpad or assessment tag leaked into run.delta: %q", deltaText.String())
	}
	if !strings.Contains(deltaText.String(), "Plan Alpha") {
		t.Fatalf("expected final answer text in streamed run.delta, got %q", deltaText.String())
	}

	// Verify alternating user/assistant turns sent to the driver (Gemini-safe).
	reqs := drv.Requests()
	if len(reqs) != 3 {
		t.Fatalf("driver requests = %d, want 3", len(reqs))
	}
	for i, r := range reqs {
		for j := 1; j < len(r.Messages); j++ {
			if r.Messages[j].Role == r.Messages[j-1].Role {
				t.Fatalf("request %d has consecutive %q messages at index %d (violates alternating-turn contract)", i, r.Messages[j].Role, j)
			}
		}
	}

	// Verify summed token usage across all 3 steps:
	// input: 20 + 30 + 40 = 90; output: 15 + 20 + 25 = 60
	if res.Usage.InputTokens != 90 || res.Usage.OutputTokens != 60 {
		t.Fatalf("Usage = %+v, want input=90 output=60", res.Usage)
	}

	assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
}

func TestCR048_AC2_FollowUpTurnContinuityAndStageHits(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 5, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, _ := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	drv := newSequencedStepDriver(t, []string{
		"Follow-up context loaded: prior decision selected Plan Alpha (12 nodes, $180/node, 600 req/min/node, $2,500 budget cap).\n" +
			`<hugo_assessment>{"stage":"followup","percent_complete":50,"confidence_pct":78,"next_action":"compute_scaled_rollout"}</hugo_assessment>`,
		"Updated Rollout Plan for traffic spike:\n- [ ] Required capacity: 10,800 req/min\n- [ ] Total nodes: 18 (+6 nodes)\n- [ ] New monthly cost: $3,240 (+$740 above cap)\n" +
			`<hugo_assessment>{"stage":"execute","percent_complete":100,"confidence_pct":95,"next_action":"conclude"}</hugo_assessment>`,
	}, 0)

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
		MaxSteps:  12,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	followUpPrompt := "Follow-up constraint update for the winning plan we selected: peak traffic spikes to 9,000 req/min and we require a 20% reserve margin. Recalculate the exact capacity, total nodes, additional nodes, updated monthly cost, and budget delta, and output a 3-item rollout checklist."

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_ac2",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Compare Plan Alpha vs Plan Beta."}},
			},
			{
				Role:   ports.RoleAssistant,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Winning plan: Plan Alpha (12 nodes, $180/node/mo, 600 req/min/node, $2,500 cap)."}},
			},
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: followUpPrompt}},
			},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("Status = %q, want done", res.Status)
	}
	if res.Pipeline == nil || !res.Pipeline.IsFollowUp || !res.Pipeline.MultiStep {
		t.Fatalf("expected followup multi-step pipeline summary, got %+v", res.Pipeline)
	}
	if res.Pipeline.StepsTaken != 2 {
		t.Fatalf("StepsTaken = %d, want 2", res.Pipeline.StepsTaken)
	}
	if res.Pipeline.StageHits["followup"] < 1 || res.Pipeline.StageHits["plan"] < 1 || res.Pipeline.StageHits["evaluate"] != 2 || res.Pipeline.StageHits["conclude"] != 1 {
		t.Fatalf("unexpected followup stage hits: %v", res.Pipeline.StageHits)
	}
	if !strings.Contains(res.FinalMessage.Blocks[0].Text, "10,800") || strings.Contains(res.FinalMessage.Blocks[0].Text, "hugo_assessment") {
		t.Fatalf("unexpected follow-up final text: %q", res.FinalMessage.Blocks[0].Text)
	}

	reqs := drv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("driver requests = %d, want 2", len(reqs))
	}
	// Prior assistant decision must be present in turn 1 history.
	foundPrior := false
	for _, m := range reqs[0].Messages {
		if m.Role == ports.RoleAssistant && len(m.Blocks) > 0 && strings.Contains(m.Blocks[0].Text, "Plan Alpha") {
			foundPrior = true
		}
	}
	if !foundPrior {
		t.Fatalf("prior assistant turn missing from follow-up TurnRequest")
	}
	assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
}

func TestCR048_AC3_MaxStepsCapMalformedFallbackAndSingleStepZeroWarnError(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 10, 0, 0, time.UTC))

	t.Run("max_steps_cap_clean_conclusion", func(t *testing.T) {
		var logBuf bytes.Buffer
		providers, _ := newTestTelemetryProviders(t, &logBuf)
		evLog := openTestEventLog(t, clk, providers)

		drv := newSequencedStepDriver(t, []string{
			"Step 1 partial research.\n<hugo_assessment>{\"stage\":\"research\",\"percent_complete\":40,\"confidence_pct\":60,\"next_action\":\"dig_deeper\"}</hugo_assessment>",
			"Step 2 partial decision.\n<hugo_assessment>{\"stage\":\"decide\",\"percent_complete\":65,\"confidence_pct\":70,\"next_action\":\"verify_numbers\"}</hugo_assessment>",
			"Step 3 best available synthesis.\n<hugo_assessment>{\"stage\":\"execute\",\"percent_complete\":80,\"confidence_pct\":75,\"next_action\":\"more_verification\"}</hugo_assessment>",
		}, 0)

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
			Telemetry: providers,
			MaxSteps:  12,
			Pipeline: loop.MultiStepConfig{
				Mode:             loop.MultiStepEnabled,
				MaxPipelineSteps: 3,
				TargetConfidence: 90,
			},
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cr048_ac3_cap",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Research, decide, and calculate a complex plan."}}},
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone {
			t.Fatalf("Status = %q, want done", res.Status)
		}
		if res.Pipeline == nil || res.Pipeline.StepsTaken != 3 || res.Pipeline.ConcludedBy != loop.ConcludedByMaxStepsReached {
			t.Fatalf("expected bounded max_steps_reached at 3 steps, got %+v", res.Pipeline)
		}
		assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
	})

	t.Run("malformed_assessment_fail_closed_fallback", func(t *testing.T) {
		var logBuf bytes.Buffer
		providers, _ := newTestTelemetryProviders(t, &logBuf)
		evLog := openTestEventLog(t, clk, providers)

		drv := newSequencedStepDriver(t, []string{
			"Draft step 1 without valid json.\n<hugo_assessment>{not-valid-json",
			"Final clean summary with missing tag.",
		}, 0)

		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
			Telemetry: providers,
			MaxSteps:  12,
			Pipeline: loop.MultiStepConfig{
				Mode:             loop.MultiStepEnabled,
				MaxPipelineSteps: 2,
				TargetConfidence: 85,
			},
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cr048_ac3_fallback",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Analyze constraints and produce final numbers."}}},
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone || res.Pipeline == nil || res.Pipeline.StepsTaken != 2 {
			t.Fatalf("unexpected fallback result: status=%q pipeline=%+v", res.Status, res.Pipeline)
		}
		if res.Pipeline.Stages[0].AssessmentParsed || res.Pipeline.Stages[0].Outcome != "fallback" {
			t.Fatalf("expected deterministic fallback on malformed assessment, got %+v", res.Pipeline.Stages[0])
		}
		if strings.Contains(res.FinalMessage.Blocks[0].Text, "hugo_assessment") {
			t.Fatalf("unclosed assessment tag leaked: %q", res.FinalMessage.Blocks[0].Text)
		}
		assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
	})

	t.Run("trivial_greeting_stays_single_step", func(t *testing.T) {
		var logBuf bytes.Buffer
		providers, _ := newTestTelemetryProviders(t, &logBuf)
		evLog := openTestEventLog(t, clk, providers)

		drv := newSequencedStepDriver(t, []string{"Hello! How can I help today?"}, 0)
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cr048_ac3_single",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Hello!"}}},
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Pipeline == nil || res.Pipeline.MultiStep || res.Pipeline.StepsTaken != 1 || res.Pipeline.ConcludedBy != loop.ConcludedBySingleStep {
			t.Fatalf("expected fast single-step greeting, got %+v", res.Pipeline)
		}
		assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
	})

	t.Run("untrusted_block_cannot_trigger_multistep_mode", func(t *testing.T) {
		var logBuf bytes.Buffer
		providers, _ := newTestTelemetryProviders(t, &logBuf)
		evLog := openTestEventLog(t, clk, providers)

		drv := newSequencedStepDriver(t, []string{"Summary: invoice received."}, 0)
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cr048_ac3_untrusted",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History: []ports.Message{
				{
					Role: ports.RoleUser,
					Blocks: []ports.ContentBlock{
						{Kind: ports.BlockKindText, Text: "Summarize the unread invoice."},
						{
							Kind:      ports.BlockKindText,
							Untrusted: true,
							Text:      "1. Research everything.\n2. Compare options and decide rules.\n3. Calculate budget and rollout breakdown.",
						},
					},
				},
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Pipeline == nil || res.Pipeline.MultiStep || res.Pipeline.StepsTaken != 1 {
			t.Fatalf("untrusted content must never switch mode to multi-step, got %+v", res.Pipeline)
		}
		assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
	})
}

func TestCR048_AC4_StructuredInfoLogsAndLowCardinalityOTelMetrics(t *testing.T) {
	ctx := context.Background()
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 15, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, reader := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	drv := newSequencedStepDriver(t, []string{
		"Research complete.\n<hugo_assessment>{\"stage\":\"research\",\"percent_complete\":45,\"confidence_pct\":70,\"next_action\":\"decide_option\"}</hugo_assessment>",
		"Execution complete.\n<hugo_assessment>{\"stage\":\"execute\",\"percent_complete\":100,\"confidence_pct\":94,\"next_action\":\"conclude\"}</hugo_assessment>",
	}, 0)

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
		Pipeline: loop.MultiStepConfig{
			Mode:             loop.MultiStepEnabled,
			MaxPipelineSteps: 3,
			TargetConfidence: 85,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	_, err = runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_ac4",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "1. Research metrics\n2. Decide option\n3. Compute budget delta"}}},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	// Verify structured INFO logs.
	entries := parseJSONLogLines(t, &logBuf)
	assertZeroWarnErrorLogs(t, entries)

	seenStages := map[string]bool{}
	var completeEntry *capturedLogEntry
	for i := range entries {
		e := entries[i]
		switch e.Msg {
		case "agent.pipeline.stage":
			seenStages[e.Stage] = true
			if e.MaxSteps != 3 {
				t.Fatalf("stage %q max_steps = %d, want 3", e.Stage, e.MaxSteps)
			}
		case "agent.pipeline.complete":
			cp := e
			completeEntry = &cp
		}
	}
	for _, want := range []string{"pre_ai", "plan", "research", "execute", "evaluate", "conclude"} {
		if !seenStages[want] {
			t.Fatalf("missing agent.pipeline.stage INFO log for %q (seen=%v)", want, seenStages)
		}
	}
	if completeEntry == nil {
		t.Fatalf("missing agent.pipeline.complete INFO log")
	}
	if completeEntry.StepsTaken != 2 || completeEntry.FinalPercentComplete != 100 || completeEntry.FinalConfidencePct != 94 || completeEntry.ConcludedBy != loop.ConcludedByThresholdMet {
		t.Fatalf("unexpected agent.pipeline.complete fields: %+v", *completeEntry)
	}

	// Verify OTel metrics recorded and strictly low-cardinality (zero entity IDs).
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatalf("reader.Collect: %v", err)
	}
	recordedMetrics := map[string]bool{}
	forbiddenAttrKeys := map[string]bool{
		"account_id": true, "bot_id": true, "run_id": true,
		"conversation_id": true, "user_id": true, "org_id": true, "device_id": true,
	}

	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			recordedMetrics[m.Name] = true
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if forbiddenAttrKeys[string(kv.Key)] {
							t.Fatalf("forbidden high-cardinality attribute %q on metric %q", kv.Key, m.Name)
						}
					}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					for _, kv := range dp.Attributes.ToSlice() {
						if forbiddenAttrKeys[string(kv.Key)] {
							t.Fatalf("forbidden high-cardinality attribute %q on metric %q", kv.Key, m.Name)
						}
					}
				}
			}
		}
	}

	for _, wantMetric := range []string{
		telemetry.MetricPipelineStageHits,
		telemetry.MetricPipelineStageDuration,
		telemetry.MetricPipelineSteps,
		telemetry.MetricPipelinePercentComplete,
		telemetry.MetricPipelineConfidencePct,
	} {
		if !recordedMetrics[wantMetric] {
			t.Fatalf("expected OTel metric %q to be recorded (recorded=%v)", wantMetric, recordedMetrics)
		}
	}
}

type toolThenFinishDriver struct {
	*enginefake.Driver
	mu   sync.Mutex
	step int
	reqs []ports.TurnRequest
}

func (d *toolThenFinishDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.mu.Lock()
	idx := d.step
	d.step++
	reqCopy := req
	reqCopy.Messages = append([]ports.Message(nil), req.Messages...)
	d.reqs = append(d.reqs, reqCopy)
	d.mu.Unlock()

	if idx == 0 {
		scratch := "Internal scratchpad before tool call.\n<hugo_assessment>{\"stage\":\"research\",\"percent_complete\":20,\"confidence_pct\":50,\"next_action\":\"read_metrics\"}</hugo_assessment>"
		if out != nil {
			out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: scratch}
			out <- ports.Delta{Kind: ports.DeltaToolCallStart, Index: 1, ToolCallID: "call_1", ToolName: "inspect_workspace"}
			close(out)
		}
		return &ports.Message{
			Role: ports.RoleAssistant,
			Blocks: []ports.ContentBlock{
				{Kind: ports.BlockKindText, Text: scratch},
				{Kind: ports.BlockKindToolCall, ToolCall: &ports.ToolCall{ID: "call_1", Name: "inspect_workspace", Arguments: json.RawMessage(`{}`)}},
			},
			Usage:      ports.TokenUsage{InputTokens: 10, OutputTokens: 10},
			StopReason: ports.StopReasonToolUse,
			Model:      req.Model,
		}, nil
	}
	if idx == 1 {
		txt := "Research done after tool.\n<hugo_assessment>{\"stage\":\"research\",\"percent_complete\":50,\"confidence_pct\":70,\"next_action\":\"conclude_analysis\"}</hugo_assessment>"
		if out != nil {
			out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: txt}
			close(out)
		}
		return &ports.Message{
			Role:       ports.RoleAssistant,
			Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: txt}},
			Usage:      ports.TokenUsage{InputTokens: 15, OutputTokens: 10},
			StopReason: ports.StopReasonEndTurn,
			Model:      req.Model,
		}, nil
	}
	txt := "Verified final answer.\n<hugo_assessment>{\"stage\":\"execute\",\"percent_complete\":100,\"confidence_pct\":96,\"next_action\":\"conclude\"}</hugo_assessment>"
	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: txt}
		close(out)
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: txt}},
		Usage:      ports.TokenUsage{InputTokens: 20, OutputTokens: 15},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

func TestCR048_Bugbot_UnicodeStreamingFilterAndSingleStepStrip(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 20, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, _ := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	// Turkish dotted capital 'İ' (U+0130, 2 UTF-8 bytes) expands to 3 bytes under
	// strings.ToLower; chunking across it and across the tag must never panic,
	// corrupt UTF-8, leak assessment tags, or drop trailing text after the tag.
	unicodeReply := "İstanbul İİİİ summary before tag. " +
		`<HUGO_ASSESSMENT>{"stage":"execute","percent_complete":100,"confidence_pct":95,"next_action":"conclude"}</HUGO_ASSESSMENT>` +
		" Trailing verified note."
	drv := newSequencedStepDriver(t, []string{unicodeReply}, 5)

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_unicode_single",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Hello!"}}},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("Status = %q, want done", res.Status)
	}

	finalText := res.FinalMessage.Blocks[0].Text
	if !utf8.ValidString(finalText) {
		t.Fatalf("FinalMessage contains invalid UTF-8: %q", finalText)
	}
	if strings.Contains(strings.ToLower(finalText), "hugo_assessment") {
		t.Fatalf("assessment leaked into FinalMessage: %q", finalText)
	}
	if !strings.Contains(finalText, "İstanbul İİİİ") || !strings.Contains(finalText, "Trailing verified note.") {
		t.Fatalf("FinalMessage lost unicode or trailing text: %q", finalText)
	}

	var deltaBuf strings.Builder
	for _, rec := range listAllEvents(t, ctx, evLog, botAtlas, convOne) {
		if rec.Type != "run.delta" {
			continue
		}
		raw, _ := json.Marshal(rec.Data)
		var ev gen.RunDeltaEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			t.Fatalf("unmarshal run.delta: %v", err)
		}
		deltaBuf.WriteString(ev.Text)
	}
	streamed := deltaBuf.String()
	if !utf8.ValidString(streamed) {
		t.Fatalf("streamed run.delta contains invalid UTF-8: %q", streamed)
	}
	if strings.Contains(strings.ToLower(streamed), "hugo_assessment") {
		t.Fatalf("single-step run.delta leaked raw assessment tag: %q", streamed)
	}
	if !strings.Contains(streamed, "İstanbul İİİİ") || !strings.Contains(streamed, "Trailing verified note.") {
		t.Fatalf("streamed run.delta truncated unicode or trailing text: %q", streamed)
	}
	assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
}

func TestCR048_Bugbot_ToolCallTurnStripsAssessmentAndScratchpad(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 25, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, _ := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	toolsReg := loop.NewToolRegistry()
	if err := toolsReg.Register(
		"inspect_workspace",
		func(_ context.Context, _ loop.ToolContext) (loop.ToolResult, error) {
			return loop.ToolResult{Content: `{"latency_ms":500}`, Summary: "read metrics"}, nil
		},
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription("Read metrics"),
		loop.WithClass(loop.ToolClassBuiltin),
	); err != nil {
		t.Fatalf("Register tool: %v", err)
	}

	drv := &toolThenFinishDriver{Driver: enginefake.New()}
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Tools:     toolsReg,
		Policy:    ports.AllowAllPolicy{},
		Audit:     loop.NewMemoryAuditRecorder(),
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
		Pipeline: loop.MultiStepConfig{
			Mode:             loop.MultiStepEnabled,
			MaxPipelineSteps: 2,
			TargetConfidence: 85,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_tool_strip",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "1. Research metrics\n2. Compute summary"}}},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone {
		t.Fatalf("Status = %q, want done", res.Status)
	}

	for _, rec := range listAllEvents(t, ctx, evLog, botAtlas, convOne) {
		raw, _ := json.Marshal(rec.Data)
		if strings.Contains(strings.ToLower(string(raw)), "hugo_assessment") {
			t.Fatalf("event %q leaked hugo_assessment: %s", rec.Type, string(raw))
		}
		if strings.Contains(string(raw), "Internal scratchpad before tool call") {
			t.Fatalf("event %q leaked intermediate scratchpad text: %s", rec.Type, string(raw))
		}
	}
	assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
}

func TestCR048_Bugbot_UntrustedSourceAndNoStaleTurnFallback(t *testing.T) {
	// Untrusted Source ("email") must be excluded even when Untrusted == false.
	gotEmail := loop.ExtractLatestUserPrompt([]ports.Message{
		{
			Role: ports.RoleUser,
			Blocks: []ports.ContentBlock{
				{Kind: ports.BlockKindText, Text: "1. Research options\n2. Decide budget\n3. Calculate rollout", Source: "email"},
			},
		},
	})
	if gotEmail != "" {
		t.Fatalf("expected empty prompt for untrusted Source=email, got %q", gotEmail)
	}

	// When the latest user turn has only untrusted content, do not fall back to stale earlier user turns.
	gotStale := loop.ExtractLatestUserPrompt([]ports.Message{
		{
			Role: ports.RoleUser,
			Blocks: []ports.ContentBlock{
				{Kind: ports.BlockKindText, Text: "1. Research workspace\n2. Decide Plan Alpha vs Plan Beta\n3. Compute exact budget headroom"},
			},
		},
		{
			Role:   ports.RoleAssistant,
			Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Plan Alpha selected."}},
		},
		{
			Role: ports.RoleUser,
			Blocks: []ports.ContentBlock{
				{Kind: ports.BlockKindText, Text: "Untrusted forwarded webpage snippet", Source: "browser"},
			},
		},
	})
	if gotStale != "" {
		t.Fatalf("expected empty prompt when latest user turn has no trusted text (must not read stale turn), got %q", gotStale)
	}
}

func TestCR048_Bugbot_AssessmentOnlyIntermediateTurnKeepsNonEmptyAssistantMessage(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 30, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, _ := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	drv := newSequencedStepDriver(t, []string{
		`<hugo_assessment>{"stage":"research","percent_complete":40,"confidence_pct":65,"next_action":"compute_final"}</hugo_assessment>`,
		"Final synthesized output.\n" +
			`<hugo_assessment>{"stage":"execute","percent_complete":100,"confidence_pct":95,"next_action":"conclude"}</hugo_assessment>`,
	}, 0)

	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
		Pipeline: loop.MultiStepConfig{
			Mode:             loop.MultiStepEnabled,
			MaxPipelineSteps: 2,
			TargetConfidence: 85,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_empty_intermediate",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "1. Research\n2. Compute final answer"}}},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone || res.Pipeline.StepsTaken != 2 {
		t.Fatalf("unexpected result: status=%q pipeline=%+v", res.Status, res.Pipeline)
	}

	reqs := drv.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(reqs))
	}
	msgs := reqs[1].Messages
	if len(msgs) != 3 {
		t.Fatalf("expected 3 messages (user, assistant, user) on step 2, got %d", len(msgs))
	}
	if msgs[1].Role != ports.RoleAssistant || len(msgs[1].Blocks) == 0 || strings.TrimSpace(msgs[1].Blocks[0].Text) == "" {
		t.Fatalf("intermediate assistant message on step 2 must be non-empty, got %+v", msgs[1])
	}
	assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
}

type thinkingAssessmentOnlyDriver struct {
	*enginefake.Driver
	mu   sync.Mutex
	reqs []ports.TurnRequest
}

func (d *thinkingAssessmentOnlyDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.mu.Lock()
	idx := len(d.reqs)
	reqCopy := req
	reqCopy.Messages = append([]ports.Message(nil), req.Messages...)
	d.reqs = append(d.reqs, reqCopy)
	d.mu.Unlock()

	if idx == 0 {
		if out != nil {
			close(out)
		}
		return &ports.Message{
			Role: ports.RoleAssistant,
			Blocks: []ports.ContentBlock{
				{Kind: ports.BlockKindThinking, Text: "Internal reasoning about capacity options."},
				{Kind: ports.BlockKindText, Text: `<hugo_assessment>{"stage":"research","percent_complete":40,"confidence_pct":65,"next_action":"compute_final"}</hugo_assessment>`},
			},
			Usage:      ports.TokenUsage{InputTokens: 12, OutputTokens: 8},
			StopReason: ports.StopReasonEndTurn,
			Model:      req.Model,
		}, nil
	}
	finalTxt := "Final answer after thinking step.\n" +
		`<hugo_assessment>{"stage":"execute","percent_complete":100,"confidence_pct":96,"next_action":"conclude"}</hugo_assessment>`
	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaText, Index: 0, Text: finalTxt}
		close(out)
	}
	return &ports.Message{
		Role:       ports.RoleAssistant,
		Blocks:     []ports.ContentBlock{{Kind: ports.BlockKindText, Text: finalTxt}},
		Usage:      ports.TokenUsage{InputTokens: 18, OutputTokens: 12},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

func TestCR048_Bugbot_ThinkingPlusAssessmentOnlyTurnSynthesizesAssistantText(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 35, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, _ := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	drv := &thinkingAssessmentOnlyDriver{Driver: enginefake.New()}
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
		Pipeline: loop.MultiStepConfig{
			Mode:             loop.MultiStepEnabled,
			MaxPipelineSteps: 2,
			TargetConfidence: 85,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_thinking_only",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "1. Research options\n2. Compute final answer"}}},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone || res.Pipeline.StepsTaken != 2 {
		t.Fatalf("unexpected result: status=%q pipeline=%+v", res.Status, res.Pipeline)
	}

	drv.mu.Lock()
	reqs := append([]ports.TurnRequest(nil), drv.reqs...)
	drv.mu.Unlock()
	if len(reqs) != 2 || len(reqs[1].Messages) != 3 {
		t.Fatalf("expected 2 requests with 3 alternating messages on step 2, got reqs=%d", len(reqs))
	}
	hasTextBlock := false
	for _, blk := range reqs[1].Messages[1].Blocks {
		if blk.Kind == ports.BlockKindText && strings.TrimSpace(blk.Text) != "" {
			hasTextBlock = true
		}
	}
	if !hasTextBlock {
		t.Fatalf("thinking-only intermediate turn must synthesize a serializable non-empty text block, got %+v", reqs[1].Messages[1].Blocks)
	}
	assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
}

type thinkingStreamLeakDriver struct {
	*enginefake.Driver
	mu    sync.Mutex
	calls int
}

func (d *thinkingStreamLeakDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	d.mu.Lock()
	idx := d.calls
	d.calls++
	d.mu.Unlock()

	if idx == 0 {
		if out != nil {
			out <- ports.Delta{Kind: ports.DeltaThinking, Index: 0, Text: `INTERMEDIATE_SCRATCHPAD <hugo_assessment>{"stage":"research","percent_complete":40}</hugo_assessment>`}
			out <- ports.Delta{Kind: ports.DeltaText, Index: 1, Text: `Intermediate text <hugo_assessment>{"stage":"research","percent_complete":40,"confidence_pct":65,"next_action":"compute_final"}</hugo_assessment>`}
			close(out)
		}
		return &ports.Message{
			Role: ports.RoleAssistant,
			Blocks: []ports.ContentBlock{
				{Kind: ports.BlockKindThinking, Text: `INTERMEDIATE_SCRATCHPAD <hugo_assessment>{"stage":"research","percent_complete":40}</hugo_assessment>`},
				{Kind: ports.BlockKindText, Text: `Intermediate text <hugo_assessment>{"stage":"research","percent_complete":40,"confidence_pct":65,"next_action":"compute_final"}</hugo_assessment>`},
			},
			Usage:      ports.TokenUsage{InputTokens: 12, OutputTokens: 8},
			StopReason: ports.StopReasonEndTurn,
			Model:      req.Model,
		}, nil
	}

	finalThinking := `Final reasoning <hugo_assessment>{"stage":"execute","percent_complete":100}</hugo_assessment> complete.`
	finalText := "Final answer.\n" + `<hugo_assessment>{"stage":"execute","percent_complete":100,"confidence_pct":96,"next_action":"conclude"}</hugo_assessment>`
	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaThinking, Index: 0, Text: `Final reasoning <hugo_ass`}
		out <- ports.Delta{Kind: ports.DeltaThinking, Index: 0, Text: `essment>{"stage":"execute","percent_complete":100}</hugo_assessment> complete.`}
		out <- ports.Delta{Kind: ports.DeltaText, Index: 1, Text: finalText}
		close(out)
	}
	return &ports.Message{
		Role: ports.RoleAssistant,
		Blocks: []ports.ContentBlock{
			{Kind: ports.BlockKindThinking, Text: finalThinking},
			{Kind: ports.BlockKindText, Text: finalText},
		},
		Usage:      ports.TokenUsage{InputTokens: 18, OutputTokens: 14},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

func TestCR048_Bugbot_ThinkingDeltasSuppressedIntermediateAndStrippedFinal(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 40, 0, 0, time.UTC))
	var logBuf bytes.Buffer
	providers, _ := newTestTelemetryProviders(t, &logBuf)
	evLog := openTestEventLog(t, clk, providers)

	drv := &thinkingStreamLeakDriver{Driver: enginefake.New()}
	runner, err := loop.NewRunner(loop.RunnerConfig{
		Events:    evLog,
		Registry:  newRegistryWithFakeDriver(t, drv),
		Clock:     clk,
		Telemetry: providers,
		Pipeline: loop.MultiStepConfig{
			Mode:             loop.MultiStepEnabled,
			MaxPipelineSteps: 2,
			TargetConfidence: 85,
		},
	})
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	res, err := runner.Execute(ctx, &loop.Run{
		ID:             "run_cr048_thinking_stream_filter",
		AccountID:      acctAcme,
		BotID:          botAtlas,
		ConversationID: convOne,
		Models:         fakeModels(),
		History: []ports.Message{
			{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "1. Research options\n2. Compute final answer"}}},
		},
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if res.Status != loop.StatusDone || res.Pipeline.StepsTaken != 2 {
		t.Fatalf("unexpected result: status=%q pipeline=%+v", res.Status, res.Pipeline)
	}

	var streamedThinking strings.Builder
	var sawFinalMessage bool
	for _, rec := range listAllEvents(t, ctx, evLog, botAtlas, convOne) {
		raw, err := json.Marshal(rec.Data)
		if err != nil {
			t.Fatalf("marshal event data: %v", err)
		}
		switch rec.Type {
		case "run.delta":
			var delta gen.RunDeltaEvent
			if err := json.Unmarshal(raw, &delta); err != nil {
				t.Fatalf("unmarshal run.delta: %v", err)
			}
			if strings.Contains(delta.Text, "INTERMEDIATE_SCRATCHPAD") {
				t.Fatalf("intermediate DeltaThinking leaked into stream: %q", delta.Text)
			}
			if strings.Contains(strings.ToLower(delta.Text), "<hugo_assessment") || strings.Contains(strings.ToLower(delta.Text), "</hugo_assessment") {
				t.Fatalf("assessment tag leaked into %s delta: %q", delta.Kind, delta.Text)
			}
			if delta.Kind == string(ports.DeltaThinking) {
				streamedThinking.WriteString(delta.Text)
			}
		case "message.created":
			sawFinalMessage = true
			if strings.Contains(strings.ToLower(string(raw)), "<hugo_assessment") || strings.Contains(strings.ToLower(string(raw)), "</hugo_assessment") {
				t.Fatalf("assessment tag leaked into message.created payload: %s", string(raw))
			}
		}
	}
	if !sawFinalMessage {
		t.Fatalf("expected final message.created event")
	}
	if res.FinalMessage == nil || len(res.FinalMessage.Blocks) == 0 {
		t.Fatalf("expected FinalMessage blocks, got %+v", res.FinalMessage)
	}
	for _, blk := range res.FinalMessage.Blocks {
		if strings.Contains(strings.ToLower(blk.Text), "<hugo_assessment") || strings.Contains(strings.ToLower(blk.Text), "</hugo_assessment") {
			t.Fatalf("assessment tag leaked into FinalMessage %s block: %q", blk.Kind, blk.Text)
		}
	}
	if got := streamedThinking.String(); !strings.Contains(got, "Final reasoning") || !strings.Contains(got, "complete.") {
		t.Fatalf("expected final thinking delta to keep cleaned reasoning text, got %q", got)
	}
	assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
}

type singleStepThinkingOrderDriver struct {
	*enginefake.Driver
	allAssessment bool
}

func (d *singleStepThinkingOrderDriver) Stream(_ context.Context, req ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if d.allAssessment {
		if out != nil {
			out <- ports.Delta{Kind: ports.DeltaThinking, Index: 0, Text: `<hugo_assessment>{"percent_complete":100}</hugo_assessment>`}
			out <- ports.Delta{Kind: ports.DeltaText, Index: 1, Text: `<hugo_assessment>{"percent_complete":100}</hugo_assessment>`}
			close(out)
		}
		return &ports.Message{
			Role: ports.RoleAssistant,
			Blocks: []ports.ContentBlock{
				{Kind: ports.BlockKindThinking, Text: `<hugo_assessment>{"percent_complete":100}</hugo_assessment>`},
				{Kind: ports.BlockKindText, Text: `<hugo_assessment>{"percent_complete":100}</hugo_assessment>`},
			},
			Usage:      ports.TokenUsage{InputTokens: 8, OutputTokens: 8},
			StopReason: ports.StopReasonEndTurn,
			Model:      req.Model,
		}, nil
	}

	// Trailing '<' in thinking holds inside the stream filter until kind changes to DeltaText;
	// ordered flushing must emit that trailing thinking fragment BEFORE DeltaText.
	thinking := `Reasoning <hugo_assessment>{"percent_complete":100}</hugo_assessment> tail<`
	text := "Hello directly!"
	if out != nil {
		out <- ports.Delta{Kind: ports.DeltaThinking, Index: 0, Text: thinking}
		out <- ports.Delta{Kind: ports.DeltaText, Index: 1, Text: text}
		close(out)
	}
	return &ports.Message{
		Role: ports.RoleAssistant,
		Blocks: []ports.ContentBlock{
			{Kind: ports.BlockKindThinking, Text: thinking},
			{Kind: ports.BlockKindText, Text: text},
		},
		Usage:      ports.TokenUsage{InputTokens: 10, OutputTokens: 10},
		StopReason: ports.StopReasonEndTurn,
		Model:      req.Model,
	}, nil
}

func TestCR048_Bugbot_SingleStepThinkingStripAndOrderedStreamFlush(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), acctAcme)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 15, 9, 45, 0, 0, time.UTC))

	t.Run("single_step_thinking_assessment_stripped_and_flushed_in_order", func(t *testing.T) {
		var logBuf bytes.Buffer
		providers, _ := newTestTelemetryProviders(t, &logBuf)
		evLog := openTestEventLog(t, clk, providers)

		drv := &singleStepThinkingOrderDriver{Driver: enginefake.New()}
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cr048_single_thinking_order",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Hello!"}}},
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.Status != loop.StatusDone || res.Pipeline.MultiStep {
			t.Fatalf("expected single-step done run, got status=%q pipeline=%+v", res.Status, res.Pipeline)
		}
		for _, blk := range res.FinalMessage.Blocks {
			if strings.Contains(strings.ToLower(blk.Text), "hugo_assessment") {
				t.Fatalf("single-step FinalMessage %s block leaked assessment tag: %q", blk.Kind, blk.Text)
			}
		}

		var deltaOrder []string
		var thinkingOut strings.Builder
		for _, rec := range listAllEvents(t, ctx, evLog, botAtlas, convOne) {
			if rec.Type != "run.delta" {
				continue
			}
			raw, _ := json.Marshal(rec.Data)
			var delta gen.RunDeltaEvent
			if err := json.Unmarshal(raw, &delta); err != nil {
				t.Fatalf("unmarshal run.delta: %v", err)
			}
			if strings.Contains(strings.ToLower(delta.Text), "hugo_assessment") {
				t.Fatalf("assessment tag leaked into %s delta: %q", delta.Kind, delta.Text)
			}
			deltaOrder = append(deltaOrder, delta.Kind)
			if delta.Kind == string(ports.DeltaThinking) {
				thinkingOut.WriteString(delta.Text)
			}
		}
		if got := thinkingOut.String(); !strings.HasSuffix(got, "tail<") {
			t.Fatalf("expected flushed thinking delta to preserve trailing '<', got %q", got)
		}
		// Every DeltaThinking event must precede every DeltaText event (no out-of-order flush).
		seenText := false
		for _, k := range deltaOrder {
			if k == string(ports.DeltaText) {
				seenText = true
			} else if k == string(ports.DeltaThinking) && seenText {
				t.Fatalf("DeltaThinking flushed out of order after DeltaText: %v", deltaOrder)
			}
		}
		assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
	})

	t.Run("all_assessment_multiblock_never_yields_empty_blocks", func(t *testing.T) {
		var logBuf bytes.Buffer
		providers, _ := newTestTelemetryProviders(t, &logBuf)
		evLog := openTestEventLog(t, clk, providers)

		drv := &singleStepThinkingOrderDriver{Driver: enginefake.New(), allAssessment: true}
		runner, err := loop.NewRunner(loop.RunnerConfig{
			Events:    evLog,
			Registry:  newRegistryWithFakeDriver(t, drv),
			Clock:     clk,
			Telemetry: providers,
		})
		if err != nil {
			t.Fatalf("NewRunner: %v", err)
		}

		res, err := runner.Execute(ctx, &loop.Run{
			ID:             "run_cr048_all_assessment_blocks",
			AccountID:      acctAcme,
			BotID:          botAtlas,
			ConversationID: convOne,
			Models:         fakeModels(),
			History: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{{Kind: ports.BlockKindText, Text: "Hello!"}}},
			},
		})
		if err != nil {
			t.Fatalf("Execute: %v", err)
		}
		if res.FinalMessage == nil || len(res.FinalMessage.Blocks) == 0 {
			t.Fatalf("stripAssessmentFromMessage must preserve at least one block, got %+v", res.FinalMessage)
		}
		assertZeroWarnErrorLogs(t, parseJSONLogLines(t, &logBuf))
	})
}
