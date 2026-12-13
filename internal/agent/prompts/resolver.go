// Package prompts provides the code-defaults implementation of
// collab.PromptResolver (CAP-AGENT-PIPELINE-01) and top-level helpers for
// resolving and rendering HuGo's prompt slot catalog without database access.
package prompts

import (
	"context"
	"fmt"

	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// Untrusted re-exports render.Untrusted so callers can type untrusted values
// as prompts.Untrusted per docs/spec/PROMPTS.md §5.
type Untrusted = render.Untrusted

// Fence wraps untrusted text in the canonical defused <untrusted_content> fence.
func Fence(value any, source string, trustOpt ...string) string {
	return render.Fence(value, source, trustOpt...)
}

// DefaultResolver implements collab.PromptResolver using only the code-defined
// catalog defaults (no database required). Used in unit tests, offline defaults,
// and when HUGO_PROMPT_OVERRIDES_ENABLED=false.
type DefaultResolver struct{}

// NewDefaultResolver constructs a code-defaults collab.PromptResolver.
func NewDefaultResolver() *DefaultResolver {
	return &DefaultResolver{}
}

var _ collab.PromptResolver = (*DefaultResolver)(nil)

// Render resolves slotID from the code catalog and renders its default template
// with vars using strict missingkey=error validation and untrusted fencing.
func (r *DefaultResolver) Render(ctx context.Context, _ collab.PromptScope, slotID string, vars map[string]any) (collab.RenderedSlot, error) {
	if err := ctx.Err(); err != nil {
		return collab.RenderedSlot{}, err
	}
	slot, ok := catalog.Lookup(slotID)
	if !ok {
		return collab.RenderedSlot{}, fmt.Errorf("%w: %s", collab.ErrUnknownSlot, slotID)
	}
	layers := []collab.PromptLayer{
		{
			ScopeKind:  string(catalog.ScopePlatform),
			ScopeID:    "",
			OverrideID: "builtin:" + slot.ID,
			Version:    1,
			Mode:       "replace",
		},
	}
	return render.Render(slot, slot.DefaultTemplate, vars, layers)
}

// ApplyOverride enforces locked-slot rules and merges an override template onto
// base text according to mode (replace, append, prepend, disable).
func ApplyOverride(slot catalog.Slot, scopeKind catalog.ScopeKind, mode, base, override string) (merged string, disabled bool, err error) {
	if err := catalog.CheckOverrideAllowed(slot, scopeKind, mode); err != nil {
		return "", false, err
	}
	switch mode {
	case "replace":
		return override, false, nil
	case "append":
		if base == "" {
			return override, false, nil
		}
		if override == "" {
			return base, false, nil
		}
		return base + "\n\n" + override, false, nil
	case "prepend":
		if base == "" {
			return override, false, nil
		}
		if override == "" {
			return base, false, nil
		}
		return override + "\n\n" + base, false, nil
	case "disable":
		return "", true, nil
	default:
		return "", false, fmt.Errorf("prompts: unsupported merge mode %q", mode)
	}
}
