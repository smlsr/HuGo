package cloudmcp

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

// ErrSSRFBlocked indicates a cloud browser endpoint or redirect resolved to a
// loopback, RFC 1918 private, link-local, or cloud metadata address when
// private endpoints are disallowed.
var ErrSSRFBlocked = fmt.Errorf("%w: ssrf private or metadata endpoint refused", ports.ErrSiteBlocked)

// Resolver abstracts DNS lookup so SSRF defenses can be tested deterministically
// without live network queries.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

var (
	blockedPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),       // "This network" (RFC 1122)
		netip.MustParsePrefix("10.0.0.0/8"),      // RFC 1918
		netip.MustParsePrefix("100.64.0.0/10"),   // Shared address space / CGNAT (RFC 6598) & Alibaba metadata 100.100.100.200
		netip.MustParsePrefix("127.0.0.0/8"),     // Loopback
		netip.MustParsePrefix("169.254.0.0/16"),  // Link-local & AWS/GCP/Azure metadata (169.254.169.254)
		netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
		netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918
		netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking
		netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
		netip.MustParsePrefix("224.0.0.0/4"),     // Multicast
		netip.MustParsePrefix("240.0.0.0/4"),     // Reserved / broadcast
		netip.MustParsePrefix("::/128"),          // Unspecified IPv6
		netip.MustParsePrefix("::1/128"),         // Loopback IPv6
		netip.MustParsePrefix("100::/64"),        // Discard-only IPv6
		netip.MustParsePrefix("2001:db8::/32"),   // Documentation IPv6
		netip.MustParsePrefix("fc00::/7"),        // Unique local IPv6 (includes AWS IPv6 IMDS fd00:ec2::254)
		netip.MustParsePrefix("fe80::/10"),       // Link-local IPv6
		netip.MustParsePrefix("ff00::/8"),        // Multicast IPv6
	}

	metadataHosts = map[string]struct{}{
		"metadata":                   {},
		"metadata.google.internal":   {},
		"metadata.goog":              {},
		"metadata.azure.internal":    {},
		"instance-data":              {},
		"instance-data.ec2.internal": {},
	}
)

// ValidateEndpointURL validates a remote cloud browser MCP or remote CDP
// endpoint URL, enforcing scheme rules, forbidding embedded credentials, and
// refusing private, loopback, link-local, or cloud metadata hosts unless
// allowPrivate is explicitly enabled for local/fake test fixtures.
func ValidateEndpointURL(rawURL string, allowPrivate bool) (*url.URL, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: endpoint_url is required", ports.ErrInvalidInput)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid endpoint_url", ports.ErrInvalidInput)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: endpoint_url must not embed credentials", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	switch scheme {
	case "https", "wss":
		// Always permitted schemes.
	case "http", "ws":
		if !allowPrivate {
			return nil, fmt.Errorf("%w: plaintext %s endpoint requires private test mode", ErrSSRFBlocked, scheme)
		}
	default:
		return nil, fmt.Errorf("%w: unsupported endpoint scheme %q", ErrSSRFBlocked, scheme)
	}

	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return nil, fmt.Errorf("%w: endpoint_url host is required", ports.ErrInvalidInput)
	}
	if !allowPrivate {
		if err := checkPublicHostLiteral(host); err != nil {
			return nil, err
		}
	}
	return u, nil
}

// ValidateNavigationURL checks whether a page navigation target or site origin
// is permitted under HUGO's sensitive-site and cloud-metadata guardrails.
func ValidateNavigationURL(rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return fmt.Errorf("%w: url is required", ports.ErrInvalidInput)
	}
	if ports.IsSensitiveBrowserURL(trimmed) {
		return fmt.Errorf("%w: target url is blocked by sensitive-site policy", ports.ErrSiteBlocked)
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return fmt.Errorf("%w: invalid url", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("%w: navigation scheme %q is blocked", ports.ErrSiteBlocked, scheme)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return fmt.Errorf("%w: navigation host is required", ports.ErrInvalidInput)
	}
	if isMetadataHostOrIP(host) {
		return fmt.Errorf("%w: cloud metadata target is blocked", ports.ErrSiteBlocked)
	}
	return nil
}

func isMetadataHostOrIP(host string) bool {
	if _, ok := metadataHosts[host]; ok {
		return true
	}
	if strings.HasSuffix(host, ".internal") && strings.Contains(host, "metadata") {
		return true
	}
	if addr, ok := parseHostIP(host); ok {
		addr = addr.Unmap()
		if addr == netip.MustParseAddr("169.254.169.254") ||
			addr == netip.MustParseAddr("100.100.100.200") ||
			addr == netip.MustParseAddr("fd00:ec2::254") ||
			addr.IsLinkLocalUnicast() {
			return true
		}
	}
	return false
}

func checkPublicHostLiteral(rawHost string) error {
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(rawHost), "."))
	if host == "" {
		return fmt.Errorf("%w: empty host", ErrSSRFBlocked)
	}
	if _, ok := metadataHosts[host]; ok {
		return fmt.Errorf("%w: metadata host %q blocked", ErrSSRFBlocked, host)
	}
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		strings.HasSuffix(host, ".localdomain") ||
		strings.HasSuffix(host, ".home.arpa") ||
		strings.HasSuffix(host, ".lan") {
		return fmt.Errorf("%w: local or internal host %q blocked", ErrSSRFBlocked, host)
	}
	if addr, ok := parseHostIP(host); ok {
		if isBlockedIP(addr) {
			return fmt.Errorf("%w: private or reserved address %s blocked", ErrSSRFBlocked, addr.Unmap().String())
		}
		return nil
	}
	if ports.IsPrivateOrLocalHost(host) {
		return fmt.Errorf("%w: private host %q blocked", ErrSSRFBlocked, host)
	}
	return nil
}

// parseHostIP parses standard IPv4/IPv6 literals as well as obfuscated IPv4
// forms (single decimal/hex/octal integer or mixed-radix dotted quads) so
// SSRF filters cannot be bypassed with 0xa9fea9fe or 2852039166.
func parseHostIP(host string) (netip.Addr, bool) {
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr, true
	}
	// Strip IPv6 zone if present.
	if i := strings.IndexByte(host, '%'); i > 0 {
		if addr, err := netip.ParseAddr(host[:i]); err == nil {
			return addr, true
		}
	}
	if ipv4, ok := parseLegacyIPv4(host); ok {
		return ipv4, true
	}
	return netip.Addr{}, false
}

func parseLegacyIPv4(host string) (netip.Addr, bool) {
	if host == "" || strings.ContainsAny(host, ":[] ") {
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
		v, err := strconv.ParseUint(part, 0, 64)
		if err != nil {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var combined uint32
	switch len(vals) {
	case 1:
		if vals[0] > 0xffffffff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0])
	case 2:
		if vals[0] > 0xff || vals[1] > 0xffffff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0]<<24 | vals[1])
	case 3:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xffff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0]<<24 | vals[1]<<16 | vals[2])
	case 4:
		if vals[0] > 0xff || vals[1] > 0xff || vals[2] > 0xff || vals[3] > 0xff {
			return netip.Addr{}, false
		}
		combined = uint32(vals[0]<<24 | vals[1]<<16 | vals[2]<<8 | vals[3])
	}
	return netip.AddrFrom4([4]byte{
		byte(combined >> 24),
		byte(combined >> 16),
		byte(combined >> 8),
		byte(combined),
	}), true
}

func isBlockedIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	for _, pfx := range blockedPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// resolveAndValidateIPs resolves host via resolver and verifies every returned
// address is public when allowPrivate is false.
func resolveAndValidateIPs(ctx context.Context, host string, allowPrivate bool, resolver Resolver) ([]netip.Addr, error) {
	if !allowPrivate {
		if err := checkPublicHostLiteral(host); err != nil {
			return nil, err
		}
	}
	if addr, ok := parseHostIP(host); ok {
		addr = addr.Unmap()
		if !allowPrivate && isBlockedIP(addr) {
			return nil, fmt.Errorf("%w: resolved private or metadata address %s", ErrSSRFBlocked, addr.String())
		}
		return []netip.Addr{addr}, nil
	}
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	addrs, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("%w: dns lookup failed: %v", ports.ErrBackendUnavailable, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: dns lookup returned no addresses", ports.ErrBackendUnavailable)
	}
	verified := make([]netip.Addr, 0, len(addrs))
	for _, addr := range addrs {
		addr = addr.Unmap()
		if !allowPrivate && isBlockedIP(addr) {
			return nil, fmt.Errorf("%w: host %q resolved to blocked address %s", ErrSSRFBlocked, host, addr.String())
		}
		verified = append(verified, addr)
	}
	return verified, nil
}

// newSafeDialContext returns a DialContext that resolves DNS via resolver,
// rejects private/link-local/metadata addresses when allowPrivate is false,
// and dials the verified IP directly to defeat DNS-rebinding TOCTOU.
func newSafeDialContext(allowPrivate bool, resolver Resolver, dialTimeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dialTimeout <= 0 {
		dialTimeout = 10 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   dialTimeout,
		KeepAlive: 30 * time.Second,
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid dial address", ports.ErrInvalidInput)
		}
		ips, err := resolveAndValidateIPs(ctx, host, allowPrivate, resolver)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			target := net.JoinHostPort(ip.String(), port)
			conn, dialErr := dialer.DialContext(ctx, network, target)
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
			if ctx.Err() != nil {
				break
			}
		}
		if lastErr == nil {
			lastErr = errors.New("no dialable addresses")
		}
		return nil, lastErr
	}
}

// NewSafeHTTPClient builds an HTTP client configured with SSRF-protected DNS
// resolution, proxy disabling in non-private mode, and strict redirect checks.
func NewSafeHTTPClient(timeout time.Duration, allowPrivate bool, resolver Resolver) *http.Client {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	tr := &http.Transport{
		DialContext:           newSafeDialContext(allowPrivate, resolver, min(timeout, 10*time.Second)),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		TLSClientConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
	if allowPrivate {
		tr.Proxy = nil
	} else {
		// Never delegate egress through ambient HTTP_PROXY env vars that would
		// bypass the SSRF-checked DialContext.
		tr.Proxy = nil
	}

	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return fmt.Errorf("%w: too many redirects", ErrSSRFBlocked)
			}
			if _, err := ValidateEndpointURL(req.URL.String(), allowPrivate); err != nil {
				return err
			}
			if len(via) > 0 {
				prev := via[len(via)-1].URL
				// Prevent cross-origin redirects that could leak API key headers
				// or pivot to a different host.
				if !strings.EqualFold(prev.Scheme, req.URL.Scheme) || !strings.EqualFold(prev.Host, req.URL.Host) {
					return fmt.Errorf("%w: cross-origin redirect refused", ErrSSRFBlocked)
				}
			}
			return nil
		},
	}
}

// dialSafeWebSocketConn validates a ws:// or wss:// remote CDP endpoint, checks
// DNS against the SSRF blocklist, and opens a TCP or TLS connection directly to
// the verified IP while preserving TLS ServerName SNI.
func dialSafeWebSocketConn(ctx context.Context, rawURL string, allowPrivate bool, resolver Resolver, dialTimeout time.Duration) (net.Conn, *url.URL, error) {
	u, err := ValidateEndpointURL(rawURL, allowPrivate)
	if err != nil {
		return nil, nil, err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "ws" && scheme != "wss" {
		return nil, nil, fmt.Errorf("%w: remote cdp requires ws or wss scheme", ports.ErrInvalidInput)
	}
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		if scheme == "wss" {
			port = "443"
		} else {
			port = "80"
		}
	}
	dialFn := newSafeDialContext(allowPrivate, resolver, dialTimeout)
	conn, err := dialFn(ctx, "tcp", net.JoinHostPort(host, port))
	if err != nil {
		return nil, nil, err
	}
	if scheme == "wss" {
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName: host,
			MinVersion: tls.VersionTLS12,
		})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = conn.Close()
			return nil, nil, err
		}
		return tlsConn, u, nil
	}
	return conn, u, nil
}
