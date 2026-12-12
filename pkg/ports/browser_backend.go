package ports

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Browser-domain sentinel errors returned by BrowserBackend, BrowserSession,
// BrowserRouter, and browser repository implementations.
// Implementations MUST NOT include plaintext secrets or unconsented tab titles/URLs in error strings.
var (
	// ErrBrowserBackendDisabled is returned when a browser backend is disabled by org policy or local opt-in flag.
	ErrBrowserBackendDisabled = errors.New("ports: browser backend disabled")

	// ErrHostOfflineLocalOnly is returned when a paired local hugod host is offline for a local_only or private/VPN route.
	ErrHostOfflineLocalOnly = errors.New("ports: paired host offline for local-only browser route")

	// ErrTabConsentRequired is returned by chrome-devtools-mcp when targeting a browser tab without explicit user consent.
	ErrTabConsentRequired = errors.New("ports: browser tab consent required")

	// ErrNonLoopbackDevToolsRefused is returned when a Chrome DevTools CDP endpoint is not loopback or debugging pipe.
	ErrNonLoopbackDevToolsRefused = errors.New("ports: non-loopback chrome devtools endpoint refused")

	// ErrSiteBlocked is returned when a navigation or tab attach targets a blocked sensitive site or restricted scheme.
	ErrSiteBlocked = errors.New("ports: browser site blocked by sensitive-site policy")

	// ErrBackendUnavailable is returned when a browser backend cannot be reached or is rate-limited/unhealthy.
	ErrBackendUnavailable = errors.New("ports: browser backend unavailable")

	// ErrBrowserSessionClosed is returned when operations are invoked on a BrowserSession after Close.
	ErrBrowserSessionClosed = errors.New("ports: browser session closed")

	// ErrScreenshotDisabled is returned when Screenshot is called while the routing policy sets screenshot_mode=disabled.
	ErrScreenshotDisabled = errors.New("ports: browser screenshots disabled by routing policy")

	// ErrUnknownElementRef is returned when an action references a snapshot element ref that does not exist on the page.
	ErrUnknownElementRef = errors.New("ports: unknown browser element ref")
)

// BrowserBackendKind identifies a concrete browser execution backend.
type BrowserBackendKind string

const (
	// BrowserBackendBoxChromeDP is the native Chromium CDP backend running inside a hugo-boxd companion.
	BrowserBackendBoxChromeDP BrowserBackendKind = "box-chromedp"
	// BrowserBackendPlaywrightMCP is the stateless accessibility-tree-first Playwright MCP backend (Tier 1 default).
	BrowserBackendPlaywrightMCP BrowserBackendKind = "playwright-mcp"
	// BrowserBackendPlaywrightPersistentMCP is the per-bot OS-isolated 0700 persistent Chromium profile backend (Tier 2 default).
	BrowserBackendPlaywrightPersistentMCP BrowserBackendKind = "playwright-persistent-mcp"
	// BrowserBackendChromeDevToolsMCP is the opt-in local loopback Chrome DevTools MCP backend (Tier 2 opt-in).
	BrowserBackendChromeDevToolsMCP BrowserBackendKind = "chrome-devtools-mcp"
	// BrowserBackendBrowserbaseMCP is the managed cloud Browserbase MCP backend (Tier 3).
	BrowserBackendBrowserbaseMCP BrowserBackendKind = "browserbase-mcp"
	// BrowserBackendKernelMCP is the managed cloud Kernel MCP backend (Tier 3).
	BrowserBackendKernelMCP BrowserBackendKind = "kernel-mcp"
	// BrowserBackendCustomMCP is the generic remote Streamable-HTTP Browser MCP / authenticated CDP escape hatch (Tier 3).
	BrowserBackendCustomMCP BrowserBackendKind = "custom-mcp-browser"
)

// AllBrowserBackendKinds returns all valid BrowserBackendKind values in canonical tier order.
func AllBrowserBackendKinds() []BrowserBackendKind {
	return []BrowserBackendKind{
		BrowserBackendBoxChromeDP,
		BrowserBackendPlaywrightMCP,
		BrowserBackendPlaywrightPersistentMCP,
		BrowserBackendChromeDevToolsMCP,
		BrowserBackendBrowserbaseMCP,
		BrowserBackendKernelMCP,
		BrowserBackendCustomMCP,
	}
}

// Valid reports whether k is a known BrowserBackendKind.
func (k BrowserBackendKind) Valid() bool {
	switch k {
	case BrowserBackendBoxChromeDP,
		BrowserBackendPlaywrightMCP,
		BrowserBackendPlaywrightPersistentMCP,
		BrowserBackendChromeDevToolsMCP,
		BrowserBackendBrowserbaseMCP,
		BrowserBackendKernelMCP,
		BrowserBackendCustomMCP:
		return true
	default:
		return false
	}
}

// DefaultTier returns the canonical BrowserTier for k.
func (k BrowserBackendKind) DefaultTier() BrowserTier {
	switch k {
	case BrowserBackendBoxChromeDP, BrowserBackendPlaywrightMCP:
		return BrowserTierStateless
	case BrowserBackendPlaywrightPersistentMCP, BrowserBackendChromeDevToolsMCP:
		return BrowserTierLocalPortal
	case BrowserBackendBrowserbaseMCP, BrowserBackendKernelMCP, BrowserBackendCustomMCP:
		return BrowserTierCloudStealth
	default:
		return ""
	}
}

// DefaultRunsOn returns the default execution placement for k.
func (k BrowserBackendKind) DefaultRunsOn() BrowserRunsOn {
	switch k {
	case BrowserBackendBoxChromeDP:
		return BrowserRunsOnComputer
	case BrowserBackendPlaywrightMCP:
		return BrowserRunsOnComputer
	case BrowserBackendPlaywrightPersistentMCP, BrowserBackendChromeDevToolsMCP:
		return BrowserRunsOnHost
	case BrowserBackendBrowserbaseMCP, BrowserBackendKernelMCP, BrowserBackendCustomMCP:
		return BrowserRunsOnGateway
	default:
		return ""
	}
}

// DefaultHandoffMode returns the canonical human sign-in handoff mode for k.
func (k BrowserBackendKind) DefaultHandoffMode() LiveViewHandoffMode {
	switch k {
	case BrowserBackendBoxChromeDP, BrowserBackendPlaywrightMCP:
		return LiveViewModeBoxScreencast
	case BrowserBackendPlaywrightPersistentMCP, BrowserBackendChromeDevToolsMCP:
		return LiveViewModeLocalHostWindow
	case BrowserBackendBrowserbaseMCP, BrowserBackendKernelMCP, BrowserBackendCustomMCP:
		return LiveViewModeProviderLiveView
	default:
		return ""
	}
}

// BrowserTier classifies browser workloads across the 3-tier Browser MCP stack (D-045).
type BrowserTier string

const (
	// BrowserTierStateless is Tier 1: generic research and public scraping with ephemeral contexts.
	BrowserTierStateless BrowserTier = "tier1_stateless"
	// BrowserTierLocalPortal is Tier 2: logged-in personal and corporate VPN/SSO portals on paired local hugod.
	BrowserTierLocalPortal BrowserTier = "tier2_local_portal"
	// BrowserTierCloudStealth is Tier 3: unattended 24/7 cloud companion bots on strict sites.
	BrowserTierCloudStealth BrowserTier = "tier3_cloud_stealth"
)

// Valid reports whether t is a known BrowserTier.
func (t BrowserTier) Valid() bool {
	switch t {
	case BrowserTierStateless, BrowserTierLocalPortal, BrowserTierCloudStealth:
		return true
	default:
		return false
	}
}

// BrowserRunsOn specifies where a browser backend executes.
type BrowserRunsOn string

const (
	// BrowserRunsOnHost executes on the user's paired local hugod device.
	BrowserRunsOnHost BrowserRunsOn = "host"
	// BrowserRunsOnComputer executes inside a cloud companion hugo-boxd machine.
	BrowserRunsOnComputer BrowserRunsOn = "computer"
	// BrowserRunsOnCloud connects directly over HTTPS from hugod/hugo-boxd to a managed cloud browser provider.
	BrowserRunsOnCloud BrowserRunsOn = "cloud"
	// BrowserRunsOnGateway proxies managed cloud browser traffic through the hugo-cloud MCP Gateway.
	BrowserRunsOnGateway BrowserRunsOn = "gateway"
)

// Valid reports whether r is a known BrowserRunsOn value.
func (r BrowserRunsOn) Valid() bool {
	switch r {
	case BrowserRunsOnHost, BrowserRunsOnComputer, BrowserRunsOnCloud, BrowserRunsOnGateway:
		return true
	default:
		return false
	}
}

// BrowserRoutingMode controls how BrowserRouter selects a tier and backend for a request.
type BrowserRoutingMode string

const (
	// BrowserRoutingModeAuto automatically selects the appropriate tier based on URL and placement.
	BrowserRoutingModeAuto BrowserRoutingMode = "auto"
	// BrowserRoutingModeLocalOnly pins execution strictly to paired local hugod backends; never downgrades to cloud.
	BrowserRoutingModeLocalOnly BrowserRoutingMode = "local_only"
	// BrowserRoutingModeCloudStateless routes to stateless Tier 1 backends (playwright-mcp / box-chromedp).
	BrowserRoutingModeCloudStateless BrowserRoutingMode = "cloud_stateless"
	// BrowserRoutingModeCloudStealth routes to managed Tier 3 cloud stealth backends with ordered failover.
	BrowserRoutingModeCloudStealth BrowserRoutingMode = "cloud_stealth"
)

// Valid reports whether m is a known BrowserRoutingMode.
func (m BrowserRoutingMode) Valid() bool {
	switch m {
	case BrowserRoutingModeAuto,
		BrowserRoutingModeLocalOnly,
		BrowserRoutingModeCloudStateless,
		BrowserRoutingModeCloudStealth:
		return true
	default:
		return false
	}
}

// BrowserOfflineFallback defines what happens when a route requires a paired local host that is offline.
type BrowserOfflineFallback string

const (
	// BrowserOfflineQueueAndNotify parks the task and notifies the user until their host returns online.
	BrowserOfflineQueueAndNotify BrowserOfflineFallback = "queue_and_notify"
	// BrowserOfflineFailHostOffline fails immediately with ErrHostOfflineLocalOnly.
	BrowserOfflineFailHostOffline BrowserOfflineFallback = "fail_host_offline"
	// BrowserOfflineFallbackCloudStealth fails over to Tier 3 cloud stealth (forbidden on local_only and private/VPN rules).
	BrowserOfflineFallbackCloudStealth BrowserOfflineFallback = "fallback_cloud_stealth"
)

// Valid reports whether f is a known BrowserOfflineFallback.
func (f BrowserOfflineFallback) Valid() bool {
	switch f {
	case BrowserOfflineQueueAndNotify,
		BrowserOfflineFailHostOffline,
		BrowserOfflineFallbackCloudStealth:
		return true
	default:
		return false
	}
}

// BrowserScreenshotMode controls when browser_screenshot is permitted.
type BrowserScreenshotMode string

const (
	// BrowserScreenshotOnDemand allows screenshots only when explicitly requested (capped in context).
	BrowserScreenshotOnDemand BrowserScreenshotMode = "on_demand"
	// BrowserScreenshotDisabled forbids screenshots and directs the model to use accessibility snapshots.
	BrowserScreenshotDisabled BrowserScreenshotMode = "disabled"
	// BrowserScreenshotAlways permits automatic screenshot capture alongside snapshots.
	BrowserScreenshotAlways BrowserScreenshotMode = "always"
)

// Valid reports whether m is a known BrowserScreenshotMode.
func (m BrowserScreenshotMode) Valid() bool {
	switch m {
	case BrowserScreenshotOnDemand, BrowserScreenshotDisabled, BrowserScreenshotAlways:
		return true
	default:
		return false
	}
}

// BrowserCredentialSource identifies where a browser backend obtains its provider credentials.
type BrowserCredentialSource string

const (
	// BrowserCredentialNone indicates the backend requires no external provider credentials.
	BrowserCredentialNone BrowserCredentialSource = "none"
	// BrowserCredentialPlatformSecret resolves credentials from org/platform ports.Secrets.
	BrowserCredentialPlatformSecret BrowserCredentialSource = "platform_secret"
	// BrowserCredentialBYOK resolves tenant KMS-encrypted bring-your-own-key credentials.
	BrowserCredentialBYOK BrowserCredentialSource = "byok"
	// BrowserCredentialVaultRef resolves credentials via a Login/Credential Vault reference.
	BrowserCredentialVaultRef BrowserCredentialSource = "vault_ref"
)

// Valid reports whether s is a known BrowserCredentialSource.
func (s BrowserCredentialSource) Valid() bool {
	switch s {
	case BrowserCredentialNone,
		BrowserCredentialPlatformSecret,
		BrowserCredentialBYOK,
		BrowserCredentialVaultRef:
		return true
	default:
		return false
	}
}

// BrowserBackendHealthState describes the last probed health status of a browser backend.
type BrowserBackendHealthState string

const (
	BrowserHealthUnknown   BrowserBackendHealthState = "unknown"
	BrowserHealthHealthy   BrowserBackendHealthState = "healthy"
	BrowserHealthDegraded  BrowserBackendHealthState = "degraded"
	BrowserHealthUnhealthy BrowserBackendHealthState = "unhealthy"
	BrowserHealthDisabled  BrowserBackendHealthState = "disabled"
)

// Valid reports whether s is a known BrowserBackendHealthState.
func (s BrowserBackendHealthState) Valid() bool {
	switch s {
	case BrowserHealthUnknown,
		BrowserHealthHealthy,
		BrowserHealthDegraded,
		BrowserHealthUnhealthy,
		BrowserHealthDisabled:
		return true
	default:
		return false
	}
}

// BrowserSessionState describes the persisted lifecycle state of a browser session.
type BrowserSessionState string

const (
	BrowserSessionActive        BrowserSessionState = "active"
	BrowserSessionWaitingSignIn BrowserSessionState = "waiting_signin"
	BrowserSessionClosed        BrowserSessionState = "closed"
	BrowserSessionFailed        BrowserSessionState = "failed"
)

// LiveViewHandoffMode identifies how a human takes over a browser session in S07 Live computer (D-047).
type LiveViewHandoffMode string

const (
	// LiveViewModeBoxScreencast streams CDP screencast/VNC from hugo-boxd.
	LiveViewModeBoxScreencast LiveViewHandoffMode = "box_screencast"
	// LiveViewModeProviderLiveView embeds a short-lived signed provider Live View URL (Browserbase / Kernel).
	LiveViewModeProviderLiveView LiveViewHandoffMode = "provider_live_view"
	// LiveViewModeLocalHostWindow prompts the user in a local browser window on paired hugod.
	LiveViewModeLocalHostWindow LiveViewHandoffMode = "local_host_window"
)

// Valid reports whether m is a known LiveViewHandoffMode.
func (m LiveViewHandoffMode) Valid() bool {
	switch m {
	case LiveViewModeBoxScreencast, LiveViewModeProviderLiveView, LiveViewModeLocalHostWindow:
		return true
	default:
		return false
	}
}

// BrowserBackendCapabilities describes static runtime features and security constraints of a BrowserBackend.
type BrowserBackendCapabilities struct {
	Kind               BrowserBackendKind  `json:"kind"`
	Tier               BrowserTier         `json:"tier"`
	SupportedRunsOn    []BrowserRunsOn     `json:"supported_runs_on,omitempty"`
	AccessibilityTree  bool                `json:"accessibility_tree"`
	PersistentContext  bool                `json:"persistent_context"`
	StickyProxy        bool                `json:"sticky_proxy"`
	StealthProfile     bool                `json:"stealth_profile"`
	SupportsLiveView   bool                `json:"supports_live_view"`
	DefaultHandoffMode LiveViewHandoffMode `json:"default_handoff_mode"`
	RequiresLocalOptIn bool                `json:"requires_local_opt_in"`
	LoopbackOnly       bool                `json:"loopback_only"`
}

// BrowserBackendHealth reports the result of a backend health probe.
type BrowserBackendHealth struct {
	Kind      BrowserBackendKind        `json:"kind"`
	State     BrowserBackendHealthState `json:"state"`
	LatencyMS int64                     `json:"latency_ms,omitempty"`
	CheckedAt time.Time                 `json:"checked_at"`
	// Message carries non-secret diagnostic text only.
	Message string `json:"message,omitempty"`
}

// LiveViewHandoff describes how S07 Live computer hands a browser session to a human for sign-in/MFA.
type LiveViewHandoff struct {
	Mode            LiveViewHandoffMode `json:"mode"`
	URL             string              `json:"url,omitempty"`
	ExpiresAt       time.Time           `json:"expires_at,omitempty"`
	BackendKind     BrowserBackendKind  `json:"backend_kind"`
	RemoteSessionID string              `json:"remote_session_id,omitempty"`
	RemoteContextID string              `json:"remote_context_id,omitempty"`
}

// BrowserOpenRequest configures opening a BrowserSession on a BrowserBackend.
// It intentionally contains no plaintext provider API keys or user credentials.
type BrowserOpenRequest struct {
	AccountID         string                `json:"account_id,omitempty"`
	BotID             string                `json:"bot_id,omitempty"`
	RunID             string                `json:"run_id,omitempty"`
	BackendID         string                `json:"backend_id,omitempty"`
	SiteOrigin        string                `json:"site_origin,omitempty"`
	EndpointURL       string                `json:"endpoint_url,omitempty"`
	ProfileDir        string                `json:"profile_dir,omitempty"`
	RemoteContextID   string                `json:"remote_context_id,omitempty"`
	StickyProxy       bool                  `json:"sticky_proxy,omitempty"`
	ProxyCountry      string                `json:"proxy_country,omitempty"`
	PersistentContext bool                  `json:"persistent_context,omitempty"`
	SnapshotFirst     bool                  `json:"snapshot_first,omitempty"`
	ScreenshotMode    BrowserScreenshotMode `json:"screenshot_mode,omitempty"`
	OriginAllowlist   []string              `json:"origin_allowlist,omitempty"`
	TabAllowlist      []string              `json:"tab_allowlist,omitempty"`
	LocalOptInEnabled bool                  `json:"local_opt_in_enabled,omitempty"`
}

// BrowserPageInfo identifies the active page of a BrowserSession.
type BrowserPageInfo struct {
	URL    string `json:"url"`
	Origin string `json:"origin,omitempty"`
	Title  string `json:"title,omitempty"`
	TabID  string `json:"tab_id,omitempty"`
}

// BrowserNode is one element in HUGO's canonical normalized accessibility tree.
type BrowserNode struct {
	Ref       string        `json:"ref"`
	Role      string        `json:"role"`
	Name      string        `json:"name,omitempty"`
	Value     string        `json:"value,omitempty"`
	InputType string        `json:"input_type,omitempty"`
	Sensitive bool          `json:"sensitive,omitempty"`
	Disabled  bool          `json:"disabled,omitempty"`
	Checked   *bool         `json:"checked,omitempty"`
	Children  []BrowserNode `json:"children,omitempty"`
}

// BrowserSnapshot is a normalized accessibility-tree snapshot returned by BrowserSession.Snapshot.
type BrowserSnapshot struct {
	Page        BrowserPageInfo    `json:"page"`
	BackendKind BrowserBackendKind `json:"backend_kind"`
	Tier        BrowserTier        `json:"tier"`
	Nodes       []BrowserNode      `json:"nodes,omitempty"`
	// Tainted is always true on page reads so the policy layer taints the run (F2, D-047).
	Tainted    bool      `json:"tainted"`
	CapturedAt time.Time `json:"captured_at"`
}

// BrowserSnapshotOpts tunes accessibility-tree snapshot capture.
type BrowserSnapshotOpts struct {
	IncludeHidden bool `json:"include_hidden,omitempty"`
	MaxNodes      int  `json:"max_nodes,omitempty"`
}

// BrowserNavigateOpts configures BrowserSession.Navigate.
type BrowserNavigateOpts struct {
	WaitUntil string        `json:"wait_until,omitempty"`
	Timeout   time.Duration `json:"timeout,omitempty"`
}

// BrowserClickOpts configures BrowserSession.Click.
type BrowserClickOpts struct {
	Button      string `json:"button,omitempty"`
	DoubleClick bool   `json:"double_click,omitempty"`
}

// BrowserTypeOpts configures BrowserSession.Type.
type BrowserTypeOpts struct {
	ClearFirst bool `json:"clear_first,omitempty"`
	Submit     bool `json:"submit,omitempty"`
	// Secret indicates text came from a daemon-side secret/vault resolution and must never be echoed.
	Secret bool `json:"secret,omitempty"`
}

// BrowserExtractRequest specifies structured text extraction from the active page.
type BrowserExtractRequest struct {
	Ref      string `json:"ref,omitempty"`
	Selector string `json:"selector,omitempty"`
	Mode     string `json:"mode,omitempty"`
}

// BrowserExtractResult holds untrusted extracted text from the active page.
type BrowserExtractResult struct {
	Page    BrowserPageInfo `json:"page"`
	Text    string          `json:"text"`
	Tainted bool            `json:"tainted"`
}

// BrowserScreenshotOpts configures BrowserSession.Screenshot.
type BrowserScreenshotOpts struct {
	FullPage bool   `json:"full_page,omitempty"`
	Ref      string `json:"ref,omitempty"`
	Format   string `json:"format,omitempty"`
}

// BrowserScreenshot holds an on-demand screenshot image.
type BrowserScreenshot struct {
	Data     []byte `json:"data,omitempty"`
	MIMEType string `json:"mime_type"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
	Tainted  bool   `json:"tainted"`
}

// BrowserWaitOpts configures BrowserSession.Wait.
type BrowserWaitOpts struct {
	Ref      string        `json:"ref,omitempty"`
	Selector string        `json:"selector,omitempty"`
	Text     string        `json:"text,omitempty"`
	Timeout  time.Duration `json:"timeout,omitempty"`
}

// BrowserTab describes a single visible/consented tab in a BrowserSession.
type BrowserTab struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Origin string `json:"origin,omitempty"`
	Title  string `json:"title,omitempty"`
	Active bool   `json:"active,omitempty"`
}

// BrowserUploadRequest specifies local file paths to attach to a file input ref.
type BrowserUploadRequest struct {
	Ref   string   `json:"ref"`
	Paths []string `json:"paths"`
}

// BrowserDownloadRequest specifies an element ref to trigger a download and its destination path.
type BrowserDownloadRequest struct {
	Ref      string `json:"ref"`
	DestPath string `json:"dest_path,omitempty"`
}

// BrowserDownloadResult describes a completed browser file download.
type BrowserDownloadResult struct {
	Filename string `json:"filename"`
	Path     string `json:"path"`
	Size     int64  `json:"size"`
	MIMEType string `json:"mime_type,omitempty"`
}

// BrowserBackend is the vendor-free port implemented by every HUGO browser adapter
// (box-chromedp, playwright-mcp, playwright-persistent-mcp, chrome-devtools-mcp,
// browserbase-mcp, kernel-mcp, custom-mcp-browser).
type BrowserBackend interface {
	// Kind returns the stable backend kind identifier.
	Kind() BrowserBackendKind
	// Capabilities returns static capabilities and security constraints for this backend.
	Capabilities() BrowserBackendCapabilities
	// Open establishes a new or resumed BrowserSession for req.
	Open(ctx context.Context, req BrowserOpenRequest) (BrowserSession, error)
	// Health probes backend availability without mutating active sessions.
	Health(ctx context.Context) (BrowserBackendHealth, error)
	// Close releases backend-level resources cleanly and is idempotent.
	Close() error
}

// BrowserSession is a normalized, accessibility-tree-first browser session returned by BrowserBackend.Open.
type BrowserSession interface {
	// ID returns the HUGO-local session identifier.
	ID() string
	// BackendKind returns the kind of backend backing this session.
	BackendKind() BrowserBackendKind
	// RemoteSessionID returns the provider session identifier, if any.
	RemoteSessionID() string
	// RemoteContextID returns the persistent remote context identifier, if any.
	RemoteContextID() string
	// Navigate loads rawURL in the active tab, enforcing sensitive-site and origin policies.
	Navigate(ctx context.Context, rawURL string, opts BrowserNavigateOpts) (BrowserPageInfo, error)
	// Snapshot captures a normalized accessibility tree with stable refs, sensitive-field redaction, and Tainted=true.
	Snapshot(ctx context.Context, opts BrowserSnapshotOpts) (BrowserSnapshot, error)
	// Click clicks the element identified by ref.
	Click(ctx context.Context, ref string, opts BrowserClickOpts) error
	// Type enters text into the element identified by ref without echoing secret inputs.
	Type(ctx context.Context, ref string, text string, opts BrowserTypeOpts) error
	// Select chooses one or more option values on the select element identified by ref.
	Select(ctx context.Context, ref string, values []string) error
	// Press dispatches a keyboard key press (e.g. "Enter", "Escape", "Tab").
	Press(ctx context.Context, key string) error
	// Extract extracts untrusted text from the active page or ref.
	Extract(ctx context.Context, req BrowserExtractRequest) (BrowserExtractResult, error)
	// Screenshot captures an on-demand screenshot unless disabled by policy.
	Screenshot(ctx context.Context, opts BrowserScreenshotOpts) (BrowserScreenshot, error)
	// Wait blocks until the target ref, selector, or text is present or the context/timeout expires.
	Wait(ctx context.Context, opts BrowserWaitOpts) error
	// Tabs returns only visible/consented tabs; unconsented personal tabs MUST never be returned.
	Tabs(ctx context.Context) ([]BrowserTab, error)
	// Upload attaches files to the file-input element identified by ref.
	Upload(ctx context.Context, req BrowserUploadRequest) error
	// Download triggers and saves a download from the element identified by ref.
	Download(ctx context.Context, req BrowserDownloadRequest) (BrowserDownloadResult, error)
	// LiveView returns the human sign-in takeover handoff descriptor for S07 Live computer.
	LiveView(ctx context.Context) (LiveViewHandoff, error)
	// Close terminates the session and is idempotent.
	Close() error
}

// BrowserBackendConfig is the non-secret tenant DTO for a configured browser backend (browser_backends).
// Plaintext provider API keys are never stored in or returned by this DTO.
type BrowserBackendConfig struct {
	ID               string                    `json:"id"`
	AccountID        string                    `json:"account_id"`
	Name             string                    `json:"name"`
	Kind             BrowserBackendKind        `json:"kind"`
	RunsOn           BrowserRunsOn             `json:"runs_on"`
	Enabled          bool                      `json:"enabled"`
	EndpointURL      string                    `json:"endpoint_url,omitempty"`
	Config           map[string]any            `json:"config,omitempty"`
	CredentialSource BrowserCredentialSource   `json:"credential_source"`
	SecretRef        string                    `json:"secret_ref,omitempty"`
	HasSecret        bool                      `json:"has_secret"`
	Health           BrowserBackendHealthState `json:"health"`
	LastProbedAt     *time.Time                `json:"last_probed_at,omitempty"`
	Version          int64                     `json:"version"`
	CreatedAt        time.Time                 `json:"created_at"`
	UpdatedAt        time.Time                 `json:"updated_at"`
}

// BrowserRoutingPolicy is the org-default (BotID == "") or per-bot browser routing policy (browser_routing_policies).
type BrowserRoutingPolicy struct {
	ID              string                 `json:"id"`
	AccountID       string                 `json:"account_id"`
	BotID           string                 `json:"bot_id,omitempty"`
	Mode            BrowserRoutingMode     `json:"mode"`
	BackendOrder    []BrowserBackendKind   `json:"backend_order,omitempty"`
	OfflineFallback BrowserOfflineFallback `json:"offline_fallback"`
	SnapshotFirst   bool                   `json:"snapshot_first"`
	ScreenshotMode  BrowserScreenshotMode  `json:"screenshot_mode"`
	Version         int64                  `json:"version"`
	UpdatedAt       time.Time              `json:"updated_at"`
}

// BrowserRoutingRule is an ordered domain-pattern routing rule attached to a BrowserRoutingPolicy (browser_routing_rules).
type BrowserRoutingRule struct {
	ID                string                 `json:"id"`
	AccountID         string                 `json:"account_id"`
	PolicyID          string                 `json:"policy_id"`
	Priority          int                    `json:"priority"`
	DomainPattern     string                 `json:"domain_pattern"`
	Mode              BrowserRoutingMode     `json:"mode"`
	BackendOrder      []BrowserBackendKind   `json:"backend_order,omitempty"`
	OfflineFallback   BrowserOfflineFallback `json:"offline_fallback"`
	StickyProxy       bool                   `json:"sticky_proxy"`
	ProxyCountry      string                 `json:"proxy_country,omitempty"`
	PersistentContext bool                   `json:"persistent_context"`
	Locked            bool                   `json:"locked"`
	CreatedAt         time.Time              `json:"created_at"`
}

// RouteRequest supplies the inputs evaluated by BrowserRouter.Resolve and Preview.
type RouteRequest struct {
	AccountID        string             `json:"account_id,omitempty"`
	BotID            string             `json:"bot_id,omitempty"`
	URL              string             `json:"url"`
	RunOrigin        string             `json:"run_origin,omitempty"`
	Placement        string             `json:"placement,omitempty"`
	HostOnline       bool               `json:"host_online"`
	PreferredBackend BrowserBackendKind `json:"preferred_backend,omitempty"`
}

// RouteDecision is the deterministic routing outcome returned by BrowserRouter.
type RouteDecision struct {
	Tier              BrowserTier            `json:"tier"`
	Mode              BrowserRoutingMode     `json:"mode"`
	BackendKind       BrowserBackendKind     `json:"backend_kind"`
	BackendID         string                 `json:"backend_id,omitempty"`
	FallbackOrder     []BrowserBackendKind   `json:"fallback_order,omitempty"`
	RunsOn            BrowserRunsOn          `json:"runs_on"`
	OfflineAction     BrowserOfflineFallback `json:"offline_action,omitempty"`
	MatchedRuleID     string                 `json:"matched_rule_id,omitempty"`
	MatchedScope      string                 `json:"matched_scope,omitempty"`
	Locked            bool                   `json:"locked,omitempty"`
	SnapshotFirst     bool                   `json:"snapshot_first"`
	ScreenshotMode    BrowserScreenshotMode  `json:"screenshot_mode"`
	StickyProxy       bool                   `json:"sticky_proxy,omitempty"`
	ProxyCountry      string                 `json:"proxy_country,omitempty"`
	PersistentContext bool                   `json:"persistent_context,omitempty"`
	Reason            string                 `json:"reason,omitempty"`
}

// BrowserRouter resolves which tier, backend, failover order, and offline action govern a browser request.
type BrowserRouter interface {
	// Resolve evaluates hierarchical org/bot/domain policies and enforces offline-host invariants.
	Resolve(ctx context.Context, req RouteRequest) (RouteDecision, error)
	// Preview evaluates routing without mutating state or returning runtime errors for offline queue actions.
	Preview(ctx context.Context, req RouteRequest) (RouteDecision, error)
}

// BrowserBackendConfigRepo persists tenant-scoped BrowserBackendConfig records and KMS-encrypted BYOK ciphertexts.
// Implementations MUST enforce RequireAccount(ctx), return ErrNotFound across tenants, and never return plaintext secrets in DTO reads.
type BrowserBackendConfigRepo interface {
	VersionedRepo[BrowserBackendConfig]
	// ListByKind returns all backend configs of the given kind for the caller's account.
	ListByKind(ctx context.Context, kind BrowserBackendKind) ([]BrowserBackendConfig, error)
	// SetEncryptedSecret stores KMS-encrypted BYOK ciphertext for a backend in the caller's account.
	SetEncryptedSecret(ctx context.Context, id string, ciphertext []byte) error
	// GetEncryptedSecret returns the stored KMS-encrypted ciphertext for a backend in the caller's account.
	GetEncryptedSecret(ctx context.Context, id string) ([]byte, error)
}

// BrowserRoutingRepo persists tenant-scoped org/bot BrowserRoutingPolicy records and ordered BrowserRoutingRule lists.
// Implementations MUST enforce RequireAccount(ctx), validate policies/rules, and return ErrNotFound across tenants.
type BrowserRoutingRepo interface {
	// GetOrgPolicy returns the org-default routing policy for the caller's account.
	GetOrgPolicy(ctx context.Context) (BrowserRoutingPolicy, error)
	// PutOrgPolicy upserts the org-default routing policy with optimistic version checking.
	PutOrgPolicy(ctx context.Context, policy BrowserRoutingPolicy, baseVersion int64) error
	// GetBotPolicy returns the per-bot override routing policy for botID in the caller's account.
	GetBotPolicy(ctx context.Context, botID string) (BrowserRoutingPolicy, error)
	// PutBotPolicy upserts the per-bot override routing policy with optimistic version checking.
	PutBotPolicy(ctx context.Context, policy BrowserRoutingPolicy, baseVersion int64) error
	// DeleteBotPolicy removes the per-bot override routing policy for botID in the caller's account.
	DeleteBotPolicy(ctx context.Context, botID string) error
	// ListRules returns all rules attached to policyID in ascending priority order.
	ListRules(ctx context.Context, policyID string) ([]BrowserRoutingRule, error)
	// ReplaceRules atomically replaces all rules attached to policyID after validating each rule.
	ReplaceRules(ctx context.Context, policyID string, rules []BrowserRoutingRule) error
}

// ValidateBrowserRoutingPolicy validates policy enums and the D-046 local_only non-downgrade invariant.
func ValidateBrowserRoutingPolicy(p BrowserRoutingPolicy) error {
	if !p.Mode.Valid() {
		return fmt.Errorf("%w: invalid browser routing mode %q", ErrInvalidInput, p.Mode)
	}
	if !p.OfflineFallback.Valid() {
		return fmt.Errorf("%w: invalid browser offline fallback %q", ErrInvalidInput, p.OfflineFallback)
	}
	if p.ScreenshotMode != "" && !p.ScreenshotMode.Valid() {
		return fmt.Errorf("%w: invalid browser screenshot mode %q", ErrInvalidInput, p.ScreenshotMode)
	}
	for _, kind := range p.BackendOrder {
		if !kind.Valid() {
			return fmt.Errorf("%w: invalid browser backend kind %q", ErrInvalidInput, kind)
		}
	}
	if p.Mode == BrowserRoutingModeLocalOnly && p.OfflineFallback == BrowserOfflineFallbackCloudStealth {
		return fmt.Errorf("%w: local_only policy cannot use fallback_cloud_stealth", ErrInvalidInput)
	}
	return nil
}

// ValidateBrowserRoutingRule validates a domain routing rule and enforces the D-046 non-downgrade invariant.
func ValidateBrowserRoutingRule(r BrowserRoutingRule) error {
	pattern := strings.TrimSpace(r.DomainPattern)
	if pattern == "" {
		return fmt.Errorf("%w: domain_pattern is required", ErrInvalidInput)
	}
	if !r.Mode.Valid() {
		return fmt.Errorf("%w: invalid browser routing mode %q", ErrInvalidInput, r.Mode)
	}
	if !r.OfflineFallback.Valid() {
		return fmt.Errorf("%w: invalid browser offline fallback %q", ErrInvalidInput, r.OfflineFallback)
	}
	for _, kind := range r.BackendOrder {
		if !kind.Valid() {
			return fmt.Errorf("%w: invalid browser backend kind %q", ErrInvalidInput, kind)
		}
	}
	if r.Mode == BrowserRoutingModeLocalOnly && r.OfflineFallback == BrowserOfflineFallbackCloudStealth {
		return fmt.Errorf("%w: local_only rule cannot use fallback_cloud_stealth", ErrInvalidInput)
	}
	if IsPrivateOrLocalDomainPattern(pattern) && r.OfflineFallback == BrowserOfflineFallbackCloudStealth {
		return fmt.Errorf("%w: private or local domain pattern cannot use fallback_cloud_stealth", ErrInvalidInput)
	}
	return nil
}

// ValidateBrowserBackendConfig validates non-secret configuration fields for a BrowserBackendConfig.
func ValidateBrowserBackendConfig(c BrowserBackendConfig) error {
	if strings.TrimSpace(c.Name) == "" {
		return fmt.Errorf("%w: backend name is required", ErrInvalidInput)
	}
	if !c.Kind.Valid() {
		return fmt.Errorf("%w: invalid browser backend kind %q", ErrInvalidInput, c.Kind)
	}
	if !c.RunsOn.Valid() {
		return fmt.Errorf("%w: invalid runs_on %q", ErrInvalidInput, c.RunsOn)
	}
	if c.CredentialSource != "" && !c.CredentialSource.Valid() {
		return fmt.Errorf("%w: invalid credential_source %q", ErrInvalidInput, c.CredentialSource)
	}
	if c.Health != "" && !c.Health.Valid() {
		return fmt.Errorf("%w: invalid health state %q", ErrInvalidInput, c.Health)
	}
	if c.Kind == BrowserBackendChromeDevToolsMCP {
		if c.RunsOn != BrowserRunsOnHost {
			return fmt.Errorf("%w: chrome-devtools-mcp must run on host", ErrInvalidInput)
		}
		if err := ValidateLoopbackDevToolsEndpoint(c.EndpointURL); err != nil {
			return err
		}
	}
	return nil
}

// ValidateLoopbackDevToolsEndpoint enforces D-047: chrome-devtools-mcp may only bind
// loopback (127.0.0.1, ::1, localhost) or --remote-debugging-pipe.
func ValidateLoopbackDevToolsEndpoint(endpoint string) error {
	trimmed := strings.TrimSpace(endpoint)
	if trimmed == "" || trimmed == "pipe" || trimmed == "--remote-debugging-pipe" {
		return nil
	}
	var host string
	if strings.Contains(trimmed, "://") {
		u, err := url.Parse(trimmed)
		if err != nil {
			return ErrNonLoopbackDevToolsRefused
		}
		host = u.Hostname()
	} else {
		h, _, err := net.SplitHostPort(trimmed)
		if err != nil {
			host = strings.Trim(trimmed, "[]")
		} else {
			host = h
		}
	}
	host = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if host == "" {
		return ErrNonLoopbackDevToolsRefused
	}
	if host == "localhost" {
		return nil
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !addr.IsLoopback() {
		return ErrNonLoopbackDevToolsRefused
	}
	return nil
}

// IsPrivateOrLocalHost reports whether host is localhost, RFC 1918, loopback, link-local,
// IPv6 ULA, or a local/internal/corporate-VPN suffix (.local, .internal, .lan, .corp.*).
func IsPrivateOrLocalHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	h = strings.Trim(h, "[]")
	if h == "" {
		return false
	}
	if h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") ||
		strings.HasSuffix(h, ".lan") ||
		strings.HasSuffix(h, ".home.arpa") ||
		strings.Contains(h, ".corp.") ||
		strings.HasPrefix(h, "corp.") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	return addr.IsLoopback() || addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() || addr.IsUnspecified()
}

// IsPrivateOrLocalURL reports whether rawURL targets a private, loopback, or local/VPN host.
func IsPrivateOrLocalURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	return IsPrivateOrLocalHost(u.Hostname())
}

// IsPrivateOrLocalDomainPattern reports whether a domain-pattern rule targets a private,
// loopback, .local, .internal, or corporate-VPN host pattern.
func IsPrivateOrLocalDomainPattern(pattern string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	if idx := strings.Index(p, "://"); idx >= 0 {
		p = p[idx+3:]
	}
	if idx := strings.IndexByte(p, '/'); idx >= 0 {
		p = p[:idx]
	}
	if h, _, err := net.SplitHostPort(p); err == nil {
		p = h
	}
	p = strings.TrimPrefix(p, "*")
	if p == ".local" || p == ".internal" || p == ".lan" || p == ".home.arpa" || p == ".localhost" {
		return true
	}
	p = strings.TrimPrefix(p, ".")
	if p == "local" || p == "internal" || p == "lan" || p == "home.arpa" || p == "localhost" {
		return true
	}
	if strings.HasPrefix(p, "10.") ||
		strings.HasPrefix(p, "192.168.") ||
		strings.HasPrefix(p, "127.") ||
		strings.HasPrefix(p, "169.254.") {
		return true
	}
	if strings.HasPrefix(p, "172.") {
		parts := strings.Split(p, ".")
		if len(parts) >= 2 {
			if parts[1] == "*" {
				return true
			}
			var oct int
			if _, err := fmt.Sscanf(parts[1], "%d", &oct); err == nil && oct >= 16 && oct <= 31 {
				return true
			}
		}
	}
	return IsPrivateOrLocalHost(p)
}

var sensitiveHostSuffixes = []string{
	"1password.com",
	"bitwarden.com",
	"lastpass.com",
	"dashlane.com",
	"chase.com",
	"bankofamerica.com",
	"wellsfargo.com",
	"citibank.com",
	"capitalone.com",
	"mychart.com",
	"mychart.org",
}

// IsSensitiveBrowserURL enforces the non-overridable sensitive-site blocklist (D-047):
// restricted browser/file schemes, password managers, banking portals, and health portals.
func IsSensitiveBrowserURL(rawURL string) bool {
	trimmed := strings.TrimSpace(rawURL)
	for strings.HasPrefix(strings.ToLower(trimmed), "view-source:") {
		trimmed = strings.TrimSpace(trimmed[len("view-source:"):])
	}
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	for _, prefix := range []string{
		"chrome://",
		"chrome-extension://",
		"edge://",
		"about:",
		"file://",
		"javascript:",
		"data:",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	parseTarget := trimmed
	if !strings.Contains(parseTarget, "://") {
		parseTarget = "https://" + parseTarget
	}
	u, err := url.Parse(parseTarget)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return false
	}
	if strings.HasSuffix(host, ".bank") ||
		strings.HasPrefix(host, "bank.") ||
		strings.Contains(host, ".bank.") ||
		strings.HasPrefix(host, "mychart.") ||
		strings.Contains(host, ".mychart.") {
		return true
	}
	for _, suffix := range sensitiveHostSuffixes {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return true
		}
	}
	return false
}

// IsSensitiveBrowserNode reports whether a normalized accessibility node represents a sensitive input
// whose value must be masked in snapshots (passwords, tokens, credit cards, SSNs).
func IsSensitiveBrowserNode(n BrowserNode) bool {
	if n.Sensitive {
		return true
	}
	inputType := strings.ToLower(strings.TrimSpace(n.InputType))
	if inputType == "password" {
		return true
	}
	name := strings.ToLower(n.Name)
	for _, kw := range []string{"password", "passcode", "secret", "api key", "apikey", "token", "cvv", "cvc", "credit card", "card number", "ssn"} {
		if strings.Contains(name, kw) {
			return true
		}
	}
	return false
}

// MaskSensitiveBrowserNodes returns a deep copy of nodes with every sensitive input's Value masked to "".
func MaskSensitiveBrowserNodes(nodes []BrowserNode) []BrowserNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]BrowserNode, len(nodes))
	for i, n := range nodes {
		copied := n
		if n.Checked != nil {
			v := *n.Checked
			copied.Checked = &v
		}
		if IsSensitiveBrowserNode(copied) {
			copied.Sensitive = true
			copied.Value = ""
		}
		if len(n.Children) > 0 {
			copied.Children = MaskSensitiveBrowserNodes(n.Children)
		}
		out[i] = copied
	}
	return out
}
