package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

func mapLookup(vals map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) {
		v, ok := vals[k]
		return v, ok
	}
}

func TestResolveMigrateDSNPrecedence(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "local.env")
	if err := os.WriteFile(envFile, []byte("POSTGRES_USER=hugo\nPOSTGRES_PASSWORD=file#pass\nPOSTGRES_DB=hugo\nPOSTGRES_PORT=5432\nDATABASE_URL=postgres://hugo:file#pass@postgres:5432/hugo?sslmode=disable\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	t.Run("flag_wins_over_env_and_file", func(t *testing.T) {
		dsn, err := migrate.ResolveDSN(
			"postgres://flag@127.0.0.1:5432/flagdb",
			envFile,
			migrate.DialectPostgres,
			mapLookup(map[string]string{
				"DATABASE_URL": "postgres://env@postgres:5432/envdb",
				"POSTGRES_DB":  "pgdb",
			}),
		)
		if err != nil {
			t.Fatalf("ResolveDSN: %v", err)
		}
		if dsn != "postgres://flag@127.0.0.1:5432/flagdb" {
			t.Errorf("dsn = %q, want flag value", dsn)
		}
	})

	t.Run("database_url_wins_over_postgres_vars_and_file", func(t *testing.T) {
		dsn, err := migrate.ResolveDSN(
			"",
			envFile,
			migrate.DialectPostgres,
			mapLookup(map[string]string{
				"DATABASE_URL": "postgres://env@postgres:5432/envdb",
				"POSTGRES_DB":  "pgdb",
			}),
		)
		if err != nil {
			t.Fatalf("ResolveDSN: %v", err)
		}
		if dsn != "postgres://env@postgres:5432/envdb" {
			t.Errorf("dsn = %q, want DATABASE_URL", dsn)
		}
	})

	t.Run("postgres_env_vars_beat_env_file_and_escape_credentials", func(t *testing.T) {
		dsn, err := migrate.ResolveDSN(
			"",
			envFile,
			migrate.DialectPostgres,
			mapLookup(map[string]string{
				"POSTGRES_HOST":     "127.0.0.1",
				"POSTGRES_PORT":     "5433",
				"POSTGRES_USER":     "hugo",
				"POSTGRES_PASSWORD": "p@ss:word/1#2%3",
				"POSTGRES_DB":       "hugo_test",
			}),
		)
		if err != nil {
			t.Fatalf("ResolveDSN: %v", err)
		}
		want := "postgres://hugo:p%40ss%3Aword%2F1%232%253@127.0.0.1:5433/hugo_test?sslmode=disable"
		if dsn != want {
			t.Errorf("dsn = %q, want %q", dsn, want)
		}
	})

	t.Run("missing_dsn_fails_closed", func(t *testing.T) {
		if _, err := migrate.ResolveDSN("", "", migrate.DialectPostgres, mapLookup(nil)); err == nil {
			t.Errorf("expected error when no DSN or POSTGRES_* env vars are set")
		}
	})
}

func TestParseMigrateEnvFlags(t *testing.T) {
	subcmd, opts, showHelp, err := parseMigrateArgs([]string{"up", "--env-file", "config/local.env", "--env=local"})
	if err != nil || showHelp {
		t.Fatalf("parseMigrateArgs err=%v showHelp=%v", err, showHelp)
	}
	if subcmd != "up" || opts.envFile != "config/local.env" || opts.envName != "local" {
		t.Errorf("parsed = (%q, %+v), want up with env-file and env", subcmd, opts)
	}
	if got := resolveEnvFile(opts.envFile, opts.envName, mapLookup(nil)); got != "config/local.env" {
		t.Errorf("resolveEnvFile = %q, want config/local.env", got)
	}
	if got := resolveEnvFile("", "dev", mapLookup(nil)); got != filepath.Join("config", "dev.env") {
		t.Errorf("resolveEnvFile('', 'dev') = %q, want config/dev.env", got)
	}
	if got := resolveEnvFile("", "LOCAL", mapLookup(nil)); got != filepath.Join("config", "local.env") {
		t.Errorf("resolveEnvFile('', 'LOCAL') = %q, want config/local.env", got)
	}
	if got := resolveEnvFile("", "dev", mapLookup(map[string]string{"HUGO_ENV_FILE": "/tmp/x.env"})); got != "/tmp/x.env" {
		t.Errorf("resolveEnvFile with HUGO_ENV_FILE = %q, want /tmp/x.env", got)
	}
}

func TestResolveEnvFileDefaultsToExistingLocalEnv(t *testing.T) {
	t.Chdir(t.TempDir())
	if got := resolveEnvFile("", "", mapLookup(nil)); got != "" {
		t.Errorf("resolveEnvFile without config/local.env = %q, want empty", got)
	}
	if got := resolveEnvFile("", "", mapLookup(map[string]string{"HUGO_ENV": "Dev"})); got != "" {
		t.Errorf("resolveEnvFile with missing config/dev.env = %q, want empty", got)
	}

	if err := os.MkdirAll("config", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join("config", "local.env"), []byte("POSTGRES_PORT=5433\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := resolveEnvFile("", "", mapLookup(nil)); got != filepath.Join("config", "local.env") {
		t.Errorf("resolveEnvFile with zero flags = %q, want config/local.env", got)
	}
}

func TestRunCLIVersionAndMigrateCommands(t *testing.T) {
	ctx := context.Background()

	t.Run("version_flag_prints_buildinfo", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runCLI(ctx, []string{"--version"}, &stdout, &stderr, mapLookup(nil))
		if code != 0 {
			t.Fatalf("exit code = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if got, want := strings.TrimSpace(stdout.String()), buildinfo.FullVersion(); got != want {
			t.Errorf("stdout = %q, want %q", got, want)
		}
	})

	t.Run("flags_before_or_after_subcommand", func(t *testing.T) {
		dbFile := filepath.Join(t.TempDir(), "cli.db")

		var stdout, stderr bytes.Buffer
		code := runCLI(ctx, []string{"migrate", "--dialect", "sqlite", "--dsn", dbFile, "up"}, &stdout, &stderr, mapLookup(nil))
		if code != 0 {
			t.Fatalf("migrate up exit code = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "0 pending") {
			t.Errorf("migrate up stdout missing '0 pending': %s", stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		code = runCLI(ctx, []string{"migrate", "status", "--dialect=sqlite", "--dsn=" + dbFile}, &stdout, &stderr, mapLookup(nil))
		if code != 0 {
			t.Fatalf("migrate status exit code = %d, want 0 (stderr=%s)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), "0001  applied  0001_bot.sql") || !strings.Contains(stdout.String(), "0 pending") {
			t.Errorf("migrate status stdout unexpected:\n%s", stdout.String())
		}
	})

	t.Run("env_file_sqlite_fallback_and_caller_env_precedence", func(t *testing.T) {
		tmp := t.TempDir()
		fileDB := filepath.Join(tmp, "from-file.db")
		envDB := filepath.Join(tmp, "from-env.db")
		envFile := filepath.Join(tmp, "test.env")
		if err := os.WriteFile(envFile, []byte("DATABASE_URL="+fileDB+"\n"), 0o600); err != nil {
			t.Fatalf("write env file: %v", err)
		}

		var stdout, stderr bytes.Buffer
		code := runCLI(ctx, []string{"migrate", "up", "--dialect", "sqlite", "--env-file", envFile}, &stdout, &stderr, mapLookup(nil))
		if code != 0 {
			t.Fatalf("migrate up with --env-file failed (code=%d): %s", code, stderr.String())
		}
		if _, err := os.Stat(fileDB); err != nil {
			t.Errorf("expected sqlite DB from --env-file at %s: %v", fileDB, err)
		}

		stdout.Reset()
		stderr.Reset()
		code = runCLI(ctx, []string{"migrate", "up", "--dialect", "sqlite", "--env-file", envFile}, &stdout, &stderr, mapLookup(map[string]string{
			"DATABASE_URL": envDB,
		}))
		if code != 0 {
			t.Fatalf("migrate up with caller DATABASE_URL failed (code=%d): %s", code, stderr.String())
		}
		if _, err := os.Stat(envDB); err != nil {
			t.Errorf("expected caller DATABASE_URL to win over --env-file at %s: %v", envDB, err)
		}
	})

	t.Run("unknown_command_or_subcommand_exits_2", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		if code := runCLI(ctx, []string{"unknown"}, &stdout, &stderr, mapLookup(nil)); code != 2 {
			t.Errorf("unknown command exit code = %d, want 2", code)
		}
		stdout.Reset()
		stderr.Reset()
		if code := runCLI(ctx, []string{"migrate", "down"}, &stdout, &stderr, mapLookup(nil)); code != 2 {
			t.Errorf("unknown migrate subcommand exit code = %d, want 2", code)
		}
	})

	t.Run("argument_errors_never_echo_positional_or_flag_tokens", func(t *testing.T) {
		const secret = "cliPositionalSecret"
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"migrate", "postgres://user:" + secret + "@host/db"}, "error: unknown migrate subcommand (expected: up, status, check)\n"},
			{[]string{"migrate", "postgres://user:" + secret + "@host/db", "up"}, "error: unknown migrate subcommand (expected: up, status, check)\n"},
			{[]string{"migrate", "up", "postgres://user:" + secret + "@host/db"}, "error: unexpected positional arguments (1) for migrate up; pass connection strings via --dsn or DATABASE_URL\n"},
			{[]string{"migrate", "status", "--dialect", "sqlite", secret, "x"}, "error: unexpected positional arguments (2) for migrate status; pass connection strings via --dsn or DATABASE_URL\n"},
			{[]string{"migrate", "up", "--json=" + secret}, "error: invalid migrate flags (run hugo-cloud migrate --help)\n"},
			{[]string{"migrate", "up", "--" + secret + "=x"}, "error: invalid migrate flags (run hugo-cloud migrate --help)\n"},
			{[]string{"migrate", "up", "--dialect", "postgres://user:" + secret + "@host/db"}, "error: migrate: unsupported dialect (valid: postgres, sqlite)\n"},
		} {
			var stdout, stderr bytes.Buffer
			code := runCLI(ctx, tc.args, &stdout, &stderr, mapLookup(nil))
			if code != 2 {
				t.Errorf("runCLI(%q) exit code = %d, want 2", tc.args, code)
			}
			if out := stdout.String() + stderr.String(); strings.Contains(out, secret) {
				t.Errorf("runCLI(%q) echoed a positional or flag token:\n%s", tc.args, out)
			}
			if !strings.HasSuffix(stderr.String(), tc.want) {
				t.Errorf("runCLI(%q) stderr = %q, want suffix %q", tc.args, stderr.String(), tc.want)
			}
		}
	})
}
