// Package fake provides deterministic, thread-safe in-memory implementations
// of ports.BrowserBackend, ports.BrowserSession, ports.BrowserRouter,
// ports.BrowserBackendConfigRepo, and ports.BrowserRoutingRepo for offline tests.
package fake

import (
	"context"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// minimalPNG is a valid 1x1 transparent PNG used for deterministic on-demand screenshots.
var minimalPNG = []byte{
	0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
	0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
	0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
	0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
	0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
	0x42, 0x60, 0x82,
}

// PageFixture defines deterministic page content returned by the fake BrowserSession.
type PageFixture struct {
	Title       string
	Nodes       []ports.BrowserNode
	ExtractText string
	Screenshot  []byte
}

// BackendOption configures a fake Backend.
type BackendOption func(*Backend)

// WithEnabled sets whether the fake backend is enabled.
func WithEnabled(enabled bool) BackendOption {
	return func(b *Backend) {
		b.enabled = enabled
		if !enabled {
			b.healthState = ports.BrowserHealthDisabled
		} else if b.healthState == ports.BrowserHealthDisabled {
			b.healthState = ports.BrowserHealthHealthy
		}
	}
}

// WithHealthState sets the health state returned by Backend.Health.
func WithHealthState(state ports.BrowserBackendHealthState) BackendOption {
	return func(b *Backend) {
		b.healthState = state
	}
}

// WithNowFunc sets the deterministic clock function used for timestamps and handoff expiry.
func WithNowFunc(now func() time.Time) BackendOption {
	return func(b *Backend) {
		if now != nil {
			b.now = now
		}
	}
}

// WithPageFixture registers a scripted page fixture for rawURL.
func WithPageFixture(rawURL string, fixture PageFixture) BackendOption {
	return func(b *Backend) {
		b.fixtures[rawURL] = cloneFixture(fixture)
	}
}

// WithDefaultTabs seeds the tabs visible to the backend (used to test DevTools tab consent filtering).
func WithDefaultTabs(tabs []ports.BrowserTab) BackendOption {
	return func(b *Backend) {
		b.defaultTabs = append([]ports.BrowserTab(nil), tabs...)
	}
}

// WithLiveViewBaseURL overrides the base URL used for provider_live_view handoffs.
func WithLiveViewBaseURL(baseURL string) BackendOption {
	return func(b *Backend) {
		if strings.TrimSpace(baseURL) != "" {
			b.liveViewBaseURL = strings.TrimRight(baseURL, "/")
		}
	}
}

// Backend is a deterministic, thread-safe in-memory implementation of ports.BrowserBackend.
type Backend struct {
	mu              sync.RWMutex
	kind            ports.BrowserBackendKind
	enabled         bool
	healthState     ports.BrowserBackendHealthState
	closed          bool
	now             func() time.Time
	liveViewBaseURL string
	fixtures        map[string]PageFixture
	defaultTabs     []ports.BrowserTab
	contexts        map[string]string
	seq             atomic.Int64
}

// NewBackend constructs a fake BrowserBackend for kind.
// Per D-047, chrome-devtools-mcp defaults to disabled until explicitly enabled via WithEnabled(true).
func NewBackend(kind ports.BrowserBackendKind, opts ...BackendOption) *Backend {
	enabled := kind != ports.BrowserBackendChromeDevToolsMCP
	health := ports.BrowserHealthHealthy
	if !enabled {
		health = ports.BrowserHealthDisabled
	}
	b := &Backend{
		kind:            kind,
		enabled:         enabled,
		healthState:     health,
		now:             func() time.Time { return time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC) },
		liveViewBaseURL: "https://hugo.localtest.me/fake/browser-mcp/live-view",
		fixtures:        make(map[string]PageFixture),
		contexts:        make(map[string]string),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	return b
}

// Kind implements ports.BrowserBackend.
func (b *Backend) Kind() ports.BrowserBackendKind {
	return b.kind
}

// Capabilities implements ports.BrowserBackend.
func (b *Backend) Capabilities() ports.BrowserBackendCapabilities {
	caps := ports.BrowserBackendCapabilities{
		Kind:               b.kind,
		Tier:               b.kind.DefaultTier(),
		AccessibilityTree:  true,
		SupportsLiveView:   true,
		DefaultHandoffMode: b.kind.DefaultHandoffMode(),
	}
	switch b.kind {
	case ports.BrowserBackendBoxChromeDP:
		caps.SupportedRunsOn = []ports.BrowserRunsOn{ports.BrowserRunsOnComputer}
		caps.PersistentContext = true
	case ports.BrowserBackendPlaywrightMCP:
		caps.SupportedRunsOn = []ports.BrowserRunsOn{ports.BrowserRunsOnHost, ports.BrowserRunsOnComputer}
	case ports.BrowserBackendPlaywrightPersistentMCP:
		caps.SupportedRunsOn = []ports.BrowserRunsOn{ports.BrowserRunsOnHost}
		caps.PersistentContext = true
	case ports.BrowserBackendChromeDevToolsMCP:
		caps.SupportedRunsOn = []ports.BrowserRunsOn{ports.BrowserRunsOnHost}
		caps.PersistentContext = true
		caps.RequiresLocalOptIn = true
		caps.LoopbackOnly = true
	case ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP, ports.BrowserBackendCustomMCP:
		caps.SupportedRunsOn = []ports.BrowserRunsOn{ports.BrowserRunsOnGateway, ports.BrowserRunsOnCloud}
		caps.PersistentContext = true
		caps.StickyProxy = true
		caps.StealthProfile = true
	}
	return caps
}

// Health implements ports.BrowserBackend.
func (b *Backend) Health(ctx context.Context) (ports.BrowserBackendHealth, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserBackendHealth{}, err
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	state := b.healthState
	if b.closed {
		state = ports.BrowserHealthUnhealthy
	} else if !b.enabled {
		state = ports.BrowserHealthDisabled
	}
	return ports.BrowserBackendHealth{
		Kind:      b.kind,
		State:     state,
		LatencyMS: 1,
		CheckedAt: b.now(),
		Message:   string(state),
	}, nil
}

// SetHealth updates the fake backend's health state dynamically for failover tests.
func (b *Backend) SetHealth(state ports.BrowserBackendHealthState) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.healthState = state
}

// SetEnabled toggles whether the fake backend accepts Open requests.
func (b *Backend) SetEnabled(enabled bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.enabled = enabled
	if !enabled {
		b.healthState = ports.BrowserHealthDisabled
	} else if b.healthState == ports.BrowserHealthDisabled {
		b.healthState = ports.BrowserHealthHealthy
	}
}

// Open implements ports.BrowserBackend.
func (b *Backend) Open(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.closed {
		return nil, ports.ErrBackendUnavailable
	}
	if !b.enabled {
		return nil, ports.ErrBrowserBackendDisabled
	}
	if b.healthState == ports.BrowserHealthUnhealthy {
		return nil, ports.ErrBackendUnavailable
	}
	if b.kind == ports.BrowserBackendChromeDevToolsMCP {
		if !req.LocalOptInEnabled {
			return nil, ports.ErrBrowserBackendDisabled
		}
		if err := ports.ValidateLoopbackDevToolsEndpoint(req.EndpointURL); err != nil {
			return nil, err
		}
	}
	if req.SiteOrigin != "" && ports.IsSensitiveBrowserURL(req.SiteOrigin) {
		return nil, ports.ErrSiteBlocked
	}

	n := b.seq.Add(1)
	sessID := fmt.Sprintf("bsess-%s-%d", b.kind, n)
	remoteSessID := fmt.Sprintf("rsess-%s-%d", b.kind, n)

	remoteCtxID := strings.TrimSpace(req.RemoteContextID)
	if remoteCtxID == "" && (req.PersistentContext || b.Capabilities().PersistentContext) {
		ctxKey := req.AccountID + "|" + req.BotID + "|" + req.SiteOrigin
		if existing, ok := b.contexts[ctxKey]; ok {
			remoteCtxID = existing
		} else {
			remoteCtxID = fmt.Sprintf("rctx-%s-%d", b.kind, n)
			b.contexts[ctxKey] = remoteCtxID
		}
	}

	screenshotMode := req.ScreenshotMode
	if screenshotMode == "" {
		screenshotMode = ports.BrowserScreenshotOnDemand
	}

	tabs := make([]ports.BrowserTab, len(b.defaultTabs))
	copy(tabs, b.defaultTabs)
	if len(tabs) == 0 {
		tabs = []ports.BrowserTab{
			{
				ID:     "tab-1",
				URL:    "about:blank",
				Title:  "New Tab",
				Active: true,
			},
		}
	}

	fixtures := make(map[string]PageFixture, len(b.fixtures))
	for k, v := range b.fixtures {
		fixtures[k] = cloneFixture(v)
	}

	return &Session{
		id:              sessID,
		kind:            b.kind,
		remoteSessionID: remoteSessID,
		remoteContextID: remoteCtxID,
		screenshotMode:  screenshotMode,
		originAllowlist: append([]string(nil), req.OriginAllowlist...),
		tabAllowlist:    append([]string(nil), req.TabAllowlist...),
		now:             b.now,
		liveViewBaseURL: b.liveViewBaseURL,
		fixtures:        fixtures,
		tabs:            tabs,
		page: ports.BrowserPageInfo{
			URL:   "about:blank",
			Title: "New Tab",
			TabID: tabs[0].ID,
		},
		nodes: defaultNodes("about:blank"),
	}, nil
}

// Close implements ports.BrowserBackend.
func (b *Backend) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closed = true
	return nil
}

// Session is a deterministic, thread-safe in-memory implementation of ports.BrowserSession.
type Session struct {
	mu              sync.Mutex
	id              string
	kind            ports.BrowserBackendKind
	remoteSessionID string
	remoteContextID string
	screenshotMode  ports.BrowserScreenshotMode
	originAllowlist []string
	tabAllowlist    []string
	now             func() time.Time
	liveViewBaseURL string
	fixtures        map[string]PageFixture
	tabs            []ports.BrowserTab
	page            ports.BrowserPageInfo
	nodes           []ports.BrowserNode
	extractText     string
	screenshotBytes []byte
	closed          bool
}

// ID implements ports.BrowserSession.
func (s *Session) ID() string { return s.id }

// BackendKind implements ports.BrowserSession.
func (s *Session) BackendKind() ports.BrowserBackendKind { return s.kind }

// RemoteSessionID implements ports.BrowserSession.
func (s *Session) RemoteSessionID() string { return s.remoteSessionID }

// RemoteContextID implements ports.BrowserSession.
func (s *Session) RemoteContextID() string { return s.remoteContextID }

// Navigate implements ports.BrowserSession.
func (s *Session) Navigate(ctx context.Context, rawURL string, _ ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserPageInfo{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.BrowserPageInfo{}, ports.ErrBrowserSessionClosed
	}
	if strings.TrimSpace(rawURL) == "" {
		return ports.BrowserPageInfo{}, fmt.Errorf("%w: url is required", ports.ErrInvalidInput)
	}
	if ports.IsSensitiveBrowserURL(rawURL) {
		return ports.BrowserPageInfo{}, ports.ErrSiteBlocked
	}
	origin := extractOrigin(rawURL)
	if s.kind == ports.BrowserBackendChromeDevToolsMCP {
		if len(s.originAllowlist) == 0 || !originAllowed(origin, s.originAllowlist) {
			return ports.BrowserPageInfo{}, ports.ErrTabConsentRequired
		}
	}

	title := "Page " + origin
	nodes := defaultNodes(rawURL)
	extractText := "Content of " + rawURL
	var shot []byte
	if fx, ok := s.fixtures[rawURL]; ok {
		if fx.Title != "" {
			title = fx.Title
		}
		if len(fx.Nodes) > 0 {
			nodes = cloneNodes(fx.Nodes)
		}
		if fx.ExtractText != "" {
			extractText = fx.ExtractText
		}
		if len(fx.Screenshot) > 0 {
			shot = append([]byte(nil), fx.Screenshot...)
		}
	}

	s.page = ports.BrowserPageInfo{
		URL:    rawURL,
		Origin: origin,
		Title:  title,
		TabID:  s.page.TabID,
	}
	s.nodes = nodes
	s.extractText = extractText
	s.screenshotBytes = shot
	for i := range s.tabs {
		if s.tabs[i].ID == s.page.TabID {
			s.tabs[i].URL = rawURL
			s.tabs[i].Origin = origin
			s.tabs[i].Title = title
			s.tabs[i].Active = true
		}
	}
	return s.page, nil
}

// Snapshot implements ports.BrowserSession.
func (s *Session) Snapshot(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserSnapshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.BrowserSnapshot{}, ports.ErrBrowserSessionClosed
	}

	masked := ports.MaskSensitiveBrowserNodes(s.nodes)
	if opts.MaxNodes > 0 && len(masked) > opts.MaxNodes {
		masked = masked[:opts.MaxNodes]
	}
	return ports.BrowserSnapshot{
		Page:        s.page,
		BackendKind: s.kind,
		Tier:        s.kind.DefaultTier(),
		Nodes:       masked,
		Tainted:     true,
		CapturedAt:  s.now(),
	}, nil
}

// Click implements ports.BrowserSession.
func (s *Session) Click(ctx context.Context, ref string, _ ports.BrowserClickOpts) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrBrowserSessionClosed
	}
	if findNode(s.nodes, ref) == nil {
		return ports.ErrUnknownElementRef
	}
	return nil
}

// Type implements ports.BrowserSession.
func (s *Session) Type(ctx context.Context, ref string, text string, opts ports.BrowserTypeOpts) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrBrowserSessionClosed
	}
	node := findNode(s.nodes, ref)
	if node == nil {
		return ports.ErrUnknownElementRef
	}
	if opts.Secret {
		node.Sensitive = true
	}
	if opts.ClearFirst {
		node.Value = text
	} else {
		node.Value += text
	}
	return nil
}

// Select implements ports.BrowserSession.
func (s *Session) Select(ctx context.Context, ref string, values []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrBrowserSessionClosed
	}
	node := findNode(s.nodes, ref)
	if node == nil {
		return ports.ErrUnknownElementRef
	}
	node.Value = strings.Join(values, ",")
	return nil
}

// Press implements ports.BrowserSession.
func (s *Session) Press(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrBrowserSessionClosed
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("%w: key is required", ports.ErrInvalidInput)
	}
	return nil
}

// Extract implements ports.BrowserSession.
func (s *Session) Extract(ctx context.Context, req ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserExtractResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.BrowserExtractResult{}, ports.ErrBrowserSessionClosed
	}
	if req.Ref != "" {
		node := findNode(s.nodes, req.Ref)
		if node == nil {
			return ports.BrowserExtractResult{}, ports.ErrUnknownElementRef
		}
		text := node.Name
		if !ports.IsSensitiveBrowserNode(*node) && node.Value != "" {
			text = node.Value
		}
		return ports.BrowserExtractResult{
			Page:    s.page,
			Text:    text,
			Tainted: true,
		}, nil
	}
	return ports.BrowserExtractResult{
		Page:    s.page,
		Text:    s.extractText,
		Tainted: true,
	}, nil
}

// Screenshot implements ports.BrowserSession.
func (s *Session) Screenshot(ctx context.Context, _ ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserScreenshot{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.BrowserScreenshot{}, ports.ErrBrowserSessionClosed
	}
	if s.screenshotMode == ports.BrowserScreenshotDisabled {
		return ports.BrowserScreenshot{}, ports.ErrScreenshotDisabled
	}
	data := s.screenshotBytes
	if len(data) == 0 {
		data = append([]byte(nil), minimalPNG...)
	}
	return ports.BrowserScreenshot{
		Data:     data,
		MIMEType: "image/png",
		Width:    1,
		Height:   1,
		Tainted:  true,
	}, nil
}

// Wait implements ports.BrowserSession.
func (s *Session) Wait(ctx context.Context, opts ports.BrowserWaitOpts) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrBrowserSessionClosed
	}
	if opts.Ref != "" && findNode(s.nodes, opts.Ref) == nil {
		return ports.ErrUnknownElementRef
	}
	return nil
}

// Tabs implements ports.BrowserSession.
// For chrome-devtools-mcp, unconsented and sensitive tabs are filtered out so their titles/URLs never leak.
func (s *Session) Tabs(ctx context.Context) ([]ports.BrowserTab, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, ports.ErrBrowserSessionClosed
	}
	out := make([]ports.BrowserTab, 0, len(s.tabs))
	for _, tab := range s.tabs {
		if ports.IsSensitiveBrowserURL(tab.URL) {
			continue
		}
		if s.kind == ports.BrowserBackendChromeDevToolsMCP {
			if len(s.tabAllowlist) == 0 || !slices.Contains(s.tabAllowlist, tab.ID) {
				continue
			}
			tabOrigin := tab.Origin
			if tabOrigin == "" {
				tabOrigin = extractOrigin(tab.URL)
			}
			if len(s.originAllowlist) == 0 || !originAllowed(tabOrigin, s.originAllowlist) {
				continue
			}
		}
		out = append(out, tab)
	}
	return out, nil
}

// Upload implements ports.BrowserSession.
func (s *Session) Upload(ctx context.Context, req ports.BrowserUploadRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.ErrBrowserSessionClosed
	}
	if findNode(s.nodes, req.Ref) == nil {
		return ports.ErrUnknownElementRef
	}
	if len(req.Paths) == 0 {
		return fmt.Errorf("%w: upload requires at least one path", ports.ErrInvalidInput)
	}
	return nil
}

// Download implements ports.BrowserSession.
func (s *Session) Download(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserDownloadResult{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.BrowserDownloadResult{}, ports.ErrBrowserSessionClosed
	}
	if findNode(s.nodes, req.Ref) == nil {
		return ports.BrowserDownloadResult{}, ports.ErrUnknownElementRef
	}
	dest := req.DestPath
	if dest == "" {
		dest = "/home/hugo/downloads/report.pdf"
	}
	return ports.BrowserDownloadResult{
		Filename: path.Base(dest),
		Path:     dest,
		Size:     128,
		MIMEType: "application/pdf",
	}, nil
}

// LiveView implements ports.BrowserSession.
func (s *Session) LiveView(ctx context.Context) (ports.LiveViewHandoff, error) {
	if err := ctx.Err(); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ports.LiveViewHandoff{}, ports.ErrBrowserSessionClosed
	}
	mode := s.kind.DefaultHandoffMode()
	handoff := ports.LiveViewHandoff{
		Mode:            mode,
		ExpiresAt:       s.now().Add(15 * time.Minute),
		BackendKind:     s.kind,
		RemoteSessionID: s.remoteSessionID,
		RemoteContextID: s.remoteContextID,
	}
	if mode == ports.LiveViewModeProviderLiveView {
		handoff.URL = fmt.Sprintf("%s/%s", s.liveViewBaseURL, s.remoteSessionID)
	}
	return handoff, nil
}

// Close implements ports.BrowserSession and is idempotent.
func (s *Session) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func defaultNodes(rawURL string) []ports.BrowserNode {
	return []ports.BrowserNode{
		{Ref: "e1", Role: "heading", Name: "Page " + rawURL},
		{Ref: "e2", Role: "textbox", Name: "Email", InputType: "email"},
		{Ref: "e3", Role: "textbox", Name: "Password", InputType: "password", Sensitive: true, Value: "super-secret-password"},
		{Ref: "e4", Role: "button", Name: "Sign in"},
		{Ref: "e5", Role: "combobox", Name: "Region"},
		{Ref: "e6", Role: "button", Name: "Upload file"},
		{Ref: "e7", Role: "link", Name: "Download report"},
	}
}

func cloneFixture(f PageFixture) PageFixture {
	return PageFixture{
		Title:       f.Title,
		Nodes:       cloneNodes(f.Nodes),
		ExtractText: f.ExtractText,
		Screenshot:  append([]byte(nil), f.Screenshot...),
	}
}

func cloneNodes(nodes []ports.BrowserNode) []ports.BrowserNode {
	if len(nodes) == 0 {
		return nil
	}
	out := make([]ports.BrowserNode, len(nodes))
	for i, n := range nodes {
		c := n
		if n.Checked != nil {
			v := *n.Checked
			c.Checked = &v
		}
		if len(n.Children) > 0 {
			c.Children = cloneNodes(n.Children)
		}
		out[i] = c
	}
	return out
}

func findNode(nodes []ports.BrowserNode, ref string) *ports.BrowserNode {
	for i := range nodes {
		if nodes[i].Ref == ref {
			return &nodes[i]
		}
		if found := findNode(nodes[i].Children, ref); found != nil {
			return found
		}
	}
	return nil
}

func extractOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func originAllowed(origin string, allowlist []string) bool {
	if origin == "" {
		return false
	}
	for _, a := range allowlist {
		if strings.EqualFold(strings.TrimRight(strings.TrimSpace(a), "/"), origin) {
			return true
		}
	}
	return false
}
