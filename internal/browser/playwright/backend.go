// Package playwright implements HUGO's Tier 1 stateless accessibility-tree-first
// Playwright MCP adapter (`playwright-mcp`) and Tier 2 OS-isolated per-bot
// persistent profile Playwright MCP adapter (`playwright-persistent-mcp`)
// behind `ports.BrowserBackend` and `ports.BrowserSession` (CR-007, D-045, D-048).
package playwright

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DefaultMaxScreenshots caps on-demand screenshots per session (DESIGN.md §10.4, D-045).
	DefaultMaxScreenshots = 3

	playwrightLogEvent = "brw.cap_brw_playwright"
	defaultServiceName = "hugod"
)

var (
	// ErrScreenshotLimitExceeded is returned when a session exceeds the on-demand
	// screenshot budget (default 3 images in context).
	ErrScreenshotLimitExceeded = errors.New("playwright: on-demand screenshot limit exceeded")
)

// TaintRecorder records untrusted browser read observations into a run's taint
// tracker (*internal/policy/taint.Tracker satisfies this interface directly).
type TaintRecorder interface {
	RecordToolResult(ctx context.Context, obs taint.ToolObservation) (bool, error)
}

// DialParams carries transport-neutral parameters passed to a SessionDialer.
type DialParams struct {
	Kind        ports.BrowserBackendKind
	Mode        string // "stateless" | "persistent"
	EndpointURL string
	ProfileID   string
	ProfileDir  string
	Headless    bool
	AccountID   string
	BotID       string
	RunID       string
}

// DialMeta captures optional remote session/context metadata discovered during
// MCP initialize handshake.
type DialMeta struct {
	RemoteSessionID string
	RemoteContextID string
}

// SessionDialer opens a live ports.MCPSession for a browser session.
// Callers and tests can inject a custom dialer (for example pkg/ports/mcp/fake)
// while production uses the built-in Streamable-HTTP and stdio MCP clients.
type SessionDialer func(ctx context.Context, params DialParams) (ports.MCPSession, DialMeta, error)

// Config configures a Playwright MCP BrowserBackend (Tier 1 stateless or Tier 2 persistent).
type Config struct {
	// EndpointURL targets a Streamable-HTTP Playwright MCP endpoint (for example
	// /fake/browser-mcp/playwright). When empty and SessionDialer is nil, stdio
	// transport is used via Command / BROWSER_PLAYWRIGHT_MCP_CMD.
	EndpointURL string

	// Headers carries optional HTTP headers sent on Streamable-HTTP MCP requests.
	// Header values are never logged.
	Headers map[string]string

	// HTTPClient overrides the *http.Client used by Streamable-HTTP transport.
	HTTPClient *http.Client

	// Command overrides BROWSER_PLAYWRIGHT_MCP_CMD for stdio launches.
	Command string

	// ExtraArgs appends additional CLI arguments when launching @playwright/mcp over stdio.
	ExtraArgs []string

	// Headless controls whether stdio launches pass --headless.
	// Nil defaults to true for stateless mode and true when DISPLAY is empty for persistent mode.
	Headless *bool

	// CommandFactory overrides *exec.Cmd creation for deterministic stdio tests.
	CommandFactory StdioCommandFunc

	// SessionDialer overrides transport dialing (for example with pkg/ports/mcp/fake).
	SessionDialer SessionDialer

	// ProfileRootDir confines all Tier 2 playwright-persistent-mcp 0700 profile directories.
	// Defaults to ~/.hugo/browser/profiles when empty.
	ProfileRootDir string

	// MaxScreenshots bounds on-demand screenshots per session (0 defaults to DefaultMaxScreenshots = 3;
	// negative disables the cap).
	MaxScreenshots int

	// Enabled controls whether Open accepts requests. Nil defaults to true.
	Enabled *bool

	// Clock overrides time.Now (defaults to ports.RealClock{}).
	Clock ports.Clock

	// Logger overrides the structured HUGO telemetry logger (defaults to discard).
	Logger *slog.Logger

	// Meter overrides the OpenTelemetry meter used for hugo.tool.calls.
	Meter metric.Meter

	// Taint optionally records sticky untrusted browser taint on every page read.
	Taint TaintRecorder
}

// Backend implements ports.BrowserBackend for `playwright-mcp` (Tier 1 stateless,
// accessibility-tree-first, zero cross-run cookie leakage) and
// `playwright-persistent-mcp` (Tier 2 OS-isolated 0700 per-bot persistent profile).
type Backend struct {
	kind           ports.BrowserBackendKind
	endpointURL    string
	headers        map[string]string
	httpClient     *http.Client
	command        string
	extraArgs      []string
	headless       bool
	commandFactory StdioCommandFunc
	dialer         SessionDialer
	profileRootDir string
	maxScreenshots int
	clock          ports.Clock
	logger         *slog.Logger
	tracer         trace.Tracer
	toolCalls      telemetry.Int64Counter
	taint          TaintRecorder
	locker         *profileLocker

	seq atomic.Int64

	mu       sync.RWMutex
	enabled  bool
	closed   bool
	sessions map[string]*Session
}

var _ ports.BrowserBackend = (*Backend)(nil)

// NewStatelessBackend constructs a Tier 1 `playwright-mcp` backend.
func NewStatelessBackend(cfg Config) (*Backend, error) {
	return NewBackend(ports.BrowserBackendPlaywrightMCP, cfg)
}

// NewPersistentBackend constructs a Tier 2 `playwright-persistent-mcp` backend.
func NewPersistentBackend(cfg Config) (*Backend, error) {
	return NewBackend(ports.BrowserBackendPlaywrightPersistentMCP, cfg)
}

// NewBackend constructs a Playwright MCP BrowserBackend for kind
// (`playwright-mcp` or `playwright-persistent-mcp`).
func NewBackend(kind ports.BrowserBackendKind, cfg Config) (*Backend, error) {
	if kind != ports.BrowserBackendPlaywrightMCP && kind != ports.BrowserBackendPlaywrightPersistentMCP {
		return nil, fmt.Errorf("%w: unsupported playwright backend kind %q", ports.ErrInvalidInput, kind)
	}

	profileRoot := strings.TrimSpace(cfg.ProfileRootDir)
	if kind == ports.BrowserBackendPlaywrightPersistentMCP && profileRoot == "" {
		var err error
		profileRoot, err = defaultProfileRootDir()
		if err != nil {
			return nil, err
		}
	}

	enabled := true
	if cfg.Enabled != nil {
		enabled = *cfg.Enabled
	}

	headless := true
	if cfg.Headless != nil {
		headless = *cfg.Headless
	} else if kind == ports.BrowserBackendPlaywrightPersistentMCP && strings.TrimSpace(os.Getenv("DISPLAY")) != "" {
		headless = false
	}

	maxShots := cfg.MaxScreenshots
	if maxShots == 0 {
		maxShots = DefaultMaxScreenshots
	}

	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}

	logger := cfg.Logger
	if logger == nil {
		logger = telemetry.NewLogger(
			defaultServiceName,
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}

	meter := cfg.Meter
	if meter == nil {
		meter = otel.Meter("hugo.browser.playwright")
	}
	toolCalls, _ := telemetry.NewToolCalls(meter)

	headers := make(map[string]string, len(cfg.Headers))
	for k, v := range cfg.Headers {
		headers[k] = v
	}

	return &Backend{
		kind:           kind,
		endpointURL:    strings.TrimSpace(cfg.EndpointURL),
		headers:        headers,
		httpClient:     cfg.HTTPClient,
		command:        strings.TrimSpace(cfg.Command),
		extraArgs:      append([]string(nil), cfg.ExtraArgs...),
		headless:       headless,
		commandFactory: cfg.CommandFactory,
		dialer:         cfg.SessionDialer,
		profileRootDir: profileRoot,
		maxScreenshots: maxShots,
		clock:          clk,
		logger:         logger,
		tracer:         otel.Tracer("hugo.browser.playwright"),
		toolCalls:      toolCalls,
		taint:          cfg.Taint,
		locker:         newProfileLocker(),
		enabled:        enabled,
		sessions:       make(map[string]*Session),
	}, nil
}

// Kind implements ports.BrowserBackend.
func (b *Backend) Kind() ports.BrowserBackendKind {
	return b.kind
}

// Capabilities implements ports.BrowserBackend.
func (b *Backend) Capabilities() ports.BrowserBackendCapabilities {
	if b.kind == ports.BrowserBackendPlaywrightPersistentMCP {
		return ports.BrowserBackendCapabilities{
			Kind:               ports.BrowserBackendPlaywrightPersistentMCP,
			Tier:               ports.BrowserTierLocalPortal,
			SupportedRunsOn:    []ports.BrowserRunsOn{ports.BrowserRunsOnHost},
			AccessibilityTree:  true,
			PersistentContext:  true,
			StickyProxy:        false,
			StealthProfile:     false,
			SupportsLiveView:   true,
			DefaultHandoffMode: ports.LiveViewModeLocalHostWindow,
			RequiresLocalOptIn: false,
			LoopbackOnly:       false,
		}
	}
	return ports.BrowserBackendCapabilities{
		Kind:               ports.BrowserBackendPlaywrightMCP,
		Tier:               ports.BrowserTierStateless,
		SupportedRunsOn:    []ports.BrowserRunsOn{ports.BrowserRunsOnHost, ports.BrowserRunsOnComputer},
		AccessibilityTree:  true,
		PersistentContext:  false,
		StickyProxy:        false,
		StealthProfile:     false,
		SupportsLiveView:   true,
		DefaultHandoffMode: ports.LiveViewModeBoxScreencast,
		RequiresLocalOptIn: false,
		LoopbackOnly:       false,
	}
}

// SetEnabled toggles whether the backend accepts new Open calls.
func (b *Backend) SetEnabled(enabled bool) {
	b.mu.Lock()
	b.enabled = enabled
	b.mu.Unlock()
}

// Health implements ports.BrowserBackend without mutating active sessions.
func (b *Backend) Health(ctx context.Context) (ports.BrowserBackendHealth, error) {
	if err := ctx.Err(); err != nil {
		return ports.BrowserBackendHealth{}, err
	}
	ctx, span := b.tracer.Start(ctx, "browser.playwright.health",
		trace.WithAttributes(attribute.String("backend_kind", string(b.kind))),
	)
	defer span.End()

	b.mu.RLock()
	closed := b.closed
	enabled := b.enabled
	b.mu.RUnlock()

	now := b.clock.Now().UTC()
	if closed {
		return ports.BrowserBackendHealth{
			Kind:      b.kind,
			State:     ports.BrowserHealthUnhealthy,
			CheckedAt: now,
			Message:   "backend closed",
		}, nil
	}
	if !enabled {
		return ports.BrowserBackendHealth{
			Kind:      b.kind,
			State:     ports.BrowserHealthDisabled,
			CheckedAt: now,
			Message:   "backend disabled",
		}, nil
	}

	start := time.Now()
	var probeErr error
	switch {
	case b.dialer != nil:
		probeErr = nil
	case b.endpointURL != "":
		probeErr = ProbeHTTP(ctx, b.endpointURL, b.headers, b.httpClient)
	case b.commandFactory != nil:
		probeErr = nil
	default:
		_, _, probeErr = ResolvePlaywrightCommand(b.command)
	}
	latencyMS := time.Since(start).Milliseconds()

	if probeErr != nil {
		span.RecordError(probeErr)
		span.SetStatus(codes.Error, "health probe failed")
		return ports.BrowserBackendHealth{
			Kind:      b.kind,
			State:     ports.BrowserHealthUnhealthy,
			LatencyMS: latencyMS,
			CheckedAt: now,
			Message:   telemetry.ScrubString(probeErr.Error(), false),
		}, nil
	}

	return ports.BrowserBackendHealth{
		Kind:      b.kind,
		State:     ports.BrowserHealthHealthy,
		LatencyMS: latencyMS,
		CheckedAt: now,
		Message:   "healthy",
	}, nil
}

// Open implements ports.BrowserBackend.
// Tier 1 (`playwright-mcp`) always creates a fresh ephemeral stateless context
// with zero cross-run cookie leakage.
// Tier 2 (`playwright-persistent-mcp`) provisions and exclusively locks a
// confined 0700 per-bot/per-account user-data-dir profile.
func (b *Backend) Open(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ctx, span := b.tracer.Start(ctx, "browser.playwright.open",
		trace.WithAttributes(attribute.String("backend_kind", string(b.kind))),
	)
	defer span.End()

	b.mu.RLock()
	closed := b.closed
	enabled := b.enabled
	b.mu.RUnlock()

	if closed {
		b.recordToolMetric(ctx, "error")
		return nil, ports.ErrBackendUnavailable
	}
	if !enabled {
		b.recordToolMetric(ctx, "disabled")
		return nil, ports.ErrBrowserBackendDisabled
	}

	if strings.TrimSpace(req.SiteOrigin) != "" && ports.IsSensitiveBrowserURL(req.SiteOrigin) {
		b.recordToolMetric(ctx, "blocked")
		return nil, ports.ErrSiteBlocked
	}
	if req.ScreenshotMode != "" && !req.ScreenshotMode.Valid() {
		b.recordToolMetric(ctx, "error")
		return nil, fmt.Errorf("%w: invalid screenshot_mode %q", ports.ErrInvalidInput, req.ScreenshotMode)
	}
	if strings.TrimSpace(req.RemoteContextID) != "" {
		if _, err := ValidateProfileID(req.RemoteContextID); err != nil {
			b.recordToolMetric(ctx, "error")
			return nil, fmt.Errorf("playwright: invalid remote_context_id: %w", err)
		}
	}

	sessID := fmt.Sprintf("pw-%s-%d", b.kind, b.seq.Add(1))
	mode := "stateless"
	var (
		profileID  string
		profileDir string
		lockedDir  string
	)

	if b.kind == ports.BrowserBackendPlaywrightPersistentMCP {
		mode = "persistent"
		var err error
		profileID, profileDir, err = ResolveProfileDir(b.profileRootDir, req.AccountID, req.BotID, req.ProfileDir)
		if err != nil {
			b.recordToolMetric(ctx, "error")
			span.RecordError(err)
			span.SetStatus(codes.Error, "profile resolution failed")
			return nil, err
		}
		if strings.TrimSpace(req.RemoteContextID) != "" {
			profileID = strings.TrimSpace(req.RemoteContextID)
		}
		if err := ProvisionProfileDir(b.profileRootDir, profileDir); err != nil {
			b.recordToolMetric(ctx, "error")
			span.RecordError(err)
			span.SetStatus(codes.Error, "profile provisioning failed")
			return nil, err
		}
		if err := b.locker.Acquire(profileDir, sessID); err != nil {
			b.recordToolMetric(ctx, "conflict")
			span.RecordError(err)
			span.SetStatus(codes.Error, "profile lock failed")
			return nil, err
		}
		lockedDir = profileDir
	}

	endpoint := strings.TrimSpace(req.EndpointURL)
	if endpoint == "" {
		endpoint = b.endpointURL
	}

	dialParams := DialParams{
		Kind:        b.kind,
		Mode:        mode,
		EndpointURL: endpoint,
		ProfileID:   profileID,
		ProfileDir:  profileDir,
		Headless:    b.headless,
		AccountID:   strings.TrimSpace(req.AccountID),
		BotID:       strings.TrimSpace(req.BotID),
		RunID:       strings.TrimSpace(req.RunID),
	}

	mcpSess, meta, err := b.dialSession(ctx, dialParams)
	if err != nil {
		if lockedDir != "" {
			b.locker.Release(lockedDir, sessID)
		}
		b.recordToolMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "dial failed")
		return nil, err
	}

	screenshotMode := req.ScreenshotMode
	if screenshotMode == "" {
		screenshotMode = ports.BrowserScreenshotOnDemand
	}

	remoteSessionID := meta.RemoteSessionID
	if remoteSessionID == "" {
		remoteSessionID = sessID
	}
	remoteContextID := ""
	if b.kind == ports.BrowserBackendPlaywrightPersistentMCP {
		remoteContextID = meta.RemoteContextID
		if remoteContextID == "" {
			remoteContextID = profileID
		}
	}

	sessCtx, sessCancel := context.WithCancel(context.Background())
	sess := &Session{
		id:              sessID,
		backend:         b,
		kind:            b.kind,
		accountID:       strings.TrimSpace(req.AccountID),
		botID:           strings.TrimSpace(req.BotID),
		runID:           strings.TrimSpace(req.RunID),
		remoteSessionID: remoteSessionID,
		remoteContextID: remoteContextID,
		profileID:       profileID,
		profileDir:      profileDir,
		snapshotFirst:   true,
		screenshotMode:  screenshotMode,
		maxScreenshots:  b.maxScreenshots,
		mcp:             mcpSess,
		clock:           b.clock,
		logger:          b.logger,
		tracer:          b.tracer,
		taint:           b.taint,
		sessCtx:         sessCtx,
		sessCancel:      sessCancel,
		sensitiveRefs:   make(map[string]struct{}),
		advertisedTools: make(map[string]struct{}),
		handoffMode:     b.kind.DefaultHandoffMode(),
		page: ports.BrowserPageInfo{
			URL:   "about:blank",
			Title: "New Tab",
			TabID: "tab-1",
		},
	}

	// Best-effort tool catalog discovery so the adapter can adapt seamlessly
	// between @playwright/mcp and hugo-fakes tool name variants.
	if tools, listErr := mcpSess.Tools(ctx); listErr == nil {
		for _, tool := range tools {
			sess.advertisedTools[tool.Name] = struct{}{}
		}
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = sess.Close()
		b.recordToolMetric(ctx, "error")
		return nil, ports.ErrBackendUnavailable
	}
	b.sessions[sessID] = sess
	b.mu.Unlock()

	b.recordToolMetric(ctx, "ok")
	b.logger.InfoContext(ctx, playwrightLogEvent,
		slog.String("account_id", sess.accountID),
		slog.String("bot_id", sess.botID),
		slog.String("run_id", sess.runID),
		slog.String("backend_kind", string(b.kind)),
		slog.String("mode", mode),
		slog.String("outcome", "opened"),
	)

	return sess, nil
}

// Close implements ports.BrowserBackend, terminating all active sessions cleanly
// and is idempotent.
func (b *Backend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	active := make([]*Session, 0, len(b.sessions))
	for _, s := range b.sessions {
		active = append(active, s)
	}
	b.sessions = make(map[string]*Session)
	b.mu.Unlock()

	var firstErr error
	for _, s := range active {
		if err := s.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (b *Backend) unregisterSession(sessID, profileDir string) {
	b.mu.Lock()
	delete(b.sessions, sessID)
	b.mu.Unlock()

	if profileDir != "" {
		b.locker.Release(profileDir, sessID)
	}
}

func (b *Backend) dialSession(ctx context.Context, params DialParams) (ports.MCPSession, DialMeta, error) {
	if b.dialer != nil {
		return b.dialer(ctx, params)
	}
	if params.EndpointURL != "" {
		return DialHTTP(ctx, HTTPMCPConfig{
			EndpointURL: params.EndpointURL,
			Mode:        params.Mode,
			ProfileID:   params.ProfileID,
			Headers:     b.headers,
			HTTPClient:  b.httpClient,
		})
	}
	return DialStdio(ctx, StdioMCPConfig{
		Command:        b.command,
		ExtraArgs:      b.extraArgs,
		Mode:           params.Mode,
		ProfileID:      params.ProfileID,
		ProfileDir:     params.ProfileDir,
		Headless:       params.Headless,
		CommandFactory: b.commandFactory,
	})
}

func (b *Backend) recordToolMetric(ctx context.Context, outcome string) {
	b.toolCalls.Add(ctx, 1,
		attribute.String("tool_class", string(b.kind)),
		attribute.String("outcome", outcome),
	)
}
