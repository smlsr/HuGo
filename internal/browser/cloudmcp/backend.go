package cloudmcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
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
	tracerName            = "github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	defaultRequestTimeout = 30 * time.Second
	defaultCloseTimeout   = 3 * time.Second
)

// Config configures a Tier 3 managed cloud stealth Browser MCP adapter
// (browserbase-mcp, kernel-mcp, or custom-mcp-browser).
type Config struct {
	// Kind selects the adapter identity:
	//   - ports.BrowserBackendBrowserbaseMCP
	//   - ports.BrowserBackendKernelMCP
	//   - ports.BrowserBackendCustomMCP
	Kind ports.BrowserBackendKind

	// EndpointURL is the remote Streamable-HTTP MCP endpoint (https://...) or,
	// for custom-mcp-browser, an optional authenticated remote CDP WebSocket URL
	// (wss://... or ws://... in private test mode).
	EndpointURL string

	// GatewayURL optionally overrides EndpointURL when RunsOn is gateway.
	GatewayURL string

	// RunsOn specifies the execution tier (gateway or cloud). Defaults to gateway.
	RunsOn ports.BrowserRunsOn

	// DelegateAuthToGateway indicates MCP-GATEWAY injects provider credentials
	// server-side when RunsOn == gateway, so local credential lookup is skipped.
	DelegateAuthToGateway bool

	// CredentialSource selects BYOK, platform_secret, or none. When empty, the
	// adapter infers BYOK if BackendConfigID + BYOK store is wired, else
	// platform_secret if Secrets is wired, else none.
	CredentialSource ports.BrowserCredentialSource

	// SecretRef overrides the default ports.Secrets reference for platform_secret
	// mode (defaults to env:BROWSERBASE_API_KEY / env:KERNEL_API_KEY).
	SecretRef string

	// ProjectID is the non-secret Browserbase project identifier.
	ProjectID string

	// ProjectIDSecretRef overrides the optional ports.Secrets reference for
	// Browserbase project ID (defaults to env:BROWSERBASE_PROJECT_ID).
	ProjectIDSecretRef string

	// BackendConfigID identifies the browser_backends row for BYOK credential lookup.
	BackendConfigID string

	// AccountID sets the default tenant account ID when ctx does not carry one.
	AccountID string

	// BackendConfigRepo fetches encrypted BYOK blobs (browser_backends.secret_enc).
	BackendConfigRepo ports.BrowserBackendConfigRepo

	// BYOKCipher decrypts encrypted BYOK blobs in memory via KMS envelope AAD.
	BYOKCipher EnvelopeOpener

	// BYOKPlaintext optionally supplies a direct GetSecretPlaintext source (such as
	// *browserbackends.BackendConfigRepo) instead of BackendConfigRepo + BYOKCipher.
	BYOKPlaintext BYOKPlaintextGetter

	// Secrets resolves org/platform secrets (ports.Secrets).
	Secrets ports.Secrets

	// AuthHeaderName and AuthScheme customize authentication header formatting
	// for custom-mcp-browser (defaults to "Authorization" + "Bearer").
	AuthHeaderName string
	AuthScheme     string

	// ExtraHeaders attaches optional non-secret headers (e.g. routing hints).
	ExtraHeaders map[string]string

	// DefaultStickyProxy, DefaultProxyCountry, DefaultProxyRegion, and
	// StealthProfile supply default Tier 3 stealth session settings.
	// Note: CAPTCHA solving is ALWAYS disabled (solve_captchas=false).
	DefaultStickyProxy  bool
	DefaultProxyCountry string
	DefaultProxyRegion  string
	StealthProfile      string

	// ContextStore persists remote_context_id across sessions per (account, bot, origin).
	// Defaults to an in-memory ContextStore when nil.
	ContextStore ContextStore

	// TaintTracker records untrusted browser read observations for policy enforcement.
	// Defaults to a fresh taint.Tracker when nil.
	TaintTracker *taint.Tracker

	// RequestTimeout bounds individual remote MCP/CDP operations. Defaults to 30s.
	RequestTimeout time.Duration

	// CloseTimeout bounds cleanup RPCs on session Close or context cancellation.
	// Defaults to 3s.
	CloseTimeout time.Duration

	// AllowPrivateEndpoints permits loopback/private endpoints and plaintext
	// http:// or ws:// schemes strictly for local tests and hugo-fakes doubles.
	// Must remain false in production so SSRF protection fails closed.
	AllowPrivateEndpoints bool

	// Resolver overrides DNS lookup for SSRF enforcement and deterministic tests.
	Resolver Resolver

	// Logger emits structured logs with secrets and Live View tokens scrubbed.
	Logger *slog.Logger

	// Meter records hugo.tool.calls counters when provided (defaults to global meter).
	Meter metric.Meter

	// Tracer emits OTel spans when provided (defaults to global tracer).
	Tracer trace.Tracer

	// Clock overrides time.Now for deterministic tests.
	Clock ports.Clock
}

// LogValue redacts sensitive or unnecessary fields if Config is ever logged.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("kind", string(c.Kind)),
		slog.String("runs_on", string(c.RunsOn)),
		slog.String("credential_source", string(c.CredentialSource)),
		slog.Bool("allow_private_endpoints", c.AllowPrivateEndpoints),
	)
}

// Backend implements ports.BrowserBackend for Tier 3 cloud stealth providers
// (browserbase-mcp, kernel-mcp, and custom-mcp-browser).
type Backend struct {
	cfg          Config
	endpointURL  string
	endpoint     *url.URL
	httpClient   *http.Client
	contextStore ContextStore
	taintTracker *taint.Tracker
	logger       *slog.Logger
	tracer       trace.Tracer
	toolCalls    telemetry.Int64Counter
	clock        ports.Clock

	mu       sync.Mutex
	closed   bool
	sessions map[string]*Session
}

var _ ports.BrowserBackend = (*Backend)(nil)

// NewBrowserbase creates a Browserbase Tier 3 cloud stealth BrowserBackend.
func NewBrowserbase(cfg Config) (*Backend, error) {
	cfg.Kind = ports.BrowserBackendBrowserbaseMCP
	return New(cfg)
}

// NewKernel creates a Kernel Tier 3 cloud stealth BrowserBackend.
func NewKernel(cfg Config) (*Backend, error) {
	cfg.Kind = ports.BrowserBackendKernelMCP
	return New(cfg)
}

// NewCustomMCP creates a custom-mcp-browser generic remote MCP / CDP BrowserBackend.
func NewCustomMCP(cfg Config) (*Backend, error) {
	cfg.Kind = ports.BrowserBackendCustomMCP
	return New(cfg)
}

// New validates cfg and initializes a Tier 3 cloud stealth BrowserBackend.
func New(cfg Config) (*Backend, error) {
	switch cfg.Kind {
	case ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP, ports.BrowserBackendCustomMCP:
	default:
		return nil, fmt.Errorf("%w: unsupported cloudmcp backend kind %q", ports.ErrInvalidInput, cfg.Kind)
	}

	if cfg.RunsOn == "" {
		cfg.RunsOn = cfg.Kind.DefaultRunsOn()
	}
	if cfg.RunsOn != ports.BrowserRunsOnGateway && cfg.RunsOn != ports.BrowserRunsOnCloud {
		return nil, fmt.Errorf("%w: cloudmcp backend %s only supports gateway or cloud runs_on (got %q)", ports.ErrInvalidInput, cfg.Kind, cfg.RunsOn)
	}

	rawEndpoint := strings.TrimSpace(cfg.EndpointURL)
	if cfg.RunsOn == ports.BrowserRunsOnGateway && strings.TrimSpace(cfg.GatewayURL) != "" {
		rawEndpoint = strings.TrimSpace(cfg.GatewayURL)
	}
	parsedEndpoint, err := ValidateEndpointURL(rawEndpoint, cfg.AllowPrivateEndpoints)
	if err != nil {
		return nil, err
	}
	scheme := strings.ToLower(parsedEndpoint.Scheme)
	if (scheme == "ws" || scheme == "wss") && cfg.Kind != ports.BrowserBackendCustomMCP {
		return nil, fmt.Errorf("%w: %s requires http/https Streamable-HTTP MCP endpoint", ports.ErrInvalidInput, cfg.Kind)
	}

	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = defaultRequestTimeout
	}
	if cfg.CloseTimeout <= 0 {
		cfg.CloseTimeout = defaultCloseTimeout
	}
	if cfg.ContextStore == nil {
		cfg.ContextStore = NewMemoryContextStore()
	}
	if cfg.TaintTracker == nil {
		cfg.TaintTracker = taint.New()
	}
	if cfg.Logger == nil {
		cfg.Logger = telemetry.NewLogger("hugo-cloudmcp",
			telemetry.WithLogOutput(io.Discard),
			telemetry.WithDisableOTelLogBridge(),
		)
	}
	if cfg.Tracer == nil {
		cfg.Tracer = otel.Tracer(tracerName)
	}
	meter := cfg.Meter
	if meter == nil {
		meter = otel.Meter(tracerName)
	}
	toolCalls, err := telemetry.NewToolCalls(meter)
	if err != nil {
		return nil, fmt.Errorf("cloudmcp: register hugo.tool.calls counter: %w", err)
	}

	return &Backend{
		cfg:          cfg,
		endpointURL:  parsedEndpoint.String(),
		endpoint:     parsedEndpoint,
		httpClient:   NewSafeHTTPClient(cfg.RequestTimeout, cfg.AllowPrivateEndpoints, cfg.Resolver),
		contextStore: cfg.ContextStore,
		taintTracker: cfg.TaintTracker,
		logger:       cfg.Logger,
		tracer:       cfg.Tracer,
		toolCalls:    toolCalls,
		clock:        cfg.Clock,
		sessions:     make(map[string]*Session),
	}, nil
}

// Kind returns the backend kind identifier.
func (b *Backend) Kind() ports.BrowserBackendKind {
	return b.cfg.Kind
}

// TaintTracker returns the backend's taint tracker so callers can inspect or
// share untrusted browser taint state with policy enforcement.
func (b *Backend) TaintTracker() *taint.Tracker {
	return b.taintTracker
}

// Capabilities reports the Tier 3 cloud stealth capability matrix.
func (b *Backend) Capabilities() ports.BrowserBackendCapabilities {
	isCustom := b.cfg.Kind == ports.BrowserBackendCustomMCP
	return ports.BrowserBackendCapabilities{
		Kind:               b.cfg.Kind,
		Tier:               ports.BrowserTierCloudStealth,
		SupportedRunsOn:    []ports.BrowserRunsOn{ports.BrowserRunsOnGateway, ports.BrowserRunsOnCloud},
		AccessibilityTree:  true,
		PersistentContext:  true,
		StickyProxy:        true,
		StealthProfile:     !isCustom,
		SupportsLiveView:   true,
		DefaultHandoffMode: ports.LiveViewModeProviderLiveView,
	}
}

func (b *Backend) now() time.Time {
	if b.clock != nil {
		return b.clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (b *Backend) recordMetric(ctx context.Context, outcome string) {
	b.toolCalls.Add(ctx, 1,
		attribute.String("tool_class", "browser"),
		attribute.String("backend", string(b.cfg.Kind)),
		attribute.String("outcome", outcome),
	)
}

func (b *Backend) effectiveAccountID(ctx context.Context, reqAccountID string) string {
	if id := strings.TrimSpace(reqAccountID); id != "" {
		return id
	}
	if ctxID, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxID) != "" {
		return strings.TrimSpace(ctxID)
	}
	return strings.TrimSpace(b.cfg.AccountID)
}

// Open establishes a managed remote browser session, transmitting sticky proxy,
// stealth profile (solve_captchas=false), and persistent remote context config.
func (b *Backend) Open(ctx context.Context, req ports.BrowserOpenRequest) (ports.BrowserSession, error) {
	ctx, span := b.tracer.Start(ctx, "cloudmcp.open",
		trace.WithAttributes(
			attribute.String("browser.backend", string(b.cfg.Kind)),
			attribute.String("browser.runs_on", string(b.cfg.RunsOn)),
			attribute.Bool("browser.persistent_context", req.PersistentContext),
			attribute.Bool("browser.sticky_proxy", req.StickyProxy || b.cfg.DefaultStickyProxy),
		),
	)
	defer span.End()

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		b.recordMetric(ctx, "error")
		return nil, ports.ErrBrowserBackendDisabled
	}
	b.mu.Unlock()

	if err := ctx.Err(); err != nil {
		b.recordMetric(ctx, "error")
		return nil, err
	}

	if strings.TrimSpace(req.SiteOrigin) != "" {
		if err := ValidateNavigationURL(req.SiteOrigin); err != nil {
			b.recordMetric(ctx, "blocked")
			span.RecordError(err)
			span.SetStatus(codes.Error, "site blocked")
			return nil, err
		}
	}

	// Re-validate endpoint URL at session open time to ensure fail-closed SSRF defense.
	if _, err := ValidateEndpointURL(b.endpointURL, b.cfg.AllowPrivateEndpoints); err != nil {
		b.recordMetric(ctx, "blocked")
		span.RecordError(err)
		span.SetStatus(codes.Error, "ssrf blocked")
		return nil, err
	}

	accountID := b.effectiveAccountID(ctx, req.AccountID)
	scrubber := NewSecretScrubber()
	creds, err := b.resolveCredentials(ctx, accountID, scrubber)
	if err != nil {
		scrubber.Zero()
		b.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "credentials unavailable")
		b.logger.WarnContext(ctx, "cloudmcp.open.credentials_failed",
			slog.String("backend_kind", string(b.cfg.Kind)),
			slog.String("account_id", accountID),
			slog.String("bot_id", req.BotID),
			slog.String("error", scrubber.Scrub(err.Error())),
		)
		return nil, err
	}

	// Resolve persistent remote_context_id for (accountID, botID, siteOrigin).
	remoteContextID := strings.TrimSpace(req.RemoteContextID)
	if remoteContextID == "" && req.PersistentContext && strings.TrimSpace(req.BotID) != "" && strings.TrimSpace(req.SiteOrigin) != "" {
		if cached, cErr := b.contextStore.GetContext(ctx, accountID, req.BotID, req.SiteOrigin); cErr == nil && cached != "" {
			remoteContextID = cached
		}
	}

	stickyProxy := req.StickyProxy || b.cfg.DefaultStickyProxy
	proxyCountry := strings.TrimSpace(req.ProxyCountry)
	if proxyCountry == "" {
		proxyCountry = strings.TrimSpace(b.cfg.DefaultProxyCountry)
	}
	proxyRegion := strings.TrimSpace(b.cfg.DefaultProxyRegion)
	screenshotMode := req.ScreenshotMode
	if screenshotMode == "" {
		screenshotMode = ports.BrowserScreenshotOnDemand
	}

	scheme := strings.ToLower(b.endpoint.Scheme)
	if scheme == "ws" || scheme == "wss" {
		return b.openRemoteCDPSession(ctx, span, req, accountID, remoteContextID, screenshotMode, creds, scrubber)
	}

	return b.openStreamableMCPSession(ctx, span, req, accountID, remoteContextID, stickyProxy, proxyCountry, proxyRegion, screenshotMode, creds, scrubber)
}

func (b *Backend) openStreamableMCPSession(
	ctx context.Context,
	span trace.Span,
	req ports.BrowserOpenRequest,
	accountID string,
	remoteContextID string,
	stickyProxy bool,
	proxyCountry string,
	proxyRegion string,
	screenshotMode ports.BrowserScreenshotMode,
	creds resolvedCredentials,
	scrubber *SecretScrubber,
) (ports.BrowserSession, error) {
	client := newMCPClient(b.cfg.Kind, b.endpointURL, b.httpClient, creds, scrubber, b.cfg.ExtraHeaders)

	initParams := map[string]any{
		"bot_id":             strings.TrimSpace(req.BotID),
		"site_origin":        strings.TrimSpace(req.SiteOrigin),
		"sticky_proxy":       stickyProxy,
		"persistent_context": req.PersistentContext,
		"solve_captchas":     false, // HUGO never enables provider CAPTCHA solvers.
	}
	if remoteContextID != "" {
		initParams["context_id"] = remoteContextID
	}
	if proxyCountry != "" {
		initParams["proxy_country"] = proxyCountry
	}
	if proxyRegion != "" {
		initParams["proxy_region"] = proxyRegion
	}

	initRes, headerSessID, err := client.Initialize(ctx, initParams)
	if err != nil {
		creds.zero()
		scrubber.Zero()
		b.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "mcp initialize failed")
		return nil, err
	}

	remoteSessionID := headerSessID
	resolvedContextID := remoteContextID
	var initialLiveView ports.LiveViewHandoff
	challengeRequired := false

	if initRes.Hugo != nil {
		if sid := stringVal(initRes.Hugo, "session_id"); sid != "" {
			remoteSessionID = sid
			client.SetSessionID(sid)
		}
		if req.PersistentContext || remoteContextID != "" {
			if cid := stringVal(initRes.Hugo, "context_id"); cid != "" {
				resolvedContextID = cid
			}
		}
		if lv, ok := extractLiveViewHandoff(initRes.Hugo, b.cfg.Kind, remoteSessionID, resolvedContextID); ok {
			initialLiveView = lv
		}
	}

	// For Browserbase and Kernel, explicitly invoke the provider session creation
	// tool so sticky proxy, stealth profile, and persistent context settings are
	// transmitted and validated end-to-end.
	if createTool := createToolName(b.cfg.Kind); createTool != "" {
		createArgs := map[string]any{
			"bot_id":             strings.TrimSpace(req.BotID),
			"site_origin":        strings.TrimSpace(req.SiteOrigin),
			"sticky_proxy":       stickyProxy,
			"persistent_context": req.PersistentContext,
			"stealth":            true,
			"solve_captchas":     false, // Mandatory HUGO policy invariant.
		}
		if resolvedContextID != "" {
			createArgs["context_id"] = resolvedContextID
		}
		if proxyCountry != "" {
			createArgs["proxy_country"] = proxyCountry
		}
		if proxyRegion != "" {
			createArgs["proxy_region"] = proxyRegion
		}
		if strings.TrimSpace(b.cfg.StealthProfile) != "" {
			createArgs["stealth_profile"] = strings.TrimSpace(b.cfg.StealthProfile)
		}
		if b.cfg.Kind == ports.BrowserBackendBrowserbaseMCP && creds.projectID != "" {
			createArgs["project_id"] = creds.projectID
		}

		res, callErr := client.CallTool(ctx, createTool, createArgs)
		if callErr != nil {
			// Best-effort cleanup of the initialized remote session so no cloud
			// browser minutes leak on error or context cancellation.
			b.cleanupRemoteSession(ctx, client, remoteSessionID)
			creds.zero()
			scrubber.Zero()
			b.recordMetric(ctx, "error")
			span.RecordError(callErr)
			span.SetStatus(codes.Error, "session create failed")
			return nil, callErr
		}
		if res.StructuredContent != nil {
			if sid := stringVal(res.StructuredContent, "session_id"); sid != "" {
				remoteSessionID = sid
				client.SetSessionID(sid)
			}
			if cid := stringVal(res.StructuredContent, "context_id"); cid != "" {
				resolvedContextID = cid
			}
			if boolVal(res.StructuredContent, "challenge_required") {
				challengeRequired = true
			}
			if lv, ok := extractLiveViewHandoff(res.StructuredContent, b.cfg.Kind, remoteSessionID, resolvedContextID); ok {
				initialLiveView = lv
			}
		}
	}

	// If caller cancelled context right as creation finished, immediately close
	// the remote session to prevent leaked cloud browser minutes.
	if err := ctx.Err(); err != nil {
		b.cleanupRemoteSession(ctx, client, remoteSessionID)
		creds.zero()
		scrubber.Zero()
		b.recordMetric(ctx, "error")
		return nil, err
	}

	if req.PersistentContext && resolvedContextID != "" && strings.TrimSpace(req.BotID) != "" && strings.TrimSpace(req.SiteOrigin) != "" {
		_ = b.contextStore.PutContext(ctx, accountID, req.BotID, req.SiteOrigin, resolvedContextID)
	}

	sessID := newLocalSessionID(b.cfg.Kind)
	sess := &Session{
		id:                sessID,
		backend:           b,
		kind:              b.cfg.Kind,
		accountID:         accountID,
		botID:             strings.TrimSpace(req.BotID),
		runID:             strings.TrimSpace(req.RunID),
		siteOrigin:        strings.TrimSpace(req.SiteOrigin),
		screenshotMode:    screenshotMode,
		remoteSessionID:   remoteSessionID,
		remoteContextID:   resolvedContextID,
		mcp:               client,
		creds:             creds,
		scrubber:          scrubber,
		liveView:          initialLiveView,
		challengeRequired: challengeRequired,
		sensitiveRefs:     make(map[string]struct{}),
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = sess.Close()
		b.recordMetric(ctx, "error")
		return nil, ports.ErrBrowserBackendDisabled
	}
	b.sessions[sessID] = sess
	b.mu.Unlock()

	b.recordMetric(ctx, "ok")
	b.logger.InfoContext(ctx, "cloudmcp.session.opened",
		slog.String("backend_kind", string(b.cfg.Kind)),
		slog.String("account_id", accountID),
		slog.String("bot_id", sess.botID),
		slog.String("run_id", sess.runID),
		slog.String("session_id", sessID),
		slog.Bool("persistent_context", req.PersistentContext),
		slog.Bool("sticky_proxy", stickyProxy),
		slog.Bool("challenge_required", challengeRequired),
	)
	return sess, nil
}

func (b *Backend) openRemoteCDPSession(
	ctx context.Context,
	span trace.Span,
	req ports.BrowserOpenRequest,
	accountID string,
	remoteContextID string,
	screenshotMode ports.BrowserScreenshotMode,
	creds resolvedCredentials,
	scrubber *SecretScrubber,
) (ports.BrowserSession, error) {
	cdp, err := dialRemoteCDP(ctx, b.endpointURL, b.cfg.AllowPrivateEndpoints, b.cfg.Resolver, b.cfg.RequestTimeout, creds, scrubber, b.cfg.ExtraHeaders)
	if err != nil {
		creds.zero()
		scrubber.Zero()
		b.recordMetric(ctx, "error")
		span.RecordError(err)
		span.SetStatus(codes.Error, "remote cdp dial failed")
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		_ = cdp.Close()
		creds.zero()
		scrubber.Zero()
		b.recordMetric(ctx, "error")
		return nil, err
	}

	sessID := newLocalSessionID(b.cfg.Kind)
	sess := &Session{
		id:              sessID,
		backend:         b,
		kind:            b.cfg.Kind,
		accountID:       accountID,
		botID:           strings.TrimSpace(req.BotID),
		runID:           strings.TrimSpace(req.RunID),
		siteOrigin:      strings.TrimSpace(req.SiteOrigin),
		screenshotMode:  screenshotMode,
		remoteSessionID: sessID,
		remoteContextID: remoteContextID,
		cdp:             cdp,
		creds:           creds,
		scrubber:        scrubber,
		sensitiveRefs:   make(map[string]struct{}),
	}

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		_ = sess.Close()
		b.recordMetric(ctx, "error")
		return nil, ports.ErrBrowserBackendDisabled
	}
	b.sessions[sessID] = sess
	b.mu.Unlock()

	b.recordMetric(ctx, "ok")
	return sess, nil
}

func (b *Backend) cleanupRemoteSession(parentCtx context.Context, client *mcpClient, remoteSessionID string) {
	if client == nil {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(parentCtx), b.cfg.CloseTimeout)
	defer cancel()
	if closeTool := closeToolName(b.cfg.Kind); closeTool != "" && remoteSessionID != "" {
		_, _ = client.CallTool(cleanupCtx, closeTool, map[string]any{
			"session_id": remoteSessionID,
		})
	}
	_ = client.DeleteSession(cleanupCtx)
}

func (b *Backend) unregisterSession(id string) {
	b.mu.Lock()
	delete(b.sessions, id)
	b.mu.Unlock()
}

// Health probes endpoint SSRF policy, credential availability, and remote
// MCP/CDP reachability without leaking secret material in the status message.
func (b *Backend) Health(ctx context.Context) (ports.BrowserBackendHealth, error) {
	start := b.now()
	ctx, span := b.tracer.Start(ctx, "cloudmcp.health",
		trace.WithAttributes(attribute.String("browser.backend", string(b.cfg.Kind))),
	)
	defer span.End()

	checkedAt := b.now()
	b.mu.Lock()
	closed := b.closed
	b.mu.Unlock()
	if closed {
		return ports.BrowserBackendHealth{
			Kind:      b.cfg.Kind,
			State:     ports.BrowserHealthUnhealthy,
			Message:   "backend closed",
			CheckedAt: checkedAt,
		}, nil
	}

	if _, err := ValidateEndpointURL(b.endpointURL, b.cfg.AllowPrivateEndpoints); err != nil {
		return ports.BrowserBackendHealth{
			Kind:      b.cfg.Kind,
			State:     ports.BrowserHealthUnhealthy,
			Message:   err.Error(),
			CheckedAt: checkedAt,
		}, nil
	}

	scrubber := NewSecretScrubber()
	defer scrubber.Zero()
	creds, err := b.resolveCredentials(ctx, b.effectiveAccountID(ctx, ""), scrubber)
	if err != nil {
		return ports.BrowserBackendHealth{
			Kind:      b.cfg.Kind,
			State:     ports.BrowserHealthUnhealthy,
			Message:   scrubber.Scrub(err.Error()),
			CheckedAt: checkedAt,
			LatencyMS: b.now().Sub(start).Milliseconds(),
		}, nil
	}
	defer creds.zero()

	scheme := strings.ToLower(b.endpoint.Scheme)
	if scheme == "ws" || scheme == "wss" {
		cdp, dialErr := dialRemoteCDP(ctx, b.endpointURL, b.cfg.AllowPrivateEndpoints, b.cfg.Resolver, b.cfg.RequestTimeout, creds, scrubber, b.cfg.ExtraHeaders)
		latency := b.now().Sub(start).Milliseconds()
		if dialErr != nil {
			state := ports.BrowserHealthUnhealthy
			if errors.Is(dialErr, ErrRateLimited) {
				state = ports.BrowserHealthDegraded
			}
			return ports.BrowserBackendHealth{
				Kind:      b.cfg.Kind,
				State:     state,
				Message:   scrubber.Scrub(dialErr.Error()),
				CheckedAt: b.now(),
				LatencyMS: latency,
			}, nil
		}
		_ = cdp.Close()
		return ports.BrowserBackendHealth{
			Kind:      b.cfg.Kind,
			State:     ports.BrowserHealthHealthy,
			Message:   "remote cdp endpoint reachable",
			CheckedAt: b.now(),
			LatencyMS: latency,
		}, nil
	}

	client := newMCPClient(b.cfg.Kind, b.endpointURL, b.httpClient, creds, scrubber, b.cfg.ExtraHeaders)
	pingErr := client.Ping(ctx)
	latency := b.now().Sub(start).Milliseconds()
	if pingErr != nil {
		state := ports.BrowserHealthUnhealthy
		if errors.Is(pingErr, ErrRateLimited) {
			state = ports.BrowserHealthDegraded
		}
		return ports.BrowserBackendHealth{
			Kind:      b.cfg.Kind,
			State:     state,
			Message:   scrubber.Scrub(pingErr.Error()),
			CheckedAt: b.now(),
			LatencyMS: latency,
		}, nil
	}

	return ports.BrowserBackendHealth{
		Kind:      b.cfg.Kind,
		State:     ports.BrowserHealthHealthy,
		Message:   "ok",
		CheckedAt: b.now(),
		LatencyMS: latency,
	}, nil
}

// Close closes all active sessions and releases idle transport connections.
func (b *Backend) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	active := make([]*Session, 0, len(b.sessions))
	for _, sess := range b.sessions {
		active = append(active, sess)
	}
	clear(b.sessions)
	b.mu.Unlock()

	var firstErr error
	for _, sess := range active {
		if err := sess.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if b.httpClient != nil {
		b.httpClient.CloseIdleConnections()
	}
	return firstErr
}

func createToolName(kind ports.BrowserBackendKind) string {
	switch kind {
	case ports.BrowserBackendBrowserbaseMCP:
		return "browserbase_session_create"
	case ports.BrowserBackendKernelMCP:
		return "kernel_browser_create"
	default:
		return ""
	}
}

func closeToolName(kind ports.BrowserBackendKind) string {
	switch kind {
	case ports.BrowserBackendBrowserbaseMCP:
		return "browserbase_session_close"
	case ports.BrowserBackendKernelMCP:
		return "kernel_browser_delete"
	default:
		return "session_close"
	}
}

func liveViewToolName(kind ports.BrowserBackendKind) string {
	switch kind {
	case ports.BrowserBackendBrowserbaseMCP:
		return "browserbase_live_view"
	case ports.BrowserBackendKernelMCP:
		return "kernel_live_view"
	default:
		return "browser_live_view"
	}
}

func newLocalSessionID(kind ports.BrowserBackendKind) string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return fmt.Sprintf("cloudmcp_%s_%s", strings.ReplaceAll(string(kind), "-", "_"), hex.EncodeToString(raw[:]))
}
