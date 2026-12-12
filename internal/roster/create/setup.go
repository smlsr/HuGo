package create

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	rtntools "github.com/hugo-ai/hugo/internal/routines/tools"
	"github.com/hugo-ai/hugo/internal/tools/ask"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolProposeBot is the structured tool name emitted by the setup bot to present a ProposalCard.
	ToolProposeBot = "propose_bot"

	setupBotID = "setup-bot"

	maxSetupModelRetries = 2
)

// SessionStatus identifies the lifecycle state of a describe-a-bot setup session.
type SessionStatus string

const (
	// SessionWaitingQuestion indicates the setup flow posted a RUN-ASK question card awaiting human input.
	SessionWaitingQuestion SessionStatus = "waiting_question"

	// SessionWaitingProposal indicates the setup flow generated a ProposalCard awaiting accept, edit, or cancel.
	SessionWaitingProposal SessionStatus = "waiting_proposal"

	// SessionAccepted indicates a human accepted the proposal and the bot was created.
	SessionAccepted SessionStatus = "accepted"

	// SessionCancelled indicates a human cancelled setup before creating a bot.
	SessionCancelled SessionStatus = "cancelled"
)

var (
	setupAskUserSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"allow_free_text":{"description":"When choices are provided, whether the person may also enter custom free text.","type":"boolean"},"choices":{"description":"Multiple-choice options for the person.","items":{"type":"string"},"maxItems":20,"type":"array"},"expires_in_sec":{"description":"Optional card expiration duration in seconds.","minimum":1,"type":"integer"},"prompt":{"description":"Short plain-language question to ask the person.","type":"string"},"question":{"description":"Alias for prompt.","type":"string"}},"type":"object"}`)

	setupProposeBotSchema = json.RawMessage(`{"properties":{"approval_mode":{"enum":["ask","auto","full"],"type":"string"},"avatar":{"type":"string"},"computer":{"properties":{"placement":{"enum":["host","companion","host_with_failover"],"type":"string"},"provider":{"enum":["docker","fly","e2b","host"],"type":"string"},"size":{"enum":["small","standard","large"],"type":"string"}},"type":"object"},"first_routine":{"properties":{"cron":{"type":"string"},"enabled":{"type":"boolean"},"instruction":{"type":"string"},"name":{"type":"string"},"preset":{"type":"string"},"retry":{"enum":["none","safe"],"type":"string"},"schedule":{"type":"string"},"triggers":{"type":"array"},"tz":{"type":"string"}},"type":"object"},"grants":{"type":"object"},"instructions":{"type":"string"},"memory_on":{"type":"boolean"},"model":{},"models":{"type":"object"},"name":{"type":"string"},"routines":{"type":"array"},"summary":{"type":"string"},"tools":{}},"required":["name","instructions"],"type":"object"}`)
)

const setupSystemPrompt = `You are HUGO's bot setup assistant.
The person will describe the bot they want in plain language.
Your job:
1. Ask at most 3 short, high-signal multiple-choice questions using ask_user (only if genuinely needed to clarify tools, schedule/timezone, or approval mode).
2. As soon as you have enough information (and NEVER after 3 questions), call propose_bot with a complete proposal card containing:
   - name: short human-readable bot name
   - instructions: clear standing instructions (SOUL.md)
   - models: main (and optional approval/computer/upkeep) model refs
   - computer: provider, size, and placement
   - tools: symbolic mcp, skills, builtin, delegate, and credential names ONLY
   - first_routine: if the person requested recurring or scheduled work (such as "every morning"), include a named routine with a validated trigger.
3. NEVER ask for passwords, API keys, tokens, secrets, or connection credentials during setup.`

// AnsweredQuestion records one human-answered question card during a setup session.
type AnsweredQuestion struct {
	CardID     string    `json:"card_id"`
	Prompt     string    `json:"prompt"`
	Selected   string    `json:"selected,omitempty"`
	Text       string    `json:"text,omitempty"`
	AnsweredBy string    `json:"answered_by"`
	AnsweredAt time.Time `json:"answered_at"`
}

// ProposalCard is the editable bot creation proposal presented after up to three
// question cards (deliverable 1: name, instructions, model, computer, tools, first routine).
type ProposalCard struct {
	ID             string                  `json:"id"`
	Name           string                  `json:"name"`
	Avatar         string                  `json:"avatar,omitempty"`
	Instructions   string                  `json:"instructions"`
	Models         TemplateModels          `json:"models"`
	Computer       TemplateComputer        `json:"computer"`
	BrowserRouting *TemplateBrowserRouting `json:"browser_routing,omitempty"`
	ApprovalMode   string                  `json:"approval_mode"`
	MemoryOn       bool                    `json:"memory_on"`
	Tools          TemplateGrants          `json:"tools"`
	FirstRoutine   *TemplateRoutine        `json:"first_routine,omitempty"`
	ExtraRoutines  []TemplateRoutine       `json:"extra_routines,omitempty"`
	Summary        string                  `json:"summary,omitempty"`
}

// ToTemplate converts p into a canonical BotTemplate ready for ValidateTemplate / ApplyTemplate.
func (p ProposalCard) ToTemplate() BotTemplate {
	memOn := p.MemoryOn
	tpl := BotTemplate{
		SchemaVersion:  1,
		Name:           p.Name,
		Avatar:         p.Avatar,
		Instructions:   p.Instructions,
		Models:         cloneTemplateModels(&p.Models),
		Computer:       cloneTemplateComputer(&p.Computer),
		BrowserRouting: cloneBrowserRouting(p.BrowserRouting),
		ApprovalMode:   p.ApprovalMode,
		MemoryOn:       &memOn,
	}
	grants := cloneTemplateGrants(&p.Tools)
	if grants != nil && !grants.IsEmpty() {
		tpl.Grants = grants
	}
	if p.FirstRoutine != nil {
		tpl.Routines = append(tpl.Routines, cloneTemplateRoutine(*p.FirstRoutine))
	}
	for _, r := range p.ExtraRoutines {
		tpl.Routines = append(tpl.Routines, cloneTemplateRoutine(r))
	}
	return tpl
}

// ProposalPatch applies human edits to a pending ProposalCard before or during acceptance.
type ProposalPatch struct {
	Name              *string                 `json:"name,omitempty"`
	Avatar            *string                 `json:"avatar,omitempty"`
	Instructions      *string                 `json:"instructions,omitempty"`
	Models            *TemplateModels         `json:"models,omitempty"`
	Computer          *TemplateComputer       `json:"computer,omitempty"`
	BrowserRouting    *TemplateBrowserRouting `json:"browser_routing,omitempty"`
	ApprovalMode      *string                 `json:"approval_mode,omitempty"`
	MemoryOn          *bool                   `json:"memory_on,omitempty"`
	Tools             *TemplateGrants         `json:"tools,omitempty"`
	FirstRoutine      *TemplateRoutine        `json:"first_routine,omitempty"`
	ClearFirstRoutine bool                    `json:"clear_first_routine,omitempty"`
	Summary           *string                 `json:"summary,omitempty"`
}

// SetupSession is the immutable snapshot of an interactive describe-a-bot session.
type SetupSession struct {
	ID                string             `json:"id"`
	AccountID         string             `json:"account_id"`
	RunID             string             `json:"run_id"`
	Description       string             `json:"description"`
	Timezone          string             `json:"timezone"`
	Status            SessionStatus      `json:"status"`
	QuestionsAsked    int                `json:"questions_asked"`
	CurrentQuestion   *ask.QuestionCard  `json:"current_question,omitempty"`
	AnsweredQuestions []AnsweredQuestion `json:"answered_questions,omitempty"`
	Proposal          *ProposalCard      `json:"proposal,omitempty"`
	Created           *CreatedBot        `json:"created,omitempty"`
	CreatedAt         time.Time          `json:"created_at"`
	UpdatedAt         time.Time          `json:"updated_at"`
}

// StartDescribeInput starts a describe-a-bot setup session from a plain-language request.
type StartDescribeInput struct {
	Description    string
	Timezone       string
	Actor          string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// AnswerSetupQuestionInput carries a human answer or cancellation for the active setup question card.
type AnswerSetupQuestionInput struct {
	SessionID      string
	CardID         string
	Selected       string
	Text           string
	Cancelled      bool
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// EditProposalInput carries human edits to a pending ProposalCard.
type EditProposalInput struct {
	SessionID string
	Patch     ProposalPatch
	EditedBy  string
	Origin    string
	Untrusted bool
}

// AcceptProposalInput accepts a pending ProposalCard (with optional inline edits) and creates the bot.
type AcceptProposalInput struct {
	SessionID           string
	Edits               *ProposalPatch
	StartRoutinesPaused bool
	AcceptedBy          string
	Origin              string
	Untrusted           bool
	IdempotencyKey      string
}

// CancelSetupInput cancels a pending setup session without creating a bot.
type CancelSetupInput struct {
	SessionID   string
	CancelledBy string
	Origin      string
	Untrusted   bool
}

type sessionKey struct {
	accountID string
	sessionID string
}

type setupSessionRecord struct {
	session        SetupSession
	messages       []ports.Message
	pendingCall    *ports.ToolCall
	inFlight       bool
	acceptIdemKey  string
	answerIdemKeys map[string]SetupSession
}

// StartDescribe initiates the "Describe it" bot creation flow. The setup bot
// runs against the configured ports.Driver (fake engine in tests), posting up
// to three RUN-ASK question cards before presenting an editable ProposalCard.
func (s *Service) StartDescribe(ctx context.Context, in StartDescribeInput) (SetupSession, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.start_describe")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return SetupSession{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return SetupSession{}, err
	}
	if err := validateHumanActor(in.Actor, in.Origin, in.Untrusted, false); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", "", "start_describe", "untrusted_rejected")
		return SetupSession{}, err
	}
	if s.driver == nil {
		err := fmt.Errorf("%w: setup engine driver is not configured", ports.ErrProviderUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, "driver_unavailable")
		return SetupSession{}, err
	}

	desc := strings.TrimSpace(in.Description)
	if desc == "" {
		return SetupSession{}, fmt.Errorf("%w: bot description is required", ports.ErrInvalidInput)
	}
	if utf8.RuneCountInString(desc) > MaxDescriptionRunes {
		return SetupSession{}, fmt.Errorf("%w: description exceeds %d characters", ports.ErrInvalidInput, MaxDescriptionRunes)
	}
	if bad, reason := containsSecretMaterial(desc, s.knownSecrets); bad {
		return SetupSession{}, fmt.Errorf("%w: description must not include %s", ErrSecretInTemplate, reason)
	}

	tz := strings.TrimSpace(in.Timezone)
	if tz == "" {
		tz = s.defaultTimezone
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return SetupSession{}, fmt.Errorf("%w: invalid timezone %q", ports.ErrInvalidInput, tz)
	}

	idem := strings.TrimSpace(in.IdempotencyKey)
	if idem != "" {
		if cached, ok := s.loadIdem(accountID, "start_describe", idem); ok {
			if sessionID, ok := cached.(string); ok {
				if snap, gerr := s.GetSetupSession(ctx, sessionID); gerr == nil {
					span.SetStatus(codes.Ok, "idempotent_replay")
					return snap, nil
				}
			}
		}
	}

	now := s.nowUTC()
	sessionID := s.nextPrefixedID("setup")
	runID := s.nextPrefixedID("run")

	rec := &setupSessionRecord{
		session: SetupSession{
			ID:          sessionID,
			AccountID:   accountID,
			RunID:       runID,
			Description: desc,
			Timezone:    tz,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		messages: []ports.Message{
			{
				Role:   ports.RoleUser,
				Blocks: []ports.ContentBlock{ports.TextBlock(desc)},
			},
		},
		answerIdemKeys: make(map[string]SetupSession),
	}

	if err := s.advanceSetupTurn(ctx, rec); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "turn_failed")
		s.logOutcome(ctx, accountID, "", runID, "start_describe", "turn_failed")
		return SetupSession{}, err
	}

	snap := cloneSetupSession(rec.session)
	s.mu.Lock()
	s.sessions[sessionKey{accountID: accountID, sessionID: sessionID}] = rec
	s.mu.Unlock()

	if idem != "" {
		s.storeIdem(accountID, "start_describe", idem, sessionID)
	}

	span.SetAttributes(
		attribute.String("session_status", string(snap.Status)),
		attribute.Int("questions_asked", snap.QuestionsAsked),
	)
	span.SetStatus(codes.Ok, string(snap.Status))
	s.logOutcome(ctx, accountID, "", runID, "start_describe", string(snap.Status))
	return snap, nil
}

// GetSetupSession returns a defensive copy of a tenant-owned setup session, or
// ErrSessionNotFound when missing or owned by another tenant.
func (s *Service) GetSetupSession(ctx context.Context, sessionID string) (SetupSession, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return SetupSession{}, err
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return SetupSession{}, ErrSessionNotFound
	}
	s.mu.Lock()
	rec, ok := s.sessions[sessionKey{accountID: accountID, sessionID: id}]
	if !ok {
		s.mu.Unlock()
		return SetupSession{}, ErrSessionNotFound
	}
	snap := cloneSetupSession(rec.session)
	s.mu.Unlock()
	return snap, nil
}

// AnswerSetupQuestion records a human answer (or cancellation) to the active
// RUN-ASK question card and advances the setup bot to either the next question
// card (at most 3 total) or the editable ProposalCard.
func (s *Service) AnswerSetupQuestion(ctx context.Context, in AnswerSetupQuestionInput) (SetupSession, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.answer_question")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return SetupSession{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return SetupSession{}, err
	}
	if err := validateHumanActor(in.AnsweredBy, in.Origin, in.Untrusted, true); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", "", "answer_question", "untrusted_rejected")
		return SetupSession{}, err
	}

	sid := strings.TrimSpace(in.SessionID)
	if sid == "" {
		return SetupSession{}, ErrSessionNotFound
	}
	idem := strings.TrimSpace(in.IdempotencyKey)

	s.mu.Lock()
	rec, ok := s.sessions[sessionKey{accountID: accountID, sessionID: sid}]
	if !ok {
		s.mu.Unlock()
		return SetupSession{}, ErrSessionNotFound
	}
	if idem != "" {
		if cached, found := rec.answerIdemKeys[idem]; found {
			s.mu.Unlock()
			span.SetStatus(codes.Ok, "idempotent_replay")
			return cloneSetupSession(cached), nil
		}
	}
	if rec.inFlight {
		s.mu.Unlock()
		return SetupSession{}, fmt.Errorf("%w: setup session update already in flight", ErrSessionState)
	}
	if rec.session.Status != SessionWaitingQuestion || rec.session.CurrentQuestion == nil || rec.pendingCall == nil {
		s.mu.Unlock()
		return SetupSession{}, fmt.Errorf("%w: session is %s, not waiting for a question answer", ErrSessionState, rec.session.Status)
	}
	cardID := strings.TrimSpace(in.CardID)
	if cardID == "" {
		cardID = rec.session.CurrentQuestion.ID
	} else if cardID != rec.session.CurrentQuestion.ID {
		s.mu.Unlock()
		return SetupSession{}, fmt.Errorf("%w: card_id does not match active question", ports.ErrInvalidInput)
	}

	rec.inFlight = true
	working := cloneSessionRecord(rec)
	s.mu.Unlock()

	releaseInFlight := func() {
		s.mu.Lock()
		rec.inFlight = false
		s.mu.Unlock()
	}

	ansRes, err := s.askTools.AnswerQuestion(ctx, ask.QuestionAnswerInput{
		CardID:         cardID,
		Selected:       in.Selected,
		Text:           in.Text,
		Cancelled:      in.Cancelled,
		AnsweredBy:     in.AnsweredBy,
		Origin:         in.Origin,
		Untrusted:      in.Untrusted,
		IdempotencyKey: idem,
	})
	if err != nil {
		releaseInFlight()
		if errors.Is(err, ask.ErrUntrustedAnswer) {
			err = fmt.Errorf("%w: %v", ErrUntrustedActor, err)
		}
		span.RecordError(err)
		span.SetStatus(codes.Error, "answer_rejected")
		s.logOutcome(ctx, accountID, "", working.session.RunID, "answer_question", "answer_rejected")
		return SetupSession{}, err
	}

	now := s.nowUTC()
	if in.Cancelled {
		working.session.Status = SessionCancelled
		working.session.CurrentQuestion = nil
		working.session.UpdatedAt = now
		working.pendingCall = nil

		snap := cloneSetupSession(working.session)
		s.mu.Lock()
		rec.session = working.session
		rec.pendingCall = nil
		rec.inFlight = false
		if idem != "" {
			rec.answerIdemKeys[idem] = snap
		}
		s.mu.Unlock()

		span.SetStatus(codes.Ok, "cancelled")
		s.logOutcome(ctx, accountID, "", snap.RunID, "answer_question", "cancelled")
		return snap, nil
	}

	toolContent := ""
	if ansRes.UserAnswer.ToolOutput != nil {
		toolContent = ansRes.UserAnswer.ToolOutput.Content
	}
	if toolContent == "" {
		toolContent = firstNonEmpty(ansRes.UserAnswer.Selected, ansRes.UserAnswer.Text)
	}
	if bad, reason := containsSecretMaterial(toolContent, s.knownSecrets); bad {
		releaseInFlight()
		return SetupSession{}, fmt.Errorf("%w: setup answer must not include %s", ErrSecretInTemplate, reason)
	}

	working.session.AnsweredQuestions = append(working.session.AnsweredQuestions, AnsweredQuestion{
		CardID:     cardID,
		Prompt:     working.session.CurrentQuestion.Prompt,
		Selected:   ansRes.UserAnswer.Selected,
		Text:       ansRes.UserAnswer.Text,
		AnsweredBy: strings.TrimSpace(in.AnsweredBy),
		AnsweredAt: now,
	})
	working.session.QuestionsAsked = len(working.session.AnsweredQuestions)
	working.session.CurrentQuestion = nil

	// Append the assistant's ask_user tool call and the person's tool output to the setup conversation.
	working.messages = append(working.messages,
		ports.Message{
			Role:   ports.RoleAssistant,
			Blocks: []ports.ContentBlock{ports.ToolCallBlock(*working.pendingCall)},
		},
		ports.Message{
			Role: ports.RoleTool,
			Blocks: []ports.ContentBlock{
				ports.ToolOutputBlock(ports.ToolOutput{
					ToolCallID: working.pendingCall.ID,
					ToolName:   ask.ToolAskUser,
					Content:    toolContent,
				}),
			},
		},
	)
	working.pendingCall = nil

	if err := s.advanceSetupTurn(ctx, working); err != nil {
		releaseInFlight()
		span.RecordError(err)
		span.SetStatus(codes.Error, "turn_failed")
		s.logOutcome(ctx, accountID, "", working.session.RunID, "answer_question", "turn_failed")
		return SetupSession{}, err
	}
	working.session.UpdatedAt = s.nowUTC()

	snap := cloneSetupSession(working.session)
	s.mu.Lock()
	rec.session = working.session
	rec.messages = working.messages
	rec.pendingCall = working.pendingCall
	rec.inFlight = false
	if idem != "" {
		rec.answerIdemKeys[idem] = snap
	}
	s.mu.Unlock()

	span.SetAttributes(
		attribute.String("session_status", string(snap.Status)),
		attribute.Int("questions_asked", snap.QuestionsAsked),
	)
	span.SetStatus(codes.Ok, string(snap.Status))
	s.logOutcome(ctx, accountID, "", snap.RunID, "answer_question", string(snap.Status))
	return snap, nil
}

// EditProposal applies validated human edits to a pending ProposalCard without
// yet creating the bot. Invalid edits leave the session untouched.
func (s *Service) EditProposal(ctx context.Context, in EditProposalInput) (SetupSession, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.edit_proposal")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return SetupSession{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return SetupSession{}, err
	}
	if err := validateHumanActor(in.EditedBy, in.Origin, in.Untrusted, true); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", "", "edit_proposal", "untrusted_rejected")
		return SetupSession{}, err
	}
	sid := strings.TrimSpace(in.SessionID)
	if sid == "" {
		return SetupSession{}, ErrSessionNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.sessions[sessionKey{accountID: accountID, sessionID: sid}]
	if !ok {
		return SetupSession{}, ErrSessionNotFound
	}
	if rec.inFlight {
		return SetupSession{}, fmt.Errorf("%w: setup session update already in flight", ErrSessionState)
	}
	if rec.session.Status != SessionWaitingProposal || rec.session.Proposal == nil {
		return SetupSession{}, fmt.Errorf("%w: session is %s, not waiting for proposal review", ErrSessionState, rec.session.Status)
	}

	patched, err := applyProposalPatch(*rec.session.Proposal, in.Patch, rec.session.Timezone, s.knownSecrets)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_edit")
		s.logOutcome(ctx, accountID, "", rec.session.RunID, "edit_proposal", "invalid_edit")
		return SetupSession{}, err
	}

	rec.session.Proposal = &patched
	rec.session.UpdatedAt = s.nowUTC()
	snap := cloneSetupSession(rec.session)
	span.SetStatus(codes.Ok, "edited")
	s.logOutcome(ctx, accountID, "", snap.RunID, "edit_proposal", "edited")
	return snap, nil
}

// AcceptProposal accepts a pending ProposalCard (optionally applying inline edits
// first) and atomically creates the named bot, grants, SOUL.md, and routines.
func (s *Service) AcceptProposal(ctx context.Context, in AcceptProposalInput) (SetupSession, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.accept_proposal")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return SetupSession{}, err
	}
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return SetupSession{}, err
	}
	if err := validateHumanActor(in.AcceptedBy, in.Origin, in.Untrusted, true); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		s.logOutcome(ctx, accountID, "", "", "accept_proposal", "untrusted_rejected")
		return SetupSession{}, err
	}

	sid := strings.TrimSpace(in.SessionID)
	if sid == "" {
		return SetupSession{}, ErrSessionNotFound
	}
	idem := strings.TrimSpace(in.IdempotencyKey)

	s.mu.Lock()
	rec, ok := s.sessions[sessionKey{accountID: accountID, sessionID: sid}]
	if !ok {
		s.mu.Unlock()
		return SetupSession{}, ErrSessionNotFound
	}
	if rec.session.Status == SessionAccepted && idem != "" && rec.acceptIdemKey == idem {
		snap := cloneSetupSession(rec.session)
		s.mu.Unlock()
		span.SetStatus(codes.Ok, "idempotent_replay")
		return snap, nil
	}
	if rec.inFlight {
		s.mu.Unlock()
		return SetupSession{}, fmt.Errorf("%w: setup session update already in flight", ErrSessionState)
	}
	if rec.session.Status != SessionWaitingProposal || rec.session.Proposal == nil {
		s.mu.Unlock()
		return SetupSession{}, fmt.Errorf("%w: session is %s, not waiting for proposal acceptance", ErrSessionState, rec.session.Status)
	}

	candidate := cloneProposalCard(*rec.session.Proposal)
	tz := rec.session.Timezone
	runID := rec.session.RunID
	if in.Edits != nil {
		var perr error
		candidate, perr = applyProposalPatch(candidate, *in.Edits, tz, s.knownSecrets)
		if perr != nil {
			s.mu.Unlock()
			span.RecordError(perr)
			span.SetStatus(codes.Error, "invalid_edit")
			s.logOutcome(ctx, accountID, "", runID, "accept_proposal", "invalid_edit")
			return SetupSession{}, perr
		}
	}

	rec.inFlight = true
	s.mu.Unlock()

	applyIdem := ""
	if idem != "" {
		applyIdem = "setup_accept:" + sid + ":" + idem
	}
	created, err := s.ApplyTemplate(ctx, ApplyTemplateInput{
		Template:            candidate.ToTemplate(),
		StartRoutinesPaused: in.StartRoutinesPaused,
		Actor:               strings.TrimSpace(in.AcceptedBy),
		RunID:               runID,
		IdempotencyKey:      applyIdem,
	})
	if err != nil {
		s.mu.Lock()
		rec.inFlight = false
		s.mu.Unlock()
		span.RecordError(err)
		span.SetStatus(codes.Error, "apply_failed")
		s.logOutcome(ctx, accountID, "", runID, "accept_proposal", "apply_failed")
		return SetupSession{}, err
	}

	now := s.nowUTC()
	s.mu.Lock()
	rec.session.Proposal = &candidate
	createdCopy := cloneCreatedBot(created)
	rec.session.Created = &createdCopy
	rec.session.Status = SessionAccepted
	rec.session.UpdatedAt = now
	rec.acceptIdemKey = idem
	rec.inFlight = false
	snap := cloneSetupSession(rec.session)
	s.mu.Unlock()

	span.SetAttributes(attribute.Int("routine_count", len(created.Routines)))
	span.SetStatus(codes.Ok, "accepted")
	s.logOutcome(ctx, accountID, created.Bot.ID, runID, "accept_proposal", "accepted")
	return snap, nil
}

// CancelSetup cancels an active setup session without creating any bot or routine.
func (s *Service) CancelSetup(ctx context.Context, in CancelSetupInput) (SetupSession, error) {
	ctx, span := s.tracer.Start(ctx, "roster.create.cancel_setup")
	defer span.End()

	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return SetupSession{}, err
	}
	if err := validateHumanActor(in.CancelledBy, in.Origin, in.Untrusted, true); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		return SetupSession{}, err
	}
	sid := strings.TrimSpace(in.SessionID)
	if sid == "" {
		return SetupSession{}, ErrSessionNotFound
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	rec, ok := s.sessions[sessionKey{accountID: accountID, sessionID: sid}]
	if !ok {
		return SetupSession{}, ErrSessionNotFound
	}
	if rec.inFlight {
		return SetupSession{}, fmt.Errorf("%w: setup session update already in flight", ErrSessionState)
	}
	if rec.session.Status == SessionAccepted {
		return SetupSession{}, fmt.Errorf("%w: accepted session cannot be cancelled", ErrSessionState)
	}

	rec.session.Status = SessionCancelled
	rec.session.CurrentQuestion = nil
	rec.pendingCall = nil
	rec.session.UpdatedAt = s.nowUTC()
	snap := cloneSetupSession(rec.session)
	span.SetStatus(codes.Ok, "cancelled")
	s.logOutcome(ctx, accountID, "", snap.RunID, "cancel_setup", "cancelled")
	return snap, nil
}

// --- Setup Driver Execution & Proposal Parsing ---

func (s *Service) advanceSetupTurn(ctx context.Context, rec *setupSessionRecord) error {
	modelID := s.resolveSetupModel(ctx)
	allowQuestions := rec.session.QuestionsAsked < MaxSetupQuestions

	messages := slices.Clone(rec.messages)
	for attempt := 0; attempt <= maxSetupModelRetries; attempt++ {
		tools := buildSetupTools(allowQuestions)
		req := ports.TurnRequest{
			Model: modelID,
			System: []ports.ContentBlock{
				ports.TextBlock(setupSystemPrompt),
			},
			Messages: messages,
			Tools:    tools,
			Metadata: map[string]string{
				"account_id": rec.session.AccountID,
				"bot_id":     setupBotID,
				"run_id":     rec.session.RunID,
				"flow":       "ros_create_setup",
			},
		}

		msg, err := s.driver.Stream(ctx, req, nil)
		if err != nil {
			return fmt.Errorf("roster/create: setup model turn failed: %w", err)
		}
		if msg == nil {
			break
		}

		calls := msg.ToolCalls()
		// Prefer propose_bot whenever emitted.
		for _, call := range calls {
			if call.Name == ToolProposeBot {
				prop, perr := s.parseProposalJSON(call.Arguments, rec.session)
				if perr == nil {
					rec.session.Proposal = &prop
					rec.session.CurrentQuestion = nil
					rec.session.Status = SessionWaitingProposal
					rec.pendingCall = nil
					return nil
				}
				// Invalid proposal arguments (e.g., bad cron or missing field): report to model once.
				messages = append(messages,
					ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{ports.ToolCallBlock(call)}},
					ports.Message{Role: ports.RoleTool, Blocks: []ports.ContentBlock{ports.ToolOutputBlock(ports.ToolOutput{
						ToolCallID: call.ID,
						ToolName:   ToolProposeBot,
						Content:    "invalid proposal: " + perr.Error(),
						IsError:    true,
					})}},
				)
				goto nextAttempt
			}
		}

		// Handle ask_user when still under the 3-question cap.
		for _, call := range calls {
			if call.Name == ask.ToolAskUser {
				if !allowQuestions {
					// Hard cap enforced: refuse a 4th question card and force proposal.
					messages = append(messages,
						ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{ports.ToolCallBlock(call)}},
						ports.Message{Role: ports.RoleTool, Blocks: []ports.ContentBlock{ports.ToolOutputBlock(ports.ToolOutput{
							ToolCallID: call.ID,
							ToolName:   ask.ToolAskUser,
							Content:    fmt.Sprintf("question limit reached (max %d); call propose_bot now", MaxSetupQuestions),
							IsError:    true,
						})}},
					)
					goto nextAttempt
				}

				card, cerr := s.openAskUserCard(ctx, rec.session, call)
				if cerr != nil {
					messages = append(messages,
						ports.Message{Role: ports.RoleAssistant, Blocks: []ports.ContentBlock{ports.ToolCallBlock(call)}},
						ports.Message{Role: ports.RoleTool, Blocks: []ports.ContentBlock{ports.ToolOutputBlock(ports.ToolOutput{
							ToolCallID: call.ID,
							ToolName:   ask.ToolAskUser,
							Content:    "invalid ask_user arguments: " + cerr.Error(),
							IsError:    true,
						})}},
					)
					goto nextAttempt
				}

				callCopy := call
				if len(call.Arguments) > 0 {
					callCopy.Arguments = append(json.RawMessage(nil), call.Arguments...)
				}
				rec.session.CurrentQuestion = &card
				rec.session.Status = SessionWaitingQuestion
				rec.pendingCall = &callCopy
				return nil
			}
		}

		// Check if the model returned a JSON proposal directly in text.
		if text := strings.TrimSpace(msg.Text()); text != "" {
			if jsonBody, ok := extractJSONObject(text); ok {
				if prop, perr := s.parseProposalJSON(jsonBody, rec.session); perr == nil {
					rec.session.Proposal = &prop
					rec.session.CurrentQuestion = nil
					rec.session.Status = SessionWaitingProposal
					rec.pendingCall = nil
					return nil
				}
			}
		}
		break

	nextAttempt:
	}

	// Deterministic fallback proposal so setup always converges cleanly after <= 3 questions.
	prop, err := s.synthesizeFallbackProposal(rec.session)
	if err != nil {
		return err
	}
	rec.session.Proposal = &prop
	rec.session.CurrentQuestion = nil
	rec.session.Status = SessionWaitingProposal
	rec.pendingCall = nil
	return nil
}

func (s *Service) resolveSetupModel(ctx context.Context) string {
	if s.setupModel != "" {
		return s.setupModel
	}
	if s.driver != nil {
		if models, err := s.driver.Models(ctx); err == nil && len(models) > 0 {
			for _, m := range models {
				if m.ToolCalls && strings.TrimSpace(m.ID) != "" {
					return strings.TrimSpace(m.ID)
				}
			}
			if strings.TrimSpace(models[0].ID) != "" {
				return strings.TrimSpace(models[0].ID)
			}
		}
	}
	return DefaultMainModel
}

func buildSetupTools(allowQuestions bool) []ports.ToolSpec {
	proposeSpec := ports.ToolSpec{
		Name:        ToolProposeBot,
		Description: "Propose the bot configuration (name, instructions, models, computer, tools, and optional first routine) on a card for the person to accept or edit.",
		InputSchema: setupProposeBotSchema,
	}
	if !allowQuestions {
		return []ports.ToolSpec{proposeSpec}
	}
	return []ports.ToolSpec{
		{
			Name:        ask.ToolAskUser,
			Description: "Ask the person one clarifying multiple-choice question card (at most 3 total).",
			InputSchema: setupAskUserSchema,
		},
		proposeSpec,
	}
}

func (s *Service) openAskUserCard(ctx context.Context, sess SetupSession, call ports.ToolCall) (ask.QuestionCard, error) {
	tc := loop.ToolContext{
		AccountID:      sess.AccountID,
		BotID:          setupBotID,
		ConversationID: sess.ID,
		RunID:          sess.RunID,
		Call:           call,
	}
	_, err := s.askTools.AskUserHandler(ctx, tc)
	if err == nil {
		return ask.QuestionCard{}, fmt.Errorf("%w: ask_user did not produce a question card", ports.ErrInvalidInput)
	}
	wu, ok := park.AsWaitUser(err)
	if !ok {
		return ask.QuestionCard{}, err
	}
	return s.askTools.GetQuestionCard(ctx, wu.Request.WaitID)
}

type proposalRoutineInput struct {
	Name          string            `json:"name"`
	Instruction   string            `json:"instruction"`
	Schedule      string            `json:"schedule,omitempty"`
	Cron          string            `json:"cron,omitempty"`
	Preset        string            `json:"preset,omitempty"`
	Hour          *int              `json:"hour,omitempty"`
	Minute        *int              `json:"minute,omitempty"`
	TZ            string            `json:"tz,omitempty"`
	Timezone      string            `json:"timezone,omitempty"`
	Triggers      []TemplateTrigger `json:"triggers,omitempty"`
	Model         *TemplateModelRef `json:"model,omitempty"`
	Enabled       *bool             `json:"enabled,omitempty"`
	RememberItems *bool             `json:"remember_items,omitempty"`
	Retry         string            `json:"retry,omitempty"`
}

type proposeBotRawArgs struct {
	Name           string                  `json:"name"`
	Avatar         string                  `json:"avatar,omitempty"`
	Instructions   string                  `json:"instructions"`
	Model          *TemplateModelRef       `json:"model,omitempty"`
	Models         *TemplateModels         `json:"models,omitempty"`
	Computer       *TemplateComputer       `json:"computer,omitempty"`
	BrowserRouting *TemplateBrowserRouting `json:"browser_routing,omitempty"`
	ApprovalMode   string                  `json:"approval_mode,omitempty"`
	MemoryOn       *bool                   `json:"memory_on,omitempty"`
	Tools          json.RawMessage         `json:"tools,omitempty"`
	Grants         *TemplateGrants         `json:"grants,omitempty"`
	FirstRoutine   *proposalRoutineInput   `json:"first_routine,omitempty"`
	Routines       []proposalRoutineInput  `json:"routines,omitempty"`
	Summary        string                  `json:"summary,omitempty"`
}

func (s *Service) parseProposalJSON(raw json.RawMessage, sess SetupSession) (ProposalCard, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ProposalCard{}, fmt.Errorf("%w: proposal must be a JSON object", ErrInvalidTemplate)
	}

	// Reject any forbidden secret/token/connection key anywhere inside the raw JSON payload.
	var generic any
	if err := json.Unmarshal(trimmed, &generic); err != nil {
		return ProposalCard{}, fmt.Errorf("%w: malformed proposal json", ErrInvalidTemplate)
	}
	if badKey := findForbiddenJSONKey(generic); badKey != "" {
		return ProposalCard{}, fmt.Errorf("%w: proposal contains forbidden key %q", ErrSecretInTemplate, badKey)
	}

	var args proposeBotRawArgs
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&args); err != nil {
		return ProposalCard{}, fmt.Errorf("%w: unsupported proposal payload", ErrInvalidTemplate)
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return ProposalCard{}, fmt.Errorf("%w: trailing tokens in proposal", ErrInvalidTemplate)
	}

	models := TemplateModels{
		Main: &TemplateModelRef{
			Engine: DefaultModelEngine,
			Model:  DefaultMainModel,
		},
		Approval: &TemplateModelRef{
			Engine: DefaultModelEngine,
			Model:  DefaultApprovalModel,
		},
	}
	if args.Models != nil {
		if args.Models.Main != nil && strings.TrimSpace(args.Models.Main.Model) != "" {
			models.Main = cloneModelRef(args.Models.Main)
		}
		if args.Models.Computer != nil && strings.TrimSpace(args.Models.Computer.Model) != "" {
			models.Computer = cloneModelRef(args.Models.Computer)
		}
		if args.Models.Approval != nil && strings.TrimSpace(args.Models.Approval.Model) != "" {
			models.Approval = cloneModelRef(args.Models.Approval)
		}
		if args.Models.Upkeep != nil && strings.TrimSpace(args.Models.Upkeep.Model) != "" {
			models.Upkeep = cloneModelRef(args.Models.Upkeep)
		}
	}
	if args.Model != nil && strings.TrimSpace(args.Model.Model) != "" {
		models.Main = cloneModelRef(args.Model)
	}

	comp := TemplateComputer{
		Provider:  DefaultComputerProvider,
		Size:      DefaultComputerSize,
		Placement: DefaultPlacement,
	}
	if args.Computer != nil {
		if strings.TrimSpace(args.Computer.Provider) != "" {
			comp.Provider = strings.ToLower(strings.TrimSpace(args.Computer.Provider))
		}
		if strings.TrimSpace(args.Computer.Size) != "" {
			comp.Size = strings.ToLower(strings.TrimSpace(args.Computer.Size))
		}
		if strings.TrimSpace(args.Computer.Placement) != "" {
			comp.Placement = strings.ToLower(strings.TrimSpace(args.Computer.Placement))
		}
	}

	approvalMode := strings.ToLower(strings.TrimSpace(args.ApprovalMode))
	if approvalMode == "" {
		approvalMode = DefaultApprovalMode
	}
	memoryOn := true
	if args.MemoryOn != nil {
		memoryOn = *args.MemoryOn
	}

	grants, err := parseProposalTools(args.Tools, args.Grants)
	if err != nil {
		return ProposalCard{}, err
	}

	var firstRoutine *TemplateRoutine
	if args.FirstRoutine != nil {
		r, rerr := normalizeProposalRoutine(*args.FirstRoutine, sess.Timezone)
		if rerr != nil {
			return ProposalCard{}, rerr
		}
		firstRoutine = &r
	}
	var extraRoutines []TemplateRoutine
	for _, rr := range args.Routines {
		r, rerr := normalizeProposalRoutine(rr, sess.Timezone)
		if rerr != nil {
			return ProposalCard{}, rerr
		}
		if firstRoutine == nil {
			rcp := r
			firstRoutine = &rcp
		} else {
			extraRoutines = append(extraRoutines, r)
		}
	}

	prop := ProposalCard{
		ID:             s.nextPrefixedID("prop"),
		Name:           strings.TrimSpace(args.Name),
		Avatar:         strings.TrimSpace(args.Avatar),
		Instructions:   strings.TrimSpace(args.Instructions),
		Models:         models,
		Computer:       comp,
		BrowserRouting: cloneBrowserRouting(args.BrowserRouting),
		ApprovalMode:   approvalMode,
		MemoryOn:       memoryOn,
		Tools:          grants,
		FirstRoutine:   firstRoutine,
		ExtraRoutines:  extraRoutines,
		Summary:        scrubSecretMaterial(strings.TrimSpace(args.Summary), s.knownSecrets),
	}

	tpl := prop.ToTemplate()
	if err := ValidateTemplate(&tpl, s.knownSecrets...); err != nil {
		return ProposalCard{}, err
	}
	return normalizeProposalFromTemplate(prop, tpl), nil
}

func parseProposalTools(rawTools json.RawMessage, grants *TemplateGrants) (TemplateGrants, error) {
	var out TemplateGrants
	if grants != nil {
		out = *cloneTemplateGrants(grants)
	}
	trimmed := bytes.TrimSpace(rawTools)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return out, nil
	}
	switch trimmed[0] {
	case '{':
		var g TemplateGrants
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&g); err != nil {
			return TemplateGrants{}, fmt.Errorf("%w: invalid tools object", ErrInvalidTemplate)
		}
		out.MCP = append(out.MCP, g.MCP...)
		out.Skills = append(out.Skills, g.Skills...)
		out.Builtin = append(out.Builtin, g.Builtin...)
		out.Delegate = append(out.Delegate, g.Delegate...)
		out.Credentials = append(out.Credentials, g.Credentials...)
	case '[':
		var flat []string
		if err := json.Unmarshal(trimmed, &flat); err != nil {
			return TemplateGrants{}, fmt.Errorf("%w: tools array must contain strings", ErrInvalidTemplate)
		}
		for _, item := range flat {
			tok := strings.TrimSpace(item)
			if tok == "" {
				continue
			}
			if isKnownBuiltinToolFamily(tok) {
				out.Builtin = append(out.Builtin, strings.ToLower(tok))
			} else {
				out.MCP = append(out.MCP, tok)
			}
		}
	default:
		return TemplateGrants{}, fmt.Errorf("%w: tools must be an object or string array", ErrInvalidTemplate)
	}
	return out, nil
}

func isKnownBuiltinToolFamily(name string) bool {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "browser", "shell", "files", "memory", "routines", "delegate", "ask", "search", "knowledge":
		return true
	default:
		return false
	}
}

func normalizeProposalRoutine(in proposalRoutineInput, defaultTZ string) (TemplateRoutine, error) {
	tz := strings.TrimSpace(in.TZ)
	if tz == "" {
		tz = strings.TrimSpace(in.Timezone)
	}
	if tz == "" {
		tz = defaultTZ
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return TemplateRoutine{}, fmt.Errorf("%w: invalid routine timezone %q", ErrInvalidTemplate, tz)
	}

	triggers := slices.Clone(in.Triggers)
	if len(triggers) == 0 {
		switch {
		case strings.TrimSpace(in.Cron) != "":
			triggers = []TemplateTrigger{{
				Kind: string(fire.TriggerSchedule),
				Cron: strings.TrimSpace(in.Cron),
				TZ:   tz,
			}}
		case strings.TrimSpace(in.Preset) != "":
			triggers = []TemplateTrigger{{
				Kind:   string(fire.TriggerSchedule),
				Preset: strings.ToLower(strings.TrimSpace(in.Preset)),
				Hour:   cloneIntPtr(in.Hour),
				Minute: cloneIntPtr(in.Minute),
				TZ:     tz,
			}}
		case strings.TrimSpace(in.Schedule) != "":
			tr, err := triggerFromSchedulePhrase(in.Schedule, tz)
			if err != nil {
				return TemplateRoutine{}, err
			}
			triggers = []TemplateTrigger{tr}
		default:
			triggers = []TemplateTrigger{{Kind: string(fire.TriggerManual)}}
		}
	} else {
		for i := range triggers {
			if triggers[i].Kind == "" {
				triggers[i].Kind = string(fire.TriggerSchedule)
			}
			if triggers[i].Kind == string(fire.TriggerSchedule) && triggers[i].TZ == "" && triggers[i].Timezone == "" {
				triggers[i].TZ = tz
			}
		}
	}

	return TemplateRoutine{
		Name:          strings.TrimSpace(in.Name),
		Instruction:   strings.TrimSpace(in.Instruction),
		Triggers:      triggers,
		Model:         cloneModelRef(in.Model),
		Enabled:       cloneBoolPtr(in.Enabled),
		RememberItems: cloneBoolPtr(in.RememberItems),
		Retry:         strings.TrimSpace(in.Retry),
	}, nil
}

func triggerFromSchedulePhrase(phrase, tz string) (TemplateTrigger, error) {
	trimmed := strings.TrimSpace(phrase)
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return TemplateTrigger{}, fmt.Errorf("%w: invalid timezone %q", ErrInvalidTemplate, tz)
	}
	// Accept raw 5-field cron directly.
	if _, cerr := cloud.ParseCron(trimmed, loc); cerr == nil {
		return TemplateTrigger{
			Kind: string(fire.TriggerSchedule),
			Cron: trimmed,
			TZ:   tz,
		}, nil
	}
	// Otherwise parse natural-language schedules through RTN-TOOLS.
	cronExpr, preset, hour, minute, err := rtntools.ParseNaturalSchedule(trimmed)
	if err != nil {
		return TemplateTrigger{}, fmt.Errorf("%w: schedule %q: %v", ErrInvalidTemplate, trimmed, err)
	}
	return TemplateTrigger{
		Kind:   string(fire.TriggerSchedule),
		Cron:   cronExpr,
		Preset: preset,
		Hour:   hour,
		Minute: minute,
		TZ:     tz,
	}, nil
}

func applyProposalPatch(cur ProposalCard, patch ProposalPatch, defaultTZ string, knownSecrets []string) (ProposalCard, error) {
	next := cloneProposalCard(cur)
	if patch.Name != nil {
		next.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Avatar != nil {
		next.Avatar = strings.TrimSpace(*patch.Avatar)
	}
	if patch.Instructions != nil {
		next.Instructions = strings.TrimSpace(*patch.Instructions)
	}
	if patch.Models != nil {
		if patch.Models.Main != nil {
			next.Models.Main = cloneModelRef(patch.Models.Main)
		}
		if patch.Models.Computer != nil {
			next.Models.Computer = cloneModelRef(patch.Models.Computer)
		}
		if patch.Models.Approval != nil {
			next.Models.Approval = cloneModelRef(patch.Models.Approval)
		}
		if patch.Models.Upkeep != nil {
			next.Models.Upkeep = cloneModelRef(patch.Models.Upkeep)
		}
	}
	if patch.Computer != nil {
		if strings.TrimSpace(patch.Computer.Provider) != "" {
			next.Computer.Provider = strings.ToLower(strings.TrimSpace(patch.Computer.Provider))
		}
		if strings.TrimSpace(patch.Computer.Size) != "" {
			next.Computer.Size = strings.ToLower(strings.TrimSpace(patch.Computer.Size))
		}
		if strings.TrimSpace(patch.Computer.Placement) != "" {
			next.Computer.Placement = strings.ToLower(strings.TrimSpace(patch.Computer.Placement))
		}
	}
	if patch.BrowserRouting != nil {
		next.BrowserRouting = cloneBrowserRouting(patch.BrowserRouting)
	}
	if patch.ApprovalMode != nil {
		next.ApprovalMode = strings.ToLower(strings.TrimSpace(*patch.ApprovalMode))
	}
	if patch.MemoryOn != nil {
		next.MemoryOn = *patch.MemoryOn
	}
	if patch.Tools != nil {
		next.Tools = *cloneTemplateGrants(patch.Tools)
	}
	if patch.ClearFirstRoutine {
		next.FirstRoutine = nil
	} else if patch.FirstRoutine != nil {
		r := cloneTemplateRoutine(*patch.FirstRoutine)
		for i := range r.Triggers {
			if r.Triggers[i].Kind == string(fire.TriggerSchedule) && r.Triggers[i].TZ == "" && r.Triggers[i].Timezone == "" {
				r.Triggers[i].TZ = defaultTZ
			}
		}
		next.FirstRoutine = &r
	}
	if patch.Summary != nil {
		if bad, reason := containsSecretMaterial(*patch.Summary, knownSecrets); bad {
			return ProposalCard{}, fmt.Errorf("%w: summary contains %s", ErrSecretInTemplate, reason)
		}
		next.Summary = strings.TrimSpace(*patch.Summary)
	}

	tpl := next.ToTemplate()
	if err := ValidateTemplate(&tpl, knownSecrets...); err != nil {
		return ProposalCard{}, err
	}
	return normalizeProposalFromTemplate(next, tpl), nil
}

func normalizeProposalFromTemplate(prop ProposalCard, tpl BotTemplate) ProposalCard {
	out := cloneProposalCard(prop)
	out.Name = tpl.Name
	out.Avatar = tpl.Avatar
	out.Instructions = tpl.Instructions
	if tpl.Models != nil {
		out.Models = *cloneTemplateModels(tpl.Models)
	}
	if tpl.Computer != nil {
		out.Computer = *cloneTemplateComputer(tpl.Computer)
	}
	out.BrowserRouting = cloneBrowserRouting(tpl.BrowserRouting)
	if tpl.ApprovalMode != "" {
		out.ApprovalMode = tpl.ApprovalMode
	}
	if tpl.MemoryOn != nil {
		out.MemoryOn = *tpl.MemoryOn
	}
	if tpl.Grants != nil {
		out.Tools = *cloneTemplateGrants(tpl.Grants)
	} else {
		out.Tools = TemplateGrants{}
	}
	out.FirstRoutine = nil
	out.ExtraRoutines = nil
	if len(tpl.Routines) > 0 {
		first := cloneTemplateRoutine(tpl.Routines[0])
		out.FirstRoutine = &first
		for _, extra := range tpl.Routines[1:] {
			out.ExtraRoutines = append(out.ExtraRoutines, cloneTemplateRoutine(extra))
		}
	}
	return out
}

func (s *Service) synthesizeFallbackProposal(sess SetupSession) (ProposalCard, error) {
	lower := strings.ToLower(sess.Description)
	name := deriveBotName(sess.Description)

	var instr strings.Builder
	fmt.Fprintf(&instr, "You are %s. Fulfill the user's request: %s\n", name, sess.Description)
	instr.WriteString("Ask for approval before sending external messages or making irreversible changes.")
	for _, aq := range sess.AnsweredQuestions {
		ans := firstNonEmpty(aq.Selected, aq.Text)
		if ans != "" {
			fmt.Fprintf(&instr, "\nPreference (%s): %s", aq.Prompt, ans)
		}
	}

	tools := TemplateGrants{
		Builtin: []string{"memory"},
	}
	if strings.Contains(lower, "inbox") || strings.Contains(lower, "email") || strings.Contains(lower, "mail") {
		tools.MCP = append(tools.MCP, "gmail")
	}
	if strings.Contains(lower, "slack") {
		tools.MCP = append(tools.MCP, "slack")
	}

	var firstRoutine *TemplateRoutine
	if phrase := detectSchedulePhrase(sess.Description, sess.AnsweredQuestions); phrase != "" {
		if tr, err := triggerFromSchedulePhrase(phrase, sess.Timezone); err == nil {
			tools.Builtin = append(tools.Builtin, "routines")
			enabled := true
			firstRoutine = &TemplateRoutine{
				Name:        name + " schedule",
				Instruction: sess.Description,
				Triggers:    []TemplateTrigger{tr},
				Enabled:     &enabled,
			}
		}
	}

	prop := ProposalCard{
		ID:           s.nextPrefixedID("prop"),
		Name:         name,
		Instructions: instr.String(),
		Models: TemplateModels{
			Main:     &TemplateModelRef{Engine: DefaultModelEngine, Model: DefaultMainModel},
			Approval: &TemplateModelRef{Engine: DefaultModelEngine, Model: DefaultApprovalModel},
		},
		Computer: TemplateComputer{
			Provider:  DefaultComputerProvider,
			Size:      DefaultComputerSize,
			Placement: DefaultPlacement,
		},
		ApprovalMode: DefaultApprovalMode,
		MemoryOn:     true,
		Tools:        tools,
		FirstRoutine: firstRoutine,
		Summary:      "Proposed from your description and setup answers.",
	}
	tpl := prop.ToTemplate()
	if err := ValidateTemplate(&tpl, s.knownSecrets...); err != nil {
		return ProposalCard{}, err
	}
	return normalizeProposalFromTemplate(prop, tpl), nil
}

func deriveBotName(desc string) string {
	lower := strings.ToLower(desc)
	switch {
	case strings.Contains(lower, "inbox") && strings.Contains(lower, "triage"):
		return "Inbox Triage"
	case strings.Contains(lower, "inbox") || strings.Contains(lower, "email"):
		return "Inbox Assistant"
	case strings.Contains(lower, "crm") || strings.Contains(lower, "pipeline") || strings.Contains(lower, "sales"):
		return "Sales Ops"
	case strings.Contains(lower, "research"):
		return "Research Assistant"
	default:
		return "Custom Assistant"
	}
}

func detectSchedulePhrase(desc string, answers []AnsweredQuestion) string {
	candidates := make([]string, 0, len(answers)+1)
	for _, a := range answers {
		if v := firstNonEmpty(a.Selected, a.Text); v != "" {
			candidates = append(candidates, v)
		}
	}
	candidates = append(candidates, desc)

	phrases := []string{
		"every weekday",
		"every morning",
		"every evening",
		"every night",
		"every day",
		"daily",
		"weekdays",
		"weekly",
		"hourly",
	}
	for _, text := range candidates {
		if _, _, _, _, err := rtntools.ParseNaturalSchedule(text); err == nil {
			return text
		}
		low := strings.ToLower(text)
		for _, p := range phrases {
			if strings.Contains(low, p) {
				return p
			}
		}
	}
	return ""
}

func extractJSONObject(text string) (json.RawMessage, bool) {
	s := strings.TrimSpace(text)
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return nil, false
	}
	cand := []byte(strings.TrimSpace(s[start : end+1]))
	if !json.Valid(cand) {
		return nil, false
	}
	return json.RawMessage(cand), true
}

func findForbiddenJSONKey(v any) string {
	switch cur := v.(type) {
	case map[string]any:
		for k, val := range cur {
			if isForbiddenKey(k) {
				return k
			}
			if bad := findForbiddenJSONKey(val); bad != "" {
				return bad
			}
		}
	case []any:
		for _, item := range cur {
			if bad := findForbiddenJSONKey(item); bad != "" {
				return bad
			}
		}
	}
	return ""
}

// validateHumanActor enforces DOMAIN-FLOWS.md F2: untrusted content or non-human
// actors (pages, emails, files, MCP results, webhooks, routines, other bots) can
// never answer setup questions or edit/accept/cancel a bot proposal.
func validateHumanActor(actor, origin string, untrusted bool, requireActor bool) error {
	if untrusted {
		return ErrUntrustedActor
	}
	switch strings.ToLower(strings.TrimSpace(origin)) {
	case "", "user", "person":
	default:
		return fmt.Errorf("%w: non-human origin %q", ErrUntrustedActor, origin)
	}
	trimmed := strings.TrimSpace(actor)
	if requireActor && trimmed == "" {
		return fmt.Errorf("%w: human actor identifier is required", ports.ErrInvalidInput)
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{"bot:", "mcp:", "page:", "email:", "file:", "webhook:", "routine:", "untrusted:", "system:"} {
		if strings.HasPrefix(lower, prefix) {
			return fmt.Errorf("%w: non-human actor prefix", ErrUntrustedActor)
		}
	}
	return nil
}

func cloneProposalCard(p ProposalCard) ProposalCard {
	cp := ProposalCard{
		ID:             p.ID,
		Name:           p.Name,
		Avatar:         p.Avatar,
		Instructions:   p.Instructions,
		Models:         *cloneTemplateModels(&p.Models),
		Computer:       *cloneTemplateComputer(&p.Computer),
		BrowserRouting: cloneBrowserRouting(p.BrowserRouting),
		ApprovalMode:   p.ApprovalMode,
		MemoryOn:       p.MemoryOn,
		Tools:          *cloneTemplateGrants(&p.Tools),
		Summary:        p.Summary,
	}
	if p.FirstRoutine != nil {
		r := cloneTemplateRoutine(*p.FirstRoutine)
		cp.FirstRoutine = &r
	}
	if len(p.ExtraRoutines) > 0 {
		cp.ExtraRoutines = make([]TemplateRoutine, len(p.ExtraRoutines))
		for i, r := range p.ExtraRoutines {
			cp.ExtraRoutines[i] = cloneTemplateRoutine(r)
		}
	}
	return cp
}

func cloneSetupSession(s SetupSession) SetupSession {
	cp := s
	if s.CurrentQuestion != nil {
		q := *s.CurrentQuestion
		q.Choices = slices.Clone(s.CurrentQuestion.Choices)
		cp.CurrentQuestion = &q
	}
	if len(s.AnsweredQuestions) > 0 {
		cp.AnsweredQuestions = slices.Clone(s.AnsweredQuestions)
	}
	if s.Proposal != nil {
		p := cloneProposalCard(*s.Proposal)
		cp.Proposal = &p
	}
	if s.Created != nil {
		c := cloneCreatedBot(*s.Created)
		cp.Created = &c
	}
	return cp
}

func cloneSessionRecord(r *setupSessionRecord) *setupSessionRecord {
	cp := &setupSessionRecord{
		session:        cloneSetupSession(r.session),
		messages:       make([]ports.Message, len(r.messages)),
		answerIdemKeys: make(map[string]SetupSession, len(r.answerIdemKeys)),
	}
	for i, m := range r.messages {
		mc := m
		mc.Blocks = slices.Clone(m.Blocks)
		cp.messages[i] = mc
	}
	if r.pendingCall != nil {
		c := *r.pendingCall
		if len(r.pendingCall.Arguments) > 0 {
			c.Arguments = append(json.RawMessage(nil), r.pendingCall.Arguments...)
		}
		cp.pendingCall = &c
	}
	for k, v := range r.answerIdemKeys {
		cp.answerIdemKeys[k] = cloneSetupSession(v)
	}
	return cp
}
