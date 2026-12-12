//go:build db

package bots

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"io/fs"
	"net/url"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
)

type postgresHarness struct {
	dsn   string
	store *Store
}

func postgresEnabled() bool { return true }

// openTestPostgres creates an isolated temporary Postgres 17 database, applies
// db.CloudMigrations(), seeds the two conformance test accounts, and registers
// cleanup to drop the temp database. Fails closed under -tags db if Postgres is
// unreachable.
func openTestPostgres(t *testing.T, opts ...Option) *postgresHarness {
	t.Helper()

	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres admin (%s): %v", migrate.RedactDSN(baseDSN), err)
	}
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping postgres admin (%s) (start Compose postgres via `make up` or set TEST_DATABASE_URL): %v", migrate.RedactDSN(baseDSN), err)
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_botstest_" + hex.EncodeToString(randBytes[:])

	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	u, err := url.Parse(baseDSN)
	if err != nil {
		_, _ = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
		t.Fatalf("parse postgres DSN: %v", err)
	}
	u.Path = "/" + dbName
	tempDSN := u.String()

	runner, err := migrate.OpenCloud(ctx, tempDSN)
	if err != nil {
		_, _ = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
		t.Fatalf("migrate.OpenCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		_, _ = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
		t.Fatalf("migrate.Up (cloud): %v", err)
	}
	_ = runner.Close()

	st, err := Open(ctx, DialectPostgres, tempDSN, opts...)
	if err != nil {
		_, _ = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
		t.Fatalf("bots.Open(postgres): %v", err)
	}

	seedTestAccounts(t, st)

	t.Cleanup(func() {
		_ = st.Close()
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	return &postgresHarness{dsn: tempDSN, store: st}
}

func seedTestAccounts(t *testing.T, st *Store) {
	t.Helper()
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	accounts := []struct {
		id, name, slug string
	}{
		{conformance.AcmeAccountID, "Acme Robotics", "acme"},
		{conformance.GlobexAccountID, "Globex Corp", "globex"},
	}
	for _, a := range accounts {
		if err := st.DB().Exec(
			`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			a.id, a.name, a.slug, "team", now,
		).Error; err != nil {
			t.Fatalf("seed account %s: %v", a.slug, err)
		}
	}
}

func (h *postgresHarness) reset(t *testing.T) {
	t.Helper()
	const sqlTruncate = `TRUNCATE TABLE
		memory_journal,
		memory_files,
		assignments,
		tool_calls,
		runs,
		messages,
		conversations,
		channel_members,
		channels,
		bot_grants,
		bots
		CASCADE`
	if err := h.store.DB().Exec(sqlTruncate).Error; err != nil {
		t.Fatalf("truncate postgres bots tables: %v", err)
	}
}

func snapshotPostgresSchema(t *testing.T, dsn string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	sqlDB, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("open postgres for schema snapshot: %v", err)
	}
	defer sqlDB.Close()

	var lines []string
	colRows, err := sqlDB.QueryContext(ctx, `
		SELECT table_name, ordinal_position, column_name, data_type, COALESCE(character_maximum_length, 0), is_nullable
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name IN ('bots','bot_grants','channels','channel_members','conversations','messages','runs','tool_calls','assignments','memory_files','memory_journal')
		ORDER BY table_name, ordinal_position`)
	if err != nil {
		t.Fatalf("query information_schema.columns: %v", err)
	}
	defer colRows.Close()
	for colRows.Next() {
		var tbl, col, dt, nullable string
		var pos, maxLen int
		if err := colRows.Scan(&tbl, &pos, &col, &dt, &maxLen, &nullable); err != nil {
			t.Fatalf("scan column: %v", err)
		}
		lines = append(lines, tbl+"|"+col+"|"+dt+"|"+nullable)
	}
	if err := colRows.Err(); err != nil {
		t.Fatalf("columns rows err: %v", err)
	}

	idxRows, err := sqlDB.QueryContext(ctx, `
		SELECT tablename, indexname, indexdef
		FROM pg_indexes
		WHERE schemaname = 'public'
		  AND tablename IN ('bots','bot_grants','channels','channel_members','conversations','messages','runs','tool_calls','assignments','memory_files','memory_journal')
		ORDER BY tablename, indexname`)
	if err != nil {
		t.Fatalf("query pg_indexes: %v", err)
	}
	defer idxRows.Close()
	for idxRows.Next() {
		var tbl, name, def string
		if err := idxRows.Scan(&tbl, &name, &def); err != nil {
			t.Fatalf("scan index: %v", err)
		}
		lines = append(lines, "IDX|"+tbl+"|"+name+"|"+def)
	}
	if err := idxRows.Err(); err != nil {
		t.Fatalf("indexes rows err: %v", err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

func runPostgresMigrationIdempotencyCheck(t *testing.T) {
	t.Helper()
	h := openTestPostgres(t)
	ctx := context.Background()

	before := snapshotPostgresSchema(t, h.dsn)
	if before == "" {
		t.Fatalf("empty postgres schema snapshot after initial migration")
	}

	// Re-run goose Up (must be a clean no-op).
	runner, err := migrate.OpenCloud(ctx, h.dsn)
	if err != nil {
		t.Fatalf("migrate.OpenCloud rerun: %v", err)
	}
	res, err := runner.Up(ctx)
	_ = runner.Close()
	if err != nil {
		t.Fatalf("second migrate.Up (cloud): %v", err)
	}
	if len(res.Applied) != 0 {
		t.Fatalf("second migrate.Up applied %d migrations, want 0", len(res.Applied))
	}

	// Also re-execute raw 0003_bots.sql -- +goose Up DDL directly to prove SQL idempotency.
	rawBytes, err := fs.ReadFile(db.CloudMigrations(), "0003_bots.sql")
	if err != nil {
		t.Fatalf("read embedded 0003_bots.sql: %v", err)
	}
	upSQL := extractGooseUpSQL(t, string(rawBytes))

	sqlDB, err := sql.Open("pgx", h.dsn)
	if err != nil {
		t.Fatalf("open postgres for raw DDL rerun: %v", err)
	}
	defer sqlDB.Close()
	if _, err := sqlDB.ExecContext(ctx, upSQL); err != nil {
		t.Fatalf("re-execute 0003_bots.sql Up DDL failed: %v", err)
	}

	after := snapshotPostgresSchema(t, h.dsn)
	if before != after {
		t.Fatalf("postgres schema changed after re-running 0003_bots.sql:\nBEFORE:\n%s\nAFTER:\n%s", before, after)
	}
}
