// Package computerctl implements the HUGO Cloud Computer Control API
// (API-COMPUTER-CTRL): screen WebSocket streaming with separate view/control
// capabilities, interactive WebSocket PTY terminal with start/end auditing,
// browser restart, confined home-directory file operations, and process
// listing/signaling over a companion computer's own tunnel.
package computerctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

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
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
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
	maxWSMessageBytes       = 256 << 10
	defaultTerminalCols     = 80
	defaultTerminalRows     = 24
	maxTerminalDim          = 1000
	defaultScreenFPS        = 15
	maxScreenFPS            = 30
	minScreenQuality        = 10
	maxScreenQuality        = 100
	defaultLeaseRenewWindow = lifecycle.DefaultLeaseRenewInterval
	defaultLeaseTTL         = lifecycle.DefaultLeaseTTL
	maxAuditTargetLen       = 160
)

var (
	// ErrHumanSessionRequired indicates that screen control or takeover was
	// attempted by a non-human, bot, API-key, device, service, or untrusted caller.
	ErrHumanSessionRequired = errors.New("human interactive session required for screen control")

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

// ComputerStore reads tenant-scoped companion computer records from DB-COMPUTERS.
type ComputerStore interface {
	Get(ctx context.Context, id string) (computers.Computer, error)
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
// principal.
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
func (w *AuditChainWriter) AppendAudit(ctx context.Context, ev AuditEvent) (string, error) {
	if w == nil || w.chain == nil {
		return "", nil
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
	Computers       ComputerStore
	Boxes           BoxResolver
	Terminals       TerminalProvider
	Processes       ProcessProvider
	Forwarder       ports.Forwarder
	Leases          *lifecycle.LeaseManager
	Enforcer        app.Enforcer
	RefusalEnforcer *enforcer.Enforcer
	AuthzAuditor    enforcer.AuditRecorder
	Audit           AuditWriter
	Idempotency     ports.Repo[httpx.IdempotencyRecord]
	Bus             ports.Bus
	Clock           ports.Clock
	Logger          *slog.Logger
}

// Handler implements the 8 OpenAPI computerctl operations.
type Handler struct {
	computers       ComputerStore
	boxes           BoxResolver
	terminals       TerminalProvider
	processes       ProcessProvider
	leases          *lifecycle.LeaseManager
	enforcer        app.Enforcer
	refusalEnforcer *enforcer.Enforcer
	authzAuditor    enforcer.AuditRecorder
	audit           AuditWriter
	idempotency     ports.Repo[httpx.IdempotencyRecord]
	bus             ports.Bus
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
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
	boxes := cfg.Boxes
	if boxes == nil && cfg.Forwarder != nil {
		boxes = NewForwarderBoxResolver(cfg.Forwarder)
	}
	terminals := cfg.Terminals
	if terminals == nil && boxes != nil {
		terminals = newBoxExecTerminalProvider(boxes, clk)
	}
	processes := cfg.Processes
	if processes == nil && boxes != nil {
		processes = newBoxProcessProvider(boxes)
	}
	return &Handler{
		computers:       cfg.Computers,
		boxes:           boxes,
		terminals:       terminals,
		processes:       processes,
		leases:          leases,
		enforcer:        cfg.Enforcer,
		refusalEnforcer: cfg.RefusalEnforcer,
		authzAuditor:    cfg.AuthzAuditor,
		audit:           cfg.Audit,
		idempotency:     cfg.Idempotency,
		bus:             cfg.Bus,
		clock:           clk,
		logger:          logger,
		tracer:          otel.Tracer(tracerName),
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
// computers.Store, approvals.AuditChain, Casbin Enforcer, and optional
// BoxResolver/TerminalProvider/ProcessProvider/LeaseManager ports registered in
// a.Repos.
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
				}
			}
			if appStore, err := approvals.OpenGORM(cs.DB(), approvals.WithClock(a.Clock), approvals.WithLogger(a.Logger)); err == nil {
				chain := appStore.AuditChain()
				auditWriter = NewAuditChainWriter(chain)
				authzAuditor = enforcer.NewAuditChainAdapter(chain)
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

	handler := NewHandler(Config{
		Computers:       compStore,
		Boxes:           boxes,
		Terminals:       terminals,
		Processes:       processes,
		Forwarder:       a.Forwarder,
		Leases:          leases,
		Enforcer:        enf,
		RefusalEnforcer: refusalEnf,
		AuthzAuditor:    authzAuditor,
		Audit:           auditWriter,
		Idempotency:     a.Repos.Idempotency,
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
// interactive human session and returns the server-derived canonical takeover
// holder (`user:<id>`). Bots, API keys, devices, service accounts, and untrusted
// callers are strictly rejected regardless of any client-supplied fields.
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

func (h *Handler) recordAudit(ctx context.Context, ev AuditEvent) (string, error) {
	if h == nil || h.audit == nil {
		return "", nil
	}
	if ev.At.IsZero() {
		ev.At = h.clock.Now().UTC()
	}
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

// withIdempotency runs fn behind httpx.Idempotency when an idempotency
// repository is configured, ensuring safe mutation retries and conflict checks.
func (h *Handler) withIdempotency(w http.ResponseWriter, r *http.Request, p enforcer.Principal, fn func(http.ResponseWriter, *http.Request)) {
	if h == nil || h.idempotency == nil {
		fn(w, r)
		return
	}
	ctx := ports.WithAccount(r.Context(), p.AccountID)
	mw := httpx.Idempotency(httpx.IdempotencyConfig{
		Repo:  h.idempotency,
		Clock: h.clock,
	})
	mw(http.HandlerFunc(fn)).ServeHTTP(w, r.WithContext(ctx))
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

func sanitizeAuditTarget(target string) string {
	t := strings.TrimSpace(target)
	if len(t) > maxAuditTargetLen {
		t = t[:maxAuditTargetLen]
	}
	return t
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
	forwarder ports.Forwarder
}

// NewForwarderBoxResolver constructs a BoxResolver over ports.Forwarder.
func NewForwarderBoxResolver(fwd ports.Forwarder) *ForwarderBoxResolver {
	return &ForwarderBoxResolver{forwarder: fwd}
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
	return &tunnelBox{
		forwarder:  r.forwarder,
		computerID: comp.ID,
		deviceID:   devID,
	}, nil
}

// tunnelBox implements ports.Box by forwarding box control requests directly
// through ports.Forwarder to the companion computer's device_id.
type tunnelBox struct {
	forwarder  ports.Forwarder
	computerID string
	deviceID   string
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

func (s *tunnelBoxScreen) Frames(ctx context.Context, sessionID string, out chan<- ports.ScreenFrame) error {
	if out != nil {
		defer close(out)
	}
	var frame ports.ScreenFrame
	if err := (*tunnelBox)(s).forwardJSON(ctx, http.MethodPost, "/box/screen/frame", map[string]string{"session_id": sessionID}, &frame); err != nil {
		return err
	}
	if out != nil && (len(frame.Data) > 0 || frame.Width > 0) {
		select {
		case out <- frame:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	<-ctx.Done()
	return ctx.Err()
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
