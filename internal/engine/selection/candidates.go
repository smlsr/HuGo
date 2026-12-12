// Package selection implements hugod's hybrid cloud/local BYOK model selection
// orchestrator (CAP-MDL-RUNTIME, docs/spec/DOMAIN-FLOWS.md#F22, D-065/D-067/D-068).
package selection

import (
	"context"
	"sort"
	"strings"

	"github.com/hugo-ai/hugo/internal/engine/registry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

// CatalogLister enumerates configured local engine catalogs (implemented by *registry.Registry).
type CatalogLister interface {
	ListCatalogs(ctx context.Context) ([]registry.EngineCatalog, error)
}

// ListLocalCandidates enumerates available local engines from ENG-CATALOG
// (registry.ListCatalogs) into canonical "local:<engine>/<model>" SelectionCandidate
// structs carrying capability and context metadata only.
//
// Engines that are unavailable (including no_key, disabled, auth_failed, or
// fetch_failed) and cloud-managed HUGO Inference engines (ports.KindHugo) are
// excluded. Local BYOK secret values are never read or serialized.
func ListLocalCandidates(ctx context.Context, catalogs CatalogLister) ([]modelselect.SelectionCandidate, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if catalogs == nil {
		return []modelselect.SelectionCandidate{}, nil
	}

	cats, err := catalogs.ListCatalogs(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]modelselect.SelectionCandidate, 0)
	seen := make(map[string]struct{})

	for _, cat := range cats {
		if !isLocalCatalogEligible(cat) {
			continue
		}

		engineID := strings.ToLower(strings.TrimSpace(cat.EngineID))
		if engineID == "" {
			continue
		}

		for _, m := range cat.Models {
			modelID := strings.TrimSpace(m.ID)
			if modelID == "" {
				continue
			}

			ref, fmtErr := modelselect.FormatModelRef(modelselect.ProviderScopeLocal, engineID, modelID)
			if fmtErr != nil {
				continue
			}
			if _, dup := seen[ref]; dup {
				continue
			}
			seen[ref] = struct{}{}

			displayName := strings.TrimSpace(m.DisplayName)
			if displayName == "" {
				displayName = modelID
			}

			ctxWindow := m.ContextWindow
			if ctxWindow < 0 {
				ctxWindow = 0
			}

			out = append(out, modelselect.SelectionCandidate{
				Ref:                     ref,
				Scope:                   modelselect.ProviderScopeLocal,
				Provider:                engineID,
				Model:                   modelID,
				DisplayName:             displayName,
				ContextWindow:           ctxWindow,
				SupportsTools:           cat.Capabilities.ToolCalls && m.ToolCalls,
				SupportsVision:          cat.Capabilities.Vision && m.Vision,
				SupportsReasoningEffort: cat.Capabilities.Effort,
				RouterEligible:          true,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Ref < out[j].Ref
	})
	return out, nil
}

// FilterLocalCandidatesByPolicy returns only the local SelectionCandidates
// permitted by policy. Under cloud_auto_only or allow_local_byok == false, an
// empty slice is returned so forbidden local engines are never advertised.
func FilterLocalCandidatesByPolicy(
	candidates []modelselect.SelectionCandidate,
	policy modelselect.EffectiveModelPolicy,
) []modelselect.SelectionCandidate {
	if len(candidates) == 0 || !policy.AllowLocalBYOK || policy.LockMode == modelselect.LockModeCloudAutoOnly {
		return []modelselect.SelectionCandidate{}
	}

	out := make([]modelselect.SelectionCandidate, 0, len(candidates))
	for _, cand := range candidates {
		parsed, err := cand.ParsedRef()
		if err != nil || parsed.Scope != modelselect.ProviderScopeLocal {
			continue
		}
		if isReservedCloudEngine(parsed.Provider) {
			continue
		}
		if !policy.AllowsLocalProvider(parsed.Provider) {
			continue
		}
		if !policy.AllowsCostTier(cand.CostTier) {
			continue
		}
		out = append(out, cand)
	}
	return out
}

func isLocalCatalogEligible(cat registry.EngineCatalog) bool {
	if cat.Status != registry.StatusAvailable {
		return false
	}
	if cat.Reason != "" && cat.Reason != registry.ReasonNone {
		return false
	}
	// Cloud-managed HUGO Inference engines route through hugo-cloud (cloud:*),
	// never as local:* candidates.
	if cat.Kind == ports.KindHugo || isReservedCloudEngine(cat.EngineID) {
		return false
	}
	return true
}
