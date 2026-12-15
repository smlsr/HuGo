package hub

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/api/gen"
	authdevices "github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	devicesstore "github.com/hugo-ai/hugo/internal/store/devices"
	prodcapstore "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// Repo registration keys on internal/cloud/app.App.Repos.
const (
	RepoNameHub           = "tunnel.hub"
	RepoNameSessions      = "tunnel.sessions"
	RepoNameVersionGate   = "tunnel.version_gate"
	RepoNameDeviceToucher = "devices.toucher"

	// DefaultTouchLastSeenInterval throttles periodic keepalive last_seen_at
	// writes to Postgres for active tunnel sessions (CR-045).
	DefaultTouchLastSeenInterval = 30 * time.Second

	touchLastSeenTimeout = 3 * time.Second

	// HeaderClientVersion carries the optional 5-part client build version on
	// HTTP upgrade requests (CR-009 CAP-UPDATE-GATE).
	HeaderClientVersion = "X-Hugo-Client-Version"

	// HeaderClientPlatform carries the optional client platform identifier on
	// HTTP upgrade requests (CR-009 CAP-UPDATE-GATE).
	HeaderClientPlatform = "X-Hugo-Platform"

	// CodeForceUpdateRequired is the stable RFC 9457 / WebSocket close reason
	// emitted when a client version is below min_supported_version (CR-009).
	CodeForceUpdateRequired = "HUGO_FORCE_UPDATE_REQUIRED"
)

// ChallengeVerifier verifies a device's Ed25519 signature over the tunnel
// handshake challenge transcript (nonce || device_id || server_name).
// *internal/auth/devices.Verifier satisfies this interface directly.
type ChallengeVerifier interface {
	Verify(ctx context.Context, nonce []byte, deviceID, serverName string, sig []byte) (authdevices.VerifiedDevice, error)
}

// DeviceToucher stamps devices.last_seen_at (and optional client build version)
// when an authenticated tunnel session connects and on throttled keepalive
// heartbeats (CR-045). *internal/store/devices.DeviceRepo satisfies this
// interface directly.
type DeviceToucher interface {
	TouchLastSeen(ctx context.Context, id string, at time.Time, version *string) error
}

var _ DeviceToucher = (*devicesstore.DeviceRepo)(nil)

// VersionGate evaluates whether a connecting client's (platform, version) is
// allowed to connect under CR-009 client version policy rules (CAP-UPDATE-GATE).
type VersionGate interface {
	Evaluate(ctx context.Context, platform prodcap.Platform, clientVersion string) (prodcap.ClientVersionEvaluation, error)
}

// VersionPolicyGate adapts a prodcap.VersionPolicyStore into a VersionGate.
type VersionPolicyGate struct {
	Store prodcap.VersionPolicyStore
}

// Evaluate delegates to Store.EvaluateClient. When no policy row exists for
// platform (ports.ErrNotFound), the client is allowed with VersionOK.
func (g VersionPolicyGate) Evaluate(ctx context.Context, platform prodcap.Platform, clientVersion string) (prodcap.ClientVersionEvaluation, error) {
	if g.Store == nil {
		return prodcap.ClientVersionEvaluation{
			Platform:      platform,
			ClientVersion: clientVersion,
			Status:        prodcap.VersionOK,
		}, nil
	}
	eval, err := g.Store.EvaluateClient(ctx, platform, normalizePolicyVersion(clientVersion))
	if errors.Is(err, ports.ErrNotFound) {
		return prodcap.ClientVersionEvaluation{
			Platform:      platform,
			ClientVersion: clientVersion,
			Status:        prodcap.VersionOK,
		}, nil
	}
	if errors.Is(err, ports.ErrInvalidInput) {
		// Enrich malformed-version failures with stored platform policy metadata
		// when present so fail-closed 426 responses carry update guidance.
		out := prodcap.ClientVersionEvaluation{
			Platform:      platform,
			ClientVersion: clientVersion,
			Status:        prodcap.VersionUpdateRequired,
			ForceUpdate:   true,
		}
		if pol, perr := g.Store.GetPolicy(ctx, platform); perr == nil {
			out.MinSupportedVersion = pol.MinSupportedVersion
			out.RecommendedVersion = pol.RecommendedVersion
			out.UpdateURL = pol.UpdateURL
			out.ReleaseNotesURL = pol.ReleaseNotesURL
			out.Message = pol.Message
		}
		return out, err
	}
	return eval, err
}

// SyncStreamHandler handles a bot-opened yamux stream (for example, SYNC-INGEST
// event uploads or SYNC-COMMANDS acknowledgements). The handler owns closing
// stream when done.
type SyncStreamHandler func(ctx context.Context, sess *Session, stream net.Conn)

// SessionHook is invoked on session registration or removal (for example,
// TUN-ROUTING Redis device -> replica mapping updates).
type SessionHook func(ctx context.Context, info SessionInfo)

// ChallengeFrame is sent by the hub immediately after WebSocket upgrade.
type ChallengeFrame struct {
	Type       string `json:"type"`
	Protocol   string `json:"protocol"`
	Nonce      string `json:"nonce"`
	ServerName string `json:"server_name"`
}

// AuthFrame is sent by the connecting device in response to ChallengeFrame.
type AuthFrame struct {
	Type      string   `json:"type"`
	DeviceID  string   `json:"device_id"`
	Signature string   `json:"signature"`
	Version   string   `json:"version,omitempty"`
	Platform  string   `json:"platform,omitempty"`
	BotIDs    []string `json:"bot_ids,omitempty"`
}

// ReadyFrame is sent by the hub after Ed25519 authentication succeeds and
// immediately before switching the WebSocket connection to yamux binary frames.
type ReadyFrame struct {
	Type             string `json:"type"`
	SessionID        string `json:"session_id"`
	DeviceID         string `json:"device_id"`
	AccountID        string `json:"account_id"`
	Replica          string `json:"replica"`
	MaxStreams       int    `json:"max_streams"`
	MaxBodyBytes     int64  `json:"max_body_bytes"`
	KeepAliveSeconds int    `json:"keepalive_seconds"`
}

// Config configures a tunnel Hub instance.
type Config struct {
	// Verifier validates Ed25519 device challenge responses. Required for
	// authenticating connections; when nil, VerifierLookup is consulted or
	// connections fail closed with WebSocket close code 4401.
	Verifier ChallengeVerifier

	// VerifierLookup optionally resolves a ChallengeVerifier lazily (e.g. from
	// app.App.Repos) when Verifier is not supplied at construction time.
	VerifierLookup func() ChallengeVerifier

	// DeviceToucher optionally updates devices.last_seen_at (and client version)
	// when a device connects and on throttled keepalive heartbeats (CR-045).
	DeviceToucher DeviceToucher

	// DeviceToucherLookup optionally resolves a DeviceToucher lazily (e.g. from
	// app.App.Repos) when DeviceToucher is not supplied at construction time.
	DeviceToucherLookup func() DeviceToucher

	// TouchLastSeenInterval throttles periodic keepalive last_seen_at updates
	// for active sessions (defaults to DefaultTouchLastSeenInterval = 30s).
	TouchLastSeenInterval time.Duration

	// Bus publishes bot.presence events and subscribes to device.revoked.
	Bus ports.Bus

	// BusLookup optionally resolves a ports.Bus lazily (e.g. from app.App.Bus
	// after all cmd/hugo-cloud/wire.go registrations finish).
	BusLookup func() ports.Bus

	// Clock provides timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger emits structured tun.tun_hub JSON logs (never secrets or tokens).
	Logger *slog.Logger

	// TracerProvider optionally enables OpenTelemetry spans on handshakes and
	// eviction operations.
	TracerProvider trace.TracerProvider

	// SessionsGauge optionally records hugo.tunnel.sessions (attribute: replica).
	SessionsGauge telemetry.Int64Gauge

	// SessionsActive optionally records hugo.sessions.active (attribute: endpoint_kind).
	SessionsActive telemetry.Int64UpDownCounter

	// SessionsDuration optionally records hugo.sessions.duration (attributes: endpoint_kind, outcome).
	SessionsDuration telemetry.Float64Histogram

	// RuntimeErrors optionally records hugo.runtime.errors (attributes: component, error_kind).
	RuntimeErrors telemetry.Int64Counter

	// ServerName is the canonical hub hostname bound into the Ed25519 challenge
	// transcript (nonce || device_id || server_name). When empty, derived from
	// the HTTP request Host header (port stripped).
	ServerName string

	// ReplicaID identifies this hub replica in telemetry and routing metadata.
	ReplicaID string

	// HandshakeTimeout bounds the post-upgrade challenge-response exchange
	// (defaults to DefaultHandshakeTimeout = 10s).
	HandshakeTimeout time.Duration

	// KeepAliveInterval configures yamux keepalive pings (defaults to 20s).
	KeepAliveInterval time.Duration

	// MaxStreams caps concurrent yamux streams per device (defaults to 256).
	MaxStreams int

	// MaxBodyBytes caps forwarded HTTP request bodies in bytes (defaults to 16 MiB).
	MaxBodyBytes int64

	// CloseGrace bounds waiting for peer WebSocket Close responses (defaults to 1s).
	CloseGrace time.Duration

	// VersionGate optionally enforces CR-009 minimum client versions on HTTP
	// upgrade (426) and WebSocket handshake (4426).
	VersionGate VersionGate

	// VersionGateLookup optionally resolves a VersionGate lazily from app.Repos.
	VersionGateLookup func() VersionGate

	// SyncStreamHandler optionally dispatches bot-opened yamux streams.
	SyncStreamHandler SyncStreamHandler

	// OnSessionRegistered is called after a session is registered.
	OnSessionRegistered SessionHook

	// OnSessionRemoved is called after a session disconnects or is evicted.
	OnSessionRemoved SessionHook

	// NonceGenerator overrides random 32-byte nonce generation in tests.
	NonceGenerator func() ([]byte, error)
}

// Hub terminates authenticated hugod WebSocket tunnels on GET /api/v1/tunnel,
// manages active yamux sessions, emits bot.presence events, and evicts revoked
// or policy-outdated devices in real time.
type Hub struct {
	sessions              *Registry
	bus                   ports.Bus
	busLookup             func() ports.Bus
	clock                 ports.Clock
	logger                *slog.Logger
	tracer                trace.Tracer
	sessionsGauge         telemetry.Int64Gauge
	sessionsActive        telemetry.Int64UpDownCounter
	sessionsDuration      telemetry.Float64Histogram
	runtimeErrors         telemetry.Int64Counter
	serverName            string
	replica               string
	handshakeTimeout      time.Duration
	keepAliveInterval     time.Duration
	touchLastSeenInterval time.Duration
	maxStreams            int
	maxBodyBytes          int64
	closeGrace            time.Duration
	nonceGen              func() ([]byte, error)

	hooksMu             sync.RWMutex
	verifier            ChallengeVerifier
	verifierLookup      func() ChallengeVerifier
	deviceToucher       DeviceToucher
	deviceToucherLookup func() DeviceToucher
	versionGate         VersionGate
	versionGateLookup   func() VersionGate
	syncStreamHandler   SyncStreamHandler
	onRegistered        SessionHook
	onRemoved           SessionHook

	lifecycleMu sync.Mutex
	closed      bool

	eventSeq atomic.Int64
}

// New constructs a new tunnel Hub.
func New(cfg Config) *Hub {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-cloud-hub",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	handshakeTimeout := cfg.HandshakeTimeout
	if handshakeTimeout <= 0 {
		handshakeTimeout = DefaultHandshakeTimeout
	}
	keepAlive := cfg.KeepAliveInterval
	if keepAlive <= 0 {
		keepAlive = DefaultKeepAliveInterval
	}
	touchInterval := cfg.TouchLastSeenInterval
	if touchInterval <= 0 {
		touchInterval = DefaultTouchLastSeenInterval
	}
	maxStreams := cfg.MaxStreams
	if maxStreams <= 0 {
		maxStreams = DefaultMaxStreams
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	closeGrace := cfg.CloseGrace
	if closeGrace <= 0 {
		closeGrace = DefaultCloseGrace
	}
	replica := strings.TrimSpace(cfg.ReplicaID)
	if replica == "" {
		if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
			replica = strings.TrimSpace(host)
		} else {
			replica = "hugo-cloud-hub"
		}
	}
	nonceGen := cfg.NonceGenerator
	if nonceGen == nil {
		nonceGen = authdevices.GenerateNonce
	}
	var tracer trace.Tracer
	if cfg.TracerProvider != nil {
		tracer = cfg.TracerProvider.Tracer(telemetry.InstrumentationName)
	}

	return &Hub{
		sessions:              NewRegistry(),
		bus:                   cfg.Bus,
		busLookup:             cfg.BusLookup,
		clock:                 clk,
		logger:                logger,
		tracer:                tracer,
		sessionsGauge:         cfg.SessionsGauge,
		sessionsActive:        cfg.SessionsActive,
		sessionsDuration:      cfg.SessionsDuration,
		runtimeErrors:         cfg.RuntimeErrors,
		serverName:            normalizeServerName(cfg.ServerName),
		replica:               replica,
		handshakeTimeout:      handshakeTimeout,
		keepAliveInterval:     keepAlive,
		touchLastSeenInterval: touchInterval,
		maxStreams:            maxStreams,
		maxBodyBytes:          maxBody,
		closeGrace:            closeGrace,
		nonceGen:              nonceGen,
		verifier:              cfg.Verifier,
		verifierLookup:        cfg.VerifierLookup,
		deviceToucher:         cfg.DeviceToucher,
		deviceToucherLookup:   cfg.DeviceToucherLookup,
		versionGate:           cfg.VersionGate,
		versionGateLookup:     cfg.VersionGateLookup,
		syncStreamHandler:     cfg.SyncStreamHandler,
		onRegistered:          cfg.OnSessionRegistered,
		onRemoved:             cfg.OnSessionRemoved,
	}
}

// Sessions returns the hub's concurrency-safe, tenant-isolated session Registry.
func (h *Hub) Sessions() *Registry { return h.sessions }

// Replica returns this hub replica identifier.
func (h *Hub) Replica() string { return h.replica }

// SetVerifier installs or replaces the device Ed25519 challenge verifier.
func (h *Hub) SetVerifier(v ChallengeVerifier) {
	h.hooksMu.Lock()
	h.verifier = v
	h.hooksMu.Unlock()
}

// SetDeviceToucher installs or replaces the DeviceToucher used to stamp
// devices.last_seen_at and version on connect and keepalive heartbeats.
func (h *Hub) SetDeviceToucher(t DeviceToucher) {
	h.hooksMu.Lock()
	h.deviceToucher = t
	h.hooksMu.Unlock()
}

// SetVersionGate installs or replaces the CR-009 client version policy gate.
func (h *Hub) SetVersionGate(g VersionGate) {
	h.hooksMu.Lock()
	h.versionGate = g
	h.hooksMu.Unlock()
}

// SetSyncStreamHandler installs the callback that handles bot-opened yamux
// streams (for SYNC-INGEST / SYNC-COMMANDS).
func (h *Hub) SetSyncStreamHandler(fn SyncStreamHandler) {
	h.hooksMu.Lock()
	h.syncStreamHandler = fn
	h.hooksMu.Unlock()
}

// SetSessionHooks installs optional lifecycle hooks called after session
// registration and removal (for TUN-ROUTING Redis replica tracking).
func (h *Hub) SetSessionHooks(onRegistered, onRemoved SessionHook) {
	h.hooksMu.Lock()
	h.onRegistered = onRegistered
	h.onRemoved = onRemoved
	h.hooksMu.Unlock()
}

// ServeHTTP handles GET /api/v1/tunnel (OpenAPI operation openTunnel).
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if h.tracer != nil {
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "tunnel.hub.connect")
		defer span.End()
	}

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")

	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		httpx.ErrorContext(w, ctx, http.StatusMethodNotAllowed, httpx.CodeMethodNotAllowed, nil)
		return
	}

	// Pre-upgrade CR-009 client version policy check when client headers are present.
	hdrVersion := strings.TrimSpace(r.Header.Get(HeaderClientVersion))
	hdrPlatform := parseClientPlatform(r.Header.Get(HeaderClientPlatform))
	if hdrVersion != "" {
		if blocked, eval := h.checkVersionGate(ctx, hdrPlatform, hdrVersion); blocked {
			h.logEvent(ctx, slog.LevelWarn, "", "", "force_update_required", "http_upgrade_426")
			writeForceUpdateProblem(w, ctx, eval, hdrVersion)
			return
		}
	}

	// Plain HTTP probes without WebSocket upgrade headers receive 400 Problem JSON
	// (matching INFRA.md reachability contract and scripts/ready.d/10-cloud.sh).
	if !isWebSocketUpgradeRequest(r) {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("WebSocket upgrade headers required for /api/v1/tunnel"))
		return
	}

	// Refuse new sessions once the hub is shutting down.
	if h.isClosed() {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("tunnel hub is shutting down"))
		return
	}

	ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{Subprotocol},
		InsecureSkipVerify: true,
	})
	if err != nil {
		h.logEvent(ctx, slog.LevelWarn, "", "", "upgrade_failed", "websocket_accept_error")
		return
	}

	if ws.Subprotocol() != Subprotocol {
		h.logEvent(ctx, slog.LevelInfo, "", "", "auth_failed", "invalid_subprotocol")
		_ = ws.Close(CloseCodeUnauthorized, "invalid_subprotocol")
		return
	}

	verifier := h.resolveVerifier()
	if verifier == nil {
		h.logEvent(ctx, slog.LevelError, "", "", "auth_failed", "verifier_unavailable")
		_ = ws.Close(CloseCodeUnauthorized, "verifier_unavailable")
		return
	}

	serverName := h.effectiveServerName(r)
	verified, authFrame, closeCode, closeReason, ok := h.performHandshake(ctx, ws, verifier, serverName)
	if !ok {
		h.logEvent(ctx, slog.LevelWarn, verified.AccountID, verified.DeviceID, "auth_failed", closeReason)
		if closeCode != 0 {
			_ = ws.Close(closeCode, closeReason)
		}
		return
	}

	// Enforce CR-009 version policy on handshake frame metadata as well.
	clientVersion := strings.TrimSpace(authFrame.Version)
	if clientVersion == "" {
		clientVersion = hdrVersion
	}
	clientPlatform := parseClientPlatform(authFrame.Platform)
	if strings.TrimSpace(authFrame.Platform) == "" {
		clientPlatform = hdrPlatform
	}
	if clientVersion != "" {
		if blocked, _ := h.checkVersionGate(ctx, clientPlatform, clientVersion); blocked {
			h.logEvent(ctx, slog.LevelWarn, verified.AccountID, verified.DeviceID, "force_update_required", CodeForceUpdateRequired)
			_ = ws.Close(CloseCodeForceUpdate, CodeForceUpdateRequired)
			return
		}
	}

	sessionID := newSessionID()
	botIDs := normalizeBotIDs(authFrame.BotIDs)
	sess := newSession(sessionParams{
		id:           sessionID,
		deviceID:     verified.DeviceID,
		accountID:    verified.AccountID,
		deviceName:   verified.Name,
		deviceKind:   verified.Kind,
		version:      clientVersion,
		platform:     clientPlatform,
		botIDs:       botIDs,
		replica:      h.replica,
		connectedAt:  h.clock.Now().UTC(),
		maxStreams:   h.maxStreams,
		maxBodyBytes: h.maxBodyBytes,
		keepAlive:    h.keepAliveInterval,
		closeGrace:   h.closeGrace,
		ws:           ws,
	})

	// Register the session atomically BEFORE writing ReadyFrame so the registry
	// always reflects the authenticated device by the instant the peer receives
	// ready, and concurrent revocations or replacements cannot race past it.
	// OpenStream waits on readyGate until yamux is attached after ReadyFrame.
	replaced, registered := h.registerSession(sess)
	if !registered {
		_ = sess.CloseWithCode(websocket.StatusGoingAway, "hub_closing")
		return
	}

	if replaced != nil {
		// Registry.Register already atomically marked replaced superseded and
		// linked replaced onto sess's predecessor chain under Registry.mu.
		_ = replaced.CloseWithCode(CloseCodeReplaced, "session_replaced")
	}
	h.recordSessionGauge(ctx)

	// Stamp devices.last_seen_at (and version) BEFORE writing ReadyFrame so
	// clients or API callers polling GET /api/v1/devices immediately after ready
	// never observe a stale or NULL last_seen_at. Uses the request ctx so
	// connect-time cancellation aborts the DB write cleanly.
	h.touchDeviceLastSeen(ctx, sess, true)

	ready := ReadyFrame{
		Type:             "ready",
		SessionID:        sessionID,
		DeviceID:         verified.DeviceID,
		AccountID:        verified.AccountID,
		Replica:          h.replica,
		MaxStreams:       h.maxStreams,
		MaxBodyBytes:     h.maxBodyBytes,
		KeepAliveSeconds: int(h.keepAliveInterval / time.Second),
	}
	readyCtx, cancelReady := context.WithTimeout(ctx, h.handshakeTimeout)
	err = writeJSONFrame(readyCtx, ws, ready)
	cancelReady()
	if err != nil {
		removed := h.sessions.RemoveIfMatch(sess.DeviceID(), sess.ID())
		h.recordSessionGauge(ctx)
		if removed {
			h.logEvent(ctx, slog.LevelWarn, verified.AccountID, verified.DeviceID, "handshake_failed", "ready_write_failed")
			_ = sess.CloseWithCode(CloseCodeUnauthorized, "handshake_failed")
			h.releasePredecessorChainOffline(context.WithoutCancel(ctx), sess, "disconnected", "ready_write_failed")
		}
		return
	}

	// Lift handshake read cap before handing the connection to yamux.
	ws.SetReadLimit(-1)

	connCtx, cancelConn := context.WithCancel(context.Background())
	netConn := websocket.NetConn(connCtx, ws, websocket.MessageBinary)
	ymx, err := yamux.Client(netConn, h.yamuxConfig())
	if err != nil {
		cancelConn()
		removed := h.sessions.RemoveIfMatch(sess.DeviceID(), sess.ID())
		h.recordSessionGauge(ctx)
		if removed {
			h.logEvent(ctx, slog.LevelError, verified.AccountID, verified.DeviceID, "yamux_failed", "yamux_init_failed")
			_ = sess.CloseWithCode(websocket.StatusInternalError, "yamux_init_failed")
			h.releasePredecessorChainOffline(context.WithoutCancel(ctx), sess, "disconnected", "yamux_init_failed")
		}
		return
	}
	if !sess.activate(ymx, cancelConn) {
		removed := h.sessions.RemoveIfMatch(sess.DeviceID(), sess.ID())
		h.recordSessionGauge(ctx)
		if removed {
			h.releasePredecessorChainOffline(context.WithoutCancel(ctx), sess, "disconnected", "activation_aborted")
		}
		return
	}

	if !h.announceOnline(ctx, sess) {
		removed := h.sessions.RemoveIfMatch(sess.DeviceID(), sess.ID())
		h.recordSessionGauge(context.WithoutCancel(ctx))
		if removed {
			_ = sess.Close()
			h.releasePredecessorChainOffline(context.WithoutCancel(ctx), sess, "disconnected", "closed_before_online")
		}
		return
	}

	defer func() {
		removed := h.sessions.RemoveIfMatch(sess.DeviceID(), sess.ID())
		_ = sess.Close()
		bgCtx := context.WithoutCancel(ctx)
		if removed && !sess.isSuperseded() && !sess.isEvicted() {
			h.recordSessionGauge(bgCtx)
			h.announceOfflineIfOnline(bgCtx, sess, "disconnected", "session_closed")
		} else if !sess.isEvicted() {
			h.endSessionMetrics(bgCtx, sess, "disconnected", "session_replaced")
		}
	}()

	h.serveSession(connCtx, r.Context(), sess)
}

func (h *Hub) performHandshake(
	ctx context.Context,
	ws *websocket.Conn,
	verifier ChallengeVerifier,
	serverName string,
) (authdevices.VerifiedDevice, AuthFrame, websocket.StatusCode, string, bool) {
	var zeroDev authdevices.VerifiedDevice
	var zeroAuth AuthFrame

	ws.SetReadLimit(maxHandshakeBytes)

	nonce, err := h.nonceGen()
	if err != nil || len(nonce) != authdevices.NonceSize {
		return zeroDev, zeroAuth, websocket.StatusInternalError, "nonce_generation_failed", false
	}

	challenge := ChallengeFrame{
		Type:       "challenge",
		Protocol:   Subprotocol,
		Nonce:      base64.StdEncoding.EncodeToString(nonce),
		ServerName: serverName,
	}
	writeCtx, cancelWrite := context.WithTimeout(ctx, h.handshakeTimeout)
	err = writeJSONFrame(writeCtx, ws, challenge)
	cancelWrite()
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return zeroDev, zeroAuth, CloseCodeUnauthorized, "handshake_timeout", false
		}
		return zeroDev, zeroAuth, CloseCodeUnauthorized, "challenge_write_failed", false
	}

	type readResult struct {
		raw []byte
		err error
	}
	readCh := make(chan readResult, 1)
	go func() {
		_, data, rerr := ws.Read(ctx)
		readCh <- readResult{raw: data, err: rerr}
	}()

	timer := time.NewTimer(h.handshakeTimeout)
	defer timer.Stop()

	var raw []byte
	select {
	case res := <-readCh:
		if res.err != nil {
			return zeroDev, zeroAuth, CloseCodeUnauthorized, "auth_read_failed", false
		}
		raw = res.raw
	case <-timer.C:
		// Close while the connection is still live so the peer receives a clean
		// WebSocket 4401 close frame instead of a raw TCP abort from ctx cancel.
		closeDone := make(chan struct{})
		go func() {
			defer close(closeDone)
			_ = ws.Close(CloseCodeUnauthorized, "handshake_timeout")
		}()
		select {
		case <-closeDone:
		case <-time.After(h.closeGrace):
			_ = ws.CloseNow()
			<-closeDone
		}
		select {
		case <-readCh:
		case <-time.After(h.closeGrace):
			_ = ws.CloseNow()
			<-readCh
		}
		return zeroDev, zeroAuth, 0, "handshake_timeout", false
	case <-ctx.Done():
		_ = ws.CloseNow()
		<-readCh
		return zeroDev, zeroAuth, 0, "handshake_canceled", false
	}

	hsCtx, cancel := context.WithTimeout(ctx, h.handshakeTimeout)
	defer cancel()

	var frame AuthFrame
	if err := json.Unmarshal(raw, &frame); err != nil {
		return zeroDev, zeroAuth, CloseCodeUnauthorized, authdevices.CodeInvalidSignature, false
	}
	if strings.TrimSpace(frame.Type) != "auth" {
		return zeroDev, zeroAuth, CloseCodeUnauthorized, authdevices.CodeInvalidSignature, false
	}
	frame.DeviceID = strings.TrimSpace(frame.DeviceID)
	if frame.DeviceID == "" {
		return zeroDev, zeroAuth, CloseCodeUnauthorized, authdevices.CodeInvalidSignature, false
	}

	sigBytes, err := decodeBase64Flexible(frame.Signature)
	if err != nil {
		return zeroDev, zeroAuth, CloseCodeUnauthorized, authdevices.CodeInvalidSignature, false
	}

	verified, err := verifier.Verify(hsCtx, nonce, frame.DeviceID, serverName, sigBytes)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(hsCtx.Err(), context.DeadlineExceeded) {
			return zeroDev, zeroAuth, CloseCodeUnauthorized, "handshake_timeout", false
		}
		reason := authdevices.ChallengeReasonCode(err)
		if reason == "" {
			reason = authdevices.CodeInvalidSignature
		}
		return zeroDev, zeroAuth, CloseCodeUnauthorized, reason, false
	}

	return verified, frame, 0, "", true
}

func (h *Hub) serveSession(connCtx, reqCtx context.Context, sess *Session) {
	ymx := sess.getYamux()
	if ymx == nil {
		return
	}
	// Cancel session cleanly if the underlying HTTP request context is canceled.
	stopReqWatch := make(chan struct{})
	hbCtx, cancelHB := context.WithCancel(connCtx)
	var bgWG sync.WaitGroup
	bgWG.Add(1)
	go func() {
		defer bgWG.Done()
		select {
		case <-reqCtx.Done():
			_ = sess.CloseWithCode(websocket.StatusGoingAway, "request_canceled")
		case <-ymx.CloseChan():
		case <-stopReqWatch:
		}
	}()

	if h.touchLastSeenInterval > 0 {
		bgWG.Add(1)
		go func() {
			defer bgWG.Done()
			ticker := time.NewTicker(h.touchLastSeenInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					if ymx.IsClosed() || sess.closed.Load() || h.isClosed() || hbCtx.Err() != nil || reqCtx.Err() != nil {
						return
					}
					h.touchDeviceLastSeen(hbCtx, sess, false)
				case <-reqCtx.Done():
					return
				case <-hbCtx.Done():
					return
				case <-ymx.CloseChan():
					return
				case <-stopReqWatch:
					return
				}
			}
		}()
	}

	defer func() {
		cancelHB()
		close(stopReqWatch)
		bgWG.Wait()
	}()

	for {
		stream, err := ymx.AcceptStream()
		if err != nil {
			return
		}
		handler := h.getSyncStreamHandler()
		if handler == nil {
			_ = stream.Close()
			continue
		}
		go handler(connCtx, sess, stream)
	}
}

// Run subscribes to device.revoked events on the configured ports.Bus and
// evicts revoked device sessions until ctx is canceled. Intended for use as
// an app.RoleRunner on app.RoleHub.
func (h *Hub) Run(ctx context.Context) error {
	bus := h.resolveBus()
	if bus == nil {
		if h.busLookup == nil {
			<-ctx.Done()
			return nil
		}
		ticker := time.NewTicker(25 * time.Millisecond)
		defer ticker.Stop()
		for bus == nil {
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				bus = h.resolveBus()
			}
		}
	}
	sub, err := bus.Subscribe(ctx, string(gen.EventTypeDeviceRevoked))
	if err != nil {
		return fmt.Errorf("tunnel/hub: subscribe %s: %w", gen.EventTypeDeviceRevoked, err)
	}
	defer func() { _ = sub.Unsubscribe() }()

	for {
		select {
		case <-ctx.Done():
			return nil
		case msg, ok := <-sub.Messages():
			if !ok {
				return nil
			}
			h.handleDeviceRevokedMessage(ctx, msg.Payload)
		}
	}
}

func (h *Hub) handleDeviceRevokedMessage(ctx context.Context, payload []byte) {
	accountID, deviceID, ok := decodeDeviceRevokedPayload(payload)
	if !ok || deviceID == "" {
		h.logEvent(ctx, slog.LevelWarn, "", "", "revocation_ignored", "malformed_event")
		return
	}
	if accountID != "" {
		h.EvictAccountDevice(ctx, accountID, deviceID, CloseCodeUnauthorized, authdevices.CodeDeviceRevoked)
		return
	}
	h.EvictDevice(ctx, deviceID, CloseCodeUnauthorized, authdevices.CodeDeviceRevoked)
}

// EvictDevice removes and closes any active session for deviceID with the given
// WebSocket close code and reason, updating telemetry and publishing offline
// presence. Returns true if an active session was evicted.
func (h *Hub) EvictDevice(ctx context.Context, deviceID string, code websocket.StatusCode, reason string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, ok := h.sessions.RemoveDevice(strings.TrimSpace(deviceID))
	if !ok || sess == nil {
		return false
	}
	h.finalizeEviction(ctx, sess, code, reason)
	return true
}

// EvictAccountDevice enforces strict tenant isolation: it evicts deviceID only
// when the active session belongs to accountID.
func (h *Hub) EvictAccountDevice(ctx context.Context, accountID, deviceID string, code websocket.StatusCode, reason string) bool {
	if ctx == nil {
		ctx = context.Background()
	}
	sess, ok := h.sessions.RemoveAccountDevice(strings.TrimSpace(accountID), strings.TrimSpace(deviceID))
	if !ok || sess == nil {
		return false
	}
	h.finalizeEviction(ctx, sess, code, reason)
	return true
}

// EvictOutdatedSessions implements the CR-009 CAP-UPDATE-GATE live eviction
// hook: it evicts every active session on platform whose reported client
// version is strictly below minSupportedVersion, closing each WebSocket with
// close code 4426 (HUGO_FORCE_UPDATE_REQUIRED). Returns the number of evicted
// sessions.
func (h *Hub) EvictOutdatedSessions(ctx context.Context, platform prodcap.Platform, minSupportedVersion string) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if !platform.Valid() {
		return 0, fmt.Errorf("%w: invalid platform %q", ports.ErrInvalidInput, platform)
	}
	minSupportedVersion = normalizePolicyVersion(minSupportedVersion)
	if minSupportedVersion == "" {
		return 0, fmt.Errorf("%w: min_supported_version is required", ports.ErrInvalidInput)
	}
	if _, err := prodcap.CompareVersions(minSupportedVersion, minSupportedVersion); err != nil {
		return 0, err
	}

	evicted := h.sessions.RemoveMatching(func(info SessionInfo) bool {
		if info.Platform != platform {
			return false
		}
		ver := normalizePolicyVersion(info.Version)
		if ver == "" {
			return true
		}
		cmp, err := prodcap.CompareVersions(ver, minSupportedVersion)
		if err != nil {
			return true
		}
		return cmp < 0
	})
	var wg sync.WaitGroup
	for _, sess := range evicted {
		wg.Add(1)
		go func(s *Session) {
			defer wg.Done()
			h.finalizeEviction(ctx, s, CloseCodeForceUpdate, CodeForceUpdateRequired)
		}(sess)
	}
	wg.Wait()
	return len(evicted), nil
}

// EvictMatching removes and closes every active session matching predicate with
// code and reason, returning the number of sessions evicted.
func (h *Hub) EvictMatching(ctx context.Context, match func(SessionInfo) bool, code websocket.StatusCode, reason string) int {
	if ctx == nil {
		ctx = context.Background()
	}
	evicted := h.sessions.RemoveMatching(match)
	for _, sess := range evicted {
		h.finalizeEviction(ctx, sess, code, reason)
	}
	return len(evicted)
}

func (h *Hub) finalizeEviction(ctx context.Context, sess *Session, code websocket.StatusCode, reason string) {
	if h.tracer != nil {
		var span trace.Span
		ctx, span = h.tracer.Start(ctx, "tunnel.hub.evict")
		defer span.End()
		span.SetAttributes(attribute.String("reason", reason))
	}
	sess.markEvicted()
	_ = sess.CloseWithCode(code, reason)
	bgCtx := context.WithoutCancel(ctx)
	h.recordSessionGauge(bgCtx)

	sess.eventMu.Lock()
	if sess.announcedOnline && !sess.announcedOffline {
		sess.announcedOffline = true
		h.endSessionMetrics(bgCtx, sess, "evicted", reason)
		h.publishPresence(bgCtx, sess, false)
		h.logEvent(bgCtx, slog.LevelInfo, sess.AccountID(), sess.DeviceID(), "evicted", reason)
		h.invokeRemovedHook(bgCtx, sess.Snapshot())
		sess.eventMu.Unlock()
		return
	}
	// Session was evicted before announcing online: mark announcedOffline so a
	// racing ServeHTTP goroutine skips online emission, then walk its
	// atomically-linked predecessor chain (if not superseded) to emit offline
	// presence + OnSessionRemoved for any previously-online ancestor once.
	sess.announcedOffline = true
	sess.eventMu.Unlock()

	if !sess.isSuperseded() {
		h.releasePredecessorChainOffline(bgCtx, sess, "evicted", reason)
	}
}

func (h *Hub) announceOnline(ctx context.Context, sess *Session) bool {
	h.recordSessionGauge(ctx)
	sess.eventMu.Lock()
	if sess.closed.Load() || sess.isEvicted() || sess.isSuperseded() || sess.announcedOffline {
		sess.eventMu.Unlock()
		return false
	}
	sess.announcedOnline = true
	h.beginSessionMetrics(ctx, sess)
	sess.clearPredecessorChain()
	h.publishPresence(ctx, sess, true)
	h.logEvent(ctx, slog.LevelInfo, sess.AccountID(), sess.DeviceID(), "connected", "session_registered")
	h.invokeRegisteredHook(ctx, sess.Snapshot())
	sess.eventMu.Unlock()
	return true
}

func (h *Hub) announceOfflineIfOnline(ctx context.Context, sess *Session, outcome, reason string) bool {
	if sess == nil {
		return false
	}
	sess.eventMu.Lock()
	defer sess.eventMu.Unlock()
	if !sess.announcedOnline || sess.announcedOffline {
		return false
	}
	sess.announcedOffline = true
	h.endSessionMetrics(ctx, sess, outcome, reason)
	h.publishPresence(ctx, sess, false)
	h.logEvent(ctx, slog.LevelInfo, sess.AccountID(), sess.DeviceID(), outcome, reason)
	h.invokeRemovedHook(ctx, sess.Snapshot())
	return true
}

func (h *Hub) beginSessionMetrics(ctx context.Context, sess *Session) {
	if h == nil || sess == nil {
		return
	}
	if sess.metricActive.CompareAndSwap(false, true) {
		h.sessionsActive.Add(ctx, 1, attribute.String("endpoint_kind", tunnelEndpointKind(sess)))
	}
}

func (h *Hub) endSessionMetrics(ctx context.Context, sess *Session, outcome, reason string) {
	if h == nil || sess == nil {
		return
	}
	if !sess.metricActive.CompareAndSwap(true, false) {
		return
	}
	epKind := tunnelEndpointKind(sess)
	h.sessionsActive.Add(ctx, -1, attribute.String("endpoint_kind", epKind))
	durSec := h.clock.Now().UTC().Sub(sess.ConnectedAt()).Seconds()
	if durSec < 0 {
		durSec = 0
	}
	sessOutcome := "normal"
	switch outcome {
	case "evicted":
		sessOutcome = "evicted"
	default:
		if strings.Contains(reason, "timeout") {
			sessOutcome = "timeout"
		} else if strings.Contains(reason, "fail") || strings.Contains(reason, "error") {
			sessOutcome = "error"
			h.runtimeErrors.Add(ctx, 1,
				attribute.String("component", "hub"),
				attribute.String("error_kind", "connection"),
			)
		}
	}
	h.sessionsDuration.Record(ctx, durSec,
		attribute.String("endpoint_kind", epKind),
		attribute.String("outcome", sessOutcome),
	)
}

func tunnelEndpointKind(sess *Session) string {
	if sess == nil {
		return "hugod"
	}
	if strings.EqualFold(strings.TrimSpace(sess.deviceKind), "companion") {
		return "companion"
	}
	switch strings.ToLower(strings.TrimSpace(string(sess.Platform()))) {
	case "ios", "android":
		return "mobile"
	case "macos", "windows", "desktop":
		return "desktop"
	case "companion":
		return "companion"
	default:
		return "hugod"
	}
}

// releasePredecessorChainOffline walks sess's atomically-linked predecessor
// chain, detaching each link via Swap(nil) so at most one goroutine ever
// inspects any link, and emits offline presence + OnSessionRemoved once for
// the newest ancestor that had previously announced online.
func (h *Hub) releasePredecessorChainOffline(ctx context.Context, sess *Session, outcome, reason string) {
	if sess == nil {
		return
	}
	for cur := sess.detachPredecessor(); cur != nil; cur = cur.detachPredecessor() {
		if h.announceOfflineIfOnline(ctx, cur, outcome, reason) {
			return
		}
	}
}

// Close shuts down the hub, refusing new upgrades and gracefully closing every
// active device session. Safe to call multiple times.
func (h *Hub) Close() error {
	h.lifecycleMu.Lock()
	if h.closed {
		h.lifecycleMu.Unlock()
		return nil
	}
	h.closed = true
	drained := h.sessions.DrainAll()
	h.lifecycleMu.Unlock()

	bgCtx := context.Background()
	var wg sync.WaitGroup
	for _, sess := range drained {
		wg.Add(1)
		go func(s *Session) {
			defer wg.Done()
			h.finalizeEviction(bgCtx, s, websocket.StatusGoingAway, "hub_shutdown")
		}(sess)
	}
	wg.Wait()
	h.recordSessionGauge(bgCtx)
	return nil
}

func (h *Hub) isClosed() bool {
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()
	return h.closed
}

func (h *Hub) registerSession(sess *Session) (replaced *Session, ok bool) {
	h.lifecycleMu.Lock()
	defer h.lifecycleMu.Unlock()
	if h.closed {
		return nil, false
	}
	return h.sessions.Register(sess), true
}

func (h *Hub) yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	cfg.EnableKeepAlive = true
	cfg.KeepAliveInterval = h.keepAliveInterval
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.StreamOpenTimeout = 30 * time.Second
	cfg.LogOutput = io.Discard
	return cfg
}

func (h *Hub) resolveVerifier() ChallengeVerifier {
	h.hooksMu.RLock()
	v := h.verifier
	lookup := h.verifierLookup
	h.hooksMu.RUnlock()
	if v != nil {
		return v
	}
	if lookup != nil {
		return lookup()
	}
	return nil
}

func (h *Hub) resolveDeviceToucher() DeviceToucher {
	h.hooksMu.RLock()
	t := h.deviceToucher
	lookup := h.deviceToucherLookup
	h.hooksMu.RUnlock()
	if t != nil {
		return t
	}
	if lookup != nil {
		return lookup()
	}
	return nil
}

func (h *Hub) touchDeviceLastSeen(ctx context.Context, sess *Session, force bool) {
	if h == nil || sess == nil || h.isClosed() || sess.closed.Load() {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	// Preserve monotonic clock reading on RealClock by keeping rawNow for
	// elapsed-interval comparisons while passing UTC to TouchLastSeen.
	rawNow := h.clock.Now()
	if !force && h.touchLastSeenInterval > 0 {
		if prev := sess.lastTouched.Load(); prev != nil {
			delta := rawNow.Sub(*prev)
			// Allow 50% slack so monotonic ticker jitter never drops a
			// scheduled heartbeat, and never stall if wall clock steps backward.
			if delta >= 0 && delta < h.touchLastSeenInterval/2 {
				return
			}
		}
	}
	toucher := h.resolveDeviceToucher()
	if toucher == nil {
		return
	}
	touchCtx, cancel := context.WithTimeout(ports.WithAccount(ctx, sess.AccountID()), touchLastSeenTimeout)
	defer cancel()

	var verPtr *string
	if v := strings.TrimSpace(sess.Version()); v != "" {
		verPtr = &v
	}
	err := toucher.TouchLastSeen(touchCtx, sess.DeviceID(), rawNow.UTC(), verPtr)
	if err == nil {
		stamped := rawNow
		sess.lastTouched.Store(&stamped)
		return
	}
	// Never emit spurious WARN/ERROR logs on normal disconnect, shutdown, or
	// concurrent device revocation.
	if h.isClosed() || sess.closed.Load() || ctx.Err() != nil ||
		errors.Is(err, context.Canceled) || errors.Is(err, ports.ErrNotFound) {
		return
	}
	h.logEvent(ctx, slog.LevelWarn, sess.AccountID(), sess.DeviceID(), "touch_last_seen_failed", "db_error")
}

func (h *Hub) resolveVersionGate() VersionGate {
	h.hooksMu.RLock()
	g := h.versionGate
	lookup := h.versionGateLookup
	h.hooksMu.RUnlock()
	if g != nil {
		return g
	}
	if lookup != nil {
		return lookup()
	}
	return nil
}

func (h *Hub) getSyncStreamHandler() SyncStreamHandler {
	h.hooksMu.RLock()
	fn := h.syncStreamHandler
	h.hooksMu.RUnlock()
	return fn
}

func (h *Hub) invokeRegisteredHook(ctx context.Context, info SessionInfo) {
	h.hooksMu.RLock()
	fn := h.onRegistered
	h.hooksMu.RUnlock()
	if fn != nil {
		fn(ctx, info)
	}
}

func (h *Hub) invokeRemovedHook(ctx context.Context, info SessionInfo) {
	h.hooksMu.RLock()
	fn := h.onRemoved
	h.hooksMu.RUnlock()
	if fn != nil {
		fn(ctx, info)
	}
}

func (h *Hub) resolveBus() ports.Bus {
	if h.bus != nil {
		return h.bus
	}
	if h.busLookup != nil {
		return h.busLookup()
	}
	return nil
}

func (h *Hub) checkVersionGate(ctx context.Context, platform prodcap.Platform, clientVersion string) (bool, prodcap.ClientVersionEvaluation) {
	gate := h.resolveVersionGate()
	if gate == nil {
		return false, prodcap.ClientVersionEvaluation{}
	}
	eval, err := gate.Evaluate(ctx, platform, clientVersion)
	if err != nil {
		if errors.Is(err, ports.ErrInvalidInput) {
			// Fail closed when version enforcement is enabled and the client
			// supplies a malformed/unparseable version string so outdated
			// clients cannot bypass the CR-009 update gate.
			h.logEvent(ctx, slog.LevelWarn, "", "", "force_update_required", "invalid_client_version")
			if eval.Platform == "" {
				eval.Platform = platform
			}
			if eval.ClientVersion == "" {
				eval.ClientVersion = clientVersion
			}
			eval.Status = prodcap.VersionUpdateRequired
			eval.ForceUpdate = true
			return true, eval
		}
		// Log transient store lookup errors; custom VersionGate implementations
		// from CAP-UPDATE-GATE may control strict failure behavior directly.
		h.logEvent(ctx, slog.LevelWarn, "", "", "version_gate_error", "evaluation_error")
		return false, prodcap.ClientVersionEvaluation{}
	}
	if eval.Status == prodcap.VersionUpdateRequired && eval.ForceUpdate {
		return true, eval
	}
	return false, eval
}

func (h *Hub) recordSessionGauge(ctx context.Context) {
	count := int64(h.sessions.Count())
	h.sessionsGauge.Record(ctx, count, attribute.String("replica", h.replica))
}

func (h *Hub) publishPresence(ctx context.Context, sess *Session, online bool) {
	bus := h.resolveBus()
	if bus == nil || sess == nil {
		return
	}
	state := "offline"
	if online {
		state = "online"
	}
	targets := sess.BotIDs()
	if len(targets) == 0 {
		// Ensure bot.presence is always emitted on device connect/disconnect even
		// when a device has not yet announced individual bot IDs.
		targets = []string{sess.DeviceID()}
	}
	now := h.clock.Now().UTC()
	for _, botID := range targets {
		env := gen.EventEnvelope{
			Type:      string(gen.EventTypeBotPresence),
			AccountID: sess.AccountID(),
			DeviceID:  sess.DeviceID(),
			BotID:     botID,
			Seq:       h.eventSeq.Add(1),
			At:        now,
		}
		evt := gen.BotPresenceEvent{
			BotID:    botID,
			Online:   online,
			DeviceID: sess.DeviceID(),
			State:    state,
		}
		payload, err := gen.EncodeEventEnvelope(env, evt)
		if err != nil {
			h.logEvent(ctx, slog.LevelWarn, sess.AccountID(), sess.DeviceID(), "presence_encode_error", "encode_failed")
			continue
		}
		if err := bus.Publish(ctx, string(gen.EventTypeBotPresence), payload); err != nil {
			h.logEvent(ctx, slog.LevelWarn, sess.AccountID(), sess.DeviceID(), "presence_publish_error", "bus_publish_failed")
		}
	}
}

func (h *Hub) effectiveServerName(r *http.Request) string {
	if h.serverName != "" {
		return h.serverName
	}
	if r != nil {
		if host := normalizeServerName(r.Host); host != "" {
			return host
		}
		if r.URL != nil {
			if host := normalizeServerName(r.URL.Host); host != "" {
				return host
			}
		}
	}
	return "hugo-cloud-hub"
}

func (h *Hub) logEvent(ctx context.Context, level slog.Level, accountID, deviceID, outcome, reason string) {
	if h.logger == nil {
		return
	}
	if h.tracer != nil && level >= slog.LevelError {
		if span := trace.SpanFromContext(ctx); span != nil {
			span.SetStatus(codes.Error, reason)
		}
	}
	h.logger.Log(ctx, level, "tun.tun_hub",
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("device_id", deviceID),
		slog.String("outcome", outcome),
		slog.String("reason", reason),
	)
}

// WireApp wires the tunnel hub into hugo-cloud for RoleHub via the append-only
// cmd/hugo-cloud/wire.go composition root.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleHub {
		return
	}

	var (
		sessionsGauge    telemetry.Int64Gauge
		sessionsActive   telemetry.Int64UpDownCounter
		sessionsDuration telemetry.Float64Histogram
		runtimeErrors    telemetry.Int64Counter
		tracerProvider   trace.TracerProvider
	)
	if a.Telemetry != nil {
		if a.Telemetry.Instruments != nil {
			sessionsGauge = a.Telemetry.Instruments.TunnelSessions
			sessionsActive = a.Telemetry.Instruments.SessionsActive
			sessionsDuration = a.Telemetry.Instruments.SessionsDuration
			runtimeErrors = a.Telemetry.Instruments.RuntimeErrors
		}
		tracerProvider = a.Telemetry.TracerProvider
	}

	// Never bind the tunnel challenge server_name to web HUGO_BASE_URL
	// (app.<zone>). Prefer an explicit tunnel/API host override resolved from
	// a.Secrets (including --env-file / HUGO_ENV_FILE / config/<env>.env); when
	// unset, leave Config.ServerName empty so effectiveServerName uses the
	// incoming HTTP request Host header (e.g. api.<zone> or hugo.localtest.me).
	wireCtx := context.Background()
	serverName := resolveHubServerName(wireCtx, a.Secrets)
	replica := hubConfigValue(wireCtx, a.Secrets, "HOSTNAME")
	if replica == "" {
		replica = a.Config.ServiceName
	}

	// RoleHub.UsesPostgres() is false in app.Config so corestore.WireApp,
	// prodcapstore.WireCloud, and authdevices.WireApp return early. When a
	// plain DSN or Secret Manager reference (via a.Config.DatabaseURL,
	// a.Secrets HUGO_HUB_DATABASE_URL / DATABASE_URL, or HUGO_SECRET_IDS_JSON)
	// is configured for RoleHub, open a lazy store (zero eager DB I/O at
	// startup) and register devices.verifier + client_version_policies on
	// a.Repos. Transient GSM resolution failures (such as IAM propagation
	// delay after terraform apply) retry on subsequent lookups bounded by
	// hubSecretRetryInterval so the pod self-heals without restart.
	var (
		lazyWireMu          sync.Mutex
		lastLazyWireAttempt time.Time
	)
	clockNow := func() time.Time {
		if a.Clock != nil {
			return a.Clock.Now()
		}
		return time.Now()
	}
	ensureHubLazyStores := func() {
		if a.Repos == nil {
			return
		}
		if _, ok := a.Repos.Lookup("devices.verifier"); ok {
			return
		}
		if _, ok := a.Repos.Lookup("core.store"); ok {
			return
		}
		lazyWireMu.Lock()
		defer lazyWireMu.Unlock()
		if _, ok := a.Repos.Lookup("devices.verifier"); ok {
			return
		}
		if _, ok := a.Repos.Lookup("core.store"); ok {
			return
		}
		if !lastLazyWireAttempt.IsZero() && clockNow().Sub(lastLazyWireAttempt) < hubSecretRetryInterval {
			return
		}
		wireHubLazyStores(wireCtx, a)
		lastLazyWireAttempt = clockNow()
	}
	ensureHubLazyStores()

	var (
		derivedMu       sync.Mutex
		derivedCore     *corestore.Store
		derivedVerifier ChallengeVerifier
		derivedPolStore prodcap.VersionPolicyStore
		derivedToucher  DeviceToucher
	)
	deriveFromCoreStore := func() (ChallengeVerifier, prodcap.VersionPolicyStore, DeviceToucher) {
		if a.Repos == nil {
			return nil, nil, nil
		}
		rawCore, ok := a.Repos.Lookup("core.store")
		if !ok {
			return nil, nil, nil
		}
		cs, ok := rawCore.(*corestore.Store)
		if !ok || cs == nil || cs.DB() == nil {
			return nil, nil, nil
		}
		derivedMu.Lock()
		defer derivedMu.Unlock()
		if derivedCore == cs && derivedVerifier != nil {
			return derivedVerifier, derivedPolStore, derivedToucher
		}
		v := authdevices.NewVerifier(authdevices.NewGORMDeviceLookup(cs.DB()), a.Logger)
		if a.Telemetry != nil && a.Telemetry.Instruments != nil {
			v.WithAuthDecisions(a.Telemetry.Instruments.AuthDecisions)
		}
		pcDialect := prodcapstore.DialectPostgres
		devDialect := devicesstore.DialectPostgres
		if cs.Dialect() == corestore.DialectSQLite {
			pcDialect = prodcapstore.DialectSQLite
			devDialect = devicesstore.DialectSQLite
		}
		var polStore prodcap.VersionPolicyStore
		if pcs, err := prodcapstore.NewFromGORM(cs.DB(), pcDialect, prodcapstore.WithLogger(a.Logger), prodcapstore.WithClock(a.Clock)); err == nil {
			polStore = pcs.ClientVersionPolicies()
		}
		var toucher DeviceToucher
		if ds, err := devicesstore.NewStore(cs.DB(), devDialect, devicesstore.WithLogger(slog.New(slog.DiscardHandler)), devicesstore.WithClock(a.Clock)); err == nil {
			toucher = ds.Devices
		}
		derivedCore = cs
		derivedVerifier = v
		derivedPolStore = polStore
		derivedToucher = toucher
		return v, polStore, toucher
	}

	h := New(Config{
		VerifierLookup: func() ChallengeVerifier {
			if a.Repos == nil {
				return nil
			}
			if raw, ok := a.Repos.Lookup("devices.verifier"); ok {
				if v, ok := raw.(ChallengeVerifier); ok && v != nil {
					return v
				}
			}
			ensureHubLazyStores()
			if raw, ok := a.Repos.Lookup("devices.verifier"); ok {
				if v, ok := raw.(ChallengeVerifier); ok && v != nil {
					return v
				}
			}
			v, _, _ := deriveFromCoreStore()
			return v
		},
		DeviceToucherLookup: func() DeviceToucher {
			if a.Repos == nil {
				return nil
			}
			if raw, ok := a.Repos.Lookup(RepoNameDeviceToucher); ok {
				if t, ok := raw.(DeviceToucher); ok && t != nil {
					return t
				}
			}
			ensureHubLazyStores()
			if raw, ok := a.Repos.Lookup(RepoNameDeviceToucher); ok {
				if t, ok := raw.(DeviceToucher); ok && t != nil {
					return t
				}
			}
			_, _, t := deriveFromCoreStore()
			return t
		},
		VersionGateLookup: func() VersionGate {
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup(RepoNameVersionGate); ok {
					if g, ok := raw.(VersionGate); ok && g != nil {
						return g
					}
				}
				if parseBoolConfig(hubConfigValue(context.Background(), a.Secrets, "HUGO_ENFORCE_CLIENT_VERSION")) {
					ensureHubLazyStores()
					for _, key := range []string{prodcapstore.RepoNameClientVersionPolicies, "prodcap.client_version_policies"} {
						if raw, ok := a.Repos.Lookup(key); ok {
							if store, ok := raw.(prodcap.VersionPolicyStore); ok && store != nil {
								return VersionPolicyGate{Store: store}
							}
						}
					}
					if _, polStore, _ := deriveFromCoreStore(); polStore != nil {
						return VersionPolicyGate{Store: polStore}
					}
				}
			}
			return nil
		},
		BusLookup: func() ports.Bus {
			if a.Bus != nil {
				return a.Bus
			}
			if a.Repos != nil {
				if raw, ok := a.Repos.Lookup("bus"); ok {
					if b, ok := raw.(ports.Bus); ok && b != nil {
						return b
					}
				}
			}
			return nil
		},
		Clock:            a.Clock,
		Logger:           a.Logger,
		TracerProvider:   tracerProvider,
		SessionsGauge:    sessionsGauge,
		SessionsActive:   sessionsActive,
		SessionsDuration: sessionsDuration,
		RuntimeErrors:    runtimeErrors,
		ServerName:       serverName,
		ReplicaID:        replica,
	})

	a.HubHandler = h
	if a.Repos != nil {
		a.Repos.Register(RepoNameHub, h)
		a.Repos.Register(RepoNameSessions, h.Sessions())
	}
	a.AddRoleRunner(app.RoleHub, h.Run)
	a.AddCloser(func(context.Context) error {
		return h.Close()
	})
}

// hubConfigValue resolves a non-GSM configuration value for RoleHub through
// a.Secrets (`env:<key>`, honoring --env-file, HUGO_ENV_FILE, config/<env>.env,
// and injected lookupEnv stores without leaking host os.Getenv past an
// injected store). It falls back to os.Getenv ONLY when secrets is nil.
func hubConfigValue(ctx context.Context, secrets ports.Secrets, key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if secrets != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if val, err := secrets.Get(ctx, string(ports.SecretSchemeEnv)+":"+key); err == nil {
			return strings.TrimSpace(val)
		}
		return ""
	}
	return strings.TrimSpace(os.Getenv(key))
}

func resolveHubServerName(ctx context.Context, secrets ports.Secrets) string {
	for _, key := range []string{"HUGO_TUNNEL_SERVER_NAME", "HUGO_API_BASE_URL", "HUGO_API_URL"} {
		if v := normalizeServerName(hubConfigValue(ctx, secrets, key)); v != "" {
			return v
		}
	}
	return ""
}

const (
	hubSecretResolveTimeout = 5 * time.Second
	hubSecretRetryInterval  = 10 * time.Second
)

func wireHubLazyStores(ctx context.Context, a *app.App) {
	if a == nil || a.Repos == nil {
		return
	}
	if _, hasVerifier := a.Repos.Lookup("devices.verifier"); hasVerifier {
		return
	}
	if _, hasCore := a.Repos.Lookup("core.store"); hasCore {
		return
	}

	dsn := strings.TrimSpace(a.Config.DatabaseURL)
	if dsn == "" {
		dsn = hubConfigValue(ctx, a.Secrets, "HUGO_HUB_DATABASE_URL")
	}
	if dsn == "" {
		dsn = hubConfigValue(ctx, a.Secrets, "DATABASE_URL")
	}
	if strings.HasPrefix(strings.ToLower(dsn), "gsm:") {
		resolved, err := resolveHubGSMDatabaseURL(ctx, a.Secrets, dsn)
		if err != nil {
			logHubWireSkipped(a.Logger, "gsm_resolve_failed")
			return
		}
		dsn = resolved
	} else if dsn == "" && a.Secrets != nil {
		if refs := hubGSMDatabaseRefs(a.Config); len(refs) > 0 {
			resolved, err := resolveHubGSMDatabaseURL(ctx, a.Secrets, refs...)
			if err != nil {
				logHubWireSkipped(a.Logger, "gsm_resolve_failed")
				return
			}
			dsn = resolved
		}
	}
	if dsn == "" || strings.HasPrefix(strings.ToLower(dsn), "gsm:") {
		return
	}

	coreDialect, pcDialect, devDialect := detectHubStoreDialects(dsn)
	cs, err := corestore.OpenLazy(context.Background(), corestore.Config{
		Dialect: coreDialect,
		DSN:     dsn,
		Logger:  a.Logger,
		Clock:   a.Clock,
	})
	if err != nil {
		logHubWireSkipped(a.Logger, "open_lazy_failed")
		return
	}
	a.AddCloser(func(context.Context) error { return cs.Close() })
	a.Repos.Register("core.store", cs)
	v := authdevices.NewVerifier(authdevices.NewGORMDeviceLookup(cs.DB()), a.Logger)
	if a.Telemetry != nil && a.Telemetry.Instruments != nil {
		v.WithAuthDecisions(a.Telemetry.Instruments.AuthDecisions)
	}
	a.Repos.Register("devices.verifier", v)
	if ds, err := devicesstore.NewStore(cs.DB(), devDialect, devicesstore.WithLogger(slog.New(slog.DiscardHandler)), devicesstore.WithClock(a.Clock)); err == nil {
		a.Repos.Register(RepoNameDeviceToucher, ds.Devices)
	}
	if pcs, err := prodcapstore.NewFromGORM(cs.DB(), pcDialect, prodcapstore.WithLogger(a.Logger), prodcapstore.WithClock(a.Clock)); err == nil {
		a.Repos.Register(prodcapstore.RepoNameClientVersionPolicies, pcs.ClientVersionPolicies())
	}
}

func logHubWireSkipped(logger *slog.Logger, reason string) {
	if logger == nil {
		return
	}
	logger.LogAttrs(context.Background(), slog.LevelWarn, "tun.tun_hub",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", "wire_db_skipped"),
		slog.String("reason", reason),
	)
}

func hubGSMDatabaseRefs(cfg app.Config) []string {
	envLower := strings.ToLower(strings.TrimSpace(cfg.Env))
	if envLower == "local" {
		return nil
	}
	var refs []string
	seen := make(map[string]struct{}, 4)
	addRef := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		if _, dup := seen[ref]; dup {
			return
		}
		seen[ref] = struct{}{}
		refs = append(refs, ref)
	}
	if sid := strings.TrimSpace(cfg.SecretIDs["HUGO_HUB_DATABASE_URL"]); sid != "" {
		addRef("gsm:HUGO_HUB_DATABASE_URL")
		addRef("gsm:" + sid)
	}
	if sid := strings.TrimSpace(cfg.SecretIDs["DATABASE_URL"]); sid != "" {
		addRef("gsm:DATABASE_URL")
		addRef("gsm:" + sid)
	}
	if len(refs) == 0 && strings.TrimSpace(cfg.GCPProject) != "" && envLower != "" && envLower != "test" {
		addRef("gsm:hugo-database-url")
	}
	return refs
}

func resolveHubGSMDatabaseURL(ctx context.Context, secrets ports.Secrets, refs ...string) (string, error) {
	if secrets == nil {
		return "", ports.ErrNotFound
	}
	baseCtx := ctx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	resolveCtx, cancel := context.WithTimeout(baseCtx, hubSecretResolveTimeout)
	defer cancel()

	var lastErr error
	for _, rawRef := range refs {
		ref := strings.TrimSpace(rawRef)
		if ref == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(ref), "gsm:") {
			ref = "gsm:" + strings.TrimSpace(ref[4:])
		}
		parsed, err := ports.ParseSecretRef(ref)
		if err != nil || parsed.Scheme != ports.SecretSchemeGSM {
			lastErr = err
			continue
		}
		val, err := secrets.Get(resolveCtx, parsed.String())
		if err != nil {
			lastErr = err
			continue
		}
		val = strings.TrimSpace(val)
		if val == "" || strings.HasPrefix(val, "__GENERATE") || strings.HasPrefix(strings.ToLower(val), "gsm:") {
			lastErr = ports.ErrNotFound
			continue
		}
		return val, nil
	}
	if lastErr == nil {
		lastErr = ports.ErrNotFound
	}
	return "", lastErr
}

func detectHubStoreDialects(dsn string) (corestore.Dialect, prodcapstore.Dialect, devicesstore.Dialect) {
	lower := strings.ToLower(strings.TrimSpace(dsn))
	if strings.HasPrefix(lower, "postgres://") || strings.HasPrefix(lower, "postgresql://") || strings.Contains(lower, "host=") {
		return corestore.DialectPostgres, prodcapstore.DialectPostgres, devicesstore.DialectPostgres
	}
	return corestore.DialectSQLite, prodcapstore.DialectSQLite, devicesstore.DialectSQLite
}

// --- Helpers ---

func writeJSONFrame(ctx context.Context, ws *websocket.Conn, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return ws.Write(ctx, websocket.MessageText, data)
}

func isWebSocketUpgradeRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	upgrade := false
	for _, v := range r.Header.Values("Upgrade") {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "websocket") {
				upgrade = true
				break
			}
		}
	}
	if !upgrade {
		return false
	}
	connUpgrade := false
	for _, v := range r.Header.Values("Connection") {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), "upgrade") {
				connUpgrade = true
				break
			}
		}
	}
	return connUpgrade
}

func writeForceUpdateProblem(w http.ResponseWriter, ctx context.Context, eval prodcap.ClientVersionEvaluation, currentVersion string) {
	body := map[string]any{
		"type":                  httpx.DefaultProblemType,
		"title":                 http.StatusText(http.StatusUpgradeRequired),
		"status":                http.StatusUpgradeRequired,
		"code":                  CodeForceUpdateRequired,
		"detail":                "Client build version is below minimum supported version",
		"min_supported_version": eval.MinSupportedVersion,
		"current_version":       currentVersion,
		"update_url":            eval.UpdateURL,
	}
	if eval.ReleaseNotesURL != "" {
		body["release_notes_url"] = eval.ReleaseNotesURL
	}
	if eval.Message != "" {
		body["message"] = eval.Message
	}
	if traceID := httpx.TraceIDFromContext(ctx); traceID != "" {
		body["trace_id"] = traceID
	}
	w.Header().Set("Content-Type", httpx.ContentTypeProblemJSON)
	buildinfo.WriteHealthHeader(w)
	w.WriteHeader(http.StatusUpgradeRequired)
	_ = json.NewEncoder(w).Encode(body)
}

func normalizeServerName(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		if u, err := url.Parse(s); err == nil && u.Hostname() != "" {
			return strings.ToLower(strings.TrimSpace(u.Hostname()))
		}
	}
	if host, _, err := net.SplitHostPort(s); err == nil && host != "" {
		return strings.ToLower(strings.TrimSpace(host))
	}
	return strings.ToLower(strings.Trim(s, "[]"))
}

func parseClientPlatform(raw string) prodcap.Platform {
	p := prodcap.Platform(strings.ToLower(strings.TrimSpace(raw)))
	if p.Valid() {
		return p
	}
	return prodcap.PlatformHugod
}

// normalizePolicyVersion converts HUGO's 5-part build version (e.g.
// "0.1.0.0.dev" or "0.2.0.42.a1b2c3d4e") to the 4-tuple numeric form accepted
// by prodcap.CompareVersions while leaving 2..4-part versions unchanged.
func normalizePolicyVersion(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	trimmed := strings.TrimPrefix(s, "v")
	if idx := strings.IndexAny(trimmed, "-+"); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	parts := strings.Split(trimmed, ".")
	if len(parts) == 5 {
		numericPrefix := true
		for i := 0; i < 4; i++ {
			if _, err := strconv.Atoi(parts[i]); err != nil {
				numericPrefix = false
				break
			}
		}
		if numericPrefix {
			return strings.Join(parts[:4], ".")
		}
	}
	return s
}

func normalizeBotIDs(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if len(out) >= maxAnnouncedBots {
			break
		}
	}
	sort.Strings(out)
	return out
}

func decodeBase64Flexible(raw string) ([]byte, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("empty signature")
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.RawStdEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawURLEncoding.DecodeString(s)
}

func decodeDeviceRevokedPayload(payload []byte) (accountID, deviceID string, ok bool) {
	if len(payload) == 0 {
		return "", "", false
	}
	env, ev, err := gen.DecodeEventEnvelope(payload)
	if err == nil {
		if rev, isRev := ev.(*gen.DeviceRevokedEvent); isRev && rev != nil {
			devID := strings.TrimSpace(rev.DeviceID)
			if devID == "" {
				devID = strings.TrimSpace(env.DeviceID)
			}
			return strings.TrimSpace(env.AccountID), devID, devID != ""
		}
	}
	// Fallback for minimal non-enveloped JSON payloads carrying device_id.
	var minimal struct {
		AccountID string `json:"account_id"`
		DeviceID  string `json:"device_id"`
	}
	if err := json.Unmarshal(payload, &minimal); err == nil && strings.TrimSpace(minimal.DeviceID) != "" {
		return strings.TrimSpace(minimal.AccountID), strings.TrimSpace(minimal.DeviceID), true
	}
	return "", "", false
}

func newSessionID() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("ts_%d", time.Now().UnixNano())
	}
	return "ts_" + hex.EncodeToString(buf[:])
}

func parseBoolConfig(raw string) bool {
	v := strings.TrimSpace(raw)
	if v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	return err == nil && b
}
