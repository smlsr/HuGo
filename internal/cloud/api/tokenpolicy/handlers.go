// Package tokenpolicy implements the Cloud API HTTP handlers and hugo-cloud /
// hugod wiring for CAP-AUTH-TOKEN-TTL:
//   - GET  /api/v1/token-policies (listTokenPolicies)
//   - PUT  /api/v1/token-policies/{tokenClass} (putTokenPolicy)
//   - GET  /api/v1/platform/token-policies (listPlatformTokenPolicies)
//   - PUT  /api/v1/platform/token-policies/{tokenClass} (putPlatformTokenPolicy)
//   - POST /api/v1/auth/reauth/requests (createReauthRequest)
//   - GET  /api/v1/auth/reauth/requests (listReauthRequests)
//   - POST /api/v1/auth/reauth/requests/{requestId}/approve (approveReauthRequest)
//   - POST /api/v1/auth/reauth/requests/{requestId}/poll (pollReauthRequest)
package tokenpolicy

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authtp "github.com/hugo-ai/hugo/internal/auth/tokenpolicy"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	storetp "github.com/hugo-ai/hugo/internal/store/tokenpolicy"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for CAP-AUTH-TOKEN-TTL.
	LogEvent = "api.cap_auth_token_ttl"

	// Casbin object/action constants (config/casbin/policy.csv).
	AuthzObjTokenPolicy = "token_policy"
	AuthzObjPlatform    = "platform"
	AuthzObjSelf        = "self"
	AuthzActRead        = "read"
	AuthzActWrite       = "write"
	AuthzActAdmin       = "admin"

	// CodeReauthExpired is the RFC 9457 problem code for HTTP 410 Gone on expired reauth requests.
	CodeReauthExpired = "reauth_expired"

	maxBodyBytes = 64 * 1024
)

// Authorizer evaluates Casbin `(sub, dom, obj, act)` decisions without any
// hardcoded role checks in code.
type Authorizer interface {
	Enforce(ctx context.Context, sub, dom, obj, act string) (bool, error)
}

// Config configures a tokenpolicy Handler.
type Config struct {
	Service         *authtp.Service
	Authorizer      Authorizer
	RefusalAuditor  authzenforcer.AuditRecorder
	IdempotencyRepo ports.Repo[httpx.IdempotencyRecord]
	Logger          *slog.Logger
	Clock           func() time.Time

	// SkipAuthzCheck bypasses handler-level Casbin checks. Explicit local/test
	// mode only; cloud wiring must always keep this false.
	SkipAuthzCheck bool
}

// Handler serves the 8 CAP-AUTH-TOKEN-TTL HTTP operations.
type Handler struct {
	svc            *authtp.Service
	authorizer     Authorizer
	refusalAuditor authzenforcer.AuditRecorder
	idemMiddleware func(http.Handler) http.Handler
	logger         *slog.Logger
	clock          func() time.Time
	skipAuthz      bool
}

type funcClock struct {
	fn func() time.Time
}

func (c funcClock) Now() time.Time { return c.fn() }

func (c funcClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// NewHandler validates cfg and returns a configured Handler.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Service == nil {
		return nil, errors.New("cloud/api/tokenpolicy: service is required")
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	clock := cfg.Clock
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	var idemMW func(http.Handler) http.Handler
	if cfg.IdempotencyRepo != nil {
		idemMW = httpx.Idempotency(httpx.IdempotencyConfig{
			Repo:  cfg.IdempotencyRepo,
			Clock: funcClock{fn: clock},
		})
	}
	return &Handler{
		svc:            cfg.Service,
		authorizer:     cfg.Authorizer,
		refusalAuditor: cfg.RefusalAuditor,
		idemMiddleware: idemMW,
		logger:         logger,
		clock:          clock,
		skipAuthz:      cfg.SkipAuthzCheck,
	}, nil
}

// ListTokenPolicies serves GET /api/v1/token-policies.
func (h *Handler) ListTokenPolicies(w http.ResponseWriter, r *http.Request) {
	h.setStandardHeaders(w, false)
	principal, ok := h.requireTenantAuthz(w, r, AuthzObjTokenPolicy, AuthzActRead)
	if !ok {
		return
	}
	list, err := h.svc.ListTenantPolicies(r.Context(), principal.AccountID)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, list)
}

// PutTokenPolicy serves PUT /api/v1/token-policies/{tokenClass}.
func (h *Handler) PutTokenPolicy(w http.ResponseWriter, r *http.Request, tokenClass gen.TokenClass, _ gen.PutTokenPolicyParams) {
	h.setStandardHeaders(w, false)
	principal, ok := h.requireTenantAuthz(w, r, AuthzObjTokenPolicy, AuthzActAdmin)
	if !ok {
		return
	}
	h.withScopedIdempotency(w, r, principal, principal.Domain(), func(w http.ResponseWriter, r *http.Request) {
		var req gen.TokenPolicyPutRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		saved, err := h.svc.PutTenantPolicy(r.Context(), principal.AccountID, userIDFromSubject(principal.Subject), tokenClass, req)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		_ = httpx.WriteJSON(w, http.StatusOK, saved)
	})
}

// ListPlatformTokenPolicies serves GET /api/v1/platform/token-policies.
func (h *Handler) ListPlatformTokenPolicies(w http.ResponseWriter, r *http.Request) {
	h.setStandardHeaders(w, false)
	if _, ok := h.requirePlatformAuthz(w, r, AuthzActRead); !ok {
		return
	}
	list, err := h.svc.ListPlatformPolicies(r.Context())
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, list)
}

// PutPlatformTokenPolicy serves PUT /api/v1/platform/token-policies/{tokenClass}.
func (h *Handler) PutPlatformTokenPolicy(w http.ResponseWriter, r *http.Request, tokenClass gen.TokenClass, _ gen.PutPlatformTokenPolicyParams) {
	h.setStandardHeaders(w, false)
	principal, ok := h.requirePlatformAuthz(w, r, AuthzActAdmin)
	if !ok {
		return
	}
	h.withScopedIdempotency(w, r, principal, authzenforcer.PlatformDomain, func(w http.ResponseWriter, r *http.Request) {
		var req gen.PlatformTokenPolicyPutRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		saved, err := h.svc.PutPlatformPolicy(r.Context(), principal.AccountID, userIDFromSubject(principal.Subject), tokenClass, req)
		if err != nil {
			h.writeError(w, r, err)
			return
		}
		_ = httpx.WriteJSON(w, http.StatusOK, saved)
	})
}

// CreateReauthRequest serves POST /api/v1/auth/reauth/requests (public with proof).
// Intentionally avoids httpx.Idempotency response caching so plaintext poll_secret
// is never stored; idempotent retries are handled hash-only in Service via
// in-place challenge rotation.
func (h *Handler) CreateReauthRequest(w http.ResponseWriter, r *http.Request, _ gen.CreateReauthRequestParams) {
	h.setStandardHeaders(w, true)
	var idemKey string
	if rawKey := r.Header.Get(httpx.HeaderIdempotencyKey); rawKey != "" {
		normalized, valid := normalizeIdempotencyKey(rawKey)
		if !valid {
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
		idemKey = normalized
	}
	var req gen.ReauthRequestCreateRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	resp, err := h.svc.CreateReauthRequest(r.Context(), req, idemKey)
	if err != nil {
		if errors.Is(err, storetp.ErrExpired) || errors.Is(err, storetp.ErrDuplicateIdemKey) {
			httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, errors.New("reauth request idempotency conflict"))
			return
		}
		h.writeError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusCreated, resp)
}

// ListReauthRequests serves GET /api/v1/auth/reauth/requests.
func (h *Handler) ListReauthRequests(w http.ResponseWriter, r *http.Request, params gen.ListReauthRequestsParams) {
	h.setStandardHeaders(w, true)
	principal, ok := h.requireTenantAuthz(w, r, AuthzObjSelf, AuthzActRead)
	if !ok {
		return
	}
	cursor := ""
	if params.Cursor != nil {
		cursor = *params.Cursor
	}
	limit := 50
	if params.Limit != nil {
		limit = *params.Limit
	}
	list, err := h.svc.ListReauthRequests(r.Context(), principal.AccountID, userIDFromSubject(principal.Subject), cursor, limit)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if list.NextCursor != nil && *list.NextCursor != "" {
		httpx.WriteNextLink(w, r, *list.NextCursor)
	}
	_ = httpx.WriteJSON(w, http.StatusOK, list)
}

// ApproveReauthRequest serves POST /api/v1/auth/reauth/requests/{requestId}/approve.
func (h *Handler) ApproveReauthRequest(w http.ResponseWriter, r *http.Request, requestId string, _ gen.ApproveReauthRequestParams) {
	h.setStandardHeaders(w, true)
	principal, ok := h.requireTenantAuthz(w, r, AuthzObjSelf, AuthzActWrite)
	if !ok {
		return
	}
	h.withScopedIdempotency(w, r, principal, principal.Domain(), func(w http.ResponseWriter, r *http.Request) {
		var req gen.ReauthRequestApproveRequest
		if !decodeJSONBody(w, r, &req) {
			return
		}
		resp, err := h.svc.ApproveReauthRequest(r.Context(), principal.AccountID, userIDFromSubject(principal.Subject), strings.TrimSpace(requestId), req)
		if err != nil {
			if errors.Is(err, storetp.ErrCrossTenant) {
				h.recordRefusal(r.Context(), principal, AuthzObjSelf, AuthzActWrite, "not_found", http.StatusNotFound)
			}
			h.writeError(w, r, err)
			return
		}
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// PollReauthRequest serves POST /api/v1/auth/reauth/requests/{requestId}/poll
// (public with single-use poll_secret). Note: intentionally NOT wrapped in HTTP
// idempotency caching because single-use replay must ALWAYS return 401
// invalid_credentials even if a caller replays an Idempotency-Key.
func (h *Handler) PollReauthRequest(w http.ResponseWriter, r *http.Request, requestId string, _ gen.PollReauthRequestParams) {
	h.setStandardHeaders(w, true)
	var req gen.ReauthRequestPollRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	resp, err := h.svc.PollReauthRequest(r.Context(), strings.TrimSpace(requestId), req)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) withScopedIdempotency(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	domain string,
	fn http.HandlerFunc,
) {
	if h.idemMiddleware == nil || r.Header.Get(httpx.HeaderIdempotencyKey) == "" {
		fn(w, r)
		return
	}
	ctx := r.Context()
	if strings.TrimSpace(principal.AccountID) == "" {
		ctx = ports.WithAccount(ctx, authzenforcer.PlatformDomain)
	} else if _, err := ports.RequireAccount(ctx); err != nil {
		ctx = ports.WithAccount(ctx, principal.AccountID)
	}
	scopedReq := cloneWithScopedIdempotencyKey(r.WithContext(ctx), domain, principal.Subject)
	h.idemMiddleware(fn).ServeHTTP(w, scopedReq)
}

func cloneWithScopedIdempotencyKey(r *http.Request, domain, subject string) *http.Request {
	trimmed, ok := normalizeIdempotencyKey(r.Header.Get(httpx.HeaderIdempotencyKey))
	if !ok {
		// Pass malformed key through untouched so httpx.Idempotency emits its canonical 400 problem.
		return r
	}
	sum := sha256.Sum256([]byte(
		strings.TrimSpace(domain) + "\x00" +
			strings.TrimSpace(subject) + "\x00" +
			r.Method + "\x00" +
			r.URL.EscapedPath() + "\x00" +
			trimmed,
	))
	cloned := r.Clone(r.Context())
	cloned.Header = r.Header.Clone()
	cloned.Header.Set(httpx.HeaderIdempotencyKey, hex.EncodeToString(sum[:]))
	return cloned
}

func normalizeIdempotencyKey(raw string) (string, bool) {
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

func (h *Handler) requireTenantAuthz(w http.ResponseWriter, r *http.Request, obj, act string) (authzenforcer.Principal, bool) {
	principal, ok := authzenforcer.PrincipalFromContext(r.Context())
	if !ok || strings.TrimSpace(principal.Subject) == "" || strings.TrimSpace(principal.AccountID) == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, storetp.ErrInvalidCredentials)
		return authzenforcer.Principal{}, false
	}
	if h.skipAuthz {
		return principal, true
	}
	if h.authorizer == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return authzenforcer.Principal{}, false
	}
	allowed, err := h.authorizer.Enforce(r.Context(), principal.Subject, principal.Domain(), obj, act)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, err)
		return authzenforcer.Principal{}, false
	}
	if !allowed {
		h.recordRefusal(r.Context(), principal, obj, act, "deny", http.StatusForbidden)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return authzenforcer.Principal{}, false
	}
	return principal, true
}

func (h *Handler) requirePlatformAuthz(w http.ResponseWriter, r *http.Request, act string) (authzenforcer.Principal, bool) {
	principal, ok := authzenforcer.PrincipalFromContext(r.Context())
	if !ok || strings.TrimSpace(principal.Subject) == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, storetp.ErrInvalidCredentials)
		return authzenforcer.Principal{}, false
	}
	if h.skipAuthz {
		return principal, true
	}
	if h.authorizer == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return authzenforcer.Principal{}, false
	}
	// Platform operator grants live in PlatformDomain ("*"), with fallback to
	// caller's tenant domain when scoped in tests or hybrid setups.
	allowed, err := h.authorizer.Enforce(r.Context(), principal.Subject, authzenforcer.PlatformDomain, AuthzObjPlatform, act)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, err)
		return authzenforcer.Principal{}, false
	}
	if !allowed && principal.Domain() != "" {
		allowed, err = h.authorizer.Enforce(r.Context(), principal.Subject, principal.Domain(), AuthzObjPlatform, act)
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, err)
			return authzenforcer.Principal{}, false
		}
	}
	if !allowed {
		h.recordRefusal(r.Context(), principal, AuthzObjPlatform, act, "deny", http.StatusForbidden)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return authzenforcer.Principal{}, false
	}
	return principal, true
}

func (h *Handler) recordRefusal(ctx context.Context, principal authzenforcer.Principal, obj, act, outcome string, status int) {
	if h.refusalAuditor == nil || strings.TrimSpace(principal.AccountID) == "" {
		return
	}
	_ = h.refusalAuditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.clock().UTC(),
		AccountID: principal.AccountID,
		Actor:     principal.Subject,
		Obj:       obj,
		Act:       act,
		Operation: obj + ":" + act,
		Target:    obj,
		Outcome:   outcome,
		Status:    status,
	})
}

func (h *Handler) setStandardHeaders(w http.ResponseWriter, noStore bool) {
	buildinfo.WriteHealthHeader(w)
	if noStore {
		w.Header().Set("Cache-Control", "no-store")
	}
}

func (h *Handler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	var valErr *authtp.ValidationError
	if errors.As(err, &valErr) {
		httpx.WriteProblem(w, httpx.Problem{
			Type:    httpx.DefaultProblemType,
			Title:   http.StatusText(http.StatusUnprocessableEntity),
			Status:  http.StatusUnprocessableEntity,
			Code:    httpx.CodeValidationFailed,
			Detail:  valErr.Message,
			Pointer: valErr.Pointer,
			TraceID: httpx.TraceIDFromContext(r.Context()),
		})
		return
	}
	switch {
	case errors.Is(err, storetp.ErrInvalidCredentials), errors.Is(err, authtp.ErrReauthRequired):
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("invalid credentials"))
	case errors.Is(err, storetp.ErrCrossTenant), errors.Is(err, ports.ErrNotFound):
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("not found"))
	case errors.Is(err, storetp.ErrExpired):
		httpx.ErrorContext(w, r.Context(), http.StatusGone, CodeReauthExpired, errors.New("reauth request expired"))
	case errors.Is(err, authtp.ErrIdempotencyKeyReuse):
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeIdempotencyKeyReuse, errors.New("idempotency key reused with different request payload"))
	case errors.Is(err, storetp.ErrConflict), errors.Is(err, storetp.ErrDuplicateIdemKey), errors.Is(err, ports.ErrConflict):
		httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict, errors.New("reauth request already decided"))
	case errors.Is(err, ports.ErrMissingAccount):
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("invalid credentials"))
	default:
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, err)
	}
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	if r.Body == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return false
	}
	limited := io.LimitReader(r.Body, maxBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unable to read request body"))
		return false
	}
	if len(raw) > maxBodyBytes {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodeInvalidRequest, errors.New("request body too large"))
		return false
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is empty"))
		return false
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON request body"))
		return false
	}
	return true
}

func userIDFromSubject(sub string) string {
	trimmed := strings.TrimSpace(sub)
	return strings.TrimPrefix(trimmed, authzenforcer.UserSubjectPrefix)
}

// WrapServer wraps base so the 8 CAP-AUTH-TOKEN-TTL operations delegate to h
// while every other ServerInterface method delegates to base.
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	if h == nil {
		return base
	}
	return &tokenPolicyServer{
		ServerInterface: base,
		handler:         h,
	}
}

type tokenPolicyServer struct {
	gen.ServerInterface
	handler *Handler
}

func (s *tokenPolicyServer) ListTokenPolicies(w http.ResponseWriter, r *http.Request) {
	s.handler.ListTokenPolicies(w, r)
}

func (s *tokenPolicyServer) PutTokenPolicy(w http.ResponseWriter, r *http.Request, tokenClass gen.TokenClass, params gen.PutTokenPolicyParams) {
	s.handler.PutTokenPolicy(w, r, tokenClass, params)
}

func (s *tokenPolicyServer) ListPlatformTokenPolicies(w http.ResponseWriter, r *http.Request) {
	s.handler.ListPlatformTokenPolicies(w, r)
}

func (s *tokenPolicyServer) PutPlatformTokenPolicy(w http.ResponseWriter, r *http.Request, tokenClass gen.TokenClass, params gen.PutPlatformTokenPolicyParams) {
	s.handler.PutPlatformTokenPolicy(w, r, tokenClass, params)
}

func (s *tokenPolicyServer) CreateReauthRequest(w http.ResponseWriter, r *http.Request, params gen.CreateReauthRequestParams) {
	s.handler.CreateReauthRequest(w, r, params)
}

func (s *tokenPolicyServer) ListReauthRequests(w http.ResponseWriter, r *http.Request, params gen.ListReauthRequestsParams) {
	s.handler.ListReauthRequests(w, r, params)
}

func (s *tokenPolicyServer) ApproveReauthRequest(w http.ResponseWriter, r *http.Request, requestId string, params gen.ApproveReauthRequestParams) {
	s.handler.ApproveReauthRequest(w, r, requestId, params)
}

func (s *tokenPolicyServer) PollReauthRequest(w http.ResponseWriter, r *http.Request, requestId string, params gen.PollReauthRequestParams) {
	s.handler.PollReauthRequest(w, r, requestId, params)
}
