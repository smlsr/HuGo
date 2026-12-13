// Package exttab implements HUGO's MV3 browser-extension "Work in my tab"
// backend (EXT-TAB, DESIGN §10.3/§10.4).
//
// It exposes consented tabs from the user's real browser behind the same
// ports.BrowserBackend and ports.BrowserSession interfaces used by
// internal/browser/actions and internal/browser/snapshot, so skills and
// browser_* tools run unchanged against either the bot's browser or the
// person's consented tab.
//
// Security invariants enforced on every call:
//   - Non-overridable sensitive-site & restricted-scheme blocklist via
//     internal/browser/sitepolicy (banking, password managers, health portals,
//     cloud metadata, chrome://, file://, etc.) can never be bypassed.
//   - Per-site, per-session explicit consent is required before any tab read
//     or action; unconsented tabs return ErrConsentRequired ("consent_required")
//     and dispatch zero actions to the page.
//   - A visible control banner remains active on the tab throughout bot
//     control and is cleared immediately upon revoke or session close.
//   - Sensitive inputs (passwords, OTP, payment, credentials) are always
//     masked empty in snapshots, and every read is marked Tainted=true and
//     recorded on the run's sticky taint.Tracker.
package exttab

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/browser/sitepolicy"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for EXT-TAB.
	LogEvent = "ext.ext_tab"

	// AdapterName identifies this Tier-2 browser backend adapter in metadata/logs.
	AdapterName = "exttab"

	defaultServiceName = "hugod"
)

// ErrConsentRequired wraps ports.ErrTabConsentRequired with the canonical
// machine code "consent_required" required by EXT-TAB AC-2.
var ErrConsentRequired = fmt.Errorf("%w: consent_required", ports.ErrTabConsentRequired)

// BannerState represents the visible control banner displayed at the top of a
// browser tab whenever a bot holds active consented control.
type BannerState struct {
	Active    bool      `json:"active"`
	BotID     string    `json:"bot_id,omitempty"`
	SessionID string    `json:"session_id,omitempty"`
	TabID     string    `json:"tab_id,omitempty"`
	Origin    string    `json:"origin,omitempty"`
	Message   string    `json:"message,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// ConsentGrant records a revocable per-site, per-session consent grant for one
// browser tab.
type ConsentGrant struct {
	ID        string     `json:"id"`
	AccountID string     `json:"account_id"`
	BotID     string     `json:"bot_id"`
	SessionID string     `json:"session_id"`
	TabID     string     `json:"tab_id"`
	Origin    string     `json:"origin"`
	GrantedAt time.Time  `json:"granted_at"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
	Active    bool       `json:"active"`
}

// ExtensionTab describes a tab reported by the connected MV3 browser extension.
type ExtensionTab struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Origin string `json:"origin,omitempty"`
	Title  string `json:"title,omitempty"`
	Active bool   `json:"active,omitempty"`
}

// TabSnapshotPayload carries the raw accessibility-tree snapshot captured by
// the extension content script in a consented tab.
type TabSnapshotPayload struct {
	URL         string              `json:"url"`
	Title       string              `json:"title"`
	Nodes       []ports.BrowserNode `json:"nodes"`
	CompactTree string              `json:"compact_tree,omitempty"`
}

// TabTransport abstracts the communication channel between hugod and the MV3
// browser extension (native messaging host or paired bridge) so exttab can be
// tested deterministically with fakes and wired cleanly into hugod.
type TabTransport interface {
	Ping(ctx context.Context) error
	ListTabs(ctx context.Context) ([]ExtensionTab, error)
	SetBanner(ctx context.Context, tabID string, state BannerState) error
	Navigate(ctx context.Context, tabID, rawURL string, opts ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error)
	Snapshot(ctx context.Context, tabID string, opts ports.BrowserSnapshotOpts) (TabSnapshotPayload, error)
	Click(ctx context.Context, tabID, ref string, opts ports.BrowserClickOpts) error
	Type(ctx context.Context, tabID, ref, text string, opts ports.BrowserTypeOpts) error
	Select(ctx context.Context, tabID, ref string, values []string) error
	Press(ctx context.Context, tabID, key string) error
	Extract(ctx context.Context, tabID string, req ports.BrowserExtractRequest) (ports.BrowserExtractResult, error)
	Screenshot(ctx context.Context, tabID string, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error)
	Wait(ctx context.Context, tabID string, opts ports.BrowserWaitOpts) error
	Upload(ctx context.Context, tabID string, req ports.BrowserUploadRequest) error
	Download(ctx context.Context, tabID string, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error)
}

// Config configures the MV3 extension tab browser backend.
type Config struct {
	// Enabled controls whether the local extension tab backend is opted in.
	// Defaults to false (fail-closed).
	Enabled bool

	// Transport bridges RPC calls to the connected MV3 browser extension.
	Transport TabTransport

	// SitePolicy enforces HUGO's non-overridable sensitive-site blocklist.
	// When nil, New allocates an Evaluator with the embedded defaults.yaml.
	SitePolicy *sitepolicy.Evaluator

	// ExtraBlockedDomains adds non-overridable org/user blocklist patterns.
	ExtraBlockedDomains []string

	// TaintTracker records sticky untrusted browser observations on every read.
	// When nil, New allocates an internal *taint.Tracker.
	TaintTracker *taint.Tracker

	// Logger receives structured ext.ext_tab events without secrets or unconsented tab URLs.
	Logger *slog.Logger

	// Now provides a deterministic clock for tests. Defaults to time.Now.
	Now func() time.Time

	// BannerObserver optionally observes every visible banner state transition.
	BannerObserver func(state BannerState)
}

// Backend implements ports.BrowserBackend over consented browser extension tabs.
// Safe for concurrent use.
type Backend struct {
	cfg           Config
	transport     TabTransport
	sitePolicy    *sitepolicy.Evaluator
	taintTracker  *taint.Tracker
	logger        *slog.Logger
	now           func() time.Time
	seq           atomic.Int64
	mu            sync.Mutex
	closed        bool
	grants        map[string]*ConsentGrant
	sessions      map[string]*Session
	bannerByTab   map[string]BannerState
	bannerHistory []BannerState
}

var _ ports.BrowserBackend = (*Backend)(nil)

// New constructs an exttab Backend with fail-closed defaults.
func New(cfg Config) (*Backend, error) {
	pol := cfg.SitePolicy
	if pol == nil {
		var err error
		pol, err = sitepolicy.New(sitepolicy.Config{
			OrgBlocklist: cfg.ExtraBlockedDomains,
		})
		if err != nil {
			return nil, fmt.Errorf("exttab: initialize site policy: %w", err)
		}
	}
	tracker := cfg.TaintTracker
	if tracker == nil {
		tracker = taint.New()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			defaultServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	return &Backend{
		cfg:          cfg,
		transport:    cfg.Transport,
		sitePolicy:   pol,
		taintTracker: tracker,
		logger:       logger,
		now:          nowFn,
		grants:       make(map[string]*ConsentGrant),
		sessions:     make(map[string]*Session),
		bannerByTab:  make(map[string]BannerState),
	}, nil
}

// Kind implements ports.BrowserBackend using the canonical Tier-2 local tab
// kind so sitepolicy, snapshot, actions, and conformance suites interoperate.
func (b *Backend) Kind() ports.BrowserBackendKind {
	return ports.BrowserBackendChromeDevToolsMCP
}

// Adapter returns the stable adapter identifier ("exttab").
func (b *Backend) Adapter() string {
	return AdapterName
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

// TaintTracker returns the sticky taint tracker updated on every page read.
func (b *Backend) TaintTracker() *taint.Tracker {
	return b.taintTracker
}

// BannerState returns the latest banner state recorded for tabID.
func (b *Backend) BannerState(tabID string) BannerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.bannerByTab[strings.TrimSpace(tabID)]
}

// BannerHistory returns a copy of all banner state transitions observed.
func (b *Backend) BannerHistory() []BannerState {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.bannerHistory)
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
			Kind:      b.Kind(),
			State:     ports.BrowserHealthUnhealthy,
			CheckedAt: checkedAt,
			Message:   "exttab backend closed",
		}, nil
	}
	if !b.cfg.Enabled {
		return ports.BrowserBackendHealth{
			Kind:      b.Kind(),
			State:     ports.BrowserHealthDisabled,
			CheckedAt: checkedAt,
			Message:   "exttab disabled by local opt-in policy",
		}, nil
	}
	if b.transport == nil {
		return ports.BrowserBackendHealth{
			Kind:      b.Kind(),
			State:     ports.BrowserHealthUnhealthy,
			CheckedAt: checkedAt,
			Message:   "extension transport not connected",
		}, nil
	}

	start := time.Now()
	if err := b.transport.Ping(ctx); err != nil {
		return ports.BrowserBackendHealth{
			Kind:      b.Kind(),
			State:     ports.BrowserHealthUnhealthy,
			LatencyMS: time.Since(start).Milliseconds(),
			CheckedAt: checkedAt,
			Message:   "extension transport unreachable",
		}, nil
	}
	return ports.BrowserBackendHealth{
		Kind:      b.Kind(),
		State:     ports.BrowserHealthHealthy,
		LatencyMS: time.Since(start).Milliseconds(),
		CheckedAt: checkedAt,
		Message:   "extension tab bridge ready",
	}, nil
}

// GrantConsent records a revocable per-site, per-session consent grant for one
// browser tab after enforcing the non-overridable sensitive-site blocklist.
func (b *Backend) GrantConsent(grant ConsentGrant) error {
	origin, err := normalizeOrigin(grant.Origin)
	if err != nil {
		return fmt.Errorf("%w: invalid origin", ports.ErrInvalidInput)
	}
	blocked, reason, err := b.sitePolicy.IsBlocked(context.Background(), origin)
	if err != nil {
		return err
	}
	if blocked {
		b.emitLog(context.Background(), grant.AccountID, grant.BotID, "", "grant_consent", "blocked_site", "site_blocked")
		return fmt.Errorf("%w: %s", ports.ErrSiteBlocked, reason)
	}

	tabID := strings.TrimSpace(grant.TabID)
	if tabID == "" {
		return fmt.Errorf("%w: tab_id is required", ports.ErrInvalidInput)
	}
	botID := strings.TrimSpace(grant.BotID)
	if botID == "" {
		return fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	accountID := strings.TrimSpace(grant.AccountID)
	if accountID == "" {
		return fmt.Errorf("%w: account_id is required", ports.ErrInvalidInput)
	}
	sessionID := strings.TrimSpace(grant.SessionID)
	if sessionID == "" {
		return fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return ports.ErrBackendUnavailable
	}

	if grant.ID == "" {
		grant.ID = fmt.Sprintf("extgrant-%d", b.seq.Add(1))
	}
	grant.Origin = origin
	grant.TabID = tabID
	grant.BotID = botID
	grant.AccountID = accountID
	grant.SessionID = sessionID
	if grant.GrantedAt.IsZero() {
		grant.GrantedAt = b.now().UTC()
	}
	grant.Active = true
	grant.RevokedAt = nil

	copyGrant := grant
	b.grants[grantKey(copyGrant.AccountID, copyGrant.SessionID, copyGrant.BotID, copyGrant.TabID, copyGrant.Origin)] = &copyGrant
	b.emitLog(context.Background(), copyGrant.AccountID, copyGrant.BotID, "", "grant_consent", "consent_granted", "")
	return nil
}

// RevokeTab immediately revokes all active consent grants for tabID, cancels
// any in-flight operations targeting tabID, and clears the visible banner.
func (b *Backend) RevokeTab(ctx context.Context, tabID string) error {
	tid := strings.TrimSpace(tabID)
	if tid == "" {
		return nil
	}
	revokedAt := b.now().UTC()
	b.mu.Lock()
	for _, g := range b.grants {
		if g.TabID == tid && g.Active {
			g.Active = false
			t := revokedAt
			g.RevokedAt = &t
		}
	}
	sessions := make([]*Session, 0, len(b.sessions))
	for _, s := range b.sessions {
		sessions = append(sessions, s)
	}
	b.mu.Unlock()

	for _, s := range sessions {
		s.cancelAndClearBannerForTab(tid)
	}

	b.emitLog(ctx, "", "", "", "revoke_tab", "consent_revoked", "")
	return b.updateBanner(ctx, tid, BannerState{
		Active:    false,
		TabID:     tid,
		Message:   "Tab control revoked by user",
		UpdatedAt: revokedAt,
	})
}

// RevokeSession immediately revokes every consent grant scoped to sessionID,
// cancels its in-flight operations, and clears visible banners on tabs that no
// longer have another active session grant.
func (b *Backend) RevokeSession(ctx context.Context, sessionID string) error {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil
	}
	revokedAt := b.now().UTC()
	affectedTabs := make(map[string]struct{})
	b.mu.Lock()
	for _, g := range b.grants {
		if g.SessionID == sid && g.Active {
			g.Active = false
			t := revokedAt
			g.RevokedAt = &t
			affectedTabs[g.TabID] = struct{}{}
		}
	}
	sess := b.sessions[sid]
	tabsToClear := make([]string, 0, len(affectedTabs))
	for tid := range affectedTabs {
		if !b.hasActiveGrantForTabLocked(tid) {
			tabsToClear = append(tabsToClear, tid)
		}
	}
	b.mu.Unlock()

	if sess != nil {
		sess.cancelAndClearBannerForTab("")
	}

	var firstErr error
	for _, tid := range tabsToClear {
		if err := b.updateBanner(ctx, tid, BannerState{
			Active:    false,
			SessionID: sid,
			TabID:     tid,
			Message:   "Session tab control revoked",
			UpdatedAt: revokedAt,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	b.emitLog(ctx, "", "", "", "revoke_session", "consent_revoked", "")
	return firstErr
}

// RevokeAll immediately revokes every active tab consent grant across all
// sessions, cancels all in-flight operations, and clears every visible banner.
func (b *Backend) RevokeAll(ctx context.Context) error {
	revokedAt := b.now().UTC()
	affectedTabs := make(map[string]struct{})
	b.mu.Lock()
	for _, g := range b.grants {
		if g.Active {
			g.Active = false
			t := revokedAt
			g.RevokedAt = &t
			affectedTabs[g.TabID] = struct{}{}
		}
	}
	for tid, st := range b.bannerByTab {
		if st.Active {
			affectedTabs[tid] = struct{}{}
		}
	}
	sessions := make([]*Session, 0, len(b.sessions))
	for _, s := range b.sessions {
		sessions = append(sessions, s)
	}
	b.mu.Unlock()

	for _, s := range sessions {
		s.cancelAndClearBannerForTab("")
	}

	var firstErr error
	for tid := range affectedTabs {
		if err := b.updateBanner(ctx, tid, BannerState{
			Active:    false,
			TabID:     tid,
			Message:   "All tab consents revoked",
			UpdatedAt: revokedAt,
		}); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	b.emitLog(ctx, "", "", "", "revoke_all", "consent_revoked", "")
	return firstErr
}

// Open implements ports.BrowserBackend. It enforces opt-in, loopback-only
// endpoint validation (when specified), and sensitive-site policy before
// creating a session bound to explicit per-site, per-session consent.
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

	if strings.TrimSpace(req.EndpointURL) != "" {
		if err := validateLoopbackEndpoint(req.EndpointURL); err != nil {
			b.emitLog(ctx, req.AccountID, req.BotID, req.RunID, "open", "error", "non_loopback_refused")
			return nil, err
		}
	}

	if !b.cfg.Enabled || !req.LocalOptInEnabled {
		b.emitLog(ctx, req.AccountID, req.BotID, req.RunID, "open", "denied", "backend_disabled")
		return nil, ports.ErrBrowserBackendDisabled
	}

	if b.transport == nil {
		return nil, ports.ErrBackendUnavailable
	}

	if origin := strings.TrimSpace(req.SiteOrigin); origin != "" {
		blocked, reason, err := b.sitePolicy.IsBlocked(ctx, origin)
		if err != nil {
			return nil, err
		}
		if blocked {
			b.emitLog(ctx, req.AccountID, req.BotID, req.RunID, "open", "blocked_site", "site_blocked")
			return nil, fmt.Errorf("%w: %s", ports.ErrSiteBlocked, reason)
		}
	}

	accountID := strings.TrimSpace(req.AccountID)
	botID := strings.TrimSpace(req.BotID)
	if accountID == "" || botID == "" {
		return nil, fmt.Errorf("%w: account_id and bot_id are required", ports.ErrInvalidInput)
	}

	sessID := fmt.Sprintf("exttab-sess-%d", b.seq.Add(1))
	sess := &Session{
		id:             sessID,
		backend:        b,
		accountID:      accountID,
		botID:          botID,
		runID:          strings.TrimSpace(req.RunID),
		screenshotMode: req.ScreenshotMode,
		refMap:         make(map[string]string),
		activeOps:      make(map[uint64]inFlightOp),
	}
	if sess.screenshotMode == "" {
		sess.screenshotMode = ports.BrowserScreenshotOnDemand
	}

	// Pre-validate session-scoped allowlist grants before acquiring b.mu so
	// insertion of both the session and its grants is atomic with b.closed.
	var pendingGrants []ConsentGrant
	if sess.accountID != "" && sess.botID != "" && len(req.OriginAllowlist) > 0 && len(req.TabAllowlist) > 0 {
		grantedAt := b.now().UTC()
		for _, rawOrigin := range req.OriginAllowlist {
			origin, err := normalizeOrigin(rawOrigin)
			if err != nil {
				continue
			}
			blocked, _, err := b.sitePolicy.IsBlocked(ctx, origin)
			if err != nil || blocked {
				continue
			}
			for _, rawTab := range req.TabAllowlist {
				tid := strings.TrimSpace(rawTab)
				if tid == "" {
					continue
				}
				pendingGrants = append(pendingGrants, ConsentGrant{
					ID:        fmt.Sprintf("extgrant-%d", b.seq.Add(1)),
					AccountID: sess.accountID,
					BotID:     sess.botID,
					SessionID: sess.id,
					TabID:     tid,
					Origin:    origin,
					GrantedAt: grantedAt,
					Active:    true,
				})
			}
		}
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil, ports.ErrBackendUnavailable
	}
	b.sessions[sess.id] = sess
	for i := range pendingGrants {
		g := pendingGrants[i]
		b.grants[grantKey(g.AccountID, g.SessionID, g.BotID, g.TabID, g.Origin)] = &g
	}
	b.mu.Unlock()

	for _, g := range pendingGrants {
		b.emitLog(ctx, g.AccountID, g.BotID, sess.runID, "grant_consent", "consent_granted", "")
	}
	b.emitLog(ctx, sess.accountID, sess.botID, sess.runID, "open", "ok", "")
	return sess, nil
}

// Close closes all active sessions, revokes session banners, and closes the
// backend idempotently.
func (b *Backend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	sessions := make([]*Session, 0, len(b.sessions))
	for _, s := range b.sessions {
		sessions = append(sessions, s)
	}
	b.mu.Unlock()

	var firstErr error
	for _, s := range sessions {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Backend) updateBanner(ctx context.Context, tabID string, state BannerState) error {
	tid := strings.TrimSpace(tabID)
	if state.UpdatedAt.IsZero() {
		state.UpdatedAt = b.now().UTC()
	}
	state.TabID = tid

	b.mu.Lock()
	b.bannerByTab[tid] = state
	b.bannerHistory = append(b.bannerHistory, state)
	obs := b.cfg.BannerObserver
	b.mu.Unlock()

	if obs != nil {
		obs(state)
	}
	if b.transport != nil && tid != "" {
		return b.transport.SetBanner(ctx, tid, state)
	}
	return nil
}

// activateBannerIfConsented atomically verifies that the caller's consent grant
// is still active before recording an active banner, preventing a concurrently
// revoked session from re-enabling a cleared banner.
func (b *Backend) activateBannerIfConsented(
	ctx context.Context,
	accountID, sessionID, botID, tabID, origin string,
	state BannerState,
) error {
	tid := strings.TrimSpace(tabID)
	if state.UpdatedAt.IsZero() {
		state.UpdatedAt = b.now().UTC()
	}
	state.TabID = tid
	state.Active = true

	b.mu.Lock()
	if _, ok := b.hasConsentLocked(accountID, sessionID, botID, tid, origin); !ok {
		b.mu.Unlock()
		return ErrConsentRequired
	}
	b.bannerByTab[tid] = state
	b.bannerHistory = append(b.bannerHistory, state)
	obs := b.cfg.BannerObserver
	b.mu.Unlock()

	if obs != nil {
		obs(state)
	}
	if b.transport != nil && tid != "" {
		return b.transport.SetBanner(ctx, tid, state)
	}
	return nil
}

func (b *Backend) hasActiveGrantForTabLocked(tabID string) bool {
	now := b.now().UTC()
	for _, g := range b.grants {
		if !g.Active || g.RevokedAt != nil {
			continue
		}
		if g.ExpiresAt != nil && !now.Before(*g.ExpiresAt) {
			continue
		}
		if g.TabID == tabID {
			return true
		}
	}
	return false
}

func (b *Backend) hasActiveGrantForTab(tabID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hasActiveGrantForTabLocked(tabID)
}

func (b *Backend) hasConsentLocked(accountID, sessionID, botID, tabID, origin string) (*ConsentGrant, bool) {
	if accountID == "" || sessionID == "" || botID == "" || tabID == "" || origin == "" {
		return nil, false
	}
	now := b.now().UTC()
	for _, g := range b.grants {
		if !g.Active || g.RevokedAt != nil {
			continue
		}
		if g.ExpiresAt != nil && !now.Before(*g.ExpiresAt) {
			continue
		}
		if g.AccountID != accountID || g.SessionID != sessionID || g.BotID != botID || g.TabID != tabID || g.Origin != origin {
			continue
		}
		cp := *g
		return &cp, true
	}
	return nil, false
}

func (b *Backend) hasConsent(accountID, sessionID, botID, tabID, origin string) (*ConsentGrant, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.hasConsentLocked(accountID, sessionID, botID, tabID, origin)
}

func (b *Backend) emitLog(ctx context.Context, accountID, botID, runID, action, outcome, errCode string) {
	if b.logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("event", LogEvent),
		slog.String("adapter", AdapterName),
		slog.String("action", action),
		slog.String("outcome", outcome),
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	}
	if errCode != "" {
		attrs = append(attrs, slog.String("error_code", errCode))
	}
	b.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent, attrs...)
}

type inFlightOp struct {
	tabID  string
	cancel context.CancelFunc
}

// Session implements ports.BrowserSession over consented MV3 extension tabs.
type Session struct {
	id             string
	backend        *Backend
	accountID      string
	botID          string
	runID          string
	screenshotMode ports.BrowserScreenshotMode

	mu            sync.Mutex
	closed        bool
	activeTabID   string
	activeOrigin  string
	activeURL     string
	activeBanner  bool
	refMap        map[string]string // stable key -> ref
	nextRefSeq    int
	lastSnapNodes []ports.BrowserNode
	opSeq         uint64
	activeOps     map[uint64]inFlightOp
}

var _ ports.BrowserSession = (*Session)(nil)

func (s *Session) ID() string                            { return s.id }
func (s *Session) BackendKind() ports.BrowserBackendKind { return s.backend.Kind() }
func (s *Session) RemoteSessionID() string               { return s.id }
func (s *Session) RemoteContextID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeTabID
}

func (s *Session) beginTabOp(ctx context.Context, tabID string) (context.Context, func()) {
	opCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		return opCtx, func() {}
	}
	s.opSeq++
	id := s.opSeq
	if s.activeOps == nil {
		s.activeOps = make(map[uint64]inFlightOp)
	}
	s.activeOps[id] = inFlightOp{tabID: tabID, cancel: cancel}
	s.mu.Unlock()

	return opCtx, func() {
		s.mu.Lock()
		delete(s.activeOps, id)
		s.mu.Unlock()
		cancel()
	}
}

func (s *Session) cancelAndClearBannerForTab(tabID string) {
	s.mu.Lock()
	if tabID == "" || s.activeTabID == tabID {
		s.activeBanner = false
	}
	cancels := make([]context.CancelFunc, 0, len(s.activeOps))
	for id, op := range s.activeOps {
		if tabID == "" || op.tabID == tabID {
			cancels = append(cancels, op.cancel)
			delete(s.activeOps, id)
		}
	}
	s.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}
}

func tabLiveOrigin(t ExtensionTab) (origin string, isBlank bool) {
	trimmedURL := strings.TrimSpace(t.URL)
	if trimmedURL != "" {
		if strings.EqualFold(trimmedURL, "about:blank") {
			return "", true
		}
		if norm, err := normalizeOrigin(trimmedURL); err == nil {
			return norm, false
		}
		return "", false
	}
	if strings.TrimSpace(t.Origin) != "" {
		if norm, err := normalizeOrigin(t.Origin); err == nil {
			return norm, false
		}
	}
	return "", true
}

func (s *Session) verifyReturnedURL(ctx context.Context, tabID, rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", nil
	}
	blocked, reason, err := s.backend.sitePolicy.IsBlocked(ctx, trimmed)
	if err != nil {
		return "", err
	}
	if blocked {
		s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "post_site_check", "blocked_site", "site_blocked")
		return "", fmt.Errorf("%w: %s", ports.ErrSiteBlocked, reason)
	}
	origin, err := normalizeOrigin(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid returned url", ports.ErrSiteBlocked)
	}
	if _, ok := s.backend.hasConsent(s.accountID, s.id, s.botID, tabID, origin); !ok {
		s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "post_consent_check", "consent_required", "consent_required")
		return "", ErrConsentRequired
	}
	return origin, nil
}

func (s *Session) ensureOpen() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrBrowserSessionClosed
	}
	return nil
}

// resolveConsentedTab locates a consented, non-blocked extension tab and
// ensures the visible tab control banner is active BEFORE any page operation.
func (s *Session) resolveConsentedTab(ctx context.Context, targetURL string) (ExtensionTab, error) {
	if err := s.ensureOpen(); err != nil {
		return ExtensionTab{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExtensionTab{}, err
	}

	if targetURL != "" {
		blocked, reason, err := s.backend.sitePolicy.IsBlocked(ctx, targetURL)
		if err != nil {
			return ExtensionTab{}, err
		}
		if blocked {
			s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "site_check", "blocked_site", "site_blocked")
			return ExtensionTab{}, fmt.Errorf("%w: %s", ports.ErrSiteBlocked, reason)
		}
	}

	tabs, err := s.backend.transport.ListTabs(ctx)
	if err != nil {
		return ExtensionTab{}, fmt.Errorf("%w: %v", ports.ErrBackendUnavailable, err)
	}

	var targetOrigin string
	if targetURL != "" {
		targetOrigin, err = normalizeOrigin(targetURL)
		if err != nil {
			return ExtensionTab{}, fmt.Errorf("%w: invalid target url", ports.ErrSiteBlocked)
		}
	}

	s.mu.Lock()
	preferredTabID := s.activeTabID
	s.mu.Unlock()

	var chosen *ExtensionTab
	var chosenOrigin string

	for i := range tabs {
		t := tabs[i]
		tabOrigin, isBlank := tabLiveOrigin(t)

		// Re-verify site blocklist on the tab's live URL even if consented earlier.
		if trimmedURL := strings.TrimSpace(t.URL); trimmedURL != "" && !isBlank {
			if blocked, _, _ := s.backend.sitePolicy.IsBlocked(ctx, trimmedURL); blocked {
				continue
			}
		}

		var checkOrigin string
		if targetOrigin != "" {
			// When navigating an existing non-blank tab, require active consent
			// on BOTH its current live origin AND the target origin so a bot can
			// never hijack an unconsented personal tab.
			if !isBlank {
				if tabOrigin == "" {
					continue
				}
				if _, ok := s.backend.hasConsent(s.accountID, s.id, s.botID, t.ID, tabOrigin); !ok {
					continue
				}
			}
			checkOrigin = targetOrigin
		} else {
			if tabOrigin == "" {
				continue
			}
			checkOrigin = tabOrigin
		}

		if _, ok := s.backend.hasConsent(s.accountID, s.id, s.botID, t.ID, checkOrigin); !ok {
			continue
		}

		if preferredTabID != "" && t.ID == preferredTabID {
			cp := t
			chosen = &cp
			chosenOrigin = checkOrigin
			break
		}
		if chosen == nil || t.Active {
			cp := t
			chosen = &cp
			chosenOrigin = checkOrigin
		}
	}

	if chosen == nil {
		s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "consent_check", "consent_required", "consent_required")
		return ExtensionTab{}, ErrConsentRequired
	}

	currentBanner := s.backend.BannerState(chosen.ID)
	s.mu.Lock()
	needBanner := !currentBanner.Active ||
		currentBanner.SessionID != s.id ||
		currentBanner.Origin != chosenOrigin ||
		!s.activeBanner ||
		s.activeTabID != chosen.ID ||
		s.activeOrigin != chosenOrigin
	s.activeTabID = chosen.ID
	s.activeOrigin = chosenOrigin
	if chosen.URL != "" {
		s.activeURL = chosen.URL
	}
	s.mu.Unlock()

	if needBanner {
		if err := s.backend.activateBannerIfConsented(
			ctx,
			s.accountID,
			s.id,
			s.botID,
			chosen.ID,
			chosenOrigin,
			BannerState{
				Active:    true,
				BotID:     s.botID,
				SessionID: s.id,
				TabID:     chosen.ID,
				Origin:    chosenOrigin,
				Message:   fmt.Sprintf("HuGo (%s) is controlling this tab (%s)", s.botID, chosenOrigin),
				UpdatedAt: s.backend.now().UTC(),
			},
		); err != nil {
			return ExtensionTab{}, err
		}
		s.mu.Lock()
		s.activeBanner = true
		s.mu.Unlock()
	}

	return *chosen, nil
}

// Tabs implements ports.BrowserSession, returning ONLY non-blocked, consented
// tabs so unconsented personal tabs are never visible to bots.
func (s *Session) Tabs(ctx context.Context) ([]ports.BrowserTab, error) {
	if err := s.ensureOpen(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	tabs, err := s.backend.transport.ListTabs(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ports.ErrBackendUnavailable, err)
	}
	out := make([]ports.BrowserTab, 0, len(tabs))
	for _, t := range tabs {
		origin, isBlank := tabLiveOrigin(t)
		if isBlank || origin == "" {
			continue
		}
		if t.URL != "" {
			if blocked, _, _ := s.backend.sitePolicy.IsBlocked(ctx, t.URL); blocked {
				continue
			}
		}
		if _, ok := s.backend.hasConsent(s.accountID, s.id, s.botID, t.ID, origin); !ok {
			continue
		}
		out = append(out, ports.BrowserTab{
			ID:     t.ID,
			URL:    t.URL,
			Origin: origin,
			Title:  t.Title,
			Active: t.Active,
		})
	}
	return out, nil
}

// Navigate implements ports.BrowserSession, enforcing sitepolicy and per-site
// consent before and after dispatching navigation to the extension tab.
func (s *Session) Navigate(ctx context.Context, rawURL string, opts ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	tab, err := s.resolveConsentedTab(ctx, rawURL)
	if err != nil {
		return ports.BrowserPageInfo{}, err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()

	page, err := s.backend.transport.Navigate(opCtx, tab.ID, rawURL, opts)
	if err != nil {
		return ports.BrowserPageInfo{}, err
	}
	// Verify post-redirect URL against both sitepolicy and active consent.
	if page.URL != "" {
		if _, err := s.verifyReturnedURL(ctx, tab.ID, page.URL); err != nil {
			return ports.BrowserPageInfo{}, err
		}
	}
	if err := s.recordTaint(ctx, "exttab.navigate"); err != nil {
		return ports.BrowserPageInfo{}, err
	}

	s.mu.Lock()
	s.activeURL = page.URL
	s.refMap = make(map[string]string)
	s.nextRefSeq = 0
	s.mu.Unlock()

	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "navigate", "ok", "")
	return page, nil
}

// Snapshot implements ports.BrowserSession with stable [eN] refs, mandatory
// sensitive-input masking, untrusted Tainted=true tagging, and sticky taint.
func (s *Session) Snapshot(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return ports.BrowserSnapshot{}, err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()

	raw, err := s.backend.transport.Snapshot(opCtx, tab.ID, opts)
	if err != nil {
		return ports.BrowserSnapshot{}, err
	}

	pageURL := raw.URL
	if pageURL == "" {
		pageURL = tab.URL
	}
	origin, err := s.verifyReturnedURL(ctx, tab.ID, pageURL)
	if err != nil {
		return ports.BrowserSnapshot{}, err
	}

	masked := snapshot.MaskBrowserNodes(raw.Nodes)

	s.mu.Lock()
	normalized := make([]ports.BrowserNode, 0, len(masked))
	for i, n := range masked {
		cp := s.normalizeNodeLocked(n, fmt.Sprintf("%d", i))
		normalized = append(normalized, cp)
	}
	s.lastSnapNodes = normalized
	s.mu.Unlock()

	if err := s.recordTaint(ctx, "exttab.snapshot"); err != nil {
		return ports.BrowserSnapshot{}, err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "snapshot", "ok", "")

	return ports.BrowserSnapshot{
		Page: ports.BrowserPageInfo{
			URL:    pageURL,
			Origin: origin,
			Title:  raw.Title,
			TabID:  tab.ID,
		},
		BackendKind: s.BackendKind(),
		Tier:        ports.BrowserTierLocalPortal,
		Nodes:       normalized,
		Tainted:     true,
		CapturedAt:  s.backend.now().UTC(),
	}, nil
}

func (s *Session) recordTaint(ctx context.Context, label string) error {
	runID := s.runID
	if runID == "" {
		runID = s.id
	}
	_, err := s.backend.taintTracker.RecordInput(context.WithoutCancel(ctx), taint.InputObservation{
		AccountID:      s.accountID,
		BotID:          s.botID,
		RunID:          runID,
		Source:         taint.SourceBrowser,
		Label:          label,
		BrowserBackend: string(s.BackendKind()),
	})
	return err
}

func (s *Session) normalizeNodeLocked(n ports.BrowserNode, pathKey string) ports.BrowserNode {
	ref := normalizeRef(n.Ref)
	if ref == "" {
		key := fmt.Sprintf("%s|%s|%s", strings.ToLower(n.Role), n.Name, pathKey)
		if existing, ok := s.refMap[key]; ok {
			ref = existing
		} else {
			s.nextRefSeq++
			ref = fmt.Sprintf("e%d", s.nextRefSeq)
			s.refMap[key] = ref
		}
	}
	sensitive := n.Sensitive || ports.IsSensitiveBrowserNode(n) || snapshot.IsSensitiveField(snapshot.FieldSignals{
		Role:     n.Role,
		Type:     n.InputType,
		Label:    n.Name,
		Value:    n.Value,
		Explicit: n.Sensitive,
	})
	name := n.Name
	val := n.Value
	var children []ports.BrowserNode
	if sensitive {
		name = ""
		val = ""
		children = nil
	} else if len(n.Children) > 0 {
		children = make([]ports.BrowserNode, 0, len(n.Children))
		for i, ch := range n.Children {
			children = append(children, s.normalizeNodeLocked(ch, fmt.Sprintf("%s.%d", pathKey, i)))
		}
	}
	return ports.BrowserNode{
		Ref:       ref,
		Role:      n.Role,
		Name:      name,
		Value:     val,
		InputType: n.InputType,
		Sensitive: sensitive,
		Disabled:  n.Disabled,
		Checked:   n.Checked,
		Children:  children,
	}
}

func (s *Session) Click(ctx context.Context, ref string, opts ports.BrowserClickOpts) error {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	if err := s.backend.transport.Click(opCtx, tab.ID, normalizeRef(ref), opts); err != nil {
		return err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "click", "ok", "")
	return nil
}

func (s *Session) Type(ctx context.Context, ref string, text string, opts ports.BrowserTypeOpts) error {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	if err := s.backend.transport.Type(opCtx, tab.ID, normalizeRef(ref), text, opts); err != nil {
		return err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "type", "ok", "")
	return nil
}

func (s *Session) Select(ctx context.Context, ref string, values []string) error {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	if err := s.backend.transport.Select(opCtx, tab.ID, normalizeRef(ref), values); err != nil {
		return err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "select", "ok", "")
	return nil
}

func (s *Session) Press(ctx context.Context, key string) error {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	if err := s.backend.transport.Press(opCtx, tab.ID, key); err != nil {
		return err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "press", "ok", "")
	return nil
}

func (s *Session) Extract(ctx context.Context, req ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return ports.BrowserExtractResult{}, err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	res, err := s.backend.transport.Extract(opCtx, tab.ID, req)
	if err != nil {
		return ports.BrowserExtractResult{}, err
	}
	checkURL := res.Page.URL
	if checkURL == "" {
		checkURL = tab.URL
	}
	if _, err := s.verifyReturnedURL(ctx, tab.ID, checkURL); err != nil {
		return ports.BrowserExtractResult{}, err
	}
	res.Tainted = true
	if err := s.recordTaint(ctx, "exttab.extract"); err != nil {
		return ports.BrowserExtractResult{}, err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "extract", "ok", "")
	return res, nil
}

func (s *Session) Screenshot(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	if s.screenshotMode == ports.BrowserScreenshotDisabled {
		return ports.BrowserScreenshot{}, ports.ErrScreenshotDisabled
	}
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return ports.BrowserScreenshot{}, err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	shot, err := s.backend.transport.Screenshot(opCtx, tab.ID, opts)
	if err != nil {
		return ports.BrowserScreenshot{}, err
	}
	shot.Tainted = true
	if err := s.recordTaint(ctx, "exttab.screenshot"); err != nil {
		return ports.BrowserScreenshot{}, err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "screenshot", "ok", "")
	return shot, nil
}

func (s *Session) Wait(ctx context.Context, opts ports.BrowserWaitOpts) error {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	if err := s.backend.transport.Wait(opCtx, tab.ID, opts); err != nil {
		return err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "wait", "ok", "")
	return nil
}

func (s *Session) Upload(ctx context.Context, req ports.BrowserUploadRequest) error {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	req.Ref = normalizeRef(req.Ref)
	if err := s.backend.transport.Upload(opCtx, tab.ID, req); err != nil {
		return err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "upload", "ok", "")
	return nil
}

func (s *Session) Download(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	tab, err := s.resolveConsentedTab(ctx, "")
	if err != nil {
		return ports.BrowserDownloadResult{}, err
	}
	opCtx, done := s.beginTabOp(ctx, tab.ID)
	defer done()
	req.Ref = normalizeRef(req.Ref)
	res, err := s.backend.transport.Download(opCtx, tab.ID, req)
	if err != nil {
		return ports.BrowserDownloadResult{}, err
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "download", "ok", "")
	return res, nil
}

func (s *Session) LiveView(ctx context.Context) (ports.LiveViewHandoff, error) {
	if err := s.ensureOpen(); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	if err := ctx.Err(); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	s.mu.Lock()
	activeTabID := s.activeTabID
	s.mu.Unlock()
	return ports.LiveViewHandoff{
		Mode:            ports.LiveViewModeLocalHostWindow,
		BackendKind:     s.BackendKind(),
		RemoteSessionID: s.id,
		RemoteContextID: activeTabID,
	}, nil
}

// Close closes the session idempotently, cancels in-flight operations, revokes
// session-scoped consent grants, and clears the visible banner only if no other
// active session still holds consent on that tab.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	tabID := s.activeTabID
	hadBanner := s.activeBanner
	s.activeBanner = false
	cancels := make([]context.CancelFunc, 0, len(s.activeOps))
	for id, op := range s.activeOps {
		cancels = append(cancels, op.cancel)
		delete(s.activeOps, id)
	}
	s.mu.Unlock()

	for _, cancel := range cancels {
		cancel()
	}

	s.backend.mu.Lock()
	delete(s.backend.sessions, s.id)
	s.backend.mu.Unlock()

	ctx := context.Background()
	var errList []error
	if err := s.backend.RevokeSession(ctx, s.id); err != nil {
		errList = append(errList, err)
	}
	if hadBanner && tabID != "" && !s.backend.hasActiveGrantForTab(tabID) {
		if err := s.backend.updateBanner(ctx, tabID, BannerState{
			Active:    false,
			BotID:     s.botID,
			SessionID: s.id,
			TabID:     tabID,
			Message:   "Bot session closed",
			UpdatedAt: s.backend.now().UTC(),
		}); err != nil {
			errList = append(errList, err)
		}
	}
	s.backend.emitLog(ctx, s.accountID, s.botID, s.runID, "close", "ok", "")
	return errors.Join(errList...)
}

func grantKey(accountID, sessionID, botID, tabID, origin string) string {
	return accountID + "|" + sessionID + "|" + botID + "|" + tabID + "|" + origin
}

func normalizeOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty origin")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "", errors.New("missing host")
	}
	port := u.Port()
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return fmt.Sprintf("%s://%s:%s", scheme, host, port), nil
	}
	return fmt.Sprintf("%s://%s", scheme, host), nil
}

func validateLoopbackEndpoint(raw string) error {
	return ports.ValidateLoopbackDevToolsEndpoint(raw)
}

func normalizeRef(ref string) string {
	r := strings.TrimSpace(ref)
	r = strings.TrimPrefix(r, "[")
	r = strings.TrimSuffix(r, "]")
	return strings.TrimSpace(r)
}
