// Package hub implements the hugo-cloud tunnel hub (TUN-HUB): WebSocket
// upgrade on GET /api/v1/tunnel (subprotocol hugo.tunnel.v1), Ed25519 device
// challenge-response authentication backed by internal/auth/devices, yamux
// multiplexing (cloud = client, bot = server; 20 s keepalive; 256 concurrent
// stream cap; 16 MB request body cap), a race-free tenant-isolated session
// registry, bot.presence publication, live device.revoked eviction, and CR-009
// client version policy handshake and eviction hooks (CAP-UPDATE-GATE).
package hub

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/hashicorp/yamux"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// Protocol, close-code, and limit constants for the hugo.tunnel.v1 hub.
const (
	// Subprotocol is the WebSocket subprotocol negotiated on GET /api/v1/tunnel.
	Subprotocol = "hugo.tunnel.v1"

	// CloseCodeUnauthorized is the WebSocket close code sent on failed device
	// challenge verification, handshake timeout, invalid subprotocol, or
	// device revocation (DESIGN.md §6, INFRA.md).
	CloseCodeUnauthorized = websocket.StatusCode(4401)

	// CloseCodeForceUpdate is the WebSocket close code sent when CR-009 client
	// version policy enforcement (CAP-UPDATE-GATE) refuses a handshake or
	// evicts an active session below min_supported_version.
	CloseCodeForceUpdate = websocket.StatusCode(4426)

	// CloseCodeReplaced is the WebSocket close code sent to a superseded
	// session when the same device establishes a fresh authenticated tunnel.
	CloseCodeReplaced = websocket.StatusGoingAway

	// DefaultHandshakeTimeout bounds the challenge-response exchange after
	// WebSocket upgrade.
	DefaultHandshakeTimeout = 10 * time.Second

	// DefaultKeepAliveInterval is the yamux keepalive interval (DESIGN.md §6).
	DefaultKeepAliveInterval = 20 * time.Second

	// DefaultMaxStreams caps concurrent yamux streams per device (DESIGN.md §6).
	DefaultMaxStreams = 256

	// DefaultMaxBodyBytes caps forwarded HTTP request body bytes (DESIGN.md §6).
	DefaultMaxBodyBytes int64 = 16 << 20 // 16 MiB

	// DefaultCloseGrace bounds waiting for a peer WebSocket Close reply before
	// forcing immediate socket teardown.
	DefaultCloseGrace = 1 * time.Second

	// maxHandshakeBytes bounds JSON handshake frames before switching to yamux.
	maxHandshakeBytes = 64 << 10

	// maxAnnouncedBots caps the number of bot IDs a device may announce on one
	// handshake frame to bound presence event fan-out.
	maxAnnouncedBots = 64
)

// Sentinel errors returned by session, stream, and body-limit operations.
var (
	// ErrStreamLimitExceeded is returned by Session.OpenStream when a device
	// already has MaxStreams concurrent streams open.
	ErrStreamLimitExceeded = errors.New("tunnel/hub: concurrent stream limit exceeded")

	// ErrBodyTooLarge is returned when a forwarded request body exceeds
	// MaxBodyBytes (16 MiB by default).
	ErrBodyTooLarge = errors.New("tunnel/hub: request body exceeds maximum allowed size")

	// ErrSessionClosed is returned when opening a stream on a closed session.
	ErrSessionClosed = errors.New("tunnel/hub: tunnel session closed")

	// ErrVerifierUnavailable is returned internally when the hub has no device
	// challenge verifier configured (fail-closed).
	ErrVerifierUnavailable = errors.New("tunnel/hub: device challenge verifier unavailable")
)

// SessionInfo is an immutable, secret-free snapshot of an active tunnel session.
type SessionInfo struct {
	ID           string           `json:"session_id"`
	DeviceID     string           `json:"device_id"`
	AccountID    string           `json:"account_id"`
	DeviceName   string           `json:"device_name,omitempty"`
	DeviceKind   string           `json:"device_kind,omitempty"`
	Version      string           `json:"version,omitempty"`
	Platform     prodcap.Platform `json:"platform,omitempty"`
	BotIDs       []string         `json:"bot_ids,omitempty"`
	Replica      string           `json:"replica"`
	ActiveStream int              `json:"active_streams"`
	MaxStreams   int              `json:"max_streams"`
	MaxBodyBytes int64            `json:"max_body_bytes"`
	ConnectedAt  time.Time        `json:"connected_at"`
}

// Session represents one live, Ed25519-authenticated yamux-over-WebSocket
// tunnel session for a paired hugod device.
type Session struct {
	id           string
	deviceID     string
	accountID    string
	deviceName   string
	deviceKind   string
	version      string
	platform     prodcap.Platform
	botIDs       []string
	replica      string
	connectedAt  time.Time
	maxStreams   int
	maxBodyBytes int64
	keepAlive    time.Duration
	closeGrace   time.Duration

	stateMu       sync.Mutex
	ws            *websocket.Conn
	yamux         *yamux.Session
	cancel        context.CancelFunc
	readyGate     chan struct{}
	readyGateDone bool

	streamSem     chan struct{}
	activeStreams atomic.Int64
	closed        atomic.Bool
	superseded    atomic.Bool
	evicted       atomic.Bool
	closeOnce     sync.Once

	eventMu             sync.Mutex
	announcedOnline     bool
	announcedOffline    bool
	metricActive        atomic.Bool
	lastTouchedUnixNano atomic.Int64
	predecessor         atomic.Pointer[Session]
}

type sessionParams struct {
	id           string
	deviceID     string
	accountID    string
	deviceName   string
	deviceKind   string
	version      string
	platform     prodcap.Platform
	botIDs       []string
	replica      string
	connectedAt  time.Time
	maxStreams   int
	maxBodyBytes int64
	keepAlive    time.Duration
	closeGrace   time.Duration
	ws           *websocket.Conn
	yamux        *yamux.Session
	cancel       context.CancelFunc
}

func newSession(p sessionParams) *Session {
	maxStreams := p.maxStreams
	if maxStreams <= 0 {
		maxStreams = DefaultMaxStreams
	}
	maxBody := p.maxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}
	keepAlive := p.keepAlive
	if keepAlive <= 0 {
		keepAlive = DefaultKeepAliveInterval
	}
	closeGrace := p.closeGrace
	if closeGrace <= 0 {
		closeGrace = DefaultCloseGrace
	}
	botIDs := append([]string(nil), p.botIDs...)
	readyGate := make(chan struct{})
	readyGateDone := false
	if p.yamux != nil {
		close(readyGate)
		readyGateDone = true
	}
	return &Session{
		id:            p.id,
		deviceID:      p.deviceID,
		accountID:     p.accountID,
		deviceName:    p.deviceName,
		deviceKind:    p.deviceKind,
		version:       p.version,
		platform:      p.platform,
		botIDs:        botIDs,
		replica:       p.replica,
		connectedAt:   p.connectedAt.UTC(),
		maxStreams:    maxStreams,
		maxBodyBytes:  maxBody,
		keepAlive:     keepAlive,
		closeGrace:    closeGrace,
		ws:            p.ws,
		yamux:         p.yamux,
		cancel:        p.cancel,
		readyGate:     readyGate,
		readyGateDone: readyGateDone,
		streamSem:     make(chan struct{}, maxStreams),
	}
}

func (s *Session) closeReadyGateLocked() {
	if !s.readyGateDone && s.readyGate != nil {
		close(s.readyGate)
		s.readyGateDone = true
	}
}

func (s *Session) activate(ymx *yamux.Session, cancel context.CancelFunc) bool {
	s.stateMu.Lock()
	if s.closed.Load() {
		s.stateMu.Unlock()
		if ymx != nil {
			_ = ymx.Close()
		}
		if cancel != nil {
			cancel()
		}
		return false
	}
	s.yamux = ymx
	s.cancel = cancel
	s.closeReadyGateLocked()
	s.stateMu.Unlock()
	return true
}

func (s *Session) getYamux() *yamux.Session {
	s.stateMu.Lock()
	ymx := s.yamux
	s.stateMu.Unlock()
	return ymx
}

// ID returns the unique hub-assigned identifier for this session instance.
func (s *Session) ID() string { return s.id }

// DeviceID returns the authenticated device ULID.
func (s *Session) DeviceID() string { return s.deviceID }

// AccountID returns the authenticated tenant account ULID owning the device.
func (s *Session) AccountID() string { return s.accountID }

// Version returns the client build version reported by the device.
func (s *Session) Version() string { return s.version }

// Platform returns the client platform reported by the device.
func (s *Session) Platform() prodcap.Platform { return s.platform }

// BotIDs returns a defensive copy of the bot IDs announced by this device.
func (s *Session) BotIDs() []string { return append([]string(nil), s.botIDs...) }

// Replica returns the hub replica identifier hosting this session.
func (s *Session) Replica() string { return s.replica }

// ConnectedAt returns the UTC timestamp when this session completed authentication.
func (s *Session) ConnectedAt() time.Time { return s.connectedAt }

// MaxStreams returns the maximum concurrent yamux streams allowed on this session.
func (s *Session) MaxStreams() int { return s.maxStreams }

// MaxBodyBytes returns the maximum request body size in bytes for this session.
func (s *Session) MaxBodyBytes() int64 { return s.maxBodyBytes }

// KeepAlive returns the yamux keepalive interval for this session.
func (s *Session) KeepAlive() time.Duration { return s.keepAlive }

// ActiveStreams returns the current number of open cloud-initiated yamux streams.
func (s *Session) ActiveStreams() int { return int(s.activeStreams.Load()) }

// IsClosed reports whether this session has been closed.
func (s *Session) IsClosed() bool {
	if s.closed.Load() {
		return true
	}
	ymx := s.getYamux()
	return ymx != nil && ymx.IsClosed()
}

// Snapshot returns an immutable metadata view of this session.
func (s *Session) Snapshot() SessionInfo {
	return SessionInfo{
		ID:           s.id,
		DeviceID:     s.deviceID,
		AccountID:    s.accountID,
		DeviceName:   s.deviceName,
		DeviceKind:   s.deviceKind,
		Version:      s.version,
		Platform:     s.platform,
		BotIDs:       s.BotIDs(),
		Replica:      s.replica,
		ActiveStream: s.ActiveStreams(),
		MaxStreams:   s.maxStreams,
		MaxBodyBytes: s.maxBodyBytes,
		ConnectedAt:  s.connectedAt,
	}
}

// OpenStream opens one cloud-to-bot yamux stream, enforcing the per-device
// MaxStreams (256) concurrency cap. Callers must close the returned net.Conn
// to release its stream slot.
func (s *Session) OpenStream(ctx context.Context) (net.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case <-s.readyGate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	ymx := s.getYamux()
	if s.IsClosed() || ymx == nil {
		return nil, ErrSessionClosed
	}

	select {
	case s.streamSem <- struct{}{}:
	default:
		return nil, ErrStreamLimitExceeded
	}

	stream, err := ymx.OpenStream()
	if err != nil {
		<-s.streamSem
		if s.IsClosed() || errors.Is(err, yamux.ErrSessionShutdown) {
			return nil, ErrSessionClosed
		}
		return nil, fmt.Errorf("tunnel/hub: open yamux stream: %w", err)
	}

	s.activeStreams.Add(1)
	return &trackedStream{
		Stream: stream,
		onClose: func() {
			s.activeStreams.Add(-1)
			<-s.streamSem
		},
	}, nil
}

// LimitBody wraps r so reading more than s.MaxBodyBytes() fails with ErrBodyTooLarge.
func (s *Session) LimitBody(r io.Reader) io.ReadCloser {
	return NewLimitedBodyReader(r, s.maxBodyBytes)
}

// Ping verifies liveness of the underlying yamux session.
func (s *Session) Ping() (time.Duration, error) {
	<-s.readyGate
	ymx := s.getYamux()
	if s.IsClosed() || ymx == nil {
		return 0, ErrSessionClosed
	}
	return ymx.Ping()
}

// Close closes the session cleanly with WebSocket StatusNormalClosure.
func (s *Session) Close() error {
	return s.CloseWithCode(websocket.StatusNormalClosure, "session_closed")
}

// CloseWithCode delivers a WebSocket Close frame with the given status code
// and reason, then shuts down the yamux session and cancels the connection
// context. Safe to call concurrently and idempotent.
func (s *Session) CloseWithCode(code websocket.StatusCode, reason string) error {
	s.closeOnce.Do(func() {
		s.stateMu.Lock()
		s.closed.Store(true)
		ymx := s.yamux
		cancel := s.cancel
		s.closeReadyGateLocked()
		s.stateMu.Unlock()

		if s.ws != nil {
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = s.ws.Close(code, reason)
			}()
			select {
			case <-done:
			case <-time.After(s.closeGrace):
				// coder/websocket bounds Close() internally (5 s); return after
				// closeGrace so eviction/shutdown is never stalled by a silent peer.
			}
		}
		if ymx != nil {
			_ = ymx.Close()
		}
		if cancel != nil {
			cancel()
		}
	})
	return nil
}

func (s *Session) markSuperseded() { s.superseded.Store(true) }
func (s *Session) isSuperseded() bool {
	return s.superseded.Load()
}

func (s *Session) markEvicted() { s.evicted.Store(true) }
func (s *Session) isEvicted() bool {
	return s.evicted.Load()
}

// setPredecessor links prev onto s's predecessor chain. Called under
// Registry.mu during Register so any concurrent eviction or subsequent
// replacement observes the link atomically without lock nesting against eventMu.
func (s *Session) setPredecessor(prev *Session) {
	if s == nil || prev == nil || prev == s {
		return
	}
	s.predecessor.Store(prev)
}

// detachPredecessor atomically claims and clears s's immediate predecessor
// link so at most one goroutine ever walks or emits offline for that link.
func (s *Session) detachPredecessor() *Session {
	if s == nil {
		return nil
	}
	return s.predecessor.Swap(nil)
}

// clearPredecessorChain detaches every ancestor link once s itself has
// announced online and assumed ownership of the device's online presence.
func (s *Session) clearPredecessorChain() {
	for cur := s.detachPredecessor(); cur != nil; cur = cur.detachPredecessor() {
	}
}

type trackedStream struct {
	*yamux.Stream
	once    sync.Once
	onClose func()
}

func (ts *trackedStream) Close() error {
	err := ts.Stream.Close()
	ts.once.Do(func() {
		if ts.onClose != nil {
			ts.onClose()
		}
	})
	return err
}

// LimitedBodyReader wraps an io.Reader and enforces a strict byte cap
// (DefaultMaxBodyBytes = 16 MiB by default), returning ErrBodyTooLarge once
// more than maxBytes bytes are read.
type LimitedBodyReader struct {
	r         io.Reader
	closer    io.Closer
	remaining int64
	exceeded  bool
}

// NewLimitedBodyReader returns a reader enforcing maxBytes (defaults to
// DefaultMaxBodyBytes when maxBytes <= 0).
func NewLimitedBodyReader(r io.Reader, maxBytes int64) *LimitedBodyReader {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	closer, _ := r.(io.Closer)
	return &LimitedBodyReader{
		r:         r,
		closer:    closer,
		remaining: maxBytes,
	}
}

// Read implements io.Reader, returning ErrBodyTooLarge if the stream yields
// more than maxBytes bytes.
func (l *LimitedBodyReader) Read(p []byte) (int, error) {
	if l.exceeded {
		return 0, ErrBodyTooLarge
	}
	if len(p) == 0 {
		return 0, nil
	}
	if l.remaining == 0 {
		var probe [1]byte
		n, err := l.r.Read(probe[:])
		if n > 0 {
			l.exceeded = true
			return 0, ErrBodyTooLarge
		}
		return 0, err
	}
	limit := len(p)
	if int64(limit) > l.remaining {
		limit = int(l.remaining)
	}
	n, err := l.r.Read(p[:limit])
	l.remaining -= int64(n)
	if l.remaining == 0 && err == nil {
		// Check whether an additional byte is immediately available when the
		// caller passed a larger buffer than remaining.
		if len(p) > limit {
			var probe [1]byte
			extra, perr := l.r.Read(probe[:])
			if extra > 0 {
				l.exceeded = true
				return n, ErrBodyTooLarge
			}
			if perr != nil {
				return n, perr
			}
		}
	}
	return n, err
}

// Close closes the underlying reader if it implements io.Closer.
func (l *LimitedBodyReader) Close() error {
	if l.closer != nil {
		return l.closer.Close()
	}
	return nil
}

// ReadLimitedBody reads all bytes from r up to maxBytes (defaulting to
// DefaultMaxBodyBytes). If r yields more than maxBytes bytes, it returns
// ErrBodyTooLarge without allocating unbounded memory.
func ReadLimitedBody(r io.Reader, maxBytes int64) ([]byte, error) {
	if r == nil {
		return nil, nil
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBodyBytes
	}
	lr := io.LimitReader(r, maxBytes+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrBodyTooLarge
	}
	return data, nil
}

// Registry is a concurrency-safe, tenant-isolated registry of active device
// tunnel sessions hosted on this hugo-cloud-hub replica.
type Registry struct {
	mu        sync.RWMutex
	byDevice  map[string]*Session
	byAccount map[string]map[string]*Session
}

// NewRegistry constructs an empty session Registry.
func NewRegistry() *Registry {
	return &Registry{
		byDevice:  make(map[string]*Session),
		byAccount: make(map[string]map[string]*Session),
	}
}

// Register atomically registers s for s.DeviceID(). If another session was
// already active for that device, it is replaced and returned so the caller
// can close it gracefully.
func (r *Registry) Register(s *Session) (replaced *Session) {
	if s == nil || s.deviceID == "" || s.accountID == "" {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	if prev, ok := r.byDevice[s.deviceID]; ok && prev != nil {
		replaced = prev
		// Mark prev superseded and link it onto s's predecessor chain
		// atomically under r.mu BEFORE any concurrent eviction, Hub.Close, or
		// subsequent reconnect can observe s in r.byDevice.
		prev.markSuperseded()
		s.setPredecessor(prev)
		r.deleteFromAccountLocked(prev.accountID, prev.deviceID)
	}
	r.byDevice[s.deviceID] = s
	acctMap, ok := r.byAccount[s.accountID]
	if !ok {
		acctMap = make(map[string]*Session)
		r.byAccount[s.accountID] = acctMap
	}
	acctMap[s.deviceID] = s
	return replaced
}

// RemoveIfMatch removes deviceID from the registry only if its current session
// ID equals sessionID. Returns true when a matching session was removed.
func (r *Registry) RemoveIfMatch(deviceID, sessionID string) bool {
	if deviceID == "" || sessionID == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	cur, ok := r.byDevice[deviceID]
	if !ok || cur == nil || cur.id != sessionID {
		return false
	}
	delete(r.byDevice, deviceID)
	r.deleteFromAccountLocked(cur.accountID, deviceID)
	return true
}

// RemoveDevice atomically removes and returns the active session for deviceID,
// marking it evicted under r.mu so ServeHTTP observes eviction ownership
// atomically if RemoveIfMatch loses the race.
func (r *Registry) RemoveDevice(deviceID string) (*Session, bool) {
	if deviceID == "" {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	cur, ok := r.byDevice[deviceID]
	if !ok || cur == nil {
		return nil, false
	}
	cur.markEvicted()
	delete(r.byDevice, deviceID)
	r.deleteFromAccountLocked(cur.accountID, deviceID)
	return cur, true
}

// RemoveAccountDevice atomically removes and returns the active session for
// deviceID only when it belongs to accountID (strict tenant isolation),
// marking it evicted under r.mu.
func (r *Registry) RemoveAccountDevice(accountID, deviceID string) (*Session, bool) {
	if accountID == "" || deviceID == "" {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	acctMap, ok := r.byAccount[accountID]
	if !ok {
		return nil, false
	}
	cur, ok := acctMap[deviceID]
	if !ok || cur == nil {
		return nil, false
	}
	cur.markEvicted()
	delete(r.byDevice, deviceID)
	r.deleteFromAccountLocked(accountID, deviceID)
	return cur, true
}

// RemoveMatching atomically removes and returns all active sessions matching
// predicate, marking each removed session evicted under r.mu.
func (r *Registry) RemoveMatching(match func(SessionInfo) bool) []*Session {
	if match == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	var matched []*Session
	for devID, sess := range r.byDevice {
		if sess == nil {
			continue
		}
		if match(sess.Snapshot()) {
			sess.markEvicted()
			matched = append(matched, sess)
			delete(r.byDevice, devID)
			r.deleteFromAccountLocked(sess.accountID, devID)
		}
	}
	return matched
}

// DrainAll atomically removes and returns every active session in the registry,
// marking each drained session evicted under r.mu.
func (r *Registry) DrainAll() []*Session {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := make([]*Session, 0, len(r.byDevice))
	for _, sess := range r.byDevice {
		if sess != nil {
			sess.markEvicted()
			out = append(out, sess)
		}
	}
	r.byDevice = make(map[string]*Session)
	r.byAccount = make(map[string]map[string]*Session)
	return out
}

// Get returns the active session for deviceID regardless of tenant. Intended
// only for internal hub lifecycle and revocation paths; tenant-facing callers
// must use GetForAccount or GetFromContext.
func (r *Registry) Get(deviceID string) (*Session, bool) {
	if deviceID == "" {
		return nil, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	sess, ok := r.byDevice[deviceID]
	return sess, ok && sess != nil
}

// GetForAccount returns the active session for deviceID strictly scoped to
// accountID. Missing sessions or sessions owned by a different tenant return
// ports.ErrNotFound without leaking cross-tenant existence.
func (r *Registry) GetForAccount(accountID, deviceID string) (*Session, error) {
	accountID = strings.TrimSpace(accountID)
	deviceID = strings.TrimSpace(deviceID)
	if accountID == "" {
		return nil, ports.ErrMissingAccount
	}
	if deviceID == "" {
		return nil, ports.ErrNotFound
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	acctMap, ok := r.byAccount[accountID]
	if !ok {
		return nil, ports.ErrNotFound
	}
	sess, ok := acctMap[deviceID]
	if !ok || sess == nil || sess.accountID != accountID {
		return nil, ports.ErrNotFound
	}
	return sess, nil
}

// GetFromContext resolves the active session for deviceID scoped to the
// account ID carried on ctx via ports.WithAccount.
func (r *Registry) GetFromContext(ctx context.Context, deviceID string) (*Session, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	return r.GetForAccount(accountID, deviceID)
}

// ListForAccount returns sorted snapshots of all active sessions belonging to
// accountID.
func (r *Registry) ListForAccount(accountID string) []SessionInfo {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()

	acctMap, ok := r.byAccount[accountID]
	if !ok || len(acctMap) == 0 {
		return nil
	}
	out := make([]SessionInfo, 0, len(acctMap))
	for _, sess := range acctMap {
		if sess != nil {
			out = append(out, sess.Snapshot())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeviceID < out[j].DeviceID })
	return out
}

// ListAll returns sorted snapshots of all active sessions across accounts.
func (r *Registry) ListAll() []SessionInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()

	out := make([]SessionInfo, 0, len(r.byDevice))
	for _, sess := range r.byDevice {
		if sess != nil {
			out = append(out, sess.Snapshot())
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeviceID < out[j].DeviceID })
	return out
}

// Count returns the total number of active device sessions on this replica.
func (r *Registry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byDevice)
}

// CountForAccount returns the number of active device sessions for accountID.
func (r *Registry) CountForAccount(accountID string) int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.byAccount[strings.TrimSpace(accountID)])
}

func (r *Registry) deleteFromAccountLocked(accountID, deviceID string) {
	acctMap, ok := r.byAccount[accountID]
	if !ok {
		return
	}
	delete(acctMap, deviceID)
	if len(acctMap) == 0 {
		delete(r.byAccount, accountID)
	}
}
