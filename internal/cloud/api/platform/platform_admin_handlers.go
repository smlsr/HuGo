package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformsvc "github.com/hugo-ai/hugo/internal/platform"
	"github.com/hugo-ai/hugo/internal/store/platformadmin"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// forbiddenSecretCrossPlaneFields rejects attempts to attach tenant/user BYOK
// scope identifiers to platform_managed secret payloads.
var forbiddenSecretCrossPlaneFields = map[string]bool{
	"account_id":    true,
	"tenant_id":     true,
	"org_id":        true,
	"user_id":       true,
	"bot_id":        true,
	"credential_id": true,
	"user_byok":     true,
	"byok":          true,
	"byok_key":      true,
}

// GetPlatformMaintenance handles GET /api/v1/platform/maintenance
// (operationId getPlatformMaintenance, x-authz: {obj: platform_maintenance, act: read}).
func (h *Handler) GetPlatformMaintenance(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_maintenance", "read"); !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	state, err := h.platformAdmin.GetMaintenance(r.Context())
	if err != nil {
		h.writePlatformAdminError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, maintenanceToGen(state, ""))
}

// PutPlatformMaintenance handles PUT /api/v1/platform/maintenance
// (operationId putPlatformMaintenance, x-authz: {obj: platform_maintenance, act: write}).
func (h *Handler) PutPlatformMaintenance(w http.ResponseWriter, r *http.Request, _ gen.PutPlatformMaintenanceParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_maintenance", "write")
	if !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.PutPlatformMaintenanceRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}

		res, err := h.platformAdmin.UpdateMaintenance(r.Context(), platformsvc.UpdateMaintenanceInput{
			Actor:           actorFromPrincipal(principal),
			MaintenanceMode: req.MaintenanceMode,
			DrainAction:     derefStr(req.DrainAction),
			DrainState:      derefStr(req.DrainState),
			CacheAction:     derefStr(req.CacheAction),
			CacheState:      derefStr(req.CacheState),
			FleetHealth:     derefStr(req.FleetHealth),
			Reason:          derefStr(req.Reason),
			ExpectedVersion: req.ExpectedVersion,
		})
		if err != nil {
			h.writePlatformAdminError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, maintenanceToGen(res.State, res.AuditID))
	})
}

// ListPlatformAdmins handles GET /api/v1/platform/admins
// (operationId listPlatformAdmins, x-authz: {obj: platform_admin, act: read}).
func (h *Handler) ListPlatformAdmins(w http.ResponseWriter, r *http.Request, params gen.ListPlatformAdminsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_admin", "read"); !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	cursor := derefStr(params.Cursor)
	includeRevoked := params.IncludeRevoked != nil && *params.IncludeRevoked

	res, err := h.platformAdmin.ListAdmins(r.Context(), platformadmin.PlatformAdminListFilter{
		IncludeRevoked: includeRevoked,
		Limit:          limit,
		Cursor:         cursor,
	})
	if err != nil {
		h.writePlatformAdminError(w, r, err)
		return
	}

	items := make([]gen.PlatformAdminRecord, 0, len(res.Items))
	for _, item := range res.Items {
		items = append(items, adminToGen(item))
	}
	httpx.WriteNextLink(w, r, res.NextCursor)

	activeCount := int(res.ActiveCount)
	resp := gen.PlatformAdminListResponse{
		Items:       &items,
		ActiveCount: &activeCount,
	}
	if res.NextCursor != "" {
		next := res.NextCursor
		resp.NextCursor = &next
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// CreatePlatformAdmin handles POST /api/v1/platform/admins
// (operationId createPlatformAdmin, x-authz: {obj: platform_admin, act: write}).
func (h *Handler) CreatePlatformAdmin(w http.ResponseWriter, r *http.Request, _ gen.CreatePlatformAdminParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_admin", "write")
	if !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.CreatePlatformAdminRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}
		email := ""
		if req.Email != nil {
			email = string(*req.Email)
		}

		view, err := h.platformAdmin.CreateOrPromoteAdmin(r.Context(), platformsvc.CreateAdminInput{
			Actor:       actorFromPrincipal(principal),
			Email:       email,
			UserID:      derefStr(req.UserId),
			DisplayName: derefStr(req.DisplayName),
			Mode:        derefStr(req.Mode),
			RoleLabel:   derefStr(req.RoleLabel),
			Note:        derefStr(req.Note),
			Reason:      derefStr(req.Reason),
		})
		if err != nil {
			h.writePlatformAdminError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, adminToGen(view))
	})
}

// UpdatePlatformAdmin handles PATCH /api/v1/platform/admins/{adminId}
// (operationId updatePlatformAdmin, x-authz: {obj: platform_admin, act: write}).
func (h *Handler) UpdatePlatformAdmin(w http.ResponseWriter, r *http.Request, adminId string, _ gen.UpdatePlatformAdminParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_admin", "write")
	if !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.UpdatePlatformAdminRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}

		// Revoking an admin via status transition additionally requires
		// Casbin `(platform_admin, admin)` (never a role check in code).
		if req.Status != nil && strings.EqualFold(strings.TrimSpace(*req.Status), platformadmin.AdminStatusRevoked) {
			if _, ok := h.authorizeProtected(w, r, "platform_admin", "admin"); !ok {
				return
			}
		}

		view, err := h.platformAdmin.UpdateAdmin(r.Context(), platformsvc.UpdateAdminInput{
			Actor:     actorFromPrincipal(principal),
			AdminID:   adminId,
			Note:      req.Note,
			RoleLabel: req.RoleLabel,
			Status:    req.Status,
			Reason:    derefStr(req.Reason),
		})
		if err != nil {
			h.writePlatformAdminError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, adminToGen(view))
	})
}

// RemovePlatformAdmin handles DELETE /api/v1/platform/admins/{adminId}
// (operationId removePlatformAdmin, x-authz: {obj: platform_admin, act: admin}).
func (h *Handler) RemovePlatformAdmin(w http.ResponseWriter, r *http.Request, adminId string, _ gen.RemovePlatformAdminParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_admin", "admin")
	if !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		reason := strings.TrimSpace(r.URL.Query().Get("reason"))
		view, err := h.platformAdmin.RemoveAdmin(r.Context(), actorFromPrincipal(principal), adminId, reason)
		if err != nil {
			h.writePlatformAdminError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, adminToGen(view))
	})
}

// ListPlatformSecrets handles GET /api/v1/platform/secrets
// (operationId listPlatformSecrets, x-authz: {obj: platform_secret, act: read}).
func (h *Handler) ListPlatformSecrets(w http.ResponseWriter, r *http.Request, params gen.ListPlatformSecretsParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_secret", "read"); !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	limit := 0
	if params.Limit != nil {
		limit = *params.Limit
	}
	res, err := h.platformAdmin.ListSecrets(r.Context(), platformadmin.PlatformSecretListFilter{
		Provider:       derefStr(params.Provider),
		Service:        derefStr(params.Service),
		IncludeRevoked: params.IncludeRevoked != nil && *params.IncludeRevoked,
		Limit:          limit,
		Cursor:         derefStr(params.Cursor),
	})
	if err != nil {
		h.writePlatformAdminError(w, r, err)
		return
	}

	items := make([]gen.PlatformSecretMetadata, 0, len(res.Items))
	for _, s := range res.Items {
		items = append(items, secretToGen(s, ""))
	}
	httpx.WriteNextLink(w, r, res.NextCursor)

	externalProbes := h.platformAdmin.ProbeKnownSecretStatuses(r.Context())
	externalStatuses := make([]gen.PlatformSecretExternalStatus, 0, len(externalProbes))
	for _, st := range externalProbes {
		item := gen.PlatformSecretExternalStatus{
			Key:        st.Key,
			Configured: st.Configured,
			Source:     gen.PlatformSecretExternalStatusSource(st.Source),
		}
		if st.SecretRef != "" {
			ref := st.SecretRef
			item.SecretRef = &ref
		}
		externalStatuses = append(externalStatuses, item)
	}

	resp := gen.PlatformSecretListResponse{
		Items:            &items,
		ExternalStatuses: &externalStatuses,
	}
	if res.NextCursor != "" {
		next := res.NextCursor
		resp.NextCursor = &next
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// CreatePlatformSecret handles POST /api/v1/platform/secrets
// (operationId createPlatformSecret, x-authz: {obj: platform_secret, act: write}).
func (h *Handler) CreatePlatformSecret(w http.ResponseWriter, r *http.Request, _ gen.CreatePlatformSecretParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_secret", "write")
	if !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		defer clear(raw)

		var req gen.CreatePlatformSecretRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}
		if field, found := detectCrossPlaneAdditionalProperty(req.AdditionalProperties); found {
			_ = h.platformAdmin.RecordAuthzRefusal(r.Context(), actorFromPrincipal(principal), "platform.secret.create", "platform_secret", derefStr(req.Name), "cross_plane_field_rejected")
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/" + field,
				Message: "tenant/user BYOK fields are strictly forbidden on /api/v1/platform/secrets",
			})
			return
		}

		view, err := h.platformAdmin.CreateOrReplaceSecret(r.Context(), platformsvc.CreateSecretInput{
			Actor:       actorFromPrincipal(principal),
			Name:        derefStr(req.Name),
			Plane:       derefStr(req.Plane),
			Provider:    derefStr(req.Provider),
			Service:     derefStr(req.Service),
			SecretValue: derefStr(req.SecretValue),
			SecretRef:   derefStr(req.SecretRef),
			Reason:      derefStr(req.Reason),
		})
		if err != nil {
			h.writePlatformAdminError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, secretToGen(view.Secret, view.AuditID))
	})
}

// RotatePlatformSecret handles POST /api/v1/platform/secrets/{secretId}/rotate
// (operationId rotatePlatformSecret, x-authz: {obj: platform_secret, act: write}).
func (h *Handler) RotatePlatformSecret(w http.ResponseWriter, r *http.Request, secretId string, _ gen.RotatePlatformSecretParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_secret", "write")
	if !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		defer clear(raw)

		var req gen.RotatePlatformSecretRequest
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}
		if field, found := detectCrossPlaneAdditionalProperty(req.AdditionalProperties); found {
			_ = h.platformAdmin.RecordAuthzRefusal(r.Context(), actorFromPrincipal(principal), "platform.secret.rotate", "platform_secret", secretId, "cross_plane_field_rejected")
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/" + field,
				Message: "tenant/user BYOK fields are strictly forbidden on /api/v1/platform/secrets",
			})
			return
		}

		view, err := h.platformAdmin.RotateSecret(r.Context(), platformsvc.RotateSecretInput{
			Actor:       actorFromPrincipal(principal),
			SecretID:    secretId,
			Plane:       derefStr(req.Plane),
			SecretValue: derefStr(req.SecretValue),
			SecretRef:   derefStr(req.SecretRef),
			Reason:      derefStr(req.Reason),
		})
		if err != nil {
			h.writePlatformAdminError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, secretToGen(view.Secret, view.AuditID))
	})
}

// RevokePlatformSecret handles POST /api/v1/platform/secrets/{secretId}/revoke
// (operationId revokePlatformSecret, x-authz: {obj: platform_secret, act: admin}).
func (h *Handler) RevokePlatformSecret(w http.ResponseWriter, r *http.Request, secretId string, params gen.RevokePlatformSecretParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_secret", "admin")
	if !ok {
		return
	}
	if h == nil || h.platformAdmin == nil {
		h.logOutcome(r.Context(), "platform_admin_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform admin store unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		reason := strings.TrimSpace(derefStr(params.Reason))
		if reason == "" {
			reason = strings.TrimSpace(r.URL.Query().Get("reason"))
		}
		plane := strings.TrimSpace(derefStr(params.Plane))
		if plane == "" {
			plane = strings.TrimSpace(r.URL.Query().Get("plane"))
		}

		raw, err := readOptionalBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		defer clear(raw)

		if len(raw) > 0 {
			var bodyObj map[string]any
			dec := json.NewDecoder(bytes.NewReader(raw))
			if err := dec.Decode(&bodyObj); err != nil || bodyObj == nil {
				h.logOutcome(r.Context(), "invalid_request")
				httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
				return
			}
			var trailing any
			if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
				h.logOutcome(r.Context(), "invalid_request")
				httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
				return
			}
			if field, found := detectCrossPlaneAdditionalProperty(bodyObj); found {
				_ = h.platformAdmin.RecordAuthzRefusal(r.Context(), actorFromPrincipal(principal), "platform.secret.revoke", "platform_secret", secretId, "cross_plane_field_rejected")
				httpx.FromError(w, r, &httpx.FieldError{
					Field:   "/" + field,
					Message: "tenant/user BYOK fields are strictly forbidden on /api/v1/platform/secrets",
				})
				return
			}
			for key, val := range bodyObj {
				switch key {
				case "reason":
					if val == nil {
						continue
					}
					s, ok := val.(string)
					if !ok {
						h.logOutcome(r.Context(), "invalid_request")
						httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("reason must be a string"))
						return
					}
					if strings.TrimSpace(s) != "" {
						reason = strings.TrimSpace(s)
					}
				case "plane":
					if val == nil {
						continue
					}
					s, ok := val.(string)
					if !ok {
						h.logOutcome(r.Context(), "invalid_request")
						httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("plane must be a string"))
						return
					}
					plane = strings.TrimSpace(s)
				default:
					h.logOutcome(r.Context(), "validation_failed")
					httpx.FromError(w, r, &httpx.FieldError{
						Field:   "/" + key,
						Message: "unknown field",
					})
					return
				}
			}
		}

		view, err := h.platformAdmin.RevokeSecretWithInput(r.Context(), platformsvc.RevokeSecretInput{
			Actor:    actorFromPrincipal(principal),
			SecretID: secretId,
			Plane:    plane,
			Reason:   reason,
		})
		if err != nil {
			h.writePlatformAdminError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, secretToGen(view.Secret, view.AuditID))
	})
}

func readOptionalBodyBytes(r *http.Request) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, maxRequestBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxRequestBodyBytes {
		return nil, &http.MaxBytesError{Limit: maxRequestBodyBytes}
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	return data, nil
}

// --- Error mapping & generated-type converters ---

func (h *Handler) writePlatformAdminError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	var valErr *platformsvc.ValidationError
	if errors.As(err, &valErr) {
		h.logOutcome(ctx, "validation_failed")
		if len(valErr.Fields) > 0 {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   valErr.Fields[0].Pointer,
				Message: valErr.Fields[0].Message,
			})
			return
		}
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, valErr)
		return
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		h.logOutcome(ctx, "not_found")
		httpx.ErrorContext(w, ctx, http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
	case errors.Is(err, platformsvc.ErrLastActiveAdmin):
		h.logOutcome(ctx, "last_active_admin_conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, platformsvc.ErrAlreadyActive),
		errors.Is(err, platformsvc.ErrAlreadyRevoked),
		errors.Is(err, platformsvc.ErrVersionConflict),
		errors.Is(err, platformsvc.ErrUserIDEmailMismatch),
		errors.Is(err, ports.ErrConflict):
		h.logOutcome(ctx, "conflict")
		httpx.ErrorContext(w, ctx, http.StatusConflict, httpx.CodeConflict, err)
	case errors.Is(err, platformsvc.ErrCrossPlaneRefused):
		h.logOutcome(ctx, "cross_plane_refused")
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/plane",
			Message: err.Error(),
		})
	case errors.Is(err, platformsvc.ErrKMSUnavailable):
		h.logOutcome(ctx, "kms_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform kms unavailable"))
	case errors.Is(err, ports.ErrInvalidInput):
		h.logOutcome(ctx, "validation_failed")
		httpx.ErrorContext(w, ctx, http.StatusUnprocessableEntity, httpx.CodeValidationFailed, err)
	default:
		h.logOutcome(ctx, "internal_error")
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("internal platform error"))
	}
}

func (h *Handler) recordPlatformAuthzRefusal(ctx context.Context, principal authzenforcer.Principal, obj, act, reason string) {
	if h == nil || h.platformAdmin == nil {
		return
	}
	if !strings.HasPrefix(obj, "platform_") {
		return
	}
	_ = h.platformAdmin.RecordAuthzRefusal(ctx, actorFromPrincipal(principal), fmt.Sprintf("authz.%s.%s", obj, act), obj, obj, reason)
}

func detectCrossPlaneAdditionalProperty(extra map[string]any) (string, bool) {
	for k := range extra {
		if forbiddenSecretCrossPlaneFields[strings.ToLower(strings.TrimSpace(k))] {
			return k, true
		}
	}
	return "", false
}

func maintenanceToGen(m platformadmin.PlatformMaintenance, auditID string) gen.PlatformMaintenanceState {
	mode := m.MaintenanceMode
	drain := m.DrainState
	cache := m.CacheState
	ver := m.FleetVersion
	health := m.FleetHealth
	updatedAt := m.UpdatedAt
	rowVer := m.Version
	out := gen.PlatformMaintenanceState{
		MaintenanceMode: &mode,
		DrainState:      &drain,
		CacheState:      &cache,
		FleetVersion:    &ver,
		FleetHealth:     &health,
		UpdatedAt:       &updatedAt,
		Version:         &rowVer,
	}
	if strings.TrimSpace(m.Reason) != "" {
		r := m.Reason
		out.Reason = &r
	}
	if strings.TrimSpace(m.UpdatedBy) != "" {
		ub := m.UpdatedBy
		out.UpdatedBy = &ub
	}
	if strings.TrimSpace(auditID) != "" {
		aid := auditID
		out.AuditId = &aid
	}
	return out
}

func adminToGen(v platformsvc.AdminView) gen.PlatformAdminRecord {
	a := v.Admin
	id := a.ID
	email := openapi_types.Email(a.Email)
	canon := a.CanonicalRole
	roleLabel := a.RoleLabel
	status := a.Status
	isLast := v.IsLastActiveAdmin
	createdAt := a.CreatedAt
	updatedAt := a.UpdatedAt

	out := gen.PlatformAdminRecord{
		Id:                &id,
		Email:             &email,
		CanonicalRole:     &canon,
		RoleLabel:         &roleLabel,
		Status:            &status,
		IsLastActiveAdmin: &isLast,
		LastActiveAt:      a.LastActiveAt,
		CreatedAt:         &createdAt,
		UpdatedAt:         &updatedAt,
		RevokedAt:         a.RevokedAt,
	}
	if strings.TrimSpace(a.UserID) != "" {
		uid := a.UserID
		out.UserId = &uid
	}
	if strings.TrimSpace(a.AliasOf) != "" {
		ao := a.AliasOf
		out.AliasOf = &ao
	}
	if strings.TrimSpace(a.Note) != "" {
		n := a.Note
		out.Note = &n
	}
	if strings.TrimSpace(v.AuditID) != "" {
		aid := v.AuditID
		out.AuditId = &aid
	}
	return out
}

func secretToGen(s platformadmin.PlatformSecret, auditID string) gen.PlatformSecretMetadata {
	id := s.ID
	name := s.Name
	plane := s.Plane
	provider := s.Provider
	svc := s.Service
	fp := s.Fingerprint
	health := s.Health
	createdAt := s.CreatedAt
	updatedAt := s.UpdatedAt

	ver := strconv.FormatInt(s.ActiveVersion, 10)
	if s.Status == platformadmin.SecretStatusRevoked {
		ver = platformadmin.SecretStatusRevoked
	}

	out := gen.PlatformSecretMetadata{
		Id:          &id,
		Name:        &name,
		Plane:       &plane,
		Provider:    &provider,
		Service:     &svc,
		Fingerprint: &fp,
		Version:     &ver,
		Health:      &health,
		RotatedAt:   s.RotatedAt,
		RevokedAt:   s.RevokedAt,
		CreatedAt:   &createdAt,
		UpdatedAt:   &updatedAt,
	}
	if strings.TrimSpace(s.SecretRef) != "" {
		sr := s.SecretRef
		out.SecretRef = &sr
	}
	if strings.TrimSpace(s.KMSKeyVersion) != "" {
		kv := s.KMSKeyVersion
		out.KmsKeyVersion = &kv
	}
	if strings.TrimSpace(auditID) != "" {
		aid := auditID
		out.AuditId = &aid
	}
	return out
}

func writeBodyReadError(w http.ResponseWriter, r *http.Request, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		httpx.ErrorContext(w, r.Context(), http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, err)
		return
	}
	httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
