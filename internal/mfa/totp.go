package mfa

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// TOTPAlgorithm identifies the HMAC hash function used for RFC 6238 TOTP generation.
type TOTPAlgorithm string

const (
	TOTPAlgorithmSHA1   TOTPAlgorithm = "SHA1"
	TOTPAlgorithmSHA256 TOTPAlgorithm = "SHA256"
	TOTPAlgorithmSHA512 TOTPAlgorithm = "SHA512"

	// DefaultTOTPPeriodSec is the standard RFC 6238 30-second time step.
	DefaultTOTPPeriodSec = 30

	// DefaultTOTPDigits is the standard 6-digit TOTP output width.
	DefaultTOTPDigits = 6
)

// TOTPOptions parameterizes RFC 6238 TOTP generation.
type TOTPOptions struct {
	Algorithm TOTPAlgorithm
	Digits    int
	PeriodSec int64
}

// TOTPInjectionReceipt reports secret-free metadata after a Vault TOTP code was
// injected directly into a target ref and its backing byte slice was zeroized.
type TOTPInjectionReceipt struct {
	Strategy          prodcap.MFAStrategy `json:"strategy"`
	Domain            string              `json:"domain"`
	ExpiresAt         time.Time           `json:"expires_at"`
	Attempt           int                 `json:"attempt"`
	AttemptsRemaining int                 `json:"attempts_remaining"`
}

// redirectChainVault is optionally satisfied by *vault.Service to enforce
// redirect-chain origin verification inside CAP-VAULT-CORE as well.
type redirectChainVault interface {
	ResolveForRedirectChain(ctx context.Context, req ports.ResolveCredentialRequest, redirectChain []string) (ports.ResolvedCredential, error)
}

// ComputeTOTPBytes computes a pure-Go RFC 6238 TOTP code directly from raw secret
// key bytes into a freshly allocated mutable ASCII digit slice alongside its
// window expiry timestamp. Callers MUST zeroize the returned slice after use.
func ComputeTOTPBytes(secretKey []byte, at time.Time, opts TOTPOptions) ([]byte, time.Time, error) {
	if len(secretKey) == 0 {
		return nil, time.Time{}, fmt.Errorf("%w: totp secret key is empty", ports.ErrInvalidInput)
	}
	normOpts, hashFn, err := normalizeTOTPOptions(opts)
	if err != nil {
		return nil, time.Time{}, err
	}
	ts := at.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	unixSec := ts.Unix()
	if unixSec < 0 {
		return nil, time.Time{}, fmt.Errorf("%w: totp timestamp must be >= unix epoch", ports.ErrInvalidInput)
	}

	step := uint64(unixSec / normOpts.PeriodSec)
	var counter [8]byte
	binary.BigEndian.PutUint64(counter[:], step)
	defer zeroBytes(counter[:])

	mac := hmac.New(hashFn, secretKey)
	_, _ = mac.Write(counter[:])
	sum := mac.Sum(nil)
	defer zeroBytes(sum)

	offset := int(sum[len(sum)-1] & 0x0f)
	if offset+3 >= len(sum) {
		return nil, time.Time{}, fmt.Errorf("%w: invalid hmac digest length", ports.ErrInvalidInput)
	}
	truncated := (uint32(sum[offset]&0x7f) << 24) |
		(uint32(sum[offset+1]) << 16) |
		(uint32(sum[offset+2]) << 8) |
		uint32(sum[offset+3])

	mod := uint32(math.Pow10(normOpts.Digits))
	val := truncated % mod

	out := make([]byte, normOpts.Digits)
	for i := normOpts.Digits - 1; i >= 0; i-- {
		out[i] = byte('0' + (val % 10))
		val /= 10
	}

	expiresAt := time.Unix((int64(step)+1)*normOpts.PeriodSec, 0).UTC()
	return out, expiresAt, nil
}

// ComputeTOTPBase32 decodes a Base32-encoded RFC 6238 seed into a temporary
// key slice, computes the TOTP code bytes, and zeroizes the decoded key slice
// before returning.
func ComputeTOTPBase32(base32Seed string, at time.Time, opts TOTPOptions) ([]byte, time.Time, error) {
	key, err := decodeBase32Seed(base32Seed)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer zeroBytes(key)
	return ComputeTOTPBytes(key, at, opts)
}

// GenerateTOTP satisfies prodcap.MFABroker (Layer 2). It resolves the TOTP seed
// strictly from CAP-VAULT-CORE, enforces fail-closed origin binding, policy.Decide,
// pre-dispatch audit, and the hard 3-attempt anti-lockout cap, registers the
// generated code with the live SecretScrubber, and zeroizes all intermediate key
// and code buffers before returning.
func (b *Broker) GenerateTOTP(ctx context.Context, req prodcap.TOTPRequest) (prodcap.MFACodeResult, error) {
	var result prodcap.MFACodeResult
	receipt, err := b.generateAndDispatchTOTP(ctx, req, func(_ context.Context, code []byte) error {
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

// InjectTOTP executes Layer 2 TOTP generation strictly from CAP-VAULT-CORE,
// registers the generated code with the live SecretScrubber, passes the mutable
// code byte slice to inject, immediately zeroizes the byte slice after inject
// returns (on both success and error), and returns only secret-free metadata.
func (b *Broker) InjectTOTP(ctx context.Context, req prodcap.TOTPRequest, inject func(ctx context.Context, code []byte) error) (TOTPInjectionReceipt, error) {
	if inject == nil {
		return TOTPInjectionReceipt{}, fmt.Errorf("%w: inject callback is required", ports.ErrInvalidInput)
	}
	return b.generateAndDispatchTOTP(ctx, req, inject)
}

func (b *Broker) generateAndDispatchTOTP(ctx context.Context, req prodcap.TOTPRequest, inject func(ctx context.Context, code []byte) error) (TOTPInjectionReceipt, error) {
	ctx, span := b.startSpan(ctx, "mfa.generate_totp")
	defer span.End()

	acct, err := requireMatchingAccount(ctx, req.AccountID)
	if err != nil {
		b.finishSpan(span, err)
		return TOTPInjectionReceipt{}, err
	}
	runID := runIDFromContext(ctx)
	botID := b.effectiveBotID(req.BotID)

	// Fail closed immediately if audit sink is unavailable.
	if b.audit == nil {
		auditErr := fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
		b.logEvent(ctx, acct, botID, runID, "", prodcap.MFAStrategyVaultTOTP, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return TOTPInjectionReceipt{}, auditErr
	}

	normDomain, err := NormalizeDomainStrict(req.Domain)
	if err != nil {
		b.finishSpan(span, err)
		return TOTPInjectionReceipt{}, err
	}

	secretRef := strings.TrimSpace(req.VaultTOTPSecretID)
	if secretRef == "" {
		b.finishSpan(span, prodcap.ErrMFAVaultSecretRequired)
		return TOTPInjectionReceipt{}, prodcap.ErrMFAVaultSecretRequired
	}
	if looksLikePlaintextTOTPSeed(secretRef) {
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID: acct,
			BotID:     botID,
			RunID:     runID,
			Actor:     firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
			Action:    "mfa.totp.generate",
			Domain:    normDomain,
			Strategy:  prodcap.MFAStrategyVaultTOTP,
			Outcome:   "deny_plaintext_secret",
			Reason:    "plaintext TOTP seed rejected",
			Timestamp: b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyVaultTOTP, "deny_plaintext_secret")
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return TOTPInjectionReceipt{}, errors.Join(prodcap.ErrPlaintextSecretRejected, auditErr)
		}
		b.finishSpan(span, prodcap.ErrPlaintextSecretRejected)
		return TOTPInjectionReceipt{}, prodcap.ErrPlaintextSecretRejected
	}

	// Enforce strict fail-closed origin and redirect-chain binding.
	matchURL, _, safeOrigin, originErr := resolveActiveOrigin(ctx, normDomain)
	if originErr != nil {
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID: acct,
			BotID:     botID,
			RunID:     runID,
			Actor:     firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
			Action:    "mfa.totp.generate",
			Domain:    normDomain,
			Origin:    safeOrigin,
			Strategy:  prodcap.MFAStrategyVaultTOTP,
			Outcome:   "deny_origin_mismatch",
			Reason:    "active origin failed fail-closed MFA binding",
			Timestamp: b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyVaultTOTP, "deny_origin_mismatch")
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return TOTPInjectionReceipt{}, errors.Join(originErr, auditErr)
		}
		b.finishSpan(span, originErr)
		return TOTPInjectionReceipt{}, originErr
	}

	failWithAudit := func(outcome, reason string, retErr error) (TOTPInjectionReceipt, error) {
		auditErr := b.recordAudit(ctx, AuditRecord{
			AccountID: acct,
			BotID:     botID,
			RunID:     runID,
			Actor:     firstNonEmpty(actorFromContext(ctx), defaultBotActor(botID)),
			Action:    "mfa.totp.generate",
			Domain:    normDomain,
			Origin:    safeOrigin,
			Strategy:  prodcap.MFAStrategyVaultTOTP,
			Outcome:   outcome,
			Reason:    reason,
			Timestamp: b.now(),
		})
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyVaultTOTP, outcome)
		if auditErr != nil {
			b.finishSpan(span, auditErr)
			return TOTPInjectionReceipt{}, errors.Join(retErr, auditErr)
		}
		b.finishSpan(span, retErr)
		return TOTPInjectionReceipt{}, retErr
	}

	pol, err := b.lookupPolicy(ctx, acct, botID, normDomain)
	if err != nil {
		return failWithAudit("deny_policy_lookup", "site MFA policy lookup failed", err)
	}

	// If the site policy pins a specific Vault TOTP credential, refuse mismatched references.
	if pol.VaultTOTPSecretID != "" && secretRef != pol.VaultTOTPSecretID {
		return failWithAudit("deny_origin_mismatch", "vault_totp_secret_id does not match site policy", ErrOriginMismatch)
	}

	// Fast-path anti-lockout cap check before touching Policy or Vault.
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
			Strategy:             prodcap.MFAStrategyVaultTOTP,
			Outcome:              "escalated_live_takeover",
			Attempt:              used,
			AttemptsRemaining:    0,
			LiveTakeoverRequired: true,
			AttentionState:       AttentionStateNeeded,
			OccurredAt:           b.now(),
		})
		return failWithAudit("deny_attempt_cap", "anti-lockout cap exceeded", escErr)
	}

	// Mandatory policy.Decide gate (fail closed when nil, error, or non-allow).
	if b.policy == nil {
		return failWithAudit("deny_policy", "policy engine is not configured", fmt.Errorf("%w: policy engine is not configured", ErrPolicyDenied))
	}
	toolName := toolNameFromContext(ctx, ToolMFATOTP)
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

	// Resolve seed strictly from CAP-VAULT-CORE (never from request parameters or disk).
	if b.vault == nil {
		return failWithAudit("vault_unavailable", "credential vault is not configured", ErrVaultUnavailable)
	}
	resolveReq := ports.ResolveCredentialRequest{
		CredentialID: secretRef,
		BotID:        botID,
		Tool:         toolName,
		Origin:       matchURL,
	}
	var resolved ports.ResolvedCredential
	if chain, hasChain := originChainFromContext(ctx); hasChain && len(chain) > 0 {
		if rcv, ok := b.vault.(redirectChainVault); ok {
			resolved, err = rcv.ResolveForRedirectChain(ctx, resolveReq, chain)
		} else {
			resolved, err = b.vault.ResolveForAction(ctx, resolveReq)
		}
	} else {
		resolved, err = b.vault.ResolveForAction(ctx, resolveReq)
	}
	if err != nil {
		if errors.Is(err, vault.ErrOriginMismatch) || errors.Is(err, ports.ErrOriginNotAllowed) {
			return failWithAudit("deny_origin_mismatch", "vault origin binding rejected credential", fmt.Errorf("%w: %v", ErrOriginMismatch, err))
		}
		return failWithAudit("deny_vault", "vault credential resolution failed", err)
	}
	defer clear(resolved.Payload)

	// Defense-in-depth fail-closed origin binding: refuse unbound vault credentials
	// (empty site_patterns) or credentials whose site_patterns do not strictly match matchURL.
	if len(resolved.Meta.SitePatterns) == 0 || !vault.MatchAnyOriginStrict(matchURL, resolved.Meta.SitePatterns) {
		return failWithAudit("deny_origin_mismatch", "vault TOTP credential missing matching site_patterns", ErrOriginMismatch)
	}
	if resolved.Meta.AccountID != "" && resolved.Meta.AccountID != acct {
		return failWithAudit("deny_not_found", "cross-tenant vault credential refused", ports.ErrNotFound)
	}

	rawSeed, totpOpts, parseErr := extractTOTPFromVaultPayload(resolved)
	if parseErr != nil {
		return failWithAudit("invalid_totp_payload", "vault credential does not contain valid TOTP seed", parseErr)
	}
	// Register raw seed with SecretScrubber as defense-in-depth so it can never leak.
	b.registerSecretCode("mfa.totp_seed", rawSeed)

	at := req.At.UTC()
	if at.IsZero() {
		at = b.now()
	}
	codeBuf, expiresAt, totpErr := ComputeTOTPBase32(rawSeed, at, totpOpts)
	if totpErr != nil {
		return failWithAudit("totp_error", "failed to compute RFC 6238 TOTP code", totpErr)
	}
	defer zeroBytes(codeBuf)

	// Register generated TOTP digits in the live SecretScrubber BEFORE audit/dispatch.
	b.registerSecretCode("mfa.totp", string(codeBuf))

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
			Strategy:             prodcap.MFAStrategyVaultTOTP,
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
		Action:    "mfa.totp.generate",
		Domain:    normDomain,
		Origin:    safeOrigin,
		Strategy:  prodcap.MFAStrategyVaultTOTP,
		Attempt:   attempt,
		Outcome:   "allow",
		Timestamp: b.now(),
	}); auditErr != nil {
		b.releaseAttempt(acct, normDomain)
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyVaultTOTP, "audit_unavailable")
		b.finishSpan(span, auditErr)
		return TOTPInjectionReceipt{}, auditErr
	}

	if injErr := inject(ctx, codeBuf); injErr != nil {
		b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyVaultTOTP, "inject_error")
		b.finishSpan(span, injErr)
		return TOTPInjectionReceipt{}, injErr
	}

	receipt := TOTPInjectionReceipt{
		Strategy:          prodcap.MFAStrategyVaultTOTP,
		Domain:            normDomain,
		ExpiresAt:         expiresAt,
		Attempt:           attempt,
		AttemptsRemaining: remaining,
	}

	b.emitEvent(ctx, MFAEvent{
		Type:              EventMFATOTPInjected,
		AccountID:         acct,
		BotID:             botID,
		RunID:             runID,
		Domain:            normDomain,
		Strategy:          prodcap.MFAStrategyVaultTOTP,
		Outcome:           "ok",
		Attempt:           attempt,
		AttemptsRemaining: remaining,
		OccurredAt:        b.now(),
	})
	b.logEvent(ctx, acct, botID, runID, normDomain, prodcap.MFAStrategyVaultTOTP, "ok")
	return receipt, nil
}

func normalizeTOTPOptions(opts TOTPOptions) (TOTPOptions, func() hash.Hash, error) {
	alg := TOTPAlgorithm(strings.ToUpper(strings.TrimSpace(string(opts.Algorithm))))
	if alg == "" {
		alg = TOTPAlgorithmSHA1
	}
	var hashFn func() hash.Hash
	switch alg {
	case TOTPAlgorithmSHA1:
		hashFn = sha1.New
	case TOTPAlgorithmSHA256:
		hashFn = sha256.New
	case TOTPAlgorithmSHA512:
		hashFn = sha512.New
	default:
		return TOTPOptions{}, nil, fmt.Errorf("%w: unsupported TOTP algorithm %q", ports.ErrInvalidInput, opts.Algorithm)
	}

	digits := opts.Digits
	if digits == 0 {
		digits = DefaultTOTPDigits
	}
	if digits != 6 && digits != 8 {
		return TOTPOptions{}, nil, fmt.Errorf("%w: TOTP digits must be 6 or 8", ports.ErrInvalidInput)
	}

	period := opts.PeriodSec
	if period == 0 {
		period = DefaultTOTPPeriodSec
	}
	if period <= 0 {
		return TOTPOptions{}, nil, fmt.Errorf("%w: TOTP period must be > 0", ports.ErrInvalidInput)
	}

	return TOTPOptions{
		Algorithm: alg,
		Digits:    digits,
		PeriodSec: period,
	}, hashFn, nil
}

func decodeBase32Seed(seed string) ([]byte, error) {
	cleaned := strings.ToUpper(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(seed), " ", ""), "-", ""))
	cleaned = strings.TrimRight(cleaned, "=")
	if cleaned == "" {
		return nil, fmt.Errorf("%w: totp_seed is empty", ports.ErrInvalidInput)
	}
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(cleaned)
	if err != nil || len(key) == 0 {
		return nil, fmt.Errorf("%w: invalid base32 totp_seed", ports.ErrInvalidInput)
	}
	return key, nil
}

func extractTOTPFromVaultPayload(resolved ports.ResolvedCredential) (string, TOTPOptions, error) {
	if resolved.Meta.Kind != ports.CredentialKindTOTPSeed && resolved.Meta.Kind != ports.CredentialKindLogin {
		return "", TOTPOptions{}, fmt.Errorf("%w: credential kind %q cannot supply TOTP seed", ports.ErrInvalidInput, resolved.Meta.Kind)
	}
	opts := TOTPOptions{
		Algorithm: TOTPAlgorithmSHA1,
		Digits:    DefaultTOTPDigits,
		PeriodSec: DefaultTOTPPeriodSec,
	}

	raw := strings.TrimSpace(resolved.Payload["totp_seed"])
	if raw == "" {
		raw = strings.TrimSpace(resolved.Payload["totp_uri"])
	}
	if raw == "" && resolved.Meta.Kind == ports.CredentialKindTOTPSeed {
		raw = strings.TrimSpace(resolved.Payload["seed"])
	}
	if raw == "" {
		return "", TOTPOptions{}, fmt.Errorf("%w: credential payload missing totp_seed", ports.ErrInvalidInput)
	}

	if strings.HasPrefix(strings.ToLower(raw), "otpauth://") {
		seed, uriOpts, err := parseOTPAuthURI(raw)
		if err != nil {
			return "", TOTPOptions{}, err
		}
		raw = seed
		opts = uriOpts
	}

	if alg := strings.TrimSpace(resolved.Payload["totp_algorithm"]); alg != "" {
		opts.Algorithm = TOTPAlgorithm(strings.ToUpper(alg))
	}
	if dStr := strings.TrimSpace(resolved.Payload["totp_digits"]); dStr != "" {
		d, err := strconv.Atoi(dStr)
		if err != nil {
			return "", TOTPOptions{}, fmt.Errorf("%w: invalid totp_digits", ports.ErrInvalidInput)
		}
		opts.Digits = d
	}
	if pStr := strings.TrimSpace(resolved.Payload["totp_period"]); pStr != "" {
		p, err := strconv.ParseInt(pStr, 10, 64)
		if err != nil {
			return "", TOTPOptions{}, fmt.Errorf("%w: invalid totp_period", ports.ErrInvalidInput)
		}
		opts.PeriodSec = p
	}

	if _, _, err := normalizeTOTPOptions(opts); err != nil {
		return "", TOTPOptions{}, err
	}
	return raw, opts, nil
}

func parseOTPAuthURI(rawURI string) (string, TOTPOptions, error) {
	u, err := url.Parse(rawURI)
	if err != nil || !strings.EqualFold(u.Scheme, "otpauth") || !strings.EqualFold(u.Host, "totp") {
		return "", TOTPOptions{}, fmt.Errorf("%w: invalid otpauth totp URI", ports.ErrInvalidInput)
	}
	q := u.Query()
	secret := strings.TrimSpace(q.Get("secret"))
	if secret == "" {
		return "", TOTPOptions{}, fmt.Errorf("%w: otpauth URI missing secret parameter", ports.ErrInvalidInput)
	}
	opts := TOTPOptions{
		Algorithm: TOTPAlgorithmSHA1,
		Digits:    DefaultTOTPDigits,
		PeriodSec: DefaultTOTPPeriodSec,
	}
	if alg := strings.TrimSpace(q.Get("algorithm")); alg != "" {
		opts.Algorithm = TOTPAlgorithm(strings.ToUpper(alg))
	}
	if dStr := strings.TrimSpace(q.Get("digits")); dStr != "" {
		d, err := strconv.Atoi(dStr)
		if err != nil {
			return "", TOTPOptions{}, fmt.Errorf("%w: invalid otpauth digits", ports.ErrInvalidInput)
		}
		opts.Digits = d
	}
	if pStr := strings.TrimSpace(q.Get("period")); pStr != "" {
		p, err := strconv.ParseInt(pStr, 10, 64)
		if err != nil {
			return "", TOTPOptions{}, fmt.Errorf("%w: invalid otpauth period", ports.ErrInvalidInput)
		}
		opts.PeriodSec = p
	}
	return secret, opts, nil
}

func looksLikePlaintextTOTPSeed(ref string) bool {
	trimmed := strings.TrimSpace(ref)
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, "otpauth://") ||
		strings.HasPrefix(lower, "base32:") ||
		strings.HasPrefix(lower, "totp:") {
		return true
	}
	if strings.ContainsAny(trimmed, " \t\r\n=") {
		return true
	}
	// Vault credential IDs are 26-char ULIDs (or short opaque handles <= 26 chars);
	// longer pure RFC 4648 Base32 strings (e.g. 32+ char SHA-1/SHA-256 seeds) are plaintext seeds.
	if len(trimmed) > 26 {
		if _, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(trimmed)); err == nil {
			return true
		}
	}
	return false
}

func defaultBotActor(botID string) string {
	if botID != "" {
		return "bot:" + botID
	}
	return "mfa_broker"
}
