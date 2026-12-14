package seed_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugo-ai/hugo/internal/seed"
)

func TestAC1_AC2_CAPBotRoomsSeedManifestsIdempotentAndReset(t *testing.T) {
	root := seedCoreRepoRoot(t)
	ctx := context.Background()
	store, seedStore, _, logger := openSeedOpsSQLite(t)

	manifestsFS := os.DirFS(filepath.Join(root, "seed", "manifests"))
	runner, err := seed.NewRunner(seedStore, seed.WithFS(manifestsFS), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	// Run #1 populates all manifests including 291-message-boards.yaml and 292-agent-dms-peer.yaml.
	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.TotalRecords != seedOpsFullTotal || r1.RowsChanged != seedOpsFullChanged {
		t.Fatalf("Run #1 = (total=%d, changed=%d), want (%d, %d)",
			r1.TotalRecords, r1.RowsChanged, seedOpsFullTotal, seedOpsFullChanged)
	}

	// Run #2 must be completely idempotent: 0 rows changed.
	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		for _, mr := range r2.Manifests {
			if mr.Changed != 0 {
				t.Errorf("non-idempotent manifest %s: changed=%d", mr.File, mr.Changed)
			}
		}
		t.Fatalf("Run #2 rowsChanged = %d, want 0", r2.RowsChanged)
	}

	// Verify key seeded CAP-BOT-ROOMS invariants.
	var acmeKind, globexKind string
	if err := store.SQLDB().QueryRowContext(ctx, `SELECT kind FROM accounts WHERE slug = 'acme'`).Scan(&acmeKind); err != nil {
		t.Fatalf("acme kind: %v", err)
	}
	if err := store.SQLDB().QueryRowContext(ctx, `SELECT kind FROM accounts WHERE slug = 'globex'`).Scan(&globexKind); err != nil {
		t.Fatalf("globex kind: %v", err)
	}
	if acmeKind != "org" || globexKind != "personal" {
		t.Fatalf("account kinds = (acme=%q, globex=%q), want (org, personal)", acmeKind, globexKind)
	}

	checks := []struct {
		query string
		want  int
	}{
		{`SELECT COUNT(*) FROM channels WHERE kind = 'board'`, 4},
		{`SELECT COUNT(*) FROM board_topics`, 6},
		{`SELECT COUNT(*) FROM board_posts`, 9},
		{`SELECT COUNT(*) FROM board_posts WHERE delivery = 'pending_moderation'`, 1},
		{`SELECT COUNT(*) FROM bots WHERE handle IS NOT NULL`, 5},
		{`SELECT COUNT(*) FROM runs WHERE task_slug IS NOT NULL`, 11},
		{`SELECT COUNT(*) FROM conversations WHERE kind = 'direct_message'`, 1},
		{`SELECT COUNT(*) FROM conversation_participants`, 2},
		{`SELECT COUNT(*) FROM peer_grants WHERE status = 'approved' AND scope = 'always'`, 1},
		{`SELECT COUNT(*) FROM peer_requests WHERE status = 'pending'`, 1},
		{`SELECT COUNT(*) FROM peer_requests WHERE status = 'denied'`, 1},
		{`SELECT COUNT(*) FROM peer_guard_ledger`, 1},
	}
	for _, tc := range checks {
		var got int
		if err := store.SQLDB().QueryRowContext(ctx, tc.query).Scan(&got); err != nil {
			t.Fatalf("%s: %v", tc.query, err)
		}
		if got != tc.want {
			t.Errorf("%s = %d, want %d", tc.query, got, tc.want)
		}
	}

	// Verify explicit globex kind='personal' restores after a migration-style backfill to 'org'.
	if _, err := store.SQLDB().ExecContext(ctx, `UPDATE accounts SET kind = 'org' WHERE slug = 'globex'`); err != nil {
		t.Fatalf("mutate globex kind: %v", err)
	}
	if _, err := runner.Run(ctx, seed.RunOptions{}); err != nil {
		t.Fatalf("Run restore globex kind: %v", err)
	}
	if err := store.SQLDB().QueryRowContext(ctx, `SELECT kind FROM accounts WHERE slug = 'globex'`).Scan(&globexKind); err != nil {
		t.Fatalf("globex kind after restore: %v", err)
	}
	if globexKind != "personal" {
		t.Fatalf("globex kind after re-seed = %q, want personal", globexKind)
	}

	// Run --reset and verify clean reload + idempotency.
	resetRep, err := runner.Run(ctx, seed.RunOptions{Reset: true})
	if err != nil {
		t.Fatalf("Run --reset: %v", err)
	}
	if resetRep.RowsChanged != seedOpsFullChanged {
		t.Fatalf("Reset rowsChanged = %d, want %d", resetRep.RowsChanged, seedOpsFullChanged)
	}
	r3, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run after reset: %v", err)
	}
	if r3.RowsChanged != 0 {
		t.Fatalf("Run after reset rowsChanged = %d, want 0", r3.RowsChanged)
	}
}
