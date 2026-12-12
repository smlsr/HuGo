// Package fake provides thread-safe in-memory implementations of all nine
// pkg/ports/prodcap interfaces for fast unit, concurrency, and conformance tests.
package fake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

var idSeq atomic.Uint64

func nextFakeID(prefix string) string {
	n := idSeq.Add(1)
	return fmt.Sprintf("%s-%06d", prefix, n)
}

func normalizeDomain(d string) string {
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d), "."))
}

// --- 1. MemoryVersionPolicyStore ---

// MemoryVersionPolicyStore is an in-memory prodcap.VersionPolicyStore.
type MemoryVersionPolicyStore struct {
	mu       sync.RWMutex
	policies map[prodcap.Platform]prodcap.ClientVersionPolicy
	clock    ports.Clock
}

var _ prodcap.VersionPolicyStore = (*MemoryVersionPolicyStore)(nil)

// NewVersionPolicyStore creates an empty MemoryVersionPolicyStore.
func NewVersionPolicyStore(clk ports.Clock) *MemoryVersionPolicyStore {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &MemoryVersionPolicyStore{
		policies: make(map[prodcap.Platform]prodcap.ClientVersionPolicy),
		clock:    clk,
	}
}

func (s *MemoryVersionPolicyStore) GetPolicy(_ context.Context, platform prodcap.Platform) (prodcap.ClientVersionPolicy, error) {
	if !platform.Valid() {
		return prodcap.ClientVersionPolicy{}, fmt.Errorf("%w: invalid platform %q", ports.ErrInvalidInput, platform)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.policies[platform]
	if !ok {
		return prodcap.ClientVersionPolicy{}, ports.ErrNotFound
	}
	return p, nil
}

func (s *MemoryVersionPolicyStore) UpsertPolicy(_ context.Context, policy prodcap.ClientVersionPolicy) error {
	if !policy.Platform.Valid() {
		return fmt.Errorf("%w: invalid platform %q", ports.ErrInvalidInput, policy.Platform)
	}
	cmp, err := prodcap.CompareVersions(policy.MinSupportedVersion, policy.RecommendedVersion)
	if err != nil {
		return err
	}
	if cmp > 0 {
		return fmt.Errorf("%w: min_supported_version %q cannot exceed recommended_version %q", ports.ErrInvalidInput, policy.MinSupportedVersion, policy.RecommendedVersion)
	}
	if strings.TrimSpace(policy.UpdateURL) == "" {
		return fmt.Errorf("%w: update_url is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(policy.UpdatedBy) == "" {
		return fmt.Errorf("%w: updated_by is required", ports.ErrInvalidInput)
	}
	if policy.UpdatedAt.IsZero() {
		policy.UpdatedAt = s.clock.Now().UTC()
	} else {
		policy.UpdatedAt = policy.UpdatedAt.UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.policies[policy.Platform] = policy
	return nil
}

func (s *MemoryVersionPolicyStore) ListPolicies(_ context.Context) ([]prodcap.ClientVersionPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]prodcap.ClientVersionPolicy, 0, len(s.policies))
	for _, p := range s.policies {
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Platform < out[j].Platform })
	return out, nil
}

func (s *MemoryVersionPolicyStore) EvaluateClient(ctx context.Context, platform prodcap.Platform, clientVersion string) (prodcap.ClientVersionEvaluation, error) {
	p, err := s.GetPolicy(ctx, platform)
	if err != nil {
		return prodcap.ClientVersionEvaluation{}, err
	}
	return prodcap.EvaluatePolicy(p, clientVersion)
}

// --- 2. MemoryIntegrationCatalog ---

// MemoryIntegrationCatalog is an in-memory prodcap.IntegrationCatalog.
type MemoryIntegrationCatalog struct {
	mu        sync.RWMutex
	templates map[string]prodcap.IntegrationTemplate
}

var _ prodcap.IntegrationCatalog = (*MemoryIntegrationCatalog)(nil)

// NewIntegrationCatalog constructs a catalog seeded with initial templates.
func NewIntegrationCatalog(initial ...prodcap.IntegrationTemplate) *MemoryIntegrationCatalog {
	c := &MemoryIntegrationCatalog{
		templates: make(map[string]prodcap.IntegrationTemplate, len(initial)),
	}
	for _, tpl := range initial {
		c.templates[tpl.ID] = cloneTemplate(tpl)
	}
	return c
}

// AddTemplate inserts or replaces a template in the catalog.
func (c *MemoryIntegrationCatalog) AddTemplate(tpl prodcap.IntegrationTemplate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.templates[tpl.ID] = cloneTemplate(tpl)
}

func (c *MemoryIntegrationCatalog) ListTop20(_ context.Context) ([]prodcap.IntegrationTemplate, error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]prodcap.IntegrationTemplate, 0, len(c.templates))
	for _, tpl := range c.templates {
		out = append(out, cloneTemplate(tpl))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (c *MemoryIntegrationCatalog) GetTemplate(_ context.Context, id string) (prodcap.IntegrationTemplate, error) {
	if strings.TrimSpace(id) == "" {
		return prodcap.IntegrationTemplate{}, fmt.Errorf("%w: template id is required", ports.ErrInvalidInput)
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	tpl, ok := c.templates[id]
	if !ok {
		return prodcap.IntegrationTemplate{}, ports.ErrNotFound
	}
	return cloneTemplate(tpl), nil
}

func (c *MemoryIntegrationCatalog) MaterializeServerConfig(ctx context.Context, req prodcap.MaterializeRequest) (prodcap.MaterializedServerConfig, error) {
	ctxAcct, ctxErr := ports.RequireAccount(ctx)
	if strings.TrimSpace(req.AccountID) == "" {
		if ctxErr != nil {
			return prodcap.MaterializedServerConfig{}, ports.ErrMissingAccount
		}
		req.AccountID = ctxAcct
	} else if ctxErr == nil && req.AccountID != ctxAcct {
		return prodcap.MaterializedServerConfig{}, ports.ErrNotFound
	}
	tpl, err := c.GetTemplate(ctx, req.TemplateID)
	if err != nil {
		return prodcap.MaterializedServerConfig{}, err
	}
	for k, ref := range req.SecretRefs {
		if strings.TrimSpace(k) == "" {
			return prodcap.MaterializedServerConfig{}, fmt.Errorf("%w: empty secret ref key", ports.ErrInvalidInput)
		}
		if err := prodcap.ValidateSecretRef(ref); err != nil {
			return prodcap.MaterializedServerConfig{}, err
		}
	}
	for _, requiredKey := range tpl.RequiredSecretRefs {
		if _, ok := req.SecretRefs[requiredKey]; !ok {
			return prodcap.MaterializedServerConfig{}, fmt.Errorf("%w: missing required secret ref %q", ports.ErrInvalidInput, requiredKey)
		}
	}
	endpoint := tpl.EndpointURL
	if strings.TrimSpace(req.EndpointOverride) != "" {
		endpoint = strings.TrimSpace(req.EndpointOverride)
	}
	name := tpl.DisplayName
	if strings.TrimSpace(req.DisplayName) != "" {
		name = strings.TrimSpace(req.DisplayName)
	}
	scopes := slices.Clone(tpl.DefaultScopes)
	if len(req.Scopes) > 0 {
		scopes = slices.Clone(req.Scopes)
	}
	return prodcap.MaterializedServerConfig{
		TemplateID:      tpl.ID,
		Name:            name,
		Kind:            tpl.ConnectorKind,
		EndpointURL:     endpoint,
		Transport:       tpl.Transport,
		AuthMethod:      tpl.AuthMethod,
		TrustTier:       tpl.TrustTier,
		Scopes:          scopes,
		SecretRefs:      maps.Clone(req.SecretRefs),
		ToolAnnotations: maps.Clone(tpl.ToolAnnotations),
		PolicyDefaults:  maps.Clone(tpl.PolicyDefaults),
	}, nil
}

func cloneTemplate(t prodcap.IntegrationTemplate) prodcap.IntegrationTemplate {
	t.DomainPatterns = slices.Clone(t.DomainPatterns)
	t.DefaultScopes = slices.Clone(t.DefaultScopes)
	t.Capabilities = slices.Clone(t.Capabilities)
	t.RequiredSecretRefs = slices.Clone(t.RequiredSecretRefs)
	t.ToolAnnotations = maps.Clone(t.ToolAnnotations)
	t.PolicyDefaults = maps.Clone(t.PolicyDefaults)
	return t
}

// --- 3. MemoryIntegrationDetector ---

// MemoryIntegrationDetector is a configurable in-memory prodcap.IntegrationDetector.
type MemoryIntegrationDetector struct {
	mu         sync.RWMutex
	name       string
	candidates map[string][]prodcap.DiscoveredCandidate
}

var _ prodcap.IntegrationDetector = (*MemoryIntegrationDetector)(nil)

// NewIntegrationDetector creates a fake detector with the given name.
func NewIntegrationDetector(name string) *MemoryIntegrationDetector {
	if strings.TrimSpace(name) == "" {
		name = "memory_detector"
	}
	return &MemoryIntegrationDetector{
		name:       name,
		candidates: make(map[string][]prodcap.DiscoveredCandidate),
	}
}

// SetCandidates configures the candidates returned for domain.
func (d *MemoryIntegrationDetector) SetCandidates(domain string, list ...prodcap.DiscoveredCandidate) {
	d.mu.Lock()
	defer d.mu.Unlock()
	norm := normalizeDomain(domain)
	cloned := make([]prodcap.DiscoveredCandidate, len(list))
	for i, c := range list {
		cloned[i] = cloneCandidate(c)
	}
	d.candidates[norm] = cloned
}

func (d *MemoryIntegrationDetector) Name() string { return d.name }

func (d *MemoryIntegrationDetector) Detect(_ context.Context, domain string) ([]prodcap.DiscoveredCandidate, error) {
	norm := normalizeDomain(domain)
	if norm == "" {
		return nil, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	src := d.candidates[norm]
	out := make([]prodcap.DiscoveredCandidate, len(src))
	for i, c := range src {
		out[i] = cloneCandidate(c)
	}
	return out, nil
}

func cloneCandidate(c prodcap.DiscoveredCandidate) prodcap.DiscoveredCandidate {
	c.Capabilities = slices.Clone(c.Capabilities)
	c.Metadata = maps.Clone(c.Metadata)
	if c.DNSSECValid != nil {
		v := *c.DNSSECValid
		c.DNSSECValid = &v
	}
	return c
}

// --- 4. MemoryDNSResolver ---

// MemoryDNSResolver is an offline, deterministic prodcap.DNSResolver.
type MemoryDNSResolver struct {
	mu  sync.RWMutex
	txt map[string][]string
	srv map[string][]*prodcap.SRVRecord
}

var _ prodcap.DNSResolver = (*MemoryDNSResolver)(nil)

// NewDNSResolver creates an empty MemoryDNSResolver.
func NewDNSResolver() *MemoryDNSResolver {
	return &MemoryDNSResolver{
		txt: make(map[string][]string),
		srv: make(map[string][]*prodcap.SRVRecord),
	}
}

// SetTXT sets TXT records for name.
func (r *MemoryDNSResolver) SetTXT(name string, records ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.txt[normalizeDomain(name)] = slices.Clone(records)
}

// SetSRV sets SRV records for _service._proto.name.
func (r *MemoryDNSResolver) SetSRV(service, proto, name string, records ...*prodcap.SRVRecord) {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := srvKey(service, proto, name)
	cloned := make([]*prodcap.SRVRecord, len(records))
	for i, rec := range records {
		if rec != nil {
			cp := *rec
			cloned[i] = &cp
		}
	}
	r.srv[key] = cloned
}

func srvKey(service, proto, name string) string {
	return strings.ToLower(strings.TrimSpace(service)) + "|" +
		strings.ToLower(strings.TrimSpace(proto)) + "|" +
		normalizeDomain(name)
}

func (r *MemoryDNSResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	norm := normalizeDomain(name)
	if norm == "" {
		return nil, fmt.Errorf("%w: dns name is required", ports.ErrInvalidInput)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	recs, ok := r.txt[norm]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return slices.Clone(recs), nil
}

func (r *MemoryDNSResolver) LookupSRV(_ context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, error) {
	norm := normalizeDomain(name)
	if norm == "" || strings.TrimSpace(service) == "" || strings.TrimSpace(proto) == "" {
		return "", nil, fmt.Errorf("%w: service, proto, and name are required", ports.ErrInvalidInput)
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	recs, ok := r.srv[srvKey(service, proto, norm)]
	if !ok {
		return "", nil, ports.ErrNotFound
	}
	out := make([]*prodcap.SRVRecord, len(recs))
	for i, rec := range recs {
		if rec != nil {
			cp := *rec
			out[i] = &cp
		}
	}
	cname := fmt.Sprintf("_%s._%s.%s.", strings.ToLower(service), strings.ToLower(proto), norm)
	return cname, out, nil
}

// --- 5. MemoryIntegrationRouter ---

// DomainPolicySpec configures how MemoryIntegrationRouter routes a domain.
type DomainPolicySpec struct {
	AccountID          string
	BotID              string // optional; overrides account-wide when set
	Domain             string
	RoutingMode        prodcap.RoutingMode
	DeniedConnectors   []string
	ApprovedConnectors []string
	Reason             string
}

// MemoryIntegrationRouter is an in-memory prodcap.IntegrationRouter.
type MemoryIntegrationRouter struct {
	mu        sync.RWMutex
	policies  map[string]DomainPolicySpec
	detectors []prodcap.IntegrationDetector
}

var _ prodcap.IntegrationRouter = (*MemoryIntegrationRouter)(nil)

// NewIntegrationRouter creates a router backed by optional detectors.
func NewIntegrationRouter(detectors ...prodcap.IntegrationDetector) *MemoryIntegrationRouter {
	return &MemoryIntegrationRouter{
		policies:  make(map[string]DomainPolicySpec),
		detectors: slices.Clone(detectors),
	}
}

// SetPolicy sets a tenant or bot-scoped routing policy for a domain.
func (r *MemoryIntegrationRouter) SetPolicy(p DomainPolicySpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p.Domain = normalizeDomain(p.Domain)
	p.DeniedConnectors = slices.Clone(p.DeniedConnectors)
	p.ApprovedConnectors = slices.Clone(p.ApprovedConnectors)
	r.policies[policyKey(p.AccountID, p.BotID, p.Domain)] = p
}

func policyKey(accountID, botID, domain string) string {
	return accountID + "|" + botID + "|" + normalizeDomain(domain)
}

func (r *MemoryIntegrationRouter) ResolveRoute(ctx context.Context, accountID, botID, domain string) (prodcap.RouteResult, error) {
	ctxAcct, ctxErr := ports.RequireAccount(ctx)
	if strings.TrimSpace(accountID) == "" {
		if ctxErr != nil {
			return prodcap.RouteResult{}, ctxErr
		}
		accountID = ctxAcct
	} else if ctxErr == nil && accountID != ctxAcct {
		return prodcap.RouteResult{}, ports.ErrNotFound
	}
	norm := normalizeDomain(domain)
	if norm == "" {
		return prodcap.RouteResult{}, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}

	r.mu.RLock()
	pol, hasBot := r.policies[policyKey(accountID, botID, norm)]
	if !hasBot {
		pol, _ = r.policies[policyKey(accountID, "", norm)]
	}
	detectors := slices.Clone(r.detectors)
	r.mu.RUnlock()

	mode := pol.RoutingMode
	if mode == "" {
		mode = prodcap.RoutingModeDigitalPreferred
	}
	if mode == prodcap.RoutingModeForceBrowser {
		return prodcap.RouteResult{
			Domain:   norm,
			Decision: prodcap.RouteForceBrowser,
			Mode:     mode,
			Reason:   pol.Reason,
		}, nil
	}

	var candidates []prodcap.DiscoveredCandidate
	for _, det := range detectors {
		found, err := det.Detect(ctx, norm)
		if err != nil {
			continue
		}
		for _, c := range found {
			if slices.Contains(pol.DeniedConnectors, c.EndpointURL) || slices.Contains(pol.DeniedConnectors, c.VendorName) {
				continue
			}
			candidates = append(candidates, c)
		}
	}

	if len(candidates) == 0 {
		if mode == prodcap.RoutingModeDigitalOnly {
			return prodcap.RouteResult{
				Domain:   norm,
				Decision: prodcap.RouteDenied,
				Mode:     mode,
				Reason:   "no digital connector available under digital_only policy",
			}, nil
		}
		return prodcap.RouteResult{
			Domain:   norm,
			Decision: prodcap.RouteForceBrowser,
			Mode:     mode,
			Reason:   "no digital connector discovered; fallback to browser",
		}, nil
	}

	best := candidates[0]
	approved := slices.Contains(pol.ApprovedConnectors, best.EndpointURL) || slices.Contains(pol.ApprovedConnectors, best.VendorName)

	if mode == prodcap.RoutingModeAskOnDiscover && !approved {
		return prodcap.RouteResult{
			Domain:      norm,
			Decision:    prodcap.RouteAsk,
			Mode:        mode,
			EndpointURL: best.EndpointURL,
			Protocol:    best.Protocol,
			TrustTier:   best.TrustTier,
			Reason:      "connector discovered; approval required by policy",
			Candidates:  candidates,
		}, nil
	}

	if !best.OriginVerified && !approved && mode != prodcap.RoutingModeDigitalOnly {
		return prodcap.RouteResult{
			Domain:      norm,
			Decision:    prodcap.RouteAsk,
			Mode:        mode,
			EndpointURL: best.EndpointURL,
			Protocol:    best.Protocol,
			TrustTier:   best.TrustTier,
			Reason:      "origin not verified; approval required",
			Candidates:  candidates,
		}, nil
	}

	return prodcap.RouteResult{
		Domain:      norm,
		Decision:    prodcap.RouteDigital,
		Mode:        mode,
		EndpointURL: best.EndpointURL,
		Protocol:    best.Protocol,
		TrustTier:   best.TrustTier,
		Reason:      pol.Reason,
		Candidates:  candidates,
	}, nil
}

// --- 6. MemoryResearchGatherer ---

// MemoryResearchGatherer is a tenant-scoped in-memory prodcap.ResearchGatherer.
type MemoryResearchGatherer struct {
	mu      sync.RWMutex
	clock   ports.Clock
	bundles map[string]prodcap.ResearchBundleView
}

var _ prodcap.ResearchGatherer = (*MemoryResearchGatherer)(nil)

// NewResearchGatherer creates a MemoryResearchGatherer.
func NewResearchGatherer(clk ports.Clock) *MemoryResearchGatherer {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &MemoryResearchGatherer{
		clock:   clk,
		bundles: make(map[string]prodcap.ResearchBundleView),
	}
}

func (g *MemoryResearchGatherer) StartBundle(ctx context.Context, req prodcap.StartBundleRequest) (prodcap.ResearchBundleView, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	if strings.TrimSpace(req.BotID) == "" || strings.TrimSpace(req.Title) == "" || strings.TrimSpace(req.Query) == "" {
		return prodcap.ResearchBundleView{}, fmt.Errorf("%w: bot_id, title, and query are required", ports.ErrInvalidInput)
	}
	format := req.ArtifactFormat
	if format == "" {
		format = prodcap.ArtifactFormatMD
	}
	if !format.Valid() {
		return prodcap.ResearchBundleView{}, fmt.Errorf("%w: invalid artifact_format %q", ports.ErrInvalidInput, format)
	}
	tier := req.StorageTier
	if tier == "" {
		tier = prodcap.StorageTierCloud
	}
	if !tier.ValidDefault() {
		return prodcap.ResearchBundleView{}, fmt.Errorf("%w: invalid storage_tier %q", ports.ErrInvalidInput, tier)
	}
	now := g.clock.Now().UTC()
	subQ := slices.Clone(req.SubQuestions)
	if len(subQ) == 0 {
		subQ = []string{req.Query}
	}
	view := prodcap.ResearchBundleView{
		ID:             nextFakeID("rb"),
		AccountID:      acct,
		BotID:          req.BotID,
		ConversationID: req.ConversationID,
		RunID:          req.RunID,
		Title:          req.Title,
		Query:          req.Query,
		Status:         prodcap.ResearchStatusGathering,
		SubQuestions:   subQ,
		Contradictions: []prodcap.Contradiction{},
		ArtifactFormat: format,
		StorageTier:    tier,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.bundles[view.ID] = cloneBundleView(view)
	return cloneBundleView(view), nil
}

func (g *MemoryResearchGatherer) Status(ctx context.Context, bundleID string) (prodcap.ResearchBundleView, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.ResearchBundleView{}, err
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	b, ok := g.bundles[bundleID]
	if !ok || b.AccountID != acct {
		return prodcap.ResearchBundleView{}, ports.ErrNotFound
	}
	return cloneBundleView(b), nil
}

func (g *MemoryResearchGatherer) Cancel(ctx context.Context, bundleID string) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	b, ok := g.bundles[bundleID]
	if !ok || b.AccountID != acct {
		return ports.ErrNotFound
	}
	b.Status = prodcap.ResearchStatusFailed
	b.UpdatedAt = g.clock.Now().UTC()
	g.bundles[bundleID] = b
	return nil
}

func (g *MemoryResearchGatherer) CompileDeliverable(ctx context.Context, bundleID string, format prodcap.ArtifactFormat) (prodcap.CompiledDeliverable, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.CompiledDeliverable{}, err
	}
	if !format.Valid() {
		return prodcap.CompiledDeliverable{}, fmt.Errorf("%w: invalid artifact format %q", ports.ErrInvalidInput, format)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	b, ok := g.bundles[bundleID]
	if !ok || b.AccountID != acct {
		return prodcap.CompiledDeliverable{}, ports.ErrNotFound
	}
	content := fmt.Sprintf("# %s\n\nQuery: %s\n", b.Title, b.Query)
	sum := sha256.Sum256([]byte(content + "|" + string(format)))
	blobSHA := "sha256:" + hex.EncodeToString(sum[:])
	now := g.clock.Now().UTC()

	b.Status = prodcap.ResearchStatusDone
	b.ArtifactFormat = format
	b.ArtifactBlobSHA = blobSHA
	b.UpdatedAt = now
	g.bundles[bundleID] = b

	contentType := "text/markdown"
	switch format {
	case prodcap.ArtifactFormatHTML:
		contentType = "text/html"
	case prodcap.ArtifactFormatPDF:
		contentType = "application/pdf"
	}
	return prodcap.CompiledDeliverable{
		BundleID:       b.ID,
		Format:         format,
		BlobSHA:        blobSHA,
		ContentType:    contentType,
		SizeBytes:      int64(len(content)),
		Title:          b.Title,
		Summary:        fmt.Sprintf("Compiled %s deliverable for %q", format, b.Title),
		Citations:      []string{},
		Contradictions: slices.Clone(b.Contradictions),
		CompiledAt:     now,
	}, nil
}

func cloneBundleView(v prodcap.ResearchBundleView) prodcap.ResearchBundleView {
	v.SubQuestions = slices.Clone(v.SubQuestions)
	v.Contradictions = slices.Clone(v.Contradictions)
	return v
}

// --- 7. MemoryRoutineOrchestrator ---

// MemoryRoutineOrchestrator is a tenant-scoped in-memory prodcap.RoutineOrchestrator.
type MemoryRoutineOrchestrator struct {
	mu    sync.RWMutex
	clock ports.Clock
	runs  map[string][]prodcap.StepRunRecord
}

var _ prodcap.RoutineOrchestrator = (*MemoryRoutineOrchestrator)(nil)

// NewRoutineOrchestrator creates a MemoryRoutineOrchestrator.
func NewRoutineOrchestrator(clk ports.Clock) *MemoryRoutineOrchestrator {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &MemoryRoutineOrchestrator{
		clock: clk,
		runs:  make(map[string][]prodcap.StepRunRecord),
	}
}

func (o *MemoryRoutineOrchestrator) ValidateDAG(_ context.Context, steps []prodcap.DAGStepSpec) (prodcap.DAGValidationResult, error) {
	if len(steps) == 0 {
		return prodcap.DAGValidationResult{Valid: false, Errors: []string{"at least one step is required"}}, fmt.Errorf("%w: empty DAG", ports.ErrInvalidInput)
	}
	byKey := make(map[string]prodcap.DAGStepSpec, len(steps))
	inDegree := make(map[string]int, len(steps))
	adj := make(map[string][]string, len(steps))

	for _, st := range steps {
		if strings.TrimSpace(st.StepKey) == "" {
			return prodcap.DAGValidationResult{Valid: false, Errors: []string{"step_key is required"}}, fmt.Errorf("%w: step_key is required", ports.ErrInvalidInput)
		}
		if _, dup := byKey[st.StepKey]; dup {
			return prodcap.DAGValidationResult{Valid: false, Errors: []string{"duplicate step_key: " + st.StepKey}}, fmt.Errorf("%w: duplicate step_key %q", ports.ErrInvalidInput, st.StepKey)
		}
		if st.OnFailure != "" && !st.OnFailure.Valid() {
			return prodcap.DAGValidationResult{Valid: false, Errors: []string{"invalid on_failure: " + string(st.OnFailure)}}, fmt.Errorf("%w: invalid on_failure %q", ports.ErrInvalidInput, st.OnFailure)
		}
		byKey[st.StepKey] = st
		inDegree[st.StepKey] = 0
	}

	for _, st := range steps {
		for _, dep := range st.DependsOn {
			if _, exists := byKey[dep]; !exists {
				return prodcap.DAGValidationResult{Valid: false, Errors: []string{"unknown dependency: " + dep}}, fmt.Errorf("%w: step %q depends on unknown step %q", ports.ErrInvalidInput, st.StepKey, dep)
			}
			adj[dep] = append(adj[dep], st.StepKey)
			inDegree[st.StepKey]++
		}
	}

	var waves [][]string
	visited := 0
	remaining := maps.Clone(inDegree)

	for visited < len(steps) {
		var wave []string
		for k, deg := range remaining {
			if deg == 0 {
				wave = append(wave, k)
			}
		}
		if len(wave) == 0 {
			cycle := make([]string, 0, len(remaining))
			for k := range remaining {
				cycle = append(cycle, k)
			}
			sort.Strings(cycle)
			return prodcap.DAGValidationResult{
				Valid:  false,
				Cycle:  cycle,
				Errors: []string{"cycle detected across steps: " + strings.Join(cycle, ", ")},
			}, prodcap.ErrCycleDetected
		}
		sort.Strings(wave)
		waves = append(waves, wave)
		for _, k := range wave {
			delete(remaining, k)
			visited++
			for _, next := range adj[k] {
				if _, ok := remaining[next]; ok {
					remaining[next]--
				}
			}
		}
	}

	return prodcap.DAGValidationResult{Valid: true, Waves: waves}, nil
}

func (o *MemoryRoutineOrchestrator) ExecuteDAG(ctx context.Context, req prodcap.DAGExecuteRequest) (prodcap.DAGExecutionSummary, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.DAGExecutionSummary{}, err
	}
	if strings.TrimSpace(req.RoutineID) == "" || strings.TrimSpace(req.FireID) == "" {
		return prodcap.DAGExecutionSummary{}, fmt.Errorf("%w: routine_id and fire_id are required", ports.ErrInvalidInput)
	}
	validation, err := o.ValidateDAG(ctx, req.Steps)
	if err != nil {
		return prodcap.DAGExecutionSummary{}, err
	}

	byKey := make(map[string]prodcap.DAGStepSpec, len(req.Steps))
	for _, st := range req.Steps {
		byKey[st.StepKey] = st
	}

	now := o.clock.Now().UTC()
	runs := make([]prodcap.StepRunRecord, 0, len(req.Steps))
	for _, wave := range validation.Waves {
		for _, key := range wave {
			st := byKey[key]
			started := now
			finished := now
			stepID := st.ID
			if stepID == "" {
				stepID = nextFakeID("rs")
			}
			runs = append(runs, prodcap.StepRunRecord{
				ID:            nextFakeID("rsr"),
				AccountID:     acct,
				FireID:        req.FireID,
				RoutineID:     req.RoutineID,
				StepID:        stepID,
				StepKey:       key,
				Status:        prodcap.StepRunDone,
				Attempt:       1,
				OutputSummary: fmt.Sprintf("step %s completed", key),
				StartedAt:     &started,
				FinishedAt:    &finished,
			})
		}
	}

	o.mu.Lock()
	o.runs[dagRunKey(acct, req.RoutineID, req.FireID)] = slices.Clone(runs)
	o.mu.Unlock()

	return prodcap.DAGExecutionSummary{
		FireID:          req.FireID,
		RoutineID:       req.RoutineID,
		Status:          prodcap.StepRunDone,
		StepsTotal:      len(runs),
		StepsDone:       len(runs),
		BriefingSummary: fmt.Sprintf("Completed %d DAG steps for routine %s", len(runs), req.RoutineID),
		StepRuns:        runs,
	}, nil
}

func (o *MemoryRoutineOrchestrator) StepRuns(ctx context.Context, routineID, fireID string) ([]prodcap.StepRunRecord, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	o.mu.RLock()
	defer o.mu.RUnlock()
	recs, ok := o.runs[dagRunKey(acct, routineID, fireID)]
	if !ok {
		return nil, ports.ErrNotFound
	}
	return slices.Clone(recs), nil
}

func dagRunKey(accountID, routineID, fireID string) string {
	return accountID + "|" + routineID + "|" + fireID
}

// --- 8. MemoryMFABroker ---

// MFAPolicySpec configures MemoryMFABroker behavior for a tenant/domain.
type MFAPolicySpec struct {
	AccountID              string
	BotID                  string
	Domain                 string
	PreferLocalHostProfile bool
	VaultTOTPSecretID      string
	AllowMailOTPMatch      bool
	AllowSMSOTPMatch       bool
	OTPSenderAllowlist     []string
	OTPWindowSec           int
	MaxAttempts            int
}

// MemoryMFABroker is a tenant-scoped in-memory prodcap.MFABroker enforcing the
// 4-layer strategy, sender allowlist, 120s window, and 3-attempt anti-lockout cap.
type MemoryMFABroker struct {
	mu       sync.RWMutex
	clock    ports.Clock
	policies map[string]MFAPolicySpec
	attempts map[string]int
}

var _ prodcap.MFABroker = (*MemoryMFABroker)(nil)

var otpSixDigitRe = regexp.MustCompile(`\b(\d{6})\b`)

// NewMFABroker constructs a MemoryMFABroker.
func NewMFABroker(clk ports.Clock) *MemoryMFABroker {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &MemoryMFABroker{
		clock:    clk,
		policies: make(map[string]MFAPolicySpec),
		attempts: make(map[string]int),
	}
}

// SetPolicy configures the site MFA policy for (accountID, botID, domain).
func (b *MemoryMFABroker) SetPolicy(p MFAPolicySpec) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p.Domain = normalizeDomain(p.Domain)
	if p.OTPWindowSec <= 0 {
		p.OTPWindowSec = 120
	}
	if p.MaxAttempts <= 0 {
		p.MaxAttempts = 3
	}
	p.OTPSenderAllowlist = slices.Clone(p.OTPSenderAllowlist)
	b.policies[policyKey(p.AccountID, p.BotID, p.Domain)] = p
}

// ResetAttempts resets the anti-lockout counter for (accountID, domain).
func (b *MemoryMFABroker) ResetAttempts(accountID, domain string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.attempts, accountID+"|"+normalizeDomain(domain))
}

func (b *MemoryMFABroker) lookupPolicyLocked(accountID, botID, domain string) MFAPolicySpec {
	norm := normalizeDomain(domain)
	if p, ok := b.policies[policyKey(accountID, botID, norm)]; ok {
		return p
	}
	if p, ok := b.policies[policyKey(accountID, "", norm)]; ok {
		return p
	}
	return MFAPolicySpec{
		AccountID:              accountID,
		Domain:                 norm,
		PreferLocalHostProfile: true,
		OTPWindowSec:           120,
		MaxAttempts:            3,
	}
}

func (b *MemoryMFABroker) ResolveStrategy(ctx context.Context, req prodcap.MFAStrategyRequest) (prodcap.MFAStrategyDecision, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.MFAStrategyDecision{}, err
	}
	norm := normalizeDomain(req.Domain)
	if norm == "" {
		return prodcap.MFAStrategyDecision{}, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	pol := b.lookupPolicyLocked(acct, req.BotID, norm)
	used := b.attempts[acct+"|"+norm]
	rem := pol.MaxAttempts - used
	if rem < 0 {
		rem = 0
	}

	strategy := prodcap.MFAStrategyHITLQuickEntry
	switch {
	case rem == 0:
		strategy = prodcap.MFAStrategyHITLQuickEntry
	case pol.PreferLocalHostProfile && req.HasLocalHostProfile:
		strategy = prodcap.MFAStrategyTrustedHostProfile
	case pol.VaultTOTPSecretID != "":
		strategy = prodcap.MFAStrategyVaultTOTP
	case pol.AllowMailOTPMatch || pol.AllowSMSOTPMatch:
		strategy = prodcap.MFAStrategyScopedOTPMatch
	}

	return prodcap.MFAStrategyDecision{
		Strategy:          strategy,
		Domain:            norm,
		VaultTOTPSecretID: pol.VaultTOTPSecretID,
		AllowMailOTP:      pol.AllowMailOTPMatch,
		AllowSMSOTP:       pol.AllowSMSOTPMatch,
		SenderAllowlist:   slices.Clone(pol.OTPSenderAllowlist),
		OTPWindowSec:      pol.OTPWindowSec,
		MaxAttempts:       pol.MaxAttempts,
		AttemptsRemaining: rem,
	}, nil
}

func (b *MemoryMFABroker) GenerateTOTP(ctx context.Context, req prodcap.TOTPRequest) (prodcap.MFACodeResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.MFACodeResult{}, err
	}
	norm := normalizeDomain(req.Domain)
	if norm == "" {
		return prodcap.MFACodeResult{}, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	if strings.TrimSpace(req.VaultTOTPSecretID) == "" {
		return prodcap.MFACodeResult{}, prodcap.ErrMFAVaultSecretRequired
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	pol := b.lookupPolicyLocked(acct, req.BotID, norm)
	key := acct + "|" + norm
	if b.attempts[key] >= pol.MaxAttempts {
		return prodcap.MFACodeResult{}, prodcap.ErrMFAAttemptCapExceeded
	}
	b.attempts[key]++
	attempt := b.attempts[key]

	now := req.At.UTC()
	if now.IsZero() {
		now = b.clock.Now().UTC()
	}
	step := now.Unix() / 30
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", acct, req.VaultTOTPSecretID, step)))
	num := (int(sum[0])<<16 | int(sum[1])<<8 | int(sum[2])) % 1000000
	expires := time.Unix((step+1)*30, 0).UTC()

	return prodcap.MFACodeResult{
		Strategy:          prodcap.MFAStrategyVaultTOTP,
		Code:              fmt.Sprintf("%06d", num),
		ExpiresAt:         expires,
		Attempt:           attempt,
		AttemptsRemaining: pol.MaxAttempts - attempt,
	}, nil
}

func (b *MemoryMFABroker) MatchScopedOTP(ctx context.Context, req prodcap.ScopedOTPRequest) (prodcap.MFACodeResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.MFACodeResult{}, err
	}
	norm := normalizeDomain(req.Domain)
	if norm == "" || !req.Channel.Valid() {
		return prodcap.MFACodeResult{}, fmt.Errorf("%w: valid domain and channel are required", ports.ErrInvalidInput)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	pol := b.lookupPolicyLocked(acct, req.BotID, norm)
	if req.Channel == prodcap.OTPChannelMail && !pol.AllowMailOTPMatch {
		return prodcap.MFACodeResult{}, fmt.Errorf("%w: mail OTP matching disabled for %s", prodcap.ErrMFAChannelDisabled, norm)
	}
	if req.Channel == prodcap.OTPChannelSMS && !pol.AllowSMSOTPMatch {
		return prodcap.MFACodeResult{}, fmt.Errorf("%w: sms OTP matching disabled for %s", prodcap.ErrMFAChannelDisabled, norm)
	}
	key := acct + "|" + norm
	if b.attempts[key] >= pol.MaxAttempts {
		return prodcap.MFACodeResult{}, prodcap.ErrMFAAttemptCapExceeded
	}
	if !senderAllowed(req.Sender, pol.OTPSenderAllowlist) {
		return prodcap.MFACodeResult{}, prodcap.ErrMFADisallowedSender
	}
	now := b.clock.Now().UTC()
	age := now.Sub(req.ReceivedAt.UTC())
	if age < 0 || age > time.Duration(pol.OTPWindowSec)*time.Second {
		return prodcap.MFACodeResult{}, prodcap.ErrMFAWindowExpired
	}
	m := otpSixDigitRe.FindStringSubmatch(req.Body)
	if len(m) < 2 {
		return prodcap.MFACodeResult{}, fmt.Errorf("%w: no 6-digit OTP code found", ports.ErrNotFound)
	}
	b.attempts[key]++
	attempt := b.attempts[key]
	return prodcap.MFACodeResult{
		Strategy:          prodcap.MFAStrategyScopedOTPMatch,
		Code:              m[1],
		ExpiresAt:         req.ReceivedAt.UTC().Add(time.Duration(pol.OTPWindowSec) * time.Second),
		Attempt:           attempt,
		AttemptsRemaining: pol.MaxAttempts - attempt,
	}, nil
}

func (b *MemoryMFABroker) SubmitHITLCode(ctx context.Context, req prodcap.HITLCodeSubmission) (prodcap.MFACodeResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.MFACodeResult{}, err
	}
	norm := normalizeDomain(req.Domain)
	if norm == "" || strings.TrimSpace(req.ChallengeID) == "" || strings.TrimSpace(req.Code) == "" {
		return prodcap.MFACodeResult{}, fmt.Errorf("%w: domain, challenge_id, and code are required", ports.ErrInvalidInput)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	pol := b.lookupPolicyLocked(acct, req.BotID, norm)
	key := acct + "|" + norm
	b.attempts[key]++
	attempt := b.attempts[key]
	rem := pol.MaxAttempts - attempt
	if rem < 0 {
		rem = 0
	}
	return prodcap.MFACodeResult{
		Strategy:          prodcap.MFAStrategyHITLQuickEntry,
		Code:              strings.TrimSpace(req.Code),
		ExpiresAt:         b.clock.Now().UTC().Add(60 * time.Second),
		Attempt:           attempt,
		AttemptsRemaining: rem,
	}, nil
}

func senderAllowed(sender string, allowlist []string) bool {
	if len(allowlist) == 0 {
		return false
	}
	s := strings.ToLower(strings.TrimSpace(sender))
	for _, entry := range allowlist {
		e := strings.ToLower(strings.TrimSpace(entry))
		if e == "" {
			continue
		}
		if s == e || (strings.HasPrefix(e, "@") && strings.HasSuffix(s, e)) {
			return true
		}
	}
	return false
}

// --- 9. MemoryCacheManager ---

type deviceCacheState struct {
	defaultTier         prodcap.StorageTier
	capBytes            int64
	protectAuthProfiles bool
	updatedAt           time.Time
	objects             map[string]prodcap.StorageObject // keyed by blob_sha|category
}

// MemoryCacheManager is a tenant-scoped in-memory prodcap.CacheManager.
type MemoryCacheManager struct {
	mu      sync.RWMutex
	clock   ports.Clock
	devices map[string]*deviceCacheState // keyed by accountID|deviceID
}

var _ prodcap.CacheManager = (*MemoryCacheManager)(nil)

// NewCacheManager constructs a MemoryCacheManager.
func NewCacheManager(clk ports.Clock) *MemoryCacheManager {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &MemoryCacheManager{
		clock:   clk,
		devices: make(map[string]*deviceCacheState),
	}
}

func (m *MemoryCacheManager) ensureDeviceLocked(acct, deviceID string) *deviceCacheState {
	key := acct + "|" + deviceID
	st, ok := m.devices[key]
	if !ok {
		st = &deviceCacheState{
			defaultTier:         prodcap.StorageTierCloud,
			capBytes:            2 * 1024 * 1024 * 1024, // 2 GiB default companion cap
			protectAuthProfiles: true,
			updatedAt:           m.clock.Now().UTC(),
			objects:             make(map[string]prodcap.StorageObject),
		}
		m.devices[key] = st
	}
	return st
}

// PutObject seeds or updates a tracked storage object for testing CacheManager flows.
func (m *MemoryCacheManager) PutObject(ctx context.Context, obj prodcap.StorageObject) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(obj.DeviceID) == "" || strings.TrimSpace(obj.BlobSHA) == "" || !obj.Category.Valid() || !obj.Tier.Valid() {
		return fmt.Errorf("%w: device_id, blob_sha, valid category, and valid tier are required", ports.ErrInvalidInput)
	}
	if obj.SizeBytes < 0 {
		return fmt.Errorf("%w: size_bytes must be >= 0", ports.ErrInvalidInput)
	}
	obj.AccountID = acct
	if obj.ID == "" {
		obj.ID = nextFakeID("sot")
	}
	if obj.LastAccessedAt.IsZero() {
		obj.LastAccessedAt = m.clock.Now().UTC()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.ensureDeviceLocked(acct, obj.DeviceID)
	st.objects[obj.BlobSHA+"|"+string(obj.Category)] = obj
	st.updatedAt = m.clock.Now().UTC()
	return nil
}

func (m *MemoryCacheManager) Summary(ctx context.Context, deviceID string) (prodcap.CacheSummary, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.CacheSummary{}, err
	}
	if strings.TrimSpace(deviceID) == "" {
		return prodcap.CacheSummary{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.devices[acct+"|"+deviceID]
	if !ok {
		return prodcap.CacheSummary{
			AccountID:           acct,
			DeviceID:            deviceID,
			DefaultTier:         prodcap.StorageTierCloud,
			CacheCapBytes:       2 * 1024 * 1024 * 1024,
			ProtectAuthProfiles: true,
			Categories:          []prodcap.StorageCategoryUsage{},
			UpdatedAt:           m.clock.Now().UTC(),
		}, nil
	}
	byCat := make(map[prodcap.StorageCategory]*prodcap.StorageCategoryUsage)
	var totalBytes, localBytes, pinnedBytes, evictableBytes int64
	for _, obj := range st.objects {
		u, exists := byCat[obj.Category]
		if !exists {
			u = &prodcap.StorageCategoryUsage{Category: obj.Category}
			byCat[obj.Category] = u
		}
		u.ObjectCount++
		u.TotalBytes += obj.SizeBytes
		totalBytes += obj.SizeBytes
		if obj.Tier == prodcap.StorageTierLocalCache {
			localBytes += obj.SizeBytes
		}
		if obj.Pinned {
			u.PinnedBytes += obj.SizeBytes
			pinnedBytes += obj.SizeBytes
		} else if obj.Tier == prodcap.StorageTierLocalCache && obj.CloudSynced {
			u.EvictableBytes += obj.SizeBytes
			evictableBytes += obj.SizeBytes
		}
	}
	cats := make([]prodcap.StorageCategoryUsage, 0, len(byCat))
	for _, c := range prodcap.AllStorageCategories {
		if u, ok := byCat[c]; ok {
			cats = append(cats, *u)
		}
	}
	return prodcap.CacheSummary{
		AccountID:           acct,
		DeviceID:            deviceID,
		DefaultTier:         st.defaultTier,
		CacheCapBytes:       st.capBytes,
		TotalBytes:          totalBytes,
		LocalCacheBytes:     localBytes,
		PinnedBytes:         pinnedBytes,
		EvictableBytes:      evictableBytes,
		ProtectAuthProfiles: st.protectAuthProfiles,
		Categories:          cats,
		UpdatedAt:           st.updatedAt,
	}, nil
}

func (m *MemoryCacheManager) ListObjects(ctx context.Context, deviceID string, filter prodcap.ListObjectsFilter) ([]prodcap.StorageObject, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(deviceID) == "" {
		return nil, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	st, ok := m.devices[acct+"|"+deviceID]
	if !ok {
		return []prodcap.StorageObject{}, nil
	}
	out := make([]prodcap.StorageObject, 0, len(st.objects))
	for _, obj := range st.objects {
		if filter.Category != "" && obj.Category != filter.Category {
			continue
		}
		if filter.Tier != "" && obj.Tier != filter.Tier {
			continue
		}
		if filter.PinnedOnly != nil && obj.Pinned != *filter.PinnedOnly {
			continue
		}
		out = append(out, obj)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastAccessedAt.Equal(out[j].LastAccessedAt) {
			return out[i].LastAccessedAt.Before(out[j].LastAccessedAt)
		}
		return out[i].BlobSHA < out[j].BlobSHA
	})
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[:filter.Limit]
	}
	return out, nil
}

func (m *MemoryCacheManager) Pin(ctx context.Context, deviceID, blobSHA string) error {
	return m.setPinned(ctx, deviceID, blobSHA, true)
}

func (m *MemoryCacheManager) Unpin(ctx context.Context, deviceID, blobSHA string) error {
	return m.setPinned(ctx, deviceID, blobSHA, false)
}

func (m *MemoryCacheManager) setPinned(ctx context.Context, deviceID, blobSHA string, pinned bool) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(deviceID) == "" || strings.TrimSpace(blobSHA) == "" {
		return fmt.Errorf("%w: device_id and blob_sha are required", ports.ErrInvalidInput)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.devices[acct+"|"+deviceID]
	if !ok {
		return ports.ErrNotFound
	}
	matched := 0
	for k, obj := range st.objects {
		if obj.BlobSHA == blobSHA {
			obj.Pinned = pinned
			st.objects[k] = obj
			matched++
		}
	}
	if matched == 0 {
		return ports.ErrNotFound
	}
	st.updatedAt = m.clock.Now().UTC()
	return nil
}

func (m *MemoryCacheManager) SetCap(ctx context.Context, deviceID string, capBytes int64) error {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(deviceID) == "" || capBytes <= 0 {
		return fmt.Errorf("%w: device_id and positive cap_bytes are required", ports.ErrInvalidInput)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.ensureDeviceLocked(acct, deviceID)
	st.capBytes = capBytes
	st.updatedAt = m.clock.Now().UTC()
	return nil
}

func (m *MemoryCacheManager) ClearCache(ctx context.Context, deviceID string, categories []prodcap.StorageCategory) (prodcap.EvictionResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.EvictionResult{}, err
	}
	if strings.TrimSpace(deviceID) == "" {
		return prodcap.EvictionResult{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	catSet := make(map[prodcap.StorageCategory]bool, len(categories))
	for _, c := range categories {
		if c == prodcap.ProtectedAuthProfilesCategory {
			return prodcap.EvictionResult{}, prodcap.ErrProtectedCategory
		}
		if !c.Valid() {
			return prodcap.EvictionResult{}, fmt.Errorf("%w: invalid category %q", ports.ErrInvalidInput, c)
		}
		catSet[c] = true
	}
	if len(catSet) == 0 {
		for _, c := range prodcap.AllStorageCategories {
			catSet[c] = true
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.devices[acct+"|"+deviceID]
	if !ok {
		return prodcap.EvictionResult{DeviceID: deviceID, ProtectedAuthProfilesKept: true}, nil
	}

	res := prodcap.EvictionResult{DeviceID: deviceID, ProtectedAuthProfilesKept: true}
	for k, obj := range st.objects {
		if obj.Tier != prodcap.StorageTierLocalCache || !catSet[obj.Category] {
			continue
		}
		if obj.Pinned {
			res.SkippedPinned++
			continue
		}
		if !obj.CloudSynced {
			res.SkippedUnsynced++
			continue
		}
		delete(st.objects, k)
		res.EvictedCount++
		res.FreedBytes += obj.SizeBytes
	}
	for _, obj := range st.objects {
		if obj.Tier == prodcap.StorageTierLocalCache {
			res.RemainingBytes += obj.SizeBytes
		}
	}
	st.updatedAt = m.clock.Now().UTC()
	return res, nil
}

func (m *MemoryCacheManager) RunEviction(ctx context.Context, deviceID string) (prodcap.EvictionResult, error) {
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return prodcap.EvictionResult{}, err
	}
	if strings.TrimSpace(deviceID) == "" {
		return prodcap.EvictionResult{}, fmt.Errorf("%w: device_id is required", ports.ErrInvalidInput)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st, ok := m.devices[acct+"|"+deviceID]
	if !ok {
		return prodcap.EvictionResult{DeviceID: deviceID, ProtectedAuthProfilesKept: true}, nil
	}

	type item struct {
		key string
		obj prodcap.StorageObject
	}
	var localBytes int64
	var candidates []item
	res := prodcap.EvictionResult{DeviceID: deviceID, ProtectedAuthProfilesKept: true}
	for k, obj := range st.objects {
		if obj.Tier != prodcap.StorageTierLocalCache {
			continue
		}
		localBytes += obj.SizeBytes
		if obj.Pinned {
			res.SkippedPinned++
			continue
		}
		if !obj.CloudSynced {
			res.SkippedUnsynced++
			continue
		}
		candidates = append(candidates, item{key: k, obj: obj})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].obj.LastAccessedAt.Equal(candidates[j].obj.LastAccessedAt) {
			return candidates[i].obj.LastAccessedAt.Before(candidates[j].obj.LastAccessedAt)
		}
		return candidates[i].obj.BlobSHA < candidates[j].obj.BlobSHA
	})

	for _, cand := range candidates {
		if localBytes <= st.capBytes {
			break
		}
		delete(st.objects, cand.key)
		localBytes -= cand.obj.SizeBytes
		res.EvictedCount++
		res.FreedBytes += cand.obj.SizeBytes
	}
	res.RemainingBytes = localBytes
	st.updatedAt = m.clock.Now().UTC()
	return res, nil
}
