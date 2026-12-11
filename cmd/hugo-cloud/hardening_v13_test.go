package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/seed"
)

func TestBugbotV13MigrateImplicitEnvSeedHugoEnvAndHelp(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx := context.Background()
	run := func(args []string, env map[string]string) (int, string, string, int) {
		var stdout, stderr bytes.Buffer
		opened := 0
		code := runCLIWithOpts(ctx, args, &stdout, &stderr, mapLookup(env), cliRuntimeOpts{
			seedStoreFactory: func(context.Context, string) (seed.Store, func() error, error) {
				opened++
				return fakeSeedStore{}, nil, nil
			},
		})
		return code, stdout.String(), stderr.String(), opened
	}

	t.Run("v13_2_missing_implicit_env_file_falls_through_to_secret_manager", func(t *testing.T) {
		backend := &fakeCLIGSMBackend{secrets: map[string]string{"hugo-database-url": "postgres://u:p@db.internal:5432/hugo"}}
		dsn, err := resolveMigrateDSN(ctx, migrateOptions{envName: "dev"}, "postgres", mapLookup(map[string]string{
			"GOOGLE_CLOUD_PROJECT": "demo-proj",
			"HUGO_SECRET_IDS_JSON": `{"DATABASE_URL":"hugo-database-url"}`,
		}), app.WithGSMBackend(backend))
		if err != nil || dsn != "postgres://u:p@db.internal:5432/hugo" {
			t.Errorf("dsn=%q err=%v, want the Secret Manager DATABASE_URL", dsn, err)
		}
	})

	t.Run("v13_2_missing_implicit_env_file_with_whitespace_postgres_password", func(t *testing.T) {
		dsn, err := resolveMigrateDSN(ctx, migrateOptions{envName: "dev"}, "postgres", mapLookup(map[string]string{"POSTGRES_PASSWORD": " "}))
		if err != nil || !strings.HasPrefix(dsn, "postgres://") {
			t.Errorf("dsn=%q err=%v, want a DSN built from caller POSTGRES_*", dsn, err)
		}
	})

	t.Run("v13_2_unresolved_dsn_reports_the_missing_file_as_fixed_text", func(t *testing.T) {
		_, err := resolveMigrateDSN(ctx, migrateOptions{envName: "dev"}, "postgres", mapLookup(map[string]string{"HUGO_ENV": "local"}))
		if err == nil || !errors.Is(err, fs.ErrNotExist) || !strings.HasPrefix(err.Error(), "env file: open ") {
			t.Errorf("err=%v, want the sanitized missing env file error", err)
		}
	})

	t.Run("v13_3_token_shaped_hugo_env_is_refused_without_echo", func(t *testing.T) {
		envFile := filepath.Join(t.TempDir(), "prod.env")
		writeDotenv(t, envFile, "HUGO_ENV=ProdDotenvTok12345678\n")
		for name, tc := range map[string]struct {
			args []string
			env  map[string]string
		}{
			"caller_hugo_env": {[]string{"seed"}, map[string]string{"HUGO_ENV": "ProdCallerTok12345678"}},
			"dotenv_hugo_env": {[]string{"seed", "--env", "local", "--env-file", envFile}, map[string]string{}},
		} {
			code, stdout, stderr, opened := run(tc.args, tc.env)
			out := strings.ToLower(stdout + stderr)
			if code == 0 || opened != 0 || strings.Contains(out, "tok12345678") || !strings.Contains(stderr, "invalid HUGO_ENV value") {
				t.Errorf("%s: exit=%d opened=%d stdout=%q stderr=%q, want the fixed HUGO_ENV refusal", name, code, opened, stdout, stderr)
			}
		}
	})

	t.Run("v13_3_help_migrate_prints_full_usage", func(t *testing.T) {
		code, stdout, stderr, _ := run([]string{"help", "migrate"}, nil)
		var want bytes.Buffer
		printMigrateUsage(&want)
		if code != 0 || stdout != want.String() || stderr != "" {
			t.Errorf("exit=%d stdout=%q stderr=%q, want printMigrateUsage output", code, stdout, stderr)
		}
	})
}
