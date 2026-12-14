// Package teampermissions stores and evaluates CR-036 Team / Org Permissions
// governance policies, MCP allowlists, Team-Enabled MCP Servers with strictly
// isolated per-member auth, and Team-shared Integrations, Skills, and Plugins.
package teampermissions

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"time"
)

const (
	// AccountKindOrg marks an organization/team account with Team Permissions governance.
	AccountKindOrg = "org"
	// AccountKindPersonal marks a standalone individual account.
	AccountKindPersonal = "personal"

	// Transport constants for Team-Enabled MCP Servers.
	TransportStreamableHTTP = "streamable_http"
	TransportSSE            = "sse"
	TransportStdio          = "stdio"

	// AuthType constants for Team-Enabled MCP Servers.
	AuthTypeOAuth  = "oauth"
	AuthTypeBearer = "bearer"
	AuthTypeHeader = "header"

	// MemberAuthStatus constants for per-member Team MCP connections.
	MemberAuthConnected    = "connected"
	MemberAuthDisconnected = "disconnected"
	MemberAuthExpired      = "expired"

	// IntegrationAuthMode constants for Team-Enabled Integrations.
	IntegrationAuthPerMemberOAuth = "per_member_oauth"
	IntegrationAuthOrgApp         = "org_app"
	IntegrationAuthWebhook        = "webhook"

	// aadScopeTeamMCPMember domain-separates per-member Team MCP credentials by
	// account_id, user_id, and server_id so credentials can never be unsealed across
	// users or tenants.
	aadScopeTeamMCPMember = "team_mcp_member:"

	// RepoKeyStore is the canonical App.Repos key for *teampermissions.Store.
	RepoKeyStore = "teampermissions.store"

	// Enforcement error codes returned fail-closed with HTTP 403 when an Org's
	// Team Permissions policy blocks a personal capability.
	CodePersonalMCPDisabled          = "personal_mcp_disabled"
	CodeMCPNotAllowlisted            = "mcp_not_allowlisted"
	CodePersonalIntegrationsDisabled = "personal_integrations_disabled"
	CodePersonalSkillsDisabled       = "personal_skills_disabled"
	CodePersonalPluginsDisabled      = "personal_plugins_disabled"
	CodePersonalBYOKDisabled         = "personal_byok_disabled"
)

var (
	// ErrOrgRequired is returned when a standalone personal account calls Org-only Team Permissions APIs.
	ErrOrgRequired = errors.New("team permissions governance is only available to organization accounts")
	// ErrInvalidInput indicates a caller validation failure.
	ErrInvalidInput = errors.New("invalid input")
	// ErrConflict indicates a unique-key collision (e.g. duplicate Team MCP server name).
	ErrConflict = errors.New("resource already exists")
	// ErrCipherUnavailable is returned when the KMS envelope cipher is not configured.
	ErrCipherUnavailable = errors.New("team mcp member auth cipher is unavailable")
	// ErrCredentialNotSealed is returned when attempting to unseal a metadata-only/unsealed auth row.
	ErrCredentialNotSealed = errors.New("team mcp member auth has no sealed credential")
	// ErrServerDisabled is returned when a member attempts to connect auth to a disabled Team MCP server.
	ErrServerDisabled = errors.New("team mcp server is disabled")
)

// Dialect selects PostgreSQL or SQLite DDL/query semantics.
type Dialect string

const (
	DialectPostgres Dialect = "postgres"
	DialectSQLite   Dialect = "sqlite"
)

// AccountInfo carries resolved account metadata.
type AccountInfo struct {
	ID   string
	Slug string
	Name string
	Kind string
}

// UserInfo carries resolved user metadata.
type UserInfo struct {
	ID          string
	Email       string
	DisplayName string
}

// Policy mirrors team_permissions_policies for an organization account.
type Policy struct {
	AccountID                 string
	AllowPersonalMCP          bool
	MCPAllowlist              []string
	AllowPersonalIntegrations bool
	AllowPersonalSkills       bool
	AllowPersonalPlugins      bool
	AllowPersonalBYOK         bool
	CloudInferenceEnabled     bool
	AllowedModels             []string
	Version                   int64
	UpdatedBy                 string
	CreatedAt                 time.Time
	UpdatedAt                 time.Time
}

// PolicyUpdate holds partial or full updates for PUT /api/v1/accounts/{accountId}/permissions.
type PolicyUpdate struct {
	AllowPersonalMCP          *bool
	MCPAllowlist              *[]string
	AllowPersonalIntegrations *bool
	AllowPersonalSkills       *bool
	AllowPersonalPlugins      *bool
	AllowPersonalBYOK         *bool
	CloudInferenceEnabled     *bool
	AllowedModels             *[]string
	UpdatedBy                 string
}

// TeamMCPServer mirrors team_mcp_servers. PerMemberAuth is always true.
type TeamMCPServer struct {
	ID                   string
	AccountID            string
	Name                 string
	DisplayName          string
	Description          string
	ServerURL            string
	Transport            string
	AuthType             string
	RequiredScopes       []string
	PerMemberAuth        bool
	Enabled              bool
	ConnectedMemberCount int
	CreatedBy            string
	Version              int64
	CreatedAt            time.Time
	UpdatedAt            time.Time
}

// CreateTeamMCPServerInput specifies fields to create a Team-Enabled MCP Server.
type CreateTeamMCPServerInput struct {
	Name           string
	DisplayName    string
	Description    string
	ServerURL      string
	Transport      string
	AuthType       string
	RequiredScopes []string
	Enabled        *bool
	CreatedBy      string
}

// UpdateTeamMCPServerInput specifies mutable fields for PATCH.
type UpdateTeamMCPServerInput struct {
	DisplayName    *string
	Description    *string
	ServerURL      *string
	Transport      *string
	AuthType       *string
	RequiredScopes *[]string
	Enabled        *bool
}

// MemberMCPAuth mirrors team_mcp_member_auth (redacted — never holds plaintext secrets).
type MemberMCPAuth struct {
	ID            string
	AccountID     string
	ServerID      string
	UserID        string
	Status        string
	AccountHint   string
	GrantedScopes []string
	Fingerprint   string
	ConnectedAt   *time.Time
	UpdatedAt     time.Time
}

// LogValue guarantees structured logs never emit secret material.
func (a MemberMCPAuth) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", a.ID),
		slog.String("account_id", a.AccountID),
		slog.String("server_id", a.ServerID),
		slog.String("user_id", a.UserID),
		slog.String("status", a.Status),
		slog.String("fingerprint", a.Fingerprint),
	)
}

// MemberTeamMCPServer combines a Team-Enabled MCP Server with ONLY the caller's own auth status.
type MemberTeamMCPServer struct {
	TeamMCPServer
	MemberAuthStatus  string
	MemberAccountHint string
	MemberScopes      []string
	MemberFingerprint string
	MemberConnectedAt *time.Time
}

// TeamSharedIntegration mirrors team_shared_integrations.
type TeamSharedIntegration struct {
	ID             string
	AccountID      string
	IntegrationKey string
	DisplayName    string
	Category       string
	Description    string
	AuthMode       string
	Enabled        bool
	UpdatedBy      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// UpsertTeamSharedIntegrationInput creates or updates a Team-Enabled Integration.
type UpsertTeamSharedIntegrationInput struct {
	IntegrationKey string
	DisplayName    string
	Category       string
	Description    string
	AuthMode       string
	Enabled        *bool
	UpdatedBy      string
}

// TeamSharedSkill mirrors team_shared_skills.
type TeamSharedSkill struct {
	ID          string
	AccountID   string
	SkillKey    string
	DisplayName string
	Description string
	Enabled     bool
	UpdatedBy   string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// UpsertTeamSharedSkillInput creates or updates a Team Skill.
type UpsertTeamSharedSkillInput struct {
	SkillKey    string
	DisplayName string
	Description string
	Enabled     *bool
	UpdatedBy   string
}

// TeamSharedPlugin mirrors team_shared_plugins.
type TeamSharedPlugin struct {
	ID            string
	AccountID     string
	PluginName    string
	DisplayName   string
	Description   string
	PinnedVersion string
	Enabled       bool
	UpdatedBy     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// UpsertTeamSharedPluginInput creates or updates a Team Plugin.
type UpsertTeamSharedPluginInput struct {
	PluginName    string
	DisplayName   string
	Description   string
	PinnedVersion string
	Enabled       *bool
	UpdatedBy     string
}

// EffectivePolicy summarizes the enforced Team Permissions policy for an account.
// Enforced is true only for org accounts with an active team_permissions_policies row.
type EffectivePolicy struct {
	Enforced                  bool
	AccountKind               string
	AllowPersonalMCP          bool
	MCPAllowlist              []string
	AllowPersonalIntegrations bool
	AllowPersonalSkills       bool
	AllowPersonalPlugins      bool
	AllowPersonalBYOK         bool
	CloudInferenceEnabled     bool
	AllowedModels             []string
}

// ValidTransport reports whether t is a supported Team MCP transport.
func ValidTransport(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case TransportStreamableHTTP, TransportSSE, TransportStdio:
		return true
	default:
		return false
	}
}

// ValidAuthType reports whether a is a supported Team MCP auth type.
func ValidAuthType(a string) bool {
	switch strings.ToLower(strings.TrimSpace(a)) {
	case AuthTypeOAuth, AuthTypeBearer, AuthTypeHeader:
		return true
	default:
		return false
	}
}

// ValidIntegrationAuthMode reports whether m is a supported Team integration auth mode.
func ValidIntegrationAuthMode(m string) bool {
	switch strings.ToLower(strings.TrimSpace(m)) {
	case IntegrationAuthPerMemberOAuth, IntegrationAuthOrgApp, IntegrationAuthWebhook:
		return true
	default:
		return false
	}
}

// FingerprintCredential returns a deterministic, non-reversible SHA-256 fingerprint prefix.
func FingerprintCredential(plaintext string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(plaintext)))
	return "sha256:" + hex.EncodeToString(sum[:8])
}
