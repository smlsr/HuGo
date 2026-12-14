// Package conversations implements the five HUGO Cloud API conversation
// operations (API-CONVERSATIONS + CR-010 model-selection overlay):
//   - GET  /api/v1/bots/{botId}/conversations
//   - POST /api/v1/bots/{botId}/conversations
//   - GET  /api/v1/conversations/{conversationId}
//   - GET  /api/v1/conversations/{conversationId}/messages
//   - POST /api/v1/conversations/{conversationId}/messages
//
// All authorization goes through internal/authz/enforcer (no role checks in
// code), all storage depends on pkg/ports interfaces, and all HTTP errors use
// RFC 9457 application/problem+json via internal/httpx.
package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	// HeaderCommandID carries the queued command ULID on 202 Accepted responses.
	HeaderCommandID = "X-Hugo-Command-Id"

	// HeaderConversationID carries the cloud-assigned conversation ULID when
	// forwarding live requests from hugo-cloud to hugod.
	HeaderConversationID = "X-Hugo-Conversation-Id"

	// HeaderRunID carries the created run ULID on SendMessage responses.
	HeaderRunID = "X-Hugo-Run-Id"

	// HeaderMessageID carries the persisted message ULID on SendMessage responses.
	HeaderMessageID = "X-Hugo-Message-Id"

	// HeaderSelectionID carries the CR-010 model selection receipt ULID when
	// resolved or consumed during createConversation / sendMessage.
	HeaderSelectionID = "X-Hugo-Selection-Id"

	// HeaderForwardProbe marks read-only pre-flight reachability probes sent
	// through ports.Forwarder before mutating cloud state or consuming staged prompts.
	HeaderForwardProbe = "X-Hugo-Forward-Probe"

	// Problem codes for CR-010 model selection and stage lifecycle errors.
	CodeStageExpired          = "stage_expired"
	CodeStageAlreadyConsumed  = "stage_already_consumed"
	CodeModelPolicyViolation  = "model_policy_violation"
	CodeModelNotAllowed       = "model_not_allowed"
	CodeProfileLocked         = "profile_locked"
	CodeStagePayloadTooLarge  = "stage_payload_too_large"
	maxRequestBodyBytes       = 1 << 20
	maxConversationTitleRunes = 256
	maxIDLen                  = 128
)

var validConversationKinds = map[string]struct{}{
	"direct":  {},
	"channel": {},
	"thread":  {},
	"routine": {},
}

var validMessageRoles = map[string]struct{}{
	"user":      {},
	"assistant": {},
	"system":    {},
	"tool":      {},
}

// RunSelectionPin captures the CR-010 model selection metadata pinned onto a run.
type RunSelectionPin struct {
	SelectionID     string                      `json:"selection_id,omitempty"`
	SelectionMode   modelselect.SelectionMode   `json:"selection_mode,omitempty"`
	ProfileID       string                      `json:"profile_id,omitempty"`
	ResolvedModel   string                      `json:"resolved_model,omitempty"`
	ReasoningEffort modelselect.ReasoningEffort `json:"reasoning_effort,omitempty"`
}

// IsZero reports whether pin has no populated selection metadata.
func (p RunSelectionPin) IsZero() bool {
	return p.SelectionID == "" && p.ResolvedModel == "" && p.ReasoningEffort == "" && p.SelectionMode == "" && p.ProfileID == ""
}

// ActiveSelectionStore persists per-conversation CR-010 active_selection state
// scoped by (account_id, conversation_id).
type ActiveSelectionStore interface {
	GetActiveSelection(ctx context.Context, conversationID string) (modelselect.ModelSelection, bool, error)
	SetActiveSelection(ctx context.Context, conversationID string, sel modelselect.ModelSelection) error
	DeleteActiveSelection(ctx context.Context, conversationID string) error
}

// RunSelectionStore persists CR-010 pinned run selection metadata scoped by
// (account_id, run_id) in addition to embedding it in runs.usage.
type RunSelectionStore interface {
	GetRunSelection(ctx context.Context, runID string) (RunSelectionPin, bool, error)
	SetRunSelection(ctx context.Context, runID string, pin RunSelectionPin) error
}

// MemorySelectionStore is a concurrency-safe, tenant-scoped in-memory
// implementation of ActiveSelectionStore and RunSelectionStore.
type MemorySelectionStore struct {
	mu      sync.RWMutex
	convSel map[string]map[string]modelselect.ModelSelection
	runPins map[string]map[string]RunSelectionPin
}

// NewMemorySelectionStore constructs an empty tenant-scoped MemorySelectionStore.
func NewMemorySelectionStore() *MemorySelectionStore {
	return &MemorySelectionStore{
		convSel: make(map[string]map[string]modelselect.ModelSelection),
		runPins: make(map[string]map[string]RunSelectionPin),
	}
}

// GetActiveSelection reads the active_selection for conversationID in the caller's account.
func (s *MemorySelectionStore) GetActiveSelection(ctx context.Context, conversationID string) (modelselect.ModelSelection, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return modelselect.ModelSelection{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	sel, ok := s.convSel[acct][conversationID]
	return sel, ok, nil
}

// SetActiveSelection stores active_selection for conversationID in the caller's account.
func (s *MemorySelectionStore) SetActiveSelection(ctx context.Context, conversationID string, sel modelselect.ModelSelection) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.convSel[acct] == nil {
		s.convSel[acct] = make(map[string]modelselect.ModelSelection)
	}
	s.convSel[acct][conversationID] = sel
	return nil
}

// DeleteActiveSelection removes active_selection for conversationID in the caller's account.
func (s *MemorySelectionStore) DeleteActiveSelection(ctx context.Context, conversationID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.convSel[acct]; m != nil {
		delete(m, conversationID)
	}
	return nil
}

// GetRunSelection returns the pinned CR-010 selection metadata for runID in the caller's account.
func (s *MemorySelectionStore) GetRunSelection(ctx context.Context, runID string) (RunSelectionPin, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return RunSelectionPin{}, false, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	pin, ok := s.runPins[acct][runID]
	return pin, ok, nil
}

// SetRunSelection pins CR-010 selection metadata for runID in the caller's account.
func (s *MemorySelectionStore) SetRunSelection(ctx context.Context, runID string, pin RunSelectionPin) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runPins[acct] == nil {
		s.runPins[acct] = make(map[string]RunSelectionPin)
	}
	s.runPins[acct][runID] = pin
	return nil
}

// DeviceResolver resolves the target device ID for a bot when forwarding live
// requests or queueing offline commands (F4 Sync).
type DeviceResolver interface {
	ResolveBotDevice(ctx context.Context, botID string) (deviceID string, ok bool, err error)
}

// DeviceResolverFunc adapts a plain function to DeviceResolver.
type DeviceResolverFunc func(ctx context.Context, botID string) (string, bool, error)

// ResolveBotDevice invokes f.
func (f DeviceResolverFunc) ResolveBotDevice(ctx context.Context, botID string) (string, bool, error) {
	return f(ctx, botID)
}

// CloudRunExecutor executes bot runs asynchronously inside hugo-cloud when
// placement="cloud" or when no host/companion tunnel is connected outside
// local/test environments (CR-024).
type CloudRunExecutor interface {
	ShouldExecute(bot bots.Bot, deviceOnline bool) bool
	EnqueueRun(ctx context.Context, bot bots.Bot, conv bots.Conversation, run bots.Run, resolvedModel string) error
}

// Config configures the cloud conversations API Handler.
type Config struct {
	Bots          ports.BotRepo[bots.Bot]
	Conversations ports.ConversationRepo[bots.Conversation]
	Messages      ports.MessageRepo[bots.Message]
	Runs          ports.RunRepo[bots.Run]
	Tx            ports.Tx
	Clock         ports.Clock
	Logger        *slog.Logger

	// Authorization & refusal auditing.
	Enforcer *authzenforcer.Enforcer
	Auditor  authzenforcer.AuditRecorder

	// Optional sync/remote delivery ports (F4).
	Forwarder      ports.Forwarder
	Commands       ports.Commands
	DeviceResolver DeviceResolver
	Bus            ports.Bus

	// Optional server-side cloud run executor (CR-024).
	CloudExecutor CloudRunExecutor

	// Optional CR-010 model selection ports.
	Selector         modelselect.ModelSelector
	StagedPrompts    modelselect.StagedPromptStore
	Receipts         modelselect.SelectionReceiptRepo
	ActiveSelections ActiveSelectionStore
	RunSelections    RunSelectionStore

	// Optional local-mode hook invoked after persisting a user message + run.
	OnRunQueued func(ctx context.Context, run bots.Run, pin RunSelectionPin) error

	// LocalMode skips Casbin enforcer checks when serving direct owner-local
	// hugod requests without cloud JWT middleware.
	LocalMode bool
}

// Handler serves the 5 conversation endpoints defined in
// api/openapi/paths/conversations.yaml.
type Handler struct {
	bots             ports.BotRepo[bots.Bot]
	conversations    ports.ConversationRepo[bots.Conversation]
	messages         ports.MessageRepo[bots.Message]
	runs             ports.RunRepo[bots.Run]
	tx               ports.Tx
	clock            ports.Clock
	logger           *slog.Logger
	enforcer         *authzenforcer.Enforcer
	auditor          authzenforcer.AuditRecorder
	forwarder        ports.Forwarder
	commands         ports.Commands
	deviceResolver   DeviceResolver
	bus              ports.Bus
	cloudExecutor    CloudRunExecutor
	selector         modelselect.ModelSelector
	stagedPrompts    modelselect.StagedPromptStore
	receipts         modelselect.SelectionReceiptRepo
	activeSelections ActiveSelectionStore
	runSelections    RunSelectionStore
	onRunQueued      func(ctx context.Context, run bots.Run, pin RunSelectionPin) error
	localMode        bool
}

// NewHandler constructs a Handler from cfg.
// In cloud mode (LocalMode == false), a non-nil Casbin Enforcer is required
// so authorization always fails closed.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Bots == nil || cfg.Conversations == nil || cfg.Messages == nil || cfg.Runs == nil {
		return nil, fmt.Errorf("%w: conversations handler requires bots, conversations, messages, and runs repos", ports.ErrInvalidInput)
	}
	if !cfg.LocalMode && cfg.Enforcer == nil {
		return nil, fmt.Errorf("%w: conversations handler requires a Casbin enforcer in cloud mode", ports.ErrInvalidInput)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	selStore := cfg.ActiveSelections
	runStore := cfg.RunSelections
	if selStore == nil || runStore == nil {
		mem := NewMemorySelectionStore()
		if selStore == nil {
			selStore = mem
		}
		if runStore == nil {
			runStore = mem
		}
	}
	return &Handler{
		bots:             cfg.Bots,
		conversations:    cfg.Conversations,
		messages:         cfg.Messages,
		runs:             cfg.Runs,
		tx:               cfg.Tx,
		clock:            clk,
		logger:           cfg.Logger,
		enforcer:         cfg.Enforcer,
		auditor:          cfg.Auditor,
		forwarder:        cfg.Forwarder,
		commands:         cfg.Commands,
		deviceResolver:   cfg.DeviceResolver,
		bus:              cfg.Bus,
		cloudExecutor:    cfg.CloudExecutor,
		selector:         cfg.Selector,
		stagedPrompts:    cfg.StagedPrompts,
		receipts:         cfg.Receipts,
		activeSelections: selStore,
		runSelections:    runStore,
		onRunQueued:      cfg.OnRunQueued,
		localMode:        cfg.LocalMode,
	}, nil
}

// ActiveSelections exposes the handler's active_selection store for diagnostics/tests.
func (h *Handler) ActiveSelections() ActiveSelectionStore { return h.activeSelections }

// RunSelections exposes the handler's run selection pin store for diagnostics/tests.
func (h *Handler) RunSelections() RunSelectionStore { return h.runSelections }

// ListConversations implements GET /api/v1/bots/{botId}/conversations.
func (h *Handler) ListConversations(w http.ResponseWriter, r *http.Request, botId string, params gen.ListConversationsParams) {
	ctx, principal, ok := h.authorize(w, r, "read", "listConversations")
	if !ok {
		return
	}

	id := strings.TrimSpace(botId)
	if id == "" {
		writeFieldError(w, ctx, "/botId", "botId is required")
		return
	}

	if _, err := h.bots.Get(ctx, id); err != nil {
		h.handleLookupError(w, r, principal, "read", "listConversations", id, err)
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	opts := pageParams.ListOpts(map[string]string{"bot_id": id})
	if params.Cursor != nil && strings.TrimSpace(*params.Cursor) != "" {
		opts.Cursor = strings.TrimSpace(*params.Cursor)
	}
	if params.Limit != nil && *params.Limit > 0 {
		opts.Limit = httpx.NormalizeLimit(*params.Limit)
	}

	page, err := h.conversations.List(ctx, opts)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.Conversation, 0, len(page.Items))
	for _, conv := range page.Items {
		items = append(items, h.conversationToGen(ctx, conv))
	}
	httpx.WriteNextLink(w, r, page.NextCursor)
	buildinfo.WriteHealthHeader(w)

	var resp gen.ListConversations200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, id, "", "ok", "listConversations", http.StatusOK)
	_ = resp.VisitListConversationsResponse(w)
}

// CreateConversation implements POST /api/v1/bots/{botId}/conversations.
func (h *Handler) CreateConversation(w http.ResponseWriter, r *http.Request, botId string, _ gen.CreateConversationParams) {
	ctx, principal, ok := h.authorize(w, r, "write", "createConversation")
	if !ok {
		return
	}

	id := strings.TrimSpace(botId)
	if id == "" {
		writeFieldError(w, ctx, "/botId", "botId is required")
		return
	}

	bot, err := h.bots.Get(ctx, id)
	if err != nil {
		h.handleLookupError(w, r, principal, "write", "createConversation", id, err)
		return
	}

	body, ok := decodeJSONMap(w, r)
	if !ok {
		return
	}

	parsed, fieldErr := parseCreateConversationBody(body)
	if fieldErr != nil {
		writeFieldError(w, ctx, fieldErr.Field, fieldErr.Message)
		return
	}

	if parsed.ParentID != "" {
		if _, pErr := h.conversations.Get(ctx, parsed.ParentID); pErr != nil {
			h.handleLookupError(w, r, principal, "write", "createConversation", id, pErr)
			return
		}
	}

	convID := parsed.ID
	if h.localMode {
		if hdrID := strings.TrimSpace(r.Header.Get(HeaderConversationID)); hdrID != "" && len(hdrID) <= maxIDLen {
			convID = hdrID
		} else if convID == "" {
			if rawID, ok := body["conversation_id"].(string); ok {
				if trimmed := strings.TrimSpace(rawID); trimmed != "" && len(trimmed) <= maxIDLen {
					convID = trimmed
				}
			}
		}
	}
	if convID == "" {
		convID = bots.NewULID(h.clock)
	}

	// Pre-flight check target device reachability BEFORE consuming staged
	// selection_id or persisting DB rows so unrouteable offline bots fail 503
	// cleanly with zero side effects.
	plan, handledPreflight := h.preflightRemoteDelivery(w, r, ctx, principal, bot, "createConversation")
	if handledPreflight {
		return
	}

	selResult, consumedStaged, handled := h.resolveConversationSelection(w, r, ctx, principal, bot.ID, convID, parsed.SelectionID, parsed.HasSelection, parsed.Selection, "createConversation")
	if handled {
		return
	}

	now := h.clock.Now().UTC()
	botIDCopy := bot.ID
	rec := bots.Conversation{
		ID:        convID,
		AccountID: principal.AccountID,
		BotID:     &botIDCopy,
		Kind:      parsed.Kind,
		CreatedAt: now,
	}
	if parsed.Title != "" {
		t := parsed.Title
		rec.Title = &t
	}
	if parsed.ChannelID != "" {
		c := parsed.ChannelID
		rec.ChannelID = &c
	}
	if parsed.ParentID != "" {
		p := parsed.ParentID
		rec.ParentID = &p
	}

	cmdPayload := CreateConversationCommandPayload{
		ConversationID:  rec.ID,
		BotID:           bot.ID,
		Kind:            rec.Kind,
		Title:           parsed.Title,
		ChannelID:       parsed.ChannelID,
		ParentID:        parsed.ParentID,
		ActiveSelection: selResult.activeSelectionPtr(),
		CreatedAt:       now,
	}
	var cmdRaw []byte
	if plan.mode == remoteDeliveryQueue || (plan.mode == remoteDeliveryOnline && h.commands != nil) {
		var mErr error
		cmdRaw, mErr = json.Marshal(cmdPayload)
		if mErr != nil {
			h.restoreStagedPrompt(ctx, consumedStaged)
			httpx.FromError(w, r, mErr)
			return
		}
	}

	// Validate repository invariants (ChannelID ownership, cross-tenant ID
	// collisions) and commit cloud rows BEFORE enqueuing offline commands (which
	// use a separate store/transaction context and would deadlock single-conn
	// SQLite if nested inside bots.Store.InTx) or dispatching live forwards.
	var existedBefore bool
	var priorConv bots.Conversation
	var hadPriorActiveSel bool
	var priorActiveSel modelselect.ModelSelection
	if parsed.ID != "" {
		if existing, gErr := h.conversations.Get(ctx, rec.ID); gErr == nil {
			existedBefore = true
			priorConv = existing
			if selResult.HasActiveSelection && h.activeSelections != nil {
				if prevSel, found, sErr := h.activeSelections.GetActiveSelection(ctx, rec.ID); sErr == nil && found {
					hadPriorActiveSel = true
					priorActiveSel = prevSel
				}
			}
		}
	}

	var cmdID string
	queued := plan.mode == remoteDeliveryQueue
	persist := func(txCtx context.Context) error {
		if err := h.conversations.Put(txCtx, rec); err != nil {
			return err
		}
		if selResult.HasActiveSelection && h.activeSelections != nil {
			if err := h.activeSelections.SetActiveSelection(txCtx, rec.ID, selResult.ActiveSelection); err != nil {
				return err
			}
		}
		return nil
	}
	if err := h.inTx(ctx, persist); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		h.restoreStagedPrompt(cleanupCtx, consumedStaged)
		if errors.Is(err, ports.ErrNotFound) {
			h.handleLookupError(w, r, principal, "write", "createConversation", bot.ID, err)
			return
		}
		httpx.FromError(w, r, err)
		return
	}

	if plan.mode == remoteDeliveryQueue {
		cmd, eErr := h.commands.Enqueue(ctx, plan.deviceID, CommandKindCreateConversation, cmdRaw)
		if eErr != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if cErr := h.inTx(cleanupCtx, func(txCtx context.Context) error {
				var dbErr error
				if existedBefore {
					dbErr = h.conversations.Put(txCtx, priorConv)
				} else {
					dbErr = h.conversations.Delete(txCtx, rec.ID)
				}
				var selErr error
				if selResult.HasActiveSelection && h.activeSelections != nil {
					if existedBefore && hadPriorActiveSel {
						selErr = h.activeSelections.SetActiveSelection(txCtx, rec.ID, priorActiveSel)
					} else {
						selErr = h.activeSelections.DeleteActiveSelection(txCtx, rec.ID)
					}
				}
				return errors.Join(dbErr, selErr)
			}); cErr != nil {
				h.logEvent(cleanupCtx, slog.LevelError, principal.AccountID, bot.ID, "", "enqueue_cleanup_failed", "createConversation", http.StatusInternalServerError)
			}
			h.restoreStagedPrompt(cleanupCtx, consumedStaged)
			httpx.FromError(w, r, eErr)
			return
		}
		cmdID = fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
	}

	// Post-commit live forward (F4 Sync). If the bot disconnected after
	// pre-flight (TOCTOU), fall back to Commands.Enqueue when configured so the
	// committed conversation still delivers on reconnect.
	if plan.mode == remoteDeliveryOnline {
		fwdBody := map[string]any{
			"id":   rec.ID,
			"kind": rec.Kind,
		}
		if parsed.Title != "" {
			fwdBody["title"] = parsed.Title
		}
		if parsed.ChannelID != "" {
			fwdBody["channel_id"] = parsed.ChannelID
		}
		if parsed.ParentID != "" {
			fwdBody["parent_id"] = parsed.ParentID
		}
		if selResult.HasActiveSelection {
			fwdBody["selection"] = selectionToMap(selResult.ActiveSelection)
		}
		fwdHeaders := map[string]string{
			HeaderConversationID: rec.ID,
		}
		if selResult.SelectionID != "" {
			fwdHeaders[HeaderSelectionID] = selResult.SelectionID
		}
		fallbackCmdID, fellBack, handledErr := h.dispatchOnlineForward(w, r, ctx, principal, bot, plan.deviceID, CommandKindCreateConversation, fwdBody, fwdHeaders, cmdRaw, "createConversation")
		if handledErr {
			return
		}
		if fellBack {
			cmdID = fallbackCmdID
			queued = true
		}
	}

	genConv := h.conversationToGen(ctx, rec)
	if selResult.SelectionID != "" {
		w.Header().Set(HeaderSelectionID, selResult.SelectionID)
	}

	if queued {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set(HeaderCommandID, cmdID)
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, bot.ID, "", "queued_offline", "createConversation", http.StatusAccepted)
		_ = (gen.CreateConversation202JSONResponse{Body: genConv}).VisitCreateConversationResponse(w)
		return
	}

	buildinfo.WriteHealthHeader(w)
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, bot.ID, "", "conversation_created", "createConversation", http.StatusOK)
	_ = (gen.CreateConversation200JSONResponse{Body: genConv}).VisitCreateConversationResponse(w)
}

// GetConversation implements GET /api/v1/conversations/{conversationId}.
func (h *Handler) GetConversation(w http.ResponseWriter, r *http.Request, conversationId string) {
	ctx, principal, ok := h.authorize(w, r, "read", "getConversation")
	if !ok {
		return
	}

	convID := strings.TrimSpace(conversationId)
	if convID == "" {
		writeFieldError(w, ctx, "/conversationId", "conversationId is required")
		return
	}

	conv, err := h.conversations.Get(ctx, convID)
	if err != nil {
		h.handleLookupError(w, r, principal, "read", "getConversation", "", err)
		return
	}

	buildinfo.WriteHealthHeader(w)
	botID := deref(conv.BotID)
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, botID, "", "ok", "getConversation", http.StatusOK)
	_ = (gen.GetConversation200JSONResponse{Body: h.conversationToGen(ctx, conv)}).VisitGetConversationResponse(w)
}

// ListMessages implements GET /api/v1/conversations/{conversationId}/messages.
func (h *Handler) ListMessages(w http.ResponseWriter, r *http.Request, conversationId string, params gen.ListMessagesParams) {
	ctx, principal, ok := h.authorize(w, r, "read", "listMessages")
	if !ok {
		return
	}

	convID := strings.TrimSpace(conversationId)
	if convID == "" {
		writeFieldError(w, ctx, "/conversationId", "conversationId is required")
		return
	}

	conv, err := h.conversations.Get(ctx, convID)
	if err != nil {
		h.handleLookupError(w, r, principal, "read", "listMessages", "", err)
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}
	opts := pageParams.ListOpts(map[string]string{"conversation_id": conv.ID})
	if params.Cursor != nil && strings.TrimSpace(*params.Cursor) != "" {
		opts.Cursor = strings.TrimSpace(*params.Cursor)
	}
	if params.Limit != nil && *params.Limit > 0 {
		opts.Limit = httpx.NormalizeLimit(*params.Limit)
	}

	page, err := h.messages.List(ctx, opts)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	botID := deref(conv.BotID)
	items := make([]gen.Conversation, 0, len(page.Items))
	for _, msg := range page.Items {
		items = append(items, messageToGenItem(msg, botID))
	}
	httpx.WriteNextLink(w, r, page.NextCursor)
	buildinfo.WriteHealthHeader(w)

	var resp gen.ListMessages200JSONResponse
	resp.Body.Items = items
	if page.NextCursor != "" {
		next := page.NextCursor
		resp.Body.NextCursor = &next
	}
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, botID, "", "ok", "listMessages", http.StatusOK)
	_ = resp.VisitListMessagesResponse(w)
}

// SendMessage implements POST /api/v1/conversations/{conversationId}/messages.
func (h *Handler) SendMessage(w http.ResponseWriter, r *http.Request, conversationId string, _ gen.SendMessageParams) {
	ctx, principal, ok := h.authorize(w, r, "write", "sendMessage")
	if !ok {
		return
	}

	convID := strings.TrimSpace(conversationId)
	if convID == "" {
		writeFieldError(w, ctx, "/conversationId", "conversationId is required")
		return
	}

	conv, err := h.conversations.Get(ctx, convID)
	if err != nil {
		h.handleLookupError(w, r, principal, "write", "sendMessage", "", err)
		return
	}

	botID := strings.TrimSpace(deref(conv.BotID))
	if botID == "" {
		writeFieldError(w, ctx, "/conversation_id", "conversation has no assigned bot")
		return
	}
	bot, err := h.bots.Get(ctx, botID)
	if err != nil {
		h.handleLookupError(w, r, principal, "write", "sendMessage", botID, err)
		return
	}

	body, ok := decodeJSONMap(w, r)
	if !ok {
		return
	}

	parsed, fieldErr := parseSendMessageBody(body)
	if fieldErr != nil {
		writeFieldError(w, ctx, fieldErr.Field, fieldErr.Message)
		return
	}

	// Validate inline message blocks before pre-flight / selection resolution.
	var inlineBlocks []gen.EventMessageBlock
	if parsed.SelectionID == "" {
		var blkErr *httpx.FieldError
		inlineBlocks, blkErr = parseMessageBlocks(body)
		if blkErr != nil {
			writeFieldError(w, ctx, blkErr.Field, blkErr.Message)
			return
		}
	}

	// Pre-flight check target device reachability BEFORE consuming selection_id
	// or persisting DB rows so unrouteable offline bots return 503 bot_offline
	// with zero writes and without burning selection_id.
	plan, handledPreflight := h.preflightRemoteDelivery(w, r, ctx, principal, bot, "sendMessage")
	if handledPreflight {
		return
	}

	var blocks []gen.EventMessageBlock
	var activeSel modelselect.ModelSelection
	var hasActiveSel bool
	var pin RunSelectionPin
	var consumedStaged *modelselect.StagedPrompt

	if parsed.SelectionID != "" {
		if h.stagedPrompts == nil {
			httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, errors.New("staged prompt store unavailable"))
			return
		}
		actorID := principal.UserID
		if actorID == "" {
			actorID = principal.Subject
		}
		staged, cErr := h.stagedPrompts.Consume(ctx, modelselect.StageConsumeRequest{
			SelectionID:    parsed.SelectionID,
			ConversationID: conv.ID,
			ActorUserID:    actorID,
		})
		if cErr != nil {
			h.handleSelectionError(w, r, principal, bot.ID, "sendMessage", cErr)
			return
		}
		stagedCopy := staged
		consumedStaged = &stagedCopy

		stagedBlocks, stagedOrigin, stagedParentRun, stagedSel, hasStagedSel, sErr := decodeStagedPromptPayload(staged.PromptPayload)
		if sErr != nil {
			writeFieldError(w, ctx, sErr.Field, sErr.Message)
			return
		}
		blocks = stagedBlocks
		if parsed.Origin == "" && stagedOrigin != "" {
			parsed.Origin = stagedOrigin
		}
		if parsed.ParentRun == "" && stagedParentRun != "" {
			parsed.ParentRun = stagedParentRun
		}
		if hasStagedSel {
			activeSel = stagedSel
			hasActiveSel = true
		} else if staged.ModeRequested.Valid() {
			activeSel = selectionFromStaged(staged)
			hasActiveSel = activeSel.Mode.Valid()
		}
		pin = RunSelectionPin{
			SelectionID:     staged.SelectionID,
			SelectionMode:   staged.ModeRequested,
			ProfileID:       staged.ProfileID,
			ResolvedModel:   staged.ResolvedTarget,
			ReasoningEffort: staged.ReasoningEffort,
		}
		// Enrich pin from SelectionReceiptRepo if staged entry omitted target/effort.
		if h.receipts != nil && (pin.ResolvedModel == "" || pin.ReasoningEffort == "") {
			if rec, rErr := h.receipts.Get(ctx, parsed.SelectionID); rErr == nil {
				if pin.ResolvedModel == "" {
					pin.ResolvedModel = rec.ResolvedTarget
				}
				if pin.ReasoningEffort == "" {
					pin.ReasoningEffort = rec.ReasoningEffort
				}
				if pin.SelectionMode == "" {
					pin.SelectionMode = rec.ModeRequested
				}
				if pin.ProfileID == "" {
					pin.ProfileID = rec.ProfileID
				}
			}
		}
	} else {
		blocks = inlineBlocks

		var selToResolve modelselect.ModelSelection
		var shouldResolve bool
		if parsed.HasSelection {
			activeSel = parsed.Selection
			hasActiveSel = true
			selToResolve = parsed.Selection
			shouldResolve = true
		} else if h.activeSelections != nil {
			if existing, found, gErr := h.activeSelections.GetActiveSelection(ctx, conv.ID); gErr == nil && found {
				selToResolve = existing
				shouldResolve = h.selector != nil
			}
		}

		if shouldResolve && h.selector != nil {
			actorID := principal.UserID
			if actorID == "" {
				actorID = principal.Subject
			}
			decision, sErr := h.selector.SelectAndStage(ctx, modelselect.SelectRequest{
				BotID:          bot.ID,
				ConversationID: conv.ID,
				ActorUserID:    actorID,
				Selection:      selToResolve,
				TaskExcerpt:    extractBlockText(blocks),
				StagePrompt:    false,
			})
			if sErr != nil {
				h.handleSelectionError(w, r, principal, bot.ID, "sendMessage", sErr)
				return
			}
			pin = RunSelectionPin{
				SelectionID:     decision.SelectionID,
				SelectionMode:   decision.ModeRequested,
				ProfileID:       decision.ProfileID,
				ResolvedModel:   decision.Target,
				ReasoningEffort: decision.ReasoningEffort,
			}
		} else if parsed.HasSelection {
			pin = RunSelectionPin{
				SelectionMode:   parsed.Selection.Mode,
				ProfileID:       parsed.Selection.ProfileID,
				ResolvedModel:   parsed.Selection.ModelRef,
				ReasoningEffort: parsed.Selection.ReasoningEffort,
			}
		}
		// In localMode (hugod receiving a live forward from hugo-cloud), accept
		// cloud-resolved selection_pin / X-Hugo-Selection-Id metadata so the bot
		// pins the exact same run selection receipt.
		if h.localMode {
			if fwdPin, ok := parseForwardedSelectionPin(body); ok {
				pin = fwdPin
			}
			if hdrSel := strings.TrimSpace(r.Header.Get(HeaderSelectionID)); hdrSel != "" && pin.SelectionID == "" {
				pin.SelectionID = hdrSel
			}
		}
	}

	if parsed.Origin == "" {
		parsed.Origin = "user"
	}
	if parsed.Role == "" {
		parsed.Role = "user"
	}

	blocksRaw, err := json.Marshal(blocks)
	if err != nil {
		h.restoreStagedPrompt(ctx, consumedStaged)
		httpx.FromError(w, r, err)
		return
	}

	now := h.clock.Now().UTC()
	var msgID, runID string
	if h.localMode {
		if hdrMsg := strings.TrimSpace(r.Header.Get(HeaderMessageID)); hdrMsg != "" && len(hdrMsg) <= maxIDLen {
			msgID = hdrMsg
		} else if rawMsg, ok := body["message_id"].(string); ok {
			if trimmed := strings.TrimSpace(rawMsg); trimmed != "" && len(trimmed) <= maxIDLen {
				msgID = trimmed
			}
		}
		if hdrRun := strings.TrimSpace(r.Header.Get(HeaderRunID)); hdrRun != "" && len(hdrRun) <= maxIDLen {
			runID = hdrRun
		} else if rawRun, ok := body["run_id"].(string); ok {
			if trimmed := strings.TrimSpace(rawRun); trimmed != "" && len(trimmed) <= maxIDLen {
				runID = trimmed
			}
		}
	}
	if msgID == "" {
		msgID = bots.NewULID(h.clock)
	}
	if runID == "" {
		runID = bots.NewULID(h.clock)
	}
	runIDCopy := runID

	msgRec := bots.Message{
		ID:             msgID,
		AccountID:      principal.AccountID,
		ConversationID: conv.ID,
		Role:           parsed.Role,
		Blocks:         bots.JSON(blocksRaw),
		RunID:          &runIDCopy,
		CreatedAt:      now,
	}

	runRec := bots.Run{
		ID:             runID,
		AccountID:      principal.AccountID,
		BotID:          bot.ID,
		ConversationID: conv.ID,
		Origin:         parsed.Origin,
		Status:         "queued",
		Fence:          0,
		StartedAt:      now,
	}
	if parsed.ParentRun != "" {
		pr := parsed.ParentRun
		runRec.ParentRun = &pr
	}
	if !pin.IsZero() {
		usageRaw, mErr := marshalRunPinUsage(pin)
		if mErr != nil {
			h.restoreStagedPrompt(ctx, consumedStaged)
			httpx.FromError(w, r, mErr)
			return
		}
		j := bots.JSON(usageRaw)
		runRec.Usage = &j
	}

	cmdPayload := SendMessageCommandPayload{
		ConversationID: conv.ID,
		BotID:          bot.ID,
		MessageID:      msgID,
		RunID:          runID,
		Role:           parsed.Role,
		Blocks:         blocks,
		Origin:         parsed.Origin,
		ParentRun:      parsed.ParentRun,
		SelectionPin:   pinPtr(pin),
		CreatedAt:      now,
	}
	var cmdRaw []byte
	if plan.mode == remoteDeliveryQueue || (plan.mode == remoteDeliveryOnline && h.commands != nil) {
		var mErr error
		cmdRaw, mErr = json.Marshal(cmdPayload)
		if mErr != nil {
			h.restoreStagedPrompt(ctx, consumedStaged)
			httpx.FromError(w, r, mErr)
			return
		}
	}

	// Commit message + queued run FIRST and release the bots.Store transaction
	// BEFORE enqueuing offline commands (which open their own devices.Store
	// transaction and would deadlock single-conn SQLite if nested) or
	// dispatching a live tunnel forward (so hugod's synced run transitions never
	// get clobbered back to queued/fence=0 and child FK rows find the run).
	var hadPriorActiveSel bool
	var priorActiveSel modelselect.ModelSelection
	if hasActiveSel && h.activeSelections != nil {
		if prevSel, found, sErr := h.activeSelections.GetActiveSelection(ctx, conv.ID); sErr == nil && found {
			hadPriorActiveSel = true
			priorActiveSel = prevSel
		}
	}

	var cmdID string
	queued := plan.mode == remoteDeliveryQueue
	persist := func(txCtx context.Context) error {
		if err := h.messages.Put(txCtx, msgRec); err != nil {
			return err
		}
		if err := h.runs.Put(txCtx, runRec); err != nil {
			return err
		}
		if hasActiveSel && h.activeSelections != nil {
			if err := h.activeSelections.SetActiveSelection(txCtx, conv.ID, activeSel); err != nil {
				return err
			}
		}
		if !pin.IsZero() && h.runSelections != nil {
			if err := h.runSelections.SetRunSelection(txCtx, runID, pin); err != nil {
				return err
			}
		}
		return nil
	}
	if err := h.inTx(ctx, persist); err != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		h.restoreStagedPrompt(cleanupCtx, consumedStaged)
		httpx.FromError(w, r, err)
		return
	}

	if plan.mode == remoteDeliveryQueue {
		cmd, eErr := h.commands.Enqueue(ctx, plan.deviceID, CommandKindSendMessage, cmdRaw)
		if eErr != nil {
			cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			if cErr := h.inTx(cleanupCtx, func(txCtx context.Context) error {
				var selErr error
				if hasActiveSel && h.activeSelections != nil {
					if hadPriorActiveSel {
						selErr = h.activeSelections.SetActiveSelection(txCtx, conv.ID, priorActiveSel)
					} else {
						selErr = h.activeSelections.DeleteActiveSelection(txCtx, conv.ID)
					}
				}
				return errors.Join(
					h.messages.Delete(txCtx, msgRec.ID),
					h.runs.Delete(txCtx, runRec.ID),
					selErr,
				)
			}); cErr != nil {
				h.logEvent(cleanupCtx, slog.LevelError, principal.AccountID, bot.ID, runID, "enqueue_cleanup_failed", "sendMessage", http.StatusInternalServerError)
			}
			h.restoreStagedPrompt(cleanupCtx, consumedStaged)
			httpx.FromError(w, r, eErr)
			return
		}
		cmdID = fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq)
	}

	if h.receipts != nil && pin.SelectionID != "" {
		_ = h.receipts.AttachRun(ctx, pin.SelectionID, runID)
	}

	if h.onRunQueued != nil {
		if err := h.onRunQueued(ctx, runRec, pin); err != nil {
			httpx.FromError(w, r, err)
			return
		}
	}

	if h.bus != nil {
		h.publishMessageCreated(ctx, principal.AccountID, bot.ID, conv.ID, msgRec, blocks)
	}

	if plan.mode == remoteDeliveryCloud && h.cloudExecutor != nil {
		if err := h.cloudExecutor.EnqueueRun(ctx, bot, conv, runRec, pin.ResolvedModel); err != nil {
			h.markCloudRunEnqueueFailed(ctx, principal.AccountID, bot.ID, runRec, err)
			httpx.FromError(w, r, err)
			return
		}
	}

	// Post-commit live forward (F4 Sync). If the bot disconnected after
	// pre-flight (TOCTOU), fall back to Commands.Enqueue when configured so the
	// committed message and run still deliver on reconnect.
	if plan.mode == remoteDeliveryOnline {
		fwdBody := map[string]any{
			"role":   parsed.Role,
			"blocks": blocks,
			"origin": parsed.Origin,
		}
		if parsed.ParentRun != "" {
			fwdBody["parent_run"] = parsed.ParentRun
		}
		if hasActiveSel {
			fwdBody["selection"] = selectionToMap(activeSel)
		}
		if !pin.IsZero() {
			fwdBody["selection_pin"] = pin
		}
		fwdHeaders := map[string]string{
			HeaderConversationID: conv.ID,
			HeaderMessageID:      msgID,
			HeaderRunID:          runID,
		}
		if pin.SelectionID != "" {
			fwdHeaders[HeaderSelectionID] = pin.SelectionID
		}
		fallbackCmdID, fellBack, handledErr := h.dispatchOnlineForward(w, r, ctx, principal, bot, plan.deviceID, CommandKindSendMessage, fwdBody, fwdHeaders, cmdRaw, "sendMessage")
		if handledErr {
			return
		}
		if fellBack {
			cmdID = fallbackCmdID
			queued = true
		}
	}

	genConv := h.conversationToGen(ctx, conv)
	w.Header().Set(HeaderRunID, runID)
	w.Header().Set(HeaderMessageID, msgID)
	if pin.SelectionID != "" {
		w.Header().Set(HeaderSelectionID, pin.SelectionID)
	}

	if queued {
		buildinfo.WriteHealthHeader(w)
		w.Header().Set(HeaderCommandID, cmdID)
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, bot.ID, runID, "queued_offline", "sendMessage", http.StatusAccepted)
		_ = (gen.SendMessage202JSONResponse{Body: genConv}).VisitSendMessageResponse(w)
		return
	}

	buildinfo.WriteHealthHeader(w)
	h.logEvent(ctx, slog.LevelInfo, principal.AccountID, bot.ID, runID, "message_sent", "sendMessage", http.StatusOK)
	_ = (gen.SendMessage200JSONResponse{Body: genConv}).VisitSendMessageResponse(w)
}

// --- Authorization, error mapping, and remote sync helpers ---

func (h *Handler) authorize(w http.ResponseWriter, r *http.Request, act, op string) (context.Context, authzenforcer.Principal, bool) {
	ctx := r.Context()
	principal, hasPrincipal := authzenforcer.PrincipalFromContext(ctx)

	if h.localMode {
		acct, err := ports.RequireAccount(ctx)
		if err != nil {
			if hasPrincipal && principal.AccountID != "" {
				acct = principal.AccountID
				ctx = ports.WithAccount(ctx, acct)
			} else {
				httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
				return ctx, authzenforcer.Principal{}, false
			}
		}
		if !hasPrincipal {
			principal = authzenforcer.Principal{
				Subject:   "user:local",
				UserID:    "local",
				AccountID: acct,
			}
		}
		return ctx, principal, true
	}

	if !hasPrincipal || strings.TrimSpace(principal.AccountID) == "" || strings.TrimSpace(principal.Subject) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return ctx, authzenforcer.Principal{}, false
	}

	if _, err := ports.RequireAccount(ctx); err != nil {
		ctx = ports.WithAccount(ctx, principal.AccountID)
	}

	if h.enforcer == nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "enforcer_missing", op, http.StatusInternalServerError)
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization enforcer unavailable"))
		return ctx, authzenforcer.Principal{}, false
	}

	dom := principal.Domain()
	allowed, err := h.enforcer.Enforce(ctx, principal.Subject, dom, "conversation", act)
	if err != nil {
		h.logEvent(ctx, slog.LevelError, principal.AccountID, "", "", "enforcer_error", op, http.StatusInternalServerError)
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("authorization check failed"))
		return ctx, authzenforcer.Principal{}, false
	}
	if !allowed {
		if h.auditor != nil {
			_ = h.auditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
				At:        h.clock.Now().UTC(),
				AccountID: principal.AccountID,
				Actor:     principal.Subject,
				Obj:       "conversation",
				Act:       act,
				Operation: op,
				Target:    "conversation",
				Outcome:   "deny",
				Reason:    "forbidden",
				Status:    http.StatusForbidden,
			})
		}
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, "", "", "forbidden", op, http.StatusForbidden)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("permission denied"))
		return ctx, authzenforcer.Principal{}, false
	}

	return ctx, principal, true
}

func (h *Handler) handleLookupError(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	act, op, botID string,
	err error,
) {
	if errors.Is(err, context.Canceled) {
		h.logEvent(r.Context(), slog.LevelInfo, principal.AccountID, botID, "", "client_canceled", op, http.StatusRequestTimeout)
		httpx.FromError(w, r, err)
		return
	}
	if errors.Is(err, ports.ErrNotFound) {
		if !h.localMode {
			authzenforcer.RejectCrossTenant(w, r, principal, "conversation", act, h.auditor, h.enforcer, h.logger)
			return
		}
		httpx.ErrorContext(w, r.Context(), http.StatusNotFound, httpx.CodeNotFound, errors.New("resource not found"))
		return
	}
	h.logEvent(r.Context(), slog.LevelError, principal.AccountID, botID, "", "lookup_failed", op, http.StatusInternalServerError)
	httpx.FromError(w, r, err)
}

func (h *Handler) handleSelectionError(
	w http.ResponseWriter,
	r *http.Request,
	principal authzenforcer.Principal,
	botID, op string,
	err error,
) {
	ctx := r.Context()
	switch {
	case errors.Is(err, modelselect.ErrStageExpired):
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, botID, "", CodeStageExpired, op, http.StatusGone)
		httpx.ErrorContext(w, ctx, http.StatusGone, CodeStageExpired, errors.New("staged prompt has expired; retry with full payload"))
	case errors.Is(err, modelselect.ErrStageConsumed):
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, botID, "", CodeStageAlreadyConsumed, op, http.StatusGone)
		httpx.ErrorContext(w, ctx, http.StatusGone, CodeStageAlreadyConsumed, errors.New("staged prompt has already been consumed"))
	case errors.Is(err, modelselect.ErrStagePayloadTooLarge):
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, CodeStagePayloadTooLarge, errors.New("staged prompt payload exceeds size limit"))
	case errors.Is(err, modelselect.ErrModelPolicyViolation):
		h.recordPolicyRefusal(ctx, principal, op, CodeModelPolicyViolation)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelPolicyViolation, errors.New("selection violates account model policy"))
	case errors.Is(err, modelselect.ErrModelNotAllowed):
		h.recordPolicyRefusal(ctx, principal, op, CodeModelNotAllowed)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeModelNotAllowed, errors.New("model is not permitted by account policy"))
	case errors.Is(err, modelselect.ErrProfileLocked):
		h.recordPolicyRefusal(ctx, principal, op, CodeProfileLocked)
		httpx.ErrorContext(w, ctx, http.StatusForbidden, CodeProfileLocked, errors.New("model profile is locked by organization policy"))
	case errors.Is(err, ports.ErrNotFound):
		authzenforcer.RejectCrossTenant(w, r, principal, "conversation", "write", h.auditor, h.enforcer, h.logger)
	case errors.Is(err, ports.ErrInvalidInput):
		writeFieldError(w, ctx, "/selection", err.Error())
	default:
		httpx.FromError(w, r, err)
	}
}

func (h *Handler) recordPolicyRefusal(ctx context.Context, principal authzenforcer.Principal, op, reason string) {
	if h.auditor == nil {
		return
	}
	_ = h.auditor.RecordAuthzRefusal(ctx, authzenforcer.RefusalAuditEvent{
		At:        h.clock.Now().UTC(),
		AccountID: principal.AccountID,
		Actor:     principal.Subject,
		Obj:       "conversation",
		Act:       "write",
		Operation: op,
		Target:    "conversation",
		Outcome:   "deny",
		Reason:    reason,
		Status:    http.StatusForbidden,
	})
}

type remoteDeliveryMode int

const (
	remoteDeliveryNone remoteDeliveryMode = iota
	remoteDeliveryOnline
	remoteDeliveryQueue
	remoteDeliveryCloud
)

type remoteDeliveryPlan struct {
	mode     remoteDeliveryMode
	deviceID string
}

type deviceOnlineChecker interface {
	IsDeviceOnline(deviceID string) bool
}

func (h *Handler) markCloudRunEnqueueFailed(ctx context.Context, accountID, botID string, runRec bots.Run, enqErr error) {
	if h.runs == nil {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(ctx), accountID), 5*time.Second)
	defer cancel()

	if latest, err := h.runs.Get(cleanupCtx, runRec.ID); err == nil {
		runRec = latest
	}
	now := h.clock.Now().UTC()
	runRec.Status = "failed"
	runRec.EndedAt = &now
	merged := map[string]any{}
	if runRec.Usage != nil && len(*runRec.Usage) > 0 {
		_ = json.Unmarshal(*runRec.Usage, &merged)
	}
	merged["enqueue_error"] = enqErr.Error()
	if raw, mErr := json.Marshal(merged); mErr == nil {
		j := bots.JSON(raw)
		runRec.Usage = &j
	}
	if putErr := h.runs.Put(cleanupCtx, runRec); putErr != nil {
		h.logEvent(cleanupCtx, slog.LevelError, accountID, botID, runRec.ID, "cloud_enqueue_fail_update_error", "sendMessage", http.StatusInternalServerError)
	}
}

// preflightRemoteDelivery resolves the bot's target device and verifies
// reachability BEFORE consuming staged selection_ids or mutating DB state.
// If the bot is offline and no Commands queue is configured, it writes
// 503 bot_offline immediately and returns handled=true unless CloudExecutor
// handles server-side cloud execution for this bot/environment (CR-024).
func (h *Handler) preflightRemoteDelivery(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	principal authzenforcer.Principal,
	bot bots.Bot,
	op string,
) (remoteDeliveryPlan, bool) {
	if h.localMode {
		return remoteDeliveryPlan{mode: remoteDeliveryNone}, false
	}

	cloudFallback := func() remoteDeliveryPlan {
		if op == "sendMessage" {
			return remoteDeliveryPlan{mode: remoteDeliveryCloud}
		}
		return remoteDeliveryPlan{mode: remoteDeliveryNone}
	}

	if h.forwarder == nil && h.commands == nil {
		if h.cloudExecutor != nil && h.cloudExecutor.ShouldExecute(bot, false) {
			return cloudFallback(), false
		}
		return remoteDeliveryPlan{mode: remoteDeliveryNone}, false
	}

	var deviceID string
	var hasDevice bool
	if h.deviceResolver != nil {
		d, ok, err := h.deviceResolver.ResolveBotDevice(ctx, bot.ID)
		if err != nil {
			httpx.FromError(w, r, err)
			return remoteDeliveryPlan{}, true
		}
		deviceID, hasDevice = strings.TrimSpace(d), ok && strings.TrimSpace(d) != ""
	}
	if !hasDevice {
		if h.cloudExecutor != nil && h.cloudExecutor.ShouldExecute(bot, false) {
			return cloudFallback(), false
		}
		return remoteDeliveryPlan{mode: remoteDeliveryNone}, false
	}

	// Only intercept offline bound-device requests for CloudExecutor on sendMessage
	// (or pure cloud bots without a bound device, handled above). Offline
	// createConversation for a bound host/companion device MUST still enqueue
	// CommandKindCreateConversation (202) so the device receives it upon reconnect.
	shouldUseCloudForBoundOffline := func() bool {
		return op == "sendMessage" && h.cloudExecutor != nil && h.cloudExecutor.ShouldExecute(bot, false)
	}

	if h.forwarder == nil {
		if shouldUseCloudForBoundOffline() {
			return cloudFallback(), false
		}
		return remoteDeliveryPlan{mode: remoteDeliveryQueue, deviceID: deviceID}, false
	}

	pErr := h.probeDeviceOnline(ctx, deviceID)
	if pErr == nil {
		return remoteDeliveryPlan{mode: remoteDeliveryOnline, deviceID: deviceID}, false
	}
	if !errors.Is(pErr, ports.ErrBotOffline) {
		httpx.FromError(w, r, pErr)
		return remoteDeliveryPlan{}, true
	}
	if shouldUseCloudForBoundOffline() {
		return cloudFallback(), false
	}
	if h.commands == nil {
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, bot.ID, "", httpx.CodeBotOffline, op, http.StatusServiceUnavailable)
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return remoteDeliveryPlan{}, true
	}
	return remoteDeliveryPlan{mode: remoteDeliveryQueue, deviceID: deviceID}, false
}

func (h *Handler) probeDeviceOnline(ctx context.Context, deviceID string) error {
	if checker, ok := h.forwarder.(deviceOnlineChecker); ok {
		if checker.IsDeviceOnline(deviceID) {
			return nil
		}
		return ports.ErrBotOffline
	}
	probeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://hugod.local/healthz", nil)
	if err != nil {
		return err
	}
	probeReq.Header.Set(HeaderForwardProbe, "1")
	return h.forwarder.Forward(newDiscardResponseWriter(), probeReq, deviceID)
}

// dispatchOnlineForward forwards a committed mutation to hugod over the live
// tunnel. If the bot disconnected after pre-flight (TOCTOU ErrBotOffline), it
// falls back to Commands.Enqueue when configured so the already-persisted row
// still delivers on reconnect.
func (h *Handler) dispatchOnlineForward(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	principal authzenforcer.Principal,
	bot bots.Bot,
	deviceID string,
	kind string,
	forwardBody any,
	forwardHeaders map[string]string,
	cmdRaw []byte,
	op string,
) (cmdID string, fellBack bool, handledErr bool) {
	fwdReq, err := buildForwardRequest(ctx, r, forwardBody, forwardHeaders)
	if err != nil {
		httpx.FromError(w, r, err)
		return "", false, true
	}
	sink := newDiscardResponseWriter()
	fErr := h.forwarder.Forward(sink, fwdReq, deviceID)
	if fErr == nil {
		return "", false, false
	}
	if !errors.Is(fErr, ports.ErrBotOffline) {
		httpx.FromError(w, r, fErr)
		return "", false, true
	}
	if h.commands == nil {
		h.logEvent(ctx, slog.LevelInfo, principal.AccountID, bot.ID, "", httpx.CodeBotOffline, op, http.StatusServiceUnavailable)
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
		return "", false, true
	}
	cmd, eErr := h.commands.Enqueue(ctx, deviceID, kind, cmdRaw)
	if eErr != nil {
		httpx.FromError(w, r, eErr)
		return "", false, true
	}
	return fmt.Sprintf("%s:%d", cmd.DeviceID, cmd.CSeq), true, false
}

func (h *Handler) restoreStagedPrompt(ctx context.Context, staged *modelselect.StagedPrompt) {
	if staged == nil || h.stagedPrompts == nil {
		return
	}
	remaining := staged.ExpiresAt.Sub(h.clock.Now().UTC())
	if remaining <= 0 {
		return
	}
	if _, err := h.stagedPrompts.Put(ctx, *staged, remaining); err != nil {
		h.logEvent(ctx, slog.LevelError, staged.AccountID, staged.BotID, "", "staged_prompt_restore_failed", "restoreStagedPrompt", http.StatusInternalServerError)
	}
}

func parseForwardedSelectionPin(body map[string]any) (RunSelectionPin, bool) {
	raw, ok := body["selection_pin"]
	if !ok || raw == nil {
		return RunSelectionPin{}, false
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return RunSelectionPin{}, false
	}
	var pin RunSelectionPin
	if err := json.Unmarshal(encoded, &pin); err != nil || pin.IsZero() {
		return RunSelectionPin{}, false
	}
	return pin, true
}

type discardResponseWriter struct {
	header http.Header
	status int
}

func newDiscardResponseWriter() *discardResponseWriter {
	return &discardResponseWriter{header: make(http.Header)}
}

func (d *discardResponseWriter) Header() http.Header         { return d.header }
func (d *discardResponseWriter) WriteHeader(code int)        { d.status = code }
func (d *discardResponseWriter) Write(p []byte) (int, error) { return len(p), nil }

func buildForwardRequest(ctx context.Context, orig *http.Request, payload any, extraHeaders map[string]string) (*http.Request, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	path := "/"
	if orig != nil && orig.URL != nil {
		path = orig.URL.RequestURI()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://hugod.local"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", httpx.ContentTypeJSON)
	for k, v := range extraHeaders {
		if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
			req.Header.Set(k, v)
		}
	}
	return req, nil
}

func (h *Handler) inTx(ctx context.Context, fn func(context.Context) error) error {
	if h.tx == nil {
		return fn(ctx)
	}
	return h.tx.InTx(ctx, fn)
}

func (h *Handler) publishMessageCreated(
	ctx context.Context,
	accountID, botID, convID string,
	msg bots.Message,
	blocks []gen.EventMessageBlock,
) {
	raw, err := json.Marshal(map[string]any{
		"type":            "message.created",
		"account_id":      accountID,
		"bot_id":          botID,
		"conversation_id": convID,
		"message_id":      msg.ID,
		"run_id":          deref(msg.RunID),
		"role":            msg.Role,
		"at":              msg.CreatedAt.UTC().Format(time.RFC3339Nano),
	})
	if err != nil {
		return
	}
	_ = h.bus.Publish(ctx, "account:"+accountID+":events", raw)
	_ = blocks
}

func (h *Handler) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome, operation string, status int) {
	if h.logger == nil {
		return
	}
	// Never log prompt text, message content, secrets, tokens, or caller email.
	h.logger.LogAttrs(ctx, level, "api.api_conversations",
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("operation", operation),
		slog.Int("status", status),
	)
}

// --- Selection resolution & serialization helpers ---

type resolvedConvSelection struct {
	HasActiveSelection bool
	ActiveSelection    modelselect.ModelSelection
	SelectionID        string
}

func (r resolvedConvSelection) activeSelectionPtr() *modelselect.ModelSelection {
	if !r.HasActiveSelection {
		return nil
	}
	cp := r.ActiveSelection
	return &cp
}

func (h *Handler) resolveConversationSelection(
	w http.ResponseWriter,
	r *http.Request,
	ctx context.Context,
	principal authzenforcer.Principal,
	botID, convID string,
	selectionID string,
	hasSelection bool,
	sel modelselect.ModelSelection,
	op string,
) (resolvedConvSelection, *modelselect.StagedPrompt, bool) {
	var out resolvedConvSelection
	if selectionID != "" {
		if h.stagedPrompts != nil {
			actorID := principal.UserID
			if actorID == "" {
				actorID = principal.Subject
			}
			staged, err := h.stagedPrompts.Consume(ctx, modelselect.StageConsumeRequest{
				SelectionID:    selectionID,
				ConversationID: convID,
				ActorUserID:    actorID,
			})
			if err != nil {
				h.handleSelectionError(w, r, principal, botID, op, err)
				return out, nil, true
			}
			stagedCopy := staged
			out.SelectionID = staged.SelectionID
			if derived := selectionFromStaged(staged); derived.Mode.Valid() {
				out.HasActiveSelection = true
				out.ActiveSelection = derived
			}
			return out, &stagedCopy, false
		}
		if h.receipts != nil {
			rec, err := h.receipts.Get(ctx, selectionID)
			if err != nil {
				h.handleSelectionError(w, r, principal, botID, op, err)
				return out, nil, true
			}
			out.SelectionID = rec.SelectionID
			if derived := selectionFromReceipt(rec); derived.Mode.Valid() {
				out.HasActiveSelection = true
				out.ActiveSelection = derived
			}
			return out, nil, false
		}
		out.SelectionID = selectionID
		return out, nil, false
	}

	if hasSelection {
		if h.selector != nil {
			actorID := principal.UserID
			if actorID == "" {
				actorID = principal.Subject
			}
			decision, err := h.selector.SelectAndStage(ctx, modelselect.SelectRequest{
				BotID:          botID,
				ConversationID: convID,
				ActorUserID:    actorID,
				Selection:      sel,
				StagePrompt:    false,
			})
			if err != nil {
				h.handleSelectionError(w, r, principal, botID, op, err)
				return out, nil, true
			}
			out.SelectionID = decision.SelectionID
		}
		out.HasActiveSelection = true
		out.ActiveSelection = sel
	}
	return out, nil, false
}

func selectionFromStaged(s modelselect.StagedPrompt) modelselect.ModelSelection {
	sel := modelselect.ModelSelection{
		Mode:            s.ModeRequested,
		ProfileID:       s.ProfileID,
		ReasoningEffort: s.ReasoningEffort,
	}
	if s.ModeRequested == modelselect.SelectionModeManual {
		sel.ModelRef = s.ResolvedTarget
	}
	return sel
}

func selectionFromReceipt(r modelselect.SelectionReceipt) modelselect.ModelSelection {
	sel := modelselect.ModelSelection{
		Mode:            r.ModeRequested,
		ProfileID:       r.ProfileID,
		ReasoningEffort: r.ReasoningEffort,
	}
	if r.ModeRequested == modelselect.SelectionModeManual {
		sel.ModelRef = r.ResolvedTarget
	}
	return sel
}

func (h *Handler) conversationToGen(ctx context.Context, rec bots.Conversation) gen.Conversation {
	id := rec.ID
	kind := rec.Kind
	createdAt := rec.CreatedAt.UTC()
	out := gen.Conversation{
		Id:        &id,
		Kind:      &kind,
		CreatedAt: &createdAt,
	}
	if rec.BotID != nil && strings.TrimSpace(*rec.BotID) != "" {
		b := strings.TrimSpace(*rec.BotID)
		out.BotId = &b
	}
	if rec.ChannelID != nil && strings.TrimSpace(*rec.ChannelID) != "" {
		c := strings.TrimSpace(*rec.ChannelID)
		out.ChannelId = &c
	}
	if rec.Title != nil && *rec.Title != "" {
		t := *rec.Title
		out.Title = &t
	}
	if rec.ParentID != nil && strings.TrimSpace(*rec.ParentID) != "" {
		p := strings.TrimSpace(*rec.ParentID)
		out.ParentId = &p
	}
	if h.activeSelections != nil {
		if sel, ok, err := h.activeSelections.GetActiveSelection(ctx, rec.ID); err == nil && ok {
			m := selectionToMap(sel)
			out.ActiveSelection = &m
		}
	}
	return out
}

func selectionToMap(sel modelselect.ModelSelection) map[string]any {
	m := map[string]any{
		"mode": string(sel.Mode),
	}
	if sel.ProfileID != "" {
		m["profile_id"] = sel.ProfileID
	}
	if sel.ProfileText != "" {
		m["profile_text"] = sel.ProfileText
	}
	if sel.ModelRef != "" {
		m["model_ref"] = sel.ModelRef
	}
	if sel.ReasoningEffort != "" {
		m["reasoning_effort"] = string(sel.ReasoningEffort)
	}
	return m
}

func messageToGenItem(rec bots.Message, botID string) gen.Conversation {
	id := rec.ID
	role := rec.Role
	parentID := rec.ConversationID
	createdAt := rec.CreatedAt.UTC()
	item := gen.Conversation{
		Id:        &id,
		Kind:      &role,
		ParentId:  &parentID,
		CreatedAt: &createdAt,
	}
	if botID != "" {
		b := botID
		item.BotId = &b
	}
	if text := extractRawBlocksText(rec.Blocks); text != "" {
		item.Title = &text
	}
	return item
}

func extractRawBlocksText(raw bots.JSON) string {
	if len(raw) == 0 {
		return ""
	}
	type rawBlockItem struct {
		Kind        string `json:"kind"`
		Text        string `json:"text"`
		Body        string `json:"body"`
		Reply       string `json:"reply"`
		Ref         string `json:"ref"`
		FromAddress string `json:"from_address"`
		ToAddress   string `json:"to_address"`
	}
	var blocks []rawBlockItem
	if err := json.Unmarshal(raw, &blocks); err != nil {
		var single rawBlockItem
		if objErr := json.Unmarshal(raw, &single); objErr != nil {
			return ""
		}
		blocks = []rawBlockItem{single}
	}
	formatAddressed := func(from, to, content string) string {
		if from != "" && to != "" {
			return fmt.Sprintf("[%s -> %s] %s", from, to, content)
		}
		return content
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		from := strings.TrimSpace(b.FromAddress)
		to := strings.TrimSpace(b.ToAddress)
		switch {
		case strings.TrimSpace(b.Text) != "":
			if from != "" && to != "" {
				parts = append(parts, formatAddressed(from, to, strings.TrimSpace(b.Text)))
			} else {
				parts = append(parts, b.Text)
			}
		case strings.TrimSpace(b.Body) != "":
			parts = append(parts, formatAddressed(from, to, strings.TrimSpace(b.Body)))
		case strings.TrimSpace(b.Reply) != "":
			parts = append(parts, formatAddressed(from, to, strings.TrimSpace(b.Reply)))
		case (b.Kind == "tool_call" || b.Kind == "tool_result") && strings.TrimSpace(b.Ref) != "":
			parts = append(parts, strings.TrimSpace(b.Ref))
		}
	}
	return strings.Join(parts, "\n")
}

func extractBlockText(blocks []gen.EventMessageBlock) string {
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if strings.TrimSpace(b.Text) != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func marshalRunPinUsage(pin RunSelectionPin) ([]byte, error) {
	return json.Marshal(map[string]any{
		"selection": pin,
	})
}

// ParseRunSelectionPin extracts the pinned CR-010 selection metadata stored in
// a bots.Run.Usage JSON blob.
func ParseRunSelectionPin(run bots.Run) (RunSelectionPin, bool) {
	if run.Usage == nil || len(*run.Usage) == 0 {
		return RunSelectionPin{}, false
	}
	var envelope struct {
		Selection *RunSelectionPin `json:"selection"`
	}
	if err := json.Unmarshal(*run.Usage, &envelope); err != nil || envelope.Selection == nil || envelope.Selection.IsZero() {
		return RunSelectionPin{}, false
	}
	return *envelope.Selection, true
}

// --- Request decoding and validation ---

func decodeJSONMap(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	ctx := r.Context()
	if r.Body == nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body is required"))
		return nil, false
	}
	limited := io.LimitReader(r.Body, maxRequestBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return nil, false
	}
	if int64(len(raw)) > maxRequestBodyBytes {
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body too large"))
		return nil, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a JSON object"))
		return nil, false
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil || out == nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("request body must be a valid JSON object"))
		return nil, false
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("unexpected trailing data in JSON body"))
		return nil, false
	}
	return out, true
}

type createConversationRequest struct {
	ID           string
	Kind         string
	Title        string
	ChannelID    string
	ParentID     string
	SelectionID  string
	HasSelection bool
	Selection    modelselect.ModelSelection
}

func parseCreateConversationBody(body map[string]any) (createConversationRequest, *httpx.FieldError) {
	req := createConversationRequest{Kind: "direct"}

	if raw, ok := body["id"]; ok && raw != nil {
		s, okStr := raw.(string)
		s = strings.TrimSpace(s)
		if !okStr || s == "" || len(s) > maxIDLen {
			return req, &httpx.FieldError{Field: "/id", Message: "id must be a non-empty string up to 128 characters"}
		}
		req.ID = s
	}

	if raw, ok := body["kind"]; ok && raw != nil {
		s, okStr := raw.(string)
		if !okStr {
			return req, &httpx.FieldError{Field: "/kind", Message: "kind must be a string"}
		}
		s = strings.TrimSpace(s)
		if _, valid := validConversationKinds[s]; !valid {
			return req, &httpx.FieldError{Field: "/kind", Message: "kind must be one of direct, channel, thread, routine"}
		}
		req.Kind = s
	}

	if raw, ok := body["title"]; ok && raw != nil {
		s, okStr := raw.(string)
		if !okStr {
			return req, &httpx.FieldError{Field: "/title", Message: "title must be a string"}
		}
		if utf8.RuneCountInString(s) > maxConversationTitleRunes {
			return req, &httpx.FieldError{Field: "/title", Message: "title exceeds 256 characters"}
		}
		req.Title = s
	}

	if raw, ok := body["channel_id"]; ok && raw != nil {
		s, okStr := raw.(string)
		if !okStr || strings.TrimSpace(s) == "" || len(strings.TrimSpace(s)) > maxIDLen {
			return req, &httpx.FieldError{Field: "/channel_id", Message: "channel_id must be a non-empty string"}
		}
		req.ChannelID = strings.TrimSpace(s)
	}

	if raw, ok := body["parent_id"]; ok && raw != nil {
		s, okStr := raw.(string)
		if !okStr || strings.TrimSpace(s) == "" || len(strings.TrimSpace(s)) > maxIDLen {
			return req, &httpx.FieldError{Field: "/parent_id", Message: "parent_id must be a non-empty string"}
		}
		req.ParentID = strings.TrimSpace(s)
	}

	selID, hasSel, sel, selErr := parseSelectionFields(body)
	if selErr != nil {
		return req, selErr
	}
	req.SelectionID = selID
	req.HasSelection = hasSel
	req.Selection = sel
	return req, nil
}

type sendMessageRequest struct {
	Role         string
	Origin       string
	ParentRun    string
	SelectionID  string
	HasSelection bool
	Selection    modelselect.ModelSelection
}

func parseSendMessageBody(body map[string]any) (sendMessageRequest, *httpx.FieldError) {
	var req sendMessageRequest

	if raw, ok := body["role"]; ok && raw != nil {
		s, okStr := raw.(string)
		if !okStr {
			return req, &httpx.FieldError{Field: "/role", Message: "role must be a string"}
		}
		s = strings.TrimSpace(s)
		if _, valid := validMessageRoles[s]; !valid {
			return req, &httpx.FieldError{Field: "/role", Message: "role must be one of user, assistant, system, tool"}
		}
		req.Role = s
	}

	if raw, ok := body["origin"]; ok && raw != nil {
		s, okStr := raw.(string)
		if !okStr {
			return req, &httpx.FieldError{Field: "/origin", Message: "origin must be a string"}
		}
		req.Origin = strings.TrimSpace(s)
	}

	if raw, ok := body["parent_run"]; ok && raw != nil {
		s, okStr := raw.(string)
		if !okStr {
			return req, &httpx.FieldError{Field: "/parent_run", Message: "parent_run must be a string"}
		}
		req.ParentRun = strings.TrimSpace(s)
	}

	selID, hasSel, sel, selErr := parseSelectionFields(body)
	if selErr != nil {
		return req, selErr
	}
	req.SelectionID = selID
	req.HasSelection = hasSel
	req.Selection = sel
	return req, nil
}

func parseSelectionFields(body map[string]any) (string, bool, modelselect.ModelSelection, *httpx.FieldError) {
	var selectionID string
	if raw, ok := body["selection_id"]; ok && raw != nil {
		s, okStr := raw.(string)
		s = strings.TrimSpace(s)
		if !okStr || s == "" || len(s) > maxIDLen {
			return "", false, modelselect.ModelSelection{}, &httpx.FieldError{Field: "/selection_id", Message: "selection_id must be a non-empty string"}
		}
		selectionID = s
	}

	var hasSelection bool
	var sel modelselect.ModelSelection
	if raw, ok := body["selection"]; ok && raw != nil {
		m, okMap := raw.(map[string]any)
		if !okMap {
			return "", false, modelselect.ModelSelection{}, &httpx.FieldError{Field: "/selection", Message: "selection must be an object"}
		}
		parsedSel, err := parseModelSelectionMap(m)
		if err != nil {
			return "", false, modelselect.ModelSelection{}, err
		}
		hasSelection = true
		sel = parsedSel
	}

	if selectionID != "" && hasSelection {
		return "", false, modelselect.ModelSelection{}, &httpx.FieldError{
			Field:   "/selection_id",
			Message: "selection_id and inline selection are mutually exclusive",
		}
	}

	return selectionID, hasSelection, sel, nil
}

func parseModelSelectionMap(m map[string]any) (modelselect.ModelSelection, *httpx.FieldError) {
	var sel modelselect.ModelSelection

	modeRaw, exists := m["mode"]
	if !exists || modeRaw == nil {
		return sel, &httpx.FieldError{Field: "/selection/mode", Message: "selection.mode is required"}
	}
	modeStr, ok := modeRaw.(string)
	if !ok {
		return sel, &httpx.FieldError{Field: "/selection/mode", Message: "selection.mode must be a string"}
	}
	sel.Mode = modelselect.SelectionMode(strings.TrimSpace(modeStr))
	if !sel.Mode.Valid() {
		return sel, &httpx.FieldError{Field: "/selection/mode", Message: "selection.mode must be one of cloud, profile, manual"}
	}

	if v, ok := m["profile_id"]; ok && v != nil {
		s, okStr := v.(string)
		if !okStr {
			return sel, &httpx.FieldError{Field: "/selection/profile_id", Message: "selection.profile_id must be a string"}
		}
		sel.ProfileID = strings.TrimSpace(s)
	}
	if v, ok := m["profile_text"]; ok && v != nil {
		s, okStr := v.(string)
		if !okStr {
			return sel, &httpx.FieldError{Field: "/selection/profile_text", Message: "selection.profile_text must be a string"}
		}
		sel.ProfileText = s
	}
	if v, ok := m["model_ref"]; ok && v != nil {
		s, okStr := v.(string)
		if !okStr {
			return sel, &httpx.FieldError{Field: "/selection/model_ref", Message: "selection.model_ref must be a string"}
		}
		sel.ModelRef = strings.TrimSpace(s)
	}
	if v, ok := m["reasoning_effort"]; ok && v != nil {
		s, okStr := v.(string)
		if !okStr {
			return sel, &httpx.FieldError{Field: "/selection/reasoning_effort", Message: "selection.reasoning_effort must be a string"}
		}
		sel.ReasoningEffort = modelselect.ReasoningEffort(strings.TrimSpace(s))
		if sel.ReasoningEffort != "" && !sel.ReasoningEffort.Valid() {
			return sel, &httpx.FieldError{Field: "/selection/reasoning_effort", Message: "selection.reasoning_effort must be one of auto, none, low, medium, high, max"}
		}
	}

	if err := modelselect.ValidateModelSelection(sel); err != nil {
		pointer := "/selection"
		if sel.Mode == modelselect.SelectionModeManual && errors.Is(err, modelselect.ErrInvalidModelRef) {
			pointer = "/selection/model_ref"
		}
		return sel, &httpx.FieldError{Field: pointer, Message: err.Error()}
	}
	return sel, nil
}

func parseMessageBlocks(body map[string]any) ([]gen.EventMessageBlock, *httpx.FieldError) {
	if rawBlocks, exists := body["blocks"]; exists && rawBlocks != nil {
		arr, ok := rawBlocks.([]any)
		if !ok {
			return nil, &httpx.FieldError{Field: "/blocks", Message: "blocks must be an array"}
		}
		if len(arr) == 0 {
			return nil, &httpx.FieldError{Field: "/blocks", Message: "blocks must not be empty"}
		}
		out := make([]gen.EventMessageBlock, 0, len(arr))
		for i, item := range arr {
			obj, okObj := item.(map[string]any)
			if !okObj {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/blocks/%d", i), Message: "block must be an object"}
			}
			kindRaw, hasKind := obj["kind"]
			kindStr, okKind := kindRaw.(string)
			kindStr = strings.TrimSpace(kindStr)
			if !hasKind || !okKind || kindStr == "" {
				return nil, &httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/kind", i), Message: "block kind is required"}
			}
			blk := gen.EventMessageBlock{Kind: kindStr}
			if t, ok := obj["text"]; ok && t != nil {
				ts, okStr := t.(string)
				if !okStr {
					return nil, &httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/text", i), Message: "block text must be a string"}
				}
				blk.Text = ts
			}
			if ref, ok := obj["ref"]; ok && ref != nil {
				rs, okStr := ref.(string)
				if !okStr {
					return nil, &httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/ref", i), Message: "block ref must be a string"}
				}
				blk.Ref = rs
			} else if sha, ok := obj["blob_sha"]; ok && sha != nil {
				ss, okStr := sha.(string)
				if !okStr {
					return nil, &httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/blob_sha", i), Message: "block blob_sha must be a string"}
				}
				blk.Ref = ss
			}
			if mimeType, ok := obj["mime_type"]; ok && mimeType != nil {
				ms, okStr := mimeType.(string)
				if !okStr {
					return nil, &httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/mime_type", i), Message: "block mime_type must be a string"}
				}
				blk.MIMEType = ms
			} else if mime, ok := obj["mime"]; ok && mime != nil {
				ms, okStr := mime.(string)
				if !okStr {
					return nil, &httpx.FieldError{Field: fmt.Sprintf("/blocks/%d/mime", i), Message: "block mime must be a string"}
				}
				blk.MIMEType = ms
			}
			out = append(out, blk)
		}
		return out, nil
	}

	for _, key := range []string{"text", "content"} {
		if raw, exists := body[key]; exists && raw != nil {
			s, ok := raw.(string)
			if !ok {
				return nil, &httpx.FieldError{Field: "/" + key, Message: key + " must be a string"}
			}
			if strings.TrimSpace(s) == "" {
				return nil, &httpx.FieldError{Field: "/" + key, Message: key + " must not be empty"}
			}
			return []gen.EventMessageBlock{{Kind: "text", Text: s}}, nil
		}
	}

	return nil, &httpx.FieldError{Field: "/blocks", Message: "message requires non-empty blocks, text, content, or selection_id"}
}

func decodeStagedPromptPayload(payload []byte) ([]gen.EventMessageBlock, string, string, modelselect.ModelSelection, bool, *httpx.FieldError) {
	trimmed := bytes.TrimSpace(payload)
	if len(trimmed) == 0 {
		return nil, "", "", modelselect.ModelSelection{}, false, &httpx.FieldError{
			Field:   "/selection_id",
			Message: "staged prompt payload is empty",
		}
	}
	var m map[string]any
	if err := json.Unmarshal(trimmed, &m); err != nil || m == nil {
		// Treat raw UTF-8 staged text as a single text block.
		return []gen.EventMessageBlock{{Kind: "text", Text: string(trimmed)}}, "", "", modelselect.ModelSelection{}, false, nil
	}
	blocks, blkErr := parseMessageBlocks(m)
	if blkErr != nil {
		return nil, "", "", modelselect.ModelSelection{}, false, blkErr
	}
	var origin, parentRun string
	if v, ok := m["origin"].(string); ok {
		origin = strings.TrimSpace(v)
	}
	if v, ok := m["parent_run"].(string); ok {
		parentRun = strings.TrimSpace(v)
	}
	var sel modelselect.ModelSelection
	var hasSel bool
	if rawSel, ok := m["selection"].(map[string]any); ok {
		if parsedSel, sErr := parseModelSelectionMap(rawSel); sErr == nil {
			sel = parsedSel
			hasSel = true
		}
	}
	return blocks, origin, parentRun, sel, hasSel, nil
}

func writeFieldError(w http.ResponseWriter, ctx context.Context, pointer, detail string) {
	httpx.WriteProblem(w, httpx.Problem{
		Type:    httpx.DefaultProblemType,
		Title:   http.StatusText(http.StatusUnprocessableEntity),
		Status:  http.StatusUnprocessableEntity,
		Code:    httpx.CodeValidationFailed,
		Detail:  detail,
		Pointer: pointer,
		TraceID: httpx.TraceIDFromContext(ctx),
	})
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func pinPtr(p RunSelectionPin) *RunSelectionPin {
	if p.IsZero() {
		return nil
	}
	cp := p
	return &cp
}
