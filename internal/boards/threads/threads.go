// Package threads implements CAP-BOT-ROOMS-05 board topic state machines,
// acyclic task dependency validation, open-task ceilings, and nested task refusal.
package threads

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// MaxNeedsPerTaskTopic caps the number of `needs` dependencies on a single task topic.
	MaxNeedsPerTaskTopic = 10

	// DefaultMaxOpenTaskTopics is the default HUGO_BOARD_MAX_OPEN_TASK_TOPICS cap.
	DefaultMaxOpenTaskTopics = 200
)

var (
	// ErrBadMove indicates an illegal topic state transition (mapped to HTTP 409 board_bad_move).
	ErrBadMove = fmt.Errorf("%w: illegal topic state transition", ports.ErrConflict)

	// ErrNeedsCycle indicates a cyclic `needs` dependency graph on task topics.
	ErrNeedsCycle = fmt.Errorf("%w: cyclic task topic dependency", ports.ErrInvalidInput)

	// ErrTooManyOpenTasks indicates the board reached HUGO_BOARD_MAX_OPEN_TASK_TOPICS.
	ErrTooManyOpenTasks = fmt.Errorf("%w: board open task topic ceiling reached", ports.ErrConflict)

	// ErrNestedTaskTopic indicates a task topic cannot spawn a child task topic directly.
	ErrNestedTaskTopic = fmt.Errorf("%w: cannot create a task topic inside a task topic", ports.ErrConflict)
)

// MaxOpenTaskTopics returns the configured HUGO_BOARD_MAX_OPEN_TASK_TOPICS limit (default 200).
func MaxOpenTaskTopics(boardOverride int) int {
	if boardOverride > 0 {
		return boardOverride
	}
	if raw := strings.TrimSpace(os.Getenv("HUGO_BOARD_MAX_OPEN_TASK_TOPICS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return DefaultMaxOpenTaskTopics
}

// ValidKind reports whether kind is one of the 5 canonical board topic kinds.
func ValidKind(kind string) bool {
	switch strings.TrimSpace(kind) {
	case "discussion", "question", "task", "data", "announcement":
		return true
	default:
		return false
	}
}

// InitialState returns the starting state for a newly created topic of kind.
func InitialState(kind string, needs []string) (string, error) {
	switch strings.TrimSpace(kind) {
	case "discussion", "data", "announcement", "question":
		return "open", nil
	case "task":
		if len(needs) > 0 {
			return "waiting", nil
		}
		return "ready", nil
	default:
		return "", fmt.Errorf("%w: unknown topic kind %q", ports.ErrInvalidInput, kind)
	}
}

// ValidateTransition enforces the per-kind topic state machine. Illegal transitions return ErrBadMove.
func ValidateTransition(kind, fromState, toState string) error {
	kind = strings.TrimSpace(kind)
	fromState = strings.TrimSpace(fromState)
	toState = strings.TrimSpace(toState)
	if fromState == toState {
		return nil
	}

	var allowed map[string][]string
	switch kind {
	case "discussion", "data", "announcement":
		allowed = map[string][]string{
			"open":     {"archived"},
			"archived": {"open"},
		}
	case "question":
		allowed = map[string][]string{
			"open":     {"answered", "closed", "archived"},
			"answered": {"closed", "open", "archived"},
			"closed":   {"open", "archived"},
			"archived": {"open"},
		}
	case "task":
		allowed = map[string][]string{
			"waiting":      {"ready", "cancelled"},
			"ready":        {"working", "waiting", "cancelled"},
			"working":      {"needs_person", "done", "failed", "cancelled", "ready"},
			"needs_person": {"working", "done", "failed", "cancelled"},
			"failed":       {"ready", "cancelled"},
			"done":         {"archived"},
			"cancelled":    {"archived"},
		}
	default:
		return fmt.Errorf("%w: unknown topic kind %q", ports.ErrInvalidInput, kind)
	}

	nexts := allowed[fromState]
	for _, n := range nexts {
		if n == toState {
			return nil
		}
	}
	return fmt.Errorf("%w: %s topic cannot transition from %q to %q", ErrBadMove, kind, fromState, toState)
}

// ValidateNeeds validates dependency count (<= 10), rejects self-dependency, and checks
// acyclicity against existing topic dependency edges in graph.
func ValidateNeeds(topicID string, needs []string, graph map[string][]string) error {
	if len(needs) > MaxNeedsPerTaskTopic {
		return fmt.Errorf("%w: task topic may have at most %d dependencies", ports.ErrInvalidInput, MaxNeedsPerTaskTopic)
	}
	topicID = strings.TrimSpace(topicID)
	seen := make(map[string]struct{}, len(needs))
	clean := make([]string, 0, len(needs))
	for _, dep := range needs {
		d := strings.TrimSpace(dep)
		if d == "" {
			continue
		}
		if topicID != "" && d == topicID {
			return fmt.Errorf("%w: topic %s cannot depend on itself", ErrNeedsCycle, topicID)
		}
		if _, dup := seen[d]; dup {
			continue
		}
		seen[d] = struct{}{}
		clean = append(clean, d)
	}
	if topicID == "" || len(clean) == 0 {
		return nil
	}

	// Build augmented adjacency list and check if topicID is reachable from any of its needs.
	adj := make(map[string][]string, len(graph)+1)
	for k, v := range graph {
		adj[k] = v
	}
	adj[topicID] = clean

	visited := make(map[string]bool)
	var dfs func(node string) bool
	dfs = func(node string) bool {
		if node == topicID {
			return true
		}
		if visited[node] {
			return false
		}
		visited[node] = true
		for _, nxt := range adj[node] {
			if dfs(strings.TrimSpace(nxt)) {
				return true
			}
		}
		return false
	}

	for _, dep := range clean {
		if dfs(dep) {
			return fmt.Errorf("%w: dependency %s introduces a cycle involving %s", ErrNeedsCycle, dep, topicID)
		}
	}
	return nil
}

// CheckOpenTaskCeiling enforces HUGO_BOARD_MAX_OPEN_TASK_TOPICS.
func CheckOpenTaskCeiling(currentOpen, boardOverride int) error {
	max := MaxOpenTaskTopics(boardOverride)
	if currentOpen >= max {
		return fmt.Errorf("%w: %d open task topics (max %d)", ErrTooManyOpenTasks, currentOpen, max)
	}
	return nil
}

// CheckNoNestedTask refuses creating a task topic from inside another task topic context.
func CheckNoNestedTask(kind, parentTopicKind string) error {
	if strings.TrimSpace(kind) == "task" && strings.TrimSpace(parentTopicKind) == "task" {
		return ErrNestedTaskTopic
	}
	return nil
}

// IsBadMove reports whether err is an illegal topic state transition.
func IsBadMove(err error) bool {
	return errors.Is(err, ErrBadMove)
}
