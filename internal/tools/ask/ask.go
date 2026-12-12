// Package ask implements HUGO's human-in-the-loop built-in tools (`ask_user`,
// `request_secret`, and `request_sign_in`) that post interactive cards or
// sign-in handoff requests and park the active run via internal/agent/park
// without ever leaking secret values into transcripts, event logs, checkpoints,
// or telemetry (docs/spec/DESIGN.md §5/§10/§15, docs/spec/DOMAIN-FLOWS.md F1/F2/F6).
package ask

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolAskUser is the registered built-in tool name for multiple-choice or free-text user questions.
	ToolAskUser = "ask_user"
	// ToolRequestSecret is the registered built-in tool name for masked secret entry into the keychain.
	ToolRequestSecret = "request_secret"
	// ToolRequestSignIn is the registered built-in tool name for interactive browser sign-in handoff.
	ToolRequestSignIn = "request_sign_in"

	// EventRunAsk is the canonical structured log event name for RUN-ASK outcomes.
	EventRunAsk = "run.run_ask"

	// QuestionModeChoice marks a question card with explicit multiple-choice options.
	QuestionModeChoice = "choice"
	// QuestionModeFreeText marks a question card accepting free-text input.
	QuestionModeFreeText = "free_text"

	// CardStatusPending indicates the card is awaiting a human answer.
	CardStatusPending = "pending"
	// CardStatusAnswered indicates a human answered the card.
	CardStatusAnswered = "answered"
	// CardStatusCancelled indicates a human cancelled the card.
	CardStatusCancelled = "cancelled"

	// MaxPromptBytes caps prompt and reason text placed on human-facing cards.
	MaxPromptBytes = 4096
	// MaxChoices caps the number of multiple-choice options on an ask_user card.
	MaxChoices = 20
	// MaxCardTTL caps explicit expires_in_sec values on cards and sign-in requests.
	MaxCardTTL = 7 * 24 * time.Hour

	// ResultCancelled is the canonical tool result string returned when a person cancels a card or sign-in.
	ResultCancelled = "cancelled"
)

var (
	// ErrUntrustedAnswer is returned when untrusted content or a non-human origin
	// attempts to answer a question card, submit a secret, or resolve a sign-in request
	// (docs/spec/DOMAIN-FLOWS.md F2).
	ErrUntrustedAnswer = errors.New("ask: untrusted source cannot answer user card")
	// ErrCardAlreadyResolved is returned when attempting to answer or cancel a card
	// that has already been answered or cancelled with a different idempotency key.
	ErrCardAlreadyResolved = fmt.Errorf("%w: card already resolved", ports.ErrConflict)
	// ErrCardExpired is returned when attempting to answer a card past its ExpiresAt timestamp.
	ErrCardExpired = fmt.Errorf("%w: card expired", ports.ErrConflict)
	// ErrInvalidChoice is returned when a multiple-choice answer does not match any choice on the card.
	ErrInvalidChoice = fmt.Errorf("%w: selected choice is not one of the card options", ports.ErrInvalidInput)
	// ErrSecretsUnavailable is returned when answering request_secret without a configured ports.Secrets store.
	ErrSecretsUnavailable = fmt.Errorf("%w: secrets store is not configured", ports.ErrProviderUnavailable)
)

var askUserInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"allow_free_text":{"description":"When choices are provided, whether the person may also enter custom free text (default false).","type":"boolean"},"choices":{"description":"Optional multiple-choice options. Omit for a free-text question card.","items":{"type":"string"},"maxItems":20,"type":"array"},"expires_in_sec":{"description":"Optional card expiration duration in seconds.","minimum":1,"type":"integer"},"prompt":{"description":"Plain-language question to ask the person.","type":"string"},"question":{"description":"Alias for prompt.","type":"string"}},"type":"object"}`)

var reHeaderSecret = regexp.MustCompile(`(?i)\b(authorization|cookie|set-cookie|x-bf-vk|x-api-key|x-hugo-token|x-auth-token)\b(\s*[:=]\s*)(?:("(?:\\.|[^"\\])*")|('(?:\\.|[^'\\])*')|([^\r\n;,"'}\]]+))`)

// Resumer resumes a parked run once a person answers or cancels a waiting_user card.
// *park.Manager satisfies Resumer directly.
type Resumer interface {
	Resume(ctx context.Context, req park.ResumeRequest) (*park.Result, error)
}

// Config configures a Toolset for ask_user, request_secret, and request_sign_in.
type Config struct {
	// Secrets stores secret values answered via request_secret under "keychain:<name>".
	Secrets ports.Secrets
	// Resumer optionally resumes parked runs when AnswerQuestion, AnswerSecret,
	// FinishSignIn, or CancelSignIn is invoked. *park.Manager implements Resumer.
	Resumer Resumer
	// DefaultComputerID is attached to sign-in requests when the model omits computer_id.
	DefaultComputerID string
	// DefaultHandoffMode sets the default sign-in handoff mode (defaults to HandoffModeBoxScreencast).
	DefaultHandoffMode string
	// DefaultBackendKind sets the default browser backend kind for sign-in requests (defaults to "box-chromedp").
	DefaultBackendKind string
	// Clock supplies timestamps for card creation, resolution, and expiry checks.
	Clock ports.Clock
	// Telemetry wires optional OTel tracer and structured logger.
	Telemetry *telemetry.Providers
	// Scrub optionally performs additional secret redaction on non-secret card prompts and summaries.
	Scrub func(string) string
	// IDGen optionally overrides deterministic wait/card/request ID generation in tests.
	IDGen func(prefix string) string
}

type cardKey struct {
	accountID string
	id        string
}

type signInCancelKey struct {
	accountID string
	runID     string
	site      string
}

type questionRecord struct {
	card           QuestionCard
	inFlight       bool
	idempotencyKey string
	cachedAnswer   *park.UserAnswer
	cachedResume   *park.Result
	cachedErr      error
}

type secretRecord struct {
	card           SecretCard
	inFlight       bool
	idempotencyKey string
	cachedAnswer   *park.UserAnswer
	cachedResume   *park.Result
	cachedErr      error
}

type signInRecord struct {
	req               SignInRequest
	inFlight          bool
	takeoverIdemKey   string
	resolutionIdemKey string
	cachedAnswer      *park.UserAnswer
	cachedResume      *park.Result
	cachedErr         error
}

// Toolset binds `ask_user`, `request_secret`, and `request_sign_in` to HUGO's
// run-parking, keychain secret storage, and sign-in request lifecycle.
type Toolset struct {
	secrets            ports.Secrets
	resumer            Resumer
	defaultComputerID  string
	defaultHandoffMode string
	defaultBackendKind string
	clock              ports.Clock
	tracer             trace.Tracer
	logger             *slog.Logger
	scrubFn            func(string) string
	idGen              func(prefix string) string
	idSeq              atomic.Uint64

	mu               sync.Mutex
	questions        map[cardKey]*questionRecord
	secretCards      map[cardKey]*secretRecord
	signIns          map[cardKey]*signInRecord
	cancelledSignIns map[signInCancelKey]bool
}

// New constructs a Toolset from cfg.
func New(cfg Config) (*Toolset, error) {
	handoffMode := strings.TrimSpace(cfg.DefaultHandoffMode)
	if handoffMode == "" {
		handoffMode = HandoffModeBoxScreencast
	}
	if !isValidHandoffMode(handoffMode) {
		return nil, fmt.Errorf("%w: unsupported default handoff_mode %q", ports.ErrInvalidInput, handoffMode)
	}

	backendKind := strings.TrimSpace(cfg.DefaultBackendKind)
	if backendKind == "" {
		backendKind = DefaultBackendKind
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	var (
		tracer trace.Tracer
		logger *slog.Logger
	)
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer("hugo.tools.ask")
		}
		logger = cfg.Telemetry.Logger
	}
	if tracer == nil {
		tracer = tracenoop.NewTracerProvider().Tracer("hugo.tools.ask")
	}
	if logger == nil {
		logger = telemetry.NewLogger("hugod", telemetry.WithLogOutput(io.Discard), telemetry.WithDisableOTelLogBridge())
	}

	return &Toolset{
		secrets:            cfg.Secrets,
		resumer:            cfg.Resumer,
		defaultComputerID:  strings.TrimSpace(cfg.DefaultComputerID),
		defaultHandoffMode: handoffMode,
		defaultBackendKind: backendKind,
		clock:              clk,
		tracer:             tracer,
		logger:             logger,
		scrubFn:            cfg.Scrub,
		idGen:              cfg.IDGen,
		questions:          make(map[cardKey]*questionRecord),
		secretCards:        make(map[cardKey]*secretRecord),
		signIns:            make(map[cardKey]*signInRecord),
		cancelledSignIns:   make(map[signInCancelKey]bool),
	}, nil
}

// SetResumer attaches or replaces the Resumer (such as *park.Manager) used to
// resume parked runs when cards or sign-in requests are resolved.
func (t *Toolset) SetResumer(r Resumer) {
	t.mu.Lock()
	t.resumer = r
	t.mu.Unlock()
}

// Register atomically registers `ask_user`, `request_secret`, and `request_sign_in`
// into reg with canonical JSON schemas, annotations, and action kinds.
func (t *Toolset) Register(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}

	type spec struct {
		name        string
		handler     loop.ToolHandler
		annotations *ports.ToolAnnotations
		opts        []loop.ToolOption
	}
	entries := []spec{
		{
			name:    ToolAskUser,
			handler: t.AskUserHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Ask User",
				ReadOnlyHint:    true,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Post a multiple-choice or free-text question card to the person and pause the run until they answer or cancel."),
				loop.WithInputSchema(askUserInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindRead),
			},
		},
		{
			name:    ToolRequestSecret,
			handler: t.RequestSecretHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Request Secret",
				ReadOnlyHint:    true,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Post a masked secret-entry card to the person and pause the run. The secret value is written directly to the keychain under `name` and never enters the transcript; the tool result is `stored: <name>` or `cancelled`."),
				loop.WithInputSchema(requestSecretInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindRead),
			},
		},
		{
			name:    ToolRequestSignIn,
			handler: t.RequestSignInHandler,
			annotations: &ports.ToolAnnotations{
				Title:           "Request Sign In",
				ReadOnlyHint:    true,
				DestructiveHint: boolPtr(false),
				OpenWorldHint:   boolPtr(false),
			},
			opts: []loop.ToolOption{
				loop.WithDescription("Create an interactive sign-in request for a site and pause the run until the person finishes or cancels. If the result is `cancelled`, do not retry request_sign_in on your own."),
				loop.WithInputSchema(requestSignInInputSchema),
				loop.WithClass(loop.ToolClassBuiltin),
				loop.WithActionKind(ports.ActionKindRead),
			},
		},
	}

	registered := make([]string, 0, len(entries))
	for _, e := range entries {
		if err := reg.Register(e.name, e.handler, e.annotations, e.opts...); err != nil {
			for _, name := range registered {
				reg.Unregister(name)
			}
			return err
		}
		registered = append(registered, e.name)
	}
	return nil
}

// AskUserArgs defines the JSON input accepted by `ask_user`.
type AskUserArgs struct {
	Prompt        string   `json:"prompt,omitempty"`
	Question      string   `json:"question,omitempty"`
	Choices       []string `json:"choices,omitempty"`
	AllowFreeText bool     `json:"allow_free_text,omitempty"`
	ExpiresInSec  int      `json:"expires_in_sec,omitempty"`
}

// QuestionCard describes a multiple-choice or free-text question card awaiting a person's answer.
type QuestionCard struct {
	ID             string    `json:"id"`
	AccountID      string    `json:"account_id"`
	BotID          string    `json:"bot_id"`
	ConversationID string    `json:"conversation_id"`
	RunID          string    `json:"run_id"`
	CallID         string    `json:"call_id"`
	Kind           string    `json:"kind"`
	Mode           string    `json:"mode"`
	Prompt         string    `json:"prompt"`
	Choices        []string  `json:"choices,omitempty"`
	AllowFreeText  bool      `json:"allow_free_text"`
	Status         string    `json:"status"`
	AnsweredBy     string    `json:"answered_by,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
}

// QuestionAnswerInput carries a human answer or cancellation for an ask_user card.
type QuestionAnswerInput struct {
	CardID         string
	Selected       string
	Text           string
	Cancelled      bool
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// QuestionAnswerResult summarizes the resolved question card, park.UserAnswer,
// and optional resumed run result.
type QuestionAnswerResult struct {
	Card       QuestionCard
	UserAnswer park.UserAnswer
	Resume     *park.Result
}

// AskUserHandler implements loop.ToolHandler for `ask_user`.
func (t *Toolset) AskUserHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.ask.ask_user",
		trace.WithAttributes(attribute.String("tool", ToolAskUser)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		t.logOutcome(ctx, tc.AccountID, tc.BotID, tc.RunID, ToolAskUser, "cancelled")
		return loop.ToolResult{Content: "cancelled", IsError: true, Summary: "ask_user cancelled"}, err
	}

	acct, err := resolveAccountID(ctx, tc.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		t.logOutcome(ctx, tc.AccountID, tc.BotID, tc.RunID, ToolAskUser, "invalid_account")
		return loop.ToolResult{Content: "invalid account context", IsError: true, Summary: "ask_user invalid account"}, err
	}

	var args AskUserArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolAskUser, "invalid_input")
		return loop.ToolResult{Content: "invalid ask_user arguments", IsError: true, Summary: "ask_user invalid arguments"}, err
	}

	card, waitReq, err := t.prepareAskUserCard(acct, tc, args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolAskUser, "invalid_input")
		return loop.ToolResult{Content: err.Error(), IsError: true, Summary: "ask_user invalid arguments"}, err
	}

	t.mu.Lock()
	t.questions[cardKey{accountID: acct, id: card.ID}] = &questionRecord{card: cloneQuestionCard(card)}
	t.mu.Unlock()

	span.SetAttributes(attribute.String("card_mode", card.Mode))
	span.SetStatus(codes.Ok, "parked")
	t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolAskUser, "parked")
	return loop.ToolResult{}, park.NewWaitUserError(waitReq)
}

func (t *Toolset) prepareAskUserCard(acct string, tc loop.ToolContext, args AskUserArgs) (QuestionCard, park.WaitUserRequest, error) {
	promptRaw := strings.TrimSpace(args.Prompt)
	questionRaw := strings.TrimSpace(args.Question)
	if promptRaw != "" && questionRaw != "" && promptRaw != questionRaw {
		return QuestionCard{}, park.WaitUserRequest{}, fmt.Errorf("%w: specify either prompt or question, not both", ports.ErrInvalidInput)
	}
	if promptRaw == "" {
		promptRaw = questionRaw
	}
	if promptRaw == "" {
		return QuestionCard{}, park.WaitUserRequest{}, fmt.Errorf("%w: prompt is required", ports.ErrInvalidInput)
	}
	if len(promptRaw) > MaxPromptBytes {
		return QuestionCard{}, park.WaitUserRequest{}, fmt.Errorf("%w: prompt exceeds %d bytes", ports.ErrInvalidInput, MaxPromptBytes)
	}

	if len(args.Choices) > MaxChoices {
		return QuestionCard{}, park.WaitUserRequest{}, fmt.Errorf("%w: choices cannot exceed %d options", ports.ErrInvalidInput, MaxChoices)
	}

	var choices []string
	if len(args.Choices) > 0 {
		seen := make(map[string]struct{}, len(args.Choices))
		choices = make([]string, 0, len(args.Choices))
		for _, raw := range args.Choices {
			c := t.scrub(strings.TrimSpace(raw))
			if c == "" {
				return QuestionCard{}, park.WaitUserRequest{}, fmt.Errorf("%w: choices must not contain empty options", ports.ErrInvalidInput)
			}
			if _, dup := seen[c]; dup {
				return QuestionCard{}, park.WaitUserRequest{}, fmt.Errorf("%w: duplicate choice option", ports.ErrInvalidInput)
			}
			seen[c] = struct{}{}
			choices = append(choices, c)
		}
	}

	now := t.nowUTC()
	expiresAt, expiresISO, err := resolveExpiry(now, args.ExpiresInSec)
	if err != nil {
		return QuestionCard{}, park.WaitUserRequest{}, err
	}

	mode := QuestionModeFreeText
	allowFreeText := true
	if len(choices) > 0 {
		mode = QuestionModeChoice
		allowFreeText = args.AllowFreeText
	}

	prompt := t.scrub(promptRaw)
	cardID := t.nextID("q")
	card := QuestionCard{
		ID:             cardID,
		AccountID:      acct,
		BotID:          strings.TrimSpace(tc.BotID),
		ConversationID: strings.TrimSpace(tc.ConversationID),
		RunID:          strings.TrimSpace(tc.RunID),
		CallID:         strings.TrimSpace(tc.Call.ID),
		Kind:           park.WaitKindAskUser,
		Mode:           mode,
		Prompt:         prompt,
		Choices:        slices.Clone(choices),
		AllowFreeText:  allowFreeText,
		Status:         CardStatusPending,
		CreatedAt:      now,
		UpdatedAt:      now,
		ExpiresAt:      expiresAt,
	}

	meta := map[string]string{
		"mode":            mode,
		"allow_free_text": fmt.Sprintf("%t", allowFreeText),
	}
	waitReq := park.WaitUserRequest{
		WaitID:    cardID,
		Kind:      park.WaitKindAskUser,
		Prompt:    prompt,
		Choices:   slices.Clone(choices),
		Summary:   fmt.Sprintf("Ask user (%s)", mode),
		ExpiresAt: expiresISO,
		Metadata:  meta,
	}
	return card, waitReq, nil
}

// GetQuestionCard returns a defensive copy of the ask_user card scoped to the caller's tenant.
func (t *Toolset) GetQuestionCard(ctx context.Context, cardID string) (QuestionCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return QuestionCard{}, err
	}
	trimmed := strings.TrimSpace(cardID)
	if trimmed == "" {
		return QuestionCard{}, fmt.Errorf("%w: card_id is required", ports.ErrInvalidInput)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.questions[cardKey{accountID: acct, id: trimmed}]
	if !ok {
		return QuestionCard{}, ports.ErrNotFound
	}
	return cloneQuestionCard(rec.card), nil
}

// ListPendingQuestions returns all pending ask_user cards for the caller's tenant
// (optionally filtered by botID), sorted deterministically by creation time then ID.
func (t *Toolset) ListPendingQuestions(ctx context.Context, botID string) ([]QuestionCard, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	botFilter := strings.TrimSpace(botID)

	t.mu.Lock()
	out := make([]QuestionCard, 0)
	for k, rec := range t.questions {
		if k.accountID != acct || rec.card.Status != CardStatusPending {
			continue
		}
		if botFilter != "" && rec.card.BotID != botFilter {
			continue
		}
		out = append(out, cloneQuestionCard(rec.card))
	}
	t.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// AnswerQuestion records a human answer or cancellation for a pending ask_user card
// and resumes the parked run when Toolset.Resumer is configured.
// Untrusted sources (pages, emails, files, MCP results, webhooks, bots) are rejected
// with ErrUntrustedAnswer per docs/spec/DOMAIN-FLOWS.md F2.
func (t *Toolset) AnswerQuestion(ctx context.Context, in QuestionAnswerInput) (QuestionAnswerResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.ask.answer_question",
		trace.WithAttributes(attribute.String("tool", ToolAskUser)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return QuestionAnswerResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		return QuestionAnswerResult{}, err
	}
	if err := validateHumanAnswerSource(in.AnsweredBy, in.Origin, in.Untrusted); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		t.logOutcome(ctx, acct, "", "", ToolAskUser, "untrusted_rejected")
		return QuestionAnswerResult{}, err
	}

	cardID := strings.TrimSpace(in.CardID)
	if cardID == "" {
		return QuestionAnswerResult{}, fmt.Errorf("%w: card_id is required", ports.ErrInvalidInput)
	}
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	actor := strings.TrimSpace(in.AnsweredBy)
	now := t.nowUTC()

	t.mu.Lock()
	key := cardKey{accountID: acct, id: cardID}
	rec, ok := t.questions[key]
	if !ok {
		t.mu.Unlock()
		return QuestionAnswerResult{}, ports.ErrNotFound
	}
	if rec.inFlight {
		t.mu.Unlock()
		return QuestionAnswerResult{}, ErrCardAlreadyResolved
	}
	if rec.card.Status != CardStatusPending {
		if idemKey != "" && rec.idempotencyKey == idemKey && rec.cachedAnswer != nil {
			res := QuestionAnswerResult{
				Card:       cloneQuestionCard(rec.card),
				UserAnswer: cloneUserAnswer(*rec.cachedAnswer),
				Resume:     cloneParkResult(rec.cachedResume),
			}
			cachedErr := rec.cachedErr
			t.mu.Unlock()
			span.SetStatus(codes.Ok, "idempotent_replay")
			return res, cachedErr
		}
		t.mu.Unlock()
		return QuestionAnswerResult{}, ErrCardAlreadyResolved
	}
	if !in.Cancelled && !rec.card.ExpiresAt.IsZero() && now.After(rec.card.ExpiresAt) {
		t.mu.Unlock()
		return QuestionAnswerResult{}, ErrCardExpired
	}

	userAns, nextStatus, valErr := buildQuestionUserAnswer(rec.card, in, actor, now, t.nextID("ans"))
	if valErr != nil {
		t.mu.Unlock()
		span.RecordError(valErr)
		span.SetStatus(codes.Error, "invalid_input")
		return QuestionAnswerResult{}, valErr
	}

	rec.inFlight = true
	cardSnap := cloneQuestionCard(rec.card)
	resumer := t.resumer
	t.mu.Unlock()

	var (
		resumeRes *park.Result
		resumeErr error
	)
	if resumer != nil {
		resumeRes, resumeErr = resumer.Resume(ctx, park.ResumeRequest{
			RunID:          cardSnap.RunID,
			WaitID:         cardSnap.ID,
			AccountID:      acct,
			IdempotencyKey: idemKey,
			User:           &userAns,
		})
	}

	t.mu.Lock()
	rec.inFlight = false
	if resumeErr != nil && resumeRes == nil {
		t.mu.Unlock()
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_failed")
		t.logOutcome(ctx, acct, cardSnap.BotID, cardSnap.RunID, ToolAskUser, "resume_failed")
		return QuestionAnswerResult{}, resumeErr
	}
	rec.card.Status = nextStatus
	rec.card.AnsweredBy = actor
	rec.card.UpdatedAt = now
	rec.idempotencyKey = idemKey
	ansCopy := cloneUserAnswer(userAns)
	rec.cachedAnswer = &ansCopy
	rec.cachedResume = cloneParkResult(resumeRes)
	rec.cachedErr = resumeErr
	finalCard := cloneQuestionCard(rec.card)
	t.mu.Unlock()

	outcome := "answered"
	if in.Cancelled {
		outcome = "cancelled"
	}
	if resumeErr != nil {
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_error")
	} else {
		span.SetStatus(codes.Ok, outcome)
	}
	t.logOutcome(ctx, acct, finalCard.BotID, finalCard.RunID, ToolAskUser, outcome)

	return QuestionAnswerResult{
		Card:       finalCard,
		UserAnswer: cloneUserAnswer(userAns),
		Resume:     cloneParkResult(resumeRes),
	}, resumeErr
}

func buildQuestionUserAnswer(
	card QuestionCard,
	in QuestionAnswerInput,
	actor string,
	now time.Time,
	answerID string,
) (park.UserAnswer, string, error) {
	if in.Cancelled {
		return park.UserAnswer{
			AnswerID:   answerID,
			AnsweredBy: actor,
			AnsweredAt: now,
			Cancelled:  true,
			ToolOutput: &ports.ToolOutput{
				Content: ResultCancelled,
				IsError: false,
			},
		}, CardStatusCancelled, nil
	}

	selected := strings.TrimSpace(in.Selected)
	text := strings.TrimSpace(in.Text)

	if len(card.Choices) > 0 {
		if selected != "" {
			if text != "" && text != selected {
				return park.UserAnswer{}, "", fmt.Errorf("%w: specify either selected choice or free text, not conflicting values", ports.ErrInvalidInput)
			}
			if !slices.Contains(card.Choices, selected) {
				return park.UserAnswer{}, "", ErrInvalidChoice
			}
			return park.UserAnswer{
				AnswerID:   answerID,
				Selected:   selected,
				AnsweredBy: actor,
				AnsweredAt: now,
				ToolOutput: &ports.ToolOutput{
					Content: selected,
					IsError: false,
				},
			}, CardStatusAnswered, nil
		}
		if card.AllowFreeText && text != "" {
			return park.UserAnswer{
				AnswerID:   answerID,
				Text:       text,
				AnsweredBy: actor,
				AnsweredAt: now,
				ToolOutput: &ports.ToolOutput{
					Content: text,
					IsError: false,
				},
			}, CardStatusAnswered, nil
		}
		return park.UserAnswer{}, "", ErrInvalidChoice
	}

	if text == "" {
		return park.UserAnswer{}, "", fmt.Errorf("%w: answer text is required for free-text question", ports.ErrInvalidInput)
	}
	return park.UserAnswer{
		AnswerID:   answerID,
		Text:       text,
		AnsweredBy: actor,
		AnsweredAt: now,
		ToolOutput: &ports.ToolOutput{
			Content: text,
			IsError: false,
		},
	}, CardStatusAnswered, nil
}

// validateHumanAnswerSource enforces DOMAIN-FLOWS.md F2: untrusted content from
// web pages, emails, files, MCP results, webhooks, routines, or other bots can
// NEVER answer a question card, secret prompt, or sign-in handoff.
func validateHumanAnswerSource(answeredBy, origin string, untrusted bool) error {
	if untrusted {
		return ErrUntrustedAnswer
	}
	normOrigin := strings.ToLower(strings.TrimSpace(origin))
	switch normOrigin {
	case "", "user", "person":
	default:
		return fmt.Errorf("%w: non-human origin", ErrUntrustedAnswer)
	}

	actor := strings.TrimSpace(answeredBy)
	if actor == "" {
		return fmt.Errorf("%w: answered_by human actor is required", ports.ErrInvalidInput)
	}
	lowerActor := strings.ToLower(actor)
	for _, prefix := range []string{"bot:", "mcp:", "page:", "email:", "file:", "webhook:", "routine:", "untrusted:"} {
		if strings.HasPrefix(lowerActor, prefix) {
			return fmt.Errorf("%w: non-human actor prefix", ErrUntrustedAnswer)
		}
	}
	return nil
}

func (t *Toolset) nextID(prefix string) string {
	if t.idGen != nil {
		if id := strings.TrimSpace(t.idGen(prefix)); id != "" {
			return id
		}
	}
	seq := t.idSeq.Add(1)
	return fmt.Sprintf("%s_%d", prefix, seq)
}

func (t *Toolset) nowUTC() time.Time {
	if t.clock != nil {
		return t.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (t *Toolset) scrub(s string) string {
	if s == "" {
		return s
	}
	out := s
	if t.scrubFn != nil {
		out = t.scrubFn(out)
	}
	out = reHeaderSecret.ReplaceAllStringFunc(out, func(match string) string {
		parts := reHeaderSecret.FindStringSubmatch(match)
		if len(parts) < 6 {
			return telemetry.RedactedPlaceholder
		}
		prefix := parts[1] + parts[2]
		switch {
		case parts[3] != "":
			return prefix + `"` + telemetry.RedactedPlaceholder + `"`
		case parts[4] != "":
			return prefix + `'` + telemetry.RedactedPlaceholder + `'`
		default:
			return prefix + telemetry.RedactedPlaceholder
		}
	})
	return telemetry.ScrubString(out, false)
}

func (t *Toolset) logOutcome(ctx context.Context, accountID, botID, runID, tool, outcome string) {
	t.logger.InfoContext(ctx, EventRunAsk,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("tool", tool),
		slog.String("outcome", outcome),
	)
}

func resolveAccountID(ctx context.Context, explicit string) (string, error) {
	trimmed := strings.TrimSpace(explicit)
	if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
		if trimmed != "" && trimmed != ctxAcct {
			return "", fmt.Errorf("%w: account %q does not match context account", ports.ErrInvalidInput, trimmed)
		}
		return ctxAcct, nil
	}
	if trimmed != "" {
		return trimmed, nil
	}
	return ports.RequireAccount(ctx)
}

func resolveExpiry(now time.Time, expiresInSec int) (time.Time, string, error) {
	if expiresInSec < 0 {
		return time.Time{}, "", fmt.Errorf("%w: expires_in_sec must be positive", ports.ErrInvalidInput)
	}
	if expiresInSec == 0 {
		return time.Time{}, "", nil
	}
	dur := time.Duration(expiresInSec) * time.Second
	if dur > MaxCardTTL {
		dur = MaxCardTTL
	}
	exp := now.Add(dur).UTC()
	return exp, exp.Format(time.RFC3339Nano), nil
}

// decodeToolArgs strictly decodes a JSON object into dst, rejecting unknown fields
// and sanitizing parse errors so raw argument values never leak into error messages.
func decodeToolArgs(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("%w: tool arguments must be a JSON object", ports.ErrInvalidInput)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: malformed or unsupported tool arguments", ports.ErrInvalidInput)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing tokens in tool arguments", ports.ErrInvalidInput)
	}
	return nil
}

// normalizeSiteHost validates a site hostname or URL, rejecting embedded userinfo
// credentials and stripping path/query/fragment so only a clean lowercase host remains.
func normalizeSiteHost(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: site is required", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(trimmed, " \t\r\n\x00") {
		return "", fmt.Errorf("%w: site contains invalid whitespace or control characters", ports.ErrInvalidInput)
	}

	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return "", fmt.Errorf("%w: invalid site host", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return "", fmt.Errorf("%w: site must not contain credentials", ports.ErrInvalidInput)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" || strings.HasPrefix(host, ".") || strings.HasPrefix(host, "-") || strings.HasSuffix(host, "-") || strings.Contains(host, "..") {
		return "", fmt.Errorf("%w: site hostname is invalid", ports.ErrInvalidInput)
	}
	for _, r := range host {
		isValid := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '.' || r == ':'
		if !isValid {
			return "", fmt.Errorf("%w: site hostname contains unsupported characters", ports.ErrInvalidInput)
		}
	}
	return host, nil
}

func canonicalSite(host string) string {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	return strings.TrimPrefix(h, "www.")
}

func cloneQuestionCard(c QuestionCard) QuestionCard {
	cp := c
	if c.Choices != nil {
		cp.Choices = slices.Clone(c.Choices)
	}
	return cp
}

func cloneUserAnswer(a park.UserAnswer) park.UserAnswer {
	cp := a
	if a.ToolOutput != nil {
		out := *a.ToolOutput
		cp.ToolOutput = &out
	}
	return cp
}

func cloneParkResult(r *park.Result) *park.Result {
	if r == nil {
		return nil
	}
	cp := *r
	cp.Checkpoint = nil
	if r.FinalMessage != nil {
		msg := *r.FinalMessage
		cp.FinalMessage = &msg
	}
	return &cp
}

func boolPtr(v bool) *bool { return &v }
