// Package computerctl implements the HUGO Cloud Computer Control API
// (API-COMPUTER-CTRL): screen WebSocket streaming with separate view/control
// capabilities, interactive WebSocket PTY terminal with start/end auditing,
// browser restart, confined home-directory file operations, and process
// listing/signaling over a companion computer's own tunnel.
package computerctl

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/cmd/hugo/dev"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	logEventName = "api.api_computer_ctrl"
	tracerName   = "hugo.cloud.api.computerctl"

	codePathEscape          = "path_escape"
	codeFileTooLarge        = "file_too_large"
	codeLeaseLost           = "lease_lost"
	codeLeaseHeld           = "lease_held"
	codeComputerNotRunning  = "bot_offline"
	auditWriteTimeout       = 5 * time.Second
	wsWriteTimeout          = 10 * time.Second
	maxWSMessageBytes       = 256 << 10
	maxTerminalLineBufBytes = 64 << 10
	defaultTerminalCols     = 80
	defaultTerminalRows     = 24
	maxTerminalDim          = 1000
	defaultScreenFPS        = 15
	maxScreenFPS            = 30
	minScreenQuality        = 10
	maxScreenQuality        = 100
	defaultLeaseRenewWindow = lifecycle.DefaultLeaseRenewInterval
	defaultLeaseTTL         = lifecycle.DefaultLeaseTTL
	defaultTunnelFramePoll  = 50 * time.Millisecond
	maxAuditTargetLen       = 160
)

var (
	// ErrHumanSessionRequired indicates that screen control, takeover, or
	// interactive terminal access was attempted by a non-human, bot, API-key,
	// device, service, or untrusted caller.
	ErrHumanSessionRequired = errors.New("human interactive session required for computer control")

	// ErrAuditUnavailable indicates the hash-chained audit writer is unavailable
	// and side effects must fail closed.
	ErrAuditUnavailable = errors.New("audit log unavailable")

	// ErrPolicyDenied indicates F2 Policy.Decide refused or required approval for
	// a mutating computer control action.
	ErrPolicyDenied = errors.New("action denied by policy")

	// ErrCompanionOffline indicates the target companion computer is not running
	// or has no reachable tunnel connection.
	ErrCompanionOffline = fmt.Errorf("%w: companion computer offline", ports.ErrBotOffline)

	// ErrInvalidPID indicates a malformed or non-positive process identifier.
	ErrInvalidPID = fmt.Errorf("%w: pid must be a positive integer", ports.ErrInvalidInput)

	// ErrProtectedPID indicates an attempt to signal container init (PID 1).
	ErrProtectedPID = fmt.Errorf("%w: signaling PID 1 is not permitted", ports.ErrInvalidInput)

	// ErrInvalidSignal indicates an unsupported POSIX signal name.
	ErrInvalidSignal = fmt.Errorf("%w: signal must be one of TERM, KILL, INT, HUP", ports.ErrInvalidInput)
)

var (
	wholeDoubleQuotedAuthHeaderPattern   = regexp.MustCompile(`(?i)("(?:authorization\s*[:=]\s*(?:bearer|basic|token)\s+))(?:\\.|[^"\\])*"`)
	wholeSingleQuotedAuthHeaderPattern   = regexp.MustCompile(`(?i)('(?:authorization\s*[:=]\s*(?:bearer|basic|token)\s+))(?:\\.|[^'\\])*'`)
	wholeDoubleQuotedSecretHeaderPattern = regexp.MustCompile(`(?i)("[a-z0-9_-]*(?:token|secret|password|passwd|passphrase|api[_-]?key|apikey)\s*[:=]\s*)(?:\\.|[^"\\])*"`)
	wholeSingleQuotedSecretHeaderPattern = regexp.MustCompile(`(?i)('[a-z0-9_-]*(?:token|secret|password|passwd|passphrase|api[_-]?key|apikey)\s*[:=]\s*)(?:\\.|[^'\\])*'`)
	quotedAuthHeaderPattern              = regexp.MustCompile(`(?i)(\bauthorization\s*[:=]\s*(?:bearer|basic|token)\s+)(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s"']+)`)
	quotedSecretFlagPattern              = regexp.MustCompile(`(?i)((?:^|[\s"'(\[])(?:--?)?(?:[a-z0-9_-]*[_-])?(?:token|secret|password|passwd|passphrase|api[_-]?key|apikey|authorization|bearer)(?:\s*[:=]\s*|\s+))(?:"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'|[^\s"']+)`)
	extraSecretTokenPattern              = regexp.MustCompile(`\b(?:sk-(?:proj-|live-|test-|ant-)?[A-Za-z0-9_-]{8,}|hugo_[A-Za-z0-9_-]{4,}|gh[pousr]_[A-Za-z0-9]{10,}|xox[baprs]-[A-Za-z0-9-]{10,}|eyJ[A-Za-z0-9_-]{4,}\.eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*)\b`)
)

// ComputerStore reads tenant-scoped companion computer records from DB-COMPUTERS.
type ComputerStore interface {
	Get(ctx context.Context, id string) (computers.Computer, error)
}

// BotStore reads tenant-scoped bot records from DB-BOTS for bot_id ownership validation.
type BotStore interface {
	Get(ctx context.Context, id string) (bots.Bot, error)
}

// BoxResolver resolves a running companion computer's ports.Box client directly
// via the companion's own tunnel/device_id without requiring the local host to
// be online.
type BoxResolver interface {
	ResolveBox(ctx context.Context, comp computers.Computer) (ports.Box, error)
}

// BoxResolverFunc adapts a function into a BoxResolver.
type BoxResolverFunc func(ctx context.Context, comp computers.Computer) (ports.Box, error)

// ResolveBox implements BoxResolver.
func (f BoxResolverFunc) ResolveBox(ctx context.Context, comp computers.Computer) (ports.Box, error) {
	return f(ctx, comp)
}

// TerminalOpenRequest describes parameters for opening an interactive PTY on a
// companion computer. Actor is always derived server-side from the authenticated
// human principal.
type TerminalOpenRequest struct {
	Computer computers.Computer
	BotID    string
	Actor    string
	Cwd      string
	Cols     uint16
	Rows     uint16
}

// TerminalSession represents an active interactive PTY stream bridged over the
// companion tunnel.
type TerminalSession interface {
	ID() string
	Read(ctx context.Context) ([]byte, error)
	Write(ctx context.Context, data []byte) error
	Resize(ctx context.Context, cols, rows uint16) error
	Close(ctx context.Context) error
	ExitCode() (int, bool)
}

// TerminalProvider opens interactive PTY sessions on a companion computer.
type TerminalProvider interface {
	OpenTerminal(ctx context.Context, req TerminalOpenRequest) (TerminalSession, error)
}

// ProcessProvider lists and signals OS processes inside a companion computer.
type ProcessProvider interface {
	ListProcesses(ctx context.Context, comp computers.Computer) ([]gen.ComputerProcess, error)
	KillProcess(ctx context.Context, comp computers.Computer, pid int32, signal string) error
}

// AuditEvent captures one tamper-evident control or session lifecycle event.
// Secrets, tokens, file contents, keystrokes, and terminal I/O are never stored.
type AuditEvent struct {
	AccountID string
	Actor     string
	BotID     string
	RunID     string
	Action    string
	Kind      string
	Target    string
	Outcome   string
	At        time.Time
}

// AuditWriter persists hash-chained audit_events rows and returns the row ID.
type AuditWriter interface {
	AppendAudit(ctx context.Context, ev AuditEvent) (string, error)
}

// AuditChainWriter persists AuditEvent rows into the hash-chained audit_events
// table via *approvals.AuditChain.
type AuditChainWriter struct {
	chain *approvals.AuditChain
}

// NewAuditChainWriter constructs an AuditWriter backed by chain.
func NewAuditChainWriter(chain *approvals.AuditChain) *AuditChainWriter {
	if chain == nil {
		return nil
	}
	return &AuditChainWriter{chain: chain}
}

// AppendAudit appends ev to the account's hash-chained audit log.
// Fails closed with ErrAuditUnavailable when the chain is nil.
func (w *AuditChainWriter) AppendAudit(ctx context.Context, ev AuditEvent) (string, error) {
	if w == nil || w.chain == nil {
		return "", ErrAuditUnavailable
	}
	if strings.TrimSpace(ev.AccountID) == "" {
		return "", ports.ErrMissingAccount
	}
	ctx = ports.WithAccount(ctx, ev.AccountID)

	kind := strings.TrimSpace(ev.Kind)
	if kind == "" {
		kind = "change"
	}
	target := sanitizeAuditTarget(ev.Target)
	row := approvals.AuditEvent{
		AccountID: ev.AccountID,
		At:        ev.At.UTC(),
		Actor:     sanitizeActor(ev.Actor),
		Action:    ev.Action,
		Kind:      &kind,
		Outcome:   ev.Outcome,
	}
	if target != "" {
		row.Target = &target
	}
	if computers.IsValidULID(strings.TrimSpace(ev.BotID)) {
		b := strings.TrimSpace(ev.BotID)
		row.BotID = &b
	}
	if computers.IsValidULID(strings.TrimSpace(ev.RunID)) {
		r := strings.TrimSpace(ev.RunID)
		row.RunID = &r
	}
	persisted, err := w.chain.Append(ctx, row)
	if err != nil {
		return "", err
	}
	return persisted.ID, nil
}

// Config configures the computerctl API Handler.
type Config struct {
	Computers          ComputerStore
	Bots               BotStore
	Boxes              BoxResolver
	Terminals          TerminalProvider
	Processes          ProcessProvider
	Forwarder          ports.Forwarder
	Leases             *lifecycle.LeaseManager
	LeaseRenewInterval time.Duration
	Policy             ports.Policy
	Enforcer           app.Enforcer
	RefusalEnforcer    *enforcer.Enforcer
	AuthzAuditor       enforcer.AuditRecorder
	Audit              AuditWriter
	Idempotency        ports.Repo[httpx.IdempotencyRecord]
	AllowedOrigins     []string
	Bus                ports.Bus
	Clock              ports.Clock
	Logger             *slog.Logger
}

// Handler implements the 8 OpenAPI computerctl operations.
type Handler struct {
	computers          ComputerStore
	bots               BotStore
	boxes              BoxResolver
	terminals          TerminalProvider
	processes          ProcessProvider
	leases             *lifecycle.LeaseManager
	leaseRenewInterval time.Duration
	policy             ports.Policy
	enforcer           app.Enforcer
	refusalEnforcer    *enforcer.Enforcer
	authzAuditor       enforcer.AuditRecorder
	audit              AuditWriter
	idemMW             *httpx.IdempotencyMiddleware
	allowedOrigins     []string
	bus                ports.Bus
	clock              ports.Clock
	logger             *slog.Logger
	tracer             trace.Tracer
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg Config) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	leases := cfg.Leases
	if leases == nil {
		leases = lifecycle.NewLeaseManager(lifecycle.LeaseConfig{
			Clock:      clk,
			DefaultTTL: defaultLeaseTTL,
			Logger:     logger,
		})
	}
	renewInterval := cfg.LeaseRenewInterval
	if renewInterval <= 0 {
		renewInterval = defaultLeaseRenewWindow
	}
	boxes := cfg.Boxes
	if boxes == nil && cfg.Forwarder != nil {
		boxes = NewForwarderBoxResolver(cfg.Forwarder)
	}
	terminals := cfg.Terminals
	if terminals == nil && boxes != nil {
		terminals = newBoxExecTerminalProvider(boxes, cfg.Policy, clk)
	}
	processes := cfg.Processes
	if processes == nil && boxes != nil {
		processes = newBoxProcessProvider(boxes)
	}
	var idemMW *httpx.IdempotencyMiddleware
	if cfg.Idempotency != nil {
		idemMW = httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
			Repo:  cfg.Idempotency,
			Clock: clk,
		})
	}
	return &Handler{
		computers:          cfg.Computers,
		bots:               cfg.Bots,
		boxes:              boxes,
		terminals:          terminals,
		processes:          processes,
		leases:             leases,
		leaseRenewInterval: renewInterval,
		policy:             cfg.Policy,
		enforcer:           cfg.Enforcer,
		refusalEnforcer:    cfg.RefusalEnforcer,
		authzAuditor:       cfg.AuthzAuditor,
		audit:              cfg.Audit,
		idemMW:             idemMW,
		allowedOrigins:     normalizeAllowedOrigins(cfg.AllowedOrigins),
		bus:                cfg.Bus,
		clock:              clk,
		logger:             logger,
		tracer:             otel.Tracer(tracerName),
	}
}

// server composes Handler onto a base gen.ServerInterface while delegating all
// non-computerctl operations to base.
type server struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so the 8 computerctl OpenAPI operations are
// handled by h and all other operations delegate to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newServer(base, h, nil)
	s.resolve()
	return s
}

func newServer(base gen.ServerInterface, h *Handler, a *app.App) *server {
	if prev, ok := base.(*server); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &server{handler: h, base: base, app: a}
}

func (s *server) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *server) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *server) RestartComputerBrowser(w http.ResponseWriter, r *http.Request, computerId string, params gen.RestartComputerBrowserParams) {
	s.handler.RestartComputerBrowser(w, r, computerId, params)
}

func (s *server) OpenComputerScreen(w http.ResponseWriter, r *http.Request, computerId string, params gen.OpenComputerScreenParams) {
	s.handler.OpenComputerScreen(w, r, computerId, params)
}

func (s *server) OpenComputerTerminal(w http.ResponseWriter, r *http.Request, computerId string, params gen.OpenComputerTerminalParams) {
	s.handler.OpenComputerTerminal(w, r, computerId, params)
}

func (s *server) ListComputerFiles(w http.ResponseWriter, r *http.Request, computerId string, params gen.ListComputerFilesParams) {
	s.handler.ListComputerFiles(w, r, computerId, params)
}

func (s *server) ReadComputerFile(w http.ResponseWriter, r *http.Request, computerId string, params gen.ReadComputerFileParams) {
	s.handler.ReadComputerFile(w, r, computerId, params)
}

func (s *server) WriteComputerFile(w http.ResponseWriter, r *http.Request, computerId string, params gen.WriteComputerFileParams) {
	s.handler.WriteComputerFile(w, r, computerId, params)
}

func (s *server) ListComputerProcesses(w http.ResponseWriter, r *http.Request, computerId string, params gen.ListComputerProcessesParams) {
	s.handler.ListComputerProcesses(w, r, computerId, params)
}

func (s *server) KillComputerProcess(w http.ResponseWriter, r *http.Request, computerId string, pid string, params gen.KillComputerProcessParams) {
	s.handler.KillComputerProcess(w, r, computerId, pid, params)
}

// WireApp wires the computerctl API handlers into hugo-cloud's API App from
// cmd/hugo-cloud/wire.go. It composes onto a.Server (preserving prior
// registrations such as authzenforcer's /me handlers) and connects to
// computers.Store, bots.Store, approvals.AuditChain, ports.Policy, Casbin
// Enforcer, and optional BoxResolver/TerminalProvider/ProcessProvider/LeaseManager
// ports registered in a.Repos.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var compStore ComputerStore
	if raw, ok := a.Repos.Lookup("computers.store"); ok {
		switch v := raw.(type) {
		case *computers.Store:
			if v != nil {
				compStore = v.Computers()
			}
		case ComputerStore:
			compStore = v
		}
	}

	var botStore BotStore
	if raw, ok := a.Repos.Lookup("bots.store"); ok {
		switch v := raw.(type) {
		case *bots.Store:
			if v != nil {
				botStore = v.Bots()
			}
		case BotStore:
			botStore = v
		}
	}

	var (
		auditWriter  AuditWriter
		authzAuditor enforcer.AuditRecorder
	)
	if rawCore, ok := a.Repos.Lookup("core.store"); ok {
		if cs, ok := rawCore.(*corestore.Store); ok && cs != nil && cs.DB() != nil {
			if compStore == nil {
				dialect := computers.DialectPostgres
				if cs.Dialect() == corestore.DialectSQLite {
					dialect = computers.DialectSQLite
				}
				if cstore, err := computers.NewStore(cs.DB(), dialect, computers.WithLogger(a.Logger)); err == nil {
					compStore = cstore.Computers()
					a.Repos.Register("computers.store", cstore)
				} else if a.Logger != nil {
					a.Logger.Error(logEventName, slog.String("outcome", "computers_store_init_failed"), slog.String("error", scrubSecretText(err.Error())))
				}
			}
			if botStore == nil {
				dialect := bots.DialectPostgres
				if cs.Dialect() == corestore.DialectSQLite {
					dialect = bots.DialectSQLite
				}
				if bstore, err := bots.New(cs.DB(), dialect, bots.WithLogger(a.Logger), bots.WithClock(a.Clock)); err == nil {
					botStore = bstore.Bots()
					a.Repos.Register("bots.store", bstore)
				} else if a.Logger != nil {
					a.Logger.Error(logEventName, slog.String("outcome", "bots_store_init_failed"), slog.String("error", scrubSecretText(err.Error())))
				}
			}
			if appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithClock(a.Clock), approvals.WithLogger(a.Logger)); err == nil {
				chain := appStore.AuditChain()
				auditWriter = NewAuditChainWriter(chain)
				authzAuditor = enforcer.NewAuditChainAdapter(chain)
			} else if a.Logger != nil {
				// Leave auditWriter nil so recordAudit fails closed with 503.
				a.Logger.Error(logEventName, slog.String("outcome", "audit_chain_init_failed"), slog.String("error", scrubSecretText(err.Error())))
			}
		}
	}

	var (
		enf        app.Enforcer = a.Enforcer
		refusalEnf *enforcer.Enforcer
	)
	if rawEnf, ok := a.Repos.Lookup("authz.enforcer"); ok {
		if e, ok := rawEnf.(*enforcer.Enforcer); ok && e != nil {
			refusalEnf = e
			if enf == nil {
				enf = e
			}
		}
	}

	var boxes BoxResolver
	if raw, ok := a.Repos.Lookup("computerctl.boxes"); ok {
		if b, ok := raw.(BoxResolver); ok {
			boxes = b
		}
	}
	var terminals TerminalProvider
	if raw, ok := a.Repos.Lookup("computerctl.terminals"); ok {
		if t, ok := raw.(TerminalProvider); ok {
			terminals = t
		}
	}
	var processes ProcessProvider
	if raw, ok := a.Repos.Lookup("computerctl.processes"); ok {
		if p, ok := raw.(ProcessProvider); ok {
			processes = p
		}
	}
	var leases *lifecycle.LeaseManager
	if raw, ok := a.Repos.Lookup("computerctl.leases"); ok {
		if l, ok := raw.(*lifecycle.LeaseManager); ok {
			leases = l
		}
	}
	if raw, ok := a.Repos.Lookup("computerctl.audit"); ok {
		if aw, ok := raw.(AuditWriter); ok {
			auditWriter = aw
		}
	}

	var allowedOrigins []string
	if base := strings.TrimSpace(a.Config.BaseURL); base != "" {
		allowedOrigins = append(allowedOrigins, base)
	}

	handler := NewHandler(Config{
		Computers:       compStore,
		Bots:            botStore,
		Boxes:           boxes,
		Terminals:       terminals,
		Processes:       processes,
		Forwarder:       a.Forwarder,
		Leases:          leases,
		Policy:          a.Policy,
		Enforcer:        enf,
		RefusalEnforcer: refusalEnf,
		AuthzAuditor:    authzAuditor,
		Audit:           auditWriter,
		Idempotency:     a.Repos.Idempotency,
		AllowedOrigins:  allowedOrigins,
		Bus:             a.Bus,
		Clock:           a.Clock,
		Logger:          a.Logger,
	})
	a.Repos.Register("computerctl.handler", handler)

	srv := newServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}

// requirePrincipal extracts the authenticated principal from r or writes 401.
func (h *Handler) requirePrincipal(w http.ResponseWriter, r *http.Request) (enforcer.Principal, bool) {
	p, ok := enforcer.PrincipalFromContext(r.Context())
	if !ok || strings.TrimSpace(p.AccountID) == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return enforcer.Principal{}, false
	}
	return p, true
}

// enforceControl evaluates Casbin (computer, control) directly when an enforcer
// is wired (defense-in-depth alongside the HTTP authorization middleware). No
// role names are ever inspected in code.
func (h *Handler) enforceControl(ctx context.Context, p enforcer.Principal) (bool, error) {
	if h == nil || h.enforcer == nil {
		return false, errors.New("authorization enforcer unavailable")
	}
	return h.enforcer.Enforce(ctx, p.Subject, p.Domain(), "computer", "control")
}

// requireControlOrWrite403 enforces Casbin (computer, control) and writes RFC
// 9457 403 forbidden + refusal audit when denied.
func (h *Handler) requireControlOrWrite403(w http.ResponseWriter, r *http.Request, p enforcer.Principal, op string) bool {
	allowed, err := h.enforceControl(r.Context(), p)
	if err != nil {
		h.logOutcome(r.Context(), p.AccountID, "", "", "authz_error")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return false
	}
	if !allowed {
		h.recordAuthzRefusal(r.Context(), p, "control", op, http.StatusForbidden, "policy_deny")
		h.logOutcome(r.Context(), p.AccountID, "", "", "forbidden")
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
		return false
	}
	return true
}

// validateHumanTakeoverPrincipal verifies that p represents an authenticated
// interactive human session and returns the server-derived canonical actor /
// takeover holder (`user:<id>`). Bots, API keys, devices, service accounts, and
// untrusted callers are strictly rejected regardless of any client-supplied fields.
func validateHumanTakeoverPrincipal(p enforcer.Principal) (string, error) {
	sub := strings.TrimSpace(p.Subject)
	if !strings.HasPrefix(sub, enforcer.UserSubjectPrefix) {
		return "", ErrHumanSessionRequired
	}
	uid := strings.TrimSpace(strings.TrimPrefix(sub, enforcer.UserSubjectPrefix))
	if uid == "" {
		return "", ErrHumanSessionRequired
	}
	if p.UserID != "" && strings.TrimSpace(p.UserID) != uid {
		return "", ErrHumanSessionRequired
	}
	if strings.TrimSpace(p.AccountID) == "" {
		return "", ErrHumanSessionRequired
	}
	switch strings.ToLower(strings.TrimSpace(p.AuthMethod)) {
	case "session", dev.TokenUseTestSession, "oidc", "sso", "cookie":
		return enforcer.SubjectForUser(uid), nil
	default:
		return "", ErrHumanSessionRequired
	}
}

// evaluatePolicy checks F2 Policy.Decide before dispatching a mutating computer
// control side effect. Direct authenticated human-operator computer control
// requests run under PolicyModeFull so explicit hard blocks and custom CEL
// deny/ask rules still enforce fail-closed while unblocked operator actions
// succeed by default. When a policy engine is configured, anything other than
// PolicyOutcomeAllow (or any evaluation error) fails closed.
func (h *Handler) evaluatePolicy(ctx context.Context, p enforcer.Principal, botID, opName string, kind ports.ActionKind, target string, meta map[string]string) error {
	if h == nil || h.policy == nil {
		return nil
	}
	tenantCtx := ports.WithAccount(ctx, p.AccountID)
	dec, err := h.policy.Decide(tenantCtx, ports.PolicyRequest{
		AccountID: p.AccountID,
		BotID:     strings.TrimSpace(botID),
		Origin:    "person",
		Mode:      ports.PolicyModeFull,
		Call:      ports.ToolCall{Name: opName},
		Kind:      kind,
		Target:    sanitizeAuditTarget(target),
		Metadata:  meta,
	})
	if err != nil {
		return fmt.Errorf("policy evaluation failed: %w", err)
	}
	if dec.Outcome != ports.PolicyOutcomeAllow {
		reason := strings.TrimSpace(dec.Reason)
		if reason == "" {
			reason = string(dec.Outcome)
		}
		if reason == "" {
			reason = "policy_denied"
		}
		return fmt.Errorf("%w: %s", ErrPolicyDenied, scrubSecretText(reason))
	}
	return nil
}

// requirePolicyOrWriteError runs evaluatePolicy and writes RFC 9457 403
// forbidden (or 503 unavailable on engine error) with a refusal audit event.
func (h *Handler) requirePolicyOrWriteError(w http.ResponseWriter, r *http.Request, p enforcer.Principal, botID, opName string, kind ports.ActionKind, target string, meta map[string]string) bool {
	err := h.evaluatePolicy(r.Context(), p, botID, opName, kind, target, meta)
	if err == nil {
		return true
	}
	if errors.Is(err, ErrPolicyDenied) {
		h.recordAuthzRefusal(r.Context(), p, "control", opName, http.StatusForbidden, "f2_policy_deny")
		h.logOutcome(r.Context(), p.AccountID, botID, "", "policy_denied")
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, ErrPolicyDenied)
		return false
	}
	h.logOutcome(r.Context(), p.AccountID, botID, "", "policy_error")
	httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("policy engine unavailable"))
	return false
}

// validateOptionalBotID validates an optional bot_id query/body field:
// malformed ULIDs return 422 validation_failed; when BotStore is configured,
// missing or cross-tenant bots return 404 not_found via RejectCrossTenant.
func (h *Handler) validateOptionalBotID(w http.ResponseWriter, r *http.Request, p enforcer.Principal, rawBotID, act string) (string, bool) {
	botID := strings.TrimSpace(rawBotID)
	if botID == "" {
		return "", true
	}
	if !computers.IsValidULID(botID) {
		httpx.ErrorContext(w, r.Context(), http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("bot_id must be a valid ULID"))
		return "", false
	}
	if h == nil || h.bots == nil {
		return botID, true
	}
	ctx := ports.WithAccount(r.Context(), p.AccountID)
	bot, err := h.bots.Get(ctx, botID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrInvalidInput) {
			enforcer.RejectCrossTenant(w, r, p, "bot", act, h.authzAuditor, h.refusalEnforcer, h.logger)
			h.logOutcome(r.Context(), p.AccountID, "", "", "bot_not_found")
			return "", false
		}
		h.logOutcome(r.Context(), p.AccountID, "", "", "bot_store_error")
		httpx.FromError(w, r, err)
		return "", false
	}
	if strings.TrimSpace(bot.AccountID) != strings.TrimSpace(p.AccountID) {
		enforcer.RejectCrossTenant(w, r, p, "bot", act, h.authzAuditor, h.refusalEnforcer, h.logger)
		h.logOutcome(r.Context(), p.AccountID, "", "", "bot_cross_tenant_denied")
		return "", false
	}
	return botID, true
}

// lookupComputer loads computerID within the authenticated caller's tenant.
// When the row does not exist in the caller's tenant (including when it belongs
// to another tenant), it writes the canonical 404 application/problem+json
// response via enforcer.RejectCrossTenant with a refusal audit omitting any
// target tenant or computer name.
func (h *Handler) lookupComputer(w http.ResponseWriter, r *http.Request, p enforcer.Principal, computerID, act string) (computers.Computer, bool) {
	id := strings.TrimSpace(computerID)
	if id == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("computerId is required"))
		return computers.Computer{}, false
	}
	if h.computers == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("computer store unavailable"))
		return computers.Computer{}, false
	}
	ctx := ports.WithAccount(r.Context(), p.AccountID)
	comp, err := h.computers.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) || errors.Is(err, ports.ErrComputerNotFound) || errors.Is(err, ports.ErrInvalidInput) {
			enforcer.RejectCrossTenant(w, r, p, "computer", act, h.authzAuditor, h.refusalEnforcer, h.logger)
			h.logOutcome(r.Context(), p.AccountID, "", "", "not_found")
			return computers.Computer{}, false
		}
		h.logOutcome(r.Context(), p.AccountID, "", "", "store_error")
		httpx.FromError(w, r, err)
		return computers.Computer{}, false
	}
	if strings.TrimSpace(comp.AccountID) != strings.TrimSpace(p.AccountID) {
		enforcer.RejectCrossTenant(w, r, p, "computer", act, h.authzAuditor, h.refusalEnforcer, h.logger)
		h.logOutcome(r.Context(), p.AccountID, "", "", "cross_tenant_denied")
		return computers.Computer{}, false
	}
	return comp, true
}

// resolveBox resolves the companion's ports.Box through its own tunnel/device.
// It fails with 503 bot_offline when the companion is not running or unreachable,
// without ever requiring the bot's local host to be online.
func (h *Handler) resolveBox(w http.ResponseWriter, r *http.Request, p enforcer.Principal, comp computers.Computer) (ports.Box, bool) {
	if !isComputerControllableState(comp.State) {
		h.logOutcome(r.Context(), p.AccountID, "", "", "computer_not_running")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, codeComputerNotRunning, ports.ErrComputerNotRunning)
		return nil, false
	}
	if h.boxes == nil {
		h.logOutcome(r.Context(), p.AccountID, "", "", "box_resolver_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, codeComputerNotRunning, ErrCompanionOffline)
		return nil, false
	}
	ctx := ports.WithAccount(r.Context(), p.AccountID)
	box, err := h.boxes.ResolveBox(ctx, comp)
	if err != nil || box == nil {
		h.logOutcome(r.Context(), p.AccountID, "", "", "box_unreachable")
		if err == nil {
			err = ErrCompanionOffline
		}
		h.writeBoxError(w, r, err)
		return nil, false
	}
	return box, true
}

func isComputerControllableState(state string) bool {
	s := strings.ToLower(strings.TrimSpace(state))
	return s == "" || s == "running"
}

func (h *Handler) writeBoxError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ports.ErrPathEscape):
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, codePathEscape, errors.New("path escapes companion home directory"))
	case errors.Is(err, ports.ErrBoxFileTooLarge):
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, codeFileTooLarge, errors.New("file exceeds 100 MB limit"))
	case errors.Is(err, ports.ErrBoxLeaseLost):
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, codeLeaseLost, errors.New("screen control lease lost"))
	case errors.Is(err, lifecycle.ErrLeaseHeld):
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, codeLeaseHeld, errors.New("computer control lease held by another controller"))
	case errors.Is(err, ports.ErrComputerNotRunning), errors.Is(err, ports.ErrBotOffline), errors.Is(err, ports.ErrProviderUnavailable):
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, codeComputerNotRunning, errors.New("companion computer is offline or not running"))
	case errors.Is(err, ports.ErrNotFound), errors.Is(err, ports.ErrBoxFileNotFound), errors.Is(err, ports.ErrComputerNotFound):
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
	case errors.Is(err, ports.ErrBoxIsDir), errors.Is(err, ports.ErrBoxNotDir), errors.Is(err, ports.ErrBoxDirNotEmpty):
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
	case errors.Is(err, ports.ErrInvalidInput):
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
	case errors.Is(err, ports.ErrBoxForbidden):
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
	default:
		httpx.FromError(w, r, err)
	}
}

// recordAudit writes a tamper-evident hash-chained audit row, failing closed
// with ErrAuditUnavailable when no audit writer is configured.
func (h *Handler) recordAudit(ctx context.Context, ev AuditEvent) (string, error) {
	if h == nil || h.audit == nil {
		return "", ErrAuditUnavailable
	}
	if ev.At.IsZero() {
		ev.At = h.clock.Now().UTC()
	}
	ev.Target = sanitizeAuditTarget(ev.Target)
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditWriteTimeout)
	defer cancel()
	return h.audit.AppendAudit(auditCtx, ev)
}

func (h *Handler) recordAuthzRefusal(ctx context.Context, p enforcer.Principal, act, op string, status int, reason string) {
	if h == nil {
		return
	}
	if h.authzAuditor != nil {
		auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), auditWriteTimeout)
		defer cancel()
		_ = h.authzAuditor.RecordAuthzRefusal(auditCtx, enforcer.RefusalAuditEvent{
			At:        h.clock.Now().UTC(),
			AccountID: p.AccountID,
			Actor:     sanitizeActor(p.Subject),
			Obj:       "computer",
			Act:       act,
			Operation: op,
			Target:    "computer",
			Outcome:   "deny",
			Reason:    reason,
			Status:    status,
		})
	} else if h.audit != nil {
		_, _ = h.recordAudit(ctx, AuditEvent{
			AccountID: p.AccountID,
			Actor:     sanitizeActor(p.Subject),
			Action:    "computer." + op,
			Kind:      "change",
			Target:    "computer",
			Outcome:   "deny",
		})
	}
}

// withIdempotency runs fn behind the Handler's shared httpx.IdempotencyMiddleware
// instance (preserving singleflight inflight coordination across concurrent
// retries) with keys scoped per (accountID, principal.Subject, method, path, key).
func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, p enforcer.Principal, fn func(http.ResponseWriter, *http.Request)) {
	if h == nil || h.idemMW == nil {
		fn(w, r)
		return
	}
	vals := r.Header.Values(httpx.HeaderIdempotencyKey)
	if len(vals) == 0 {
		fn(w, r)
		return
	}
	rawKey := vals[0]
	if strings.TrimSpace(rawKey) == "" {
		httpx.ErrorContext(
			w,
			r.Context(),
			http.StatusBadRequest,
			httpx.CodeInvalidRequest,
			httpx.Problem{
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			},
		)
		return
	}
	ctx := ports.WithAccount(r.Context(), p.AccountID)
	req := r.Clone(ctx)
	if normKey, valid := normalizeRawIdempotencyKey(rawKey); valid {
		sum := sha256.Sum256([]byte(
			strings.TrimSpace(p.AccountID) + "\x00" +
				strings.TrimSpace(p.Subject) + "\x00" +
				strings.ToUpper(r.Method) + "\x00" +
				r.URL.Path + "\x00" +
				normKey,
		))
		req.Header = r.Header.Clone()
		req.Header.Set(httpx.HeaderIdempotencyKey, hex.EncodeToString(sum[:]))
	}
	h.idemMW.Middleware(http.HandlerFunc(fn)).ServeHTTP(w, req)
}

func normalizeRawIdempotencyKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
		return "", false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return "", false
		}
	}
	return key, true
}

// normalizeAllowedOrigins validates configured origin strings, stripping empty
// values and rejecting any wildcard patterns.
func normalizeAllowedOrigins(raw []string) []string {
	if len(raw) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		s := strings.TrimSpace(entry)
		if s == "" || strings.Contains(s, "*") {
			continue
		}
		if strings.Contains(s, "://") {
			u, err := url.Parse(s)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				continue
			}
			norm := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
			if _, dup := seen[norm]; !dup {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
			continue
		}
		norm := strings.ToLower(s)
		if _, dup := seen[norm]; !dup {
			seen[norm] = struct{}{}
			out = append(out, norm)
		}
	}
	return out
}

// validateWSOrigin validates the HTTP Origin header on WebSocket upgrade
// requests before allocating box sessions or leases. Requests with no Origin
// header (native/CLI/desktop clients) are allowed; browser requests with an
// Origin header must match r.Host or an explicitly configured non-wildcard
// AllowedOrigins entry.
func (h *Handler) validateWSOrigin(w http.ResponseWriter, r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("websocket origin not allowed"))
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	originSchemeHost := strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
	originHost := strings.ToLower(u.Host)
	for _, allowed := range h.allowedOrigins {
		if strings.Contains(allowed, "://") {
			if originSchemeHost == allowed {
				return true
			}
		} else if originHost == allowed {
			return true
		}
	}
	httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("websocket origin not allowed"))
	return false
}

// wsAcceptOptions returns strict coder/websocket AcceptOptions with
// InsecureSkipVerify explicitly disabled.
func (h *Handler) wsAcceptOptions() *websocket.AcceptOptions {
	opts := &websocket.AcceptOptions{
		InsecureSkipVerify: false,
	}
	if len(h.allowedOrigins) > 0 {
		opts.OriginPatterns = append([]string(nil), h.allowedOrigins...)
	}
	return opts
}

func (h *Handler) logOutcome(ctx context.Context, accountID, botID, runID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, logEventName,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", strings.TrimSpace(botID)),
		slog.String("run_id", strings.TrimSpace(runID)),
		slog.String("outcome", strings.TrimSpace(outcome)),
	)
}

func (h *Handler) startSpan(ctx context.Context, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if h == nil || h.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return h.tracer.Start(ctx, name, trace.WithAttributes(attrs...))
}

func sanitizeActor(sub string) string {
	s := strings.TrimSpace(sub)
	if s == "" || strings.Contains(s, "@") {
		return "unknown"
	}
	return s
}

// scrubSecretText redacts quoted and unquoted CLI secret flags, Authorization
// headers, URL userinfo credentials, PEM blocks, JWTs, and provider tokens
// (sk-, hugo_, ghp_/ghs_/..., xox...) via telemetry.ScrubString and flag rules.
func scrubSecretText(s string) string {
	if s == "" {
		return s
	}
	out := wholeDoubleQuotedAuthHeaderPattern.ReplaceAllString(s, `${1}`+telemetry.RedactedPlaceholder+`"`)
	out = wholeSingleQuotedAuthHeaderPattern.ReplaceAllString(out, `${1}`+telemetry.RedactedPlaceholder+`'`)
	out = wholeDoubleQuotedSecretHeaderPattern.ReplaceAllString(out, `${1}`+telemetry.RedactedPlaceholder+`"`)
	out = wholeSingleQuotedSecretHeaderPattern.ReplaceAllString(out, `${1}`+telemetry.RedactedPlaceholder+`'`)
	out = quotedAuthHeaderPattern.ReplaceAllStringFunc(out, func(match string) string {
		parts := quotedAuthHeaderPattern.FindStringSubmatch(match)
		if len(parts) < 2 {
			return telemetry.RedactedPlaceholder
		}
		val := strings.TrimPrefix(match, parts[1])
		return parts[1] + redactPreservingQuotes(val)
	})
	out = quotedSecretFlagPattern.ReplaceAllStringFunc(out, func(match string) string {
		parts := quotedSecretFlagPattern.FindStringSubmatch(match)
		if len(parts) < 2 {
			return telemetry.RedactedPlaceholder
		}
		val := strings.TrimPrefix(match, parts[1])
		// Keep already-redacted Authorization: Bearer/Basic/Token headers clean.
		if strings.EqualFold(val, "bearer") || strings.EqualFold(val, "basic") || strings.EqualFold(val, "token") {
			return match
		}
		return parts[1] + redactPreservingQuotes(val)
	})
	out = telemetry.ScrubString(out, false)
	out = extraSecretTokenPattern.ReplaceAllString(out, telemetry.RedactedPlaceholder)
	return out
}

func redactPreservingQuotes(val string) string {
	if len(val) >= 2 && val[0] == '"' && val[len(val)-1] == '"' {
		return `"` + telemetry.RedactedPlaceholder + `"`
	}
	if len(val) >= 2 && val[0] == '\'' && val[len(val)-1] == '\'' {
		return `'` + telemetry.RedactedPlaceholder + `'`
	}
	return telemetry.RedactedPlaceholder
}

// sanitizeAuditTarget scrubs secrets from target, removes invalid UTF-8
// sequences, and truncates strictly on a valid UTF-8 rune boundary <= maxAuditTargetLen.
func sanitizeAuditTarget(target string) string {
	t := scrubSecretText(strings.TrimSpace(target))
	if !utf8.ValidString(t) {
		t = strings.ToValidUTF8(t, "")
	}
	if len(t) <= maxAuditTargetLen {
		return t
	}
	cut := 0
	for i, r := range t {
		end := i + utf8.RuneLen(r)
		if end > maxAuditTargetLen {
			break
		}
		cut = end
	}
	return t[:cut]
}

// cleanRelativeHomePath validates and normalizes a path confined strictly inside
// ports.BoxHomeDir (/home/hugo). It rejects NUL bytes, leading traversal (".."),
// and absolute paths outside /home/hugo with ports.ErrPathEscape.
func cleanRelativeHomePath(raw string, allowEmpty bool) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", fmt.Errorf("%w: NUL byte in path", ports.ErrPathEscape)
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "." {
		if allowEmpty {
			return ".", nil
		}
		return "", fmt.Errorf("%w: path is required", ports.ErrInvalidInput)
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		home := strings.TrimRight(ports.BoxHomeDir, "/")
		if normalized == home {
			if allowEmpty {
				return ".", nil
			}
			return "", fmt.Errorf("%w: path must name a file under %s", ports.ErrInvalidInput, ports.BoxHomeDir)
		}
		if !strings.HasPrefix(normalized, home+"/") {
			return "", fmt.Errorf("%w: path outside %s", ports.ErrPathEscape, ports.BoxHomeDir)
		}
		normalized = strings.TrimPrefix(normalized, home+"/")
	}
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: parent traversal not permitted", ports.ErrPathEscape)
		}
	}
	cleaned := path.Clean("/" + normalized)
	rel := strings.TrimPrefix(cleaned, "/")
	if rel == "" {
		if allowEmpty {
			return ".", nil
		}
		return "", fmt.Errorf("%w: path is required", ports.ErrInvalidInput)
	}
	return rel, nil
}

func decodeOptionalJSONBody(r *http.Request, dst any) error {
	if r == nil || r.Body == nil {
		return nil
	}
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return fmt.Errorf("%w: read request body: %v", ports.ErrInvalidInput, err)
	}
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		return nil
	}
	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("%w: invalid JSON body", ports.ErrInvalidInput)
	}
	return nil
}

func deviceIDOf(comp computers.Computer) string {
	if comp.DeviceID == nil {
		return ""
	}
	return strings.TrimSpace(*comp.DeviceID)
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	v := s
	return &v
}

// execBuffered invokes box.Exec and collects stdout and stderr chunks into buffers.
func execBuffered(ctx context.Context, box ports.Box, req ports.ExecRequest) (stdout, stderr []byte, res *ports.ExecResult, err error) {
	ch := make(chan ports.ExecChunk, 32)
	var outBuf, errBuf bytes.Buffer
	done := make(chan struct{})
	go func() {
		defer close(done)
		for chunk := range ch {
			switch chunk.Stream {
			case ports.ExecStreamStderr:
				_, _ = errBuf.Write(chunk.Data)
			default:
				_, _ = outBuf.Write(chunk.Data)
			}
		}
	}()
	res, err = box.Exec(ctx, req, ch)
	<-done
	return outBuf.Bytes(), errBuf.Bytes(), res, err
}

// ForwarderBoxResolver resolves a companion computer's ports.Box by forwarding
// control RPCs directly to the companion's own device_id over ports.Forwarder.
// This path works even when the bot's local host hugod is stopped or offline.
type ForwarderBoxResolver struct {
	forwarder     ports.Forwarder
	framePollWait time.Duration
}

// NewForwarderBoxResolver constructs a BoxResolver over ports.Forwarder.
func NewForwarderBoxResolver(fwd ports.Forwarder) *ForwarderBoxResolver {
	return &ForwarderBoxResolver{
		forwarder:     fwd,
		framePollWait: defaultTunnelFramePoll,
	}
}

// ResolveBox verifies the companion has a device_id and returns a
// tunnel-backed ports.Box client targeting that companion device.
func (r *ForwarderBoxResolver) ResolveBox(_ context.Context, comp computers.Computer) (ports.Box, error) {
	if r == nil || r.forwarder == nil {
		return nil, ErrCompanionOffline
	}
	devID := deviceIDOf(comp)
	if devID == "" {
		return nil, ErrCompanionOffline
	}
	pollWait := r.framePollWait
	if pollWait <= 0 {
		pollWait = defaultTunnelFramePoll
	}
	return &tunnelBox{
		forwarder:     r.forwarder,
		computerID:    comp.ID,
		deviceID:      devID,
		framePollWait: pollWait,
	}, nil
}

// tunnelBox implements ports.Box by forwarding box control requests directly
// through ports.Forwarder to the companion computer's device_id.
type tunnelBox struct {
	forwarder     ports.Forwarder
	computerID    string
	deviceID      string
	framePollWait time.Duration
}

var _ ports.Box = (*tunnelBox)(nil)

type forwardResponseRecorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newForwardResponseRecorder() *forwardResponseRecorder {
	return &forwardResponseRecorder{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (r *forwardResponseRecorder) Header() http.Header         { return r.header }
func (r *forwardResponseRecorder) WriteHeader(code int)        { r.status = code }
func (r *forwardResponseRecorder) Write(p []byte) (int, error) { return r.body.Write(p) }

func (b *tunnelBox) forwardJSON(ctx context.Context, method, endpoint string, reqBody, respDst any) error {
	var body []byte
	if reqBody != nil {
		var err error
		body, err = json.Marshal(reqBody)
		if err != nil {
			return err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://companion.local"+endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	rec := newForwardResponseRecorder()
	if err := b.forwarder.Forward(rec, req, b.deviceID); err != nil {
		return err
	}
	if rec.status >= 400 {
		switch rec.status {
		case http.StatusNotFound:
			return ports.ErrBoxFileNotFound
		case http.StatusForbidden:
			return ports.ErrBoxForbidden
		case http.StatusConflict:
			return ports.ErrBoxLeaseLost
		case http.StatusRequestEntityTooLarge:
			return ports.ErrBoxFileTooLarge
		case http.StatusBadRequest, http.StatusUnprocessableEntity:
			if strings.Contains(strings.ToLower(rec.body.String()), "escape") {
				return ports.ErrPathEscape
			}
			return ports.ErrInvalidInput
		case http.StatusServiceUnavailable:
			return ports.ErrComputerNotRunning
		default:
			return fmt.Errorf("companion tunnel returned status %d", rec.status)
		}
	}
	if respDst != nil && rec.body.Len() > 0 {
		if err := json.Unmarshal(rec.body.Bytes(), respDst); err != nil {
			return fmt.Errorf("decode companion response: %w", err)
		}
	}
	return nil
}

type tunnelExecResponse struct {
	Result ports.ExecResult  `json:"result"`
	Chunks []ports.ExecChunk `json:"chunks,omitempty"`
}

func (b *tunnelBox) Exec(ctx context.Context, req ports.ExecRequest, out chan<- ports.ExecChunk) (*ports.ExecResult, error) {
	if out != nil {
		defer close(out)
	}
	var wire tunnelExecResponse
	if err := b.forwardJSON(ctx, http.MethodPost, "/box/exec", req, &wire); err != nil {
		return nil, err
	}
	if out != nil {
		for _, chunk := range wire.Chunks {
			select {
			case out <- chunk:
			case <-ctx.Done():
				return &wire.Result, ctx.Err()
			}
		}
	}
	return &wire.Result, nil
}

func (b *tunnelBox) Files() ports.BoxFiles     { return (*tunnelBoxFiles)(b) }
func (b *tunnelBox) Browser() ports.BoxBrowser { return (*tunnelBoxBrowser)(b) }
func (b *tunnelBox) Screen() ports.BoxScreen   { return (*tunnelBoxScreen)(b) }

func (b *tunnelBox) Input(ctx context.Context, req ports.InputRequest) (*ports.InputResult, error) {
	var out ports.InputResult
	if err := b.forwardJSON(ctx, http.MethodPost, "/box/input", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (b *tunnelBox) Health(ctx context.Context) (*ports.BoxHealth, error) {
	var out ports.BoxHealth
	if err := b.forwardJSON(ctx, http.MethodGet, "/box/health", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (b *tunnelBox) Close() error { return nil }

type tunnelBoxFiles tunnelBox

func (f *tunnelBoxFiles) Read(ctx context.Context, req ports.FileReadRequest) (*ports.FileReadResult, error) {
	var out ports.FileReadResult
	if err := (*tunnelBox)(f).forwardJSON(ctx, http.MethodPost, "/box/files/read", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *tunnelBoxFiles) Write(ctx context.Context, req ports.FileWriteRequest) (*ports.FileWriteResult, error) {
	var out ports.FileWriteResult
	if err := (*tunnelBox)(f).forwardJSON(ctx, http.MethodPost, "/box/files/write", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *tunnelBoxFiles) List(ctx context.Context, req ports.FileListRequest) (*ports.FileListResult, error) {
	var out ports.FileListResult
	if err := (*tunnelBox)(f).forwardJSON(ctx, http.MethodPost, "/box/files/list", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *tunnelBoxFiles) Stat(ctx context.Context, req ports.FileStatRequest) (*ports.FileStatResult, error) {
	var out ports.FileStatResult
	if err := (*tunnelBox)(f).forwardJSON(ctx, http.MethodPost, "/box/files/stat", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *tunnelBoxFiles) Delete(ctx context.Context, req ports.FileDeleteRequest) (*ports.FileDeleteResult, error) {
	var out ports.FileDeleteResult
	if err := (*tunnelBox)(f).forwardJSON(ctx, http.MethodPost, "/box/files/delete", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (f *tunnelBoxFiles) Watch(_ context.Context, _ ports.FileWatchRequest, out chan<- ports.FileWatchEvent) error {
	if out != nil {
		close(out)
	}
	return ports.ErrInvalidInput
}

type tunnelBoxBrowser tunnelBox

func (br *tunnelBoxBrowser) Ensure(ctx context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	var out ports.BrowserSessionInfo
	if err := (*tunnelBox)(br).forwardJSON(ctx, http.MethodPost, "/box/browser/ensure", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (br *tunnelBoxBrowser) Restart(ctx context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	var out ports.BrowserRestartResult
	if err := (*tunnelBox)(br).forwardJSON(ctx, http.MethodPost, "/box/browser/restart", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (br *tunnelBoxBrowser) Status(ctx context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	var out ports.BrowserSessionInfo
	if err := (*tunnelBox)(br).forwardJSON(ctx, http.MethodPost, "/box/browser/status", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type tunnelBoxScreen tunnelBox

func (s *tunnelBoxScreen) Open(ctx context.Context, req ports.ScreenOpenRequest) (*ports.ScreenSession, error) {
	var out ports.ScreenSession
	if err := (*tunnelBox)(s).forwardJSON(ctx, http.MethodPost, "/box/screen/open", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

type tunnelFrameRequest struct {
	SessionID string `json:"session_id"`
	AfterSeq  uint64 `json:"after_seq,omitempty"`
}

// Frames continuously polls /box/screen/frame until ctx is canceled or the
// companion reports session termination / offline status.
func (s *tunnelBoxScreen) Frames(ctx context.Context, sessionID string, out chan<- ports.ScreenFrame) error {
	if out != nil {
		defer close(out)
	}
	tb := (*tunnelBox)(s)
	pollWait := tb.framePollWait
	if pollWait <= 0 {
		pollWait = defaultTunnelFramePoll
	}

	var lastSeq uint64
	timer := time.NewTimer(0)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}

		var frame ports.ScreenFrame
		err := tb.forwardJSON(ctx, http.MethodPost, "/box/screen/frame", tunnelFrameRequest{
			SessionID: sessionID,
			AfterSeq:  lastSeq,
		}, &frame)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, ports.ErrBoxFileNotFound) ||
				errors.Is(err, ports.ErrBoxForbidden) ||
				errors.Is(err, ports.ErrBotOffline) ||
				errors.Is(err, ports.ErrComputerNotRunning) {
				return err
			}
			timer.Reset(pollWait)
			continue
		}

		hasPayload := len(frame.Data) > 0 || frame.Width > 0
		isNewFrame := frame.Seq == 0 || frame.Seq > lastSeq
		if hasPayload && isNewFrame {
			if frame.Seq > lastSeq {
				lastSeq = frame.Seq
			}
			if out != nil {
				select {
				case out <- frame:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
		}
		timer.Reset(pollWait)
	}
}

func (s *tunnelBoxScreen) AcquireLease(ctx context.Context, req ports.ScreenLeaseRequest) (*ports.ScreenLease, error) {
	var out ports.ScreenLease
	if err := (*tunnelBox)(s).forwardJSON(ctx, http.MethodPost, "/box/screen/acquire_lease", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (s *tunnelBoxScreen) ReleaseLease(ctx context.Context, req ports.ScreenReleaseLeaseRequest) error {
	return (*tunnelBox)(s).forwardJSON(ctx, http.MethodPost, "/box/screen/release_lease", req, nil)
}

func (s *tunnelBoxScreen) Revoke(ctx context.Context, req ports.ScreenRevokeRequest) error {
	return (*tunnelBox)(s).forwardJSON(ctx, http.MethodPost, "/box/screen/revoke", req, nil)
}
