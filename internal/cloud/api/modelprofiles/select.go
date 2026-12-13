package modelprofiles

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	minStageTTLSeconds = 10
	maxStageTTLSeconds = 300
	maxTaskExcerptLen  = 4096
)

func validRunOrigin(origin string) bool {
	switch origin {
	case "person", "routine", "outside":
		return true
	default:
		return false
	}
}

// SelectRunModel serves POST /api/v1/bots/{botId}/runs/select (F22 Step 1).
func (h *Handler) SelectRunModel(w http.ResponseWriter, r *http.Request, botId string, params gen.SelectRunModelParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjConversation, authzActWrite, "selectRunModel")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "selectRunModel") {
		return
	}
	if h.selector == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model selector unavailable"))
		return
	}

	botID := strings.TrimSpace(botId)
	if botID == "" {
		h.writeNotFound(w, ctx, principal, "bot", authzActRead, "selectRunModel")
		return
	}
	if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "selectRunModel"); !ok {
		return
	}

	var req gen.SelectRunModelRequest
	if !decodeJSONBody(w, r, maxJSONBodyBytes, &req) {
		return
	}

	rawIdemKey := derefString(params.IdempotencyKey)
	if rawIdemKey == "" {
		rawIdemKey = r.Header.Get(httpx.HeaderIdempotencyKey)
	}

	h.handleSelectCore(w, r, ctx, principal, selectCoreInput{
		op:              "selectRunModel",
		botID:           botID,
		conversationID:  derefString(req.ConversationId),
		selection:       req.Selection,
		promptPayload:   req.PromptPayload,
		taskExcerpt:     derefString(req.TaskExcerpt),
		hints:           req.Hints,
		localCandidates: req.LocalCandidates,
		stagePrompt:     req.StagePrompt,
		stageTTLSeconds: req.StageTtlSeconds,
		idempotencyKey:  rawIdemKey,
	})
}

// SelectInferenceModel serves POST /api/v1/inference/select (F22 Step 1).
func (h *Handler) SelectInferenceModel(w http.ResponseWriter, r *http.Request, params gen.SelectInferenceModelParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjInference, authzActUse, "selectInferenceModel")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "selectInferenceModel") {
		return
	}
	if h.selector == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model selector unavailable"))
		return
	}

	var req gen.SelectInferenceModelRequest
	if !decodeJSONBody(w, r, maxJSONBodyBytes, &req) {
		return
	}

	botID := derefString(req.BotId)
	if botID != "" {
		if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "selectInferenceModel"); !ok {
			return
		}
	}

	rawIdemKey := derefString(params.IdempotencyKey)
	if rawIdemKey == "" {
		rawIdemKey = r.Header.Get(httpx.HeaderIdempotencyKey)
	}

	h.handleSelectCore(w, r, ctx, principal, selectCoreInput{
		op:              "selectInferenceModel",
		botID:           botID,
		conversationID:  derefString(req.ConversationId),
		selection:       req.Selection,
		promptPayload:   req.PromptPayload,
		taskExcerpt:     derefString(req.TaskExcerpt),
		hints:           req.Hints,
		localCandidates: req.LocalCandidates,
		stagePrompt:     req.StagePrompt,
		stageTTLSeconds: req.StageTtlSeconds,
		idempotencyKey:  rawIdemKey,
	})
}

type selectCoreInput struct {
	op              string
	botID           string
	conversationID  string
	selection       *gen.ModelSelection
	promptPayload   *map[string]any
	taskExcerpt     string
	hints           *gen.PromptHints
	localCandidates *[]gen.SelectionCandidate
	stagePrompt     *bool
	stageTTLSeconds *int32
	idempotencyKey  string
}

func (h *Handler) handleSelectCore(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	principal authzenforcer.Principal,
	in selectCoreInput,
) {
	// Validate optional Idempotency-Key and scope it by caller + method + path.
	scopedIdemKey := ""
	if strings.TrimSpace(in.idempotencyKey) != "" {
		trimmed, valid := validateIdempotencyKey(in.idempotencyKey)
		if !valid {
			httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid Idempotency-Key header"))
			return
		}
		scopedIdemKey = scopeIdempotencyKey(principal, r, trimmed)
	}

	if utf8.RuneCountInString(in.taskExcerpt) > maxTaskExcerptLen {
		h.writeValidation(w, ctx, "/task_excerpt", "task_excerpt exceeds maximum length of 4096 characters")
		return
	}

	if in.stageTTLSeconds != nil && (*in.stageTTLSeconds < minStageTTLSeconds || *in.stageTTLSeconds > maxStageTTLSeconds) {
		h.writeValidation(w, ctx, "/stage_ttl_seconds", "stage_ttl_seconds must be between 10 and 300 seconds")
		return
	}

	// Validate existing conversation ownership if provided.
	if in.conversationID != "" && h.conversations != nil {
		conv, err := h.conversations.Get(ctx, in.conversationID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.writeNotFound(w, ctx, principal, authzObjConversation, authzActRead, in.op)
				return
			}
			h.writeError(w, ctx, principal, in.botID, "", in.op, err)
			return
		}
		if conv.AccountID != "" && conv.AccountID != principal.AccountID {
			h.writeNotFound(w, ctx, principal, authzObjConversation, authzActRead, in.op)
			return
		}
		if in.botID != "" && conv.BotID != nil && *conv.BotID != in.botID {
			h.writeNotFound(w, ctx, principal, authzObjConversation, authzActRead, in.op)
			return
		}
		if in.botID == "" && conv.BotID != nil {
			in.botID = *conv.BotID
		}
	}

	sel := modelselect.ModelSelection{
		Mode:            modelselect.SelectionModeCloud,
		ReasoningEffort: modelselect.ReasoningEffortAuto,
	}
	if in.selection != nil {
		sel = genSelectionToPort(*in.selection)
	}
	if err := modelselect.ValidateModelSelection(sel); err != nil {
		h.writeError(w, ctx, principal, in.botID, "", in.op, err)
		return
	}

	// Verify profile_id visibility & bot scope before invoking the selector.
	if sel.Mode == modelselect.SelectionModeProfile && sel.ProfileID != "" && h.profiles != nil {
		prof, ok := h.loadVisibleProfile(w, ctx, principal, sel.ProfileID, in.op)
		if !ok {
			return
		}
		if prof.Scope == modelselect.ProfileScopeBot && in.botID != "" && prof.BotID != "" && prof.BotID != in.botID {
			h.writeError(w, ctx, principal, in.botID, "", in.op, modelselect.ErrModelPolicyViolation)
			return
		}
	}

	callerID, err := actorReceiptID(principal)
	if err != nil {
		h.writeError(w, ctx, principal, in.botID, "", in.op, err)
		return
	}

	localCandidates := genCandidatesToPort(in.localCandidates)
	prep, err := h.prepareSelectionForPolicy(ctx, principal, in.botID, callerID, sel, localCandidates, false)
	if err != nil {
		h.writeError(w, ctx, principal, in.botID, "", in.op, err)
		return
	}

	var promptBytes []byte
	if in.promptPayload != nil && len(*in.promptPayload) > 0 {
		raw, err := json.Marshal(*in.promptPayload)
		if err != nil {
			h.writeValidation(w, ctx, "/prompt_payload", "prompt_payload must be valid JSON")
			return
		}
		promptBytes = raw
	}

	stagePrompt := len(promptBytes) > 0
	if in.stagePrompt != nil {
		stagePrompt = *in.stagePrompt
	}

	var stageTTL time.Duration
	if in.stageTTLSeconds != nil {
		stageTTL = time.Duration(*in.stageTTLSeconds) * time.Second
	}

	selectorBotID := in.botID
	if selectorBotID == "" {
		selectorBotID = "_inference"
	}

	dec, err := h.selector.SelectAndStage(prep.ctx, modelselect.SelectRequest{
		BotID:           selectorBotID,
		ConversationID:  in.conversationID,
		ActorUserID:     callerID,
		ActorRole:       prep.strictestRole,
		Selection:       prep.effectiveSel,
		TaskExcerpt:     in.taskExcerpt,
		PromptPayload:   promptBytes,
		ContentType:     "application/json",
		Hints:           genPromptHintsToPort(in.hints),
		LocalCandidates: localCandidates,
		StagePrompt:     stagePrompt,
		StageTTL:        stageTTL,
		IdempotencyKey:  scopedIdemKey,
	})
	if err != nil {
		h.writeError(w, ctx, principal, in.botID, "", in.op, err)
		return
	}

	dec, err = h.verifyMultiRoleDecision(ctx, prep, dec, localCandidates, callerID, in.botID)
	if err != nil {
		h.writeError(w, ctx, principal, in.botID, "", in.op, err)
		return
	}

	// Persist minted conversation_id when omitted so F22 Step 2A finds it.
	if in.conversationID == "" && dec.ConversationID != "" && in.botID != "" && h.conversations != nil {
		if _, gErr := h.conversations.Get(ctx, dec.ConversationID); errors.Is(gErr, ports.ErrNotFound) {
			botCopy := in.botID
			if putErr := h.conversations.Put(ctx, bots.Conversation{
				ID:        dec.ConversationID,
				AccountID: principal.AccountID,
				BotID:     &botCopy,
				Kind:      "direct",
				CreatedAt: h.clock.Now().UTC(),
			}); putErr != nil && !errors.Is(putErr, ports.ErrConflict) {
				if dec.Staged && h.staged != nil && dec.SelectionID != "" {
					_ = h.staged.Evict(ctx, dec.SelectionID)
				}
				h.writeError(w, ctx, principal, in.botID, "", in.op, putErr)
				return
			}
		} else if gErr != nil {
			if dec.Staged && h.staged != nil && dec.SelectionID != "" {
				_ = h.staged.Evict(ctx, dec.SelectionID)
			}
			h.writeError(w, ctx, principal, in.botID, "", in.op, gErr)
			return
		}
	}

	h.publishSelectionResolved(ctx, principal.AccountID, in.botID, dec)
	h.logOutcome(ctx, principal.AccountID, in.botID, "", in.op, "resolved")

	w.Header().Set(HeaderSelectionID, dec.SelectionID)
	if dec.ConversationID != "" {
		w.Header().Set(HeaderConversationID, dec.ConversationID)
	}
	h.writeJSON(w, http.StatusOK, selectDecisionToGen(dec))
}

// EvictStagedSelection serves DELETE /api/v1/inference/selections/{selectionId}.
func (h *Handler) EvictStagedSelection(w http.ResponseWriter, r *http.Request, selectionId string) {
	ctx, principal, ok := h.enforce(w, r, authzObjInference, authzActUse, "evictStagedSelection")
	if !ok {
		return
	}
	if h.staged == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("staged prompt store unavailable"))
		return
	}

	selID := strings.TrimSpace(selectionId)
	if selID == "" {
		h.writeNotFound(w, ctx, principal, authzObjInference, authzActUse, "evictStagedSelection")
		return
	}

	caller, callerErr := actorReceiptID(principal)
	if callerErr != nil {
		h.writeError(w, ctx, principal, "", "", "evictStagedSelection", callerErr)
		return
	}

	// Enforce tenant & caller ownership isolation before evicting.
	if h.receipts != nil {
		rec, err := h.receipts.Get(ctx, selID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.writeNotFound(w, ctx, principal, authzObjInference, authzActUse, "evictStagedSelection")
				return
			}
			h.writeError(w, ctx, principal, "", "", "evictStagedSelection", err)
			return
		}
		if rec.AccountID != "" && rec.AccountID != principal.AccountID {
			h.writeNotFound(w, ctx, principal, authzObjInference, authzActUse, "evictStagedSelection")
			return
		}
		if rec.ActorUserID != "" && rec.ActorUserID != caller {
			if !h.hasPermission(ctx, principal, authzObjModelPolicy, authzActAdmin) {
				h.writeNotFound(w, ctx, principal, authzObjInference, authzActUse, "evictStagedSelection")
				return
			}
		}
	}

	if err := h.staged.Evict(ctx, selID); err != nil {
		h.writeError(w, ctx, principal, "", "", "evictStagedSelection", err)
		return
	}

	h.logOutcome(ctx, principal.AccountID, "", "", "evictStagedSelection", "evicted")
	h.writeNoContent(w)
}

// CreateConversationRun serves POST /api/v1/bots/{botId}/conversations/{conversationId}/runs (F22 Step 2A).
func (h *Handler) CreateConversationRun(w http.ResponseWriter, r *http.Request, botId string, conversationId string, _ gen.CreateConversationRunParams) {
	ctx, principal, ok := h.enforce(w, r, authzObjConversation, authzActWrite, "createConversationRun")
	if !ok {
		return
	}
	if h.checkTaintMutation(w, r, ctx, principal, "createConversationRun") {
		return
	}

	botID := strings.TrimSpace(botId)
	convID := strings.TrimSpace(conversationId)
	if botID == "" || convID == "" {
		h.writeNotFound(w, ctx, principal, authzObjConversation, authzActRead, "createConversationRun")
		return
	}

	if _, ok := h.verifyBotInTenant(w, ctx, principal, botID, "createConversationRun"); !ok {
		return
	}

	if h.conversations != nil {
		conv, err := h.conversations.Get(ctx, convID)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.writeNotFound(w, ctx, principal, authzObjConversation, authzActRead, "createConversationRun")
				return
			}
			h.writeError(w, ctx, principal, botID, "", "createConversationRun", err)
			return
		}
		if conv.AccountID != "" && conv.AccountID != principal.AccountID {
			h.writeNotFound(w, ctx, principal, authzObjConversation, authzActRead, "createConversationRun")
			return
		}
		if conv.BotID != nil && *conv.BotID != botID {
			h.writeNotFound(w, ctx, principal, authzObjConversation, authzActRead, "createConversationRun")
			return
		}
	}

	var req gen.CreateConversationRunRequest
	if !decodeJSONBody(w, r, maxJSONBodyBytes, &req) {
		return
	}

	selID := derefString(req.SelectionId)
	hasInlinePrompt := req.PromptPayload != nil || (req.Blocks != nil && len(*req.Blocks) > 0) || derefString(req.Text) != ""
	if selID != "" && (req.Selection != nil || hasInlinePrompt) {
		h.writeValidation(w, ctx, "/selection_id", "selection_id is mutually exclusive with inline selection and prompt fields")
		return
	}
	if selID == "" && !hasInlinePrompt {
		h.writeValidation(w, ctx, "/selection_id", "either selection_id or an inline prompt (prompt_payload, blocks, or text) is required")
		return
	}

	origin := "person"
	if req.Origin != nil && strings.TrimSpace(string(*req.Origin)) != "" {
		origin = strings.TrimSpace(string(*req.Origin))
		if !validRunOrigin(origin) {
			h.writeValidation(w, ctx, "/origin", "origin must be one of person, routine, outside")
			return
		}
	}
	parentRun := derefString(req.ParentRun)

	caller, callerErr := actorReceiptID(principal)
	if callerErr != nil {
		h.writeError(w, ctx, principal, botID, "", "createConversationRun", callerErr)
		return
	}

	// Verify receipt ownership (staged path) or profile visibility (inline path)
	// BEFORE entering idempotency replay so another tenant user can never probe
	// or replay cached run responses.
	var (
		inlineBlocks []gen.EventMessageBlock
		inlineSel    modelselect.ModelSelection
	)
	if selID != "" {
		if h.receipts != nil {
			rec, err := h.receipts.Get(ctx, selID)
			if err != nil {
				if errors.Is(err, ports.ErrNotFound) {
					h.writeNotFound(w, ctx, principal, authzObjConversation, authzActWrite, "createConversationRun")
					return
				}
				h.writeError(w, ctx, principal, botID, "", "createConversationRun", err)
				return
			}
			if (rec.AccountID != "" && rec.AccountID != principal.AccountID) ||
				(rec.BotID != "" && rec.BotID != botID) ||
				(rec.ConversationID != "" && rec.ConversationID != convID) ||
				(rec.ActorUserID != "" && rec.ActorUserID != caller) {
				h.writeNotFound(w, ctx, principal, authzObjConversation, authzActWrite, "createConversationRun")
				return
			}
		}
		if h.staged == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("staged prompt store unavailable"))
			return
		}
	} else {
		parsedBlocks, parseErr := extractBlocksFromInlineRequest(req)
		if parseErr != nil {
			h.writeValidation(w, ctx, "/prompt_payload", parseErr.Error())
			return
		}
		inlineBlocks = parsedBlocks

		inlineSel = modelselect.ModelSelection{
			Mode:            modelselect.SelectionModeCloud,
			ReasoningEffort: modelselect.ReasoningEffortAuto,
		}
		if req.Selection != nil {
			inlineSel = genSelectionToPort(*req.Selection)
		}
		if err := modelselect.ValidateModelSelection(inlineSel); err != nil {
			h.writeError(w, ctx, principal, botID, "", "createConversationRun", err)
			return
		}
		if inlineSel.Mode == modelselect.SelectionModeProfile && inlineSel.ProfileID != "" && h.profiles != nil {
			prof, ok := h.loadVisibleProfile(w, ctx, principal, inlineSel.ProfileID, "createConversationRun")
			if !ok {
				return
			}
			if prof.Scope == modelselect.ProfileScopeBot && prof.BotID != "" && prof.BotID != botID {
				h.writeError(w, ctx, principal, botID, "", "createConversationRun", modelselect.ErrModelPolicyViolation)
				return
			}
		}
		if h.selector == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("model selector unavailable"))
			return
		}
	}

	h.runWithIdempotency(w, r, ctx, principal, func(w http.ResponseWriter, r *http.Request) {
		type runPin struct {
			SelectionID     string
			SelectionMode   modelselect.SelectionMode
			ProfileID       string
			ResolvedModel   string
			ReasoningEffort modelselect.ReasoningEffort
		}
		var pin runPin
		var blocks []gen.EventMessageBlock

		if selID != "" {
			consumed, err := h.staged.Consume(ctx, modelselect.StageConsumeRequest{
				SelectionID:    selID,
				ConversationID: convID,
				ActorUserID:    caller,
			})
			if err != nil {
				h.writeError(w, ctx, principal, botID, "", "createConversationRun", err)
				return
			}
			if consumed.BotID != "" && consumed.BotID != botID {
				h.writeNotFound(w, ctx, principal, authzObjConversation, authzActWrite, "createConversationRun")
				return
			}
			parsedBlocks, parseErr := extractBlocksFromStagedPayload(consumed.PromptPayload)
			if parseErr != nil {
				h.writeValidation(w, ctx, "/selection_id", parseErr.Error())
				return
			}
			blocks = parsedBlocks
			pin = runPin{
				SelectionID:     consumed.SelectionID,
				SelectionMode:   consumed.ModeRequested,
				ProfileID:       consumed.ProfileID,
				ResolvedModel:   consumed.ResolvedTarget,
				ReasoningEffort: consumed.ReasoningEffort,
			}
		} else {
			blocks = inlineBlocks
			localCandidates := genCandidatesToPort(req.LocalCandidates)
			prep, prepErr := h.prepareSelectionForPolicy(ctx, principal, botID, caller, inlineSel, localCandidates, false)
			if prepErr != nil {
				h.writeError(w, ctx, principal, botID, "", "createConversationRun", prepErr)
				return
			}

			dec, err := h.selector.SelectAndStage(prep.ctx, modelselect.SelectRequest{
				BotID:           botID,
				ConversationID:  convID,
				ActorUserID:     caller,
				ActorRole:       prep.strictestRole,
				Selection:       prep.effectiveSel,
				TaskExcerpt:     excerptFromBlocks(blocks),
				Hints:           genPromptHintsToPort(req.Hints),
				LocalCandidates: localCandidates,
				StagePrompt:     false,
			})
			if err != nil {
				h.writeError(w, ctx, principal, botID, "", "createConversationRun", err)
				return
			}
			dec, err = h.verifyMultiRoleDecision(ctx, prep, dec, localCandidates, caller, botID)
			if err != nil {
				h.writeError(w, ctx, principal, botID, "", "createConversationRun", err)
				return
			}
			h.publishSelectionResolved(ctx, principal.AccountID, botID, dec)
			pin = runPin{
				SelectionID:     dec.SelectionID,
				SelectionMode:   dec.ModeRequested,
				ProfileID:       dec.ProfileID,
				ResolvedModel:   dec.Target,
				ReasoningEffort: dec.ReasoningEffort,
			}
		}

		now := h.clock.Now().UTC()
		runID := h.newULID()
		msgID := h.newULID()

		blocksJSON, err := json.Marshal(blocks)
		if err != nil {
			h.writeError(w, ctx, principal, botID, runID, "createConversationRun", err)
			return
		}

		if h.messages != nil {
			runIDCopy := runID
			msgRec := bots.Message{
				ID:             msgID,
				AccountID:      principal.AccountID,
				ConversationID: convID,
				Role:           "user",
				Blocks:         bots.JSON(blocksJSON),
				RunID:          &runIDCopy,
				CreatedAt:      now,
			}
			if err := h.messages.Put(ctx, msgRec); err != nil {
				h.writeError(w, ctx, principal, botID, runID, "createConversationRun", err)
				return
			}
		}

		usageMap := map[string]any{
			"selection_id":     pin.SelectionID,
			"selection_mode":   string(pin.SelectionMode),
			"resolved_model":   pin.ResolvedModel,
			"reasoning_effort": string(pin.ReasoningEffort),
		}
		if pin.ProfileID != "" {
			usageMap["profile_id"] = pin.ProfileID
		}
		usageBytes, _ := json.Marshal(usageMap)
		usageJSON := bots.JSON(usageBytes)

		runRec := bots.Run{
			ID:             runID,
			AccountID:      principal.AccountID,
			BotID:          botID,
			ConversationID: convID,
			Origin:         origin,
			Status:         "queued",
			Fence:          1,
			Usage:          &usageJSON,
			StartedAt:      now,
		}
		if parentRun != "" {
			p := parentRun
			runRec.ParentRun = &p
		}

		if h.runs != nil {
			if err := h.runs.Put(ctx, runRec); err != nil {
				h.writeError(w, ctx, principal, botID, runID, "createConversationRun", err)
				return
			}
		}

		if h.receipts != nil && pin.SelectionID != "" {
			if attachErr := h.receipts.AttachRun(ctx, pin.SelectionID, runID); attachErr != nil && !errors.Is(attachErr, ports.ErrNotFound) {
				h.logOutcome(ctx, principal.AccountID, botID, runID, "createConversationRun", "attach_run_error")
			}
		}

		// Deliver to online paired device or enqueue durable offline command.
		status := http.StatusOK
		if deviceID := h.resolveTargetDevice(ctx, botID); deviceID != "" {
			delivered := false
			if h.forwarder != nil {
				fwdBody, _ := json.Marshal(map[string]any{
					"run_id":           runID,
					"message_id":       msgID,
					"blocks":           blocks,
					"origin":           origin,
					"selection_id":     pin.SelectionID,
					"selection_mode":   string(pin.SelectionMode),
					"profile_id":       pin.ProfileID,
					"resolved_model":   pin.ResolvedModel,
					"reasoning_effort": string(pin.ReasoningEffort),
				})
				if fwdReq, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, "/api/v1/bots/"+botID+"/conversations/"+convID+"/runs", bytes.NewReader(fwdBody)); reqErr == nil {
					fwdReq.Header.Set("Content-Type", "application/json")
					fwdReq.Header.Set(HeaderRunID, runID)
					fwdReq.Header.Set(HeaderMessageID, msgID)
					if pin.SelectionID != "" {
						fwdReq.Header.Set(HeaderSelectionID, pin.SelectionID)
					}
					recW := newBufferedResponseWriter()
					if fwdErr := h.forwarder.Forward(recW, fwdReq, deviceID); fwdErr == nil && recW.status >= 200 && recW.status < 300 {
						delivered = true
					}
				}
			}
			if !delivered && h.commands != nil {
				cmdPayload, _ := json.Marshal(map[string]any{
					"run_id":           runID,
					"message_id":       msgID,
					"bot_id":           botID,
					"conversation_id":  convID,
					"origin":           origin,
					"blocks":           blocks,
					"selection_id":     pin.SelectionID,
					"selection_mode":   string(pin.SelectionMode),
					"profile_id":       pin.ProfileID,
					"resolved_model":   pin.ResolvedModel,
					"reasoning_effort": string(pin.ReasoningEffort),
				})
				cmd, cErr := h.commands.Enqueue(ctx, deviceID, CommandTypeConversationRunCreate, cmdPayload)
				if cErr != nil {
					h.writeError(w, ctx, principal, botID, runID, "createConversationRun", cErr)
					return
				}
				w.Header().Set(HeaderCommandID, fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq))
				w.Header().Set(HeaderQueued, "true")
				status = http.StatusAccepted
			}
		}

		genRun := runToGen(runRec, pin.SelectionID, pin.SelectionMode, pin.ProfileID, pin.ResolvedModel, pin.ReasoningEffort)
		w.Header().Set(HeaderRunID, runID)
		w.Header().Set(HeaderMessageID, msgID)
		if pin.SelectionID != "" {
			w.Header().Set(HeaderSelectionID, pin.SelectionID)
		}
		h.logOutcome(ctx, principal.AccountID, botID, runID, "createConversationRun", "created")
		h.writeJSON(w, status, genRun)
	})
}

func (h *Handler) resolveTargetDevice(ctx context.Context, botID string) string {
	if h.deviceResolver != nil {
		if devID, ok, err := h.deviceResolver.ResolveBotDevice(ctx, botID); err == nil && ok {
			return strings.TrimSpace(devID)
		}
	}
	if h.botLeases != nil {
		if lease, err := h.botLeases.Get(ctx, botID); err == nil && strings.TrimSpace(lease.DeviceID) != "" {
			return strings.TrimSpace(lease.DeviceID)
		}
	}
	return ""
}

func genSelectionToPort(s gen.ModelSelection) modelselect.ModelSelection {
	out := modelselect.ModelSelection{
		Mode:        modelselect.SelectionMode(strings.TrimSpace(string(s.Mode))),
		ProfileID:   derefString(s.ProfileId),
		ProfileText: "",
		ModelRef:    derefString(s.ModelRef),
	}
	if s.ProfileText != nil {
		out.ProfileText = *s.ProfileText
	}
	if s.ReasoningEffort != nil {
		out.ReasoningEffort = modelselect.ReasoningEffort(strings.TrimSpace(string(*s.ReasoningEffort)))
	}
	return out
}

func genPromptHintsToPort(h *gen.PromptHints) modelselect.PromptHints {
	if h == nil {
		return modelselect.PromptHints{}
	}
	out := modelselect.PromptHints{}
	if h.ApproxTokens != nil {
		out.ApproxTokens = int(*h.ApproxTokens)
	}
	if h.AttachmentCount != nil {
		out.AttachmentCount = int(*h.AttachmentCount)
	}
	if h.HasImages != nil {
		out.HasImages = *h.HasImages
	}
	if h.RequiresTools != nil {
		out.RequiresTools = *h.RequiresTools
	}
	if h.RequiresVision != nil {
		out.RequiresVision = *h.RequiresVision
	}
	if h.RecentTurnCount != nil {
		out.RecentTurnCount = int(*h.RecentTurnCount)
	}
	return out
}

func genCandidatesToPort(in *[]gen.SelectionCandidate) []modelselect.SelectionCandidate {
	if in == nil || len(*in) == 0 {
		return nil
	}
	out := make([]modelselect.SelectionCandidate, 0, len(*in))
	for _, c := range *in {
		item := modelselect.SelectionCandidate{
			Ref:         strings.TrimSpace(c.ModelRef),
			Scope:       modelselect.ProviderScope(strings.TrimSpace(string(c.ProviderScope))),
			Provider:    strings.TrimSpace(c.Provider),
			Model:       strings.TrimSpace(c.ModelId),
			DisplayName: derefString(c.DisplayName),
			CostTier:    modelselect.CostTier(strings.TrimSpace(string(c.CostTier))),
		}
		if c.Aliases != nil {
			item.Aliases = slices.Clone(*c.Aliases)
		}
		if c.ContextWindow != nil {
			item.ContextWindow = int(*c.ContextWindow)
		}
		if c.SupportsTools != nil {
			item.SupportsTools = *c.SupportsTools
		}
		if c.SupportsVision != nil {
			item.SupportsVision = *c.SupportsVision
		}
		if c.SupportsReasoningEffort != nil {
			item.SupportsReasoningEffort = *c.SupportsReasoningEffort
		}
		if c.RouterEligible != nil {
			item.RouterEligible = *c.RouterEligible
		}
		out = append(out, item)
	}
	return out
}

func selectDecisionToGen(d modelselect.SelectDecision) gen.SelectDecision {
	latency := int32(d.RouterLatencyMS)
	var complexity *gen.ModelComplexity
	if d.Complexity != "" {
		c := gen.ModelComplexity(d.Complexity)
		complexity = &c
	}
	var expiresAt *time.Time
	if d.ExpiresAt != nil {
		t := d.ExpiresAt.UTC()
		expiresAt = &t
	}
	return gen.SelectDecision{
		SelectionId:     d.SelectionID,
		ConversationId:  stringPtrIfNonEmpty(d.ConversationID),
		ModeRequested:   gen.ModelRoutingMode(d.ModeRequested),
		ProfileId:       stringPtrIfNonEmpty(d.ProfileID),
		ResolvedTarget:  d.Target,
		ProviderScope:   gen.ModelProviderScope(d.ProviderScope),
		Provider:        stringPtrIfNonEmpty(d.Provider),
		ModelId:         stringPtrIfNonEmpty(d.ModelID),
		ReasoningEffort: gen.ModelReasoningEffort(d.ReasoningEffort),
		Complexity:      complexity,
		RationaleShort:  stringPtrIfNonEmpty(d.RationaleShort),
		DecisionSource:  gen.ModelDecisionSource(d.DecisionSource),
		RouterLatencyMs: &latency,
		Staged:          d.Staged,
		StageExpiresAt:  expiresAt,
	}
}

func runToGen(
	r bots.Run,
	selectionID string,
	selectionMode modelselect.SelectionMode,
	profileID string,
	resolvedModel string,
	effort modelselect.ReasoningEffort,
) gen.Run {
	id := r.ID
	botID := r.BotID
	convID := r.ConversationID
	origin := r.Origin
	status := r.Status
	fence := r.Fence
	startedAt := r.StartedAt.UTC()

	out := gen.Run{
		Id:             &id,
		BotId:          &botID,
		ConversationId: &convID,
		Origin:         &origin,
		ParentRun:      r.ParentRun,
		Status:         &status,
		Fence:          &fence,
		StartedAt:      &startedAt,
		EndedAt:        r.EndedAt,
	}
	if r.Usage != nil && len(*r.Usage) > 0 {
		var u any
		if err := json.Unmarshal(*r.Usage, &u); err == nil {
			out.Usage = &u
		}
	}
	if selectionID != "" {
		s := selectionID
		out.SelectionId = &s
	}
	if selectionMode != "" {
		m := string(selectionMode)
		out.SelectionMode = &m
	}
	if profileID != "" {
		p := profileID
		out.ProfileId = &p
	}
	if resolvedModel != "" {
		rm := resolvedModel
		out.ResolvedModel = &rm
	}
	if effort != "" {
		e := string(effort)
		out.ReasoningEffort = &e
	}
	return out
}

func extractBlocksFromStagedPayload(payload []byte) ([]gen.EventMessageBlock, error) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil, errors.New("staged prompt payload is empty")
	}
	var m map[string]any
	if err := json.Unmarshal(trimmed, &m); err != nil || m == nil {
		return []gen.EventMessageBlock{{Kind: "text", Text: string(trimmed)}}, nil
	}
	return extractBlocksFromMap(m)
}

func extractBlocksFromInlineRequest(req gen.CreateConversationRunRequest) ([]gen.EventMessageBlock, error) {
	if req.Blocks != nil && len(*req.Blocks) > 0 {
		out := make([]gen.EventMessageBlock, 0, len(*req.Blocks))
		for _, b := range *req.Blocks {
			kind := strings.TrimSpace(b.Kind)
			if kind == "" {
				return nil, errors.New("each message block must specify kind")
			}
			out = append(out, gen.EventMessageBlock{
				Kind:     kind,
				Text:     derefString(b.Text),
				Ref:      derefString(b.Ref),
				MIMEType: derefString(b.MimeType),
			})
		}
		return out, nil
	}
	if txt := derefString(req.Text); txt != "" {
		return []gen.EventMessageBlock{{Kind: "text", Text: txt}}, nil
	}
	if req.PromptPayload != nil {
		return extractBlocksFromMap(*req.PromptPayload)
	}
	return nil, errors.New("inline run requires blocks, text, or prompt_payload")
}

func extractBlocksFromMap(m map[string]any) ([]gen.EventMessageBlock, error) {
	if rawBlocks, ok := m["blocks"].([]any); ok && len(rawBlocks) > 0 {
		out := make([]gen.EventMessageBlock, 0, len(rawBlocks))
		for _, item := range rawBlocks {
			bm, ok := item.(map[string]any)
			if !ok {
				continue
			}
			kind, _ := bm["kind"].(string)
			kind = strings.TrimSpace(kind)
			if kind == "" {
				kind = "text"
			}
			text, _ := bm["text"].(string)
			ref, _ := bm["ref"].(string)
			mimeType, _ := bm["mime_type"].(string)
			out = append(out, gen.EventMessageBlock{
				Kind:     kind,
				Text:     text,
				Ref:      ref,
				MIMEType: mimeType,
			})
		}
		if len(out) > 0 {
			return out, nil
		}
	}
	if txt, ok := m["text"].(string); ok && strings.TrimSpace(txt) != "" {
		return []gen.EventMessageBlock{{Kind: "text", Text: txt}}, nil
	}
	if content, ok := m["content"].(string); ok && strings.TrimSpace(content) != "" {
		return []gen.EventMessageBlock{{Kind: "text", Text: content}}, nil
	}
	if msgs, ok := m["messages"].([]any); ok && len(msgs) > 0 {
		for i := len(msgs) - 1; i >= 0; i-- {
			mm, ok := msgs[i].(map[string]any)
			if !ok {
				continue
			}
			if c, ok := mm["content"].(string); ok && strings.TrimSpace(c) != "" {
				return []gen.EventMessageBlock{{Kind: "text", Text: c}}, nil
			}
		}
	}
	return nil, errors.New("prompt payload contains no extractable text or blocks")
}

func excerptFromBlocks(blocks []gen.EventMessageBlock) string {
	var parts []string
	for _, b := range blocks {
		if t := strings.TrimSpace(b.Text); t != "" {
			parts = append(parts, t)
		}
	}
	joined := strings.Join(parts, "\n")
	if len(joined) > 512 {
		return joined[:512]
	}
	return joined
}

type bufferedResponseWriter struct {
	header http.Header
	status int
	buf    bytes.Buffer
}

func newBufferedResponseWriter() *bufferedResponseWriter {
	return &bufferedResponseWriter{
		header: make(http.Header),
		status: http.StatusOK,
	}
}

func (b *bufferedResponseWriter) Header() http.Header { return b.header }

func (b *bufferedResponseWriter) WriteHeader(code int) { b.status = code }

func (b *bufferedResponseWriter) Write(p []byte) (int, error) { return b.buf.Write(p) }
