// Package app provides the hugo-cloud application container, ports wiring,
// Chi router with httpx/telemetry middleware, generated strict handler with
// planned 501 fallback, and graceful lifecycle management across all four
// cloud process roles (api, hub, scheduler, worker).
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
	"github.com/hugo-ai/hugo/internal/store/migrate"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Enforcer evaluates tenant-scoped authorization decisions.
// Implemented and registered by AUTH-ENFORCER via cmd/hugo-cloud/wire.go.
type Enforcer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Registration wires a feature module, repository, handler, or background
// runner into App from the append-only cmd/hugo-cloud/wire.go composition root.
type Registration func(*App)

// ReadinessCheck verifies a single runtime dependency for GET /readyz.
type ReadinessCheck func(ctx context.Context) error

// RoleRunner executes long-running background work for a specific cloud role
// until ctx is canceled.
type RoleRunner func(ctx context.Context) error

// Repos holds repository ports registered by store and feature tickets.
type Repos struct {
	Idempotency ports.Repo[httpx.IdempotencyRecord]

	mu     sync.RWMutex
	byName map[string]any
}

// NewRepos returns an initialized repository registry.
func NewRepos() *Repos {
	return &Repos{byName: make(map[string]any)}
}

// Register stores a named repository port implementation.
func (r *Repos) Register(name string, repo any) {
	if r == nil || strings.TrimSpace(name) == "" {
		return
	}
	r.mu.Lock()
	if r.byName == nil {
		r.byName = make(map[string]any)
	}
	r.byName[name] = repo
	r.mu.Unlock()
}

// Lookup retrieves a previously registered repository port by name.
func (r *Repos) Lookup(name string) (any, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.byName[name]
	return v, ok
}

// ErrMigrationsPending is returned by Postgres readiness checks when embedded
// migrations have not all been applied to the target database yet.
var ErrMigrationsPending = errors.New("database migrations are pending")

// App holds the wired ports, observability providers, Chi HTTP router,
// generated strict handler, and role lifecycle hooks for hugo-cloud.
type App struct {
	Config    Config
	Telemetry *telemetry.Providers
	Logger    *slog.Logger
	Router    chi.Router

	// Core ports (pkg/ports). Concrete adapters are wired via cmd/hugo-cloud/wire.go.
	Tx        ports.Tx
	Secrets   ports.Secrets
	Blobs     ports.Blobs
	Bus       ports.Bus
	Clock     ports.Clock
	Commands  ports.Commands
	Forwarder ports.Forwarder
	Policy    ports.Policy
	Approvals ports.Approvals
	Enforcer  Enforcer
	Repos     *Repos

	// OpenAPI server / strict handler & middleware extension points for wire.go registrations.
	// When both Server and StrictServer are nil, the router mounts concrete gen.Unimplemented{}
	// behind PlannedMiddleware so unintercepted routes return 501 without nil-interface panics.
	Server            gen.ServerInterface
	StrictServer      gen.StrictServerInterface
	StrictMiddlewares []gen.StrictMiddlewareFunc
	APIMiddlewares    []gen.MiddlewareFunc
	RouterMiddlewares []func(http.Handler) http.Handler
	PlannedSpec       *openapi3.T
	HubHandler        http.Handler
	HubHopHandler     http.Handler

	mu              sync.RWMutex
	readinessChecks map[string]ReadinessCheck
	roleRunners     map[Role][]RoleRunner
	closers         []func(context.Context) error
	ownsTelemetry   bool
	onReady         func(addr string)
	listen          func(network, addr string) (net.Listener, error)
}

// Option customizes App construction in New.
type Option func(*newOptions)

type newOptions struct {
	telemetry      *telemetry.Providers
	telemetryOpts  []telemetry.Option
	secrets        ports.Secrets
	clock          ports.Clock
	registrations  []Registration
	plannedSpec    *openapi3.T
	strictServer   gen.StrictServerInterface
	strictMW       []gen.StrictMiddlewareFunc
	enableAutoDeps bool
	onReady        func(addr string)
	listen         func(network, addr string) (net.Listener, error)
}

// WithTelemetry supplies a pre-configured telemetry.Providers instance.
// Callers supplying their own providers retain ownership of Shutdown.
func WithTelemetry(p *telemetry.Providers) Option {
	return func(o *newOptions) {
		o.telemetry = p
	}
}

// WithTelemetryOptions appends options passed to telemetry.Setup when App
// initializes its own OpenTelemetry providers.
func WithTelemetryOptions(opts ...telemetry.Option) Option {
	return func(o *newOptions) {
		o.telemetryOpts = append(o.telemetryOpts, opts...)
	}
}

// WithSecrets injects a ports.Secrets implementation.
func WithSecrets(s ports.Secrets) Option {
	return func(o *newOptions) {
		o.secrets = s
	}
}

// WithClock injects a ports.Clock implementation (defaults to ports.RealClock{}).
func WithClock(c ports.Clock) Option {
	return func(o *newOptions) {
		o.clock = c
	}
}

// WithRegistrations runs wire.go registration callbacks before mounting routes.
func WithRegistrations(fns ...Registration) Option {
	return func(o *newOptions) {
		o.registrations = append(o.registrations, fns...)
	}
}

// WithPlannedSpec overrides the embedded OpenAPI spec used by PlannedMiddleware.
func WithPlannedSpec(spec *openapi3.T) Option {
	return func(o *newOptions) {
		o.plannedSpec = spec
	}
}

// WithStrictServer overrides the generated StrictServerInterface mounted on the API role.
func WithStrictServer(s gen.StrictServerInterface, mws ...gen.StrictMiddlewareFunc) Option {
	return func(o *newOptions) {
		o.strictServer = s
		o.strictMW = append(o.strictMW, mws...)
	}
}

// WithAutoDeps enables automatic startup wiring of configured Postgres
// migration checks and Redis readiness checks (used by `hugo-cloud serve`).
func WithAutoDeps(enabled bool) Option {
	return func(o *newOptions) {
		o.enableAutoDeps = enabled
	}
}

// WithOnReady registers a callback invoked with the bound listener address
// right after Serve / ServeListener begins accepting connections.
func WithOnReady(fn func(addr string)) Option {
	return func(o *newOptions) {
		o.onReady = fn
	}
}

// WithListenFunc replaces net.Listen for Serve.
func WithListenFunc(fn func(network, addr string) (net.Listener, error)) Option {
	return func(o *newOptions) {
		o.listen = fn
	}
}

// New constructs an App for cfg, initializes telemetry, runs wire.go
// registrations, optionally checks configured dependencies, and builds the Chi
// router with httpx + telemetry middleware and the planned OpenAPI handler.
func New(ctx context.Context, cfg Config, opts ...Option) (*App, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	role, err := ParseRole(string(cfg.Role))
	if err != nil {
		return nil, err
	}
	cfg.Role = role

	if strings.TrimSpace(cfg.ServiceName) == "" {
		cfg.ServiceName = role.ServiceName()
	}
	if strings.TrimSpace(cfg.Env) == "" {
		cfg.Env = defaultEnv
	}
	if strings.TrimSpace(cfg.ListenAddr) == "" {
		cfg.ListenAddr = defaultListenAddr
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = httpx.DefaultMaxBodyBytes
	}
	if cfg.ShutdownTimeout <= 0 {
		cfg.ShutdownTimeout = defaultShutdownTimeout
	}
	if cfg.ReadinessTimeout <= 0 {
		cfg.ReadinessTimeout = defaultReadinessTimeout
	}

	var o newOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}

	providers := o.telemetry
	ownsTelemetry := false
	if providers == nil {
		telOpts := []telemetry.Option{
			telemetry.WithEnvironment(cfg.Env),
		}
		if strings.TrimSpace(cfg.OTLPEndpoint) != "" {
			telOpts = append(telOpts, telemetry.WithEndpoint(cfg.OTLPEndpoint))
		}
		if cfg.OTLPInsecure != nil {
			telOpts = append(telOpts, telemetry.WithInsecure(*cfg.OTLPInsecure))
		}
		telOpts = append(telOpts, o.telemetryOpts...)

		providers, err = telemetry.Setup(ctx, cfg.ServiceName, telOpts...)
		if err != nil {
			return nil, fmt.Errorf("telemetry setup: %w", err)
		}
		ownsTelemetry = true
	}

	secretsStore := o.secrets
	if secretsStore == nil {
		secretsStore = secretsenv.New(secretsenv.WithFallbackSchemes(ports.SecretSchemeGSM))
	}

	clk := o.clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	a := &App{
		Config:            cfg,
		Telemetry:         providers,
		Logger:            providers.Logger,
		Secrets:           secretsStore,
		Clock:             clk,
		Repos:             NewRepos(),
		StrictServer:      o.strictServer,
		StrictMiddlewares: o.strictMW,
		PlannedSpec:       o.plannedSpec,
		readinessChecks:   make(map[string]ReadinessCheck),
		roleRunners:       make(map[Role][]RoleRunner),
		ownsTelemetry:     ownsTelemetry,
		onReady:           o.onReady,
		listen:            o.listen,
	}

	if o.enableAutoDeps {
		if err := a.initDependencies(ctx); err != nil {
			_ = a.Close(context.Background())
			return nil, err
		}
	}

	for _, reg := range o.registrations {
		if reg != nil {
			reg(a)
		}
	}

	a.Router = a.buildRouter()
	return a, nil
}

// AddReadinessCheck registers a named dependency check evaluated by GET /readyz.
func (a *App) AddReadinessCheck(name string, fn ReadinessCheck) {
	if a == nil || strings.TrimSpace(name) == "" || fn == nil {
		return
	}
	a.mu.Lock()
	a.readinessChecks[name] = fn
	a.mu.Unlock()
}

// AddRoleRunner registers a background runner executed when Serve runs for role.
func (a *App) AddRoleRunner(role Role, fn RoleRunner) {
	if a == nil || fn == nil {
		return
	}
	a.mu.Lock()
	a.roleRunners[role] = append(a.roleRunners[role], fn)
	a.mu.Unlock()
}

// AddCloser registers a cleanup callback invoked during graceful shutdown.
func (a *App) AddCloser(fn func(context.Context) error) {
	if a == nil || fn == nil {
		return
	}
	a.mu.Lock()
	a.closers = append(a.closers, fn)
	a.mu.Unlock()
}

// Close releases registered resources and shuts down owned telemetry providers.
func (a *App) Close(ctx context.Context) error {
	if a == nil {
		return nil
	}
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), a.Config.ShutdownTimeout)
		defer cancel()
	}

	a.mu.Lock()
	closers := a.closers
	a.closers = nil
	a.mu.Unlock()

	var errs []error
	for i := len(closers) - 1; i >= 0; i-- {
		if err := closers[i](ctx); err != nil {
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

func (a *App) initDependencies(ctx context.Context) error {
	if a.Config.Role.UsesPostgres() && strings.TrimSpace(a.Config.DatabaseURL) != "" {
		openCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()

		runner, err := migrate.OpenCloud(
			openCtx,
			a.Config.DatabaseURL,
			migrate.WithLogger(a.Logger),
			migrate.WithServiceName(a.Config.ServiceName),
		)
		if err != nil {
			return err
		}
		if _, _, err := runner.Check(openCtx); err != nil {
			_ = runner.Close()
			return err
		}
		a.AddCloser(func(context.Context) error { return runner.Close() })
		a.AddReadinessCheck("postgres", func(checkCtx context.Context) error {
			return checkMigrationsReady(checkCtx, runner)
		})
	}

	if strings.TrimSpace(a.Config.RedisURL) != "" {
		redisURL := a.Config.RedisURL
		redisCAFile := a.Config.RedisTLSCAFile
		redisCAPEM := a.Config.RedisTLSCAPEM
		a.AddReadinessCheck("redis", func(checkCtx context.Context) error {
			return pingRedisWithTLS(checkCtx, redisURL, redisCAFile, redisCAPEM)
		})
	}

	return nil
}

func checkMigrationsReady(ctx context.Context, runner *migrate.Runner) error {
	if _, _, err := runner.Check(ctx); err != nil {
		return err
	}
	status, err := runner.Status(ctx)
	if err != nil {
		return err
	}
	if status.PendingCount > 0 {
		return fmt.Errorf("%w (%d pending)", ErrMigrationsPending, status.PendingCount)
	}
	return nil
}

// routingPath is the path Chi matches routes against: the raw (still
// percent-encoded) path when it differs from the decoded one.
func routingPath(req *http.Request) string {
	if req.URL.RawPath != "" {
		return req.URL.RawPath
	}
	return req.URL.Path
}

// routeMethods is the order Allow lists methods in.
var routeMethods = []string{
	http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch,
	http.MethodDelete, http.MethodOptions, http.MethodConnect, http.MethodTrace,
}

// allowedMethods lists the methods r routes for req's path (RFC 9110 Allow).
// headServed adds HEAD for probes, which answer it from MethodNotAllowed.
func allowedMethods(r chi.Routes, req *http.Request, headServed bool) []string {
	path := routingPath(req)
	var allow []string
	for _, m := range routeMethods {
		if (headServed && m == http.MethodHead) || r.Match(chi.NewRouteContext(), m, path) {
			allow = append(allow, m)
		}
	}
	return allow
}

func (a *App) buildRouter() chi.Router {
	r := chi.NewRouter()
	r.Use(httpx.VersionHeaders)
	r.Use(httpx.RequestID)
	if a.Telemetry != nil {
		r.Use(a.Telemetry.Middleware())
	}
	r.Use(httpx.RecoverWithLogger(a.Logger))
	for _, mw := range a.RouterMiddlewares {
		if mw != nil {
			r.Use(mw)
		}
	}

	healthzHandler := buildinfo.Handler(a.Config.ServiceName)
	readyzHandler := a.readyzHandler()
	versionHandler := a.versionHandler()

	notFound := func(w http.ResponseWriter, req *http.Request) {
		httpx.ErrorContext(w, req.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("route not found"))
	}
	r.NotFound(notFound)
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		var probe http.Handler
		// Chi routes on the raw path, so /%68ealthz is not /healthz here either.
		switch routingPath(req) {
		case "/healthz":
			probe = healthzHandler
		case "/readyz":
			probe = readyzHandler
		case "/version":
			probe = versionHandler
		default:
			// Chi also lands here for a method it does not know, on any path.
			allow := allowedMethods(r, req, false)
			if len(allow) == 0 {
				notFound(w, req)
				return
			}
			w.Header().Set("Allow", strings.Join(allow, ", "))
			httpx.ErrorContext(w, req.Context(), http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, errors.New("method not allowed"))
			return
		}
		if req.Method == http.MethodHead {
			// Probes register only GET with Chi (the OpenAPI route diff walks
			// Chi's table), so HEAD lands here: drop any Allow header and name
			// the route so telemetry records it instead of "unmatched".
			w.Header().Del("Allow")
			if rctx := chi.RouteContext(req.Context()); rctx != nil {
				rctx.RoutePatterns = append(rctx.RoutePatterns[:0], req.URL.Path)
			}
			probe.ServeHTTP(w, req)
			return
		}
		if routingPath(req) == "/healthz" {
			healthzHandler.ServeHTTP(w, req)
			return
		}
		w.Header().Set("Allow", strings.Join(allowedMethods(r, req, true), ", "))
		w.Header().Set("Cache-Control", "no-store")
		httpx.ErrorContext(w, req.Context(), http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, errors.New("only GET and HEAD are allowed"))
	})

	// Register internal every-process routes matching api/openapi/internal.yaml.
	r.Method(http.MethodGet, "/healthz", healthzHandler)
	r.Method(http.MethodGet, "/readyz", readyzHandler)
	r.Method(http.MethodGet, "/version", versionHandler)

	switch a.Config.Role {
	case RoleAPI:
		apiMWs := make([]gen.MiddlewareFunc, 0, len(a.APIMiddlewares)+2)
		apiMWs = append(apiMWs, httpx.BodyLimit(a.Config.MaxBodyBytes))
		if a.Config.RateLimitRequests > 0 && a.Config.RateLimitWindow > 0 {
			apiMWs = append(apiMWs, httpx.RateLimit(httpx.RateLimitConfig{
				Requests: a.Config.RateLimitRequests,
				Window:   a.Config.RateLimitWindow,
				Clock:    a.Clock,
			}))
		}
		apiMWs = append(apiMWs, a.APIMiddlewares...)

		plannedOpts := []gen.PlannedOption{
			gen.WithPlannedMiddlewares(apiMWs...),
			gen.WithPlannedErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
				httpx.ErrorContext(w, req.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			}),
			gen.WithPlannedResponseErrorHandler(func(w http.ResponseWriter, req *http.Request, err error) {
				httpx.FromError(w, req, err)
			}),
		}
		if a.PlannedSpec != nil {
			plannedOpts = append(plannedOpts, gen.WithPlannedSpec(a.PlannedSpec))
		}
		var si gen.ServerInterface
		if a.Server != nil {
			si = a.Server
		} else if a.StrictServer != nil {
			plannedOpts = append(plannedOpts, gen.WithPlannedStrictServer(a.StrictServer, a.StrictMiddlewares...))
		} else {
			si = gen.Unimplemented{}
		}
		gen.MountPlanned(r, si, plannedOpts...)

	case RoleHub:
		if a.HubHandler != nil {
			r.Method(http.MethodGet, "/api/v1/tunnel", a.HubHandler)
		} else {
			tunnelOp := a.lookupTunnelPlannedOp()
			r.Method(http.MethodGet, "/api/v1/tunnel", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				gen.WriteNotImplemented(w, req, tunnelOp)
			}))
		}
		if a.HubHopHandler != nil {
			r.Handle("/internal/tunnel/hop", a.HubHopHandler)
		}

	case RoleScheduler, RoleWorker:
		// Internal-only roles expose /healthz, /readyz, and /version probes.
	}

	return r
}

func (a *App) lookupTunnelPlannedOp() gen.PlannedOperation {
	fallback := gen.PlannedOperation{
		OperationID: "OpenTunnel",
		Method:      http.MethodGet,
		Path:        "/api/v1/tunnel",
		Status:      gen.StatusPlanned,
		Ticket:      "TUN-HUB",
	}
	var planned map[gen.OperationKey]gen.PlannedOperation
	if a.PlannedSpec != nil {
		planned = gen.PlannedOperationsFromSpec(a.PlannedSpec)
	} else if ops, err := gen.PlannedOperations(); err == nil {
		planned = ops
	}
	if op, ok := planned[gen.OperationKey{Method: http.MethodGet, Path: "/api/v1/tunnel"}]; ok {
		return op
	}
	return fallback
}

func (a *App) readyzHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", httpx.ContentTypeJSON)

		a.mu.RLock()
		names := make([]string, 0, len(a.readinessChecks))
		checks := make(map[string]ReadinessCheck, len(a.readinessChecks))
		for name, fn := range a.readinessChecks {
			names = append(names, name)
			checks[name] = fn
		}
		a.mu.RUnlock()
		sort.Strings(names)

		results := make(map[string]string, len(names))
		allOK := true
		for _, name := range names {
			checkCtx, cancel := context.WithTimeout(r.Context(), a.Config.ReadinessTimeout)
			err := checks[name](checkCtx)
			cancel()
			if err != nil {
				allOK = false
				results[name] = "failed"
			} else {
				results[name] = "ok"
			}
		}

		statusCode := http.StatusOK
		statusText := "ok"
		if !allOK {
			statusCode = http.StatusServiceUnavailable
			statusText = "not_ready"
		}

		if r.Method == http.MethodHead {
			w.WriteHeader(statusCode)
			return
		}

		payload := map[string]any{
			"status":    statusText,
			"service":   a.Config.ServiceName,
			"role":      string(a.Config.Role),
			"version":   buildinfo.FullVersion(),
			"shortHash": buildinfo.ShortHash(),
			"checks":    results,
		}
		body, err := json.Marshal(payload)
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, err)
			return
		}
		w.WriteHeader(statusCode)
		_, _ = w.Write(append(body, '\n'))
	})
}

// orDefault trims v and falls back to def when blank, matching how
// buildinfo.FullVersion composes BaseVersion and BuildNumber.
func orDefault(v, def string) string {
	if v = strings.TrimSpace(v); v != "" {
		return v
	}
	return def
}

func (a *App) versionHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Method == http.MethodHead {
			buildinfo.WriteHealthHeader(w)
			w.Header().Set("Content-Type", httpx.ContentTypeJSON)
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = httpx.WriteJSON(w, http.StatusOK, map[string]any{
			"service":     a.Config.ServiceName,
			"role":        string(a.Config.Role),
			"version":     buildinfo.FullVersion(),
			"baseVersion": orDefault(buildinfo.BaseVersion, "0.0.0"),
			"build":       orDefault(buildinfo.BuildNumber, "0"),
			"commit":      buildinfo.Commit(),
			"shortHash":   buildinfo.ShortHash(),
			"buildDate":   buildinfo.Built(),
		})
	})
}

// Serve binds Config.ListenAddr and serves HTTP traffic plus registered role
// runners until ctx is canceled, then drains gracefully and closes resources.
func (a *App) Serve(ctx context.Context) error {
	listen := a.listen
	if listen == nil {
		listen = net.Listen
	}
	ln, err := listen("tcp", a.Config.ListenAddr)
	if err != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), a.Config.ShutdownTimeout)
		defer cancel()
		return errors.Join(fmt.Errorf("listen %s: %w", SafeAddrLabel(a.Config.ListenAddr), err), a.Close(closeCtx))
	}
	return a.ServeListener(ctx, ln)
}

// ServeListener serves on an existing net.Listener until ctx is canceled,
// then drains in-flight requests and background runners gracefully.
func (a *App) ServeListener(ctx context.Context, ln net.Listener) error {
	if ctx == nil {
		ctx = context.Background()
	}

	srv := &http.Server{
		Handler:           a.Router,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	runnerCtx, cancelRunners := context.WithCancel(ctx)
	defer cancelRunners()

	a.mu.RLock()
	runners := append([]RoleRunner(nil), a.roleRunners[a.Config.Role]...)
	a.mu.RUnlock()

	errCh := make(chan error, 1+len(runners))
	var runnerWG sync.WaitGroup
	for _, run := range runners {
		runnerWG.Add(1)
		go func(fn RoleRunner) {
			defer runnerWG.Done()
			if err := fn(runnerCtx); err != nil && !errors.Is(err, context.Canceled) {
				errCh <- err
			}
		}(run)
	}

	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	a.logLifecycle(ctx, "listening", ln.Addr().String())
	if a.onReady != nil {
		a.onReady(ln.Addr().String())
	}

	var serveErr error
	select {
	case serveErr = <-errCh:
	case <-ctx.Done():
	}

	cancelRunners()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), a.Config.ShutdownTimeout)
	defer cancel()

	shutdownErr := srv.Shutdown(shutdownCtx)

	runnersDone := make(chan struct{})
	go func() {
		runnerWG.Wait()
		close(runnersDone)
	}()
	var runnerErrs []error
	select {
	case <-runnersDone:
	case <-shutdownCtx.Done():
		// Runners are already canceled; Close below may fail whatever a hung
		// runner still has in flight, which is preferable to blocking past
		// ShutdownTimeout.
		runnerErrs = append(runnerErrs, fmt.Errorf("role runners did not stop within shutdown timeout: %w", shutdownCtx.Err()))
	}
	for drained := false; !drained; {
		select {
		case err := <-errCh:
			runnerErrs = append(runnerErrs, err)
		default:
			drained = true
		}
	}

	a.logLifecycle(shutdownCtx, "shutdown", ln.Addr().String())

	closeErr := a.Close(shutdownCtx)
	return errors.Join(serveErr, shutdownErr, errors.Join(runnerErrs...), closeErr)
}

func (a *App) logLifecycle(ctx context.Context, outcome, addr string) {
	if a == nil || a.Logger == nil {
		return
	}
	a.Logger.InfoContext(
		ctx,
		"inf.inf_cloud_skeleton",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("role", string(a.Config.Role)),
		slog.String("addr", addr),
	)
}
