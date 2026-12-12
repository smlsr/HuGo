package toolpolicy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	gen "github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultPingInterval is the 60-second background health probe cadence
	// specified in docs/spec/DESIGN.md §12.
	DefaultPingInterval = 60 * time.Second
	// DefaultPingTimeout bounds an individual MCP server ping probe.
	DefaultPingTimeout = 10 * time.Second
	// DefaultUnhealthyThreshold is the consecutive failure count (3) that marks
	// a server unhealthy and emits one reconnect card (docs/spec/DESIGN.md §12).
	DefaultUnhealthyThreshold = 3

	// EventTopicMCPServerHealth is the AsyncAPI topic for mcp.server.health events.
	EventTopicMCPServerHealth = string(gen.EventTypeMcpServerHealth)
	// EventTopicMCPReconnectNeeded is the AsyncAPI topic for mcp.reconnect.needed events.
	EventTopicMCPReconnectNeeded = string(gen.EventTypeMcpReconnectNeeded)
)

// ErrAuthRequired marks a health-probe failure caused by expired or rejected
// MCP credentials so the reconnect card signals state="auth_expired".
var ErrAuthRequired = errors.New("mcp toolpolicy: authentication required")

// ErrServerNotRegistered is returned when CheckServer or Status is called for
// an unknown (account_id, server_id).
var ErrServerNotRegistered = fmt.Errorf("mcp toolpolicy: server not registered: %w", ports.ErrNotFound)

// PingFunc probes a single MCP server for liveness and returns nil when healthy.
type PingFunc func(ctx context.Context) error

// SessionPinger returns a PingFunc that probes sess via sess.Tools(ctx).
func SessionPinger(sess ports.MCPSession) PingFunc {
	return func(ctx context.Context) error {
		if sess == nil {
			return errors.New("mcp session is nil")
		}
		_, err := sess.Tools(ctx)
		return err
	}
}

// ServerTarget registers one MCP server with HealthMonitor.
type ServerTarget struct {
	AccountID  string
	ServerID   string
	ServerName string
	Placement  registry.Placement
	DeviceID   string
	Ping       PingFunc
}

// ReconnectCard describes the single operator-facing reconnect card emitted
// when a server reaches UnhealthyThreshold consecutive health failures.
type ReconnectCard struct {
	AccountID           string
	ServerID            string
	ServerName          string
	Placement           registry.Placement
	State               string // "reconnect_needed" | "auth_expired" | "disconnected"
	Reason              string
	ConsecutiveFailures int
	CreatedAt           time.Time
}

// ReconnectPoster delivers reconnect cards to the conversation/UI layer.
type ReconnectPoster interface {
	PostReconnectCard(ctx context.Context, card ReconnectCard) error
}

// ReconnectPosterFunc adapts a function into a ReconnectPoster.
type ReconnectPosterFunc func(ctx context.Context, card ReconnectCard) error

// PostReconnectCard calls f(ctx, card).
func (f ReconnectPosterFunc) PostReconnectCard(ctx context.Context, card ReconnectCard) error {
	return f(ctx, card)
}

// HealthStatus is a read-only, non-secret snapshot of one monitored MCP server.
type HealthStatus struct {
	AccountID           string
	ServerID            string
	ServerName          string
	Placement           registry.Placement
	State               registry.HealthState
	ConsecutiveFailures int
	ReconnectCardPosted bool
	LastCheckedAt       time.Time
	LastHealthyAt       time.Time
	LastLatencyMs       int64
	LastReason          string
}

type targetKey struct {
	accountID string
	serverID  string
}

type healthMetricKey struct {
	placement registry.Placement
	state     registry.HealthState
}

type monitoredServer struct {
	target              ServerTarget
	state               registry.HealthState
	consecutiveFailures int
	reconnectPosted     bool
	reconnectPosterSent bool
	reconnectBusSent    bool
	lastCheckedAt       time.Time
	lastHealthyAt       time.Time
	lastLatencyMs       int64
	lastReason          string
}

// HealthOption configures a HealthMonitor created by NewHealthMonitor.
type HealthOption func(*HealthMonitor)

// WithPingInterval overrides DefaultPingInterval (60 s) when positive.
func WithPingInterval(d time.Duration) HealthOption {
	return func(m *HealthMonitor) {
		if d > 0 {
			m.pingInterval = d
		}
	}
}

// WithPingTimeout overrides DefaultPingTimeout (10 s) when positive.
func WithPingTimeout(d time.Duration) HealthOption {
	return func(m *HealthMonitor) {
		if d > 0 {
			m.pingTimeout = d
		}
	}
}

// WithUnhealthyThreshold overrides DefaultUnhealthyThreshold (3) when positive.
func WithUnhealthyThreshold(n int) HealthOption {
	return func(m *HealthMonitor) {
		if n > 0 {
			m.unhealthyThreshold = n
		}
	}
}

// WithClock injects a controllable ports.Clock for deterministic 60 s testing.
func WithClock(c ports.Clock) HealthOption {
	return func(m *HealthMonitor) {
		if c != nil {
			m.clock = c
		}
	}
}

// WithBus injects ports.Bus for publishing canonical mcp.server.health and
// mcp.reconnect.needed AsyncAPI EventEnvelopes.
func WithBus(b ports.Bus) HealthOption {
	return func(m *HealthMonitor) {
		m.bus = b
	}
}

// WithReconnectPoster injects a ReconnectPoster sink invoked once when a server
// transitions to unhealthy after UnhealthyThreshold consecutive failures.
func WithReconnectPoster(p ReconnectPoster) HealthOption {
	return func(m *HealthMonitor) {
		m.poster = p
	}
}

// WithMeter injects an OpenTelemetry metric.Meter for the cataloged
// `hugo.mcp.server.health` gauge (unit "1", attributes placement, state).
func WithMeter(meter metric.Meter) HealthOption {
	return func(m *HealthMonitor) {
		if meter == nil {
			return
		}
		if g, err := telemetry.NewMCPServerHealth(meter); err == nil {
			m.healthGauge = g
			m.hasHealthGauge = true
		}
	}
}

// WithHealthTracer injects an OpenTelemetry trace.Tracer for health probe spans.
func WithHealthTracer(tr trace.Tracer) HealthOption {
	return func(m *HealthMonitor) {
		if tr != nil {
			m.tracer = tr
		}
	}
}

// WithHealthLogger injects a structured slog.Logger for mcp.mcp_policy logs.
func WithHealthLogger(l *slog.Logger) HealthOption {
	return func(m *HealthMonitor) {
		m.logger = l
	}
}

// WithHealthTelemetry wires the cataloged `hugo.mcp.server.health` gauge,
// tracer, and structured logger from an initialized *telemetry.Providers bundle.
func WithHealthTelemetry(p *telemetry.Providers) HealthOption {
	return func(m *HealthMonitor) {
		if p == nil {
			return
		}
		if p.Instruments != nil {
			m.healthGauge = p.Instruments.MCPServerHealth
			m.hasHealthGauge = true
		}
		if p.TracerProvider != nil {
			m.tracer = p.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if p.Logger != nil {
			m.logger = p.Logger
		}
	}
}

// HealthMonitor periodically pings registered MCP servers (default every 60 s),
// marks a server unhealthy after 3 consecutive failures, posts exactly one
// reconnect card per outage (never one per run), publishes canonical AsyncAPI
// events on ports.Bus, and records the cataloged `hugo.mcp.server.health` OTel
// gauge with zero entity-ID attributes (docs/spec/DESIGN.md §12,
// docs/spec/OBSERVABILITY.md).
type HealthMonitor struct {
	mu          sync.Mutex
	servers     map[targetKey]*monitoredServer
	serverLocks map[targetKey]*sync.Mutex
	prevBuckets map[healthMetricKey]struct{}
	eventSeq    atomic.Int64

	pingInterval       time.Duration
	pingTimeout        time.Duration
	unhealthyThreshold int
	clock              ports.Clock
	bus                ports.Bus
	poster             ReconnectPoster
	healthGauge        telemetry.Int64Gauge
	hasHealthGauge     bool
	tracer             trace.Tracer
	logger             *slog.Logger
}

// NewHealthMonitor constructs a HealthMonitor configured with opts.
func NewHealthMonitor(opts ...HealthOption) *HealthMonitor {
	m := &HealthMonitor{
		servers:            make(map[targetKey]*monitoredServer),
		serverLocks:        make(map[targetKey]*sync.Mutex),
		prevBuckets:        make(map[healthMetricKey]struct{}),
		pingInterval:       DefaultPingInterval,
		pingTimeout:        DefaultPingTimeout,
		unhealthyThreshold: DefaultUnhealthyThreshold,
		clock:              ports.RealClock{},
		tracer:             otel.Tracer("github.com/hugo-ai/hugo/internal/mcp/toolpolicy"),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(m)
		}
	}
	if !m.hasHealthGauge {
		if g, err := telemetry.NewMCPServerHealth(otel.Meter(telemetry.InstrumentationName)); err == nil {
			m.healthGauge = g
			m.hasHealthGauge = true
		}
	}
	return m
}

// PingInterval returns the configured periodic health check interval (default 60 s).
func (m *HealthMonitor) PingInterval() time.Duration {
	return m.pingInterval
}

// UnhealthyThreshold returns the consecutive failure count required to mark a
// server unhealthy (default 3).
func (m *HealthMonitor) UnhealthyThreshold() int {
	return m.unhealthyThreshold
}

// Register adds or updates a monitored MCP server target. Updating an existing
// target preserves its current health state and reconnect-card latch unless
// MarkReconnected is called.
func (m *HealthMonitor) Register(target ServerTarget) error {
	target.AccountID = strings.TrimSpace(target.AccountID)
	target.ServerID = strings.TrimSpace(target.ServerID)
	target.ServerName = strings.TrimSpace(target.ServerName)
	target.DeviceID = strings.TrimSpace(target.DeviceID)
	if target.AccountID == "" || target.ServerID == "" {
		return fmt.Errorf("%w: account_id and server_id are required", ports.ErrInvalidInput)
	}
	if target.Placement == "" {
		target.Placement = registry.RunsOnHost
	}
	if !target.Placement.Valid() {
		return fmt.Errorf("%w: invalid placement %q", ports.ErrInvalidInput, target.Placement)
	}
	if target.Ping == nil {
		return fmt.Errorf("%w: ping function is required", ports.ErrInvalidInput)
	}
	if target.ServerName == "" {
		target.ServerName = target.ServerID
	}
	if target.DeviceID == "" {
		target.DeviceID = target.ServerID
	}

	key := targetKey{accountID: target.AccountID, serverID: target.ServerID}
	m.mu.Lock()
	if existing, ok := m.servers[key]; ok {
		existing.target = target
	} else {
		m.servers[key] = &monitoredServer{
			target: target,
			state:  registry.HealthUnknown,
		}
	}
	if m.serverLocks[key] == nil {
		m.serverLocks[key] = &sync.Mutex{}
	}
	m.mu.Unlock()

	m.recordHealthMetrics(context.Background())
	return nil
}

// Unregister removes a monitored MCP server and updates health gauges.
func (m *HealthMonitor) Unregister(accountID, serverID string) {
	key := targetKey{
		accountID: strings.TrimSpace(accountID),
		serverID:  strings.TrimSpace(serverID),
	}
	m.mu.Lock()
	delete(m.servers, key)
	delete(m.serverLocks, key)
	m.mu.Unlock()

	m.recordHealthMetrics(context.Background())
}

// Status returns a non-secret health snapshot for (accountID, serverID).
func (m *HealthMonitor) Status(accountID, serverID string) (HealthStatus, error) {
	key := targetKey{
		accountID: strings.TrimSpace(accountID),
		serverID:  strings.TrimSpace(serverID),
	}
	m.mu.Lock()
	srv, ok := m.servers[key]
	if !ok {
		m.mu.Unlock()
		return HealthStatus{}, ErrServerNotRegistered
	}
	st := snapshotServer(srv)
	m.mu.Unlock()
	return st, nil
}

// MarkReconnected resets a server's failure counter and reconnect-card latch
// after the operator completes reconnection or re-authentication.
func (m *HealthMonitor) MarkReconnected(ctx context.Context, accountID, serverID string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	key := targetKey{
		accountID: strings.TrimSpace(accountID),
		serverID:  strings.TrimSpace(serverID),
	}
	srvLock := m.lockFor(key)
	if srvLock == nil {
		return ErrServerNotRegistered
	}
	srvLock.Lock()
	defer srvLock.Unlock()

	m.mu.Lock()
	srv, ok := m.servers[key]
	if !ok {
		m.mu.Unlock()
		return ErrServerNotRegistered
	}
	now := m.clock.Now().UTC()
	prev := srv.state
	srv.state = registry.HealthHealthy
	srv.consecutiveFailures = 0
	srv.reconnectPosted = false
	srv.reconnectPosterSent = false
	srv.reconnectBusSent = false
	srv.lastCheckedAt = now
	srv.lastHealthyAt = now
	srv.lastReason = ""
	target := srv.target
	m.mu.Unlock()

	m.recordHealthMetrics(ctx)
	if prev != registry.HealthHealthy {
		_ = m.publishHealthEvent(ctx, target, registry.HealthHealthy, 0, "reconnected", now)
	}
	m.logHealth(ctx, target, registry.HealthHealthy, "reconnected", 0, false)
	return nil
}

// RecordRunFailure lets the run loop report an MCP call failure against a
// monitored server without causing duplicate reconnect cards (at most one
// reconnect card is posted per outage across all background pings and runs).
func (m *HealthMonitor) RecordRunFailure(ctx context.Context, accountID, serverID string, cause error) (HealthStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := targetKey{
		accountID: strings.TrimSpace(accountID),
		serverID:  strings.TrimSpace(serverID),
	}
	srvLock := m.lockFor(key)
	if srvLock == nil {
		return HealthStatus{}, ErrServerNotRegistered
	}
	srvLock.Lock()
	defer srvLock.Unlock()

	return m.applyProbeOutcome(ctx, key, cause, 0)
}

// CheckServer probes a single registered MCP server immediately.
func (m *HealthMonitor) CheckServer(ctx context.Context, accountID, serverID string) (HealthStatus, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	key := targetKey{
		accountID: strings.TrimSpace(accountID),
		serverID:  strings.TrimSpace(serverID),
	}
	srvLock := m.lockFor(key)
	if srvLock == nil {
		return HealthStatus{}, ErrServerNotRegistered
	}
	srvLock.Lock()
	defer srvLock.Unlock()

	m.mu.Lock()
	srv, ok := m.servers[key]
	if !ok {
		m.mu.Unlock()
		return HealthStatus{}, ErrServerNotRegistered
	}
	target := srv.target
	m.mu.Unlock()

	var span trace.Span
	if m.tracer != nil {
		ctx, span = m.tracer.Start(ctx, "mcp.toolpolicy.health_check",
			trace.WithAttributes(
				attribute.String("mcp.placement", string(target.Placement)),
				attribute.String("account_id", target.AccountID),
				attribute.String("mcp.server", target.ServerName),
			),
		)
		defer span.End()
	}

	probeCtx, cancel := context.WithTimeout(ctx, m.pingTimeout)
	start := m.clock.Now()
	probeErr := target.Ping(probeCtx)
	latencyMs := m.clock.Now().Sub(start).Milliseconds()
	if latencyMs < 0 {
		latencyMs = 0
	}
	cancel()

	st, err := m.applyProbeOutcome(ctx, key, probeErr, latencyMs)
	if span != nil {
		span.SetAttributes(
			attribute.String("mcp.health.state", string(st.State)),
			attribute.Int("mcp.health.consecutive_failures", st.ConsecutiveFailures),
		)
		if probeErr != nil {
			span.SetStatus(codes.Error, st.LastReason)
		}
	}
	return st, err
}

// CheckAll probes every currently registered MCP server in deterministic order.
func (m *HealthMonitor) CheckAll(ctx context.Context) []HealthStatus {
	if ctx == nil {
		ctx = context.Background()
	}
	keys := m.listKeys()
	out := make([]HealthStatus, 0, len(keys))
	for _, key := range keys {
		if ctx.Err() != nil {
			break
		}
		if st, err := m.CheckServer(ctx, key.accountID, key.serverID); err == nil {
			out = append(out, st)
		}
	}
	return out
}

// Run executes the background health monitor loop, probing all registered
// servers once every PingInterval (default 60 s) until ctx is canceled.
func (m *HealthMonitor) Run(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		timer := m.clock.After(m.pingInterval)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer:
			m.CheckAll(ctx)
		}
	}
}

func (m *HealthMonitor) applyProbeOutcome(
	ctx context.Context,
	key targetKey,
	probeErr error,
	latencyMs int64,
) (HealthStatus, error) {
	now := m.clock.Now().UTC()

	m.mu.Lock()
	srv, ok := m.servers[key]
	if !ok {
		m.mu.Unlock()
		return HealthStatus{}, ErrServerNotRegistered
	}
	target := srv.target
	prevState := srv.state
	srv.lastCheckedAt = now
	srv.lastLatencyMs = latencyMs

	var (
		needPoster bool
		needBus    bool
		card       ReconnectCard
		reason     string
	)

	if probeErr == nil {
		srv.consecutiveFailures = 0
		srv.reconnectPosted = false
		srv.reconnectPosterSent = false
		srv.reconnectBusSent = false
		srv.lastHealthyAt = now
		srv.lastReason = ""
		srv.state = registry.HealthHealthy
	} else {
		srv.consecutiveFailures++
		reason = sanitizeHealthReason(probeErr)
		srv.lastReason = reason

		isAuthErr := isAuthFailure(probeErr)
		if srv.consecutiveFailures >= m.unhealthyThreshold {
			if isAuthErr {
				srv.state = registry.HealthAuthRequired
			} else {
				srv.state = registry.HealthUnhealthy
			}
			if !srv.reconnectPosted {
				needPoster = m.poster != nil && !srv.reconnectPosterSent
				needBus = m.bus != nil && !srv.reconnectBusSent
				if !needPoster && !needBus {
					srv.reconnectPosted = true
				} else {
					reconnectState := "reconnect_needed"
					if isAuthErr {
						reconnectState = "auth_expired"
					}
					card = ReconnectCard{
						AccountID:           target.AccountID,
						ServerID:            target.ServerID,
						ServerName:          target.ServerName,
						Placement:           target.Placement,
						State:               reconnectState,
						Reason:              reason,
						ConsecutiveFailures: srv.consecutiveFailures,
						CreatedAt:           now,
					}
				}
			}
		} else {
			srv.state = registry.HealthDegraded
		}
	}

	newState := srv.state
	failures := srv.consecutiveFailures
	st := snapshotServer(srv)
	m.mu.Unlock()

	// Always record current gauge counts by (placement, state) with zero IDs.
	m.recordHealthMetrics(ctx)

	// Publish AsyncAPI mcp.server.health on state transition.
	if prevState != newState {
		_ = m.publishHealthEvent(ctx, target, newState, latencyMs, reason, now)
	}

	// Post at most ONE reconnect card per outage across poster and bus; track
	// each delivery independently so a transient failure on one sink never
	// causes a duplicate card on the other.
	postedNow := false
	if needPoster || needBus {
		posterOK := !needPoster
		busOK := !needBus
		if needPoster {
			if err := m.poster.PostReconnectCard(ctx, card); err == nil {
				posterOK = true
			}
		}
		if needBus {
			if err := m.publishReconnectEvent(ctx, target, card); err == nil {
				busOK = true
			}
		}
		m.mu.Lock()
		if cur, exists := m.servers[key]; exists && cur.consecutiveFailures >= m.unhealthyThreshold {
			if needPoster && posterOK {
				cur.reconnectPosterSent = true
			}
			if needBus && busOK {
				cur.reconnectBusSent = true
			}
			if posterOK && busOK {
				cur.reconnectPosted = true
				postedNow = true
			}
			st = snapshotServer(cur)
		}
		m.mu.Unlock()
	}

	outcome := string(newState)
	if postedNow {
		outcome = "reconnect_card_posted"
	}
	m.logHealth(ctx, target, newState, outcome, failures, postedNow)
	return st, nil
}

func (m *HealthMonitor) publishHealthEvent(
	ctx context.Context,
	target ServerTarget,
	state registry.HealthState,
	latencyMs int64,
	message string,
	at time.Time,
) error {
	if m.bus == nil {
		return nil
	}
	env := gen.EventEnvelope{
		Type:      EventTopicMCPServerHealth,
		AccountID: target.AccountID,
		DeviceID:  target.DeviceID,
		Seq:       m.eventSeq.Add(1),
		Fence:     0,
		At:        at.UTC(),
	}
	lat := latencyMs
	ev := gen.McpServerHealthEvent{
		ServerID:  target.ServerID,
		State:     asyncAPIHealthState(state),
		Name:      target.ServerName,
		LatencyMs: &lat,
		Message:   message,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return fmt.Errorf("mcp toolpolicy: encode mcp.server.health: %w", err)
	}
	return m.bus.Publish(ctx, EventTopicMCPServerHealth, payload)
}

func (m *HealthMonitor) publishReconnectEvent(ctx context.Context, target ServerTarget, card ReconnectCard) error {
	if m.bus == nil {
		return nil
	}
	env := gen.EventEnvelope{
		Type:      EventTopicMCPReconnectNeeded,
		AccountID: target.AccountID,
		DeviceID:  target.DeviceID,
		Seq:       m.eventSeq.Add(1),
		Fence:     0,
		At:        card.CreatedAt.UTC(),
	}
	ev := gen.McpReconnectNeededEvent{
		ServerID: target.ServerID,
		State:    card.State,
		Name:     target.ServerName,
		Reason:   card.Reason,
	}
	payload, err := gen.EncodeEventEnvelope(env, ev)
	if err != nil {
		return fmt.Errorf("mcp toolpolicy: encode mcp.reconnect.needed: %w", err)
	}
	return m.bus.Publish(ctx, EventTopicMCPReconnectNeeded, payload)
}

func (m *HealthMonitor) recordHealthMetrics(ctx context.Context) {
	if !m.hasHealthGauge {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}

	counts := make(map[healthMetricKey]int64)
	m.mu.Lock()
	for _, srv := range m.servers {
		st := srv.state
		if st == "" {
			st = registry.HealthUnknown
		}
		counts[healthMetricKey{placement: srv.target.Placement, state: st}]++
	}
	// Ensure previously reported buckets whose count dropped to 0 are updated.
	for prev := range m.prevBuckets {
		if _, exists := counts[prev]; !exists {
			counts[prev] = 0
		}
	}
	nextBuckets := make(map[healthMetricKey]struct{}, len(counts))
	for k, v := range counts {
		if v > 0 {
			nextBuckets[k] = struct{}{}
		}
	}
	m.prevBuckets = nextBuckets
	m.mu.Unlock()

	// Cardinality budget (docs/spec/OBSERVABILITY.md): attributes MUST contain
	// ONLY placement and state — never account_id, server_id, bot_id, or run_id.
	for hk, count := range counts {
		m.healthGauge.Record(ctx, count,
			attribute.String("placement", string(hk.placement)),
			attribute.String("state", string(hk.state)),
		)
	}
}

func (m *HealthMonitor) logHealth(
	ctx context.Context,
	target ServerTarget,
	state registry.HealthState,
	outcome string,
	failures int,
	reconnectPosted bool,
) {
	if m.logger == nil {
		return
	}
	m.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", target.AccountID),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("server", target.ServerName),
		slog.String("placement", string(target.Placement)),
		slog.String("state", string(state)),
		slog.Int("consecutive_failures", failures),
		slog.Bool("reconnect_card_posted", reconnectPosted),
	)
}

func (m *HealthMonitor) lockFor(key targetKey) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.servers[key]; !ok {
		return nil
	}
	l := m.serverLocks[key]
	if l == nil {
		l = &sync.Mutex{}
		m.serverLocks[key] = l
	}
	return l
}

func (m *HealthMonitor) listKeys() []targetKey {
	m.mu.Lock()
	keys := make([]targetKey, 0, len(m.servers))
	for k := range m.servers {
		keys = append(keys, k)
	}
	m.mu.Unlock()

	sort.Slice(keys, func(i, j int) bool {
		if keys[i].accountID != keys[j].accountID {
			return keys[i].accountID < keys[j].accountID
		}
		return keys[i].serverID < keys[j].serverID
	})
	return keys
}

func snapshotServer(srv *monitoredServer) HealthStatus {
	return HealthStatus{
		AccountID:           srv.target.AccountID,
		ServerID:            srv.target.ServerID,
		ServerName:          srv.target.ServerName,
		Placement:           srv.target.Placement,
		State:               srv.state,
		ConsecutiveFailures: srv.consecutiveFailures,
		ReconnectCardPosted: srv.reconnectPosted,
		LastCheckedAt:       srv.lastCheckedAt,
		LastHealthyAt:       srv.lastHealthyAt,
		LastLatencyMs:       srv.lastLatencyMs,
		LastReason:          srv.lastReason,
	}
}

func asyncAPIHealthState(s registry.HealthState) string {
	switch s {
	case registry.HealthHealthy:
		return "healthy"
	case registry.HealthDegraded:
		return "degraded"
	default:
		return "unreachable"
	}
}

func isAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrAuthRequired)
}

// sanitizeHealthReason converts arbitrary probe errors into a bounded,
// secret-free reason string so raw URLs, headers, tokens, or emails never enter
// AsyncAPI events or logs.
func sanitizeHealthReason(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "ping_timeout"
	case errors.Is(err, context.Canceled):
		return "ping_canceled"
	case isAuthFailure(err):
		return "auth_expired"
	case errors.Is(err, ports.ErrMCPSessionClosed):
		return "session_closed"
	default:
		return "ping_failed"
	}
}
