package showcase

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// RegisterTools exposes exactly the template's tool bindings to a bot run.
// Connector tools dispatch to the integration's MCP session, are classified
// with the catalog ActionKind (never weaker than kinds.Classify) and are
// marked untrusted so their output taints the run. Builtins dispatch to the
// supplied handlers. Every call still passes the runner's policy gate and
// audit row before dispatch.
func RegisterTools(
	ctx context.Context,
	reg *loop.ToolRegistry,
	bindings []ToolBinding,
	sessions map[string]ports.MCPSession,
	builtins map[string]loop.ToolHandler,
) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	advertised := map[string]map[string]ports.MCPTool{}
	var missing []string
	for _, b := range bindings {
		ann := &ports.ToolAnnotations{ReadOnlyHint: b.ReadOnly}
		if b.Builtin {
			h, ok := builtins[b.Name]
			if !ok || h == nil {
				missing = append(missing, b.Name)
				continue
			}
			if err := reg.Register(b.Name, h, ann, loop.WithActionKind(b.Kind), loop.WithDescription(b.Purpose)); err != nil {
				return err
			}
			continue
		}
		sess, ok := sessions[b.Integration]
		if !ok || sess == nil {
			missing = append(missing, "mcp:"+b.Integration)
			continue
		}
		tools, ok := advertised[b.Integration]
		if !ok {
			list, err := sess.Tools(ctx)
			if err != nil {
				return fmt.Errorf("showcase: list %s tools: %w", b.Integration, err)
			}
			tools = make(map[string]ports.MCPTool, len(list))
			for _, t := range list {
				tools[t.Name] = t
			}
			advertised[b.Integration] = tools
		}
		mt, ok := tools[b.Tool]
		if !ok {
			return fmt.Errorf("%w: %s does not advertise %q", ports.ErrNotFound, b.Integration, b.Tool)
		}
		source := "mcp:" + b.Integration
		remote := b.Tool
		handler := func(callCtx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
			args, err := decodeArgs(tc.Call.Arguments)
			if err != nil {
				return loop.ToolResult{Content: "invalid tool arguments", IsError: true, Untrusted: true, Source: source}, nil
			}
			res, err := sess.Call(callCtx, remote, args)
			if err != nil {
				return loop.ToolResult{Content: err.Error(), IsError: true, Untrusted: true, Source: source}, err
			}
			return loop.ToolResult{
				Content:   resultText(res),
				IsError:   res != nil && res.IsError,
				Untrusted: true,
				Source:    source,
				Summary:   b.Name,
			}, nil
		}
		opts := []loop.ToolOption{
			loop.WithActionKind(b.Kind),
			loop.WithUntrusted(source),
			loop.WithClass(loop.ToolClassMCP),
			loop.WithDescription(firstNonEmpty(mt.Description, b.Purpose)),
		}
		if len(mt.InputSchema) > 0 {
			opts = append(opts, loop.WithInputSchema(mt.InputSchema))
		}
		if err := reg.Register(b.Name, handler, ann, opts...); err != nil {
			return err
		}
	}
	if len(missing) > 0 {
		slices.Sort(missing)
		return fmt.Errorf("%w: no runtime for %s", ports.ErrNotFound, strings.Join(slices.Compact(missing), ", "))
	}
	return nil
}

// MCPToolCaller runs pre-AI check tools (`<integration>__<tool>`) directly on
// the integration's MCP session, without a model call.
type MCPToolCaller struct {
	Sessions map[string]ports.MCPSession
}

// CallTool implements ToolCaller. It returns the tool's structured content, or
// its first text item when the server sends no structured content.
func (c MCPToolCaller) CallTool(ctx context.Context, _, _, tool string, args map[string]any) (json.RawMessage, error) {
	integration, name, ok := strings.Cut(tool, "__")
	if !ok || integration == "" || name == "" {
		return nil, fmt.Errorf("%w: check tool %q is not <integration>__<tool>", ports.ErrInvalidInput, tool)
	}
	sess, ok := c.Sessions[integration]
	if !ok || sess == nil {
		return nil, fmt.Errorf("%w: no MCP session for %q", ports.ErrNotFound, integration)
	}
	res, err := sess.Call(ctx, name, args)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, fmt.Errorf("%w: %s returned no result", ports.ErrInvalidInput, tool)
	}
	if res.IsError {
		return nil, fmt.Errorf("%w: %s reported an error", ports.ErrInvalidInput, tool)
	}
	if len(res.StructuredContent) > 0 {
		return res.StructuredContent, nil
	}
	for _, item := range res.Content {
		if item.Text != "" {
			return json.RawMessage(item.Text), nil
		}
	}
	return nil, fmt.Errorf("%w: %s returned no content", ports.ErrInvalidInput, tool)
}

// ReadOnlyTools returns the predicate RegisterChecks needs: only read-kind
// connector bindings may run as pre-AI checks.
func ReadOnlyTools(bindings []ToolBinding) func(string) bool {
	set := map[string]struct{}{}
	for _, b := range bindings {
		if b.ReadOnly && b.Integration != "" {
			set[b.Name] = struct{}{}
		}
	}
	return func(tool string) bool {
		_, ok := set[tool]
		return ok
	}
}

func decodeArgs(raw json.RawMessage) (map[string]any, error) {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return map[string]any{}, nil
	}
	var args map[string]any
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

func resultText(res *ports.MCPToolResult) string {
	if res == nil {
		return ""
	}
	parts := make([]string, 0, len(res.Content))
	for _, item := range res.Content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		}
	}
	if len(parts) == 0 && len(res.StructuredContent) > 0 {
		return string(res.StructuredContent)
	}
	return strings.Join(parts, "\n")
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
