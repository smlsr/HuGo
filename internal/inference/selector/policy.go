// Package selector implements HUGO's fast model selection engine (CR-010,
// CAP-MDL-SELECTOR, D-065..D-068, docs/spec/DOMAIN-FLOWS.md#F22):
//   - strict account_model_policies evaluation (cloud_auto_only, profile_locked,
//     curated, unrestricted) with audit_events recording on policy denials,
//   - deterministic natural-language alias and capability resolution across
//     price_list cloud entries and local_candidates[],
//   - fast short-reasoning classifier ('JEV' / router_fast) over
//     ports.InferenceUpstream with strict trust-boundary framing, mandatory
//     server-side post-validation, and deterministic fallback_heuristic,
//   - SelectAndStage (with principal-scoped idempotency, conditional cloud-only
//     Redis staging, and non-content model_selection_receipts) and TestProfile.
package selector

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

const (
	auditActionModelSelect = "model.select"
	auditKindModelPolicy   = "model_policy"
	auditOutcomeDeny       = "deny"
)

// PolicyAuditEvent describes a non-content model policy audit record written
// to audit_events whenever a selection is denied by account_model_policies.
// Never carries prompt payloads, task excerpts, profile text, or secrets.
type PolicyAuditEvent struct {
	ActorUserID   string
	BotID         string
	RequestedMode modelselect.SelectionMode
	LockMode      modelselect.LockMode
	Target        string
	RuleID        string
	Reason        string
	Outcome       string
}

// AuditRecorder appends non-content policy violation rows to audit_events.
type AuditRecorder interface {
	RecordPolicyViolation(ctx context.Context, ev PolicyAuditEvent) error
}

// AuditRecorderFunc adapts a function into an AuditRecorder.
type AuditRecorderFunc func(ctx context.Context, ev PolicyAuditEvent) error

// RecordPolicyViolation calls f(ctx, ev).
func (f AuditRecorderFunc) RecordPolicyViolation(ctx context.Context, ev PolicyAuditEvent) error {
	if f == nil {
		return nil
	}
	return f(ctx, ev)
}

// NewAuditRecorder adapts internal/policy/audit.Recorder so policy denials
// append hash-chained rows into audit_events via approvals.AuditChain.
func NewAuditRecorder(rec *audit.Recorder) AuditRecorder {
	if rec == nil {
		return nil
	}
	return AuditRecorderFunc(func(ctx context.Context, ev PolicyAuditEvent) error {
		actor := strings.TrimSpace(ev.ActorUserID)
		if actor == "" {
			actor = "system"
		}
		outcome := strings.TrimSpace(ev.Outcome)
		if outcome == "" {
			outcome = auditOutcomeDeny
		}
		target := strings.TrimSpace(ev.Target)
		if target == "" {
			target = fmt.Sprintf("mode=%s lock_mode=%s reason=%s", ev.RequestedMode, ev.LockMode, ev.Reason)
		}
		ruleID := strings.TrimSpace(ev.RuleID)
		if ruleID == "" {
			ruleID = "lock_mode:" + string(ev.LockMode)
		}
		_, err := rec.Record(ctx, audit.Entry{
			Actor:   actor,
			BotID:   strings.TrimSpace(ev.BotID),
			Tool:    auditActionModelSelect,
			Kind:    ports.ActionKind(auditKindModelPolicy),
			Target:  target,
			RuleID:  ruleID,
			Outcome: outcome,
		})
		return err
	})
}

// EvaluatedSelection is the policy-approved effective selection produced by
// PolicyEvaluator.EvaluateRequest.
type EvaluatedSelection struct {
	RequestedMode       modelselect.SelectionMode
	EffectiveSelection  modelselect.ModelSelection
	Policy              modelselect.EffectiveModelPolicy
	ForcedLockedProfile bool
	EffortClamped       bool
}

// PolicyEvaluator enforces account_model_policies (cloud_auto_only,
// profile_locked, curated, unrestricted) and post-validates every classifier
// or fallback decision against the permitted candidate set and effort ceiling.
type PolicyEvaluator struct {
	audit AuditRecorder
}

// NewPolicyEvaluator builds a PolicyEvaluator with an optional AuditRecorder.
func NewPolicyEvaluator(recorder AuditRecorder) *PolicyEvaluator {
	return &PolicyEvaluator{audit: recorder}
}

type effectivePolicyOverrideKey struct{}

// WithEffectivePolicyOverride attaches a pre-intersected EffectiveModelPolicy
// (for example, the strictest-wins intersection across every Casbin role held
// by a multi-role caller) to ctx so Service.SelectAndStage and
// Service.TestProfile evaluate candidate filtering, reasoning-effort clamping,
// cloud staging, and receipt persistence directly against that policy.
func WithEffectivePolicyOverride(ctx context.Context, policy modelselect.EffectiveModelPolicy) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, effectivePolicyOverrideKey{}, cloneEffectivePolicy(policy))
}

// EffectivePolicyOverrideFromContext returns the request-scoped
// EffectiveModelPolicy override attached via WithEffectivePolicyOverride, if any.
func EffectivePolicyOverrideFromContext(ctx context.Context) (modelselect.EffectiveModelPolicy, bool) {
	if ctx == nil {
		return modelselect.EffectiveModelPolicy{}, false
	}
	pol, ok := ctx.Value(effectivePolicyOverrideKey{}).(modelselect.EffectiveModelPolicy)
	if !ok {
		return modelselect.EffectiveModelPolicy{}, false
	}
	return cloneEffectivePolicy(pol), true
}

func cloneEffectivePolicy(p modelselect.EffectiveModelPolicy) modelselect.EffectiveModelPolicy {
	// Value copy preserves unexported allowlist-layer slices used for exact
	// multi-layer glob intersection in modelselect.EffectiveModelPolicy.
	cp := p
	cp.AllowedModes = slices.Clone(p.AllowedModes)
	cp.AllowedCloudModels = slices.Clone(p.AllowedCloudModels)
	cp.AllowedLocalProviders = slices.Clone(p.AllowedLocalProviders)
	cp.AppliedPolicyIDs = slices.Clone(p.AppliedPolicyIDs)
	return cp
}

// NormalizePolicy ensures an EffectiveModelPolicy constructed either via
// modelselect.IntersectPolicies or directly as a struct literal has canonical
// defaults and restriction flags.
func NormalizePolicy(p modelselect.EffectiveModelPolicy) modelselect.EffectiveModelPolicy {
	if p.LockMode == "" {
		p.LockMode = modelselect.LockModeUnrestricted
	}
	if p.MaxReasoningEffort == "" {
		p.MaxReasoningEffort = modelselect.ReasoningEffortMax
	}
	if p.MaxCostTier == "" {
		p.MaxCostTier = modelselect.CostTierUnlimited
	}
	if len(p.AllowedCloudModels) > 0 {
		p.CloudModelsRestricted = true
	}
	if len(p.AllowedLocalProviders) > 0 {
		p.LocalProvidersRestricted = true
	}
	if p.LockMode == modelselect.LockModeCloudAutoOnly {
		p.LockedProfileID = ""
		p.AllowedModes = []modelselect.SelectionMode{modelselect.SelectionModeCloud}
		p.AllowCustomProfileText = false
		p.AllowLocalBYOK = false
		p.AllowedLocalProviders = nil
		p.LocalProvidersRestricted = true
	}
	if !p.AllowLocalBYOK {
		p.AllowedLocalProviders = nil
		p.LocalProvidersRestricted = true
	}
	if len(p.AllowedModes) == 0 && p.LockMode == modelselect.LockModeUnrestricted {
		p.AllowedModes = modelselect.AllSelectionModes()
	}
	return p
}

// EvaluateRequest enforces lock_mode, allowed_modes, allow_custom_profile_text,
// allow_local_byok, and reasoning_effort clamping for an incoming selection.
// Denials record a non-content audit_events row before returning the sentinel error.
func (e *PolicyEvaluator) EvaluateRequest(
	ctx context.Context,
	rawPolicy modelselect.EffectiveModelPolicy,
	sel modelselect.ModelSelection,
	actorUserID string,
	botID string,
) (EvaluatedSelection, error) {
	policy := NormalizePolicy(rawPolicy)
	reqMode := sel.Mode
	if reqMode == "" {
		reqMode = modelselect.SelectionModeCloud
		sel.Mode = reqMode
	}

	switch policy.LockMode {
	case modelselect.LockModeCloudAutoOnly:
		// Auto Lockdown: only pure cloud mode is permitted; reject profile,
		// manual, inline profile_text, or any local:* reference with 403 + audit.
		if sel.Mode != modelselect.SelectionModeCloud ||
			strings.TrimSpace(sel.ProfileID) != "" ||
			strings.TrimSpace(sel.ProfileText) != "" ||
			strings.TrimSpace(sel.ModelRef) != "" {
			e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "cloud_auto_only"), "cloud_auto_only")
			return EvaluatedSelection{}, fmt.Errorf("%w: account is locked to cloud_auto_only", modelselect.ErrModelPolicyViolation)
		}
		clamped, wasClamped := clampEffort(sel.ReasoningEffort, policy.MaxReasoningEffort)
		eff := sel
		eff.ReasoningEffort = clamped
		return EvaluatedSelection{
			RequestedMode:      reqMode,
			EffectiveSelection: eff,
			Policy:             policy,
			EffortClamped:      wasClamped,
		}, nil

	case modelselect.LockModeProfileLocked:
		// Profile Locked: organization mandates locked_profile_id, but only if
		// intersected AllowedModes still permits PROFILE mode (fail closed on
		// disjoint policy layers where IntersectPolicies emptied AllowedModes).
		if !policy.AllowsMode(modelselect.SelectionModeProfile) {
			e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "mode_not_allowed"), "mode_not_allowed")
			return EvaluatedSelection{}, fmt.Errorf("%w: selection mode %q is not allowed", modelselect.ErrModelPolicyViolation, modelselect.SelectionModeProfile)
		}
		lockedID := strings.TrimSpace(policy.LockedProfileID)
		if lockedID == "" {
			e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "profile_locked_missing_id"), "profile_locked_missing_id")
			return EvaluatedSelection{}, fmt.Errorf("%w: locked_profile_id is not configured", modelselect.ErrProfileLocked)
		}
		clamped, wasClamped := clampEffort(sel.ReasoningEffort, policy.MaxReasoningEffort)
		forced := sel.Mode != modelselect.SelectionModeProfile ||
			strings.TrimSpace(sel.ProfileID) != lockedID ||
			strings.TrimSpace(sel.ProfileText) != "" ||
			strings.TrimSpace(sel.ModelRef) != ""
		eff := modelselect.ModelSelection{
			Mode:            modelselect.SelectionModeProfile,
			ProfileID:       lockedID,
			ReasoningEffort: clamped,
		}
		return EvaluatedSelection{
			RequestedMode:       reqMode,
			EffectiveSelection:  eff,
			Policy:              policy,
			ForcedLockedProfile: forced,
			EffortClamped:       wasClamped,
		}, nil

	case modelselect.LockModeCurated, modelselect.LockModeUnrestricted:
		if !policy.AllowsMode(sel.Mode) {
			e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "mode_not_allowed"), "mode_not_allowed")
			return EvaluatedSelection{}, fmt.Errorf("%w: selection mode %q is not allowed", modelselect.ErrModelPolicyViolation, sel.Mode)
		}
		if sel.Mode == modelselect.SelectionModeProfile && strings.TrimSpace(sel.ProfileID) == "" && !policy.AllowCustomProfileText {
			e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "custom_profile_text_disabled"), "custom_profile_text_disabled")
			return EvaluatedSelection{}, fmt.Errorf("%w: inline profile_text is disabled by policy", modelselect.ErrModelPolicyViolation)
		}
		if sel.Mode == modelselect.SelectionModeManual {
			parsed, err := modelselect.ParseModelRef(sel.ModelRef)
			if err != nil {
				return EvaluatedSelection{}, err
			}
			if parsed.Scope == modelselect.ProviderScopeLocal && !policy.AllowLocalBYOK {
				e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "local_byok_disabled"), "local_byok_disabled")
				return EvaluatedSelection{}, fmt.Errorf("%w: local BYOK models are disabled by policy", modelselect.ErrModelPolicyViolation)
			}
			if !AllowsCandidateRef(policy, parsed) {
				e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "model_not_allowed"), "model_not_allowed")
				return EvaluatedSelection{}, fmt.Errorf("%w: model %q is outside policy allowlist", modelselect.ErrModelNotAllowed, parsed.String())
			}
		}
		clamped, wasClamped := clampEffort(sel.ReasoningEffort, policy.MaxReasoningEffort)
		eff := sel
		eff.ReasoningEffort = clamped
		return EvaluatedSelection{
			RequestedMode:      reqMode,
			EffectiveSelection: eff,
			Policy:             policy,
			EffortClamped:      wasClamped,
		}, nil

	default:
		e.recordDenial(ctx, policy, reqMode, actorUserID, botID, safeAuditTarget(sel, policy.LockMode, "unknown_lock_mode"), "unknown_lock_mode")
		return EvaluatedSelection{}, fmt.Errorf("%w: unsupported lock_mode %q", modelselect.ErrModelPolicyViolation, policy.LockMode)
	}
}

// EvaluateTestProfileRequest enforces policy rules for dry-run TestProfile
// requests. Unlike SelectAndStage (which silently redirects non-matching
// selections to locked_profile_id under LockModeProfileLocked), TestProfile
// fails closed with ErrProfileLocked when the caller attempts to test a
// different ProfileID or inline ProfileText under LockModeProfileLocked.
func (e *PolicyEvaluator) EvaluateTestProfileRequest(
	ctx context.Context,
	rawPolicy modelselect.EffectiveModelPolicy,
	sel modelselect.ModelSelection,
	actorUserID string,
	botID string,
) (EvaluatedSelection, error) {
	evaluated, err := e.EvaluateRequest(ctx, rawPolicy, sel, actorUserID, botID)
	if err != nil {
		return EvaluatedSelection{}, err
	}
	if evaluated.Policy.LockMode == modelselect.LockModeProfileLocked && evaluated.ForcedLockedProfile {
		e.recordDenial(
			ctx,
			evaluated.Policy,
			modelselect.SelectionModeProfile,
			actorUserID,
			botID,
			safeAuditTarget(sel, evaluated.Policy.LockMode, "profile_locked_target_mismatch"),
			"profile_locked_target_mismatch",
		)
		return EvaluatedSelection{}, fmt.Errorf("%w: account is locked to profile %q", modelselect.ErrProfileLocked, evaluated.Policy.LockedProfileID)
	}
	return evaluated, nil
}

// CheckManualCandidate verifies a manual model_ref against allow_local_byok,
// glob allowlists, and candidate cost_tier metadata. For cloud:* targets when
// policy.MaxCostTier is stricter than unlimited, uncataloged or unknown-tier
// models fail closed with ErrModelPolicyViolation.
func (e *PolicyEvaluator) CheckManualCandidate(
	ctx context.Context,
	rawPolicy modelselect.EffectiveModelPolicy,
	rawRef string,
	catalog []modelselect.SelectionCandidate,
	localCandidates []modelselect.SelectionCandidate,
	actorUserID string,
	botID string,
) (modelselect.NamespacedModelRef, error) {
	policy := NormalizePolicy(rawPolicy)
	parsed, err := modelselect.ParseModelRef(rawRef)
	if err != nil {
		return modelselect.NamespacedModelRef{}, err
	}
	if policy.LockMode == modelselect.LockModeCloudAutoOnly {
		e.recordDenial(ctx, policy, modelselect.SelectionModeManual, actorUserID, botID, parsed.String(), "cloud_auto_only")
		return modelselect.NamespacedModelRef{}, fmt.Errorf("%w: account is locked to cloud_auto_only", modelselect.ErrModelPolicyViolation)
	}
	if parsed.Scope == modelselect.ProviderScopeLocal && !policy.AllowLocalBYOK {
		e.recordDenial(ctx, policy, modelselect.SelectionModeManual, actorUserID, botID, parsed.String(), "local_byok_disabled")
		return modelselect.NamespacedModelRef{}, fmt.Errorf("%w: local BYOK models are disabled by policy", modelselect.ErrModelPolicyViolation)
	}
	if !AllowsCandidateRef(policy, parsed) {
		e.recordDenial(ctx, policy, modelselect.SelectionModeManual, actorUserID, botID, parsed.String(), "model_not_allowed")
		return modelselect.NamespacedModelRef{}, fmt.Errorf("%w: model %q is outside policy allowlist", modelselect.ErrModelNotAllowed, parsed.String())
	}

	canon := parsed.String()
	switch parsed.Scope {
	case modelselect.ProviderScopeCloud:
		var (
			foundInCatalog bool
			tier           modelselect.CostTier
		)
		for _, c := range catalog {
			if cp, parseErr := modelselect.ParseModelRef(c.Ref); parseErr == nil && cp.String() == canon {
				foundInCatalog = true
				tier = c.CostTier
				break
			}
		}
		if foundInCatalog && tier != "" {
			if !policy.AllowsCostTier(tier) {
				e.recordDenial(ctx, policy, modelselect.SelectionModeManual, actorUserID, botID, canon, "cost_tier_exceeded")
				return modelselect.NamespacedModelRef{}, fmt.Errorf("%w: model %q exceeds max_cost_tier %q", modelselect.ErrModelNotAllowed, canon, policy.MaxCostTier)
			}
		} else if policy.MaxCostTier != "" && policy.MaxCostTier != modelselect.CostTierUnlimited {
			e.recordDenial(ctx, policy, modelselect.SelectionModeManual, actorUserID, botID, canon, "unknown_cost_tier")
			return modelselect.NamespacedModelRef{}, fmt.Errorf("%w: model %q has unknown cost tier under max_cost_tier %q", modelselect.ErrModelPolicyViolation, canon, policy.MaxCostTier)
		}

	case modelselect.ProviderScopeLocal:
		for _, c := range localCandidates {
			if cp, parseErr := modelselect.ParseModelRef(c.Ref); parseErr == nil && cp.String() == canon {
				if c.CostTier != "" && !policy.AllowsCostTier(c.CostTier) {
					e.recordDenial(ctx, policy, modelselect.SelectionModeManual, actorUserID, botID, canon, "cost_tier_exceeded")
					return modelselect.NamespacedModelRef{}, fmt.Errorf("%w: model %q exceeds max_cost_tier %q", modelselect.ErrModelNotAllowed, canon, policy.MaxCostTier)
				}
				break
			}
		}
	}
	return parsed, nil
}

// AllowsCandidateRef checks whether parsed satisfies scope, allow_local_byok,
// and glob allowlist rules (allowed_cloud_models / allowed_local_providers).
func AllowsCandidateRef(rawPolicy modelselect.EffectiveModelPolicy, parsed modelselect.NamespacedModelRef) bool {
	policy := NormalizePolicy(rawPolicy)
	canon := parsed.String()
	if !policy.AllowsModelRef(canon) {
		return false
	}
	switch parsed.Scope {
	case modelselect.ProviderScopeCloud:
		if len(policy.AllowedCloudModels) > 0 && !matchesAnyGlob(canon, policy.AllowedCloudModels, false) {
			return false
		}
		return true
	case modelselect.ProviderScopeLocal:
		if !policy.AllowLocalBYOK || policy.LockMode == modelselect.LockModeCloudAutoOnly {
			return false
		}
		if len(policy.AllowedLocalProviders) > 0 && !matchesAnyLocalProviderGlob(parsed.Provider, canon, policy.AllowedLocalProviders) {
			return false
		}
		return true
	default:
		return false
	}
}

// FilterCandidates returns the deduplicated slice of candidates permitted by
// policy (scope, allowlists, cost tier) and required turn capabilities
// (vision, tool_calls).
func FilterCandidates(
	rawPolicy modelselect.EffectiveModelPolicy,
	cloudCatalog []modelselect.SelectionCandidate,
	localCandidates []modelselect.SelectionCandidate,
	hints modelselect.PromptHints,
	cloudOnly bool,
) []modelselect.SelectionCandidate {
	policy := NormalizePolicy(rawPolicy)
	needVision := hints.HasImages || hints.RequiresVision
	needTools := hints.RequiresTools

	out := make([]modelselect.SelectionCandidate, 0, len(cloudCatalog)+len(localCandidates))
	seen := make(map[string]struct{}, len(cloudCatalog)+len(localCandidates))

	add := func(c modelselect.SelectionCandidate, requireLocalScope bool, requireRouterEligible bool) {
		parsed, err := modelselect.ParseModelRef(c.Ref)
		if err != nil {
			return
		}
		if requireLocalScope && parsed.Scope != modelselect.ProviderScopeLocal {
			return
		}
		if cloudOnly && parsed.Scope != modelselect.ProviderScopeCloud {
			return
		}
		if requireRouterEligible && !c.RouterEligible {
			return
		}
		canon := parsed.String()
		if _, dup := seen[canon]; dup {
			return
		}
		if !AllowsCandidateRef(policy, parsed) {
			return
		}
		if c.CostTier != "" && !policy.AllowsCostTier(c.CostTier) {
			return
		}
		if needVision && !c.SupportsVision {
			return
		}
		if needTools && !c.SupportsTools {
			return
		}
		seen[canon] = struct{}{}
		cp := c
		cp.Ref = canon
		cp.Scope = parsed.Scope
		cp.Provider = parsed.Provider
		cp.Model = parsed.Model
		cp.Aliases = slices.Clone(c.Aliases)
		out = append(out, cp)
	}

	for _, c := range cloudCatalog {
		add(c, false, true)
	}
	if !cloudOnly && policy.AllowLocalBYOK && policy.LockMode != modelselect.LockModeCloudAutoOnly {
		for _, c := range localCandidates {
			// Local candidates advertised by a paired host are eligible for routing
			// unless policy/capabilities filter them out.
			add(c, true, false)
		}
	}
	return out
}

// PostValidateDecision performs mandatory server-side post-validation on any
// classifier output: target MUST exist verbatim in permitted[] and pass policy
// checks, and reasoning_effort is unconditionally clamped to policy.MaxReasoningEffort.
func PostValidateDecision(
	rawPolicy modelselect.EffectiveModelPolicy,
	permitted []modelselect.SelectionCandidate,
	rawTarget string,
	rawEffort modelselect.ReasoningEffort,
	fallbackEffort modelselect.ReasoningEffort,
) (parsed modelselect.NamespacedModelRef, candidate modelselect.SelectionCandidate, effort modelselect.ReasoningEffort, clamped bool, ok bool) {
	policy := NormalizePolicy(rawPolicy)
	p, err := modelselect.ParseModelRef(strings.TrimSpace(rawTarget))
	if err != nil {
		return modelselect.NamespacedModelRef{}, modelselect.SelectionCandidate{}, "", false, false
	}
	if !AllowsCandidateRef(policy, p) {
		return modelselect.NamespacedModelRef{}, modelselect.SelectionCandidate{}, "", false, false
	}
	canon := p.String()
	foundIdx := -1
	for i := range permitted {
		if permitted[i].Ref == canon {
			foundIdx = i
			break
		}
	}
	if foundIdx < 0 {
		return modelselect.NamespacedModelRef{}, modelselect.SelectionCandidate{}, "", false, false
	}
	cand := permitted[foundIdx]
	if cand.CostTier != "" && !policy.AllowsCostTier(cand.CostTier) {
		return modelselect.NamespacedModelRef{}, modelselect.SelectionCandidate{}, "", false, false
	}

	eff := rawEffort
	if !eff.Valid() {
		eff = fallbackEffort
	}
	if !eff.Valid() {
		eff = modelselect.ReasoningEffortAuto
	}
	finalEffort, wasClamped := clampEffort(eff, policy.MaxReasoningEffort)
	return p, cand, finalEffort, wasClamped, true
}

func (e *PolicyEvaluator) recordDenial(
	ctx context.Context,
	policy modelselect.EffectiveModelPolicy,
	reqMode modelselect.SelectionMode,
	actorUserID string,
	botID string,
	target string,
	reason string,
) {
	if e == nil || e.audit == nil {
		return
	}
	ruleID := "lock_mode:" + string(policy.LockMode)
	if len(policy.AppliedPolicyIDs) > 0 && strings.TrimSpace(policy.AppliedPolicyIDs[0]) != "" {
		ruleID = strings.TrimSpace(policy.AppliedPolicyIDs[0])
	}
	_ = e.audit.RecordPolicyViolation(ctx, PolicyAuditEvent{
		ActorUserID:   actorUserID,
		BotID:         botID,
		RequestedMode: reqMode,
		LockMode:      policy.LockMode,
		Target:        target,
		RuleID:        ruleID,
		Reason:        reason,
		Outcome:       auditOutcomeDeny,
	})
}

func safeAuditTarget(sel modelselect.ModelSelection, lockMode modelselect.LockMode, reason string) string {
	// Never include inline ProfileText (could contain user-authored content) in
	// audit targets; record only canonical non-content metadata.
	if sel.Mode == modelselect.SelectionModeManual {
		if parsed, err := modelselect.ParseModelRef(sel.ModelRef); err == nil {
			return fmt.Sprintf("mode=manual target=%s lock_mode=%s reason=%s", parsed.String(), lockMode, reason)
		}
	}
	if sel.Mode == modelselect.SelectionModeProfile && strings.TrimSpace(sel.ProfileID) != "" {
		return fmt.Sprintf("mode=profile profile_id=%s lock_mode=%s reason=%s", strings.TrimSpace(sel.ProfileID), lockMode, reason)
	}
	return fmt.Sprintf("mode=%s lock_mode=%s reason=%s", sel.Mode, lockMode, reason)
}

func clampEffort(requested, ceiling modelselect.ReasoningEffort) (modelselect.ReasoningEffort, bool) {
	clamped := modelselect.ClampReasoningEffort(requested, ceiling)
	wasClamped := requested != "" && requested != modelselect.ReasoningEffortAuto && requested != clamped
	return clamped, wasClamped
}

func matchesAnyGlob(value string, patterns []string, lower bool) bool {
	val := value
	if lower {
		val = strings.ToLower(val)
	}
	for _, raw := range patterns {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		if lower {
			p = strings.ToLower(p)
		}
		if globMatch(p, val) {
			return true
		}
	}
	return false
}

func matchesAnyLocalProviderGlob(provider, canonRef string, patterns []string) bool {
	normProvider := strings.ToLower(strings.TrimSpace(provider))
	normRef := strings.ToLower(strings.TrimSpace(canonRef))
	for _, raw := range patterns {
		p := strings.ToLower(strings.TrimSpace(raw))
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "local:") {
			if globMatch(p, normRef) {
				return true
			}
			stripped := strings.TrimPrefix(p, "local:")
			if idx := strings.IndexByte(stripped, '/'); idx >= 0 {
				stripped = stripped[:idx]
			}
			if globMatch(stripped, normProvider) {
				return true
			}
			continue
		}
		if globMatch(p, normProvider) {
			return true
		}
	}
	return false
}

// globMatch matches value against pattern supporting '*' (crossing '/') and '?'.
func globMatch(pattern, value string) bool {
	if pattern == "*" {
		return true
	}
	if !strings.ContainsAny(pattern, "*?") {
		return pattern == value
	}
	if !strings.Contains(pattern, "*") {
		ok, err := path.Match(pattern, value)
		return err == nil && ok
	}
	p := []rune(pattern)
	v := []rune(value)
	pi, vi := 0, 0
	starIdx, matchIdx := -1, 0
	for vi < len(v) {
		switch {
		case pi < len(p) && (p[pi] == '?' || p[pi] == v[vi]):
			pi++
			vi++
		case pi < len(p) && p[pi] == '*':
			starIdx = pi
			matchIdx = vi
			pi++
		case starIdx != -1:
			pi = starIdx + 1
			matchIdx++
			vi = matchIdx
		default:
			return false
		}
	}
	for pi < len(p) && p[pi] == '*' {
		pi++
	}
	return pi == len(p)
}
