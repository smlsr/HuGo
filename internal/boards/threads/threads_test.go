package threads_test

import (
	"errors"
	"testing"

	"github.com/hugo-ai/hugo/internal/boards/threads"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// AC2: Task topic state machine accepts valid moves, rejects illegal moves with ErrBadMove (409 board_bad_move),
// validates acyclic needs (max 10), enforces open task ceiling, and refuses nested task topics.
func TestAC2_TopicStateMachineAndTaskConstraints(t *testing.T) {
	// Question lifecycle: open -> answered -> closed.
	if err := threads.ValidateTransition("question", "open", "answered"); err != nil {
		t.Fatalf("question open->answered: %v", err)
	}
	if err := threads.ValidateTransition("question", "answered", "closed"); err != nil {
		t.Fatalf("question answered->closed: %v", err)
	}
	if err := threads.ValidateTransition("question", "open", "working"); !errors.Is(err, threads.ErrBadMove) {
		t.Fatalf("question open->working err = %v, want ErrBadMove", err)
	}

	// Task lifecycle: waiting -> ready -> working -> done; illegal done -> working returns ErrBadMove.
	if err := threads.ValidateTransition("task", "waiting", "ready"); err != nil {
		t.Fatalf("task waiting->ready: %v", err)
	}
	if err := threads.ValidateTransition("task", "ready", "working"); err != nil {
		t.Fatalf("task ready->working: %v", err)
	}
	if err := threads.ValidateTransition("task", "working", "done"); err != nil {
		t.Fatalf("task working->done: %v", err)
	}
	if err := threads.ValidateTransition("task", "done", "working"); !errors.Is(err, threads.ErrBadMove) {
		t.Fatalf("task done->working err = %v, want ErrBadMove", err)
	}
	if err := threads.ValidateTransition("task", "waiting", "done"); !errors.Is(err, threads.ErrBadMove) {
		t.Fatalf("task waiting->done err = %v, want ErrBadMove", err)
	}

	// Acyclic needs check (max 10).
	graph := map[string][]string{
		"t1": {},
		"t2": {"t1"},
	}
	if err := threads.ValidateNeeds("t3", []string{"t2"}, graph); err != nil {
		t.Fatalf("valid acyclic needs: %v", err)
	}
	if err := threads.ValidateNeeds("t1", []string{"t2"}, graph); !errors.Is(err, threads.ErrNeedsCycle) {
		t.Fatalf("cyclic needs err = %v, want ErrNeedsCycle", err)
	}
	tooMany := []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j", "k"}
	if err := threads.ValidateNeeds("t4", tooMany, graph); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("11 needs err = %v, want ErrInvalidInput", err)
	}

	// Open task ceiling (200 default).
	if err := threads.CheckOpenTaskCeiling(200, 0); !errors.Is(err, threads.ErrTooManyOpenTasks) {
		t.Fatalf("ceiling 200 err = %v, want ErrTooManyOpenTasks", err)
	}

	// Nested task topic refused.
	if err := threads.CheckNoNestedTask("task", "task"); !errors.Is(err, threads.ErrNestedTaskTopic) {
		t.Fatalf("nested task err = %v, want ErrNestedTaskTopic", err)
	}
}
