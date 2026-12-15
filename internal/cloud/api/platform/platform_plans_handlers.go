package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/entitlements"
	"github.com/hugo-ai/hugo/internal/httpx"
	platformbifrost "github.com/hugo-ai/hugo/internal/platform/bifrost"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/computers"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	maxPlanDescriptionLen = 500
	maxPlanReasonLen      = 500
	maxPlanTierLen        = 64
	planListBatchLimit    = 500
)

var planCurrencyPattern = regexp.MustCompile(`^[A-Z]{3}$`)

// ListPlatformPlans handles GET /api/v1/platform/plans (operationId listPlatformPlans, CR-033).
// Authorization (`platform_plan:read`) is enforced fail-closed via Casbin.
func (h *Handler) ListPlatformPlans(w http.ResponseWriter, r *http.Request, params gen.ListPlatformPlansParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if _, ok := h.authorizeProtected(w, r, "platform_plan", "read"); !ok {
		return
	}

	if h == nil || h.plans == nil {
		h.logOutcome(r.Context(), "plans_unavailable")
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("plan store unavailable"))
		return
	}

	statusFilter := "all"
	if params.Status != nil && strings.TrimSpace(string(*params.Status)) != "" {
		raw := strings.ToLower(strings.TrimSpace(string(*params.Status)))
		switch raw {
		case "all", "active", "archived":
			statusFilter = raw
		default:
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/query/status",
				Message: fmt.Sprintf("status must be one of all, active, archived (got %q)", *params.Status),
			})
			return
		}
	}

	kindFilter := "all"
	if params.Kind != nil && strings.TrimSpace(string(*params.Kind)) != "" {
		raw := strings.ToLower(strings.TrimSpace(string(*params.Kind)))
		switch raw {
		case "all", "personal", "org":
			kindFilter = raw
		default:
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/query/kind",
				Message: fmt.Sprintf("kind must be one of all, personal, org (got %q)", *params.Kind),
			})
			return
		}
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(r.Context(), "invalid_pagination")
		httpx.FromError(w, r, err)
		return
	}

	allRows, err := listAllPlans(r.Context(), h.plans)
	if err != nil {
		h.logOutcome(r.Context(), "list_platform_plans_error")
		httpx.FromError(w, r, err)
		return
	}

	accountCounts, err := h.lookupPlanAccountCounts(r.Context())
	if err != nil {
		h.logOutcome(r.Context(), "list_platform_plans_counts_error")
		httpx.FromError(w, r, err)
		return
	}

	totalCount := len(allRows)
	activeCount := 0
	archivedCount := 0
	filtered := make([]gen.PlatformPlan, 0, len(allRows))

	for _, row := range allRows {
		item := computerPlanToPlatformPlan(row, accountCounts[row.ID], "")
		if item.Status == gen.PlatformPlanStatusArchived {
			archivedCount++
		} else {
			activeCount++
		}
		if statusFilter != "all" && string(item.Status) != statusFilter {
			continue
		}
		if kindFilter != "all" && string(item.Kind) != kindFilter {
			continue
		}
		filtered = append(filtered, item)
	}

	sortPlatformPlans(filtered)

	startIdx := 0
	if pageParams.Cursor != "" {
		rawCursor, err := httpx.DecodeCursor(pageParams.Cursor)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_pagination")
			httpx.FromError(w, r, err)
			return
		}
		cursorKey, err := parsePlanCursorKey(rawCursor)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_pagination")
			httpx.FromError(w, r, err)
			return
		}
		startIdx = len(filtered)
		for i, item := range filtered {
			if comparePlanKey(planSortKeyOf(item), cursorKey) > 0 {
				startIdx = i
				break
			}
		}
	}
	if startIdx > len(filtered) {
		startIdx = len(filtered)
	}

	limit := pageParams.Limit
	if limit <= 0 {
		limit = httpx.DefaultLimit
	}
	endIdx := startIdx + limit
	nextCursor := ""
	if endIdx < len(filtered) {
		nextCursor = httpx.EncodeCursor(encodePlanCursorKey(planSortKeyOf(filtered[endIdx-1])))
	} else {
		endIdx = len(filtered)
	}
	pageItems := filtered[startIdx:endIdx]

	httpx.WriteNextLink(w, r, nextCursor)

	resp := gen.PlatformPlanListResponse{
		Items:         pageItems,
		TotalCount:    &totalCount,
		ActiveCount:   &activeCount,
		ArchivedCount: &archivedCount,
	}
	if nextCursor != "" {
		resp.NextCursor = &nextCursor
	}

	h.logOutcome(r.Context(), "ok")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// CreatePlatformPlan handles POST /api/v1/platform/plans (operationId createPlatformPlan, CR-033).
// Authorization (`platform_plan:write`) is enforced fail-closed via Casbin.
func (h *Handler) CreatePlatformPlan(w http.ResponseWriter, r *http.Request, _ gen.CreatePlatformPlanParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_plan", "write")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		bodyBytes, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_body")
			writeBodyReadError(w, r, err)
			return
		}

		var req gen.CreatePlatformPlanRequest
		if err := decodeStrictJSON(bodyBytes, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_json")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		now := h.clock.Now().UTC()
		candidate, reason, err := validateCreatePlatformPlanRequest(req, now)
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		if h == nil || h.plans == nil {
			h.logOutcome(r.Context(), "plans_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("plan store unavailable"))
			return
		}
		if h.auditor == nil {
			h.logOutcome(r.Context(), "audit_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
			return
		}

		h.planMutationMu.Lock()
		defer h.planMutationMu.Unlock()

		var created gen.PlatformPlan
		var auditID string
		auditTarget := formatPlanAuditTarget(candidate.Id, reason)

		applyCreate := func(txCtx context.Context, plansRepo ports.PlanRepo[computers.Plan], txAuditor AuditAppender) error {
			if _, getErr := plansRepo.Get(txCtx, candidate.Id); getErr == nil {
				return fmt.Errorf("plan %q already exists: %w", candidate.Id, ports.ErrConflict)
			} else if !errors.Is(getErr, ports.ErrNotFound) {
				return getErr
			}

			var clearedSiblings []computers.Plan
			if candidate.IsDefault {
				siblings, err := listAllPlans(txCtx, plansRepo)
				if err != nil {
					return err
				}
				for _, sib := range siblings {
					if sib.ID == candidate.Id {
						continue
					}
					parsed := computerPlanToPlatformPlan(sib, 0, "")
					if parsed.Kind == candidate.Kind && parsed.IsDefault {
						updatedSib, err := clearPlanDefault(sib, now)
						if err != nil {
							return err
						}
						clearedSiblings = append(clearedSiblings, updatedSib)
					}
				}
			}

			evID, err := h.recordAuditEventWith(txCtx, txAuditor, principal, "platform.plan.create", auditTarget, "allow")
			if err != nil {
				return fmt.Errorf("audit plan create: %w", err)
			}
			auditID = evID

			for _, sib := range clearedSiblings {
				if err := plansRepo.Put(txCtx, sib); err != nil {
					return err
				}
			}

			row, err := platformPlanToComputerPlan(candidate, nil)
			if err != nil {
				return err
			}
			if err := plansRepo.Put(txCtx, row); err != nil {
				return err
			}
			created = computerPlanToPlatformPlan(row, 0, auditID)
			return nil
		}

		if txPlans, ok := h.plans.(planUpdateTxRepo); ok {
			err = txPlans.RunPlanUpdateTx(r.Context(), applyCreate)
		} else {
			err = h.createPlatformPlanWithRollback(r.Context(), principal, candidate, reason, now, &created)
		}
		if err != nil {
			h.logOutcome(r.Context(), "create_platform_plan_error")
			httpx.FromError(w, r, err)
			return
		}
		h.syncPlanCloudInferenceModelsColumn(r.Context(), created.Id, created.Quotas.CloudInferenceModels)

		w.Header().Set("Location", "/api/v1/platform/plans/"+created.Id)
		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusCreated, created)
	})
}

// UpdatePlatformPlan handles PATCH /api/v1/platform/plans/{planId} (operationId updatePlatformPlan, CR-033).
// Authorization (`platform_plan:write`) is enforced fail-closed via Casbin.
func (h *Handler) UpdatePlatformPlan(w http.ResponseWriter, r *http.Request, planId string, _ gen.UpdatePlatformPlanParams) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	principal, ok := h.authorizeProtected(w, r, "platform_plan", "write")
	if !ok {
		return
	}

	h.withIdempotency(w, r, principal, func(w http.ResponseWriter, r *http.Request) {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set("Cache-Control", "no-store")

		id, err := validatePlanID(planId)
		if err != nil {
			h.logOutcome(r.Context(), "validation_failed")
			httpx.FromError(w, r, err)
			return
		}

		bodyBytes, err := readBodyBytes(r)
		if err != nil {
			h.logOutcome(r.Context(), "invalid_body")
			writeBodyReadError(w, r, err)
			return
		}

		var req gen.UpdatePlatformPlanRequest
		if err := decodeStrictJSON(bodyBytes, &req); err != nil {
			h.logOutcome(r.Context(), "invalid_json")
			httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
			return
		}

		if h == nil || h.plans == nil {
			h.logOutcome(r.Context(), "plans_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("plan store unavailable"))
			return
		}
		if h.auditor == nil {
			h.logOutcome(r.Context(), "audit_unavailable")
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("audit log unavailable"))
			return
		}

		h.planMutationMu.Lock()
		defer h.planMutationMu.Unlock()

		now := h.clock.Now().UTC()
		var updated gen.PlatformPlan

		applyUpdate := func(txCtx context.Context, plansRepo ports.PlanRepo[computers.Plan], txAuditor AuditAppender) error {
			existingRow, err := plansRepo.Get(txCtx, id)
			if err != nil {
				return err
			}

			existingMap := decodeEntitlementsMap(existingRow.Entitlements)
			current := computerPlanToPlatformPlan(existingRow, 0, "")

			merged, reason, err := mergeUpdatePlatformPlanRequest(current, req, now)
			if err != nil {
				return err
			}

			var clearedSiblings []computers.Plan
			if merged.IsDefault {
				siblings, err := listAllPlans(txCtx, plansRepo)
				if err != nil {
					return err
				}
				for _, sib := range siblings {
					if sib.ID == merged.Id {
						continue
					}
					parsed := computerPlanToPlatformPlan(sib, 0, "")
					if parsed.Kind == merged.Kind && parsed.IsDefault {
						updatedSib, err := clearPlanDefault(sib, now)
						if err != nil {
							return err
						}
						clearedSiblings = append(clearedSiblings, updatedSib)
					}
				}
			}

			evID, err := h.recordAuditEventWith(txCtx, txAuditor, principal, "platform.plan.update", formatPlanAuditTarget(merged.Id, reason), "allow")
			if err != nil {
				return fmt.Errorf("audit plan update: %w", err)
			}

			for _, sib := range clearedSiblings {
				if err := plansRepo.Put(txCtx, sib); err != nil {
					return err
				}
			}

			nextRow, err := platformPlanToComputerPlan(merged, existingMap)
			if err != nil {
				return err
			}
			if err := plansRepo.Put(txCtx, nextRow); err != nil {
				return err
			}

			updated = computerPlanToPlatformPlan(nextRow, 0, evID)
			return nil
		}

		// Fetch account counts before committing the plan update so a transient
		// count-lookup error fails before mutating state or appending an audit row,
		// keeping Idempotency-Key retries safe and avoiding partial 500 responses.
		accountCounts, countErr := h.lookupPlanAccountCounts(r.Context())
		if countErr != nil {
			h.logOutcome(r.Context(), "update_platform_plan_counts_error")
			httpx.FromError(w, r, countErr)
			return
		}

		if txPlans, ok := h.plans.(planUpdateTxRepo); ok {
			err = txPlans.RunPlanUpdateTx(r.Context(), applyUpdate)
		} else {
			err = h.updatePlatformPlanWithRollback(r.Context(), principal, id, req, now, &updated)
		}
		if err != nil {
			h.logOutcome(r.Context(), "update_platform_plan_error")
			httpx.FromError(w, r, err)
			return
		}
		h.syncPlanCloudInferenceModelsColumn(r.Context(), updated.Id, updated.Quotas.CloudInferenceModels)
		updated.AccountCount = accountCounts[updated.Id]

		h.logOutcome(r.Context(), "ok")
		_ = httpx.WriteJSON(w, http.StatusOK, updated)
	})
}

func (h *Handler) createPlatformPlanWithRollback(
	ctx context.Context,
	principal authzenforcer.Principal,
	candidate gen.PlatformPlan,
	reason string,
	now time.Time,
	out *gen.PlatformPlan,
) error {
	if _, getErr := h.plans.Get(ctx, candidate.Id); getErr == nil {
		return fmt.Errorf("plan %q already exists: %w", candidate.Id, ports.ErrConflict)
	} else if !errors.Is(getErr, ports.ErrNotFound) {
		return getErr
	}

	var priorSiblings []computers.Plan
	var clearedSiblings []computers.Plan
	if candidate.IsDefault {
		siblings, err := listAllPlans(ctx, h.plans)
		if err != nil {
			return err
		}
		for _, sib := range siblings {
			if sib.ID == candidate.Id {
				continue
			}
			parsed := computerPlanToPlatformPlan(sib, 0, "")
			if parsed.Kind == candidate.Kind && parsed.IsDefault {
				updatedSib, err := clearPlanDefault(sib, now)
				if err != nil {
					return err
				}
				priorSiblings = append(priorSiblings, sib)
				clearedSiblings = append(clearedSiblings, updatedSib)
			}
		}
	}

	row, err := platformPlanToComputerPlan(candidate, nil)
	if err != nil {
		return err
	}

	writtenSibs := 0
	rollback := func() {
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = h.plans.Delete(rbCtx, candidate.Id)
		for i := 0; i < writtenSibs; i++ {
			_ = h.plans.Put(rbCtx, priorSiblings[i])
		}
	}

	for _, sib := range clearedSiblings {
		if err := h.plans.Put(ctx, sib); err != nil {
			rollback()
			return err
		}
		writtenSibs++
	}
	if err := h.plans.Put(ctx, row); err != nil {
		rollback()
		return err
	}

	evID, err := h.recordAuditEventWith(ctx, h.auditor, principal, "platform.plan.create", formatPlanAuditTarget(candidate.Id, reason), "allow")
	if err != nil {
		rollback()
		return fmt.Errorf("audit plan create: %w", err)
	}

	*out = computerPlanToPlatformPlan(row, 0, evID)
	return nil
}

func (h *Handler) updatePlatformPlanWithRollback(
	ctx context.Context,
	principal authzenforcer.Principal,
	id string,
	req gen.UpdatePlatformPlanRequest,
	now time.Time,
	out *gen.PlatformPlan,
) error {
	existingRow, err := h.plans.Get(ctx, id)
	if err != nil {
		return err
	}
	existingMap := decodeEntitlementsMap(existingRow.Entitlements)
	current := computerPlanToPlatformPlan(existingRow, 0, "")
	merged, reason, err := mergeUpdatePlatformPlanRequest(current, req, now)
	if err != nil {
		return err
	}

	var priorSiblings []computers.Plan
	var clearedSiblings []computers.Plan
	if merged.IsDefault {
		siblings, err := listAllPlans(ctx, h.plans)
		if err != nil {
			return err
		}
		for _, sib := range siblings {
			if sib.ID == merged.Id {
				continue
			}
			parsed := computerPlanToPlatformPlan(sib, 0, "")
			if parsed.Kind == merged.Kind && parsed.IsDefault {
				updatedSib, err := clearPlanDefault(sib, now)
				if err != nil {
					return err
				}
				priorSiblings = append(priorSiblings, sib)
				clearedSiblings = append(clearedSiblings, updatedSib)
			}
		}
	}

	nextRow, err := platformPlanToComputerPlan(merged, existingMap)
	if err != nil {
		return err
	}

	writtenSibs := 0
	rollback := func() {
		rbCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = h.plans.Put(rbCtx, existingRow)
		for i := 0; i < writtenSibs; i++ {
			_ = h.plans.Put(rbCtx, priorSiblings[i])
		}
	}

	for _, sib := range clearedSiblings {
		if err := h.plans.Put(ctx, sib); err != nil {
			rollback()
			return err
		}
		writtenSibs++
	}
	if err := h.plans.Put(ctx, nextRow); err != nil {
		rollback()
		return err
	}

	evID, err := h.recordAuditEventWith(ctx, h.auditor, principal, "platform.plan.update", formatPlanAuditTarget(merged.Id, reason), "allow")
	if err != nil {
		rollback()
		return fmt.Errorf("audit plan update: %w", err)
	}

	*out = computerPlanToPlatformPlan(nextRow, 0, evID)
	return nil
}

func (h *Handler) recordAuditEventWith(
	ctx context.Context,
	auditor AuditAppender,
	principal authzenforcer.Principal,
	action string,
	target string,
	outcome string,
) (string, error) {
	if auditor == nil {
		return "", errors.New("audit log unavailable")
	}
	actor := actorFromPrincipal(principal)
	if actor == "" {
		return "", errors.New("authenticated actor is required for audit")
	}
	acctID := effectiveAccountID(ctx, principal)

	kind := string(ports.ActionKindAccountSetting)
	tgt := target
	ev := approvals.AuditEvent{
		AccountID: acctID,
		At:        h.clock.Now().UTC(),
		Actor:     actor,
		Action:    action,
		Kind:      &kind,
		Target:    &tgt,
		Outcome:   outcome,
	}
	appended, err := auditor.Append(ports.WithAccount(ctx, acctID), ev)
	if err != nil {
		return "", err
	}
	return appended.ID, nil
}

func (h *Handler) lookupPlanAccountCounts(ctx context.Context) (map[string]int, error) {
	if h == nil || h.planAccountCounts == nil {
		return map[string]int{}, nil
	}
	counts, err := h.planAccountCounts(ctx)
	if err != nil {
		return nil, err
	}
	if counts == nil {
		return map[string]int{}, nil
	}
	return counts, nil
}

func listAllPlans(ctx context.Context, repo ports.PlanRepo[computers.Plan]) ([]computers.Plan, error) {
	var all []computers.Plan
	cursor := ""
	seenCursors := make(map[string]struct{})
	for {
		page, err := repo.List(ctx, ports.ListOpts{
			Cursor: cursor,
			Limit:  planListBatchLimit,
		})
		if err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == "" {
			break
		}
		if _, seen := seenCursors[page.NextCursor]; seen {
			break
		}
		seenCursors[page.NextCursor] = struct{}{}
		cursor = page.NextCursor
	}
	return all, nil
}

func validatePlanReason(raw *string) (string, error) {
	if raw == nil {
		return "", nil
	}
	trimmed := strings.TrimSpace(*raw)
	if len(trimmed) > maxPlanReasonLen {
		return "", &httpx.FieldError{
			Field:   "/reason",
			Message: fmt.Sprintf("reason must be at most %d characters", maxPlanReasonLen),
		}
	}
	return trimmed, nil
}

func formatPlanAuditTarget(planID, reason string) string {
	base := "plan:" + planID
	if reason == "" {
		return base
	}
	sanitized := strings.Join(strings.Fields(reason), " ")
	return base + " | reason: " + sanitized
}

func validateCreatePlatformPlanRequest(req gen.CreatePlatformPlanRequest, now time.Time) (gen.PlatformPlan, string, error) {
	slug, err := validatePlanID(req.Slug)
	if err != nil {
		return gen.PlatformPlan{}, "", &httpx.FieldError{
			Field:   "/slug",
			Message: err.Error(),
		}
	}
	if corestore.IsBlockedPlanID(slug) {
		return gen.PlatformPlan{}, "", &httpx.FieldError{
			Field:   "/slug",
			Message: "plan slug \"blocked\" is reserved for the system-protected blocked plan",
		}
	}

	displayName := strings.TrimSpace(req.DisplayName)
	if displayName == "" || len(displayName) > maxPlanNameLen {
		return gen.PlatformPlan{}, "", &httpx.FieldError{
			Field:   "/display_name",
			Message: "display_name must be 1 to 128 characters",
		}
	}

	var description *string
	if req.Description != nil {
		trimmed := strings.TrimSpace(*req.Description)
		if len(trimmed) > maxPlanDescriptionLen {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/description",
				Message: fmt.Sprintf("description must be at most %d characters", maxPlanDescriptionLen),
			}
		}
		if trimmed != "" {
			description = &trimmed
		}
	}

	reason, err := validatePlanReason(req.Reason)
	if err != nil {
		return gen.PlatformPlan{}, "", err
	}

	kind, err := validatePlanKind(req.Kind)
	if err != nil {
		return gen.PlatformPlan{}, "", err
	}

	tier := slug
	if req.Tier != nil && strings.TrimSpace(*req.Tier) != "" {
		tier = strings.TrimSpace(*req.Tier)
		if len(tier) > maxPlanTierLen {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/tier",
				Message: fmt.Sprintf("tier must be at most %d characters", maxPlanTierLen),
			}
		}
	}

	var priceCents int64
	if req.PriceCents != nil {
		if *req.PriceCents < 0 {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/price_cents",
				Message: "price_cents must be >= 0",
			}
		}
		priceCents = *req.PriceCents
	}

	var priceMonthlyCents int64
	if req.PriceMonthlyCents != nil {
		if *req.PriceMonthlyCents < 0 {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/price_monthly_cents",
				Message: "price_monthly_cents must be >= 0",
			}
		}
		priceMonthlyCents = *req.PriceMonthlyCents
		if req.PriceCents == nil {
			priceCents = priceMonthlyCents
		}
	} else {
		priceMonthlyCents = priceCents
	}

	currency := "USD"
	if req.Currency != nil {
		currency = strings.ToUpper(strings.TrimSpace(*req.Currency))
		if !planCurrencyPattern.MatchString(currency) {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/currency",
				Message: "currency must be a 3-letter ISO-4217 code (e.g. USD)",
			}
		}
	}

	interval := gen.Month
	if req.BillingInterval != nil {
		interval, err = validateBillingInterval(*req.BillingInterval)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
	}
	if req.PriceMonthlyCents == nil && interval == gen.Year && priceCents > 0 {
		priceMonthlyCents = priceCents / 12
	}

	status := gen.PlatformPlanStatusActive
	if req.Status != nil {
		status, err = validatePlanStatus(*req.Status)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
	}

	isDefault := false
	if req.IsDefault != nil {
		isDefault = *req.IsDefault
	}
	if status == gen.PlatformPlanStatusArchived && isDefault {
		return gen.PlatformPlan{}, "", &httpx.FieldError{
			Field:   "/is_default",
			Message: "archived plan cannot be marked as default",
		}
	}

	isPublic := true
	if req.IsPublic != nil {
		isPublic = *req.IsPublic
	}

	quotas, err := validatePlatformPlanQuotas(req.Quotas)
	if err != nil {
		return gen.PlatformPlan{}, "", err
	}

	perMember, err := validatePlatformPlanPerMemberLimits(req.PerMemberLimits, quotas)
	if err != nil {
		return gen.PlatformPlan{}, "", err
	}
	aggTeam, err := validatePlatformPlanAggregateTeamLimits(req.AggregateTeamLimits, quotas)
	if err != nil {
		return gen.PlatformPlan{}, "", err
	}

	ts := now.UTC()
	pmc := priceMonthlyCents
	return gen.PlatformPlan{
		Id:                  slug,
		Slug:                slug,
		DisplayName:         displayName,
		Description:         description,
		Kind:                kind,
		Tier:                tier,
		PriceCents:          priceCents,
		PriceMonthlyCents:   &pmc,
		Currency:            currency,
		BillingInterval:     interval,
		Status:              status,
		IsDefault:           isDefault,
		IsPublic:            isPublic,
		AccountCount:        0,
		Quotas:              quotas,
		PerMemberLimits:     perMember,
		AggregateTeamLimits: aggTeam,
		CreatedAt:           &ts,
		UpdatedAt:           &ts,
	}, reason, nil
}

func mergeUpdatePlatformPlanRequest(current gen.PlatformPlan, req gen.UpdatePlatformPlanRequest, now time.Time) (gen.PlatformPlan, string, error) {
	next := current

	reason, err := validatePlanReason(req.Reason)
	if err != nil {
		return gen.PlatformPlan{}, "", err
	}

	if req.DisplayName != nil {
		displayName := strings.TrimSpace(*req.DisplayName)
		if displayName == "" || len(displayName) > maxPlanNameLen {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/display_name",
				Message: "display_name must be 1 to 128 characters",
			}
		}
		next.DisplayName = displayName
	}

	if req.Description != nil {
		trimmed := strings.TrimSpace(*req.Description)
		if len(trimmed) > maxPlanDescriptionLen {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/description",
				Message: fmt.Sprintf("description must be at most %d characters", maxPlanDescriptionLen),
			}
		}
		if trimmed == "" {
			next.Description = nil
		} else {
			next.Description = &trimmed
		}
	}

	if req.Kind != nil {
		kind, err := validatePlanKind(*req.Kind)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
		next.Kind = kind
	}

	if req.Tier != nil {
		tier := strings.TrimSpace(*req.Tier)
		if tier == "" || len(tier) > maxPlanTierLen {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/tier",
				Message: fmt.Sprintf("tier must be 1 to %d characters", maxPlanTierLen),
			}
		}
		next.Tier = tier
	}

	if req.BillingInterval != nil {
		interval, err := validateBillingInterval(*req.BillingInterval)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
		next.BillingInterval = interval
	}

	if req.PriceCents != nil {
		if *req.PriceCents < 0 {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/price_cents",
				Message: "price_cents must be >= 0",
			}
		}
		next.PriceCents = *req.PriceCents
		if req.PriceMonthlyCents == nil {
			pmc := *req.PriceCents
			if next.BillingInterval == gen.Year && pmc > 0 {
				pmc = pmc / 12
			}
			next.PriceMonthlyCents = &pmc
		}
	}

	if req.PriceMonthlyCents != nil {
		if *req.PriceMonthlyCents < 0 {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/price_monthly_cents",
				Message: "price_monthly_cents must be >= 0",
			}
		}
		pmc := *req.PriceMonthlyCents
		next.PriceMonthlyCents = &pmc
		if req.PriceCents == nil && next.BillingInterval != gen.Year {
			next.PriceCents = pmc
		}
	}

	if req.Currency != nil {
		currency := strings.ToUpper(strings.TrimSpace(*req.Currency))
		if !planCurrencyPattern.MatchString(currency) {
			return gen.PlatformPlan{}, "", &httpx.FieldError{
				Field:   "/currency",
				Message: "currency must be a 3-letter ISO-4217 code (e.g. USD)",
			}
		}
		next.Currency = currency
	}

	if req.Status != nil {
		status, err := validatePlanStatus(*req.Status)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
		next.Status = status
	}

	if req.IsDefault != nil {
		next.IsDefault = *req.IsDefault
	} else if next.Status == gen.PlatformPlanStatusArchived {
		// Archiving a currently default plan automatically clears is_default
		// unless the caller explicitly passed is_default: true (rejected below).
		next.IsDefault = false
	}

	if next.Status == gen.PlatformPlanStatusArchived && next.IsDefault {
		return gen.PlatformPlan{}, "", &httpx.FieldError{
			Field:   "/is_default",
			Message: "archived plan cannot be marked as default",
		}
	}

	if req.IsPublic != nil {
		next.IsPublic = *req.IsPublic
	}

	if req.Quotas != nil {
		quotas, err := validatePlatformPlanQuotas(*req.Quotas)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
		next.Quotas = quotas
	}

	if req.PerMemberLimits != nil {
		pm, err := validatePlatformPlanPerMemberLimits(req.PerMemberLimits, next.Quotas)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
		next.PerMemberLimits = pm
	}
	if req.AggregateTeamLimits != nil {
		at, err := validatePlatformPlanAggregateTeamLimits(req.AggregateTeamLimits, next.Quotas)
		if err != nil {
			return gen.PlatformPlan{}, "", err
		}
		next.AggregateTeamLimits = at
	}

	if corestore.IsBlockedPlanID(next.Id) || (current.SystemProtected != nil && *current.SystemProtected) {
		if next.Status == gen.PlatformPlanStatusArchived {
			return gen.PlatformPlan{}, "", fmt.Errorf("%w: system-protected plan %q cannot be archived", ports.ErrConflict, next.Id)
		}
		protected := true
		next.SystemProtected = &protected
		if corestore.IsBlockedPlanID(next.Id) {
			if next.Quotas.HugoInferenceEnabled || next.Quotas.MaxBots > 0 || next.Quotas.MaxCompanions > 0 ||
				next.Quotas.MaxAlwaysOn > 0 || next.Quotas.ComputerHoursPerMo > 0 ||
				next.Quotas.MaxRoutinesPerBot > 0 || next.Quotas.StorageGb > 0 ||
				len(next.Quotas.AllowedSizes) > 0 || len(next.Quotas.AllowedProviders) > 0 ||
				(next.Quotas.CloudInferenceModels != nil && len(*next.Quotas.CloudInferenceModels) > 0) ||
				next.Quotas.MonthlyTokenLimit > 0 || next.Quotas.MonthlySpendLimitUsd > 0 ||
				next.Quotas.InferenceCreditUsd > 0 {
				return gen.PlatformPlan{}, "", &httpx.FieldError{
					Field:   "/quotas",
					Message: "system-protected blocked plan must keep compute, bot, companion, routine, storage, size, provider, and inference quotas disabled",
				}
			}
			if next.IsPublic || next.IsDefault {
				return gen.PlatformPlan{}, "", &httpx.FieldError{
					Field:   "/is_public",
					Message: "system-protected blocked plan cannot be marked public or legacy default",
				}
			}
		}
	}

	ts := now.UTC()
	if next.CreatedAt == nil {
		next.CreatedAt = &ts
	}
	next.UpdatedAt = &ts
	return next, reason, nil
}

func validatePlanKind(raw gen.PlatformPlanKind) (gen.PlatformPlanKind, error) {
	k := gen.PlatformPlanKind(strings.ToLower(strings.TrimSpace(string(raw))))
	switch k {
	case gen.PlatformPlanKindPersonal, gen.PlatformPlanKindOrg:
		return k, nil
	default:
		return "", &httpx.FieldError{
			Field:   "/kind",
			Message: fmt.Sprintf("kind must be personal or org (got %q)", raw),
		}
	}
}

func validateBillingInterval(raw gen.PlatformPlanBillingInterval) (gen.PlatformPlanBillingInterval, error) {
	iv := gen.PlatformPlanBillingInterval(strings.ToLower(strings.TrimSpace(string(raw))))
	switch iv {
	case gen.Month, gen.Year, gen.Custom:
		return iv, nil
	default:
		return "", &httpx.FieldError{
			Field:   "/billing_interval",
			Message: fmt.Sprintf("billing_interval must be month, year, or custom (got %q)", raw),
		}
	}
}

func validatePlanStatus(raw gen.PlatformPlanStatus) (gen.PlatformPlanStatus, error) {
	st := gen.PlatformPlanStatus(strings.ToLower(strings.TrimSpace(string(raw))))
	switch st {
	case gen.PlatformPlanStatusActive, gen.PlatformPlanStatusArchived:
		return st, nil
	default:
		return "", &httpx.FieldError{
			Field:   "/status",
			Message: fmt.Sprintf("status must be active or archived (got %q)", raw),
		}
	}
}

func validatePlatformPlanQuotas(q gen.PlatformPlanQuotas) (gen.PlatformPlanQuotas, error) {
	if q.MaxBots < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/max_bots", Message: "max_bots must be >= 0"}
	}
	if q.MaxSeats < 1 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/max_seats", Message: "max_seats must be >= 1"}
	}
	if q.MaxCompanions < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/max_companions", Message: "max_companions must be >= 0"}
	}
	if q.MaxAlwaysOn < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/max_always_on", Message: "max_always_on must be >= 0"}
	}
	if q.MaxAlwaysOn > q.MaxCompanions {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/max_always_on", Message: "max_always_on cannot exceed max_companions"}
	}
	if q.ComputerHoursPerMo < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/computer_hours_per_mo", Message: "computer_hours_per_mo must be >= 0"}
	}
	if q.MaxRoutinesPerBot < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/max_routines_per_bot", Message: "max_routines_per_bot must be >= 0"}
	}
	if q.MonthlyTokenLimit < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/monthly_token_limit", Message: "monthly_token_limit must be >= 0"}
	}
	if math.IsNaN(q.MonthlySpendLimitUsd) || math.IsInf(q.MonthlySpendLimitUsd, 0) || q.MonthlySpendLimitUsd < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/monthly_spend_limit_usd", Message: "monthly_spend_limit_usd must be a finite number >= 0"}
	}
	if math.IsNaN(q.InferenceCreditUsd) || math.IsInf(q.InferenceCreditUsd, 0) || q.InferenceCreditUsd < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/inference_credit_usd", Message: "inference_credit_usd must be a finite number >= 0"}
	}
	if q.StorageGb < 0 {
		return gen.PlatformPlanQuotas{}, &httpx.FieldError{Field: "/quotas/storage_gb", Message: "storage_gb must be >= 0"}
	}

	sizes := make([]gen.PlatformPlanQuotasAllowedSizes, 0, len(q.AllowedSizes))
	seenSize := make(map[gen.PlatformPlanQuotasAllowedSizes]struct{}, len(q.AllowedSizes))
	for _, s := range q.AllowedSizes {
		norm := gen.PlatformPlanQuotasAllowedSizes(strings.ToLower(strings.TrimSpace(string(s))))
		switch norm {
		case gen.Small, gen.Standard, gen.Large:
			if _, ok := seenSize[norm]; !ok {
				seenSize[norm] = struct{}{}
				sizes = append(sizes, norm)
			}
		default:
			return gen.PlatformPlanQuotas{}, &httpx.FieldError{
				Field:   "/quotas/allowed_sizes",
				Message: fmt.Sprintf("allowed_sizes entries must be small, standard, or large (got %q)", s),
			}
		}
	}

	providers := make([]gen.PlatformPlanQuotasAllowedProviders, 0, len(q.AllowedProviders))
	seenProv := make(map[gen.PlatformPlanQuotasAllowedProviders]struct{}, len(q.AllowedProviders))
	for _, p := range q.AllowedProviders {
		norm := gen.PlatformPlanQuotasAllowedProviders(strings.ToLower(strings.TrimSpace(string(p))))
		switch norm {
		case gen.PlatformPlanQuotasAllowedProvidersDocker,
			gen.PlatformPlanQuotasAllowedProvidersE2b,
			gen.PlatformPlanQuotasAllowedProvidersFly:
			if _, ok := seenProv[norm]; !ok {
				seenProv[norm] = struct{}{}
				providers = append(providers, norm)
			}
		default:
			return gen.PlatformPlanQuotas{}, &httpx.FieldError{
				Field:   "/quotas/allowed_providers",
				Message: fmt.Sprintf("allowed_providers entries must be docker, e2b, or fly (got %q)", p),
			}
		}
	}

	q.AllowedSizes = sizes
	q.AllowedProviders = providers

	if q.CloudInferenceModels != nil {
		models, err := platformbifrost.ValidateEnabledModels(*q.CloudInferenceModels)
		if err != nil {
			return gen.PlatformPlanQuotas{}, &httpx.FieldError{
				Field:   "/quotas/cloud_inference_models",
				Message: err.Error(),
			}
		}
		q.CloudInferenceModels = &models
	}
	return q, nil
}

func (h *Handler) syncPlanCloudInferenceModelsColumn(ctx context.Context, planID string, models *[]string) {
	if h == nil || h.db == nil || strings.TrimSpace(planID) == "" {
		return
	}
	if models == nil {
		_ = h.db.WithContext(ctx).
			Exec("UPDATE plans SET cloud_inference_models = NULL WHERE id = ?", planID).Error
		return
	}
	list := *models
	if list == nil {
		list = []string{}
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return
	}
	_ = h.db.WithContext(ctx).
		Exec("UPDATE plans SET cloud_inference_models = ? WHERE id = ?", string(raw), planID).Error
}

func clearPlanDefault(row computers.Plan, now time.Time) (computers.Plan, error) {
	ent := decodeEntitlementsMap(row.Entitlements)
	ent["is_default"] = false
	ent["updated_at"] = now.UTC().Format(time.RFC3339)
	raw, err := json.Marshal(ent)
	if err != nil {
		return computers.Plan{}, err
	}
	return computers.Plan{
		ID:           row.ID,
		Name:         row.Name,
		Entitlements: raw,
	}, nil
}

func platformPlanToComputerPlan(p gen.PlatformPlan, existing map[string]any) (computers.Plan, error) {
	ent := make(map[string]any, len(existing)+24)
	for k, v := range existing {
		ent[k] = v
	}

	if p.Description != nil && strings.TrimSpace(*p.Description) != "" {
		ent["description"] = strings.TrimSpace(*p.Description)
	} else {
		delete(ent, "description")
	}
	ent["kind"] = string(p.Kind)
	ent["tier"] = p.Tier
	ent["price_cents"] = p.PriceCents
	if p.PriceMonthlyCents != nil {
		ent["price_monthly_cents"] = *p.PriceMonthlyCents
	} else {
		ent["price_monthly_cents"] = p.PriceCents
	}
	ent["currency"] = p.Currency
	ent["billing_interval"] = string(p.BillingInterval)
	ent["status"] = string(p.Status)
	ent["is_default"] = p.IsDefault
	ent["is_public"] = p.IsPublic
	if p.SystemProtected != nil && *p.SystemProtected {
		ent["system_protected"] = true
	} else if corestore.IsBlockedPlanID(p.Id) {
		ent["system_protected"] = true
	}

	if p.PerMemberLimits != nil {
		ent["per_member_limits"] = *p.PerMemberLimits
	}
	if p.AggregateTeamLimits != nil {
		ent["aggregate_team_limits"] = *p.AggregateTeamLimits
	}

	// Preserve exact keys read by internal/cloud/entitlements.parsePlanEntitlements.
	ent["max_bots"] = p.Quotas.MaxBots
	ent["max_seats"] = p.Quotas.MaxSeats
	ent["max_companions"] = p.Quotas.MaxCompanions
	ent["max_always_on"] = p.Quotas.MaxAlwaysOn
	ent["computer_hours_per_mo"] = p.Quotas.ComputerHoursPerMo
	ent["max_routines_per_bot"] = p.Quotas.MaxRoutinesPerBot
	ent["monthly_token_limit"] = p.Quotas.MonthlyTokenLimit
	ent["monthly_spend_limit_usd"] = p.Quotas.MonthlySpendLimitUsd
	ent["inference_credit_usd"] = p.Quotas.InferenceCreditUsd
	ent["storage_gb"] = p.Quotas.StorageGb
	ent["hugo_inference_enabled"] = p.Quotas.HugoInferenceEnabled
	if p.Quotas.CloudInferenceModels != nil {
		modelsCopy := append([]string(nil), (*p.Quotas.CloudInferenceModels)...)
		if modelsCopy == nil {
			modelsCopy = []string{}
		}
		ent["cloud_inference_models"] = modelsCopy
	}

	sizes := make([]string, 0, len(p.Quotas.AllowedSizes))
	for _, s := range p.Quotas.AllowedSizes {
		sizes = append(sizes, string(s))
	}
	ent["allowed_sizes"] = sizes

	providers := make([]string, 0, len(p.Quotas.AllowedProviders))
	for _, pr := range p.Quotas.AllowedProviders {
		providers = append(providers, string(pr))
	}
	ent["allowed_providers"] = providers

	if p.CreatedAt != nil && !p.CreatedAt.IsZero() {
		ent["created_at"] = p.CreatedAt.UTC().Format(time.RFC3339)
	}
	if p.UpdatedAt != nil && !p.UpdatedAt.IsZero() {
		ent["updated_at"] = p.UpdatedAt.UTC().Format(time.RFC3339)
	}

	raw, err := json.Marshal(ent)
	if err != nil {
		return computers.Plan{}, err
	}
	return computers.Plan{
		ID:           p.Id,
		Name:         p.DisplayName,
		Entitlements: raw,
	}, nil
}

func computerPlanToPlatformPlan(row computers.Plan, accountCount int, auditID string) gen.PlatformPlan {
	ent := decodeEntitlementsMap(row.Entitlements)

	displayName := strings.TrimSpace(row.Name)
	if displayName == "" {
		displayName = titleCaseSlug(row.ID)
	}

	var description *string
	if s := strings.TrimSpace(entString(ent, "description", "")); s != "" {
		description = &s
	}

	defaultKind := gen.PlatformPlanKindPersonal
	if row.ID == "team" || row.ID == "enterprise" {
		defaultKind = gen.PlatformPlanKindOrg
	}
	kind := defaultKind
	switch strings.ToLower(strings.TrimSpace(entString(ent, "kind", ""))) {
	case string(gen.PlatformPlanKindOrg):
		kind = gen.PlatformPlanKindOrg
	case string(gen.PlatformPlanKindPersonal):
		kind = gen.PlatformPlanKindPersonal
	}

	tier := strings.TrimSpace(entString(ent, "tier", row.ID))
	if tier == "" {
		tier = row.ID
	}

	priceCents := entInt64(ent, "price_cents", 0)
	if priceCents < 0 {
		priceCents = 0
	}

	currency := strings.ToUpper(strings.TrimSpace(entString(ent, "currency", "USD")))
	if !planCurrencyPattern.MatchString(currency) {
		currency = "USD"
	}

	interval := gen.Month
	switch strings.ToLower(strings.TrimSpace(entString(ent, "billing_interval", "month"))) {
	case string(gen.Year):
		interval = gen.Year
	case string(gen.Custom):
		interval = gen.Custom
	default:
		interval = gen.Month
	}

	status := gen.PlatformPlanStatusActive
	if strings.EqualFold(strings.TrimSpace(entString(ent, "status", "active")), string(gen.PlatformPlanStatusArchived)) {
		status = gen.PlatformPlanStatusArchived
	}

	isDefault := entBool(ent, "is_default", false)
	if status == gen.PlatformPlanStatusArchived {
		isDefault = false
	}
	isPublic := entBool(ent, "is_public", true)

	inferenceCredit := entFloat(ent, "inference_credit_usd", 0)
	monthlySpend := entFloat(ent, "monthly_spend_limit_usd", inferenceCredit)
	maxSeats := entInt(ent, "max_seats", 1)
	if maxSeats < 1 {
		maxSeats = 1
	}

	sizesRaw := entStringSlice(ent, "allowed_sizes")
	sizes := make([]gen.PlatformPlanQuotasAllowedSizes, 0, len(sizesRaw))
	for _, s := range sizesRaw {
		switch gen.PlatformPlanQuotasAllowedSizes(strings.ToLower(strings.TrimSpace(s))) {
		case gen.Small:
			sizes = append(sizes, gen.Small)
		case gen.Standard:
			sizes = append(sizes, gen.Standard)
		case gen.Large:
			sizes = append(sizes, gen.Large)
		}
	}

	providersRaw := entStringSlice(ent, "allowed_providers")
	providers := make([]gen.PlatformPlanQuotasAllowedProviders, 0, len(providersRaw))
	for _, pr := range providersRaw {
		switch gen.PlatformPlanQuotasAllowedProviders(strings.ToLower(strings.TrimSpace(pr))) {
		case gen.PlatformPlanQuotasAllowedProvidersDocker:
			providers = append(providers, gen.PlatformPlanQuotasAllowedProvidersDocker)
		case gen.PlatformPlanQuotasAllowedProvidersE2b:
			providers = append(providers, gen.PlatformPlanQuotasAllowedProvidersE2b)
		case gen.PlatformPlanQuotasAllowedProvidersFly:
			providers = append(providers, gen.PlatformPlanQuotasAllowedProvidersFly)
		}
	}

	var createdAt *time.Time
	if raw := strings.TrimSpace(entString(ent, "created_at", "")); raw != "" {
		if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			u := ts.UTC()
			createdAt = &u
		}
	}
	var updatedAt *time.Time
	if raw := strings.TrimSpace(entString(ent, "updated_at", "")); raw != "" {
		if ts, err := time.Parse(time.RFC3339, raw); err == nil {
			u := ts.UTC()
			updatedAt = &u
		}
	}

	priceMonthlyCents := entInt64(ent, "price_monthly_cents", -1)
	if priceMonthlyCents < 0 {
		if interval == gen.Year && priceCents > 0 {
			priceMonthlyCents = priceCents / 12
		} else {
			priceMonthlyCents = priceCents
		}
	}

	quotasVal := gen.PlatformPlanQuotas{
		MaxBots:              maxInt(0, entInt(ent, "max_bots", 0)),
		MaxSeats:             maxSeats,
		MaxCompanions:        maxInt(0, entInt(ent, "max_companions", 0)),
		MaxAlwaysOn:          maxInt(0, entInt(ent, "max_always_on", 0)),
		ComputerHoursPerMo:   maxInt(0, entInt(ent, "computer_hours_per_mo", 0)),
		MaxRoutinesPerBot:    maxInt(0, entInt(ent, "max_routines_per_bot", entitlements.DefaultMaxRoutinesPerBot)),
		MonthlyTokenLimit:    maxInt64(0, entInt64(ent, "monthly_token_limit", 0)),
		MonthlySpendLimitUsd: math.Max(0, monthlySpend),
		InferenceCreditUsd:   math.Max(0, inferenceCredit),
		StorageGb:            maxInt(0, entInt(ent, "storage_gb", 0)),
		AllowedSizes:         sizes,
		AllowedProviders:     providers,
		HugoInferenceEnabled: entBool(ent, "hugo_inference_enabled", true),
		CloudInferenceModels: planCloudModelsPtr(ent),
	}
	pmParsed, atParsed := entitlements.ParsePlanLimitsCR035(row.Entitlements, entitlements.Entitlements{
		MaxBots:            quotasVal.MaxBots,
		MaxCompanions:      quotasVal.MaxCompanions,
		MaxAlwaysOn:        quotasVal.MaxAlwaysOn,
		ComputerHoursPerMo: quotasVal.ComputerHoursPerMo,
		MaxRoutinesPerBot:  quotasVal.MaxRoutinesPerBot,
		InferenceCreditUSD: quotasVal.InferenceCreditUsd,
	})
	pmOut := gen.PerMemberLimits{
		Enabled:                pmParsed.Enabled,
		MonthlyTokensLimit:     pmParsed.MonthlyTokensLimit,
		MaxBotsPerMember:       pmParsed.MaxBotsPerMember,
		MaxCompanionsPerMember: pmParsed.MaxCompanionsPerMember,
		MonthlyRunsLimit:       pmParsed.MonthlyRunsLimit,
		MonthlySpendCentsLimit: pmParsed.MonthlySpendCentsLimit,
	}
	atOut := gen.AggregateTeamLimits{
		Enabled:                atParsed.Enabled,
		MonthlyTokensLimit:     atParsed.MonthlyTokensLimit,
		MaxSeats:               atParsed.MaxSeats,
		MaxBots:                atParsed.MaxBots,
		MaxCompanions:          atParsed.MaxCompanions,
		MaxConcurrentRuns:      atParsed.MaxConcurrentRuns,
		MonthlySpendCentsLimit: atParsed.MonthlySpendCentsLimit,
	}

	sysProtected := corestore.IsBlockedPlanID(row.ID) || entBool(ent, "system_protected", false)
	out := gen.PlatformPlan{
		Id:                  row.ID,
		Slug:                row.ID,
		DisplayName:         displayName,
		Description:         description,
		Kind:                kind,
		Tier:                tier,
		PriceCents:          priceCents,
		PriceMonthlyCents:   &priceMonthlyCents,
		Currency:            currency,
		BillingInterval:     interval,
		Status:              status,
		IsDefault:           isDefault,
		IsPublic:            isPublic,
		SystemProtected:     &sysProtected,
		AccountCount:        accountCount,
		Quotas:              quotasVal,
		PerMemberLimits:     &pmOut,
		AggregateTeamLimits: &atOut,
		CreatedAt:           createdAt,
		UpdatedAt:           updatedAt,
	}
	if strings.TrimSpace(auditID) != "" {
		idCopy := strings.TrimSpace(auditID)
		out.AuditId = &idCopy
	}
	return out
}

func planCloudModelsPtr(ent map[string]any) *[]string {
	if _, hasKey := ent["cloud_inference_models"]; !hasKey {
		return nil
	}
	models := entStringSlice(ent, "cloud_inference_models")
	if models == nil {
		models = []string{}
	}
	return &models
}

type planSortKey struct {
	archivedRank int // 0 = active, 1 = archived
	priceCents   int64
	defaultRank  int // 0 = default, 1 = non-default
	id           string
}

func planSortKeyOf(p gen.PlatformPlan) planSortKey {
	archRank := 0
	if p.Status == gen.PlatformPlanStatusArchived {
		archRank = 1
	}
	defRank := 1
	if p.IsDefault {
		defRank = 0
	}
	return planSortKey{
		archivedRank: archRank,
		priceCents:   p.PriceCents,
		defaultRank:  defRank,
		id:           p.Id,
	}
}

func comparePlanKey(a, b planSortKey) int {
	if a.archivedRank != b.archivedRank {
		if a.archivedRank < b.archivedRank {
			return -1
		}
		return 1
	}
	if a.priceCents != b.priceCents {
		if a.priceCents < b.priceCents {
			return -1
		}
		return 1
	}
	if a.defaultRank != b.defaultRank {
		if a.defaultRank < b.defaultRank {
			return -1
		}
		return 1
	}
	return strings.Compare(a.id, b.id)
}

func encodePlanCursorKey(k planSortKey) string {
	return fmt.Sprintf("%d|%d|%d|%s", k.archivedRank, k.priceCents, k.defaultRank, k.id)
}

func parsePlanCursorKey(raw string) (planSortKey, error) {
	parts := strings.SplitN(raw, "|", 4)
	if len(parts) != 4 || strings.TrimSpace(parts[3]) == "" {
		return planSortKey{}, httpx.ErrInvalidCursor
	}
	archRank, err := strconv.Atoi(parts[0])
	if err != nil || (archRank != 0 && archRank != 1) {
		return planSortKey{}, httpx.ErrInvalidCursor
	}
	priceCents, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || priceCents < 0 {
		return planSortKey{}, httpx.ErrInvalidCursor
	}
	defRank, err := strconv.Atoi(parts[2])
	if err != nil || (defRank != 0 && defRank != 1) {
		return planSortKey{}, httpx.ErrInvalidCursor
	}
	return planSortKey{
		archivedRank: archRank,
		priceCents:   priceCents,
		defaultRank:  defRank,
		id:           parts[3],
	}, nil
}

func sortPlatformPlans(plans []gen.PlatformPlan) {
	sort.Slice(plans, func(i, j int) bool {
		return comparePlanKey(planSortKeyOf(plans[i]), planSortKeyOf(plans[j])) < 0
	})
}

func decodeEntitlementsMap(raw computers.JSON) map[string]any {
	out := make(map[string]any)
	if len(raw) == 0 {
		return out
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	_ = dec.Decode(&out)
	return out
}

func entString(m map[string]any, key, fallback string) string {
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fallback
}

func entBool(m map[string]any, key string, fallback bool) bool {
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return fallback
}

func entInt(m map[string]any, key string, fallback int) int {
	return int(entInt64(m, key, int64(fallback)))
}

func entInt64(m map[string]any, key string, fallback int64) int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	switch n := v.(type) {
	case float64:
		return int64(n)
	case int:
		return int64(n)
	case int64:
		return n
	case json.Number:
		if parsed, err := n.Int64(); err == nil {
			return parsed
		}
	case string:
		if parsed, err := strconv.ParseInt(strings.TrimSpace(n), 10, 64); err == nil {
			return parsed
		}
	}
	return fallback
}

func entFloat(m map[string]any, key string, fallback float64) float64 {
	v, ok := m[key]
	if !ok || v == nil {
		return fallback
	}
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		if parsed, err := n.Float64(); err == nil {
			return parsed
		}
	case string:
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(n), 64); err == nil {
			return parsed
		}
	}
	return fallback
}

func entStringSlice(m map[string]any, key string) []string {
	v, ok := m[key]
	if !ok || v == nil {
		return nil
	}
	switch arr := v.(type) {
	case []string:
		return arr
	case []any:
		out := make([]string, 0, len(arr))
		for _, item := range arr {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func titleCaseSlug(slug string) string {
	parts := strings.FieldsFunc(strings.TrimSpace(slug), func(r rune) bool {
		return r == '-' || r == '_'
	})
	for i, p := range parts {
		if len(p) > 0 {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	if len(parts) == 0 {
		return slug
	}
	return strings.Join(parts, " ")
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func validatePlatformPlanPerMemberLimits(in *gen.PerMemberLimits, q gen.PlatformPlanQuotas) (*gen.PerMemberLimits, error) {
	if in == nil {
		out := gen.PerMemberLimits{
			Enabled:                false,
			MonthlyTokensLimit:     0,
			MaxBotsPerMember:       q.MaxBots,
			MaxCompanionsPerMember: q.MaxCompanions,
			MonthlyRunsLimit:       0,
			MonthlySpendCentsLimit: 0,
		}
		return &out, nil
	}
	if in.MonthlyTokensLimit < 0 || in.MaxBotsPerMember < 0 || in.MaxCompanionsPerMember < 0 || in.MonthlyRunsLimit < 0 || in.MonthlySpendCentsLimit < 0 {
		return nil, &httpx.FieldError{
			Field:   "/per_member_limits",
			Message: "per_member_limits caps must be >= 0",
		}
	}
	cp := *in
	return &cp, nil
}

func validatePlatformPlanAggregateTeamLimits(in *gen.AggregateTeamLimits, q gen.PlatformPlanQuotas) (*gen.AggregateTeamLimits, error) {
	if in == nil {
		out := gen.AggregateTeamLimits{
			Enabled:                true,
			MonthlyTokensLimit:     q.MonthlyTokenLimit,
			MaxSeats:               q.MaxSeats,
			MaxBots:                q.MaxBots,
			MaxCompanions:          q.MaxCompanions,
			MaxConcurrentRuns:      q.MaxAlwaysOn,
			MonthlySpendCentsLimit: int64(math.Round(q.MonthlySpendLimitUsd * 100)),
		}
		return &out, nil
	}
	if in.MonthlyTokensLimit < 0 || in.MaxSeats < 0 || in.MaxBots < 0 || in.MaxCompanions < 0 || in.MaxConcurrentRuns < 0 || in.MonthlySpendCentsLimit < 0 {
		return nil, &httpx.FieldError{
			Field:   "/aggregate_team_limits",
			Message: "aggregate_team_limits caps must be >= 0",
		}
	}
	cp := *in
	return &cp, nil
}
