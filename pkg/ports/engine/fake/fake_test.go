package fake_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
	"github.com/hugo-ai/hugo/pkg/ports/engine/fake"
)

// TestAC1_OneToolCallStreamsDeltasBeforeFinalMessage verifies CON-PORTS-ENGINE AC-1:
// Given script `one-tool-call`, when the fake driver streams, then deltas arrive before
// the final message and the tool call matches the script.
func TestAC1_OneToolCallStreamsDeltasBeforeFinalMessage(t *testing.T) {
	drv, err := fake.NewFromFile(filepath.Join("testdata", "default.yaml"), fake.WithScript("one-tool-call"))
	if err != nil {
		t.Fatalf("NewFromFile(testdata/default.yaml): %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Unbuffered channel guarantees every delta is observed by the consumer goroutine
	// strictly before Stream can advance and return the final message.
	out := make(chan ports.Delta)
	var finalReturned atomic.Bool
	var deltasBeforeFinal atomic.Int32
	var received []ports.Delta
	readerDone := make(chan struct{})

	go func() {
		defer close(readerDone)
		for d := range out {
			if !finalReturned.Load() {
				deltasBeforeFinal.Add(1)
			}
			received = append(received, d)
		}
	}()

	req := ports.TurnRequest{
		Model: "fake-smart",
		Messages: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")},
			},
		},
		Tools: []ports.ToolSpec{
			{
				Name:        "echo",
				Description: "Echoes text.",
				InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}}}`),
			},
		},
	}

	msg, err := drv.Stream(ctx, req, out)
	finalReturned.Store(true)
	if err != nil {
		t.Fatalf("Stream() returned unexpected error: %v", err)
	}
	<-readerDone

	if msg == nil {
		t.Fatal("Stream() returned nil message")
	}
	// Because out is unbuffered, every send synchronized with the consumer before Stream returned;
	// all deltas prior to the final rendezvous are also strictly guaranteed to increment deltasBeforeFinal
	// before finalReturned is set.
	if len(received) < 2 || deltasBeforeFinal.Load() < int32(len(received)-1) {
		t.Fatalf("expected deltas to arrive before Stream returned: received=%d, beforeFinal=%d", len(received), deltasBeforeFinal.Load())
	}

	var textBuf strings.Builder
	var toolStart, toolArgs, toolEnd, usageDelta bool
	var argBuf strings.Builder
	for _, d := range received {
		switch d.Kind {
		case ports.DeltaText:
			textBuf.WriteString(d.Text)
		case ports.DeltaToolCallStart:
			toolStart = true
			if d.ToolCallID != "call_1" || d.ToolName != "echo" {
				t.Errorf("DeltaToolCallStart = (%q, %q), want (call_1, echo)", d.ToolCallID, d.ToolName)
			}
		case ports.DeltaToolCallArgs:
			toolArgs = true
			argBuf.WriteString(d.ArgumentsDelta)
		case ports.DeltaToolCallEnd:
			toolEnd = true
		case ports.DeltaUsage:
			usageDelta = true
		}
	}
	if !toolStart || !toolArgs || !toolEnd || !usageDelta {
		t.Fatalf("missing expected delta kinds: start=%v args=%v end=%v usage=%v", toolStart, toolArgs, toolEnd, usageDelta)
	}
	if textBuf.String() != "Invoking echo tool." {
		t.Errorf("streamed text = %q, want %q", textBuf.String(), "Invoking echo tool.")
	}
	if msg.Text() != "Invoking echo tool." {
		t.Errorf("final message Text() = %q, want %q", msg.Text(), "Invoking echo tool.")
	}
	if msg.StopReason != ports.StopReasonToolUse {
		t.Errorf("StopReason = %q, want %q", msg.StopReason, ports.StopReasonToolUse)
	}
	if msg.Usage.InputTokens != 12 || msg.Usage.OutputTokens != 7 || msg.Usage.TotalTokens != 19 {
		t.Errorf("Usage = %+v, want {12, 7, 19}", msg.Usage)
	}

	calls := msg.ToolCalls()
	if len(calls) != 1 {
		t.Fatalf("len(ToolCalls()) = %d, want 1", len(calls))
	}
	if calls[0].ID != "call_1" || calls[0].Name != "echo" {
		t.Errorf("tool call = (%q, %q), want (call_1, echo)", calls[0].ID, calls[0].Name)
	}
	var gotArgs, streamedArgs map[string]string
	if err := json.Unmarshal(calls[0].Arguments, &gotArgs); err != nil {
		t.Fatalf("unmarshal final args %q: %v", string(calls[0].Arguments), err)
	}
	if err := json.Unmarshal([]byte(argBuf.String()), &streamedArgs); err != nil {
		t.Fatalf("unmarshal streamed args %q: %v", argBuf.String(), err)
	}
	if gotArgs["text"] != "hello" || streamedArgs["text"] != "hello" {
		t.Errorf("args mismatch: final=%v streamed=%v, want text=hello", gotArgs, streamedArgs)
	}
}

// TestAC2_CancelledContextMidStreamReturnsCanceledAndClosesChannel verifies CON-PORTS-ENGINE AC-2:
// Given a cancelled context mid-stream, when Stream returns, then the error is context.Canceled
// and the channel is closed.
func TestAC2_CancelledContextMidStreamReturnsCanceledAndClosesChannel(t *testing.T) {
	t.Run("UnbufferedCancelAfterFirstDelta", func(t *testing.T) {
		drv := fake.New(fake.WithScript("one-tool-call"))
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		out := make(chan ports.Delta)
		type result struct {
			msg *ports.Message
			err error
		}
		done := make(chan result, 1)

		go func() {
			msg, err := drv.Stream(ctx, ports.TurnRequest{
				Model:    "fake-fast",
				Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")}}},
			}, out)
			done <- result{msg: msg, err: err}
		}()

		// Receive the first delta so we know streaming is actively in progress.
		d, ok := <-out
		if !ok {
			t.Fatal("channel closed before first delta")
		}
		if d.Kind != ports.DeltaText {
			t.Errorf("first delta kind = %q, want %q", d.Kind, ports.DeltaText)
		}

		// Cancel mid-stream without draining further deltas.
		cancel()

		select {
		case res := <-done:
			if !errors.Is(res.err, context.Canceled) {
				t.Fatalf("Stream error = %v, want context.Canceled", res.err)
			}
			if res.msg != nil {
				t.Errorf("Stream msg = %+v, want nil", res.msg)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("Stream did not return after mid-stream cancel")
		}

		// Channel must be closed immediately upon return.
		select {
		case _, stillOpen := <-out:
			if stillOpen {
				t.Fatal("expected delta channel to be closed")
			}
		default:
			t.Fatal("delta channel is still open after Stream returned")
		}
	})

	t.Run("BufferedCancelDuringChunkDelay", func(t *testing.T) {
		drv := fake.New(
			fake.WithScript("one-tool-call"),
			fake.WithChunkDelay(25*time.Millisecond),
		)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		out := make(chan ports.Delta, 32)
		type result struct {
			msg *ports.Message
			err error
		}
		done := make(chan result, 1)

		go func() {
			msg, err := drv.Stream(ctx, ports.TurnRequest{
				Model:    "fake-fast",
				Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")}}},
			}, out)
			done <- result{msg: msg, err: err}
		}()

		// Wait for first delta, then cancel while driver sleeps before delta #2.
		if _, ok := <-out; !ok {
			t.Fatal("channel closed before first delta")
		}
		cancel()

		var res result
		select {
		case res = <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("Stream did not abort promptly during chunk delay")
		}
		if !errors.Is(res.err, context.Canceled) {
			t.Fatalf("Stream error = %v, want context.Canceled", res.err)
		}
		if res.msg != nil {
			t.Errorf("Stream msg = %+v, want nil", res.msg)
		}

		// Drain any buffered delta (if any) and verify the channel is closed.
		for {
			select {
			case _, ok := <-out:
				if !ok {
					return
				}
			default:
				t.Fatal("delta channel was not closed when Stream returned")
			}
		}
	})
}

// TestAC3_FakeDriverScriptSelectionMultiStepErrorsAndYAML verifies YAML loading, hash selection,
// multi-step progression, injectable errors/delays, capability checks, and thread safety.
func TestAC3_FakeDriverScriptSelectionMultiStepErrorsAndYAML(t *testing.T) {
	t.Run("LoadDirAndHashMatch", func(t *testing.T) {
		drv, err := fake.NewFromDir("testdata")
		if err != nil {
			t.Fatalf("NewFromDir(testdata): %v", err)
		}

		models, err := drv.Models(context.Background())
		if err != nil {
			t.Fatalf("Models(): %v", err)
		}
		if len(models) < 2 {
			t.Fatalf("len(Models()) = %d, want >= 2", len(models))
		}
		if models[0].ID != "fake-fast" || models[1].ID != "fake-smart" {
			t.Errorf("models = [%s, %s], want [fake-fast, fake-smart]", models[0].ID, models[1].ID)
		}

		// Prompt matches three-step-browser by last user message SHA-256 hash.
		req := ports.TurnRequest{
			Model: "fake-smart",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("export crm leads")}},
			},
		}

		wantTools := []string{"browser_navigate", "browser_snapshot", "browser_click"}
		for stepIdx, wantTool := range wantTools {
			msg, err := drv.Stream(context.Background(), req, nil)
			if err != nil {
				t.Fatalf("step %d Stream() error: %v", stepIdx, err)
			}
			calls := msg.ToolCalls()
			if len(calls) != 1 || calls[0].Name != wantTool {
				t.Fatalf("step %d ToolCalls() = %+v, want single %q", stepIdx, calls, wantTool)
			}
			req.Messages = append(req.Messages, *msg, ports.Message{
				Role: ports.RoleTool,
				Blocks: []ports.ContentBlock{
					ports.ToolOutputBlock(ports.ToolOutput{
						ToolCallID: calls[0].ID,
						ToolName:   calls[0].Name,
						Content:    "ok",
					}),
				},
			})
		}

		// Step 3 (final answer after 3 tool results) has no tool calls.
		finalMsg, err := drv.Stream(context.Background(), req, nil)
		if err != nil {
			t.Fatalf("final step Stream() error: %v", err)
		}
		if len(finalMsg.ToolCalls()) != 0 {
			t.Fatalf("expected no tool calls on final step, got %+v", finalMsg.ToolCalls())
		}
		if finalMsg.StopReason != ports.StopReasonEndTurn {
			t.Errorf("final StopReason = %q, want %q", finalMsg.StopReason, ports.StopReasonEndTurn)
		}
		if !strings.Contains(finalMsg.Text(), "25 leads") {
			t.Errorf("final Text() = %q, expected mention of 25 leads", finalMsg.Text())
		}
		if got := len(drv.Requests()); got != 4 {
			t.Errorf("recorded requests = %d, want 4", got)
		}
	})

	t.Run("NoToolSupportErrorOnTextOnlyModel", func(t *testing.T) {
		drv, err := fake.NewFromFile(filepath.Join("testdata", "default.yaml"))
		if err != nil {
			t.Fatalf("NewFromFile: %v", err)
		}
		out := make(chan ports.Delta, 4)
		_, err = drv.Stream(context.Background(), ports.TurnRequest{
			Model: "fake-text-only",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("hello")}},
			},
			Tools: []ports.ToolSpec{{Name: "echo"}},
		}, out)
		if !errors.Is(err, engine.ErrNoToolSupport) {
			t.Fatalf("Stream() err = %v, want engine.ErrNoToolSupport", err)
		}
		if _, ok := <-out; ok {
			t.Fatal("expected out channel to be closed on error")
		}
	})

	t.Run("InjectableErrorsAndSequenceErrors", func(t *testing.T) {
		// Direct error injection.
		drvErr := fake.New(fake.WithError(engine.ErrAuth))
		out := make(chan ports.Delta, 4)
		if _, err := drvErr.Stream(context.Background(), ports.TurnRequest{Model: "fake-fast"}, out); !errors.Is(err, engine.ErrAuth) {
			t.Fatalf("err = %v, want engine.ErrAuth", err)
		}
		if _, ok := <-out; ok {
			t.Fatal("expected channel closed on WithError")
		}

		// Mid-stream error after N deltas.
		drvMid := fake.New(
			fake.WithScript("one-tool-call"),
			fake.WithErrorAfterDeltas(2, engine.ErrNoCredit),
		)
		outMid := make(chan ports.Delta, 16)
		_, err := drvMid.Stream(context.Background(), ports.TurnRequest{Model: "fake-fast"}, outMid)
		if !errors.Is(err, engine.ErrNoCredit) {
			t.Fatalf("err = %v, want engine.ErrNoCredit", err)
		}
		var count int
		for range outMid {
			count++
		}
		if count != 2 {
			t.Errorf("emitted %d deltas before error, want 2", count)
		}

		// Per-call sequence errors: first call fails with rate limit, second succeeds.
		rlErr := &engine.RateLimitError{RetryAfter: 2 * time.Second, Message: "slow down"}
		drvSeq := fake.New(fake.WithSequenceErrors(rlErr, nil))
		_, err = drvSeq.Stream(context.Background(), ports.TurnRequest{Model: "fake-fast"}, nil)
		if !errors.Is(err, engine.ErrRateLimited) {
			t.Fatalf("first call err = %v, want engine.ErrRateLimited", err)
		}
		var gotRL *engine.RateLimitError
		if !errors.As(err, &gotRL) || gotRL.RetryAfter != 2*time.Second {
			t.Errorf("expected RateLimitError with RetryAfter=2s, got %+v", gotRL)
		}
		msg, err := drvSeq.Stream(context.Background(), ports.TurnRequest{Model: "fake-fast"}, nil)
		if err != nil || msg == nil {
			t.Fatalf("second call failed: msg=%v err=%v", msg, err)
		}

		// Models error injection.
		drvModErr := fake.New(fake.WithModelsError(engine.ErrDisabled))
		if _, err := drvModErr.Models(context.Background()); !errors.Is(err, engine.ErrDisabled) {
			t.Fatalf("Models() err = %v, want engine.ErrDisabled", err)
		}
	})

	t.Run("YAMLBlockScalarsSHA256MatchAndScriptedError", func(t *testing.T) {
		hash := fake.PromptHash("trigger hash match")
		yamlDoc := `
scripts:
  - name: hash-script
    match:
      prompt_sha256: "` + hash + `"
    text: |-
      line one
      line two
    stop_reason: end_turn
  - name: rate-limit-script
    error: rate_limited
    retry_after_ms: 1500
`
		cat, err := fake.LoadCatalog(strings.NewReader(yamlDoc))
		if err != nil {
			t.Fatalf("LoadCatalog: %v", err)
		}
		drv := fake.New(fake.WithCatalog(cat))

		msg, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "fake-fast",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("trigger hash match")}}},
		}, nil)
		if err != nil {
			t.Fatalf("Stream(hash-script) err: %v", err)
		}
		if msg.Text() != "line one\nline two" {
			t.Errorf("Text() = %q, want %q", msg.Text(), "line one\nline two")
		}

		_, err = drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "fake-fast",
			Metadata: map[string]string{"script": "rate-limit-script"},
		}, nil)
		var rl *engine.RateLimitError
		if !errors.As(err, &rl) || rl.RetryAfter != 1500*time.Millisecond {
			t.Fatalf("expected RateLimitError(1500ms), got %v", err)
		}
	})

	t.Run("InvalidYAMLReturnsError", func(t *testing.T) {
		tmp := filepath.Join(t.TempDir(), "bad.yaml")
		if err := os.WriteFile(tmp, []byte("scripts:\n\t- name: tab-indent\n"), 0o600); err != nil {
			t.Fatalf("write temp yaml: %v", err)
		}
		if _, err := fake.LoadFile(tmp); err == nil {
			t.Fatal("expected LoadFile to fail on tab indentation")
		}
	})

	t.Run("ConcurrentStreamingSafeUnderRace", func(t *testing.T) {
		drv := fake.New(fake.WithScript("one-tool-call"))
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				out := make(chan ports.Delta, 32)
				msg, err := drv.Stream(context.Background(), ports.TurnRequest{
					Model:    "fake-fast",
					Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("run one tool call")}}},
				}, out)
				if err != nil {
					t.Errorf("concurrent Stream error: %v", err)
					return
				}
				for range out {
				}
				if len(msg.ToolCalls()) != 1 {
					t.Errorf("concurrent ToolCalls = %d, want 1", len(msg.ToolCalls()))
				}
			}()
		}
		wg.Wait()
		if got := len(drv.Requests()); got != 8 {
			t.Errorf("recorded requests = %d, want 8", got)
		}
	})

	t.Run("UTF8MultiByteToolArgumentsSplitOnRuneBoundary", func(t *testing.T) {
		// Byte midpoint falls squarely inside a multi-byte UTF-8 rune ("世" / "🌍").
		cat := &fake.Catalog{
			Scripts: []fake.Script{
				{
					Name: "utf8-args",
					ToolCalls: []fake.ScriptToolCall{
						{
							ID:        "call_utf8",
							Name:      "echo",
							Arguments: json.RawMessage(`{"text":"こんにちは世界🌍"}`),
						},
					},
				},
			},
		}
		drv := fake.New(fake.WithCatalog(cat), fake.WithScript("utf8-args"))
		out := make(chan ports.Delta, 32)
		msg, err := drv.Stream(context.Background(), ports.TurnRequest{Model: "fake-fast"}, out)
		if err != nil {
			t.Fatalf("Stream(utf8-args): %v", err)
		}
		var assembled strings.Builder
		argChunks := 0
		for d := range out {
			if d.Kind == ports.DeltaToolCallArgs {
				argChunks++
				if !utf8.ValidString(d.ArgumentsDelta) {
					t.Fatalf("ArgumentsDelta chunk %q is not valid UTF-8", d.ArgumentsDelta)
				}
				assembled.WriteString(d.ArgumentsDelta)
			}
		}
		if argChunks < 2 {
			t.Fatalf("expected arguments to be split into >= 2 chunks, got %d", argChunks)
		}
		if assembled.String() != `{"text":"こんにちは世界🌍"}` {
			t.Errorf("assembled UTF-8 args = %q, want %q", assembled.String(), `{"text":"こんにちは世界🌍"}`)
		}
		if calls := msg.ToolCalls(); len(calls) != 1 || string(calls[0].Arguments) != `{"text":"こんにちは世界🌍"}` {
			t.Errorf("final tool call args = %+v", calls)
		}
	})

	t.Run("MultiToolTurnAndAnthropicUserToolResultProgression", func(t *testing.T) {
		cat := &fake.Catalog{
			Scripts: []fake.Script{
				{
					Name:  "multi-tool",
					Match: fake.ScriptMatch{Prompt: "do two tools then one more"},
					Steps: []fake.ScriptStep{
						{
							Text: "Step 0: calling two tools.",
							ToolCalls: []fake.ScriptToolCall{
								{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"text":"a"}`)},
								{ID: "c2", Name: "echo", Arguments: json.RawMessage(`{"text":"b"}`)},
							},
						},
						{
							Text: "Step 1: calling third tool.",
							ToolCalls: []fake.ScriptToolCall{
								{ID: "c3", Name: "echo", Arguments: json.RawMessage(`{"text":"c"}`)},
							},
						},
						{
							Text:       "Step 2: all done.",
							StopReason: ports.StopReasonEndTurn,
						},
					},
				},
			},
		}
		drv := fake.New(fake.WithCatalog(cat))

		// OpenAI style: two consecutive RoleTool messages after a 2-tool assistant turn must advance to Step 1 (not Step 2).
		msg0, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model:    "fake-fast",
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("do two tools then one more")}}},
		}, nil)
		if err != nil || len(msg0.ToolCalls()) != 2 {
			t.Fatalf("step 0 = (%+v, %v), want 2 tool calls", msg0, err)
		}

		msg1OpenAI, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model: "fake-fast",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("do two tools then one more")}},
				*msg0,
				{Role: ports.RoleTool, Blocks: []ports.ContentBlock{ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "c1", Content: "a"})}},
				{Role: ports.RoleTool, Blocks: []ports.ContentBlock{ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "c2", Content: "b"})}},
			},
		}, nil)
		if err != nil || len(msg1OpenAI.ToolCalls()) != 1 || msg1OpenAI.ToolCalls()[0].ID != "c3" {
			t.Fatalf("OpenAI step 1 = (%+v, %v), want tool call c3 (must not skip to step 2)", msg1OpenAI, err)
		}

		// Anthropic style: RoleUser containing only BlockKindToolResult blocks must keep prompt-hash match and advance to Step 1, then Step 2.
		msg1Anthropic, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model: "fake-fast",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("do two tools then one more")}},
				*msg0,
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{
					ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "c1", Content: "a"}),
					ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "c2", Content: "b"}),
				}},
			},
		}, nil)
		if err != nil || len(msg1Anthropic.ToolCalls()) != 1 || msg1Anthropic.ToolCalls()[0].ID != "c3" {
			t.Fatalf("Anthropic step 1 = (%+v, %v), want tool call c3", msg1Anthropic, err)
		}

		msg2Anthropic, err := drv.Stream(context.Background(), ports.TurnRequest{
			Model: "fake-fast",
			Messages: []ports.Message{
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("do two tools then one more")}},
				*msg0,
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{
					ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "c1", Content: "a"}),
					ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "c2", Content: "b"}),
				}},
				*msg1Anthropic,
				{Role: ports.RoleUser, Blocks: []ports.ContentBlock{
					ports.ToolOutputBlock(ports.ToolOutput{ToolCallID: "c3", Content: "c"}),
				}},
			},
		}, nil)
		if err != nil || msg2Anthropic.Text() != "Step 2: all done." {
			t.Fatalf("Anthropic step 2 = (%+v, %v), want Step 2: all done.", msg2Anthropic, err)
		}
	})

	t.Run("RecordedRequestsAreDeepCopied", func(t *testing.T) {
		drv := fake.New(fake.WithScript("default"))
		req := ports.TurnRequest{
			Model:    "fake-fast",
			System:   []ports.ContentBlock{{Kind: ports.BlockKindImage, Data: []byte{1, 2, 3}}},
			Messages: []ports.Message{{Role: ports.RoleUser, Blocks: []ports.ContentBlock{ports.TextBlock("orig")}}},
			Tools:    []ports.ToolSpec{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}},
			Metadata: map[string]string{"run_id": "run_1"},
		}
		if _, err := drv.Stream(context.Background(), req, nil); err != nil {
			t.Fatalf("Stream: %v", err)
		}
		// Mutate caller's slices/maps/bytes after Stream.
		req.System[0].Data[0] = 99
		req.Messages[0].Blocks[0].Text = "mutated"
		req.Tools[0].InputSchema[0] = 'X'
		req.Metadata["run_id"] = "mutated"

		snap1 := drv.Requests()
		if snap1[0].System[0].Data[0] != 1 || snap1[0].Messages[0].Blocks[0].Text != "orig" ||
			snap1[0].Tools[0].InputSchema[0] != '{' || snap1[0].Metadata["run_id"] != "run_1" {
			t.Fatalf("recorded request was mutated by caller: %+v", snap1[0])
		}

		// Mutate returned snapshot and verify a second read is unaffected.
		snap1[0].Metadata["run_id"] = "snap_mutated"
		snap1[0].Messages[0].Blocks[0].Text = "snap_mutated"
		snap2 := drv.Requests()
		if snap2[0].Metadata["run_id"] != "run_1" || snap2[0].Messages[0].Blocks[0].Text != "orig" {
			t.Fatalf("recorded request was mutated via Requests() snapshot: %+v", snap2[0])
		}
	})

	t.Run("YAMLBlockScalarPreservesTabsAndTabOnlyLines", func(t *testing.T) {
		yamlDoc := "scripts:\n  - name: tabbed\n    text: |-\n      \tcol1\tcol2\n      \t\n      after\n"
		cat, err := fake.LoadCatalog(strings.NewReader(yamlDoc))
		if err != nil {
			t.Fatalf("LoadCatalog with tabs in block scalar failed: %v", err)
		}
		if len(cat.Scripts) != 1 {
			t.Fatalf("len(Scripts) = %d, want 1", len(cat.Scripts))
		}
		want := "\tcol1\tcol2\n\t\nafter"
		if cat.Scripts[0].Text != want {
			t.Errorf("block scalar text = %q, want %q", cat.Scripts[0].Text, want)
		}
	})

	t.Run("ErrorAfterDeltasFiresWhenStepHasFewerOrEqualDeltas", func(t *testing.T) {
		cat := &fake.Catalog{
			Scripts: []fake.Script{
				{
					Name:   "short",
					Text:   "ok",
					Deltas: []string{"ok"},
				},
			},
		}
		// Step emits 2 deltas total (1 text + 1 usage); test both exact (n == 2) and larger (n == 10).
		for _, n := range []int{2, 10} {
			drv := fake.New(
				fake.WithCatalog(cat),
				fake.WithScript("short"),
				fake.WithErrorAfterDeltas(n, engine.ErrNoCredit),
			)
			out := make(chan ports.Delta, 8)
			msg, err := drv.Stream(context.Background(), ports.TurnRequest{Model: "fake-fast"}, out)
			if !errors.Is(err, engine.ErrNoCredit) {
				t.Fatalf("n=%d: Stream() err = %v, want engine.ErrNoCredit", n, err)
			}
			if msg != nil {
				t.Errorf("n=%d: Stream() msg = %+v, want nil", n, msg)
			}
			count := 0
			for range out {
				count++
			}
			if count != 2 {
				t.Errorf("n=%d: emitted %d deltas before returning error, want 2", n, count)
			}
		}
	})

	t.Run("YAMLKeepChompBlockScalarAtEOF", func(t *testing.T) {
		// Standard newline-terminated YAML file must not inject an extra trailing newline at EOF.
		singleEOF := "scripts:\n  - name: keep-eof\n    text: |+\n      hello\n"
		cat, err := fake.LoadCatalog(strings.NewReader(singleEOF))
		if err != nil {
			t.Fatalf("LoadCatalog(singleEOF): %v", err)
		}
		if got := cat.Scripts[0].Text; got != "hello\n" {
			t.Errorf("singleEOF |+ text = %q, want %q", got, "hello\n")
		}

		// Explicit blank line before EOF preserves both newlines.
		blankBeforeEOF := "scripts:\n  - name: keep-eof-blank\n    text: |+\n      hello\n\n"
		cat2, err := fake.LoadCatalog(strings.NewReader(blankBeforeEOF))
		if err != nil {
			t.Fatalf("LoadCatalog(blankBeforeEOF): %v", err)
		}
		if got := cat2.Scripts[0].Text; got != "hello\n\n" {
			t.Errorf("blankBeforeEOF |+ text = %q, want %q", got, "hello\n\n")
		}
	})
}
