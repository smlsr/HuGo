package registry

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// BrowserTier classifies built-in Browser MCP presets across the three-tier
// browser access architecture (docs/spec/INTEGRATIONS.md, D-045).
type BrowserTier string

const (
	// Tier1Stateless runs Playwright MCP inside the companion computer sandbox
	// for clean, stateless accessibility-tree automation.
	Tier1Stateless BrowserTier = "tier1_stateless"
	// Tier2LocalPortal attaches to the user's running local Chrome over
	// loopback CDP (chrome-devtools-mcp) with per-tab user consent.
	Tier2LocalPortal BrowserTier = "tier2_local_portal"
	// Tier3CloudStealth uses a managed cloud stealth browser provider
	// (Browserbase or Kernel) over remote Streamable HTTP through the gateway.
	Tier3CloudStealth BrowserTier = "tier3_cloud_stealth"
)

// Built-in Browser MCP catalog preset IDs.
const (
	BrowserPresetPlaywright     = "playwright-mcp"
	BrowserPresetChromeDevTools = "chrome-devtools-mcp"
	BrowserPresetBrowserbase    = "browserbase-mcp"
	BrowserPresetKernel         = "kernel-mcp"
)

// FallbackRouteBrowserMCP identifies the Browser MCP fallback route returned
// when digital MCP access is denied by integration domain/connector policy.
const FallbackRouteBrowserMCP = "browser_mcp"

// SecretRequirement describes a non-secret credential requirement for a catalog
// preset or connector template. Never holds actual secret values.
type SecretRequirement struct {
	Name              string             `json:"name"`
	Label             string             `json:"label"`
	Help              string             `json:"help"`
	RecommendedScheme ports.SecretScheme `json:"recommended_scheme"`
	Required          bool               `json:"required"`
}

// BrowserCapabilities captures non-secret capability descriptors for a built-in
// Browser MCP preset.
type BrowserCapabilities struct {
	AccessibilityTreeFirst bool   `json:"accessibility_tree_first"`
	OnDemandScreenshots    bool   `json:"on_demand_screenshots"`
	PersistentProfile      bool   `json:"persistent_profile"`
	LoopbackOnly           bool   `json:"loopback_only"`
	RequiresTabConsent     bool   `json:"requires_tab_consent"`
	StealthFingerprint     bool   `json:"stealth_fingerprint"`
	ResidentialProxy       bool   `json:"residential_proxy"`
	HandoffMode            string `json:"handoff_mode"`
}

// BrowserPreset is a built-in Browser MCP catalog entry with tier, transport,
// default placement, capability descriptors, and secret metadata.
type BrowserPreset struct {
	ID              string              `json:"id"`
	DisplayName     string              `json:"display_name"`
	Description     string              `json:"description"`
	Tier            BrowserTier         `json:"tier"`
	Transport       Transport           `json:"transport"`
	DefaultRunsOn   Placement           `json:"default_runs_on"`
	AllowedRunsOn   []Placement         `json:"allowed_runs_on"`
	DefaultCommand  string              `json:"default_command,omitempty"`
	DefaultArgs     []string            `json:"default_args,omitempty"`
	DefaultURL      string              `json:"default_url,omitempty"`
	RequiredSecrets []SecretRequirement `json:"required_secrets,omitempty"`
	Capabilities    BrowserCapabilities `json:"capabilities"`
}

func (p BrowserPreset) clone() BrowserPreset {
	cp := p
	if len(p.AllowedRunsOn) > 0 {
		cp.AllowedRunsOn = slices.Clone(p.AllowedRunsOn)
	}
	if len(p.DefaultArgs) > 0 {
		cp.DefaultArgs = slices.Clone(p.DefaultArgs)
	}
	if len(p.RequiredSecrets) > 0 {
		cp.RequiredSecrets = slices.Clone(p.RequiredSecrets)
	}
	return cp
}

// MaterializeConfig builds a validated ServerConfig from preset p using
// caller-supplied secret refs (e.g. "keychain:browserbase_api_key"). Raw secret
// values are rejected by ServerConfig.Validate.
func (p BrowserPreset) MaterializeConfig(serverID, accountID, scope string, secretRefs map[string]string) (ServerConfig, error) {
	cfg := ServerConfig{
		ID:          serverID,
		AccountID:   accountID,
		Name:        p.ID,
		Transport:   p.Transport,
		Command:     p.DefaultCommand,
		Args:        slices.Clone(p.DefaultArgs),
		URL:         p.DefaultURL,
		RunsOn:      p.DefaultRunsOn,
		Scope:       scope,
		Source:      SourceBuiltinPrefix + p.ID,
		Enabled:     true,
		Version:     1,
		ConnectorID: p.ID,
	}

	if len(p.RequiredSecrets) > 0 {
		if p.Transport == TransportStdio {
			cfg.Env = make(map[string]string, len(p.RequiredSecrets))
		} else {
			cfg.Headers = make(map[string]string, len(p.RequiredSecrets))
		}
		for _, req := range p.RequiredSecrets {
			ref := strings.TrimSpace(secretRefs[req.Name])
			if ref == "" {
				if req.Required {
					return ServerConfig{}, fmt.Errorf("%w: preset %q requires secret ref for %s", ports.ErrInvalidInput, p.ID, req.Name)
				}
				continue
			}
			if _, err := ports.ParseSecretRef(ref); err != nil {
				return ServerConfig{}, fmt.Errorf("%w: preset %q secret %s must be a valid secret ref: %v", ports.ErrInvalidInput, p.ID, req.Name, err)
			}
			if p.Transport == TransportStdio {
				cfg.Env[req.Name] = ref
			} else {
				headerKey := headerNameForSecret(req.Name)
				if headerKey == "Authorization" {
					cfg.Headers[headerKey] = "Bearer " + ref
				} else {
					cfg.Headers[headerKey] = ref
				}
			}
		}
	}

	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return ServerConfig{}, err
	}
	return cfg, nil
}

var builtinBrowserPresets = []BrowserPreset{
	{
		ID:             BrowserPresetPlaywright,
		DisplayName:    "Playwright MCP",
		Description:    "Tier 1 stateless accessibility-tree browser inside the companion computer sandbox.",
		Tier:           Tier1Stateless,
		Transport:      TransportStdio,
		DefaultRunsOn:  RunsOnComputer,
		AllowedRunsOn:  []Placement{RunsOnComputer, RunsOnHost},
		DefaultCommand: "npx",
		DefaultArgs:    []string{"-y", "@playwright/mcp@latest", "--headless"},
		Capabilities: BrowserCapabilities{
			AccessibilityTreeFirst: true,
			OnDemandScreenshots:    true,
			PersistentProfile:      false,
			LoopbackOnly:           false,
			RequiresTabConsent:     false,
			StealthFingerprint:     false,
			ResidentialProxy:       false,
			HandoffMode:            "box_screencast",
		},
	},
	{
		ID:             BrowserPresetChromeDevTools,
		DisplayName:    "Chrome DevTools MCP",
		Description:    "Tier 2 loopback CDP portal into the user's authenticated local Chrome browser.",
		Tier:           Tier2LocalPortal,
		Transport:      TransportStdio,
		DefaultRunsOn:  RunsOnHost,
		AllowedRunsOn:  []Placement{RunsOnHost},
		DefaultCommand: "npx",
		DefaultArgs:    []string{"-y", "chrome-devtools-mcp@latest", "--autoConnect"},
		Capabilities: BrowserCapabilities{
			AccessibilityTreeFirst: true,
			OnDemandScreenshots:    true,
			PersistentProfile:      true,
			LoopbackOnly:           true,
			RequiresTabConsent:     true,
			StealthFingerprint:     false,
			ResidentialProxy:       false,
			HandoffMode:            "local_host_window",
		},
	},
	{
		ID:            BrowserPresetBrowserbase,
		DisplayName:   "Browserbase MCP",
		Description:   "Tier 3 cloud stealth browser provider with persistent contexts and residential proxies.",
		Tier:          Tier3CloudStealth,
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		AllowedRunsOn: []Placement{RunsOnGateway, RunsOnCloud},
		DefaultURL:    "https://mcp.browserbase.com/mcp",
		RequiredSecrets: []SecretRequirement{
			{
				Name:              "BROWSERBASE_API_KEY",
				Label:             "Browserbase API Key",
				Help:              "API key stored in keychain or cloud Secret Manager (never inline).",
				RecommendedScheme: ports.SecretSchemeKeychain,
				Required:          true,
			},
			{
				Name:              "BROWSERBASE_PROJECT_ID",
				Label:             "Browserbase Project ID",
				Help:              "Project identifier stored as a secret ref.",
				RecommendedScheme: ports.SecretSchemeKeychain,
				Required:          true,
			},
		},
		Capabilities: BrowserCapabilities{
			AccessibilityTreeFirst: true,
			OnDemandScreenshots:    true,
			PersistentProfile:      true,
			LoopbackOnly:           false,
			RequiresTabConsent:     false,
			StealthFingerprint:     true,
			ResidentialProxy:       true,
			HandoffMode:            "provider_live_view",
		},
	},
	{
		ID:            BrowserPresetKernel,
		DisplayName:   "Kernel MCP",
		Description:   "Tier 3 cloud stealth browser provider optimized for bot-resistant portals and live-view handoff.",
		Tier:          Tier3CloudStealth,
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		AllowedRunsOn: []Placement{RunsOnGateway, RunsOnCloud},
		DefaultURL:    "https://mcp.onkernel.com/mcp",
		RequiredSecrets: []SecretRequirement{
			{
				Name:              "KERNEL_API_KEY",
				Label:             "Kernel API Key",
				Help:              "Kernel API key stored in keychain or cloud Secret Manager (never inline).",
				RecommendedScheme: ports.SecretSchemeKeychain,
				Required:          true,
			},
		},
		Capabilities: BrowserCapabilities{
			AccessibilityTreeFirst: true,
			OnDemandScreenshots:    true,
			PersistentProfile:      true,
			LoopbackOnly:           false,
			RequiresTabConsent:     false,
			StealthFingerprint:     true,
			ResidentialProxy:       true,
			HandoffMode:            "provider_live_view",
		},
	},
}

// BrowserPresets returns defensive copies of all 4 built-in Browser MCP catalog
// presets in deterministic tier order.
func BrowserPresets() []BrowserPreset {
	out := make([]BrowserPreset, len(builtinBrowserPresets))
	for i, p := range builtinBrowserPresets {
		out[i] = p.clone()
	}
	return out
}

// LookupBrowserPreset returns the built-in Browser MCP preset for id.
func LookupBrowserPreset(id string) (BrowserPreset, bool) {
	needle := strings.ToLower(strings.TrimSpace(id))
	for _, p := range builtinBrowserPresets {
		if p.ID == needle {
			return p.clone(), true
		}
	}
	return BrowserPreset{}, false
}

// ConnectorTemplate describes one built-in Top-20 digital integration connector
// (CR-009). It stores only non-secret descriptors, secret ref requirements, and
// default per-tool policies.
type ConnectorTemplate struct {
	ID                  string                `json:"id"`
	DisplayName         string                `json:"display_name"`
	Category            string                `json:"category"`
	Description         string                `json:"description"`
	Domains             []string              `json:"domains"`
	Transport           Transport             `json:"transport"`
	DefaultRunsOn       Placement             `json:"default_runs_on"`
	DefaultURL          string                `json:"default_url"`
	AuthMode            string                `json:"auth_mode"`
	RequiredSecrets     []SecretRequirement   `json:"required_secrets,omitempty"`
	DefaultToolPolicies map[string]ToolPolicy `json:"default_tool_policies,omitempty"`
}

func (t ConnectorTemplate) clone() ConnectorTemplate {
	cp := t
	if len(t.Domains) > 0 {
		cp.Domains = slices.Clone(t.Domains)
	}
	if len(t.RequiredSecrets) > 0 {
		cp.RequiredSecrets = slices.Clone(t.RequiredSecrets)
	}
	if len(t.DefaultToolPolicies) > 0 {
		cp.DefaultToolPolicies = make(map[string]ToolPolicy, len(t.DefaultToolPolicies))
		for k, v := range t.DefaultToolPolicies {
			cp.DefaultToolPolicies[k] = v
		}
	}
	return cp
}

// IntegrationCatalog provides the Top-20 built-in connector templates and
// materializes validated ServerConfigs without embedding secrets.
type IntegrationCatalog interface {
	ListTop20() []ConnectorTemplate
	Lookup(id string) (ConnectorTemplate, bool)
	Materialize(id, serverID, accountID, scope string, secretRefs map[string]string) (ServerConfig, error)
}

// DefaultIntegrationCatalog is the built-in IntegrationCatalog seeded with the
// 20 canonical CR-009 connectors.
type DefaultIntegrationCatalog struct {
	templates []ConnectorTemplate
	byID      map[string]ConnectorTemplate
}

// NewDefaultIntegrationCatalog constructs the built-in Top-20 connector catalog.
func NewDefaultIntegrationCatalog() *DefaultIntegrationCatalog {
	list := make([]ConnectorTemplate, len(builtinTop20Connectors))
	byID := make(map[string]ConnectorTemplate, len(builtinTop20Connectors))
	for i, tpl := range builtinTop20Connectors {
		cp := tpl.clone()
		list[i] = cp
		byID[cp.ID] = cp
	}
	return &DefaultIntegrationCatalog{
		templates: list,
		byID:      byID,
	}
}

// ListTop20 returns defensive copies of all 20 canonical connector templates.
func (c *DefaultIntegrationCatalog) ListTop20() []ConnectorTemplate {
	if c == nil {
		return nil
	}
	out := make([]ConnectorTemplate, len(c.templates))
	for i, tpl := range c.templates {
		out[i] = tpl.clone()
	}
	return out
}

// Lookup returns a connector template by canonical ID.
func (c *DefaultIntegrationCatalog) Lookup(id string) (ConnectorTemplate, bool) {
	if c == nil {
		return ConnectorTemplate{}, false
	}
	tpl, ok := c.byID[strings.ToLower(strings.TrimSpace(id))]
	if !ok {
		return ConnectorTemplate{}, false
	}
	return tpl.clone(), true
}

// Materialize builds a validated ServerConfig for connector id using
// caller-supplied secret refs (never raw credentials).
func (c *DefaultIntegrationCatalog) Materialize(id, serverID, accountID, scope string, secretRefs map[string]string) (ServerConfig, error) {
	tpl, ok := c.Lookup(id)
	if !ok {
		return ServerConfig{}, fmt.Errorf("%w: unknown connector %q", ports.ErrNotFound, id)
	}
	domain := ""
	if len(tpl.Domains) > 0 {
		domain = tpl.Domains[0]
	}
	cfg := ServerConfig{
		ID:          serverID,
		AccountID:   accountID,
		Name:        tpl.ID,
		Transport:   tpl.Transport,
		URL:         tpl.DefaultURL,
		RunsOn:      tpl.DefaultRunsOn,
		Scope:       scope,
		Source:      SourceCatalogPrefix + tpl.ID,
		Enabled:     true,
		Version:     1,
		Domain:      domain,
		ConnectorID: tpl.ID,
		Tools:       tpl.DefaultToolPolicies,
	}
	if len(tpl.RequiredSecrets) > 0 {
		cfg.Headers = make(map[string]string, len(tpl.RequiredSecrets))
		for _, req := range tpl.RequiredSecrets {
			ref := strings.TrimSpace(secretRefs[req.Name])
			if ref == "" {
				if req.Required {
					return ServerConfig{}, fmt.Errorf("%w: connector %q requires secret ref for %s", ports.ErrInvalidInput, tpl.ID, req.Name)
				}
				continue
			}
			if _, err := ports.ParseSecretRef(ref); err != nil {
				return ServerConfig{}, fmt.Errorf("%w: connector %q secret %s must be a valid secret ref: %v", ports.ErrInvalidInput, tpl.ID, req.Name, err)
			}
			headerKey := headerNameForSecret(req.Name)
			if headerKey == "Authorization" {
				cfg.Headers[headerKey] = "Bearer " + ref
			} else {
				cfg.Headers[headerKey] = ref
			}
		}
	}
	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return ServerConfig{}, err
	}
	return cfg, nil
}

var builtinTop20Connectors = []ConnectorTemplate{
	{
		ID:            "mail",
		DisplayName:   "Mail (Gmail / Outlook)",
		Category:      "communication",
		Description:   "Read, triage, draft, and send e-mail via Gmail or Microsoft Graph.",
		Domains:       []string{"mail.google.com", "outlook.office.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/mail",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "MAIL_ACCESS_TOKEN", Label: "Mail OAuth Token", Help: "OAuth access token ref managed by MCP Gateway.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"search_messages": ToolPolicyAllow,
			"read_message":    ToolPolicyAllow,
			"send_message":    ToolPolicyAsk,
			"delete_message":  ToolPolicyAsk,
		},
	},
	{
		ID:            "web",
		DisplayName:   "Web Search & Fetch",
		Category:      "research",
		Description:   "Structured web search and page fetching without interactive login.",
		Domains:       []string{"search.brave.com", "api.tavily.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/web",
		AuthMode:      "api_key",
		RequiredSecrets: []SecretRequirement{
			{Name: "WEB_SEARCH_API_KEY", Label: "Search API Key", Help: "API key ref for web search provider.", RecommendedScheme: ports.SecretSchemeKeychain, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"search": ToolPolicyAllow,
			"fetch":  ToolPolicyAllow,
		},
	},
	{
		ID:            "calendar",
		DisplayName:   "Calendar (Google / Microsoft)",
		Category:      "productivity",
		Description:   "Query availability, schedule meetings, and update calendar invites.",
		Domains:       []string{"calendar.google.com", "outlook.office.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/calendar",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "CALENDAR_ACCESS_TOKEN", Label: "Calendar OAuth Token", Help: "OAuth token ref for calendar API.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_events":  ToolPolicyAllow,
			"create_event": ToolPolicyAsk,
			"delete_event": ToolPolicyAsk,
		},
	},
	{
		ID:            "slack",
		DisplayName:   "Slack",
		Category:      "communication",
		Description:   "Read Slack channels/threads and post messages with per-tool approval.",
		Domains:       []string{"slack.com", "api.slack.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/slack",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "SLACK_BOT_TOKEN", Label: "Slack Bot Token", Help: "Slack OAuth bot token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_channels": ToolPolicyAllow,
			"read_history":  ToolPolicyAllow,
			"post_message":  ToolPolicyAsk,
		},
	},
	{
		ID:            "teams",
		DisplayName:   "Microsoft Teams",
		Category:      "communication",
		Description:   "Read Teams channels/chats and post replies through Microsoft Graph.",
		Domains:       []string{"teams.microsoft.com", "graph.microsoft.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/teams",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "TEAMS_ACCESS_TOKEN", Label: "Teams OAuth Token", Help: "Microsoft Graph OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_channels": ToolPolicyAllow,
			"send_message":  ToolPolicyAsk,
		},
	},
	{
		ID:            "github",
		DisplayName:   "GitHub",
		Category:      "engineering",
		Description:   "Inspect repositories, issues, and pull requests via GitHub MCP.",
		Domains:       []string{"github.com", "api.github.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://api.githubcopilot.com/mcp/",
		AuthMode:      "bearer",
		RequiredSecrets: []SecretRequirement{
			{Name: "GITHUB_TOKEN", Label: "GitHub Token", Help: "GitHub OAuth or fine-grained PAT secret ref.", RecommendedScheme: ports.SecretSchemeKeychain, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_issues":   ToolPolicyAllow,
			"get_pr":        ToolPolicyAllow,
			"merge_pr":      ToolPolicyAsk,
			"create_commit": ToolPolicyAsk,
		},
	},
	{
		ID:            "jira",
		DisplayName:   "Jira",
		Category:      "engineering",
		Description:   "Search Jira issues, transition tickets, and post updates.",
		Domains:       []string{"atlassian.net", "api.atlassian.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.atlassian.com/v1/mcp",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "JIRA_ACCESS_TOKEN", Label: "Jira OAuth Token", Help: "Atlassian OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"search_issues":    ToolPolicyAllow,
			"create_issue":     ToolPolicyAsk,
			"transition_issue": ToolPolicyAsk,
		},
	},
	{
		ID:            "confluence",
		DisplayName:   "Confluence",
		Category:      "knowledge",
		Description:   "Search and publish Confluence wiki pages and spaces.",
		Domains:       []string{"atlassian.net", "api.atlassian.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.atlassian.com/v1/mcp",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "CONFLUENCE_ACCESS_TOKEN", Label: "Confluence OAuth Token", Help: "Atlassian OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"search_pages": ToolPolicyAllow,
			"update_page":  ToolPolicyAsk,
		},
	},
	{
		ID:            "linear",
		DisplayName:   "Linear",
		Category:      "engineering",
		Description:   "Query Linear issues, cycles, and projects and create updates.",
		Domains:       []string{"linear.app", "mcp.linear.app"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.linear.app/mcp",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "LINEAR_ACCESS_TOKEN", Label: "Linear OAuth Token", Help: "Linear OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_issues":  ToolPolicyAllow,
			"create_issue": ToolPolicyAsk,
		},
	},
	{
		ID:            "notion",
		DisplayName:   "Notion",
		Category:      "knowledge",
		Description:   "Search Notion pages and databases and append structured blocks.",
		Domains:       []string{"notion.so", "mcp.notion.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.notion.com/mcp",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "NOTION_ACCESS_TOKEN", Label: "Notion OAuth Token", Help: "Notion OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"search":      ToolPolicyAllow,
			"update_page": ToolPolicyAsk,
		},
	},
	{
		ID:            "google-workspace",
		DisplayName:   "Google Workspace",
		Category:      "productivity",
		Description:   "Access Google Drive, Docs, and Sheets with scoped OAuth tokens.",
		Domains:       []string{"drive.google.com", "docs.google.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/google-workspace",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "GOOGLE_WORKSPACE_TOKEN", Label: "Google Workspace OAuth Token", Help: "Google OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_files":  ToolPolicyAllow,
			"read_doc":    ToolPolicyAllow,
			"share_file":  ToolPolicyAsk,
			"delete_file": ToolPolicyAsk,
		},
	},
	{
		ID:            "microsoft-365",
		DisplayName:   "Microsoft 365",
		Category:      "productivity",
		Description:   "Access OneDrive, SharePoint, Word, and Excel via Microsoft Graph.",
		Domains:       []string{"office.com", "sharepoint.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/microsoft-365",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "M365_ACCESS_TOKEN", Label: "Microsoft 365 OAuth Token", Help: "Microsoft Graph OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_files":  ToolPolicyAllow,
			"share_file":  ToolPolicyAsk,
			"delete_file": ToolPolicyAsk,
		},
	},
	{
		ID:            "crm",
		DisplayName:   "CRM (HubSpot / Salesforce)",
		Category:      "revenue",
		Description:   "Read contacts, deals, and accounts and log approved CRM activities.",
		Domains:       []string{"hubspot.com", "salesforce.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/crm",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "CRM_ACCESS_TOKEN", Label: "CRM OAuth Token", Help: "CRM OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"search_contacts": ToolPolicyAllow,
			"update_deal":     ToolPolicyAsk,
		},
	},
	{
		ID:            "zendesk",
		DisplayName:   "Zendesk",
		Category:      "support",
		Description:   "Inspect customer support tickets and draft or publish approved replies.",
		Domains:       []string{"zendesk.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/zendesk",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "ZENDESK_ACCESS_TOKEN", Label: "Zendesk OAuth Token", Help: "Zendesk OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_tickets": ToolPolicyAllow,
			"reply_ticket": ToolPolicyAsk,
			"close_ticket": ToolPolicyAsk,
		},
	},
	{
		ID:            "stripe",
		DisplayName:   "Stripe",
		Category:      "billing",
		Description:   "Query invoices and subscriptions; payment and refund mutations require approval.",
		Domains:       []string{"stripe.com", "mcp.stripe.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.stripe.com",
		AuthMode:      "bearer",
		RequiredSecrets: []SecretRequirement{
			{Name: "STRIPE_API_KEY", Label: "Stripe Restricted Key", Help: "Stripe restricted API key secret ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_invoices": ToolPolicyAllow,
			"create_charge": ToolPolicyAsk,
			"create_refund": ToolPolicyAsk,
		},
	},
	{
		ID:            "meetings",
		DisplayName:   "Meetings (Zoom / Google Meet / Fireflies)",
		Category:      "communication",
		Description:   "Retrieve meeting schedules, transcripts, and action items.",
		Domains:       []string{"zoom.us", "meet.google.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/meetings",
		AuthMode:      "oauth2",
		RequiredSecrets: []SecretRequirement{
			{Name: "MEETINGS_ACCESS_TOKEN", Label: "Meetings OAuth Token", Help: "Meetings provider OAuth token ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_recordings": ToolPolicyAllow,
			"get_transcript":  ToolPolicyAllow,
		},
	},
	{
		ID:            "discord",
		DisplayName:   "Discord",
		Category:      "communication",
		Description:   "Read Discord channels and post approved messages.",
		Domains:       []string{"discord.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/discord",
		AuthMode:      "bearer",
		RequiredSecrets: []SecretRequirement{
			{Name: "DISCORD_BOT_TOKEN", Label: "Discord Bot Token", Help: "Discord bot token secret ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"read_messages": ToolPolicyAllow,
			"send_message":  ToolPolicyAsk,
		},
	},
	{
		ID:            "cloud-storage",
		DisplayName:   "Cloud Storage (S3 / GCS / Dropbox)",
		Category:      "storage",
		Description:   "List and read objects in cloud buckets with approval on destructive writes.",
		Domains:       []string{"s3.amazonaws.com", "storage.googleapis.com", "dropbox.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/cloud-storage",
		AuthMode:      "bearer",
		RequiredSecrets: []SecretRequirement{
			{Name: "STORAGE_ACCESS_TOKEN", Label: "Cloud Storage Token", Help: "Scoped storage credential ref.", RecommendedScheme: ports.SecretSchemeGSM, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_objects":  ToolPolicyAllow,
			"get_object":    ToolPolicyAllow,
			"put_object":    ToolPolicyAsk,
			"delete_object": ToolPolicyAsk,
		},
	},
	{
		ID:            "vault-mfa",
		DisplayName:   "Vault & MFA (1Password / Bitwarden)",
		Category:      "security",
		Description:   "Resolve scoped vault references and time-based OTP codes without leaking secrets to model context.",
		Domains:       []string{"1password.com", "bitwarden.com"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/vault-mfa",
		AuthMode:      "bearer",
		RequiredSecrets: []SecretRequirement{
			{Name: "VAULT_SERVICE_TOKEN", Label: "Vault Service Token", Help: "Vault service account token ref.", RecommendedScheme: ports.SecretSchemeKeychain, Required: true},
		},
		DefaultToolPolicies: map[string]ToolPolicy{
			"list_items":    ToolPolicyAllow,
			"resolve_totp":  ToolPolicyAsk,
			"create_secret": ToolPolicyAsk,
		},
	},
	{
		ID:            "research-news",
		DisplayName:   "Research & News (arXiv / SEC / RSS / Markets)",
		Category:      "research",
		Description:   "Query structured research papers, filings, RSS feeds, and market data.",
		Domains:       []string{"arxiv.org", "sec.gov"},
		Transport:     TransportStreamableHTTP,
		DefaultRunsOn: RunsOnGateway,
		DefaultURL:    "https://mcp.hugo.internal/connectors/research-news",
		AuthMode:      "none",
		DefaultToolPolicies: map[string]ToolPolicy{
			"search_papers":  ToolPolicyAllow,
			"fetch_feed":     ToolPolicyAllow,
			"search_filings": ToolPolicyAllow,
		},
	},
}

// DomainPolicyMode defines the digital-vs-browser routing mode for a domain
// (CR-009 IntegrationRouter).
type DomainPolicyMode string

const (
	DomainModeDigitalPreferred DomainPolicyMode = "digital_preferred"
	DomainModeAskOnDiscover    DomainPolicyMode = "ask_on_discover"
	DomainModeForceBrowser     DomainPolicyMode = "force_browser"
	DomainModeDigitalOnly      DomainPolicyMode = "digital_only"
)

// DomainPolicy captures per-domain routing policy rules enforced before a
// digital MCP session may open.
type DomainPolicy struct {
	Domain           string           `json:"domain"`
	Mode             DomainPolicyMode `json:"mode"`
	DeniedConnectors []string         `json:"denied_connectors,omitempty"`
}

// RouteCheckRequest identifies a digital MCP connection attempt evaluated by
// IntegrationRouter.
type RouteCheckRequest struct {
	AccountID   string
	ServerID    string
	ServerName  string
	ConnectorID string
	Source      string
	Domain      string
	Domains     []string
}

// RouteCheckDecision reports whether a digital MCP session may open or must
// fall back to Browser MCP (or fail closed with no fallback).
type RouteCheckDecision struct {
	Allowed       bool
	Reason        string
	Domain        string
	FallbackRoute string
	// NoFallback explicitly suppresses fallback routing (for example on a
	// digital_only domain where Browser MCP fallback is forbidden) so Manager
	// preserves an empty PolicyDeniedError.FallbackRoute instead of defaulting
	// to FallbackRouteBrowserMCP.
	NoFallback bool
	Message    string
}

// IntegrationRouter enforces per-domain and per-connector routing policies
// before opening digital MCP sessions.
type IntegrationRouter interface {
	CheckDigitalMCP(ctx context.Context, req RouteCheckRequest) (RouteCheckDecision, error)
}

// DomainPolicyRouter is a concurrency-safe IntegrationRouter enforcing
// force_browser domains and denied_connectors lists per account (with optional
// global defaults under accountID "").
type DomainPolicyRouter struct {
	mu               sync.RWMutex
	policies         map[string]map[string]DomainPolicy // accountID -> domain -> policy
	deniedConnectors map[string]map[string]struct{}     // accountID -> connectorID -> struct{}
}

// NewDomainPolicyRouter creates an empty DomainPolicyRouter.
func NewDomainPolicyRouter() *DomainPolicyRouter {
	return &DomainPolicyRouter{
		policies:         make(map[string]map[string]DomainPolicy),
		deniedConnectors: make(map[string]map[string]struct{}),
	}
}

// SetDomainPolicy configures a routing policy for domain under accountID
// (pass accountID "" for a global default).
func (r *DomainPolicyRouter) SetDomainPolicy(accountID string, policy DomainPolicy) {
	domain := normalizeDomain(policy.Domain)
	if domain == "" {
		return
	}
	policy.Domain = domain
	if len(policy.DeniedConnectors) > 0 {
		clean := make([]string, 0, len(policy.DeniedConnectors))
		for _, id := range policy.DeniedConnectors {
			if norm := strings.ToLower(strings.TrimSpace(id)); norm != "" {
				clean = append(clean, norm)
			}
		}
		policy.DeniedConnectors = clean
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.policies[accountID] == nil {
		r.policies[accountID] = make(map[string]DomainPolicy)
	}
	r.policies[accountID][domain] = policy
}

// DenyConnector adds connectorID to the denied_connectors list for accountID
// (pass accountID "" for a global deny).
func (r *DomainPolicyRouter) DenyConnector(accountID, connectorID string) {
	norm := strings.ToLower(strings.TrimSpace(connectorID))
	if norm == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deniedConnectors[accountID] == nil {
		r.deniedConnectors[accountID] = make(map[string]struct{})
	}
	r.deniedConnectors[accountID][norm] = struct{}{}
}

// CheckDigitalMCP evaluates force_browser and denied_connectors hard-blocks.
func (r *DomainPolicyRouter) CheckDigitalMCP(_ context.Context, req RouteCheckRequest) (RouteCheckDecision, error) {
	if r == nil {
		return RouteCheckDecision{Allowed: true}, nil
	}

	domains := collectNormalizedDomains(req.Domain, req.Domains)

	// Built-in Browser MCP presets are themselves the fallback browser tier and
	// are exempt ONLY when sourced from a verified builtin preset
	// (Source == "builtin:<preset_id>") whose domains do not diverge from the
	// preset's canonical endpoint. Custom/plugin servers cannot bypass policy
	// by choosing a preset name or connector ID.
	if isVerifiedBuiltinBrowserPreset(req.Source, domains) {
		return RouteCheckDecision{Allowed: true}, nil
	}

	connectorID := strings.ToLower(strings.TrimSpace(req.ConnectorID))
	serverName := strings.ToLower(strings.TrimSpace(req.ServerName))

	r.mu.RLock()
	defer r.mu.RUnlock()

	scopes := policyScopes(req.AccountID)
	type resolvedDomainMode struct {
		mode         DomainPolicyMode
		policyDomain string
	}
	effectiveModes := make(map[string]resolvedDomainMode, len(domains))
	digitalOnlyDomain := ""
	for _, domain := range domains {
		if mode, polDomain, ok := r.effectiveDomainModeLocked(req.AccountID, domain); ok {
			effectiveModes[domain] = resolvedDomainMode{mode: mode, policyDomain: polDomain}
			if mode == DomainModeDigitalOnly && digitalOnlyDomain == "" {
				digitalOnlyDomain = domain
			}
		}
	}

	denyConnectorDecision := func(blockedName, domain, policyDomain string, effectiveMode DomainPolicyMode) RouteCheckDecision {
		if effectiveMode == DomainModeDigitalOnly {
			dom := firstNonEmpty(domain, digitalOnlyDomain)
			polDom := firstNonEmpty(policyDomain, dom)
			return RouteCheckDecision{
				Allowed:       false,
				Reason:        "denied_connector",
				Domain:        dom,
				FallbackRoute: "",
				NoFallback:    true,
				Message:       fmt.Sprintf("connector %q is denied for digital_only domain %q; browser fallback is disabled", blockedName, polDom),
			}
		}
		if policyDomain != "" {
			return RouteCheckDecision{
				Allowed:       false,
				Reason:        "denied_connector",
				Domain:        domain,
				FallbackRoute: FallbackRouteBrowserMCP,
				Message:       fmt.Sprintf("connector %q is denied for domain %q; use Browser MCP fallback", blockedName, policyDomain),
			}
		}
		return RouteCheckDecision{
			Allowed:       false,
			Reason:        "denied_connector",
			Domain:        domain,
			FallbackRoute: FallbackRouteBrowserMCP,
			Message:       fmt.Sprintf("connector %q is denied by integration policy; use Browser MCP fallback", blockedName),
		}
	}

	for _, scopeAcct := range scopes {
		if denied := r.deniedConnectors[scopeAcct]; denied != nil {
			if connectorID != "" {
				if _, blocked := denied[connectorID]; blocked {
					if digitalOnlyDomain != "" {
						return denyConnectorDecision(connectorID, digitalOnlyDomain, digitalOnlyDomain, DomainModeDigitalOnly), nil
					}
					return denyConnectorDecision(connectorID, firstSliceValue(domains), "", ""), nil
				}
			}
			if serverName != "" {
				if _, blocked := denied[serverName]; blocked {
					if digitalOnlyDomain != "" {
						return denyConnectorDecision(serverName, digitalOnlyDomain, digitalOnlyDomain, DomainModeDigitalOnly), nil
					}
					return denyConnectorDecision(serverName, firstSliceValue(domains), "", ""), nil
				}
			}
		}
	}

	// Evaluate effective domain mode first (using the same account-then-global,
	// most-specific-non-empty-mode walk as effectiveDomainModeLocked) so an
	// empty-mode child policy cannot mask a parent force_browser mode and mode
	// resolution stays consistent across every check.
	for _, domain := range domains {
		if eff, ok := effectiveModes[domain]; ok && eff.mode == DomainModeForceBrowser {
			if digitalOnlyDomain != "" {
				return RouteCheckDecision{
					Allowed:       false,
					Reason:        "force_browser",
					Domain:        domain,
					FallbackRoute: "",
					NoFallback:    true,
					Message:       fmt.Sprintf("domain %q enforces force_browser policy, but browser fallback is disabled by digital_only domain %q", eff.policyDomain, digitalOnlyDomain),
				}, nil
			}
			return RouteCheckDecision{
				Allowed:       false,
				Reason:        "force_browser",
				Domain:        domain,
				FallbackRoute: FallbackRouteBrowserMCP,
				Message:       fmt.Sprintf("domain %q enforces force_browser policy; use Browser MCP fallback", eff.policyDomain),
			}, nil
		}
	}

	for _, scopeAcct := range scopes {
		byDomain := r.policies[scopeAcct]
		if len(byDomain) == 0 {
			continue
		}
		for _, domain := range domains {
			for _, cand := range domainCandidateSuffixes(domain) {
				pol, matched := byDomain[cand]
				if !matched {
					continue
				}
				for _, deniedID := range pol.DeniedConnectors {
					if deniedID == "*" || (connectorID != "" && deniedID == connectorID) || (serverName != "" && deniedID == serverName) {
						effMode := effectiveModes[domain].mode
						if effMode == "" {
							effMode = pol.Mode
						}
						if effMode != DomainModeDigitalOnly && digitalOnlyDomain != "" {
							effMode = DomainModeDigitalOnly
						}
						return denyConnectorDecision(firstNonEmpty(connectorID, serverName), domain, pol.Domain, effMode), nil
					}
				}
			}
		}
	}

	return RouteCheckDecision{Allowed: true}, nil
}

// effectiveDomainModeLocked resolves the effective non-empty DomainPolicyMode
// for domain by walking from most-specific to parent multi-label domains within
// the account scope first, and only falling back to the global ("") scope if no
// matching policy in the account scope specifies a non-empty Mode.
func (r *DomainPolicyRouter) effectiveDomainModeLocked(accountID, domain string) (DomainPolicyMode, string, bool) {
	candidates := domainCandidateSuffixes(domain)
	for _, scopeAcct := range policyScopes(accountID) {
		byDomain := r.policies[scopeAcct]
		if len(byDomain) == 0 {
			continue
		}
		for _, cand := range candidates {
			if pol, ok := byDomain[cand]; ok && pol.Mode != "" {
				return pol.Mode, pol.Domain, true
			}
		}
	}
	return "", "", false
}

func policyScopes(accountID string) []string {
	if accountID == "" {
		return []string{""}
	}
	return []string{accountID, ""}
}

func isVerifiedBuiltinBrowserPreset(source string, domains []string) bool {
	trimmed := strings.TrimSpace(source)
	if !strings.HasPrefix(trimmed, SourceBuiltinPrefix) {
		return false
	}
	presetID := strings.TrimPrefix(trimmed, SourceBuiltinPrefix)
	preset, ok := LookupBrowserPreset(presetID)
	if !ok {
		return false
	}
	expectedDomain := normalizeDomain(preset.DefaultURL)
	if expectedDomain == "" {
		return len(domains) == 0
	}
	for _, d := range domains {
		if d != expectedDomain {
			return false
		}
	}
	return true
}

func collectNormalizedDomains(primary string, extra []string) []string {
	var out []string
	if d := normalizeDomain(primary); d != "" {
		out = append(out, d)
	}
	for _, raw := range extra {
		if d := normalizeDomain(raw); d != "" && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}

func firstSliceValue(vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	return vals[0]
}

func domainCandidateSuffixes(target string) []string {
	if target == "" {
		return nil
	}
	parts := strings.Split(target, ".")
	if len(parts) < 2 {
		return []string{target}
	}
	out := make([]string, 0, len(parts)-1)
	for i := 0; i <= len(parts)-2; i++ {
		out = append(out, strings.Join(parts[i:], "."))
	}
	return out
}

func headerNameForSecret(secretName string) string {
	upper := strings.ToUpper(strings.TrimSpace(secretName))
	switch {
	case strings.HasSuffix(upper, "_TOKEN"):
		return "Authorization"
	case strings.HasSuffix(upper, "_API_KEY"):
		return "X-Api-Key"
	default:
		return "X-" + strings.ReplaceAll(strings.ToLower(upper), "_", "-")
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
