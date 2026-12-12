package actions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"net/url"
	"slices"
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
// Plaintext secrets MUST NEVER be supplied by models; pass Secret or a
// daemon-side placeholder such as "{secret: crm_password}" or "keychain:..."
// so Service resolves the secret inside the daemon after policy & audit succeed.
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
	snapshots       *snapshot.Service
	policy          ports.Policy
	approvals       ports.Approvals
	audit           AuditRecorder
	router          ports.BrowserRouter
	backends        map[ports.BrowserBackendKind]ports.BrowserBackend
	sessionOpener   SessionOpener
	secrets         ports.Secrets
	vault           ports.CredentialVault
	scrubber        ports.SecretScrubber
	taintTracker    *taint.Tracker
	clock           ports.Clock
	tracer          trace.Tracer
	instruments     *telemetry.Instruments
	logger          *slog.Logger
	actionTimeout   time.Duration
	maxWaitDuration time.Duration

	mu       sync.RWMutex
	states   map[string]*browserState
	sessions map[string]ports.BrowserSession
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
		tracer = cfg.Telemetry.TracerProvider.Tracer(tracerName)
		if instruments == nil {
			if inst, err := telemetry.NewInstruments(cfg.Telemetry.MeterProvider.Meter(telemetry.InstrumentationName)); err == nil {
				instruments = inst
			}
		}
	} else {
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

	return &Service{
		snapshots:       snaps,
		policy:          cfg.Policy,
		approvals:       cfg.Approvals,
		audit:           cfg.Audit,
		router:          cfg.Router,
		backends:        backends,
		sessionOpener:   cfg.SessionOpener,
		secrets:         cfg.Secrets,
		vault:           cfg.Vault,
		scrubber:        cfg.Scrubber,
		taintTracker:    cfg.TaintTracker,
		clock:           clk,
		tracer:          tracer,
		instruments:     instruments,
		logger:          logger,
		actionTimeout:   actionTimeout,
		maxWaitDuration: maxWait,
		states:          make(map[string]*browserState),
		sessions:        make(map[string]ports.BrowserSession),
	}
}

// Snapshots returns the underlying snapshot.Service shared by this actions Service.
func (s *Service) Snapshots() *snapshot.Service {
	return s.snapshots
}

// RecordSnapshot caches sanitized page metadata (URL, title, non-secret field
// labels, and live native ref aliases) for browserID so subsequent actions can
// enrich PageInfo accurately without re-reading DOM values.
func (s *Service) RecordSnapshot(browserID string, snap snapshot.Snapshot) {
	id := normalizeBrowserID(browserID)
	cleanURL, _, _ := SanitizePageURL(snap.URL)

	s.mu.Lock()
	st := s.getOrCreateStateLocked(id)
	if cleanURL != "" {
		st.currentURL = cleanURL
	}
	if strings.TrimSpace(snap.Title) != "" {
		st.title = strings.TrimSpace(snap.Title)
	}
	st.fieldNames = ExtractSnapshotFieldNames(snap.Nodes)
	st.nativeRefs = ExtractNativeRefMap(snap.Nodes)
	if snap.BackendKind != "" {
		st.backendKind = snap.BackendKind
	}
	if snap.Tier != "" {
		st.tier = snap.Tier
	}
	s.mu.Unlock()
}

// CaptureSnapshot captures a snapshot from target via snapshot.Service and
// automatically caches its sanitized PageInfo metadata on this Service.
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

	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, target.CurrentURL)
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
	if snap.BackendKind == "" {
		snap.BackendKind = routeMeta.backendKind
	}
	if snap.Tier == "" {
		snap.Tier = routeMeta.tier
	}
	refBrowserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
	s.RecordSnapshot(refBrowserID, snap)
	return snap, nil
}

// DeleteBrowser cleans up cached page state and any router-opened sessions owned
// by browserID.
func (s *Service) DeleteBrowser(browserID string) {
	id := normalizeBrowserID(browserID)
	s.mu.Lock()
	delete(s.states, id)
	var toClose []ports.BrowserSession
	prefix := id + "::"
	for k, sess := range s.sessions {
		if strings.HasPrefix(k, prefix) {
			toClose = append(toClose, sess)
			delete(s.sessions, k)
		}
	}
	s.mu.Unlock()

	for _, sess := range toClose {
		_ = sess.Close()
	}
	s.snapshots.DeleteBrowser(id)
}

// Navigate validates the destination URL, enforces sensitive-site blocklist +
// policy.Decide + pre-dispatch audit, navigates through the router-selected
// ports.BrowserSession or chromedp session, and invalidates stale element refs.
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
		s.emitLog(ctx, target, ToolBrowserNavigate, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, rawURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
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
		_, _, _ = s.recordBlockedSite(ctx, target, routeMeta, pageInfo, call, ann)
		s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, pageInfo.Classify(call, ann), "blocked")
		s.recordToolMetric(ctx, "blocked")
		return ActionResult{}, ErrSiteBlocked
	}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, false)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserNavigate, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	callCtx, cancel := s.deriveTimeout(ctx, chooseTimeout(req.Timeout, req.TimeoutMS))
	defer cancel()

	var (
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
		if cleanNavURL, _, _ := SanitizePageURL(navInfo.URL); cleanNavURL != "" {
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
		if cleanNavURL, _, _ := SanitizePageURL(navURL); cleanNavURL != "" {
			finalURL = cleanNavURL
		}
		finalTitle = strings.TrimSpace(navTitle)

	default:
		return ActionResult{}, ErrNoBrowserTarget
	}

	browserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
	s.snapshots.Refs(browserID).InvalidateAll()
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
// with zero click if stale), builds PageInfo with the button label and URL path,
// enforces fail-closed policy.Decide + pre-dispatch audit, and dispatches
// through the router-selected ports.BrowserSession or chromedp session.
func (s *Service) Click(ctx context.Context, target Target, req ClickRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.click")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.emitLog(ctx, target, ToolBrowserClick, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, initialURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserClick, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}

	browserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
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
// enforces fail-closed policy.Decide + pre-dispatch audit, resolves daemon-side
// `{secret: name}` / `secret_ref` placeholders strictly after policy approval
// and audit recording (never logging or echoing plaintext secrets), and
// dispatches through the router-selected ports.BrowserSession or chromedp.
func (s *Service) Type(ctx context.Context, target Target, req TypeRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.type")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.emitLog(ctx, target, ToolBrowserType, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, initialURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserType, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}

	browserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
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
	//  - For daemon-side `{secret: name}` / `secret_ref`: normalize to canonical
	//    secret reference form (`secret:<name>` / `keychain:<key>` / `vault:<name>`)
	//    under `secret_ref` + `text` so policy.Engine sees a valid secret ref
	//    rather than a literal secret, and plaintext NEVER enters PolicyRequest.
	//  - For literal text: pass the literal text to PolicyRequest so policy.Engine's
	//    hard block (`hard_block:model_secret`) can catch and deny any model attempt
	//    to pass a literal password/token into a password field.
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
// policy.Decide + pre-dispatch audit, and selects option value(s) through the
// router-selected ports.BrowserSession or chromedp session.
func (s *Service) Select(ctx context.Context, target Target, req SelectRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.select")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.emitLog(ctx, target, ToolBrowserSelect, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	values := normalizeSelectValues(req)
	if len(values) == 0 {
		return ActionResult{}, fmt.Errorf("%w: at least one option value is required", ports.ErrInvalidInput)
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, initialURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserSelect, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}

	browserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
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

// Press enforces fail-closed policy.Decide + pre-dispatch audit and dispatches
// a keyboard press or modifier chord through the router-selected
// ports.BrowserSession or chromedp session.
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
		s.emitLog(ctx, target, ToolBrowserPress, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, initialURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserPress, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}

	browserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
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

	callCtx, cancel := s.deriveTimeout(ctx, 0)
	defer cancel()

	switch {
	case sess != nil:
		if pressErr := sess.Press(callCtx, key); pressErr != nil {
			s.emitLog(ctx, target, ToolBrowserPress, routeMeta, decision.Kind, "error")
			s.recordToolMetric(ctx, "error")
			return ActionResult{}, s.scrubError(pressErr)
		}

	case cdpRunner != nil:
		if pressErr := cdpPress(callCtx, cdpRunner, refPtr, key); pressErr != nil {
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
// through the router-selected ports.BrowserSession or chromedp session, still
// passing fail-closed policy.Decide (ReadOnlyHint: true -> ActionKindRead) and
// writing its pre-dispatch audit row first.
func (s *Service) Wait(ctx context.Context, target Target, req WaitRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.wait")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.emitLog(ctx, target, ToolBrowserWait, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	waitDur := time.Duration(req.MS) * time.Millisecond
	if req.MS < 0 {
		return ActionResult{}, fmt.Errorf("%w: ms must be non-negative", ports.ErrInvalidInput)
	}
	if waitDur > s.maxWaitDuration {
		waitDur = s.maxWaitDuration
	}
	timeout := chooseTimeout(req.Timeout, req.TimeoutMS)
	if timeout <= 0 {
		if waitDur > 0 {
			timeout = waitDur + time.Second
		} else {
			timeout = 5 * time.Second
		}
	}
	if timeout > s.maxWaitDuration {
		timeout = s.maxWaitDuration
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, initialURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserWait, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}

	browserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
	currentURL, _ := s.cachedPageContext(browserID, target.CurrentURL)

	pageInfo := BuildPageInfo(currentURL, nil, "", nil, false)
	callArgs, _ := json.Marshal(map[string]any{
		"text":     strings.TrimSpace(req.Text),
		"ref":      snapshot.NormalizeRef(req.Ref),
		"selector": strings.TrimSpace(req.Selector),
		"ms":       req.MS,
	})
	call := ports.ToolCall{
		ID:        target.CallID,
		Name:      ToolBrowserWait,
		Arguments: callArgs,
	}
	ann := &ports.ToolAnnotations{ReadOnlyHint: true}

	decision, auditID, err := s.authorizeAndAudit(ctx, target, routeMeta, pageInfo, call, ann, true)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, outcomeLabel(err))
		s.recordToolMetric(ctx, outcomeLabel(err))
		return ActionResult{}, err
	}

	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// Pure bounded delay when only ms is specified.
	hasCondition := strings.TrimSpace(req.Text) != "" || strings.TrimSpace(req.Ref) != "" || strings.TrimSpace(req.Selector) != ""
	if !hasCondition {
		if waitDur > 0 {
			timer := time.NewTimer(waitDur)
			defer timer.Stop()
			select {
			case <-callCtx.Done():
				return ActionResult{}, callCtx.Err()
			case <-timer.C:
			}
		}
	} else {
		switch {
		case sess != nil:
			waitRef := snapshot.NormalizeRef(req.Ref)
			if waitRef != "" {
				if rt, rErr := s.resolveLiveRef(browserID, waitRef); rErr == nil {
					waitRef = backendDispatchRef(rt)
				}
			}
			if waitErr := sess.Wait(callCtx, ports.BrowserWaitOpts{
				Ref:      waitRef,
				Selector: strings.TrimSpace(req.Selector),
				Text:     strings.TrimSpace(req.Text),
				Timeout:  timeout,
			}); waitErr != nil {
				s.emitLog(ctx, target, ToolBrowserWait, routeMeta, decision.Kind, "error")
				s.recordToolMetric(ctx, "error")
				return ActionResult{}, s.scrubError(waitErr)
			}

		case cdpRunner != nil:
			if waitErr := s.cdpWait(callCtx, browserID, cdpRunner, req); waitErr != nil {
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
		Ref:         snapshot.NormalizeRef(req.Ref),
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
// policy.Decide + pre-dispatch audit with CR-007 routing metadata, and
// dispatches file upload through the router-selected ports.BrowserSession or
// chromedp session (CR-007 amendment; reusable by BRW-EXTRACT).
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
		s.emitLog(ctx, target, ToolBrowserUpload, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	sess, cdpRunner, routeMeta, err := s.resolveExecutionTarget(ctx, target, initialURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserUpload, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}

	browserID := sessionRefBrowserID(sess, cdpRunner, target.browserID())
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
// fail-closed policy.Decide + pre-dispatch audit with CR-007 routing metadata,
// and dispatches file download through the router-selected ports.BrowserSession
// (CR-007 amendment; reusable by BRW-EXTRACT).
func (s *Service) Download(ctx context.Context, target Target, req DownloadRequest) (ActionResult, error) {
	ctx, span := s.tracer.Start(ctx, "browser.actions.download")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return ActionResult{}, err
	}
	if err := s.requirePolicyAndAudit(); err != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeContext{}, "", "denied")
		s.recordToolMetric(ctx, "denied")
		return ActionResult{}, err
	}

	initialURL, _ := s.cachedPageContext(target.browserID(), target.CurrentURL)
	sess, _, routeMeta, err := s.resolveExecutionTarget(ctx, target, initialURL)
	if err != nil {
		s.emitLog(ctx, target, ToolBrowserDownload, routeMeta, "", "error")
		s.recordToolMetric(ctx, "error")
		return ActionResult{}, err
	}
	if sess == nil {
		return ActionResult{}, fmt.Errorf("%w: browser_download requires a ports.BrowserSession", ports.ErrBackendUnavailable)
	}

	browserID := sessionRefBrowserID(sess, nil, target.browserID())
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
			desc:    "Type text or a daemon-side secret placeholder (`{secret: name}`) into a live element ref from browser_snapshot.",
			schema:  json.RawMessage(`{"type":"object","properties":{"ref":{"type":"string"},"text":{"type":"string"},"secret":{"type":"string"},"secret_ref":{"type":"string"},"clear_first":{"type":"boolean"},"submit":{"type":"boolean"},"field_name":{"type":"string"}},"required":["ref"]}`),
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
			desc:    "Dispatch a keyboard key or modifier chord (for example Enter, Tab, Escape, Control+a) to the active page.",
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
		s.recordPolicyMetric(ctx, kind, ports.PolicyOutcomeDeny)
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
	s.recordPolicyMetric(ctx, decision.Kind, decision.Outcome)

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
	accountID := strings.TrimSpace(target.AccountID)
	if accountID == "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
			accountID = ctxAcct
		}
	}
	auditID, err := s.recordAuditRow(ctx, accountID, target, routeMeta, pageInfo, call, dec, "", "", "blocked")
	return dec, auditID, err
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

func (s *Service) resolveExecutionTarget(ctx context.Context, target Target, actionURL string) (ports.BrowserSession, snapshot.CDPRunner, routeContext, error) {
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
			return target.BrowserSession, nil, rm, nil
		}
		if target.CDPSession != nil && (rm.backendKind == "" || rm.backendKind == ports.BrowserBackendBoxChromeDP) {
			rm.backendKind = ports.BrowserBackendBoxChromeDP
			if rm.tier == "" {
				rm.tier = ports.BrowserBackendBoxChromeDP.DefaultTier()
			}
			return nil, target.CDPSession, rm, nil
		}
		sess, err := s.openOrGetSession(ctx, target, dec)
		if err != nil {
			return nil, nil, rm, err
		}
		rm.backendKind = sess.BackendKind()
		if rm.tier == "" {
			rm.tier = rm.backendKind.DefaultTier()
		}
		return sess, nil, rm, nil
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
			return nil, nil, routeContext{}, err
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
			return target.BrowserSession, nil, rm, nil
		}
		if target.CDPSession != nil && (rm.backendKind == "" || rm.backendKind == ports.BrowserBackendBoxChromeDP) {
			rm.backendKind = ports.BrowserBackendBoxChromeDP
			if rm.tier == "" {
				rm.tier = ports.BrowserBackendBoxChromeDP.DefaultTier()
			}
			return nil, target.CDPSession, rm, nil
		}
		sess, openErr := s.openOrGetSession(ctx, target, dec)
		if openErr != nil {
			return nil, nil, rm, openErr
		}
		rm.backendKind = sess.BackendKind()
		if rm.tier == "" {
			rm.tier = rm.backendKind.DefaultTier()
		}
		return sess, nil, rm, nil
	}

	if target.BrowserSession != nil {
		kind := target.BrowserSession.BackendKind()
		return target.BrowserSession, nil, routeContext{
			backendKind: kind,
			tier:        kind.DefaultTier(),
			routingMode: firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto),
		}, nil
	}

	if target.CDPSession != nil {
		return nil, target.CDPSession, routeContext{
			backendKind: ports.BrowserBackendBoxChromeDP,
			tier:        ports.BrowserBackendBoxChromeDP.DefaultTier(),
			routingMode: firstRoutingMode(target.RoutingMode, ports.BrowserRoutingModeAuto),
		}, nil
	}

	return nil, nil, routeContext{}, ErrNoBrowserTarget
}

func (s *Service) openOrGetSession(ctx context.Context, target Target, dec ports.RouteDecision) (ports.BrowserSession, error) {
	browserID := target.browserID()
	order := buildBackendTryOrder(dec)
	if len(order) == 0 {
		return nil, ErrNoBrowserTarget
	}

	var lastErr error
	for _, kind := range order {
		s.mu.RLock()
		existing, ok := s.sessions[sessionCacheKey(browserID, kind)]
		s.mu.RUnlock()
		if ok && existing != nil {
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
			sess, err = s.sessionOpener(ctx, tryDec, target)
		} else if backend, ok := s.backends[kind]; ok && backend != nil {
			sess, err = backend.Open(ctx, ports.BrowserOpenRequest{
				AccountID:         target.AccountID,
				BotID:             target.BotID,
				RunID:             target.RunID,
				BackendID:         dec.BackendID,
				SiteOrigin:        extractOrigin(target.CurrentURL),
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
			s.sessions[sessionCacheKey(browserID, kind)] = sess
			s.mu.Unlock()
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
	store := s.snapshots.Refs(browserID)
	rt, err := store.Resolve(rawRef)
	if err == nil {
		return rt, nil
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
		s.mu.RLock()
		st := s.states[normalizeBrowserID(browserID)]
		var canonical string
		if st != nil && st.nativeRefs != nil {
			canonical = st.nativeRefs[trimmed]
		}
		s.mu.RUnlock()
		if canonical != "" {
			return store.Resolve(canonical)
		}
	}
	return snapshot.RefTarget{}, err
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
	st := s.states[normalizeBrowserID(browserID)]
	var cachedURL string
	var fields []string
	if st != nil {
		cachedURL = st.currentURL
		fields = slices.Clone(st.fieldNames)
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
	st := s.getOrCreateStateLocked(id)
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

func (s *Service) recordPolicyMetric(ctx context.Context, kind ports.ActionKind, outcome ports.PolicyOutcome) {
	if s.instruments == nil {
		return
	}
	s.instruments.PolicyDecisions.Add(ctx, 1,
		attribute.String("kind", string(kind)),
		attribute.String("outcome", string(outcome)),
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
	if extraSecret != "" && strings.Contains(msg, extraSecret) {
		msg = strings.ReplaceAll(msg, extraSecret, "[REDACTED]")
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

// --- Daemon-side `{secret: name}` resolution ---

type secretRefSpec struct {
	canonicalRef string // e.g. "secret:crm_password", "keychain:crm/pass", "vault:crm"
	scheme       string // "secret", "vault", "keychain", "gsm", "env"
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
	// Support `{secret: name}` (CR-007) and `{{secret: name}}` (blocks.go).
	var inner string
	switch {
	case strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}"):
		inner = strings.TrimSpace(trimmed[2 : len(trimmed)-2])
	case strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}"):
		inner = strings.TrimSpace(trimmed[1 : len(trimmed)-1])
	default:
		// Also accept explicit scheme URIs when passed directly in text.
		lower := strings.ToLower(trimmed)
		for _, pfx := range []string{"keychain:", "gsm:", "env:", "vault:", "secret:"} {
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
		case string(ports.SecretSchemeKeychain), string(ports.SecretSchemeGSM), string(ports.SecretSchemeEnv):
			parsed, err := ports.ParseSecretRef(scheme + ":" + key)
			if err != nil {
				return secretRefSpec{}, err
			}
			return secretRefSpec{
				canonicalRef: parsed.String(),
				scheme:       scheme,
				name:         parsed.Key,
			}, nil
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
			return secretRefSpec{}, ports.ErrInvalidSecretRef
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

func (s *Service) resolveDaemonSecret(ctx context.Context, target Target, currentURL string, spec secretRefSpec) (string, error) {
	switch spec.scheme {
	case string(ports.SecretSchemeKeychain), string(ports.SecretSchemeGSM), string(ports.SecretSchemeEnv):
		if s.secrets == nil {
			return "", ErrSecretResolverUnavailable
		}
		return s.secrets.Get(ctx, spec.canonicalRef)

	case "vault":
		if s.vault == nil {
			return "", ErrSecretResolverUnavailable
		}
		return s.resolveFromVault(ctx, target, currentURL, spec)

	case "secret":
		if s.vault != nil {
			val, err := s.resolveFromVault(ctx, target, currentURL, spec)
			if err == nil {
				return val, nil
			}
			if !errors.Is(err, ports.ErrNotFound) || s.secrets == nil {
				return "", err
			}
		}
		if s.secrets != nil {
			return s.secrets.Get(ctx, "keychain:"+spec.name)
		}
		return "", ErrSecretResolverUnavailable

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
	return runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		if rt != nil && rt.BackendNodeID > 0 {
			_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
			_, _ = chromedp.Call(tCtx, dom.Focus, dom.FocusParams{
				BackendNodeID: rt.BackendNodeID,
			})
		}
		return dispatchCDPKeyChord(tCtx, key)
	}))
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
	return runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		_, _ = chromedp.Call(tCtx, dom.Enable, dom.EnableParams{})
		_, err := chromedp.Call(tCtx, dom.SetFileInputFiles, dom.SetFileInputFilesParams{
			Files:         slices.Clone(paths),
			BackendNodeID: rt.BackendNodeID,
		})
		return err
	}))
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
	if wantRef != "" {
		if _, err := s.resolveLiveRef(browserID, wantRef); err != nil {
			return false, nil
		}
	}
	if wantText == "" && wantSelector == "" {
		return true, nil
	}

	var matched bool
	err := runner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		retByVal := true
		silent := true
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
	switch host {
	case "metadata", "metadata.google.internal", "metadata.goog", "metadata.azure.internal", "instance-data":
		return true
	}
	if addr, ok := parseMaybeObfuscatedIP(host); ok {
		addr = addr.Unmap()
		if addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
			addr == netip.MustParseAddr("169.254.169.254") ||
			addr == netip.MustParseAddr("100.100.100.200") ||
			addr == netip.MustParseAddr("fd00:ec2::254") {
			return true
		}
	}
	return false
}

func parseMaybeObfuscatedIP(host string) (netip.Addr, bool) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, true
	}
	if n, err := strconv.ParseUint(host, 0, 32); err == nil {
		return netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}), true
	}
	return netip.Addr{}, false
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
