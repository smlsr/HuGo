// Package registry implements the HUGO MCP server registry, session manager,
// built-in Browser MCP and Top-20 connector catalogs, integration routing
// policy enforcement, and remote command appliers (ticket MCP-REGISTRY).
package registry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Transport identifies the wire transport used to reach an MCP server.
type Transport string

const (
	// TransportStdio launches a local child process communicating over stdio.
	TransportStdio Transport = "stdio"
	// TransportStreamableHTTP connects to an HTTP/SSE streamable MCP endpoint.
	TransportStreamableHTTP Transport = "streamable-http"
	// TransportSSE connects to a legacy Server-Sent Events MCP endpoint.
	TransportSSE Transport = "sse"
)

// Valid reports whether t is a supported MCP transport.
func (t Transport) Valid() bool {
	switch t {
	case TransportStdio, TransportStreamableHTTP, TransportSSE:
		return true
	default:
		return false
	}
}

// Placement identifies where an MCP server executes.
type Placement string

const (
	// RunsOnHost executes on the paired user's local host machine.
	RunsOnHost Placement = "host"
	// RunsOnComputer executes inside the bot's companion computer/sandbox.
	RunsOnComputer Placement = "computer"
	// RunsOnCloud executes inside the HUGO cloud runtime.
	RunsOnCloud Placement = "cloud"
	// RunsOnGateway executes behind the HUGO Cloud MCP Gateway.
	RunsOnGateway Placement = "gateway"
)

// Valid reports whether p is a supported MCP server placement.
func (p Placement) Valid() bool {
	switch p {
	case RunsOnHost, RunsOnComputer, RunsOnCloud, RunsOnGateway:
		return true
	default:
		return false
	}
}

// ToolPolicy controls the default authorization stance for an MCP tool.
type ToolPolicy string

const (
	// ToolPolicyAllow permits the tool without interactive human approval.
	ToolPolicyAllow ToolPolicy = "allow"
	// ToolPolicyAsk requires an approval prompt before dispatching the tool.
	ToolPolicyAsk ToolPolicy = "ask"
	// ToolPolicyBlock denies the tool and hides it from bot registration.
	ToolPolicyBlock ToolPolicy = "block"
)

// Valid reports whether p is a supported per-tool policy value.
func (p ToolPolicy) Valid() bool {
	switch p {
	case ToolPolicyAllow, ToolPolicyAsk, ToolPolicyBlock:
		return true
	default:
		return false
	}
}

// HealthState captures the runtime health of an MCP server session.
type HealthState string

const (
	HealthUnknown      HealthState = "unknown"
	HealthHealthy      HealthState = "healthy"
	HealthDegraded     HealthState = "degraded"
	HealthUnhealthy    HealthState = "unhealthy"
	HealthDisconnected HealthState = "disconnected"
	HealthAuthRequired HealthState = "auth_required"
)

// Valid reports whether h is a recognized health state.
func (h HealthState) Valid() bool {
	switch h {
	case HealthUnknown, HealthHealthy, HealthDegraded, HealthUnhealthy, HealthDisconnected, HealthAuthRequired:
		return true
	default:
		return false
	}
}

const (
	// ScopeAccount makes a server eligible across bots in the same account
	// (subject to per-bot grant visibility).
	ScopeAccount = "account"
	// ScopeBotPrefix restricts a server exclusively to a single bot ("bot:<id>").
	ScopeBotPrefix = "bot:"

	// SourceUser denotes a server configured directly by an account operator.
	SourceUser = "user"
	// SourcePluginPrefix denotes a server provided by an installed plugin.
	SourcePluginPrefix = "plugin:"
	// SourceBuiltinPrefix denotes a server materialized from a built-in preset.
	SourceBuiltinPrefix = "builtin:"
	// SourceCatalogPrefix denotes a server materialized from the Top-20 connector catalog.
	SourceCatalogPrefix = "catalog:"

	// NamespaceSeparator separates server name and remote tool name in qualified
	// tool identifiers ("<server>__<tool>").
	NamespaceSeparator = "__"

	// MaxServerNameLen caps server names so qualified tool names stay compact.
	MaxServerNameLen = 64

	// DefaultCallTimeout is applied to MCP tool calls when ServerConfig.Timeout is zero.
	DefaultCallTimeout = 30 * time.Second

	// DefaultUnhealthyThreshold is the number of consecutive health-check failures
	// required before marking a server unhealthy (docs/spec/DESIGN.md §12).
	DefaultUnhealthyThreshold = 3

	// LogEvent is the canonical structured log event name for MCP-REGISTRY.
	LogEvent = "mcp.mcp_registry"
)

var (
	// ErrServerNotFound reports that no MCP server exists for the requested ID in the caller's account.
	ErrServerNotFound = fmt.Errorf("mcp registry: server not found: %w", ports.ErrNotFound)
	// ErrServerConflict reports an ID, name, or optimistic version conflict.
	ErrServerConflict = fmt.Errorf("mcp registry: server conflict: %w", ports.ErrConflict)
	// ErrServerDisabled reports an attempt to connect a disabled MCP server.
	ErrServerDisabled = errors.New("mcp registry: server is disabled")
	// ErrTransportUnsupported reports an unrecognized or unregistered transport.
	ErrTransportUnsupported = fmt.Errorf("mcp registry: unsupported transport: %w", ports.ErrInvalidInput)
	// ErrSessionNotConnected reports an operation that requires an active MCP session.
	ErrSessionNotConnected = errors.New("mcp registry: session not connected")
	// ErrToolNamespaceCollision reports two servers attempting to register the same qualified tool name.
	ErrToolNamespaceCollision = fmt.Errorf("mcp registry: tool namespace collision: %w", ports.ErrConflict)
	// ErrIntegrationDenied reports that domain or connector policy blocked a digital MCP session.
	ErrIntegrationDenied = errors.New("mcp registry: integration policy denied digital mcp session")
)

// PolicyDeniedError is returned when the IntegrationRouter hard-blocks a digital
// MCP session (for example, a domain configured with force_browser or a denied
// connector) and directs callers to the Browser MCP fallback route.
type PolicyDeniedError struct {
	Reason        string `json:"reason"`
	Domain        string `json:"domain,omitempty"`
	ConnectorID   string `json:"connector_id,omitempty"`
	FallbackRoute string `json:"fallback_route,omitempty"`
	Message       string `json:"message"`
}

// Error implements the error interface.
func (e *PolicyDeniedError) Error() string {
	if e == nil {
		return ErrIntegrationDenied.Error()
	}
	fallback := e.FallbackRoute
	if fallback == "" {
		fallback = "none"
	}
	if e.Message != "" {
		return fmt.Sprintf("mcp registry: %s (reason=%s, fallback=%s)", e.Message, e.Reason, fallback)
	}
	return fmt.Sprintf("mcp registry: digital mcp denied (reason=%s, domain=%s, connector=%s, fallback=%s)",
		e.Reason, e.Domain, e.ConnectorID, fallback)
}

// Unwrap allows errors.Is(err, ErrIntegrationDenied).
func (e *PolicyDeniedError) Unwrap() error { return ErrIntegrationDenied }

var (
	serverNameRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	placeholderRe    = regexp.MustCompile(`\$\{[^}]+\}`)
	headerKeyInvalid = regexp.MustCompile(`[\r\n\t :]`)
)

// ServerConfig defines the declarative configuration for one registered MCP
// server. Secret values are never stored directly in ServerConfig; Env and
// sensitive Headers carry ports.SecretRef URIs ("keychain:", "gsm:", "env:")
// resolved at dial time via ports.Secrets.
type ServerConfig struct {
	ID          string                `json:"id"`
	AccountID   string                `json:"account_id,omitempty"`
	Name        string                `json:"name"`
	Transport   Transport             `json:"transport"`
	Command     string                `json:"command,omitempty"`
	Args        []string              `json:"args,omitempty"`
	Env         map[string]string     `json:"env,omitempty"`
	URL         string                `json:"url,omitempty"`
	Headers     map[string]string     `json:"headers,omitempty"`
	RunsOn      Placement             `json:"runs_on"`
	Scope       string                `json:"scope"`
	Source      string                `json:"source"`
	Enabled     bool                  `json:"enabled"`
	Sampling    bool                  `json:"sampling"`
	Tools       map[string]ToolPolicy `json:"tools,omitempty"`
	Health      HealthState           `json:"health,omitempty"`
	Version     int64                 `json:"version"`
	Timeout     time.Duration         `json:"timeout,omitempty"`
	Domain      string                `json:"domain,omitempty"`
	ConnectorID string                `json:"connector_id,omitempty"`
}

// Clone returns a deep copy of c so callers cannot mutate shared registry state.
func (c ServerConfig) Clone() ServerConfig {
	cp := c
	if len(c.Args) > 0 {
		cp.Args = slices.Clone(c.Args)
	} else {
		cp.Args = nil
	}
	if len(c.Env) > 0 {
		cp.Env = make(map[string]string, len(c.Env))
		for k, v := range c.Env {
			cp.Env[k] = v
		}
	} else {
		cp.Env = nil
	}
	if len(c.Headers) > 0 {
		cp.Headers = make(map[string]string, len(c.Headers))
		for k, v := range c.Headers {
			cp.Headers[k] = v
		}
	} else {
		cp.Headers = nil
	}
	if len(c.Tools) > 0 {
		cp.Tools = make(map[string]ToolPolicy, len(c.Tools))
		for k, v := range c.Tools {
			cp.Tools[k] = v
		}
	} else {
		cp.Tools = nil
	}
	return cp
}

// Normalized returns a cloned copy of c with whitespace trimmed and default
// metadata fields populated.
func (c ServerConfig) Normalized() ServerConfig {
	cp := c.Clone()
	cp.ID = strings.TrimSpace(cp.ID)
	cp.AccountID = strings.TrimSpace(cp.AccountID)
	cp.Name = strings.TrimSpace(cp.Name)
	cp.Command = strings.TrimSpace(cp.Command)
	cp.URL = strings.TrimSpace(cp.URL)
	cp.Scope = strings.TrimSpace(cp.Scope)
	cp.Source = strings.TrimSpace(cp.Source)
	cp.Domain = normalizeDomain(cp.Domain)
	cp.ConnectorID = strings.ToLower(strings.TrimSpace(cp.ConnectorID))
	if cp.Source == "" {
		cp.Source = SourceUser
	}
	if cp.Health == "" {
		cp.Health = HealthUnknown
	}
	if cp.Version == 0 {
		cp.Version = 1
	}
	if cp.Timeout == 0 {
		cp.Timeout = DefaultCallTimeout
	}
	return cp
}

// ScopeBotID returns the target bot ID when c is scoped exclusively to one bot
// ("bot:<id>").
func (c ServerConfig) ScopeBotID() (string, bool) {
	if !strings.HasPrefix(c.Scope, ScopeBotPrefix) {
		return "", false
	}
	botID := strings.TrimSpace(strings.TrimPrefix(c.Scope, ScopeBotPrefix))
	if botID == "" {
		return "", false
	}
	return botID, true
}

// IsAccountWide reports whether c has account-level scope.
func (c ServerConfig) IsAccountWide() bool {
	return c.Scope == ScopeAccount
}

// EffectiveDomain returns the normalized target domain from Domain or URL.
func (c ServerConfig) EffectiveDomain() string {
	if d := normalizeDomain(c.Domain); d != "" {
		return d
	}
	return c.URLDomain()
}

// URLDomain returns the normalized hostname extracted from c.URL, or empty
// when URL is unset or unparseable.
func (c ServerConfig) URLDomain() string {
	if strings.TrimSpace(c.URL) == "" {
		return ""
	}
	u, err := url.Parse(strings.TrimSpace(c.URL))
	if err != nil {
		return ""
	}
	return normalizeDomain(u.Hostname())
}

// CandidateDomains returns all distinct normalized target domains associated
// with c (both explicit Domain, if set, and the parsed URL hostname, if set)
// so integration routing policies cannot be bypassed by spoofing Domain.
func (c ServerConfig) CandidateDomains() []string {
	var out []string
	if d := normalizeDomain(c.Domain); d != "" {
		out = append(out, d)
	}
	if u := c.URLDomain(); u != "" && !slices.Contains(out, u) {
		out = append(out, u)
	}
	return out
}

// Validate verifies all structural, transport, placement, scope, policy, and
// secret-reference invariants on c.
func (c ServerConfig) Validate() error {
	id := strings.TrimSpace(c.ID)
	if id == "" || id != c.ID || strings.ContainsAny(id, " \t\r\n") {
		return fmt.Errorf("%w: server id must be non-empty without whitespace", ports.ErrInvalidInput)
	}
	if err := validateServerName(c.Name); err != nil {
		return err
	}
	if !c.Transport.Valid() {
		return fmt.Errorf("%w: %q", ErrTransportUnsupported, c.Transport)
	}
	if !c.RunsOn.Valid() {
		return fmt.Errorf("%w: invalid runs_on %q", ports.ErrInvalidInput, c.RunsOn)
	}
	if err := validateScope(c.Scope); err != nil {
		return err
	}
	if err := validateSource(c.Source); err != nil {
		return err
	}
	if c.Version < 0 {
		return fmt.Errorf("%w: version must be non-negative", ports.ErrInvalidInput)
	}
	if c.Timeout < 0 {
		return fmt.Errorf("%w: timeout must be non-negative", ports.ErrInvalidInput)
	}
	if c.Health != "" && !c.Health.Valid() {
		return fmt.Errorf("%w: invalid health state %q", ports.ErrInvalidInput, c.Health)
	}

	switch c.Transport {
	case TransportStdio:
		if strings.TrimSpace(c.Command) == "" {
			return fmt.Errorf("%w: stdio server requires command", ports.ErrInvalidInput)
		}
		if strings.TrimSpace(c.URL) != "" {
			return fmt.Errorf("%w: stdio server must not set url", ports.ErrInvalidInput)
		}
		if c.RunsOn != RunsOnHost && c.RunsOn != RunsOnComputer {
			return fmt.Errorf("%w: stdio transport runs_on must be host or computer, got %q", ports.ErrInvalidInput, c.RunsOn)
		}
	case TransportStreamableHTTP, TransportSSE:
		if strings.TrimSpace(c.Command) != "" {
			return fmt.Errorf("%w: %s server must not set command", ports.ErrInvalidInput, c.Transport)
		}
		if err := validateEndpointURL(c.URL); err != nil {
			return err
		}
	}

	for k, v := range c.Env {
		if err := validateEnvKey(k); err != nil {
			return err
		}
		if placeholderRe.MatchString(v) {
			return fmt.Errorf("%w: env %q must use a secret ref (keychain:/gsm:/env:), not placeholder syntax", ports.ErrInvalidInput, k)
		}
		if _, err := ports.ParseSecretRef(v); err != nil {
			return fmt.Errorf("%w: env %q requires valid secret ref: %v", ports.ErrInvalidInput, k, err)
		}
	}

	for k, v := range c.Headers {
		if err := validateHeaderEntry(k, v); err != nil {
			return err
		}
	}

	for toolName, pol := range c.Tools {
		if strings.TrimSpace(toolName) == "" {
			return fmt.Errorf("%w: tool policy key must be non-empty", ports.ErrInvalidInput)
		}
		if !pol.Valid() {
			return fmt.Errorf("%w: invalid tool policy %q for %q", ports.ErrInvalidInput, pol, toolName)
		}
	}
	return nil
}

// SecretRefs returns a sorted, deduplicated list of every ports.SecretRef URI
// referenced by Env and Headers.
func (c ServerConfig) SecretRefs() []string {
	seen := make(map[string]struct{})
	for _, ref := range c.Env {
		if _, err := ports.ParseSecretRef(ref); err == nil {
			seen[ref] = struct{}{}
		}
	}
	for _, raw := range c.Headers {
		if _, ref, ok := extractHeaderSecretRef(raw); ok {
			seen[ref] = struct{}{}
		}
	}
	if len(seen) == 0 {
		return nil
	}
	out := make([]string, 0, len(seen))
	for ref := range seen {
		out = append(out, ref)
	}
	sort.Strings(out)
	return out
}

// ResolveSecrets resolves every Env and Header secret reference via store
// without mutating c and without embedding any secret value in error messages.
func (c ServerConfig) ResolveSecrets(ctx context.Context, store ports.Secrets) (map[string]string, map[string]string, error) {
	refs := c.SecretRefs()
	if len(refs) > 0 && store == nil {
		return nil, nil, fmt.Errorf("%w: secrets store is required to resolve %d secret ref(s)", ports.ErrInvalidInput, len(refs))
	}

	resolvedEnv := make(map[string]string, len(c.Env))
	for k, ref := range c.Env {
		val, err := store.Get(ctx, ref)
		if err != nil {
			return nil, nil, fmt.Errorf("mcp registry: resolve env %q: %w", k, sanitizeSecretErr(err))
		}
		resolvedEnv[k] = val
	}

	resolvedHeaders := make(map[string]string, len(c.Headers))
	for k, raw := range c.Headers {
		prefix, ref, hasRef := extractHeaderSecretRef(raw)
		if !hasRef {
			resolvedHeaders[k] = raw
			continue
		}
		val, err := store.Get(ctx, ref)
		if err != nil {
			return nil, nil, fmt.Errorf("mcp registry: resolve header %q: %w", k, sanitizeSecretErr(err))
		}
		resolvedHeaders[k] = prefix + val
	}
	return resolvedEnv, resolvedHeaders, nil
}

// NeedsRestart reports whether transitioning a live session from c to next
// requires closing the old session and establishing a new one.
func (c ServerConfig) NeedsRestart(next ServerConfig) bool {
	if c.Name != next.Name ||
		c.Transport != next.Transport ||
		c.Command != next.Command ||
		c.URL != next.URL ||
		c.RunsOn != next.RunsOn ||
		c.Sampling != next.Sampling ||
		c.Timeout != next.Timeout ||
		normalizeDomain(c.Domain) != normalizeDomain(next.Domain) ||
		strings.ToLower(strings.TrimSpace(c.ConnectorID)) != strings.ToLower(strings.TrimSpace(next.ConnectorID)) {
		return true
	}
	if !slices.Equal(c.Args, next.Args) {
		return true
	}
	if !equalStringMaps(c.Env, next.Env) {
		return true
	}
	if !equalStringMaps(c.Headers, next.Headers) {
		return true
	}
	return false
}

// LogValue implements slog.LogValuer so ServerConfig can be passed safely to
// slog without ever emitting secret values, raw env/header maps, or URL
// query/userinfo parameters.
func (c ServerConfig) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", c.ID),
		slog.String("account_id", c.AccountID),
		slog.String("name", c.Name),
		slog.String("transport", string(c.Transport)),
		slog.String("runs_on", string(c.RunsOn)),
		slog.String("scope", c.Scope),
		slog.String("source", c.Source),
		slog.Bool("enabled", c.Enabled),
		slog.Bool("sampling", c.Sampling),
		slog.String("health", string(c.Health)),
		slog.Int64("version", c.Version),
		slog.Int("env_ref_count", len(c.Env)),
		slog.Int("header_count", len(c.Headers)),
		slog.String("url", redactURL(c.URL)),
		slog.String("domain", c.EffectiveDomain()),
		slog.String("connector_id", c.ConnectorID),
	)
}

// ToStoreModel converts c to a DB-MCP-SKILLS mcpskills.MCPServer row.
// Secret values are never serialized; only declarative server metadata is stored.
func (c ServerConfig) ToStoreModel() (mcpskills.MCPServer, error) {
	norm := c.Normalized()
	if err := norm.Validate(); err != nil {
		return mcpskills.MCPServer{}, err
	}
	row := mcpskills.MCPServer{
		ID:        norm.ID,
		AccountID: norm.AccountID,
		Name:      norm.Name,
		Transport: string(norm.Transport),
		RunsOn:    string(norm.RunsOn),
		Scope:     norm.Scope,
		Source:    norm.Source,
		Enabled:   norm.Enabled,
		Sampling:  norm.Sampling,
		Version:   norm.Version,
	}
	if norm.Command != "" {
		cmd := norm.Command
		row.Command = &cmd
	}
	if len(norm.Args) > 0 {
		raw, err := json.Marshal(norm.Args)
		if err != nil {
			return mcpskills.MCPServer{}, fmt.Errorf("mcp registry: marshal args: %w", err)
		}
		row.Args = mcpskills.NullableJSONRaw(raw)
	}
	if norm.URL != "" {
		u := norm.URL
		row.URL = &u
	}
	if len(norm.Tools) > 0 {
		raw, err := json.Marshal(norm.Tools)
		if err != nil {
			return mcpskills.MCPServer{}, fmt.Errorf("mcp registry: marshal tools: %w", err)
		}
		row.Tools = mcpskills.NullableJSONRaw(raw)
	}
	if norm.Health != "" {
		h := string(norm.Health)
		row.Health = &h
	}
	return row, nil
}

// FromStoreModel converts a DB-MCP-SKILLS mcpskills.MCPServer row back into a
// validated ServerConfig.
func FromStoreModel(row mcpskills.MCPServer) (ServerConfig, error) {
	cfg := ServerConfig{
		ID:        row.ID,
		AccountID: row.AccountID,
		Name:      row.Name,
		Transport: Transport(row.Transport),
		RunsOn:    Placement(row.RunsOn),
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
		if err := json.Unmarshal(row.Args, &cfg.Args); err != nil {
			return ServerConfig{}, fmt.Errorf("%w: invalid args json: %v", ports.ErrInvalidInput, err)
		}
	}
	if row.URL != nil {
		cfg.URL = *row.URL
	}
	if len(row.Tools) > 0 && string(row.Tools) != "null" {
		if err := json.Unmarshal(row.Tools, &cfg.Tools); err != nil {
			return ServerConfig{}, fmt.Errorf("%w: invalid tools json: %v", ports.ErrInvalidInput, err)
		}
	}
	if row.Health != nil && *row.Health != "" {
		cfg.Health = HealthState(*row.Health)
	}
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return ServerConfig{}, err
	}
	return cfg, nil
}

// NamespacedToolName joins serverName and toolName using NamespaceSeparator
// ("<serverName>__<toolName>").
func NamespacedToolName(serverName, toolName string) (string, error) {
	if err := validateServerName(serverName); err != nil {
		return "", err
	}
	toolName = strings.TrimSpace(toolName)
	if toolName == "" {
		return "", fmt.Errorf("%w: tool name must be non-empty", ports.ErrInvalidInput)
	}
	return serverName + NamespaceSeparator + toolName, nil
}

// SplitNamespacedToolName parses "<serverName>__<toolName>" back into its
// components.
func SplitNamespacedToolName(qualified string) (serverName, toolName string, ok bool) {
	idx := strings.Index(qualified, NamespaceSeparator)
	if idx <= 0 || idx+len(NamespaceSeparator) >= len(qualified) {
		return "", "", false
	}
	return qualified[:idx], qualified[idx+len(NamespaceSeparator):], true
}

func validateServerName(name string) error {
	if name == "" || name != strings.TrimSpace(name) {
		return fmt.Errorf("%w: server name must be non-empty without surrounding whitespace", ports.ErrInvalidInput)
	}
	if len(name) > MaxServerNameLen {
		return fmt.Errorf("%w: server name exceeds %d characters", ports.ErrInvalidInput, MaxServerNameLen)
	}
	if strings.Contains(name, NamespaceSeparator) {
		return fmt.Errorf("%w: server name %q must not contain %q", ports.ErrInvalidInput, name, NamespaceSeparator)
	}
	if !serverNameRe.MatchString(name) {
		return fmt.Errorf("%w: server name %q must match [A-Za-z0-9][A-Za-z0-9._-]*", ports.ErrInvalidInput, name)
	}
	return nil
}

func validateScope(scope string) error {
	if scope == ScopeAccount {
		return nil
	}
	if strings.HasPrefix(scope, ScopeBotPrefix) {
		botID := strings.TrimPrefix(scope, ScopeBotPrefix)
		if strings.TrimSpace(botID) == "" || botID != strings.TrimSpace(botID) || strings.ContainsAny(botID, " \t\r\n") {
			return fmt.Errorf("%w: invalid bot scope %q", ports.ErrInvalidInput, scope)
		}
		return nil
	}
	return fmt.Errorf("%w: scope must be %q or %q<bot_id>, got %q", ports.ErrInvalidInput, ScopeAccount, ScopeBotPrefix, scope)
}

func validateSource(source string) error {
	if source == "" || source == SourceUser {
		return nil
	}
	switch {
	case strings.HasPrefix(source, SourcePluginPrefix):
		rest := strings.TrimPrefix(source, SourcePluginPrefix)
		name, ver, ok := strings.Cut(rest, "@")
		if !ok || strings.TrimSpace(name) == "" || strings.TrimSpace(ver) == "" {
			return fmt.Errorf("%w: plugin source must be plugin:<name>@<version>", ports.ErrInvalidInput)
		}
		return nil
	case strings.HasPrefix(source, SourceBuiltinPrefix):
		if strings.TrimSpace(strings.TrimPrefix(source, SourceBuiltinPrefix)) == "" {
			return fmt.Errorf("%w: builtin source requires preset id", ports.ErrInvalidInput)
		}
		return nil
	case strings.HasPrefix(source, SourceCatalogPrefix):
		if strings.TrimSpace(strings.TrimPrefix(source, SourceCatalogPrefix)) == "" {
			return fmt.Errorf("%w: catalog source requires connector id", ports.ErrInvalidInput)
		}
		return nil
	default:
		return fmt.Errorf("%w: unsupported source %q", ports.ErrInvalidInput, source)
	}
}

func validateEndpointURL(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fmt.Errorf("%w: remote MCP server requires url", ports.ErrInvalidInput)
	}
	if placeholderRe.MatchString(trimmed) {
		return fmt.Errorf("%w: url must not contain placeholder syntax", ports.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: invalid url", ports.ErrInvalidInput)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("%w: url scheme must be http or https, got %q", ports.ErrInvalidInput, u.Scheme)
	}
	if u.Host == "" {
		return fmt.Errorf("%w: url must include host", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return fmt.Errorf("%w: url must not embed credentials; use secret refs in headers", ports.ErrInvalidInput)
	}
	return nil
}

func validateEnvKey(key string) error {
	if strings.TrimSpace(key) == "" || key != strings.TrimSpace(key) || strings.ContainsAny(key, "= \t\r\n") {
		return fmt.Errorf("%w: invalid env key %q", ports.ErrInvalidInput, key)
	}
	return nil
}

func validateHeaderEntry(key, value string) error {
	if strings.TrimSpace(key) == "" || headerKeyInvalid.MatchString(key) {
		return fmt.Errorf("%w: invalid header name %q", ports.ErrInvalidInput, key)
	}
	if strings.ContainsAny(value, "\r\n") {
		return fmt.Errorf("%w: header %q must not contain CR/LF", ports.ErrInvalidInput, key)
	}
	if placeholderRe.MatchString(value) {
		return fmt.Errorf("%w: header %q must use a secret ref (keychain:/gsm:/env:), not placeholder syntax", ports.ErrInvalidInput, key)
	}
	if isSensitiveHeader(key) {
		if _, _, ok := extractHeaderSecretRef(value); !ok {
			return fmt.Errorf("%w: sensitive header %q must reference a secret (keychain:/gsm:/env:)", ports.ErrInvalidInput, key)
		}
	}
	return nil
}

func isSensitiveHeader(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "authorization", "proxy-authorization", "cookie", "set-cookie", "x-api-key", "x-auth-token", "x-hugo-token":
		return true
	}
	return strings.HasSuffix(lower, "-key") ||
		strings.HasSuffix(lower, "-token") ||
		strings.HasSuffix(lower, "-secret") ||
		strings.HasSuffix(lower, "-password")
}

// extractHeaderSecretRef parses either a bare ports.SecretRef ("keychain:foo")
// or an auth-scheme prefixed ref ("Bearer keychain:foo", "Token gsm:bar").
func extractHeaderSecretRef(raw string) (prefix, ref string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if _, err := ports.ParseSecretRef(trimmed); err == nil {
		return "", trimmed, true
	}
	if sp := strings.IndexByte(trimmed, ' '); sp > 0 && sp < len(trimmed)-1 {
		scheme := trimmed[:sp]
		rest := strings.TrimSpace(trimmed[sp+1:])
		if _, err := ports.ParseSecretRef(rest); err == nil {
			return scheme + " ", rest, true
		}
	}
	return "", "", false
}

func sanitizeSecretErr(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ports.ErrNotFound):
		return ports.ErrNotFound
	case errors.Is(err, ports.ErrInvalidSecretRef):
		return ports.ErrInvalidSecretRef
	case errors.Is(err, ports.ErrMissingAccount):
		return ports.ErrMissingAccount
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return errors.New("secret lookup failed")
	}
}

func redactURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "[invalid-url]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func normalizeDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimPrefix(d, "https://")
	d = strings.TrimPrefix(d, "http://")
	if idx := strings.IndexByte(d, '/'); idx >= 0 {
		d = d[:idx]
	}
	if idx := strings.IndexByte(d, ':'); idx >= 0 {
		d = d[:idx]
	}
	return strings.TrimSuffix(d, ".")
}

func equalStringMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if bv, ok := b[k]; !ok || bv != v {
			return false
		}
	}
	return true
}
