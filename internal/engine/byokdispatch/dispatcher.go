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
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/hugo-ai/hugo/internal/billing/meter"
	"github.com/hugo-ai/hugo/internal/store/inferencetiers"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	portsengine "github.com/hugo-ai/hugo/pkg/ports/engine"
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
	instruments  *telemetry.Instruments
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

// WithInstruments attaches catalog OTel instruments for model selection,
// routing latency, fallbacks, token usage, and inference latency/TTFT.
func (d *Dispatcher) WithInstruments(inst *telemetry.Instruments) *Dispatcher {
	if d != nil {
		d.instruments = inst
	}
	return d
}

// Dispatch routes req strictly through Cloud Bifrost (for HuGo Inference) OR
// directly to the upstream provider (for Team BYOK & Personal BYOK).
func (d *Dispatcher) Dispatch(ctx context.Context, req Request) (DispatchResult, error) {
	routeStart := time.Now()
	route, err := ResolveRoute(req.ModelRef)
	if err != nil {
		d.recordRouting(ctx, "cloud_bifrost", "unknown", "unknown", "error", routeStart)
		return DispatchResult{}, err
	}
	tierLabel := tierMetricLabel(route.Tier)

	if plane := strings.ToLower(strings.TrimSpace(req.ExplicitRoutingPlane)); plane != "" && plane != route.RoutingPlane {
		d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "policy_denied", routeStart)
		d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "policy_block")
		return DispatchResult{}, ErrBifrostBoundaryViolation
	}

	switch route.Tier {
	case TierHugoInference:
		if req.ExplicitByokKeyPresent {
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "policy_denied", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "policy_block")
			return DispatchResult{}, ErrBifrostBoundaryViolation
		}
		if d.orgPolicy != nil && strings.TrimSpace(req.AccountID) != "" {
			if err := d.orgPolicy.EvaluateOrgInferenceAccess(ctx, req.AccountID, route.ModelID, req.Aliases); err != nil {
				d.recordDispatchPreError(ctx, tierLabel, route.Provider, route.ModelID, err, routeStart)
				return DispatchResult{}, err
			}
		}
		if d.cloudBifrost == nil {
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "error", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "unavailable")
			return DispatchResult{}, fmt.Errorf("%w: cloud bifrost driver is nil", ErrDriverUnavailable)
		}
		d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "ok", routeStart)
		turnReq := req.Turn
		turnReq.Model = route.ModelID
		msg, err := d.streamInstrumented(ctx, d.cloudBifrost, tierLabel, route, turnReq, req.DeltaOut)
		if err != nil {
			return DispatchResult{}, err
		}
		return DispatchResult{
			Route:   route,
			Message: msg,
		}, nil

	case TierTeamBYOK:
		if d.keys == nil || d.direct == nil {
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "error", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "unavailable")
			return DispatchResult{}, fmt.Errorf("%w: direct team BYOK provider factory or key resolver is nil", ErrDriverUnavailable)
		}
		cred, err := d.keys.ResolveTeamByokCredential(ctx, req.AccountID, route.Provider, route.OriginalRef)
		if err != nil {
			d.recordDispatchPreError(ctx, tierLabel, route.Provider, route.ModelID, err, routeStart)
			return DispatchResult{}, err
		}
		drv, err := d.direct(ctx, cred)
		if err != nil {
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "error", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "unavailable")
			return DispatchResult{}, err
		}
		if drv == nil {
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "error", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "unavailable")
			return DispatchResult{}, fmt.Errorf("%w: direct team BYOK provider returned nil driver", ErrDriverUnavailable)
		}
		d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "ok", routeStart)
		turnReq := req.Turn
		turnReq.Model = route.ModelID
		msg, err := d.streamInstrumented(ctx, drv, tierLabel, route, turnReq, req.DeltaOut)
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
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "error", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "unavailable")
			return DispatchResult{}, fmt.Errorf("%w: direct personal BYOK provider factory or key resolver is nil", ErrDriverUnavailable)
		}
		cred, err := d.keys.ResolvePersonalByokCredential(ctx, req.AccountID, req.UserID, route.Provider, route.OriginalRef)
		if err != nil {
			d.recordDispatchPreError(ctx, tierLabel, route.Provider, route.ModelID, err, routeStart)
			return DispatchResult{}, err
		}
		drv, err := d.direct(ctx, cred)
		if err != nil {
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "error", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "unavailable")
			return DispatchResult{}, err
		}
		if drv == nil {
			d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "error", routeStart)
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "unavailable")
			return DispatchResult{}, fmt.Errorf("%w: direct personal BYOK provider returned nil driver", ErrDriverUnavailable)
		}
		d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "ok", routeStart)
		turnReq := req.Turn
		turnReq.Model = route.ModelID
		msg, err := d.streamInstrumented(ctx, drv, tierLabel, route, turnReq, req.DeltaOut)
		if err != nil {
			return DispatchResult{}, err
		}
		return DispatchResult{
			Route:   route,
			KeyID:   cred.KeyID,
			Message: msg,
		}, nil

	default:
		d.recordRouting(ctx, tierLabel, route.Provider, route.ModelID, "policy_denied", routeStart)
		d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "policy_block")
		return DispatchResult{}, ErrBifrostBoundaryViolation
	}
}

func tierMetricLabel(t Tier) string {
	switch t {
	case TierTeamBYOK:
		return "team_byok"
	case TierPersonalBYOK:
		return "personal_byok"
	default:
		return "cloud_bifrost"
	}
}

func isPolicyError(err error) bool {
	return errors.Is(err, inferencetiers.ErrOrgRequired) ||
		errors.Is(err, inferencetiers.ErrTeamTokenDisabled) ||
		errors.Is(err, inferencetiers.ErrTeamByokDisabled) ||
		errors.Is(err, inferencetiers.ErrModelNotEnabledByOrgAdmin) ||
		errors.Is(err, inferencetiers.ErrKeyRevoked) ||
		errors.Is(err, ErrBifrostBoundaryViolation)
}

func (d *Dispatcher) recordDispatchPreError(ctx context.Context, tierLabel, provider, model string, err error, start time.Time) {
	if isPolicyError(err) {
		d.recordRouting(ctx, tierLabel, provider, model, "policy_denied", start)
		d.recordFallback(ctx, tierLabel, provider, model, "policy_block")
		return
	}
	d.recordRouting(ctx, tierLabel, provider, model, "error", start)
	d.recordFallback(ctx, tierLabel, provider, model, "unavailable")
}

func (d *Dispatcher) recordRouting(ctx context.Context, tierLabel, provider, model, outcome string, start time.Time) {
	if d == nil || d.instruments == nil {
		return
	}
	if strings.TrimSpace(provider) == "" {
		provider = "unknown"
	}
	if strings.TrimSpace(model) == "" {
		model = "unknown"
	}
	ms := float64(time.Since(start).Microseconds()) / 1000.0
	if ms < 0 {
		ms = 0
	}
	d.instruments.ModelSelections.Add(ctx, 1,
		attribute.String("selection_mode", "direct"),
		attribute.String("inference_tier", tierLabel),
		attribute.String("provider", provider),
		attribute.String("model", model),
		attribute.String("outcome", outcome),
	)
	d.instruments.ModelRoutingDuration.Record(ctx, ms,
		attribute.String("selection_mode", "direct"),
		attribute.String("inference_tier", tierLabel),
		attribute.String("outcome", outcome),
	)
}

func (d *Dispatcher) recordFallback(ctx context.Context, tierLabel, provider, model, reason string) {
	if d == nil || d.instruments == nil {
		return
	}
	if strings.TrimSpace(provider) == "" {
		provider = "unknown"
	}
	if strings.TrimSpace(model) == "" {
		model = "unknown"
	}
	d.instruments.ModelFallbacks.Add(ctx, 1,
		attribute.String("provider", provider),
		attribute.String("model", model),
		attribute.String("inference_tier", tierLabel),
		attribute.String("reason", reason),
	)
}

func (d *Dispatcher) streamInstrumented(
	ctx context.Context,
	drv ports.Driver,
	tierLabel string,
	route RouteDecision,
	turnReq ports.TurnRequest,
	deltaOut chan<- ports.Delta,
) (*ports.Message, error) {
	if d == nil || d.instruments == nil {
		return drv.Stream(ctx, turnReq, deltaOut)
	}
	start := time.Now()
	streaming := deltaOut != nil
	var ttftMS float64 = -1

	var (
		relayCh   chan ports.Delta
		relayDone chan struct{}
		msg       *ports.Message
		err       error
	)
	targetOut := deltaOut
	if deltaOut != nil {
		relayCh = make(chan ports.Delta, 16)
		relayDone = make(chan struct{})
		targetOut = relayCh
		go func() {
			defer close(relayDone)
			defer close(deltaOut)
			for delta := range relayCh {
				if ttftMS < 0 && (delta.Text != "" || delta.Kind == ports.DeltaToolCallStart || delta.Kind == ports.DeltaThinking) {
					ttftMS = float64(time.Since(start).Microseconds()) / 1000.0
					if ttftMS < 0 {
						ttftMS = 0
					}
				}
				select {
				case deltaOut <- delta:
				case <-ctx.Done():
					for range relayCh {
					}
					return
				}
			}
		}()
	}

	func() {
		if relayCh != nil {
			defer func() {
				// Defensive close in case drv.Stream panics or omits closing out; recover if already closed per Driver contract.
				func() {
					defer func() { _ = recover() }()
					close(relayCh)
				}()
				<-relayDone
			}()
		}
		msg, err = drv.Stream(ctx, turnReq, targetOut)
	}()

	durMS := float64(time.Since(start).Microseconds()) / 1000.0
	if durMS < 0 {
		durMS = 0
	}
	outcome := "ok"
	if err != nil {
		switch {
		case errors.Is(err, context.Canceled):
			outcome = "cancelled"
		case errors.Is(err, context.DeadlineExceeded):
			outcome = "timeout"
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "timeout")
		case errors.Is(err, portsengine.ErrRateLimited):
			outcome = "rate_limited"
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "rate_limit")
		default:
			outcome = "error"
			d.recordFallback(ctx, tierLabel, route.Provider, route.ModelID, "upstream_5xx")
		}
	}
	d.instruments.LLMInferenceDuration.Record(ctx, durMS,
		attribute.String("provider", route.Provider),
		attribute.String("model", route.ModelID),
		attribute.String("inference_tier", tierLabel),
		attribute.Bool("streaming", streaming),
		attribute.String("outcome", outcome),
	)
	if err == nil {
		if ttftMS < 0 {
			ttftMS = durMS
		}
		d.instruments.LLMTTFT.Record(ctx, ttftMS,
			attribute.String("provider", route.Provider),
			attribute.String("model", route.ModelID),
			attribute.String("inference_tier", tierLabel),
			attribute.Bool("streaming", streaming),
		)
		if msg != nil {
			norm := meter.NormalizeTokens(ports.TokenCounts{
				InputTokens:      int64(msg.Usage.InputTokens),
				CacheReadTokens:  int64(msg.Usage.CacheReadTokens),
				CacheWriteTokens: int64(msg.Usage.CacheWriteTokens),
				OutputTokens:     int64(msg.Usage.OutputTokens),
				TotalTokens:      int64(msg.Usage.TotalTokens),
			}, route.Provider)
			if norm.UncachedInputTokens > 0 {
				d.instruments.LLMTokens.Add(ctx, norm.UncachedInputTokens,
					attribute.String("token_kind", "input"),
					attribute.String("provider", route.Provider),
					attribute.String("model", route.ModelID),
					attribute.String("inference_tier", tierLabel),
				)
			}
			if norm.OutputTokens > 0 {
				d.instruments.LLMTokens.Add(ctx, norm.OutputTokens,
					attribute.String("token_kind", "output"),
					attribute.String("provider", route.Provider),
					attribute.String("model", route.ModelID),
					attribute.String("inference_tier", tierLabel),
				)
			}
			if cached := norm.CacheReadTokens + norm.CacheWriteTokens; cached > 0 {
				d.instruments.LLMTokens.Add(ctx, cached,
					attribute.String("token_kind", "cached"),
					attribute.String("provider", route.Provider),
					attribute.String("model", route.ModelID),
					attribute.String("inference_tier", tierLabel),
				)
			}
			if norm.ReasoningTokens > 0 {
				d.instruments.LLMTokens.Add(ctx, norm.ReasoningTokens,
					attribute.String("token_kind", "reasoning"),
					attribute.String("provider", route.Provider),
					attribute.String("model", route.ModelID),
					attribute.String("inference_tier", tierLabel),
				)
			}
		}
	}
	return msg, err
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
	if err := r.Store.CheckPersonalByokRuntimeAllowed(ctx, accountID, userID); err != nil {
		return ResolvedDirectCredential{}, err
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
