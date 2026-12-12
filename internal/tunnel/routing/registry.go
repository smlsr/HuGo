// Package routing implements multi-replica tunnel routing over Redis
// (TUN-ROUTING): mapping device_id -> holding hub replica address in Redis
// with a 30 s TTL refreshed by the holder, and forwarding requests across
// replicas over an authenticated internal HTTP hop with streaming preserved.
package routing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/inference/stage"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/internal/tunnel/hub"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Default registry timings, key prefix, and App.Repos registration keys.
const (
	// DefaultTTL is the Redis lease duration for a device_id -> replica mapping.
	DefaultTTL = 30 * time.Second

	// DefaultRefreshInterval is how often the holding replica refreshes its
	// active device route TTLs in Redis.
	DefaultRefreshInterval = 10 * time.Second

	// DefaultKeyPrefix namespaces tunnel route keys in Redis.
	DefaultKeyPrefix = "hugo:tunnel:route:"

	// RepoNameRegistry is the App.Repos registration key for *Registry.
	RepoNameRegistry = "tunnel.routing.registry"

	// RepoNameHopper is the App.Repos registration key for *Hopper.
	RepoNameHopper = "tunnel.routing.hopper"
)

// Redis Lua scripts for atomic route writes, compare-and-refresh, and
// compare-and-delete so a stale holder never clobbers a newer session on
// another replica.
const (
	setRouteLuaScript = `
local ttl = tonumber(ARGV[2])
if not ttl or ttl <= 0 then
  return redis.error_reply("ERR invalid ttl")
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ttl)
return 1
`
	getRouteLuaScript = `
return redis.call('GET', KEYS[1])
`
	compareAndRefreshLuaScript = `
local ttl = tonumber(ARGV[2])
if not ttl or ttl <= 0 then
  return redis.error_reply("ERR invalid ttl")
end
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('PEXPIRE', KEYS[1], ttl)
end
return 0
`
	compareAndDeleteLuaScript = `
if redis.call('GET', KEYS[1]) == ARGV[1] then
  return redis.call('DEL', KEYS[1])
end
return 0
`
)

// Route identifies the hub replica currently holding a device's tunnel session.
type Route struct {
	DeviceID  string `json:"device_id"`
	AccountID string `json:"account_id"`
	SessionID string `json:"session_id"`
	ReplicaID string `json:"replica_id"`
	Address   string `json:"address"`
}

// Store abstracts the minimal Redis key-value primitives required by Registry
// so production uses Redis over RESP2/TLS and unit tests can share an
// in-memory MemoryStore driven by a deterministic ports.Clock.
type Store interface {
	Set(ctx context.Context, key, value string, ttl time.Duration) error
	Get(ctx context.Context, key string) (string, bool, error)
	CompareAndRefresh(ctx context.Context, key, expectedValue string, ttl time.Duration) (bool, error)
	CompareAndDelete(ctx context.Context, key, expectedValue string) (bool, error)
	Ping(ctx context.Context) error
	Close() error
}

// RedisStore implements Store over stage.RedisBackend (including pooled
// RESP2/TLS connections via stage.NewRESPClient).
type RedisStore struct {
	backend stage.RedisBackend
}

var _ Store = (*RedisStore)(nil)

// NewRedisStore wraps an existing stage.RedisBackend as a routing Store.
func NewRedisStore(backend stage.RedisBackend) (*RedisStore, error) {
	if backend == nil {
		return nil, fmt.Errorf("%w: tunnel/routing: redis backend is required", ports.ErrInvalidInput)
	}
	return &RedisStore{backend: backend}, nil
}

// NewRedisStoreFromURL constructs a pooled RESP2/TLS RedisStore from cfg.
func NewRedisStoreFromURL(cfg stage.RESPClientConfig) (*RedisStore, error) {
	client, err := stage.NewRESPClient(cfg)
	if err != nil {
		return nil, err
	}
	return &RedisStore{backend: client}, nil
}

// Set writes key=value with millisecond TTL atomically.
func (s *RedisStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	ms := ttlMilliseconds(ttl)
	if ms <= 0 {
		return fmt.Errorf("%w: tunnel/routing: ttl must be positive", ports.ErrInvalidInput)
	}
	_, err := s.backend.Eval(ctx, setRouteLuaScript, []string{key}, value, strconv.FormatInt(ms, 10))
	return err
}

// Get retrieves key's value if present and unexpired.
func (s *RedisStore) Get(ctx context.Context, key string) (string, bool, error) {
	reply, err := s.backend.Eval(ctx, getRouteLuaScript, []string{key})
	if err != nil {
		return "", false, err
	}
	if reply == nil {
		return "", false, nil
	}
	val, ok := reply.(string)
	if !ok {
		return "", false, errors.New("tunnel/routing: unexpected redis GET response type")
	}
	return val, true, nil
}

// CompareAndRefresh refreshes key's TTL only when its stored value matches
// expectedValue. Returns true if the TTL was updated.
func (s *RedisStore) CompareAndRefresh(ctx context.Context, key, expectedValue string, ttl time.Duration) (bool, error) {
	ms := ttlMilliseconds(ttl)
	if ms <= 0 {
		return false, fmt.Errorf("%w: tunnel/routing: ttl must be positive", ports.ErrInvalidInput)
	}
	reply, err := s.backend.Eval(ctx, compareAndRefreshLuaScript, []string{key}, expectedValue, strconv.FormatInt(ms, 10))
	if err != nil {
		return false, err
	}
	n, ok := reply.(int64)
	if !ok {
		return false, errors.New("tunnel/routing: unexpected redis PEXPIRE response type")
	}
	return n == 1, nil
}

// CompareAndDelete deletes key only when its stored value matches
// expectedValue. Returns true if the key was deleted.
func (s *RedisStore) CompareAndDelete(ctx context.Context, key, expectedValue string) (bool, error) {
	reply, err := s.backend.Eval(ctx, compareAndDeleteLuaScript, []string{key}, expectedValue)
	if err != nil {
		return false, err
	}
	n, ok := reply.(int64)
	if !ok {
		return false, errors.New("tunnel/routing: unexpected redis DEL response type")
	}
	return n == 1, nil
}

// Ping verifies Redis connectivity.
func (s *RedisStore) Ping(ctx context.Context) error {
	return s.backend.Ping(ctx)
}

// Close closes the underlying Redis connection pool.
func (s *RedisStore) Close() error {
	return s.backend.Close()
}

type memoryItem struct {
	value     string
	expiresAt time.Time
}

// MemoryStore is a concurrency-safe in-memory Store driven by ports.Clock.
// Multiple in-process hub replicas can share one MemoryStore in tests to
// exercise multi-replica routing and deterministic TTL expiry.
type MemoryStore struct {
	mu     sync.Mutex
	clock  ports.Clock
	closed bool
	items  map[string]memoryItem
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore constructs a MemoryStore backed by clock (defaults to RealClock).
func NewMemoryStore(clock ports.Clock) *MemoryStore {
	if clock == nil {
		clock = ports.RealClock{}
	}
	return &MemoryStore{
		clock: clock,
		items: make(map[string]memoryItem),
	}
}

// Set stores key=value expiring at clock.Now() + ttl.
func (m *MemoryStore) Set(ctx context.Context, key, value string, ttl time.Duration) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if ttl <= 0 {
		return fmt.Errorf("%w: tunnel/routing: ttl must be positive", ports.ErrInvalidInput)
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("tunnel/routing: memory store closed")
	}
	m.items[key] = memoryItem{
		value:     value,
		expiresAt: now.Add(ttl),
	}
	return nil
}

// Get returns key's value if present and not expired according to m.clock.
func (m *MemoryStore) Get(ctx context.Context, key string) (string, bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", false, errors.New("tunnel/routing: memory store closed")
	}
	it, ok := m.items[key]
	if !ok {
		return "", false, nil
	}
	if !now.Before(it.expiresAt) {
		delete(m.items, key)
		return "", false, nil
	}
	return it.value, true, nil
}

// CompareAndRefresh updates key's expiry when unexpired and equal to expectedValue.
func (m *MemoryStore) CompareAndRefresh(ctx context.Context, key, expectedValue string, ttl time.Duration) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	if ttl <= 0 {
		return false, fmt.Errorf("%w: tunnel/routing: ttl must be positive", ports.ErrInvalidInput)
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false, errors.New("tunnel/routing: memory store closed")
	}
	it, ok := m.items[key]
	if !ok {
		return false, nil
	}
	if !now.Before(it.expiresAt) {
		delete(m.items, key)
		return false, nil
	}
	if it.value != expectedValue {
		return false, nil
	}
	it.expiresAt = now.Add(ttl)
	m.items[key] = it
	return true, nil
}

// CompareAndDelete removes key when unexpired and equal to expectedValue.
func (m *MemoryStore) CompareAndDelete(ctx context.Context, key, expectedValue string) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	now := m.clock.Now().UTC()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false, errors.New("tunnel/routing: memory store closed")
	}
	it, ok := m.items[key]
	if !ok {
		return false, nil
	}
	if !now.Before(it.expiresAt) {
		delete(m.items, key)
		return false, nil
	}
	if it.value != expectedValue {
		return false, nil
	}
	delete(m.items, key)
	return true, nil
}

// Ping succeeds while the store is open.
func (m *MemoryStore) Ping(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return errors.New("tunnel/routing: memory store closed")
	}
	return nil
}

// Close marks the store closed and drops all items.
func (m *MemoryStore) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.closed = true
	m.items = nil
	return nil
}

// RegistryConfig configures a multi-replica tunnel route Registry.
type RegistryConfig struct {
	// Store is the Redis-backed key-value store (required).
	Store Store

	// ReplicaID identifies this hub replica (defaults to hostname).
	ReplicaID string

	// ReplicaAddr is the internal HTTP base URL peers use to hop requests to
	// this replica (e.g. "http://10.0.0.12:8080"). Required for Register.
	ReplicaAddr string

	// KeyPrefix prefixes Redis keys (defaults to DefaultKeyPrefix).
	KeyPrefix string

	// TTL is the route expiry duration in Redis (defaults to DefaultTTL = 30 s).
	TTL time.Duration

	// RefreshInterval is how often Run refreshes locally held route TTLs
	// (defaults to DefaultRefreshInterval = 10 s, or TTL/3 when TTL < 30 s).
	RefreshInterval time.Duration

	// Clock supplies timestamps (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger emits structured tun.tun_routing logs (zero secrets).
	Logger *slog.Logger

	// TracerProvider optionally enables OpenTelemetry spans.
	TracerProvider trace.TracerProvider
}

type heldRoute struct {
	route   Route
	encoded string
}

// Registry maintains device_id -> replica address routes in Redis with a 30 s
// TTL refreshed by the holding replica, and resolves routes for incoming
// forwards on any replica.
type Registry struct {
	store           Store
	replicaID       string
	replicaAddr     string
	keyPrefix       string
	ttl             time.Duration
	refreshInterval time.Duration
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer

	mu   sync.RWMutex
	held map[string]heldRoute
}

// NewRegistry constructs a Registry from cfg.
func NewRegistry(cfg RegistryConfig) (*Registry, error) {
	if cfg.Store == nil {
		return nil, fmt.Errorf("%w: tunnel/routing: store is required", ports.ErrInvalidInput)
	}
	replicaID := strings.TrimSpace(cfg.ReplicaID)
	if replicaID == "" {
		if host, err := os.Hostname(); err == nil && strings.TrimSpace(host) != "" {
			replicaID = strings.TrimSpace(host)
		} else {
			replicaID = "hugo-cloud-hub"
		}
	}
	replicaAddr := strings.TrimRight(strings.TrimSpace(cfg.ReplicaAddr), "/")
	if replicaAddr != "" {
		if err := validateReplicaAddress(replicaAddr); err != nil {
			return nil, err
		}
	}
	keyPrefix := strings.TrimSpace(cfg.KeyPrefix)
	if keyPrefix == "" {
		keyPrefix = DefaultKeyPrefix
	}
	ttl := cfg.TTL
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	refreshInterval := cfg.RefreshInterval
	if refreshInterval <= 0 {
		if ttl == DefaultTTL {
			refreshInterval = DefaultRefreshInterval
		} else {
			refreshInterval = ttl / 3
		}
	}
	if refreshInterval <= 0 {
		refreshInterval = time.Millisecond
	}
	if refreshInterval >= ttl {
		refreshInterval = ttl / 2
		if refreshInterval <= 0 {
			refreshInterval = time.Millisecond
		}
	}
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
	var tracer trace.Tracer
	if cfg.TracerProvider != nil {
		tracer = cfg.TracerProvider.Tracer(telemetry.InstrumentationName)
	}

	return &Registry{
		store:           cfg.Store,
		replicaID:       replicaID,
		replicaAddr:     replicaAddr,
		keyPrefix:       keyPrefix,
		ttl:             ttl,
		refreshInterval: refreshInterval,
		clock:           clk,
		logger:          logger,
		tracer:          tracer,
		held:            make(map[string]heldRoute),
	}, nil
}

// ReplicaID returns this registry's replica identifier.
func (r *Registry) ReplicaID() string { return r.replicaID }

// ReplicaAddr returns this registry's internal HTTP address.
func (r *Registry) ReplicaAddr() string { return r.replicaAddr }

// TTL returns the Redis route TTL.
func (r *Registry) TTL() time.Duration { return r.ttl }

// RefreshInterval returns the holder refresh interval.
func (r *Registry) RefreshInterval() time.Duration { return r.refreshInterval }

// Register records device_id -> this replica's address in Redis with r.ttl and
// tracks it locally so Run / RefreshHeld keeps the TTL alive while held.
func (r *Registry) Register(ctx context.Context, info hub.SessionInfo) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.tracer != nil {
		var span trace.Span
		ctx, span = r.tracer.Start(ctx, "tunnel.routing.register")
		defer span.End()
	}
	deviceID := strings.TrimSpace(info.DeviceID)
	accountID := strings.TrimSpace(info.AccountID)
	sessionID := strings.TrimSpace(info.ID)
	if deviceID == "" || accountID == "" || sessionID == "" {
		return fmt.Errorf("%w: tunnel/routing: device_id, account_id, and session_id are required", ports.ErrInvalidInput)
	}
	if r.replicaAddr == "" {
		return fmt.Errorf("%w: tunnel/routing: replica address is required to register routes", ports.ErrInvalidInput)
	}

	route := Route{
		DeviceID:  deviceID,
		AccountID: accountID,
		SessionID: sessionID,
		ReplicaID: r.replicaID,
		Address:   r.replicaAddr,
	}
	raw, err := json.Marshal(route)
	if err != nil {
		return fmt.Errorf("tunnel/routing: marshal route: %w", err)
	}
	encoded := string(raw)

	if err := r.store.Set(ctx, r.key(deviceID), encoded, r.ttl); err != nil {
		r.logEvent(ctx, slog.LevelWarn, accountID, "register_failed", "store_error")
		return err
	}

	r.mu.Lock()
	r.held[deviceID] = heldRoute{route: route, encoded: encoded}
	r.mu.Unlock()

	r.logEvent(ctx, slog.LevelInfo, accountID, "registered", "route_set")
	return nil
}

// Unregister removes the route for info from this replica's held set and
// atomically deletes the Redis key only if it still points to info.ID.
func (r *Registry) Unregister(ctx context.Context, info hub.SessionInfo) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.tracer != nil {
		var span trace.Span
		ctx, span = r.tracer.Start(ctx, "tunnel.routing.unregister")
		defer span.End()
	}
	deviceID := strings.TrimSpace(info.DeviceID)
	sessionID := strings.TrimSpace(info.ID)
	if deviceID == "" || sessionID == "" {
		return nil
	}

	var encoded string
	r.mu.Lock()
	if cur, ok := r.held[deviceID]; ok && cur.route.SessionID == sessionID {
		encoded = cur.encoded
		delete(r.held, deviceID)
	}
	r.mu.Unlock()

	if encoded == "" {
		// Build the canonical payload in case Register was not cached locally.
		route := Route{
			DeviceID:  deviceID,
			AccountID: strings.TrimSpace(info.AccountID),
			SessionID: sessionID,
			ReplicaID: r.replicaID,
			Address:   r.replicaAddr,
		}
		if raw, err := json.Marshal(route); err == nil {
			encoded = string(raw)
		}
	}
	if encoded == "" {
		return nil
	}

	deleted, err := r.store.CompareAndDelete(ctx, r.key(deviceID), encoded)
	if err != nil {
		r.logEvent(ctx, slog.LevelWarn, info.AccountID, "unregister_failed", "store_error")
		return err
	}
	if deleted {
		r.logEvent(ctx, slog.LevelInfo, info.AccountID, "unregistered", "route_deleted")
	}
	return nil
}

// Lookup resolves the holding replica Route for deviceID from Redis.
// Returns ports.ErrNotFound when no unexpired route exists.
func (r *Registry) Lookup(ctx context.Context, deviceID string) (Route, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.tracer != nil {
		var span trace.Span
		ctx, span = r.tracer.Start(ctx, "tunnel.routing.lookup")
		defer span.End()
	}
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return Route{}, ports.ErrNotFound
	}
	raw, ok, err := r.store.Get(ctx, r.key(deviceID))
	if err != nil {
		return Route{}, err
	}
	if !ok {
		return Route{}, ports.ErrNotFound
	}
	var route Route
	if err := json.Unmarshal([]byte(raw), &route); err != nil {
		return Route{}, ports.ErrNotFound
	}
	if route.DeviceID != deviceID || strings.TrimSpace(route.Address) == "" {
		return Route{}, ports.ErrNotFound
	}
	if err := validateReplicaAddress(route.Address); err != nil {
		return Route{}, ports.ErrNotFound
	}
	return route, nil
}

// LookupForAccount resolves deviceID's route strictly scoped to accountID.
// Missing, expired, or cross-tenant routes return ports.ErrNotFound without
// leaking existence across tenants.
func (r *Registry) LookupForAccount(ctx context.Context, accountID, deviceID string) (Route, error) {
	accountID = strings.TrimSpace(accountID)
	if accountID == "" {
		return Route{}, ports.ErrMissingAccount
	}
	route, err := r.Lookup(ctx, deviceID)
	if err != nil {
		return Route{}, err
	}
	if route.AccountID != accountID {
		return Route{}, ports.ErrNotFound
	}
	return route, nil
}

// RefreshHeld refreshes the Redis TTL for every session currently held by this
// replica. If another replica has superseded a device's route, that stale entry
// is pruned from this replica's held set.
func (r *Registry) RefreshHeld(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	r.mu.RLock()
	snapshot := make([]heldRoute, 0, len(r.held))
	for _, hr := range r.held {
		snapshot = append(snapshot, hr)
	}
	r.mu.RUnlock()

	var firstErr error
	for _, hr := range snapshot {
		if err := ctx.Err(); err != nil {
			return err
		}
		ok, err := r.store.CompareAndRefresh(ctx, r.key(hr.route.DeviceID), hr.encoded, r.ttl)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			r.logEvent(ctx, slog.LevelWarn, hr.route.AccountID, "refresh_failed", "store_error")
			continue
		}
		if !ok {
			// Either another replica took over the device or the key expired
			// during an outage. Drop from held only if session_id still matches.
			r.mu.Lock()
			if cur, exists := r.held[hr.route.DeviceID]; exists && cur.route.SessionID == hr.route.SessionID {
				delete(r.held, hr.route.DeviceID)
			}
			r.mu.Unlock()
		}
	}
	return firstErr
}

// Run periodically refreshes the TTL of all locally held routes until ctx is
// canceled. Satisfies app.RoleRunner.
func (r *Registry) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ticker := time.NewTicker(r.refreshInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			_ = r.RefreshHeld(ctx)
		}
	}
}

// HeldCount returns the number of device routes currently refreshed by this
// replica.
func (r *Registry) HeldCount() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.held)
}

// AttachHub connects this Registry to h's session lifecycle hooks so every
// authenticated tunnel session automatically registers and unregisters its
// Redis route, and registers any sessions already active on h.
func (r *Registry) AttachHub(h *hub.Hub) {
	if h == nil {
		return
	}
	h.SetSessionHooks(
		func(ctx context.Context, info hub.SessionInfo) {
			_ = r.Register(ctx, info)
		},
		func(ctx context.Context, info hub.SessionInfo) {
			_ = r.Unregister(ctx, info)
		},
	)
	bgCtx := context.Background()
	for _, info := range h.Sessions().ListAll() {
		_ = r.Register(bgCtx, info)
	}
}

func (r *Registry) key(deviceID string) string {
	return r.keyPrefix + deviceID
}

func (r *Registry) logEvent(ctx context.Context, level slog.Level, accountID, outcome, reason string) {
	if r.logger == nil {
		return
	}
	if r.tracer != nil && level >= slog.LevelError {
		if span := trace.SpanFromContext(ctx); span != nil {
			span.SetStatus(codes.Error, reason)
		}
	}
	r.logger.Log(ctx, level, "tun.tun_routing",
		slog.String("account_id", accountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("reason", reason),
		slog.String("replica", r.replicaID),
	)
}

func ttlMilliseconds(ttl time.Duration) int64 {
	if ttl <= 0 {
		return 0
	}
	ms := ttl.Milliseconds()
	if ms <= 0 {
		return 1
	}
	return ms
}

func validateReplicaAddress(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.Hostname() == "" {
		return fmt.Errorf("%w: tunnel/routing: invalid replica address", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: tunnel/routing: replica address must use http or https scheme", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return fmt.Errorf("%w: tunnel/routing: replica address must not embed credentials", ports.ErrInvalidInput)
	}
	return nil
}

// WireApp wires the Redis tunnel routing Registry (and authenticated internal
// Hopper when HUGO_TUNNEL_HOP_SECRET is configured) into hugo-cloud via the
// append-only cmd/hugo-cloud/wire.go composition root.
func WireApp(a *app.App) {
	if a == nil {
		return
	}
	if a.Config.Role != app.RoleHub && a.Config.Role != app.RoleAPI {
		return
	}
	redisURL := strings.TrimSpace(a.Config.RedisURL)
	if redisURL == "" {
		return
	}

	store, err := NewRedisStoreFromURL(stage.RESPClientConfig{
		URL:       redisURL,
		TLSCAFile: a.Config.RedisTLSCAFile,
		TLSCAPEM:  a.Config.RedisTLSCAPEM,
	})
	if err != nil {
		logWireEvent(a, slog.LevelWarn, "wire_skipped", "invalid_redis_config")
		return
	}

	wireCtx := context.Background()
	replicaID := routingConfigValue(wireCtx, a.Secrets, "HOSTNAME")
	if replicaID == "" {
		replicaID = a.Config.ServiceName
	}
	replicaAddr := routingConfigValue(wireCtx, a.Secrets, "HUGO_TUNNEL_REPLICA_ADDR")
	if replicaAddr == "" && a.Config.Role == app.RoleHub {
		if podIP := routingConfigValue(wireCtx, a.Secrets, "POD_IP"); podIP != "" {
			replicaAddr = "http://" + podIP + ":8080"
		}
	}

	var tracerProvider trace.TracerProvider
	if a.Telemetry != nil {
		tracerProvider = a.Telemetry.TracerProvider
	}

	reg, err := NewRegistry(RegistryConfig{
		Store:          store,
		ReplicaID:      replicaID,
		ReplicaAddr:    replicaAddr,
		Clock:          a.Clock,
		Logger:         a.Logger,
		TracerProvider: tracerProvider,
	})
	if err != nil {
		_ = store.Close()
		logWireEvent(a, slog.LevelWarn, "wire_skipped", "invalid_registry_config")
		return
	}

	a.AddCloser(func(context.Context) error { return store.Close() })
	if a.Repos != nil {
		a.Repos.Register(RepoNameRegistry, reg)
	}

	if a.Config.Role == app.RoleHub {
		if a.Repos != nil {
			if rawHub, ok := a.Repos.Lookup(hub.RepoNameHub); ok {
				if h, ok := rawHub.(*hub.Hub); ok && h != nil {
					reg.AttachHub(h)
				}
			}
		}
		a.AddRoleRunner(app.RoleHub, reg.Run)
	}

	if hopSecret := routingConfigValue(wireCtx, a.Secrets, "HUGO_TUNNEL_HOP_SECRET"); hopSecret != "" {
		hopper, err := NewHopper(HopConfig{
			Registry:       reg,
			SharedSecret:   []byte(hopSecret),
			Clock:          a.Clock,
			Logger:         a.Logger,
			TracerProvider: tracerProvider,
		})
		if err == nil && a.Repos != nil {
			a.Repos.Register(RepoNameHopper, hopper)
		}
	}

	if tracerProvider != nil {
		_, span := tracerProvider.Tracer(telemetry.InstrumentationName).Start(wireCtx, "tunnel.routing.wire")
		span.SetAttributes(attribute.String("role", string(a.Config.Role)))
		span.End()
	}
}

func routingConfigValue(ctx context.Context, secrets ports.Secrets, key string) string {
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

func logWireEvent(a *app.App, level slog.Level, outcome, reason string) {
	if a == nil || a.Logger == nil {
		return
	}
	a.Logger.LogAttrs(context.Background(), level, "tun.tun_routing",
		slog.String("account_id", ""),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("reason", reason),
	)
}
