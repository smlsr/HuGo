// Package discovery implements HuGo's multi-protocol digital/MCP discovery
// engine and Force-Browser routing policy enforcer (docs/spec/INTEGRATIONS.md,
// docs/spec/DOMAIN-FLOWS.md §F28, D-053, D-054, ticket CAP-MCP-DISCOVERY).
package discovery

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// Domain sentinel errors returned by discovery detectors and the router.
var (
	// ErrSSRFBlocked indicates a target URL or resolved IP points to a private,
	// loopback, link-local, metadata, ULA, CGNAT, or otherwise disallowed destination.
	ErrSSRFBlocked = errors.New("discovery: SSRF destination blocked")

	// ErrInsecureScheme indicates a non-HTTPS URL was rejected by strict HTTPS-only enforcement.
	ErrInsecureScheme = errors.New("discovery: only https endpoints are permitted")

	// ErrCrossOriginRejected indicates a DNS or .well-known endpoint violated
	// same-domain / same-eTLD+1 origin binding without a signed Cloud Directory override.
	ErrCrossOriginRejected = errors.New("discovery: cross-origin endpoint rejected")

	// ErrBodyTooLarge indicates a remote discovery document exceeded its byte cap.
	ErrBodyTooLarge = errors.New("discovery: response body exceeds maximum size")

	// ErrInvalidSignature indicates Ed25519 signature verification failed on a directory feed.
	ErrInvalidSignature = errors.New("discovery: directory feed signature invalid")

	// ErrDirectoryExpired indicates a signed directory feed is expired or not yet valid.
	ErrDirectoryExpired = errors.New("discovery: directory feed expired")

	// ErrUntrustedKey indicates a signed directory feed references an unknown or untrusted key_id.
	ErrUntrustedKey = errors.New("discovery: directory signing key untrusted")

	// ErrApprovalRequired indicates an untrusted or unapproved discovery cannot be
	// silently installed or dispatched without explicit human consent, policy.Decide, and audit.
	ErrApprovalRequired = errors.New("discovery: explicit approval required before installing discovered connector")

	// ErrAuditRequired indicates a discovery install or approval mutation was attempted
	// without an active pre-dispatch audit recorder.
	ErrAuditRequired = errors.New("discovery: pre-dispatch audit recorder is required")

	// ErrPolicyDenied indicates policy.Decide or domain policy denied connector installation.
	ErrPolicyDenied = errors.New("discovery: connector installation denied by policy")

	// ErrTooManyRedirects indicates a well-known probe exceeded the maximum redirect hop count.
	ErrTooManyRedirects = errors.New("discovery: too many HTTP redirects")
)

const (
	// DefaultProbeTimeout bounds each network probe (well-known, directory fetch).
	DefaultProbeTimeout = 5 * time.Second

	// MaxWellKnownBodyBytes caps every /.well-known/* and Link probe body at 512 KiB.
	MaxWellKnownBodyBytes int64 = 512 * 1024

	// MaxDirectoryFeedBodyBytes caps signed Cloud Known Directory HTTP payloads at 2 MiB.
	MaxDirectoryFeedBodyBytes int64 = 2 * 1024 * 1024

	// DefaultMaxRedirects bounds HTTP redirect chains on discovery probes.
	DefaultMaxRedirects = 3
)

// IPResolver resolves a hostname to IP addresses for dial-time SSRF validation.
// *net.Resolver satisfies this interface.
type IPResolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

// OriginTrustOracle checks whether a cross-origin (domain, endpointURL) pair is
// explicitly attested by HuGo's Ed25519-signed Cloud Known Directory.
type OriginTrustOracle interface {
	IsSignedEndpointForDomain(ctx context.Context, domain, endpointURL string) bool
}

// URLValidationOptions controls strict endpoint URL validation.
// Production defaults are fail-closed (HTTPS-only, all private/metadata IPs blocked).
type URLValidationOptions struct {
	// AllowInsecureHTTP allows http:// URLs strictly for offline httptest doubles.
	AllowInsecureHTTP bool
	// AllowPrivateForTest disables private/loopback IP blocking strictly for local httptest doubles.
	AllowPrivateForTest bool
	// IPResolver, when non-nil and AllowPrivateForTest is false, resolves non-IP hostnames
	// and rejects any destination whose DNS records map to a disallowed IP range.
	IPResolver IPResolver
}

// NormalizeDomain canonicalizes and validates a DNS domain name.
// It rejects empty values, URLs, paths, ports, credentials, wildcards, raw IP literals,
// and malformed labels, returning ports.ErrInvalidInput on invalid input.
func NormalizeDomain(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: domain is required", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(s, " \t\r\n/@:?#\\*") {
		return "", fmt.Errorf("%w: domain %q contains disallowed characters", ports.ErrInvalidInput, s)
	}
	s = strings.ToLower(strings.TrimSuffix(s, "."))
	if s == "" || len(s) > 253 {
		return "", fmt.Errorf("%w: domain length out of bounds", ports.ErrInvalidInput)
	}
	if _, ok := parseAnyIP(s); ok {
		return "", fmt.Errorf("%w: domain must be a hostname, not an IP literal", ports.ErrInvalidInput)
	}
	labels := strings.Split(s, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("%w: domain %q must contain at least two labels", ports.ErrInvalidInput, s)
	}
	for _, lbl := range labels {
		if err := validateDNSLabel(lbl); err != nil {
			return "", fmt.Errorf("%w: invalid domain %q: %v", ports.ErrInvalidInput, s, err)
		}
	}
	return s, nil
}

// NormalizeDomainPattern normalizes either an exact domain ("linear.app") or a
// single-level wildcard domain ("*.atlassian.net") used in Cloud Directory feeds.
func NormalizeDomainPattern(raw string) (string, bool, error) {
	s := strings.ToLower(strings.TrimSpace(raw))
	if strings.HasPrefix(s, "*.") {
		base, err := NormalizeDomain(strings.TrimPrefix(s, "*."))
		if err != nil {
			return "", false, err
		}
		if isPublicSuffix(base) {
			return "", false, fmt.Errorf("%w: wildcard pattern %q cannot target a public suffix", ports.ErrInvalidInput, raw)
		}
		return "*." + base, true, nil
	}
	base, err := NormalizeDomain(s)
	if err != nil {
		return "", false, err
	}
	return base, false, nil
}

// DomainMatchesPattern reports whether normalized domain matches a directory pattern
// ("example.com" exact or "*.example.com" subdomain match).
func DomainMatchesPattern(domain, pattern string) bool {
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return false
	}
	normPat, isWildcard, err := NormalizeDomainPattern(pattern)
	if err != nil {
		return false
	}
	if !isWildcard {
		return normDomain == normPat
	}
	suffix := strings.TrimPrefix(normPat, "*") // ".example.com"
	return strings.HasSuffix(normDomain, suffix) && len(normDomain) > len(suffix)
}

func validateDNSLabel(label string) error {
	if len(label) == 0 || len(label) > 63 {
		return errors.New("label length must be 1..63")
	}
	if label[0] == '-' || label[len(label)-1] == '-' {
		return errors.New("label cannot start or end with hyphen")
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		isLower := c >= 'a' && c <= 'z'
		isDigit := c >= '0' && c <= '9'
		if !isLower && !isDigit && c != '-' && c != '_' {
			return fmt.Errorf("invalid character %q in label", c)
		}
	}
	return nil
}

// EffectiveTLDPlusOne returns the registrable domain (eTLD+1) for host using
// standard single-label TLDs, common multi-label ccTLD public suffixes, and
// shared multi-tenant hosting suffixes (so sibling subdomains on shared hosts
// such as victim.github.io and evil.github.io do not share an eTLD+1).
func EffectiveTLDPlusOne(host string) (string, error) {
	norm, err := NormalizeDomain(host)
	if err != nil {
		return "", err
	}
	if isPublicSuffix(norm) {
		return "", fmt.Errorf("%w: %q is a public suffix", ports.ErrInvalidInput, norm)
	}
	labels := strings.Split(norm, ".")
	// Check longest matching multi-label public suffix first (up to 3 labels).
	for suffixLen := min(3, len(labels)-1); suffixLen >= 2; suffixLen-- {
		candidateSuffix := strings.Join(labels[len(labels)-suffixLen:], ".")
		if _, ok := multiLabelPublicSuffixes[candidateSuffix]; ok {
			if len(labels) <= suffixLen {
				return "", fmt.Errorf("%w: %q is a public suffix", ports.ErrInvalidInput, norm)
			}
			return strings.Join(labels[len(labels)-suffixLen-1:], "."), nil
		}
	}
	return strings.Join(labels[len(labels)-2:], "."), nil
}

func isPublicSuffix(host string) bool {
	if !strings.Contains(host, ".") {
		return true
	}
	_, ok := multiLabelPublicSuffixes[host]
	return ok
}

// IsOriginBound reports whether endpointURL's host matches domain directly, is
// a subdomain of domain, or shares the same registrable domain (eTLD+1).
// Raw IP literals, public suffixes, and cross-origin hosts return false.
func IsOriginBound(domain, endpointURL string) (bool, string) {
	normDomain, err := NormalizeDomain(domain)
	if err != nil {
		return false, ""
	}
	u, err := url.Parse(strings.TrimSpace(endpointURL))
	if err != nil {
		return false, ""
	}
	rawHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if rawHost == "" {
		return false, ""
	}
	if _, isIP := parseAnyIP(rawHost); isIP {
		return false, rawHost
	}
	normHost, err := NormalizeDomain(rawHost)
	if err != nil {
		return false, rawHost
	}
	if isPublicSuffix(normDomain) || isPublicSuffix(normHost) {
		return false, normHost
	}
	if normHost == normDomain || strings.HasSuffix(normHost, "."+normDomain) {
		return true, normHost
	}
	domainETLD, err1 := EffectiveTLDPlusOne(normDomain)
	hostETLD, err2 := EffectiveTLDPlusOne(normHost)
	if err1 != nil || err2 != nil {
		return false, normHost
	}
	return domainETLD == hostETLD, normHost
}

// ValidateEndpointURL enforces strict HTTPS-only and SSRF defenses on a candidate
// or probe endpoint URL, rejecting non-HTTPS schemes, embedded credentials,
// control characters, internal/metadata hostnames, literal private/loopback/
// link-local/metadata/CGNAT/ULA/IPv4-mapped-IPv6/obfuscated-IPv4 addresses, and
// (when IPResolver is set) hostnames that resolve to any disallowed IP.
func ValidateEndpointURL(ctx context.Context, rawURL string, opts URLValidationOptions) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty endpoint url", ports.ErrInvalidInput)
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < 0x20 || trimmed[i] == 0x7f {
			return nil, fmt.Errorf("%w: endpoint url contains control characters", ports.ErrInvalidInput)
		}
	}

	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid endpoint url: %v", ports.ErrInvalidInput, err)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed in endpoint urls", ports.ErrInvalidInput)
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "https":
		// Always permitted.
	case "http":
		if !opts.AllowInsecureHTTP {
			return nil, fmt.Errorf("%w: scheme %q rejected", ErrInsecureScheme, scheme)
		}
	default:
		return nil, fmt.Errorf("%w: scheme %q rejected", ErrInsecureScheme, scheme)
	}

	if u.Host == "" {
		return nil, fmt.Errorf("%w: endpoint url missing host", ports.ErrInvalidInput)
	}
	if p := u.Port(); p != "" {
		pn, err := strconv.Atoi(p)
		if err != nil || pn < 1 || pn > 65535 {
			return nil, fmt.Errorf("%w: invalid port %q", ports.ErrInvalidInput, p)
		}
	}

	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return nil, fmt.Errorf("%w: endpoint url missing hostname", ports.ErrInvalidInput)
	}

	if !opts.AllowPrivateForTest {
		if err := CheckHostSSRF(ctx, host, opts.IPResolver); err != nil {
			return nil, err
		}
	}

	u.Scheme = scheme
	u.Fragment = ""
	return u, nil
}

// CheckHostSSRF validates that host is neither a blocked internal/metadata name,
// nor a disallowed IP literal (including IPv4-mapped IPv6 and legacy obfuscated
// IPv4 encodings), nor a hostname that resolves via resolver to any disallowed IP.
func CheckHostSSRF(ctx context.Context, host string, resolver IPResolver) error {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	if h == "" {
		return fmt.Errorf("%w: empty host", ports.ErrInvalidInput)
	}

	if isBlockedHostname(h) {
		return fmt.Errorf("%w: blocked host %q", ErrSSRFBlocked, h)
	}

	if ip, ok := parseAnyIP(h); ok {
		if IsDisallowedIP(ip) {
			return fmt.Errorf("%w: disallowed IP address %s", ErrSSRFBlocked, ip.Unmap().String())
		}
		return nil
	}

	if resolver != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		addrs, err := resolver.LookupIPAddr(ctx, h)
		if err != nil {
			return fmt.Errorf("%w: resolve host %q failed: %v", ErrSSRFBlocked, h, err)
		}
		if len(addrs) == 0 {
			return fmt.Errorf("%w: host %q resolved to no addresses", ErrSSRFBlocked, h)
		}
		for _, a := range addrs {
			ip, ok := netip.AddrFromSlice(a.IP)
			if !ok {
				return fmt.Errorf("%w: unparseable resolved IP for %q", ErrSSRFBlocked, h)
			}
			if IsDisallowedIP(ip) {
				return fmt.Errorf("%w: host %q resolved to disallowed IP %s", ErrSSRFBlocked, h, ip.Unmap().String())
			}
		}
	}
	return nil
}

// IsDisallowedIP returns true when addr is private (RFC 1918), loopback,
// link-local / cloud metadata (169.254.0.0/16, fe80::/10, fd00:ec2::254),
// CGNAT / Alibaba metadata (100.64.0.0/10), IPv6 ULA (fc00::/7), unspecified,
// multicast, broadcast, documentation/test-net, or reserved. IPv4-mapped IPv6
// addresses (::ffff:a.b.c.d) are unmapped before evaluation.
func IsDisallowedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	ip := addr.Unmap()
	if ip.IsLoopback() ||
		ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() ||
		ip.IsUnspecified() ||
		ip.IsInterfaceLocalMulticast() {
		return true
	}
	for _, pfx := range disallowedIPPrefixes {
		if pfx.Contains(ip) {
			return true
		}
	}
	return false
}

// parseAnyIP parses standard IPv4/IPv6 (including zone-stripped and IPv4-mapped IPv6)
// as well as legacy inet_aton obfuscated IPv4 notations (decimal, octal, hex, short form)
// that could otherwise bypass literal IP checks.
func parseAnyIP(host string) (netip.Addr, bool) {
	trimmed := strings.TrimSpace(host)
	trimmed = strings.TrimPrefix(trimmed, "[")
	trimmed = strings.TrimSuffix(trimmed, "]")
	if idx := strings.IndexByte(trimmed, '%'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	if addr, err := netip.ParseAddr(trimmed); err == nil {
		return addr.Unmap(), true
	}
	if addr, ok := parseLegacyIPv4(trimmed); ok {
		return addr, true
	}
	return netip.Addr{}, false
}

// parseLegacyIPv4 recognizes single-integer, 2-part, 3-part, and octal/hex
// dotted IPv4 forms such as "2852039166", "0xa9fea9fe", "0177.0.0.1", "127.1".
func parseLegacyIPv4(host string) (netip.Addr, bool) {
	if host == "" || strings.Contains(host, ":") {
		return netip.Addr{}, false
	}
	parts := strings.Split(host, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, part := range parts {
		if part == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(part, 0, 64)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}

	var ip32 uint32
	switch len(vals) {
	case 1:
		if vals[0] > 0xFFFFFFFF {
			return netip.Addr{}, false
		}
		ip32 = uint32(vals[0])
	case 2:
		if vals[0] > 0xFF || vals[1] > 0xFFFFFF {
			return netip.Addr{}, false
		}
		ip32 = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xFF || vals[1] > 0xFF || vals[2] > 0xFFFF {
			return netip.Addr{}, false
		}
		ip32 = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		for _, v := range vals {
			if v > 0xFF {
				return netip.Addr{}, false
			}
		}
		ip32 = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{
		byte(ip32 >> 24),
		byte(ip32 >> 16),
		byte(ip32 >> 8),
		byte(ip32),
	}), true
}

func isBlockedHostname(host string) bool {
	if _, ok := blockedMetadataHosts[host]; ok {
		return true
	}
	for _, sfx := range blockedHostSuffixes {
		if strings.HasSuffix(host, sfx) {
			return true
		}
	}
	return false
}

// SafeHTTPConfig configures an SSRF-hardened *http.Client for discovery probes.
type SafeHTTPConfig struct {
	Timeout             time.Duration
	MaxRedirects        int
	IPResolver          IPResolver
	AllowInsecureHTTP   bool
	AllowPrivateForTest bool
	// OriginDomain, when non-empty, requires every HTTP redirect hop to remain
	// origin-bound to OriginDomain (or trusted via OriginOracle).
	OriginDomain string
	OriginOracle OriginTrustOracle
	// BaseTransport, when non-nil and AllowPrivateForTest is true, overrides
	// the underlying RoundTripper (used for TLS httptest servers with self-signed certs).
	BaseTransport http.RoundTripper
}

// NewSafeHTTPClient builds an *http.Client with dial-time DNS-rebinding IP
// validation and pinning, disabled ambient proxies, strict redirect validation,
// and bounded timeouts.
func NewSafeHTTPClient(cfg SafeHTTPConfig) *http.Client {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = DefaultProbeTimeout
	}
	maxRedirects := cfg.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = DefaultMaxRedirects
	}

	var transport http.RoundTripper
	if cfg.BaseTransport != nil && cfg.AllowPrivateForTest {
		transport = cfg.BaseTransport
	} else {
		resolver := cfg.IPResolver
		if resolver == nil {
			resolver = net.DefaultResolver
		}
		dialer := &net.Dialer{
			Timeout:   timeout,
			KeepAlive: 15 * time.Second,
		}
		transport = &http.Transport{
			Proxy:                 nil, // Never follow ambient HTTP_PROXY/HTTPS_PROXY to bypass SSRF checks.
			ForceAttemptHTTP2:     true,
			MaxIdleConns:          16,
			IdleConnTimeout:       30 * time.Second,
			TLSHandshakeTimeout:   timeout,
			ResponseHeaderTimeout: timeout,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
			DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(address)
				if err != nil {
					return nil, fmt.Errorf("%w: invalid dial address %q", ErrSSRFBlocked, address)
				}
				if cfg.AllowPrivateForTest {
					return dialer.DialContext(ctx, network, address)
				}
				if err := CheckHostSSRF(ctx, host, nil); err != nil {
					return nil, err
				}
				if ip, ok := parseAnyIP(host); ok {
					if IsDisallowedIP(ip) {
						return nil, fmt.Errorf("%w: disallowed IP %s", ErrSSRFBlocked, ip.String())
					}
					return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				}
				addrs, err := resolver.LookupIPAddr(ctx, host)
				if err != nil {
					return nil, fmt.Errorf("%w: resolve %q: %v", ErrSSRFBlocked, host, err)
				}
				if len(addrs) == 0 {
					return nil, fmt.Errorf("%w: no addresses for %q", ErrSSRFBlocked, host)
				}
				// Validate EVERY returned IP before dialing, and dial ONLY the pinned IP
				// to eliminate DNS rebinding TOCTOU between check and connect.
				validIPs := make([]netip.Addr, 0, len(addrs))
				for _, a := range addrs {
					ip, ok := netip.AddrFromSlice(a.IP)
					if !ok || IsDisallowedIP(ip) {
						return nil, fmt.Errorf("%w: host %q resolved to disallowed IP", ErrSSRFBlocked, host)
					}
					validIPs = append(validIPs, ip.Unmap())
				}
				var lastErr error
				for _, ip := range validIPs {
					conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
					if dialErr == nil {
						return conn, nil
					}
					lastErr = dialErr
				}
				return nil, lastErr
			},
		}
	}

	redirectResolver := cfg.IPResolver
	if !cfg.AllowPrivateForTest && redirectResolver == nil {
		redirectResolver = net.DefaultResolver
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("%w: exceeded %d hops", ErrTooManyRedirects, maxRedirects)
			}
			// Never forward credentials across redirects.
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")

			// Validate syntax, scheme, and literal-IP/blocked-host SSRF before DNS,
			// then enforce origin-binding BEFORE performing any DNS resolution so
			// cross-origin redirects never trigger outbound DNS queries.
			parsed, err := ValidateEndpointURL(req.Context(), req.URL.String(), URLValidationOptions{
				AllowInsecureHTTP:   cfg.AllowInsecureHTTP,
				AllowPrivateForTest: cfg.AllowPrivateForTest,
				IPResolver:          nil,
			})
			if err != nil {
				return err
			}
			if cfg.OriginDomain != "" && !cfg.AllowPrivateForTest {
				bound, _ := IsOriginBound(cfg.OriginDomain, parsed.String())
				if !bound {
					if cfg.OriginOracle == nil || !cfg.OriginOracle.IsSignedEndpointForDomain(req.Context(), cfg.OriginDomain, parsed.String()) {
						return fmt.Errorf("%w: redirect to %q violates origin %q", ErrCrossOriginRejected, sanitizeURLForLog(req.URL.String()), cfg.OriginDomain)
					}
				}
			}
			if !cfg.AllowPrivateForTest && redirectResolver != nil {
				if err := CheckHostSSRF(req.Context(), parsed.Hostname(), redirectResolver); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

// sanitizeURLForLog removes query parameters, fragments, and credentials before logging.
func sanitizeURLForLog(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "[invalid-url]"
	}
	u.User = nil
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

var blockedMetadataHosts = map[string]struct{}{
	"localhost":                  {},
	"localhost.localdomain":      {},
	"ip6-localhost":              {},
	"ip6-loopback":               {},
	"metadata":                   {},
	"metadata.google.internal":   {},
	"metadata.goog":              {},
	"metadata.azure.com":         {},
	"metadata.azure.internal":    {},
	"instance-data":              {},
	"instance-data.ec2.internal": {},
}

var blockedHostSuffixes = []string{
	".localhost",
	".local",
	".localdomain",
	".internal",
	".lan",
	".home.arpa",
}

var disallowedIPPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT & Alibaba Cloud metadata (100.100.100.200)
	netip.MustParsePrefix("127.0.0.0/8"),     // Loopback
	netip.MustParsePrefix("169.254.0.0/16"),  // Link-local & AWS/GCP/Azure IMDS (169.254.169.254)
	netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
	netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918
	netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
	netip.MustParsePrefix("224.0.0.0/4"),     // Multicast
	netip.MustParsePrefix("240.0.0.0/4"),     // Reserved & broadcast
	netip.MustParsePrefix("::/128"),          // Unspecified IPv6
	netip.MustParsePrefix("::1/128"),         // Loopback IPv6
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known prefix
	netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use
	netip.MustParsePrefix("100::/64"),        // Discard-only
	netip.MustParsePrefix("2001:db8::/32"),   // Documentation IPv6
	netip.MustParsePrefix("fc00::/7"),        // IPv6 ULA (includes AWS IPv6 IMDS fd00:ec2::254)
	netip.MustParsePrefix("fe80::/10"),       // IPv6 link-local
	netip.MustParsePrefix("ff00::/8"),        // IPv6 multicast
}

// multiLabelPublicSuffixes enumerates common multi-label public suffixes (ccTLD
// second-level registries + shared multi-tenant hosting suffixes) so eTLD+1
// origin-binding cannot be bypassed via shared hosting or ccTLD siblings.
var multiLabelPublicSuffixes = map[string]struct{}{
	// Common ccTLD 2nd-level registries
	"co.uk": {}, "org.uk": {}, "ac.uk": {}, "gov.uk": {}, "me.uk": {}, "net.uk": {}, "ltd.uk": {}, "plc.uk": {},
	"com.au": {}, "net.au": {}, "org.au": {}, "edu.au": {}, "gov.au": {}, "asn.au": {}, "id.au": {},
	"co.jp": {}, "or.jp": {}, "ne.jp": {}, "ac.jp": {}, "go.jp": {}, "ed.jp": {}, "gr.jp": {},
	"com.br": {}, "net.br": {}, "org.br": {}, "gov.br": {}, "edu.br": {},
	"com.cn": {}, "net.cn": {}, "org.cn": {}, "gov.cn": {}, "edu.cn": {},
	"co.in": {}, "net.in": {}, "org.in": {}, "gov.in": {}, "ac.in": {}, "firm.in": {},
	"co.nz": {}, "net.nz": {}, "org.nz": {}, "govt.nz": {}, "ac.nz": {},
	"co.za": {}, "org.za": {}, "gov.za": {}, "net.za": {}, "ac.za": {},
	"com.mx": {}, "org.mx": {}, "gob.mx": {}, "edu.mx": {},
	"com.sg": {}, "org.sg": {}, "gov.sg": {}, "edu.sg": {},
	"com.hk": {}, "org.hk": {}, "gov.hk": {}, "edu.hk": {},
	"com.tw": {}, "org.tw": {}, "gov.tw": {}, "edu.tw": {},
	"co.kr": {}, "or.kr": {}, "go.kr": {}, "ac.kr": {},
	"co.il": {}, "org.il": {}, "gov.il": {}, "ac.il": {},
	"com.ar": {}, "org.ar": {}, "gov.ar": {},
	"com.tr": {}, "org.tr": {}, "gov.tr": {},
	"com.ua": {}, "org.ua": {}, "gov.ua": {},
	"com.pl": {}, "net.pl": {}, "org.pl": {},
	"co.id": {}, "or.id": {}, "go.id": {},
	"com.my": {}, "org.my": {}, "gov.my": {},
	"com.ph": {}, "org.ph": {}, "gov.ph": {},
	"com.vn": {}, "org.vn": {}, "gov.vn": {},
	"com.co": {}, "com.pe": {}, "com.ec": {}, "com.pk": {}, "com.ng": {},
	"com.eg": {}, "com.sa": {}, "com.ae": {}, "eu.org": {},
	// Shared multi-tenant hosting suffixes (prevent cross-tenant origin-binding)
	"github.io": {}, "gitlab.io": {}, "pages.dev": {}, "workers.dev": {},
	"vercel.app": {}, "netlify.app": {}, "herokuapp.com": {}, "appspot.com": {},
	"run.app": {}, "fly.dev": {}, "cloudfront.net": {}, "amazonaws.com": {},
	"s3.amazonaws.com": {}, "azurewebsites.net": {}, "web.app": {},
	"firebaseapp.com": {}, "onrender.com": {}, "railway.app": {},
	"r2.dev": {}, "ngrok.io": {}, "ngrok-free.app": {},
}
