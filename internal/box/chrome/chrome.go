// Package chrome implements the hugo-boxd per-bot Chromium/CDP service
// (BOX-CHROME). Each bot runs an isolated Chromium process with its own
// persistent user-data-dir profile and `--remote-debugging-pipe` (fd 3/fd 4).
// The Manager proxies CDP sessions over loopback WebSocket and boxproto RPCs,
// verifies liveness within 2 s before each use, and kills and restarts a hung
// browser on the same profile after 3 consecutive liveness failures — throttled
// to at most one restart per 10 minutes (failing the screen on a second hang
// inside that window).
package chrome

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultLivenessTimeout bounds every pre-use CDP liveness check (BOX-CHROME: <= 2 s).
	DefaultLivenessTimeout = 2 * time.Second

	// DefaultStartupTimeout bounds initial Chromium startup and first CDP response.
	DefaultStartupTimeout = 15 * time.Second

	// DefaultLivenessFailureThreshold is the number of consecutive liveness failures
	// required before killing and restarting a hung browser (AC-2: 3).
	DefaultLivenessFailureThreshold = 3

	// DefaultRestartThrottle is the minimum interval between restarts of the same
	// bot's Chromium process (at most once per 10 minutes).
	DefaultRestartThrottle = 10 * time.Minute

	// BoxMethodBrowserCDPCall proxies a single CDP command over hugo-boxd's yamux RPC.
	BoxMethodBrowserCDPCall = "browser.cdp.call"

	// BoxMethodBrowserCDPSubscribe streams CDP events for a bot over hugo-boxd's yamux RPC.
	BoxMethodBrowserCDPSubscribe = "browser.cdp.subscribe"

	// StreamNotifyCDPEvent is the notification method emitted by browser.cdp.subscribe.
	StreamNotifyCDPEvent = "browser.cdp.event"

	// EventTopicBrowserRestarted is the canonical AsyncAPI topic for computer.browser_restarted.
	EventTopicBrowserRestarted = string(gen.EventTypeComputerBrowserRestarted)

	chromeLogEvent     = "box.box_chrome"
	serviceNameBoxd    = "hugo-boxd"
	maxCDPMessageBytes = 64 << 20
	maxStderrBytes     = 16 << 10
	eventBufSize       = 128
	maxBotIDLength     = 128
)

var (
	// ErrLivenessFailed indicates a browser failed a pre-use CDP liveness check
	// prior to reaching the restart threshold.
	ErrLivenessFailed = errors.New("chrome: browser liveness check failed")

	// ErrRestartThrottled indicates a restart was refused because another restart
	// occurred within the 10-minute throttle window.
	ErrRestartThrottled = errors.New("chrome: browser restart throttled within 10-minute window")

	// ErrScreenFailed indicates a second hang inside the 10-minute throttle window
	// failed the bot's screen instead of restarting Chromium again.
	ErrScreenFailed = errors.New("chrome: browser screen failed after repeated hang")

	// ErrBrowserNotStarted indicates no Chromium process is running for the requested bot.
	ErrBrowserNotStarted = errors.New("chrome: browser not started for bot")

	// ErrChromeBinaryNotFound indicates no Chromium/Chrome executable could be found.
	ErrChromeBinaryNotFound = errors.New("chrome: chromium binary not found")

	// ErrManagerClosed indicates the Manager has been shut down.
	ErrManagerClosed = errors.New("chrome: manager closed")

	errProcessExited = errors.New("chrome: browser process exited")
)

// ProcessCommandFunc constructs the *exec.Cmd used to launch Chromium for a bot.
// Tests can supply a custom factory that runs a deterministic subprocess speaking
// Chromium's fd-3/fd-4 NUL-delimited `--remote-debugging-pipe` protocol.
type ProcessCommandFunc func(ctx context.Context, profileDir string, args []string) (*exec.Cmd, error)

// BrowserRestartedEvent carries structured metadata emitted alongside
// the canonical AsyncAPI `computer.browser_restarted` event.
type BrowserRestartedEvent struct {
	ComputerID   string
	BotID        string
	ProfileDir   string
	OldPID       int
	NewPID       int
	Reason       string
	RestartCount int
	At           time.Time
}

// ScreenFailedEvent carries structured metadata emitted when a second hang inside
// the 10-minute throttle window fails a bot's screen instead of restarting Chrome.
type ScreenFailedEvent struct {
	ComputerID string
	BotID      string
	ProfileDir string
	Reason     string
	At         time.Time
}

// CDPCallRequest describes a single proxied CDP command sent over browser.cdp.call.
type CDPCallRequest struct {
	BotID     string          `json:"bot_id"`
	Method    string          `json:"method"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"session_id,omitempty"`
}

// CDPCallResponse carries the raw CDP response returned by Chromium.
type CDPCallResponse struct {
	Result json.RawMessage `json:"result,omitempty"`
	Error  json.RawMessage `json:"error,omitempty"`
}

// CDPSubscribeRequest subscribes to CDP events emitted by a bot's Chromium process.
type CDPSubscribeRequest struct {
	BotID string `json:"bot_id"`
}

// CDPEventMessage wraps a single CDP event forwarded by browser.cdp.subscribe.
type CDPEventMessage struct {
	BotID     string          `json:"bot_id"`
	Method    string          `json:"method"`
	SessionID string          `json:"session_id,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
}

// Config configures a per-bot Chromium/CDP Manager inside hugo-boxd.
type Config struct {
	// HomeDir confines all persistent browser profile directories (defaults to ports.BoxHomeDir).
	HomeDir string

	// ComputerID identifies the companion computer in computer.browser_restarted events.
	ComputerID string

	// AccountID and DeviceID populate EventEnvelope fields when publishing to Bus.
	AccountID string
	DeviceID  string

	// ChromeBin overrides Chromium executable discovery (defaults to CHROME_BIN or PATH lookup).
	ChromeBin string

	// ExtraArgs appends extra CLI flags to Chromium launches.
	ExtraArgs []string

	// Display sets DISPLAY for non-headless Chromium launches (defaults to os.Getenv("DISPLAY")).
	Display string

	// EnableSandbox omits `--no-sandbox` when true. Defaults to false because unprivileged
	// companion containers run without user-namespace sandbox privileges.
	EnableSandbox bool

	// LivenessTimeout bounds each pre-use CDP liveness check. Defaults to and is capped at 2 s.
	LivenessTimeout time.Duration

	// StartupTimeout bounds initial Chromium launch and first CDP handshake (defaults to 15 s).
	StartupTimeout time.Duration

	// LivenessFailureThreshold sets consecutive failures before restart (defaults to 3).
	LivenessFailureThreshold int

	// RestartThrottle sets the minimum interval between restarts per bot (defaults to 10 m).
	RestartThrottle time.Duration

	// Clock overrides time.Now (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Bus optionally publishes canonical gen.ComputerBrowserRestartedEvent envelopes.
	Bus ports.Bus

	// EventTopic overrides the Bus publish topic (defaults to "computer.browser_restarted").
	EventTopic string

	// OnBrowserRestarted is optionally invoked whenever a bot's browser restarts.
	OnBrowserRestarted func(ctx context.Context, ev BrowserRestartedEvent)

	// OnScreenFailed is optionally invoked when a second hang inside the throttle window
	// fails the bot's screen instead of restarting Chromium.
	OnScreenFailed func(ctx context.Context, ev ScreenFailedEvent)

	// CommandFactory optionally overrides *exec.Cmd creation (used in deterministic tests).
	CommandFactory ProcessCommandFunc

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger
}

// Manager supervises per-bot Chromium instances over `--remote-debugging-pipe`
// and proxies CDP sessions for hugo-boxd.
type Manager struct {
	homeDir         string
	computerID      string
	accountID       string
	deviceID        string
	chromeBin       string
	extraArgs       []string
	display         string
	enableSandbox   bool
	livenessTimeout time.Duration
	startupTimeout  time.Duration
	failThreshold   int
	restartThrottle time.Duration
	clock           ports.Clock
	bus             ports.Bus
	eventTopic      string
	onRestarted     func(ctx context.Context, ev BrowserRestartedEvent)
	onScreenFailed  func(ctx context.Context, ev ScreenFailedEvent)
	commandFactory  ProcessCommandFunc
	logger          *slog.Logger
	tracer          trace.Tracer

	eventSeq atomic.Int64

	// Lock ordering invariant: botEntry.opMu -> Manager.mu -> botEntry.stateMu.
	mu            sync.Mutex
	closed        bool
	bots          map[string]*botEntry
	profileOwners map[string]string
	routes        map[string]*botEntry

	proxyMu       sync.Mutex
	proxyListener net.Listener
	proxyServer   *http.Server
	proxyBaseWS   string
}

var _ ports.BoxBrowser = (*Manager)(nil)

type botEntry struct {
	botID string

	opMu sync.Mutex

	stateMu             sync.RWMutex
	proc                *chromeProc
	profileDir          string
	headless            bool
	proxyToken          string
	cdpEndpoint         string
	alive               bool
	screenFailed        bool
	screenFailReason    string
	startedAt           time.Time
	restartCount        int
	lastRestartAt       time.Time
	consecutiveFailures int
}

// NewManager constructs a per-bot Chromium/CDP Manager.
func NewManager(cfg Config) (*Manager, error) {
	homeDir := strings.TrimSpace(cfg.HomeDir)
	if homeDir == "" {
		homeDir = ports.BoxHomeDir
	}
	absHome, err := filepath.Abs(homeDir)
	if err != nil {
		return nil, fmt.Errorf("chrome: resolve home dir: %w", err)
	}
	if realHome, err := evalSymlinksWithMissingTail(absHome); err == nil {
		absHome = realHome
	}

	computerID := strings.TrimSpace(cfg.ComputerID)
	if computerID == "" {
		computerID = "local"
	}

	livenessTimeout := cfg.LivenessTimeout
	if livenessTimeout <= 0 || livenessTimeout > DefaultLivenessTimeout {
		livenessTimeout = DefaultLivenessTimeout
	}

	startupTimeout := cfg.StartupTimeout
	if startupTimeout <= 0 {
		startupTimeout = DefaultStartupTimeout
	}

	failThreshold := cfg.LivenessFailureThreshold
	if failThreshold <= 0 {
		failThreshold = DefaultLivenessFailureThreshold
	}

	restartThrottle := cfg.RestartThrottle
	if restartThrottle <= 0 {
		restartThrottle = DefaultRestartThrottle
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	eventTopic := strings.TrimSpace(cfg.EventTopic)
	if eventTopic == "" {
		eventTopic = EventTopicBrowserRestarted
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			serviceNameBoxd,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	display := strings.TrimSpace(cfg.Display)
	if display == "" {
		display = strings.TrimSpace(os.Getenv("DISPLAY"))
	}

	return &Manager{
		homeDir:         absHome,
		computerID:      computerID,
		accountID:       strings.TrimSpace(cfg.AccountID),
		deviceID:        strings.TrimSpace(cfg.DeviceID),
		chromeBin:       strings.TrimSpace(cfg.ChromeBin),
		extraArgs:       append([]string(nil), cfg.ExtraArgs...),
		display:         display,
		enableSandbox:   cfg.EnableSandbox,
		livenessTimeout: livenessTimeout,
		startupTimeout:  startupTimeout,
		failThreshold:   failThreshold,
		restartThrottle: restartThrottle,
		clock:           clk,
		bus:             cfg.Bus,
		eventTopic:      eventTopic,
		onRestarted:     cfg.OnBrowserRestarted,
		onScreenFailed:  cfg.OnScreenFailed,
		commandFactory:  cfg.CommandFactory,
		logger:          logger,
		tracer:          otel.Tracer("hugo.box.chrome"),
		bots:            make(map[string]*botEntry),
		profileOwners:   make(map[string]string),
		routes:          make(map[string]*botEntry),
	}, nil
}

// ResolveChromeBinary locates a Chromium/Chrome executable from override,
// CHROME_BIN, or PATH (preferring chromium and google-chrome-stable over wrapper scripts).
func ResolveChromeBinary(override string) (string, error) {
	if candidate := strings.TrimSpace(override); candidate != "" {
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
		return "", fmt.Errorf("%w: %q", ErrChromeBinaryNotFound, candidate)
	}
	if envBin := strings.TrimSpace(os.Getenv("CHROME_BIN")); envBin != "" {
		if path, err := exec.LookPath(envBin); err == nil {
			return path, nil
		}
	}
	for _, name := range []string{
		"chromium",
		"chromium-browser",
		"google-chrome-stable",
		"google-chrome",
	} {
		if path, err := exec.LookPath(name); err == nil {
			return path, nil
		}
	}
	return "", ErrChromeBinaryNotFound
}

// WireServer constructs a lazy default Manager from environment configuration
// and registers all browser RPC handlers and the Chrome health provider onto srv.
// Used by cmd/hugo-boxd/wire.go.
func WireServer(srv *boxproto.Server) error {
	if srv == nil {
		return fmt.Errorf("chrome: server is nil: %w", ports.ErrInvalidInput)
	}
	homeDir := strings.TrimSpace(os.Getenv("HUGO_BOX_HOME"))
	if homeDir == "" {
		homeDir = strings.TrimSpace(os.Getenv("HOME"))
	}
	if homeDir == "" {
		homeDir = ports.BoxHomeDir
	}
	mgr, err := NewManager(Config{
		HomeDir:    homeDir,
		ComputerID: strings.TrimSpace(os.Getenv("HUGO_COMPUTER_ID")),
		AccountID:  strings.TrimSpace(os.Getenv("HUGO_ACCOUNT_ID")),
		DeviceID:   strings.TrimSpace(os.Getenv("HUGO_DEVICE_ID")),
		ChromeBin:  strings.TrimSpace(os.Getenv("CHROME_BIN")),
	})
	if err != nil {
		return err
	}
	mgr.Register(srv)
	return nil
}

// Register wires browser.ensure, browser.restart, browser.status,
// browser.cdp.call, browser.cdp.subscribe, and the Chrome health provider onto srv.
func (m *Manager) Register(srv *boxproto.Server) {
	if srv == nil {
		return
	}
	srv.RegisterUnary(ports.BoxMethodBrowserEnsure, m.handleEnsureRPC)
	srv.RegisterUnary(ports.BoxMethodBrowserRestart, m.handleRestartRPC)
	srv.RegisterUnary(ports.BoxMethodBrowserStatus, m.handleStatusRPC)
	srv.RegisterUnary(BoxMethodBrowserCDPCall, m.handleCDPCallRPC)
	srv.RegisterStream(BoxMethodBrowserCDPSubscribe, m.handleCDPSubscribeRPC)
	srv.SetChromeHealthProvider(m.HealthSnapshot)
}

// Ensure starts Chromium for req.BotID on its persistent profile directory (or verifies
// liveness within 2 s on an existing instance, restarting on the same profile after 3
// consecutive liveness failures subject to the 10-minute throttle).
func (m *Manager) Ensure(ctx context.Context, req ports.BrowserEnsureRequest) (*ports.BrowserSessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	botID, err := validateBotID(req.BotID)
	if err != nil {
		return nil, err
	}

	ctx, span := m.tracer.Start(ctx, "box.chrome.ensure",
		trace.WithAttributes(attribute.String("bot_id", botID)),
	)
	defer span.End()

	entry, err := m.getOrCreateEntry(botID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	entry.opMu.Lock()
	defer entry.opMu.Unlock()

	if m.isClosed() {
		return nil, ErrManagerClosed
	}

	profileDir, err := m.resolveAndClaimProfileLocked(entry, req.ProfileDir)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}

	headless := req.Headless || m.display == ""

	entry.stateMu.RLock()
	existing := entry.proc
	screenFailed := entry.screenFailed
	lastRestartAt := entry.lastRestartAt
	entry.stateMu.RUnlock()

	if screenFailed {
		now := m.clock.Now().UTC()
		if !lastRestartAt.IsZero() && now.Sub(lastRestartAt) < m.restartThrottle {
			err := fmt.Errorf("%w: %w", ErrScreenFailed, ErrRestartThrottled)
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
			return nil, err
		}
		// Throttle window has elapsed; allow fresh recovery launch below.
		entry.stateMu.Lock()
		entry.screenFailed = false
		entry.screenFailReason = ""
		entry.consecutiveFailures = 0
		entry.stateMu.Unlock()
	}

	if existing != nil {
		info, livenessErr := m.probeOrRecoverLocked(ctx, entry, existing, headless)
		if livenessErr != nil {
			span.RecordError(livenessErr)
			span.SetStatus(codes.Error, livenessErr.Error())
			return nil, livenessErr
		}
		return info, nil
	}

	info, err := m.launchLocked(ctx, entry, profileDir, headless, false, "")
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	return info, nil
}

// CheckLiveness performs a bounded (<= 2 s) CDP liveness probe against a bot's
// running Chromium process. Three consecutive failures trigger a kill and restart
// on the same persistent profile (emitting `computer.browser_restarted`), unless a
// restart already occurred inside the 10-minute throttle window — in which case
// the bot's screen fails with ErrScreenFailed.
func (m *Manager) CheckLiveness(ctx context.Context, botID string) (*ports.BrowserSessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	validID, err := validateBotID(botID)
	if err != nil {
		return nil, err
	}
	entry := m.lookupEntry(validID)
	if entry == nil {
		return nil, ErrBrowserNotStarted
	}

	entry.opMu.Lock()
	defer entry.opMu.Unlock()

	if m.isClosed() {
		return nil, ErrManagerClosed
	}

	entry.stateMu.RLock()
	proc := entry.proc
	headless := entry.headless
	screenFailed := entry.screenFailed
	lastRestartAt := entry.lastRestartAt
	entry.stateMu.RUnlock()

	if screenFailed {
		now := m.clock.Now().UTC()
		if !lastRestartAt.IsZero() && now.Sub(lastRestartAt) < m.restartThrottle {
			return nil, fmt.Errorf("%w: %w", ErrScreenFailed, ErrRestartThrottled)
		}
		return nil, ErrScreenFailed
	}
	if proc == nil {
		return nil, ErrBrowserNotStarted
	}

	return m.probeOrRecoverLocked(ctx, entry, proc, headless)
}

// Restart kills and restarts a bot's Chromium process on its persistent profile
// directory, emitting `computer.browser_restarted` when restarted. If the bot's
// browser was already restarted within the last 10 minutes, Restart returns
// Throttled: true without launching a new process.
func (m *Manager) Restart(ctx context.Context, req ports.BrowserRestartRequest) (*ports.BrowserRestartResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	botID, err := validateBotID(req.BotID)
	if err != nil {
		return nil, err
	}

	ctx, span := m.tracer.Start(ctx, "box.chrome.restart",
		trace.WithAttributes(attribute.String("bot_id", botID)),
	)
	defer span.End()

	entry, err := m.getOrCreateEntry(botID)
	if err != nil {
		return nil, err
	}

	entry.opMu.Lock()
	defer entry.opMu.Unlock()

	if m.isClosed() {
		return nil, ErrManagerClosed
	}

	profileDir, err := m.resolveAndClaimProfileLocked(entry, "")
	if err != nil {
		return nil, err
	}

	now := m.clock.Now().UTC()
	entry.stateMu.RLock()
	lastRestart := entry.lastRestartAt
	headless := entry.headless
	proc := entry.proc
	entry.stateMu.RUnlock()
	if proc == nil && m.display == "" {
		headless = true
	}

	if !lastRestart.IsZero() && now.Sub(lastRestart) < m.restartThrottle {
		m.logOutcome(ctx, botID, "restart_throttled", procPID(proc))
		info := entry.snapshotInfo()
		return &ports.BrowserRestartResult{
			Session:   info,
			Restarted: false,
			Throttled: true,
		}, nil
	}

	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "user_requested"
	}

	info, err := m.launchLocked(ctx, entry, profileDir, headless, true, reason)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return nil, err
	}
	return &ports.BrowserRestartResult{
		Session:   *info,
		Restarted: true,
		Throttled: false,
	}, nil
}

// Status reports Chromium liveness for req.BotID without starting or restarting a process.
func (m *Manager) Status(ctx context.Context, req ports.BrowserStatusRequest) (*ports.BrowserSessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	botID, err := validateBotID(req.BotID)
	if err != nil {
		return nil, err
	}
	entry := m.lookupEntry(botID)
	if entry == nil {
		return &ports.BrowserSessionInfo{
			BotID: botID,
			Alive: false,
		}, nil
	}

	entry.stateMu.RLock()
	proc := entry.proc
	info := entry.snapshotInfoLocked()
	entry.stateMu.RUnlock()

	if proc == nil || proc.isExited() {
		info.Alive = false
		return &info, nil
	}

	probeCtx, cancel := context.WithTimeout(ctx, m.livenessTimeout)
	defer cancel()
	if err := proc.probeLiveness(probeCtx); err != nil {
		info.Alive = false
		return &info, nil
	}
	info.Alive = true
	return &info, nil
}

// ScreenFailed reports whether a bot's screen is currently failed due to a repeated
// hang inside the 10-minute restart throttle window.
func (m *Manager) ScreenFailed(botID string) (bool, string) {
	validID, err := validateBotID(botID)
	if err != nil {
		return false, ""
	}
	entry := m.lookupEntry(validID)
	if entry == nil {
		return false, ""
	}
	entry.stateMu.RLock()
	defer entry.stateMu.RUnlock()
	return entry.screenFailed, entry.screenFailReason
}

// HealthSnapshot returns aggregate and per-bot Chromium liveness for boxproto health.get.
func (m *Manager) HealthSnapshot(ctx context.Context) (bool, map[string]bool) {
	entries := m.snapshotEntries()
	byBot := make(map[string]bool, len(entries))
	anyAlive := false
	for _, entry := range entries {
		entry.stateMu.RLock()
		proc := entry.proc
		screenFailed := entry.screenFailed
		entry.stateMu.RUnlock()

		alive := false
		if proc != nil && !screenFailed && !proc.isExited() {
			probeCtx, cancel := context.WithTimeout(ctx, m.livenessTimeout)
			if err := proc.probeLiveness(probeCtx); err == nil {
				alive = true
			}
			cancel()
		}
		byBot[entry.botID] = alive
		if alive {
			anyAlive = true
		}
	}
	return anyAlive, byBot
}

// CallCDP verifies liveness within 2 s before use and proxies a single CDP command
// to the bot's Chromium process over `--remote-debugging-pipe`.
func (m *Manager) CallCDP(ctx context.Context, req CDPCallRequest) (*CDPCallResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	botID, err := validateBotID(req.BotID)
	if err != nil {
		return nil, err
	}
	method := strings.TrimSpace(req.Method)
	if method == "" {
		return nil, fmt.Errorf("chrome: cdp method is required: %w", ports.ErrInvalidInput)
	}

	if _, err := m.CheckLiveness(ctx, botID); err != nil {
		return nil, err
	}

	entry := m.lookupEntry(botID)
	if entry == nil {
		return nil, ErrBrowserNotStarted
	}
	entry.stateMu.RLock()
	proc := entry.proc
	entry.stateMu.RUnlock()
	if proc == nil || proc.isExited() {
		return nil, ErrBrowserNotStarted
	}

	raw, err := proc.call(ctx, method, req.Params, req.SessionID)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Result json.RawMessage `json:"result,omitempty"`
		Error  json.RawMessage `json:"error,omitempty"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("chrome: decode cdp response: %w", err)
	}
	return &CDPCallResponse{
		Result: parsed.Result,
		Error:  parsed.Error,
	}, nil
}

// Close terminates every managed Chromium process group and shuts down the
// loopback CDP WebSocket proxy server.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	entries := make([]*botEntry, 0, len(m.bots))
	for _, e := range m.bots {
		entries = append(entries, e)
	}
	m.routes = make(map[string]*botEntry)
	m.mu.Unlock()

	for _, entry := range entries {
		entry.opMu.Lock()
		entry.stateMu.Lock()
		proc := entry.proc
		entry.proc = nil
		entry.alive = false
		entry.stateMu.Unlock()
		if proc != nil {
			proc.kill()
		}
		entry.opMu.Unlock()
	}

	m.proxyMu.Lock()
	srv := m.proxyServer
	ln := m.proxyListener
	m.proxyServer = nil
	m.proxyListener = nil
	m.proxyBaseWS = ""
	m.proxyMu.Unlock()

	if srv != nil {
		sdCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = srv.Shutdown(sdCtx)
		cancel()
	}
	if ln != nil {
		_ = ln.Close()
	}
	return nil
}

// probeOrRecoverLocked executes one bounded liveness check on proc (<= 2 s).
// Caller MUST hold entry.opMu.
func (m *Manager) probeOrRecoverLocked(
	ctx context.Context,
	entry *botEntry,
	proc *chromeProc,
	headless bool,
) (*ports.BrowserSessionInfo, error) {
	probeCtx, cancel := context.WithTimeout(ctx, m.livenessTimeout)
	probeErr := proc.probeLiveness(probeCtx)
	cancel()

	if probeErr != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}

	if probeErr == nil {
		entry.stateMu.Lock()
		entry.consecutiveFailures = 0
		entry.alive = true
		entry.screenFailed = false
		entry.screenFailReason = ""
		info := entry.snapshotInfoLocked()
		entry.stateMu.Unlock()
		return &info, nil
	}

	entry.stateMu.Lock()
	entry.consecutiveFailures++
	failures := entry.consecutiveFailures
	entry.alive = false
	profileDir := entry.profileDir
	lastRestartAt := entry.lastRestartAt
	entry.stateMu.Unlock()

	m.logOutcome(ctx, entry.botID, "liveness_failed", proc.pid)

	if failures < m.failThreshold {
		return nil, fmt.Errorf("%w (%d/%d): %v", ErrLivenessFailed, failures, m.failThreshold, probeErr)
	}

	// Threshold reached (3 consecutive liveness failures): enforce 10-minute throttle.
	now := m.clock.Now().UTC()
	if !lastRestartAt.IsZero() && now.Sub(lastRestartAt) < m.restartThrottle {
		const failReason = "browser_restart_throttled"
		entry.stateMu.Lock()
		oldToken := entry.proxyToken
		entry.proc = nil
		entry.alive = false
		entry.screenFailed = true
		entry.screenFailReason = failReason
		entry.stateMu.Unlock()

		m.unregisterRoute(oldToken)
		proc.kill()

		m.logOutcome(ctx, entry.botID, "screen_failed", proc.pid)
		if m.onScreenFailed != nil {
			m.onScreenFailed(ctx, ScreenFailedEvent{
				ComputerID: m.computerID,
				BotID:      entry.botID,
				ProfileDir: profileDir,
				Reason:     failReason,
				At:         now,
			})
		}
		return nil, fmt.Errorf("%w: %w", ErrScreenFailed, ErrRestartThrottled)
	}

	return m.launchLocked(ctx, entry, profileDir, headless, true, "liveness_failed")
}

// launchLocked starts (or kills and restarts) Chromium on profileDir for entry.
// Caller MUST hold entry.opMu.
func (m *Manager) launchLocked(
	ctx context.Context,
	entry *botEntry,
	profileDir string,
	headless bool,
	isRestart bool,
	restartReason string,
) (*ports.BrowserSessionInfo, error) {
	if err := ensureProfileDir(profileDir); err != nil {
		return nil, err
	}

	proxyBaseWS, err := m.ensureProxyServer()
	if err != nil {
		return nil, err
	}

	entry.stateMu.Lock()
	oldProc := entry.proc
	oldToken := entry.proxyToken
	oldPID := procPID(oldProc)
	entry.proc = nil
	entry.alive = false
	entry.stateMu.Unlock()

	if oldToken != "" {
		m.unregisterRoute(oldToken)
	}
	if oldProc != nil {
		oldProc.kill()
	}
	// Clean Chromium singleton locks only after oldProc has exited and been reaped,
	// preserving all persistent profile state (cookies, storage, history, logins).
	cleanSingletonLocks(profileDir)

	proc, err := m.startChromeProcess(ctx, profileDir, headless)
	if err != nil {
		return nil, err
	}

	// Verify initial CDP readiness over --remote-debugging-pipe before exposing the session.
	initTimeout := m.startupTimeout
	if initTimeout <= 0 {
		initTimeout = DefaultStartupTimeout
	}
	initCtx, cancel := context.WithTimeout(ctx, initTimeout)
	initErr := proc.probeLiveness(initCtx)
	cancel()
	if initErr != nil {
		stderrTail := telemetry.ScrubString(proc.stderrSummary(), false)
		proc.kill()
		if stderrTail != "" {
			return nil, fmt.Errorf("chrome: initial CDP handshake failed: %w (stderr: %s)", initErr, stderrTail)
		}
		return nil, fmt.Errorf("chrome: initial CDP handshake failed: %w", initErr)
	}

	token, err := randomHexToken(16)
	if err != nil {
		proc.kill()
		return nil, fmt.Errorf("chrome: generate proxy token: %w", err)
	}
	cdpEndpoint := proxyBaseWS + "/devtools/browser/" + token
	now := m.clock.Now().UTC()

	entry.stateMu.Lock()
	entry.proc = proc
	entry.profileDir = profileDir
	entry.headless = headless
	entry.proxyToken = token
	entry.cdpEndpoint = cdpEndpoint
	entry.alive = true
	entry.screenFailed = false
	entry.screenFailReason = ""
	entry.startedAt = now
	entry.consecutiveFailures = 0
	if isRestart {
		entry.restartCount++
		entry.lastRestartAt = now
	}
	restartCount := entry.restartCount
	info := entry.snapshotInfoLocked()
	entry.stateMu.Unlock()

	m.registerRoute(token, entry)

	if isRestart {
		m.logOutcome(ctx, entry.botID, "restarted", proc.pid)
		m.emitBrowserRestarted(ctx, BrowserRestartedEvent{
			ComputerID:   m.computerID,
			BotID:        entry.botID,
			ProfileDir:   profileDir,
			OldPID:       oldPID,
			NewPID:       proc.pid,
			Reason:       restartReason,
			RestartCount: restartCount,
			At:           now,
		})
	} else {
		m.logOutcome(ctx, entry.botID, "started", proc.pid)
	}

	return &info, nil
}

func (m *Manager) emitBrowserRestarted(ctx context.Context, ev BrowserRestartedEvent) {
	if m.bus != nil {
		rc := int32(ev.RestartCount)
		payload, err := gen.EncodeEventEnvelope(
			gen.EventEnvelope{
				Type:      string(gen.EventTypeComputerBrowserRestarted),
				AccountID: m.accountID,
				DeviceID:  m.deviceID,
				Seq:       m.eventSeq.Add(1),
				At:        ev.At,
				BotID:     ev.BotID,
			},
			&gen.ComputerBrowserRestartedEvent{
				ComputerID:   ev.ComputerID,
				State:        string(ports.StateRunning),
				Reason:       ev.Reason,
				RestartCount: &rc,
			},
		)
		if err == nil {
			_ = m.bus.Publish(ctx, m.eventTopic, payload)
		}
	}
	if m.onRestarted != nil {
		m.onRestarted(ctx, ev)
	}
}

func (m *Manager) logOutcome(ctx context.Context, botID, outcome string, pid int) {
	m.logger.InfoContext(ctx, chromeLogEvent,
		slog.String("account_id", m.accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.Int("pid", pid),
	)
}

func (m *Manager) startChromeProcess(ctx context.Context, profileDir string, headless bool) (*chromeProc, error) {
	args := []string{
		"--remote-debugging-pipe",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-sync",
		"--disable-translate",
		"--metrics-recording-only",
		"--safebrowsing-disable-auto-update",
		"--password-store=basic",
		"--use-mock-keychain",
		"--disable-dev-shm-usage",
	}
	if headless {
		args = append(args, "--headless=new", "--disable-gpu")
	}
	if !m.enableSandbox {
		args = append(args, "--no-sandbox")
	}
	if len(m.extraArgs) > 0 {
		args = append(args, m.extraArgs...)
	}
	args = append(args, "about:blank")

	var cmd *exec.Cmd
	var err error
	if m.commandFactory != nil {
		cmd, err = m.commandFactory(ctx, profileDir, args)
		if err != nil {
			return nil, fmt.Errorf("chrome: build command: %w", err)
		}
		if cmd == nil {
			return nil, fmt.Errorf("chrome: command factory returned nil cmd")
		}
	} else {
		bin, binErr := ResolveChromeBinary(m.chromeBin)
		if binErr != nil {
			return nil, binErr
		}
		cmd = exec.Command(bin, args...)
	}

	// Wire --remote-debugging-pipe:
	//   fd 3 (ExtraFiles[0]) = Chromium reads CDP commands written by parent
	//   fd 4 (ExtraFiles[1]) = Chromium writes CDP responses/events read by parent
	chromeRead, parentWrite, err := os.Pipe()
	if err != nil {
		return nil, fmt.Errorf("chrome: create cdp read pipe: %w", err)
	}
	parentRead, chromeWrite, err := os.Pipe()
	if err != nil {
		_ = chromeRead.Close()
		_ = parentWrite.Close()
		return nil, fmt.Errorf("chrome: create cdp write pipe: %w", err)
	}

	stderrBuf := newCappedBuffer(maxStderrBytes)
	cmd.Stdin = nil
	cmd.Stdout = io.Discard
	cmd.Stderr = stderrBuf
	cmd.ExtraFiles = []*os.File{chromeRead, chromeWrite}
	setProcessGroup(cmd)

	if !headless && m.display != "" {
		env := cmd.Env
		if len(env) == 0 {
			env = os.Environ()
		}
		cmd.Env = setEnvVar(env, "DISPLAY", m.display)
	}

	if err := cmd.Start(); err != nil {
		_ = chromeRead.Close()
		_ = parentWrite.Close()
		_ = parentRead.Close()
		_ = chromeWrite.Close()
		return nil, fmt.Errorf("chrome: start process: %w", err)
	}

	// Close child ends immediately in parent so EOF is observed cleanly on process exit.
	_ = chromeRead.Close()
	_ = chromeWrite.Close()

	p := &chromeProc{
		cmd:         cmd,
		pid:         cmd.Process.Pid,
		profileDir:  profileDir,
		parentWrite: parentWrite,
		parentRead:  parentRead,
		stderr:      stderrBuf,
		pending:     make(map[int64]*cdpPending),
		subscribers: make(map[uint64]*cdpSubscriber),
		exitedCh:    make(chan struct{}),
		readerDone:  make(chan struct{}),
	}

	go p.readLoop()
	go p.waitLoop()
	return p, nil
}

// ensureProxyServer lazily binds the loopback-only CDP WebSocket proxy server.
func (m *Manager) ensureProxyServer() (string, error) {
	m.proxyMu.Lock()
	defer m.proxyMu.Unlock()

	if m.proxyBaseWS != "" {
		return m.proxyBaseWS, nil
	}
	if m.isClosed() {
		return "", ErrManagerClosed
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("chrome: bind loopback cdp proxy: %w", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/devtools/browser/", m.handleCDPWebSocket)

	srv := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	m.proxyListener = ln
	m.proxyServer = srv
	m.proxyBaseWS = "ws://" + ln.Addr().String()

	go func() {
		_ = srv.Serve(ln)
	}()

	return m.proxyBaseWS, nil
}

func (m *Manager) handleCDPWebSocket(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimPrefix(r.URL.Path, "/devtools/browser/")
	if token == "" || strings.Contains(token, "/") {
		http.NotFound(w, r)
		return
	}
	entry := m.lookupRoute(token)
	if entry == nil {
		http.NotFound(w, r)
		return
	}

	// Pre-use liveness check (<= 2 s) before accepting a new CDP proxy session.
	if _, err := m.CheckLiveness(r.Context(), entry.botID); err != nil {
		http.Error(w, "browser unavailable", http.StatusServiceUnavailable)
		return
	}

	entry.stateMu.RLock()
	proc := entry.proc
	entry.stateMu.RUnlock()
	if proc == nil || proc.isExited() {
		http.Error(w, "browser unavailable", http.StatusServiceUnavailable)
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		InsecureSkipVerify: true,
	})
	if err != nil {
		return
	}
	ws.SetReadLimit(maxCDPMessageBytes)
	defer func() {
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}()

	subID, subCh, unsub := proc.subscribe()
	defer unsub()

	connCtx, cancel := context.WithCancel(r.Context())
	defer cancel()

	var writeMu sync.Mutex
	writeWS := func(ctx context.Context, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		return ws.Write(ctx, websocket.MessageText, payload)
	}

	// Forward CDP events from Chromium -> WebSocket client.
	evDone := make(chan struct{})
	go func() {
		defer close(evDone)
		for {
			select {
			case <-connCtx.Done():
				return
			case <-proc.exitedCh:
				cancel()
				return
			case ev, ok := <-subCh:
				if !ok {
					cancel()
					return
				}
				if err := writeWS(connCtx, ev); err != nil {
					cancel()
					return
				}
			}
		}
	}()

	var reqWG sync.WaitGroup
	defer func() {
		cancel()
		<-evDone
		reqWG.Wait()
	}()

	// Read CDP commands from WebSocket client -> Chromium pipe, preserving
	// concurrent in-flight CDP requests and restoring original JSON-RPC IDs.
	for {
		msgType, data, err := ws.Read(connCtx)
		if err != nil {
			return
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		payload := append([]byte(nil), data...)
		reqWG.Add(1)
		go func(raw []byte) {
			defer reqWG.Done()
			resp, fwdErr := proc.forwardRaw(connCtx, raw, subID)
			if fwdErr != nil {
				return
			}
			if len(resp) > 0 {
				if err := writeWS(connCtx, resp); err != nil {
					cancel()
				}
			}
		}(payload)
	}
}

func (m *Manager) handleEnsureRPC(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.BrowserEnsureRequest
	if err := decodeRPCParams(params, &req); err != nil {
		return nil, err
	}
	res, err := m.Ensure(ctx, req)
	if err != nil {
		return nil, mapChromeRPCError(err)
	}
	return res, nil
}

func (m *Manager) handleRestartRPC(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.BrowserRestartRequest
	if err := decodeRPCParams(params, &req); err != nil {
		return nil, err
	}
	res, err := m.Restart(ctx, req)
	if err != nil {
		return nil, mapChromeRPCError(err)
	}
	return res, nil
}

func (m *Manager) handleStatusRPC(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.BrowserStatusRequest
	if err := decodeRPCParams(params, &req); err != nil {
		return nil, err
	}
	res, err := m.Status(ctx, req)
	if err != nil {
		return nil, mapChromeRPCError(err)
	}
	return res, nil
}

func (m *Manager) handleCDPCallRPC(ctx context.Context, params json.RawMessage) (any, error) {
	var req CDPCallRequest
	if err := decodeRPCParams(params, &req); err != nil {
		return nil, err
	}
	res, err := m.CallCDP(ctx, req)
	if err != nil {
		return nil, mapChromeRPCError(err)
	}
	return res, nil
}

func (m *Manager) handleCDPSubscribeRPC(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
	var req CDPSubscribeRequest
	if err := decodeRPCParams(params, &req); err != nil {
		return nil, err
	}
	botID, err := validateBotID(req.BotID)
	if err != nil {
		return nil, err
	}
	if _, err := m.CheckLiveness(ctx, botID); err != nil {
		return nil, mapChromeRPCError(err)
	}
	entry := m.lookupEntry(botID)
	if entry == nil {
		return nil, mapChromeRPCError(ErrBrowserNotStarted)
	}
	entry.stateMu.RLock()
	proc := entry.proc
	entry.stateMu.RUnlock()
	if proc == nil || proc.isExited() {
		return nil, mapChromeRPCError(ErrBrowserNotStarted)
	}

	_, subCh, unsub := proc.subscribe()
	defer unsub()

	for {
		select {
		case <-ctx.Done():
			return map[string]any{"closed": true}, nil
		case <-proc.exitedCh:
			return map[string]any{"closed": true}, nil
		case raw, ok := <-subCh:
			if !ok {
				return map[string]any{"closed": true}, nil
			}
			var parsed struct {
				Method    string          `json:"method"`
				SessionID string          `json:"sessionId,omitempty"`
				Params    json.RawMessage `json:"params,omitempty"`
			}
			if err := json.Unmarshal(raw, &parsed); err != nil || parsed.Method == "" {
				continue
			}
			if err := send.SendNotification(StreamNotifyCDPEvent, CDPEventMessage{
				BotID:     botID,
				Method:    parsed.Method,
				SessionID: parsed.SessionID,
				Params:    parsed.Params,
			}); err != nil {
				return nil, err
			}
		}
	}
}

func decodeRPCParams(raw json.RawMessage, dst any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("%w: missing rpc params", ports.ErrInvalidInput)
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return fmt.Errorf("%w: invalid rpc params", ports.ErrInvalidInput)
	}
	return nil
}

func mapChromeRPCError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ports.ErrPathEscape),
		errors.Is(err, ports.ErrInvalidInput):
		return err
	case errors.Is(err, ErrScreenFailed):
		return &ports.BoxRPCError{
			Code:    boxproto.RPCErrorInternal,
			Message: "browser screen failed: restart throttled within 10-minute window",
		}
	case errors.Is(err, ErrLivenessFailed):
		return &ports.BoxRPCError{
			Code:    boxproto.RPCErrorInternal,
			Message: "browser liveness check failed",
		}
	case errors.Is(err, ErrBrowserNotStarted):
		return &ports.BoxRPCError{
			Code:    boxproto.RPCErrorNotRunning,
			Message: "browser not started for bot",
		}
	case errors.Is(err, ports.ErrConflict):
		return &ports.BoxRPCError{
			Code:    boxproto.RPCErrorInvalidParams,
			Message: "profile directory already owned by another bot",
		}
	default:
		return &ports.BoxRPCError{
			Code:    boxproto.RPCErrorInternal,
			Message: telemetry.ScrubString(err.Error(), false),
		}
	}
}

func (m *Manager) isClosed() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.closed
}

func (m *Manager) getOrCreateEntry(botID string) (*botEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, ErrManagerClosed
	}
	if e, ok := m.bots[botID]; ok {
		return e, nil
	}
	e := &botEntry{botID: botID}
	m.bots[botID] = e
	return e, nil
}

func (m *Manager) lookupEntry(botID string) *botEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bots[botID]
}

func (m *Manager) snapshotEntries() []*botEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*botEntry, 0, len(m.bots))
	for _, e := range m.bots {
		out = append(out, e)
	}
	return out
}

func (m *Manager) registerRoute(token string, entry *botEntry) {
	if token == "" || entry == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.closed {
		m.routes[token] = entry
	}
}

func (m *Manager) unregisterRoute(token string) {
	if token == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.routes, token)
}

func (m *Manager) lookupRoute(token string) *botEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k, v := range m.routes {
		if subtle.ConstantTimeCompare([]byte(k), []byte(token)) == 1 {
			return v
		}
	}
	return nil
}

// resolveAndClaimProfileLocked validates confinement under homeDir and guarantees
// two bots never share the same profile directory. Caller MUST hold entry.opMu.
func (m *Manager) resolveAndClaimProfileLocked(entry *botEntry, requested string) (string, error) {
	entry.stateMu.RLock()
	existingDir := entry.profileDir
	entry.stateMu.RUnlock()

	if strings.TrimSpace(requested) == "" && existingDir != "" {
		return existingDir, nil
	}

	resolved, err := resolveProfileDir(m.homeDir, entry.botID, requested)
	if err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if owner, taken := m.profileOwners[resolved]; taken && owner != entry.botID {
		return "", fmt.Errorf("%w: profile dir already assigned to another bot", ports.ErrConflict)
	}
	if existingDir != "" && existingDir != resolved {
		return "", fmt.Errorf("%w: bot %q already bound to a different profile dir", ports.ErrConflict, entry.botID)
	}
	m.profileOwners[resolved] = entry.botID
	return resolved, nil
}

func (e *botEntry) snapshotInfo() ports.BrowserSessionInfo {
	e.stateMu.RLock()
	defer e.stateMu.RUnlock()
	return e.snapshotInfoLocked()
}

func (e *botEntry) snapshotInfoLocked() ports.BrowserSessionInfo {
	return ports.BrowserSessionInfo{
		BotID:        e.botID,
		ProfileDir:   e.profileDir,
		CDPEndpoint:  e.cdpEndpoint,
		PID:          procPID(e.proc),
		Alive:        e.alive && !e.screenFailed && e.proc != nil && !e.proc.isExited(),
		StartedAt:    e.startedAt,
		RestartCount: e.restartCount,
	}
}

func procPID(p *chromeProc) int {
	if p == nil {
		return 0
	}
	return p.pid
}

// validateBotID rejects empty, path-escaping, or malformed bot identifiers.
func validateBotID(raw string) (string, error) {
	id := strings.TrimSpace(raw)
	if id == "" {
		return "", fmt.Errorf("chrome: bot_id is required: %w", ports.ErrInvalidInput)
	}
	if len(id) > maxBotIDLength {
		return "", fmt.Errorf("chrome: bot_id too long: %w", ports.ErrInvalidInput)
	}
	if id == "." || id == ".." || strings.Contains(id, "..") || strings.ContainsAny(id, "/\\\x00") {
		return "", fmt.Errorf("chrome: invalid bot_id path component: %w", ports.ErrPathEscape)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		ok := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.'
		if !ok {
			return "", fmt.Errorf("chrome: bot_id contains invalid character: %w", ports.ErrInvalidInput)
		}
	}
	return id, nil
}

// resolveProfileDir confines a bot's persistent Chrome profile directory strictly
// beneath homeDir (including symlink evaluation on existing ancestors).
func resolveProfileDir(homeDir, botID, requested string) (string, error) {
	homeClean := filepath.Clean(homeDir)
	if realHome, err := evalSymlinksWithMissingTail(homeClean); err == nil {
		homeClean = realHome
	}

	req := strings.TrimSpace(requested)
	var candidate string
	if req == "" {
		candidate = filepath.Join(homeClean, ".chrome", "profiles", botID)
	} else {
		if strings.ContainsAny(req, "\x00\\") {
			return "", ports.ErrPathEscape
		}
		if filepath.IsAbs(req) {
			candidate = filepath.Clean(req)
		} else {
			candidate = filepath.Clean(filepath.Join(homeClean, req))
		}
	}

	if !isStrictSubpath(homeClean, candidate) {
		return "", ports.ErrPathEscape
	}

	resolved, err := evalSymlinksWithMissingTail(candidate)
	if err != nil {
		return "", ports.ErrPathEscape
	}
	if !isStrictSubpath(homeClean, resolved) {
		return "", ports.ErrPathEscape
	}
	return resolved, nil
}

func isStrictSubpath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return true
}

func evalSymlinksWithMissingTail(target string) (string, error) {
	cur := filepath.Clean(target)
	var tail []string
	for {
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return filepath.Clean(resolved), nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", os.ErrNotExist
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func ensureProfileDir(profileDir string) error {
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return fmt.Errorf("chrome: create profile dir: %w", err)
	}
	if err := os.Chmod(profileDir, 0o700); err != nil {
		return fmt.Errorf("chrome: chmod profile dir: %w", err)
	}
	return nil
}

func cleanSingletonLocks(profileDir string) {
	for _, name := range []string{"SingletonLock", "SingletonCookie", "SingletonSocket"} {
		_ = os.Remove(filepath.Join(profileDir, name))
	}
}

func randomHexToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func setEnvVar(env []string, key, val string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			if !replaced {
				out = append(out, prefix+val)
				replaced = true
			}
			continue
		}
		out = append(out, kv)
	}
	if !replaced {
		out = append(out, prefix+val)
	}
	return out
}

// chromeProc manages a single running Chromium subprocess and multiplexes CDP
// JSON messages over its NUL-delimited `--remote-debugging-pipe` (fd 3 / fd 4).
type chromeProc struct {
	cmd         *exec.Cmd
	pid         int
	profileDir  string
	parentWrite *os.File
	parentRead  *os.File
	stderr      *cappedBuffer

	writeMu sync.Mutex
	nextID  atomic.Int64

	mu          sync.Mutex
	pending     map[int64]*cdpPending
	subscribers map[uint64]*cdpSubscriber
	nextSubID   uint64

	exited     atomic.Bool
	exitedCh   chan struct{}
	readerDone chan struct{}
	killOnce   sync.Once
}

type cdpPending struct {
	origID json.RawMessage
	ch     chan []byte
}

type cdpSubscriber struct {
	ch chan []byte
}

func (p *chromeProc) isExited() bool {
	return p.exited.Load()
}

func (p *chromeProc) stderrSummary() string {
	if p.stderr == nil {
		return ""
	}
	return strings.TrimSpace(p.stderr.String())
}

func (p *chromeProc) probeLiveness(ctx context.Context) error {
	if p.isExited() {
		return errProcessExited
	}
	raw, err := p.call(ctx, "Browser.getVersion", nil, "")
	if err != nil {
		return err
	}
	var resp struct {
		Error json.RawMessage `json:"error,omitempty"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("chrome: invalid liveness response: %w", err)
	}
	if len(resp.Error) > 0 && string(bytes.TrimSpace(resp.Error)) != "null" {
		return fmt.Errorf("chrome: Browser.getVersion error")
	}
	return nil
}

func (p *chromeProc) call(ctx context.Context, method string, params json.RawMessage, sessionID string) ([]byte, error) {
	if p.isExited() {
		return nil, errProcessExited
	}
	id := p.nextID.Add(1)
	msg := make(map[string]any, 4)
	msg["id"] = id
	msg["method"] = method
	if len(bytes.TrimSpace(params)) > 0 {
		msg["params"] = params
	}
	if sessionID != "" {
		msg["sessionId"] = sessionID
	}
	encoded, err := json.Marshal(msg)
	if err != nil {
		return nil, fmt.Errorf("chrome: marshal cdp call: %w", err)
	}
	return p.sendAndAwait(ctx, id, nil, encoded)
}

func (p *chromeProc) forwardRaw(ctx context.Context, raw []byte, _ uint64) ([]byte, error) {
	if p.isExited() {
		return nil, errProcessExited
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, fmt.Errorf("chrome: invalid cdp json frame: %w", err)
	}
	origID, hasID := envelope["id"]
	if !hasID {
		// Notification without id: write through without awaiting a response.
		if err := p.writePipe(ctx, raw); err != nil {
			return nil, err
		}
		return nil, nil
	}

	upstreamID := p.nextID.Add(1)
	envelope["id"] = json.RawMessage(strconv.FormatInt(upstreamID, 10))
	encoded, err := json.Marshal(envelope)
	if err != nil {
		return nil, fmt.Errorf("chrome: rewrite cdp frame: %w", err)
	}
	return p.sendAndAwait(ctx, upstreamID, append(json.RawMessage(nil), origID...), encoded)
}

func (p *chromeProc) sendAndAwait(ctx context.Context, upstreamID int64, origID json.RawMessage, encoded []byte) ([]byte, error) {
	ch := make(chan []byte, 1)
	p.mu.Lock()
	if p.isExited() {
		p.mu.Unlock()
		return nil, errProcessExited
	}
	p.pending[upstreamID] = &cdpPending{origID: origID, ch: ch}
	p.mu.Unlock()

	if err := p.writePipe(ctx, encoded); err != nil {
		p.deletePending(upstreamID)
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errProcessExited
		}
		return resp, nil
	case <-p.exitedCh:
		p.deletePending(upstreamID)
		return nil, errProcessExited
	case <-ctx.Done():
		p.deletePending(upstreamID)
		return nil, ctx.Err()
	}
}

func (p *chromeProc) deletePending(id int64) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

func (p *chromeProc) writePipe(ctx context.Context, payload []byte) error {
	frame := make([]byte, len(payload)+1)
	copy(frame, payload)
	frame[len(payload)] = 0 // NUL framing required by Chromium --remote-debugging-pipe.

	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	if p.isExited() {
		return errProcessExited
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = p.parentWrite.SetWriteDeadline(deadline)
		defer func() { _ = p.parentWrite.SetWriteDeadline(time.Time{}) }()
	}
	for len(frame) > 0 {
		n, err := p.parentWrite.Write(frame)
		if err != nil {
			return err
		}
		frame = frame[n:]
	}
	return nil
}

func (p *chromeProc) subscribe() (uint64, <-chan []byte, func()) {
	ch := make(chan []byte, eventBufSize)
	p.mu.Lock()
	if p.isExited() {
		p.mu.Unlock()
		close(ch)
		return 0, ch, func() {}
	}
	p.nextSubID++
	id := p.nextSubID
	p.subscribers[id] = &cdpSubscriber{ch: ch}
	p.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			p.mu.Lock()
			delete(p.subscribers, id)
			p.mu.Unlock()
		})
	}
	return id, ch, unsub
}

func (p *chromeProc) readLoop() {
	defer close(p.readerDone)
	br := bufio.NewReaderSize(p.parentRead, 64*1024)
	for {
		msg, err := readNullFrame(br, maxCDPMessageBytes)
		if err != nil {
			return
		}
		if len(msg) == 0 {
			continue
		}
		p.dispatchIncoming(msg)
	}
}

func (p *chromeProc) dispatchIncoming(raw []byte) {
	var header struct {
		ID *int64 `json:"id"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return
	}
	if header.ID != nil {
		p.mu.Lock()
		pend, ok := p.pending[*header.ID]
		if ok {
			delete(p.pending, *header.ID)
			out := raw
			if len(pend.origID) > 0 {
				if rewritten, err := replaceJSONField(raw, "id", pend.origID); err == nil {
					out = rewritten
				}
			}
			select {
			case pend.ch <- out:
			default:
			}
		}
		p.mu.Unlock()
		return
	}

	// CDP event (no "id"): fan out non-blockingly under p.mu so waitLoop cannot
	// concurrently close a subscriber channel mid-send.
	p.mu.Lock()
	for _, s := range p.subscribers {
		cp := append([]byte(nil), raw...)
		select {
		case s.ch <- cp:
		default:
		}
	}
	p.mu.Unlock()
}

func (p *chromeProc) waitLoop() {
	_ = p.cmd.Wait()
	p.exited.Store(true)
	close(p.exitedCh)

	_ = p.parentWrite.Close()
	_ = p.parentRead.Close()

	p.mu.Lock()
	for id, pend := range p.pending {
		close(pend.ch)
		delete(p.pending, id)
	}
	for id, sub := range p.subscribers {
		close(sub.ch)
		delete(p.subscribers, id)
	}
	p.mu.Unlock()
}

func (p *chromeProc) kill() {
	p.killOnce.Do(func() {
		killProcessGroup(p.cmd)
		_ = p.parentWrite.Close()
		_ = p.parentRead.Close()
		<-p.exitedCh
		<-p.readerDone
	})
}

func readNullFrame(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice(0)
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf)+len(frag) > maxBytes {
				return nil, fmt.Errorf("chrome: cdp frame exceeds %d bytes", maxBytes)
			}
			buf = append(buf, frag...)
			continue
		}
		if err != nil {
			return nil, err
		}
		if len(frag) > 0 && frag[len(frag)-1] == 0 {
			frag = frag[:len(frag)-1]
		}
		if len(buf)+len(frag) > maxBytes {
			return nil, fmt.Errorf("chrome: cdp frame exceeds %d bytes", maxBytes)
		}
		if len(buf) == 0 {
			return append([]byte(nil), frag...), nil
		}
		buf = append(buf, frag...)
		return buf, nil
	}
}

func replaceJSONField(raw []byte, key string, value json.RawMessage) ([]byte, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, err
	}
	obj[key] = value
	return json.Marshal(obj)
}

type cappedBuffer struct {
	mu  sync.Mutex
	max int
	buf bytes.Buffer
}

func newCappedBuffer(max int) *cappedBuffer {
	return &cappedBuffer{max: max}
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.max - c.buf.Len()
	if rem > 0 {
		if len(p) > rem {
			_, _ = c.buf.Write(p[:rem])
		} else {
			_, _ = c.buf.Write(p)
		}
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}
