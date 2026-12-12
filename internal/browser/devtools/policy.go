// Package devtools implements HUGO's opt-in local Chrome DevTools MCP adapter
// (`chrome-devtools-mcp`) for paired local `hugod` hosts (CR-007, D-045, D-047).
//
// Security invariants enforced unconditionally (fail-closed):
//   - Disabled by default: requires device opt-in (`BROWSER_CHROME_DEVTOOLS_ENABLED=true`),
//     org backend enablement, and request-level `LocalOptInEnabled=true`.
//   - Loopback-only CDP transport: accepts only loopback (`127.0.0.1`, `::1`, or
//     `localhost` resolving exclusively to loopback) or `--remote-debugging-pipe`;
//     refuses `0.0.0.0`, `[::]`, and all non-loopback endpoints with
//     `ports.ErrNonLoopbackDevToolsRefused`.
//   - Explicit per-origin and per-tab allowlist: empty allowlists fail closed;
//     unconsented tabs are never listed and their titles/URLs never appear in
//     errors, audit events, or logs (`ports.ErrTabConsentRequired`).
//   - Non-overridable sensitive-site blocklist: restricted schemes (`chrome://`,
//     `chrome-extension://`, `file://`, `about:`, `javascript:`, `data:`, etc.),
//     password managers, banking portals, health portals, and cloud metadata IPs
//     are always refused with `ports.ErrSiteBlocked` even if listed in allowlists.
//   - Mandatory untrusted page-text taint tagging (`internal/policy/taint`),
//     visible active-control banner signal, and instant `RevokeAllTabs()`.
package devtools

import (
	"context"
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

const (
	// EnvChromeDevToolsEnabled is the per-device local opt-in environment switch
	// on paired hugod hosts (docs/spec/CONFIG-KEYS.md, D-047). Disabled by default.
	EnvChromeDevToolsEnabled = "BROWSER_CHROME_DEVTOOLS_ENABLED"

	// DefaultBannerActiveMessage is the visible text label surfaced while a bot
	// holds active Chrome DevTools CDP control over a consented tab.
	DefaultBannerActiveMessage = "HUGO bot is controlling this tab via Chrome DevTools — Revoke anytime"

	// DefaultBannerRevokedMessage is the visible text label emitted when control ends.
	DefaultBannerRevokedMessage = "Chrome DevTools tab control inactive"
)

// AuditAction classifies security-relevant DevTools adapter lifecycle events.
type AuditAction string

const (
	AuditActionAttach  AuditAction = "attach"
	AuditActionRefusal AuditAction = "refusal"
	AuditActionRevoke  AuditAction = "revoke"
	AuditActionTaint   AuditAction = "taint"
	AuditActionClose   AuditAction = "close"
)

// AuditEvent is a non-secret structured audit record emitted for attach,
// refusal, taint, and revoke operations. Unconsented or blocked tab URLs and
// titles are NEVER populated in this struct.
type AuditEvent struct {
	Action      AuditAction              `json:"action"`
	Reason      string                   `json:"reason,omitempty"`
	BackendKind ports.BrowserBackendKind `json:"backend_kind"`
	AccountID   string                   `json:"account_id,omitempty"`
	BotID       string                   `json:"bot_id,omitempty"`
	RunID       string                   `json:"run_id,omitempty"`
	SessionID   string                   `json:"session_id,omitempty"`
	// TabID and Origin are set ONLY when the target tab/origin is explicitly consented.
	TabID     string    `json:"tab_id,omitempty"`
	Origin    string    `json:"origin,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// ControlBannerState reports the live active-control banner state surfaced to
// the user on paired local hugod / S34 UI so control is always visible and revocable.
type ControlBannerState struct {
	Active       bool                     `json:"active"`
	BackendKind  ports.BrowserBackendKind `json:"backend_kind"`
	AccountID    string                   `json:"account_id,omitempty"`
	BotID        string                   `json:"bot_id,omitempty"`
	RunID        string                   `json:"run_id,omitempty"`
	SessionID    string                   `json:"session_id,omitempty"`
	ActiveTabID  string                   `json:"active_tab_id,omitempty"`
	ActiveOrigin string                   `json:"active_origin,omitempty"`
	Message      string                   `json:"message"`
	UpdatedAt    time.Time                `json:"updated_at"`
}

// parsedEndpoint is a validated loopback HTTP/WS CDP endpoint or pipe transport.
type parsedEndpoint struct {
	isPipe      bool
	baseHTTPURL string
	directWSURL string
}

// ValidateLoopbackEndpoint validates that raw is strictly a loopback CDP
// endpoint (`127.0.0.1`, `::1`, or `localhost`) or `--remote-debugging-pipe`.
// Non-loopback hosts, `0.0.0.0`, `[::]`, embedded credentials, and unsupported
// schemes fail closed with ports.ErrNonLoopbackDevToolsRefused.
func ValidateLoopbackEndpoint(raw string) error {
	_, err := parseLoopbackEndpoint(raw)
	return err
}

func parseLoopbackEndpoint(raw string) (parsedEndpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || containsControlChars(trimmed) {
		return parsedEndpoint{}, fmt.Errorf("%w: empty or malformed endpoint", ports.ErrNonLoopbackDevToolsRefused)
	}
	if trimmed == "pipe" || trimmed == "--remote-debugging-pipe" {
		return parsedEndpoint{isPipe: true}, nil
	}

	candidate := trimmed
	if !strings.Contains(candidate, "://") {
		candidate = "http://" + candidate
	}
	u, err := url.Parse(candidate)
	if err != nil {
		return parsedEndpoint{}, fmt.Errorf("%w: invalid endpoint URL", ports.ErrNonLoopbackDevToolsRefused)
	}
	if u.User != nil {
		return parsedEndpoint{}, fmt.Errorf("%w: credentials in CDP endpoint are forbidden", ports.ErrNonLoopbackDevToolsRefused)
	}

	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "http", "https", "ws", "wss":
	default:
		return parsedEndpoint{}, fmt.Errorf("%w: unsupported CDP scheme", ports.ErrNonLoopbackDevToolsRefused)
	}

	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return parsedEndpoint{}, fmt.Errorf("%w: missing endpoint host", ports.ErrNonLoopbackDevToolsRefused)
	}
	if !isLoopbackHostLiteral(host) {
		return parsedEndpoint{}, fmt.Errorf("%w: endpoint host must be loopback", ports.ErrNonLoopbackDevToolsRefused)
	}

	// Preserve clean base URL without query/fragment/trailing slash for HTTP /json/* calls.
	cleanPath := strings.TrimRight(u.EscapedPath(), "/")
	u.RawQuery = ""
	u.Fragment = ""

	if scheme == "ws" || scheme == "wss" {
		httpScheme := "http"
		if scheme == "wss" {
			httpScheme = "https"
		}
		httpURL := &url.URL{
			Scheme: httpScheme,
			Host:   u.Host,
		}
		return parsedEndpoint{
			baseHTTPURL: strings.TrimRight(httpURL.String(), "/"),
			directWSURL: u.String(),
		}, nil
	}

	u.Path = cleanPath
	u.RawPath = ""
	return parsedEndpoint{
		baseHTTPURL: strings.TrimRight(u.String(), "/"),
	}, nil
}

func isLoopbackHostLiteral(host string) bool {
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	unmapped := addr.Unmap()
	return unmapped.IsLoopback()
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// newLoopbackHTTPClient constructs an *http.Client that:
//   - Never uses ambient HTTP(S)_PROXY environment variables;
//   - Refuses all HTTP redirects (preventing redirect-to-remote/metadata escapes);
//   - Enforces at DialContext time that EVERY resolved IP is strictly loopback
//     (`127.0.0.0/8` or `::1`), dialing the verified IP literal directly to prevent
//     DNS-rebinding TOCTOU attacks.
func newLoopbackHTTPClient(timeout time.Duration) *http.Client {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	dialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}
	transport := &http.Transport{
		Proxy:               nil,
		DialContext:         loopbackDialContext(dialer),
		ForceAttemptHTTP2:   false,
		MaxIdleConns:        8,
		IdleConnTimeout:     30 * time.Second,
		TLSHandshakeTimeout: 5 * time.Second,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return fmt.Errorf("%w: redirects are refused on loopback CDP transport", ports.ErrNonLoopbackDevToolsRefused)
		},
	}
}

func loopbackDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("%w: invalid dial address", ports.ErrNonLoopbackDevToolsRefused)
		}
		cleanHost := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(host), "[]"), "."))
		if cleanHost == "" {
			return nil, fmt.Errorf("%w: empty dial host", ports.ErrNonLoopbackDevToolsRefused)
		}

		// Fast path: literal IP address.
		if ip, parseErr := netip.ParseAddr(cleanHost); parseErr == nil {
			unmapped := ip.Unmap()
			if !unmapped.IsLoopback() {
				return nil, fmt.Errorf("%w: refusing non-loopback IP", ports.ErrNonLoopbackDevToolsRefused)
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(unmapped.String(), port))
		}

		// Hostname path: only "localhost" is ever accepted, and every resolved IP MUST be loopback.
		if cleanHost != "localhost" {
			return nil, fmt.Errorf("%w: refusing non-loopback hostname", ports.ErrNonLoopbackDevToolsRefused)
		}
		ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", cleanHost)
		if err != nil || len(ips) == 0 {
			return nil, fmt.Errorf("%w: loopback host resolution failed", ports.ErrNonLoopbackDevToolsRefused)
		}
		verified := make([]netip.Addr, 0, len(ips))
		for _, ip := range ips {
			u := ip.Unmap()
			if !u.IsLoopback() {
				return nil, fmt.Errorf("%w: hostname resolved to non-loopback address", ports.ErrNonLoopbackDevToolsRefused)
			}
			verified = append(verified, u)
		}
		var lastErr error
		for _, ip := range verified {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

var (
	blockedSchemes = []string{
		"chrome://",
		"chrome-extension://",
		"chrome-untrusted://",
		"devtools://",
		"edge://",
		"about:",
		"file://",
		"javascript:",
		"data:",
		"blob:",
		"filesystem:",
		"ftp://",
	}

	blockedMetadataHosts = []string{
		"metadata.google.internal",
		"metadata.goog",
		"metadata",
		"metadata.azure.internal",
		"metadata.packet.net",
		"instance-data",
		"instance-data.ec2.internal",
	}

	blockedSensitiveSuffixes = []string{
		// Password managers.
		"1password.com",
		"1password.eu",
		"1password.ca",
		"bitwarden.com",
		"bitwarden.eu",
		"lastpass.com",
		"dashlane.com",
		"keepersecurity.com",
		"keepersecurity.eu",
		"nordpass.com",
		"pass.proton.me",
		"roboform.com",
		"enpass.io",
		// Banking & consumer financial institutions.
		"chase.com",
		"bankofamerica.com",
		"wellsfargo.com",
		"citibank.com",
		"citi.com",
		"capitalone.com",
		"usbank.com",
		"pnc.com",
		"truist.com",
		"tdbank.com",
		"hsbc.com",
		"barclays.com",
		"barclays.co.uk",
		"schwab.com",
		"fidelity.com",
		"vanguard.com",
		"americanexpress.com",
		"discover.com",
		"ally.com",
		// Health portals.
		"mychart.com",
		"mychart.org",
	}

	awsIPv6IMDS      = netip.MustParseAddr("fd00:ec2::254")
	alibabaIMDS      = netip.MustParseAddr("100.100.100.200")
	linkLocalV4Range = netip.MustParsePrefix("169.254.0.0/16")
)

// IsBlockedURL enforces the non-overridable sensitive-site and scheme blocklist (D-047):
//   - Restricted browser/file/script schemes (`chrome://`, `chrome-extension://`, `file://`, `about:`, etc.)
//   - Cloud metadata IPs and hostnames (`169.254.169.254`, `169.254.0.0/16`, `fd00:ec2::254`, `100.100.100.200`, `metadata.google.internal`, etc.)
//   - Password managers, banking portals, and health portals
//   - Optional additive org/operator-configured domains (`extraBlockedDomains`)
//
// Allowlists can NEVER override a blocked URL.
func IsBlockedURL(rawURL string, extraBlockedDomains ...string) bool {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return false
	}
	if ports.IsSensitiveBrowserURL(trimmed) {
		return true
	}

	for strings.HasPrefix(strings.ToLower(trimmed), "view-source:") {
		trimmed = strings.TrimSpace(trimmed[len("view-source:"):])
	}
	if trimmed == "" {
		return false
	}

	lower := strings.ToLower(trimmed)
	for _, prefix := range blockedSchemes {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}

	parseTarget := trimmed
	if !strings.Contains(parseTarget, "://") {
		parseTarget = "https://" + parseTarget
	}
	u, err := url.Parse(parseTarget)
	if err != nil {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(u.Hostname()), "[]"), "."))
	if host == "" {
		return false
	}

	if isCloudMetadataHostOrIP(host) {
		return true
	}

	if isSensitiveCategoryHost(host) {
		return true
	}

	for _, suffix := range blockedSensitiveSuffixes {
		if matchesDomainSuffix(host, suffix) {
			return true
		}
	}
	for _, extra := range extraBlockedDomains {
		clean := strings.ToLower(strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(extra), "."), "*."))
		if clean != "" && matchesDomainSuffix(host, clean) {
			return true
		}
	}
	return false
}

func isCloudMetadataHostOrIP(host string) bool {
	for _, meta := range blockedMetadataHosts {
		if matchesDomainSuffix(host, meta) {
			return true
		}
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return isBlockedMetadataIP(addr)
	}
	if addr, ok := parseObfuscatedIPv4(host); ok {
		return isBlockedMetadataIP(addr)
	}
	return false
}

func isBlockedMetadataIP(addr netip.Addr) bool {
	u := addr.Unmap()
	if u.IsLinkLocalUnicast() || u.IsLinkLocalMulticast() || u.IsUnspecified() {
		return true
	}
	if linkLocalV4Range.Contains(u) {
		return true
	}
	return u == awsIPv6IMDS || u == alibabaIMDS
}

// parseObfuscatedIPv4 catches single-integer (decimal/hex/octal) IPv4 literals
// such as 2852039166 or 0xa9fea9fe (169.254.169.254) that browsers accept.
func parseObfuscatedIPv4(host string) (netip.Addr, bool) {
	if host == "" || strings.Contains(host, ":") {
		return netip.Addr{}, false
	}
	if !strings.Contains(host, ".") {
		val, err := strconv.ParseUint(host, 0, 32)
		if err != nil {
			return netip.Addr{}, false
		}
		b := [4]byte{byte(val >> 24), byte(val >> 16), byte(val >> 8), byte(val)}
		return netip.AddrFrom4(b), true
	}
	parts := strings.Split(host, ".")
	if len(parts) != 4 {
		return netip.Addr{}, false
	}
	var b [4]byte
	for i, part := range parts {
		if part == "" {
			return netip.Addr{}, false
		}
		v, err := strconv.ParseUint(part, 0, 8)
		if err != nil {
			return netip.Addr{}, false
		}
		b[i] = byte(v)
	}
	return netip.AddrFrom4(b), true
}

func isSensitiveCategoryHost(host string) bool {
	if host == "bank" || host == "banking" ||
		strings.HasPrefix(host, "bank.") ||
		strings.Contains(host, ".bank.") ||
		strings.HasSuffix(host, ".bank") ||
		strings.HasPrefix(host, "banking.") ||
		strings.Contains(host, ".banking.") ||
		strings.HasSuffix(host, ".banking") ||
		strings.HasPrefix(host, "mychart.") ||
		strings.Contains(host, ".mychart.") ||
		strings.HasPrefix(host, "patientportal.") ||
		strings.Contains(host, ".patientportal.") ||
		strings.HasPrefix(host, "healthportal.") ||
		strings.Contains(host, ".healthportal.") {
		return true
	}
	return false
}

func matchesDomainSuffix(host, suffix string) bool {
	return host == suffix || strings.HasSuffix(host, "."+suffix)
}

// NormalizeOrigin extracts a canonical `scheme://host[:port]` origin from rawURL
// for http/https URLs, lowercasing scheme/host and omitting default ports.
// Returns "" for invalid or non-http(s) URLs.
func NormalizeOrigin(rawURL string) string {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || trimmed == "*" || containsControlChars(trimmed) {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(u.Hostname()), "[]"), "."))
	if host == "" || strings.Contains(host, "*") {
		return ""
	}
	port := strings.TrimSpace(u.Port())
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		return scheme + "://" + net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return scheme + "://[" + host + "]"
	}
	return scheme + "://" + host
}

// OriginAllowed reports whether rawURL's normalized origin is explicitly listed
// in allowlist. Empty allowlists and wildcard entries fail closed (return false).
func OriginAllowed(rawURL string, allowlist []string) bool {
	if len(allowlist) == 0 {
		return false
	}
	target := NormalizeOrigin(rawURL)
	if target == "" {
		return false
	}
	for _, entry := range allowlist {
		norm := NormalizeOrigin(entry)
		if norm != "" && norm == target {
			return true
		}
	}
	return false
}

// TabAllowed reports whether tabID is explicitly listed in allowlist.
// Empty allowlists and wildcard entries (`*`) fail closed (return false).
func TabAllowed(tabID string, allowlist []string) bool {
	id := strings.TrimSpace(tabID)
	if id == "" || id == "*" || len(allowlist) == 0 {
		return false
	}
	for _, entry := range allowlist {
		clean := strings.TrimSpace(entry)
		if clean == "" || clean == "*" {
			continue
		}
		if clean == id {
			return true
		}
	}
	return false
}

// parseEnvOptIn parses a boolean opt-in env value strictly ("true" or "1").
// Any unset, empty, or unrecognized value fails closed (false).
func parseEnvOptIn(val string) bool {
	switch strings.ToLower(strings.TrimSpace(val)) {
	case "true", "1":
		return true
	default:
		return false
	}
}
