package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	secretEnv "github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ServiceName is the canonical HUGO service identifier for hugod.
	ServiceName = "hugod"

	// DefaultListenAddr is the loopback TCP listen address for hugod serve.
	DefaultListenAddr = "127.0.0.1:7717"
)

// Config configures a hugod App instance.
type Config struct {
	// DataDir is the daemon data directory (default ~/.hugo).
	DataDir string

	// SQLiteDSN is the SQLite database path or DSN (default <DataDir>/hugod.db).
	SQLiteDSN string

	// SkipSQLite skips opening SQLiteStore when caller supplies custom Tx/Repos
	// fakes in tests or route inspection.
	SkipSQLite bool

	// ListenAddr is the loopback TCP address (default 127.0.0.1:7717).
	ListenAddr string

	// SocketPath is the Unix socket path (or Windows named pipe path).
	SocketPath string

	// InstallToken optionally supplies a pre-configured per-install token. When
	// empty, App loads or generates keychain:hugod/install_token via Secrets.
	InstallToken string

	// Env is the deployment environment name (defaults to HUGO_ENV or "local").
	Env string

	// OTLPEndpoint overrides OTEL_EXPORTER_OTLP_ENDPOINT for telemetry.Setup.
	OTLPEndpoint string

	// DisableTelemetry skips OTLP exporter setup (useful for lightweight unit tests).
	DisableTelemetry bool

	// Injectable dependencies (all default to production implementations when nil).
	Telemetry      *telemetry.Providers
	Logger         *slog.Logger
	Clock          ports.Clock
	Secrets        ports.Secrets
	Tx             ports.Tx
	Repos          Repos
	Blobs          ports.Blobs
	Bus            ports.Bus
	Commands       ports.Commands
	Appliers       ports.Appliers
	StrictServer   gen.StrictServerInterface
	OpenAPISpec    *openapi3.T
	Registrars     []func(*App) error
	MaxBodyBytes   int64
	KeychainOption []KeychainOption
}

// App is the hugod application container holding SQLite repositories, core
// ports, telemetry, the per-install bearer token, and the Chi HTTP router.
type App struct {
	Config    Config
	Store     *SQLiteStore
	Tx        ports.Tx
	Repos     Repos
	Secrets   ports.Secrets
	Clock     ports.Clock
	Blobs     ports.Blobs
	Bus       ports.Bus
	Commands  ports.Commands
	Appliers  ports.Appliers
	Telemetry *telemetry.Providers
	Logger    *slog.Logger

	installToken     string
	ownsTelemetry    bool
	strictServer     gen.StrictServerInterface
	extraMiddlewares []gen.MiddlewareFunc
	closeHooks       []func(context.Context) error
	router           chi.Router
}

// DefaultDataDir resolves hugod's default data directory: HUGO_DATA_DIR env if
// set, otherwise ~/.hugo.
func DefaultDataDir() (string, error) {
	if raw := strings.TrimSpace(os.Getenv("HUGO_DATA_DIR")); raw != "" {
		return filepath.Clean(raw), nil
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return "", fmt.Errorf("hugod: resolve home directory: %w", err)
	}
	return filepath.Join(home, ".hugo"), nil
}

// ValidateLoopbackAddr verifies that addr resolves strictly to a loopback host
// (127.0.0.1, ::1, or localhost) so hugod never binds a network-reachable port.
func ValidateLoopbackAddr(addr string) error {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return errors.New("hugod: listen address must not be empty")
	}
	host, _, err := net.SplitHostPort(trimmed)
	if err != nil {
		return fmt.Errorf("hugod: invalid listen address %q: %w", addr, err)
	}
	if strings.EqualFold(host, "localhost") {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("hugod: listen address %q must bind loopback (127.0.0.1, ::1, or localhost)", addr)
	}
	return nil
}

// New initializes a hugod App: creates dataDir, sets up telemetry and structured
// logging, ensures the per-install keychain token, opens and migrates the SQLite
// bot store, invokes wire registrars, and mounts the generated OpenAPI router.
func New(ctx context.Context, cfg Config) (*App, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = DefaultListenAddr
	}
	if strings.TrimSpace(cfg.DataDir) == "" && !cfg.SkipSQLite && !isMemorySQLite(cfg.SQLiteDSN) {
		dir, err := DefaultDataDir()
		if err != nil {
			return nil, err
		}
		cfg.DataDir = dir
	}
	if cfg.DataDir != "" {
		if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
			return nil, fmt.Errorf("hugod: create data dir %q: %w", cfg.DataDir, err)
		}
	}
	if strings.TrimSpace(cfg.SocketPath) == "" && cfg.DataDir != "" {
		cfg.SocketPath = DefaultSocketPath(cfg.DataDir)
	}
	if strings.TrimSpace(cfg.SQLiteDSN) == "" && !cfg.SkipSQLite {
		cfg.SQLiteDSN = filepath.Join(cfg.DataDir, "hugod.db")
	}
	if cfg.Clock == nil {
		cfg.Clock = ports.RealClock{}
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = httpx.DefaultMaxBodyBytes
	}

	a := &App{
		Config:       cfg,
		Clock:        cfg.Clock,
		Blobs:        cfg.Blobs,
		Bus:          cfg.Bus,
		Commands:     cfg.Commands,
		Appliers:     cfg.Appliers,
		strictServer: cfg.StrictServer,
	}

	// Telemetry and structured logger.
	if cfg.Telemetry != nil {
		a.Telemetry = cfg.Telemetry
	} else if !cfg.DisableTelemetry {
		var telOpts []telemetry.Option
		if strings.TrimSpace(cfg.Env) != "" {
			telOpts = append(telOpts, telemetry.WithEnvironment(cfg.Env))
		}
		if strings.TrimSpace(cfg.OTLPEndpoint) != "" {
			telOpts = append(telOpts, telemetry.WithEndpoint(cfg.OTLPEndpoint))
		} else if !hasExplicitOTLPEndpoint() {
			telOpts = append(telOpts, telemetry.WithNoExport())
		}
		providers, err := telemetry.Setup(ctx, ServiceName, telOpts...)
		if err != nil {
			return nil, fmt.Errorf("hugod: setup telemetry: %w", err)
		}
		a.Telemetry = providers
		a.ownsTelemetry = true
	}

	switch {
	case cfg.Logger != nil:
		a.Logger = cfg.Logger
	case a.Telemetry != nil && a.Telemetry.Logger != nil:
		a.Logger = a.Telemetry.Logger
	default:
		a.Logger = telemetry.NewLogger(ServiceName, telemetry.WithDisableOTelLogBridge())
	}

	// Secrets store: ephemeral in-memory apps without a dataDir stay fully
	// in-memory so they never touch the host OS keychain or ~/.hugo; otherwise
	// use OS keychain + 0600 dataDir fallback + env fallback.
	if cfg.Secrets != nil {
		a.Secrets = cfg.Secrets
	} else if (cfg.SkipSQLite || isMemorySQLite(cfg.SQLiteDSN)) && cfg.DataDir == "" && len(cfg.KeychainOption) == 0 {
		a.Secrets = newMemorySecrets(secretEnv.New())
	} else {
		kcOpts := []KeychainOption{WithSecretFallback(secretEnv.New())}
		if (cfg.SkipSQLite || isMemorySQLite(cfg.SQLiteDSN)) && len(cfg.KeychainOption) == 0 {
			kcOpts = append(kcOpts, WithKeychainBackend(nil))
		}
		kcOpts = append(kcOpts, cfg.KeychainOption...)
		a.Secrets = NewKeychainStore(cfg.DataDir, kcOpts...)
	}

	// Ensure per-install token.
	if tok := strings.TrimSpace(cfg.InstallToken); tok != "" {
		a.installToken = tok
	} else {
		tok, _, err := EnsureInstallToken(ctx, a.Secrets)
		if err != nil {
			_ = a.Close(ctx)
			return nil, err
		}
		a.installToken = tok
	}

	// SQLite bot store + migrations.
	var schemaVersion int64
	if !cfg.SkipSQLite {
		store, err := OpenSQLiteStore(ctx, cfg.SQLiteDSN, a.Logger)
		if err != nil {
			_ = a.Close(ctx)
			return nil, err
		}
		a.Store = store
		a.Tx = store
		a.Repos = store.Repos()
		schemaVersion, _ = store.SchemaVersion(ctx)
	} else {
		a.Tx = cfg.Tx
		a.Repos = cfg.Repos
	}

	// Run composition-root feature registrars from cmd/hugod/wire.go.
	for _, fn := range cfg.Registrars {
		if fn == nil {
			continue
		}
		if err := fn(a); err != nil {
			_ = a.Close(ctx)
			return nil, fmt.Errorf("hugod: registrar failed: %w", err)
		}
	}

	a.router = a.buildRouter()

	a.Logger.InfoContext(
		ctx,
		"inf.inf_hugod_skeleton",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", "initialized"),
		slog.Int64("schema_version", schemaVersion),
		slog.String("data_dir", cfg.DataDir),
	)

	return a, nil
}

// SetStrictServer installs a generated StrictServerInterface implementation
// from a cmd/hugod/wire.go registrar before the router is built.
func (a *App) SetStrictServer(s gen.StrictServerInterface) {
	a.strictServer = s
}

// AddAPIMiddleware appends a Chi middleware executed on OpenAPI routes after
// install-token authentication (called from wire.go registrars).
func (a *App) AddAPIMiddleware(mw gen.MiddlewareFunc) {
	if mw != nil {
		a.extraMiddlewares = append(a.extraMiddlewares, mw)
	}
}

// AddCloseHook registers a shutdown hook called during App.Close.
func (a *App) AddCloseHook(fn func(context.Context) error) {
	if fn != nil {
		a.closeHooks = append(a.closeHooks, fn)
	}
}

// Router returns the Chi HTTP router serving /healthz, /readyz, /version, and
// all OpenAPI routes with install-token authentication and planned 501 fallback.
func (a *App) Router() chi.Router {
	return a.router
}

// InstallToken returns the active per-install bearer token. Callers MUST NOT
// log or print this value.
func (a *App) InstallToken() string {
	return a.installToken
}

// Close releases registered close hooks, SQLite connections, and owned telemetry
// providers cleanly.
func (a *App) Close(ctx context.Context) error {
	if a == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var errs []error
	for i := len(a.closeHooks) - 1; i >= 0; i-- {
		if err := a.closeHooks[i](ctx); err != nil {
			errs = append(errs, err)
		}
	}
	if a.Store != nil {
		if err := a.Store.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	if a.ownsTelemetry && a.Telemetry != nil {
		if err := a.Telemetry.Shutdown(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (a *App) buildRouter() chi.Router {
	r := chi.NewRouter()
	r.Use(httpx.RequestID)
	r.Use(httpx.VersionHeaders)
	if a.Telemetry != nil {
		r.Use(a.Telemetry.Middleware())
	}
	r.Use(httpx.RecoverWithLogger(a.Logger))
	r.Use(httpx.BodyLimit(a.Config.MaxBodyBytes))

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusNotFound),
			Status:  http.StatusNotFound,
			Code:    httpx.CodeNotFound,
			Detail:  "route not found",
			TraceID: httpx.TraceIDFromContext(req.Context()),
		})
	})
	healthHandler := buildinfo.Handler(ServiceName)

	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodHead && req.URL.Path == "/healthz" {
			healthHandler.ServeHTTP(w, req)
			return
		}
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusMethodNotAllowed),
			Status:  http.StatusMethodNotAllowed,
			Code:    httpx.CodeMethodNotAllowed,
			Detail:  "method not allowed",
			TraceID: httpx.TraceIDFromContext(req.Context()),
		})
	})

	// Unauthenticated internal process endpoints matching api/openapi/internal.yaml.
	r.Method(http.MethodGet, "/healthz", healthHandler)
	r.Method(http.MethodGet, "/readyz", http.HandlerFunc(a.handleReadyz))
	r.Method(http.MethodGet, "/version", http.HandlerFunc(a.handleVersion))

	// Mount generated OpenAPI router with install-token auth middleware before
	// PlannedMiddleware so unauthenticated requests always receive 401 and
	// authenticated calls to planned operations receive 501 problem+json.
	mws := make([]gen.MiddlewareFunc, 0, 1+len(a.extraMiddlewares))
	mws = append(mws, InstallTokenMiddleware(a.installToken, a.Logger))
	mws = append(mws, a.extraMiddlewares...)

	plannedOpts := []gen.PlannedOption{
		gen.WithPlannedMiddlewares(mws...),
		gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		}),
		gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
			httpx.FromError(w, req, err)
		}),
	}
	if a.Config.OpenAPISpec != nil {
		plannedOpts = append(plannedOpts, gen.WithPlannedSpec(a.Config.OpenAPISpec))
	}
	if a.strictServer != nil {
		plannedOpts = append(plannedOpts, gen.WithPlannedStrictServer(a.strictServer))
	}
	gen.MountPlanned(r, nil, plannedOpts...)

	return r
}

func (a *App) handleReadyz(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var schemaVersion int64
	if a.Store != nil {
		if err := a.Store.Ping(r.Context()); err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
			return
		}
		v, err := a.Store.SchemaVersion(r.Context())
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, err)
			return
		}
		schemaVersion = v
	}
	payload := map[string]any{
		"status":        "ok",
		"service":       ServiceName,
		"version":       buildinfo.FullVersion(),
		"commit":        buildinfo.ShortHash(),
		"schemaVersion": schemaVersion,
	}
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

func (a *App) handleVersion(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	payload := map[string]any{
		"service":     ServiceName,
		"version":     buildinfo.FullVersion(),
		"baseVersion": buildinfo.BaseVersion,
		"build":       buildinfo.BuildNumber,
		"commit":      buildinfo.Commit(),
		"shortHash":   buildinfo.ShortHash(),
		"buildDate":   buildinfo.Built(),
	}
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

func hasExplicitOTLPEndpoint() bool {
	for _, k := range []string{
		"OTEL_EXPORTER_OTLP_ENDPOINT",
		"OTEL_EXPORTER_OTLP_TRACES_ENDPOINT",
		"OTEL_EXPORTER_OTLP_METRICS_ENDPOINT",
		"OTEL_EXPORTER_OTLP_LOGS_ENDPOINT",
	} {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return true
		}
	}
	return false
}
