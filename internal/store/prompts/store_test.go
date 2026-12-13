package prompts_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/pkg/ports"
	corefakes "github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

const (
	testAcct  = "01J0000000000000000000ACME"
	testBot   = "01J0SEED0000000000000B0T01"
	testActor = "01J00000000000000000ACME01"
)

func newTestPromptStore(t *testing.T) (*promptstore.Store, *corefakes.FakeClock) {
	t.Helper()
	ctx := context.Background()
	clk := corefakes.NewFakeClock(time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC))
	cs, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectSQLite,
		DSN:     "file:" + filepath.Join(t.TempDir(), "prompts.db") + "?_pragma=foreign_keys(1)",
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	st, err := promptstore.NewFromGORM(cs.DB(), promptstore.DialectSQLite, promptstore.WithClock(clk))
	if err != nil {
		t.Fatalf("NewFromGORM: %v", err)
	}
	if err := st.AutoMigrate(ctx); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}
	return st, clk
}

func TestRevertArchivesSiblingWithRevision(t *testing.T) {
	st, clk := newTestPromptStore(t)
	ctx := ports.WithAccount(context.Background(), testAcct)

	// Create and activate override A.
	ovA, err := st.CreateDraft(ctx, promptstore.CreateDraftInput{
		ScopeKind: string(catalog.ScopeBot),
		ScopeID:   testBot,
		SlotID:    "turn.clock",
		Mode:      "append",
		Template:  "Rule A v1",
		Actor:     testActor,
	})
	if err != nil {
		t.Fatalf("CreateDraft A: %v", err)
	}
	ovA, err = st.Activate(ctx, ovA.ID, nil, testActor)
	if err != nil {
		t.Fatalf("Activate A: %v", err)
	}

	clk.Advance(time.Minute)

	// Create and activate override B (this archives A).
	ovB, err := st.CreateDraft(ctx, promptstore.CreateDraftInput{
		ScopeKind: string(catalog.ScopeBot),
		ScopeID:   testBot,
		SlotID:    "turn.clock",
		Mode:      "append",
		Template:  "Rule B v1",
		Actor:     testActor,
	})
	if err != nil {
		t.Fatalf("CreateDraft B: %v", err)
	}
	ovB, err = st.Activate(ctx, ovB.ID, nil, testActor)
	if err != nil {
		t.Fatalf("Activate B: %v", err)
	}

	clk.Advance(time.Minute)

	// Revert A to version 2 (where A was active) -> B MUST be archived with version+1 AND a revision row!
	revertedA, err := st.Revert(ctx, ovA.ID, ovA.Version, "rollback to A", testActor)
	if err != nil {
		t.Fatalf("Revert A: %v", err)
	}
	if revertedA.Status != promptstore.StatusActive {
		t.Fatalf("reverted A status = %q, want active", revertedA.Status)
	}

	gotB, err := st.Get(ctx, ovB.ID)
	if err != nil {
		t.Fatalf("Get B: %v", err)
	}
	if gotB.Status != promptstore.StatusArchived {
		t.Fatalf("sibling B status = %q, want archived", gotB.Status)
	}
	if gotB.Version != ovB.Version+1 {
		t.Fatalf("sibling B version = %d, want %d", gotB.Version, ovB.Version+1)
	}

	revsB, err := st.ListRevisions(ctx, ovB.ID, "", 20)
	if err != nil {
		t.Fatalf("ListRevisions B: %v", err)
	}
	foundArchivedRev := false
	for _, rev := range revsB.Items {
		if rev.Version == gotB.Version && rev.Status == promptstore.StatusArchived {
			foundArchivedRev = true
		}
	}
	if !foundArchivedRev {
		t.Fatalf("expected archived revision row at version %d for sibling B, got %+v", gotB.Version, revsB.Items)
	}
}

func TestUpsertSyncedArchivesOlderActive(t *testing.T) {
	st, _ := newTestPromptStore(t)
	ctx := ports.WithAccount(context.Background(), testAcct)
	acct := testAcct

	t1 := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(5 * time.Minute)
	t0 := t1.Add(-5 * time.Minute)

	// 1. Insert active override A at t1.
	ovA := promptstore.PromptOverride{
		ID:          "01J0SY0000000000000000000A",
		AccountID:   &acct,
		ScopeKind:   string(catalog.ScopeBot),
		ScopeID:     testBot,
		SlotID:      "turn.clock",
		Mode:        "append",
		Template:    "Synced A",
		VarsDefault: "{}",
		Status:      promptstore.StatusActive,
		Version:     2,
		Checksum:    "chk-a",
		CreatedBy:   testActor,
		CreatedAt:   t1,
		UpdatedAt:   t1,
	}
	if err := st.UpsertSynced(ctx, ovA); err != nil {
		t.Fatalf("UpsertSynced A: %v", err)
	}

	// 2. Sync newer active sibling B at t2 -> A MUST be archived WITHOUT mutating A.UpdatedAt!
	ovB := ovA
	ovB.ID = "01J0SY0000000000000000000B"
	ovB.Template = "Synced B"
	ovB.Checksum = "chk-b"
	ovB.CreatedAt = t2
	ovB.UpdatedAt = t2
	if err := st.UpsertSynced(ctx, ovB); err != nil {
		t.Fatalf("UpsertSynced B: %v", err)
	}

	gotA, err := st.Get(ctx, ovA.ID)
	if err != nil {
		t.Fatalf("Get A: %v", err)
	}
	if gotA.Status != promptstore.StatusArchived {
		t.Fatalf("older sibling A status = %q, want archived", gotA.Status)
	}
	if !gotA.UpdatedAt.Equal(t1) {
		t.Fatalf("older sibling A UpdatedAt mutated: got %v, want %v", gotA.UpdatedAt, t1)
	}

	gotB, err := st.Get(ctx, ovB.ID)
	if err != nil {
		t.Fatalf("Get B: %v", err)
	}
	if gotB.Status != promptstore.StatusActive {
		t.Fatalf("newer sibling B status = %q, want active", gotB.Status)
	}

	// 3. Out-of-order sync of older active sibling C at t0 -> C is archived while B stays active!
	ovC := ovA
	ovC.ID = "01J0SY0000000000000000000C"
	ovC.Template = "Synced C (older)"
	ovC.Checksum = "chk-c"
	ovC.CreatedAt = t0
	ovC.UpdatedAt = t0
	if err := st.UpsertSynced(ctx, ovC); err != nil {
		t.Fatalf("UpsertSynced C: %v", err)
	}
	gotC, err := st.Get(ctx, ovC.ID)
	if err != nil {
		t.Fatalf("Get C: %v", err)
	}
	if gotC.Status != promptstore.StatusArchived {
		t.Fatalf("out-of-order older C status = %q, want archived", gotC.Status)
	}
	gotBAgain, err := st.Get(ctx, ovB.ID)
	if err != nil || gotBAgain.Status != promptstore.StatusActive {
		t.Fatalf("newer B must stay active, got status=%q err=%v", gotBAgain.Status, err)
	}
}

func TestUpsertSyncedStaleReplayIgnored(t *testing.T) {
	st, _ := newTestPromptStore(t)
	ctx := ports.WithAccount(context.Background(), testAcct)
	acct := testAcct

	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	ovV3 := promptstore.PromptOverride{
		ID:          "01J0ST00000000000000000001",
		AccountID:   &acct,
		ScopeKind:   string(catalog.ScopeBot),
		ScopeID:     testBot,
		SlotID:      "turn.clock",
		Mode:        "append",
		Template:    "Current V3",
		VarsDefault: "{}",
		Status:      promptstore.StatusActive,
		Version:     3,
		Checksum:    "chk-v3",
		CreatedBy:   testActor,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := st.UpsertSynced(ctx, ovV3); err != nil {
		t.Fatalf("UpsertSynced V3: %v", err)
	}

	// Replay stale V2 for the same ID -> must be ignored cleanly.
	ovV2 := ovV3
	ovV2.Version = 2
	ovV2.Template = "Stale V2"
	ovV2.Checksum = "chk-v2"
	if err := st.UpsertSynced(ctx, ovV2); err != nil {
		t.Fatalf("UpsertSynced stale V2: %v", err)
	}

	got, err := st.Get(ctx, ovV3.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Version != 3 || got.Template != "Current V3" {
		t.Fatalf("stale replay overwrote newer row! got version=%d template=%q", got.Version, got.Template)
	}
}
