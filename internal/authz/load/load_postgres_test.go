//go:build db

package load

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"

	corestore "github.com/hugo-ai/hugo/internal/store/core"
)

func postgresTestDSN(t *testing.T) string {
	t.Helper()
	for _, key := range []string{"HUGO_TEST_POSTGRES_DSN", "DATABASE_URL"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	t.Skip("skipping Postgres load test: HUGO_TEST_POSTGRES_DSN / DATABASE_URL not set")
	return ""
}

func openIsolatedPostgresStore(t *testing.T) *corestore.Store {
	t.Helper()
	baseDSN := postgresTestDSN(t)
	ctx := context.Background()

	var suffix [6]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		t.Fatalf("rand schema suffix: %v", err)
	}
	schemaName := "authz_load_test_" + hex.EncodeToString(suffix[:])

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres admin db: %v", err)
	}
	if _, err := adminDB.ExecContext(ctx, fmt.Sprintf("CREATE SCHEMA %s", schemaName)); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create schema %s: %v", schemaName, err)
	}
	t.Cleanup(func() {
		_, _ = adminDB.ExecContext(context.Background(), fmt.Sprintf("DROP SCHEMA IF EXISTS %s CASCADE", schemaName))
		_ = adminDB.Close()
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse postgres dsn: %v", err)
	}
	q := u.Query()
	q.Set("search_path", schemaName)
	u.RawQuery = q.Encode()

	store, err := corestore.Open(ctx, corestore.Config{
		Dialect: corestore.DialectPostgres,
		DSN:     u.String(),
	})
	if err != nil {
		t.Fatalf("open isolated postgres core store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := corestore.ApplyCoreMigrationUpSQL(ctx, store.SQLDB()); err != nil {
		t.Fatalf("apply 0001_core.sql: %v", err)
	}
	return store
}

// TestAC1_LoadPolicyTwiceIdempotent_Postgres verifies idempotent `p`-only
// replacement and `g`-row preservation on PostgreSQL 17 for both SQL and GORM.
func TestAC1_LoadPolicyTwiceIdempotent_Postgres(t *testing.T) {
	ctx := context.Background()
	parsed, err := ParseDefaultPolicy()
	if err != nil {
		t.Fatalf("ParseDefaultPolicy: %v", err)
	}

	for _, mode := range []string{"sql", "gorm"} {
		t.Run(mode, func(t *testing.T) {
			store := openIsolatedPostgresStore(t)

			gSub, gRole, gDom := "user:01J000000000000000000OWNER", "role:owner", "acct:acme"
			gRow, err := store.CasbinRules().Add(ctx, corestore.CasbinRule{PType: "g", V0: &gSub, V1: &gRole, V2: &gDom})
			if err != nil {
				t.Fatalf("seed g row: %v", err)
			}

			run := func() (Result, error) {
				if mode == "sql" {
					return LoadDefault(ctx, store.SQLDB(), DialectPostgres)
				}
				return LoadDefaultGORM(ctx, store.DB())
			}

			res1, err := run()
			if err != nil {
				t.Fatalf("first postgres load: %v", err)
			}
			if res1.Total != len(parsed) || res1.Changed != len(parsed) {
				t.Fatalf("first postgres load = %+v, want total=%d changed=%d", res1, len(parsed), len(parsed))
			}

			res2, err := run()
			if err != nil {
				t.Fatalf("second postgres load: %v", err)
			}
			if res2.Changed != 0 || res2.Unchanged != len(parsed) {
				t.Fatalf("second postgres load = %+v, want changed=0 unchanged=%d", res2, len(parsed))
			}

			all, err := store.CasbinRules().List(ctx)
			if err != nil {
				t.Fatalf("list casbin_rule: %v", err)
			}
			pCount, gCount := 0, 0
			for _, r := range all {
				switch r.PType {
				case "p":
					pCount++
				case "g":
					gCount++
					if r.ID != gRow.ID {
						t.Fatalf("g row ID changed: got %d want %d", r.ID, gRow.ID)
					}
				}
			}
			if pCount != len(parsed) || gCount != 1 {
				t.Fatalf("counts p=%d g=%d, want p=%d g=1", pCount, gCount, len(parsed))
			}
		})
	}
}
