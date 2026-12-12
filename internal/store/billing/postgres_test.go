package billing

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
)

// openTempPostgresDB connects to TEST_DATABASE_URL (or the local Compose
// Postgres 17 instance on 127.0.0.1:5432 if reachable), creates an isolated
// temporary database, and drops it during t.Cleanup. When TEST_DATABASE_URL is
// explicitly set or -tags db is active, an unreachable Postgres fails the test;
// otherwise it returns ("", false) so clean-checkout runs without Docker pass.
func openTempPostgresDB(t *testing.T) (string, bool) {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	mustConnect := baseDSN != "" || requirePostgresDB
	if baseDSN == "" {
		if wd, err := os.Getwd(); err == nil {
			envPath := filepath.Clean(filepath.Join(wd, "..", "..", "..", "config", "local.env"))
			if _, statErr := os.Stat(envPath); statErr == nil {
				if resolved, resolveErr := migrate.ResolveDSN("", envPath, migrate.DialectPostgres, os.LookupEnv); resolveErr == nil && resolved != "" {
					baseDSN = resolved
				}
			}
		}
	}
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		if mustConnect {
			t.Fatalf("open postgres (%s): %v", migrate.RedactDSN(baseDSN), err)
		}
		return "", false
	}
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		if mustConnect {
			t.Fatalf("ping postgres (%s): %v", migrate.RedactDSN(baseDSN), err)
		}
		return "", false
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_billingtest_" + hex.EncodeToString(randBytes[:])

	if _, err := adminDB.ExecContext(ctx, "CREATE DATABASE "+dbName); err != nil {
		_ = adminDB.Close()
		t.Fatalf("CREATE DATABASE %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx, "DROP DATABASE IF EXISTS "+dbName+" WITH (FORCE)")
		_ = adminDB.Close()
	})

	u, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse base postgres DSN: %v", err)
	}
	u.Path = "/" + dbName
	return u.String(), true
}

// openMigratedPostgresStore creates a freshly migrated Postgres 17 temp
// database with acme and globex account rows seeded for FK integrity.
func openMigratedPostgresStore(t *testing.T, opts ...Option) (*Store, string, bool) {
	t.Helper()
	dsn, ok := openTempPostgresDB(t)
	if !ok {
		return nil, "", false
	}
	ctx := context.Background()

	runner, err := migrate.OpenCloud(ctx, dsn)
	if err != nil {
		t.Fatalf("migrate.OpenCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		_ = runner.Close()
		t.Fatalf("migrate.Up: %v", err)
	}
	if err := runner.Close(); err != nil {
		t.Fatalf("migrate.Close: %v", err)
	}

	store, err := Open(ctx, DialectPostgres, dsn, opts...)
	if err != nil {
		t.Fatalf("billing.Open(postgres): %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	seedPostgresAccounts(t, store)
	return store, dsn, true
}

func seedPostgresAccounts(t *testing.T, store *Store) {
	t.Helper()
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	accounts := []struct {
		id   string
		name string
		slug string
		plan string
	}{
		{conformance.AcmeAccountID, "Acme Robotics", "acme", "pro"},
		{conformance.GlobexAccountID, "Globex", "globex", "free"},
	}
	for _, a := range accounts {
		err := store.DB().Exec(
			`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
			a.id, a.name, a.slug, a.plan, now,
		).Error
		if err != nil {
			t.Fatalf("seed postgres account %s: %v", a.slug, err)
		}
	}
}

func ensureAccountRow(t *testing.T, store *Store, accountID string) {
	t.Helper()
	if store.Dialect() != DialectPostgres {
		return
	}
	now := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	err := store.DB().Exec(
		`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		accountID, "Account "+accountID, "acct-"+strings.ToLower(accountID), "pro", now,
	).Error
	if err != nil {
		t.Fatalf("ensure postgres account %s: %v", accountID, err)
	}
}
