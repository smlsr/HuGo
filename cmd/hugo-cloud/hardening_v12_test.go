package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hugo-ai/hugo/internal/seed"
)

func TestBugbotV12MigrateDotenvEnvAndSeedPositional(t *testing.T) {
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
	badEnv := filepath.Join(t.TempDir(), "bad.env")
	writeDotenv(t, badEnv, "sk_live_MigKeyTok=\"unterminated\n")
	if err := os.MkdirAll("config", 0o755); err != nil {
		t.Fatal(err)
	}
	writeDotenv(t, filepath.Join("config", "dev.env"), "OK=1\nsk_live_ImplicitKeyTok=\"unterminated\n")

	t.Run("v12_3_migrate_dotenv_errors_are_fixed_text_even_with_caller_postgres", func(t *testing.T) {
		pg := map[string]string{"HUGO_ENV": "local", "POSTGRES_HOST": "127.0.0.1"}
		for name, tc := range map[string]struct {
			args []string
			env  map[string]string
			want string
		}{
			"explicit_env_file": {[]string{"migrate", "status", "--env-file", badEnv}, pg, "env file: invalid line 1"},
			"hugo_env_file":     {[]string{"migrate", "status"}, map[string]string{"HUGO_ENV": "local", "POSTGRES_HOST": "127.0.0.1", "HUGO_ENV_FILE": badEnv}, "env file: invalid line 1"},
			"implicit_env_file": {[]string{"migrate", "status", "--env", "dev"}, pg, "env file: invalid line 2"},
			"missing_explicit":  {[]string{"migrate", "status", "--env-file", filepath.Join(t.TempDir(), "sk_live_MissingPathTok1234.env")}, pg, "env file: open \"[REDACTED]\""},
		} {
			code, stdout, stderr, _ := run(tc.args, tc.env)
			out := stdout + stderr
			if code != 1 || !strings.Contains(stderr, tc.want) || strings.Contains(out, "KeyTok") || strings.Contains(out, "MissingPathTok") {
				t.Errorf("%s: exit=%d stdout=%q stderr=%q, want exit 1 with %q", name, code, stdout, stderr, tc.want)
			}
		}
	})

	t.Run("v12_3_token_like_env_is_refused_before_lowercasing", func(t *testing.T) {
		for _, args := range [][]string{
			{"migrate", "status", "--env", "ProdSecretTok12345678"},
			{"seed", "--env", "ProdSecretTok12345678"},
		} {
			code, stdout, stderr, opened := run(args, map[string]string{"HUGO_ENV": "local", "POSTGRES_HOST": "127.0.0.1"})
			out := strings.ToLower(stdout + stderr)
			if code == 0 || opened != 0 || strings.Contains(out, "prodsecrettok") || !strings.Contains(stderr, "invalid --env value") {
				t.Errorf("%v: exit=%d opened=%d stdout=%q stderr=%q, want the fixed --env refusal", args, code, opened, stdout, stderr)
			}
		}
		if _, err := resolveMigrateDSN(ctx, migrateOptions{envName: "staging"}, "postgres", mapLookup(map[string]string{"POSTGRES_HOST": "10.0.0.1"})); err != nil {
			t.Errorf("plain --env with a missing config/staging.env and caller POSTGRES_* must still resolve: %v", err)
		}
	})

	t.Run("v12_3_seed_positional_args_are_usage_errors_before_prechecks", func(t *testing.T) {
		for _, args := range [][]string{
			{"seed", "extra"},
			{"seed", "--env-file", filepath.Join(t.TempDir(), "missing.env"), "PositionalSecretTok"},
			{"seed", "--env", "prod", "--reset", "x"},
		} {
			code, stdout, stderr, opened := run(args, map[string]string{"HUGO_ENV": "prod"})
			if code != 2 || opened != 0 || strings.Contains(stdout+stderr, "PositionalSecretTok") ||
				!strings.Contains(stderr, "unexpected positional arguments") || strings.Contains(stderr, "[REDACTED]") || strings.Contains(stderr, "refused") {
				t.Errorf("%v: exit=%d opened=%d stdout=%q stderr=%q, want usage exit 2 before any precheck or guard", args, code, opened, stdout, stderr)
			}
		}
	})
}
