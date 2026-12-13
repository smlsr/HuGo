package profile

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type mutableClock struct{ now time.Time }

func (c *mutableClock) Now() time.Time                         { return c.now }
func (c *mutableClock) After(d time.Duration) <-chan time.Time { return time.After(d) }
func (c *mutableClock) Advance(d time.Duration)                { c.now = c.now.Add(d) }

func TestBoundedIdempotencyRepo_LRUEvictionAndTTLExpiry(t *testing.T) {
	clk := &mutableClock{now: time.Date(2026, 12, 12, 18, 0, 0, 0, time.UTC)}
	repo := newBoundedIdempotencyRepo(3, time.Hour, clk)

	ctxA := ports.WithAccount(context.Background(), "acct-a")
	ctxB := ports.WithAccount(context.Background(), "acct-b")

	for i := 1; i <= 3; i++ {
		id := fmt.Sprintf("k%d", i)
		if err := repo.Put(ctxA, httpx.IdempotencyRecord{
			ID:         id,
			StatusCode: http.StatusOK,
			Body:       []byte(id),
		}); err != nil {
			t.Fatalf("Put(%s): %v", id, err)
		}
	}
	if repo.len() != 3 {
		t.Fatalf("len = %d, want 3", repo.len())
	}

	// Touch k1 so k2 becomes the least-recently-used entry.
	if rec, err := repo.Get(ctxA, "k1"); err != nil || string(rec.Body) != "k1" {
		t.Fatalf("Get(k1) = (%+v, %v), want k1", rec, err)
	}

	// Tenant isolation: acct-b cannot see acct-a's key.
	if _, err := repo.Get(ctxB, "k1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Get(k1) err = %v, want ErrNotFound", err)
	}

	// Inserting k4 must evict LRU entry k2 and keep total size capped at 3.
	if err := repo.Put(ctxA, httpx.IdempotencyRecord{
		ID:         "k4",
		StatusCode: http.StatusOK,
		Body:       []byte("k4"),
	}); err != nil {
		t.Fatalf("Put(k4): %v", err)
	}
	if repo.len() != 3 {
		t.Fatalf("len after LRU insert = %d, want 3", repo.len())
	}
	if _, err := repo.Get(ctxA, "k2"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected LRU key k2 evicted, got err=%v", err)
	}
	if _, err := repo.Get(ctxA, "k1"); err != nil {
		t.Fatalf("expected MRU key k1 retained, got err=%v", err)
	}

	// Advance clock past TTL; reads and subsequent puts evict expired entries.
	clk.Advance(time.Hour + time.Minute)
	if _, err := repo.Get(ctxA, "k1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expected expired key k1 evicted, got err=%v", err)
	}
	if err := repo.Put(ctxA, httpx.IdempotencyRecord{
		ID:         "k5",
		StatusCode: http.StatusOK,
		Body:       []byte("k5"),
	}); err != nil {
		t.Fatalf("Put(k5): %v", err)
	}
	if repo.len() != 1 {
		t.Fatalf("len after TTL purge = %d, want 1", repo.len())
	}
}
