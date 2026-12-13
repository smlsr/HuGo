// Package authloopback implements the HTTP handlers for `startAppAuthHandoff`,
// `completeAppAuthHandoff`, and `exchangeAppAuthHandoff` (`api/openapi/paths/auth.yaml`,
// ticket CAP-AUTH-WEB-LOOPBACK) using generated `api/gen` types, `internal/httpx`
// problem+json errors, and Casbin authorization (`self:write`).
package authloopback

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	ssooidc "github.com/ttec-digital-humanify/ssokit/oidc"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/auth/kit"
	"github.com/hugo-ai/hugo/internal/auth/loopback"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// AuthzObj is the Casbin object for completeAppAuthHandoff.
	AuthzObj = "self"
	// AuthzActWrite is the Casbin action for completeAppAuthHandoff.
	AuthzActWrite = "write"

	// DefaultRateRequests is the default per-IP rate limit for public handoff endpoints.
	DefaultRateRequests = 30
	// DefaultRateWindow is the window for DefaultRateRequests.
	DefaultRateWindow = time.Minute

	maxRequestBodyBytes = 64 * 1024
)

// Authorizer evaluates tenant-scoped Casbin decisions.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// EnforcerResolver lazily resolves the active Casbin enforcer at request time.
type EnforcerResolver func() (Authorizer, *enforcer.Enforcer)

// HandlerConfig configures Handler.
type HandlerConfig struct {
	Service          *loopback.Service
	Enforcer         *enforcer.Enforcer
	Authorizer       Authorizer
	EnforcerResolver EnforcerResolver
	Auditor          enforcer.AuditRecorder
	RateLimiter      *httpx.RateLimiter
	// TrustedProxies optionally lists reverse-proxy CIDRs from which
	// X-Forwarded-For is consulted right-to-left for client IP. When empty
	// (default), only r.RemoteAddr (httpx.ClientIP) is used so callers cannot
	// spoof X-Forwarded-For to bypass per-IP rate limits.
	TrustedProxies []*net.IPNet
	Clock          ports.Clock
	Logger         *slog.Logger
}

// Handler serves `startAppAuthHandoff`, `completeAppAuthHandoff`, and
// `exchangeAppAuthHandoff`.
type Handler struct {
	service          *loopback.Service
	enforcer         *enforcer.Enforcer
	authorizer       Authorizer
	enforcerResolver EnforcerResolver
	auditor          enforcer.AuditRecorder
	limiter          *httpx.RateLimiter
	trustedProxies   []*net.IPNet
	clock            ports.Clock
	logger           *slog.Logger
}

// ParseTrustedProxies parses a comma-separated list of IP addresses or CIDRs
// (for example `10.0.0.0/8,127.0.0.1`). Malformed entries are ignored so
// misconfiguration fails closed toward r.RemoteAddr.
func ParseTrustedProxies(raw string) []*net.IPNet {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var out []*net.IPNet
	for _, entry := range strings.Split(raw, ",") {
		cand := strings.TrimSpace(entry)
		if cand == "" {
			continue
		}
		if strings.Contains(cand, "/") {
			_, ipNet, err := net.ParseCIDR(cand)
			if err == nil && ipNet != nil {
				out = append(out, ipNet)
			}
			continue
		}
		ip := net.ParseIP(cand)
		if ip == nil {
			continue
		}
		bits := 32
		if ip.To4() == nil {
			bits = 128
		} else {
			ip = ip.To4()
		}
		out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return out
}

// NewHandler constructs a Handler from cfg.
func NewHandler(cfg HandlerConfig) (*Handler, error) {
	if cfg.Service == nil {
		return nil, fmt.Errorf("%w: loopback service is required", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	limiter := cfg.RateLimiter
	if limiter == nil {
		limiter = httpx.NewRateLimiter(httpx.RateLimitConfig{
			Requests: DefaultRateRequests,
			Window:   DefaultRateWindow,
			Clock:    clk,
		})
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	authz := cfg.Authorizer
	if authz == nil && cfg.Enforcer != nil {
		authz = cfg.Enforcer
	}
	return &Handler{
		service:          cfg.Service,
		enforcer:         cfg.Enforcer,
		authorizer:       authz,
		enforcerResolver: cfg.EnforcerResolver,
		auditor:          cfg.Auditor,
		limiter:          limiter,
		trustedProxies:   append([]*net.IPNet(nil), cfg.TrustedProxies...),
		clock:            clk,
		logger:           logger,
	}, nil
}

// StartAppAuthHandoff implements `POST /api/v1/auth/app/handoffs`.
func (h *Handler) StartAppAuthHandoff(w http.ResponseWriter, r *http.Request, params gen.StartAppAuthHandoffParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if !h.allowPublicRate(w, r) {
		return
	}
	if !validateOptionalIdempotencyKey(w, r, params.IdempotencyKey) {
		return
	}
	if h == nil || h.service == nil {
		writeServiceUnavailable(w, r)
		return
	}

	var body gen.AppAuthHandoffStartRequest
	if !decodeJSONBody(w, r, &body, true) {
		return
	}

	resp, err := h.service.Start(ctx, body)
	if err != nil {
		if fe, ok := loopback.FieldErrorPointer(err); ok {
			httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, fe)
			return
		}
		h.logOutcome(ctx, slog.LevelError, "", "http_start_internal_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to start app auth handoff",
		})
		return
	}

	httpx.WriteJSON(w, http.StatusCreated, resp)
}

// CompleteAppAuthHandoff implements `POST /api/v1/auth/app/handoffs/{handoffId}/complete`.
func (h *Handler) CompleteAppAuthHandoff(w http.ResponseWriter, r *http.Request, handoffId string, params gen.CompleteAppAuthHandoffParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if !validateOptionalIdempotencyKey(w, r, params.IdempotencyKey) {
		return
	}
	if h == nil || h.service == nil {
		writeServiceUnavailable(w, r)
		return
	}

	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok {
		writeUniformAuthRefusal(w, r)
		return
	}

	var body gen.AppAuthHandoffCompleteRequest
	if !decodeJSONBody(w, r, &body, false) {
		return
	}

	userID := strings.TrimSpace(principal.UserID)
	if userID == "" && strings.HasPrefix(principal.Subject, "user:") {
		userID = strings.TrimPrefix(principal.Subject, "user:")
	}

	caller := loopback.CallerIdentity{
		UserID:      userID,
		AccountID:   principal.AccountID,
		AccountSlug: principal.AccountSlug,
		Email:       principal.Email,
		DisplayName: principal.DisplayName,
	}

	authz, concreteEnf := h.resolveAuthorizer()
	if authz == nil {
		writeServiceUnavailable(w, r)
		return
	}

	homeAccountID := strings.TrimSpace(principal.AccountID)
	if homeAccountID == "" {
		writeUniformAuthRefusal(w, r)
		return
	}

	var targetAccountID string
	var targetCaller loopback.CallerIdentity
	if userID == "" {
		// Non-user principals (such as `key:<id>` API keys) have no cross-tenant
		// memberships: evaluate cross-tenant body.account_id (404 + audit) and
		// Casbin `self:write` (403 + audit) before rejecting missing user identity.
		if body.AccountId != nil {
			reqAcct := strings.TrimSpace(*body.AccountId)
			if reqAcct != "" &&
				!strings.EqualFold(reqAcct, homeAccountID) &&
				(strings.TrimSpace(principal.AccountSlug) == "" || !strings.EqualFold(reqAcct, strings.TrimSpace(principal.AccountSlug))) {
				enforcer.RejectCrossTenant(w, r, principal, AuthzObj, AuthzActWrite, h.auditor, concreteEnf, h.logger)
				return
			}
		}
		targetAccountID = homeAccountID
		targetCaller = caller
	} else {
		target, resolveErr := h.service.ResolveTargetAccount(ctx, caller, body.AccountId)
		if resolveErr != nil {
			switch {
			case errors.Is(resolveErr, loopback.ErrCrossTenantAccount):
				enforcer.RejectCrossTenant(w, r, principal, AuthzObj, AuthzActWrite, h.auditor, concreteEnf, h.logger)
			case errors.Is(resolveErr, loopback.ErrInvalidCredentials):
				writeUniformAuthRefusal(w, r)
			default:
				h.logOutcome(ctx, slog.LevelError, principal.AccountID, "http_complete_resolve_account_error")
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
					Status: http.StatusInternalServerError,
					Code:   httpx.CodeInternal,
					Detail: "failed to complete app auth handoff",
				})
			}
			return
		}
		targetAccountID = target.AccountID
		targetCaller = loopback.CallerIdentity{
			UserID:      target.UserID,
			AccountID:   target.AccountID,
			AccountSlug: target.AccountSlug,
			Email:       target.Email,
			DisplayName: target.DisplayName,
		}
	}

	targetDomain := enforcer.DomainForAccount(targetAccountID)
	allowed, enfErr := authz.Enforce(ctx, principal.Subject, targetDomain, AuthzObj, AuthzActWrite)
	if enfErr != nil {
		h.logOutcome(ctx, slog.LevelError, targetAccountID, "http_complete_authz_error")
		writeServiceUnavailable(w, r)
		return
	}
	if !allowed {
		h.recordRefusalAudit(ctx, enforcer.RefusalAuditEvent{
			At:        h.clock.Now().UTC(),
			AccountID: targetAccountID,
			Actor:     principal.Subject,
			Obj:       AuthzObj,
			Act:       AuthzActWrite,
			Operation: "completeAppAuthHandoff",
			Target:    AuthzObj,
			Outcome:   "deny",
			Reason:    "forbidden",
			Status:    http.StatusForbidden,
		})
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, httpx.Problem{
			Status: http.StatusForbidden,
			Code:   httpx.CodeForbidden,
			Detail: "insufficient permissions",
		})
		return
	}

	body.AccountId = nil

	resp, err := h.service.Complete(ctx, handoffId, targetCaller, body)
	if err != nil {
		switch {
		case errors.Is(err, loopback.ErrCrossTenantAccount):
			enforcer.RejectCrossTenant(w, r, principal, AuthzObj, AuthzActWrite, h.auditor, concreteEnf, h.logger)
			return
		case errors.Is(err, ports.ErrNotFound):
			httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, httpx.Problem{
				Status: http.StatusNotFound,
				Code:   httpx.CodeNotFound,
				Detail: "handoff not found",
			})
		case errors.Is(err, loopback.ErrHandoffExpired):
			httpx.ErrorContext(w, ctx, http.StatusGone, httpx.CodeGone, httpx.Problem{
				Status: http.StatusGone,
				Code:   httpx.CodeGone,
				Detail: "app auth handoff has expired",
			})
		case errors.Is(err, loopback.ErrHandoffConflict):
			httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, httpx.Problem{
				Status: http.StatusConflict,
				Code:   httpx.CodeConflict,
				Detail: "app auth handoff has already been completed or consumed",
			})
		case errors.Is(err, loopback.ErrInvalidCredentials):
			writeUniformAuthRefusal(w, r)
		default:
			h.logOutcome(ctx, slog.LevelError, principal.AccountID, "http_complete_internal_error")
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
				Status: http.StatusInternalServerError,
				Code:   httpx.CodeInternal,
				Detail: "failed to complete app auth handoff",
			})
		}
		return
	}

	httpx.WriteJSON(w, http.StatusOK, resp)
}

// ExchangeAppAuthHandoff implements `POST /api/v1/auth/app/handoffs/exchange`.
func (h *Handler) ExchangeAppAuthHandoff(w http.ResponseWriter, r *http.Request, params gen.ExchangeAppAuthHandoffParams) {
	ctx := r.Context()
	writeNoStoreHeaders(w)

	if !h.allowPublicRate(w, r) {
		return
	}
	if !validateOptionalIdempotencyKey(w, r, params.IdempotencyKey) {
		return
	}
	if h == nil || h.service == nil {
		writeServiceUnavailable(w, r)
		return
	}

	var body gen.AppAuthHandoffExchangeRequest
	if !decodeJSONBody(w, r, &body, true) {
		return
	}

	sess, err := h.service.Exchange(ctx, body)
	if err != nil {
		if errors.Is(err, loopback.ErrInvalidCredentials) {
			// Single uniform 401 invalid_credentials body for every exchange refusal.
			writeUniformAuthRefusal(w, r)
			return
		}
		h.logOutcome(ctx, slog.LevelError, "", "http_exchange_internal_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, httpx.Problem{
			Status: http.StatusInternalServerError,
			Code:   httpx.CodeInternal,
			Detail: "failed to exchange app auth handoff",
		})
		return
	}

	httpx.WriteJSON(w, http.StatusOK, sess)
}

func (h *Handler) allowPublicRate(w http.ResponseWriter, r *http.Request) bool {
	if h == nil || h.limiter == nil {
		return true
	}
	key := "ip:" + h.clientIP(r)
	allowed, _, retryAfter := h.limiter.Allow(key)
	if allowed {
		return true
	}
	secs := int(retryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", fmt.Sprintf("%d", secs))
	httpx.ErrorContext(w, r.Context(), http.StatusTooManyRequests, httpx.CodeRateLimited, httpx.Problem{
		Status: http.StatusTooManyRequests,
		Code:   httpx.CodeRateLimited,
		Detail: "too many auth handoff requests",
	})
	return false
}

// clientIP extracts the caller IP safely. When TrustedProxies is empty
// (default), it delegates strictly to httpx.ClientIP (r.RemoteAddr) so spoofed
// X-Forwarded-For headers cannot bypass per-IP rate limiting. When
// TrustedProxies is configured and r.RemoteAddr belongs to a trusted proxy, it
// walks all X-Forwarded-For lines right-to-left and returns the rightmost
// untrusted IP (matching internal/cloud/fleet/handler.go).
func (h *Handler) clientIP(r *http.Request) string {
	remote := httpx.ClientIP(r)
	if r == nil || len(h.trustedProxies) == 0 {
		return remote
	}
	remoteIP := net.ParseIP(remote)
	if remoteIP == nil || !h.isTrustedProxy(remoteIP) {
		return remote
	}
	lines := r.Header.Values("X-Forwarded-For")
	for li := len(lines) - 1; li >= 0; li-- {
		parts := strings.Split(lines[li], ",")
		for i := len(parts) - 1; i >= 0; i-- {
			cand := strings.TrimSpace(parts[i])
			if cand == "" {
				continue
			}
			ip := net.ParseIP(cand)
			if ip == nil {
				return remote
			}
			if !h.isTrustedProxy(ip) {
				return ip.String()
			}
		}
	}
	return remote
}

func (h *Handler) isTrustedProxy(ip net.IP) bool {
	for _, cidr := range h.trustedProxies {
		if cidr != nil && cidr.Contains(ip) {
			return true
		}
	}
	return false
}

func (h *Handler) resolveAuthorizer() (Authorizer, *enforcer.Enforcer) {
	if h == nil {
		return nil, nil
	}
	if h.enforcerResolver != nil {
		if authz, concrete := h.enforcerResolver(); authz != nil {
			return authz, concrete
		}
	}
	if h.authorizer != nil {
		return h.authorizer, h.enforcer
	}
	if h.enforcer != nil {
		return h.enforcer, h.enforcer
	}
	return nil, nil
}

func (h *Handler) recordRefusalAudit(ctx context.Context, ev enforcer.RefusalAuditEvent) {
	if h == nil || h.auditor == nil {
		return
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, ev)
}

func (h *Handler) logOutcome(ctx context.Context, level slog.Level, accountID, outcome string) {
	if h == nil || h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, level, loopback.LogEventName,
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
}

func writeNoStoreHeaders(w http.ResponseWriter) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
}

func writeUniformAuthRefusal(w http.ResponseWriter, r *http.Request) {
	kit.WriteError(w, r, ssooidc.ErrInvalidToken)
}

func writeServiceUnavailable(w http.ResponseWriter, r *http.Request) {
	httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, httpx.Problem{
		Status: http.StatusServiceUnavailable,
		Code:   httpx.CodeUpstreamUnavailable,
		Detail: "app auth handoff service unavailable",
	})
}

func validateOptionalIdempotencyKey(w http.ResponseWriter, r *http.Request, key *gen.IdempotencyKey) bool {
	if key == nil {
		return true
	}
	raw := strings.TrimSpace(string(*key))
	if raw == "" || len(raw) > httpx.MaxIdempotencyKeyLength {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status:  http.StatusBadRequest,
			Code:    httpx.CodeInvalidRequest,
			Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
			Pointer: "/header/Idempotency-Key",
		})
		return false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < 0x21 || raw[i] > 0x7e {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
				Status:  http.StatusBadRequest,
				Code:    httpx.CodeInvalidRequest,
				Detail:  "Idempotency-Key must be 1 to 128 printable ASCII characters",
				Pointer: "/header/Idempotency-Key",
			})
			return false
		}
	}
	return true
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, required bool) bool {
	if r.Body == nil {
		if required {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
				Status: http.StatusBadRequest,
				Code:   httpx.CodeInvalidRequest,
				Detail: "request body is required",
			})
			return false
		}
		return true
	}
	limited := http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	rawBytes, err := io.ReadAll(limited)
	if err != nil {
		httpx.FromError(w, r, err)
		return false
	}
	trimmed := bytes.TrimSpace(rawBytes)
	if len(trimmed) == 0 {
		if required {
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
				Status: http.StatusBadRequest,
				Code:   httpx.CodeInvalidRequest,
				Detail: "request body is required",
			})
			return false
		}
		return true
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body must be a valid JSON object",
		})
		return false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, httpx.Problem{
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body must contain a single JSON object",
		})
		return false
	}
	return true
}

// WrapServer wraps base so StartAppAuthHandoff, CompleteAppAuthHandoff, and
// ExchangeAppAuthHandoff are served by handler while all other operations
// delegate to base.
func WrapServer(base gen.ServerInterface, handler *Handler) gen.ServerInterface {
	s := newLoopbackServer(base, handler, nil)
	s.resolve()
	return s
}

type loopbackServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

func newLoopbackServer(base gen.ServerInterface, handler *Handler, a *app.App) *loopbackServer {
	if prev, ok := base.(*loopbackServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &loopbackServer{
		handler: handler,
		base:    base,
		app:     a,
	}
}

func (s *loopbackServer) resolve() {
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

func (s *loopbackServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

func (s *loopbackServer) StartAppAuthHandoff(w http.ResponseWriter, r *http.Request, params gen.StartAppAuthHandoffParams) {
	s.handler.StartAppAuthHandoff(w, r, params)
}

func (s *loopbackServer) CompleteAppAuthHandoff(w http.ResponseWriter, r *http.Request, handoffId string, params gen.CompleteAppAuthHandoffParams) {
	s.handler.CompleteAppAuthHandoff(w, r, handoffId, params)
}

func (s *loopbackServer) ExchangeAppAuthHandoff(w http.ResponseWriter, r *http.Request, params gen.ExchangeAppAuthHandoffParams) {
	s.handler.ExchangeAppAuthHandoff(w, r, params)
}
