// Package web provides SSRF-safe outbound `web_search` and `fetch_page` tools
// for HUGO bots (`CR-024`). Every response is marked untrusted ("web") so
// contextasm wraps it in an untrusted fence and taints the active run (F2).
package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"google.golang.org/genai"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	ToolWebSearch = "web_search"
	ToolFetchPage = "fetch_page"

	defaultTimeout      = 15 * time.Second
	defaultMaxBodyBytes = 256 * 1024
	defaultMaxTextBytes = 12 * 1024
	defaultMaxResults   = 5
	maxAllowedResults   = 10
	maxRedirects        = 5
	defaultSearchURL    = "https://html.duckduckgo.com/html/"
	defaultVertexModel  = "gemini-3-flash-preview"
	userAgent           = "HuGoBot/1.0 (+https://hugoai.smldev.net)"
)

var (
	// ErrBlockedURL indicates the requested URL failed SSRF or scheme policy validation.
	ErrBlockedURL = errors.New("web: url blocked by SSRF policy")

	webSearchSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {"type": "string", "description": "Search query to look up on the public web."},
			"max_results": {"type": "integer", "minimum": 1, "maximum": 10, "description": "Maximum search results to return (default 5)."}
		},
		"required": ["query"]
	}`)

	fetchPageSchema = json.RawMessage(`{
		"type": "object",
		"properties": {
			"url": {"type": "string", "description": "Public HTTPS URL to fetch and extract readable text from."},
			"max_bytes": {"type": "integer", "minimum": 256, "maximum": 32768, "description": "Optional maximum extracted text bytes to return (default 12288)."}
		},
		"required": ["url"]
	}`)

	reStripBlocks = regexp.MustCompile(`(?is)<(script|style|noscript|svg)[^>]*>.*?</(script|style|noscript|svg)>`)
	reTitleTag    = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	reHTMLTags    = regexp.MustCompile(`(?s)<[^>]+>`)
	reWhitespace  = regexp.MustCompile(`\s+`)
	reDDGLink     = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	reDDGSnippet  = regexp.MustCompile(`(?is)<(?:a|div)[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</(?:a|div)>`)

	blockedHostnames = map[string]struct{}{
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

	blockedHostSuffixes = []string{
		".localhost",
		".local",
		".localdomain",
		".internal",
		".lan",
		".home.arpa",
	}

	disallowedIPPrefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),   // CGNAT & Alibaba Cloud metadata
		netip.MustParsePrefix("127.0.0.0/8"),     // Loopback
		netip.MustParsePrefix("169.254.0.0/16"),  // Link-local & AWS/GCP/Azure IMDS
		netip.MustParsePrefix("172.16.0.0/12"),   // RFC 1918
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
		netip.MustParsePrefix("192.0.2.0/24"),    // TEST-NET-1
		netip.MustParsePrefix("192.168.0.0/16"),  // RFC 1918
		netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking
		netip.MustParsePrefix("198.51.100.0/24"), // TEST-NET-2
		netip.MustParsePrefix("203.0.113.0/24"),  // TEST-NET-3
		netip.MustParsePrefix("224.0.0.0/4"),     // Multicast
		netip.MustParsePrefix("240.0.0.0/4"),     // Reserved & broadcast
		netip.MustParsePrefix("::/96"),           // IPv4-compatible IPv6 (includes ::/128 and ::1/128)
		netip.MustParsePrefix("64:ff9b::/96"),    // NAT64 well-known prefix
		netip.MustParsePrefix("64:ff9b:1::/48"),  // NAT64 local-use
		netip.MustParsePrefix("100::/64"),        // Discard-only
		netip.MustParsePrefix("2001:db8::/32"),   // Documentation IPv6
		netip.MustParsePrefix("2002::/16"),       // 6to4 IPv4-embedding prefix
		netip.MustParsePrefix("fc00::/7"),        // IPv6 ULA (includes AWS IPv6 IMDS fd00:ec2::254)
		netip.MustParsePrefix("fe80::/10"),       // IPv6 link-local
		netip.MustParsePrefix("ff00::/8"),        // IPv6 multicast
	}
)

// NetIPResolver abstracts DNS resolution for dial-time SSRF validation and testing.
type NetIPResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Config configures the outbound web_search and fetch_page tools.
type Config struct {
	HTTPClient            *http.Client
	Resolver              NetIPResolver
	Timeout               time.Duration
	MaxBodyBytes          int64
	MaxTextBytes          int
	SearchEndpoint        string
	EnableVertexGrounding bool
	VertexProjectID       string
	VertexLocation        string
	VertexModel           string
	// AllowPrivateForTest disables HTTPS-only and private-IP SSRF checks for local unit tests only.
	AllowPrivateForTest bool
}

// SearchResult represents one public web search hit.
type SearchResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet,omitempty"`
}

// Toolbox exposes SSRF-safe `web_search` and `fetch_page` tools.
type Toolbox struct {
	client                *http.Client
	maxBodyBytes          int64
	maxTextBytes          int
	searchEndpoint        string
	enableVertexGrounding bool
	vertexProjectID       string
	vertexLocation        string
	vertexModel           string
	allowPrivateForTest   bool
}

// NewToolbox constructs a Toolbox with SSRF-protected HTTP dialing and optional
// Vertex AI Google Search grounding.
func NewToolbox(cfg Config) *Toolbox {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	maxBody := cfg.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = defaultMaxBodyBytes
	}
	maxText := cfg.MaxTextBytes
	if maxText <= 0 {
		maxText = defaultMaxTextBytes
	}
	searchEndpoint := strings.TrimSpace(cfg.SearchEndpoint)
	if searchEndpoint == "" {
		searchEndpoint = defaultSearchURL
	}
	vProject := strings.TrimSpace(cfg.VertexProjectID)
	if vProject == "" {
		vProject = strings.TrimSpace(os.Getenv("VERTEX_PROJECT_ID"))
		if vProject == "" {
			vProject = strings.TrimSpace(os.Getenv("GOOGLE_CLOUD_PROJECT"))
		}
	}
	vLocation := strings.TrimSpace(cfg.VertexLocation)
	if vLocation == "" {
		vLocation = strings.TrimSpace(os.Getenv("VERTEX_REGION"))
		if vLocation == "" {
			vLocation = "global"
		}
	}
	vModel := strings.TrimSpace(cfg.VertexModel)
	if vModel == "" {
		vModel = defaultVertexModel
	}

	client := cfg.HTTPClient
	if client == nil {
		client = newSafeHTTPClient(timeout, cfg.AllowPrivateForTest, cfg.Resolver)
	}

	return &Toolbox{
		client:                client,
		maxBodyBytes:          maxBody,
		maxTextBytes:          maxText,
		searchEndpoint:        searchEndpoint,
		enableVertexGrounding: cfg.EnableVertexGrounding && vProject != "",
		vertexProjectID:       vProject,
		vertexLocation:        vLocation,
		vertexModel:           vModel,
		allowPrivateForTest:   cfg.AllowPrivateForTest,
	}
}

// Register registers `web_search` and `fetch_page` onto reg with untrusted("web") provenance.
func (tb *Toolbox) Register(reg *loop.ToolRegistry) error {
	if reg == nil || tb == nil {
		return fmt.Errorf("%w: tool registry and web toolbox are required", ports.ErrInvalidInput)
	}

	if err := reg.Register(ToolWebSearch, tb.handleWebSearch, &ports.ToolAnnotations{
		ReadOnlyHint: true,
	},
		loop.WithDescription("Search the public web via HTTPS (or Vertex Google Search grounding when enabled) and return titles, URLs, and snippets."),
		loop.WithInputSchema(webSearchSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithUntrusted("web"),
	); err != nil {
		return err
	}

	// fetch_page is read-only for untainted user-initiated fetches (matching
	// catalog/integrations/web.yaml), while policy/engine, policy/taint, and
	// handleFetchPage enforce taint escalation to PolicyOutcomeAsk whenever a
	// run is tainted so untrusted content cannot exfiltrate state via URL params.
	return reg.Register(ToolFetchPage, tb.handleFetchPage, &ports.ToolAnnotations{
		ReadOnlyHint: true,
	},
		loop.WithDescription("Fetch a public HTTPS web page (SSRF-protected) and return extracted plain text."),
		loop.WithInputSchema(fetchPageSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithUntrusted("web"),
	)
}

func (tb *Toolbox) handleWebSearch(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	var args struct {
		Query      string `json:"query"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{Content: fmt.Sprintf(`{"error":"invalid_arguments","message":%q}`, err.Error()), IsError: true}, nil
	}
	query := strings.TrimSpace(args.Query)
	if query == "" {
		return loop.ToolResult{Content: `{"error":"invalid_arguments","message":"query is required"}`, IsError: true}, nil
	}
	maxRes := args.MaxResults
	if maxRes <= 0 {
		maxRes = defaultMaxResults
	}
	if maxRes > maxAllowedResults {
		maxRes = maxAllowedResults
	}

	if tb.enableVertexGrounding {
		if answer, hits, err := tb.searchViaVertexGrounding(ctx, query, maxRes); err == nil && (answer != "" || len(hits) > 0) {
			raw, _ := json.Marshal(map[string]any{
				"query":   query,
				"source":  "vertex_grounding",
				"summary": answer,
				"results": hits,
			})
			return loop.ToolResult{
				Content:   string(raw),
				Untrusted: true,
				Source:    "web",
				Summary:   fmt.Sprintf("web_search: %d grounded results", len(hits)),
			}, nil
		}
	}

	hits, err := tb.searchViaHTTPS(ctx, query, maxRes)
	if err != nil {
		return loop.ToolResult{
			Content:   fmt.Sprintf(`{"error":"search_failed","message":%q}`, err.Error()),
			IsError:   true,
			Untrusted: true,
			Source:    "web",
		}, nil
	}

	raw, _ := json.Marshal(map[string]any{
		"query":   query,
		"source":  "https",
		"results": hits,
	})
	return loop.ToolResult{
		Content:   string(raw),
		Untrusted: true,
		Source:    "web",
		Summary:   fmt.Sprintf("web_search: %d results", len(hits)),
	}, nil
}

func (tb *Toolbox) handleFetchPage(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
	// Defense-in-depth against tainted exfiltration via arbitrary outbound URLs (F2/H1):
	// if the active run is tainted, fetch_page requires explicit human approval
	// (loop.Runner passes tc.Decision.Outcome == PolicyOutcomeAsk after human confirmation).
	if tc.Tainted && tc.Decision.Outcome != ports.PolicyOutcomeAsk {
		return loop.ToolResult{
			Content:   `{"error":"approval_required","message":"tainted run requires explicit human approval before outbound fetch_page"}`,
			IsError:   true,
			Untrusted: true,
			Source:    "web",
		}, nil
	}

	var args struct {
		URL      string `json:"url"`
		MaxBytes int    `json:"max_bytes"`
	}
	if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
		return loop.ToolResult{Content: fmt.Sprintf(`{"error":"invalid_arguments","message":%q}`, err.Error()), IsError: true}, nil
	}
	parsed, err := ValidatePublicURL(args.URL, tb.allowPrivateForTest)
	if err != nil {
		return loop.ToolResult{
			Content:   fmt.Sprintf(`{"error":"blocked_url","message":%q}`, err.Error()),
			IsError:   true,
			Untrusted: true,
			Source:    "web",
		}, nil
	}

	maxText := tb.maxTextBytes
	if args.MaxBytes > 0 {
		clamped := args.MaxBytes
		if clamped < 256 {
			clamped = 256
		}
		if clamped < maxText {
			maxText = clamped
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return loop.ToolResult{Content: fmt.Sprintf(`{"error":"invalid_url","message":%q}`, err.Error()), IsError: true}, nil
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain,application/json;q=0.9,*/*;q=0.5")

	resp, err := tb.client.Do(req)
	if err != nil {
		return loop.ToolResult{
			Content:   fmt.Sprintf(`{"error":"fetch_failed","message":%q}`, err.Error()),
			IsError:   true,
			Untrusted: true,
			Source:    "web",
		}, nil
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, tb.maxBodyBytes))
	if err != nil {
		return loop.ToolResult{
			Content:   fmt.Sprintf(`{"error":"read_failed","message":%q}`, err.Error()),
			IsError:   true,
			Untrusted: true,
			Source:    "web",
		}, nil
	}

	contentType := resp.Header.Get("Content-Type")
	title, text := extractReadableText(string(body), contentType)
	truncated := false
	if len(text) > maxText {
		text = truncateUTF8Bytes(text, maxText)
		truncated = true
	}

	finalURL := parsed.String()
	if resp.Request != nil && resp.Request.URL != nil {
		finalURL = resp.Request.URL.String()
	}

	raw, _ := json.Marshal(map[string]any{
		"url":          parsed.String(),
		"final_url":    finalURL,
		"status":       resp.StatusCode,
		"content_type": contentType,
		"title":        title,
		"text":         text,
		"truncated":    truncated,
	})
	return loop.ToolResult{
		Content:   string(raw),
		IsError:   resp.StatusCode >= 400,
		Untrusted: true,
		Source:    "web",
		Summary:   fmt.Sprintf("fetched %s (%d, %d bytes)", parsed.Hostname(), resp.StatusCode, len(text)),
	}, nil
}

func (tb *Toolbox) searchViaHTTPS(ctx context.Context, query string, maxResults int) ([]SearchResult, error) {
	u, err := ValidatePublicURL(tb.searchEndpoint, tb.allowPrivateForTest)
	if err != nil {
		return nil, err
	}
	q := u.Query()
	q.Set("q", query)
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/json;q=0.9")

	resp, err := tb.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	body, err := io.ReadAll(io.LimitReader(resp.Body, tb.maxBodyBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("search endpoint returned status %d", resp.StatusCode)
	}

	return parseSearchHTML(string(body), maxResults), nil
}

func (tb *Toolbox) searchViaVertexGrounding(ctx context.Context, query string, maxResults int) (string, []SearchResult, error) {
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		Backend:  genai.BackendVertexAI,
		Project:  tb.vertexProjectID,
		Location: tb.vertexLocation,
		HTTPOptions: genai.HTTPOptions{
			APIVersion: "v1",
		},
	})
	if err != nil {
		return "", nil, err
	}
	resp, err := client.Models.GenerateContent(ctx, tb.vertexModel, genai.Text(query), &genai.GenerateContentConfig{
		Tools: []*genai.Tool{{GoogleSearch: &genai.GoogleSearch{}}},
	})
	if err != nil {
		return "", nil, err
	}
	answer := strings.TrimSpace(resp.Text())
	var hits []SearchResult
	if len(resp.Candidates) > 0 && resp.Candidates[0] != nil && resp.Candidates[0].GroundingMetadata != nil {
		for _, ch := range resp.Candidates[0].GroundingMetadata.GroundingChunks {
			if ch == nil || ch.Web == nil || strings.TrimSpace(ch.Web.URI) == "" {
				continue
			}
			hits = append(hits, SearchResult{
				Title: strings.TrimSpace(ch.Web.Title),
				URL:   strings.TrimSpace(ch.Web.URI),
			})
			if len(hits) >= maxResults {
				break
			}
		}
	}
	return answer, hits, nil
}

// ValidatePublicURL enforces public HTTPS-only URL policy and rejects loopback,
// private, link-local, metadata, and internal hostnames before any socket dial.
func ValidatePublicURL(rawURL string, allowPrivateForTest bool) (*url.URL, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return nil, fmt.Errorf("%w: url is required", ErrBlockedURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("%w: invalid url: %v", ErrBlockedURL, err)
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if !allowPrivateForTest && scheme != "https" {
		return nil, fmt.Errorf("%w: only https URLs are allowed", ErrBlockedURL)
	}
	if allowPrivateForTest && scheme != "https" && scheme != "http" {
		return nil, fmt.Errorf("%w: unsupported scheme %q", ErrBlockedURL, scheme)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%w: embedded credentials are not allowed", ErrBlockedURL)
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" {
		return nil, fmt.Errorf("%w: missing hostname", ErrBlockedURL)
	}
	if allowPrivateForTest {
		return u, nil
	}
	if isBlockedHostname(host) {
		return nil, fmt.Errorf("%w: internal hostname %q is not permitted", ErrBlockedURL, host)
	}
	if addr, ok := parseAnyIP(host); ok {
		if isDisallowedAddr(addr) {
			return nil, fmt.Errorf("%w: non-public IP address %q is not permitted", ErrBlockedURL, host)
		}
	}
	return u, nil
}

func isBlockedHostname(host string) bool {
	if _, ok := blockedHostnames[host]; ok {
		return true
	}
	for _, sfx := range blockedHostSuffixes {
		if strings.HasSuffix(host, sfx) {
			return true
		}
	}
	return false
}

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
	return parseLegacyIPv4(trimmed)
}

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

func isDisallowedAddr(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return true
	}
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		addr.IsInterfaceLocalMulticast() {
		return true
	}
	for _, pfx := range disallowedIPPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func newSafeHTTPClient(timeout time.Duration, allowPrivateForTest bool, resolver NetIPResolver) *http.Client {
	if resolver == nil {
		resolver = net.DefaultResolver
	}
	baseDialer := &net.Dialer{
		Timeout:   timeout,
		KeepAlive: 30 * time.Second,
	}
	tr := &http.Transport{
		Proxy: nil, // Never follow ambient proxy settings that could bypass SSRF IP checks.
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, fmt.Errorf("%w: invalid dial address", ErrBlockedURL)
			}
			if allowPrivateForTest {
				return baseDialer.DialContext(ctx, network, address)
			}
			normHost := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(host), "."))
			if isBlockedHostname(normHost) {
				return nil, fmt.Errorf("%w: blocked host %q", ErrBlockedURL, normHost)
			}
			if ip, ok := parseAnyIP(normHost); ok {
				if isDisallowedAddr(ip) {
					return nil, fmt.Errorf("%w: disallowed IP %s", ErrBlockedURL, ip.String())
				}
				return baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			}
			ips, err := resolver.LookupNetIP(ctx, "ip", normHost)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("%w: dns lookup failed for %q", ErrBlockedURL, host)
			}
			var allowed []netip.Addr
			for _, ip := range ips {
				if isDisallowedAddr(ip) {
					return nil, fmt.Errorf("%w: resolved IP %s is not public", ErrBlockedURL, ip.String())
				}
				allowed = append(allowed, ip.Unmap())
			}
			// Dial the verified public IP directly to prevent DNS rebinding TOCTOU.
			var lastErr error
			for _, ip := range allowed {
				conn, dialErr := baseDialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return conn, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
	}
	return &http.Client{
		Transport: tr,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("%w: too many redirects", ErrBlockedURL)
			}
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			if _, err := ValidatePublicURL(req.URL.String(), allowPrivateForTest); err != nil {
				return err
			}
			return nil
		},
	}
}

func extractReadableText(body, contentType string) (title, text string) {
	ct := strings.ToLower(contentType)
	if strings.Contains(ct, "text/plain") || strings.Contains(ct, "application/json") || strings.Contains(ct, "text/markdown") {
		return "", strings.TrimSpace(body)
	}
	if m := reTitleTag.FindStringSubmatch(body); len(m) == 2 {
		title = strings.TrimSpace(reWhitespace.ReplaceAllString(html.UnescapeString(reHTMLTags.ReplaceAllString(m[1], " ")), " "))
	}
	cleaned := reStripBlocks.ReplaceAllString(body, " ")
	cleaned = reHTMLTags.ReplaceAllString(cleaned, " ")
	cleaned = html.UnescapeString(cleaned)
	cleaned = strings.TrimSpace(reWhitespace.ReplaceAllString(cleaned, " "))
	return title, cleaned
}

func parseSearchHTML(body string, maxResults int) []SearchResult {
	links := reDDGLink.FindAllStringSubmatch(body, maxResults*2)
	snippets := reDDGSnippet.FindAllStringSubmatch(body, maxResults*2)
	results := make([]SearchResult, 0, min(len(links), maxResults))
	for i, m := range links {
		if len(m) < 3 {
			continue
		}
		rawHref := html.UnescapeString(strings.TrimSpace(m[1]))
		resolved := resolveDDGRedirect(rawHref)
		if resolved == "" {
			continue
		}
		title := strings.TrimSpace(reWhitespace.ReplaceAllString(html.UnescapeString(reHTMLTags.ReplaceAllString(m[2], " ")), " "))
		snippet := ""
		if i < len(snippets) && len(snippets[i]) >= 2 {
			snippet = strings.TrimSpace(reWhitespace.ReplaceAllString(html.UnescapeString(reHTMLTags.ReplaceAllString(snippets[i][1], " ")), " "))
		}
		results = append(results, SearchResult{
			Title:   title,
			URL:     resolved,
			Snippet: snippet,
		})
		if len(results) >= maxResults {
			break
		}
	}
	return results
}

func resolveDDGRedirect(rawHref string) string {
	if strings.HasPrefix(rawHref, "//") {
		rawHref = "https:" + rawHref
	}
	u, err := url.Parse(rawHref)
	if err != nil {
		return ""
	}
	if uddg := strings.TrimSpace(u.Query().Get("uddg")); uddg != "" {
		return uddg
	}
	if u.Scheme == "https" || u.Scheme == "http" {
		return u.String()
	}
	return ""
}
