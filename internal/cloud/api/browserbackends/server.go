// Package browserbackends implements the HUGO Cloud REST API for Browser MCP
// backends and hierarchical org/bot browser routing policies (ticket CAP-BRW-API,
// CR-007, D-045..D-047).
//
// Handlers enforce Casbin RBAC via internal/authz/enforcer (or hugod localapi
// authorization on local installs), enforce strict tenant isolation (404
// not_found across tenants with zero existence leaks), envelope-encrypt
// write-only BYOK secrets via KMS without ever returning plaintext secrets, and
// fail closed on tamper-evident audit_events appends for every mutation.
package browserbackends

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	enforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	botsstore "github.com/hugo-ai/hugo/internal/store/bots"
	brwstore "github.com/hugo-ai/hugo/internal/store/browserbackends"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
	browserfake "github.com/hugo-ai/hugo/pkg/ports/browser/fake"
)

const (
	// LogEvent is the structured log event name emitted by CAP-BRW-API handlers.
	LogEvent = "api.cap_brw_api"
)

var (
	// errBackendInUse indicates a browser backend still has active or waiting-signin
	// browser_sessions rows and cannot be deleted yet (HTTP 409 conflict).
	errBackendInUse = errors.New("browserbackends: backend has active browser sessions")

	// errKMSUnavailable indicates the KMS envelope cipher is missing or failed to
	// seal a write-only BYOK secret (HTTP 503 service unavailable, never cached).
	errKMSUnavailable = errors.New("browserbackends: kms envelope cipher unavailable")

	// errAuditFailed indicates persisting a required mutation audit row failed
	// (fail closed with HTTP 500 internal server error).
	errAuditFailed = errors.New("browserbackends: audit record persistence failed")
)

// AuditEntry captures a non-secret mutation audit event for browser backend and
// routing mutations. Plaintext secrets must never appear in any field.
type AuditEntry struct {
	AccountID string
	Actor     string
	BotID     string
	Action    string
	Kind      string
	Target    string
	Outcome   string
	At        time.Time
}

// AuditRecorder persists append-only audit rows for CAP-BRW-API mutations.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) error
}

// separateTxAuditor is an optional marker interface implemented by audit writers
// that manage their own database transaction (such as approvals.AuditChain) and
// therefore must run outside brwstore.Store.InTx to avoid SQLite MaxOpenConns(1)
// self-deadlock while still failing closed before any 2xx response is sent.
type separateTxAuditor interface {
	requiresSeparateTx() bool
}

// BrowserSessionStore abstracts tenant-scoped browser_sessions queries and
// terminal-session cleanup during backend deletion.
type BrowserSessionStore interface {
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[brwstore.BrowserSessionRecord], error)
	Delete(ctx context.Context, id string) error
}

// BotLookup verifies tenant-scoped bot existence and ownership across both
// hugo-cloud (`botsstore.Bot`) and hugod (`botapp.BotRecord`).
type BotLookup interface {
	LookupBot(ctx context.Context, botID string) (accountID string, deleted bool, err error)
}

type cloudBotLookupAdapter struct {
	repo ports.BotRepo[botsstore.Bot]
}

func (a cloudBotLookupAdapter) LookupBot(ctx context.Context, botID string) (string, bool, error) {
	b, err := a.repo.Get(ctx, botID)
	if err != nil {
		return "", false, err
	}
	return b.AccountID, b.DeletedAt != nil, nil
}

// LocalAuthorizer authorizes requests in hugod local/tunnel mode without
// bypassing tunnel scope checks or trusting spoofed account headers.
type LocalAuthorizer func(ctx context.Context, obj, act string) (accountID string, actor string, status int, err error)

// ProbeResult is the non-secret outcome returned by a HealthProber.
type ProbeResult struct {
	Ok        bool
	Health    ports.BrowserBackendHealthState
	LatencyMs int64
	Message   string
}

// HealthProber tests connectivity/readiness for a configured BrowserBackendConfig.
// Implementations MUST NOT return plaintext credentials or secret values in Message.
type HealthProber interface {
	Probe(ctx context.Context, cfg ports.BrowserBackendConfig) ProbeResult
}

// HealthProberFunc adapts a function to HealthProber.
type HealthProberFunc func(ctx context.Context, cfg ports.BrowserBackendConfig) ProbeResult

// Probe implements HealthProber.
func (f HealthProberFunc) Probe(ctx context.Context, cfg ports.BrowserBackendConfig) ProbeResult {
	return f(ctx, cfg)
}

// Config configures a browserbackends API Server.
type Config struct {
	Backends       ports.BrowserBackendConfigRepo
	Routing        ports.BrowserRoutingRepo
	Sessions       BrowserSessionStore
	Router         ports.BrowserRouter
	RouterResolver func() ports.BrowserRouter
	Bots           ports.BotRepo[botsstore.Bot]
	BotLookup      BotLookup
	Tx             ports.Tx
	Cipher         brwstore.EnvelopeCipher
	Prober         HealthProber
	Idempotency    ports.Repo[httpx.IdempotencyRecord]
	Enforcer       *enforcer.Enforcer
	AppEnforcer    app.Enforcer
	AuthzAuditor   enforcer.AuditRecorder
	LocalAuthz     LocalAuthorizer
	Audit          AuditRecorder
	DisableAuthz   bool
	Clock          ports.Clock
	Logger         *slog.Logger
}

// Server implements the 12 browser backend and browser routing operations of
// gen.ServerInterface and delegates all other operations to an optional base.
type Server struct {
	gen.ServerInterface

	backends       ports.BrowserBackendConfigRepo
	routing        ports.BrowserRoutingRepo
	sessions       BrowserSessionStore
	router         ports.BrowserRouter
	routerResolver func() ports.BrowserRouter
	defaultRouter  ports.BrowserRouter
	bots           ports.BotRepo[botsstore.Bot]
	botLookup      BotLookup
	tx             ports.Tx
	cipher         brwstore.EnvelopeCipher
	prober         HealthProber

	idemMu      sync.Mutex
	idemRepo    ports.Repo[httpx.IdempotencyRecord]
	idempotency *httpx.IdempotencyMiddleware

	enforcer     *enforcer.Enforcer
	appEnforcer  app.Enforcer
	authzAuditor enforcer.AuditRecorder
	localAuthz   LocalAuthorizer
	audit        AuditRecorder
	disableAuthz bool
	clock        ports.Clock
	logger       *slog.Logger

	// Optional lazy reference wired by WireApp so late-registered ports on
	// app.App (Enforcer, Auditor, Bots, Router, Sessions, Idempotency) resolve at request time.
	cloudApp *app.App
}

// NewServer validates cfg and constructs a browserbackends API Server.
func NewServer(cfg Config) (*Server, error) {
	if cfg.Backends == nil {
		return nil, fmt.Errorf("%w: browser backends repository is required", ports.ErrInvalidInput)
	}
	if cfg.Routing == nil {
		return nil, fmt.Errorf("%w: browser routing repository is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	appEnf := cfg.AppEnforcer
	if appEnf == nil && cfg.Enforcer != nil {
		appEnf = cfg.Enforcer
	}
	defaultRouter := browserfake.NewRouter(cfg.Routing, cfg.Backends)
	prober := cfg.Prober
	if prober == nil {
		prober = defaultHealthProber{}
	}

	var idemMW *httpx.IdempotencyMiddleware
	if cfg.Idempotency != nil {
		idemMW = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.Idempotency,
			Clock: clk,
		})
	}

	botLookup := cfg.BotLookup
	if botLookup == nil && cfg.Bots != nil {
		botLookup = cloudBotLookupAdapter{repo: cfg.Bots}
	}

	return &Server{
		ServerInterface: gen.Unimplemented{},
		backends:        cfg.Backends,
		routing:         cfg.Routing,
		sessions:        cfg.Sessions,
		router:          cfg.Router,
		routerResolver:  cfg.RouterResolver,
		defaultRouter:   defaultRouter,
		bots:            cfg.Bots,
		botLookup:       botLookup,
		tx:              cfg.Tx,
		cipher:          cfg.Cipher,
		prober:          prober,
		idemRepo:        cfg.Idempotency,
		idempotency:     idemMW,
		enforcer:        cfg.Enforcer,
		appEnforcer:     appEnf,
		authzAuditor:    cfg.AuthzAuditor,
		localAuthz:      cfg.LocalAuthz,
		audit:           cfg.Audit,
		disableAuthz:    cfg.DisableAuthz,
		clock:           clk,
		logger:          logger,
	}, nil
}

// NewLocalServer constructs a Server with Casbin disabled for unit tests or
// local helpers that explicitly opt out of cloud Casbin enforcement.
func NewLocalServer(cfg Config) (*Server, error) {
	cfg.DisableAuthz = true
	return NewServer(cfg)
}

// WrapServer returns a gen.ServerInterface that routes the 12 browser backend
// and routing operations to srv and delegates all other operations to base.
func WrapServer(base gen.ServerInterface, srv *Server) gen.ServerInterface {
	if srv == nil {
		if base == nil {
			return gen.Unimplemented{}
		}
		return base
	}
	w := newWrappedServer(base, srv, nil)
	w.resolve()
	return w
}

type wrappedServer struct {
	gen.ServerInterface
	srv      *Server
	base     gen.ServerInterface
	cloudApp *app.App
	once     sync.Once
}

func newWrappedServer(base gen.ServerInterface, srv *Server, a *app.App) *wrappedServer {
	if prev, ok := base.(*wrappedServer); ok {
		base = prev.base
		if a == nil {
			a = prev.cloudApp
		}
	}
	return &wrappedServer{
		srv:      srv,
		base:     base,
		cloudApp: a,
	}
}

// resolve binds the delegated ServerInterface lazily after all registrations
// finish so setting a.Server never shadows an a.StrictServer configured via
// app.WithStrictServer or a later registration.
func (w *wrappedServer) resolve() {
	w.once.Do(func() {
		switch {
		case w.base != nil:
			w.ServerInterface = w.base
		case w.cloudApp != nil && w.cloudApp.StrictServer != nil:
			w.ServerInterface = gen.NewStrictHandlerWithOptions(
				w.cloudApp.StrictServer,
				w.cloudApp.StrictMiddlewares,
				gen.StrictHTTPServerOptions{
					RequestErrorHandlerFunc: func(rw http.ResponseWriter, r *http.Request, err error) {
						httpx.ErrorContext(rw, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
					},
					ResponseErrorHandlerFunc: func(rw http.ResponseWriter, r *http.Request, err error) {
						httpx.FromError(rw, r, err)
					},
				},
			)
		default:
			w.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (w *wrappedServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.resolve()
		next.ServeHTTP(rw, r)
	})
}

func (w *wrappedServer) ListBrowserBackends(rw http.ResponseWriter, r *http.Request, p gen.ListBrowserBackendsParams) {
	w.srv.ListBrowserBackends(rw, r, p)
}
func (w *wrappedServer) CreateBrowserBackend(rw http.ResponseWriter, r *http.Request, p gen.CreateBrowserBackendParams) {
	w.srv.CreateBrowserBackend(rw, r, p)
}
func (w *wrappedServer) GetBrowserBackend(rw http.ResponseWriter, r *http.Request, id string) {
	w.srv.GetBrowserBackend(rw, r, id)
}
func (w *wrappedServer) UpdateBrowserBackend(rw http.ResponseWriter, r *http.Request, id string, p gen.UpdateBrowserBackendParams) {
	w.srv.UpdateBrowserBackend(rw, r, id, p)
}
func (w *wrappedServer) DeleteBrowserBackend(rw http.ResponseWriter, r *http.Request, id string, p gen.DeleteBrowserBackendParams) {
	w.srv.DeleteBrowserBackend(rw, r, id, p)
}
func (w *wrappedServer) TestBrowserBackend(rw http.ResponseWriter, r *http.Request, id string) {
	w.srv.TestBrowserBackend(rw, r, id)
}
func (w *wrappedServer) GetOrgBrowserRouting(rw http.ResponseWriter, r *http.Request) {
	w.srv.GetOrgBrowserRouting(rw, r)
}
func (w *wrappedServer) PutOrgBrowserRouting(rw http.ResponseWriter, r *http.Request, p gen.PutOrgBrowserRoutingParams) {
	w.srv.PutOrgBrowserRouting(rw, r, p)
}
func (w *wrappedServer) PreviewBrowserRouting(rw http.ResponseWriter, r *http.Request) {
	w.srv.PreviewBrowserRouting(rw, r)
}
func (w *wrappedServer) GetBotBrowserRouting(rw http.ResponseWriter, r *http.Request, botID string) {
	w.srv.GetBotBrowserRouting(rw, r, botID)
}
func (w *wrappedServer) PutBotBrowserRouting(rw http.ResponseWriter, r *http.Request, botID string, p gen.PutBotBrowserRoutingParams) {
	w.srv.PutBotBrowserRouting(rw, r, botID, p)
}
func (w *wrappedServer) DeleteBotBrowserRouting(rw http.ResponseWriter, r *http.Request, botID string, p gen.DeleteBotBrowserRoutingParams) {
	w.srv.DeleteBotBrowserRouting(rw, r, botID, p)
}

// WireApp attaches the Browser Backends and Routing REST API handlers to a
// hugo-cloud API App from cmd/hugo-cloud/wire.go. When neither core.store nor
// pre-registered browser backend/routing repositories are present, WireApp
// leaves a.Server unchanged.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var (
		backendsRepo ports.BrowserBackendConfigRepo
		routingRepo  ports.BrowserRoutingRepo
		sessionsRepo BrowserSessionStore
		router       ports.BrowserRouter
		botsRepo     ports.BotRepo[botsstore.Bot]
		txRunner     ports.Tx
		cipher       brwstore.EnvelopeCipher
		auditRec     AuditRecorder
	)

	if raw, ok := a.Repos.Lookup("browser_backends"); ok {
		if r, ok := raw.(ports.BrowserBackendConfigRepo); ok {
			backendsRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("browser_routing"); ok {
		if r, ok := raw.(ports.BrowserRoutingRepo); ok {
			routingRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("browser_sessions"); ok {
		if r, ok := raw.(BrowserSessionStore); ok {
			sessionsRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("browser_router"); ok {
		if r, ok := raw.(ports.BrowserRouter); ok {
			router = r
		}
	}
	if raw, ok := a.Repos.Lookup("bots.bots"); ok {
		if r, ok := raw.(ports.BotRepo[botsstore.Bot]); ok {
			botsRepo = r
		}
	}
	if raw, ok := a.Repos.Lookup("browser_backends.store"); ok {
		if st, ok := raw.(*brwstore.Store); ok && st != nil {
			txRunner = st
			if backendsRepo == nil {
				backendsRepo = st.Backends()
			}
			if routingRepo == nil {
				routingRepo = st.Routing()
			}
			if sessionsRepo == nil {
				sessionsRepo = st.Sessions()
			}
		}
	}
	if txRunner == nil {
		if raw, ok := a.Repos.Lookup("browser_backends.tx"); ok {
			if t, ok := raw.(ports.Tx); ok {
				txRunner = t
			}
		}
	}
	if raw, ok := a.Repos.Lookup("browser_backends.cipher"); ok {
		if c, ok := raw.(brwstore.EnvelopeCipher); ok {
			cipher = c
		}
	}
	if cipher == nil {
		cipher = resolveEnvelopeCipher(a)
	}

	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			brwDialect := brwstore.DialectPostgres
			if cs.Dialect() == corestore.DialectSQLite {
				brwDialect = brwstore.DialectSQLite
			}

			_, isBrwBackends := backendsRepo.(*brwstore.BackendConfigRepo)
			_, isBrwRouting := routingRepo.(*brwstore.RoutingRepo)
			_, isBrwSessions := sessionsRepo.(*brwstore.BrowserSessionRepo)

			// Ensure txRunner and sessionsRepo are always wired from a matching
			// brwstore.Store (sharing the same txContextKey pointer) even when
			// browser_backends and browser_routing were pre-registered on a.Repos
			// without registering browser_backends.store or browser_backends.tx.
			if backendsRepo == nil || routingRepo == nil || sessionsRepo == nil || txRunner == nil {
				opts := []brwstore.StoreOption{
					brwstore.WithClock(a.Clock),
					brwstore.WithLogger(a.Logger),
				}
				if cipher != nil {
					opts = append(opts, brwstore.WithCipher(cipher))
				}
				store, err := brwstore.NewStore(cs.DB(), brwDialect, opts...)
				if err != nil {
					logWireError(a.Logger, "browser_backends_store_init_failed", err)
					return
				}
				if _, exists := a.Repos.Lookup("browser_backends.store"); !exists {
					a.Repos.Register("browser_backends.store", store)
				}
				if backendsRepo == nil || (txRunner == nil && isBrwBackends) {
					backendsRepo = store.Backends()
					a.Repos.Register("browser_backends", backendsRepo)
				}
				if routingRepo == nil || (txRunner == nil && isBrwRouting) {
					routingRepo = store.Routing()
					a.Repos.Register("browser_routing", routingRepo)
				}
				if sessionsRepo == nil || (txRunner == nil && isBrwSessions) {
					sessionsRepo = store.Sessions()
					a.Repos.Register("browser_sessions", sessionsRepo)
				}
				if txRunner == nil {
					txRunner = store
					a.Repos.Register("browser_backends.tx", store)
				}
			}

			if appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithClock(a.Clock), approvals.WithLogger(a.Logger)); err == nil {
				auditRec = &approvalsAuditAdapter{chain: appStore.AuditChain()}
			}
		}
	}
	if txRunner == nil && a.Tx != nil {
		txRunner = a.Tx
	}

	if backendsRepo == nil || routingRepo == nil {
		return
	}

	srv, err := NewServer(Config{
		Backends:    backendsRepo,
		Routing:     routingRepo,
		Sessions:    sessionsRepo,
		Router:      router,
		Bots:        botsRepo,
		Tx:          txRunner,
		Cipher:      cipher,
		Idempotency: a.Repos.Idempotency,
		Audit:       auditRec,
		Clock:       a.Clock,
		Logger:      a.Logger,
	})
	if err != nil {
		logWireError(a.Logger, "browser_backends_server_init_failed", err)
		return
	}
	srv.cloudApp = a

	wrapped := newWrappedServer(a.Server, srv, a)
	if a.Server != nil {
		wrapped.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, wrapped.resolveMiddleware)
	}
	a.Server = wrapped
	a.Repos.Register("api.browser_backends", srv)
}

func resolveEnvelopeCipher(a *app.App) brwstore.EnvelopeCipher {
	if a != nil && a.Secrets != nil {
		if wrapper, err := brwstore.NewSecretKMSWrapper(a.Secrets, brwstore.DefaultKMSKeySecretRef); err == nil {
			if c, err := brwstore.NewEnvelopeCipher(wrapper); err == nil {
				return c
			}
		}
	}
	if rawKey := strings.TrimSpace(os.Getenv("KMS_KEY_TOKENS")); rawKey != "" {
		if wrapper, err := brwstore.NewStaticKMSWrapper([]byte(rawKey)); err == nil {
			if c, err := brwstore.NewEnvelopeCipher(wrapper); err == nil {
				return c
			}
		}
	}
	return nil
}

type approvalsAuditAdapter struct {
	chain *approvals.AuditChain
}

func (*approvalsAuditAdapter) requiresSeparateTx() bool { return true }

func (a *approvalsAuditAdapter) Record(ctx context.Context, entry AuditEntry) error {
	if a == nil || a.chain == nil {
		return nil
	}
	actor := strings.TrimSpace(entry.Actor)
	if actor == "" {
		actor = "system"
	}
	outcome := strings.TrimSpace(entry.Outcome)
	if outcome == "" {
		outcome = "ok"
	}
	var botIDPtr, kindPtr, targetPtr *string
	if id := strings.TrimSpace(entry.BotID); id != "" {
		botIDPtr = &id
	}
	if k := strings.TrimSpace(entry.Kind); k != "" {
		kindPtr = &k
	}
	if t := strings.TrimSpace(entry.Target); t != "" {
		targetPtr = &t
	}
	_, err := a.chain.Append(ctx, approvals.AuditEvent{
		AccountID: entry.AccountID,
		At:        entry.At,
		Actor:     actor,
		BotID:     botIDPtr,
		Action:    entry.Action,
		Kind:      kindPtr,
		Target:    targetPtr,
		Outcome:   outcome,
	})
	return err
}

type defaultHealthProber struct{}

func (defaultHealthProber) Probe(ctx context.Context, cfg ports.BrowserBackendConfig) ProbeResult {
	start := time.Now()
	if !cfg.Enabled {
		return ProbeResult{
			Ok:        false,
			Health:    ports.BrowserHealthDisabled,
			LatencyMs: 0,
			Message:   "backend is disabled",
		}
	}
	if cfg.Kind == ports.BrowserBackendChromeDevToolsMCP {
		if err := ports.ValidateLoopbackDevToolsEndpoint(cfg.EndpointURL); err != nil {
			return ProbeResult{
				Ok:        false,
				Health:    ports.BrowserHealthUnhealthy,
				LatencyMs: time.Since(start).Milliseconds(),
				Message:   "non-loopback chrome-devtools-mcp endpoint refused",
			}
		}
	}
	if cfg.CredentialSource == ports.BrowserCredentialBYOK && !cfg.HasSecret && strings.TrimSpace(cfg.SecretRef) == "" {
		return ProbeResult{
			Ok:        false,
			Health:    ports.BrowserHealthDegraded,
			LatencyMs: time.Since(start).Milliseconds(),
			Message:   "BYOK credential_source configured without stored secret or secret_ref",
		}
	}
	return ProbeResult{
		Ok:        true,
		Health:    ports.BrowserHealthHealthy,
		LatencyMs: time.Since(start).Milliseconds(),
		Message:   "backend configuration validated and ready",
	}
}

// ---- Lazy resolution helpers ----

func (s *Server) resolveEnforcer() (*enforcer.Enforcer, app.Enforcer) {
	if s.enforcer != nil {
		return s.enforcer, s.enforcer
	}
	if s.appEnforcer != nil {
		if concrete, ok := s.appEnforcer.(*enforcer.Enforcer); ok {
			return concrete, s.appEnforcer
		}
		return nil, s.appEnforcer
	}
	if s.cloudApp != nil {
		if s.cloudApp.Enforcer != nil {
			if concrete, ok := s.cloudApp.Enforcer.(*enforcer.Enforcer); ok {
				return concrete, s.cloudApp.Enforcer
			}
			return nil, s.cloudApp.Enforcer
		}
		if s.cloudApp.Repos != nil {
			if raw, ok := s.cloudApp.Repos.Lookup("authz.enforcer"); ok {
				if concrete, ok := raw.(*enforcer.Enforcer); ok {
					return concrete, concrete
				}
				if enf, ok := raw.(app.Enforcer); ok {
					return nil, enf
				}
			}
		}
	}
	return nil, nil
}

func (s *Server) resolveAuthzAuditor() enforcer.AuditRecorder {
	if s.authzAuditor != nil {
		return s.authzAuditor
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("authz.auditor"); ok {
			if aud, ok := raw.(enforcer.AuditRecorder); ok {
				return aud
			}
		}
	}
	return nil
}

func (s *Server) resolveBotLookup() BotLookup {
	if s.botLookup != nil {
		return s.botLookup
	}
	if s.bots != nil {
		return cloudBotLookupAdapter{repo: s.bots}
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("bots.bots"); ok {
			if r, ok := raw.(ports.BotRepo[botsstore.Bot]); ok && r != nil {
				return cloudBotLookupAdapter{repo: r}
			}
		}
	}
	return nil
}

func (s *Server) resolveSessions() BrowserSessionStore {
	if s.sessions != nil {
		return s.sessions
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("browser_sessions"); ok {
			if r, ok := raw.(BrowserSessionStore); ok && r != nil {
				return r
			}
		}
		if raw, ok := s.cloudApp.Repos.Lookup("browser_backends.store"); ok {
			if st, ok := raw.(*brwstore.Store); ok && st != nil {
				return st.Sessions()
			}
		}
	}
	return nil
}

func (s *Server) resolveRouter() ports.BrowserRouter {
	if s.router != nil {
		return s.router
	}
	if s.routerResolver != nil {
		if r := s.routerResolver(); r != nil {
			return r
		}
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil {
		if raw, ok := s.cloudApp.Repos.Lookup("browser_router"); ok {
			if r, ok := raw.(ports.BrowserRouter); ok && r != nil {
				return r
			}
		}
	}
	return s.defaultRouter
}

// resolveIdempotency caches the constructed *httpx.IdempotencyMiddleware so
// concurrent duplicate Idempotency-Key requests always share one inflight
// singleflight map even when Repos.Idempotency is wired lazily on app.App.
func (s *Server) resolveIdempotency() *httpx.IdempotencyMiddleware {
	s.idemMu.Lock()
	defer s.idemMu.Unlock()

	if s.idempotency != nil {
		return s.idempotency
	}
	if s.cloudApp != nil && s.cloudApp.Repos != nil && s.cloudApp.Repos.Idempotency != nil {
		s.idemRepo = s.cloudApp.Repos.Idempotency
		s.idempotency = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  s.idemRepo,
			Clock: s.clock,
		})
		return s.idempotency
	}
	return nil
}

// ---- Authz, audit, idempotency, and HTTP helpers ----

func (s *Server) requireAccountAndAuthz(w http.ResponseWriter, r *http.Request, obj, act string) (string, enforcer.Principal, bool) {
	ctx := r.Context()

	if s.localAuthz != nil {
		acct, actor, status, err := s.localAuthz(ctx, obj, act)
		if err != nil {
			switch status {
			case http.StatusUnauthorized:
				w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
				httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
			case http.StatusForbidden:
				httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
			default:
				httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization check failed"))
			}
			return "", enforcer.Principal{}, false
		}
		return acct, enforcer.Principal{Subject: actor, AccountID: acct}, true
	}

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", enforcer.Principal{}, false
	}

	if s.disableAuthz {
		principal, _ := enforcer.PrincipalFromContext(ctx)
		return accountID, principal, true
	}

	concreteEnf, anyEnf := s.resolveEnforcer()
	if anyEnf == nil {
		s.logOutcome(ctx, accountID, "", "authz_enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return "", enforcer.Principal{}, false
	}

	principal, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	if !hasPrincipal || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return "", enforcer.Principal{}, false
	}

	// Cross-tenant account mismatch returns canonical 404 without existence leak.
	if principal.AccountID != accountID {
		enforcer.RejectCrossTenant(w, r, principal, obj, act, s.resolveAuthzAuditor(), concreteEnf, s.logger)
		return "", enforcer.Principal{}, false
	}

	dom := enforcer.DomainForAccount(accountID)
	allowed, err := anyEnf.Enforce(ctx, principal.Subject, dom, obj, act)
	if err != nil {
		s.logOutcome(ctx, accountID, "", "authz_enforce_error")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization check failed"))
		return "", enforcer.Principal{}, false
	}
	if !allowed {
		s.recordAuthzRefusal(ctx, principal, accountID, obj, act, "casbin_deny", http.StatusForbidden)
		s.logOutcome(ctx, accountID, "", "authz_forbidden")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
		return "", enforcer.Principal{}, false
	}

	return accountID, principal, true
}

func (s *Server) recordAuthzRefusal(ctx context.Context, principal enforcer.Principal, accountID, obj, act, reason string, status int) {
	aud := s.resolveAuthzAuditor()
	if aud == nil {
		return
	}
	_ = aud.RecordAuthzRefusal(ctx, enforcer.RefusalAuditEvent{
		At:        s.clock.Now().UTC(),
		AccountID: accountID,
		Actor:     principal.Subject,
		Obj:       obj,
		Act:       act,
		Target:    obj,
		Outcome:   "deny",
		Reason:    reason,
		Status:    status,
	})
}

func (s *Server) auditRequiresSeparateTx() bool {
	if s.audit == nil {
		return false
	}
	sep, ok := s.audit.(separateTxAuditor)
	return ok && sep.requiresSeparateTx()
}

func (s *Server) recordAuditEntry(ctx context.Context, entry AuditEntry) error {
	if s.audit == nil {
		return nil
	}
	if strings.TrimSpace(entry.Actor) == "" {
		entry.Actor = "local"
	}
	if entry.At.IsZero() {
		entry.At = s.clock.Now().UTC()
	}
	if err := s.audit.Record(ports.WithAccount(ctx, entry.AccountID), entry); err != nil {
		return fmt.Errorf("%w: %v", errAuditFailed, err)
	}
	return nil
}

// mutateAndAudit persists the mutation and its tamper-evident audit_events row
// so no mutation is ever committed without a corresponding audit row:
//   - For separate-tx AuditRecorders (such as approvals.AuditChain on SQLite
//     MaxOpenConns(1)), precheck validates preconditions first (avoiding phantom
//     audit rows on 404/409/422/503), writes the audit_events row FIRST (failing
//     closed with 500 before any mutation begins if auditing fails or ctx is
//     canceled), and then executes mutate inside s.inTx using
//     context.WithoutCancel(ctx) so a client disconnect after auditing cannot
//     leave a half-aborted request.
//   - For tx-compatible AuditRecorders, mutate and recordAuditEntry run inside
//     the same s.inTx transaction so an audit failure rolls back atomically.
func (s *Server) mutateAndAudit(
	ctx context.Context,
	precheck func(ctx context.Context) (AuditEntry, error),
	mutate func(txCtx context.Context) (AuditEntry, error),
) error {
	if s.auditRequiresSeparateTx() {
		entry, err := precheck(ctx)
		if err != nil {
			return err
		}
		if err := s.recordAuditEntry(ctx, entry); err != nil {
			return err
		}
		// Mutation starts only after audit_events is durably appended.
		txCtx := context.WithoutCancel(ctx)
		if err := s.inTx(txCtx, func(innerCtx context.Context) error {
			_, merr := mutate(innerCtx)
			return merr
		}); err != nil {
			abortEntry := entry
			abortEntry.Outcome = "aborted"
			abortEntry.At = s.clock.Now().UTC()
			_ = s.recordAuditEntry(txCtx, abortEntry)
			return err
		}
		return nil
	}

	return s.inTx(ctx, func(txCtx context.Context) error {
		entry, merr := mutate(txCtx)
		if merr != nil {
			return merr
		}
		return s.recordAuditEntry(txCtx, entry)
	})
}

func (s *Server) buildAuditEntry(accountID string, principal enforcer.Principal, botID, action, kind, target, outcome string) AuditEntry {
	actor := strings.TrimSpace(principal.Subject)
	if actor == "" {
		actor = "local"
	}
	return AuditEntry{
		AccountID: accountID,
		Actor:     actor,
		BotID:     botID,
		Action:    action,
		Kind:      kind,
		Target:    target,
		Outcome:   outcome,
		At:        s.clock.Now().UTC(),
	}
}

func (s *Server) withIdempotency(w http.ResponseWriter, r *http.Request, fn func(http.ResponseWriter, *http.Request)) {
	mw := s.resolveIdempotency()
	if mw == nil {
		fn(w, r)
		return
	}
	mw.Middleware(http.HandlerFunc(fn)).ServeHTTP(w, r)
}

func (s *Server) inTx(ctx context.Context, fn func(context.Context) error) error {
	if s.tx == nil {
		return fn(ctx)
	}
	return s.tx.InTx(ctx, fn)
}

func (s *Server) ensureBotOwned(w http.ResponseWriter, r *http.Request, accountID, botID string) bool {
	if err := validateULID("/bot_id", botID); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("bot not found"))
		return false
	}
	lookup := s.resolveBotLookup()
	if lookup == nil {
		return true
	}
	ctx := ports.WithAccount(r.Context(), accountID)
	botAcct, deleted, err := lookup.LookupBot(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("bot not found"))
			return false
		}
		s.writeStoreError(w, r, accountID, botID, "load_bot", err)
		return false
	}
	if (botAcct != "" && botAcct != accountID) || deleted {
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("bot not found"))
		return false
	}
	return true
}

func (s *Server) decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	limited := io.LimitReader(r.Body, maxJSONBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return false
	}
	if int64(len(raw)) > maxJSONBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds 1 MiB limit"))
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must not be empty"))
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must contain a single JSON object"))
		return false
	}
	return true
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", httpx.ContentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) writeValidationError(w http.ResponseWriter, r *http.Request, err error) {
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
		return
	}
	httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
}

func (s *Server) writeStoreError(w http.ResponseWriter, r *http.Request, accountID, targetID, op string, err error) {
	ctx := r.Context()
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
		return
	}
	s.logOutcome(ctx, accountID, targetID, op+"_error")
	switch {
	case errors.Is(err, errBackendInUse):
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("browser backend has active browser sessions; close them before deleting"))
	case errors.Is(err, errKMSUnavailable):
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("secret encryption service unavailable"))
	case errors.Is(err, errAuditFailed):
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("audit logging failed"))
	case errors.Is(err, ports.ErrNotFound):
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
	case errors.Is(err, ports.ErrConflict):
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("version conflict; reload and retry"))
	case errors.Is(err, ports.ErrNonLoopbackDevToolsRefused):
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fieldErr("/endpoint_url", "chrome-devtools-mcp endpoint_url must be loopback or --remote-debugging-pipe"))
	case errors.Is(err, ports.ErrSiteBlocked):
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fieldErr("/url", "url is blocked by sensitive-site policy"))
	case errors.Is(err, ports.ErrInvalidInput):
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
	case errors.Is(err, ports.ErrBackendUnavailable):
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("no healthy browser backend is available for this route"))
	default:
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal server error"))
	}
}

func (s *Server) logOutcome(ctx context.Context, accountID, resourceID, outcome string) {
	if s.logger == nil {
		return
	}
	s.logger.InfoContext(ctx, LogEvent,
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
		slog.String("account_id", accountID),
		slog.String("resource_id", resourceID),
		slog.String("outcome", outcome),
	)
}

func logWireError(logger *slog.Logger, msg string, err error) {
	if logger == nil {
		return
	}
	logger.Error(msg, slog.String("version", buildinfo.FullVersion()), slog.String("error", err.Error()))
}

// ---- Secret encryption helper ----

// prepareEncryptedSecret seals plaintext via s.cipher ahead of starting a
// mutation transaction (so missing/unavailable KMS fails closed with 503 before
// auditing or mutating). When s.cipher is nil, returns (nil, true, nil) only if
// the backing repo exposes SetSecretPlaintext so the repo itself can seal;
// otherwise returns errKMSUnavailable immediately.
func (s *Server) prepareEncryptedSecret(ctx context.Context, accountID, backendID string, plaintext []byte) (ciphertext []byte, delegatePlaintext bool, err error) {
	if len(plaintext) == 0 {
		return nil, false, nil
	}
	if s.cipher == nil {
		type plaintextSetter interface {
			SetSecretPlaintext(ctx context.Context, id string, plaintext []byte) error
		}
		if _, ok := s.backends.(plaintextSetter); ok {
			return nil, true, nil
		}
		return nil, false, errKMSUnavailable
	}
	ct, err := s.cipher.Seal(ctx, accountID, "browser_backends.secret_enc:"+backendID, plaintext)
	if err != nil {
		return nil, false, errKMSUnavailable
	}
	return ct, false, nil
}

func (s *Server) storeEncryptedSecret(ctx context.Context, accountID, backendID string, plaintext []byte, presealed []byte) error {
	if len(presealed) > 0 {
		return s.backends.SetEncryptedSecret(ctx, backendID, presealed)
	}
	if len(plaintext) == 0 {
		return s.backends.SetEncryptedSecret(ctx, backendID, nil)
	}
	// If the backing repo natively supports KMS envelope encryption via SetSecretPlaintext
	// and no explicit cipher override was injected on Server, delegate to it while
	// mapping missing-cipher configuration errors to 503 (never cacheable 422).
	if s.cipher == nil {
		type plaintextSetter interface {
			SetSecretPlaintext(ctx context.Context, id string, plaintext []byte) error
		}
		if ps, ok := s.backends.(plaintextSetter); ok {
			err := ps.SetSecretPlaintext(ctx, backendID, plaintext)
			if err != nil && strings.Contains(strings.ToLower(err.Error()), "cipher not configured") {
				return errKMSUnavailable
			}
			return err
		}
		return errKMSUnavailable
	}
	ct, err := s.cipher.Seal(ctx, accountID, "browser_backends.secret_enc:"+backendID, plaintext)
	if err != nil {
		return errKMSUnavailable
	}
	return s.backends.SetEncryptedSecret(ctx, backendID, ct)
}

// ---- DTO projection helpers (generated api/gen types only) ----

func toGenBackend(cfg ports.BrowserBackendConfig) gen.BrowserBackend {
	cred := cfg.CredentialSource
	if cred == "" {
		cred = ports.BrowserCredentialNone
	}
	health := cfg.Health
	if health == "" {
		health = ports.BrowserHealthUnknown
	}
	out := gen.BrowserBackend{
		Id:               cfg.ID,
		Name:             cfg.Name,
		Kind:             gen.BrowserBackendKind(cfg.Kind),
		Tier:             gen.BrowserTier(cfg.Kind.DefaultTier()),
		RunsOn:           gen.BrowserRunsOn(cfg.RunsOn),
		Enabled:          cfg.Enabled,
		CredentialSource: gen.BrowserCredentialSource(cred),
		HasSecret:        cfg.HasSecret,
		Health:           gen.BrowserBackendHealthState(health),
		LastProbedAt:     cfg.LastProbedAt,
		Version:          cfg.Version,
		CreatedAt:        cfg.CreatedAt.UTC(),
		UpdatedAt:        cfg.UpdatedAt.UTC(),
	}
	if strings.TrimSpace(cfg.EndpointURL) != "" {
		u := cfg.EndpointURL
		out.EndpointUrl = &u
	}
	if strings.TrimSpace(cfg.SecretRef) != "" {
		ref := cfg.SecretRef
		out.SecretRef = &ref
	}
	if len(cfg.Config) > 0 {
		cp := make(map[string]any, len(cfg.Config))
		for k, v := range cfg.Config {
			cp[k] = v
		}
		out.Config = &cp
	}
	return out
}

func toGenBackendOrder(order []ports.BrowserBackendKind) *[]gen.BrowserBackendKind {
	if len(order) == 0 {
		return nil
	}
	out := make([]gen.BrowserBackendKind, len(order))
	for i, k := range order {
		out[i] = gen.BrowserBackendKind(k)
	}
	return &out
}

func toGenRule(r ports.BrowserRoutingRule) gen.BrowserRoutingRule {
	out := gen.BrowserRoutingRule{
		Priority:        r.Priority,
		DomainPattern:   r.DomainPattern,
		Mode:            gen.BrowserRoutingMode(r.Mode),
		BackendOrder:    toGenBackendOrder(r.BackendOrder),
		OfflineFallback: gen.BrowserOfflineFallback(r.OfflineFallback),
	}
	if strings.TrimSpace(r.ID) != "" {
		id := r.ID
		out.Id = &id
	}
	if r.StickyProxy {
		v := true
		out.StickyProxy = &v
	}
	if strings.TrimSpace(r.ProxyCountry) != "" {
		pc := r.ProxyCountry
		out.ProxyCountry = &pc
	}
	if r.PersistentContext {
		v := true
		out.PersistentContext = &v
	}
	if r.Locked {
		v := true
		out.Locked = &v
	}
	if !r.CreatedAt.IsZero() {
		t := r.CreatedAt.UTC()
		out.CreatedAt = &t
	}
	return out
}

func toGenPolicy(p ports.BrowserRoutingPolicy, rules []ports.BrowserRoutingRule, scope gen.BrowserRoutingPolicyScope, botID string, inheritsOrg bool) gen.BrowserRoutingPolicy {
	sm := p.ScreenshotMode
	if sm == "" {
		sm = ports.BrowserScreenshotOnDemand
	}
	genRules := make([]gen.BrowserRoutingRule, 0, len(rules))
	for _, r := range rules {
		genRules = append(genRules, toGenRule(r))
	}
	out := gen.BrowserRoutingPolicy{
		Id:              p.ID,
		Scope:           scope,
		Mode:            gen.BrowserRoutingMode(p.Mode),
		BackendOrder:    toGenBackendOrder(p.BackendOrder),
		OfflineFallback: gen.BrowserOfflineFallback(p.OfflineFallback),
		SnapshotFirst:   p.SnapshotFirst,
		ScreenshotMode:  gen.BrowserScreenshotMode(sm),
		Rules:           genRules,
		Version:         p.Version,
		UpdatedAt:       p.UpdatedAt.UTC(),
	}
	if strings.TrimSpace(botID) != "" {
		id := botID
		out.BotId = &id
		inh := inheritsOrg
		out.InheritsOrgDefault = &inh
	}
	return out
}

func toGenPreview(dec ports.RouteDecision) gen.BrowserRoutingPreviewResponse {
	sm := dec.ScreenshotMode
	if sm == "" {
		sm = ports.BrowserScreenshotOnDemand
	}
	out := gen.BrowserRoutingPreviewResponse{
		Tier:           gen.BrowserTier(dec.Tier),
		Mode:           gen.BrowserRoutingMode(dec.Mode),
		BackendKind:    gen.BrowserBackendKind(dec.BackendKind),
		FallbackOrder:  toGenBackendOrder(dec.FallbackOrder),
		RunsOn:         gen.BrowserRunsOn(dec.RunsOn),
		SnapshotFirst:  dec.SnapshotFirst,
		ScreenshotMode: gen.BrowserScreenshotMode(sm),
	}
	if strings.TrimSpace(dec.BackendID) != "" {
		id := dec.BackendID
		out.BackendId = &id
	}
	if dec.OfflineAction != "" {
		oa := gen.BrowserOfflineFallback(dec.OfflineAction)
		out.OfflineAction = &oa
	}
	if strings.TrimSpace(dec.MatchedRuleID) != "" {
		id := dec.MatchedRuleID
		out.MatchedRuleId = &id
	}
	if strings.TrimSpace(dec.MatchedScope) != "" {
		sc := dec.MatchedScope
		out.MatchedScope = &sc
	}
	if dec.Locked {
		v := true
		out.Locked = &v
	}
	if dec.StickyProxy {
		v := true
		out.StickyProxy = &v
	}
	if strings.TrimSpace(dec.ProxyCountry) != "" {
		pc := dec.ProxyCountry
		out.ProxyCountry = &pc
	}
	if dec.PersistentContext {
		v := true
		out.PersistentContext = &v
	}
	if strings.TrimSpace(dec.Reason) != "" {
		reason := dec.Reason
		out.Reason = &reason
	}
	return out
}

func newULID() string {
	return brwstore.NewULID()
}

func truncateMessage(msg string, maxLen int) string {
	msg = strings.TrimSpace(msg)
	if len(msg) <= maxLen {
		return msg
	}
	return msg[:maxLen]
}
