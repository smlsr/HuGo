package mfa

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// maxOTPBodyBytes bounds inbound Mail/SMS message body inspection for deterministic O(n) scanning.
	maxOTPBodyBytes = 64 * 1024
)

// Pure-Go deterministic OTP regex patterns (ZERO LLM prompt parsing; D-056, AC-2).
var (
	// Priority 1: explicit OTP keyword followed closely by a 6-digit code (supports G-123456 and 123-456 / 123 456).
	reOTPLabeled = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:verification\s+code|security\s+code|login\s+code|sign[\s-]?in\s+code|one[\s-]?time\s+(?:passcode|password|code)|auth(?:entication)?\s+code|passcode|otp|2fa(?:\s+code)?|mfa(?:\s+code)?|pin|code)(?:\s+is)?\s*(?::|=|-)?\s*(?:G-)?(\d{6}|\d{3}[-\s]\d{3})(?:[^0-9-]|$)`)

	// Priority 2: 6-digit code immediately followed by explicit OTP trailing context ("G-582910 is your Google verification code").
	reOTPTrailing = regexp.MustCompile(`(?i)(?:^|[^0-9#$A-Za-z])(?:G-)?(\d{6})\s+(?:is\s+your\s+(?:[A-Za-z0-9]+\s+){0,3}(?:verification|security|login|sign[\s-]?in|one[\s-]?time|2fa|mfa|auth(?:entication)?\s+)?(?:code|passcode|otp|pin)|to\s+(?:sign\s+in|log\s+in|verify|authenticate|confirm))`)

	// Priority 3: standalone 6-digit code not adjacent to digits, currency, hex `#`, decimals, or phone hyphens.
	reOTPStandalone = regexp.MustCompile(`(?:^|[^0-9#$.\-A-Za-z])(?:G-)?(\d{6})(?:[^0-9\-A-Za-z]|$)`)
)

// OTPInjectionReceipt reports secret-free metadata after a matched scoped OTP code
// was injected into a target ref and its backing byte slice was zeroized.
type OTPInjectionReceipt struct {
	Strategy          prodcap.MFAStrategy `json:"strategy"`
	Channel           prodcap.OTPChannel  `json:"channel"`
	Domain            string              `json:"domain"`
	ExpiresAt         time.Time           `json:"expires_at"`
	Attempt           int                 `json:"attempt"`
	AttemptsRemaining int                 `json:"attempts_remaining"`
}

// ExtractDeterministicOTP extracts a 6-digit one-time passcode from an inbound
// Mail or SMS body using purely deterministic Go regular expressions (never an LLM).
func ExtractDeterministicOTP(body string) (string, bool) {
	if body == "" {
		return "", false
	}
	if len(body) > maxOTPBodyBytes {
		body = body[:maxOTPBodyBytes]
	}

	if m := reOTPLabeled.FindStringSubmatch(body); len(m) >= 2 {
		code := stripCodeSeparators(m[1])
		if len(code) == 6 {
			return code, true
		}
	}
	if m := reOTPTrailing.FindStringSubmatch(body); len(m) >= 2 {
		if len(m[1]) == 6 {
			return m[1], true
		}
	}
	if m := reOTPStandalone.FindStringSubmatch(body); len(m) >= 2 {
		if len(m[1]) == 6 {
			return m[1], true
		}
	}
	return "", false
}

func stripCodeSeparators(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// MatchScopedOTP satisfies prodcap.MFABroker (Layer 3). It enforces opt-in site
// channel policy, strict fail-closed origin binding, strict sender allowlist,
// <= 120s freshness window, mandatory policy.Decide + fail-closed pre-dispatch
// audit row, hard 3-attempt anti-lockout cap, live SecretScrubber registration,
// and deterministic pure-Go regex extraction (zero LLM prompt parsing).
func (b *Broker) MatchScopedOTP(ctx context.Context, req prodcap.ScopedOTPRequest) (prodcap.MFACodeResult, error) {
	var result prodcap.MFACodeResult
	receipt, err := b.matchAndDispatchScopedOTP(ctx, req, func(_ context.Context, code []byte) error {
		result.Code = string(code)
		return nil
	})
	if err != nil {
		return prodcap.MFACodeResult{}, err
	}
	result.Strategy = receipt.Strategy
	result.ExpiresAt = receipt.ExpiresAt
	result.Attempt = receipt.Attempt
	result.AttemptsRemaining = receipt.AttemptsRemaining
	return result, nil
}

// MatchAndInjectScopedOTP runs Layer 3 scoped OTP matching and passes the extracted
// code to inject as a mutable byte slice that is zeroized immediately after inject
// returns (on both success and error), returning only secret-free metadata.
func (b *Broker) MatchAndInjectScopedOTP(ctx context.Context, req prodcap.ScopedOTPRequest, inject func(ctx context.Context, code []byte) error) (OTPInjectionReceipt, error) {
	if inject == nil {
		return OTPInjectionReceipt{}, fmt.Errorf("%w: inject callback is required", ports.ErrInvalidInput)
	}
	return b.matchAndDispatchScopedOTP(ctx, req, inject)
}

func (b *Broker) matchAndDispatchScopedOTP(ctx context.Context, req prodcap.ScopedOTPRequest, inject func(ctx context.Context, code []byte) error) (OTPInjectionReceipt, error) {
	ctx, span := b.startSpan(ctx, "mfa.match_scoped_otp")
	defer span.End()

	acct, err := requireMatchingAccount(ctx, req.AccountID)
	if err != nil {
		b.finishSpan(span, err)
		return OTPInjectionReceipt{}, err
	}
	runID := runIDFromContext(ctx)
	botID := b.effectiveBotID(req.BotID)

	// Fail closed immediately if audit sink is unavailable.
	if b.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		b.logEvent(ctx, acct, botID, runID, "", prodcap.MFAStrategyScopedOTPMatch, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return OTPInjectionReceipt{}, auditErr
	}

	normDomain, err := NormalizeDomainStrict(req.Domain)
	if err != nil || !req.Channel.Valid() {
		invErr := fmt.Errorf("%w: valid domain and channel are required", ports.ErrInvalidInput)
		b.finishSpan(span, invErr)
		return OTPInjectionReceipt{}, invErr
	}

	_, _, safeOrigin, originErr := resolveActiveOrigin(ctx, normDomain)
	if originErr != nil {
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID: acct,
			BotID:     botID,
			RunID:     runID,
			Actor:     firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
			Action:    "mfa.otp.match",
			Domain:    normDomain,
			Origin:    safeOrigin,
			Strategy:  prodcap.MFAStrategyScopedOTPMatch,
			Channel:   req.Channel,
			Outcome:   "deny_origin_mismatch",
			Reason:    "active origin failed fail-closed MFA binding",
			Timestamp: b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyScopedOTPMatch, "deny_origin_mismatch")
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return OTPInjectionReceipt{}, errors.Join(originErr, auditErr)
		}
		b.finishSpan(span, originErr)
		return OTPInjectionReceipt{}, originErr
	}

	failWithAudit := func(outcome, reason string, retErr error) (OTPInjectionReceipt, error) {
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID: acct,
			BotID:     botID,
			RunID:     runID,
			Actor:     firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
			Action:    "mfa.otp.match",
			Domain:    normDomain,
			Origin:    safeOrigin,
			Strategy:  prodcap.MFAStrategyScopedOTPMatch,
			Channel:   req.Channel,
			Outcome:   outcome,
			Reason:    reason,
			Timestamp: b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyScopedOTPMatch, outcome)
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return OTPInjectionReceipt{}, errors.Join(retErr, auditErr)
		}
		b.finishSpan(span, retErr)
		return OTPInjectionReceipt{}, retErr
	}

	pol, err := b.lookupPolicy(ctx, acct, botID, normDomain)
	if err != nil {
		return failWithAudit("deny_policy_lookup", "site MFA policy lookup failed", err)
	}

	// Layer 3 is strictly opt-in per channel in mfa_site_policies.
	if req.Channel == prodcap.OTPChannelMail && !pol.AllowMailOTPMatch {
		return failWithAudit("deny_channel_disabled", "mail OTP matching disabled by site policy", fmt.Errorf("%w: mail OTP matching disabled for %s", prodcap.ErrMFAChannelDisabled, normDomain))
	}
	if req.Channel == prodcap.OTPChannelSMS && !pol.AllowSMSOTPMatch {
		return failWithAudit("deny_channel_disabled", "sms OTP matching disabled by site policy", fmt.Errorf("%w: sms OTP matching disabled for %s", prodcap.ErrMFAChannelDisabled, normDomain))
	}

	// Fast-path anti-lockout cap check.
	if used := b.attemptsUsed(acct, normDomain); used >= pol.MaxAttempts {
		escErr := &TakeoverEscalationError{
			Domain:               normDomain,
			AttemptsUsed:         used,
			MaxAttempts:          pol.MaxAttempts,
			LiveTakeoverRequired: true,
			HandoffAction:        LiveTakeoverAction,
		}
		b.emitEvent(ctx, MFAEvent{
			Type:                 EventMFAAttemptCapReached,
			AccountID:            acct,
			BotID:                botID,
			RunID:                runID,
			Domain:               normDomain,
			Strategy:             prodcap.MFAStrategyScopedOTPMatch,
			Channel:              req.Channel,
			Outcome:              "escalated_live_takeover",
			Attempt:              used,
			AttemptsRemaining:    0,
			LiveTakeoverRequired: true,
			AttentionState:       AttentionStateNeeded,
			OccurredAt:           b.now(),
		})
		return failWithAudit("deny_attempt_cap", "anti-lockout cap exceeded", escErr)
	}

	// Strict channel-aware sender allowlist verification (zero wildcards, spoof-resistant).
	if !senderAllowedStrict(req.Channel, req.Sender, pol.OTPSenderAllowlist) {
		return failWithAudit("deny_disallowed_sender", "sender not in site otp_sender_allowlist", prodcap.ErrMFADisallowedSender)
	}

	// Strict <= 120s freshness window verification (rejects expired and future-dated messages).
	now := b.now()
	if req.ReceivedAt.IsZero() {
		return failWithAudit("deny_window_expired", "missing OTP message timestamp", prodcap.ErrMFAWindowExpired)
	}
	receivedUTC := req.ReceivedAt.UTC()
	age := now.Sub(receivedUTC)
	maxWindow := time.Duration(pol.OTPWindowSec) * time.Second
	if age < 0 || age > maxWindow {
		return failWithAudit("deny_window_expired", "OTP message outside allowed freshness window", prodcap.ErrMFAWindowExpired)
	}

	// Mandatory policy.Decide gate (fail closed when nil, error, or non-allow).
	// Notice req.Body and req.Sender are NEVER passed into PolicyRequest.
	if b.policy == nil {
		return failWithAudit("deny_policy", "policy engine is not configured", fmt.Errorf("%w: policy engine is not configured", ErrPolicyDenied))
	}
	toolName := toolNameFromContext(ctx, ToolMFAScopedOTP)
	polReq := b.buildPolicyRequest(ctx, acct, botID, toolName, normDomain, safeOrigin)
	decision, polErr := b.policy.Decide(ctx, polReq)
	if polErr != nil {
		return failWithAudit("deny_policy", "policy evaluation failed", fmt.Errorf("%w: %v", ErrPolicyDenied, polErr))
	}
	if decision.Outcome != ports.PolicyOutcomeAllow {
		reason := strings.TrimSpace(decision.Reason)
		if reason == "" {
			reason = "policy outcome " + string(decision.Outcome)
		}
		return failWithAudit("deny_policy", reason, ErrPolicyDenied)
	}

	// Pure-Go deterministic regex extraction — zero LLM invocation.
	matchedCode, ok := ExtractDeterministicOTP(req.Body)
	if !ok {
		return failWithAudit("no_code_found", "no 6-digit OTP code matched in message", fmt.Errorf("%w: no 6-digit OTP code found", ports.ErrNotFound))
	}

	codeBuf := []byte(matchedCode)
	defer zeroBytes(codeBuf)

	// Register extracted OTP digits in live SecretScrubber BEFORE audit/dispatch.
	b.registerSecretCode("mfa.otp", matchedCode)

	// Atomically reserve attempt slot under lock to prevent concurrent TOCTOU bypass.
	attempt, remaining, capped := b.reserveAttempt(acct, normDomain, pol.MaxAttempts)
	if capped {
		escErr := &TakeoverEscalationError{
			Domain:               normDomain,
			AttemptsUsed:         attempt,
			MaxAttempts:          pol.MaxAttempts,
			LiveTakeoverRequired: true,
			HandoffAction:        LiveTakeoverAction,
		}
		b.emitEvent(ctx, MFAEvent{
			Type:                 EventMFAAttemptCapReached,
			AccountID:            acct,
			BotID:                botID,
			RunID:                runID,
			Domain:               normDomain,
			Strategy:             prodcap.MFAStrategyScopedOTPMatch,
			Channel:              req.Channel,
			Outcome:              "escalated_live_takeover",
			Attempt:              attempt,
			AttemptsRemaining:    0,
			LiveTakeoverRequired: true,
			AttentionState:       AttentionStateNeeded,
			OccurredAt:           b.now(),
		})
		return failWithAudit("deny_attempt_cap", "anti-lockout cap exceeded", escErr)
	}

	// Pre-dispatch audit row (fail closed without invoking inject if audit fails).
	if auditErr := b.recordAudit(ctx, AuditRecord{
		AccountID: acct,
		BotID:     botID,
		RunID:     runID,
		Actor:     firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
		Action:    "mfa.otp.match",
		Domain:    normDomain,
		Origin:    safeOrigin,
		Strategy:  prodcap.MFAStrategyScopedOTPMatch,
		Channel:   req.Channel,
		Attempt:   attempt,
		Outcome:   "allow",
		Timestamp: b.now(),
	}); auditErr != nil {
		b.releaseAttempt(acct, normDomain)
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyScopedOTPMatch, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return OTPInjectionReceipt{}, auditErr
	}

	if injErr := inject(ctx, codeBuf); injErr != nil {
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyScopedOTPMatch, "inject_error")
		b.finishSpan(span, injErr)
		return OTPInjectionReceipt{}, injErr
	}

	receipt := OTPInjectionReceipt{
		Strategy:          prodcap.MFAStrategyScopedOTPMatch,
		Channel:           req.Channel,
		Domain:            normDomain,
		ExpiresAt:         receivedUTC.Add(maxWindow),
		Attempt:           attempt,
		AttemptsRemaining: remaining,
	}

	b.emitEvent(ctx, MFAEvent{
		Type:              EventMFAOTPMatched,
		AccountID:         acct,
		BotID:             botID,
		RunID:             runID,
		Domain:            normDomain,
		Strategy:          prodcap.MFAStrategyScopedOTPMatch,
		Channel:           req.Channel,
		Outcome:           "ok",
		Attempt:           attempt,
		AttemptsRemaining: remaining,
		OccurredAt:        b.now(),
	})
	b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyScopedOTPMatch, "ok")
	return receipt, nil
}

// senderAllowedStrict enforces strict, spoof-resistant channel-specific sender
// allowlist matching with zero wildcard entries.
func senderAllowedStrict(channel prodcap.OTPChannel, sender string, allowlist []string) bool {
	if len(allowlist) == 0 || hasControlChars(sender) {
		return false
	}
	switch channel {
	case prodcap.OTPChannelMail:
		localAddr, senderDomain, ok := parseMailSenderStrict(sender)
		if !ok {
			return false
		}
		for _, rawEntry := range allowlist {
			if hasControlChars(rawEntry) {
				continue
			}
			entry := strings.ToLower(strings.TrimSpace(rawEntry))
			if entry == "" || strings.Contains(entry, "*") || strings.ContainsAny(entry, " \t") {
				continue
			}
			if strings.HasPrefix(entry, "@") {
				allowDomain, err := NormalizeDomainStrict(entry[1:])
				if err != nil {
					continue
				}
				if senderDomain == allowDomain {
					return true
				}
				continue
			}
			allowAddr, _, allowOK := parseMailSenderStrict(entry)
			if allowOK && localAddr == allowAddr {
				return true
			}
		}
		return false

	case prodcap.OTPChannelSMS:
		normSender, ok := normalizeSMSSenderStrict(sender)
		if !ok {
			return false
		}
		for _, rawEntry := range allowlist {
			if hasControlChars(rawEntry) {
				continue
			}
			if strings.Contains(rawEntry, "*") {
				continue
			}
			normEntry, entryOK := normalizeSMSSenderStrict(rawEntry)
			if entryOK && normSender == normEntry {
				return true
			}
		}
		return false

	default:
		return false
	}
}

func parseMailSenderStrict(raw string) (addrSpec string, domain string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return "", "", false
	}
	addrs, err := mail.ParseAddressList(trimmed)
	if err != nil || len(addrs) != 1 {
		return "", "", false
	}
	addr := strings.ToLower(strings.TrimSpace(addrs[0].Address))
	if strings.Count(addr, "@") != 1 {
		return "", "", false
	}
	localPart, rawDomain, found := strings.Cut(addr, "@")
	if !found || localPart == "" || strings.ContainsAny(localPart, " \t\"\\") {
		return "", "", false
	}
	normDomain, err := NormalizeDomainStrict(rawDomain)
	if err != nil {
		return "", "", false
	}
	return localPart + "@" + normDomain, normDomain, true
}

func normalizeSMSSenderStrict(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || hasControlChars(trimmed) {
		return "", false
	}
	// Phone / short-code form: optional leading '+' with digits and formatting separators only.
	hasLetter := false
	for _, r := range trimmed {
		if unicode.IsLetter(r) {
			hasLetter = true
			break
		}
	}
	if !hasLetter {
		plus := strings.HasPrefix(trimmed, "+")
		var b strings.Builder
		if plus {
			b.WriteByte('+')
		}
		digits := 0
		for i, r := range trimmed {
			if i == 0 && r == '+' {
				continue
			}
			switch {
			case r >= '0' && r <= '9':
				b.WriteRune(r)
				digits++
			case r == '-' || r == ' ' || r == '(' || r == ')':
				continue
			default:
				return "", false
			}
		}
		// Short codes are 3..6 digits; E.164 numbers are up to 15 digits.
		if digits < 3 || digits > 15 {
			return "", false
		}
		return b.String(), true
	}

	// Alphanumeric SMS sender ID (3..11 ASCII letters/digits, no spaces or punctuation).
	if len(trimmed) < 3 || len(trimmed) > 11 {
		return "", false
	}
	for i := 0; i < len(trimmed); i++ {
		c := trimmed[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return "", false
		}
	}
	return strings.ToUpper(trimmed), true
}

func hasControlChars(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
