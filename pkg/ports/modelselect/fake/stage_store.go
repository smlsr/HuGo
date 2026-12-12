package fake

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

var _ modelselect.StagedPromptStore = (*StagedPromptStore)(nil)

type stageKey struct {
	accountID   string
	selectionID string
}

// StagedPromptStoreOption configures a StagedPromptStore fake.
type StagedPromptStoreOption func(*StagedPromptStore)

// WithStageMaxBytes sets the maximum permitted prompt payload length in bytes.
func WithStageMaxBytes(maxBytes int) StagedPromptStoreOption {
	return func(s *StagedPromptStore) {
		if maxBytes > 0 {
			s.maxBytes = maxBytes
		}
	}
}

// WithStageDefaultTTL sets the default TTL applied when Put receives ttl <= 0.
func WithStageDefaultTTL(ttl time.Duration) StagedPromptStoreOption {
	return func(s *StagedPromptStore) {
		if ttl > 0 {
			s.defaultTTL = modelselect.ClampStageTTL(ttl)
		}
	}
}

type consumedEntry struct {
	conversationID string
	actorUserID    string
	expiresAt      time.Time
}

// StagedPromptStore is a thread-safe, tenant-isolated in-memory implementation
// of modelselect.StagedPromptStore with injectable ports.Clock for deterministic
// short-TTL expiration tests.
type StagedPromptStore struct {
	mu         sync.Mutex
	clock      ports.Clock
	maxBytes   int
	defaultTTL time.Duration
	entries    map[stageKey]modelselect.StagedPrompt
	consumed   map[stageKey]consumedEntry
	evicted    map[stageKey]struct{}
}

// NewStagedPromptStore constructs an in-memory StagedPromptStore backed by clock.
func NewStagedPromptStore(clock ports.Clock, opts ...StagedPromptStoreOption) *StagedPromptStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	s := &StagedPromptStore{
		clock:      clock,
		maxBytes:   modelselect.DefaultStageMaxBytes,
		defaultTTL: modelselect.DefaultStageTTL,
		entries:    make(map[stageKey]modelselect.StagedPrompt),
		consumed:   make(map[stageKey]consumedEntry),
		evicted:    make(map[stageKey]struct{}),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	return s
}

// Put stores entry for ttl under (account_id, entry.SelectionID) and returns
// its UTC expiration timestamp.
func (s *StagedPromptStore) Put(ctx context.Context, entry modelselect.StagedPrompt, ttl time.Duration) (time.Time, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return time.Time{}, err
	}
	if strings.TrimSpace(entry.SelectionID) == "" ||
		strings.TrimSpace(entry.BotID) == "" ||
		strings.TrimSpace(entry.ConversationID) == "" ||
		strings.TrimSpace(entry.ActorUserID) == "" {
		return time.Time{}, fmt.Errorf("%w: selection_id, bot_id, conversation_id, and actor_user_id are required", ports.ErrInvalidInput)
	}
	if _, err := modelselect.ParseModelRef(entry.ResolvedTarget); err != nil {
		return time.Time{}, err
	}
	if entry.ModeRequested != "" && !entry.ModeRequested.Valid() {
		return time.Time{}, fmt.Errorf("%w: invalid mode_requested %q", ports.ErrInvalidInput, entry.ModeRequested)
	}
	if entry.ReasoningEffort != "" && !entry.ReasoningEffort.Valid() {
		return time.Time{}, fmt.Errorf("%w: invalid reasoning_effort %q", ports.ErrInvalidInput, entry.ReasoningEffort)
	}
	if len(entry.PromptPayload) > s.maxBytes {
		return time.Time{}, modelselect.ErrStagePayloadTooLarge
	}

	effectiveTTL := ttl
	if effectiveTTL <= 0 {
		effectiveTTL = s.defaultTTL
	} else if effectiveTTL > modelselect.MaxStageTTL {
		effectiveTTL = modelselect.MaxStageTTL
	}

	now := s.clock.Now().UTC()
	expiresAt := now.Add(effectiveTTL)

	cp := cloneStagedPrompt(entry)
	cp.AccountID = acct
	cp.SelectionID = strings.TrimSpace(cp.SelectionID)
	cp.BotID = strings.TrimSpace(cp.BotID)
	cp.ConversationID = strings.TrimSpace(cp.ConversationID)
	cp.ActorUserID = strings.TrimSpace(cp.ActorUserID)
	cp.CreatedAt = now
	cp.ExpiresAt = expiresAt

	key := stageKey{accountID: acct, selectionID: cp.SelectionID}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries[key] = cp
	delete(s.consumed, key)
	delete(s.evicted, key)
	return expiresAt, nil
}

// Consume atomically verifies (account_id, req.ConversationID, req.ActorUserID,
// req.SelectionID) before deleting and returning the staged prompt. A
// mismatched caller fails closed with ports.ErrNotFound without burning the
// legitimate caller's single-use entry.
func (s *StagedPromptStore) Consume(ctx context.Context, req modelselect.StageConsumeRequest) (modelselect.StagedPrompt, error) {
	acct, err := requireAccount(ctx)
	if err != nil {
		return modelselect.StagedPrompt{}, err
	}
	selID := strings.TrimSpace(req.SelectionID)
	convID := strings.TrimSpace(req.ConversationID)
	actorID := strings.TrimSpace(req.ActorUserID)
	if selID == "" || convID == "" || actorID == "" {
		return modelselect.StagedPrompt{}, fmt.Errorf("%w: selection_id, conversation_id, and actor_user_id are required", ports.ErrInvalidInput)
	}

	key := stageKey{accountID: acct, selectionID: selID}
	now := s.clock.Now().UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	if entry, ok := s.entries[key]; ok {
		if !now.Before(entry.ExpiresAt) {
			clear(entry.PromptPayload)
			delete(s.entries, key)
			return modelselect.StagedPrompt{}, modelselect.ErrStageExpired
		}
		if entry.ConversationID != convID || entry.ActorUserID != actorID {
			// Fail closed without burning the legitimate caller's entry (D-067).
			return modelselect.StagedPrompt{}, ports.ErrNotFound
		}
		out := cloneStagedPrompt(entry)
		clear(entry.PromptPayload)
		delete(s.entries, key)
		s.consumed[key] = consumedEntry{
			conversationID: entry.ConversationID,
			actorUserID:    entry.ActorUserID,
			expiresAt:      entry.ExpiresAt,
		}
		return out, nil
	}

	if tomb, wasConsumed := s.consumed[key]; wasConsumed {
		if !now.Before(tomb.expiresAt) {
			delete(s.consumed, key)
			return modelselect.StagedPrompt{}, modelselect.ErrStageExpired
		}
		if tomb.conversationID != convID || tomb.actorUserID != actorID {
			return modelselect.StagedPrompt{}, ports.ErrNotFound
		}
		return modelselect.StagedPrompt{}, modelselect.ErrStageConsumed
	}

	if _, wasEvicted := s.evicted[key]; wasEvicted {
		return modelselect.StagedPrompt{}, modelselect.ErrStageExpired
	}

	return modelselect.StagedPrompt{}, ports.ErrNotFound
}

// Evict immediately deletes the staged entry for selectionID within the
// caller's account. Idempotent; never touches other accounts.
func (s *StagedPromptStore) Evict(ctx context.Context, selectionID string) error {
	acct, err := requireAccount(ctx)
	if err != nil {
		return err
	}
	selID := strings.TrimSpace(selectionID)
	if selID == "" {
		return fmt.Errorf("%w: selection_id is required", ports.ErrInvalidInput)
	}

	key := stageKey{accountID: acct, selectionID: selID}
	s.mu.Lock()
	defer s.mu.Unlock()
	if entry, ok := s.entries[key]; ok {
		clear(entry.PromptPayload)
		delete(s.entries, key)
		s.evicted[key] = struct{}{}
	}
	if _, ok := s.consumed[key]; ok {
		delete(s.consumed, key)
		s.evicted[key] = struct{}{}
	}
	return nil
}

// ActiveCount returns the number of unexpired staged entries currently held for
// accountID. Intended for test assertions (for example asserting zero staging
// on local:* selections).
func (s *StagedPromptStore) ActiveCount(accountID string) int {
	now := s.clock.Now().UTC()
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for k, entry := range s.entries {
		if k.accountID == accountID && now.Before(entry.ExpiresAt) {
			n++
		}
	}
	return n
}

func cloneStagedPrompt(in modelselect.StagedPrompt) modelselect.StagedPrompt {
	cp := in
	if in.PromptPayload != nil {
		cp.PromptPayload = slices.Clone(in.PromptPayload)
	}
	return cp
}
