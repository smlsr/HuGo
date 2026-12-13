package profile

import (
	"container/list"
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const defaultIdempotencyMaxEntries = 4096

type idemEntryKey struct {
	accountID string
	id        string
}

type idemEntry struct {
	key idemEntryKey
	rec httpx.IdempotencyRecord
}

// boundedIdempotencyRepo is an in-memory, tenant-scoped, TTL-evicting LRU
// ports.Repo[httpx.IdempotencyRecord] used as the production-safe fallback when
// no shared IdempotencyRepo is injected into Handler.
type boundedIdempotencyRepo struct {
	mu         sync.Mutex
	maxEntries int
	ttl        time.Duration
	clock      ports.Clock
	entries    map[idemEntryKey]*list.Element
	lru        *list.List
}

func newBoundedIdempotencyRepo(maxEntries int, ttl time.Duration, clock ports.Clock) *boundedIdempotencyRepo {
	if maxEntries <= 0 {
		maxEntries = defaultIdempotencyMaxEntries
	}
	if ttl <= 0 {
		ttl = httpx.DefaultIdempotencyTTL
	}
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &boundedIdempotencyRepo{
		maxEntries: maxEntries,
		ttl:        ttl,
		clock:      clock,
		entries:    make(map[idemEntryKey]*list.Element),
		lru:        list.New(),
	}
}

func (r *boundedIdempotencyRepo) Get(ctx context.Context, id string) (httpx.IdempotencyRecord, error) {
	var zero httpx.IdempotencyRecord
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return zero, err
	}
	key := idemEntryKey{accountID: acct, id: id}

	r.mu.Lock()
	defer r.mu.Unlock()

	elem, ok := r.entries[key]
	if !ok {
		return zero, ports.ErrNotFound
	}
	ent := elem.Value.(*idemEntry)
	if r.isExpiredLocked(ent.rec, r.clock.Now().UTC()) {
		r.removeElementLocked(elem)
		return zero, ports.ErrNotFound
	}
	r.lru.MoveToFront(elem)
	return httpx.CloneIdempotencyRecord(ent.rec), nil
}

func (r *boundedIdempotencyRepo) Put(ctx context.Context, rec httpx.IdempotencyRecord) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(rec.ID) == "" {
		return fmt.Errorf("%w: empty idempotency record id", ports.ErrInvalidInput)
	}

	now := r.clock.Now().UTC()
	stored := httpx.CloneIdempotencyRecord(rec)
	stored.AccountID = acct
	if stored.CreatedAt.IsZero() {
		stored.CreatedAt = now
	}
	if stored.ExpiresAt.IsZero() {
		stored.ExpiresAt = stored.CreatedAt.Add(r.ttl)
	}
	key := idemEntryKey{accountID: acct, id: stored.ID}

	r.mu.Lock()
	defer r.mu.Unlock()

	r.evictExpiredLocked(now)
	if elem, ok := r.entries[key]; ok {
		elem.Value.(*idemEntry).rec = stored
		r.lru.MoveToFront(elem)
		return nil
	}

	elem := r.lru.PushFront(&idemEntry{key: key, rec: stored})
	r.entries[key] = elem
	for r.lru.Len() > r.maxEntries {
		tail := r.lru.Back()
		if tail == nil {
			break
		}
		r.removeElementLocked(tail)
	}
	return nil
}

func (r *boundedIdempotencyRepo) Delete(ctx context.Context, id string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	key := idemEntryKey{accountID: acct, id: id}

	r.mu.Lock()
	defer r.mu.Unlock()

	elem, ok := r.entries[key]
	if !ok {
		return ports.ErrNotFound
	}
	r.removeElementLocked(elem)
	return nil
}

func (r *boundedIdempotencyRepo) List(ctx context.Context, opts ports.ListOpts) (ports.Page[httpx.IdempotencyRecord], error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ports.Page[httpx.IdempotencyRecord]{}, err
	}
	now := r.clock.Now().UTC()

	r.mu.Lock()
	r.evictExpiredLocked(now)
	matched := make([]httpx.IdempotencyRecord, 0, len(r.entries))
	for k, elem := range r.entries {
		if k.accountID != acct {
			continue
		}
		matched = append(matched, httpx.CloneIdempotencyRecord(elem.Value.(*idemEntry).rec))
	}
	r.mu.Unlock()

	sort.Slice(matched, func(i, j int) bool {
		return matched[i].ID < matched[j].ID
	})

	start := 0
	if opts.Cursor != "" {
		for start < len(matched) && matched[start].ID <= opts.Cursor {
			start++
		}
	}
	limit := opts.Limit
	if limit <= 0 || start+limit > len(matched) {
		limit = len(matched) - start
	}
	end := start + limit
	var next string
	if end < len(matched) {
		next = matched[end-1].ID
	}
	return ports.Page[httpx.IdempotencyRecord]{
		Items:      matched[start:end],
		NextCursor: next,
	}, nil
}

func (r *boundedIdempotencyRepo) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lru.Len()
}

func (r *boundedIdempotencyRepo) isExpiredLocked(rec httpx.IdempotencyRecord, now time.Time) bool {
	if !rec.ExpiresAt.IsZero() {
		return !now.Before(rec.ExpiresAt)
	}
	if !rec.CreatedAt.IsZero() {
		return !now.Before(rec.CreatedAt.Add(r.ttl))
	}
	return false
}

func (r *boundedIdempotencyRepo) evictExpiredLocked(now time.Time) {
	for elem := r.lru.Back(); elem != nil; {
		prev := elem.Prev()
		ent := elem.Value.(*idemEntry)
		if r.isExpiredLocked(ent.rec, now) {
			r.removeElementLocked(elem)
		}
		elem = prev
	}
}

func (r *boundedIdempotencyRepo) removeElementLocked(elem *list.Element) {
	if elem == nil {
		return
	}
	ent := elem.Value.(*idemEntry)
	delete(r.entries, ent.key)
	r.lru.Remove(elem)
}
