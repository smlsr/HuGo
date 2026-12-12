package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/browser/session"
	"github.com/hugo-ai/hugo/internal/computer/lifecycle"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultHandoffRefreshSkew triggers automatic refresh of a provider Live
	// View URL when it is within this window of expiring.
	DefaultHandoffRefreshSkew = 30 * time.Second

	// DefaultHandoffTTL is the default validity window for local_host_window
	// and box_screencast handoffs when no lease expiry is present.
	DefaultHandoffTTL = 15 * time.Minute

	// DefaultCloudFetchTimeout bounds a single provider live-view fetch call.
	DefaultCloudFetchTimeout = 10 * time.Second

	maxDropLogKeys    = 1024
	maxCloudBodyBytes = 1 << 20
)

var (
	// ErrNoTakeover is returned when a viewer sends input while no takeover
	// lease is active. Wraps ports.ErrBoxLeaseLost for canonical 409 mapping.
	ErrNoTakeover = fmt.Errorf("%w: no active takeover lease", ports.ErrBoxLeaseLost)

	// ErrLeaseNotHeld is returned when a viewer's holder or fence does not match
	// the active takeover lease. Wraps ports.ErrBoxLeaseLost.
	ErrLeaseNotHeld = fmt.Errorf("%w: takeover lease not held by caller", ports.ErrBoxLeaseLost)

	// ErrHandoffExpired is returned when a provider_live_view handoff has no
	// valid future expiry even after invoking the refresh hook.
	ErrHandoffExpired = errors.New("live: provider live-view handoff expired")

	// ErrCredentialLeak is returned when a handoff URL or payload embeds
	// credentials, forbidden query parameters, or known secret values.
	ErrCredentialLeak = errors.New("live: credential leak detected in live-view handoff")

	// ErrUnsupportedHandoffMode is returned when a handoff mode or backend kind
	// cannot be resolved to one of the three CR-007 LiveViewHandoffMode values.
	ErrUnsupportedHandoffMode = errors.New("live: unsupported live-view handoff mode")
)

var forbiddenQueryParams = map[string]struct{}{
	"api_key":        {},
	"apikey":         {},
	"api-key":        {},
	"key":            {},
	"secret":         {},
	"client_secret":  {},
	"password":       {},
	"passwd":         {},
	"pwd":            {},
	"authorization":  {},
	"auth":           {},
	"access_token":   {},
	"refresh_token":  {},
	"bearer":         {},
	"cookie":         {},
	"session_secret": {},
	"bb_api_key":     {},
	"x-bb-api-key":   {},
	"kernel_api_key": {},
}

// LeaseController abstracts fenced single-controller takeover lease management.
type LeaseController interface {
	Takeover(ctx context.Context, computerID, botID, holderID string) (ports.ScreenLease, error)
	Renew(ctx context.Context, computerID, botID, holderID string, fence uint64) (ports.ScreenLease, error)
	HandBack(ctx context.Context, computerID, botID, holderID string, fence uint64) error
	Validate(ctx context.Context, computerID, botID, holderID string, fence uint64) error
	Current(ctx context.Context, computerID, botID string) (ports.ScreenLease, bool, error)
}

type lifecycleLeaseAdapter struct {
	mgr *lifecycle.LeaseManager
}

// NewLifecycleLeaseAdapter wraps a PROV-LIFECYCLE LeaseManager as a LeaseController
// that strictly enforces LeaseKindTakeover for viewer input.
func NewLifecycleLeaseAdapter(mgr *lifecycle.LeaseManager) LeaseController {
	if mgr == nil {
		return nil
	}
	return &lifecycleLeaseAdapter{mgr: mgr}
}

func (a *lifecycleLeaseAdapter) Takeover(ctx context.Context, computerID, botID, holderID string) (ports.ScreenLease, error) {
	lease, err := a.mgr.Takeover(ctx, computerID, botID, holderID, 0)
	if err != nil {
		return ports.ScreenLease{}, err
	}
	return lease.ToScreenLease(), nil
}

func (a *lifecycleLeaseAdapter) Renew(ctx context.Context, computerID, botID, holderID string, fence uint64) (ports.ScreenLease, error) {
	cur, ok, err := a.mgr.Current(ctx, computerID, botID)
	if err != nil {
		return ports.ScreenLease{}, err
	}
	if !ok || cur.Kind != lifecycle.LeaseKindTakeover {
		return ports.ScreenLease{}, ErrNoTakeover
	}
	if cur.Holder != holderID {
		return ports.ScreenLease{}, ErrLeaseNotHeld
	}
	lease, err := a.mgr.Renew(ctx, computerID, botID, fence, 0)
	if err != nil {
		return ports.ScreenLease{}, err
	}
	return lease.ToScreenLease(), nil
}

func (a *lifecycleLeaseAdapter) HandBack(ctx context.Context, computerID, botID, holderID string, fence uint64) error {
	cur, ok, err := a.mgr.Current(ctx, computerID, botID)
	if err != nil {
		return err
	}
	if !ok || cur.Kind != lifecycle.LeaseKindTakeover {
		return ErrNoTakeover
	}
	if cur.Holder != holderID {
		return ErrLeaseNotHeld
	}
	return a.mgr.HandBack(ctx, computerID, botID, fence)
}

func (a *lifecycleLeaseAdapter) Validate(ctx context.Context, computerID, botID, holderID string, fence uint64) error {
	cur, ok, err := a.mgr.Current(ctx, computerID, botID)
	if err != nil {
		return err
	}
	if !ok || cur.Kind != lifecycle.LeaseKindTakeover {
		return ErrNoTakeover
	}
	if cur.Holder != holderID {
		return ErrLeaseNotHeld
	}
	validated, err := a.mgr.Validate(ctx, computerID, botID, fence)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrLeaseNotHeld, err)
	}
	if validated.Kind != lifecycle.LeaseKindTakeover || validated.Holder != holderID {
		return ErrLeaseNotHeld
	}
	return nil
}

func (a *lifecycleLeaseAdapter) Current(ctx context.Context, computerID, botID string) (ports.ScreenLease, bool, error) {
	cur, ok, err := a.mgr.Current(ctx, computerID, botID)
	if err != nil {
		return ports.ScreenLease{}, false, err
	}
	if !ok || cur.Kind != lifecycle.LeaseKindTakeover {
		return ports.ScreenLease{}, false, nil
	}
	return cur.ToScreenLease(), true, nil
}

// InputDispatcher forwards validated pointer and keyboard events to a browser
// target (CDP via BRW-SESSION or hugo-boxd via ports.Box).
type InputDispatcher interface {
	Dispatch(ctx context.Context, req ports.InputRequest) error
}

// CDPInputDispatcher forwards ports.InputRequest events to a BRW-SESSION tab
// via CDP Input.dispatchMouseEvent, Input.dispatchKeyEvent, and Input.insertText.
type CDPInputDispatcher struct {
	sess *session.Session
}

// NewCDPInputDispatcher constructs an InputDispatcher targeting sess.
func NewCDPInputDispatcher(sess *session.Session) (*CDPInputDispatcher, error) {
	if sess == nil {
		return nil, fmt.Errorf("%w: session is required", ports.ErrInvalidInput)
	}
	return &CDPInputDispatcher{sess: sess}, nil
}

// Dispatch translates req into CDP Input domain commands on the active tab.
func (d *CDPInputDispatcher) Dispatch(ctx context.Context, req ports.InputRequest) error {
	if err := validateInputRequest(req); err != nil {
		return err
	}
	if d.sess.Closed() {
		return ports.ErrBrowserSessionClosed
	}
	tabCtx := d.sess.Context()
	if tabCtx == nil {
		return ports.ErrBrowserSessionClosed
	}
	callCtx, cancel := bindContext(tabCtx, ctx)
	defer cancel()

	mods := modifierBitmask(req.Modifiers)

	switch req.Kind {
	case ports.InputKindMouseMove:
		_, err := chromedp.Call(callCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:      input.DispatchMouseEventTypeMouseMoved,
			X:         float64(req.X),
			Y:         float64(req.Y),
			Modifiers: mods,
		})
		return sanitizeErr(err)

	case ports.InputKindMouseDown:
		_, err := chromedp.Call(callCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:       input.DispatchMouseEventTypeMousePressed,
			X:          float64(req.X),
			Y:          float64(req.Y),
			Button:     mapMouseButton(req.Button),
			ClickCount: 1,
			Modifiers:  mods,
		})
		return sanitizeErr(err)

	case ports.InputKindMouseUp:
		_, err := chromedp.Call(callCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:       input.DispatchMouseEventTypeMouseReleased,
			X:          float64(req.X),
			Y:          float64(req.Y),
			Button:     mapMouseButton(req.Button),
			ClickCount: 1,
			Modifiers:  mods,
		})
		return sanitizeErr(err)

	case ports.InputKindClick:
		btn := mapMouseButton(req.Button)
		if _, err := chromedp.Call(callCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:      input.DispatchMouseEventTypeMouseMoved,
			X:         float64(req.X),
			Y:         float64(req.Y),
			Modifiers: mods,
		}); err != nil {
			return sanitizeErr(err)
		}
		if _, err := chromedp.Call(callCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:       input.DispatchMouseEventTypeMousePressed,
			X:          float64(req.X),
			Y:          float64(req.Y),
			Button:     btn,
			ClickCount: 1,
			Modifiers:  mods,
		}); err != nil {
			return sanitizeErr(err)
		}
		_, err := chromedp.Call(callCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:       input.DispatchMouseEventTypeMouseReleased,
			X:          float64(req.X),
			Y:          float64(req.Y),
			Button:     btn,
			ClickCount: 1,
			Modifiers:  mods,
		})
		return sanitizeErr(err)

	case ports.InputKindWheel:
		_, err := chromedp.Call(callCtx, input.DispatchMouseEvent, input.DispatchMouseEventParams{
			Type:      input.DispatchMouseEventTypeMouseWheel,
			X:         float64(req.X),
			Y:         float64(req.Y),
			DeltaX:    float64(req.DeltaX),
			DeltaY:    float64(req.DeltaY),
			Modifiers: mods,
		})
		return sanitizeErr(err)

	case ports.InputKindKeyDown:
		_, err := chromedp.Call(callCtx, input.DispatchKeyEvent, buildKeyEventParams(
			input.DispatchKeyEventTypeKeyDown, req.Key, mods,
		))
		return sanitizeErr(err)

	case ports.InputKindKeyUp:
		_, err := chromedp.Call(callCtx, input.DispatchKeyEvent, buildKeyEventParams(
			input.DispatchKeyEventTypeKeyUp, req.Key, mods,
		))
		return sanitizeErr(err)

	case ports.InputKindType:
		_, err := chromedp.Call(callCtx, input.InsertText, input.InsertTextParams{
			Text: req.Text,
		})
		return sanitizeErr(err)

	default:
		return fmt.Errorf("%w: unsupported input kind %q", ports.ErrInvalidInput, req.Kind)
	}
}

// BoxInputDispatcher forwards validated ports.InputRequest events to hugo-boxd
// via ports.Box.Input.
type BoxInputDispatcher struct {
	box ports.Box
}

// NewBoxInputDispatcher constructs an InputDispatcher targeting box.
func NewBoxInputDispatcher(box ports.Box) (*BoxInputDispatcher, error) {
	if box == nil {
		return nil, fmt.Errorf("%w: box port is required", ports.ErrInvalidInput)
	}
	return &BoxInputDispatcher{box: box}, nil
}

// Dispatch forwards req to box.Input.
func (d *BoxInputDispatcher) Dispatch(ctx context.Context, req ports.InputRequest) error {
	if err := validateInputRequest(req); err != nil {
		return err
	}
	res, err := d.box.Input(ctx, req)
	if err != nil {
		return sanitizeErr(err)
	}
	if res != nil && !res.Accepted {
		return ErrLeaseNotHeld
	}
	return nil
}

// HandoffRefreshFunc mints a fresh signed provider_live_view handoff when the
// current handoff is missing, expired, or within the refresh skew window.
type HandoffRefreshFunc func(ctx context.Context) (ports.LiveViewHandoff, error)

// LocalHostPrompt carries non-secret metadata used to prompt the user on a
// paired local hugod host for local_host_window handoffs.
type LocalHostPrompt struct {
	HostName    string                   `json:"host_name,omitempty"`
	BotID       string                   `json:"bot_id,omitempty"`
	SessionID   string                   `json:"session_id,omitempty"`
	BackendKind ports.BrowserBackendKind `json:"backend_kind"`
	Message     string                   `json:"message"`
	ExpiresAt   time.Time                `json:"expires_at"`
}

// HandoffRequest configures TakeoverController.CreateHandoff across all three
// CR-007 modes: box_screencast, provider_live_view, and local_host_window.
type HandoffRequest struct {
	HolderID         string
	SkipLease        bool
	Session          ports.BrowserSession
	BackendKind      ports.BrowserBackendKind
	Mode             ports.LiveViewHandoffMode
	RemoteSessionID  string
	RemoteContextID  string
	InitialHandoff   *ports.LiveViewHandoff
	Refresh          HandoffRefreshFunc
	BoxScreencastURL string
	HostName         string
	ForbiddenSecrets []string
}

// HandoffResult contains the validated ports.LiveViewHandoff along with any
// acquired control lease and paired-host prompt details.
type HandoffResult struct {
	HandoffMode ports.LiveViewHandoffMode `json:"handoff_mode"`
	Handoff     ports.LiveViewHandoff     `json:"handoff"`
	Lease       *ports.ScreenLease        `json:"lease,omitempty"`
	LocalPrompt *LocalHostPrompt          `json:"local_prompt,omitempty"`
	Refreshed   bool                      `json:"refreshed,omitempty"`
}

// TakeoverConfig configures a TakeoverController.
type TakeoverConfig struct {
	AccountID           string
	BotID               string
	RunID               string
	ComputerID          string
	Leases              LeaseController
	Dispatcher          InputDispatcher
	BoxScreen           ports.BoxScreen
	BoxSessionID        string
	Clock               ports.Clock
	Tracer              trace.Tracer
	Logger              *slog.Logger
	HandoffRefreshSkew  time.Duration
	DefaultHandoffTTL   time.Duration
	BoxScreencastURL    string
	HostName            string
	LocalHostPromptFunc func(ctx context.Context, prompt LocalHostPrompt) error
	ForbiddenSecrets    []string
}

// TakeoverController manages fenced human takeover leases, gates pointer and
// keyboard input forwarding behind an active takeover lease, deduplicates
// dropped-input logs when no takeover is active, and negotiates CR-007
// ports.LiveViewHandoff handoffs across all three modes.
type TakeoverController struct {
	cfg        TakeoverConfig
	leases     LeaseController
	dispatcher InputDispatcher
	clock      ports.Clock
	tracer     trace.Tracer
	logger     *slog.Logger

	mu                 sync.Mutex
	dropLogged         map[string]struct{}
	dropOverflowLogged bool
	boxScreenFence     uint64
	hasBoxScreenLease  bool
}

// NewTakeoverController constructs a TakeoverController.
func NewTakeoverController(cfg TakeoverConfig) (*TakeoverController, error) {
	cfg.AccountID = strings.TrimSpace(cfg.AccountID)
	cfg.BotID = strings.TrimSpace(cfg.BotID)
	cfg.RunID = strings.TrimSpace(cfg.RunID)
	cfg.ComputerID = strings.TrimSpace(cfg.ComputerID)
	cfg.BoxSessionID = strings.TrimSpace(cfg.BoxSessionID)
	cfg.BoxScreencastURL = strings.TrimSpace(cfg.BoxScreencastURL)
	cfg.HostName = strings.TrimSpace(cfg.HostName)

	if cfg.ComputerID == "" {
		return nil, fmt.Errorf("%w: computer_id is required", ports.ErrInvalidInput)
	}
	if cfg.BotID == "" {
		return nil, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	if cfg.HandoffRefreshSkew <= 0 {
		cfg.HandoffRefreshSkew = DefaultHandoffRefreshSkew
	}
	if cfg.DefaultHandoffTTL <= 0 {
		cfg.DefaultHandoffTTL = DefaultHandoffTTL
	}

	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}
	leases := cfg.Leases
	if leases == nil {
		leases = NewLifecycleLeaseAdapter(lifecycle.NewLeaseManager(lifecycle.LeaseConfig{
			Clock: clock,
		}))
	}
	tracer := cfg.Tracer
	if tracer == nil {
		tracer = otel.Tracer(tracerScopeName)
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			defaultServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	return &TakeoverController{
		cfg:        cfg,
		leases:     leases,
		dispatcher: cfg.Dispatcher,
		clock:      clock,
		tracer:     tracer,
		logger:     logger,
		dropLogged: make(map[string]struct{}),
	}, nil
}

// NewTakeoverControllerFromSession constructs a TakeoverController wired to a
// BRW-SESSION browser session via CDPInputDispatcher.
func NewTakeoverControllerFromSession(sess *session.Session, cfg TakeoverConfig) (*TakeoverController, error) {
	if sess == nil {
		return nil, fmt.Errorf("%w: session is required", ports.ErrInvalidInput)
	}
	if cfg.Dispatcher == nil {
		disp, err := NewCDPInputDispatcher(sess)
		if err != nil {
			return nil, err
		}
		cfg.Dispatcher = disp
	}
	if cfg.AccountID == "" {
		cfg.AccountID = sess.AccountID()
	}
	if cfg.BotID == "" {
		cfg.BotID = sess.BotID()
	}
	if cfg.RunID == "" {
		cfg.RunID = sess.RunID()
	}
	if cfg.ComputerID == "" {
		cfg.ComputerID = sess.ComputerID()
	}
	return NewTakeoverController(cfg)
}

// Takeover acquires the fenced human control lease, preempting autonomous bot
// control, and resets the dropped-input deduplication latch.
func (c *TakeoverController) Takeover(ctx context.Context, holderID string) (ports.ScreenLease, error) {
	acct, err := c.requireTenant(ctx)
	if err != nil {
		return ports.ScreenLease{}, err
	}
	holderID = strings.TrimSpace(holderID)
	if holderID == "" {
		return ports.ScreenLease{}, fmt.Errorf("%w: holder_id is required", ports.ErrInvalidInput)
	}

	ctx, span := c.tracer.Start(ctx, "live.takeover.acquire")
	defer span.End()

	lease, err := c.leases.Takeover(ctx, c.cfg.ComputerID, c.cfg.BotID, holderID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return ports.ScreenLease{}, err
	}

	if c.cfg.BoxScreen != nil && c.cfg.BoxSessionID != "" {
		boxLease, berr := c.cfg.BoxScreen.AcquireLease(ctx, ports.ScreenLeaseRequest{
			BotID:  c.cfg.BotID,
			Holder: holderID,
			Kind:   string(lifecycle.LeaseKindTakeover),
		})
		if berr != nil {
			_ = c.leases.HandBack(ctx, c.cfg.ComputerID, c.cfg.BotID, holderID, lease.Fence)
			span.RecordError(berr)
			span.SetStatus(codes.Error, berr.Error())
			return ports.ScreenLease{}, sanitizeErr(berr)
		}
		c.mu.Lock()
		c.boxScreenFence = boxLease.Fence
		c.hasBoxScreenLease = true
		c.mu.Unlock()
	}

	c.resetDropLogLatch()

	c.logger.InfoContext(ctx, LogEvent,
		"account_id", acct,
		"bot_id", c.cfg.BotID,
		"run_id", c.cfg.RunID,
		"outcome", "takeover_acquired",
		"fence", lease.Fence,
	)
	return lease, nil
}

// Renew extends an active takeover lease held by holderID at fence.
func (c *TakeoverController) Renew(ctx context.Context, holderID string, fence uint64) (ports.ScreenLease, error) {
	acct, err := c.requireTenant(ctx)
	if err != nil {
		return ports.ScreenLease{}, err
	}
	holderID = strings.TrimSpace(holderID)
	if holderID == "" {
		return ports.ScreenLease{}, fmt.Errorf("%w: holder_id is required", ports.ErrInvalidInput)
	}

	ctx, span := c.tracer.Start(ctx, "live.takeover.renew")
	defer span.End()

	lease, err := c.leases.Renew(ctx, c.cfg.ComputerID, c.cfg.BotID, holderID, fence)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return ports.ScreenLease{}, err
	}

	c.logger.InfoContext(ctx, LogEvent,
		"account_id", acct,
		"bot_id", c.cfg.BotID,
		"run_id", c.cfg.RunID,
		"outcome", "takeover_renewed",
		"fence", lease.Fence,
	)
	return lease, nil
}

// HandBack releases the human takeover lease so autonomous bot operation may
// resume, and resets the dropped-input deduplication latch.
func (c *TakeoverController) HandBack(ctx context.Context, holderID string, fence uint64) error {
	acct, err := c.requireTenant(ctx)
	if err != nil {
		return err
	}
	holderID = strings.TrimSpace(holderID)
	if holderID == "" {
		return fmt.Errorf("%w: holder_id is required", ports.ErrInvalidInput)
	}

	ctx, span := c.tracer.Start(ctx, "live.takeover.handback")
	defer span.End()

	if err := c.leases.HandBack(ctx, c.cfg.ComputerID, c.cfg.BotID, holderID, fence); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return err
	}

	var boxFence uint64
	var releaseBox bool
	c.mu.Lock()
	if c.hasBoxScreenLease {
		boxFence = c.boxScreenFence
		c.hasBoxScreenLease = false
		c.boxScreenFence = 0
		releaseBox = true
	}
	c.mu.Unlock()

	if releaseBox && c.cfg.BoxScreen != nil && c.cfg.BoxSessionID != "" {
		if berr := c.cfg.BoxScreen.ReleaseLease(ctx, ports.ScreenReleaseLeaseRequest{
			BotID: c.cfg.BotID,
			Fence: boxFence,
		}); berr != nil &&
			!errors.Is(berr, ports.ErrNotFound) && !errors.Is(berr, ports.ErrBoxLeaseLost) {
			span.RecordError(berr)
		}
	}

	c.resetDropLogLatch()

	c.logger.InfoContext(ctx, LogEvent,
		"account_id", acct,
		"bot_id", c.cfg.BotID,
		"run_id", c.cfg.RunID,
		"outcome", "takeover_handed_back",
		"fence", fence,
	)
	return nil
}

// ActiveLease returns the active takeover lease, if any.
func (c *TakeoverController) ActiveLease(ctx context.Context) (ports.ScreenLease, bool, error) {
	if _, err := c.requireTenant(ctx); err != nil {
		return ports.ScreenLease{}, false, err
	}
	return c.leases.Current(ctx, c.cfg.ComputerID, c.cfg.BotID)
}

// SendInput forwards a pointer or keyboard event only when the caller holds the
// active takeover lease. When no takeover is active (or the lease does not
// match), input is dropped and logged once per viewer/episode without logging
// typed text or keystroke payloads (BRW-LIVE AC-2).
func (c *TakeoverController) SendInput(ctx context.Context, holderID string, fence uint64, req ports.InputRequest) (*ports.InputResult, error) {
	acct, err := c.requireTenant(ctx)
	if err != nil {
		return nil, err
	}
	if err := validateInputRequest(req); err != nil {
		return nil, err
	}

	ctx, span := c.tracer.Start(ctx, "live.takeover.input",
		trace.WithAttributes(attribute.String("live.input_kind", string(req.Kind))),
	)
	defer span.End()

	holderID = strings.TrimSpace(holderID)

	_, hasTakeover, err := c.leases.Current(ctx, c.cfg.ComputerID, c.cfg.BotID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	if !hasTakeover {
		c.logDropOnce(ctx, acct, holderID, "no_takeover", req.Kind)
		span.SetStatus(codes.Error, ErrNoTakeover.Error())
		return nil, ErrNoTakeover
	}

	if holderID == "" || fence == 0 {
		c.logDropOnce(ctx, acct, holderID, "lease_not_held", req.Kind)
		span.SetStatus(codes.Error, ErrLeaseNotHeld.Error())
		return nil, ErrLeaseNotHeld
	}
	if err := c.leases.Validate(ctx, c.cfg.ComputerID, c.cfg.BotID, holderID, fence); err != nil {
		outcome := "lease_not_held"
		retErr := ErrLeaseNotHeld
		if errors.Is(err, ErrNoTakeover) {
			outcome = "no_takeover"
			retErr = ErrNoTakeover
		}
		c.logDropOnce(ctx, acct, holderID, outcome, req.Kind)
		span.SetStatus(codes.Error, retErr.Error())
		return nil, retErr
	}

	if c.dispatcher == nil {
		err := fmt.Errorf("%w: input dispatcher is not configured", ports.ErrBackendUnavailable)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	if req.BotID == "" {
		req.BotID = c.cfg.BotID
	}
	if req.SessionID == "" && c.cfg.BoxSessionID != "" {
		req.SessionID = c.cfg.BoxSessionID
	}
	req.Fence = fence

	if err := c.dispatcher.Dispatch(ctx, req); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		c.logger.WarnContext(ctx, LogEvent,
			"account_id", acct,
			"bot_id", c.cfg.BotID,
			"run_id", c.cfg.RunID,
			"outcome", "input_dispatch_failed",
			"input_kind", string(req.Kind),
		)
		return nil, err
	}

	c.logger.InfoContext(ctx, LogEvent,
		"account_id", acct,
		"bot_id", c.cfg.BotID,
		"run_id", c.cfg.RunID,
		"outcome", "input_forwarded",
		"input_kind", string(req.Kind),
		"fence", fence,
	)

	return &ports.InputResult{
		Accepted: true,
		Fence:    fence,
	}, nil
}

// CreateHandoff negotiates a CR-007 ports.LiveViewHandoff across
// box_screencast, provider_live_view, and local_host_window, acquiring the
// takeover lease when requested and rolling it back if handoff negotiation fails.
func (c *TakeoverController) CreateHandoff(ctx context.Context, req HandoffRequest) (HandoffResult, error) {
	acct, err := c.requireTenant(ctx)
	if err != nil {
		return HandoffResult{}, err
	}

	ctx, span := c.tracer.Start(ctx, "live.takeover.handoff")
	defer span.End()

	kind := req.BackendKind
	remoteSessionID := strings.TrimSpace(req.RemoteSessionID)
	remoteContextID := strings.TrimSpace(req.RemoteContextID)
	if req.Session != nil {
		if kind == "" {
			kind = req.Session.BackendKind()
		}
		if remoteSessionID == "" {
			remoteSessionID = strings.TrimSpace(req.Session.RemoteSessionID())
		}
		if remoteContextID == "" {
			remoteContextID = strings.TrimSpace(req.Session.RemoteContextID())
		}
	}
	if kind == "" && req.InitialHandoff != nil {
		kind = req.InitialHandoff.BackendKind
	}
	if kind == "" {
		kind = ports.BrowserBackendBoxChromeDP
	}
	if !kind.Valid() {
		return HandoffResult{}, fmt.Errorf("%w: unknown backend kind %q", ErrUnsupportedHandoffMode, kind)
	}

	mode := req.Mode
	if mode == "" && req.InitialHandoff != nil && req.InitialHandoff.Mode.Valid() {
		mode = req.InitialHandoff.Mode
	}
	if mode == "" {
		mode = kind.DefaultHandoffMode()
	}
	if !mode.Valid() {
		return HandoffResult{}, fmt.Errorf("%w: %q", ErrUnsupportedHandoffMode, mode)
	}
	span.SetAttributes(
		attribute.String("live.handoff_mode", string(mode)),
		attribute.String("live.backend_kind", string(kind)),
	)

	var acquiredLease *ports.ScreenLease
	if !req.SkipLease && strings.TrimSpace(req.HolderID) != "" {
		lease, lerr := c.Takeover(ctx, req.HolderID)
		if lerr != nil {
			span.RecordError(lerr)
			span.SetStatus(codes.Error, lerr.Error())
			return HandoffResult{}, lerr
		}
		acquiredLease = &lease
	}

	rollbackLease := func() {
		if acquiredLease != nil {
			_ = c.HandBack(ctx, req.HolderID, acquiredLease.Fence)
		}
	}

	now := c.clock.Now().UTC()
	secrets := mergeSecrets(c.cfg.ForbiddenSecrets, req.ForbiddenSecrets)

	var (
		handoff     ports.LiveViewHandoff
		localPrompt *LocalHostPrompt
		refreshed   bool
	)

	switch mode {
	case ports.LiveViewModeBoxScreencast:
		streamURL := strings.TrimSpace(req.BoxScreencastURL)
		if streamURL == "" {
			streamURL = c.cfg.BoxScreencastURL
		}
		expiresAt := now.Add(c.cfg.DefaultHandoffTTL)
		if acquiredLease != nil && !acquiredLease.ExpiresAt.IsZero() {
			expiresAt = acquiredLease.ExpiresAt
		}
		if req.InitialHandoff != nil {
			handoff = *req.InitialHandoff
			if handoff.Mode == "" {
				handoff.Mode = ports.LiveViewModeBoxScreencast
			}
			if handoff.BackendKind == "" {
				handoff.BackendKind = kind
			}
			if handoff.URL == "" {
				handoff.URL = streamURL
			}
			if handoff.ExpiresAt.IsZero() {
				handoff.ExpiresAt = expiresAt
			}
		} else if req.Session != nil {
			h, herr := req.Session.LiveView(ctx)
			if herr != nil {
				rollbackLease()
				span.RecordError(herr)
				span.SetStatus(codes.Error, herr.Error())
				return HandoffResult{}, sanitizeErr(herr)
			}
			handoff = h
			if handoff.Mode == "" {
				handoff.Mode = ports.LiveViewModeBoxScreencast
			}
			if handoff.BackendKind == "" {
				handoff.BackendKind = kind
			}
			if handoff.URL == "" {
				handoff.URL = streamURL
			}
			if handoff.ExpiresAt.IsZero() {
				handoff.ExpiresAt = expiresAt
			}
		} else {
			handoff = ports.LiveViewHandoff{
				Mode:            ports.LiveViewModeBoxScreencast,
				URL:             streamURL,
				ExpiresAt:       expiresAt,
				BackendKind:     kind,
				RemoteSessionID: remoteSessionID,
				RemoteContextID: remoteContextID,
			}
		}
		if err := ValidateLiveViewHandoff(handoff, now, secrets...); err != nil {
			rollbackLease()
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return HandoffResult{}, err
		}

	case ports.LiveViewModeProviderLiveView:
		refreshFn := req.Refresh
		if refreshFn == nil && req.Session != nil {
			sess := req.Session
			refreshFn = func(rctx context.Context) (ports.LiveViewHandoff, error) {
				return sess.LiveView(rctx)
			}
		}

		var candidate ports.LiveViewHandoff
		hasCandidate := false
		if req.InitialHandoff != nil {
			candidate = *req.InitialHandoff
			if candidate.Mode == "" {
				candidate.Mode = ports.LiveViewModeProviderLiveView
			}
			if candidate.BackendKind == "" {
				candidate.BackendKind = kind
			}
			hasCandidate = true
			if verr := ValidateLiveViewHandoff(candidate, now, secrets...); errors.Is(verr, ErrCredentialLeak) {
				rollbackLease()
				span.RecordError(verr)
				span.SetStatus(codes.Error, verr.Error())
				return HandoffResult{}, verr
			}
		}

		if hasCandidate && candidate.Mode == ports.LiveViewModeProviderLiveView &&
			c.isHandoffFresh(candidate, now) &&
			ValidateLiveViewHandoff(candidate, now, secrets...) == nil {
			handoff = candidate
		} else {
			if refreshFn == nil {
				rollbackLease()
				if hasCandidate {
					if verr := ValidateLiveViewHandoff(candidate, now, secrets...); verr != nil {
						span.RecordError(verr)
						span.SetStatus(codes.Error, verr.Error())
						return HandoffResult{}, verr
					}
				}
				span.RecordError(ErrHandoffExpired)
				span.SetStatus(codes.Error, ErrHandoffExpired.Error())
				return HandoffResult{}, ErrHandoffExpired
			}
			fresh, rerr := refreshFn(ctx)
			if rerr != nil {
				rollbackLease()
				span.RecordError(rerr)
				span.SetStatus(codes.Error, rerr.Error())
				return HandoffResult{}, sanitizeErr(rerr)
			}
			refreshed = hasCandidate
			handoff = fresh
		}

		if handoff.Mode == "" {
			handoff.Mode = ports.LiveViewModeProviderLiveView
		}
		if handoff.BackendKind == "" {
			handoff.BackendKind = kind
		}
		if handoff.RemoteSessionID == "" {
			handoff.RemoteSessionID = remoteSessionID
		}
		if handoff.RemoteContextID == "" {
			handoff.RemoteContextID = remoteContextID
		}
		if err := ValidateLiveViewHandoff(handoff, now, secrets...); err != nil {
			rollbackLease()
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return HandoffResult{}, err
		}

	case ports.LiveViewModeLocalHostWindow:
		hostName := strings.TrimSpace(req.HostName)
		if hostName == "" {
			hostName = c.cfg.HostName
		}
		expiresAt := now.Add(c.cfg.DefaultHandoffTTL)
		if acquiredLease != nil && !acquiredLease.ExpiresAt.IsZero() {
			expiresAt = acquiredLease.ExpiresAt
		}
		if req.Session != nil {
			h, herr := req.Session.LiveView(ctx)
			if herr != nil {
				rollbackLease()
				span.RecordError(herr)
				span.SetStatus(codes.Error, herr.Error())
				return HandoffResult{}, sanitizeErr(herr)
			}
			handoff = h
			handoff.Mode = ports.LiveViewModeLocalHostWindow
			handoff.URL = ""
			if handoff.BackendKind == "" {
				handoff.BackendKind = kind
			}
			if handoff.ExpiresAt.IsZero() {
				handoff.ExpiresAt = expiresAt
			}
		} else {
			handoff = ports.LiveViewHandoff{
				Mode:            ports.LiveViewModeLocalHostWindow,
				ExpiresAt:       expiresAt,
				BackendKind:     kind,
				RemoteSessionID: remoteSessionID,
				RemoteContextID: remoteContextID,
			}
		}
		if err := ValidateLiveViewHandoff(handoff, now, secrets...); err != nil {
			rollbackLease()
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return HandoffResult{}, err
		}

		msg := "Continue in your local browser window on your paired host"
		if hostName != "" {
			msg = fmt.Sprintf("Continue in your local browser window on paired host %s", hostName)
		}
		prompt := LocalHostPrompt{
			HostName:    hostName,
			BotID:       c.cfg.BotID,
			SessionID:   handoff.RemoteSessionID,
			BackendKind: handoff.BackendKind,
			Message:     msg,
			ExpiresAt:   handoff.ExpiresAt,
		}
		if c.cfg.LocalHostPromptFunc != nil {
			if perr := c.cfg.LocalHostPromptFunc(ctx, prompt); perr != nil {
				rollbackLease()
				span.RecordError(perr)
				span.SetStatus(codes.Error, perr.Error())
				return HandoffResult{}, sanitizeErr(perr)
			}
		}
		localPrompt = &prompt

	default:
		rollbackLease()
		return HandoffResult{}, fmt.Errorf("%w: %q", ErrUnsupportedHandoffMode, mode)
	}

	c.logger.InfoContext(ctx, LogEvent,
		"account_id", acct,
		"bot_id", c.cfg.BotID,
		"run_id", c.cfg.RunID,
		"outcome", "handoff_created",
		"handoff_mode", string(handoff.Mode),
		"backend_kind", string(handoff.BackendKind),
		"url_host", safeURLHost(handoff.URL),
		"refreshed", refreshed,
	)

	return HandoffResult{
		HandoffMode: handoff.Mode,
		Handoff:     handoff,
		Lease:       acquiredLease,
		LocalPrompt: localPrompt,
		Refreshed:   refreshed,
	}, nil
}

// EnsureFreshHandoff verifies current against the clock and refresh skew,
// invoking refresh when expired or near expiry, and validating the result
// against credential-leak and expiry invariants.
func (c *TakeoverController) EnsureFreshHandoff(
	ctx context.Context,
	current ports.LiveViewHandoff,
	refresh HandoffRefreshFunc,
	extraSecrets ...string,
) (ports.LiveViewHandoff, bool, error) {
	if _, err := c.requireTenant(ctx); err != nil {
		return ports.LiveViewHandoff{}, false, err
	}
	now := c.clock.Now().UTC()
	secrets := mergeSecrets(c.cfg.ForbiddenSecrets, extraSecrets)

	initialErr := ValidateLiveViewHandoff(current, now, secrets...)
	if errors.Is(initialErr, ErrCredentialLeak) {
		return ports.LiveViewHandoff{}, false, initialErr
	}
	if initialErr == nil && c.isHandoffFresh(current, now) {
		return current, false, nil
	}
	if refresh == nil {
		if initialErr != nil {
			return ports.LiveViewHandoff{}, false, initialErr
		}
		return ports.LiveViewHandoff{}, false, ErrHandoffExpired
	}
	fresh, err := refresh(ctx)
	if err != nil {
		return ports.LiveViewHandoff{}, false, sanitizeErr(err)
	}
	if err := ValidateLiveViewHandoff(fresh, now, secrets...); err != nil {
		return ports.LiveViewHandoff{}, false, err
	}
	return fresh, true, nil
}

func (c *TakeoverController) isHandoffFresh(h ports.LiveViewHandoff, now time.Time) bool {
	if h.ExpiresAt.IsZero() {
		return false
	}
	return h.ExpiresAt.After(now.Add(c.cfg.HandoffRefreshSkew))
}

// ValidateLiveViewHandoff verifies mode validity, non-expired ExpiresAt, URL
// safety, and zero leaked credentials across all three CR-007 handoff modes.
func ValidateLiveViewHandoff(h ports.LiveViewHandoff, now time.Time, forbiddenSecrets ...string) error {
	if !h.Mode.Valid() {
		return fmt.Errorf("%w: %q", ErrUnsupportedHandoffMode, h.Mode)
	}
	if !h.BackendKind.Valid() {
		return fmt.Errorf("%w: backend kind %q", ErrUnsupportedHandoffMode, h.BackendKind)
	}

	for _, secret := range forbiddenSecrets {
		s := strings.TrimSpace(secret)
		if s == "" {
			continue
		}
		if strings.Contains(h.URL, s) ||
			strings.Contains(h.RemoteSessionID, s) ||
			strings.Contains(h.RemoteContextID, s) {
			return ErrCredentialLeak
		}
	}

	switch h.Mode {
	case ports.LiveViewModeProviderLiveView:
		if h.ExpiresAt.IsZero() || !h.ExpiresAt.After(now) {
			return ErrHandoffExpired
		}
		if strings.TrimSpace(h.URL) == "" {
			return fmt.Errorf("%w: provider_live_view requires a signed URL", ports.ErrInvalidInput)
		}
		if err := validateSafeHandoffURL(h.URL, true); err != nil {
			return err
		}

	case ports.LiveViewModeBoxScreencast:
		if !h.ExpiresAt.IsZero() && !h.ExpiresAt.After(now) {
			return ErrHandoffExpired
		}
		if strings.TrimSpace(h.URL) != "" {
			if err := validateSafeHandoffURL(h.URL, false); err != nil {
				return err
			}
		}

	case ports.LiveViewModeLocalHostWindow:
		if !h.ExpiresAt.IsZero() && !h.ExpiresAt.After(now) {
			return ErrHandoffExpired
		}
		if strings.TrimSpace(h.URL) != "" {
			return fmt.Errorf("%w: local_host_window must not return a remote URL", ports.ErrInvalidInput)
		}
	}
	return nil
}

// CloudLiveViewConfig configures CloudLiveViewFetcher for Browserbase or Kernel
// Live View endpoints (including hugo-fakes /fake/browser-mcp/{browserbase,kernel}).
type CloudLiveViewConfig struct {
	BackendKind      ports.BrowserBackendKind
	EndpointURL      string
	APIKey           string
	HTTPClient       *http.Client
	Clock            ports.Clock
	ForbiddenSecrets []string
}

// CloudLiveViewFetcher fetches and refreshes short-lived signed provider Live
// View URLs from Browserbase or Kernel without leaking API keys or headers.
type CloudLiveViewFetcher struct {
	kind             ports.BrowserBackendKind
	endpointURL      string
	apiKey           string
	client           *http.Client
	clock            ports.Clock
	forbiddenSecrets []string
}

// NewCloudLiveViewFetcher constructs a CloudLiveViewFetcher for browserbase-mcp
// or kernel-mcp.
func NewCloudLiveViewFetcher(cfg CloudLiveViewConfig) (*CloudLiveViewFetcher, error) {
	switch cfg.BackendKind {
	case ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP, ports.BrowserBackendCustomMCP:
	default:
		return nil, fmt.Errorf("%w: cloud live-view fetcher requires a tier 3 backend kind", ErrUnsupportedHandoffMode)
	}
	endpoint := strings.TrimRight(strings.TrimSpace(cfg.EndpointURL), "/")
	if endpoint == "" {
		return nil, fmt.Errorf("%w: endpoint_url is required", ports.ErrInvalidInput)
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%w: endpoint_url must be an http(s) URL", ports.ErrInvalidInput)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: DefaultCloudFetchTimeout}
	}
	clock := cfg.Clock
	if clock == nil {
		clock = ports.RealClock{}
	}

	secrets := mergeSecrets(cfg.ForbiddenSecrets, []string{cfg.APIKey})
	return &CloudLiveViewFetcher{
		kind:             cfg.BackendKind,
		endpointURL:      endpoint,
		apiKey:           strings.TrimSpace(cfg.APIKey),
		client:           client,
		clock:            clock,
		forbiddenSecrets: secrets,
	}, nil
}

// FetchLiveView requests a signed Live View URL for remoteSessionID and
// validates expiry and zero leaked credentials.
func (f *CloudLiveViewFetcher) FetchLiveView(ctx context.Context, remoteSessionID string) (ports.LiveViewHandoff, error) {
	remoteSessionID = strings.TrimSpace(remoteSessionID)
	if remoteSessionID == "" {
		return ports.LiveViewHandoff{}, fmt.Errorf("%w: remote_session_id is required", ports.ErrInvalidInput)
	}
	if ctx == nil {
		ctx = context.Background()
	}

	targetURL := f.endpointURL + "/v1/sessions/" + url.PathEscape(remoteSessionID) + "/live-view"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, nil)
	if err != nil {
		return ports.LiveViewHandoff{}, fmt.Errorf("%w: build live-view request", ports.ErrBackendUnavailable)
	}
	req.Header.Set("Accept", "application/json")
	if f.apiKey != "" {
		switch f.kind {
		case ports.BrowserBackendBrowserbaseMCP:
			req.Header.Set("X-BB-API-Key", f.apiKey)
		default:
			req.Header.Set("Authorization", "Bearer "+f.apiKey)
		}
	}

	resp, err := f.client.Do(req)
	if err != nil {
		return ports.LiveViewHandoff{}, fmt.Errorf("%w: provider live-view request failed", ports.ErrBackendUnavailable)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxCloudBodyBytes))
	if err != nil {
		return ports.LiveViewHandoff{}, fmt.Errorf("%w: read live-view response", ports.ErrBackendUnavailable)
	}
	if resp.StatusCode == http.StatusNotFound {
		return ports.LiveViewHandoff{}, ports.ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ports.LiveViewHandoff{}, fmt.Errorf("%w: provider live-view returned status %d", ports.ErrBackendUnavailable, resp.StatusCode)
	}

	var payload struct {
		SessionID         string `json:"session_id"`
		ContextID         string `json:"context_id"`
		BackendKind       string `json:"backend_kind"`
		HandoffMode       string `json:"handoff_mode"`
		LiveViewURL       string `json:"live_view_url"`
		LiveViewExpiresAt string `json:"live_view_expires_at"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ports.LiveViewHandoff{}, fmt.Errorf("%w: decode live-view response", ports.ErrBackendUnavailable)
	}

	var expiresAt time.Time
	if rawExp := strings.TrimSpace(payload.LiveViewExpiresAt); rawExp != "" {
		parsed, perr := time.Parse(time.RFC3339, rawExp)
		if perr != nil {
			return ports.LiveViewHandoff{}, ErrHandoffExpired
		}
		expiresAt = parsed.UTC()
	}

	mode := ports.LiveViewHandoffMode(strings.TrimSpace(payload.HandoffMode))
	if mode == "" {
		mode = ports.LiveViewModeProviderLiveView
	}
	kind := ports.BrowserBackendKind(strings.TrimSpace(payload.BackendKind))
	if !kind.Valid() {
		kind = f.kind
	}
	sid := strings.TrimSpace(payload.SessionID)
	if sid == "" {
		sid = remoteSessionID
	}

	handoff := ports.LiveViewHandoff{
		Mode:            mode,
		URL:             strings.TrimSpace(payload.LiveViewURL),
		ExpiresAt:       expiresAt,
		BackendKind:     kind,
		RemoteSessionID: sid,
		RemoteContextID: strings.TrimSpace(payload.ContextID),
	}
	if err := ValidateLiveViewHandoff(handoff, f.clock.Now().UTC(), f.forbiddenSecrets...); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	return handoff, nil
}

// RefreshFunc returns a HandoffRefreshFunc bound to remoteSessionID.
func (f *CloudLiveViewFetcher) RefreshFunc(remoteSessionID string) HandoffRefreshFunc {
	return func(ctx context.Context) (ports.LiveViewHandoff, error) {
		return f.FetchLiveView(ctx, remoteSessionID)
	}
}

func (c *TakeoverController) requireTenant(ctx context.Context) (string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return "", err
	}
	if c.cfg.AccountID != "" && acct != c.cfg.AccountID {
		return "", ports.ErrNotFound
	}
	return acct, nil
}

func (c *TakeoverController) resetDropLogLatch() {
	c.mu.Lock()
	clear(c.dropLogged)
	c.dropOverflowLogged = false
	c.mu.Unlock()
}

func (c *TakeoverController) logDropOnce(ctx context.Context, acct, holderID, reason string, kind ports.InputKind) {
	keyHolder := holderID
	if keyHolder == "" {
		keyHolder = "anonymous"
	}
	key := acct + "|" + keyHolder + "|" + reason

	shouldLog := false
	c.mu.Lock()
	if _, already := c.dropLogged[key]; !already {
		if len(c.dropLogged) < maxDropLogKeys {
			c.dropLogged[key] = struct{}{}
			shouldLog = true
		} else if !c.dropOverflowLogged {
			c.dropOverflowLogged = true
			shouldLog = true
		}
	}
	c.mu.Unlock()

	if !shouldLog {
		return
	}

	c.logger.WarnContext(ctx, LogEvent,
		"account_id", acct,
		"bot_id", c.cfg.BotID,
		"run_id", c.cfg.RunID,
		"outcome", "input_dropped_"+reason,
		"input_kind", string(kind),
	)
}

func validateInputRequest(req ports.InputRequest) error {
	switch req.Kind {
	case ports.InputKindMouseMove, ports.InputKindMouseDown, ports.InputKindMouseUp, ports.InputKindClick:
		if req.X < 0 || req.Y < 0 {
			return fmt.Errorf("%w: pointer coordinates must be non-negative", ports.ErrInvalidInput)
		}
		return nil
	case ports.InputKindWheel:
		if req.X < 0 || req.Y < 0 {
			return fmt.Errorf("%w: wheel coordinates must be non-negative", ports.ErrInvalidInput)
		}
		return nil
	case ports.InputKindKeyDown, ports.InputKindKeyUp:
		if req.Key == "" {
			return fmt.Errorf("%w: key is required for %s", ports.ErrInvalidInput, req.Kind)
		}
		return nil
	case ports.InputKindType:
		if req.Text == "" {
			return fmt.Errorf("%w: text is required for type input", ports.ErrInvalidInput)
		}
		return nil
	default:
		return fmt.Errorf("%w: invalid input kind %q", ports.ErrInvalidInput, req.Kind)
	}
}

func validateSafeHandoffURL(raw string, requireAbsoluteHTTP bool) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("%w: malformed handoff URL", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return ErrCredentialLeak
	}
	if requireAbsoluteHTTP {
		if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%w: handoff URL must use http(s) with a host", ports.ErrInvalidInput)
		}
	} else if u.Scheme != "" && u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss" {
		return fmt.Errorf("%w: unsupported handoff URL scheme", ports.ErrInvalidInput)
	}

	if strings.Contains(strings.ToLower(u.Path), "/devtools/browser/") {
		return ErrCredentialLeak
	}
	for param := range u.Query() {
		if _, forbidden := forbiddenQueryParams[strings.ToLower(strings.TrimSpace(param))]; forbidden {
			return ErrCredentialLeak
		}
	}
	if u.Fragment != "" {
		if fragVals, ferr := url.ParseQuery(u.Fragment); ferr == nil {
			for param := range fragVals {
				if _, forbidden := forbiddenQueryParams[strings.ToLower(strings.TrimSpace(param))]; forbidden {
					return ErrCredentialLeak
				}
			}
		}
	}
	return nil
}

func safeURLHost(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if u.Scheme != "" && u.Host != "" {
		return u.Scheme + "://" + u.Host
	}
	return u.Host
}

func mergeSecrets(a, b []string) []string {
	out := make([]string, 0, len(a)+len(b))
	for _, s := range a {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	for _, s := range b {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func mapMouseButton(button string) input.MouseButton {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "right":
		return input.MouseButtonRight
	case "middle":
		return input.MouseButtonMiddle
	case "back":
		return input.MouseButtonBack
	case "forward":
		return input.MouseButtonForward
	case "none":
		return input.MouseButtonNone
	default:
		return input.MouseButtonLeft
	}
}

func modifierBitmask(mods []string) int64 {
	var bits int64
	for _, m := range mods {
		switch strings.ToLower(strings.TrimSpace(m)) {
		case "alt", "option":
			bits |= 1
		case "ctrl", "control":
			bits |= 2
		case "meta", "cmd", "command", "super":
			bits |= 4
		case "shift":
			bits |= 8
		}
	}
	return bits
}

func buildKeyEventParams(evType input.DispatchKeyEventType, keyName string, mods int64) input.DispatchKeyEventParams {
	params := input.DispatchKeyEventParams{
		Type:      evType,
		Key:       keyName,
		Modifiers: mods,
	}

	if k := lookupNamedKey(keyName); k != nil {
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

func lookupNamedKey(name string) *kb.Key {
	var code string
	switch name {
	case "Enter", "Return":
		code = kb.Enter
	case "Tab":
		code = kb.Tab
	case "Backspace":
		code = kb.Backspace
	case "Escape", "Esc":
		code = kb.Escape
	case "Space", " ":
		return kb.Keys[' ']
	case "ArrowUp":
		code = kb.ArrowUp
	case "ArrowDown":
		code = kb.ArrowDown
	case "ArrowLeft":
		code = kb.ArrowLeft
	case "ArrowRight":
		code = kb.ArrowRight
	case "Delete":
		code = kb.Delete
	default:
		return nil
	}
	r, _ := utf8.DecodeRuneInString(code)
	return kb.Keys[r]
}
