// Package run executes claimed routine fires with pre-AI plain-code checks,
// 30-day remembered-item deduplication, per-routine model overrides, dedicated
// routine threads with creating-chat reporting, exponential backoff,
// three-failure auto-pause with single owner notice, and active-run coalescing
// (docs/spec/DESIGN.md §14, docs/spec/DOMAIN-FLOWS.md F8).
package run

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// CheckSpec declares one pre-AI check attached to a routine or trigger.
// Checks run as plain Go code before any model turn so quiet ticks cost zero
// inference tokens (docs/spec/DESIGN.md §14).
type CheckSpec struct {
	ID     string          `json:"id,omitempty"`
	Kind   string          `json:"kind"`
	Name   string          `json:"name,omitempty"`
	Config json.RawMessage `json:"config,omitempty"`
}

// Clone returns an independent defensive copy of c.
func (c CheckSpec) Clone() CheckSpec {
	out := c
	if c.Config != nil {
		out.Config = json.RawMessage(slices.Clone(c.Config))
	}
	return out
}

// CheckCandidate represents one discrete actionable item discovered by a
// pre-AI check or event trigger. When Routine.RememberItems is enabled,
// candidates are deduplicated by Key against the 30-day remembered-items store.
type CheckCandidate struct {
	Key     string          `json:"key"`
	Summary string          `json:"summary,omitempty"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

// Clone returns an independent defensive copy of c.
func (c CheckCandidate) Clone() CheckCandidate {
	out := c
	if c.Payload != nil {
		out.Payload = json.RawMessage(slices.Clone(c.Payload))
	}
	return out
}

// CheckInput supplies tenant-scoped routine and trigger metadata to a Checker.
type CheckInput struct {
	AccountID   string
	Routine     fire.Routine
	Trigger     fire.Trigger
	FireID      string
	ScheduledAt time.Time
	Spec        CheckSpec
}

// CheckOutcome reports the result of executing one pre-AI check.
type CheckOutcome struct {
	CheckID string           `json:"check_id,omitempty"`
	Kind    string           `json:"kind"`
	Passed  bool             `json:"passed"`
	Summary string           `json:"summary,omitempty"`
	Items   []CheckCandidate `json:"items,omitempty"`
}

// Clone returns an independent defensive copy of o.
func (o CheckOutcome) Clone() CheckOutcome {
	out := o
	if o.Items != nil {
		out.Items = make([]CheckCandidate, len(o.Items))
		for i, it := range o.Items {
			out.Items[i] = it.Clone()
		}
	}
	return out
}

// Checker executes a single pre-AI plain-code check.
type Checker interface {
	RunCheck(ctx context.Context, in CheckInput) (CheckOutcome, error)
}

// CheckFunc adapts an ordinary Go function to the Checker interface.
type CheckFunc func(ctx context.Context, in CheckInput) (CheckOutcome, error)

// RunCheck invokes f(ctx, in).
func (f CheckFunc) RunCheck(ctx context.Context, in CheckInput) (CheckOutcome, error) {
	if f == nil {
		return CheckOutcome{}, fmt.Errorf("%w: check function must not be nil", ports.ErrInvalidInput)
	}
	return f(ctx, in)
}

// ChecksResult aggregates the evaluation of all pre-AI checks for a fire.
type ChecksResult struct {
	// HasChecks is true when at least one pre-AI check was evaluated.
	HasChecks bool
	// Passed is true when HasChecks is false (no pre-AI checks configured) or
	// at least one check returned Passed == true.
	Passed bool
	// PassedCount is the number of checks that returned Passed == true.
	PassedCount int
	// Outcomes preserves every check outcome in evaluation order.
	Outcomes []CheckOutcome
	// Items collects all candidate items emitted by passing checks in order.
	Items []CheckCandidate
}

// ErrUnknownCheckKind is returned when a CheckSpec references an unregistered kind.
var ErrUnknownCheckKind = fmt.Errorf("%w: unknown routine check kind", ports.ErrInvalidInput)

// CheckRegistry maps normalized check kinds to plain-code Checker implementations.
type CheckRegistry struct {
	mu       sync.RWMutex
	checkers map[string]Checker
}

// NewCheckRegistry creates an empty, concurrency-safe CheckRegistry.
func NewCheckRegistry() *CheckRegistry {
	return &CheckRegistry{
		checkers: make(map[string]Checker),
	}
}

// Register binds kind to checker. Kind matching is case-insensitive and trimmed.
func (r *CheckRegistry) Register(kind string, checker Checker) error {
	if r == nil {
		return fmt.Errorf("%w: check registry must not be nil", ports.ErrInvalidInput)
	}
	normalized := normalizeCheckKind(kind)
	if normalized == "" {
		return fmt.Errorf("%w: check kind is required", ports.ErrInvalidInput)
	}
	if checker == nil {
		return fmt.Errorf("%w: checker for %q must not be nil", ports.ErrInvalidInput, normalized)
	}
	if fn, ok := checker.(CheckFunc); ok && fn == nil {
		return fmt.Errorf("%w: checker for %q must not be nil", ports.ErrInvalidInput, normalized)
	}
	r.mu.Lock()
	r.checkers[normalized] = checker
	r.mu.Unlock()
	return nil
}

// Lookup returns the Checker registered for kind, if any.
func (r *CheckRegistry) Lookup(kind string) (Checker, bool) {
	if r == nil {
		return nil, false
	}
	normalized := normalizeCheckKind(kind)
	if normalized == "" {
		return nil, false
	}
	r.mu.RLock()
	c, ok := r.checkers[normalized]
	r.mu.RUnlock()
	return c, ok
}

// Evaluate runs all declarative specs (resolved through r) and inline checks in
// order. When zero checks are provided, ChecksResult.Passed is true and
// HasChecks is false. When one or more checks are provided, Passed is true if
// and only if at least one check returns Passed == true. Any check error aborts
// evaluation and is returned so infrastructure errors are never misclassified as
// quiet ticks.
func (r *CheckRegistry) Evaluate(
	ctx context.Context,
	base CheckInput,
	specs []CheckSpec,
	inline []Checker,
) (ChecksResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ChecksResult{}, err
	}
	total := len(specs) + len(inline)
	if total == 0 {
		return ChecksResult{HasChecks: false, Passed: true}, nil
	}

	res := ChecksResult{
		HasChecks: true,
		Passed:    false,
		Outcomes:  make([]CheckOutcome, 0, total),
	}

	for idx, rawSpec := range specs {
		if err := ctx.Err(); err != nil {
			return ChecksResult{}, err
		}
		spec := rawSpec.Clone()
		kind := normalizeCheckKind(spec.Kind)
		if kind == "" {
			return ChecksResult{}, fmt.Errorf("%w: check[%d] kind is required", ports.ErrInvalidInput, idx)
		}
		if len(spec.Config) > 0 && !json.Valid(spec.Config) {
			return ChecksResult{}, fmt.Errorf("%w: check[%d] config must be valid JSON", ports.ErrInvalidInput, idx)
		}
		checker, ok := r.Lookup(kind)
		if !ok {
			return ChecksResult{}, fmt.Errorf("%w: %q", ErrUnknownCheckKind, kind)
		}

		in := base
		in.Spec = spec
		outcome, err := checker.RunCheck(ctx, in)
		if err != nil {
			return ChecksResult{}, fmt.Errorf("run: check %q (%s): %w", firstNonEmpty(spec.ID, spec.Name, kind), kind, err)
		}
		if outcome.CheckID == "" {
			outcome.CheckID = firstNonEmpty(spec.ID, fmt.Sprintf("check_%d", idx+1))
		}
		if outcome.Kind == "" {
			outcome.Kind = kind
		}
		outcome = outcome.Clone()
		res.Outcomes = append(res.Outcomes, outcome)
		if outcome.Passed {
			res.Passed = true
			res.PassedCount++
			res.Items = append(res.Items, outcome.Items...)
		}
	}

	for idx, checker := range inline {
		if err := ctx.Err(); err != nil {
			return ChecksResult{}, err
		}
		if checker == nil {
			return ChecksResult{}, fmt.Errorf("%w: inline check[%d] must not be nil", ports.ErrInvalidInput, idx)
		}
		if fn, ok := checker.(CheckFunc); ok && fn == nil {
			return ChecksResult{}, fmt.Errorf("%w: inline check[%d] must not be nil", ports.ErrInvalidInput, idx)
		}
		in := base
		in.Spec = CheckSpec{
			ID:   fmt.Sprintf("inline_%d", idx+1),
			Kind: "inline",
		}
		outcome, err := checker.RunCheck(ctx, in)
		if err != nil {
			return ChecksResult{}, fmt.Errorf("run: inline check[%d]: %w", idx, err)
		}
		if outcome.CheckID == "" {
			outcome.CheckID = in.Spec.ID
		}
		if outcome.Kind == "" {
			outcome.Kind = "inline"
		}
		outcome = outcome.Clone()
		res.Outcomes = append(res.Outcomes, outcome)
		if outcome.Passed {
			res.Passed = true
			res.PassedCount++
			res.Items = append(res.Items, outcome.Items...)
		}
	}

	return res, nil
}

// ExtractChecksFromTriggerSpec extracts an optional `"checks": [...]` array
// embedded inside a Trigger.Spec JSON object. Returns nil without error when
// spec is empty or has no `checks` property.
func ExtractChecksFromTriggerSpec(spec json.RawMessage) ([]CheckSpec, error) {
	trimmed := strings.TrimSpace(string(spec))
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var envelope struct {
		Checks []CheckSpec `json:"checks"`
	}
	if err := json.Unmarshal(spec, &envelope); err != nil {
		return nil, fmt.Errorf("%w: invalid trigger spec checks: %v", ports.ErrInvalidInput, err)
	}
	if len(envelope.Checks) == 0 {
		return nil, nil
	}
	out := make([]CheckSpec, len(envelope.Checks))
	for i, c := range envelope.Checks {
		out[i] = c.Clone()
	}
	return out, nil
}

// HashStateStore stores and compares the last observed content hash for plain-code
// hash-change checks (e.g., URL or file content hash changed).
type HashStateStore interface {
	GetHash(ctx context.Context, key string) (string, bool, error)
	SetHash(ctx context.Context, key, hash string) error
}

// MemoryHashStateStore is a concurrency-safe, tenant-scoped in-memory HashStateStore.
type MemoryHashStateStore struct {
	mu     sync.RWMutex
	hashes map[string]string
}

// NewMemoryHashStateStore returns a new MemoryHashStateStore.
func NewMemoryHashStateStore() *MemoryHashStateStore {
	return &MemoryHashStateStore{
		hashes: make(map[string]string),
	}
}

// GetHash returns the previously recorded hash for key scoped to the context account.
func (s *MemoryHashStateStore) GetHash(ctx context.Context, key string) (string, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", false, err
	}
	s.mu.RLock()
	h, ok := s.hashes[acct+"\x00"+key]
	s.mu.RUnlock()
	return h, ok, nil
}

// SetHash records hash for key scoped to the context account.
func (s *MemoryHashStateStore) SetHash(ctx context.Context, key, hash string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.hashes[acct+"\x00"+key] = hash
	s.mu.Unlock()
	return nil
}

// NewHashChangeCheck builds a plain-code Checker that hashes fetched bytes via
// SHA-256 and passes only when the content hash changed since the last observation.
// The stored hash is updated on observation and a CheckCandidate keyed by the
// new content hash is emitted so RememberedItems can further deduplicate it.
func NewHashChangeCheck(
	fetch func(ctx context.Context, in CheckInput) ([]byte, error),
	state HashStateStore,
) CheckFunc {
	return func(ctx context.Context, in CheckInput) (CheckOutcome, error) {
		if fetch == nil || state == nil {
			return CheckOutcome{}, fmt.Errorf("%w: hash change check requires fetch and state store", ports.ErrInvalidInput)
		}
		data, err := fetch(ctx, in)
		if err != nil {
			return CheckOutcome{}, err
		}
		sum := sha256.Sum256(data)
		digest := hex.EncodeToString(sum[:])

		stateKey := fmt.Sprintf("%s:%s", in.Routine.ID, firstNonEmpty(in.Spec.ID, in.Spec.Name, in.Spec.Kind, "hash"))
		prev, existed, err := state.GetHash(ctx, stateKey)
		if err != nil {
			return CheckOutcome{}, err
		}
		if existed && prev == digest {
			return CheckOutcome{
				CheckID: in.Spec.ID,
				Kind:    firstNonEmpty(normalizeCheckKind(in.Spec.Kind), "hash_changed"),
				Passed:  false,
				Summary: "content hash unchanged",
			}, nil
		}
		if err := state.SetHash(ctx, stateKey, digest); err != nil {
			return CheckOutcome{}, err
		}
		return CheckOutcome{
			CheckID: in.Spec.ID,
			Kind:    firstNonEmpty(normalizeCheckKind(in.Spec.Kind), "hash_changed"),
			Passed:  true,
			Summary: fmt.Sprintf("content changed (sha256:%s)", digest[:12]),
			Items: []CheckCandidate{
				{
					Key:     "sha256:" + digest,
					Summary: fmt.Sprintf("content changed (sha256:%s)", digest[:12]),
				},
			},
		}, nil
	}
}

// PredicateCheck wraps a simple plain-code predicate returning (passed, items, err)
// into a CheckFunc.
func PredicateCheck(fn func(ctx context.Context, in CheckInput) (bool, []CheckCandidate, error)) CheckFunc {
	return func(ctx context.Context, in CheckInput) (CheckOutcome, error) {
		if fn == nil {
			return CheckOutcome{}, fmt.Errorf("%w: predicate function must not be nil", ports.ErrInvalidInput)
		}
		passed, items, err := fn(ctx, in)
		if err != nil {
			return CheckOutcome{}, err
		}
		return CheckOutcome{
			CheckID: in.Spec.ID,
			Kind:    firstNonEmpty(normalizeCheckKind(in.Spec.Kind), "predicate"),
			Passed:  passed,
			Items:   items,
		}, nil
	}
}

func normalizeCheckKind(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func isNotFoundErr(err error) bool {
	return errors.Is(err, ports.ErrNotFound)
}
