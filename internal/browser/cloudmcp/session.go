package cloudmcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Session implements ports.BrowserSession for Tier 3 cloud stealth backends
// (browserbase-mcp, kernel-mcp, custom-mcp-browser).
type Session struct {
	id             string
	backend        *Backend
	kind           ports.BrowserBackendKind
	accountID      string
	botID          string
	runID          string
	siteOrigin     string
	screenshotMode ports.BrowserScreenshotMode
	mcp            *mcpClient
	cdp            *remoteCDPClient
	creds          resolvedCredentials
	scrubber       *SecretScrubber

	mu                sync.Mutex
	closed            bool
	remoteSessionID   string
	remoteContextID   string
	currentURL        string
	currentTitle      string
	liveView          ports.LiveViewHandoff
	challengeRequired bool
	tainted           bool
	sensitiveRefs     map[string]struct{}
}

var _ ports.BrowserSession = (*Session)(nil)

func (s *Session) ID() string {
	return s.id
}

func (s *Session) BackendKind() ports.BrowserBackendKind {
	return s.kind
}

func (s *Session) RemoteSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remoteSessionID
}

func (s *Session) RemoteContextID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.remoteContextID
}

// Tainted reports whether this session has observed untrusted remote page content.
func (s *Session) Tainted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tainted
}

// ChallengeRequired reports whether the last provider response requested a
// human sign-in takeover via LiveView().
func (s *Session) ChallengeRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.challengeRequired
}

func (s *Session) checkOpen() error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return ports.ErrBrowserSessionClosed
	}
	return nil
}

func (s *Session) markTainted(ctx context.Context, toolName string) {
	s.mu.Lock()
	s.tainted = true
	s.mu.Unlock()

	if s.backend != nil && s.backend.taintTracker != nil && s.runID != "" {
		_, _ = s.backend.taintTracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID:      s.accountID,
			BotID:          s.botID,
			RunID:          s.runID,
			ToolName:       toolName,
			BrowserBackend: string(s.kind),
			Source:         taint.SourceBrowser,
			Untrusted:      true,
		})
	}
}

func (s *Session) baseArgs() map[string]any {
	s.mu.Lock()
	sid := s.remoteSessionID
	cid := s.remoteContextID
	s.mu.Unlock()
	args := map[string]any{}
	if sid != "" {
		args["session_id"] = sid
	}
	if cid != "" {
		args["context_id"] = cid
	}
	return args
}

func (s *Session) updateSessionMeta(data map[string]any) {
	if data == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sid := stringVal(data, "session_id"); sid != "" {
		s.remoteSessionID = sid
		if s.mcp != nil {
			s.mcp.SetSessionID(sid)
		}
	}
	if cid := stringVal(data, "context_id"); cid != "" {
		s.remoteContextID = cid
	}
	if u := stringVal(data, "url"); u != "" {
		s.currentURL = u
	}
	if t := stringVal(data, "title"); t != "" {
		s.currentTitle = t
	}
	if lv, ok := extractLiveViewHandoff(data, s.kind, s.remoteSessionID, s.remoteContextID); ok {
		s.liveView = lv
	}
	if boolVal(data, "challenge_required") {
		s.challengeRequired = true
	} else if _, hasChallenge := data["challenge_required"]; !hasChallenge {
		s.challengeRequired = false
	}
}

func (s *Session) handleChallenge(ctx context.Context, toolName string, data map[string]any) error {
	if data == nil || !boolVal(data, "challenge_required") {
		return nil
	}
	s.updateSessionMeta(data)
	s.markTainted(ctx, toolName)
	reason := stringVal(data, "reason")
	if reason == "" {
		reason = "sign_in_required"
	}
	s.backend.logger.InfoContext(ctx, "cloudmcp.session.challenge",
		slog.String("backend_kind", string(s.kind)),
		slog.String("session_id", s.id),
		slog.String("reason", s.scrubber.Scrub(reason)),
	)
	return fmt.Errorf("%w: reason=%s", ErrSignInChallenge, s.scrubber.Scrub(reason))
}

func (s *Session) Navigate(ctx context.Context, rawURL string, opts ports.BrowserNavigateOpts) (ports.BrowserPageInfo, error) {
	if err := s.checkOpen(); err != nil {
		return ports.BrowserPageInfo{}, err
	}
	if err := ValidateNavigationURL(rawURL); err != nil {
		s.backend.recordMetric(ctx, "blocked")
		return ports.BrowserPageInfo{}, err
	}

	ctx, span := s.backend.tracer.Start(ctx, "cloudmcp.navigate",
		trace.WithAttributes(attribute.String("browser.backend", string(s.kind))),
	)
	defer span.End()

	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	if s.cdp != nil {
		return s.cdpNavigate(ctx, rawURL)
	}

	args := s.baseArgs()
	args["url"] = strings.TrimSpace(rawURL)
	if opts.WaitUntil != "" {
		args["wait_until"] = opts.WaitUntil
	}

	res, err := s.mcp.CallTool(ctx, "browser_navigate", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "navigate failed")
		return ports.BrowserPageInfo{}, err
	}
	if err := s.handleChallenge(ctx, "browser_navigate", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return ports.BrowserPageInfo{}, err
	}

	s.updateSessionMeta(res.StructuredContent)
	s.markTainted(ctx, "browser_navigate")
	s.backend.recordMetric(ctx, "ok")

	pageURL := stringVal(res.StructuredContent, "url")
	if pageURL == "" {
		pageURL = strings.TrimSpace(rawURL)
	}
	return ports.BrowserPageInfo{
		URL:    pageURL,
		Origin: extractOrigin(pageURL),
		Title:  stringVal(res.StructuredContent, "title"),
	}, nil
}

func (s *Session) Snapshot(ctx context.Context, opts ports.BrowserSnapshotOpts) (ports.BrowserSnapshot, error) {
	if err := s.checkOpen(); err != nil {
		return ports.BrowserSnapshot{}, err
	}

	ctx, span := s.backend.tracer.Start(ctx, "cloudmcp.snapshot",
		trace.WithAttributes(attribute.String("browser.backend", string(s.kind))),
	)
	defer span.End()

	if s.cdp != nil {
		return s.cdpSnapshot(ctx)
	}

	args := s.baseArgs()
	if opts.MaxNodes > 0 {
		args["max_nodes"] = opts.MaxNodes
	}
	if opts.IncludeHidden {
		args["include_hidden"] = true
	}

	res, err := s.mcp.CallTool(ctx, "browser_snapshot", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "snapshot failed")
		return ports.BrowserSnapshot{}, err
	}
	if err := s.handleChallenge(ctx, "browser_snapshot", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return ports.BrowserSnapshot{}, err
	}

	s.updateSessionMeta(res.StructuredContent)
	nodes := parseBrowserNodes(res.StructuredContent)
	nodes = ports.MaskSensitiveBrowserNodes(nodes)
	if opts.MaxNodes > 0 && len(nodes) > opts.MaxNodes {
		nodes = nodes[:opts.MaxNodes]
	}

	s.recordSensitiveRefs(nodes)
	s.markTainted(ctx, "browser_snapshot")
	s.backend.recordMetric(ctx, "ok")

	s.mu.Lock()
	pageURL := s.currentURL
	pageTitle := s.currentTitle
	s.mu.Unlock()
	if u := stringVal(res.StructuredContent, "url"); u != "" {
		pageURL = u
	}
	if t := stringVal(res.StructuredContent, "title"); t != "" {
		pageTitle = t
	}

	return ports.BrowserSnapshot{
		Page: ports.BrowserPageInfo{
			URL:    pageURL,
			Origin: extractOrigin(pageURL),
			Title:  pageTitle,
		},
		BackendKind: s.kind,
		Tier:        ports.BrowserTierCloudStealth,
		Nodes:       nodes,
		CapturedAt:  s.backend.now(),
		Tainted:     true,
	}, nil
}

func (s *Session) recordSensitiveRefs(nodes []ports.BrowserNode) {
	refs := make(map[string]struct{})
	var walk func([]ports.BrowserNode)
	walk = func(ns []ports.BrowserNode) {
		for _, n := range ns {
			if n.Sensitive || ports.IsSensitiveBrowserNode(n) {
				if n.Ref != "" {
					refs[n.Ref] = struct{}{}
				}
			}
			if len(n.Children) > 0 {
				walk(n.Children)
			}
		}
	}
	walk(nodes)

	s.mu.Lock()
	s.sensitiveRefs = refs
	s.mu.Unlock()
}

func (s *Session) isSensitiveRef(ref string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.sensitiveRefs[strings.TrimSpace(ref)]
	return ok
}

func (s *Session) Click(ctx context.Context, ref string, opts ports.BrowserClickOpts) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if strings.TrimSpace(ref) == "" {
		return fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}
	if s.cdp != nil {
		return s.cdpClick(ctx, ref)
	}

	args := s.baseArgs()
	args["ref"] = strings.TrimSpace(ref)
	if opts.Button != "" {
		args["button"] = opts.Button
	}
	if opts.DoubleClick {
		args["double_click"] = true
	}

	res, err := s.mcp.CallTool(ctx, "browser_click", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	if err := s.handleChallenge(ctx, "browser_click", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return err
	}
	s.updateSessionMeta(res.StructuredContent)
	s.markTainted(ctx, "browser_click")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) Type(ctx context.Context, ref string, text string, opts ports.BrowserTypeOpts) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if strings.TrimSpace(ref) == "" {
		return fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}

	// Register secret input in the session scrubber so even a misbehaving remote
	// provider echoing typed values in an error message can never leak secrets.
	if opts.Secret || s.isSensitiveRef(ref) {
		s.scrubber.Add(text)
	}

	if s.cdp != nil {
		return s.cdpType(ctx, ref, text)
	}

	args := s.baseArgs()
	args["ref"] = strings.TrimSpace(ref)
	args["text"] = text
	if opts.ClearFirst {
		args["clear_first"] = true
	}
	if opts.Submit {
		args["submit"] = true
	}
	if opts.Secret {
		args["secret"] = true
	}

	res, err := s.mcp.CallTool(ctx, "browser_type", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	if err := s.handleChallenge(ctx, "browser_type", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return err
	}
	s.updateSessionMeta(res.StructuredContent)
	s.markTainted(ctx, "browser_type")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) Select(ctx context.Context, ref string, values []string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if strings.TrimSpace(ref) == "" {
		return fmt.Errorf("%w: ref is required", ports.ErrInvalidInput)
	}
	if s.cdp != nil {
		return s.cdpSelect(ctx, ref, values)
	}

	args := s.baseArgs()
	args["ref"] = strings.TrimSpace(ref)
	if len(values) > 0 {
		args["value"] = values[0]
		args["values"] = values
	}
	res, err := s.mcp.CallTool(ctx, "browser_select", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	if err := s.handleChallenge(ctx, "browser_select", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return err
	}
	s.updateSessionMeta(res.StructuredContent)
	s.markTainted(ctx, "browser_select")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) Press(ctx context.Context, key string) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return fmt.Errorf("%w: key is required", ports.ErrInvalidInput)
	}
	if s.cdp != nil {
		return s.cdpPress(ctx, key)
	}

	args := s.baseArgs()
	args["key"] = strings.TrimSpace(key)
	res, err := s.mcp.CallTool(ctx, "browser_press", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	if err := s.handleChallenge(ctx, "browser_press", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return err
	}
	s.updateSessionMeta(res.StructuredContent)
	s.markTainted(ctx, "browser_press")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) Extract(ctx context.Context, req ports.BrowserExtractRequest) (ports.BrowserExtractResult, error) {
	if err := s.checkOpen(); err != nil {
		return ports.BrowserExtractResult{}, err
	}
	if s.cdp != nil {
		return s.cdpExtract(ctx)
	}

	args := s.baseArgs()
	if req.Ref != "" {
		args["ref"] = strings.TrimSpace(req.Ref)
	}
	if req.Mode != "" {
		args["mode"] = strings.TrimSpace(req.Mode)
	}
	res, err := s.mcp.CallTool(ctx, "browser_extract", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return ports.BrowserExtractResult{}, err
	}
	if err := s.handleChallenge(ctx, "browser_extract", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return ports.BrowserExtractResult{}, err
	}

	s.updateSessionMeta(res.StructuredContent)
	s.markTainted(ctx, "browser_extract")
	s.backend.recordMetric(ctx, "ok")

	text := stringVal(res.StructuredContent, "text")
	if text == "" {
		for _, item := range res.Content {
			if item.Type == "text" && item.Text != "" {
				text = item.Text
				break
			}
		}
	}
	s.mu.Lock()
	pageURL := s.currentURL
	pageTitle := s.currentTitle
	s.mu.Unlock()
	return ports.BrowserExtractResult{
		Page: ports.BrowserPageInfo{
			URL:    pageURL,
			Origin: extractOrigin(pageURL),
			Title:  pageTitle,
		},
		Text:    text,
		Tainted: true,
	}, nil
}

func (s *Session) Screenshot(ctx context.Context, opts ports.BrowserScreenshotOpts) (ports.BrowserScreenshot, error) {
	if err := s.checkOpen(); err != nil {
		return ports.BrowserScreenshot{}, err
	}
	if s.screenshotMode == ports.BrowserScreenshotDisabled {
		return ports.BrowserScreenshot{}, ports.ErrScreenshotDisabled
	}
	if s.cdp != nil {
		return s.cdpScreenshot(ctx)
	}

	args := s.baseArgs()
	if opts.FullPage {
		args["full_page"] = true
	}
	if opts.Ref != "" {
		args["ref"] = strings.TrimSpace(opts.Ref)
	}
	if opts.Format != "" {
		args["format"] = strings.TrimSpace(opts.Format)
	}

	res, err := s.mcp.CallTool(ctx, "browser_screenshot", args)
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return ports.BrowserScreenshot{}, err
	}
	if err := s.handleChallenge(ctx, "browser_screenshot", res.StructuredContent); err != nil {
		s.backend.recordMetric(ctx, "challenge")
		return ports.BrowserScreenshot{}, err
	}

	var imgBytes []byte
	mimeType := stringVal(res.StructuredContent, "mime_type")
	for _, item := range res.Content {
		if item.Type == "image" && item.Data != "" {
			decoded, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(item.Data))
			if decErr != nil {
				return ports.BrowserScreenshot{}, &ProviderError{
					BackendKind: s.kind,
					Operation:   "browser_screenshot",
					Message:     "invalid base64 screenshot image data",
					Err:         ports.ErrBackendUnavailable,
				}
			}
			imgBytes = decoded
			if item.MimeType != "" {
				mimeType = item.MimeType
			}
			break
		}
	}
	if mimeType == "" {
		mimeType = "image/png"
	}

	s.updateSessionMeta(res.StructuredContent)
	s.markTainted(ctx, "browser_screenshot")
	s.backend.recordMetric(ctx, "ok")

	return ports.BrowserScreenshot{
		MIMEType: mimeType,
		Data:     imgBytes,
		Tainted:  true,
	}, nil
}

func (s *Session) Wait(ctx context.Context, opts ports.BrowserWaitOpts) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	waitDur := opts.Timeout
	if waitDur <= 0 {
		waitDur = 50 * time.Millisecond
	}
	if opts.Text == "" && opts.Ref == "" && opts.Selector == "" {
		timer := time.NewTimer(min(waitDur, 250*time.Millisecond))
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}

	deadline := time.Now().Add(waitDur)
	for {
		snap, err := s.Snapshot(ctx, ports.BrowserSnapshotOpts{})
		if err != nil {
			return err
		}
		if opts.Ref == "" && opts.Text == "" {
			return nil
		}
		if matchesWaitCondition(snap.Nodes, opts.Ref, opts.Text) {
			return nil
		}
		if time.Now().After(deadline) {
			return context.DeadlineExceeded
		}
		timer := time.NewTimer(50 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func matchesWaitCondition(nodes []ports.BrowserNode, wantRef, wantText string) bool {
	wantRef = strings.TrimSpace(wantRef)
	wantText = strings.ToLower(strings.TrimSpace(wantText))
	var walk func([]ports.BrowserNode) bool
	walk = func(ns []ports.BrowserNode) bool {
		for _, n := range ns {
			if wantRef != "" && n.Ref == wantRef {
				return true
			}
			if wantText != "" && strings.Contains(strings.ToLower(n.Name+" "+n.Value), wantText) {
				return true
			}
			if len(n.Children) > 0 && walk(n.Children) {
				return true
			}
		}
		return false
	}
	return walk(nodes)
}

func (s *Session) Tabs(_ context.Context) ([]ports.BrowserTab, error) {
	if err := s.checkOpen(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	u := s.currentURL
	t := s.currentTitle
	sid := s.remoteSessionID
	s.mu.Unlock()
	if sid == "" {
		sid = s.id
	}
	return []ports.BrowserTab{
		{
			ID:     sid,
			URL:    u,
			Origin: extractOrigin(u),
			Title:  t,
			Active: true,
		},
	}, nil
}

func (s *Session) Upload(_ context.Context, _ ports.BrowserUploadRequest) error {
	if err := s.checkOpen(); err != nil {
		return err
	}
	return fmt.Errorf("%w: remote cloud browser file upload is not supported", ports.ErrInvalidInput)
}

func (s *Session) Download(_ context.Context, _ ports.BrowserDownloadRequest) (ports.BrowserDownloadResult, error) {
	if err := s.checkOpen(); err != nil {
		return ports.BrowserDownloadResult{}, err
	}
	return ports.BrowserDownloadResult{}, fmt.Errorf("%w: remote cloud browser file download is not supported", ports.ErrInvalidInput)
}

// LiveView mints or retrieves a short-lived signed Live View handoff URL for
// human sign-in takeover without exposing provider API keys or logging tokens.
func (s *Session) LiveView(ctx context.Context) (ports.LiveViewHandoff, error) {
	if err := s.checkOpen(); err != nil {
		return ports.LiveViewHandoff{}, err
	}
	ctx, span := s.backend.tracer.Start(ctx, "cloudmcp.live_view",
		trace.WithAttributes(attribute.String("browser.backend", string(s.kind))),
	)
	defer span.End()

	if s.cdp != nil {
		return ports.LiveViewHandoff{
			Mode:            ports.LiveViewModeBoxScreencast,
			BackendKind:     s.kind,
			RemoteSessionID: s.RemoteSessionID(),
			RemoteContextID: s.RemoteContextID(),
		}, nil
	}

	tool := liveViewToolName(s.kind)
	res, err := s.mcp.CallTool(ctx, tool, s.baseArgs())
	if err != nil {
		// Generic custom-mcp-browser endpoints (such as remote Playwright MCP)
		// may not expose a Live View tool.
		if s.kind == ports.BrowserBackendCustomMCP && errors.Is(err, ports.ErrNotFound) {
			s.mu.Lock()
			cached := s.liveView
			sid := s.remoteSessionID
			cid := s.remoteContextID
			s.mu.Unlock()
			if cached.Mode == ports.LiveViewModeProviderLiveView && cached.URL != "" {
				return cached, nil
			}
			return ports.LiveViewHandoff{
				Mode:            ports.LiveViewModeBoxScreencast,
				BackendKind:     s.kind,
				RemoteSessionID: sid,
				RemoteContextID: cid,
			}, nil
		}
		s.backend.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "live_view failed")
		return ports.LiveViewHandoff{}, err
	}

	s.updateSessionMeta(res.StructuredContent)
	s.mu.Lock()
	sid := s.remoteSessionID
	cid := s.remoteContextID
	cached := s.liveView
	s.mu.Unlock()

	if lv, ok := extractLiveViewHandoff(res.StructuredContent, s.kind, sid, cid); ok {
		s.backend.recordMetric(ctx, "ok")
		// Intentionally log only non-sensitive metadata (NEVER log lv.URL).
		s.backend.logger.InfoContext(ctx, "cloudmcp.session.live_view_issued",
			slog.String("backend_kind", string(s.kind)),
			slog.String("session_id", s.id),
			slog.String("handoff_mode", string(lv.Mode)),
			slog.Bool("has_expiry", !lv.ExpiresAt.IsZero()),
		)
		return lv, nil
	}
	if cached.Mode == ports.LiveViewModeProviderLiveView && cached.URL != "" {
		s.backend.recordMetric(ctx, "ok")
		return cached, nil
	}
	return ports.LiveViewHandoff{
		Mode:            ports.LiveViewModeBoxScreencast,
		BackendKind:     s.kind,
		RemoteSessionID: sid,
		RemoteContextID: cid,
	}, nil
}

// Close releases the remote browser session idempotently and zeroes in-memory secrets.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	remoteSID := s.remoteSessionID
	mcpClient := s.mcp
	cdpClient := s.cdp
	s.mu.Unlock()

	defer func() {
		s.creds.zero()
		s.scrubber.Zero()
		if s.backend != nil {
			s.backend.unregisterSession(s.id)
		}
	}()

	if cdpClient != nil {
		return cdpClient.Close()
	}
	if mcpClient != nil && s.backend != nil {
		s.backend.cleanupRemoteSession(context.Background(), mcpClient, remoteSID)
	}
	return nil
}

// --- Remote CDP helper methods (custom-mcp-browser ws/wss escape hatch) ---

func (s *Session) cdpNavigate(ctx context.Context, rawURL string) (ports.BrowserPageInfo, error) {
	if _, err := s.cdp.Call(ctx, "Page.navigate", map[string]any{"url": rawURL}); err != nil {
		s.backend.recordMetric(ctx, "error")
		return ports.BrowserPageInfo{}, err
	}
	s.mu.Lock()
	s.currentURL = rawURL
	s.mu.Unlock()
	s.markTainted(ctx, "browser_navigate")
	s.backend.recordMetric(ctx, "ok")
	return ports.BrowserPageInfo{URL: rawURL, Title: s.currentTitle}, nil
}

func (s *Session) cdpSnapshot(ctx context.Context) (ports.BrowserSnapshot, error) {
	raw, err := s.cdp.Call(ctx, "Accessibility.getFullAXTree", map[string]any{})
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return ports.BrowserSnapshot{}, err
	}
	var payload struct {
		Nodes []struct {
			NodeID string `json:"nodeId"`
			Role   struct {
				Value string `json:"value"`
			} `json:"role"`
			Name struct {
				Value string `json:"value"`
			} `json:"name"`
			Value struct {
				Value string `json:"value"`
			} `json:"value"`
		} `json:"nodes"`
	}
	_ = json.Unmarshal(raw, &payload)
	nodes := make([]ports.BrowserNode, 0, len(payload.Nodes))
	for i, n := range payload.Nodes {
		ref := n.NodeID
		if ref == "" {
			ref = fmt.Sprintf("e%d", i+1)
		}
		bn := ports.BrowserNode{
			Ref:   ref,
			Role:  n.Role.Value,
			Name:  n.Name.Value,
			Value: n.Value.Value,
		}
		bn.Sensitive = ports.IsSensitiveBrowserNode(bn)
		nodes = append(nodes, bn)
	}
	nodes = ports.MaskSensitiveBrowserNodes(nodes)
	s.recordSensitiveRefs(nodes)
	s.markTainted(ctx, "browser_snapshot")
	s.backend.recordMetric(ctx, "ok")

	s.mu.Lock()
	u := s.currentURL
	t := s.currentTitle
	s.mu.Unlock()
	return ports.BrowserSnapshot{
		Page: ports.BrowserPageInfo{
			URL:    u,
			Origin: extractOrigin(u),
			Title:  t,
		},
		BackendKind: s.kind,
		Tier:        ports.BrowserTierCloudStealth,
		Nodes:       nodes,
		CapturedAt:  s.backend.now(),
		Tainted:     true,
	}, nil
}

func (s *Session) cdpClick(ctx context.Context, ref string) error {
	_, err := s.cdp.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression": fmt.Sprintf("window.__hugoClick && window.__hugoClick(%q)", ref),
	})
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	s.markTainted(ctx, "browser_click")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) cdpType(ctx context.Context, ref, text string) error {
	_, err := s.cdp.Call(ctx, "Input.insertText", map[string]any{
		"ref":  ref,
		"text": text,
	})
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	s.markTainted(ctx, "browser_type")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) cdpSelect(ctx context.Context, ref string, values []string) error {
	_, err := s.cdp.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression": fmt.Sprintf("window.__hugoSelect && window.__hugoSelect(%q, %q)", ref, strings.Join(values, ",")),
	})
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	s.markTainted(ctx, "browser_select")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) cdpPress(ctx context.Context, key string) error {
	_, err := s.cdp.Call(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyDown",
		"key":  key,
	})
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return err
	}
	s.markTainted(ctx, "browser_press")
	s.backend.recordMetric(ctx, "ok")
	return nil
}

func (s *Session) cdpExtract(ctx context.Context) (ports.BrowserExtractResult, error) {
	raw, err := s.cdp.Call(ctx, "Runtime.evaluate", map[string]any{
		"expression":    "document.body ? document.body.innerText : ''",
		"returnByValue": true,
	})
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return ports.BrowserExtractResult{}, err
	}
	var payload struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	_ = json.Unmarshal(raw, &payload)
	s.markTainted(ctx, "browser_extract")
	s.backend.recordMetric(ctx, "ok")
	return ports.BrowserExtractResult{
		Text:    payload.Result.Value,
		Tainted: true,
	}, nil
}

func (s *Session) cdpScreenshot(ctx context.Context) (ports.BrowserScreenshot, error) {
	raw, err := s.cdp.Call(ctx, "Page.captureScreenshot", map[string]any{"format": "png"})
	if err != nil {
		s.backend.recordMetric(ctx, "error")
		return ports.BrowserScreenshot{}, err
	}
	var payload struct {
		Data string `json:"data"`
	}
	if uErr := json.Unmarshal(raw, &payload); uErr != nil {
		return ports.BrowserScreenshot{}, ports.ErrBackendUnavailable
	}
	img, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(payload.Data))
	if decErr != nil {
		return ports.BrowserScreenshot{}, ports.ErrBackendUnavailable
	}
	s.markTainted(ctx, "browser_screenshot")
	s.backend.recordMetric(ctx, "ok")
	return ports.BrowserScreenshot{
		MIMEType: "image/png",
		Data:     img,
		Tainted:  true,
	}, nil
}

func extractOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

// --- Structured payload decoding helpers ---

func stringVal(m map[string]any, keys ...string) string {
	if m == nil {
		return ""
	}
	for _, k := range keys {
		if raw, ok := m[k]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func boolVal(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	return ok && b
}

func extractLiveViewHandoff(
	data map[string]any,
	kind ports.BrowserBackendKind,
	remoteSessionID string,
	remoteContextID string,
) (ports.LiveViewHandoff, bool) {
	if data == nil {
		return ports.LiveViewHandoff{}, false
	}
	lvURL := stringVal(data, "live_view_url", "liveViewUrl", "debuggerFullscreenUrl", "url_live_view")
	if lvURL == "" {
		return ports.LiveViewHandoff{}, false
	}
	parsed, err := url.Parse(lvURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return ports.LiveViewHandoff{}, false
	}

	mode := ports.LiveViewModeProviderLiveView
	if rawMode := stringVal(data, "handoff_mode"); rawMode != "" {
		candidate := ports.LiveViewHandoffMode(rawMode)
		if candidate.Valid() {
			mode = candidate
		}
	}

	var expiresAt time.Time
	if rawExp := stringVal(data, "live_view_expires_at", "expires_at"); rawExp != "" {
		if t, err := time.Parse(time.RFC3339Nano, rawExp); err == nil {
			expiresAt = t.UTC()
		} else if t, err := time.Parse(time.RFC3339, rawExp); err == nil {
			expiresAt = t.UTC()
		}
	}

	return ports.LiveViewHandoff{
		Mode:            mode,
		URL:             lvURL,
		ExpiresAt:       expiresAt,
		BackendKind:     kind,
		RemoteSessionID: remoteSessionID,
		RemoteContextID: remoteContextID,
	}, true
}

func parseBrowserNodes(data map[string]any) []ports.BrowserNode {
	if data == nil {
		return nil
	}
	rawNodes, ok := data["nodes"]
	if !ok || rawNodes == nil {
		return nil
	}
	encoded, err := json.Marshal(rawNodes)
	if err != nil {
		return nil
	}
	var nodes []ports.BrowserNode
	if err := json.Unmarshal(encoded, &nodes); err != nil {
		return nil
	}
	return nodes
}
