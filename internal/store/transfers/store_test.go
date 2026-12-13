// Ticket: CAP-TASK-TRANSFER-ATTACH-02
package transfers_test

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fakeClock struct{ now time.Time }

func (f *fakeClock) Now() time.Time                         { return f.now }
func (f *fakeClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

func openTestStore(t *testing.T) (*transfers.Store, *fakeClock) {
	t.Helper()
	db, err := transfers.OpenSQLite("file:" + filepath.Join(t.TempDir(), "transfers.db"))
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	clk := &fakeClock{now: time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)}
	st, err := transfers.New(db, clk)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := st.EnsureSQLiteSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSQLiteSchema: %v", err)
	}
	// Minimal companion tables for lookup tests.
	stmts := []string{
		`CREATE TABLE bots (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, name TEXT NOT NULL, placement TEXT NOT NULL, deleted_at TEXT)`,
		`CREATE TABLE runs (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, bot_id TEXT NOT NULL, conversation_id TEXT NOT NULL, status TEXT NOT NULL, fence INTEGER NOT NULL, started_at TEXT NOT NULL)`,
		`CREATE TABLE approvals (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, run_id TEXT NOT NULL, status TEXT NOT NULL)`,
		`CREATE TABLE devices (id TEXT PRIMARY KEY, account_id TEXT NOT NULL, name TEXT NOT NULL, kind TEXT NOT NULL, last_seen_at TEXT, revoked_at TEXT, created_at TEXT NOT NULL)`,
		`INSERT INTO bots VALUES ('01J0SEED0000000000000B0T01', '01J0000000000000000000ACME', 'atlas', 'local', NULL)`,
		`INSERT INTO runs VALUES ('01J0SEED000000000000RVN001', '01J0000000000000000000ACME', '01J0SEED0000000000000B0T01', '01J0SEED000000000000C0NV01', 'running', 41, '2026-12-12T13:00:00Z')`,
		`INSERT INTO devices VALUES ('01J0SEED000000000000DEV001', '01J0000000000000000000ACME', 'acme-host-01', 'desktop', '2026-12-12T13:59:30Z', NULL, '2026-01-01T00:00:00Z')`,
		`INSERT INTO devices VALUES ('01J0SEED000000000000DEV002', '01J0000000000000000000ACME', 'acme-companion-01', 'companion', '2026-12-12T13:59:45Z', NULL, '2026-01-01T00:05:00Z')`,
	}
	for _, s := range stmts {
		if err := db.Exec(s).Error; err != nil {
			t.Fatalf("seed stmt: %v", err)
		}
	}
	return st, clk
}

func TestStoreLifecycleSingleInFlightCancelAndTenantIsolation(t *testing.T) {
	st, clk := openTestStore(t)
	acmeCtx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	globexCtx := ports.WithAccount(context.Background(), "01J0000000000000000000GLOB")

	tx1, err := st.Create(acmeCtx, transfers.RunTransfer{
		BotID:           "01J0SEED0000000000000B0T01",
		RunID:           "01J0SEED000000000000RVN001",
		SourceDeviceID:  "01J0SEED000000000000DEV001",
		TargetDeviceID:  "01J0SEED000000000000DEV002",
		Mode:            transfers.ModeCheckpoint,
		FromFence:       41,
		RequestedByKind: transfers.ActorUser,
		RequestedByID:   "01J00000000000000000000001",
	})
	if err != nil {
		t.Fatalf("Create tx1: %v", err)
	}
	if tx1.Status != transfers.StatusRequested {
		t.Fatalf("tx1.Status = %q, want requested", tx1.Status)
	}

	// Single in-flight per run_id enforced.
	if _, err := st.Create(acmeCtx, transfers.RunTransfer{
		BotID:           "01J0SEED0000000000000B0T01",
		RunID:           "01J0SEED000000000000RVN001",
		SourceDeviceID:  "01J0SEED000000000000DEV001",
		TargetDeviceID:  "01J0SEED000000000000DEV002",
		Mode:            transfers.ModeCheckpoint,
		FromFence:       41,
		RequestedByKind: transfers.ActorUser,
		RequestedByID:   "01J00000000000000000000001",
	}); !errors.Is(err, transfers.ErrTransferInFlight) {
		t.Fatalf("duplicate in-flight err = %v, want ErrTransferInFlight", err)
	}

	// Cross-tenant Get / ListForRun return ErrNotFound.
	if _, err := st.Get(globexCtx, tx1.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Get err = %v, want ErrNotFound", err)
	}
	if _, err := st.ListForRun(globexCtx, "01J0SEED000000000000RVN001", "", 10); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ListForRun err = %v, want ErrNotFound", err)
	}

	// Transition requested -> parked -> cancelled works before grant.
	clk.now = clk.now.Add(time.Second)
	tx1, err = st.TransitionParked(acmeCtx, tx1.ID, transfers.ParkedUpdate{
		SnapshotSHA256:    strings.Repeat("a", 64),
		ManifestSHA256:    strings.Repeat("b", 64),
		PromptPackSHA:     strings.Repeat("c", 64),
		KVSnapshotVersion: 5,
		AttachmentCount:   2,
		BytesTotal:        2048,
		BytesMoved:        1024,
	})
	if err != nil {
		t.Fatalf("TransitionParked: %v", err)
	}
	tx1, err = st.TransitionCancelled(acmeCtx, tx1.ID)
	if err != nil {
		t.Fatalf("TransitionCancelled while parked: %v", err)
	}
	if tx1.Status != transfers.StatusCancelled || tx1.CompletedAt == nil {
		t.Fatalf("cancelled tx1 = %+v", tx1)
	}

	// After cancel, a new transfer for the same run succeeds and runs requested -> parked -> granted -> resumed.
	clk.now = clk.now.Add(time.Second)
	tx2, err := st.Create(acmeCtx, transfers.RunTransfer{
		BotID:           "01J0SEED0000000000000B0T01",
		RunID:           "01J0SEED000000000000RVN001",
		SourceDeviceID:  "01J0SEED000000000000DEV001",
		TargetDeviceID:  "01J0SEED000000000000DEV002",
		Mode:            transfers.ModeLive,
		FromFence:       41,
		RequestedByKind: transfers.ActorUser,
		RequestedByID:   "01J00000000000000000000001",
	})
	if err != nil {
		t.Fatalf("Create tx2: %v", err)
	}
	if _, err := st.TransitionParked(acmeCtx, tx2.ID, transfers.ParkedUpdate{
		SnapshotSHA256: strings.Repeat("d", 64),
		PromptPackSHA:  strings.Repeat("e", 64),
		BytesTotal:     4096,
		BytesMoved:     4096,
	}); err != nil {
		t.Fatalf("TransitionParked tx2: %v", err)
	}
	if _, err := st.ClaimGrant(acmeCtx, tx2.ID); err != nil {
		t.Fatalf("ClaimGrant tx2: %v", err)
	}
	if _, err := st.RecordGrantFence(acmeCtx, tx2.ID, 42); err != nil {
		t.Fatalf("RecordGrantFence tx2: %v", err)
	}
	// Cancel AFTER granted MUST be refused with ErrCannotCancel.
	if _, err := st.TransitionCancelled(acmeCtx, tx2.ID); !errors.Is(err, transfers.ErrCannotCancel) {
		t.Fatalf("cancel after granted err = %v, want ErrCannotCancel", err)
	}
	// ClaimGrant after cancel returns ErrTransferCancelled.
	if _, err := st.ClaimGrant(acmeCtx, tx1.ID); !errors.Is(err, transfers.ErrTransferCancelled) {
		t.Fatalf("ClaimGrant on cancelled tx1 err = %v, want ErrTransferCancelled", err)
	}
	tx2, err = st.TransitionResumed(acmeCtx, tx2.ID, 4096)
	if err != nil {
		t.Fatalf("TransitionResumed tx2: %v", err)
	}
	if tx2.Status != transfers.StatusResumed || tx2.ToFence == nil || *tx2.ToFence != 42 {
		t.Fatalf("resumed tx2 = %+v", tx2)
	}

	// ListForRun returns newest first (tx2 then tx1) with working cursor pagination.
	p1, err := st.ListForRun(acmeCtx, "01J0SEED000000000000RVN001", "", 1)
	if err != nil || len(p1.Items) != 1 || p1.Items[0].ID != tx2.ID || p1.NextCursor == "" {
		t.Fatalf("page1 = %+v, err=%v", p1, err)
	}
	p2, err := st.ListForRun(acmeCtx, "01J0SEED000000000000RVN001", p1.NextCursor, 5)
	if err != nil || len(p2.Items) != 1 || p2.Items[0].ID != tx1.ID || p2.NextCursor != "" {
		t.Fatalf("page2 = %+v, err=%v", p2, err)
	}
}

func TestStoreTranslateErrorDuplicateKeyReturnsErrTransferInFlight(t *testing.T) {
	// Open SQLite via internal/store/core which configures GORM TranslateError=true
	// and translates unique violations into gorm.ErrDuplicatedKey (matching production).
	dsn := "file:" + filepath.Join(t.TempDir(), "translate_err.db")
	coreStore, err := core.Open(context.Background(), core.Config{
		Dialect: core.DialectSQLite,
		DSN:     dsn,
	})
	if err != nil {
		t.Fatalf("core.Open: %v", err)
	}
	t.Cleanup(func() { _ = coreStore.Close() })
	clk := &fakeClock{now: time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)}
	st, err := transfers.New(coreStore.DB(), clk)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := st.EnsureSQLiteSchema(context.Background()); err != nil {
		t.Fatalf("EnsureSQLiteSchema: %v", err)
	}
	ctx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	req := transfers.RunTransfer{
		BotID:           "01J0SEED0000000000000B0T01",
		RunID:           "01J0SEED000000000000RVN001",
		SourceDeviceID:  "01J0SEED000000000000DEV001",
		TargetDeviceID:  "01J0SEED000000000000DEV002",
		Mode:            transfers.ModeCheckpoint,
		FromFence:       41,
		RequestedByKind: transfers.ActorUser,
		RequestedByID:   "01J00000000000000000000001",
	}
	if _, err := st.Create(ctx, req); err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if _, err := st.Create(ctx, req); !errors.Is(err, transfers.ErrTransferInFlight) {
		t.Fatalf("second Create with TranslateError=true err = %v, want ErrTransferInFlight", err)
	}
}

func TestStoreKeysetPaginationSameSecondNanoseconds(t *testing.T) {
	st, clk := openTestStore(t)
	ctx := ports.WithAccount(context.Background(), "01J0000000000000000000ACME")
	base := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)

	// Three rows in the exact same second with fractional nanoseconds that
	// sort WRONG under variable-width RFC3339Nano ("...Z" > "...000000001Z" > "...1Z").
	times := []time.Time{
		base,                             // .000000000 (oldest)
		base.Add(1 * time.Nanosecond),    // .000000001 (middle)
		base.Add(100 * time.Millisecond), // .100000000 (newest)
	}
	createdIDs := make([]string, 0, len(times))
	for _, ts := range times {
		clk.now = ts
		tx, err := st.Create(ctx, transfers.RunTransfer{
			BotID:           "01J0SEED0000000000000B0T01",
			RunID:           "01J0SEED000000000000RVN001",
			SourceDeviceID:  "01J0SEED000000000000DEV001",
			TargetDeviceID:  "01J0SEED000000000000DEV002",
			Mode:            transfers.ModeCheckpoint,
			FromFence:       41,
			RequestedByKind: transfers.ActorUser,
			RequestedByID:   "01J00000000000000000000001",
		})
		if err != nil {
			t.Fatalf("Create at %v: %v", ts, err)
		}
		if _, err := st.TransitionCancelled(ctx, tx.ID); err != nil {
			t.Fatalf("TransitionCancelled: %v", err)
		}
		createdIDs = append(createdIDs, tx.ID)
	}

	// Expected strict descending order: newest (.100s) -> middle (.000000001s) -> oldest (.000000000s).
	wantOrder := []string{createdIDs[2], createdIDs[1], createdIDs[0]}
	var gotOrder []string
	cursor := ""
	for i := 0; i < 5; i++ {
		page, err := st.ListForRun(ctx, "01J0SEED000000000000RVN001", cursor, 1)
		if err != nil {
			t.Fatalf("ListForRun iter %d: %v", i, err)
		}
		for _, item := range page.Items {
			gotOrder = append(gotOrder, item.ID)
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	if len(gotOrder) != len(wantOrder) {
		t.Fatalf("paginated count = %d (%v), want %d (%v)", len(gotOrder), gotOrder, len(wantOrder), wantOrder)
	}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("order[%d] = %s, want %s (full got=%v want=%v)", i, gotOrder[i], wantOrder[i], gotOrder, wantOrder)
		}
	}
}
