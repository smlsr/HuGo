// Package conformance defines the reusable contract test suite that every
// ports.Driver implementation (real provider drivers and test doubles) must pass.
package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

type reporter interface {
	Helper()
	Error(args ...any)
	Errorf(format string, args ...any)
	Fatal(args ...any)
	Fatalf(format string, args ...any)
}

// Config configures the engine conformance suite for a ports.Driver under test.
type Config struct {
	// Driver is the ports.Driver implementation under test (required).
	Driver ports.Driver

	// Model overrides the model ID sent in conformance TurnRequests.
	// When empty, the first model returned by Driver.Models is used.
	Model string

	// TextRequest overrides the TurnRequest used for streaming order, usage, and nil-channel checks.
	TextRequest *ports.TurnRequest

	// ToolCallRequest overrides the TurnRequest used to validate streamed and final tool-call shapes.
	ToolCallRequest *ports.TurnRequest

	// CancelRequest overrides the TurnRequest used to validate mid-stream cancellation.
	// When nil, TextRequest (or a default request) is used.
	CancelRequest *ports.TurnRequest

	// CancelDriver optionally supplies a Driver configured to stream slowly or pause between deltas
	// so mid-stream cancellation can be tested reliably. When nil, Driver is used.
	CancelDriver ports.Driver
}

// Run executes the full engine Driver conformance suite against cfg.Driver:
// metadata & models, streaming order, tool-call shape, cancellation, usage reporting, and nil delta handling.
func Run(t *testing.T, cfg Config) {
	t.Helper()

	if cfg.Driver == nil {
		t.Fatal("conformance.Config.Driver must not be nil")
	}

	modelID := cfg.Model
	if modelID == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		models, err := cfg.Driver.Models(ctx)
		if err != nil {
			t.Fatalf("Models() failed while selecting conformance model: %v", err)
		}
		if len(models) == 0 {
			t.Fatal("Models() returned an empty slice; at least one model is required")
		}
		modelID = models[0].ID
	}

	textReq := defaultTextRequest(modelID)
	if cfg.TextRequest != nil {
		textReq = *cfg.TextRequest
		if textReq.Model == "" {
			textReq.Model = modelID
		}
	}

	toolReq := defaultToolCallRequest(modelID)
	if cfg.ToolCallRequest != nil {
		toolReq = *cfg.ToolCallRequest
		if toolReq.Model == "" {
			toolReq.Model = modelID
		}
	}

	cancelReq := textReq
	if cfg.CancelRequest != nil {
		cancelReq = *cfg.CancelRequest
		if cancelReq.Model == "" {
			cancelReq.Model = modelID
		}
	}
	cancelDriver := cfg.CancelDriver
	if cancelDriver == nil {
		cancelDriver = cfg.Driver
	}

	t.Run("MetadataAndModels", func(t *testing.T) {
		checkMetadataAndModels(t, cfg.Driver)
	})
	t.Run("StreamingOrder", func(t *testing.T) {
		checkStreamingOrder(t, cfg.Driver, textReq)
	})
	t.Run("ToolCallShape", func(t *testing.T) {
		checkToolCallShape(t, cfg.Driver, toolReq)
	})
	t.Run("Cancellation", func(t *testing.T) {
		checkCancellation(t, cancelDriver, cancelReq)
	})
	t.Run("UsageReporting", func(t *testing.T) {
		checkUsageReporting(t, cfg.Driver, textReq)
	})
	t.Run("NilDeltaChannel", func(t *testing.T) {
		checkNilDeltaChannel(t, cfg.Driver, textReq)
	})
}

func defaultTextRequest(modelID string) ports.TurnRequest {
	return ports.TurnRequest{
		Model: modelID,
		Messages: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("hello")},
			},
		},
	}
}

func defaultToolCallRequest(modelID string) ports.TurnRequest {
	return ports.TurnRequest{
		Model: modelID,
		Messages: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")},
			},
		},
		Tools: []ports.ToolSpec{
			{
				Name:        "echo",
				Description: "Echoes back the provided text.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"]}`),
			},
		},
	}
}

func checkMetadataAndModels(t *testing.T, driver ports.Driver) {
	t.Helper()

	kind := driver.Kind()
	if !kind.Valid() {
		t.Fatalf("Driver.Kind() = %q, want a valid ports.Kind", kind)
	}

	desc := driver.Describe()
	if desc.ID == "" {
		t.Error("Driver.Describe().ID must be non-empty")
	}
	if desc.DisplayName == "" {
		t.Error("Driver.Describe().DisplayName must be non-empty")
	}
	if desc.Kind != kind {
		t.Errorf("Driver.Describe().Kind = %q, want Driver.Kind() = %q", desc.Kind, kind)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	models, err := driver.Models(ctx)
	if err != nil {
		t.Fatalf("Driver.Models() returned error: %v", err)
	}
	if len(models) == 0 {
		t.Fatal("Driver.Models() returned no models")
	}
	for i, m := range models {
		if m.ID == "" {
			t.Errorf("Models()[%d].ID must be non-empty", i)
		}
		if m.ContextWindow <= 0 {
			t.Errorf("Models()[%d] (%s).ContextWindow = %d, want > 0", i, m.ID, m.ContextWindow)
		}
	}
}

func checkStreamingOrder(t reporter, driver ports.Driver, req ports.TurnRequest) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Unbuffered channel ensures every send on out synchronizes with the consumer
	// strictly before Stream can return the final message.
	out := make(chan ports.Delta)
	var streamDone atomic.Bool
	var deltasBeforeReturn atomic.Int32
	var received []ports.Delta
	readerDone := make(chan struct{})

	go func() {
		defer close(readerDone)
		for d := range out {
			if !streamDone.Load() {
				deltasBeforeReturn.Add(1)
			}
			received = append(received, d)
		}
	}()

	msg, err := driver.Stream(ctx, req, out)
	streamDone.Store(true)
	if err != nil {
		t.Fatalf("Stream() failed: %v", err)
	}

	// Out must already be closed when Stream returns, so readerDone finishes promptly.
	select {
	case <-readerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("delta channel was not closed before Stream returned")
	}

	if msg == nil {
		t.Fatal("Stream() returned nil message with nil error")
	}
	if msg.Role != ports.RoleAssistant {
		t.Errorf("final message Role = %q, want %q", msg.Role, ports.RoleAssistant)
	}
	if msg.StopReason == "" {
		t.Error("final message StopReason must be non-empty")
	}
	if len(received) == 0 {
		t.Fatal("expected at least one Delta to be emitted on out")
	}
	if len(received) > 1 && deltasBeforeReturn.Load() == 0 {
		t.Error("expected deltas to arrive before Stream returned the final message")
	}

	var streamedText strings.Builder
	for _, d := range received {
		if d.Kind == ports.DeltaText {
			streamedText.WriteString(d.Text)
		}
	}
	finalText := msg.Text()
	if finalText != "" && streamedText.Len() == 0 {
		t.Errorf("final message has text %q, but no DeltaText deltas were streamed", finalText)
	} else if streamedText.String() != finalText {
		t.Errorf("concatenated DeltaText %q != final Message.Text() %q", streamedText.String(), finalText)
	}
}

func checkToolCallShape(t reporter, driver ports.Driver, req ports.TurnRequest) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	out := make(chan ports.Delta, 64)
	var received []ports.Delta
	readerDone := make(chan struct{})

	go func() {
		defer close(readerDone)
		for d := range out {
			received = append(received, d)
		}
	}()

	msg, err := driver.Stream(ctx, req, out)
	if err != nil {
		t.Fatalf("Stream() for tool call failed: %v", err)
	}
	select {
	case <-readerDone:
	case <-time.After(2 * time.Second):
		t.Fatal("delta channel was not closed before Stream returned")
	}

	if msg == nil {
		t.Fatal("Stream() returned nil message")
	}
	if msg.StopReason != ports.StopReasonToolUse {
		t.Errorf("final message StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
	}

	calls := msg.ToolCalls()
	if len(calls) == 0 {
		t.Fatal("expected at least one ToolCall in final message")
	}

	// Validate delta lifecycle ordering and text consistency for streamed tool calls.
	type toolStreamState struct {
		startCount int
		endCount   int
		name       string
		args       strings.Builder
	}
	streamed := make(map[string]*toolStreamState)
	var streamedText strings.Builder
	for _, d := range received {
		switch d.Kind {
		case ports.DeltaText:
			streamedText.WriteString(d.Text)
		case ports.DeltaToolCallStart:
			if d.ToolCallID == "" {
				t.Error("DeltaToolCallStart must include non-empty ToolCallID")
				continue
			}
			if d.ToolName == "" {
				t.Error("DeltaToolCallStart must include non-empty ToolName")
			}
			if st, exists := streamed[d.ToolCallID]; exists {
				st.startCount++
				t.Errorf("duplicate DeltaToolCallStart for tool call %q", d.ToolCallID)
				continue
			}
			streamed[d.ToolCallID] = &toolStreamState{startCount: 1, name: d.ToolName}
		case ports.DeltaToolCallArgs:
			st, ok := streamed[d.ToolCallID]
			if !ok || st.startCount == 0 {
				t.Errorf("DeltaToolCallArgs for %q arrived before DeltaToolCallStart", d.ToolCallID)
				continue
			}
			if st.endCount > 0 {
				t.Errorf("DeltaToolCallArgs for %q arrived after DeltaToolCallEnd", d.ToolCallID)
			}
			st.args.WriteString(d.ArgumentsDelta)
		case ports.DeltaToolCallEnd:
			st, ok := streamed[d.ToolCallID]
			if !ok || st.startCount == 0 {
				t.Errorf("DeltaToolCallEnd for %q arrived before DeltaToolCallStart", d.ToolCallID)
				continue
			}
			st.endCount++
			if st.endCount > 1 {
				t.Errorf("duplicate DeltaToolCallEnd for tool call %q", d.ToolCallID)
			}
		}
	}

	if finalText := msg.Text(); finalText != "" && streamedText.Len() == 0 {
		t.Errorf("final tool-call message has text %q, but no DeltaText deltas were streamed", finalText)
	} else if streamedText.String() != finalText {
		t.Errorf("concatenated DeltaText %q != final Message.Text() %q", streamedText.String(), finalText)
	}

	for id, st := range streamed {
		if st.endCount == 0 {
			t.Errorf("tool call %q received DeltaToolCallStart without DeltaToolCallEnd", id)
		}
	}

	finalByID := make(map[string]ports.ToolCall, len(calls))
	for i, call := range calls {
		if call.ID == "" {
			t.Errorf("ToolCalls()[%d].ID must be non-empty", i)
			continue
		}
		if _, dup := finalByID[call.ID]; dup {
			t.Errorf("duplicate ToolCall ID %q in final message", call.ID)
		}
		finalByID[call.ID] = call

		if call.Name == "" {
			t.Errorf("ToolCalls()[%d].Name must be non-empty", i)
		}
		if len(call.Arguments) == 0 || !json.Valid(call.Arguments) {
			t.Errorf("ToolCalls()[%d] (%s) has invalid JSON arguments: %q", i, call.Name, string(call.Arguments))
		}

		st, ok := streamed[call.ID]
		if !ok {
			t.Errorf("returned tool call %q (%s) had no matching DeltaToolCallStart", call.ID, call.Name)
			continue
		}
		if st.startCount != 1 {
			t.Errorf("tool call %q start delta count = %d, want 1", call.ID, st.startCount)
		}
		if st.endCount != 1 {
			t.Errorf("tool call %q end delta count = %d, want 1", call.ID, st.endCount)
		}
		if st.name != call.Name {
			t.Errorf("tool call %q streamed name %q != final name %q", call.ID, st.name, call.Name)
		}
		rawStreamedArgs := st.args.String()
		if rawStreamedArgs == "" {
			t.Errorf("tool call %q streamed empty arguments; expected JSON matching %q", call.ID, string(call.Arguments))
		} else if !json.Valid([]byte(rawStreamedArgs)) {
			t.Errorf("tool call %q streamed arguments are not valid JSON: %q", call.ID, rawStreamedArgs)
		} else if json.Valid(call.Arguments) && !jsonSemanticallyEqual([]byte(rawStreamedArgs), call.Arguments) {
			t.Errorf("tool call %q streamed arguments %q do not semantically match final arguments %q", call.ID, rawStreamedArgs, string(call.Arguments))
		}
	}

	for id := range streamed {
		if _, ok := finalByID[id]; !ok {
			t.Errorf("streamed tool call %q does not match any returned ToolCall", id)
		}
	}
}

func jsonSemanticallyEqual(a, b []byte) bool {
	var va, vb any
	decA := json.NewDecoder(bytes.NewReader(a))
	decA.UseNumber()
	if err := decA.Decode(&va); err != nil {
		return false
	}
	decB := json.NewDecoder(bytes.NewReader(b))
	decB.UseNumber()
	if err := decB.Decode(&vb); err != nil {
		return false
	}
	return reflect.DeepEqual(va, vb)
}

func checkCancellation(t *testing.T, driver ports.Driver, req ports.TurnRequest) {
	t.Helper()

	t.Run("PreCancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		out := make(chan ports.Delta, 4)
		msg, err := driver.Stream(ctx, req, out)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Stream() with pre-cancelled ctx error = %v, want context.Canceled", err)
		}
		if msg != nil {
			t.Errorf("Stream() with pre-cancelled ctx returned non-nil message: %+v", msg)
		}
		assertChannelClosed(t, out)
	})

	t.Run("MidStream", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		// Unbuffered channel guarantees deterministic synchronization after the first delta.
		out := make(chan ports.Delta)
		type streamResult struct {
			msg *ports.Message
			err error
		}
		done := make(chan streamResult, 1)

		go func() {
			msg, err := driver.Stream(ctx, req, out)
			done <- streamResult{msg: msg, err: err}
		}()

		select {
		case _, ok := <-out:
			if !ok {
				t.Fatal("delta channel closed before emitting the first delta")
			}
		case <-time.After(5 * time.Second):
			cancel()
			t.Fatal("timed out waiting for first delta before cancellation")
		}

		cancel()

		var res streamResult
		select {
		case res = <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("Stream did not return promptly after mid-stream cancellation")
		}

		if !errors.Is(res.err, context.Canceled) {
			t.Fatalf("Stream() error after mid-stream cancel = %v, want context.Canceled", res.err)
		}
		if res.msg != nil {
			t.Errorf("Stream() returned non-nil message after cancellation: %+v", res.msg)
		}
		assertChannelClosed(t, out)
	})
}

func checkUsageReporting(t *testing.T, driver ports.Driver, req ports.TurnRequest) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	out := make(chan ports.Delta, 32)
	var deltaUsage *ports.TokenUsage
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for d := range out {
			if d.Kind == ports.DeltaUsage && d.Usage != nil {
				u := *d.Usage
				deltaUsage = &u
			}
		}
	}()

	msg, err := driver.Stream(ctx, req, out)
	if err != nil {
		t.Fatalf("Stream() failed: %v", err)
	}
	<-readerDone

	if msg == nil {
		t.Fatal("Stream() returned nil message")
	}
	if msg.Usage.InputTokens <= 0 {
		t.Errorf("Usage.InputTokens = %d, want > 0", msg.Usage.InputTokens)
	}
	if msg.Usage.OutputTokens <= 0 {
		t.Errorf("Usage.OutputTokens = %d, want > 0", msg.Usage.OutputTokens)
	}
	if msg.Usage.TotalTokens < msg.Usage.InputTokens+msg.Usage.OutputTokens {
		t.Errorf("Usage.TotalTokens = %d, want >= InputTokens(%d) + OutputTokens(%d)",
			msg.Usage.TotalTokens, msg.Usage.InputTokens, msg.Usage.OutputTokens)
	}
	if deltaUsage != nil {
		if deltaUsage.InputTokens != msg.Usage.InputTokens || deltaUsage.OutputTokens != msg.Usage.OutputTokens {
			t.Errorf("DeltaUsage %+v inconsistent with final Message.Usage %+v", *deltaUsage, msg.Usage)
		}
	}
}

func checkNilDeltaChannel(t *testing.T, driver ports.Driver, req ports.TurnRequest) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	msg, err := driver.Stream(ctx, req, nil)
	if err != nil {
		t.Fatalf("Stream() with nil out channel failed: %v", err)
	}
	if msg == nil {
		t.Fatal("Stream() with nil out channel returned nil message")
	}
	if msg.Usage.InputTokens <= 0 || msg.Usage.OutputTokens <= 0 {
		t.Errorf("Stream() with nil out channel missing usage: %+v", msg.Usage)
	}
}

func assertChannelClosed(t *testing.T, ch <-chan ports.Delta) {
	t.Helper()
	select {
	case d, ok := <-ch:
		if ok {
			t.Fatalf("expected delta channel to be closed, but read extra delta %+v", d)
		}
	default:
		t.Fatal("expected delta channel to be closed, but it is still open")
	}
}
