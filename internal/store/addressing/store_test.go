package addressing_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	addrstore "github.com/hugo-ai/hugo/internal/store/addressing"
	boardsstore "github.com/hugo-ai/hugo/internal/store/boards"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

// TestRoomsR2_NoGormV1Options guards against GORM v1 Set("gorm:query_option", ...)
// and Order(gorm.Expr(...)) regressions that GORM v2 silently drops.
func TestRoomsR2_NoGormV1Options(t *testing.T) {
	dirs := []string{
		filepath.Join("..", "addressing"),
		filepath.Join("..", "peer"),
		filepath.Join("..", "boards"),
		filepath.Join("..", "dms"),
	}
	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
				continue
			}
			p := filepath.Join(dir, e.Name())
			raw, err := os.ReadFile(p)
			if err != nil {
				t.Fatalf("ReadFile(%s): %v", p, err)
			}
			src := string(raw)
			if strings.Contains(src, "gorm:query_option") {
				t.Errorf("%s contains GORM v1 gorm:query_option (use clause.Locking instead)", p)
			}
			if strings.Contains(src, "Order(gorm.Expr") {
				t.Errorf("%s contains Order(gorm.Expr...) which GORM v2 drops (use Order(clause.OrderBy{Expression: gorm.Expr(...)}) instead)", p)
			}
		}
	}
}

// TestResolveBoardTopic_PrefersCallerLocalBoard verifies that when a foreign
// public community board shares a slug and sorts earlier by id, ResolveBoardTopic
// still prefers the caller's own local board.
func TestResolveBoardTopic_PrefersCallerLocalBoard(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "addr_resolve_board.db")

	botMig, err := migrate.OpenBot(ctx, dbPath)
	if err != nil {
		t.Fatalf("OpenBot: %v", err)
	}
	if _, err := botMig.Up(ctx); err != nil {
		_ = botMig.Close()
		t.Fatalf("bot Up: %v", err)
	}
	_ = botMig.Close()

	cs, err := corestore.Open(ctx, corestore.Config{Dialect: corestore.DialectSQLite, DSN: dbPath})
	if err != nil {
		t.Fatalf("corestore.Open: %v", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	if err := corestore.MigrateSQLite(ctx, cs.SQLDB()); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	if err := boardsstore.EnsureSQLiteSchema(cs.DB()); err != nil {
		t.Fatalf("boardsstore.EnsureSQLiteSchema: %v", err)
	}
	aStore, err := addrstore.New(cs.DB(), addrstore.DialectSQLite)
	if err != nil {
		t.Fatalf("addrstore.New: %v", err)
	}

	const (
		acctCaller     = "01J00000000000000000000A01"
		acctForeign    = "01J00000000000000000000G01"
		foreignBoardID = "01J00000000000000000000001" // sorts BEFORE localBoardID
		localBoardID   = "01JZZZZZZZZZZZZZZZZZZZZZZZ" // sorts AFTER foreignBoardID
	)
	now := time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)
	db := cs.DB()
	for _, stmt := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Acme', 'acme', 'pro', 'org', ?)`, []any{acctCaller, now}},
		{`INSERT INTO accounts (id, name, slug, plan_id, kind, created_at) VALUES (?, 'Globex', 'globex', 'pro', 'org', ?)`, []any{acctForeign, now}},
		{`INSERT INTO channels (id, account_id, name, routing, version, kind, tier, slug, visibility, posting, bot_access, moderation, auto_membership, created_at)
		  VALUES (?, ?, 'Foreign Go Agents', 'board', 1, 'board', 'community', 'go-agents', 'public', 'bots_and_members', 'read_post', 'none', 0, ?)`,
			[]any{foreignBoardID, acctForeign, now}},
		{`INSERT INTO channels (id, account_id, name, routing, version, kind, tier, slug, visibility, posting, bot_access, moderation, auto_membership, created_at)
		  VALUES (?, ?, 'Local Go Agents', 'board', 1, 'board', 'community', 'go-agents', 'account', 'bots_and_members', 'read_post', 'none', 0, ?)`,
			[]any{localBoardID, acctCaller, now}},
	} {
		if err := db.Exec(stmt.sql, stmt.args...).Error; err != nil {
			t.Fatalf("exec %s: %v", stmt.sql, err)
		}
	}

	got, err := aStore.ResolveBoardTopic(ctx, acctCaller, "go-agents", "")
	if err != nil {
		t.Fatalf("ResolveBoardTopic: %v", err)
	}
	if got.BoardID != localBoardID || got.AccountID != acctCaller {
		t.Fatalf("ResolveBoardTopic returned (%s, %s), want local board (%s, %s)",
			got.BoardID, got.AccountID, localBoardID, acctCaller)
	}
}
