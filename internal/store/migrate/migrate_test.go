package migrate

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/hugo-ai/hugo/db"
	"github.com/hugo-ai/hugo/internal/buildinfo"
)

var expectedCloudMigrations = []struct {
	version int64
	name    string
}{
	{1, "0001_core.sql"},
	{2, "0002_devices_sync.sql"},
	{3, "0003_bots.sql"},
	{4, "0004_approvals_audit.sql"},
	{5, "0005_routines.sql"},
	{6, "0006_mcp_skills_plugins.sql"},
	{7, "0007_computers_plans.sql"},
	{8, "0008_billing.sql"},
	{9, "0009_capabilities.sql"},
	{10, "0010_browser_backends.sql"},
	{13, "0013_product_capabilities.sql"},
	{16, "0016_model_profiles_and_selection_policy.sql"},
	{17, "0017_usage_metering_tags.sql"},
	{18, "0018_auth_web_loopback.sql"},
	{19, "0019_token_policies_and_reauth.sql"},
	{20, "0020_google_jit_oidc.sql"},
	{21, "0021_user_profiles.sql"},
	{22, "0022_universal_notifications.sql"},
	{23, "0023_platform_admin.sql"},
	{24, "0024_prompt_registry.sql"},
	{25, "0025_task_transfer_attachments.sql"},
	{26, "0026_kv_calendar.sql"},
	{27, "0027_agent_addressing_peer_dm.sql"},
	{28, "0028_message_boards.sql"},
	{29, "0029_user_password_credentials.sql"},
	{30, "0030_three_tier_inference_byok.sql"},
	{31, "0031_platform_admin_governance.sql"},
	{32, "0032_fleet_budgets_limits_sso_prompts.sql"},
	{33, "0033_team_permissions_governance.sql"},
	{34, "0034_jev_routing_profiles_dip_billing.sql"},
	{35, "0035_cr049_invites_onboarding_profile.sql"},
}

var expectedBotMigrations = []struct {
	version int64
	name    string
}{
	{1, "0001_bot.sql"},
	{2, "0002_capabilities.sql"},
	{3, "0003_browser_backends.sql"},
	{5, "0005_product_capabilities.sql"},
	{6, "0006_local_model_profiles.sql"},
	{7, "0007_local_usage_tags.sql"},
	{8, "0008_prompt_registry.sql"},
	{9, "0009_task_transfer_attachments.sql"},
	{10, "0010_kv_calendar.sql"},
	{11, "0011_agent_addressing_peer_dm.sql"},
	{12, "0012_message_boards.sql"},
	{13, "0013_device_attribution.sql"},
}

var expectedBotTables = []string{
	"devices",
	"commands",
	"bots",
	"bot_grants",
	"channels",
	"channel_members",
	"conversations",
	"messages",
	"runs",
	"tool_calls",
	"assignments",
	"memory_files",
	"memory_journal",
	"approvals",
	"policy_rules",
	"audit_events",
	"routines",
	"routine_triggers",
	"routine_runs",
	"routine_items",
	"mcp_servers",
	"skills",
	"skill_revisions",
	"teach_recordings",
	"plugins_installed",
	"computers",
	"sign_in_requests",
	"skill_files",
	"skill_script_approvals",
	"knowledge_entries",
	"knowledge_revisions",
	"browser_backends",
	"browser_routing_policies",
	"browser_routing_rules",
	"browser_sessions",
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
	"model_profiles",
	"account_model_policies",
	"model_selection_receipts",
	"local_usage_events",
	"prompt_overrides",
	"prompt_renders",
	"run_transfers",
	"task_attachments",
	"kv_entries",
	"calendar_events",
	"calendar_reminders",
	"conversation_participants",
	"peer_requests",
	"peer_grants",
	"board_topics",
	"board_posts",
	"peer_guard_ledger",
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root := filepath.Clean(filepath.Join(wd, "..", "..", ".."))
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("expected go.mod at repo root %s: %v", root, err)
	}
	return root
}

func buildCloudBinary(t *testing.T, ldflags string) string {
	t.Helper()
	root := repoRoot(t)
	goBin := os.Getenv("GO")
	if goBin == "" {
		goBin = "go"
	}
	binPath := filepath.Join(t.TempDir(), "hugo-cloud")
	args := []string{"build", "-trimpath"}
	if ldflags != "" {
		args = append(args, "-ldflags", ldflags)
	}
	args = append(args, "-o", binPath, "./cmd/hugo-cloud")
	cmd := exec.Command(goBin, args...)
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build cmd/hugo-cloud failed: %v\n%s", err, out)
	}
	return binPath
}

// openTempPostgresDB connects to TEST_DATABASE_URL (or default local Compose
// Postgres on 127.0.0.1:5432 if reachable), creates an isolated temporary
// database for the test, and drops it on cleanup. Returns ("", false) when no
// Postgres instance is reachable so unit tests pass on a clean checkout without
// Docker.
func openTempPostgresDB(t *testing.T) (string, bool) {
	t.Helper()
	baseDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	explicit := baseDSN != ""
	if baseDSN == "" {
		baseDSN = "postgres://hugo:hugo@127.0.0.1:5432/hugo?sslmode=disable"
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	adminDB, err := sql.Open("pgx", baseDSN)
	if err != nil {
		if explicit {
			t.Fatalf("open TEST_DATABASE_URL (%s): %v", RedactDSN(baseDSN), err)
		}
		return "", false
	}
	if err := adminDB.PingContext(ctx); err != nil {
		_ = adminDB.Close()
		if explicit {
			t.Fatalf("ping TEST_DATABASE_URL (%s): %v", RedactDSN(baseDSN), err)
		}
		return "", false
	}

	var randBytes [4]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		_ = adminDB.Close()
		t.Fatalf("rand.Read: %v", err)
	}
	dbName := "hugo_migtest_" + hex.EncodeToString(randBytes[:])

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

func TestAC1_MigrateUpFromEmptyAndIdempotentRerun(t *testing.T) {
	ctx := context.Background()

	t.Run("bot_sqlite_from_empty_and_idempotent_rerun", func(t *testing.T) {
		dbFile := filepath.Join(t.TempDir(), "hugo-bot.db")
		runner, err := OpenBot(ctx, dbFile)
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		defer runner.Close()

		wantBotTarget := runner.TargetVersion()
		wantBotCount := len(runner.provider.ListSources())
		first, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if len(first.Applied) != wantBotCount || wantBotCount < len(expectedBotMigrations) {
			t.Fatalf("first Up applied %d migrations, want %d (>= %d)", len(first.Applied), wantBotCount, len(expectedBotMigrations))
		}
		appliedNames := make(map[string]int64, len(first.Applied))
		for _, m := range first.Applied {
			appliedNames[m.Name] = m.Version
		}
		for _, want := range expectedBotMigrations {
			if v, ok := appliedNames[want.name]; !ok || v != want.version {
				t.Errorf("first Up missing expected bot migration (%d, %q): applied=%+v", want.version, want.name, first.Applied)
			}
		}
		if first.CurrentVersion != wantBotTarget || first.TargetVersion != wantBotTarget || wantBotTarget < 5 || first.Pending != 0 {
			t.Errorf("first Up versions = current:%d target:%d pending:%d, want %d/%d/0 (>=5)",
				first.CurrentVersion, first.TargetVersion, first.Pending, wantBotTarget, wantBotTarget)
		}

		// Verify all 35 "B" (tenant + bot) tables exist in SQLite.
		rows, err := runner.sqlDB.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type = 'table'")
		if err != nil {
			t.Fatalf("query sqlite_master: %v", err)
		}
		defer rows.Close()
		found := make(map[string]bool)
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				t.Fatalf("scan table name: %v", err)
			}
			found[name] = true
		}
		for _, wantTable := range expectedBotTables {
			if !found[wantTable] {
				t.Errorf("bot SQLite schema missing table %q", wantTable)
			}
		}

		// Exercise foreign keys and quoted column names ("then", "before", "after").
		now := time.Now().UTC().Format(time.RFC3339)
		if _, err := runner.sqlDB.ExecContext(ctx,
			`INSERT INTO bots (id, account_id, name, instructions, models, placement, approval_mode, memory_on, version, created_at)
			 VALUES ('01J00000000000000000000001', '01J0000000000000000000000A', 'atlas', 'be helpful', '["claude"]', 'local', 'ask', 1, 1, ?)`,
			now,
		); err != nil {
			t.Fatalf("insert bot row: %v", err)
		}
		if _, err := runner.sqlDB.ExecContext(ctx,
			`INSERT INTO policy_rules (id, account_id, scope, rule_id, when_cel, "then", granted_on_kind_card, version)
			 VALUES ('01J00000000000000000000002', '01J0000000000000000000000A', 'account', 'r1', 'true', 'allow', 0, 1)`,
		); err != nil {
			t.Fatalf("insert policy_rules row: %v", err)
		}

		// Second Up must be a safe no-op reporting 0 pending and preserving data.
		second, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(second.Applied) != 0 {
			t.Errorf("second Up applied %d migrations, want 0", len(second.Applied))
		}
		if second.Pending != 0 || second.CurrentVersion != wantBotTarget || second.TargetVersion != wantBotTarget {
			t.Errorf("second Up = current:%d target:%d pending:%d, want %d/%d/0",
				second.CurrentVersion, second.TargetVersion, second.Pending, wantBotTarget, wantBotTarget)
		}

		var botCount int
		if err := runner.sqlDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM bots").Scan(&botCount); err != nil {
			t.Fatalf("count bots after rerun: %v", err)
		}
		if botCount != 1 {
			t.Errorf("bots count after idempotent rerun = %d, want 1", botCount)
		}
	})

	t.Run("multi_migration_sequence_idempotent_rerun", func(t *testing.T) {
		fsys := fstest.MapFS{
			"0001_first.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE t1 (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE t1;\n"),
			},
			"0002_second.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE t2 (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE t2;\n"),
			},
			"0003_third.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE t3 (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE t3;\n"),
			},
		}

		runner, err := OpenBot(ctx, ":memory:", WithFS(fsys))
		if err != nil {
			t.Fatalf("OpenBot(:memory:): %v", err)
		}
		defer runner.Close()

		res1, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("first Up: %v", err)
		}
		if len(res1.Applied) != 3 || res1.Pending != 0 || res1.CurrentVersion != 3 || res1.TargetVersion != 3 {
			t.Fatalf("first Up unexpected: %+v", res1)
		}

		res2, err := runner.Up(ctx)
		if err != nil {
			t.Fatalf("second Up: %v", err)
		}
		if len(res2.Applied) != 0 || res2.Pending != 0 || res2.CurrentVersion != 3 || res2.TargetVersion != 3 {
			t.Fatalf("second Up unexpected: %+v", res2)
		}
	})

	t.Run("cloud_postgres_from_empty_and_idempotent_rerun", func(t *testing.T) {
		dsn, ok := openTempPostgresDB(t)
		if !ok {
			t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres subtest")
		}

		bin := buildCloudBinary(t, "")

		runCmd := func(args ...string) string {
			t.Helper()
			cmd := exec.Command(bin, args...)
			cmd.Env = append(os.Environ(), "DATABASE_URL="+dsn)
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("hugo-cloud %v failed: %v\n%s", args, err, out)
			}
			return string(out)
		}

		cloudEntries, err := fs.ReadDir(db.CloudMigrations(), ".")
		if err != nil {
			t.Fatalf("ReadDir cloud migrations: %v", err)
		}
		wantCloudCount := len(cloudEntries)

		out1 := runCmd("migrate", "up")
		wantSummary := fmt.Sprintf("applied %d migration(s), 0 pending", wantCloudCount)
		if !strings.Contains(out1, wantSummary) {
			t.Errorf("first migrate up output missing expected summary %q:\n%s", wantSummary, out1)
		}
		for _, m := range expectedCloudMigrations {
			if !strings.Contains(out1, m.name) {
				t.Errorf("first migrate up output missing %q:\n%s", m.name, out1)
			}
		}

		out2 := runCmd("migrate", "up")
		if !strings.Contains(out2, "applied 0 migration(s), 0 pending") {
			t.Errorf("second migrate up output should report 0 applied and 0 pending:\n%s", out2)
		}

		// Verify all cloud tables across 0001..0013 + 0017 (and any parallel migrations) exist in Postgres 17.
		pgDB, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("open migrated postgres DB: %v", err)
		}
		defer pgDB.Close()

		var tableCount int
		if err := pgDB.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'",
		).Scan(&tableCount); err != nil {
			t.Fatalf("count public tables: %v", err)
		}
		if tableCount < 83 {
			t.Errorf("public table count = %d, want >= 83", tableCount)
		}

		var hasThenCol bool
		if err := pgDB.QueryRowContext(ctx,
			"SELECT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'policy_rules' AND column_name = 'then')",
		).Scan(&hasThenCol); err != nil {
			t.Fatalf("check policy_rules.then column: %v", err)
		}
		if !hasThenCol {
			t.Errorf("policy_rules missing expected column 'then'")
		}

		cloudRunner, err := NewCloud(pgDB, WithDisableLocking(true))
		if err != nil {
			t.Fatalf("NewCloud: %v", err)
		}
		wantCheck := fmt.Sprintf("schema ok: current=%d target=%d", cloudRunner.TargetVersion(), cloudRunner.TargetVersion())
		checkOut := runCmd("migrate", "check")
		if !strings.Contains(checkOut, wantCheck) {
			t.Errorf("migrate check output unexpected (want %q):\n%s", wantCheck, checkOut)
		}
	})
}

func TestAC2_RefusesNewerSchema(t *testing.T) {
	ctx := context.Background()

	t.Run("sqlite_newer_version_with_zero_row", func(t *testing.T) {
		runner, err := OpenBot(ctx, ":memory:")
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		defer runner.Close()

		if _, err := runner.Up(ctx); err != nil {
			t.Fatalf("initial Up: %v", err)
		}
		if _, err := runner.sqlDB.ExecContext(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (99, 1)"); err != nil {
			t.Fatalf("seed newer version: %v", err)
		}

		wantBotTarget := runner.TargetVersion()
		cur, tgt, err := runner.Check(ctx)
		if !errors.Is(err, ErrSchemaNewer) || !strings.Contains(err.Error(), "schema is newer than this build") {
			t.Fatalf("Check err = %v, want ErrSchemaNewer ('schema is newer than this build')", err)
		}
		if cur != 99 || tgt != wantBotTarget || tgt < 5 {
			t.Errorf("Check versions = (%d, %d), want (99, %d >= 5)", cur, tgt, wantBotTarget)
		}

		if _, err := runner.Up(ctx); !errors.Is(err, ErrSchemaNewer) || !strings.Contains(err.Error(), "schema is newer than this build") {
			t.Fatalf("Up err = %v, want ErrSchemaNewer", err)
		}

		report, err := runner.Status(ctx)
		if !errors.Is(err, ErrSchemaNewer) || !strings.Contains(err.Error(), "schema is newer than this build") {
			t.Fatalf("Status err = %v, want ErrSchemaNewer", err)
		}
		if report.CurrentVersion != 99 || report.TargetVersion != wantBotTarget {
			t.Errorf("Status report versions = (%d, %d), want (99, %d)", report.CurrentVersion, report.TargetVersion, wantBotTarget)
		}
	})

	t.Run("sqlite_newer_version_without_zero_row", func(t *testing.T) {
		runner, err := OpenBot(ctx, ":memory:")
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		defer runner.Close()

		if _, err := runner.sqlDB.ExecContext(ctx, `
			CREATE TABLE goose_db_version (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				version_id INTEGER NOT NULL,
				is_applied INTEGER NOT NULL,
				tstamp TIMESTAMP DEFAULT (datetime('now'))
			);
			INSERT INTO goose_db_version (version_id, is_applied) VALUES (42, 1);
		`); err != nil {
			t.Fatalf("seed version table without zero row: %v", err)
		}

		if _, _, err := runner.Check(ctx); !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("Check err = %v, want ErrSchemaNewer", err)
		}
		if _, err := runner.Up(ctx); !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("Up err = %v, want ErrSchemaNewer", err)
		}
		if _, err := runner.Status(ctx); !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("Status err = %v, want ErrSchemaNewer", err)
		}
	})

	t.Run("older_build_refuses_db_migrated_by_newer_build", func(t *testing.T) {
		dbFile := filepath.Join(t.TempDir(), "upgrade.db")

		newerFS := fstest.MapFS{
			"0001_init.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nCREATE TABLE items (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE items;\n"),
			},
			"0002_expand.sql": &fstest.MapFile{
				Data: []byte("-- +goose Up\nALTER TABLE items ADD COLUMN label TEXT;\n-- +goose Down\nSELECT 1;\n"),
			},
		}
		newerRunner, err := OpenBot(ctx, dbFile, WithFS(newerFS))
		if err != nil {
			t.Fatalf("OpenBot newer: %v", err)
		}
		if _, err := newerRunner.Up(ctx); err != nil {
			_ = newerRunner.Close()
			t.Fatalf("newer Up: %v", err)
		}
		_ = newerRunner.Close()

		olderFS := fstest.MapFS{
			"0001_init.sql": newerFS["0001_init.sql"],
		}
		olderRunner, err := OpenBot(ctx, dbFile, WithFS(olderFS))
		if err != nil {
			t.Fatalf("OpenBot older: %v", err)
		}
		defer olderRunner.Close()

		if _, _, err := olderRunner.Check(ctx); !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("older Check err = %v, want ErrSchemaNewer", err)
		}
		if _, err := olderRunner.Up(ctx); !errors.Is(err, ErrSchemaNewer) {
			t.Fatalf("older Up err = %v, want ErrSchemaNewer", err)
		}
	})

	t.Run("cli_exits_1_with_schema_is_newer_than_this_build", func(t *testing.T) {
		dbFile := filepath.Join(t.TempDir(), "future.db")
		runner, err := OpenBot(ctx, dbFile)
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("initial Up: %v", err)
		}
		if _, err := runner.sqlDB.ExecContext(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (999, 1)"); err != nil {
			_ = runner.Close()
			t.Fatalf("insert future version: %v", err)
		}
		_ = runner.Close()

		bin := buildCloudBinary(t, "")
		for _, sub := range []string{"up", "status", "check"} {
			cmd := exec.Command(bin, "migrate", sub, "--dialect", "sqlite", "--dsn", dbFile)
			out, err := cmd.CombinedOutput()
			var exitErr *exec.ExitError
			if !errors.As(err, &exitErr) {
				t.Fatalf("hugo-cloud migrate %s err = %v (output=%s), want ExitError(1)", sub, err, out)
			}
			if exitErr.ExitCode() != 1 {
				t.Errorf("hugo-cloud migrate %s exit code = %d, want 1 (output=%s)", sub, exitErr.ExitCode(), out)
			}
			if !strings.Contains(string(out), "schema is newer than this build") {
				t.Errorf("hugo-cloud migrate %s output = %q, want 'schema is newer than this build'", sub, string(out))
			}
		}
	})

	t.Run("cloud_postgres_refuses_newer_schema_when_available", func(t *testing.T) {
		dsn, ok := openTempPostgresDB(t)
		if !ok {
			t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres subtest")
		}

		runner, err := OpenCloud(ctx, dsn)
		if err != nil {
			t.Fatalf("OpenCloud: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			_ = runner.Close()
			t.Fatalf("initial cloud Up: %v", err)
		}
		if _, err := runner.sqlDB.ExecContext(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (999, true)"); err != nil {
			_ = runner.Close()
			t.Fatalf("seed future postgres version: %v", err)
		}

		if _, err := runner.Up(ctx); !errors.Is(err, ErrSchemaNewer) {
			_ = runner.Close()
			t.Fatalf("cloud Up on v999 err = %v, want ErrSchemaNewer", err)
		}
		_ = runner.Close()

		bin := buildCloudBinary(t, "")
		cmd := exec.Command(bin, "migrate", "up")
		cmd.Env = append(os.Environ(), "DATABASE_URL="+dsn)
		out, err := cmd.CombinedOutput()
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) || exitErr.ExitCode() != 1 {
			t.Fatalf("hugo-cloud migrate up on v999 err = %v, want exit 1 (output=%s)", err, out)
		}
		if !strings.Contains(string(out), "schema is newer than this build") {
			t.Errorf("output = %q, want 'schema is newer than this build'", string(out))
		}
	})
}

func TestAC3_StatusReportsAllMigrationsApplied(t *testing.T) {
	ctx := context.Background()

	t.Run("embedded_cloud_migrations_0001_to_0010_complete", func(t *testing.T) {
		entries, err := fs.ReadDir(db.CloudMigrations(), ".")
		if err != nil {
			t.Fatalf("ReadDir cloud migrations: %v", err)
		}
		if len(entries) < len(expectedCloudMigrations) {
			t.Fatalf("cloud migration count = %d, want >= %d", len(entries), len(expectedCloudMigrations))
		}
		entrySet := make(map[string]bool, len(entries))
		for _, e := range entries {
			entrySet[e.Name()] = true
		}
		for _, want := range expectedCloudMigrations {
			if !entrySet[want.name] {
				t.Errorf("cloud migrations missing %q", want.name)
				continue
			}
			raw, err := fs.ReadFile(db.CloudMigrations(), want.name)
			if err != nil {
				t.Fatalf("ReadFile %s: %v", want.name, err)
			}
			if !strings.Contains(string(raw), "-- +goose Up") {
				t.Errorf("%s missing '-- +goose Up' directive", want.name)
			}
		}

		// Ensure goose Provider initializes cleanly over embedded cloud SQL.
		sqlDB, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		defer sqlDB.Close()

		cloudRunner, err := NewCloud(sqlDB, WithDisableLocking(true))
		if err != nil {
			t.Fatalf("NewCloud: %v", err)
		}
		if got := cloudRunner.TargetVersion(); got < 16 {
			t.Errorf("cloud TargetVersion = %d, want >= 16", got)
		}
		sources := cloudRunner.provider.ListSources()
		if len(sources) != len(entries) {
			t.Fatalf("cloud sources count = %d, want %d", len(sources), len(entries))
		}
		sourceByName := make(map[string]int64, len(sources))
		for _, s := range sources {
			sourceByName[filepath.Base(s.Path)] = s.Version
		}
		for _, want := range expectedCloudMigrations {
			if gotVer, ok := sourceByName[want.name]; !ok || gotVer != want.version {
				t.Errorf("source %q = (%v, %d), want (true, %d)", want.name, ok, gotVer, want.version)
			}
		}
	})

	t.Run("sqlite_status_before_and_after_up_without_mutating_empty_db", func(t *testing.T) {
		runner, err := OpenBot(ctx, ":memory:")
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		defer runner.Close()

		wantBotTarget := runner.TargetVersion()
		wantBotCount := len(runner.provider.ListSources())

		before, err := runner.Status(ctx)
		if err != nil {
			t.Fatalf("Status on empty DB: %v", err)
		}
		if before.CurrentVersion != 0 || before.TargetVersion != wantBotTarget || wantBotTarget < 5 || before.AppliedCount != 0 || before.PendingCount != wantBotCount {
			t.Fatalf("Status on empty DB = %+v, want current=0 target=%d (>=5) applied=0 pending=%d", before, wantBotTarget, wantBotCount)
		}
		if len(before.Migrations) != wantBotCount {
			t.Fatalf("empty DB migrations = %+v, want %d pending", before.Migrations, wantBotCount)
		}
		for _, m := range before.Migrations {
			if m.State != StatePending {
				t.Fatalf("empty DB migration = %+v, want pending", m)
			}
		}

		// Confirm read-only Status did not create goose_db_version.
		var tableCount int
		if err := runner.sqlDB.QueryRowContext(ctx,
			"SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'goose_db_version'",
		).Scan(&tableCount); err != nil {
			t.Fatalf("check goose_db_version existence: %v", err)
		}
		if tableCount != 0 {
			t.Errorf("Status on empty DB created goose_db_version (count=%d), want read-only (0)", tableCount)
		}

		if _, err := runner.Up(ctx); err != nil {
			t.Fatalf("Up: %v", err)
		}

		after, err := runner.Status(ctx)
		if err != nil {
			t.Fatalf("Status after Up: %v", err)
		}
		if after.CurrentVersion != wantBotTarget || after.TargetVersion != wantBotTarget || after.AppliedCount != wantBotCount || after.PendingCount != 0 {
			t.Fatalf("Status after Up = %+v, want current=%d target=%d applied=%d pending=0", after, wantBotTarget, wantBotTarget, wantBotCount)
		}
		if len(after.Migrations) != wantBotCount {
			t.Errorf("applied migrations len = %d, want %d", len(after.Migrations), wantBotCount)
		}
		for _, m := range after.Migrations {
			if m.State != StateApplied || m.AppliedAt == nil {
				t.Errorf("applied migration entry = %+v, want applied with timestamp", m)
			}
		}
	})

	t.Run("version_table_name_is_lowercase_unqualified_and_matched_like_goose", func(t *testing.T) {
		rawDB, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		defer rawDB.Close()
		rawDB.SetMaxOpenConns(1)

		for _, name := range []string{
			"Custom_Goose_Ver", "main.custom_goose_ver", "public.goose_db_version", `"goose_db_version"`,
			"1goose", "goose-ver", strings.Repeat("a", 64),
		} {
			if _, err := NewBot(rawDB, WithTableName(name)); !errors.Is(err, ErrInvalidTableName) {
				t.Errorf("NewBot(WithTableName(%q)) err = %v, want ErrInvalidTableName", name, err)
			}
			if _, err := NewCloud(rawDB, WithTableName(name), WithDisableLocking(true)); !errors.Is(err, ErrInvalidTableName) {
				t.Errorf("NewCloud(WithTableName(%q)) err = %v, want ErrInvalidTableName", name, err)
			}
		}
		if _, err := NewBot(rawDB, WithTableName(strings.Repeat("a", 63))); err != nil {
			t.Errorf("NewBot(63-byte name) err = %v, want nil", err)
		}

		runner, err := NewBot(rawDB, WithTableName("custom_goose_ver"))
		if err != nil {
			t.Fatalf("NewBot: %v", err)
		}
		if exists, err := runner.versionTableExists(ctx); err != nil || exists {
			t.Fatalf("versionTableExists before Up = (%v, %v), want (false, nil)", exists, err)
		}
		if _, err := rawDB.ExecContext(ctx, `CREATE TABLE "CUSTOM_GOOSE_VER" (id INTEGER PRIMARY KEY)`); err != nil {
			t.Fatalf("create differently cased table: %v", err)
		}
		if exists, err := runner.versionTableExists(ctx); err != nil || exists {
			t.Errorf("versionTableExists with only CUSTOM_GOOSE_VER = (%v, %v), want (false, nil) like goose", exists, err)
		}
		if _, err := rawDB.ExecContext(ctx, `DROP TABLE "CUSTOM_GOOSE_VER"`); err != nil {
			t.Fatalf("drop differently cased table: %v", err)
		}
		if _, err := runner.Up(ctx); err != nil {
			t.Fatalf("Up: %v", err)
		}
		if exists, err := runner.versionTableExists(ctx); err != nil || !exists {
			t.Errorf("versionTableExists after Up = (%v, %v), want (true, nil)", exists, err)
		}
		if cur, err := runner.CurrentVersion(ctx); err != nil || cur != runner.TargetVersion() || cur < 5 {
			t.Errorf("CurrentVersion after Up = (%d, %v), want (%d >= 5, nil)", cur, err, runner.TargetVersion())
		}

		tempRunner, err := NewBot(rawDB, WithTableName("temp_goose_ver"))
		if err != nil {
			t.Fatalf("NewBot temp: %v", err)
		}
		if _, err := rawDB.ExecContext(ctx, `CREATE TEMP TABLE temp_goose_ver (id INTEGER PRIMARY KEY, version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL, tstamp TIMESTAMP)`); err != nil {
			t.Fatalf("CREATE TEMP TABLE: %v", err)
		}
		if exists, err := tempRunner.versionTableExists(ctx); err != nil || !exists {
			t.Errorf("versionTableExists for temp table = (%v, %v), want (true, nil)", exists, err)
		}

		var (
			capturedQuery string
			capturedArg   any
			returnExists  = true
		)
		stubDB := sql.OpenDB(&stubExistsConnector{
			onQuery: func(q string, args []driver.NamedValue) bool {
				capturedQuery = q
				if len(args) > 0 {
					capturedArg = args[0].Value
				}
				return returnExists
			},
		})
		defer stubDB.Close()

		pgRunner, err := NewCloud(stubDB, WithTableName("mixed_goose_ver"), WithDisableLocking(true))
		if err != nil {
			t.Fatalf("NewCloud stub: %v", err)
		}
		exists, err := pgRunner.versionTableExists(ctx)
		if err != nil || !exists {
			t.Fatalf("pgRunner.versionTableExists = (%v, %v), want (true, nil)", exists, err)
		}
		wantQuery := "SELECT EXISTS (SELECT 1 FROM pg_tables WHERE (current_schema() IS NULL OR schemaname = current_schema()) AND tablename = $1)"
		if capturedQuery != wantQuery {
			t.Errorf("postgres versionTableExists query = %q, want %q", capturedQuery, wantQuery)
		}
		if capturedArg != "mixed_goose_ver" {
			t.Errorf("postgres versionTableExists arg = %v, want mixed_goose_ver", capturedArg)
		}
		returnExists = false
		if exists, err = pgRunner.versionTableExists(ctx); err != nil || exists {
			t.Fatalf("pgRunner.versionTableExists(false) = (%v, %v), want (false, nil)", exists, err)
		}
	})

	t.Run("status_uses_newest_row_per_version_and_never_writes", func(t *testing.T) {
		runner, err := OpenBot(ctx, ":memory:")
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		defer runner.Close()
		if _, err := runner.sqlDB.ExecContext(ctx, `CREATE TABLE goose_db_version (
			id INTEGER PRIMARY KEY AUTOINCREMENT, version_id INTEGER NOT NULL,
			is_applied INTEGER NOT NULL, tstamp TIMESTAMP DEFAULT (datetime('now')))`); err != nil {
			t.Fatalf("create version table: %v", err)
		}
		if _, err := runner.sqlDB.ExecContext(ctx,
			`INSERT INTO goose_db_version (version_id, is_applied) VALUES (0, 1), (1, 1), (1, 0)`); err != nil {
			t.Fatalf("seed version rows: %v", err)
		}
		wantBotCount := len(runner.provider.ListSources())
		changesBefore := sqliteTotalChanges(t, ctx, runner.sqlDB)
		report, err := runner.Status(ctx)
		if err != nil {
			t.Fatalf("Status: %v", err)
		}
		if report.CurrentVersion != 0 || report.AppliedCount != 0 || report.PendingCount != wantBotCount {
			t.Errorf("Status = %+v, want current=0 applied=0 pending=%d (newest row for 1 is not applied)", report, wantBotCount)
		}
		if changes := sqliteTotalChanges(t, ctx, runner.sqlDB); changes != changesBefore {
			t.Errorf("Status changed rows: total_changes %d -> %d, want read-only", changesBefore, changes)
		}
	})

	t.Run("cloud_postgres_status_reports_0001_through_0010_applied", func(t *testing.T) {
		dsn, ok := openTempPostgresDB(t)
		if !ok {
			t.Skip("local Postgres not reachable and TEST_DATABASE_URL unset; skipping live Postgres subtest")
		}

		runner, err := OpenCloud(ctx, dsn)
		if err != nil {
			t.Fatalf("OpenCloud: %v", err)
		}
		defer runner.Close()

		wantCloudTarget := runner.TargetVersion()
		wantCloudCount := len(runner.provider.ListSources())

		before, err := runner.Status(ctx)
		if err != nil {
			t.Fatalf("Status before Up: %v", err)
		}
		if before.CurrentVersion != 0 || before.PendingCount != wantCloudCount || wantCloudCount < len(expectedCloudMigrations) || before.AppliedCount != 0 {
			t.Fatalf("Status before Up = %+v, want current=0 pending=%d (>=%d) applied=0", before, wantCloudCount, len(expectedCloudMigrations))
		}
		var versionTables int
		if err := runner.sqlDB.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM pg_tables WHERE tablename = 'goose_db_version'`,
		).Scan(&versionTables); err != nil {
			t.Fatalf("count goose_db_version tables: %v", err)
		}
		if versionTables != 0 {
			t.Errorf("Status on empty Postgres created goose_db_version (%d tables), want read-only", versionTables)
		}

		if _, err := runner.Up(ctx); err != nil {
			t.Fatalf("Up: %v", err)
		}

		after, err := runner.Status(ctx)
		if err != nil {
			t.Fatalf("Status after Up: %v", err)
		}
		if after.CurrentVersion != wantCloudTarget || after.TargetVersion != wantCloudTarget || wantCloudTarget < 13 || after.AppliedCount != wantCloudCount || after.PendingCount != 0 {
			t.Fatalf("Status after Up = %+v, want current=%d target=%d (>=13) applied=%d pending=0", after, wantCloudTarget, wantCloudTarget, wantCloudCount)
		}
		afterByName := make(map[string]MigrationInfo, len(after.Migrations))
		for _, m := range after.Migrations {
			afterByName[m.Name] = m
		}
		for _, want := range expectedCloudMigrations {
			got, ok := afterByName[want.name]
			if !ok || got.Version != want.version || got.State != StateApplied || got.AppliedAt == nil {
				t.Errorf("migration %q = (%v, %+v), want version=%d applied with timestamp", want.name, ok, got, want.version)
			}
		}

		// Verify CLI `hugo-cloud migrate status` output (text and JSON).
		bin := buildCloudBinary(t, "")
		textCmd := exec.Command(bin, "migrate", "status")
		textCmd.Env = append(os.Environ(), "DATABASE_URL="+dsn)
		textOut, err := textCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hugo-cloud migrate status failed: %v\n%s", err, textOut)
		}
		text := string(textOut)
		if !strings.Contains(text, "0 pending") {
			t.Errorf("migrate status text output missing '0 pending':\n%s", text)
		}
		for _, want := range expectedCloudMigrations {
			lineFragment := fmt.Sprintf("%04d  applied  %s", want.version, want.name)
			if !strings.Contains(text, lineFragment) {
				t.Errorf("migrate status output missing %q:\n%s", lineFragment, text)
			}
		}

		jsonCmd := exec.Command(bin, "migrate", "status", "--json")
		jsonCmd.Env = append(os.Environ(), "DATABASE_URL="+dsn)
		jsonOut, err := jsonCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hugo-cloud migrate status --json failed: %v\n%s", err, jsonOut)
		}
		var parsed StatusReport
		if err := json.Unmarshal(jsonOut, &parsed); err != nil {
			t.Fatalf("decode migrate status --json: %v\n%s", err, jsonOut)
		}
		if parsed.CurrentVersion != wantCloudTarget || parsed.TargetVersion != wantCloudTarget || wantCloudTarget < 13 || parsed.AppliedCount != wantCloudCount || parsed.PendingCount != 0 || len(parsed.Migrations) != wantCloudCount {
			t.Errorf("JSON status report = %+v, want %d/%d applied and 0 pending", parsed, wantCloudCount, wantCloudCount)
		}

		// A version table in a later search_path schema is invisible to goose,
		// which only looks in current_schema(); Status must agree and must not
		// create a table in current_schema() the way goose's Provider.Status does.
		pgDB, err := sql.Open("pgx", dsn)
		if err != nil {
			t.Fatalf("open pgx for search_path test: %v", err)
		}
		defer pgDB.Close()
		pgDB.SetMaxOpenConns(1)

		if _, err := pgDB.ExecContext(ctx, `CREATE SCHEMA empty_first; CREATE SCHEMA later_schema; SET search_path TO empty_first, later_schema;`); err != nil {
			t.Fatalf("setup search_path schemas: %v", err)
		}
		if _, err := pgDB.ExecContext(ctx, `CREATE TABLE later_schema.later_goose_ver (id SERIAL PRIMARY KEY, version_id BIGINT NOT NULL, is_applied BOOLEAN NOT NULL, tstamp TIMESTAMP DEFAULT now());
			INSERT INTO later_schema.later_goose_ver (version_id, is_applied) VALUES (0, true), (1, true);`); err != nil {
			t.Fatalf("create later_schema version table: %v", err)
		}
		spRunner, err := NewCloud(pgDB, WithTableName("later_goose_ver"), WithDisableLocking(true))
		if err != nil {
			t.Fatalf("NewCloud: %v", err)
		}
		if exists, err := spRunner.versionTableExists(ctx); err != nil || exists {
			t.Errorf("versionTableExists (table only in later search_path schema) = (%v, %v), want (false, nil) like goose", exists, err)
		}
		spReport, err := spRunner.Status(ctx)
		if err != nil {
			t.Fatalf("Status with table only in later search_path schema: %v", err)
		}
		if spReport.CurrentVersion != 0 || spReport.AppliedCount != 0 || spReport.PendingCount != wantCloudCount {
			t.Errorf("Status = %+v, want current=0 applied=0 pending=%d", spReport, wantCloudCount)
		}
		var created bool
		if err := pgDB.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM pg_tables WHERE schemaname = 'empty_first' AND tablename = 'later_goose_ver')`,
		).Scan(&created); err != nil {
			t.Fatalf("check empty_first table: %v", err)
		}
		if created {
			t.Error("Status created later_goose_ver in current_schema(), want read-only")
		}

		if _, err := pgDB.ExecContext(ctx, `CREATE TABLE empty_first.later_goose_ver (LIKE later_schema.later_goose_ver INCLUDING ALL);
			INSERT INTO empty_first.later_goose_ver (version_id, is_applied) VALUES (0, true), (1, true), (2, true);`); err != nil {
			t.Fatalf("create current_schema version table: %v", err)
		}
		if exists, err := spRunner.versionTableExists(ctx); err != nil || !exists {
			t.Errorf("versionTableExists (table in non-public current_schema) = (%v, %v), want (true, nil)", exists, err)
		}
		if cur, err := spRunner.CurrentVersion(ctx); err != nil || cur != 2 {
			t.Errorf("CurrentVersion (non-public current_schema) = (%d, %v), want (2, nil)", cur, err)
		}
	})
}

func TestAC4_CleanCheckoutContractsSecurityAndVersion(t *testing.T) {
	ctx := context.Background()

	pinPostgresEnv := func(t *testing.T) {
		t.Helper()
		for _, k := range []string{
			"PGHOST", "PGPORT", "PGDATABASE", "PGUSER", "PGPASSWORD", "PGAPPNAME",
			"PGCONNECT_TIMEOUT", "PGSSLMODE", "PGSSLKEY", "PGSSLCERT", "PGSSLSNI",
			"PGSSLROOTCERT", "PGSSLPASSWORD", "PGSSLNEGOTIATION", "PGTARGETSESSIONATTRS",
			"PGSERVICE", "PGTZ", "PGOPTIONS", "PGMINPROTOCOLVERSION", "PGMAXPROTOCOLVERSION",
			"PGCHANNELBINDING", "PGREQUIREAUTH",
		} {
			t.Setenv(k, "")
		}
		t.Setenv("PGPASSFILE", filepath.Join(t.TempDir(), "no-pgpass"))
		t.Setenv("PGSERVICEFILE", filepath.Join(t.TempDir(), "no-pg-service.conf"))
	}

	t.Run("redact_dsn_rebuilds_canonical_form_from_parsed_fields_or_fails_closed", func(t *testing.T) {
		pinPostgresEnv(t)
		cases := []struct {
			name string
			in   string
			want string
		}{
			{"empty", "  \t ", ""},
			{"uri_password", "postgres://hugo:superSecretPass123@127.0.0.1:5432/hugo?sslmode=disable", "postgres://hugo:REDACTED@127.0.0.1:5432/hugo?sslmode=disable"},
			{"uri_query_password_runtime_params_dropped", "postgresql://hugo@127.0.0.1:5432/hugo?password=querySecret456&sslpassword=certKeySecret&sslmode=disable&application_name=app", "postgres://hugo:REDACTED@127.0.0.1:5432/hugo?sslmode=disable"},
			{"uri_tls_mode_omits_sslmode", "postgres://hugo:pw@127.0.0.1:5432/hugo?sslmode=require", "postgres://hugo:REDACTED@127.0.0.1:5432/hugo"},
			{"uri_no_password", "postgres://hugo@127.0.0.1:5432/hugo?sslmode=disable", "postgres://hugo@127.0.0.1:5432/hugo?sslmode=disable"},
			{"uri_multi_host", "postgres://u:p4ss@db1:5432,db2:5433/app?sslmode=disable", "postgres://u:REDACTED@db1:5432,db2:5433/app?sslmode=disable"},
			{"uri_ipv6", "postgres://u:p4ss@[::1]:5432/app?sslmode=disable", "postgres://u:REDACTED@[::1]:5432/app?sslmode=disable"},
			{"uri_non_token_user_and_database", "postgres://al%20ice:pw@127.0.0.1:5432/my%20db?sslmode=disable", "postgres://REDACTED:REDACTED@127.0.0.1:5432/REDACTED?sslmode=disable"},
			// pgx reads this as user "localhost", password "5432?opt=a", host "b",
			// database "c"; the display follows pgx, not net/url.
			{"uri_follows_pgconn_not_net_url", "postgres://localhost:5432?opt=a@b/c", "postgres://localhost:REDACTED@b:5432/c"},
			{"kv_password", "host=127.0.0.1 port=5432 user=hugo password=kvSecret789 dbname=hugo sslmode=disable", "postgres://hugo:REDACTED@127.0.0.1:5432/hugo?sslmode=disable"},
			{"kv_quoted_password", "host=127.0.0.1 user=hugo password='quoted secret!' dbname=hugo sslmode=disable", "postgres://hugo:REDACTED@127.0.0.1:5432/hugo?sslmode=disable"},
			{"kv_unix_socket", "host=/var/run/postgresql user=u dbname=app", "postgres://u@/app?host=%2Fvar%2Frun%2Fpostgresql&port=5432"},
			{"kv_unparseable_fails_closed", "host=127.0.0.1 password='unterminated secret tail", "[REDACTED-DSN]"},
			{"uri_unparseable_fails_closed", "postgres://hugo:p%ssSecret@127.0.0.1:5432/hugo", "[REDACTED-DSN]"},
			{"other_scheme_fails_closed", "mysql://u:secret@h/d", "[REDACTED-DSN]"},
			{"uppercase_scheme_fails_closed", "POSTGRES://u:secret@h/d", "[REDACTED-DSN]"},
			{"embedded_uri_list_fails_closed", "http://a/b,postgres://u:secret@h/d", "[REDACTED-DSN]"},
			{"sqlite_path", "/var/lib/hugo/bot.db", "/var/lib/hugo/bot.db"},
			{"sqlite_path_cleaned", "./data/../bot.db", "bot.db"},
			{"sqlite_memory", ":memory:", ":memory:"},
			{"sqlite_path_query_allowlist", "bot.db?mode=ro&_pragma=busy_timeout(5000)", "bot.db?_pragma=busy_timeout%285000%29&mode=ro"},
			{"sqlite_path_unknown_key_fails_closed", "bot.db?mode=ro&secret=x", "[REDACTED-DSN]"},
			{"sqlite_path_pragma_quoted_secret_fails_closed", "bot.db?_pragma='secret'", "[REDACTED-DSN]"},
			{"sqlite_path_pragma_not_allowlisted_fails_closed", "bot.db?_pragma=key(sqliteKey)", "[REDACTED-DSN]"},
			{"sqlite_path_with_colon_fails_closed", "data/u:secret.db", "[REDACTED-DSN]"},
			{"sqlite_path_with_percent_fails_closed", "data/sec%20ret.db", "[REDACTED-DSN]"},
			{"sqlite_path_with_space_fails_closed", "data/sec ret.db", "[REDACTED-DSN]"},
			{"bare_secret_fails_closed", "hunter2SecretValue", "[REDACTED-DSN]"},
			{"colon_delimited_fails_closed", "db.example:5432:hugo:alice:colonSecret", "[REDACTED-DSN]"},
			{"postgres_without_slashes_fails_closed", "postgres:alice:noSlashSecret@db/hugo", "[REDACTED-DSN]"},
			{"sqlite_path_with_at_fails_closed", "bot@secret.db", "[REDACTED-DSN]"},
			{"sqlite_file_uri_query_allowlist", "file:bot.db?mode=memory&cache=shared", "file:bot.db?cache=shared&mode=memory"},
			{"sqlite_file_uri_unknown_key_fails_closed", "file:bot.db?password=sqliteSecret&mode=memory", "file:[REDACTED-DSN]"},
			{"sqlite_file_uri_memory", "file::memory:?cache=shared", "file::memory:?cache=shared"},
			{"sqlite_file_uri_escaped_path_fails_closed", "file:sec%3Aret.db", "file:[REDACTED-DSN]"},
			{"sqlite_file_uri_absolute", "file:///var/lib/hugo/bot.db?_journal_mode=WAL", "file:///var/lib/hugo/bot.db?_journal_mode=WAL"},
			{"sqlite_file_uri_userinfo_fails_closed", "file://u:secret@localhost/bot.db", "file:[REDACTED-DSN]"},
			{"sqlite_file_uri_semicolon_query_fails_closed", "file:bot.db?mode=ro;password=secret", "file:[REDACTED-DSN]"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				if got := RedactDSN(tc.in); got != tc.want {
					t.Errorf("RedactDSN(%q) = %q, want %q", tc.in, got, tc.want)
				}
			})
		}
	})

	t.Run("adversarial_dsns_never_leak_from_redact_dsn_or_open", func(t *testing.T) {
		pinPostgresEnv(t)
		// Every input Bugbot v1..v8 raised against the old string sanitizer, with
		// the password bytes (and fragments) that must never be shown.
		cases := []struct {
			dsn     string
			secrets []string
		}{
			{"postgres://hugo:superSecretPass123@127.0.0.1:5432/hugo?sslmode=disable", []string{"superSecretPass123"}},
			{"postgres://hugo@127.0.0.1:5432/hugo?password=querySecret456&pass=shortSecret&sslpassword=certKeySecret&sslmode=verify-full", []string{"querySecret456", "shortSecret", "certKeySecret"}},
			{"postgres://hugo@127.0.0.1:5432/hugo?sslpassword=cert%ZZSecret;semiPart#fragPart&sslmode=verify-full", []string{"ZZSecret", "semiPart", "fragPart"}},
			{"postgres://hugo@127.0.0.1:5432/hugo?sslmode=require;sslpassword=semiSepSecret%ZZ&application_name=hugo", []string{"semiSepSecret"}},
			{"postgres://hugo:p%ssSecret@127.0.0.1:5432/hugo?sslpassword=keySecret99&sslmode=disable", []string{"ssSecret", "keySecret99"}},
			{"postgres://hugo:secPrefix#secTail@127.0.0.1:5432/hugo?sslpassword=certSecret88&sslmode=require", []string{"secPrefix", "secTail", "certSecret88"}},
			{"postgres://hugo:qPrefix?k=qTail@127.0.0.1:5432/hugo?password=extraSecret&sslmode=disable", []string{"qPrefix", "qTail", "extraSecret"}},
			{"postgres://hugo:slashPrefix/ss%1Secret@127.0.0.1:5432/hugo?sslmode=disable", []string{"slashPrefix", "1Secret"}},
			{"postgres://hugo:atPrefix@/midPart@endPart@127.0.0.1:5432/hugo?sslmode=disable", []string{"atPrefix", "midPart", "endPart"}},
			{"postgres://hugo:semiPrefix;semiTail@127.0.0.1:5432/hugo?sslmode=disable", []string{"semiPrefix", "semiTail"}},
			{"postgres://hugo:passSecret@127.0.0.1:5432/hugo?user=alice@example.com&sslmode=disable", []string{"passSecret"}},
			{"postgres://u:p?a=1@localhost:5432", []string{"p?a=1"}},
			{"postgres://u:1234?a=1@localhost:5432", []string{"1234?a"}},
			{"postgres://hugo:pathlessSecret@localhost:5432?opt=a@b/c", []string{"pathlessSecret"}},
			{"postgres://hugo@127.0.0.1:5432/hugo?sslpassword=p'1Secret&password=p\"2Secret&pass=p`3Secret&sslmode=disable", []string{"1Secret", "2Secret", "3Secret"}},
			{`postgres://u:pa"ssSecret@localhost:5432/db`, []string{`pa"ss`, `pa\"ss`, "ssSecret"}},
			{`postgres://u:pa"ssSecret@localhost:badport/db`, []string{`pa"ss`, `pa\"ss`, "ssSecret"}},
			{"postgres://hugo:hashPrefix77#hashTail88@127.0.0.1:1/hugo?sslmode=disable", []string{"hashPrefix77", "hashTail88"}},
			{"postgres://hugo:questPrefix77?k=questTail88@127.0.0.1:1/hugo?sslmode=disable", []string{"questPrefix77", "questTail88"}},
			{"postgres://hugo:atSlashA77@/atSlashB88@127.0.0.1:1/hugo?sslmode=disable", []string{"atSlashA77", "atSlashB88"}},
			{"postgres://u:pathlessPrefix?a=pathlessTail@127.0.0.1:1", []string{"pathlessPrefix", "pathlessTail"}},
			{"postgres://hugo:p#rest@127.0.0.1:5432/hugo", []string{"p#rest", "#rest"}},
			{"postgres://:ab#cd@127.0.0.1:1/d", []string{"ab#cd", ":ab", "#cd"}},
			{"postgres://:a#cd@127.0.0.1:1/d", []string{"a#cd", "#cd"}},
			{"postgres://:12#cd@127.0.0.1:1/d", []string{"12#cd", "#cd"}},
			{"postgres://u:ab#cd@127.0.0.1:1/d", []string{"ab#cd", ":ab", "#cd"}},
			{"postgres://:ab?cd@127.0.0.1:1/d", []string{"ab?cd", "?cd"}},
			{"postgres://:ab#cd@h/d", []string{"ab#cd", ":ab", "#cd"}},
			{"postgres://:pa@x#ss@h/d", []string{"pa@x", "x#ss", "#ss"}},
			{"postgres://u:pa@x#ss@h/d", []string{"pa@x", "x#ss", "#ss"}},
			{"postgres://u:secret@h/d?options=secret2;other=1", []string{"secret", "secret2"}},
			{"http://a/b,postgres://u:secret@h/d", []string{"secret"}},
			{"host=127.0.0.1 port=5432 user=hugo password=kvSecret789 sslpassword=tlsKeySecret pass=miniSecret dbname=hugo", []string{"kvSecret789", "tlsKeySecret", "miniSecret"}},
			{"host=127.0.0.1 user=hugo PASSWORD='quoted secret!' SSLPASSWORD='cert key secret!' dbname=hugo", []string{"quoted secret", "cert key"}},
			{`host=127.0.0.1 password=my\ secret\ value sslpassword=p'1"2 dbname=hugo`, []string{"secret", "value", `p'1`}},
			{`host=127.0.0.1 password='it\'s ''innerSecret''!' sslpassword="key \"doubleSecret\" ""more""" dbname=hugo`, []string{"innerSecret", "doubleSecret"}},
			{"host=127.0.0.1 password='unterminated secret tail", []string{"unterminated", "secret tail"}},
			{`host=127.0.0.1 sslpassword="unterminated double tail`, []string{"unterminated", "double tail"}},
			{"host=127.0.0.1 port=1 user=hugo password=kvLeak66 sslpassword='cert leak 55' dbname=hugo", []string{"kvLeak66", "cert leak 55"}},
			{"user=u password= secret='two words'", []string{"two words", "two", "words"}},
			{"user=u password= api_key='two words' host=localhost", []string{"two words", "two", "words"}},
			{"user=u application_name= password='two words' host=localhost", []string{"two words", "two", "words"}},
			{"user=u password=`backtick secret` host=localhost", []string{"backtick", "secret"}},
			{"user=u password=`unterminated backtick secret host=localhost", []string{"unterminated", "backtick"}},
			{"user=u password=abc123== host=localhost", []string{"abc123"}},
			{"password = abcdef==", []string{"abcdef"}},
			{"user=u password = YWJjZGVm== host=localhost", []string{"YWJjZGVm"}},
			{"user=u password = abcdef= host=localhost", []string{"abcdef"}},
			{"host=localhost options='http://proxy:8080' password=sec@ret", []string{"sec@ret"}},
			{"application_name='postgres://u:embeddedPass@h/d' password='my@secret'", []string{"embeddedPass", "my@secret"}},
			{"password=secret", []string{"secret"}},
			{"password = secret", []string{"secret"}},
			{"password ==secret", []string{"=secret", "secret"}},
			{"password = 'sec ret'", []string{"sec ret"}},
			{"user= password=secret", []string{"secret"}},
			{"user= password = secret", []string{"secret"}},
			{"user= sslpassword = 'sss'", []string{"sss"}},
			{"user=dXNlcg== password=secret", []string{"secret"}},
			{"user=YWJjZGVm= password = secret", []string{"secret"}},
			{"password=YWJjZGVm=", []string{"YWJjZGVm"}},
			{"password=dXNlcg==", []string{"dXNlcg"}},
			{"password=YWJjZGVm= host=db", []string{"YWJjZGVm"}},
			{"options='-c x=postgres://u:secret@h/d'", []string{"secret"}},
			{"application_name=postgres://u:secret@h/d", []string{"secret"}},
			{"options=a://b user=u@h password=secret", []string{"secret"}},
			{"user = options='-c y=' password='secret'", []string{"secret"}},
			{"user = options='postgres://u:secret@h/d' password=secret", []string{"secret"}},
			{"user = host=db password=secret", []string{"secret"}},
			{"password = host=db", []string{"host=db"}},
			{"password=   foo='bar baz' password=secret", []string{"bar baz", "foo='bar", "secret"}},
			{"options = password=secret", []string{"secret"}},
			{"options='-c endpoints=http://a/b,postgres://u:secret@h/d'", []string{"secret"}},
			{"options='-c endpoints=http://a/b;postgres://u:sec;ret@h/d'", []string{"sec;ret"}},
			{"options='-c a=http://a,postgres://u:secret@h/d'", []string{"secret"}},
			{"application_name=postgres://u:s1cret@h/d,mysql://v:s2cret@k/e;x", []string{"s1cret", "s2cret"}},
			{"application_name=postgres://u:pa,ss@h/d", []string{"pa,ss"}},
			{"options='-c a=postgres://u:pa;sss@h/d'", []string{"pa;sss"}},
			{"options='-c a=postgres://u:a://bbb@h/d'", []string{"a://bbb"}},
		}
		assertNoLeak := func(t *testing.T, what, got string, secrets []string) {
			t.Helper()
			for _, secret := range secrets {
				if strings.Contains(got, secret) {
					t.Errorf("%s leaked %q: %s", what, secret, got)
				}
			}
		}
		for i, tc := range cases {
			t.Run(fmt.Sprintf("case_%02d", i), func(t *testing.T) {
				assertNoLeak(t, fmt.Sprintf("RedactDSN(%q)", tc.dsn), RedactDSN(tc.dsn), tc.secrets)

				openDSN := tc.dsn
				if !isPostgresURL(openDSN) {
					openDSN = "host=127.0.0.1 port=1 connect_timeout=1 " + openDSN
					assertNoLeak(t, fmt.Sprintf("RedactDSN(%q)", openDSN), RedactDSN(openDSN), tc.secrets)
				}
				shortCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				_, err := Open(shortCtx, DialectPostgres, openDSN)
				if err == nil {
					t.Fatalf("Open(%q) unexpectedly succeeded", openDSN)
				}
				assertNoLeak(t, fmt.Sprintf("Open(%q) error", openDSN), err.Error(), tc.secrets)
			})
		}
	})

	t.Run("open_reports_unparseable_postgres_dsn_with_fixed_message", func(t *testing.T) {
		pinPostgresEnv(t)
		for _, dsn := range []string{
			"postgres://hugo:p%ssSecret@127.0.0.1:1/hugo",
			"host=127.0.0.1 password='unterminated secret tail",
			"user = options='-c y=' password='secret'",
		} {
			_, err := Open(ctx, DialectPostgres, dsn)
			if err == nil {
				t.Fatalf("Open(%q) unexpectedly succeeded", dsn)
			}
			if want := "migrate: invalid postgres dsn ([REDACTED-DSN]): invalid configuration"; err.Error() != want {
				t.Errorf("Open(%q) error = %q, want %q", dsn, err, want)
			}
		}
	})

	t.Run("open_labels_dsn_by_dialect_and_validates_sqlite_up_front", func(t *testing.T) {
		pinPostgresEnv(t)
		for _, dsn := range []string{
			"hunter2SecretValue",
			"data/bot.db",
			"db.example:5432:hugo:alice:colonSecret",
			"postgres:alice:noSlashSecret@db/hugo",
		} {
			_, err := Open(ctx, DialectPostgres, dsn)
			if want := "migrate: invalid postgres dsn ([REDACTED-DSN]): invalid configuration"; err == nil || err.Error() != want {
				t.Errorf("Open(postgres, %q) error = %v, want %q", dsn, err, want)
			}
		}

		dir := t.TempDir()
		for _, tc := range []struct{ dsn, want string }{
			{dir + "/bot.db?_pragma='secret'", "migrate: invalid sqlite dsn ([REDACTED-DSN]): invalid configuration"},
			{dir + "/bot.db?_pragma=key(sqliteKey)", "migrate: invalid sqlite dsn ([REDACTED-DSN]): invalid configuration"},
			{dir + "/bot.db?_pragma=cache_size(%ZZsecret)", "migrate: invalid sqlite dsn ([REDACTED-DSN]): invalid configuration"},
			{"file:" + dir + "/bot.db?password=sqliteSecret", "migrate: invalid sqlite dsn (file:[REDACTED-DSN]): invalid configuration"},
			{"file://u:secret@localhost" + dir + "/bot.db", "migrate: invalid sqlite dsn (file:[REDACTED-DSN]): invalid configuration"},
			{"postgres://u:secret@h/d", "migrate: invalid sqlite dsn ([REDACTED-DSN]): invalid configuration"},
		} {
			_, err := Open(ctx, DialectSQLite, tc.dsn)
			if err == nil || err.Error() != tc.want {
				t.Errorf("Open(sqlite, %q) error = %v, want %q", tc.dsn, err, tc.want)
			}
			if _, statErr := os.Stat(filepath.Join(dir, "bot.db")); !errors.Is(statErr, fs.ErrNotExist) {
				t.Fatalf("Open(sqlite, %q) reached the driver and created bot.db", tc.dsn)
			}
		}

		missingDir := filepath.Join(dir, "missing", "bot.db")
		_, err := Open(ctx, DialectSQLite, missingDir+"?_pragma=busy_timeout(100)")
		want := "migrate: open sqlite (" + missingDir + "?_pragma=busy_timeout%28100%29): invalid configuration or driver error"
		if err == nil || err.Error() != want {
			t.Errorf("Open(sqlite, missing dir) error = %v, want %q", err, want)
		}

		runner, err := Open(ctx, DialectSQLite, dir+"/ok.db?_pragma=busy_timeout(100)&_txlock=immediate")
		if err != nil {
			t.Fatalf("Open(sqlite, allowlisted query): %v", err)
		}
		_ = runner.Close()
	})

	t.Run("sanitize_conn_error_is_a_static_classifier", func(t *testing.T) {
		const leak = "classifierSecret"
		_, urlErr := url.Parse("postgres://u:" + leak + "#x@h/d")
		_, parseErr := pgconn.ParseConfig("host=h password='" + leak)
		cases := []struct {
			name     string
			err      error
			want     string
			sentinel error
		}{
			{"deadline", fmt.Errorf("dial %s: %w", leak, context.DeadlineExceeded), "connection timed out", context.DeadlineExceeded},
			{"canceled", fmt.Errorf("dial %s: %w", leak, context.Canceled), "connection canceled", context.Canceled},
			{"pg_error", fmt.Errorf("connect: %w", &pgconn.PgError{Code: "28P01", Message: leak, Detail: leak, Hint: leak}), "postgres server error (SQLSTATE 28P01)", nil},
			{"pg_error_bad_code", &pgconn.PgError{Code: leak}, "postgres server error (SQLSTATE unknown)", nil},
			{"dns", &net.OpError{Op: "dial", Err: &net.DNSError{Name: leak, Server: leak, Err: leak}}, "dns lookup failed", nil},
			{"refused", &net.OpError{Op: "dial", Addr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 1}, Err: &os.SyscallError{Syscall: leak, Err: syscall.ECONNREFUSED}}, "connection refused", nil},
			{"net_timeout", &net.OpError{Op: "read", Err: os.ErrDeadlineExceeded}, "network i/o timeout", nil},
			{"net_other", &net.OpError{Op: "read", Err: errors.New(leak)}, "network error", nil},
			{"not_exist", fmt.Errorf("open %s: %w", leak, fs.ErrNotExist), "database path does not exist", nil},
			{"permission", &fs.PathError{Op: "open", Path: leak, Err: fs.ErrPermission}, "permission denied", nil},
			{"url_error", fmt.Errorf("dial: %w", urlErr), "invalid configuration or driver error", nil},
			{"parse_config_error", parseErr, "invalid configuration or driver error", nil},
			{"escape_error", url.EscapeError("%ZZ" + leak), "invalid configuration or driver error", nil},
			{"other", errors.New("sqlite: pragma " + leak), "invalid configuration or driver error", nil},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got := sanitizeConnError(tc.err)
				if got.Error() != tc.want {
					t.Errorf("sanitizeConnError = %q, want %q", got, tc.want)
				}
				if strings.Contains(got.Error(), leak) {
					t.Errorf("sanitizeConnError leaked %q: %s", leak, got)
				}
				if tc.sentinel != nil && !errors.Is(got, tc.sentinel) {
					t.Errorf("errors.Is(%v, %v) = false, want true", got, tc.sentinel)
				}
				if tc.sentinel == nil && errors.Unwrap(got) != nil {
					t.Errorf("errors.Unwrap(%v) = %v, want nil", got, errors.Unwrap(got))
				}
			})
		}
		if sanitizeConnError(nil) != nil {
			t.Error("sanitizeConnError(nil) != nil")
		}
	})

	t.Run("resolve_dsn_postgres_env_precedence_and_escaping", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "local.env")
		envContent := strings.Join([]string{
			"# Comment line",
			"POSTGRES_USER=fileuser",
			"POSTGRES_PASSWORD=file#pass%1",
			"POSTGRES_DB=filedb",
			"POSTGRES_PORT=5438",
			"DATABASE_URL=postgres://fileuser:file#pass%1@postgres:5432/filedb?sslmode=disable",
		}, "\n") + "\n"
		if err := os.WriteFile(envFile, []byte(envContent), 0o600); err != nil {
			t.Fatalf("write env file: %v", err)
		}

		lookup := func(vals map[string]string) func(string) (string, bool) {
			return func(k string) (string, bool) {
				v, ok := vals[k]
				return v, ok
			}
		}

		t.Run("flag_beats_database_url_postgres_env_and_env_file", func(t *testing.T) {
			got, err := ResolveDSN(
				"postgres://flag@127.0.0.1:5432/flagdb",
				envFile,
				DialectPostgres,
				lookup(map[string]string{
					"DATABASE_URL":  "postgres://env@127.0.0.1:5432/envdb",
					"POSTGRES_HOST": "10.0.0.1",
				}),
			)
			if err != nil {
				t.Fatalf("ResolveDSN: %v", err)
			}
			if got != "postgres://flag@127.0.0.1:5432/flagdb" {
				t.Errorf("got %q, want flag DSN", got)
			}
		})

		t.Run("database_url_env_beats_postgres_env_and_env_file", func(t *testing.T) {
			got, err := ResolveDSN(
				"",
				envFile,
				DialectPostgres,
				lookup(map[string]string{
					"DATABASE_URL":  "postgres://env@127.0.0.1:5432/envdb",
					"POSTGRES_HOST": "10.0.0.1",
				}),
			)
			if err != nil {
				t.Fatalf("ResolveDSN: %v", err)
			}
			if got != "postgres://env@127.0.0.1:5432/envdb" {
				t.Errorf("got %q, want DATABASE_URL", got)
			}
		})

		t.Run("caller_postgres_env_overrides_env_file_and_escapes_credentials", func(t *testing.T) {
			got, err := ResolveDSN(
				"",
				envFile,
				DialectPostgres,
				lookup(map[string]string{
					"POSTGRES_HOST":     "10.1.2.3",
					"POSTGRES_PORT":     "5439",
					"POSTGRES_USER":     "user@acme",
					"POSTGRES_PASSWORD": "p#ss%1/a:b@c?d",
					"POSTGRES_DB":       "callerdb",
					"POSTGRES_SSLMODE":  "require",
				}),
			)
			if err != nil {
				t.Fatalf("ResolveDSN: %v", err)
			}
			want := "postgres://user%40acme:p%23ss%251%2Fa%3Ab%40c%3Fd@10.1.2.3:5439/callerdb?sslmode=require"
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
			if _, err := url.Parse(got); err != nil {
				t.Errorf("resolved DSN failed url.Parse: %v", err)
			}
		})

		t.Run("partial_caller_postgres_env_merges_with_env_file_host_local", func(t *testing.T) {
			got, err := ResolveDSN(
				"",
				envFile,
				DialectPostgres,
				lookup(map[string]string{
					"POSTGRES_PORT":     "5440",
					"POSTGRES_PASSWORD": "override#pass",
				}),
			)
			if err != nil {
				t.Fatalf("ResolveDSN: %v", err)
			}
			want := "postgres://fileuser:override%23pass@127.0.0.1:5440/filedb?sslmode=disable"
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})

		t.Run("env_file_postgres_keys_used_with_escaping_and_127_0_0_1", func(t *testing.T) {
			got, err := ResolveDSN("", envFile, DialectPostgres, lookup(nil))
			if err != nil {
				t.Fatalf("ResolveDSN: %v", err)
			}
			want := "postgres://fileuser:file%23pass%251@127.0.0.1:5438/filedb?sslmode=disable"
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})

		t.Run("caller_postgres_env_succeeds_when_fallback_env_file_does_not_exist", func(t *testing.T) {
			missingEnvFile := filepath.Join(t.TempDir(), "config", "staging.env")
			got, err := ResolveDSN(
				"",
				missingEnvFile,
				DialectPostgres,
				lookup(map[string]string{
					"POSTGRES_HOST":     "db.staging.internal",
					"POSTGRES_PORT":     "5432",
					"POSTGRES_USER":     "hugo_staging",
					"POSTGRES_PASSWORD": "st@g#ing%1",
					"POSTGRES_DB":       "hugo",
					"POSTGRES_SSLMODE":  "require",
				}),
			)
			if err != nil {
				t.Fatalf("ResolveDSN with caller POSTGRES_* and missing env file failed: %v", err)
			}
			want := "postgres://hugo_staging:st%40g%23ing%251@db.staging.internal:5432/hugo?sslmode=require"
			if got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})

		t.Run("missing_env_file_fails_when_no_caller_env_vars_set", func(t *testing.T) {
			missingEnvFile := filepath.Join(t.TempDir(), "config", "staging.env")
			if _, err := ResolveDSN("", missingEnvFile, DialectPostgres, lookup(nil)); err == nil {
				t.Errorf("expected error when envFile does not exist and no caller env vars are set")
			}
		})

		t.Run("sqlite_ignores_postgres_vars_and_fails_closed_without_dsn", func(t *testing.T) {
			if _, err := ResolveDSN("", "", DialectSQLite, lookup(map[string]string{
				"POSTGRES_HOST": "127.0.0.1",
			})); err == nil {
				t.Errorf("expected error for sqlite without --dsn or DATABASE_URL")
			}
		})

		t.Run("postgres_fails_closed_without_any_source", func(t *testing.T) {
			if _, err := ResolveDSN("", "", DialectPostgres, lookup(nil)); err == nil {
				t.Errorf("expected error when no DSN, env vars, or env file are configured")
			}
		})

		t.Run("parse_env_file_delegates_to_secrets_env_inline_comments_and_escaped_quotes", func(t *testing.T) {
			dotenvPath := filepath.Join(t.TempDir(), "canonical.env")
			content := strings.Join([]string{
				"# Leading comment",
				`export POSTGRES_USER='quoted_user' # trailing comment after single quotes`,
				`POSTGRES_DB=hugo_canon # inline comment after whitespace`,
				`POSTGRES_PASSWORD="pass \"quoted\" \\\\ #kept" # trailing comment after double quotes`,
				`POSTGRES_PORT=5437`,
				`UNREPLACED_SECRET=__GENERATE_HEX32__`,
			}, "\n") + "\n"
			if err := os.WriteFile(dotenvPath, []byte(content), 0o600); err != nil {
				t.Fatalf("write canonical.env: %v", err)
			}

			parsed, err := ParseEnvFile(dotenvPath)
			if err != nil {
				t.Fatalf("ParseEnvFile: %v", err)
			}
			if parsed["POSTGRES_USER"] != "quoted_user" {
				t.Errorf("POSTGRES_USER = %q, want quoted_user", parsed["POSTGRES_USER"])
			}
			if parsed["POSTGRES_DB"] != "hugo_canon" {
				t.Errorf("POSTGRES_DB = %q, want hugo_canon", parsed["POSTGRES_DB"])
			}
			if wantPass := `pass "quoted" \\ #kept`; parsed["POSTGRES_PASSWORD"] != wantPass {
				t.Errorf("POSTGRES_PASSWORD = %q, want %q", parsed["POSTGRES_PASSWORD"], wantPass)
			}
			if _, ok := parsed["UNREPLACED_SECRET"]; ok {
				t.Errorf("expected __GENERATE_HEX32__ placeholder to be omitted, got %q", parsed["UNREPLACED_SECRET"])
			}

			gotDSN, err := ResolveDSN("", dotenvPath, DialectPostgres, lookup(nil))
			if err != nil {
				t.Fatalf("ResolveDSN(canonical.env): %v", err)
			}
			u, err := url.Parse(gotDSN)
			if err != nil {
				t.Fatalf("url.Parse(%q): %v", gotDSN, err)
			}
			pw, _ := u.User.Password()
			if u.User.Username() != "quoted_user" || pw != `pass "quoted" \\ #kept` || u.Host != "127.0.0.1:5437" || u.Path != "/hugo_canon" {
				t.Errorf("resolved canonical DSN mismatch: user=%q pw=%q host=%q path=%q", u.User.Username(), pw, u.Host, u.Path)
			}
		})
	})

	t.Run("structured_logging_has_buildinfo_and_no_secrets", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&buf, nil))

		runner, err := OpenBot(ctx, ":memory:", WithLogger(logger))
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		defer runner.Close()

		if _, err := runner.Up(ctx); err != nil {
			t.Fatalf("Up: %v", err)
		}

		var rec map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &rec); err != nil {
			t.Fatalf("decode structured log: %v\nraw=%s", err, buf.String())
		}
		if rec["msg"] != "inf.inf_migrate" {
			t.Errorf("log msg = %v, want inf.inf_migrate", rec["msg"])
		}
		if rec["version"] != buildinfo.FullVersion() {
			t.Errorf("log version = %v, want %q", rec["version"], buildinfo.FullVersion())
		}
		if rec["commit"] != buildinfo.ShortHash() {
			t.Errorf("log commit = %v, want %q", rec["commit"], buildinfo.ShortHash())
		}
		if rec["outcome"] != "applied" {
			t.Errorf("log outcome = %v, want applied", rec["outcome"])
		}
	})

	t.Run("input_validation_and_db_ownership", func(t *testing.T) {
		if _, err := New(DialectSQLite, nil); err == nil {
			t.Errorf("New(nil db) expected error, got nil")
		}

		rawDB, err := sql.Open("sqlite", ":memory:")
		if err != nil {
			t.Fatalf("sql.Open: %v", err)
		}
		defer rawDB.Close()

		if _, err := New(Dialect("mysql"), rawDB); !errors.Is(err, ErrUnsupportedDialect) {
			t.Errorf("New(mysql) err = %v, want ErrUnsupportedDialect", err)
		}
		if _, err := NewBot(rawDB, WithTableName("goose_db_version; DROP TABLE bots")); !errors.Is(err, ErrInvalidTableName) {
			t.Errorf("NewBot(unsafe table) err = %v, want ErrInvalidTableName", err)
		}

		// Borrowed DB via NewBot must remain open after runner.Close().
		borrowed, err := NewBot(rawDB)
		if err != nil {
			t.Fatalf("NewBot: %v", err)
		}
		if err := borrowed.Close(); err != nil {
			t.Fatalf("borrowed.Close: %v", err)
		}
		if err := rawDB.PingContext(ctx); err != nil {
			t.Errorf("caller-owned DB was closed by NewBot runner.Close(): %v", err)
		}

		// Owned DB via OpenBot must be closed by runner.Close().
		owned, err := OpenBot(ctx, ":memory:")
		if err != nil {
			t.Fatalf("OpenBot: %v", err)
		}
		if err := owned.Close(); err != nil {
			t.Fatalf("owned.Close: %v", err)
		}
		if err := owned.sqlDB.PingContext(ctx); err == nil {
			t.Errorf("expected owned DB to be closed after Close()")
		}
	})

	t.Run("stamped_hugo_cloud_version_matches_make_version", func(t *testing.T) {
		root := repoRoot(t)
		makeCmd := exec.Command("make", "--no-print-directory", "version")
		makeCmd.Dir = root
		wantBytes, err := makeCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("make version failed: %v\n%s", err, wantBytes)
		}
		wantVersion := strings.TrimSpace(string(wantBytes))

		ldCmd := exec.Command(filepath.Join(root, "scripts", "buildinfo.sh"), "--ldflags")
		ldCmd.Dir = root
		ldBytes, err := ldCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("scripts/buildinfo.sh --ldflags failed: %v\n%s", err, ldBytes)
		}

		bin := buildCloudBinary(t, strings.TrimSpace(string(ldBytes)))
		verCmd := exec.Command(bin, "--version")
		gotBytes, err := verCmd.CombinedOutput()
		if err != nil {
			t.Fatalf("hugo-cloud --version failed: %v\n%s", err, gotBytes)
		}
		if got := strings.TrimSpace(string(gotBytes)); got != wantVersion {
			t.Errorf("hugo-cloud --version = %q, want %q", got, wantVersion)
		}
	})
}

func TestOutOfOrderMigrationsPreserveForwardOnlyGuard(t *testing.T) {
	ctx := context.Background()
	dbFile := filepath.Join(t.TempDir(), "out-of-order.db")

	// Phase 1: apply 0001 and 0016 before intermediate migrations 0010 and 0015 exist.
	phase1FS := fstest.MapFS{
		"0001_init.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE base_items (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE base_items;\n"),
		},
		"0016_model_profiles.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE later_items (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE later_items;\n"),
		},
	}
	r1, err := OpenBot(ctx, dbFile, WithFS(phase1FS))
	if err != nil {
		t.Fatalf("OpenBot phase 1: %v", err)
	}
	res1, err := r1.Up(ctx)
	if err != nil {
		_ = r1.Close()
		t.Fatalf("phase 1 Up: %v", err)
	}
	if len(res1.Applied) != 2 || res1.CurrentVersion != 16 || res1.TargetVersion != 16 || res1.Pending != 0 {
		_ = r1.Close()
		t.Fatalf("phase 1 Up = %+v, want 2 applied at 16/16 with 0 pending", res1)
	}
	if err := r1.Close(); err != nil {
		t.Fatalf("close phase 1: %v", err)
	}

	// Phase 2: intermediate migrations 0010 and 0015 arrive later; runner must apply
	// them out-of-order without failing on goose's missing-version check.
	phase2FS := fstest.MapFS{
		"0001_init.sql": phase1FS["0001_init.sql"],
		"0010_browser.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE mid_browser (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE mid_browser;\n"),
		},
		"0015_prod_db.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE mid_proddb (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE mid_proddb;\n"),
		},
		"0016_model_profiles.sql": phase1FS["0016_model_profiles.sql"],
	}
	r2, err := OpenBot(ctx, dbFile, WithFS(phase2FS))
	if err != nil {
		t.Fatalf("OpenBot phase 2: %v", err)
	}
	defer r2.Close()

	stBefore, err := r2.Status(ctx)
	if err != nil {
		t.Fatalf("phase 2 Status before Up: %v", err)
	}
	if stBefore.CurrentVersion != 16 || stBefore.TargetVersion != 16 || stBefore.AppliedCount != 2 || stBefore.PendingCount != 2 {
		t.Fatalf("phase 2 Status before Up = %+v, want current=16 target=16 applied=2 pending=2", stBefore)
	}

	res2, err := r2.Up(ctx)
	if err != nil {
		t.Fatalf("phase 2 Up (out-of-order): %v", err)
	}
	if len(res2.Applied) != 2 || res2.CurrentVersion != 16 || res2.TargetVersion != 16 || res2.Pending != 0 {
		t.Fatalf("phase 2 Up = %+v, want 2 applied (0010, 0015) at 16/16 with 0 pending", res2)
	}
	if res2.Applied[0].Version != 10 || res2.Applied[1].Version != 15 {
		t.Errorf("phase 2 Applied versions = [%d, %d], want [10, 15]", res2.Applied[0].Version, res2.Applied[1].Version)
	}

	// Verify all four tables exist and a subsequent Up is a safe no-op.
	for _, tbl := range []string{"base_items", "mid_browser", "mid_proddb", "later_items"} {
		var name string
		if err := r2.sqlDB.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name=?", tbl).Scan(&name); err != nil {
			t.Errorf("expected table %q after out-of-order Up: %v", tbl, err)
		}
	}
	res3, err := r2.Up(ctx)
	if err != nil {
		t.Fatalf("phase 2 idempotent Up: %v", err)
	}
	if len(res3.Applied) != 0 || res3.Pending != 0 {
		t.Fatalf("phase 2 idempotent Up = %+v, want 0 applied and 0 pending", res3)
	}

	// Forward-only guard still rejects a DB version strictly greater than target.
	if _, err := r2.sqlDB.ExecContext(ctx, "INSERT INTO goose_db_version (version_id, is_applied) VALUES (99, 1)"); err != nil {
		t.Fatalf("seed future version: %v", err)
	}
	if _, _, err := r2.Check(ctx); !errors.Is(err, ErrSchemaNewer) {
		t.Fatalf("Check with version 99 err = %v, want ErrSchemaNewer", err)
	}
}

func sqliteTotalChanges(t *testing.T, ctx context.Context, db *sql.DB) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRowContext(ctx, "SELECT total_changes()").Scan(&n); err != nil {
		t.Fatalf("total_changes: %v", err)
	}
	return n
}

type stubExistsConnector struct {
	onQuery func(query string, args []driver.NamedValue) bool
}

func (c *stubExistsConnector) Connect(context.Context) (driver.Conn, error) {
	return &stubExistsConn{onQuery: c.onQuery}, nil
}

func (c *stubExistsConnector) Driver() driver.Driver { return nil }

type stubExistsConn struct {
	onQuery func(query string, args []driver.NamedValue) bool
}

func (c *stubExistsConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *stubExistsConn) Close() error                        { return nil }
func (c *stubExistsConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (c *stubExistsConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	val := c.onQuery(query, args)
	return &stubBoolRows{val: val}, nil
}

type stubBoolRows struct {
	val  bool
	done bool
}

func (r *stubBoolRows) Columns() []string { return []string{"exists"} }
func (r *stubBoolRows) Close() error      { return nil }
func (r *stubBoolRows) Next(dest []driver.Value) error {
	if r.done {
		return io.EOF
	}
	r.done = true
	dest[0] = r.val
	return nil
}

// TestOutOfOrderMigrationsApplyCleanly verifies that Runner passes
// goose.WithAllowOutofOrder(true) so higher-numbered parallel migrations
// (e.g. 0017 / bot/0007) apply cleanly both before and after intermediate
// migrations (0011..0016 / bot/0004..0006) are introduced.
func TestOutOfOrderMigrationsApplyCleanly(t *testing.T) {
	ctx := context.Background()

	sqlDB, err := openSQLite(ctx, ":memory:")
	if err != nil {
		t.Fatalf("openSQLite: %v", err)
	}
	defer sqlDB.Close()

	// Phase 1: apply versions 1, 3, and 7 (leaving 4..6 for parallel branches).
	fsPhase1 := fstest.MapFS{
		"0001_init.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE items (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE items;\n"),
		},
		"0003_browser.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE browser_state (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE browser_state;\n"),
		},
		"0007_local_usage.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE local_usage_events (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE local_usage_events;\n"),
		},
	}

	r1, err := NewBot(sqlDB, WithFS(fsPhase1))
	if err != nil {
		t.Fatalf("NewBot phase 1: %v", err)
	}
	res1, err := r1.Up(ctx)
	if err != nil {
		t.Fatalf("phase 1 Up: %v", err)
	}
	if len(res1.Applied) != 3 || res1.CurrentVersion != 7 || res1.TargetVersion != 7 || res1.Pending != 0 {
		t.Fatalf("phase 1 Up unexpected: %+v", res1)
	}

	// Phase 2: intermediate migrations 4, 5, 6 merge later; runner must apply them cleanly.
	fsPhase2 := fstest.MapFS{
		"0001_init.sql":    fsPhase1["0001_init.sql"],
		"0003_browser.sql": fsPhase1["0003_browser.sql"],
		"0004_mid_a.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE mid_a (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE mid_a;\n"),
		},
		"0005_mid_b.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE mid_b (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE mid_b;\n"),
		},
		"0006_mid_c.sql": &fstest.MapFile{
			Data: []byte("-- +goose Up\nCREATE TABLE mid_c (id TEXT PRIMARY KEY);\n-- +goose Down\nDROP TABLE mid_c;\n"),
		},
		"0007_local_usage.sql": fsPhase1["0007_local_usage.sql"],
	}

	r2, err := NewBot(sqlDB, WithFS(fsPhase2))
	if err != nil {
		t.Fatalf("NewBot phase 2: %v", err)
	}
	before2, err := r2.Status(ctx)
	if err != nil {
		t.Fatalf("phase 2 Status before Up: %v", err)
	}
	if before2.AppliedCount != 3 || before2.PendingCount != 3 {
		t.Fatalf("phase 2 Status before Up = applied:%d pending:%d, want applied:3 pending:3",
			before2.AppliedCount, before2.PendingCount)
	}

	res2, err := r2.Up(ctx)
	if err != nil {
		t.Fatalf("phase 2 out-of-order Up failed: %v", err)
	}
	if len(res2.Applied) != 3 || res2.Pending != 0 || res2.CurrentVersion != 7 || res2.TargetVersion != 7 {
		t.Fatalf("phase 2 Up unexpected: %+v", res2)
	}

	// Idempotent re-run applies 0 migrations.
	res3, err := r2.Up(ctx)
	if err != nil {
		t.Fatalf("phase 2 idempotent Up: %v", err)
	}
	if len(res3.Applied) != 0 || res3.Pending != 0 {
		t.Fatalf("phase 2 idempotent Up unexpected: %+v", res3)
	}

	// Confirm every table from both phases exists.
	for _, tbl := range []string{"items", "browser_state", "mid_a", "mid_b", "mid_c", "local_usage_events"} {
		var name string
		if err := sqlDB.QueryRowContext(ctx, "SELECT name FROM sqlite_master WHERE type='table' AND name = ?", tbl).Scan(&name); err != nil {
			t.Errorf("expected table %q after out-of-order Up: %v", tbl, err)
		}
	}
}

// TestCloudMigrations_PostgresIndexExpressionsParenthesized guards against
// PostgreSQL index_elem grammar failures (SQLSTATE 42601) such as bare
// `CASE ... END` expressions inside CREATE [UNIQUE] INDEX column lists, which
// SQLite accepts but PostgreSQL 17 rejects unless wrapped in parentheses.
func TestCloudMigrations_PostgresIndexExpressionsParenthesized(t *testing.T) {
	t.Parallel()

	fsys := db.CloudMigrations()
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		t.Fatalf("read embedded cloud migrations: %v", err)
	}

	splitIndexElems := func(list string) []string {
		var elems []string
		depth := 0
		inQuote := false
		start := 0
		for i := 0; i < len(list); i++ {
			ch := list[i]
			if inQuote {
				if ch == '\'' {
					if i+1 < len(list) && list[i+1] == '\'' {
						i++
						continue
					}
					inQuote = false
				}
				continue
			}
			switch ch {
			case '\'':
				inQuote = true
			case '(':
				depth++
			case ')':
				depth--
			case ',':
				if depth == 0 {
					elems = append(elems, strings.TrimSpace(list[start:i]))
					start = i + 1
				}
			}
		}
		if tail := strings.TrimSpace(list[start:]); tail != "" {
			elems = append(elems, tail)
		}
		return elems
	}

	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		raw, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		// Strip single-line SQL comments and stop at -- +goose Down.
		var upLines []string
		for _, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "-- +goose Down") {
				break
			}
			if idx := strings.Index(line, "--"); idx >= 0 {
				line = line[:idx]
			}
			upLines = append(upLines, line)
		}
		sqlText := strings.Join(upLines, "\n")
		for _, stmt := range strings.Split(sqlText, ";") {
			trimmedStmt := strings.TrimSpace(stmt)
			upperNorm := strings.ToUpper(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(trimmedStmt))
			if !strings.HasPrefix(upperNorm, "CREATE INDEX") && !strings.HasPrefix(upperNorm, "CREATE UNIQUE INDEX") {
				continue
			}
			onIdx := strings.Index(upperNorm, " ON ")
			if onIdx < 0 {
				continue
			}
			rest := trimmedStmt[onIdx+4:]
			openIdx := strings.IndexByte(rest, '(')
			if openIdx < 0 {
				continue
			}
			// Find the matching closing parenthesis for the index column list.
			depth := 0
			inQuote := false
			closeIdx := -1
			for i := openIdx; i < len(rest); i++ {
				ch := rest[i]
				if inQuote {
					if ch == '\'' {
						if i+1 < len(rest) && rest[i+1] == '\'' {
							i++
							continue
						}
						inQuote = false
					}
					continue
				}
				switch ch {
				case '\'':
					inQuote = true
				case '(':
					depth++
				case ')':
					depth--
					if depth == 0 {
						closeIdx = i
					}
				}
				if closeIdx >= 0 {
					break
				}
			}
			if closeIdx < 0 {
				t.Errorf("%s: unmatched parenthesis in CREATE INDEX statement", entry.Name())
				continue
			}
			colList := rest[openIdx+1 : closeIdx]
			for _, elem := range splitIndexElems(colList) {
				elemUpper := strings.ToUpper(strings.TrimSpace(elem))
				if strings.HasPrefix(elemUpper, "CASE ") || strings.HasPrefix(elemUpper, "CASE\t") || strings.HasPrefix(elemUpper, "CASE\n") {
					t.Errorf("%s: PostgreSQL requires parenthesizing CASE expression in CREATE INDEX element: %s", entry.Name(), elem)
				}
			}
		}
	}
}

// TestCloudMigrations_GooseDollarQuotedBlocksAnnotated verifies that every
// PL/pgSQL dollar-quoted (`DO $$ ... $$;`) block in every embedded cloud
// migration is wrapped in `-- +goose StatementBegin` / `-- +goose StatementEnd`
// so goose/v3 never splits on internal semicolons during `hugo-cloud migrate up`.
func TestCloudMigrations_GooseDollarQuotedBlocksAnnotated(t *testing.T) {
	t.Parallel()

	fsys := db.CloudMigrations()
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		t.Fatalf("read embedded cloud migrations: %v", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		raw, err := fs.ReadFile(fsys, entry.Name())
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		inBlock := false
		for lineNum, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(trimmed, "-- +goose StatementBegin"):
				inBlock = true
			case strings.HasPrefix(trimmed, "-- +goose StatementEnd"):
				inBlock = false
			case strings.HasPrefix(trimmed, "--"):
				continue
			case strings.Contains(trimmed, "$$") && !inBlock:
				t.Errorf("%s:%d: dollar-quoted block (`$$`) must be enclosed in `-- +goose StatementBegin` / `-- +goose StatementEnd` for goose/v3", entry.Name(), lineNum+1)
			}
		}
		if inBlock {
			t.Errorf("%s: unclosed `-- +goose StatementBegin` without matching `-- +goose StatementEnd`", entry.Name())
		}
	}
}
