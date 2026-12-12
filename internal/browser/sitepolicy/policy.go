// Package sitepolicy evaluates browser navigation, typing, tab-attach, and
// post-navigation redirect targets against HUGO's non-overridable built-in
// sensitive-site blocklist (defaults.yaml), per-bot/org allow/ask/block site
// lists, the CR-009 IntegrationRouter (digital_only / force_browser /
// digital_preferred), and the five-step policy engine (feeding action.site).
//
// Spec references:
//   - docs/spec/DESIGN.md §10.1, §10.4, §15
//   - docs/spec/DOMAIN-FLOWS.md F2, F6, F15, F28
//   - docs/spec/INTEGRATIONS.md
//   - docs/spec/DECISIONS.md D-047, D-058
package sitepolicy

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	policyengine "github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

//go:embed defaults.yaml
var defaultsYAML []byte

const (
	// ErrCodeBlockedSite is the canonical machine-readable error code returned
	// when a navigation, typing target, tab attach, or redirect lands on a
	// blocked domain or restricted scheme (BRW-SITEPOLICY AC-2).
	ErrCodeBlockedSite = "blocked_site"

	// ErrCodeDigitalOnly is returned when an integration_domain_policies rule
	// enforces digital_only and refuses browser automation (CR-009, D-058).
	ErrCodeDigitalOnly = "digital_only"

	// ErrCodePolicyDenied is returned when policy.Decide denies the action for
	// a non-site-block reason or fails closed.
	ErrCodePolicyDenied = "policy_denied"

	// ErrCodeApprovalDenied is returned when an approval card is required and
	// either missing, canceled, or denied by the human approver.
	ErrCodeApprovalDenied = "approval_denied"

	// ToolBrowserNavigate is the canonical tool name for browser navigation.
	ToolBrowserNavigate = "browser_navigate"
	// ToolBrowserType is the canonical tool name for browser typing.
	ToolBrowserType = "browser_type"
	// ToolBrowserTabAttach is the canonical tool name for attaching to a tab.
	ToolBrowserTabAttach = "browser_tab_attach"

	sitePolicyLogEvent = "brw.brw_sitepolicy"
	tracerName         = "github.com/hugo-ai/hugo/internal/browser/sitepolicy"
)

var (
	// ErrSiteBlocked aliases ports.ErrSiteBlocked so callers matching either
	// sentinel detect non-overridable sensitive-site or blocklist refusals.
	ErrSiteBlocked = ports.ErrSiteBlocked

	// ErrDigitalOnly is returned when a domain enforces digital_only and
	// refuses browser automation.
	ErrDigitalOnly = errors.New("browser sitepolicy: digital_only domain refuses browser automation")

	// ErrPolicyDenied is returned when policy.Decide denies or fails closed.
	ErrPolicyDenied = errors.New("browser sitepolicy: policy denied")

	// ErrApprovalDenied is returned when an approval card is denied or unavailable.
	ErrApprovalDenied = errors.New("browser sitepolicy: approval denied")

	// ErrInvalidDefaults is returned when a defaults.yaml document is malformed.
	ErrInvalidDefaults = errors.New("browser sitepolicy: invalid defaults yaml")

	awsIPv6IMDS      = netip.MustParseAddr("fd00:ec2::254")
	alibabaIMDS      = netip.MustParseAddr("100.100.100.200")
	oracleIMDS       = netip.MustParseAddr("192.0.0.192")
	linkLocalV4Range = netip.MustParsePrefix("169.254.0.0/16")

	cachedDefaultsOnce sync.Once
	cachedDefaults     *Defaults
	cachedDefaultsErr  error
)

// OperationKind identifies which browser site operation is being evaluated.
type OperationKind string

const (
	// OpNavigate evaluates a browser_navigate target URL.
	OpNavigate OperationKind = "navigate"
	// OpType evaluates a browser_type action on the active page URL.
	OpType OperationKind = "type"
	// OpTabAttach evaluates attaching to an existing browser tab (e.g. chrome-devtools-mcp / exttab).
	OpTabAttach OperationKind = "tab_attach"
)

// ToolName returns the canonical HUGO tool name corresponding to op.
func (op OperationKind) ToolName() string {
	switch op {
	case OpType:
		return ToolBrowserType
	case OpTabAttach:
		return ToolBrowserTabAttach
	default:
		return ToolBrowserNavigate
	}
}

// ListAction classifies how a domain matched a bot/org site list.
type ListAction string

const (
	ListActionAllow     ListAction = "allow"
	ListActionAsk       ListAction = "ask"
	ListActionBlock     ListAction = "block"
	ListActionUnmatched ListAction = "unmatched"
)

// BlockedCategory represents one built-in non-overridable block category from defaults.yaml.
type BlockedCategory struct {
	Name        string   `yaml:"name" json:"name"`
	Description string   `yaml:"description,omitempty" json:"description,omitempty"`
	Patterns    []string `yaml:"patterns" json:"patterns"`
}

// Defaults holds the parsed built-in sensitive-site and restricted-scheme blocklist.
type Defaults struct {
	Version        int               `yaml:"version" json:"version"`
	BlockedSchemes []string          `yaml:"blocked_schemes" json:"blocked_schemes"`
	Categories     []BlockedCategory `yaml:"categories" json:"categories"`

	compiledSchemes    []string
	compiledCategories []compiledCategory
}

type compiledCategory struct {
	name     string
	patterns []compiledPattern
}

type compiledPattern struct {
	raw        string
	normalized string
	isWildcard bool
	exactApex  bool // when !isWildcard, matches exact host or *.host
	regex      *regexp.Regexp
}

// DefaultDefaultsYAML returns a defensive copy of the embedded defaults.yaml bytes.
func DefaultDefaultsYAML() []byte {
	out := make([]byte, len(defaultsYAML))
	copy(out, defaultsYAML)
	return out
}

// DefaultDefaults returns the parsed and compiled built-in defaults.yaml blocklist.
func DefaultDefaults() (*Defaults, error) {
	cachedDefaultsOnce.Do(func() {
		cachedDefaults, cachedDefaultsErr = ParseDefaults(defaultsYAML)
	})
	if cachedDefaultsErr != nil {
		return nil, cachedDefaultsErr
	}
	return cachedDefaults, nil
}

// ParseDefaults decodes and validates a defaults.yaml blocklist document.
func ParseDefaults(data []byte) (*Defaults, error) {
	if len(data) == 0 {
		return nil, fmt.Errorf("%w: empty defaults", ErrInvalidDefaults)
	}
	var d Defaults
	if err := yaml.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidDefaults, err)
	}
	if d.Version <= 0 {
		return nil, fmt.Errorf("%w: version must be >= 1", ErrInvalidDefaults)
	}
	if len(d.BlockedSchemes) == 0 {
		return nil, fmt.Errorf("%w: blocked_schemes must not be empty", ErrInvalidDefaults)
	}
	if len(d.Categories) == 0 {
		return nil, fmt.Errorf("%w: categories must not be empty", ErrInvalidDefaults)
	}

	d.compiledSchemes = make([]string, 0, len(d.BlockedSchemes))
	for _, s := range d.BlockedSchemes {
		norm := strings.ToLower(strings.TrimSpace(s))
		if norm == "" {
			continue
		}
		d.compiledSchemes = append(d.compiledSchemes, norm)
	}
	if len(d.compiledSchemes) == 0 {
		return nil, fmt.Errorf("%w: no valid blocked_schemes", ErrInvalidDefaults)
	}

	d.compiledCategories = make([]compiledCategory, 0, len(d.Categories))
	for _, cat := range d.Categories {
		name := strings.TrimSpace(cat.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: category name is required", ErrInvalidDefaults)
		}
		if len(cat.Patterns) == 0 {
			return nil, fmt.Errorf("%w: category %q has no patterns", ErrInvalidDefaults, name)
		}
		compiled := make([]compiledPattern, 0, len(cat.Patterns))
		for _, raw := range cat.Patterns {
			cp, ok := compilePattern(raw, false)
			if !ok {
				return nil, fmt.Errorf("%w: invalid pattern %q in category %q", ErrInvalidDefaults, raw, name)
			}
			compiled = append(compiled, cp)
		}
		d.compiledCategories = append(d.compiledCategories, compiledCategory{
			name:     name,
			patterns: compiled,
		})
	}
	return &d, nil
}

// SiteLists holds per-bot or org-wide allow, ask, and block domain pattern lists.
// Precedence is strictly fail-closed: built-in defaults > org block > bot block > ask > allow.
type SiteLists struct {
	Allow []string `json:"allow,omitempty" yaml:"allow,omitempty"`
	Ask   []string `json:"ask,omitempty" yaml:"ask,omitempty"`
	Block []string `json:"block,omitempty" yaml:"block,omitempty"`
}

// Clone returns a deep copy of SiteLists.
func (s SiteLists) Clone() SiteLists {
	return SiteLists{
		Allow: slices.Clone(s.Allow),
		Ask:   slices.Clone(s.Ask),
		Block: slices.Clone(s.Block),
	}
}

// SiteListProvider resolves per-account and per-bot allow/ask/block lists.
type SiteListProvider interface {
	SiteListsFor(ctx context.Context, accountID, botID string) (SiteLists, error)
}

// MemorySiteListStore is a concurrency-safe, tenant-scoped in-memory SiteListProvider.
type MemorySiteListStore struct {
	mu       sync.RWMutex
	orgLists map[string]SiteLists
	botLists map[string]SiteLists
}

var _ SiteListProvider = (*MemorySiteListStore)(nil)

// NewMemorySiteListStore constructs an empty in-memory SiteListProvider.
func NewMemorySiteListStore() *MemorySiteListStore {
	return &MemorySiteListStore{
		orgLists: make(map[string]SiteLists),
		botLists: make(map[string]SiteLists),
	}
}

func storeKey(accountID, botID string) string {
	return strings.TrimSpace(accountID) + "\x00" + strings.TrimSpace(botID)
}

// SetOrgLists sets org-wide site lists for accountID. Org block entries cannot
// be overridden by per-bot allow lists.
func (m *MemorySiteListStore) SetOrgLists(accountID string, lists SiteLists) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.orgLists[strings.TrimSpace(accountID)] = lists.Clone()
}

// SetBotLists sets per-bot site lists scoped to (accountID, botID).
func (m *MemorySiteListStore) SetBotLists(accountID, botID string, lists SiteLists) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.botLists[storeKey(accountID, botID)] = lists.Clone()
}

// SiteListsFor merges org-level and bot-level lists for (accountID, botID).
// Strictest-wins evaluation ensures org blocks and asks are never weakened by bot allows.
func (m *MemorySiteListStore) SiteListsFor(ctx context.Context, accountID, botID string) (SiteLists, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return SiteLists{}, err
		}
	}
	acct := strings.TrimSpace(accountID)
	bot := strings.TrimSpace(botID)

	m.mu.RLock()
	org := m.orgLists[acct]
	botL := m.botLists[storeKey(acct, bot)]
	m.mu.RUnlock()

	var merged SiteLists
	merged.Block = append(merged.Block, org.Block...)
	merged.Block = append(merged.Block, botL.Block...)
	merged.Ask = append(merged.Ask, org.Ask...)
	merged.Ask = append(merged.Ask, botL.Ask...)
	merged.Allow = append(merged.Allow, org.Allow...)
	merged.Allow = append(merged.Allow, botL.Allow...)
	return merged, nil
}

// TabCloser is the minimal interface required to close an active tab or browser
// session when a redirect lands on a blocked domain (AC-2). ports.BrowserSession
// satisfies TabCloser directly.
type TabCloser interface {
	Close() error
}

// BlockedError is a structured error returned when site policy blocks a site
// (`blocked_site`) or refuses browser automation on a `digital_only` domain.
// Secret values, query strings, and credentials are never included.
type BlockedError struct {
	Code        string                   `json:"code"`
	Site        string                   `json:"site,omitempty"`
	Category    string                   `json:"category,omitempty"`
	BackendKind ports.BrowserBackendKind `json:"backend_kind,omitempty"`
	Reason      string                   `json:"reason"`
	TabClosed   bool                     `json:"tab_closed,omitempty"`
	Cause       error                    `json:"-"`
}

// Error returns a clear non-secret diagnostic prefixed with Code.
func (e *BlockedError) Error() string {
	if e == nil {
		return ErrCodeBlockedSite
	}
	code := strings.TrimSpace(e.Code)
	if code == "" {
		code = ErrCodeBlockedSite
	}
	if e.Site != "" && e.Reason != "" {
		return fmt.Sprintf("%s (%s): %s", code, e.Site, e.Reason)
	}
	if e.Reason != "" {
		return fmt.Sprintf("%s: %s", code, e.Reason)
	}
	return code
}

// Unwrap supports errors.Is matching against ports.ErrSiteBlocked, ErrSiteBlocked, or ErrDigitalOnly.
func (e *BlockedError) Unwrap() []error {
	if e == nil || e.Cause == nil {
		return nil
	}
	return []error{e.Cause}
}

// ErrorCode maps a sitepolicy error to its canonical machine-readable tool error code.
func ErrorCode(err error) string {
	if err == nil {
		return ""
	}
	var be *BlockedError
	if errors.As(err, &be) && strings.TrimSpace(be.Code) != "" {
		return be.Code
	}
	switch {
	case errors.Is(err, ports.ErrSiteBlocked):
		return ErrCodeBlockedSite
	case errors.Is(err, ErrDigitalOnly):
		return ErrCodeDigitalOnly
	case errors.Is(err, ErrApprovalDenied):
		return ErrCodeApprovalDenied
	case errors.Is(err, ErrPolicyDenied):
		return ErrCodePolicyDenied
	default:
		return "site_policy_error"
	}
}

// ToolResultFromError converts a sitepolicy error into an untrusted loop.ToolResult
// whose JSON payload and Metadata["error"] carry the canonical code (e.g. `blocked_site`).
func ToolResultFromError(toolName string, err error) loop.ToolResult {
	code := ErrorCode(err)
	if strings.TrimSpace(toolName) == "" {
		toolName = ToolBrowserNavigate
	}
	var tabClosed bool
	var be *BlockedError
	if errors.As(err, &be) {
		tabClosed = be.TabClosed
	}
	msg := ""
	if err != nil {
		msg = err.Error()
	}
	payload, _ := json.Marshal(map[string]any{
		"ok":         false,
		"action":     toolName,
		"error":      code,
		"message":    msg,
		"tab_closed": tabClosed,
	})
	return loop.ToolResult{
		Content:   string(payload),
		IsError:   true,
		Untrusted: true,
		Source:    string(taint.SourceBrowser),
		Summary:   fmt.Sprintf("%s failed (%s)", toolName, code),
		Metadata: map[string]string{
			"action": toolName,
			"error":  code,
		},
	}
}

// IntegrationHint records the CR-009 IntegrationRouter outcome consulted before
// browser navigation (D-058).
type IntegrationHint struct {
	Consulted        bool                          `json:"consulted"`
	Decision         prodcap.RouteDecision         `json:"decision,omitempty"`
	Mode             prodcap.RoutingMode           `json:"mode,omitempty"`
	ConnectorID      string                        `json:"connector_id,omitempty"`
	EndpointURL      string                        `json:"endpoint_url,omitempty"`
	Protocol         prodcap.DiscoveryProtocol     `json:"protocol,omitempty"`
	TrustTier        string                        `json:"trust_tier,omitempty"`
	Reason           string                        `json:"reason,omitempty"`
	BypassDigitalMCP bool                          `json:"bypass_digital_mcp,omitempty"`
	Candidates       []prodcap.DiscoveredCandidate `json:"candidates,omitempty"`
}

// Request describes a proposed browser navigation, typing, or tab-attach action
// to evaluate against site policy.
type Request struct {
	AccountID      string                   `json:"account_id,omitempty"`
	BotID          string                   `json:"bot_id,omitempty"`
	ConversationID string                   `json:"conversation_id,omitempty"`
	RunID          string                   `json:"run_id,omitempty"`
	CallID         string                   `json:"call_id,omitempty"`
	Origin         string                   `json:"origin,omitempty"`
	Mode           ports.PolicyMode         `json:"mode,omitempty"`
	Tainted        bool                     `json:"tainted,omitempty"`
	Operation      OperationKind            `json:"operation,omitempty"`
	URL            string                   `json:"url"`
	BackendKind    ports.BrowserBackendKind `json:"backend_kind,omitempty"`
	Kind           ports.ActionKind         `json:"kind,omitempty"`
	ReadOnlyHint   bool                     `json:"read_only_hint,omitempty"`
	FieldName      string                   `json:"field_name,omitempty"`
	FieldType      string                   `json:"field_type,omitempty"`
	Metadata       map[string]string        `json:"metadata,omitempty"`
}

// Decision summarizes the outcome of evaluating a Request against built-in
// defaults, per-bot site lists, IntegrationRouter, and policy.Engine.
type Decision struct {
	Allowed         bool                     `json:"allowed"`
	Outcome         ports.PolicyOutcome      `json:"outcome"`
	ListMatch       ListAction               `json:"list_match"`
	Site            string                   `json:"site,omitempty"`
	SanitizedURL    string                   `json:"sanitized_url,omitempty"`
	BackendKind     ports.BrowserBackendKind `json:"backend_kind,omitempty"`
	BlockedCategory string                   `json:"blocked_category,omitempty"`
	ErrorCode       string                   `json:"error_code,omitempty"`
	Reason          string                   `json:"reason,omitempty"`
	TabClosed       bool                     `json:"tab_closed,omitempty"`
	ApprovalShown   bool                     `json:"approval_shown"`
	ApprovalAnswer  *ports.ApprovalAnswer    `json:"approval_answer,omitempty"`
	PolicyDecision  ports.PolicyDecision     `json:"policy_decision"`
	Integration     *IntegrationHint         `json:"integration,omitempty"`
}

// NavigateResult returns both the loaded page info and the sitepolicy Decision
// from a guarded navigation.
type NavigateResult struct {
	Page     ports.BrowserPageInfo `json:"page"`
	Decision Decision              `json:"decision"`
}

// Config configures an Evaluator.
type Config struct {
	// Defaults overrides the embedded defaults.yaml blocklist (optional).
	Defaults *Defaults
	// SiteLists provides per-account and per-bot allow/ask/block lists (optional).
	SiteLists SiteListProvider
	// OrgBlocklist supplies additive org-wide non-overridable block patterns (optional).
	OrgBlocklist []string
	// Policy is HUGO's five-step policy engine (ports.Policy). Nil fails closed.
	Policy ports.Policy
	// Approvals posts human approval cards when policy resolves to PolicyOutcomeAsk.
	Approvals ports.Approvals
	// IntegrationRouter consults integration_domain_policies (CR-009, D-058)
	// before browser navigation.
	IntegrationRouter prodcap.IntegrationRouter
	// Logger emits structured `brw.brw_sitepolicy` events (never secrets/tokens/content).
	Logger *slog.Logger
	// Tracer creates OTel spans on the active trace.
	Tracer trace.Tracer
}

// Evaluator enforces HUGO's non-overridable sensitive-site blocklist, per-bot
// allow/ask/block site lists, CR-009 IntegrationRouter rules, and policy.Engine
// integration across every ports.BrowserBackendKind.
//
// Evaluator implements internal/policy/engine.SiteBlocker directly and exposes
// RuleProvider() for wiring per-bot site lists into internal/policy/engine.Engine.
type Evaluator struct {
	defaults          *Defaults
	siteLists         SiteListProvider
	orgBlocklist      []compiledPattern
	policy            ports.Policy
	approvals         ports.Approvals
	integrationRouter prodcap.IntegrationRouter
	logger            *slog.Logger
	tracer            trace.Tracer
}

var _ policyengine.SiteBlocker = (*Evaluator)(nil)

// New constructs a concurrency-safe Evaluator. When cfg.Defaults is nil, the
// embedded defaults.yaml blocklist is loaded automatically.
func New(cfg Config) (*Evaluator, error) {
	defs := cfg.Defaults
	if defs == nil {
		var err error
		defs, err = DefaultDefaults()
		if err != nil {
			return nil, err
		}
	}
	orgCompiled := make([]compiledPattern, 0, len(cfg.OrgBlocklist))
	for _, raw := range cfg.OrgBlocklist {
		if cp, ok := compilePattern(raw, true); ok {
			orgCompiled = append(orgCompiled, cp)
		}
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer(tracerName)
	}
	return &Evaluator{
		defaults:          defs,
		siteLists:         cfg.SiteLists,
		orgBlocklist:      orgCompiled,
		policy:            cfg.Policy,
		approvals:         cfg.Approvals,
		integrationRouter: cfg.IntegrationRouter,
		logger:            cfg.Logger,
		tracer:            tr,
	}, nil
}

// IsBlocked implements internal/policy/engine.SiteBlocker. It checks site
// against the non-overridable built-in defaults blocklist and OrgBlocklist.
func (e *Evaluator) IsBlocked(ctx context.Context, site string) (bool, string, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return true, "context_canceled", err
		}
	}
	if blocked, cat, reason := e.CheckBuiltInBlock(site); blocked {
		if reason == "" {
			reason = fmt.Sprintf("blocked by built-in %s blocklist", cat)
		}
		return true, reason, nil
	}
	_, host, _ := SanitizeURL(site)
	if host != "" {
		for _, cp := range e.orgBlocklist {
			if cp.matches(host) {
				return true, "blocked by organization blocklist", nil
			}
		}
	}
	return false, "", nil
}

// CheckBuiltInBlock checks rawURL against the non-overridable built-in blocklist
// (restricted schemes, banking, password managers, health portals, cloud metadata
// hosts/IPs, and ports.IsSensitiveBrowserURL). Bot allow lists can never override
// a positive result.
func (e *Evaluator) CheckBuiltInBlock(rawURL string) (blocked bool, category string, reason string) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return true, "invalid_url", "empty navigation url is blocked"
	}
	if containsControlChars(trimmed) {
		return true, "invalid_url", "url contains control characters"
	}

	// Check restricted schemes before and after unwrapping view-source:.
	candidate := trimmed
	unwrappedViewSource := false
	for {
		lower := strings.ToLower(candidate)
		if strings.HasPrefix(lower, "view-source:") {
			unwrappedViewSource = true
			candidate = strings.TrimSpace(candidate[len("view-source:"):])
			if candidate == "" {
				return true, "restricted_scheme", "restricted browser scheme view-source: is blocked"
			}
			continue
		}
		break
	}
	if unwrappedViewSource {
		return true, "restricted_scheme", "restricted browser scheme view-source: is blocked"
	}

	lower := strings.ToLower(candidate)
	for _, scheme := range e.defaults.compiledSchemes {
		if strings.HasPrefix(lower, scheme) {
			return true, "restricted_scheme", fmt.Sprintf("restricted browser scheme %q is blocked", scheme)
		}
	}

	// Reject any explicit non-http/https scheme (e.g. mailto:, ws:, vbscript:, gopher:).
	if scheme, hasScheme := extractExplicitScheme(candidate); hasScheme {
		if scheme != "http" && scheme != "https" {
			return true, "restricted_scheme", fmt.Sprintf("disallowed browser scheme %q is blocked", scheme)
		}
	}

	// Reject authority-confusion backslashes in the authority section before parsing.
	if hasAuthorityBackslash(candidate) {
		return true, "invalid_url", "malformed url authority with backslash is blocked"
	}

	_, host, _ := SanitizeURL(candidate)
	if host != "" {
		if isBlockedMetadataIPHost(host) {
			return true, "cloud_metadata", "cloud metadata IP address is blocked"
		}
		for _, cat := range e.defaults.compiledCategories {
			for _, pat := range cat.patterns {
				if pat.matches(host) {
					return true, cat.name, fmt.Sprintf("site belongs to non-overridable %s blocklist", cat.name)
				}
			}
		}
	}

	// Defense-in-depth parity with pkg/ports.IsSensitiveBrowserURL.
	if ports.IsSensitiveBrowserURL(trimmed) {
		return true, "sensitive_site", "site blocked by sensitive-site policy"
	}

	return false, "", ""
}

// RuleProvider returns an internal/policy/engine.RuleProvider that compiles the
// bot's per-site block, ask, and allow lists into CEL rules over `action.site`.
// Built-in blocked domains are never emitted as allow rules.
func (e *Evaluator) RuleProvider() policyengine.RuleProvider {
	return siteListRuleProvider{eval: e}
}

type siteListRuleProvider struct {
	eval *Evaluator
}

func (p siteListRuleProvider) RulesFor(ctx context.Context, req ports.PolicyRequest) (*cel.RuleSet, error) {
	if p.eval == nil || p.eval.siteLists == nil {
		return nil, nil
	}
	lists, err := p.eval.siteLists.SiteListsFor(ctx, req.AccountID, req.BotID)
	if err != nil {
		return nil, err
	}

	specs := make([]cel.RuleSpec, 0, len(lists.Block)+len(lists.Ask)+len(lists.Allow))
	toolGuard := fmt.Sprintf(`action.tool in [%q, %q, %q]`, ToolBrowserNavigate, ToolBrowserType, ToolBrowserTabAttach)

	for i, raw := range lists.Block {
		expr, ok := patternToCELExpr(raw, true)
		if !ok {
			continue
		}
		specs = append(specs, cel.RuleSpec{
			ID:     fmt.Sprintf("sitepolicy:block:%d", i),
			Scope:  cel.ScopeUser,
			When:   fmt.Sprintf("(%s) && (%s)", toolGuard, expr),
			Then:   ports.PolicyOutcomeDeny,
			Reason: ErrCodeBlockedSite,
			Source: "sitepolicy",
		})
	}
	for i, raw := range lists.Ask {
		expr, ok := patternToCELExpr(raw, true)
		if !ok {
			continue
		}
		specs = append(specs, cel.RuleSpec{
			ID:     fmt.Sprintf("sitepolicy:ask:%d", i),
			Scope:  cel.ScopeUser,
			When:   fmt.Sprintf("(%s) && (%s)", toolGuard, expr),
			Then:   ports.PolicyOutcomeAsk,
			Reason: "site_ask_list",
			Source: "sitepolicy",
		})
	}
	for i, raw := range lists.Allow {
		// Never emit an allow rule for a built-in sensitive domain or bare wildcard.
		if blocked, _, _ := p.eval.CheckBuiltInBlock(raw); blocked {
			continue
		}
		expr, ok := patternToCELExpr(raw, false)
		if !ok {
			continue
		}
		specs = append(specs, cel.RuleSpec{
			ID:                fmt.Sprintf("sitepolicy:allow:%d", i),
			Scope:             cel.ScopeUser,
			When:              fmt.Sprintf("(%s) && (%s)", toolGuard, expr),
			Then:              ports.PolicyOutcomeAllow,
			Reason:            "site_allow_list",
			GrantedOnKindCard: false,
			Source:            "sitepolicy",
		})
	}
	if len(specs) == 0 {
		return nil, nil
	}
	return cel.Compile(specs)
}

// Evaluate evaluates req against:
//  1. Non-overridable built-in sensitive-site & restricted-scheme blocklist (across every BrowserBackendKind)
//  2. Org and per-bot block lists (strictest wins over ask/allow)
//  3. CR-009 IntegrationRouter (digital_only refuses browser; force_browser goes straight to Browser MCP; digital_preferred hints approved connector)
//  4. Per-bot ask/allow lists + policy.Engine (feeding action.site) + Approvals.Await when outcome is ask
func (e *Evaluator) Evaluate(ctx context.Context, req Request) (Decision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := e.tracer.Start(ctx, "browser.sitepolicy.evaluate")
	defer span.End()

	if err := ctx.Err(); err != nil {
		return Decision{Outcome: ports.PolicyOutcomeDeny, ErrorCode: "context_canceled"}, err
	}

	op := req.Operation
	if op == "" {
		op = OpNavigate
	}
	if req.BackendKind != "" && !req.BackendKind.Valid() {
		err := fmt.Errorf("%w: unknown browser backend %q", ports.ErrInvalidInput, req.BackendKind)
		e.logOutcome(ctx, req, "", op, "invalid_backend", "")
		return Decision{
			Allowed:     false,
			Outcome:     ports.PolicyOutcomeDeny,
			BackendKind: req.BackendKind,
			ErrorCode:   "invalid_backend",
			Reason:      err.Error(),
		}, err
	}

	cleanURL, host, _ := SanitizeURL(req.URL)
	span.SetAttributes(
		attribute.String("hugo.sitepolicy.operation", string(op)),
		attribute.String("hugo.sitepolicy.backend_kind", string(req.BackendKind)),
	)

	// Step 1: Non-overridable built-in sensitive-site & restricted-scheme blocklist
	// enforced uniformly across EVERY BrowserBackendKind regardless of bot allow lists.
	if blocked, cat, reason := e.CheckBuiltInBlock(req.URL); blocked {
		e.notifyPolicyBlocked(ctx, req, op, host, cleanURL, cat)
		dec := Decision{
			Allowed:         false,
			Outcome:         ports.PolicyOutcomeDeny,
			ListMatch:       ListActionBlock,
			Site:            host,
			SanitizedURL:    cleanURL,
			BackendKind:     req.BackendKind,
			BlockedCategory: cat,
			ErrorCode:       ErrCodeBlockedSite,
			Reason:          reason,
			PolicyDecision: ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    defaultKindForOp(op, req.Kind),
				RuleID:  policyengine.RuleHardBlockBlockedSite,
				Reason:  policyengine.ReasonHardBlock,
				Step:    "hard_block",
			},
		}
		err := &BlockedError{
			Code:        ErrCodeBlockedSite,
			Site:        host,
			Category:    cat,
			BackendKind: req.BackendKind,
			Reason:      reason,
			Cause:       ports.ErrSiteBlocked,
		}
		span.SetStatus(codes.Error, ErrCodeBlockedSite)
		e.logOutcome(ctx, req, host, op, ErrCodeBlockedSite, cat)
		return dec, err
	}

	if host == "" {
		reason := "missing or invalid destination host"
		dec := Decision{
			Allowed:         false,
			Outcome:         ports.PolicyOutcomeDeny,
			ListMatch:       ListActionBlock,
			SanitizedURL:    cleanURL,
			BackendKind:     req.BackendKind,
			BlockedCategory: "invalid_url",
			ErrorCode:       ErrCodeBlockedSite,
			Reason:          reason,
		}
		err := &BlockedError{
			Code:        ErrCodeBlockedSite,
			Category:    "invalid_url",
			BackendKind: req.BackendKind,
			Reason:      reason,
			Cause:       ports.ErrSiteBlocked,
		}
		e.logOutcome(ctx, req, "", op, ErrCodeBlockedSite, "invalid_url")
		return dec, err
	}

	// Step 2: Org-level non-overridable blocklist.
	for _, cp := range e.orgBlocklist {
		if cp.matches(host) {
			reason := "site blocked by organization blocklist"
			e.notifyPolicyBlocked(ctx, req, op, host, cleanURL, "org_blocklist")
			dec := Decision{
				Allowed:         false,
				Outcome:         ports.PolicyOutcomeDeny,
				ListMatch:       ListActionBlock,
				Site:            host,
				SanitizedURL:    cleanURL,
				BackendKind:     req.BackendKind,
				BlockedCategory: "org_blocklist",
				ErrorCode:       ErrCodeBlockedSite,
				Reason:          reason,
			}
			err := &BlockedError{
				Code:        ErrCodeBlockedSite,
				Site:        host,
				Category:    "org_blocklist",
				BackendKind: req.BackendKind,
				Reason:      reason,
				Cause:       ports.ErrSiteBlocked,
			}
			span.SetStatus(codes.Error, ErrCodeBlockedSite)
			e.logOutcome(ctx, req, host, op, ErrCodeBlockedSite, "org_blocklist")
			return dec, err
		}
	}

	// Step 3: Load per-bot / org site lists (fail-closed on provider error).
	accountID := resolveAccountID(ctx, req.AccountID)
	var lists SiteLists
	if e.siteLists != nil {
		var listErr error
		lists, listErr = e.siteLists.SiteListsFor(ctx, accountID, req.BotID)
		if listErr != nil {
			e.logOutcome(ctx, req, host, op, "site_list_error", "")
			return Decision{
				Allowed:      false,
				Outcome:      ports.PolicyOutcomeDeny,
				Site:         host,
				SanitizedURL: cleanURL,
				BackendKind:  req.BackendKind,
				ErrorCode:    ErrCodePolicyDenied,
				Reason:       "failed to load site policy lists",
			}, fmt.Errorf("%w: load site lists: %v", ErrPolicyDenied, listErr)
		}
	}

	// Classify site list match with strictest-wins precedence: block > ask > allow.
	listMatch := classifySiteLists(host, lists)
	if listMatch == ListActionBlock {
		reason := "site is on the bot block list"
		e.notifyPolicyBlocked(ctx, req, op, host, cleanURL, "bot_blocklist")
		dec := Decision{
			Allowed:         false,
			Outcome:         ports.PolicyOutcomeDeny,
			ListMatch:       ListActionBlock,
			Site:            host,
			SanitizedURL:    cleanURL,
			BackendKind:     req.BackendKind,
			BlockedCategory: "bot_blocklist",
			ErrorCode:       ErrCodeBlockedSite,
			Reason:          reason,
			PolicyDecision: ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    defaultKindForOp(op, req.Kind),
				RuleID:  policyengine.RuleHardBlockBlockedSite,
				Reason:  ErrCodeBlockedSite,
				Step:    "hard_block",
			},
		}
		err := &BlockedError{
			Code:        ErrCodeBlockedSite,
			Site:        host,
			Category:    "bot_blocklist",
			BackendKind: req.BackendKind,
			Reason:      reason,
			Cause:       ports.ErrSiteBlocked,
		}
		span.SetStatus(codes.Error, ErrCodeBlockedSite)
		e.logOutcome(ctx, req, host, op, ErrCodeBlockedSite, "bot_blocklist")
		return dec, err
	}

	// Step 4: Consult CR-009 IntegrationRouter (integration_domain_policies)
	// before browser automation (only for DNS hostnames, not raw IP literals).
	var integrationHint *IntegrationHint
	if e.integrationRouter != nil && !isIPLiteral(host) {
		hint, intErr := e.consultIntegrationRouter(ctx, accountID, req.BotID, host, req.BackendKind)
		integrationHint = hint
		if intErr != nil {
			code := ErrorCode(intErr)
			dec := Decision{
				Allowed:         false,
				Outcome:         ports.PolicyOutcomeDeny,
				ListMatch:       listMatch,
				Site:            host,
				SanitizedURL:    cleanURL,
				BackendKind:     req.BackendKind,
				BlockedCategory: code,
				ErrorCode:       code,
				Reason:          intErr.Error(),
				Integration:     integrationHint,
			}
			span.SetStatus(codes.Error, code)
			e.logOutcome(ctx, req, host, op, code, code)
			return dec, intErr
		}
	}

	// Step 5: Feed action.site into the five-step policy engine (fail-closed if nil).
	if e.policy == nil {
		err := fmt.Errorf("%w: policy engine is not configured", ErrPolicyDenied)
		e.logOutcome(ctx, req, host, op, ErrCodePolicyDenied, "nil_policy")
		return Decision{
			Allowed:      false,
			Outcome:      ports.PolicyOutcomeDeny,
			ListMatch:    listMatch,
			Site:         host,
			SanitizedURL: cleanURL,
			BackendKind:  req.BackendKind,
			ErrorCode:    ErrCodePolicyDenied,
			Reason:       err.Error(),
			Integration:  integrationHint,
		}, err
	}

	polReq := buildPolicyRequest(accountID, req, op, host, cleanURL, listMatch, integrationHint, false)
	polDec, polErr := e.policy.Decide(ctx, polReq)
	if polErr != nil {
		err := fmt.Errorf("%w: %v", ErrPolicyDenied, polErr)
		e.logOutcome(ctx, req, host, op, ErrCodePolicyDenied, "policy_error")
		return Decision{
			Allowed:        false,
			Outcome:        ports.PolicyOutcomeDeny,
			ListMatch:      listMatch,
			Site:           host,
			SanitizedURL:   cleanURL,
			BackendKind:    req.BackendKind,
			ErrorCode:      ErrCodePolicyDenied,
			Reason:         polErr.Error(),
			PolicyDecision: polDec,
			Integration:    integrationHint,
		}, err
	}

	// Combine PolicyDecision with per-bot site lists (strictest wins, while never
	// weakening hard blocks, AlwaysAsks kinds, explicit CEL rules, or taint).
	effective := polDec.Outcome
	reason := polDec.Reason

	switch effective {
	case ports.PolicyOutcomeDeny:
		if polDec.RuleID == policyengine.RuleHardBlockBlockedSite || polDec.Reason == ErrCodeBlockedSite {
			err := &BlockedError{
				Code:        ErrCodeBlockedSite,
				Site:        host,
				Category:    "policy_hard_block",
				BackendKind: req.BackendKind,
				Reason:      firstNonEmpty(polDec.Reason, "blocked by policy engine"),
				Cause:       ports.ErrSiteBlocked,
			}
			e.logOutcome(ctx, req, host, op, ErrCodeBlockedSite, "policy_hard_block")
			return Decision{
				Allowed:         false,
				Outcome:         ports.PolicyOutcomeDeny,
				ListMatch:       listMatch,
				Site:            host,
				SanitizedURL:    cleanURL,
				BackendKind:     req.BackendKind,
				BlockedCategory: "policy_hard_block",
				ErrorCode:       ErrCodeBlockedSite,
				Reason:          err.Reason,
				PolicyDecision:  polDec,
				Integration:     integrationHint,
			}, err
		}
		err := fmt.Errorf("%w: %s", ErrPolicyDenied, firstNonEmpty(polDec.Reason, "denied by policy"))
		e.logOutcome(ctx, req, host, op, ErrCodePolicyDenied, polDec.Step)
		return Decision{
			Allowed:        false,
			Outcome:        ports.PolicyOutcomeDeny,
			ListMatch:      listMatch,
			Site:           host,
			SanitizedURL:   cleanURL,
			BackendKind:    req.BackendKind,
			ErrorCode:      ErrCodePolicyDenied,
			Reason:         firstNonEmpty(polDec.Reason, "denied by policy"),
			PolicyDecision: polDec,
			Integration:    integrationHint,
		}, err

	case ports.PolicyOutcomeAllow:
		// Strictest wins: a site on the bot's Ask list always prompts even under full mode.
		if listMatch == ListActionAsk {
			effective = ports.PolicyOutcomeAsk
			reason = "site_ask_list"
		}

	case ports.PolicyOutcomeAsk:
		// A site on the bot's Allow list suppresses the default bot-mode card ONLY
		// when no stricter step (hard_block, kind, rule, taint) required asking.
		if listMatch == ListActionAllow && polDec.Step == "mode" {
			effective = ports.PolicyOutcomeAllow
			reason = "site_allow_list"
		}

	default:
		// Unknown outcome fails closed to ask.
		effective = ports.PolicyOutcomeAsk
		reason = "unknown_policy_outcome"
	}

	if effective == ports.PolicyOutcomeAllow {
		e.logOutcome(ctx, req, host, op, "allow", string(listMatch))
		return Decision{
			Allowed:        true,
			Outcome:        ports.PolicyOutcomeAllow,
			ListMatch:      listMatch,
			Site:           host,
			SanitizedURL:   cleanURL,
			BackendKind:    req.BackendKind,
			Reason:         reason,
			ApprovalShown:  false,
			PolicyDecision: polDec,
			Integration:    integrationHint,
		}, nil
	}

	// Effective outcome is PolicyOutcomeAsk: surface approval card via ports.Approvals.
	if e.approvals == nil {
		err := fmt.Errorf("%w: approval required for %s (%s) but approvals handler is not configured", ErrApprovalDenied, host, firstNonEmpty(reason, "ask"))
		e.logOutcome(ctx, req, host, op, ErrCodeApprovalDenied, "no_approvals_handler")
		return Decision{
			Allowed:        false,
			Outcome:        ports.PolicyOutcomeAsk,
			ListMatch:      listMatch,
			Site:           host,
			SanitizedURL:   cleanURL,
			BackendKind:    req.BackendKind,
			ErrorCode:      ErrCodeApprovalDenied,
			Reason:         firstNonEmpty(reason, "approval required"),
			ApprovalShown:  false,
			PolicyDecision: polDec,
			Integration:    integrationHint,
		}, err
	}

	cardDecision := polDec
	cardDecision.Outcome = ports.PolicyOutcomeAsk
	cardDecision.Reason = firstNonEmpty(reason, polDec.Reason, "site_ask_list")

	ans, awaitErr := e.approvals.Await(ctx, ports.ApprovalRequest{
		AccountID:      accountID,
		BotID:          strings.TrimSpace(req.BotID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		RunID:          strings.TrimSpace(req.RunID),
		Call:           polReq.Call,
		Decision:       cardDecision,
		Summary:        fmt.Sprintf("%s on %s", op.ToolName(), host),
		Metadata: map[string]string{
			"site":            host,
			"page_url":        cleanURL,
			"operation":       string(op),
			"browser_backend": string(req.BackendKind),
			"site_list_match": string(listMatch),
		},
	})
	if awaitErr != nil {
		err := fmt.Errorf("%w: %v", ErrApprovalDenied, awaitErr)
		e.logOutcome(ctx, req, host, op, ErrCodeApprovalDenied, "await_error")
		return Decision{
			Allowed:        false,
			Outcome:        ports.PolicyOutcomeAsk,
			ListMatch:      listMatch,
			Site:           host,
			SanitizedURL:   cleanURL,
			BackendKind:    req.BackendKind,
			ErrorCode:      ErrCodeApprovalDenied,
			Reason:         awaitErr.Error(),
			ApprovalShown:  true,
			PolicyDecision: cardDecision,
			Integration:    integrationHint,
		}, err
	}
	ansCopy := ans
	if !ans.Allowed || !ans.Kind.Allowed() {
		err := fmt.Errorf("%w: user denied %s on %s", ErrApprovalDenied, op.ToolName(), host)
		e.logOutcome(ctx, req, host, op, ErrCodeApprovalDenied, "user_denied")
		return Decision{
			Allowed:        false,
			Outcome:        ports.PolicyOutcomeDeny,
			ListMatch:      listMatch,
			Site:           host,
			SanitizedURL:   cleanURL,
			BackendKind:    req.BackendKind,
			ErrorCode:      ErrCodeApprovalDenied,
			Reason:         firstNonEmpty(ans.Note, "approval denied"),
			ApprovalShown:  true,
			ApprovalAnswer: &ansCopy,
			PolicyDecision: cardDecision,
			Integration:    integrationHint,
		}, err
	}

	e.logOutcome(ctx, req, host, op, "allow_after_approval", string(ans.Kind))
	return Decision{
		Allowed:        true,
		Outcome:        ports.PolicyOutcomeAllow,
		ListMatch:      listMatch,
		Site:           host,
		SanitizedURL:   cleanURL,
		BackendKind:    req.BackendKind,
		Reason:         string(ans.Kind),
		ApprovalShown:  true,
		ApprovalAnswer: &ansCopy,
		PolicyDecision: cardDecision,
		Integration:    integrationHint,
	}, nil
}

// EnforceRedirect validates the post-navigation finalURL after a browser
// navigation completes (including server 3xx or client-side JS redirects).
//
// If finalURL lands on a blocked domain, restricted scheme, or disallowed
// redirect target, EnforceRedirect immediately closes the tab via closer.Close()
// and returns a *BlockedError with Code="blocked_site" wrapping ports.ErrSiteBlocked (AC-2).
func (e *Evaluator) EnforceRedirect(ctx context.Context, req Request, finalURL string, closer TabCloser) (Decision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, span := e.tracer.Start(ctx, "browser.sitepolicy.enforce_redirect")
	defer span.End()

	trimmedFinal := strings.TrimSpace(finalURL)
	if trimmedFinal == "" {
		// No redirect reported; nothing further to block.
		return Decision{Allowed: true, Outcome: ports.PolicyOutcomeAllow, BackendKind: req.BackendKind}, nil
	}

	_, origHost, _ := SanitizeURL(req.URL)
	cleanFinal, finalHost, _ := SanitizeURL(trimmedFinal)

	closeTab := func() bool {
		if closer == nil {
			return false
		}
		return closer.Close() == nil
	}

	// 1. Check built-in non-overridable blocklist and restricted schemes.
	if blocked, cat, reason := e.CheckBuiltInBlock(trimmedFinal); blocked {
		closed := closeTab()
		e.notifyPolicyBlocked(ctx, req, OpNavigate, finalHost, cleanFinal, cat)
		dec := Decision{
			Allowed:         false,
			Outcome:         ports.PolicyOutcomeDeny,
			ListMatch:       ListActionBlock,
			Site:            finalHost,
			SanitizedURL:    cleanFinal,
			BackendKind:     req.BackendKind,
			BlockedCategory: cat,
			ErrorCode:       ErrCodeBlockedSite,
			Reason:          reason,
			TabClosed:       closed,
		}
		err := &BlockedError{
			Code:        ErrCodeBlockedSite,
			Site:        finalHost,
			Category:    cat,
			BackendKind: req.BackendKind,
			Reason:      fmt.Sprintf("redirect landed on blocked site: %s", reason),
			TabClosed:   closed,
			Cause:       ports.ErrSiteBlocked,
		}
		span.SetStatus(codes.Error, ErrCodeBlockedSite)
		e.logOutcome(ctx, req, finalHost, OpNavigate, ErrCodeBlockedSite, "redirect_"+cat)
		return dec, err
	}

	// 2. Check org non-overridable blocklist.
	for _, cp := range e.orgBlocklist {
		if finalHost != "" && cp.matches(finalHost) {
			closed := closeTab()
			e.notifyPolicyBlocked(ctx, req, OpNavigate, finalHost, cleanFinal, "org_blocklist")
			dec := Decision{
				Allowed:         false,
				Outcome:         ports.PolicyOutcomeDeny,
				ListMatch:       ListActionBlock,
				Site:            finalHost,
				SanitizedURL:    cleanFinal,
				BackendKind:     req.BackendKind,
				BlockedCategory: "org_blocklist",
				ErrorCode:       ErrCodeBlockedSite,
				Reason:          "redirect landed on organization-blocked site",
				TabClosed:       closed,
			}
			err := &BlockedError{
				Code:        ErrCodeBlockedSite,
				Site:        finalHost,
				Category:    "org_blocklist",
				BackendKind: req.BackendKind,
				Reason:      dec.Reason,
				TabClosed:   closed,
				Cause:       ports.ErrSiteBlocked,
			}
			span.SetStatus(codes.Error, ErrCodeBlockedSite)
			e.logOutcome(ctx, req, finalHost, OpNavigate, ErrCodeBlockedSite, "redirect_org_blocklist")
			return dec, err
		}
	}

	// 3. Check per-bot blocklist (fail-closed on provider error).
	accountID := resolveAccountID(ctx, req.AccountID)
	var lists SiteLists
	if e.siteLists != nil {
		var err error
		lists, err = e.siteLists.SiteListsFor(ctx, accountID, req.BotID)
		if err != nil {
			closed := closeTab()
			e.logOutcome(ctx, req, finalHost, OpNavigate, ErrCodeBlockedSite, "redirect_list_error")
			return Decision{
					Allowed:      false,
					Outcome:      ports.PolicyOutcomeDeny,
					Site:         finalHost,
					SanitizedURL: cleanFinal,
					BackendKind:  req.BackendKind,
					ErrorCode:    ErrCodeBlockedSite,
					Reason:       "failed to load site lists during redirect check",
					TabClosed:    closed,
				}, &BlockedError{
					Code:        ErrCodeBlockedSite,
					Site:        finalHost,
					Category:    "site_list_error",
					BackendKind: req.BackendKind,
					Reason:      "failed to load site lists during redirect check",
					TabClosed:   closed,
					Cause:       ports.ErrSiteBlocked,
				}
		}
	}

	listMatch := classifySiteLists(finalHost, lists)
	if listMatch == ListActionBlock {
		closed := closeTab()
		e.notifyPolicyBlocked(ctx, req, OpNavigate, finalHost, cleanFinal, "bot_blocklist")
		dec := Decision{
			Allowed:         false,
			Outcome:         ports.PolicyOutcomeDeny,
			ListMatch:       ListActionBlock,
			Site:            finalHost,
			SanitizedURL:    cleanFinal,
			BackendKind:     req.BackendKind,
			BlockedCategory: "bot_blocklist",
			ErrorCode:       ErrCodeBlockedSite,
			Reason:          "redirect landed on bot-blocked site",
			TabClosed:       closed,
		}
		err := &BlockedError{
			Code:        ErrCodeBlockedSite,
			Site:        finalHost,
			Category:    "bot_blocklist",
			BackendKind: req.BackendKind,
			Reason:      dec.Reason,
			TabClosed:   closed,
			Cause:       ports.ErrSiteBlocked,
		}
		span.SetStatus(codes.Error, ErrCodeBlockedSite)
		e.logOutcome(ctx, req, finalHost, OpNavigate, ErrCodeBlockedSite, "redirect_bot_blocklist")
		return dec, err
	}

	// Same host as already-approved request: redirect stayed on the authorized host.
	if finalHost != "" && finalHost == origHost {
		return Decision{
			Allowed:      true,
			Outcome:      ports.PolicyOutcomeAllow,
			ListMatch:    listMatch,
			Site:         finalHost,
			SanitizedURL: cleanFinal,
			BackendKind:  req.BackendKind,
		}, nil
	}

	// Cross-host redirect: also enforce IntegrationRouter (digital_only) and policy.Engine.
	if e.integrationRouter != nil && finalHost != "" && !isIPLiteral(finalHost) {
		hint, intErr := e.consultIntegrationRouter(ctx, accountID, req.BotID, finalHost, req.BackendKind)
		if intErr != nil {
			closed := closeTab()
			var be *BlockedError
			if errors.As(intErr, &be) {
				be.TabClosed = closed
			}
			code := ErrorCode(intErr)
			e.logOutcome(ctx, req, finalHost, OpNavigate, code, "redirect_"+code)
			return Decision{
				Allowed:         false,
				Outcome:         ports.PolicyOutcomeDeny,
				ListMatch:       listMatch,
				Site:            finalHost,
				SanitizedURL:    cleanFinal,
				BackendKind:     req.BackendKind,
				BlockedCategory: code,
				ErrorCode:       code,
				Reason:          intErr.Error(),
				TabClosed:       closed,
				Integration:     hint,
			}, intErr
		}
	}

	if e.policy == nil && finalHost != "" {
		closed := closeTab()
		err := fmt.Errorf("%w: policy engine is not configured for cross-host redirect", ErrPolicyDenied)
		e.logOutcome(ctx, req, finalHost, OpNavigate, ErrCodePolicyDenied, "redirect_nil_policy")
		return Decision{
			Allowed:      false,
			Outcome:      ports.PolicyOutcomeDeny,
			ListMatch:    listMatch,
			Site:         finalHost,
			SanitizedURL: cleanFinal,
			BackendKind:  req.BackendKind,
			ErrorCode:    ErrCodePolicyDenied,
			Reason:       err.Error(),
			TabClosed:    closed,
		}, err
	}

	if e.policy != nil && finalHost != "" {
		redirReq := req
		redirReq.URL = trimmedFinal
		redirReq.Operation = OpNavigate
		polReq := buildPolicyRequest(accountID, redirReq, OpNavigate, finalHost, cleanFinal, listMatch, nil, false)
		polDec, polErr := e.policy.Decide(ctx, polReq)
		if polErr != nil || polDec.Outcome == ports.PolicyOutcomeDeny {
			closed := closeTab()
			reason := "redirect landed on policy-blocked site"
			if polErr != nil {
				reason = polErr.Error()
			} else if polDec.Reason != "" {
				reason = fmt.Sprintf("redirect landed on blocked site: %s", polDec.Reason)
			}
			e.logOutcome(ctx, req, finalHost, OpNavigate, ErrCodeBlockedSite, "redirect_policy_deny")
			return Decision{
					Allowed:         false,
					Outcome:         ports.PolicyOutcomeDeny,
					ListMatch:       listMatch,
					Site:            finalHost,
					SanitizedURL:    cleanFinal,
					BackendKind:     req.BackendKind,
					BlockedCategory: "policy_deny",
					ErrorCode:       ErrCodeBlockedSite,
					Reason:          reason,
					TabClosed:       closed,
					PolicyDecision:  polDec,
				}, &BlockedError{
					Code:        ErrCodeBlockedSite,
					Site:        finalHost,
					Category:    "policy_deny",
					BackendKind: req.BackendKind,
					Reason:      reason,
					TabClosed:   closed,
					Cause:       ports.ErrSiteBlocked,
				}
		}
		if (polDec.Outcome == ports.PolicyOutcomeAsk && !(listMatch == ListActionAllow && polDec.Step == "mode")) ||
			listMatch == ListActionAsk {
			closed := closeTab()
			reason := fmt.Sprintf("cross-host redirect to %s requires approval", finalHost)
			e.logOutcome(ctx, req, finalHost, OpNavigate, ErrCodeApprovalDenied, "redirect_ask")
			return Decision{
				Allowed:        false,
				Outcome:        ports.PolicyOutcomeAsk,
				ListMatch:      listMatch,
				Site:           finalHost,
				SanitizedURL:   cleanFinal,
				BackendKind:    req.BackendKind,
				ErrorCode:      ErrCodeApprovalDenied,
				Reason:         reason,
				TabClosed:      closed,
				PolicyDecision: polDec,
			}, fmt.Errorf("%w: %s", ErrApprovalDenied, reason)
		}
	}

	return Decision{
		Allowed:      true,
		Outcome:      ports.PolicyOutcomeAllow,
		ListMatch:    listMatch,
		Site:         finalHost,
		SanitizedURL: cleanFinal,
		BackendKind:  req.BackendKind,
	}, nil
}

// Navigate performs a full guarded navigation against sess:
//  1. Evaluates pre-navigation site policy (built-in blocklist, per-bot lists, IntegrationRouter, policy.Engine, approvals).
//  2. Executes sess.Navigate(ctx, req.URL, opts).
//  3. Enforces post-navigation redirect policy on the resulting pageInfo.URL, closing the tab and returning `blocked_site` if redirected to a blocked domain (AC-2).
func (e *Evaluator) Navigate(
	ctx context.Context,
	sess ports.BrowserSession,
	req Request,
	opts ports.BrowserNavigateOpts,
) (NavigateResult, error) {
	if sess == nil {
		return NavigateResult{}, fmt.Errorf("%w: browser session is nil", ports.ErrBackendUnavailable)
	}
	req.Operation = OpNavigate
	if req.BackendKind == "" {
		req.BackendKind = sess.BackendKind()
	}

	dec, err := e.Evaluate(ctx, req)
	if err != nil {
		return NavigateResult{Decision: dec}, err
	}

	pageInfo, navErr := sess.Navigate(ctx, req.URL, opts)
	if navErr != nil {
		if errors.Is(navErr, ports.ErrSiteBlocked) {
			_ = sess.Close()
			_, host, _ := SanitizeURL(req.URL)
			dec.Allowed = false
			dec.Outcome = ports.PolicyOutcomeDeny
			dec.ErrorCode = ErrCodeBlockedSite
			dec.TabClosed = true
			e.logOutcome(ctx, req, host, OpNavigate, ErrCodeBlockedSite, "session_blocked")
			return NavigateResult{Decision: dec}, &BlockedError{
				Code:        ErrCodeBlockedSite,
				Site:        host,
				Category:    "session_blocked",
				BackendKind: req.BackendKind,
				Reason:      navErr.Error(),
				TabClosed:   true,
				Cause:       ports.ErrSiteBlocked,
			}
		}
		return NavigateResult{Decision: dec}, navErr
	}

	if redirDec, redirErr := e.EnforceRedirect(ctx, req, pageInfo.URL, sess); redirErr != nil {
		return NavigateResult{Decision: redirDec}, redirErr
	}

	return NavigateResult{
		Page:     pageInfo,
		Decision: dec,
	}, nil
}

func (e *Evaluator) consultIntegrationRouter(
	ctx context.Context,
	accountID, botID, host string,
	backendKind ports.BrowserBackendKind,
) (*IntegrationHint, error) {
	routeRes, err := e.integrationRouter.ResolveRoute(ctx, accountID, botID, host)
	if err != nil {
		return &IntegrationHint{Consulted: true}, fmt.Errorf("%w: integration router error: %v", ErrPolicyDenied, err)
	}

	hint := &IntegrationHint{
		Consulted:   true,
		Decision:    routeRes.Decision,
		Mode:        routeRes.Mode,
		ConnectorID: routeRes.ConnectorID,
		EndpointURL: routeRes.EndpointURL,
		Protocol:    routeRes.Protocol,
		TrustTier:   routeRes.TrustTier,
		Reason:      routeRes.Reason,
		Candidates:  slices.Clone(routeRes.Candidates),
	}

	// digital_only strictly forbids browser automation regardless of whether an
	// approved connector exists or not (CR-009, D-058).
	if routeRes.Mode == prodcap.RoutingModeDigitalOnly || routeRes.Decision == prodcap.RouteDenied {
		reason := strings.TrimSpace(routeRes.Reason)
		if reason == "" {
			if routeRes.ConnectorID != "" {
				reason = fmt.Sprintf("domain %s enforces digital_only (use approved connector %q instead of browser automation)", host, routeRes.ConnectorID)
			} else {
				reason = fmt.Sprintf("domain %s enforces digital_only; browser automation is refused", host)
			}
		} else if !strings.Contains(strings.ToLower(reason), "digital_only") {
			reason = fmt.Sprintf("digital_only: %s", reason)
		}
		return hint, &BlockedError{
			Code:        ErrCodeDigitalOnly,
			Site:        host,
			Category:    ErrCodeDigitalOnly,
			BackendKind: backendKind,
			Reason:      reason,
			Cause:       ErrDigitalOnly,
		}
	}

	// force_browser / denied_connectors[] bypasses digital MCP and proceeds straight to Browser MCP.
	if routeRes.Decision == prodcap.RouteForceBrowser || routeRes.Mode == prodcap.RoutingModeForceBrowser {
		hint.BypassDigitalMCP = true
		hint.Candidates = nil
	}

	return hint, nil
}

func (e *Evaluator) notifyPolicyBlocked(
	ctx context.Context,
	req Request,
	op OperationKind,
	host, cleanURL, category string,
) {
	if e.policy == nil {
		return
	}
	accountID := resolveAccountID(ctx, req.AccountID)
	polReq := buildPolicyRequest(accountID, req, op, host, cleanURL, ListActionBlock, nil, true)
	polReq.Metadata["blocked_category"] = category
	_, _ = e.policy.Decide(ctx, polReq)
}

func buildPolicyRequest(
	accountID string,
	req Request,
	op OperationKind,
	host, cleanURL string,
	listMatch ListAction,
	integration *IntegrationHint,
	siteBlocked bool,
) ports.PolicyRequest {
	meta := make(map[string]string, len(req.Metadata)+10)
	for k, v := range req.Metadata {
		meta[k] = v
	}
	meta["site"] = host
	if cleanURL != "" {
		meta["page_url"] = cleanURL
	}
	meta["site_list_match"] = string(listMatch)
	meta["site_operation"] = string(op)
	if req.BackendKind != "" {
		meta["browser_backend"] = string(req.BackendKind)
		if tier := req.BackendKind.DefaultTier(); tier != "" {
			meta["browser_tier"] = string(tier)
		}
	}
	if req.FieldName != "" {
		meta["field_name"] = req.FieldName
	}
	if req.FieldType != "" {
		meta["field_type"] = req.FieldType
	}
	if siteBlocked {
		meta["site_blocked"] = "true"
	}
	if integration != nil && integration.Consulted {
		if integration.Decision != "" {
			meta["integration_route"] = string(integration.Decision)
		}
		if integration.Mode != "" {
			meta["integration_mode"] = string(integration.Mode)
		}
		if integration.ConnectorID != "" {
			meta["integration_connector"] = integration.ConnectorID
		}
	}

	argsMap := map[string]any{
		"site": host,
	}
	if cleanURL != "" {
		argsMap["url"] = cleanURL
	}
	rawArgs, _ := json.Marshal(argsMap)

	mode := req.Mode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}

	return ports.PolicyRequest{
		AccountID:      accountID,
		BotID:          strings.TrimSpace(req.BotID),
		ConversationID: strings.TrimSpace(req.ConversationID),
		RunID:          strings.TrimSpace(req.RunID),
		Origin:         strings.TrimSpace(req.Origin),
		Mode:           mode,
		Tainted:        req.Tainted,
		Call: ports.ToolCall{
			ID:        strings.TrimSpace(req.CallID),
			Name:      op.ToolName(),
			Arguments: rawArgs,
		},
		Kind:         defaultKindForOp(op, req.Kind),
		Site:         host,
		Target:       cleanURL,
		ReadOnlyHint: req.ReadOnlyHint,
		Metadata:     meta,
	}
}

func defaultKindForOp(op OperationKind, explicit ports.ActionKind) ports.ActionKind {
	if explicit != "" {
		return explicit
	}
	return ports.ActionKindChange
}

func (e *Evaluator) logOutcome(ctx context.Context, req Request, site string, op OperationKind, outcome, detail string) {
	if e.logger == nil {
		return
	}
	attrs := []any{
		slog.String("account_id", resolveAccountID(ctx, req.AccountID)),
		slog.String("bot_id", strings.TrimSpace(req.BotID)),
		slog.String("run_id", strings.TrimSpace(req.RunID)),
		slog.String("outcome", outcome),
		slog.String("operation", string(op)),
	}
	if site != "" {
		attrs = append(attrs, slog.String("site", site))
	}
	if req.BackendKind != "" {
		attrs = append(attrs, slog.String("backend_kind", string(req.BackendKind)))
	}
	if detail != "" {
		attrs = append(attrs, slog.String("detail", detail))
	}
	e.logger.InfoContext(ctx, sitePolicyLogEvent, attrs...)
}

func resolveAccountID(ctx context.Context, explicit string) string {
	if acct := strings.TrimSpace(explicit); acct != "" {
		return acct
	}
	if ctx != nil {
		if acct, ok := ports.AccountFromContext(ctx); ok {
			return strings.TrimSpace(acct)
		}
	}
	return ""
}

// SanitizeURL strips embedded userinfo, query strings, and fragments from
// rawURL and returns (cleanURL, normalizedLowercaseHost, lowercaseScheme).
// Secrets in query strings or userinfo are never returned.
func SanitizeURL(rawURL string) (cleanURL, host, scheme string) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || containsControlChars(trimmed) {
		return "", "", ""
	}
	if idx := strings.IndexAny(trimmed, "?#"); idx >= 0 {
		trimmed = strings.TrimSpace(trimmed[:idx])
	}
	if trimmed == "" {
		return "", "", ""
	}

	if explicit, hasScheme := extractExplicitScheme(trimmed); hasScheme {
		scheme = explicit
		if scheme != "http" && scheme != "https" {
			return scheme + "://[redacted]", "", scheme
		}
		u, err := url.Parse(trimmed)
		if err != nil {
			return "", "", scheme
		}
		u.User = nil
		u.RawQuery = ""
		u.ForceQuery = false
		u.Fragment = ""
		u.RawFragment = ""
		host = normalizeHostname(u.Hostname())
		if host == "" {
			return "", "", scheme
		}
		return u.String(), host, scheme
	}

	// Bare IPv6 literal (e.g. "fd00:ec2::254" or "::ffff:169.254.169.254").
	if addr, err := netip.ParseAddr(strings.Trim(trimmed, "[]")); err == nil {
		norm := normalizeHostname(addr.String())
		if addr.Is6() {
			return "https://[" + norm + "]", norm, "https"
		}
		return "https://" + norm, norm, "https"
	}

	// Bare domain or host[:port][/path] form.
	u, err := url.Parse("https://" + trimmed)
	if err != nil {
		return "", "", ""
	}
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	host = normalizeHostname(u.Hostname())
	if host == "" {
		return "", "", ""
	}
	return u.String(), host, "https"
}

// NormalizeHost extracts the canonical lowercase hostname without port,
// trailing dot, brackets, or IPv6 zone ID from a URL or bare host string.
func NormalizeHost(raw string) string {
	_, host, _ := SanitizeURL(raw)
	return host
}

func normalizeHostname(h string) string {
	s := strings.ToLower(strings.TrimSpace(h))
	s = strings.Trim(s, "[]")
	if idx := strings.IndexByte(s, '%'); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimRight(s, ".")
	if s == "" || strings.ContainsAny(s, " \t\r\n/\\") {
		return ""
	}
	return s
}

func extractExplicitScheme(raw string) (string, bool) {
	// Bare IPv6 literals (e.g. "fd00:ec2::254" or "[fd00:ec2::254]") contain colons
	// and must not be mistaken for a URL scheme.
	if _, err := netip.ParseAddr(strings.Trim(raw, "[]")); err == nil {
		return "", false
	}
	colon := strings.IndexByte(raw, ':')
	if colon <= 0 {
		return "", false
	}
	// Distinguish host:port (e.g. "example.com:8443/path") from scheme:rest.
	// RFC 3986 scheme = ALPHA *( ALPHA / DIGIT / "+" / "-" / "." ), and a bare
	// host:port has digits right after ":" whereas a URL scheme either has "://"
	// or a non-port suffix (e.g. "about:blank", "javascript:alert(1)", "data:text/html").
	prefix := raw[:colon]
	for i := 0; i < len(prefix); i++ {
		c := prefix[i]
		if i == 0 && !isASCIIAlpha(c) {
			return "", false
		}
		if !(isASCIIAlpha(c) || isASCIIDigit(c) || c == '+' || c == '-' || c == '.') {
			return "", false
		}
	}
	rest := raw[colon+1:]
	if strings.HasPrefix(rest, "//") {
		return strings.ToLower(prefix), true
	}
	// If prefix contains a dot (like "example.com:8080") and rest starts with a
	// port number, treat as host:port rather than a scheme.
	if strings.ContainsRune(prefix, '.') {
		if _, _, err := net.SplitHostPort(strings.SplitN(raw, "/", 2)[0]); err == nil {
			return "", false
		}
	}
	// Known colon-only schemes or non-numeric suffix after colon.
	lowerPrefix := strings.ToLower(prefix)
	switch lowerPrefix {
	case "about", "javascript", "data", "blob", "mailto", "tel", "view-source", "vbscript", "filesystem":
		return lowerPrefix, true
	}
	// If rest starts with digits only up to slash (e.g. localhost:8080), it's host:port.
	portPart := strings.SplitN(rest, "/", 2)[0]
	if portPart != "" && isAllDigits(portPart) {
		return "", false
	}
	return lowerPrefix, true
}

func hasAuthorityBackslash(raw string) bool {
	idx := strings.Index(raw, "://")
	if idx < 0 {
		return strings.ContainsRune(raw, '\\')
	}
	rest := raw[idx+3:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		rest = rest[:slash]
	}
	return strings.ContainsRune(rest, '\\')
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isAllDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return false
		}
	}
	return len(s) > 0
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func isIPLiteral(host string) bool {
	if _, err := netip.ParseAddr(host); err == nil {
		return true
	}
	_, ok := parseObfuscatedIPv4(host)
	return ok
}

func isBlockedMetadataIPHost(host string) bool {
	if addr, err := netip.ParseAddr(host); err == nil {
		return isBlockedMetadataIP(addr)
	}
	if addr, ok := parseObfuscatedIPv4(host); ok {
		return isBlockedMetadataIP(addr)
	}
	return false
}

func isBlockedMetadataIP(addr netip.Addr) bool {
	u := addr.WithZone("").Unmap()
	if u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() || u.IsUnspecified() {
		return true
	}
	if linkLocalV4Range.Contains(u) {
		return true
	}
	return u == awsIPv6IMDS || u == alibabaIMDS || u == oracleIMDS
}

// parseObfuscatedIPv4 catches BSD inet_aton forms (decimal, octal, hex, 1..4 parts)
// such as 2852039166 or 0xa9fea9fe (169.254.169.254) accepted by browsers.
func parseObfuscatedIPv4(host string) (netip.Addr, bool) {
	if host == "" || strings.Contains(host, ":") {
		return netip.Addr{}, false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 1 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		if part == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(part, 0, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var ip uint32
	switch len(vals) {
	case 1:
		if vals[0] > 0xffffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		ip = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{byte(ip >> 24), byte(ip >> 16), byte(ip >> 8), byte(ip)}), true
}

// MatchPattern reports whether host matches a domain or wildcard pattern.
//   - Exact domain ("chase.com") matches "chase.com" and any subdomain ("online.chase.com").
//   - Label-aware wildcards ("*.acme.test", "bank.*", "*.bank.*", "*.bank") match on
//     dot-separated label boundaries so "foodbank.org" does not falsely match "bank.*".
//   - Bare "*" is only accepted when allowBareWildcard is true (block/ask lists, never allow).
func MatchPattern(host, pattern string, allowBareWildcard bool) bool {
	normHost := normalizeHostname(host)
	if normHost == "" {
		return false
	}
	cp, ok := compilePattern(pattern, allowBareWildcard)
	if !ok {
		return false
	}
	return cp.matches(normHost)
}

func compilePattern(raw string, allowBareWildcard bool) (compiledPattern, bool) {
	pat := strings.ToLower(strings.TrimSpace(raw))
	if pat == "" || containsControlChars(pat) {
		return compiledPattern{}, false
	}
	// Strip scheme/path if a caller passed a full URL in a site list.
	if strings.Contains(pat, "://") {
		if u, err := url.Parse(pat); err == nil && u.Hostname() != "" {
			pat = strings.ToLower(u.Hostname())
		} else {
			return compiledPattern{}, false
		}
	} else if slash := strings.IndexAny(pat, "/?#"); slash >= 0 {
		pat = pat[:slash]
	}
	pat = strings.TrimRight(pat, ".")
	if pat == "" {
		return compiledPattern{}, false
	}
	if pat == "*" {
		if !allowBareWildcard {
			return compiledPattern{}, false
		}
		return compiledPattern{
			raw:        raw,
			normalized: "*",
			isWildcard: true,
			regex:      regexp.MustCompile(`^.+$`),
		}, true
	}
	if !strings.Contains(pat, "*") {
		return compiledPattern{
			raw:        raw,
			normalized: pat,
			exactApex:  true,
		}, true
	}

	// Build label-boundary regex from dot-separated segments.
	// Example: "*.bank.*" -> ^(?:[a-z0-9-]+\.)+bank(?:\.[a-z0-9-]+)+$
	// Example: "*.acme.test" -> ^(?:[a-z0-9-]+\.)+acme\.test$
	// Example: "bank.*" -> ^bank(?:\.[a-z0-9-]+)+$
	regexStr, ok := wildcardPatternToRegex(pat)
	if !ok {
		return compiledPattern{}, false
	}
	re, err := regexp.Compile(regexStr)
	if err != nil {
		return compiledPattern{}, false
	}
	return compiledPattern{
		raw:        raw,
		normalized: pat,
		isWildcard: true,
		regex:      re,
	}, true
}

func wildcardPatternToRegex(pat string) (string, bool) {
	labels := strings.Split(pat, ".")
	if len(labels) == 0 {
		return "", false
	}
	var b strings.Builder
	b.WriteString("^")
	for i, lbl := range labels {
		if lbl == "" {
			return "", false
		}
		if i > 0 {
			b.WriteString(`\.`)
		}
		if lbl == "*" {
			// Match one or more dot-separated labels.
			b.WriteString(`[a-z0-9-]+(?:\.[a-z0-9-]+)*`)
			continue
		}
		if strings.Contains(lbl, "*") {
			// Intra-label wildcard (e.g. "crm-*.acme.test").
			parts := strings.Split(lbl, "*")
			for j, part := range parts {
				if j > 0 {
					b.WriteString(`[a-z0-9-]*`)
				}
				b.WriteString(regexp.QuoteMeta(part))
			}
			continue
		}
		b.WriteString(regexp.QuoteMeta(lbl))
	}
	b.WriteString("$")
	return b.String(), true
}

func (cp compiledPattern) matches(normHost string) bool {
	if normHost == "" {
		return false
	}
	if cp.exactApex {
		return normHost == cp.normalized || strings.HasSuffix(normHost, "."+cp.normalized)
	}
	if cp.regex != nil {
		return cp.regex.MatchString(normHost)
	}
	return false
}

func patternToCELExpr(raw string, allowBareWildcard bool) (string, bool) {
	cp, ok := compilePattern(raw, allowBareWildcard)
	if !ok {
		return "", false
	}
	if cp.normalized == "*" {
		return `action.site != ""`, true
	}
	if cp.exactApex {
		return fmt.Sprintf(`action.site == %q || action.site.endsWith(%q)`, cp.normalized, "."+cp.normalized), true
	}
	reStr, ok := wildcardPatternToRegex(cp.normalized)
	if !ok {
		return "", false
	}
	return fmt.Sprintf(`action.site.matches(%q)`, reStr), true
}

func classifySiteLists(host string, lists SiteLists) ListAction {
	for _, pat := range lists.Block {
		if MatchPattern(host, pat, true) {
			return ListActionBlock
		}
	}
	for _, pat := range lists.Ask {
		if MatchPattern(host, pat, true) {
			return ListActionAsk
		}
	}
	for _, pat := range lists.Allow {
		if MatchPattern(host, pat, false) {
			return ListActionAllow
		}
	}
	return ListActionUnmatched
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
