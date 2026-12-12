package public

import (
	"errors"
	"net/http"

	openapidist "github.com/hugo-ai/hugo/api/openapi/dist"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
)

// GetPublicOpenAPIJSON serves GET /api/v1/public/openapi.json (external/public
// OpenAPI 3.1 contract, unauthenticated + CORS).
func (h *Handler) GetPublicOpenAPIJSON(w http.ResponseWriter, _ *http.Request) {
	h.writeVersionHeaders(w, h.buildIdentityFunc())
	w.Header().Set("Cache-Control", PublicOpenAPICacheControl)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapidist.ExternalJSON)
}

// GetPublicOpenAPIYAML serves GET /api/v1/public/openapi.yaml (external/public
// OpenAPI 3.1 contract, unauthenticated + CORS).
func (h *Handler) GetPublicOpenAPIYAML(w http.ResponseWriter, _ *http.Request) {
	h.writeVersionHeaders(w, h.buildIdentityFunc())
	w.Header().Set("Cache-Control", PublicOpenAPICacheControl)
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapidist.ExternalYAML)
}

// GetPrivateOpenAPIJSON serves GET /api/v1/openapi.json (complete private +
// external OpenAPI 3.1 contract, authenticated via Casbin platform:read).
func (h *Handler) GetPrivateOpenAPIJSON(w http.ResponseWriter, r *http.Request) {
	if !h.authorizePlatformRead(w, r) {
		return
	}
	h.writeVersionHeaders(w, h.buildIdentityFunc())
	w.Header().Set("Cache-Control", PrivateOpenAPICacheControl)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapidist.PrivateJSON)
}

// GetPrivateOpenAPIYAML serves GET /api/v1/openapi.yaml (complete private +
// external OpenAPI 3.1 contract, authenticated via Casbin platform:read).
func (h *Handler) GetPrivateOpenAPIYAML(w http.ResponseWriter, r *http.Request) {
	if !h.authorizePlatformRead(w, r) {
		return
	}
	h.writeVersionHeaders(w, h.buildIdentityFunc())
	w.Header().Set("Cache-Control", PrivateOpenAPICacheControl)
	w.Header().Set("Content-Type", "application/yaml; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(openapidist.PrivateYAML)
}

// authorizePlatformRead enforces Casbin `platform:read` defense-in-depth when
// handlers are invoked directly or behind the authz middleware. No role checks
// appear in code — every decision passes through Casbin.
func (h *Handler) authorizePlatformRead(w http.ResponseWriter, r *http.Request) bool {
	principal, ok := authzenforcer.PrincipalFromContext(r.Context())
	if !ok || principal.Subject == "" {
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, httpx.CodeInvalidCredentials, authzenforcer.ErrUnauthenticated)
		return false
	}
	if h.enforcer == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("authorization enforcer unavailable"))
		return false
	}

	allowed, err := h.enforcer.Enforce(r.Context(), principal.Subject, principal.Domain(), "platform", "read")
	if err != nil {
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
		return false
	}
	if !allowed && principal.Domain() != authzenforcer.PlatformDomain {
		allowed, err = h.enforcer.Enforce(r.Context(), principal.Subject, authzenforcer.PlatformDomain, "platform", "read")
		if err != nil {
			httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization error"))
			return false
		}
	}
	if !allowed {
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
		return false
	}
	return true
}
