package signin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/mfa"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// ErrMFABrokerUnavailable indicates CR-009 MFA orchestration was invoked
// without a configured *mfa.Broker.
var ErrMFABrokerUnavailable = fmt.Errorf("%w: mfa broker unavailable", ports.ErrProviderUnavailable)

// ProfileAffinityRecommendation captures Layer 1 (CR-009, D-056, F26) trusted
// residential Desktop profile affinity routing for high-friction login domains
// (Apple, Facebook, Google, Microsoft, Okta, or org-configured domains).
type ProfileAffinityRecommendation struct {
	Domain                 string                    `json:"domain"`
	Strategy               prodcap.MFAStrategy       `json:"strategy"`
	PreferLocalHostProfile bool                      `json:"prefer_local_host_profile"`
	ProtectedAuthProfile   bool                      `json:"protected_auth_profile"`
	HighFrictionSite       bool                      `json:"high_friction_site"`
	PreferredBackend       ports.BrowserBackendKind  `json:"preferred_backend,omitempty"`
	PreferredHandoffMode   ports.LiveViewHandoffMode `json:"preferred_handoff_mode,omitempty"`
	RequiresLiveTakeover   bool                      `json:"requires_live_takeover"`
	AttemptsRemaining      int                       `json:"attempts_remaining"`
	MaxAttempts            int                       `json:"max_attempts"`
}

// MFAVerifyFunc optionally checks whether the active browser page accepted an
// injected MFA code (returning accepted=true when login succeeded, or false
// when the page still challenges MFA so anti-lockout tracking can escalate to
// Live Browser Takeover immediately upon the 3rd failed MFA attempt).
type MFAVerifyFunc func(ctx context.Context) (accepted bool, err error)

// MFAChallengeRequest configures one 4-layer MFA resolution/injection attempt
// during browser sign-in (CR-009, D-056, F26).
type MFAChallengeRequest struct {
	Target Target
	Domain string
	Ref    string

	// Optional explicit Vault TOTP credential ID override (defaults to mfa_site_policies).
	VaultTOTPSecretID string
	// Optional inbound scoped Mail/SMS OTP message for Layer 3 deterministic matching.
	ScopedOTP *prodcap.ScopedOTPRequest
	// Optional explicit HITL quick-entry challenge TTL for Layer 4.
	HITLTTL time.Duration
	// Optional clear/submit flags applied to the browser ref input.
	ClearFirst bool
	Submit     bool
	// Optional post-injection site acceptance verifier (returns false when site rejects code).
	Verify MFAVerifyFunc
	// Optional explicit timestamp (defaults to manager clock).
	At time.Time
}

// MFAChallengeResult carries strictly secret-free outcome metadata from a
// 4-layer MFA handling step. Zero TOTP/OTP digits ever enter this struct,
// screenshots, snapshots, transcripts, events, or logs.
type MFAChallengeResult struct {
	Domain              string                         `json:"domain"`
	Strategy            prodcap.MFAStrategy            `json:"strategy"`
	Affinity            *ProfileAffinityRecommendation `json:"affinity,omitempty"`
	Injected            bool                           `json:"injected"`
	Accepted            bool                           `json:"accepted"`
	ScreenshotsMasked   bool                           `json:"screenshots_masked"`
	Attempt             int                            `json:"attempt"`
	AttemptsRemaining   int                            `json:"attempts_remaining"`
	HITLChallenge       *mfa.HITLChallenge             `json:"hitl_challenge,omitempty"`
	EscalatedToTakeover bool                           `json:"escalated_to_takeover"`
	SignInRequest       *SignInRequest                 `json:"sign_in_request,omitempty"`
	WaitRequest         *park.WaitUserRequest          `json:"wait_request,omitempty"`
	ParkErr             error                          `json:"-"`
}

// MFAQuickEntrySubmission carries a human-submitted 6-digit MFA quick-entry
// code for Layer 4 (`POST /api/v1/sign-in-requests/{requestId}/mfa-code`).
// Code is passed as a mutable byte slice zeroized immediately upon delivery.
type MFAQuickEntrySubmission struct {
	SignInRequestID string
	ChallengeID     string
	Domain          string
	PageURL         string
	BotID           string
	RunID           string
	Code            []byte
	SubmittedBy     string
	Origin          string
	Untrusted       bool
}

// LogValue strictly redacts Code so quick-entry digits never enter logs.
func (s MFAQuickEntrySubmission) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("sign_in_request_id", s.SignInRequestID),
		slog.String("challenge_id", s.ChallengeID),
		slog.String("domain", s.Domain),
		slog.String("code", "[REDACTED]"),
	)
}

// ResolveProfileAffinity evaluates Layer 1 residential host profile affinity
// through CAP-MFA-BROKER for (account, bot, domain). For high-friction sites
// (Apple, Facebook, Google, Microsoft, Okta, or configured site policies), it
// recommends `playwright-persistent-mcp` on the user's trusted Desktop profile.
func (m *Manager) ResolveProfileAffinity(ctx context.Context, target Target, domain string) (ProfileAffinityRecommendation, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "browser.signin.mfa.profile_affinity")
	defer span.End()

	if m.mfaBroker == nil {
		return ProfileAffinityRecommendation{}, ErrMFABrokerUnavailable
	}
	acct, err := resolveAccount(ctx, target.AccountID)
	if err != nil {
		return ProfileAffinityRecommendation{}, err
	}
	ctx = ports.WithAccount(ctx, acct)

	normDomain := canonicalHost(firstNonEmpty(domain, target.CurrentURL))
	if normDomain == "" {
		return ProfileAffinityRecommendation{}, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}

	eval, err := m.mfaBroker.EvaluateStrategy(ctx, prodcap.MFAStrategyRequest{
		AccountID:           acct,
		BotID:               strings.TrimSpace(target.BotID),
		Domain:              normDomain,
		HasLocalHostProfile: target.HasLocalHost,
	})
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "evaluate_failed")
		return ProfileAffinityRecommendation{}, err
	}

	rec := ProfileAffinityRecommendation{
		Domain:                 eval.Decision.Domain,
		Strategy:               eval.Decision.Strategy,
		PreferLocalHostProfile: eval.PreferLocalHostProfile,
		ProtectedAuthProfile:   eval.ProtectedAuthProfile,
		HighFrictionSite:       eval.HighFrictionSite,
		RequiresLiveTakeover:   eval.RequiresLiveTakeover,
		AttemptsRemaining:      eval.Decision.AttemptsRemaining,
		MaxAttempts:            eval.Decision.MaxAttempts,
	}
	if eval.PreferLocalHostProfile {
		rec.PreferredBackend = ports.BrowserBackendPlaywrightPersistentMCP
		rec.PreferredHandoffMode = ports.LiveViewModeLocalHostWindow
	}

	span.SetAttributes(
		attribute.String("mfa.strategy", string(rec.Strategy)),
		attribute.Bool("mfa.prefer_local_host_profile", rec.PreferLocalHostProfile),
		attribute.Bool("mfa.high_friction_site", rec.HighFrictionSite),
	)
	span.SetStatus(codes.Ok, "ok")
	m.logOutcome(ctx, acct, target.BotID, target.RunID, "mfa_affinity_resolved",
		slog.String("op", "mfa_profile_affinity"),
		slog.String("domain", rec.Domain),
		slog.String("strategy", string(rec.Strategy)),
		slog.Bool("prefer_local_host_profile", rec.PreferLocalHostProfile),
	)
	return rec, nil
}

// HandleMFAChallenge executes CAP-MFA-BROKER's 4-layer MFA strategy integrated
// with browser sign-in:
//  1. Layer 1: Trusted residential local host profile affinity (`prefer_local_host_profile`)
//  2. Layer 2: Vault RFC 6238 TOTP silent ref injection under live `SecretScrubber`
//     (zero digits in transcripts, screenshots, snapshots, events, or logs)
//  3. Layer 3: Opt-in scoped <=120s deterministic Mail/SMS OTP matcher + silent injection
//  4. Layer 4: 1-tap MFA Quick-Entry receiver + hard 3-attempt anti-lockout cap
//     immediately pausing the run (`park.WaitUserError`) and escalating to Live
//     Browser Takeover (`request_sign_in`).
func (m *Manager) HandleMFAChallenge(ctx context.Context, req MFAChallengeRequest) (MFAChallengeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "browser.signin.mfa.handle")
	defer span.End()

	if m.mfaBroker == nil {
		return MFAChallengeResult{}, ErrMFABrokerUnavailable
	}
	acct, err := resolveAccount(ctx, req.Target.AccountID)
	if err != nil {
		return MFAChallengeResult{}, err
	}
	ctx = ports.WithAccount(ctx, acct)

	activeURL := resolveLiveSessionURL(ctx, req.Target.Session, req.Target.CurrentURL)
	if activeURL != "" && ports.IsSensitiveBrowserURL(activeURL) {
		return MFAChallengeResult{}, ErrSiteBlocked
	}
	normDomain := canonicalHost(firstNonEmpty(req.Domain, activeURL))
	if normDomain == "" {
		return MFAChallengeResult{}, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}

	affinity, err := m.ResolveProfileAffinity(ctx, req.Target, normDomain)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "strategy_error")
		return MFAChallengeResult{}, err
	}

	// If the 3-attempt anti-lockout cap is already exhausted, IMMEDIATELY pause
	// and escalate to Live Browser Takeover without attempting another code.
	if affinity.RequiresLiveTakeover {
		return m.escalateMFAToLiveTakeover(ctx, acct, req.Target, normDomain, &affinity, mfa.HardMaxAttempts)
	}

	// Attach fail-closed origin, redirect chain, and run/policy context for CAP-MFA-BROKER.
	mfaCtx := m.enrichMFAContext(ctx, req.Target, activeURL)

	// Decide active layer honoring strategy precedence while allowing explicit
	// Layer 2 TOTP secret override or Layer 3 inbound OTP message.
	strategy := affinity.Strategy
	if req.ScopedOTP != nil && (strategy == prodcap.MFAStrategyScopedOTPMatch || strategy == prodcap.MFAStrategyTrustedHostProfile) {
		strategy = prodcap.MFAStrategyScopedOTPMatch
	} else if strings.TrimSpace(req.VaultTOTPSecretID) != "" && (strategy == prodcap.MFAStrategyVaultTOTP || strategy == prodcap.MFAStrategyTrustedHostProfile) {
		strategy = prodcap.MFAStrategyVaultTOTP
	}

	switch strategy {
	case prodcap.MFAStrategyVaultTOTP:
		return m.executeVaultTOTP(mfaCtx, acct, req, normDomain, &affinity)

	case prodcap.MFAStrategyScopedOTPMatch:
		if req.ScopedOTP != nil {
			return m.executeScopedOTP(mfaCtx, acct, req, normDomain, &affinity)
		}
		// No inbound OTP message available yet — fall through to Layer 4 HITL quick-entry.
		return m.openHITLQuickEntry(mfaCtx, acct, req, normDomain, &affinity)

	case prodcap.MFAStrategyTrustedHostProfile:
		// If the site policy prefers local host profile AND has a Vault TOTP seed or
		// scoped OTP available when local profile is still challenged, use Layer 2/3.
		if pol, polErr := m.mfaBroker.ResolvePolicy(ctx, req.Target.BotID, normDomain); polErr == nil {
			if strings.TrimSpace(pol.VaultTOTPSecretID) != "" {
				reqCopy := req
				if strings.TrimSpace(reqCopy.VaultTOTPSecretID) == "" {
					reqCopy.VaultTOTPSecretID = pol.VaultTOTPSecretID
				}
				return m.executeVaultTOTP(mfaCtx, acct, reqCopy, normDomain, &affinity)
			}
		}
		span.SetStatus(codes.Ok, "trusted_host_profile")
		return MFAChallengeResult{
			Domain:            normDomain,
			Strategy:          prodcap.MFAStrategyTrustedHostProfile,
			Affinity:          &affinity,
			ScreenshotsMasked: true,
			AttemptsRemaining: affinity.AttemptsRemaining,
		}, nil

	default:
		// Layer 4: Open ephemeral 1-tap HITL MFA quick-entry challenge.
		return m.openHITLQuickEntry(mfaCtx, acct, req, normDomain, &affinity)
	}
}

// SubmitMFAQuickEntryCode receives human-entered 6-digit MFA code bytes for
// Layer 4 (`POST /api/v1/sign-in-requests/{requestId}/mfa-code`), enforces F2
// human-only validation, forwards to CAP-MFA-BROKER with immediate zeroization,
// and escalates to Live Browser Takeover if the 3-attempt cap is reached.
func (m *Manager) SubmitMFAQuickEntryCode(ctx context.Context, sub MFAQuickEntrySubmission) (mfa.HITLDispatchReceipt, *RequestSignInResult, error) {
	defer zeroBytes(sub.Code)
	if ctx == nil {
		ctx = context.Background()
	}
	if m.mfaBroker == nil {
		return mfa.HITLDispatchReceipt{}, nil, ErrMFABrokerUnavailable
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return mfa.HITLDispatchReceipt{}, nil, err
	}
	if err := validateHumanActor(sub.SubmittedBy, sub.Origin, sub.Untrusted); err != nil {
		m.logOutcome(ctx, acct, sub.BotID, sub.RunID, "mfa_untrusted_rejected", slog.String("op", "mfa_hitl_submit"))
		return mfa.HITLDispatchReceipt{}, nil, err
	}

	mfaCtx := mfa.WithRunID(ctx, sub.RunID)
	mfaCtx = mfa.WithActor(mfaCtx, strings.TrimSpace(sub.SubmittedBy))
	mfaCtx = mfa.WithUntrusted(mfaCtx, sub.Untrusted)
	if strings.TrimSpace(sub.PageURL) != "" {
		mfaCtx = mfa.WithOrigin(mfaCtx, sub.PageURL)
	}

	receipt, err := m.mfaBroker.SubmitHITLCodeBytes(mfaCtx, mfa.HITLCodeBytesSubmission{
		AccountID:   acct,
		BotID:       sub.BotID,
		RunID:       sub.RunID,
		Domain:      sub.Domain,
		ChallengeID: sub.ChallengeID,
		Code:        sub.Code,
		SubmittedBy: strings.TrimSpace(sub.SubmittedBy),
	})
	if err != nil {
		if mfa.IsLiveTakeoverRequired(err) {
			escRes, escErr := m.RequestSignIn(ctx, RequestSignInInput{
				Target: Target{
					AccountID: acct,
					BotID:     sub.BotID,
					RunID:     sub.RunID,
				},
				Site:        sub.Domain,
				Reason:      "MFA 3-attempt anti-lockout cap reached; human Live Browser Takeover required",
				MFAStrategy: prodcap.MFAStrategyHITLQuickEntry,
			})
			if escErr == nil {
				return mfa.HITLDispatchReceipt{}, &escRes, err
			}
		}
		return mfa.HITLDispatchReceipt{}, nil, err
	}
	return receipt, nil, nil
}

// AwaitAndInjectMFAQuickEntry waits on the ephemeral in-memory HITL challenge
// channel and silently types the human-entered code into `ref` under live
// SecretScrubber protection, zeroizing the code buffer immediately after return.
func (m *Manager) AwaitAndInjectMFAQuickEntry(
	ctx context.Context,
	target Target,
	challengeID string,
	ref string,
	clearFirst bool,
	submit bool,
) (mfa.HITLDispatchReceipt, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.mfaBroker == nil {
		return mfa.HITLDispatchReceipt{}, ErrMFABrokerUnavailable
	}
	if target.Session == nil {
		return mfa.HITLDispatchReceipt{}, fmt.Errorf("%w: browser session is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(ref) == "" {
		return mfa.HITLDispatchReceipt{}, fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}
	return m.mfaBroker.AwaitAndInjectHITL(ctx, challengeID, func(injectCtx context.Context, code []byte) error {
		return m.injectEphemeralCode(injectCtx, target, ref, "mfa.hitl", code, clearFirst, submit)
	})
}

func (m *Manager) executeVaultTOTP(
	mfaCtx context.Context,
	acct string,
	req MFAChallengeRequest,
	normDomain string,
	affinity *ProfileAffinityRecommendation,
) (MFAChallengeResult, error) {
	if req.Target.Session == nil {
		return MFAChallengeResult{}, fmt.Errorf("%w: browser session is required for TOTP injection", ports.ErrInvalidInput)
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		return MFAChallengeResult{}, fmt.Errorf("%w: ref is required for TOTP injection", ports.ErrInvalidInput)
	}

	secretID := strings.TrimSpace(req.VaultTOTPSecretID)
	if secretID == "" {
		if pol, polErr := m.mfaBroker.ResolvePolicy(mfaCtx, req.Target.BotID, normDomain); polErr == nil {
			secretID = strings.TrimSpace(pol.VaultTOTPSecretID)
		}
	}

	at := req.At
	if at.IsZero() {
		at = m.now()
	}

	receipt, err := m.mfaBroker.InjectTOTP(mfaCtx, prodcap.TOTPRequest{
		AccountID:         acct,
		BotID:             strings.TrimSpace(req.Target.BotID),
		Domain:            normDomain,
		VaultTOTPSecretID: secretID,
		At:                at,
	}, func(injectCtx context.Context, code []byte) error {
		return m.injectEphemeralCode(injectCtx, req.Target, ref, "mfa.totp", code, req.ClearFirst, req.Submit)
	})
	if err != nil {
		if mfa.IsLiveTakeoverRequired(err) {
			return m.escalateMFAToLiveTakeover(mfaCtx, acct, req.Target, normDomain, affinity, mfa.HardMaxAttempts)
		}
		return MFAChallengeResult{}, err
	}

	accepted := true
	if req.Verify != nil {
		ok, verErr := req.Verify(mfaCtx)
		if verErr != nil || !ok {
			accepted = false
		}
	}

	// Hard 3-attempt anti-lockout cap (AC-CR009-1): when the 3rd attempt fails
	// (AttemptsRemaining == 0 and site rejected the code), IMMEDIATELY pause and
	// escalate to Live Browser Takeover.
	if !accepted && receipt.AttemptsRemaining <= 0 {
		return m.escalateMFAToLiveTakeover(mfaCtx, acct, req.Target, normDomain, affinity, receipt.Attempt)
	}

	outcome := "mfa_totp_injected"
	if !accepted {
		outcome = "mfa_totp_rejected"
	}
	m.logOutcome(mfaCtx, acct, req.Target.BotID, req.Target.RunID, outcome,
		slog.String("op", "mfa_totp"),
		slog.String("domain", normDomain),
		slog.Int("attempt", receipt.Attempt),
		slog.Int("attempts_remaining", receipt.AttemptsRemaining),
	)

	return MFAChallengeResult{
		Domain:            normDomain,
		Strategy:          prodcap.MFAStrategyVaultTOTP,
		Affinity:          affinity,
		Injected:          true,
		Accepted:          accepted,
		ScreenshotsMasked: true,
		Attempt:           receipt.Attempt,
		AttemptsRemaining: receipt.AttemptsRemaining,
	}, nil
}

func (m *Manager) executeScopedOTP(
	mfaCtx context.Context,
	acct string,
	req MFAChallengeRequest,
	normDomain string,
	affinity *ProfileAffinityRecommendation,
) (MFAChallengeResult, error) {
	if req.Target.Session == nil {
		return MFAChallengeResult{}, fmt.Errorf("%w: browser session is required for scoped OTP injection", ports.ErrInvalidInput)
	}
	ref := strings.TrimSpace(req.Ref)
	if ref == "" {
		return MFAChallengeResult{}, fmt.Errorf("%w: ref is required for scoped OTP injection", ports.ErrInvalidInput)
	}

	otpReq := *req.ScopedOTP
	otpReq.AccountID = acct
	if strings.TrimSpace(otpReq.BotID) == "" {
		otpReq.BotID = strings.TrimSpace(req.Target.BotID)
	}
	if strings.TrimSpace(otpReq.Domain) == "" {
		otpReq.Domain = normDomain
	}

	receipt, err := m.mfaBroker.MatchAndInjectScopedOTP(mfaCtx, otpReq, func(injectCtx context.Context, code []byte) error {
		return m.injectEphemeralCode(injectCtx, req.Target, ref, "mfa.otp", code, req.ClearFirst, req.Submit)
	})
	if err != nil {
		if mfa.IsLiveTakeoverRequired(err) {
			return m.escalateMFAToLiveTakeover(mfaCtx, acct, req.Target, normDomain, affinity, mfa.HardMaxAttempts)
		}
		return MFAChallengeResult{}, err
	}

	accepted := true
	if req.Verify != nil {
		ok, verErr := req.Verify(mfaCtx)
		if verErr != nil || !ok {
			accepted = false
		}
	}

	if !accepted && receipt.AttemptsRemaining <= 0 {
		return m.escalateMFAToLiveTakeover(mfaCtx, acct, req.Target, normDomain, affinity, receipt.Attempt)
	}

	outcome := "mfa_otp_injected"
	if !accepted {
		outcome = "mfa_otp_rejected"
	}
	m.logOutcome(mfaCtx, acct, req.Target.BotID, req.Target.RunID, outcome,
		slog.String("op", "mfa_scoped_otp"),
		slog.String("domain", normDomain),
		slog.Int("attempt", receipt.Attempt),
		slog.Int("attempts_remaining", receipt.AttemptsRemaining),
	)

	return MFAChallengeResult{
		Domain:            normDomain,
		Strategy:          prodcap.MFAStrategyScopedOTPMatch,
		Affinity:          affinity,
		Injected:          true,
		Accepted:          accepted,
		ScreenshotsMasked: true,
		Attempt:           receipt.Attempt,
		AttemptsRemaining: receipt.AttemptsRemaining,
	}, nil
}

func (m *Manager) openHITLQuickEntry(
	mfaCtx context.Context,
	acct string,
	req MFAChallengeRequest,
	normDomain string,
	affinity *ProfileAffinityRecommendation,
) (MFAChallengeResult, error) {
	activeURL := resolveLiveSessionURL(mfaCtx, req.Target.Session, req.Target.CurrentURL)
	ch, err := m.mfaBroker.OpenHITLChallenge(mfaCtx, mfa.HITLChallengeRequest{
		AccountID: acct,
		BotID:     strings.TrimSpace(req.Target.BotID),
		RunID:     strings.TrimSpace(req.Target.RunID),
		Domain:    normDomain,
		Origin:    sanitizeOriginOrEmpty(activeURL),
		TTL:       req.HITLTTL,
	})
	if err != nil {
		if mfa.IsLiveTakeoverRequired(err) {
			return m.escalateMFAToLiveTakeover(mfaCtx, acct, req.Target, normDomain, affinity, mfa.HardMaxAttempts)
		}
		return MFAChallengeResult{}, err
	}

	m.logOutcome(mfaCtx, acct, req.Target.BotID, req.Target.RunID, "mfa_hitl_opened",
		slog.String("op", "mfa_hitl_open"),
		slog.String("domain", normDomain),
		slog.String("challenge_id", ch.ChallengeID),
		slog.Int("attempts_remaining", ch.AttemptsRemaining),
	)

	return MFAChallengeResult{
		Domain:            normDomain,
		Strategy:          prodcap.MFAStrategyHITLQuickEntry,
		Affinity:          affinity,
		ScreenshotsMasked: true,
		AttemptsRemaining: ch.AttemptsRemaining,
		HITLChallenge:     &ch,
	}, nil
}

func (m *Manager) escalateMFAToLiveTakeover(
	ctx context.Context,
	acct string,
	target Target,
	normDomain string,
	affinity *ProfileAffinityRecommendation,
	attemptsUsed int,
) (MFAChallengeResult, error) {
	reason := fmt.Sprintf("MFA verification failed after %d attempts on %s; human Live Browser Takeover required", attemptsUsed, normDomain)
	signInRes, err := m.RequestSignIn(ctx, RequestSignInInput{
		Target:      target,
		Site:        normDomain,
		Reason:      reason,
		MFAStrategy: prodcap.MFAStrategyHITLQuickEntry,
	})
	if err != nil {
		return MFAChallengeResult{}, err
	}

	m.logOutcome(ctx, acct, target.BotID, target.RunID, "escalated_live_takeover",
		slog.String("op", "mfa_escalate_takeover"),
		slog.String("domain", normDomain),
		slog.String("request_id", signInRes.Request.ID),
		slog.Int("attempts_used", attemptsUsed),
	)

	reqCopy := signInRes.Request
	waitCopy := signInRes.WaitRequest
	parkErr := park.NewWaitUserError(waitCopy)

	return MFAChallengeResult{
		Domain:              normDomain,
		Strategy:            prodcap.MFAStrategyHITLQuickEntry,
		Affinity:            affinity,
		ScreenshotsMasked:   true,
		Attempt:             attemptsUsed,
		AttemptsRemaining:   0,
		EscalatedToTakeover: true,
		SignInRequest:       &reqCopy,
		WaitRequest:         &waitCopy,
		ParkErr:             parkErr,
	}, parkErr
}

func (m *Manager) injectEphemeralCode(
	ctx context.Context,
	target Target,
	ref string,
	label string,
	code []byte,
	clearFirst bool,
	submit bool,
) error {
	if len(code) == 0 {
		return fmt.Errorf("%w: empty MFA code", ports.ErrInvalidInput)
	}
	codeStr := string(code)
	registerNamedOrRaw(m.scrubber, label, codeStr)
	if m.mfaBroker != nil && m.mfaBroker.Scrubber() != nil {
		registerNamedOrRaw(m.mfaBroker.Scrubber(), label, codeStr)
	}

	if err := target.Session.Type(ctx, ref, codeStr, ports.BrowserTypeOpts{
		ClearFirst: clearFirst,
		Submit:     submit,
		Secret:     true,
	}); err != nil {
		return errors.New(m.scrub(err.Error()))
	}
	return nil
}

func (m *Manager) enrichMFAContext(ctx context.Context, target Target, activeURL string) context.Context {
	out := ctx
	if activeURL != "" {
		out = mfa.WithOrigin(out, activeURL)
	}
	if len(target.RedirectChain) > 0 {
		out = mfa.WithOriginChain(out, target.RedirectChain)
	}
	mode := target.Mode
	if mode == "" {
		mode = ports.PolicyModeFull
	}
	out = mfa.WithPolicyContext(out, mfa.PolicyContext{
		ConversationID: target.ConversationID,
		RunID:          target.RunID,
		Origin:         target.Origin,
		Mode:           mode,
		Tainted:        target.Tainted,
		Kind:           ports.ActionKindChange,
	})
	if target.RunID != "" {
		out = mfa.WithRunID(out, target.RunID)
	}
	out = mfa.WithActor(out, firstNonEmpty(target.Actor, actorForBot(target.BotID)))
	return out
}
