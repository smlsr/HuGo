package actions

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolBrowserNavigate navigates the active browser tab to an HTTP/HTTPS URL.
	ToolBrowserNavigate = "browser_navigate"
	// ToolBrowserClick clicks a live accessibility ref on the active page.
	ToolBrowserClick = "browser_click"
	// ToolBrowserType types text or a daemon-resolved `{secret: name}` into a live ref.
	ToolBrowserType = "browser_type"
	// ToolBrowserSelect selects option value(s) on a live select/combobox ref.
	ToolBrowserSelect = "browser_select"
	// ToolBrowserPress dispatches a keyboard key or modifier chord.
	ToolBrowserPress = "browser_press"
	// ToolBrowserWait waits for text, a live ref, or a bounded duration.
	ToolBrowserWait = "browser_wait"
	// ToolBrowserUpload attaches workspace files to a live file input ref (dispatched via ports.BrowserSession or CDP).
	ToolBrowserUpload = "browser_upload"
	// ToolBrowserDownload triggers and collects a file download via a router-selected ports.BrowserSession.
	ToolBrowserDownload = "browser_download"

	actionsLogEvent    = "brw.brw_actions"
	defaultServiceName = "hugod"
	tracerName         = "github.com/hugo-ai/hugo/internal/browser/actions"

	defaultActionTimeout   = 30 * time.Second
	defaultMaxWaitDuration = 30 * time.Second
	defaultWaitPollStep    = 50 * time.Millisecond
)

var (
	// ErrPolicyDenied is returned whenever Policy is nil, returns an error, or denies an action.
	ErrPolicyDenied = errors.New("browser actions: policy denied")
	// ErrApprovalDenied is returned when Policy returns ask and human approval is missing or denied.
	ErrApprovalDenied = errors.New("browser actions: approval denied")
	// ErrAuditUnavailable wraps internal/policy/audit.ErrAuditUnavailable when pre-dispatch audit fails or is unconfigured.
	ErrAuditUnavailable = audit.ErrAuditUnavailable
	// ErrStaleRef aliases snapshot.ErrStaleRef for callers matching stale element refs.
	ErrStaleRef = snapshot.ErrStaleRef
	// ErrSecretResolverUnavailable is returned when a `{secret: name}` ref is requested without Secrets or Vault configured.
	ErrSecretResolverUnavailable = errors.New("browser actions: secret resolver is not configured")
	// ErrInvalidURL is returned for missing or disallowed navigation URL schemes.
	ErrInvalidURL = fmt.Errorf("%w: invalid navigation url", ports.ErrInvalidInput)
	// ErrNoBrowserTarget is returned when neither a ports.BrowserSession, BrowserRouter, nor CDPRunner is available.
	ErrNoBrowserTarget = fmt.Errorf("%w: no browser target available", ports.ErrBackendUnavailable)
	// ErrSiteBlocked aliases ports.ErrSiteBlocked for non-overridable sensitive-site blocks.
	ErrSiteBlocked = ports.ErrSiteBlocked
)

// PolicyDeniedError describes a fail-closed policy or approval refusal.
type PolicyDeniedError struct {
	Outcome ports.PolicyOutcome
	Kind    ports.ActionKind
	RuleID  string
	Step    string
	Reason  string
	Cause   error
}

// Error implements error without leaking secrets.
func (e *PolicyDeniedError) Error() string {
	if e == nil {
		return ErrPolicyDenied.Error()
	}
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = "denied by policy"
	}
	if e.RuleID != "" {
		return fmt.Sprintf("policy_denied (%s): %s", e.RuleID, reason)
	}
	return fmt.Sprintf("policy_denied: %s", reason)
}

// Unwrap supports errors.Is matching against ErrPolicyDenied, ErrApprovalDenied, and Cause.
func (e *PolicyDeniedError) Unwrap() []error {
	if e == nil {
		return nil
	}
	errs := []error{ErrPolicyDenied}
	if e.Cause != nil {
		errs = append(errs, e.Cause)
	}
	return errs
}

// AuditEntry carries the non-secret pre-dispatch audit record written BEFORE
// any browser side effect runs (docs/spec/DOMAIN-FLOWS.md F2).
type AuditEntry struct {
	ID             string                   `json:"id,omitempty"`
	AccountID      string                   `json:"account_id"`
	BotID          string                   `json:"bot_id,omitempty"`
	ConversationID string                   `json:"conversation_id,omitempty"`
	RunID          string                   `json:"run_id,omitempty"`
	Actor          string                   `json:"actor,omitempty"`
	Origin         string                   `json:"origin,omitempty"`
	CallID         string                   `json:"call_id,omitempty"`
	ToolName       string                   `json:"tool_name"`
	Kind           ports.ActionKind         `json:"kind"`
	Decision       ports.PolicyDecision     `json:"decision"`
	ApprovalID     string                   `json:"approval_id,omitempty"`
	ApprovalAnswer ports.ApprovalAnswerKind `json:"approval_answer,omitempty"`
	Target         string                   `json:"target,omitempty"`
	BrowserBackend ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	BrowserTier    ports.BrowserTier        `json:"browser_tier,omitempty"`
	RoutingMode    ports.BrowserRoutingMode `json:"routing_mode,omitempty"`
	Outcome        string                   `json:"outcome"`
	At             time.Time                `json:"at"`
}

// AuditRecorder durably records a pre-dispatch audit row BEFORE a browser
// action executes. If Record returns a non-nil error, Service fails closed and
// MUST NOT dispatch the browser action.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) (auditID string, err error)
}

// PolicyAuditAdapter adapts HUGO's hash-chained *audit.Recorder to AuditRecorder.
type PolicyAuditAdapter struct {
	recorder *audit.Recorder
}

// NewPolicyAuditAdapter wraps rec as an AuditRecorder writing into `audit_events`.
func NewPolicyAuditAdapter(rec *audit.Recorder) *PolicyAuditAdapter {
	return &PolicyAuditAdapter{recorder: rec}
}

// Record implements AuditRecorder by appending a hash-chained audit row.
func (a *PolicyAuditAdapter) Record(ctx context.Context, entry AuditEntry) (string, error) {
	if a == nil || a.recorder == nil {
		return "", fmt.Errorf("%w: policy audit recorder is not configured", ErrAuditUnavailable)
	}
	actor := strings.TrimSpace(entry.Actor)
	if actor == "" && entry.BotID != "" {
		actor = "bot:" + entry.BotID
	}
	target := strings.TrimSpace(entry.Target)
	if entry.BrowserBackend != "" {
		meta := fmt.Sprintf("backend=%s tier=%s mode=%s", entry.BrowserBackend, entry.BrowserTier, entry.RoutingMode)
		if target != "" {
			target = target + " (" + meta + ")"
		} else {
			target = meta
		}
	}
	ev, err := a.recorder.Record(ctx, audit.Entry{
		AccountID: entry.AccountID,
		At:        entry.At,
		Actor:     actor,
		BotID:     entry.BotID,
		RunID:     entry.RunID,
		Tool:      entry.ToolName,
		Kind:      entry.Kind,
		Target:    target,
		RuleID:    entry.Decision.RuleID,
		Outcome:   entry.Outcome,
	})
	if err != nil {
		return "", err
	}
	return ev.ID, nil
}

// MemoryAuditRecorder is a concurrency-safe in-memory AuditRecorder for tests
// and embedded harnesses.
type MemoryAuditRecorder struct {
	mu      sync.Mutex
	entries []AuditEntry
	nextErr error
}

// NewMemoryAuditRecorder returns an empty MemoryAuditRecorder.
func NewMemoryAuditRecorder() *MemoryAuditRecorder {
	return &MemoryAuditRecorder{}
}

// SetNextError configures the next Record call to fail once with err so tests
// can verify fail-closed audit-before-dispatch enforcement.
func (m *MemoryAuditRecorder) SetNextError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextErr = err
}

// Record stores entry and assigns a deterministic sequential audit ID.
func (m *MemoryAuditRecorder) Record(ctx context.Context, entry AuditEntry) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.nextErr != nil {
		err := m.nextErr
		m.nextErr = nil
		return "", fmt.Errorf("%w: %v", ErrAuditUnavailable, err)
	}
	if entry.ID == "" {
		entry.ID = fmt.Sprintf("aud_brw_%d", len(m.entries)+1)
	}
	m.entries = append(m.entries, entry)
	return entry.ID, nil
}

// Entries returns a copy of all recorded audit entries in append order.
func (m *MemoryAuditRecorder) Entries() []AuditEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.entries)
}

// SessionOpener opens a router-selected ports.BrowserSession on demand when a
// Target does not supply a pre-opened session.
type SessionOpener func(ctx context.Context, decision ports.RouteDecision, target Target) (ports.BrowserSession, error)

// Config configures a browser action Service.
//
// Policy and Audit are strictly fail-closed: leaving Policy nil causes every
// browser action to be denied with ErrPolicyDenied, and leaving Audit nil
// causes every browser action to fail closed with ErrAuditUnavailable without
// dispatching to any browser backend or CDP target.
type Config struct {
	Snapshots       *snapshot.Service
	Policy          ports.Policy
	Approvals       ports.Approvals
	Audit           AuditRecorder
	Router          ports.BrowserRouter
	Backends        map[ports.BrowserBackendKind]ports.BrowserBackend
	SessionOpener   SessionOpener
	Secrets         ports.Secrets
	Vault           ports.CredentialVault
	Scrubber        ports.SecretScrubber
	TaintTracker    *taint.Tracker
	Clock           ports.Clock
	Telemetry       *telemetry.Providers
	Instruments     *telemetry.Instruments
	Logger          *slog.Logger
	ActionTimeout   time.Duration
	MaxWaitDuration time.Duration
}

// Target identifies the active run, tenant, routing context, and browser handle
// targeted by a browser action.
type Target struct {
	AccountID        string
	BotID            string
	ConversationID   string
	RunID            string
	Origin           string
	Mode             ports.PolicyMode
	Tainted          bool
	CallID           string
	BrowserID        string
	CurrentURL       string
	Placement        string
	HostOnline       *bool
	PreferredBackend ports.BrowserBackendKind
	RoutingMode      ports.BrowserRoutingMode
	RouteDecision    *ports.RouteDecision
	BrowserSession   ports.BrowserSession
	CDPSession       snapshot.CDPRunner
}

// TargetResolver resolves the active browser Target for a loop tool call.
type TargetResolver func(ctx context.Context, tc loop.ToolContext) (Target, error)

// NavigateRequest configures browser_navigate.
type NavigateRequest struct {
	URL       string        `json:"url"`
	WaitUntil string        `json:"wait_until,omitempty"`
	Timeout   time.Duration `json:"-"`
	TimeoutMS int64         `json:"timeout_ms,omitempty"`
}

// ClickRequest configures browser_click.
type ClickRequest struct {
	Ref         string `json:"ref"`
	Button      string `json:"button,omitempty"`
	DoubleClick bool   `json:"double_click,omitempty"`
	ButtonLabel string `json:"button_label,omitempty"`
}

// TypeRequest configures browser_type.
//
// Plaintext secrets MUST NEVER be supplied by models; pass SecretRef
// ("secret:<name>" / "vault:<name>") or a daemon-side placeholder such as
// "{{secret:<name>}}" (or "{secret: <name>}") so Service resolves the secret
// inside the daemon strictly via tenant/bot/origin-scoped CredentialVault
// after policy & audit succeed.
type TypeRequest struct {
	Ref        string `json:"ref"`
	Text       string `json:"text,omitempty"`
	Secret     string `json:"secret,omitempty"`
	SecretRef  string `json:"secret_ref,omitempty"`
	ClearFirst bool   `json:"clear_first,omitempty"`
	Submit     bool   `json:"submit,omitempty"`
	FieldName  string `json:"field_name,omitempty"`
}

// SelectRequest configures browser_select.
type SelectRequest struct {
	Ref       string   `json:"ref"`
	Value     string   `json:"value,omitempty"`
	Values    []string `json:"values,omitempty"`
	FieldName string   `json:"field_name,omitempty"`
}

// PressRequest configures browser_press.
type PressRequest struct {
	Key         string `json:"key"`
	Ref         string `json:"ref,omitempty"`
	ButtonLabel string `json:"button_label,omitempty"`
}

// WaitRequest configures browser_wait.
type WaitRequest struct {
	Text      string        `json:"text,omitempty"`
	Ref       string        `json:"ref,omitempty"`
	Selector  string        `json:"selector,omitempty"`
	MS        int64         `json:"ms,omitempty"`
	Timeout   time.Duration `json:"-"`
	TimeoutMS int64         `json:"timeout_ms,omitempty"`
}

// UploadRequest configures router-selected browser_upload dispatch.
type UploadRequest struct {
	Ref   string   `json:"ref"`
	Paths []string `json:"paths"`
}

// DownloadRequest configures router-selected browser_download dispatch.
type DownloadRequest struct {
	Ref      string `json:"ref"`
	DestPath string `json:"dest_path,omitempty"`
}

// ActionResult is the concise, secret-free outcome returned by every browser action
// together with a fresh ref hint for the model.
type ActionResult struct {
	OK           bool                     `json:"ok"`
	Action       string                   `json:"action"`
	URL          string                   `json:"url,omitempty"`
	Title        string                   `json:"title,omitempty"`
	Ref          string                   `json:"ref,omitempty"`
	Key          string                   `json:"key,omitempty"`
	BackendKind  ports.BrowserBackendKind `json:"browser_backend,omitempty"`
	Tier         ports.BrowserTier        `json:"browser_tier,omitempty"`
	RoutingMode  ports.BrowserRoutingMode `json:"routing_mode,omitempty"`
	ActionKind   ports.ActionKind         `json:"action_kind,omitempty"`
	AuditID      string                   `json:"audit_id,omitempty"`
	Summary      string                   `json:"summary"`
	RefHint      string                   `json:"ref_hint"`
	ActiveRefs   int                      `json:"active_refs"`
	Filename     string                   `json:"filename,omitempty"`
	DownloadPath string                   `json:"download_path,omitempty"`
	Size         int64                    `json:"size,omitempty"`
	MIMEType     string                   `json:"mime_type,omitempty"`
	Tainted      bool                     `json:"tainted"`
}

type browserState struct {
	currentURL  string
	title       string
	fieldNames  []string
	nativeRefs  map[string]string
	backendKind ports.BrowserBackendKind
	tier        ports.BrowserTier
	routingMode ports.BrowserRoutingMode
}

type routeContext struct {
	backendKind ports.BrowserBackendKind
	tier        ports.BrowserTier
	routingMode ports.BrowserRoutingMode
	decision    *ports.RouteDecision
}

// Service coordinates policy-gated, audit-first browser actions across both
// router-selected ports.BrowserSession backends and direct chromedp sessions.
type Service struct {
	snapshots          *snapshot.Service
	policy             ports.Policy
	policyEmitsMetrics bool
	policyIsTaintGuard bool
	approvals          ports.Approvals
	audit              AuditRecorder
	router             ports.BrowserRouter
	backends           map[ports.BrowserBackendKind]ports.BrowserBackend
	sessionOpener      SessionOpener
	secrets            ports.Secrets
	vault              ports.CredentialVault
	scrubber           ports.SecretScrubber
	taintTracker       *taint.Tracker
	clock              ports.Clock
	tracer             trace.Tracer
	instruments        *telemetry.Instruments
	logger             *slog.Logger
	actionTimeout      time.Duration
	maxWaitDuration    time.Duration

	mu                sync.RWMutex
	states            map[string]*browserState
	sessions          map[string]ports.BrowserSession
	sessionToTargetID map[string]string
	activeSessionID   map[string]string
	deleteGen         map[string]uint64
}

// NewService constructs a browser action Service.
func NewService(cfg Config) *Service {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	snaps := cfg.Snapshots
	if snaps == nil {
		snaps = snapshot.NewService(snapshot.Config{
			Clock: clk,
			Taint: cfg.TaintTracker,
		})
	}
	logger := cfg.Logger
	if logger == nil && cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
		logger = cfg.Telemetry.Logger
	}
	if logger == nil {
		logger = telemetry.NewLogger(
			defaultServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	var tracer trace.Tracer
	instruments := cfg.Instruments
	if cfg.Telemetry != nil {
		if cfg.Telemetry.TracerProvider != nil {
			tracer = cfg.Telemetry.TracerProvider.Tracer(tracerName)
		}
		if instruments == nil {
			if cfg.Telemetry.Instruments != nil {
				instruments = cfg.Telemetry.Instruments
			} else if cfg.Telemetry.MeterProvider != nil {
				if inst, err := telemetry.NewInstruments(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
					instruments = inst
				}
			}
		}
	}
	if tracer == nil {
		tracer = otel.Tracer(tracerName)
	}

	actionTimeout := cfg.ActionTimeout
	if actionTimeout <= 0 {
		actionTimeout = defaultActionTimeout
	}
	maxWait := cfg.MaxWaitDuration
	if maxWait <= 0 {
		maxWait = defaultMaxWaitDuration
	}

	var backends map[ports.BrowserBackendKind]ports.BrowserBackend
	if len(cfg.Backends) > 0 {
		backends = make(map[ports.BrowserBackendKind]ports.BrowserBackend, len(cfg.Backends))
		for k, v := range cfg.Backends {
			if v != nil {
				backends[k] = v
			}
		}
	}

	policyEmitsMetrics, policyIsTaintGuard := detectPolicyDecisionMetrics(cfg.Policy)

	return &Service{
		snapshots:          snaps,
		policy:             cfg.Policy,
		policyEmitsMetrics: policyEmitsMetrics,
		policyIsTaintGuard: policyIsTaintGuard,
		approvals:          cfg.Approvals,
		audit:              cfg.Audit,
		router:             cfg.Router,
		backends:           backends,
		sessionOpener:      cfg.SessionOpener,
		secrets:            cfg.Secrets,
		vault:              cfg.Vault,
		scrubber:           cfg.Scrubber,
		taintTracker:       cfg.TaintTracker,
		clock:              clk,
		tracer:             tracer,
		instruments:        instruments,
		logger:             logger,
		actionTimeout:      actionTimeout,
		maxWaitDuration:    maxWait,
		states:             make(map[string]*browserState),
		sessions:           make(map[string]ports.BrowserSession),
		sessionToTargetID:  make(map[string]string),
		activeSessionID:    make(map[string]string),
		deleteGen:          make(map[string]uint64),
	}
}

// Snapshots returns the underlying snapshot.Service shared by this actions Service.
func (s *Service) Snapshots() *snapshot.Service {
	return s.snapshots
}

// RecordSnapshot caches sanitized page metadata (URL, title, non-secret field
// labels, and live native ref aliases) for browserID and any bound target/session
// aliases so subsequent actions can enrich PageInfo accurately without
// re-reading DOM values.
func (s *Service) RecordSnapshot(browserID string, snap snapshot.Snapshot) {
	id := normalizeBrowserID(browserID)
	cleanURL, _, _ := SanitizePageURL(snap.URL)
	fieldNames := ExtractSnapshotFieldNames(snap.Nodes)
	nativeRefs := ExtractNativeRefMap(snap.Nodes)
	title := strings.TrimSpace(snap.Title)

	s.mu.Lock()
	for _, key := range s.relatedBrowserIDsLocked(id) {
		st := s.getOrCreateStateLocked(key)
		if cleanURL != "" {
			st.currentURL = cleanURL
		}
		if title != "" {
			st.title = title
		}
		st.fieldNames = slices.Clone(fieldNames)
		if len(nativeRefs) > 0 {
			cp := make(map[string]string, len(nativeRefs))
			for k, v := range nativeRefs {
				cp[k] = v
			}
			st.nativeRefs = cp
		} else {
			st.nativeRefs = nil
		}
		if snap.BackendKind != "" {
			st.backendKind = snap.BackendKind
		}
		if snap.Tier != "" {
			st.tier = snap.Tier
		}
	}
	s.mu.Unlock()
}

// CaptureSnapshot captures a snapshot from target via snapshot.Service,
// enforces non-overridable sensitive-site checks both before opening a new
// session and on the post-capture live URL, and caches sanitized PageInfo
// metadata across bound target/session aliases on this Service.
func (s *Service) CaptureSnapshot(ctx context.Context, target Target, opts snapshot.Options) (snapshot.Snapshot, error) {
	if opts.AccountID == "" {
		opts.AccountID = target.AccountID
	}
	if opts.BotID == "" {
		opts.BotID = target.BotID
	}
	if opts.RunID == "" {
		opts.RunID = target.RunID
	}

	cachedURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if cachedURL != "" && isBlockedBrowserURL(cachedURL) {
		s.recordBlockedSnapshotAttempt(ctx, target, fallbackRouteMeta(target), cachedURL)
		return snapshot.Snapshot{}, ErrSiteBlocked
	}

	plan, err := s.planExecutionTarget(ctx, target, cachedURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			s.recordBlockedSnapshotAttempt(ctx, target, plan.routeMeta, cachedURL)
			return snapshot.Snapshot{}, ErrSiteBlocked
		}
		return snapshot.Snapshot{}, err
	}

	sess, cdpRunner, routeMeta, refBrowserID, err := s.acquireExecutionTarget(ctx, target, plan, cachedURL)
	if err != nil {
		return snapshot.Snapshot{}, err
	}

	var snap snapshot.Snapshot
	switch {
	case sess != nil:
		snap, err = s.snapshots.CaptureFromBackendSession(ctx, sess, opts)
	case cdpRunner != nil:
		snap, err = s.snapshots.CaptureCDP(ctx, cdpRunner, opts)
	default:
		return snapshot.Snapshot{}, ErrNoBrowserTarget
	}
	if err != nil {
		return snapshot.Snapshot{}, err
	}

	if snap.URL != "" && (isBlockedBrowserURL(snap.URL) || isDisallowedRedirectScheme(snap.URL)) {
		s.invalidateAllRefs(refBrowserID)
		s.clearCachedPageState(refBrowserID)
		s.abortBlockedNavigation(sess, cdpRunner)
		s.recordBlockedSnapshotAttempt(ctx, target, routeMeta, snap.URL)
		return snapshot.Snapshot{}, ErrSiteBlocked
	}

	if snap.BackendKind == "" {
		snap.BackendKind = routeMeta.backendKind
	}
	if snap.Tier == "" {
		snap.Tier = routeMeta.tier
	}
	s.RecordSnapshot(refBrowserID, snap)
	return snap, nil
}

// ClearPageState clears cached page context (currentURL, title, fieldNames,
// nativeRefs) and invalidates snapshot refs for browserID and all bound
// target/session aliases without closing any active browser session.
func (s *Service) ClearPageState(browserID string) {
	id := normalizeBrowserID(browserID)
	s.invalidateAllRefs(id)
	s.clearCachedPageState(id)
}

// CachedURL returns the last sanitized page URL cached for browserID (or any
// bound target/session alias), or "" when no page URL is cached.
func (s *Service) CachedURL(browserID string) string {
	u, _ := s.cachedPageContext(normalizeBrowserID(browserID), "")
	return u
}

// DeleteBrowser cleans up cached page state, bidirectional target/session
// aliases, snapshot RefStores, and any router-opened sessions owned by
// browserID (accepting either the logical target BrowserID or concrete
// BackendSession ID).
func (s *Service) DeleteBrowser(browserID string) {
	id := normalizeBrowserID(browserID)
	s.mu.Lock()
	ids := s.relatedBrowserIDsLocked(id)
	idSet := make(map[string]struct{}, len(ids))
	for _, rel := range ids {
		idSet[rel] = struct{}{}
		s.deleteGen[rel]++
		delete(s.states, rel)
		delete(s.activeSessionID, rel)
		delete(s.sessionToTargetID, rel)
	}

	var toClose []ports.BrowserSession
	for k, sess := range s.sessions {
		matched := false
		for rel := range idSet {
			if strings.HasPrefix(k, rel+"::") {
				matched = true
				break
			}
		}
		if !matched && sess != nil {
			if _, ok := idSet[normalizeBrowserID(sess.ID())]; ok {
				matched = true
			}
		}
		if matched {
			if sess != nil {
				toClose = append(toClose, sess)
				sessID := normalizeBrowserID(sess.ID())
				if _, seen := idSet[sessID]; !seen {
					idSet[sessID] = struct{}{}
					ids = append(ids, sessID)
					s.deleteGen[sessID]++
					delete(s.states, sessID)
					delete(s.sessionToTargetID, sessID)
				}
			}
			delete(s.sessions, k)
		}
	}
	s.mu.Unlock()

	for _, sess := range toClose {
		_ = sess.Close()
	}
	for _, rel := range ids {
		s.snapshots.DeleteBrowser(rel)
	}
}

// Navigate validates the destination URL, enforces sensitive-site blocklist +
// policy.Decide + pre-dispatch audit BEFORE opening any backend session,
// navigates through the router-selected ports.BrowserSession or chromedp
// session, re-validates post-navigation redirects against the blocklist, and
// invalidates stale element refs.
func (s *Service) Navigate(ctx context.Context, target Target, req NavigateRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.navigate")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	rawURL := strings.TrimSpace(req.URL)
	if err := validateNavigationURL(rawURL); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserNavigate, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	pageInfo := BuildPageInfo(rawURL, nil, "", nil, false)
	callArgs, _ := json.Marshal(map[string]any{"url": pageInfo.URL})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserNavigate,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	if isBlockedBrowserURL(rawURL) {
		rm := fallbackRouteMeta(target)
		_, _, _ = s.recordBlockedSite(ctx, target, rm, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserNavigate, rm, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	plan, err := s.planExecutionTarget(ctx, target, rawURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, pageInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserNavigate, plan.routeMeta, pageInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserNavigate, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	routeMeta := plan.routeMeta

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	sess, cdpRunner, routeMeta, browserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, rawURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubError(acqErr)
	}

	callCtx, cancel := s.deriveTimeout(ctx, chooseTimeout(req.Timeout, req.TimeoutMS))
	defer cancel()

	var (
		rawNavURL  string
		finalURL   = pageInfo.URL
		finalTitle string
	)
	switch {
	case sess != nil:
		navInfo, navErr := sess.Navigate(callCtx, rawURL, ports.BrowserNavigateOpts{
			WaitUntil: strings.TrimSpace(req.WaitUntil),
			Timeout:   chooseTimeout(req.Timeout, req.TimeoutMS),
		})
		if navErr != nil {
			s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(navErr)
		}
		rawNavURL = strings.TrimSpace(navInfo.URL)
		if cleanNavURL, _, _ := SanitizePageURL(rawNavURL); cleanNavURL != "" {
			finalURL = cleanNavURL
		}
		finalTitle = strings.TrimSpace(navInfo.Title)

	case cdpRunner != nil:
		navURL, navTitle, navErr := cdpNavigate(callCtx, cdpRunner, rawURL)
		if navErr != nil {
			s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(navErr)
		}
		rawNavURL = strings.TrimSpace(navURL)
		if cleanNavURL, _, _ := SanitizePageURL(rawNavURL); cleanNavURL != "" {
			finalURL = cleanNavURL
		}
		finalTitle = strings.TrimSpace(navTitle)

	default:
		return ActionResult{}, ErrNoBrowserTarget
	}

	// Post-navigation redirect validation: abort, clear state, and audit if a
	// server/JS redirect landed on a blocked sensitive/metadata URL or disallowed scheme.
	if rawNavURL != "" && (isBlockedBrowserURL(rawNavURL) || isDisallowedRedirectScheme(rawNavURL)) {
		s.invalidateAllRefs(browserID)
		s.clearCachedPageState(browserID)
		s.abortBlockedNavigation(sess, cdpRunner)
		blockedInfo := BuildPageInfo(rawNavURL, nil, "", nil, false)
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	s.invalidateAllRefs(browserID)
	s.updateNavigationState(browserID, finalURL, finalTitle, routeMeta)
	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserNavigate)

	res := ActionResult{
		OK:          true,
		Action:      ToolBrowserNavigate,
		URL:         finalURL,
		Title:       finalTitle,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Summary:     fmt.Sprintf("Navigated to %s", finalURL),
		RefHint:     "refs invalidated after navigation; call browser_snapshot to obtain fresh element refs",
		ActiveRefs:  s.snapshots.Refs(browserID).LiveCount(),
		Tainted:     true,
	}
	s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// Click validates ref against the browser's live RefStore (returning stale_ref
// with zero click if stale), builds PageInfo with the verified button label and
// URL path, enforces fail-closed blocklist + policy.Decide + pre-dispatch audit
// BEFORE opening any new backend session, and dispatches through the
// router-selected ports.BrowserSession or chromedp session.
func (s *Service) Click(ctx context.Context, target Target, req ClickRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.click")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserClick, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := BuildPageInfo(initialURL, nil, req.ButtonLabel, nil, false)
		callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref)})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserClick, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserClick, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}
	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := BuildPageInfo(initialURL, nil, req.ButtonLabel, nil, false)
			callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref)})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserClick, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserClick, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserClick, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID

	refTarget, err := s.resolveLiveRef(browserID, req.Ref)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserClick, routeMeta, "", "stale_ref")
		s.recordToolMetric(ctx, "stale_ref")
		return ActionResult{}, err
	}

	currentURL, pageFields := s.cachedPageContext(browserID, target.CurrentURL)
	pageInfo := BuildPageInfo(currentURL, &refTarget, req.ButtonLabel, pageFields, false)
	callArgs, _ := json.Marshal(map[string]any{
		"ref":          refTarget.Ref,
		"button":       strings.TrimSpace(req.Button),
		"double_click": req.DoubleClick,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserClick,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserClick, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserClick, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	sess, cdpRunner, routeMeta, browserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, currentURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserClick, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubError(acqErr)
	}

	callCtx, cancel := s.deriveTimeout(ctx, 0)
	defer cancel()

	switch {
	case sess != nil:
		dispatchRef := backendDispatchRef(refTarget)
		if clickErr := sess.Click(callCtx, dispatchRef, ports.BrowserClickOpts{
			Button:      strings.TrimSpace(req.Button),
			DoubleClick: req.DoubleClick,
		}); clickErr != nil {
			if errors.Is(clickErr, ports.ErrUnknownElementRef) {
				s.emitLog(ctx, target, ToolBrowserClick, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, staleRefFromBackend(refTarget.Ref, clickErr)
			}
			s.emitLog(ctx, target, ToolBrowserClick, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(clickErr)
		}

	case cdpRunner != nil:
		if clickErr := cdpClick(callCtx, cdpRunner, refTarget, req); clickErr != nil {
			if snapshot.IsStaleRef(clickErr) {
				s.emitLog(ctx, target, ToolBrowserClick, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, clickErr
			}
			s.emitLog(ctx, target, ToolBrowserClick, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(clickErr)
		}

	default:
		return ActionResult{}, ErrNoBrowserTarget
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserClick)

	labelDesc := refTarget.Ref
	if pageInfo.ButtonLabel != "" {
		labelDesc = fmt.Sprintf("[%s] (%s)", refTarget.Ref, pageInfo.ButtonLabel)
	}
	res := ActionResult{
		OK:          true,
		Action:      ToolBrowserClick,
		URL:         pageInfo.URL,
		Ref:         refTarget.Ref,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Summary:     fmt.Sprintf("Clicked %s", labelDesc),
		RefHint:     s.buildRefHint(browserID, "click"),
		ActiveRefs:  s.snapshots.Refs(browserID).LiveCount(),
		Tainted:     true,
	}
	s.emitLog(ctx, target, ToolBrowserClick, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// Type validates ref against the live RefStore, builds field-targeted PageInfo,
// enforces fail-closed blocklist + policy.Decide + pre-dispatch audit BEFORE
// opening any new backend session, resolves daemon-side tenant/bot/origin-scoped
// vault placeholders (`secret:<name>` / `vault:<name>` / `{{secret:<name>}}` /
// `{secret: <name>}`) strictly after policy approval and audit recording (never
// reading unscoped platform Secrets or logging/echoing plaintext secrets), and
// dispatches through the router-selected ports.BrowserSession or chromedp.
func (s *Service) Type(ctx context.Context, target Target, req TypeRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.type")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserType, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := BuildPageInfo(initialURL, nil, "", nil, true, req.FieldName)
		callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref)})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserType, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserType, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}
	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := BuildPageInfo(initialURL, nil, "", nil, true, req.FieldName)
			callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref)})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserType, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserType, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserType, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID

	refTarget, err := s.resolveLiveRef(browserID, req.Ref)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserType, routeMeta, "", "stale_ref")
		s.recordToolMetric(ctx, "stale_ref")
		return ActionResult{}, err
	}

	currentURL, _ := s.cachedPageContext(browserID, target.CurrentURL)
	pageInfo := BuildPageInfo(currentURL, &refTarget, "", nil, true, req.FieldName)
	secSpec, hasSecretRef, secParseErr := parseTypeSecretSpec(req)
	if secParseErr != nil {
		s.emitLog(ctx, target, ToolBrowserType, routeMeta, "", "invalid_input")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, secParseErr
	}

	// Build sanitized PolicyRequest call arguments:
	//  - For daemon-side vault placeholders (`secret_ref` / `{{secret:name}}` /
	//    `{secret: name}`): normalize to canonical `secret:<name>` / `vault:<name>`
	//    under `secret_ref` + `text` so policy.Engine recognizes a valid secret
	//    reference and plaintext NEVER enters PolicyRequest.
	//  - For literal text: pass literal text to PolicyRequest so policy.Engine's
	//    hard block (`hard_block:model_supplied_secret`) catches and denies any
	//    model attempt to supply a literal password/token.
	callArgMap := map[string]any{
		"ref":         refTarget.Ref,
		"clear_first": req.ClearFirst,
		"submit":      req.Submit,
	}
	if hasSecretRef {
		callArgMap["secret_ref"] = secSpec.canonicalRef
		callArgMap["text"] = secSpec.canonicalRef
	} else {
		callArgMap["text"] = req.Text
	}
	callArgs, _ := json.Marshal(callArgMap)
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserType,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserType, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	textToType := req.Text
	isSecret := hasSecretRef || pageInfo.Sensitive || refTarget.Sensitive
	var secretBuf []byte
	var localSecret string
	if hasSecretRef {
		resolved, resErr := s.resolveDaemonSecret(ctx, target, currentURL, secSpec)
		if resErr != nil {
			s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, "secret_error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, resErr
		}
		textToType = resolved
		localSecret = resolved
		secretBuf = []byte(resolved)
		defer zeroBytes(secretBuf)
		if s.scrubber != nil && resolved != "" {
			s.scrubber.Register(resolved)
		}
	}

	sess, cdpRunner, routeMeta, browserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, currentURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubErrorWith(acqErr, localSecret)
	}

	callCtx, cancel := s.deriveTimeout(ctx, 0)
	defer cancel()

	switch {
	case sess != nil:
		dispatchRef := backendDispatchRef(refTarget)
		if typeErr := sess.Type(callCtx, dispatchRef, textToType, ports.BrowserTypeOpts{
			ClearFirst: req.ClearFirst,
			Submit:     req.Submit,
			Secret:     isSecret,
		}); typeErr != nil {
			if errors.Is(typeErr, ports.ErrUnknownElementRef) {
				s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, staleRefFromBackend(refTarget.Ref, typeErr)
			}
			s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubErrorWith(typeErr, localSecret)
		}

	case cdpRunner != nil:
		if typeErr := cdpType(callCtx, cdpRunner, refTarget, textToType, req.ClearFirst, req.Submit); typeErr != nil {
			if snapshot.IsStaleRef(typeErr) {
				s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, typeErr
			}
			s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubErrorWith(typeErr, localSecret)
		}

	default:
		return ActionResult{}, ErrNoBrowserTarget
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserType)

	summary := fmt.Sprintf("Typed text into [%s]", refTarget.Ref)
	if isSecret {
		summary = fmt.Sprintf("Typed redacted secret into [%s]", refTarget.Ref)
	}
	res := ActionResult{
		OK:          true,
		Action:      ToolBrowserType,
		URL:         pageInfo.URL,
		Ref:         refTarget.Ref,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Summary:     summary,
		RefHint:     s.buildRefHint(browserID, "type"),
		ActiveRefs:  s.snapshots.Refs(browserID).LiveCount(),
		Tainted:     true,
	}
	s.emitLog(ctx, target, ToolBrowserType, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// Select validates ref against the live RefStore, enforces fail-closed
// blocklist + policy.Decide + pre-dispatch audit BEFORE opening any new backend
// session, and selects option value(s) through the router-selected
// ports.BrowserSession or chromedp session.
func (s *Service) Select(ctx context.Context, target Target, req SelectRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.select")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserSelect, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	values := normalizeSelectValues(req)
	if len(values) == 0 {
		return ActionResult{}, fmt.Errorf("%w: at least one option value is required", ports.ErrInvalidInput)
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := BuildPageInfo(initialURL, nil, "", nil, true, req.FieldName)
		callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref), "values": values})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserSelect, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserSelect, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}
	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := BuildPageInfo(initialURL, nil, "", nil, true, req.FieldName)
			callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref), "values": values})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserSelect, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserSelect, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserSelect, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID

	refTarget, err := s.resolveLiveRef(browserID, req.Ref)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, "", "stale_ref")
		s.recordToolMetric(ctx, "stale_ref")
		return ActionResult{}, err
	}

	currentURL, _ := s.cachedPageContext(browserID, target.CurrentURL)
	pageInfo := BuildPageInfo(currentURL, &refTarget, "", nil, true, req.FieldName)
	callArgs, _ := json.Marshal(map[string]any{
		"ref":    refTarget.Ref,
		"values": values,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserSelect,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	sess, cdpRunner, routeMeta, browserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, currentURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubError(acqErr)
	}

	callCtx, cancel := s.deriveTimeout(ctx, 0)
	defer cancel()

	switch {
	case sess != nil:
		dispatchRef := backendDispatchRef(refTarget)
		if selErr := sess.Select(callCtx, dispatchRef, values); selErr != nil {
			if errors.Is(selErr, ports.ErrUnknownElementRef) {
				s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, staleRefFromBackend(refTarget.Ref, selErr)
			}
			s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(selErr)
		}

	case cdpRunner != nil:
		if selErr := cdpSelect(callCtx, cdpRunner, refTarget, values); selErr != nil {
			if snapshot.IsStaleRef(selErr) {
				s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, selErr
			}
			s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(selErr)
		}

	default:
		return ActionResult{}, ErrNoBrowserTarget
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserSelect)

	res := ActionResult{
		OK:          true,
		Action:      ToolBrowserSelect,
		URL:         pageInfo.URL,
		Ref:         refTarget.Ref,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Summary:     fmt.Sprintf("Selected %d option(s) on [%s]", len(values), refTarget.Ref),
		RefHint:     s.buildRefHint(browserID, "select"),
		ActiveRefs:  s.snapshots.Refs(browserID).LiveCount(),
		Tainted:     true,
	}
	s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// Press enforces fail-closed blocklist + policy.Decide + pre-dispatch audit
// BEFORE opening any new backend session and dispatches a keyboard press or
// modifier chord through the router-selected ports.BrowserSession or chromedp
// session.
func (s *Service) Press(ctx context.Context, target Target, req PressRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.press")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	key := strings.TrimSpace(req.Key)
	if key == "" {
		return ActionResult{}, fmt.Errorf("%w: key is required", ports.ErrInvalidInput)
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserPress, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := BuildPageInfo(initialURL, nil, req.ButtonLabel, nil, false)
		callArgs, _ := json.Marshal(map[string]any{"key": key, "ref": snapshot.NormalizeRef(req.Ref)})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserPress, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserPress, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}
	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := BuildPageInfo(initialURL, nil, req.ButtonLabel, nil, false)
			callArgs, _ := json.Marshal(map[string]any{"key": key, "ref": snapshot.NormalizeRef(req.Ref)})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserPress, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserPress, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserPress, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID

	var refPtr *snapshot.RefTarget
	if strings.TrimSpace(req.Ref) != "" {
		rt, err := s.resolveLiveRef(browserID, req.Ref)
		if err != nil {
			s.emitLog(ctx, target, ToolBrowserPress, routeMeta, "", "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ActionResult{}, err
		}
		refPtr = &rt
	}

	currentURL, pageFields := s.cachedPageContext(browserID, target.CurrentURL)
	pageInfo := BuildPageInfo(currentURL, refPtr, req.ButtonLabel, pageFields, false)
	callArgs, _ := json.Marshal(map[string]any{
		"key": key,
		"ref": func() string {
			if refPtr != nil {
				return refPtr.Ref
			}
			return ""
		}(),
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserPress,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserPress, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	sess, cdpRunner, routeMeta, browserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, currentURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubError(acqErr)
	}

	callCtx, cancel := s.deriveTimeout(ctx, 0)
	defer cancel()

	switch {
	case sess != nil:
		var pressErr error
		if refPtr != nil {
			dispatchRef := backendDispatchRef(*refPtr)
			if rp, ok := sess.(refPressSession); ok {
				pressErr = rp.PressRef(callCtx, dispatchRef, key)
			} else {
				verifyTimeout := 250 * time.Millisecond
				if deadline, ok := callCtx.Deadline(); ok {
					if rem := time.Until(deadline); rem > 0 && rem < verifyTimeout {
						verifyTimeout = rem
					}
				}
				verifyCtx, vCancel := context.WithTimeout(callCtx, verifyTimeout)
				waitErr := sess.Wait(verifyCtx, ports.BrowserWaitOpts{
					Ref:     dispatchRef,
					Timeout: verifyTimeout,
				})
				vCancel()
				if waitErr != nil {
					if errors.Is(waitErr, ports.ErrUnknownElementRef) || (callCtx.Err() == nil && errors.Is(waitErr, context.DeadlineExceeded)) {
						s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "stale_ref")
						s.recordToolMetric(ctx, "stale_ref")
						return ActionResult{}, staleRefFromBackend(refPtr.Ref, waitErr)
					}
					s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "error")
					s.recordToolMetric(ctx, "error")
					return ActionResult{}, s.scrubError(waitErr)
				}
				pressErr = sess.Press(callCtx, key)
			}
		} else {
			pressErr = sess.Press(callCtx, key)
		}
		if pressErr != nil {
			if refPtr != nil && errors.Is(pressErr, ports.ErrUnknownElementRef) {
				s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, staleRefFromBackend(refPtr.Ref, pressErr)
			}
			s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(pressErr)
		}

	case cdpRunner != nil:
		if pressErr := cdpPress(callCtx, cdpRunner, refPtr, key); pressErr != nil {
			if snapshot.IsStaleRef(pressErr) {
				s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, pressErr
			}
			s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(pressErr)
		}

	default:
		return ActionResult{}, ErrNoBrowserTarget
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserPress)

	var refOut string
	if refPtr != nil {
		refOut = refPtr.Ref
	}
	res := ActionResult{
		OK:          true,
		Action:      ToolBrowserPress,
		URL:         pageInfo.URL,
		Ref:         refOut,
		Key:         key,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Summary:     fmt.Sprintf("Pressed key %q", key),
		RefHint:     s.buildRefHint(browserID, "press"),
		ActiveRefs:  s.snapshots.Refs(browserID).LiveCount(),
		Tainted:     true,
	}
	s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// Wait waits for text, an element ref/selector, or a bounded millisecond delay
// through the router-selected ports.BrowserSession or chromedp session, enforcing
// the sensitive-site blocklist, live ref checks, fail-closed policy.Decide
// (ReadOnlyHint: true -> ActionKindRead), and pre-dispatch audit BEFORE opening
// any new backend session.
func (s *Service) Wait(ctx context.Context, target Target, req WaitRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.wait")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindRead, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserWait, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	if req.MS < 0 {
		return ActionResult{}, fmt.Errorf("%w: ms must be non-negative", ports.ErrInvalidInput)
	}
	waitDur := time.Duration(req.MS) * time.Millisecond
	if waitDur > s.maxWaitDuration {
		waitDur = s.maxWaitDuration
	}
	hasCondition := strings.TrimSpace(req.Text) != "" || strings.TrimSpace(req.Ref) != "" || strings.TrimSpace(req.Selector) != ""
	explicitTimeout := chooseTimeout(req.Timeout, req.TimeoutMS)
	timeout := explicitTimeout
	if timeout <= 0 {
		if waitDur > 0 && !hasCondition {
			timeout = waitDur + time.Second
		} else {
			timeout = 5 * time.Second
		}
	}
	if hasCondition && timeout > s.maxWaitDuration {
		timeout = s.maxWaitDuration
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := BuildPageInfo(initialURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{
			"text":     strings.TrimSpace(req.Text),
			"ref":      snapshot.NormalizeRef(req.Ref),
			"selector": strings.TrimSpace(req.Selector),
			"ms":       req.MS,
		})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserWait, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: true}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserWait, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}
	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := BuildPageInfo(initialURL, nil, "", nil, false)
			callArgs, _ := json.Marshal(map[string]any{
				"text":     strings.TrimSpace(req.Text),
				"ref":      snapshot.NormalizeRef(req.Ref),
				"selector": strings.TrimSpace(req.Selector),
				"ms":       req.MS,
			})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserWait, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: true}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserWait, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserWait, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID

	var refPtr *snapshot.RefTarget
	if strings.TrimSpace(req.Ref) != "" {
		rt, refErr := s.resolveLiveRef(browserID, req.Ref)
		if refErr != nil {
			s.emitLog(ctx, target, ToolBrowserWait, routeMeta, "", "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ActionResult{}, refErr
		}
		refPtr = &rt
	}

	currentURL, _ := s.cachedPageContext(browserID, target.CurrentURL)
	pageInfo := BuildPageInfo(currentURL, refPtr, "", nil, false)
	refOut := ""
	if refPtr != nil {
		refOut = refPtr.Ref
	}
	callArgs, _ := json.Marshal(map[string]any{
		"text":     strings.TrimSpace(req.Text),
		"ref":      refOut,
		"selector": strings.TrimSpace(req.Selector),
		"ms":       req.MS,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserWait,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: true}

	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserWait, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, true)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	// Pure bounded delay when only ms is specified (never races a clamped
	// MaxWaitDuration deadline against waitDur).
	if !hasCondition {
		if waitDur > 0 {
			waitCtx := ctx
			var cancel context.CancelFunc
			if explicitTimeout > 0 && explicitTimeout < waitDur {
				waitCtx, cancel = context.WithTimeout(ctx, explicitTimeout)
				defer cancel()
			}
			timer := time.NewTimer(waitDur)
			defer timer.Stop()
			select {
			case <-waitCtx.Done():
				return ActionResult{}, waitCtx.Err()
			case <-timer.C:
			}
		}
	} else {
		sess, cdpRunner, acquiredMeta, acquiredID, acqErr := s.acquireExecutionTarget(ctx, target, plan, currentURL)
		if acqErr != nil {
			s.emitLog(ctx, target, ToolBrowserWait, acquiredMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(acqErr)
		}
		routeMeta = acquiredMeta
		browserID = acquiredID

		callCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		switch {
		case sess != nil:
			waitRef := ""
			if refPtr != nil {
				waitRef = backendDispatchRef(*refPtr)
			}
			if waitErr := sess.Wait(callCtx, ports.BrowserWaitOpts{
				Ref:      waitRef,
				Selector: strings.TrimSpace(req.Selector),
				Text:     strings.TrimSpace(req.Text),
				Timeout:  timeout,
			}); waitErr != nil {
				if refPtr != nil && errors.Is(waitErr, ports.ErrUnknownElementRef) {
					s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, "stale_ref")
					s.recordToolMetric(ctx, "stale_ref")
					return ActionResult{}, staleRefFromBackend(refPtr.Ref, waitErr)
				}
				s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, "error")
				s.recordToolMetric(ctx, "error")
				return ActionResult{}, s.scrubError(waitErr)
			}

		case cdpRunner != nil:
			if waitErr := s.cdpWait(callCtx, browserID, cdpRunner, req); waitErr != nil {
				if snapshot.IsStaleRef(waitErr) {
					s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, "stale_ref")
					s.recordToolMetric(ctx, "stale_ref")
					return ActionResult{}, waitErr
				}
				s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, "error")
				s.recordToolMetric(ctx, "error")
				return ActionResult{}, s.scrubError(waitErr)
			}

		default:
			return ActionResult{}, ErrNoBrowserTarget
		}
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserWait)

	res := ActionResult{
		OK:          true,
		Action:      ToolBrowserWait,
		URL:         pageInfo.URL,
		Ref:         refOut,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Summary:     "Wait condition satisfied",
		RefHint:     s.buildRefHint(browserID, "wait"),
		ActiveRefs:  s.snapshots.Refs(browserID).LiveCount(),
		Tainted:     true,
	}
	s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// Upload validates ref against the live RefStore, enforces fail-closed
// blocklist + policy.Decide + pre-dispatch audit BEFORE opening any new backend
// session, and dispatches file upload through the router-selected
// ports.BrowserSession or chromedp session (CR-007 amendment; reusable by
// BRW-EXTRACT).
func (s *Service) Upload(ctx context.Context, target Target, req UploadRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.upload")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if len(req.Paths) == 0 {
		return ActionResult{}, fmt.Errorf("%w: at least one file path is required", ports.ErrInvalidInput)
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserUpload, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := BuildPageInfo(initialURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref), "file_count": len(req.Paths)})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserUpload, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserUpload, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}
	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := BuildPageInfo(initialURL, nil, "", nil, false)
			callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref), "file_count": len(req.Paths)})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserUpload, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserUpload, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserUpload, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID

	refTarget, err := s.resolveLiveRef(browserID, req.Ref)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, "", "stale_ref")
		s.recordToolMetric(ctx, "stale_ref")
		return ActionResult{}, err
	}

	currentURL, pageFields := s.cachedPageContext(browserID, target.CurrentURL)
	pageInfo := BuildPageInfo(currentURL, &refTarget, "", pageFields, false)
	callArgs, _ := json.Marshal(map[string]any{
		"ref":        refTarget.Ref,
		"file_count": len(req.Paths),
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserUpload,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	sess, cdpRunner, routeMeta, browserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, currentURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubError(acqErr)
	}

	callCtx, cancel := s.deriveTimeout(ctx, 0)
	defer cancel()

	switch {
	case sess != nil:
		dispatchRef := backendDispatchRef(refTarget)
		if upErr := sess.Upload(callCtx, ports.BrowserUploadRequest{
			Ref:   dispatchRef,
			Paths: slices.Clone(req.Paths),
		}); upErr != nil {
			if errors.Is(upErr, ports.ErrUnknownElementRef) {
				s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, staleRefFromBackend(refTarget.Ref, upErr)
			}
			s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(upErr)
		}

	case cdpRunner != nil:
		if upErr := cdpUpload(callCtx, cdpRunner, refTarget, req.Paths); upErr != nil {
			if snapshot.IsStaleRef(upErr) {
				s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "stale_ref")
				s.recordToolMetric(ctx, "stale_ref")
				return ActionResult{}, upErr
			}
			s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(upErr)
		}

	default:
		return ActionResult{}, ErrNoBrowserTarget
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserUpload)

	res := ActionResult{
		OK:          true,
		Action:      ToolBrowserUpload,
		URL:         pageInfo.URL,
		Ref:         refTarget.Ref,
		BackendKind: routeMeta.backendKind,
		Tier:        routeMeta.tier,
		RoutingMode: routeMeta.routingMode,
		ActionKind:  decision.Kind,
		AuditID:     auditID,
		Summary:     fmt.Sprintf("Uploaded %d file(s) to [%s]", len(req.Paths), refTarget.Ref),
		RefHint:     s.buildRefHint(browserID, "upload"),
		ActiveRefs:  s.snapshots.Refs(browserID).LiveCount(),
		Tainted:     true,
	}
	s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// Download validates ref against the live RefStore (when provided), enforces
// fail-closed blocklist + policy.Decide + pre-dispatch audit BEFORE opening any
// new backend session, and dispatches file download through the router-selected
// ports.BrowserSession (CR-007 amendment; reusable by BRW-EXTRACT).
func (s *Service) Download(ctx context.Context, target Target, req DownloadRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.download")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.recordPolicyMetric(ctx, ports.ActionKindChange, ports.PolicyOutcomeDeny, "fail_closed")
		s.emitLog(ctx, target, ToolBrowserDownload, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	if initialURL != "" && isBlockedBrowserURL(initialURL) {
		rm := fallbackRouteMeta(target)
		blockedInfo := BuildPageInfo(initialURL, nil, "", nil, false)
		callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref), "dest_path": strings.TrimSpace(req.DestPath)})
		call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserDownload, Arguments: callArgs}
		ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
		_, _, _ = s.recordBlockedSite(ctx, target, rm, blockedInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserDownload, rm, blockedInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}
	plan, err := s.planExecutionTarget(ctx, target, initialURL)
	if err != nil {
		if errors.Is(err, ports.ErrSiteBlocked) {
			blockedInfo := BuildPageInfo(initialURL, nil, "", nil, false)
			callArgs, _ := json.Marshal(map[string]any{"ref": snapshot.NormalizeRef(req.Ref), "dest_path": strings.TrimSpace(req.DestPath)})
			call := ports.ToolCall{ID: target.CallID, Name: ToolBrowserDownload, Arguments: callArgs}
			ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}
			_, _, _ = s.recordBlockedSite(ctx, target, plan.routeMeta, blockedInfo, call, ann)
			s.emitLog(ctx, target, ToolBrowserDownload, plan.routeMeta, blockedInfo.Classify(call, ann), "blocked")
			s.recordToolMetric(ctx, "blocked")
			return ActionResult{}, ErrSiteBlocked
		}
		s.emitLog(ctx, target, ToolBrowserDownload, plan.routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	if !plan.needsOpen && plan.sess == nil {
		return ActionResult{}, fmt.Errorf("%w: browser_download requires a ports.BrowserSession", ports.ErrBackendUnavailable)
	}
	routeMeta := plan.routeMeta
	browserID := plan.refBrowserID

	var refPtr *snapshot.RefTarget
	if strings.TrimSpace(req.Ref) != "" {
		rt, err := s.resolveLiveRef(browserID, req.Ref)
		if err != nil {
			s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, "", "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ActionResult{}, err
		}
		refPtr = &rt
	}

	currentURL, pageFields := s.cachedPageContext(browserID, target.CurrentURL)
	pageInfo := BuildPageInfo(currentURL, refPtr, "", pageFields, false)
	refOut := ""
	dispatchRef := ""
	if refPtr != nil {
		refOut = refPtr.Ref
		dispatchRef = backendDispatchRef(*refPtr)
	}
	callArgs, _ := json.Marshal(map[string]any{
		"ref":       refOut,
		"dest_path": strings.TrimSpace(req.DestPath),
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserDownload,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)}

	if currentURL != "" && isBlockedBrowserURL(currentURL) {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	sess, _, routeMeta, browserID, acqErr := s.acquireExecutionTarget(ctx, target, plan, currentURL)
	if acqErr != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubError(acqErr)
	}
	if sess == nil {
		return ActionResult{}, fmt.Errorf("%w: browser_download requires a ports.BrowserSession", ports.ErrBackendUnavailable)
	}

	callCtx, cancel := s.deriveTimeout(ctx, 0)
	defer cancel()

	dl, dlErr := sess.Download(callCtx, ports.BrowserDownloadRequest{
		Ref:      dispatchRef,
		DestPath: strings.TrimSpace(req.DestPath),
	})
	if dlErr != nil {
		if errors.Is(dlErr, ports.ErrUnknownElementRef) && refOut != "" {
			s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "stale_ref")
			s.recordToolMetric(ctx, "stale_ref")
			return ActionResult{}, staleRefFromBackend(refOut, dlErr)
		}
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, s.scrubError(dlErr)
	}

	s.recordBrowserTaint(target, routeMeta.backendKind, ToolBrowserDownload)

	res := ActionResult{
		OK:           true,
		Action:       ToolBrowserDownload,
		URL:          pageInfo.URL,
		Ref:          refOut,
		BackendKind:  routeMeta.backendKind,
		Tier:         routeMeta.tier,
		RoutingMode:  routeMeta.routingMode,
		ActionKind:   decision.Kind,
		AuditID:      auditID,
		Filename:     dl.Filename,
		DownloadPath: dl.Path,
		Size:         dl.Size,
		MIMEType:     dl.MIMEType,
		Summary:      fmt.Sprintf("Downloaded %s (%d bytes)", firstNonEmpty(dl.Filename, dl.Path, "file"), dl.Size),
		RefHint:      s.buildRefHint(browserID, "download"),
		ActiveRefs:   s.snapshots.Refs(browserID).LiveCount(),
		Tainted:      true,
	}
	s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, decision.Kind, "ok")
	s.recordToolMetric(ctx, "ok")
	return res, nil
}

// RegisterTools registers browser_navigate, browser_click, browser_type,
// browser_select, browser_press, and browser_wait on reg with untrusted browser
// provenance, schemas, and annotations (BRW-ACTIONS deliverable #1).
func (s *Service) RegisterTools(reg *loop.ToolRegistry, resolve TargetResolver) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	if resolve == nil {
		return fmt.Errorf("%w: target resolver is required", ports.ErrInvalidInput)
	}

	specs := []struct {
		name    string
		desc    string
		schema  json.RawMessage
		ann     *ports.ToolAnnotations
		kind    ports.ActionKind
		handler loop.ToolHandler
	}{
		{
			name:    ToolBrowserNavigate,
			desc:    "Navigate the browser to an http/https URL, invalidating previous element refs and returning a fresh ref hint.",
			schema:  json.RawMessage(`{"type":"object","properties":{"url":{"type":"string"},"wait_until":{"type":"string"},"timeout_ms":{"type":"integer","minimum":1}},"required":["url"]}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makeNavigateHandler(resolve),
		},
		{
			name:    ToolBrowserClick,
			desc:    "Click a live element ref from browser_snapshot and return a short result with a fresh ref hint.",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"button":{"type":"string","enum":["left","right","middle"]},"double_click":{"type":"boolean"},"button_label":{"type":"string"}},"required":["ref"]}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makeClickHandler(resolve),
		},
		{
			name:    ToolBrowserType,
			desc:    "Type text or a daemon-side vault secret reference (secret_ref: secret:<name> or vault:<name>, or text: {{secret:<name>}}) into a live element ref from browser_snapshot.",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"text":{"type":"string"},"secret_ref":{"type":"string","description":"Canonical vault reference (secret:<name> or vault:<name>) resolved daemon-side after policy approval."},"clear_first":{"type":"boolean"},"submit":{"type":"boolean"},"field_name":{"type":"string"}},"required":["ref"]}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makeTypeHandler(resolve),
		},
		{
			name:    ToolBrowserSelect,
			desc:    "Select one or more option values on a live select/combobox element ref from browser_snapshot.",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"value":{"type":"string"},"values":{"type":"array","items":{"type":"string"}},"field_name":{"type":"string"}},"required":["ref"]}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makeSelectHandler(resolve),
		},
		{
			name:    ToolBrowserPress,
			desc:    "Dispatch a keyboard key or modifier chord (for example Enter, Tab, Escape, Control+a) to the active page or a live ref.",
			schema:  json.RawMessage(`{"type":"object","properties":{"key":{"type":"string"},"ref":{"type":"string"},"button_label":{"type":"string"}},"required":["key"]}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: false, OpenWorldHint: boolPtr(true)},
			kind:    ports.ActionKindChange,
			handler: s.makePressHandler(resolve),
		},
		{
			name:    ToolBrowserWait,
			desc:    "Wait for text, a live element ref, a CSS selector, or a bounded duration in milliseconds.",
			schema:  json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"ref":{"type":"string"},"selector":{"type":"string"},"ms":{"type":"integer","minimum":0},"timeout_ms":{"type":"integer","minimum":1}}}`),
			ann:     &ports.ToolAnnotations{ReadOnlyHint: true},
			kind:    ports.ActionKindRead,
			handler: s.makeWaitHandler(resolve),
		},
	}

	for _, sp := range specs {
		if err := reg.Register(
			sp.name,
			sp.handler,
			sp.ann,
			loop.WithDescription(sp.desc),
			loop.WithInputSchema(sp.schema),
			loop.WithClass(loop.ToolClassBuiltin),
			loop.WithUntrusted(string(taint.SourceBrowser)),
			loop.WithActionKind(sp.kind),
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) makeNavigateHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args NavigateRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserNavigate, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserNavigate, err), nil
		}
		res, err := s.Navigate(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserNavigate, err), nil
		}
		return okToolResult(res), nil
	}
}

func (s *Service) makeClickHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args ClickRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserClick, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserClick, err), nil
		}
		res, err := s.Click(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserClick, err), nil
		}
		return okToolResult(res), nil
	}
}

func (s *Service) makeTypeHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args TypeRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserType, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserType, err), nil
		}
		res, err := s.Type(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserType, err), nil
		}
		return okToolResult(res), nil
	}
}

func (s *Service) makeSelectHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args SelectRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserSelect, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserSelect, err), nil
		}
		res, err := s.Select(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserSelect, err), nil
		}
		return okToolResult(res), nil
	}
}

func (s *Service) makePressHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args PressRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserPress, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserPress, err), nil
		}
		res, err := s.Press(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserPress, err), nil
		}
		return okToolResult(res), nil
	}
}

func (s *Service) makeWaitHandler(resolve TargetResolver) loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args WaitRequest
		if err := decodeToolArgs(tc.Call.Arguments, &args); err != nil {
			return invalidArgsResult(ToolBrowserWait, err), nil
		}
		target, err := resolveWithToolContext(ctx, resolve, tc)
		if err != nil {
			return errorToolResult(ToolBrowserWait, err), nil
		}
		res, err := s.Wait(ctx, target, args)
		if err != nil {
			return errorToolResult(ToolBrowserWait, err), nil
		}
		return okToolResult(res), nil
	}
}

func resolveWithToolContext(ctx context.Context, resolve TargetResolver, tc loop.ToolContext) (Target, error) {
	target, err := resolve(ctx, tc)
	if err != nil {
		return Target{}, err
	}
	if target.AccountID == "" {
		target.AccountID = tc.AccountID
	}
	if target.BotID == "" {
		target.BotID = tc.BotID
	}
	if target.ConversationID == "" {
		target.ConversationID = tc.ConversationID
	}
	if target.RunID == "" {
		target.RunID = tc.RunID
	}
	if target.Origin == "" {
		target.Origin = tc.Origin
	}
	if target.CallID == "" {
		target.CallID = tc.Call.ID
	}
	return target, nil
}

func okToolResult(res ActionResult) loop.ToolResult {
	payload, _ := json.Marshal(res)
	meta := map[string]string{
		"action":          res.Action,
		"browser_backend": string(res.BackendKind),
		"browser_tier":    string(res.Tier),
		"routing_mode":    string(res.RoutingMode),
		"tainted":         "true",
	}
	if res.AuditID != "" {
		meta["audit_id"] = res.AuditID
	}
	return loop.ToolResult{
		Content:   string(payload),
		Untrusted: true,
		Source:    string(taint.SourceBrowser),
		Summary:   snapshot.SanitizeForEventLog(res.Summary),
		Metadata:  meta,
	}
}

func invalidArgsResult(toolName string, err error) loop.ToolResult {
	payload, _ := json.Marshal(map[string]any{
		"ok":      false,
		"action":  toolName,
		"error":   "invalid_arguments",
		"message": snapshot.SanitizeForEventLog(err.Error()),
	})
	return loop.ToolResult{
		Content:   string(payload),
		IsError:   true,
		Untrusted: true,
		Source:    string(taint.SourceBrowser),
		Summary:   fmt.Sprintf("Invalid %s arguments", toolName),
	}
}

func errorToolResult(toolName string, err error) loop.ToolResult {
	code := "action_failed"
	hint := "call browser_snapshot to inspect the current page state"
	switch {
	case snapshot.IsStaleRef(err):
		code = snapshot.StaleRefCode
		hint = "call browser_snapshot to obtain fresh element refs before retrying"
	case errors.Is(err, ErrSiteBlocked):
		code = "site_blocked"
		hint = "navigation or action on this sensitive site is permanently blocked"
	case errors.Is(err, ErrPolicyDenied):
		code = "policy_denied"
		hint = "action was denied by policy"
	case errors.Is(err, ErrAuditUnavailable):
		code = audit.ErrCodeAuditUnavailable
		hint = "audit log is unavailable; action refused fail-closed"
	case errors.Is(err, ports.ErrHostOfflineLocalOnly):
		code = "host_offline_local_only"
		hint = "paired local host is offline for this local_only route"
	}

	payload, _ := json.Marshal(map[string]any{
		"ok":       false,
		"action":   toolName,
		"error":    code,
		"message":  snapshot.SanitizeForEventLog(err.Error()),
		"ref_hint": hint,
	})
	return loop.ToolResult{
		Content:   string(payload),
		IsError:   true,
		Untrusted: true,
		Source:    string(taint.SourceBrowser),
		Summary:   fmt.Sprintf("%s failed (%s)", toolName, code),
		Metadata: map[string]string{
			"action": toolName,
			"error":  code,
		},
	}
}

func (s *Service) requirePolicyAndAudit() error {
	if s.policy == nil {
		return &PolicyDeniedError{
			Outcome: ports.PolicyOutcomeDeny,
			Step:    "fail_closed",
			Reason:  "policy engine is not configured",
		}
	}
	if s.audit == nil {
		return fmt.Errorf("%w: audit recorder is not configured", ErrAuditUnavailable)
	}
	return nil
}

func (s *Service) authorizeAndAudit(
	ctx context.Context,
	target Target,
	routeMeta routeContext,
	pageInfo PageInfo,
	call ports.ToolCall,
	ann *ports.ToolAnnotations,
	readOnly bool,
) (ports.PolicyDecision, string, error) {
	if err := s.requirePolicyAndAudit(); err != nil {
		return ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny}, "", err
	}

	kind := pageInfo.Classify(call, ann)
	tainted := target.Tainted
	if !tainted && s.taintTracker != nil && strings.TrimSpace(target.RunID) != "" {
		if t, tErr := s.taintTracker.Tainted(ctx, target.RunID); tErr == nil && t {
			tainted = true
		}
	}

	meta := pageInfo.Metadata()
	meta["browser_backend"] = string(routeMeta.backendKind)
	meta["browser_tier"] = string(routeMeta.tier)
	meta["routing_mode"] = string(routeMeta.routingMode)

	accountID := strings.TrimSpace(target.AccountID)
	if accountID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			accountID = ctxAcct
		}
	}
	mode := target.Mode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}

	polReq := ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          strings.TrimSpace(target.BotID),
		ConversationID: strings.TrimSpace(target.ConversationID),
		RunID:          strings.TrimSpace(target.RunID),
		Origin:         strings.TrimSpace(target.Origin),
		Mode:           mode,
		Tainted:        tainted,
		Call:           call,
		Kind:           kind,
		Site:           pageInfo.Site,
		Target:         firstNonEmpty(pageInfo.URL, pageInfo.URLPath),
		ReadOnlyHint:   readOnly,
		Metadata:       meta,
	}

	decision, polErr := s.policy.Decide(ctx, polReq)
	if polErr != nil {
		denyDec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    "policy_error",
			Reason:  "policy evaluation failed",
		}
		_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, denyDec, "", "", "denied")
		if !s.policyEmitsMetrics {
			s.recordPolicyMetric(ctx, kind, ports.PolicyOutcomeDeny, denyDec.Step)
		}
		return denyDec, "", &PolicyDeniedError{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    "policy_error",
			Reason:  polErr.Error(),
			Cause:   polErr,
		}
	}

	if decision.Kind == "" {
		decision.Kind = kind
	}
	taintShortCircuit := s.policyIsTaintGuard && decision.Step == taint.StepTaint &&
		(strings.HasPrefix(decision.RuleID, "taint_hard_block:") ||
			strings.HasPrefix(decision.RuleID, "hard_block:") ||
			decision.Reason == taint.ReasonHardBlock)
	if !s.policyEmitsMetrics || taintShortCircuit {
		s.recordPolicyMetric(ctx, decision.Kind, decision.Outcome, decision.Step)
	}

	var (
		approvalID     string
		approvalAnswer ports.ApprovalAnswerKind
	)

	switch decision.Outcome {
	case ports.PolicyOutcomeAllow:
		// Proceed to mandatory pre-dispatch audit row.

	case ports.PolicyOutcomeDeny:
		_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, "", "", "denied")
		return decision, "", &PolicyDeniedError{
			Outcome: decision.Outcome,
			Kind:    decision.Kind,
			RuleID:  decision.RuleID,
			Step:    decision.Step,
			Reason:  decision.Reason,
		}

	case ports.PolicyOutcomeAsk:
		if s.approvals == nil {
			denyDec := decision
			denyDec.Outcome = ports.PolicyOutcomeDeny
			denyDec.Reason = firstNonEmpty(decision.Reason, "approvals handler is not configured")
			_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, denyDec, "", "", "approval_denied")
			return decision, "", &PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  "approvals handler is not configured",
				Cause:   ErrApprovalDenied,
			}
		}

		ans, awaitErr := s.approvals.Await(ctx, ports.ApprovalRequest{
			AccountID:      accountID,
			BotID:          strings.TrimSpace(target.BotID),
			ConversationID: strings.TrimSpace(target.ConversationID),
			RunID:          strings.TrimSpace(target.RunID),
			Call:           call,
			Decision:       decision,
			Summary:        fmt.Sprintf("Approve %s (%s) on %s", call.Name, decision.Kind, firstNonEmpty(pageInfo.Site, pageInfo.URLPath, "browser")),
			Metadata:       meta,
		})
		if awaitErr != nil {
			_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, "", ports.ApprovalDeny, "approval_denied")
			return decision, "", &PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  awaitErr.Error(),
				Cause:   fmt.Errorf("%w: %v", ErrApprovalDenied, awaitErr),
			}
		}
		approvalID = ans.ApprovalID
		approvalAnswer = ans.Kind
		if !ans.Allowed || !ans.Kind.Allowed() {
			_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, approvalID, approvalAnswer, "approval_denied")
			return decision, "", &PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  firstNonEmpty(strings.TrimSpace(ans.Note), "approval denied by human"),
				Cause:   ErrApprovalDenied,
			}
		}

	default:
		_, _ = s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, "", "", "denied")
		return decision, "", &PolicyDeniedError{
			Outcome: decision.Outcome,
			Kind:    decision.Kind,
			Reason:  fmt.Sprintf("unexpected policy outcome %q", decision.Outcome),
		}
	}

	// Mandatory pre-dispatch audit row (DOMAIN-FLOWS.md F2): if writing the
	// audit row fails, fail closed without dispatching the browser action.
	auditID, auditErr := s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, decision, approvalID, approvalAnswer, "allowed")
	if auditErr != nil {
		return decision, "", fmt.Errorf("%w: %v", ErrAuditUnavailable, auditErr)
	}
	return decision, auditID, nil
}

func (s *Service) recordBlockedSite(
	ctx context.Context,
	target Target,
	routeMeta routeContext,
	pageInfo PageInfo,
	call ports.ToolCall,
	ann *ports.ToolAnnotations,
) (ports.PolicyDecision, string, error) {
	kind := pageInfo.Classify(call, ann)
	dec := ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeDeny,
		Kind:    kind,
		RuleID:  "hard_block:sensitive_site",
		Step:    "hard_block",
		Reason:  "site is on the non-overridable sensitive-site blocklist",
	}
	s.recordPolicyMetric(ctx, kind, ports.PolicyOutcomeDeny, dec.Step)
	accountID := strings.TrimSpace(target.AccountID)
	if accountID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			accountID = ctxAcct
		}
	}
	auditID, err := s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, dec, "", "", "blocked")
	return dec, auditID, err
}

func (s *Service) recordBlockedSnapshotAttempt(ctx context.Context, target Target, routeMeta routeContext, rawURL string) {
	pageInfo := BuildPageInfo(rawURL, nil, "", nil, false)
	callArgs, _ := json.Marshal(map[string]any{"url": pageInfo.URL})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      "browser_snapshot",
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: true}
	if s.audit != nil {
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
	} else {
		s.recordPolicyMetric(ctx, pageInfo.Classify(call, ann), ports.PolicyOutcomeDeny, "hard_block")
	}
	s.emitLog(ctx, target, "browser_snapshot", routeMeta, pageInfo.Classify(call, ann), "blocked")
	s.recordToolMetric(ctx, "blocked")
}

func (s *Service) recordAuditRow(
	ctx context.Context,
	accountID string,
	target Target,
	routeMeta routeContext,
	pageInfo PageInfo,
	call ports.ToolCall,
	decision ports.PolicyDecision,
	approvalID string,
	approvalAnswer ports.ApprovalAnswerKind,
	outcome string,
) (string, error) {
	if s.audit == nil {
		return "", fmt.Errorf("%w: audit recorder is not configured", ErrAuditUnavailable)
	}
	actor := ""
	if strings.TrimSpace(target.BotID) != "" {
		actor = "bot:" + strings.TrimSpace(target.BotID)
	}
	return s.audit.Record(ctx, AuditEntry{
		AccountID:      accountID,
		BotID:          strings.TrimSpace(target.BotID),
		ConversationID: strings.TrimSpace(target.ConversationID),
		RunID:          strings.TrimSpace(target.RunID),
		Actor:          actor,
		Origin:         strings.TrimSpace(target.Origin),
		CallID:         strings.TrimSpace(call.ID),
		ToolName:       call.Name,
		Kind:           decision.Kind,
		Decision:       decision,
		ApprovalID:     approvalID,
		ApprovalAnswer: approvalAnswer,
		Target:         firstNonEmpty(pageInfo.URL, pageInfo.URLPath),
		BrowserBackend: routeMeta.backendKind,
		BrowserTier:    routeMeta.tier,
		RoutingMode:    routeMeta.routingMode,
		Outcome:        outcome,
		At:             s.clock.Now().UTC(),
	})
}

type refPressSession interface {
	PressRef(ctx context.Context, ref, key string) error
}

type executionPlan struct {
	sess         ports.BrowserSession
	cdpRunner    snapshot.CDPRunner
	routeMeta    routeContext
	needsOpen    bool
	openDecision ports.RouteDecision
	targetID     string
	refBrowserID string
}

func fallbackRouteMeta(target Target) routeContext {
	if target.RouteDecision != nil {
		dec := *target.RouteDecision
		rm := routeContext{
			backendKind: dec.BackendKind,
			tier:        dec.Tier,
			routingMode: dec.Mode,
			decision:    &dec,
		}
		if rm.tier == "" && rm.backendKind != "" {
			rm.tier = rm.backendKind.DefaultTier()
		}
		if rm.routingMode == "" {
			rm.routingMode = firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto)
		}
		return rm
	}
	if target.BrowserSession != nil {
		kind := target.BrowserSession.BackendKind()
		return routeContext{
			backendKind: kind,
			tier:        kind.DefaultTier(),
			routingMode: firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto),
		}
	}
	if target.CDPSession != nil {
		return routeContext{
			backendKind: ports.BrowserBackendBoxChromeDP,
			tier:        ports.BrowserBackendBoxChromeDP.DefaultTier(),
			routingMode: firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto),
		}
	}
	return routeContext{
		backendKind: target.PreferredBackend,
		tier:        target.PreferredBackend.DefaultTier(),
		routingMode: firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto),
	}
}

// planExecutionTarget resolves routing metadata and inspects ALREADY-OPEN
// sessions without ever opening a new backend session. New sessions are opened
// strictly later in acquireExecutionTarget after blocklist, ref validation,
// policy.Decide, approvals, and pre-dispatch audit all succeed.
func (s *Service) planExecutionTarget(ctx context.Context, target Target, actionURL string) (executionPlan, error) {
	targetID := target.browserID()

	if target.RouteDecision != nil {
		dec := *target.RouteDecision
		rm := routeContext{
			backendKind: dec.BackendKind,
			tier:        dec.Tier,
			routingMode: dec.Mode,
			decision:    &dec,
		}
		if rm.tier == "" && rm.backendKind != "" {
			rm.tier = rm.backendKind.DefaultTier()
		}
		if rm.routingMode == "" {
			rm.routingMode = firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto)
		}
		if target.BrowserSession != nil {
			if rm.backendKind == "" {
				rm.backendKind = target.BrowserSession.BackendKind()
				if rm.tier == "" {
					rm.tier = rm.backendKind.DefaultTier()
				}
			}
			s.bindBrowserAlias(targetID, target.BrowserSession.ID())
			return executionPlan{
				sess:         target.BrowserSession,
				routeMeta:    rm,
				targetID:     targetID,
				refBrowserID: sessionRefBrowserID(target.BrowserSession, nil, targetID),
			}, nil
		}
		if target.CDPSession != nil && (rm.backendKind == "" || rm.backendKind == ports.BrowserBackendBoxChromeDP) {
			rm.backendKind = ports.BrowserBackendBoxChromeDP
			if rm.tier == "" {
				rm.tier = ports.BrowserBackendBoxChromeDP.DefaultTier()
			}
			s.bindBrowserAlias(targetID, target.CDPSession.ID())
			return executionPlan{
				cdpRunner:    target.CDPSession,
				routeMeta:    rm,
				targetID:     targetID,
				refBrowserID: sessionRefBrowserID(nil, target.CDPSession, targetID),
			}, nil
		}
		if existing := s.findCachedSession(targetID, dec); existing != nil {
			rm.backendKind = existing.BackendKind()
			rm.tier = rm.backendKind.DefaultTier()
			s.bindBrowserAlias(targetID, existing.ID())
			return executionPlan{
				sess:         existing,
				routeMeta:    rm,
				targetID:     targetID,
				refBrowserID: sessionRefBrowserID(existing, nil, targetID),
			}, nil
		}
		return executionPlan{
			routeMeta:    rm,
			needsOpen:    true,
			openDecision: dec,
			targetID:     targetID,
			refBrowserID: s.resolveEffectiveBrowserID(targetID),
		}, nil
	}

	if s.router != nil {
		hostOnline := true
		if target.HostOnline != nil {
			hostOnline = *target.HostOnline
		}
		accountID := strings.TrimSpace(target.AccountID)
		if accountID == "" {
			if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
				accountID = ctxAcct
			}
		}
		preferred := target.PreferredBackend
		if preferred == "" && target.BrowserSession != nil {
			preferred = target.BrowserSession.BackendKind()
		}
		dec, err := s.router.Resolve(ctx, ports.RouteRequest{
			AccountID:        accountID,
			BotID:            strings.TrimSpace(target.BotID),
			URL:              strings.TrimSpace(actionURL),
			RunOrigin:        strings.TrimSpace(target.Origin),
			Placement:        strings.TrimSpace(target.Placement),
			HostOnline:       hostOnline,
			PreferredBackend: preferred,
		})
		if err != nil {
			return executionPlan{
				routeMeta:    fallbackRouteMeta(target),
				targetID:     targetID,
				refBrowserID: s.resolveEffectiveBrowserID(targetID),
			}, err
		}
		rm := routeContext{
			backendKind: dec.BackendKind,
			tier:        dec.Tier,
			routingMode: dec.Mode,
			decision:    &dec,
		}
		if rm.tier == "" && rm.backendKind != "" {
			rm.tier = rm.backendKind.DefaultTier()
		}
		if rm.routingMode == "" {
			rm.routingMode = firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto)
		}
		if target.BrowserSession != nil {
			if rm.backendKind == "" {
				rm.backendKind = target.BrowserSession.BackendKind()
			}
			if rm.tier == "" {
				rm.tier = rm.backendKind.DefaultTier()
			}
			s.bindBrowserAlias(targetID, target.BrowserSession.ID())
			return executionPlan{
				sess:         target.BrowserSession,
				routeMeta:    rm,
				targetID:     targetID,
				refBrowserID: sessionRefBrowserID(target.BrowserSession, nil, targetID),
			}, nil
		}
		if target.CDPSession != nil && (rm.backendKind == "" || rm.backendKind == ports.BrowserBackendBoxChromeDP) {
			rm.backendKind = ports.BrowserBackendBoxChromeDP
			if rm.tier == "" {
				rm.tier = ports.BrowserBackendBoxChromeDP.DefaultTier()
			}
			s.bindBrowserAlias(targetID, target.CDPSession.ID())
			return executionPlan{
				cdpRunner:    target.CDPSession,
				routeMeta:    rm,
				targetID:     targetID,
				refBrowserID: sessionRefBrowserID(nil, target.CDPSession, targetID),
			}, nil
		}
		if existing := s.findCachedSession(targetID, dec); existing != nil {
			rm.backendKind = existing.BackendKind()
			rm.tier = rm.backendKind.DefaultTier()
			s.bindBrowserAlias(targetID, existing.ID())
			return executionPlan{
				sess:         existing,
				routeMeta:    rm,
				targetID:     targetID,
				refBrowserID: sessionRefBrowserID(existing, nil, targetID),
			}, nil
		}
		return executionPlan{
			routeMeta:    rm,
			needsOpen:    true,
			openDecision: dec,
			targetID:     targetID,
			refBrowserID: s.resolveEffectiveBrowserID(targetID),
		}, nil
	}

	if target.BrowserSession != nil {
		kind := target.BrowserSession.BackendKind()
		s.bindBrowserAlias(targetID, target.BrowserSession.ID())
		return executionPlan{
			sess: target.BrowserSession,
			routeMeta: routeContext{
				backendKind: kind,
				tier:        kind.DefaultTier(),
				routingMode: firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto),
			},
			targetID:     targetID,
			refBrowserID: sessionRefBrowserID(target.BrowserSession, nil, targetID),
		}, nil
	}

	if target.CDPSession != nil {
		s.bindBrowserAlias(targetID, target.CDPSession.ID())
		return executionPlan{
			cdpRunner: target.CDPSession,
			routeMeta: routeContext{
				backendKind: ports.BrowserBackendBoxChromeDP,
				tier:        ports.BrowserBackendBoxChromeDP.DefaultTier(),
				routingMode: firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto),
			},
			targetID:     targetID,
			refBrowserID: sessionRefBrowserID(nil, target.CDPSession, targetID),
		}, nil
	}

	return executionPlan{targetID: targetID, refBrowserID: targetID}, ErrNoBrowserTarget
}

// acquireExecutionTarget returns the ready session/CDP runner for plan, opening
// a new backend session on demand ONLY when plan.needsOpen is true (strictly
// after blocklist, ref validation, policy.Decide, and pre-dispatch audit passed).
func (s *Service) acquireExecutionTarget(
	ctx context.Context,
	target Target,
	plan executionPlan,
	actionURL string,
) (ports.BrowserSession, snapshot.CDPRunner, routeContext, string, error) {
	if !plan.needsOpen {
		return plan.sess, plan.cdpRunner, plan.routeMeta, plan.refBrowserID, nil
	}
	sess, err := s.openOrGetSession(ctx, target, plan.openDecision, actionURL)
	if err != nil {
		return nil, nil, plan.routeMeta, plan.refBrowserID, err
	}
	rm := plan.routeMeta
	rm.backendKind = sess.BackendKind()
	rm.tier = rm.backendKind.DefaultTier()
	refID := sessionRefBrowserID(sess, nil, plan.targetID)
	return sess, nil, rm, refID, nil
}

func (s *Service) findCachedSession(browserID string, dec ports.RouteDecision) ports.BrowserSession {
	order := buildBackendTryOrder(dec)
	if len(order) == 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, kind := range order {
		if existing, ok := s.sessions[sessionCacheKey(browserID, kind)]; ok && existing != nil {
			return existing
		}
	}
	return nil
}

func (s *Service) openOrGetSession(ctx context.Context, target Target, dec ports.RouteDecision, actionURL string) (ports.BrowserSession, error) {
	browserID := target.browserID()
	order := buildBackendTryOrder(dec)
	if len(order) == 0 {
		return nil, ErrNoBrowserTarget
	}

	originURL := firstNonEmpty(actionURL, target.CurrentURL)
	siteOrigin := extractOrigin(originURL)
	openTarget := target
	if originURL != "" {
		openTarget.CurrentURL = originURL
	}

	var lastErr error
	for _, kind := range order {
		key := sessionCacheKey(browserID, kind)
		s.mu.RLock()
		existing, ok := s.sessions[key]
		genBefore := s.deleteGen[browserID]
		s.mu.RUnlock()
		if ok && existing != nil {
			s.bindBrowserAlias(browserID, existing.ID())
			return existing, nil
		}

		tryDec := dec
		tryDec.BackendKind = kind
		if tryDec.Tier == "" {
			tryDec.Tier = kind.DefaultTier()
		}

		var (
			sess ports.BrowserSession
			err  error
		)
		if s.sessionOpener != nil {
			sess, err = s.sessionOpener(ctx, tryDec, openTarget)
		} else if backend, ok := s.backends[kind]; ok && backend != nil {
			sess, err = backend.Open(ctx, ports.BrowserOpenRequest{
				AccountID:         target.AccountID,
				BotID:             target.BotID,
				RunID:             target.RunID,
				BackendID:         dec.BackendID,
				SiteOrigin:        siteOrigin,
				PersistentContext: dec.PersistentContext,
				StickyProxy:       dec.StickyProxy,
				ProxyCountry:      dec.ProxyCountry,
				SnapshotFirst:     dec.SnapshotFirst,
				ScreenshotMode:    dec.ScreenshotMode,
			})
		} else {
			err = fmt.Errorf("%w: backend %q is not registered", ports.ErrBackendUnavailable, kind)
		}

		if err == nil && sess != nil {
			s.mu.Lock()
			// If DeleteBrowser ran concurrently while Open was in flight,
			// close the newly opened session instead of storing a zombie.
			if s.deleteGen[browserID] != genBefore {
				s.mu.Unlock()
				_ = sess.Close()
				return nil, ports.ErrBrowserSessionClosed
			}
			// If another goroutine won the race and already installed a session,
			// close our duplicate and return the winner.
			if winner, exists := s.sessions[key]; exists && winner != nil {
				purgeIDs := s.bindBrowserAliasLocked(browserID, winner.ID())
				s.mu.Unlock()
				for _, id := range purgeIDs {
					s.snapshots.DeleteBrowser(id)
				}
				_ = sess.Close()
				return winner, nil
			}
			s.sessions[key] = sess
			purgeIDs := s.bindBrowserAliasLocked(browserID, sess.ID())
			s.mu.Unlock()
			for _, id := range purgeIDs {
				s.snapshots.DeleteBrowser(id)
			}
			return sess, nil
		}
		lastErr = err
		// Never fail over out of local_only into cloud backends.
		if dec.Mode == ports.BrowserRoutingModeLocalOnly {
			break
		}
	}

	if lastErr == nil {
		return nil, ErrNoBrowserTarget
	}
	return nil, lastErr
}

func (s *Service) bindBrowserAlias(targetID, concreteID string) {
	tid := normalizeBrowserID(targetID)
	cid := strings.TrimSpace(concreteID)
	if cid == "" {
		return
	}
	cid = normalizeBrowserID(cid)
	s.mu.Lock()
	purgeIDs := s.bindBrowserAliasLocked(tid, cid)
	s.mu.Unlock()
	for _, id := range purgeIDs {
		s.snapshots.DeleteBrowser(id)
	}
}

func (s *Service) bindBrowserAliasLocked(targetID, concreteID string) []string {
	tid := normalizeBrowserID(targetID)
	cid := strings.TrimSpace(concreteID)
	if cid == "" {
		return nil
	}
	cid = normalizeBrowserID(cid)

	prevCID := s.activeSessionID[tid]
	prevTID := s.sessionToTargetID[cid]
	if prevCID == cid && prevTID == tid {
		// Already cleanly bound 1-to-1 to this exact concrete session.
		return nil
	}

	var purgeIDs []string
	addPurge := func(id string) {
		if id == "" || id == cid {
			return
		}
		if !slices.Contains(purgeIDs, id) {
			purgeIDs = append(purgeIDs, id)
		}
	}

	// Unbind any concrete session previously owned by tid.
	if prevCID != "" && prevCID != cid {
		if s.sessionToTargetID[prevCID] == tid {
			delete(s.sessionToTargetID, prevCID)
		}
	}

	// Unbind any logical target that previously owned cid and purge its stale
	// state and snapshot refs so prevTID cannot retain refs/PageInfo for cid.
	// Guard prevTID != cid so aliasing a logical tid onto a previously
	// self-keyed concrete session cid preserves cid's canonical state and refs.
	if prevTID != "" && prevTID != tid {
		if s.activeSessionID[prevTID] == cid {
			delete(s.activeSessionID, prevTID)
		}
		if prevTID != cid {
			delete(s.states, prevTID)
			addPurge(prevTID)
		}
	}

	// Record strict 1-to-1 concrete session ownership (including self-keyed
	// tid == cid so any later rebinding to a different concrete session is
	// always detected).
	s.activeSessionID[tid] = cid
	s.sessionToTargetID[cid] = tid

	if tid == cid {
		// If tid previously pointed to a different concrete session, purge any
		// stale logical state/refs stored under tid before starting self-keyed.
		if prevCID != "" && prevCID != cid {
			delete(s.states, tid)
			if !slices.Contains(purgeIDs, tid) {
				purgeIDs = append(purgeIDs, tid)
			}
		}
		return purgeIDs
	}

	// tid != cid: never clone potentially stale logical state from tid onto a
	// newly bound concrete session cid, and purge any prior snapshot refs under
	// tid; mirror authoritative state only from cid -> tid when present.
	delete(s.states, tid)
	addPurge(tid)
	if cState := s.states[cid]; cState != nil {
		s.states[tid] = cloneBrowserState(cState)
	}
	return purgeIDs
}

func cloneBrowserState(src *browserState) *browserState {
	if src == nil {
		return nil
	}
	cp := &browserState{
		currentURL:  src.currentURL,
		title:       src.title,
		fieldNames:  slices.Clone(src.fieldNames),
		backendKind: src.backendKind,
		tier:        src.tier,
		routingMode: src.routingMode,
	}
	if len(src.nativeRefs) > 0 {
		cp.nativeRefs = make(map[string]string, len(src.nativeRefs))
		for k, v := range src.nativeRefs {
			cp.nativeRefs[k] = v
		}
	}
	return cp
}

func (s *Service) relatedBrowserIDsLocked(id string) []string {
	norm := normalizeBrowserID(id)
	out := []string{norm}
	if tid, ok := s.sessionToTargetID[norm]; ok && tid != "" && tid != norm && s.activeSessionID[tid] == norm {
		out = append(out, tid)
		return out
	}
	if cid, ok := s.activeSessionID[norm]; ok && cid != "" && cid != norm {
		out = append(out, cid)
	}
	return out
}

func (s *Service) resolveEffectiveBrowserID(targetID string) string {
	tid := normalizeBrowserID(targetID)
	s.mu.RLock()
	active := s.activeSessionID[tid]
	s.mu.RUnlock()
	if active != "" {
		return active
	}
	return tid
}

func (s *Service) invalidateAllRefs(browserID string) {
	s.mu.RLock()
	ids := s.relatedBrowserIDsLocked(browserID)
	s.mu.RUnlock()
	for _, id := range ids {
		s.snapshots.Refs(id).InvalidateAll()
	}
}

func (s *Service) clearCachedPageState(browserID string) {
	s.mu.Lock()
	for _, id := range s.relatedBrowserIDsLocked(browserID) {
		if st, ok := s.states[id]; ok && st != nil {
			st.currentURL = ""
			st.title = ""
			st.fieldNames = nil
			st.nativeRefs = nil
		}
	}
	s.mu.Unlock()
}

func (s *Service) abortBlockedNavigation(sess ports.BrowserSession, cdpRunner snapshot.CDPRunner) {
	if sess != nil {
		// Always close the session (whether router-opened or caller-supplied)
		// and purge cached state + refs so no session ever remains open on a
		// blocked sensitive/metadata redirect (ports.IsSensitiveBrowserURL
		// rejects about: URLs, so navigating to about:blank would fail).
		sessID := normalizeBrowserID(sess.ID())
		s.mu.Lock()
		ids := s.relatedBrowserIDsLocked(sessID)
		for k, cached := range s.sessions {
			if cached == sess {
				delete(s.sessions, k)
			}
		}
		for _, rel := range ids {
			s.deleteGen[rel]++
			delete(s.states, rel)
			if s.activeSessionID[rel] == sessID || rel == sessID {
				delete(s.activeSessionID, rel)
			}
			delete(s.sessionToTargetID, rel)
		}
		s.mu.Unlock()

		_ = sess.Close()
		for _, rel := range ids {
			s.snapshots.DeleteBrowser(rel)
		}
		return
	}
	if cdpRunner != nil {
		cdpID := normalizeBrowserID(cdpRunner.ID())
		s.mu.Lock()
		ids := s.relatedBrowserIDsLocked(cdpID)
		for _, rel := range ids {
			s.deleteGen[rel]++
			delete(s.states, rel)
			if s.activeSessionID[rel] == cdpID || rel == cdpID {
				delete(s.activeSessionID, rel)
			}
			delete(s.sessionToTargetID, rel)
		}
		s.mu.Unlock()

		abortCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = cdpRunner.RunContext(abortCtx, chromedp.Navigate("about:blank"))
		for _, rel := range ids {
			s.snapshots.DeleteBrowser(rel)
		}
	}
}

func buildBackendTryOrder(dec ports.RouteDecision) []ports.BrowserBackendKind {
	var order []ports.BrowserBackendKind
	seen := make(map[ports.BrowserBackendKind]struct{})
	add := func(k ports.BrowserBackendKind) {
		if k == "" {
			return
		}
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		order = append(order, k)
	}
	add(dec.BackendKind)
	for _, fb := range dec.FallbackOrder {
		add(fb)
	}
	return order
}

func sessionCacheKey(browserID string, kind ports.BrowserBackendKind) string {
	return normalizeBrowserID(browserID) + "::" + string(kind)
}

func (s *Service) resolveLiveRef(browserID, rawRef string) (snapshot.RefTarget, error) {
	s.mu.RLock()
	candidates := s.relatedBrowserIDsLocked(browserID)
	s.mu.RUnlock()

	var firstErr error
	for _, cid := range candidates {
		store := s.snapshots.Refs(cid)
		rt, err := store.Resolve(rawRef)
		if err == nil {
			return rt, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}

	// Only allow live native-ref aliasing for non-canonical refs explicitly present
	// in the latest snapshot (for example fixture scripts referencing a backend's
	// live element ref). The mapped canonical ref is STILL resolved via RefStore
	// so navigation or DOM removal always returns stale_ref.
	trimmed := strings.TrimSpace(rawRef)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	trimmed = strings.TrimSpace(trimmed)
	if trimmed != "" && !isCanonicalRef(trimmed) {
		for _, cid := range candidates {
			s.mu.RLock()
			st := s.states[cid]
			var canonical string
			if st != nil && st.nativeRefs != nil {
				canonical = st.nativeRefs[trimmed]
			}
			s.mu.RUnlock()
			if canonical != "" {
				if rt, err := s.snapshots.Refs(cid).Resolve(canonical); err == nil {
					return rt, nil
				}
			}
		}
	}
	return snapshot.RefTarget{}, firstErr
}

func isCanonicalRef(norm string) bool {
	if len(norm) < 2 || norm[0] != 'e' {
		return false
	}
	for i := 1; i < len(norm); i++ {
		if norm[i] < '0' || norm[i] > '9' {
			return false
		}
	}
	return true
}

func backendDispatchRef(rt snapshot.RefTarget) string {
	if strings.TrimSpace(rt.NativeRef) != "" {
		return strings.TrimSpace(rt.NativeRef)
	}
	return rt.Ref
}

func staleRefFromBackend(ref string, cause error) error {
	return &snapshot.StaleRefError{
		Code:    snapshot.StaleRefCode,
		Ref:     snapshot.NormalizeRef(ref),
		Reason:  "backend_unknown_ref",
		Message: fmt.Sprintf("%s: element [%s] is no longer present in the live page; call browser_snapshot to refresh element refs before retrying", snapshot.StaleRefCode, snapshot.NormalizeRef(ref)),
	}
}

func (s *Service) cachedPageContext(browserID, overrideURL string) (string, []string) {
	s.mu.RLock()
	var cachedURL string
	var fields []string
	for _, cid := range s.relatedBrowserIDsLocked(browserID) {
		st := s.states[cid]
		if st == nil {
			continue
		}
		if cachedURL == "" && st.currentURL != "" {
			cachedURL = st.currentURL
		}
		if len(fields) == 0 && len(st.fieldNames) > 0 {
			fields = slices.Clone(st.fieldNames)
		}
		if cachedURL != "" && len(fields) > 0 {
			break
		}
	}
	s.mu.RUnlock()

	if strings.TrimSpace(overrideURL) != "" {
		return strings.TrimSpace(overrideURL), fields
	}
	return cachedURL, fields
}

func (s *Service) updateNavigationState(browserID, cleanURL, title string, routeMeta routeContext) {
	id := normalizeBrowserID(browserID)
	s.mu.Lock()
	for _, key := range s.relatedBrowserIDsLocked(id) {
		st := s.getOrCreateStateLocked(key)
		if cleanURL != "" {
			st.currentURL = cleanURL
		}
		st.title = title
		st.fieldNames = nil
		st.nativeRefs = nil
		if routeMeta.backendKind != "" {
			st.backendKind = routeMeta.backendKind
		}
		if routeMeta.tier != "" {
			st.tier = routeMeta.tier
		}
		if routeMeta.routingMode != "" {
			st.routingMode = routeMeta.routingMode
		}
	}
	s.mu.Unlock()
}

func (s *Service) getOrCreateStateLocked(id string) *browserState {
	st, ok := s.states[id]
	if !ok {
		st = &browserState{}
		s.states[id] = st
	}
	return st
}

func (s *Service) buildRefHint(browserID, action string) string {
	live := s.snapshots.Refs(browserID).LiveCount()
	if live == 0 {
		return fmt.Sprintf("no live refs cached after %s; call browser_snapshot to obtain fresh element refs", action)
	}
	return fmt.Sprintf("%d live ref(s) cached; call browser_snapshot if the page changed after %s", live, action)
}

func (s *Service) recordBrowserTaint(target Target, backend ports.BrowserBackendKind, toolName string) {
	if s.taintTracker == nil || strings.TrimSpace(target.RunID) == "" {
		return
	}
	_, _ = s.taintTracker.RecordToolResult(context.Background(), taint.ToolObservation{
		AccountID:      strings.TrimSpace(target.AccountID),
		BotID:          strings.TrimSpace(target.BotID),
		RunID:          strings.TrimSpace(target.RunID),
		ToolName:       toolName,
		BrowserBackend: string(backend),
		Source:         taint.SourceBrowser,
		Untrusted:      true,
	})
}

func (s *Service) emitLog(
	ctx context.Context,
	target Target,
	action string,
	routeMeta routeContext,
	kind ports.ActionKind,
	outcome string,
) {
	if span := trace.SpanFromContext(ctx); span != nil {
		span.SetAttributes(
			attribute.String("action", action),
			attribute.String("outcome", outcome),
			attribute.String("browser_backend", string(routeMeta.backendKind)),
			attribute.String("browser_tier", string(routeMeta.tier)),
			attribute.String("routing_mode", string(routeMeta.routingMode)),
		)
		if outcome == "ok" {
			span.SetStatus(codes.Ok, "ok")
		} else {
			span.SetStatus(codes.Error, outcome)
		}
	}
	if s.logger == nil {
		return
	}
	accountID := strings.TrimSpace(target.AccountID)
	if accountID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			accountID = ctxAcct
		}
	}
	s.logger.InfoContext(ctx, actionsLogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", strings.TrimSpace(target.BotID)),
		slog.String("run_id", strings.TrimSpace(target.RunID)),
		slog.String("action", action),
		slog.String("action_kind", string(kind)),
		slog.String("browser_backend", string(routeMeta.backendKind)),
		slog.String("browser_tier", string(routeMeta.tier)),
		slog.String("routing_mode", string(routeMeta.routingMode)),
		slog.String("outcome", outcome),
	)
}

func (s *Service) recordToolMetric(ctx context.Context, outcome string) {
	if s.instruments == nil {
		return
	}
	s.instruments.ToolCalls.Add(ctx, 1,
		attribute.String("tool_class", string(loop.ToolClassBuiltin)),
		attribute.String("outcome", outcome),
	)
}

type decisionMetricsReporter interface {
	DecisionMetricsInstrumented() bool
}

var (
	policyEnginePtrType = reflect.TypeOf((*policyengine.Engine)(nil))
	taintGuardPtrType   = reflect.TypeOf((*taint.Guard)(nil))
)

// detectPolicyDecisionMetrics reports whether p (or an inner policy wrapped by
// *taint.Guard or a decorator) has a live hugo.policy.decisions counter wired,
// and whether *taint.Guard sits in the chain (so taint-guard short-circuits
// that bypass inner.Decide still emit one decision metric).
func detectPolicyDecisionMetrics(p ports.Policy) (emitsMetrics bool, isTaintGuard bool) {
	if p == nil {
		return false, false
	}
	visited := make(map[uintptr]struct{})
	var walk func(v reflect.Value, depth int) (bool, bool)
	walk = func(v reflect.Value, depth int) (bool, bool) {
		if !v.IsValid() || depth > 8 {
			return false, false
		}
		for v.Kind() == reflect.Interface {
			if v.IsNil() {
				return false, false
			}
			v = v.Elem()
		}

		guardHere := v.Type() == taintGuardPtrType
		if v.Type() == policyEnginePtrType {
			if v.IsNil() {
				return false, false
			}
			dc := v.Elem().FieldByName("decisionsCounter")
			return dc.IsValid() && !dc.IsZero(), false
		}
		if v.CanInterface() {
			if rep, ok := v.Interface().(decisionMetricsReporter); ok {
				return rep.DecisionMetricsInstrumented(), guardHere
			}
		}

		if v.Kind() == reflect.Pointer {
			if v.IsNil() {
				return false, guardHere
			}
			ptr := v.Pointer()
			if _, seen := visited[ptr]; seen {
				return false, guardHere
			}
			visited[ptr] = struct{}{}
			v = v.Elem()
		}
		if v.Kind() != reflect.Struct {
			return false, guardHere
		}
		for _, fieldName := range []string{"inner", "Inner", "policy", "Policy", "delegate", "Delegate", "wrapped", "Wrapped"} {
			if f := v.FieldByName(fieldName); f.IsValid() {
				if e, g := walk(f, depth+1); e || g {
					return e, guardHere || g
				}
			}
		}
		return false, guardHere
	}
	return walk(reflect.ValueOf(p), 0)
}

func (s *Service) recordPolicyMetric(ctx context.Context, kind ports.ActionKind, outcome ports.PolicyOutcome, step string) {
	if s.instruments == nil {
		return
	}
	outcomeAttr := string(outcome)
	if outcomeAttr == "" {
		outcomeAttr = "unset"
	}
	kindAttr := string(kind)
	if kindAttr == "" {
		kindAttr = "unknown"
	}
	stepAttr := strings.TrimSpace(step)
	if stepAttr == "" {
		stepAttr = "unknown"
	}
	s.instruments.PolicyDecisions.Add(ctx, 1,
		attribute.String("outcome", outcomeAttr),
		attribute.String("kind", kindAttr),
		attribute.String("step", stepAttr),
	)
}

func (s *Service) deriveTimeout(ctx context.Context, override time.Duration) (context.Context, context.CancelFunc) {
	d := override
	if d <= 0 {
		d = s.actionTimeout
	}
	return context.WithTimeout(ctx, d)
}

func (s *Service) scrubError(err error) error {
	return s.scrubErrorWith(err, "")
}

func (s *Service) scrubErrorWith(err error, extraSecret string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if extraSecret != "" {
		msg = scrubSecretVariants(msg, extraSecret)
	}
	if s.scrubber != nil {
		msg = s.scrubber.ScrubString(msg)
	}
	msg = snapshot.SanitizeForEventLog(msg)
	if msg == err.Error() {
		return err
	}
	return errors.New(msg)
}

// scrubSecretVariants strips raw, URL-encoded, base64-encoded, and JSON-escaped
// representations of secret from msg even when no external SecretScrubber is
// attached.
func scrubSecretVariants(msg, secret string) string {
	if msg == "" || secret == "" {
		return msg
	}
	rawBytes := []byte(secret)
	seen := make(map[string]struct{}, 10)
	variants := make([]string, 0, 10)
	add := func(v string) {
		if v == "" {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
		variants = append(variants, v)
	}

	add(secret)
	add(url.QueryEscape(secret))
	add(url.PathEscape(secret))
	add(base64.StdEncoding.EncodeToString(rawBytes))
	add(base64.RawStdEncoding.EncodeToString(rawBytes))
	add(base64.URLEncoding.EncodeToString(rawBytes))
	add(base64.RawURLEncoding.EncodeToString(rawBytes))

	if escaped, err := json.Marshal(secret); err == nil && len(escaped) >= 2 {
		add(string(escaped[1 : len(escaped)-1]))
	}
	var noHTML bytes.Buffer
	enc := json.NewEncoder(&noHTML)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(secret); err == nil {
		s := strings.TrimSpace(noHTML.String())
		if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
			add(s[1 : len(s)-1])
		}
	}

	// Replace longest variants first so partial substrings cannot leave fragments.
	sort.Slice(variants, func(i, j int) bool {
		return len(variants[i]) > len(variants[j])
	})
	for _, v := range variants {
		if strings.Contains(msg, v) {
			msg = strings.ReplaceAll(msg, v, "[REDACTED]")
		}
	}
	return msg
}

// --- Daemon-side vault secret resolution ---

type secretRefSpec struct {
	canonicalRef string // e.g. "secret:crm_password", "vault:crm_password"
	scheme       string // "secret" or "vault" only (tenant/bot/origin-scoped)
	name         string
	field        string
}

func parseTypeSecretSpec(req TypeRequest) (secretRefSpec, bool, error) {
	if raw := strings.TrimSpace(req.SecretRef); raw != "" {
		spec, err := parseSecretRefToken(raw)
		return spec, true, err
	}
	if raw := strings.TrimSpace(req.Secret); raw != "" {
		spec, err := parseSecretRefToken(raw)
		return spec, true, err
	}
	if spec, ok, err := parseSecretPlaceholder(req.Text); ok || err != nil {
		return spec, ok, err
	}
	return secretRefSpec{}, false, nil
}

func parseSecretPlaceholder(raw string) (secretRefSpec, bool, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return secretRefSpec{}, false, nil
	}
	// Support `{{secret: name}}` (policy.Engine canonical) and `{secret: name}` (CR-007).
	var inner string
	switch {
	case strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}"):
		inner = strings.TrimSpace(trimmed[2 : len(trimmed)-2])
	case strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}"):
		inner = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	default:
		lower := strings.ToLower(trimmed)
		// Explicitly reject unscoped platform secret schemes (`env:`, `gsm:`, `keychain:`)
		// so model-driven browser_type can NEVER read or type platform secrets.
		for _, blocked := range []string{"keychain:", "gsm:", "env:"} {
			if strings.HasPrefix(lower, blocked) {
				return secretRefSpec{}, true, fmt.Errorf("%w: scheme %q is not allowed in browser_type; use a tenant-scoped vault credential reference (`secret:<name>` or `vault:<name>`)", ports.ErrInvalidSecretRef, strings.TrimSuffix(blocked, ":"))
			}
		}
		for _, pfx := range []string{"vault:", "secret:"} {
			if strings.HasPrefix(lower, pfx) {
				spec, err := parseSecretRefToken(trimmed)
				return spec, true, err
			}
		}
		return secretRefSpec{}, false, nil
	}

	prefix, rest, ok := strings.Cut(inner, ":")
	if !ok || !strings.EqualFold(strings.TrimSpace(prefix), "secret") {
		return secretRefSpec{}, false, nil
	}
	spec, err := parseSecretRefToken(strings.TrimSpace(rest))
	return spec, true, err
}

func parseSecretRefToken(raw string) (secretRefSpec, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return secretRefSpec{}, ports.ErrInvalidSecretRef
	}
	// Unwrap `{secret: ...}` or `{{secret: ...}}` if passed inside req.Secret / req.SecretRef.
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		if spec, ok, err := parseSecretPlaceholder(trimmed); ok || err != nil {
			return spec, err
		}
		return secretRefSpec{}, ports.ErrInvalidSecretRef
	}

	if schemeRaw, key, hasColon := strings.Cut(trimmed, ":"); hasColon {
		scheme := strings.ToLower(strings.TrimSpace(schemeRaw))
		key = strings.TrimSpace(key)
		switch scheme {
		case "vault":
			if err := validateSecretKey(key); err != nil {
				return secretRefSpec{}, err
			}
			name, field := splitVaultField(key)
			return secretRefSpec{
				canonicalRef: "vault:" + key,
				scheme:       "vault",
				name:         name,
				field:        field,
			}, nil
		case "secret":
			if err := validateSecretKey(key); err != nil {
				return secretRefSpec{}, err
			}
			name, field := splitVaultField(key)
			return secretRefSpec{
				canonicalRef: "secret:" + key,
				scheme:       "secret",
				name:         name,
				field:        field,
			}, nil
		default:
			// Reject unscoped platform schemes (`env:`, `gsm:`, `keychain:`) and unknown schemes.
			return secretRefSpec{}, fmt.Errorf("%w: unsupported or disallowed secret scheme %q in browser_type", ports.ErrInvalidSecretRef, scheme)
		}
	}

	if err := validateSecretKey(trimmed); err != nil {
		return secretRefSpec{}, err
	}
	name, field := splitVaultField(trimmed)
	return secretRefSpec{
		canonicalRef: "secret:" + trimmed,
		scheme:       "secret",
		name:         name,
		field:        field,
	}, nil
}

func validateSecretKey(key string) error {
	if key == "" {
		return ports.ErrInvalidSecretRef
	}
	for _, r := range key {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return ports.ErrInvalidSecretRef
		}
	}
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." {
			return ports.ErrInvalidSecretRef
		}
	}
	return nil
}

func splitVaultField(key string) (name, field string) {
	if idx := strings.LastIndex(key, "."); idx > 0 && idx < len(key)-1 {
		cand := strings.ToLower(key[idx+1:])
		switch cand {
		case "password", "username", "secret", "token", "api_key", "value", "totp_seed":
			return key[:idx], cand
		}
	}
	return key, ""
}

// resolveDaemonSecret resolves a model-requested secret reference STRICTLY
// through tenant-, bot-grant-, and site-pattern-scoped CredentialVault
// (`Vault.ResolveForAction`). It NEVER falls back to unscoped platform
// `ports.Secrets` (`env:`, `gsm:`, `keychain:`) and NEVER suppresses
// `ports.ErrCredentialGrantDenied` (which wraps `ports.ErrNotFound`).
func (s *Service) resolveDaemonSecret(ctx context.Context, target Target, currentURL string, spec secretRefSpec) (string, error) {
	switch spec.scheme {
	case "vault", "secret":
		if s.vault == nil {
			return "", ErrSecretResolverUnavailable
		}
		return s.resolveFromVault(ctx, target, currentURL, spec)
	default:
		return "", ports.ErrInvalidSecretRef
	}
}

func (s *Service) resolveFromVault(ctx context.Context, target Target, currentURL string, spec secretRefSpec) (string, error) {
	vaultCtx := ctx
	if _, ok := ports.AccountFromContext(vaultCtx); !ok && strings.TrimSpace(target.AccountID) != "" {
		vaultCtx = ports.WithAccount(vaultCtx, strings.TrimSpace(target.AccountID))
	}
	origin := extractOrigin(currentURL)
	if origin == "" {
		return "", ports.ErrOriginNotAllowed
	}
	resolved, err := s.vault.ResolveForAction(vaultCtx, ports.ResolveCredentialRequest{
		CredentialName: spec.name,
		BotID:          strings.TrimSpace(target.BotID),
		Tool:           ToolBrowserType,
		Origin:         origin,
	})
	if err != nil {
		return "", err
	}
	if spec.field != "" {
		if v, ok := resolved.Payload[spec.field]; ok && v != "" {
			return v, nil
		}
		return "", fmt.Errorf("%w: credential field %q not present", ports.ErrNotFound, spec.field)
	}
	for _, pref := range []string{"password", "secret", "token", "api_key", "value"} {
		if v, ok := resolved.Payload[pref]; ok && v != "" {
			return v, nil
		}
	}
	if len(resolved.Payload) == 1 {
		for _, v := range resolved.Payload {
			return v, nil
		}
	}
	return "", fmt.Errorf("%w: credential payload has no secret value", ports.ErrNotFound)
}

// --- Direct chromedp dispatch (`box-chromedp`) ---

func cdpNavigate(ctx context.Context, runner snapshot.CDPRunner, rawURL string) (string, string, error) {
	var finalURL, finalTitle string
	err := runner.RunContext(ctx,
		chromedp.Navigate(rawURL),
		chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
			// Best-effort wait for DOM readyState != "loading".
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if tCtx.Err() != nil {
					break
				}
				retByVal := true
				silent := true
				res, evalErr := chromedp.Call(tCtx, runtime.Evaluate, runtime.EvaluateParams{
					Expression:    `({ready: typeof document !== "undefined" ? document.readyState : "complete", title: typeof document !== "undefined" ? (document.title || "") : "", url: typeof location !== "undefined" ? (location.href || "") : ""})`,
					ReturnByValue: &retByVal,
					Silent:        &silent,
				})
				if evalErr == nil && res.Result != nil && len(res.Result.Value) > 0 {
					var meta struct {
						Ready string `json:"ready"`
						Title string `json:"title"`
						URL   string `json:"url"`
					}
					if json.Unmarshal(res.Result.Value, &meta) == nil {
						finalTitle = meta.Title
						finalURL = meta.URL
						if meta.Ready == "interactive" || meta.Ready == "complete" {
							break
						}
					}
				}
				time.Sleep(25 * time.Millisecond)
			}
			return nil
		}),
	)
	if err != nil {
		return "", "", err
	}
	_, _ = runner.RefreshFrames(ctx)
	if finalURL == "" {
		finalURL = rawURL
	}
	return finalURL, finalTitle, nil
}

func cdpClick(ctx context.Context, runner snapshot.CDPRunner, rt snapshot.RefTarget, req ClickRequest) error {
	if rt.BackendNodeID <= 0 {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "missing_backend_node_id",
			Message: fmt.Sprintf("%s: element [%s] has no live CDP node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}

	return runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
		_, _ = chromedp.Call(tCtx, dom.ScrollIntoViewIfNeeded, dom.ScrollIntoViewIfNeededParams{
			BackendNodeID: rt.BackendNodeID,
		})

		x, y, err := cdpNodeCenter(tCtx, rt.BackendNodeID)
		if err != nil {
			if isCDPNodeMissingError(err) {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     rt.Ref,
					Reason:  "node_gone",
					Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
				}
			}
			return err
		}

		btn := mapCDPMouseButton(req.Button)
		clicks := int64(1)
		if req.DoubleClick {
			clicks = 2
		}

		if _, err := chromedp.Call(tCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type: input.DispatchMouseEventTypeMouseMoved,
			X:    x,
			Y:    y,
		}); err != nil {
			return err
		}
		for c := int64(1); c <= clicks; c++ {
			if _, err := chromedp.Call(tCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type:       input.DispatchMouseEventTypeMousePressed,
				X:          x,
				Y:          y,
				Button:     btn,
				ClickCount: c,
			}); err != nil {
				return err
			}
			if _, err := chromedp.Call(tCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
				Type:       input.DispatchMouseEventTypeMouseReleased,
				X:          x,
				Y:          y,
				Button:     btn,
				ClickCount: c,
			}); err != nil {
				return err
			}
		}
		return nil
	}))
}

func cdpType(ctx context.Context, runner snapshot.CDPRunner, rt snapshot.RefTarget, text string, clearFirst, submit bool) error {
	if rt.BackendNodeID <= 0 {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "missing_backend_node_id",
			Message: fmt.Sprintf("%s: element [%s] has no live CDP node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}

	return runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
		_, _ = chromedp.Call(tCtx, dom.ScrollIntoViewIfNeeded, dom.ScrollIntoViewIfNeededParams{
			BackendNodeID: rt.BackendNodeID,
		})
		if _, err := chromedp.Call(tCtx, dom.Focus, dom.FocusParams{
			BackendNodeID: rt.BackendNodeID,
		}); err != nil {
			if isCDPNodeMissingError(err) {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     rt.Ref,
					Reason:  "node_gone",
					Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
				}
			}
			return err
		}

		if clearFirst {
			resolved, rErr := chromedp.Call(tCtx, dom.ResolveNode, dom.ResolveNodeParams{
				BackendNodeID: rt.BackendNodeID,
			})
			if rErr == nil && resolved.Object != nil && resolved.Object.ObjectID != "" {
				retByVal := true
				_, _ = chromedp.Call(tCtx, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
					ObjectID:            resolved.Object.ObjectID,
					FunctionDeclaration: `function() { if ('value' in this) { this.value = ''; this.dispatchEvent(new Event('input', {bubbles: true})); } }`,
					ReturnByValue:       &retByVal,
				})
			}
		}

		if text != "" {
			if _, err := chromedp.Call(tCtx, input.InsertText, input.InsertTextParams{
				Text: text,
			}); err != nil {
				return err
			}
		}

		if submit {
			if err := dispatchCDPKeyChord(tCtx, "Enter"); err != nil {
				return err
			}
		}
		return nil
	}))
}

func cdpSelect(ctx context.Context, runner snapshot.CDPRunner, rt snapshot.RefTarget, values []string) error {
	if rt.BackendNodeID <= 0 {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "missing_backend_node_id",
			Message: fmt.Sprintf("%s: element [%s] has no live CDP node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}

	rawVals, _ := json.Marshal(values)
	return runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
		resolved, err := chromedp.Call(tCtx, dom.ResolveNode, dom.ResolveNodeParams{
			BackendNodeID: rt.BackendNodeID,
		})
		if err != nil {
			if isCDPNodeMissingError(err) {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     rt.Ref,
					Reason:  "node_gone",
					Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
				}
			}
			return err
		}
		if resolved.Object == nil || resolved.Object.ObjectID == "" {
			return fmt.Errorf("select: unable to resolve DOM object for [%s]", rt.Ref)
		}
		retByVal := true
		res, err := chromedp.Call(tCtx, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
			ObjectID: resolved.Object.ObjectID,
			FunctionDeclaration: `function(vals) {
				if (!this || !this.options) { return false; }
				const set = new Set(vals);
				let matched = false;
				for (const opt of this.options) {
					const hit = set.has(opt.value) || set.has(opt.text) || set.has(opt.label);
					opt.selected = hit;
					if (hit) matched = true;
				}
				this.dispatchEvent(new Event('input', {bubbles: true}));
				this.dispatchEvent(new Event('change', {bubbles: true}));
				return matched;
			}`,
			Arguments: []*runtime.CallArgument{
				{Value: rawVals},
			},
			ReturnByValue: &retByVal,
		})
		if err != nil {
			return err
		}
		if res.ExceptionDetails != nil {
			return fmt.Errorf("select: script exception: %s", res.ExceptionDetails.Text)
		}
		return nil
	}))
}

func cdpPress(ctx context.Context, runner snapshot.CDPRunner, rt *snapshot.RefTarget, key string) error {
	if rt != nil && rt.BackendNodeID <= 0 {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "missing_backend_node_id",
			Message: fmt.Sprintf("%s: element [%s] has no live CDP node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}
	err := runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		if rt != nil {
			_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
			if _, fErr := chromedp.Call(tCtx, dom.Focus, dom.FocusParams{
				BackendNodeID: rt.BackendNodeID,
			}); fErr != nil {
				if isCDPNodeMissingError(fErr) {
					return &snapshot.StaleRefError{
						Code:    snapshot.StaleRefCode,
						Ref:     rt.Ref,
						Reason:  "node_gone",
						Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
					}
				}
				return fErr
			}
		}
		return dispatchCDPKeyChord(tCtx, key)
	}))
	if err != nil && rt != nil && !snapshot.IsStaleRef(err) && isCDPNodeMissingError(err) {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "node_gone",
			Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}
	return err
}

func cdpUpload(ctx context.Context, runner snapshot.CDPRunner, rt snapshot.RefTarget, paths []string) error {
	if rt.BackendNodeID <= 0 {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "missing_backend_node_id",
			Message: fmt.Sprintf("%s: element [%s] has no live CDP node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}
	err := runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
		if _, sErr := chromedp.Call(tCtx, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
			Files:         slices.Clone(paths),
			BackendNodeID: rt.BackendNodeID,
		}); sErr != nil {
			if isCDPNodeMissingError(sErr) {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     rt.Ref,
					Reason:  "node_gone",
					Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
				}
			}
			return sErr
		}
		return nil
	}))
	if err != nil && !snapshot.IsStaleRef(err) && isCDPNodeMissingError(err) {
		return &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     rt.Ref,
			Reason:  "node_gone",
			Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
		}
	}
	return err
}

func (s *Service) cdpWait(ctx context.Context, browserID string, runner snapshot.CDPRunner, req WaitRequest) error {
	wantText := strings.TrimSpace(req.Text)
	wantRef := strings.TrimSpace(req.Ref)
	wantSelector := strings.TrimSpace(req.Selector)

	ticker := time.NewTicker(defaultWaitPollStep)
	defer ticker.Stop()

	for {
		matched, err := s.checkCDPWaitCondition(ctx, browserID, runner, wantText, wantRef, wantSelector)
		if err != nil {
			return err
		}
		if matched {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func (s *Service) checkCDPWaitCondition(ctx context.Context, browserID string, runner snapshot.CDPRunner, wantText, wantRef, wantSelector string) (bool, error) {
	var refTarget *snapshot.RefTarget
	if wantRef != "" {
		rt, err := s.resolveLiveRef(browserID, wantRef)
		if err != nil {
			return false, err
		}
		if rt.BackendNodeID <= 0 {
			return false, &snapshot.StaleRefError{
				Code:    snapshot.StaleRefCode,
				Ref:     rt.Ref,
				Reason:  "missing_backend_node_id",
				Message: fmt.Sprintf("%s: element [%s] has no live CDP node id; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, rt.Ref),
			}
		}
		refTarget = &rt
	}
	if refTarget == nil && wantText == "" && wantSelector == "" {
		return true, nil
	}

	var matched bool
	err := runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		retByVal := true
		silent := true
		if refTarget != nil {
			_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
			resolved, rErr := chromedp.Call(tCtx, dom.ResolveNode, dom.ResolveNodeParams{
				BackendNodeID: refTarget.BackendNodeID,
			})
			if rErr != nil {
				if isCDPNodeMissingError(rErr) {
					return &snapshot.StaleRefError{
						Code:    snapshot.StaleRefCode,
						Ref:     refTarget.Ref,
						Reason:  "node_gone",
						Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, refTarget.Ref),
					}
				}
				return rErr
			}
			if resolved.Object == nil || resolved.Object.ObjectID == "" {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     refTarget.Ref,
					Reason:  "node_gone",
					Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, refTarget.Ref),
				}
			}
			connRes, cErr := chromedp.Call(tCtx, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
				ObjectID:            resolved.Object.ObjectID,
				FunctionDeclaration: `function() { return Boolean(this && (this.isConnected === true || (this.isConnected === undefined && (typeof document === "undefined" || !document.contains || document.contains(this))))); }`,
				ReturnByValue:       &retByVal,
				Silent:              &silent,
			})
			if cErr != nil {
				if isCDPNodeMissingError(cErr) {
					return &snapshot.StaleRefError{
						Code:    snapshot.StaleRefCode,
						Ref:     refTarget.Ref,
						Reason:  "node_gone",
						Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, refTarget.Ref),
					}
				}
				return cErr
			}
			var connected bool
			if connRes.Result != nil && len(connRes.Result.Value) > 0 {
				_ = json.Unmarshal(connRes.Result.Value, &connected)
			}
			if !connected {
				return &snapshot.StaleRefError{
					Code:    snapshot.StaleRefCode,
					Ref:     refTarget.Ref,
					Reason:  "node_detached",
					Message: fmt.Sprintf("%s: element [%s] is no longer attached to the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, refTarget.Ref),
				}
			}
		}
		if wantSelector != "" {
			selJSON, _ := json.Marshal(wantSelector)
			res, evalErr := chromedp.Call(tCtx, runtime.Evaluate, runtime.EvaluateParams{
				Expression:    fmt.Sprintf(`Boolean(typeof document !== "undefined" && document.querySelector(%s))`, string(selJSON)),
				ReturnByValue: &retByVal,
				Silent:        &silent,
			})
			if evalErr != nil {
				return evalErr
			}
			var ok bool
			if res.Result != nil && len(res.Result.Value) > 0 {
				_ = json.Unmarshal(res.Result.Value, &ok)
			}
			if !ok {
				return nil
			}
		}
		if wantText != "" {
			txtJSON, _ := json.Marshal(wantText)
			res, evalErr := chromedp.Call(tCtx, runtime.Evaluate, runtime.EvaluateParams{
				Expression:    fmt.Sprintf(`Boolean(typeof document !== "undefined" && document.body && (document.body.innerText || "").includes(%s))`, string(txtJSON)),
				ReturnByValue: &retByVal,
				Silent:        &silent,
			})
			if evalErr != nil {
				return evalErr
			}
			var ok bool
			if res.Result != nil && len(res.Result.Value) > 0 {
				_ = json.Unmarshal(res.Result.Value, &ok)
			}
			if !ok {
				return nil
			}
		}
		matched = true
		return nil
	}))
	if err != nil && refTarget != nil && !snapshot.IsStaleRef(err) && isCDPNodeMissingError(err) {
		return false, &snapshot.StaleRefError{
			Code:    snapshot.StaleRefCode,
			Ref:     refTarget.Ref,
			Reason:  "node_gone",
			Message: fmt.Sprintf("%s: element [%s] is no longer present in the DOM; call browser_snapshot to refresh element refs", snapshot.StaleRefCode, refTarget.Ref),
		}
	}
	return matched, err
}

func cdpNodeCenter(tCtx context.Context, backendNodeID cdp.BackendNodeID) (float64, float64, error) {
	boxRes, err := chromedp.Call(tCtx, dom.GetBoxModel, dom.GetBoxModelParams{
		BackendNodeID: backendNodeID,
	})
	if err == nil && boxRes.Model != nil && len(boxRes.Model.Content) >= 8 {
		q := boxRes.Model.Content
		x := (q[0] + q[2] + q[4] + q[6]) / 4.0
		y := (q[1] + q[3] + q[5] + q[7]) / 4.0
		return x, y, nil
	}

	// Fallback: resolve node and query getBoundingClientRect().
	resolved, rErr := chromedp.Call(tCtx, dom.ResolveNode, dom.ResolveNodeParams{
		BackendNodeID: backendNodeID,
	})
	if rErr != nil {
		if err != nil {
			return 0, 0, err
		}
		return 0, 0, rErr
	}
	if resolved.Object == nil || resolved.Object.ObjectID == "" {
		return 0, 0, fmt.Errorf("dom: node %d has no bounding box", backendNodeID)
	}
	retByVal := true
	callRes, callErr := chromedp.Call(tCtx, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
		ObjectID:            resolved.Object.ObjectID,
		FunctionDeclaration: `function() { const r = this.getBoundingClientRect(); return {x: r.left + r.width / 2, y: r.top + r.height / 2}; }`,
		ReturnByValue:       &retByVal,
	})
	if callErr != nil {
		return 0, 0, callErr
	}
	if callRes.Result != nil && len(callRes.Result.Value) > 0 {
		var pt struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		}
		if json.Unmarshal(callRes.Result.Value, &pt) == nil {
			return pt.X, pt.Y, nil
		}
	}
	return 0, 0, fmt.Errorf("dom: unable to compute center for node %d", backendNodeID)
}

func isCDPNodeMissingError(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "could not find node") ||
		strings.Contains(low, "no node with given id") ||
		strings.Contains(low, "node is detached")
}

func mapCDPMouseButton(button string) input.MouseButton {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "right":
		return input.MouseButtonRight
	case "middle":
		return input.MouseButtonMiddle
	default:
		return input.MouseButtonLeft
	}
}

func dispatchCDPKeyChord(tCtx context.Context, chord string) error {
	parts := strings.Split(chord, "+")
	var mods int64
	keyName := chord
	if len(parts) > 1 {
		keyName = strings.TrimSpace(parts[len(parts)-1])
		for _, p := range parts[:len(parts)-1] {
			switch strings.ToLower(strings.TrimSpace(p)) {
			case "alt":
				mods |= 1
			case "ctrl", "control":
				mods |= 2
			case "meta", "cmd", "command":
				mods |= 4
			case "shift":
				mods |= 8
			}
		}
	}

	down := buildCDPKeyParams(input.DispatchKeyEventTypeKeyDown, keyName, mods)
	if _, err := chromedp.Call(tCtx, input.DispatchKeyEvent, down); err != nil {
		return err
	}
	up := buildCDPKeyParams(input.DispatchKeyEventTypeKeyUp, keyName, mods)
	_, err := chromedp.Call(tCtx, input.DispatchKeyEvent, up)
	return err
}

func buildCDPKeyParams(evType input.DispatchKeyEventType, keyName string, mods int64) input.DispatchKeyEventParams {
	params := input.DispatchKeyEventParams{
		Type:      evType,
		Key:       keyName,
		Modifiers: mods,
	}
	if k := lookupNamedKBKey(keyName); k != nil {
		params.Code = k.Code
		params.Key = k.Key
		params.WindowsVirtualKeyCode = k.Windows
		params.NativeVirtualKeyCode = k.Native
		if evType == input.DispatchKeyEventTypeKeyDown {
			params.Text = k.Text
			params.UnmodifiedText = k.Unmodified
			if !k.Print {
				params.Type = input.DispatchKeyEventTypeRawKeyDown
			}
		}
		return params
	}
	if utf8.RuneCountInString(keyName) == 1 {
		r, _ := utf8.DecodeRuneInString(keyName)
		if k, ok := kb.Keys[r]; ok && k != nil {
			params.Code = k.Code
			params.Key = k.Key
			params.WindowsVirtualKeyCode = k.Windows
			params.NativeVirtualKeyCode = k.Native
			if k.Shift {
				params.Modifiers |= 8
			}
			if evType == input.DispatchKeyEventTypeKeyDown {
				params.Text = k.Text
				params.UnmodifiedText = k.Unmodified
				if !k.Print {
					params.Type = input.DispatchKeyEventTypeRawKeyDown
				}
			}
			return params
		}
		if evType == input.DispatchKeyEventTypeKeyDown {
			params.Text = keyName
			params.UnmodifiedText = keyName
		}
	}
	return params
}

func lookupNamedKBKey(keyName string) *kb.Key {
	switch strings.ToLower(strings.TrimSpace(keyName)) {
	case "enter", "return":
		return kb.Keys['\r']
	case "tab":
		return kb.Keys['\t']
	case "backspace":
		return kb.Keys['\b']
	case "escape", "esc":
		return kb.Keys['\u001b']
	case "space", " ":
		return kb.Keys[' ']
	case "arrowup", "up":
		return kb.Keys['\u0304']
	case "arrowdown", "down":
		return kb.Keys['\u0301']
	case "arrowleft", "left":
		return kb.Keys['\u0302']
	case "arrowright", "right":
		return kb.Keys['\u0303']
	case "delete":
		return kb.Keys['\u007f']
	case "home":
		return kb.Keys['\u0507']
	case "end":
		return kb.Keys['\u0500']
	case "pageup":
		return kb.Keys['\u0508']
	case "pagedown":
		return kb.Keys['\u0506']
	default:
		return nil
	}
}

// --- Helpers ---

func (t Target) browserID() string {
	if strings.TrimSpace(t.BrowserID) != "" {
		return normalizeBrowserID(t.BrowserID)
	}
	if t.BrowserSession != nil && strings.TrimSpace(t.BrowserSession.ID()) != "" {
		return normalizeBrowserID(t.BrowserSession.ID())
	}
	if t.CDPSession != nil && strings.TrimSpace(t.CDPSession.ID()) != "" {
		return normalizeBrowserID(t.CDPSession.ID())
	}
	return "default"
}

func sessionRefBrowserID(sess ports.BrowserSession, cdpRunner snapshot.CDPRunner, fallback string) string {
	if sess != nil && strings.TrimSpace(sess.ID()) != "" {
		return normalizeBrowserID(sess.ID())
	}
	if cdpRunner != nil && strings.TrimSpace(cdpRunner.ID()) != "" {
		return normalizeBrowserID(cdpRunner.ID())
	}
	return normalizeBrowserID(fallback)
}

func isBlockedBrowserURL(rawURL string) bool {
	if ports.IsSensitiveBrowserURL(rawURL) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if idx := strings.IndexByte(host, '%'); idx >= 0 {
		host = host[:idx]
	}
	switch host {
	case "metadata",
		"metadata.google.internal",
		"metadata.goog",
		"metadata.azure.internal",
		"metadata.tencentyun.com",
		"metadata.packet.net",
		"metadata.platformequinix.com",
		"instance-data",
		"instance-data.ec2.internal":
		return true
	}
	if strings.HasSuffix(host, ".metadata.google.internal") ||
		strings.HasSuffix(host, ".metadata.goog") ||
		strings.HasSuffix(host, ".instance-data.ec2.internal") {
		return true
	}
	if addr, ok := parseMaybeObfuscatedIP(host); ok {
		addr = addr.WithZone("").Unmap()
		if addr.IsUnspecified() ||
			addr.IsLinkLocalUnicast() ||
			addr.IsLinkLocalMulticast() ||
			addr == netip.MustParseAddr("169.254.169.254") ||
			addr == netip.MustParseAddr("100.100.100.200") ||
			addr == netip.MustParseAddr("192.0.0.192") ||
			addr == netip.MustParseAddr("fd00:ec2::254") {
			return true
		}
	}
	return false
}

func isDisallowedRedirectScheme(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || strings.EqualFold(trimmed, "about:blank") {
		return false
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return false
	default:
		return true
	}
}

// parseMaybeObfuscatedIP parses standard IPv4/IPv6 literals as well as BSD
// inet_aton obfuscated IPv4 forms (1..4 parts in decimal, 0-octal, or 0x-hex,
// such as 2852039166, 0xa9fea9fe, 0251.0376.0251.0376, 169.254.43518,
// 169.16689662, 0.0, and 0).
func parseMaybeObfuscatedIP(host string) (netip.Addr, bool) {
	clean := strings.TrimSpace(host)
	if clean == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(clean); err == nil {
		return addr, true
	}

	parts := strings.Split(clean, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		v, ok := parseInetAtonPart(part)
		if !ok {
			return netip.Addr{}, false
		}
		vals[i] = v
	}

	var ip uint32
	switch len(vals) {
	case 1:
		if vals[0] > 0xffffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

func parseInetAtonPart(part string) (uint64, bool) {
	if part == "" || strings.ContainsAny(part, "+-_") {
		return 0, false
	}
	switch {
	case len(part) >= 2 && (strings.HasPrefix(part, "0x") || strings.HasPrefix(part, "0X")):
		if len(part) == 2 {
			return 0, false
		}
		v, err := strconv.ParseUint(part[2:], 16, 64)
		return v, err == nil
	case len(part) > 1 && part[0] == '0':
		v, err := strconv.ParseUint(part[1:], 8, 64)
		return v, err == nil
	default:
		v, err := strconv.ParseUint(part, 10, 64)
		return v, err == nil
	}
}

func normalizeBrowserID(id string) string {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" {
		return "default"
	}
	return trimmed
}

func validateNavigationURL(raw string) error {
	if raw == "" {
		return fmt.Errorf("%w: url is required", ErrInvalidURL)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("%w: url must include scheme and host", ErrInvalidURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return nil
	default:
		return fmt.Errorf("%w: disallowed url scheme %q", ErrInvalidURL, u.Scheme)
	}
}

func extractOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func decodeToolArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, dst)
}

func normalizeSelectValues(req SelectRequest) []string {
	var out []string
	for _, v := range req.Values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	if len(out) == 0 && strings.TrimSpace(req.Value) != "" {
		out = append(out, strings.TrimSpace(req.Value))
	}
	return out
}

func chooseTimeout(d time.Duration, ms int64) time.Duration {
	if d > 0 {
		return d
	}
	if ms > 0 {
		return time.Duration(ms) * time.Millisecond
	}
	return 0
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func firstRoutingMode(vals ...ports.BrowserRoutingMode) ports.BrowserRoutingMode {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ports.BrowserRoutingModeAuto
}

func outcomeLabel(err error) string {
	switch {
	case err == nil:
		return "ok"
	case snapshot.IsStaleRef(err):
		return "stale_ref"
	case errors.Is(err, ErrSiteBlocked):
		return "blocked"
	case errors.Is(err, ErrAuditUnavailable):
		return "audit_unavailable"
	case errors.Is(err, ErrPolicyDenied):
		return "denied"
	default:
		return "error"
	}
}

func zeroBytes(buf []byte) {
	for i := range buf {
		buf[i] = 0
	}
}

func boolPtr(v bool) *bool { return &v }
