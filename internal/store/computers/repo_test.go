// Tests for DB-COMPUTERS: migration idempotency, GORM models and repositories
// for computers, sign_in_requests, plans, account_entitlement_overrides, and
// key_escrow across PostgreSQL 17 (-tags db) and pure-Go SQLite.
package computers_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	_ "modernc.org/sqlite"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/conformance"
)

const (
	testAcmeDeviceID   = "01J0ACMEDEV000000000000001"
	testGlobexDeviceID = "01J0GLBXDEV000000000000002"
	testBotID          = "01J0ATLASBT000000000000001"
	testComputerID     = "01J0COMP000000000000000001"
)

// sqliteCloudTablesDDL creates the three cloud-only tables from
// 0007_computers_plans.sql (plans, account_entitlement_overrides, key_escrow)
// in SQLite test databases alongside db/migrations/bot/0001_bot.sql (which
// already creates computers and sign_in_requests).
const sqliteCloudTablesDDL = `
CREATE TABLE IF NOT EXISTS accounts (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  plan_id TEXT NOT NULL,
  created_at DATETIME NOT NULL
);

CREATE TABLE IF NOT EXISTS plans (
  id TEXT PRIMARY KEY,
  name TEXT NOT NULL,
  entitlements TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS account_entitlement_overrides (
  account_id TEXT NOT NULL REFERENCES accounts(id),
  key TEXT NOT NULL,
  value TEXT NOT NULL,
  set_by TEXT NOT NULL,
  reason TEXT NOT NULL,
  set_at DATETIME NOT NULL,
  PRIMARY KEY (account_id, key)
);

CREATE TABLE IF NOT EXISTS key_escrow (
  id TEXT PRIMARY KEY,
  account_id TEXT NOT NULL,
  device_id TEXT NOT NULL REFERENCES devices(id),
  name TEXT NOT NULL,
  ciphertext BLOB NOT NULL
);
`

func openSQLiteTestStore(t *testing.T, opts ...computers.StoreOption) (*computers.Store, *sql.DB) {
	t.Helper()
	dsn := filepath.Join(t.TempDir(), "computers.db")
	sqlDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("sql.Open(sqlite): %v", err)
	}
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	ctx := context.Background()
	if _, err := sqlDB.ExecContext(ctx, "PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;"); err != nil {
		t.Fatalf("sqlite pragmas: %v", err)
	}

	runner, err := migrate.NewBot(sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewBot: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("bot migrate Up: %v", err)
	}
	if _, err := sqlDB.ExecContext(ctx, sqliteCloudTablesDDL); err != nil {
		t.Fatalf("sqlite cloud tables ddl: %v", err)
	}

	store, err := computers.OpenSQLDB(sqlDB, computers.DialectSQLite, opts...)
	if err != nil {
		t.Fatalf("OpenSQLDB(sqlite): %v", err)
	}
	return store, sqlDB
}

func seedParentRows(t *testing.T, dialect computers.Dialect, sqlDB *sql.DB) {
	t.Helper()
	ctx := context.Background()
	now := time.Now().UTC()

	var acctSQL, devSQL string
	if dialect == computers.DialectPostgres {
		acctSQL = `INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES ($1, $2, $3, $4, $5) ON CONFLICT (id) DO NOTHING`
		devSQL = `INSERT INTO devices (id, account_id, name, kind, public_key, created_at) VALUES ($1, $2, $3, $4, $5, $6) ON CONFLICT (id) DO NOTHING`
	} else {
		acctSQL = `INSERT OR IGNORE INTO accounts (id, name, slug, plan_id, created_at) VALUES (?, ?, ?, ?, ?)`
		devSQL = `INSERT OR IGNORE INTO devices (id, account_id, name, kind, public_key, created_at) VALUES (?, ?, ?, ?, ?, ?)`
	}

	for _, a := range []struct {
		id, name, slug string
	}{
		{conformance.AcmeAccountID, "Acme Corp", "acme"},
		{conformance.GlobexAccountID, "Globex Corp", "globex"},
	} {
		if _, err := sqlDB.ExecContext(ctx, acctSQL, a.id, a.name, a.slug, "pro", now); err != nil {
			t.Fatalf("seed account %s: %v", a.slug, err)
		}
	}

	for _, d := range []struct {
		id, accountID, name string
	}{
		{testAcmeDeviceID, conformance.AcmeAccountID, "acme-box-1"},
		{testGlobexDeviceID, conformance.GlobexAccountID, "globex-box-1"},
	} {
		if _, err := sqlDB.ExecContext(ctx, devSQL, d.id, d.accountID, d.name, "companion", []byte("ed25519-pub-key"), now); err != nil {
			t.Fatalf("seed device %s: %v", d.name, err)
		}
	}
}

func runAllRepoConformance(t *testing.T, newStore func(t *testing.T) (*computers.Store, *sql.DB)) {
	t.Helper()

	t.Run("ComputerRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[computers.Computer] {
			st, _ := newStore(t)
			region := "iad"
			return conformance.RepoFixture[computers.Computer]{
				Repo:         st.Computers(),
				Tx:           st,
				TenantScoped: true,
				FilterKey:    "name",
				NewItem: func(id, label string) computers.Computer {
					return computers.Computer{
						ID:        id,
						Name:      label,
						Provider:  "fly",
						Size:      "medium",
						Region:    &region,
						State:     "running",
						Role:      "companion",
						AlwaysOn:  false,
						CreatedAt: time.Now().UTC().Truncate(time.Microsecond),
					}
				},
				IDOf:    func(c computers.Computer) string { return c.ID },
				LabelOf: func(c computers.Computer) string { return c.Name },
			}
		})
	})

	t.Run("SignInRequestRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[computers.SignInRequest] {
			st, _ := newStore(t)
			reason := "browser login required"
			return conformance.RepoFixture[computers.SignInRequest]{
				Repo:         st.SignInRequests(),
				Tx:           st,
				TenantScoped: true,
				FilterKey:    "site",
				NewItem: func(id, label string) computers.SignInRequest {
					return computers.SignInRequest{
						ID:         id,
						BotID:      testBotID,
						ComputerID: testComputerID,
						Site:       label,
						Reason:     &reason,
						Status:     "pending",
						CreatedAt:  time.Now().UTC().Truncate(time.Microsecond),
					}
				},
				IDOf:    func(r computers.SignInRequest) string { return r.ID },
				LabelOf: func(r computers.SignInRequest) string { return r.Site },
			}
		})
	})

	t.Run("PlanRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[computers.Plan] {
			st, _ := newStore(t)
			return conformance.RepoFixture[computers.Plan]{
				Repo:         st.Plans(),
				Tx:           st,
				TenantScoped: false,
				FilterKey:    "name",
				NewItem: func(id, label string) computers.Plan {
					return computers.Plan{
						ID:           id,
						Name:         label,
						Entitlements: computers.JSON(`{"max_companions":3,"always_on":true}`),
					}
				},
				IDOf:    func(p computers.Plan) string { return p.ID },
				LabelOf: func(p computers.Plan) string { return p.Name },
			}
		})
	})

	t.Run("EntitlementOverrideRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[computers.EntitlementOverride] {
			st, sqlDB := newStore(t)
			seedParentRows(t, st.Dialect(), sqlDB)
			return conformance.RepoFixture[computers.EntitlementOverride]{
				Repo:         st.EntitlementOverrides(),
				Tx:           st,
				TenantScoped: true,
				FilterKey:    "reason",
				NewItem: func(id, label string) computers.EntitlementOverride {
					return computers.EntitlementOverride{
						Key:    id,
						Value:  computers.JSON(`{"limit":10}`),
						SetBy:  "operator@hugo.test",
						Reason: label,
						SetAt:  time.Now().UTC().Truncate(time.Microsecond),
					}
				},
				IDOf:    func(e computers.EntitlementOverride) string { return e.Key },
				LabelOf: func(e computers.EntitlementOverride) string { return e.Reason },
			}
		})
	})

	t.Run("KeyEscrowRepo", func(t *testing.T) {
		conformance.RunRepoSuite(t, func(t *testing.T) conformance.RepoFixture[computers.KeyEscrow] {
			st, sqlDB := newStore(t)
			seedParentRows(t, st.Dialect(), sqlDB)
			return conformance.RepoFixture[computers.KeyEscrow]{
				Repo:         st.KeyEscrows(),
				Tx:           st,
				TenantScoped: true,
				FilterKey:    "name",
				NewItem: func(id, label string) computers.KeyEscrow {
					return computers.KeyEscrow{
						ID:         id,
						DeviceID:   testAcmeDeviceID,
						Name:       label,
						Ciphertext: []byte("sealed-blob-" + label),
					}
				},
				IDOf:    func(k computers.KeyEscrow) string { return k.ID },
				LabelOf: func(k computers.KeyEscrow) string { return k.Name },
			}
		})
	})
}

// TestAC1_ConformancePostgresAndSQLite verifies AC-1: migration applied ->
// pkg/ports/core/conformance.RunRepoSuite passes for all 5 repositories on both
// SQLite and PostgreSQL 17 (under -tags db).
func TestAC1_ConformancePostgresAndSQLite(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		runAllRepoConformance(t, func(t *testing.T) (*computers.Store, *sql.DB) {
			return openSQLiteTestStore(t)
		})
	})

	if pgTestsEnabled {
		t.Run("Postgres", func(t *testing.T) {
			runAllRepoConformance(t, func(t *testing.T) (*computers.Store, *sql.DB) {
				return openPostgresTestStore(t)
			})
		})
	}
}

func assertCrossTenantIsolation(t *testing.T, st *computers.Store, sqlDB *sql.DB) {
	t.Helper()
	seedParentRows(t, st.Dialect(), sqlDB)

	noAcct := context.Background()
	acmeCtx := ports.WithAccount(noAcct, conformance.AcmeAccountID)
	globexCtx := ports.WithAccount(noAcct, conformance.GlobexAccountID)

	compID := computers.NewULID()
	if err := st.Computers().Put(acmeCtx, computers.Computer{
		ID:       compID,
		Name:     "acme-workstation",
		Provider: "fly",
		Size:     "large",
		State:    "running",
		Role:     "companion",
		AlwaysOn: true,
	}); err != nil {
		t.Fatalf("put acme computer: %v", err)
	}
	if _, err := st.Computers().Get(globexCtx, compID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme computer: want ErrNotFound, got %v", err)
	}
	if _, err := st.Computers().Get(noAcct, compID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("no-account Get computer: want ErrMissingAccount, got %v", err)
	}
	if err := st.Computers().Delete(globexCtx, compID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Delete acme computer: want ErrNotFound, got %v", err)
	}

	reqID := computers.NewULID()
	if err := st.SignInRequests().Put(acmeCtx, computers.SignInRequest{
		ID:         reqID,
		BotID:      testBotID,
		ComputerID: compID,
		Site:       "https://github.com",
		Status:     "pending",
	}); err != nil {
		t.Fatalf("put acme sign_in_request: %v", err)
	}
	if _, err := st.SignInRequests().Get(globexCtx, reqID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme sign_in_request: want ErrNotFound, got %v", err)
	}
	if _, err := st.SignInRequests().Get(noAcct, reqID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("no-account Get sign_in_request: want ErrMissingAccount, got %v", err)
	}

	const ovKey = "max_companions"
	if err := st.EntitlementOverrides().Put(acmeCtx, computers.EntitlementOverride{
		Key:    ovKey,
		Value:  computers.JSON(`25`),
		SetBy:  "operator@hugo.test",
		Reason: "enterprise trial",
	}); err != nil {
		t.Fatalf("put acme override: %v", err)
	}
	if _, err := st.EntitlementOverrides().Get(globexCtx, ovKey); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme override: want ErrNotFound, got %v", err)
	}
	if _, err := st.EntitlementOverrides().Get(noAcct, ovKey); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("no-account Get override: want ErrMissingAccount, got %v", err)
	}

	escrowID := computers.NewULID()
	if err := st.KeyEscrows().Put(acmeCtx, computers.KeyEscrow{
		ID:         escrowID,
		DeviceID:   testAcmeDeviceID,
		Name:       "github-ssh",
		Ciphertext: []byte("opaque-ciphertext-bytes"),
	}); err != nil {
		t.Fatalf("put acme key_escrow: %v", err)
	}
	if _, err := st.KeyEscrows().Get(globexCtx, escrowID); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("globex Get acme key_escrow: want ErrNotFound, got %v", err)
	}
	if _, err := st.KeyEscrows().Get(noAcct, escrowID); !errors.Is(err, ports.ErrMissingAccount) {
		t.Fatalf("no-account Get key_escrow: want ErrMissingAccount, got %v", err)
	}

	// Confirm acme rows are completely intact after cross-tenant attempts.
	if got, err := st.Computers().Get(acmeCtx, compID); err != nil || got.Name != "acme-workstation" {
		t.Fatalf("acme computer altered: got=%+v err=%v", got, err)
	}
	if got, err := st.SignInRequests().Get(acmeCtx, reqID); err != nil || got.Site != "https://github.com" {
		t.Fatalf("acme sign_in_request altered: got=%+v err=%v", got, err)
	}
	if got, err := st.EntitlementOverrides().Get(acmeCtx, ovKey); err != nil || got.Reason != "enterprise trial" {
		t.Fatalf("acme override altered: got=%+v err=%v", got, err)
	}
	if got, err := st.KeyEscrows().Get(acmeCtx, escrowID); err != nil || got.Name != "github-ssh" {
		t.Fatalf("acme key_escrow altered: got=%+v err=%v", got, err)
	}
}

// TestAC2_CrossTenantReadReturnsNotFound verifies AC-2: reading an acme row by
// id under a globex context returns ports.ErrNotFound across every tenant table.
func TestAC2_CrossTenantReadReturnsNotFound(t *testing.T) {
	t.Run("SQLite", func(t *testing.T) {
		st, sqlDB := openSQLiteTestStore(t)
		assertCrossTenantIsolation(t, st, sqlDB)
	})

	if pgTestsEnabled {
		t.Run("Postgres", func(t *testing.T) {
			st, sqlDB := openPostgresTestStore(t)
			assertCrossTenantIsolation(t, st, sqlDB)
		})
	}
}

type columnMeta struct {
	Table      string
	Column     string
	DataType   string
	IsNullable string
}

func snapshotPostgresSchema(t *testing.T, sqlDB *sql.DB) ([]columnMeta, map[string]bool) {
	t.Helper()
	ctx := context.Background()
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT table_name, column_name, data_type, is_nullable
		FROM information_schema.columns
		WHERE table_schema = 'public'
		  AND table_name IN ('computers', 'sign_in_requests', 'plans', 'account_entitlement_overrides', 'key_escrow')
		ORDER BY table_name, ordinal_position
	`)
	if err != nil {
		t.Fatalf("query information_schema.columns: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var cols []columnMeta
	for rows.Next() {
		var c columnMeta
		if err := rows.Scan(&c.Table, &c.Column, &c.DataType, &c.IsNullable); err != nil {
			t.Fatalf("scan columnMeta: %v", err)
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}

	rlsRows, err := sqlDB.QueryContext(ctx, `
		SELECT c.relname, c.relrowsecurity
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		  AND c.relname IN ('computers', 'sign_in_requests', 'plans', 'account_entitlement_overrides', 'key_escrow')
		ORDER BY c.relname
	`)
	if err != nil {
		t.Fatalf("query pg_class RLS: %v", err)
	}
	defer func() { _ = rlsRows.Close() }()

	rls := make(map[string]bool)
	for rlsRows.Next() {
		var name string
		var enabled bool
		if err := rlsRows.Scan(&name, &enabled); err != nil {
			t.Fatalf("scan RLS: %v", err)
		}
		rls[name] = enabled
	}
	if err := rlsRows.Err(); err != nil {
		t.Fatalf("rlsRows.Err: %v", err)
	}
	return cols, rls
}

func snapshotSQLiteSchema(t *testing.T, sqlDB *sql.DB) []string {
	t.Helper()
	ctx := context.Background()
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT name, sql
		FROM sqlite_master
		WHERE type = 'table'
		  AND name IN ('computers', 'sign_in_requests', 'plans', 'account_entitlement_overrides', 'key_escrow')
		ORDER BY name
	`)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	defer func() { _ = rows.Close() }()

	var out []string
	for rows.Next() {
		var name, ddl string
		if err := rows.Scan(&name, &ddl); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}
		out = append(out, name+":"+ddl)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows.Err: %v", err)
	}
	return out
}

func extractGooseUp(raw string) string {
	if idx := strings.Index(raw, "-- +goose Down"); idx >= 0 {
		return raw[:idx]
	}
	return raw
}

// TestAC3_MigrationIdempotent verifies AC-3: running 0007_computers_plans.sql
// (and the bot migration on SQLite) twice raises no error and leaves the schema
// completely unchanged.
func TestAC3_MigrationIdempotent(t *testing.T) {
	ctx := context.Background()

	t.Run("SQLite", func(t *testing.T) {
		_, sqlDB := openSQLiteTestStore(t)
		before := snapshotSQLiteSchema(t, sqlDB)
		if len(before) != 5 {
			t.Fatalf("expected 5 tables in SQLite snapshot, got %d", len(before))
		}

		// Run bot migration runner a second time.
		runner, err := migrate.NewBot(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewBot: %v", err)
		}
		res, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second bot migrate Up failed: %v", err)
		}
		if len(res.Applied) != 0 {
			t.Fatalf("second bot migrate Up applied %d migrations, want 0", len(res.Applied))
		}

		// Re-execute the raw bot + cloud SQLite Up DDL directly.
		botSQL, err := fs.ReadFile(db.BotMigrations(), "0001_bot.sql")
		if err != nil {
			t.Fatalf("read 0001_bot.sql: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, extractGooseUp(string(botSQL))); err != nil {
			t.Fatalf("re-exec 0001_bot.sql Up: %v", err)
		}
		if _, err := sqlDB.ExecContext(ctx, sqliteCloudTablesDDL); err != nil {
			t.Fatalf("re-exec sqliteCloudTablesDDL: %v", err)
		}

		after := snapshotSQLiteSchema(t, sqlDB)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("SQLite schema changed after second migration:\nbefore=%v\nafter=%v", before, after)
		}
	})

	if pgTestsEnabled {
		t.Run("Postgres", func(t *testing.T) {
			_, sqlDB := openPostgresTestStore(t)
			beforeCols, beforeRLS := snapshotPostgresSchema(t, sqlDB)
			if len(beforeCols) == 0 {
				t.Fatalf("expected non-empty Postgres schema snapshot")
			}

			// Verify RLS flags on the 4 tenant tables and disabled on global plans.
			wantRLS := map[string]bool{
				"computers":                     true,
				"sign_in_requests":              true,
				"plans":                         false,
				"account_entitlement_overrides": true,
				"key_escrow":                    true,
			}
			if !reflect.DeepEqual(beforeRLS, wantRLS) {
				t.Fatalf("RLS mismatch: want %v, got %v", wantRLS, beforeRLS)
			}

			// Run cloud migration runner a second time.
			runner, err := migrate.NewCloud(sqlDB)
			if err != nil {
				t.Fatalf("migrate.NewCloud: %v", err)
			}
			res, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("second cloud migrate Up failed: %v", err)
			}
			if len(res.Applied) != 0 {
				t.Fatalf("second cloud migrate Up applied %d migrations, want 0", len(res.Applied))
			}

			// Also re-execute raw 0007_computers_plans.sql Up DDL directly against Postgres.
			raw0007, err := fs.ReadFile(db.CloudMigrations(), "0007_computers_plans.sql")
			if err != nil {
				t.Fatalf("read 0007_computers_plans.sql: %v", err)
			}
			if _, err := sqlDB.ExecContext(ctx, extractGooseUp(string(raw0007))); err != nil {
				t.Fatalf("re-exec raw 0007_computers_plans.sql Up failed: %v", err)
			}

			afterCols, afterRLS := snapshotPostgresSchema(t, sqlDB)
			if !reflect.DeepEqual(beforeCols, afterCols) {
				t.Fatalf("Postgres columns changed after second migration:\nbefore=%v\nafter=%v", beforeCols, afterCols)
			}
			if !reflect.DeepEqual(beforeRLS, afterRLS) {
				t.Fatalf("Postgres RLS changed after second migration:\nbefore=%v\nafter=%v", beforeRLS, afterRLS)
			}
		})
	}
}

// TestAC4_CleanCheckoutAndStoreInvariants verifies AC-4 and store invariants:
// structured db.db_computers logging with zero ciphertext leakage, seed adapter
// idempotency, domain helpers, validation errors, FK error mapping, ULIDs, and
// file-backed Open/Close lifecycle.
func TestAC4_CleanCheckoutAndStoreInvariants(t *testing.T) {
	t.Run("StructuredLoggingAndNoCiphertextLeak", func(t *testing.T) {
		var logBuf bytes.Buffer
		logger := telemetry.NewLogger(
			"hugo-cloud-api",
			telemetry.WithLogOutput(&logBuf),
			telemetry.WithDisableOTelLogBridge(),
		)
		st, sqlDB := openSQLiteTestStore(t, computers.WithLogger(logger))
		seedParentRows(t, st.Dialect(), sqlDB)

		ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)
		const secretSentinel = "ULTRA_SECRET_ESCROW_CIPHERTEXT_999"
		item := computers.KeyEscrow{
			ID:         computers.NewULID(),
			DeviceID:   testAcmeDeviceID,
			Name:       "ssh-key",
			Ciphertext: []byte(secretSentinel),
		}
		if err := st.KeyEscrows().Put(ctx, item); err != nil {
			t.Fatalf("Put KeyEscrow: %v", err)
		}
		// Even logging the struct directly must redact Ciphertext via LogValuer.
		logger.InfoContext(ctx, "escrow-check", slog.Any("escrow", item))

		logs := logBuf.String()
		if !strings.Contains(logs, `"msg":"db.db_computers"`) {
			t.Fatalf("expected db.db_computers log event, got: %s", logs)
		}
		if !strings.Contains(logs, `"outcome":"ok"`) {
			t.Fatalf("expected outcome=ok in log event, got: %s", logs)
		}
		if strings.Contains(logs, secretSentinel) {
			t.Fatalf("ciphertext leaked into structured logs: %s", logs)
		}
	})

	t.Run("SeedAdapterIdempotency", func(t *testing.T) {
		st, _ := openSQLiteTestStore(t)

		planAdapter := seed.NewTypedRepoAdapter(st.Plans(), seed.TypedRepoConfig[computers.Plan]{
			TenantScoped: false,
			GetID:        func(p computers.Plan) string { return p.ID },
			FromRecord: func(rec seed.Record) (computers.Plan, error) {
				entBytes, err := json.Marshal(rec["entitlements"])
				if err != nil {
					return computers.Plan{}, err
				}
				return computers.Plan{
					ID:           rec["id"].(string),
					Name:         rec["name"].(string),
					Entitlements: computers.JSON(entBytes),
				}, nil
			},
			ToRecord: func(p computers.Plan) seed.Record {
				var ent any
				_ = json.Unmarshal(p.Entitlements, &ent)
				return seed.Record{
					"id":           p.ID,
					"name":         p.Name,
					"entitlements": ent,
				}
			},
		})

		compAdapter := seed.NewTypedRepoAdapter(st.Computers(), seed.TypedRepoConfig[computers.Computer]{
			TenantScoped:  true,
			KnownAccounts: []string{conformance.AcmeAccountID},
			GetID:         func(c computers.Computer) string { return c.ID },
			FromRecord: func(rec seed.Record) (computers.Computer, error) {
				raw, err := json.Marshal(rec)
				if err != nil {
					return computers.Computer{}, err
				}
				var c computers.Computer
				if err := json.Unmarshal(raw, &c); err != nil {
					return computers.Computer{}, err
				}
				return c, nil
			},
			ToRecord: func(c computers.Computer) seed.Record {
				raw, _ := json.Marshal(c)
				var rec seed.Record
				_ = json.Unmarshal(raw, &rec)
				return rec
			},
		})

		repoStore, err := seed.NewRepoStore(st, map[string]seed.EntityRepository{
			"plans":     planAdapter,
			"computers": compAdapter,
		})
		if err != nil {
			t.Fatalf("seed.NewRepoStore: %v", err)
		}

		manifests := fstest.MapFS{
			"000-index.yaml": {Data: []byte("version: 1\nmanifests:\n  - 010-plans.yaml\n  - 220-computers.yaml\n")},
			"010-plans.yaml": {Data: []byte(`version: 1
entity: plans
natural_key: [id]
records:
  - id: free
    name: Free
    entitlements:
      max_companions: 1
  - id: pro
    name: Pro
    entitlements:
      max_companions: 5
`)},
			"220-computers.yaml": {Data: []byte(`version: 1
entity: computers
depends_on: [010-plans.yaml]
tenant_scoped: true
natural_key: [account_id, name]
records:
  - id: 01J0SEEDCOMP00000000000001
    account_id: ` + conformance.AcmeAccountID + `
    name: acme-comp-1
    provider: fly
    size: medium
    state: running
    role: companion
    always_on: false
    created_at: "2026-12-10T00:00:00Z"
`)},
		}

		runner, err := seed.NewRunner(repoStore, seed.WithFS(manifests))
		if err != nil {
			t.Fatalf("seed.NewRunner: %v", err)
		}
		first, err := runner.Run(context.Background(), seed.RunOptions{})
		if err != nil {
			t.Fatalf("first seed Run: %v", err)
		}
		if first.RowsChanged != 3 {
			t.Fatalf("first seed RowsChanged: want 3, got %d", first.RowsChanged)
		}

		second, err := runner.Run(context.Background(), seed.RunOptions{})
		if err != nil {
			t.Fatalf("second seed Run: %v", err)
		}
		if second.RowsChanged != 0 {
			t.Fatalf("idempotent second seed RowsChanged: want 0, got %d", second.RowsChanged)
		}
	})

	t.Run("DomainHelpersValidationAndFKs", func(t *testing.T) {
		runChecks := func(t *testing.T, st *computers.Store, sqlDB *sql.DB) {
			t.Helper()
			seedParentRows(t, st.Dialect(), sqlDB)
			ctx := ports.WithAccount(context.Background(), conformance.AcmeAccountID)

			// ULID validity.
			u := computers.NewULID()
			if !computers.IsValidULID(u) {
				t.Fatalf("NewULID produced invalid ULID: %q", u)
			}
			if computers.IsValidULID("too-short") || computers.IsValidULID("ZZZZZZZZZZZZZZZZZZZZZZZZZZ") {
				t.Fatalf("IsValidULID accepted invalid input")
			}

			// ParseDialect.
			if d, err := computers.ParseDialect("POSTGRESQL"); err != nil || d != computers.DialectPostgres {
				t.Fatalf("ParseDialect(POSTGRESQL): got (%q, %v)", d, err)
			}
			if d, err := computers.ParseDialect("sqlite3"); err != nil || d != computers.DialectSQLite {
				t.Fatalf("ParseDialect(sqlite3): got (%q, %v)", d, err)
			}
			if _, err := computers.ParseDialect("mysql"); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("ParseDialect(mysql): want ErrInvalidInput, got %v", err)
			}

			// Computers domain helpers + always_on filter.
			c1 := computers.Computer{
				ID:       computers.NewULID(),
				Name:     "box-alpha",
				Provider: "fly",
				Size:     "small",
				State:    "stopped",
				Role:     "companion",
				AlwaysOn: false,
			}
			c2 := computers.Computer{
				ID:       computers.NewULID(),
				Name:     "box-beta",
				Provider: "e2b",
				Size:     "large",
				State:    "running",
				Role:     "companion",
				AlwaysOn: true,
			}
			if err := st.Computers().Put(ctx, c1); err != nil {
				t.Fatalf("Put c1: %v", err)
			}
			if err := st.Computers().Put(ctx, c2); err != nil {
				t.Fatalf("Put c2: %v", err)
			}

			byName, err := st.Computers().GetByName(ctx, "box-alpha")
			if err != nil || byName.ID != c1.ID {
				t.Fatalf("GetByName(box-alpha): got=%+v err=%v", byName, err)
			}
			total, err := st.Computers().CountByAccount(ctx)
			if err != nil || total != 2 {
				t.Fatalf("CountByAccount: want 2, got (%d, %v)", total, err)
			}
			alwaysOnCount, err := st.Computers().CountAlwaysOn(ctx)
			if err != nil || alwaysOnCount != 1 {
				t.Fatalf("CountAlwaysOn: want 1, got (%d, %v)", alwaysOnCount, err)
			}
			alwaysOnPage, err := st.Computers().List(ctx, ports.ListOpts{Filter: map[string]string{"always_on": "true"}})
			if err != nil || len(alwaysOnPage.Items) != 1 || alwaysOnPage.Items[0].ID != c2.ID {
				t.Fatalf("List always_on=true: got=%+v err=%v", alwaysOnPage, err)
			}

			now := time.Now().UTC().Truncate(time.Microsecond)
			if err := st.Computers().UpdateState(ctx, c1.ID, "running", &now); err != nil {
				t.Fatalf("UpdateState: %v", err)
			}
			reloaded, err := st.Computers().Get(ctx, c1.ID)
			if err != nil || reloaded.State != "running" || reloaded.LastActiveAt == nil || !reloaded.LastActiveAt.Equal(now) {
				t.Fatalf("Get after UpdateState: got=%+v err=%v", reloaded, err)
			}

			// SignInRequest UpdateStatus.
			srID := computers.NewULID()
			if err := st.SignInRequests().Put(ctx, computers.SignInRequest{
				ID:         srID,
				BotID:      testBotID,
				ComputerID: c1.ID,
				Site:       "https://linear.app",
				Status:     "pending",
			}); err != nil {
				t.Fatalf("Put SignInRequest: %v", err)
			}
			if err := st.SignInRequests().UpdateStatus(ctx, srID, "completed"); err != nil {
				t.Fatalf("UpdateStatus: %v", err)
			}
			srGot, err := st.SignInRequests().Get(ctx, srID)
			if err != nil || srGot.Status != "completed" {
				t.Fatalf("Get after UpdateStatus: got=%+v err=%v", srGot, err)
			}

			// EntitlementOverride ListAll + invalid JSON rejection.
			if err := st.EntitlementOverrides().Put(ctx, computers.EntitlementOverride{
				Key:    "max_bots",
				Value:  computers.JSON(`10`),
				SetBy:  "operator@hugo.test",
				Reason: "pilot",
			}); err != nil {
				t.Fatalf("Put EntitlementOverride: %v", err)
			}
			allOverrides, err := st.EntitlementOverrides().ListAll(ctx)
			if err != nil || len(allOverrides) != 1 || allOverrides[0].Key != "max_bots" {
				t.Fatalf("ListAll overrides: got=%+v err=%v", allOverrides, err)
			}
			if err := st.EntitlementOverrides().Put(ctx, computers.EntitlementOverride{
				Key:    "bad_json",
				Value:  computers.JSON(`{not-json`),
				SetBy:  "operator@hugo.test",
				Reason: "bad",
			}); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("Put invalid JSON override: want ErrInvalidInput, got %v", err)
			}

			// KeyEscrow ListByDevice + FK violation -> ErrInvalidInput.
			kID := computers.NewULID()
			if err := st.KeyEscrows().Put(ctx, computers.KeyEscrow{
				ID:         kID,
				DeviceID:   testAcmeDeviceID,
				Name:       "gpg",
				Ciphertext: []byte{1, 2, 3, 4},
			}); err != nil {
				t.Fatalf("Put KeyEscrow: %v", err)
			}
			byDev, err := st.KeyEscrows().ListByDevice(ctx, testAcmeDeviceID)
			if err != nil || len(byDev) != 1 || byDev[0].ID != kID {
				t.Fatalf("ListByDevice: got=%+v err=%v", byDev, err)
			}
			if err := st.KeyEscrows().Put(ctx, computers.KeyEscrow{
				ID:         computers.NewULID(),
				DeviceID:   "01J0MISSINGDEV000000000000",
				Name:       "orphan",
				Ciphertext: []byte{9, 8, 7},
			}); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("Put KeyEscrow with nonexistent device FK: want ErrInvalidInput, got %v", err)
			}

			// Unknown filter key & bad cursor rejected fail-closed.
			if _, err := st.Computers().List(ctx, ports.ListOpts{Filter: map[string]string{"sql_inject": "1=1"}}); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("unknown filter key: want ErrInvalidInput, got %v", err)
			}
			if _, err := st.Computers().List(ctx, ports.ListOpts{Cursor: "!!!not-base64!!!"}); !errors.Is(err, ports.ErrInvalidInput) {
				t.Fatalf("bad cursor: want ErrInvalidInput, got %v", err)
			}

			// Nested InTx savepoint rollback keeps outer commit intact.
			outerID := computers.NewULID()
			innerID := computers.NewULID()
			if err := st.InTx(ctx, func(outerCtx context.Context) error {
				if err := st.Computers().Put(outerCtx, computers.Computer{
					ID: outerID, Name: "outer", Provider: "fly", Size: "small", State: "running", Role: "companion",
				}); err != nil {
					return err
				}
				_ = st.InTx(outerCtx, func(innerCtx context.Context) error {
					if err := st.Computers().Put(innerCtx, computers.Computer{
						ID: innerID, Name: "inner-rollback", Provider: "fly", Size: "small", State: "running", Role: "companion",
					}); err != nil {
						return err
					}
					return errors.New("rollback inner savepoint")
				})
				return nil
			}); err != nil {
				t.Fatalf("nested InTx: %v", err)
			}
			if _, err := st.Computers().Get(ctx, outerID); err != nil {
				t.Fatalf("outer tx item missing: %v", err)
			}
			if _, err := st.Computers().Get(ctx, innerID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("inner savepoint item leaked: want ErrNotFound, got %v", err)
			}
		}

		t.Run("SQLite", func(t *testing.T) {
			st, sqlDB := openSQLiteTestStore(t)
			runChecks(t, st, sqlDB)
		})
		if pgTestsEnabled {
			t.Run("Postgres", func(t *testing.T) {
				st, sqlDB := openPostgresTestStore(t)
				runChecks(t, st, sqlDB)
			})
		}
	})

	t.Run("OpenAndCloseSQLite", func(t *testing.T) {
		dbPath := filepath.Join(t.TempDir(), "open-close.db")
		ctx := context.Background()
		st, err := computers.Open(ctx, computers.DialectSQLite, dbPath)
		if err != nil {
			t.Fatalf("computers.Open(sqlite): %v", err)
		}
		if err := st.Close(); err != nil {
			t.Fatalf("Store.Close: %v", err)
		}
	})
}
