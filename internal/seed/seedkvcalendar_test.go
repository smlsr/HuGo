package seed_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugo-ai/hugo/internal/seed"
)

func TestKVCalendarSeedManifest_ValidAndIdempotent(t *testing.T) {
	ctx := context.Background()

	// 1. ValidateDir and LoadManifests accept 293-kv-calendar.yaml in 000-index.yaml.
	fsys := os.DirFS(filepath.Join("..", "..", "seed", "manifests"))
	if err := seed.ValidateDir(fsys); err != nil {
		t.Fatalf("ValidateDir(seed/manifests): %v", err)
	}
	manifests, err := seed.LoadManifests(fsys)
	if err != nil {
		t.Fatalf("LoadManifests(seed/manifests): %v", err)
	}
	found := false
	for _, m := range manifests {
		if m.File == "293-kv-calendar.yaml" {
			found = true
		}
	}
	if !found {
		t.Fatalf("293-kv-calendar.yaml missing from seed/manifests/000-index.yaml")
	}

	// 2. Apply full seed index against SQLite (migrated with bot migrations including 0010_kv_calendar.sql)
	// and verify all KV/calendar entities populate and re-running changes 0 rows.
	coreStore, sqlStore, _, logger := openSeedOpsSQLite(t)
	runner, err := seed.NewRunner(sqlStore, seed.WithFS(fsys), seed.WithLogger(logger))
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}

	r1, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #1: %v", err)
	}
	if r1.RowsChanged != seedOpsFullChanged {
		t.Fatalf("Run #1 rowsChanged = %d, want %d", r1.RowsChanged, seedOpsFullChanged)
	}

	// Verify atlas timezone was updated to America/New_York.
	var atlasTZ string
	if err := coreStore.DB().Raw(`SELECT timezone FROM bots WHERE id = ?`, "01J0SEED0000000000000B0T01").Scan(&atlasTZ).Error; err != nil {
		t.Fatalf("query atlas timezone: %v", err)
	}
	if atlasTZ != "America/New_York" {
		t.Fatalf("atlas timezone = %q, want America/New_York", atlasTZ)
	}

	// Verify seeded row counts for kv_entries, calendar_events, and calendar_reminders.
	for table, want := range map[string]int64{
		"kv_entries":         9,
		"calendar_events":    6,
		"calendar_reminders": 2,
	} {
		var got int64
		if err := coreStore.DB().Table(table).Count(&got).Error; err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if got != want {
			t.Fatalf("table %s count = %d, want %d", table, got, want)
		}
	}

	// Idempotent second run must change 0 rows.
	r2, err := runner.Run(ctx, seed.RunOptions{})
	if err != nil {
		t.Fatalf("Run #2: %v", err)
	}
	if r2.RowsChanged != 0 {
		for _, m := range r2.Manifests {
			if m.Changed > 0 {
				t.Errorf("manifest %s changed %d rows on Run #2", m.File, m.Changed)
			}
		}
		t.Fatalf("Run #2 rowsChanged = %d, want 0", r2.RowsChanged)
	}
}
