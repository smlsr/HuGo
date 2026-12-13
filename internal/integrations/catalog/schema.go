package catalog

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// CurrentSchemaVersion is the supported YAML manifest schema version.
	CurrentSchemaVersion = 1

	// LogEvent is the structured slog event name emitted by this package.
	LogEvent = "cap.cap_top20_catalog"
)

// ErrManifestInvalid reports a schema or safety violation in a catalog manifest.
var ErrManifestInvalid = errors.New("integration catalog: invalid manifest")

// CanonicalTop20IDs lists the 20 canonical HuGo baked-in default integration
// connector IDs in deterministic catalog rank order (docs/spec/INTEGRATIONS.md).
var CanonicalTop20IDs = []string{
	"mail",
	"web",
	"calendar",
	"slack",
	"teams",
	"github",
	"jira",
	"confluence",
	"linear",
	"notion",
	"google-workspace",
	"microsoft-365",
	"crm",
	"zendesk",
	"stripe",
	"meetings",
	"discord",
	"cloud-storage",
	"vault-mfa",
	"research-news",
}

var (
	connectorIDRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)
	domainPatternRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	placeholderRe   = regexp.MustCompile(`\$\{[^}]+\}`)
	secretNameRe    = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,63}$`)
	toolNameRe      = regexp.MustCompile(`^[a-z][a-z0-9_]{1,63}$`)
)

// ActionKind classifies a connector tool's risk surface for policy defaults.
type ActionKind string

const (
	ActionKindRead   ActionKind = "read"
	ActionKindChange ActionKind = "change"
	ActionKindSend   ActionKind = "send"
	ActionKindPay    ActionKind = "pay"
	ActionKindDelete ActionKind = "delete"
	ActionKindExec   ActionKind = "exec"
	ActionKindAuth   ActionKind = "auth"
)

// Valid reports whether k is a recognized ActionKind.
func (k ActionKind) Valid() bool {
	switch k {
	case ActionKindRead, ActionKindChange, ActionKindSend, ActionKindPay, ActionKindDelete, ActionKindExec, ActionKindAuth:
		return true
	default:
		return false
	}
}

// RequiresApprovalByDefault reports whether tools of this ActionKind must never
// default to "allow" (pay, send, delete, auth, exec always require approval).
func (k ActionKind) RequiresApprovalByDefault() bool {
	switch k {
	case ActionKindSend, ActionKindPay, ActionKindDelete, ActionKindExec, ActionKindAuth:
		return true
	default:
		return false
	}
}

// SetupAuthFlow describes the onboarding flow rendered by a 1-click setup card.
type SetupAuthFlow string

const (
	SetupAuthFlowOAuth21    SetupAuthFlow = "oauth21"
	SetupAuthFlowAPIKey     SetupAuthFlow = "api_key"
	SetupAuthFlowLocalVault SetupAuthFlow = "local_vault"
	SetupAuthFlowBuiltin    SetupAuthFlow = "builtin"
)

// Valid reports whether f is a recognized SetupAuthFlow.
func (f SetupAuthFlow) Valid() bool {
	switch f {
	case SetupAuthFlowOAuth21, SetupAuthFlowAPIKey, SetupAuthFlowLocalVault, SetupAuthFlowBuiltin:
		return true
	default:
		return false
	}
}

// ToolAnnotationsSpec defines explicit MCP tool safety annotations in YAML.
// Pointer fields enforce that every annotation is explicitly declared in YAML
// rather than silently defaulting to Go's zero value.
type ToolAnnotationsSpec struct {
	ReadOnlyHint    *bool `yaml:"readOnlyHint" json:"readOnlyHint"`
	DestructiveHint *bool `yaml:"destructiveHint" json:"destructiveHint"`
	OpenWorldHint   *bool `yaml:"openWorldHint" json:"openWorldHint"`
	IdempotentHint  *bool `yaml:"idempotentHint" json:"idempotentHint"`
}

// ToPortAnnotation converts validated annotations to prodcap.ToolAnnotation.
func (a ToolAnnotationsSpec) ToPortAnnotation() prodcap.ToolAnnotation {
	return prodcap.ToolAnnotation{
		ReadOnlyHint:    a.ReadOnlyHint != nil && *a.ReadOnlyHint,
		DestructiveHint: a.DestructiveHint != nil && *a.DestructiveHint,
		OpenWorldHint:   a.OpenWorldHint != nil && *a.OpenWorldHint,
		IdempotentHint:  a.IdempotentHint != nil && *a.IdempotentHint,
	}
}

func (a ToolAnnotationsSpec) clone() ToolAnnotationsSpec {
	var cp ToolAnnotationsSpec
	if a.ReadOnlyHint != nil {
		v := *a.ReadOnlyHint
		cp.ReadOnlyHint = &v
	}
	if a.DestructiveHint != nil {
		v := *a.DestructiveHint
		cp.DestructiveHint = &v
	}
	if a.OpenWorldHint != nil {
		v := *a.OpenWorldHint
		cp.OpenWorldHint = &v
	}
	if a.IdempotentHint != nil {
		v := *a.IdempotentHint
		cp.IdempotentHint = &v
	}
	return cp
}

// SecretSpec declares a non-secret credential requirement for a connector.
type SecretSpec struct {
	Name              string `yaml:"name" json:"name"`
	Label             string `yaml:"label" json:"label"`
	Help              string `yaml:"help" json:"help"`
	RecommendedScheme string `yaml:"recommended_scheme" json:"recommended_scheme"`
	Required          bool   `yaml:"required" json:"required"`
	Header            string `yaml:"header,omitempty" json:"header,omitempty"`
	HeaderPrefix      string `yaml:"header_prefix,omitempty" json:"header_prefix,omitempty"`
	EnvVar            string `yaml:"env_var,omitempty" json:"env_var,omitempty"`
}

// ToolSpec declares one tool exposed by a Top-20 connector together with its
// explicit MCP annotations and default policy decision.
type ToolSpec struct {
	Name        string              `yaml:"name" json:"name"`
	Title       string              `yaml:"title" json:"title"`
	Description string              `yaml:"description" json:"description"`
	Policy      registry.ToolPolicy `yaml:"policy" json:"policy"`
	ActionKind  ActionKind          `yaml:"action_kind" json:"action_kind"`
	Annotations ToolAnnotationsSpec `yaml:"annotations" json:"annotations"`
}

func (t ToolSpec) clone() ToolSpec {
	cp := t
	cp.Annotations = t.Annotations.clone()
	return cp
}

// SetupFieldSpec declares one field on the connector's 1-click setup card.
type SetupFieldSpec struct {
	Key         string `yaml:"key" json:"key"`
	Label       string `yaml:"label" json:"label"`
	InputKind   string `yaml:"input_kind" json:"input_kind"`
	Placeholder string `yaml:"placeholder" json:"placeholder"`
	Required    bool   `yaml:"required" json:"required"`
	Help        string `yaml:"help" json:"help"`
}

// SetupCardSchema defines the 1-click setup card rendered in S37 Integrations UI.
type SetupCardSchema struct {
	CTALabel string           `yaml:"cta_label" json:"cta_label"`
	TestID   string           `yaml:"test_id" json:"test_id"`
	Hint     string           `yaml:"hint" json:"hint"`
	AuthFlow SetupAuthFlow    `yaml:"auth_flow" json:"auth_flow"`
	Fields   []SetupFieldSpec `yaml:"fields" json:"fields"`
}

func (s SetupCardSchema) clone() SetupCardSchema {
	cp := s
	if len(s.Fields) > 0 {
		cp.Fields = slices.Clone(s.Fields)
	}
	return cp
}

// Manifest is the canonical YAML specification for a HuGo Top-20 integration.
type Manifest struct {
	SchemaVersion    int                         `yaml:"schema_version" json:"schema_version"`
	Rank             int                         `yaml:"rank" json:"rank"`
	ID               string                      `yaml:"id" json:"id"`
	Slug             string                      `yaml:"slug" json:"slug"`
	VendorName       string                      `yaml:"vendor_name" json:"vendor_name"`
	DisplayName      string                      `yaml:"display_name" json:"display_name"`
	Category         string                      `yaml:"category" json:"category"`
	Description      string                      `yaml:"description" json:"description"`
	Providers        []string                    `yaml:"providers" json:"providers"`
	DomainPatterns   []string                    `yaml:"domain_patterns" json:"domain_patterns"`
	ConnectorKind    prodcap.ConnectorKind       `yaml:"connector_kind" json:"connector_kind"`
	EndpointURL      string                      `yaml:"endpoint_url" json:"endpoint_url"`
	FakeEndpointPath string                      `yaml:"fake_endpoint_path" json:"fake_endpoint_path"`
	Transport        prodcap.ConnectorTransport  `yaml:"transport" json:"transport"`
	DefaultRunsOn    registry.Placement          `yaml:"default_runs_on" json:"default_runs_on"`
	AuthMethod       prodcap.ConnectorAuthMethod `yaml:"auth_method" json:"auth_method"`
	TrustTier        prodcap.ConnectorTrustTier  `yaml:"trust_tier" json:"trust_tier"`
	OfficialDocsURL  string                      `yaml:"official_docs_url,omitempty" json:"official_docs_url,omitempty"`
	DefaultScopes    []string                    `yaml:"default_scopes" json:"default_scopes"`
	Capabilities     []string                    `yaml:"capabilities" json:"capabilities"`
	RequiredSecrets  []SecretSpec                `yaml:"required_secrets" json:"required_secrets"`
	Tools            []ToolSpec                  `yaml:"tools" json:"tools"`
	PolicyDefaults   map[string]string           `yaml:"policy_defaults" json:"policy_defaults"`
	SetupCard        SetupCardSchema             `yaml:"setup_card" json:"setup_card"`
}

// LogValue returns non-secret structured metadata for slog logging.
func (m Manifest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("id", m.ID),
		slog.Int("rank", m.Rank),
		slog.String("category", m.Category),
		slog.String("auth_method", string(m.AuthMethod)),
		slog.Int("tool_count", len(m.Tools)),
	)
}

// Clone returns a deep copy of Manifest so callers cannot mutate catalog state.
func (m Manifest) Clone() Manifest {
	cp := m
	if len(m.Providers) > 0 {
		cp.Providers = slices.Clone(m.Providers)
	}
	if len(m.DomainPatterns) > 0 {
		cp.DomainPatterns = slices.Clone(m.DomainPatterns)
	}
	if len(m.DefaultScopes) > 0 {
		cp.DefaultScopes = slices.Clone(m.DefaultScopes)
	}
	if len(m.Capabilities) > 0 {
		cp.Capabilities = slices.Clone(m.Capabilities)
	}
	if len(m.RequiredSecrets) > 0 {
		cp.RequiredSecrets = slices.Clone(m.RequiredSecrets)
	}
	if len(m.Tools) > 0 {
		cp.Tools = make([]ToolSpec, len(m.Tools))
		for i, t := range m.Tools {
			cp.Tools[i] = t.clone()
		}
	}
	if len(m.PolicyDefaults) > 0 {
		cp.PolicyDefaults = make(map[string]string, len(m.PolicyDefaults))
		for k, v := range m.PolicyDefaults {
			cp.PolicyDefaults[k] = v
		}
	}
	cp.SetupCard = m.SetupCard.clone()
	return cp
}

// Validate enforces schema completeness, non-secret invariants, explicit MCP
// tool annotations, safe policy defaults, and CR-011 brand hygiene.
func (m Manifest) Validate() error {
	if m.SchemaVersion != CurrentSchemaVersion {
		return fmt.Errorf("%w: %q schema_version=%d want %d", ErrManifestInvalid, m.ID, m.SchemaVersion, CurrentSchemaVersion)
	}
	if m.Rank < 1 || m.Rank > len(CanonicalTop20IDs) {
		return fmt.Errorf("%w: %q rank=%d out of range 1..%d", ErrManifestInvalid, m.ID, m.Rank, len(CanonicalTop20IDs))
	}
	if !connectorIDRe.MatchString(m.ID) {
		return fmt.Errorf("%w: invalid connector id %q", ErrManifestInvalid, m.ID)
	}
	if m.Slug != m.ID {
		return fmt.Errorf("%w: %q slug %q must match id", ErrManifestInvalid, m.ID, m.Slug)
	}
	for label, val := range map[string]string{
		"vendor_name":  m.VendorName,
		"display_name": m.DisplayName,
		"category":     m.Category,
		"description":  m.Description,
	} {
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("%w: %q missing required field %s", ErrManifestInvalid, m.ID, label)
		}
		if containsForbiddenBrand(val) {
			return fmt.Errorf("%w: %q %s contains forbidden legacy branding", ErrManifestInvalid, m.ID, label)
		}
	}
	if len(m.Providers) == 0 {
		return fmt.Errorf("%w: %q must declare at least one provider", ErrManifestInvalid, m.ID)
	}
	for _, p := range m.Providers {
		if strings.TrimSpace(p) == "" || containsForbiddenBrand(p) {
			return fmt.Errorf("%w: %q invalid provider %q", ErrManifestInvalid, m.ID, p)
		}
	}
	if len(m.DomainPatterns) == 0 {
		return fmt.Errorf("%w: %q must declare at least one domain_pattern", ErrManifestInvalid, m.ID)
	}
	for _, d := range m.DomainPatterns {
		if !domainPatternRe.MatchString(d) {
			return fmt.Errorf("%w: %q invalid domain_pattern %q", ErrManifestInvalid, m.ID, d)
		}
	}
	if !m.ConnectorKind.Valid() {
		return fmt.Errorf("%w: %q invalid connector_kind %q", ErrManifestInvalid, m.ID, m.ConnectorKind)
	}
	if !m.Transport.Valid() {
		return fmt.Errorf("%w: %q invalid transport %q", ErrManifestInvalid, m.ID, m.Transport)
	}
	if !m.DefaultRunsOn.Valid() {
		return fmt.Errorf("%w: %q invalid default_runs_on %q", ErrManifestInvalid, m.ID, m.DefaultRunsOn)
	}
	if !m.AuthMethod.Valid() {
		return fmt.Errorf("%w: %q invalid auth_method %q", ErrManifestInvalid, m.ID, m.AuthMethod)
	}
	if !m.TrustTier.Valid() {
		return fmt.Errorf("%w: %q invalid trust_tier %q", ErrManifestInvalid, m.ID, m.TrustTier)
	}
	if err := validateEndpointURL(m.EndpointURL, true); err != nil {
		return fmt.Errorf("%w: %q endpoint_url: %v", ErrManifestInvalid, m.ID, err)
	}
	expectedFake := "/fake/integrations/" + m.ID
	if m.FakeEndpointPath != expectedFake {
		return fmt.Errorf("%w: %q fake_endpoint_path=%q want %q", ErrManifestInvalid, m.ID, m.FakeEndpointPath, expectedFake)
	}
	if m.OfficialDocsURL != "" {
		if err := validateEndpointURL(m.OfficialDocsURL, true); err != nil {
			return fmt.Errorf("%w: %q official_docs_url: %v", ErrManifestInvalid, m.ID, err)
		}
	}
	if len(m.DefaultScopes) == 0 {
		return fmt.Errorf("%w: %q must declare default_scopes", ErrManifestInvalid, m.ID)
	}

	secretByName := make(map[string]SecretSpec, len(m.RequiredSecrets))
	for _, s := range m.RequiredSecrets {
		if !secretNameRe.MatchString(s.Name) {
			return fmt.Errorf("%w: %q invalid secret name %q", ErrManifestInvalid, m.ID, s.Name)
		}
		if _, dup := secretByName[s.Name]; dup {
			return fmt.Errorf("%w: %q duplicate secret spec %q", ErrManifestInvalid, m.ID, s.Name)
		}
		if strings.TrimSpace(s.Label) == "" || strings.TrimSpace(s.Help) == "" {
			return fmt.Errorf("%w: %q secret %q requires label and help", ErrManifestInvalid, m.ID, s.Name)
		}
		if containsForbiddenBrand(s.Label) || containsForbiddenBrand(s.Help) {
			return fmt.Errorf("%w: %q secret %q contains forbidden legacy branding", ErrManifestInvalid, m.ID, s.Name)
		}
		if placeholderRe.MatchString(s.Help) || placeholderRe.MatchString(s.HeaderPrefix) {
			return fmt.Errorf("%w: %q secret %q must not contain placeholder syntax", ErrManifestInvalid, m.ID, s.Name)
		}
		if !isSupportedRecommendedScheme(s.RecommendedScheme) {
			return fmt.Errorf("%w: %q secret %q has unsupported recommended_scheme %q", ErrManifestInvalid, m.ID, s.Name, s.RecommendedScheme)
		}
		if m.Transport != prodcap.TransportStdio && strings.TrimSpace(s.Header) == "" {
			return fmt.Errorf("%w: %q secret %q requires header for non-stdio transport", ErrManifestInvalid, m.ID, s.Name)
		}
		secretByName[s.Name] = s
	}

	if len(m.Tools) == 0 {
		return fmt.Errorf("%w: %q must declare at least one tool", ErrManifestInvalid, m.ID)
	}
	seenTools := make(map[string]struct{}, len(m.Tools))
	for _, t := range m.Tools {
		if !toolNameRe.MatchString(t.Name) {
			return fmt.Errorf("%w: %q invalid tool name %q", ErrManifestInvalid, m.ID, t.Name)
		}
		if _, dup := seenTools[t.Name]; dup {
			return fmt.Errorf("%w: %q duplicate tool %q", ErrManifestInvalid, m.ID, t.Name)
		}
		seenTools[t.Name] = struct{}{}
		if strings.TrimSpace(t.Title) == "" || strings.TrimSpace(t.Description) == "" {
			return fmt.Errorf("%w: %q tool %q requires title and description", ErrManifestInvalid, m.ID, t.Name)
		}
		if containsForbiddenBrand(t.Title) || containsForbiddenBrand(t.Description) {
			return fmt.Errorf("%w: %q tool %q contains forbidden legacy branding", ErrManifestInvalid, m.ID, t.Name)
		}
		if !t.Policy.Valid() {
			return fmt.Errorf("%w: %q tool %q invalid policy %q", ErrManifestInvalid, m.ID, t.Name, t.Policy)
		}
		if !t.ActionKind.Valid() {
			return fmt.Errorf("%w: %q tool %q invalid action_kind %q", ErrManifestInvalid, m.ID, t.Name, t.ActionKind)
		}
		if t.Annotations.ReadOnlyHint == nil ||
			t.Annotations.DestructiveHint == nil ||
			t.Annotations.OpenWorldHint == nil ||
			t.Annotations.IdempotentHint == nil {
			return fmt.Errorf("%w: %q tool %q must declare explicit readOnlyHint, destructiveHint, openWorldHint, and idempotentHint", ErrManifestInvalid, m.ID, t.Name)
		}
		readOnly := *t.Annotations.ReadOnlyHint
		destructive := *t.Annotations.DestructiveHint
		if readOnly && destructive {
			return fmt.Errorf("%w: %q tool %q cannot be both readOnlyHint and destructiveHint", ErrManifestInvalid, m.ID, t.Name)
		}
		if (destructive || t.ActionKind.RequiresApprovalByDefault() || !readOnly) && t.Policy == registry.ToolPolicyAllow {
			return fmt.Errorf("%w: %q mutating/high-risk tool %q (action_kind=%s, destructive=%v) cannot default to allow", ErrManifestInvalid, m.ID, t.Name, t.ActionKind, destructive)
		}
		pd, ok := m.PolicyDefaults[t.Name]
		if !ok || pd != string(t.Policy) {
			return fmt.Errorf("%w: %q policy_defaults[%q]=%q must match tool policy %q", ErrManifestInvalid, m.ID, t.Name, pd, t.Policy)
		}
	}

	if len(m.PolicyDefaults) == 0 {
		return fmt.Errorf("%w: %q must declare policy_defaults", ErrManifestInvalid, m.ID)
	}
	for k, v := range m.PolicyDefaults {
		if !registry.ToolPolicy(v).Valid() {
			return fmt.Errorf("%w: %q invalid policy_defaults[%q]=%q", ErrManifestInvalid, m.ID, k, v)
		}
		if ActionKind(k).RequiresApprovalByDefault() && v == string(registry.ToolPolicyAllow) {
			return fmt.Errorf("%w: %q action class %q cannot default to allow", ErrManifestInvalid, m.ID, k)
		}
	}

	if err := m.validateSetupCard(secretByName); err != nil {
		return err
	}
	return nil
}

func (m Manifest) validateSetupCard(secretByName map[string]SecretSpec) error {
	sc := m.SetupCard
	if strings.TrimSpace(sc.CTALabel) == "" {
		return fmt.Errorf("%w: %q setup_card.cta_label is required", ErrManifestInvalid, m.ID)
	}
	expectedTestID := "integration-top20-connect-" + m.ID
	if sc.TestID != expectedTestID {
		return fmt.Errorf("%w: %q setup_card.test_id=%q want %q", ErrManifestInvalid, m.ID, sc.TestID, expectedTestID)
	}
	if strings.TrimSpace(sc.Hint) == "" {
		return fmt.Errorf("%w: %q setup_card.hint is required", ErrManifestInvalid, m.ID)
	}
	if containsForbiddenBrand(sc.CTALabel) || containsForbiddenBrand(sc.Hint) {
		return fmt.Errorf("%w: %q setup_card contains forbidden legacy branding", ErrManifestInvalid, m.ID)
	}
	if !sc.AuthFlow.Valid() {
		return fmt.Errorf("%w: %q setup_card.auth_flow=%q invalid", ErrManifestInvalid, m.ID, sc.AuthFlow)
	}

	fieldByKey := make(map[string]SetupFieldSpec, len(sc.Fields))
	for _, f := range sc.Fields {
		if strings.TrimSpace(f.Key) == "" || strings.TrimSpace(f.Label) == "" {
			return fmt.Errorf("%w: %q setup_card field requires key and label", ErrManifestInvalid, m.ID)
		}
		if f.InputKind != "secret_ref" && f.InputKind != "text" && f.InputKind != "url" {
			return fmt.Errorf("%w: %q setup_card field %q has invalid input_kind %q", ErrManifestInvalid, m.ID, f.Key, f.InputKind)
		}
		if placeholderRe.MatchString(f.Placeholder) || placeholderRe.MatchString(f.Help) {
			return fmt.Errorf("%w: %q setup_card field %q must not contain placeholder syntax", ErrManifestInvalid, m.ID, f.Key)
		}
		if containsForbiddenBrand(f.Label) || containsForbiddenBrand(f.Help) {
			return fmt.Errorf("%w: %q setup_card field %q contains forbidden legacy branding", ErrManifestInvalid, m.ID, f.Key)
		}
		fieldByKey[f.Key] = f
	}
	for name, spec := range secretByName {
		f, ok := fieldByKey[name]
		if !ok {
			return fmt.Errorf("%w: %q setup_card must include field for secret %q", ErrManifestInvalid, m.ID, name)
		}
		if f.InputKind != "secret_ref" {
			return fmt.Errorf("%w: %q setup_card field %q must use input_kind=secret_ref", ErrManifestInvalid, m.ID, name)
		}
		if spec.Required && !f.Required {
			return fmt.Errorf("%w: %q setup_card field %q must be required", ErrManifestInvalid, m.ID, name)
		}
	}
	return nil
}

// ToIntegrationTemplate maps a validated Manifest onto the port contract type
// prodcap.IntegrationTemplate.
func (m Manifest) ToIntegrationTemplate() prodcap.IntegrationTemplate {
	annotations := make(map[string]prodcap.ToolAnnotation, len(m.Tools))
	for _, t := range m.Tools {
		annotations[t.Name] = t.Annotations.ToPortAnnotation()
	}
	policyDefaults := make(map[string]string, len(m.PolicyDefaults))
	for k, v := range m.PolicyDefaults {
		policyDefaults[k] = v
	}
	requiredRefs := make([]string, 0, len(m.RequiredSecrets))
	for _, s := range m.RequiredSecrets {
		if s.Required {
			requiredRefs = append(requiredRefs, s.Name)
		}
	}
	caps := slices.Clone(m.Capabilities)
	if len(caps) == 0 {
		caps = make([]string, len(m.Tools))
		for i, t := range m.Tools {
			caps[i] = t.Name
		}
	}
	return prodcap.IntegrationTemplate{
		ID:                 m.ID,
		Slug:               m.Slug,
		VendorName:         m.VendorName,
		DisplayName:        m.DisplayName,
		Category:           m.Category,
		Description:        m.Description,
		DomainPatterns:     slices.Clone(m.DomainPatterns),
		ConnectorKind:      m.ConnectorKind,
		EndpointURL:        m.EndpointURL,
		Transport:          m.Transport,
		AuthMethod:         m.AuthMethod,
		TrustTier:          m.TrustTier,
		DefaultScopes:      slices.Clone(m.DefaultScopes),
		ToolAnnotations:    annotations,
		Capabilities:       caps,
		PolicyDefaults:     policyDefaults,
		RequiredSecretRefs: requiredRefs,
		SetupCardHint:      m.SetupCard.Hint,
		OfficialDocsURL:    m.OfficialDocsURL,
	}
}

// ToRegistryTemplate maps a validated Manifest onto registry.ConnectorTemplate
// so internal/mcp/registry.Manager can consume the YAML catalog directly.
func (m Manifest) ToRegistryTemplate() registry.ConnectorTemplate {
	reqs := make([]registry.SecretRequirement, len(m.RequiredSecrets))
	for i, s := range m.RequiredSecrets {
		reqs[i] = registry.SecretRequirement{
			Name:              s.Name,
			Label:             s.Label,
			Help:              s.Help,
			RecommendedScheme: mapRecommendedScheme(s.RecommendedScheme),
			Required:          s.Required,
		}
	}
	policies := make(map[string]registry.ToolPolicy, len(m.Tools))
	for _, t := range m.Tools {
		policies[t.Name] = t.Policy
	}
	return registry.ConnectorTemplate{
		ID:                  m.ID,
		DisplayName:         m.DisplayName,
		Category:            m.Category,
		Description:         m.Description,
		Domains:             slices.Clone(m.DomainPatterns),
		Transport:           toRegistryTransport(m.Transport),
		DefaultRunsOn:       m.DefaultRunsOn,
		DefaultURL:          m.EndpointURL,
		AuthMode:            string(m.AuthMethod),
		RequiredSecrets:     reqs,
		DefaultToolPolicies: policies,
	}
}

func toRegistryTransport(t prodcap.ConnectorTransport) registry.Transport {
	switch t {
	case prodcap.TransportSSE:
		return registry.TransportSSE
	case prodcap.TransportStdio:
		return registry.TransportStdio
	default:
		return registry.TransportStreamableHTTP
	}
}

func mapRecommendedScheme(s string) ports.SecretScheme {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "keychain":
		return ports.SecretSchemeKeychain
	case "env":
		return ports.SecretSchemeEnv
	default:
		return ports.SecretSchemeGSM
	}
}

func isSupportedRecommendedScheme(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "keychain", "gsm", "env", "vault":
		return true
	default:
		return false
	}
}

const forbiddenLegacyBrand = "human" + "ify"

func containsForbiddenBrand(s string) bool {
	return strings.Contains(strings.ToLower(s), forbiddenLegacyBrand)
}

func validateEndpointURL(raw string, requireHTTPS bool) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return errors.New("endpoint URL is empty")
	}
	if placeholderRe.MatchString(trimmed) {
		return errors.New("endpoint URL must not contain placeholder syntax")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("malformed URL: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if requireHTTPS {
		if scheme != "https" {
			return fmt.Errorf("scheme must be https, got %q", u.Scheme)
		}
	} else if scheme != "https" && scheme != "http" {
		return fmt.Errorf("scheme must be http or https, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("URL host is required")
	}
	if u.User != nil {
		return errors.New("URL must not embed userinfo credentials")
	}
	return nil
}

// ValidateCatalogSecretRef validates secret references accepted by
// prodcap.IntegrationCatalog.MaterializeServerConfig: keychain:, gsm:, env:,
// vault:, secret:, and kms: are accepted; raw/plaintext tokens, whitespace,
// traversal segments, and ${VAR} placeholders are rejected with
// prodcap.ErrPlaintextSecretRejected.
func ValidateCatalogSecretRef(ref string) error {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return fmt.Errorf("%w: empty secret reference", ports.ErrInvalidInput)
	}
	if placeholderRe.MatchString(trimmed) {
		return fmt.Errorf("%w: placeholder syntax is not a valid secret reference", prodcap.ErrPlaintextSecretRejected)
	}
	if strings.ContainsAny(trimmed, " \t\r\n") {
		return fmt.Errorf("%w: secret reference must not contain whitespace", prodcap.ErrPlaintextSecretRejected)
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("%w: secret reference contains control characters", prodcap.ErrPlaintextSecretRejected)
		}
	}
	if _, err := ports.ParseSecretRef(trimmed); err == nil {
		return nil
	}
	if err := prodcap.ValidateSecretRef(trimmed); err != nil {
		return err
	}
	_, key, _ := strings.Cut(trimmed, ":")
	for _, seg := range strings.Split(key, "/") {
		if seg == ".." {
			return fmt.Errorf("%w: secret reference must not contain path traversal", prodcap.ErrPlaintextSecretRejected)
		}
	}
	return nil
}
