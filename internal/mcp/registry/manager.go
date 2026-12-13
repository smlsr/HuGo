package registry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/store/bots"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Dialer opens a live ports.MCPSession for cfg using resolved secret env vars
// and HTTP headers. Transport implementations (stdio, streamable-http, sse)
// register or inject Dialers without hard-coding transport dependencies into
// the registry.
type Dialer func(ctx context.Context, cfg ServerConfig, env, headers map[string]string) (ports.MCPSession, error)

// GrantSource resolves which MCP server references (server ID, server Name, or
// wildcard "*") are granted to botID within the caller's account.
type GrantSource interface {
	ListMCPGrants(ctx context.Context, botID string) ([]string, error)
}

// BotGrantLister is the minimal slice of internal/store/bots.BotGrantRepo
// needed to adapt persisted bot_grants rows into a GrantSource.
type BotGrantLister interface {
	ListByBot(ctx context.Context, botID string) ([]bots.BotGrant, error)
}

// BotGrantRepoAdapter adapts a BotGrantLister (such as *bots.BotGrantRepo) into
// a GrantSource, selecting only grants with Kind == "mcp".
type BotGrantRepoAdapter struct {
	Repo BotGrantLister
}

// ListMCPGrants returns all Kind=="mcp" refs granted to botID in the caller's
// account.
func (a BotGrantRepoAdapter) ListMCPGrants(ctx context.Context, botID string) ([]string, error) {
	if a.Repo == nil {
		return nil, nil
	}
	rows, err := a.Repo.ListByBot(ctx, botID)
	if err != nil {
		return nil, err
	}
	refs := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Kind == "mcp" && strings.TrimSpace(row.Ref) != "" {
			refs = append(refs, strings.TrimSpace(row.Ref))
		}
	}
	return refs, nil
}

// MemoryGrantSource is a concurrency-safe in-memory GrantSource keyed by
// (accountID, botID).
type MemoryGrantSource struct {
	mu     sync.RWMutex
	grants map[string]map[string]map[string]struct{} // accountID -> botID -> ref -> struct{}
}

// NewMemoryGrantSource creates an empty MemoryGrantSource.
func NewMemoryGrantSource() *MemoryGrantSource {
	return &MemoryGrantSource{
		grants: make(map[string]map[string]map[string]struct{}),
	}
}

// Grant grants serverRef (server ID, server name, or "*") to botID in accountID.
func (g *MemoryGrantSource) Grant(accountID, botID, serverRef string) {
	acct := strings.TrimSpace(accountID)
	bot := strings.TrimSpace(botID)
	ref := strings.TrimSpace(serverRef)
	if acct == "" || bot == "" || ref == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.grants[acct] == nil {
		g.grants[acct] = make(map[string]map[string]struct{})
	}
	if g.grants[acct][bot] == nil {
		g.grants[acct][bot] = make(map[string]struct{})
	}
	g.grants[acct][bot][ref] = struct{}{}
}

// Revoke removes serverRef from botID in accountID.
func (g *MemoryGrantSource) Revoke(accountID, botID, serverRef string) {
	acct := strings.TrimSpace(accountID)
	bot := strings.TrimSpace(botID)
	ref := strings.TrimSpace(serverRef)
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.grants[acct] == nil || g.grants[acct][bot] == nil {
		return
	}
	delete(g.grants[acct][bot], ref)
}

// SetBotGrants replaces all grants for botID in accountID.
func (g *MemoryGrantSource) SetBotGrants(accountID, botID string, refs []string) {
	acct := strings.TrimSpace(accountID)
	bot := strings.TrimSpace(botID)
	if acct == "" || bot == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.grants[acct] == nil {
		g.grants[acct] = make(map[string]map[string]struct{})
	}
	next := make(map[string]struct{}, len(refs))
	for _, ref := range refs {
		if trimmed := strings.TrimSpace(ref); trimmed != "" {
			next[trimmed] = struct{}{}
		}
	}
	g.grants[acct][bot] = next
}

// HasAccountGrants reports whether any grant entries have been configured for
// accountID.
func (g *MemoryGrantSource) HasAccountGrants(accountID string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	return len(g.grants[strings.TrimSpace(accountID)]) > 0
}

// ListMCPGrants returns all server refs granted to botID in the caller's
// account.
func (g *MemoryGrantSource) ListMCPGrants(ctx context.Context, botID string) ([]string, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	byRef := g.grants[acct][strings.TrimSpace(botID)]
	if len(byRef) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(byRef))
	for ref := range byRef {
		out = append(out, ref)
	}
	sort.Strings(out)
	return out, nil
}

// NamespacedTool describes one MCP tool exposed to a bot under its
// collision-free "<server>__<tool>" identifier.
type NamespacedTool struct {
	QualifiedName string
	ServerID      string
	ServerName    string
	RemoteName    string
	Tool          ports.MCPTool
	Policy        ToolPolicy
}

// ServerStatus is a read-only, non-secret status snapshot for one MCP server.
type ServerStatus struct {
	Config              ServerConfig
	Connected           bool
	Health              HealthState
	ToolCount           int
	ConnectedAt         time.Time
	ConsecutiveFailures int
	LastError           string
}

type serverKey struct {
	accountID string
	serverID  string
}

type liveSession struct {
	cfg                 ServerConfig
	session             ports.MCPSession
	tools               []ports.MCPTool
	health              HealthState
	connectedAt         time.Time
	consecutiveFailures int
	lastError           string
}

type healthKey struct {
	placement Placement
	state     HealthState
}

// ManagerOption configures a Manager created by NewManager.
type ManagerOption func(*Manager)

// WithDialer sets the default transport dialer used when no transport-specific
// dialer is registered.
func WithDialer(d Dialer) ManagerOption {
	return func(m *Manager) {
		m.defaultDialer = d
	}
}

// WithTransportDialer registers a dialer for one specific Transport
// ("stdio", "streamable-http", "sse").
func WithTransportDialer(t Transport, d Dialer) ManagerOption {
	return func(m *Manager) {
		if m.dialers == nil {
			m.dialers = make(map[Transport]Dialer)
		}
		m.dialers[t] = d
	}
}

// WithSecrets injects the ports.Secrets store used to resolve Env and Header
// secret refs at session connect time.
func WithSecrets(s ports.Secrets) ManagerOption {
	return func(m *Manager) {
		m.secrets = s
	}
}

// WithRepo injects an optional DB-MCP-SKILLS repository for persisting
// ServerConfig rows.
func WithRepo(r ports.MCPServerRepo[mcpskills.MCPServer]) ManagerOption {
	return func(m *Manager) {
		m.repo = r
	}
}

// WithGrantSource injects an external GrantSource (such as BotGrantRepoAdapter)
// enforcing per-bot visibility for account-scoped servers.
func WithGrantSource(src GrantSource) ManagerOption {
	return func(m *Manager) {
		m.grantSource = src
	}
}

// WithRequireExplicitGrants forces account-scoped servers to require an
// explicit bot grant even when no external GrantSource is injected.
func WithRequireExplicitGrants(req bool) ManagerOption {
	return func(m *Manager) {
		m.requireExplicitGrants = req
	}
}

// WithIntegrationCatalog injects the Top-20 connector catalog hook (CR-009).
func WithIntegrationCatalog(cat IntegrationCatalog) ManagerOption {
	return func(m *Manager) {
		if cat != nil {
			m.catalog = cat
		}
	}
}

// WithIntegrationRouter injects the IntegrationRouter policy hook enforcing
// force_browser and denied_connectors hard-blocks before opening digital MCP
// sessions (CR-009).
func WithIntegrationRouter(r IntegrationRouter) ManagerOption {
	return func(m *Manager) {
		m.router = r
	}
}

// WithLogger injects the structured logger for mcp.mcp_registry events.
func WithLogger(l *slog.Logger) ManagerOption {
	return func(m *Manager) {
		m.logger = l
	}
}

// WithClock injects a controllable ports.Clock for deterministic timestamps.
func WithClock(c ports.Clock) ManagerOption {
	return func(m *Manager) {
		if c != nil {
			m.clock = c
		}
	}
}

// WithMeter injects an OpenTelemetry metric.Meter for hugo.mcp.server.health.
func WithMeter(meter metric.Meter) ManagerOption {
	return func(m *Manager) {
		if meter == nil {
			return
		}
		if g, err := telemetry.NewMCPServerHealth(meter); err == nil {
			m.healthGauge = g
			m.hasHealthGauge = true
		}
	}
}

// WithTracer injects an OpenTelemetry trace.Tracer for registry spans.
func WithTracer(tr trace.Tracer) ManagerOption {
	return func(m *Manager) {
		if tr != nil {
			m.tracer = tr
		}
	}
}

// Manager maintains declarative MCP server configs, one live ports.MCPSession
// per enabled server, per-bot grant visibility, collision-free "<server>__<tool>"
// namespacing, loop.ToolRegistry registration, Browser MCP & Top-20 connector
// catalogs, and IntegrationRouter policy enforcement.
type Manager struct {
	mu          sync.RWMutex
	configs     map[serverKey]ServerConfig
	sessions    map[serverKey]*liveSession
	serverLocks map[serverKey]*sync.Mutex
	healthState map[serverKey]HealthState
	idemCache   map[idemKey]idemEntry

	defaultDialer         Dialer
	dialers               map[Transport]Dialer
	secrets               ports.Secrets
	repo                  ports.MCPServerRepo[mcpskills.MCPServer]
	grantSource           GrantSource
	localGrants           *MemoryGrantSource
	requireExplicitGrants bool
	catalog               IntegrationCatalog
	router                IntegrationRouter
	logger                *slog.Logger
	clock                 ports.Clock
	tracer                trace.Tracer
	healthGauge           telemetry.Int64Gauge
	hasHealthGauge        bool
	unhealthyThreshold    int
}

// NewManager constructs a ready-to-use MCP registry Manager.
// Account-scoped servers default to fail-closed grant visibility
// (requireExplicitGrants=true) so bots only see servers explicitly granted to
// them unless WithRequireExplicitGrants(false) is opted into.
func NewManager(opts ...ManagerOption) *Manager {
	m := &Manager{
		configs:               make(map[serverKey]ServerConfig),
		sessions:              make(map[serverKey]*liveSession),
		serverLocks:           make(map[serverKey]*sync.Mutex),
		healthState:           make(map[serverKey]HealthState),
		idemCache:             make(map[idemKey]idemEntry),
		dialers:               make(map[Transport]Dialer),
		localGrants:           NewMemoryGrantSource(),
		requireExplicitGrants: true,
		catalog:               NewDefaultIntegrationCatalog(),
		clock:                 ports.RealClock{},
		tracer:                otel.Tracer("github.com/hugo-ai/hugo/internal/mcp/registry"),
		unhealthyThreshold:    DefaultUnhealthyThreshold,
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

// BrowserPresets returns all 4 built-in Browser MCP catalog presets.
func (m *Manager) BrowserPresets() []BrowserPreset {
	return BrowserPresets()
}

// IntegrationCatalog returns the configured Top-20 connector catalog hook.
func (m *Manager) IntegrationCatalog() IntegrationCatalog {
	if m == nil || m.catalog == nil {
		return NewDefaultIntegrationCatalog()
	}
	return m.catalog
}

// RegisterDialer binds a transport-specific Dialer at runtime (for example,
// when MCP-STDIO or MCP-HTTP wires its client into the manager).
func (m *Manager) RegisterDialer(t Transport, d Dialer) error {
	if !t.Valid() {
		return fmt.Errorf("%w: %q", ErrTransportUnsupported, t)
	}
	if d == nil {
		return fmt.Errorf("%w: dialer must not be nil", ports.ErrInvalidInput)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dialers[t] = d
	return nil
}

// GrantBot grants serverRef (server ID, server name, or "*") to botID within
// the caller's account using the manager's built-in grant map.
func (m *Manager) GrantBot(ctx context.Context, botID, serverRef string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(botID) == "" || strings.TrimSpace(serverRef) == "" {
		return fmt.Errorf("%w: bot_id and server_ref are required", ports.ErrInvalidInput)
	}
	m.localGrants.Grant(acct, botID, serverRef)
	return nil
}

// RevokeBotGrant removes serverRef from botID within the caller's account.
func (m *Manager) RevokeBotGrant(ctx context.Context, botID, serverRef string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	m.localGrants.Revoke(acct, botID, serverRef)
	return nil
}

// SetBotGrants replaces the local grant list for botID in the caller's account.
func (m *Manager) SetBotGrants(ctx context.Context, botID string, refs []string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(botID) == "" {
		return fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}
	m.localGrants.SetBotGrants(acct, botID, refs)
	return nil
}

func (m *Manager) lockFor(key serverKey) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.serverLocks[key]
	if l == nil {
		l = &sync.Mutex{}
		m.serverLocks[key] = l
	}
	return l
}

func (m *Manager) dialerFor(t Transport) (Dialer, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if d, ok := m.dialers[t]; ok && d != nil {
		return d, nil
	}
	if m.defaultDialer != nil {
		return m.defaultDialer, nil
	}
	return nil, fmt.Errorf("%w: no dialer registered for transport %q", ErrTransportUnsupported, t)
}

// Connect establishes (or reuses) the single live ports.MCPSession for cfg in
// the caller's account. If an active session already exists with identical
// connection parameters, it is reused. If connection parameters changed, the
// previous session is closed and a fresh session is dialed.
//
// Before dialing any digital MCP transport, Connect evaluates IntegrationRouter
// (if configured) and rejects force_browser domains or denied_connectors with a
// structured *PolicyDeniedError wrapping ErrIntegrationDenied.
func (m *Manager) Connect(ctx context.Context, cfg ServerConfig) (ports.MCPSession, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	cfg = cfg.Normalized()
	if cfg.AccountID != "" && cfg.AccountID != acct {
		return nil, fmt.Errorf("%w: config account_id does not match context account", ports.ErrInvalidInput)
	}
	cfg.AccountID = acct
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if !cfg.Enabled {
		return nil, ErrServerDisabled
	}

	ctx, span := m.tracer.Start(ctx, "mcp.registry.connect",
		trace.WithAttributes(
			attribute.String("mcp.transport", string(cfg.Transport)),
			attribute.String("mcp.placement", string(cfg.RunsOn)),
		),
	)
	defer span.End()

	key := serverKey{accountID: acct, serverID: cfg.ID}
	srvMu := m.lockFor(key)
	srvMu.Lock()
	defer srvMu.Unlock()

	return m.connectLocked(ctx, key, cfg, span)
}

func (m *Manager) connectLocked(ctx context.Context, key serverKey, cfg ServerConfig, span trace.Span) (ports.MCPSession, error) {
	if err := m.checkIntegrationPolicy(ctx, cfg); err != nil {
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "policy_denied")
		}
		m.logEvent(ctx, cfg.AccountID, "", "", "policy_denied", "connect", cfg)
		return nil, err
	}

	m.mu.RLock()
	existing := m.sessions[key]
	m.mu.RUnlock()

	if existing != nil && !existing.cfg.NeedsRestart(cfg) {
		m.mu.Lock()
		existing.cfg = cfg.Clone()
		m.configs[key] = cfg.Clone()
		m.mu.Unlock()
		return existing.session, nil
	}

	// Config changed or replacing an existing session: close old session first
	// so exclusive resources (stdio child process, loopback socket) are freed.
	if existing != nil {
		m.mu.Lock()
		delete(m.sessions, key)
		m.healthState[key] = HealthDisconnected
		m.mu.Unlock()
		_ = existing.session.Close()
		m.recordHealthMetrics(ctx)
		m.logEvent(ctx, cfg.AccountID, "", "", "restarting", "connect", cfg)
	}

	dialer, err := m.dialerFor(cfg.Transport)
	if err != nil {
		m.setHealth(ctx, key, cfg, HealthUnhealthy, err.Error())
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "no_dialer")
		}
		m.logEvent(ctx, cfg.AccountID, "", "", "unsupported_transport", "connect", cfg)
		return nil, err
	}

	env, headers, err := cfg.ResolveSecrets(ctx, m.secrets)
	if err != nil {
		m.setHealth(ctx, key, cfg, HealthAuthRequired, err.Error())
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "secret_resolve_failed")
		}
		m.logEvent(ctx, cfg.AccountID, "", "", "secret_resolve_failed", "connect", cfg)
		return nil, err
	}

	sess, err := dialer(ctx, cfg.Clone(), env, headers)
	if err != nil {
		m.setHealth(ctx, key, cfg, HealthUnhealthy, "dial failed")
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "dial_failed")
		}
		m.logEvent(ctx, cfg.AccountID, "", "", "dial_failed", "connect", cfg)
		return nil, fmt.Errorf("mcp registry: connect %q: %w", cfg.Name, err)
	}
	if sess == nil {
		err = errors.New("mcp registry: dialer returned nil session")
		m.setHealth(ctx, key, cfg, HealthUnhealthy, err.Error())
		m.logEvent(ctx, cfg.AccountID, "", "", "dial_failed", "connect", cfg)
		return nil, err
	}

	tools, err := sess.Tools(ctx)
	if err != nil {
		_ = sess.Close()
		m.setHealth(ctx, key, cfg, HealthUnhealthy, "tools discovery failed")
		if span != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, "tools_failed")
		}
		m.logEvent(ctx, cfg.AccountID, "", "", "tools_failed", "connect", cfg)
		return nil, fmt.Errorf("mcp registry: list tools for %q: %w", cfg.Name, err)
	}

	live := &liveSession{
		cfg:         cfg.Clone(),
		session:     sess,
		tools:       cloneTools(tools),
		health:      HealthHealthy,
		connectedAt: m.clock.Now().UTC(),
	}
	live.cfg.Health = HealthHealthy

	m.mu.Lock()
	m.configs[key] = live.cfg.Clone()
	m.sessions[key] = live
	m.healthState[key] = HealthHealthy
	m.mu.Unlock()

	m.recordHealthMetrics(ctx)
	m.logEvent(ctx, cfg.AccountID, "", "", "connected", "connect", live.cfg)
	return sess, nil
}

func (m *Manager) checkIntegrationPolicy(ctx context.Context, cfg ServerConfig) error {
	if m.router == nil {
		return nil
	}
	decision, err := m.router.CheckDigitalMCP(ctx, RouteCheckRequest{
		AccountID:   cfg.AccountID,
		ServerID:    cfg.ID,
		ServerName:  cfg.Name,
		ConnectorID: cfg.ConnectorID,
		Source:      cfg.Source,
		Domain:      cfg.EffectiveDomain(),
		Domains:     cfg.CandidateDomains(),
	})
	if err != nil {
		return fmt.Errorf("mcp registry: integration router check: %w", err)
	}
	if !decision.Allowed {
		fallback := decision.FallbackRoute
		if decision.NoFallback {
			fallback = ""
		} else if fallback == "" {
			fallback = FallbackRouteBrowserMCP
		}
		return &PolicyDeniedError{
			Reason:        firstNonEmpty(decision.Reason, "policy_denied"),
			Domain:        firstNonEmpty(decision.Domain, cfg.EffectiveDomain()),
			ConnectorID:   firstNonEmpty(cfg.ConnectorID, cfg.Name),
			FallbackRoute: fallback,
			Message:       decision.Message,
		}
	}
	return nil
}

// Close closes and removes the live session for serverID in the caller's
// account. Calling Close when no session is open is a no-op.
func (m *Manager) Close(ctx context.Context, serverID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	key := serverKey{accountID: acct, serverID: strings.TrimSpace(serverID)}
	srvMu := m.lockFor(key)
	srvMu.Lock()
	defer srvMu.Unlock()

	return m.closeLocked(ctx, key)
}

func (m *Manager) closeLocked(ctx context.Context, key serverKey) error {
	m.mu.Lock()
	live := m.sessions[key]
	delete(m.sessions, key)
	cfg, hasCfg := m.configs[key]
	if hasCfg {
		cfg.Health = HealthDisconnected
		m.configs[key] = cfg
		m.healthState[key] = HealthDisconnected
	} else {
		delete(m.healthState, key)
	}
	m.mu.Unlock()

	if live == nil {
		return nil
	}
	err := live.session.Close()
	m.recordHealthMetrics(ctx)
	m.logEvent(ctx, key.accountID, "", "", "closed", "close", live.cfg)
	return err
}

// CloseAll closes every live MCP session across all accounts (for process
// shutdown hooks).
func (m *Manager) CloseAll(ctx context.Context) error {
	m.mu.Lock()
	toClose := make([]*liveSession, 0, len(m.sessions))
	for key, live := range m.sessions {
		toClose = append(toClose, live)
		delete(m.sessions, key)
		if cfg, ok := m.configs[key]; ok {
			cfg.Health = HealthDisconnected
			m.configs[key] = cfg
			m.healthState[key] = HealthDisconnected
		}
	}
	m.mu.Unlock()

	var errs []error
	for _, live := range toClose {
		if err := live.session.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	m.recordHealthMetrics(ctx)
	return errors.Join(errs...)
}

// Create registers a new MCP server configuration in the caller's account.
// If cfg.Enabled is true and a dialer is configured for cfg.Transport, Create
// immediately establishes its live session.
func (m *Manager) Create(ctx context.Context, cfg ServerConfig) (ServerConfig, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ServerConfig{}, err
	}
	cfg = cfg.Normalized()
	if cfg.AccountID != "" && cfg.AccountID != acct {
		return ServerConfig{}, fmt.Errorf("%w: config account_id does not match context account", ports.ErrInvalidInput)
	}
	cfg.AccountID = acct
	if err := cfg.Validate(); err != nil {
		return ServerConfig{}, err
	}

	key := serverKey{accountID: acct, serverID: cfg.ID}
	srvMu := m.lockFor(key)
	srvMu.Lock()
	defer srvMu.Unlock()

	// Pre-validate integration policy before persisting an enabled server so
	// denied digital connectors never leak into active state.
	if cfg.Enabled {
		if err := m.checkIntegrationPolicy(ctx, cfg); err != nil {
			m.logEvent(ctx, acct, "", "", "policy_denied", "create", cfg)
			return ServerConfig{}, err
		}
	}

	m.mu.Lock()
	if _, exists := m.configs[key]; exists {
		m.mu.Unlock()
		return ServerConfig{}, fmt.Errorf("%w: server %q already exists", ErrServerConflict, cfg.ID)
	}
	if m.nameInUseLocked(acct, cfg.Name, cfg.ID) {
		m.mu.Unlock()
		return ServerConfig{}, fmt.Errorf("%w: server name %q already exists in account", ErrServerConflict, cfg.Name)
	}
	m.configs[key] = cfg.Clone()
	m.healthState[key] = cfg.Health
	m.mu.Unlock()

	if m.repo != nil {
		row, err := cfg.ToStoreModel()
		if err != nil {
			m.rollbackConfig(key)
			return ServerConfig{}, err
		}
		if err := m.persistCreate(ctx, row); err != nil {
			m.rollbackConfig(key)
			return ServerConfig{}, err
		}
	}

	if cfg.Enabled && m.hasDialer(cfg.Transport) {
		if _, err := m.connectLocked(ctx, key, cfg, nil); err != nil {
			return m.getConfigSnapshot(key), err
		}
	}

	out := m.getConfigSnapshot(key)
	m.recordHealthMetrics(ctx)
	m.logEvent(ctx, acct, "", "", "created", "create", out)
	return out, nil
}

// Update updates an existing MCP server configuration in the caller's account.
// When baseVersion != nil, optimistic concurrency is enforced against the
// current config version (returning ErrServerConflict on mismatch).
//
// If the server is enabled and connection-affecting fields changed
// (NeedsRestart), the live session is restarted cleanly. If Enabled flipped to
// false, the live session is closed; if Enabled flipped to true, a live session
// is opened.
func (m *Manager) Update(ctx context.Context, cfg ServerConfig, baseVersion *int64) (ServerConfig, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ServerConfig{}, err
	}
	cfg = cfg.Normalized()
	if cfg.AccountID != "" && cfg.AccountID != acct {
		return ServerConfig{}, fmt.Errorf("%w: config account_id does not match context account", ports.ErrInvalidInput)
	}
	cfg.AccountID = acct
	if err := cfg.Validate(); err != nil {
		return ServerConfig{}, err
	}

	key := serverKey{accountID: acct, serverID: cfg.ID}
	srvMu := m.lockFor(key)
	srvMu.Lock()
	defer srvMu.Unlock()

	m.mu.Lock()
	prev, exists := m.configs[key]
	if !exists {
		m.mu.Unlock()
		return ServerConfig{}, ErrServerNotFound
	}
	if baseVersion != nil && prev.Version != *baseVersion {
		m.mu.Unlock()
		return ServerConfig{}, fmt.Errorf("%w: base_version %d does not match current version %d", ErrServerConflict, *baseVersion, prev.Version)
	}
	if m.nameInUseLocked(acct, cfg.Name, cfg.ID) {
		m.mu.Unlock()
		return ServerConfig{}, fmt.Errorf("%w: server name %q already exists in account", ErrServerConflict, cfg.Name)
	}

	next := cfg.Clone()
	next.Version = prev.Version + 1
	if next.Health == HealthUnknown && prev.Health != "" {
		next.Health = prev.Health
	}
	m.mu.Unlock()

	if next.Enabled {
		if err := m.checkIntegrationPolicy(ctx, next); err != nil {
			m.logEvent(ctx, acct, "", "", "policy_denied", "update", next)
			return ServerConfig{}, err
		}
	}

	if m.repo != nil {
		row, err := next.ToStoreModel()
		if err != nil {
			return ServerConfig{}, err
		}
		if err := m.persistUpdate(ctx, row, prev.Version, baseVersion != nil); err != nil {
			return ServerConfig{}, err
		}
	}

	m.mu.Lock()
	m.configs[key] = next.Clone()
	m.mu.Unlock()

	switch {
	case !next.Enabled:
		_ = m.closeLocked(ctx, key)
	case m.hasDialer(next.Transport):
		if _, err := m.connectLocked(ctx, key, next, nil); err != nil {
			return m.getConfigSnapshot(key), err
		}
	}

	out := m.getConfigSnapshot(key)
	m.recordHealthMetrics(ctx)
	m.logEvent(ctx, acct, "", "", "updated", "update", out)
	return out, nil
}

// SetEnabled enables or disables an existing server, opening or closing its
// live session accordingly. Optional baseVersion enforces optimistic locking.
func (m *Manager) SetEnabled(ctx context.Context, serverID string, enabled bool, baseVersion *int64) (ServerConfig, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ServerConfig{}, err
	}
	key := serverKey{accountID: acct, serverID: strings.TrimSpace(serverID)}

	m.mu.RLock()
	cur, ok := m.configs[key]
	m.mu.RUnlock()
	if !ok {
		return ServerConfig{}, ErrServerNotFound
	}
	if baseVersion != nil && cur.Version != *baseVersion {
		return ServerConfig{}, fmt.Errorf("%w: base_version %d does not match current version %d", ErrServerConflict, *baseVersion, cur.Version)
	}
	if cur.Enabled == enabled {
		// Ensure live session matches desired enabled state on retry.
		srvMu := m.lockFor(key)
		srvMu.Lock()
		defer srvMu.Unlock()
		if enabled && m.hasDialer(cur.Transport) {
			if _, err := m.connectLocked(ctx, key, cur, nil); err != nil {
				return m.getConfigSnapshot(key), err
			}
		} else if !enabled {
			_ = m.closeLocked(ctx, key)
		}
		return m.getConfigSnapshot(key), nil
	}

	cur.Enabled = enabled
	return m.Update(ctx, cur, baseVersion)
}

// Delete closes any live session for serverID and deletes its configuration
// from the caller's account.
func (m *Manager) Delete(ctx context.Context, serverID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	key := serverKey{accountID: acct, serverID: strings.TrimSpace(serverID)}
	srvMu := m.lockFor(key)
	srvMu.Lock()
	defer srvMu.Unlock()

	m.mu.RLock()
	cfg, exists := m.configs[key]
	m.mu.RUnlock()
	if !exists {
		return ErrServerNotFound
	}

	if err := m.closeLocked(ctx, key); err != nil {
		// Log close failure but still complete config removal so callers are
		// not stuck with a zombie server entry.
		m.logEvent(ctx, acct, "", "", "close_error_on_delete", "delete", cfg)
	}

	if m.repo != nil {
		if err := m.repo.Delete(ctx, key.serverID); err != nil && !errors.Is(err, ports.ErrNotFound) {
			return err
		}
	}

	m.mu.Lock()
	delete(m.configs, key)
	delete(m.healthState, key)
	m.mu.Unlock()

	m.recordHealthMetrics(ctx)
	m.logEvent(ctx, acct, "", "", "deleted", "delete", cfg)
	return nil
}

// Get returns a copy of the registered ServerConfig for serverID in the
// caller's account.
func (m *Manager) Get(ctx context.Context, serverID string) (ServerConfig, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ServerConfig{}, err
	}
	key := serverKey{accountID: acct, serverID: strings.TrimSpace(serverID)}
	m.mu.RLock()
	cfg, ok := m.configs[key]
	m.mu.RUnlock()
	if !ok {
		return ServerConfig{}, ErrServerNotFound
	}
	return cfg.Clone(), nil
}

// List returns all registered MCP server configurations in the caller's
// account, sorted deterministically by Name then ID.
func (m *Manager) List(ctx context.Context) ([]ServerConfig, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.RLock()
	out := make([]ServerConfig, 0)
	for key, cfg := range m.configs {
		if key.accountID == acct {
			out = append(out, cfg.Clone())
		}
	}
	m.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}

// Session returns the live ports.MCPSession for serverID in the caller's
// account, if connected.
func (m *Manager) Session(ctx context.Context, serverID string) (ports.MCPSession, bool, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, false, err
	}
	key := serverKey{accountID: acct, serverID: strings.TrimSpace(serverID)}
	m.mu.RLock()
	live := m.sessions[key]
	m.mu.RUnlock()
	if live == nil {
		return nil, false, nil
	}
	return live.session, true, nil
}

// Status returns a non-secret status snapshot for serverID in the caller's
// account.
func (m *Manager) Status(ctx context.Context, serverID string) (ServerStatus, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return ServerStatus{}, err
	}
	key := serverKey{accountID: acct, serverID: strings.TrimSpace(serverID)}
	m.mu.RLock()
	cfg, ok := m.configs[key]
	live := m.sessions[key]
	health := m.healthState[key]
	m.mu.RUnlock()
	if !ok {
		return ServerStatus{}, ErrServerNotFound
	}
	st := ServerStatus{
		Config: cfg.Clone(),
		Health: health,
	}
	if st.Health == "" {
		st.Health = cfg.Health
	}
	if live != nil {
		st.Connected = true
		st.Health = live.health
		st.ToolCount = len(live.tools)
		st.ConnectedAt = live.connectedAt
		st.ConsecutiveFailures = live.consecutiveFailures
		st.LastError = live.lastError
	}
	return st, nil
}

// CheckHealth probes the live session for serverID by calling Tools(ctx). After
// DefaultUnhealthyThreshold (3) consecutive failures, health transitions to
// HealthUnhealthy.
func (m *Manager) CheckHealth(ctx context.Context, serverID string) (HealthState, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return HealthUnknown, err
	}
	key := serverKey{accountID: acct, serverID: strings.TrimSpace(serverID)}
	srvMu := m.lockFor(key)
	srvMu.Lock()
	defer srvMu.Unlock()

	m.mu.RLock()
	live := m.sessions[key]
	cfg, hasCfg := m.configs[key]
	m.mu.RUnlock()
	if !hasCfg {
		return HealthUnknown, ErrServerNotFound
	}
	if live == nil {
		return HealthDisconnected, ErrSessionNotConnected
	}

	tools, err := live.session.Tools(ctx)
	m.mu.Lock()
	if err != nil {
		live.consecutiveFailures++
		live.lastError = "health probe failed"
		if live.consecutiveFailures >= m.unhealthyThreshold {
			live.health = HealthUnhealthy
		} else {
			live.health = HealthDegraded
		}
	} else {
		live.consecutiveFailures = 0
		live.lastError = ""
		live.tools = cloneTools(tools)
		live.health = HealthHealthy
	}
	state := live.health
	live.cfg.Health = state
	cfg.Health = state
	m.configs[key] = cfg
	m.healthState[key] = state
	m.mu.Unlock()

	m.recordHealthMetrics(ctx)
	return state, err
}

// SyncFromRepo loads all persisted MCPServer rows for the caller's account from
// the configured repository and connects any enabled servers whose transport
// has a registered dialer.
func (m *Manager) SyncFromRepo(ctx context.Context) (int, error) {
	if _, err := ports.RequireAccount(ctx); err != nil {
		return 0, err
	}
	if m.repo == nil {
		return 0, nil
	}
	var (
		cursor string
		loaded int
	)
	for {
		page, err := m.repo.List(ctx, ports.ListOpts{Limit: 100, Cursor: cursor})
		if err != nil {
			return loaded, err
		}
		for _, row := range page.Items {
			cfg, err := FromStoreModel(row)
			if err != nil {
				return loaded, err
			}
			key := serverKey{accountID: cfg.AccountID, serverID: cfg.ID}
			srvMu := m.lockFor(key)
			srvMu.Lock()
			m.mu.Lock()
			m.configs[key] = cfg.Clone()
			m.healthState[key] = cfg.Health
			m.mu.Unlock()
			if cfg.Enabled && m.hasDialer(cfg.Transport) {
				_, _ = m.connectLocked(ctx, key, cfg, nil)
			}
			srvMu.Unlock()
			loaded++
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	m.recordHealthMetrics(ctx)
	return loaded, nil
}

// ListBotServers returns all enabled MCP servers visible to botID within the
// caller's account according to scope ("bot:<id>" vs "account") and grant rules.
func (m *Manager) ListBotServers(ctx context.Context, botID string) ([]ServerConfig, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	grantSet, enforceGrants, err := m.resolveBotGrantSet(ctx, acct, botID)
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	visible := make([]ServerConfig, 0)
	for key, cfg := range m.configs {
		if key.accountID != acct || !cfg.Enabled {
			continue
		}
		if !isServerVisibleToBot(cfg, botID, grantSet, enforceGrants) {
			continue
		}
		visible = append(visible, cfg.Clone())
	}
	m.mu.RUnlock()

	sort.Slice(visible, func(i, j int) bool {
		if visible[i].Name != visible[j].Name {
			return visible[i].Name < visible[j].Name
		}
		return visible[i].ID < visible[j].ID
	})
	return visible, nil
}

// ListBotTools returns all non-blocked namespaced MCP tools ("<server>__<tool>")
// visible to botID across its granted, enabled servers in the caller's account.
func (m *Manager) ListBotTools(ctx context.Context, botID string) ([]NamespacedTool, error) {
	servers, err := m.ListBotServers(ctx, botID)
	if err != nil {
		return nil, err
	}
	if len(servers) == 0 {
		return nil, nil
	}

	seen := make(map[string]string)
	out := make([]NamespacedTool, 0)
	for _, cfg := range servers {
		tools, err := m.ensureSessionTools(ctx, cfg)
		if err != nil {
			return nil, err
		}
		for _, tool := range tools {
			pol := EffectiveToolPolicy(cfg, tool)
			if pol == ToolPolicyBlock {
				continue
			}
			qualified, err := NamespacedToolName(cfg.Name, tool.Name)
			if err != nil {
				return nil, err
			}
			if prevServer, dup := seen[qualified]; dup {
				return nil, fmt.Errorf("%w: %q exposed by both %q and %q", ErrToolNamespaceCollision, qualified, prevServer, cfg.ID)
			}
			seen[qualified] = cfg.ID
			out = append(out, NamespacedTool{
				QualifiedName: qualified,
				ServerID:      cfg.ID,
				ServerName:    cfg.Name,
				RemoteName:    tool.Name,
				Tool:          tool,
				Policy:        pol,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].QualifiedName < out[j].QualifiedName
	})
	return out, nil
}

// RegisterForBot registers every visible, non-blocked MCP tool for botID into
// the run loop's *loop.ToolRegistry under collision-free "<server>__<tool>"
// names. Every registered tool is tagged ToolClassMCP and marked untrusted
// ("mcp:<server>") via loop.ToolRegistry.RegisterMCP.
//
// Registration is atomic across servers: if a later server fails or collides,
// tools added earlier in the same call are unregistered before returning.
func (m *Manager) RegisterForBot(ctx context.Context, botID string, reg *loop.ToolRegistry) (int, error) {
	if reg == nil {
		return 0, fmt.Errorf("%w: tool registry must not be nil", ports.ErrInvalidInput)
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return 0, err
	}
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return 0, fmt.Errorf("%w: bot_id is required", ports.ErrInvalidInput)
	}

	ctx, span := m.tracer.Start(ctx, "mcp.registry.register_bot_tools")
	defer span.End()

	servers, err := m.ListBotServers(ctx, botID)
	if err != nil {
		span.RecordError(err)
		return 0, err
	}
	if len(servers) == 0 {
		return 0, nil
	}

	registeredNames := make([]string, 0)
	rollback := func() {
		for _, name := range registeredNames {
			reg.Unregister(name)
		}
	}

	total := 0
	for _, cfg := range servers {
		sess, tools, err := m.ensureLiveSession(ctx, cfg)
		if err != nil {
			rollback()
			span.RecordError(err)
			m.logEvent(ctx, acct, botID, "", "register_failed", "register_bot_tools", cfg)
			return 0, err
		}

		filtered := make([]ports.MCPTool, 0, len(tools))
		expectedNames := make([]string, 0, len(tools))
		for _, tool := range tools {
			if EffectiveToolPolicy(cfg, tool) == ToolPolicyBlock {
				continue
			}
			qualified, err := NamespacedToolName(cfg.Name, tool.Name)
			if err != nil {
				rollback()
				return 0, err
			}
			filtered = append(filtered, tool)
			expectedNames = append(expectedNames, qualified)
		}
		if len(filtered) == 0 {
			continue
		}

		adapter := &registrySessionAdapter{
			cfg:     cfg.Clone(),
			session: sess,
			tools:   filtered,
		}
		n, err := reg.RegisterMCP(ctx, cfg.Name, adapter)
		if err != nil {
			rollback()
			if errors.Is(err, ports.ErrConflict) {
				return 0, fmt.Errorf("%w: %v", ErrToolNamespaceCollision, err)
			}
			span.RecordError(err)
			return 0, err
		}
		registeredNames = append(registeredNames, expectedNames...)
		total += n
	}

	m.logEvent(ctx, acct, botID, "", "registered", "register_bot_tools", ServerConfig{
		AccountID: acct,
		Name:      fmt.Sprintf("bot:%s(%d_tools)", botID, total),
	})
	return total, nil
}

// EffectiveToolPolicy determines the active ToolPolicy for tool on cfg:
// explicit per-tool override on cfg.Tools wins; otherwise read-only annotated
// tools default to allow and all mutating/unknown tools default to ask.
func EffectiveToolPolicy(cfg ServerConfig, tool ports.MCPTool) ToolPolicy {
	if pol, ok := cfg.Tools[tool.Name]; ok && pol.Valid() {
		return pol
	}
	if tool.Annotations != nil && tool.Annotations.ReadOnlyHint && !tool.Annotations.IsDestructive() {
		return ToolPolicyAllow
	}
	return ToolPolicyAsk
}

func (m *Manager) ensureLiveSession(ctx context.Context, cfg ServerConfig) (ports.MCPSession, []ports.MCPTool, error) {
	key := serverKey{accountID: cfg.AccountID, serverID: cfg.ID}
	m.mu.RLock()
	live := m.sessions[key]
	m.mu.RUnlock()
	if live != nil {
		return live.session, cloneTools(live.tools), nil
	}
	if _, err := m.Connect(ctx, cfg); err != nil {
		return nil, nil, err
	}
	m.mu.RLock()
	live = m.sessions[key]
	m.mu.RUnlock()
	if live == nil {
		return nil, nil, ErrSessionNotConnected
	}
	return live.session, cloneTools(live.tools), nil
}

func (m *Manager) ensureSessionTools(ctx context.Context, cfg ServerConfig) ([]ports.MCPTool, error) {
	_, tools, err := m.ensureLiveSession(ctx, cfg)
	return tools, err
}

func (m *Manager) resolveBotGrantSet(ctx context.Context, acct, botID string) (map[string]struct{}, bool, error) {
	if m.grantSource != nil {
		refs, err := m.grantSource.ListMCPGrants(ctx, botID)
		if err != nil {
			return nil, true, err
		}
		return sliceToSet(refs), true, nil
	}
	if m.requireExplicitGrants || m.localGrants.HasAccountGrants(acct) {
		refs, err := m.localGrants.ListMCPGrants(ctx, botID)
		if err != nil {
			return nil, true, err
		}
		return sliceToSet(refs), true, nil
	}
	return nil, false, nil
}

func isServerVisibleToBot(cfg ServerConfig, botID string, grantSet map[string]struct{}, enforceGrants bool) bool {
	if targetBot, isBotScoped := cfg.ScopeBotID(); isBotScoped {
		return targetBot == botID
	}
	if !cfg.IsAccountWide() {
		return false
	}
	if !enforceGrants {
		return true
	}
	if _, ok := grantSet["*"]; ok {
		return true
	}
	if _, ok := grantSet[cfg.ID]; ok {
		return true
	}
	if _, ok := grantSet[cfg.Name]; ok {
		return true
	}
	return false
}

func (m *Manager) hasDialer(t Transport) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if d, ok := m.dialers[t]; ok && d != nil {
		return true
	}
	return m.defaultDialer != nil
}

func (m *Manager) nameInUseLocked(acct, name, excludeID string) bool {
	for key, cfg := range m.configs {
		if key.accountID == acct && key.serverID != excludeID && cfg.Name == name {
			return true
		}
	}
	return false
}

func (m *Manager) rollbackConfig(key serverKey) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.configs, key)
	delete(m.healthState, key)
}

func (m *Manager) getConfigSnapshot(key serverKey) ServerConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.configs[key].Clone()
}

func (m *Manager) setHealth(ctx context.Context, key serverKey, cfg ServerConfig, state HealthState, lastErr string) {
	m.mu.Lock()
	if stored, ok := m.configs[key]; ok {
		stored.Health = state
		m.configs[key] = stored
	}
	if live := m.sessions[key]; live != nil {
		live.health = state
		live.lastError = lastErr
	}
	m.healthState[key] = state
	m.mu.Unlock()
	m.recordHealthMetrics(ctx)
}

func (m *Manager) recordHealthMetrics(ctx context.Context) {
	if !m.hasHealthGauge {
		return
	}
	counts := make(map[healthKey]int64)
	m.mu.RLock()
	for key, cfg := range m.configs {
		state := m.healthState[key]
		if state == "" {
			state = cfg.Health
		}
		if state == "" {
			state = HealthUnknown
		}
		counts[healthKey{placement: cfg.RunsOn, state: state}]++
	}
	m.mu.RUnlock()

	if ctx == nil {
		ctx = context.Background()
	}
	for hk, count := range counts {
		// Strictly cardinality-safe attributes: placement and state only (no entity IDs).
		m.healthGauge.Record(ctx, count,
			attribute.String("placement", string(hk.placement)),
			attribute.String("state", string(hk.state)),
		)
	}
}

func (m *Manager) persistCreate(ctx context.Context, row mcpskills.MCPServer) error {
	if vRepo, ok := m.repo.(ports.VersionedRepo[mcpskills.MCPServer]); ok {
		err := vRepo.PutIfVersion(ctx, row, 0)
		if errors.Is(err, ports.ErrConflict) {
			return fmt.Errorf("%w: %v", ErrServerConflict, err)
		}
		return err
	}
	err := m.repo.Put(ctx, row)
	if errors.Is(err, ports.ErrConflict) {
		return fmt.Errorf("%w: %v", ErrServerConflict, err)
	}
	return err
}

func (m *Manager) persistUpdate(ctx context.Context, row mcpskills.MCPServer, prevVersion int64, optimistic bool) error {
	if optimistic {
		if vRepo, ok := m.repo.(ports.VersionedRepo[mcpskills.MCPServer]); ok {
			err := vRepo.PutIfVersion(ctx, row, prevVersion)
			if errors.Is(err, ports.ErrConflict) {
				return fmt.Errorf("%w: %v", ErrServerConflict, err)
			}
			return err
		}
	}
	err := m.repo.Put(ctx, row)
	if errors.Is(err, ports.ErrConflict) {
		return fmt.Errorf("%w: %v", ErrServerConflict, err)
	}
	return err
}

func (m *Manager) logEvent(ctx context.Context, accountID, botID, runID, outcome, op string, cfg ServerConfig) {
	if m == nil || m.logger == nil {
		return
	}
	m.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("op", op),
		slog.Any("server", cfg), // uses ServerConfig.LogValue() — redacts secrets and query params
		slog.String("version", buildinfo.FullVersion()),
		slog.String("commit", buildinfo.ShortHash()),
	)
}

// registrySessionAdapter wraps a live ports.MCPSession for registration into
// loop.ToolRegistry, filtering blocked tools and enforcing ServerConfig.Timeout.
type registrySessionAdapter struct {
	cfg     ServerConfig
	session ports.MCPSession
	tools   []ports.MCPTool
}

func (a *registrySessionAdapter) Tools(_ context.Context) ([]ports.MCPTool, error) {
	return cloneTools(a.tools), nil
}

func (a *registrySessionAdapter) Call(ctx context.Context, name string, args map[string]any) (*ports.MCPToolResult, error) {
	if pol, ok := a.cfg.Tools[name]; ok && pol == ToolPolicyBlock {
		return nil, fmt.Errorf("%w: tool %q is blocked by policy", ports.ErrUnknownTool, name)
	}
	timeout := a.cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultCallTimeout
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return a.session.Call(callCtx, name, args)
}

func (a *registrySessionAdapter) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	return a.session.Resources(ctx)
}

func (a *registrySessionAdapter) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	return a.session.ReadResource(ctx, uri)
}

func (a *registrySessionAdapter) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	return a.session.Prompts(ctx)
}

func (a *registrySessionAdapter) Close() error {
	return nil // Session lifecycle is owned by Manager, not individual ToolRegistry instances.
}

func cloneTools(in []ports.MCPTool) []ports.MCPTool {
	if len(in) == 0 {
		return nil
	}
	out := make([]ports.MCPTool, len(in))
	for i, t := range in {
		cp := t
		if len(t.InputSchema) > 0 {
			cp.InputSchema = append([]byte(nil), t.InputSchema...)
		}
		out[i] = cp
	}
	return out
}

func sliceToSet(in []string) map[string]struct{} {
	out := make(map[string]struct{}, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}
