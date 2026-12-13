// Package registry implements the database-backed collab.PromptResolver with
// scope-chain merging (default -> platform -> account -> bot -> channel|board
// -> routine -> task), locked-slot enforcement, cache invalidation on
// prompt.override.changed, and the HUGO_PROMPT_OVERRIDES_ENABLED kill switch
// (CR-018 / CAP-AGENT-PIPELINE-02).
package registry

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/hugo-ai/hugo/internal/agent/prompts"
	"github.com/hugo-ai/hugo/internal/agent/prompts/catalog"
	"github.com/hugo-ai/hugo/internal/agent/prompts/render"
	promptstore "github.com/hugo-ai/hugo/internal/store/prompts"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/collab"
)

// EnvOverridesEnabled is the runtime kill switch disabling all DB prompt
// overrides when set to "false" or "0".
const EnvOverridesEnabled = "HUGO_PROMPT_OVERRIDES_ENABLED"

// OverrideReader is the minimal read subset of *promptstore.Store consumed by Resolver.
type OverrideReader interface {
	ListActiveForResolution(ctx context.Context, accountID string, scope collab.PromptScope, slotID string) ([]promptstore.PromptOverride, error)
	GetByIDs(ctx context.Context, ids []string) ([]promptstore.PromptOverride, error)
}

var _ OverrideReader = (*promptstore.Store)(nil)

// EffectiveLayer describes one resolved layer in an EffectiveSlot.
type EffectiveLayer struct {
	Level      catalog.ScopeKind
	ScopeID    string
	OverrideID string
	Version    int64
	Mode       string
	Checksum   string
}

// EffectiveSlot holds the resolved unrendered template chain for one slot.
type EffectiveSlot struct {
	Slot        catalog.Slot
	Layers      []EffectiveLayer
	Template    string
	Checksum    string
	Disabled    bool
	VarsDefault map[string]any
}

// Option configures a Resolver.
type Option func(*Resolver)

// WithOverridesEnabled overrides the HUGO_PROMPT_OVERRIDES_ENABLED kill switch.
func WithOverridesEnabled(enabled bool) Option {
	return func(r *Resolver) {
		r.enabledOverride = &enabled
	}
}

type cacheKey struct {
	accountID string
	botID     string
	channelID string
	boardID   string
	routineID string
	taskSlug  string
	slotID    string
}

// Resolver resolves and renders catalog slots using active database overrides.
type Resolver struct {
	reader          OverrideReader
	enabledOverride *bool

	mu    sync.RWMutex
	cache map[cacheKey]EffectiveSlot
}

// New constructs a DB-backed collab.PromptResolver. When reader is nil,
// Resolver gracefully falls back to code defaults.
func New(reader OverrideReader, opts ...Option) *Resolver {
	r := &Resolver{
		reader: reader,
		cache:  make(map[cacheKey]EffectiveSlot),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(r)
		}
	}
	return r
}

var _ collab.PromptResolver = (*Resolver)(nil)

// OverridesEnabled reports whether database prompt overrides are active.
func (r *Resolver) OverridesEnabled() bool {
	if r != nil && r.enabledOverride != nil {
		return *r.enabledOverride
	}
	raw := strings.TrimSpace(os.Getenv(EnvOverridesEnabled))
	if raw == "" {
		return true
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return true
	}
	return b
}

// Invalidate drops cached effective slots for accountID (or all accounts when
// empty) and slotID (or all slots when empty). Called on prompt.override.changed.
func (r *Resolver) Invalidate(accountID, slotID string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if accountID == "" && slotID == "" {
		clear(r.cache)
		return
	}
	for k := range r.cache {
		if accountID != "" && k.accountID != accountID {
			continue
		}
		if slotID != "" && k.slotID != slotID {
			continue
		}
		delete(r.cache, k)
	}
}

// ResolveEffective computes the merged unrendered template and provenance
// layers for slotID in scope. Optional draftOverrides are overlaid in memory
// without touching the cache (used by POST /api/v1/prompt-preview).
func (r *Resolver) ResolveEffective(ctx context.Context, scope collab.PromptScope, slotID string, draftOverrides ...promptstore.PromptOverride) (EffectiveSlot, error) {
	if err := ctx.Err(); err != nil {
		return EffectiveSlot{}, err
	}
	slot, ok := catalog.Lookup(slotID)
	if !ok {
		return EffectiveSlot{}, fmt.Errorf("%w: %s", collab.ErrUnknownSlot, slotID)
	}

	accountID, _ := ports.AccountFromContext(ctx)
	accountID = strings.TrimSpace(accountID)

	useCache := len(draftOverrides) == 0 && r.OverridesEnabled()
	key := cacheKey{
		accountID: accountID,
		botID:     scope.BotID,
		channelID: scope.ChannelID,
		boardID:   scope.BoardID,
		routineID: scope.RoutineID,
		taskSlug:  scope.TaskSlug,
		slotID:    slot.ID,
	}
	if useCache {
		r.mu.RLock()
		cached, hit := r.cache[key]
		r.mu.RUnlock()
		if hit {
			return cloneEffective(cached), nil
		}
	}

	var overrides []promptstore.PromptOverride
	if r.reader != nil && r.OverridesEnabled() {
		active, err := r.reader.ListActiveForResolution(ctx, accountID, scope, slot.ID)
		if err != nil {
			return EffectiveSlot{}, err
		}
		overrides = append(overrides, active...)
	}
	for _, d := range draftOverrides {
		if d.SlotID == slot.ID && matchesScopeOverlay(d, scope) {
			overrides = append(overrides, d)
		}
	}

	eff := mergeOverrides(slot, overrides)

	if useCache {
		r.mu.Lock()
		r.cache[key] = cloneEffective(eff)
		r.mu.Unlock()
	}
	return eff, nil
}

// Render resolves slotID for scope and renders it with vars using the strict renderer.
func (r *Resolver) Render(ctx context.Context, scope collab.PromptScope, slotID string, vars map[string]any) (collab.RenderedSlot, error) {
	return r.RenderWithDrafts(ctx, scope, slotID, vars)
}

// LoadDraftsByID fetches tenant-scoped draft overrides by ID for preview overlays.
func (r *Resolver) LoadDraftsByID(ctx context.Context, ids []string) ([]promptstore.PromptOverride, error) {
	if r == nil || r.reader == nil || len(ids) == 0 {
		return nil, nil
	}
	return r.reader.GetByIDs(ctx, ids)
}

// RenderWithDrafts resolves slotID with optional in-memory draft overrides and renders it.
func (r *Resolver) RenderWithDrafts(ctx context.Context, scope collab.PromptScope, slotID string, vars map[string]any, drafts ...promptstore.PromptOverride) (collab.RenderedSlot, error) {
	eff, err := r.ResolveEffective(ctx, scope, slotID, drafts...)
	if err != nil {
		return collab.RenderedSlot{}, err
	}
	layers := make([]collab.PromptLayer, 0, len(eff.Layers))
	for _, l := range eff.Layers {
		layers = append(layers, collab.PromptLayer{
			ScopeKind:  string(l.Level),
			ScopeID:    l.ScopeID,
			OverrideID: l.OverrideID,
			Version:    l.Version,
			Mode:       l.Mode,
		})
	}
	if eff.Disabled {
		return collab.RenderedSlot{
			SlotID:    eff.Slot.ID,
			Placement: eff.Slot.Placement,
			Text:      "",
			SHA256:    render.Checksum(""),
			Bytes:     0,
			Layers:    layers,
		}, nil
	}

	mergedVars := mergeVarsDefaults(eff.VarsDefault, vars)
	return render.Render(eff.Slot, eff.Template, mergedVars, layers)
}

func mergeOverrides(slot catalog.Slot, overrides []promptstore.PromptOverride) EffectiveSlot {
	base := slot.DefaultTemplate
	disabled := false
	varsDefault := make(map[string]any)
	layers := []EffectiveLayer{
		{
			Level:      catalog.ScopePlatform,
			ScopeID:    "",
			OverrideID: "builtin:" + slot.ID,
			Version:    1,
			Mode:       "replace",
			Checksum:   slot.DefaultChecksum(),
		},
	}

	// Group overrides by ScopeKind and apply in strict precedence order:
	// platform -> account -> bot -> channel -> board -> routine -> task.
	byKind := make(map[catalog.ScopeKind][]promptstore.PromptOverride)
	for _, ov := range overrides {
		sk := catalog.ScopeKind(ov.ScopeKind)
		byKind[sk] = append(byKind[sk], ov)
	}

	for _, sk := range catalog.ScopeOrder {
		items := byKind[sk]
		if len(items) == 0 {
			continue
		}
		// If a draft overlay is present alongside an active override at the same
		// scope, the last one (draft) wins for that scope level.
		ov := items[len(items)-1]
		merged, isDisabled, err := prompts.ApplyOverride(slot, sk, ov.Mode, base, ov.Template)
		if err != nil {
			// Defense-in-depth: silently ignore disallowed locked-slot overrides at runtime.
			continue
		}
		base = merged
		disabled = isDisabled
		for k, v := range ov.VarsDefaultMap() {
			varsDefault[k] = v
		}
		layers = append(layers, EffectiveLayer{
			Level:      sk,
			ScopeID:    ov.ScopeID,
			OverrideID: ov.ID,
			Version:    ov.Version,
			Mode:       ov.Mode,
			Checksum:   ov.Checksum,
		})
	}

	return EffectiveSlot{
		Slot:        slot,
		Layers:      layers,
		Template:    base,
		Checksum:    render.Checksum(base),
		Disabled:    disabled,
		VarsDefault: varsDefault,
	}
}

func matchesScopeOverlay(ov promptstore.PromptOverride, scope collab.PromptScope) bool {
	switch ov.ScopeKind {
	case "platform", "account":
		return true
	case "bot":
		return scope.BotID != "" && ov.ScopeID == scope.BotID
	case "channel":
		return scope.ChannelID != "" && ov.ScopeID == scope.ChannelID
	case "board":
		return scope.BoardID != "" && ov.ScopeID == scope.BoardID
	case "routine":
		return scope.RoutineID != "" && ov.ScopeID == scope.RoutineID
	case "task":
		if scope.TaskSlug == "" {
			return false
		}
		return ov.ScopeID == scope.TaskSlug || (scope.BotID != "" && ov.ScopeID == scope.BotID+"/"+scope.TaskSlug)
	default:
		return false
	}
}

func mergeVarsDefaults(defaults, runtime map[string]any) map[string]any {
	if len(defaults) == 0 {
		return runtime
	}
	out := make(map[string]any, len(defaults)+len(runtime))
	for k, v := range defaults {
		out[k] = v
	}
	for k, v := range runtime {
		out[k] = v
	}
	return out
}

func cloneEffective(e EffectiveSlot) EffectiveSlot {
	cp := e
	cp.Layers = append([]EffectiveLayer(nil), e.Layers...)
	if e.VarsDefault != nil {
		cp.VarsDefault = make(map[string]any, len(e.VarsDefault))
		for k, v := range e.VarsDefault {
			cp.VarsDefault[k] = v
		}
	}
	return cp
}
