package playwright

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"log/slog"
	"net/url"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	defaultLiveViewTTL   = 15 * time.Minute
	defaultWaitPollDelay = 50 * time.Millisecond
	closeToolCallTimeout = 2 * time.Second
)

// Session implements ports.BrowserSession over a Playwright MCP ports.MCPSession.
// It enforces sensitive-site blocking, stable accessibility-tree refs,
// sensitive-input masking, on-demand screenshot budgeting, sticky run tainting,
// and idempotent cleanup.
type Session struct {
	id              string
	backend         *Backend
	kind            ports.BrowserBackendKind
	accountID       string
	botID           string
	runID           string
	remoteSessionID string
	remoteContextID string
	profileID       string
	profileDir      string
	snapshotFirst   bool
	screenshotMode  ports.BrowserScreenshotMode
	maxScreenshots  int
	mcp             ports.MCPSession
	clock           ports.Clock
	logger          *slog.Logger
	tracer          trace.Tracer
	taint           TaintRecorder
	sessCtx         context.Context
	sessCancel      context.CancelFunc

	mu                sync.RWMutex
	closed            bool
	page              ports.BrowserPageInfo
	nodes             []ports.BrowserNode
	compactTree       string
	sensitiveRefs     map[string]struct{}
	advertisedTools   map[string]struct{}
	screenshotCount   int
	handoffMode       ports.LiveViewHandoffMode
	liveViewURL       string
	liveViewExpiresAt time.Time
	closeOnce         sync.Once
}

var _ ports.BrowserSession = (*Session)(nil)

// ID implements ports.BrowserSession.
func (s *Session) ID() string { return s.id }

// BackendKind implements ports.BrowserSession.
func (s *Session) BackendKind() ports.BrowserBackendKind { return s.kind }

// RemoteSessionID implements ports.BrowserSession.
func (s *Session) RemoteSessionID() string { return s.remoteSessionID }

// RemoteContextID implements ports.BrowserSession.
func (s *Session) RemoteContextID() string { return s.remoteContextID }

// ProfileID returns the persistent profile identifier (empty for Tier 1 stateless).
func (s *Session) ProfileID() string { return s.profileID }

// ProfileDir returns the OS-isolated 0700 profile directory path (empty for Tier 1 stateless).
func (s *Session) ProfileDir() string { return s.profileDir }

// ScreenshotCount returns how many on-demand screenshots have been captured in this session.
func (s *Session) ScreenshotCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.screenshotCount
}

// Navigate implements ports.BrowserSession.
func (s *Session) Navigate(ctx context.Context, rawURL string, opts ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	if err := s.checkOpen(ctx); err != nil {
		return ports.BrowserPageInfo{}, err
	}
	target := strings.TrimSpace(rawURL)
	if target == "" {
		return ports.BrowserPageInfo{}, fmt.Errorf("%w: url is required", ports.ErrInvalidInput)
	}
	if ports.IsSensitiveBrowserURL(target) {
		s.backend.recordToolMetric(ctx, "blocked")
		return ports.BrowserPageInfo{}, ports.ErrSiteBlocked
	}

	ctx, span := s.tracer.Start(ctx, "browser.playwright.navigate",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	callCtx, cancel := s.deriveCallContext(ctx, opts.Timeout)
	defer cancel()

	args := map[string]any{"url": target}
	if strings.TrimSpace(opts.WaitUntil) != "" {
		args["wait_until"] = strings.TrimSpace(opts.WaitUntil)
	}

	res, err := s.mcp.Call(callCtx, "browser_navigate", args)
	if err != nil {
		s.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "navigate failed")
		return ports.BrowserPageInfo{}, s.normalizeSessionError(err)
	}
	if toolErr := checkMCPToolResultError(res); toolErr != nil {
		s.recordMetric(ctx, "error")
		return ports.BrowserPageInfo{}, toolErr
	}

	s.recordTaint(ctx, "browser_navigate")

	parsed := s.parseSnapshotOrChallenge(res, target)
	if parsed.URL != "" && ports.IsSensitiveBrowserURL(parsed.URL) {
		s.recordMetric(ctx, "blocked")
		return ports.BrowserPageInfo{}, ports.ErrSiteBlocked
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ports.BrowserPageInfo{}, ports.ErrBrowserSessionClosed
	}
	s.applyParsedSnapshotLocked(parsed, target)
	page := s.page
	s.mu.Unlock()

	s.recordMetric(ctx, "ok")
	return page, nil
}

// Snapshot implements ports.BrowserSession.
func (s *Session) Snapshot(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	if err := s.checkOpen(ctx); err != nil {
		return ports.BrowserSnapshot{}, err
	}

	ctx, span := s.tracer.Start(ctx, "browser.playwright.snapshot",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	res, err := s.mcp.Call(callCtx, "browser_snapshot", map[string]any{})
	if err != nil {
		s.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "snapshot failed")
		return ports.BrowserSnapshot{}, s.normalizeSessionError(err)
	}
	if toolErr := checkMCPToolResultError(res); toolErr != nil {
		s.recordMetric(ctx, "error")
		return ports.BrowserSnapshot{}, toolErr
	}

	s.recordTaint(ctx, "browser_snapshot")

	s.mu.RLock()
	fallbackURL := s.page.URL
	s.mu.RUnlock()

	parsed := s.parseSnapshotOrChallenge(res, fallbackURL)
	if parsed.URL != "" && ports.IsSensitiveBrowserURL(parsed.URL) {
		s.recordMetric(ctx, "blocked")
		return ports.BrowserSnapshot{}, ports.ErrSiteBlocked
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ports.BrowserSnapshot{}, ports.ErrBrowserSessionClosed
	}
	s.applyParsedSnapshotLocked(parsed, fallbackURL)
	nodes := ports.MaskSensitiveBrowserNodes(s.nodes)
	page := s.page
	s.mu.Unlock()

	if opts.MaxNodes > 0 && len(nodes) > opts.MaxNodes {
		nodes = nodes[:opts.MaxNodes]
	}

	s.recordMetric(ctx, "ok")
	return ports.BrowserSnapshot{
		Page:        page,
		BackendKind: s.kind,
		Tier:        s.kind.DefaultTier(),
		Nodes:       nodes,
		Tainted:     true,
		CapturedAt:  s.clock.Now().UTC(),
	}, nil
}

// Click implements ports.BrowserSession.
func (s *Session) Click(ctx context.Context, ref string, opts ports.BrowserClickOpts) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}
	normRef := normalizeElementRef(ref)
	if normRef == "" {
		return fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}

	ctx, span := s.tracer.Start(ctx, "browser.playwright.click",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	args := map[string]any{"ref": normRef}
	if strings.TrimSpace(opts.Button) != "" {
		args["button"] = strings.TrimSpace(opts.Button)
	}
	if opts.DoubleClick {
		args["doubleClick"] = true
	}

	res, err := s.mcp.Call(callCtx, "browser_click", args)
	if err != nil {
		s.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "click failed")
		return s.normalizeSessionError(err)
	}
	if toolErr := checkMCPToolResultError(res); toolErr != nil {
		s.recordMetric(ctx, "error")
		return toolErr
	}
	s.captureChallengeIfPresent(res)
	s.recordMetric(ctx, "ok")
	return nil
}

// Type implements ports.BrowserSession without logging or echoing typed text.
func (s *Session) Type(ctx context.Context, ref string, text string, opts ports.BrowserTypeOpts) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}
	normRef := normalizeElementRef(ref)
	if normRef == "" {
		return fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}

	if opts.Secret {
		s.mu.Lock()
		s.sensitiveRefs[normRef] = struct{}{}
		s.mu.Unlock()
	}

	ctx, span := s.tracer.Start(ctx, "browser.playwright.type",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	args := map[string]any{
		"ref":  normRef,
		"text": text,
	}
	if opts.ClearFirst {
		args["clear_first"] = true
	}
	if opts.Submit {
		args["submit"] = true
	}

	res, err := s.mcp.Call(callCtx, "browser_type", args)
	if err != nil {
		s.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "type failed")
		return s.normalizeSessionError(err)
	}
	if toolErr := checkMCPToolResultError(res); toolErr != nil {
		s.recordMetric(ctx, "error")
		return toolErr
	}
	s.captureChallengeIfPresent(res)
	s.recordMetric(ctx, "ok")
	return nil
}

// Select implements ports.BrowserSession.
func (s *Session) Select(ctx context.Context, ref string, values []string) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}
	normRef := normalizeElementRef(ref)
	if normRef == "" {
		return fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}

	ctx, span := s.tracer.Start(ctx, "browser.playwright.select",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	toolName := s.pickTool("browser_select", "browser_select_option")
	args := map[string]any{
		"ref":    normRef,
		"value":  strings.Join(values, ","),
		"values": append([]string(nil), values...),
	}
	res, err := s.mcp.Call(callCtx, toolName, args)
	if err != nil {
		s.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "select failed")
		return s.normalizeSessionError(err)
	}
	if toolErr := checkMCPToolResultError(res); toolErr != nil {
		s.recordMetric(ctx, "error")
		return toolErr
	}
	s.recordMetric(ctx, "ok")
	return nil
}

// Press implements ports.BrowserSession.
func (s *Session) Press(ctx context.Context, key string) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return fmt.Errorf("%w: key is required", ports.ErrInvalidInput)
	}

	ctx, span := s.tracer.Start(ctx, "browser.playwright.press",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	toolName := s.pickTool("browser_press", "browser_press_key")
	res, err := s.mcp.Call(callCtx, toolName, map[string]any{"key": trimmed})
	if err != nil {
		s.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "press failed")
		return s.normalizeSessionError(err)
	}
	if toolErr := checkMCPToolResultError(res); toolErr != nil {
		s.recordMetric(ctx, "error")
		return toolErr
	}
	s.recordMetric(ctx, "ok")
	return nil
}

// Extract implements ports.BrowserSession, always marking output Tainted=true
// and never exposing sensitive input values.
func (s *Session) Extract(ctx context.Context, req ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	if err := s.checkOpen(ctx); err != nil {
		return ports.BrowserExtractResult{}, err
	}

	ctx, span := s.tracer.Start(ctx, "browser.playwright.extract",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	if strings.TrimSpace(req.Ref) != "" {
		normRef := normalizeElementRef(req.Ref)
		snap, err := s.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			return ports.BrowserExtractResult{}, err
		}
		node := findBrowserNode(snap.Nodes, normRef)
		if node == nil {
			return ports.BrowserExtractResult{}, ports.ErrUnknownElementRef
		}
		text := node.Name
		if !ports.IsSensitiveBrowserNode(*node) && node.Value != "" {
			text = node.Value
		}
		s.recordTaint(ctx, "browser_extract")
		return ports.BrowserExtractResult{
			Page:    snap.Page,
			Text:    text,
			Tainted: true,
		}, nil
	}

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	if s.hasToolOrEmpty("browser_extract") {
		args := map[string]any{}
		if strings.TrimSpace(req.Mode) != "" {
			args["mode"] = strings.TrimSpace(req.Mode)
		}
		if strings.TrimSpace(req.Selector) != "" {
			args["selector"] = strings.TrimSpace(req.Selector)
		}
		res, err := s.mcp.Call(callCtx, "browser_extract", args)
		if err == nil {
			if toolErr := checkMCPToolResultError(res); toolErr != nil {
				s.recordMetric(ctx, "error")
				return ports.BrowserExtractResult{}, toolErr
			}
			s.recordTaint(ctx, "browser_extract")
			text, page := s.parseExtractResult(res)
			s.recordMetric(ctx, "ok")
			return ports.BrowserExtractResult{
				Page:    page,
				Text:    text,
				Tainted: true,
			}, nil
		}
		if !errors.Is(err, ports.ErrUnknownTool) {
			s.recordMetric(ctx, "error")
			span.RecordError(err)
			span.SetStatus(codes.Error, "extract failed")
			return ports.BrowserExtractResult{}, s.normalizeSessionError(err)
		}
	}

	// Fallback to accessibility snapshot when the MCP server does not expose browser_extract.
	snap, err := s.Snapshot(ctx, ports.BrowserSnapshotOpts{})
	if err != nil {
		return ports.BrowserExtractResult{}, err
	}
	s.mu.RLock()
	treeText := s.compactTree
	s.mu.RUnlock()
	if treeText == "" {
		treeText = renderBrowserNodesText(snap.Page, snap.Nodes)
	}
	s.recordTaint(ctx, "browser_extract")
	return ports.BrowserExtractResult{
		Page:    snap.Page,
		Text:    treeText,
		Tainted: true,
	}, nil
}

// Screenshot implements ports.BrowserSession.
// Screenshots are strictly on-demand: refused when screenshot_mode=disabled and
// capped at maxScreenshots (default 3) images per session.
func (s *Session) Screenshot(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	if err := s.checkOpen(ctx); err != nil {
		return ports.BrowserScreenshot{}, err
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ports.BrowserScreenshot{}, ports.ErrBrowserSessionClosed
	}
	if s.screenshotMode == ports.BrowserScreenshotDisabled {
		s.mu.Unlock()
		s.backend.recordToolMetric(ctx, "blocked")
		return ports.BrowserScreenshot{}, ports.ErrScreenshotDisabled
	}
	if s.maxScreenshots > 0 && s.screenshotCount >= s.maxScreenshots {
		s.mu.Unlock()
		s.backend.recordToolMetric(ctx, "blocked")
		return ports.BrowserScreenshot{}, fmt.Errorf("%w (cap=%d)", ErrScreenshotLimitExceeded, s.maxScreenshots)
	}
	// Reserve slot before I/O so concurrent callers cannot overshoot maxScreenshots.
	s.screenshotCount++
	s.mu.Unlock()

	ctx, span := s.tracer.Start(ctx, "browser.playwright.screenshot",
		trace.WithAttributes(attribute.String("backend_kind", string(s.kind))),
	)
	defer span.End()

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	toolName := s.pickTool("browser_screenshot", "browser_take_screenshot")
	args := map[string]any{}
	if opts.FullPage {
		args["fullPage"] = true
	}
	if strings.TrimSpace(opts.Ref) != "" {
		args["ref"] = normalizeElementRef(opts.Ref)
	}
	if strings.TrimSpace(opts.Format) != "" {
		args["type"] = strings.TrimSpace(opts.Format)
	}

	res, err := s.mcp.Call(callCtx, toolName, args)
	if err != nil {
		s.mu.Lock()
		if s.screenshotCount > 0 {
			s.screenshotCount--
		}
		s.mu.Unlock()
		s.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "screenshot failed")
		return ports.BrowserScreenshot{}, s.normalizeSessionError(err)
	}
	if toolErr := checkMCPToolResultError(res); toolErr != nil {
		s.mu.Lock()
		if s.screenshotCount > 0 {
			s.screenshotCount--
		}
		s.mu.Unlock()
		s.recordMetric(ctx, "error")
		return ports.BrowserScreenshot{}, toolErr
	}

	data, mimeType, err := extractImageFromMCPResult(res)
	if err != nil {
		s.mu.Lock()
		if s.screenshotCount > 0 {
			s.screenshotCount--
		}
		s.mu.Unlock()
		s.backend.recordToolMetric(ctx, "error")
		return ports.BrowserScreenshot{}, err
	}

	width, height := decodeImageDimensions(data)
	s.recordTaint(ctx, "browser_screenshot")
	s.backend.recordToolMetric(ctx, "ok")

	return ports.BrowserScreenshot{
		Data:     data,
		MIMEType: mimeType,
		Width:    width,
		Height:   height,
		Tainted:  true,
	}, nil
}

// Wait implements ports.BrowserSession.
func (s *Session) Wait(ctx context.Context, opts ports.BrowserWaitOpts) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}

	waitCtx, cancel := s.deriveCallContext(ctx, opts.Timeout)
	defer cancel()

	if opts.Ref == "" && opts.Text == "" && opts.Selector == "" {
		return nil
	}

	normRef := normalizeElementRef(opts.Ref)
	needle := strings.TrimSpace(opts.Text)

	for {
		snap, err := s.Snapshot(waitCtx, ports.BrowserSnapshotOpts{})
		if err != nil {
			return err
		}
		refOK := normRef == "" || findBrowserNode(snap.Nodes, normRef) != nil
		textOK := needle == "" || nodesContainText(snap.Nodes, needle)
		if refOK && textOK {
			return nil
		}
		if opts.Timeout <= 0 {
			if !refOK {
				return ports.ErrUnknownElementRef
			}
			return fmt.Errorf("%w: wait condition not satisfied", ports.ErrBackendUnavailable)
		}
		timer := time.NewTimer(defaultWaitPollDelay)
		select {
		case <-waitCtx.Done():
			timer.Stop()
			return waitCtx.Err()
		case <-timer.C:
		}
	}
}

// Tabs implements ports.BrowserSession, filtering out any sensitive-site URLs.
func (s *Session) Tabs(ctx context.Context) ([]ports.BrowserTab, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	res, err := s.mcp.Call(callCtx, "browser_tabs", map[string]any{})
	if err != nil {
		return nil, s.normalizeSessionError(err)
	}

	rawTabs := parseTabsResult(res)
	if len(rawTabs) == 0 {
		s.mu.RLock()
		page := s.page
		s.mu.RUnlock()
		if page.URL != "" && !ports.IsSensitiveBrowserURL(page.URL) {
			tabID := page.TabID
			if tabID == "" {
				tabID = "tab-1"
			}
			return []ports.BrowserTab{{
				ID:     tabID,
				URL:    page.URL,
				Origin: page.Origin,
				Title:  page.Title,
				Active: true,
			}}, nil
		}
		return nil, nil
	}

	out := make([]ports.BrowserTab, 0, len(rawTabs))
	for _, tab := range rawTabs {
		if ports.IsSensitiveBrowserURL(tab.URL) {
			continue
		}
		if tab.Origin == "" {
			tab.Origin = extractOrigin(tab.URL)
		}
		out = append(out, tab)
	}
	return out, nil
}

// Upload implements ports.BrowserSession.
func (s *Session) Upload(ctx context.Context, req ports.BrowserUploadRequest) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}
	normRef := normalizeElementRef(req.Ref)
	if normRef == "" {
		return fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}
	if len(req.Paths) == 0 {
		return fmt.Errorf("%w: upload requires at least one path", ports.ErrInvalidInput)
	}

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	toolName := s.pickTool("browser_file_upload", "browser_upload")
	_, err := s.mcp.Call(callCtx, toolName, map[string]any{
		"ref":   normRef,
		"paths": append([]string(nil), req.Paths...),
	})
	if err != nil {
		return s.normalizeSessionError(err)
	}
	return nil
}

// Download implements ports.BrowserSession.
func (s *Session) Download(ctx context.Context, req ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	if err := s.checkOpen(ctx); err != nil {
		return ports.BrowserDownloadResult{}, err
	}
	normRef := normalizeElementRef(req.Ref)
	if normRef == "" {
		return ports.BrowserDownloadResult{}, fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}

	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	args := map[string]any{"ref": normRef}
	if strings.TrimSpace(req.DestPath) != "" {
		args["dest_path"] = strings.TrimSpace(req.DestPath)
	}
	res, err := s.mcp.Call(callCtx, "browser_download", args)
	if err != nil {
		return ports.BrowserDownloadResult{}, s.normalizeSessionError(err)
	}
	var parsed ports.BrowserDownloadResult
	if len(res.StructuredContent) > 0 {
		_ = json.Unmarshal(res.StructuredContent, &parsed)
	}
	if parsed.Path == "" {
		parsed.Path = req.DestPath
	}
	if parsed.Filename == "" && parsed.Path != "" {
		parsed.Filename = path.Base(parsed.Path)
	}
	return parsed, nil
}

// LiveView implements ports.BrowserSession.
func (s *Session) LiveView(ctx context.Context) (ports.LiveViewHandoff, error) {
	if err := s.checkOpen(ctx); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return ports.LiveViewHandoff{}, ports.ErrBrowserSessionClosed
	}

	mode := s.handoffMode
	if !mode.Valid() {
		mode = s.kind.DefaultHandoffMode()
	}
	expiresAt := s.liveViewExpiresAt
	if expiresAt.IsZero() {
		expiresAt = s.clock.Now().UTC().Add(defaultLiveViewTTL)
	}
	return ports.LiveViewHandoff{
		Mode:            mode,
		URL:             s.liveViewURL,
		ExpiresAt:       expiresAt,
		BackendKind:     s.kind,
		RemoteSessionID: s.remoteSessionID,
		RemoteContextID: s.remoteContextID,
	}, nil
}

// Cookies returns the session's current cookie map via `browser_cookies`.
// Cookie values are never logged.
func (s *Session) Cookies(ctx context.Context) (map[string]string, error) {
	if err := s.checkOpen(ctx); err != nil {
		return nil, err
	}
	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	res, err := s.mcp.Call(callCtx, "browser_cookies", map[string]any{"op": "get"})
	if err != nil {
		return nil, s.normalizeSessionError(err)
	}
	return parseCookiesResult(res), nil
}

// SetCookie sets a cookie inside the active Playwright browser context via `browser_cookies`.
// Cookie names and values are never logged.
func (s *Session) SetCookie(ctx context.Context, name, value string) error {
	if err := s.checkOpen(ctx); err != nil {
		return err
	}
	if strings.TrimSpace(name) == "" {
		return fmt.Errorf("%w: cookie name is required", ports.ErrInvalidInput)
	}
	callCtx, cancel := s.deriveCallContext(ctx, 0)
	defer cancel()

	_, err := s.mcp.Call(callCtx, "browser_cookies", map[string]any{
		"op":    "set",
		"name":  strings.TrimSpace(name),
		"value": value,
	})
	if err != nil {
		return s.normalizeSessionError(err)
	}
	return nil
}

// Close implements ports.BrowserSession cleanly and idempotently.
func (s *Session) Close() error {
	var closeErr error
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()

		s.sessCancel()

		// Best-effort browser_close before closing transport.
		if s.mcp != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), closeToolCallTimeout)
			_, _ = s.mcp.Call(closeCtx, "browser_close", map[string]any{})
			cancel()
			closeErr = s.mcp.Close()
		}

		if s.backend != nil {
			s.backend.unregisterSession(s.id, s.profileDir)
		}

		s.logger.InfoContext(context.Background(), playwrightLogEvent,
			slog.String("account_id", s.accountID),
			slog.String("bot_id", s.botID),
			slog.String("run_id", s.runID),
			slog.String("backend_kind", string(s.kind)),
			slog.String("outcome", "closed"),
		)
	})
	return closeErr
}

func (s *Session) checkOpen(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed {
		return ports.ErrBrowserSessionClosed
	}
	return nil
}

func (s *Session) deriveCallContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	var (
		derived context.Context
		cancel  context.CancelFunc
	)
	if timeout > 0 {
		derived, cancel = context.WithTimeout(ctx, timeout)
	} else {
		derived, cancel = context.WithCancel(ctx)
	}
	stop := context.AfterFunc(s.sessCtx, cancel)
	return derived, func() {
		stop()
		cancel()
	}
}

func (s *Session) normalizeSessionError(err error) error {
	if err == nil {
		return nil
	}
	s.mu.RLock()
	closed := s.closed
	s.mu.RUnlock()
	if closed || errors.Is(err, ports.ErrMCPSessionClosed) {
		return ports.ErrBrowserSessionClosed
	}
	return err
}

func (s *Session) recordTaint(ctx context.Context, toolName string) {
	if s.taint == nil || strings.TrimSpace(s.runID) == "" {
		return
	}
	_, _ = s.taint.RecordToolResult(ctx, taint.ToolObservation{
		AccountID:      s.accountID,
		BotID:          s.botID,
		RunID:          s.runID,
		ToolName:       toolName,
		BrowserBackend: string(s.kind),
		Source:         taint.SourceBrowser,
		Untrusted:      true,
	})
}

func (s *Session) pickTool(primary, alias string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.advertisedTools) == 0 {
		return primary
	}
	if _, ok := s.advertisedTools[primary]; ok {
		return primary
	}
	if _, ok := s.advertisedTools[alias]; ok {
		return alias
	}
	return primary
}

func (s *Session) hasToolOrEmpty(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.advertisedTools) == 0 {
		return true
	}
	_, ok := s.advertisedTools[name]
	return ok
}

type parsedSnapshot struct {
	URL               string
	Title             string
	TabID             string
	Nodes             []ports.BrowserNode
	CompactTree       string
	LiveViewURL       string
	LiveViewExpiresAt time.Time
	HandoffMode       ports.LiveViewHandoffMode
}

type wireSnapshotNode struct {
	Ref         string             `json:"ref"`
	Role        string             `json:"role"`
	Name        string             `json:"name"`
	Value       string             `json:"value,omitempty"`
	InputType   string             `json:"input_type,omitempty"`
	Sensitive   bool               `json:"sensitive,omitempty"`
	Disabled    bool               `json:"disabled,omitempty"`
	Checked     *bool              `json:"checked,omitempty"`
	Interactive bool               `json:"interactive,omitempty"`
	Children    []wireSnapshotNode `json:"children,omitempty"`
}

type wireSnapshotPayload struct {
	URL               string             `json:"url"`
	Title             string             `json:"title"`
	TabID             string             `json:"tab_id"`
	Nodes             []wireSnapshotNode `json:"nodes"`
	CompactTree       string             `json:"compact_tree"`
	ChallengeRequired bool               `json:"challenge_required"`
	HandoffMode       string             `json:"handoff_mode"`
	LiveViewURL       string             `json:"live_view_url"`
	LiveViewExpiresAt string             `json:"live_view_expires_at"`
}

func (s *Session) parseSnapshotOrChallenge(res *ports.MCPToolResult, fallbackURL string) parsedSnapshot {
	out := parsedSnapshot{
		URL: fallbackURL,
	}
	if res == nil {
		return out
	}

	var wire wireSnapshotPayload
	parsedJSON := false
	if len(res.StructuredContent) > 0 && json.Unmarshal(res.StructuredContent, &wire) == nil {
		parsedJSON = true
	}
	if !parsedJSON {
		for _, c := range res.Content {
			if c.Type == "text" && strings.HasPrefix(strings.TrimSpace(c.Text), "{") {
				if json.Unmarshal([]byte(c.Text), &wire) == nil {
					parsedJSON = true
					break
				}
			}
		}
	}

	if parsedJSON {
		if strings.TrimSpace(wire.URL) != "" {
			out.URL = strings.TrimSpace(wire.URL)
		}
		out.Title = strings.TrimSpace(wire.Title)
		out.TabID = strings.TrimSpace(wire.TabID)
		out.CompactTree = wire.CompactTree
		if len(wire.Nodes) > 0 {
			out.Nodes = convertWireNodes(wire.Nodes)
		}
		if wire.LiveViewURL != "" {
			out.LiveViewURL = strings.TrimSpace(wire.LiveViewURL)
		}
		if wire.LiveViewExpiresAt != "" {
			if ts, err := time.Parse(time.RFC3339, strings.TrimSpace(wire.LiveViewExpiresAt)); err == nil {
				out.LiveViewExpiresAt = ts.UTC()
			}
		}
		if mode := ports.LiveViewHandoffMode(strings.TrimSpace(wire.HandoffMode)); mode.Valid() {
			out.HandoffMode = mode
		}
	}

	// Capture text content as fallback compact tree and parse nodes when the
	// upstream Playwright MCP server emits plain-text/YAML accessibility trees
	// without structuredContent.
	for _, c := range res.Content {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			if out.CompactTree == "" {
				out.CompactTree = c.Text
			}
			if len(out.Nodes) == 0 && !wire.ChallengeRequired {
				title, nodes := parseCompactA11yTree(c.Text)
				if out.Title == "" && title != "" {
					out.Title = title
				}
				if len(nodes) > 0 {
					out.Nodes = nodes
				}
			}
		}
	}

	return out
}

func (s *Session) applyParsedSnapshotLocked(parsed parsedSnapshot, fallbackURL string) {
	pageURL := parsed.URL
	if pageURL == "" {
		pageURL = fallbackURL
	}
	if pageURL == "" {
		pageURL = s.page.URL
	}
	tabID := parsed.TabID
	if tabID == "" {
		tabID = s.page.TabID
	}
	if tabID == "" {
		tabID = "tab-1"
	}
	title := parsed.Title
	if title == "" {
		title = s.page.Title
	}
	s.page = ports.BrowserPageInfo{
		URL:    pageURL,
		Origin: extractOrigin(pageURL),
		Title:  title,
		TabID:  tabID,
	}
	if len(parsed.Nodes) > 0 {
		s.nodes = markTrackedSensitiveNodes(parsed.Nodes, s.sensitiveRefs)
	}
	if parsed.CompactTree != "" {
		s.compactTree = parsed.CompactTree
	}
	if parsed.LiveViewURL != "" {
		s.liveViewURL = parsed.LiveViewURL
	}
	if !parsed.LiveViewExpiresAt.IsZero() {
		s.liveViewExpiresAt = parsed.LiveViewExpiresAt
	}
	if parsed.HandoffMode.Valid() {
		s.handoffMode = parsed.HandoffMode
	}
}

func (s *Session) captureChallengeIfPresent(res *ports.MCPToolResult) {
	if res == nil {
		return
	}
	parsed := s.parseSnapshotOrChallenge(res, "")
	if parsed.LiveViewURL == "" && parsed.LiveViewExpiresAt.IsZero() && !parsed.HandoffMode.Valid() {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if parsed.LiveViewURL != "" {
		s.liveViewURL = parsed.LiveViewURL
	}
	if !parsed.LiveViewExpiresAt.IsZero() {
		s.liveViewExpiresAt = parsed.LiveViewExpiresAt
	}
	if parsed.HandoffMode.Valid() {
		s.handoffMode = parsed.HandoffMode
	}
}

func (s *Session) parseExtractResult(res *ports.MCPToolResult) (string, ports.BrowserPageInfo) {
	s.mu.RLock()
	page := s.page
	s.mu.RUnlock()

	if res == nil {
		return "", page
	}
	var wire struct {
		URL   string `json:"url"`
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if len(res.StructuredContent) > 0 && json.Unmarshal(res.StructuredContent, &wire) == nil {
		if wire.URL != "" {
			page.URL = wire.URL
			page.Origin = extractOrigin(wire.URL)
		}
		if wire.Title != "" {
			page.Title = wire.Title
		}
		if wire.Text != "" {
			return wire.Text, page
		}
	}
	var parts []string
	for _, c := range res.Content {
		if c.Type == "text" && c.Text != "" {
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n"), page
}

func convertWireNodes(in []wireSnapshotNode) []ports.BrowserNode {
	if len(in) == 0 {
		return nil
	}
	out := make([]ports.BrowserNode, 0, len(in))
	for i, w := range in {
		ref := normalizeElementRef(w.Ref)
		if ref == "" {
			ref = fmt.Sprintf("e%d", i+1)
		}
		n := ports.BrowserNode{
			Ref:       ref,
			Role:      strings.TrimSpace(w.Role),
			Name:      w.Name,
			Value:     w.Value,
			InputType: strings.TrimSpace(w.InputType),
			Sensitive: w.Sensitive,
			Disabled:  w.Disabled,
		}
		if w.Checked != nil {
			v := *w.Checked
			n.Checked = &v
		}
		if len(w.Children) > 0 {
			n.Children = convertWireNodes(w.Children)
		}
		if ports.IsSensitiveBrowserNode(n) {
			n.Sensitive = true
			n.Value = ""
		}
		out = append(out, n)
	}
	return out
}

func markTrackedSensitiveNodes(nodes []ports.BrowserNode, sensitiveRefs map[string]struct{}) []ports.BrowserNode {
	masked := ports.MaskSensitiveBrowserNodes(nodes)
	if len(sensitiveRefs) == 0 {
		return masked
	}
	var walk func(items []ports.BrowserNode)
	walk = func(items []ports.BrowserNode) {
		for i := range items {
			if _, ok := sensitiveRefs[items[i].Ref]; ok {
				items[i].Sensitive = true
				items[i].Value = ""
			}
			if len(items[i].Children) > 0 {
				walk(items[i].Children)
			}
		}
	}
	walk(masked)
	return masked
}

var (
	reHugoCompactLine       = regexp.MustCompile(`^\s*-\s*\[([^\]]+)\]\s+(\S+)\s+"([^"]*)"(.*)$`)
	rePlaywrightYAMLLine    = regexp.MustCompile(`^\s*-\s+([A-Za-z0-9_-]+)\s+"([^"]*)"\s+\[ref=([^\]]+)\](.*)$`)
	reInlineValueAssignment = regexp.MustCompile(`value="([^"]*)"`)
)

// parseCompactA11yTree parses either HUGO's compact tree format
// (`- [e2] textbox "Email" value="..."`) or upstream @playwright/mcp YAML lines
// (`- textbox "Email" [ref=e2]`) into normalized BrowserNodes with stable refs.
func parseCompactA11yTree(text string) (title string, nodes []ports.BrowserNode) {
	lines := strings.Split(text, "\n")
	for _, raw := range lines {
		line := strings.TrimRight(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "Page: ") {
			rest := strings.TrimPrefix(trimmed, "Page: ")
			if idx := strings.LastIndex(rest, " ("); idx > 0 {
				title = strings.TrimSpace(rest[:idx])
			} else {
				title = strings.TrimSpace(rest)
			}
			continue
		}

		var ref, role, name, tail string
		if m := reHugoCompactLine.FindStringSubmatch(line); len(m) == 5 {
			ref, role, name, tail = normalizeElementRef(m[1]), m[2], m[3], m[4]
		} else if m := rePlaywrightYAMLLine.FindStringSubmatch(line); len(m) == 5 {
			role, name, ref, tail = m[1], m[2], normalizeElementRef(m[3]), m[4]
		} else {
			continue
		}

		node := ports.BrowserNode{
			Ref:  ref,
			Role: role,
			Name: name,
		}
		if strings.Contains(strings.ToLower(tail), "sensitive") {
			node.Sensitive = true
		} else if vm := reInlineValueAssignment.FindStringSubmatch(tail); len(vm) == 2 {
			node.Value = vm[1]
		}
		if ports.IsSensitiveBrowserNode(node) {
			node.Sensitive = true
			node.Value = ""
		}
		nodes = append(nodes, node)
	}
	return title, nodes
}

func extractImageFromMCPResult(res *ports.MCPToolResult) ([]byte, string, error) {
	if res == nil {
		return nil, "", fmt.Errorf("%w: empty screenshot response", ports.ErrBackendUnavailable)
	}
	for _, c := range res.Content {
		if c.Type == "image" && len(c.Data) > 0 {
			mimeType := strings.TrimSpace(c.MIMEType)
			if mimeType == "" {
				mimeType = "image/png"
			}
			data := append([]byte(nil), c.Data...)
			// Handle callers that passed base64 text bytes inside Data.
			if !bytes.HasPrefix(data, []byte{0x89, 0x50, 0x4e, 0x47}) && !bytes.HasPrefix(data, []byte{0xff, 0xd8}) {
				if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data))); err == nil && len(decoded) > 0 {
					data = decoded
				}
			}
			return data, mimeType, nil
		}
	}
	return nil, "", fmt.Errorf("%w: screenshot response contained no image content", ports.ErrBackendUnavailable)
}

func decodeImageDimensions(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func parseTabsResult(res *ports.MCPToolResult) []ports.BrowserTab {
	if res == nil {
		return nil
	}
	var wire struct {
		Tabs []ports.BrowserTab `json:"tabs"`
	}
	if len(res.StructuredContent) > 0 && json.Unmarshal(res.StructuredContent, &wire) == nil {
		return wire.Tabs
	}
	for _, c := range res.Content {
		if c.Type == "text" && strings.HasPrefix(strings.TrimSpace(c.Text), "{") {
			if json.Unmarshal([]byte(c.Text), &wire) == nil {
				return wire.Tabs
			}
		}
	}
	return nil
}

func parseCookiesResult(res *ports.MCPToolResult) map[string]string {
	out := make(map[string]string)
	if res == nil {
		return out
	}
	var wire struct {
		Cookies map[string]string `json:"cookies"`
	}
	if len(res.StructuredContent) > 0 && json.Unmarshal(res.StructuredContent, &wire) == nil && wire.Cookies != nil {
		for k, v := range wire.Cookies {
			out[k] = v
		}
		return out
	}
	for _, c := range res.Content {
		if c.Type == "text" && strings.HasPrefix(strings.TrimSpace(c.Text), "{") {
			if json.Unmarshal([]byte(c.Text), &wire) == nil && wire.Cookies != nil {
				for k, v := range wire.Cookies {
					out[k] = v
				}
				return out
			}
		}
	}
	return out
}

func findBrowserNode(nodes []ports.BrowserNode, ref string) *ports.BrowserNode {
	for i := range nodes {
		if nodes[i].Ref == ref {
			return &nodes[i]
		}
		if len(nodes[i].Children) > 0 {
			if found := findBrowserNode(nodes[i].Children, ref); found != nil {
				return found
			}
		}
	}
	return nil
}

func nodesContainText(nodes []ports.BrowserNode, needle string) bool {
	low := strings.ToLower(needle)
	for _, n := range nodes {
		if strings.Contains(strings.ToLower(n.Name), low) {
			return true
		}
		if !ports.IsSensitiveBrowserNode(n) && strings.Contains(strings.ToLower(n.Value), low) {
			return true
		}
		if len(n.Children) > 0 && nodesContainText(n.Children, needle) {
			return true
		}
	}
	return false
}

func renderBrowserNodesText(page ports.BrowserPageInfo, nodes []ports.BrowserNode) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Page: %s (%s)\n", page.Title, page.URL)
	var walk func(items []ports.BrowserNode, depth int)
	walk = func(items []ports.BrowserNode, depth int) {
		indent := strings.Repeat("  ", depth)
		for _, n := range items {
			fmt.Fprintf(&b, "%s- [%s] %s %q", indent, n.Ref, n.Role, n.Name)
			if ports.IsSensitiveBrowserNode(n) {
				b.WriteString(" (sensitive, value masked)")
			} else if n.Value != "" {
				fmt.Fprintf(&b, " value=%q", n.Value)
			}
			b.WriteByte('\n')
			if len(n.Children) > 0 {
				walk(n.Children, depth+1)
			}
		}
	}
	walk(nodes, 0)
	return b.String()
}

func normalizeElementRef(ref string) string {
	r := strings.TrimSpace(ref)
	r = strings.TrimPrefix(r, "[")
	r = strings.TrimSuffix(r, "]")
	return strings.TrimSpace(r)
}

func extractOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func (s *Session) recordMetric(ctx context.Context, outcome string) {
	if s.backend != nil {
		s.backend.recordToolMetric(ctx, outcome)
	}
}

func checkMCPToolResultError(res *ports.MCPToolResult) error {
	if res == nil || !res.IsError {
		return nil
	}
	var msg string
	for _, c := range res.Content {
		if c.Type == "text" && strings.TrimSpace(c.Text) != "" {
			msg = telemetry.ScrubString(strings.TrimSpace(c.Text), false)
			break
		}
	}
	low := strings.ToLower(msg)
	switch {
	case strings.Contains(low, "unknown ref"):
		return fmt.Errorf("%w: %s", ports.ErrUnknownElementRef, msg)
	case strings.Contains(low, "site blocked") || strings.Contains(low, "blocked site"):
		return ports.ErrSiteBlocked
	case msg != "":
		return fmt.Errorf("playwright mcp tool error: %s", msg)
	default:
		return errors.New("playwright mcp tool returned error")
	}
}
