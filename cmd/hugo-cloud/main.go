package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/seed"
	"github.com/hugo-ai/hugo/internal/store/migrate"
)

type cliUsageError struct {
	msg string
}

func (e *cliUsageError) Error() string {
	return e.msg
}

type cliExitError struct {
	code int
	msg  string
}

func (e *cliExitError) Error() string {
	return e.msg
}

type cliRuntimeOpts struct {
	appOpts          []app.Option
	loadOpts         []app.LoadOption
	disableAutoDeps  bool
	listener         net.Listener
	healthClient     *http.Client
	seedStoreFactory func(ctx context.Context, dsn string) (seed.Store, func() error, error)
}

type seedRuntimeKey struct{}

type seedRuntime struct {
	dbLookup     *app.DatabaseURLLookup
	storeFactory func(ctx context.Context, dsn string) (seed.Store, func() error, error)
}

func seedCommandDeps(ctx context.Context, lookupEnv func(string) (string, bool)) seed.CommandDeps {
	var rt seedRuntime
	if ctx != nil {
		if v, ok := ctx.Value(seedRuntimeKey{}).(seedRuntime); ok {
			rt = v
		}
	}
	dbLookup := rt.dbLookup
	if dbLookup == nil {
		dbLookup = app.NewDatabaseURLLookup(ctx, lookupEnv, "", "")
	}
	return seed.CommandDeps{
		LookupEnv: seedDemoLookup(dbLookup.Lookup),
		StoreFactory: func(sctx context.Context, dsn string) (seed.Store, func() error, error) {
			if err := dbLookup.Err(); err != nil {
				return nil, nil, errors.New(app.ScrubError(err))
			}
			if rt.storeFactory != nil {
				st, closeFn, err := rt.storeFactory(sctx, dsn)
				if err != nil {
					// An injected factory's text is backend output, like a secret
					// store's, so only a fixed reason is reported.
					return nil, nil, errors.New("seed: open store failed")
				}
				return st, closeFn, nil
			}
			st, err := seed.OpenPostgresStore(sctx, dsn)
			if err != nil {
				return nil, nil, errors.New(app.ScrubError(err))
			}
			return st, st.Close, nil
		},
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	os.Exit(runCLI(ctx, os.Args[1:], os.Stdout, os.Stderr, os.LookupEnv))
}

func runCLI(ctx context.Context, args []string, stdout, stderr io.Writer, lookupEnv func(string) (string, bool)) int {
	return runCLIWithOpts(ctx, args, stdout, stderr, lookupEnv, cliRuntimeOpts{})
}

func runCLIWithOpts(
	ctx context.Context,
	args []string,
	stdout, stderr io.Writer,
	lookupEnv func(string) (string, bool),
	rt cliRuntimeOpts,
) int {
	if ctx == nil {
		ctx = context.Background()
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}

	root := newRootCommand(stdout, stderr, lookupEnv, rt)
	root.SetArgs(args)

	err := root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}

	var exitErr *cliExitError
	if errors.As(err, &exitErr) {
		if exitErr.msg != "" {
			_, _ = fmt.Fprintf(stderr, "error: %s\n", exitErr.msg)
		}
		return exitErr.code
	}

	var usageErr *cliUsageError
	if errors.As(err, &usageErr) {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", usageErr.msg)
		return 2
	}

	if errors.Is(err, app.ErrInvalidRole) {
		_, _ = fmt.Fprintf(stderr, "error: %s\n", app.ErrInvalidRole.Error())
		return 2
	}

	_, _ = fmt.Fprintf(stderr, "error: %s\n", app.ScrubError(err))
	return 1
}

func newRootCommand(
	stdout, stderr io.Writer,
	lookupEnv func(string) (string, bool),
	rt cliRuntimeOpts,
) *cobra.Command {
	var (
		showVersion     bool
		healthcheck     bool
		healthcheckPath string
		healthcheckURL  string
		expectService   string
		expectVersion   string
		rootListen      string
	)

	root := &cobra.Command{
		Use:                "hugo-cloud",
		Short:              "HUGO cloud control plane binary (api, hub, scheduler, worker, migrate, seed)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		CompletionOptions:  cobra.CompletionOptions{DisableDefaultCmd: true},
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &cliUsageError{
					msg: fmt.Sprintf("unknown command (%d unexpected arguments; valid commands: serve, migrate, seed, version)", len(args)),
				}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if showVersion {
				_, _ = fmt.Fprintln(stdout, buildinfo.FullVersion())
				return nil
			}
			if healthcheck {
				return runHealthcheck(cmd.Context(), healthcheckOpts{
					url:           healthcheckURL,
					path:          healthcheckPath,
					listenAddr:    rootListen,
					expectService: expectService,
					expectVersion: expectVersion,
					client:        rt.healthClient,
				}, stdout, lookupEnv)
			}
			if strings.TrimSpace(rootListen) != "" {
				return serveLegacyHealth(cmd.Context(), rootListen, rt.listener)
			}
			return cmd.Help()
		},
	}

	root.SetOut(stdout)
	root.SetErr(stderr)
	root.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &cliUsageError{msg: "invalid flags (run hugo-cloud --help)"}
	})

	root.Flags().BoolVar(&showVersion, "version", false, "Print full 5-part build version and exit")
	root.Flags().BoolVar(&healthcheck, "healthcheck", false, "Probe local /healthz or /readyz endpoint and exit 0 when healthy")
	root.Flags().StringVar(&healthcheckPath, "healthcheck-path", "/healthz", "Path to probe with --healthcheck")
	root.Flags().StringVar(&healthcheckURL, "healthcheck-url", "", "Full URL override for --healthcheck")
	root.Flags().StringVar(&expectService, "expect-service", "", "Assert JSON service field during --healthcheck")
	root.Flags().StringVar(&expectVersion, "expect-version", "", "Assert X-Hugo-Version and JSON version field during --healthcheck")
	root.Flags().StringVar(&rootListen, "listen", "", "Listen address for bootstrap health-only mode")

	root.AddCommand(
		newServeCommand(stdout, stderr, lookupEnv, rt),
		newMigrateCommand(stdout, stderr, lookupEnv, rt),
		newSeedCommand(stdout, stderr, lookupEnv, rt),
		newVersionCommand(stdout, stderr),
	)
	root.SetHelpCommand(newSafeHelpCommand(root, stdout, stderr))

	return root
}

func newSafeHelpCommand(root *cobra.Command, stdout, stderr io.Writer) *cobra.Command {
	helpCmd := &cobra.Command{
		Use:                "help [command]",
		Short:              "Help about any command",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		RunE: func(_ *cobra.Command, args []string) error {
			if len(args) == 0 {
				return root.Help()
			}
			target, rest, err := root.Find(args)
			if err != nil || target == nil || len(rest) > 0 {
				return &cliUsageError{
					msg: fmt.Sprintf("unknown help topic (%d arguments; valid commands: serve, migrate, seed, version)", len(args)),
				}
			}
			return target.Help()
		},
	}
	helpCmd.SetOut(stdout)
	helpCmd.SetErr(stderr)
	helpCmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &cliUsageError{msg: "invalid help flags (run hugo-cloud --help)"}
	})
	return helpCmd
}

func newServeCommand(
	stdout, stderr io.Writer,
	lookupEnv func(string) (string, bool),
	rt cliRuntimeOpts,
) *cobra.Command {
	var flags app.ConfigFlags

	cmd := &cobra.Command{
		Use:                "serve",
		Short:              "Run a hugo-cloud process role (api, hub, scheduler, worker)",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &cliUsageError{
					msg: fmt.Sprintf("unexpected positional arguments (%d) for serve (valid roles: api, hub, scheduler, worker)", len(args)),
				}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, secretsStore, err := app.LoadConfigWithOptions(cmd.Context(), flags, lookupEnv, rt.loadOpts...)
			if err != nil {
				return err
			}

			opts := make([]app.Option, 0, len(rt.appOpts)+3)
			opts = append(opts,
				app.WithSecrets(secretsStore),
				app.WithRegistrations(registrations...),
				app.WithAutoDeps(!rt.disableAutoDeps),
			)
			opts = append(opts, rt.appOpts...)

			application, err := app.New(cmd.Context(), cfg, opts...)
			if err != nil {
				return err
			}

			if rt.listener != nil {
				return application.ServeListener(cmd.Context(), rt.listener)
			}
			return application.Serve(cmd.Context())
		},
	}

	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &cliUsageError{msg: "invalid serve flags (run hugo-cloud serve --help)"}
	})

	cmd.Flags().StringVar(&flags.Role, "role", "", "Process role to run: api, hub, scheduler, or worker (or HUGO_ROLE)")
	cmd.Flags().StringVar(&flags.ListenAddr, "listen", "", "HTTP listen address (default :8080 or LISTEN_ADDR)")
	cmd.Flags().StringVar(&flags.EnvName, "env", "", "Environment name (local, dev, staging, prod)")
	cmd.Flags().StringVar(&flags.EnvFile, "env-file", "", "Optional path to a .env configuration file")

	return cmd
}

func newMigrateCommand(stdout, stderr io.Writer, lookupEnv func(string) (string, bool), rt cliRuntimeOpts) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "migrate [up|status|check]",
		Short:              "Apply, inspect, or verify cloud database migrations",
		DisableFlagParsing: true,
		SilenceErrors:      true,
		SilenceUsage:       true,
		RunE: func(cmd *cobra.Command, args []string) error {
			code := runMigrateWithOpts(cmd.Context(), args, stdout, stderr, lookupEnv, rt.loadOpts...)
			if code != 0 {
				return &cliExitError{code: code}
			}
			return nil
		},
	}
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetHelpFunc(func(*cobra.Command, []string) { printMigrateUsage(stdout) })
	return cmd
}

func newSeedCommand(stdout, stderr io.Writer, lookupEnv func(string) (string, bool), rt cliRuntimeOpts) *cobra.Command {
	var (
		reset   bool
		envName string
		envFile string
	)

	cmd := &cobra.Command{
		Use:                "seed",
		Short:              "Load idempotent demo seed manifests into Postgres",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		DisableFlagParsing: seedRunner != nil,
		Args: func(_ *cobra.Command, args []string) error {
			if seedRunner != nil {
				return nil
			}
			if len(args) > 0 {
				return &cliUsageError{
					msg: fmt.Sprintf("unexpected positional arguments (%d) for seed", len(args)),
				}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if seedRunner != nil {
				flags := parseSeedFlags(args)
				if flags.parseErr != nil || flags.help {
					// internal/seed prints help or a fixed flag or positional
					// argument error and exits 0 or 2 before any guard, Secret
					// Manager or database call.
					seedStderr := app.NewScrubWriter(stderr)
					code := seedRunner(cmd.Context(), args, stdout, seedStderr, seedDemoLookup(lookupEnv))
					_ = seedStderr.Flush()
					if code != 0 {
						return &cliExitError{code: code}
					}
					return nil
				}
				seedEnv, seedEnvFile := flags.env, strings.TrimSpace(flags.envFile)
				if flags.envSet && !app.PlainEnvName(seedEnv) {
					return errors.New("seed: invalid --env value (letters, digits, '_' and '-' only)")
				}
				if callerEnv, _ := lookupEnv("HUGO_ENV"); !flags.envSet && strings.TrimSpace(callerEnv) != "" && !app.PlainEnvName(strings.TrimSpace(callerEnv)) {
					return errSeedInvalidHugoEnv
				}
				if err := precheckSeedPaths(flags, seedEnv, lookupEnv); err != nil {
					return err
				}
				if err := guardSeedDotenvEnv(flags, seedEnv, seedEnvFile, lookupEnv); err != nil {
					return err
				}
				args = seedArgsWithEnvFile(args, seedEnv, seedEnvFile, lookupEnv)
				dbLookup := app.NewDatabaseURLLookup(cmd.Context(), lookupEnv, seedEnv, seedEnvFile, rt.loadOpts...)
				seedCtx := context.WithValue(cmd.Context(), seedRuntimeKey{}, seedRuntime{
					dbLookup:     dbLookup,
					storeFactory: rt.seedStoreFactory,
				})
				seedStderr := app.NewScrubWriter(stderr)
				code := seedRunner(seedCtx, args, stdout, seedStderr, seedDemoLookup(dbLookup.Lookup))
				_ = seedStderr.Flush()
				if code != 0 {
					return &cliExitError{code: code}
				}
				return nil
			}
			env := strings.ToLower(strings.TrimSpace(envName))
			if env == "" {
				if v, ok := lookupEnv("HUGO_ENV"); ok {
					env = strings.ToLower(strings.TrimSpace(v))
				}
			}
			seedDemo, _ := lookupEnv("SEED_DEMO")
			if (env == "prod" || env == "production") && strings.TrimSpace(seedDemo) != "1" && !strings.EqualFold(strings.TrimSpace(seedDemo), "true") {
				return errors.New("seed refused in prod without SEED_DEMO=1")
			}
			_ = reset
			_ = envFile
			return errors.New("seed runner not wired yet (ticket: CON-SEED-FW)")
		},
	}

	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &cliUsageError{msg: "invalid seed flags (run hugo-cloud seed --help)"}
	})

	if seedRunner == nil {
		cmd.Flags().BoolVar(&reset, "reset", false, "Reset seed state before applying (non-prod only)")
		cmd.Flags().StringVar(&envName, "env", "", "Environment name (local, dev, staging, prod)")
		cmd.Flags().StringVar(&envFile, "env-file", "", "Optional path to a .env configuration file")
	} else {
		cmd.SetHelpFunc(func(c *cobra.Command, _ []string) {
			_ = seedRunner(c.Context(), []string{"--help"}, stdout, stderr, lookupEnv)
		})
	}

	return cmd
}

// seedArgsWithEnvFile prepends --env-file when app.ResolveEnvFile picks a
// different dotenv file (HUGO_ENV_FILE, a lowercased --env, or an existing
// config/<HUGO_ENV or local>.env) than internal/seed would, so seed's
// migrate.ResolveDSN reads the same file as the DATABASE_URL lookup.
func seedArgsWithEnvFile(args []string, seedEnv, seedEnvFile string, lookupEnv func(string) (string, bool)) []string {
	if seedEnvFile != "" || (seedEnv != "" && !app.PlainEnvName(seedEnv)) {
		return args
	}
	path := app.ResolveEnvFile("", seedEnv, lookupEnv)
	if path == "" || (seedEnv != "" && path == filepath.Join("config", seedEnv+".env")) {
		return args
	}
	return append([]string{"--env-file", path}, args...)
}

var errSeedPathIsDir = errors.New("is a directory")

// errSeedPositionalArgs routes positional arguments to internal/seed, which
// rejects them with a usage error, before any path check or guard.
var errSeedPositionalArgs = errors.New("unexpected positional arguments")

// errSeedInvalidHugoEnv refuses a caller or dotenv HUGO_ENV that is not a
// plain name before seed's guard would echo it.
var errSeedInvalidHugoEnv = errors.New("seed: invalid HUGO_ENV value (letters, digits, '_' and '-' only)")

// seedFlags is internal/seed's flag set as parsed by pflag. Values are kept
// as given; *Set records whether a flag appeared at all, even with an empty
// value.
type seedFlags struct {
	env, envFile, dir          string
	envSet, envFileSet, dirSet bool
	reset, help                bool
	parseErr                   error
}

// parseSeedFlags parses args with the same flags internal/seed.NewCommand
// defines (plus cobra's --help/-h), so last-wins values, "--", shorthand
// and missing-value handling match what seed itself will see.
func parseSeedFlags(args []string) seedFlags {
	var f seedFlags
	fs := pflag.NewFlagSet("seed", pflag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	fs.BoolVar(&f.reset, "reset", false, "")
	fs.StringVar(&f.dir, "dir", "", "")
	fs.String("dsn", "", "")
	fs.StringVar(&f.env, "env", "", "")
	fs.StringVar(&f.envFile, "env-file", "", "")
	fs.Bool("json", false, "")
	help := fs.BoolP("help", "h", false, "")
	if err := fs.Parse(args); err != nil {
		f.parseErr = err
		f.help = errors.Is(err, pflag.ErrHelp)
	}
	if f.parseErr == nil && fs.NArg() > 0 {
		f.parseErr = errSeedPositionalArgs
	}
	f.envSet, f.envFileSet, f.dirSet = fs.Changed("env"), fs.Changed("env-file"), fs.Changed("dir")
	f.help = f.help || fs.Changed("help") && *help
	return f
}

// seedDemoLookup maps a caller SEED_DEMO of "true" (any case) to "1", the
// only value internal/seed.CheckEnvironmentGuard accepts.
func seedDemoLookup(lookupEnv func(string) (string, bool)) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := lookupEnv(key)
		if key == "SEED_DEMO" && ok && strings.EqualFold(strings.TrimSpace(v), "true") {
			return "1", true
		}
		return v, ok
	}
}

// precheckSeedPaths opens the env file seed will read (--env-file, else
// HUGO_ENV_FILE, else config/<env>.env) and, for an explicit --dir, the
// directory and its 000-index.yaml, before any Secret Manager or database
// call. Each must be a readable regular file (or directory for --dir); an
// explicitly empty --env-file or --dir is refused. --env-file is trimmed and
// --dir is not, as in internal/seed. Failures name the source, never the
// value, so a credential passed where a path belongs is not echoed.
func precheckSeedPaths(flags seedFlags, seedEnv string, lookupEnv func(string) (string, bool)) error {
	switch hugoEnvFile, hasHugoEnvFile := lookupEnv("HUGO_ENV_FILE"); {
	case flags.envFileSet:
		path := strings.TrimSpace(flags.envFile)
		if path == "" {
			return errors.New("seed: --env-file [REDACTED]: empty path")
		}
		if err := checkReadableFile(path); err != nil {
			return seedPathError("--env-file", err)
		}
	case hasHugoEnvFile && strings.TrimSpace(hugoEnvFile) != "":
		if err := checkReadableFile(strings.TrimSpace(hugoEnvFile)); err != nil {
			return seedPathError("HUGO_ENV_FILE", err)
		}
	default:
		if path := app.ResolveEnvFile("", seedEnv, lookupEnv); path != "" {
			if err := checkReadableFile(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return seedPathError("env file", err)
			}
		}
	}

	if !flags.dirSet {
		return nil
	}
	if strings.TrimSpace(flags.dir) == "" {
		return errors.New("seed: --dir [REDACTED]: empty path")
	}
	info, err := os.Stat(flags.dir)
	if err != nil {
		return seedPathError("--dir", err)
	}
	if !info.IsDir() {
		return errors.New("seed: --dir [REDACTED]: not a directory")
	}
	if err := checkReadableFile(filepath.Join(flags.dir, "000-index.yaml")); err != nil {
		return seedPathError("--dir [REDACTED]/000-index.yaml", err)
	}
	return nil
}

// checkReadableFile opens path and confirms it is not a directory.
func checkReadableFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	info, err := f.Stat()
	_ = f.Close()
	if err != nil {
		return err
	}
	if info.IsDir() {
		return errSeedPathIsDir
	}
	return nil
}

func seedPathError(label string, err error) error {
	var pathErr *fs.PathError
	if errors.As(err, &pathErr) {
		err = pathErr.Err
	}
	if !strings.Contains(label, "[REDACTED]") {
		label += " [REDACTED]"
	}
	return errors.New(app.ScrubError(fmt.Errorf("seed: %s: %w", label, err)))
}

// guardSeedDotenvEnv applies seed's production guard to the HUGO_ENV declared
// in the dotenv file seed will read. internal/seed only consults that value
// when neither --env nor caller HUGO_ENV is set, so "--env local" plus a prod
// HUGO_ENV_FILE would otherwise reach the prod DATABASE_URL. SEED_DEMO is read
// from the caller's process environment only, and --reset is refused for
// prod/production even with SEED_DEMO.
func guardSeedDotenvEnv(flags seedFlags, seedEnv, seedEnvFile string, lookupEnv func(string) (string, bool)) error {
	callerEnv, _ := lookupEnv("HUGO_ENV")
	envs := []string{seedEnv, callerEnv}

	path := seedEnvFile
	if path == "" {
		path = app.ResolveEnvFile("", seedEnv, lookupEnv)
	}
	if path != "" {
		vals, err := migrate.ParseEnvFile(path)
		switch {
		case err == nil:
			fileEnv := strings.TrimSpace(vals["HUGO_ENV"])
			if fileEnv != "" && !app.PlainEnvName(fileEnv) {
				return errSeedInvalidHugoEnv
			}
			envs = append(envs, fileEnv)
			seedDemo, _ := seedDemoLookup(lookupEnv)("SEED_DEMO")
			if err := seed.CheckEnvironmentGuard(fileEnv, seedDemo); err != nil && fileEnv != "" {
				return errors.New(app.ScrubError(err))
			}
		case !errors.Is(err, fs.ErrNotExist):
			return errors.New("seed: env file [REDACTED] could not be read")
		}
	}

	if flags.reset {
		for _, env := range envs {
			switch strings.ToLower(strings.TrimSpace(env)) {
			case "prod", "production":
				return errors.New("seed --reset refused in prod")
			}
		}
	}
	return nil
}

func newVersionCommand(stdout, stderr io.Writer) *cobra.Command {
	cmd := &cobra.Command{
		Use:                "version",
		Short:              "Print full 5-part build version",
		SilenceErrors:      true,
		SilenceUsage:       true,
		DisableSuggestions: true,
		Args: func(_ *cobra.Command, args []string) error {
			if len(args) > 0 {
				return &cliUsageError{
					msg: fmt.Sprintf("unexpected positional arguments (%d) for version", len(args)),
				}
			}
			return nil
		},
		RunE: func(_ *cobra.Command, _ []string) error {
			_, _ = fmt.Fprintln(stdout, buildinfo.FullVersion())
			return nil
		},
	}
	cmd.SetOut(stdout)
	cmd.SetErr(stderr)
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, _ error) error {
		return &cliUsageError{msg: "invalid version flags (run hugo-cloud version --help)"}
	})
	return cmd
}

type healthcheckOpts struct {
	url           string
	path          string
	listenAddr    string
	expectService string
	expectVersion string
	client        *http.Client
}

func runHealthcheck(
	ctx context.Context,
	opts healthcheckOpts,
	stdout io.Writer,
	lookupEnv func(string) (string, bool),
) error {
	targetURL := strings.TrimSpace(opts.url)
	if targetURL == "" {
		addr := strings.TrimSpace(opts.listenAddr)
		if addr == "" {
			if v, ok := lookupEnv("LISTEN_ADDR"); ok && strings.TrimSpace(v) != "" {
				addr = strings.TrimSpace(v)
			} else if p, ok := lookupEnv("PORT"); ok && strings.TrimSpace(p) != "" {
				addr = strings.TrimSpace(p)
			} else {
				addr = ":8080"
			}
		}
		hostPort := normalizeLocalProbeAddr(addr)
		path := strings.TrimSpace(opts.path)
		if path == "" {
			path = "/healthz"
		}
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		targetURL = "http://" + hostPort + path
	}

	client := opts.client
	if client == nil {
		client = &http.Client{Timeout: 3 * time.Second}
	}

	reqCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return errors.New("healthcheck: invalid target URL")
	}

	resp, err := client.Do(req)
	if err != nil {
		return errors.New("healthcheck: probe request failed")
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return errors.New("healthcheck: failed reading probe response")
	}

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthcheck: HTTP %d", resp.StatusCode)
	}

	if wantVer := strings.TrimSpace(opts.expectVersion); wantVer != "" {
		gotHeader := strings.TrimSpace(resp.Header.Get(buildinfo.HeaderVersion))
		if gotHeader != wantVer {
			return fmt.Errorf("healthcheck: X-Hugo-Version %q != %q", gotHeader, wantVer)
		}
	}

	if strings.TrimSpace(opts.expectService) != "" || strings.TrimSpace(opts.expectVersion) != "" {
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			return errors.New("healthcheck: invalid JSON response")
		}
		if wantSvc := strings.TrimSpace(opts.expectService); wantSvc != "" {
			gotSvc, _ := payload["service"].(string)
			if gotSvc != wantSvc {
				return fmt.Errorf("healthcheck: service %q != %q", gotSvc, wantSvc)
			}
		}
		if wantVer := strings.TrimSpace(opts.expectVersion); wantVer != "" {
			gotVer, _ := payload["version"].(string)
			if gotVer != wantVer {
				return fmt.Errorf("healthcheck: body version %q != %q", gotVer, wantVer)
			}
		}
	}

	if len(body) > 0 {
		_, _ = stdout.Write(body)
		if body[len(body)-1] != '\n' {
			_, _ = stdout.Write([]byte("\n"))
		}
	}
	return nil
}

func normalizeLocalProbeAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return "127.0.0.1:8080"
	}
	if !strings.Contains(addr, ":") {
		return net.JoinHostPort("127.0.0.1", addr)
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return "127.0.0.1:8080"
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	if port == "" {
		port = "8080"
	}
	return net.JoinHostPort(host, port)
}

func serveLegacyHealth(ctx context.Context, listenAddr string, existing net.Listener) error {
	mux := http.NewServeMux()
	mux.Handle("/healthz", buildinfo.Handler("hugo-cloud"))
	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ln := existing
	if ln == nil {
		var err error
		ln, err = net.Listen("tcp", listenAddr)
		if err != nil {
			return fmt.Errorf("listen %s: %w", app.SafeAddrLabel(listenAddr), err)
		}
	}

	errCh := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}
