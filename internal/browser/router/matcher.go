package router

import (
	"net"
	"net/netip"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	// cgnatPrefix covers RFC 6598 shared address space (100.64.0.0/10),
	// commonly used by Tailscale and corporate overlay VPNs.
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

// SanitizeSiteOrigin extracts strictly "scheme://host[:port]" from rawURL,
// stripping credentials/userinfo, paths, query strings, and fragments so tokens
// or secrets embedded in URLs never leak into logs, spans, metrics, or events.
func SanitizeSiteOrigin(rawURL string) string {
	u, ok := parseNormalizedURL(rawURL)
	if !ok {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme == "" {
		scheme = "https"
	}
	if port := strings.TrimSpace(u.Port()); port != "" {
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]"
	}
	return scheme + "://" + host
}

// ExtractHost returns the normalized lowercase hostname (without brackets or
// trailing dot) from rawURL, or "" if rawURL cannot be parsed.
func ExtractHost(rawURL string) string {
	u, ok := parseNormalizedURL(rawURL)
	if !ok {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
}

func parseNormalizedURL(rawURL string) (*url.URL, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return nil, false
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "https://" + trimmed
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, false
	}
	return u, true
}

// IsPrivateLocalOrVPNHost reports whether host targets a loopback, RFC 1918,
// link-local, IPv6 ULA, RFC 6598 overlay VPN (100.64.0.0/10), or private /
// local / corporate-VPN DNS namespace (.local, .internal, .lan, .corp.*,
// .vpn.*, .intranet.*, .private.*, .ts.net).
func IsPrivateLocalOrVPNHost(host string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
	h = strings.Trim(h, "[]")
	if h == "" {
		return false
	}
	if ports.IsPrivateOrLocalHost(h) {
		return true
	}
	if strings.HasSuffix(h, ".ts.net") ||
		strings.HasSuffix(h, ".vpn") ||
		strings.Contains(h, ".vpn.") ||
		strings.HasPrefix(h, "vpn.") ||
		strings.HasSuffix(h, ".intranet") ||
		strings.Contains(h, ".intranet.") ||
		strings.HasPrefix(h, "intranet.") ||
		strings.HasSuffix(h, ".private") ||
		strings.Contains(h, ".private.") ||
		strings.HasPrefix(h, "private.") {
		return true
	}
	addr, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr)
}

// IsPrivateLocalOrVPNURL reports whether rawURL targets a private, local,
// RFC 1918, loopback, link-local, ULA, or corporate-VPN host.
func IsPrivateLocalOrVPNURL(rawURL string) bool {
	host := ExtractHost(rawURL)
	if host == "" {
		return false
	}
	return IsPrivateLocalOrVPNHost(host)
}

// IsPrivateLocalOrVPNPattern reports whether a routing rule's domain pattern
// targets a private, local, RFC 1918, CIDR, or corporate-VPN namespace.
func IsPrivateLocalOrVPNPattern(pattern string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" {
		return false
	}
	if ports.IsPrivateOrLocalDomainPattern(p) {
		return true
	}
	if idx := strings.Index(p, "://"); idx >= 0 {
		p = p[idx+3:]
	}
	// Check CIDR before stripping "/path" so "10.0.0.0/8" is recognized as CIDR.
	if prefix, err := netip.ParsePrefix(p); err == nil {
		return isPrivatePrefix(prefix)
	}
	if idx := strings.IndexByte(p, '/'); idx >= 0 {
		p = p[:idx]
	}
	if h, _, err := net.SplitHostPort(p); err == nil {
		p = h
	}
	p = strings.TrimPrefix(p, "*")
	p = strings.TrimPrefix(p, ".")
	if p == "" {
		return false
	}
	if p == "ts.net" || p == "vpn" || p == "intranet" || p == "private" {
		return true
	}
	if strings.HasPrefix(p, "100.") {
		parts := strings.Split(p, ".")
		if len(parts) >= 2 && parts[1] == "*" {
			return true
		}
	}
	return IsPrivateLocalOrVPNHost(p)
}

func isPrivatePrefix(prefix netip.Prefix) bool {
	addr := prefix.Addr().Unmap()
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr)
}

// MatchDomainPattern matches a rule's DomainPattern against rawURL.
// Supported patterns:
//   - exact host ("app.acme.test")
//   - wildcard subdomain ("*.corp.acme.test") and leading-dot suffix (".corp.acme.test")
//   - CIDR IP ranges ("10.0.0.0/8", "192.168.0.0/16")
//   - host glob patterns ("10.*", "vpn-*.acme.test")
//   - optional path prefixes ("app.acme.test/admin/*")
func MatchDomainPattern(pattern, rawURL string) bool {
	u, ok := parseNormalizedURL(rawURL)
	if !ok {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	return matchHostAndPath(pattern, host, u.Path)
}

func matchHostAndPath(pattern, host, reqPath string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	if p == "" || host == "" {
		return false
	}
	if idx := strings.Index(p, "://"); idx >= 0 {
		p = p[idx+3:]
	}

	// CIDR match (e.g. "10.0.0.0/8" or "fc00::/7") before splitting "/path".
	if prefix, err := netip.ParsePrefix(p); err == nil {
		addr, addrErr := netip.ParseAddr(strings.Trim(host, "[]"))
		if addrErr != nil {
			return false
		}
		return prefix.Contains(addr.Unmap())
	}

	var pathPattern string
	if idx := strings.IndexByte(p, '/'); idx >= 0 {
		pathPattern = p[idx:]
		p = p[:idx]
	}
	if h, _, err := net.SplitHostPort(p); err == nil {
		p = h
	}
	p = strings.TrimSuffix(strings.Trim(p, "[]"), ".")
	if p == "" {
		return false
	}

	var hostMatched bool
	switch {
	case strings.HasPrefix(p, "*."):
		suffix := p[1:] // ".corp.acme.test"
		hostMatched = strings.HasSuffix(host, suffix) && len(host) > len(suffix)
	case strings.HasPrefix(p, "."):
		hostMatched = strings.HasSuffix(host, p) && len(host) > len(p)
	case strings.ContainsAny(p, "*?["):
		ok, err := path.Match(p, host)
		hostMatched = err == nil && ok
	default:
		hostMatched = host == p
	}
	if !hostMatched {
		return false
	}
	if pathPattern == "" {
		return true
	}
	if strings.HasSuffix(pathPattern, "*") {
		return strings.HasPrefix(reqPath, strings.TrimSuffix(pathPattern, "*"))
	}
	return strings.HasPrefix(reqPath, pathPattern)
}

// SortRules returns a deterministic copy of rules sorted by ascending Priority
// with stable ID tie-breaking.
func SortRules(rules []ports.BrowserRoutingRule) []ports.BrowserRoutingRule {
	if len(rules) == 0 {
		return nil
	}
	cp := append([]ports.BrowserRoutingRule(nil), rules...)
	sort.SliceStable(cp, func(i, j int) bool {
		if cp[i].Priority != cp[j].Priority {
			return cp[i].Priority < cp[j].Priority
		}
		return cp[i].ID < cp[j].ID
	})
	return cp
}

func matchFirstRule(rules []ports.BrowserRoutingRule, host, reqPath string, lockFilter ruleLockFilter) (ports.BrowserRoutingRule, bool) {
	for _, rule := range rules {
		switch lockFilter {
		case lockFilterOnlyLocked:
			if !rule.Locked {
				continue
			}
		case lockFilterOnlyUnlocked:
			if rule.Locked {
				continue
			}
		case lockFilterAny:
		}
		if matchHostAndPath(rule.DomainPattern, host, reqPath) {
			return rule, true
		}
	}
	return ports.BrowserRoutingRule{}, false
}

type ruleLockFilter uint8

const (
	lockFilterAny ruleLockFilter = iota
	lockFilterOnlyLocked
	lockFilterOnlyUnlocked
)
