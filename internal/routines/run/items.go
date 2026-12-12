package run

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// DefaultRememberedItemsTTL is the canonical 30-day retention period for
// remembered routine items used to skip duplicate reports
// (docs/spec/DESIGN.md §14, fire.DefaultRememberedItemsTTL).
const DefaultRememberedItemsTTL = fire.DefaultRememberedItemsTTL

// RememberedItem is the domain record persisted per (RoutineID, ItemKey) to
// avoid reporting the same item twice within the 30-day retention window.
type RememberedItem struct {
	AccountID string    `json:"account_id"`
	RoutineID string    `json:"routine_id"`
	ItemKey   string    `json:"item_key"`
	SeenAt    time.Time `json:"seen_at"`
}

// CompositeID encodes (RoutineID, ItemKey) as "<routine_id>:<item_key>" for
// ports.Repo[RememberedItem] lookups, matching internal/store/routines.RoutineItem.
func (i RememberedItem) CompositeID() string {
	return FormatItemID(i.RoutineID, i.ItemKey)
}

// FormatItemID formats routineID and itemKey into a composite key.
func FormatItemID(routineID, itemKey string) string {
	return routineID + ":" + itemKey
}

// ParseItemID splits a "<routine_id>:<item_key>" composite key.
func ParseItemID(id string) (routineID, itemKey string, ok bool) {
	rID, key, found := strings.Cut(id, ":")
	if !found || strings.TrimSpace(rID) == "" || key == "" {
		return "", "", false
	}
	return rID, key, true
}

// ItemPruner is an optional fast-path interface implemented by repositories such
// as internal/store/routines.RoutineItemRepo to prune expired rows in one query.
type ItemPruner interface {
	PruneBefore(ctx context.Context, cutoff time.Time) (int64, error)
}

// ItemMemoryOption configures an ItemMemory instance.
type ItemMemoryOption func(*ItemMemory)

// WithItemClock overrides the clock used for 30-day TTL evaluation and SeenAt
// timestamps. Defaults to ports.RealClock.
func WithItemClock(clock ports.Clock) ItemMemoryOption {
	return func(m *ItemMemory) {
		if clock != nil {
			m.clock = clock
		}
	}
}

// WithItemTTL overrides the remembered-item retention duration. Defaults to
// DefaultRememberedItemsTTL (30 days).
func WithItemTTL(ttl time.Duration) ItemMemoryOption {
	return func(m *ItemMemory) {
		if ttl > 0 {
			m.ttl = ttl
		}
	}
}

// ItemMemory tracks items already reported by a routine over a rolling 30-day
// window using ports.Repo[RememberedItem] so routines skip duplicate reports
// while allowing items to re-trigger after expiry.
type ItemMemory struct {
	repo  ports.Repo[RememberedItem]
	clock ports.Clock
	ttl   time.Duration
}

// NewItemMemory constructs an ItemMemory backed by repo.
func NewItemMemory(repo ports.Repo[RememberedItem], opts ...ItemMemoryOption) (*ItemMemory, error) {
	if repo == nil {
		return nil, fmt.Errorf("%w: remembered item repo must not be nil", ports.ErrInvalidInput)
	}
	m := &ItemMemory{
		repo:  repo,
		clock: ports.RealClock{},
		ttl:   DefaultRememberedItemsTTL,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if m.ttl <= 0 {
		m.ttl = DefaultRememberedItemsTTL
	}
	if m.clock == nil {
		m.clock = ports.RealClock{}
	}
	return m, nil
}

// TTL returns the configured retention duration (default 30 days).
func (m *ItemMemory) TTL() time.Duration {
	if m == nil || m.ttl <= 0 {
		return DefaultRememberedItemsTTL
	}
	return m.ttl
}

// IsRemembered reports whether (routineID, itemKey) was recorded within the
// active TTL window (strictly younger than 30 days) for the caller's account.
func (m *ItemMemory) IsRemembered(ctx context.Context, routineID, itemKey string) (bool, error) {
	if m == nil || m.repo == nil {
		return false, fmt.Errorf("%w: item memory is not configured", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return false, err
	}
	rID := strings.TrimSpace(routineID)
	key := strings.TrimSpace(itemKey)
	if rID == "" || key == "" {
		return false, fmt.Errorf("%w: routine_id and item_key are required", ports.ErrInvalidInput)
	}

	item, err := m.repo.Get(ctx, FormatItemID(rID, key))
	if isNotFoundErr(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if item.SeenAt.IsZero() {
		return true, nil
	}
	now := m.clock.Now().UTC()
	age := now.Sub(item.SeenAt.UTC())
	if age >= m.ttl {
		return false, nil
	}
	return true, nil
}

// FilterUnseen splits candidates into unseen and skipped slices for routineID.
// Items whose Key is currently remembered within the 30-day window, or whose
// Key already appeared earlier in the same candidates slice, are placed in
// skipped. Candidates with an empty Key are passed through as unseen.
func (m *ItemMemory) FilterUnseen(
	ctx context.Context,
	routineID string,
	candidates []CheckCandidate,
) (unseen []CheckCandidate, skipped []CheckCandidate, err error) {
	if m == nil || m.repo == nil {
		return nil, nil, fmt.Errorf("%w: item memory is not configured", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return nil, nil, err
	}
	rID := strings.TrimSpace(routineID)
	if rID == "" {
		return nil, nil, fmt.Errorf("%w: routine_id is required", ports.ErrInvalidInput)
	}
	if len(candidates) == 0 {
		return nil, nil, nil
	}

	seenInBatch := make(map[string]struct{}, len(candidates))
	for _, raw := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		cand := raw.Clone()
		key := strings.TrimSpace(cand.Key)
		if key == "" {
			unseen = append(unseen, cand)
			continue
		}
		cand.Key = key
		if _, dup := seenInBatch[key]; dup {
			skipped = append(skipped, cand)
			continue
		}
		remembered, err := m.IsRemembered(ctx, rID, key)
		if err != nil {
			return nil, nil, err
		}
		if remembered {
			skipped = append(skipped, cand)
			continue
		}
		seenInBatch[key] = struct{}{}
		unseen = append(unseen, cand)
	}
	return unseen, skipped, nil
}

// Remember persists every non-empty itemKey for routineID with SeenAt set to
// the current clock time. Duplicate or blank keys in itemKeys are ignored.
func (m *ItemMemory) Remember(ctx context.Context, routineID string, itemKeys []string) error {
	if m == nil || m.repo == nil {
		return fmt.Errorf("%w: item memory is not configured", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	rID := strings.TrimSpace(routineID)
	if rID == "" {
		return fmt.Errorf("%w: routine_id is required", ports.ErrInvalidInput)
	}
	if len(itemKeys) == 0 {
		return nil
	}

	now := m.clock.Now().UTC()
	written := make(map[string]struct{}, len(itemKeys))
	for _, raw := range itemKeys {
		if err := ctx.Err(); err != nil {
			return err
		}
		key := strings.TrimSpace(raw)
		if key == "" {
			continue
		}
		if _, dup := written[key]; dup {
			continue
		}
		written[key] = struct{}{}
		if err := m.repo.Put(ctx, RememberedItem{
			AccountID: acct,
			RoutineID: rID,
			ItemKey:   key,
			SeenAt:    now,
		}); err != nil {
			return err
		}
	}
	return nil
}

// PruneExpired deletes remembered items whose SeenAt is at least TTL old.
// When routineID is empty and the underlying repository implements ItemPruner,
// PruneBefore is used directly; otherwise items are paginated and deleted.
func (m *ItemMemory) PruneExpired(ctx context.Context, routineID string) (int, error) {
	if m == nil || m.repo == nil {
		return 0, fmt.Errorf("%w: item memory is not configured", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if _, err := ports.RequireAccount(ctx); err != nil {
		return 0, err
	}

	cutoff := m.clock.Now().UTC().Add(-m.ttl)
	rID := strings.TrimSpace(routineID)
	if rID == "" {
		if pruner, ok := m.repo.(ItemPruner); ok {
			n, err := pruner.PruneBefore(ctx, cutoff)
			return int(n), err
		}
	}

	var (
		cursor  string
		deleted int
	)
	for {
		if err := ctx.Err(); err != nil {
			return deleted, err
		}
		opts := ports.ListOpts{
			Cursor: cursor,
			Limit:  ports.MaxPageLimit,
		}
		if rID != "" {
			opts.Filter = map[string]string{"routine_id": rID}
		}
		page, err := m.repo.List(ctx, opts)
		if err != nil {
			return deleted, err
		}
		var expiredIDs []string
		for _, item := range page.Items {
			if item.SeenAt.IsZero() {
				continue
			}
			if !item.SeenAt.UTC().After(cutoff) {
				expiredIDs = append(expiredIDs, item.CompositeID())
			}
		}
		for _, id := range expiredIDs {
			if err := m.repo.Delete(ctx, id); err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					continue
				}
				return deleted, err
			}
			deleted++
		}
		if page.NextCursor == "" || len(page.Items) == 0 {
			break
		}
		cursor = page.NextCursor
	}
	return deleted, nil
}

type itemRepoAdapter[T any] struct {
	repo   ports.Repo[T]
	toPort func(RememberedItem) T
	fromT  func(T) RememberedItem
}

type prunableItemRepoAdapter[T any] struct {
	*itemRepoAdapter[T]
	pruner ItemPruner
}

func (a *prunableItemRepoAdapter[T]) PruneBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	return a.pruner.PruneBefore(ctx, cutoff)
}

// AdaptItemRepo adapts any concrete ports.Repo[T] (such as
// internal/store/routines.RoutineItemRepo) to ports.Repo[RememberedItem]
// without coupling internal/routines/run to SQL/GORM store types. When repo
// also implements ItemPruner, the returned adapter preserves ItemPruner.
func AdaptItemRepo[T any](
	repo ports.Repo[T],
	toStore func(RememberedItem) T,
	fromStore func(T) RememberedItem,
) ports.Repo[RememberedItem] {
	base := &itemRepoAdapter[T]{
		repo:   repo,
		toPort: toStore,
		fromT:  fromStore,
	}
	if pruner, ok := repo.(ItemPruner); ok {
		return &prunableItemRepoAdapter[T]{
			itemRepoAdapter: base,
			pruner:          pruner,
		}
	}
	return base
}

func (a *itemRepoAdapter[T]) Get(ctx context.Context, id string) (RememberedItem, error) {
	if a == nil || a.repo == nil || a.fromT == nil {
		return RememberedItem{}, fmt.Errorf("%w: item repo adapter requires non-nil repo and converters", ports.ErrInvalidInput)
	}
	v, err := a.repo.Get(ctx, id)
	if err != nil {
		return RememberedItem{}, err
	}
	return a.fromT(v), nil
}

func (a *itemRepoAdapter[T]) List(ctx context.Context, opts ports.ListOpts) (ports.Page[RememberedItem], error) {
	if a == nil || a.repo == nil || a.fromT == nil {
		return ports.Page[RememberedItem]{}, fmt.Errorf("%w: item repo adapter requires non-nil repo and converters", ports.ErrInvalidInput)
	}
	page, err := a.repo.List(ctx, opts)
	if err != nil {
		return ports.Page[RememberedItem]{}, err
	}
	out := make([]RememberedItem, len(page.Items))
	for i, item := range page.Items {
		out[i] = a.fromT(item)
	}
	return ports.Page[RememberedItem]{Items: out, NextCursor: page.NextCursor}, nil
}

func (a *itemRepoAdapter[T]) Put(ctx context.Context, item RememberedItem) error {
	if a == nil || a.repo == nil || a.toPort == nil {
		return fmt.Errorf("%w: item repo adapter requires non-nil repo and converters", ports.ErrInvalidInput)
	}
	return a.repo.Put(ctx, a.toPort(item))
}

func (a *itemRepoAdapter[T]) Delete(ctx context.Context, id string) error {
	if a == nil || a.repo == nil {
		return fmt.Errorf("%w: item repo adapter requires non-nil repo", ports.ErrInvalidInput)
	}
	return a.repo.Delete(ctx, id)
}
