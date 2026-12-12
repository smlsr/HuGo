package public

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/httpx"
)

const (
	// DefaultPublicCORSOrigin is the default marketing site origin allowed by CORS.
	DefaultPublicCORSOrigin = "https://hugo.smldev.net"

	// NonProdPagesWildcardOrigin permits Cloudflare Pages preview deployments
	// in non-production environments.
	NonProdPagesWildcardOrigin = "https://*.pages.dev"

	corsAllowMethods  = "GET, HEAD, OPTIONS"
	corsAllowHeaders  = "Accept, Content-Type"
	corsExposeHeaders = "X-Hugo-Version, X-Hugo-Commit"
	corsMaxAgeSeconds = "600"
)

var publicCORSPaths = map[string]struct{}{
	"/api/v1/public/platform-status": {},
	"/api/v1/public/openapi.json":    {},
	"/api/v1/public/openapi.yaml":    {},
}

type originRule struct {
	scheme   string
	host     string // exact host[:port] when wildcard is false
	suffix   string // ".pages.dev" when wildcard is true
	port     string // optional explicit port on wildcard rule
	wildcard bool
}

// CORSPolicy evaluates Origin headers against exact and wildcard origin rules
// for unauthenticated public endpoints.
type CORSPolicy struct {
	rules []originRule
}

// NewCORSPolicy parses comma- or whitespace-separated origin rules from raw
// (HUGO_PUBLIC_CORS_ORIGINS). When raw is empty, DefaultPublicCORSOrigin is
// used. In non-production environments (env != "prod" && env != "production"),
// NonProdPagesWildcardOrigin is also permitted automatically.
func NewCORSPolicy(raw, env string) CORSPolicy {
	entries := splitOriginTokens(raw)
	if len(entries) == 0 {
		entries = []string{DefaultPublicCORSOrigin}
	}
	if !isProdEnv(env) {
		entries = append(entries, NonProdPagesWildcardOrigin)
	}

	rules := make([]originRule, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		norm := strings.ToLower(strings.TrimSpace(entry))
		if norm == "" || norm == "*" {
			// Never silently widen to wildcard "*" on misconfiguration.
			continue
		}
		if _, dup := seen[norm]; dup {
			continue
		}
		if r, ok := parseOriginRule(norm); ok {
			seen[norm] = struct{}{}
			rules = append(rules, r)
		}
	}
	return CORSPolicy{rules: rules}
}

// Allowed reports whether rawOrigin is permitted by p.
func (p CORSPolicy) Allowed(rawOrigin string) bool {
	origin := strings.TrimSpace(rawOrigin)
	if origin == "" {
		return false
	}
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	// Reject ambiguous formatting such as trailing slashes or whitespace inside origin.
	if !strings.EqualFold(origin, scheme+"://"+u.Host) {
		return false
	}

	hostLower := strings.ToLower(u.Host)
	hostname := strings.ToLower(u.Hostname())
	port := u.Port()

	for _, rule := range p.rules {
		if rule.scheme != scheme {
			continue
		}
		if !rule.wildcard {
			if hostLower == rule.host {
				return true
			}
			continue
		}
		if rule.port != port {
			continue
		}
		if !strings.HasSuffix(hostname, rule.suffix) {
			continue
		}
		prefix := strings.TrimSuffix(hostname, rule.suffix)
		if isValidSubdomainPrefix(prefix) {
			return true
		}
	}
	return false
}

func parseOriginRule(raw string) (originRule, bool) {
	parts := strings.SplitN(raw, "://", 2)
	if len(parts) != 2 {
		return originRule{}, false
	}
	scheme := strings.ToLower(strings.TrimSpace(parts[0]))
	if scheme != "http" && scheme != "https" {
		return originRule{}, false
	}
	authority := strings.TrimSpace(parts[1])
	if authority == "" || strings.ContainsAny(authority, "/?#@ ") {
		return originRule{}, false
	}

	if strings.HasPrefix(authority, "*.") {
		rest := strings.TrimPrefix(authority, "*.")
		hostPart := rest
		portPart := ""
		if idx := strings.LastIndex(rest, ":"); idx >= 0 {
			hostPart = rest[:idx]
			portPart = rest[idx+1:]
			if portPart == "" {
				return originRule{}, false
			}
		}
		if hostPart == "" || !isValidDomainSuffix(hostPart) {
			return originRule{}, false
		}
		return originRule{
			scheme:   scheme,
			suffix:   "." + hostPart,
			port:     portPart,
			wildcard: true,
		}, true
	}

	u, err := url.Parse(scheme + "://" + authority)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return originRule{}, false
	}
	return originRule{
		scheme:   scheme,
		host:     strings.ToLower(u.Host),
		wildcard: false,
	}, true
}

func isValidDomainSuffix(host string) bool {
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return false
	}
	for _, lbl := range labels {
		if !isValidDNSLabel(lbl) {
			return false
		}
	}
	return true
}

func isValidSubdomainPrefix(prefix string) bool {
	if prefix == "" {
		return false
	}
	for _, lbl := range strings.Split(prefix, ".") {
		if !isValidDNSLabel(lbl) {
			return false
		}
	}
	return true
}

func isValidDNSLabel(lbl string) bool {
	if len(lbl) == 0 || len(lbl) > 63 {
		return false
	}
	if lbl[0] == '-' || lbl[len(lbl)-1] == '-' {
		return false
	}
	for i := 0; i < len(lbl); i++ {
		c := lbl[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return false
	}
	return true
}

func splitOriginTokens(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
}

func isProdEnv(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "prod", "production":
		return true
	default:
		return false
	}
}

func routingPath(r *http.Request) string {
	if r == nil || r.URL == nil {
		return ""
	}
	if r.URL.RawPath != "" {
		return r.URL.RawPath
	}
	return r.URL.Path
}

func appendVary(h http.Header, token string) {
	for _, existing := range h.Values("Vary") {
		for _, part := range strings.Split(existing, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return
			}
		}
	}
	h.Add("Vary", token)
}

// RouterMiddleware applies CORS headers and handles OPTIONS preflight and HEAD
// requests for the three unauthenticated public endpoints without registering
// extra undocumented routes on Chi's route table.
func RouterMiddleware(policy CORSPolicy) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := publicCORSPaths[routingPath(r)]; !ok {
				next.ServeHTTP(w, r)
				return
			}

			appendVary(w.Header(), "Origin")
			origin := strings.TrimSpace(r.Header.Get("Origin"))
			originAllowed := origin != "" && policy.Allowed(origin)

			if originAllowed {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
				w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
				w.Header().Set("Access-Control-Expose-Headers", corsExposeHeaders)
			}

			switch r.Method {
			case http.MethodOptions:
				buildinfo.WriteHealthHeader(w)
				if origin != "" && !originAllowed {
					w.Header().Del("Access-Control-Allow-Origin")
					httpx.ErrorContext(w, r.Context(), http.StatusForbidden, httpx.CodeForbidden, errors.New("origin not allowed"))
					return
				}
				w.Header().Set("Access-Control-Allow-Methods", corsAllowMethods)
				w.Header().Set("Access-Control-Allow-Headers", corsAllowHeaders)
				w.Header().Set("Access-Control-Expose-Headers", corsExposeHeaders)
				w.Header().Set("Access-Control-Max-Age", corsMaxAgeSeconds)
				w.WriteHeader(http.StatusNoContent)
				return

			case http.MethodHead:
				r2 := r.Clone(r.Context())
				r2.Method = http.MethodGet
				hw := &headResponseWriter{ResponseWriter: w}
				next.ServeHTTP(hw, r2)
				if !hw.wroteHeader {
					w.WriteHeader(http.StatusOK)
				}
				return

			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}

type headResponseWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (h *headResponseWriter) WriteHeader(code int) {
	if h.wroteHeader {
		return
	}
	h.wroteHeader = true
	h.ResponseWriter.WriteHeader(code)
}

func (h *headResponseWriter) Write(p []byte) (int, error) {
	if !h.wroteHeader {
		h.WriteHeader(http.StatusOK)
	}
	return len(p), nil
}

func (h *headResponseWriter) Unwrap() http.ResponseWriter {
	return h.ResponseWriter
}
