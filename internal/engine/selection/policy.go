package selection

import (
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/engine/hugoinference"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/modelselect"
)

func isReservedCloudEngine(provider string) bool {
	return strings.EqualFold(strings.TrimSpace(provider), hugoinference.DriverID)
}

// NormalizeSelection applies canonical defaults to sel (defaulting an empty
// mode to SelectionModeCloud and trimming identifiers).
func NormalizeSelection(sel modelselect.ModelSelection) modelselect.ModelSelection {
	out := sel
	if strings.TrimSpace(string(out.Mode)) == "" {
		out.Mode = modelselect.SelectionModeCloud
	} else {
		out.Mode = modelselect.SelectionMode(strings.ToLower(strings.TrimSpace(string(out.Mode))))
	}
	out.ProfileID = strings.TrimSpace(out.ProfileID)
	out.ModelRef = strings.TrimSpace(out.ModelRef)
	if out.ReasoningEffort != "" {
		out.ReasoningEffort = modelselect.ReasoningEffort(strings.ToLower(strings.TrimSpace(string(out.ReasoningEffort))))
	}
	return out
}

// ValidateSelectionAgainstPolicy enforces the locally synced EffectiveModelPolicy
// fail-closed before any cloud or local dispatch, including offline execution.
//
// Any attempt that violates lock_mode (such as non-cloud selection under
// cloud_auto_only or wrong profile under profile_locked), disallowed modes,
// disabled custom profile text, disabled allow_local_byok, or model/provider
// allowlists returns an error wrapping modelselect.ErrModelPolicyViolation (403).
func ValidateSelectionAgainstPolicy(
	policy modelselect.EffectiveModelPolicy,
	sel modelselect.ModelSelection,
) error {
	sel = NormalizeSelection(sel)

	if err := modelselect.ValidateModelSelection(sel); err != nil {
		return err
	}

	switch policy.LockMode {
	case modelselect.LockModeCloudAutoOnly:
		if sel.Mode != modelselect.SelectionModeCloud {
			return fmt.Errorf("%w: account policy lock_mode=cloud_auto_only permits only cloud mode", modelselect.ErrModelPolicyViolation)
		}
	case modelselect.LockModeProfileLocked:
		if sel.Mode != modelselect.SelectionModeProfile {
			return fmt.Errorf("%w: account policy lock_mode=profile_locked permits only profile mode", modelselect.ErrModelPolicyViolation)
		}
		if strings.TrimSpace(sel.ProfileText) != "" {
			return fmt.Errorf("%w: account policy lock_mode=profile_locked forbids custom profile_text", modelselect.ErrModelPolicyViolation)
		}
		if lockedID := strings.TrimSpace(policy.LockedProfileID); lockedID != "" && sel.ProfileID != lockedID {
			return fmt.Errorf("%w: account policy lock_mode=profile_locked requires profile_id %q", modelselect.ErrModelPolicyViolation, lockedID)
		}
	case modelselect.LockModeCurated, modelselect.LockModeUnrestricted, "":
		// Validated below against allowed_modes, allow_local_byok, and allowlists.
	default:
		return fmt.Errorf("%w: unrecognized lock_mode %q", modelselect.ErrModelPolicyViolation, policy.LockMode)
	}

	if !policy.AllowsMode(sel.Mode) {
		return fmt.Errorf("%w: selection mode %q is disallowed by account policy", modelselect.ErrModelPolicyViolation, sel.Mode)
	}

	switch sel.Mode {
	case modelselect.SelectionModeProfile:
		if strings.TrimSpace(sel.ProfileText) != "" && !policy.AllowCustomProfileText {
			return fmt.Errorf("%w: custom profile_text is disabled by account policy", modelselect.ErrModelPolicyViolation)
		}
	case modelselect.SelectionModeManual:
		parsed, err := modelselect.ParseModelRef(sel.ModelRef)
		if err != nil {
			return err
		}
		if parsed.Scope == modelselect.ProviderScopeLocal {
			if isReservedCloudEngine(parsed.Provider) {
				return fmt.Errorf("%w: local provider %q is reserved for cloud-metered HUGO Inference", modelselect.ErrModelPolicyViolation, parsed.Provider)
			}
			if !policy.AllowLocalBYOK {
				return fmt.Errorf("%w: local BYOK execution is disabled by account policy", modelselect.ErrModelPolicyViolation)
			}
			if !policy.AllowsLocalProvider(parsed.Provider) {
				return fmt.Errorf("%w: local provider %q is disallowed by account policy", modelselect.ErrModelPolicyViolation, parsed.Provider)
			}
		} else if parsed.Scope == modelselect.ProviderScopeCloud {
			if !policy.AllowsCloudModel(parsed.String()) {
				return fmt.Errorf("%w: cloud model %q is disallowed by account policy", modelselect.ErrModelPolicyViolation, parsed.String())
			}
		}
	}

	return nil
}

// ValidateDecisionAgainstPolicy re-validates a resolved SelectDecision against
// the locally synced EffectiveModelPolicy fail-closed and clamps
// ReasoningEffort to policy.MaxReasoningEffort (D-066, D-068).
func ValidateDecisionAgainstPolicy(
	policy modelselect.EffectiveModelPolicy,
	dec modelselect.SelectDecision,
) (modelselect.SelectDecision, modelselect.NamespacedModelRef, error) {
	parsed, err := modelselect.ParseModelRef(strings.TrimSpace(dec.Target))
	if err != nil {
		return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, err
	}

	if dec.ProviderScope != "" && dec.ProviderScope != parsed.Scope {
		return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, fmt.Errorf(
			"%w: provider_scope %q does not match target %q",
			ports.ErrInvalidInput, dec.ProviderScope, parsed.String(),
		)
	}
	if policy.LockMode == modelselect.LockModeProfileLocked {
		if lockedID := strings.TrimSpace(policy.LockedProfileID); lockedID != "" &&
			strings.TrimSpace(dec.ProfileID) != "" && strings.TrimSpace(dec.ProfileID) != lockedID {
			return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, fmt.Errorf(
				"%w: resolved profile_id %q does not match locked profile %q",
				modelselect.ErrModelPolicyViolation, dec.ProfileID, lockedID,
			)
		}
	}

	switch parsed.Scope {
	case modelselect.ProviderScopeLocal:
		if isReservedCloudEngine(parsed.Provider) {
			return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, fmt.Errorf(
				"%w: resolved local target %q cannot invoke cloud-metered HUGO Inference",
				modelselect.ErrModelPolicyViolation, parsed.String(),
			)
		}
		if policy.LockMode == modelselect.LockModeCloudAutoOnly || !policy.AllowLocalBYOK {
			return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, fmt.Errorf(
				"%w: resolved local target %q is disallowed by account policy",
				modelselect.ErrModelPolicyViolation, parsed.String(),
			)
		}
		if !policy.AllowsLocalProvider(parsed.Provider) {
			return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, fmt.Errorf(
				"%w: resolved local provider %q is disallowed by account policy",
				modelselect.ErrModelPolicyViolation, parsed.Provider,
			)
		}
	case modelselect.ProviderScopeCloud:
		if !policy.AllowsCloudModel(parsed.String()) {
			return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, fmt.Errorf(
				"%w: resolved cloud target %q is disallowed by account policy",
				modelselect.ErrModelPolicyViolation, parsed.String(),
			)
		}
	default:
		return modelselect.SelectDecision{}, modelselect.NamespacedModelRef{}, fmt.Errorf(
			"%w: unsupported provider scope %q",
			modelselect.ErrModelPolicyViolation, parsed.Scope,
		)
	}

	normalized := dec
	normalized.Target = parsed.String()
	normalized.ProviderScope = parsed.Scope
	normalized.Provider = parsed.Provider
	normalized.ModelID = parsed.Model
	if normalized.ReasoningEffort == "" {
		normalized.ReasoningEffort = modelselect.ReasoningEffortAuto
	}
	normalized.ReasoningEffort = modelselect.ClampReasoningEffort(normalized.ReasoningEffort, policy.MaxReasoningEffort)
	return normalized, parsed, nil
}

// CanLocalFastPath reports whether sel is eligible for direct local execution
// without a cloud Step 1 round trip (manual local:* pick permitted by the
// locally synced account policy).
func CanLocalFastPath(
	policy modelselect.EffectiveModelPolicy,
	sel modelselect.ModelSelection,
) (modelselect.NamespacedModelRef, bool) {
	sel = NormalizeSelection(sel)
	if sel.Mode != modelselect.SelectionModeManual {
		return modelselect.NamespacedModelRef{}, false
	}
	if err := ValidateSelectionAgainstPolicy(policy, sel); err != nil {
		return modelselect.NamespacedModelRef{}, false
	}
	parsed, err := modelselect.ParseModelRef(sel.ModelRef)
	if err != nil || parsed.Scope != modelselect.ProviderScopeLocal {
		return modelselect.NamespacedModelRef{}, false
	}
	return parsed, true
}
