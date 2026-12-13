package transfers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/go-chi/chi/v5"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/internal/transfer"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// RepoNameHandler registers the transfers HTTP handler on app.App.Repos.
	RepoNameHandler = "cloud.api.transfers"
	// RepoNameService registers the transfers Service on app.App.Repos.
	RepoNameService = "transfers.service"
	// RepoNameStore registers the transfers Store on app.App.Repos.
	RepoNameStore = "transfers.store"
)

type strictBridge struct {
	gen.StrictServerInterface
	handler *Handler
}

func (b *strictBridge) CreateRunTransfer(ctx context.Context, req gen.CreateRunTransferRequestObject) (gen.CreateRunTransferResponseObject, error) {
	return b.handler.CreateRunTransfer(ctx, req)
}
func (b *strictBridge) ListRunTransfers(ctx context.Context, req gen.ListRunTransfersRequestObject) (gen.ListRunTransfersResponseObject, error) {
	return b.handler.ListRunTransfers(ctx, req)
}
func (b *strictBridge) TransferBotTasks(ctx context.Context, req gen.TransferBotTasksRequestObject) (gen.TransferBotTasksResponseObject, error) {
	return b.handler.TransferBotTasks(ctx, req)
}
func (b *strictBridge) GetRunTransfer(ctx context.Context, req gen.GetRunTransferRequestObject) (gen.GetRunTransferResponseObject, error) {
	return b.handler.GetRunTransfer(ctx, req)
}
func (b *strictBridge) CancelRunTransfer(ctx context.Context, req gen.CancelRunTransferRequestObject) (gen.CancelRunTransferResponseObject, error) {
	return b.handler.CancelRunTransfer(ctx, req)
}

type transfersServer struct {
	gen.ServerInterface
	strict      gen.ServerInterface
	handler     *Handler
	idempotency *httpx.IdempotencyMiddleware
	base        gen.ServerInterface
	app         *cloudapp.App
	once        sync.Once
}

// WrapServer composes h's 5 strict-server transfer operations onto base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newTransfersServer(base, h, nil)
	s.resolve()
	return s
}

func newTransfersServer(base gen.ServerInterface, h *Handler, a *cloudapp.App) *transfersServer {
	if prev, ok := base.(*transfersServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	strict := gen.NewStrictHandlerWithOptions(&strictBridge{handler: h}, nil, gen.StrictHTTPServerOptions{
		RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
		},
		ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
			httpx.FromError(w, r, err)
		},
	})
	var idem *httpx.IdempotencyMiddleware
	if h != nil {
		idem = h.idempotency
	}
	return &transfersServer{strict: strict, handler: h, idempotency: idem, base: base, app: a}
}

func (s *transfersServer) resolve() {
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

func (s *transfersServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *transfersServer) CreateRunTransfer(w http.ResponseWriter, r *http.Request, runId string, params gen.CreateRunTransferParams) {
	withAuthorizedIdempotency(s.handler, s.idempotency, "createRunTransfer", actTransfer, w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.CreateRunTransfer(w, r, runId, params)
	})
}
func (s *transfersServer) ListRunTransfers(w http.ResponseWriter, r *http.Request, runId string, params gen.ListRunTransfersParams) {
	s.strict.ListRunTransfers(w, r, runId, params)
}
func (s *transfersServer) TransferBotTasks(w http.ResponseWriter, r *http.Request, botId string, params gen.TransferBotTasksParams) {
	withAuthorizedIdempotency(s.handler, s.idempotency, "transferBotTasks", actTransfer, w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.TransferBotTasks(w, r, botId, params)
	})
}
func (s *transfersServer) GetRunTransfer(w http.ResponseWriter, r *http.Request, transferId string) {
	s.strict.GetRunTransfer(w, r, transferId)
}
func (s *transfersServer) CancelRunTransfer(w http.ResponseWriter, r *http.Request, transferId string, params gen.CancelRunTransferParams) {
	withAuthorizedIdempotency(s.handler, s.idempotency, "cancelRunTransfer", actTransfer, w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.CancelRunTransfer(w, r, transferId, params)
	})
}

func isPrintableIdempotencyKey(key string) bool {
	if len(key) == 0 || len(key) > httpx.MaxIdempotencyKeyLength {
		return false
	}
	for i := 0; i < len(key); i++ {
		if key[i] < 0x21 || key[i] > 0x7e {
			return false
		}
	}
	return true
}

func writeProblemResponse(w http.ResponseWriter, status int, prob gen.Problem) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(prob)
}

// withAuthorizedIdempotency evaluates Casbin authorization and refusal auditing
// strictly BEFORE idempotency cache lookup, replay, or storage so 401/403
// refusals are never cached and permission revocation takes effect immediately.
func withAuthorizedIdempotency(h *Handler, mw *httpx.IdempotencyMiddleware, op, act string, w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	if h != nil {
		auth, status, prob := h.authorize(r.Context(), op, act)
		if status != 0 {
			writeProblemResponse(w, status, prob)
			return
		}
		ctx := context.WithValue(auth.ctx, preAuthorizedKey{}, preAuthorized{op: op, act: act, auth: auth})
		r = r.WithContext(ctx)
	}
	if mw == nil {
		next(w, r)
		return
	}
	rawKey := r.Header.Get(httpx.HeaderIdempotencyKey)
	if rawKey == "" {
		next(w, r)
		return
	}
	ctx := r.Context()
	p, hasPrincipal := enforcer.PrincipalFromContext(ctx)
	if _, err := ports.RequireAccount(ctx); err != nil {
		if hasPrincipal && strings.TrimSpace(p.AccountID) != "" {
			ctx = ports.WithAccount(ctx, strings.TrimSpace(p.AccountID))
		} else {
			next(w, r)
			return
		}
	}
	trimmed := strings.TrimSpace(rawKey)
	if !isPrintableIdempotencyKey(trimmed) {
		mw.Middleware(next).ServeHTTP(w, r.WithContext(ctx))
		return
	}
	r2 := r.Clone(ctx)
	if hasPrincipal && strings.TrimSpace(p.Subject) != "" {
		sum := sha256.Sum256([]byte(strings.TrimSpace(p.Subject) + "\x00" + trimmed))
		r2.Header.Set(httpx.HeaderIdempotencyKey, hex.EncodeToString(sum[:])[:64])
	}
	mw.Middleware(next).ServeHTTP(w, r2)
}

// auditChainTransferAdapter records pre-dispatch transfer audit events into
// the tamper-evident hash-chained `audit_events` table.
type auditChainTransferAdapter struct {
	chain *approvals.AuditChain
}

func (a auditChainTransferAdapter) RecordTransferAudit(ctx context.Context, ev transfer.TransferAuditEvent) error {
	if a.chain == nil {
		return nil
	}
	kind := "transfer"
	target := ev.TargetDeviceID
	if target == "" {
		target = ev.TransferID
	}
	var botPtr, runPtr *string
	if strings.TrimSpace(ev.BotID) != "" {
		v := strings.TrimSpace(ev.BotID)
		botPtr = &v
	}
	if strings.TrimSpace(ev.RunID) != "" {
		v := strings.TrimSpace(ev.RunID)
		runPtr = &v
	}
	_, err := a.chain.Append(ctx, approvals.AuditEvent{
		AccountID: ev.AccountID,
		At:        ev.At.UTC(),
		Actor:     ev.ActorKind + ":" + ev.ActorID,
		BotID:     botPtr,
		RunID:     runPtr,
		Action:    ev.Action,
		Kind:      &kind,
		Target:    &target,
		Outcome:   "requested",
	})
	return err
}

// WireApp attaches the 5 task transfer OpenAPI operations onto hugo-cloud's API App.
// Fails closed with a 503 handler if required authz/audit dependencies are missing.
func WireApp(a *cloudapp.App) {
	if a == nil || a.Config.Role != cloudapp.RoleAPI || a.Repos == nil {
		return
	}
	rawStore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	store, ok := rawStore.(*corestore.Store)
	if !ok || store == nil || store.DB() == nil {
		return
	}

	rawEnf, ok := a.Repos.Lookup("authz.enforcer")
	if !ok {
		mountUnavailable(a, "wire_enforcer_missing", "authorization enforcer unavailable", errors.New("authz.enforcer not registered"))
		return
	}
	enf, ok := rawEnf.(*enforcer.Enforcer)
	if !ok || enf == nil {
		mountUnavailable(a, "wire_enforcer_invalid", "authorization enforcer unavailable", errors.New("authz.enforcer is nil"))
		return
	}

	st, err := xferstore.New(store.DB(), a.Clock)
	if err != nil {
		mountUnavailable(a, "wire_store_failed", "transfers store unavailable", fmt.Errorf("transfers store: %w", err))
		return
	}
	if store.Dialect() == corestore.DialectSQLite {
		_ = st.EnsureSQLiteSchema(context.Background())
	}

	appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock))
	if appErr != nil || appStore == nil {
		if appErr == nil {
			appErr = errors.New("approvals store returned nil")
		}
		mountUnavailable(a, "wire_audit_init_failed", "audit store unavailable", fmt.Errorf("approvals/audit store: %w", appErr))
		return
	}
	refusalAuditor := enforcer.NewAuditChainAdapter(appStore.AuditChain())
	transferAuditor := auditChainTransferAdapter{chain: appStore.AuditChain()}

	svc, err := transfer.NewService(transfer.Config{
		Store:     st,
		Blobs:     a.Blobs,
		Bus:       a.Bus,
		Auditor:   transferAuditor,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
	})
	if err != nil {
		mountUnavailable(a, "wire_service_failed", "transfers service unavailable", fmt.Errorf("transfers service: %w", err))
		return
	}

	h, err := NewHandler(Config{
		Service:         svc,
		Enforcer:        enf,
		Auditor:         refusalAuditor,
		IdempotencyRepo: a.Repos.Idempotency,
		Clock:           a.Clock,
		Telemetry:       a.Telemetry,
		Logger:          a.Logger,
	})
	if err != nil {
		mountUnavailable(a, "wire_handler_failed", "transfers handler unavailable", fmt.Errorf("transfers handler: %w", err))
		return
	}

	a.Repos.Register(RepoNameStore, st)
	a.Repos.Register(RepoNameService, svc)
	mountHandler(a, h)
}

func mountHandler(a *cloudapp.App, h *Handler) {
	srv := newTransfersServer(a.Server, h, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
	a.Repos.Register(RepoNameHandler, h)
}

func mountUnavailable(a *cloudapp.App, outcome, reason string, err error) {
	if a.Logger != nil {
		a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEvent,
			slog.String("outcome", outcome),
		)
	}
	if a.Telemetry != nil {
		a.AddReadinessCheck("cloud_api_transfers", func(context.Context) error { return err })
	}
	mountHandler(a, newUnavailableHandler(reason, a.Logger))
}

func transferOperationAuthz() map[gen.OperationKey]string {
	return map[gen.OperationKey]string{
		{Method: http.MethodPost, Path: "/api/v1/runs/{runId}/transfers"}:        actTransfer,
		{Method: http.MethodGet, Path: "/api/v1/runs/{runId}/transfers"}:         actRead,
		{Method: http.MethodPost, Path: "/api/v1/bots/{botId}/transfers"}:        actTransfer,
		{Method: http.MethodGet, Path: "/api/v1/transfers/{transferId}"}:         actRead,
		{Method: http.MethodPost, Path: "/api/v1/transfers/{transferId}/cancel"}: actTransfer,
	}
}

// WireHugod attaches the 5 task transfer OpenAPI operations onto hugod's local/tunnel API.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	st, err := xferstore.NewFromSQL(a.Store.DB(), a.Clock)
	if err != nil {
		return fmt.Errorf("hugod transfers store: %w", err)
	}
	if err := st.EnsureSQLiteSchema(context.Background()); err != nil {
		return fmt.Errorf("hugod transfers schema: %w", err)
	}

	svc, err := transfer.NewService(transfer.Config{
		Store:     st,
		Blobs:     a.Blobs,
		Bus:       a.Bus,
		Clock:     a.Clock,
		Telemetry: a.Telemetry,
		Logger:    a.Logger,
	})
	if err != nil {
		return fmt.Errorf("hugod transfers service: %w", err)
	}
	h, err := NewHandler(Config{
		Service:      svc,
		Clock:        a.Clock,
		Telemetry:    a.Telemetry,
		Logger:       a.Logger,
		SkipEnforcer: true,
	})
	if err != nil {
		return err
	}

	sub := chi.NewRouter()
	gen.HandlerFromMux(WrapServer(gen.Unimplemented{}, h), sub)

	opAuthz := transferOperationAuthz()
	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{
					Method: strings.ToUpper(r.Method),
					Path:   rctx.RoutePattern(),
				}
				if act, ok := opAuthz[key]; ok {
					req := authorizeHugodRequest(a, w, r, act)
					if req == nil {
						return
					}
					sub.ServeHTTP(w, req)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	})
	return nil
}

func authorizeHugodRequest(a *botapp.App, w http.ResponseWriter, r *http.Request, act string) *http.Request {
	localSrv := localapi.FromApp(a)
	if localSrv != nil {
		ident, err := localSrv.Authorize(r.Context(), objRun, act)
		if err != nil {
			writeHugodAuthError(w, r, err)
			return nil
		}
		ctx := r.Context()
		acctID := strings.TrimSpace(ident.AccountID)
		if existing, acctErr := ports.RequireAccount(ctx); acctErr == nil && acctID == "" {
			acctID = existing
		} else if acctID != "" {
			ctx = ports.WithAccount(ctx, acctID)
		}
		if strings.TrimSpace(ident.Actor) != "" {
			ctx = enforcer.WithPrincipal(ctx, enforcer.Principal{
				Subject:   strings.TrimSpace(ident.Actor),
				AccountID: acctID,
			})
		}
		return r.WithContext(ctx)
	}
	if botapp.TransportFromContext(r.Context()) == botapp.TransportTunnel {
		writeHugodAuthError(w, r, localapi.ErrUnauthenticated)
		return nil
	}
	if _, acctErr := ports.RequireAccount(r.Context()); acctErr != nil {
		r = r.WithContext(ports.WithAccount(r.Context(), localapi.DefaultAccountID))
	}
	return r
}

func writeHugodAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, localapi.ErrUnauthenticated):
		w.Header().Set("WWW-Authenticate", `Bearer realm="hugod"`)
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnauthorized),
			Status:  http.StatusUnauthorized,
			Code:    httpx.CodeInvalidCredentials,
			Detail:  "authentication required",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	case errors.Is(err, localapi.ErrForbidden):
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusForbidden),
			Status:  http.StatusForbidden,
			Code:    httpx.CodeForbidden,
			Detail:  "insufficient permissions",
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
	default:
		httpx.FromError(w, r, err)
	}
}
