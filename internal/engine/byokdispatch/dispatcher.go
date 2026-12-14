// Package byokdispatch enforces the CR-031 strict three-tier inference routing
// boundary inside the bot runtime (`hugod`):
//
//   - Tier 1 / HuGo Inference (`cloud:*` or bare HuGo catalog models):
//     routed EXCLUSIVELY through HuGo's Cloud Bifrost Router (`cloud_bifrost`).
//   - Tier 2 / Team BYOK (`team_byok:<provider>/<model>`):
//     routed DIRECTLY from the bot runtime to the upstream provider using the
//     organization's vaulted Team BYOK key (`direct_provider`), enforcing Org
//     Admin enablement and NEVER traversing Cloud Bifrost.
//   - Tier 3 / User Personal BYOK (`personal_byok:<provider>/<model>`,
//     `user_byok:<provider>/<model>`, `local:<provider>/<model>`):
//     routed DIRECTLY from the bot runtime to the upstream provider using the
//     user's vaulted Personal BYOK key (`direct_provider`), NEVER traversing
//     Cloud Bifrost.
package byokdispatch

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// Tier classifies which of the three inference tiers owns a call.
type Tier string

const (
	TierHugoInference Tier = "hugo_inference"
	TierTeamBYOK      Tier = "team_byok"
	TierPersonalBYOK  Tier = "personal_byok"
)

var (
	// ErrBifrostBoundaryViolation is returned whenever a BYOK request attempts
	// to traverse Cloud Bifrost or a Cloud Bifrost call carries BYOK credentials.
	ErrBifrostBoundaryViolation = errors.New("bifrost boundary violation: only HuGo Inference may traverse Cloud Bifrost; Team BYOK and Personal BYOK must route directly to the upstream provider")
	// ErrInvalidModelRef indicates a malformed model reference.
	ErrInvalidModelRef = errors.New("invalid model reference")
	// ErrDriverUnavailable indicates the required driver or provider factory is missing.
	ErrDriverUnavailable = errors.New("inference driver unavailable")
)

// RouteDecision describes the resolved execution tier, provider, upstream model ID,
// and mandatory routing plane for a model reference.
type RouteDecision struct {
	OriginalRef  string
	Tier         Tier
	RoutingPlane string
	Provider     string
	ModelID      string
}

// ResolveRoute parses modelRef into its strict CR-031 tier and routing plane.
func ResolveRoute(modelRef string) (RouteDecision, error) {
	raw := strings.TrimSpace(modelRef)
	if raw == "" {
		return RouteDecision{}, fmt.Errorf("%w: empty model reference", ErrInvalidModelRef)
	}
	lower := strings.ToLower(raw)

	switch {
	case strings.HasPrefix(lower, "team_byok:") || strings.HasPrefix(lower, "org_byok:"):
		rest := raw[strings.IndexByte(raw, ':')+1:]
		prov, mod, err := splitProviderModel(rest)
		if err != nil {
			return RouteDecision{}, err
		}
		return RouteDecision{
			OriginalRef:  raw,
			Tier:         TierTeamBYOK,
			RoutingPlane: inferencetiers.RoutingPlaneDirectProvider,
			Provider:     prov,
			ModelID:      mod,
		}, nil

	case strings.HasPrefix(lower, "personal_byok:") || strings.HasPrefix(lower, "user_byok:") || strings.HasPrefix(lower, "local:") || strings.HasPrefix(lower, "byok:"):
		rest := raw[strings.IndexByte(raw, ':')+1:]
		prov, mod, err := splitProviderModel(rest)
		if err != nil {
			return RouteDecision{}, err
		}
		return RouteDecision{
			OriginalRef:  raw,
			Tier:         TierPersonalBYOK,
			RoutingPlane: inferencetiers.RoutingPlaneDirectProvider,
			Provider:     prov,
			ModelID:      mod,
		}, nil

	default:
		stripped := raw
		for strings.HasPrefix(strings.ToLower(stripped), "cloud:") {
			stripped = strings.TrimSpace(stripped[len("cloud:"):])
			if stripped == "" {
				return RouteDecision{}, fmt.Errorf("%w: missing model after cloud: prefix", ErrInvalidModelRef)
			}
			// Guard against smuggling BYOK inside cloud: prefix (e.g. cloud:team_byok:... or cloud:cloud:team_byok:...).
			if inferencetiers.IsBYOKModelRef(stripped) {
				return RouteDecision{}, ErrBifrostBoundaryViolation
			}
		}
		prov := "hugo"
		mod := stripped
		if idx := strings.IndexByte(stripped, '/'); idx > 0 {
			prov = strings.ToLower(strings.TrimSpace(stripped[:idx]))
			mod = stripped
		}
		return RouteDecision{
			OriginalRef:  raw,
			Tier:         TierHugoInference,
			RoutingPlane: inferencetiers.RoutingPlaneCloudBifrost,
			Provider:     prov,
			ModelID:      mod,
		}, nil
	}
}

func splitProviderModel(rest string) (string, string, error) {
	trimmed := strings.TrimSpace(rest)
	idx := strings.IndexByte(trimmed, '/')
	if idx <= 0 || idx >= len(trimmed)-1 {
		return "", "", fmt.Errorf("%w: BYOK model ref must be <prefix>:<provider>/<model_id>", ErrInvalidModelRef)
	}
	prov := strings.ToLower(strings.TrimSpace(trimmed[:idx]))
	mod := strings.TrimSpace(trimmed[idx+1:])
	if !inferencetiers.ValidByokProvider(prov) {
		return "", "", fmt.Errorf("%w: unsupported BYOK provider %q", ErrInvalidModelRef, prov)
	}
	if mod == "" {
		return "", "", fmt.Errorf("%w: missing model_id", ErrInvalidModelRef)
	}
	return prov, mod, nil
}

// ResolvedDirectCredential carries the decrypted BYOK provider key and optional
// base URL for direct-to-provider dispatch. Never logged or sent to Cloud Bifrost.
type ResolvedDirectCredential struct {
	KeyID    string
	Provider string
	APIKey   string
	BaseURL  string
}

// DirectKeyResolver unseals vaulted Team BYOK or Personal BYOK keys and enforces
// Org Admin allowlists on Team BYOK usage.
type DirectKeyResolver interface {
	ResolveTeamByokCredential(ctx context.Context, accountID, provider, modelRef string) (ResolvedDirectCredential, error)
	ResolvePersonalByokCredential(ctx context.Context, accountID, userID, provider, modelRef string) (ResolvedDirectCredential, error)
}

// DirectProviderFactory constructs an upstream provider driver that talks directly
// to OpenAI, Anthropic, Google AI, xAI, or an OpenAI-compatible endpoint without
// any Cloud Bifrost proxy hop.
type DirectProviderFactory func(ctx context.Context, cred ResolvedDirectCredential) (ports.Driver, error)

// OrgPolicyChecker enforces Org Admin Team/Org Token availability and enabled-models
// allowlists for HuGo Inference calls made by Org members.
type OrgPolicyChecker interface {
	EvaluateOrgInferenceAccess(ctx context.Context, accountID, modelRef string, aliases []string) error
}

// Request specifies one bot-runtime inference call to dispatch across the 3 tiers.
type Request struct {
	AccountID string
	UserID    string
	ModelRef  string
	Aliases   []string
	// ExplicitRoutingPlane optionally declares the caller's intended plane; if it
	// contradicts the resolved tier (e.g. BYOK attempting cloud_bifrost), dispatch fails closed.
	ExplicitRoutingPlane string
	// ExplicitByokKeyPresent flags callers attempting to attach a BYOK key to a
	// cloud_bifrost call so the boundary guard rejects it fail-closed.
	ExplicitByokKeyPresent bool
	Turn                   ports.TurnRequest
	DeltaOut               chan<- ports.Delta
}

// DispatchResult records the assistant message returned by the chosen driver
// together with the enforced routing plane and tier metadata (zero secret values).
type DispatchResult struct {
	Route   RouteDecision
	KeyID   string
	Message *ports.Message
}

// Dispatcher enforces CR-031's strict separation between Cloud Bifrost (HuGo
// Inference ONLY) and direct-to-provider BYOK drivers (Team BYOK & Personal BYOK).
type Dispatcher struct {
	cloudBifrost ports.Driver
	direct       DirectProviderFactory
	keys         DirectKeyResolver
	orgPolicy    OrgPolicyChecker
}

// NewDispatcher creates a three-tier boundary-enforcing inference dispatcher.
func NewDispatcher(cloudBifrost ports.Driver, direct DirectProviderFactory, keys DirectKeyResolver, orgPolicy OrgPolicyChecker) *Dispatcher {
	return &Dispatcher{
		cloudBifrost: cloudBifrost,
		direct:       direct,
		keys:         keys,
		orgPolicy:    orgPolicy,
	}
}

// Dispatch routes req strictly through Cloud Bifrost (for HuGo Inference) OR
// directly to the upstream provider (for Team BYOK & Personal BYOK).
func (d *Dispatcher) Dispatch(ctx context.Context, req Request) (DispatchResult, error) {
	route, err := ResolveRoute(req.ModelRef)
	if err != nil {
		return DispatchResult{}, err
	}

	if plane := strings.ToLower(strings.TrimSpace(req.ExplicitRoutingPlane)); plane != "" && plane != route.RoutingPlane {
		return DispatchResult{}, ErrBifrostBoundaryViolation
	}

	switch route.Tier {
	case TierHugoInference:
		if req.ExplicitByokKeyPresent {
			return DispatchResult{}, ErrBifrostBoundaryViolation
		}
		if d.orgPolicy != nil && strings.TrimSpace(req.AccountID) != "" {
			if err := d.orgPolicy.EvaluateOrgInferenceAccess(ctx, req.AccountID, route.ModelID, req.Aliases); err != nil {
				return DispatchResult{}, err
			}
		}
		if d.cloudBifrost == nil {
			return DispatchResult{}, fmt.Errorf("%w: cloud bifrost driver is nil", ErrDriverUnavailable)
		}
		turnReq := req.Turn
		turnReq.Model = route.ModelID
		msg, err := d.cloudBifrost.Stream(ctx, turnReq, req.DeltaOut)
		if err != nil {
			return DispatchResult{}, err
		}
		return DispatchResult{
			Route:   route,
			Message: msg,
		}, nil

	case TierTeamBYOK:
		if d.keys == nil || d.direct == nil {
			return DispatchResult{}, fmt.Errorf("%w: direct team BYOK provider factory or key resolver is nil", ErrDriverUnavailable)
		}
		cred, err := d.keys.ResolveTeamByokCredential(ctx, req.AccountID, route.Provider, route.OriginalRef)
		if err != nil {
			return DispatchResult{}, err
		}
		drv, err := d.direct(ctx, cred)
		if err != nil {
			return DispatchResult{}, err
		}
		if drv == nil {
			return DispatchResult{}, fmt.Errorf("%w: direct team BYOK provider returned nil driver", ErrDriverUnavailable)
		}
		turnReq := req.Turn
		turnReq.Model = route.ModelID
		msg, err := drv.Stream(ctx, turnReq, req.DeltaOut)
		if err != nil {
			return DispatchResult{}, err
		}
		return DispatchResult{
			Route:   route,
			KeyID:   cred.KeyID,
			Message: msg,
		}, nil

	case TierPersonalBYOK:
		if d.keys == nil || d.direct == nil {
			return DispatchResult{}, fmt.Errorf("%w: direct personal BYOK provider factory or key resolver is nil", ErrDriverUnavailable)
		}
		cred, err := d.keys.ResolvePersonalByokCredential(ctx, req.AccountID, req.UserID, route.Provider, route.OriginalRef)
		if err != nil {
			return DispatchResult{}, err
		}
		drv, err := d.direct(ctx, cred)
		if err != nil {
			return DispatchResult{}, err
		}
		if drv == nil {
			return DispatchResult{}, fmt.Errorf("%w: direct personal BYOK provider returned nil driver", ErrDriverUnavailable)
		}
		turnReq := req.Turn
		turnReq.Model = route.ModelID
		msg, err := drv.Stream(ctx, turnReq, req.DeltaOut)
		if err != nil {
			return DispatchResult{}, err
		}
		return DispatchResult{
			Route:   route,
			KeyID:   cred.KeyID,
			Message: msg,
		}, nil

	default:
		return DispatchResult{}, ErrBifrostBoundaryViolation
	}
}

// StoreKeyResolver adapts *inferencetiers.Store to DirectKeyResolver so bot runtimes
// resolve vaulted Team BYOK and Personal BYOK keys while enforcing Org Admin rules.
type StoreKeyResolver struct {
	Store *inferencetiers.Store
}

// ResolveTeamByokCredential verifies account kind, Org Admin enablement + allowlist,
// and unseals the active Team BYOK key for provider.
func (r StoreKeyResolver) ResolveTeamByokCredential(ctx context.Context, accountID, provider, modelRef string) (ResolvedDirectCredential, error) {
	if r.Store == nil {
		return ResolvedDirectCredential{}, ErrDriverUnavailable
	}
	if err := r.Store.EvaluateOrgInferenceAccess(ctx, accountID, modelRef, nil); err != nil {
		return ResolvedDirectCredential{}, err
	}
	keys, err := r.Store.ListTeamByokKeys(ctx, accountID)
	if err != nil {
		return ResolvedDirectCredential{}, err
	}
	sawUnsealed := false
	for _, k := range keys {
		if k.Status != inferencetiers.StatusActive || !strings.EqualFold(k.Provider, provider) {
			continue
		}
		secret, err := r.Store.UnsealTeamByokKey(ctx, accountID, k.ID)
		if err != nil {
			if errors.Is(err, inferencetiers.ErrKeyNotSealed) {
				sawUnsealed = true
				continue
			}
			return ResolvedDirectCredential{}, err
		}
		return ResolvedDirectCredential{
			KeyID:    k.ID,
			Provider: k.Provider,
			APIKey:   secret,
			BaseURL:  k.BaseURL,
		}, nil
	}
	if sawUnsealed {
		return ResolvedDirectCredential{}, inferencetiers.ErrKeyNotSealed
	}
	return ResolvedDirectCredential{}, ports.ErrNotFound
}

// ResolvePersonalByokCredential looks up the user's enabled personal model (or active
// personal key for provider) and unseals it strictly for (accountID, userID).
func (r StoreKeyResolver) ResolvePersonalByokCredential(ctx context.Context, accountID, userID, provider, modelRef string) (ResolvedDirectCredential, error) {
	if r.Store == nil {
		return ResolvedDirectCredential{}, ErrDriverUnavailable
	}
	lookupRefs := make([]string, 0, 2)
	if route, err := ResolveRoute(modelRef); err == nil && route.Tier == TierPersonalBYOK && route.Provider != "" && route.ModelID != "" {
		lookupRefs = append(lookupRefs, inferencetiers.CanonicalPersonalModelRef(route.Provider, route.ModelID))
	}
	trimmed := strings.TrimSpace(modelRef)
	if trimmed != "" && (len(lookupRefs) == 0 || !strings.EqualFold(lookupRefs[0], trimmed)) {
		lookupRefs = append(lookupRefs, trimmed)
	}
	for _, ref := range lookupRefs {
		m, err := r.Store.GetUserByokModelByRef(ctx, accountID, userID, ref)
		if err == nil {
			if !m.Enabled {
				return ResolvedDirectCredential{}, fmt.Errorf("personal BYOK model %q is disabled", modelRef)
			}
			k, err := r.Store.GetUserByokKey(ctx, accountID, userID, m.KeyID)
			if err != nil {
				return ResolvedDirectCredential{}, err
			}
			secret, err := r.Store.UnsealUserByokKey(ctx, accountID, userID, k.ID)
			if err != nil {
				return ResolvedDirectCredential{}, err
			}
			return ResolvedDirectCredential{
				KeyID:    k.ID,
				Provider: k.Provider,
				APIKey:   secret,
				BaseURL:  k.BaseURL,
			}, nil
		}
		if !errors.Is(err, ports.ErrNotFound) {
			return ResolvedDirectCredential{}, err
		}
	}
	keys, err := r.Store.ListUserByokKeys(ctx, accountID, userID)
	if err != nil {
		return ResolvedDirectCredential{}, err
	}
	sawUnsealed := false
	for _, k := range keys {
		if k.Status != inferencetiers.StatusActive || !strings.EqualFold(k.Provider, provider) {
			continue
		}
		secret, err := r.Store.UnsealUserByokKey(ctx, accountID, userID, k.ID)
		if err != nil {
			if errors.Is(err, inferencetiers.ErrKeyNotSealed) {
				sawUnsealed = true
				continue
			}
			return ResolvedDirectCredential{}, err
		}
		return ResolvedDirectCredential{
			KeyID:    k.ID,
			Provider: k.Provider,
			APIKey:   secret,
			BaseURL:  k.BaseURL,
		}, nil
	}
	if sawUnsealed {
		return ResolvedDirectCredential{}, inferencetiers.ErrKeyNotSealed
	}
	return ResolvedDirectCredential{}, ports.ErrNotFound
}
