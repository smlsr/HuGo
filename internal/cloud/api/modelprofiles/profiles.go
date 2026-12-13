package modelprofiles

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

func parseStrictProfileListPage(r *http.Request, params gen.ListModelProfilesParams) (cursorID string, limit int, err error) {
	limit = httpx.DefaultLimit
	var rawCursor string

	if r != nil && r.URL != nil {
		q := r.URL.Query()
		if q.Has(httpx.QueryParamLimit) {
			rawLimit := strings.TrimSpace(q.Get(httpx.QueryParamLimit))
			parsed, convErr := strconv.Atoi(rawLimit)
			if rawLimit == "" || convErr != nil || parsed < 1 || parsed > httpx.MaxLimit {
				return "", 0, httpx.ErrInvalidLimit
			}
			limit = parsed
		} else if params.Limit != nil {
			if *params.Limit < 1 || *params.Limit > httpx.MaxLimit {
				return "", 0, httpx.ErrInvalidLimit
			}
			limit = *params.Limit
		}

		if q.Has(httpx.QueryParamCursor) {
			rawCursor = q.Get(httpx.QueryParamCursor)
		} else if params.Cursor != nil {
			rawCursor = *params.Cursor
		}
	} else {
		if params.Limit != nil {
			if *params.Limit < 1 || *params.Limit > httpx.MaxLimit {
				return "", 0, httpx.ErrInvalidLimit
			}
			limit = *params.Limit
		}
		if params.Cursor != nil {
			rawCursor = *params.Cursor
		}
	}

	if rawCursor != "" {
		decoded, decErr := httpx.DecodeCursor(rawCursor)
		if decErr != nil || len(decoded) > maxULIDLen {
			return "", 0, httpx.ErrInvalidCursor
		}
		for _, ch := range decoded {
			if unicode.IsSpace(ch) || unicode.IsControl(ch) {
				return "", 0, httpx.ErrInvalidCursor
			}
		}
		cursorID = decoded
	}

	return cursorID, limit, nil
}

// ListModelProfiles serves GET /api/v1/model-profiles.
func (h *Handler) ListModelProfiles(w http.ResponseWriter, r *http.Request, params gen.ListModelProfilesParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelProfile, authzActRead, "listModelProfiles")
	if !ok {
		return
	}
	if h.profiles == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model profiles repository unavailable"))
		return
	}

	cursorID, limit, pageErr := parseStrictProfileListPage(r, params)
	if pageErr != nil {
		httpx.FromError(w, r, pageErr)
		return
	}

	var scopeFilter modelselect.ProfileScope
	if params.Scope != nil && strings.TrimSpace(string(*params.Scope)) != "" {
		scopeFilter = modelselect.ProfileScope(strings.TrimSpace(string(*params.Scope)))
		if !scopeFilter.Valid() {
			h.writeValidation(w, ctx, "/scope", "scope must be one of user, bot, account")
			return
		}
	}

	botFilter := derefString(params.BotId)
	if botFilter != "" {
		if _, ok := h.verifyBotInTenant(w, ctx, principal, botFilter, "listModelProfiles"); !ok {
			return
		}
	}

	isAdmin := h.hasPermission(ctx, principal, authzObjModelProfile, authzActAdmin)
	callerUser, hasUser := authenticatedUserID(principal)

	var visible []modelselect.ModelProfile
	var err error
	if isAdmin {
		visible, err = h.listAllActiveProfiles(ctx)
	} else {
		visible, err = h.profiles.ListVisible(ctx, callerUser, botFilter)
		if err != nil {
			h.writeError(w, ctx, principal, botFilter, "", "listModelProfiles", err)
			return
		}
		if botFilter == "" && (scopeFilter == "" || scopeFilter == modelselect.ProfileScopeBot) {
			// ListVisible omits bot-scoped profiles when botID is empty; include
			// all active bot-scoped profiles in the tenant when no bot filter was passed.
			all, listErr := h.listAllActiveProfiles(ctx)
			if listErr != nil {
				h.writeError(w, ctx, principal, botFilter, "", "listModelProfiles", listErr)
				return
			}
			seen := make(map[string]bool, len(visible))
			for _, p := range visible {
				seen[p.ID] = true
			}
			for _, p := range all {
				if p.Scope == modelselect.ProfileScopeBot && !seen[p.ID] {
					visible = append(visible, p)
					seen[p.ID] = true
				}
			}
		}
	}
	if err != nil {
		h.writeError(w, ctx, principal, botFilter, "", "listModelProfiles", err)
		return
	}

	filtered := make([]modelselect.ModelProfile, 0, len(visible))
	for _, p := range visible {
		if p.DeletedAt != nil {
			continue
		}
		if p.AccountID != "" && p.AccountID != principal.AccountID {
			continue
		}
		if !isAdmin && p.Scope == modelselect.ProfileScopeUser && (!hasUser || p.OwnerUserID != callerUser) {
			continue
		}
		if scopeFilter != "" && p.Scope != scopeFilter {
			continue
		}
		if botFilter != "" && p.Scope == modelselect.ProfileScopeBot && p.BotID != botFilter {
			continue
		}
		if botFilter != "" && scopeFilter == modelselect.ProfileScopeBot && p.BotID != botFilter {
			continue
		}
		filtered = append(filtered, p)
	}

	sort.Slice(filtered, func(i, j int) bool { return filtered[i].ID < filtered[j].ID })

	startIdx := 0
	if cursorID != "" {
		for startIdx < len(filtered) && filtered[startIdx].ID <= cursorID {
			startIdx++
		}
	}
	page := filtered[startIdx:]
	var nextCursor *string
	if len(page) > limit {
		nc := httpx.EncodeCursor(page[limit-1].ID)
		nextCursor = &nc
		page = page[:limit]
	}

	items := make([]gen.ModelProfile, 0, len(page))
	for _, p := range page {
		items = append(items, profileToGen(p))
	}

	if nextCursor != nil {
		httpx.WriteNextLink(w, r, *nextCursor)
	}
	h.logOutcome(ctx, principal.AccountID, botFilter, "", "listModelProfiles", "ok")
	h.writeJSON(w, http.StatusOK, gen.ModelProfileList{
		Items:      items,
		NextCursor: nextCursor,
	})
}

// CreateModelProfile serves POST /api/v1/model-profiles.
func (h *Handler) CreateModelProfile(w http.ResponseWriter, r *http.Request, _ gen.CreateModelProfileParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelProfile, authzActWrite, "createModelProfile")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "createModelProfile") {
		return
	}
	if h.profiles == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model profiles repository unavailable"))
		return
	}

	var req gen.CreateModelProfileRequest
	if !decodeJSONBody(w, r, maxSmallBodyBytes, &req) {
		return
	}

	scope := modelselect.ProfileScope(strings.TrimSpace(string(req.Scope)))
	if !scope.Valid() {
		h.writeValidation(w, ctx, "/scope", "scope must be one of user, bot, account")
		return
	}

	lockedByOrg := req.LockedByOrg != nil && *req.LockedByOrg
	if scope == modelselect.ProfileScopeAccount || lockedByOrg {
		if !h.requireExtraPermission(w, ctx, principal, authzObjModelProfile, authzActAdmin, "createModelProfile") {
			return
		}
	}

	callerUser, hasUser := authenticatedUserID(principal)
	var ownerUserID string
	if scope == modelselect.ProfileScopeUser {
		if !hasUser {
			h.writeValidation(w, ctx, "/scope", "creating a user-scoped model profile requires an authenticated user principal")
			return
		}
		ownerUserID = callerUser
	} else {
		var ownerErr error
		ownerUserID, ownerErr = h.resolveProfileOwnerUserID(ctx, principal)
		if ownerErr != nil {
			h.writeError(w, ctx, principal, "", "", "createModelProfile", ownerErr)
			return
		}
	}

	botID := derefString(req.BotId)
	if scope == modelselect.ProfileScopeBot {
		if botID == "" {
			h.writeValidation(w, ctx, "/bot_id", "bot_id is required when scope is bot")
			return
		}
		if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "createModelProfile"); !ok {
			return
		}
	} else if botID != "" {
		h.writeValidation(w, ctx, "/bot_id", "bot_id must be omitted unless scope is bot")
		return
	}

	effort := modelselect.ReasoningEffortAuto
	if req.DefaultReasoningEffort != nil && strings.TrimSpace(string(*req.DefaultReasoningEffort)) != "" {
		effort = modelselect.ReasoningEffort(strings.TrimSpace(string(*req.DefaultReasoningEffort)))
		if !effort.Valid() {
			h.writeValidation(w, ctx, "/default_reasoning_effort", "invalid reasoning effort")
			return
		}
	}

	h.runWithIdempotency(w, r, ctx, principal, func(w http.ResponseWriter, r *http.Request) {
		now := h.clock.Now().UTC()
		prof := modelselect.ModelProfile{
			ID:                     h.newULID(),
			AccountID:              principal.AccountID,
			Scope:                  scope,
			OwnerUserID:            ownerUserID,
			BotID:                  botID,
			Name:                   strings.TrimSpace(req.Name),
			Slug:                   strings.TrimSpace(req.Slug),
			Description:            derefString(req.Description),
			Instructions:           req.Instructions,
			FallbackModelRef:       strings.TrimSpace(req.FallbackModelRef),
			DefaultReasoningEffort: effort,
			IsDefault:              req.IsDefault != nil && *req.IsDefault,
			LockedByOrg:            lockedByOrg,
			Version:                1,
			CreatedAt:              now,
			UpdatedAt:              now,
		}
		if err := modelselect.ValidateModelProfile(prof); err != nil {
			h.writeError(w, ctx, principal, botID, "", "createModelProfile", err)
			return
		}

		if err := h.profiles.Put(ctx, prof); err != nil {
			h.writeError(w, ctx, principal, botID, "", "createModelProfile", err)
			return
		}

		stored, err := h.profiles.Get(ctx, prof.ID)
		if err == nil {
			prof = stored
		}

		h.publishProfileChanged(ctx, principal.AccountID, prof, "created")
		h.logOutcome(ctx, principal.AccountID, botID, "", "createModelProfile", "created")
		h.writeJSON(w, http.StatusCreated, profileToGen(prof))
	})
}

// GetModelProfile serves GET /api/v1/model-profiles/{profileId}.
func (h *Handler) GetModelProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelProfile, authzActRead, "getModelProfile")
	if !ok {
		return
	}
	if h.profiles == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model profiles repository unavailable"))
		return
	}

	prof, ok := h.loadVisibleProfile(w, ctx, principal, strings.TrimSpace(profileId), "getModelProfile")
	if !ok {
		return
	}

	h.logOutcome(ctx, principal.AccountID, prof.BotID, "", "getModelProfile", "ok")
	h.writeJSON(w, http.StatusOK, profileToGen(prof))
}

// UpdateModelProfile serves PATCH /api/v1/model-profiles/{profileId}.
func (h *Handler) UpdateModelProfile(w http.ResponseWriter, r *http.Request, profileId string, _ gen.UpdateModelProfileParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelProfile, authzActWrite, "updateModelProfile")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "updateModelProfile") {
		return
	}
	if h.profiles == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model profiles repository unavailable"))
		return
	}

	var req gen.UpdateModelProfileRequest
	if !decodeJSONBody(w, r, maxSmallBodyBytes, &req) {
		return
	}
	if req.Version <= 0 {
		h.writeValidation(w, ctx, "/version", "version must be a positive integer")
		return
	}

	existing, ok := h.loadVisibleProfile(w, ctx, principal, strings.TrimSpace(profileId), "updateModelProfile")
	if !ok {
		return
	}

	callerUser, hasUser := authenticatedUserID(principal)
	isAdmin := h.hasPermission(ctx, principal, authzObjModelProfile, authzActAdmin)
	needsAdmin := existing.Scope == modelselect.ProfileScopeAccount ||
		existing.LockedByOrg ||
		(req.LockedByOrg != nil && *req.LockedByOrg != existing.LockedByOrg) ||
		(existing.Scope == modelselect.ProfileScopeUser && (!hasUser || existing.OwnerUserID != callerUser))
	if needsAdmin && !isAdmin {
		if existing.LockedByOrg {
			h.writeError(w, ctx, principal, existing.BotID, "", "updateModelProfile", modelselect.ErrProfileLocked)
			return
		}
		h.recordRefusalAudit(ctx, principal, authzObjModelProfile, authzActAdmin, "forbidden")
		h.logOutcome(ctx, principal.AccountID, existing.BotID, "", "updateModelProfile", "forbidden_admin_required")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission model_profile:admin required"))
		return
	}

	h.runWithIdempotency(w, r, ctx, principal, func(w http.ResponseWriter, r *http.Request) {
		updated := existing
		if req.Slug != nil {
			updated.Slug = strings.TrimSpace(*req.Slug)
		}
		if req.Name != nil {
			updated.Name = strings.TrimSpace(*req.Name)
		}
		if req.Description != nil {
			updated.Description = strings.TrimSpace(*req.Description)
		}
		if req.Instructions != nil {
			updated.Instructions = *req.Instructions
		}
		if req.FallbackModelRef != nil {
			updated.FallbackModelRef = strings.TrimSpace(*req.FallbackModelRef)
		}
		if req.DefaultReasoningEffort != nil {
			effort := modelselect.ReasoningEffort(strings.TrimSpace(string(*req.DefaultReasoningEffort)))
			if !effort.Valid() {
				h.writeValidation(w, ctx, "/default_reasoning_effort", "invalid reasoning effort")
				return
			}
			updated.DefaultReasoningEffort = effort
		}
		if req.IsDefault != nil {
			updated.IsDefault = *req.IsDefault
		}
		if req.LockedByOrg != nil {
			updated.LockedByOrg = *req.LockedByOrg
		}
		updated.UpdatedAt = h.clock.Now().UTC()

		if err := modelselect.ValidateModelProfile(updated); err != nil {
			h.writeError(w, ctx, principal, updated.BotID, "", "updateModelProfile", err)
			return
		}

		if err := h.profiles.PutIfVersion(ctx, updated, req.Version); err != nil {
			h.writeError(w, ctx, principal, updated.BotID, "", "updateModelProfile", err)
			return
		}

		stored, err := h.profiles.Get(ctx, updated.ID)
		if err == nil {
			updated = stored
		} else {
			updated.Version = req.Version + 1
		}

		h.publishProfileChanged(ctx, principal.AccountID, updated, "updated")
		h.logOutcome(ctx, principal.AccountID, updated.BotID, "", "updateModelProfile", "updated")
		h.writeJSON(w, http.StatusOK, profileToGen(updated))
	})
}

// DeleteModelProfile serves DELETE /api/v1/model-profiles/{profileId}.
func (h *Handler) DeleteModelProfile(w http.ResponseWriter, r *http.Request, profileId string) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelProfile, authzActWrite, "deleteModelProfile")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "deleteModelProfile") {
		return
	}
	if h.profiles == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model profiles repository unavailable"))
		return
	}

	existing, ok := h.loadVisibleProfile(w, ctx, principal, strings.TrimSpace(profileId), "deleteModelProfile")
	if !ok {
		return
	}

	callerUser, hasUser := authenticatedUserID(principal)
	isAdmin := h.hasPermission(ctx, principal, authzObjModelProfile, authzActAdmin)
	needsAdmin := existing.Scope == modelselect.ProfileScopeAccount ||
		existing.LockedByOrg ||
		(existing.Scope == modelselect.ProfileScopeUser && (!hasUser || existing.OwnerUserID != callerUser))
	if needsAdmin && !isAdmin {
		if existing.LockedByOrg {
			h.writeError(w, ctx, principal, existing.BotID, "", "deleteModelProfile", modelselect.ErrProfileLocked)
			return
		}
		h.recordRefusalAudit(ctx, principal, authzObjModelProfile, authzActAdmin, "forbidden")
		h.logOutcome(ctx, principal.AccountID, existing.BotID, "", "deleteModelProfile", "forbidden_admin_required")
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission model_profile:admin required"))
		return
	}

	if h.policies != nil {
		locked, err := h.policies.IsProfileLocked(ctx, existing.ID)
		if err != nil {
			h.writeError(w, ctx, principal, existing.BotID, "", "deleteModelProfile", err)
			return
		}
		if locked {
			h.writeError(w, ctx, principal, existing.BotID, "", "deleteModelProfile", modelselect.ErrProfileInUse)
			return
		}
	}

	if err := h.profiles.Delete(ctx, existing.ID); err != nil {
		h.writeError(w, ctx, principal, existing.BotID, "", "deleteModelProfile", err)
		return
	}

	h.publishProfileChanged(ctx, principal.AccountID, existing, "deleted")
	h.logOutcome(ctx, principal.AccountID, existing.BotID, "", "deleteModelProfile", "deleted")
	h.writeNoContent(w)
}

// TestModelProfile serves POST /api/v1/model-profiles:test.
func (h *Handler) TestModelProfile(w http.ResponseWriter, r *http.Request) {
	ctx, principal, ok := h.enforce(w, r, authzObjModelProfile, authzActRead, "testModelProfile")
	if !ok {
		return
	}
	if h.selector == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model selector unavailable"))
		return
	}

	var req gen.TestModelProfileRequest
	if !decodeJSONBody(w, r, maxSmallBodyBytes, &req) {
		return
	}
	if strings.TrimSpace(req.SamplePrompt) == "" {
		h.writeValidation(w, ctx, "/sample_prompt", "sample_prompt is required")
		return
	}

	profileID := derefString(req.ProfileId)
	profileText := ""
	if req.ProfileText != nil {
		profileText = strings.TrimSpace(*req.ProfileText)
	}
	if (profileID == "") == (profileText == "") {
		h.writeValidation(w, ctx, "/profile_id", "exactly one of profile_id or profile_text must be provided")
		return
	}

	botID := derefString(req.BotId)
	if botID != "" {
		if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "testModelProfile"); !ok {
			return
		}
	}

	if profileID != "" && h.profiles != nil {
		prof, ok := h.loadVisibleProfile(w, ctx, principal, profileID, "testModelProfile")
		if !ok {
			return
		}
		if prof.Scope == modelselect.ProfileScopeBot && botID != "" && prof.BotID != "" && prof.BotID != botID {
			h.writeError(w, ctx, principal, botID, "", "testModelProfile", modelselect.ErrModelPolicyViolation)
			return
		}
	}

	callerID, err := actorReceiptID(principal)
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "testModelProfile", err)
		return
	}

	localCandidates := genCandidatesToPort(req.LocalCandidates)
	sel := modelselect.ModelSelection{
		Mode:            modelselect.SelectionModeProfile,
		ProfileID:       profileID,
		ProfileText:     profileText,
		ReasoningEffort: modelselect.ReasoningEffortAuto,
	}
	prep, err := h.prepareSelectionForPolicy(ctx, principal, botID, callerID, sel, localCandidates, true)
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "testModelProfile", err)
		return
	}

	dec, err := h.selector.TestProfile(prep.ctx, modelselect.TestProfileRequest{
		BotID:           botID,
		ActorUserID:     callerID,
		ActorRole:       prep.strictestRole,
		ProfileID:       profileID,
		ProfileText:     profileText,
		FallbackModel:   derefString(req.FallbackModelRef),
		SamplePrompt:    req.SamplePrompt,
		Hints:           genPromptHintsToPort(req.Hints),
		LocalCandidates: localCandidates,
	})
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "testModelProfile", err)
		return
	}

	dec, err = h.verifyMultiRoleDecision(ctx, prep, dec, localCandidates, callerID, botID)
	if err != nil {
		h.writeError(w, ctx, principal, botID, "", "testModelProfile", err)
		return
	}

	h.logOutcome(ctx, principal.AccountID, botID, "", "testModelProfile", "ok")
	h.writeJSON(w, http.StatusOK, selectDecisionToGen(dec))
}

func (h *Handler) loadVisibleProfile(w http.ResponseWriter, ctx context.Context, principal authzenforcer.Principal, profileID, op string) (modelselect.ModelProfile, bool) {
	if profileID == "" {
		h.writeNotFound(w, ctx, principal, authzObjModelProfile, authzActRead, op)
		return modelselect.ModelProfile{}, false
	}
	prof, err := h.profiles.Get(ctx, profileID)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.writeNotFound(w, ctx, principal, authzObjModelProfile, authzActRead, op)
			return modelselect.ModelProfile{}, false
		}
		h.writeError(w, ctx, principal, "", "", op, err)
		return modelselect.ModelProfile{}, false
	}
	if prof.DeletedAt != nil || (prof.AccountID != "" && prof.AccountID != principal.AccountID) {
		h.writeNotFound(w, ctx, principal, authzObjModelProfile, authzActRead, op)
		return modelselect.ModelProfile{}, false
	}
	callerUser, hasUser := authenticatedUserID(principal)
	if prof.Scope == modelselect.ProfileScopeUser && (!hasUser || prof.OwnerUserID != callerUser) {
		if !h.hasPermission(ctx, principal, authzObjModelProfile, authzActAdmin) {
			h.writeNotFound(w, ctx, principal, authzObjModelProfile, authzActRead, op)
			return modelselect.ModelProfile{}, false
		}
	}
	return prof, true
}

func (h *Handler) listAllActiveProfiles(ctx context.Context) ([]modelselect.ModelProfile, error) {
	var out []modelselect.ModelProfile
	cursor := ""
	for page := 0; page < 50; page++ {
		res, err := h.profiles.List(ctx, ports.ListOpts{Cursor: cursor, Limit: maxPageLimit})
		if err != nil {
			return nil, err
		}
		out = append(out, res.Items...)
		if res.NextCursor == "" || len(res.Items) == 0 {
			break
		}
		cursor = res.NextCursor
	}
	return out, nil
}

func profileToGen(p modelselect.ModelProfile) gen.ModelProfile {
	return gen.ModelProfile{
		Id:                     p.ID,
		Scope:                  gen.ModelProfileScope(p.Scope),
		OwnerUserId:            stringPtrIfNonEmpty(p.OwnerUserID),
		BotId:                  stringPtrIfNonEmpty(p.BotID),
		Slug:                   p.Slug,
		Name:                   p.Name,
		Description:            stringPtrIfNonEmpty(p.Description),
		Instructions:           p.Instructions,
		FallbackModelRef:       p.FallbackModelRef,
		DefaultReasoningEffort: gen.ModelReasoningEffort(p.DefaultReasoningEffort),
		IsDefault:              p.IsDefault,
		LockedByOrg:            p.LockedByOrg,
		Version:                p.Version,
		CreatedAt:              p.CreatedAt.UTC(),
		UpdatedAt:              p.UpdatedAt.UTC(),
	}
}
