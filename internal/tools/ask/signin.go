package ask

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// SignInStatusPending indicates the sign-in request is waiting for the person to take over, finish, or cancel.
	SignInStatusPending = "pending"
	// SignInStatusTakenOver indicates the person has taken over the live browser/view to sign in.
	SignInStatusTakenOver = "taken_over"
	// SignInStatusFinished indicates the person finished signing in and handed back control.
	SignInStatusFinished = "finished"
	// SignInStatusCancelled indicates the person cancelled the sign-in request.
	SignInStatusCancelled = "cancelled"

	// HandoffModeBoxScreencast uses the companion box's live browser screencast.
	HandoffModeBoxScreencast = "box_screencast"
	// HandoffModeProviderLiveView uses a managed cloud browser provider's live view URL.
	HandoffModeProviderLiveView = "provider_live_view"
	// HandoffModeLocalHostWindow hands off directly to a local host browser window.
	HandoffModeLocalHostWindow = "local_host_window"

	// DefaultBackendKind is the default browser backend kind recorded on sign-in requests.
	DefaultBackendKind = "box-chromedp"

	// ResultSignInFinished is the canonical tool result string returned when a person finishes sign-in.
	ResultSignInFinished = "finished"
)

var requestSignInInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"backend_kind":{"description":"Optional browser backend kind (default box-chromedp).","type":"string"},"computer_id":{"description":"Optional computer ID hosting the browser session.","type":"string"},"expires_in_sec":{"description":"Optional expiration duration in seconds.","minimum":1,"type":"integer"},"handoff_mode":{"description":"Optional takeover handoff mode.","enum":["box_screencast","provider_live_view","local_host_window"],"type":"string"},"reason":{"description":"Plain-language explanation of why interactive sign-in is required.","type":"string"},"site":{"description":"Site hostname or origin requiring human sign-in (e.g. github.com).","type":"string"}},"required":["site"],"type":"object"}`)

// RequestSignInArgs defines the JSON input accepted by `request_sign_in`.
type RequestSignInArgs struct {
	Site         string `json:"site"`
	Reason       string `json:"reason,omitempty"`
	ComputerID   string `json:"computer_id,omitempty"`
	HandoffMode  string `json:"handoff_mode,omitempty"`
	BackendKind  string `json:"backend_kind,omitempty"`
	ExpiresInSec int    `json:"expires_in_sec,omitempty"`
}

// SignInRequest mirrors sign_in_requests metadata for an interactive browser sign-in handoff.
type SignInRequest struct {
	ID             string    `json:"id"`
	AccountID      string    `json:"account_id"`
	BotID          string    `json:"bot_id"`
	ConversationID string    `json:"conversation_id"`
	RunID          string    `json:"run_id"`
	CallID         string    `json:"call_id"`
	ComputerID     string    `json:"computer_id,omitempty"`
	Site           string    `json:"site"`
	Reason         string    `json:"reason,omitempty"`
	Status         string    `json:"status"`
	HandoffMode    string    `json:"handoff_mode"`
	BackendKind    string    `json:"backend_kind"`
	TakenOverBy    string    `json:"taken_over_by,omitempty"`
	ResolvedBy     string    `json:"resolved_by,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
	ExpiresAt      time.Time `json:"expires_at,omitempty"`
}

// TakeOverSignInInput identifies a human taking over a pending sign-in request.
type TakeOverSignInInput struct {
	RequestID      string
	Actor          string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// FinishSignInInput identifies a human finishing a sign-in request and handing back control.
type FinishSignInInput struct {
	RequestID      string
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// CancelSignInInput identifies a human cancelling a sign-in request.
type CancelSignInInput struct {
	RequestID      string
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// SignInResolutionResult summarizes a finished or cancelled sign-in request,
// its park.UserAnswer, and optional resumed run result.
type SignInResolutionResult struct {
	Request    SignInRequest
	UserAnswer park.UserAnswer
	Resume     *park.Result
}

// RequestSignInHandler implements loop.ToolHandler for `request_sign_in`.
// If the person already cancelled a sign-in request for this site in the same run,
// RequestSignInHandler refuses to park or open a duplicate request and returns
// `cancelled` immediately so the bot does not retry on its own (AC-2).
func (t *Toolset) RequestSignInHandler(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	ctx, span := t.tracer.Start(ctx, "tools.ask.request_sign_in",
		trace.WithAttributes(attribute.String("tool", ToolRequestSignIn)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		t.logOutcome(ctx, tc.AccountID, tc.BotID, tc.RunID, ToolRequestSignIn, "cancelled")
		return loop.ToolResult{Content: ResultCancelled, IsError: true, Summary: "request_sign_in cancelled"}, err
	}

	acct, err := resolveAccountID(ctx, tc.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		t.logOutcome(ctx, tc.AccountID, tc.BotID, tc.RunID, ToolRequestSignIn, "invalid_account")
		return loop.ToolResult{Content: "invalid account context", IsError: true, Summary: "request_sign_in invalid account"}, err
	}

	var args RequestSignInArgs
	if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolRequestSignIn, "invalid_input")
		return loop.ToolResult{Content: "invalid request_sign_in arguments", IsError: true, Summary: "request_sign_in invalid arguments"}, err
	}

	req, waitReq, err := t.prepareSignInRequest(acct, tc, args)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolRequestSignIn, "invalid_input")
		return loop.ToolResult{Content: err.Error(), IsError: true, Summary: "request_sign_in invalid arguments"}, err
	}

	cancelKey := signInCancelKey{
		accountID: acct,
		runID:     req.RunID,
		site:      canonicalSite(req.Site),
	}

	t.mu.Lock()
	if req.RunID != "" && t.cancelledSignIns[cancelKey] {
		t.mu.Unlock()
		span.SetStatus(codes.Ok, "retry_suppressed")
		t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolRequestSignIn, "retry_suppressed")
		return loop.ToolResult{
			Content: ResultCancelled,
			IsError: false,
			Summary: "sign-in already cancelled by user",
		}, nil
	}
	t.signIns[cardKey{accountID: acct, id: req.ID}] = &signInRecord{req: req}
	t.mu.Unlock()

	span.SetAttributes(attribute.String("handoff_mode", req.HandoffMode))
	span.SetStatus(codes.Ok, "parked")
	t.logOutcome(ctx, acct, tc.BotID, tc.RunID, ToolRequestSignIn, "parked")
	return loop.ToolResult{}, park.NewWaitUserError(waitReq)
}

func (t *Toolset) prepareSignInRequest(acct string, tc loop.ToolContext, args RequestSignInArgs) (SignInRequest, park.WaitUserRequest, error) {
	site, err := normalizeSiteHost(args.Site)
	if err != nil {
		return SignInRequest{}, park.WaitUserRequest{}, err
	}

	reasonRaw := strings.TrimSpace(args.Reason)
	if len(reasonRaw) > MaxPromptBytes {
		return SignInRequest{}, park.WaitUserRequest{}, fmt.Errorf("%w: reason exceeds %d bytes", ports.ErrInvalidInput, MaxPromptBytes)
	}
	if reasonRaw == "" {
		reasonRaw = fmt.Sprintf("Sign in to %s", site)
	}

	handoffMode := strings.TrimSpace(args.HandoffMode)
	if handoffMode == "" {
		handoffMode = t.defaultHandoffMode
	}
	if !isValidHandoffMode(handoffMode) {
		return SignInRequest{}, park.WaitUserRequest{}, fmt.Errorf("%w: unsupported handoff_mode %q", ports.ErrInvalidInput, handoffMode)
	}

	backendKind := strings.TrimSpace(args.BackendKind)
	if backendKind == "" {
		backendKind = t.defaultBackendKind
	}

	computerID := strings.TrimSpace(args.ComputerID)
	if computerID == "" {
		computerID = t.defaultComputerID
	}

	now := t.nowUTC()
	expiresAt, expiresISO, err := resolveExpiry(now, args.ExpiresInSec)
	if err != nil {
		return SignInRequest{}, park.WaitUserRequest{}, err
	}

	reason := t.scrub(reasonRaw)
	reqID := t.nextID("signin")
	req := SignInRequest{
		ID:             reqID,
		AccountID:      acct,
		BotID:          strings.TrimSpace(tc.BotID),
		ConversationID: strings.TrimSpace(tc.ConversationID),
		RunID:          strings.TrimSpace(tc.RunID),
		CallID:         strings.TrimSpace(tc.Call.ID),
		ComputerID:     computerID,
		Site:           site,
		Reason:         reason,
		Status:         SignInStatusPending,
		HandoffMode:    handoffMode,
		BackendKind:    backendKind,
		CreatedAt:      now,
		UpdatedAt:      now,
		ExpiresAt:      expiresAt,
	}

	waitReq := park.WaitUserRequest{
		WaitID:     reqID,
		Kind:       park.WaitKindSignIn,
		Prompt:     reason,
		Summary:    reason,
		Site:       site,
		ComputerID: computerID,
		ExpiresAt:  expiresISO,
		Metadata: map[string]string{
			"site":         site,
			"computer_id":  computerID,
			"handoff_mode": handoffMode,
			"backend_kind": backendKind,
		},
	}
	return req, waitReq, nil
}

// GetSignInRequest returns the sign-in request scoped to the caller's tenant.
func (t *Toolset) GetSignInRequest(ctx context.Context, requestID string) (SignInRequest, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return SignInRequest{}, err
	}
	trimmed := strings.TrimSpace(requestID)
	if trimmed == "" {
		return SignInRequest{}, fmt.Errorf("%w: request_id is required", ports.ErrInvalidInput)
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	rec, ok := t.signIns[cardKey{accountID: acct, id: trimmed}]
	if !ok {
		return SignInRequest{}, ports.ErrNotFound
	}
	return rec.req, nil
}

// ListSignInRequests returns all sign-in requests for the caller's tenant
// (optionally filtered by botID), sorted deterministically by creation time then ID.
func (t *Toolset) ListSignInRequests(ctx context.Context, botID string) ([]SignInRequest, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	botFilter := strings.TrimSpace(botID)

	t.mu.Lock()
	out := make([]SignInRequest, 0)
	for k, rec := range t.signIns {
		if k.accountID != acct {
			continue
		}
		if botFilter != "" && rec.req.BotID != botFilter {
			continue
		}
		out = append(out, rec.req)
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

// TakeOverSignIn transitions a pending sign-in request to taken_over when a human
// opens the live browser view to complete login/2FA/CAPTCHA.
func (t *Toolset) TakeOverSignIn(ctx context.Context, in TakeOverSignInInput) (SignInRequest, error) {
	ctx, span := t.tracer.Start(ctx, "tools.ask.take_over_sign_in",
		trace.WithAttributes(attribute.String("tool", ToolRequestSignIn)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return SignInRequest{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		return SignInRequest{}, err
	}
	if err := validateHumanAnswerSource(in.Actor, in.Origin, in.Untrusted); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		t.logOutcome(ctx, acct, "", "", ToolRequestSignIn, "untrusted_rejected")
		return SignInRequest{}, err
	}

	reqID := strings.TrimSpace(in.RequestID)
	if reqID == "" {
		return SignInRequest{}, fmt.Errorf("%w: request_id is required", ports.ErrInvalidInput)
	}
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	actor := strings.TrimSpace(in.Actor)
	now := t.nowUTC()

	t.mu.Lock()
	defer t.mu.Unlock()

	rec, ok := t.signIns[cardKey{accountID: acct, id: reqID}]
	if !ok {
		return SignInRequest{}, ports.ErrNotFound
	}
	if rec.inFlight {
		return SignInRequest{}, ErrCardAlreadyResolved
	}
	if !rec.req.ExpiresAt.IsZero() && now.After(rec.req.ExpiresAt) && rec.req.Status == SignInStatusPending {
		return SignInRequest{}, ErrCardExpired
	}

	switch rec.req.Status {
	case SignInStatusPending:
		rec.req.Status = SignInStatusTakenOver
		rec.req.TakenOverBy = actor
		rec.req.UpdatedAt = now
		rec.takeoverIdemKey = idemKey
		span.SetStatus(codes.Ok, "taken_over")
		t.logOutcome(ctx, acct, rec.req.BotID, rec.req.RunID, ToolRequestSignIn, "taken_over")
		return rec.req, nil
	case SignInStatusTakenOver:
		if (idemKey != "" && rec.takeoverIdemKey == idemKey) || rec.req.TakenOverBy == actor {
			span.SetStatus(codes.Ok, "idempotent_replay")
			return rec.req, nil
		}
		return SignInRequest{}, ErrCardAlreadyResolved
	default:
		return SignInRequest{}, ErrCardAlreadyResolved
	}
}

// FinishSignIn marks a pending or taken-over sign-in request as finished and
// resumes the parked run with tool result `finished`.
func (t *Toolset) FinishSignIn(ctx context.Context, in FinishSignInInput) (SignInResolutionResult, error) {
	return t.resolveSignIn(ctx, in.RequestID, in.AnsweredBy, in.Origin, in.Untrusted, in.IdempotencyKey, false)
}

// CancelSignIn marks a pending or taken-over sign-in request as cancelled, records
// the per-run cancellation guard so the bot cannot retry request_sign_in on its own,
// and resumes the parked run with tool result `cancelled`.
func (t *Toolset) CancelSignIn(ctx context.Context, in CancelSignInInput) (SignInResolutionResult, error) {
	return t.resolveSignIn(ctx, in.RequestID, in.AnsweredBy, in.Origin, in.Untrusted, in.IdempotencyKey, true)
}

func (t *Toolset) resolveSignIn(
	ctx context.Context,
	requestID string,
	answeredBy string,
	origin string,
	untrusted bool,
	idempotencyKey string,
	cancelled bool,
) (SignInResolutionResult, error) {
	spanName := "tools.ask.finish_sign_in"
	if cancelled {
		spanName = "tools.ask.cancel_sign_in"
	}
	ctx, span := t.tracer.Start(ctx, spanName,
		trace.WithAttributes(attribute.String("tool", ToolRequestSignIn)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return SignInResolutionResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		return SignInResolutionResult{}, err
	}
	if err := validateHumanAnswerSource(answeredBy, origin, untrusted); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		t.logOutcome(ctx, acct, "", "", ToolRequestSignIn, "untrusted_rejected")
		return SignInResolutionResult{}, err
	}

	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return SignInResolutionResult{}, fmt.Errorf("%w: request_id is required", ports.ErrInvalidInput)
	}
	idemKey := strings.TrimSpace(idempotencyKey)
	actor := strings.TrimSpace(answeredBy)
	now := t.nowUTC()

	wantStatus := SignInStatusFinished
	resultContent := ResultSignInFinished
	if cancelled {
		wantStatus = SignInStatusCancelled
		resultContent = ResultCancelled
	}

	t.mu.Lock()
	rec, ok := t.signIns[cardKey{accountID: acct, id: reqID}]
	if !ok {
		t.mu.Unlock()
		return SignInResolutionResult{}, ports.ErrNotFound
	}
	if rec.inFlight {
		t.mu.Unlock()
		return SignInResolutionResult{}, ErrCardAlreadyResolved
	}
	if rec.req.Status == SignInStatusFinished || rec.req.Status == SignInStatusCancelled {
		if idemKey != "" && rec.resolutionIdemKey == idemKey && rec.req.Status == wantStatus && rec.cachedAnswer != nil {
			res := SignInResolutionResult{
				Request:    rec.req,
				UserAnswer: cloneUserAnswer(*rec.cachedAnswer),
				Resume:     cloneParkResult(rec.cachedResume),
			}
			cachedErr := rec.cachedErr
			t.mu.Unlock()
			span.SetStatus(codes.Ok, "idempotent_replay")
			return res, cachedErr
		}
		t.mu.Unlock()
		return SignInResolutionResult{}, ErrCardAlreadyResolved
	}
	if !cancelled && !rec.req.ExpiresAt.IsZero() && now.After(rec.req.ExpiresAt) {
		t.mu.Unlock()
		return SignInResolutionResult{}, ErrCardExpired
	}

	rec.inFlight = true
	reqSnap := rec.req
	resumer := t.resumer
	// Record cancellation guard BEFORE resuming so if the resumed model immediately
	// attempts to call request_sign_in again during resumer.Resume, it is blocked.
	if cancelled && reqSnap.RunID != "" {
		t.cancelledSignIns[signInCancelKey{
			accountID: acct,
			runID:     reqSnap.RunID,
			site:      canonicalSite(reqSnap.Site),
		}] = true
	}
	t.mu.Unlock()

	userAns := park.UserAnswer{
		AnswerID:   t.nextID("ans"),
		AnsweredBy: actor,
		AnsweredAt: now,
		Cancelled:  cancelled,
		ToolOutput: &ports.ToolOutput{
			Content: resultContent,
			IsError: false,
		},
	}

	var (
		resumeRes *park.Result
		resumeErr error
	)
	if resumer != nil {
		resumeRes, resumeErr = resumer.Resume(ctx, park.ResumeRequest{
			RunID:          reqSnap.RunID,
			WaitID:         reqSnap.ID,
			AccountID:      acct,
			IdempotencyKey: idemKey,
			User:           &userAns,
		})
	}

	t.mu.Lock()
	rec.inFlight = false
	if resumeErr != nil && resumeRes == nil {
		if cancelled && reqSnap.RunID != "" {
			delete(t.cancelledSignIns, signInCancelKey{
				accountID: acct,
				runID:     reqSnap.RunID,
				site:      canonicalSite(reqSnap.Site),
			})
		}
		t.mu.Unlock()
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_failed")
		t.logOutcome(ctx, acct, reqSnap.BotID, reqSnap.RunID, ToolRequestSignIn, "resume_failed")
		return SignInResolutionResult{}, resumeErr
	}
	rec.req.Status = wantStatus
	rec.req.ResolvedBy = actor
	rec.req.UpdatedAt = now
	rec.resolutionIdemKey = idemKey
	ansCopy := cloneUserAnswer(userAns)
	rec.cachedAnswer = &ansCopy
	rec.cachedResume = cloneParkResult(resumeRes)
	rec.cachedErr = resumeErr
	finalReq := rec.req
	t.mu.Unlock()

	if resumeErr != nil {
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_error")
	} else {
		span.SetStatus(codes.Ok, wantStatus)
	}
	t.logOutcome(ctx, acct, finalReq.BotID, finalReq.RunID, ToolRequestSignIn, wantStatus)

	return SignInResolutionResult{
		Request:    finalReq,
		UserAnswer: cloneUserAnswer(userAns),
		Resume:     cloneParkResult(resumeRes),
	}, resumeErr
}

func isValidHandoffMode(mode string) bool {
	switch mode {
	case HandoffModeBoxScreencast, HandoffModeProviderLiveView, HandoffModeLocalHostWindow:
		return true
	default:
		return false
	}
}
