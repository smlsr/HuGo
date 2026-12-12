// Package mfa implements HUGO's 4-layer MFA / 2FA / passkey broker
// (`CAP-MFA-BROKER`, `CR-009`, `D-056`, `docs/spec/DOMAIN-FLOWS.md#F26`):
//
//  1. Trusted-Device Residential Profile Affinity (`prefer_local_host_profile`)
//  2. Vault-Native Pure-Go RFC 6238 TOTP Generator (`CAP-VAULT-CORE` + live `SecretScrubber`)
//  3. Opt-In Scoped Deterministic Mail/SMS OTP Matcher (`policy.Decide` + audit-first,
//     strict domain & sender allowlist, `<= 120s` window, zero LLM parsing)
//  4. Instant HITL 6-Digit Quick-Entry & Live Browser Takeover (ephemeral in-memory
//     `chan []byte` zeroized immediately after dispatch, hard 3-attempt anti-lockout cap,
//     secret-free `signin.mfa.requested`/`signin.mfa.resolved` events)
//
// Every sensitive operation enforces tenant isolation (`ports.RequireAccount`),
// fail-closed origin binding, fail-closed `policy.Decide` + pre-dispatch audit
// logging, live `SecretScrubber` registration, and secret-free telemetry.
package mfa

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log event name for CAP-MFA-BROKER.
	LogEvent = "cap.cap_mfa_broker"

	// ServiceName is the canonical component identifier for MFA broker logs and spans.
	ServiceName = "mfa"

	// CloudRepoKeyMFABroker is the Repos registry key used by WireCloud.
	CloudRepoKeyMFABroker = "mfa_broker"

	// CloudRepoKeyAuditSink is the Repos registry key consulted by WireCloud for
	// an MFA-specific AuditSink before falling back to shared audit recorders.
	CloudRepoKeyAuditSink = "mfa.audit_sink"

	// EnvMaxOTPWindowSec is the documented CONFIG-KEYS.md upper bound for scoped OTP lookback.
	EnvMaxOTPWindowSec = "HUGO_MFA_OTP_MAX_WINDOW_SEC"

	// DefaultMaxOTPWindowSec is the hard upper bound (120 seconds) for Layer 3 OTP freshness.
	DefaultMaxOTPWindowSec = 120

	// HardMaxAttempts is the hard anti-lockout ceiling (3 attempts) before Live Takeover escalation.
	HardMaxAttempts = 3

	// ToolMFATOTP is the canonical policy tool name evaluated for Layer 2 Vault TOTP resolution.
	ToolMFATOTP = "mfa_totp"

	// ToolMFAScopedOTP is the canonical policy tool name evaluated for Layer 3 scoped OTP matching.
	ToolMFAScopedOTP = "mfa_scoped_otp"

	// EventSigninMFARequested is emitted when an HITL MFA quick-entry challenge is opened.
	EventSigninMFARequested = "signin.mfa.requested"

	// EventSigninMFAResolved is emitted when an HITL MFA challenge resolves, cancels, expires, or escalates.
	EventSigninMFAResolved = "signin.mfa.resolved"

	// EventMFAChallengeDetected is emitted when an MFA strategy resolution occurs.
	EventMFAChallengeDetected = "mfa.challenge.detected"

	// EventMFATOTPInjected is emitted when a Vault TOTP code is generated/injected (metadata only).
	EventMFATOTPInjected = "mfa.totp.injected"

	// EventMFAOTPMatched is emitted when a scoped Mail/SMS OTP code matches (metadata only).
	EventMFAOTPMatched = "mfa.otp.matched"

	// EventMFAHITLRequested is emitted alongside signin.mfa.requested for CR-009 telemetry streams.
	EventMFAHITLRequested = "mfa.hitl.requested"

	// EventMFAHITLSubmitted is emitted alongside signin.mfa.resolved when a human submits an MFA code.
	EventMFAHITLSubmitted = "mfa.hitl.submitted"

	// EventMFAAttemptCapReached is emitted when the hard 3-attempt anti-lockout cap triggers Live Takeover.
	EventMFAAttemptCapReached = "mfa.attempt_cap_reached"

	// AttentionStateNeeded signals the Attention Rim (`D-052`, `F26`) on pending HITL MFA prompts.
	AttentionStateNeeded = "attention_needed"

	// LiveTakeoverAction names the canonical sign-in handoff tool escalated to after 3 failed attempts.
	LiveTakeoverAction = "request_sign_in"
)

var (
	// ErrOriginMismatch indicates the active URL, redirect chain, or site policy violated
	// strict fail-closed origin binding. Wraps vault.ErrOriginMismatch and ports.ErrOriginNotAllowed.
	ErrOriginMismatch = fmt.Errorf("%w: mfa origin mismatch", vault.ErrOriginMismatch)

	// ErrPolicyDenied indicates ports.Policy.Decide did not return PolicyOutcomeAllow
	// (or no policy engine is configured).
	ErrPolicyDenied = errors.New("mfa: policy denied mfa operation")

	// ErrAuditFailed indicates pre-dispatch audit persistence failed (fail closed).
	// Wraps audit.ErrAuditUnavailable.
	ErrAuditFailed = fmt.Errorf("%w: mfa audit write failed", audit.ErrAuditUnavailable)

	// ErrVaultUnavailable indicates Layer 2 TOTP resolution was requested without a configured vault.
	ErrVaultUnavailable = fmt.Errorf("%w: credential vault is not configured", ports.ErrProviderUnavailable)

	// ErrUntrustedSubmission indicates an untrusted or tainted source attempted to submit
	// an HITL MFA quick-entry code (DOMAIN-FLOWS.md F2).
	ErrUntrustedSubmission = errors.New("mfa: untrusted source cannot submit HITL MFA code")

	// ErrChallengeExpired indicates an HITL quick-entry challenge expired before a code arrived.
	ErrChallengeExpired = fmt.Errorf("%w: mfa challenge expired", ports.ErrConflict)

	// ErrChallengeResolved indicates an HITL quick-entry challenge was already resolved or closed.
	ErrChallengeResolved = fmt.Errorf("%w: mfa challenge already resolved", ports.ErrConflict)
)

// DefaultHighFrictionLocalProfileDomains enumerates consumer and enterprise login
// domains pinned to trusted residential local Desktop profiles by default (D-056, AC-1).
var DefaultHighFrictionLocalProfileDomains = []string{
	"apple.com",
	"icloud.com",
	"facebook.com",
	"meta.com",
	"google.com",
	"live.com",
	"microsoftonline.com",
	"okta.com",
}

// IsHighFrictionLocalProfileDomain reports whether domain is (or is a subdomain of)
// one of the built-in high-friction residential profile affinity domains.
func IsHighFrictionLocalProfileDomain(domain string) bool {
	norm, err := NormalizeDomainStrict(domain)
	if err != nil {
		return false
	}
	for _, base := range DefaultHighFrictionLocalProfileDomains {
		if norm == base || strings.HasSuffix(norm, "."+base) {
			return true
		}
	}
	return false
}

// TakeoverEscalationError wraps prodcap.ErrMFAAttemptCapExceeded with explicit
// metadata signaling callers (`BRW-SIGNIN`, `API-SIGNIN`) to escalate to 1-click
// Live Browser Takeover (`request_sign_in`).
type TakeoverEscalationError struct {
	Domain               string
	ChallengeID          string
	AttemptsUsed         int
	MaxAttempts          int
	LiveTakeoverRequired bool
	HandoffAction        string
}

// Error returns a secret-free description of the anti-lockout escalation.
func (e *TakeoverEscalationError) Error() string {
	if e == nil {
		return prodcap.ErrMFAAttemptCapExceeded.Error()
	}
	return fmt.Sprintf("%s: domain=%s attempts=%d/%d action=%s",
		prodcap.ErrMFAAttemptCapExceeded.Error(),
		e.Domain,
		e.AttemptsUsed,
		e.MaxAttempts,
		e.HandoffAction,
	)
}

// Unwrap allows errors.Is(err, prodcap.ErrMFAAttemptCapExceeded) to match.
func (e *TakeoverEscalationError) Unwrap() error {
	return prodcap.ErrMFAAttemptCapExceeded
}

// IsLiveTakeoverRequired reports whether err requires escalating the challenge
// to Live Browser Takeover due to the hard 3-attempt anti-lockout cap.
func IsLiveTakeoverRequired(err error) bool {
	var esc *TakeoverEscalationError
	if errors.As(err, &esc) {
		return esc.LiveTakeoverRequired
	}
	return errors.Is(err, prodcap.ErrMFAAttemptCapExceeded)
}

// PolicyRepository reads tenant-scoped per-site MFA policies (`mfa_site_policies`).
// *prodcapstore.MFASitePolicyRepo satisfies this interface directly.
type PolicyRepository interface {
	LookupByDomain(ctx context.Context, botID, domain string) (prodcapstore.MFASitePolicy, error)
}

var _ PolicyRepository = (*prodcapstore.MFASitePolicyRepo)(nil)

// MemoryPolicyRepository is a thread-safe, tenant-scoped in-memory PolicyRepository
// useful for unit tests, conformance suites, and local harnesses.
type MemoryPolicyRepository struct {
	mu       sync.RWMutex
	policies map[string]prodcapstore.MFASitePolicy
}

// NewMemoryPolicyRepository constructs an empty MemoryPolicyRepository.
func NewMemoryPolicyRepository() *MemoryPolicyRepository {
	return &MemoryPolicyRepository{
		policies: make(map[string]prodcapstore.MFASitePolicy),
	}
}

// Set stores a site MFA policy keyed by (account_id, bot_id, normalized domain).
func (r *MemoryPolicyRepository) Set(pol prodcapstore.MFASitePolicy) error {
	if strings.TrimSpace(pol.AccountID) == "" {
		return ports.ErrMissingAccount
	}
	norm, err := NormalizeDomainStrict(pol.Domain)
	if err != nil {
		return err
	}
	pol.Domain = norm
	if strings.TrimSpace(string(pol.OTPSenderAllowlist)) == "" {
		pol.OTPSenderAllowlist = prodcapstore.JSONText("[]")
	}
	botID := ""
	if pol.BotID != nil {
		botID = strings.TrimSpace(*pol.BotID)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.policies == nil {
		r.policies = make(map[string]prodcapstore.MFASitePolicy)
	}
	r.policies[pol.AccountID+"|"+botID+"|"+norm] = pol
	return nil
}

// LookupByDomain resolves the most specific MFA policy for (account, botID, domain),
// preferring a bot-scoped policy over an account-wide (bot_id IS NULL) policy.
func (r *MemoryPolicyRepository) LookupByDomain(ctx context.Context, botID, domain string) (prodcapstore.MFASitePolicy, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcapstore.MFASitePolicy{}, err
	}
	norm, err := NormalizeDomainStrict(domain)
	if err != nil {
		return prodcapstore.MFASitePolicy{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if botID != "" {
		if pol, ok := r.policies[acct+"|"+botID+"|"+norm]; ok {
			return pol, nil
		}
	}
	if pol, ok := r.policies[acct+"||"+norm]; ok {
		return pol, nil
	}
	return prodcapstore.MFASitePolicy{}, ports.ErrNotFound
}

// SitePolicy is the normalized, clamped effective MFA policy for one site.
type SitePolicy struct {
	AccountID              string
	BotID                  string
	Domain                 string
	PreferLocalHostProfile bool
	VaultTOTPSecretID      string
	AllowMailOTPMatch      bool
	AllowSMSOTPMatch       bool
	OTPSenderAllowlist     []string
	OTPWindowSec           int
	MaxAttempts            int
	FromExplicitPolicy     bool
}

// LogValue redacts VaultTOTPSecretID and sender entries from structured logs.
func (p SitePolicy) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", p.AccountID),
		slog.String("bot_id", p.BotID),
		slog.String("domain", p.Domain),
		slog.Bool("prefer_local_host_profile", p.PreferLocalHostProfile),
		slog.Bool("has_vault_totp", p.VaultTOTPSecretID != ""),
		slog.Bool("allow_mail_otp", p.AllowMailOTPMatch),
		slog.Bool("allow_sms_otp", p.AllowSMSOTPMatch),
		slog.Int("otp_window_sec", p.OTPWindowSec),
		slog.Int("max_attempts", p.MaxAttempts),
	)
}

// StrategyEvaluation enriches prodcap.MFAStrategyDecision with Layer 1 profile
// affinity and Layer 4 Live Takeover escalation metadata.
type StrategyEvaluation struct {
	Decision               prodcap.MFAStrategyDecision `json:"decision"`
	PreferLocalHostProfile bool                        `json:"prefer_local_host_profile"`
	ProtectedAuthProfile   bool                        `json:"protected_auth_profile"`
	HighFrictionSite       bool                        `json:"high_friction_site"`
	RequiresLiveTakeover   bool                        `json:"requires_live_takeover"`
}

// AuditRecord captures a strictly secret-free audit entry for every MFA operation
// and refusal. It NEVER stores codes, seeds, message bodies, or raw user emails.
type AuditRecord struct {
	AccountID   string
	BotID       string
	RunID       string
	Actor       string
	Action      string
	Domain      string
	Origin      string
	Strategy    prodcap.MFAStrategy
	Channel     prodcap.OTPChannel
	ChallengeID string
	Attempt     int
	Outcome     string
	Reason      string
	Timestamp   time.Time
}

// AuditSink persists pre-dispatch MFA audit rows. Any non-nil error causes the
// MFA operation to fail closed without returning or dispatching any code.
type AuditSink interface {
	Record(ctx context.Context, rec AuditRecord) error
}

// MemoryAuditSink is a concurrency-safe in-memory AuditSink for unit tests.
type MemoryAuditSink struct {
	mu      sync.Mutex
	records []AuditRecord
	failErr error
}

// NewMemoryAuditSink constructs an empty MemoryAuditSink.
func NewMemoryAuditSink() *MemoryAuditSink {
	return &MemoryAuditSink{}
}

// SetError injects an error returned by subsequent Record calls to test fail-closed behavior.
func (m *MemoryAuditSink) SetError(err error) {
	m.mu.Lock()
	m.failErr = err
	m.mu.Unlock()
}

// Record appends rec unless a test failure is injected.
func (m *MemoryAuditSink) Record(_ context.Context, rec AuditRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failErr != nil {
		return m.failErr
	}
	m.records = append(m.records, rec)
	return nil
}

// Records returns a snapshot copy of all recorded audit entries.
func (m *MemoryAuditSink) Records() []AuditRecord {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditRecord, len(m.records))
	copy(out, m.records)
	return out
}

// PolicyAuditSink adapts internal/policy/audit.Recorder to AuditSink so every MFA
// decision and refusal appends to the tenant's tamper-evident hash chain.
type PolicyAuditSink struct {
	recorder *audit.Recorder
}

// NewPolicyAuditSink wraps rec as an AuditSink.
func NewPolicyAuditSink(rec *audit.Recorder) *PolicyAuditSink {
	return &PolicyAuditSink{recorder: rec}
}

// Record appends a redacted, hash-chained audit row through internal/policy/audit.
func (p *PolicyAuditSink) Record(ctx context.Context, rec AuditRecord) error {
	if p == nil || p.recorder == nil {
		return ErrAuditFailed
	}
	target := rec.Domain
	if rec.Origin != "" {
		target = rec.Origin
	}
	if rec.ChallengeID != "" {
		if target != "" {
			target += " challenge:" + rec.ChallengeID
		} else {
			target = "challenge:" + rec.ChallengeID
		}
	}
	actor := rec.Actor
	if actor == "" {
		if rec.BotID != "" {
			actor = "bot:" + rec.BotID
		} else {
			actor = "mfa_broker"
		}
	}
	_, err := p.recorder.Record(ctx, audit.Entry{
		AccountID: rec.AccountID,
		BotID:     rec.BotID,
		RunID:     rec.RunID,
		Actor:     actor,
		Tool:      rec.Action,
		Kind:      ports.ActionKindCredentialChange,
		Target:    target,
		Outcome:   rec.Outcome,
		At:        rec.Timestamp,
	})
	return err
}

// MFAEvent is a strictly secret-free lifecycle event emitted across the 4-layer
// MFA broker. It NEVER carries TOTP seeds, OTP digits, HITL codes, message bodies,
// or raw email/SMS sender identities.
type MFAEvent struct {
	Type                 string              `json:"type"`
	AccountID            string              `json:"account_id"`
	BotID                string              `json:"bot_id,omitempty"`
	RunID                string              `json:"run_id,omitempty"`
	Domain               string              `json:"domain"`
	SignInRequestID      string              `json:"sign_in_request_id,omitempty"`
	ChallengeID          string              `json:"challenge_id,omitempty"`
	Strategy             prodcap.MFAStrategy `json:"strategy,omitempty"`
	Channel              prodcap.OTPChannel  `json:"channel,omitempty"`
	Outcome              string              `json:"outcome"`
	Attempt              int                 `json:"attempt,omitempty"`
	AttemptsRemaining    int                 `json:"attempts_remaining"`
	LiveTakeoverRequired bool                `json:"live_takeover_required,omitempty"`
	AttentionState       string              `json:"attention_state,omitempty"`
	OccurredAt           time.Time           `json:"occurred_at"`
}

// EventTopic returns the ports.Bus topic used for MFA lifecycle events in an account.
func EventTopic(accountID string) string {
	return "mfa." + accountID
}

// EventSink optionally observes emitted secret-free MFA lifecycle events.
type EventSink func(ctx context.Context, ev MFAEvent)

// PolicyContext supplies optional run-level attributes forwarded to ports.Policy.Decide
// without modifying the fixed prodcap.MFABroker interface signatures.
type PolicyContext struct {
	ConversationID string
	RunID          string
	Origin         string
	Mode           ports.PolicyMode
	Tainted        bool
	Kind           ports.ActionKind
}

type contextKey int

const (
	ctxKeyOrigin contextKey = iota + 1
	ctxKeyOriginChain
	ctxKeyPolicyContext
	ctxKeyRunID
	ctxKeyActor
	ctxKeyUntrusted
	ctxKeyToolName
)

// WithOrigin binds an active page URL to ctx for strict fail-closed origin verification.
func WithOrigin(ctx context.Context, activeURL string) context.Context {
	return context.WithValue(ctx, ctxKeyOrigin, activeURL)
}

// WithOriginChain binds a navigation redirect chain `[initial, ..., current]` to ctx
// for strict same-origin and non-downgrade verification.
func WithOriginChain(ctx context.Context, chain []string) context.Context {
	return context.WithValue(ctx, ctxKeyOriginChain, slices.Clone(chain))
}

// WithPolicyContext attaches run-level policy attributes to ctx.
func WithPolicyContext(ctx context.Context, pc PolicyContext) context.Context {
	return context.WithValue(ctx, ctxKeyPolicyContext, pc)
}

// WithRunID attaches a run_id to ctx for audit and structured log correlation.
func WithRunID(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, ctxKeyRunID, strings.TrimSpace(runID))
}

// WithActor attaches an actor identifier (non-secret; e.g. "user:<id>") to ctx.
func WithActor(ctx context.Context, actor string) context.Context {
	return context.WithValue(ctx, ctxKeyActor, strings.TrimSpace(actor))
}

// WithUntrusted marks ctx as originating from untrusted content (pages, email, files,
// MCP results, or other bots) so HITL quick-entry submission is hard-blocked (F2).
func WithUntrusted(ctx context.Context, untrusted bool) context.Context {
	return context.WithValue(ctx, ctxKeyUntrusted, untrusted)
}

// WithToolName overrides the vault/policy tool name passed to CredentialVault.ResolveForAction.
func WithToolName(ctx context.Context, tool string) context.Context {
	return context.WithValue(ctx, ctxKeyToolName, strings.TrimSpace(tool))
}

func originFromContext(ctx context.Context) (string, bool) {
	if ctx == nil {
		return "", false
	}
	v, ok := ctx.Value(ctxKeyOrigin).(string)
	return v, ok
}

func originChainFromContext(ctx context.Context) ([]string, bool) {
	if ctx == nil {
		return nil, false
	}
	v, ok := ctx.Value(ctxKeyOriginChain).([]string)
	return v, ok
}

func policyContextFromContext(ctx context.Context) (PolicyContext, bool) {
	if ctx == nil {
		return PolicyContext{}, false
	}
	pc, ok := ctx.Value(ctxKeyPolicyContext).(PolicyContext)
	return pc, ok
}

func runIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(ctxKeyRunID).(string); ok && v != "" {
		return v
	}
	if pc, ok := ctx.Value(ctxKeyPolicyContext).(PolicyContext); ok && pc.RunID != "" {
		return pc.RunID
	}
	return ""
}

func actorFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(ctxKeyActor).(string); ok {
		return v
	}
	return ""
}

func isUntrustedContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	if v, ok := ctx.Value(ctxKeyUntrusted).(bool); ok && v {
		return true
	}
	if pc, ok := ctx.Value(ctxKeyPolicyContext).(PolicyContext); ok && pc.Tainted {
		return true
	}
	return false
}

func toolNameFromContext(ctx context.Context, fallback string) string {
	if ctx != nil {
		if v, ok := ctx.Value(ctxKeyToolName).(string); ok && v != "" {
			return v
		}
	}
	return fallback
}

// BrokerOption configures a Broker.
type BrokerOption func(*Broker)

// WithPolicyRepo attaches a PolicyRepository reading `mfa_site_policies`.
func WithPolicyRepo(repo PolicyRepository) BrokerOption {
	return func(b *Broker) { b.policyRepo = repo }
}

// WithVault attaches a CAP-VAULT-CORE ports.CredentialVault for Layer 2 TOTP seeds.
func WithVault(v ports.CredentialVault) BrokerOption {
	return func(b *Broker) { b.vault = v }
}

// WithScrubber attaches a live ports.SecretScrubber for generated/matched/submitted codes.
func WithScrubber(sc ports.SecretScrubber) BrokerOption {
	return func(b *Broker) {
		if sc != nil {
			b.scrubber = sc
		}
	}
}

// WithPolicy attaches a ports.Policy engine enforced fail-closed before Layer 2/3 code use.
func WithPolicy(p ports.Policy) BrokerOption {
	return func(b *Broker) { b.policy = p }
}

// WithAuditSink attaches a fail-closed pre-dispatch AuditSink.
func WithAuditSink(sink AuditSink) BrokerOption {
	return func(b *Broker) { b.audit = sink }
}

// WithBus attaches a ports.Bus for publishing secret-free MFA lifecycle events.
func WithBus(bus ports.Bus) BrokerOption {
	return func(b *Broker) { b.bus = bus }
}

// WithEventSink attaches an in-process callback observing emitted secret-free MFAEvents.
func WithEventSink(sink EventSink) BrokerOption {
	return func(b *Broker) { b.eventSink = sink }
}

// WithClock overrides the broker clock (defaults to ports.RealClock{}).
func WithClock(clk ports.Clock) BrokerOption {
	return func(b *Broker) {
		if clk != nil {
			b.clock = clk
		}
	}
}

// WithLogger attaches a structured logger for `cap.cap_mfa_broker` events.
// When the broker uses *vault.Scrubber, log records are also wrapped through
// Scrubber.WrapSlogHandler as defense-in-depth against code/seed leakage.
func WithLogger(logger *slog.Logger) BrokerOption {
	return func(b *Broker) { b.rawLogger = logger }
}

// WithTracer attaches an OpenTelemetry tracer for MFA broker spans.
func WithTracer(tracer trace.Tracer) BrokerOption {
	return func(b *Broker) { b.tracer = tracer }
}

// WithMaxOTPWindowSec configures the upper bound for Layer 3 OTP freshness in seconds.
// Values above DefaultMaxOTPWindowSec (120s) are clamped to 120s per D-056; values <= 0
// default to 120s.
func WithMaxOTPWindowSec(sec int) BrokerOption {
	return func(b *Broker) {
		if sec <= 0 || sec > DefaultMaxOTPWindowSec {
			b.maxOTPWindowSec = DefaultMaxOTPWindowSec
			return
		}
		b.maxOTPWindowSec = sec
	}
}

// WithDefaultBotID configures a fallback bot ID used only when a port request
// omits BotID (for example, in single-bot hugod runtimes or conformance fixtures).
func WithDefaultBotID(botID string) BrokerOption {
	return func(b *Broker) { b.defaultBotID = strings.TrimSpace(botID) }
}

// WithRequireRegisteredChallenge makes SubmitHITLCode require a pre-opened
// challenge created via OpenHITLChallenge (returning ports.ErrNotFound otherwise).
func WithRequireRegisteredChallenge(require bool) BrokerOption {
	return func(b *Broker) { b.requireRegisteredChallenge = require }
}

// Broker implements prodcap.MFABroker with 4-layer strategy resolution, pure-Go
// RFC 6238 Vault TOTP generation, opt-in scoped deterministic Mail/SMS OTP matching,
// and an ephemeral zeroizing HITL quick-entry channel with hard 3-attempt escalation.
type Broker struct {
	policyRepo                 PolicyRepository
	vault                      ports.CredentialVault
	scrubber                   ports.SecretScrubber
	policy                     ports.Policy
	audit                      AuditSink
	bus                        ports.Bus
	eventSink                  EventSink
	clock                      ports.Clock
	rawLogger                  *slog.Logger
	logger                     *slog.Logger
	tracer                     trace.Tracer
	maxOTPWindowSec            int
	defaultBotID               string
	requireRegisteredChallenge bool

	mu              sync.Mutex
	attempts        map[string]int            // keyed by accountID + "|" + normDomain
	challenges      map[string]*hitlChallenge // keyed by accountID + "|" + challengeID
	challengeOwners map[string]string         // keyed by challengeID -> owner accountID
}

var _ prodcap.MFABroker = (*Broker)(nil)

// NewBroker constructs a Broker with the provided options.
// If no SecretScrubber is supplied, a fresh live *vault.Scrubber is initialized
// automatically so generated/matched/submitted MFA codes are always registered.
func NewBroker(opts ...BrokerOption) *Broker {
	b := &Broker{
		clock:           ports.RealClock{},
		maxOTPWindowSec: DefaultMaxOTPWindowSec,
		attempts:        make(map[string]int),
		challenges:      make(map[string]*hitlChallenge),
		challengeOwners: make(map[string]string),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	if b.scrubber == nil {
		b.scrubber = vault.NewScrubber()
	}
	if b.rawLogger != nil {
		if sc, ok := b.scrubber.(*vault.Scrubber); ok {
			b.logger = slog.New(sc.WrapSlogHandler(b.rawLogger.Handler()))
		} else {
			b.logger = b.rawLogger
		}
	}
	return b
}

// Scrubber returns the live ports.SecretScrubber used by the broker.
func (b *Broker) Scrubber() ports.SecretScrubber {
	if b == nil {
		return nil
	}
	return b.scrubber
}

// ParseMaxOTPWindowSec parses HUGO_MFA_OTP_MAX_WINDOW_SEC strictly in [1, 120].
func ParseMaxOTPWindowSec(raw string) (int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return DefaultMaxOTPWindowSec, nil
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v <= 0 || v > DefaultMaxOTPWindowSec {
		return 0, fmt.Errorf("%w: %s must be an integer in 1..%d", ports.ErrInvalidInput, EnvMaxOTPWindowSec, DefaultMaxOTPWindowSec)
	}
	return v, nil
}

// NormalizeDomainStrict validates and normalizes a bare DNS hostname for MFA
// policy lookup and origin binding. It rejects schemes, userinfo, paths, queries,
// fragments, ports, wildcards, whitespace, control characters, and malformed labels.
func NormalizeDomainStrict(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	if strings.Contains(trimmed, "://") ||
		strings.ContainsAny(trimmed, "/\\?#@:* \t\r\n") {
		return "", fmt.Errorf("%w: invalid domain format", ports.ErrInvalidInput)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return "", fmt.Errorf("%w: domain contains control characters", ports.ErrInvalidInput)
		}
	}
	// Strip at most one trailing DNS root dot; reject double trailing dots.
	if strings.HasSuffix(trimmed, "..") || strings.HasPrefix(trimmed, ".") {
		return "", fmt.Errorf("%w: invalid domain dots", ports.ErrInvalidInput)
	}
	norm := strings.ToLower(strings.TrimSuffix(trimmed, "."))
	if norm == "" || len(norm) > 253 {
		return "", fmt.Errorf("%w: invalid domain length", ports.ErrInvalidInput)
	}
	labels := strings.Split(norm, ".")
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 {
			return "", fmt.Errorf("%w: invalid domain label length", ports.ErrInvalidInput)
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("%w: domain label cannot start or end with hyphen", ports.ErrInvalidInput)
		}
		for i := 0; i < len(label); i++ {
			c := label[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return "", fmt.Errorf("%w: invalid domain character", ports.ErrInvalidInput)
			}
		}
	}
	return norm, nil
}

// VerifyOriginBinding enforces strict fail-closed origin binding between an active
// page URL (or redirect chain) and the requested MFA domain:
//   - Only strict https:// origins are accepted for MFA credential/code binding
//     (HTTP downgrades, userinfo, non-HTTP schemes, and malformed URLs fail closed).
//   - Every hop in a redirect chain must share the exact same canonical effective
//     origin (scheme + host + effective port) — cross-origin redirects fail closed.
//   - The bound host must strictly equal normDomain or be a dot-boundary subdomain
//     of normDomain (lookalike domains like evil-github.com or github.com.evil.test
//     fail closed).
func VerifyOriginBinding(normDomain string, activeURL string, redirectChain []string) (string, error) {
	if normDomain == "" {
		return "", fmt.Errorf("%w: empty domain", ErrOriginMismatch)
	}
	checkHost := func(rawURL string) (string, error) {
		canon, err := vault.CanonicalOrigin(rawURL)
		if err != nil {
			return "", fmt.Errorf("%w: invalid active origin", ErrOriginMismatch)
		}
		u, err := url.Parse(canon)
		if err != nil || strings.ToLower(u.Scheme) != "https" {
			return "", fmt.Errorf("%w: https origin required for MFA binding", ErrOriginMismatch)
		}
		host := strings.ToLower(u.Hostname())
		if host != normDomain && !strings.HasSuffix(host, "."+normDomain) {
			return "", fmt.Errorf("%w: active origin host does not match MFA domain", ErrOriginMismatch)
		}
		return canon, nil
	}

	if len(redirectChain) > 0 {
		if err := vault.VerifyOriginChain(redirectChain, nil); err != nil {
			return "", fmt.Errorf("%w: %v", ErrOriginMismatch, err)
		}
		firstCanon, err := checkHost(redirectChain[0])
		if err != nil {
			return "", err
		}
		for i := 1; i < len(redirectChain); i++ {
			if _, err := checkHost(redirectChain[i]); err != nil {
				return "", err
			}
		}
		if strings.TrimSpace(activeURL) != "" {
			if err := vault.VerifyRedirect(redirectChain[0], activeURL, nil); err != nil {
				return "", fmt.Errorf("%w: %v", ErrOriginMismatch, err)
			}
			if _, err := checkHost(activeURL); err != nil {
				return "", err
			}
		}
		return firstCanon, nil
	}

	if strings.TrimSpace(activeURL) != "" {
		return checkHost(activeURL)
	}
	// No caller-supplied active URL: construct the strict default HTTPS origin for normDomain.
	return "https://" + normDomain + ":443", nil
}

// resolveActiveOrigin inspects ctx for WithOrigin / WithOriginChain and enforces
// fail-closed binding against normDomain. Returns the URL string suitable for
// Vault site_patterns matching and the sanitized origin for audit logs.
func resolveActiveOrigin(ctx context.Context, normDomain string) (matchURL string, canonicalOrigin string, safeAuditOrigin string, err error) {
	chain, hasChain := originChainFromContext(ctx)
	activeURL, hasOrigin := originFromContext(ctx)

	if hasChain && len(chain) == 0 {
		return "", "", "", fmt.Errorf("%w: empty redirect chain", ErrOriginMismatch)
	}
	if hasOrigin && strings.TrimSpace(activeURL) == "" {
		return "", "", "", fmt.Errorf("%w: empty active origin", ErrOriginMismatch)
	}

	canon, bindErr := VerifyOriginBinding(normDomain, activeURL, chain)
	if bindErr != nil {
		return "", "", "", bindErr
	}

	switch {
	case hasOrigin:
		matchURL = activeURL
	case hasChain:
		matchURL = chain[len(chain)-1]
	default:
		matchURL = "https://" + normDomain + "/"
	}
	return matchURL, canon, vault.SanitizeOriginForAudit(matchURL), nil
}

// ResolvePolicy loads and clamps the effective SitePolicy for (account, botID, domain).
func (b *Broker) ResolvePolicy(ctx context.Context, botID, domain string) (SitePolicy, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return SitePolicy{}, err
	}
	norm, err := NormalizeDomainStrict(domain)
	if err != nil {
		return SitePolicy{}, err
	}
	return b.lookupPolicy(ctx, acct, b.effectiveBotID(botID), norm)
}

// EvaluateStrategy resolves the 4-layer MFA strategy and returns full policy
// affinity and Live Takeover metadata alongside prodcap.MFAStrategyDecision.
func (b *Broker) EvaluateStrategy(ctx context.Context, req prodcap.MFAStrategyRequest) (StrategyEvaluation, error) {
	ctx, span := b.startSpan(ctx, "mfa.resolve_strategy")
	defer span.End()

	acct, err := requireMatchingAccount(ctx, req.AccountID)
	if err != nil {
		b.finishSpan(span, err)
		return StrategyEvaluation{}, err
	}
	norm, err := NormalizeDomainStrict(req.Domain)
	if err != nil {
		b.finishSpan(span, err)
		return StrategyEvaluation{}, err
	}
	if _, _, _, originErr := resolveActiveOrigin(ctx, norm); originErr != nil {
		b.finishSpan(span, originErr)
		return StrategyEvaluation{}, originErr
	}

	botID := b.effectiveBotID(req.BotID)
	pol, err := b.lookupPolicy(ctx, acct, botID, norm)
	if err != nil {
		b.finishSpan(span, err)
		return StrategyEvaluation{}, err
	}

	used := b.attemptsUsed(acct, norm)
	rem := pol.MaxAttempts - used
	if rem < 0 {
		rem = 0
	}

	strategy := prodcap.MFAStrategyHITLQuickEntry
	requiresTakeover := false
	switch {
	case rem == 0:
		strategy = prodcap.MFAStrategyHITLQuickEntry
		requiresTakeover = true
	case pol.PreferLocalHostProfile && req.HasLocalHostProfile:
		strategy = prodcap.MFAStrategyTrustedHostProfile
	case pol.VaultTOTPSecretID != "":
		strategy = prodcap.MFAStrategyVaultTOTP
	case (pol.AllowMailOTPMatch || pol.AllowSMSOTPMatch) && len(pol.OTPSenderAllowlist) > 0:
		strategy = prodcap.MFAStrategyScopedOTPMatch
	}

	dec := prodcap.MFAStrategyDecision{
		Strategy:          strategy,
		Domain:            norm,
		VaultTOTPSecretID: pol.VaultTOTPSecretID,
		AllowMailOTP:      pol.AllowMailOTPMatch,
		AllowSMSOTP:       pol.AllowSMSOTPMatch,
		SenderAllowlist:   slices.Clone(pol.OTPSenderAllowlist),
		OTPWindowSec:      pol.OTPWindowSec,
		MaxAttempts:       pol.MaxAttempts,
		AttemptsRemaining: rem,
	}

	eval := StrategyEvaluation{
		Decision:               dec,
		PreferLocalHostProfile: pol.PreferLocalHostProfile,
		ProtectedAuthProfile:   pol.PreferLocalHostProfile,
		HighFrictionSite:       IsHighFrictionLocalProfileDomain(norm),
		RequiresLiveTakeover:   requiresTakeover,
	}

	b.emitEvent(ctx, MFAEvent{
		Type:                 EventMFAChallengeDetected,
		AccountID:            acct,
		BotID:                botID,
		RunID:                runIDFromContext(ctx),
		Domain:               norm,
		Strategy:             strategy,
		Outcome:              "resolved",
		AttemptsRemaining:    rem,
		LiveTakeoverRequired: requiresTakeover,
		OccurredAt:           b.now(),
	})
	b.logEvent(ctx, acct, botID, runIDFromContext(ctx), norm, strategy, "ok")
	return eval, nil
}

// ResolveStrategy satisfies prodcap.MFABroker by resolving the 4-layer MFA
// strategy in strict order:
//  1. Trusted local host profile (`prefer_local_host_profile && HasLocalHostProfile`)
//  2. Vault RFC 6238 TOTP (`vault_totp_secret_id != ""`)
//  3. Opt-in scoped deterministic Mail/SMS OTP (`(allow_mail || allow_sms) && allowlist != empty`)
//  4. Instant HITL Quick-Entry / Live Browser Takeover (also forced when attempts exhausted)
func (b *Broker) ResolveStrategy(ctx context.Context, req prodcap.MFAStrategyRequest) (prodcap.MFAStrategyDecision, error) {
	eval, err := b.EvaluateStrategy(ctx, req)
	if err != nil {
		return prodcap.MFAStrategyDecision{}, err
	}
	return eval.Decision, nil
}

// AttemptsUsed returns the current anti-lockout attempt count for (account, domain).
func (b *Broker) AttemptsUsed(ctx context.Context, domain string) (int, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	norm, err := NormalizeDomainStrict(domain)
	if err != nil {
		return 0, err
	}
	return b.attemptsUsed(acct, norm), nil
}

// ResetAttempts clears the anti-lockout attempt counter for (account, domain),
// typically called after a human completes sign-in or Live Browser Takeover.
func (b *Broker) ResetAttempts(ctx context.Context, domain string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	norm, err := NormalizeDomainStrict(domain)
	if err != nil {
		return err
	}
	b.mu.Lock()
	delete(b.attempts, attemptKey(acct, norm))
	b.mu.Unlock()
	return nil
}

func (b *Broker) lookupPolicy(ctx context.Context, acct, botID, normDomain string) (SitePolicy, error) {
	def := SitePolicy{
		AccountID:              acct,
		BotID:                  botID,
		Domain:                 normDomain,
		PreferLocalHostProfile: true,
		OTPWindowSec:           b.maxOTPWindowSec,
		MaxAttempts:            HardMaxAttempts,
	}
	if b.policyRepo == nil {
		return def, nil
	}
	row, err := b.policyRepo.LookupByDomain(ctx, botID, normDomain)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return def, nil
		}
		return SitePolicy{}, err
	}
	// Defense-in-depth tenant assertion even if a custom repo fake forgot to filter.
	if row.AccountID != "" && row.AccountID != acct {
		return SitePolicy{}, ports.ErrNotFound
	}

	var allowlist []string
	if len(row.OTPSenderAllowlist) > 0 {
		if unmarshalErr := json.Unmarshal([]byte(row.OTPSenderAllowlist), &allowlist); unmarshalErr != nil {
			return SitePolicy{}, fmt.Errorf("%w: invalid otp_sender_allowlist json", ports.ErrInvalidInput)
		}
	}

	windowSec := row.OTPWindowSec
	if windowSec <= 0 || windowSec > b.maxOTPWindowSec {
		windowSec = b.maxOTPWindowSec
	}
	maxAttempts := row.MaxAttempts
	if maxAttempts <= 0 || maxAttempts > HardMaxAttempts {
		maxAttempts = HardMaxAttempts
	}

	secretID := ""
	if row.VaultTOTPSecretID != nil {
		secretID = strings.TrimSpace(*row.VaultTOTPSecretID)
	}
	rowBotID := botID
	if row.BotID != nil && strings.TrimSpace(*row.BotID) != "" {
		rowBotID = strings.TrimSpace(*row.BotID)
	}

	return SitePolicy{
		AccountID:              acct,
		BotID:                  rowBotID,
		Domain:                 normDomain,
		PreferLocalHostProfile: row.PreferLocalHostProfile,
		VaultTOTPSecretID:      secretID,
		AllowMailOTPMatch:      row.AllowMailOTPMatch,
		AllowSMSOTPMatch:       row.AllowSMSOTPMatch,
		OTPSenderAllowlist:     allowlist,
		OTPWindowSec:           windowSec,
		MaxAttempts:            maxAttempts,
		FromExplicitPolicy:     true,
	}, nil
}

func (b *Broker) effectiveBotID(botID string) string {
	trimmed := strings.TrimSpace(botID)
	if trimmed != "" {
		return trimmed
	}
	return b.defaultBotID
}

func (b *Broker) attemptsUsed(acct, normDomain string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.attempts[attemptKey(acct, normDomain)]
}

// reserveAttempt atomically checks the anti-lockout cap and reserves one attempt slot.
func (b *Broker) reserveAttempt(acct, normDomain string, maxAttempts int) (attempt int, remaining int, capped bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := attemptKey(acct, normDomain)
	used := b.attempts[key]
	if used >= maxAttempts {
		return used, 0, true
	}
	used++
	b.attempts[key] = used
	rem := maxAttempts - used
	if rem < 0 {
		rem = 0
	}
	return used, rem, false
}

// releaseAttempt rolls back a reserved attempt slot if pre-dispatch audit fails.
func (b *Broker) releaseAttempt(acct, normDomain string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := attemptKey(acct, normDomain)
	if b.attempts[key] > 1 {
		b.attempts[key]--
	} else {
		delete(b.attempts, key)
	}
}

func attemptKey(acct, normDomain string) string {
	return acct + "|" + normDomain
}

func requireMatchingAccount(ctx context.Context, reqAccountID string) (string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if trimmed := strings.TrimSpace(reqAccountID); trimmed != "" && trimmed != acct {
		return "", ports.ErrNotFound
	}
	return acct, nil
}

func (b *Broker) registerSecretCode(label, secret string) {
	if b == nil || b.scrubber == nil || secret == "" {
		return
	}
	if named, ok := b.scrubber.(vault.NamedSecretScrubber); ok {
		named.RegisterNamed(label, secret)
		return
	}
	b.scrubber.Register(secret)
}

func (b *Broker) recordAudit(ctx context.Context, rec AuditRecord) error {
	if b == nil || b.audit == nil {
		return fmt.Errorf("%w: audit sink is not configured", ErrAuditFailed)
	}
	if rec.Timestamp.IsZero() {
		rec.Timestamp = b.now()
	}
	if err := b.audit.Record(ctx, rec); err != nil {
		return fmt.Errorf("%w: %v", ErrAuditFailed, err)
	}
	return nil
}

func (b *Broker) emitEvent(ctx context.Context, ev MFAEvent) {
	if b == nil {
		return
	}
	if ev.OccurredAt.IsZero() {
		ev.OccurredAt = b.now()
	}
	if b.eventSink != nil {
		b.eventSink(ctx, ev)
	}
	if b.bus != nil {
		raw, err := json.Marshal(ev)
		if err != nil {
			return
		}
		// Defense-in-depth scrub before placing payload on ports.Bus.
		if sc, ok := b.scrubber.(*vault.Scrubber); ok {
			raw = sc.ScrubJSON(raw)
		} else if b.scrubber != nil {
			raw = b.scrubber.ScrubBytes(raw)
		}
		_ = b.bus.Publish(ctx, EventTopic(ev.AccountID), raw)
	}
}

func (b *Broker) now() time.Time {
	if b != nil && b.clock != nil {
		return b.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (b *Broker) startSpan(ctx context.Context, name string) (context.Context, trace.Span) {
	if b == nil || b.tracer == nil {
		return ctx, trace.SpanFromContext(ctx)
	}
	return b.tracer.Start(ctx, name, trace.WithAttributes(
		attribute.String("service", ServiceName),
	))
}

func (b *Broker) finishSpan(span trace.Span, err error) {
	if span == nil || err == nil {
		return
	}
	span.SetStatus(codes.Error, "mfa_error")
}

// logEvent emits the canonical `cap.cap_mfa_broker` structured log record carrying
// ONLY non-secret correlation fields (never codes, seeds, message bodies, or emails).
func (b *Broker) logEvent(ctx context.Context, accountID, botID, runID, domain string, strategy prodcap.MFAStrategy, outcome string) {
	if b == nil || b.logger == nil {
		return
	}
	b.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("service", ServiceName),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("domain", domain),
		slog.String("strategy", string(strategy)),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

func (b *Broker) buildPolicyRequest(ctx context.Context, accountID, botID, toolName, normDomain, safeOrigin string) ports.PolicyRequest {
	pc, _ := policyContextFromContext(ctx)
	kind := pc.Kind
	if kind == "" {
		kind = ports.ActionKindCredentialChange
	}
	target := safeOrigin
	if target == "" {
		target = "https://" + normDomain + "/"
	}
	// Never attach codes, seeds, message bodies, or secret-named keys to PolicyRequest.
	return ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          botID,
		ConversationID: pc.ConversationID,
		RunID:          firstNonEmpty(pc.RunID, runIDFromContext(ctx)),
		Origin:         pc.Origin,
		Mode:           pc.Mode,
		Tainted:        pc.Tainted,
		Call: ports.ToolCall{
			Name: toolName,
		},
		Kind:   kind,
		Site:   normDomain,
		Target: target,
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func zeroBytes(buf []byte) {
	for i := range buf {
		buf[i] = 0
	}
}

// WireCloud registers the 4-layer MFABroker onto hugo-cloud's App container when
// `mfa_site_policies`, `credential_vault`, an AuditSink, and `a.Policy` are wired.
// If mandatory security dependencies are missing, WireCloud logs a structured
// warning and skips registration (fail closed).
func WireCloud(a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}

	rawPolicyRepo, ok := a.Repos.Lookup(prodcapstore.RepoNameMFASitePolicies)
	if !ok {
		return
	}
	policyRepo, ok := rawPolicyRepo.(PolicyRepository)
	if !ok || policyRepo == nil {
		return
	}

	rawVault, ok := a.Repos.Lookup(vault.CloudRepoKeyCredentialVault)
	if !ok {
		return
	}
	credVault, ok := rawVault.(ports.CredentialVault)
	if !ok || credVault == nil {
		return
	}

	auditSink := lookupCloudAuditSink(a)
	if auditSink == nil || a.Policy == nil {
		if a.Logger != nil {
			a.Logger.Warn(
				LogEvent,
				slog.String("service", ServiceName),
				slog.String("account_id", ""),
				slog.String("bot_id", ""),
				slog.String("run_id", ""),
				slog.String("outcome", "wire_skipped_missing_audit_or_policy"),
				slog.String("version", buildinfo.FullVersion()),
				slog.String("commit", buildinfo.ShortHash()),
			)
		}
		return
	}

	maxWindow, err := ParseMaxOTPWindowSec(os.Getenv(EnvMaxOTPWindowSec))
	if err != nil {
		maxWindow = DefaultMaxOTPWindowSec
	}

	opts := []BrokerOption{
		WithPolicyRepo(policyRepo),
		WithVault(credVault),
		WithPolicy(a.Policy),
		WithAuditSink(auditSink),
		WithBus(a.Bus),
		WithClock(a.Clock),
		WithLogger(a.Logger),
		WithMaxOTPWindowSec(maxWindow),
		WithRequireRegisteredChallenge(true),
	}
	if rawScrubber, ok := a.Repos.Lookup(vault.CloudRepoKeySecretScrubber); ok {
		if sc, ok := rawScrubber.(ports.SecretScrubber); ok && sc != nil {
			opts = append(opts, WithScrubber(sc))
		}
	}
	if a.Telemetry != nil && a.Telemetry.TracerProvider != nil {
		opts = append(opts, WithTracer(a.Telemetry.TracerProvider.Tracer("github.com/hugo-ai/hugo/internal/mfa")))
	}

	a.Repos.Register(CloudRepoKeyMFABroker, NewBroker(opts...))
}

func lookupCloudAuditSink(a *app.App) AuditSink {
	if a == nil || a.Repos == nil {
		return nil
	}
	for _, key := range []string{CloudRepoKeyAuditSink, "policy.audit_recorder", "approvals.audit_chain"} {
		raw, ok := a.Repos.Lookup(key)
		if !ok || raw == nil {
			continue
		}
		switch v := raw.(type) {
		case AuditSink:
			return v
		case *audit.Recorder:
			if v != nil {
				return NewPolicyAuditSink(v)
			}
		case audit.Chain:
			var recOpts []audit.Option
			if a.Clock != nil {
				recOpts = append(recOpts, audit.WithClock(a.Clock))
			}
			if a.Logger != nil {
				recOpts = append(recOpts, audit.WithLogger(a.Logger))
			}
			return NewPolicyAuditSink(audit.New(v, recOpts...))
		}
	}
	return nil
}
