package modelprofiles

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/inference/selector"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// GetAccountModelPolicy serves GET /api/v1/model-policy.
func (h *Handler) GetAccountModelPolicy(w http.ResponseWriter, r *http.Request) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelPolicy, authzActRead, "getAccountModelPolicy")
	if !ok {
		return
	}
	if h.policies == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("account model policy repository unavailable"))
		return
	}

	all, err := h.listAllPolicies(ctx)
	if err != nil {
		h.writeError(w, ctx, principal, "", "", "getAccountModelPolicy", err)
		return
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })

	items := make([]gen.AccountModelPolicy, 0, len(all))
	var defaultPolicy *gen.AccountModelPolicy
	for _, p := range all {
		gp := policyToGen(p)
		items = append(items, gp)
		if p.BotID == "" && strings.TrimSpace(p.RoleName) == "" {
			cp := gp
			defaultPolicy = &cp
		}
	}

	h.logOutcome(ctx, principal.AccountID, "", "", "getAccountModelPolicy", "ok")
	h.writeJSON(w, http.StatusOK, gen.AccountModelPolicyBundle{
		DefaultPolicy: defaultPolicy,
		Items:         items,
	})
}

// PutAccountModelPolicy serves PUT /api/v1/model-policy.
func (h *Handler) PutAccountModelPolicy(w http.ResponseWriter, r *http.Request, _ gen.PutAccountModelPolicyParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelPolicy, authzActAdmin, "putAccountModelPolicy")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "putAccountModelPolicy") {
		return
	}
	if h.policies == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("account model policy repository unavailable"))
		return
	}

	var req gen.PutAccountModelPolicyRequest
	if !decodeJSONBody(w, r, maxSmallBodyBytes, &req) {
		return
	}

	lockMode := modelselect.LockMode(strings.TrimSpace(string(req.LockMode)))
	if !lockMode.Valid() {
		h.writeValidation(w, ctx, "/lock_mode", "lock_mode must be one of unrestricted, curated, profile_locked, cloud_auto_only")
		return
	}

	botID := derefString(req.BotId)
	if botID != "" {
		if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "putAccountModelPolicy"); !ok {
			return
		}
	}

	roleName := strings.ToLower(derefString(req.RoleName))
	lockedProfileID := derefString(req.LockedProfileId)
	if lockedProfileID != "" {
		if lockMode == modelselect.LockModeCloudAutoOnly {
			h.writeValidation(w, ctx, "/locked_profile_id", "locked_profile_id cannot be set when lock_mode is cloud_auto_only")
			return
		}
		if h.profiles == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model profiles repository unavailable"))
			return
		}
		prof, err := h.profiles.Get(ctx, lockedProfileID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.writeNotFound(w, ctx, principal, authzObjModelProfile, authzActRead, "putAccountModelPolicy")
				return
			}
			h.writeError(w, ctx, principal, botID, "", "putAccountModelPolicy", err)
			return
		}
		if prof.DeletedAt != nil || (prof.AccountID != "" && prof.AccountID != principal.AccountID) {
			h.writeNotFound(w, ctx, principal, authzObjModelProfile, authzActRead, "putAccountModelPolicy")
			return
		}
		// Reject private user-scoped profiles (which deadlock non-admin users)
		// and bot-scoped profiles that do not match the exact policy bot_id.
		if prof.Scope == modelselect.ProfileScopeUser {
			h.writeValidation(w, ctx, "/locked_profile_id", "locked_profile_id cannot reference a user-scoped profile")
			return
		}
		if prof.Scope == modelselect.ProfileScopeBot && (botID == "" || prof.BotID != botID) {
			h.writeValidation(w, ctx, "/locked_profile_id", "bot-scoped locked_profile_id requires a bot-scoped policy matching the same bot_id")
			return
		}
	}

	var allowedModes []modelselect.SelectionMode
	if req.AllowedModes != nil {
		allowedModes = make([]modelselect.SelectionMode, 0, len(*req.AllowedModes))
		for _, m := range *req.AllowedModes {
			mode := modelselect.SelectionMode(strings.TrimSpace(string(m)))
			if !mode.Valid() {
				h.writeValidation(w, ctx, "/allowed_modes", "allowed_modes contains invalid selection mode")
				return
			}
			if !slices.Contains(allowedModes, mode) {
				allowedModes = append(allowedModes, mode)
			}
		}
	} else {
		switch lockMode {
		case modelselect.LockModeCloudAutoOnly:
			allowedModes = []modelselect.SelectionMode{modelselect.SelectionModeCloud}
		case modelselect.LockModeProfileLocked:
			allowedModes = []modelselect.SelectionMode{modelselect.SelectionModeProfile}
		default:
			allowedModes = modelselect.AllSelectionModes()
		}
	}

	// Reject contradictory governance combinations before persistence or caching.
	switch lockMode {
	case modelselect.LockModeProfileLocked:
		if lockedProfileID == "" {
			h.writeValidation(w, ctx, "/locked_profile_id", "locked_profile_id is required when lock_mode is profile_locked")
			return
		}
		if req.AllowedModes != nil && !slices.Contains(allowedModes, modelselect.SelectionModeProfile) {
			h.writeValidation(w, ctx, "/allowed_modes", "allowed_modes must include \"profile\" when lock_mode is profile_locked")
			return
		}
		if req.AllowCustomProfileText != nil && *req.AllowCustomProfileText {
			h.writeValidation(w, ctx, "/allow_custom_profile_text", "allow_custom_profile_text cannot be true when lock_mode is profile_locked")
			return
		}
	case modelselect.LockModeCurated, modelselect.LockModeUnrestricted:
		if req.AllowedModes != nil && len(allowedModes) == 0 {
			h.writeValidation(w, ctx, "/allowed_modes", "allowed_modes must not be empty")
			return
		}
	case modelselect.LockModeCloudAutoOnly:
		if req.AllowCustomProfileText != nil && *req.AllowCustomProfileText {
			h.writeValidation(w, ctx, "/allow_custom_profile_text", "allow_custom_profile_text cannot be true when lock_mode is cloud_auto_only")
			return
		}
		if req.AllowLocalByok != nil && *req.AllowLocalByok {
			h.writeValidation(w, ctx, "/allow_local_byok", "allow_local_byok cannot be true when lock_mode is cloud_auto_only")
			return
		}
		if req.AllowedModes != nil && (len(allowedModes) != 1 || allowedModes[0] != modelselect.SelectionModeCloud) {
			h.writeValidation(w, ctx, "/allowed_modes", "allowed_modes may only contain \"cloud\" when lock_mode is cloud_auto_only")
			return
		}
	}

	allowLocalBYOK := true
	if lockMode == modelselect.LockModeCloudAutoOnly {
		allowLocalBYOK = false
	}
	if req.AllowLocalByok != nil {
		allowLocalBYOK = *req.AllowLocalByok
	}

	allowCustomProfileText := true
	if lockMode == modelselect.LockModeCloudAutoOnly || lockMode == modelselect.LockModeProfileLocked {
		allowCustomProfileText = false
	}
	if req.AllowCustomProfileText != nil {
		allowCustomProfileText = *req.AllowCustomProfileText
	}

	maxEffort := modelselect.ReasoningEffortMax
	if req.MaxReasoningEffort != nil && strings.TrimSpace(string(*req.MaxReasoningEffort)) != "" {
		maxEffort = modelselect.ReasoningEffort(strings.TrimSpace(string(*req.MaxReasoningEffort)))
		if !maxEffort.Valid() {
			h.writeValidation(w, ctx, "/max_reasoning_effort", "invalid max_reasoning_effort")
			return
		}
	}

	maxCost := modelselect.CostTierUnlimited
	if req.MaxCostTier != nil && strings.TrimSpace(string(*req.MaxCostTier)) != "" {
		maxCost = modelselect.CostTier(strings.TrimSpace(string(*req.MaxCostTier)))
		if !maxCost.Valid() {
			h.writeValidation(w, ctx, "/max_cost_tier", "invalid max_cost_tier")
			return
		}
	}

	updatedBy, err := policyUpdatedBy(principal)
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "putAccountModelPolicy", err)
		return
	}

	var allowedCloudModels []string
	if req.AllowedCloudModels != nil {
		allowedCloudModels = slices.Clone(*req.AllowedCloudModels)
	}
	var allowedLocalProviders []string
	if req.AllowedLocalProviders != nil {
		allowedLocalProviders = slices.Clone(*req.AllowedLocalProviders)
	}

	h.runWithIdempotency(w, r, ctx, principal, func(w http.ResponseWriter, r *http.Request) {
		existing, getErr := h.policies.GetByScope(ctx, botID, roleName)
		hasExisting := getErr == nil
		if getErr != nil && !errors.Is(getErr, ports.ErrNotFound) {
			h.writeError(w, ctx, principal, botID, "", "putAccountModelPolicy", getErr)
			return
		}

		now := h.clock.Now().UTC()
		pol := modelselect.AccountModelPolicy{
			ID:                     h.newULID(),
			AccountID:              principal.AccountID,
			BotID:                  botID,
			RoleName:               roleName,
			LockMode:               lockMode,
			LockedProfileID:        lockedProfileID,
			DefaultCloudModel:      derefString(req.DefaultCloudModel),
			AllowedModes:           allowedModes,
			AllowCustomProfileText: allowCustomProfileText,
			AllowLocalBYOK:         allowLocalBYOK,
			AllowedCloudModels:     allowedCloudModels,
			AllowedLocalProviders:  allowedLocalProviders,
			MaxReasoningEffort:     maxEffort,
			MaxCostTier:            maxCost,
			Version:                1,
			UpdatedBy:              updatedBy,
			UpdatedAt:              now,
		}
		if hasExisting {
			pol.ID = existing.ID
			pol.Version = existing.Version
		}

		if err := modelselect.ValidateAccountModelPolicy(pol); err != nil {
			h.writeError(w, ctx, principal, botID, "", "putAccountModelPolicy", err)
			return
		}

		if hasExisting {
			expectedVersion := existing.Version
			if req.Version != nil {
				expectedVersion = *req.Version
			}
			if err := h.policies.PutIfVersion(ctx, pol, expectedVersion); err != nil {
				h.writeError(w, ctx, principal, botID, "", "putAccountModelPolicy", err)
				return
			}
		} else {
			if req.Version != nil && *req.Version != 0 {
				h.writeError(w, ctx, principal, botID, "", "putAccountModelPolicy", ports.ErrConflict)
				return
			}
			if err := h.policies.Put(ctx, pol); err != nil {
				h.writeError(w, ctx, principal, botID, "", "putAccountModelPolicy", err)
				return
			}
		}

		stored, err := h.policies.Get(ctx, pol.ID)
		if err == nil {
			pol = stored
		} else if hasExisting {
			pol.Version++
		}

		h.publishPolicyChanged(ctx, principal.AccountID, pol, "upserted")
		h.logOutcome(ctx, principal.AccountID, botID, "", "putAccountModelPolicy", "upserted")
		h.writeJSON(w, http.StatusOK, policyToGen(pol))
	})
}

// DeleteAccountModelPolicyOverride serves DELETE /api/v1/model-policy/overrides/{overrideId}.
func (h *Handler) DeleteAccountModelPolicyOverride(w http.ResponseWriter, r *http.Request, overrideId string) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelPolicy, authzActAdmin, "deleteAccountModelPolicyOverride")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "deleteAccountModelPolicyOverride") {
		return
	}
	if h.policies == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("account model policy repository unavailable"))
		return
	}

	id := strings.TrimSpace(overrideId)
	if id == "" {
		h.writeNotFound(w, ctx, principal, authzObjModelPolicy, authzActAdmin, "deleteAccountModelPolicyOverride")
		return
	}

	existing, err := h.policies.Get(ctx, id)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.writeNotFound(w, ctx, principal, authzObjModelPolicy, authzActAdmin, "deleteAccountModelPolicyOverride")
			return
		}
		h.writeError(w, ctx, principal, "", "", "deleteAccountModelPolicyOverride", err)
		return
	}
	if existing.AccountID != "" && existing.AccountID != principal.AccountID {
		h.writeNotFound(w, ctx, principal, authzObjModelPolicy, authzActAdmin, "deleteAccountModelPolicyOverride")
		return
	}
	if existing.BotID == "" && strings.TrimSpace(existing.RoleName) == "" {
		h.writeValidation(w, ctx, "/overrideId", "cannot delete account default model policy; update it via PUT /api/v1/model-policy")
		return
	}

	if err := h.policies.Delete(ctx, existing.ID); err != nil {
		h.writeError(w, ctx, principal, existing.BotID, "", "deleteAccountModelPolicyOverride", err)
		return
	}

	h.publishPolicyChanged(ctx, principal.AccountID, existing, "deleted")
	h.logOutcome(ctx, principal.AccountID, existing.BotID, "", "deleteAccountModelPolicyOverride", "deleted")
	h.writeNoContent(w)
}

// GetEffectiveModelPolicy serves GET /api/v1/model-policy/effective.
func (h *Handler) GetEffectiveModelPolicy(w http.ResponseWriter, r *http.Request, params gen.GetEffectiveModelPolicyParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelPolicy, authzActRead, "getEffectiveModelPolicy")
	if !ok {
		return
	}

	botID := derefString(params.BotId)
	if botID != "" {
		if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "getEffectiveModelPolicy"); !ok {
			return
		}
	}

	explicitRole := strings.ToLower(derefString(params.RoleName))
	if explicitRole != "" {
		callerRoles := h.resolveCallerRoles(ctx, principal)
		if !slices.Contains(callerRoles, explicitRole) {
			if !h.requireExtraPermission(w, ctx, principal, authzObjModelPolicy, authzActAdmin, "getEffectiveModelPolicy") {
				return
			}
		}
	}

	eff, _, err := h.resolveEffectivePolicy(ctx, principal, botID, explicitRole)
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "getEffectiveModelPolicy", err)
		return
	}

	h.logOutcome(ctx, principal.AccountID, botID, "", "getEffectiveModelPolicy", "ok")
	h.writeJSON(w, http.StatusOK, effectivePolicyToGen(eff))
}

// ListSelectableModels serves GET /api/v1/models/catalog.
func (h *Handler) ListSelectableModels(w http.ResponseWriter, r *http.Request, params gen.ListSelectableModelsParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelProfile, authzActRead, "listSelectableModels")
	if !ok {
		return
	}

	botID := derefString(params.BotId)
	if botID != "" {
		if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "listSelectableModels"); !ok {
			return
		}
	}

	var scopeFilter modelselect.ProviderScope
	if params.Scope != nil && strings.TrimSpace(string(*params.Scope)) != "" {
		scopeFilter = modelselect.ProviderScope(strings.TrimSpace(string(*params.Scope)))
		if !scopeFilter.Valid() {
			h.writeValidation(w, ctx, "/scope", "scope must be cloud or local")
			return
		}
	}

	eff, _, err := h.resolveEffectivePolicy(ctx, principal, botID, "")
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "listSelectableModels", err)
		return
	}

	cloudCatalog, err := h.catalog.ListCloudCandidates(ctx)
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "listSelectableModels", err)
		return
	}
	if h.cloudModelFilter != nil && strings.TrimSpace(principal.AccountID) != "" {
		keepFn, filterErr := h.cloudModelFilter.BuildOrgCloudModelFilter(ctx, principal.AccountID)
		if filterErr != nil {
			h.writeError(w, ctx, principal, botID, "", "listSelectableModels", filterErr)
			return
		}
		if keepFn != nil {
			filtered := make([]modelselect.SelectionCandidate, 0, len(cloudCatalog))
			for _, c := range cloudCatalog {
				if c.Scope != modelselect.ProviderScopeCloud {
					filtered = append(filtered, c)
					continue
				}
				if keepFn(c.Model, c.Ref, c.Aliases) {
					filtered = append(filtered, c)
				}
			}
			cloudCatalog = filtered
		}
	}

	hints := modelselect.PromptHints{}
	if params.RequiresTools != nil && *params.RequiresTools {
		hints.RequiresTools = true
	}
	if params.RequiresVision != nil && *params.RequiresVision {
		hints.RequiresVision = true
	}

	cloudOnly := scopeFilter == modelselect.ProviderScopeCloud || !eff.AllowLocalBYOK || eff.LockMode == modelselect.LockModeCloudAutoOnly
	permitted := selector.FilterCandidates(eff, cloudCatalog, nil, hints, cloudOnly)

	items := make([]gen.SelectionCandidate, 0, len(permitted))
	for _, c := range permitted {
		if scopeFilter != "" && c.Scope != scopeFilter {
			continue
		}
		items = append(items, candidateToGen(c))
	}

	h.logOutcome(ctx, principal.AccountID, botID, "", "listSelectableModels", "ok")
	h.writeJSON(w, http.StatusOK, gen.SelectableModelCatalog{
		Items:           items,
		EffectivePolicy: effectivePolicyToGen(eff),
	})
}

func policyToGen(p modelselect.AccountModelPolicy) gen.AccountModelPolicy {
	modes := make([]gen.ModelRoutingMode, 0, len(p.AllowedModes))
	for _, m := range p.AllowedModes {
		modes = append(modes, gen.ModelRoutingMode(m))
	}
	var allowedCloud *[]string
	if len(p.AllowedCloudModels) > 0 {
		cp := slices.Clone(p.AllowedCloudModels)
		allowedCloud = &cp
	} else {
		empty := []string{}
		allowedCloud = &empty
	}
	var allowedLocal *[]string
	if len(p.AllowedLocalProviders) > 0 {
		cp := slices.Clone(p.AllowedLocalProviders)
		allowedLocal = &cp
	} else {
		empty := []string{}
		allowedLocal = &empty
	}
	return gen.AccountModelPolicy{
		Id:                     p.ID,
		BotId:                  stringPtrIfNonEmpty(p.BotID),
		RoleName:               stringPtrIfNonEmpty(p.RoleName),
		LockMode:               gen.ModelLockMode(p.LockMode),
		AllowedModes:           modes,
		LockedProfileId:        stringPtrIfNonEmpty(p.LockedProfileID),
		DefaultCloudModel:      stringPtrIfNonEmpty(p.DefaultCloudModel),
		AllowedCloudModels:     allowedCloud,
		AllowedLocalProviders:  allowedLocal,
		AllowLocalByok:         p.AllowLocalBYOK,
		AllowCustomProfileText: p.AllowCustomProfileText,
		MaxReasoningEffort:     gen.ModelReasoningEffort(p.MaxReasoningEffort),
		MaxCostTier:            gen.ModelCostTier(p.MaxCostTier),
		UpdatedBy:              stringPtrIfNonEmpty(p.UpdatedBy),
		Version:                p.Version,
		UpdatedAt:              p.UpdatedAt.UTC(),
	}
}

func effectivePolicyToGen(e modelselect.EffectiveModelPolicy) gen.EffectiveModelPolicy {
	modes := make([]gen.ModelRoutingMode, 0, len(e.AllowedModes))
	for _, m := range e.AllowedModes {
		modes = append(modes, gen.ModelRoutingMode(m))
	}
	appliedIDs := slices.Clone(e.AppliedPolicyIDs)
	if appliedIDs == nil {
		appliedIDs = []string{}
	}
	allowedCloud := slices.Clone(e.AllowedCloudModels)
	if allowedCloud == nil {
		allowedCloud = []string{}
	}
	allowedLocal := slices.Clone(e.AllowedLocalProviders)
	if allowedLocal == nil {
		allowedLocal = []string{}
	}
	return gen.EffectiveModelPolicy{
		BotId:                  stringPtrIfNonEmpty(e.BotID),
		RoleName:               stringPtrIfNonEmpty(e.RoleName),
		LockMode:               gen.ModelLockMode(e.LockMode),
		AllowedModes:           modes,
		LockedProfileId:        stringPtrIfNonEmpty(e.LockedProfileID),
		DefaultCloudModel:      stringPtrIfNonEmpty(e.DefaultCloudModel),
		AllowedCloudModels:     &allowedCloud,
		AllowedLocalProviders:  &allowedLocal,
		AllowLocalByok:         e.AllowLocalBYOK,
		AllowCustomProfileText: e.AllowCustomProfileText,
		MaxReasoningEffort:     gen.ModelReasoningEffort(e.MaxReasoningEffort),
		MaxCostTier:            gen.ModelCostTier(e.MaxCostTier),
		AppliedPolicyIds:       appliedIDs,
	}
}

func candidateToGen(c modelselect.SelectionCandidate) gen.SelectionCandidate {
	tools := c.SupportsTools
	vision := c.SupportsVision
	reasoning := c.SupportsReasoningEffort
	routerEligible := c.RouterEligible
	var ctxWindow *int32
	if c.ContextWindow > 0 {
		cw := int32(c.ContextWindow)
		ctxWindow = &cw
	}
	var aliases *[]string
	if len(c.Aliases) > 0 {
		cp := slices.Clone(c.Aliases)
		aliases = &cp
	}
	return gen.SelectionCandidate{
		ModelRef:                c.Ref,
		ProviderScope:           gen.ModelProviderScope(c.Scope),
		Provider:                c.Provider,
		ModelId:                 c.Model,
		DisplayName:             stringPtrIfNonEmpty(c.DisplayName),
		Aliases:                 aliases,
		CostTier:                gen.ModelCostTier(c.CostTier),
		ContextWindow:           ctxWindow,
		SupportsTools:           &tools,
		SupportsVision:          &vision,
		SupportsReasoningEffort: &reasoning,
		RouterEligible:          &routerEligible,
	}
}
