package mfa

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// DefaultHITLChallengeTTL is the default lifetime for an open HITL quick-entry channel.
	DefaultHITLChallengeTTL = 5 * time.Minute

	// MaxHITLChallengeTTL bounds how long an ephemeral HITL channel can stay open.
	MaxHITLChallengeTTL = 15 * time.Minute

	minHITLCodeDigits = 4
	maxHITLCodeDigits = 10
)

// HITLChallengeRequest opens an ephemeral in-memory channel for human 1-tap
// 6-digit MFA Quick-Entry (`POST /api/v1/sign-in-requests/{requestId}/mfa-code`).
type HITLChallengeRequest struct {
	AccountID       string
	BotID           string
	RunID           string
	SignInRequestID string
	ChallengeID     string
	Domain          string
	Origin          string
	TTL             time.Duration
}

// HITLChallenge is the secret-free descriptor returned by OpenHITLChallenge.
type HITLChallenge struct {
	ChallengeID       string    `json:"challenge_id"`
	SignInRequestID   string    `json:"sign_in_request_id,omitempty"`
	Domain            string    `json:"domain"`
	AttemptsRemaining int       `json:"attempts_remaining"`
	MaxAttempts       int       `json:"max_attempts"`
	ExpiresAt         time.Time `json:"expires_at"`
}

// HITLCodeBytesSubmission accepts an ephemeral human-entered MFA code as a
// mutable byte slice so the broker can zeroize the caller's buffer immediately
// after copying/dispatching (ideal for HTTP handlers of `/mfa-code`).
type HITLCodeBytesSubmission struct {
	AccountID   string
	BotID       string
	RunID       string
	Domain      string
	ChallengeID string
	Code        []byte // Zeroized immediately by SubmitHITLCodeBytes.
	SubmittedBy string
}

// LogValue redacts Code and SubmittedBy from structured logs.
func (s HITLCodeBytesSubmission) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", s.AccountID),
		slog.String("bot_id", s.BotID),
		slog.String("run_id", s.RunID),
		slog.String("domain", s.Domain),
		slog.String("challenge_id", s.ChallengeID),
		slog.String("code", "[REDACTED]"),
	)
}

// HITLDispatchReceipt reports secret-free metadata after an HITL code has been
// received from the ephemeral channel, injected, and zeroized in memory.
type HITLDispatchReceipt struct {
	Strategy          prodcap.MFAStrategy `json:"strategy"`
	ChallengeID       string              `json:"challenge_id"`
	SignInRequestID   string              `json:"sign_in_request_id,omitempty"`
	Domain            string              `json:"domain"`
	Attempt           int                 `json:"attempt"`
	AttemptsRemaining int                 `json:"attempts_remaining"`
}

type hitlChallenge struct {
	accountID       string
	botID           string
	runID           string
	signInRequestID string
	challengeID     string
	domain          string
	boundOrigin     string
	expiresAt       time.Time
	ch              chan []byte
	attempt         int
	remaining       int
	resolved        bool
	closed          bool
}

// OpenHITLChallenge registers a tenant-scoped, origin-bound ephemeral in-memory
// channel for a pending MFA quick-entry challenge and emits secret-free
// `signin.mfa.requested` and `mfa.hitl.requested` events. If the site has already
// exhausted its hard 3-attempt cap, it refuses immediately and escalates to Live Takeover.
func (b *Broker) OpenHITLChallenge(ctx context.Context, req HITLChallengeRequest) (HITLChallenge, error) {
	ctx, span := b.startSpan(ctx, "mfa.hitl.request")
	defer span.End()

	acct, err := requireMatchingAccount(ctx, req.AccountID)
	if err != nil {
		b.finishSpan(span, err)
		return HITLChallenge{}, err
	}
	runID := firstNonEmpty(strings.TrimSpace(req.RunID), runIDFromContext(ctx))
	botID := b.effectiveBotID(req.BotID)

	if b.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		b.logEvent(ctx, acct, botID, runID, "", prodcap.MFAStrategyHITLQuickEntry, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return HITLChallenge{}, auditErr
	}

	normDomain, err := NormalizeDomainStrict(req.Domain)
	if err != nil {
		b.finishSpan(span, err)
		return HITLChallenge{}, err
	}

	boundOrigin := ""
	safeOrigin := ""
	if strings.TrimSpace(req.Origin) != "" {
		canon, bindErr := VerifyOriginBinding(normDomain, req.Origin, nil)
		if bindErr != nil {
			b.finishSpan(span, bindErr)
			return HITLChallenge{}, bindErr
		}
		boundOrigin = canon
		safeOrigin = canon
	} else if _, hasOrigin := originFromContext(ctx); hasOrigin {
		_, canon, safe, bindErr := resolveActiveOrigin(ctx, normDomain)
		if bindErr != nil {
			b.finishSpan(span, bindErr)
			return HITLChallenge{}, bindErr
		}
		boundOrigin = canon
		safeOrigin = safe
	} else if _, hasChain := originChainFromContext(ctx); hasChain {
		_, canon, safe, bindErr := resolveActiveOrigin(ctx, normDomain)
		if bindErr != nil {
			b.finishSpan(span, bindErr)
			return HITLChallenge{}, bindErr
		}
		boundOrigin = canon
		safeOrigin = safe
	}

	pol, err := b.lookupPolicy(ctx, acct, botID, normDomain)
	if err != nil {
		b.finishSpan(span, err)
		return HITLChallenge{}, err
	}

	challengeID := strings.TrimSpace(req.ChallengeID)
	if challengeID == "" {
		challengeID = generateChallengeID()
	}
	if hasControlChars(challengeID) {
		invErr := fmt.Errorf("%w: invalid challenge_id", ports.ErrInvalidInput)
		b.finishSpan(span, invErr)
		return HITLChallenge{}, invErr
	}

	signInReqID := strings.TrimSpace(req.SignInRequestID)
	if signInReqID == "" {
		signInReqID = challengeID
	}

	ttl := req.TTL
	if ttl <= 0 {
		ttl = DefaultHITLChallengeTTL
	}
	if ttl > MaxHITLChallengeTTL {
		ttl = MaxHITLChallengeTTL
	}
	now := b.now()
	expiresAt := now.Add(ttl)

	b.mu.Lock()
	used := b.attempts[attemptKey(acct, normDomain)]
	if used >= pol.MaxAttempts {
		b.mu.Unlock()
		escErr := &TakeoverEscalationError{
			Domain:               normDomain,
			ChallengeID:          challengeID,
			AttemptsUsed:         used,
			MaxAttempts:          pol.MaxAttempts,
			LiveTakeoverRequired: true,
			HandoffAction:        LiveTakeoverAction,
		}
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID:   acct,
			BotID:       botID,
			RunID:       runID,
			Actor:       firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
			Action:      "mfa.hitl.request",
			Domain:      normDomain,
			Origin:      safeOrigin,
			Strategy:    prodcap.MFAStrategyHITLQuickEntry,
			ChallengeID: challengeID,
			Attempt:     used,
			Outcome:     "escalated_live_takeover",
			Reason:      "anti-lockout cap exceeded; escalating to live takeover",
			Timestamp:   now,
		})
		b.emitTakeoverEvents(ctx, acct, botID, runID, normDomain, signInReqID, challengeID, used, now)
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "escalated_live_takeover")
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return HITLChallenge{}, errors.Join(escErr, auditErr)
		}
		b.finishSpan(span, escErr)
		return HITLChallenge{}, escErr
	}

	if existingOwner, taken := b.challengeOwners[challengeID]; taken {
		b.mu.Unlock()
		if existingOwner != acct {
			b.finishSpan(span, ports.ErrConflict)
			return HITLChallenge{}, fmt.Errorf("%w: challenge_id unavailable", ports.ErrConflict)
		}
		b.finishSpan(span, ports.ErrConflict)
		return HITLChallenge{}, fmt.Errorf("%w: challenge_id already exists", ports.ErrConflict)
	}

	ch := &hitlChallenge{
		accountID:       acct,
		botID:           botID,
		runID:           runID,
		signInRequestID: signInReqID,
		challengeID:     challengeID,
		domain:          normDomain,
		boundOrigin:     boundOrigin,
		expiresAt:       expiresAt,
		ch:              make(chan []byte, 1),
	}
	b.challenges[challengeKey(acct, challengeID)] = ch
	b.challengeOwners[challengeID] = acct
	rem := pol.MaxAttempts - used
	b.mu.Unlock()

	if auditErr := b.recordAudit(ctx, AuditRecord{
		AccountID:   acct,
		BotID:       botID,
		RunID:       runID,
		Actor:       firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
		Action:      "mfa.hitl.request",
		Domain:      normDomain,
		Origin:      safeOrigin,
		Strategy:    prodcap.MFAStrategyHITLQuickEntry,
		ChallengeID: challengeID,
		Outcome:     "requested",
		Timestamp:   now,
	}); auditErr != nil {
		b.mu.Lock()
		delete(b.challenges, challengeKey(acct, challengeID))
		delete(b.challengeOwners, challengeID)
		b.mu.Unlock()
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return HITLChallenge{}, auditErr
	}

	requestedEv := MFAEvent{
		Type:              EventSigninMFARequested,
		AccountID:         acct,
		BotID:             botID,
		RunID:             runID,
		Domain:            normDomain,
		SignInRequestID:   signInReqID,
		ChallengeID:       challengeID,
		Strategy:          prodcap.MFAStrategyHITLQuickEntry,
		Outcome:           "requested",
		AttemptsRemaining: rem,
		AttentionState:    AttentionStateNeeded,
		OccurredAt:        now,
	}
	b.emitEvent(ctx, requestedEv)
	requestedEv.Type = EventMFAHITLRequested
	b.emitEvent(ctx, requestedEv)

	b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "requested")
	return HITLChallenge{
		ChallengeID:       challengeID,
		SignInRequestID:   signInReqID,
		Domain:            normDomain,
		AttemptsRemaining: rem,
		MaxAttempts:       pol.MaxAttempts,
		ExpiresAt:         expiresAt,
	}, nil
}

// SubmitHITLCode satisfies prodcap.MFABroker (Layer 4). It enforces tenant
// isolation, untrusted/tainted refusal, origin & domain binding, the hard
// 3-attempt anti-lockout cap (escalating to Live Takeover on a 4th attempt),
// fail-closed pre-dispatch audit, live SecretScrubber registration, ephemeral
// channel dispatch with immediate byte-slice zeroization, and secret-free
// `signin.mfa.resolved` / `mfa.hitl.submitted` event emission.
func (b *Broker) SubmitHITLCode(ctx context.Context, req prodcap.HITLCodeSubmission) (prodcap.MFACodeResult, error) {
	rawBuf := []byte(req.Code)
	defer zeroBytes(rawBuf)
	res, _, err := b.submitHITLCodeBytes(ctx, HITLCodeBytesSubmission{
		AccountID:   req.AccountID,
		BotID:       req.BotID,
		RunID:       req.RunID,
		Domain:      req.Domain,
		ChallengeID: req.ChallengeID,
		Code:        rawBuf,
		SubmittedBy: req.SubmittedBy,
	}, true)
	return res, err
}

// SubmitHITLCodeBytes accepts a mutable byte slice for `POST /sign-in-requests/{id}/mfa-code`,
// immediately zeroizes req.Code before returning, and delivers the code over the
// ephemeral in-memory channel without copying digits into the return value.
func (b *Broker) SubmitHITLCodeBytes(ctx context.Context, req HITLCodeBytesSubmission) (HITLDispatchReceipt, error) {
	defer zeroBytes(req.Code)
	res, receipt, err := b.submitHITLCodeBytes(ctx, req, false)
	if err != nil {
		return HITLDispatchReceipt{}, err
	}
	receipt.Strategy = res.Strategy
	receipt.Attempt = res.Attempt
	receipt.AttemptsRemaining = res.AttemptsRemaining
	return receipt, nil
}

func (b *Broker) submitHITLCodeBytes(ctx context.Context, req HITLCodeBytesSubmission, populateCode bool) (prodcap.MFACodeResult, HITLDispatchReceipt, error) {
	ctx, span := b.startSpan(ctx, "mfa.hitl.submit")
	defer span.End()

	acct, err := requireMatchingAccount(ctx, req.AccountID)
	if err != nil {
		b.finishSpan(span, err)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, err
	}
	runID := firstNonEmpty(strings.TrimSpace(req.RunID), runIDFromContext(ctx))
	botID := b.effectiveBotID(req.BotID)

	if b.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		b.logEvent(ctx, acct, botID, runID, "", prodcap.MFAStrategyHITLQuickEntry, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, auditErr
	}

	normDomain, err := NormalizeDomainStrict(req.Domain)
	if err != nil {
		b.finishSpan(span, err)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, err
	}
	challengeID := strings.TrimSpace(req.ChallengeID)
	if challengeID == "" || hasControlChars(challengeID) {
		invErr := fmt.Errorf("%w: valid challenge_id is required", ports.ErrInvalidInput)
		b.finishSpan(span, invErr)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, invErr
	}

	// Refuse untrusted/tainted sources or missing human actor (DOMAIN-FLOWS.md F2).
	if isUntrustedContext(ctx) || strings.TrimSpace(req.SubmittedBy) == "" {
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID:   acct,
			BotID:       botID,
			RunID:       runID,
			Actor:       "untrusted",
			Action:      "mfa.hitl.submit",
			Domain:      normDomain,
			Strategy:    prodcap.MFAStrategyHITLQuickEntry,
			ChallengeID: challengeID,
			Outcome:     "deny_untrusted",
			Reason:      "untrusted or non-human HITL submission refused",
			Timestamp:   b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "deny_untrusted")
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, errors.Join(ErrUntrustedSubmission, auditErr)
		}
		b.finishSpan(span, ErrUntrustedSubmission)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, ErrUntrustedSubmission
	}

	// Validate code digits strictly without ever logging the input.
	cleanCodeBytes, codeErr := validateAndCopyHITLCode(req.Code)
	if codeErr != nil {
		b.finishSpan(span, codeErr)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, codeErr
	}
	// Register the submitted code digits with SecretScrubber immediately so no
	// subsequent log, error, transcript, or event payload can ever retain them.
	codeStr := string(cleanCodeBytes)
	b.registerSecretCode("mfa.hitl", codeStr)

	// Zeroize cleanCodeBytes unless handed off to a live waiter channel (which zeroizes after inject).
	handedOffToChannel := false
	defer func() {
		if !handedOffToChannel {
			zeroBytes(cleanCodeBytes)
		}
	}()

	// Enforce strict fail-closed origin binding if an active origin/chain is attached to ctx.
	_, callerCanonOrigin, safeOrigin, originErr := resolveActiveOrigin(ctx, normDomain)
	if originErr != nil {
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID:   acct,
			BotID:       botID,
			RunID:       runID,
			Actor:       firstNonEmpty(actorFromContext(ctx), "human"),
			Action:      "mfa.hitl.submit",
			Domain:      normDomain,
			Origin:      safeOrigin,
			Strategy:    prodcap.MFAStrategyHITLQuickEntry,
			ChallengeID: challengeID,
			Outcome:     "deny_origin_mismatch",
			Reason:      "active origin failed fail-closed MFA binding",
			Timestamp:   b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "deny_origin_mismatch")
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, errors.Join(originErr, auditErr)
		}
		b.finishSpan(span, originErr)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, originErr
	}

	pol, err := b.lookupPolicy(ctx, acct, botID, normDomain)
	if err != nil {
		b.finishSpan(span, err)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, err
	}

	now := b.now()
	_, hasCallerOrigin := originFromContext(ctx)
	_, hasCallerChain := originChainFromContext(ctx)

	b.mu.Lock()
	// Cross-tenant challenge isolation: another tenant's challengeID always returns ErrNotFound (404).
	if owner, exists := b.challengeOwners[challengeID]; exists && owner != acct {
		b.mu.Unlock()
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "deny_not_found")
		b.finishSpan(span, ports.ErrNotFound)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, ports.ErrNotFound
	}

	ch := b.challenges[challengeKey(acct, challengeID)]
	if ch == nil && b.requireRegisteredChallenge {
		b.mu.Unlock()
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "deny_not_found")
		b.finishSpan(span, ports.ErrNotFound)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, ports.ErrNotFound
	}

	signInReqID := challengeID
	if ch != nil {
		signInReqID = ch.signInRequestID
		if ch.domain != normDomain {
			b.mu.Unlock()
			b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "deny_origin_mismatch")
			b.finishSpan(span, ErrOriginMismatch)
			return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, ErrOriginMismatch
		}
		if ch.boundOrigin != "" && (hasCallerOrigin || hasCallerChain) && ch.boundOrigin != callerCanonOrigin {
			b.mu.Unlock()
			b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "deny_origin_mismatch")
			b.finishSpan(span, ErrOriginMismatch)
			return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, ErrOriginMismatch
		}
		if ch.resolved || ch.closed {
			b.mu.Unlock()
			b.finishSpan(span, ErrChallengeResolved)
			return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, ErrChallengeResolved
		}
		if !ch.expiresAt.IsZero() && now.After(ch.expiresAt) {
			closeChallengeLocked(ch)
			b.mu.Unlock()
			b.emitEvent(ctx, MFAEvent{
				Type:            EventSigninMFAResolved,
				AccountID:       acct,
				BotID:           botID,
				RunID:           runID,
				Domain:          normDomain,
				SignInRequestID: signInReqID,
				ChallengeID:     challengeID,
				Strategy:        prodcap.MFAStrategyHITLQuickEntry,
				Outcome:         "expired",
				OccurredAt:      now,
			})
			b.finishSpan(span, ErrChallengeExpired)
			return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, ErrChallengeExpired
		}
	}

	// Hard 3-attempt anti-lockout guard: refuse a 4th attempt and escalate to Live Takeover.
	key := attemptKey(acct, normDomain)
	used := b.attempts[key]
	if used >= pol.MaxAttempts {
		if ch != nil {
			closeChallengeLocked(ch)
		}
		b.mu.Unlock()
		escErr := &TakeoverEscalationError{
			Domain:               normDomain,
			ChallengeID:          challengeID,
			AttemptsUsed:         used,
			MaxAttempts:          pol.MaxAttempts,
			LiveTakeoverRequired: true,
			HandoffAction:        LiveTakeoverAction,
		}
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID:   acct,
			BotID:       botID,
			RunID:       runID,
			Actor:       firstNonEmpty(actorFromContext(ctx), "human"),
			Action:      "mfa.hitl.submit",
			Domain:      normDomain,
			Origin:      safeOrigin,
			Strategy:    prodcap.MFAStrategyHITLQuickEntry,
			ChallengeID: challengeID,
			Attempt:     used,
			Outcome:     "escalated_live_takeover",
			Reason:      "anti-lockout 3-attempt cap exceeded; escalating to live takeover",
			Timestamp:   now,
		})
		b.emitTakeoverEvents(ctx, acct, botID, runID, normDomain, signInReqID, challengeID, used, now)
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "escalated_live_takeover")
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, errors.Join(escErr, auditErr)
		}
		b.finishSpan(span, escErr)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, escErr
	}

	// Reserve attempt slot and mark challenge resolved atomically under lock.
	used++
	b.attempts[key] = used
	rem := pol.MaxAttempts - used
	if rem < 0 {
		rem = 0
	}
	if ch != nil {
		ch.attempt = used
		ch.remaining = rem
		ch.resolved = true
	}
	b.mu.Unlock()

	// Pre-dispatch audit row (fail closed without delivering code if audit fails).
	if auditErr := b.recordAudit(ctx, AuditRecord{
		AccountID:   acct,
		BotID:       botID,
		RunID:       runID,
		Actor:       firstNonEmpty(actorFromContext(ctx), "human"),
		Action:      "mfa.hitl.submit",
		Domain:      normDomain,
		Origin:      safeOrigin,
		Strategy:    prodcap.MFAStrategyHITLQuickEntry,
		ChallengeID: challengeID,
		Attempt:     used,
		Outcome:     "submitted",
		Timestamp:   now,
	}); auditErr != nil {
		b.mu.Lock()
		if b.attempts[key] > 1 {
			b.attempts[key]--
		} else {
			delete(b.attempts, key)
		}
		if ch != nil {
			ch.resolved = false
		}
		b.mu.Unlock()
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return prodcap.MFACodeResult{}, HITLDispatchReceipt{}, auditErr
	}

	// Deliver ephemeral byte slice over the in-memory channel when a challenge is open.
	if ch != nil {
		b.mu.Lock()
		if !ch.closed {
			select {
			case ch.ch <- cleanCodeBytes:
				handedOffToChannel = true
			default:
			}
		}
		b.mu.Unlock()
	}

	resolvedEv := MFAEvent{
		Type:              EventSigninMFAResolved,
		AccountID:         acct,
		BotID:             botID,
		RunID:             runID,
		Domain:            normDomain,
		SignInRequestID:   signInReqID,
		ChallengeID:       challengeID,
		Strategy:          prodcap.MFAStrategyHITLQuickEntry,
		Outcome:           "submitted",
		Attempt:           used,
		AttemptsRemaining: rem,
		OccurredAt:        now,
	}
	b.emitEvent(ctx, resolvedEv)
	resolvedEv.Type = EventMFAHITLSubmitted
	b.emitEvent(ctx, resolvedEv)

	b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyHITLQuickEntry, "submitted")

	out := prodcap.MFACodeResult{
		Strategy:          prodcap.MFAStrategyHITLQuickEntry,
		ExpiresAt:         now.Add(60 * time.Second),
		Attempt:           used,
		AttemptsRemaining: rem,
	}
	if populateCode {
		out.Code = codeStr
	}
	receipt := HITLDispatchReceipt{
		Strategy:          prodcap.MFAStrategyHITLQuickEntry,
		ChallengeID:       challengeID,
		SignInRequestID:   signInReqID,
		Domain:            normDomain,
		Attempt:           used,
		AttemptsRemaining: rem,
	}
	return out, receipt, nil
}

// AwaitAndInjectHITL waits on an open HITL challenge's ephemeral in-memory channel
// until a human submits a code, ctx cancels, or the challenge expires. Upon receipt,
// it passes the mutable code byte slice to inject and IMMEDIATELY zeroizes every
// byte of that slice via defer before returning.
func (b *Broker) AwaitAndInjectHITL(ctx context.Context, challengeID string, inject func(ctx context.Context, code []byte) error) (HITLDispatchReceipt, error) {
	ctx, span := b.startSpan(ctx, "mfa.hitl.await")
	defer span.End()

	if inject == nil {
		return HITLDispatchReceipt{}, fmt.Errorf("%w: inject callback is required", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		b.finishSpan(span, err)
		return HITLDispatchReceipt{}, err
	}
	challengeID = strings.TrimSpace(challengeID)
	if challengeID == "" {
		return HITLDispatchReceipt{}, fmt.Errorf("%w: challenge_id is required", ports.ErrInvalidInput)
	}

	b.mu.Lock()
	ch, ok := b.challenges[challengeKey(acct, challengeID)]
	if !ok || ch == nil {
		b.mu.Unlock()
		b.finishSpan(span, ports.ErrNotFound)
		return HITLDispatchReceipt{}, ports.ErrNotFound
	}
	ttl := ch.expiresAt.Sub(b.now())
	codeCh := ch.ch
	domain := ch.domain
	botID := ch.botID
	runID := ch.runID
	signInReqID := ch.signInRequestID
	b.mu.Unlock()

	if ttl <= 0 {
		b.closeAndCleanupChallenge(acct, challengeID)
		b.emitEvent(ctx, MFAEvent{
			Type:            EventSigninMFAResolved,
			AccountID:       acct,
			BotID:           botID,
			RunID:           runID,
			Domain:          domain,
			SignInRequestID: signInReqID,
			ChallengeID:     challengeID,
			Strategy:        prodcap.MFAStrategyHITLQuickEntry,
			Outcome:         "expired",
			OccurredAt:      b.now(),
		})
		b.finishSpan(span, ErrChallengeExpired)
		return HITLDispatchReceipt{}, ErrChallengeExpired
	}

	timerCh := b.clock.After(ttl)

	select {
	case codeBuf, open := <-codeCh:
		if !open || len(codeBuf) == 0 {
			b.finishSpan(span, ErrChallengeResolved)
			return HITLDispatchReceipt{}, ErrChallengeResolved
		}
		defer zeroBytes(codeBuf)

		b.mu.Lock()
		attempt := ch.attempt
		rem := ch.remaining
		closeChallengeLocked(ch)
		b.mu.Unlock()

		if injErr := inject(ctx, codeBuf); injErr != nil {
			b.logEvent(ctx, acct, botID, runID, domain, prodcap.MFAStrategyHITLQuickEntry, "inject_error")
			b.finishSpan(span, injErr)
			return HITLDispatchReceipt{
				Strategy:          prodcap.MFAStrategyHITLQuickEntry,
				ChallengeID:       challengeID,
				SignInRequestID:   signInReqID,
				Domain:            domain,
				Attempt:           attempt,
				AttemptsRemaining: rem,
			}, injErr
		}

		b.logEvent(ctx, acct, botID, runID, domain, prodcap.MFAStrategyHITLQuickEntry, "dispatched")
		return HITLDispatchReceipt{
			Strategy:          prodcap.MFAStrategyHITLQuickEntry,
			ChallengeID:       challengeID,
			SignInRequestID:   signInReqID,
			Domain:            domain,
			Attempt:           attempt,
			AttemptsRemaining: rem,
		}, nil

	case <-timerCh:
		b.closeAndCleanupChallenge(acct, challengeID)
		b.emitEvent(ctx, MFAEvent{
			Type:            EventSigninMFAResolved,
			AccountID:       acct,
			BotID:           botID,
			RunID:           runID,
			Domain:          domain,
			SignInRequestID: signInReqID,
			ChallengeID:     challengeID,
			Strategy:        prodcap.MFAStrategyHITLQuickEntry,
			Outcome:         "expired",
			OccurredAt:      b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, domain, prodcap.MFAStrategyHITLQuickEntry, "expired")
		b.finishSpan(span, ErrChallengeExpired)
		return HITLDispatchReceipt{}, ErrChallengeExpired

	case <-ctx.Done():
		b.closeAndCleanupChallenge(acct, challengeID)
		b.emitEvent(ctx, MFAEvent{
			Type:            EventSigninMFAResolved,
			AccountID:       acct,
			BotID:           botID,
			RunID:           runID,
			Domain:          domain,
			SignInRequestID: signInReqID,
			ChallengeID:     challengeID,
			Strategy:        prodcap.MFAStrategyHITLQuickEntry,
			Outcome:         "cancelled",
			OccurredAt:      b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, domain, prodcap.MFAStrategyHITLQuickEntry, "cancelled")
		b.finishSpan(span, ctx.Err())
		return HITLDispatchReceipt{}, ctx.Err()
	}
}

// CancelHITLChallenge closes an open HITL challenge, drains and zeroizes any
// buffered code bytes, and emits a secret-free `signin.mfa.resolved` event.
func (b *Broker) CancelHITLChallenge(ctx context.Context, challengeID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	challengeID = strings.TrimSpace(challengeID)
	if challengeID == "" {
		return fmt.Errorf("%w: challenge_id is required", ports.ErrInvalidInput)
	}
	b.mu.Lock()
	ch, ok := b.challenges[challengeKey(acct, challengeID)]
	if !ok || ch == nil {
		b.mu.Unlock()
		return ports.ErrNotFound
	}
	domain := ch.domain
	botID := ch.botID
	runID := ch.runID
	signInReqID := ch.signInRequestID
	closeChallengeLocked(ch)
	b.mu.Unlock()

	b.emitEvent(ctx, MFAEvent{
		Type:            EventSigninMFAResolved,
		AccountID:       acct,
		BotID:           botID,
		RunID:           runID,
		Domain:          domain,
		SignInRequestID: signInReqID,
		ChallengeID:     challengeID,
		Strategy:        prodcap.MFAStrategyHITLQuickEntry,
		Outcome:         "cancelled",
		OccurredAt:      b.now(),
	})
	return nil
}

func (b *Broker) closeAndCleanupChallenge(acct, challengeID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if ch, ok := b.challenges[challengeKey(acct, challengeID)]; ok && ch != nil {
		closeChallengeLocked(ch)
	}
}

func closeChallengeLocked(ch *hitlChallenge) {
	if ch == nil || ch.closed {
		return
	}
	ch.closed = true
	// Drain and zeroize any unread ephemeral code bytes sitting in the buffered channel.
	for {
		select {
		case stale := <-ch.ch:
			zeroBytes(stale)
		default:
			close(ch.ch)
			return
		}
	}
}

func (b *Broker) emitTakeoverEvents(ctx context.Context, acct, botID, runID, normDomain, signInReqID, challengeID string, used int, now time.Time) {
	resolvedEv := MFAEvent{
		Type:                 EventSigninMFAResolved,
		AccountID:            acct,
		BotID:                botID,
		RunID:                runID,
		Domain:               normDomain,
		SignInRequestID:      signInReqID,
		ChallengeID:          challengeID,
		Strategy:             prodcap.MFAStrategyHITLQuickEntry,
		Outcome:              "escalated_live_takeover",
		Attempt:              used,
		AttemptsRemaining:    0,
		LiveTakeoverRequired: true,
		AttentionState:       AttentionStateNeeded,
		OccurredAt:           now,
	}
	b.emitEvent(ctx, resolvedEv)
	capEv := resolvedEv
	capEv.Type = EventMFAAttemptCapReached
	b.emitEvent(ctx, capEv)
}

func challengeKey(acct, challengeID string) string {
	return acct + "|" + challengeID
}

func validateAndCopyHITLCode(raw []byte) ([]byte, error) {
	start := 0
	end := len(raw)
	for start < end && isASCIIWhitespace(raw[start]) {
		start++
	}
	for end > start && isASCIIWhitespace(raw[end-1]) {
		end--
	}
	n := end - start
	if n < minHITLCodeDigits || n > maxHITLCodeDigits {
		return nil, fmt.Errorf("%w: MFA code must be %d..%d ASCII digits", ports.ErrInvalidInput, minHITLCodeDigits, maxHITLCodeDigits)
	}
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		c := raw[start+i]
		if c < '0' || c > '9' {
			zeroBytes(out)
			return nil, fmt.Errorf("%w: MFA code must contain digits only", ports.ErrInvalidInput)
		}
		out[i] = c
	}
	return out, nil
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

func generateChallengeID() string {
	var buf [12]byte
	_, _ = rand.Read(buf[:])
	return "mfa_" + hex.EncodeToString(buf[:])
}
