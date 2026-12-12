package extras

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/mail"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tools/ask"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ElicitationAction is the MCP elicitation response action sent back to the server.
type ElicitationAction string

const (
	// ElicitationAccept indicates the person accepted and provided schema-valid values.
	ElicitationAccept ElicitationAction = "accept"
	// ElicitationDecline indicates the person explicitly declined the server's request.
	ElicitationDecline ElicitationAction = "decline"
	// ElicitationCancel indicates the person dismissed/cancelled the card or the wait timed out.
	ElicitationCancel ElicitationAction = "cancel"

	// MaxElicitationMessageBytes caps sanitized server elicitation prompt text.
	MaxElicitationMessageBytes = 2048
	// MaxElicitationSchemaBytes caps raw requestedSchema JSON size (32 KiB).
	MaxElicitationSchemaBytes = 32 * 1024
	// MaxElicitationProperties caps the number of fields in one elicitation schema.
	MaxElicitationProperties = 20
	// MaxFieldLabelBytes caps sanitized schema field titles, descriptions, and enum labels.
	MaxFieldLabelBytes = 256
)

// Valid reports whether a is one of the canonical MCP elicitation actions.
func (a ElicitationAction) Valid() bool {
	switch a {
	case ElicitationAccept, ElicitationDecline, ElicitationCancel:
		return true
	default:
		return false
	}
}

var (
	// ErrInvalidElicitationSchema indicates a malformed or unsupported MCP requestedSchema.
	ErrInvalidElicitationSchema = fmt.Errorf("mcp extras: invalid elicitation schema: %w", ports.ErrInvalidInput)
	// ErrInvalidElicitationValue indicates user-submitted values did not satisfy requestedSchema.
	ErrInvalidElicitationValue = fmt.Errorf("mcp extras: invalid elicitation answer value: %w", ports.ErrInvalidInput)
	// ErrElicitationNotFound indicates no elicitation card exists with that ID in the caller's tenant.
	ErrElicitationNotFound = fmt.Errorf("mcp extras: elicitation not found: %w", ports.ErrNotFound)
)

// ElicitationRequest represents an MCP server `elicitation/create` request issued during a tool call.
// Every string originating from the server (Message, RequestedSchema labels) is untrusted.
type ElicitationRequest struct {
	RequestID       string          `json:"request_id,omitempty"`
	AccountID       string          `json:"account_id,omitempty"`
	BotID           string          `json:"bot_id,omitempty"`
	ConversationID  string          `json:"conversation_id,omitempty"`
	RunID           string          `json:"run_id,omitempty"`
	CallID          string          `json:"call_id,omitempty"`
	ServerID        string          `json:"server_id,omitempty"`
	ServerName      string          `json:"server_name"`
	ToolName        string          `json:"tool_name,omitempty"`
	Message         string          `json:"message"`
	RequestedSchema json.RawMessage `json:"requestedSchema,omitempty"`
	ExpiresInSec    int             `json:"expires_in_sec,omitempty"`
}

// ElicitationResponse is the MCP elicitation response returned to the MCP server.
// Content is populated only when Action == ElicitationAccept and omitted for decline/cancel.
type ElicitationResponse struct {
	Action  ElicitationAction `json:"action"`
	Content map[string]any    `json:"content,omitempty"`
}

// ElicitationField describes one sanitized primitive field parsed from RequestedSchema.
type ElicitationField struct {
	Name        string   `json:"name"`
	Type        string   `json:"type"` // string | number | integer | boolean
	Title       string   `json:"title,omitempty"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Format      string   `json:"format,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	EnumNames   []string `json:"enum_names,omitempty"`
	MinLength   *int     `json:"min_length,omitempty"`
	MaxLength   *int     `json:"max_length,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
	Default     any      `json:"default,omitempty"`
}

// ParsedElicitationSchema holds the validated, sanitized flat-object schema for an elicitation.
type ParsedElicitationSchema struct {
	Title       string             `json:"title,omitempty"`
	Description string             `json:"description,omitempty"`
	Fields      []ElicitationField `json:"fields,omitempty"`
	Required    []string           `json:"required,omitempty"`
}

// ElicitationCard links an MCP server elicitation request to its backing RUN-ASK QuestionCard.
type ElicitationCard struct {
	CardID     string                  `json:"card_id"`
	RequestID  string                  `json:"request_id"`
	AccountID  string                  `json:"account_id"`
	BotID      string                  `json:"bot_id"`
	RunID      string                  `json:"run_id"`
	ServerID   string                  `json:"server_id"`
	ServerName string                  `json:"server_name"`
	ToolName   string                  `json:"tool_name,omitempty"`
	Message    string                  `json:"message"`
	Schema     ParsedElicitationSchema `json:"schema"`
	Question   ask.QuestionCard        `json:"question"`
	Status     string                  `json:"status"`
	Action     ElicitationAction       `json:"action,omitempty"`
	AnsweredBy string                  `json:"answered_by,omitempty"`
	CreatedAt  time.Time               `json:"created_at"`
	UpdatedAt  time.Time               `json:"updated_at"`
}

// ElicitationAnswerInput carries a human's decision (`accept`, `decline`, or `cancel`)
// for a pending elicitation question card.
type ElicitationAnswerInput struct {
	CardID         string
	Action         ElicitationAction
	Values         map[string]any
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// ElicitationAnswerResult returns the resolved card, the MCP ElicitationResponse delivered
// to the server, and the underlying RUN-ASK QuestionAnswerResult.
type ElicitationAnswerResult struct {
	Card     ElicitationCard
	Response ElicitationResponse
	Ask      ask.QuestionAnswerResult
}

// ElicitationResponder receives the MCP ElicitationResponse to transmit back to the server.
type ElicitationResponder func(ctx context.Context, requestID string, resp ElicitationResponse) error

// ElicitationCallback is invoked by an MCP session when a server sends `elicitation/create`
// mid-tool-call.
type ElicitationCallback func(ctx context.Context, req ElicitationRequest) (ElicitationResponse, error)

// ElicitingSession is an optional extension interface for MCP sessions capable of
// issuing server-to-client elicitation requests during a tool invocation.
type ElicitingSession interface {
	ports.MCPSession
	CallWithElicitation(ctx context.Context, name string, args map[string]any, onElicit ElicitationCallback) (*ports.MCPToolResult, error)
}

// ElicitationConfig configures an ElicitationHandler.
type ElicitationConfig struct {
	// AskToolset creates and resolves RUN-ASK question cards. When nil, a default ask.Toolset is created.
	AskToolset *ask.Toolset
	// Responder optionally transmits ElicitationResponse payloads back to the server transport
	// when AnswerElicitation resolves a parked card asynchronously.
	Responder ElicitationResponder
	// OnCardCreated is optionally called immediately after a RUN-ASK question card is posted
	// (useful for pushing notifications or driving deterministic tests during synchronous Elicit waits).
	OnCardCreated func(ctx context.Context, card ElicitationCard)
	// Clock supplies deterministic timestamps. Defaults to ports.RealClock{}.
	Clock ports.Clock
	// Telemetry wires optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
	// Scrub optionally applies additional secret redaction to server-supplied strings.
	Scrub func(string) string
	// IDGen optionally supplies deterministic request IDs in tests.
	IDGen func(prefix string) string
}

type elicitKey struct {
	accountID string
	cardID    string
}

type elicitRecord struct {
	card           ElicitationCard
	inFlight       bool
	resolved       bool
	idempotencyKey string
	cachedResp     ElicitationResponse
	cachedAsk      ask.QuestionAnswerResult
	respCh         chan ElicitationResponse
	responder      ElicitationResponder
}

// ElicitationHandler bridges MCP server `elicitation/create` requests to HUGO's
// RUN-ASK question cards, sanitizing untrusted server prompt/schema strings and
// delivering `accept`, `decline`, or `cancel` responses cleanly back to the server.
type ElicitationHandler struct {
	askToolset    *ask.Toolset
	responder     ElicitationResponder
	onCardCreated func(ctx context.Context, card ElicitationCard)
	clock         ports.Clock
	tracer        trace.Tracer
	logger        *slog.Logger
	scrubFn       func(string) string
	idGen         func(prefix string) string
	idSeq         atomic.Uint64

	mu      sync.Mutex
	records map[elicitKey]*elicitRecord
}

// NewElicitationHandler constructs an ElicitationHandler from cfg.
func NewElicitationHandler(cfg ElicitationConfig) (*ElicitationHandler, error) {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	askTS := cfg.AskToolset
	if askTS == nil {
		var err error
		askTS, err = ask.New(ask.Config{
			Clock:     clk,
			Telemetry: cfg.Telemetry,
			Scrub:     cfg.Scrub,
			IDGen:     cfg.IDGen,
		})
		if err != nil {
			return nil, fmt.Errorf("mcp extras: init ask toolset: %w", err)
		}
	}
	tracer, logger := resolveTelemetry(cfg.Telemetry, "hugo.mcp.extras.elicit")
	return &ElicitationHandler{
		askToolset:    askTS,
		responder:     cfg.Responder,
		onCardCreated: cfg.OnCardCreated,
		clock:         clk,
		tracer:        tracer,
		logger:        logger,
		scrubFn:       cfg.Scrub,
		idGen:         cfg.IDGen,
		records:       make(map[elicitKey]*elicitRecord),
	}, nil
}

// AskToolset returns the backing *ask.Toolset holding the RUN-ASK QuestionCards.
func (h *ElicitationHandler) AskToolset() *ask.Toolset {
	return h.askToolset
}

// StartElicitation validates and sanitizes req, creates a backing RUN-ASK question card
// via *ask.Toolset, and returns both the ElicitationCard and the *park.WaitUserError
// needed to park a run in waiting_user.
func (h *ElicitationHandler) StartElicitation(
	ctx context.Context,
	req ElicitationRequest,
	responder ElicitationResponder,
) (ElicitationCard, *park.WaitUserError, error) {
	ctx, span := h.tracer.Start(ctx, "mcp.extras.elicit.start")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ElicitationCard{}, nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ElicitationCard{}, nil, err
	}
	if explicit := strings.TrimSpace(req.AccountID); explicit != "" && explicit != acct {
		return ElicitationCard{}, nil, fmt.Errorf("%w: account_id mismatch", ports.ErrInvalidInput)
	}

	serverName := sanitizeServerText(req.ServerName, h.scrubFn, 128)
	if serverName == "" {
		return ElicitationCard{}, nil, fmt.Errorf("%w: server_name is required", ports.ErrInvalidInput)
	}
	sanitizedMsg := sanitizeServerText(req.Message, h.scrubFn, MaxElicitationMessageBytes)
	if sanitizedMsg == "" {
		return ElicitationCard{}, nil, fmt.Errorf("%w: elicitation message is required", ports.ErrInvalidInput)
	}

	parsedSchema, err := ParseElicitationSchema(req.RequestedSchema, h.scrubFn)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_schema")
		logExtrasOutcome(ctx, h.logger, acct, req.BotID, req.RunID, "elicit.start", "invalid_schema")
		return ElicitationCard{}, nil, err
	}

	askArgs := h.buildAskUserArgs(serverName, sanitizedMsg, parsedSchema, req.ExpiresInSec)
	rawArgs, err := json.Marshal(askArgs)
	if err != nil {
		return ElicitationCard{}, nil, fmt.Errorf("mcp extras: marshal ask_user args: %w", err)
	}

	tc := loop.ToolContext{
		AccountID:      acct,
		BotID:          strings.TrimSpace(req.BotID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		RunID:          strings.TrimSpace(req.RunID),
		Call: ports.ToolCall{
			ID:        strings.TrimSpace(req.CallID),
			Name:      ask.ToolAskUser,
			Arguments: rawArgs,
		},
	}

	_, askErr := h.askToolset.AskUserHandler(ctx, tc)
	waitErr, ok := park.AsWaitUser(askErr)
	if !ok {
		if askErr == nil {
			askErr = errors.New("mcp extras: ask_user did not return WaitUserError")
		}
		span.RecordError(askErr)
		span.SetStatus(codes.Error, "ask_failed")
		return ElicitationCard{}, nil, askErr
	}

	qCard, err := h.askToolset.GetQuestionCard(ctx, waitErr.Request.WaitID)
	if err != nil {
		return ElicitationCard{}, nil, err
	}

	reqID := strings.TrimSpace(req.RequestID)
	if reqID == "" {
		reqID = h.nextID("elicit")
	}
	now := h.clock.Now().UTC()

	card := ElicitationCard{
		CardID:     qCard.ID,
		RequestID:  reqID,
		AccountID:  acct,
		BotID:      strings.TrimSpace(req.BotID),
		RunID:      strings.TrimSpace(req.RunID),
		ServerID:   strings.TrimSpace(req.ServerID),
		ServerName: serverName,
		ToolName:   sanitizeServerText(req.ToolName, h.scrubFn, 128),
		Message:    sanitizedMsg,
		Schema:     parsedSchema,
		Question:   qCard,
		Status:     ask.CardStatusPending,
		CreatedAt:  now,
		UpdatedAt:  now,
	}

	effectiveResponder := responder
	if effectiveResponder == nil {
		effectiveResponder = h.responder
	}

	rec := &elicitRecord{
		card:      cloneElicitationCard(card),
		respCh:    make(chan ElicitationResponse, 1),
		responder: effectiveResponder,
	}

	h.mu.Lock()
	h.records[elicitKey{accountID: acct, cardID: card.CardID}] = rec
	h.mu.Unlock()

	if h.onCardCreated != nil {
		h.onCardCreated(ctx, cloneElicitationCard(card))
	}

	span.SetAttributes(attribute.Int("mcp.elicit.field_count", len(parsedSchema.Fields)))
	logExtrasOutcome(ctx, h.logger, acct, card.BotID, card.RunID, "elicit.start", "pending")
	return cloneElicitationCard(card), waitErr, nil
}

// Elicit creates a RUN-ASK question card for req and blocks until a human resolves it
// via AnswerElicitation (returning accept/decline/cancel) or ctx expires/cancels
// (delivering cancel cleanly to the server).
func (h *ElicitationHandler) Elicit(ctx context.Context, req ElicitationRequest) (ElicitationResponse, error) {
	ctx, span := h.tracer.Start(ctx, "mcp.extras.elicit.await")
	defer span.End()

	card, _, err := h.StartElicitation(ctx, req, nil)
	if err != nil {
		return ElicitationResponse{}, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ElicitationResponse{}, err
	}

	h.mu.Lock()
	rec := h.records[elicitKey{accountID: acct, cardID: card.CardID}]
	h.mu.Unlock()
	if rec == nil {
		return ElicitationResponse{Action: ElicitationCancel}, ErrElicitationNotFound
	}

	select {
	case resp := <-rec.respCh:
		span.SetAttributes(attribute.String("mcp.elicit.action", string(resp.Action)))
		return cloneElicitationResponse(resp), nil
	case <-ctx.Done():
		cancelResp := ElicitationResponse{Action: ElicitationCancel}
		shouldCancelAsk := false
		h.mu.Lock()
		if !rec.resolved && !rec.inFlight {
			rec.resolved = true
			rec.card.Status = ask.CardStatusCancelled
			rec.card.Action = ElicitationCancel
			rec.card.UpdatedAt = h.clock.Now().UTC()
			rec.cachedResp = cancelResp
			shouldCancelAsk = true
		} else if rec.resolved {
			cancelResp = cloneElicitationResponse(rec.cachedResp)
		}
		h.mu.Unlock()
		if shouldCancelAsk {
			cancelCtx := context.WithoutCancel(ctx)
			_, _ = h.askToolset.AnswerQuestion(cancelCtx, ask.QuestionAnswerInput{
				CardID:     card.CardID,
				Cancelled:  true,
				AnsweredBy: "system:cancelled",
				Origin:     "user",
			})
		}
		logExtrasOutcome(ctx, h.logger, acct, card.BotID, card.RunID, "elicit.await", string(cancelResp.Action))
		return cancelResp, ctx.Err()
	}
}

// AnswerElicitation records a human's accept, decline, or cancel decision for a
// pending elicitation card, resolves the backing RUN-ASK QuestionCard, and delivers
// the MCP ElicitationResponse to the waiting server/responder.
//
// Untrusted sources are strictly rejected with ask.ErrUntrustedAnswer (DOMAIN-FLOWS.md F2).
func (h *ElicitationHandler) AnswerElicitation(ctx context.Context, in ElicitationAnswerInput) (ElicitationAnswerResult, error) {
	ctx, span := h.tracer.Start(ctx, "mcp.extras.elicit.answer")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ElicitationAnswerResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ElicitationAnswerResult{}, err
	}
	if err := validateHumanElicitSource(in.AnsweredBy, in.Origin, in.Untrusted); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		logExtrasOutcome(ctx, h.logger, acct, "", "", "elicit.answer", "untrusted_rejected")
		return ElicitationAnswerResult{}, err
	}
	if !in.Action.Valid() {
		return ElicitationAnswerResult{}, fmt.Errorf("%w: unsupported elicitation action %q", ports.ErrInvalidInput, in.Action)
	}
	cardID := strings.TrimSpace(in.CardID)
	if cardID == "" {
		return ElicitationAnswerResult{}, fmt.Errorf("%w: card_id is required", ports.ErrInvalidInput)
	}
	idemKey := strings.TrimSpace(in.IdempotencyKey)

	h.mu.Lock()
	key := elicitKey{accountID: acct, cardID: cardID}
	rec, ok := h.records[key]
	if !ok {
		h.mu.Unlock()
		return ElicitationAnswerResult{}, ErrElicitationNotFound
	}
	if rec.inFlight {
		h.mu.Unlock()
		return ElicitationAnswerResult{}, ask.ErrCardAlreadyResolved
	}
	if rec.resolved {
		if idemKey != "" && rec.idempotencyKey == idemKey {
			res := ElicitationAnswerResult{
				Card:     cloneElicitationCard(rec.card),
				Response: cloneElicitationResponse(rec.cachedResp),
				Ask:      rec.cachedAsk,
			}
			h.mu.Unlock()
			return res, nil
		}
		h.mu.Unlock()
		return ElicitationAnswerResult{}, ask.ErrCardAlreadyResolved
	}
	rec.inFlight = true
	cardSnap := cloneElicitationCard(rec.card)
	h.mu.Unlock()

	clearInFlight := func() {
		h.mu.Lock()
		rec.inFlight = false
		h.mu.Unlock()
	}

	// Build and validate MCP ElicitationResponse + backing RUN-ASK answer input.
	var (
		mcpResp  ElicitationResponse
		askInput ask.QuestionAnswerInput
	)
	askInput = ask.QuestionAnswerInput{
		CardID:         cardID,
		AnsweredBy:     strings.TrimSpace(in.AnsweredBy),
		Origin:         in.Origin,
		Untrusted:      in.Untrusted,
		IdempotencyKey: idemKey,
	}

	switch in.Action {
	case ElicitationAccept:
		validated, err := ValidateElicitationValues(cardSnap.Schema, in.Values)
		if err != nil {
			clearInFlight()
			span.RecordError(err)
			span.SetStatus(codes.Error, "invalid_values")
			return ElicitationAnswerResult{}, err
		}
		mcpResp = ElicitationResponse{
			Action:  ElicitationAccept,
			Content: validated,
		}
		if len(cardSnap.Question.Choices) > 0 && len(cardSnap.Schema.Fields) == 1 {
			field := cardSnap.Schema.Fields[0]
			if v, exists := validated[field.Name]; exists && v != nil {
				askInput.Selected = formatSingleChoiceValue(v)
			} else {
				askInput.Text = "elicitation accepted (0 field(s))"
			}
		} else {
			askInput.Text = fmt.Sprintf("elicitation accepted (%d field(s))", len(validated))
		}

	case ElicitationDecline:
		mcpResp = ElicitationResponse{Action: ElicitationDecline}
		askInput.Cancelled = true

	case ElicitationCancel:
		mcpResp = ElicitationResponse{Action: ElicitationCancel}
		askInput.Cancelled = true
	}

	askRes, err := h.askToolset.AnswerQuestion(ctx, askInput)
	if err != nil {
		clearInFlight()
		span.RecordError(err)
		span.SetStatus(codes.Error, "ask_answer_failed")
		return ElicitationAnswerResult{}, err
	}

	now := h.clock.Now().UTC()
	h.mu.Lock()
	rec.inFlight = false
	if rec.resolved {
		if idemKey != "" && rec.idempotencyKey == idemKey {
			res := ElicitationAnswerResult{
				Card:     cloneElicitationCard(rec.card),
				Response: cloneElicitationResponse(rec.cachedResp),
				Ask:      rec.cachedAsk,
			}
			h.mu.Unlock()
			return res, nil
		}
		h.mu.Unlock()
		return ElicitationAnswerResult{}, ask.ErrCardAlreadyResolved
	}
	rec.resolved = true
	rec.idempotencyKey = idemKey
	rec.card.Question = askRes.Card
	rec.card.Status = askRes.Card.Status
	rec.card.Action = mcpResp.Action
	rec.card.AnsweredBy = strings.TrimSpace(in.AnsweredBy)
	rec.card.UpdatedAt = now
	rec.cachedResp = cloneElicitationResponse(mcpResp)
	rec.cachedAsk = askRes
	responder := rec.responder
	finalCard := cloneElicitationCard(rec.card)
	respCh := rec.respCh
	h.mu.Unlock()

	// Deliver to synchronous Elicit waiter (non-blocking buffered send).
	select {
	case respCh <- cloneElicitationResponse(mcpResp):
	default:
	}

	// Deliver to async transport responder when configured.
	if responder != nil {
		if err := responder(ctx, finalCard.RequestID, cloneElicitationResponse(mcpResp)); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "responder_failed")
			logExtrasOutcome(ctx, h.logger, acct, finalCard.BotID, finalCard.RunID, "elicit.answer", "responder_failed")
			return ElicitationAnswerResult{
				Card:     finalCard,
				Response: cloneElicitationResponse(mcpResp),
				Ask:      askRes,
			}, err
		}
	}

	span.SetAttributes(attribute.String("mcp.elicit.action", string(mcpResp.Action)))
	logExtrasOutcome(ctx, h.logger, acct, finalCard.BotID, finalCard.RunID, "elicit.answer", string(mcpResp.Action))
	return ElicitationAnswerResult{
		Card:     finalCard,
		Response: cloneElicitationResponse(mcpResp),
		Ask:      askRes,
	}, nil
}

// GetCard returns a tenant-scoped copy of an ElicitationCard by cardID.
func (h *ElicitationHandler) GetCard(ctx context.Context, cardID string) (ElicitationCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ElicitationCard{}, err
	}
	id := strings.TrimSpace(cardID)
	if id == "" {
		return ElicitationCard{}, fmt.Errorf("%w: card_id is required", ports.ErrInvalidInput)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	rec, ok := h.records[elicitKey{accountID: acct, cardID: id}]
	if !ok {
		return ElicitationCard{}, ErrElicitationNotFound
	}
	return cloneElicitationCard(rec.card), nil
}

// CallTool executes an MCP tool call on sess, routing any server-initiated
// `elicitation/create` requests through h.Elicit. When a person declines an
// elicitation and the server finishes or signals decline, CallTool ends cleanly
// with Untrusted=true and without surfacing an unhandled error.
func (h *ElicitationHandler) CallTool(
	ctx context.Context,
	sess ElicitingSession,
	meta ElicitationRequest,
	toolName string,
	args map[string]any,
) (*ports.MCPToolResult, error) {
	if sess == nil {
		return nil, fmt.Errorf("%w: eliciting session is required", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}

	var lastAction atomic.Value
	res, err := sess.CallWithElicitation(ctx, toolName, args, func(eCtx context.Context, req ElicitationRequest) (ElicitationResponse, error) {
		merged := req
		if merged.AccountID == "" {
			merged.AccountID = acct
		}
		if merged.BotID == "" {
			merged.BotID = meta.BotID
		}
		if merged.ConversationID == "" {
			merged.ConversationID = meta.ConversationID
		}
		if merged.RunID == "" {
			merged.RunID = meta.RunID
		}
		if merged.CallID == "" {
			merged.CallID = meta.CallID
		}
		if merged.ServerID == "" {
			merged.ServerID = meta.ServerID
		}
		if merged.ServerName == "" {
			merged.ServerName = meta.ServerName
		}
		if merged.ToolName == "" {
			merged.ToolName = toolName
		}
		resp, elicitErr := h.Elicit(eCtx, merged)
		lastAction.Store(resp.Action)
		return resp, elicitErr
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		action, _ := lastAction.Load().(ElicitationAction)
		if action == ElicitationDecline || action == ElicitationCancel {
			return &ports.MCPToolResult{
				Content: []ports.MCPContent{{
					Type: "text",
					Text: fmt.Sprintf("Tool call ended cleanly after user %s elicitation.", action),
				}},
				IsError: false,
			}, nil
		}
		return &ports.MCPToolResult{}, nil
	}
	return res, nil
}

// ParseElicitationSchema validates and sanitizes an MCP `requestedSchema` JSON Schema object.
// Per the MCP Elicitation specification, only flat `"type": "object"` schemas containing
// primitive properties (`string`, `number`, `integer`, `boolean`) are accepted.
func ParseElicitationSchema(raw json.RawMessage, scrubFn func(string) string) (ParsedElicitationSchema, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ParsedElicitationSchema{}, nil
	}
	if len(trimmed) > MaxElicitationSchemaBytes {
		return ParsedElicitationSchema{}, fmt.Errorf("%w: schema exceeds %d bytes", ErrInvalidElicitationSchema, MaxElicitationSchemaBytes)
	}

	var doc struct {
		Type        string                     `json:"type"`
		Title       string                     `json:"title"`
		Description string                     `json:"description"`
		Properties  map[string]json.RawMessage `json:"properties"`
		Required    []string                   `json:"required"`
	}
	if err := json.Unmarshal(trimmed, &doc); err != nil {
		return ParsedElicitationSchema{}, fmt.Errorf("%w: malformed JSON", ErrInvalidElicitationSchema)
	}
	if doc.Type != "" && doc.Type != "object" {
		return ParsedElicitationSchema{}, fmt.Errorf("%w: root schema type must be \"object\", got %q", ErrInvalidElicitationSchema, doc.Type)
	}
	if len(doc.Properties) > MaxElicitationProperties {
		return ParsedElicitationSchema{}, fmt.Errorf("%w: properties exceed limit of %d", ErrInvalidElicitationSchema, MaxElicitationProperties)
	}

	reqSet := make(map[string]struct{}, len(doc.Required))
	reqList := make([]string, 0, len(doc.Required))
	for _, r := range doc.Required {
		name := strings.TrimSpace(r)
		if name == "" {
			continue
		}
		if _, ok := doc.Properties[name]; !ok {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: required property %q not defined in properties", ErrInvalidElicitationSchema, name)
		}
		if _, dup := reqSet[name]; !dup {
			reqSet[name] = struct{}{}
			reqList = append(reqList, name)
		}
	}
	sort.Strings(reqList)

	propNames := make([]string, 0, len(doc.Properties))
	for name := range doc.Properties {
		propNames = append(propNames, name)
	}
	sort.Strings(propNames)

	fields := make([]ElicitationField, 0, len(propNames))
	for _, rawName := range propNames {
		if !isSafePropertyName(rawName) {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: unsafe property name %q", ErrInvalidElicitationSchema, rawName)
		}
		var prop struct {
			Type        string   `json:"type"`
			Title       string   `json:"title"`
			Description string   `json:"description"`
			Format      string   `json:"format"`
			Enum        []string `json:"enum"`
			EnumNames   []string `json:"enumNames"`
			MinLength   *int     `json:"minLength"`
			MaxLength   *int     `json:"maxLength"`
			Minimum     *float64 `json:"minimum"`
			Maximum     *float64 `json:"maximum"`
			Default     any      `json:"default"`
		}
		if err := json.Unmarshal(doc.Properties[rawName], &prop); err != nil {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: invalid property %q definition", ErrInvalidElicitationSchema, rawName)
		}
		switch prop.Type {
		case "string", "number", "integer", "boolean":
		default:
			return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q has unsupported type %q (only primitive types allowed)", ErrInvalidElicitationSchema, rawName, prop.Type)
		}
		if len(prop.Enum) > ask.MaxChoices {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q enum exceeds %d options", ErrInvalidElicitationSchema, rawName, ask.MaxChoices)
		}
		if len(prop.EnumNames) > ask.MaxChoices {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q enumNames exceeds %d options", ErrInvalidElicitationSchema, rawName, ask.MaxChoices)
		}
		if prop.MinLength != nil && *prop.MinLength < 0 {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q minLength must be >= 0", ErrInvalidElicitationSchema, rawName)
		}
		if prop.MaxLength != nil && *prop.MaxLength < 0 {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q maxLength must be >= 0", ErrInvalidElicitationSchema, rawName)
		}
		if prop.MinLength != nil && prop.MaxLength != nil && *prop.MinLength > *prop.MaxLength {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q minLength exceeds maxLength", ErrInvalidElicitationSchema, rawName)
		}
		if prop.Minimum != nil && prop.Maximum != nil && *prop.Minimum > *prop.Maximum {
			return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q minimum exceeds maximum", ErrInvalidElicitationSchema, rawName)
		}
		var sanitizedEnum, sanitizedEnumNames []string
		if len(prop.Enum) > 0 {
			if prop.Type != "string" {
				return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q enum is only supported for string type", ErrInvalidElicitationSchema, rawName)
			}
			sanitizedEnum = make([]string, 0, len(prop.Enum))
			seenEnum := make(map[string]struct{}, len(prop.Enum))
			for _, ev := range prop.Enum {
				cleanVal := sanitizeServerText(ev, scrubFn, MaxFieldLabelBytes)
				if cleanVal == "" {
					return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q enum contains empty option", ErrInvalidElicitationSchema, rawName)
				}
				if _, dup := seenEnum[cleanVal]; dup {
					return ParsedElicitationSchema{}, fmt.Errorf("%w: property %q enum contains duplicate option", ErrInvalidElicitationSchema, rawName)
				}
				seenEnum[cleanVal] = struct{}{}
				sanitizedEnum = append(sanitizedEnum, cleanVal)
			}
		}
		if len(prop.EnumNames) > 0 {
			sanitizedEnumNames = make([]string, 0, len(prop.EnumNames))
			for _, en := range prop.EnumNames {
				sanitizedEnumNames = append(sanitizedEnumNames, sanitizeServerText(en, scrubFn, MaxFieldLabelBytes))
			}
		}
		sanitizedDefault, err := sanitizePrimitiveDefault(rawName, prop.Type, prop.Default, scrubFn)
		if err != nil {
			return ParsedElicitationSchema{}, err
		}
		_, isReq := reqSet[rawName]
		fields = append(fields, ElicitationField{
			Name:        rawName,
			Type:        prop.Type,
			Title:       sanitizeServerText(prop.Title, scrubFn, MaxFieldLabelBytes),
			Description: sanitizeServerText(prop.Description, scrubFn, MaxFieldLabelBytes),
			Required:    isReq,
			Format:      strings.ToLower(strings.TrimSpace(prop.Format)),
			Enum:        sanitizedEnum,
			EnumNames:   sanitizedEnumNames,
			MinLength:   prop.MinLength,
			MaxLength:   prop.MaxLength,
			Minimum:     prop.Minimum,
			Maximum:     prop.Maximum,
			Default:     sanitizedDefault,
		})
	}

	return ParsedElicitationSchema{
		Title:       sanitizeServerText(doc.Title, scrubFn, MaxFieldLabelBytes),
		Description: sanitizeServerText(doc.Description, scrubFn, MaxFieldLabelBytes),
		Fields:      fields,
		Required:    reqList,
	}, nil
}

// ValidateElicitationValues checks human-supplied values against schema and returns a
// clean defensive copy suitable for ElicitationResponse.Content.
func ValidateElicitationValues(schema ParsedElicitationSchema, values map[string]any) (map[string]any, error) {
	byName := make(map[string]ElicitationField, len(schema.Fields))
	for _, f := range schema.Fields {
		byName[f.Name] = f
	}
	for k := range values {
		if _, ok := byName[k]; !ok {
			return nil, fmt.Errorf("%w: unexpected field %q", ErrInvalidElicitationValue, k)
		}
	}

	out := make(map[string]any, len(values))
	for _, f := range schema.Fields {
		val, present := values[f.Name]
		if !present || val == nil {
			if f.Required {
				return nil, fmt.Errorf("%w: required field %q is missing", ErrInvalidElicitationValue, f.Name)
			}
			continue
		}
		validated, err := validateFieldValue(f, val)
		if err != nil {
			return nil, err
		}
		out[f.Name] = validated
	}
	return out, nil
}

func validateFieldValue(f ElicitationField, raw any) (any, error) {
	switch f.Type {
	case "string":
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%w: field %q must be a string", ErrInvalidElicitationValue, f.Name)
		}
		if f.MinLength != nil && len([]rune(s)) < *f.MinLength {
			return nil, fmt.Errorf("%w: field %q shorter than minLength %d", ErrInvalidElicitationValue, f.Name, *f.MinLength)
		}
		if f.MaxLength != nil && len([]rune(s)) > *f.MaxLength {
			return nil, fmt.Errorf("%w: field %q exceeds maxLength %d", ErrInvalidElicitationValue, f.Name, *f.MaxLength)
		}
		if len(f.Enum) > 0 && !slices.Contains(f.Enum, s) {
			return nil, fmt.Errorf("%w: field %q must be one of the allowed enum values", ErrInvalidElicitationValue, f.Name)
		}
		if err := validateStringFormat(f.Name, f.Format, s); err != nil {
			return nil, err
		}
		return s, nil

	case "boolean":
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: field %q must be a boolean", ErrInvalidElicitationValue, f.Name)
		}
		return b, nil

	case "integer":
		iv, ok := toInt64(raw)
		if !ok {
			return nil, fmt.Errorf("%w: field %q must be an integer", ErrInvalidElicitationValue, f.Name)
		}
		fv := float64(iv)
		if f.Minimum != nil && fv < *f.Minimum {
			return nil, fmt.Errorf("%w: field %q below minimum %v", ErrInvalidElicitationValue, f.Name, *f.Minimum)
		}
		if f.Maximum != nil && fv > *f.Maximum {
			return nil, fmt.Errorf("%w: field %q above maximum %v", ErrInvalidElicitationValue, f.Name, *f.Maximum)
		}
		return iv, nil

	case "number":
		fv, ok := toFloat64(raw)
		if !ok || math.IsNaN(fv) || math.IsInf(fv, 0) {
			return nil, fmt.Errorf("%w: field %q must be a finite number", ErrInvalidElicitationValue, f.Name)
		}
		if f.Minimum != nil && fv < *f.Minimum {
			return nil, fmt.Errorf("%w: field %q below minimum %v", ErrInvalidElicitationValue, f.Name, *f.Minimum)
		}
		if f.Maximum != nil && fv > *f.Maximum {
			return nil, fmt.Errorf("%w: field %q above maximum %v", ErrInvalidElicitationValue, f.Name, *f.Maximum)
		}
		return fv, nil

	default:
		return nil, fmt.Errorf("%w: unsupported field type %q", ErrInvalidElicitationSchema, f.Type)
	}
}

func validateStringFormat(fieldName, format, val string) error {
	switch format {
	case "":
		return nil
	case "email":
		addr, err := mail.ParseAddress(val)
		if err != nil || addr.Address != val {
			return fmt.Errorf("%w: field %q must be a valid email address", ErrInvalidElicitationValue, fieldName)
		}
	case "uri":
		u, err := url.Parse(val)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("%w: field %q must be a valid URI", ErrInvalidElicitationValue, fieldName)
		}
	case "date":
		if _, err := time.Parse("2006-01-02", val); err != nil {
			return fmt.Errorf("%w: field %q must be an ISO date (YYYY-MM-DD)", ErrInvalidElicitationValue, fieldName)
		}
	case "date-time":
		if _, err := time.Parse(time.RFC3339, val); err != nil {
			return fmt.Errorf("%w: field %q must be an RFC3339 date-time", ErrInvalidElicitationValue, fieldName)
		}
	}
	return nil
}

func (h *ElicitationHandler) buildAskUserArgs(
	serverName string,
	sanitizedMsg string,
	schema ParsedElicitationSchema,
	expiresInSec int,
) ask.AskUserArgs {
	var prompt strings.Builder
	fmt.Fprintf(&prompt, "[MCP server %q requests input — untrusted server prompt]\n%s", serverName, sanitizedMsg)
	if len(schema.Fields) > 0 {
		prompt.WriteString("\nRequested fields:")
		for _, f := range schema.Fields {
			label := f.Name
			if f.Title != "" && f.Title != f.Name {
				label = fmt.Sprintf("%s (%s)", f.Title, f.Name)
			}
			reqMark := ""
			if f.Required {
				reqMark = ", required"
			}
			fmt.Fprintf(&prompt, "\n- %s [%s%s]", label, f.Type, reqMark)
			if f.Description != "" {
				fmt.Fprintf(&prompt, ": %s", f.Description)
			}
		}
	}

	promptText := truncateUTF8(prompt.String(), ask.MaxPromptBytes)
	args := ask.AskUserArgs{
		Prompt:       promptText,
		ExpiresInSec: expiresInSec,
	}

	// Single enum or boolean schema maps cleanly to a RUN-ASK multiple-choice card.
	if len(schema.Fields) == 1 {
		f := schema.Fields[0]
		if f.Type == "string" && len(f.Enum) > 0 && len(f.Enum) <= ask.MaxChoices {
			args.Choices = slices.Clone(f.Enum)
			args.AllowFreeText = !f.Required
		} else if f.Type == "boolean" {
			args.Choices = []string{"true", "false"}
			args.AllowFreeText = !f.Required
		}
	}
	return args
}

func validateHumanElicitSource(answeredBy, origin string, untrusted bool) error {
	if untrusted {
		return ask.ErrUntrustedAnswer
	}
	normOrigin := strings.ToLower(strings.TrimSpace(origin))
	switch normOrigin {
	case "", "user", "person":
	default:
		return fmt.Errorf("%w: non-human origin", ask.ErrUntrustedAnswer)
	}
	actor := strings.TrimSpace(answeredBy)
	if actor == "" {
		return fmt.Errorf("%w: answered_by human actor is required", ports.ErrInvalidInput)
	}
	lowerActor := strings.ToLower(actor)
	for _, prefix := range []string{"bot:", "mcp:", "page:", "email:", "file:", "webhook:", "routine:", "untrusted:"} {
		if strings.HasPrefix(lowerActor, prefix) {
			return fmt.Errorf("%w: non-human actor prefix", ask.ErrUntrustedAnswer)
		}
	}
	return nil
}

func isSafePropertyName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for _, r := range name {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func sanitizePrimitiveDefault(propName, propType string, raw any, scrubFn func(string) string) (any, error) {
	if raw == nil {
		return nil, nil
	}
	switch propType {
	case "string":
		s, ok := raw.(string)
		if !ok {
			return nil, fmt.Errorf("%w: property %q default must be a string", ErrInvalidElicitationSchema, propName)
		}
		return sanitizeServerText(s, scrubFn, MaxFieldLabelBytes), nil
	case "boolean":
		b, ok := raw.(bool)
		if !ok {
			return nil, fmt.Errorf("%w: property %q default must be a boolean", ErrInvalidElicitationSchema, propName)
		}
		return b, nil
	case "integer":
		iv, ok := toInt64(raw)
		if !ok {
			return nil, fmt.Errorf("%w: property %q default must be an integer", ErrInvalidElicitationSchema, propName)
		}
		return iv, nil
	case "number":
		fv, ok := toFloat64(raw)
		if !ok || math.IsNaN(fv) || math.IsInf(fv, 0) {
			return nil, fmt.Errorf("%w: property %q default must be a finite number", ErrInvalidElicitationSchema, propName)
		}
		return fv, nil
	default:
		return nil, fmt.Errorf("%w: property %q unsupported default for type %q", ErrInvalidElicitationSchema, propName, propType)
	}
}

func formatSingleChoiceValue(v any) string {
	switch tv := v.(type) {
	case string:
		return tv
	case bool:
		return strconv.FormatBool(tv)
	default:
		return fmt.Sprint(tv)
	}
}

func toInt64(raw any) (int64, bool) {
	switch v := raw.(type) {
	case int:
		return int64(v), true
	case int32:
		return int64(v), true
	case int64:
		return v, true
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || math.Trunc(v) != v {
			return 0, false
		}
		if v < math.MinInt64 || v > math.MaxInt64 {
			return 0, false
		}
		return int64(v), true
	case json.Number:
		i, err := v.Int64()
		return i, err == nil
	default:
		return 0, false
	}
}

func toFloat64(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int32:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func (h *ElicitationHandler) nextID(prefix string) string {
	if h.idGen != nil {
		if id := strings.TrimSpace(h.idGen(prefix)); id != "" {
			return id
		}
	}
	return fmt.Sprintf("%s_%d", prefix, h.idSeq.Add(1))
}

func cloneElicitationCard(c ElicitationCard) ElicitationCard {
	cp := c
	if c.Schema.Fields != nil {
		cp.Schema.Fields = make([]ElicitationField, len(c.Schema.Fields))
		for i, f := range c.Schema.Fields {
			fc := f
			if f.Enum != nil {
				fc.Enum = slices.Clone(f.Enum)
			}
			if f.EnumNames != nil {
				fc.EnumNames = slices.Clone(f.EnumNames)
			}
			cp.Schema.Fields[i] = fc
		}
	}
	if c.Schema.Required != nil {
		cp.Schema.Required = slices.Clone(c.Schema.Required)
	}
	if c.Question.Choices != nil {
		cp.Question.Choices = slices.Clone(c.Question.Choices)
	}
	return cp
}

func cloneElicitationResponse(r ElicitationResponse) ElicitationResponse {
	cp := ElicitationResponse{Action: r.Action}
	if r.Content != nil {
		cp.Content = make(map[string]any, len(r.Content))
		for k, v := range r.Content {
			cp.Content[k] = v
		}
	}
	return cp
}
