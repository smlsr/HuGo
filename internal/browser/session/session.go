// Package session manages per-bot chromedp browser sessions over hugo-boxd's
// CDP proxy (BRW-SESSION). Each bot uses its own isolated persistent Chromium
// profile managed by BOX-CHROME. When a companion computer is asleep, Manager
// wakes it through the computer lifecycle manager (or fails with
// `computer_unavailable` after 90 s), opens a chromedp remote allocator over
// the box CDP proxy, tracks tabs and document frames, exposes Run(actions…),
// and closes the session cleanly on run end without terminating the persistent
// Chromium process.
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/remote"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/box/chrome"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultWakeTimeout is the maximum time Open waits for a sleeping computer
	// to wake and expose a healthy Chrome CDP session before failing with
	// computer_unavailable (BRW-SESSION AC-2: 90 s).
	DefaultWakeTimeout = 90 * time.Second

	// DefaultDialTimeout bounds a single CDP WebSocket handshake attempt.
	DefaultDialTimeout = 10 * time.Second

	// DefaultRetryInterval is the backoff between transient box dial / browser
	// ensure retries while a freshly woken computer finishes starting hugo-boxd.
	DefaultRetryInterval = 250 * time.Millisecond

	// CodeComputerUnavailable is the machine-readable error code returned when a
	// sleeping computer cannot be woken within the wake timeout.
	CodeComputerUnavailable = "computer_unavailable"

	sessionLogEvent     = "brw.brw_session"
	serviceNameHugod    = "hugod"
	maxBotIDLength      = 128
	defaultCloseTimeout = 5 * time.Second
)

var (
	// ErrComputerUnavailable indicates the companion computer could not be woken
	// or did not expose a ready Chrome CDP session within the wake timeout.
	ErrComputerUnavailable = errors.New(CodeComputerUnavailable)

	// ErrManagerClosed indicates the session Manager has been shut down.
	ErrManagerClosed = errors.New("session: manager closed")

	// ErrTabNotFound indicates the requested tab target ID is not tracked by the session.
	ErrTabNotFound = errors.New("session: tab not found")

	// ErrLastTab indicates an attempt to close the last remaining open tab in a session.
	ErrLastTab = errors.New("session: cannot close last open tab")
)

// Compile-time check that *lifecycle.Manager satisfies LifecycleController.
var _ LifecycleController = (*lifecycle.Manager)(nil)

// ComputerUnavailableError carries non-secret diagnostic context for a
// computer_unavailable failure.
type ComputerUnavailableError struct {
	ComputerID string
	BotID      string
	Timeout    time.Duration
	Cause      error
}

// Code returns the stable machine-readable refusal code ("computer_unavailable").
func (e *ComputerUnavailableError) Code() string {
	return CodeComputerUnavailable
}

func (e *ComputerUnavailableError) Error() string {
	if e == nil {
		return CodeComputerUnavailable
	}
	base := fmt.Sprintf("%s: computer %q for bot %q", CodeComputerUnavailable, e.ComputerID, e.BotID)
	if e.Timeout > 0 {
		base += fmt.Sprintf(" unavailable after %s", e.Timeout)
	}
	if e.Cause != nil {
		cause := telemetry.ScrubString(redactCDPEndpointsInText(e.Cause.Error()), false)
		if cause != "" {
			return fmt.Sprintf("%s: %s", base, cause)
		}
	}
	return base
}

func (e *ComputerUnavailableError) Unwrap() []error {
	if e == nil {
		return nil
	}
	if e.Cause != nil {
		return []error{ErrComputerUnavailable, ports.ErrBackendUnavailable, e.Cause}
	}
	return []error{ErrComputerUnavailable, ports.ErrBackendUnavailable}
}

// LifecycleController wakes sleeping companion computers and tracks run activity
// so computers remain awake while a browser session is active.
// *lifecycle.Manager implements this interface directly.
type LifecycleController interface {
	Wake(ctx context.Context, computerID string) (ports.Endpoint, error)
	BeginRun(ctx context.Context, computerID, runID string) (ports.Endpoint, error)
	EndRun(ctx context.Context, computerID, runID string) error
}

// BoxDialer obtains a ports.BoxBrowser client for a companion computer endpoint
// along with an optional cleanup function invoked when the session closes.
type BoxDialer func(ctx context.Context, computerID string, endpoint ports.Endpoint) (ports.BoxBrowser, func() error, error)

// BoxDialerFromBox returns a BoxDialer that uses an existing ports.Box client
// without closing it when individual browser sessions close.
func BoxDialerFromBox(box ports.Box) BoxDialer {
	return func(_ context.Context, _ string, _ ports.Endpoint) (ports.BoxBrowser, func() error, error) {
		if box == nil {
			return nil, nil, fmt.Errorf("session: box client is nil: %w", ports.ErrInvalidInput)
		}
		return box.Browser(), nil, nil
	}
}

// BoxDialerFromBrowser returns a BoxDialer that uses an existing ports.BoxBrowser
// (such as *chrome.Manager) without closing it when individual sessions close.
func BoxDialerFromBrowser(browser ports.BoxBrowser) BoxDialer {
	return func(_ context.Context, _ string, _ ports.Endpoint) (ports.BoxBrowser, func() error, error) {
		if browser == nil {
			return nil, nil, fmt.Errorf("session: box browser is nil: %w", ports.ErrInvalidInput)
		}
		return browser, nil, nil
	}
}

// Config configures a browser session Manager.
type Config struct {
	// Lifecycle optionally wakes sleeping companion computers and tracks run activity.
	Lifecycle LifecycleController

	// BoxDialer resolves a ports.BoxBrowser client for a woken computer endpoint.
	// If nil, Box or Browser must be provided.
	BoxDialer BoxDialer

	// Box is a convenience shortcut for BoxDialerFromBox(Box) when BoxDialer is nil.
	Box ports.Box

	// Browser is a convenience shortcut for BoxDialerFromBrowser(Browser) when
	// BoxDialer and Box are nil.
	Browser ports.BoxBrowser

	// WakeTimeout bounds waking a sleeping computer and opening its CDP session.
	// Defaults to DefaultWakeTimeout (90 s).
	WakeTimeout time.Duration

	// DialTimeout bounds each individual CDP WebSocket dial attempt.
	// Defaults to DefaultDialTimeout (10 s).
	DialTimeout time.Duration

	// RetryInterval sets the wait between transient box dial / ensure retries
	// while a newly woken computer starts hugo-boxd. Defaults to DefaultRetryInterval.
	RetryInterval time.Duration

	// CDPDialHeaders optionally attaches HTTP headers to CDP WebSocket handshakes.
	CDPDialHeaders http.Header

	// Clock overrides time.Now and time.After (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger

	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
}

// OpenRequest specifies parameters for opening a per-bot browser session.
type OpenRequest struct {
	// AccountID identifies the owning tenant. Resolved from ctx via
	// ports.RequireAccount when omitted; if both are set they must match.
	AccountID string

	// BotID identifies the bot whose isolated persistent Chrome profile is opened.
	BotID string

	// RunID optionally binds the session to a bot run so Manager.CloseRun closes
	// it automatically and Lifecycle.BeginRun/EndRun tracks computer activity.
	RunID string

	// ComputerID identifies the companion computer hosting the bot's browser.
	// Required when Lifecycle is configured; defaults to "local" otherwise.
	ComputerID string

	// ProfileDir optionally overrides the persistent Chrome profile subdirectory
	// passed to BoxBrowser.Ensure.
	ProfileDir string

	// Headless requests headless Chromium execution when starting the bot browser.
	Headless bool

	// WakeTimeout optionally overrides Manager's default 90 s wake timeout for this call.
	WakeTimeout time.Duration

	// RunContext optionally binds the session's lifetime to a run context: when
	// RunContext is canceled (e.g., on run end), the session closes automatically.
	RunContext context.Context
}

// TabInfo describes a browser page tab tracked by a Session.
type TabInfo struct {
	ID       target.ID `json:"id"`
	URL      string    `json:"url"`
	Title    string    `json:"title"`
	Active   bool      `json:"active"`
	OpenerID target.ID `json:"opener_id,omitempty"`
}

// FrameInfo describes a document frame (main frame or iframe) tracked by a Session.
type FrameInfo struct {
	ID             cdp.FrameID `json:"id"`
	ParentID       cdp.FrameID `json:"parent_id,omitempty"`
	TabID          target.ID   `json:"tab_id"`
	Name           string      `json:"name,omitempty"`
	URL            string      `json:"url"`
	SecurityOrigin string      `json:"security_origin,omitempty"`
	MimeType       string      `json:"mime_type,omitempty"`
	IsMain         bool        `json:"is_main"`
}

type runKey struct {
	accountID string
	runID     string
}

// Manager opens, tracks, and closes per-bot chromedp sessions across runs.
type Manager struct {
	lifecycle      LifecycleController
	boxDialer      BoxDialer
	wakeTimeout    time.Duration
	dialTimeout    time.Duration
	retryInterval  time.Duration
	cdpDialHeaders http.Header
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer

	baseCtx    context.Context
	baseCancel context.CancelFunc

	// Lock ordering invariant: Manager.mu -> Session.stateMu (never reverse;
	// never acquire Session.opMu while holding Manager.mu or Session.stateMu).
	mu        sync.Mutex
	closed    bool
	sessions  map[string]*Session
	byRun     map[runKey]map[string]*Session
	closeOnce sync.Once
}

// NewManager constructs a browser session Manager from cfg.
func NewManager(cfg Config) (*Manager, error) {
	dialer := cfg.BoxDialer
	if dialer == nil {
		if cfg.Box != nil {
			dialer = BoxDialerFromBox(cfg.Box)
		} else if cfg.Browser != nil {
			dialer = BoxDialerFromBrowser(cfg.Browser)
		}
	}
	if dialer == nil {
		return nil, fmt.Errorf("session: BoxDialer, Box, or Browser is required: %w", ports.ErrInvalidInput)
	}

	wakeTimeout := cfg.WakeTimeout
	if wakeTimeout <= 0 {
		wakeTimeout = DefaultWakeTimeout
	}
	dialTimeout := cfg.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = DefaultDialTimeout
	}
	retryInterval := cfg.RetryInterval
	if retryInterval <= 0 {
		retryInterval = DefaultRetryInterval
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			serviceNameHugod,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer("hugo.browser.session")
	}

	var headers http.Header
	if len(cfg.CDPDialHeaders) > 0 {
		headers = cfg.CDPDialHeaders.Clone()
	}

	baseCtx, baseCancel := context.WithCancel(context.Background())
	return &Manager{
		lifecycle:      cfg.Lifecycle,
		boxDialer:      dialer,
		wakeTimeout:    wakeTimeout,
		dialTimeout:    dialTimeout,
		retryInterval:  retryInterval,
		cdpDialHeaders: headers,
		clock:          clk,
		logger:         logger,
		tracer:         tracer,
		baseCtx:        baseCtx,
		baseCancel:     baseCancel,
		sessions:       make(map[string]*Session),
		byRun:          make(map[runKey]map[string]*Session),
	}, nil
}

// Open wakes the companion computer if asleep (failing with computer_unavailable
// after 90 s), ensures the bot's isolated Chrome profile via BoxBrowser.Ensure,
// opens a chromedp remote allocator over the box CDP proxy, and initializes tab
// and frame tracking.
func (m *Manager) Open(ctx context.Context, req OpenRequest) (*Session, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if req.RunContext != nil {
		if err := req.RunContext.Err(); err != nil {
			return nil, err
		}
	}
	if m.isClosed() {
		return nil, ErrManagerClosed
	}

	accountID, err := resolveAccountID(ctx, req.AccountID)
	if err != nil {
		return nil, err
	}
	botID, err := validateBotID(req.BotID)
	if err != nil {
		return nil, err
	}
	runID := strings.TrimSpace(req.RunID)
	computerID := strings.TrimSpace(req.ComputerID)
	if m.lifecycle != nil && computerID == "" {
		return nil, fmt.Errorf("session: computer_id is required when lifecycle is configured: %w", ports.ErrInvalidInput)
	}
	if computerID == "" {
		computerID = "local"
	}

	wakeTimeout := req.WakeTimeout
	if wakeTimeout <= 0 {
		wakeTimeout = m.wakeTimeout
	}

	acctCtx := ports.WithAccount(ctx, accountID)
	acctCtx, span := m.tracer.Start(acctCtx, "browser.session.open",
		trace.WithAttributes(
			attribute.String("account_id", accountID),
			attribute.String("bot_id", botID),
			attribute.String("run_id", runID),
			attribute.String("computer_id", computerID),
		),
	)
	defer span.End()

	// Bound the entire wake + box dial + browser ensure + CDP attach sequence by
	// wakeTimeout using the injectable ports.Clock so 90 s timeouts are exact and
	// deterministic under fake clocks.
	wakeCtx, cancelWake := context.WithCancel(acctCtx)
	var timedOut atomic.Bool
	watchDone := make(chan struct{})
	var watchWG sync.WaitGroup
	timerCh := m.clock.After(wakeTimeout)
	watchWG.Add(1)
	go func() {
		defer watchWG.Done()
		select {
		case <-timerCh:
			timedOut.Store(true)
			cancelWake()
		case <-watchDone:
		case <-acctCtx.Done():
		}
	}()
	stopWakeTimer := func() {
		select {
		case <-watchDone:
		default:
			close(watchDone)
		}
		cancelWake()
		watchWG.Wait()
	}
	defer stopWakeTimer()

	fail := func(outcome string, err error) (*Session, error) {
		span.RecordError(err)
		span.SetStatus(codes.Error, outcome)
		m.logSession(acctCtx, accountID, botID, runID, outcome,
			slog.String("computer_id", computerID),
		)
		return nil, err
	}

	// Track resources acquired during Open so every error path cleans up cleanly.
	runBegun := false
	var boxCleanup func() error
	cleanupPartial := func() {
		if boxCleanup != nil {
			_ = boxCleanup()
			boxCleanup = nil
		}
		if runBegun && m.lifecycle != nil && runID != "" {
			endCtx, endCancel := context.WithTimeout(
				ports.WithAccount(context.Background(), accountID),
				defaultCloseTimeout,
			)
			_ = m.lifecycle.EndRun(endCtx, computerID, runID)
			endCancel()
			runBegun = false
		}
	}

	var endpoint ports.Endpoint
	if m.lifecycle != nil {
		if runID != "" {
			endpoint, err = m.lifecycle.BeginRun(wakeCtx, computerID, runID)
			if err == nil {
				runBegun = true
			}
		} else {
			endpoint, err = m.lifecycle.Wake(wakeCtx, computerID)
		}
		if err != nil {
			if timedOut.Load() {
				return fail(CodeComputerUnavailable, &ComputerUnavailableError{
					ComputerID: computerID,
					BotID:      botID,
					Timeout:    wakeTimeout,
					Cause:      err,
				})
			}
			if acctCtx.Err() != nil {
				return fail("cancelled", acctCtx.Err())
			}
			if isUnavailableError(err) {
				return fail(CodeComputerUnavailable, &ComputerUnavailableError{
					ComputerID: computerID,
					BotID:      botID,
					Timeout:    wakeTimeout,
					Cause:      err,
				})
			}
			return fail("wake_failed", err)
		}
	}

	browserInfo, cleanupFn, err := m.ensureBrowserWithRetry(wakeCtx, computerID, endpoint, ports.BrowserEnsureRequest{
		BotID:      botID,
		ProfileDir: req.ProfileDir,
		Headless:   req.Headless,
	}, &timedOut)
	if err != nil {
		cleanupPartial()
		if timedOut.Load() {
			return fail(CodeComputerUnavailable, &ComputerUnavailableError{
				ComputerID: computerID,
				BotID:      botID,
				Timeout:    wakeTimeout,
				Cause:      err,
			})
		}
		if acctCtx.Err() != nil {
			return fail("cancelled", acctCtx.Err())
		}
		if isUnavailableError(err) {
			return fail(CodeComputerUnavailable, &ComputerUnavailableError{
				ComputerID: computerID,
				BotID:      botID,
				Timeout:    wakeTimeout,
				Cause:      err,
			})
		}
		return fail("ensure_failed", err)
	}
	boxCleanup = cleanupFn

	cdpEndpoint := strings.TrimSpace(browserInfo.CDPEndpoint)
	if err := validateCDPEndpoint(cdpEndpoint); err != nil {
		cleanupPartial()
		return fail("invalid_endpoint", err)
	}

	// Open the chromedp remote allocator parented on m.baseCtx so canceling the
	// caller's per-Open context after Open succeeds does not kill the session.
	allocOpts := []remote.Option{
		remote.WithDialTimeout(minPositiveDuration(m.dialTimeout, wakeTimeout)),
	}
	if len(m.cdpDialHeaders) > 0 {
		allocOpts = append(allocOpts, remote.WithDialHTTPHeader(m.cdpDialHeaders))
	}
	allocCtx, allocCancel := remote.NewAllocator(m.baseCtx, cdpEndpoint, allocOpts...)

	sessID := "brws_" + uuid.NewString()
	sess := &Session{
		id:          sessID,
		manager:     m,
		accountID:   accountID,
		botID:       botID,
		runID:       runID,
		computerID:  computerID,
		profileDir:  browserInfo.ProfileDir,
		pid:         browserInfo.PID,
		allocCtx:    allocCtx,
		allocCancel: allocCancel,
		boxCleanup:  boxCleanup,
		runBegun:    runBegun,
		tabs:        make(map[target.ID]*tabEntry),
		frames:      make(map[cdp.FrameID]FrameInfo),
		logger:      m.logger,
		tracer:      m.tracer,
	}

	// Create the primary tab context with an eager event listener so frame events
	// from initial attachment are captured without gaps.
	var primaryTabRef atomic.Pointer[target.ID]
	rootCtx, rootCancel := chromedp.NewContext(allocCtx, chromedp.WithListener(func(ev any) {
		if idPtr := primaryTabRef.Load(); idPtr != nil {
			sess.handleTargetEvent(*idPtr, ev)
		}
	}))
	sess.rootCtx = rootCtx
	sess.rootCancel = rootCancel

	// Cancel the allocator if wakeCtx expires or caller cancels while attaching.
	stopAttachWatch := context.AfterFunc(wakeCtx, func() {
		rootCancel()
		allocCancel()
	})

	attachErr := chromedp.Do(rootCtx, chromedp.Func(func(tCtx context.Context, tgt *chromedp.Target) error {
		if tgt == nil || tgt.TargetID == "" {
			return fmt.Errorf("session: chromedp attached with empty target id")
		}
		tid := tgt.TargetID
		primaryTabRef.Store(&tid)

		sess.stateMu.Lock()
		sess.rootTargetID = tid
		sess.activeTabID = tid
		sess.tabs[tid] = &tabEntry{
			info: TabInfo{
				ID:     tid,
				URL:    "about:blank",
				Active: true,
			},
			ctx:    rootCtx,
			cancel: rootCancel,
			isRoot: true,
		}
		sess.stateMu.Unlock()

		// Enable target discovery so popup tabs, title/URL updates, and closes
		// stay synchronized across the bot's browser.
		_, _ = chromedp.CallBrowser(tCtx, target.SetDiscoverTargets, target.SetDiscoverTargetsParams{
			Discover: true,
		})

		// Seed initial frame tree for the primary tab.
		if ft, ftErr := chromedp.Call(tCtx, page.GetFrameTree, cdp.Empty{}); ftErr == nil && ft.FrameTree != nil {
			sess.replaceTabFrames(tid, ft.FrameTree)
		}
		return nil
	}))
	if !stopAttachWatch() && attachErr == nil {
		attachErr = wakeCtx.Err()
	}
	if attachErr != nil {
		rootCancel()
		allocCancel()
		if fc := chromedp.FromContext(allocCtx); fc != nil && fc.Allocator != nil {
			fc.Allocator.Wait()
		}
		cleanupPartial()
		if timedOut.Load() {
			return fail(CodeComputerUnavailable, &ComputerUnavailableError{
				ComputerID: computerID,
				BotID:      botID,
				Timeout:    wakeTimeout,
				Cause:      sanitizeCDPError(attachErr),
			})
		}
		if acctCtx.Err() != nil {
			return fail("cancelled", acctCtx.Err())
		}
		return fail("cdp_connect_failed", fmt.Errorf("session: connect chromedp over box CDP proxy: %w", sanitizeCDPError(attachErr)))
	}

	// Register browser-level target lifecycle listener and seed existing targets.
	if err := chromedp.ListenBrowser(rootCtx, sess.handleBrowserEvent); err != nil {
		_ = sess.Close()
		return fail("listen_browser_failed", fmt.Errorf("session: register browser listener: %w", err))
	}
	if infos, tErr := chromedp.Targets(rootCtx); tErr == nil {
		sess.seedTargets(infos)
	}

	// Register with Manager (guarding against concurrent Manager.Close).
	if err := m.registerSession(sess); err != nil {
		_ = sess.Close()
		return fail("manager_closed", err)
	}

	// Optionally tie session closure directly to the run's lifetime context.
	if req.RunContext != nil {
		stopRunWatch := context.AfterFunc(req.RunContext, func() {
			_ = sess.Close()
		})
		sess.stateMu.Lock()
		sess.stopRunWatch = stopRunWatch
		sess.stateMu.Unlock()
		if req.RunContext.Err() != nil {
			_ = sess.Close()
			return fail("run_ended", req.RunContext.Err())
		}
	}

	span.SetAttributes(attribute.String("session_id", sess.id))
	span.SetStatus(codes.Ok, "opened")
	m.logSession(acctCtx, accountID, botID, runID, "opened",
		slog.String("computer_id", computerID),
		slog.String("session_id", sess.id),
	)
	return sess, nil
}

func (m *Manager) ensureBrowserWithRetry(
	wakeCtx context.Context,
	computerID string,
	endpoint ports.Endpoint,
	ensureReq ports.BrowserEnsureRequest,
	timedOut *atomic.Bool,
) (*ports.BrowserSessionInfo, func() error, error) {
	var lastErr error
	for {
		if err := wakeCtx.Err(); err != nil {
			if lastErr != nil && timedOut.Load() {
				return nil, nil, lastErr
			}
			return nil, nil, err
		}

		browser, cleanupFn, dialErr := m.boxDialer(wakeCtx, computerID, endpoint)
		if dialErr == nil && browser == nil {
			dialErr = fmt.Errorf("session: box dialer returned nil browser: %w", ports.ErrInvalidInput)
		}
		if dialErr != nil {
			lastErr = dialErr
			if !isRetryableOpenError(dialErr) || wakeCtx.Err() != nil {
				return nil, nil, dialErr
			}
			if waitErr := m.waitRetry(wakeCtx); waitErr != nil {
				return nil, nil, lastErr
			}
			continue
		}

		info, ensureErr := browser.Ensure(wakeCtx, ensureReq)
		if ensureErr != nil {
			if cleanupFn != nil {
				_ = cleanupFn()
			}
			lastErr = ensureErr
			if !isRetryableOpenError(ensureErr) || wakeCtx.Err() != nil {
				return nil, nil, ensureErr
			}
			if waitErr := m.waitRetry(wakeCtx); waitErr != nil {
				return nil, nil, lastErr
			}
			continue
		}

		if info == nil || !info.Alive || strings.TrimSpace(info.CDPEndpoint) == "" {
			if cleanupFn != nil {
				_ = cleanupFn()
			}
			lastErr = fmt.Errorf("session: box browser not ready: %w", ports.ErrBackendUnavailable)
			if waitErr := m.waitRetry(wakeCtx); waitErr != nil {
				return nil, nil, lastErr
			}
			continue
		}

		return info, cleanupFn, nil
	}
}

func (m *Manager) waitRetry(ctx context.Context) error {
	ch := m.clock.After(m.retryInterval)
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Get returns the open Session with sessionID scoped to the caller's account.
// Cross-tenant lookups return ports.ErrNotFound.
func (m *Manager) Get(ctx context.Context, sessionID string) (*Session, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return nil, ports.ErrNotFound
	}
	m.mu.Lock()
	s, ok := m.sessions[id]
	m.mu.Unlock()
	if !ok || s.accountID != accountID {
		return nil, ports.ErrNotFound
	}
	return s, nil
}

// SessionsForRun returns all open sessions associated with (account, runID).
func (m *Manager) SessionsForRun(ctx context.Context, runID string) ([]*Session, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return nil, nil
	}
	m.mu.Lock()
	bucket := m.byRun[runKey{accountID: accountID, runID: rid}]
	out := make([]*Session, 0, len(bucket))
	for _, s := range bucket {
		out = append(out, s)
	}
	m.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].id < out[j].id })
	return out, nil
}

// CloseRun closes every open browser session bound to runID in the caller's
// account. It is safe to call repeatedly and returns the first close error.
func (m *Manager) CloseRun(ctx context.Context, runID string) error {
	sessions, err := m.SessionsForRun(ctx, runID)
	if err != nil {
		return err
	}
	var firstErr error
	for _, s := range sessions {
		if closeErr := s.Close(); closeErr != nil && firstErr == nil {
			firstErr = closeErr
		}
	}
	return firstErr
}

// ActiveCount returns the total number of currently open sessions tracked by Manager.
func (m *Manager) ActiveCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.sessions)
}

// Close closes every open browser session and shuts down the Manager.
func (m *Manager) Close() error {
	var firstErr error
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		open := make([]*Session, 0, len(m.sessions))
		for _, s := range m.sessions {
			open = append(open, s)
		}
		m.mu.Unlock()

		for _, s := range open {
			if err := s.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
		}
		m.baseCancel()
	})
	return firstErr
}

func (m *Manager) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

func (m *Manager) registerSession(s *Session) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return ErrManagerClosed
	}
	m.sessions[s.id] = s
	if s.runID != "" {
		key := runKey{accountID: s.accountID, runID: s.runID}
		bucket, ok := m.byRun[key]
		if !ok {
			bucket = make(map[string]*Session)
			m.byRun[key] = bucket
		}
		bucket[s.id] = s
	}
	return nil
}

func (m *Manager) unregisterSession(s *Session) {
	if m == nil || s == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, s.id)
	if s.runID != "" {
		key := runKey{accountID: s.accountID, runID: s.runID}
		if bucket, ok := m.byRun[key]; ok {
			delete(bucket, s.id)
			if len(bucket) == 0 {
				delete(m.byRun, key)
			}
		}
	}
}

func (m *Manager) logSession(ctx context.Context, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	attrs := make([]any, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	for _, a := range extra {
		attrs = append(attrs, a)
	}
	m.logger.InfoContext(ctx, sessionLogEvent, attrs...)
}

type tabEntry struct {
	info   TabInfo
	ctx    context.Context
	cancel context.CancelFunc
	isRoot bool
}

// Session represents an active chromedp session bound to one bot's isolated
// Chrome profile over the box CDP proxy.
type Session struct {
	id         string
	manager    *Manager
	accountID  string
	botID      string
	runID      string
	computerID string
	profileDir string
	pid        int

	allocCtx    context.Context
	allocCancel context.CancelFunc
	rootCtx     context.Context
	rootCancel  context.CancelFunc

	// opMu serializes actions and tab mutations against the active tab.
	// Close() intentionally never acquires opMu so in-flight actions are
	// immediately interrupted when Close() cancels the allocator context.
	opMu sync.Mutex

	stateMu      sync.RWMutex
	rootTargetID target.ID
	activeTabID  target.ID
	tabs         map[target.ID]*tabEntry
	frames       map[cdp.FrameID]FrameInfo
	boxCleanup   func() error
	runBegun     bool
	stopRunWatch func() bool

	closed    atomic.Bool
	closeOnce sync.Once

	logger *slog.Logger
	tracer trace.Tracer
}

// ID returns the unique HUGO session identifier.
func (s *Session) ID() string { return s.id }

// AccountID returns the owning tenant account identifier.
func (s *Session) AccountID() string { return s.accountID }

// BotID returns the bot identifier whose persistent Chrome profile backs this session.
func (s *Session) BotID() string { return s.botID }

// RunID returns the run identifier bound to this session, if any.
func (s *Session) RunID() string { return s.runID }

// ComputerID returns the companion computer hosting the browser.
func (s *Session) ComputerID() string { return s.computerID }

// ProfileDir returns the persistent Chrome profile directory inside the box.
func (s *Session) ProfileDir() string { return s.profileDir }

// PID returns the Chrome process identifier reported by BOX-CHROME.
func (s *Session) PID() int { return s.pid }

// Closed reports whether the session has been closed.
func (s *Session) Closed() bool { return s.closed.Load() }

// Context returns the chromedp context for the currently active tab.
// Callers may derive per-action timeouts from this context because the browser
// and primary tab are already allocated before Open returns.
func (s *Session) Context() context.Context {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	if te, ok := s.tabs[s.activeTabID]; ok && te.ctx != nil {
		return te.ctx
	}
	return s.rootCtx
}

// Run executes chromedp actions sequentially against the active tab.
func (s *Session) Run(actions ...chromedp.Action[chromedp.Void]) error {
	return s.RunContext(context.Background(), actions...)
}

// RunContext executes chromedp actions sequentially against the active tab
// while honoring cancellation and deadlines from ctx.
func (s *Session) RunContext(ctx context.Context, actions ...chromedp.Action[chromedp.Void]) error {
	if s.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	if s.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}
	tabCtx, err := s.activeTabContextLocked(ctx)
	if err != nil {
		return err
	}
	if len(actions) == 0 {
		return nil
	}

	callCtx, cleanup := deriveCallContext(tabCtx, ctx)
	defer cleanup()

	if err := chromedp.Do(callCtx, actions...); err != nil {
		if s.closed.Load() {
			return ports.ErrBrowserSessionClosed
		}
		return err
	}
	return nil
}

// RunAction executes a single typed chromedp action against s's active tab and
// returns its typed result.
func RunAction[T any](ctx context.Context, s *Session, action chromedp.Action[T]) (T, error) {
	var zero T
	if s == nil {
		return zero, fmt.Errorf("session: session is nil: %w", ports.ErrInvalidInput)
	}
	if s.closed.Load() {
		return zero, ports.ErrBrowserSessionClosed
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return zero, err
		}
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	if s.closed.Load() {
		return zero, ports.ErrBrowserSessionClosed
	}
	tabCtx, err := s.activeTabContextLocked(ctx)
	if err != nil {
		return zero, err
	}

	callCtx, cleanup := deriveCallContext(tabCtx, ctx)
	defer cleanup()

	val, err := chromedp.Run(callCtx, action)
	if err != nil {
		if s.closed.Load() {
			return zero, ports.ErrBrowserSessionClosed
		}
		return zero, err
	}
	return val, nil
}

// Tabs returns a deterministic snapshot of all page tabs tracked by the session.
func (s *Session) Tabs() []TabInfo {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	out := make([]TabInfo, 0, len(s.tabs))
	for _, te := range s.tabs {
		info := te.info
		info.Active = te.info.ID == s.activeTabID
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Active != out[j].Active {
			return out[i].Active
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// ActiveTab returns metadata for the currently active tab.
func (s *Session) ActiveTab() (TabInfo, bool) {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	te, ok := s.tabs[s.activeTabID]
	if !ok {
		return TabInfo{}, false
	}
	info := te.info
	info.Active = true
	return info, true
}

// TabContext returns the chromedp context for a tracked tab, lazily attaching
// a child target context if the tab was opened by page script (e.g. window.open).
func (s *Session) TabContext(tabID target.ID) (context.Context, error) {
	if s.closed.Load() {
		return nil, ports.ErrBrowserSessionClosed
	}
	if tabID == "" {
		return nil, ErrTabNotFound
	}

	s.stateMu.RLock()
	te, ok := s.tabs[tabID]
	if ok && te.ctx != nil {
		ctx := te.ctx
		s.stateMu.RUnlock()
		return ctx, nil
	}
	s.stateMu.RUnlock()
	if !ok {
		return nil, ErrTabNotFound
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.closed.Load() {
		return nil, ports.ErrBrowserSessionClosed
	}
	return s.ensureTabAttachedLocked(context.Background(), tabID)
}

// NewTab opens a new page tab in the bot's browser, switches the session's
// active tab to it, optionally navigates to rawURL, and refreshes its frames.
func (s *Session) NewTab(ctx context.Context, rawURL string) (TabInfo, error) {
	if s.closed.Load() {
		return TabInfo{}, ports.ErrBrowserSessionClosed
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return TabInfo{}, err
		}
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	if s.closed.Load() {
		return TabInfo{}, ports.ErrBrowserSessionClosed
	}

	var tabRef atomic.Pointer[target.ID]
	childCtx, childCancel := chromedp.NewContext(s.rootCtx, chromedp.WithListener(func(ev any) {
		if idPtr := tabRef.Load(); idPtr != nil {
			s.handleTargetEvent(*idPtr, ev)
		}
	}))

	stopWatch := func() bool { return true }
	if ctx != nil && ctx.Done() != nil {
		stopWatch = context.AfterFunc(ctx, childCancel)
	}

	var (
		createdID  target.ID
		prevActive target.ID
	)
	var actions []chromedp.Action[chromedp.Void]
	actions = append(actions, chromedp.Func(func(tCtx context.Context, tgt *chromedp.Target) error {
		if tgt == nil || tgt.TargetID == "" {
			return fmt.Errorf("session: new tab attached with empty target id")
		}
		tid := tgt.TargetID
		createdID = tid
		tabRef.Store(&tid)

		s.stateMu.Lock()
		prevActive = s.activeTabID
		s.tabs[tid] = &tabEntry{
			info: TabInfo{
				ID:     tid,
				URL:    "about:blank",
				Active: true,
			},
			ctx:    childCtx,
			cancel: childCancel,
		}
		s.activeTabID = tid
		s.stateMu.Unlock()
		return nil
	}))
	if trimmed := strings.TrimSpace(rawURL); trimmed != "" {
		actions = append(actions, chromedp.Navigate(trimmed))
	}
	actions = append(actions, chromedp.Func(func(tCtx context.Context, tgt *chromedp.Target) error {
		if tgt != nil && tgt.TargetID != "" {
			if ft, ftErr := chromedp.Call(tCtx, page.GetFrameTree, cdp.Empty{}); ftErr == nil && ft.FrameTree != nil {
				s.replaceTabFrames(tgt.TargetID, ft.FrameTree)
			}
		}
		return nil
	}))

	err := chromedp.Do(childCtx, actions...)
	if !stopWatch() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		childCancel()
		if createdID != "" {
			s.stateMu.Lock()
			delete(s.tabs, createdID)
			s.deleteFramesForTabLocked(createdID)
			if s.activeTabID == createdID {
				if _, ok := s.tabs[prevActive]; ok {
					s.activeTabID = prevActive
				} else {
					s.activeTabID = s.pickFallbackActiveTabLocked()
				}
			}
			s.stateMu.Unlock()
		}
		if s.closed.Load() {
			return TabInfo{}, ports.ErrBrowserSessionClosed
		}
		return TabInfo{}, err
	}

	info, _ := s.ActiveTab()
	return info, nil
}

// SwitchTab focuses tabID and makes it the session's active tab for subsequent
// Run / RunContext / Context calls.
func (s *Session) SwitchTab(ctx context.Context, tabID target.ID) (TabInfo, error) {
	if s.closed.Load() {
		return TabInfo{}, ports.ErrBrowserSessionClosed
	}
	if tabID == "" {
		return TabInfo{}, ErrTabNotFound
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return TabInfo{}, err
		}
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	if s.closed.Load() {
		return TabInfo{}, ports.ErrBrowserSessionClosed
	}

	tabCtx, err := s.ensureTabAttachedLocked(ctx, tabID)
	if err != nil {
		return TabInfo{}, err
	}

	callCtx, cleanup := deriveCallContext(tabCtx, ctx)
	defer cleanup()

	_, _ = chromedp.CallBrowser(callCtx, target.ActivateTarget, target.ActivateTargetParams{
		TargetID: tabID,
	})
	if ft, ftErr := chromedp.Call(callCtx, page.GetFrameTree, cdp.Empty{}); ftErr == nil && ft.FrameTree != nil {
		s.replaceTabFrames(tabID, ft.FrameTree)
	}

	s.stateMu.Lock()
	if te, ok := s.tabs[tabID]; ok {
		s.activeTabID = tabID
		info := te.info
		info.Active = true
		s.stateMu.Unlock()
		return info, nil
	}
	s.stateMu.Unlock()
	return TabInfo{}, ErrTabNotFound
}

// CloseTab closes the specified tab target. Closing the last remaining tab is
// refused with ErrLastTab so the session always retains an active target until
// Session.Close is called.
func (s *Session) CloseTab(ctx context.Context, tabID target.ID) error {
	if s.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}
	if tabID == "" {
		return ErrTabNotFound
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	if s.closed.Load() {
		return ports.ErrBrowserSessionClosed
	}

	s.stateMu.Lock()
	te, ok := s.tabs[tabID]
	if !ok {
		s.stateMu.Unlock()
		return ErrTabNotFound
	}
	if len(s.tabs) <= 1 {
		s.stateMu.Unlock()
		return ErrLastTab
	}
	isRoot := te.isRoot
	cancelFn := te.cancel
	delete(s.tabs, tabID)
	s.deleteFramesForTabLocked(tabID)
	var fallbackID target.ID
	if s.activeTabID == tabID {
		s.activeTabID = s.pickFallbackActiveTabLocked()
		fallbackID = s.activeTabID
	}
	s.stateMu.Unlock()

	if isRoot || cancelFn == nil {
		// Never cancel s.rootCtx while child tabs share its Browser; close the
		// page target via Target.closeTarget instead.
		callCtx, cleanup := deriveCallContext(s.rootCtx, ctx)
		defer cleanup()
		_, _ = chromedp.CallBrowser(callCtx, target.CloseTarget, target.CloseTargetParams{
			TargetID: tabID,
		})
	} else {
		cancelFn()
	}
	if fallbackID != "" {
		_, _ = s.ensureTabAttachedLocked(ctx, fallbackID)
	}
	return nil
}

// Frames returns a deterministic snapshot of all frames (main frame and iframes)
// tracked on the currently active tab.
func (s *Session) Frames() []FrameInfo {
	s.stateMu.RLock()
	active := s.activeTabID
	s.stateMu.RUnlock()
	return s.FramesForTab(active)
}

// FramesForTab returns all frames tracked for tabID, ordered with the main frame
// first followed by child frames sorted by frame ID.
func (s *Session) FramesForTab(tabID target.ID) []FrameInfo {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	out := make([]FrameInfo, 0)
	for _, f := range s.frames {
		if f.TabID == tabID {
			out = append(out, f)
		}
	}
	sortFrames(out)
	return out
}

// AllFrames returns all frames tracked across every tab in the session.
func (s *Session) AllFrames() []FrameInfo {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	out := make([]FrameInfo, 0, len(s.frames))
	for _, f := range s.frames {
		out = append(out, f)
	}
	sortFrames(out)
	return out
}

// Frame looks up a tracked frame by its CDP FrameID.
func (s *Session) Frame(frameID cdp.FrameID) (FrameInfo, bool) {
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	f, ok := s.frames[frameID]
	return f, ok
}

// RefreshFrames queries Page.getFrameTree on the active tab, reconciles tracked
// frames, and returns the updated frame list for the active tab.
func (s *Session) RefreshFrames(ctx context.Context) ([]FrameInfo, error) {
	if s.closed.Load() {
		return nil, ports.ErrBrowserSessionClosed
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}

	s.opMu.Lock()
	defer s.opMu.Unlock()

	if s.closed.Load() {
		return nil, ports.ErrBrowserSessionClosed
	}
	s.stateMu.RLock()
	activeID := s.activeTabID
	tabCtx := s.rootCtx
	if te, ok := s.tabs[activeID]; ok && te.ctx != nil {
		tabCtx = te.ctx
	}
	s.stateMu.RUnlock()

	callCtx, cleanup := deriveCallContext(tabCtx, ctx)
	defer cleanup()

	ft, err := chromedp.Call(callCtx, page.GetFrameTree, cdp.Empty{})
	if err != nil {
		if s.closed.Load() {
			return nil, ports.ErrBrowserSessionClosed
		}
		return nil, err
	}
	if ft.FrameTree != nil {
		s.replaceTabFrames(activeID, ft.FrameTree)
	}
	return s.FramesForTab(activeID), nil
}

// Close detaches and closes every tab opened by this session, closes the
// chromedp remote allocator WebSocket without terminating the bot's persistent
// Chromium process, releases any box client resources, ends the run with the
// computer lifecycle manager, and unregisters the session from Manager.
// Close is safe to call concurrently and idempotent.
func (s *Session) Close() error {
	var firstErr error
	s.closeOnce.Do(func() {
		s.closed.Store(true)

		s.stateMu.Lock()
		stopRunWatch := s.stopRunWatch
		s.stopRunWatch = nil
		childCancels := make([]context.CancelFunc, 0, len(s.tabs))
		for _, te := range s.tabs {
			if !te.isRoot && te.cancel != nil {
				childCancels = append(childCancels, te.cancel)
			}
		}
		cleanupFn := s.boxCleanup
		s.boxCleanup = nil
		runBegun := s.runBegun
		s.runBegun = false
		s.stateMu.Unlock()

		if stopRunWatch != nil {
			stopRunWatch()
		}

		// Cancel child tabs first, then root tab, then the remote allocator.
		for _, cancelFn := range childCancels {
			cancelFn()
		}
		if s.rootCancel != nil {
			s.rootCancel()
		}
		if s.allocCancel != nil {
			s.allocCancel()
		}
		if s.allocCtx != nil {
			if fc := chromedp.FromContext(s.allocCtx); fc != nil && fc.Allocator != nil {
				fc.Allocator.Wait()
			}
		}

		if cleanupFn != nil {
			if err := cleanupFn(); err != nil && firstErr == nil {
				firstErr = err
			}
		}

		if runBegun && s.manager != nil && s.manager.lifecycle != nil && s.runID != "" {
			endCtx, endCancel := context.WithTimeout(
				ports.WithAccount(context.Background(), s.accountID),
				defaultCloseTimeout,
			)
			if err := s.manager.lifecycle.EndRun(endCtx, s.computerID, s.runID); err != nil &&
				!errors.Is(err, ports.ErrNotFound) && firstErr == nil {
				firstErr = err
			}
			endCancel()
		}

		if s.manager != nil {
			s.manager.unregisterSession(s)
		}

		if s.logger != nil {
			logCtx := ports.WithAccount(context.Background(), s.accountID)
			s.logger.InfoContext(logCtx, sessionLogEvent,
				slog.String("account_id", s.accountID),
				slog.String("bot_id", s.botID),
				slog.String("run_id", s.runID),
				slog.String("outcome", "closed"),
				slog.String("computer_id", s.computerID),
				slog.String("session_id", s.id),
			)
		}
	})
	return firstErr
}

func (s *Session) ensureTabAttachedLocked(ctx context.Context, tabID target.ID) (context.Context, error) {
	s.stateMu.RLock()
	te, ok := s.tabs[tabID]
	if ok && te.ctx != nil {
		tabCtx := te.ctx
		s.stateMu.RUnlock()
		return tabCtx, nil
	}
	s.stateMu.RUnlock()
	if !ok {
		return nil, ErrTabNotFound
	}

	childCtx, childCancel := chromedp.NewContext(
		s.rootCtx,
		chromedp.WithTargetID(tabID),
		chromedp.WithListener(func(ev any) {
			s.handleTargetEvent(tabID, ev)
		}),
	)

	stopWatch := func() bool { return true }
	if ctx != nil && ctx.Done() != nil {
		stopWatch = context.AfterFunc(ctx, childCancel)
	}
	err := chromedp.Do(childCtx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
		if ft, ftErr := chromedp.Call(tCtx, page.GetFrameTree, cdp.Empty{}); ftErr == nil && ft.FrameTree != nil {
			s.replaceTabFrames(tabID, ft.FrameTree)
		}
		return nil
	}))
	if !stopWatch() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		childCancel()
		return nil, err
	}

	s.stateMu.Lock()
	if cur, exists := s.tabs[tabID]; exists {
		cur.ctx = childCtx
		cur.cancel = childCancel
	} else {
		s.stateMu.Unlock()
		childCancel()
		return nil, ErrTabNotFound
	}
	s.stateMu.Unlock()
	return childCtx, nil
}

func (s *Session) seedTargets(infos []*target.Info) {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	for _, info := range infos {
		if info == nil || info.Type != "page" || info.TargetID == "" {
			continue
		}
		if te, ok := s.tabs[info.TargetID]; ok {
			if info.URL != "" {
				te.info.URL = info.URL
			}
			if info.Title != "" {
				te.info.Title = info.Title
			}
			if info.OpenerID != "" {
				te.info.OpenerID = info.OpenerID
			}
			continue
		}
		s.tabs[info.TargetID] = &tabEntry{
			info: TabInfo{
				ID:       info.TargetID,
				URL:      info.URL,
				Title:    info.Title,
				OpenerID: info.OpenerID,
			},
		}
	}
}

func (s *Session) handleBrowserEvent(ev any) {
	switch e := ev.(type) {
	case *target.EventTargetCreated:
		if e.TargetInfo == nil || e.TargetInfo.Type != "page" || e.TargetInfo.TargetID == "" {
			return
		}
		s.stateMu.Lock()
		if te, ok := s.tabs[e.TargetInfo.TargetID]; ok {
			if e.TargetInfo.URL != "" {
				te.info.URL = e.TargetInfo.URL
			}
			if e.TargetInfo.Title != "" {
				te.info.Title = e.TargetInfo.Title
			}
			if e.TargetInfo.OpenerID != "" {
				te.info.OpenerID = e.TargetInfo.OpenerID
			}
		} else {
			s.tabs[e.TargetInfo.TargetID] = &tabEntry{
				info: TabInfo{
					ID:       e.TargetInfo.TargetID,
					URL:      e.TargetInfo.URL,
					Title:    e.TargetInfo.Title,
					OpenerID: e.TargetInfo.OpenerID,
				},
			}
		}
		s.stateMu.Unlock()

	case *target.EventTargetInfoChanged:
		if e.TargetInfo == nil || e.TargetInfo.Type != "page" || e.TargetInfo.TargetID == "" {
			return
		}
		s.stateMu.Lock()
		if te, ok := s.tabs[e.TargetInfo.TargetID]; ok {
			te.info.URL = e.TargetInfo.URL
			te.info.Title = e.TargetInfo.Title
			if e.TargetInfo.OpenerID != "" {
				te.info.OpenerID = e.TargetInfo.OpenerID
			}
		} else {
			s.tabs[e.TargetInfo.TargetID] = &tabEntry{
				info: TabInfo{
					ID:       e.TargetInfo.TargetID,
					URL:      e.TargetInfo.URL,
					Title:    e.TargetInfo.Title,
					OpenerID: e.TargetInfo.OpenerID,
				},
			}
		}
		s.stateMu.Unlock()

	case *target.EventTargetDestroyed:
		if e.TargetID == "" {
			return
		}
		s.stateMu.Lock()
		delete(s.tabs, e.TargetID)
		s.deleteFramesForTabLocked(e.TargetID)
		if s.activeTabID == e.TargetID {
			s.activeTabID = s.pickFallbackActiveTabLocked()
		}
		s.stateMu.Unlock()
	}
}

func (s *Session) handleTargetEvent(tabID target.ID, ev any) {
	switch e := ev.(type) {
	case *page.EventFrameAttached:
		if e.FrameID == "" {
			return
		}
		s.stateMu.Lock()
		cur := s.frames[e.FrameID]
		cur.ID = e.FrameID
		cur.ParentID = e.ParentFrameID
		cur.TabID = tabID
		cur.IsMain = e.ParentFrameID == ""
		s.frames[e.FrameID] = cur
		s.stateMu.Unlock()

	case *page.EventFrameNavigated:
		if e.Frame == nil || e.Frame.ID == "" {
			return
		}
		fullURL := e.Frame.URL + e.Frame.URLFragment
		fi := FrameInfo{
			ID:             e.Frame.ID,
			ParentID:       e.Frame.ParentID,
			TabID:          tabID,
			Name:           e.Frame.Name,
			URL:            fullURL,
			SecurityOrigin: e.Frame.SecurityOrigin,
			MimeType:       e.Frame.MimeType,
			IsMain:         e.Frame.ParentID == "",
		}
		s.stateMu.Lock()
		if fi.IsMain {
			// Main frame navigated to a new document; prune old child frames of this tab.
			for id, existing := range s.frames {
				if existing.TabID == tabID && id != fi.ID {
					delete(s.frames, id)
				}
			}
			if te, ok := s.tabs[tabID]; ok && fullURL != "" {
				te.info.URL = fullURL
			}
		}
		s.frames[fi.ID] = fi
		s.stateMu.Unlock()

	case *page.EventNavigatedWithinDocument:
		if e.FrameID == "" {
			return
		}
		s.stateMu.Lock()
		if cur, ok := s.frames[e.FrameID]; ok {
			cur.URL = e.URL
			s.frames[e.FrameID] = cur
			if cur.IsMain {
				if te, ok := s.tabs[tabID]; ok && e.URL != "" {
					te.info.URL = e.URL
				}
			}
		}
		s.stateMu.Unlock()

	case *page.EventFrameDetached:
		if e.FrameID == "" {
			return
		}
		s.stateMu.Lock()
		s.deleteFrameSubtreeLocked(e.FrameID)
		s.stateMu.Unlock()
	}
}

func (s *Session) replaceTabFrames(tabID target.ID, tree *page.FrameTree) {
	if tree == nil {
		return
	}
	collected := make([]FrameInfo, 0, 4)
	var walk func(node *page.FrameTree)
	walk = func(node *page.FrameTree) {
		if node == nil || node.Frame == nil || node.Frame.ID == "" {
			return
		}
		f := node.Frame
		collected = append(collected, FrameInfo{
			ID:             f.ID,
			ParentID:       f.ParentID,
			TabID:          tabID,
			Name:           f.Name,
			URL:            f.URL + f.URLFragment,
			SecurityOrigin: f.SecurityOrigin,
			MimeType:       f.MimeType,
			IsMain:         f.ParentID == "",
		})
		for _, child := range node.ChildFrames {
			walk(child)
		}
	}
	walk(tree)

	s.stateMu.Lock()
	s.deleteFramesForTabLocked(tabID)
	for _, fi := range collected {
		s.frames[fi.ID] = fi
		if fi.IsMain && fi.URL != "" {
			if te, ok := s.tabs[tabID]; ok {
				te.info.URL = fi.URL
			}
		}
	}
	s.stateMu.Unlock()
}

func (s *Session) deleteFramesForTabLocked(tabID target.ID) {
	for id, f := range s.frames {
		if f.TabID == tabID {
			delete(s.frames, id)
		}
	}
}

func (s *Session) deleteFrameSubtreeLocked(frameID cdp.FrameID) {
	queue := []cdp.FrameID{frameID}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		delete(s.frames, cur)
		for id, f := range s.frames {
			if f.ParentID == cur {
				queue = append(queue, id)
			}
		}
	}
}

func (s *Session) activeTabContextLocked(ctx context.Context) (context.Context, error) {
	s.stateMu.RLock()
	activeID := s.activeTabID
	if te, ok := s.tabs[activeID]; ok && te.ctx != nil {
		tabCtx := te.ctx
		s.stateMu.RUnlock()
		return tabCtx, nil
	}
	_, exists := s.tabs[activeID]
	s.stateMu.RUnlock()
	if exists {
		return s.ensureTabAttachedLocked(ctx, activeID)
	}
	if s.rootCtx == nil {
		return nil, ports.ErrBrowserSessionClosed
	}
	return s.rootCtx, nil
}

func (s *Session) pickFallbackActiveTabLocked() target.ID {
	if te, ok := s.tabs[s.rootTargetID]; ok && te.ctx != nil {
		return s.rootTargetID
	}
	var attached []target.ID
	var all []target.ID
	for id, te := range s.tabs {
		all = append(all, id)
		if te.ctx != nil {
			attached = append(attached, id)
		}
	}
	if len(attached) > 0 {
		sort.Slice(attached, func(i, j int) bool { return attached[i] < attached[j] })
		return attached[0]
	}
	if len(all) == 0 {
		return ""
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	return all[0]
}

func sortFrames(frames []FrameInfo) {
	sort.Slice(frames, func(i, j int) bool {
		if frames[i].TabID != frames[j].TabID {
			return frames[i].TabID < frames[j].TabID
		}
		if frames[i].IsMain != frames[j].IsMain {
			return frames[i].IsMain
		}
		return frames[i].ID < frames[j].ID
	})
}

func deriveCallContext(tabCtx, callerCtx context.Context) (context.Context, func()) {
	if callerCtx == nil || callerCtx == tabCtx {
		return tabCtx, func() {}
	}
	var (
		callCtx context.Context
		cancel  context.CancelFunc
	)
	if dl, ok := callerCtx.Deadline(); ok {
		callCtx, cancel = context.WithDeadline(tabCtx, dl)
	} else {
		callCtx, cancel = context.WithCancel(tabCtx)
	}
	stop := context.AfterFunc(callerCtx, cancel)
	return callCtx, func() {
		stop()
		cancel()
	}
}

func resolveAccountID(ctx context.Context, explicit string) (string, error) {
	if trimmed := strings.TrimSpace(explicit); trimmed != "" {
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok && ctxAcct != trimmed {
			return "", fmt.Errorf("session: account %q does not match context account: %w", trimmed, ports.ErrInvalidInput)
		}
		return trimmed, nil
	}
	return ports.RequireAccount(ctx)
}

func validateBotID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", fmt.Errorf("session: bot_id is required: %w", ports.ErrInvalidInput)
	}
	if len(id) > maxBotIDLength {
		return "", fmt.Errorf("session: bot_id too long: %w", ports.ErrInvalidInput)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\\x00") {
		return "", fmt.Errorf("session: invalid bot_id path component: %w", ports.ErrPathEscape)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.'
		if !ok {
			return "", fmt.Errorf("session: bot_id contains invalid character: %w", ports.ErrInvalidInput)
		}
	}
	return id, nil
}

// validateCDPEndpoint enforces that plaintext ws:// CDP endpoints target
// loopback only (matching BOX-CHROME's 127.0.0.1 proxy) while allowing TLS wss://.
func validateCDPEndpoint(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("session: empty cdp endpoint: %w", ports.ErrBackendUnavailable)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return fmt.Errorf("session: invalid cdp endpoint: %w", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "wss":
		return nil
	case "ws":
		host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
		if host == "localhost" {
			return nil
		}
		addr, parseErr := netip.ParseAddr(host)
		if parseErr != nil || !addr.IsLoopback() {
			return ports.ErrNonLoopbackDevToolsRefused
		}
		return nil
	default:
		return fmt.Errorf("session: unsupported cdp scheme %q: %w", scheme, ports.ErrInvalidInput)
	}
}

func isUnavailableError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrComputerUnavailable) ||
		errors.Is(err, ports.ErrBackendUnavailable) ||
		errors.Is(err, ports.ErrProviderUnavailable) ||
		errors.Is(err, ports.ErrProviderRateLimited) ||
		errors.Is(err, ports.ErrComputerNotRunning) ||
		errors.Is(err, ports.ErrComputerNotFound) ||
		errors.Is(err, chrome.ErrScreenFailed) ||
		errors.Is(err, chrome.ErrLivenessFailed) ||
		errors.Is(err, chrome.ErrBrowserNotStarted) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

func isRetryableOpenError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, ports.ErrInvalidInput) ||
		errors.Is(err, ports.ErrPathEscape) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ports.ErrBoxKeyChanged) ||
		errors.Is(err, ports.ErrBadSignature) ||
		errors.Is(err, ports.ErrNonLoopbackDevToolsRefused) ||
		errors.Is(err, chrome.ErrScreenFailed) ||
		errors.Is(err, chrome.ErrRestartThrottled) ||
		errors.Is(err, chrome.ErrChromeBinaryNotFound) ||
		errors.Is(err, chrome.ErrManagerClosed) ||
		errors.Is(err, ErrManagerClosed) {
		return false
	}
	return true
}

func minPositiveDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func sanitizeCDPError(err error) error {
	if err == nil {
		return nil
	}
	cleaned := telemetry.ScrubString(redactCDPEndpointsInText(err.Error()), false)
	if cleaned == err.Error() {
		return err
	}
	return errors.New(cleaned)
}

// redactCDPEndpointsInText masks /devtools/browser/<token> capability tokens
// so they never appear in error strings or logs.
func redactCDPEndpointsInText(s string) string {
	const (
		marker      = "/devtools/browser/"
		replacement = "[redacted]"
	)
	if !strings.Contains(s, marker) {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	rest := s
	for {
		idx := strings.Index(rest, marker)
		if idx < 0 {
			out.WriteString(rest)
			return out.String()
		}
		start := idx + len(marker)
		out.WriteString(rest[:start])
		end := start
		for end < len(rest) {
			c := rest[end]
			if c == ' ' || c == '"' || c == '\'' || c == ')' || c == '?' || c == '#' || c == ',' || c == '\n' || c == '\r' || c == '\t' {
				break
			}
			end++
		}
		out.WriteString(replacement)
		rest = rest[end:]
	}
}
