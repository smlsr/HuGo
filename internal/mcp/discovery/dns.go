package discovery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"sort"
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
	// DefaultDNSTTL is assigned to DNS-discovered candidates when the resolver
	// does not expose a record TTL.
	DefaultDNSTTL = 15 * time.Minute

	dnsDetectorName = "dns"
)

// DNSSECResolver is an optional extension to prodcap.DNSResolver implemented by
// resolvers capable of reporting DNSSEC validation status (AD bit).
type DNSSECResolver interface {
	LookupTXTWithDNSSEC(ctx context.Context, name string) (records []string, dnssecValid *bool, err error)
	LookupSRVWithDNSSEC(ctx context.Context, service, proto, name string) (cname string, addrs []*prodcap.SRVRecord, dnssecValid *bool, err error)
}

// NetDNSResolver adapts *net.Resolver to prodcap.DNSResolver for live DNS lookups.
type NetDNSResolver struct {
	Resolver *net.Resolver
}

var _ prodcap.DNSResolver = (*NetDNSResolver)(nil)

func (n *NetDNSResolver) resolver() *net.Resolver {
	if n != nil && n.Resolver != nil {
		return n.Resolver
	}
	return net.DefaultResolver
}

// LookupTXT resolves TXT records for name using the underlying *net.Resolver.
func (n *NetDNSResolver) LookupTXT(ctx context.Context, name string) ([]string, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: DNS name is required", ports.ErrInvalidInput)
	}
	recs, err := n.resolver().LookupTXT(ctx, trimmed)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return nil, ports.ErrNotFound
		}
		return nil, err
	}
	if len(recs) == 0 {
		return nil, ports.ErrNotFound
	}
	return recs, nil
}

// LookupSRV resolves SRV records for _service._proto.name using *net.Resolver.
func (n *NetDNSResolver) LookupSRV(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, error) {
	if strings.TrimSpace(service) == "" || strings.TrimSpace(proto) == "" || strings.TrimSpace(name) == "" {
		return "", nil, fmt.Errorf("%w: service, proto, and name are required", ports.ErrInvalidInput)
	}
	cname, raw, err := n.resolver().LookupSRV(ctx, service, proto, name)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return "", nil, ports.ErrNotFound
		}
		return "", nil, err
	}
	if len(raw) == 0 {
		return "", nil, ports.ErrNotFound
	}
	out := make([]*prodcap.SRVRecord, len(raw))
	for i, r := range raw {
		out[i] = &prodcap.SRVRecord{
			Target:   r.Target,
			Port:     r.Port,
			Priority: r.Priority,
			Weight:   r.Weight,
		}
	}
	return cname, out, nil
}

// DNSDetectorConfig configures the DNS TXT/SRV/Poppy/Agent discovery detector.
type DNSDetectorConfig struct {
	// Resolver performs TXT and SRV lookups. Required.
	Resolver prodcap.DNSResolver
	// IPResolver optionally resolves candidate endpoint hostnames to verify
	// dial-time SSRF safety (rejecting records whose host resolves to private/metadata IPs).
	IPResolver IPResolver
	// OriginOracle optionally allows cross-origin endpoints ONLY when attested by
	// HuGo's Ed25519-signed Cloud Known Directory.
	OriginOracle OriginTrustOracle
	// TaintTracker optionally taints the active run with taint.SourceDiscoveryMetadata
	// whenever untrusted DNS discovery metadata is ingested.
	TaintTracker *taint.Tracker
	// OnRejection optionally receives every rejected spoofed/SSRF/malformed candidate.
	OnRejection func(ctx context.Context, rej RejectedCandidate)
	Logger      *slog.Logger
	Tracer      trace.Tracer
}

// DNSDetector discovers MCP, Poppy, and Agent endpoints via DNS TXT and SRV records:
//   - _mcp.<domain>      (TXT  -> ProtocolDNSTXT)
//   - _mcp._tcp.<domain> (SRV  -> ProtocolDNSSRV)
//   - _poppy.<domain>    (TXT  -> ProtocolPoppy)
//   - _agent.<domain>    (TXT  -> ProtocolDNSTXT, metadata record_prefix="_agent")
//
// It enforces strict HTTPS-only URLs, literal and dial-time SSRF protection,
// DNSSEC flag recording, and strict origin-binding (endpointHost == domain or
// same eTLD+1 unless signed by Cloud Directory).
type DNSDetector struct {
	cfg    DNSDetectorConfig
	tracer trace.Tracer
}

var (
	_ prodcap.IntegrationDetector = (*DNSDetector)(nil)
	_ DetailedDetector            = (*DNSDetector)(nil)
)

// NewDNSDetector creates a DNS discovery detector over cfg.Resolver.
func NewDNSDetector(cfg DNSDetectorConfig) (*DNSDetector, error) {
	if cfg.Resolver == nil {
		return nil, fmt.Errorf("%w: DNSResolver is required", ports.ErrInvalidInput)
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer(telemetry.InstrumentationName)
	}
	return &DNSDetector{
		cfg:    cfg,
		tracer: tr,
	}, nil
}

// Name returns the detector identifier ("dns").
func (d *DNSDetector) Name() string { return dnsDetectorName }

// Detect returns only validated, origin-verified, SSRF-clean DNS candidates.
// Spoofed cross-origin or SSRF records are never returned here; callers needing
// structured rejection diagnostics can use DetectDetailed or OnRejection.
func (d *DNSDetector) Detect(ctx context.Context, domain string) ([]prodcap.DiscoveredCandidate, error) {
	accepted, _, err := d.DetectDetailed(ctx, domain)
	return accepted, err
}

// DetectDetailed probes _mcp.<domain>, _mcp._tcp.<domain>, _poppy.<domain>, and
// _agent.<domain>, returning both accepted candidates and rejected spoofed/SSRF
// candidates (marked OriginVerified=false).
func (d *DNSDetector) DetectDetailed(ctx context.Context, domain string) ([]prodcap.DiscoveredCandidate, []RejectedCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return nil, nil, err
	}

	var span trace.Span
	if d.tracer != nil {
		ctx, span = d.tracer.Start(ctx, "mcp.discovery.dns")
		defer span.End()
	}

	var (
		accepted []prodcap.DiscoveredCandidate
		rejected []RejectedCandidate
		hardErrs []error
		lookups  int
	)

	// 1. TXT lookups: _mcp.<domain>, _poppy.<domain>, _agent.<domain>.
	txtProbes := []struct {
		prefix   string
		protocol prodcap.DiscoveryProtocol
		kind     string
	}{
		{prefix: "_mcp", protocol: prodcap.ProtocolDNSTXT, kind: "mcp"},
		{prefix: "_poppy", protocol: prodcap.ProtocolPoppy, kind: "poppy"},
		{prefix: "_agent", protocol: prodcap.ProtocolDNSTXT, kind: "agent"},
	}

	for _, probe := range txtProbes {
		lookups++
		fqdn := probe.prefix + "." + normDomain
		records, dnssec, lookupErr := d.lookupTXT(ctx, fqdn)
		if lookupErr != nil {
			if !isDNSNotFound(lookupErr) {
				hardErrs = append(hardErrs, fmt.Errorf("TXT %s: %w", fqdn, lookupErr))
			}
			continue
		}
		d.recordUntrustedMetadataTaint(ctx, fqdn)
		for _, rec := range records {
			cand, rej := d.evaluateTXTRecord(ctx, normDomain, fqdn, probe.prefix, probe.kind, probe.protocol, rec, dnssec)
			if rej != nil {
				rejected = append(rejected, *rej)
				d.notifyRejection(ctx, *rej)
				continue
			}
			if cand != nil {
				accepted = append(accepted, *cand)
			}
		}
	}

	// 2. SRV lookup: _mcp._tcp.<domain>.
	lookups++
	srvFQDN := "_mcp._tcp." + normDomain
	_, srvAddrs, srvDNSSEC, srvErr := d.lookupSRV(ctx, "mcp", "tcp", normDomain)
	if srvErr != nil {
		if !isDNSNotFound(srvErr) {
			hardErrs = append(hardErrs, fmt.Errorf("SRV %s: %w", srvFQDN, srvErr))
		}
	} else {
		d.recordUntrustedMetadataTaint(ctx, srvFQDN)
		sorted := make([]*prodcap.SRVRecord, 0, len(srvAddrs))
		for _, a := range srvAddrs {
			if a != nil {
				sorted = append(sorted, a)
			}
		}
		sort.SliceStable(sorted, func(i, j int) bool {
			if sorted[i].Priority != sorted[j].Priority {
				return sorted[i].Priority < sorted[j].Priority
			}
			return sorted[i].Weight > sorted[j].Weight
		})
		for _, srv := range sorted {
			cand, rej := d.evaluateSRVRecord(ctx, normDomain, srvFQDN, srv, srvDNSSEC)
			if rej != nil {
				rejected = append(rejected, *rej)
				d.notifyRejection(ctx, *rej)
				continue
			}
			if cand != nil {
				accepted = append(accepted, *cand)
			}
		}
	}

	accepted = rankAndDedupeCandidates(accepted)

	if span != nil {
		span.SetAttributes(
			attribute.Int("candidate_count", len(accepted)),
			attribute.Int("rejected_count", len(rejected)),
			attribute.Int("error_count", len(hardErrs)),
		)
		if len(hardErrs) == lookups && len(accepted) == 0 && len(rejected) == 0 {
			span.SetStatus(codes.Error, "all DNS lookups failed")
		} else {
			span.SetStatus(codes.Ok, "")
		}
	}

	if len(hardErrs) == lookups && len(accepted) == 0 && len(rejected) == 0 {
		return nil, nil, errors.Join(hardErrs...)
	}
	return accepted, rejected, nil
}

func (d *DNSDetector) lookupTXT(ctx context.Context, name string) ([]string, *bool, error) {
	if ext, ok := d.cfg.Resolver.(DNSSECResolver); ok {
		return ext.LookupTXTWithDNSSEC(ctx, name)
	}
	recs, err := d.cfg.Resolver.LookupTXT(ctx, name)
	return recs, nil, err
}

func (d *DNSDetector) lookupSRV(ctx context.Context, service, proto, name string) (string, []*prodcap.SRVRecord, *bool, error) {
	if ext, ok := d.cfg.Resolver.(DNSSECResolver); ok {
		return ext.LookupSRVWithDNSSEC(ctx, service, proto, name)
	}
	cname, addrs, err := d.cfg.Resolver.LookupSRV(ctx, service, proto, name)
	return cname, addrs, nil, err
}

func (d *DNSDetector) evaluateTXTRecord(
	ctx context.Context,
	domain, fqdn, prefix, kind string,
	protocol prodcap.DiscoveryProtocol,
	rawRecord string,
	dnssec *bool,
) (*prodcap.DiscoveredCandidate, *RejectedCandidate) {
	fields := parseDNSTXTFields(rawRecord)
	rawURL := firstNonEmptyField(fields, "url", "endpoint", "endpoint_url", "mcp", "uri")
	if rawURL == "" {
		return nil, nil
	}

	transport := parseConnectorTransport(fields["transport"], prodcap.TransportStreamableHTTP)
	auth := parseConnectorAuthMethod(fields["auth"], fields["auth_method"])
	vendor := strings.TrimSpace(firstNonEmptyField(fields, "vendor", "vendor_name", "name"))
	var caps []string
	if rawCaps := strings.TrimSpace(fields["caps"]); rawCaps != "" {
		for _, c := range strings.Split(rawCaps, ",") {
			if tc := strings.TrimSpace(c); tc != "" {
				caps = append(caps, tc)
			}
		}
	}

	meta := map[string]any{
		"untrusted":       true,
		"dns_record_name": fqdn,
		"record_prefix":   prefix,
		"record_kind":     kind,
	}
	if v := strings.TrimSpace(fields["v"]); v != "" {
		meta["record_version"] = v
	}
	if dnssec != nil {
		meta["dnssec_valid"] = *dnssec
	}

	return d.validateAndBuildCandidate(ctx, candidateBuildInput{
		domain:       domain,
		protocol:     protocol,
		rawEndpoint:  rawURL,
		vendor:       vendor,
		transport:    transport,
		authMethod:   auth,
		dnssec:       dnssec,
		capabilities: caps,
		metadata:     meta,
	})
}

func (d *DNSDetector) evaluateSRVRecord(
	ctx context.Context,
	domain, fqdn string,
	srv *prodcap.SRVRecord,
	dnssec *bool,
) (*prodcap.DiscoveredCandidate, *RejectedCandidate) {
	target := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(srv.Target), "."))
	if target == "" {
		// RFC 2782: "." target explicitly indicates the service is unavailable.
		return nil, nil
	}

	meta := map[string]any{
		"untrusted":       true,
		"dns_record_name": fqdn,
		"record_prefix":   "_mcp._tcp",
		"record_kind":     "mcp_srv",
		"srv_priority":    srv.Priority,
		"srv_weight":      srv.Weight,
		"srv_port":        srv.Port,
	}
	if dnssec != nil {
		meta["dnssec_valid"] = *dnssec
	}

	if srv.Port == 0 || srv.Port == 80 {
		rawBad := fmt.Sprintf("http://%s:%d/mcp", target, srv.Port)
		return nil, &RejectedCandidate{
			Candidate: prodcap.DiscoveredCandidate{
				Domain:         domain,
				Protocol:       prodcap.ProtocolDNSSRV,
				EndpointURL:    rawBad,
				Transport:      prodcap.TransportStreamableHTTP,
				OriginVerified: false,
				DNSSECValid:    cloneBoolPtr(dnssec),
				TrustTier:      string(prodcap.TrustTierCommunity),
				Metadata:       meta,
				TTL:            DefaultDNSTTL,
			},
			Reason: "insecure_scheme",
			Err:    fmt.Errorf("%w: SRV port %d is not HTTPS", ErrInsecureScheme, srv.Port),
		}
	}

	hostPort := target
	if srv.Port != 443 {
		if strings.Contains(target, ":") && !strings.HasPrefix(target, "[") {
			hostPort = fmt.Sprintf("[%s]:%d", target, srv.Port)
		} else {
			hostPort = fmt.Sprintf("%s:%d", target, srv.Port)
		}
	}
	rawURL := (&url.URL{
		Scheme: "https",
		Host:   hostPort,
		Path:   "/mcp",
	}).String()

	return d.validateAndBuildCandidate(ctx, candidateBuildInput{
		domain:      domain,
		protocol:    prodcap.ProtocolDNSSRV,
		rawEndpoint: rawURL,
		transport:   prodcap.TransportStreamableHTTP,
		authMethod:  prodcap.AuthMethodOAuth21,
		dnssec:      dnssec,
		metadata:    meta,
	})
}

type candidateBuildInput struct {
	domain       string
	protocol     prodcap.DiscoveryProtocol
	rawEndpoint  string
	vendor       string
	transport    prodcap.ConnectorTransport
	authMethod   prodcap.ConnectorAuthMethod
	dnssec       *bool
	capabilities []string
	metadata     map[string]any
}

func (d *DNSDetector) validateAndBuildCandidate(
	ctx context.Context,
	in candidateBuildInput,
) (*prodcap.DiscoveredCandidate, *RejectedCandidate) {
	base := prodcap.DiscoveredCandidate{
		Domain:         in.domain,
		Protocol:       in.protocol,
		EndpointURL:    strings.TrimSpace(in.rawEndpoint),
		VendorName:     in.vendor,
		Transport:      in.transport,
		AuthMethod:     in.authMethod,
		OriginVerified: false,
		DNSSECValid:    cloneBoolPtr(in.dnssec),
		TrustTier:      string(prodcap.TrustTierCommunity),
		Capabilities:   in.capabilities,
		Metadata:       in.metadata,
		TTL:            DefaultDNSTTL,
	}

	// Step 1: Strict HTTPS-only + literal & dial-time IP SSRF validation.
	parsed, err := ValidateEndpointURL(ctx, in.rawEndpoint, URLValidationOptions{
		AllowInsecureHTTP:   false,
		AllowPrivateForTest: false,
		IPResolver:          d.cfg.IPResolver,
	})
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

	// Step 2: Strict origin-binding (endpointHost == domain, subdomain, or same eTLD+1)
	// unless attested by HuGo's Ed25519-signed Cloud Known Directory.
	bound, host := IsOriginBound(in.domain, parsed.String())
	if !bound {
		if d.cfg.OriginOracle != nil && d.cfg.OriginOracle.IsSignedEndpointForDomain(ctx, in.domain, parsed.String()) {
			base.OriginVerified = true
			base.Metadata["origin_attested_by"] = "cloud_directory"
			return &base, nil
		}
		base.Metadata["rejection_reason"] = "cross_origin_rejected"
		base.Metadata["rejected_host"] = host
		return nil, &RejectedCandidate{
			Candidate: base,
			Reason:    "cross_origin_rejected",
			Err:       fmt.Errorf("%w: endpoint host %q is not bound to domain %q", ErrCrossOriginRejected, host, in.domain),
		}
	}

	base.OriginVerified = true
	return &base, nil
}

func (d *DNSDetector) notifyRejection(ctx context.Context, rej RejectedCandidate) {
	if d.cfg.Logger != nil {
		d.cfg.Logger.Warn(LogEvent,
			slog.String("op", "dns_reject"),
			slog.String("protocol", string(rej.Candidate.Protocol)),
			slog.String("domain", rej.Candidate.Domain),
			slog.String("endpoint", sanitizeURLForLog(rej.Candidate.EndpointURL)),
			slog.Bool("origin_verified", rej.Candidate.OriginVerified),
			slog.String("reason", rej.Reason),
		)
	}
	if d.cfg.OnRejection != nil {
		d.cfg.OnRejection(ctx, rej)
	}
}

func (d *DNSDetector) recordUntrustedMetadataTaint(ctx context.Context, fqdn string) {
	if d.cfg.TaintTracker == nil {
		return
	}
	runID := RunIDFromContext(ctx)
	if runID == "" {
		return
	}
	acct, _ := ports.AccountFromContext(ctx)
	_, _ = d.cfg.TaintTracker.RecordInput(ctx, taint.InputObservation{
		AccountID: acct,
		RunID:     runID,
		Source:    taint.SourceDiscoveryMetadata,
		Label:     "dns:" + fqdn,
	})
}

// parseDNSTXTFields parses space- or semicolon-delimited k=v TXT records
// (supporting quoted values) as well as a bare https:// URL record.
func parseDNSTXTFields(raw string) map[string]string {
	out := make(map[string]string)
	s := strings.TrimSpace(raw)
	if s == "" {
		return out
	}
	if strings.HasPrefix(strings.ToLower(s), "https://") || strings.HasPrefix(strings.ToLower(s), "http://") {
		out["url"] = s
		return out
	}

	tokens := splitTXTTokens(s)
	for _, tok := range tokens {
		idx := strings.IndexByte(tok, '=')
		if idx <= 0 {
			continue
		}
		k := strings.ToLower(strings.TrimSpace(tok[:idx]))
		v := strings.TrimSpace(tok[idx+1:])
		v = strings.Trim(v, `"'`)
		if k != "" && v != "" {
			out[k] = v
		}
	}
	return out
}

func splitTXTTokens(s string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			tokens = append(tokens, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
			continue
		}
		switch c {
		case '"', '\'':
			quote = c
		case ' ', '\t', ';':
			flush()
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return tokens
}

func firstNonEmptyField(m map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(m[k]); v != "" {
			return v
		}
	}
	return ""
}

func parseConnectorTransport(raw string, fallback prodcap.ConnectorTransport) prodcap.ConnectorTransport {
	norm := prodcap.ConnectorTransport(strings.ToLower(strings.TrimSpace(raw)))
	if norm.Valid() {
		return norm
	}
	return fallback
}

func parseConnectorAuthMethod(primary, secondary string) prodcap.ConnectorAuthMethod {
	for _, raw := range []string{primary, secondary} {
		norm := prodcap.ConnectorAuthMethod(strings.ToLower(strings.TrimSpace(raw)))
		if norm.Valid() {
			return norm
		}
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "oauth", "oauth2", "oauth2.1":
			return prodcap.AuthMethodOAuth21
		case "bearer", "apikey":
			return prodcap.AuthMethodAPIKey
		}
	}
	return prodcap.AuthMethodOAuth21
}

func classifyURLRejection(err error) string {
	switch {
	case errors.Is(err, ErrSSRFBlocked):
		return "ssrf_blocked"
	case errors.Is(err, ErrInsecureScheme):
		return "insecure_scheme"
	case errors.Is(err, ErrCrossOriginRejected):
		return "cross_origin_rejected"
	case errors.Is(err, ErrBodyTooLarge):
		return "body_too_large"
	case errors.Is(err, ErrTooManyRedirects):
		return "too_many_redirects"
	default:
		return "invalid_url"
	}
}

func isDNSNotFound(err error) bool {
	if errors.Is(err, ports.ErrNotFound) {
		return true
	}
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

func cloneBoolPtr(b *bool) *bool {
	if b == nil {
		return nil
	}
	v := *b
	return &v
}

type runIDContextKey struct{}

// WithDiscoveryRunID attaches an active run ID to ctx so detectors with a
// configured *taint.Tracker can mark the run tainted when ingesting untrusted
// DNS or .well-known metadata.
func WithDiscoveryRunID(ctx context.Context, runID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runIDContextKey{}, strings.TrimSpace(runID))
}

// RunIDFromContext retrieves the run ID attached via WithDiscoveryRunID.
func RunIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(runIDContextKey{}).(string); ok {
		return v
	}
	return ""
}
