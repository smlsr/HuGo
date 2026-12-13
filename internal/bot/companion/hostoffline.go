// Package companion implements headless companion-device enrollment, bot
// activation on failover, and deterministic host_offline tool interception for
// hugod running inside a cloud companion computer (docs/spec/DESIGN.md §9,
// docs/spec/DOMAIN-FLOWS.md F5, HA-COMPANION).
package companion

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	mcpregistry "github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// CodeHostOffline is the stable machine-readable tool error code returned
	// when a host-only tool (local files, desktop apps, or local stdio MCP
	// servers with runs_on=host) is invoked on a companion device while the
	// paired host machine is offline (DESIGN.md §9, HA-COMPANION AC-2).
	CodeHostOffline = "host_offline"

	// LogEvent is the canonical structured slog event name for HA-COMPANION.
	LogEvent = "ha.ha_companion"

	defaultHostOfflineActionable = "Bring your host machine back online to use this tool, or move this MCP server to the companion computer (runs_on=computer) if it does not depend on local host files or apps."
)

// ErrHostOffline is the sentinel error returned when a host-only tool or MCP
// server is invoked on a companion device.
var ErrHostOffline = errors.New("companion: host_offline")

// HostOfflineError is the typed error returned by intercepted host-only tools
// on a companion device. It unwraps to ErrHostOffline and never echoes tool
// arguments or secrets.
type HostOfflineError struct {
	Code       string `json:"error"`
	Tool       string `json:"tool"`
	Server     string `json:"server,omitempty"`
	Placement  string `json:"placement,omitempty"`
	Reason     string `json:"reason"`
	Message    string `json:"message"`
	Actionable string `json:"actionable"`
}

// Error returns a concise, actionable, secret-free error string prefixed with
// host_offline.
func (e *HostOfflineError) Error() string {
	if e == nil {
		return CodeHostOffline
	}
	msg := strings.TrimSpace(e.Message)
	if msg == "" {
		return CodeHostOffline
	}
	return fmt.Sprintf("%s: %s", CodeHostOffline, msg)
}

// Unwrap allows errors.Is(err, ErrHostOffline) to match.
func (e *HostOfflineError) Unwrap() error {
	return ErrHostOffline
}

// HostOfflinePayload is the structured JSON content fed back to the model in
// tool_result so the bot deterministically recognizes host_offline and explains
// it clearly to the user.
type HostOfflinePayload struct {
	Error      string `json:"error"`
	Code       string `json:"code"`
	Tool       string `json:"tool"`
	Server     string `json:"server,omitempty"`
	Placement  string `json:"placement,omitempty"`
	Reason     string `json:"reason"`
	Message    string `json:"message"`
	Actionable string `json:"actionable"`
}

// HostOnlyToolSpec describes a single host-only tool (built-in or MCP) that
// must deterministically return host_offline when invoked on a companion.
type HostOnlyToolSpec struct {
	// Name is the registered tool name (for MCP servers, either the qualified
	// "<server>__<tool>" name or the unqualified tool name when ServerName is set).
	Name string

	// ServerName is non-empty when the tool belongs to a host-only MCP server.
	ServerName string

	// Description describes what the tool does on the host.
	Description string

	// InputSchema is the JSON Schema for the tool's arguments object.
	InputSchema json.RawMessage

	// Annotations carries optional behavioural hints preserved for policy gating.
	Annotations *ports.ToolAnnotations

	// Class overrides the loop.ToolClass (defaults to ToolClassMCP when ServerName
	// is non-empty, otherwise ToolClassBuiltin).
	Class loop.ToolClass

	// ActionKind optionally overrides policy action classification.
	ActionKind ports.ActionKind

	// Reason optionally customizes the human-readable reason for host_offline.
	Reason string
}

// HostOfflineOptions configures companion host-only tool interception.
type HostOfflineOptions struct {
	// Servers lists MCP server configurations granted to the bot. Any server
	// matching IsHostOnlyServer is intercepted; computer/cloud/gateway servers
	// are left untouched.
	Servers []mcpregistry.ServerConfig

	// ServerTools optionally maps server name (or server ID) to the explicit
	// ports.MCPTool catalog for that server. When absent for a host-only server,
	// tool names are derived from ServerConfig.Tools keys.
	ServerTools map[string][]ports.MCPTool

	// Tools lists additional explicit host-only tools (for example local files
	// or desktop app launchers) to intercept.
	Tools []HostOnlyToolSpec

	// ToolNames lists additional exact tool names already present in a
	// ToolRegistry that must be wrapped with host_offline.
	ToolNames []string

	// IncludeDefaultBuiltins wraps well-known host-only built-in tool names and
	// prefixes (host_file_*, host_shell, host_exec, host_app_*, host_desktop_*,
	// desktop_*, local_files_*) already present in a ToolRegistry.
	IncludeDefaultBuiltins bool

	// Telemetry optionally supplies an OTel tracer and logger.
	Telemetry *telemetry.Providers

	// Logger optionally overrides Telemetry.Logger for ha.ha_companion logs.
	Logger *slog.Logger
}

var defaultHostOnlyExactNames = map[string]struct{}{
	"host_file_read":  {},
	"host_file_write": {},
	"host_file_list":  {},
	"host_shell":      {},
	"host_exec":       {},
	"host_app_open":   {},
	"host_open_app":   {},
	"host_clipboard":  {},
}

var defaultHostOnlyPrefixes = []string{
	"host_file_",
	"host_app_",
	"host_desktop_",
	"desktop_",
	"local_files_",
	"local_host_",
}

// IsHostOnlyServer reports whether cfg requires the user's paired host machine
// and therefore cannot execute on a companion device when the host is offline.
//
// Any server with runs_on="host" is host-only. As a fail-safe, a stdio server
// with an unspecified placement is also treated as host-only so a companion
// never attempts to spawn a host-local binary. Servers placed on "computer",
// "cloud", or "gateway" return false and execute normally on the companion.
func IsHostOnlyServer(cfg mcpregistry.ServerConfig) bool {
	switch cfg.RunsOn {
	case mcpregistry.RunsOnHost:
		return true
	case mcpregistry.RunsOnComputer, mcpregistry.RunsOnCloud, mcpregistry.RunsOnGateway:
		return false
	default:
		return cfg.Transport == mcpregistry.TransportStdio
	}
}

// IsDefaultHostOnlyToolName reports whether name matches HUGO's canonical
// host-only built-in tool naming convention (local host files, desktop apps,
// host shell).
func IsDefaultHostOnlyToolName(name string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(name))
	if trimmed == "" {
		return false
	}
	if _, ok := defaultHostOnlyExactNames[trimmed]; ok {
		return true
	}
	for _, prefix := range defaultHostOnlyPrefixes {
		if strings.HasPrefix(trimmed, prefix) {
			return true
		}
	}
	return false
}

// NewHostOfflineError builds a deterministic, actionable *HostOfflineError for
// toolName (and optional MCP serverName).
func NewHostOfflineError(toolName, serverName, reason string) *HostOfflineError {
	tool := strings.TrimSpace(toolName)
	server := strings.TrimSpace(serverName)
	why := strings.TrimSpace(reason)

	var msg string
	switch {
	case why != "":
		msg = why
	case server != "":
		msg = fmt.Sprintf(
			"Tool %q (from local host MCP server %q) is unavailable because the host machine is offline.",
			tool, server,
		)
	default:
		msg = fmt.Sprintf(
			"Tool %q requires the host machine, which is currently offline.",
			tool,
		)
	}

	if why == "" {
		if server != "" {
			why = "local_host_mcp_server_offline"
		} else {
			why = "host_only_tool_offline"
		}
	}

	return &HostOfflineError{
		Code:       CodeHostOffline,
		Tool:       tool,
		Server:     server,
		Placement:  string(mcpregistry.RunsOnHost),
		Reason:     why,
		Message:    msg,
		Actionable: defaultHostOfflineActionable,
	}
}

// NewHostOfflineHandler returns a loop.ToolHandler that deterministically
// returns host_offline with a clear actionable JSON payload and *HostOfflineError
// without invoking any underlying host tool or subprocess.
func NewHostOfflineHandler(
	toolName string,
	serverName string,
	reason string,
	logger *slog.Logger,
	tracer trace.Tracer,
) loop.ToolHandler {
	log := normalizeLogger(logger, nil)
	tr := normalizeTracer(tracer, nil)
	fixedTool := strings.TrimSpace(toolName)
	fixedServer := strings.TrimSpace(serverName)
	fixedReason := strings.TrimSpace(reason)

	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		if err := ctx.Err(); err != nil {
			return loop.ToolResult{
				Content: "tool call cancelled",
				IsError: true,
				Summary: "cancelled",
			}, err
		}

		effectiveTool := fixedTool
		if effectiveTool == "" {
			effectiveTool = strings.TrimSpace(tc.Call.Name)
		}

		ctx, span := tr.Start(ctx, "companion.host_offline",
			trace.WithAttributes(
				attribute.String("tool", effectiveTool),
				attribute.String("placement", string(mcpregistry.RunsOnHost)),
			),
		)
		defer span.End()

		hoErr := NewHostOfflineError(effectiveTool, fixedServer, fixedReason)
		payloadBytes, _ := json.Marshal(HostOfflinePayload{
			Error:      CodeHostOffline,
			Code:       CodeHostOffline,
			Tool:       hoErr.Tool,
			Server:     hoErr.Server,
			Placement:  hoErr.Placement,
			Reason:     hoErr.Reason,
			Message:    hoErr.Message,
			Actionable: hoErr.Actionable,
		})

		span.SetStatus(codes.Error, CodeHostOffline)
		attrs := []any{
			slog.String("account_id", strings.TrimSpace(tc.AccountID)),
			slog.String("bot_id", strings.TrimSpace(tc.BotID)),
			slog.String("run_id", strings.TrimSpace(tc.RunID)),
			slog.String("outcome", CodeHostOffline),
			slog.String("op", "tool_intercept"),
			slog.String("tool", hoErr.Tool),
		}
		if hoErr.Server != "" {
			attrs = append(attrs, slog.String("server", hoErr.Server))
		}
		log.InfoContext(ctx, LogEvent, attrs...)

		meta := map[string]string{
			"error_code": CodeHostOffline,
			"placement":  string(mcpregistry.RunsOnHost),
		}
		if hoErr.Server != "" {
			meta["server"] = hoErr.Server
		}

		return loop.ToolResult{
			Content:   string(payloadBytes),
			IsError:   true,
			Untrusted: false,
			Summary:   fmt.Sprintf("%s unavailable (%s)", hoErr.Tool, CodeHostOffline),
			Metadata:  meta,
		}, hoErr
	}
}

// RegisterHostOnlyMCPServer registers every non-blocked tool of a host-only MCP
// server onto reg with deterministic host_offline handlers. Non-host servers
// (runs_on in computer, cloud, gateway) are ignored and return (nil, nil).
func RegisterHostOnlyMCPServer(
	reg *loop.ToolRegistry,
	cfg mcpregistry.ServerConfig,
	tools []ports.MCPTool,
	opts HostOfflineOptions,
) ([]string, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	if !IsHostOnlyServer(cfg) {
		return nil, nil
	}
	serverName := strings.TrimSpace(cfg.Name)
	if serverName == "" {
		return nil, fmt.Errorf("%w: host-only MCP server name is required", ports.ErrInvalidInput)
	}

	resolved := resolveMCPServerTools(cfg, tools)
	if len(resolved) == 0 {
		return nil, nil
	}

	log := normalizeLogger(opts.Logger, opts.Telemetry)
	tr := normalizeTracer(nil, opts.Telemetry)

	wrapped := make([]string, 0, len(resolved))
	for _, mt := range resolved {
		if mcpregistry.EffectiveToolPolicy(cfg, mt) == mcpregistry.ToolPolicyBlock {
			continue
		}
		qualified, err := mcpregistry.NamespacedToolName(serverName, mt.Name)
		if err != nil {
			return nil, err
		}
		desc := strings.TrimSpace(mt.Description)
		if desc == "" {
			desc = fmt.Sprintf("Host-only MCP tool %s on server %s (unavailable while host is offline).", mt.Name, serverName)
		}
		var toolOpts []loop.ToolOption
		toolOpts = append(toolOpts,
			loop.WithDescription(desc),
			loop.WithClass(loop.ToolClassMCP),
			loop.WithActionKind(ports.ActionKindRead),
		)
		if len(mt.InputSchema) > 0 {
			toolOpts = append(toolOpts, loop.WithInputSchema(mt.InputSchema))
		}
		handler := NewHostOfflineHandler(qualified, serverName, "", log, tr)
		if err := reg.Replace(qualified, handler, hostOfflineAnnotations(mt.Annotations), toolOpts...); err != nil {
			return nil, err
		}
		wrapped = append(wrapped, qualified)
	}
	slices.Sort(wrapped)
	return wrapped, nil
}

// WrapRegistryForCompanion intercepts every host-only tool on reg so calls
// deterministically return host_offline while leaving companion-safe tools
// (runs_on=computer, cloud, gateway, memory_*, skill_use, etc.) untouched.
//
// It performs three passes:
//  1. Wraps existing tools in reg that belong to host-only servers in opts.Servers,
//     match opts.ToolNames, or match default host-only built-in names when
//     opts.IncludeDefaultBuiltins is true.
//  2. Registers/replaces all tools of host-only MCP servers in opts.Servers
//     (using opts.ServerTools when supplied or cfg.Tools keys otherwise).
//  3. Registers/replaces explicit host-only tools listed in opts.Tools.
func WrapRegistryForCompanion(reg *loop.ToolRegistry, opts HostOfflineOptions) ([]string, error) {
	if reg == nil {
		return nil, fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}

	log := normalizeLogger(opts.Logger, opts.Telemetry)
	tr := normalizeTracer(nil, opts.Telemetry)

	hostServerNames := make(map[string]mcpregistry.ServerConfig)
	for _, srv := range opts.Servers {
		if !IsHostOnlyServer(srv) {
			continue
		}
		if name := strings.TrimSpace(srv.Name); name != "" {
			hostServerNames[name] = srv
		}
	}

	explicitNames := make(map[string]struct{}, len(opts.ToolNames))
	for _, name := range opts.ToolNames {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			explicitNames[trimmed] = struct{}{}
		}
	}

	wrappedSet := make(map[string]struct{})

	// Pass 1: wrap already-registered tools in reg that are host-only.
	for _, existingName := range reg.Names() {
		rt, ok := reg.Lookup(existingName)
		if !ok {
			continue
		}

		matchedServer := ""
		shouldWrap := false

		if srvPrefix, _, hasSep := strings.Cut(existingName, "__"); hasSep {
			if _, isHostSrv := hostServerNames[srvPrefix]; isHostSrv {
				shouldWrap = true
				matchedServer = srvPrefix
			}
		}
		if !shouldWrap {
			if _, ok := explicitNames[existingName]; ok {
				shouldWrap = true
			}
		}
		if !shouldWrap && opts.IncludeDefaultBuiltins && IsDefaultHostOnlyToolName(existingName) {
			shouldWrap = true
		}
		if !shouldWrap {
			continue
		}

		var toolOpts []loop.ToolOption
		if rt.Description != "" {
			toolOpts = append(toolOpts, loop.WithDescription(rt.Description))
		}
		if len(rt.InputSchema) > 0 {
			toolOpts = append(toolOpts, loop.WithInputSchema(rt.InputSchema))
		}
		toolOpts = append(toolOpts,
			loop.WithClass(rt.Class),
			loop.WithActionKind(ports.ActionKindRead),
		)

		handler := NewHostOfflineHandler(existingName, matchedServer, "", log, tr)
		if err := reg.Replace(existingName, handler, hostOfflineAnnotations(rt.Annotations), toolOpts...); err != nil {
			return nil, err
		}
		wrappedSet[existingName] = struct{}{}
	}

	// Pass 2: ensure every host-only MCP server's granted tools are registered
	// with host_offline handlers even if no live host MCP session exists on the companion.
	for _, srv := range opts.Servers {
		if !IsHostOnlyServer(srv) {
			continue
		}
		var explicitTools []ports.MCPTool
		if opts.ServerTools != nil {
			if t, ok := opts.ServerTools[srv.Name]; ok {
				explicitTools = t
			} else if t, ok := opts.ServerTools[srv.ID]; ok {
				explicitTools = t
			}
		}
		names, err := RegisterHostOnlyMCPServer(reg, srv, explicitTools, opts)
		if err != nil {
			return nil, err
		}
		for _, n := range names {
			wrappedSet[n] = struct{}{}
		}
	}

	// Pass 3: explicit HostOnlyToolSpec entries.
	for _, spec := range opts.Tools {
		toolName := strings.TrimSpace(spec.Name)
		serverName := strings.TrimSpace(spec.ServerName)
		if toolName == "" {
			return nil, fmt.Errorf("%w: host-only tool spec name is required", ports.ErrInvalidInput)
		}
		regName := toolName
		if serverName != "" && !strings.Contains(toolName, "__") {
			qualified, err := mcpregistry.NamespacedToolName(serverName, toolName)
			if err != nil {
				return nil, err
			}
			regName = qualified
		}

		class := spec.Class
		if class == "" {
			if serverName != "" {
				class = loop.ToolClassMCP
			} else {
				class = loop.ToolClassBuiltin
			}
		}

		var toolOpts []loop.ToolOption
		if desc := strings.TrimSpace(spec.Description); desc != "" {
			toolOpts = append(toolOpts, loop.WithDescription(desc))
		}
		if len(spec.InputSchema) > 0 {
			toolOpts = append(toolOpts, loop.WithInputSchema(spec.InputSchema))
		}
		toolOpts = append(toolOpts,
			loop.WithClass(class),
			loop.WithActionKind(ports.ActionKindRead),
		)

		handler := NewHostOfflineHandler(regName, serverName, spec.Reason, log, tr)
		if err := reg.Replace(regName, handler, hostOfflineAnnotations(spec.Annotations), toolOpts...); err != nil {
			return nil, err
		}
		wrappedSet[regName] = struct{}{}
	}

	out := make([]string, 0, len(wrappedSet))
	for name := range wrappedSet {
		out = append(out, name)
	}
	slices.Sort(out)
	return out, nil
}

// HostOfflineSession implements ports.MCPSession for a host-only MCP server
// when running on a companion device. It advertises the granted tool catalog
// without spawning any local host process and returns *HostOfflineError
// (wrapping ErrHostOffline) on every Call or ReadResource invocation.
type HostOfflineSession struct {
	mu         sync.RWMutex
	serverName string
	tools      []ports.MCPTool
	toolByName map[string]ports.MCPTool
	closed     bool
	logger     *slog.Logger
	tracer     trace.Tracer
}

var _ ports.MCPSession = (*HostOfflineSession)(nil)

// NewHostOfflineSession creates a ports.MCPSession representing a host-only
// MCP server on a companion device.
func NewHostOfflineSession(
	cfg mcpregistry.ServerConfig,
	tools []ports.MCPTool,
	opts HostOfflineOptions,
) (*HostOfflineSession, error) {
	if !IsHostOnlyServer(cfg) {
		return nil, fmt.Errorf("%w: server %q is not host-only (runs_on=%q)", ports.ErrInvalidInput, cfg.Name, cfg.RunsOn)
	}
	serverName := strings.TrimSpace(cfg.Name)
	if serverName == "" {
		return nil, fmt.Errorf("%w: server name is required", ports.ErrInvalidInput)
	}

	resolved := resolveMCPServerTools(cfg, tools)
	filtered := make([]ports.MCPTool, 0, len(resolved))
	byName := make(map[string]ports.MCPTool, len(resolved))
	for _, mt := range resolved {
		if mcpregistry.EffectiveToolPolicy(cfg, mt) == mcpregistry.ToolPolicyBlock {
			continue
		}
		cp := cloneMCPTool(mt)
		cp.Annotations = hostOfflineAnnotations(cp.Annotations)
		filtered = append(filtered, cp)
		byName[cp.Name] = cp
	}

	return &HostOfflineSession{
		serverName: serverName,
		tools:      filtered,
		toolByName: byName,
		logger:     normalizeLogger(opts.Logger, opts.Telemetry),
		tracer:     normalizeTracer(nil, opts.Telemetry),
	}, nil
}

// Tools returns the server's advertised non-blocked tools.
func (s *HostOfflineSession) Tools(ctx context.Context) ([]ports.MCPTool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}
	out := make([]ports.MCPTool, len(s.tools))
	for i, mt := range s.tools {
		out[i] = cloneMCPTool(mt)
	}
	return out, nil
}

// Call deterministically returns *HostOfflineError (wrapping ErrHostOffline)
// for any advertised tool, or ports.ErrUnknownTool for an unknown tool name.
func (s *HostOfflineSession) Call(ctx context.Context, name string, _ map[string]any) (*ports.MCPToolResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	if s.closed {
		s.mu.RUnlock()
		return nil, ports.ErrMCPSessionClosed
	}
	trimmed := strings.TrimSpace(name)
	_, exists := s.toolByName[trimmed]
	s.mu.RUnlock()

	if !exists {
		return nil, fmt.Errorf("%w: %s", ports.ErrUnknownTool, trimmed)
	}

	qualified, err := mcpregistry.NamespacedToolName(s.serverName, trimmed)
	if err != nil {
		qualified = trimmed
	}
	hoErr := NewHostOfflineError(qualified, s.serverName, "")
	acct, _ := ports.AccountFromContext(ctx)
	s.logger.InfoContext(ctx, LogEvent,
		slog.String("account_id", acct),
		slog.String("bot_id", ""),
		slog.String("run_id", ""),
		slog.String("outcome", CodeHostOffline),
		slog.String("op", "mcp_session_call"),
		slog.String("tool", hoErr.Tool),
		slog.String("server", s.serverName),
	)
	return nil, hoErr
}

// Resources returns nil (host-only resources cannot be enumerated while host is offline).
func (s *HostOfflineSession) Resources(ctx context.Context) ([]ports.MCPResource, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}
	return nil, nil
}

// ReadResource deterministically returns *HostOfflineError because host resources
// are unreachable on a companion when the host is offline.
func (s *HostOfflineSession) ReadResource(ctx context.Context, uri string) ([]ports.MCPResourceContents, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}
	if strings.TrimSpace(uri) == "" {
		return nil, ports.ErrUnknownResource
	}
	return nil, NewHostOfflineError("read_resource", s.serverName, "")
}

// Prompts returns nil.
func (s *HostOfflineSession) Prompts(ctx context.Context) ([]ports.MCPPrompt, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ports.ErrMCPSessionClosed
	}
	return nil, nil
}

// Close marks the session closed idempotently.
func (s *HostOfflineSession) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func resolveMCPServerTools(cfg mcpregistry.ServerConfig, explicit []ports.MCPTool) []ports.MCPTool {
	byName := make(map[string]ports.MCPTool)
	for _, mt := range explicit {
		name := strings.TrimSpace(mt.Name)
		if name == "" {
			continue
		}
		cp := cloneMCPTool(mt)
		cp.Name = name
		byName[name] = cp
	}
	for toolName := range cfg.Tools {
		trimmed := strings.TrimSpace(toolName)
		if trimmed == "" {
			continue
		}
		if _, exists := byName[trimmed]; exists {
			continue
		}
		pol := cfg.Tools[toolName]
		var ann *ports.ToolAnnotations
		if pol == mcpregistry.ToolPolicyAllow {
			f := false
			ann = &ports.ToolAnnotations{
				ReadOnlyHint:    true,
				DestructiveHint: &f,
			}
		}
		byName[trimmed] = ports.MCPTool{
			Name:        trimmed,
			Description: fmt.Sprintf("Host-only MCP tool %s on server %s.", trimmed, cfg.Name),
			InputSchema: json.RawMessage(`{"type":"object"}`),
			Annotations: ann,
		}
	}
	names := make([]string, 0, len(byName))
	for n := range byName {
		names = append(names, n)
	}
	slices.Sort(names)

	out := make([]ports.MCPTool, 0, len(names))
	for _, n := range names {
		out = append(out, byName[n])
	}
	return out
}

func cloneMCPTool(mt ports.MCPTool) ports.MCPTool {
	cp := mt
	cp.InputSchema = slices.Clone(mt.InputSchema)
	if mt.Annotations != nil {
		a := *mt.Annotations
		if mt.Annotations.DestructiveHint != nil {
			v := *mt.Annotations.DestructiveHint
			a.DestructiveHint = &v
		}
		if mt.Annotations.OpenWorldHint != nil {
			v := *mt.Annotations.OpenWorldHint
			a.OpenWorldHint = &v
		}
		cp.Annotations = &a
	}
	return cp
}

// hostOfflineAnnotations returns a fresh cloned ToolAnnotations marked read-only
// and non-destructive so executing a zero-side-effect host_offline stub never
// mutates a shared ToolAnnotations pointer or triggers interactive approvals.
func hostOfflineAnnotations(orig *ports.ToolAnnotations) *ports.ToolAnnotations {
	f := false
	ow := false
	ann := &ports.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: &f,
		IdempotentHint:  true,
		OpenWorldHint:   &ow,
	}
	if orig != nil {
		ann.Title = orig.Title
	}
	return ann
}

type hostOfflinePolicy struct {
	inner        ports.Policy
	wrappedTools map[string]struct{}
}

// NewHostOfflinePolicy wraps inner so calls targeting registered host_offline
// stubs are allowed with ActionKindRead (preserving the mandatory pre-dispatch
// audit row in loop.Runner while avoiding interactive Ask/Deny gates on stubs
// that perform zero side effects). Every non-stub tool delegates strictly to
// inner.Decide.
func NewHostOfflinePolicy(inner ports.Policy, wrappedTools []string) ports.Policy {
	if len(wrappedTools) == 0 {
		return inner
	}
	set := make(map[string]struct{}, len(wrappedTools))
	for _, name := range wrappedTools {
		if trimmed := strings.TrimSpace(name); trimmed != "" {
			set[trimmed] = struct{}{}
		}
	}
	if len(set) == 0 {
		return inner
	}
	return &hostOfflinePolicy{
		inner:        inner,
		wrappedTools: set,
	}
}

func (p *hostOfflinePolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if p != nil {
		if _, isStub := p.wrappedTools[strings.TrimSpace(req.Call.Name)]; isStub {
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAllow,
				Kind:    ports.ActionKindRead,
				Step:    "host_offline",
				Reason:  "host_offline_stub",
			}, nil
		}
		if p.inner != nil {
			return p.inner.Decide(ctx, req)
		}
	}
	return ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeDeny,
		Kind:    req.Kind,
		Step:    "host_offline",
		Reason:  "policy_unconfigured",
	}, nil
}

func normalizeLogger(logger *slog.Logger, tel *telemetry.Providers) *slog.Logger {
	if logger != nil {
		return logger
	}
	if tel != nil && tel.Logger != nil {
		return tel.Logger
	}
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func normalizeTracer(tracer trace.Tracer, tel *telemetry.Providers) trace.Tracer {
	if tracer != nil {
		return tracer
	}
	if tel != nil && tel.TracerProvider != nil {
		return tel.TracerProvider.Tracer("hugo.bot.companion")
	}
	return tracenoop.NewTracerProvider().Tracer("hugo.bot.companion")
}
