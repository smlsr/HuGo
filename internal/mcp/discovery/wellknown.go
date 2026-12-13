package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	wellKnownDetectorName = "well_known"

	// DefaultWellKnownTTL bounds how long a .well-known discovery stays cached.
	DefaultWellKnownTTL = 15 * time.Minute

	// MaxWellKnownCandidatesPerProbe bounds how many endpoints a single untrusted
	// .well-known document or Link header can force the detector to validate.
	MaxWellKnownCandidatesPerProbe = 32
)

// WellKnownProbePaths enumerates the canonical well-known paths probed in order.
var WellKnownProbePaths = []struct {
	Path     string
	Protocol prodcap.DiscoveryProtocol
}{
	{Path: "/.well-known/mcp.json", Protocol: prodcap.ProtocolWellKnownMCP},
	{Path: "/.well-known/mcp", Protocol: prodcap.ProtocolWellKnownMCP},
	{Path: "/.well-known/agent.json", Protocol: prodcap.ProtocolWellKnownAgent},
	{Path: "/.well-known/openapi.json", Protocol: prodcap.ProtocolWellKnownOpenAPI},
}

// WellKnownDetectorConfig configures WellKnownDetector.
type WellKnownDetectorConfig struct {
	// Timeout bounds each individual HTTP probe (defaults to DefaultProbeTimeout = 5s).
	Timeout time.Duration
	// MaxBodyBytes caps response bodies (defaults to MaxWellKnownBodyBytes = 512 KiB).
	MaxBodyBytes int64
	// MaxRedirects caps HTTP redirect hops per probe (defaults to DefaultMaxRedirects = 3).
	MaxRedirects int
	// IPResolver resolves hostnames at dial time for SSRF protection.
	IPResolver IPResolver
	// OriginOracle optionally allows cross-origin endpoints ONLY when signed by Cloud Directory.
	OriginOracle OriginTrustOracle
	// TaintTracker optionally taints the active run with taint.SourceDiscoveryMetadata.
	TaintTracker *taint.Tracker
	// OnRejection optionally receives every rejected candidate (SSRF, cross-origin, oversize, redirect).
	OnRejection func(ctx context.Context, rej RejectedCandidate)

	// Offline/test-only overrides (NEVER set in production):
	// ProbeURLRewrite maps (domain, path) -> local httptest/fake URL while keeping
	// full HTTPS/SSRF/origin-binding validation active on discovered endpoints and redirects.
	ProbeURLRewrite     func(domain, path string) string
	BaseTransport       http.RoundTripper
	AllowPrivateForTest bool
	// EndpointURLOptions controls validation of endpoint URLs extracted from
	// responses; defaults to strict production HTTPS-only + SSRF blocking even
	// when AllowPrivateForTest is true for the probe transport.
	EndpointURLOptions URLValidationOptions

	Logger *slog.Logger
	Tracer trace.Tracer
}

// WellKnownDetector probes a domain's /.well-known/{mcp.json,mcp,agent.json,openapi.json}
// documents and RFC 8288 `Link: <...>; rel="mcp"` headers with strict 512 KiB
// body caps, 5s per-probe timeouts, redirect validation, SSRF blocking, and
// origin-binding enforcement.
type WellKnownDetector struct {
	cfg    WellKnownDetectorConfig
	tracer trace.Tracer
}

var (
	_ prodcap.IntegrationDetector = (*WellKnownDetector)(nil)
	_ DetailedDetector            = (*WellKnownDetector)(nil)
)

// NewWellKnownDetector constructs a WellKnownDetector with fail-closed defaults.
func NewWellKnownDetector(cfg WellKnownDetectorConfig) *WellKnownDetector {
	if cfg.Timeout <= 0 {
		cfg.Timeout = DefaultProbeTimeout
	}
	if cfg.MaxBodyBytes <= 0 {
		cfg.MaxBodyBytes = MaxWellKnownBodyBytes
	}
	if cfg.MaxRedirects <= 0 {
		cfg.MaxRedirects = DefaultMaxRedirects
	}
	if !cfg.AllowPrivateForTest && cfg.IPResolver == nil {
		cfg.IPResolver = net.DefaultResolver
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer(telemetry.InstrumentationName)
	}
	return &WellKnownDetector{
		cfg:    cfg,
		tracer: tr,
	}
}

// Name returns the detector identifier ("well_known").
func (w *WellKnownDetector) Name() string { return wellKnownDetectorName }

// Detect returns only validated, origin-verified, SSRF-clean .well-known and
// HTTP Link candidates for domain.
func (w *WellKnownDetector) Detect(ctx context.Context, domain string) ([]prodcap.DiscoveredCandidate, error) {
	accepted, _, err := w.DetectDetailed(ctx, domain)
	return accepted, err
}

// DetectDetailed probes /.well-known/{mcp.json,mcp,agent.json,openapi.json}
// and root `Link: <...>; rel="mcp"` headers, returning accepted candidates and
// structured rejections.
func (w *WellKnownDetector) DetectDetailed(ctx context.Context, domain string) ([]prodcap.DiscoveredCandidate, []RejectedCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	trimmed := strings.TrimSpace(domain)
	if trimmed == "" {
		return nil, nil, fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	// Reject blocked internal/metadata hosts and IP literals immediately before any network I/O.
	if !w.cfg.AllowPrivateForTest {
		if err := CheckHostSSRF(ctx, trimmed, nil); err != nil {
			return nil, nil, err
		}
	}
	normDomain, err := NormalizeDomain(trimmed)
	if err != nil {
		return nil, nil, err
	}
	if !w.cfg.AllowPrivateForTest {
		targetCtx, targetCancel := context.WithTimeout(ctx, w.cfg.Timeout)
		ssrfErr := CheckHostSSRF(targetCtx, normDomain, w.cfg.IPResolver)
		targetCancel()
		if ssrfErr != nil {
			return nil, nil, ssrfErr
		}
	}

	var span trace.Span
	if w.tracer != nil {
		ctx, span = w.tracer.Start(ctx, "mcp.discovery.well_known")
		defer span.End()
	}

	client := w.clientForDomain(normDomain)

	var (
		accepted []prodcap.DiscoveredCandidate
		rejected []RejectedCandidate
		hardErrs []error
		probes   int
	)

	// 1. Probe /.well-known/{mcp.json,mcp,agent.json,openapi.json}.
	for _, spec := range WellKnownProbePaths {
		probes++
		probeURL := w.buildProbeURL(normDomain, spec.Path)
		cands, rejs, probeErr := w.probeDocument(ctx, client, normDomain, probeURL, spec.Path, spec.Protocol)
		if len(rejs) > 0 {
			rejected = append(rejected, rejs...)
		}
		if probeErr != nil {
			hardErrs = append(hardErrs, probeErr)
			continue
		}
		accepted = append(accepted, cands...)
	}

	// 2. Probe HEAD / for Link: <...>; rel="mcp".
	probes++
	rootURL := w.buildProbeURL(normDomain, "/")
	linkCands, linkRejs, linkErr := w.probeHTTPLink(ctx, client, normDomain, rootURL)
	if len(linkRejs) > 0 {
		rejected = append(rejected, linkRejs...)
	}
	if linkErr != nil {
		hardErrs = append(hardErrs, linkErr)
	} else {
		accepted = append(accepted, linkCands...)
	}

	accepted = rankAndDedupeCandidates(accepted)

	if span != nil {
		span.SetAttributes(
			attribute.Int("candidate_count", len(accepted)),
			attribute.Int("rejected_count", len(rejected)),
			attribute.Int("error_count", len(hardErrs)),
		)
		if len(hardErrs) == probes && len(accepted) == 0 && len(rejected) == 0 {
			span.SetStatus(codes.Error, "all well-known probes failed")
		} else {
			span.SetStatus(codes.Ok, "")
		}
	}

	if len(hardErrs) == probes && len(accepted) == 0 && len(rejected) == 0 {
		return nil, nil, errors.Join(hardErrs...)
	}
	return accepted, rejected, nil
}

func (w *WellKnownDetector) buildProbeURL(domain, path string) string {
	if w.cfg.ProbeURLRewrite != nil {
		return w.cfg.ProbeURLRewrite(domain, path)
	}
	return "https://" + domain + path
}

func (w *WellKnownDetector) clientForDomain(domain string) *http.Client {
	cfg := SafeHTTPConfig{
		Timeout:             w.cfg.Timeout,
		MaxRedirects:        w.cfg.MaxRedirects,
		IPResolver:          w.cfg.IPResolver,
		AllowInsecureHTTP:   w.cfg.AllowPrivateForTest,
		AllowPrivateForTest: w.cfg.AllowPrivateForTest,
		OriginDomain:        domain,
		OriginOracle:        w.cfg.OriginOracle,
		BaseTransport:       w.cfg.BaseTransport,
	}
	client := NewSafeHTTPClient(cfg)

	// When ProbeURLRewrite targets a local httptest server in offline tests, still
	// enforce strict redirect SSRF/HTTPS/origin checks whenever a redirect leaves
	// the test double host (e.g. redirecting to 169.254.169.254 or evil.example).
	if w.cfg.AllowPrivateForTest && w.cfg.ProbeURLRewrite != nil {
		rewriteBase, _ := url.Parse(w.cfg.ProbeURLRewrite(domain, "/"))
		maxRedirects := w.cfg.MaxRedirects
		client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("%w: exceeded %d hops", ErrTooManyRedirects, maxRedirects)
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")

			if rewriteBase != nil && strings.EqualFold(req.URL.Host, rewriteBase.Host) {
				// Stay within the rewritten domain path prefix on the test double.
				if strings.HasPrefix(req.URL.Path, rewriteBase.Path) {
					return nil
				}
				return fmt.Errorf("%w: redirect path %q escaped domain %q", ErrCrossOriginRejected, req.URL.Path, domain)
			}
			// Any redirect away from the local test double is subjected to full
			// production HTTPS + literal SSRF + origin-binding checks BEFORE any
			// DNS lookup so cross-origin redirects never trigger outbound DNS queries.
			parsed, err := ValidateEndpointURL(req.Context(), req.URL.String(), URLValidationOptions{
				AllowInsecureHTTP:   false,
				AllowPrivateForTest: false,
				IPResolver:          nil,
			})
			if err != nil {
				return err
			}
			bound, _ := IsOriginBound(domain, parsed.String())
			if !bound && (w.cfg.OriginOracle == nil || !w.cfg.OriginOracle.IsSignedEndpointForDomain(req.Context(), domain, parsed.String())) {
				return fmt.Errorf("%w: redirect to %q violates origin %q", ErrCrossOriginRejected, sanitizeURLForLog(req.URL.String()), domain)
			}
			if w.cfg.IPResolver != nil {
				if err := CheckHostSSRF(req.Context(), parsed.Hostname(), w.cfg.IPResolver); err != nil {
					return err
				}
			}
			return nil
		}
	}
	return client
}

func (w *WellKnownDetector) probeDocument(
	ctx context.Context,
	client *http.Client,
	domain, probeURL, path string,
	protocol prodcap.DiscoveryProtocol,
) ([]prodcap.DiscoveredCandidate, []RejectedCandidate, error) {
	probeCtx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, probeURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		if isSecurityRejection(err) {
			rej := w.makeRejection(domain, protocol, probeURL, path, err)
			w.notifyRejection(ctx, rej)
			return nil, []RejectedCandidate{rej}, nil
		}
		return nil, nil, err
	}
	defer resp.Body.Close()

	var (
		accepted []prodcap.DiscoveredCandidate
		rejected []RejectedCandidate
	)

	// Also inspect RFC 8288 Link headers on well-known responses.
	if links := resp.Header.Values("Link"); len(links) > 0 {
		w.recordUntrustedMetadataTaint(ctx, domain+path+":link")
		lc, lr := w.extractLinkCandidates(probeCtx, domain, path, links)
		accepted = append(accepted, lc...)
		rejected = append(rejected, lr...)
	}

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone || resp.StatusCode == http.StatusMethodNotAllowed {
		return accepted, rejected, nil
	}
	if resp.StatusCode != http.StatusOK {
		return accepted, rejected, nil
	}

	body, err := readCappedBody(resp.Body, w.cfg.MaxBodyBytes)
	if err != nil {
		if errors.Is(err, ErrBodyTooLarge) {
			rej := w.makeRejection(domain, protocol, probeURL, path, err)
			w.notifyRejection(ctx, rej)
			rejected = append(rejected, rej)
			return accepted, rejected, nil
		}
		return accepted, rejected, err
	}
	if len(body) == 0 {
		return accepted, rejected, nil
	}

	w.recordUntrustedMetadataTaint(ctx, domain+path)

	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		return accepted, rejected, nil
	}

	parsedSpecs := parseWellKnownDocument(domain, protocol, doc)
	if len(parsedSpecs) > MaxWellKnownCandidatesPerProbe {
		parsedSpecs = parsedSpecs[:MaxWellKnownCandidatesPerProbe]
	}
	for _, spec := range parsedSpecs {
		if probeCtx.Err() != nil {
			break
		}
		cand, rej := w.validateWellKnownCandidate(probeCtx, domain, path, protocol, spec)
		if rej != nil {
			rejected = append(rejected, *rej)
			w.notifyRejection(ctx, *rej)
			continue
		}
		if cand != nil {
			accepted = append(accepted, *cand)
		}
	}
	return accepted, rejected, nil
}

func (w *WellKnownDetector) probeHTTPLink(
	ctx context.Context,
	client *http.Client,
	domain, rootURL string,
) ([]prodcap.DiscoveredCandidate, []RejectedCandidate, error) {
	probeCtx, cancel := context.WithTimeout(ctx, w.cfg.Timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(probeCtx, http.MethodHead, rootURL, nil)
	if err != nil {
		return nil, nil, err
	}

	resp, err := client.Do(req)
	if err != nil {
		if isSecurityRejection(err) {
			rej := w.makeRejection(domain, prodcap.ProtocolHTTPLink, rootURL, "/", err)
			w.notifyRejection(ctx, rej)
			return nil, []RejectedCandidate{rej}, nil
		}
		return nil, nil, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	links := resp.Header.Values("Link")
	if len(links) == 0 {
		return nil, nil, nil
	}
	w.recordUntrustedMetadataTaint(ctx, domain+"/:link")
	cands, rejs := w.extractLinkCandidates(probeCtx, domain, "/", links)
	return cands, rejs, nil
}

type parsedWellKnownEndpoint struct {
	endpointURL  string
	vendorName   string
	transport    prodcap.ConnectorTransport
	authMethod   prodcap.ConnectorAuthMethod
	capabilities []string
	extraMeta    map[string]any
}

func parseWellKnownDocument(domain string, protocol prodcap.DiscoveryProtocol, doc map[string]any) []parsedWellKnownEndpoint {
	switch protocol {
	case prodcap.ProtocolWellKnownMCP:
		return parseWellKnownMCP(domain, doc)
	case prodcap.ProtocolWellKnownAgent:
		return parseWellKnownAgent(domain, doc)
	case prodcap.ProtocolWellKnownOpenAPI:
		return parseWellKnownOpenAPI(domain, doc)
	default:
		return nil
	}
}

func parseWellKnownMCP(domain string, doc map[string]any) []parsedWellKnownEndpoint {
	var out []parsedWellKnownEndpoint
	vendor := stringField(doc, "vendor_name", "vendor", "name")
	transport := parseConnectorTransport(stringField(doc, "transport"), prodcap.TransportStreamableHTTP)
	auth := parseConnectorAuthMethod(stringField(doc, "auth_method", "auth"), "")
	caps := stringSliceField(doc, "capabilities")

	if ep := resolveRelativeEndpoint(domain, stringField(doc, "endpoint_url", "endpoint", "mcp_endpoint", "url")); ep != "" {
		out = append(out, parsedWellKnownEndpoint{
			endpointURL:  ep,
			vendorName:   vendor,
			transport:    transport,
			authMethod:   auth,
			capabilities: caps,
		})
	}

	if servers, ok := doc["servers"].([]any); ok {
		for _, item := range servers {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			ep := resolveRelativeEndpoint(domain, stringField(m, "endpoint_url", "endpoint", "url"))
			if ep == "" {
				continue
			}
			sv := stringField(m, "vendor_name", "vendor", "name")
			if sv == "" {
				sv = vendor
			}
			st := parseConnectorTransport(stringField(m, "transport"), transport)
			sa := parseConnectorAuthMethod(stringField(m, "auth_method", "auth"), string(auth))
			sc := stringSliceField(m, "capabilities")
			if len(sc) == 0 {
				sc = caps
			}
			out = append(out, parsedWellKnownEndpoint{
				endpointURL:  ep,
				vendorName:   sv,
				transport:    st,
				authMethod:   sa,
				capabilities: sc,
			})
		}
	}
	return out
}

func parseWellKnownAgent(domain string, doc map[string]any) []parsedWellKnownEndpoint {
	ep := resolveRelativeEndpoint(domain, stringField(doc, "url", "endpoint_url", "endpoint"))
	if ep == "" {
		return nil
	}
	vendor := stringField(doc, "name")
	if prov, ok := doc["provider"].(map[string]any); ok {
		if org := stringField(prov, "organization", "name"); org != "" {
			vendor = org
		}
	}
	auth := parseConnectorAuthMethod(stringField(doc, "auth_method", "auth"), "")
	var caps []string
	if rawCaps, ok := doc["capabilities"].(map[string]any); ok {
		for k, v := range rawCaps {
			if b, ok := v.(bool); ok && b {
				caps = append(caps, k)
			}
		}
	} else {
		caps = stringSliceField(doc, "capabilities")
	}
	return []parsedWellKnownEndpoint{{
		endpointURL:  ep,
		vendorName:   vendor,
		transport:    prodcap.TransportStreamableHTTP,
		authMethod:   auth,
		capabilities: caps,
	}}
}

func parseWellKnownOpenAPI(domain string, doc map[string]any) []parsedWellKnownEndpoint {
	if stringField(doc, "openapi", "swagger") == "" {
		return nil
	}
	var vendor string
	if info, ok := doc["info"].(map[string]any); ok {
		vendor = stringField(info, "title")
	}
	servers, ok := doc["servers"].([]any)
	if !ok || len(servers) == 0 {
		return nil
	}
	var out []parsedWellKnownEndpoint
	for _, item := range servers {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		ep := resolveRelativeEndpoint(domain, stringField(m, "url"))
		if ep == "" {
			continue
		}
		out = append(out, parsedWellKnownEndpoint{
			endpointURL: ep,
			vendorName:  vendor,
			transport:   prodcap.TransportStreamableHTTP,
			authMethod:  prodcap.AuthMethodOAuth21,
			extraMeta:   map[string]any{"openapi_version": stringField(doc, "openapi", "swagger")},
		})
	}
	return out
}

func (w *WellKnownDetector) extractLinkCandidates(
	ctx context.Context,
	domain, sourcePath string,
	headerValues []string,
) ([]prodcap.DiscoveredCandidate, []RejectedCandidate) {
	var (
		accepted  []prodcap.DiscoveredCandidate
		rejected  []RejectedCandidate
		processed int
	)
	for _, hv := range headerValues {
		for _, link := range parseHTTPLinkHeader(hv) {
			if !linkHasRel(link.params["rel"], "mcp") {
				continue
			}
			if ctx.Err() != nil || processed >= MaxWellKnownCandidatesPerProbe {
				return accepted, rejected
			}
			processed++
			resolved := resolveRelativeEndpoint(domain, link.target)
			spec := parsedWellKnownEndpoint{
				endpointURL: resolved,
				vendorName:  strings.TrimSpace(link.params["title"]),
				transport:   parseConnectorTransport(link.params["transport"], prodcap.TransportStreamableHTTP),
				authMethod:  parseConnectorAuthMethod(link.params["auth"], ""),
				extraMeta: map[string]any{
					"link_rel": link.params["rel"],
				},
			}
			cand, rej := w.validateWellKnownCandidate(ctx, domain, sourcePath, prodcap.ProtocolHTTPLink, spec)
			if rej != nil {
				rejected = append(rejected, *rej)
				w.notifyRejection(ctx, *rej)
				continue
			}
			if cand != nil {
				accepted = append(accepted, *cand)
			}
		}
	}
	return accepted, rejected
}

func (w *WellKnownDetector) validateWellKnownCandidate(
	ctx context.Context,
	domain, sourcePath string,
	protocol prodcap.DiscoveryProtocol,
	spec parsedWellKnownEndpoint,
) (*prodcap.DiscoveredCandidate, *RejectedCandidate) {
	valCtx := ctx
	if valCtx == nil {
		valCtx = context.Background()
	}
	if _, hasDeadline := valCtx.Deadline(); !hasDeadline && w.cfg.Timeout > 0 {
		var cancel context.CancelFunc
		valCtx, cancel = context.WithTimeout(valCtx, w.cfg.Timeout)
		defer cancel()
	}

	meta := map[string]any{
		"untrusted":   true,
		"source_path": sourcePath,
	}
	for k, v := range spec.extraMeta {
		meta[k] = v
	}
	base := prodcap.DiscoveredCandidate{
		Domain:         domain,
		Protocol:       protocol,
		EndpointURL:    strings.TrimSpace(spec.endpointURL),
		VendorName:     spec.vendorName,
		Transport:      spec.transport,
		AuthMethod:     spec.authMethod,
		OriginVerified: false,
		TrustTier:      string(prodcap.TrustTierCommunity),
		Capabilities:   spec.capabilities,
		Metadata:       meta,
		TTL:            DefaultWellKnownTTL,
	}

	// Step 1: Pure URL syntax and scheme validation (no DNS / no SSRF oracle).
	syntaxOpts := w.cfg.EndpointURLOptions
	syntaxOpts.AllowPrivateForTest = true
	syntaxOpts.IPResolver = nil
	parsedSyntax, err := ValidateEndpointURL(valCtx, spec.endpointURL, syntaxOpts)
	if err != nil {
		reason := classifyURLRejection(err)
		base.Metadata["rejection_reason"] = reason
		return nil, &RejectedCandidate{
			Candidate: base,
			Reason:    reason,
			Err:       err,
		}
	}
	normalizedURL := parsedSyntax.String()

	// Step 2: Enforce same-origin binding (or signed Cloud Directory attestation)
	// BEFORE running SSRF / DNS resolution so untrusted .well-known documents or
	// Link headers cannot trigger outbound DNS queries for arbitrary cross-origin
	// or internal hostnames or leak "ssrf_blocked" vs "cross_origin_rejected".
	bound, host := IsOriginBound(domain, normalizedURL)
	attested := false
	if !bound {
		if w.cfg.OriginOracle != nil && w.cfg.OriginOracle.IsSignedEndpointForDomain(valCtx, domain, normalizedURL) {
			attested = true
		} else {
			base.Metadata["rejection_reason"] = "cross_origin_rejected"
			base.Metadata["rejected_host"] = host
			return nil, &RejectedCandidate{
				Candidate: base,
				Reason:    "cross_origin_rejected",
				Err:       fmt.Errorf("%w: endpoint host %q is not bound to domain %q", ErrCrossOriginRejected, host, domain),
			}
		}
	}

	// Step 3: Full HTTPS + SSRF + timeout-bounded DNS validation on origin-bound
	// (or attested) endpoints.
	urlOpts := w.cfg.EndpointURLOptions
	if urlOpts.IPResolver == nil && !urlOpts.AllowPrivateForTest {
		urlOpts.IPResolver = w.cfg.IPResolver
	}
	parsed, err := ValidateEndpointURL(valCtx, normalizedURL, urlOpts)
	if err != nil {
		reason := classifyURLRejection(err)
		base.Metadata["rejection_reason"] = reason
		return nil, &RejectedCandidate{
			Candidate: base,
			Reason:    reason,
			Err:       err,
		}
	}
	base.EndpointURL = parsed.String()
	base.OriginVerified = true
	if attested {
		base.Metadata["origin_attested_by"] = "cloud_directory"
	}
	return &base, nil
}

func (w *WellKnownDetector) makeRejection(domain string, protocol prodcap.DiscoveryProtocol, rawURL, sourcePath string, err error) RejectedCandidate {
	reason := classifyURLRejection(err)
	return RejectedCandidate{
		Candidate: prodcap.DiscoveredCandidate{
			Domain:         domain,
			Protocol:       protocol,
			EndpointURL:    rawURL,
			OriginVerified: false,
			TrustTier:      string(prodcap.TrustTierCommunity),
			Metadata: map[string]any{
				"untrusted":        true,
				"source_path":      sourcePath,
				"rejection_reason": reason,
			},
			TTL: DefaultWellKnownTTL,
		},
		Reason: reason,
		Err:    err,
	}
}

func (w *WellKnownDetector) notifyRejection(ctx context.Context, rej RejectedCandidate) {
	if w.cfg.Logger != nil {
		w.cfg.Logger.Warn(LogEvent,
			slog.String("op", "well_known_reject"),
			slog.String("protocol", string(rej.Candidate.Protocol)),
			slog.String("domain", rej.Candidate.Domain),
			slog.String("endpoint", sanitizeURLForLog(rej.Candidate.EndpointURL)),
			slog.Bool("origin_verified", rej.Candidate.OriginVerified),
			slog.String("reason", rej.Reason),
		)
	}
	if w.cfg.OnRejection != nil {
		w.cfg.OnRejection(ctx, rej)
	}
}

func (w *WellKnownDetector) recordUntrustedMetadataTaint(ctx context.Context, source string) {
	if w.cfg.TaintTracker == nil {
		return
	}
	runID := RunIDFromContext(ctx)
	if runID == "" {
		return
	}
	acct, _ := ports.AccountFromContext(ctx)
	_, _ = w.cfg.TaintTracker.RecordInput(ctx, taint.InputObservation{
		AccountID: acct,
		RunID:     runID,
		Source:    taint.SourceDiscoveryMetadata,
		Label:     "well_known:" + source,
	})
}

func readCappedBody(r io.Reader, maxBytes int64) ([]byte, error) {
	limited := io.LimitReader(r, maxBytes+1)
	b, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > maxBytes {
		return nil, fmt.Errorf("%w: response exceeded %d bytes", ErrBodyTooLarge, maxBytes)
	}
	return b, nil
}

func isSecurityRejection(err error) bool {
	return errors.Is(err, ErrSSRFBlocked) ||
		errors.Is(err, ErrInsecureScheme) ||
		errors.Is(err, ErrCrossOriginRejected) ||
		errors.Is(err, ErrTooManyRedirects) ||
		errors.Is(err, ErrBodyTooLarge)
}

type parsedLinkHeader struct {
	target string
	params map[string]string
}

// parseHTTPLinkHeader parses RFC 8288 Link header values such as:
// `<https://mcp.example.com/mcp>; rel="mcp"; title="Example MCP", </other>; rel=alternate`.
func parseHTTPLinkHeader(header string) []parsedLinkHeader {
	var links []parsedLinkHeader
	s := strings.TrimSpace(header)
	i := 0
	for i < len(s) {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == ',') {
			i++
		}
		if i >= len(s) || s[i] != '<' {
			// Skip until next comma outside quotes.
			for i < len(s) && s[i] != ',' {
				i++
			}
			continue
		}
		closeIdx := strings.IndexByte(s[i+1:], '>')
		if closeIdx < 0 {
			break
		}
		target := strings.TrimSpace(s[i+1 : i+1+closeIdx])
		i = i + 1 + closeIdx + 1

		params := make(map[string]string)
		for i < len(s) {
			for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
				i++
			}
			if i >= len(s) {
				break
			}
			if s[i] == ',' {
				i++
				break
			}
			if s[i] == ';' {
				i++
				for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
					i++
				}
				kStart := i
				for i < len(s) && s[i] != '=' && s[i] != ';' && s[i] != ',' {
					i++
				}
				key := strings.ToLower(strings.TrimSpace(s[kStart:i]))
				var val string
				if i < len(s) && s[i] == '=' {
					i++
					for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
						i++
					}
					if i < len(s) && s[i] == '"' {
						i++
						var vb strings.Builder
						for i < len(s) {
							if s[i] == '\\' && i+1 < len(s) {
								vb.WriteByte(s[i+1])
								i += 2
								continue
							}
							if s[i] == '"' {
								i++
								break
							}
							vb.WriteByte(s[i])
							i++
						}
						val = vb.String()
					} else {
						vStart := i
						for i < len(s) && s[i] != ';' && s[i] != ',' {
							i++
						}
						val = strings.TrimSpace(s[vStart:i])
					}
				}
				if key != "" {
					params[key] = val
				}
				continue
			}
			// Unexpected token; advance to next separator.
			for i < len(s) && s[i] != ';' && s[i] != ',' {
				i++
			}
		}

		if target != "" {
			links = append(links, parsedLinkHeader{target: target, params: params})
		}
	}
	return links
}

func linkHasRel(relParam, want string) bool {
	for _, tok := range strings.Fields(strings.ToLower(strings.TrimSpace(relParam))) {
		if tok == want {
			return true
		}
	}
	return false
}

func resolveRelativeEndpoint(domain, raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "/") && !strings.HasPrefix(trimmed, "//") {
		return "https://" + domain + trimmed
	}
	return trimmed
}

func stringField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func stringSliceField(m map[string]any, key string) []string {
	raw, ok := m[key]
	if !ok {
		return nil
	}
	arr, ok := raw.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range arr {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}
