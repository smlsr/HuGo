//go:build db

package core

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
)

func openIsolatedPostgresDSN(t *testing.T) string {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if baseDSN == "" {
		baseDSN = strings.TrimSpace(os.Getenv("DATABASE_URL"))
	}
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres admin DSN (%s): %v", migrate.RedactDSN(baseDSN), err)
	}
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping postgres (%s) with -tags db: %v (start Postgres via `make up` or set TEST_DATABASE_URL)", migrate.RedactDSN(baseDSN), err)
	}

	var rnd [4]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_coretest_" + hex.EncodeToString(rnd[:])

	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse postgres DSN (%s): %v", migrate.RedactDSN(baseDSN), err)
	}
	u.Path = "/" + dbName
	return u.String()
}

func openTestPostgresStore(t *testing.T) *Store {
	t.Helper()
	dsn := openIsolatedPostgresDSN(t)
	clk := fakes.NewFakeClock(time.Date(2026, 12, 12, 12, 0, 0, 123456000, time.UTC))
	store, err := Open(context.Background(), Config{
		Dialect: DialectPostgres,
		DSN:     dsn,
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("Open postgres store: %v", err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Errorf("close postgres store: %v", closeErr)
		}
	})
	if err := store.Migrate(context.Background()); err != nil {
		t.Fatalf("Migrate postgres store: %v", err)
	}
	return store
}

type pgSchemaSnapshot struct {
	Columns     []string
	Constraints []string
	Indexes     []string
	RLS         []string
}

func snapshotPostgresSchema(t *testing.T, sqlDB *sql.DB) pgSchemaSnapshot {
	t.Helper()
	ctx := context.Background()
	var snap pgSchemaSnapshot

	queryLines := func(q string) []string {
		rows, err := sqlDB.QueryContext(ctx, q)
		if err != nil {
			t.Fatalf("snapshot query failed (%s): %v", q, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("snapshot scan: %v", err)
			}
			out = append(out, line)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("snapshot rows: %v", err)
		}
		sort.Strings(out)
		return out
	}

	snap.Columns = queryLines(`
		SELECT table_name || '.' || column_name || ':' || data_type || ':' || COALESCE(character_maximum_length::text, '') || ':' || is_nullable
		FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name <> 'goose_db_version'
	`)
	snap.Constraints = queryLines(`
		SELECT tc.table_name || ':' || tc.constraint_type || ':' || string_agg(kcu.column_name, ',' ORDER BY kcu.ordinal_position)
		FROM information_schema.table_constraints tc
		JOIN information_schema.key_column_usage kcu
		  ON tc.constraint_name = kcu.constraint_name AND tc.table_schema = kcu.table_schema
		WHERE tc.table_schema = 'public' AND tc.table_name <> 'goose_db_version'
		GROUP BY tc.table_name, tc.constraint_name, tc.constraint_type
	`)
	snap.Indexes = queryLines(`
		SELECT tablename || ':' || indexname || ':' || indexdef
		FROM pg_indexes
		WHERE schemaname = 'public' AND tablename <> 'goose_db_version'
	`)
	snap.RLS = queryLines(`
		SELECT tablename || ':' || rowsecurity::text
		FROM pg_tables
		WHERE schemaname = 'public' AND tablename <> 'goose_db_version'
	`)
	return snap
}

// TestAC1_DB_CORE_Conformance_Postgres covers AC-1 on PostgreSQL 17.
func TestAC1_DB_CORE_Conformance_Postgres(t *testing.T) {
	runAllCoreConformance(t, func(t *testing.T) *Store {
		return openTestPostgresStore(t)
	})
}

// TestAC2_DB_CORE_CrossTenantReadReturnsNotFound_Postgres covers AC-2 on PostgreSQL 17.
func TestAC2_DB_CORE_CrossTenantReadReturnsNotFound_Postgres(t *testing.T) {
	store := openTestPostgresStore(t)
	runCrossTenantIsolation(t, store)
}

// TestAC3_DB_CORE_MigrationIdempotent_Postgres covers AC-3 on PostgreSQL 17:
// running db/migrations/0001_core.sql twice (both directly and via Goose)
// raises no error and leaves the schema unchanged.
func TestAC3_DB_CORE_MigrationIdempotent_Postgres(t *testing.T) {
	t.Run("raw_0001_core_sql_twice", func(t *testing.T) {
		dsn := openIsolatedPostgresDSN(t)
		store, err := Open(context.Background(), Config{
			Dialect: DialectPostgres,
			DSN:     dsn,
		})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer store.Close()

		if err := ApplyCoreMigrationUpSQL(context.Background(), store.SQLDB()); err != nil {
			t.Fatalf("first ApplyCoreMigrationUpSQL: %v", err)
		}
		snap1 := snapshotPostgresSchema(t, store.SQLDB())
		if len(snap1.RLS) != 11 {
			t.Fatalf("expected 11 tables in 0001_core.sql, got %d (%v)", len(snap1.RLS), snap1.RLS)
		}

		if err := ApplyCoreMigrationUpSQL(context.Background(), store.SQLDB()); err != nil {
			t.Fatalf("second ApplyCoreMigrationUpSQL: %v", err)
		}
		snap2 := snapshotPostgresSchema(t, store.SQLDB())
		if !reflect.DeepEqual(snap1, snap2) {
			t.Fatalf("Postgres schema changed after re-running 0001_core.sql:\nbefore=%+v\nafter=%+v", snap1, snap2)
		}

		// Verify all 6 tenant tables have RLS enabled.
		rlsMap := map[string]bool{}
		for _, entry := range snap2.RLS {
			parts := strings.SplitN(entry, ":", 2)
			rlsMap[parts[0]] = parts[1] == "true"
		}
		for _, tenantTbl := range []string{
			"memberships", "grants", "api_keys", "oidc_providers", "sso_group_mappings", "push_tokens",
		} {
			if !rlsMap[tenantTbl] {
				t.Errorf("expected RLS enabled on tenant table %q (rls=%v)", tenantTbl, rlsMap)
			}
		}
	})

	t.Run("goose_migrate_twice", func(t *testing.T) {
		dsn := openIsolatedPostgresDSN(t)
		store, err := Open(context.Background(), Config{
			Dialect: DialectPostgres,
			DSN:     dsn,
		})
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		defer store.Close()

		if err := store.Migrate(context.Background()); err != nil {
			t.Fatalf("first Migrate: %v", err)
		}
		snap1 := snapshotPostgresSchema(t, store.SQLDB())

		if err := store.Migrate(context.Background()); err != nil {
			t.Fatalf("second Migrate: %v", err)
		}
		snap2 := snapshotPostgresSchema(t, store.SQLDB())
		if !reflect.DeepEqual(snap1, snap2) {
			t.Fatalf("Postgres schema changed after second Goose Migrate:\nbefore=%s\nafter=%s",
				fmt.Sprintf("%+v", snap1), fmt.Sprintf("%+v", snap2))
		}
	})
}
