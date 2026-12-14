package entitlements

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	authzObjEntitlement = "entitlement"
	authzActRead        = "read"
	authzObjPlatform    = "platform"
	authzActAdmin       = "admin"

	maxOverrideBodyBytes = 1 << 20 // 1 MiB
)

// HandlerConfig configures the HTTP Handler for getEntitlements and
// putEntitlementOverrides.
type HandlerConfig struct {
	Service  *Service
	Enforcer *enforcer.Enforcer
	Auditor  enforcer.AuditRecorder
	Logger   *slog.Logger
}

// Handler serves the OpenAPI `getEntitlements` (`GET /api/v1/entitlements`)
// and `putEntitlementOverrides`
// (`PUT /api/v1/admin/accounts/{accountId}/entitlement-overrides`) operations
// using strictly generated `api/gen` request/response types.
type Handler struct {
	service  *Service
	enforcer *enforcer.Enforcer
	auditor  enforcer.AuditRecorder
	logger   *slog.Logger
}

// NewHandler builds an entitlements HTTP Handler.
func NewHandler(cfg HandlerConfig) *Handler {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Handler{
		service:  cfg.Service,
		enforcer: cfg.Enforcer,
		auditor:  cfg.Auditor,
		logger:   logger,
	}
}

// GetEntitlements handles `GET /api/v1/entitlements`, returning resolved plan
// limits, overrides, member sub-allocations, and current usage for the
// authenticated caller's account.
func (h *Handler) GetEntitlements(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if h == nil || h.service == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("entitlements service unavailable"))
		return
	}
	if h.enforcer == nil {
		h.logHTTP(ctx, principal.AccountID, "authz_enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return
	}

	// Defense-in-depth cross-tenant and Casbin checks when Handler is invoked
	// directly without enforcer.Middleware in front of it. Always fail closed.
	if targetRaw, hasTarget := explicitTargetAccount(r); hasTarget && !h.isSameTenant(ctx, principal, targetRaw) {
		platformAllowed, err := h.enforcer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjEntitlement, authzActRead)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return
		}
		if !platformAllowed {
			enforcer.RejectCrossTenant(w, r, principal, authzObjEntitlement, authzActRead, h.auditor, h.enforcer, h.logger)
			return
		}
	}

	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), authzObjEntitlement, authzActRead)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return
	}
	if !allowed {
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return
	}

	payload, err := h.service.GetEntitlements(ctx, principal.AccountID)
	if err != nil {
		h.writeServiceError(w, r, principal.AccountID, "get_entitlements", err)
		return
	}

	h.logHTTP(ctx, principal.AccountID, "get_entitlements_ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

// PutEntitlementOverrides handles
// `PUT /api/v1/admin/accounts/{accountId}/entitlement-overrides` for platform
// operators (`x-authz: {obj: platform, act: admin}`), requiring a non-empty
// audit reason.
func (h *Handler) PutEntitlementOverrides(
	w http.ResponseWriter,
	r *http.Request,
	accountId string,
	params gen.PutEntitlementOverridesParams,
) {
	ctx := r.Context()
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, enforcer.ErrUnauthenticated)
		return
	}
	if h == nil || h.service == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("entitlements service unavailable"))
		return
	}
	if h.enforcer == nil {
		h.logHTTP(ctx, principal.AccountID, "authz_enforcer_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization service unavailable"))
		return
	}

	// `putEntitlementOverrides` requires `platform:admin`, which is granted in
	// `enforcer.PlatformDomain` ("*"), even when `accountId` matches the
	// operator's active session account.
	platformAllowed, err := h.enforcer.Enforce(ctx, principal.Subject, enforcer.PlatformDomain, authzObjPlatform, authzActAdmin)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return
	}
	if !platformAllowed {
		if !h.isSameTenant(ctx, principal, accountId) {
			enforcer.RejectCrossTenant(w, r, principal, authzObjPlatform, authzActAdmin, h.auditor, h.enforcer, h.logger)
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return
	}

	if params.IdempotencyKey != nil {
		key := strings.TrimSpace(*params.IdempotencyKey)
		if key == "" || len(key) > httpx.MaxIdempotencyKeyLength {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid Idempotency-Key header"))
			return
		}
	}

	if strings.TrimSpace(accountId) == "" {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("accountId path parameter is required"))
		return
	}

	reqBody, err := decodePutOverridesBody(r.Body)
	if err != nil {
		var fe *httpx.FieldError
		if errors.As(err, &fe) {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
			return
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body too large"))
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return
	}

	input := PutOverridesInput{
		SetBy: principal.Subject,
	}
	if reqBody.Reason != nil {
		input.Reason = *reqBody.Reason
	}
	if reqBody.Overrides != nil {
		input.Overrides = *reqBody.Overrides
	}
	if reqBody.Clear != nil {
		input.Clear = *reqBody.Clear
	}
	if reqBody.MemberAllocations != nil {
		allocs := make([]MemberAllocation, 0, len(*reqBody.MemberAllocations))
		for _, a := range *reqBody.MemberAllocations {
			allocs = append(allocs, MemberAllocation{
				UserID:             a.UserId,
				MaxCompanions:      cloneIntPtr(a.MaxCompanions),
				MaxBots:            cloneIntPtr(a.MaxBots),
				MaxAlwaysOn:        cloneIntPtr(a.MaxAlwaysOn),
				ComputerHoursPerMo: cloneIntPtr(a.ComputerHoursPerMo),
			})
		}
		input.MemberAllocations = &allocs
	}

	payload, err := h.service.PutOverrides(ctx, accountId, input)
	if err != nil {
		h.writeServiceError(w, r, accountId, "put_overrides", err)
		return
	}

	h.logHTTP(ctx, payload.AccountId, "put_overrides_ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, payload)
}

func decodePutOverridesBody(body io.Reader) (gen.PutEntitlementOverridesRequest, error) {
	if body == nil {
		return gen.PutEntitlementOverridesRequest{}, errors.New("empty request body")
	}
	limited := io.LimitReader(body, maxOverrideBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return gen.PutEntitlementOverridesRequest{}, err
	}
	if len(raw) > maxOverrideBodyBytes {
		return gen.PutEntitlementOverridesRequest{}, &http.MaxBytesError{Limit: maxOverrideBodyBytes}
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return gen.PutEntitlementOverridesRequest{}, errors.New("empty request body")
	}

	var probe map[string]json.RawMessage
	if err := json.Unmarshal(raw, &probe); err != nil {
		return gen.PutEntitlementOverridesRequest{}, err
	}
	for k := range probe {
		switch k {
		case "reason", "overrides", "clear", "member_allocations":
		default:
			return gen.PutEntitlementOverridesRequest{}, &httpx.FieldError{
				Field:   "/" + k,
				Message: "unknown field " + k,
			}
		}
	}

	var req gen.PutEntitlementOverridesRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return gen.PutEntitlementOverridesRequest{}, err
	}
	return req, nil
}

func (h *Handler) writeServiceError(w http.ResponseWriter, r *http.Request, accountID, op string, err error) {
	ctx := r.Context()
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		h.logHTTP(ctx, accountID, op+"_validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
		return
	}
	var le *LimitError
	if errors.As(err, &le) {
		h.logHTTP(ctx, accountID, le.Code)
		httpx.WriteProblem(w, le.ToProblem())
		return
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		h.logHTTP(ctx, accountID, op+"_not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
	case errors.Is(err, ports.ErrInvalidInput):
		h.logHTTP(ctx, accountID, op+"_invalid_input")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, errors.New("invalid entitlement input"))
	case errors.Is(err, ports.ErrConflict):
		h.logHTTP(ctx, accountID, op+"_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, errors.New("entitlement override conflict"))
	default:
		h.logHTTP(ctx, accountID, op+"_internal_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("entitlements operation failed"))
	}
}

func (h *Handler) isSameTenant(ctx context.Context, principal enforcer.Principal, target string) bool {
	trimmed := strings.TrimSpace(target)
	if trimmed == "" {
		return true
	}
	if strings.EqualFold(trimmed, principal.AccountID) {
		return true
	}
	if principal.AccountSlug != "" && strings.EqualFold(trimmed, principal.AccountSlug) {
		return true
	}
	if h.service != nil {
		if acct, err := h.service.ResolveAccount(ctx, trimmed); err == nil {
			return strings.EqualFold(acct.ID, principal.AccountID)
		}
	}
	return false
}

func explicitTargetAccount(r *http.Request) (string, bool) {
	if r == nil {
		return "", false
	}
	if hdr := strings.TrimSpace(r.Header.Get("X-Hugo-Account")); hdr != "" {
		return hdr, true
	}
	if r.URL != nil {
		q := r.URL.Query()
		for _, k := range []string{"account_id", "account"} {
			if v := strings.TrimSpace(q.Get(k)); v != "" {
				return v, true
			}
		}
	}
	return "", false
}

func (h *Handler) logHTTP(ctx context.Context, accountID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEventName,
		slog.String("account_id", strings.TrimSpace(accountID)),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

// --- AuditChain adapter ---

// AuditChainAdapter persists operator override mutations onto the tenant's
// tamper-evident approvals.AuditChain without logging emails or secrets.
type AuditChainAdapter struct {
	chain *approvals.AuditChain
}

// NewAuditChainAdapter wraps chain as an AuditWriter.
func NewAuditChainAdapter(chain *approvals.AuditChain) *AuditChainAdapter {
	return &AuditChainAdapter{chain: chain}
}

// RecordOverrideMutation appends a hash-chained audit_events row for an
// operator entitlement override write.
func (a *AuditChainAdapter) RecordOverrideMutation(ctx context.Context, ev OverrideAuditEvent) error {
	if a == nil || a.chain == nil {
		return nil
	}
	kind := "account_setting"
	target := "entitlement_overrides"
	if len(ev.UpdatedKeys) > 0 || len(ev.ClearedKeys) > 0 {
		parts := make([]string, 0, len(ev.UpdatedKeys)+len(ev.ClearedKeys))
		for _, k := range ev.UpdatedKeys {
			parts = append(parts, "set:"+k)
		}
		for _, k := range ev.ClearedKeys {
			parts = append(parts, "clear:"+k)
		}
		target = "entitlement_overrides:" + strings.Join(parts, ",")
	}
	actor := strings.TrimSpace(ev.Actor)
	if actor == "" || strings.Contains(actor, "@") {
		actor = "operator"
	}
	_, err := a.chain.Append(ports.WithAccount(ctx, ev.AccountID), approvals.AuditEvent{
		AccountID: ev.AccountID,
		At:        ev.At.UTC(),
		Actor:     actor,
		Action:    "entitlement.overrides.put",
		Kind:      &kind,
		Target:    &target,
		Outcome:   "allow",
	})
	return err
}

// --- ServerInterface composition & composition root wiring ---

type entitlementsServer struct {
	gen.ServerInterface
	handler *Handler

	base gen.ServerInterface
	app  *app.App
	once sync.Once
}

// WrapServer composes h onto base so GetEntitlements and
// PutEntitlementOverrides are served by h while every other OpenAPI operation
// delegates to base (defaulting to gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newEntitlementsServer(base, h, nil)
	s.resolve()
	return s
}

func newEntitlementsServer(base gen.ServerInterface, h *Handler, a *app.App) *entitlementsServer {
	if prev, ok := base.(*entitlementsServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &entitlementsServer{
		base:    base,
		handler: h,
		app:     a,
	}
}

func (s *entitlementsServer) resolve() {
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

func (s *entitlementsServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

// GetEntitlements serves `GET /api/v1/entitlements`.
func (s *entitlementsServer) GetEntitlements(w http.ResponseWriter, r *http.Request) {
	s.handler.GetEntitlements(w, r)
}

// PutEntitlementOverrides serves
// `PUT /api/v1/admin/accounts/{accountId}/entitlement-overrides`.
func (s *entitlementsServer) PutEntitlementOverrides(
	w http.ResponseWriter,
	r *http.Request,
	accountId string,
	params gen.PutEntitlementOverridesParams,
) {
	s.handler.PutEntitlementOverrides(w, r, accountId, params)
}

// WireApp wires the entitlements Service and HTTP Handler into hugo-cloud's
// App container (registered in cmd/hugo-cloud/wire.go after corestore and
// authzenforcer). Reuses core.store's lazy *gorm.DB handle with zero startup
// database ping.
func WireApp(a *app.App) {
	if a == nil || !a.Config.Role.UsesPostgres() || a.Repos == nil {
		return
	}

	rawCore, ok := a.Repos.Lookup("core.store")
	if !ok {
		return
	}
	coreStore, ok := rawCore.(*corestore.Store)
	if !ok || coreStore == nil || coreStore.DB() == nil {
		return
	}

	compStore, err := computers.NewStore(coreStore.DB(), computers.DialectPostgres, computers.WithLogger(a.Logger))
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_computers_store_failed"),
			)
		}
		return
	}

	a.Repos.Register("computers.store", compStore)
	a.Repos.Register("computers.plans", compStore.Plans())
	a.Repos.Register("computers.entitlement_overrides", compStore.EntitlementOverrides())
	a.Repos.Register("computers.computers", compStore.Computers())

	usageQueries := NewGORMUsageQueries(coreStore.DB())

	var (
		overrideAuditor AuditWriter
		authzAuditor    enforcer.AuditRecorder
	)
	if appStore, appErr := approvals.OpenGORM(coreStore.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
		overrideAuditor = NewAuditChainAdapter(appStore.AuditChain())
		authzAuditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
	}

	var inst *telemetry.Instruments
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		inst = a.Telemetry.Instruments
	}
	svc, err := NewService(Config{
		Accounts:    coreStore.Accounts(),
		Plans:       compStore.Plans(),
		Overrides:   compStore.EntitlementOverrides(),
		Computers:   compStore.Computers(),
		Bots:        usageQueries,
		Routines:    usageQueries,
		Usage:       usageQueries,
		Tx:          compStore,
		Locker:      usageQueries,
		Auditor:     overrideAuditor,
		DB:          coreStore.DB(),
		Clock:       a.Clock,
		Logger:      a.Logger,
		Instruments: inst,
	})
	if err != nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_service_failed"),
			)
		}
		return
	}

	a.Repos.Register("entitlements.service", svc)

	if a.Config.Role != app.RoleAPI {
		return
	}

	var enf *enforcer.Enforcer
	if rawEnf, hasEnf := a.Repos.Lookup("authz.enforcer"); hasEnf {
		enf, _ = rawEnf.(*enforcer.Enforcer)
	}
	if enf == nil && a.Enforcer != nil {
		enf, _ = a.Enforcer.(*enforcer.Enforcer)
	}
	if enf == nil {
		if a.Logger != nil {
			a.Logger.LogAttrs(context.Background(), slog.LevelError, LogEventName,
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_enforcer_missing"),
			)
		}
		// Fail closed: wire the handler with nil enforcer so both endpoints
		// reject every call with 503 unavailable rather than serving data
		// without Casbin enforcement.
	}

	handler := NewHandler(HandlerConfig{
		Service:  svc,
		Enforcer: enf,
		Auditor:  authzAuditor,
		Logger:   a.Logger,
	})
	srv := newEntitlementsServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv
}
