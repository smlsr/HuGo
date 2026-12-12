package mcpgateway

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	gen "github.com/hugo-ai/hugo/api/gen"
	"github.com/hugo-ai/hugo/internal/authz/enforcer"
	"github.com/hugo-ai/hugo/internal/browser/cloudmcp"
	"github.com/hugo-ai/hugo/internal/buildinfo"
	"github.com/hugo-ai/hugo/internal/cloud/app"
	"github.com/hugo-ai/hugo/internal/httpx"
	mcphttp "github.com/hugo-ai/hugo/internal/mcp/http"
	mcpoauth "github.com/hugo-ai/hugo/internal/mcp/oauth"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	"github.com/hugo-ai/hugo/internal/store/browserbackends"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	mcpskills "github.com/hugo-ai/hugo/internal/store/mcp-skills"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ProtocolVersion is the Streamable HTTP MCP protocol version spoken by
	// the Cloud MCP Gateway.
	ProtocolVersion = mcphttp.DefaultProtocolVersion

	// GatewayServerName is advertised in MCP initialize serverInfo.name.
	GatewayServerName = "hugo-mcp-gateway"

	// AuthzObject and AuthzAction match api/openapi/paths/mcpgateway.yaml x-authz.
	AuthzObject = "mcp_gateway"
	AuthzAction = "use"

	// JSON-RPC 2.0 error codes returned inside 200 OK McpGateway envelopes.
	rpcCodeInvalidRequest   = -32600
	rpcCodeMethodNotFound   = -32601
	rpcCodeInvalidParams    = -32602
	rpcCodeInternalError    = -32603
	rpcCodeAuthRequired     = -32001
	rpcCodeUpstreamError    = -32002
	rpcCodeSSRFBlocked      = -32003
	rpcCodeCollisionBlocked = -32004

	maxGatewayRequestBytes = 1 << 20 // 1 MiB
	defaultCallTimeout     = 30 * time.Second
	resourceURIPrefix      = "hugo-gw://"
	byokPurposePrefix      = "browser_backends.secret_enc:"

	headerSessionID = "Mcp-Session-Id"
	headerDeviceID  = "X-Hugo-Device-Id"
	headerBotID     = "X-Hugo-Bot-Id"
)

// SessionDialer opens an upstream ports.MCPSession to a gateway MCP server or
// CR-007 Browser MCP backend using server-side injected headers and an
// SSRF-hardened *http.Client. Tests may supply a custom dialer.
type SessionDialer func(ctx context.Context, cfg registry.ServerConfig, headers map[string]string, client *http.Client) (ports.MCPSession, error)

// GatewayConfig configures the Cloud MCP Gateway.
type GatewayConfig struct {
	ServerRepo         ports.MCPServerRepo[mcpskills.MCPServer]
	Vault              *TokenVault
	BrowserBackendRepo ports.BrowserBackendConfigRepo
	BYOKCipher         cloudmcp.EnvelopeOpener
	BYOKPlaintext      cloudmcp.BYOKPlaintextGetter
	Secrets            ports.Secrets
	Grants             registry.GrantSource
	EndpointPolicy     EndpointPolicy
	Dialer             SessionDialer
	Events             *EventBridge
	Clock              ports.Clock
	Logger             *slog.Logger
	Tracer             trace.Tracer
	ToolCalls          telemetry.Int64Counter
	ServerHealth       telemetry.Int64Gauge
	CallTimeout        time.Duration
	Scrubber           *SecretScrubber
}

type targetKind string

const (
	targetKindMCP     targetKind = "mcp"
	targetKindBrowser targetKind = "browser"
)

type gatewayTarget struct {
	kind           targetKind
	id             string
	accountID      string
	name           string // sanitized namespace prefix (no "__")
	endpointURL    string
	transport      registry.Transport
	version        int64
	timeout        time.Duration
	mcpConfig      *registry.ServerConfig
	browserBackend *ports.BrowserBackendConfig
}

type poolKey struct {
	accountID string
	kind      targetKind
	id        string
}

type pooledSession struct {
	mu           sync.Mutex
	session      ports.MCPSession
	version      int64
	endpoint     string
	authDigest   string
	bearerToken  string
	lastUsedAt   time.Time
	healthyState registry.HealthState
}

// Gateway multiplexes account-level `runs_on: gateway` MCP servers and CR-007
// managed cloud Browser MCP backends behind Streamable HTTP MCP JSON-RPC 2.0.
type Gateway struct {
	serverRepo         ports.MCPServerRepo[mcpskills.MCPServer]
	vault              *TokenVault
	browserBackendRepo ports.BrowserBackendConfigRepo
	byokCipher         cloudmcp.EnvelopeOpener
	byokPlaintext      cloudmcp.BYOKPlaintextGetter
	secrets            ports.Secrets
	grants             registry.GrantSource
	endpointPolicy     EndpointPolicy
	dialer             SessionDialer
	events             *EventBridge
	clock              ports.Clock
	logger             *slog.Logger
	tracer             trace.Tracer
	toolCalls          telemetry.Int64Counter
	serverHealth       telemetry.Int64Gauge
	callTimeout        time.Duration
	scrubber           *SecretScrubber

	poolMu sync.Mutex
	pool   map[poolKey]*pooledSession
	closed bool
}

// NewGateway constructs a Gateway.
func NewGateway(cfg GatewayConfig) *Gateway {
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	tr := cfg.Tracer
	if tr == nil {
		tr = otel.Tracer("github.com/hugo-ai/hugo/internal/cloud/mcpgateway")
	}
	timeout := cfg.CallTimeout
	if timeout <= 0 {
		timeout = defaultCallTimeout
	}
	scrubber := cfg.Scrubber
	if scrubber == nil {
		scrubber = NewSecretScrubber()
	}
	gw := &Gateway{
		serverRepo:         cfg.ServerRepo,
		vault:              cfg.Vault,
		browserBackendRepo: cfg.BrowserBackendRepo,
		byokCipher:         cfg.BYOKCipher,
		byokPlaintext:      cfg.BYOKPlaintext,
		secrets:            cfg.Secrets,
		grants:             cfg.Grants,
		endpointPolicy:     cfg.EndpointPolicy,
		dialer:             cfg.Dialer,
		events:             cfg.Events,
		clock:              clk,
		logger:             cfg.Logger,
		tracer:             tr,
		toolCalls:          cfg.ToolCalls,
		serverHealth:       cfg.ServerHealth,
		callTimeout:        timeout,
		scrubber:           scrubber,
		pool:               make(map[poolKey]*pooledSession),
	}
	if gw.dialer == nil {
		gw.dialer = gw.defaultDial
	}
	return gw
}

// Vault returns the gateway's KMS-backed TokenVault (may be nil if KMS keys
// were not configured).
func (g *Gateway) Vault() *TokenVault {
	if g == nil {
		return nil
	}
	return g.vault
}

// Events returns the gateway's SSE EventBridge (may be nil if not configured).
func (g *Gateway) Events() *EventBridge {
	if g == nil {
		return nil
	}
	return g.events
}

// Close closes all pooled upstream MCP sessions and any active SSE watchers.
func (g *Gateway) Close(ctx context.Context) error {
	if g == nil {
		return nil
	}
	g.poolMu.Lock()
	g.closed = true
	entries := make([]*pooledSession, 0, len(g.pool))
	for k, e := range g.pool {
		entries = append(entries, e)
		delete(g.pool, k)
	}
	g.poolMu.Unlock()

	var firstErr error
	for _, entry := range entries {
		entry.mu.Lock()
		if entry.session != nil {
			if err := entry.session.Close(); err != nil && firstErr == nil {
				firstErr = err
			}
			entry.session = nil
		}
		entry.mu.Unlock()
	}
	if g.events != nil {
		if err := g.events.Close(ctx); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (g *Gateway) defaultDial(ctx context.Context, cfg registry.ServerConfig, headers map[string]string, client *http.Client) (ports.MCPSession, error) {
	opts := []mcphttp.Option{
		mcphttp.WithHTTPClient(client),
		mcphttp.WithHeaders(headers),
		mcphttp.WithTimeout(g.callTimeout),
		mcphttp.WithLogger(g.logger),
		mcphttp.WithTracer(g.tracer),
		mcphttp.WithLogContext(cfg.AccountID, "", ""),
	}
	if g.secrets != nil {
		opts = append(opts, mcphttp.WithSecrets(g.secrets))
	}
	return mcphttp.Connect(ctx, cfg, opts...)
}

// CallContext captures per-request caller context extracted from the
// authenticated HTTP request.
type CallContext struct {
	AccountID string
	DeviceID  string
	BotID     string
	RunID     string
	SessionID string
}

// HandleRPC executes one Streamable HTTP MCP JSON-RPC 2.0 request for the
// authenticated account in cc and returns the generated gen.McpGateway envelope
// (or isNotification=true for 202 Accepted JSON-RPC notifications).
func (g *Gateway) HandleRPC(ctx context.Context, cc CallContext, req gen.McpGatewayRequest) (resp gen.McpGateway, isNotification bool, reqScrubber *SecretScrubber) {
	reqScrubber = NewSecretScrubber()
	method := ""
	if req.Method != nil {
		method = strings.TrimSpace(*req.Method)
	}
	params := map[string]any{}
	if req.Params != nil {
		params = *req.Params
	}

	ctx, span := g.tracer.Start(ctx, "mcpgateway.handle",
		trace.WithAttributes(
			attribute.String("mcp.method", method),
			attribute.String("placement", string(registry.RunsOnGateway)),
		),
	)
	defer span.End()

	acctCtx := ports.WithAccount(ctx, cc.AccountID)

	if cc.BotID == "" {
		if bid, ok := params["bot_id"].(string); ok {
			cc.BotID = strings.TrimSpace(bid)
		}
	}

	// JSON-RPC notifications carry no id and expect HTTP 202 Accepted.
	if req.Id == nil && strings.HasPrefix(method, "notifications/") {
		g.logEvent(acctCtx, slog.LevelInfo, cc.AccountID, cc.BotID, cc.RunID, "notification_accepted",
			slog.String("method", method),
			slog.String("device_id", cc.DeviceID),
		)
		return gen.McpGateway{Jsonrpc: "2.0"}, true, reqScrubber
	}

	switch method {
	case "initialize":
		res := map[string]any{
			"protocolVersion": ProtocolVersion,
			"capabilities": map[string]any{
				"tools":     map[string]any{},
				"resources": map[string]any{},
				"prompts":   map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    GatewayServerName,
				"version": buildinfo.FullVersion(),
			},
		}
		g.logEvent(acctCtx, slog.LevelInfo, cc.AccountID, cc.BotID, cc.RunID, "initialized",
			slog.String("device_id", cc.DeviceID),
		)
		return okRPC(req.Id, res), false, reqScrubber

	case "ping":
		return okRPC(req.Id, map[string]any{}), false, reqScrubber

	case "tools/list":
		out := g.handleToolsList(acctCtx, cc, req.Id, reqScrubber)
		return g.scrubResponse(out, reqScrubber), false, reqScrubber

	case "tools/call":
		out := g.handleToolsCall(acctCtx, cc, req.Id, params, reqScrubber)
		return g.scrubResponse(out, reqScrubber), false, reqScrubber

	case "resources/list":
		out := g.handleResourcesList(acctCtx, cc, req.Id, reqScrubber)
		return g.scrubResponse(out, reqScrubber), false, reqScrubber

	case "resources/read":
		out := g.handleResourcesRead(acctCtx, cc, req.Id, params, reqScrubber)
		return g.scrubResponse(out, reqScrubber), false, reqScrubber

	case "prompts/list":
		out := g.handlePromptsList(acctCtx, cc, req.Id, reqScrubber)
		return g.scrubResponse(out, reqScrubber), false, reqScrubber

	default:
		g.logEvent(acctCtx, slog.LevelWarn, cc.AccountID, cc.BotID, cc.RunID, "method_not_found",
			slog.String("method", method),
			slog.String("device_id", cc.DeviceID),
		)
		return errRPC(req.Id, rpcCodeMethodNotFound, fmt.Sprintf("unsupported MCP method %q", method), nil), false, reqScrubber
	}
}

// ProxyBrowserBackend validates SSRF policy, resolves KMS-decrypted BYOK or
// platform credentials strictly server-side, dials the gateway Browser MCP
// backend, and invokes toolName with args while scrubbing all secrets from
// outputs and errors. Used directly by Go callers and by HandleRPC (`tools/call`).
func (g *Gateway) ProxyBrowserBackend(ctx context.Context, backend ports.BrowserBackendConfig, toolName string, args map[string]any) (*ports.MCPToolResult, error) {
	accountID, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if backend.AccountID != "" && backend.AccountID != accountID {
		return nil, ports.ErrNotFound
	}
	if !backend.Enabled || backend.RunsOn != ports.BrowserRunsOnGateway || !isCloudBrowserKind(backend.Kind) {
		return nil, fmt.Errorf("%w: browser backend is not an enabled gateway cloud browser backend", ports.ErrInvalidInput)
	}
	target := gatewayTargetFromBrowser(accountID, backend)
	reqScrubber := NewSecretScrubber()
	result, err := g.invokeTargetCall(ctx, CallContext{AccountID: accountID}, target, toolName, args, reqScrubber)
	if err != nil {
		return nil, g.scrubError(err, reqScrubber)
	}
	return g.scrubToolResult(result, reqScrubber), nil
}

func (g *Gateway) handleToolsList(ctx context.Context, cc CallContext, id any, reqScrubber *SecretScrubber) gen.McpGateway {
	ctx, span := g.tracer.Start(ctx, "mcpgateway.tools_list")
	defer span.End()

	targets, err := g.listAccountTargets(ctx, cc.AccountID, cc.BotID)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "list_targets_failed")
		return errRPC(id, rpcCodeInternalError, g.scrubText("failed to list gateway servers", reqScrubber), nil)
	}

	tools := make([]map[string]any, 0)
	seen := make(map[string]string) // qualified tool name -> target id
	healthyCount := int64(0)
	unhealthyCount := int64(0)

	for _, target := range targets {
		listed, callErr := withSessionTyped(g, ctx, cc, target, reqScrubber, func(sess ports.MCPSession) ([]ports.MCPTool, error) {
			return sess.Tools(ctx)
		})
		if callErr != nil {
			unhealthyCount++
			outcome := "upstream_error"
			if errors.Is(callErr, ErrSSRFBlocked) {
				outcome = "ssrf_blocked"
			} else if isAuthFailure(callErr) {
				outcome = "auth_required"
			}
			g.logEvent(ctx, slog.LevelWarn, cc.AccountID, cc.BotID, cc.RunID, outcome,
				slog.String("method", "tools/list"),
				slog.String("server_name", target.name),
				slog.String("device_id", cc.DeviceID),
			)
			continue
		}
		healthyCount++
		for _, tool := range listed {
			qualified, qErr := registry.NamespacedToolName(target.name, tool.Name)
			if qErr != nil {
				continue
			}
			if _, exists := seen[qualified]; exists {
				// Deterministic collision refusal: first sorted server wins,
				// never silently overwrite an existing qualified tool name.
				continue
			}
			seen[qualified] = target.id
			entry := map[string]any{
				"name": qualified,
			}
			if tool.Title != "" {
				entry["title"] = g.scrubText(tool.Title, reqScrubber)
			}
			if tool.Description != "" {
				entry["description"] = g.scrubText(tool.Description, reqScrubber)
			}
			if len(tool.InputSchema) > 0 && json.Valid(tool.InputSchema) {
				var schema any
				if err := json.Unmarshal(tool.InputSchema, &schema); err == nil {
					entry["inputSchema"] = reqScrubber.ScrubAny(schema)
				}
			}
			if _, hasSchema := entry["inputSchema"]; !hasSchema {
				entry["inputSchema"] = map[string]any{"type": "object"}
			}
			if tool.Annotations != nil {
				entry["annotations"] = tool.Annotations
			}
			tools = append(tools, entry)
		}
	}

	sort.Slice(tools, func(i, j int) bool {
		ni, _ := tools[i]["name"].(string)
		nj, _ := tools[j]["name"].(string)
		return ni < nj
	})

	g.recordServerHealth(ctx, healthyCount, unhealthyCount)
	g.logEvent(ctx, slog.LevelInfo, cc.AccountID, cc.BotID, cc.RunID, "ok",
		slog.String("method", "tools/list"),
		slog.String("device_id", cc.DeviceID),
		slog.Int("servers", len(targets)),
		slog.Int("tools", len(tools)),
	)
	span.SetStatus(codes.Ok, "ok")
	return okRPC(id, map[string]any{"tools": tools})
}

func (g *Gateway) handleToolsCall(ctx context.Context, cc CallContext, id any, params map[string]any, reqScrubber *SecretScrubber) gen.McpGateway {
	ctx, span := g.tracer.Start(ctx, "mcpgateway.tools_call")
	defer span.End()

	rawName, _ := params["name"].(string)
	rawName = strings.TrimSpace(rawName)
	rawArgs, _ := params["arguments"].(map[string]any)
	if rawArgs == nil {
		rawArgs = map[string]any{}
	}
	explicitServerID, _ := params["server_id"].(string)
	explicitBackendID, _ := params["backend_id"].(string)

	var (
		serverName string
		toolName   string
	)
	if explicitServerID != "" || explicitBackendID != "" {
		toolName = rawName
		if sn, tn, ok := registry.SplitNamespacedToolName(rawName); ok {
			serverName = sn
			toolName = tn
		}
	} else {
		var ok bool
		serverName, toolName, ok = registry.SplitNamespacedToolName(rawName)
		if !ok {
			return errRPC(id, rpcCodeInvalidParams, "tools/call requires a namespaced tool name '<server>__<tool>'", nil)
		}
	}
	if strings.TrimSpace(toolName) == "" {
		return errRPC(id, rpcCodeInvalidParams, "tools/call tool name is required", nil)
	}

	targets, err := g.listAccountTargets(ctx, cc.AccountID, cc.BotID)
	if err != nil {
		return errRPC(id, rpcCodeInternalError, "failed to resolve gateway targets", nil)
	}

	var matched *gatewayTarget
	for i := range targets {
		t := &targets[i]
		if explicitBackendID != "" && t.kind == targetKindBrowser && t.id == strings.TrimSpace(explicitBackendID) {
			matched = t
			break
		}
		if explicitServerID != "" && t.kind == targetKindMCP && t.id == strings.TrimSpace(explicitServerID) {
			matched = t
			break
		}
		if explicitServerID == "" && explicitBackendID == "" && t.name == serverName {
			matched = t
			break
		}
	}
	if matched == nil {
		g.recordToolCall(ctx, "mcp", "not_found")
		g.logEvent(ctx, slog.LevelWarn, cc.AccountID, cc.BotID, cc.RunID, "target_not_found",
			slog.String("method", "tools/call"),
			slog.String("device_id", cc.DeviceID),
		)
		return errRPC(id, rpcCodeInvalidParams, "unknown gateway server or tool", map[string]any{"code": "not_found"})
	}

	toolClass := "mcp"
	if matched.kind == targetKindBrowser {
		toolClass = "browser"
	}

	result, callErr := g.invokeTargetCall(ctx, cc, *matched, toolName, rawArgs, reqScrubber)
	if callErr != nil {
		span.RecordError(g.scrubError(callErr, reqScrubber))
		if errors.Is(callErr, ErrSSRFBlocked) {
			g.recordToolCall(ctx, toolClass, "ssrf_blocked")
			g.logEvent(ctx, slog.LevelWarn, cc.AccountID, cc.BotID, cc.RunID, "ssrf_blocked",
				slog.String("method", "tools/call"),
				slog.String("server_name", matched.name),
				slog.String("device_id", cc.DeviceID),
			)
			span.SetStatus(codes.Error, "ssrf_blocked")
			return errRPC(id, rpcCodeSSRFBlocked, "ssrf blocked: private or metadata endpoint refused", map[string]any{"code": "ssrf_blocked"})
		}
		if isAuthFailure(callErr) {
			g.recordToolCall(ctx, toolClass, "auth_required")
			g.logEvent(ctx, slog.LevelWarn, cc.AccountID, cc.BotID, cc.RunID, "auth_required",
				slog.String("method", "tools/call"),
				slog.String("server_name", matched.name),
				slog.String("device_id", cc.DeviceID),
			)
			span.SetStatus(codes.Error, "auth_required")
			return errRPC(id, rpcCodeAuthRequired, "gateway server authentication required", map[string]any{"code": "auth_required"})
		}
		if errors.Is(callErr, ports.ErrUnknownTool) {
			g.recordToolCall(ctx, toolClass, "unknown_tool")
			return errRPC(id, rpcCodeInvalidParams, "unknown tool on gateway server", map[string]any{"code": "unknown_tool"})
		}
		g.recordToolCall(ctx, toolClass, "error")
		g.logEvent(ctx, slog.LevelWarn, cc.AccountID, cc.BotID, cc.RunID, "upstream_error",
			slog.String("method", "tools/call"),
			slog.String("server_name", matched.name),
			slog.String("device_id", cc.DeviceID),
		)
		span.SetStatus(codes.Error, "upstream_error")
		return errRPC(id, rpcCodeUpstreamError, g.scrubText(callErr.Error(), reqScrubber), map[string]any{"code": "upstream_error"})
	}

	scrubbed := g.scrubToolResult(result, reqScrubber)
	g.recordToolCall(ctx, toolClass, "ok")
	g.logEvent(ctx, slog.LevelInfo, cc.AccountID, cc.BotID, cc.RunID, "ok",
		slog.String("method", "tools/call"),
		slog.String("server_name", matched.name),
		slog.String("tool", toolName),
		slog.String("device_id", cc.DeviceID),
	)
	span.SetStatus(codes.Ok, "ok")
	return okRPC(id, toolResultToMap(scrubbed))
}

func (g *Gateway) handleResourcesList(ctx context.Context, cc CallContext, id any, reqScrubber *SecretScrubber) gen.McpGateway {
	targets, err := g.listAccountTargets(ctx, cc.AccountID, cc.BotID)
	if err != nil {
		return errRPC(id, rpcCodeInternalError, "failed to list gateway servers", nil)
	}
	resources := make([]map[string]any, 0)
	for _, target := range targets {
		items, callErr := withSessionTyped(g, ctx, cc, target, reqScrubber, func(sess ports.MCPSession) ([]ports.MCPResource, error) {
			return sess.Resources(ctx)
		})
		if callErr != nil {
			continue
		}
		for _, res := range items {
			qualifiedName := target.name + registry.NamespaceSeparator + res.Name
			entry := map[string]any{
				"uri":  encodeGatewayResourceURI(target.name, res.URI),
				"name": qualifiedName,
			}
			if res.Title != "" {
				entry["title"] = g.scrubText(res.Title, reqScrubber)
			}
			if res.Description != "" {
				entry["description"] = g.scrubText(res.Description, reqScrubber)
			}
			if res.MIMEType != "" {
				entry["mimeType"] = res.MIMEType
			}
			if res.Size > 0 {
				entry["size"] = res.Size
			}
			resources = append(resources, entry)
		}
	}
	sort.Slice(resources, func(i, j int) bool {
		ui, _ := resources[i]["uri"].(string)
		uj, _ := resources[j]["uri"].(string)
		return ui < uj
	})
	return okRPC(id, map[string]any{"resources": resources})
}

func (g *Gateway) handleResourcesRead(ctx context.Context, cc CallContext, id any, params map[string]any, reqScrubber *SecretScrubber) gen.McpGateway {
	rawURI, _ := params["uri"].(string)
	rawURI = strings.TrimSpace(rawURI)
	if rawURI == "" {
		return errRPC(id, rpcCodeInvalidParams, "resources/read requires uri", nil)
	}
	serverName, upstreamURI, encoded := decodeGatewayResourceURI(rawURI)
	if !encoded {
		if explicitServer, ok := params["server"].(string); ok {
			serverName = strings.TrimSpace(explicitServer)
			upstreamURI = rawURI
		}
	}
	targets, err := g.listAccountTargets(ctx, cc.AccountID, cc.BotID)
	if err != nil {
		return errRPC(id, rpcCodeInternalError, "failed to resolve gateway servers", nil)
	}
	var matched *gatewayTarget
	for i := range targets {
		if serverName != "" && targets[i].name == serverName {
			matched = &targets[i]
			break
		}
	}
	if matched == nil {
		return errRPC(id, rpcCodeInvalidParams, "unknown gateway resource", map[string]any{"code": "not_found"})
	}
	contents, callErr := withSessionTyped(g, ctx, cc, *matched, reqScrubber, func(sess ports.MCPSession) ([]ports.MCPResourceContents, error) {
		return sess.ReadResource(ctx, upstreamURI)
	})
	if callErr != nil {
		if errors.Is(callErr, ErrSSRFBlocked) {
			return errRPC(id, rpcCodeSSRFBlocked, "ssrf blocked: private or metadata endpoint refused", map[string]any{"code": "ssrf_blocked"})
		}
		if errors.Is(callErr, ports.ErrUnknownResource) {
			return errRPC(id, rpcCodeInvalidParams, "unknown resource uri", map[string]any{"code": "not_found"})
		}
		return errRPC(id, rpcCodeUpstreamError, g.scrubText(callErr.Error(), reqScrubber), nil)
	}
	outContents := make([]map[string]any, 0, len(contents))
	for _, c := range contents {
		item := map[string]any{
			"uri": encodeGatewayResourceURI(matched.name, c.URI),
		}
		if c.MIMEType != "" {
			item["mimeType"] = c.MIMEType
		}
		if c.Text != "" {
			item["text"] = g.scrubText(c.Text, reqScrubber)
		}
		if len(c.Blob) > 0 {
			item["blob"] = c.Blob
		}
		outContents = append(outContents, item)
	}
	return okRPC(id, map[string]any{"contents": outContents})
}

func (g *Gateway) handlePromptsList(ctx context.Context, cc CallContext, id any, reqScrubber *SecretScrubber) gen.McpGateway {
	targets, err := g.listAccountTargets(ctx, cc.AccountID, cc.BotID)
	if err != nil {
		return errRPC(id, rpcCodeInternalError, "failed to list gateway servers", nil)
	}
	prompts := make([]map[string]any, 0)
	for _, target := range targets {
		items, callErr := withSessionTyped(g, ctx, cc, target, reqScrubber, func(sess ports.MCPSession) ([]ports.MCPPrompt, error) {
			return sess.Prompts(ctx)
		})
		if callErr != nil {
			continue
		}
		for _, p := range items {
			qualified, qErr := registry.NamespacedToolName(target.name, p.Name)
			if qErr != nil {
				continue
			}
			entry := map[string]any{"name": qualified}
			if p.Title != "" {
				entry["title"] = g.scrubText(p.Title, reqScrubber)
			}
			if p.Description != "" {
				entry["description"] = g.scrubText(p.Description, reqScrubber)
			}
			if len(p.Arguments) > 0 {
				entry["arguments"] = p.Arguments
			}
			prompts = append(prompts, entry)
		}
	}
	sort.Slice(prompts, func(i, j int) bool {
		ni, _ := prompts[i]["name"].(string)
		nj, _ := prompts[j]["name"].(string)
		return ni < nj
	})
	return okRPC(id, map[string]any{"prompts": prompts})
}

func (g *Gateway) invokeTargetCall(
	ctx context.Context,
	cc CallContext,
	target gatewayTarget,
	toolName string,
	args map[string]any,
	reqScrubber *SecretScrubber,
) (*ports.MCPToolResult, error) {
	return g.withTargetSession(ctx, cc, target, reqScrubber, func(sess ports.MCPSession) (*ports.MCPToolResult, error) {
		return sess.Call(ctx, toolName, args)
	})
}

// withTargetSession acquires the account-shared pooled session for target,
// injects server-side OAuth or CR-007 Browser MCP credentials, executes fn,
// and on HTTP 401 performs a single-flight OAuth token refresh + reconnect +
// single retry.
func (g *Gateway) withTargetSession(
	ctx context.Context,
	cc CallContext,
	target gatewayTarget,
	reqScrubber *SecretScrubber,
	fn func(ports.MCPSession) (*ports.MCPToolResult, error),
) (*ports.MCPToolResult, error) {
	return withSessionTyped(g, ctx, cc, target, reqScrubber, fn)
}

func withSessionTyped[T any](
	g *Gateway,
	ctx context.Context,
	cc CallContext,
	target gatewayTarget,
	reqScrubber *SecretScrubber,
	fn func(ports.MCPSession) (T, error),
) (T, error) {
	var zero T
	strictCustomBrowser := target.kind == targetKindBrowser &&
		target.browserBackend != nil &&
		target.browserBackend.Kind == ports.BrowserBackendCustomMCP

	if _, _, err := g.endpointPolicy.ValidateURL(cc.AccountID, target.endpointURL, strictCustomBrowser); err != nil {
		return zero, err
	}

	entry, err := g.getOrCreatePoolEntry(poolKey{
		accountID: cc.AccountID,
		kind:      target.kind,
		id:        target.id,
	})
	if err != nil {
		return zero, err
	}

	sess, bearerUsed, err := g.ensureSession(ctx, entry, target, reqScrubber, false, "")
	if err != nil {
		return zero, err
	}

	res, callErr := fn(sess)
	if callErr == nil {
		return res, nil
	}

	// On HTTP 401 for an OAuth gateway server, single-flight refresh the token,
	// rebuild the pooled upstream session, and retry once without prompting
	// another device sign-in.
	if target.kind == targetKindMCP && g.vault != nil && bearerUsed != "" && isAuthFailure(callErr) {
		sess2, _, rErr := g.ensureSession(ctx, entry, target, reqScrubber, true, bearerUsed)
		if rErr != nil {
			return zero, rErr
		}
		return fn(sess2)
	}
	return zero, callErr
}

func (g *Gateway) getOrCreatePoolEntry(key poolKey) (*pooledSession, error) {
	g.poolMu.Lock()
	defer g.poolMu.Unlock()
	if g.closed {
		return nil, ports.ErrMCPSessionClosed
	}
	if entry, ok := g.pool[key]; ok {
		return entry, nil
	}
	entry := &pooledSession{}
	g.pool[key] = entry
	return entry, nil
}

func (g *Gateway) ensureSession(
	ctx context.Context,
	entry *pooledSession,
	target gatewayTarget,
	reqScrubber *SecretScrubber,
	forceRefresh bool,
	rejectedBearer string,
) (ports.MCPSession, string, error) {
	entry.mu.Lock()
	defer entry.mu.Unlock()

	strictCustomBrowser := target.kind == targetKindBrowser &&
		target.browserBackend != nil &&
		target.browserBackend.Kind == ports.BrowserBackendCustomMCP

	_, allowPrivate, err := g.endpointPolicy.ValidateURL(target.accountID, target.endpointURL, strictCustomBrowser)
	if err != nil {
		return nil, "", err
	}

	headers, bearer, err := g.resolveTargetHeaders(ctx, target, reqScrubber, forceRefresh, rejectedBearer)
	if err != nil {
		return nil, "", err
	}
	authDigest := digestHeaders(headers)

	if !forceRefresh &&
		entry.session != nil &&
		entry.version == target.version &&
		entry.endpoint == target.endpointURL &&
		entry.authDigest == authDigest {
		entry.lastUsedAt = g.clock.Now().UTC()
		return entry.session, entry.bearerToken, nil
	}

	if entry.session != nil {
		_ = entry.session.Close()
		entry.session = nil
	}

	timeout := target.timeout
	if timeout <= 0 {
		timeout = g.callTimeout
	}
	httpClient := g.endpointPolicy.HTTPClient(timeout, allowPrivate)

	dialCfg := registry.ServerConfig{
		ID:        target.id,
		AccountID: target.accountID,
		Name:      target.name,
		Transport: target.transport,
		URL:       target.endpointURL,
		RunsOn:    registry.RunsOnGateway,
		Enabled:   true,
		Timeout:   timeout,
		Version:   target.version,
	}
	if dialCfg.Transport == "" {
		dialCfg.Transport = registry.TransportStreamableHTTP
	}

	sess, dialErr := g.dialer(ctx, dialCfg, headers, httpClient)
	if dialErr != nil {
		// If initial connect failed with 401 and we have an OAuth token in the vault,
		// try one single-flight refresh before failing.
		if !forceRefresh && target.kind == targetKindMCP && g.vault != nil && bearer != "" && isAuthFailure(dialErr) {
			headers2, bearer2, rErr := g.resolveTargetHeaders(ctx, target, reqScrubber, true, bearer)
			if rErr != nil {
				return nil, "", rErr
			}
			sess2, dialErr2 := g.dialer(ctx, dialCfg, headers2, httpClient)
			if dialErr2 != nil {
				return nil, "", g.scrubError(dialErr2, reqScrubber)
			}
			entry.session = sess2
			entry.version = target.version
			entry.endpoint = target.endpointURL
			entry.authDigest = digestHeaders(headers2)
			entry.bearerToken = bearer2
			entry.lastUsedAt = g.clock.Now().UTC()
			entry.healthyState = registry.HealthHealthy
			return sess2, bearer2, nil
		}
		entry.healthyState = registry.HealthUnhealthy
		return nil, "", g.scrubError(dialErr, reqScrubber)
	}

	entry.session = sess
	entry.version = target.version
	entry.endpoint = target.endpointURL
	entry.authDigest = authDigest
	entry.bearerToken = bearer
	entry.lastUsedAt = g.clock.Now().UTC()
	entry.healthyState = registry.HealthHealthy
	return sess, bearer, nil
}

func (g *Gateway) resolveTargetHeaders(
	ctx context.Context,
	target gatewayTarget,
	reqScrubber *SecretScrubber,
	forceRefresh bool,
	rejectedBearer string,
) (map[string]string, string, error) {
	switch target.kind {
	case targetKindMCP:
		return g.resolveMCPHeaders(ctx, target, reqScrubber, forceRefresh, rejectedBearer)
	case targetKindBrowser:
		hdrs, err := g.resolveBrowserBackendHeaders(ctx, target, reqScrubber)
		return hdrs, "", err
	default:
		return nil, "", fmt.Errorf("%w: unsupported gateway target kind", ports.ErrInvalidInput)
	}
}

func (g *Gateway) resolveMCPHeaders(
	ctx context.Context,
	target gatewayTarget,
	reqScrubber *SecretScrubber,
	forceRefresh bool,
	rejectedBearer string,
) (map[string]string, string, error) {
	headers := make(map[string]string)
	if target.mcpConfig != nil && len(target.mcpConfig.Headers) > 0 {
		for k, v := range target.mcpConfig.Headers {
			key := strings.TrimSpace(k)
			val := strings.TrimSpace(v)
			if key == "" || val == "" {
				continue
			}
			if isSecretRefValue(val) && g.secrets != nil {
				resolved, err := g.secrets.Get(ctx, val)
				if err != nil {
					return nil, "", fmt.Errorf("mcpgateway: resolve server header secret failed: %w", mcphttp.ErrAuthRequired)
				}
				val = strings.TrimSpace(resolved)
				g.registerSecret(reqScrubber, val)
			}
			headers[key] = val
		}
	}

	var bearer string
	if g.vault != nil {
		req := mcpoauth.TokenRequest{
			AccountID:  target.accountID,
			ServerID:   target.id,
			ServerName: target.name,
			Placement:  registry.RunsOnGateway,
		}
		var (
			tok *mcpoauth.StoredToken
			err error
		)
		if forceRefresh {
			tok, err = g.vault.ForceRefresh(ctx, req, rejectedBearer)
		} else {
			tok, err = g.vault.EnsureValidToken(ctx, req)
		}
		if err == nil && tok != nil && strings.TrimSpace(tok.AccessToken) != "" {
			bearer = tok.AccessToken
			g.registerSecret(reqScrubber, bearer)
			g.registerSecret(reqScrubber, tok.RefreshToken)
			g.registerSecret(reqScrubber, tok.ClientSecret)
			headers["Authorization"] = "Bearer " + bearer
		} else if err != nil && !errors.Is(err, ErrTokenNotFound) {
			return nil, "", err
		}
	}
	return headers, bearer, nil
}

// resolveBrowserBackendHeaders decrypts tenant BYOK ciphertext (via KMS
// EnvelopeOpener / BYOKPlaintextGetter) or loads platform secrets from
// ports.Secrets strictly server-side and returns the provider auth headers.
func (g *Gateway) resolveBrowserBackendHeaders(
	ctx context.Context,
	target gatewayTarget,
	reqScrubber *SecretScrubber,
) (map[string]string, error) {
	if target.browserBackend == nil {
		return nil, fmt.Errorf("%w: missing browser backend config", ports.ErrInvalidInput)
	}
	b := *target.browserBackend
	source := b.CredentialSource
	if source == "" {
		if b.HasSecret && (g.byokPlaintext != nil || (g.browserBackendRepo != nil && g.byokCipher != nil)) {
			source = ports.BrowserCredentialBYOK
		} else if g.secrets != nil {
			source = ports.BrowserCredentialPlatformSecret
		} else {
			source = ports.BrowserCredentialNone
		}
	}

	type parsedCreds struct {
		apiKey         string
		projectID      string
		authHeaderName string
		authScheme     string
		extraHeaders   map[string]string
	}
	var creds parsedCreds
	if pid, ok := b.Config["project_id"].(string); ok {
		creds.projectID = strings.TrimSpace(pid)
	}
	if ah, ok := b.Config["auth_header_name"].(string); ok {
		creds.authHeaderName = strings.TrimSpace(ah)
	}
	if as, ok := b.Config["auth_scheme"].(string); ok {
		creds.authScheme = strings.TrimSpace(as)
	}

	switch source {
	case ports.BrowserCredentialNone:
		// Public or unauthenticated endpoint.
	case ports.BrowserCredentialBYOK:
		var plain []byte
		var err error
		if g.byokPlaintext != nil {
			plain, err = g.byokPlaintext.GetSecretPlaintext(ctx, b.ID)
		} else if g.browserBackendRepo != nil && g.byokCipher != nil {
			ct, getErr := g.browserBackendRepo.GetEncryptedSecret(ctx, b.ID)
			if getErr != nil {
				return nil, fmt.Errorf("%w: load tenant byok ciphertext", cloudmcp.ErrCredentialsUnavailable)
			}
			plain, err = g.byokCipher.Open(ctx, target.accountID, byokPurposePrefix+b.ID, ct)
		} else {
			return nil, fmt.Errorf("%w: tenant byok cipher not configured", cloudmcp.ErrCredentialsUnavailable)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: decrypt tenant byok secret", cloudmcp.ErrCredentialsUnavailable)
		}
		defer zeroBytes(plain)

		trimmed := strings.TrimSpace(string(plain))
		if trimmed == "" {
			return nil, fmt.Errorf("%w: empty tenant byok secret", cloudmcp.ErrCredentialsUnavailable)
		}
		if strings.HasPrefix(trimmed, "{") {
			var payload struct {
				APIKey         string            `json:"api_key"`
				Token          string            `json:"token"`
				ProjectID      string            `json:"project_id"`
				AuthHeaderName string            `json:"auth_header_name"`
				AuthHeader     string            `json:"auth_header"`
				AuthScheme     string            `json:"auth_scheme"`
				Headers        map[string]string `json:"headers"`
			}
			if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
				return nil, fmt.Errorf("%w: malformed tenant byok payload", cloudmcp.ErrCredentialsUnavailable)
			}
			creds.apiKey = strings.TrimSpace(payload.APIKey)
			if creds.apiKey == "" {
				creds.apiKey = strings.TrimSpace(payload.Token)
			}
			if strings.TrimSpace(payload.ProjectID) != "" {
				creds.projectID = strings.TrimSpace(payload.ProjectID)
			}
			if strings.TrimSpace(payload.AuthHeaderName) != "" {
				creds.authHeaderName = strings.TrimSpace(payload.AuthHeaderName)
			} else if strings.TrimSpace(payload.AuthHeader) != "" {
				creds.authHeaderName = strings.TrimSpace(payload.AuthHeader)
			}
			if strings.TrimSpace(payload.AuthScheme) != "" {
				creds.authScheme = strings.TrimSpace(payload.AuthScheme)
			}
			if len(payload.Headers) > 0 {
				creds.extraHeaders = make(map[string]string, len(payload.Headers))
				for k, v := range payload.Headers {
					if strings.TrimSpace(k) != "" && strings.TrimSpace(v) != "" {
						creds.extraHeaders[strings.TrimSpace(k)] = strings.TrimSpace(v)
					}
				}
			}
			if creds.apiKey == "" && len(creds.extraHeaders) == 0 {
				return nil, fmt.Errorf("%w: tenant byok payload contains no credentials", cloudmcp.ErrCredentialsUnavailable)
			}
		} else {
			creds.apiKey = trimmed
		}

	case ports.BrowserCredentialPlatformSecret, ports.BrowserCredentialVaultRef:
		if g.secrets == nil {
			return nil, fmt.Errorf("%w: platform secrets store not configured", cloudmcp.ErrCredentialsUnavailable)
		}
		ref := strings.TrimSpace(b.SecretRef)
		if ref == "" {
			switch b.Kind {
			case ports.BrowserBackendBrowserbaseMCP:
				ref = cloudmcp.DefaultBrowserbaseAPIKeySecretRef
			case ports.BrowserBackendKernelMCP:
				ref = cloudmcp.DefaultKernelAPIKeySecretRef
			}
		}
		if ref != "" {
			val, err := g.secrets.Get(ctx, ref)
			if err != nil || strings.TrimSpace(val) == "" {
				return nil, fmt.Errorf("%w: resolve platform secret", cloudmcp.ErrCredentialsUnavailable)
			}
			creds.apiKey = strings.TrimSpace(val)
		}
		if b.Kind == ports.BrowserBackendBrowserbaseMCP && creds.projectID == "" {
			pidRef := cloudmcp.DefaultBrowserbaseProjectIDSecretRef
			if cfgRef, ok := b.Config["project_id_secret_ref"].(string); ok && strings.TrimSpace(cfgRef) != "" {
				pidRef = strings.TrimSpace(cfgRef)
			}
			if pid, err := g.secrets.Get(ctx, pidRef); err == nil && strings.TrimSpace(pid) != "" {
				creds.projectID = strings.TrimSpace(pid)
			}
		}
	default:
		return nil, fmt.Errorf("%w: unsupported credential_source %q", ports.ErrInvalidInput, source)
	}

	g.registerSecret(reqScrubber, creds.apiKey)
	for _, v := range creds.extraHeaders {
		g.registerSecret(reqScrubber, v)
	}

	headers := make(map[string]string)
	if creds.apiKey != "" {
		switch b.Kind {
		case ports.BrowserBackendBrowserbaseMCP:
			headers["X-BB-API-Key"] = creds.apiKey
			if creds.projectID != "" {
				headers["X-BB-Project-Id"] = creds.projectID
			}
		case ports.BrowserBackendKernelMCP:
			headers["X-Kernel-API-Key"] = creds.apiKey
			headers["Authorization"] = "Bearer " + creds.apiKey
		case ports.BrowserBackendCustomMCP:
			headerName := creds.authHeaderName
			if headerName == "" {
				headerName = "Authorization"
			}
			scheme := creds.authScheme
			if strings.EqualFold(headerName, "Authorization") {
				if scheme == "" {
					scheme = "Bearer"
				}
				if strings.HasPrefix(strings.ToLower(creds.apiKey), strings.ToLower(scheme)+" ") {
					headers[headerName] = creds.apiKey
				} else {
					headers[headerName] = scheme + " " + creds.apiKey
				}
			} else {
				headers[headerName] = creds.apiKey
			}
		}
	}
	for k, v := range creds.extraHeaders {
		headers[k] = v
	}
	return headers, nil
}

// listAccountTargets collects ONLY enabled `runs_on == "gateway"` MCP servers
// and CR-007 cloud Browser MCP backends belonging strictly to accountID.
// Direct-mode servers (`runs_on: host | computer | cloud`) are untouched.
func (g *Gateway) listAccountTargets(ctx context.Context, accountID, botID string) ([]gatewayTarget, error) {
	acctCtx := ports.WithAccount(ctx, accountID)
	var grantedSet map[string]struct{}
	if g.grants != nil && strings.TrimSpace(botID) != "" {
		granted, err := g.grants.ListMCPGrants(acctCtx, botID)
		if err != nil {
			return nil, err
		}
		grantedSet = make(map[string]struct{}, len(granted))
		for _, id := range granted {
			grantedSet[id] = struct{}{}
		}
	}

	targets := make([]gatewayTarget, 0)
	if g.serverRepo != nil {
		cursor := ""
		for {
			page, err := g.serverRepo.List(acctCtx, ports.ListOpts{Cursor: cursor, Limit: 200})
			if err != nil {
				return nil, err
			}
			for _, row := range page.Items {
				if row.AccountID != "" && row.AccountID != accountID {
					continue
				}
				if !row.Enabled || row.RunsOn != string(registry.RunsOnGateway) {
					// Direct mode (`host`, `computer`, `cloud`) and disabled servers are untouched.
					continue
				}
				if !scopeAllowsBot(row.Scope, botID) {
					continue
				}
				if grantedSet != nil && row.Scope == registry.ScopeAccount {
					if _, ok := grantedSet[row.ID]; !ok {
						if _, okName := grantedSet[row.Name]; !okName {
							continue
						}
					}
				}
				cfg, err := registry.FromStoreModel(row)
				if err != nil {
					continue
				}
				cfgCopy := cfg
				targets = append(targets, gatewayTarget{
					kind:        targetKindMCP,
					id:          row.ID,
					accountID:   accountID,
					name:        sanitizeNamespaceName(cfg.Name, row.ID),
					endpointURL: cfg.URL,
					transport:   cfg.Transport,
					version:     row.Version,
					timeout:     cfg.Timeout,
					mcpConfig:   &cfgCopy,
				})
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}

	if g.browserBackendRepo != nil {
		cursor := ""
		for {
			page, err := g.browserBackendRepo.List(acctCtx, ports.ListOpts{Cursor: cursor, Limit: 200})
			if err != nil {
				return nil, err
			}
			for _, b := range page.Items {
				if b.AccountID != "" && b.AccountID != accountID {
					continue
				}
				if !b.Enabled || b.RunsOn != ports.BrowserRunsOnGateway || !isCloudBrowserKind(b.Kind) {
					continue
				}
				targets = append(targets, gatewayTargetFromBrowser(accountID, b))
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}

	sort.Slice(targets, func(i, j int) bool {
		if targets[i].name != targets[j].name {
			return targets[i].name < targets[j].name
		}
		return targets[i].id < targets[j].id
	})
	return targets, nil
}

// targetExistsInAccount checks whether explicit serverID or backendID exists as
// a gateway target in accountID.
func (g *Gateway) targetExistsInAccount(ctx context.Context, accountID, serverID, backendID string) (bool, error) {
	targets, err := g.listAccountTargets(ctx, accountID, "")
	if err != nil {
		return false, err
	}
	for _, t := range targets {
		if serverID != "" && t.kind == targetKindMCP && t.id == serverID {
			return true, nil
		}
		if backendID != "" && t.kind == targetKindBrowser && t.id == backendID {
			return true, nil
		}
	}
	return false, nil
}

func gatewayTargetFromBrowser(accountID string, b ports.BrowserBackendConfig) gatewayTarget {
	bCopy := b
	name := strings.TrimSpace(b.Name)
	if name == "" {
		name = string(b.Kind)
	}
	return gatewayTarget{
		kind:           targetKindBrowser,
		id:             b.ID,
		accountID:      accountID,
		name:           sanitizeNamespaceName(name, b.ID),
		endpointURL:    strings.TrimSpace(b.EndpointURL),
		transport:      registry.TransportStreamableHTTP,
		version:        b.Version,
		browserBackend: &bCopy,
	}
}

func isCloudBrowserKind(kind ports.BrowserBackendKind) bool {
	switch kind {
	case ports.BrowserBackendBrowserbaseMCP, ports.BrowserBackendKernelMCP, ports.BrowserBackendCustomMCP:
		return true
	default:
		return false
	}
}

func scopeAllowsBot(scope, botID string) bool {
	s := strings.TrimSpace(scope)
	if s == "" || s == registry.ScopeAccount {
		return true
	}
	if strings.HasPrefix(s, registry.ScopeBotPrefix) {
		targetBot := strings.TrimSpace(strings.TrimPrefix(s, registry.ScopeBotPrefix))
		return botID != "" && targetBot == botID
	}
	return false
}

func sanitizeNamespaceName(name, fallbackID string) string {
	s := strings.TrimSpace(name)
	s = strings.ReplaceAll(s, registry.NamespaceSeparator, "-")
	s = strings.ReplaceAll(s, " ", "-")
	if len(s) > registry.MaxServerNameLen {
		s = s[:registry.MaxServerNameLen]
	}
	if s == "" {
		s = "gw-" + fallbackID
	}
	return s
}

func isSecretRefValue(val string) bool {
	_, err := ports.ParseSecretRef(val)
	return err == nil
}

func isAuthFailure(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, mcphttp.ErrAuthRequired) || errors.Is(err, ErrRefreshFailed) || errors.Is(err, ErrTokenRevoked) || errors.Is(err, cloudmcp.ErrCredentialsUnavailable) {
		return true
	}
	var te *mcphttp.TransportError
	if errors.As(err, &te) && te.Class == mcphttp.ErrorClassAuthRequired {
		return true
	}
	return false
}

func digestHeaders(headers map[string]string) string {
	if len(headers) == 0 {
		return ""
	}
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	h := sha256.New()
	for _, k := range keys {
		_, _ = io.WriteString(h, strings.ToLower(k))
		_, _ = io.WriteString(h, "=")
		_, _ = io.WriteString(h, headers[k])
		_, _ = io.WriteString(h, "\n")
	}
	return hex.EncodeToString(h.Sum(nil))
}

func encodeGatewayResourceURI(serverName, upstreamURI string) string {
	return resourceURIPrefix + url.PathEscape(serverName) + "/" + upstreamURI
}

func decodeGatewayResourceURI(raw string) (serverName, upstreamURI string, ok bool) {
	if !strings.HasPrefix(raw, resourceURIPrefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(raw, resourceURIPrefix)
	idx := strings.IndexByte(rest, '/')
	if idx <= 0 || idx+1 >= len(rest) {
		return "", "", false
	}
	sn, err := url.PathUnescape(rest[:idx])
	if err != nil || sn == "" {
		return "", "", false
	}
	return sn, rest[idx+1:], true
}

func okRPC(id any, result map[string]any) gen.McpGateway {
	return gen.McpGateway{
		Jsonrpc: "2.0",
		Id:      id,
		Result:  &result,
	}
}

func errRPC(id any, code int, message string, data any) gen.McpGateway {
	return gen.McpGateway{
		Jsonrpc: "2.0",
		Id:      id,
		Error: &gen.McpGatewayError{
			Code:    code,
			Message: message,
			Data:    data,
		},
	}
}

func toolResultToMap(res *ports.MCPToolResult) map[string]any {
	if res == nil {
		return map[string]any{"content": []any{}}
	}
	items := make([]map[string]any, 0, len(res.Content))
	for _, c := range res.Content {
		item := map[string]any{"type": c.Type}
		if c.Text != "" {
			item["text"] = c.Text
		}
		if len(c.Data) > 0 {
			item["data"] = c.Data
		}
		if c.MIMEType != "" {
			item["mimeType"] = c.MIMEType
		}
		if c.Resource != nil {
			r := map[string]any{"uri": c.Resource.URI}
			if c.Resource.MIMEType != "" {
				r["mimeType"] = c.Resource.MIMEType
			}
			if c.Resource.Text != "" {
				r["text"] = c.Resource.Text
			}
			if len(c.Resource.Blob) > 0 {
				r["blob"] = c.Resource.Blob
			}
			item["resource"] = r
		}
		items = append(items, item)
	}
	out := map[string]any{"content": items}
	if len(res.StructuredContent) > 0 && json.Valid(res.StructuredContent) {
		var sc any
		if err := json.Unmarshal(res.StructuredContent, &sc); err == nil {
			out["structuredContent"] = sc
		}
	}
	if res.IsError {
		out["isError"] = true
	}
	return out
}

func (g *Gateway) registerSecret(reqScrubber *SecretScrubber, secret string) {
	if strings.TrimSpace(secret) == "" {
		return
	}
	if reqScrubber != nil {
		reqScrubber.Register(secret)
	}
	if g.scrubber != nil {
		g.scrubber.Register(secret)
	}
}

func (g *Gateway) scrubText(s string, reqScrubber *SecretScrubber) string {
	out := s
	if reqScrubber != nil {
		out = reqScrubber.Scrub(out)
	}
	if g.scrubber != nil {
		out = g.scrubber.Scrub(out)
	}
	return out
}

func (g *Gateway) scrubError(err error, reqScrubber *SecretScrubber) error {
	if err == nil {
		return nil
	}
	clean := g.scrubText(err.Error(), reqScrubber)
	switch {
	case errors.Is(err, ErrSSRFBlocked):
		return fmt.Errorf("%w: %s", ErrSSRFBlocked, clean)
	case errors.Is(err, ports.ErrUnknownTool):
		return fmt.Errorf("%w: %s", ports.ErrUnknownTool, clean)
	case errors.Is(err, ports.ErrUnknownResource):
		return fmt.Errorf("%w: %s", ports.ErrUnknownResource, clean)
	case errors.Is(err, mcphttp.ErrAuthRequired):
		return fmt.Errorf("%w: %s", mcphttp.ErrAuthRequired, clean)
	case errors.Is(err, ErrRefreshFailed):
		return fmt.Errorf("%w: %s", ErrRefreshFailed, clean)
	case errors.Is(err, ErrTokenRevoked):
		return fmt.Errorf("%w: %s", ErrTokenRevoked, clean)
	case errors.Is(err, cloudmcp.ErrCredentialsUnavailable):
		return fmt.Errorf("%w: %s", cloudmcp.ErrCredentialsUnavailable, clean)
	default:
		return errors.New(clean)
	}
}

func (g *Gateway) scrubToolResult(res *ports.MCPToolResult, reqScrubber *SecretScrubber) *ports.MCPToolResult {
	if res == nil {
		return nil
	}
	cp := &ports.MCPToolResult{
		IsError: res.IsError,
	}
	if len(res.Content) > 0 {
		cp.Content = make([]ports.MCPContent, len(res.Content))
		for i, c := range res.Content {
			c.Text = g.scrubText(c.Text, reqScrubber)
			if c.Resource != nil {
				rc := *c.Resource
				rc.Text = g.scrubText(rc.Text, reqScrubber)
				c.Resource = &rc
			}
			cp.Content[i] = c
		}
	}
	if len(res.StructuredContent) > 0 && json.Valid(res.StructuredContent) {
		var parsed any
		if err := json.Unmarshal(res.StructuredContent, &parsed); err == nil {
			cleaned := parsed
			if reqScrubber != nil {
				cleaned = reqScrubber.ScrubAny(cleaned)
			}
			if g.scrubber != nil {
				cleaned = g.scrubber.ScrubAny(cleaned)
			}
			if raw, err := json.Marshal(cleaned); err == nil {
				cp.StructuredContent = raw
			}
		} else {
			cp.StructuredContent = []byte(g.scrubText(string(res.StructuredContent), reqScrubber))
		}
	}
	return cp
}

func (g *Gateway) scrubResponse(resp gen.McpGateway, reqScrubber *SecretScrubber) gen.McpGateway {
	if resp.Result != nil {
		raw := any(*resp.Result)
		if reqScrubber != nil {
			raw = reqScrubber.ScrubAny(raw)
		}
		if g.scrubber != nil {
			raw = g.scrubber.ScrubAny(raw)
		}
		if m, ok := raw.(map[string]any); ok {
			resp.Result = &m
		}
	}
	if resp.Error != nil {
		errCopy := *resp.Error
		errCopy.Message = g.scrubText(errCopy.Message, reqScrubber)
		if errCopy.Data != nil {
			d := errCopy.Data
			if reqScrubber != nil {
				d = reqScrubber.ScrubAny(d)
			}
			if g.scrubber != nil {
				d = g.scrubber.ScrubAny(d)
			}
			errCopy.Data = d
		}
		resp.Error = &errCopy
	}
	return resp
}

func (g *Gateway) recordToolCall(ctx context.Context, toolClass, outcome string) {
	if g == nil {
		return
	}
	g.toolCalls.Add(ctx, 1,
		attribute.String("tool_class", toolClass),
		attribute.String("outcome", outcome),
	)
}

func (g *Gateway) recordServerHealth(ctx context.Context, healthy, unhealthy int64) {
	if g == nil {
		return
	}
	g.serverHealth.Record(ctx, healthy,
		attribute.String("placement", string(registry.RunsOnGateway)),
		attribute.String("state", string(registry.HealthHealthy)),
	)
	g.serverHealth.Record(ctx, unhealthy,
		attribute.String("placement", string(registry.RunsOnGateway)),
		attribute.String("state", string(registry.HealthUnhealthy)),
	)
}

func (g *Gateway) logEvent(ctx context.Context, level slog.Level, accountID, botID, runID, outcome string, extra ...slog.Attr) {
	if g == nil || g.logger == nil {
		return
	}
	attrs := make([]slog.Attr, 0, 4+len(extra))
	attrs = append(attrs,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
	)
	attrs = append(attrs, extra...)
	g.logger.LogAttrs(ctx, level, LogEvent, attrs...)
}

// --- HTTP Handler & OpenAPI ServerInterface Wrapping ---

// Handler serves `POST /api/v1/mcp/gateway` implementing the OpenAPI
// `mcpGateway` operation (`gen.ServerInterface.McpGateway`).
type Handler struct {
	gateway         *Gateway
	enforcer        *enforcer.Enforcer
	auditor         enforcer.AuditRecorder
	enforceDirectly bool
	logger          *slog.Logger
}

// HandlerOption configures a Handler.
type HandlerOption func(*Handler)

// WithEnforcer configures Casbin enforcement and refusal audit hooks on Handler.
// When enforceDirectly is true (for example when mounting Handler outside
// enforcer.Middleware), Handler invokes Enforcer.Enforce itself.
func WithEnforcer(enf *enforcer.Enforcer, auditor enforcer.AuditRecorder, enforceDirectly bool) HandlerOption {
	return func(h *Handler) {
		h.enforcer = enf
		h.auditor = auditor
		h.enforceDirectly = enforceDirectly
	}
}

// WithHandlerLogger sets the structured logger for Handler.
func WithHandlerLogger(l *slog.Logger) HandlerOption {
	return func(h *Handler) {
		h.logger = l
	}
}

// NewHandler creates an HTTP Handler for `POST /api/v1/mcp/gateway`.
func NewHandler(gw *Gateway, opts ...HandlerOption) *Handler {
	h := &Handler{gateway: gw}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	if h.logger == nil && gw != nil {
		h.logger = gw.logger
	}
	return h
}

// McpGateway implements gen.ServerInterface.McpGateway (`POST /api/v1/mcp/gateway`).
func (h *Handler) McpGateway(w http.ResponseWriter, r *http.Request, _ gen.McpGatewayParams) {
	ctx := r.Context()
	principal, ok := enforcer.PrincipalFromContext(ctx)
	if !ok || strings.TrimSpace(principal.AccountID) == "" || strings.TrimSpace(principal.Subject) == "" {
		httpx.ErrorContext(w, ctx, http.StatusUnauthorized, httpx.CodeInvalidCredentials, errors.New("authentication required"))
		return
	}

	if h.enforceDirectly && h.enforcer != nil {
		allowed, err := h.enforcer.Enforce(ctx, principal.Subject, principal.Domain(), AuthzObject, AuthzAction)
		if err != nil {
			httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, err)
			return
		}
		if !allowed {
			httpx.ErrorContext(w, ctx, http.StatusForbidden, httpx.CodeForbidden, errors.New("forbidden"))
			return
		}
	}

	if h.gateway == nil {
		httpx.ErrorContext(w, ctx, http.StatusServiceUnavailable, httpx.CodeUnavailable, errors.New("mcp gateway unavailable"))
		return
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxGatewayRequestBytes+1))
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("failed to read request body"))
		return
	}
	if len(rawBody) > maxGatewayRequestBytes {
		httpx.ErrorContext(w, ctx, http.StatusRequestEntityTooLarge, httpx.CodePayloadTooLarge, errors.New("request body exceeds 1 MiB limit"))
		return
	}

	var req gen.McpGatewayRequest
	dec := json.NewDecoder(bytes.NewReader(rawBody))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("invalid JSON-RPC request body"))
		return
	}

	if req.Jsonrpc != nil && strings.TrimSpace(*req.Jsonrpc) != "" && strings.TrimSpace(*req.Jsonrpc) != "2.0" {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("jsonrpc version must be \"2.0\""))
		return
	}
	if req.Method == nil || strings.TrimSpace(*req.Method) == "" {
		httpx.ErrorContext(w, ctx, http.StatusBadRequest, httpx.CodeInvalidRequest, errors.New("jsonrpc method is required"))
		return
	}

	// Defense-in-depth cross-tenant isolation on body parameters (404 no existence leak).
	if req.Params != nil {
		params := *req.Params
		if targetAcct := firstStringParam(params, "account_id", "account"); targetAcct != "" {
			if targetAcct != principal.AccountID && !strings.EqualFold(targetAcct, principal.AccountSlug) {
				enforcer.RejectCrossTenant(w, r, principal, AuthzObject, AuthzAction, h.auditor, h.enforcer, h.logger)
				return
			}
		}
		explicitServerID := firstStringParam(params, "server_id")
		explicitBackendID := firstStringParam(params, "backend_id")
		if explicitServerID != "" || explicitBackendID != "" {
			exists, checkErr := h.gateway.targetExistsInAccount(ctx, principal.AccountID, explicitServerID, explicitBackendID)
			if checkErr != nil {
				httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, checkErr)
				return
			}
			if !exists {
				enforcer.RejectCrossTenant(w, r, principal, AuthzObject, AuthzAction, h.auditor, h.enforcer, h.logger)
				return
			}
		}
	}

	sessionID := strings.TrimSpace(r.Header.Get(headerSessionID))
	if sessionID == "" {
		sessionID = "gw_" + mcpskills.NewULID()
	}
	cc := CallContext{
		AccountID: principal.AccountID,
		DeviceID:  strings.TrimSpace(r.Header.Get(headerDeviceID)),
		BotID:     strings.TrimSpace(r.Header.Get(headerBotID)),
		SessionID: sessionID,
	}

	rpcResp, isNotification, reqScrubber := h.gateway.HandleRPC(ctx, cc, req)

	buildinfo.WriteHealthHeader(w)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set(headerSessionID, sessionID)

	if isNotification {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	encoded, err := json.Marshal(rpcResp)
	if err != nil {
		httpx.ErrorContext(w, ctx, http.StatusInternalServerError, httpx.CodeInternal, errors.New("encode gateway response failed"))
		return
	}
	// Final defense-in-depth scrubbing pass before bytes leave the gateway.
	encoded = reqScrubber.ScrubBytes(encoded)
	if h.gateway.scrubber != nil {
		encoded = h.gateway.scrubber.ScrubBytes(encoded)
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(encoded)
}

func firstStringParam(params map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := params[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// gatewayServer wraps a base gen.ServerInterface and overrides only McpGateway,
// delegating every other OpenAPI operation to the base server.
type gatewayServer struct {
	gen.ServerInterface
	handler *Handler
	app     *app.App
	once    sync.Once
}

// WrapServer wraps base so `POST /api/v1/mcp/gateway` dispatches to handler
// while every other OpenAPI operation delegates cleanly to base.
func WrapServer(base gen.ServerInterface, handler *Handler) gen.ServerInterface {
	if base == nil {
		base = gen.Unimplemented{}
	}
	return &gatewayServer{
		ServerInterface: base,
		handler:         handler,
	}
}

func newGatewayServer(base gen.ServerInterface, handler *Handler, a *app.App) *gatewayServer {
	return &gatewayServer{
		ServerInterface: base,
		handler:         handler,
		app:             a,
	}
}

func (s *gatewayServer) resolve() {
	s.once.Do(func() {
		if s.ServerInterface != nil {
			return
		}
		if s.app != nil && s.app.StrictServer != nil {
			s.ServerInterface = gen.NewStrictHandler(s.app.StrictServer, s.app.StrictMiddlewares)
			return
		}
		s.ServerInterface = gen.Unimplemented{}
	})
}

func (s *gatewayServer) resolveMiddleware(next http.Handler) http.Handler {
	s.resolve()
	return next
}

func (s *gatewayServer) McpGateway(w http.ResponseWriter, r *http.Request, params gen.McpGatewayParams) {
	s.handler.McpGateway(w, r, params)
}

// WireApp wires the Cloud MCP Gateway (`POST /api/v1/mcp/gateway`, KMS token
// vault, CR-007 Browser MCP backend proxy, and SSE event bridge) into
// hugo-cloud's composition root (cmd/hugo-cloud/wire.go).
func WireApp(a *app.App) {
	if a == nil || a.Config.Role != app.RoleAPI {
		return
	}

	ctx := context.Background()
	var (
		serverRepo         ports.MCPServerRepo[mcpskills.MCPServer]
		connRepo           ConnectionRepo
		browserBackendRepo ports.BrowserBackendConfigRepo
		byokPlaintext      cloudmcp.BYOKPlaintextGetter
		byokCipher         cloudmcp.EnvelopeOpener
		enf                *enforcer.Enforcer
		auditor            enforcer.AuditRecorder
	)

	if a.Repos != nil {
		if raw, ok := a.Repos.Lookup(mcpskills.RepoNameMCPServers); ok {
			if r, ok := raw.(ports.MCPServerRepo[mcpskills.MCPServer]); ok {
				serverRepo = r
			}
		}
		if raw, ok := a.Repos.Lookup(mcpskills.RepoNameMCPGatewayConnections); ok {
			if r, ok := raw.(ConnectionRepo); ok {
				connRepo = r
			}
		}
		if raw, ok := a.Repos.Lookup("browser_backends"); ok {
			if r, ok := raw.(ports.BrowserBackendConfigRepo); ok {
				browserBackendRepo = r
			}
			if p, ok := raw.(cloudmcp.BYOKPlaintextGetter); ok {
				byokPlaintext = p
			}
		}
		if raw, ok := a.Repos.Lookup("authz.enforcer"); ok {
			if e, ok := raw.(*enforcer.Enforcer); ok {
				enf = e
			}
		}
		if raw, ok := a.Repos.Lookup("core.store"); ok {
			if store, ok := raw.(*corestore.Store); ok && store != nil && store.DB() != nil {
				if appStore, appErr := approvals.OpenGORM(store.DB(), approvals.WithLogger(a.Logger), approvals.WithClock(a.Clock)); appErr == nil {
					auditor = enforcer.NewAuditChainAdapter(appStore.AuditChain())
				}
				if (serverRepo == nil || connRepo == nil) && store.DB().Migrator().HasTable("mcp_servers") {
					mcpDialect := mcpskills.DialectSQLite
					if store.Dialect() == corestore.DialectPostgres {
						mcpDialect = mcpskills.DialectPostgres
					}
					if mcpStore, mcpErr := mcpskills.NewFromGORM(mcpDialect, store.DB(), mcpskills.WithLogger(a.Logger), mcpskills.WithClock(a.Clock)); mcpErr == nil {
						if serverRepo == nil {
							serverRepo = mcpStore.MCPServers()
						}
						if connRepo == nil && store.DB().Migrator().HasTable("mcp_gateway_connections") {
							connRepo = mcpStore.MCPGatewayConnections()
						}
					}
				}
				if browserBackendRepo == nil {
					dialect := browserbackends.DialectSQLite
					if store.Dialect() == corestore.DialectPostgres {
						dialect = browserbackends.DialectPostgres
					}
					var bbOpts []browserbackends.StoreOption
					bbOpts = append(bbOpts, browserbackends.WithLogger(a.Logger), browserbackends.WithClock(a.Clock))
					if kw, err := browserbackends.NewSecretKMSWrapper(a.Secrets, browserbackends.DefaultKMSKeySecretRef); err == nil {
						if ec, ecErr := browserbackends.NewEnvelopeCipher(kw); ecErr == nil {
							bbOpts = append(bbOpts, browserbackends.WithCipher(ec))
							byokCipher = ec
						}
					}
					if bbStore, bbErr := browserbackends.NewStore(store.DB(), dialect, bbOpts...); bbErr == nil {
						if store.DB().Migrator().HasTable("browser_backends") {
							browserBackendRepo = bbStore.Backends()
							byokPlaintext = bbStore.Backends()
						}
					}
				}
			}
		}
	}

	if connRepo == nil {
		connRepo = NewMemoryConnectionRepo()
	}

	endpointPolicy := EndpointPolicy{
		AllowPrivateEndpoints: strings.EqualFold(strings.TrimSpace(a.Config.Env), "local"),
	}

	scrubber := NewSecretScrubber()
	var tokenVault *TokenVault
	if kw, err := NewKeyWrapperFromSecrets(ctx, a.Secrets); err == nil {
		if tv, tvErr := NewTokenVault(TokenVaultConfig{
			Repo:           connRepo,
			KeyWrapper:     kw,
			EndpointPolicy: endpointPolicy,
			Clock:          a.Clock,
			Bus:            a.Bus,
			Logger:         a.Logger,
			Scrubber:       scrubber,
		}); tvErr == nil {
			tokenVault = tv
		}
	}

	var (
		toolCalls    telemetry.Int64Counter
		serverHealth telemetry.Int64Gauge
		routineFires telemetry.Int64Counter
	)
	if a.Telemetry != nil {
		toolCalls = a.Telemetry.Instruments.ToolCalls
		serverHealth = a.Telemetry.Instruments.MCPServerHealth
		routineFires = a.Telemetry.Instruments.RoutineFires
	}

	eventBridge := NewEventBridge(EventBridgeConfig{
		Vault:          tokenVault,
		EndpointPolicy: endpointPolicy,
		Bus:            a.Bus,
		Clock:          a.Clock,
		Logger:         a.Logger,
		Scrubber:       scrubber,
		RoutineFires:   routineFires,
	})

	gw := NewGateway(GatewayConfig{
		ServerRepo:         serverRepo,
		Vault:              tokenVault,
		BrowserBackendRepo: browserBackendRepo,
		BYOKCipher:         byokCipher,
		BYOKPlaintext:      byokPlaintext,
		Secrets:            a.Secrets,
		EndpointPolicy:     endpointPolicy,
		Events:             eventBridge,
		Clock:              a.Clock,
		Logger:             a.Logger,
		ToolCalls:          toolCalls,
		ServerHealth:       serverHealth,
		Scrubber:           scrubber,
	})

	handler := NewHandler(gw,
		WithEnforcer(enf, auditor, false),
		WithHandlerLogger(a.Logger),
	)
	srv := newGatewayServer(a.Server, handler, a)
	if a.Server != nil {
		srv.resolve()
	} else {
		a.APIMiddlewares = append(a.APIMiddlewares, srv.resolveMiddleware)
	}
	a.Server = srv

	if a.Repos != nil {
		a.Repos.Register("mcp.gateway", gw)
	}
	a.AddCloser(gw.Close)
}
