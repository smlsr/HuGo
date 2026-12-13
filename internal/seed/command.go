package seed

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	secretsgsm "github.com/hugo-ai/hugo/internal/secrets/gsm"
	googlejitstore "github.com/hugo-ai/hugo/internal/store/googlejit"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	errInvalidFlags = errors.New("invalid seed flags (run hugo-cloud seed --help)")
	safeEnvNameRe   = regexp.MustCompile(`^[a-z0-9_-]{1,32}$`)
)

// CommandDeps injects environment, store, filesystem, and logging dependencies
// into the `hugo-cloud seed` cobra command. Zero-value fields default to
// production behavior (os.LookupEnv, Postgres via OpenPostgresStore, and
// seed/manifests on disk).
type CommandDeps struct {
	LookupEnv    func(string) (string, bool)
	Logger       *slog.Logger
	StoreFactory func(ctx context.Context, dsn string) (Store, func() error, error)
	FSFactory    func(dir string) fs.FS
	ManifestsDir string
}

// CheckEnvironmentGuard enforces the production safety rule from docs/spec/SEED.md:
// seeding is allowed by default only in local, dev, and ci environments (or
// when HUGO_ENV is empty, which defaults to local per CONFIG-KEYS.md). Any
// other environment (including prod, production, staging, etc.) requires
// SEED_DEMO=1 explicitly in the process environment.
func CheckEnvironmentGuard(hugoEnv, seedDemo string) error {
	env := strings.ToLower(strings.TrimSpace(hugoEnv))
	if env == "" {
		env = "local"
	}
	switch env {
	case "local", "dev", "ci":
		return nil
	}
	if strings.TrimSpace(seedDemo) == "1" {
		return nil
	}
	if safeEnvNameRe.MatchString(env) {
		return fmt.Errorf("%w (HUGO_ENV=%s)", ErrSeedRefused, env)
	}
	return fmt.Errorf("%w (non-local HUGO_ENV)", ErrSeedRefused)
}

// NewCommand builds the cobra command `hugo-cloud seed [--reset]` ready to be
// mounted onto cmd/hugo-cloud's root cobra command (INF-CLOUD-SKELETON) or
// invoked standalone via make seed.
func NewCommand(deps CommandDeps) *cobra.Command {
	if deps.LookupEnv == nil {
		deps.LookupEnv = os.LookupEnv
	}
	if deps.StoreFactory == nil {
		deps.StoreFactory = func(ctx context.Context, dsn string) (Store, func() error, error) {
			st, err := OpenPostgresStore(ctx, dsn)
			if err != nil {
				return nil, nil, err
			}
			return st, st.Close, nil
		}
	}
	if deps.FSFactory == nil {
		deps.FSFactory = os.DirFS
	}
	defaultDir := strings.TrimSpace(deps.ManifestsDir)
	if defaultDir == "" {
		defaultDir = filepath.Join("seed", "manifests")
	}

	var (
		resetFlag   bool
		dirFlag     string
		dsnFlag     string
		envFlag     string
		envFileFlag string
		asJSONFlag  bool
	)

	cmd := &cobra.Command{
		Use:           "seed",
		Short:         "Load idempotent demo seed manifests into Postgres",
		Long:          "Loads seed/manifests/000-index.yaml in dependency order and upserts every record by natural key. Refuses to run outside local/dev/ci unless SEED_DEMO=1 is set in the process environment.",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return fmt.Errorf("unexpected positional arguments (%d) for seed; pass options via flags or environment variables", len(args))
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			return runSeedCommand(ctx, cmd.OutOrStdout(), deps, seedCLIOptions{
				reset:   resetFlag,
				dir:     dirFlag,
				dsn:     dsnFlag,
				envName: envFlag,
				envFile: envFileFlag,
				asJSON:  asJSONFlag,
			})
		},
	}

	// Never echo raw flag names or values on parse failures, as a mistyped flag
	// may contain credentials or a DSN.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return errInvalidFlags
	})

	cmd.Flags().BoolVar(&resetFlag, "reset", false, "Wipe seeded entities in reverse dependency order before loading manifests")
	cmd.Flags().StringVar(&dirFlag, "dir", defaultDir, "Directory containing 000-index.yaml and numbered seed manifests")
	cmd.Flags().StringVar(&dsnFlag, "dsn", "", "Postgres connection string (overrides DATABASE_URL and POSTGRES_*)")
	cmd.Flags().StringVar(&envFlag, "env", "", "Environment name (local, dev, prod, ...) and fallback config/<env>.env file")
	cmd.Flags().StringVar(&envFileFlag, "env-file", "", "Path to fallback dotenv file (lower precedence than caller env)")
	cmd.Flags().BoolVar(&asJSONFlag, "json", false, "Emit machine-readable JSON output")

	return cmd
}

type seedCLIOptions struct {
	reset   bool
	dir     string
	dsn     string
	envName string
	envFile string
	asJSON  bool
}

type usageError struct{ err error }

func (e usageError) Error() string { return e.err.Error() }
func (e usageError) Unwrap() error { return e.err }

// RunCLI executes the seed cobra command against args, writing output to
// stdout/stderr and returning a process exit code:
//   - 0 on success
//   - 1 on safety guard refusal, manifest validation failure, or store failure
//   - 2 on CLI flag/argument usage errors
func RunCLI(ctx context.Context, args []string, stdout, stderr io.Writer, deps CommandDeps) int {
	cmd := NewCommand(deps)
	cmd.SetContext(ctx)
	cmd.SetArgs(args)
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)

	origArgs := cmd.Args
	cmd.Args = func(c *cobra.Command, a []string) error {
		if err := origArgs(c, a); err != nil {
			return usageError{err: err}
		}
		return nil
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return usageError{err: errInvalidFlags}
	})

	if err := cmd.Execute(); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		var uErr usageError
		if errors.As(err, &uErr) {
			return 2
		}
		return 1
	}
	return 0
}

func runSeedCommand(ctx context.Context, stdout io.Writer, deps CommandDeps, opts seedCLIOptions) error {
	envFile := resolveSeedEnvFile(opts.envFile, opts.envName)

	// Enforce the production safety guard BEFORE resolving DSN or connecting to
	// Postgres. SEED_DEMO is read exclusively from the caller's process
	// environment so a SEED_DEMO=1 line inside config/local.env can never bypass
	// HUGO_ENV=prod. Both --env and caller HUGO_ENV are checked so neither can
	// mask a prod target.
	seedDemo, _ := deps.LookupEnv("SEED_DEMO")
	for _, envVal := range resolveGuardedEnvs(opts.envName, envFile, deps.LookupEnv) {
		if err := CheckEnvironmentGuard(envVal, seedDemo); err != nil {
			logger := resolveLogger(deps.Logger)
			logger.LogAttrs(ctx, slog.LevelWarn, "con.con_seed_fw",
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "refused"),
				slog.String("hugo_env", safeEnvLabel(envVal)),
			)
			return err
		}
	}

	dsn, err := migrate.ResolveDSN(opts.dsn, envFile, migrate.DialectPostgres, deps.LookupEnv)
	if err != nil {
		return err
	}

	store, closeFn, err := deps.StoreFactory(ctx, dsn)
	if err != nil {
		return err
	}
	if closeFn != nil {
		defer func() { _ = closeFn() }()
	}

	runner, err := NewRunner(
		store,
		WithFS(deps.FSFactory(opts.dir)),
		WithLogger(resolveLogger(deps.Logger)),
	)
	if err != nil {
		return err
	}

	effectiveEnv := resolveEffectiveSeedEnv(opts.envName, envFile, deps.LookupEnv)
	lookupWithFile := makeSeedLookup(envFile, deps.LookupEnv)
	baseURL, _ := lookupWithFile("HUGO_BASE_URL")
	gcpProject, _ := lookupWithFile("HUGO_GCP_PROJECT")
	var gsmStore ports.Secrets
	if !googlejitstore.IsLocalOrTestEnv(effectiveEnv) && strings.TrimSpace(gcpProject) != "" {
		if store, gsmErr := secretsgsm.New(secretsgsm.Config{
			Project:      strings.TrimSpace(gcpProject),
			StrictScheme: true,
		}); gsmErr == nil {
			gsmStore = store
		}
	}
	secretsStore := NewSeedSecretStore(lookupWithFile, gsmStore)

	report, err := runner.Run(ctx, RunOptions{
		Reset:      opts.reset,
		Env:        effectiveEnv,
		BaseURL:    strings.TrimSpace(baseURL),
		GCPProject: strings.TrimSpace(gcpProject),
		LookupEnv:  lookupWithFile,
		Secrets:    secretsStore,
	})
	if err != nil {
		return err
	}

	if opts.asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		return enc.Encode(report)
	}

	for _, m := range report.Manifests {
		fmt.Fprintf(stdout, "seed  %-24s  total=%d  changed=%d  unchanged=%d\n", m.Manifest, m.Total, m.Changed, m.Unchanged)
	}
	if report.Reset {
		fmt.Fprintf(stdout, "seed: %d manifest(s), %d row(s) reset, %d row(s) changed\n", len(report.Manifests), report.RowsReset, report.RowsChanged)
	} else {
		fmt.Fprintf(stdout, "seed: %d manifest(s), %d row(s) changed\n", len(report.Manifests), report.RowsChanged)
	}
	return nil
}

func resolveSeedEnvFile(flagEnvFile, flagEnvName string) string {
	if v := strings.TrimSpace(flagEnvFile); v != "" {
		return v
	}
	if v := strings.TrimSpace(flagEnvName); v != "" {
		return filepath.Join("config", v+".env")
	}
	return ""
}

// resolveGuardedEnvs returns the effective environment value(s) that must pass
// CheckEnvironmentGuard. When either --env or caller HUGO_ENV is set, every
// explicitly specified value is checked so neither can silently mask prod.
// When neither is set, it falls back to envFile's HUGO_ENV and finally "local".
func resolveGuardedEnvs(flagEnvName, envFile string, lookupEnv func(string) (string, bool)) []string {
	var envs []string
	if v := strings.TrimSpace(flagEnvName); v != "" {
		envs = append(envs, v)
	}
	if v, ok := lookupEnv("HUGO_ENV"); ok && strings.TrimSpace(v) != "" {
		envs = append(envs, strings.TrimSpace(v))
	}
	if len(envs) > 0 {
		return envs
	}
	if strings.TrimSpace(envFile) != "" {
		if vals, err := migrate.ParseEnvFile(envFile); err == nil {
			if v := strings.TrimSpace(vals["HUGO_ENV"]); v != "" {
				return []string{v}
			}
		}
	}
	return []string{"local"}
}

func resolveEffectiveSeedEnv(flagEnvName, envFile string, lookupEnv func(string) (string, bool)) string {
	if v := strings.TrimSpace(flagEnvName); v != "" {
		return strings.ToLower(v)
	}
	if lookupEnv != nil {
		if v, ok := lookupEnv("HUGO_ENV"); ok && strings.TrimSpace(v) != "" {
			return strings.ToLower(strings.TrimSpace(v))
		}
	}
	if strings.TrimSpace(envFile) != "" {
		if vals, err := migrate.ParseEnvFile(envFile); err == nil {
			if v := strings.TrimSpace(vals["HUGO_ENV"]); v != "" {
				return strings.ToLower(v)
			}
		}
	}
	return "local"
}

func makeSeedLookup(envFile string, lookupEnv func(string) (string, bool)) func(string) (string, bool) {
	var fileVals map[string]string
	if strings.TrimSpace(envFile) != "" {
		if parsed, err := migrate.ParseEnvFile(envFile); err == nil {
			fileVals = parsed
		}
	}
	return func(key string) (string, bool) {
		if lookupEnv != nil {
			if v, ok := lookupEnv(key); ok && strings.TrimSpace(v) != "" {
				return v, true
			}
		}
		if fileVals != nil {
			if v, ok := fileVals[key]; ok && strings.TrimSpace(v) != "" {
				return v, true
			}
		}
		return "", false
	}
}

type seedSecretStore struct {
	lookupEnv func(string) (string, bool)
	gsm       ports.Secrets
}

// NewSeedSecretStore routes `env:<KEY>` secret references strictly to lookupEnv
// and delegates `gsm:<REF>` secret references strictly to gsm so local env refs
// never make network calls to GCP Secret Manager.
func NewSeedSecretStore(lookupEnv func(string) (string, bool), gsm ports.Secrets) ports.Secrets {
	return &seedSecretStore{
		lookupEnv: lookupEnv,
		gsm:       gsm,
	}
}

func (s *seedSecretStore) Get(ctx context.Context, ref string) (string, error) {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return "", err
	}
	switch parsed.Scheme {
	case ports.SecretSchemeEnv:
		if s.lookupEnv == nil {
			return "", ports.ErrNotFound
		}
		val, ok := s.lookupEnv(parsed.Key)
		if !ok || strings.TrimSpace(val) == "" {
			return "", ports.ErrNotFound
		}
		return strings.TrimSpace(val), nil
	case ports.SecretSchemeGSM:
		if s.gsm == nil {
			return "", ports.ErrNotFound
		}
		return s.gsm.Get(ctx, parsed.String())
	default:
		return "", ports.ErrInvalidSecretRef
	}
}

func (s *seedSecretStore) Put(ctx context.Context, ref, value string) error {
	parsed, err := ports.ParseSecretRef(ref)
	if err != nil {
		return err
	}
	if parsed.Scheme == ports.SecretSchemeGSM && s.gsm != nil {
		return s.gsm.Put(ctx, parsed.String(), value)
	}
	return ports.ErrInvalidSecretRef
}

func safeEnvLabel(env string) string {
	low := strings.ToLower(strings.TrimSpace(env))
	if safeEnvNameRe.MatchString(low) {
		return low
	}
	return "non-local"
}

func resolveLogger(logger *slog.Logger) *slog.Logger {
	if logger != nil {
		return logger
	}
	return telemetry.NewLogger(
		"hugo-cloud",
		telemetry.WithLogOutput(io.Discard),
		telemetry.WithDisableOTelLogBridge(),
	)
}
