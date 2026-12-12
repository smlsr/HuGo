// Package signin implements HUGO's browser sign-in handoff lifecycle,
// daemon-side secret typing (`browser_type` with `{secret: name}`),
// domain-verified Login Vault autofill (`browser_use_credential`, CR-003),
// managed cloud Live View KMS handoff and persistent remote context resume
// (CR-007), and 4-layer MFA broker integration with 3-attempt Live Browser
// Takeover escalation (CR-009).
//
// Security invariants enforced fail-closed across every operation:
//   - Policy (`ports.Policy.Decide`) and pre-dispatch hash-chained audit rows
//     (`AuditRecorder` / `*approvals.AuditChain` / `*audit.Recorder`) MUST
//     succeed BEFORE any side effect, secret read, credential decryption, or
//     browser typing occurs (DOMAIN-FLOWS.md F2).
//   - Active browser page origin, scheme, redirect chain, and non-overridable
//     blocked sites are verified fail-closed BEFORE reading or decrypting any
//     secret or credential (D-044).
//   - Plaintext secrets, TOTP/OTP digits, and signed provider `live_view_url`
//     tokens NEVER enter model tool results, transcripts, snapshots, broadcast
//     events, audit rows, or structured `brw.brw_signin` logs.
//   - Human-only sign-in takeover, finish, cancel, and MFA quick-entry calls
//     reject untrusted or tainted sources (page/email/file/MCP/bot/tool).
package signin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/agent/park"
	"github.com/hugo-ai/hugo/internal/browser/live"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/mfa"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	"github.com/hugo-ai/hugo/internal/store/computers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/vault"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// LogEvent is the canonical structured log message for BRW-SIGNIN.
	LogEvent = "brw.brw_signin"

	// ServiceName identifies the browser sign-in component in telemetry.
	ServiceName = "hugo-browser-signin"

	// ToolRequestSignIn is the agent tool name for interactive sign-in handoff.
	ToolRequestSignIn = "request_sign_in"

	// ToolBrowserType is the agent tool name for typing text or a symbolic secret reference.
	ToolBrowserType = "browser_type"

	// ToolBrowserUseCredential is the CR-003 agent tool name for domain-verified vault autofill.
	ToolBrowserUseCredential = "browser_use_credential"

	// Sign-in request lifecycle statuses (open -> taken_over -> finished | cancelled).
	StatusOpen      = "open"
	StatusTakenOver = "taken_over"
	StatusFinished  = "finished"
	StatusCancelled = "cancelled"

	// EventTopicSigninRequested is the AsyncAPI topic for signin.requested.
	EventTopicSigninRequested = string(gen.EventTypeSigninRequested)
	// EventTopicSigninFinished is the AsyncAPI topic for signin.finished.
	EventTopicSigninFinished = string(gen.EventTypeSigninFinished)
	// EventTopicCredentialUsed is the AsyncAPI topic for credential.used.
	EventTopicCredentialUsed = string(gen.EventTypeCredentialUsed)

	// ResultFinished is returned to a resumed run when the human finishes sign-in.
	ResultFinished = "finished"
	// ResultCancelled is returned to a resumed run when the human cancels sign-in.
	ResultCancelled = "cancelled"

	// UnknownSecretCode is the canonical machine-readable error code returned
	// when browser_type references a secret name that does not exist (AC-2).
	UnknownSecretCode = "unknown_secret"

	// MaxReasonBytes bounds plain-language sign-in reasons stored on requests.
	MaxReasonBytes = 1024

	// DefaultSignInTTL bounds how long an unanswered sign-in request remains valid.
	DefaultSignInTTL = 30 * time.Minute

	defaultDeviceID  = "hugod"
	tracerScopeName  = "github.com/hugo-ai/hugo/internal/browser/signin"
	liveViewPurpose  = "sign_in_live_view:"
	defaultBotPrefix = "bot:"
)

// Sentinel errors returned by the signin package.
var (
	// ErrPolicyDenied indicates ports.Policy denied the action or no policy engine
	// was configured (fail-closed F2 invariant).
	ErrPolicyDenied = errors.New("browser signin: policy denied action")

	// ErrApprovalRequired indicates ports.Policy returned PolicyOutcomeAsk.
	ErrApprovalRequired = errors.New("browser signin: human approval required")

	// ErrAuditUnavailable indicates pre-dispatch audit recording failed or was not
	// configured (fail-closed F2 invariant).
	ErrAuditUnavailable = fmt.Errorf("%w: browser signin audit unavailable", audit.ErrAuditUnavailable)

	// ErrUntrustedActor indicates an untrusted or non-human source attempted to
	// take over, finish, cancel, or answer a sign-in / MFA handoff (F2).
	ErrUntrustedActor = errors.New("browser signin: untrusted or non-human actor refused")

	// ErrRequestAlreadyResolved indicates the sign-in request has already reached
	// a terminal state (finished or cancelled) or is concurrently resolving.
	ErrRequestAlreadyResolved = fmt.Errorf("%w: sign-in request already resolved", ports.ErrConflict)

	// ErrRequestExpired indicates the sign-in request expired before completion.
	ErrRequestExpired = fmt.Errorf("%w: sign-in request expired", ports.ErrConflict)

	// ErrLiveViewEncryptionRequired indicates a provider Live View URL could not be
	// KMS-envelope-encrypted before persistence (fail-closed CR-007 invariant).
	ErrLiveViewEncryptionRequired = fmt.Errorf("%w: kms envelope cipher required for live_view_url_enc", ports.ErrInvalidInput)

	// ErrOriginNotAllowed indicates the active page origin, scheme, or redirect
	// chain failed fail-closed verification against site_patterns / origin rules.
	ErrOriginNotAllowed = fmt.Errorf("%w: browser origin not allowed", ports.ErrOriginNotAllowed)

	// ErrSiteBlocked indicates the active page is a non-overridable blocked site.
	ErrSiteBlocked = fmt.Errorf("%w: browser site blocked", ports.ErrSiteBlocked)

	// ErrUnknownSecret indicates browser_type requested a secret name that does not exist (AC-2).
	ErrUnknownSecret = fmt.Errorf("%s: %w", UnknownSecretCode, ports.ErrNotFound)

	// ErrSecretResolverUnavailable indicates no keychain or vault resolver was configured.
	ErrSecretResolverUnavailable = fmt.Errorf("%w: secret resolver unavailable", ports.ErrProviderUnavailable)
)

// UnknownSecretError is the structured error returned when browser_type is called
// with a secret name that does not exist (AC-2). It wraps ErrUnknownSecret and
// ports.ErrNotFound and never includes secret values.
type UnknownSecretError struct {
	Code       string
	SecretName string
}

func (e *UnknownSecretError) Error() string {
	if e == nil {
		return UnknownSecretCode
	}
	if strings.TrimSpace(e.SecretName) == "" {
		return UnknownSecretCode
	}
	return fmt.Sprintf("%s: %s", UnknownSecretCode, e.SecretName)
}

func (e *UnknownSecretError) Unwrap() error { return ErrUnknownSecret }

// ApprovalRequiredError wraps ErrApprovalRequired with non-secret policy details.
type ApprovalRequiredError struct {
	Action string
	Kind   ports.ActionKind
	Reason string
	RuleID string
}

func (e *ApprovalRequiredError) Error() string {
	if e == nil {
		return ErrApprovalRequired.Error()
	}
	if strings.TrimSpace(e.Reason) != "" {
		return fmt.Sprintf("%s: %s", ErrApprovalRequired.Error(), telemetry.ScrubString(e.Reason, false))
	}
	return ErrApprovalRequired.Error()
}

func (e *ApprovalRequiredError) Unwrap() error { return ErrApprovalRequired }

// AuditEntry describes one secret-free pre-dispatch audit record written BEFORE
// any browser sign-in, secret typing, or credential autofill side effect.
type AuditEntry struct {
	AccountID      string
	BotID          string
	RunID          string
	Actor          string
	Action         string
	Kind           ports.ActionKind
	Target         string
	RuleID         string
	Outcome        string
	BrowserBackend string
	BrowserTier    string
	RoutingMode    string
	At             time.Time
}

// AuditRecorder durably records a pre-dispatch audit row BEFORE any side effect.
// Any non-nil error fails closed and aborts the operation.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) (auditID string, err error)
}

// AuditChainAdapter adapts HUGO's transactional hash-chained *approvals.AuditChain
// directly to AuditRecorder.
type AuditChainAdapter struct {
	chain *approvals.AuditChain
	clock ports.Clock
}

// NewAuditChainAdapter wraps chain as a fail-closed AuditRecorder.
func NewAuditChainAdapter(chain *approvals.AuditChain, clk ports.Clock) *AuditChainAdapter {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &AuditChainAdapter{chain: chain, clock: clk}
}

// Record appends a tamper-evident hash-chained row into `audit_events`.
func (a *AuditChainAdapter) Record(ctx context.Context, entry AuditEntry) (string, error) {
	if a == nil || a.chain == nil {
		return "", fmt.Errorf("%w: audit chain is not configured", ErrAuditUnavailable)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if entry.AccountID != "" && entry.AccountID != acct {
		return "", ports.ErrNotFound
	}
	at := entry.At.UTC()
	if at.IsZero() {
		at = a.clock.Now().UTC()
	}
	actor := strings.TrimSpace(entry.Actor)
	if actor == "" && entry.BotID != "" {
		actor = defaultBotPrefix + entry.BotID
	}
	if actor == "" {
		actor = "system:browser-signin"
	}
	target := formatAuditTarget(entry)
	ev := approvals.AuditEvent{
		AccountID: acct,
		At:        at,
		Actor:     actor,
		Action:    strings.TrimSpace(entry.Action),
		Outcome:   strings.TrimSpace(entry.Outcome),
	}
	if b := strings.TrimSpace(entry.BotID); b != "" {
		ev.BotID = &b
	}
	if r := strings.TrimSpace(entry.RunID); r != "" {
		ev.RunID = &r
	}
	if k := strings.TrimSpace(string(entry.Kind)); k != "" {
		ev.Kind = &k
	}
	if target != "" {
		ev.Target = &target
	}
	if rid := strings.TrimSpace(entry.RuleID); rid != "" {
		ev.RuleID = &rid
	}
	written, err := a.chain.Append(ctx, ev)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrAuditUnavailable, err)
	}
	return written.ID, nil
}

// PolicyAuditAdapter adapts *audit.Recorder to AuditRecorder.
type PolicyAuditAdapter struct {
	recorder *audit.Recorder
}

// NewPolicyAuditAdapter wraps rec as a fail-closed AuditRecorder.
func NewPolicyAuditAdapter(rec *audit.Recorder) *PolicyAuditAdapter {
	return &PolicyAuditAdapter{recorder: rec}
}

// Record appends a hash-chained audit row through *audit.Recorder.
func (a *PolicyAuditAdapter) Record(ctx context.Context, entry AuditEntry) (string, error) {
	if a == nil || a.recorder == nil {
		return "", fmt.Errorf("%w: policy audit recorder is not configured", ErrAuditUnavailable)
	}
	actor := strings.TrimSpace(entry.Actor)
	if actor == "" && entry.BotID != "" {
		actor = defaultBotPrefix + entry.BotID
	}
	rec, err := a.recorder.Record(ctx, audit.Entry{
		AccountID: entry.AccountID,
		At:        entry.At,
		Actor:     actor,
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Tool:      entry.Action,
		Kind:      entry.Kind,
		Target:    formatAuditTarget(entry),
		RuleID:    entry.RuleID,
		Outcome:   entry.Outcome,
	})
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrAuditUnavailable, err)
	}
	return rec.ID, nil
}

// MemoryAuditRecorder is a thread-safe in-memory AuditRecorder for tests and
// local wiring when no SQL audit chain is attached.
type MemoryAuditRecorder struct {
	mu      sync.Mutex
	entries []AuditEntry
	failErr error
}

// NewMemoryAuditRecorder returns an empty MemoryAuditRecorder.
func NewMemoryAuditRecorder() *MemoryAuditRecorder {
	return &MemoryAuditRecorder{}
}

// SetError configures an error to return on subsequent Record calls (fail-closed testing).
func (m *MemoryAuditRecorder) SetError(err error) {
	m.mu.Lock()
	m.failErr = err
	m.mu.Unlock()
}

// Record stores entry or fails with the configured error.
func (m *MemoryAuditRecorder) Record(_ context.Context, entry AuditEntry) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.failErr != nil {
		return "", m.failErr
	}
	id := computers.NewULID()
	m.entries = append(m.entries, entry)
	return id, nil
}

// Entries returns a defensive copy of all recorded audit entries.
func (m *MemoryAuditRecorder) Entries() []AuditEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditEntry, len(m.entries))
	copy(out, m.entries)
	return out
}

func formatAuditTarget(entry AuditEntry) string {
	target := strings.TrimSpace(entry.Target)
	if entry.BrowserBackend != "" {
		meta := fmt.Sprintf("backend=%s tier=%s mode=%s", entry.BrowserBackend, entry.BrowserTier, entry.RoutingMode)
		if target == "" {
			return meta
		}
		return target + " " + meta
	}
	return target
}

// SignInStore persists sign_in_requests rows. *computers.SignInRequestRepository satisfies this interface.
type SignInStore interface {
	Get(ctx context.Context, id string) (computers.SignInRequest, error)
	List(ctx context.Context, opts ports.ListOpts) (ports.Page[computers.SignInRequest], error)
	Put(ctx context.Context, item computers.SignInRequest) error
	UpdateStatus(ctx context.Context, id, status string) error
}

// LiveViewStore persists KMS-envelope-encrypted Live View handoff columns on
// sign_in_requests. *browserbackends.SignInLiveViewRepo satisfies this interface.
type LiveViewStore interface {
	SetLiveViewHandoff(ctx context.Context, signInID string, handoff ports.LiveViewHandoff) error
	GetLiveViewHandoff(ctx context.Context, signInID string, decryptURL bool) (ports.LiveViewHandoff, error)
}

// SessionContextStore persists and resolves browser_sessions rows including
// remote_context_id for CR-007 session continuity. *browserbackends.BrowserSessionRepo
// satisfies this interface.
type SessionContextStore interface {
	Put(ctx context.Context, item browserbackends.BrowserSessionRecord) error
	FindLatestContext(ctx context.Context, botID, siteOrigin string) (browserbackends.BrowserSessionRecord, error)
}

// Resumer resumes a parked run once the person finishes or cancels sign-in.
// *park.Manager satisfies this interface.
type Resumer interface {
	Resume(ctx context.Context, req park.ResumeRequest) (*park.Result, error)
}

// SessionResumer optionally reopens or reattaches a persistent remote browser
// session using the saved RemoteContextID when Finish completes (CR-007).
type SessionResumer func(ctx context.Context, req ResumeSessionRequest) (ports.BrowserSession, error)

// ResumeSessionRequest provides all context needed to reopen a persistent remote
// cloud browser session reusing RemoteContextID after human Live View sign-in.
type ResumeSessionRequest struct {
	AccountID       string
	BotID           string
	RunID           string
	Site            string
	SiteOrigin      string
	BackendKind     ports.BrowserBackendKind
	BackendID       string
	RemoteSessionID string
	RemoteContextID string
}

// SignInEvent carries structured non-secret event metadata emitted alongside
// AsyncAPI EventEnvelopes (including CR-007 additive fields handoff_mode,
// backend_kind, live_view_available — NEVER carrying live_view_url).
type SignInEvent struct {
	Envelope          gen.EventEnvelope         `json:"envelope"`
	Event             gen.HugoEvent             `json:"event"`
	HandoffMode       ports.LiveViewHandoffMode `json:"handoff_mode,omitempty"`
	BackendKind       ports.BrowserBackendKind  `json:"backend_kind,omitempty"`
	LiveViewAvailable bool                      `json:"live_view_available,omitempty"`
	RemoteContextID   string                    `json:"remote_context_id,omitempty"`
}

// EventSink receives every emitted sign-in and credential event for local tests
// or in-process event-log fan-out.
type EventSink func(ctx context.Context, ev SignInEvent)

// Target binds a browser sign-in or secret-typing call to the active browser
// session, tenant/bot/run identity, policy mode, and optional routing metadata.
type Target struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	CallID         string
	ComputerID     string
	BrowserID      string
	Origin         string // Run origin: chat | routine | tool | ...
	Mode           ports.PolicyMode
	Tainted        bool
	Actor          string
	CurrentURL     string
	ExpectedOrigin string
	RedirectChain  []string

	Session     ports.BrowserSession
	BackendKind ports.BrowserBackendKind
	BackendID   string
	Tier        ports.BrowserTier
	RoutingMode ports.BrowserRoutingMode

	Takeover       *live.TakeoverController
	BoxScreencast  string
	HostName       string
	RemoteContext  string
	HasLocalHost   bool
	SessionResumer SessionResumer
}

// TargetResolver resolves the active Target for a loop tool call.
type TargetResolver func(ctx context.Context, tc loop.ToolContext) (Target, error)

// SignInRequest represents a tenant-scoped browser sign-in handoff request.
// It NEVER exposes plaintext live_view_url or encrypted ciphertext bytes.
type SignInRequest struct {
	ID                string                    `json:"id"`
	AccountID         string                    `json:"account_id"`
	BotID             string                    `json:"bot_id"`
	ConversationID    string                    `json:"conversation_id,omitempty"`
	RunID             string                    `json:"run_id,omitempty"`
	CallID            string                    `json:"call_id,omitempty"`
	ComputerID        string                    `json:"computer_id,omitempty"`
	BrowserID         string                    `json:"browser_id,omitempty"`
	Site              string                    `json:"site"`
	SiteOrigin        string                    `json:"site_origin,omitempty"`
	Reason            string                    `json:"reason,omitempty"`
	Status            string                    `json:"status"`
	HandoffMode       ports.LiveViewHandoffMode `json:"handoff_mode"`
	BackendKind       ports.BrowserBackendKind  `json:"backend_kind"`
	BackendID         string                    `json:"backend_id,omitempty"`
	LiveViewAvailable bool                      `json:"live_view_available"`
	LiveViewExpiresAt time.Time                 `json:"live_view_expires_at,omitempty"`
	RemoteSessionID   string                    `json:"remote_session_id,omitempty"`
	RemoteContextID   string                    `json:"remote_context_id,omitempty"`
	MFAStrategy       prodcap.MFAStrategy       `json:"mfa_strategy,omitempty"`
	TakenOverBy       string                    `json:"taken_over_by,omitempty"`
	ResolvedBy        string                    `json:"resolved_by,omitempty"`
	CreatedAt         time.Time                 `json:"created_at"`
	UpdatedAt         time.Time                 `json:"updated_at"`
	ExpiresAt         time.Time                 `json:"expires_at,omitempty"`
}

// LogValue emits strictly non-secret metadata for structured slog logging.
func (r SignInRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", r.ID),
		slog.String("account_id", r.AccountID),
		slog.String("bot_id", r.BotID),
		slog.String("run_id", r.RunID),
		slog.String("site", r.Site),
		slog.String("status", r.Status),
		slog.String("handoff_mode", string(r.HandoffMode)),
		slog.String("backend_kind", string(r.BackendKind)),
		slog.Bool("live_view_available", r.LiveViewAvailable),
	)
}

// RequestSignInArgs defines the JSON arguments accepted by the `request_sign_in` tool.
type RequestSignInArgs struct {
	Site         string `json:"site"`
	Reason       string `json:"reason,omitempty"`
	ComputerID   string `json:"computer_id,omitempty"`
	HandoffMode  string `json:"handoff_mode,omitempty"`
	BackendKind  string `json:"backend_kind,omitempty"`
	ExpiresInSec int    `json:"expires_in_sec,omitempty"`
}

// RequestSignInInput configures a programmatic or tool-driven RequestSignIn call.
type RequestSignInInput struct {
	Target          Target
	Site            string
	Reason          string
	ComputerID      string
	HandoffMode     ports.LiveViewHandoffMode
	BackendKind     ports.BrowserBackendKind
	ExpiresIn       time.Duration
	MFAStrategy     prodcap.MFAStrategy
	InitialLiveView *ports.LiveViewHandoff
	IdempotencyKey  string
}

// RequestSignInResult returns the created SignInRequest and park WaitUserRequest.
type RequestSignInResult struct {
	Request         SignInRequest
	WaitRequest     park.WaitUserRequest
	RetrySuppressed bool
}

// TakeOverInput identifies an authenticated human taking over a sign-in request.
type TakeOverInput struct {
	RequestID      string
	Actor          string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// TakeOverResult returns the transitioned SignInRequest plus any Live View URL
// (decrypted strictly for this authenticated human TakeOver call) or screen lease.
type TakeOverResult struct {
	Request     SignInRequest
	LiveView    *ports.LiveViewHandoff
	Lease       *ports.ScreenLease
	LocalPrompt *live.LocalHostPrompt
}

// FinishInput identifies an authenticated human completing sign-in and handing control back.
type FinishInput struct {
	RequestID      string
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
	SessionResumer SessionResumer
}

// CancelInput identifies an authenticated human cancelling sign-in.
type CancelInput struct {
	RequestID      string
	AnsweredBy     string
	Origin         string
	Untrusted      bool
	IdempotencyKey string
}

// ResolutionResult summarizes a finished or cancelled sign-in request, its park
// answer, optional resumed run result, and CR-007 RemoteContextID continuity.
type ResolutionResult struct {
	Request         SignInRequest
	UserAnswer      park.UserAnswer
	Resume          *park.Result
	ResumedSession  ports.BrowserSession
	RemoteContextID string
}

// ManagerConfig configures a Manager.
type ManagerConfig struct {
	Policy              ports.Policy
	Audit               AuditRecorder
	Store               SignInStore
	LiveViewStore       LiveViewStore
	SessionContextStore SessionContextStore
	Cipher              browserbackends.EnvelopeCipher
	Resumer             Resumer
	SessionResumer      SessionResumer
	Takeover            *live.TakeoverController
	MFABroker           *mfa.Broker
	Scrubber            ports.SecretScrubber
	Bus                 ports.Bus
	EventSink           EventSink
	DeviceID            string
	DefaultComputerID   string
	DefaultHandoffMode  ports.LiveViewHandoffMode
	DefaultBackendKind  ports.BrowserBackendKind
	DefaultTTL          time.Duration
	Clock               ports.Clock
	Logger              *slog.Logger
	Telemetry           *telemetry.Providers
	Tracer              trace.Tracer
}

type signInKey struct {
	accountID string
	id        string
}

type cancelKey struct {
	accountID string
	runID     string
	site      string
}

type signInRecord struct {
	req              SignInRequest
	liveViewURLEnc   []byte
	session          ports.BrowserSession
	takeoverCtrl     *live.TakeoverController
	takeoverLease    *ports.ScreenLease
	boxScreencastURL string
	hostName         string
	sessionResumer   SessionResumer
	activeChallenge  string

	inFlight          bool
	createIdemKey     string
	takeoverIdemKey   string
	resolutionIdemKey string
	cachedAnswer      *park.UserAnswer
	cachedResume      *park.Result
	cachedResumedSess ports.BrowserSession
	cachedErr         error
}

// Manager owns the browser sign-in handoff lifecycle (`open`, `taken_over`,
// `finished`, `cancelled`), KMS-encrypted CR-007 Live View storage and
// remote_context_id continuity, fenced BRW-LIVE takeover coordination, and
// CR-009 4-layer MFA escalation.
type Manager struct {
	policy              ports.Policy
	audit               AuditRecorder
	store               SignInStore
	liveViewStore       LiveViewStore
	sessionContextStore SessionContextStore
	cipher              browserbackends.EnvelopeCipher
	resumer             Resumer
	sessionResumer      SessionResumer
	takeover            *live.TakeoverController
	mfaBroker           *mfa.Broker
	scrubber            ports.SecretScrubber
	bus                 ports.Bus
	eventSink           EventSink
	deviceID            string
	defaultComputerID   string
	defaultHandoffMode  ports.LiveViewHandoffMode
	defaultBackendKind  ports.BrowserBackendKind
	defaultTTL          time.Duration
	clock               ports.Clock
	logger              *slog.Logger
	tracer              trace.Tracer

	mu        sync.Mutex
	records   map[signInKey]*signInRecord
	cancelled map[cancelKey]bool
	seq       atomic.Int64
}

var requestSignInInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"backend_kind":{"description":"Optional browser backend kind (default box-chromedp).","type":"string"},"computer_id":{"description":"Optional computer ID hosting the browser session.","type":"string"},"expires_in_sec":{"description":"Optional sign-in expiration duration in seconds.","minimum":1,"type":"integer"},"handoff_mode":{"description":"Optional takeover handoff mode.","enum":["box_screencast","provider_live_view","local_host_window"],"type":"string"},"reason":{"description":"Plain-language explanation of why interactive sign-in is required.","type":"string"},"site":{"description":"Site hostname or origin requiring human sign-in.","type":"string"}},"required":["site"],"type":"object"}`)

// NewManager creates a Manager with scrubbed telemetry logging and safe defaults.
func NewManager(cfg ManagerConfig) *Manager {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	scrubber := cfg.Scrubber
	if scrubber == nil {
		scrubber = vault.NewScrubber()
	}
	deviceID := strings.TrimSpace(cfg.DeviceID)
	if deviceID == "" {
		deviceID = defaultDeviceID
	}
	defaultMode := cfg.DefaultHandoffMode
	if !defaultMode.Valid() {
		defaultMode = ports.LiveViewModeBoxScreencast
	}
	defaultBackend := cfg.DefaultBackendKind
	if !defaultBackend.Valid() {
		defaultBackend = ports.BrowserBackendBoxChromeDP
	}
	defaultTTL := cfg.DefaultTTL
	if defaultTTL <= 0 {
		defaultTTL = DefaultSignInTTL
	}

	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = telemetry.NewLogger(ServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	logger = wrapLoggerWithScrubber(logger, scrubber)

	tracer := cfg.Tracer
	if tracer == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(tracerScopeName)
		} else {
			tracer = otel.Tracer(tracerScopeName)
		}
	}

	return &Manager{
		policy:              cfg.Policy,
		audit:               cfg.Audit,
		store:               cfg.Store,
		liveViewStore:       cfg.LiveViewStore,
		sessionContextStore: cfg.SessionContextStore,
		cipher:              cfg.Cipher,
		resumer:             cfg.Resumer,
		sessionResumer:      cfg.SessionResumer,
		takeover:            cfg.Takeover,
		mfaBroker:           cfg.MFABroker,
		scrubber:            scrubber,
		bus:                 cfg.Bus,
		eventSink:           cfg.EventSink,
		deviceID:            deviceID,
		defaultComputerID:   strings.TrimSpace(cfg.DefaultComputerID),
		defaultHandoffMode:  defaultMode,
		defaultBackendKind:  defaultBackend,
		defaultTTL:          defaultTTL,
		clock:               clk,
		logger:              logger,
		tracer:              tracer,
		records:             make(map[signInKey]*signInRecord),
		cancelled:           make(map[cancelKey]bool),
	}
}

// RequestSignIn creates a sign-in handoff request, captures and KMS-encrypts
// any managed cloud provider Live View URL (`browserbase-mcp` / `kernel-mcp`),
// writes a pre-dispatch audit row, emits a secret-free `signin.requested` event,
// and returns the park.WaitUserRequest needed to park the run.
func (m *Manager) RequestSignIn(ctx context.Context, in RequestSignInInput) (RequestSignInResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "browser.signin.request",
		trace.WithAttributes(attribute.String("tool", ToolRequestSignIn)),
	)
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "cancelled")
		return RequestSignInResult{}, err
	}

	acct, err := resolveAccount(ctx, in.Target.AccountID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_account")
		return RequestSignInResult{}, err
	}
	ctx = ports.WithAccount(ctx, acct)

	site, siteOrigin, err := normalizeSiteAndOrigin(in.Site, in.Target.CurrentURL, in.Target.Session, ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "invalid_input")
		m.logOutcome(ctx, acct, in.Target.BotID, in.Target.RunID, "invalid_input",
			slog.String("op", ToolRequestSignIn))
		return RequestSignInResult{}, err
	}

	if in.Target.CurrentURL != "" && ports.IsSensitiveBrowserURL(in.Target.CurrentURL) {
		m.logOutcome(ctx, acct, in.Target.BotID, in.Target.RunID, "site_blocked",
			slog.String("op", ToolRequestSignIn))
		span.SetStatus(codes.Error, "site_blocked")
		return RequestSignInResult{}, ErrSiteBlocked
	}

	runID := strings.TrimSpace(in.Target.RunID)
	botID := strings.TrimSpace(in.Target.BotID)

	// Per-run cancellation guard: once a human cancels sign-in for a site in a run,
	// the bot cannot retry request_sign_in on its own during that run.
	ck := cancelKey{accountID: acct, runID: runID, site: canonicalHost(site)}
	m.mu.Lock()
	if runID != "" && m.cancelled[ck] {
		m.mu.Unlock()
		span.SetStatus(codes.Ok, "retry_suppressed")
		m.logOutcome(ctx, acct, botID, runID, "retry_suppressed",
			slog.String("op", ToolRequestSignIn),
			slog.String("site", site))
		return RequestSignInResult{RetrySuppressed: true}, nil
	}
	if idem := strings.TrimSpace(in.IdempotencyKey); idem != "" {
		for k, rec := range m.records {
			if k.accountID == acct && rec.createIdemKey == idem {
				reqCopy := rec.req
				m.mu.Unlock()
				span.SetStatus(codes.Ok, "idempotent_replay")
				return RequestSignInResult{
					Request:     reqCopy,
					WaitRequest: buildWaitUserRequest(reqCopy),
				}, nil
			}
		}
	}
	m.mu.Unlock()

	reasonRaw := strings.TrimSpace(in.Reason)
	if len(reasonRaw) > MaxReasonBytes {
		return RequestSignInResult{}, fmt.Errorf("%w: reason exceeds %d bytes", ports.ErrInvalidInput, MaxReasonBytes)
	}
	if reasonRaw == "" {
		reasonRaw = fmt.Sprintf("Sign in to %s", site)
	}
	reason := m.scrub(reasonRaw)

	backendKind := resolveBackendKind(in.BackendKind, in.Target)
	handoffMode, err := resolveHandoffMode(in.HandoffMode, backendKind, m.defaultHandoffMode)
	if err != nil {
		return RequestSignInResult{}, err
	}

	// Fail-closed policy + pre-dispatch audit BEFORE creating sign-in request or
	// minting a provider Live View session (F2).
	if err := m.authorizeAndAuditRequest(ctx, acct, in.Target, site, siteOrigin, backendKind, handoffMode); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "blocked")
		return RequestSignInResult{}, err
	}

	computerID := firstNonEmpty(strings.TrimSpace(in.ComputerID), strings.TrimSpace(in.Target.ComputerID), m.defaultComputerID)
	if computerID == "" {
		computerID = computers.NewULID()
	}

	now := m.now()
	ttl := in.ExpiresIn
	if ttl <= 0 {
		ttl = m.defaultTTL
	}
	expiresAt := now.Add(ttl).UTC()
	reqID := computers.NewULID()

	// Capture managed cloud Live View handoff when running on browserbase-mcp,
	// kernel-mcp, or custom-mcp-browser (CR-007).
	var (
		capturedLiveView ports.LiveViewHandoff
		hasLiveViewURL   bool
		remoteSessionID  string
		remoteContextID  = strings.TrimSpace(in.Target.RemoteContext)
	)
	if in.Target.Session != nil {
		if rs := strings.TrimSpace(in.Target.Session.RemoteSessionID()); rs != "" {
			remoteSessionID = rs
		}
		if rc := strings.TrimSpace(in.Target.Session.RemoteContextID()); rc != "" {
			remoteContextID = rc
		}
	}

	if in.InitialLiveView != nil {
		capturedLiveView = *in.InitialLiveView
		if capturedLiveView.Mode.Valid() {
			handoffMode = capturedLiveView.Mode
		}
		if capturedLiveView.BackendKind.Valid() {
			backendKind = capturedLiveView.BackendKind
		}
		if capturedLiveView.RemoteSessionID != "" {
			remoteSessionID = capturedLiveView.RemoteSessionID
		}
		if capturedLiveView.RemoteContextID != "" {
			remoteContextID = capturedLiveView.RemoteContextID
		}
		if strings.TrimSpace(capturedLiveView.URL) != "" {
			hasLiveViewURL = true
		}
	} else if (handoffMode == ports.LiveViewModeProviderLiveView || isManagedCloudBackend(backendKind)) && in.Target.Session != nil {
		lv, lvErr := in.Target.Session.LiveView(ctx)
		if lvErr != nil {
			span.RecordError(lvErr)
			span.SetStatus(codes.Error, "live_view_failed")
			m.logOutcome(ctx, acct, botID, runID, "live_view_failed",
				slog.String("op", ToolRequestSignIn),
				slog.String("backend_kind", string(backendKind)))
			return RequestSignInResult{}, fmt.Errorf("browser signin: capture live view: %w", m.scrubError(lvErr))
		}
		capturedLiveView = lv
		if lv.Mode.Valid() {
			handoffMode = lv.Mode
		}
		if lv.BackendKind.Valid() {
			backendKind = lv.BackendKind
		}
		if lv.RemoteSessionID != "" {
			remoteSessionID = lv.RemoteSessionID
		}
		if lv.RemoteContextID != "" {
			remoteContextID = lv.RemoteContextID
		}
		if strings.TrimSpace(lv.URL) != "" {
			hasLiveViewURL = true
		}
	}

	if hasLiveViewURL {
		// Validate signed URL before encrypting or storing; register URL and token
		// with the live SecretScrubber so it can NEVER appear in logs or broadcast events.
		if err := live.ValidateLiveViewHandoff(capturedLiveView, now); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "invalid_live_view")
			m.logOutcome(ctx, acct, botID, runID, "invalid_live_view",
				slog.String("op", ToolRequestSignIn),
				slog.String("backend_kind", string(backendKind)))
			return RequestSignInResult{}, err
		}
		m.registerLiveViewSecrets(capturedLiveView.URL)
		if capturedLiveView.Mode == "" {
			capturedLiveView.Mode = ports.LiveViewModeProviderLiveView
		}
		if capturedLiveView.BackendKind == "" {
			capturedLiveView.BackendKind = backendKind
		}
		handoffMode = capturedLiveView.Mode
	}

	// Build public SignInRequest metadata (strictly zero live_view_url).
	req := SignInRequest{
		ID:                reqID,
		AccountID:         acct,
		BotID:             botID,
		ConversationID:    strings.TrimSpace(in.Target.ConversationID),
		RunID:             runID,
		CallID:            strings.TrimSpace(in.Target.CallID),
		ComputerID:        computerID,
		BrowserID:         strings.TrimSpace(in.Target.BrowserID),
		Site:              site,
		SiteOrigin:        siteOrigin,
		Reason:            reason,
		Status:            StatusOpen,
		HandoffMode:       handoffMode,
		BackendKind:       backendKind,
		BackendID:         strings.TrimSpace(in.Target.BackendID),
		LiveViewAvailable: hasLiveViewURL,
		LiveViewExpiresAt: capturedLiveView.ExpiresAt.UTC(),
		RemoteSessionID:   remoteSessionID,
		RemoteContextID:   remoteContextID,
		MFAStrategy:       in.MFAStrategy,
		CreatedAt:         now,
		UpdatedAt:         now,
		ExpiresAt:         expiresAt,
	}

	// Encrypt live_view_url fail-closed BEFORE storing anywhere (CR-007).
	var encLiveView []byte
	if hasLiveViewURL {
		if m.liveViewStore == nil && m.cipher == nil {
			span.SetStatus(codes.Error, "cipher_missing")
			return RequestSignInResult{}, ErrLiveViewEncryptionRequired
		}
		if m.cipher != nil {
			ct, sealErr := m.cipher.Seal(ctx, acct, liveViewPurpose+reqID, []byte(capturedLiveView.URL))
			if sealErr != nil {
				span.RecordError(sealErr)
				span.SetStatus(codes.Error, "encrypt_failed")
				return RequestSignInResult{}, fmt.Errorf("browser signin: encrypt live view url: %w", m.scrubError(sealErr))
			}
			encLiveView = ct
		}
	}

	// Persist base sign_in_requests row when store is wired.
	if m.store != nil {
		reasonCopy := req.Reason
		storeBotID := botID
		if storeBotID == "" {
			storeBotID = computers.NewULID()
		}
		row := computers.SignInRequest{
			ID:         req.ID,
			AccountID:  acct,
			BotID:      storeBotID,
			ComputerID: req.ComputerID,
			Site:       req.Site,
			Reason:     &reasonCopy,
			Status:     req.Status,
			CreatedAt:  req.CreatedAt,
		}
		if err := m.store.Put(ctx, row); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "store_error")
			return RequestSignInResult{}, fmt.Errorf("browser signin: persist sign-in request: %w", m.scrubError(err))
		}
	}

	// Persist KMS-encrypted Live View columns on sign_in_requests when LiveViewStore is wired.
	if m.liveViewStore != nil {
		handoffToStore := ports.LiveViewHandoff{
			Mode:            req.HandoffMode,
			BackendKind:     req.BackendKind,
			URL:             capturedLiveView.URL,
			ExpiresAt:       capturedLiveView.ExpiresAt,
			RemoteSessionID: remoteSessionID,
			RemoteContextID: remoteContextID,
		}
		if err := m.liveViewStore.SetLiveViewHandoff(ctx, req.ID, handoffToStore); err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "live_view_store_error")
			return RequestSignInResult{}, fmt.Errorf("browser signin: persist encrypted live view: %w", m.scrubError(err))
		}
	}

	// Persist persistent remote_context_id on browser_sessions so Finish / future
	// runs can look up and reuse the authenticated remote context (CR-007).
	m.persistRemoteContext(ctx, acct, req, ports.BrowserSessionActive)

	takeoverCtrl := in.Target.Takeover
	if takeoverCtrl == nil {
		takeoverCtrl = m.takeover
	}
	sessResumer := in.Target.SessionResumer
	if sessResumer == nil {
		sessResumer = m.sessionResumer
	}

	rec := &signInRecord{
		req:              req,
		liveViewURLEnc:   encLiveView,
		session:          in.Target.Session,
		takeoverCtrl:     takeoverCtrl,
		boxScreencastURL: strings.TrimSpace(in.Target.BoxScreencast),
		hostName:         strings.TrimSpace(in.Target.HostName),
		sessionResumer:   sessResumer,
		createIdemKey:    strings.TrimSpace(in.IdempotencyKey),
	}

	m.mu.Lock()
	m.records[signInKey{accountID: acct, id: req.ID}] = rec
	m.mu.Unlock()

	// Emit canonical signin.requested event (STRICTLY zero live_view_url in payload!).
	reqEv := gen.SigninRequestedEvent{
		RequestID:  req.ID,
		Site:       req.Site,
		ComputerID: req.ComputerID,
		Reason:     req.Reason,
		ExpiresAt:  req.ExpiresAt.Format(time.RFC3339),
	}
	m.emitEvent(ctx, EventTopicSigninRequested, acct, req.BotID, req.ConversationID, req.RunID, reqEv, req.HandoffMode, req.BackendKind, req.LiveViewAvailable, req.RemoteContextID)

	span.SetAttributes(
		attribute.String("handoff_mode", string(req.HandoffMode)),
		attribute.String("backend_kind", string(req.BackendKind)),
		attribute.Bool("live_view_available", req.LiveViewAvailable),
	)
	span.SetStatus(codes.Ok, "open")
	m.logOutcome(ctx, acct, req.BotID, req.RunID, "open",
		slog.String("op", ToolRequestSignIn),
		slog.String("request_id", req.ID),
		slog.String("site", req.Site),
		slog.String("handoff_mode", string(req.HandoffMode)),
		slog.String("backend_kind", string(req.BackendKind)),
		slog.Bool("live_view_available", req.LiveViewAvailable),
	)

	return RequestSignInResult{
		Request:     req,
		WaitRequest: buildWaitUserRequest(req),
	}, nil
}

// RequestSignInHandler returns a loop.ToolHandler backing `request_sign_in`.
// On success it returns park.NewWaitUserError(waitReq) so the agent run parks
// cleanly until a human calls TakeOver + Finish or Cancel.
func (m *Manager) RequestSignInHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		if err := ctx.Err(); err != nil {
			return loop.ToolResult{Content: ResultCancelled, IsError: true, Summary: "request_sign_in cancelled"}, err
		}
		var args RequestSignInArgs
		if err := decodeStrictJSON(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{
				Content: "invalid request_sign_in arguments",
				IsError: true,
				Summary: "request_sign_in invalid arguments",
			}, fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
		}

		var target Target
		if resolve != nil {
			resolved, err := resolve(ctx, tc)
			if err != nil {
				return loop.ToolResult{
					Content: m.scrub(err.Error()),
					IsError: true,
					Summary: "request_sign_in target error",
				}, err
			}
			target = resolved
		}
		populateTargetFromToolContext(&target, tc)

		var expiresIn time.Duration
		if args.ExpiresInSec > 0 {
			expiresIn = time.Duration(args.ExpiresInSec) * time.Second
		}

		res, err := m.RequestSignIn(ctx, RequestSignInInput{
			Target:      target,
			Site:        args.Site,
			Reason:      args.Reason,
			ComputerID:  args.ComputerID,
			HandoffMode: ports.LiveViewHandoffMode(strings.TrimSpace(args.HandoffMode)),
			BackendKind: ports.BrowserBackendKind(strings.TrimSpace(args.BackendKind)),
			ExpiresIn:   expiresIn,
		})
		if err != nil {
			return loop.ToolResult{
				Content: m.scrub(err.Error()),
				IsError: true,
				Summary: "request_sign_in failed",
			}, err
		}
		if res.RetrySuppressed {
			return loop.ToolResult{
				Content: ResultCancelled,
				IsError: false,
				Summary: "sign-in already cancelled by user",
			}, nil
		}
		return loop.ToolResult{}, park.NewWaitUserError(res.WaitRequest)
	}
}

// TakeOver transitions an open sign-in request to `taken_over` for an
// authenticated human caller, acquires any fenced box takeover lease, and
// decrypts the KMS-encrypted provider Live View URL strictly for this response.
func (m *Manager) TakeOver(ctx context.Context, in TakeOverInput) (TakeOverResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := m.tracer.Start(ctx, "browser.signin.take_over")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return TakeOverResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return TakeOverResult{}, err
	}
	if err := validateHumanActor(in.Actor, in.Origin, in.Untrusted); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		m.logOutcome(ctx, acct, "", "", "untrusted_rejected", slog.String("op", "take_over"))
		return TakeOverResult{}, err
	}

	reqID := strings.TrimSpace(in.RequestID)
	if reqID == "" {
		return TakeOverResult{}, fmt.Errorf("%w: request_id is required", ports.ErrInvalidInput)
	}
	actor := strings.TrimSpace(in.Actor)
	idemKey := strings.TrimSpace(in.IdempotencyKey)
	now := m.now()

	m.mu.Lock()
	rec, ok := m.records[signInKey{accountID: acct, id: reqID}]
	if !ok {
		m.mu.Unlock()
		return TakeOverResult{}, ports.ErrNotFound
	}
	if rec.inFlight {
		m.mu.Unlock()
		return TakeOverResult{}, ErrRequestAlreadyResolved
	}
	if !rec.req.ExpiresAt.IsZero() && now.After(rec.req.ExpiresAt) && isOpenStatus(rec.req.Status) {
		m.mu.Unlock()
		return TakeOverResult{}, ErrRequestExpired
	}

	alreadyTakenOver := false
	switch rec.req.Status {
	case StatusOpen, "pending":
		// Proceed to acquire handoff/lease and transition.
	case StatusTakenOver:
		if (idemKey != "" && rec.takeoverIdemKey == idemKey) || rec.req.TakenOverBy == actor {
			alreadyTakenOver = true
		} else {
			m.mu.Unlock()
			return TakeOverResult{}, ErrRequestAlreadyResolved
		}
	default:
		m.mu.Unlock()
		return TakeOverResult{}, ErrRequestAlreadyResolved
	}

	rec.inFlight = true
	reqSnap := rec.req
	encCopy := append([]byte(nil), rec.liveViewURLEnc...)
	sess := rec.session
	takeoverCtrl := rec.takeoverCtrl
	existingLease := rec.takeoverLease
	boxURL := rec.boxScreencastURL
	hostName := rec.hostName
	m.mu.Unlock()

	releaseInFlight := func() {
		m.mu.Lock()
		rec.inFlight = false
		m.mu.Unlock()
	}

	// Pre-transition audit row (fail closed).
	if err := m.recordTransitionAudit(ctx, acct, reqSnap, actor, "browser.signin.take_over", "allow"); err != nil {
		releaseInFlight()
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		return TakeOverResult{}, err
	}

	var (
		liveViewOut *ports.LiveViewHandoff
		leaseOut    = existingLease
		localPrompt *live.LocalHostPrompt
	)

	switch reqSnap.HandoffMode {
	case ports.LiveViewModeProviderLiveView:
		lv, lvErr := m.decryptOrRefreshLiveView(ctx, acct, reqSnap, encCopy, sess, now)
		if lvErr != nil {
			releaseInFlight()
			span.RecordError(lvErr)
			span.SetStatus(codes.Error, "live_view_decrypt_failed")
			return TakeOverResult{}, lvErr
		}
		liveViewOut = &lv

	case ports.LiveViewModeBoxScreencast:
		if takeoverCtrl != nil && !alreadyTakenOver {
			if boxURL != "" || sess != nil {
				hRes, hErr := takeoverCtrl.CreateHandoff(ctx, live.HandoffRequest{
					HolderID:         actor,
					Session:          sess,
					BackendKind:      reqSnap.BackendKind,
					Mode:             ports.LiveViewModeBoxScreencast,
					BoxScreencastURL: boxURL,
				})
				if hErr != nil {
					releaseInFlight()
					span.RecordError(hErr)
					span.SetStatus(codes.Error, "takeover_lease_failed")
					return TakeOverResult{}, hErr
				}
				lv := hRes.Handoff
				liveViewOut = &lv
				leaseOut = hRes.Lease
			} else {
				lease, lErr := takeoverCtrl.Takeover(ctx, actor)
				if lErr != nil {
					releaseInFlight()
					span.RecordError(lErr)
					span.SetStatus(codes.Error, "takeover_lease_failed")
					return TakeOverResult{}, lErr
				}
				leaseOut = &lease
			}
		}

	case ports.LiveViewModeLocalHostWindow:
		if takeoverCtrl != nil {
			hRes, hErr := takeoverCtrl.CreateHandoff(ctx, live.HandoffRequest{
				HolderID:    actor,
				SkipLease:   true,
				BackendKind: reqSnap.BackendKind,
				Mode:        ports.LiveViewModeLocalHostWindow,
				HostName:    hostName,
			})
			if hErr != nil {
				releaseInFlight()
				return TakeOverResult{}, hErr
			}
			lv := hRes.Handoff
			liveViewOut = &lv
			localPrompt = hRes.LocalPrompt
		}
	}

	if m.store != nil && !alreadyTakenOver {
		if err := m.store.UpdateStatus(ctx, reqSnap.ID, StatusTakenOver); err != nil {
			// Roll back newly acquired lease on persistence error.
			if takeoverCtrl != nil && leaseOut != nil && !alreadyTakenOver {
				_ = takeoverCtrl.HandBack(ctx, actor, leaseOut.Fence)
			}
			releaseInFlight()
			span.RecordError(err)
			span.SetStatus(codes.Error, "store_error")
			return TakeOverResult{}, err
		}
	}

	m.mu.Lock()
	rec.inFlight = false
	rec.req.Status = StatusTakenOver
	rec.req.TakenOverBy = actor
	rec.req.UpdatedAt = now
	if idemKey != "" {
		rec.takeoverIdemKey = idemKey
	}
	if leaseOut != nil {
		leaseCopy := *leaseOut
		rec.takeoverLease = &leaseCopy
	}
	if liveViewOut != nil && !liveViewOut.ExpiresAt.IsZero() {
		rec.req.LiveViewExpiresAt = liveViewOut.ExpiresAt.UTC()
	}
	finalReq := rec.req
	m.mu.Unlock()

	outcome := StatusTakenOver
	if alreadyTakenOver {
		outcome = "idempotent_replay"
	}
	span.SetStatus(codes.Ok, outcome)
	m.logOutcome(ctx, acct, finalReq.BotID, finalReq.RunID, outcome,
		slog.String("op", "take_over"),
		slog.String("request_id", finalReq.ID),
		slog.String("site", finalReq.Site),
		slog.String("handoff_mode", string(finalReq.HandoffMode)),
	)

	return TakeOverResult{
		Request:     finalReq,
		LiveView:    liveViewOut,
		Lease:       leaseOut,
		LocalPrompt: localPrompt,
	}, nil
}

// Finish transitions an open or taken-over sign-in request to `finished`, hands
// back any takeover lease, reuses the persistent CR-007 `remote_context_id`,
// resets MFA anti-lockout attempts for the site, emits `signin.finished`, and
// resumes the parked run.
func (m *Manager) Finish(ctx context.Context, in FinishInput) (ResolutionResult, error) {
	return m.resolve(ctx, in.RequestID, in.AnsweredBy, in.Origin, in.Untrusted, in.IdempotencyKey, in.SessionResumer, false)
}

// Cancel transitions an open or taken-over sign-in request to `cancelled`,
// records the per-run cancellation guard so the bot cannot retry request_sign_in
// on its own, releases any takeover lease, emits `signin.finished`, and resumes
// the parked run with `cancelled`.
func (m *Manager) Cancel(ctx context.Context, in CancelInput) (ResolutionResult, error) {
	return m.resolve(ctx, in.RequestID, in.AnsweredBy, in.Origin, in.Untrusted, in.IdempotencyKey, nil, true)
}

func (m *Manager) resolve(
	ctx context.Context,
	requestID string,
	answeredBy string,
	origin string,
	untrusted bool,
	idempotencyKey string,
	overrideSessionResumer SessionResumer,
	cancelled bool,
) (ResolutionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opName := "finish"
	spanName := "browser.signin.finish"
	if cancelled {
		opName = "cancel"
		spanName = "browser.signin.cancel"
	}
	ctx, span := m.tracer.Start(ctx, spanName)
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ResolutionResult{}, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ResolutionResult{}, err
	}
	if err := validateHumanActor(answeredBy, origin, untrusted); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "untrusted_rejected")
		m.logOutcome(ctx, acct, "", "", "untrusted_rejected", slog.String("op", opName))
		return ResolutionResult{}, err
	}

	reqID := strings.TrimSpace(requestID)
	if reqID == "" {
		return ResolutionResult{}, fmt.Errorf("%w: request_id is required", ports.ErrInvalidInput)
	}
	actor := strings.TrimSpace(answeredBy)
	idemKey := strings.TrimSpace(idempotencyKey)
	now := m.now()

	wantStatus := StatusFinished
	resultContent := ResultFinished
	eventStatus := "completed"
	if cancelled {
		wantStatus = StatusCancelled
		resultContent = ResultCancelled
		eventStatus = "cancelled"
	}

	m.mu.Lock()
	rec, ok := m.records[signInKey{accountID: acct, id: reqID}]
	if !ok {
		m.mu.Unlock()
		return ResolutionResult{}, ports.ErrNotFound
	}
	if rec.inFlight {
		m.mu.Unlock()
		return ResolutionResult{}, ErrRequestAlreadyResolved
	}
	if rec.req.Status == StatusFinished || rec.req.Status == StatusCancelled {
		if idemKey != "" && rec.resolutionIdemKey == idemKey && rec.req.Status == wantStatus && rec.cachedAnswer != nil {
			res := ResolutionResult{
				Request:         rec.req,
				UserAnswer:      cloneUserAnswer(*rec.cachedAnswer),
				Resume:          cloneParkResult(rec.cachedResume),
				ResumedSession:  rec.cachedResumedSess,
				RemoteContextID: rec.req.RemoteContextID,
			}
			cachedErr := rec.cachedErr
			m.mu.Unlock()
			span.SetStatus(codes.Ok, "idempotent_replay")
			return res, cachedErr
		}
		m.mu.Unlock()
		return ResolutionResult{}, ErrRequestAlreadyResolved
	}
	if !cancelled && !rec.req.ExpiresAt.IsZero() && now.After(rec.req.ExpiresAt) {
		m.mu.Unlock()
		return ResolutionResult{}, ErrRequestExpired
	}

	rec.inFlight = true
	reqSnap := rec.req
	takeoverCtrl := rec.takeoverCtrl
	lease := rec.takeoverLease
	activeChallenge := rec.activeChallenge
	sessResumer := overrideSessionResumer
	if sessResumer == nil {
		sessResumer = rec.sessionResumer
	}
	if sessResumer == nil {
		sessResumer = m.sessionResumer
	}
	// Record per-run cancellation guard BEFORE resuming so if the resumed run
	// attempts to call request_sign_in again during Resume, retry is blocked.
	if cancelled && reqSnap.RunID != "" {
		m.cancelled[cancelKey{
			accountID: acct,
			runID:     reqSnap.RunID,
			site:      canonicalHost(reqSnap.Site),
		}] = true
	}
	m.mu.Unlock()

	rollback := func() {
		m.mu.Lock()
		rec.inFlight = false
		if cancelled && reqSnap.RunID != "" {
			delete(m.cancelled, cancelKey{
				accountID: acct,
				runID:     reqSnap.RunID,
				site:      canonicalHost(reqSnap.Site),
			})
		}
		m.mu.Unlock()
	}

	// Pre-transition audit row (fail closed).
	if err := m.recordTransitionAudit(ctx, acct, reqSnap, actor, "browser.signin."+opName, "allow"); err != nil {
		rollback()
		span.RecordError(err)
		span.SetStatus(codes.Error, "audit_unavailable")
		return ResolutionResult{}, err
	}

	// Hand back active takeover lease on BRW-LIVE TakeoverController.
	if takeoverCtrl != nil && lease != nil {
		holder := firstNonEmpty(reqSnap.TakenOverBy, actor)
		_ = takeoverCtrl.HandBack(ctx, holder, lease.Fence)
	}

	// Cancel any open MFA HITL quick-entry challenge tied to this request.
	if m.mfaBroker != nil && activeChallenge != "" {
		_ = m.mfaBroker.CancelHITLChallenge(ctx, activeChallenge)
	}

	// On Finish: reset MFA attempt cap for this site and optionally reopen/attach
	// the remote browser session reusing RemoteContextID (CR-007).
	var resumedSession ports.BrowserSession
	if !cancelled {
		if m.mfaBroker != nil {
			_ = m.mfaBroker.ResetAttempts(ctx, reqSnap.Site)
		}
		m.persistRemoteContext(ctx, acct, reqSnap, ports.BrowserSessionActive)
		if sessResumer != nil && reqSnap.RemoteContextID != "" {
			reopened, reopenErr := sessResumer(ctx, ResumeSessionRequest{
				AccountID:       acct,
				BotID:           reqSnap.BotID,
				RunID:           reqSnap.RunID,
				Site:            reqSnap.Site,
				SiteOrigin:      reqSnap.SiteOrigin,
				BackendKind:     reqSnap.BackendKind,
				BackendID:       reqSnap.BackendID,
				RemoteSessionID: reqSnap.RemoteSessionID,
				RemoteContextID: reqSnap.RemoteContextID,
			})
			if reopenErr != nil {
				rollback()
				span.RecordError(reopenErr)
				span.SetStatus(codes.Error, "session_resume_failed")
				return ResolutionResult{}, fmt.Errorf("browser signin: resume remote context: %w", m.scrubError(reopenErr))
			}
			resumedSession = reopened
		}
	}

	if m.store != nil {
		if err := m.store.UpdateStatus(ctx, reqSnap.ID, wantStatus); err != nil {
			rollback()
			span.RecordError(err)
			span.SetStatus(codes.Error, "store_error")
			return ResolutionResult{}, err
		}
	}

	userAns := park.UserAnswer{
		AnswerID:   computers.NewULID(),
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
	if m.resumer != nil && reqSnap.RunID != "" {
		resumeRes, resumeErr = m.resumer.Resume(ctx, park.ResumeRequest{
			RunID:          reqSnap.RunID,
			WaitID:         reqSnap.ID,
			AccountID:      acct,
			IdempotencyKey: idemKey,
			User:           &userAns,
		})
	}

	m.mu.Lock()
	rec.inFlight = false
	if resumeErr != nil && resumeRes == nil {
		if cancelled && reqSnap.RunID != "" {
			delete(m.cancelled, cancelKey{
				accountID: acct,
				runID:     reqSnap.RunID,
				site:      canonicalHost(reqSnap.Site),
			})
		}
		m.mu.Unlock()
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_failed")
		m.logOutcome(ctx, acct, reqSnap.BotID, reqSnap.RunID, "resume_failed", slog.String("op", opName))
		return ResolutionResult{}, resumeErr
	}

	rec.req.Status = wantStatus
	rec.req.ResolvedBy = actor
	rec.req.UpdatedAt = now
	rec.takeoverLease = nil
	rec.resolutionIdemKey = idemKey
	ansCopy := cloneUserAnswer(userAns)
	rec.cachedAnswer = &ansCopy
	rec.cachedResume = cloneParkResult(resumeRes)
	rec.cachedResumedSess = resumedSession
	rec.cachedErr = resumeErr
	if resumedSession != nil {
		rec.session = resumedSession
		if sid := strings.TrimSpace(resumedSession.RemoteSessionID()); sid != "" {
			rec.req.RemoteSessionID = sid
		}
		if cid := strings.TrimSpace(resumedSession.RemoteContextID()); cid != "" {
			rec.req.RemoteContextID = cid
		}
	}
	finalReq := rec.req
	m.mu.Unlock()

	finEv := gen.SigninFinishedEvent{
		RequestID:  finalReq.ID,
		Site:       finalReq.Site,
		Status:     eventStatus,
		ComputerID: finalReq.ComputerID,
	}
	m.emitEvent(ctx, EventTopicSigninFinished, acct, finalReq.BotID, finalReq.ConversationID, finalReq.RunID, finEv, finalReq.HandoffMode, finalReq.BackendKind, false, finalReq.RemoteContextID)

	if resumeErr != nil {
		span.RecordError(resumeErr)
		span.SetStatus(codes.Error, "resume_error")
	} else {
		span.SetStatus(codes.Ok, wantStatus)
	}
	m.logOutcome(ctx, acct, finalReq.BotID, finalReq.RunID, wantStatus,
		slog.String("op", opName),
		slog.String("request_id", finalReq.ID),
		slog.String("site", finalReq.Site),
		slog.String("remote_context_id", finalReq.RemoteContextID),
	)

	return ResolutionResult{
		Request:         finalReq,
		UserAnswer:      cloneUserAnswer(userAns),
		Resume:          cloneParkResult(resumeRes),
		ResumedSession:  resumedSession,
		RemoteContextID: finalReq.RemoteContextID,
	}, resumeErr
}

// Get returns metadata for a single sign-in request scoped strictly to the
// context account (returning ports.ErrNotFound across tenants). It NEVER
// returns plaintext live_view_url.
func (m *Manager) Get(ctx context.Context, requestID string) (SignInRequest, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return SignInRequest{}, err
	}
	id := strings.TrimSpace(requestID)
	if id == "" {
		return SignInRequest{}, fmt.Errorf("%w: request_id is required", ports.ErrInvalidInput)
	}
	m.mu.Lock()
	rec, ok := m.records[signInKey{accountID: acct, id: id}]
	if ok {
		out := rec.req
		m.mu.Unlock()
		return out, nil
	}
	m.mu.Unlock()

	if m.store != nil {
		row, err := m.store.Get(ctx, id)
		if err != nil {
			return SignInRequest{}, err
		}
		out := fromStoreSignInRequest(row)
		if m.liveViewStore != nil {
			// decryptURL MUST remain false on metadata reads.
			if lv, lvErr := m.liveViewStore.GetLiveViewHandoff(ctx, id, false); lvErr == nil {
				out.HandoffMode = lv.Mode
				out.BackendKind = lv.BackendKind
				out.LiveViewExpiresAt = lv.ExpiresAt
				out.LiveViewAvailable = lv.Mode == ports.LiveViewModeProviderLiveView
			}
		}
		return out, nil
	}
	return SignInRequest{}, ports.ErrNotFound
}

// List returns tenant-scoped sign-in request metadata (optionally filtered by
// botID), sorted deterministically by CreatedAt then ID. Never includes live_view_url.
func (m *Manager) List(ctx context.Context, botID string) ([]SignInRequest, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	botFilter := strings.TrimSpace(botID)

	m.mu.Lock()
	out := make([]SignInRequest, 0, len(m.records))
	for k, rec := range m.records {
		if k.accountID != acct {
			continue
		}
		if botFilter != "" && rec.req.BotID != botFilter {
			continue
		}
		out = append(out, rec.req)
	}
	m.mu.Unlock()

	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// LatestRemoteContextID returns the most recent persisted remote_context_id for
// (account, botID, siteOrigin) so a bot run can reuse authenticated cloud contexts.
func (m *Manager) LatestRemoteContextID(ctx context.Context, botID, siteOrigin string) (string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	botID = strings.TrimSpace(botID)
	normOrigin := sanitizeOriginOrEmpty(siteOrigin)
	if m.sessionContextStore != nil && botID != "" && normOrigin != "" {
		rec, err := m.sessionContextStore.FindLatestContext(ctx, botID, normOrigin)
		if err == nil && rec.RemoteContextID != nil && strings.TrimSpace(*rec.RemoteContextID) != "" {
			return strings.TrimSpace(*rec.RemoteContextID), nil
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	normHost := canonicalHost(siteOrigin)
	var (
		bestID   string
		bestTime time.Time
	)
	for k, rec := range m.records {
		if k.accountID != acct || rec.req.RemoteContextID == "" {
			continue
		}
		if botID != "" && rec.req.BotID != botID {
			continue
		}
		if normOrigin != "" && rec.req.SiteOrigin != normOrigin {
			if normHost == "" || canonicalHost(rec.req.Site) != normHost {
				continue
			}
		} else if normOrigin == "" && normHost != "" && canonicalHost(rec.req.Site) != normHost {
			continue
		}
		if bestID == "" || rec.req.UpdatedAt.After(bestTime) {
			bestID = rec.req.RemoteContextID
			bestTime = rec.req.UpdatedAt
		}
	}
	if bestID == "" {
		return "", ports.ErrNotFound
	}
	return bestID, nil
}

func (m *Manager) decryptOrRefreshLiveView(
	ctx context.Context,
	acct string,
	req SignInRequest,
	encLocal []byte,
	sess ports.BrowserSession,
	now time.Time,
) (ports.LiveViewHandoff, error) {
	var handoff ports.LiveViewHandoff
	switch {
	case m.liveViewStore != nil:
		lv, err := m.liveViewStore.GetLiveViewHandoff(ctx, req.ID, true)
		if err != nil {
			return ports.LiveViewHandoff{}, fmt.Errorf("browser signin: decrypt stored live view: %w", m.scrubError(err))
		}
		handoff = lv
	case len(encLocal) > 0:
		if m.cipher == nil {
			return ports.LiveViewHandoff{}, ErrLiveViewEncryptionRequired
		}
		plain, err := m.cipher.Open(ctx, acct, liveViewPurpose+req.ID, encLocal)
		if err != nil {
			return ports.LiveViewHandoff{}, fmt.Errorf("browser signin: decrypt live view url: %w", m.scrubError(err))
		}
		urlStr := string(plain)
		zeroBytes(plain)
		handoff = ports.LiveViewHandoff{
			Mode:            req.HandoffMode,
			BackendKind:     req.BackendKind,
			URL:             urlStr,
			ExpiresAt:       req.LiveViewExpiresAt,
			RemoteSessionID: req.RemoteSessionID,
			RemoteContextID: req.RemoteContextID,
		}
	default:
		handoff = ports.LiveViewHandoff{
			Mode:            req.HandoffMode,
			BackendKind:     req.BackendKind,
			ExpiresAt:       req.LiveViewExpiresAt,
			RemoteSessionID: req.RemoteSessionID,
			RemoteContextID: req.RemoteContextID,
		}
	}

	handoff.RemoteSessionID = firstNonEmpty(handoff.RemoteSessionID, req.RemoteSessionID)
	handoff.RemoteContextID = firstNonEmpty(handoff.RemoteContextID, req.RemoteContextID)

	// Refresh short-lived provider Live View URL if missing or near expiry.
	needsRefresh := strings.TrimSpace(handoff.URL) == "" ||
		(!handoff.ExpiresAt.IsZero() && !handoff.ExpiresAt.After(now.Add(live.DefaultHandoffRefreshSkew)))
	if needsRefresh && sess != nil {
		fresh, err := sess.LiveView(ctx)
		if err == nil && strings.TrimSpace(fresh.URL) != "" {
			if err := live.ValidateLiveViewHandoff(fresh, now); err != nil {
				return ports.LiveViewHandoff{}, err
			}
			m.registerLiveViewSecrets(fresh.URL)
			handoff = fresh
			if m.liveViewStore != nil {
				_ = m.liveViewStore.SetLiveViewHandoff(ctx, req.ID, fresh)
			}
			if m.cipher != nil {
				if ct, sealErr := m.cipher.Seal(ctx, acct, liveViewPurpose+req.ID, []byte(fresh.URL)); sealErr == nil {
					m.mu.Lock()
					if rec, ok := m.records[signInKey{accountID: acct, id: req.ID}]; ok {
						rec.liveViewURLEnc = ct
					}
					m.mu.Unlock()
				}
			}
		}
	}

	if err := live.ValidateLiveViewHandoff(handoff, now); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	m.registerLiveViewSecrets(handoff.URL)
	return handoff, nil
}

func (m *Manager) persistRemoteContext(ctx context.Context, acct string, req SignInRequest, state ports.BrowserSessionState) {
	if m.sessionContextStore == nil || strings.TrimSpace(req.RemoteContextID) == "" || strings.TrimSpace(req.BotID) == "" {
		return
	}
	backendID := strings.TrimSpace(req.BackendID)
	if backendID == "" {
		return
	}
	rec := browserbackends.BrowserSessionRecord{
		ID:          computers.NewULID(),
		AccountID:   acct,
		BotID:       req.BotID,
		BackendID:   backendID,
		BackendKind: string(req.BackendKind),
		Tier:        string(req.BackendKind.DefaultTier()),
		State:       string(state),
		StartedAt:   m.now(),
	}
	if req.RunID != "" {
		runID := req.RunID
		rec.RunID = &runID
	}
	if req.SiteOrigin != "" {
		origin := req.SiteOrigin
		rec.SiteOrigin = &origin
	}
	if req.RemoteSessionID != "" {
		sid := req.RemoteSessionID
		rec.RemoteSessionID = &sid
	}
	cid := req.RemoteContextID
	rec.RemoteContextID = &cid
	_ = m.sessionContextStore.Put(ctx, rec)
}

func (m *Manager) authorizeAndAuditRequest(
	ctx context.Context,
	acct string,
	target Target,
	site string,
	siteOrigin string,
	backendKind ports.BrowserBackendKind,
	handoffMode ports.LiveViewHandoffMode,
) error {
	if m.policy == nil {
		m.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_unavailable", slog.String("op", ToolRequestSignIn))
		return ErrPolicyDenied
	}
	if m.audit == nil {
		m.logOutcome(ctx, acct, target.BotID, target.RunID, "audit_unavailable", slog.String("op", ToolRequestSignIn))
		return ErrAuditUnavailable
	}

	mode := target.Mode
	if mode == "" {
		mode = ports.PolicyModeFull
	}
	argsJSON, _ := json.Marshal(map[string]any{
		"site":         site,
		"handoff_mode": string(handoffMode),
		"backend_kind": string(backendKind),
	})
	polReq := ports.PolicyRequest{
		AccountID:      acct,
		BotID:          strings.TrimSpace(target.BotID),
		ConversationID: strings.TrimSpace(target.ConversationID),
		RunID:          strings.TrimSpace(target.RunID),
		Origin:         strings.TrimSpace(target.Origin),
		Mode:           mode,
		Tainted:        target.Tainted,
		Call: ports.ToolCall{
			ID:        target.CallID,
			Name:      ToolRequestSignIn,
			Arguments: argsJSON,
		},
		Kind:         ports.ActionKindRead,
		Site:         canonicalHost(site),
		Target:       firstNonEmpty(siteOrigin, site),
		ReadOnlyHint: true,
		Metadata: map[string]string{
			"browser_backend": string(backendKind),
			"browser_tier":    string(backendKind.DefaultTier()),
			"routing_mode":    string(target.RoutingMode),
			"handoff_mode":    string(handoffMode),
		},
	}

	dec, polErr := m.policy.Decide(ctx, polReq)
	if polErr != nil {
		_, _ = m.audit.Record(ctx, AuditEntry{
			AccountID:      acct,
			BotID:          target.BotID,
			RunID:          target.RunID,
			Actor:          firstNonEmpty(target.Actor, actorForBot(target.BotID)),
			Action:         ToolRequestSignIn,
			Kind:           ports.ActionKindRead,
			Target:         firstNonEmpty(siteOrigin, site),
			Outcome:        "deny",
			BrowserBackend: string(backendKind),
			BrowserTier:    string(backendKind.DefaultTier()),
			RoutingMode:    string(target.RoutingMode),
			At:             m.now(),
		})
		m.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_error", slog.String("op", ToolRequestSignIn))
		return fmt.Errorf("%w: %v", ErrPolicyDenied, m.scrubError(polErr))
	}

	if _, auditErr := m.audit.Record(ctx, AuditEntry{
		AccountID:      acct,
		BotID:          target.BotID,
		RunID:          target.RunID,
		Actor:          firstNonEmpty(target.Actor, actorForBot(target.BotID)),
		Action:         ToolRequestSignIn,
		Kind:           firstActionKind(dec.Kind, ports.ActionKindRead),
		Target:         firstNonEmpty(siteOrigin, site),
		RuleID:         dec.RuleID,
		Outcome:        string(dec.Outcome),
		BrowserBackend: string(backendKind),
		BrowserTier:    string(backendKind.DefaultTier()),
		RoutingMode:    string(target.RoutingMode),
		At:             m.now(),
	}); auditErr != nil {
		m.logOutcome(ctx, acct, target.BotID, target.RunID, "audit_failed", slog.String("op", ToolRequestSignIn))
		if !errors.Is(auditErr, ErrAuditUnavailable) {
			return fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
		}
		return auditErr
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeAllow:
		return nil
	case ports.PolicyOutcomeAsk:
		m.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_ask", slog.String("op", ToolRequestSignIn))
		return &ApprovalRequiredError{
			Action: ToolRequestSignIn,
			Kind:   dec.Kind,
			Reason: dec.Reason,
			RuleID: dec.RuleID,
		}
	default:
		m.logOutcome(ctx, acct, target.BotID, target.RunID, "policy_denied", slog.String("op", ToolRequestSignIn))
		return fmt.Errorf("%w: %s", ErrPolicyDenied, m.scrub(dec.Reason))
	}
}

func (m *Manager) recordTransitionAudit(
	ctx context.Context,
	acct string,
	req SignInRequest,
	actor string,
	action string,
	outcome string,
) error {
	if m.audit == nil {
		return ErrAuditUnavailable
	}
	_, err := m.audit.Record(ctx, AuditEntry{
		AccountID:      acct,
		BotID:          req.BotID,
		RunID:          req.RunID,
		Actor:          actor,
		Action:         action,
		Kind:           ports.ActionKindChange,
		Target:         firstNonEmpty(req.SiteOrigin, req.Site),
		Outcome:        outcome,
		BrowserBackend: string(req.BackendKind),
		BrowserTier:    string(req.BackendKind.DefaultTier()),
		At:             m.now(),
	})
	if err != nil && !errors.Is(err, ErrAuditUnavailable) {
		return fmt.Errorf("%w: %v", ErrAuditUnavailable, err)
	}
	return err
}

func (m *Manager) emitEvent(
	ctx context.Context,
	topic string,
	acct, botID, convID, runID string,
	ev gen.HugoEvent,
	handoffMode ports.LiveViewHandoffMode,
	backendKind ports.BrowserBackendKind,
	liveViewAvailable bool,
	remoteContextID string,
) {
	env := gen.EventEnvelope{
		Type:           ev.Type(),
		AccountID:      acct,
		DeviceID:       m.deviceID,
		Seq:            m.seq.Add(1),
		At:             m.now(),
		BotID:          botID,
		ConversationID: convID,
		RunID:          runID,
	}
	if m.eventSink != nil {
		m.eventSink(ctx, SignInEvent{
			Envelope:          env,
			Event:             ev,
			HandoffMode:       handoffMode,
			BackendKind:       backendKind,
			LiveViewAvailable: liveViewAvailable,
			RemoteContextID:   remoteContextID,
		})
	}
	if m.bus != nil {
		wire, err := gen.EncodeEventEnvelope(env, ev)
		if err != nil {
			return
		}
		if m.scrubber != nil {
			wire = m.scrubber.ScrubBytes(wire)
		}
		_ = m.bus.Publish(ctx, topic, wire)
	}
}

func (m *Manager) registerLiveViewSecrets(rawURL string) {
	if m.scrubber == nil || strings.TrimSpace(rawURL) == "" {
		return
	}
	registerNamedOrRaw(m.scrubber, "live_view_url", rawURL)
	if u, err := url.Parse(rawURL); err == nil {
		if u.RawQuery != "" {
			registerNamedOrRaw(m.scrubber, "live_view_query", u.RawQuery)
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) > 0 {
			last := parts[len(parts)-1]
			if len(last) >= 8 {
				registerNamedOrRaw(m.scrubber, "live_view_token", last)
			}
		}
	}
}

func (m *Manager) scrub(s string) string {
	out := telemetry.ScrubString(s, false)
	if m.scrubber != nil {
		out = m.scrubber.ScrubString(out)
	}
	return out
}

func (m *Manager) scrubError(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(m.scrub(err.Error()))
}

func (m *Manager) now() time.Time {
	if m.clock != nil {
		return m.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (m *Manager) logOutcome(ctx context.Context, acct, botID, runID, outcome string, extra ...slog.Attr) {
	if m.logger == nil {
		return
	}
	attrs := make([]any, 0, 6+len(extra))
	attrs = append(attrs,
		slog.String("account_id", acct),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	m.logger.InfoContext(ctx, LogEvent, attrs...)
}

func buildWaitUserRequest(req SignInRequest) park.WaitUserRequest {
	meta := map[string]string{
		"site":                req.Site,
		"computer_id":         req.ComputerID,
		"handoff_mode":        string(req.HandoffMode),
		"backend_kind":        string(req.BackendKind),
		"live_view_available": strconv.FormatBool(req.LiveViewAvailable),
	}
	if req.RemoteContextID != "" {
		meta["remote_context_id"] = req.RemoteContextID
	}
	if req.MFAStrategy != "" {
		meta["mfa_strategy"] = string(req.MFAStrategy)
	}
	var expiresISO string
	if !req.ExpiresAt.IsZero() {
		expiresISO = req.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return park.WaitUserRequest{
		WaitID:     req.ID,
		Kind:       park.WaitKindSignIn,
		Prompt:     req.Reason,
		Summary:    req.Reason,
		Site:       req.Site,
		ComputerID: req.ComputerID,
		ExpiresAt:  expiresISO,
		Metadata:   meta,
	}
}

func fromStoreSignInRequest(row computers.SignInRequest) SignInRequest {
	reason := ""
	if row.Reason != nil {
		reason = *row.Reason
	}
	status := row.Status
	if status == "pending" {
		status = StatusOpen
	}
	return SignInRequest{
		ID:          row.ID,
		AccountID:   row.AccountID,
		BotID:       row.BotID,
		ComputerID:  row.ComputerID,
		Site:        row.Site,
		Reason:      reason,
		Status:      status,
		HandoffMode: ports.LiveViewModeBoxScreencast,
		BackendKind: ports.BrowserBackendBoxChromeDP,
		CreatedAt:   row.CreatedAt,
		UpdatedAt:   row.CreatedAt,
	}
}

func isOpenStatus(s string) bool {
	return s == StatusOpen || s == "pending"
}

func isManagedCloudBackend(kind ports.BrowserBackendKind) bool {
	return kind == ports.BrowserBackendBrowserbaseMCP ||
		kind == ports.BrowserBackendKernelMCP ||
		kind == ports.BrowserBackendCustomMCP
}

func resolveBackendKind(explicit ports.BrowserBackendKind, target Target) ports.BrowserBackendKind {
	if explicit.Valid() {
		return explicit
	}
	if target.Session != nil && target.Session.BackendKind().Valid() {
		return target.Session.BackendKind()
	}
	if target.BackendKind.Valid() {
		return target.BackendKind
	}
	return ports.BrowserBackendBoxChromeDP
}

func resolveHandoffMode(explicit ports.LiveViewHandoffMode, backendKind ports.BrowserBackendKind, def ports.LiveViewHandoffMode) (ports.LiveViewHandoffMode, error) {
	if explicit != "" {
		if !explicit.Valid() {
			return "", fmt.Errorf("%w: unsupported handoff_mode %q", ports.ErrInvalidInput, explicit)
		}
		return explicit, nil
	}
	switch backendKind {
	case ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP, ports.BrowserBackendCustomMCP:
		return ports.LiveViewModeProviderLiveView, nil
	case ports.BrowserBackendPlaywrightPersistentMCP, ports.BrowserBackendChromeDevToolsMCP:
		return ports.LiveViewModeLocalHostWindow, nil
	default:
		if def.Valid() {
			return def, nil
		}
		return ports.LiveViewModeBoxScreencast, nil
	}
}

func normalizeSiteAndOrigin(rawSite, currentURL string, sess ports.BrowserSession, ctx context.Context) (site, siteOrigin string, err error) {
	activeURL := resolveLiveSessionURL(ctx, sess, currentURL)
	if activeURL != "" {
		if orig, ok := canonicalOriginSafe(activeURL); ok {
			siteOrigin = orig
		}
	}
	trimmed := strings.TrimSpace(rawSite)
	if trimmed == "" {
		if siteOrigin != "" {
			if u, parseErr := url.Parse(siteOrigin); parseErr == nil && u.Host != "" {
				return strings.ToLower(u.Host), siteOrigin, nil
			}
		}
		return "", "", fmt.Errorf("%w: site is required", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(trimmed, "\r\n\t ") {
		return "", "", fmt.Errorf("%w: site must not contain whitespace", ports.ErrInvalidInput)
	}
	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	u, parseErr := url.Parse(candidate)
	if parseErr != nil || u.Host == "" || u.User != nil {
		return "", "", fmt.Errorf("%w: invalid site %q", ports.ErrInvalidInput, rawSite)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", fmt.Errorf("%w: site scheme %q not allowed", ports.ErrInvalidInput, u.Scheme)
	}
	if siteOrigin == "" && strings.Contains(trimmed, "://") {
		if orig, ok := canonicalOriginSafe(trimmed); ok {
			siteOrigin = orig
		}
	}
	if siteOrigin == "" {
		siteOrigin = "https://" + strings.ToLower(u.Host)
	}
	return strings.ToLower(u.Host), siteOrigin, nil
}

func canonicalHost(site string) string {
	trimmed := strings.TrimSpace(strings.ToLower(site))
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil && u.Hostname() != "" {
			return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
		}
	}
	if h, _, err := net.SplitHostPort(trimmed); err == nil && h != "" {
		return strings.TrimSuffix(strings.ToLower(h), ".")
	}
	return strings.TrimSuffix(trimmed, ".")
}

func canonicalOriginSafe(rawURL string) (string, bool) {
	orig, err := vault.CanonicalOrigin(rawURL)
	if err != nil {
		return "", false
	}
	return orig, true
}

func sanitizeOriginOrEmpty(raw string) string {
	return vault.SanitizeOriginForAudit(raw)
}

// validateHumanActor enforces F2: only an authenticated human actor (never a
// page, email, file, MCP server, bot, tool, routine, or tainted context) may
// take over, finish, cancel, or submit MFA quick-entry codes.
func validateHumanActor(actor, origin string, untrusted bool) error {
	if untrusted {
		return fmt.Errorf("%w: untrusted source rejected", ErrUntrustedActor)
	}
	trimmedActor := strings.TrimSpace(actor)
	if trimmedActor == "" {
		return fmt.Errorf("%w: human actor identity is required", ErrUntrustedActor)
	}
	lowerActor := strings.ToLower(trimmedActor)
	for _, pfx := range []string{"bot:", "page:", "mcp:", "email:", "file:", "system:", "plugin:", "routine:", "tool:", "browser:"} {
		if strings.HasPrefix(lowerActor, pfx) {
			return fmt.Errorf("%w: non-human actor prefix rejected", ErrUntrustedActor)
		}
	}
	normOrigin := strings.ToLower(strings.TrimSpace(origin))
	switch normOrigin {
	case "", "user", "human", "ui", "web_ui", "desktop", "mobile", "chat", "api", "cli":
		return nil
	default:
		return fmt.Errorf("%w: origin %q is not a human source", ErrUntrustedActor, normOrigin)
	}
}

func resolveAccount(ctx context.Context, fallback string) (string, error) {
	if acct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(acct) != "" {
		if trimmed := strings.TrimSpace(fallback); trimmed != "" && trimmed != acct {
			return "", ports.ErrNotFound
		}
		return acct, nil
	}
	if trimmed := strings.TrimSpace(fallback); trimmed != "" {
		return trimmed, nil
	}
	return "", ports.ErrMissingAccount
}

func resolveLiveSessionURL(ctx context.Context, sess ports.BrowserSession, hint string) string {
	if sess != nil {
		if tabs, err := sess.Tabs(ctx); err == nil {
			for _, tab := range tabs {
				if tab.Active && strings.TrimSpace(tab.URL) != "" {
					return strings.TrimSpace(tab.URL)
				}
			}
			for _, tab := range tabs {
				if strings.TrimSpace(tab.URL) != "" {
					return strings.TrimSpace(tab.URL)
				}
			}
		}
	}
	return strings.TrimSpace(hint)
}

func populateTargetFromToolContext(target *Target, tc loop.ToolContext) {
	if target.AccountID == "" {
		target.AccountID = strings.TrimSpace(tc.AccountID)
	}
	if target.BotID == "" {
		target.BotID = strings.TrimSpace(tc.BotID)
	}
	if target.ConversationID == "" {
		target.ConversationID = strings.TrimSpace(tc.ConversationID)
	}
	if target.RunID == "" {
		target.RunID = strings.TrimSpace(tc.RunID)
	}
	if target.CallID == "" {
		target.CallID = strings.TrimSpace(tc.Call.ID)
	}
	if target.Origin == "" {
		target.Origin = strings.TrimSpace(tc.Origin)
	}
}

func decodeStrictJSON(raw json.RawMessage, dst any) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return fmt.Errorf("%w: arguments are required", ports.ErrInvalidInput)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ports.ErrInvalidInput, err)
	}
	return nil
}

func cloneUserAnswer(in park.UserAnswer) park.UserAnswer {
	out := in
	if in.ToolOutput != nil {
		cp := *in.ToolOutput
		out.ToolOutput = &cp
	}
	return out
}

func cloneParkResult(in *park.Result) *park.Result {
	if in == nil {
		return nil
	}
	cp := *in
	return &cp
}

func wrapLoggerWithScrubber(logger *slog.Logger, scrubber ports.SecretScrubber) *slog.Logger {
	if logger == nil || scrubber == nil {
		return logger
	}
	if concrete, ok := scrubber.(*vault.Scrubber); ok {
		return slog.New(concrete.WrapSlogHandler(logger.Handler()))
	}
	return logger
}

func registerNamedOrRaw(scrubber ports.SecretScrubber, name, secret string) {
	if scrubber == nil || secret == "" {
		return
	}
	if named, ok := scrubber.(vault.NamedSecretScrubber); ok {
		named.RegisterNamed(name, secret)
		return
	}
	scrubber.Register(secret)
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstActionKind(k, fallback ports.ActionKind) ports.ActionKind {
	if strings.TrimSpace(string(k)) != "" {
		return k
	}
	return fallback
}

func actorForBot(botID string) string {
	if b := strings.TrimSpace(botID); b != "" {
		return defaultBotPrefix + b
	}
	return "bot:unknown"
}
