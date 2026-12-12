package snapshot

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// StaleRefCode is the machine-readable error code returned whenever an
	// action or lookup references an element ref that is no longer live.
	StaleRefCode = "stale_ref"

	maxRetainedTombstones = 8192
)

var (
	// ErrStaleRef indicates that an element ref no longer resolves to a live
	// DOM/accessibility node and the caller must take a fresh browser_snapshot.
	// It wraps ports.ErrUnknownElementRef so port-level callers match both.
	ErrStaleRef = fmt.Errorf("%w: %s", ports.ErrUnknownElementRef, StaleRefCode)

	// ErrInvalidRef indicates an empty element ref argument.
	ErrInvalidRef = fmt.Errorf("%w: element ref is required", ports.ErrInvalidInput)
)

// StaleRefError is returned by RefStore.Resolve when a ref has disappeared
// from the DOM, belongs to an invalidated frame, or was never issued.
// Its message explicitly instructs the model to call browser_snapshot again.
type StaleRefError struct {
	Code    string
	Ref     string
	Reason  string
	Message string
}

// Error implements error.
func (e *StaleRefError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("%s: element [%s] is stale; call browser_snapshot to refresh element refs", StaleRefCode, e.Ref)
}

// Unwrap allows errors.Is(err, ErrStaleRef) and errors.Is(err, ports.ErrUnknownElementRef).
func (e *StaleRefError) Unwrap() error {
	return ErrStaleRef
}

// IsStaleRef reports whether err is a stale or unknown element ref error.
func IsStaleRef(err error) bool {
	return errors.Is(err, ErrStaleRef) || errors.Is(err, ports.ErrUnknownElementRef)
}

// NodeKey uniquely identifies a backend accessibility/DOM element within a browser.
// For CDP-backed sessions, FrameID + BackendNodeID identifies the live Blink DOM node.
// For MCP backends without CDP backend node IDs, ExternalKey captures the backend's
// stable element identity so refs remain stable across repeated snapshots.
type NodeKey struct {
	FrameID       cdp.FrameID
	BackendNodeID cdp.BackendNodeID
	ExternalKey   string
}

// IsZero reports whether the NodeKey carries no identity.
func (k NodeKey) IsZero() bool {
	return k.BackendNodeID == 0 && k.ExternalKey == ""
}

// RefTarget describes a live element resolved from a stable ref (for example "e12").
// Downstream action packages (BRW-ACTIONS, BRW-EXTRACT) use BackendNodeID + FrameID
// for CDP dispatch or NativeRef + BackendKind for MCP dispatch.
type RefTarget struct {
	Ref           string
	Key           NodeKey
	FrameID       cdp.FrameID
	BackendNodeID cdp.BackendNodeID
	NativeRef     string
	BackendKind   ports.BrowserBackendKind
	Role          string
	Name          string
	Sensitive     bool
	Generation    uint64
	LastSeenAt    time.Time
}

type refEntry struct {
	target RefTarget
	alive  bool
	reason string
}

// RefStore owns one monotonic element-ref counter (`e1`, `e2`, ...) for a single
// browser instance. A node keeps the exact same ref across snapshots while its
// backend node remains alive; once it disappears, resolving its ref returns a
// *StaleRefError instructing the model to call browser_snapshot again.
type RefStore struct {
	browserID string
	clock     ports.Clock

	mu         sync.RWMutex
	counter    uint64
	generation uint64
	byKey      map[NodeKey]string
	byRef      map[string]*refEntry
	tombstones []string
}

// NewRefStore creates a per-browser RefStore backed by a single monotonic counter.
func NewRefStore(browserID string, clock ports.Clock) *RefStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &RefStore{
		browserID: strings.TrimSpace(browserID),
		clock:     clock,
		byKey:     make(map[NodeKey]string),
		byRef:     make(map[string]*refEntry),
	}
}

// BrowserID returns the browser identifier that owns this ref counter.
func (s *RefStore) BrowserID() string {
	return s.browserID
}

// Generation returns the number of committed snapshots recorded in this store.
func (s *RefStore) Generation() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.generation
}

// Counter returns the highest ref number issued so far for this browser.
func (s *RefStore) Counter() uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.counter
}

// LiveCount returns the number of currently live element refs.
func (s *RefStore) LiveCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.byKey)
}

// NormalizeRef strips whitespace and surrounding brackets so both "[e12]" and
// "e12" canonicalize to "e12".
func NormalizeRef(ref string) string {
	trimmed := strings.TrimSpace(ref)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	return strings.TrimSpace(trimmed)
}

// FormatRef renders a canonical ref in bracket notation ("[e12]").
func FormatRef(ref string) string {
	norm := NormalizeRef(ref)
	if norm == "" {
		return ""
	}
	return "[" + norm + "]"
}

func isValidRefSyntax(norm string) bool {
	if len(norm) < 2 || norm[0] != 'e' {
		return false
	}
	n, err := strconv.ParseUint(norm[1:], 10, 64)
	return err == nil && n > 0
}

// RefBatch reconciles one snapshot pass against a RefStore. Call Assign for each
// element present in the new snapshot, then Commit to retire elements that are no
// longer present in the live tree.
type RefBatch struct {
	store      *RefStore
	generation uint64
	seenKeys   map[NodeKey]struct{}
	seenRefs   map[string]struct{}
	assigned   []RefTarget
	committed  bool
}

// BeginSnapshot starts a snapshot reconciliation pass against s.
func (s *RefStore) BeginSnapshot() *RefBatch {
	return &RefBatch{
		store:    s,
		seenKeys: make(map[NodeKey]struct{}),
		seenRefs: make(map[string]struct{}),
	}
}

// Assign returns the stable ref for target, reusing the existing ref if target.Key
// is currently live in the browser or allocating the next monotonic ref otherwise.
// If the same NodeKey is assigned twice in the same snapshot, the first ref is reused.
func (b *RefBatch) Assign(target RefTarget) string {
	s := b.store
	s.mu.Lock()
	defer s.mu.Unlock()

	if b.generation == 0 {
		b.generation = s.generation + 1
	}

	now := s.clock.Now().UTC()
	target.LastSeenAt = now
	target.Generation = b.generation

	if !target.Key.IsZero() {
		if existingRef, ok := s.byKey[target.Key]; ok {
			if entry, exists := s.byRef[existingRef]; exists && entry.alive {
				target.Ref = existingRef
				entry.target = target
				b.seenKeys[target.Key] = struct{}{}
				b.seenRefs[existingRef] = struct{}{}
				b.assigned = append(b.assigned, target)
				return existingRef
			}
		}
	}

	s.counter++
	ref := "e" + strconv.FormatUint(s.counter, 10)
	target.Ref = ref
	if target.Key.IsZero() {
		target.Key = NodeKey{
			FrameID:     target.FrameID,
			ExternalKey: "ephemeral:" + ref,
		}
	}

	s.byKey[target.Key] = ref
	s.byRef[ref] = &refEntry{
		target: target,
		alive:  true,
	}
	b.seenKeys[target.Key] = struct{}{}
	b.seenRefs[ref] = struct{}{}
	b.assigned = append(b.assigned, target)
	return ref
}

// Commit finalizes the snapshot pass, advancing the store generation and marking
// any previously-live ref not seen in this snapshot as stale.
func (b *RefBatch) Commit() {
	s := b.store
	s.mu.Lock()
	defer s.mu.Unlock()

	if b.committed {
		return
	}
	b.committed = true

	if b.generation == 0 {
		b.generation = s.generation + 1
	}
	if b.generation > s.generation {
		s.generation = b.generation
	}

	for key, ref := range s.byKey {
		if _, stillLive := b.seenKeys[key]; stillLive {
			continue
		}
		delete(s.byKey, key)
		if entry, ok := s.byRef[ref]; ok && entry.alive {
			entry.alive = false
			entry.reason = "removed"
			s.recordTombstoneLocked(ref)
		}
	}
}

func (s *RefStore) recordTombstoneLocked(ref string) {
	s.tombstones = append(s.tombstones, ref)
	if len(s.tombstones) <= maxRetainedTombstones {
		return
	}
	evict := len(s.tombstones) - maxRetainedTombstones
	for i := range evict {
		oldRef := s.tombstones[i]
		if entry, ok := s.byRef[oldRef]; ok && !entry.alive {
			delete(s.byRef, oldRef)
		}
	}
	s.tombstones = append([]string(nil), s.tombstones[evict:]...)
}

// Resolve looks up ref in the live browser snapshot. If ref is empty it returns
// ErrInvalidRef. If the node disappeared, was invalidated, or never existed, it
// returns a *StaleRefError wrapping ErrStaleRef and ports.ErrUnknownElementRef
// with instructions to call browser_snapshot again.
func (s *RefStore) Resolve(ref string) (RefTarget, error) {
	norm := NormalizeRef(ref)
	if norm == "" {
		return RefTarget{}, ErrInvalidRef
	}
	if !isValidRefSyntax(norm) {
		return RefTarget{}, &StaleRefError{
			Code:    StaleRefCode,
			Ref:     norm,
			Reason:  "unknown",
			Message: fmt.Sprintf("%s: element ref %q is not a valid ref; call browser_snapshot to refresh element refs before retrying", StaleRefCode, norm),
		}
	}

	s.mu.RLock()
	entry, ok := s.byRef[norm]
	if !ok {
		s.mu.RUnlock()
		return RefTarget{}, &StaleRefError{
			Code:    StaleRefCode,
			Ref:     norm,
			Reason:  "unknown",
			Message: fmt.Sprintf("%s: element [%s] is unknown or expired; call browser_snapshot to refresh element refs before retrying", StaleRefCode, norm),
		}
	}
	alive := entry.alive
	reason := entry.reason
	target := entry.target
	s.mu.RUnlock()

	if !alive {
		if reason == "" {
			reason = "removed"
		}
		return RefTarget{}, &StaleRefError{
			Code:    StaleRefCode,
			Ref:     norm,
			Reason:  reason,
			Message: fmt.Sprintf("%s: element [%s] is no longer present in the live page (%s); call browser_snapshot to refresh element refs before retrying", StaleRefCode, norm, reason),
		}
	}
	return target, nil
}

// IsSensitiveRef reports whether ref (live or recently retired) belongs to a
// sensitive input field whose value must never be logged or echoed.
func (s *RefStore) IsSensitiveRef(ref string) bool {
	norm := NormalizeRef(ref)
	if norm == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	entry, ok := s.byRef[norm]
	return ok && entry.target.Sensitive
}

// InvalidateFrame marks every live ref belonging to frameID as stale without
// resetting the browser's monotonic ref counter.
func (s *RefStore) InvalidateFrame(frameID cdp.FrameID) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for key, ref := range s.byKey {
		if key.FrameID != frameID {
			continue
		}
		delete(s.byKey, key)
		if entry, ok := s.byRef[ref]; ok && entry.alive {
			entry.alive = false
			entry.reason = "frame_navigated"
			s.recordTombstoneLocked(ref)
		}
	}
}

// InvalidateAll marks every live ref in this browser as stale without resetting
// the browser's monotonic ref counter, ensuring old refs are never silently
// reassigned to unrelated nodes after navigation.
func (s *RefStore) InvalidateAll() {
	s.mu.Lock()
	defer s.mu.Unlock()

	for key, ref := range s.byKey {
		delete(s.byKey, key)
		if entry, ok := s.byRef[ref]; ok && entry.alive {
			entry.alive = false
			entry.reason = "navigated"
			s.recordTombstoneLocked(ref)
		}
	}
}

// RefRegistry manages one RefStore (and therefore one ref counter) per browser.
type RefRegistry struct {
	clock  ports.Clock
	mu     sync.Mutex
	stores map[string]*RefStore
}

// NewRefRegistry creates a thread-safe registry of per-browser RefStores.
func NewRefRegistry(clock ports.Clock) *RefRegistry {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &RefRegistry{
		clock:  clock,
		stores: make(map[string]*RefStore),
	}
}

// ForBrowser returns the single RefStore associated with browserID, creating it
// on first access.
func (r *RefRegistry) ForBrowser(browserID string) *RefStore {
	id := strings.TrimSpace(browserID)
	if id == "" {
		id = "default"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if store, ok := r.stores[id]; ok {
		return store
	}
	store := NewRefStore(id, r.clock)
	r.stores[id] = store
	return store
}

// DeleteBrowser removes the RefStore for browserID when a browser closes.
func (r *RefRegistry) DeleteBrowser(browserID string) {
	id := strings.TrimSpace(browserID)
	if id == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.stores, id)
}
