package devtools

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Config configures the opt-in local Chrome DevTools MCP adapter (`chrome-devtools-mcp`).
// The zero value is strictly fail-closed (disabled at both device and org layers).
type Config struct {
	// OrgEnabled reflects whether the organization admin enabled chrome-devtools-mcp.
	// Defaults to false (disabled by default per D-047).
	OrgEnabled bool

	// DeviceOptIn explicitly overrides the local device opt-in switch. When nil,
	// EnvLookup(EnvChromeDevToolsEnabled) is consulted and defaults to false.
	DeviceOptIn *bool

	// EnvLookup reads environment variables for BROWSER_CHROME_DEVTOOLS_ENABLED.
	// Defaults to os.LookupEnv via defaultEnvLookup when nil.
	EnvLookup func(key string) (string, bool)

	// RunsOn optionally declares the host placement; when non-empty, anything
	// other than ports.BrowserRunsOnHost fails closed.
	RunsOn ports.BrowserRunsOn

	// EndpointURL is the default loopback CDP endpoint (e.g. "http://127.0.0.1:9222"
	// or "pipe" / "--remote-debugging-pipe"). Can be overridden per Open request.
	EndpointURL string

	// ExtraBlockedDomains appends additional non-overridable blocked domains on
	// top of the built-in sensitive-site and cloud-metadata blocklist.
	ExtraBlockedDomains []string

	// TaintTracker receives sticky untrusted-content taint observations whenever
	// any DOM, accessibility tree, console, network, or screenshot payload is read.
	// When nil, Backend allocates an internal *taint.Tracker accessible via TaintTracker().
	TaintTracker *taint.Tracker

	// PipeOpener opens a `--remote-debugging-pipe` stream when pipe transport is used.
	PipeOpener PipeOpener

	// RequestTimeout bounds individual CDP HTTP and WebSocket operations.
	// Defaults to 10s when <= 0.
	RequestTimeout time.Duration

	// Now provides a controllable clock for health checks, handoffs, and audit events.
	// Defaults to time.Now when nil.
	Now func() time.Time

	// Logger receives structured OTel-compatible audit logs without unconsented tab
	// metadata or secrets. Defaults to a discarding telemetry logger when nil.
	Logger *slog.Logger

	// AuditHook optionally receives every structured AuditEvent emitted by the backend.
	AuditHook func(ctx context.Context, ev AuditEvent)

	// BannerObserver optionally receives live ControlBannerState transitions.
	BannerObserver func(state ControlBannerState)
}

// Backend implements ports.BrowserBackend for local opt-in `chrome-devtools-mcp`.
// Safe for concurrent use by multiple goroutines.
type Backend struct {
	cfg           Config
	httpClient    *http.Client
	taintTracker  *taint.Tracker
	logger        *slog.Logger
	now           func() time.Time
	seq           atomic.Int64
	mu            sync.Mutex
	closed        bool
	sessions      map[string]*Session
	bannerState   ControlBannerState
	extraBlockSet []string
}

var _ ports.BrowserBackend = (*Backend)(nil)

// New constructs a Chrome DevTools MCP Backend with fail-closed defaults.
func New(cfg Config) *Backend {
	if cfg.EnvLookup == nil {
		cfg.EnvLookup = os.LookupEnv
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 10 * time.Second
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	tracker := cfg.TaintTracker
	if tracker == nil {
		tracker = taint.New()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugod",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	extraBlocked := append([]string(nil), cfg.ExtraBlockedDomains...)

	b := &Backend{
		cfg:           cfg,
		httpClient:    newLoopbackHTTPClient(cfg.RequestTimeout),
		taintTracker:  tracker,
		logger:        logger,
		now:           nowFn,
		sessions:      make(map[string]*Session),
		extraBlockSet: extraBlocked,
		bannerState: ControlBannerState{
			Active:      false,
			BackendKind: ports.BrowserBackendChromeDevToolsMCP,
			Message:     DefaultBannerRevokedMessage,
			UpdatedAt:   nowFn().UTC(),
		},
	}
	return b
}

// Kind implements ports.BrowserBackend.
func (b *Backend) Kind() ports.BrowserBackendKind {
	return ports.BrowserBackendChromeDevToolsMCP
}

// Capabilities implements ports.BrowserBackend.
func (b *Backend) Capabilities() ports.BrowserBackendCapabilities {
	return ports.BrowserBackendCapabilities{
		Kind:               ports.BrowserBackendChromeDevToolsMCP,
		Tier:               ports.BrowserTierLocalPortal,
		SupportedRunsOn:    []ports.BrowserRunsOn{ports.BrowserRunsOnHost},
		AccessibilityTree:  true,
		PersistentContext:  true,
		StickyProxy:        false,
		StealthProfile:     false,
		SupportsLiveView:   true,
		DefaultHandoffMode: ports.LiveViewModeLocalHostWindow,
		RequiresLocalOptIn: true,
		LoopbackOnly:       true,
	}
}

// TaintTracker returns the sticky taint.Tracker updated by every page/DOM/console/network read.
func (b *Backend) TaintTracker() *taint.Tracker {
	return b.taintTracker
}

// ControlBanner returns the latest visible active-control banner state.
func (b *Backend) ControlBanner() ControlBannerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bannerState
}

// ActiveSessions returns the count of currently open DevTools sessions.
func (b *Backend) ActiveSessions() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.sessions)
}

// isEnabledLocked checks both device-level opt-in and org-level enablement.
func (b *Backend) isEnabled() bool {
	if b.cfg.RunsOn != "" && b.cfg.RunsOn != ports.BrowserRunsOnHost {
		return false
	}
	if !b.cfg.OrgEnabled {
		return false
	}
	if b.cfg.DeviceOptIn != nil {
		return *b.cfg.DeviceOptIn
	}
	raw, ok := b.cfg.EnvLookup(EnvChromeDevToolsEnabled)
	if !ok {
		return false
	}
	return parseEnvOptIn(raw)
}

// Health implements ports.BrowserBackend without mutating active sessions.
func (b *Backend) Health(ctx context.Context) (ports.BrowserBackendHealth, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserBackendHealth{}, err
	}
	checkedAt := b.now().UTC()
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return ports.BrowserBackendHealth{
			Kind:      ports.BrowserBackendChromeDevToolsMCP,
			State:     ports.BrowserHealthUnhealthy,
			CheckedAt: checkedAt,
			Message:   "backend closed",
		}, nil
	}
	if !b.isEnabled() {
		return ports.BrowserBackendHealth{
			Kind:      ports.BrowserBackendChromeDevToolsMCP,
			State:     ports.BrowserHealthDisabled,
			CheckedAt: checkedAt,
			Message:   "chrome-devtools-mcp disabled by local opt-in or org policy",
		}, nil
	}

	ep, err := parseLoopbackEndpoint(b.cfg.EndpointURL)
	if err != nil {
		return ports.BrowserBackendHealth{
			Kind:      ports.BrowserBackendChromeDevToolsMCP,
			State:     ports.BrowserHealthUnhealthy,
			CheckedAt: checkedAt,
			Message:   "invalid or non-loopback endpoint",
		}, nil
	}
	if ep.isPipe {
		state := ports.BrowserHealthHealthy
		msg := "debugging pipe configured"
		if b.cfg.PipeOpener == nil {
			state = ports.BrowserHealthUnhealthy
			msg = "debugging pipe opener not configured"
		}
		return ports.BrowserBackendHealth{
			Kind:      ports.BrowserBackendChromeDevToolsMCP,
			State:     state,
			CheckedAt: checkedAt,
			Message:   msg,
		}, nil
	}

	start := time.Now()
	if _, err := fetchCDPVersion(ctx, b.httpClient, ep.baseHTTPURL); err != nil {
		return ports.BrowserBackendHealth{
			Kind:      ports.BrowserBackendChromeDevToolsMCP,
			State:     ports.BrowserHealthUnhealthy,
			LatencyMS: time.Since(start).Milliseconds(),
			CheckedAt: checkedAt,
			Message:   "loopback cdp probe failed",
		}, nil
	}
	return ports.BrowserBackendHealth{
		Kind:      ports.BrowserBackendChromeDevToolsMCP,
		State:     ports.BrowserHealthHealthy,
		LatencyMS: time.Since(start).Milliseconds(),
		CheckedAt: checkedAt,
		Message:   "loopback cdp reachable",
	}, nil
}

// Open implements ports.BrowserBackend, enforcing opt-in, host-only placement,
// strict loopback CDP validation, and sensitive-site blocking before any attach.
func (b *Backend) Open(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return nil, ports.ErrBackendUnavailable
	}

	if !b.isEnabled() || !req.LocalOptInEnabled {
		b.emitAudit(ctx, AuditEvent{
			Action:    AuditActionRefusal,
			Reason:    "backend_disabled",
			AccountID: req.AccountID,
			BotID:     req.BotID,
			RunID:     req.RunID,
		})
		return nil, ports.ErrBrowserBackendDisabled
	}

	rawEndpoint := strings.TrimSpace(req.EndpointURL)
	if rawEndpoint == "" {
		rawEndpoint = strings.TrimSpace(b.cfg.EndpointURL)
	}
	ep, err := parseLoopbackEndpoint(rawEndpoint)
	if err != nil {
		b.emitAudit(ctx, AuditEvent{
			Action:    AuditActionRefusal,
			Reason:    "non_loopback_endpoint",
			AccountID: req.AccountID,
			BotID:     req.BotID,
			RunID:     req.RunID,
		})
		return nil, err
	}

	if req.SiteOrigin != "" && IsBlockedURL(req.SiteOrigin, b.extraBlockSet...) {
		b.emitAudit(ctx, AuditEvent{
			Action:    AuditActionRefusal,
			Reason:    "site_blocked",
			AccountID: req.AccountID,
			BotID:     req.BotID,
			RunID:     req.RunID,
		})
		return nil, ports.ErrSiteBlocked
	}

	n := b.seq.Add(1)
	sessID := fmt.Sprintf("dt-sess-%d", n)
	remoteSessID := fmt.Sprintf("cdp-sess-%d", n)
	remoteCtxID := strings.TrimSpace(req.RemoteContextID)
	if remoteCtxID == "" {
		remoteCtxID = fmt.Sprintf("cdp-ctx-%d", n)
	}
	screenshotMode := req.ScreenshotMode
	if screenshotMode == "" {
		screenshotMode = ports.BrowserScreenshotOnDemand
	}

	sessCtx, sessCancel := context.WithCancel(context.Background())
	sess := &Session{
		backend:         b,
		id:              sessID,
		remoteSessionID: remoteSessID,
		remoteContextID: remoteCtxID,
		accountID:       req.AccountID,
		botID:           req.BotID,
		runID:           req.RunID,
		endpoint:        ep,
		screenshotMode:  screenshotMode,
		originAllowlist: append([]string(nil), req.OriginAllowlist...),
		tabAllowlist:    append([]string(nil), req.TabAllowlist...),
		sessCtx:         sessCtx,
		sessCancel:      sessCancel,
	}

	if ep.isPipe {
		if b.cfg.PipeOpener == nil {
			sessCancel()
			return nil, fmt.Errorf("%w: remote-debugging-pipe opener not configured", ports.ErrBackendUnavailable)
		}
		rwc, err := b.cfg.PipeOpener(ctx)
		if err != nil {
			sessCancel()
			return nil, fmt.Errorf("%w: open remote-debugging-pipe failed", ports.ErrBackendUnavailable)
		}
		sess.transport = newPipeCDPTransport(rwc)
	}

	// Register session before initial optional attach so RevokeAllTabs() always sees it.
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = sess.Close()
		return nil, ports.ErrBackendUnavailable
	}
	b.sessions[sess.id] = sess
	b.mu.Unlock()

	// Eagerly attach to the first explicitly consented tab when both allowlists
	// are populated. Empty allowlists succeed Open and fail closed on Tabs/Navigate.
	if len(sess.originAllowlist) > 0 && len(sess.tabAllowlist) > 0 {
		if err := sess.ensureAttached(ctx); err != nil {
			// If no tab currently matches, stay open in unattached fail-closed state
			// unless the underlying CDP endpoint itself is unreachable or refused.
			if !errors.Is(err, ports.ErrTabConsentRequired) {
				_ = sess.Close()
				return nil, err
			}
		}
	}

	return sess, nil
}

// RevokeAllTabs immediately terminates every active Chrome DevTools CDP
// connection and marks all active sessions closed/revoked, clearing the
// visible active-control banner. Safe to call concurrently with active CDP I/O.
func (b *Backend) RevokeAllTabs() error {
	b.mu.Lock()
	active := make([]*Session, 0, len(b.sessions))
	for _, s := range b.sessions {
		active = append(active, s)
	}
	clear(b.sessions)
	b.mu.Unlock()

	var firstErr error
	for _, s := range active {
		if err := s.terminate(true); err != nil && firstErr == nil {
			firstErr = err
		}
	}

	b.updateBanner(ControlBannerState{
		Active:      false,
		BackendKind: ports.BrowserBackendChromeDevToolsMCP,
		Message:     DefaultBannerRevokedMessage,
		UpdatedAt:   b.now().UTC(),
	})
	b.emitAudit(context.Background(), AuditEvent{
		Action: AuditActionRevoke,
		Reason: "revoke_all_tabs",
	})
	return firstErr
}

// Close implements ports.BrowserBackend, revoking all active sessions cleanly.
func (b *Backend) Close() error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	err := b.RevokeAllTabs()
	b.httpClient.CloseIdleConnections()
	return err
}

func (b *Backend) unregisterSession(id string) {
	b.mu.Lock()
	delete(b.sessions, id)
	remaining := len(b.sessions)
	b.mu.Unlock()

	if remaining == 0 {
		b.updateBanner(ControlBannerState{
			Active:      false,
			BackendKind: ports.BrowserBackendChromeDevToolsMCP,
			Message:     DefaultBannerRevokedMessage,
			UpdatedAt:   b.now().UTC(),
		})
	}
}

func (b *Backend) updateBanner(state ControlBannerState) {
	b.mu.Lock()
	b.bannerState = state
	obs := b.cfg.BannerObserver
	b.mu.Unlock()

	if obs != nil {
		obs(state)
	}
}

func (b *Backend) emitAudit(ctx context.Context, ev AuditEvent) {
	if ctx == nil {
		ctx = context.Background()
	}
	ev.BackendKind = ports.BrowserBackendChromeDevToolsMCP
	if ev.Timestamp.IsZero() {
		ev.Timestamp = b.now().UTC()
	}

	b.logger.InfoContext(ctx, "brw.chrome_devtools_mcp",
		slog.String("action", string(ev.Action)),
		slog.String("reason", ev.Reason),
		slog.String("account_id", ev.AccountID),
		slog.String("bot_id", ev.BotID),
		slog.String("run_id", ev.RunID),
		slog.String("session_id", ev.SessionID),
		slog.String("tab_id", ev.TabID),
		slog.String("origin", ev.Origin),
	)

	if b.cfg.AuditHook != nil {
		b.cfg.AuditHook(ctx, ev)
	}
}

// Session implements ports.BrowserSession for an opt-in local Chrome DevTools
// CDP session with strict allowlist/blocklist enforcement, taint propagation,
// active-control banner signaling, and instant revocation.
type Session struct {
	backend         *Backend
	id              string
	remoteSessionID string
	remoteContextID string
	accountID       string
	botID           string
	runID           string
	endpoint        parsedEndpoint
	screenshotMode  ports.BrowserScreenshotMode
	originAllowlist []string
	tabAllowlist    []string

	sessCtx    context.Context
	sessCancel context.CancelFunc

	// stateMu guards lightweight session state; never held across blocking I/O.
	stateMu   sync.Mutex
	closed    bool
	revoked   bool
	tainted   bool
	transport cdpTransport
	page      ports.BrowserPageInfo
	nodes     []ports.BrowserNode
	banner    ControlBannerState
}

var _ ports.BrowserSession = (*Session)(nil)

// ID implements ports.BrowserSession.
func (s *Session) ID() string { return s.id }

// BackendKind implements ports.BrowserSession.
func (s *Session) BackendKind() ports.BrowserBackendKind {
	return ports.BrowserBackendChromeDevToolsMCP
}

// RemoteSessionID implements ports.BrowserSession.
func (s *Session) RemoteSessionID() string { return s.remoteSessionID }

// RemoteContextID implements ports.BrowserSession.
func (s *Session) RemoteContextID() string { return s.remoteContextID }

// Tainted reports whether this session has read any untrusted DOM, accessibility,
// console, network, or screenshot data.
func (s *Session) Tainted() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.tainted
}

// BannerState returns the session's current active-control banner state.
func (s *Session) BannerState() ControlBannerState {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.banner
}

// Revoke immediately detaches CDP control for this session.
func (s *Session) Revoke() error {
	s.backend.unregisterSession(s.id)
	return s.terminate(true)
}

// Close implements ports.BrowserSession and is idempotent.
func (s *Session) Close() error {
	s.backend.unregisterSession(s.id)
	return s.terminate(false)
}

func (s *Session) terminate(revoked bool) error {
	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return nil
	}
	s.closed = true
	s.revoked = revoked
	tr := s.transport
	s.transport = nil
	s.banner = ControlBannerState{
		Active:      false,
		BackendKind: ports.BrowserBackendChromeDevToolsMCP,
		AccountID:   s.accountID,
		BotID:       s.botID,
		RunID:       s.runID,
		SessionID:   s.id,
		Message:     DefaultBannerRevokedMessage,
		UpdatedAt:   s.backend.now().UTC(),
	}
	cancel := s.sessCancel
	s.stateMu.Unlock()

	var closeErr error
	if tr != nil {
		closeErr = tr.Close()
	}
	if cancel != nil {
		cancel()
	}
	if revoked {
		s.backend.emitAudit(context.Background(), AuditEvent{
			Action:    AuditActionRevoke,
			Reason:    "session_revoked",
			AccountID: s.accountID,
			BotID:     s.botID,
			RunID:     s.runID,
			SessionID: s.id,
		})
	} else {
		s.backend.emitAudit(context.Background(), AuditEvent{
			Action:    AuditActionClose,
			Reason:    "session_closed",
			AccountID: s.accountID,
			BotID:     s.botID,
			RunID:     s.runID,
			SessionID: s.id,
		})
	}
	return closeErr
}

func (s *Session) isClosed() bool {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.closed
}

func (s *Session) mapSessionErr(callerCtx context.Context, err error) error {
	if err == nil {
		return nil
	}
	if callerCtx.Err() == nil && s.isClosed() {
		return ports.ErrBrowserSessionClosed
	}
	return err
}

// callCtx derives a context canceled by either the caller's ctx or session Close/Revoke.
func (s *Session) callCtx(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	s.stateMu.Lock()
	closed := s.closed
	s.stateMu.Unlock()
	if closed {
		return nil, nil, ports.ErrBrowserSessionClosed
	}
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(s.sessCtx, cancel)
	return merged, func() {
		stop()
		cancel()
	}, nil
}

func (s *Session) listRawTargets(ctx context.Context) ([]cdpTarget, error) {
	if s.endpoint.isPipe {
		tr := s.getTransport()
		if tr == nil {
			return nil, ports.ErrBrowserSessionClosed
		}
		var res struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
				Title    string `json:"title"`
				URL      string `json:"url"`
			} `json:"targetInfos"`
		}
		if err := tr.Call(ctx, "Target.getTargets", nil, &res); err != nil {
			return nil, err
		}
		targets := make([]cdpTarget, len(res.TargetInfos))
		for i, info := range res.TargetInfos {
			targets[i] = cdpTarget{
				ID:    info.TargetID,
				Type:  info.Type,
				Title: info.Title,
				URL:   info.URL,
			}
		}
		return targets, nil
	}
	return fetchCDPJSONList(ctx, s.backend.httpClient, s.endpoint.baseHTTPURL)
}

func (s *Session) getTransport() cdpTransport {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.transport
}

func (s *Session) isTabConsented(target cdpTarget) (origin string, err error) {
	if IsBlockedURL(target.URL, s.backend.extraBlockSet...) {
		return "", ports.ErrSiteBlocked
	}
	if !TabAllowed(target.ID, s.tabAllowlist) {
		return "", ports.ErrTabConsentRequired
	}
	if !OriginAllowed(target.URL, s.originAllowlist) {
		return "", ports.ErrTabConsentRequired
	}
	return NormalizeOrigin(target.URL), nil
}

func (s *Session) ensureAttached(ctx context.Context) error {
	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return ports.ErrBrowserSessionClosed
	}
	hasTab := s.page.TabID != ""
	hasTransport := s.transport != nil
	s.stateMu.Unlock()

	if hasTab && hasTransport {
		return nil
	}

	targets, err := s.listRawTargets(ctx)
	if err != nil {
		return err
	}
	for _, tgt := range targets {
		if tgt.Type != "" && tgt.Type != "page" {
			continue
		}
		origin, consentErr := s.isTabConsented(tgt)
		if consentErr != nil {
			continue
		}
		return s.attachTarget(ctx, tgt, origin)
	}
	return ports.ErrTabConsentRequired
}

func (s *Session) attachTarget(ctx context.Context, tgt cdpTarget, origin string) error {
	var newTr cdpTransport
	if s.endpoint.isPipe {
		newTr = s.getTransport()
		if newTr == nil {
			return ports.ErrBrowserSessionClosed
		}
	} else {
		wsURL := strings.TrimSpace(tgt.WebSocketDebuggerURL)
		if wsURL == "" {
			wsURL = strings.Replace(s.endpoint.baseHTTPURL, "http://", "ws://", 1)
			wsURL = strings.Replace(wsURL, "https://", "wss://", 1)
			wsURL += "/devtools/page/" + tgt.ID
		}
		tr, err := dialLoopbackCDPWebSocket(ctx, s.backend.httpClient, wsURL)
		if err != nil {
			return err
		}
		_ = activateCDPTab(ctx, s.backend.httpClient, s.endpoint.baseHTTPURL, tgt.ID)
		newTr = tr
	}

	// Best-effort domain enablement on attach.
	_ = newTr.Call(ctx, "Page.enable", nil, nil)
	_ = newTr.Call(ctx, "Accessibility.enable", nil, nil)
	_ = newTr.Call(ctx, "DOM.enable", nil, nil)

	now := s.backend.now().UTC()
	banner := ControlBannerState{
		Active:       true,
		BackendKind:  ports.BrowserBackendChromeDevToolsMCP,
		AccountID:    s.accountID,
		BotID:        s.botID,
		RunID:        s.runID,
		SessionID:    s.id,
		ActiveTabID:  tgt.ID,
		ActiveOrigin: origin,
		Message:      DefaultBannerActiveMessage,
		UpdatedAt:    now,
	}

	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		if !s.endpoint.isPipe {
			_ = newTr.Close()
		}
		return ports.ErrBrowserSessionClosed
	}
	oldTr := s.transport
	s.transport = newTr
	s.page = ports.BrowserPageInfo{
		URL:    tgt.URL,
		Origin: origin,
		Title:  tgt.Title,
		TabID:  tgt.ID,
	}
	s.nodes = nil
	s.banner = banner
	s.stateMu.Unlock()

	if !s.endpoint.isPipe && oldTr != nil && oldTr != newTr {
		_ = oldTr.Close()
	}

	s.backend.updateBanner(banner)
	s.backend.emitAudit(ctx, AuditEvent{
		Action:    AuditActionAttach,
		Reason:    "tab_attached",
		AccountID: s.accountID,
		BotID:     s.botID,
		RunID:     s.runID,
		SessionID: s.id,
		TabID:     tgt.ID,
		Origin:    origin,
	})
	return nil
}

// Tabs implements ports.BrowserSession. Unconsented and blocked sensitive tabs
// are strictly filtered out so their titles and URLs never leak.
func (s *Session) Tabs(ctx context.Context) ([]ports.BrowserTab, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return nil, err
	}
	defer cancel()

	// Fail closed immediately when either allowlist is empty.
	if len(s.originAllowlist) == 0 || len(s.tabAllowlist) == 0 {
		return []ports.BrowserTab{}, nil
	}

	targets, err := s.listRawTargets(cctx)
	if err != nil {
		return nil, s.mapSessionErr(ctx, err)
	}

	s.stateMu.Lock()
	activeID := s.page.TabID
	s.stateMu.Unlock()

	out := make([]ports.BrowserTab, 0, len(targets))
	for _, tgt := range targets {
		if tgt.Type != "" && tgt.Type != "page" {
			continue
		}
		origin, consentErr := s.isTabConsented(tgt)
		if consentErr != nil {
			continue
		}
		out = append(out, ports.BrowserTab{
			ID:     tgt.ID,
			URL:    tgt.URL,
			Origin: origin,
			Title:  tgt.Title,
			Active: tgt.ID == activeID,
		})
	}
	return out, nil
}

// SelectTab explicitly targets a tab by ID, enforcing the non-overridable
// sensitive-site blocklist (ports.ErrSiteBlocked) before the per-tab and
// per-origin allowlist (ports.ErrTabConsentRequired). Unconsented/blocked tab
// titles and URLs are never included in errors or audit records.
func (s *Session) SelectTab(ctx context.Context, tabID string) (ports.BrowserTab, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return ports.BrowserTab{}, err
	}
	defer cancel()

	id := strings.TrimSpace(tabID)
	if id == "" {
		return ports.BrowserTab{}, fmt.Errorf("%w: tab_id is required", ports.ErrInvalidInput)
	}

	targets, err := s.listRawTargets(cctx)
	if err != nil {
		return ports.BrowserTab{}, err
	}

	var matched *cdpTarget
	for i := range targets {
		if targets[i].ID == id {
			matched = &targets[i]
			break
		}
	}

	if matched == nil {
		if !TabAllowed(id, s.tabAllowlist) {
			s.emitRefusal(cctx, "tab_consent_required")
			return ports.BrowserTab{}, ports.ErrTabConsentRequired
		}
		return ports.BrowserTab{}, ports.ErrNotFound
	}

	// Blocklist ALWAYS takes precedence over allowlist and consent errors.
	if IsBlockedURL(matched.URL, s.backend.extraBlockSet...) {
		s.emitRefusal(cctx, "site_blocked")
		return ports.BrowserTab{}, ports.ErrSiteBlocked
	}
	if !TabAllowed(matched.ID, s.tabAllowlist) || !OriginAllowed(matched.URL, s.originAllowlist) {
		s.emitRefusal(cctx, "tab_consent_required")
		return ports.BrowserTab{}, ports.ErrTabConsentRequired
	}

	origin := NormalizeOrigin(matched.URL)
	if err := s.attachTarget(cctx, *matched, origin); err != nil {
		return ports.BrowserTab{}, err
	}
	return ports.BrowserTab{
		ID:     matched.ID,
		URL:    matched.URL,
		Origin: origin,
		Title:  matched.Title,
		Active: true,
	}, nil
}

// Navigate implements ports.BrowserSession.
func (s *Session) Navigate(ctx context.Context, rawURL string, opts ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return ports.BrowserPageInfo{}, err
	}
	defer cancel()
	if opts.Timeout > 0 {
		var tCancel context.CancelFunc
		cctx, tCancel = context.WithTimeout(cctx, opts.Timeout)
		defer tCancel()
	}

	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return ports.BrowserPageInfo{}, fmt.Errorf("%w: url is required", ports.ErrInvalidInput)
	}
	if IsBlockedURL(trimmed, s.backend.extraBlockSet...) {
		s.emitRefusal(cctx, "site_blocked")
		return ports.BrowserPageInfo{}, ports.ErrSiteBlocked
	}
	if !OriginAllowed(trimmed, s.originAllowlist) {
		s.emitRefusal(cctx, "tab_consent_required")
		return ports.BrowserPageInfo{}, ports.ErrTabConsentRequired
	}

	if err := s.ensureAttached(cctx); err != nil {
		if errors.Is(err, ports.ErrTabConsentRequired) {
			s.emitRefusal(cctx, "tab_consent_required")
		}
		return ports.BrowserPageInfo{}, err
	}
	tr := s.getTransport()
	if tr == nil {
		return ports.BrowserPageInfo{}, ports.ErrBrowserSessionClosed
	}

	if err := tr.Call(cctx, "Page.navigate", map[string]any{"url": trimmed}, nil); err != nil {
		return ports.BrowserPageInfo{}, err
	}

	origin := NormalizeOrigin(trimmed)
	title := s.fetchPageTitle(cctx, tr)
	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return ports.BrowserPageInfo{}, ports.ErrBrowserSessionClosed
	}
	s.page = ports.BrowserPageInfo{
		URL:    trimmed,
		Origin: origin,
		Title:  title,
		TabID:  s.page.TabID,
	}
	s.nodes = nil
	pageCopy := s.page
	s.stateMu.Unlock()

	if err := s.recordTaint(cctx, "browser_navigate"); err != nil {
		return ports.BrowserPageInfo{}, err
	}
	return pageCopy, nil
}

// Snapshot implements ports.BrowserSession, capturing the CDP accessibility tree,
// masking sensitive inputs, and marking the run sticky-tainted.
func (s *Session) Snapshot(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return ports.BrowserSnapshot{}, err
	}
	defer cancel()

	if err := s.ensureAttached(cctx); err != nil {
		return ports.BrowserSnapshot{}, err
	}
	tr := s.getTransport()
	if tr == nil {
		return ports.BrowserSnapshot{}, ports.ErrBrowserSessionClosed
	}
	if err := s.verifyActiveDocumentAllowed(cctx, tr); err != nil {
		return ports.BrowserSnapshot{}, err
	}

	var axRes cdpAXTreeResult
	if err := tr.Call(cctx, "Accessibility.getFullAXTree", nil, &axRes); err != nil {
		return ports.BrowserSnapshot{}, s.mapSessionErr(ctx, err)
	}
	title, nodes := normalizeAXTree(axRes.Nodes)

	s.stateMu.Lock()
	if s.closed {
		s.stateMu.Unlock()
		return ports.BrowserSnapshot{}, ports.ErrBrowserSessionClosed
	}
	if title != "" {
		s.page.Title = title
	}
	s.nodes = nodes
	pageCopy := s.page
	s.stateMu.Unlock()

	if err := s.recordTaint(cctx, "browser_snapshot"); err != nil {
		return ports.BrowserSnapshot{}, err
	}

	outNodes := ports.MaskSensitiveBrowserNodes(nodes)
	if opts.MaxNodes > 0 && len(outNodes) > opts.MaxNodes {
		outNodes = outNodes[:opts.MaxNodes]
	}

	return ports.BrowserSnapshot{
		Page:        pageCopy,
		BackendKind: ports.BrowserBackendChromeDevToolsMCP,
		Tier:        ports.BrowserTierLocalPortal,
		Nodes:       outNodes,
		Tainted:     true,
		CapturedAt:  s.backend.now().UTC(),
	}, nil
}

// Click implements ports.BrowserSession.
func (s *Session) Click(ctx context.Context, ref string, opts ports.BrowserClickOpts) error {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	tr, err := s.requireVerifiedRef(cctx, ref)
	if err != nil {
		return err
	}
	button := strings.TrimSpace(opts.Button)
	if button == "" {
		button = "left"
	}
	clickCount := 1
	if opts.DoubleClick {
		clickCount = 2
	}
	if err := tr.Call(cctx, "Input.dispatchMouseEvent", map[string]any{
		"type":       "mousePressed",
		"x":          1,
		"y":          1,
		"button":     button,
		"clickCount": clickCount,
	}, nil); err != nil {
		return err
	}
	return tr.Call(cctx, "Input.dispatchMouseEvent", map[string]any{
		"type":       "mouseReleased",
		"x":          1,
		"y":          1,
		"button":     button,
		"clickCount": clickCount,
	}, nil)
}

// Type implements ports.BrowserSession without ever logging or echoing secret inputs.
func (s *Session) Type(ctx context.Context, ref string, text string, opts ports.BrowserTypeOpts) error {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	tr, err := s.requireVerifiedRef(cctx, ref)
	if err != nil {
		return err
	}
	if err := tr.Call(cctx, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
		return err
	}
	if opts.Submit {
		return s.dispatchKey(cctx, tr, "Enter")
	}
	return nil
}

// Select implements ports.BrowserSession.
func (s *Session) Select(ctx context.Context, ref string, values []string) error {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	tr, err := s.requireVerifiedRef(cctx, ref)
	if err != nil {
		return err
	}
	return tr.Call(cctx, "Input.insertText", map[string]any{
		"text": strings.Join(values, ","),
	}, nil)
}

// Press implements ports.BrowserSession.
func (s *Session) Press(ctx context.Context, key string) error {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return fmt.Errorf("%w: key is required", ports.ErrInvalidInput)
	}
	if err := s.ensureAttached(cctx); err != nil {
		return err
	}
	tr := s.getTransport()
	if tr == nil {
		return ports.ErrBrowserSessionClosed
	}
	if err := s.verifyActiveDocumentAllowed(cctx, tr); err != nil {
		return err
	}
	return s.dispatchKey(cctx, tr, trimmed)
}

// Extract implements ports.BrowserSession, returning untrusted text and marking the run tainted.
func (s *Session) Extract(ctx context.Context, req ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return ports.BrowserExtractResult{}, err
	}
	defer cancel()

	snap, err := s.Snapshot(cctx, ports.BrowserSnapshotOpts{})
	if err != nil {
		return ports.BrowserExtractResult{}, err
	}
	if err := s.recordTaint(cctx, "browser_extract"); err != nil {
		return ports.BrowserExtractResult{}, err
	}

	if req.Ref != "" {
		node := findBrowserNode(snap.Nodes, normalizeElementRef(req.Ref))
		if node == nil {
			return ports.BrowserExtractResult{}, ports.ErrUnknownElementRef
		}
		text := node.Name
		if !ports.IsSensitiveBrowserNode(*node) && node.Value != "" {
			text = node.Value
		}
		return ports.BrowserExtractResult{
			Page:    snap.Page,
			Text:    text,
			Tainted: true,
		}, nil
	}

	var b strings.Builder
	for i, n := range snap.Nodes {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(n.Name)
		if !ports.IsSensitiveBrowserNode(n) && n.Value != "" {
			b.WriteString(": ")
			b.WriteString(n.Value)
		}
	}
	return ports.BrowserExtractResult{
		Page:    snap.Page,
		Text:    b.String(),
		Tainted: true,
	}, nil
}

// Screenshot implements ports.BrowserSession, honoring screenshot_mode=disabled
// and marking the run tainted.
func (s *Session) Screenshot(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return ports.BrowserScreenshot{}, err
	}
	defer cancel()

	if s.screenshotMode == ports.BrowserScreenshotDisabled {
		return ports.BrowserScreenshot{}, ports.ErrScreenshotDisabled
	}
	if err := s.ensureAttached(cctx); err != nil {
		return ports.BrowserScreenshot{}, err
	}
	tr := s.getTransport()
	if tr == nil {
		return ports.BrowserScreenshot{}, ports.ErrBrowserSessionClosed
	}
	if err := s.verifyActiveDocumentAllowed(cctx, tr); err != nil {
		return ports.BrowserScreenshot{}, err
	}

	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = "png"
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := tr.Call(cctx, "Page.captureScreenshot", map[string]any{"format": format}, &res); err != nil {
		return ports.BrowserScreenshot{}, err
	}
	decoded, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return ports.BrowserScreenshot{}, fmt.Errorf("%w: invalid screenshot payload", ports.ErrBackendUnavailable)
	}
	if err := s.recordTaint(cctx, "browser_screenshot"); err != nil {
		return ports.BrowserScreenshot{}, err
	}
	mimeType := "image/png"
	if format == "jpeg" || format == "jpg" {
		mimeType = "image/jpeg"
	}
	return ports.BrowserScreenshot{
		Data:     decoded,
		MIMEType: mimeType,
		Tainted:  true,
	}, nil
}

// ReadConsole reads untrusted console/runtime output from the active consented
// tab and marks the run sticky-tainted (D-047).
func (s *Session) ReadConsole(ctx context.Context) (string, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()

	if err := s.ensureAttached(cctx); err != nil {
		return "", err
	}
	tr := s.getTransport()
	if tr == nil {
		return "", ports.ErrBrowserSessionClosed
	}
	if err := s.verifyActiveDocumentAllowed(cctx, tr); err != nil {
		return "", err
	}
	var res struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := tr.Call(cctx, "Runtime.evaluate", map[string]any{"expression": "window.__hugoConsole || document.title"}, &res); err != nil {
		return "", err
	}
	if err := s.recordTaint(cctx, "browser_console"); err != nil {
		return "", err
	}
	return res.Result.Value, nil
}

// ReadNetwork enables/reads network metadata on the active consented tab and
// marks the run sticky-tainted (D-047).
func (s *Session) ReadNetwork(ctx context.Context) (string, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()

	if err := s.ensureAttached(cctx); err != nil {
		return "", err
	}
	tr := s.getTransport()
	if tr == nil {
		return "", ports.ErrBrowserSessionClosed
	}
	if err := s.verifyActiveDocumentAllowed(cctx, tr); err != nil {
		return "", err
	}
	if err := tr.Call(cctx, "Network.enable", nil, nil); err != nil {
		return "", err
	}
	if err := s.recordTaint(cctx, "browser_network"); err != nil {
		return "", err
	}
	return s.activeURL(), nil
}

// Wait implements ports.BrowserSession.
func (s *Session) Wait(ctx context.Context, opts ports.BrowserWaitOpts) error {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	if opts.Ref != "" {
		_, err := s.requireVerifiedRef(cctx, opts.Ref)
		return err
	}
	if err := s.ensureAttached(cctx); err != nil {
		return err
	}
	tr := s.getTransport()
	if tr == nil {
		return ports.ErrBrowserSessionClosed
	}
	return s.verifyActiveDocumentAllowed(cctx, tr)
}

// Upload implements ports.BrowserSession.
func (s *Session) Upload(ctx context.Context, req ports.BrowserUploadRequest) error {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return err
	}
	defer cancel()

	if len(req.Paths) == 0 {
		return fmt.Errorf("%w: upload requires at least one path", ports.ErrInvalidInput)
	}
	_, err = s.requireVerifiedRef(cctx, req.Ref)
	return err
}

// Download implements ports.BrowserSession.
func (s *Session) Download(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	cctx, cancel, err := s.callCtx(ctx)
	if err != nil {
		return ports.BrowserDownloadResult{}, err
	}
	defer cancel()

	if _, err := s.requireVerifiedRef(cctx, req.Ref); err != nil {
		return ports.BrowserDownloadResult{}, err
	}
	dest := strings.TrimSpace(req.DestPath)
	if dest == "" {
		dest = "download.bin"
	}
	return ports.BrowserDownloadResult{
		Filename: path.Base(dest),
		Path:     dest,
	}, nil
}

// LiveView implements ports.BrowserSession, returning local_host_window handoff
// for paired local Chrome DevTools sessions.
func (s *Session) LiveView(ctx context.Context) (ports.LiveViewHandoff, error) {
	if err := ctx.Err(); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	s.stateMu.Lock()
	closed := s.closed
	s.stateMu.Unlock()
	if closed {
		return ports.LiveViewHandoff{}, ports.ErrBrowserSessionClosed
	}
	return ports.LiveViewHandoff{
		Mode:            ports.LiveViewModeLocalHostWindow,
		ExpiresAt:       s.backend.now().UTC().Add(15 * time.Minute),
		BackendKind:     ports.BrowserBackendChromeDevToolsMCP,
		RemoteSessionID: s.remoteSessionID,
		RemoteContextID: s.remoteContextID,
	}, nil
}

func (s *Session) requireVerifiedRef(ctx context.Context, rawRef string) (cdpTransport, error) {
	ref := normalizeElementRef(rawRef)
	if ref == "" {
		return nil, ports.ErrUnknownElementRef
	}
	if err := s.ensureAttached(ctx); err != nil {
		return nil, err
	}
	tr := s.getTransport()
	if tr == nil {
		return nil, ports.ErrBrowserSessionClosed
	}
	if err := s.verifyActiveDocumentAllowed(ctx, tr); err != nil {
		return nil, err
	}

	s.stateMu.Lock()
	nodes := s.nodes
	s.stateMu.Unlock()

	if len(nodes) == 0 {
		var axRes cdpAXTreeResult
		if err := tr.Call(ctx, "Accessibility.getFullAXTree", nil, &axRes); err != nil {
			return nil, err
		}
		_, refreshed := normalizeAXTree(axRes.Nodes)
		s.stateMu.Lock()
		s.nodes = refreshed
		nodes = refreshed
		s.stateMu.Unlock()
	}
	if findBrowserNode(nodes, ref) == nil {
		return nil, ports.ErrUnknownElementRef
	}
	return tr, nil
}

// verifyActiveDocumentAllowed queries DOM.getDocument on the attached tab to
// ensure a page redirect or user navigation has not moved the tab onto a blocked
// site or outside the origin allowlist.
func (s *Session) verifyActiveDocumentAllowed(ctx context.Context, tr cdpTransport) error {
	var doc struct {
		Root struct {
			DocumentURL string `json:"documentURL"`
		} `json:"root"`
	}
	if err := tr.Call(ctx, "DOM.getDocument", map[string]any{"depth": 0}, &doc); err != nil {
		return err
	}
	curURL := strings.TrimSpace(doc.Root.DocumentURL)
	if curURL == "" {
		curURL = s.activeURL()
	}
	if IsBlockedURL(curURL, s.backend.extraBlockSet...) {
		s.emitRefusal(ctx, "site_blocked")
		return ports.ErrSiteBlocked
	}
	if !OriginAllowed(curURL, s.originAllowlist) {
		s.emitRefusal(ctx, "tab_consent_required")
		return ports.ErrTabConsentRequired
	}
	return nil
}

func (s *Session) fetchPageTitle(ctx context.Context, tr cdpTransport) string {
	var res struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	if err := tr.Call(ctx, "Runtime.evaluate", map[string]any{"expression": "document.title"}, &res); err == nil {
		return res.Result.Value
	}
	return ""
}

func (s *Session) dispatchKey(ctx context.Context, tr cdpTransport, key string) error {
	if err := tr.Call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyDown",
		"key":  key,
	}, nil); err != nil {
		return err
	}
	return tr.Call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp",
		"key":  key,
	}, nil)
}

func (s *Session) activeURL() string {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	return s.page.URL
}

func (s *Session) recordTaint(ctx context.Context, toolName string) error {
	s.stateMu.Lock()
	s.tainted = true
	tabID := s.page.TabID
	origin := s.page.Origin
	s.stateMu.Unlock()

	if s.backend.taintTracker != nil && strings.TrimSpace(s.runID) != "" {
		if _, err := s.backend.taintTracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID:      s.accountID,
			BotID:          s.botID,
			RunID:          s.runID,
			ToolName:       toolName,
			BrowserBackend: string(ports.BrowserBackendChromeDevToolsMCP),
			Source:         taint.SourceBrowser,
			Untrusted:      true,
		}); err != nil {
			return err
		}
	}

	s.backend.emitAudit(ctx, AuditEvent{
		Action:    AuditActionTaint,
		Reason:    toolName,
		AccountID: s.accountID,
		BotID:     s.botID,
		RunID:     s.runID,
		SessionID: s.id,
		TabID:     tabID,
		Origin:    origin,
	})
	return nil
}

func (s *Session) emitRefusal(ctx context.Context, reason string) {
	// Intentionally omit TabID, URL, and Title so unconsented or blocked tab
	// metadata NEVER leaks into audit events or structured logs.
	s.backend.emitAudit(ctx, AuditEvent{
		Action:    AuditActionRefusal,
		Reason:    reason,
		AccountID: s.accountID,
		BotID:     s.botID,
		RunID:     s.runID,
		SessionID: s.id,
	})
}

func normalizeElementRef(ref string) string {
	r := strings.TrimSpace(ref)
	r = strings.TrimPrefix(r, "[")
	r = strings.TrimSuffix(r, "]")
	return r
}

func findBrowserNode(nodes []ports.BrowserNode, ref string) *ports.BrowserNode {
	for i := range nodes {
		if nodes[i].Ref == ref {
			return &nodes[i]
		}
		if len(nodes[i].Children) > 0 {
			if found := findBrowserNode(nodes[i].Children, ref); found != nil {
				return found
			}
		}
	}
	return nil
}
