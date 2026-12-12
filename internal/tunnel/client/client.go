// Package client implements hugod's outbound WebSocket + yamux tunnel client
// (docs/spec/DESIGN.md §6, docs/spec/DOMAIN-FLOWS.md F3, TUN-CLIENT).
//
// The bot dials out to hugo-cloud's tunnel hub with subprotocol
// `hugo.tunnel.v1`, authenticates with an Ed25519 signature over
// `nonce || device_id || server_name` (compatible with internal/auth/devices),
// runs as the yamux server so the hub opens one stream per forwarded HTTP/1.1
// request into hugod's local API, runs periodic keepalive pings and lease
// renewal hooks, and reconnects with jittered exponential backoff (1s..60s)
// unless the device has been revoked (`device_revoked`).
package client

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
	nooptrace "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/auth/devices"
	"github.com/hugo-ai/hugo/internal/bot/app"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// Subprotocol is the WebSocket subprotocol negotiated with hugo-cloud's tunnel hub.
	Subprotocol = "hugo.tunnel.v1"

	// ProtocolVersion identifies the tunnel handshake wire schema.
	ProtocolVersion = "hugo.tunnel.v1"

	// TunnelPath is the canonical tunnel endpoint path on hugo-cloud.
	TunnelPath = "/api/v1/tunnel"

	// DevicePrivateKeySecretRef matches cmd/hugo/core.DevicePrivateKeySecretRef.
	DevicePrivateKeySecretRef = "keychain:hugod/device_private_key"

	// DeviceCredentialSecretRef matches cmd/hugo/core.DeviceCredentialSecretRef.
	DeviceCredentialSecretRef = "keychain:hugod/device_credential"

	// DeviceConfigFile is the non-secret device metadata file stored under ~/.hugo/.
	DeviceConfigFile = "device.json"

	// HeaderActor is the forwarded cloud actor header trusted only on tunnel streams.
	HeaderActor = "X-Hugo-Actor"

	// HeaderScopes is the forwarded scope list header trusted only on tunnel streams.
	HeaderScopes = "X-Hugo-Scopes"

	// HeaderAccount is the optional forwarded tenant account header on tunnel streams.
	HeaderAccount = "X-Hugo-Account"

	// CloseCodeUnauthorized is the WebSocket close code sent on handshake refusal.
	CloseCodeUnauthorized = websocket.StatusCode(4401)

	// CloseCodeForbidden is an alternate WebSocket close code used for device revocation.
	CloseCodeForbidden = websocket.StatusCode(4403)

	// DefaultDialTimeout bounds WebSocket dialing and HTTP upgrade.
	DefaultDialTimeout = 10 * time.Second

	// DefaultHandshakeTimeout bounds the post-upgrade Ed25519 challenge-response exchange.
	DefaultHandshakeTimeout = 10 * time.Second

	// DefaultBackoffMin is the lower bound of jittered reconnect backoff (DESIGN.md §6).
	DefaultBackoffMin = 1 * time.Second

	// DefaultBackoffMax is the upper bound of jittered reconnect backoff (DESIGN.md §6).
	DefaultBackoffMax = 60 * time.Second

	// DefaultKeepAliveInterval is the yamux keepalive ping interval (DESIGN.md §6).
	DefaultKeepAliveInterval = 20 * time.Second

	// DefaultPingTimeout bounds a single yamux Ping round-trip before considering the tunnel dead.
	DefaultPingTimeout = 10 * time.Second

	// DefaultLeaseRenewInterval is the bot writer lease renewal cadence over an active tunnel (DESIGN.md §9).
	DefaultLeaseRenewInterval = 15 * time.Second

	// DefaultMaxConcurrentStreams caps concurrent forwarded yamux streams per device (DESIGN.md §6).
	DefaultMaxConcurrentStreams = 256

	// DefaultMaxBodyBytes caps forwarded HTTP request bodies at 16 MiB (DESIGN.md §6).
	DefaultMaxBodyBytes int64 = 16 << 20

	// DefaultReadHeaderTimeout bounds HTTP/1.1 header reads on forwarded tunnel streams.
	DefaultReadHeaderTimeout = 10 * time.Second

	// DefaultIdleStreamTimeout bounds idle HTTP streams on the tunnel (DESIGN.md §6).
	DefaultIdleStreamTimeout = 30 * time.Minute

	// DefaultShutdownTimeout bounds graceful HTTP draining when a session closes.
	DefaultShutdownTimeout = 5 * time.Second

	// LogEvent is the canonical structured slog event name for TUN-CLIENT.
	LogEvent = "tun.tun_client"

	maxHandshakeBytes = 64 << 10
	maxErrorBodyBytes = 64 << 10
	maxHeaderValueLen = 256
)

// Bounded low-cardinality values for the `reason` attribute on `hugo.tunnel.reconnects`.
// Entity IDs are strictly forbidden in metric attributes (docs/spec/OBSERVABILITY.md).
const (
	ReasonDialError        = "dial_error"
	ReasonHandshakeError   = "handshake_error"
	ReasonKeepaliveTimeout = "keepalive_timeout"
	ReasonSessionClosed    = "session_closed"
	ReasonServerError      = "server_error"
)

var (
	// ErrDeviceRevoked aliases devices.ErrDeviceRevoked so callers can match
	// device revocation using either package's sentinel error.
	ErrDeviceRevoked = devices.ErrDeviceRevoked

	// ErrKeepaliveTimeout indicates yamux keepalive ping failed or timed out.
	ErrKeepaliveTimeout = errors.New("tunnel/client: keepalive ping failed")

	// ErrServerNameMismatch indicates the hub presented a server_name that did
	// not match the expected server identity.
	ErrServerNameMismatch = errors.New("tunnel/client: server_name mismatch")

	// ErrSubprotocolMismatch indicates the hub failed to negotiate hugo.tunnel.v1.
	ErrSubprotocolMismatch = errors.New("tunnel/client: subprotocol hugo.tunnel.v1 not negotiated")
)

// State represents the tunnel client's lifecycle state.
type State string

const (
	StateDisconnected State = "disconnected"
	StateConnecting   State = "connecting"
	StateConnected    State = "connected"
	StateReconnecting State = "reconnecting"
	StateRevoked      State = "revoked"
	StateStopped      State = "stopped"
)

// RevokedError is returned by Client.Run when the hub refuses the device with
// `device_revoked`. It halts the reconnect loop permanently.
type RevokedError struct {
	DeviceID  string
	Code      string
	Reason    string
	CloseCode websocket.StatusCode
}

// CodeValue returns the stable machine-readable refusal code (`device_revoked`).
func (e *RevokedError) CodeValue() string {
	if e != nil && strings.TrimSpace(e.Code) != "" {
		return e.Code
	}
	return devices.CodeDeviceRevoked
}

// Error implements error without exposing key material or credentials.
func (e *RevokedError) Error() string {
	if e == nil {
		return devices.CodeDeviceRevoked
	}
	reason := strings.TrimSpace(e.Reason)
	if reason == "" {
		reason = devices.CodeDeviceRevoked
	}
	if e.CloseCode != 0 {
		return fmt.Sprintf("tunnel client stopped: %s (reason=%s, close_code=%d)", devices.CodeDeviceRevoked, reason, e.CloseCode)
	}
	return fmt.Sprintf("tunnel client stopped: %s (reason=%s)", devices.CodeDeviceRevoked, reason)
}

// Unwrap lets errors.Is(err, ErrDeviceRevoked) and errors.Is(err, devices.ErrDeviceRevoked) succeed.
func (e *RevokedError) Unwrap() error {
	return ErrDeviceRevoked
}

// HandshakeError represents a non-revocation tunnel handshake failure.
type HandshakeError struct {
	Code       string
	Reason     string
	CloseCode  websocket.StatusCode
	StatusCode int
	Err        error
}

// Error implements error without exposing secrets or raw nonces/signatures.
func (e *HandshakeError) Error() string {
	if e == nil {
		return "tunnel handshake failed"
	}
	code := strings.TrimSpace(e.Code)
	if code == "" {
		code = "handshake_failed"
	}
	if e.CloseCode != 0 {
		return fmt.Sprintf("tunnel handshake failed: %s (close_code=%d)", code, e.CloseCode)
	}
	if e.StatusCode != 0 {
		return fmt.Sprintf("tunnel handshake failed: %s (http_status=%d)", code, e.StatusCode)
	}
	if e.Err != nil {
		return fmt.Sprintf("tunnel handshake failed: %s: %v", code, e.Err)
	}
	return fmt.Sprintf("tunnel handshake failed: %s", code)
}

// Unwrap exposes the underlying error when present.
func (e *HandshakeError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

// HandshakeChallenge is sent by hugo-cloud immediately after WebSocket upgrade
// on /api/v1/tunnel.
type HandshakeChallenge struct {
	Protocol   string `json:"protocol,omitempty"`
	Nonce      string `json:"nonce"`
	ServerName string `json:"server_name,omitempty"`
}

// HandshakeResponse is sent by hugod proving possession of its Ed25519 device key
// over `nonce || device_id || server_name` (docs/spec/DESIGN.md §6).
type HandshakeResponse struct {
	Protocol   string `json:"protocol"`
	DeviceID   string `json:"device_id"`
	ServerName string `json:"server_name"`
	Signature  string `json:"signature"`
	Version    string `json:"version"`
	Commit     string `json:"commit,omitempty"`
}

// HandshakeResult is returned by hugo-cloud acknowledging or refusing the handshake.
type HandshakeResult struct {
	OK        bool   `json:"ok"`
	Code      string `json:"code,omitempty"`
	Error     string `json:"error,omitempty"`
	Reason    string `json:"reason,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Replica   string `json:"replica,omitempty"`
}

// SessionInfo describes an active authenticated tunnel session.
type SessionInfo struct {
	DeviceID    string
	AccountID   string
	ServerName  string
	SessionID   string
	Replica     string
	ConnectedAt time.Time
}

// Session wraps the active yamux.Session so downstream sync workers
// (SYNC-OUTBOX, SYNC-COMMANDS) can open bot-initiated streams cleanly.
type Session struct {
	yamux *yamux.Session
	info  SessionInfo
}

// Info returns immutable metadata for this tunnel session.
func (s *Session) Info() SessionInfo {
	if s == nil {
		return SessionInfo{}
	}
	return s.info
}

// OpenStream opens a new bot-initiated yamux stream on the tunnel session
// (used by the reserved sync stream in DESIGN.md §6).
func (s *Session) OpenStream() (net.Conn, error) {
	if s == nil || s.yamux == nil {
		return nil, errors.New("tunnel/client: session is nil")
	}
	return s.yamux.Open()
}

// Ping sends a yamux keepalive ping and returns the measured round-trip latency.
func (s *Session) Ping() (time.Duration, error) {
	if s == nil || s.yamux == nil {
		return 0, errors.New("tunnel/client: session is nil")
	}
	return s.yamux.Ping()
}

// NumStreams reports the number of currently open yamux streams.
func (s *Session) NumStreams() int {
	if s == nil || s.yamux == nil {
		return 0
	}
	return s.yamux.NumStreams()
}

// Close closes the underlying yamux session.
func (s *Session) Close() error {
	if s == nil || s.yamux == nil {
		return nil
	}
	return s.yamux.Close()
}

// Status is a point-in-time, concurrency-safe snapshot of Client state.
type Status struct {
	State          State
	DeviceID       string
	AccountID      string
	ServerName     string
	SessionID      string
	ConnectedSince time.Time
	LastPingRTT    time.Duration
	Reconnects     int64
	RevokedReason  string
	LastError      string
}

type sessionInfoContextKey struct{}

// WithSessionInfo attaches tunnel SessionInfo to ctx.
func WithSessionInfo(ctx context.Context, info SessionInfo) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, sessionInfoContextKey{}, info)
}

// SessionFromContext returns the SessionInfo attached to a forwarded tunnel request.
func SessionFromContext(ctx context.Context) (SessionInfo, bool) {
	if ctx == nil {
		return SessionInfo{}, false
	}
	info, ok := ctx.Value(sessionInfoContextKey{}).(SessionInfo)
	return info, ok
}

// Config configures a hugod tunnel Client.
type Config struct {
	// URL is the hugo-cloud tunnel WebSocket URL (e.g. wss://hugo.localtest.me/api/v1/tunnel).
	// HTTP(S) base URLs are automatically converted to WS(S) with /api/v1/tunnel appended.
	URL string

	// ServerName optionally overrides the expected hub server_name signed in
	// `nonce || device_id || server_name`. Defaults to URL's hostname.
	ServerName string

	// DeviceID is the registered device ULID/identifier (required).
	DeviceID string

	// AccountID is the optional tenant account ID associated with this device.
	AccountID string

	// PrivateKey is the device's 64-byte Ed25519 private key. If nil, Client
	// loads it from Secrets using PrivateKeyRef (default DevicePrivateKeySecretRef).
	PrivateKey ed25519.PrivateKey

	// Secrets optionally supplies ports.Secrets for loading PrivateKeyRef.
	Secrets ports.Secrets

	// PrivateKeyRef overrides DevicePrivateKeySecretRef when loading from Secrets.
	PrivateKeyRef string

	// Credential optionally carries the EdDSA device credential JWT. Never logged.
	Credential string

	// LocalHandler serves HTTP/1.1 requests forwarded down the tunnel (required).
	LocalHandler http.Handler

	// HTTPClient optionally overrides the HTTP client used by websocket.Dial.
	HTTPClient *http.Client

	// DialTimeout bounds WebSocket dialing (default 10s).
	DialTimeout time.Duration

	// HandshakeTimeout bounds the Ed25519 challenge-response exchange (default 10s).
	HandshakeTimeout time.Duration

	// BackoffMin is the minimum jittered reconnect delay (default 1s).
	BackoffMin time.Duration

	// BackoffMax is the maximum jittered reconnect delay (default 60s).
	BackoffMax time.Duration

	// JitterRand optionally supplies a uniform [0, 1) float64 generator for
	// deterministic backoff testing. Defaults to crypto/rand.
	JitterRand func() float64

	// KeepAliveInterval configures yamux ping cadence (default 20s).
	KeepAliveInterval time.Duration

	// PingTimeout bounds each yamux Ping round-trip (default 10s).
	PingTimeout time.Duration

	// LeaseRenewInterval configures the lease renewal hook cadence (default 15s).
	LeaseRenewInterval time.Duration

	// MaxConcurrentStreams caps simultaneous forwarded yamux streams (default 256).
	MaxConcurrentStreams int

	// MaxBodyBytes caps forwarded HTTP request body sizes (default 16 MiB).
	MaxBodyBytes int64

	// ReadHeaderTimeout bounds HTTP header reads on tunnel streams (default 10s).
	ReadHeaderTimeout time.Duration

	// IdleStreamTimeout bounds idle HTTP tunnel streams (default 30m).
	IdleStreamTimeout time.Duration

	// ShutdownTimeout bounds graceful HTTP shutdown when a session closes (default 5s).
	ShutdownTimeout time.Duration

	// Clock supplies time.Now and After for deterministic testing (default ports.RealClock{}).
	Clock ports.Clock

	// Telemetry supplies HUGO's OpenTelemetry providers and catalog instruments.
	Telemetry *telemetry.Providers

	// Meter optionally supplies a metric.Meter when Telemetry is nil.
	Meter metric.Meter

	// Tracer optionally supplies a trace.Tracer when Telemetry is nil.
	Tracer trace.Tracer

	// Logger overrides the structured slog logger (defaults to Telemetry.Logger or discard).
	Logger *slog.Logger

	// OnConnected is invoked in a tracked per-session goroutine after handshake
	// succeeds (used by SYNC-OUTBOX and SYNC-COMMANDS to open the sync stream).
	OnConnected func(ctx context.Context, sess *Session)

	// OnDisconnected is invoked after an established session terminates.
	OnDisconnected func(ctx context.Context, info SessionInfo, err error)

	// OnRevoked is invoked when the hub refuses the device with `device_revoked`.
	OnRevoked func(ctx context.Context, err *RevokedError)

	// OnLeaseRenew is invoked upon connect and every LeaseRenewInterval while
	// connected to renew the device's active bot writer leases.
	OnLeaseRenew func(ctx context.Context, info SessionInfo) error

	// OnLeaseRenewError is invoked when OnLeaseRenew returns a transient error.
	OnLeaseRenewError func(ctx context.Context, info SessionInfo, err error)

	// OnPing is invoked after each successful yamux keepalive ping.
	OnPing func(rtt time.Duration)
}

// Client manages hugod's outbound tunnel connection, Ed25519 challenge-response
// authentication, yamux HTTP server, keepalive/lease loop, and jittered backoff.
type Client struct {
	tunnelURL        string
	urlHost          string
	serverName       string
	deviceID         string
	accountID        string
	privKey          ed25519.PrivateKey
	credential       string
	localHandler     http.Handler
	httpClient       *http.Client
	dialTimeout      time.Duration
	handshakeTimeout time.Duration
	backoffMin       time.Duration
	backoffMax       time.Duration
	jitterRand       func() float64
	keepAliveInt     time.Duration
	pingTimeout      time.Duration
	leaseRenewInt    time.Duration
	maxStreams       int
	maxBodyBytes     int64
	readHeaderTO     time.Duration
	idleStreamTO     time.Duration
	shutdownTO       time.Duration
	clock            ports.Clock
	reconnectCounter telemetry.Int64Counter
	tracer           trace.Tracer
	logger           *slog.Logger

	onConnected       func(ctx context.Context, sess *Session)
	onDisconnected    func(ctx context.Context, info SessionInfo, err error)
	onRevoked         func(ctx context.Context, err *RevokedError)
	onLeaseRenew      func(ctx context.Context, info SessionInfo) error
	onLeaseRenewError func(ctx context.Context, info SessionInfo, err error)
	onPing            func(rtt time.Duration)

	mu             sync.RWMutex
	state          State
	activeAcctID   string
	activeServer   string
	activeSessID   string
	connectedSince time.Time
	lastPingRTT    time.Duration
	revokedReason  string
	lastError      string
	reconnects     atomic.Int64
}

// BuildTunnelURL normalizes a cloud base URL or WebSocket URL into a canonical
// ws:// or wss:// tunnel endpoint URL.
func BuildTunnelURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: tunnel URL is required", ports.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("%w: invalid tunnel URL", ports.ErrInvalidInput)
	}
	switch strings.ToLower(u.Scheme) {
	case "ws", "wss":
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", fmt.Errorf("%w: unsupported tunnel URL scheme %q", ports.ErrInvalidInput, u.Scheme)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("%w: tunnel URL must include host", ports.ErrInvalidInput)
	}
	if u.Path == "" || u.Path == "/" {
		u.Path = TunnelPath
	}
	u.User = nil
	u.Fragment = ""
	return u.String(), nil
}

// ParsePrivateKey decodes an Ed25519 private key from a 32-byte seed or 64-byte
// key encoded as base64 (std, raw std, URL, raw URL), hex, or PKCS#8 PEM.
// Error messages never echo the input secret.
func ParsePrivateKey(raw string) (ed25519.PrivateKey, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty Ed25519 private key", ports.ErrInvalidInput)
	}
	if strings.Contains(trimmed, "BEGIN") {
		block, _ := pem.Decode([]byte(trimmed))
		if block == nil {
			return nil, fmt.Errorf("%w: invalid PEM private key", ports.ErrInvalidInput)
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid PKCS#8 private key", ports.ErrInvalidInput)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok || len(priv) != ed25519.PrivateKeySize {
			return nil, fmt.Errorf("%w: PEM key is not Ed25519", ports.ErrInvalidInput)
		}
		return append(ed25519.PrivateKey(nil), priv...), nil
	}

	if b, ok := decodeKeyBytes(trimmed, ed25519.SeedSize); ok {
		return ed25519.NewKeyFromSeed(b), nil
	}
	if b, ok := decodeKeyBytes(trimmed, ed25519.PrivateKeySize); ok {
		return append(ed25519.PrivateKey(nil), b...), nil
	}
	return nil, fmt.Errorf("%w: invalid Ed25519 private key encoding", ports.ErrInvalidInput)
}

// New validates cfg and constructs a tunnel Client ready to Run.
func New(cfg Config) (*Client, error) {
	tunnelURL, err := BuildTunnelURL(cfg.URL)
	if err != nil {
		return nil, err
	}
	parsedURL, _ := url.Parse(tunnelURL)
	urlHost := parsedURL.Hostname()

	deviceID := strings.TrimSpace(cfg.DeviceID)
	if deviceID == "" || deviceID != cfg.DeviceID {
		return nil, fmt.Errorf("%w: device_id must be a non-empty identifier", ports.ErrInvalidInput)
	}
	if cfg.LocalHandler == nil {
		return nil, fmt.Errorf("%w: local API handler is required", ports.ErrInvalidInput)
	}

	priv := cfg.PrivateKey
	if len(priv) == 0 && cfg.Secrets != nil {
		ref := strings.TrimSpace(cfg.PrivateKeyRef)
		if ref == "" {
			ref = DevicePrivateKeySecretRef
		}
		rawKey, getErr := cfg.Secrets.Get(context.Background(), ref)
		if getErr != nil {
			return nil, fmt.Errorf("tunnel/client: load device private key: %w", getErr)
		}
		parsed, parseErr := ParsePrivateKey(rawKey)
		if parseErr != nil {
			return nil, fmt.Errorf("tunnel/client: parse device private key: %w", parseErr)
		}
		priv = parsed
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("%w: invalid Ed25519 private key length %d", ports.ErrInvalidInput, len(priv))
	}
	privCopy := append(ed25519.PrivateKey(nil), priv...)

	serverName := strings.TrimSpace(cfg.ServerName)
	if serverName != "" && serverName != cfg.ServerName {
		return nil, fmt.Errorf("%w: server_name must not contain surrounding whitespace", ports.ErrInvalidInput)
	}

	dialTO := cfg.DialTimeout
	if dialTO <= 0 {
		dialTO = DefaultDialTimeout
	}
	handshakeTO := cfg.HandshakeTimeout
	if handshakeTO <= 0 {
		handshakeTO = DefaultHandshakeTimeout
	}
	backoffMin := cfg.BackoffMin
	if backoffMin <= 0 {
		backoffMin = DefaultBackoffMin
	}
	backoffMax := cfg.BackoffMax
	if backoffMax <= 0 {
		backoffMax = DefaultBackoffMax
	}
	if backoffMax < backoffMin {
		backoffMax = backoffMin
	}
	keepAliveInt := cfg.KeepAliveInterval
	if keepAliveInt <= 0 {
		keepAliveInt = DefaultKeepAliveInterval
	}
	pingTO := cfg.PingTimeout
	if pingTO <= 0 {
		pingTO = DefaultPingTimeout
	}
	leaseRenewInt := cfg.LeaseRenewInterval
	if leaseRenewInt <= 0 {
		leaseRenewInt = DefaultLeaseRenewInterval
	}
	maxStreams := cfg.MaxConcurrentStreams
	if maxStreams <= 0 {
		maxStreams = DefaultMaxConcurrentStreams
	}
	maxBodyBytes := cfg.MaxBodyBytes
	if maxBodyBytes <= 0 {
		maxBodyBytes = DefaultMaxBodyBytes
	}
	readHeaderTO := cfg.ReadHeaderTimeout
	if readHeaderTO <= 0 {
		readHeaderTO = DefaultReadHeaderTimeout
	}
	idleStreamTO := cfg.IdleStreamTimeout
	if idleStreamTO <= 0 {
		idleStreamTO = DefaultIdleStreamTimeout
	}
	shutdownTO := cfg.ShutdownTimeout
	if shutdownTO <= 0 {
		shutdownTO = DefaultShutdownTimeout
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	jitterRand := cfg.JitterRand
	if jitterRand == nil {
		jitterRand = cryptoRandFloat64
	}

	var reconnectCounter telemetry.Int64Counter
	switch {
	case cfg.Telemetry != nil && cfg.Telemetry.Instruments != nil:
		reconnectCounter = cfg.Telemetry.Instruments.TunnelReconnects
	case cfg.Meter != nil:
		inst, instErr := telemetry.NewTunnelReconnects(cfg.Meter)
		if instErr != nil {
			return nil, fmt.Errorf("tunnel/client: init reconnect counter: %w", instErr)
		}
		reconnectCounter = inst
	}

	var tracer trace.Tracer
	switch {
	case cfg.Tracer != nil:
		tracer = cfg.Tracer
	case cfg.Telemetry != nil && cfg.Telemetry.TracerProvider != nil:
		tracer = cfg.Telemetry.TracerProvider.Tracer(telemetry.InstrumentationName)
	default:
		tracer = nooptrace.NewTracerProvider().Tracer(telemetry.InstrumentationName)
	}

	logger := cfg.Logger
	if logger == nil {
		if cfg.Telemetry != nil && cfg.Telemetry.Logger != nil {
			logger = cfg.Telemetry.Logger
		} else {
			logger = slog.New(slog.DiscardHandler)
		}
	}

	return &Client{
		tunnelURL:         tunnelURL,
		urlHost:           urlHost,
		serverName:        serverName,
		deviceID:          deviceID,
		accountID:         strings.TrimSpace(cfg.AccountID),
		privKey:           privCopy,
		credential:        strings.TrimSpace(cfg.Credential),
		localHandler:      cfg.LocalHandler,
		httpClient:        cfg.HTTPClient,
		dialTimeout:       dialTO,
		handshakeTimeout:  handshakeTO,
		backoffMin:        backoffMin,
		backoffMax:        backoffMax,
		jitterRand:        jitterRand,
		keepAliveInt:      keepAliveInt,
		pingTimeout:       pingTO,
		leaseRenewInt:     leaseRenewInt,
		maxStreams:        maxStreams,
		maxBodyBytes:      maxBodyBytes,
		readHeaderTO:      readHeaderTO,
		idleStreamTO:      idleStreamTO,
		shutdownTO:        shutdownTO,
		clock:             clk,
		reconnectCounter:  reconnectCounter,
		tracer:            tracer,
		logger:            logger,
		onConnected:       cfg.OnConnected,
		onDisconnected:    cfg.OnDisconnected,
		onRevoked:         cfg.OnRevoked,
		onLeaseRenew:      cfg.OnLeaseRenew,
		onLeaseRenewError: cfg.OnLeaseRenewError,
		onPing:            cfg.OnPing,
		state:             StateDisconnected,
		activeAcctID:      strings.TrimSpace(cfg.AccountID),
	}, nil
}

// State returns the client's current lifecycle state.
func (c *Client) State() State {
	if c == nil {
		return StateDisconnected
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

// Status returns a concurrency-safe snapshot of the tunnel client status.
func (c *Client) Status() Status {
	if c == nil {
		return Status{State: StateDisconnected}
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return Status{
		State:          c.state,
		DeviceID:       c.deviceID,
		AccountID:      c.activeAcctID,
		ServerName:     c.activeServer,
		SessionID:      c.activeSessID,
		ConnectedSince: c.connectedSince,
		LastPingRTT:    c.lastPingRTT,
		Reconnects:     c.reconnects.Load(),
		RevokedReason:  c.revokedReason,
		LastError:      c.lastError,
	}
}

// Run maintains the outbound tunnel connection until ctx is cancelled or the
// hub refuses the device with `device_revoked`. All session goroutines exit
// cleanly before Run returns.
func (c *Client) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	attempt := 0
	for {
		if err := ctx.Err(); err != nil {
			c.setStopped()
			c.logEvent(context.Background(), slog.LevelInfo, "stopped", "")
			return err
		}

		connected, reason, err := c.runSession(ctx)
		if err == nil && ctx.Err() != nil {
			c.setStopped()
			c.logEvent(context.Background(), slog.LevelInfo, "stopped", "")
			return ctx.Err()
		}

		var revErr *RevokedError
		if errors.As(err, &revErr) {
			c.setRevoked(revErr)
			c.logEvent(ctx, slog.LevelWarn, "device_revoked", devices.CodeDeviceRevoked,
				slog.Int("close_code", int(revErr.CloseCode)),
			)
			if c.onRevoked != nil {
				c.onRevoked(ctx, revErr)
			}
			return revErr
		}
		if errors.Is(err, ErrDeviceRevoked) {
			revErr = &RevokedError{
				DeviceID: c.deviceID,
				Code:     devices.CodeDeviceRevoked,
				Reason:   devices.CodeDeviceRevoked,
			}
			c.setRevoked(revErr)
			c.logEvent(ctx, slog.LevelWarn, "device_revoked", devices.CodeDeviceRevoked)
			if c.onRevoked != nil {
				c.onRevoked(ctx, revErr)
			}
			return revErr
		}

		if ctx.Err() != nil {
			c.setStopped()
			c.logEvent(context.Background(), slog.LevelInfo, "stopped", "")
			return ctx.Err()
		}

		if connected {
			attempt = 0
		}

		if reason == "" {
			reason = ReasonSessionClosed
		}
		delay := BackoffDelay(attempt, c.backoffMin, c.backoffMax, c.jitterRand)
		c.recordReconnect(ctx, reason, attempt, delay, err)
		attempt++

		select {
		case <-c.clock.After(delay):
		case <-ctx.Done():
			c.setStopped()
			c.logEvent(context.Background(), slog.LevelInfo, "stopped", "")
			return ctx.Err()
		}
	}
}

func (c *Client) runSession(ctx context.Context) (connected bool, reason string, err error) {
	c.setState(StateConnecting)

	connectCtx, connectSpan := c.tracer.Start(ctx, "tunnel.connect")
	ws, info, dialReason, dialErr := c.dialAndHandshake(connectCtx)
	if dialErr != nil {
		connectSpan.RecordError(dialErr)
		connectSpan.SetStatus(codes.Error, dialReason)
		connectSpan.End()
		return false, dialReason, dialErr
	}
	connectSpan.End()

	sessionCtx, sessionCancel := context.WithCancel(ctx)
	defer sessionCancel()

	sessionCtx, sessionSpan := c.tracer.Start(sessionCtx, "tunnel.session")
	defer sessionSpan.End()

	// NetConn binds its lifetime to sessionCtx (NOT handshakeCtx).
	rawConn := websocket.NetConn(sessionCtx, ws, websocket.MessageBinary)
	capConn := &closeCaptureConn{Conn: rawConn}
	ymx, err := yamux.Server(capConn, c.yamuxConfig())
	if err != nil {
		_ = rawConn.Close()
		_ = ws.Close(websocket.StatusInternalError, "yamux_init_failed")
		sessionSpan.RecordError(err)
		sessionSpan.SetStatus(codes.Error, ReasonServerError)
		return false, ReasonServerError, fmt.Errorf("tunnel/client: yamux server: %w", err)
	}

	sess := &Session{yamux: ymx, info: info}
	limitedLn := newLimitedListener(ymx, c.maxStreams)

	c.setConnected(info)
	c.logEvent(sessionCtx, slog.LevelInfo, "connected", "")

	srv := &http.Server{
		Handler:           c.withTunnelIdentity(c.localHandler, info),
		ReadHeaderTimeout: c.readHeaderTO,
		IdleTimeout:       c.idleStreamTO,
		BaseContext: func(_ net.Listener) context.Context {
			return sessionCtx
		},
		ConnContext: func(base context.Context, _ net.Conn) context.Context {
			return app.WithTransport(base, app.TransportTunnel)
		},
	}

	var (
		wg           sync.WaitGroup
		keepAliveErr error
		keepAliveMu  sync.Mutex
		setKeepErr   = func(e error) {
			keepAliveMu.Lock()
			if keepAliveErr == nil {
				keepAliveErr = e
			}
			keepAliveMu.Unlock()
		}
		getKeepErr = func() error {
			keepAliveMu.Lock()
			defer keepAliveMu.Unlock()
			return keepAliveErr
		}
	)

	// Watcher cancels HTTP server + yamux when sessionCtx is cancelled.
	wg.Add(1)
	go func() {
		defer wg.Done()
		<-sessionCtx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), c.shutdownTO)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		_ = ymx.Close()
		_ = ws.Close(websocket.StatusNormalClosure, "shutdown")
	}()

	// Keepalive ping (20s) + lease renewal hook (15s).
	wg.Add(1)
	go func() {
		defer wg.Done()
		kaErr := runKeepAlive(sessionCtx, KeepAliveConfig{
			PingInterval:       c.keepAliveInt,
			PingTimeout:        c.pingTimeout,
			LeaseRenewInterval: c.leaseRenewInt,
			Clock:              c.clock,
			Pinger:             ymx,
			Info:               info,
			Logger:             c.logger,
			OnPing: func(rtt time.Duration) {
				c.setLastPingRTT(rtt)
				if c.onPing != nil {
					c.onPing(rtt)
				}
			},
			OnLeaseRenew:      c.onLeaseRenew,
			OnLeaseRenewError: c.onLeaseRenewError,
		})
		if kaErr != nil && sessionCtx.Err() == nil {
			setKeepErr(kaErr)
			sessionCancel()
		}
	}()

	// Optional sync-stream / connected callback (SYNC-OUTBOX, SYNC-COMMANDS).
	if c.onConnected != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.onConnected(sessionCtx, sess)
		}()
	}

	serveErr := srv.Serve(limitedLn)

	// Tear down all per-session goroutines cleanly before returning.
	sessionCancel()
	_ = ymx.Close()
	_ = rawConn.Close()
	wg.Wait()

	finalErr := getKeepErr()
	finalReason := ReasonSessionClosed
	switch {
	case finalErr != nil:
		if errors.Is(finalErr, ErrDeviceRevoked) {
			finalReason = devices.CodeDeviceRevoked
		} else if errors.Is(finalErr, ErrKeepaliveTimeout) {
			finalReason = ReasonKeepaliveTimeout
		} else {
			finalReason = ReasonSessionClosed
		}
	case capConn.CloseError() != nil && isRevokedCode(capConn.CloseError().Reason):
		ce := capConn.CloseError()
		finalErr = &RevokedError{
			DeviceID:  c.deviceID,
			Code:      devices.CodeDeviceRevoked,
			Reason:    strings.TrimSpace(ce.Reason),
			CloseCode: ce.Code,
		}
		finalReason = devices.CodeDeviceRevoked
	case serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed):
		if rev := extractRevokedCloseError(serveErr, c.deviceID); rev != nil {
			finalErr = rev
			finalReason = devices.CodeDeviceRevoked
		} else {
			finalErr = serveErr
			finalReason = ReasonSessionClosed
		}
	default:
		if ctx.Err() != nil {
			finalErr = ctx.Err()
		} else {
			finalErr = io.EOF
		}
	}

	c.setDisconnected()
	if ctx.Err() == nil {
		sessionSpan.RecordError(finalErr)
		sessionSpan.SetStatus(codes.Error, finalReason)
		c.logEvent(context.Background(), slog.LevelWarn, "disconnected", finalReason)
	}
	if c.onDisconnected != nil {
		c.onDisconnected(ctx, info, finalErr)
	}
	return true, finalReason, finalErr
}

func (c *Client) dialAndHandshake(ctx context.Context) (*websocket.Conn, SessionInfo, string, error) {
	dialCtx, dialCancel := context.WithTimeout(ctx, c.dialTimeout)
	defer dialCancel()

	opts := &websocket.DialOptions{
		Subprotocols: []string{Subprotocol},
		HTTPClient:   c.httpClient,
	}
	if c.credential != "" {
		opts.HTTPHeader = http.Header{
			"Authorization": {"Bearer " + c.credential},
		}
	}

	ws, resp, err := websocket.Dial(dialCtx, c.tunnelURL, opts)
	if err != nil {
		if resp != nil {
			if rev := inspectUpgradeRevocation(resp, c.deviceID); rev != nil {
				return nil, SessionInfo{}, devices.CodeDeviceRevoked, rev
			}
			_ = resp.Body.Close()
		}
		if rev := extractRevokedCloseError(err, c.deviceID); rev != nil {
			return nil, SessionInfo{}, devices.CodeDeviceRevoked, rev
		}
		return nil, SessionInfo{}, ReasonDialError, fmt.Errorf("tunnel/client: dial failed: %w", sanitizeErr(err, c.credential))
	}
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	if ws.Subprotocol() != Subprotocol {
		_ = ws.Close(websocket.StatusProtocolError, "subprotocol_mismatch")
		return nil, SessionInfo{}, ReasonHandshakeError, &HandshakeError{
			Code: "subprotocol_mismatch",
			Err:  ErrSubprotocolMismatch,
		}
	}

	info, hsErr := c.performHandshake(ctx, ws)
	if hsErr != nil {
		_ = ws.Close(websocket.StatusNormalClosure, "handshake_failed")
		if errors.Is(hsErr, ErrDeviceRevoked) {
			return nil, SessionInfo{}, devices.CodeDeviceRevoked, hsErr
		}
		return nil, SessionInfo{}, ReasonHandshakeError, hsErr
	}
	return ws, info, "", nil
}

func (c *Client) performHandshake(ctx context.Context, ws *websocket.Conn) (SessionInfo, error) {
	hsCtx, cancel := context.WithTimeout(ctx, c.handshakeTimeout)
	defer cancel()

	ws.SetReadLimit(maxHandshakeBytes)
	defer ws.SetReadLimit(-1)

	// Step 1: Read challenge frame from hub.
	_, rawChallenge, err := ws.Read(hsCtx)
	if err != nil {
		if rev := extractRevokedCloseError(err, c.deviceID); rev != nil {
			return SessionInfo{}, rev
		}
		return SessionInfo{}, &HandshakeError{
			Code:      "read_challenge_failed",
			CloseCode: websocket.CloseStatus(err),
			Err:       err,
		}
	}

	nonce, challengeServerName, err := parseChallengeFrame(rawChallenge)
	if err != nil {
		return SessionInfo{}, &HandshakeError{
			Code: "invalid_challenge",
			Err:  err,
		}
	}

	serverName, err := c.resolveServerName(challengeServerName)
	if err != nil {
		return SessionInfo{}, &HandshakeError{
			Code: "server_name_mismatch",
			Err:  err,
		}
	}

	// Step 2: Sign `nonce || device_id || server_name` via internal/auth/devices.SignChallenge.
	sig, err := devices.SignChallenge(c.privKey, nonce, c.deviceID, serverName)
	if err != nil {
		return SessionInfo{}, &HandshakeError{
			Code: "sign_challenge_failed",
			Err:  err,
		}
	}

	reply := HandshakeResponse{
		Protocol:   ProtocolVersion,
		DeviceID:   c.deviceID,
		ServerName: serverName,
		Signature:  base64.StdEncoding.EncodeToString(sig),
		Version:    buildinfo.FullVersion(),
		Commit:     buildinfo.ShortHash(),
	}
	replyBytes, err := json.Marshal(reply)
	if err != nil {
		return SessionInfo{}, &HandshakeError{Code: "marshal_response_failed", Err: err}
	}
	if err := ws.Write(hsCtx, websocket.MessageBinary, replyBytes); err != nil {
		if rev := extractRevokedCloseError(err, c.deviceID); rev != nil {
			return SessionInfo{}, rev
		}
		return SessionInfo{}, &HandshakeError{
			Code:      "write_response_failed",
			CloseCode: websocket.CloseStatus(err),
			Err:       err,
		}
	}

	// Step 3: Read hub acknowledgment or refusal (`device_revoked` / `invalid_signature` / WS close 4401).
	_, rawResult, err := ws.Read(hsCtx)
	if err != nil {
		if rev := extractRevokedCloseError(err, c.deviceID); rev != nil {
			return SessionInfo{}, rev
		}
		return SessionInfo{}, &HandshakeError{
			Code:      closeCodeOrDefault(err, "handshake_refused"),
			CloseCode: websocket.CloseStatus(err),
			Err:       err,
		}
	}

	var result HandshakeResult
	if err := json.Unmarshal(rawResult, &result); err != nil {
		return SessionInfo{}, &HandshakeError{
			Code: "invalid_handshake_result",
			Err:  err,
		}
	}

	errCode := strings.TrimSpace(firstNonEmpty(result.Code, result.Error))
	if !result.OK || errCode != "" {
		reason := strings.TrimSpace(firstNonEmpty(result.Reason, errCode))
		if isRevokedCode(errCode) || isRevokedCode(reason) {
			return SessionInfo{}, &RevokedError{
				DeviceID: c.deviceID,
				Code:     devices.CodeDeviceRevoked,
				Reason:   reason,
			}
		}
		if errCode == "" {
			errCode = "handshake_rejected"
		}
		return SessionInfo{}, &HandshakeError{
			Code:   errCode,
			Reason: reason,
		}
	}

	acctID := strings.TrimSpace(result.AccountID)
	if acctID == "" {
		acctID = c.accountID
	}

	return SessionInfo{
		DeviceID:    c.deviceID,
		AccountID:   acctID,
		ServerName:  serverName,
		SessionID:   strings.TrimSpace(result.SessionID),
		Replica:     strings.TrimSpace(result.Replica),
		ConnectedAt: c.clock.Now().UTC(),
	}, nil
}

func (c *Client) resolveServerName(challengeServerName string) (string, error) {
	ch := strings.TrimSpace(challengeServerName)
	if c.serverName != "" {
		if ch != "" && ch != c.serverName {
			return "", fmt.Errorf("%w: hub sent %q, expected %q", ErrServerNameMismatch, ch, c.serverName)
		}
		return c.serverName, nil
	}
	if ch != "" {
		// Enforce hostname binding for non-IP DNS hosts so a MITM cannot steer
		// signatures onto another server name; allow loopback IPs (127.0.0.1/::1)
		// used in local/test harnesses to accept the hub's advertised name.
		if ip := net.ParseIP(c.urlHost); ip == nil && c.urlHost != "" && !strings.EqualFold(c.urlHost, "localhost") && ch != c.urlHost {
			return "", fmt.Errorf("%w: hub sent %q, dialed host %q", ErrServerNameMismatch, ch, c.urlHost)
		}
		return ch, nil
	}
	if c.urlHost != "" {
		return c.urlHost, nil
	}
	return "", fmt.Errorf("%w: server_name could not be resolved", ports.ErrInvalidInput)
}

func (c *Client) yamuxConfig() *yamux.Config {
	cfg := yamux.DefaultConfig()
	// Keepalive pings are driven explicitly by keepalive.go with injectable Clock
	// and lease-renewal coordination, so yamux's internal ping goroutine stays off.
	cfg.EnableKeepAlive = false
	cfg.AcceptBacklog = c.maxStreams
	cfg.MaxStreamWindowSize = 512 * 1024
	cfg.ConnectionWriteTimeout = 30 * time.Second
	cfg.StreamOpenTimeout = 30 * time.Second
	cfg.LogOutput = io.Discard
	return cfg
}

// withTunnelIdentity wraps hugod's local API handler for requests arriving over
// an authenticated yamux tunnel stream:
//   - extracts W3C TraceContext from forwarded headers
//   - marks TransportTunnel so InstallTokenMiddleware trusts the tunnel
//   - attaches SessionInfo and CallerIdentity from X-Hugo-Actor / X-Hugo-Scopes
//   - enforces tenant account binding and the 16 MiB body cap
func (c *Client) withTunnelIdentity(next http.Handler, info SessionInfo) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
		ctx = app.WithTransport(ctx, app.TransportTunnel)
		ctx = WithSessionInfo(ctx, info)

		// Enforce tenant binding: if the device handshake bound an account ID,
		// a forwarded request cannot claim a different X-Hugo-Account.
		reqAcct := strings.TrimSpace(r.Header.Get(HeaderAccount))
		if info.AccountID != "" {
			if reqAcct != "" && reqAcct != info.AccountID {
				httpx.WriteProblem(w, httpx.Problem{
					Type:    httpx.DefaultProblemType,
					Title:   http.StatusText(http.StatusForbidden),
					Status:  http.StatusForbidden,
					Code:    httpx.CodeForbidden,
					Detail:  "account header does not match authenticated tunnel device",
					TraceID: httpx.TraceIDFromContext(ctx),
				})
				return
			}
			ctx = ports.WithAccount(ctx, info.AccountID)
		} else if reqAcct != "" && isSafeHeaderToken(reqAcct) {
			ctx = ports.WithAccount(ctx, reqAcct)
		}

		if actor := strings.TrimSpace(r.Header.Get(HeaderActor)); actor != "" && isSafeHeaderToken(actor) {
			scopes := parseScopes(r.Header.Get(HeaderScopes))
			ctx = app.WithCaller(ctx, app.CallerIdentity{
				Transport: app.TransportTunnel,
				IsOwner:   false,
				Actor:     actor,
				Scopes:    scopes,
			})
		}

		if r.Body != nil && c.maxBodyBytes > 0 {
			r.Body = http.MaxBytesReader(w, r.Body, c.maxBodyBytes)
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// BackoffDelay computes jittered exponential backoff strictly clamped to
// [minDelay, maxDelay] (1 s .. 60 s by default).
//
// For attempt k >= 0:
//
//	base = min(minDelay * 2^k, maxDelay)
//	jittered = base * (0.75 + 0.5 * r)   where r in [0, 1)
//
// clamped into [minDelay, maxDelay].
func BackoffDelay(attempt int, minDelay, maxDelay time.Duration, randFloat func() float64) time.Duration {
	if minDelay <= 0 {
		minDelay = DefaultBackoffMin
	}
	if maxDelay <= 0 {
		maxDelay = DefaultBackoffMax
	}
	if maxDelay < minDelay {
		maxDelay = minDelay
	}
	if attempt < 0 {
		attempt = 0
	}

	exp := minDelay
	for i := 0; i < attempt && exp < maxDelay; i++ {
		if exp > maxDelay/2 {
			exp = maxDelay
			break
		}
		exp *= 2
	}
	if exp > maxDelay {
		exp = maxDelay
	}

	r := 0.5
	if randFloat != nil {
		r = randFloat()
		if r < 0 {
			r = 0
		} else if r >= 1 {
			r = 0.999999999
		}
	}

	// Multiplicative jitter in [0.75, 1.25), clamped to [minDelay, maxDelay].
	jittered := time.Duration(float64(exp) * (0.75 + 0.5*r))
	if jittered < minDelay {
		jittered = minDelay
	}
	if jittered > maxDelay {
		jittered = maxDelay
	}
	return jittered
}

func (c *Client) recordReconnect(ctx context.Context, reason string, attempt int, delay time.Duration, cause error) {
	c.reconnects.Add(1)
	c.mu.Lock()
	c.state = StateReconnecting
	if cause != nil {
		c.lastError = telemetry.ScrubString(cause.Error(), false)
	}
	c.mu.Unlock()

	// Cardinality budget: ONLY the bounded `reason` attribute (zero entity IDs).
	c.reconnectCounter.Add(ctx, 1, attribute.String("reason", reason))

	c.logEvent(ctx, slog.LevelWarn, "reconnecting", reason,
		slog.Int("attempt", attempt+1),
		slog.Int64("backoff_ms", delay.Milliseconds()),
	)
}

func (c *Client) setState(st State) {
	c.mu.Lock()
	c.state = st
	c.mu.Unlock()
}

func (c *Client) setConnected(info SessionInfo) {
	c.mu.Lock()
	c.state = StateConnected
	c.activeAcctID = info.AccountID
	c.activeServer = info.ServerName
	c.activeSessID = info.SessionID
	c.connectedSince = info.ConnectedAt
	c.lastError = ""
	c.mu.Unlock()
}

func (c *Client) setDisconnected() {
	c.mu.Lock()
	if c.state == StateConnected {
		c.state = StateDisconnected
	}
	c.connectedSince = time.Time{}
	c.activeSessID = ""
	c.mu.Unlock()
}

func (c *Client) setRevoked(err *RevokedError) {
	c.mu.Lock()
	c.state = StateRevoked
	c.connectedSince = time.Time{}
	c.activeSessID = ""
	if err != nil {
		c.revokedReason = firstNonEmpty(err.Reason, devices.CodeDeviceRevoked)
		c.lastError = err.Error()
	} else {
		c.revokedReason = devices.CodeDeviceRevoked
	}
	c.mu.Unlock()
}

func (c *Client) setStopped() {
	c.mu.Lock()
	if c.state != StateRevoked {
		c.state = StateStopped
	}
	c.connectedSince = time.Time{}
	c.activeSessID = ""
	c.mu.Unlock()
}

func (c *Client) setLastPingRTT(rtt time.Duration) {
	c.mu.Lock()
	c.lastPingRTT = rtt
	c.mu.Unlock()
}

func (c *Client) logEvent(ctx context.Context, level slog.Level, outcome, reason string, extra ...slog.Attr) {
	if c == nil || c.logger == nil {
		return
	}
	c.mu.RLock()
	acctID := c.activeAcctID
	c.mu.RUnlock()

	attrs := make([]slog.Attr, 0, 5+len(extra))
	attrs = append(attrs,
		slog.String("account_id", acctID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
	)
	if reason != "" {
		attrs = append(attrs, slog.String("reason", reason))
	}
	attrs = append(attrs, extra...)
	c.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

// limitedListener enforces the 256 concurrent stream limit on top of yamux.Session.
type limitedListener struct {
	net.Listener
	sem chan struct{}
}

func newLimitedListener(ln net.Listener, maxStreams int) *limitedListener {
	if maxStreams <= 0 {
		maxStreams = DefaultMaxConcurrentStreams
	}
	return &limitedListener{
		Listener: ln,
		sem:      make(chan struct{}, maxStreams),
	}
}

func (l *limitedListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.sem <- struct{}{}:
			return &trackedConn{Conn: conn, sem: l.sem}, nil
		default:
			_ = conn.Close()
		}
	}
}

type trackedConn struct {
	net.Conn
	sem  chan struct{}
	once sync.Once
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		<-c.sem
	})
	return err
}

// closeCaptureConn records the first websocket.CloseError observed on Read so
// mid-session `device_revoked` closures remain visible even after yamux maps
// transport errors to io.EOF.
type closeCaptureConn struct {
	net.Conn
	mu       sync.Mutex
	closeErr *websocket.CloseError
}

func (c *closeCaptureConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if err != nil {
		var ce websocket.CloseError
		if errors.As(err, &ce) {
			c.mu.Lock()
			if c.closeErr == nil {
				cp := ce
				c.closeErr = &cp
			}
			c.mu.Unlock()
		}
	}
	return n, err
}

func (c *closeCaptureConn) CloseError() *websocket.CloseError {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closeErr == nil {
		return nil
	}
	cp := *c.closeErr
	return &cp
}

func parseChallengeFrame(raw []byte) (nonce []byte, serverName string, err error) {
	if len(raw) == 0 {
		return nil, "", errors.New("empty challenge frame")
	}
	if len(raw) == devices.NonceSize && raw[0] != '{' {
		cp := make([]byte, devices.NonceSize)
		copy(cp, raw)
		return cp, "", nil
	}
	var ch HandshakeChallenge
	if err := json.Unmarshal(raw, &ch); err != nil {
		return nil, "", fmt.Errorf("decode challenge JSON: %w", err)
	}
	if ch.Protocol != "" && ch.Protocol != ProtocolVersion {
		return nil, "", fmt.Errorf("unsupported tunnel protocol %q", ch.Protocol)
	}
	decoded, ok := decodeKeyBytes(strings.TrimSpace(ch.Nonce), devices.NonceSize)
	if !ok {
		return nil, "", fmt.Errorf("challenge nonce must decode to %d bytes", devices.NonceSize)
	}
	return decoded, strings.TrimSpace(ch.ServerName), nil
}

func inspectUpgradeRevocation(resp *http.Response, deviceID string) *RevokedError {
	if resp == nil {
		return nil
	}
	if hdr := strings.TrimSpace(resp.Header.Get("X-Hugo-Error")); isRevokedCode(hdr) {
		return &RevokedError{DeviceID: deviceID, Code: devices.CodeDeviceRevoked, Reason: hdr}
	}
	if resp.Body == nil {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	_ = resp.Body.Close()
	if err != nil || len(body) == 0 {
		return nil
	}
	var payload struct {
		Code   string `json:"code"`
		Error  string `json:"error"`
		Reason string `json:"reason"`
		Detail string `json:"detail"`
	}
	if json.Unmarshal(body, &payload) != nil {
		return nil
	}
	if isRevokedCode(payload.Code) || isRevokedCode(payload.Error) || isRevokedCode(payload.Reason) {
		return &RevokedError{
			DeviceID: deviceID,
			Code:     devices.CodeDeviceRevoked,
			Reason:   firstNonEmpty(payload.Reason, payload.Detail, devices.CodeDeviceRevoked),
		}
	}
	return nil
}

func extractRevokedCloseError(err error, deviceID string) *RevokedError {
	if err == nil {
		return nil
	}
	var closeErr websocket.CloseError
	if errors.As(err, &closeErr) {
		if isRevokedCode(closeErr.Reason) {
			return &RevokedError{
				DeviceID:  deviceID,
				Code:      devices.CodeDeviceRevoked,
				Reason:    strings.TrimSpace(closeErr.Reason),
				CloseCode: closeErr.Code,
			}
		}
	}
	return nil
}

func isRevokedCode(s string) bool {
	low := strings.ToLower(strings.TrimSpace(s))
	if low == "" {
		return false
	}
	return low == devices.CodeDeviceRevoked || strings.Contains(low, devices.CodeDeviceRevoked)
}

func closeCodeOrDefault(err error, fallback string) string {
	var closeErr websocket.CloseError
	if errors.As(err, &closeErr) && strings.TrimSpace(closeErr.Reason) != "" {
		return strings.TrimSpace(closeErr.Reason)
	}
	return fallback
}

func sanitizeErr(err error, credential string) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if credential != "" {
		msg = strings.ReplaceAll(msg, credential, "[REDACTED]")
	}
	msg = telemetry.ScrubString(msg, false)
	return errors.New(msg)
}

func decodeKeyBytes(s string, wantLen int) ([]byte, bool) {
	if len(s) == wantLen*2 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == wantLen {
			return b, true
		}
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		if b, err := enc.DecodeString(s); err == nil && len(b) == wantLen {
			return b, true
		}
	}
	return nil, false
}

func parseScopes(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || r == ','
	})
	if len(parts) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		tok := strings.ToLower(strings.TrimSpace(p))
		if tok == "" {
			continue
		}
		if _, dup := seen[tok]; dup {
			continue
		}
		seen[tok] = struct{}{}
		out = append(out, tok)
	}
	return out
}

func isSafeHeaderToken(s string) bool {
	if s == "" || len(s) > maxHeaderValueLen {
		return false
	}
	for _, r := range s {
		if r < 0x21 || r == 0x7f {
			return false
		}
	}
	return true
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func cryptoRandFloat64() float64 {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0.5
	}
	// Uniform 53-bit mantissa in [0, 1).
	v := binary.BigEndian.Uint64(buf[:]) >> 11
	return float64(v) / (1 << 53)
}

// DeviceFile represents the non-secret ~/.hugo/device.json metadata file
// described in docs/spec/DESIGN.md §7. Private keys stay in ports.Secrets.
type DeviceFile struct {
	DeviceID   string `json:"device_id"`
	AccountID  string `json:"account_id,omitempty"`
	CloudURL   string `json:"cloud_url"`
	ServerName string `json:"server_name,omitempty"`
}

var (
	wiredClientsMu sync.RWMutex
	wiredClients   = make(map[*app.App]*Client)
)

// FromApp returns the tunnel Client wired onto a hugod App, or nil if unlinked.
func FromApp(a *app.App) *Client {
	if a == nil {
		return nil
	}
	wiredClientsMu.RLock()
	defer wiredClientsMu.RUnlock()
	return wiredClients[a]
}

// Wire attaches the outbound tunnel Client to hugod's App composition root
// (cmd/hugod/wire.go). When the daemon has not yet been linked to hugo-cloud
// (no device.json / HUGO_TUNNEL_URL + keychain device private key), Wire
// returns nil cleanly so local desktop mode operates offline without error.
func Wire(a *app.App) error {
	if a == nil || a.Secrets == nil {
		return nil
	}
	meta, ok, err := loadDeviceMetadata(a)
	if err != nil {
		return fmt.Errorf("tunnel/client wire: %w", err)
	}
	if !ok {
		return nil
	}

	rawKey, err := a.Secrets.Get(context.Background(), DevicePrivateKeySecretRef)
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("tunnel/client wire: load device private key: %w", err)
	}
	privKey, err := ParsePrivateKey(rawKey)
	if err != nil {
		return fmt.Errorf("tunnel/client wire: parse device private key: %w", err)
	}

	cred, _ := a.Secrets.Get(context.Background(), DeviceCredentialSecretRef)

	// Wire runs inside app.New immediately before `a.router = a.buildRouter()`.
	// Capturing the built router when app.New emits its post-router
	// "inf.inf_hugod_skeleton" log record establishes a strict happens-before
	// edge with zero data race on a.router under -race.
	var (
		routerVal         atomic.Pointer[http.Handler]
		startOnce         sync.Once
		runCtx, runCancel = context.WithCancel(context.Background())
		wg                sync.WaitGroup
	)
	lazyHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hp := routerVal.Load(); hp != nil && *hp != nil {
			(*hp).ServeHTTP(w, r)
			return
		}
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("hugod router initializing"))
	})

	c, err := New(Config{
		URL:          meta.CloudURL,
		ServerName:   meta.ServerName,
		DeviceID:     meta.DeviceID,
		AccountID:    meta.AccountID,
		PrivateKey:   privKey,
		Credential:   cred,
		LocalHandler: lazyHandler,
		Clock:        a.Clock,
		Telemetry:    a.Telemetry,
		Logger:       a.Logger,
	})
	if err != nil {
		runCancel()
		return fmt.Errorf("tunnel/client wire: %w", err)
	}

	wiredClientsMu.Lock()
	wiredClients[a] = c
	wiredClientsMu.Unlock()

	startClient := func(router http.Handler) {
		if router == nil {
			return
		}
		startOnce.Do(func() {
			routerVal.Store(&router)
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = c.Run(runCtx)
			}()
		})
	}

	if r := a.Router(); r != nil {
		startClient(r)
	} else if a.Logger != nil {
		a.Logger = slog.New(&routerReadyHandler{
			next:    a.Logger.Handler(),
			app:     a,
			onReady: startClient,
		})
	}

	a.AddCloseHook(func(_ context.Context) error {
		runCancel()
		wg.Wait()
		wiredClientsMu.Lock()
		delete(wiredClients, a)
		wiredClientsMu.Unlock()
		return nil
	})

	return nil
}

type routerReadyHandler struct {
	next    slog.Handler
	app     *app.App
	onReady func(http.Handler)
}

func (h *routerReadyHandler) Enabled(ctx context.Context, level slog.Level) bool {
	if r := h.app.Router(); r != nil {
		h.onReady(r)
	}
	return h.next.Enabled(ctx, level)
}

func (h *routerReadyHandler) Handle(ctx context.Context, rec slog.Record) error {
	if r := h.app.Router(); r != nil {
		h.onReady(r)
	}
	return h.next.Handle(ctx, rec)
}

func (h *routerReadyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &routerReadyHandler{next: h.next.WithAttrs(attrs), app: h.app, onReady: h.onReady}
}

func (h *routerReadyHandler) WithGroup(name string) slog.Handler {
	return &routerReadyHandler{next: h.next.WithGroup(name), app: h.app, onReady: h.onReady}
}

func loadDeviceMetadata(a *app.App) (DeviceFile, bool, error) {
	var meta DeviceFile
	if dir := strings.TrimSpace(a.Config.DataDir); dir != "" {
		path := filepath.Join(dir, DeviceConfigFile)
		data, err := os.ReadFile(path)
		if err == nil {
			if err := json.Unmarshal(data, &meta); err != nil {
				return DeviceFile{}, false, fmt.Errorf("parse %s: %w", DeviceConfigFile, err)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return DeviceFile{}, false, fmt.Errorf("read %s: %w", DeviceConfigFile, err)
		}
	}

	if envURL := strings.TrimSpace(os.Getenv("HUGO_TUNNEL_URL")); envURL != "" && meta.CloudURL == "" {
		meta.CloudURL = envURL
	}
	if envID := strings.TrimSpace(os.Getenv("HUGO_DEVICE_ID")); envID != "" && meta.DeviceID == "" {
		meta.DeviceID = envID
	}

	if strings.TrimSpace(meta.DeviceID) == "" || strings.TrimSpace(meta.CloudURL) == "" {
		return DeviceFile{}, false, nil
	}
	return meta, true, nil
}
