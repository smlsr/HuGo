package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

// Argument errors are fixed text: a mistyped token may be a DSN or password.
var (
	errUnknownSubcommand = errors.New("unknown migrate subcommand (expected: up, status, check)")
	errInvalidFlags      = errors.New("invalid migrate flags (run hugo-cloud migrate --help)")
	errInvalidEnvName    = errors.New("migrate: invalid --env value (letters, digits, '_' and '-' only)")
)

type migrateOptions struct {
	dsn     string
	envName string
	envFile string
	dialect string
	asJSON  bool
}

// runMigrate executes `hugo-cloud migrate <up|status|check>` using standard
// streams and process environment variables. INF-CLOUD-SKELETON can wire its
// cobra `migrate` command directly to this function.
func runMigrate(ctx context.Context, args []string) error {
	code, err := execMigrate(ctx, args, os.Stdout, os.Stderr, os.LookupEnv)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("migrate exited with code %d", code)
	}
	return nil
}

func runMigrateIO(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	return runMigrateWithOpts(ctx, args, stdout, stderr, lookupEnv)
}

func runMigrateWithOpts(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	lookupEnv func(string) (string, bool),
	loadOpts ...app.LoadOption,
) int {
	code, err := execMigrateWithOpts(ctx, args, stdout, stderr, lookupEnv, loadOpts...)
	if err != nil {
		fmt.Fprintf(stderr, "error: %s\n", app.ScrubError(err))
	}
	return code
}

func execMigrate(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) (int, error) {
	return execMigrateWithOpts(ctx, args, stdout, stderr, lookupEnv)
}

func execMigrateWithOpts(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	lookupEnv func(string) (string, bool),
	loadOpts ...app.LoadOption,
) (int, error) {
	subcmd, opts, showHelp, err := parseMigrateArgs(args)
	if showHelp {
		printMigrateUsage(stdout)
		return 0, nil
	}
	if err != nil {
		printMigrateUsage(stderr)
		return 2, err
	}

	dialect, err := migrate.ParseDialect(opts.dialect)
	if err != nil {
		return 2, err
	}

	dsn, err := resolveMigrateDSN(ctx, opts, dialect, lookupEnv, loadOpts...)
	if err != nil {
		return 1, err
	}

	runner, err := migrate.Open(ctx, dialect, dsn)
	if err != nil {
		return 1, err
	}
	defer func() {
		_ = runner.Close()
	}()

	switch subcmd {
	case "up":
		res, err := runner.Up(ctx)
		if err != nil {
			return 1, err
		}
		if opts.asJSON {
			if err := writeJSON(stdout, res); err != nil {
				return 1, err
			}
			return 0, nil
		}
		for _, m := range res.Applied {
			fmt.Fprintf(stdout, "applied  %04d  %s\n", m.Version, m.Name)
		}
		fmt.Fprintf(
			stdout,
			"migrate up: applied %d migration(s), %d pending (current=%d target=%d)\n",
			len(res.Applied), res.Pending, res.CurrentVersion, res.TargetVersion,
		)
		return 0, nil

	case "status":
		report, err := runner.Status(ctx)
		if err != nil {
			return 1, err
		}
		if opts.asJSON {
			if err := writeJSON(stdout, report); err != nil {
				return 1, err
			}
			return 0, nil
		}
		for _, m := range report.Migrations {
			appliedAt := "-"
			if m.AppliedAt != nil && !m.AppliedAt.IsZero() {
				appliedAt = m.AppliedAt.UTC().Format(time.RFC3339)
			}
			fmt.Fprintf(stdout, "%04d  %-7s  %-30s  %s\n", m.Version, m.State, m.Name, appliedAt)
		}
		fmt.Fprintf(
			stdout,
			"status: current=%d target=%d applied=%d pending=%d (%d pending)\n",
			report.CurrentVersion, report.TargetVersion, report.AppliedCount, report.PendingCount, report.PendingCount,
		)
		return 0, nil

	case "check":
		current, target, err := runner.Check(ctx)
		if err != nil {
			return 1, err
		}
		if opts.asJSON {
			payload := map[string]any{
				"dialect":        dialect,
				"currentVersion": current,
				"targetVersion":  target,
				"ok":             true,
			}
			if err := writeJSON(stdout, payload); err != nil {
				return 1, err
			}
			return 0, nil
		}
		fmt.Fprintf(stdout, "schema ok: current=%d target=%d\n", current, target)
		return 0, nil

	default:
		printMigrateUsage(stderr)
		return 2, errUnknownSubcommand
	}
}

func resolveEnvFile(flagEnvFile, flagEnvName string, lookupEnv func(string) (string, bool)) string {
	return app.ResolveEnvFile(flagEnvFile, flagEnvName, lookupEnv)
}

// resolveMigrateDSN applies the hugo-cloud DSN precedence: --dsn, caller
// DATABASE_URL, caller POSTGRES_*, dotenv gsm: DATABASE_URL, dotenv
// POSTGRES_*, plaintext dotenv DATABASE_URL, then the non-local Secret Manager
// fallback (app.ResolveDatabaseURL), reading the same dotenv file for both.
func resolveMigrateDSN(
	ctx context.Context,
	opts migrateOptions,
	dialect migrate.Dialect,
	lookupEnv func(string) (string, bool),
	loadOpts ...app.LoadOption,
) (string, error) {
	if name := strings.TrimSpace(opts.envName); name != "" && !app.PlainEnvName(name) {
		return "", errInvalidEnvName
	}
	envFile := resolveEnvFile(opts.envFile, opts.envName, lookupEnv)
	// migrate.ResolveDSN reports dotenv errors raw, so the file is read here
	// first and its errors are the fixed text of app.ReadDotenvFile.
	if strings.TrimSpace(opts.dsn) == "" && envFile != "" {
		if _, err := app.ReadDotenvFile(envFile); err != nil {
			hugoEnvFile, _ := lookupEnv("HUGO_ENV_FILE")
			explicit := strings.TrimSpace(opts.envFile) != "" || strings.TrimSpace(hugoEnvFile) != ""
			if explicit || !errors.Is(err, fs.ErrNotExist) || !callerSuppliesDSN(dialect, lookupEnv) {
				return "", err
			}
		}
	}
	if dialect == migrate.DialectSQLite {
		loadOpts = append(loadOpts[:len(loadOpts):len(loadOpts)], app.WithoutPostgresEnvPrecedence())
	}
	dbLookup := app.NewDatabaseURLLookup(ctx, lookupEnv, opts.envName, opts.envFile, loadOpts...)
	dsn, err := migrate.ResolveDSN(opts.dsn, envFile, dialect, dbLookup.Lookup)
	if gsmErr := dbLookup.Err(); gsmErr != nil {
		return "", gsmErr
	}
	return dsn, err
}

// callerSuppliesDSN mirrors when migrate.ResolveDSN tolerates a missing
// config/<env>.env: the caller sets DATABASE_URL, or POSTGRES_* for postgres.
func callerSuppliesDSN(dialect migrate.Dialect, lookupEnv func(string) (string, bool)) bool {
	if v, ok := lookupEnv("DATABASE_URL"); ok && strings.TrimSpace(v) != "" {
		return true
	}
	if dialect != migrate.DialectPostgres {
		return false
	}
	for _, k := range []string{"POSTGRES_HOST", "POSTGRES_PORT", "POSTGRES_USER", "POSTGRES_PASSWORD", "POSTGRES_DB", "POSTGRES_SSLMODE"} {
		if v, ok := lookupEnv(k); ok && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

func parseMigrateArgs(args []string) (string, migrateOptions, bool, error) {
	opts := migrateOptions{dialect: string(migrate.DialectPostgres)}

	var (
		subcmd    string
		flagArgs  []string
		extraArgs []string
	)

	// Allow flags before or after the subcommand (`migrate --dsn ... up` or
	// `migrate up --dsn ...`).
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "-h" || arg == "--help" || arg == "help" {
			return "", opts, true, nil
		}
		if strings.HasPrefix(arg, "-") {
			flagArgs = append(flagArgs, arg)
			if flagTakesValue(arg) && !strings.Contains(arg, "=") && i+1 < len(args) {
				i++
				flagArgs = append(flagArgs, args[i])
			}
			continue
		}
		if subcmd == "" {
			subcmd = arg
		} else {
			extraArgs = append(extraArgs, arg)
		}
	}

	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.dsn, "dsn", "", "Database connection string (overrides DATABASE_URL and POSTGRES_*)")
	fs.StringVar(&opts.envName, "env", "", "Environment name for fallback config/<env>.env file")
	fs.StringVar(&opts.envFile, "env-file", "", "Path to fallback dotenv file (lower precedence than caller env)")
	fs.StringVar(&opts.dialect, "dialect", string(migrate.DialectPostgres), "Database dialect: postgres or sqlite")
	fs.BoolVar(&opts.asJSON, "json", false, "Emit machine-readable JSON output")

	if err := fs.Parse(flagArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return "", opts, true, nil
		}
		return "", opts, false, errInvalidFlags
	}
	switch subcmd {
	case "":
		return "", opts, false, errors.New("missing migrate subcommand (expected: up, status, check)")
	case "up", "status", "check":
	default:
		return "", opts, false, errUnknownSubcommand
	}
	if n := len(extraArgs) + fs.NArg(); n > 0 {
		return "", opts, false, fmt.Errorf("unexpected positional arguments (%d) for migrate %s; pass connection strings via --dsn or DATABASE_URL", n, subcmd)
	}
	return subcmd, opts, false, nil
}

func flagTakesValue(arg string) bool {
	name := strings.TrimLeft(arg, "-")
	switch name {
	case "dsn", "dialect", "env", "env-file":
		return true
	default:
		return false
	}
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func printMigrateUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: hugo-cloud migrate <up|status|check> [--dsn <dsn>] [--env <name>] [--env-file <path>] [--dialect postgres|sqlite] [--json]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Subcommands:")
	fmt.Fprintln(w, "  up       Apply all pending embedded migrations (refuses newer schema with exit 1)")
	fmt.Fprintln(w, "  status   Report applied and pending migrations (refuses newer schema with exit 1)")
	fmt.Fprintln(w, "  check    Verify database schema is not newer than this build without mutating")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "DSN precedence: --dsn > DATABASE_URL > caller POSTGRES_* env > dotenv gsm: DATABASE_URL > dotenv POSTGRES_* > dotenv DATABASE_URL > Secret Manager (non-local env)")
	fmt.Fprintln(w, "Dotenv file: --env-file > HUGO_ENV_FILE > config/<--env>.env > config/<HUGO_ENV or local>.env (if present)")
}
