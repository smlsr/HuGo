// Package prodcap defines the port interfaces, domain value types, validation
// helpers, and sentinel errors for CR-009 product capabilities (D-051..D-058):
//
//   - VersionPolicyStore (D-051, VERSIONING.md#V11)
//   - IntegrationCatalog (D-052, INTEGRATIONS.md)
//   - IntegrationDetector & DNSResolver (D-053, INTEGRATIONS.md)
//   - IntegrationRouter (D-054, INTEGRATIONS.md)
//   - ResearchGatherer (D-055, DOMAIN-FLOWS.md#F24)
//   - RoutineOrchestrator (D-056, DOMAIN-FLOWS.md#F25)
//   - MFABroker (D-057, DOMAIN-FLOWS.md#F26)
//   - CacheManager (D-058, DOMAIN-FLOWS.md#F27)
//
// Every interface depends only on standard library packages and pkg/ports so
// downstream cloud, daemon, and test packages can depend on interfaces and test
// against pkg/ports/prodcap/fake and pkg/ports/prodcap/conformance.
package prodcap

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Domain sentinel errors returned by prodcap port implementations.
var (
	// ErrCycleDetected indicates a routine DAG contains a dependency cycle.
	ErrCycleDetected = errors.New("prodcap: routine DAG contains a cycle")

	// ErrMFAAttemptCapExceeded indicates a site reached its anti-lockout MFA attempt cap.
	ErrMFAAttemptCapExceeded = errors.New("prodcap: MFA attempt cap exceeded; human takeover required")

	// ErrMFADisallowedSender indicates an inbound OTP message did not match the site sender allowlist.
	ErrMFADisallowedSender = errors.New("prodcap: OTP sender is not in site allowlist")

	// ErrMFAWindowExpired indicates an inbound OTP message fell outside the allowed freshness window.
	ErrMFAWindowExpired = errors.New("prodcap: OTP message outside allowed freshness window")

	// ErrMFAVaultSecretRequired indicates TOTP generation requires a vault_totp_secret_id reference.
	ErrMFAVaultSecretRequired = errors.New("prodcap: vault TOTP secret reference required")

	// ErrMFAChannelDisabled indicates mail or SMS OTP matching is disabled by site policy.
	ErrMFAChannelDisabled = errors.New("prodcap: OTP channel disabled by site MFA policy")

	// ErrProtectedCategory indicates a caller tried to clear or evict a protected storage category.
	ErrProtectedCategory = errors.New("prodcap: protected storage category cannot be evicted or cleared")

	// ErrPlaintextSecretRejected indicates a caller passed a raw secret instead of a secret reference.
	ErrPlaintextSecretRejected = errors.New("prodcap: plaintext secret rejected; pass a secret reference")
)

// --- 1. Client Version Policy (D-051, VERSIONING.md#V11) ---

// Platform identifies a HuGo client or runtime platform governed by client_version_policies.
type Platform string

const (
	PlatformMacOS   Platform = "macos"
	PlatformWindows Platform = "windows"
	PlatformLinux   Platform = "linux"
	PlatformIOS     Platform = "ios"
	PlatformAndroid Platform = "android"
	PlatformWeb     Platform = "web"
	PlatformHugod   Platform = "hugod"
)

// AllPlatforms enumerates every valid Platform in canonical order.
var AllPlatforms = []Platform{
	PlatformMacOS,
	PlatformWindows,
	PlatformLinux,
	PlatformIOS,
	PlatformAndroid,
	PlatformWeb,
	PlatformHugod,
}

// Valid reports whether p is a recognized Platform.
func (p Platform) Valid() bool {
	switch p {
	case PlatformMacOS, PlatformWindows, PlatformLinux, PlatformIOS, PlatformAndroid, PlatformWeb, PlatformHugod:
		return true
	default:
		return false
	}
}

// VersionStatus is the server evaluation outcome for a client version header.
type VersionStatus string

const (
	VersionOK                VersionStatus = "ok"
	VersionUpdateRecommended VersionStatus = "update_recommended"
	VersionUpdateRequired    VersionStatus = "update_required"
)

// Valid reports whether s is a recognized VersionStatus.
func (s VersionStatus) Valid() bool {
	switch s {
	case VersionOK, VersionUpdateRecommended, VersionUpdateRequired:
		return true
	default:
		return false
	}
}

// ClientVersionPolicy mirrors a global client_version_policies row.
type ClientVersionPolicy struct {
	Platform            Platform  `json:"platform"`
	MinSupportedVersion string    `json:"min_supported_version"`
	RecommendedVersion  string    `json:"recommended_version"`
	ForceUpdate         bool      `json:"force_update"`
	UpdateURL           string    `json:"update_url"`
	ReleaseNotesURL     string    `json:"release_notes_url,omitempty"`
	Message             string    `json:"message,omitempty"`
	UpdatedBy           string    `json:"updated_by"`
	UpdatedAt           time.Time `json:"updated_at"`
}

// ClientVersionEvaluation is the server's decision for a client's reported version.
type ClientVersionEvaluation struct {
	Platform            Platform      `json:"platform"`
	ClientVersion       string        `json:"client_version"`
	Status              VersionStatus `json:"status"`
	ForceUpdate         bool          `json:"force_update"`
	MinSupportedVersion string        `json:"min_supported_version"`
	RecommendedVersion  string        `json:"recommended_version"`
	UpdateURL           string        `json:"update_url"`
	ReleaseNotesURL     string        `json:"release_notes_url,omitempty"`
	Message             string        `json:"message,omitempty"`
}

// VersionPolicyStore manages global platform version policies and evaluates client versions.
type VersionPolicyStore interface {
	GetPolicy(ctx context.Context, platform Platform) (ClientVersionPolicy, error)
	UpsertPolicy(ctx context.Context, policy ClientVersionPolicy) error
	ListPolicies(ctx context.Context) ([]ClientVersionPolicy, error)
	EvaluateClient(ctx context.Context, platform Platform, clientVersion string) (ClientVersionEvaluation, error)
}

// CompareVersions compares two semantic or 4-tuple version strings (e.g. "1.2.3"
// or "1.2.3.4", with optional leading "v" and optional "-prerelease"/"+" build
// suffix). It returns -1 if a < b, 0 if a == b, and +1 if a > b.
func CompareVersions(a, b string) (int, error) {
	pa, preA, err := parseVersionParts(a)
	if err != nil {
		return 0, fmt.Errorf("%w: version %q: %v", ports.ErrInvalidInput, a, err)
	}
	pb, preB, err := parseVersionParts(b)
	if err != nil {
		return 0, fmt.Errorf("%w: version %q: %v", ports.ErrInvalidInput, b, err)
	}
	maxLen := len(pa)
	if len(pb) > maxLen {
		maxLen = len(pb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(pa) {
			va = pa[i]
		}
		if i < len(pb) {
			vb = pb[i]
		}
		if va < vb {
			return -1, nil
		}
		if va > vb {
			return 1, nil
		}
	}
	// Release > prerelease when numeric tuples match (semver precedence).
	switch {
	case preA == "" && preB != "":
		return 1, nil
	case preA != "" && preB == "":
		return -1, nil
	case preA < preB:
		return -1, nil
	case preA > preB:
		return 1, nil
	default:
		return 0, nil
	}
}

func parseVersionParts(raw string) ([]int, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, "", errors.New("empty version")
	}
	s = strings.TrimPrefix(s, "v")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	tokens := strings.Split(s, ".")
	if len(tokens) < 2 || len(tokens) > 4 {
		return nil, "", errors.New("expected 2..4 numeric components")
	}
	parts := make([]int, len(tokens))
	for i, tok := range tokens {
		if tok == "" {
			return nil, "", errors.New("empty numeric component")
		}
		n, err := strconv.Atoi(tok)
		if err != nil || n < 0 {
			return nil, "", fmt.Errorf("invalid numeric component %q", tok)
		}
		parts[i] = n
	}
	return parts, pre, nil
}

// EvaluatePolicy applies V11 update-gate precedence for a given ClientVersionPolicy.
func EvaluatePolicy(policy ClientVersionPolicy, clientVersion string) (ClientVersionEvaluation, error) {
	if !policy.Platform.Valid() {
		return ClientVersionEvaluation{}, fmt.Errorf("%w: invalid platform %q", ports.ErrInvalidInput, policy.Platform)
	}
	cmpMin, err := CompareVersions(clientVersion, policy.MinSupportedVersion)
	if err != nil {
		return ClientVersionEvaluation{}, err
	}
	cmpRec, err := CompareVersions(clientVersion, policy.RecommendedVersion)
	if err != nil {
		return ClientVersionEvaluation{}, err
	}

	eval := ClientVersionEvaluation{
		Platform:            policy.Platform,
		ClientVersion:       strings.TrimSpace(clientVersion),
		Status:              VersionOK,
		ForceUpdate:         false,
		MinSupportedVersion: policy.MinSupportedVersion,
		RecommendedVersion:  policy.RecommendedVersion,
		UpdateURL:           policy.UpdateURL,
		ReleaseNotesURL:     policy.ReleaseNotesURL,
		Message:             policy.Message,
	}
	switch {
	case cmpMin < 0:
		eval.Status = VersionUpdateRequired
		eval.ForceUpdate = true
	case cmpRec < 0:
		if policy.ForceUpdate {
			eval.Status = VersionUpdateRequired
			eval.ForceUpdate = true
		} else {
			eval.Status = VersionUpdateRecommended
		}
	}
	return eval, nil
}

// --- 2. Integration Catalog (D-052, INTEGRATIONS.md) ---

// ConnectorKind identifies the connector protocol family.
type ConnectorKind string

const (
	ConnectorKindMCP     ConnectorKind = "mcp"
	ConnectorKindOpenAPI ConnectorKind = "openapi"
	ConnectorKindA2A     ConnectorKind = "a2a"
	ConnectorKindTop20   ConnectorKind = "top20"
)

// Valid reports whether k is a recognized ConnectorKind.
func (k ConnectorKind) Valid() bool {
	switch k {
	case ConnectorKindMCP, ConnectorKindOpenAPI, ConnectorKindA2A, ConnectorKindTop20:
		return true
	default:
		return false
	}
}

// ConnectorTransport identifies how HuGo connects to a connector server.
type ConnectorTransport string

const (
	TransportStreamableHTTP ConnectorTransport = "streamable_http"
	TransportSSE            ConnectorTransport = "sse"
	TransportStdio          ConnectorTransport = "stdio"
)

// Valid reports whether t is a recognized ConnectorTransport.
func (t ConnectorTransport) Valid() bool {
	switch t {
	case TransportStreamableHTTP, TransportSSE, TransportStdio:
		return true
	default:
		return false
	}
}

// ConnectorAuthMethod identifies how a connector authenticates.
type ConnectorAuthMethod string

const (
	AuthMethodOAuth21 ConnectorAuthMethod = "oauth21"
	AuthMethodAPIKey  ConnectorAuthMethod = "api_key"
	AuthMethodOIDC    ConnectorAuthMethod = "oidc"
	AuthMethodNone    ConnectorAuthMethod = "none"
)

// Valid reports whether a is a recognized ConnectorAuthMethod.
func (a ConnectorAuthMethod) Valid() bool {
	switch a {
	case AuthMethodOAuth21, AuthMethodAPIKey, AuthMethodOIDC, AuthMethodNone:
		return true
	default:
		return false
	}
}

// ConnectorTrustTier identifies the verification provenance of a connector.
type ConnectorTrustTier string

const (
	TrustTierVerifiedFirstParty ConnectorTrustTier = "verified_first_party"
	TrustTierVerifiedVendor     ConnectorTrustTier = "verified_vendor"
	TrustTierCommunity          ConnectorTrustTier = "community"
)

// Valid reports whether t is a recognized ConnectorTrustTier.
func (t ConnectorTrustTier) Valid() bool {
	switch t {
	case TrustTierVerifiedFirstParty, TrustTierVerifiedVendor, TrustTierCommunity:
		return true
	default:
		return false
	}
}

// ToolAnnotation captures MCP tool safety hints used by policy defaults.
type ToolAnnotation struct {
	ReadOnlyHint    bool `json:"read_only_hint"`
	DestructiveHint bool `json:"destructive_hint"`
	OpenWorldHint   bool `json:"open_world_hint"`
	IdempotentHint  bool `json:"idempotent_hint"`
}

// IntegrationTemplate describes a curated Top-20 or catalog connector template.
type IntegrationTemplate struct {
	ID                 string                    `json:"id"`
	Slug               string                    `json:"slug"`
	VendorName         string                    `json:"vendor_name"`
	DisplayName        string                    `json:"display_name"`
	Category           string                    `json:"category"`
	Description        string                    `json:"description"`
	DomainPatterns     []string                  `json:"domain_patterns"`
	ConnectorKind      ConnectorKind             `json:"connector_kind"`
	EndpointURL        string                    `json:"endpoint_url"`
	Transport          ConnectorTransport        `json:"transport"`
	AuthMethod         ConnectorAuthMethod       `json:"auth_method"`
	TrustTier          ConnectorTrustTier        `json:"trust_tier"`
	DefaultScopes      []string                  `json:"default_scopes"`
	ToolAnnotations    map[string]ToolAnnotation `json:"tool_annotations"`
	Capabilities       []string                  `json:"capabilities"`
	PolicyDefaults     map[string]string         `json:"policy_defaults"`
	RequiredSecretRefs []string                  `json:"required_secret_refs"`
	SetupCardHint      string                    `json:"setup_card_hint,omitempty"`
	OfficialDocsURL    string                    `json:"official_docs_url,omitempty"`
}

// MaterializeRequest turns a template into a concrete server config using secret references only.
type MaterializeRequest struct {
	TemplateID       string            `json:"template_id"`
	AccountID        string            `json:"account_id"`
	BotID            string            `json:"bot_id,omitempty"`
	DisplayName      string            `json:"display_name,omitempty"`
	EndpointOverride string            `json:"endpoint_override,omitempty"`
	Scopes           []string          `json:"scopes,omitempty"`
	SecretRefs       map[string]string `json:"secret_refs,omitempty"`
}

// LogValue redacts secret references map entries so sensitive ref details do not spill into logs.
func (r MaterializeRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("template_id", r.TemplateID),
		slog.String("account_id", r.AccountID),
		slog.String("bot_id", r.BotID),
		slog.String("display_name", r.DisplayName),
		slog.Int("secret_ref_count", len(r.SecretRefs)),
	)
}

// ValidateSecretRef verifies that a value looks like a named secret reference
// (e.g. "vault:...", "secret:...", "env:...", "keychain:...") and not a raw secret.
func ValidateSecretRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return fmt.Errorf("%w: empty secret reference", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return fmt.Errorf("%w: secret reference must not contain whitespace", ErrPlaintextSecretRejected)
	}
	for _, prefix := range []string{"vault:", "secret:", "env:", "keychain:", "kms:"} {
		if strings.HasPrefix(trimmed, prefix) && len(trimmed) > len(prefix) {
			return nil
		}
	}
	return fmt.Errorf("%w: %q must use vault:/secret:/env:/keychain:/kms: prefix", ErrPlaintextSecretRejected, "[REDACTED]")
}

// MaterializedServerConfig is the materialized connector definition ready to bind to an MCP server.
type MaterializedServerConfig struct {
	TemplateID      string                    `json:"template_id"`
	Name            string                    `json:"name"`
	Kind            ConnectorKind             `json:"kind"`
	EndpointURL     string                    `json:"endpoint_url"`
	Transport       ConnectorTransport        `json:"transport"`
	AuthMethod      ConnectorAuthMethod       `json:"auth_method"`
	TrustTier       ConnectorTrustTier        `json:"trust_tier"`
	Scopes          []string                  `json:"scopes"`
	SecretRefs      map[string]string         `json:"secret_refs,omitempty"`
	ToolAnnotations map[string]ToolAnnotation `json:"tool_annotations"`
	PolicyDefaults  map[string]string         `json:"policy_defaults"`
}

// IntegrationCatalog serves curated Top-20 connector templates and materializes configs.
type IntegrationCatalog interface {
	ListTop20(ctx context.Context) ([]IntegrationTemplate, error)
	GetTemplate(ctx context.Context, id string) (IntegrationTemplate, error)
	MaterializeServerConfig(ctx context.Context, req MaterializeRequest) (MaterializedServerConfig, error)
}

// --- 3 & 4. Integration Discovery & DNS Resolver (D-053, INTEGRATIONS.md) ---

// DiscoveryProtocol identifies how an integration endpoint was discovered.
type DiscoveryProtocol string

const (
	ProtocolCloudDirectory   DiscoveryProtocol = "cloud_directory"
	ProtocolDNSTXT           DiscoveryProtocol = "dns_txt"
	ProtocolDNSSRV           DiscoveryProtocol = "dns_srv"
	ProtocolPoppy            DiscoveryProtocol = "poppy"
	ProtocolWellKnownMCP     DiscoveryProtocol = "well_known_mcp"
	ProtocolWellKnownAgent   DiscoveryProtocol = "well_known_agent"
	ProtocolWellKnownOpenAPI DiscoveryProtocol = "well_known_openapi"
	ProtocolHTTPLink         DiscoveryProtocol = "http_link"
)

// Valid reports whether p is a recognized DiscoveryProtocol.
func (p DiscoveryProtocol) Valid() bool {
	switch p {
	case ProtocolCloudDirectory, ProtocolDNSTXT, ProtocolDNSSRV, ProtocolPoppy,
		ProtocolWellKnownMCP, ProtocolWellKnownAgent, ProtocolWellKnownOpenAPI, ProtocolHTTPLink:
		return true
	default:
		return false
	}
}

// DiscoveryStatus tracks tenant approval state for a discovered integration.
type DiscoveryStatus string

const (
	DiscoveryStatusDiscovered DiscoveryStatus = "discovered"
	DiscoveryStatusApproved   DiscoveryStatus = "approved"
	DiscoveryStatusDenied     DiscoveryStatus = "denied"
)

// Valid reports whether s is a recognized DiscoveryStatus.
func (s DiscoveryStatus) Valid() bool {
	switch s {
	case DiscoveryStatusDiscovered, DiscoveryStatusApproved, DiscoveryStatusDenied:
		return true
	default:
		return false
	}
}

// DiscoveredCandidate represents one integration endpoint returned by an IntegrationDetector.
type DiscoveredCandidate struct {
	Domain         string              `json:"domain"`
	Protocol       DiscoveryProtocol   `json:"protocol"`
	EndpointURL    string              `json:"endpoint_url"`
	VendorName     string              `json:"vendor_name,omitempty"`
	Transport      ConnectorTransport  `json:"transport,omitempty"`
	AuthMethod     ConnectorAuthMethod `json:"auth_method,omitempty"`
	OriginVerified bool                `json:"origin_verified"`
	DNSSECValid    *bool               `json:"dnssec_valid,omitempty"`
	TrustTier      string              `json:"trust_tier"`
	Capabilities   []string            `json:"capabilities,omitempty"`
	Metadata       map[string]any      `json:"metadata,omitempty"`
	TTL            time.Duration       `json:"ttl,omitempty"`
}

// IntegrationDetector probes a single discovery protocol for a target domain.
type IntegrationDetector interface {
	Name() string
	Detect(ctx context.Context, domain string) ([]DiscoveredCandidate, error)
}

// SRVRecord mirrors net.SRV without requiring callers to import net in pure domain code.
type SRVRecord struct {
	Target   string `json:"target"`
	Port     uint16 `json:"port"`
	Priority uint16 `json:"priority"`
	Weight   uint16 `json:"weight"`
}

// DNSResolver abstracts TXT and SRV lookups so detectors stay offline-testable in CI.
type DNSResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupSRV(ctx context.Context, service, proto, name string) (cname string, addrs []*SRVRecord, err error)
}

// --- 5. Integration Router (D-054, INTEGRATIONS.md) ---

// RoutingMode is the tenant/bot policy governing digital vs browser execution for a domain.
type RoutingMode string

const (
	RoutingModeDigitalPreferred RoutingMode = "digital_preferred"
	RoutingModeAskOnDiscover    RoutingMode = "ask_on_discover"
	RoutingModeForceBrowser     RoutingMode = "force_browser"
	RoutingModeDigitalOnly      RoutingMode = "digital_only"
)

// Valid reports whether m is a recognized RoutingMode.
func (m RoutingMode) Valid() bool {
	switch m {
	case RoutingModeDigitalPreferred, RoutingModeAskOnDiscover, RoutingModeForceBrowser, RoutingModeDigitalOnly:
		return true
	default:
		return false
	}
}

// RouteDecision is the resolved execution route for a domain request.
type RouteDecision string

const (
	RouteDigital      RouteDecision = "digital"
	RouteAsk          RouteDecision = "ask"
	RouteForceBrowser RouteDecision = "force_browser"
	RouteDenied       RouteDecision = "denied"
)

// Valid reports whether d is a recognized RouteDecision.
func (d RouteDecision) Valid() bool {
	switch d {
	case RouteDigital, RouteAsk, RouteForceBrowser, RouteDenied:
		return true
	default:
		return false
	}
}

// RouteResult summarizes the router's decision for (account, bot, domain).
type RouteResult struct {
	Domain      string                `json:"domain"`
	Decision    RouteDecision         `json:"decision"`
	Mode        RoutingMode           `json:"mode"`
	ConnectorID string                `json:"connector_id,omitempty"`
	EndpointURL string                `json:"endpoint_url,omitempty"`
	Protocol    DiscoveryProtocol     `json:"protocol,omitempty"`
	TrustTier   string                `json:"trust_tier,omitempty"`
	Reason      string                `json:"reason,omitempty"`
	Candidates  []DiscoveredCandidate `json:"candidates,omitempty"`
}

// IntegrationRouter resolves whether a domain action uses a digital connector, asks,
// forces browser automation, or denies execution.
type IntegrationRouter interface {
	ResolveRoute(ctx context.Context, accountID, botID, domain string) (RouteResult, error)
}

// --- 6. Research Gatherer (D-055, DOMAIN-FLOWS.md#F24) ---

// ResearchStatus tracks the lifecycle of a research bundle.
type ResearchStatus string

const (
	ResearchStatusDecomposing  ResearchStatus = "decomposing"
	ResearchStatusGathering    ResearchStatus = "gathering"
	ResearchStatusSynthesizing ResearchStatus = "synthesizing"
	ResearchStatusDone         ResearchStatus = "done"
	ResearchStatusFailed       ResearchStatus = "failed"
)

// Valid reports whether s is a recognized ResearchStatus.
func (s ResearchStatus) Valid() bool {
	switch s {
	case ResearchStatusDecomposing, ResearchStatusGathering, ResearchStatusSynthesizing, ResearchStatusDone, ResearchStatusFailed:
		return true
	default:
		return false
	}
}

// ArtifactFormat identifies the compiled deliverable format for a research bundle.
type ArtifactFormat string

const (
	ArtifactFormatMD   ArtifactFormat = "md"
	ArtifactFormatHTML ArtifactFormat = "html"
	ArtifactFormatPDF  ArtifactFormat = "pdf"
)

// Valid reports whether f is a recognized ArtifactFormat.
func (f ArtifactFormat) Valid() bool {
	switch f {
	case ArtifactFormatMD, ArtifactFormatHTML, ArtifactFormatPDF:
		return true
	default:
		return false
	}
}

// StorageTier identifies where an object or bundle is stored.
type StorageTier string

const (
	StorageTierCloud      StorageTier = "cloud"
	StorageTierHost       StorageTier = "host"
	StorageTierLocalCache StorageTier = "local_cache"
)

// Valid reports whether t is a recognized StorageTier.
func (t StorageTier) Valid() bool {
	switch t {
	case StorageTierCloud, StorageTierHost, StorageTierLocalCache:
		return true
	default:
		return false
	}
}

// ValidDefault reports whether t is a valid default policy/bundle storage tier (cloud|host).
func (t StorageTier) ValidDefault() bool {
	return t == StorageTierCloud || t == StorageTierHost
}

// SourceKind identifies the origin class of a research gatherer source.
type SourceKind string

const (
	SourceKindWeb  SourceKind = "web"
	SourceKindMCP  SourceKind = "mcp"
	SourceKindMail SourceKind = "mail"
	SourceKindDoc  SourceKind = "doc"
	SourceKindFile SourceKind = "file"
)

// Valid reports whether k is a recognized SourceKind.
func (k SourceKind) Valid() bool {
	switch k {
	case SourceKindWeb, SourceKindMCP, SourceKindMail, SourceKindDoc, SourceKindFile:
		return true
	default:
		return false
	}
}

// NoteConfidence rates the evidentiary strength of a gatherer note.
type NoteConfidence string

const (
	NoteConfidenceHigh   NoteConfidence = "high"
	NoteConfidenceMedium NoteConfidence = "medium"
	NoteConfidenceLow    NoteConfidence = "low"
)

// Valid reports whether c is a recognized NoteConfidence.
func (c NoteConfidence) Valid() bool {
	switch c {
	case NoteConfidenceHigh, NoteConfidenceMedium, NoteConfidenceLow:
		return true
	default:
		return false
	}
}

// Contradiction records conflicting claims surfaced during research synthesis.
type Contradiction struct {
	Topic      string `json:"topic"`
	ClaimA     string `json:"claim_a"`
	SourceA    string `json:"source_a"`
	ClaimB     string `json:"claim_b"`
	SourceB    string `json:"source_b"`
	Resolution string `json:"resolution,omitempty"`
}

// StartBundleRequest starts an off-context research bundle.
type StartBundleRequest struct {
	AccountID      string         `json:"account_id"`
	BotID          string         `json:"bot_id"`
	ConversationID string         `json:"conversation_id,omitempty"`
	RunID          string         `json:"run_id,omitempty"`
	Title          string         `json:"title"`
	Query          string         `json:"query"`
	ArtifactFormat ArtifactFormat `json:"artifact_format"`
	StorageTier    StorageTier    `json:"storage_tier"`
	SubQuestions   []string       `json:"sub_questions,omitempty"`
}

// ResearchBundleView summarizes the current state of a research bundle.
type ResearchBundleView struct {
	ID              string          `json:"id"`
	AccountID       string          `json:"account_id"`
	BotID           string          `json:"bot_id"`
	ConversationID  string          `json:"conversation_id,omitempty"`
	RunID           string          `json:"run_id,omitempty"`
	Title           string          `json:"title"`
	Query           string          `json:"query"`
	Status          ResearchStatus  `json:"status"`
	SubQuestions    []string        `json:"sub_questions"`
	Contradictions  []Contradiction `json:"contradictions"`
	SourceCount     int             `json:"source_count"`
	NoteCount       int             `json:"note_count"`
	ArtifactBlobSHA string          `json:"artifact_blob_sha,omitempty"`
	ArtifactFormat  ArtifactFormat  `json:"artifact_format"`
	StorageTier     StorageTier     `json:"storage_tier"`
	CreatedAt       time.Time       `json:"created_at"`
	UpdatedAt       time.Time       `json:"updated_at"`
}

// CompiledDeliverable describes a compiled research artifact (Markdown/HTML/PDF).
type CompiledDeliverable struct {
	BundleID       string          `json:"bundle_id"`
	Format         ArtifactFormat  `json:"format"`
	BlobSHA        string          `json:"blob_sha"`
	ContentType    string          `json:"content_type"`
	SizeBytes      int64           `json:"size_bytes"`
	Title          string          `json:"title"`
	Summary        string          `json:"summary"`
	Citations      []string        `json:"citations"`
	Contradictions []Contradiction `json:"contradictions"`
	CompiledAt     time.Time       `json:"compiled_at"`
}

// ResearchGatherer orchestrates off-context deep-research bundles and deliverables.
type ResearchGatherer interface {
	StartBundle(ctx context.Context, req StartBundleRequest) (ResearchBundleView, error)
	Status(ctx context.Context, bundleID string) (ResearchBundleView, error)
	Cancel(ctx context.Context, bundleID string) error
	CompileDeliverable(ctx context.Context, bundleID string, format ArtifactFormat) (CompiledDeliverable, error)
}

// --- 7. Routine Orchestrator (D-056, DOMAIN-FLOWS.md#F25) ---

// WorkflowMode controls whether a routine runs a single prompt or a step DAG.
type WorkflowMode string

const (
	WorkflowModeSingle WorkflowMode = "single"
	WorkflowModeDAG    WorkflowMode = "dag"
)

// Valid reports whether m is a recognized WorkflowMode.
func (m WorkflowMode) Valid() bool {
	return m == WorkflowModeSingle || m == WorkflowModeDAG
}

// StepFailureAction governs how a DAG continues when a step fails.
type StepFailureAction string

const (
	StepFailureContinue StepFailureAction = "continue"
	StepFailureAbort    StepFailureAction = "abort"
	StepFailureFallback StepFailureAction = "fallback"
)

// Valid reports whether a is a recognized StepFailureAction.
func (a StepFailureAction) Valid() bool {
	switch a {
	case StepFailureContinue, StepFailureAbort, StepFailureFallback:
		return true
	default:
		return false
	}
}

// StepRunStatus tracks execution state for a single routine step run.
type StepRunStatus string

const (
	StepRunPending         StepRunStatus = "pending"
	StepRunRunning         StepRunStatus = "running"
	StepRunWaitingApproval StepRunStatus = "waiting_approval"
	StepRunDone            StepRunStatus = "done"
	StepRunFailed          StepRunStatus = "failed"
	StepRunSkipped         StepRunStatus = "skipped"
)

// Valid reports whether s is a recognized StepRunStatus.
func (s StepRunStatus) Valid() bool {
	switch s {
	case StepRunPending, StepRunRunning, StepRunWaitingApproval, StepRunDone, StepRunFailed, StepRunSkipped:
		return true
	default:
		return false
	}
}

// DAGStepSpec describes one node in a multi-step routine DAG.
type DAGStepSpec struct {
	ID           string            `json:"id,omitempty"`
	StepKey      string            `json:"step_key"`
	Title        string            `json:"title"`
	StepOrder    int               `json:"step_order"`
	DependsOn    []string          `json:"depends_on"`
	ConditionCEL string            `json:"condition_cel,omitempty"`
	ToolOrPrompt map[string]any    `json:"tool_or_prompt"`
	TimeoutSec   int               `json:"timeout_sec"`
	RetryPolicy  map[string]any    `json:"retry_policy,omitempty"`
	OnFailure    StepFailureAction `json:"on_failure"`
}

// DAGValidationResult reports topological waves or validation/cycle errors.
type DAGValidationResult struct {
	Valid  bool       `json:"valid"`
	Waves  [][]string `json:"waves,omitempty"`
	Cycle  []string   `json:"cycle,omitempty"`
	Errors []string   `json:"errors,omitempty"`
}

// DAGExecuteRequest invokes a routine DAG for one fire_id.
type DAGExecuteRequest struct {
	AccountID        string         `json:"account_id"`
	RoutineID        string         `json:"routine_id"`
	FireID           string         `json:"fire_id"`
	BriefingTemplate string         `json:"briefing_template,omitempty"`
	Steps            []DAGStepSpec  `json:"steps"`
	Inputs           map[string]any `json:"inputs,omitempty"`
}

// StepRunRecord reports the outcome of one routine step execution.
type StepRunRecord struct {
	ID            string        `json:"id"`
	AccountID     string        `json:"account_id"`
	FireID        string        `json:"fire_id"`
	RoutineID     string        `json:"routine_id"`
	StepID        string        `json:"step_id"`
	StepKey       string        `json:"step_key"`
	Status        StepRunStatus `json:"status"`
	Attempt       int           `json:"attempt"`
	OutputBlobSHA string        `json:"output_blob_sha,omitempty"`
	OutputSummary string        `json:"output_summary,omitempty"`
	ErrorCode     string        `json:"error_code,omitempty"`
	StartedAt     *time.Time    `json:"started_at,omitempty"`
	FinishedAt    *time.Time    `json:"finished_at,omitempty"`
}

// DAGExecutionSummary summarizes a full DAG fire including consolidated briefing.
type DAGExecutionSummary struct {
	FireID           string          `json:"fire_id"`
	RoutineID        string          `json:"routine_id"`
	Status           StepRunStatus   `json:"status"`
	StepsTotal       int             `json:"steps_total"`
	StepsDone        int             `json:"steps_done"`
	StepsFailed      int             `json:"steps_failed"`
	StepsSkipped     int             `json:"steps_skipped"`
	PendingApprovals int             `json:"pending_approvals"`
	BriefingSummary  string          `json:"briefing_summary,omitempty"`
	BriefingBlobSHA  string          `json:"briefing_blob_sha,omitempty"`
	StepRuns         []StepRunRecord `json:"step_runs"`
}

// RoutineOrchestrator validates and executes multi-step routine DAGs.
type RoutineOrchestrator interface {
	ValidateDAG(ctx context.Context, steps []DAGStepSpec) (DAGValidationResult, error)
	ExecuteDAG(ctx context.Context, req DAGExecuteRequest) (DAGExecutionSummary, error)
	StepRuns(ctx context.Context, routineID, fireID string) ([]StepRunRecord, error)
}

// --- 8. MFA Broker (D-057, DOMAIN-FLOWS.md#F26) ---

// MFAStrategy identifies one of the 4 layered MFA resolution paths.
type MFAStrategy string

const (
	MFAStrategyTrustedHostProfile MFAStrategy = "trusted_host_profile"
	MFAStrategyVaultTOTP          MFAStrategy = "vault_totp"
	MFAStrategyScopedOTPMatch     MFAStrategy = "scoped_otp_match"
	MFAStrategyHITLQuickEntry     MFAStrategy = "hitl_quick_entry"
)

// Valid reports whether s is a recognized MFAStrategy.
func (s MFAStrategy) Valid() bool {
	switch s {
	case MFAStrategyTrustedHostProfile, MFAStrategyVaultTOTP, MFAStrategyScopedOTPMatch, MFAStrategyHITLQuickEntry:
		return true
	default:
		return false
	}
}

// OTPChannel identifies the inbound message channel for scoped OTP matching.
type OTPChannel string

const (
	OTPChannelMail OTPChannel = "mail"
	OTPChannelSMS  OTPChannel = "sms"
)

// Valid reports whether c is a recognized OTPChannel.
func (c OTPChannel) Valid() bool {
	return c == OTPChannelMail || c == OTPChannelSMS
}

// MFAStrategyRequest queries which MFA layer applies for (account, bot, domain).
type MFAStrategyRequest struct {
	AccountID           string `json:"account_id"`
	BotID               string `json:"bot_id,omitempty"`
	Domain              string `json:"domain"`
	HasLocalHostProfile bool   `json:"has_local_host_profile"`
}

// MFAStrategyDecision returns the selected MFA layer and policy guardrails.
type MFAStrategyDecision struct {
	Strategy          MFAStrategy `json:"strategy"`
	Domain            string      `json:"domain"`
	VaultTOTPSecretID string      `json:"vault_totp_secret_id,omitempty"`
	AllowMailOTP      bool        `json:"allow_mail_otp"`
	AllowSMSOTP       bool        `json:"allow_sms_otp"`
	SenderAllowlist   []string    `json:"sender_allowlist,omitempty"`
	OTPWindowSec      int         `json:"otp_window_sec"`
	MaxAttempts       int         `json:"max_attempts"`
	AttemptsRemaining int         `json:"attempts_remaining"`
}

// LogValue redacts VaultTOTPSecretID so vault secret references do not enter logs.
func (d MFAStrategyDecision) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("strategy", string(d.Strategy)),
		slog.String("domain", d.Domain),
		slog.Bool("has_vault_totp", strings.TrimSpace(d.VaultTOTPSecretID) != ""),
		slog.Bool("allow_mail_otp", d.AllowMailOTP),
		slog.Bool("allow_sms_otp", d.AllowSMSOTP),
		slog.Int("max_attempts", d.MaxAttempts),
		slog.Int("attempts_remaining", d.AttemptsRemaining),
	)
}

// TOTPRequest requests an RFC 6238 TOTP code using a vault credential reference.
type TOTPRequest struct {
	AccountID         string    `json:"account_id"`
	BotID             string    `json:"bot_id,omitempty"`
	Domain            string    `json:"domain"`
	VaultTOTPSecretID string    `json:"vault_totp_secret_id"`
	At                time.Time `json:"at,omitempty"`
}

// LogValue redacts VaultTOTPSecretID so vault secret references do not enter logs.
func (r TOTPRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", r.AccountID),
		slog.String("bot_id", r.BotID),
		slog.String("domain", r.Domain),
		slog.Bool("has_vault_totp", strings.TrimSpace(r.VaultTOTPSecretID) != ""),
	)
}

// ScopedOTPRequest extracts an ephemeral OTP code from an allowlisted, time-bounded message.
type ScopedOTPRequest struct {
	AccountID  string     `json:"account_id"`
	BotID      string     `json:"bot_id,omitempty"`
	Domain     string     `json:"domain"`
	Channel    OTPChannel `json:"channel"`
	Sender     string     `json:"sender"`
	ReceivedAt time.Time  `json:"received_at"`
	Body       string     `json:"-"` // Never serialize or log raw OTP message content.
}

// LogValue redacts Body so OTP message bodies never enter logs.
func (r ScopedOTPRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", r.AccountID),
		slog.String("bot_id", r.BotID),
		slog.String("domain", r.Domain),
		slog.String("channel", string(r.Channel)),
		slog.String("sender", r.Sender),
		slog.String("body", "[REDACTED]"),
	)
}

// HITLCodeSubmission records an ephemeral MFA code entered by a human via quick-entry.
type HITLCodeSubmission struct {
	AccountID   string `json:"account_id"`
	BotID       string `json:"bot_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
	Domain      string `json:"domain"`
	ChallengeID string `json:"challenge_id"`
	Code        string `json:"-"` // Ephemeral; never persisted, serialized, or logged.
	SubmittedBy string `json:"submitted_by"`
}

// LogValue redacts Code so human-entered MFA codes never enter logs.
func (s HITLCodeSubmission) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("account_id", s.AccountID),
		slog.String("bot_id", s.BotID),
		slog.String("run_id", s.RunID),
		slog.String("domain", s.Domain),
		slog.String("challenge_id", s.ChallengeID),
		slog.String("code", "[REDACTED]"),
		slog.String("submitted_by", s.SubmittedBy),
	)
}

// MFACodeResult carries an ephemeral resolved MFA code in memory only.
type MFACodeResult struct {
	Strategy          MFAStrategy `json:"strategy"`
	Code              string      `json:"-"` // Ephemeral; never serialized or logged.
	ExpiresAt         time.Time   `json:"expires_at"`
	Attempt           int         `json:"attempt"`
	AttemptsRemaining int         `json:"attempts_remaining"`
}

// LogValue redacts Code so resolved TOTP/OTP codes never enter structured logs.
func (r MFACodeResult) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("strategy", string(r.Strategy)),
		slog.String("code", "[REDACTED]"),
		slog.Int("attempt", r.Attempt),
		slog.Int("attempts_remaining", r.AttemptsRemaining),
	)
}

// MFABroker resolves site MFA challenges using the 4-layer strategy while keeping
// codes ephemeral and enforcing anti-lockout attempt caps.
type MFABroker interface {
	ResolveStrategy(ctx context.Context, req MFAStrategyRequest) (MFAStrategyDecision, error)
	GenerateTOTP(ctx context.Context, req TOTPRequest) (MFACodeResult, error)
	MatchScopedOTP(ctx context.Context, req ScopedOTPRequest) (MFACodeResult, error)
	SubmitHITLCode(ctx context.Context, req HITLCodeSubmission) (MFACodeResult, error)
}

// --- 9. Storage & Cache Manager (D-058, DOMAIN-FLOWS.md#F27) ---

// StorageCategory classifies local cache / host storage objects.
type StorageCategory string

const (
	CategoryArtifacts    StorageCategory = "artifacts"
	CategoryRecordings   StorageCategory = "recordings"
	CategoryBrowserCache StorageCategory = "browser_cache"
	CategorySkillVenvs   StorageCategory = "skill_venvs"
	CategoryOfflineDB    StorageCategory = "offline_db"
	CategoryLogsTemp     StorageCategory = "logs_temp"

	// ProtectedAuthProfilesCategory names the browser auth profiles bucket that
	// cache clearing and LRU eviction must NEVER touch.
	ProtectedAuthProfilesCategory StorageCategory = "browser_auth_profiles"
)

// AllStorageCategories enumerates the 6 evictable/tiered storage_object_tiers categories.
var AllStorageCategories = []StorageCategory{
	CategoryArtifacts,
	CategoryRecordings,
	CategoryBrowserCache,
	CategorySkillVenvs,
	CategoryOfflineDB,
	CategoryLogsTemp,
}

// Valid reports whether c is one of the 6 schema-defined storage_object_tiers categories.
func (c StorageCategory) Valid() bool {
	switch c {
	case CategoryArtifacts, CategoryRecordings, CategoryBrowserCache, CategorySkillVenvs, CategoryOfflineDB, CategoryLogsTemp:
		return true
	default:
		return false
	}
}

// StorageCategoryUsage aggregates disk usage for one StorageCategory on a device.
type StorageCategoryUsage struct {
	Category       StorageCategory `json:"category"`
	TotalBytes     int64           `json:"total_bytes"`
	PinnedBytes    int64           `json:"pinned_bytes"`
	EvictableBytes int64           `json:"evictable_bytes"`
	ObjectCount    int             `json:"object_count"`
}

// CacheSummary reports storage policy and per-category disk usage for a device.
type CacheSummary struct {
	AccountID           string                 `json:"account_id"`
	DeviceID            string                 `json:"device_id"`
	DefaultTier         StorageTier            `json:"default_tier"`
	CacheCapBytes       int64                  `json:"cache_cap_bytes"`
	TotalBytes          int64                  `json:"total_bytes"`
	LocalCacheBytes     int64                  `json:"local_cache_bytes"`
	PinnedBytes         int64                  `json:"pinned_bytes"`
	EvictableBytes      int64                  `json:"evictable_bytes"`
	ProtectAuthProfiles bool                   `json:"protect_auth_profiles"`
	Categories          []StorageCategoryUsage `json:"categories"`
	UpdatedAt           time.Time              `json:"updated_at"`
}

// StorageObject represents one tracked object in storage_object_tiers.
type StorageObject struct {
	ID             string          `json:"id"`
	AccountID      string          `json:"account_id"`
	DeviceID       string          `json:"device_id"`
	BlobSHA        string          `json:"blob_sha"`
	Category       StorageCategory `json:"category"`
	Tier           StorageTier     `json:"tier"`
	SizeBytes      int64           `json:"size_bytes"`
	Pinned         bool            `json:"pinned"`
	CloudSynced    bool            `json:"cloud_synced"`
	LastAccessedAt time.Time       `json:"last_accessed_at"`
}

// ListObjectsFilter scopes CacheManager.ListObjects queries.
type ListObjectsFilter struct {
	Category   StorageCategory
	Tier       StorageTier
	PinnedOnly *bool
	Limit      int
}

// EvictionResult summarizes a ClearCache or RunEviction pass.
type EvictionResult struct {
	DeviceID                  string `json:"device_id"`
	EvictedCount              int    `json:"evicted_count"`
	FreedBytes                int64  `json:"freed_bytes"`
	RemainingBytes            int64  `json:"remaining_bytes"`
	SkippedPinned             int    `json:"skipped_pinned"`
	SkippedUnsynced           int    `json:"skipped_unsynced"`
	ProtectedAuthProfilesKept bool   `json:"protected_auth_profiles_kept"`
}

// CacheManager manages Cloud-first storage policies, object pinning, and LRU cache eviction.
type CacheManager interface {
	Summary(ctx context.Context, deviceID string) (CacheSummary, error)
	ListObjects(ctx context.Context, deviceID string, filter ListObjectsFilter) ([]StorageObject, error)
	Pin(ctx context.Context, deviceID, blobSHA string) error
	Unpin(ctx context.Context, deviceID, blobSHA string) error
	SetCap(ctx context.Context, deviceID string, capBytes int64) error
	ClearCache(ctx context.Context, deviceID string, categories []StorageCategory) (EvictionResult, error)
	RunEviction(ctx context.Context, deviceID string) (EvictionResult, error)
}
