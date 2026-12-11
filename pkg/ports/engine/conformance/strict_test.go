package conformance

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/pkg/ports"
)

type captureReporter struct {
	errors []string
	fatal  string
}

func (r *captureReporter) Helper() {}
func (r *captureReporter) Error(args ...any) {
	r.errors = append(r.errors, fmt.Sprint(args...))
}
func (r *captureReporter) Errorf(format string, args ...any) {
	r.errors = append(r.errors, fmt.Sprintf(format, args...))
}
func (r *captureReporter) Fatal(args ...any) {
	r.fatal = fmt.Sprint(args...)
	panic(r)
}
func (r *captureReporter) Fatalf(format string, args ...any) {
	r.fatal = fmt.Sprintf(format, args...)
	panic(r)
}

func runCapture(fn func(r reporter)) *captureReporter {
	rep := &captureReporter{}
	defer func() {
		if rec := recover(); rec != nil && rec != rep {
			panic(rec)
		}
	}()
	fn(rep)
	return rep
}

type stubDriver struct {
	deltas []ports.Delta
	msg    *ports.Message
}

func (s *stubDriver) Kind() ports.Kind { return ports.KindCompat }
func (s *stubDriver) Describe() ports.EngineDescriptor {
	return ports.EngineDescriptor{ID: "stub", DisplayName: "Stub", Kind: ports.KindCompat}
}
func (s *stubDriver) Models(context.Context) ([]ports.ModelInfo, error) {
	return []ports.ModelInfo{{ID: "stub-1", ToolCalls: true, ContextWindow: 4096}}, nil
}
func (s *stubDriver) Stream(_ context.Context, _ ports.TurnRequest, out chan<- ports.Delta) (*ports.Message, error) {
	if out != nil {
		defer close(out)
		for _, d := range s.deltas {
			out <- d
		}
	}
	return s.msg, nil
}

func TestConformanceRejectsMissingAndInvalidStreamingDeltas(t *testing.T) {
	usage := &ports.TokenUsage{InputTokens: 10, OutputTokens: 5, TotalTokens: 15}
	baseReq := defaultToolCallRequest("stub-1")

	t.Run("RejectsMissingTextDeltas", func(t *testing.T) {
		drv := &stubDriver{
			deltas: []ports.Delta{{Kind: ports.DeltaUsage, Usage: usage}},
			msg: &ports.Message{
				Role:       ports.RoleAssistant,
				Blocks:     []ports.ContentBlock{ports.TextBlock("unstreamed text")},
				Usage:      *usage,
				StopReason: ports.StopReasonEndTurn,
			},
		}
		rep := runCapture(func(r reporter) {
			checkStreamingOrder(r, drv, defaultTextRequest("stub-1"))
		})
		if len(rep.errors) == 0 || !strings.Contains(strings.Join(rep.errors, "\n"), "no DeltaText") {
			t.Fatalf("expected missing DeltaText error, got errors=%v fatal=%q", rep.errors, rep.fatal)
		}
	})

	t.Run("RejectsOmittedToolCallDeltas", func(t *testing.T) {
		drv := &stubDriver{
			deltas: []ports.Delta{{Kind: ports.DeltaUsage, Usage: usage}},
			msg: &ports.Message{
				Role:       ports.RoleAssistant,
				Blocks:     []ports.ContentBlock{ports.ToolCallBlock(ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`)})},
				Usage:      *usage,
				StopReason: ports.StopReasonToolUse,
			},
		}
		rep := runCapture(func(r reporter) { checkToolCallShape(r, drv, baseReq) })
		if len(rep.errors) == 0 || !strings.Contains(strings.Join(rep.errors, "\n"), "no matching DeltaToolCallStart") {
			t.Fatalf("expected missing DeltaToolCallStart error, got errors=%v fatal=%q", rep.errors, rep.fatal)
		}
	})

	t.Run("RejectsDuplicateStartAndEnd", func(t *testing.T) {
		drv := &stubDriver{
			deltas: []ports.Delta{
				{Kind: ports.DeltaToolCallStart, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallStart, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallArgs, ToolCallID: "c1", ArgumentsDelta: `{}`},
				{Kind: ports.DeltaToolCallEnd, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallEnd, ToolCallID: "c1", ToolName: "echo"},
			},
			msg: &ports.Message{
				Role:       ports.RoleAssistant,
				Blocks:     []ports.ContentBlock{ports.ToolCallBlock(ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{}`)})},
				Usage:      *usage,
				StopReason: ports.StopReasonToolUse,
			},
		}
		rep := runCapture(func(r reporter) { checkToolCallShape(r, drv, baseReq) })
		joined := strings.Join(rep.errors, "\n")
		if !strings.Contains(joined, "duplicate DeltaToolCallStart") || !strings.Contains(joined, "duplicate DeltaToolCallEnd") {
			t.Fatalf("expected duplicate start and end errors, got %v", rep.errors)
		}
	})

	t.Run("RejectsOrphanStreamedToolCall", func(t *testing.T) {
		drv := &stubDriver{
			deltas: []ports.Delta{
				{Kind: ports.DeltaToolCallStart, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallArgs, ToolCallID: "c1", ArgumentsDelta: `{}`},
				{Kind: ports.DeltaToolCallEnd, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallStart, ToolCallID: "ghost", ToolName: "echo"},
				{Kind: ports.DeltaToolCallArgs, ToolCallID: "ghost", ArgumentsDelta: `{}`},
				{Kind: ports.DeltaToolCallEnd, ToolCallID: "ghost", ToolName: "echo"},
			},
			msg: &ports.Message{
				Role:       ports.RoleAssistant,
				Blocks:     []ports.ContentBlock{ports.ToolCallBlock(ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{}`)})},
				Usage:      *usage,
				StopReason: ports.StopReasonToolUse,
			},
		}
		rep := runCapture(func(r reporter) { checkToolCallShape(r, drv, baseReq) })
		if !strings.Contains(strings.Join(rep.errors, "\n"), `streamed tool call "ghost" does not match`) {
			t.Fatalf("expected orphan streamed tool call error, got %v", rep.errors)
		}
	})

	t.Run("RejectsMissingArgsEvenForEmptyObject", func(t *testing.T) {
		drv := &stubDriver{
			deltas: []ports.Delta{
				{Kind: ports.DeltaToolCallStart, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallEnd, ToolCallID: "c1", ToolName: "echo"},
			},
			msg: &ports.Message{
				Role:       ports.RoleAssistant,
				Blocks:     []ports.ContentBlock{ports.ToolCallBlock(ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{}`)})},
				Usage:      *usage,
				StopReason: ports.StopReasonToolUse,
			},
		}
		rep := runCapture(func(r reporter) { checkToolCallShape(r, drv, baseReq) })
		if !strings.Contains(strings.Join(rep.errors, "\n"), "streamed empty arguments") {
			t.Fatalf("expected empty streamed arguments error, got %v", rep.errors)
		}
	})

	t.Run("RejectsMismatchedArgsAndAcceptsSemanticallyEqualJSON", func(t *testing.T) {
		badDrv := &stubDriver{
			deltas: []ports.Delta{
				{Kind: ports.DeltaToolCallStart, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallArgs, ToolCallID: "c1", ArgumentsDelta: `{"text":"wrong"}`},
				{Kind: ports.DeltaToolCallEnd, ToolCallID: "c1", ToolName: "echo"},
			},
			msg: &ports.Message{
				Role:       ports.RoleAssistant,
				Blocks:     []ports.ContentBlock{ports.ToolCallBlock(ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"text":"hello"}`)})},
				Usage:      *usage,
				StopReason: ports.StopReasonToolUse,
			},
		}
		repBad := runCapture(func(r reporter) { checkToolCallShape(r, badDrv, baseReq) })
		if !strings.Contains(strings.Join(repBad.errors, "\n"), "do not semantically match") {
			t.Fatalf("expected semantic mismatch error, got %v", repBad.errors)
		}

		goodDrv := &stubDriver{
			deltas: []ports.Delta{
				{Kind: ports.DeltaToolCallStart, ToolCallID: "c1", ToolName: "echo"},
				{Kind: ports.DeltaToolCallArgs, ToolCallID: "c1", ArgumentsDelta: `{"b": 2, "a": 1}`},
				{Kind: ports.DeltaToolCallEnd, ToolCallID: "c1", ToolName: "echo"},
			},
			msg: &ports.Message{
				Role:       ports.RoleAssistant,
				Blocks:     []ports.ContentBlock{ports.ToolCallBlock(ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"a":1,"b":2}`)})},
				Usage:      *usage,
				StopReason: ports.StopReasonToolUse,
			},
		}
		repGood := runCapture(func(r reporter) { checkToolCallShape(r, goodDrv, baseReq) })
		if len(repGood.errors) != 0 || repGood.fatal != "" {
			t.Fatalf("expected semantically equal JSON to pass, got errors=%v fatal=%q", repGood.errors, repGood.fatal)
		}
	})
}
