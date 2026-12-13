package attachments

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
	attpkg "github.com/hugo-ai/hugo/internal/attachments"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	localapi "github.com/hugo-ai/hugo/internal/bot/api"
	botapp "github.com/hugo-ai/hugo/internal/bot/app"
	cloudapp "github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	attstore "github.com/hugo-ai/hugo/internal/store/attachments"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// RepoNameHandler registers the attachments HTTP handler on app.App.Repos.
	RepoNameHandler = "cloud.api.attachments"
	// RepoNameService registers the attachments Service (collab.AttachmentStore) on app.App.Repos.
	RepoNameService = "attachments.service"
)

type strictBridge struct {
	gen.StrictServerInterface
	handler *Handler
}

func (b *strictBridge) ListAttachments(ctx context.Context, req gen.ListAttachmentsRequestObject) (gen.ListAttachmentsResponseObject, error) {
	return b.handler.ListAttachments(ctx, req)
}
func (b *strictBridge) GetAttachment(ctx context.Context, req gen.GetAttachmentRequestObject) (gen.GetAttachmentResponseObject, error) {
	return b.handler.GetAttachment(ctx, req)
}
func (b *strictBridge) DeleteAttachment(ctx context.Context, req gen.DeleteAttachmentRequestObject) (gen.DeleteAttachmentResponseObject, error) {
	return b.handler.DeleteAttachment(ctx, req)
}
func (b *strictBridge) DownloadAttachment(ctx context.Context, req gen.DownloadAttachmentRequestObject) (gen.DownloadAttachmentResponseObject, error) {
	return b.handler.DownloadAttachment(ctx, req)
}
func (b *strictBridge) ListRunAttachments(ctx context.Context, req gen.ListRunAttachmentsRequestObject) (gen.ListRunAttachmentsResponseObject, error) {
	return b.handler.ListRunAttachments(ctx, req)
}
func (b *strictBridge) AddRunAttachment(ctx context.Context, req gen.AddRunAttachmentRequestObject) (gen.AddRunAttachmentResponseObject, error) {
	return b.handler.AddRunAttachment(ctx, req)
}
func (b *strictBridge) AddConversationAttachment(ctx context.Context, req gen.AddConversationAttachmentRequestObject) (gen.AddConversationAttachmentResponseObject, error) {
	return b.handler.AddConversationAttachment(ctx, req)
}
func (b *strictBridge) ListRoutineAttachments(ctx context.Context, req gen.ListRoutineAttachmentsRequestObject) (gen.ListRoutineAttachmentsResponseObject, error) {
	return b.handler.ListRoutineAttachments(ctx, req)
}
func (b *strictBridge) PutRoutineAttachments(ctx context.Context, req gen.PutRoutineAttachmentsRequestObject) (gen.PutRoutineAttachmentsResponseObject, error) {
	return b.handler.PutRoutineAttachments(ctx, req)
}
func (b *strictBridge) GetRoutineRunOutput(ctx context.Context, req gen.GetRoutineRunOutputRequestObject) (gen.GetRoutineRunOutputResponseObject, error) {
	return b.handler.GetRoutineRunOutput(ctx, req)
}

type attachmentsServer struct {
	gen.ServerInterface
	strict      gen.ServerInterface
	handler     *Handler
	idempotency *httpx.IdempotencyMiddleware
	base        gen.ServerInterface
	app         *cloudapp.App
	once        sync.Once
}

// WrapServer composes h's 10 strict-server attachment operations onto base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newAttachmentsServer(base, h, nil)
	s.resolve()
	return s
}

func newAttachmentsServer(base gen.ServerInterface, h *Handler, a *cloudapp.App) *attachmentsServer {
	if prev, ok := base.(*attachmentsServer); ok {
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
	return &attachmentsServer{strict: strict, handler: h, idempotency: idem, base: base, app: a}
}

func (s *attachmentsServer) resolve() {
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

func (s *attachmentsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *attachmentsServer) ListAttachments(w http.ResponseWriter, r *http.Request, params gen.ListAttachmentsParams) {
	s.strict.ListAttachments(w, r, params)
}
func (s *attachmentsServer) GetAttachment(w http.ResponseWriter, r *http.Request, attachmentId string) {
	s.strict.GetAttachment(w, r, attachmentId)
}
func (s *attachmentsServer) DeleteAttachment(w http.ResponseWriter, r *http.Request, attachmentId string, params gen.DeleteAttachmentParams) {
	withAuthorizedIdempotency(s.handler, s.idempotency, "deleteAttachment", actWrite, w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.DeleteAttachment(w, r, attachmentId, params)
	})
}
func (s *attachmentsServer) DownloadAttachment(w http.ResponseWriter, r *http.Request, attachmentId string) {
	s.strict.DownloadAttachment(w, r, attachmentId)
}
func (s *attachmentsServer) ListRunAttachments(w http.ResponseWriter, r *http.Request, runId string, params gen.ListRunAttachmentsParams) {
	s.strict.ListRunAttachments(w, r, runId, params)
}
func (s *attachmentsServer) AddRunAttachment(w http.ResponseWriter, r *http.Request, runId string, params gen.AddRunAttachmentParams) {
	withAuthorizedIdempotency(s.handler, s.idempotency, "addRunAttachment", actWrite, w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.AddRunAttachment(w, r, runId, params)
	})
}
func (s *attachmentsServer) AddConversationAttachment(w http.ResponseWriter, r *http.Request, conversationId string, params gen.AddConversationAttachmentParams) {
	withAuthorizedIdempotency(s.handler, s.idempotency, "addConversationAttachment", actWrite, w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.AddConversationAttachment(w, r, conversationId, params)
	})
}
func (s *attachmentsServer) ListRoutineAttachments(w http.ResponseWriter, r *http.Request, routineId string, params gen.ListRoutineAttachmentsParams) {
	s.strict.ListRoutineAttachments(w, r, routineId, params)
}
func (s *attachmentsServer) PutRoutineAttachments(w http.ResponseWriter, r *http.Request, routineId string, params gen.PutRoutineAttachmentsParams) {
	withAuthorizedIdempotency(s.handler, s.idempotency, "putRoutineAttachments", actWrite, w, r, func(w http.ResponseWriter, r *http.Request) {
		s.strict.PutRoutineAttachments(w, r, routineId, params)
	})
}
func (s *attachmentsServer) GetRoutineRunOutput(w http.ResponseWriter, r *http.Request, routineId string, fireId string) {
	s.strict.GetRoutineRunOutput(w, r, routineId, fireId)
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

// WireApp attaches the 10 attachment OpenAPI operations onto hugo-cloud's API App.
// If required authorization or audit dependencies are unavailable once core.store
// is active, WireApp fails closed with a 503 handler.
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

	dialect := attstore.DialectPostgres
	if store.Dialect() == corestore.DialectSQLite {
		dialect = attstore.DialectSQLite
	}

	st, err := attstore.New(store.DB(), dialect, attstore.WithClock(a.Clock), attstore.WithLogger(a.Logger))
	if err != nil {
		mountUnavailable(a, "wire_store_failed", "attachments store unavailable", fmt.Errorf("attachments store: %w", err))
		return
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

	svc, err := attpkg.NewService(attpkg.Config{
		Store:                  st,
		Blobs:                  a.Blobs,
		Bus:                    a.Bus,
		Clock:                  a.Clock,
		Telemetry:              a.Telemetry,
		Logger:                 a.Logger,
		SkipBlobExistenceCheck: a.Blobs == nil,
	})
	if err != nil {
		mountUnavailable(a, "wire_service_failed", "attachments service unavailable", fmt.Errorf("attachments service: %w", err))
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
		mountUnavailable(a, "wire_handler_failed", "attachments handler unavailable", fmt.Errorf("attachments handler: %w", err))
		return
	}

	a.Repos.Register(attstore.RepoNameStore, st)
	a.Repos.Register(RepoNameService, svc)
	mountHandler(a, h)
}

func mountHandler(a *cloudapp.App, h *Handler) {
	srv := newAttachmentsServer(a.Server, h, a)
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
		a.AddReadinessCheck("cloud_api_attachments", func(context.Context) error { return err })
	}
	mountHandler(a, newUnavailableHandler(reason, a.Logger))
}

type opAuthzSpec struct {
	obj string
	act string
}

func attachmentOperationAuthz() map[gen.OperationKey]opAuthzSpec {
	return map[gen.OperationKey]opAuthzSpec{
		{Method: http.MethodGet, Path: "/api/v1/attachments"}:                                 {obj: objAttachment, act: actRead},
		{Method: http.MethodGet, Path: "/api/v1/attachments/{attachmentId}"}:                  {obj: objAttachment, act: actRead},
		{Method: http.MethodDelete, Path: "/api/v1/attachments/{attachmentId}"}:               {obj: objAttachment, act: actWrite},
		{Method: http.MethodGet, Path: "/api/v1/attachments/{attachmentId}/content"}:          {obj: objAttachment, act: actRead},
		{Method: http.MethodGet, Path: "/api/v1/runs/{runId}/attachments"}:                    {obj: objAttachment, act: actRead},
		{Method: http.MethodPost, Path: "/api/v1/runs/{runId}/attachments"}:                   {obj: objAttachment, act: actWrite},
		{Method: http.MethodPost, Path: "/api/v1/conversations/{conversationId}/attachments"}: {obj: objAttachment, act: actWrite},
		{Method: http.MethodGet, Path: "/api/v1/routines/{routineId}/attachments"}:            {obj: objAttachment, act: actRead},
		{Method: http.MethodPut, Path: "/api/v1/routines/{routineId}/attachments"}:            {obj: objAttachment, act: actWrite},
		{Method: http.MethodGet, Path: "/api/v1/routines/{routineId}/runs/{fireId}/output"}:   {obj: objRoutine, act: actRead},
	}
}

// WireHugod attaches the 10 attachment OpenAPI operations onto hugod's local/tunnel API.
func WireHugod(a *botapp.App) error {
	if a == nil || a.Store == nil || a.Store.DB() == nil {
		return nil
	}
	st, err := attstore.NewFromSQL(a.Store.DB(), attstore.DialectSQLite, attstore.WithClock(a.Clock), attstore.WithLogger(a.Logger))
	if err != nil {
		return fmt.Errorf("hugod attachments store: %w", err)
	}
	svc, err := attpkg.NewService(attpkg.Config{
		Store:                  st,
		Blobs:                  a.Blobs,
		Bus:                    a.Bus,
		Clock:                  a.Clock,
		Telemetry:              a.Telemetry,
		Logger:                 a.Logger,
		SkipBlobExistenceCheck: a.Blobs == nil,
	})
	if err != nil {
		return fmt.Errorf("hugod attachments service: %w", err)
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

	opAuthz := attachmentOperationAuthz()
	a.AddAPIMiddleware(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rctx := chi.RouteContext(r.Context())
			if rctx != nil {
				key := gen.OperationKey{
					Method: strings.ToUpper(r.Method),
					Path:   rctx.RoutePattern(),
				}
				if spec, ok := opAuthz[key]; ok {
					req := authorizeHugodRequest(a, w, r, spec.obj, spec.act)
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

func authorizeHugodRequest(a *botapp.App, w http.ResponseWriter, r *http.Request, obj, act string) *http.Request {
	localSrv := localapi.FromApp(a)
	if localSrv != nil {
		ident, err := localSrv.Authorize(r.Context(), obj, act)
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
