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
	"strings"
	"time"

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

	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

// Config configures the outbound web_search and fetch_page tools.
type Config struct {
	HTTPClient            *http.Client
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
		client = newSafeHTTPClient(timeout, cfg.AllowPrivateForTest)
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
				Summary:   fmt.Sprintf("web_search(%q): %d grounded results", query, len(hits)),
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
		Summary:   fmt.Sprintf("web_search(%q): %d results", query, len(hits)),
	}, nil
}

func (tb *Toolbox) handleFetchPage(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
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
	if args.MaxBytes > 0 && args.MaxBytes < maxText {
		maxText = args.MaxBytes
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
		text = text[:maxText]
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
	host := strings.ToLower(strings.TrimSpace(u.Hostname()))
	if host == "" {
		return nil, fmt.Errorf("%w: missing hostname", ErrBlockedURL)
	}
	if allowPrivateForTest {
		return u, nil
	}
	if host == "localhost" ||
		strings.HasSuffix(host, ".localhost") ||
		strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") ||
		host == "metadata.google.internal" ||
		host == "metadata" {
		return nil, fmt.Errorf("%w: internal hostname %q is not permitted", ErrBlockedURL, host)
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		if isDisallowedAddr(addr) {
			return nil, fmt.Errorf("%w: non-public IP address %q is not permitted", ErrBlockedURL, host)
		}
	}
	return u, nil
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
	if addr.Is4() && cgnatPrefix.Contains(addr) {
		return true
	}
	return false
}

func newSafeHTTPClient(timeout time.Duration, allowPrivateForTest bool) *http.Client {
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
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, fmt.Errorf("%w: dns lookup failed for %q", ErrBlockedURL, host)
			}
			var allowed []netip.Addr
			for _, ip := range ips {
				if isDisallowedAddr(ip) {
					return nil, fmt.Errorf("%w: resolved IP %s is not public", ErrBlockedURL, ip.String())
				}
				allowed = append(allowed, ip)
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
