package loop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/pkg/ports"
)

var (
	// ErrUnknownTool is returned by ToolRegistry.Dispatch when a model invokes a tool name
	// that is not registered in the active registry.
	ErrUnknownTool = errors.New("loop: unknown tool")
)

// ToolClass classifies where a tool originates for bounded-cardinality telemetry
// (`hugo.tool.calls` attribute `tool_class` per docs/spec/OBSERVABILITY.md).
type ToolClass string

const (
	// ToolClassBuiltin marks built-in bot tools (shell, filesystem, browser, memory, roster).
	ToolClassBuiltin ToolClass = "builtin"
	// ToolClassSkill marks tools contributed by installed skills.
	ToolClassSkill ToolClass = "skill"
	// ToolClassMCP marks tools discovered from an attached MCP server session.
	ToolClassMCP ToolClass = "mcp"
	// ToolClassCustom marks extension or caller-supplied custom tools.
	ToolClassCustom ToolClass = "custom"
)

// normalizeToolClass clamps arbitrary values into the bounded telemetry vocabulary
// so tool names or entity IDs can never leak into metric attributes.
func normalizeToolClass(c ToolClass) ToolClass {
	switch c {
	case ToolClassBuiltin, ToolClassSkill, ToolClassMCP, ToolClassCustom:
		return c
	default:
		return ToolClassBuiltin
	}
}

// ToolContext carries execution metadata passed into a ToolHandler after the policy gate
// approves the call and the audit row has been durably recorded.
type ToolContext struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	Origin         string
	Call           ports.ToolCall
	Decision       ports.PolicyDecision
	// PolicyApproved is true when loop.Runner already ran Policy.Decide,
	// awaited any required human approval, and durably recorded the audit row.
	PolicyApproved bool
	// Mode carries the effective PolicyMode evaluated by loop.Runner.
	Mode ports.PolicyMode
	// Tainted reports whether the active turn context has consumed untrusted data.
	Tainted bool
}

// ToolResult is returned by a ToolHandler after executing a single tool call.
type ToolResult struct {
	// Content is the textual result fed back to the model as a tool_result block.
	Content string
	// IsError indicates the tool executed but returned an application-level failure.
	IsError bool
	// Untrusted marks output that originated from external or untrusted content (web pages,
	// emails, files, MCP servers, other bots) so TurnContext wraps it and taints the run.
	Untrusted bool
	// Source names the untrusted origin class (for example "mcp", "browser", "file").
	Source string
	// Summary is a short, non-secret description safe for tool.finished event payloads.
	Summary string
	// ResultRef is an optional workspace path or artifact reference recorded on tool.finished.
	ResultRef string
	// Metadata carries optional non-secret diagnostic attributes.
	Metadata map[string]string
}

// ToolHandler executes an approved tool call.
type ToolHandler func(ctx context.Context, tc ToolContext) (ToolResult, error)

// ToolOption configures optional metadata on a registered tool.
type ToolOption func(*registeredEntry)

// WithDescription attaches a human- and model-readable tool description to the exported ToolSpec.
func WithDescription(desc string) ToolOption {
	return func(e *registeredEntry) {
		e.description = desc
	}
}

// WithInputSchema attaches the JSON Schema describing the tool's expected arguments object.
func WithInputSchema(schema json.RawMessage) ToolOption {
	return func(e *registeredEntry) {
		if len(schema) > 0 {
			e.inputSchema = slices.Clone(schema)
		}
	}
}

// WithClass sets the bounded ToolClass reported on hugo.tool.calls metrics.
func WithClass(class ToolClass) ToolOption {
	return func(e *registeredEntry) {
		e.class = normalizeToolClass(class)
	}
}

// WithUntrusted marks every result from this tool as untrusted content from source,
// ensuring contextasm wraps the tool output and taints the run regardless of handler flags.
func WithUntrusted(source string) ToolOption {
	return func(e *registeredEntry) {
		e.untrusted = true
		e.source = strings.TrimSpace(source)
	}
}

// WithActionKind supplies an explicit ActionKind override for policy classification.
// When unset, the runner classifies each call with internal/policy/kinds.Classify.
func WithActionKind(kind ports.ActionKind) ToolOption {
	return func(e *registeredEntry) {
		e.actionKind = kind
	}
}

// RegisteredTool is an immutable snapshot of a registered tool returned by Lookup.
type RegisteredTool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
	Annotations *ports.ToolAnnotations
	Class       ToolClass
	Untrusted   bool
	Source      string
	ActionKind  ports.ActionKind
	Handler     ToolHandler
}

// ClassifyKind determines the ports.ActionKind for call using either the tool's explicit
// ActionKind or internal/policy/kinds.Classify over tool name, argument names, and annotations.
func (rt RegisteredTool) ClassifyKind(call ports.ToolCall) ports.ActionKind {
	if rt.ActionKind != "" {
		return rt.ActionKind
	}
	return kinds.Classify(kinds.FromToolCall(call, rt.Annotations), nil)
}

type registeredEntry struct {
	name        string
	description string
	inputSchema json.RawMessage
	annotations *ports.ToolAnnotations
	class       ToolClass
	untrusted   bool
	source      string
	actionKind  ports.ActionKind
	handler     ToolHandler
}

func (e *registeredEntry) snapshot() RegisteredTool {
	return RegisteredTool{
		Name:        e.name,
		Description: e.description,
		InputSchema: slices.Clone(e.inputSchema),
		Annotations: cloneToolAnnotations(e.annotations),
		Class:       e.class,
		Untrusted:   e.untrusted,
		Source:      e.source,
		ActionKind:  e.actionKind,
		Handler:     e.handler,
	}
}

// ToolRegistry holds the tools available to a bot run. Built-in tools, skills, and MCP
// sessions register handlers into the same registry so every invocation passes through
// the runner's policy gate and audit trail uniformly.
type ToolRegistry struct {
	mu    sync.RWMutex
	tools map[string]*registeredEntry
}

// NewToolRegistry constructs an empty, concurrency-safe ToolRegistry.
func NewToolRegistry() *ToolRegistry {
	return &ToolRegistry{
		tools: make(map[string]*registeredEntry),
	}
}

// Register adds a named tool handler and its optional annotations to the registry.
// Returns ports.ErrInvalidInput when name is empty or handler is nil, and ports.ErrConflict
// when a tool with the same name is already registered.
func (r *ToolRegistry) Register(
	name string,
	handler ToolHandler,
	annotations *ports.ToolAnnotations,
	opts ...ToolOption,
) error {
	return r.put(name, handler, annotations, false, opts...)
}

// Replace registers or overwrites a named tool handler and its annotations.
func (r *ToolRegistry) Replace(
	name string,
	handler ToolHandler,
	annotations *ports.ToolAnnotations,
	opts ...ToolOption,
) error {
	return r.put(name, handler, annotations, true, opts...)
}

func (r *ToolRegistry) put(
	name string,
	handler ToolHandler,
	annotations *ports.ToolAnnotations,
	overwrite bool,
	opts ...ToolOption,
) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("%w: tool name is required", ports.ErrInvalidInput)
	}
	if handler == nil {
		return fmt.Errorf("%w: tool handler is required for %q", ports.ErrInvalidInput, trimmed)
	}

	entry := &registeredEntry{
		name:        trimmed,
		annotations: cloneToolAnnotations(annotations),
		class:       ToolClassBuiltin,
		handler:     handler,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(entry)
		}
	}
	entry.class = normalizeToolClass(entry.class)

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]*registeredEntry)
	}
	if !overwrite {
		if _, exists := r.tools[trimmed]; exists {
			return fmt.Errorf("%w: tool %q already registered", ports.ErrConflict, trimmed)
		}
	}
	r.tools[trimmed] = entry
	return nil
}

// Unregister removes a tool by name and reports whether it existed.
func (r *ToolRegistry) Unregister(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.tools[name]; !ok {
		return false
	}
	delete(r.tools, name)
	return true
}

// RegisterMCP queries session.Tools and registers every discovered MCP tool atomically
// under `<serverName>__<toolName>` (or `<toolName>` when serverName is empty). Every
// MCP tool is tagged ToolClassMCP and marked untrusted so its output always triggers
// contextasm untrusted wrapping and run tainting.
func (r *ToolRegistry) RegisterMCP(
	ctx context.Context,
	serverName string,
	session ports.MCPSession,
) (int, error) {
	if session == nil {
		return 0, fmt.Errorf("%w: mcp session is required", ports.ErrInvalidInput)
	}
	mcpTools, err := session.Tools(ctx)
	if err != nil {
		return 0, fmt.Errorf("loop: list mcp tools for %q: %w", serverName, err)
	}

	prefix := strings.TrimSpace(serverName)
	staged := make([]*registeredEntry, 0, len(mcpTools))
	seen := make(map[string]struct{}, len(mcpTools))
	for _, mt := range mcpTools {
		toolName := strings.TrimSpace(mt.Name)
		if toolName == "" {
			return 0, fmt.Errorf("%w: mcp tool name is empty", ports.ErrInvalidInput)
		}
		regName := toolName
		if prefix != "" {
			regName = prefix + "__" + toolName
		}
		if _, dup := seen[regName]; dup {
			return 0, fmt.Errorf("%w: duplicate mcp tool %q", ports.ErrConflict, regName)
		}
		seen[regName] = struct{}{}

		remoteName := toolName
		src := "mcp"
		if prefix != "" {
			src = "mcp:" + prefix
		}
		handler := func(callCtx context.Context, tc ToolContext) (ToolResult, error) {
			args, parseErr := decodeMCPArgs(tc.Call.Arguments)
			if parseErr != nil {
				return ToolResult{
					Content:   fmt.Sprintf("invalid tool arguments: %v", parseErr),
					IsError:   true,
					Untrusted: true,
					Source:    src,
				}, nil
			}
			res, callErr := session.Call(callCtx, remoteName, args)
			if callErr != nil {
				return ToolResult{
					Content:   callErr.Error(),
					IsError:   true,
					Untrusted: true,
					Source:    src,
				}, callErr
			}
			return ToolResult{
				Content:   formatMCPResult(res),
				IsError:   res != nil && res.IsError,
				Untrusted: true,
				Source:    src,
			}, nil
		}

		staged = append(staged, &registeredEntry{
			name:        regName,
			description: mt.Description,
			inputSchema: slices.Clone(mt.InputSchema),
			annotations: cloneToolAnnotations(mt.Annotations),
			class:       ToolClassMCP,
			untrusted:   true,
			source:      src,
			handler:     handler,
		})
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.tools == nil {
		r.tools = make(map[string]*registeredEntry)
	}
	for _, entry := range staged {
		if _, exists := r.tools[entry.name]; exists {
			return 0, fmt.Errorf("%w: tool %q already registered", ports.ErrConflict, entry.name)
		}
	}
	for _, entry := range staged {
		r.tools[entry.name] = entry
	}
	return len(staged), nil
}

// Lookup returns a defensive snapshot of the named tool, if registered.
func (r *ToolRegistry) Lookup(name string) (RegisteredTool, bool) {
	if r == nil {
		return RegisteredTool{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	entry, ok := r.tools[name]
	if !ok {
		return RegisteredTool{}, false
	}
	return entry.snapshot(), true
}

// Names returns all registered tool names in deterministic ascending order.
func (r *ToolRegistry) Names() []string {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// Specs returns all registered tools as sorted ports.ToolSpec descriptors for context assembly.
func (r *ToolRegistry) Specs() []ports.ToolSpec {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.tools))
	for name := range r.tools {
		names = append(names, name)
	}
	slices.Sort(names)

	specs := make([]ports.ToolSpec, 0, len(names))
	for _, name := range names {
		e := r.tools[name]
		schema := slices.Clone(e.inputSchema)
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		specs = append(specs, ports.ToolSpec{
			Name:        e.name,
			Description: e.description,
			InputSchema: schema,
		})
	}
	return specs
}

// Dispatch invokes the registered handler for tc.Call.Name. It never panics out to the caller
// and preserves the registration's Untrusted/Source markers even if a handler omits them.
func (r *ToolRegistry) Dispatch(ctx context.Context, tc ToolContext) (res ToolResult, err error) {
	reg, ok := r.Lookup(tc.Call.Name)
	if !ok {
		return ToolResult{
			Content: fmt.Sprintf("unknown tool %q", tc.Call.Name),
			IsError: true,
		}, fmt.Errorf("%w: %q", ErrUnknownTool, tc.Call.Name)
	}

	defer func() {
		if rec := recover(); rec != nil {
			err = fmt.Errorf("loop: tool %q panicked: %v", tc.Call.Name, rec)
			res = ToolResult{
				Content:   fmt.Sprintf("tool %q failed unexpectedly", tc.Call.Name),
				IsError:   true,
				Untrusted: reg.Untrusted,
				Source:    reg.Source,
			}
		}
	}()

	res, err = reg.Handler(ctx, tc)
	if reg.Untrusted {
		res.Untrusted = true
		if res.Source == "" {
			res.Source = reg.Source
		}
	}
	if err != nil && !res.IsError {
		res.IsError = true
	}
	if err != nil && res.Content == "" {
		res.Content = err.Error()
	}
	return res, err
}

// Denied builds the tool output returned to the model when policy or human approval refuses
// a tool call so the model can observe the denial and respond without executing the side effect.
func Denied(call ports.ToolCall, reason string) ports.ToolOutput {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" {
		trimmed = "action denied by policy"
	}
	return ports.ToolOutput{
		ToolCallID: call.ID,
		ToolName:   call.Name,
		Content:    fmt.Sprintf("Tool call %q denied: %s", call.Name, trimmed),
		IsError:    true,
	}
}

func cloneToolAnnotations(ann *ports.ToolAnnotations) *ports.ToolAnnotations {
	if ann == nil {
		return nil
	}
	cp := *ann
	return &cp
}

func decodeMCPArgs(raw json.RawMessage) (map[string]any, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}, nil
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = map[string]any{}
	}
	return out, nil
}

func formatMCPResult(res *ports.MCPToolResult) string {
	if res == nil || len(res.Content) == 0 {
		return ""
	}
	parts := make([]string, 0, len(res.Content))
	for _, item := range res.Content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		} else if len(item.Data) > 0 {
			parts = append(parts, string(item.Data))
		}
	}
	return strings.Join(parts, "\n")
}
