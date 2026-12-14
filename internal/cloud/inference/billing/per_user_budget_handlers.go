package billing

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	openapi_types "github.com/oapi-codegen/runtime/types"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// GetPerUserBudget handles `GET /api/v1/billing/per-user-budget` (`billing:read`, CR-035).
func (h *Handler) GetPerUserBudget(w http.ResponseWriter, r *http.Request) {
	ctx, principal, ok := h.authorize(w, r, "getPerUserBudget")
	if !ok {
		return
	}

	pubStore := h.perUserBudgets()
	if pubStore == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("per-user budget store unavailable"))
		return
	}

	period, cfg, members, err := pubStore.MemberStatuses(ctx, principal.AccountID, h.clock.Now().UTC())
	if err != nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "per_user_budget_get_error")
		httpx.FromError(w, r, err)
		return
	}

	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "per_user_budget_get_ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, perUserBudgetToGen(principal.AccountID, period, cfg, members))
}

// PutPerUserBudget handles `PUT /api/v1/billing/per-user-budget` (`billing:admin`, CR-035).
func (h *Handler) PutPerUserBudget(w http.ResponseWriter, r *http.Request, params gen.PutPerUserBudgetParams) {
	ctx, principal, ok := h.authorize(w, r, "putPerUserBudget")
	if !ok {
		return
	}

	req := withIdempotencyHeader(r, ctx, params.IdempotencyKey)
	h.withIdempotency(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.handlePutPerUserBudget(w, r, principal)
	})).ServeHTTP(w, req)
}

func (h *Handler) handlePutPerUserBudget(w http.ResponseWriter, r *http.Request, principal enforcer.Principal) {
	ctx := r.Context()

	rawBody, err := readBoundedBody(r.Body, maxBillingBodyBytes)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	var reqBody gen.PutPerUserBudgetRequest
	if err := json.Unmarshal(rawBody, &reqBody); err != nil {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/", Message: "request body must be valid JSON"})
		return
	}

	if reqBody.SoftBudgetCents < 0 || reqBody.SoftBudgetCents > meter.MaxPerUserBudgetCents {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/soft_budget_cents", Message: fmt.Sprintf("soft_budget_cents must be between 0 and %d", meter.MaxPerUserBudgetCents)})
		return
	}
	if reqBody.HardBudgetCents < 0 || reqBody.HardBudgetCents > meter.MaxPerUserBudgetCents {
		httpx.FromError(w, r, &httpx.FieldError{Field: "/hard_budget_cents", Message: fmt.Sprintf("hard_budget_cents must be between 0 and %d", meter.MaxPerUserBudgetCents)})
		return
	}
	if reqBody.SoftBudgetCents > 0 && reqBody.HardBudgetCents > 0 && reqBody.SoftBudgetCents > reqBody.HardBudgetCents {
		httpx.FromError(w, r, &httpx.FieldError{
			Field:   "/soft_budget_cents",
			Message: "soft_budget_cents must be <= hard_budget_cents",
		})
		return
	}

	var baseVer *int64
	if reqBody.BaseVersion != nil {
		if *reqBody.BaseVersion < 0 {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/base_version", Message: "base_version must be >= 0"})
			return
		}
		v := int64(*reqBody.BaseVersion)
		baseVer = &v
	}

	pubStore := h.perUserBudgets()
	if pubStore == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("per-user budget store unavailable"))
		return
	}

	updatedBy := budgetUpdatedByID(principal)
	_, err = pubStore.PutConfig(ctx, principal.AccountID, meter.PerUserBudgetConfig{
		Enabled:         reqBody.Enabled,
		SoftBudgetCents: reqBody.SoftBudgetCents,
		HardBudgetCents: reqBody.HardBudgetCents,
	}, baseVer, updatedBy)
	if err != nil {
		if errors.Is(err, ports.ErrConflict) {
			h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "per_user_budget_version_conflict")
		}
		httpx.FromError(w, r, err)
		return
	}

	now := h.clock.Now().UTC()
	// Immediately alert any member already over the newly saved soft budget threshold.
	pubStore.EvaluateAllMembersSoftAlerts(ctx, principal.AccountID, now)

	period, cfg, members, err := pubStore.MemberStatuses(ctx, principal.AccountID, now)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "per_user_budget_put_ok")
	w.Header().Set("Cache-Control", "no-store")
	_ = httpx.WriteJSON(w, http.StatusOK, perUserBudgetToGen(principal.AccountID, period, cfg, members))
}

func (h *Handler) perUserBudgets() *meter.PerUserBudgetStore {
	if h == nil {
		return nil
	}
	if h.meter != nil && h.meter.PerUserBudgets() != nil {
		return h.meter.PerUserBudgets()
	}
	if h.store != nil {
		return meter.NewPerUserBudgetStore(h.store, h.clock, h.mail, h.logger)
	}
	return nil
}

func perUserBudgetToGen(
	accountID, period string,
	cfg meter.PerUserBudgetConfig,
	members []meter.PerUserBudgetMember,
) gen.PerUserBudgetResponse {
	gCfg := gen.PerUserBudgetConfig{
		Enabled:         cfg.Enabled,
		SoftBudgetCents: cfg.SoftBudgetCents,
		HardBudgetCents: cfg.HardBudgetCents,
		Version:         int(cfg.Version),
		UpdatedAt:       cfg.UpdatedAt,
	}
	if cfg.UpdatedBy != "" {
		ub := cfg.UpdatedBy
		gCfg.UpdatedBy = &ub
	}

	items := make([]gen.PerUserBudgetMemberStatus, 0, len(members))
	for _, m := range members {
		st := gen.PerUserBudgetMemberStatusStatusOk
		switch m.Status {
		case "hard_stopped":
			st = gen.PerUserBudgetMemberStatusStatusHardStopped
		case "soft_alert_sent":
			st = gen.PerUserBudgetMemberStatusStatusSoftAlertSent
		}
		items = append(items, gen.PerUserBudgetMemberStatus{
			UserId:          m.UserID,
			Email:           openapi_types.Email(m.Email),
			DisplayName:     m.DisplayName,
			Role:            m.Role,
			SpendMicros:     m.SpendMicros,
			SpendCents:      m.SpendCents,
			SoftPct:         m.SoftPct,
			HardPct:         m.HardPct,
			Status:          st,
			SoftAlertSentAt: m.SoftAlertSentAt,
		})
	}

	return gen.PerUserBudgetResponse{
		AccountId: accountID,
		Period:    period,
		Config:    gCfg,
		Members:   items,
	}
}
