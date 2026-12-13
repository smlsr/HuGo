package attachments

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

type fixedClock struct{ t time.Time }

func (c *fixedClock) Now() time.Time                         { return c.t }
func (c *fixedClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

const (
	testSHA1 = "9f2c5b1e7a3d4c6b8e0f1a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f"
	testSHA2 = "1111111111111111111111111111111111111111111111111111111111111111"
)

func openTestStore(t *testing.T) (*Store, *sql.DB, *fixedClock) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "attachments.sqlite")
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	mr, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := mr.Up(context.Background()); err != nil {
		t.Fatalf("migrate.Up: %v", err)
	}

	clk := &fixedClock{t: time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)}
	st, err := NewFromSQL(sqlDB, DialectSQLite, WithClock(clk))
	if err != nil {
		t.Fatalf("NewFromSQL: %v", err)
	}
	return st, sqlDB, clk
}

func seedBotTables(t *testing.T, db *sql.DB) {
	t.Helper()
	stmts := []string{
		`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
		 VALUES ('bot_acme', 'acct_acme', 'Atlas', 'be helpful', '{}', 'host', 'supervised', 1, 1, '2026-12-12T10:00:00Z'),
		        ('bot_globex', 'acct_globex', 'Nova', 'be helpful', '{}', 'host', 'supervised', 1, 1, '2026-12-12T10:00:00Z')`,
		`INSERT INTO conversations (id, account_id, bot_id, kind, title, created_at)
		 VALUES ('conv_acme', 'acct_acme', 'bot_acme', 'direct', 'Chat', '2026-12-12T10:00:00Z'),
		        ('conv_globex', 'acct_globex', 'bot_globex', 'direct', 'Chat', '2026-12-12T10:00:00Z')`,
		`INSERT INTO runs (id, account_id, bot_id, conversation_id, origin, status, fence, started_at)
		 VALUES ('run_acme', 'acct_acme', 'bot_acme', 'conv_acme', 'chat', 'running', 1, '2026-12-12T10:00:00Z'),
		        ('run_globex', 'acct_globex', 'bot_globex', 'conv_globex', 'chat', 'running', 1, '2026-12-12T10:00:00Z')`,
		`INSERT INTO routines (id, account_id, bot_id, name, instruction, enabled, remember_items, retry, version)
		 VALUES ('rtn_acme', 'acct_acme', 'bot_acme', 'morning-brief', 'compile brief', 1, 0, '{}', 1),
		        ('rtn_globex', 'acct_globex', 'bot_globex', 'nightly', 'nightly', 1, 0, '{}', 1)`,
		`INSERT INTO routine_runs (fire_id, account_id, routine_id, trigger_id, scheduled_at, status, run_id, created_at)
		 VALUES ('fire_acme_1', 'acct_acme', 'rtn_acme', 'trg_acme', '2026-12-12T14:00:00Z', 'done', 'run_acme', '2026-12-12T14:00:00Z'),
		        ('fire_globex_1', 'acct_globex', 'rtn_globex', 'trg_globex', '2026-12-12T14:00:00Z', 'done', 'run_globex', '2026-12-12T14:00:00Z')`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatalf("seed statement %s: %v", s, err)
		}
	}
}

func strPtr(s string) *string { return &s }

func TestStoreCRUDPaginationTenantIsolationAndRoutineOutput(t *testing.T) {
	st, sqlDB, clk := openTestStore(t)
	seedBotTables(t, sqlDB)

	acmeCtx := ports.WithAccount(context.Background(), "acct_acme")
	globexCtx := ports.WithAccount(context.Background(), "acct_globex")

	// Missing account fails closed.
	if _, err := st.List(context.Background(), ListFilter{}); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("List without account err = %v, want ErrMissingAccount", err)
	}

	// Create 3 Acme attachments at distinct timestamps + 1 Globex attachment.
	a1, err := st.Create(acmeCtx, TaskAttachment{
		BotID:         strPtr("bot_acme"),
		RunID:         strPtr("run_acme"),
		Direction:     "input",
		Role:          "input",
		Source:        "user",
		BlobSHA256:    testSHA1,
		Filename:      "targets.csv",
		MimeType:      "text/csv",
		SizeBytes:     512,
		Tainted:       false,
		CreatedByKind: "user",
		CreatedByID:   "usr_acme_1",
	})
	if err != nil {
		t.Fatalf("Create a1: %v", err)
	}
	clk.t = clk.t.Add(time.Minute)
	a2, err := st.Create(acmeCtx, TaskAttachment{
		BotID:         strPtr("bot_acme"),
		RunID:         strPtr("run_acme"),
		RoutineID:     strPtr("rtn_acme"),
		RoutineFireID: strPtr("fire_acme_1"),
		Direction:     "output",
		Role:          "report",
		Source:        "routine_output",
		BlobSHA256:    testSHA2,
		Filename:      "report.md",
		MimeType:      "text/markdown",
		SizeBytes:     1024,
		Tainted:       true,
		CreatedByKind: "bot",
		CreatedByID:   "bot_acme",
	})
	if err != nil {
		t.Fatalf("Create a2: %v", err)
	}
	clk.t = clk.t.Add(time.Minute)
	a3, err := st.Create(acmeCtx, TaskAttachment{
		BotID:         strPtr("bot_acme"),
		RunID:         strPtr("run_acme"),
		Direction:     "output",
		Role:          "artifact",
		Source:        "tool",
		BlobSHA256:    testSHA1,
		Filename:      "chart.png",
		MimeType:      "image/png",
		SizeBytes:     2048,
		Tainted:       true,
		CreatedByKind: "bot",
		CreatedByID:   "bot_acme",
	})
	if err != nil {
		t.Fatalf("Create a3: %v", err)
	}

	g1, err := st.Create(globexCtx, TaskAttachment{
		BotID:         strPtr("bot_globex"),
		RunID:         strPtr("run_globex"),
		Direction:     "input",
		Role:          "input",
		Source:        "user",
		BlobSHA256:    testSHA1,
		Filename:      "secret.txt",
		MimeType:      "text/plain",
		SizeBytes:     128,
		Tainted:       false,
		CreatedByKind: "user",
		CreatedByID:   "usr_globex_1",
	})
	if err != nil {
		t.Fatalf("Create g1: %v", err)
	}

	// Cross-tenant Get & SoftDelete return ErrNotFound.
	if _, err := st.Get(globexCtx, a1.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant Get err = %v, want ErrNotFound", err)
	}
	if err := st.SoftDelete(acmeCtx, g1.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant SoftDelete err = %v, want ErrNotFound", err)
	}

	// Cursor pagination newest first.
	p1, err := st.List(acmeCtx, ListFilter{RunID: "run_acme", Limit: 2})
	if err != nil {
		t.Fatalf("List page 1: %v", err)
	}
	if len(p1.Items) != 2 || p1.Items[0].ID != a3.ID || p1.Items[1].ID != a2.ID || p1.NextCursor == "" {
		t.Fatalf("unexpected page 1: %+v", p1)
	}
	p2, err := st.List(acmeCtx, ListFilter{RunID: "run_acme", Limit: 2, Cursor: p1.NextCursor})
	if err != nil {
		t.Fatalf("List page 2: %v", err)
	}
	if len(p2.Items) != 1 || p2.Items[0].ID != a1.ID || p2.NextCursor != "" {
		t.Fatalf("unexpected page 2: %+v", p2)
	}

	// Soft delete hides attachment from Get and List.
	if err := st.SoftDelete(acmeCtx, a3.ID); err != nil {
		t.Fatalf("SoftDelete a3: %v", err)
	}
	if _, err := st.Get(acmeCtx, a3.ID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("Get after SoftDelete err = %v, want ErrNotFound", err)
	}

	// Standing routine attachments replace atomically & enforce max 20.
	var tooMany []TaskAttachment
	for i := 0; i < MaxStandingRoutineAttachments+1; i++ {
		tooMany = append(tooMany, TaskAttachment{
			BlobSHA256:    testSHA1,
			Filename:      fmt.Sprintf("f-%d.txt", i),
			MimeType:      "text/plain",
			SizeBytes:     10,
			CreatedByKind: "user",
			CreatedByID:   "usr_acme_1",
		})
	}
	if _, err := st.ReplaceRoutineStanding(acmeCtx, "rtn_acme", "bot_acme", tooMany); !errors.Is(err, ports.ErrInvalidInput) {
		t.Fatalf("ReplaceRoutineStanding >20 err = %v, want ErrInvalidInput", err)
	}

	standing, err := st.ReplaceRoutineStanding(acmeCtx, "rtn_acme", "bot_acme", []TaskAttachment{
		{
			BlobSHA256:    testSHA1,
			Filename:      "brief-template.md",
			MimeType:      "text/markdown",
			SizeBytes:     256,
			Tainted:       false,
			CreatedByKind: "user",
			CreatedByID:   "usr_acme_1",
		},
	})
	if err != nil || len(standing) != 1 || !standing[0].Standing || standing[0].Source != "routine_context" {
		t.Fatalf("ReplaceRoutineStanding failed: items=%+v err=%v", standing, err)
	}
	gotStanding, err := st.ListRoutineStanding(acmeCtx, "rtn_acme")
	if err != nil || len(gotStanding) != 1 || gotStanding[0].ID != standing[0].ID {
		t.Fatalf("ListRoutineStanding = %+v, err=%v", gotStanding, err)
	}

	// Routine run output save & fetch + cross-tenant 404.
	completedAt := clk.Now()
	if err := st.SaveRoutineRunOutput(acmeCtx, RoutineRunOutput{
		RoutineID:       "rtn_acme",
		FireID:          "fire_acme_1",
		RunID:           strPtr("run_acme"),
		Sentinel:        "none",
		OutputMessageID: strPtr("msg_1"),
		Summary:         strPtr("Morning brief ready."),
		DeliveredTo:     []DeliveryTarget{{Kind: "conversation", ID: "conv_acme"}},
		CompletedAt:     &completedAt,
	}); err != nil {
		t.Fatalf("SaveRoutineRunOutput: %v", err)
	}

	out, err := st.GetRoutineRunOutput(acmeCtx, "rtn_acme", "fire_acme_1")
	if err != nil {
		t.Fatalf("GetRoutineRunOutput: %v", err)
	}
	if out.Sentinel != "none" || out.Summary == nil || *out.Summary != "Morning brief ready." {
		t.Fatalf("unexpected routine output: %+v", out)
	}
	if len(out.DeliveredTo) != 1 || out.DeliveredTo[0].Kind != "conversation" {
		t.Fatalf("unexpected delivered_to: %+v", out.DeliveredTo)
	}
	if len(out.Attachments) != 1 || out.Attachments[0].ID != a2.ID {
		t.Fatalf("expected 1 output attachment (report.md), got: %+v", out.Attachments)
	}
	if _, err := st.GetRoutineRunOutput(globexCtx, "rtn_acme", "fire_acme_1"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant GetRoutineRunOutput err = %v, want ErrNotFound", err)
	}

	// Parent resolution tenant checks.
	if ref, err := st.ResolveRun(acmeCtx, "run_acme"); err != nil || ref.BotID != "bot_acme" {
		t.Fatalf("ResolveRun acme = %+v, err=%v", ref, err)
	}
	if _, err := st.ResolveRun(globexCtx, "run_acme"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ResolveRun err = %v, want ErrNotFound", err)
	}
	if _, err := st.ResolveConversation(globexCtx, "conv_acme"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ResolveConversation err = %v, want ErrNotFound", err)
	}
	if _, err := st.ResolveRoutine(globexCtx, "rtn_acme"); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("cross-tenant ResolveRoutine err = %v, want ErrNotFound", err)
	}
}

func TestStoreKeysetPaginationSameSecondNanoseconds(t *testing.T) {
	st, sqlDB, clk := openTestStore(t)
	seedBotTables(t, sqlDB)
	acmeCtx := ports.WithAccount(context.Background(), "acct_acme")

	base := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)
	times := []time.Time{
		base,                             // .000000000 (oldest)
		base.Add(1 * time.Nanosecond),    // .000000001 (middle)
		base.Add(100 * time.Millisecond), // .100000000 (newest)
	}
	createdIDs := make([]string, 0, len(times))
	for i, ts := range times {
		clk.t = ts
		att, err := st.Create(acmeCtx, TaskAttachment{
			BotID:         strPtr("bot_acme"),
			RunID:         strPtr("run_acme"),
			Direction:     "input",
			Role:          "input",
			Source:        "user",
			BlobSHA256:    testSHA1,
			Filename:      fmt.Sprintf("f%d.txt", i),
			MimeType:      "text/plain",
			SizeBytes:     64,
			CreatedByKind: "user",
			CreatedByID:   "usr_acme_1",
		})
		if err != nil {
			t.Fatalf("Create at %v: %v", ts, err)
		}
		createdIDs = append(createdIDs, att.ID)
	}

	wantOrder := []string{createdIDs[2], createdIDs[1], createdIDs[0]}
	var gotOrder []string
	cursor := ""
	for i := 0; i < 5; i++ {
		page, err := st.List(acmeCtx, ListFilter{RunID: "run_acme", Limit: 1, Cursor: cursor})
		if err != nil {
			t.Fatalf("List iter %d: %v", i, err)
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
