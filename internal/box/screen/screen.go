// Package screen implements the hugo-boxd Screen and Input RPC services (BOX-SCREEN):
// lazy per-bot Xvfb displays, loopback x11vnc behind a token-protected gateway with
// separate revocable view and control capabilities, and xdotool pointer/keyboard
// injection guarded by a single-controller fenced control lease.
package screen

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/internal/boxproto"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	serviceNameScreen     = "hugo-boxd"
	streamNotifyFrameName = "screen.frame"

	defaultWidth      = 1280
	defaultHeight     = 800
	defaultFPS        = 10
	maxAllowedFPS     = 30
	defaultLeaseTTL   = 5 * time.Minute
	maxLeaseTTL       = 24 * time.Hour
	defaultGatewayIP  = "127.0.0.1:0"
	tokenEntropyBytes = 32
)

var safeBotIDRE = regexp.MustCompile(`^[A-Za-z0-9._:@-]{1,128}$`)

// LeaseLostError is returned when an input or lease-release request presents a
// missing, expired, or superseded fencing token. It unwraps to ports.ErrBoxLeaseLost
// and carries the canonical "lease_lost" error code.
type LeaseLostError struct {
	BotID    string
	GotFence uint64
	Reason   string
}

// Code returns the canonical machine-readable error code ("lease_lost").
func (e *LeaseLostError) Code() string {
	return httpx.CodeLeaseLost
}

// Error implements error without leaking secret or token data.
func (e *LeaseLostError) Error() string {
	if e == nil {
		return httpx.CodeLeaseLost
	}
	if e.Reason == "" {
		return httpx.CodeLeaseLost
	}
	return fmt.Sprintf("%s: %s", httpx.CodeLeaseLost, e.Reason)
}

// Unwrap allows errors.Is(err, ports.ErrBoxLeaseLost) and httpx.MapError to match.
func (e *LeaseLostError) Unwrap() error {
	return ports.ErrBoxLeaseLost
}

// Config configures a hugo-boxd screen Service.
type Config struct {
	// Backend drives Xvfb, x11vnc, RFB frame capture, and xdotool input.
	// Defaults to OSBackend when nil.
	Backend Backend

	// Clock overrides time.Now for lease TTL and frame timestamps.
	// Defaults to ports.RealClock{}.
	Clock ports.Clock

	// Logger overrides the structured HUGO logger.
	Logger *slog.Logger

	// Width and Height set the default Xvfb resolution (default 1280x800).
	Width  int
	Height int

	// DefaultFPS and MaxFPS bound frame streaming rate (defaults 10 and 30).
	DefaultFPS int
	MaxFPS     int

	// DefaultLeaseTTL sets the lease TTL when ScreenLeaseRequest.TTLSeconds <= 0
	// (default 5 minutes).
	DefaultLeaseTTL time.Duration

	// GatewayListenAddr sets the loopback listen address for the token-protected
	// x11vnc/screen gateway (default "127.0.0.1:0").
	GatewayListenAddr string

	// DisableGateway disables binding the local HTTP/WebSocket gateway listener.
	// The HTTP handler remains testable directly via Service.Handler().
	DisableGateway bool
}

type sessionRecord struct {
	session   ports.ScreenSession
	tokenHash [sha256.Size]byte
	maxFPS    int

	mu      sync.Mutex
	revoked bool
	done    chan struct{}
	seq     atomic.Uint64
}

func (r *sessionRecord) isRevoked() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.revoked
}

func (r *sessionRecord) revoke() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.revoked {
		return false
	}
	r.revoked = true
	close(r.done)
	return true
}

func (r *sessionRecord) verifyToken(candidate string) bool {
	if candidate == "" {
		return false
	}
	sum := sha256.Sum256([]byte(candidate))
	return subtle.ConstantTimeCompare(sum[:], r.tokenHash[:]) == 1
}

// Service implements ports.BoxScreen and Input injection for hugo-boxd.
type Service struct {
	backend         Backend
	clock           ports.Clock
	logger          *slog.Logger
	width           int
	height          int
	defaultFPS      int
	maxFPS          int
	defaultLeaseTTL time.Duration
	gatewayAddrCfg  string
	disableGateway  bool

	mu          sync.RWMutex
	closed      bool
	sessions    map[string]*sessionRecord
	displays    map[string]DisplayHandle
	leases      map[string]ports.ScreenLease
	inputLocks  map[string]*sync.Mutex
	nextFence   uint64
	gatewayLn   net.Listener
	gatewaySrv  *http.Server
	gatewayAddr string

	done      chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup
}

var _ ports.BoxScreen = (*Service)(nil)

// NewService creates a lazy screen Service. No Xvfb, x11vnc, or network listener
// starts until the first Open or Input call.
func NewService(cfg Config) (*Service, error) {
	backend := cfg.Backend
	if backend == nil {
		backend = NewOSBackend(OSBackendConfig{})
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			serviceNameScreen,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	width := cfg.Width
	if width <= 0 {
		width = defaultWidth
	}
	height := cfg.Height
	if height <= 0 {
		height = defaultHeight
	}
	defFPS := cfg.DefaultFPS
	if defFPS <= 0 {
		defFPS = defaultFPS
	}
	maxFPS := cfg.MaxFPS
	if maxFPS <= 0 {
		maxFPS = maxAllowedFPS
	}
	if defFPS > maxFPS {
		defFPS = maxFPS
	}
	leaseTTL := cfg.DefaultLeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = defaultLeaseTTL
	}
	gwAddr := strings.TrimSpace(cfg.GatewayListenAddr)
	if gwAddr == "" {
		gwAddr = defaultGatewayIP
	}

	return &Service{
		backend:         backend,
		clock:           clk,
		logger:          logger,
		width:           width,
		height:          height,
		defaultFPS:      defFPS,
		maxFPS:          maxFPS,
		defaultLeaseTTL: leaseTTL,
		gatewayAddrCfg:  gwAddr,
		disableGateway:  cfg.DisableGateway,
		sessions:        make(map[string]*sessionRecord),
		displays:        make(map[string]DisplayHandle),
		leases:          make(map[string]ports.ScreenLease),
		inputLocks:      make(map[string]*sync.Mutex),
		done:            make(chan struct{}),
	}, nil
}

// Register wires all screen.* and input.dispatch JSON-RPC 2.0 handlers onto srv.
func (s *Service) Register(srv *boxproto.Server) {
	if srv == nil {
		return
	}
	srv.RegisterUnary(ports.BoxMethodScreenOpen, s.handleOpen)
	srv.RegisterStream(ports.BoxMethodScreenFrames, s.handleFrames)
	srv.RegisterUnary(ports.BoxMethodScreenAcquireLease, s.handleAcquireLease)
	srv.RegisterUnary(ports.BoxMethodScreenReleaseLease, s.handleReleaseLease)
	srv.RegisterUnary(ports.BoxMethodScreenRevoke, s.handleRevoke)
	srv.RegisterUnary(ports.BoxMethodInputDispatch, s.handleInputDispatch)
}

// Close revokes all open sessions, shuts down the token-protected gateway,
// and stops all lazily started displays and VNC processes.
func (s *Service) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, rec := range s.sessions {
			rec.revoke()
		}
		gwSrv := s.gatewaySrv
		s.gatewaySrv = nil
		s.gatewayLn = nil
		s.displays = make(map[string]DisplayHandle)
		s.leases = make(map[string]ports.ScreenLease)
		s.mu.Unlock()

		close(s.done)

		if gwSrv != nil {
			sdCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = gwSrv.Shutdown(sdCtx)
		}

		s.wg.Wait()

		if err := s.backend.Close(); err != nil {
			closeErr = err
		}
	})
	return closeErr
}

// GatewayAddr returns the bound loopback address of the token-protected gateway,
// or "" if the gateway has not been started yet or is disabled.
func (s *Service) GatewayAddr() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.gatewayAddr
}

// DisplayForBot returns the active Xvfb display string for botID, if started.
func (s *Service) DisplayForBot(botID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	h, ok := s.displays[botID]
	if !ok {
		return "", false
	}
	return h.Display, true
}

// ActiveDisplays returns the number of lazily started per-bot displays.
func (s *Service) ActiveDisplays() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.displays)
}

// ActiveSessions returns the count of non-revoked screen sessions.
func (s *Service) ActiveSessions() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	n := 0
	for _, rec := range s.sessions {
		if !rec.isRevoked() {
			n++
		}
	}
	return n
}

// Open lazily starts the bot's display and loopback x11vnc (if needed), starts
// the token-protected gateway listener (if enabled), and mints a revocable view
// or control capability session.
func (s *Service) Open(ctx context.Context, req ports.ScreenOpenRequest) (*ports.ScreenSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateBotID(req.BotID); err != nil {
		return nil, err
	}

	mode := req.Mode
	if mode == "" {
		mode = ports.ScreenModeBrowser
	}
	if mode != ports.ScreenModeBrowser && mode != ports.ScreenModeDesktop {
		return nil, fmt.Errorf("%w: unsupported screen mode %q", ports.ErrInvalidInput, mode)
	}

	capability := req.Capability
	if capability == "" {
		capability = ports.ScreenCapabilityView
	}
	if capability != ports.ScreenCapabilityView && capability != ports.ScreenCapabilityControl {
		return nil, fmt.Errorf("%w: unsupported screen capability %q", ports.ErrInvalidInput, capability)
	}

	fps := req.MaxFPS
	if fps <= 0 {
		fps = s.defaultFPS
	}
	if fps > s.maxFPS {
		fps = s.maxFPS
	}

	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return nil, ports.ErrComputerNotRunning
	}

	if err := s.ensureGatewayStarted(); err != nil {
		return nil, err
	}

	handle, err := s.backend.EnsureDisplay(ctx, req.BotID, s.width, s.height, true)
	if err != nil {
		return nil, err
	}

	sessionID, err := generateSessionID()
	if err != nil {
		return nil, err
	}
	token, tokenHash, err := generateCapabilityToken()
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ports.ErrComputerNotRunning
	}
	s.displays[req.BotID] = handle
	streamURL := ""
	if s.gatewayAddr != "" {
		streamURL = fmt.Sprintf("ws://%s/screen/%s", s.gatewayAddr, sessionID)
	}
	sess := ports.ScreenSession{
		SessionID:  sessionID,
		BotID:      req.BotID,
		Display:    handle.Display,
		Mode:       mode,
		Capability: capability,
		Token:      token,
		StreamURL:  streamURL,
		Width:      handle.Width,
		Height:     handle.Height,
	}
	storedSess := sess
	// Never retain the plaintext capability token in long-lived session state.
	storedSess.Token = ""
	s.sessions[sessionID] = &sessionRecord{
		session:   storedSess,
		tokenHash: tokenHash,
		maxFPS:    fps,
		done:      make(chan struct{}),
	}
	s.mu.Unlock()

	s.logger.InfoContext(ctx, "box.box_screen",
		slog.String("bot_id", req.BotID),
		slog.String("mode", string(mode)),
		slog.String("capability", string(capability)),
		slog.String("display", handle.Display),
		slog.String("outcome", "session_opened"),
	)

	out := sess
	return &out, nil
}

// Frames streams ScreenFrame values for sessionID to out until ctx is canceled,
// the session is revoked, or the service closes. Always closes out when non-nil.
func (s *Service) Frames(ctx context.Context, sessionID string, out chan<- ports.ScreenFrame) error {
	if out != nil {
		defer close(out)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	rec, err := s.lookupActiveSession(sessionID)
	if err != nil {
		return err
	}
	return s.streamSessionFrames(ctx, rec, func(frame ports.ScreenFrame) error {
		if out == nil {
			return nil
		}
		select {
		case out <- frame:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-rec.done:
			return nil
		case <-s.done:
			return nil
		}
	})
}

func (s *Service) trackGoroutine() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	return true
}

func (s *Service) streamSessionFrames(ctx context.Context, rec *sessionRecord, emit func(ports.ScreenFrame) error) error {
	interval := time.Second / time.Duration(rec.maxFPS)
	if interval <= 0 {
		interval = 100 * time.Millisecond
	}

	if !s.trackGoroutine() {
		return nil
	}
	defer s.wg.Done()

	sendOne := func() error {
		if rec.isRevoked() {
			return nil
		}
		s.mu.RLock()
		handle, ok := s.displays[rec.session.BotID]
		s.mu.RUnlock()
		if !ok {
			var err error
			handle, err = s.backend.EnsureDisplay(ctx, rec.session.BotID, s.width, s.height, true)
			if err != nil {
				return err
			}
			s.mu.Lock()
			if !s.closed {
				s.displays[rec.session.BotID] = handle
			}
			s.mu.Unlock()
		}

		data, format, w, h, err := s.backend.CaptureFrame(ctx, handle, rec.session.Mode)
		if err != nil {
			return err
		}
		if format == "" {
			format = "png"
		}
		if w <= 0 {
			w = handle.Width
		}
		if h <= 0 {
			h = handle.Height
		}
		frame := ports.ScreenFrame{
			SessionID: rec.session.SessionID,
			Format:    format,
			Width:     w,
			Height:    h,
			Data:      data,
			Seq:       rec.seq.Add(1),
			At:        s.clock.Now().UTC(),
		}
		return emit(frame)
	}

	// Deliver the first frame immediately so newly connected viewers see the screen right away.
	if err := sendOne(); err != nil {
		if rec.isRevoked() || errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-rec.done:
			return nil
		case <-s.done:
			return nil
		case <-ticker.C:
			if err := sendOne(); err != nil {
				if rec.isRevoked() {
					return nil
				}
				return err
			}
		}
	}
}

// AcquireLease grants a monotonically fenced single-controller input lease for a bot,
// superseding any prior lease held for that bot.
func (s *Service) AcquireLease(ctx context.Context, req ports.ScreenLeaseRequest) (*ports.ScreenLease, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateBotID(req.BotID); err != nil {
		return nil, err
	}
	holder := strings.TrimSpace(req.Holder)
	if holder == "" {
		return nil, fmt.Errorf("%w: lease holder is required", ports.ErrInvalidInput)
	}
	kind := strings.TrimSpace(req.Kind)
	if kind == "" {
		kind = "bot"
	}
	switch kind {
	case "bot", "takeover", "teach":
	default:
		return nil, fmt.Errorf("%w: unsupported lease kind %q", ports.ErrInvalidInput, kind)
	}

	ttl := s.defaultLeaseTTL
	if req.TTLSeconds > 0 {
		ttl = time.Duration(req.TTLSeconds) * time.Second
		if ttl > maxLeaseTTL {
			ttl = maxLeaseTTL
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ports.ErrComputerNotRunning
	}
	s.nextFence++
	lease := ports.ScreenLease{
		BotID:     req.BotID,
		Holder:    holder,
		Kind:      kind,
		Fence:     s.nextFence,
		ExpiresAt: s.clock.Now().UTC().Add(ttl),
	}
	s.leases[req.BotID] = lease
	s.mu.Unlock()

	s.logger.InfoContext(ctx, "box.box_screen",
		slog.String("bot_id", req.BotID),
		slog.String("kind", kind),
		slog.Uint64("fence", lease.Fence),
		slog.String("outcome", "lease_acquired"),
	)

	out := lease
	return &out, nil
}

// ReleaseLease releases an active input lease when req.Fence matches the current
// non-expired lease; otherwise returns LeaseLostError (ports.ErrBoxLeaseLost).
func (s *Service) ReleaseLease(ctx context.Context, req ports.ScreenReleaseLeaseRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := validateBotID(req.BotID); err != nil {
		return err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ports.ErrComputerNotRunning
	}
	lease, ok := s.leases[req.BotID]
	now := s.clock.Now().UTC()
	if !ok || lease.Fence == 0 || req.Fence == 0 || lease.Fence != req.Fence || !lease.ExpiresAt.After(now) {
		s.mu.Unlock()
		s.logger.WarnContext(ctx, "box.box_screen",
			slog.String("bot_id", req.BotID),
			slog.Uint64("fence", req.Fence),
			slog.String("outcome", "lease_lost"),
		)
		return &LeaseLostError{
			BotID:    req.BotID,
			GotFence: req.Fence,
			Reason:   "stale or expired control lease",
		}
	}
	delete(s.leases, req.BotID)
	s.mu.Unlock()

	s.logger.InfoContext(ctx, "box.box_screen",
		slog.String("bot_id", req.BotID),
		slog.Uint64("fence", req.Fence),
		slog.String("outcome", "lease_released"),
	)
	return nil
}

// Revoke invalidates an open screen session's capability token and immediately
// terminates its active frame streams and gateway connections.
func (s *Service) Revoke(ctx context.Context, req ports.ScreenRevokeRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		return fmt.Errorf("%w: session_id is required", ports.ErrInvalidInput)
	}

	s.mu.RLock()
	rec, ok := s.sessions[sid]
	s.mu.RUnlock()
	if !ok {
		return nil
	}

	if rec.revoke() {
		s.logger.InfoContext(ctx, "box.box_screen",
			slog.String("bot_id", rec.session.BotID),
			slog.String("capability", string(rec.session.Capability)),
			slog.String("outcome", "session_revoked"),
		)
	}
	return nil
}

// Input validates session capability (when SessionID is provided) and fenced control
// lease ownership before dispatching pointer or keyboard input via xdotool.
func (s *Service) Input(ctx context.Context, req ports.InputRequest) (*ports.InputResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateBotID(req.BotID); err != nil {
		return nil, err
	}

	// Fast-path capability and lease verification before acquiring the per-bot input lock.
	if err := s.checkInputAuthorization(req); err != nil {
		return nil, err
	}

	// Validate xdotool arguments before taking the display/input lock.
	if _, err := BuildXdotoolArgs(req); err != nil {
		return nil, err
	}

	botLock := s.botInputLock(req.BotID)
	botLock.Lock()
	defer botLock.Unlock()

	// Re-verify capability and lease under the per-bot input lock so a superseded
	// lease can never execute out of order after a takeover.
	if err := s.checkInputAuthorization(req); err != nil {
		return nil, err
	}

	handle, err := s.backend.EnsureDisplay(ctx, req.BotID, s.width, s.height, false)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ports.ErrComputerNotRunning
	}
	if cur, exists := s.displays[req.BotID]; !exists || cur.Display != handle.Display || (cur.VNCAddr == "" && handle.VNCAddr != "") {
		s.displays[req.BotID] = handle
	}
	s.mu.Unlock()

	if err := s.backend.DispatchInput(ctx, handle, req); err != nil {
		return nil, err
	}

	// Never log req.Text (may contain passwords, secrets, or message content).
	s.logger.InfoContext(ctx, "box.box_screen",
		slog.String("bot_id", req.BotID),
		slog.String("input_kind", string(req.Kind)),
		slog.Uint64("fence", req.Fence),
		slog.String("outcome", "input_dispatched"),
	)

	return &ports.InputResult{
		Accepted: true,
		Fence:    req.Fence,
	}, nil
}

func (s *Service) checkInputAuthorization(req ports.InputRequest) error {
	s.mu.RLock()
	defer s.mu.RUnlock()

	if s.closed {
		return ports.ErrComputerNotRunning
	}

	if req.SessionID != "" {
		rec, ok := s.sessions[req.SessionID]
		if !ok || rec.isRevoked() || rec.session.BotID != req.BotID || rec.session.Capability != ports.ScreenCapabilityControl {
			s.logger.Warn("box.box_screen",
				slog.String("bot_id", req.BotID),
				slog.String("outcome", "input_forbidden"),
			)
			return ports.ErrBoxForbidden
		}
	}

	lease, ok := s.leases[req.BotID]
	now := s.clock.Now().UTC()
	if !ok || lease.Fence == 0 || req.Fence == 0 || req.Fence != lease.Fence || !lease.ExpiresAt.After(now) {
		reason := "no active control lease"
		if ok && !lease.ExpiresAt.After(now) {
			reason = "control lease expired"
		} else if ok && req.Fence != lease.Fence {
			reason = "stale control lease fence"
		}
		s.logger.Warn("box.box_screen",
			slog.String("bot_id", req.BotID),
			slog.Uint64("fence", req.Fence),
			slog.String("outcome", "lease_lost"),
		)
		return &LeaseLostError{
			BotID:    req.BotID,
			GotFence: req.Fence,
			Reason:   reason,
		}
	}
	return nil
}

func (s *Service) botInputLock(botID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.inputLocks[botID]
	if !ok {
		m = &sync.Mutex{}
		s.inputLocks[botID] = m
	}
	return m
}

func (s *Service) lookupActiveSession(sessionID string) (*sessionRecord, error) {
	sid := strings.TrimSpace(sessionID)
	if sid == "" {
		return nil, ports.ErrBoxForbidden
	}
	s.mu.RLock()
	rec, ok := s.sessions[sid]
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return nil, ports.ErrComputerNotRunning
	}
	if !ok || rec.isRevoked() {
		return nil, ports.ErrBoxForbidden
	}
	return rec, nil
}

// --- JSON-RPC 2.0 Handlers for boxproto.Server ---

func (s *Service) handleOpen(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.ScreenOpenRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	return s.Open(ctx, req)
}

func (s *Service) handleFrames(ctx context.Context, params json.RawMessage, send boxproto.StreamSender) (any, error) {
	var req ports.ScreenRevokeRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	rec, err := s.lookupActiveSession(req.SessionID)
	if err != nil {
		return nil, err
	}
	if err := s.streamSessionFrames(ctx, rec, func(frame ports.ScreenFrame) error {
		return send.SendNotification(streamNotifyFrameName, frame)
	}); err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, nil
		}
		return nil, err
	}
	return nil, nil
}

func (s *Service) handleAcquireLease(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.ScreenLeaseRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	return s.AcquireLease(ctx, req)
}

func (s *Service) handleReleaseLease(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.ScreenReleaseLeaseRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	if err := s.ReleaseLease(ctx, req); err != nil {
		return nil, toRPCError(err)
	}
	return nil, nil
}

func (s *Service) handleRevoke(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.ScreenRevokeRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	return nil, s.Revoke(ctx, req)
}

func (s *Service) handleInputDispatch(ctx context.Context, params json.RawMessage) (any, error) {
	var req ports.InputRequest
	if err := decodeParams(params, &req); err != nil {
		return nil, err
	}
	res, err := s.Input(ctx, req)
	if err != nil {
		return nil, toRPCError(err)
	}
	return res, nil
}

// toRPCError preserves the canonical "lease_lost" error code across the JSON-RPC
// wire while allowing boxproto.RPCToError to unwrap to ports.ErrBoxLeaseLost.
func toRPCError(err error) error {
	if errors.Is(err, ports.ErrBoxLeaseLost) {
		data, _ := json.Marshal(map[string]string{"code": httpx.CodeLeaseLost})
		return &ports.BoxRPCError{
			Code:    ports.BoxRPCErrorLeaseLost,
			Message: httpx.CodeLeaseLost,
			Data:    data,
		}
	}
	return err
}

func decodeParams(raw json.RawMessage, dst any) error {
	if len(raw) == 0 {
		return fmt.Errorf("%w: missing params", ports.ErrInvalidInput)
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("%w: invalid params", ports.ErrInvalidInput)
	}
	return nil
}

func validateBotID(botID string) error {
	if !safeBotIDRE.MatchString(botID) {
		return fmt.Errorf("%w: invalid bot_id", ports.ErrInvalidInput)
	}
	return nil
}

func generateSessionID() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", fmt.Errorf("screen: generate session id: %w", err)
	}
	return "scr_" + hex.EncodeToString(b[:]), nil
}

func generateCapabilityToken() (string, [sha256.Size]byte, error) {
	var raw [tokenEntropyBytes]byte
	if _, err := io.ReadFull(rand.Reader, raw[:]); err != nil {
		return "", [sha256.Size]byte{}, fmt.Errorf("screen: generate capability token: %w", err)
	}
	tok := base64.RawURLEncoding.EncodeToString(raw[:])
	return tok, sha256.Sum256([]byte(tok)), nil
}
