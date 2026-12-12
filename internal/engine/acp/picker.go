package acp

import (
	"context"
	"errors"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/engine"
)

// ProviderSpec holds default metadata, command invocation, and models for a
// known subscription-backed ACP agent CLI provider.
type ProviderSpec struct {
	Provider    string
	ID          string
	DisplayName string
	Command     string
	Args        []string
	Models      []ports.ModelInfo
}

var defaultProviders = map[string]ProviderSpec{
	"claude": {
		Provider:    "claude",
		ID:          "acp-claude",
		DisplayName: "Claude Code CLI (ACP)",
		Command:     "claude-code-acp",
		Models: []ports.ModelInfo{
			{
				ID:            "claude-cli-sonnet",
				DisplayName:   "Claude Code Sonnet (Subscription)",
				Vision:        true,
				ToolCalls:     true,
				ContextWindow: 200000,
				InputPerMTok:  0,
				OutputPerMTok: 0,
			},
			{
				ID:            "claude-cli-opus",
				DisplayName:   "Claude Code Opus (Subscription)",
				Vision:        true,
				ToolCalls:     true,
				ContextWindow: 200000,
				InputPerMTok:  0,
				OutputPerMTok: 0,
			},
		},
	},
	"codex": {
		Provider:    "codex",
		ID:          "acp-codex",
		DisplayName: "Codex CLI (ACP)",
		Command:     "codex-acp",
		Models: []ports.ModelInfo{
			{
				ID:            "codex-cli-default",
				DisplayName:   "Codex CLI (Subscription)",
				Vision:        true,
				ToolCalls:     true,
				ContextWindow: 200000,
				InputPerMTok:  0,
				OutputPerMTok: 0,
			},
		},
	},
}

// DefaultProviderSpec returns a deep copy of the built-in ProviderSpec for a
// known ACP provider (such as "claude" or "codex").
func DefaultProviderSpec(provider string) (ProviderSpec, bool) {
	p := strings.ToLower(strings.TrimSpace(provider))
	spec, ok := defaultProviders[p]
	if !ok {
		return ProviderSpec{}, false
	}
	spec.Args = append([]string(nil), spec.Args...)
	spec.Models = append([]ports.ModelInfo(nil), spec.Models...)
	return spec, true
}

// FlagKey returns the canonical dotted configuration key for an ACP provider
// (`engine.acp.<provider>.enabled`, docs/spec/CONFIG-KEYS.md).
func FlagKey(provider string) string {
	return "engine.acp." + strings.ToLower(strings.TrimSpace(provider)) + ".enabled"
}

// EnvVar returns the POSIX environment variable name mapped from FlagKey per
// docs/spec/DECISIONS.md D-006 (`ENGINE_ACP_<PROVIDER>_ENABLED`).
func EnvVar(provider string) string {
	norm := strings.ToUpper(strings.TrimSpace(provider))
	norm = strings.ReplaceAll(norm, "-", "_")
	norm = strings.ReplaceAll(norm, ".", "_")
	return "ENGINE_ACP_" + norm + "_ENABLED"
}

// PickerEntry represents one engine driver and its selectable models in the model picker.
type PickerEntry struct {
	Descriptor ports.EngineDescriptor `json:"descriptor"`
	Models     []ports.ModelInfo      `json:"models"`
}

// PickerVisible reports whether d should appear in the model picker.
// Any driver exposing Enabled() bool whose flag is off is hidden.
func PickerVisible(d ports.Driver) bool {
	if d == nil {
		return false
	}
	if gated, ok := d.(interface{ Enabled() bool }); ok {
		return gated.Enabled()
	}
	return true
}

// FilterEnabled returns only drivers that are visible in the model picker.
func FilterEnabled(drivers []ports.Driver) []ports.Driver {
	out := make([]ports.Driver, 0, len(drivers))
	for _, d := range drivers {
		if PickerVisible(d) {
			out = append(out, d)
		}
	}
	return out
}

// PickerEntries builds the visible model picker catalog from drivers, hiding
// any ACP provider whose flag is off (or whose Models call returns engine.ErrDisabled).
func PickerEntries(ctx context.Context, drivers []ports.Driver) ([]PickerEntry, error) {
	entries := make([]PickerEntry, 0, len(drivers))
	for _, d := range drivers {
		if !PickerVisible(d) {
			continue
		}
		models, err := d.Models(ctx)
		if err != nil {
			if errors.Is(err, engine.ErrDisabled) {
				continue
			}
			return nil, err
		}
		entries = append(entries, PickerEntry{
			Descriptor: d.Describe(),
			Models:     models,
		})
	}
	return entries, nil
}
