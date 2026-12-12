package vault

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// parsedOrigin holds a strictly validated web origin and normalized path.
type parsedOrigin struct {
	scheme        string // "http" or "https"
	host          string // lowercased hostname without brackets/port
	effectivePort string // "443" for https default, "80" for http default, or explicit 1..65535
	cleanPath     string // cleaned path starting with "/"
	hasWildcard   bool   // true only for patterns of form "*.example.com"
	wildcardBase  string // ".example.com" when hasWildcard is true
}

// ValidateSitePattern checks that pattern is a well-formed, safe credential
// origin pattern (exact scheme http/https, no userinfo, no control chars or
// backslashes, valid explicit port if given, dot-boundary wildcard only for
// non-TLD subdomains such as `https://*.acme.localtest.me/*`, and no query or
// fragment).
func ValidateSitePattern(pattern string) error {
	_, _, _, err := parseSitePattern(pattern)
	return err
}

// MatchOriginStrict reports whether targetURL strictly matches a credential
// site_pattern under exact scheme + host + effective-port binding:
//   - Only http and https schemes are permitted; scheme must match identically
//     (never allows https -> http downgrade).
//   - Userinfo (`user:pass@host`), backslashes, whitespace, control characters,
//     and opaque URLs are rejected.
//   - Effective ports must match identically (`https` defaults to 443, `http`
//     defaults to 80): `https://crm.acme.localtest.me/*` matches `:443` and
//     rejects `:8443`.
//   - Host wildcards (`*.acme.test`) match strictly on a dot boundary and never
//     match the apex (`acme.test`) or lookalike suffixes (`evilacme.test`).
//   - Path traversal (`..`, `%2e%2e`, `%2f`) cannot escape a restricted path
//     prefix.
func MatchOriginStrict(targetURL, pattern string) bool {
	pat, hasPath, patPath, err := parseSitePattern(pattern)
	if err != nil {
		return false
	}
	tgt, err := parseTargetURL(targetURL)
	if err != nil {
		return false
	}

	if tgt.scheme != pat.scheme {
		return false
	}
	if tgt.effectivePort != pat.effectivePort {
		return false
	}
	if !matchHostStrict(tgt.host, pat) {
		return false
	}
	if !hasPath || patPath == "*" || patPath == "/*" {
		return true
	}
	return matchPathStrict(tgt.cleanPath, patPath)
}

// MatchAnyOriginStrict reports whether targetURL strictly matches at least one
// pattern in patterns. Returns false when patterns is empty.
func MatchAnyOriginStrict(targetURL string, patterns []string) bool {
	for _, p := range patterns {
		if MatchOriginStrict(targetURL, p) {
			return true
		}
	}
	return false
}

// CanonicalOrigin returns the normalized `<scheme>://<host>:<effectivePort>`
// origin string for targetURL, or an error if targetURL is not a valid strict
// http/https URL.
func CanonicalOrigin(targetURL string) (string, error) {
	tgt, err := parseTargetURL(targetURL)
	if err != nil {
		return "", err
	}
	host := tgt.host
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return tgt.scheme + "://" + host + ":" + tgt.effectivePort, nil
}

// VerifyRedirect ensures a navigation or redirect from initialURL to currentURL
// NEVER injects credentials after a cross-origin redirect, port change, or
// HTTPS -> HTTP downgrade, and that both URLs strictly satisfy site_patterns.
func VerifyRedirect(initialURL, currentURL string, patterns []string) error {
	initOrigin, err := parseTargetURL(initialURL)
	if err != nil {
		return fmt.Errorf("%w: invalid initial origin", ErrOriginMismatch)
	}
	curOrigin, err := parseTargetURL(currentURL)
	if err != nil {
		return fmt.Errorf("%w: invalid current origin", ErrOriginMismatch)
	}
	// Explicit HTTP downgrade check (even before general origin equality).
	if initOrigin.scheme == "https" && curOrigin.scheme != "https" {
		return fmt.Errorf("%w: http downgrade refused", ErrOriginMismatch)
	}
	// Strict same-origin binding across redirects (exact scheme + host + effective port).
	if initOrigin.scheme != curOrigin.scheme ||
		initOrigin.host != curOrigin.host ||
		initOrigin.effectivePort != curOrigin.effectivePort {
		return fmt.Errorf("%w: cross-origin redirect refused", ErrOriginMismatch)
	}
	if len(patterns) > 0 {
		if !MatchAnyOriginStrict(initialURL, patterns) || !MatchAnyOriginStrict(currentURL, patterns) {
			return fmt.Errorf("%w: origin not permitted by site_patterns", ErrOriginMismatch)
		}
	}
	return nil
}

// VerifyOriginChain validates every hop of a redirect chain `[initial, hop1, ..., final]`.
// Every hop must strictly share the exact same effective origin `(scheme, host, port)`
// and match site_patterns so credentials are never injected after any cross-origin
// redirect or HTTP downgrade.
func VerifyOriginChain(chain []string, patterns []string) error {
	if len(chain) == 0 {
		return fmt.Errorf("%w: empty origin chain", ErrOriginMismatch)
	}
	first := chain[0]
	if len(patterns) > 0 && !MatchAnyOriginStrict(first, patterns) {
		return fmt.Errorf("%w: initial origin not permitted by site_patterns", ErrOriginMismatch)
	}
	if _, err := parseTargetURL(first); err != nil {
		return fmt.Errorf("%w: invalid initial origin", ErrOriginMismatch)
	}
	for i := 1; i < len(chain); i++ {
		if err := VerifyRedirect(first, chain[i], patterns); err != nil {
			return err
		}
	}
	return nil
}

// SanitizeOriginForAudit returns a safe `<scheme>://<host>[:<port>][<path>]`
// representation with userinfo, query parameters, and fragments stripped so
// audit rows and logs never retain tokens or passwords embedded in URLs.
func SanitizeOriginForAudit(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "[invalid-origin]"
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return "[invalid-origin]"
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	out := scheme + "://" + host
	if port != "" && port != defaultPortForScheme(scheme) {
		out += ":" + port
	}
	if u.Path != "" {
		out += path.Clean("/" + u.Path)
	}
	return out
}

func parseSitePattern(pattern string) (parsedOrigin, bool, string, error) {
	if pattern == "" || strings.TrimSpace(pattern) != pattern {
		return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern must not be empty or have surrounding whitespace", ports.ErrInvalidInput)
	}
	if containsUnsafeOriginChars(pattern) {
		return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern contains invalid characters", ports.ErrInvalidInput)
	}
	if strings.ContainsAny(pattern, "?#") {
		return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern must not include query or fragment", ports.ErrInvalidInput)
	}
	schemeSep := strings.Index(pattern, "://")
	if schemeSep <= 0 {
		return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern must include http:// or https:// scheme", ports.ErrInvalidInput)
	}
	scheme := strings.ToLower(pattern[:schemeSep])
	if scheme != "http" && scheme != "https" {
		return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern scheme must be http or https", ports.ErrInvalidInput)
	}
	rest := pattern[schemeSep+3:]
	if strings.Contains(rest, "@") {
		return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern must not contain userinfo", ports.ErrInvalidInput)
	}

	hostPort, rawPath, hasPath := strings.Cut(rest, "/")
	if hostPort == "" {
		return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern host is required", ports.ErrInvalidInput)
	}

	host, port, err := splitAndValidateHostPort(hostPort, scheme, true)
	if err != nil {
		return parsedOrigin{}, false, "", err
	}

	po := parsedOrigin{
		scheme:        scheme,
		host:          host,
		effectivePort: port,
	}
	if strings.HasPrefix(host, "*.") {
		base := host[2:]
		if base == "" || !strings.Contains(base, ".") || strings.Contains(base, "*") {
			return parsedOrigin{}, false, "", fmt.Errorf("%w: wildcard site_pattern must target a concrete domain", ports.ErrInvalidInput)
		}
		if err := validateHostnameLabels(base); err != nil {
			return parsedOrigin{}, false, "", err
		}
		po.hasWildcard = true
		po.wildcardBase = "." + base
	} else {
		if strings.Contains(host, "*") {
			return parsedOrigin{}, false, "", fmt.Errorf("%w: invalid host wildcard placement", ports.ErrInvalidInput)
		}
		if err := validateHostnameOrIP(host); err != nil {
			return parsedOrigin{}, false, "", err
		}
	}

	patPath := ""
	if hasPath {
		patPath = "/" + rawPath
		if strings.Contains(patPath, "..") {
			return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern path must not contain ..", ports.ErrInvalidInput)
		}
		if starIdx := strings.Index(patPath, "*"); starIdx >= 0 && starIdx != len(patPath)-1 {
			return parsedOrigin{}, false, "", fmt.Errorf("%w: site_pattern path wildcard allowed only as trailing *", ports.ErrInvalidInput)
		}
	}
	return po, hasPath, patPath, nil
}

func parseTargetURL(targetURL string) (parsedOrigin, error) {
	if targetURL == "" || strings.TrimSpace(targetURL) != targetURL {
		return parsedOrigin{}, fmt.Errorf("%w: target origin is empty or has whitespace", ErrOriginMismatch)
	}
	if containsUnsafeOriginChars(targetURL) {
		return parsedOrigin{}, fmt.Errorf("%w: target origin contains unsafe characters", ErrOriginMismatch)
	}
	u, err := url.Parse(targetURL)
	if err != nil || u.Opaque != "" || u.User != nil {
		return parsedOrigin{}, fmt.Errorf("%w: malformed target origin", ErrOriginMismatch)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return parsedOrigin{}, fmt.Errorf("%w: unsupported origin scheme", ErrOriginMismatch)
	}
	if u.Host == "" {
		return parsedOrigin{}, fmt.Errorf("%w: target host is required", ErrOriginMismatch)
	}
	host, port, err := splitAndValidateHostPort(u.Host, scheme, false)
	if err != nil {
		return parsedOrigin{}, fmt.Errorf("%w: %v", ErrOriginMismatch, err)
	}
	if err := validateHostnameOrIP(host); err != nil {
		return parsedOrigin{}, fmt.Errorf("%w: %v", ErrOriginMismatch, err)
	}

	// Reject encoded path-traversal tricks (%2e, %2f, %5c) in the path component.
	rawPath := u.EscapedPath()
	lowerEscaped := strings.ToLower(rawPath)
	if strings.Contains(lowerEscaped, "%2e") ||
		strings.Contains(lowerEscaped, "%2f") ||
		strings.Contains(lowerEscaped, "%5c") ||
		hasDotDotSegment(u.Path) {
		return parsedOrigin{}, fmt.Errorf("%w: path traversal segments refused", ErrOriginMismatch)
	}

	cleanPath := u.Path
	if cleanPath == "" {
		cleanPath = "/"
	} else {
		trailingSlash := strings.HasSuffix(cleanPath, "/") && cleanPath != "/"
		cleanPath = path.Clean("/" + strings.TrimPrefix(cleanPath, "/"))
		if trailingSlash && !strings.HasSuffix(cleanPath, "/") {
			cleanPath += "/"
		}
	}

	return parsedOrigin{
		scheme:        scheme,
		host:          host,
		effectivePort: port,
		cleanPath:     cleanPath,
	}, nil
}

func splitAndValidateHostPort(hostPort, scheme string, allowWildcard bool) (string, string, error) {
	lower := strings.ToLower(hostPort)
	var host, port string
	if strings.HasPrefix(lower, "[") {
		h, p, err := net.SplitHostPort(lower)
		if err != nil {
			// Bare bracketed IPv6 without port, e.g. "[::1]".
			if strings.HasSuffix(lower, "]") {
				host = lower[1 : len(lower)-1]
			} else {
				return "", "", fmt.Errorf("%w: malformed ipv6 host", ports.ErrInvalidInput)
			}
		} else {
			host = h
			port = p
		}
	} else if strings.Count(lower, ":") == 1 {
		h, p, err := net.SplitHostPort(lower)
		if err != nil {
			return "", "", fmt.Errorf("%w: malformed host:port", ports.ErrInvalidInput)
		}
		host = h
		port = p
	} else if strings.Contains(lower, ":") {
		return "", "", fmt.Errorf("%w: unbracketed ipv6 host is invalid", ports.ErrInvalidInput)
	} else {
		host = lower
	}

	if host == "" {
		return "", "", fmt.Errorf("%w: empty host", ports.ErrInvalidInput)
	}
	if !allowWildcard && strings.Contains(host, "*") {
		return "", "", fmt.Errorf("%w: wildcard not permitted in target host", ports.ErrInvalidInput)
	}

	if port == "" {
		port = defaultPortForScheme(scheme)
	} else {
		if err := validatePortString(port); err != nil {
			return "", "", err
		}
	}
	return host, port, nil
}

func defaultPortForScheme(scheme string) string {
	switch scheme {
	case "https":
		return "443"
	case "http":
		return "80"
	default:
		return ""
	}
}

func validatePortString(port string) error {
	if port == "" || len(port) > 5 {
		return fmt.Errorf("%w: invalid port", ports.ErrInvalidInput)
	}
	for i := 0; i < len(port); i++ {
		if port[i] < '0' || port[i] > '9' {
			return fmt.Errorf("%w: port must be numeric", ports.ErrInvalidInput)
		}
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("%w: port out of range", ports.ErrInvalidInput)
	}
	// Reject leading zeroes like "0443".
	if strconv.Itoa(n) != port {
		return fmt.Errorf("%w: non-canonical port", ports.ErrInvalidInput)
	}
	return nil
}

func validateHostnameOrIP(host string) error {
	if ip := net.ParseIP(host); ip != nil {
		return nil
	}
	return validateHostnameLabels(host)
}

func validateHostnameLabels(host string) error {
	if host == "" || len(host) > 253 {
		return fmt.Errorf("%w: invalid hostname length", ports.ErrInvalidInput)
	}
	// Reject leading/trailing dots (FQDN trailing-dot bypass) and empty labels.
	if strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return fmt.Errorf("%w: hostname must not start or end with dot", ports.ErrInvalidInput)
	}
	labels := strings.Split(host, ".")
	for _, lbl := range labels {
		if len(lbl) == 0 || len(lbl) > 63 {
			return fmt.Errorf("%w: invalid hostname label", ports.ErrInvalidInput)
		}
		if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
			return fmt.Errorf("%w: invalid hostname label hyphen", ports.ErrInvalidInput)
		}
		for i := 0; i < len(lbl); i++ {
			c := lbl[i]
			if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-') {
				return fmt.Errorf("%w: invalid hostname character", ports.ErrInvalidInput)
			}
		}
	}
	return nil
}

func matchHostStrict(targetHost string, pat parsedOrigin) bool {
	if pat.hasWildcard {
		if len(targetHost) <= len(pat.wildcardBase) {
			return false
		}
		if !strings.HasSuffix(targetHost, pat.wildcardBase) {
			return false
		}
		sub := targetHost[:len(targetHost)-len(pat.wildcardBase)]
		return sub != "" && !strings.HasSuffix(sub, ".") && !strings.HasPrefix(sub, ".")
	}
	return targetHost == pat.host
}

func matchPathStrict(targetPath, patternPath string) bool {
	if strings.HasSuffix(patternPath, "*") {
		prefix := strings.TrimSuffix(patternPath, "*")
		return strings.HasPrefix(targetPath, prefix)
	}
	return targetPath == patternPath
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func containsUnsafeOriginChars(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c == 0x7f || c == '\\' {
			return true
		}
	}
	return false
}
