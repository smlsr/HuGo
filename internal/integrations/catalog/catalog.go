package catalog

import (
	"context"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"slices"
	"sort"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"go.yaml.in/yaml/v4"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

// Compile-time interface assertions.
var (
	_ prodcap.IntegrationCatalog  = (*Catalog)(nil)
	_ registry.IntegrationCatalog = (*RegistryAdapter)(nil)
)

// Option configures a Catalog instance.
type Option func(*catalogOptions)

type catalogOptions struct {
	logger *slog.Logger
	tracer trace.Tracer
}

// WithLogger attaches a structured logger to the catalog.
func WithLogger(l *slog.Logger) Option {
	return func(o *catalogOptions) {
		if l != nil {
			o.logger = l
		}
	}
}

// WithTracer attaches an OpenTelemetry tracer to the catalog.
func WithTracer(tr trace.Tracer) Option {
	return func(o *catalogOptions) {
		if tr != nil {
			o.tracer = tr
		}
	}
}

// Catalog loads, validates, and serves the HuGo Top-20 baked-in default
// integrations catalog, implementing prodcap.IntegrationCatalog and bridging
// seamlessly to internal/mcp/registry.Manager.
type Catalog struct {
	manifests []Manifest
	byID      map[string]Manifest
	logger    *slog.Logger
	tracer    trace.Tracer
}

// New constructs a Catalog from the embedded validated Top-20 YAML manifests.
func New(opts ...Option) (*Catalog, error) {
	sub, err := fs.Sub(embeddedManifests, "manifests")
	if err != nil {
		return nil, fmt.Errorf("integration catalog: open embedded manifests: %w", err)
	}
	return LoadFromFS(sub, opts...)
}

// MustNew constructs a Catalog from the embedded manifests and panics only if
// the embedded catalog assets are corrupt.
func MustNew(opts ...Option) *Catalog {
	c, err := New(opts...)
	if err != nil {
		panic(err)
	}
	return c
}

// LoadFromDir loads and strictly validates all 20 Top-20 YAML manifests from a
// directory on disk (such as catalog/integrations/).
func LoadFromDir(dir string, opts ...Option) (*Catalog, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("integration catalog: open dir %q: %w", dir, err)
	}
	defer func() { _ = root.Close() }()
	return LoadFromFS(root.FS(), opts...)
}

// LoadFromFS loads and strictly validates all 20 Top-20 YAML manifests from
// fsys, enforcing schema validity, canonical ID coverage, unique ranks, and
// safe policy defaults.
func LoadFromFS(fsys fs.FS, opts ...Option) (*Catalog, error) {
	cfg := catalogOptions{
		logger: slog.Default(),
		tracer: otel.Tracer("hugo/integrations/catalog"),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}

	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("integration catalog: read manifests: %w", err)
	}

	loaded := make([]Manifest, 0, len(CanonicalTop20IDs))
	byID := make(map[string]Manifest, len(CanonicalTop20IDs))
	seenRanks := make(map[int]string, len(CanonicalTop20IDs))

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".yaml") && !strings.HasSuffix(name, ".yml") {
			continue
		}
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("integration catalog: read %s: %w", name, err)
		}
		var m Manifest
		if err := yaml.Unmarshal(raw, &m); err != nil {
			return nil, fmt.Errorf("%w: parse %s: %v", ErrManifestInvalid, name, err)
		}
		expectedFile := m.ID + ".yaml"
		if path.Base(name) != expectedFile {
			return nil, fmt.Errorf("%w: file %q must match manifest id %q", ErrManifestInvalid, name, expectedFile)
		}
		if err := m.Validate(); err != nil {
			return nil, err
		}
		if _, dup := byID[m.ID]; dup {
			return nil, fmt.Errorf("%w: duplicate manifest id %q", ErrManifestInvalid, m.ID)
		}
		if prev, dup := seenRanks[m.Rank]; dup {
			return nil, fmt.Errorf("%w: duplicate rank %d for %q and %q", ErrManifestInvalid, m.Rank, prev, m.ID)
		}
		seenRanks[m.Rank] = m.ID
		byID[m.ID] = m.Clone()
		loaded = append(loaded, m.Clone())
	}

	for _, id := range CanonicalTop20IDs {
		if _, ok := byID[id]; !ok {
			return nil, fmt.Errorf("%w: missing canonical Top-20 connector %q", ErrManifestInvalid, id)
		}
	}
	if len(loaded) != len(CanonicalTop20IDs) {
		return nil, fmt.Errorf("%w: loaded %d manifests, want exactly %d canonical Top-20 connectors", ErrManifestInvalid, len(loaded), len(CanonicalTop20IDs))
	}

	sort.Slice(loaded, func(i, j int) bool {
		return loaded[i].Rank < loaded[j].Rank
	})

	return &Catalog{
		manifests: loaded,
		byID:      byID,
		logger:    cfg.logger,
		tracer:    cfg.tracer,
	}, nil
}

// ListTop20 implements prodcap.IntegrationCatalog, returning defensive copies
// of all 20 canonical integration templates ordered by catalog rank.
func (c *Catalog) ListTop20(ctx context.Context) ([]prodcap.IntegrationTemplate, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	_, span := c.tracer.Start(ctx, "integrations.catalog.list_top20")
	defer span.End()

	out := make([]prodcap.IntegrationTemplate, len(c.manifests))
	for i, m := range c.manifests {
		out[i] = m.ToIntegrationTemplate()
	}
	span.SetAttributes(attribute.Int("catalog.count", len(out)))
	return out, nil
}

// GetTemplate implements prodcap.IntegrationCatalog, returning one validated
// integration template by canonical ID or slug.
func (c *Catalog) GetTemplate(ctx context.Context, id string) (prodcap.IntegrationTemplate, error) {
	if err := ctx.Err(); err != nil {
		return prodcap.IntegrationTemplate{}, err
	}
	m, err := c.GetManifest(ctx, id)
	if err != nil {
		return prodcap.IntegrationTemplate{}, err
	}
	return m.ToIntegrationTemplate(), nil
}

// ListManifests returns defensive copies of all 20 full YAML manifests in rank
// order, including 1-click setup card schemas and tool metadata.
func (c *Catalog) ListManifests(ctx context.Context) ([]Manifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]Manifest, len(c.manifests))
	for i, m := range c.manifests {
		out[i] = m.Clone()
	}
	return out, nil
}

// GetManifest returns a defensive copy of the full validated Manifest for id.
func (c *Catalog) GetManifest(ctx context.Context, id string) (Manifest, error) {
	if err := ctx.Err(); err != nil {
		return Manifest{}, err
	}
	needle := strings.ToLower(strings.TrimSpace(id))
	if needle == "" {
		return Manifest{}, fmt.Errorf("%w: template id is required", ports.ErrInvalidInput)
	}
	m, ok := c.byID[needle]
	if !ok {
		return Manifest{}, fmt.Errorf("%w: unknown integration template %q", ports.ErrNotFound, id)
	}
	return m.Clone(), nil
}

// SetupCard returns the 1-click setup card schema for connector id.
func (c *Catalog) SetupCard(ctx context.Context, id string) (SetupCardSchema, error) {
	m, err := c.GetManifest(ctx, id)
	if err != nil {
		return SetupCardSchema{}, err
	}
	return m.SetupCard.clone(), nil
}

// MaterializeServerConfig implements prodcap.IntegrationCatalog, turning a
// Top-20 template plus caller-supplied secret references into a concrete
// MaterializedServerConfig with zero plaintext secrets.
func (c *Catalog) MaterializeServerConfig(ctx context.Context, req prodcap.MaterializeRequest) (prodcap.MaterializedServerConfig, error) {
	if err := ctx.Err(); err != nil {
		return prodcap.MaterializedServerConfig{}, err
	}
	ctx, span := c.tracer.Start(ctx, "integrations.catalog.materialize")
	defer span.End()

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		return prodcap.MaterializedServerConfig{}, err
	}
	if req.AccountID != "" && req.AccountID != acct {
		return prodcap.MaterializedServerConfig{}, ports.ErrNotFound
	}
	m, err := c.GetManifest(ctx, req.TemplateID)
	if err != nil {
		span.RecordError(err)
		return prodcap.MaterializedServerConfig{}, err
	}

	endpoint := m.EndpointURL
	if override := strings.TrimSpace(req.EndpointOverride); override != "" {
		if err := validateEndpointURL(override, false); err != nil {
			span.RecordError(err)
			return prodcap.MaterializedServerConfig{}, fmt.Errorf("%w: endpoint_override: %v", ports.ErrInvalidInput, err)
		}
		endpoint = override
	}

	refs := make(map[string]string, len(req.SecretRefs))
	for k, v := range req.SecretRefs {
		key := strings.TrimSpace(k)
		if key == "" {
			return prodcap.MaterializedServerConfig{}, fmt.Errorf("%w: secret ref key must not be empty", ports.ErrInvalidInput)
		}
		if err := ValidateCatalogSecretRef(v); err != nil {
			span.RecordError(err)
			c.logger.WarnContext(ctx, LogEvent,
				slog.String("op", "materialize"),
				slog.String("template_id", m.ID),
				slog.String("account_id", acct),
				slog.String("outcome", "rejected_secret"),
			)
			return prodcap.MaterializedServerConfig{}, err
		}
		refs[key] = strings.TrimSpace(v)
	}

	for _, spec := range m.RequiredSecrets {
		if !spec.Required {
			continue
		}
		if _, ok := refs[spec.Name]; !ok {
			return prodcap.MaterializedServerConfig{}, fmt.Errorf("%w: connector %q requires secret ref %s", ports.ErrInvalidInput, m.ID, spec.Name)
		}
	}

	tpl := m.ToIntegrationTemplate()
	scopes := tpl.DefaultScopes
	if len(req.Scopes) > 0 {
		scopes = slices.Clone(req.Scopes)
	}
	name := strings.TrimSpace(req.DisplayName)
	if name == "" {
		name = m.DisplayName
	}

	c.logger.InfoContext(ctx, LogEvent,
		slog.String("op", "materialize"),
		slog.String("template_id", m.ID),
		slog.String("account_id", acct),
		slog.String("bot_id", strings.TrimSpace(req.BotID)),
		slog.Int("secret_ref_count", len(refs)),
		slog.String("outcome", "materialized"),
	)

	return prodcap.MaterializedServerConfig{
		TemplateID:      m.ID,
		Name:            name,
		Kind:            m.ConnectorKind,
		EndpointURL:     endpoint,
		Transport:       m.Transport,
		AuthMethod:      m.AuthMethod,
		TrustTier:       m.TrustTier,
		Scopes:          scopes,
		SecretRefs:      refs,
		ToolAnnotations: tpl.ToolAnnotations,
		PolicyDefaults:  tpl.PolicyDefaults,
	}, nil
}

// RegistryMaterializeRequest parameterizes materializing a validated
// internal/mcp/registry.ServerConfig directly from a Top-20 YAML manifest.
type RegistryMaterializeRequest struct {
	TemplateID       string
	ServerID         string
	AccountID        string
	Scope            string
	DisplayName      string
	EndpointOverride string
	SecretRefs       map[string]string
}

// LogValue redacts secret references before structured logging.
func (r RegistryMaterializeRequest) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("template_id", r.TemplateID),
		slog.String("server_id", r.ServerID),
		slog.String("account_id", r.AccountID),
		slog.String("scope", r.Scope),
		slog.Int("secret_ref_count", len(r.SecretRefs)),
	)
}

// MaterializeRegistryConfig builds a validated internal/mcp/registry.ServerConfig
// from a Top-20 YAML manifest using strictly validated ports.SecretRef values
// (keychain:/gsm:/env: — zero plaintext secrets). Payment, send, delete, and
// destructive tools preserve their "ask" default policy.
func (c *Catalog) MaterializeRegistryConfig(ctx context.Context, req RegistryMaterializeRequest) (registry.ServerConfig, error) {
	if err := ctx.Err(); err != nil {
		return registry.ServerConfig{}, err
	}
	m, err := c.GetManifest(ctx, req.TemplateID)
	if err != nil {
		return registry.ServerConfig{}, err
	}
	return c.materializeManifestForRegistry(m, req)
}

func (c *Catalog) materializeManifestForRegistry(m Manifest, req RegistryMaterializeRequest) (registry.ServerConfig, error) {
	endpoint := m.EndpointURL
	if override := strings.TrimSpace(req.EndpointOverride); override != "" {
		if err := validateEndpointURL(override, false); err != nil {
			return registry.ServerConfig{}, fmt.Errorf("%w: endpoint_override: %v", ports.ErrInvalidInput, err)
		}
		endpoint = override
	}

	// Validate every caller-supplied secret ref so raw credentials can never be
	// smuggled under an unexpected key name.
	for k, v := range req.SecretRefs {
		if strings.TrimSpace(k) == "" {
			return registry.ServerConfig{}, fmt.Errorf("%w: secret ref key must not be empty", ports.ErrInvalidInput)
		}
		trimmed := strings.TrimSpace(v)
		if placeholderRe.MatchString(trimmed) {
			return registry.ServerConfig{}, fmt.Errorf("%w: %w: connector %q secret %s must not use placeholder syntax", prodcap.ErrPlaintextSecretRejected, ports.ErrInvalidInput, m.ID, k)
		}
		if _, err := ports.ParseSecretRef(trimmed); err != nil {
			return registry.ServerConfig{}, fmt.Errorf("%w: %w: connector %q secret %s requires keychain:/gsm:/env: ref", prodcap.ErrPlaintextSecretRejected, ports.ErrInvalidInput, m.ID, k)
		}
	}

	domain := ""
	if len(m.DomainPatterns) > 0 {
		domain = m.DomainPatterns[0]
	}
	name := strings.TrimSpace(req.DisplayName)
	if name == "" {
		name = m.ID
	}

	tools := make(map[string]registry.ToolPolicy, len(m.Tools))
	for _, t := range m.Tools {
		tools[t.Name] = t.Policy
	}

	transport := toRegistryTransport(m.Transport)
	cfg := registry.ServerConfig{
		ID:          strings.TrimSpace(req.ServerID),
		AccountID:   strings.TrimSpace(req.AccountID),
		Name:        name,
		Transport:   transport,
		URL:         endpoint,
		RunsOn:      m.DefaultRunsOn,
		Scope:       strings.TrimSpace(req.Scope),
		Source:      registry.SourceCatalogPrefix + m.ID,
		Enabled:     true,
		Version:     1,
		Domain:      domain,
		ConnectorID: m.ID,
		Tools:       tools,
	}

	if len(m.RequiredSecrets) > 0 {
		if transport == registry.TransportStdio {
			cfg.Env = make(map[string]string, len(m.RequiredSecrets))
		} else {
			cfg.Headers = make(map[string]string, len(m.RequiredSecrets))
		}
		for _, spec := range m.RequiredSecrets {
			ref := strings.TrimSpace(req.SecretRefs[spec.Name])
			if ref == "" {
				if spec.Required {
					return registry.ServerConfig{}, fmt.Errorf("%w: connector %q requires secret ref for %s", ports.ErrInvalidInput, m.ID, spec.Name)
				}
				continue
			}
			if transport == registry.TransportStdio {
				envKey := spec.EnvVar
				if envKey == "" {
					envKey = spec.Name
				}
				cfg.Env[envKey] = ref
				continue
			}
			headerName := strings.TrimSpace(spec.Header)
			if headerName == "" {
				headerName = "Authorization"
			}
			cfg.Headers[headerName] = spec.HeaderPrefix + ref
		}
	}

	cfg = cfg.Normalized()
	if err := cfg.Validate(); err != nil {
		return registry.ServerConfig{}, err
	}
	return cfg, nil
}

// RegistryAdapter adapts *Catalog to internal/mcp/registry.IntegrationCatalog.
type RegistryAdapter struct {
	catalog *Catalog
}

// RegistryAdapter returns a registry.IntegrationCatalog backed by this YAML
// catalog so registry.NewManager(registry.WithIntegrationCatalog(...)) uses the
// canonical Top-20 YAML manifests.
func (c *Catalog) RegistryAdapter() *RegistryAdapter {
	return &RegistryAdapter{catalog: c}
}

// ListTop20 implements registry.IntegrationCatalog.
func (a *RegistryAdapter) ListTop20() []registry.ConnectorTemplate {
	if a == nil || a.catalog == nil {
		return nil
	}
	out := make([]registry.ConnectorTemplate, len(a.catalog.manifests))
	for i, m := range a.catalog.manifests {
		out[i] = m.ToRegistryTemplate()
	}
	return out
}

// Lookup implements registry.IntegrationCatalog.
func (a *RegistryAdapter) Lookup(id string) (registry.ConnectorTemplate, bool) {
	if a == nil || a.catalog == nil {
		return registry.ConnectorTemplate{}, false
	}
	m, ok := a.catalog.byID[strings.ToLower(strings.TrimSpace(id))]
	if !ok {
		return registry.ConnectorTemplate{}, false
	}
	return m.ToRegistryTemplate(), true
}

// Materialize implements registry.IntegrationCatalog.
func (a *RegistryAdapter) Materialize(id, serverID, accountID, scope string, secretRefs map[string]string) (registry.ServerConfig, error) {
	if a == nil || a.catalog == nil {
		return registry.ServerConfig{}, fmt.Errorf("%w: integration catalog unavailable", ports.ErrInvalidInput)
	}
	m, ok := a.catalog.byID[strings.ToLower(strings.TrimSpace(id))]
	if !ok {
		return registry.ServerConfig{}, fmt.Errorf("%w: unknown connector %q", ports.ErrNotFound, id)
	}
	return a.catalog.materializeManifestForRegistry(m, RegistryMaterializeRequest{
		TemplateID: m.ID,
		ServerID:   serverID,
		AccountID:  accountID,
		Scope:      scope,
		SecretRefs: secretRefs,
	})
}
