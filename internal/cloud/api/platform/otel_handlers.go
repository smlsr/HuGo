package platform

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformotel "github.com/hugo-ai/hugo/internal/platform/otel"
)

// GetPlatformOtelStatus handles GET /api/v1/platform/otel/status
// (operationId getPlatformOtelStatus, x-authz: {obj: platform_otel, act: read}).
func (h *Handler) GetPlatformOtelStatus(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_otel", "read"); !ok {
		return
	}
	if h == nil || h.platformOtel == nil {
		h.logOutcome(r.Context(), "platform_otel_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform otel supervisor unavailable"))
		return
	}

	status, err := h.platformOtel.GetStatus(r.Context())
	if err != nil {
		h.writePlatformOtelError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, otelStatusToGen(status))
}

// GetPlatformOtelConfig handles GET /api/v1/platform/otel/config
// (operationId getPlatformOtelConfig, x-authz: {obj: platform_otel, act: read}).
func (h *Handler) GetPlatformOtelConfig(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_otel", "read"); !ok {
		return
	}
	if h == nil || h.platformOtel == nil {
		h.logOutcome(r.Context(), "platform_otel_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform otel supervisor unavailable"))
		return
	}

	cfg, err := h.platformOtel.GetConfig(r.Context())
	if err != nil {
		h.writePlatformOtelError(w, r, err)
		return
	}
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, otelConfigToGen(cfg))
}

// PutPlatformOtelConfig handles PUT /api/v1/platform/otel/config
// (operationId putPlatformOtelConfig, x-authz: {obj: platform_otel, act: write}).
func (h *Handler) PutPlatformOtelConfig(w http.ResponseWriter, r *http.Request, _ gen.PutPlatformOtelConfigParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_otel", "write")
	if !ok {
		return
	}
	if h == nil || h.platformOtel == nil {
		h.logOutcome(r.Context(), "platform_otel_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform otel supervisor unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		raw, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			writeBodyReadError(w, r, err)
			return
		}
		var req gen.PlatformOtelConfig
		if err := json.Unmarshal(raw, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}

		snap, err := h.platformOtel.PutConfig(r.Context(), actorFromPrincipal(principal), platformotel.ConfigInput{
			ConfigText:   derefStr(req.ConfigText),
			ExporterMode: derefStr(req.ExporterMode),
			ProjectID:    derefStr(req.ProjectId),
			ReloadMode:   derefStr(req.ReloadMode),
			Summary:      derefStr(req.Summary),
			Reason:       derefStr(req.Reason),
		})
		if err != nil {
			h.writePlatformOtelError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, otelConfigToGen(snap))
	})
}

// ValidatePlatformOtelConfig handles POST /api/v1/platform/otel/validate
// (operationId validatePlatformOtelConfig, x-authz: {obj: platform_otel, act: write}).
// Performs deterministic validation without mutating the active revision or disk config.
func (h *Handler) ValidatePlatformOtelConfig(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_otel", "write"); !ok {
		return
	}
	if h == nil || h.platformOtel == nil {
		h.logOutcome(r.Context(), "platform_otel_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform otel supervisor unavailable"))
		return
	}

	raw, err := readBodyBytes(r)
	if err != nil {
		h.logOutcome(r.Context(), "invalid_request")
		writeBodyReadError(w, r, err)
		return
	}
	var req gen.PlatformOtelConfig
	if err := json.Unmarshal(raw, &req); err != nil {
		h.logOutcome(r.Context(), "invalid_request")
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
		return
	}

	res := h.platformOtel.Validate(r.Context(), platformotel.ConfigInput{
		ConfigText:   derefStr(req.ConfigText),
		ExporterMode: derefStr(req.ExporterMode),
		ProjectID:    derefStr(req.ProjectId),
		ReloadMode:   derefStr(req.ReloadMode),
		Summary:      derefStr(req.Summary),
		Reason:       derefStr(req.Reason),
	})
	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, otelValidationToGen(res))
}

// ReloadPlatformOtelConfig handles POST /api/v1/platform/otel/reload
// (operationId reloadPlatformOtelConfig, x-authz: {obj: platform_otel, act: admin}).
func (h *Handler) ReloadPlatformOtelConfig(w http.ResponseWriter, r *http.Request, _ gen.ReloadPlatformOtelConfigParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_otel", "admin")
	if !ok {
		return
	}
	if h == nil || h.platformOtel == nil {
		h.logOutcome(r.Context(), "platform_otel_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform otel supervisor unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		reason, err := readOptionalReason(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}
		status, err := h.platformOtel.Reload(r.Context(), actorFromPrincipal(principal), reason)
		if err != nil {
			h.writePlatformOtelError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, otelStatusToGen(status))
	})
}

// RestartPlatformOtel handles POST /api/v1/platform/otel/restart
// (operationId restartPlatformOtel, x-authz: {obj: platform_otel, act: admin}).
func (h *Handler) RestartPlatformOtel(w http.ResponseWriter, r *http.Request, _ gen.RestartPlatformOtelParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_otel", "admin")
	if !ok {
		return
	}
	if h == nil || h.platformOtel == nil {
		h.logOutcome(r.Context(), "platform_otel_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("platform otel supervisor unavailable"))
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		reason, err := readOptionalReason(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_request")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("malformed JSON body"))
			return
		}
		status, err := h.platformOtel.Restart(r.Context(), actorFromPrincipal(principal), reason)
		if err != nil {
			h.writePlatformOtelError(w, r, err)
			return
		}
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, otelStatusToGen(status))
	})
}

func (h *Handler) writePlatformOtelError(w http.ResponseWriter, r *http.Request, err error) {
	ctx := r.Context()
	var valErr *platformotel.ValidationFailedError
	if errors.As(err, &valErr) {
		h.logOutcome(ctx, "validation_failed")
		msg := "collector config validation failed"
		if len(valErr.Result.Messages) > 0 {
			msg = platformotel.SanitizeText(valErr.Result.Messages[0])
		}
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   valErr.PrimaryPointer(),
			Message: msg,
		})
		return
	}
	var unhealthyErr *platformotel.CollectorUnhealthyError
	if errors.As(err, &unhealthyErr) {
		h.logOutcome(ctx, "collector_unhealthy")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New(platformotel.SanitizeText(unhealthyErr.Error())))
		return
	}
	if errors.Is(err, platformotel.ErrAuditUnavailable) || errors.Is(err, platformotel.ErrCollectorWiring) {
		h.logOutcome(ctx, "platform_otel_unavailable")
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New(platformotel.SanitizeText(err.Error())))
		return
	}
	h.writePlatformAdminError(w, r, err)
}

func readOptionalReason(r *http.Request) (string, error) {
	if r == nil || r.Body == nil || r.ContentLength == 0 {
		return "", nil
	}
	raw, err := readBodyBytes(r)
	if err != nil {
		return "", err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return "", nil
	}
	var payload struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", err
	}
	return platformotel.SanitizeText(strings.TrimSpace(payload.Reason)), nil
}

func otelValidationToGen(res platformotel.ValidationResult) gen.PlatformConfigValidationResult {
	ok := res.OK
	msgs := make([]string, len(res.Messages))
	copy(msgs, res.Messages)
	out := gen.PlatformConfigValidationResult{
		Ok:       &ok,
		Messages: &msgs,
	}
	if len(res.Errors) > 0 {
		errs := make([]gen.PlatformOtelValidationError, 0, len(res.Errors))
		for _, e := range res.Errors {
			errs = append(errs, gen.PlatformOtelValidationError{
				Code:    e.Code,
				Path:    e.Path,
				Message: e.Message,
			})
		}
		out.Errors = &errs
	}
	if res.Digest != "" {
		d := res.Digest
		out.Digest = &d
	}
	if res.ExporterMode != "" {
		m := res.ExporterMode
		out.ExporterMode = &m
	}
	if res.ProjectID != "" {
		p := res.ProjectID
		out.ProjectId = &p
	}
	return out
}

func otelRevisionsToGen(revs []platformotel.RevisionSummary) *[]gen.PlatformOtelRevisionSummary {
	if len(revs) == 0 {
		return nil
	}
	out := make([]gen.PlatformOtelRevisionSummary, 0, len(revs))
	for _, r := range revs {
		id := r.ID
		rev := r.Revision
		num := r.RevisionNumber
		digest := r.Digest
		status := r.Status
		exp := r.ExporterMode
		proj := r.ProjectID
		sum := r.Summary
		by := r.CreatedBy
		at := r.CreatedAt
		item := gen.PlatformOtelRevisionSummary{
			Id:             &id,
			Revision:       &rev,
			RevisionNumber: &num,
			Digest:         &digest,
			Status:         &status,
			ExporterMode:   &exp,
			ProjectId:      &proj,
			Summary:        &sum,
			CreatedBy:      &by,
			CreatedAt:      &at,
			AppliedAt:      r.AppliedAt,
		}
		out = append(out, item)
	}
	return &out
}

func otelConfigToGen(c platformotel.ConfigSnapshot) gen.PlatformOtelConfig {
	rev := c.Revision
	num := c.RevisionNumber
	text := c.ConfigText
	exp := c.ExporterMode
	proj := c.ProjectID
	rm := c.ReloadMode
	digest := c.Digest
	status := c.Status
	summary := c.Summary
	by := c.UpdatedBy
	out := gen.PlatformOtelConfig{
		Revision:       &rev,
		RevisionNumber: &num,
		ConfigText:     &text,
		ExporterMode:   &exp,
		ProjectId:      &proj,
		ReloadMode:     &rm,
		Digest:         &digest,
		Status:         &status,
		Summary:        &summary,
		UpdatedBy:      &by,
		UpdatedAt:      c.UpdatedAt,
		AppliedAt:      c.AppliedAt,
		Revisions:      otelRevisionsToGen(c.Revisions),
	}
	if c.Reason != "" {
		r := c.Reason
		out.Reason = &r
	}
	if c.AuditID != "" {
		aid := c.AuditID
		out.AuditId = &aid
	}
	return out
}

func otelStatusToGen(s platformotel.StatusSnapshot) gen.PlatformOtelStatus {
	svc := s.Service
	health := s.Health
	exp := s.ExporterMode
	proj := s.ProjectID
	rm := s.ReloadMode
	activeRev := s.ActiveRevision
	revNum := s.RevisionNumber
	digest := s.ConfigDigest
	lastAction := s.LastAction
	lastMode := s.LastActionMode
	lastOutcome := s.LastActionOutcome
	restarts := s.RestartCount
	rolledBack := s.RolledBack

	out := gen.PlatformOtelStatus{
		Service:           &svc,
		Health:            &health,
		ExporterMode:      &exp,
		ProjectId:         &proj,
		ReloadMode:        &rm,
		ActiveRevision:    &activeRev,
		RevisionNumber:    &revNum,
		ConfigDigest:      &digest,
		LastAction:        &lastAction,
		LastActionMode:    &lastMode,
		LastActionOutcome: &lastOutcome,
		LastActionAt:      s.LastActionAt,
		HealthCheckedAt:   s.HealthCheckedAt,
		RestartCount:      &restarts,
		RolledBack:        &rolledBack,
		Revisions:         otelRevisionsToGen(s.Revisions),
	}
	if s.RollbackRevision != "" {
		rb := s.RollbackRevision
		out.RollbackRevision = &rb
	}
	if s.AuditID != "" {
		aid := s.AuditID
		out.AuditId = &aid
	}
	if s.Error != "" {
		e := s.Error
		out.Error = &e
	}
	return out
}
