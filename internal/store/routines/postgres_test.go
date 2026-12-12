package routines

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const defaultTestPostgresDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"

func resolveTestPostgresDSN() (dsn string, explicit bool) {
	for _, key := range []string{"TEST_DATABASE_URL", "HUGO_DB_DSN", "DATABASE_URL"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v, true
		}
	}
	return defaultTestPostgresDSN, false
}

// openTempPostgresDB creates an isolated ephemeral PostgreSQL database for the
// duration of t, runs all embedded cloud migrations unless migrateSchema is
// false, and drops the database in t.Cleanup so seeded databases are never
// modified.
func openTempPostgresDB(t *testing.T, migrateSchema bool) (*sql.DB, bool) {
	t.Helper()
	baseDSN, explicit := resolveTestPostgresDSN()
	mustConnect := requirePostgres || explicit

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	adminCfg, err := pgx.ParseConfig(baseDSN)
	if err != nil {
		if mustConnect {
			t.Fatalf("parse postgres DSN: %v", err)
		}
		return nil, false
	}
	adminDB := stdlib.OpenDB(*adminCfg)
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		if mustConnect {
			t.Fatalf("ping postgres (ensure Postgres 17 is running or set TEST_DATABASE_URL/HUGO_DB_DSN): %v", err)
		}
		return nil, false
	}

	var randBytes [6]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_routines_" + hex.EncodeToString(randBytes[:])

	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	u, err := url.Parse(baseDSN)
	if err != nil {
		_, _ = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
		t.Fatalf("parse postgres base URL: %v", err)
	}
	u.Path = "/" + dbName

	testCfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		_, _ = adminDB.ExecContext(ctx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
		t.Fatalf("parse temp postgres DSN: %v", err)
	}
	sqlDB := stdlib.OpenDB(*testCfg)

	t.Cleanup(func() {
		_ = sqlDB.Close()
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	if migrateSchema {
		runner, err := migrate.NewCloud(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewCloud: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			t.Fatalf("migrate cloud up: %v", err)
		}
	}
	return sqlDB, true
}

func openPostgresTestStoreOnDB(t *testing.T, sqlDB *sql.DB, seedParentRoutine bool, opts ...Option) *testFixture {
	t.Helper()
	ctx := context.Background()

	cleanRoutinesTables(t, ctx, sqlDB)
	t.Cleanup(func() {
		cleanRoutinesTables(t, context.Background(), sqlDB)
	})

	seedPostgresParentAccountsAndBots(t, ctx, sqlDB)

	st, err := New(DialectPostgres, sqlDB, opts...)
	if err != nil {
		t.Fatalf("routines.New(postgres): %v", err)
	}

	if seedParentRoutine {
		seedParentRoutines(t, st)
	}

	return &testFixture{
		dialect:       DialectPostgres,
		store:         st,
		sqlDB:         sqlDB,
		supportsCloud: true,
	}
}

func cleanRoutinesTables(t *testing.T, ctx context.Context, sqlDB *sql.DB) {
	t.Helper()
	for _, stmt := range []string{
		"DELETE FROM inbound_emails",
		"DELETE FROM webhook_endpoints",
		"DELETE FROM routine_items",
		"DELETE FROM routine_runs",
		"DELETE FROM routine_triggers",
		"DELETE FROM routines",
	} {
		if _, err := sqlDB.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("cleanup %q: %v", stmt, err)
		}
	}
}

func seedPostgresParentAccountsAndBots(t *testing.T, ctx context.Context, sqlDB *sql.DB) {
	t.Helper()
	now := time.Now().UTC()

	for _, acct := range []struct {
		id   string
		slug string
		name string
	}{
		{testAcctAcme, "db-routines-test-acme", "DB Routines Test Acme"},
		{testAcctGlobex, "db-routines-test-globex", "DB Routines Test Globex"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO accounts (id, name, slug, plan_id, created_at)
			 VALUES ($1, $2, $3, 'team', $4)
			 ON CONFLICT (id) DO NOTHING`,
			acct.id, acct.name, acct.slug, now,
		); err != nil {
			t.Fatalf("seed account %s: %v", acct.id, err)
		}
	}

	for _, bot := range []struct {
		id     string
		acctID string
		name   string
	}{
		{testBotAcme, testAcctAcme, "Atlas Test"},
		{testBotGlobex, testAcctGlobex, "Globex Test"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES ($1, $2, $3, 'test bot', '{}'::jsonb, 'cloud', 'ask', true, 1, $4)
			 ON CONFLICT (id) DO NOTHING`,
			bot.id, bot.acctID, bot.name, now,
		); err != nil {
			t.Fatalf("seed bot %s: %v", bot.id, err)
		}
	}
}

func runPostgresAC1(t *testing.T) {
	t.Helper()
	sqlDB, ok := openTempPostgresDB(t, true)
	if !ok {
		t.Skip("local Postgres not reachable and TEST_DATABASE_URL/HUGO_DB_DSN unset; pass -tags db to require Postgres")
	}
	runConformanceSuites(t, func(t *testing.T, seedParent bool) *testFixture {
		return openPostgresTestStoreOnDB(t, sqlDB, seedParent)
	})
}

func runPostgresAC2(t *testing.T) {
	t.Helper()
	sqlDB, ok := openTempPostgresDB(t, true)
	if !ok {
		t.Skip("local Postgres not reachable and TEST_DATABASE_URL/HUGO_DB_DSN unset; pass -tags db to require Postgres")
	}
	fx := openPostgresTestStoreOnDB(t, sqlDB, true)
	runCrossTenantChecks(t, fx)

	ctxAcme := ports.WithAccount(context.Background(), testAcctAcme)
	whID := NewULID()
	now := time.Now().UTC().Truncate(time.Microsecond)
	if err := fx.store.Webhooks().Put(ctxAcme, WebhookEndpoint{
		ID:         whID,
		RoutineID:  testRoutAcme,
		SecretHash: "argon2id$v=19$owner-hash",
		CreatedAt:  now,
	}); err != nil {
		t.Fatalf("Put webhook for GetByRoutine: %v", err)
	}
	got, err := fx.store.Webhooks().GetByRoutine(ctxAcme, testRoutAcme)
	if err != nil || got.ID != whID || got.SecretHash != "argon2id$v=19$owner-hash" {
		t.Fatalf("GetByRoutine(acme): got=%+v err=%v", got, err)
	}
}

func runPostgresAC3(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	sqlDB, ok := openTempPostgresDB(t, false)
	if !ok {
		t.Skip("local Postgres not reachable and TEST_DATABASE_URL/HUGO_DB_DSN unset; pass -tags db to require Postgres")
	}

	runner, err := migrate.NewCloud(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewCloud: %v", err)
	}
	first, err := runner.Up(ctx)
	if err != nil {
		t.Fatalf("first cloud Up from empty DB: %v", err)
	}
	if len(first.Applied) == 0 {
		t.Fatalf("expected cloud migrations to apply on empty DB, got %+v", first)
	}
	second, err := runner.Up(ctx)
	if err != nil {
		t.Fatalf("second cloud Up: %v", err)
	}
	if len(second.Applied) != 0 || second.CurrentVersion != first.CurrentVersion {
		t.Fatalf("second cloud Up was not a no-op: %+v", second)
	}

	// Re-execute the raw 0005_routines.sql Up DDL twice against Postgres 17.
	ddl := extractGooseUpSQL(t, db.CloudMigrations(), "0005_routines.sql")
	for pass := 1; pass <= 2; pass++ {
		if _, err := sqlDB.ExecContext(ctx, ddl); err != nil {
			t.Fatalf("raw 0005_routines.sql pass %d failed: %v", pass, err)
		}
	}

	for _, table := range []string{
		"routines",
		"routine_triggers",
		"routine_runs",
		"routine_items",
		"webhook_endpoints",
		"inbound_emails",
	} {
		var exists bool
		if err := sqlDB.QueryRowContext(ctx,
			`SELECT EXISTS (
				SELECT 1 FROM information_schema.tables
				WHERE table_schema = current_schema() AND table_name = $1
			)`, table,
		).Scan(&exists); err != nil || !exists {
			t.Fatalf("expected postgres table %q to exist (exists=%v, err=%v)", table, exists, err)
		}
	}
}
