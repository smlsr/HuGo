package attachments

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func TestBoundedIdempotencyRepoPrunesExpiredAndEvictsOldest(t *testing.T) {
	clk := fakes.NewFakeClock(time.Date(2026, 12, 13, 0, 0, 0, 0, time.UTC))
	repo := newBoundedIdempotencyRepo(3, clk)
	ctx := ports.WithAccount(context.Background(), "acct-1")

	now := clk.Now().UTC()
	put := func(id string, ttl time.Duration) {
		t.Helper()
		if err := repo.Put(ctx, httpx.IdempotencyRecord{
			ID:        id,
			Key:       id,
			CreatedAt: now,
			ExpiresAt: now.Add(ttl),
			Body:      []byte(id),
		}); err != nil {
			t.Fatalf("Put(%s): %v", id, err)
		}
	}

	put("k1", 5*time.Minute)
	put("k2", time.Hour)
	put("k3", time.Hour)

	// Advance past k1 expiry; inserting k4 should prune expired k1 and keep k2/k3.
	clk.Advance(10 * time.Minute)
	now = clk.Now().UTC()
	put("k4", time.Hour)

	if _, err := repo.Get(ctx, "k1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("expired k1 should be pruned, got err=%v", err)
	}
	for _, id := range []string{"k2", "k3", "k4"} {
		if _, err := repo.Get(ctx, id); err != nil {
			t.Fatalf("expected live %s to remain, got err=%v", id, err)
		}
	}

	// Inserting k5 when all 3 entries are live must evict oldest (k2) and keep cap at 3.
	put("k5", time.Hour)
	if _, err := repo.Get(ctx, "k2"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("oldest live k2 should be evicted, got err=%v", err)
	}
	for _, id := range []string{"k3", "k4", "k5"} {
		if _, err := repo.Get(ctx, id); err != nil {
			t.Fatalf("expected %s to remain after eviction, got err=%v", id, err)
		}
	}
	page, err := repo.List(ctx, ports.ListOpts{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(page.Items) != 3 {
		t.Fatalf("repo size = %d, want capped at 3", len(page.Items))
	}
}
