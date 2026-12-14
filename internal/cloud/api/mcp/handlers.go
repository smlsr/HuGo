// Package mcp implements the HUGO Cloud HTTP API for MCP servers and CR-009
// digital integration discovery and routing policies (ticket API-MCP).
//
// It depends solely on pkg/ports interfaces and domain packages under
// internal/mcp/* so every handler can be tested hermetically with fakes.
// Secrets, tokens, passwords, and tenant columns are never returned in HTTP
// responses or emitted in structured logs.
package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/api/gen"
	authzenforcer "github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/paste"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	mcpstdio "github.com/hugo-ai/hugo/internal/mcp/stdio"
	"github.com/hugo-ai/hugo/internal/mcp/toolpolicy"
	"github.com/hugo-ai/hugo/internal/store/bots"
	"github.com/hugo-ai/hugo/internal/store/devices"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/store/prodcap"
	permstore "github.com/hugo-ai/hugo/internal/store/teampermissions"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/core/fakes"
	portprodcap "github.com/hugo-ai/hugo/pkg/ports/prodcap"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
)

const (
	// LogEvent is the canonical structured log event name for API-MCP.
	LogEvent = "api.api_mcp"

	// DefaultCloudCallbackPath is appended to BaseURL when constructing the
	// default cloud OAuth callback URL.
	DefaultCloudCallbackPath = "/api/v1/mcp/oauth/callback"

	// DefaultCloudCallbackURL is used when no explicit callback URL or BaseURL
	// is configured.
	DefaultCloudCallbackURL = "https://hugo.localtest.me" + DefaultCloudCallbackPath

	// codeInvalidState matches AUTH-TENANCY.md §4 for expired/replayed/unknown OAuth state.
	codeInvalidState = "invalid_state"

	maxTestTimeoutMS = 120_000
	maxJSONBodyBytes = 1 << 20 // 1 MiB cap on JSON request bodies
)

// KnownConnectorDirectoryStore abstracts the global signed known-connector
// directory repository (`known_connector_directory`).
type KnownConnectorDirectoryStore interface {
	ports.Repo[prodcap.KnownConnectorEntry]
	FindByDomain(ctx context.Context, domain string) ([]prodcap.KnownConnectorEntry, error)
}

// IntegrationDomainPolicyStore abstracts the tenant-scoped domain routing
// policy repository (`integration_domain_policies`).
type IntegrationDomainPolicyStore interface {
	ports.Repo[prodcap.IntegrationDomainPolicy]
	LookupByDomain(ctx context.Context, botID, domain string) (prodcap.IntegrationDomainPolicy, error)
}

// DiscoveredIntegrationStore abstracts the tenant-scoped discovered
// integrations cache repository (`discovered_integrations`).
type DiscoveredIntegrationStore interface {
	ports.Repo[prodcap.DiscoveredIntegration]
	ListByDomain(ctx context.Context, domain string, activeAt time.Time) ([]prodcap.DiscoveredIntegration, error)
}

// AuditEntry captures a non-secret mutation or decision audit record.
type AuditEntry struct {
	AccountID    string
	Actor        string
	Action       string
	ResourceType string
	ResourceID   string
	Decision     string
	CreatedAt    time.Time
}

// AuditRecorder persists append-only audit entries for API-MCP mutations.
type AuditRecorder interface {
	Record(ctx context.Context, entry AuditEntry) error
}

// Config configures a Handler serving all 17 API-MCP operations (11 MCP server
// operations plus 6 CR-009 integration catalog/discovery/policy operations).
type Config struct {
	Servers               ports.VersionedRepo[mcpskills.MCPServer]
	GatewayConnections    ports.Repo[mcpskills.MCPGatewayConnection]
	Directory             KnownConnectorDirectoryStore
	DomainPolicies        IntegrationDomainPolicyStore
	Discoveries           DiscoveredIntegrationStore
	Devices               ports.DeviceRepo[devices.Device]
	BotLeases             ports.BotLeaseRepo[devices.BotLease]
	Bots                  ports.BotRepo[bots.Bot]
	Tx                    ports.Tx
	IntegrationsTx        ports.Tx
	Enforcer              app.Enforcer
	AuthzAuditor          authzenforcer.AuditRecorder
	Catalog               registry.IntegrationCatalog
	Detectors             []portprodcap.IntegrationDetector
	Commands              ports.Commands
	Forwarder             ports.Forwarder
	RegistryManager       *registry.Manager
	ProbeDialer           registry.Dialer
	ProbeDialers          map[registry.Transport]registry.Dialer
	OAuthTokens           *mcpoauth.TokenManager
	OAuthFlows            *mcpoauth.FlowManager
	Secrets               ports.Secrets
	Audit                 AuditRecorder
	IdempotencyRepo       ports.Repo[httpx.IdempotencyRecord]
	Clock                 ports.Clock
	Logger                *slog.Logger
	CloudCallbackURL      string
	DefaultDeviceID       string
	LocalMode             bool
	AllowPrivateEndpoints bool
	OAuthStateSigningKey  []byte
	TeamPermissions       func() *permstore.Store
}

// Handler serves the API-MCP OpenAPI operations.
type Handler struct {
	servers               ports.VersionedRepo[mcpskills.MCPServer]
	gatewayConnections    ports.Repo[mcpskills.MCPGatewayConnection]
	directory             KnownConnectorDirectoryStore
	domainPolicies        IntegrationDomainPolicyStore
	discoveries           DiscoveredIntegrationStore
	devices               ports.DeviceRepo[devices.Device]
	botLeases             ports.BotLeaseRepo[devices.BotLease]
	bots                  ports.BotRepo[bots.Bot]
	tx                    ports.Tx
	integrationsTx        ports.Tx
	enforcer              app.Enforcer
	authzAuditor          authzenforcer.AuditRecorder
	app                   *app.App
	catalog               registry.IntegrationCatalog
	detectors             []portprodcap.IntegrationDetector
	commands              ports.Commands
	forwarder             ports.Forwarder
	registryMgr           *registry.Manager
	probeDialer           registry.Dialer
	probeDialers          map[registry.Transport]registry.Dialer
	oauthTokens           *mcpoauth.TokenManager
	oauthFlows            *mcpoauth.FlowManager
	secrets               ports.Secrets
	audit                 AuditRecorder
	idempotency           *httpx.IdempotencyMiddleware
	clock                 ports.Clock
	logger                *slog.Logger
	cloudCallbackURL      string
	defaultDeviceID       string
	localMode             bool
	allowPrivateEndpoints bool
	oauthStateKey         []byte
	teamPermissions       func() *permstore.Store

	metaMu         sync.RWMutex
	metaByID       map[string]serverSecretMeta
	oauthStateAcct map[string]oauthStateEntry
	domainLocksMu  sync.Mutex
	domainPolicyMu map[string]*sync.Mutex
}

type oauthStateEntry struct {
	accountID string
	expiresAt time.Time
}

// serverSecretMeta tracks non-secret metadata (env/header secret-ref maps,
// key names, domain, connector_id, oauth flag) alongside persisted mcp_servers
// rows. Raw secret values are never stored here.
type serverSecretMeta struct {
	accountID      string
	envRefs        map[string]string
	headerRefs     map[string]string
	envKeys        []string
	headerKeys     []string
	domain         string
	domainExplicit bool
	connectorID    string
	oauthConnected bool
	oauthExpiresAt *time.Time
}

// NewHandler constructs a Handler from cfg with safe defaults.
func NewHandler(cfg Config) *Handler {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	cat := cfg.Catalog
	if cat == nil {
		cat = registry.NewDefaultIntegrationCatalog()
	}
	cbURL := strings.TrimSpace(cfg.CloudCallbackURL)
	if cbURL == "" {
		cbURL = DefaultCloudCallbackURL
	}
	idemRepo := cfg.IdempotencyRepo
	if idemRepo == nil {
		idemRepo = fakes.NewMemoryRepo(
			httpx.IdempotencyRecordID,
			fakes.WithClone(httpx.CloneIdempotencyRecord),
		)
	}
	idemMW := httpx.NewIdempotencyMiddleware(httpx.IdempotencyConfig{
		Repo:  idemRepo,
		Clock: clk,
	})

	scopedSecrets := wrapTenantSecrets(cfg.Secrets, !cfg.LocalMode)
	oauthTokens := cfg.OAuthTokens
	oauthFlows := cfg.OAuthFlows
	if oauthTokens == nil && oauthFlows != nil {
		if provider, ok := any(oauthFlows).(oauthTokenManagerProvider); ok {
			oauthTokens = provider.TokenManager()
		}
	}
	var oauthHTTP *http.Client
	if oauthFlows == nil {
		if oauthTokens == nil && scopedSecrets != nil {
			oauthHTTP = NewSSRFSafeHTTPClient(nil, cfg.AllowPrivateEndpoints)
			oauthTokens = mcpoauth.NewTokenManager(scopedSecrets,
				mcpoauth.WithTokenClock(clk),
				mcpoauth.WithTokenLogger(logger),
				mcpoauth.WithTokenHTTPClient(oauthHTTP),
				mcpoauth.WithTokenAllowPrivateEndpoints(cfg.AllowPrivateEndpoints),
			)
		}
		if oauthTokens != nil {
			if oauthHTTP == nil {
				oauthHTTP = NewSSRFSafeHTTPClient(nil, cfg.AllowPrivateEndpoints)
			}
			oauthFlows = mcpoauth.NewFlowManager(oauthTokens,
				mcpoauth.WithFlowClock(clk),
				mcpoauth.WithFlowLogger(logger),
				mcpoauth.WithFlowHTTPClient(oauthHTTP),
				mcpoauth.WithAllowPrivateEndpoints(cfg.AllowPrivateEndpoints),
				mcpoauth.WithCloudCallbackURL(cbURL),
				mcpoauth.WithFlowSecrets(scopedSecrets),
			)
		}
	}
	var probeDialers map[registry.Transport]registry.Dialer
	if len(cfg.ProbeDialers) > 0 {
		probeDialers = make(map[registry.Transport]registry.Dialer, len(cfg.ProbeDialers))
		for tr, d := range cfg.ProbeDialers {
			if d != nil {
				probeDialers[tr] = d
			}
		}
	}

	return &Handler{
		servers:               cfg.Servers,
		gatewayConnections:    cfg.GatewayConnections,
		directory:             cfg.Directory,
		domainPolicies:        cfg.DomainPolicies,
		discoveries:           cfg.Discoveries,
		devices:               cfg.Devices,
		botLeases:             cfg.BotLeases,
		bots:                  cfg.Bots,
		tx:                    cfg.Tx,
		integrationsTx:        cfg.IntegrationsTx,
		enforcer:              cfg.Enforcer,
		authzAuditor:          cfg.AuthzAuditor,
		catalog:               cat,
		detectors:             slices.Clone(cfg.Detectors),
		commands:              cfg.Commands,
		forwarder:             cfg.Forwarder,
		registryMgr:           cfg.RegistryManager,
		probeDialer:           cfg.ProbeDialer,
		probeDialers:          probeDialers,
		oauthTokens:           oauthTokens,
		oauthFlows:            oauthFlows,
		secrets:               scopedSecrets,
		audit:                 cfg.Audit,
		idempotency:           idemMW,
		clock:                 clk,
		logger:                logger,
		cloudCallbackURL:      cbURL,
		defaultDeviceID:       strings.TrimSpace(cfg.DefaultDeviceID),
		localMode:             cfg.LocalMode,
		allowPrivateEndpoints: cfg.AllowPrivateEndpoints,
		oauthStateKey:         defaultOAuthStateKey(cfg.OAuthStateSigningKey),
		teamPermissions:       cfg.TeamPermissions,
		metaByID:              make(map[string]serverSecretMeta),
		oauthStateAcct:        make(map[string]oauthStateEntry),
		domainPolicyMu:        make(map[string]*sync.Mutex),
	}
}

// mcpServer wraps a base gen.ServerInterface to serve the 17 API-MCP
// operations while delegating every other OpenAPI operation to base.
type mcpServer struct {
	gen.ServerInterface
	handler *Handler
	base    gen.ServerInterface
	app     *app.App
	once    sync.Once
}

// WrapServer composes h onto base so all 17 API-MCP operations are served by h
// while every other OpenAPI operation delegates to base (defaulting to
// gen.Unimplemented{}).
func WrapServer(base gen.ServerInterface, h *Handler) gen.ServerInterface {
	s := newMCPServer(base, h, nil)
	s.resolve()
	return s
}

func newMCPServer(base gen.ServerInterface, h *Handler, a *app.App) *mcpServer {
	if prev, ok := base.(*mcpServer); ok {
		base = prev.base
		if a == nil {
			a = prev.app
		}
	}
	return &mcpServer{handler: h, base: base, app: a}
}

func (s *mcpServer) resolve() {
	s.once.Do(func() {
		switch {
		case s.base != nil:
			s.ServerInterface = s.base
		case s.app != nil && s.app.StrictServer != nil:
			s.ServerInterface = gen.NewStrictHandlerWithOptions(s.app.StrictServer, s.app.StrictMiddlewares, gen.StrictHTTPServerOptions{
				RequestErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, err)
				},
				ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
					httpx.FromError(w, r, err)
				},
			})
		default:
			s.ServerInterface = gen.Unimplemented{}
		}
	})
}

func (s *mcpServer) resolveMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.resolve()
		next.ServeHTTP(w, r)
	})
}

// Compile-time assertions confirming concrete store repositories satisfy the
// API-MCP port interfaces.
var (
	_ ports.VersionedRepo[mcpskills.MCPServer]   = (*mcpskills.MCPServerRepo)(nil)
	_ ports.Repo[mcpskills.MCPGatewayConnection] = (*mcpskills.MCPGatewayConnectionRepo)(nil)
	_ KnownConnectorDirectoryStore               = (*prodcap.KnownConnectorDirectoryRepo)(nil)
	_ IntegrationDomainPolicyStore               = (*prodcap.IntegrationDomainPolicyRepo)(nil)
	_ DiscoveredIntegrationStore                 = (*prodcap.DiscoveredIntegrationRepo)(nil)
)

// WireApp wires the API-MCP handlers into hugo-cloud's API App from
// cmd/hugo-cloud/wire.go when the backing repositories are registered.
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI || a.Repos == nil {
		return
	}

	var cfg Config
	cfg.Clock = a.Clock
	cfg.Logger = a.Logger
	cfg.Secrets = a.Secrets
	cfg.Commands = a.Commands
	cfg.Forwarder = a.Forwarder
	cfg.Tx = a.Tx
	cfg.Enforcer = a.Enforcer
	cfg.IdempotencyRepo = a.Repos.Idempotency

	if cfg.Enforcer == nil {
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if enf, ok := raw.(app.Enforcer); ok {
				cfg.Enforcer = enf
			}
		}
	}
	if raw, ok := a.Repos.Lookup("authz.auditor"); ok {
		if aud, ok := raw.(authzenforcer.AuditRecorder); ok {
			cfg.AuthzAuditor = aud
		}
	}
	for _, key := range []string{"devices", "devices.devices", "sync.devices", "core.devices", "devices.store", "sync.store"} {
		if raw, ok := a.Repos.Lookup(key); ok {
			if repo, ok := raw.(ports.DeviceRepo[devices.Device]); ok {
				cfg.Devices = repo
				break
			}
			if store, ok := raw.(*devices.Store); ok && store != nil && store.Devices != nil {
				cfg.Devices = store.Devices
				break
			}
		}
	}
	for _, key := range []string{"bot_leases", "devices.bot_leases", "sync.bot_leases", "core.bot_leases", "devices.store", "sync.store"} {
		if raw, ok := a.Repos.Lookup(key); ok {
			if repo, ok := raw.(ports.BotLeaseRepo[devices.BotLease]); ok {
				cfg.BotLeases = repo
				break
			}
			if store, ok := raw.(*devices.Store); ok && store != nil && store.BotLeases != nil {
				cfg.BotLeases = store.BotLeases
				break
			}
		}
	}
	for _, key := range []string{"bots", "bots.bots", "core.bots"} {
		if raw, ok := a.Repos.Lookup(key); ok {
			if repo, ok := raw.(ports.BotRepo[bots.Bot]); ok {
				cfg.Bots = repo
				break
			}
		}
	}
	if cfg.Tx == nil {
		for _, key := range []string{"mcp_skills.store", "core.store"} {
			if raw, ok := a.Repos.Lookup(key); ok {
				if tx, ok := raw.(ports.Tx); ok {
					cfg.Tx = tx
					break
				}
			}
		}
	}
	if raw, ok := a.Repos.Lookup("prodcap.store"); ok {
		if tx, ok := raw.(ports.Tx); ok {
			cfg.IntegrationsTx = tx
		}
	}

	if base := strings.TrimRight(strings.TrimSpace(a.Config.BaseURL), "/"); base != "" {
		cfg.CloudCallbackURL = base + DefaultCloudCallbackPath
	}
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNameMCPServers); ok {
		if repo, ok := raw.(ports.VersionedRepo[mcpskills.MCPServer]); ok {
			cfg.Servers = repo
		}
	}
	if raw, ok := a.Repos.Lookup(mcpskills.RepoNameMCPGatewayConnections); ok {
		if repo, ok := raw.(ports.Repo[mcpskills.MCPGatewayConnection]); ok {
			cfg.GatewayConnections = repo
		}
	}
	if raw, ok := a.Repos.Lookup(prodcap.RepoNameKnownConnectorDirectory); ok {
		if repo, ok := raw.(KnownConnectorDirectoryStore); ok {
			cfg.Directory = repo
		}
	}
	if raw, ok := a.Repos.Lookup(prodcap.RepoNameIntegrationDomainPolicies); ok {
		if repo, ok := raw.(IntegrationDomainPolicyStore); ok {
			cfg.DomainPolicies = repo
		}
	}
	if raw, ok := a.Repos.Lookup(prodcap.RepoNameDiscoveredIntegrations); ok {
		if repo, ok := raw.(DiscoveredIntegrationStore); ok {
			cfg.Discoveries = repo
		}
	}
	if cfg.Commands == nil {
		if raw, ok := a.Repos.Lookup("remote.commands"); ok {
			if cmds, ok := raw.(ports.Commands); ok {
				cfg.Commands = cmds
			}
		}
	}
	if cfg.Forwarder == nil {
		if raw, ok := a.Repos.Lookup("remote.forwarder"); ok {
			if fwd, ok := raw.(ports.Forwarder); ok {
				cfg.Forwarder = fwd
			}
		}
	}
	if raw, ok := a.Repos.Lookup("mcp.registry.manager"); ok {
		if mgr, ok := raw.(*registry.Manager); ok {
			cfg.RegistryManager = mgr
		}
	}
	if raw, ok := a.Repos.Lookup("mcp.oauth.token_manager"); ok {
		if tm, ok := raw.(*mcpoauth.TokenManager); ok {
			cfg.OAuthTokens = tm
		}
	}
	if raw, ok := a.Repos.Lookup("mcp.oauth.flow_manager"); ok {
		if fm, ok := raw.(*mcpoauth.FlowManager); ok {
			cfg.OAuthFlows = fm
		}
	}
	if raw, ok := a.Repos.Lookup("mcp.probe.dialer"); ok {
		if d, ok := raw.(registry.Dialer); ok {
			cfg.ProbeDialer = d
		}
	}
	if raw, ok := a.Repos.Lookup("mcp.probe.dialers"); ok {
		if ds, ok := raw.(map[registry.Transport]registry.Dialer); ok {
			cfg.ProbeDialers = ds
		}
	}
	if cfg.Secrets == nil {
		if raw, ok := a.Repos.Lookup("secrets.store"); ok {
			if sec, ok := raw.(ports.Secrets); ok {
				cfg.Secrets = sec
			}
		}
	}
	if cfg.Secrets == nil && a.Secrets != nil {
		cfg.Secrets = a.Secrets
	}
	if len(cfg.OAuthStateSigningKey) == 0 {
		if raw, ok := a.Repos.Lookup("mcp.oauth.state_signing_key"); ok {
			if keyBytes, ok := raw.([]byte); ok && len(keyBytes) >= 16 {
				cfg.OAuthStateSigningKey = keyBytes
			}
		}
	}
	if len(cfg.OAuthStateSigningKey) == 0 && cfg.Secrets != nil {
		cfg.OAuthStateSigningKey = deriveOAuthStateSigningKey(cfg.Secrets, a.Config.SecretIDs)
	}
	if raw, ok := a.Repos.Lookup("audit.writer"); ok {
		if aud, ok := raw.(AuditRecorder); ok {
			cfg.Audit = aud
		}
	}
	if cfg.TeamPermissions == nil {
		cfg.TeamPermissions = func() *permstore.Store {
			if raw, ok := a.Repos.Lookup(permstore.RepoKeyStore); ok {
				if st, ok := raw.(*permstore.Store); ok {
					return st
				}
			}
			return nil
		}
	}

	if cfg.Servers == nil && cfg.Directory == nil && cfg.DomainPolicies == nil && cfg.Discoveries == nil {
		return
	}

	h := NewHandler(cfg)
	h.app = a
	wrapped := newMCPServer(a.Server, h, a)
	if a.Server != nil {
		wrapped.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, wrapped.resolveMiddleware)
	}
	a.Server = wrapped
	a.Repos.Register("api.mcp", h)
}

// --- ServerInterface delegation methods ---

func (s *mcpServer) ListMcpServers(w http.ResponseWriter, r *http.Request, params gen.ListMcpServersParams) {
	s.handler.ListMcpServers(w, r, params)
}

func (s *mcpServer) CreateMcpServer(w http.ResponseWriter, r *http.Request, params gen.CreateMcpServerParams) {
	s.handler.CreateMcpServer(w, r, params)
}

func (s *mcpServer) ParseMcpPaste(w http.ResponseWriter, r *http.Request, params gen.ParseMcpPasteParams) {
	s.handler.ParseMcpPaste(w, r, params)
}

func (s *mcpServer) GetMcpServer(w http.ResponseWriter, r *http.Request, serverId string) {
	s.handler.GetMcpServer(w, r, serverId)
}

func (s *mcpServer) UpdateMcpServer(w http.ResponseWriter, r *http.Request, serverId string, params gen.UpdateMcpServerParams) {
	s.handler.UpdateMcpServer(w, r, serverId, params)
}

func (s *mcpServer) DeleteMcpServer(w http.ResponseWriter, r *http.Request, serverId string, params gen.DeleteMcpServerParams) {
	s.handler.DeleteMcpServer(w, r, serverId, params)
}

func (s *mcpServer) TestMcpServer(w http.ResponseWriter, r *http.Request, serverId string, params gen.TestMcpServerParams) {
	s.handler.TestMcpServer(w, r, serverId, params)
}

func (s *mcpServer) ListMcpTools(w http.ResponseWriter, r *http.Request, serverId string, params gen.ListMcpToolsParams) {
	s.handler.ListMcpTools(w, r, serverId, params)
}

func (s *mcpServer) PutMcpToolPolicy(w http.ResponseWriter, r *http.Request, serverId string, tool string, params gen.PutMcpToolPolicyParams) {
	s.handler.PutMcpToolPolicy(w, r, serverId, tool, params)
}

func (s *mcpServer) StartMcpOAuth(w http.ResponseWriter, r *http.Request, serverId string, params gen.StartMcpOAuthParams) {
	s.handler.StartMcpOAuth(w, r, serverId, params)
}

func (s *mcpServer) McpOAuthCallback(w http.ResponseWriter, r *http.Request, params gen.McpOAuthCallbackParams) {
	s.handler.McpOAuthCallback(w, r, params)
}

func (s *mcpServer) ListTop20Integrations(w http.ResponseWriter, r *http.Request, params gen.ListTop20IntegrationsParams) {
	s.handler.ListTop20Integrations(w, r, params)
}

func (s *mcpServer) ListKnownDirectory(w http.ResponseWriter, r *http.Request, params gen.ListKnownDirectoryParams) {
	s.handler.ListKnownDirectory(w, r, params)
}

func (s *mcpServer) DiscoverDomainIntegrations(w http.ResponseWriter, r *http.Request, params gen.DiscoverDomainIntegrationsParams) {
	s.handler.DiscoverDomainIntegrations(w, r, params)
}

func (s *mcpServer) DecideDiscoveredIntegration(w http.ResponseWriter, r *http.Request, id string, params gen.DecideDiscoveredIntegrationParams) {
	s.handler.DecideDiscoveredIntegration(w, r, id, params)
}

func (s *mcpServer) ListDomainPolicies(w http.ResponseWriter, r *http.Request, params gen.ListDomainPoliciesParams) {
	s.handler.ListDomainPolicies(w, r, params)
}

func (s *mcpServer) PutDomainRoutingPolicy(w http.ResponseWriter, r *http.Request, params gen.PutDomainRoutingPolicyParams) {
	s.handler.PutDomainRoutingPolicy(w, r, params)
}

// --- 11 Base MCP Server Operations ---

// ListMcpServers handles GET /api/v1/mcp/servers.
func (h *Handler) ListMcpServers(w http.ResponseWriter, r *http.Request, params gen.ListMcpServersParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "read", "listMcpServers")
	if !ok {
		return
	}
	if h.servers == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(r.Context(), acct, "", "invalid_page_params", "listMcpServers")
		httpx.FromError(w, r, err)
		return
	}

	filter := make(map[string]string)
	if params.Name != nil && strings.TrimSpace(*params.Name) != "" {
		filter["name"] = strings.TrimSpace(*params.Name)
	}
	if params.Transport != nil && strings.TrimSpace(string(*params.Transport)) != "" {
		norm, err := normalizeTransport(string(*params.Transport))
		if err != nil {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/transport", Message: err.Error()})
			return
		}
		filter["transport"] = string(norm)
	}
	if params.RunsOn != nil && strings.TrimSpace(string(*params.RunsOn)) != "" {
		norm, err := normalizeRunsOn(string(*params.RunsOn))
		if err != nil {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/runs_on", Message: err.Error()})
			return
		}
		filter["runs_on"] = string(norm)
	}
	if params.Scope != nil && strings.TrimSpace(*params.Scope) != "" {
		scope := strings.TrimSpace(*params.Scope)
		if botID := botIDFromScope(scope); botID != "" {
			if !h.validateTargetBot(w, r, acct, principal, botID, "/scope", "mcp_server", "read", "listMcpServers") {
				return
			}
		}
		filter["scope"] = scope
	}
	if params.Source != nil && strings.TrimSpace(*params.Source) != "" {
		filter["source"] = strings.TrimSpace(*params.Source)
	}
	if params.Health != nil && strings.TrimSpace(*params.Health) != "" {
		filter["health"] = strings.TrimSpace(*params.Health)
	}
	if params.Enabled != nil {
		filter["enabled"] = strconv.FormatBool(*params.Enabled)
	}

	page, err := h.servers.List(r.Context(), pageParams.ListOpts(filter))
	if err != nil {
		h.logOutcome(r.Context(), acct, "", "list_error", "listMcpServers")
		httpx.FromError(w, r, err)
		return
	}

	items := make([]gen.McpServer, 0, len(page.Items))
	for _, row := range page.Items {
		if row.AccountID != acct {
			continue
		}
		items = append(items, h.projectServer(r.Context(), row, false))
	}

	httpx.WriteNextLink(w, r, page.NextCursor)
	resp := struct {
		Items      []gen.McpServer `json:"items"`
		NextCursor *string         `json:"next_cursor,omitempty"`
	}{
		Items: items,
	}
	if page.NextCursor != "" {
		nc := page.NextCursor
		resp.NextCursor = &nc
	}
	h.logOutcome(r.Context(), acct, "", "ok", "listMcpServers")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) resolveTeamPermissions() *permstore.Store {
	if h == nil {
		return nil
	}
	if h.teamPermissions != nil {
		return h.teamPermissions()
	}
	if h.app != nil && h.app.Repos != nil {
		if raw, ok := h.app.Repos.Lookup(permstore.RepoKeyStore); ok {
			if st, ok := raw.(*permstore.Store); ok {
				return st
			}
		}
	}
	return nil
}

func (h *Handler) checkPersonalMCPAllowed(w http.ResponseWriter, r *http.Request, acct string, cfg registry.ServerConfig, opName string) bool {
	st := h.resolveTeamPermissions()
	if st == nil {
		return true
	}
	eff, pErr := st.EffectivePolicy(r.Context(), acct)
	if pErr != nil {
		h.logOutcome(r.Context(), acct, "", "team_permissions_error", opName)
		httpx.ErrorContext(w, r.Context(), http.StatusInternalServerError, httpx.CodeInternal, errors.New("failed to evaluate team permissions policy"))
		return false
	}
	if !eff.Enforced {
		return true
	}
	if !eff.AllowPersonalMCP {
		h.logOutcome(r.Context(), acct, "", permstore.CodePersonalMCPDisabled, opName)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, permstore.CodePersonalMCPDisabled, errors.New("personal MCP servers are disabled by Team Permissions"))
		return false
	}
	if !permstore.MatchMCPAllowlist(eff.MCPAllowlist, cfg.Name, cfg.URL, cfg.Command) {
		h.logOutcome(r.Context(), acct, "", permstore.CodeMCPNotAllowlisted, opName)
		httpx.ErrorContext(w, r.Context(), http.StatusForbidden, permstore.CodeMCPNotAllowlisted, errors.New("MCP server is not permitted by the organization's MCP Allow List"))
		return false
	}
	return true
}

// CreateMcpServer handles POST /api/v1/mcp/servers.
func (h *Handler) CreateMcpServer(w http.ResponseWriter, r *http.Request, params gen.CreateMcpServerParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "write", "createMcpServer")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.servers == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
			return
		}

		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "createMcpServer")
			httpx.FromError(w, r, err)
			return
		}

		cfg, meta, deviceID, err := parseCreateServerInput(acct, rawBody, h.allowPrivateEndpoints)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "validation_failed", "createMcpServer")
			httpx.FromError(w, r, err)
			return
		}

		// CR-036 fail-closed Team Permissions enforcement for personal MCP creation & MCP allowlist.
		if !h.checkPersonalMCPAllowed(w, r, acct, cfg, "createMcpServer") {
			return
		}

		if botID := botIDFromScope(cfg.Scope); botID != "" {
			if !h.validateTargetBot(w, r, acct, principal, botID, "/scope", "mcp_server", "write", "createMcpServer") {
				return
			}
		}
		var targets []string
		if deviceID != "" {
			if !h.validateTargetDevice(w, r, acct, principal, deviceID, "mcp_server", "write", "createMcpServer") {
				return
			}
			targets = []string{deviceID}
		} else if isBotHostedPlacement(cfg.RunsOn) {
			targets = h.resolveActiveDevicesForAccount(r.Context(), acct, botIDFromScope(cfg.Scope))
		}

		row, err := serverConfigToStoreModel(cfg)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "validation_failed", "createMcpServer")
			httpx.FromError(w, r, mapRegistryValidationError(err))
			return
		}

		var cmdPayload []byte
		if len(targets) > 0 && h.commands != nil {
			cmdCfg, tErr := translateServerConfigRefsForRegistry(acct, cfg, isBotHostedPlacement(cfg.RunsOn))
			if tErr != nil {
				h.logOutcome(r.Context(), acct, "", "validation_failed", "createMcpServer")
				httpx.FromError(w, r, &httpx.FieldError{Field: "/env", Message: tErr.Error()})
				return
			}
			cmdPayload, err = json.Marshal(registry.CreateServerCommand{
				IdempotencyKey: idemKeyString(params.IdempotencyKey),
				Server:         cmdCfg,
			})
			if err != nil {
				h.logOutcome(r.Context(), acct, botIDFromScope(cfg.Scope), "marshal_error", "createMcpServer")
				httpx.FromError(w, r, err)
				return
			}
		}

		if err := h.runInTx(r.Context(), func(txCtx context.Context) error {
			if err := h.servers.PutIfVersion(txCtx, row, 0); err != nil {
				return err
			}
			if err := h.persistServerMetaTx(txCtx, acct, row.ID, meta, nil); err != nil {
				return err
			}
			return h.appendAudit(txCtx, acct, "mcp_server.create", "mcp_server", row.ID, "allow")
		}); err != nil {
			h.logOutcome(r.Context(), acct, botIDFromScope(cfg.Scope), "put_error", "createMcpServer")
			httpx.FromError(w, r, err)
			return
		}

		queued := false
		if len(targets) > 0 && h.commands != nil {
			var qErr error
			queued, qErr = h.enqueueCommandsToDevices(r.Context(), targets, registry.CmdServerCreate, cmdPayload)
			if qErr != nil {
				cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(r.Context()), acct), 5*time.Second)
				defer cancel()
				_ = h.runInTx(cleanupCtx, func(txCtx context.Context) error {
					_ = h.deleteServerMetaTx(txCtx, acct, row.ID)
					return h.servers.Delete(txCtx, row.ID)
				})
				h.logOutcome(r.Context(), acct, botIDFromScope(cfg.Scope), "enqueue_error", "createMcpServer")
				httpx.FromError(w, r, qErr)
				return
			}
		}

		h.recordServerMeta(row.ID, meta)
		h.logOutcome(r.Context(), acct, botIDFromScope(cfg.Scope), "ok", "createMcpServer")
		_ = httpx.WriteJSON(w, http.StatusOK, h.projectServer(r.Context(), row, queued))
	})
}

// ParseMcpPaste handles POST /api/v1/mcp/parse.
func (h *Handler) ParseMcpPaste(w http.ResponseWriter, r *http.Request, _ gen.ParseMcpPasteParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "write", "parseMcpPaste")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "parseMcpPaste")
			httpx.FromError(w, r, err)
			return
		}

		input, err := extractPasteInput(rawBody)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "validation_failed", "parseMcpPaste")
			httpx.FromError(w, r, err)
			return
		}

		parsed, err := paste.ParseWithLogger(input, h.logger, acct, "", "")
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "parse_failed", "parseMcpPaste")
			httpx.FromError(w, r, &httpx.FieldError{Field: "/input", Message: sanitizePasteError(err)})
			return
		}

		drafts := make([]gen.McpParseDraft, 0, len(parsed.Drafts))
		for _, d := range parsed.Drafts {
			drafts = append(drafts, projectParseDraft(d))
		}

		resp := gen.McpParseResponse{
			Kind:   string(parsed.Kind),
			Drafts: drafts,
		}
		h.logOutcome(r.Context(), acct, "", "ok", "parseMcpPaste")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// GetMcpServer handles GET /api/v1/mcp/servers/{serverId}.
func (h *Handler) GetMcpServer(w http.ResponseWriter, r *http.Request, serverId string) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "read", "getMcpServer")
	if !ok {
		return
	}
	if h.servers == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
		return
	}

	row, err := h.servers.Get(r.Context(), strings.TrimSpace(serverId))
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectCrossTenant(w, r, principal, "mcp_server", "read", "getMcpServer")
			return
		}
		h.logOutcome(r.Context(), acct, "", "get_error", "getMcpServer")
		httpx.FromError(w, r, err)
		return
	}
	if row.AccountID != acct {
		h.rejectCrossTenant(w, r, principal, "mcp_server", "read", "getMcpServer")
		return
	}

	h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "ok", "getMcpServer")
	_ = httpx.WriteJSON(w, http.StatusOK, h.projectServer(r.Context(), row, false))
}

// UpdateMcpServer handles PATCH /api/v1/mcp/servers/{serverId}.
func (h *Handler) UpdateMcpServer(w http.ResponseWriter, r *http.Request, serverId string, params gen.UpdateMcpServerParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "write", "updateMcpServer")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.servers == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
			return
		}

		existing, err := h.servers.Get(r.Context(), strings.TrimSpace(serverId))
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "updateMcpServer")
				return
			}
			h.logOutcome(r.Context(), acct, "", "get_error", "updateMcpServer")
			httpx.FromError(w, r, err)
			return
		}
		if existing.AccountID != acct {
			h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "updateMcpServer")
			return
		}

		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "updateMcpServer")
			httpx.FromError(w, r, err)
			return
		}

		baseCfg, err := registry.FromStoreModel(existing)
		if err != nil {
			baseCfg = storeRowToConfig(existing)
		}
		existingMeta := h.loadServerMeta(r.Context(), acct, existing.ID)
		hydrateConfigFromMeta(&baseCfg, existingMeta)

		updatedCfg, updatedMeta, baseVersion, deviceID, enabledOnly, err := applyUpdateServerInput(acct, baseCfg, existingMeta, rawBody, h.allowPrivateEndpoints)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "validation_failed", "updateMcpServer")
			httpx.FromError(w, r, err)
			return
		}

		// CR-036 fail-closed Team Permissions enforcement on updates: disabling an
		// existing server (`enabled: false` only) stays allowed so members can turn off
		// legacy servers, while re-enabling or mutating URL/command/config must satisfy
		// `allow_personal_mcp` and `mcp_allowlist`.
		if !(enabledOnly && !updatedCfg.Enabled) {
			if !h.checkPersonalMCPAllowed(w, r, acct, updatedCfg, "updateMcpServer") {
				return
			}
		}

		if botID := botIDFromScope(updatedCfg.Scope); botID != "" {
			if !h.validateTargetBot(w, r, acct, principal, botID, "/scope", "mcp_server", "write", "updateMcpServer") {
				return
			}
		}
		var targets []string
		if deviceID != "" {
			if !h.validateTargetDevice(w, r, acct, principal, deviceID, "mcp_server", "write", "updateMcpServer") {
				return
			}
			targets = []string{deviceID}
		} else if isBotHostedPlacement(updatedCfg.RunsOn) {
			targets = h.resolveActiveDevicesForAccount(r.Context(), acct, botIDFromScope(updatedCfg.Scope))
		}

		expectVersion := existing.Version
		if baseVersion != nil {
			if *baseVersion != existing.Version {
				h.logOutcome(r.Context(), acct, "", "version_conflict", "updateMcpServer")
				httpx.ErrorContext(w, r.Context(), http.StatusConflict, httpx.CodeConflict,
					fmt.Errorf("version conflict: expected %d, current %d", *baseVersion, existing.Version))
				return
			}
			expectVersion = *baseVersion
		}
		updatedCfg.Version = existing.Version + 1

		row, err := serverConfigToStoreModel(updatedCfg)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "validation_failed", "updateMcpServer")
			httpx.FromError(w, r, mapRegistryValidationError(err))
			return
		}

		var cmdType string
		var cmdPayload []byte
		if len(targets) > 0 && h.commands != nil {
			var mErr error
			if enabledOnly {
				cmdType = registry.CmdServerEnable
				bv := expectVersion
				cmdPayload, mErr = json.Marshal(registry.EnableServerCommand{
					IdempotencyKey: idemKeyString(params.IdempotencyKey),
					ServerID:       row.ID,
					Enabled:        row.Enabled,
					BaseVersion:    &bv,
				})
			} else {
				cmdType = registry.CmdServerUpdate
				bv := expectVersion
				cmdCfg, tErr := translateServerConfigRefsForRegistry(acct, updatedCfg, isBotHostedPlacement(updatedCfg.RunsOn))
				if tErr != nil {
					h.logOutcome(r.Context(), acct, "", "validation_failed", "updateMcpServer")
					httpx.FromError(w, r, &httpx.FieldError{Field: "/env", Message: tErr.Error()})
					return
				}
				cmdPayload, mErr = json.Marshal(registry.UpdateServerCommand{
					IdempotencyKey: idemKeyString(params.IdempotencyKey),
					BaseVersion:    &bv,
					Server:         cmdCfg,
				})
			}
			if mErr != nil {
				h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "marshal_error", "updateMcpServer")
				httpx.FromError(w, r, mErr)
				return
			}
		}

		if err := h.runInTx(r.Context(), func(txCtx context.Context) error {
			if err := h.servers.PutIfVersion(txCtx, row, expectVersion); err != nil {
				return err
			}
			if err := h.persistServerMetaTx(txCtx, acct, row.ID, updatedMeta, updatedMeta.oauthExpiresAt); err != nil {
				return err
			}
			return h.appendAudit(txCtx, acct, "mcp_server.update", "mcp_server", row.ID, "allow")
		}); err != nil {
			h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "put_error", "updateMcpServer")
			httpx.FromError(w, r, err)
			return
		}

		queued := false
		if len(targets) > 0 && h.commands != nil {
			var qErr error
			queued, qErr = h.enqueueCommandsToDevices(r.Context(), targets, cmdType, cmdPayload)
			if qErr != nil {
				cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(r.Context()), acct), 5*time.Second)
				defer cancel()
				_ = h.runInTx(cleanupCtx, func(txCtx context.Context) error {
					if err := h.servers.PutIfVersion(txCtx, existing, row.Version); err != nil {
						return err
					}
					return h.persistServerMetaTx(txCtx, acct, existing.ID, existingMeta, existingMeta.oauthExpiresAt)
				})
				h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "enqueue_error", "updateMcpServer")
				httpx.FromError(w, r, qErr)
				return
			}
		}

		h.recordServerMeta(row.ID, updatedMeta)
		h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "ok", "updateMcpServer")
		_ = httpx.WriteJSON(w, http.StatusOK, h.projectServer(r.Context(), row, queued))
	})
}

// DeleteMcpServer handles DELETE /api/v1/mcp/servers/{serverId}.
func (h *Handler) DeleteMcpServer(w http.ResponseWriter, r *http.Request, serverId string, params gen.DeleteMcpServerParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "write", "deleteMcpServer")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.servers == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
			return
		}

		id := strings.TrimSpace(serverId)
		existing, err := h.servers.Get(r.Context(), id)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "deleteMcpServer")
				return
			}
			h.logOutcome(r.Context(), acct, "", "get_error", "deleteMcpServer")
			httpx.FromError(w, r, err)
			return
		}
		if existing.AccountID != acct {
			h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "deleteMcpServer")
			return
		}

		existingMeta := h.loadServerMeta(r.Context(), acct, id)
		var targets []string
		if isBotHostedPlacement(registry.Placement(existing.RunsOn)) {
			targets = h.resolveActiveDevicesForAccount(r.Context(), acct, botIDFromScope(existing.Scope))
		}

		var cmdPayload []byte
		if len(targets) > 0 && h.commands != nil {
			cmdPayload, err = json.Marshal(registry.DeleteServerCommand{
				IdempotencyKey: idemKeyString(params.IdempotencyKey),
				ServerID:       id,
			})
			if err != nil {
				h.logOutcome(r.Context(), acct, botIDFromScope(existing.Scope), "marshal_error", "deleteMcpServer")
				httpx.FromError(w, r, err)
				return
			}
		}

		if err := h.runInTx(r.Context(), func(txCtx context.Context) error {
			if err := h.deleteServerMetaTx(txCtx, acct, id); err != nil {
				return err
			}
			if err := h.servers.Delete(txCtx, id); err != nil {
				return err
			}
			return h.appendAudit(txCtx, acct, "mcp_server.delete", "mcp_server", id, "allow")
		}); err != nil {
			h.logOutcome(r.Context(), acct, botIDFromScope(existing.Scope), "delete_error", "deleteMcpServer")
			httpx.FromError(w, r, err)
			return
		}

		if len(targets) > 0 && h.commands != nil {
			if _, qErr := h.enqueueCommandsToDevices(r.Context(), targets, registry.CmdServerDelete, cmdPayload); qErr != nil {
				cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(r.Context()), acct), 5*time.Second)
				defer cancel()
				_ = h.runInTx(cleanupCtx, func(txCtx context.Context) error {
					if err := h.servers.PutIfVersion(txCtx, existing, 0); err != nil {
						return err
					}
					return h.persistServerMetaTx(txCtx, acct, existing.ID, existingMeta, existingMeta.oauthExpiresAt)
				})
				h.logOutcome(r.Context(), acct, botIDFromScope(existing.Scope), "enqueue_error", "deleteMcpServer")
				httpx.FromError(w, r, qErr)
				return
			}
		}

		h.deleteServerMeta(id)
		h.logOutcome(r.Context(), acct, botIDFromScope(existing.Scope), "ok", "deleteMcpServer")
		w.WriteHeader(http.StatusNoContent)
	})
}

// TestMcpServer handles POST /api/v1/mcp/servers/{serverId}/test.
func (h *Handler) TestMcpServer(w http.ResponseWriter, r *http.Request, serverId string, _ gen.TestMcpServerParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "write", "testMcpServer")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.servers == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
			return
		}

		id := strings.TrimSpace(serverId)
		row, err := h.servers.Get(r.Context(), id)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "testMcpServer")
				return
			}
			h.logOutcome(r.Context(), acct, "", "get_error", "testMcpServer")
			httpx.FromError(w, r, err)
			return
		}
		if row.AccountID != acct {
			h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "testMcpServer")
			return
		}

		bodyBytes, err := readBoundedBody(r, maxJSONBodyBytes)
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))

		var testReq struct {
			DeviceID  string `json:"device_id"`
			BotID     string `json:"bot_id"`
			TimeoutMS *int   `json:"timeout_ms"`
		}
		if len(bytes.TrimSpace(bodyBytes)) > 0 {
			if err := decodeStrictMapOrStruct(bodyBytes, &testReq); err != nil {
				h.logOutcome(r.Context(), acct, "", "invalid_body", "testMcpServer")
				httpx.FromError(w, r, err)
				return
			}
		}
		if testReq.TimeoutMS != nil && (*testReq.TimeoutMS <= 0 || *testReq.TimeoutMS > maxTestTimeoutMS) {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/timeout_ms",
				Message: fmt.Sprintf("timeout_ms must be between 1 and %d", maxTestTimeoutMS),
			})
			return
		}

		reqBotID := strings.TrimSpace(testReq.BotID)
		if reqBotID != "" {
			if !h.validateTargetBot(w, r, acct, principal, reqBotID, "/bot_id", "mcp_server", "write", "testMcpServer") {
				return
			}
		}

		cfg := storeRowToConfig(row)
		meta := h.loadServerMeta(r.Context(), acct, row.ID)
		hydrateConfigFromMeta(&cfg, meta)

		botID := reqBotID
		if botID == "" {
			botID = botIDFromScope(row.Scope)
		}

		// Evaluate CR-009 integration domain policy across ALL candidate domains
		// (explicit cfg.Domain AND cfg.URL host) before probing or forwarding.
		if h.domainPolicies != nil {
			for _, domain := range cfg.CandidateDomains() {
				pol, pErr := h.lookupDomainPolicy(r.Context(), botID, domain)
				if pErr != nil {
					if errors.Is(pErr, ports.ErrNotFound) {
						continue
					}
					h.logOutcome(r.Context(), acct, botID, "policy_lookup_error", "testMcpServer")
					httpx.FromError(w, r, pErr)
					return
				}
				if blocked, reason := isServerBlockedByDomainPolicy(cfg, pol); blocked {
					now := h.clock.Now().UTC()
					rm := pol.RoutingMode
					detail := reason
					zero := int64(0)
					tc := 0
					emptyTools := []gen.McpTool{}
					resp := gen.McpTestResult{
						ServerId:     row.ID,
						Ok:           false,
						Health:       "blocked_by_policy",
						LatencyMs:    &zero,
						ToolCount:    &tc,
						Tools:        &emptyTools,
						RoutingMode:  &rm,
						PolicyReason: &reason,
						Detail:       &detail,
						CheckedAt:    &now,
					}
					h.logOutcome(r.Context(), acct, botID, "blocked_by_policy", "testMcpServer")
					_ = httpx.WriteJSON(w, http.StatusOK, resp)
					return
				}
			}
		}

		// Live operation: bot-hosted servers (or requests targeting an explicit
		// device_id) forward over the live tunnel and return 503 bot_offline when
		// the target bot is disconnected or unreachable (docs/spec/DOMAIN-FLOWS.md F4).
		reqDevice := strings.TrimSpace(testReq.DeviceID)
		isBotHosted := isBotHostedPlacement(cfg.RunsOn)
		if reqDevice != "" || isBotHosted {
			var candidates []string
			if reqDevice != "" {
				if !h.validateTargetDevice(w, r, acct, principal, reqDevice, "mcp_server", "write", "testMcpServer") {
					return
				}
				candidates = []string{reqDevice}
			} else {
				candidates = h.resolveActiveDevicesForAccount(r.Context(), acct, botID)
			}
			if !h.localMode || reqDevice != "" {
				if h.forwarder == nil || len(candidates) == 0 {
					h.logOutcome(r.Context(), acct, botID, "bot_offline", "testMcpServer")
					httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
					return
				}
				var lastErr error
				for _, targetDevice := range candidates {
					// Rewind request body for each candidate device attempt.
					r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
					err := h.forwarder.Forward(w, r, targetDevice)
					if err == nil {
						h.logOutcome(r.Context(), acct, botID, "forwarded", "testMcpServer")
						return
					}
					lastErr = err
					if !errors.Is(err, ports.ErrBotOffline) {
						h.logOutcome(r.Context(), acct, botID, "forward_error", "testMcpServer")
						httpx.FromError(w, r, err)
						return
					}
				}
				_ = lastErr
				h.logOutcome(r.Context(), acct, botID, "bot_offline", "testMcpServer")
				httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeBotOffline, ports.ErrBotOffline)
				return
			}
		}

		started := h.clock.Now().UTC()
		if !row.Enabled {
			lat := h.clock.Now().UTC().Sub(started).Milliseconds()
			tc := 0
			empty := []gen.McpTool{}
			detail := "server is disabled"
			resp := gen.McpTestResult{
				ServerId:  row.ID,
				Ok:        false,
				Health:    string(registry.HealthDisconnected),
				LatencyMs: &lat,
				ToolCount: &tc,
				Tools:     &empty,
				Detail:    &detail,
				CheckedAt: &started,
			}
			h.logOutcome(r.Context(), acct, botID, "disabled", "testMcpServer")
			_ = httpx.WriteJSON(w, http.StatusOK, resp)
			return
		}

		var tools []gen.McpTool
		health := string(registry.HealthUnhealthy)
		okResult := false
		detail := "mcp runtime unavailable"

		hasCustomTransport := h.probeDialers != nil && h.probeDialers[cfg.Transport] != nil
		canProbe := h.probeDialer != nil ||
			hasCustomTransport ||
			cfg.Transport == registry.TransportStreamableHTTP ||
			cfg.Transport == registry.TransportSSE ||
			(h.localMode && cfg.Transport == registry.TransportStdio)
		if canProbe {
			probeCtx := ports.WithAccount(r.Context(), acct)
			var probeTimeout time.Duration
			if testReq.TimeoutMS != nil {
				probeTimeout = time.Duration(*testReq.TimeoutMS) * time.Millisecond
				var cancel context.CancelFunc
				probeCtx, cancel = context.WithTimeout(probeCtx, probeTimeout)
				defer cancel()
			}
			// Preserve validated tenant Env/Headers (translated to ports.SecretRef
			// format, never permitting platform env: or cross-tenant refs) and
			// probe inside a dedicated ephemeral registry.Manager wired with an
			// isolated no-op OTel meter, read-only env/header secrets, and
			// OAuth-aware SSRF-safe HTTP / local stdio dialers so the shared live
			// h.registryMgr and process-global hugo.mcp.server.health gauge are
			// never mutated or clobbered.
			probeCfg, tErr := translateServerConfigRefsForRegistry(acct, cfg, isBotHostedPlacement(cfg.RunsOn))
			if tErr != nil {
				okResult = false
				health = string(registry.HealthUnhealthy)
				detail = "invalid secret reference configuration"
			} else {
				probeCfg.AccountID = acct
				probeCfg.Enabled = true
				if probeTimeout > 0 {
					// Propagates custom timeout_ms to mcpstdio CallTimeout (cfg.Timeout)
					// and mcphttp connect/RPC timeout (otherwise capped at 30s).
					probeCfg.Timeout = probeTimeout
				}
				probeOpts := []registry.ManagerOption{
					registry.WithClock(h.clock),
					registry.WithLogger(h.logger),
					registry.WithMeter(metricnoop.NewMeterProvider().Meter("mcp-probe")),
				}
				var roSecrets ports.Secrets
				if h.secrets != nil {
					roSecrets = readOnlySecrets{inner: h.secrets}
					probeOpts = append(probeOpts, registry.WithSecrets(roSecrets))
				}
				if h.probeDialer != nil {
					probeOpts = append(probeOpts, registry.WithDialer(h.probeDialer))
				} else {
					var baseProbeHTTP *http.Client
					if probeTimeout > 0 {
						baseProbeHTTP = &http.Client{Timeout: probeTimeout}
					}
					probeHTTP := NewSSRFSafeHTTPClient(baseProbeHTTP, h.allowPrivateEndpoints)
					httpOpts := []mcphttp.Option{
						mcphttp.WithHTTPClient(probeHTTP),
						mcphttp.WithSecrets(roSecrets),
						mcphttp.WithLogger(h.logger),
					}
					if probeTimeout > 0 {
						httpOpts = append(httpOpts, mcphttp.WithTimeout(probeTimeout))
					}
					var httpDialer registry.Dialer
					switch {
					case meta.oauthConnected && h.oauthTokens != nil:
						httpDialer = h.oauthTokens.NewDialer(httpOpts...)
					case meta.oauthConnected && roSecrets != nil:
						httpDialer = oauthReadOnlyBearerDialer(roSecrets, h.clock, httpOpts...)
					default:
						httpDialer = mcphttp.NewDialer(httpOpts...)
					}
					probeOpts = append(probeOpts,
						registry.WithTransportDialer(registry.TransportStreamableHTTP, httpDialer),
						registry.WithTransportDialer(registry.TransportSSE, httpDialer),
					)
					if h.localMode {
						effectiveStdioTimeout := resolveStdioProbeTimeout(probeCfg.Timeout, probeTimeout)
						stdioDialer := mcpstdio.NewDialer(buildStdioProbeDialerOptions(h.logger, h.clock, effectiveStdioTimeout)...)
						probeOpts = append(probeOpts, registry.WithTransportDialer(registry.TransportStdio, stdioDialer))
					}
				}
				for tr, d := range h.probeDialers {
					if d != nil {
						probeOpts = append(probeOpts, registry.WithTransportDialer(tr, d))
					}
				}
				probeMgr := registry.NewManager(probeOpts...)
				defer func() {
					cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(probeCtx), acct), 5*time.Second)
					defer cancel()
					_ = probeMgr.CloseAll(cleanupCtx)
				}()
				sess, cErr := probeMgr.Connect(probeCtx, probeCfg)
				if cErr != nil {
					okResult = false
					health = string(registry.HealthUnhealthy)
					detail = "connection failed"
				} else {
					listed, lErr := sess.Tools(probeCtx)
					if lErr != nil {
						okResult = false
						health = string(registry.HealthUnhealthy)
						detail = "tool discovery failed"
					} else {
						okResult = true
						health = string(registry.HealthHealthy)
						detail = "connectivity check passed"
						tools = projectMCPTools(cfg, listed)
					}
				}
			}
		}
		if tools == nil {
			tools = projectStoredTools(cfg)
		}

		lat := h.clock.Now().UTC().Sub(started).Milliseconds()
		if lat < 0 {
			lat = 0
		}
		checkedAt := h.clock.Now().UTC()
		tc := len(tools)
		resp := gen.McpTestResult{
			ServerId:  row.ID,
			Ok:        okResult,
			Health:    health,
			LatencyMs: &lat,
			ToolCount: &tc,
			Tools:     &tools,
			Detail:    &detail,
			CheckedAt: &checkedAt,
		}
		h.logOutcome(r.Context(), acct, botID, "ok", "testMcpServer")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// ListMcpTools handles GET /api/v1/mcp/servers/{serverId}/tools.
func (h *Handler) ListMcpTools(w http.ResponseWriter, r *http.Request, serverId string, _ gen.ListMcpToolsParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "read", "listMcpTools")
	if !ok {
		return
	}
	if h.servers == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
		return
	}

	pageParams, err := httpx.ParsePageParams(r)
	if err != nil {
		h.logOutcome(r.Context(), acct, "", "invalid_page_params", "listMcpTools")
		httpx.FromError(w, r, err)
		return
	}

	row, err := h.servers.Get(r.Context(), strings.TrimSpace(serverId))
	if err != nil {
		if errors.Is(err, ports.ErrNotFound) {
			h.rejectCrossTenant(w, r, principal, "mcp_server", "read", "listMcpTools")
			return
		}
		h.logOutcome(r.Context(), acct, "", "get_error", "listMcpTools")
		httpx.FromError(w, r, err)
		return
	}
	if row.AccountID != acct {
		h.rejectCrossTenant(w, r, principal, "mcp_server", "read", "listMcpTools")
		return
	}

	cfg := storeRowToConfig(row)
	var allTools []gen.McpTool
	if h.registryMgr != nil {
		if sess, ok, sErr := h.registryMgr.Session(r.Context(), row.ID); sErr == nil && ok && sess != nil {
			if listed, lErr := sess.Tools(r.Context()); lErr == nil && len(listed) > 0 {
				allTools = projectMCPTools(cfg, listed)
			}
		}
	}
	if allTools == nil {
		allTools = projectStoredTools(cfg)
	}

	paged, nextCursor, err := paginateByKey(allTools, func(t gen.McpTool) string { return t.Name }, pageParams)
	if err != nil {
		httpx.FromError(w, r, err)
		return
	}

	httpx.WriteNextLink(w, r, nextCursor)
	resp := struct {
		Items      []gen.McpTool `json:"items"`
		NextCursor *string       `json:"next_cursor,omitempty"`
	}{
		Items: paged,
	}
	if nextCursor != "" {
		nc := nextCursor
		resp.NextCursor = &nc
	}
	h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "ok", "listMcpTools")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// PutMcpToolPolicy handles PUT /api/v1/mcp/servers/{serverId}/tools/{tool}/policy.
func (h *Handler) PutMcpToolPolicy(w http.ResponseWriter, r *http.Request, serverId string, tool string, params gen.PutMcpToolPolicyParams) {
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "write", "putMcpToolPolicy")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.servers == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
			return
		}

		toolName := strings.TrimSpace(tool)
		if toolName == "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/tool", Message: "tool name is required"})
			return
		}

		existing, err := h.servers.Get(r.Context(), strings.TrimSpace(serverId))
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "putMcpToolPolicy")
				return
			}
			h.logOutcome(r.Context(), acct, "", "get_error", "putMcpToolPolicy")
			httpx.FromError(w, r, err)
			return
		}
		if existing.AccountID != acct {
			h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "putMcpToolPolicy")
			return
		}

		rawBody, err := decodeJSONObject(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "putMcpToolPolicy")
			httpx.FromError(w, r, err)
			return
		}

		policyStr, ok := stringField(rawBody, "policy")
		if !ok || strings.TrimSpace(policyStr) == "" {
			httpx.FromError(w, r, &httpx.FieldError{Field: "/policy", Message: "policy is required (allow, ask, or block)"})
			return
		}
		pol := registry.ToolPolicy(strings.ToLower(strings.TrimSpace(policyStr)))
		if !pol.Valid() {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/policy",
				Message: fmt.Sprintf("invalid policy %q; expected allow, ask, or block", policyStr),
			})
			return
		}

		deviceID, err := optionalStringField(rawBody, "device_id")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}

		cfg := storeRowToConfig(existing)
		existingMeta := h.loadServerMeta(r.Context(), acct, existing.ID)
		hydrateConfigFromMeta(&cfg, existingMeta)

		var targets []string
		if deviceID != "" {
			if !h.validateTargetDevice(w, r, acct, principal, deviceID, "mcp_server", "write", "putMcpToolPolicy") {
				return
			}
			targets = []string{deviceID}
		} else if isBotHostedPlacement(cfg.RunsOn) {
			targets = h.resolveActiveDevicesForAccount(r.Context(), acct, botIDFromScope(cfg.Scope))
		}

		if cfg.Tools == nil {
			cfg.Tools = make(map[string]registry.ToolPolicy)
		}
		cfg.Tools[toolName] = pol
		expectVersion := existing.Version
		cfg.Version = existing.Version + 1

		row, err := serverConfigToStoreModel(cfg)
		if err != nil {
			httpx.FromError(w, r, mapRegistryValidationError(err))
			return
		}

		var cmdPayload []byte
		if len(targets) > 0 && h.commands != nil {
			bv := expectVersion
			cmdCfg, tErr := translateServerConfigRefsForRegistry(acct, cfg, isBotHostedPlacement(cfg.RunsOn))
			if tErr != nil {
				httpx.FromError(w, r, &httpx.FieldError{Field: "/env", Message: tErr.Error()})
				return
			}
			cmdPayload, err = json.Marshal(registry.UpdateServerCommand{
				IdempotencyKey: idemKeyString(params.IdempotencyKey),
				BaseVersion:    &bv,
				Server:         cmdCfg,
			})
			if err != nil {
				h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "marshal_error", "putMcpToolPolicy")
				httpx.FromError(w, r, err)
				return
			}
		}

		if err := h.runInTx(r.Context(), func(txCtx context.Context) error {
			if err := h.servers.PutIfVersion(txCtx, row, expectVersion); err != nil {
				return err
			}
			if err := h.persistServerMetaTx(txCtx, acct, row.ID, existingMeta, existingMeta.oauthExpiresAt); err != nil {
				return err
			}
			return h.appendAudit(txCtx, acct, "mcp_server.tool_policy.put", "mcp_server", row.ID, "allow")
		}); err != nil {
			h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "put_error", "putMcpToolPolicy")
			httpx.FromError(w, r, err)
			return
		}

		queued := false
		if len(targets) > 0 && h.commands != nil {
			var qErr error
			queued, qErr = h.enqueueCommandsToDevices(r.Context(), targets, registry.CmdServerUpdate, cmdPayload)
			if qErr != nil {
				cleanupCtx, cancel := context.WithTimeout(ports.WithAccount(context.WithoutCancel(r.Context()), acct), 5*time.Second)
				defer cancel()
				_ = h.runInTx(cleanupCtx, func(txCtx context.Context) error {
					if err := h.servers.PutIfVersion(txCtx, existing, row.Version); err != nil {
						return err
					}
					return h.persistServerMetaTx(txCtx, acct, existing.ID, existingMeta, existingMeta.oauthExpiresAt)
				})
				h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "enqueue_error", "putMcpToolPolicy")
				httpx.FromError(w, r, qErr)
				return
			}
		}

		h.recordServerMeta(row.ID, existingMeta)
		h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "ok", "putMcpToolPolicy")
		_ = httpx.WriteJSON(w, http.StatusOK, h.projectServer(r.Context(), row, queued))
	})
}

// StartMcpOAuth handles POST /api/v1/mcp/servers/{serverId}/oauth/start.
func (h *Handler) StartMcpOAuth(w http.ResponseWriter, r *http.Request, serverId string, _ gen.StartMcpOAuthParams) {
	w.Header().Set("Cache-Control", "no-store")
	acct, principal, r, ok := h.authorize(w, r, "mcp_server", "write", "startMcpOAuth")
	if !ok {
		return
	}
	h.withIdempotency(w, r, acct, principal, func(w http.ResponseWriter, r *http.Request) {
		if h.servers == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp server store unavailable"))
			return
		}
		if h.oauthFlows == nil {
			httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp oauth flow manager unavailable"))
			return
		}

		row, err := h.servers.Get(r.Context(), strings.TrimSpace(serverId))
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "startMcpOAuth")
				return
			}
			h.logOutcome(r.Context(), acct, "", "get_error", "startMcpOAuth")
			httpx.FromError(w, r, err)
			return
		}
		if row.AccountID != acct {
			h.rejectCrossTenant(w, r, principal, "mcp_server", "write", "startMcpOAuth")
			return
		}

		cfg := storeRowToConfig(row)
		if cfg.Transport == registry.TransportStdio {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/transport",
				Message: "OAuth 2.1 requires a remote streamable-http or sse MCP server",
			})
			return
		}
		if strings.TrimSpace(cfg.URL) == "" {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/url",
				Message: "server url is required to start OAuth",
			})
			return
		}

		rawBody, err := decodeJSONObjectAllowEmpty(r)
		if err != nil {
			h.logOutcome(r.Context(), acct, "", "invalid_body", "startMcpOAuth")
			httpx.FromError(w, r, err)
			return
		}

		// Plaintext client secrets must never be sent directly over the MCP API.
		if _, hasPlainSecret := rawBody["client_secret"]; hasPlainSecret {
			httpx.FromError(w, r, &httpx.FieldError{
				Field:   "/client_secret",
				Message: "plaintext client_secret is forbidden; supply a tenant-scoped client_secret_ref (vault: or secret:) instead",
			})
			return
		}

		startReq := mcpoauth.StartRequest{
			AccountID:            acct,
			ServerID:             row.ID,
			ServerName:           row.Name,
			ServerURL:            cfg.URL,
			Placement:            cfg.RunsOn,
			CallbackMode:         mcpoauth.CallbackModeCloud,
			SkipLoopbackListener: true,
		}
		if redirectURI, err := optionalStringField(rawBody, "redirect_uri"); err != nil {
			httpx.FromError(w, r, err)
			return
		} else if redirectURI != "" {
			startReq.RedirectURI = redirectURI
		}
		if rmURL, err := optionalStringField(rawBody, "resource_metadata_url"); err != nil {
			httpx.FromError(w, r, err)
			return
		} else if rmURL != "" {
			if uErr := validateURLNoInlineSecrets(rmURL, h.allowPrivateEndpoints); uErr != nil {
				var fe *httpx.FieldError
				if errors.As(uErr, &fe) {
					httpx.FromError(w, r, &httpx.FieldError{Field: "/resource_metadata_url", Message: fe.Message})
					return
				}
				httpx.FromError(w, r, uErr)
				return
			}
			startReq.ResourceMetadataURL = rmURL
		}
		if modeStr, err := optionalStringField(rawBody, "callback_mode"); err != nil {
			httpx.FromError(w, r, err)
			return
		} else if modeStr != "" {
			switch strings.ToLower(modeStr) {
			case "cloud":
				startReq.CallbackMode = mcpoauth.CallbackModeCloud
			case "loopback", "local_loopback":
				startReq.CallbackMode = mcpoauth.CallbackModeLoopback
			default:
				httpx.FromError(w, r, &httpx.FieldError{
					Field:   "/callback_mode",
					Message: fmt.Sprintf("invalid callback_mode %q; expected cloud or local_loopback", modeStr),
				})
				return
			}
		}
		if rawScopes, exists := rawBody["scopes"]; exists && rawScopes != nil {
			scopes, sErr := parseStringSliceField("/scopes", rawScopes)
			if sErr != nil {
				httpx.FromError(w, r, sErr)
				return
			}
			startReq.Scopes = scopes
		}
		clientID, err := optionalStringField(rawBody, "client_id")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		clientSecretRef, err := optionalStringField(rawBody, "client_secret_ref")
		if err != nil {
			httpx.FromError(w, r, err)
			return
		}
		var resolvedClientSecret string
		if clientSecretRef != "" {
			canonicalRef, sErr := validateTenantSecretRef(acct, clientSecretRef, false)
			if sErr != nil {
				httpx.FromError(w, r, &httpx.FieldError{
					Field:   "/client_secret_ref",
					Message: sErr.Error(),
				})
				return
			}
			secretVal, rErr := h.resolveTenantSecret(r.Context(), acct, canonicalRef)
			if rErr != nil {
				if errors.Is(rErr, ports.ErrNotFound) {
					httpx.FromError(w, r, &httpx.FieldError{
						Field:   "/client_secret_ref",
						Message: "tenant secret reference not found",
					})
					return
				}
				if errors.Is(rErr, errSecretsUnavailable) {
					httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("tenant secret store unavailable"))
					return
				}
				httpx.FromError(w, r, rErr)
				return
			}
			resolvedClientSecret = secretVal
		}
		if clientID != "" {
			startReq.ManualClient = &mcpoauth.ManualClient{
				ClientID:     clientID,
				ClientSecret: resolvedClientSecret,
			}
			if pref, ok := boolField(rawBody, "prefer_manual_client"); ok {
				startReq.PreferManualClient = pref
			}
		}

		res, err := h.oauthFlows.StartOAuth(r.Context(), startReq)
		if err != nil {
			h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "oauth_start_failed", "startMcpOAuth")
			h.writeOAuthError(w, r, err)
			return
		}
		h.recordOAuthStateAccount(res.State, acct, res.ExpiresAt)
		sealedState := h.sealOAuthState(acct, res.State, res.ExpiresAt)
		authURL := rewriteAuthURLState(res.AuthorizationURL, sealedState)

		if err := h.appendAudit(r.Context(), acct, "mcp_server.oauth.start", "mcp_server", row.ID, "allow"); err != nil {
			h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "audit_error", "startMcpOAuth")
			httpx.FromError(w, r, err)
			return
		}

		cbMode := gen.McpOAuthStartResponseCallbackModeCloud
		if res.CallbackMode == mcpoauth.CallbackModeLoopback {
			cbMode = gen.McpOAuthStartResponseCallbackModeLocalLoopback
		}
		dyn := res.DynamicClient
		resp := gen.McpOAuthStartResponse{
			ServerId:         res.ServerID,
			AuthorizationUrl: authURL,
			State:            sealedState,
			RedirectUri:      res.RedirectURI,
			CallbackMode:     cbMode,
			DynamicClient:    &dyn,
			ExpiresAt:        res.ExpiresAt.UTC(),
		}
		if res.ClientID != "" {
			cid := res.ClientID
			resp.ClientId = &cid
		}
		if len(res.Scopes) > 0 {
			sc := slices.Clone(res.Scopes)
			resp.Scopes = &sc
		}

		w.Header().Set("Cache-Control", "no-store")
		h.logOutcome(r.Context(), acct, botIDFromScope(row.Scope), "ok", "startMcpOAuth")
		_ = httpx.WriteJSON(w, http.StatusOK, resp)
	})
}

// McpOAuthCallback handles public GET /api/v1/mcp/oauth/callback (security: []).
// It authenticates the callback exclusively via the single-use OAuth state and
// never returns access tokens, refresh tokens, client secrets, or auth codes.
func (h *Handler) McpOAuthCallback(w http.ResponseWriter, r *http.Request, params gen.McpOAuthCallbackParams) {
	w.Header().Set("Cache-Control", "no-store")
	if h.oauthFlows == nil {
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp oauth flow manager unavailable"))
		return
	}

	state := strings.TrimSpace(derefString(params.State))
	if state == "" {
		h.logOutcome(r.Context(), "", "", "missing_state", "mcpOAuthCallback")
		httpx.FromError(w, r, &httpx.FieldError{Field: "/state", Message: "state query parameter is required"})
		return
	}
	errParam := strings.TrimSpace(derefString(params.Error))
	errDesc := strings.TrimSpace(derefString(params.ErrorDescription))
	code := strings.TrimSpace(derefString(params.Code))
	if errParam == "" && code == "" {
		h.logOutcome(r.Context(), "", "", "missing_code", "mcpOAuthCallback")
		httpx.FromError(w, r, &httpx.FieldError{Field: "/code", Message: "code query parameter is required"})
		return
	}

	ctxAcct, _ := ports.AccountFromContext(r.Context())
	ctxAcct = strings.TrimSpace(ctxAcct)

	var (
		stateAcct string
		rawState  = state
	)
	if strings.HasPrefix(state, oauthStatePrefix) {
		acctFromSeal, innerState, ok := h.unsealOAuthState(state)
		if !ok {
			h.logOutcome(r.Context(), "", "", "invalid_sealed_state", "mcpOAuthCallback")
			h.writeOAuthError(w, r, mcpoauth.ErrInvalidState)
			return
		}
		stateAcct = acctFromSeal
		rawState = innerState
	} else if acctFromMem, ok := h.peekOAuthStateAccount(state); ok && acctFromMem != "" {
		stateAcct = acctFromMem
	} else {
		stateAcct = ctxAcct
	}

	if stateAcct == "" || validateSecretAccountID(stateAcct) != nil {
		h.logOutcome(r.Context(), "", "", "missing_state_account", "mcpOAuthCallback")
		h.writeOAuthError(w, r, mcpoauth.ErrInvalidState)
		return
	}
	if ctxAcct != "" && !strings.EqualFold(ctxAcct, stateAcct) {
		h.logOutcome(r.Context(), ctxAcct, "", "state_account_mismatch", "mcpOAuthCallback")
		h.writeOAuthError(w, r, mcpoauth.ErrInvalidState)
		return
	}
	h.deleteOAuthStateAccount(rawState)

	cbCtx := ports.WithAccount(r.Context(), stateAcct)
	res, err := h.oauthFlows.HandleCallback(cbCtx, mcpoauth.CallbackRequest{
		AccountID:        stateAcct,
		State:            rawState,
		Code:             code,
		Error:            errParam,
		ErrorDescription: errDesc,
	})
	if err != nil {
		h.logOutcome(r.Context(), "", "", "oauth_callback_failed", "mcpOAuthCallback")
		h.writeOAuthError(w, r, err)
		return
	}

	updatedMeta := h.loadServerMeta(r.Context(), res.AccountID, res.ServerID)
	updatedMeta.accountID = res.AccountID
	updatedMeta.oauthConnected = true
	var expPtr *time.Time
	if !res.ExpiresAt.IsZero() {
		exp := res.ExpiresAt.UTC()
		expPtr = &exp
		updatedMeta.oauthExpiresAt = &exp
	}
	if err := h.runInTx(ports.WithAccount(r.Context(), res.AccountID), func(txCtx context.Context) error {
		if err := h.persistServerMetaTx(txCtx, res.AccountID, res.ServerID, updatedMeta, expPtr); err != nil {
			return err
		}
		return h.appendAudit(txCtx, res.AccountID, "mcp_server.oauth.callback", "mcp_server", res.ServerID, "allow")
	}); err != nil {
		h.logOutcome(r.Context(), res.AccountID, "", "oauth_persist_error", "mcpOAuthCallback")
		httpx.FromError(w, r, err)
		return
	}
	h.recordServerMeta(res.ServerID, updatedMeta)

	resp := gen.McpOAuthCallbackResult{
		Status:   "connected",
		ServerId: res.ServerID,
	}
	if res.ClientID != "" {
		cid := res.ClientID
		resp.ClientId = &cid
	}
	if strings.TrimSpace(res.Scope) != "" {
		sc := strings.Fields(res.Scope)
		resp.Scopes = &sc
	}
	if expPtr != nil {
		resp.ExpiresAt = expPtr
	}

	w.Header().Set("Cache-Control", "no-store")
	h.logOutcome(r.Context(), res.AccountID, "", "ok", "mcpOAuthCallback")
	_ = httpx.WriteJSON(w, http.StatusOK, resp)
}

// --- Internal helpers ---

func (h *Handler) actorSubject(ctx context.Context, acct string) string {
	if p, ok := authzenforcer.PrincipalFromContext(ctx); ok {
		if strings.TrimSpace(p.Subject) != "" {
			return strings.TrimSpace(p.Subject)
		}
		if strings.TrimSpace(p.UserID) != "" {
			return "user:" + strings.TrimSpace(p.UserID)
		}
	}
	return "account:" + acct
}

func (h *Handler) logOutcome(ctx context.Context, accountID, botID, outcome, operation string) {
	if h.logger == nil {
		return
	}
	h.logger.LogAttrs(ctx, slog.LevelInfo, LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", ""),
		slog.String("outcome", outcome),
		slog.String("operation", operation),
	)
}

func (h *Handler) appendAudit(ctx context.Context, accountID, action, resourceType, resourceID, decision string) error {
	if h.audit == nil || strings.TrimSpace(accountID) == "" {
		return nil
	}
	return h.audit.Record(ports.WithAccount(ctx, accountID), AuditEntry{
		AccountID:    accountID,
		Actor:        h.actorSubject(ctx, accountID),
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Decision:     decision,
		CreatedAt:    h.clock.Now().UTC(),
	})
}

func (h *Handler) writeOAuthError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, mcpoauth.ErrInvalidState), errors.Is(err, mcpoauth.ErrStateExpired):
		httpx.ErrorContext(w, r.Context(), http.StatusUnauthorized, codeInvalidState, errors.New("oauth state is invalid or expired"))
	case errors.Is(err, mcpoauth.ErrAuthorizationDenied):
		httpx.ErrorContext(w, r.Context(), http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("oauth authorization was denied"))
	case errors.Is(err, mcpoauth.ErrSSRFBlocked), errors.Is(err, mcpoauth.ErrRedirectBlocked):
		httpx.FromError(w, r, &httpx.FieldError{Field: "/url", Message: "oauth endpoint blocked by security policy"})
	case errors.Is(err, mcpoauth.ErrManualClientRequired):
		httpx.FromError(w, r, &httpx.FieldError{Field: "/client_id", Message: "authorization server requires manual client_id"})
	case errors.Is(err, mcpoauth.ErrDiscoveryFailed), errors.Is(err, mcpoauth.ErrDynamicRegistrationFailed), errors.Is(err, mcpoauth.ErrTokenExchangeFailed):
		httpx.ErrorContext(w, r.Context(), http.StatusServiceUnavailable, httpx.CodeUpstreamUnavailable, errors.New("upstream oauth server unavailable"))
	case errors.Is(err, ports.ErrInvalidInput):
		httpx.FromError(w, r, &httpx.FieldError{Field: "/oauth", Message: "invalid oauth request"})
	default:
		httpx.FromError(w, r, err)
	}
}

func (h *Handler) recordServerMeta(serverID string, meta serverSecretMeta) {
	h.metaMu.Lock()
	h.metaByID[serverID] = cloneServerSecretMeta(meta)
	h.metaMu.Unlock()
}

func (h *Handler) deleteServerMeta(serverID string) {
	h.metaMu.Lock()
	delete(h.metaByID, serverID)
	h.metaMu.Unlock()
}

func hydrateConfigFromMeta(cfg *registry.ServerConfig, meta serverSecretMeta) {
	if len(meta.envRefs) > 0 && len(cfg.Env) == 0 {
		cfg.Env = cloneStringMap(meta.envRefs)
	}
	if len(meta.headerRefs) > 0 && len(cfg.Headers) == 0 {
		cfg.Headers = cloneStringMap(meta.headerRefs)
	}
	if meta.domainExplicit && meta.domain != "" && cfg.Domain == "" {
		cfg.Domain = meta.domain
	}
	if meta.connectorID != "" && cfg.ConnectorID == "" {
		cfg.ConnectorID = meta.connectorID
	}
}

func serverConfigToStoreModel(cfg registry.ServerConfig) (mcpskills.MCPServer, error) {
	clean := cfg.Clone()
	// Env and Headers hold tenant-scoped vault:/secret: references validated by
	// parseSecretRefMapField and persisted in mcp_gateway_connections; strip
	// them on the copy passed to ToStoreModel() because mcp_servers has no
	// env/headers columns and registry.ServerConfig.Validate only knows
	// local keychain:/gsm:/env: schemes.
	clean.Env = nil
	clean.Headers = nil
	return clean.ToStoreModel()
}

func (h *Handler) projectServer(ctx context.Context, row mcpskills.MCPServer, queued bool) gen.McpServer {
	id := row.ID
	name := row.Name
	transport := row.Transport
	runsOn := row.RunsOn
	scope := row.Scope
	source := row.Source
	enabled := row.Enabled
	sampling := row.Sampling
	version := row.Version

	out := gen.McpServer{
		Id:        &id,
		Name:      &name,
		Transport: &transport,
		RunsOn:    &runsOn,
		Scope:     &scope,
		Source:    &source,
		Enabled:   &enabled,
		Sampling:  &sampling,
		Version:   &version,
	}
	if row.Command != nil && *row.Command != "" {
		cmd := *row.Command
		out.Command = &cmd
	}
	if len(row.Args) > 0 && string(row.Args) != "null" {
		var args []string
		if json.Unmarshal(row.Args, &args) == nil {
			out.Args = args
		}
	}
	if row.URL != nil && *row.URL != "" {
		u := redactURLForDisplay(*row.URL)
		out.Url = &u
	}
	if len(row.Tools) > 0 && string(row.Tools) != "null" {
		var tools map[string]string
		if json.Unmarshal(row.Tools, &tools) == nil {
			out.Tools = tools
		}
	}
	if row.Health != nil && *row.Health != "" {
		health := *row.Health
		out.Health = &health
	} else {
		health := string(registry.HealthUnknown)
		out.Health = &health
	}

	meta := h.loadServerMeta(ctx, row.AccountID, row.ID)
	if len(meta.envKeys) > 0 {
		ek := slices.Clone(meta.envKeys)
		out.EnvKeys = &ek
	}
	if len(meta.headerKeys) > 0 {
		hk := slices.Clone(meta.headerKeys)
		out.HeaderKeys = &hk
	}
	oauthConn := meta.oauthConnected
	if !oauthConn && h.gatewayConnections != nil {
		if page, err := h.gatewayConnections.List(ports.WithAccount(ctx, row.AccountID), ports.ListOpts{
			Limit:  1,
			Filter: map[string]string{"server_id": row.ID},
		}); err == nil && len(page.Items) > 0 && strings.EqualFold(page.Items[0].Status, gatewayMetaStatusConnected) {
			oauthConn = true
		}
	}
	if oauthConn {
		out.OauthConnected = &oauthConn
	}
	if queued {
		q := true
		out.Queued = &q
	}
	return out
}

func projectParseDraft(d paste.Draft) gen.McpParseDraft {
	out := gen.McpParseDraft{
		Name:      d.Config.Name,
		Transport: string(d.Config.Transport),
	}
	warnings := slices.Clone(d.Warnings)
	if d.Config.Command != "" {
		cmd := d.Config.Command
		out.Command = &cmd
	}
	if len(d.Config.Args) > 0 {
		scrubbedArgs, argWarnings := scrubPasteArgs(d.Config.Args)
		out.Args = &scrubbedArgs
		warnings = append(warnings, argWarnings...)
	}
	if d.Config.URL != "" {
		u, stripped := scrubURLForDraft(d.Config.URL)
		out.Url = &u
		if stripped {
			warnings = append(warnings, "URL query parameters and credentials were stripped; pass secrets via tenant-scoped vault: or secret: references")
		}
	}
	if d.Config.RunsOn != "" {
		ro := string(d.Config.RunsOn)
		out.RunsOn = &ro
	}
	if d.Config.Scope != "" {
		sc := d.Config.Scope
		out.Scope = &sc
	}
	if len(d.Config.Env) > 0 {
		keys := sortedMapKeys(d.Config.Env)
		out.EnvKeys = &keys
	}
	if len(d.Config.Headers) > 0 {
		keys := sortedMapKeys(d.Config.Headers)
		out.HeaderKeys = &keys
	}
	if len(d.MissingFields) > 0 {
		missing := make([]string, 0, len(d.MissingFields))
		for _, mf := range d.MissingFields {
			if strings.TrimSpace(mf.Name) != "" {
				missing = append(missing, mf.Name)
			} else if strings.TrimSpace(mf.Target) != "" {
				missing = append(missing, mf.Target)
			}
		}
		if len(missing) > 0 {
			out.MissingFields = &missing
		}
	}
	if len(warnings) > 0 {
		out.Warnings = &warnings
	}
	return out
}

func projectMCPTools(cfg registry.ServerConfig, tools []ports.MCPTool) []gen.McpTool {
	out := make([]gen.McpTool, 0, len(tools))
	for _, t := range tools {
		eff, _ := toolpolicy.EffectivePolicy(cfg, t)
		def := toolpolicy.DefaultPolicy(t)
		defVal := gen.McpToolDefaultPolicy(def)
		item := gen.McpTool{
			Name:          t.Name,
			Policy:        gen.McpToolPolicy(eff),
			DefaultPolicy: &defVal,
		}
		if t.Description != "" {
			desc := t.Description
			item.Description = &desc
		}
		if t.Annotations != nil {
			ro := t.Annotations.ReadOnlyHint
			item.ReadOnly = &ro
			if t.Annotations.DestructiveHint != nil {
				dest := *t.Annotations.DestructiveHint
				item.Destructive = &dest
			}
			if t.Annotations.OpenWorldHint != nil {
				ow := *t.Annotations.OpenWorldHint
				item.OpenWorld = &ow
			}
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func projectStoredTools(cfg registry.ServerConfig) []gen.McpTool {
	if len(cfg.Tools) == 0 {
		return []gen.McpTool{}
	}
	names := make([]string, 0, len(cfg.Tools))
	for name := range cfg.Tools {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]gen.McpTool, 0, len(names))
	for _, name := range names {
		pol := cfg.Tools[name]
		if !pol.Valid() {
			pol = registry.ToolPolicyAsk
		}
		def := gen.McpToolDefaultPolicyAsk
		out = append(out, gen.McpTool{
			Name:          name,
			Policy:        gen.McpToolPolicy(pol),
			DefaultPolicy: &def,
		})
	}
	return out
}

func parseCreateServerInput(acct string, body map[string]any, allowPrivate bool) (registry.ServerConfig, serverSecretMeta, string, error) {
	name, ok := stringField(body, "name")
	if !ok || strings.TrimSpace(name) == "" {
		return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/name", Message: "name is required"}
	}

	transportRaw, ok := stringField(body, "transport")
	if !ok || strings.TrimSpace(transportRaw) == "" {
		return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/transport", Message: "transport is required (stdio, streamable-http, or sse)"}
	}
	transport, err := normalizeTransport(transportRaw)
	if err != nil {
		return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/transport", Message: err.Error()}
	}

	runsOn := registry.RunsOnCloud
	if transport == registry.TransportStdio {
		runsOn = registry.RunsOnHost
	}
	if raw, exists := body["runs_on"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/runs_on", Message: "runs_on must be a string"}
		}
		if strings.TrimSpace(s) != "" {
			runsOn, err = normalizeRunsOn(s)
			if err != nil {
				return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/runs_on", Message: err.Error()}
			}
		}
	}

	scope := registry.ScopeAccount
	if raw, exists := body["scope"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/scope", Message: "scope must be a string"}
		}
		if strings.TrimSpace(s) != "" {
			scope = strings.TrimSpace(s)
		}
	}

	source := registry.SourceUser
	if raw, exists := body["source"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/source", Message: "source must be a string"}
		}
		if strings.TrimSpace(s) != "" {
			source = strings.TrimSpace(s)
		}
	}

	enabled := true
	if raw, exists := body["enabled"]; exists && raw != nil {
		b, ok := raw.(bool)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/enabled", Message: "enabled must be a boolean"}
		}
		enabled = b
	}

	sampling := false
	if raw, exists := body["sampling"]; exists && raw != nil {
		b, ok := raw.(bool)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/sampling", Message: "sampling must be a boolean"}
		}
		sampling = b
	}

	// Always mint a fresh server-side ULID to prevent cross-tenant primary-key probing.
	id := mcpskills.NewULID()

	cfg := registry.ServerConfig{
		ID:        id,
		AccountID: acct,
		Name:      strings.TrimSpace(name),
		Transport: transport,
		RunsOn:    runsOn,
		Scope:     scope,
		Source:    source,
		Enabled:   enabled,
		Sampling:  sampling,
		Health:    registry.HealthUnknown,
		Version:   1,
	}

	if raw, exists := body["command"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/command", Message: "command must be a string"}
		}
		cfg.Command = strings.TrimSpace(s)
	}
	if raw, exists := body["args"]; exists && raw != nil {
		args, aErr := parseStringSliceField("/args", raw)
		if aErr != nil {
			return registry.ServerConfig{}, serverSecretMeta{}, "", aErr
		}
		cfg.Args = args
	}
	if raw, exists := body["url"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/url", Message: "url must be a string"}
		}
		cfg.URL = strings.TrimSpace(s)
	}
	if raw, exists := body["domain"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/domain", Message: "domain must be a string"}
		}
		dom := normalizeDomain(s)
		if dom != "" && !isValidDomain(dom) {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/domain", Message: "domain must be a valid DNS hostname"}
		}
		cfg.Domain = dom
	}
	if raw, exists := body["connector_id"]; exists && raw != nil {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, serverSecretMeta{}, "", &httpx.FieldError{Field: "/connector_id", Message: "connector_id must be a string"}
		}
		cfg.ConnectorID = strings.TrimSpace(s)
	}

	// Secret-ref maps: accept both "env"/"env_refs" and "headers"/"header_refs",
	// enforcing tenant-scoped vault:/secret:/gsm:<acct>/ references (plus local
	// keychain: refs for host/computer bot-hosted servers).
	allowLocalKeychain := isBotHostedPlacement(cfg.RunsOn)
	envMap, err := parseSecretRefMapField(acct, body, "env", "env_refs", false, allowLocalKeychain)
	if err != nil {
		return registry.ServerConfig{}, serverSecretMeta{}, "", err
	}
	cfg.Env = envMap

	hdrMap, err := parseSecretRefMapField(acct, body, "headers", "header_refs", true, allowLocalKeychain)
	if err != nil {
		return registry.ServerConfig{}, serverSecretMeta{}, "", err
	}
	cfg.Headers = hdrMap

	if raw, exists := body["tools"]; exists && raw != nil {
		tools, tErr := parseToolPoliciesField(raw)
		if tErr != nil {
			return registry.ServerConfig{}, serverSecretMeta{}, "", tErr
		}
		cfg.Tools = tools
	}

	deviceID, err := optionalStringField(body, "device_id")
	if err != nil {
		return registry.ServerConfig{}, serverSecretMeta{}, "", err
	}

	if err := validateServerConfigWithPointers(acct, cfg, allowPrivate); err != nil {
		return registry.ServerConfig{}, serverSecretMeta{}, "", err
	}

	meta := serverSecretMeta{
		accountID:      acct,
		envRefs:        cloneStringMap(cfg.Env),
		headerRefs:     cloneStringMap(cfg.Headers),
		envKeys:        sortedMapKeys(cfg.Env),
		headerKeys:     sortedMapKeys(cfg.Headers),
		domain:         cfg.Domain,
		domainExplicit: cfg.Domain != "",
		connectorID:    cfg.ConnectorID,
	}
	return cfg.Normalized(), meta, deviceID, nil
}

func applyUpdateServerInput(acct string, base registry.ServerConfig, meta serverSecretMeta, body map[string]any, allowPrivate bool) (registry.ServerConfig, serverSecretMeta, *int64, string, bool, error) {
	if len(body) == 0 {
		return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/", Message: "at least one field must be provided for update"}
	}

	cfg := base.Clone()
	meta = cloneServerSecretMeta(meta)
	meta.accountID = acct
	var baseVersion *int64
	if raw, exists := body["base_version"]; exists && raw != nil {
		v, err := parseInt64Field("/base_version", raw)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, err
		}
		baseVersion = &v
	} else if raw, exists := body["version"]; exists && raw != nil {
		v, err := parseInt64Field("/version", raw)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, err
		}
		baseVersion = &v
	}

	changedFields := 0
	enabledChanged := false

	if raw, exists := body["name"]; exists {
		s, ok := raw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/name", Message: "name must be a non-empty string"}
		}
		cfg.Name = strings.TrimSpace(s)
		changedFields++
	}
	if raw, exists := body["transport"]; exists {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/transport", Message: "transport must be a string"}
		}
		t, err := normalizeTransport(s)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/transport", Message: err.Error()}
		}
		cfg.Transport = t
		changedFields++
	}
	if raw, exists := body["command"]; exists {
		if raw == nil {
			cfg.Command = ""
		} else {
			s, ok := raw.(string)
			if !ok {
				return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/command", Message: "command must be a string"}
			}
			cfg.Command = strings.TrimSpace(s)
		}
		changedFields++
	}
	if raw, exists := body["args"]; exists {
		if raw == nil {
			cfg.Args = nil
		} else {
			args, err := parseStringSliceField("/args", raw)
			if err != nil {
				return registry.ServerConfig{}, meta, nil, "", false, err
			}
			cfg.Args = args
		}
		changedFields++
	}
	if raw, exists := body["url"]; exists {
		if raw == nil {
			cfg.URL = ""
		} else {
			s, ok := raw.(string)
			if !ok {
				return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/url", Message: "url must be a string"}
			}
			cfg.URL = strings.TrimSpace(s)
		}
		changedFields++
	}
	if raw, exists := body["runs_on"]; exists {
		s, ok := raw.(string)
		if !ok {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/runs_on", Message: "runs_on must be a string"}
		}
		ro, err := normalizeRunsOn(s)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/runs_on", Message: err.Error()}
		}
		cfg.RunsOn = ro
		changedFields++
	}
	if raw, exists := body["scope"]; exists {
		s, ok := raw.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/scope", Message: "scope must be a non-empty string"}
		}
		cfg.Scope = strings.TrimSpace(s)
		changedFields++
	}
	if raw, exists := body["enabled"]; exists {
		b, ok := raw.(bool)
		if !ok {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/enabled", Message: "enabled must be a boolean"}
		}
		cfg.Enabled = b
		enabledChanged = true
		changedFields++
	}
	if raw, exists := body["sampling"]; exists {
		b, ok := raw.(bool)
		if !ok {
			return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/sampling", Message: "sampling must be a boolean"}
		}
		cfg.Sampling = b
		changedFields++
	}
	allowLocalKeychain := isBotHostedPlacement(cfg.RunsOn)
	if _, exists := body["env"]; exists {
		m, err := parseSecretRefMapField(acct, body, "env", "", false, allowLocalKeychain)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, err
		}
		cfg.Env = m
		meta.envRefs = cloneStringMap(m)
		meta.envKeys = sortedMapKeys(m)
		changedFields++
	}
	if _, exists := body["env_refs"]; exists {
		m, err := parseSecretRefMapField(acct, body, "env_refs", "", false, allowLocalKeychain)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, err
		}
		cfg.Env = m
		meta.envRefs = cloneStringMap(m)
		meta.envKeys = sortedMapKeys(m)
		changedFields++
	}
	if _, exists := body["headers"]; exists {
		m, err := parseSecretRefMapField(acct, body, "headers", "", true, allowLocalKeychain)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, err
		}
		cfg.Headers = m
		meta.headerRefs = cloneStringMap(m)
		meta.headerKeys = sortedMapKeys(m)
		changedFields++
	}
	if _, exists := body["header_refs"]; exists {
		m, err := parseSecretRefMapField(acct, body, "header_refs", "", true, allowLocalKeychain)
		if err != nil {
			return registry.ServerConfig{}, meta, nil, "", false, err
		}
		cfg.Headers = m
		meta.headerRefs = cloneStringMap(m)
		meta.headerKeys = sortedMapKeys(m)
		changedFields++
	}
	if raw, exists := body["tools"]; exists {
		if raw == nil {
			cfg.Tools = nil
		} else {
			tools, err := parseToolPoliciesField(raw)
			if err != nil {
				return registry.ServerConfig{}, meta, nil, "", false, err
			}
			cfg.Tools = tools
		}
		changedFields++
	}
	if raw, exists := body["domain"]; exists {
		if raw == nil {
			cfg.Domain = ""
			meta.domain = ""
			meta.domainExplicit = false
		} else {
			s, ok := raw.(string)
			if !ok {
				return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/domain", Message: "domain must be a string"}
			}
			dom := normalizeDomain(s)
			if dom != "" && !isValidDomain(dom) {
				return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/domain", Message: "domain must be a valid DNS hostname"}
			}
			cfg.Domain = dom
			meta.domain = dom
			meta.domainExplicit = dom != ""
		}
		changedFields++
	}
	if raw, exists := body["connector_id"]; exists {
		if raw == nil {
			cfg.ConnectorID = ""
		} else {
			s, ok := raw.(string)
			if !ok {
				return registry.ServerConfig{}, meta, nil, "", false, &httpx.FieldError{Field: "/connector_id", Message: "connector_id must be a string"}
			}
			cfg.ConnectorID = strings.TrimSpace(s)
		}
		changedFields++
	}

	deviceID, err := optionalStringField(body, "device_id")
	if err != nil {
		return registry.ServerConfig{}, meta, nil, "", false, err
	}

	if err := validateServerConfigWithPointers(acct, cfg, allowPrivate); err != nil {
		return registry.ServerConfig{}, meta, nil, "", false, err
	}

	meta.envRefs = cloneStringMap(cfg.Env)
	meta.headerRefs = cloneStringMap(cfg.Headers)
	meta.envKeys = sortedMapKeys(cfg.Env)
	meta.headerKeys = sortedMapKeys(cfg.Headers)
	if meta.domainExplicit {
		meta.domain = cfg.Domain
	} else {
		meta.domain = ""
	}
	meta.connectorID = cfg.ConnectorID
	enabledOnly := enabledChanged && changedFields == 1
	return cfg.Normalized(), meta, baseVersion, deviceID, enabledOnly, nil
}

func validateServerConfigWithPointers(acct string, cfg registry.ServerConfig, allowPrivate bool) error {
	if strings.TrimSpace(cfg.Name) == "" {
		return &httpx.FieldError{Field: "/name", Message: "name is required"}
	}
	if len(cfg.Name) > registry.MaxServerNameLen {
		return &httpx.FieldError{Field: "/name", Message: fmt.Sprintf("name exceeds %d characters", registry.MaxServerNameLen)}
	}
	if !cfg.Transport.Valid() {
		return &httpx.FieldError{Field: "/transport", Message: fmt.Sprintf("unsupported transport %q", cfg.Transport)}
	}
	if !cfg.RunsOn.Valid() {
		return &httpx.FieldError{Field: "/runs_on", Message: fmt.Sprintf("invalid runs_on %q", cfg.RunsOn)}
	}
	switch cfg.Transport {
	case registry.TransportStdio:
		if strings.TrimSpace(cfg.Command) == "" {
			return &httpx.FieldError{Field: "/command", Message: "stdio server requires command"}
		}
		if strings.TrimSpace(cfg.URL) != "" {
			return &httpx.FieldError{Field: "/url", Message: "stdio server must not set url"}
		}
		if cfg.RunsOn != registry.RunsOnHost && cfg.RunsOn != registry.RunsOnComputer {
			return &httpx.FieldError{Field: "/runs_on", Message: "stdio transport runs_on must be host or computer"}
		}
	case registry.TransportStreamableHTTP, registry.TransportSSE:
		if strings.TrimSpace(cfg.Command) != "" {
			return &httpx.FieldError{Field: "/command", Message: "remote http/sse server must not set command"}
		}
		if strings.TrimSpace(cfg.URL) == "" {
			return &httpx.FieldError{Field: "/url", Message: "remote server requires url"}
		}
		if err := validateURLNoInlineSecrets(cfg.URL, allowPrivate); err != nil {
			return err
		}
	}
	// Re-validate every secret ref against the final placement so updating
	// runs_on from host/computer to cloud/gateway cannot retain local keychain
	// refs, then validate the translated config directly through
	// registry.ServerConfig.Validate so env/header key names and ports.SecretRef
	// compatibility are guaranteed before enqueueing bot commands.
	allowLocalKeychain := isBotHostedPlacement(cfg.RunsOn)
	for k, v := range cfg.Env {
		if _, err := validateTenantSecretRef(acct, v, allowLocalKeychain); err != nil {
			return &httpx.FieldError{Field: "/env/" + escapeJSONPointer(k), Message: err.Error()}
		}
	}
	for k, v := range cfg.Headers {
		if _, err := translateHeaderSecretRefForRegistry(acct, v, allowLocalKeychain); err != nil {
			return &httpx.FieldError{Field: "/headers/" + escapeJSONPointer(k), Message: err.Error()}
		}
	}
	translated, err := translateServerConfigRefsForRegistry(acct, cfg.Normalized(), allowLocalKeychain)
	if err != nil {
		return mapRegistryValidationError(err)
	}
	if err := translated.Validate(); err != nil {
		return mapRegistryValidationError(err)
	}
	return nil
}

func mapRegistryValidationError(err error) error {
	if err == nil {
		return nil
	}
	var fe *httpx.FieldError
	if errors.As(err, &fe) {
		return fe
	}
	msg := err.Error()
	lower := strings.ToLower(msg)
	field := "/"
	switch {
	case strings.Contains(lower, "name"):
		field = "/name"
	case strings.Contains(lower, "transport"):
		field = "/transport"
	case strings.Contains(lower, "runs_on"):
		field = "/runs_on"
	case strings.Contains(lower, "scope"):
		field = "/scope"
	case strings.Contains(lower, "source"):
		field = "/source"
	case strings.Contains(lower, "command"):
		field = "/command"
	case strings.Contains(lower, "url"):
		field = "/url"
	case strings.Contains(lower, "env"):
		field = "/env"
	case strings.Contains(lower, "header"):
		field = "/headers"
	case strings.Contains(lower, "tool"):
		field = "/tools"
	}
	return &httpx.FieldError{Field: field, Message: msg}
}

func parseSecretRefMapField(acct string, body map[string]any, primary, secondary string, allowBearerPrefix, allowLocalKeychain bool) (map[string]string, error) {
	key := primary
	raw, exists := body[primary]
	if (!exists || raw == nil) && secondary != "" {
		key = secondary
		raw, exists = body[secondary]
	}
	if !exists || raw == nil {
		return nil, nil
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, &httpx.FieldError{Field: "/" + key, Message: key + " must be a JSON object mapping names to secret references"}
	}
	out := make(map[string]string, len(obj))
	for k, v := range obj {
		ptr := "/" + key + "/" + escapeJSONPointer(k)
		s, ok := v.(string)
		if !ok || strings.TrimSpace(s) == "" {
			return nil, &httpx.FieldError{Field: ptr, Message: "value must be a non-empty tenant-scoped secret reference"}
		}
		trimmed := strings.TrimSpace(s)
		hasBearer := false
		check := trimmed
		if allowBearerPrefix && strings.HasPrefix(strings.ToLower(trimmed), "bearer ") {
			hasBearer = true
			check = strings.TrimSpace(trimmed[len("bearer "):])
		}
		canonical, err := validateTenantSecretRef(acct, check, allowLocalKeychain)
		if err != nil {
			return nil, &httpx.FieldError{Field: ptr, Message: err.Error()}
		}
		if hasBearer {
			out[k] = "Bearer " + canonical
		} else {
			out[k] = canonical
		}
	}
	return out, nil
}

func optionalStringField(body map[string]any, key string) (string, error) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return "", nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", &httpx.FieldError{Field: "/" + key, Message: key + " must be a string"}
	}
	return strings.TrimSpace(s), nil
}

func parseToolPoliciesField(raw any) (map[string]registry.ToolPolicy, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, &httpx.FieldError{Field: "/tools", Message: "tools must be an object mapping tool names to allow, ask, or block"}
	}
	out := make(map[string]registry.ToolPolicy, len(obj))
	for k, v := range obj {
		ptr := "/tools/" + escapeJSONPointer(k)
		if strings.TrimSpace(k) == "" {
			return nil, &httpx.FieldError{Field: "/tools", Message: "tool name must be non-empty"}
		}
		s, ok := v.(string)
		if !ok {
			return nil, &httpx.FieldError{Field: ptr, Message: "tool policy must be a string (allow, ask, or block)"}
		}
		pol := registry.ToolPolicy(strings.ToLower(strings.TrimSpace(s)))
		if !pol.Valid() {
			return nil, &httpx.FieldError{Field: ptr, Message: fmt.Sprintf("invalid tool policy %q; expected allow, ask, or block", s)}
		}
		out[k] = pol
	}
	return out, nil
}

func extractPasteInput(body map[string]any) (string, error) {
	for _, key := range []string{"input", "text", "paste", "raw"} {
		if raw, exists := body[key]; exists && raw != nil {
			s, ok := raw.(string)
			if !ok {
				return "", &httpx.FieldError{Field: "/" + key, Message: key + " must be a string"}
			}
			if strings.TrimSpace(s) == "" {
				return "", &httpx.FieldError{Field: "/" + key, Message: key + " must not be empty"}
			}
			return s, nil
		}
	}
	return "", &httpx.FieldError{Field: "/input", Message: "input is required"}
}

func sanitizePasteError(err error) string {
	switch {
	case errors.Is(err, paste.ErrEmptyInput):
		return "paste input must not be empty"
	case errors.Is(err, paste.ErrInputTooLarge):
		return fmt.Sprintf("paste input exceeds %d bytes", paste.MaxInputBytes)
	case errors.Is(err, paste.ErrUnsafeInput):
		return "paste input contains unsafe shell syntax"
	case errors.Is(err, paste.ErrUnsupportedFormat):
		return "unsupported MCP paste format"
	default:
		return "unable to parse MCP paste input"
	}
}

func normalizeTransport(raw string) (registry.Transport, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "stdio":
		return registry.TransportStdio, nil
	case "streamable-http", "streamable_http", "http":
		return registry.TransportStreamableHTTP, nil
	case "sse":
		return registry.TransportSSE, nil
	default:
		return "", fmt.Errorf("unsupported transport %q; expected stdio, streamable-http, or sse", raw)
	}
}

func normalizeRunsOn(raw string) (registry.Placement, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "host", "bot":
		return registry.RunsOnHost, nil
	case "computer":
		return registry.RunsOnComputer, nil
	case "cloud":
		return registry.RunsOnCloud, nil
	case "gateway":
		return registry.RunsOnGateway, nil
	default:
		return "", fmt.Errorf("invalid runs_on %q; expected host, computer, cloud, or gateway", raw)
	}
}

func storeRowToConfig(row mcpskills.MCPServer) registry.ServerConfig {
	cfg := registry.ServerConfig{
		ID:        row.ID,
		AccountID: row.AccountID,
		Name:      row.Name,
		Transport: registry.Transport(row.Transport),
		RunsOn:    registry.Placement(row.RunsOn),
		Scope:     row.Scope,
		Source:    row.Source,
		Enabled:   row.Enabled,
		Sampling:  row.Sampling,
		Version:   row.Version,
	}
	if row.Command != nil {
		cfg.Command = *row.Command
	}
	if len(row.Args) > 0 && string(row.Args) != "null" {
		_ = json.Unmarshal(row.Args, &cfg.Args)
	}
	if row.URL != nil {
		cfg.URL = *row.URL
	}
	if len(row.Tools) > 0 && string(row.Tools) != "null" {
		_ = json.Unmarshal(row.Tools, &cfg.Tools)
	}
	if row.Health != nil && *row.Health != "" {
		cfg.Health = registry.HealthState(*row.Health)
	}
	return cfg.Normalized()
}

func readBoundedBody(r *http.Request, limit int64) ([]byte, error) {
	if r == nil || r.Body == nil {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusRequestEntityTooLarge),
			Status: http.StatusRequestEntityTooLarge,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body exceeds maximum allowed size",
		}
	}
	return raw, nil
}

func decodeJSONObject(r *http.Request) (map[string]any, error) {
	raw, err := readBoundedBody(r, maxJSONBodyBytes)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "request body must be a JSON object",
		}
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "malformed JSON request body",
		}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "malformed JSON request body",
		}
	}
	if out == nil {
		return nil, &httpx.FieldError{Field: "/", Message: "request body must be a JSON object"}
	}
	return out, nil
}

func decodeJSONObjectAllowEmpty(r *http.Request) (map[string]any, error) {
	raw, err := readBoundedBody(r, maxJSONBodyBytes)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var out map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "malformed JSON request body",
		}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return nil, httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "malformed JSON request body",
		}
	}
	if out == nil {
		return map[string]any{}, nil
	}
	return out, nil
}

func decodeStrictMapOrStruct(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(dst); err != nil {
		var te *json.UnmarshalTypeError
		if errors.As(err, &te) && te.Field != "" {
			return &httpx.FieldError{
				Field:   "/" + strings.ReplaceAll(te.Field, ".", "/"),
				Message: fmt.Sprintf("invalid type for %s", te.Field),
			}
		}
		return httpx.Problem{
			Type:   httpx.DefaultProblemType,
			Title:  http.StatusText(http.StatusBadRequest),
			Status: http.StatusBadRequest,
			Code:   httpx.CodeInvalidRequest,
			Detail: "malformed JSON request body",
		}
	}
	return nil
}

func parseStringSliceField(pointer string, raw any) ([]string, error) {
	arr, ok := raw.([]any)
	if !ok {
		return nil, &httpx.FieldError{Field: pointer, Message: "must be an array of strings"}
	}
	out := make([]string, 0, len(arr))
	for i, item := range arr {
		s, ok := item.(string)
		if !ok {
			return nil, &httpx.FieldError{Field: fmt.Sprintf("%s/%d", pointer, i), Message: "array elements must be strings"}
		}
		out = append(out, s)
	}
	return out, nil
}

func parseInt64Field(pointer string, raw any) (int64, error) {
	switch v := raw.(type) {
	case json.Number:
		n, err := v.Int64()
		if err != nil || n < 0 {
			return 0, &httpx.FieldError{Field: pointer, Message: "must be a non-negative integer"}
		}
		return n, nil
	case float64:
		if v < 0 || v != float64(int64(v)) {
			return 0, &httpx.FieldError{Field: pointer, Message: "must be a non-negative integer"}
		}
		return int64(v), nil
	default:
		return 0, &httpx.FieldError{Field: pointer, Message: "must be an integer"}
	}
}

func stringField(body map[string]any, key string) (string, bool) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return "", false
	}
	s, ok := raw.(string)
	return s, ok
}

func boolField(body map[string]any, key string) (bool, bool) {
	raw, exists := body[key]
	if !exists || raw == nil {
		return false, false
	}
	b, ok := raw.(bool)
	return b, ok
}

func derefString(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

func idemKeyString(p *gen.IdempotencyKey) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

func sortedMapKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func botIDFromScope(scope string) string {
	if strings.HasPrefix(scope, registry.ScopeBotPrefix) {
		return strings.TrimSpace(strings.TrimPrefix(scope, registry.ScopeBotPrefix))
	}
	return ""
}

func redactURLForDisplay(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func escapeJSONPointer(token string) string {
	token = strings.ReplaceAll(token, "~", "~0")
	return strings.ReplaceAll(token, "/", "~1")
}

func isValidULID(s string) bool {
	if len(s) != 26 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		valid := (c >= '0' && c <= '9') ||
			(c >= 'A' && c <= 'H') ||
			(c >= 'J' && c <= 'K') ||
			(c >= 'M' && c <= 'N') ||
			(c >= 'P' && c <= 'T') ||
			(c >= 'V' && c <= 'Z')
		if !valid {
			return false
		}
	}
	return true
}

func paginateByKey[T any](sorted []T, keyOf func(T) string, page httpx.PageParams) ([]T, string, error) {
	start := 0
	if page.Cursor != "" {
		after, err := httpx.DecodeCursor(page.Cursor)
		if err != nil {
			return nil, "", err
		}
		start = len(sorted)
		for i, item := range sorted {
			if keyOf(item) > after {
				start = i
				break
			}
		}
	}
	limit := httpx.NormalizeLimit(page.Limit)
	rem := sorted[start:]
	var next string
	if len(rem) > limit {
		rem = rem[:limit]
		next = httpx.EncodeCursor(keyOf(rem[limit-1]))
	}
	if rem == nil {
		rem = []T{}
	}
	return rem, next, nil
}

type oauthTokenManagerProvider interface {
	TokenManager() *mcpoauth.TokenManager
}

func resolveStdioProbeTimeout(cfgTimeout, reqTimeout time.Duration) time.Duration {
	if reqTimeout > 0 {
		return reqTimeout
	}
	if cfgTimeout > 0 {
		return cfgTimeout
	}
	return 0
}

func buildStdioProbeDialerOptions(logger *slog.Logger, clk ports.Clock, timeout time.Duration) []mcpstdio.DialerOption {
	opts := []mcpstdio.DialerOption{
		mcpstdio.WithLogger(logger),
		mcpstdio.WithClock(clk),
	}
	if timeout > 0 {
		opts = append(opts, mcpstdio.WithInitTimeout(timeout))
	}
	return opts
}

func hasAuthorizationHeaderMap(headers map[string]string) bool {
	for k, v := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "authorization") && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// oauthReadOnlyBearerDialer injects a stored, usable OAuth access token in
// read-only mode when a caller supplied a custom Config.OAuthFlows without a
// paired Config.OAuthTokens, avoiding a second disconnected TokenManager that
// could race on refresh-token rotation.
func oauthReadOnlyBearerDialer(secrets ports.Secrets, clk ports.Clock, httpOpts ...mcphttp.Option) registry.Dialer {
	baseOpts := append([]mcphttp.Option(nil), httpOpts...)
	return func(ctx context.Context, cfg registry.ServerConfig, _ map[string]string, headers map[string]string) (ports.MCPSession, error) {
		merged := cloneStringMap(headers)
		if !hasAuthorizationHeaderMap(merged) && secrets != nil {
			acct := strings.TrimSpace(cfg.AccountID)
			if acct == "" {
				if ctxAcct, ok := ports.AccountFromContext(ctx); ok {
					acct = ctxAcct
				}
			}
			if ref, err := mcpoauth.TokenSecretRef(acct, cfg.ID); err == nil {
				raw, gErr := secrets.Get(ctx, ref)
				if gErr == nil {
					var tok mcpoauth.StoredToken
					now := time.Now().UTC()
					if clk != nil {
						now = clk.Now().UTC()
					}
					if json.Unmarshal([]byte(raw), &tok) == nil && tok.Usable(now, 0) {
						if merged == nil {
							merged = make(map[string]string, 1)
						}
						tokType := strings.TrimSpace(tok.TokenType)
						if tokType == "" || strings.EqualFold(tokType, "bearer") {
							tokType = "Bearer"
						}
						merged["Authorization"] = tokType + " " + tok.AccessToken
					}
				} else if !errors.Is(gErr, ports.ErrNotFound) {
					return nil, gErr
				}
			}
		}
		opts := append(append([]mcphttp.Option(nil), baseOpts...), mcphttp.WithHeaders(merged))
		return mcphttp.Connect(ctx, cfg, opts...)
	}
}
