package teampermissions

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"strings"
)

var (
	// identifierPattern matches safe non-URL server identifiers (e.g. "linear-mcp", "acme_tools").
	identifierPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,79}$`)
	// hostPattern matches a valid DNS hostname label sequence (no wildcards, no userinfo).
	hostPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*$`)
)

// ValidateAllowlistPattern checks that a single MCP allowlist pattern is well-formed
// and safe against wildcard/prefix/userinfo spoofing.
//
// Supported forms:
//  1. URL pattern:  `https://mcp.linear.app/*`, `https://mcp.linear.app/mcp`, `https://*.acme.test/*`
//     - Must use http or https scheme.
//     - Must have a non-empty host (either exact hostname/IP or `*.domain.tld` with at least 2 labels after `*.`).
//     - Must NOT contain userinfo (`user@host`), whitespace, fragments, or bare `*` host.
//     - Wildcards in path are allowed only as a trailing `/*` or exact trailing `*` after `/`.
//  2. Domain pattern: `*.acme.test` (at least 2 labels after `*.`) or `mcp.linear.app` (exact hostname with dot).
//  3. Identifier slug: `linear-mcp` (exact lowercase identifier matching MCP server `name` or stdio command basename).
func ValidateAllowlistPattern(raw string) (string, error) {
	pat := strings.TrimSpace(raw)
	if pat == "" {
		return "", fmt.Errorf("%w: empty MCP allowlist pattern", ErrInvalidInput)
	}
	if len(pat) > 256 {
		return "", fmt.Errorf("%w: MCP allowlist pattern exceeds 256 characters", ErrInvalidInput)
	}
	if strings.ContainsAny(pat, " \t\r\n") {
		return "", fmt.Errorf("%w: MCP allowlist pattern must not contain whitespace", ErrInvalidInput)
	}
	if pat == "*" || pat == "*/*" || pat == "http://*" || pat == "https://*" || pat == "https://*/*" || pat == "http://*/*" {
		return "", fmt.Errorf("%w: bare wildcard MCP allowlist pattern is not permitted", ErrInvalidInput)
	}

	// Case 1: URL pattern with explicit scheme.
	if strings.Contains(pat, "://") {
		lower := strings.ToLower(pat)
		if !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") {
			return "", fmt.Errorf("%w: MCP allowlist URL pattern must use http:// or https://", ErrInvalidInput)
		}
		if strings.Contains(pat, "@") {
			return "", fmt.Errorf("%w: MCP allowlist URL pattern must not contain userinfo", ErrInvalidInput)
		}
		// Replace leading wildcard host `*.` temporarily so net/url can parse cleanly.
		schemeEnd := strings.Index(pat, "://")
		scheme := strings.ToLower(pat[:schemeEnd])
		rest := pat[schemeEnd+3:]
		wildcardSubdomain := false
		if strings.HasPrefix(rest, "*.") {
			wildcardSubdomain = true
			rest = "sub." + rest[2:]
		}
		parsed, err := url.Parse(scheme + "://" + rest)
		if err != nil || parsed.User != nil || parsed.Fragment != "" {
			return "", fmt.Errorf("%w: invalid MCP allowlist URL pattern %q", ErrInvalidInput, pat)
		}
		host := strings.ToLower(parsed.Hostname())
		if host == "" || strings.Contains(host, "*") {
			return "", fmt.Errorf("%w: invalid host in MCP allowlist pattern %q", ErrInvalidInput, pat)
		}
		if wildcardSubdomain {
			baseDomain := strings.TrimPrefix(host, "sub.")
			if !validWildcardDomain(baseDomain) {
				return "", fmt.Errorf("%w: wildcard domain in %q must contain at least two DNS labels", ErrInvalidInput, pat)
			}
			host = "*." + baseDomain
		} else if !validHostOrIP(host) {
			return "", fmt.Errorf("%w: invalid host %q in MCP allowlist pattern", ErrInvalidInput, host)
		}
		pathPart := parsed.EscapedPath()
		if strings.Count(pathPart, "*") > 1 || (strings.Contains(pathPart, "*") && !strings.HasSuffix(pathPart, "/*")) {
			return "", fmt.Errorf("%w: wildcard in MCP allowlist URL path must be a trailing /*", ErrInvalidInput)
		}
		hostPort := host
		if port := parsed.Port(); port != "" {
			hostPort = net.JoinHostPort(host, port)
		} else if strings.Contains(host, ":") {
			hostPort = "[" + host + "]"
		}
		return scheme + "://" + hostPort + pathPart, nil
	}

	// Case 2: Wildcard domain pattern `*.example.com`.
	if strings.HasPrefix(pat, "*.") {
		base := strings.ToLower(strings.TrimPrefix(pat, "*."))
		if !validWildcardDomain(base) {
			return "", fmt.Errorf("%w: invalid wildcard domain pattern %q", ErrInvalidInput, pat)
		}
		return "*." + base, nil
	}

	if strings.Contains(pat, "*") || strings.Contains(pat, "/") || strings.Contains(pat, ":") {
		return "", fmt.Errorf("%w: unsupported MCP allowlist pattern %q (use https://host/*, *.domain.tld, domain.tld, or server identifier)", ErrInvalidInput, pat)
	}

	// Case 3: Exact domain or exact identifier slug.
	lower := strings.ToLower(pat)
	if strings.Contains(lower, ".") {
		if !validHostOrIP(lower) {
			return "", fmt.Errorf("%w: invalid domain %q in MCP allowlist", ErrInvalidInput, pat)
		}
		return lower, nil
	}
	if !identifierPattern.MatchString(lower) {
		return "", fmt.Errorf("%w: invalid MCP allowlist identifier %q", ErrInvalidInput, pat)
	}
	return lower, nil
}

// NormalizeAllowlist validates, canonicalizes, and deduplicates an MCP allowlist.
func NormalizeAllowlist(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]struct{}, len(raw))
	for _, entry := range raw {
		if strings.TrimSpace(entry) == "" {
			continue
		}
		norm, err := ValidateAllowlistPattern(entry)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

// MatchMCPAllowlist reports whether a personal MCP server candidate (identified by
// serverName, serverURL, and optional stdio command) matches an organization's
// MCP allowlist.
//
// Rules:
//   - If allowlist is empty, ANY valid personal MCP server is allowed (provided
//     allow_personal_mcp is true).
//   - If allowlist is non-empty, the candidate MUST match at least one pattern.
//   - URL candidates are parsed strictly with net/url: userinfo (`@`) is rejected,
//     hostname matching is exact or proper subdomain (`*.domain.tld` matches
//     `a.domain.tld` and NOT `domain.tld.evil.com`), optional port must match,
//     and path prefixes enforce `/` segment boundaries.
func MatchMCPAllowlist(allowlist []string, serverName, serverURL, command string) bool {
	if len(allowlist) == 0 {
		return true
	}

	nameNorm := strings.ToLower(strings.TrimSpace(serverName))
	urlStr := strings.TrimSpace(serverURL)
	cmdNorm := strings.ToLower(strings.TrimSpace(command))

	var parsedURL *url.URL
	if urlStr != "" {
		u, err := url.Parse(urlStr)
		if err != nil || u.User != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
			// Malformed or spoofed URL with userinfo cannot match any allowlist entry.
			return false
		}
		parsedURL = u
	}

	for _, rawPat := range allowlist {
		pat, err := ValidateAllowlistPattern(rawPat)
		if err != nil {
			continue
		}
		if matchSinglePattern(pat, nameNorm, parsedURL, cmdNorm) {
			return true
		}
	}
	return false
}

func matchSinglePattern(pat, serverName string, u *url.URL, command string) bool {
	// URL pattern
	if strings.Contains(pat, "://") {
		if u == nil {
			return false
		}
		schemeEnd := strings.Index(pat, "://")
		patScheme := pat[:schemeEnd]
		if !strings.EqualFold(u.Scheme, patScheme) {
			return false
		}
		rest := pat[schemeEnd+3:]
		wildcardSub := false
		if strings.HasPrefix(rest, "*.") {
			wildcardSub = true
			rest = "sub." + rest[2:]
		}
		pu, err := url.Parse(patScheme + "://" + rest)
		if err != nil {
			return false
		}
		patHost := strings.ToLower(pu.Hostname())
		candHost := strings.ToLower(u.Hostname())
		if wildcardSub {
			baseDomain := strings.TrimPrefix(patHost, "sub.")
			if !matchesSubdomain(candHost, baseDomain) {
				return false
			}
		} else if candHost != patHost {
			return false
		}
		if patPort := pu.Port(); patPort != "" && u.Port() != patPort {
			return false
		}
		return matchURLPath(pu.EscapedPath(), u)
	}

	// Wildcard domain pattern `*.example.com`
	if strings.HasPrefix(pat, "*.") {
		if u == nil {
			return false
		}
		base := strings.TrimPrefix(pat, "*.")
		return matchesSubdomain(strings.ToLower(u.Hostname()), base)
	}

	// Exact domain pattern (contains `.`): strictly matches parsed serverURL host,
	// NEVER user-controlled serverName.
	if strings.Contains(pat, ".") {
		return u != nil && strings.EqualFold(u.Hostname(), pat)
	}

	// Identifier slug: never allowed to bypass a remote serverURL.
	if u != nil {
		return false
	}
	if command != "" {
		baseCmd := command
		if idx := strings.LastIndex(baseCmd, "/"); idx >= 0 {
			baseCmd = baseCmd[idx+1:]
		}
		return baseCmd == pat
	}
	return serverName != "" && serverName == pat
}

func matchesSubdomain(host, baseDomain string) bool {
	if host == "" || baseDomain == "" {
		return false
	}
	// Require a strict dot boundary before baseDomain (`a.acme.test` matches `*.acme.test`,
	// whereas `evilacme.test` and `acme.test.evil.com` do NOT).
	return strings.HasSuffix(host, "."+baseDomain) && len(host) > len(baseDomain)+1
}

func hasPathTraversal(rawEscapedPath string) bool {
	if strings.Contains(rawEscapedPath, "\\") {
		return true
	}
	lower := strings.ToLower(rawEscapedPath)
	// Reject percent-encoded dots, slashes, or backslashes that could decode differently upstream.
	if strings.Contains(lower, "%2e") || strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return true
	}
	for _, seg := range strings.Split(rawEscapedPath, "/") {
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

func matchURLPath(patPath string, u *url.URL) bool {
	if u == nil {
		return false
	}
	if hasPathTraversal(u.RawPath) || hasPathTraversal(u.Path) || hasPathTraversal(u.EscapedPath()) {
		return false
	}
	candPath := u.EscapedPath()
	if patPath == "" || patPath == "/" || patPath == "/*" {
		return true
	}
	if candPath == "" {
		candPath = "/"
	}
	cleaned := path.Clean(candPath)
	if strings.HasSuffix(candPath, "/") && cleaned != "/" {
		cleaned += "/"
	}
	if strings.HasSuffix(patPath, "/*") {
		prefix := strings.TrimSuffix(patPath, "/*")
		return cleaned == prefix || strings.HasPrefix(cleaned, prefix+"/")
	}
	return cleaned == patPath
}

func validWildcardDomain(base string) bool {
	if base == "" || strings.Contains(base, "*") {
		return false
	}
	if net.ParseIP(base) != nil {
		return false
	}
	labels := strings.Split(base, ".")
	if len(labels) < 2 {
		return false
	}
	return hostPattern.MatchString(base)
}

func validHostOrIP(host string) bool {
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil {
		return true
	}
	return hostPattern.MatchString(host)
}
