// Package browsermcp provides deterministic non-production HTTP/SSE/CDP doubles
// for HUGO's multi-backend Browser MCP stack mounted at /fake/browser-mcp in
// hugo-fakes (CR-007, CAP-BRW-FAKES, D-048, docs/spec/FIXTURES.md).
//
// Endpoints served (relative to MountPrefix "/fake/browser-mcp"):
//   - /playwright       Playwright MCP (stateless & persistent profile modes)
//   - /devtools         Chrome DevTools MCP & mock CDP (/json/list + WebSocket)
//   - /browserbase      Browserbase MCP + session lifecycle + signed Live View
//   - /kernel           Kernel MCP + session lifecycle + signed Live View
//   - /live-view/{tok}  Interactive mock Live View sign-in handoff page
package browsermcp

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/telemetry"
)

const (
	defaultMountPrefix       = "/fake/browser-mcp"
	defaultLiveViewTTL       = 15 * time.Minute
	defaultTimeoutMaxWait    = 2 * time.Second
	defaultSigningSecretSeed = "hugo-fakes-browser-mcp-deterministic-live-view-signing-key-v1"
	maxRequestBodyBytes      = 4 << 20 // 4 MiB
	maxDelayFaultMillis      = 5000
	defaultProtocolVersion   = "2025-03-26"
	headerMCPSessionID       = "Mcp-Session-Id"
	headerBrowserProfile     = "X-Hugo-Browser-Profile"
	headerFakeFault          = "X-Hugo-Fake-Fault"
	cacheControlNoStore      = "no-store"
	maxSafeIdentifierLen     = 128
)

// Config customizes the Browser MCP & CDP fixture handler. Zero values select
// deterministic offline defaults.
type Config struct {
	// MountPrefix is the external URL path prefix under which this handler is
	// mounted (for example "/fake/browser-mcp" inside hugo-fakes). When empty,
	// generated URLs such as live_view_url and webSocketDebuggerUrl are rooted at "/".
	MountPrefix string

	// SigningSecret overrides the HMAC-SHA256 key used to sign and verify
	// /live-view/{token} URLs. When empty, a fixed non-secret test seed is used.
	SigningSecret []byte

	// LiveViewTTL controls how long generated Live View tokens remain valid.
	// Defaults to 15 minutes when <= 0.
	LiveViewTTL time.Duration

	// Now returns the current clock time. Defaults to time.Now when nil.
	Now func() time.Time

	// Logger receives structured OTel-compatible logs with automatic secret
	// redaction. Defaults to a discarding telemetry logger when nil.
	Logger *slog.Logger

	// EnforceLoopbackDevTools rejects non-loopback requests to /devtools/* with
	// HTTP 403 when true. Individual requests can also opt in via ?require_loopback=true.
	EnforceLoopbackDevTools bool

	// TimeoutFaultMaxWait bounds how long ?fault=timeout waits when the caller's
	// request context carries a deadline. Defaults to 2s when <= 0.
	TimeoutFaultMaxWait time.Duration
}

// Handler serves deterministic Playwright, Chrome DevTools, Browserbase, Kernel,
// and Live View test doubles. Safe for concurrent use.
type Handler struct {
	cfg           Config
	signingSecret []byte
	logger        *slog.Logger
	pngFixture    []byte

	mu                 sync.RWMutex
	seq                uint64
	playwrightSessions map[string]*playwrightSession
	playwrightProfiles map[string]*playwrightProfile
	devtoolsTabs       []*DevToolsTab
	devtoolsActiveTab  string
	cloudSessions      map[string]*CloudSession
	cloudContexts      map[string]*CloudContext
	cloudContextByKey  map[string]string
	liveViewTokens     map[string]*liveViewRecord
}

// NewHandler returns a standalone Handler rooted at "/".
func NewHandler() *Handler {
	return NewHandlerWithConfig(Config{})
}

// NewHandlerWithConfig returns a Handler configured by cfg.
func NewHandlerWithConfig(cfg Config) *Handler {
	cfg.MountPrefix = normalizeMountPrefix(cfg.MountPrefix)
	if cfg.LiveViewTTL <= 0 {
		cfg.LiveViewTTL = defaultLiveViewTTL
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.TimeoutFaultMaxWait <= 0 {
		cfg.TimeoutFaultMaxWait = defaultTimeoutMaxWait
	}
	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			"hugo-fakes",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	secret := append([]byte(nil), cfg.SigningSecret...)
	if len(secret) == 0 {
		secret = []byte(defaultSigningSecretSeed)
	}

	h := &Handler{
		cfg:           cfg,
		signingSecret: secret,
		logger:        logger,
		pngFixture:    buildDeterministicPNG(),
	}
	h.Reset()
	return h
}

// Reset clears all mutable in-memory fixture state and restores the canonical
// Chrome DevTools tab list. Safe for concurrent use.
func (h *Handler) Reset() {
	h.mu.Lock()
	defer h.mu.Unlock()

	h.seq = 0
	h.playwrightSessions = make(map[string]*playwrightSession)
	h.playwrightProfiles = make(map[string]*playwrightProfile)
	h.devtoolsTabs = defaultDevToolsTabs()
	h.devtoolsActiveTab = devtoolsTabAllowlistedID
	h.cloudSessions = make(map[string]*CloudSession)
	h.cloudContexts = make(map[string]*CloudContext)
	h.cloudContextByKey = make(map[string]string)
	h.liveViewTokens = make(map[string]*liveViewRecord)
}

func (h *Handler) now() time.Time {
	return h.cfg.Now().UTC()
}

func (h *Handler) nextIDLocked(prefix string) string {
	h.seq++
	return fmt.Sprintf("%s_%04d", prefix, h.seq)
}

// ServeHTTP dispatches requests across /playwright, /devtools, /browserbase,
// /kernel, /live-view/{token}, and /reset.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", cacheControlNoStore)

	path := h.normalizeRequestPath(r.URL.Path)
	routeGroup := routeGroupFromPath(path)
	fault := requestedFault(r)

	h.logger.InfoContext(r.Context(), "browser_mcp_request",
		"method", r.Method,
		"route_group", routeGroup,
		"fault", fault,
		"has_auth_header", hasAnySensitiveHeader(r.Header),
	)

	switch {
	case path == "/" || path == "":
		h.serveIndex(w, r)
	case path == "/reset":
		h.serveReset(w, r)
	case path == "/playwright" || strings.HasPrefix(path, "/playwright/"):
		h.servePlaywright(w, r, strings.TrimPrefix(path, "/playwright"))
	case path == "/devtools" || strings.HasPrefix(path, "/devtools/"):
		h.serveDevTools(w, r, strings.TrimPrefix(path, "/devtools"))
	case path == "/browserbase" || strings.HasPrefix(path, "/browserbase/"):
		h.serveCloudProvider(w, r, browserbaseSpec, strings.TrimPrefix(path, "/browserbase"))
	case path == "/kernel" || strings.HasPrefix(path, "/kernel/"):
		h.serveCloudProvider(w, r, kernelSpec, strings.TrimPrefix(path, "/kernel"))
	case path == "/live-view" || strings.HasPrefix(path, "/live-view/"):
		h.serveLiveView(w, r, strings.TrimPrefix(path, "/live-view"))
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{
			"error":   "not_found",
			"message": "unknown browser-mcp fixture path",
		})
	}
}

func (h *Handler) serveIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error":   "method_not_allowed",
			"message": "GET or HEAD required",
		})
		return
	}
	base := h.externalBaseURL(r)
	payload := map[string]any{
		"service": "hugo-fakes-browser-mcp",
		"version": buildinfo.FullVersion(),
		"endpoints": map[string]string{
			"playwright":  base + "/playwright",
			"devtools":    base + "/devtools",
			"browserbase": base + "/browserbase",
			"kernel":      base + "/kernel",
			"live_view":   base + "/live-view/{token}",
		},
		"faults": []string{"429", "timeout", "captcha", "host_offline"},
	}
	if r.Method == http.MethodHead {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		return
	}
	writeJSON(w, http.StatusOK, payload)
}

func (h *Handler) serveReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost && r.Method != http.MethodDelete {
		w.Header().Set("Allow", "POST, DELETE")
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"error":   "method_not_allowed",
			"message": "POST or DELETE required to reset fixture state",
		})
		return
	}
	h.Reset()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":    true,
		"reset": true,
	})
}

func (h *Handler) normalizeRequestPath(raw string) string {
	path := raw
	if path == "" {
		return "/"
	}
	for _, prefix := range []string{h.cfg.MountPrefix, defaultMountPrefix} {
		if prefix == "" {
			continue
		}
		if path == prefix {
			return "/"
		}
		if strings.HasPrefix(path, prefix+"/") {
			return strings.TrimPrefix(path, prefix)
		}
	}
	return path
}

func normalizeMountPrefix(prefix string) string {
	p := strings.TrimSpace(prefix)
	p = strings.TrimRight(p, "/")
	if p == "" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return p
}

func routeGroupFromPath(path string) string {
	switch {
	case path == "/playwright" || strings.HasPrefix(path, "/playwright/"):
		return "playwright"
	case path == "/devtools" || strings.HasPrefix(path, "/devtools/"):
		return "devtools"
	case path == "/browserbase" || strings.HasPrefix(path, "/browserbase/"):
		return "browserbase"
	case path == "/kernel" || strings.HasPrefix(path, "/kernel/"):
		return "kernel"
	case path == "/live-view" || strings.HasPrefix(path, "/live-view/"):
		return "live-view"
	case path == "/reset":
		return "reset"
	default:
		return "index"
	}
}

func (h *Handler) externalBaseURL(r *http.Request) string {
	scheme := "http"
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = strings.TrimSpace(strings.Split(proto, ",")[0])
	} else if r.TLS != nil {
		scheme = "https"
	}
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if host != "" {
		host = strings.TrimSpace(strings.Split(host, ",")[0])
	}
	if host == "" {
		host = strings.TrimSpace(r.Host)
	}
	if host == "" {
		host = "hugo.localtest.me"
	}
	return fmt.Sprintf("%s://%s%s", scheme, host, h.cfg.MountPrefix)
}

func (h *Handler) externalWSBaseURL(r *http.Request) string {
	base := h.externalBaseURL(r)
	if strings.HasPrefix(base, "https://") {
		return "wss://" + strings.TrimPrefix(base, "https://")
	}
	return "ws://" + strings.TrimPrefix(base, "http://")
}
