package showcase

import (
	"context"
	"fmt"
	"strings"

	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ToolBinding is a resolved ToolRef: the name the tool is registered under in
// the bot's loop.ToolRegistry and the action kind the policy engine gates it as.
type ToolBinding struct {
	// Name is `<integration>__<tool>` for connector tools (the loop's MCP naming)
	// or the built-in tool name.
	Name        string           `json:"name"`
	Integration string           `json:"integration,omitempty"`
	Tool        string           `json:"tool"`
	Builtin     bool             `json:"builtin"`
	Kind        ports.ActionKind `json:"kind"`
	ReadOnly    bool             `json:"read_only"`
	// CatalogAsk reports that the integration catalog defaults this tool to `ask`.
	CatalogAsk bool   `json:"catalog_ask"`
	Purpose    string `json:"purpose"`
}

// builtinKinds is the declared action kind for each built-in bot tool a
// showcase template may bind. Classification can only make these stricter.
var builtinKinds = map[string]ports.ActionKind{
	"browser_open":       ports.ActionKindRead,
	"browser_navigate":   ports.ActionKindRead,
	"browser_snapshot":   ports.ActionKindRead,
	"browser_extract":    ports.ActionKindRead,
	"browser_screenshot": ports.ActionKindRead,
	"browser_type":       ports.ActionKindChange,
	"browser_select":     ports.ActionKindChange,
	"browser_upload":     ports.ActionKindChange,
	"browser_click":      ports.ActionKindChange,
	"credential_use":     ports.ActionKindChange,
	"skill_use":          ports.ActionKindChange,
	"skill_run_script":   ports.ActionKindExec,
	"file_read":          ports.ActionKindRead,
	"file_write":         ports.ActionKindChange,
	"memory_read":        ports.ActionKindRead,
	"memory_write":       ports.ActionKindChange,
	"web_search":         ports.ActionKindRead,
	"web_fetch":          ports.ActionKindRead,
	"message_bot":        ports.ActionKindChange,
	"spawn_subagents":    ports.ActionKindChange,
}

// IsKnownBuiltin reports whether name is a built-in tool templates may bind.
func IsKnownBuiltin(name string) bool {
	_, ok := builtinKinds[name]
	return ok
}

// ConnectorToolName returns the loop registry name for a connector tool.
func ConnectorToolName(integration, tool string) string {
	return integration + "__" + tool
}

func catalogKind(k intcatalog.ActionKind) (ports.ActionKind, error) {
	switch k {
	case intcatalog.ActionKindRead:
		return ports.ActionKindRead, nil
	case intcatalog.ActionKindChange:
		return ports.ActionKindChange, nil
	case intcatalog.ActionKindSend:
		return ports.ActionKindSend, nil
	case intcatalog.ActionKindPay:
		return ports.ActionKindPay, nil
	case intcatalog.ActionKindDelete:
		return ports.ActionKindDelete, nil
	case intcatalog.ActionKindExec:
		return ports.ActionKindExec, nil
	case intcatalog.ActionKindAuth:
		return ports.ActionKindCredentialChange, nil
	default:
		return "", fmt.Errorf("%w: unsupported catalog action_kind %q", ErrInvalidManifest, k)
	}
}

func kindRank(k ports.ActionKind) int {
	switch {
	case k == ports.ActionKindRead:
		return 0
	case k == ports.ActionKindChange:
		return 1
	case k == ports.ActionKindExec:
		return 2
	case k.AlwaysAsks():
		return 3
	default:
		return 1
	}
}

// effectiveKind mirrors the policy engine: the structural classifier can
// escalate a declared kind to an always-ask kind or exec, never downgrade it.
func effectiveKind(name string, declared ports.ActionKind) ports.ActionKind {
	var ann *ports.ToolAnnotations
	if declared == ports.ActionKindRead {
		ann = &ports.ToolAnnotations{ReadOnlyHint: true}
	}
	classified := kinds.Classify(kinds.FromToolCall(ports.ToolCall{Name: name}, ann), nil)
	if kindRank(classified) > kindRank(declared) {
		return classified
	}
	return declared
}

// ResolveTools resolves every ToolRef in m against the integration catalog and
// the built-in table.
func ResolveTools(ctx context.Context, m Manifest, integrations *intcatalog.Catalog) ([]ToolBinding, error) {
	if integrations == nil {
		return nil, fmt.Errorf("%w: integration catalog is required", ErrInvalidManifest)
	}
	out := make([]ToolBinding, 0, len(m.Tools))
	seen := make(map[string]struct{}, len(m.Tools))
	for i, ref := range m.Tools {
		var b ToolBinding
		switch {
		case ref.Builtin != "" && ref.Integration == "" && ref.Tool == "":
			declared, ok := builtinKinds[ref.Builtin]
			if !ok {
				return nil, fmt.Errorf("%w: %s tools[%d]: unknown builtin %q", ErrInvalidManifest, m.ID, i, ref.Builtin)
			}
			b = ToolBinding{Name: ref.Builtin, Tool: ref.Builtin, Builtin: true, Kind: effectiveKind(ref.Builtin, declared)}
		case ref.Builtin == "" && ref.Integration != "" && ref.Tool != "":
			manifest, err := integrations.GetManifest(ctx, ref.Integration)
			if err != nil {
				return nil, fmt.Errorf("%w: %s tools[%d]: integration %q: %v", ErrInvalidManifest, m.ID, i, ref.Integration, err)
			}
			found := false
			for _, t := range manifest.Tools {
				if t.Name != ref.Tool {
					continue
				}
				declared, err := catalogKind(t.ActionKind)
				if err != nil {
					return nil, err
				}
				name := ConnectorToolName(ref.Integration, ref.Tool)
				b = ToolBinding{
					Name:        name,
					Integration: ref.Integration,
					Tool:        ref.Tool,
					Kind:        effectiveKind(name, declared),
					CatalogAsk:  t.Policy == registry.ToolPolicyAsk,
				}
				found = true
				break
			}
			if !found {
				return nil, fmt.Errorf("%w: %s tools[%d]: integration %q has no tool %q", ErrInvalidManifest, m.ID, i, ref.Integration, ref.Tool)
			}
		default:
			return nil, fmt.Errorf("%w: %s tools[%d]: set either builtin or integration+tool", ErrInvalidManifest, m.ID, i)
		}
		b.ReadOnly = b.Kind == ports.ActionKindRead
		b.Purpose = strings.TrimSpace(ref.Purpose)
		if _, dup := seen[b.Name]; dup {
			return nil, fmt.Errorf("%w: %s tools[%d]: duplicate tool %q", ErrInvalidManifest, m.ID, i, b.Name)
		}
		seen[b.Name] = struct{}{}
		out = append(out, b)
	}
	return out, nil
}
