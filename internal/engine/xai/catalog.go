// Package xai implements the first-class xAI (Grok) ports.Driver, curated
// model catalog, registry factory, and hugod wiring (CAP-ENG-GROK / D-050).
package xai

import (
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// DriverID is the stable engine identifier registered in ENG-CATALOG.
	DriverID = "xai"
	// DisplayName is the user-facing provider label for xAI Grok.
	DisplayName = "xAI (Grok)"
	// DefaultBaseURL is the production xAI Chat Completions API base URL.
	DefaultBaseURL = "https://api.x.ai/v1"
	// APIKeyEnvVar is the environment variable holding the xAI API key.
	APIKeyEnvVar = "XAI_API_KEY"
	// BaseURLEnvVar optionally overrides DefaultBaseURL (e.g. to /fake/xai in local/CI).
	BaseURLEnvVar = "XAI_BASE_URL"
	// DefaultAPIKeyRef is the default ports.Secrets reference for the xAI API key.
	DefaultAPIKeyRef = "env:" + APIKeyEnvVar

	defaultUnknownContextWindow = 131072
)

// ModelSpec pairs the public ports.ModelInfo with xAI-specific capabilities and
// cached-input pricing metadata used for request gating and catalog enrichment.
type ModelSpec struct {
	Info               ports.ModelInfo
	StructuredOutputs  bool
	ReasoningEffort    bool
	ReasoningModel     bool
	CachedInputPerMTok float64
}

var curatedSpecs = []ModelSpec{
	{
		Info: ports.ModelInfo{
			ID:            "grok-4",
			DisplayName:   "Grok 4",
			ContextWindow: 256000,
			Vision:        true,
			ToolCalls:     true,
			InputPerMTok:  3.00,
			OutputPerMTok: 15.00,
		},
		StructuredOutputs:  true,
		ReasoningEffort:    false,
		ReasoningModel:     true,
		CachedInputPerMTok: 0.75,
	},
	{
		Info: ports.ModelInfo{
			ID:            "grok-4-fast-reasoning",
			DisplayName:   "Grok 4 Fast Reasoning",
			ContextWindow: 2000000,
			Vision:        true,
			ToolCalls:     true,
			InputPerMTok:  0.20,
			OutputPerMTok: 0.50,
		},
		StructuredOutputs:  true,
		ReasoningEffort:    false,
		ReasoningModel:     true,
		CachedInputPerMTok: 0.05,
	},
	{
		Info: ports.ModelInfo{
			ID:            "grok-4-fast-non-reasoning",
			DisplayName:   "Grok 4 Fast Non-Reasoning",
			ContextWindow: 2000000,
			Vision:        true,
			ToolCalls:     true,
			InputPerMTok:  0.20,
			OutputPerMTok: 0.50,
		},
		StructuredOutputs:  true,
		ReasoningEffort:    false,
		ReasoningModel:     false,
		CachedInputPerMTok: 0.05,
	},
	{
		Info: ports.ModelInfo{
			ID:            "grok-code-fast-1",
			DisplayName:   "Grok Code Fast 1",
			ContextWindow: 256000,
			Vision:        false,
			ToolCalls:     true,
			InputPerMTok:  0.20,
			OutputPerMTok: 1.50,
		},
		StructuredOutputs:  true,
		ReasoningEffort:    false,
		ReasoningModel:     true,
		CachedInputPerMTok: 0.02,
	},
	{
		Info: ports.ModelInfo{
			ID:            "grok-3",
			DisplayName:   "Grok 3",
			ContextWindow: 131072,
			Vision:        false,
			ToolCalls:     true,
			InputPerMTok:  3.00,
			OutputPerMTok: 15.00,
		},
		StructuredOutputs:  true,
		ReasoningEffort:    false,
		ReasoningModel:     false,
		CachedInputPerMTok: 0.75,
	},
	{
		Info: ports.ModelInfo{
			ID:            "grok-3-mini",
			DisplayName:   "Grok 3 Mini",
			ContextWindow: 131072,
			Vision:        false,
			ToolCalls:     true,
			InputPerMTok:  0.30,
			OutputPerMTok: 0.50,
		},
		StructuredOutputs:  true,
		ReasoningEffort:    true,
		ReasoningModel:     true,
		CachedInputPerMTok: 0.075,
	},
	{
		Info: ports.ModelInfo{
			ID:            "grok-2-vision-1212",
			DisplayName:   "Grok 2 Vision (1212)",
			ContextWindow: 32768,
			Vision:        true,
			ToolCalls:     true,
			InputPerMTok:  2.00,
			OutputPerMTok: 10.00,
		},
		StructuredOutputs:  true,
		ReasoningEffort:    false,
		ReasoningModel:     false,
		CachedInputPerMTok: 0,
	},
}

var curatedByID = func() map[string]ModelSpec {
	m := make(map[string]ModelSpec, len(curatedSpecs))
	for _, s := range curatedSpecs {
		m[s.Info.ID] = s
	}
	return m
}()

// CuratedCatalog returns a defensive copy of the curated xAI Grok model specs
// in canonical display order.
func CuratedCatalog() []ModelSpec {
	return slices.Clone(curatedSpecs)
}

// DefaultModels returns the curated xAI Grok catalog as ports.ModelInfo entries.
func DefaultModels() []ports.ModelInfo {
	out := make([]ports.ModelInfo, len(curatedSpecs))
	for i, s := range curatedSpecs {
		out[i] = s.Info
	}
	return out
}

// NormalizeModelID trims whitespace and strips an optional "xai/" provider prefix.
func NormalizeModelID(modelID string) string {
	id := strings.TrimSpace(modelID)
	if len(id) > 4 && strings.EqualFold(id[:4], "xai/") {
		return strings.TrimSpace(id[4:])
	}
	return id
}

// LookupSpec returns the curated ModelSpec for modelID (accepting bare IDs like
// "grok-4" or provider-prefixed IDs like "xai/grok-4").
func LookupSpec(modelID string) (ModelSpec, bool) {
	id := NormalizeModelID(modelID)
	if s, ok := curatedByID[id]; ok {
		return s, true
	}
	// Match snapshot/dated suffixes such as "grok-4-0709" or "grok-3-mini-fast"
	// against the longest curated prefix when no exact ID matches.
	var best ModelSpec
	bestLen := 0
	for _, s := range curatedSpecs {
		prefix := s.Info.ID + "-"
		if strings.HasPrefix(id, prefix) && len(s.Info.ID) > bestLen {
			best = s
			best.Info.ID = id
			best.Info.DisplayName = id
			bestLen = len(s.Info.ID)
		}
	}
	if bestLen > 0 {
		return best, true
	}
	return ModelSpec{}, false
}

// SupportsReasoningEffort reports whether modelID accepts the OpenAI-style
// reasoning_effort parameter on xAI's Chat Completions API.
func SupportsReasoningEffort(modelID string) bool {
	spec, ok := LookupSpec(modelID)
	return ok && spec.ReasoningEffort
}

// MergeDiscovered enriches models discovered from GET /v1/models with curated
// capabilities and pricing metadata. When discovery returns no entries, the
// curated DefaultModels catalog is returned.
func MergeDiscovered(discovered []ports.ModelInfo) []ports.ModelInfo {
	if len(discovered) == 0 {
		return DefaultModels()
	}
	seen := make(map[string]struct{}, len(discovered))
	out := make([]ports.ModelInfo, 0, len(discovered))
	for _, m := range discovered {
		id := NormalizeModelID(m.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}

		if spec, ok := LookupSpec(id); ok {
			merged := spec.Info
			merged.ID = id
			if merged.DisplayName == "" {
				merged.DisplayName = id
			}
			out = append(out, merged)
			continue
		}

		// Unknown future xAI model: preserve conservative capabilities so text-only
		// models are never misclassified as vision-capable for the computer role.
		ctxWindow := m.ContextWindow
		if ctxWindow <= 0 {
			ctxWindow = defaultUnknownContextWindow
		}
		display := strings.TrimSpace(m.DisplayName)
		if display == "" {
			display = id
		}
		out = append(out, ports.ModelInfo{
			ID:            id,
			DisplayName:   display,
			ContextWindow: ctxWindow,
			Vision:        strings.Contains(strings.ToLower(id), "vision"),
			ToolCalls:     true,
			InputPerMTok:  m.InputPerMTok,
			OutputPerMTok: m.OutputPerMTok,
		})
	}
	if len(out) == 0 {
		return DefaultModels()
	}
	return out
}
