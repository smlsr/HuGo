package prodcap

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/pkg/ports"
	coreconf "github.com/hugo-ai/hugo/pkg/ports/core/conformance"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
	prodcapconf "github.com/hugo-ai/hugo/pkg/ports/prodcap/conformance"
)

func strPtr(s string) *string { return &s }
func boolPtr(b bool) *bool    { return &b }

type testBackend struct {
	name    string
	dialect Dialect
	open    func(t *testing.T, opts ...Option) *Store
}

const (
	acmeBotID       = "01J0BOT0000000000000000001"
	acmeBot2ID      = "01J0BOT0000000000000000003"
	globexBotID     = "01J0BOT0000000000000000002"
	acmeRoutineID   = "01J0RTN0000000000000000001"
	globexRoutineID = "01J0RTN0000000000000000002"
	acmeDeviceID    = "01J0DEV0000000000000000001"
	globexDeviceID  = "01J0DEV0000000000000000002"
	acmeStepID      = "01J0STP0000000000000000001"
	globexStepID    = "01J0STP0000000000000000002"
	acmeBundleID    = "01J0BND0000000000000000001"
	globexBundleID  = "01J0BND0000000000000000002"
	acmeSourceID    = "01J0SRC0000000000000000001"
	globexSourceID  = "01J0SRC0000000000000000002"
)

func openTempPostgresDSN(t *testing.T) (string, bool) {
	t.Helper()
	if !postgresDBTestsEnabled {
		return "", false
	}
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		t.Fatalf("open postgres admin dsn: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		t.Fatalf("ping postgres admin dsn: %v", err)
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("generate temp db suffix: %v", err)
	}
	dbName := "hugo_prodcap_test_" + hex.EncodeToString(randBytes[:])
	if _, err := adminDB.ExecContext(ctx, `CREATE DATABASE "`+dbName+`"`); err != nil {
		_ = adminDB.Close()
		t.Fatalf("create temp database %s: %v", dbName, err)
	}

	t.Cleanup(func() {
		cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanCancel()
		_, _ = adminDB.ExecContext(cleanCtx,
			`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()`,
			dbName,
		)
		_, _ = adminDB.ExecContext(cleanCtx, `DROP DATABASE IF EXISTS "`+dbName+`"`)
		_ = adminDB.Close()
	})

	parsed, err := url.Parse(baseDSN)
	if err != nil {
		t.Fatalf("parse postgres dsn: %v", err)
	}
	parsed.Path = "/" + dbName
	return parsed.String(), true
}

func openSQLiteTestStore(t *testing.T, opts ...Option) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, DialectSQLite, ":memory:", opts...)
	if err != nil {
		t.Fatalf("Open sqlite :memory:: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	if err := MigrateSQLite(ctx, store.sqlDB); err != nil {
		t.Fatalf("MigrateSQLite: %v", err)
	}
	seedTestFixtures(t, store.sqlDB, DialectSQLite)
	return store
}

func openPostgresTestStore(t *testing.T, dsn string, opts ...Option) *Store {
	t.Helper()
	ctx := context.Background()
	store, err := Open(ctx, DialectPostgres, dsn, opts...)
	if err != nil {
		t.Fatalf("Open postgres temp db: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	runner, err := migrate.NewCloud(store.sqlDB)
	if err != nil {
		t.Fatalf("migrate.NewCloud: %v", err)
	}
	if _, err := runner.Up(ctx); err != nil {
		t.Fatalf("cloud migrate Up: %v", err)
	}
	seedTestFixtures(t, store.sqlDB, DialectPostgres)
	return store
}

func activeBackends(t *testing.T) []testBackend {
	t.Helper()
	backends := []testBackend{
		{
			name:    "sqlite",
			dialect: DialectSQLite,
			open:    openSQLiteTestStore,
		},
	}
	if postgresDBTestsEnabled {
		backends = append(backends, testBackend{
			name:    "postgres",
			dialect: DialectPostgres,
			open: func(t *testing.T, opts ...Option) *Store {
				t.Helper()
				dsn, ok := openTempPostgresDSN(t)
				if !ok {
					t.Skip("postgres db tests disabled")
				}
				return openPostgresTestStore(t, dsn, opts...)
			},
		})
	}
	return backends
}

func seedTestFixtures(t *testing.T, sqlDB *sql.DB, dialect Dialect) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	if dialect == DialectPostgres {
		for _, a := range []struct{ id, name, slug string }{
			{coreconf.AcmeAccountID, "Acme Robotics", "acme"},
			{coreconf.GlobexAccountID, "Globex", "globex"},
		} {
			if _, err := sqlDB.ExecContext(ctx,
				`INSERT INTO accounts (id, name, slug, plan_id, created_at) VALUES ($1, $2, $3, 'pro', $4) ON CONFLICT (id) DO NOTHING`,
				a.id, a.name, a.slug, now,
			); err != nil {
				t.Fatalf("seed pg account %s: %v", a.slug, err)
			}
		}
		for _, b := range []struct{ id, acct, name string }{
			{acmeBotID, coreconf.AcmeAccountID, "atlas"},
			{acmeBot2ID, coreconf.AcmeAccountID, "orion"},
			{globexBotID, coreconf.GlobexAccountID, "globex-bot"},
		} {
			if _, err := sqlDB.ExecContext(ctx,
				`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES ($1, $2, $3, 'ops', '{}'::jsonb, 'cloud', 'ask', true, 1, $4) ON CONFLICT (id) DO NOTHING`,
				b.id, b.acct, b.name, now,
			); err != nil {
				t.Fatalf("seed pg bot %s: %v", b.name, err)
			}
		}
		for _, r := range []struct{ id, acct, bot, name string }{
			{acmeRoutineID, coreconf.AcmeAccountID, acmeBotID, "Morning Routine"},
			{globexRoutineID, coreconf.GlobexAccountID, globexBotID, "Globex Routine"},
		} {
			if _, err := sqlDB.ExecContext(ctx,
				`INSERT INTO routines (id, account_id, bot_id, name, instruction, enabled, remember_items, retry, version) VALUES ($1, $2, $3, $4, 'run daily', true, false, 'none', 1) ON CONFLICT (id) DO NOTHING`,
				r.id, r.acct, r.bot, r.name,
			); err != nil {
				t.Fatalf("seed pg routine %s: %v", r.name, err)
			}
		}
		return
	}

	nowStr := now.Format(time.RFC3339)
	for _, b := range []struct{ id, acct, name string }{
		{acmeBotID, coreconf.AcmeAccountID, "atlas"},
		{acmeBot2ID, coreconf.AcmeAccountID, "orion"},
		{globexBotID, coreconf.GlobexAccountID, "globex-bot"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at) VALUES (?, ?, ?, 'ops', '{}', 'cloud', 'ask', 1, 1, ?)`,
			b.id, b.acct, b.name, nowStr,
		); err != nil {
			t.Fatalf("seed sqlite bot %s: %v", b.name, err)
		}
	}
	for _, r := range []struct{ id, acct, bot, name string }{
		{acmeRoutineID, coreconf.AcmeAccountID, acmeBotID, "Morning Routine"},
		{globexRoutineID, coreconf.GlobexAccountID, globexBotID, "Globex Routine"},
	} {
		if _, err := sqlDB.ExecContext(ctx,
			`INSERT OR IGNORE INTO routines (id, account_id, bot_id, name, instruction, enabled, remember_items, retry, version) VALUES (?, ?, ?, ?, 'run daily', 1, 0, 'none', 1)`,
			r.id, r.acct, r.bot, r.name,
		); err != nil {
			t.Fatalf("seed sqlite routine %s: %v", r.name, err)
		}
	}
}

// TestAC1_MigrationsIdempotentAndPostgresRLS verifies AC-1:
// Both cloud (0013_product_capabilities.sql) and bot (0005_product_capabilities.sql)
// migrations apply cleanly, are idempotent on re-run, round-trip Down + Up cleanly,
// add workflow_mode & briefing_template on routines, and enable Postgres RLS
// (relrowsecurity = true) on all 11 tenant-scoped tables while leaving global
// tables without RLS.
func TestAC1_MigrationsIdempotentAndPostgresRLS(t *testing.T) {
	ctx := context.Background()

	tenantBotTables := []string{
		"routine_steps",
		"routine_step_runs",
		"research_bundles",
		"gatherer_sources",
		"gatherer_notes",
		"mfa_site_policies",
		"storage_policies",
		"storage_object_tiers",
		"integration_domain_policies",
		"discovered_integrations",
	}

	t.Run("sqlite_bot_0005_idempotent_down_up_and_columns", func(t *testing.T) {
		sqlDB, err := sql.Open(sqliteDriverName, ":memory:")
		if err != nil {
			t.Fatalf("open sqlite: %v", err)
		}
		defer func() { _ = sqlDB.Close() }()
		sqlDB.SetMaxOpenConns(1)

		runner, err := migrate.NewBot(sqlDB)
		if err != nil {
			t.Fatalf("migrate.NewBot: %v", err)
		}
		res1, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if len(res1.Applied) < 3 || res1.CurrentVersion < 5 || res1.CurrentVersion != res1.TargetVersion {
			t.Fatalf("first Up = %+v, want >= 3 applied at version >= 5", res1)
		}
		res2, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(res2.Applied) != 0 || res2.CurrentVersion != res1.CurrentVersion {
			t.Fatalf("second Up = %+v, want 0 applied (idempotent)", res2)
		}

		for _, tbl := range tenantBotTables {
			var name string
			if err := sqlDB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type='table' AND name=?`, tbl).Scan(&name); err != nil || name != tbl {
				t.Fatalf("expected bot table %q: name=%q err=%v", tbl, name, err)
			}
		}

		checkRoutineCols := func() map[string]bool {
			cols := map[string]bool{}
			rows, err := sqlDB.QueryContext(ctx, `PRAGMA table_info(routines)`)
			if err != nil {
				t.Fatalf("pragma table_info(routines): %v", err)
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var cid int
				var name, colType string
				var notNull, pk int
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &colType, &notNull, &dflt, &pk); err != nil {
					t.Fatalf("scan pragma: %v", err)
				}
				cols[name] = true
			}
			return cols
		}
		cols := checkRoutineCols()
		for _, wantCol := range []string{"workflow_mode", "briefing_template"} {
			if !cols[wantCol] {
				t.Fatalf("routines missing column %q in sqlite bot migration", wantCol)
			}
		}

		// Verify Down + Up round-trip of 0005_product_capabilities.sql.
		prov, err := goose.NewProvider(goose.DialectSQLite3, sqlDB, db.BotMigrations(), goose.WithDisableGlobalRegistry(true))
		if err != nil {
			t.Fatalf("goose provider: %v", err)
		}
		if _, err := prov.Down(ctx); err != nil {
			t.Fatalf("goose Down 0005: %v", err)
		}
		if _, err := prov.Up(ctx); err != nil {
			t.Fatalf("goose re-Up 0005: %v", err)
		}
		colsAfter := checkRoutineCols()
		if !colsAfter["workflow_mode"] || !colsAfter["briefing_template"] {
			t.Fatalf("routines columns missing after Down+Up round-trip: %+v", colsAfter)
		}

		cur, target, err := runner.Check(ctx)
		if err != nil || cur < 5 || cur != target {
			t.Fatalf("Check: cur=%d target=%d err=%v", cur, target, err)
		}
	})

	if postgresDBTestsEnabled {
		t.Run("postgres_cloud_0013_idempotent_down_up_rls_and_columns", func(t *testing.T) {
			dsn, ok := openTempPostgresDSN(t)
			if !ok {
				t.Skip("postgres db tests disabled")
			}
			sqlDB, err := sql.Open("pgx", dsn)
			if err != nil {
				t.Fatalf("open pg: %v", err)
			}
			defer func() { _ = sqlDB.Close() }()

			runner, err := migrate.NewCloud(sqlDB)
			if err != nil {
				t.Fatalf("migrate.NewCloud: %v", err)
			}
			res1, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("first Up: %v", err)
			}
			if len(res1.Applied) < 10 || res1.CurrentVersion < 13 || res1.CurrentVersion != res1.TargetVersion {
				t.Fatalf("first Up = %+v, want >= 10 applied at version >= 13", res1)
			}
			res2, err := runner.Up(ctx)
			if err != nil {
				t.Fatalf("second Up: %v", err)
			}
			if len(res2.Applied) != 0 || res2.CurrentVersion != res1.CurrentVersion {
				t.Fatalf("second Up = %+v, want 0 applied (idempotent)", res2)
			}

			// All 11 tenant-scoped tables (10 new + routines) must have RLS enabled.
			allTenantTables := append([]string{"routines"}, tenantBotTables...)
			for _, tbl := range allTenantTables {
				var rls bool
				err := sqlDB.QueryRowContext(ctx,
					`SELECT c.relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = $1`,
					tbl,
				).Scan(&rls)
				if err != nil {
					t.Fatalf("query relrowsecurity for %s: %v", tbl, err)
				}
				if !rls {
					t.Fatalf("tenant table %s does not have RLS enabled (relrowsecurity=false)", tbl)
				}
			}

			// The 2 global tables must exist and NOT have RLS enabled.
			for _, tbl := range []string{"client_version_policies", "known_connector_directory"} {
				var rls bool
				err := sqlDB.QueryRowContext(ctx,
					`SELECT c.relrowsecurity FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = 'public' AND c.relname = $1`,
					tbl,
				).Scan(&rls)
				if err != nil {
					t.Fatalf("query relrowsecurity for global table %s: %v", tbl, err)
				}
				if rls {
					t.Fatalf("global table %s should not have RLS enabled", tbl)
				}
			}

			for _, wantCol := range []string{"workflow_mode", "briefing_template"} {
				var colCount int
				err := sqlDB.QueryRowContext(ctx,
					`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'routines' AND column_name = $1`,
					wantCol,
				).Scan(&colCount)
				if err != nil || colCount != 1 {
					t.Fatalf("routines missing column %q on postgres: count=%d err=%v", wantCol, colCount, err)
				}
			}

			// Down + Up round-trip of 0013_product_capabilities.sql on Postgres.
			prov, err := goose.NewProvider(goose.DialectPostgres, sqlDB, db.CloudMigrations(), goose.WithDisableGlobalRegistry(true))
			if err != nil {
				t.Fatalf("goose pg provider: %v", err)
			}
			if _, err := prov.Down(ctx); err != nil {
				t.Fatalf("goose pg Down 0013: %v", err)
			}
			if _, err := prov.Up(ctx); err != nil {
				t.Fatalf("goose pg re-Up 0013: %v", err)
			}
		})
	}
}

// TestAC2_CrossTenantIsolationAllElevenTenantTables verifies AC-2:
// Account globex receives ports.ErrNotFound when querying, deleting, mutating,
// or FK-linking rows owned by account acme across ALL 11 tenant-scoped tables,
// ports.ErrConflict on cross-tenant PK overwrite, and ports.ErrMissingAccount
// when no account is bound in context.
func TestAC2_CrossTenantIsolationAllElevenTenantTables(t *testing.T) {
	for _, be := range activeBackends(t) {
		t.Run(be.name, func(t *testing.T) {
			store := be.open(t)
			acmeCtx := ports.WithAccount(context.Background(), coreconf.AcmeAccountID)
			globexCtx := ports.WithAccount(context.Background(), coreconf.GlobexAccountID)
			noAcctCtx := context.Background()
			now := time.Date(2026, 12, 12, 14, 0, 0, 0, time.UTC)

			// 1. routines (additive workflow_mode + briefing_template)
			t.Run("01_routines_workflow", func(t *testing.T) {
				if _, err := store.RoutineWorkflows().Get(noAcctCtx, acmeRoutineID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v, want ErrMissingAccount", err)
				}
				if err := store.RoutineWorkflows().UpdateWorkflow(acmeCtx, acmeRoutineID, portprodcap.WorkflowModeDAG, strPtr("# Morning")); err != nil {
					t.Fatalf("acme UpdateWorkflow: %v", err)
				}
				got, err := store.RoutineWorkflows().Get(acmeCtx, acmeRoutineID)
				if err != nil || got.WorkflowMode != "dag" || derefStr(got.BriefingTemplate) != "# Morning" {
					t.Fatalf("acme RoutineWorkflow = %+v, %v", got, err)
				}
				if _, err := store.RoutineWorkflows().Get(globexCtx, acmeRoutineID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get acme routine err = %v, want ErrNotFound", err)
				}
				if err := store.RoutineWorkflows().UpdateWorkflow(globexCtx, acmeRoutineID, portprodcap.WorkflowModeSingle, nil); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex UpdateWorkflow acme routine err = %v, want ErrNotFound", err)
				}
			})

			// 2. routine_steps
			t.Run("02_routine_steps", func(t *testing.T) {
				if _, err := store.RoutineSteps().Get(noAcctCtx, acmeStepID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				step := RoutineStep{
					ID:           acmeStepID,
					RoutineID:    acmeRoutineID,
					StepKey:      "fetch_calendar",
					Title:        "Fetch Calendar",
					StepOrder:    1,
					DependsOn:    JSONText(`[]`),
					ToolOrPrompt: JSONText(`{"tool":"calendar.list"}`),
					TimeoutSec:   30,
					RetryPolicy:  JSONText(`{"max":2}`),
					OnFailure:    string(portprodcap.StepFailureContinue),
					CreatedAt:    now,
				}
				if err := store.RoutineSteps().Put(acmeCtx, step); err != nil {
					t.Fatalf("acme Put routine_step: %v", err)
				}
				if _, err := store.RoutineSteps().Get(globexCtx, acmeStepID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get routine_step err = %v, want ErrNotFound", err)
				}
				if err := store.RoutineSteps().Delete(globexCtx, acmeStepID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete routine_step err = %v, want ErrNotFound", err)
				}
				// Cross-tenant FK linking to acmeRoutineID must be refused with ErrNotFound.
				badFK := step
				badFK.ID = NewULID()
				if err := store.RoutineSteps().Put(globexCtx, badFK); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Put step on acme routine err = %v, want ErrNotFound", err)
				}
				// Cross-tenant PK collision on globex's own routine must return ErrConflict.
				collide := step
				collide.RoutineID = globexRoutineID
				if err := store.RoutineSteps().Put(globexCtx, collide); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("globex PK collision routine_step err = %v, want ErrConflict", err)
				}
			})

			// 3. routine_step_runs
			t.Run("03_routine_step_runs", func(t *testing.T) {
				runID := "01J0SRN0000000000000000001"
				if _, err := store.RoutineStepRuns().Get(noAcctCtx, runID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				sr := RoutineStepRun{
					ID:            runID,
					FireID:        "fire-acme-1",
					RoutineID:     acmeRoutineID,
					StepID:        acmeStepID,
					Status:        string(portprodcap.StepRunDone),
					Attempt:       1,
					OutputSummary: strPtr("ok"),
					StartedAt:     &now,
					FinishedAt:    &now,
				}
				if err := store.RoutineStepRuns().Put(acmeCtx, sr); err != nil {
					t.Fatalf("acme Put routine_step_run: %v", err)
				}
				if _, err := store.RoutineStepRuns().Get(globexCtx, runID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get routine_step_run err = %v, want ErrNotFound", err)
				}
				if err := store.RoutineStepRuns().Delete(globexCtx, runID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete routine_step_run err = %v, want ErrNotFound", err)
				}
				list, err := store.RoutineStepRuns().ListByFire(globexCtx, "fire-acme-1")
				if err != nil || len(list) != 0 {
					t.Fatalf("globex ListByFire = %d, %v; want 0", len(list), err)
				}
				// Cross-tenant FK linking to acmeStepID refused with ErrNotFound.
				badFK := sr
				badFK.ID = NewULID()
				if err := store.RoutineStepRuns().Put(globexCtx, badFK); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Put step_run on acme step err = %v, want ErrNotFound", err)
				}
			})

			// 4. research_bundles
			t.Run("04_research_bundles", func(t *testing.T) {
				if _, err := store.ResearchBundles().Get(noAcctCtx, acmeBundleID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				b := ResearchBundle{
					ID:             acmeBundleID,
					BotID:          acmeBotID,
					Title:          "Q4 Competitive Landscape",
					Query:          "Compare enterprise agent platforms",
					Status:         string(portprodcap.ResearchStatusDone),
					SubQuestions:   JSONText(`["Pricing","Security"]`),
					Contradictions: JSONText(`[]`),
					ArtifactFormat: string(portprodcap.ArtifactFormatMD),
					StorageTier:    string(portprodcap.StorageTierCloud),
					CreatedAt:      now,
					UpdatedAt:      now,
				}
				if err := store.ResearchBundles().Put(acmeCtx, b); err != nil {
					t.Fatalf("acme Put research_bundle: %v", err)
				}
				if _, err := store.ResearchBundles().Get(globexCtx, acmeBundleID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get research_bundle err = %v, want ErrNotFound", err)
				}
				if err := store.ResearchBundles().Delete(globexCtx, acmeBundleID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete research_bundle err = %v, want ErrNotFound", err)
				}
				if err := store.ResearchBundles().Put(globexCtx, b); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("globex PK collision research_bundle err = %v, want ErrConflict", err)
				}
			})

			// 5. gatherer_sources
			t.Run("05_gatherer_sources", func(t *testing.T) {
				if _, err := store.GathererSources().Get(noAcctCtx, acmeSourceID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				src := GathererSource{
					ID:         acmeSourceID,
					BundleID:   acmeBundleID,
					SourceKind: string(portprodcap.SourceKindWeb),
					URI:        "https://docs.example.test/report",
					Title:      strPtr("Analyst Report"),
					Tainted:    true,
					FetchedAt:  now,
				}
				if err := store.GathererSources().Put(acmeCtx, src); err != nil {
					t.Fatalf("acme Put gatherer_source: %v", err)
				}
				if _, err := store.GathererSources().Get(globexCtx, acmeSourceID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get gatherer_source err = %v, want ErrNotFound", err)
				}
				if err := store.GathererSources().Delete(globexCtx, acmeSourceID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete gatherer_source err = %v, want ErrNotFound", err)
				}
				badFK := src
				badFK.ID = NewULID()
				if err := store.GathererSources().Put(globexCtx, badFK); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Put source on acme bundle err = %v, want ErrNotFound", err)
				}
			})

			// 6. gatherer_notes
			t.Run("06_gatherer_notes", func(t *testing.T) {
				noteID := "01J0NOT0000000000000000001"
				if _, err := store.GathererNotes().Get(noAcctCtx, noteID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				note := GathererNote{
					ID:             noteID,
					BundleID:       acmeBundleID,
					SourceID:       strPtr(acmeSourceID),
					SubQuestionIdx: 0,
					Claim:          "Tenant isolation enforced at DB layer",
					Excerpt:        "RLS enabled on all tenant tables",
					Confidence:     string(portprodcap.NoteConfidenceHigh),
					CreatedAt:      now,
				}
				if err := store.GathererNotes().Put(acmeCtx, note); err != nil {
					t.Fatalf("acme Put gatherer_note: %v", err)
				}
				if _, err := store.GathererNotes().Get(globexCtx, noteID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get gatherer_note err = %v, want ErrNotFound", err)
				}
				if err := store.GathererNotes().Delete(globexCtx, noteID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete gatherer_note err = %v, want ErrNotFound", err)
				}
				badFK := note
				badFK.ID = NewULID()
				if err := store.GathererNotes().Put(globexCtx, badFK); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Put note on acme bundle err = %v, want ErrNotFound", err)
				}
			})

			// 7. mfa_site_policies
			t.Run("07_mfa_site_policies", func(t *testing.T) {
				polID := "01J0MFA0000000000000000001"
				if _, err := store.MFASitePolicies().Get(noAcctCtx, polID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				pol := MFASitePolicy{
					ID:                     polID,
					Domain:                 "github.com",
					PreferLocalHostProfile: false,
					VaultTOTPSecretID:      strPtr("01J0CRD0000000000000000001"),
					AllowMailOTPMatch:      false,
					AllowSMSOTPMatch:       false,
					OTPSenderAllowlist:     JSONText(`["noreply@github.com"]`),
					OTPWindowSec:           120,
					MaxAttempts:            3,
					UpdatedAt:              now,
				}
				if err := store.MFASitePolicies().Put(acmeCtx, pol); err != nil {
					t.Fatalf("acme Put mfa_site_policy: %v", err)
				}
				if _, err := store.MFASitePolicies().Get(globexCtx, polID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get mfa_site_policy err = %v, want ErrNotFound", err)
				}
				if _, err := store.MFASitePolicies().LookupByDomain(globexCtx, globexBotID, "github.com"); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex LookupByDomain mfa err = %v, want ErrNotFound", err)
				}
				if err := store.MFASitePolicies().Delete(globexCtx, polID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete mfa_site_policy err = %v, want ErrNotFound", err)
				}
				if err := store.MFASitePolicies().Put(globexCtx, pol); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("globex PK collision mfa_site_policy err = %v, want ErrConflict", err)
				}
			})

			// 8. storage_policies
			t.Run("08_storage_policies", func(t *testing.T) {
				spID := "01J0STP0000000000000000010"
				if _, err := store.StoragePolicies().Get(noAcctCtx, spID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				sp := StoragePolicy{
					ID:                  spID,
					DeviceID:            acmeDeviceID,
					DefaultTier:         string(portprodcap.StorageTierCloud),
					CacheCapBytes:       2 * 1024 * 1024 * 1024,
					EvictionPolicy:      "lru_unpinned",
					ProtectAuthProfiles: true,
					UpdatedAt:           now,
				}
				if err := store.StoragePolicies().Put(acmeCtx, sp); err != nil {
					t.Fatalf("acme Put storage_policy: %v", err)
				}
				if _, err := store.StoragePolicies().Get(globexCtx, spID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get storage_policy err = %v, want ErrNotFound", err)
				}
				if _, err := store.StoragePolicies().GetByDevice(globexCtx, acmeDeviceID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex GetByDevice storage_policy err = %v, want ErrNotFound", err)
				}
				if err := store.StoragePolicies().Delete(globexCtx, spID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete storage_policy err = %v, want ErrNotFound", err)
				}
				if err := store.StoragePolicies().Put(globexCtx, sp); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("globex PK collision storage_policy err = %v, want ErrConflict", err)
				}
			})

			// 9. storage_object_tiers
			t.Run("09_storage_object_tiers", func(t *testing.T) {
				sotID := "01J0SOT0000000000000000001"
				if _, err := store.StorageObjectTiers().Get(noAcctCtx, sotID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				sot := StorageObjectTier{
					ID:             sotID,
					DeviceID:       acmeDeviceID,
					BlobSHA:        "sha256:acme-artifact-1",
					Category:       string(portprodcap.CategoryArtifacts),
					Tier:           string(portprodcap.StorageTierLocalCache),
					SizeBytes:      4096,
					Pinned:         false,
					CloudSynced:    true,
					LastAccessedAt: now,
				}
				if err := store.StorageObjectTiers().Put(acmeCtx, sot); err != nil {
					t.Fatalf("acme Put storage_object_tier: %v", err)
				}
				if _, err := store.StorageObjectTiers().Get(globexCtx, sotID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get storage_object_tier err = %v, want ErrNotFound", err)
				}
				if err := store.StorageObjectTiers().SetPinned(globexCtx, acmeDeviceID, "sha256:acme-artifact-1", true); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex SetPinned err = %v, want ErrNotFound", err)
				}
				if err := store.StorageObjectTiers().Delete(globexCtx, sotID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete storage_object_tier err = %v, want ErrNotFound", err)
				}
				if err := store.StorageObjectTiers().Put(globexCtx, sot); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("globex PK collision storage_object_tier err = %v, want ErrConflict", err)
				}
			})

			// 10. integration_domain_policies
			t.Run("10_integration_domain_policies", func(t *testing.T) {
				idpID := "01J0IDP0000000000000000001"
				if _, err := store.IntegrationDomainPolicies().Get(noAcctCtx, idpID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				idp := IntegrationDomainPolicy{
					ID:                 idpID,
					Domain:             "linear.app",
					RoutingMode:        string(portprodcap.RoutingModeDigitalPreferred),
					DeniedConnectors:   JSONText(`[]`),
					ApprovedConnectors: JSONText(`["top20-linear"]`),
					Reason:             strPtr("Official MCP"),
					UpdatedBy:          "owner@acme.test",
					UpdatedAt:          now,
				}
				if err := store.IntegrationDomainPolicies().Put(acmeCtx, idp); err != nil {
					t.Fatalf("acme Put integration_domain_policy: %v", err)
				}
				if _, err := store.IntegrationDomainPolicies().Get(globexCtx, idpID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get integration_domain_policy err = %v, want ErrNotFound", err)
				}
				if _, err := store.IntegrationDomainPolicies().LookupByDomain(globexCtx, globexBotID, "linear.app"); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex LookupByDomain integration err = %v, want ErrNotFound", err)
				}
				if err := store.IntegrationDomainPolicies().Delete(globexCtx, idpID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete integration_domain_policy err = %v, want ErrNotFound", err)
				}
				if err := store.IntegrationDomainPolicies().Put(globexCtx, idp); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("globex PK collision integration_domain_policy err = %v, want ErrConflict", err)
				}
			})

			// 11. discovered_integrations
			t.Run("11_discovered_integrations", func(t *testing.T) {
				diID := "01J0DSC0000000000000000001"
				if _, err := store.DiscoveredIntegrations().Get(noAcctCtx, diID); !errors.Is(err, ports.ErrMissingAccount) {
					t.Fatalf("missing account err = %v", err)
				}
				di := DiscoveredIntegration{
					ID:             diID,
					Domain:         "linear.app",
					Protocol:       string(portprodcap.ProtocolWellKnownMCP),
					EndpointURL:    "https://mcp.linear.app/mcp",
					OriginVerified: true,
					DNSSECValid:    boolPtr(true),
					TrustTier:      string(portprodcap.TrustTierVerifiedVendor),
					Status:         string(portprodcap.DiscoveryStatusDiscovered),
					Metadata:       JSONText(`{"version":"2026-06"}`),
					DiscoveredAt:   now,
					ExpiresAt:      now.Add(1 * time.Hour),
				}
				if err := store.DiscoveredIntegrations().Put(acmeCtx, di); err != nil {
					t.Fatalf("acme Put discovered_integration: %v", err)
				}
				if _, err := store.DiscoveredIntegrations().Get(globexCtx, diID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Get discovered_integration err = %v, want ErrNotFound", err)
				}
				list, err := store.DiscoveredIntegrations().ListByDomain(globexCtx, "linear.app", now)
				if err != nil || len(list) != 0 {
					t.Fatalf("globex ListByDomain = %d, %v; want 0", len(list), err)
				}
				if err := store.DiscoveredIntegrations().Delete(globexCtx, diID); !errors.Is(err, ports.ErrNotFound) {
					t.Fatalf("globex Delete discovered_integration err = %v, want ErrNotFound", err)
				}
				if err := store.DiscoveredIntegrations().Put(globexCtx, di); !errors.Is(err, ports.ErrConflict) {
					t.Fatalf("globex PK collision discovered_integration err = %v, want ErrConflict", err)
				}
			})
		})
	}
}

// TestAC3_PortsConformanceOnBothDialects verifies AC-3 on SQLite (and Postgres
// when built with -tags=db) by running pkg/ports/core/conformance.RunRepoSuite
// on all 10 new tenant repos and pkg/ports/prodcap/conformance.RunVersionPolicyStoreSuite
// on ClientVersionPolicyRepo.
func TestAC3_PortsConformanceOnBothDialects(t *testing.T) {
	now := time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

	for _, be := range activeBackends(t) {
		t.Run(be.name, func(t *testing.T) {
			t.Run("ClientVersionPolicyRepo", func(t *testing.T) {
				prodcapconf.RunVersionPolicyStoreSuite(t, func(t *testing.T) portprodcap.VersionPolicyStore {
					return be.open(t).ClientVersionPolicies()
				})
			})

			t.Run("RoutineStepRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[RoutineStep] {
					s := be.open(t)
					return coreconf.RepoFixture[RoutineStep]{
						Repo:         s.RoutineSteps(),
						Tx:           s,
						TenantScoped: false, // Tenant isolation + cross-tenant FK guard verified in TestAC2.
						FilterKey:    "title",
						NewItem: func(id, label string) RoutineStep {
							return RoutineStep{
								ID:           id,
								RoutineID:    acmeRoutineID,
								StepKey:      "key-" + id,
								Title:        label,
								StepOrder:    1,
								DependsOn:    JSONText(`[]`),
								ToolOrPrompt: JSONText(`{}`),
								TimeoutSec:   30,
								RetryPolicy:  JSONText(`{}`),
								OnFailure:    string(portprodcap.StepFailureContinue),
								CreatedAt:    now,
							}
						},
						IDOf:    func(v RoutineStep) string { return v.ID },
						LabelOf: func(v RoutineStep) string { return v.Title },
					}
				})
			})

			t.Run("RoutineStepRunRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[RoutineStepRun] {
					s := be.open(t)
					acmeCtx := ports.WithAccount(context.Background(), coreconf.AcmeAccountID)
					if err := s.RoutineSteps().Put(acmeCtx, RoutineStep{
						ID: acmeStepID, RoutineID: acmeRoutineID, StepKey: "s1", Title: "S1",
						StepOrder: 1, OnFailure: string(portprodcap.StepFailureContinue), CreatedAt: now,
					}); err != nil {
						t.Fatalf("seed step: %v", err)
					}
					return coreconf.RepoFixture[RoutineStepRun]{
						Repo:         s.RoutineStepRuns(),
						Tx:           s,
						TenantScoped: false, // Tenant isolation + cross-tenant FK guard verified in TestAC2.
						FilterKey:    "output_summary",
						NewItem: func(id, label string) RoutineStepRun {
							return RoutineStepRun{
								ID:            id,
								FireID:        "fire-" + id,
								RoutineID:     acmeRoutineID,
								StepID:        acmeStepID,
								Status:        string(portprodcap.StepRunDone),
								Attempt:       1,
								OutputSummary: strPtr(label),
								StartedAt:     &now,
								FinishedAt:    &now,
							}
						},
						IDOf:    func(v RoutineStepRun) string { return v.ID },
						LabelOf: func(v RoutineStepRun) string { return derefStr(v.OutputSummary) },
					}
				})
			})

			t.Run("ResearchBundleRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[ResearchBundle] {
					s := be.open(t)
					return coreconf.RepoFixture[ResearchBundle]{
						Repo:         s.ResearchBundles(),
						Tx:           s,
						TenantScoped: true,
						FilterKey:    "title",
						NewItem: func(id, label string) ResearchBundle {
							return ResearchBundle{
								ID:             id,
								BotID:          acmeBotID,
								Title:          label,
								Query:          "query " + label,
								Status:         string(portprodcap.ResearchStatusGathering),
								SubQuestions:   JSONText(`[]`),
								Contradictions: JSONText(`[]`),
								ArtifactFormat: string(portprodcap.ArtifactFormatMD),
								StorageTier:    string(portprodcap.StorageTierCloud),
								CreatedAt:      now,
								UpdatedAt:      now,
							}
						},
						IDOf:    func(v ResearchBundle) string { return v.ID },
						LabelOf: func(v ResearchBundle) string { return v.Title },
					}
				})
			})

			t.Run("GathererSourceRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[GathererSource] {
					s := be.open(t)
					acmeCtx := ports.WithAccount(context.Background(), coreconf.AcmeAccountID)
					if err := s.ResearchBundles().Put(acmeCtx, ResearchBundle{
						ID: acmeBundleID, BotID: acmeBotID, Title: "B", Query: "Q",
						Status: string(portprodcap.ResearchStatusGathering), ArtifactFormat: "md", StorageTier: "cloud",
					}); err != nil {
						t.Fatalf("seed bundle: %v", err)
					}
					return coreconf.RepoFixture[GathererSource]{
						Repo:         s.GathererSources(),
						Tx:           s,
						TenantScoped: false, // Tenant isolation + cross-tenant FK guard verified in TestAC2.
						FilterKey:    "uri",
						NewItem: func(id, label string) GathererSource {
							return GathererSource{
								ID:         id,
								BundleID:   acmeBundleID,
								SourceKind: string(portprodcap.SourceKindWeb),
								URI:        label,
								Tainted:    true,
								FetchedAt:  now,
							}
						},
						IDOf:    func(v GathererSource) string { return v.ID },
						LabelOf: func(v GathererSource) string { return v.URI },
					}
				})
			})

			t.Run("GathererNoteRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[GathererNote] {
					s := be.open(t)
					acmeCtx := ports.WithAccount(context.Background(), coreconf.AcmeAccountID)
					if err := s.ResearchBundles().Put(acmeCtx, ResearchBundle{
						ID: acmeBundleID, BotID: acmeBotID, Title: "B", Query: "Q",
						Status: string(portprodcap.ResearchStatusGathering), ArtifactFormat: "md", StorageTier: "cloud",
					}); err != nil {
						t.Fatalf("seed bundle: %v", err)
					}
					return coreconf.RepoFixture[GathererNote]{
						Repo:         s.GathererNotes(),
						Tx:           s,
						TenantScoped: false, // Tenant isolation + cross-tenant FK guard verified in TestAC2.
						FilterKey:    "claim",
						NewItem: func(id, label string) GathererNote {
							return GathererNote{
								ID:             id,
								BundleID:       acmeBundleID,
								SubQuestionIdx: 0,
								Claim:          label,
								Excerpt:        "excerpt",
								Confidence:     string(portprodcap.NoteConfidenceHigh),
								CreatedAt:      now,
							}
						},
						IDOf:    func(v GathererNote) string { return v.ID },
						LabelOf: func(v GathererNote) string { return v.Claim },
					}
				})
			})

			t.Run("MFASitePolicyRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[MFASitePolicy] {
					s := be.open(t)
					return coreconf.RepoFixture[MFASitePolicy]{
						Repo:         s.MFASitePolicies(),
						Tx:           s,
						TenantScoped: true,
						FilterKey:    "bot_id",
						NewItem: func(id, label string) MFASitePolicy {
							return MFASitePolicy{
								ID:                     id,
								BotID:                  strPtr(label),
								Domain:                 strings.ToLower(id) + ".mfa.test",
								PreferLocalHostProfile: true,
								OTPSenderAllowlist:     JSONText(`[]`),
								OTPWindowSec:           120,
								MaxAttempts:            3,
								UpdatedAt:              now,
							}
						},
						IDOf:    func(v MFASitePolicy) string { return v.ID },
						LabelOf: func(v MFASitePolicy) string { return derefStr(v.BotID) },
					}
				})
			})

			t.Run("StoragePolicyRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[StoragePolicy] {
					s := be.open(t)
					return coreconf.RepoFixture[StoragePolicy]{
						Repo:         s.StoragePolicies(),
						Tx:           s,
						TenantScoped: true,
						FilterKey:    "eviction_policy",
						NewItem: func(id, label string) StoragePolicy {
							return StoragePolicy{
								ID:                  id,
								DeviceID:            id, // 26-char unique per item within account
								DefaultTier:         string(portprodcap.StorageTierCloud),
								CacheCapBytes:       1024 * 1024,
								EvictionPolicy:      label,
								ProtectAuthProfiles: true,
								UpdatedAt:           now,
							}
						},
						IDOf:    func(v StoragePolicy) string { return v.ID },
						LabelOf: func(v StoragePolicy) string { return v.EvictionPolicy },
					}
				})
			})

			t.Run("StorageObjectTierRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[StorageObjectTier] {
					s := be.open(t)
					return coreconf.RepoFixture[StorageObjectTier]{
						Repo:         s.StorageObjectTiers(),
						Tx:           s,
						TenantScoped: true,
						FilterKey:    "blob_sha",
						NewItem: func(id, label string) StorageObjectTier {
							return StorageObjectTier{
								ID:             id,
								DeviceID:       id, // unique per item so multiple items can share blob_sha label
								BlobSHA:        label,
								Category:       string(portprodcap.CategoryArtifacts),
								Tier:           string(portprodcap.StorageTierLocalCache),
								SizeBytes:      256,
								CloudSynced:    true,
								LastAccessedAt: now,
							}
						},
						IDOf:    func(v StorageObjectTier) string { return v.ID },
						LabelOf: func(v StorageObjectTier) string { return v.BlobSHA },
					}
				})
			})

			t.Run("IntegrationDomainPolicyRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[IntegrationDomainPolicy] {
					s := be.open(t)
					return coreconf.RepoFixture[IntegrationDomainPolicy]{
						Repo:         s.IntegrationDomainPolicies(),
						Tx:           s,
						TenantScoped: true,
						FilterKey:    "reason",
						NewItem: func(id, label string) IntegrationDomainPolicy {
							return IntegrationDomainPolicy{
								ID:                 id,
								Domain:             strings.ToLower(id) + ".example.test",
								RoutingMode:        string(portprodcap.RoutingModeDigitalPreferred),
								DeniedConnectors:   JSONText(`[]`),
								ApprovedConnectors: JSONText(`[]`),
								Reason:             strPtr(label),
								UpdatedBy:          "owner@acme.test",
								UpdatedAt:          now,
							}
						},
						IDOf:    func(v IntegrationDomainPolicy) string { return v.ID },
						LabelOf: func(v IntegrationDomainPolicy) string { return derefStr(v.Reason) },
					}
				})
			})

			t.Run("DiscoveredIntegrationRepo", func(t *testing.T) {
				coreconf.RunRepoSuite(t, func(t *testing.T) coreconf.RepoFixture[DiscoveredIntegration] {
					s := be.open(t)
					return coreconf.RepoFixture[DiscoveredIntegration]{
						Repo:         s.DiscoveredIntegrations(),
						Tx:           s,
						TenantScoped: true,
						FilterKey:    "endpoint_url",
						NewItem: func(id, label string) DiscoveredIntegration {
							return DiscoveredIntegration{
								ID:             id,
								Domain:         "linear.app",
								Protocol:       string(portprodcap.ProtocolWellKnownMCP),
								EndpointURL:    label,
								OriginVerified: true,
								TrustTier:      string(portprodcap.TrustTierVerifiedVendor),
								Status:         string(portprodcap.DiscoveryStatusDiscovered),
								Metadata:       JSONText(`{}`),
								DiscoveredAt:   now,
								ExpiresAt:      now.Add(time.Hour),
							}
						},
						IDOf:    func(v DiscoveredIntegration) string { return v.ID },
						LabelOf: func(v DiscoveredIntegration) string { return v.EndpointURL },
					}
				})
			})
		})
	}
}

// TestAC4_TransactionsGlobalTablesWiringAndZeroSecretLogging verifies domain
// queries, global tables, transaction savepoints, WireCloud redaction, and zero
// secret leakage in structured logs.
func TestAC4_TransactionsGlobalTablesWiringAndZeroSecretLogging(t *testing.T) {
	now := time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)

	for _, be := range activeBackends(t) {
		t.Run(be.name, func(t *testing.T) {
			var logBuf bytes.Buffer
			logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
			store := be.open(t, WithLogger(logger))
			acmeCtx := ports.WithAccount(context.Background(), coreconf.AcmeAccountID)

			// 1. Global KnownConnectorDirectory wildcard & exact domain matching.
			if err := store.KnownConnectorDirectory().Put(acmeCtx, KnownConnectorEntry{
				ID:            "top20-linear",
				DomainPattern: "*.linear.app",
				VendorName:    "Linear",
				ConnectorKind: string(portprodcap.ConnectorKindTop20),
				EndpointURL:   "https://mcp.linear.app/mcp",
				Transport:     string(portprodcap.TransportStreamableHTTP),
				AuthMethod:    string(portprodcap.AuthMethodOAuth21),
				TrustTier:     string(portprodcap.TrustTierVerifiedVendor),
				Capabilities:  JSONText(`["issues","projects"]`),
				Signature:     "ed25519:sig-test",
				UpdatedAt:     now,
			}); err != nil {
				t.Fatalf("Put known_connector_directory: %v", err)
			}
			matches, err := store.KnownConnectorDirectory().FindByDomain(acmeCtx, "team.linear.app")
			if err != nil || len(matches) != 1 || matches[0].ID != "top20-linear" {
				t.Fatalf("FindByDomain(team.linear.app) = %+v, %v", matches, err)
			}

			// 2. Bot-specific override precedence for MFASitePolicy & IntegrationDomainPolicy.
			acctMFA := MFASitePolicy{
				ID: NewULID(), Domain: "github.com", PreferLocalHostProfile: true,
				OTPWindowSec: 120, MaxAttempts: 3, UpdatedAt: now,
			}
			botMFA := MFASitePolicy{
				ID: NewULID(), BotID: strPtr(acmeBotID), Domain: "github.com",
				PreferLocalHostProfile: false, VaultTOTPSecretID: strPtr("01J0SEC0000000000000000099"),
				OTPWindowSec: 90, MaxAttempts: 2, UpdatedAt: now,
			}
			if err := store.MFASitePolicies().Put(acmeCtx, acctMFA); err != nil {
				t.Fatalf("Put acct MFA: %v", err)
			}
			if err := store.MFASitePolicies().Put(acmeCtx, botMFA); err != nil {
				t.Fatalf("Put bot MFA: %v", err)
			}
			gotBot, err := store.MFASitePolicies().LookupByDomain(acmeCtx, acmeBotID, "github.com")
			if err != nil || gotBot.ID != botMFA.ID {
				t.Fatalf("LookupByDomain(acmeBotID) = %+v, %v; want bot override", gotBot, err)
			}
			gotFallback, err := store.MFASitePolicies().LookupByDomain(acmeCtx, acmeBot2ID, "github.com")
			if err != nil || gotFallback.ID != acctMFA.ID {
				t.Fatalf("LookupByDomain(acmeBot2ID) = %+v, %v; want account fallback", gotFallback, err)
			}

			// 3. StorageObjectTierRepo LRU EvictionCandidates excludes pinned & unsynced.
			for _, obj := range []StorageObjectTier{
				{ID: NewULID(), DeviceID: acmeDeviceID, BlobSHA: "sha256:old", Category: "artifacts", Tier: "local_cache", SizeBytes: 100, Pinned: false, CloudSynced: true, LastAccessedAt: now.Add(-3 * time.Hour)},
				{ID: NewULID(), DeviceID: acmeDeviceID, BlobSHA: "sha256:pinned", Category: "recordings", Tier: "local_cache", SizeBytes: 100, Pinned: true, CloudSynced: true, LastAccessedAt: now.Add(-4 * time.Hour)},
				{ID: NewULID(), DeviceID: acmeDeviceID, BlobSHA: "sha256:unsynced", Category: "logs_temp", Tier: "local_cache", SizeBytes: 100, Pinned: false, CloudSynced: false, LastAccessedAt: now.Add(-5 * time.Hour)},
				{ID: NewULID(), DeviceID: acmeDeviceID, BlobSHA: "sha256:new", Category: "browser_cache", Tier: "local_cache", SizeBytes: 100, Pinned: false, CloudSynced: true, LastAccessedAt: now.Add(-1 * time.Hour)},
			} {
				if err := store.StorageObjectTiers().Put(acmeCtx, obj); err != nil {
					t.Fatalf("Put sot: %v", err)
				}
			}
			cands, err := store.StorageObjectTiers().EvictionCandidates(acmeCtx, acmeDeviceID)
			if err != nil || len(cands) != 2 || cands[0].BlobSHA != "sha256:old" || cands[1].BlobSHA != "sha256:new" {
				t.Fatalf("EvictionCandidates = %+v, %v; want [old, new]", cands, err)
			}

			// 4. DiscoveredIntegrationRepo PruneExpired only deletes expired rows in tenant.
			if err := store.DiscoveredIntegrations().Put(acmeCtx, DiscoveredIntegration{
				ID: NewULID(), Domain: "expired.test", Protocol: "dns_txt", EndpointURL: "https://expired.test/mcp",
				OriginVerified: true, TrustTier: "community", Status: "discovered",
				DiscoveredAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(-1 * time.Minute),
			}); err != nil {
				t.Fatalf("Put expired discovery: %v", err)
			}
			pruned, err := store.DiscoveredIntegrations().PruneExpired(acmeCtx, now)
			if err != nil || pruned != 1 {
				t.Fatalf("PruneExpired = %d, %v; want 1", pruned, err)
			}

			// 5. Nested savepoint rollback inside InTx.
			outerID := NewULID()
			innerID := NewULID()
			if err := store.InTx(acmeCtx, func(txCtx context.Context) error {
				if err := store.ResearchBundles().Put(txCtx, ResearchBundle{
					ID: outerID, BotID: acmeBotID, Title: "Outer", Query: "Q",
					Status: "gathering", ArtifactFormat: "md", StorageTier: "cloud",
				}); err != nil {
					return err
				}
				_ = store.InTx(txCtx, func(innerCtx context.Context) error {
					if err := store.ResearchBundles().Put(innerCtx, ResearchBundle{
						ID: innerID, BotID: acmeBotID, Title: "Inner", Query: "Q",
						Status: "gathering", ArtifactFormat: "md", StorageTier: "cloud",
					}); err != nil {
						return err
					}
					return errors.New("rollback inner savepoint")
				})
				return nil
			}); err != nil {
				t.Fatalf("outer InTx: %v", err)
			}
			if _, err := store.ResearchBundles().Get(acmeCtx, outerID); err != nil {
				t.Fatalf("outer row should survive inner savepoint rollback: %v", err)
			}
			if _, err := store.ResearchBundles().Get(acmeCtx, innerID); !errors.Is(err, ports.ErrNotFound) {
				t.Fatalf("inner row should be rolled back: err=%v", err)
			}

			// 6. Zero secret leakage in logs & LogValuer redaction.
			const secretVal = "01J0SEC0000000000000000099"
			const secretExcerpt = "TOP-SECRET-UNTRUSTED-EXCERPT-VALUE"
			logger.Info("inspect", "mfa", botMFA, "note", GathererNote{
				ID: NewULID(), AccountID: coreconf.AcmeAccountID, BundleID: acmeBundleID,
				Claim: "c", Excerpt: secretExcerpt, Confidence: "high",
			})
			logged := logBuf.String()
			for _, forbidden := range []string{secretVal, secretExcerpt} {
				if strings.Contains(logged, forbidden) {
					t.Fatalf("structured log leaked %q: %s", forbidden, logged)
				}
			}
		})
	}

	// 7. DSN / password never echoed on Open failure or WireCloud readiness error.
	t.Run("dsn_secret_redaction_on_open_and_wirecloud", func(t *testing.T) {
		const secretPassword = "SuperSecretPgPassword999"
		badDSN := "postgres://hugo:" + secretPassword + "@127.0.0.1:1/hugo?sslmode=disable&connect_timeout=1"
		_, err := Open(context.Background(), DialectPostgres, badDSN)
		if err == nil {
			t.Fatal("expected Open to fail against closed port")
		}
		if strings.Contains(err.Error(), secretPassword) {
			t.Fatalf("Open error leaked password: %v", err)
		}

		var buf bytes.Buffer
		a, err := app.New(context.Background(), app.Config{
			Role:        app.RoleAPI,
			ServiceName: "hugo-cloud-api",
			Env:         "local",
			ListenAddr:  "127.0.0.1:0",
		})
		if err != nil {
			t.Fatalf("app.New: %v", err)
		}
		defer func() { _ = a.Close(context.Background()) }()
		a.Config.DatabaseURL = badDSN
		a.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
		WireCloud(a)
		if strings.Contains(buf.String(), secretPassword) {
			t.Fatalf("WireCloud log leaked password: %s", buf.String())
		}
	})
}
