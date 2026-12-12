package loop

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	// ErrQueueClosed is returned by Queue.Enqueue after Queue.Close has begun.
	ErrQueueClosed = errors.New("loop: queue closed")
)

// Executor executes a single run. *Runner implements Executor.
type Executor interface {
	Execute(ctx context.Context, run *Run) (*RunResult, error)
}

// cancelledEmitter is an optional interface implemented by *Runner so runs cancelled while
// still waiting in a conversation queue still persist a run.cancelled event.
type cancelledEmitter interface {
	emitQueuedCancellation(ctx context.Context, run *Run, reason string)
}

// RunHandle tracks a run submitted to a Queue.
type RunHandle struct {
	RunID string

	done chan struct{}
	res  *RunResult
	err  error
}

// Done returns a channel that closes once the run reaches a terminal state.
func (h *RunHandle) Done() <-chan struct{} {
	return h.done
}

// Wait blocks until the run completes or ctx is cancelled.
func (h *RunHandle) Wait(ctx context.Context) (*RunResult, error) {
	select {
	case <-h.done:
		return h.res, h.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

type queuedRun struct {
	run     *Run
	account string
	convKey string
	ctx     context.Context
	cancel  context.CancelFunc
	handle  *RunHandle
	status  RunStatus
}

type convWorker struct {
	pending []*queuedRun
	active  *queuedRun
	running bool
}

// Queue serializes runs per conversation (at most one active run per conversation at a time),
// allows any number of distinct conversations to execute concurrently, and supports cancelling
// either queued or actively executing runs by run_id. Failed runs are never retried.
type Queue struct {
	exec Executor

	mu     sync.Mutex
	convs  map[string]*convWorker
	runs   map[string]*queuedRun
	closed bool
	wg     sync.WaitGroup
}

// NewQueue creates a per-conversation serialized run queue backed by exec.
func NewQueue(exec Executor) *Queue {
	return &Queue{
		exec:  exec,
		convs: make(map[string]*convWorker),
		runs:  make(map[string]*queuedRun),
	}
}

// Enqueue schedules run for execution in its conversation's FIFO lane. Runs belonging to
// different conversations (or different tenant accounts) execute in parallel immediately.
func (q *Queue) Enqueue(ctx context.Context, run *Run) (*RunHandle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if q == nil || q.exec == nil {
		return nil, fmt.Errorf("%w: queue executor is required", ports.ErrInvalidInput)
	}
	if run == nil {
		return nil, fmt.Errorf("%w: run is required", ErrInvalidRun)
	}
	runID := strings.TrimSpace(run.ID)
	if runID == "" {
		return nil, fmt.Errorf("%w: run.ID is required", ErrInvalidRun)
	}
	convID := strings.TrimSpace(run.ConversationID)
	if convID == "" {
		return nil, fmt.Errorf("%w: run.ConversationID is required", ErrInvalidRun)
	}
	accountID, err := resolveAccountID(ctx, run.AccountID)
	if err != nil {
		return nil, err
	}

	// Preserve trace and tenant values from the caller while decoupling run lifetime from an
	// ephemeral request context; explicit Cancel(runID) or Queue.Close terminates runCtx.
	baseCtx := ports.WithAccount(context.WithoutCancel(ctx), accountID)
	runCtx, cancel := context.WithCancel(baseCtx)

	handle := &RunHandle{
		RunID: runID,
		done:  make(chan struct{}),
	}
	key := conversationKey(accountID, convID)
	entry := &queuedRun{
		run:     run,
		account: accountID,
		convKey: key,
		ctx:     runCtx,
		cancel:  cancel,
		handle:  handle,
		status:  StatusQueued,
	}

	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		cancel()
		return nil, ErrQueueClosed
	}
	if existing, exists := q.runs[runID]; exists && !existing.status.IsTerminal() {
		q.mu.Unlock()
		cancel()
		return nil, fmt.Errorf("%w: run %q is already active", ports.ErrConflict, runID)
	}

	q.runs[runID] = entry
	cw, ok := q.convs[key]
	if !ok {
		cw = &convWorker{}
		q.convs[key] = cw
	}
	cw.pending = append(cw.pending, entry)
	startWorker := !cw.running
	if startWorker {
		cw.running = true
		q.wg.Add(1)
	}
	q.mu.Unlock()

	if startWorker {
		go q.runConversation(key, cw)
	}
	return handle, nil
}

// Cancel cancels a queued or actively executing run by run_id and reports whether a non-terminal
// run was found and signalled.
func (q *Queue) Cancel(runID string) bool {
	if q == nil || strings.TrimSpace(runID) == "" {
		return false
	}

	q.mu.Lock()
	entry, ok := q.runs[runID]
	if !ok || entry.status.IsTerminal() {
		q.mu.Unlock()
		return false
	}

	if entry.status == StatusQueued {
		// Remove directly from the conversation's pending slice so cancellation finishes
		// immediately without waiting behind an earlier slow run in the same conversation.
		if cw, exists := q.convs[entry.convKey]; exists {
			for i, p := range cw.pending {
				if p == entry {
					cw.pending = append(cw.pending[:i], cw.pending[i+1:]...)
					break
				}
			}
		}
		entry.status = StatusCancelled
		q.mu.Unlock()

		entry.cancel()
		if emitter, ok := q.exec.(cancelledEmitter); ok {
			emitter.emitQueuedCancellation(entry.ctx, entry.run, "cancelled_while_queued")
		}
		entry.handle.res = &RunResult{
			RunID:  entry.run.ID,
			Status: StatusCancelled,
		}
		entry.handle.err = fmt.Errorf("%w: %w", ErrRunCancelled, context.Canceled)
		close(entry.handle.done)
		return true
	}

	// Currently running: cancel its execution context and let the worker finalize the handle.
	cancel := entry.cancel
	q.mu.Unlock()

	cancel()
	return true
}

// Status returns the current lifecycle state of runID if known to the queue.
func (q *Queue) Status(runID string) (RunStatus, bool) {
	if q == nil {
		return "", false
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	entry, ok := q.runs[runID]
	if !ok {
		return "", false
	}
	return entry.status, true
}

// Close stops accepting new runs, cancels all queued and running runs, and waits for every
// active conversation worker to exit or until ctx expires.
func (q *Queue) Close(ctx context.Context) error {
	if q == nil {
		return nil
	}

	var toCancel []string
	q.mu.Lock()
	q.closed = true
	for id, entry := range q.runs {
		if !entry.status.IsTerminal() {
			toCancel = append(toCancel, id)
		}
	}
	q.mu.Unlock()

	for _, id := range toCancel {
		q.Cancel(id)
	}

	done := make(chan struct{})
	go func() {
		q.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (q *Queue) runConversation(key string, cw *convWorker) {
	defer q.wg.Done()

	for {
		q.mu.Lock()
		if len(cw.pending) == 0 {
			cw.running = false
			cw.active = nil
			delete(q.convs, key)
			q.mu.Unlock()
			return
		}
		entry := cw.pending[0]
		cw.pending[0] = nil
		cw.pending = cw.pending[1:]
		entry.status = StatusRunning
		cw.active = entry
		q.mu.Unlock()

		res, err := q.exec.Execute(entry.ctx, entry.run)
		entry.cancel()

		finalStatus := deriveFinalStatus(res, err)
		if res == nil {
			res = &RunResult{
				RunID:  entry.run.ID,
				Status: finalStatus,
			}
		}

		q.mu.Lock()
		entry.status = finalStatus
		cw.active = nil
		q.mu.Unlock()

		entry.handle.res = res
		entry.handle.err = err
		close(entry.handle.done)
	}
}

func deriveFinalStatus(res *RunResult, err error) RunStatus {
	if res != nil && res.Status != "" {
		return res.Status
	}
	if errors.Is(err, ErrRunCancelled) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return StatusCancelled
	}
	if err != nil {
		return StatusFailed
	}
	return StatusDone
}

func conversationKey(accountID, conversationID string) string {
	return accountID + "\x00" + conversationID
}
