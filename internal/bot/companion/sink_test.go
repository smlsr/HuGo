package companion

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/bot/eventlog"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

type recordingSink struct {
	mu      sync.Mutex
	reqs    []eventlog.AppendRequest
	errNext error
}

func (r *recordingSink) Append(_ context.Context, req eventlog.AppendRequest) (gen.EventEnvelope, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.errNext != nil {
		return gen.EventEnvelope{}, r.errNext
	}
	r.reqs = append(r.reqs, req)
	return gen.EventEnvelope{Type: req.Event.Type(), RunID: req.RunID}, nil
}

func (r *recordingSink) Count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.reqs)
}

type countingMessageRepo struct {
	ports.MessageRepo[app.MessageRecord]
	puts    atomic.Int64
	deletes atomic.Int64
}

func (c *countingMessageRepo) Put(ctx context.Context, item app.MessageRecord) error {
	c.puts.Add(1)
	return c.MessageRepo.Put(ctx, item)
}

func (c *countingMessageRepo) Delete(ctx context.Context, id string) error {
	c.deletes.Add(1)
	return c.MessageRepo.Delete(ctx, id)
}

func TestR3_SinkSuppressesAllRunScopedEventsAfterTerminalClaim(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-r3")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 22, 0, 0, 0, time.UTC))

	inner := &recordingSink{}
	act := &Activator{
		accountID: "acct-r3",
		clock:     clk,
		runLocks:  make(map[string]*runLockEntry),
		finalized: make(map[string]*finalizedRunEntry),
	}
	sink := &companionPersistingEventSink{activator: act, inner: inner}

	const runID = "run-r3-all-events"
	ready, _, claimed := act.claimRunTerminal(runID, loop.StatusCancelled)
	if !claimed {
		t.Fatal("claimRunTerminal failed")
	}
	close(ready)

	events := []gen.HugoEvent{
		gen.RunStartedEvent{RunID: runID, Status: "running"},
		&gen.RunStartedEvent{RunID: runID, Status: "running"},
		gen.RunDeltaEvent{RunID: runID, Kind: "text", Text: "late delta"},
		&gen.RunDeltaEvent{RunID: runID, Kind: "text", Text: "late delta ptr"},
		gen.MessageCreatedEvent{ID: "msg-late-1", Role: "assistant", RunID: runID, ConversationID: "conv-1"},
		&gen.MessageCreatedEvent{ID: "msg-late-2", Role: "assistant", RunID: runID, ConversationID: "conv-1"},
		gen.ToolStartedEvent{CallID: "c1", Tool: "box__job", Kind: "read", Summary: "s", Decision: "allow"},
		&gen.ToolStartedEvent{CallID: "c2", Tool: "box__job", Kind: "read", Summary: "s", Decision: "allow"},
		gen.ToolFinishedEvent{CallID: "c1", Tool: "box__job", Kind: "read", Summary: "s", Decision: "allow", Outcome: "error"},
		&gen.ToolFinishedEvent{CallID: "c2", Tool: "box__job", Kind: "read", Summary: "s", Decision: "allow", Outcome: "error"},
		gen.ApprovalRequestedEvent{ID: "ap1", Kind: "exec", Summary: "approve"},
		&gen.ApprovalRequestedEvent{ID: "ap2", Kind: "exec", Summary: "approve"},
		gen.ApprovalAnsweredEvent{ID: "ap1", Kind: "exec", Summary: "approve", Answer: "allow"},
		&gen.ApprovalAnsweredEvent{ID: "ap2", Kind: "exec", Summary: "approve", Answer: "deny"},
		gen.QuestionAskedEvent{ID: "q1", Kind: "ask_user", Prompt: "which?"},
		&gen.QuestionAskedEvent{ID: "q2", Kind: "ask_user", Prompt: "which?"},
		gen.QuestionAnsweredEvent{ID: "q1", Kind: "ask_user", Selected: "a"},
		&gen.QuestionAnsweredEvent{ID: "q2", Kind: "ask_user", Selected: "b"},
		gen.AuditAppendedEvent{ID: "aud1", Action: "box__job", Outcome: "allow"},
		&gen.AuditAppendedEvent{ID: "aud2", Action: "box__job", Outcome: "allow"},
		gen.MemoryChangedEvent{Path: "MEMORY.md", Rev: 2, Operation: "write"},
		gen.SkillScriptExecutedEvent{SkillID: "sk1", ScriptPath: "run.sh", ScriptSha256: "abc", Runtime: "bash", Decision: "allow"},
		gen.RunFinishedEvent{RunID: runID, Status: "done"},
		gen.RunFailedEvent{RunID: runID, Status: "failed"},
		gen.RunCancelledEvent{RunID: runID, Status: "cancelled"},
		gen.RunInterruptedEvent{RunID: runID, Status: "interrupted"},
	}

	for _, ev := range events {
		if _, err := sink.Append(ctx, eventlog.AppendRequest{
			BotID:          "atlas",
			ConversationID: "conv-1",
			RunID:          runID,
			Event:          ev,
		}); err != nil {
			t.Fatalf("suppressed Append(%T) returned unexpected error: %v", ev, err)
		}
	}
	if got := inner.Count(); got != 0 {
		t.Fatalf("inner sink received %d events for finalized run, want 0: %+v", got, inner.reqs)
	}

	// Unrelated (non-run-scoped or different run) events MUST still pass through.
	if _, err := sink.Append(ctx, eventlog.AppendRequest{
		BotID: "atlas",
		RunID: "run-r3-other",
		Event: gen.ToolFinishedEvent{CallID: "c9", Tool: "box__job", Kind: "read", Summary: "ok", Decision: "allow", Outcome: "ok"},
	}); err != nil {
		t.Fatalf("unrelated run Append failed: %v", err)
	}
	if got := inner.Count(); got != 1 {
		t.Fatalf("inner sink count after unrelated run event = %d, want 1", got)
	}

	// Bugbot R4: when ctx is cancelled on a finalized run, non-terminal Append
	// MUST propagate ctx.Err() instead of swallowing it as nil (while still
	// suppressing inner.Append and SQLite mirroring).
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	for _, ev := range []gen.HugoEvent{
		gen.AuditAppendedEvent{ID: "aud-cancel", Action: "box__side_effect", Outcome: "allowed"},
		gen.ToolStartedEvent{CallID: "c-cancel", Tool: "box__side_effect", Kind: "exec", Summary: "s", Decision: "allow"},
		gen.MessageCreatedEvent{ID: "msg-cancel", Role: "assistant", RunID: runID, ConversationID: "conv-1"},
		gen.RunStartedEvent{RunID: runID, Status: "running"},
		gen.RunDeltaEvent{RunID: runID, Kind: "text", Text: "cancelled delta"},
	} {
		if _, err := sink.Append(cancelledCtx, eventlog.AppendRequest{
			BotID:          "atlas",
			ConversationID: "conv-1",
			RunID:          runID,
			Event:          ev,
		}); !errors.Is(err, context.Canceled) {
			t.Fatalf("Append(%T) on finalized run with cancelled ctx returned err=%v, want context.Canceled", ev, err)
		}
	}
	if got := inner.Count(); got != 1 {
		t.Fatalf("inner sink received events on cancelled finalized run: got %d, want 1", got)
	}
}

func TestR3_SinkChecksCtxBeforeMirroringAndRollsBackRejectedMessage(t *testing.T) {
	ctx := ports.WithAccount(context.Background(), "acct-r3")
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 22, 5, 0, 0, time.UTC))

	store, err := app.OpenSQLiteStore(ctx, filepath.Join(t.TempDir(), "sink.db"), nil)
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	if err := store.Repos().Bots.Put(ctx, app.BotRecord{
		ID:        "atlas",
		AccountID: "acct-r3",
		Name:      "Atlas",
	}); err != nil {
		t.Fatalf("Bots.Put: %v", err)
	}
	if err := store.Repos().Conversations.Put(ctx, app.ConversationRecord{
		ID:        "conv-r3-sink",
		AccountID: "acct-r3",
		BotID:     "atlas",
		Kind:      "direct",
	}); err != nil {
		t.Fatalf("Conversations.Put: %v", err)
	}
	if err := store.Repos().Runs.Put(ctx, app.RunRecord{
		ID:             "run-r3-sink",
		AccountID:      "acct-r3",
		BotID:          "atlas",
		ConversationID: "conv-r3-sink",
		Origin:         "user",
		Status:         string(loop.StatusQueued),
		StartedAt:      clk.Now().UTC(),
	}); err != nil {
		t.Fatalf("Runs.Put: %v", err)
	}

	msgSpy := &countingMessageRepo{MessageRepo: store.Repos().Messages}
	repos := store.Repos()
	repos.Messages = msgSpy

	inner := &recordingSink{}
	act := &Activator{
		accountID: "acct-r3",
		repos:     repos,
		clock:     clk,
		runLocks:  make(map[string]*runLockEntry),
		finalized: make(map[string]*finalizedRunEntry),
	}
	sink := &companionPersistingEventSink{activator: act, inner: inner}

	// 1. Pre-cancelled ctx MUST fail BEFORE mirroring into SQLite Messages or calling inner.Append.
	cancelledCtx, cancel := context.WithCancel(ctx)
	cancel()
	_, err = sink.Append(cancelledCtx, eventlog.AppendRequest{
		BotID:          "atlas",
		ConversationID: "conv-r3-sink",
		RunID:          "run-r3-sink",
		Event: gen.MessageCreatedEvent{
			ID:             "msg-cancelled-ctx",
			Role:           "assistant",
			Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "must never mirror"}},
			ConversationID: "conv-r3-sink",
			RunID:          "run-r3-sink",
		},
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Append err = %v, want context.Canceled", err)
	}
	if msgSpy.puts.Load() != 0 {
		t.Fatalf("expected 0 Messages.Put calls on pre-cancelled ctx, got %d", msgSpy.puts.Load())
	}
	if inner.Count() != 0 {
		t.Fatalf("expected 0 inner.Append calls on pre-cancelled ctx, got %d", inner.Count())
	}

	// 2. When inner.Append returns ErrStaleFence, freshly inserted SQLite message row MUST be deleted.
	inner.errNext = eventlog.ErrStaleFence
	_, err = sink.Append(ctx, eventlog.AppendRequest{
		BotID:          "atlas",
		ConversationID: "conv-r3-sink",
		RunID:          "run-r3-sink",
		Event: gen.MessageCreatedEvent{
			ID:             "msg-stale-fence",
			Role:           "assistant",
			Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "must roll back"}},
			ConversationID: "conv-r3-sink",
			RunID:          "run-r3-sink",
		},
	})
	if !errors.Is(err, eventlog.ErrStaleFence) {
		t.Fatalf("stale Append err = %v, want ErrStaleFence", err)
	}
	if msgSpy.deletes.Load() != 1 {
		t.Fatalf("expected 1 rollback Messages.Delete call, got %d", msgSpy.deletes.Load())
	}
	if _, getErr := store.Repos().Messages.Get(ctx, "msg-stale-fence"); !errors.Is(getErr, ports.ErrNotFound) {
		t.Fatalf("expected rolled-back message to be NotFound, got %v", getErr)
	}

	// 3. When inner.Append fails for an ALREADY-EXISTING message ID, prior row MUST be restored, NOT deleted.
	orig := app.MessageRecord{
		ID:             "msg-existing",
		AccountID:      "acct-r3",
		ConversationID: "conv-r3-sink",
		Role:           "assistant",
		BlocksJSON:     `[{"kind":"text","text":"original committed content"}]`,
		RunID:          "run-r3-sink",
		CreatedAt:      clk.Now().UTC(),
	}
	if err := store.Repos().Messages.Put(ctx, orig); err != nil {
		t.Fatalf("seed existing message: %v", err)
	}
	deletesBefore := msgSpy.deletes.Load()
	_, err = sink.Append(ctx, eventlog.AppendRequest{
		BotID:          "atlas",
		ConversationID: "conv-r3-sink",
		RunID:          "run-r3-sink",
		Event: gen.MessageCreatedEvent{
			ID:             "msg-existing",
			Role:           "assistant",
			Blocks:         []gen.EventMessageBlock{{Kind: "text", Text: "rejected overwrite"}},
			ConversationID: "conv-r3-sink",
			RunID:          "run-r3-sink",
		},
	})
	if !errors.Is(err, eventlog.ErrStaleFence) {
		t.Fatalf("existing msg Append err = %v, want ErrStaleFence", err)
	}
	if msgSpy.deletes.Load() != deletesBefore {
		t.Fatalf("existing message should be restored, not deleted (deletes %d -> %d)", deletesBefore, msgSpy.deletes.Load())
	}
	restored, err := store.Repos().Messages.Get(ctx, "msg-existing")
	if err != nil {
		t.Fatalf("Messages.Get(msg-existing): %v", err)
	}
	if restored.BlocksJSON != orig.BlocksJSON {
		t.Fatalf("existing message BlocksJSON = %q, want %q", restored.BlocksJSON, orig.BlocksJSON)
	}

	// 4. Non-terminal run transition (run.started) rejected by inner.Append MUST restore prior status ("queued").
	_, err = sink.Append(ctx, eventlog.AppendRequest{
		BotID:          "atlas",
		ConversationID: "conv-r3-sink",
		RunID:          "run-r3-sink",
		Event: gen.RunStartedEvent{
			RunID:  "run-r3-sink",
			Status: "running",
		},
	})
	if !errors.Is(err, eventlog.ErrStaleFence) {
		t.Fatalf("run.started Append err = %v, want ErrStaleFence", err)
	}
	runAfter, err := store.Repos().Runs.Get(ctx, "run-r3-sink")
	if err != nil {
		t.Fatalf("Runs.Get: %v", err)
	}
	if runAfter.Status != string(loop.StatusQueued) {
		t.Fatalf("rejected run.started left Runs.Status = %q, want %q", runAfter.Status, loop.StatusQueued)
	}
}
