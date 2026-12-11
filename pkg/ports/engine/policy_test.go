package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

func TestPolicyAllowAllAndScripted(t *testing.T) {
	ctx := context.Background()

	// AllowAllPolicy allows every call and honors context cancellation.
	var allowAll ports.Policy = ports.AllowAllPolicy{}
	dec, err := allowAll.Decide(ctx, ports.PolicyRequest{
		Call: ports.ToolCall{ID: "c1", Name: "echo", Arguments: json.RawMessage(`{"text":"hi"}`)},
		Kind: ports.ActionKindRead,
	})
	if err != nil {
		t.Fatalf("AllowAllPolicy.Decide err: %v", err)
	}
	if dec.Outcome != ports.PolicyOutcomeAllow {
		t.Errorf("AllowAllPolicy outcome = %q, want %q", dec.Outcome, ports.PolicyOutcomeAllow)
	}

	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := allowAll.Decide(canceledCtx, ports.PolicyRequest{}); !errors.Is(err, context.Canceled) {
		t.Errorf("AllowAllPolicy cancelled err = %v, want context.Canceled", err)
	}

	// ScriptedPolicy resolves step queue -> per-tool override -> fail-closed default.
	sp := ports.NewScriptedPolicy(
		ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow, RuleID: "r1"},
		ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny, RuleID: "hard_block", Reason: "blocked"},
	)
	sp.SetToolDecision("send_note", ports.PolicyDecision{Outcome: ports.PolicyOutcomeAsk, Kind: ports.ActionKindSend})

	d1, err := sp.Decide(ctx, ports.PolicyRequest{Call: ports.ToolCall{Name: "echo"}})
	if err != nil || d1.Outcome != ports.PolicyOutcomeAllow || d1.RuleID != "r1" {
		t.Fatalf("step 1 = (%+v, %v), want allow r1", d1, err)
	}
	d2, err := sp.Decide(ctx, ports.PolicyRequest{Call: ports.ToolCall{Name: "shell"}})
	if err != nil || d2.Outcome != ports.PolicyOutcomeDeny || d2.Reason != "blocked" {
		t.Fatalf("step 2 = (%+v, %v), want deny blocked", d2, err)
	}
	d3, err := sp.Decide(ctx, ports.PolicyRequest{Call: ports.ToolCall{Name: "send_note"}})
	if err != nil || d3.Outcome != ports.PolicyOutcomeAsk || d3.Kind != ports.ActionKindSend {
		t.Fatalf("tool override = (%+v, %v), want ask send", d3, err)
	}
	d4, err := sp.Decide(ctx, ports.PolicyRequest{Call: ports.ToolCall{Name: "unknown_tool"}})
	if err != nil || d4.Outcome != ports.PolicyOutcomeAsk {
		t.Fatalf("default fallback = (%+v, %v), want fail-closed ask", d4, err)
	}
	if got := len(sp.Requests()); got != 4 {
		t.Errorf("recorded requests = %d, want 4", got)
	}

	boom := errors.New("policy eval failed")
	sp.Enqueue(ports.ScriptedPolicyStep{Err: boom})
	if _, err := sp.Decide(ctx, ports.PolicyRequest{}); !errors.Is(err, boom) {
		t.Fatalf("injected error = %v, want %v", err, boom)
	}
}

func TestApprovalsAllowAllScriptedAndInteractive(t *testing.T) {
	ctx := context.Background()

	// AllowAllApprovals immediately permits Await.
	var allowAll ports.Approvals = ports.AllowAllApprovals{}
	ans, err := allowAll.Await(ctx, ports.ApprovalRequest{ID: "a1"})
	if err != nil {
		t.Fatalf("AllowAllApprovals.Await err: %v", err)
	}
	if !ans.Allowed || ans.Kind != ports.ApprovalAllowOnce {
		t.Errorf("AllowAllApprovals answer = %+v, want allowed allow_once", ans)
	}
	if err := allowAll.Answer(ctx, "a1", ans); err != nil {
		t.Errorf("AllowAllApprovals.Answer err: %v", err)
	}

	// Pre-scripted approvals return queued answers in order and normalize Allowed from Kind.
	sa := ports.NewScriptedApprovals(
		ports.ApprovalAnswer{Kind: ports.ApprovalAllowConversation, AnsweredBy: "owner@acme.test"},
		ports.ApprovalAnswer{Kind: ports.ApprovalDeny, AnsweredBy: "owner@acme.test", Note: "not now"},
	)
	a1, err := sa.Await(ctx, ports.ApprovalRequest{ID: "card-1"})
	if err != nil || !a1.Allowed || a1.Kind != ports.ApprovalAllowConversation || a1.ApprovalID != "card-1" {
		t.Fatalf("first scripted approval = (%+v, %v)", a1, err)
	}
	a2, err := sa.Await(ctx, ports.ApprovalRequest{ID: "card-2"})
	if err != nil || a2.Allowed || a2.Kind != ports.ApprovalDeny || a2.Note != "not now" {
		t.Fatalf("second scripted approval = (%+v, %v)", a2, err)
	}

	// Interactive parking: Await blocks until Answer resolves it.
	done := make(chan ports.ApprovalAnswer, 1)
	errCh := make(chan error, 1)
	go func() {
		res, err := sa.Await(ctx, ports.ApprovalRequest{ID: "card-live", Summary: "Send email"})
		if err != nil {
			errCh <- err
			return
		}
		done <- res
	}()

	deadline := time.Now().Add(2 * time.Second)
	for len(sa.PendingIDs()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for interactive approval to park")
		}
		time.Sleep(5 * time.Millisecond)
	}

	if err := sa.Answer(ctx, "card-live", ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce}); err != nil {
		t.Fatalf("Answer(card-live) err: %v", err)
	}
	select {
	case res := <-done:
		if !res.Allowed || res.ApprovalID != "card-live" {
			t.Errorf("interactive answer = %+v, want allowed card-live", res)
		}
	case err := <-errCh:
		t.Fatalf("interactive Await err: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Await to return after Answer")
	}

	// Duplicate answer returns ErrApprovalAlreadyAnswered; unknown ID returns ErrApprovalNotFound.
	if err := sa.Answer(ctx, "card-live", ports.ApprovalAnswer{Kind: ports.ApprovalDeny}); !errors.Is(err, ports.ErrApprovalAlreadyAnswered) {
		t.Errorf("duplicate Answer err = %v, want ErrApprovalAlreadyAnswered", err)
	}
	if err := sa.Answer(ctx, "card-missing", ports.ApprovalAnswer{Kind: ports.ApprovalDeny}); !errors.Is(err, ports.ErrApprovalNotFound) {
		t.Errorf("missing Answer err = %v, want ErrApprovalNotFound", err)
	}

	// Cancelled interactive Await returns context.Canceled and cleans up pending state.
	cancelCtx, cancel := context.WithCancel(ctx)
	go func() {
		time.Sleep(15 * time.Millisecond)
		cancel()
	}()
	if _, err := sa.Await(cancelCtx, ports.ApprovalRequest{ID: "card-cancel"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Await err = %v, want context.Canceled", err)
	}
	for _, id := range sa.PendingIDs() {
		if id == "card-cancel" {
			t.Error("cancelled approval remained in PendingIDs")
		}
	}

	// Pre-scripted Await marks req.ID as answered, so subsequent Answer or Await returns ErrApprovalAlreadyAnswered.
	if err := sa.Answer(ctx, "card-1", ports.ApprovalAnswer{Kind: ports.ApprovalDeny}); !errors.Is(err, ports.ErrApprovalAlreadyAnswered) {
		t.Errorf("Answer on pre-scripted card-1 err = %v, want ErrApprovalAlreadyAnswered", err)
	}
	sa.Enqueue(ports.ScriptedApprovalStep{Answer: ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce}})
	if _, err := sa.Await(ctx, ports.ApprovalRequest{ID: "card-1"}); !errors.Is(err, ports.ErrApprovalAlreadyAnswered) {
		t.Errorf("duplicate Await on answered card-1 err = %v, want ErrApprovalAlreadyAnswered", err)
	}
	// Duplicate Await must not have consumed the enqueued step.
	freshAns, err := sa.Await(ctx, ports.ApprovalRequest{ID: "card-fresh"})
	if err != nil || !freshAns.Allowed {
		t.Fatalf("expected enqueued step to remain available for card-fresh, got (%+v, %v)", freshAns, err)
	}

	// Concurrent duplicate Await on an already-parked ID returns ErrApprovalDuplicateID without clobbering.
	parkedDone := make(chan ports.ApprovalAnswer, 1)
	go func() {
		res, _ := sa.Await(ctx, ports.ApprovalRequest{ID: "card-dup"})
		parkedDone <- res
	}()
	deadline = time.Now().Add(2 * time.Second)
	for {
		found := false
		for _, id := range sa.PendingIDs() {
			if id == "card-dup" {
				found = true
				break
			}
		}
		if found {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for card-dup to park")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := sa.Await(ctx, ports.ApprovalRequest{ID: "card-dup"}); !errors.Is(err, ports.ErrApprovalDuplicateID) {
		t.Fatalf("duplicate parked Await err = %v, want ErrApprovalDuplicateID", err)
	}
	if err := sa.Answer(ctx, "card-dup", ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce}); err != nil {
		t.Fatalf("Answer(card-dup) err: %v", err)
	}
	select {
	case res := <-parkedDone:
		if !res.Allowed || res.ApprovalID != "card-dup" {
			t.Errorf("parked Await got %+v, want allowed card-dup", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("original parked Await did not receive answer")
	}
}

func TestPolicyAndApprovalRequestsAreDeepCopied(t *testing.T) {
	ctx := context.Background()

	sp := ports.NewScriptedPolicy(ports.PolicyDecision{Outcome: ports.PolicyOutcomeAllow})
	pReq := ports.PolicyRequest{
		Call:       ports.ToolCall{ID: "c1", Name: "send_note", Arguments: json.RawMessage(`{"to":"dana@example.com"}`)},
		Recipients: []string{"dana@example.com"},
		Metadata:   map[string]string{"env": "local"},
	}
	if _, err := sp.Decide(ctx, pReq); err != nil {
		t.Fatalf("Decide: %v", err)
	}
	pReq.Call.Arguments[0] = 'X'
	pReq.Recipients[0] = "mutated@example.com"
	pReq.Metadata["env"] = "mutated"

	pSnap := sp.Requests()
	if pSnap[0].Call.Arguments[0] != '{' || pSnap[0].Recipients[0] != "dana@example.com" || pSnap[0].Metadata["env"] != "local" {
		t.Fatalf("ScriptedPolicy mutated by caller: %+v", pSnap[0])
	}
	pSnap[0].Metadata["env"] = "snap"
	if sp.Requests()[0].Metadata["env"] != "local" {
		t.Fatalf("ScriptedPolicy mutated via snapshot")
	}

	sa := ports.NewScriptedApprovals(ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce})
	aReq := ports.ApprovalRequest{
		ID:       "card-copy",
		Call:     ports.ToolCall{ID: "c1", Name: "send_note", Arguments: json.RawMessage(`{"to":"dana@example.com"}`)},
		Metadata: map[string]string{"channel": "email"},
	}
	if _, err := sa.Await(ctx, aReq); err != nil {
		t.Fatalf("Await: %v", err)
	}
	aReq.Call.Arguments[0] = 'X'
	aReq.Metadata["channel"] = "mutated"

	aSnap := sa.Requests()
	if aSnap[0].Call.Arguments[0] != '{' || aSnap[0].Metadata["channel"] != "email" {
		t.Fatalf("ScriptedApprovals mutated by caller: %+v", aSnap[0])
	}
	aSnap[0].Metadata["channel"] = "snap"
	if sa.Requests()[0].Metadata["channel"] != "email" {
		t.Fatalf("ScriptedApprovals mutated via snapshot")
	}
}

func TestActionKindsApprovalKindsAndEngineErrors(t *testing.T) {
	alwaysAsk := []ports.ActionKind{
		ports.ActionKindPay,
		ports.ActionKindSend,
		ports.ActionKindPublish,
		ports.ActionKindDelete,
		ports.ActionKindShare,
		ports.ActionKindCredentialChange,
		ports.ActionKindAccountSetting,
	}
	for _, k := range alwaysAsk {
		if !k.AlwaysAsks() {
			t.Errorf("ActionKind(%q).AlwaysAsks() = false, want true", k)
		}
	}
	for _, k := range []ports.ActionKind{ports.ActionKindRead, ports.ActionKindChange, ports.ActionKindExec} {
		if k.AlwaysAsks() {
			t.Errorf("ActionKind(%q).AlwaysAsks() = true, want false", k)
		}
	}

	if !ports.ApprovalAllowOnce.Allowed() || !ports.ApprovalAllowConversation.Allowed() || !ports.ApprovalAllowAlways.Allowed() {
		t.Error("allow answer kinds must report Allowed() == true")
	}
	if ports.ApprovalDeny.Allowed() || ports.ApprovalAnswerKind("").Allowed() {
		t.Error("deny or empty answer kind must report Allowed() == false")
	}

	rl := &engine.RateLimitError{RetryAfter: 5 * time.Second, Message: "quota exceeded"}
	if !errors.Is(rl, engine.ErrRateLimited) {
		t.Error("RateLimitError must unwrap to engine.ErrRateLimited")
	}
	if rl.Error() == "" {
		t.Error("RateLimitError.Error() must be non-empty")
	}
	for _, sentinel := range []error{
		engine.ErrAuth,
		engine.ErrRateLimited,
		engine.ErrNoToolSupport,
		engine.ErrNoCredit,
		engine.ErrDisabled,
	} {
		if sentinel == nil || sentinel.Error() == "" {
			t.Errorf("engine sentinel error must be non-nil and non-empty")
		}
	}
}

func TestScriptedApprovalsConcurrentAnswerAndDuplicateAwait(t *testing.T) {
	ctx := context.Background()
	sa := ports.NewScriptedApprovals()

	for i := 0; i < 64; i++ {
		id := fmt.Sprintf("race-card-%d", i)
		parked := make(chan struct{})
		origDone := make(chan error, 1)
		go func() {
			close(parked)
			ans, err := sa.Await(ctx, ports.ApprovalRequest{ID: id})
			if err != nil {
				origDone <- err
				return
			}
			if !ans.Allowed || ans.ApprovalID != id {
				origDone <- fmt.Errorf("unexpected answer %+v", ans)
				return
			}
			origDone <- nil
		}()
		<-parked

		// Wait until the approval is parked so Answer and duplicate Await race directly.
		deadline := time.Now().Add(2 * time.Second)
		for {
			found := false
			for _, pid := range sa.PendingIDs() {
				if pid == id {
					found = true
					break
				}
			}
			if found {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("iter %d: timed out waiting for %s to park", i, id)
			}
			time.Sleep(time.Millisecond)
		}

		start := make(chan struct{})
		var wg sync.WaitGroup
		wg.Add(3)

		go func() {
			defer wg.Done()
			<-start
			if err := sa.Answer(ctx, id, ports.ApprovalAnswer{Kind: ports.ApprovalAllowOnce}); err != nil {
				t.Errorf("iter %d: Answer(%s) err = %v", i, id, err)
			}
		}()

		for j := 0; j < 2; j++ {
			go func() {
				defer wg.Done()
				<-start
				_, err := sa.Await(ctx, ports.ApprovalRequest{ID: id})
				if !errors.Is(err, ports.ErrApprovalDuplicateID) && !errors.Is(err, ports.ErrApprovalAlreadyAnswered) {
					t.Errorf("iter %d: duplicate Await(%s) err = %v, want ErrApprovalDuplicateID or ErrApprovalAlreadyAnswered", i, id, err)
				}
			}()
		}

		close(start)
		wg.Wait()

		if err := <-origDone; err != nil {
			t.Fatalf("iter %d: original Await(%s) failed: %v", i, id, err)
		}
	}
}
