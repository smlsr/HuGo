package registry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/hugo-ai/hugo/pkg/ports"
)

// RoleName identifies one of a bot's four model roles (DESIGN.md section 5).
type RoleName string

const (
	// RoleMain is the primary reasoning and tool-calling model role.
	RoleMain RoleName = "main"
	// RoleComputer is the optional vision model role for screen/computer work.
	RoleComputer RoleName = "computer"
	// RoleApproval is the optional cheap model role for auto-reviewing approvals.
	RoleApproval RoleName = "approval"
	// RoleUpkeep is the optional cheap model role for memory upkeep and titles.
	RoleUpkeep RoleName = "upkeep"
)

// Capability names a model or engine capability required by a RoleName.
type Capability string

const (
	// CapabilityToolCalls indicates structured tool calling support (required for main).
	CapabilityToolCalls Capability = "tool_calls"
	// CapabilityVision indicates image input support (required for computer).
	CapabilityVision Capability = "vision"
)

// ModelRoles configures the models assigned to a bot's four roles.
//
// Fallback rules (DESIGN.md section 5 and DOMAIN-FLOWS.md):
//   - Main is required and must support tool_calls.
//   - Computer is optional; when nil it falls back to Main; when set it must support vision.
//   - Approval is optional; when nil approvals always ask (never falls back to Main).
//   - Upkeep is optional; when nil it falls back to Main.
type ModelRoles struct {
	Main     ModelRef  `json:"main"`
	Computer *ModelRef `json:"computer,omitempty"`
	Approval *ModelRef `json:"approval,omitempty"`
	Upkeep   *ModelRef `json:"upkeep,omitempty"`
}

// RoleValidationError describes one model-role validation failure, naming the
// role and (when applicable) the missing capability.
type RoleValidationError struct {
	Role              RoleName   `json:"role"`
	Engine            string     `json:"engine,omitempty"`
	Model             string     `json:"model,omitempty"`
	MissingCapability Capability `json:"missing_capability,omitempty"`
	Reason            string     `json:"reason"`
	Detail            string     `json:"detail,omitempty"`
}

// Error formats the validation failure naming the role and missing capability.
func (e RoleValidationError) Error() string {
	target := strings.TrimSpace(e.Engine)
	if m := strings.TrimSpace(e.Model); m != "" {
		if target != "" {
			target += "/" + m
		} else {
			target = m
		}
	}
	if e.MissingCapability != "" {
		if target != "" {
			return fmt.Sprintf("model role %q (%s): missing required capability %q", e.Role, target, e.MissingCapability)
		}
		return fmt.Sprintf("model role %q: missing required capability %q", e.Role, e.MissingCapability)
	}
	if e.Detail != "" {
		if target != "" {
			return fmt.Sprintf("model role %q (%s): %s", e.Role, target, e.Detail)
		}
		return fmt.Sprintf("model role %q: %s", e.Role, e.Detail)
	}
	if target != "" {
		return fmt.Sprintf("model role %q (%s): %s", e.Role, target, e.Reason)
	}
	return fmt.Sprintf("model role %q: %s", e.Role, e.Reason)
}

// Unwrap allows callers to match role validation errors with ports.ErrInvalidInput.
func (e RoleValidationError) Unwrap() error {
	return ports.ErrInvalidInput
}

// ValidationErrors aggregates one or more RoleValidationError failures.
type ValidationErrors []RoleValidationError

// Error joins every role validation failure into one readable message.
func (ve ValidationErrors) Error() string {
	parts := make([]string, len(ve))
	for i, e := range ve {
		parts[i] = e.Error()
	}
	return strings.Join(parts, "; ")
}

// Unwrap exposes each RoleValidationError to errors.Is and errors.As.
func (ve ValidationErrors) Unwrap() []error {
	out := make([]error, len(ve))
	for i := range ve {
		out[i] = ve[i]
	}
	return out
}

// ResolvedRole is the effective model assignment for a RoleName after applying
// fallback rules.
type ResolvedRole struct {
	Role RoleName
	Ref  ModelRef
	// Fallback is true when Computer or Upkeep fell back to Main because its
	// dedicated ModelRef was nil.
	Fallback bool
	// AlwaysAsk is true for RoleApproval when ModelRoles.Approval is nil,
	// meaning approvals must always ask a person rather than auto-reviewing.
	AlwaysAsk bool
	// UseComputerMode is true for RoleComputer when a dedicated Computer model
	// is configured, signaling the run loop to expose enter_computer_mode(goal)
	// to the main model instead of direct screen tools (DESIGN.md section 5).
	UseComputerMode bool
}

// ResolveRole applies the canonical fallback rules for targetRole without
// contacting any engine.
func ResolveRole(roles ModelRoles, targetRole RoleName) (ResolvedRole, bool) {
	switch targetRole {
	case RoleMain:
		ok := strings.TrimSpace(roles.Main.Engine) != "" && strings.TrimSpace(roles.Main.Model) != ""
		return ResolvedRole{
			Role: RoleMain,
			Ref:  roles.Main,
		}, ok
	case RoleComputer:
		if roles.Computer != nil {
			ok := strings.TrimSpace(roles.Computer.Engine) != "" && strings.TrimSpace(roles.Computer.Model) != ""
			return ResolvedRole{
				Role:            RoleComputer,
				Ref:             *roles.Computer,
				Fallback:        false,
				UseComputerMode: true,
			}, ok
		}
		ok := strings.TrimSpace(roles.Main.Engine) != "" && strings.TrimSpace(roles.Main.Model) != ""
		return ResolvedRole{
			Role:            RoleComputer,
			Ref:             roles.Main,
			Fallback:        true,
			UseComputerMode: false,
		}, ok
	case RoleApproval:
		if roles.Approval == nil {
			return ResolvedRole{
				Role:      RoleApproval,
				AlwaysAsk: true,
			}, false
		}
		ok := strings.TrimSpace(roles.Approval.Engine) != "" && strings.TrimSpace(roles.Approval.Model) != ""
		return ResolvedRole{
			Role:      RoleApproval,
			Ref:       *roles.Approval,
			AlwaysAsk: false,
		}, ok
	case RoleUpkeep:
		if roles.Upkeep != nil {
			ok := strings.TrimSpace(roles.Upkeep.Engine) != "" && strings.TrimSpace(roles.Upkeep.Model) != ""
			return ResolvedRole{
				Role:     RoleUpkeep,
				Ref:      *roles.Upkeep,
				Fallback: false,
			}, ok
		}
		ok := strings.TrimSpace(roles.Main.Engine) != "" && strings.TrimSpace(roles.Main.Model) != ""
		return ResolvedRole{
			Role:     RoleUpkeep,
			Ref:      roles.Main,
			Fallback: true,
		}, ok
	default:
		return ResolvedRole{Role: targetRole}, false
	}
}

// ValidateRoles verifies that every configured role in roles references an
// available engine, an existing model, a valid effort value, and every
// capability required by that role (main requires tool_calls; computer
// requires vision).
func (r *Registry) ValidateRoles(ctx context.Context, roles ModelRoles) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	var errs ValidationErrors

	if err := r.validateRole(ctx, RoleMain, roles.Main, []Capability{CapabilityToolCalls}, &errs); err != nil {
		return err
	}
	if roles.Computer != nil {
		if err := r.validateRole(ctx, RoleComputer, *roles.Computer, []Capability{CapabilityVision}, &errs); err != nil {
			return err
		}
	}
	if roles.Approval != nil {
		if err := r.validateRole(ctx, RoleApproval, *roles.Approval, nil, &errs); err != nil {
			return err
		}
	}
	if roles.Upkeep != nil {
		if err := r.validateRole(ctx, RoleUpkeep, *roles.Upkeep, nil, &errs); err != nil {
			return err
		}
	}

	if len(errs) > 0 {
		if r.logger != nil {
			r.logger.LogAttrs(ctx, slog.LevelInfo, "eng.eng_catalog",
				slog.String("outcome", "roles_invalid"),
				slog.Int("error_count", len(errs)),
			)
		}
		return errs
	}

	if r.logger != nil {
		r.logger.LogAttrs(ctx, slog.LevelInfo, "eng.eng_catalog",
			slog.String("outcome", "roles_valid"),
		)
	}
	return nil
}

// DriverForRole resolves targetRole according to the fallback rules, verifies
// capability requirements for fallback paths (such as computer falling back to
// main requiring vision), and returns the serving ports.Driver.
// For RoleApproval with Approval == nil, DriverForRole returns (nil, resolved, nil)
// with resolved.AlwaysAsk == true.
func (r *Registry) DriverForRole(ctx context.Context, roles ModelRoles, targetRole RoleName) (ports.Driver, ResolvedRole, error) {
	if err := ctx.Err(); err != nil {
		return nil, ResolvedRole{}, err
	}

	resolved, ok := ResolveRole(roles, targetRole)
	if targetRole == RoleApproval && resolved.AlwaysAsk {
		return nil, resolved, nil
	}
	if !ok {
		return nil, resolved, RoleValidationError{
			Role:   targetRole,
			Engine: resolved.Ref.Engine,
			Model:  resolved.Ref.Model,
			Reason: "missing_ref",
			Detail: "engine and model are required",
		}
	}

	var required []Capability
	switch targetRole {
	case RoleMain:
		required = []Capability{CapabilityToolCalls}
	case RoleComputer:
		required = []Capability{CapabilityVision}
	}

	var errs ValidationErrors
	if err := r.validateRole(ctx, targetRole, resolved.Ref, required, &errs); err != nil {
		return nil, resolved, err
	}
	if len(errs) > 0 {
		return nil, resolved, errs
	}

	drv, err := r.For(resolved.Ref)
	if err != nil {
		return nil, resolved, err
	}
	return drv, resolved, nil
}

func (r *Registry) validateRole(
	ctx context.Context,
	targetRole RoleName,
	ref ModelRef,
	required []Capability,
	errs *ValidationErrors,
) error {
	engineID := strings.TrimSpace(ref.Engine)
	modelID := strings.TrimSpace(ref.Model)
	if engineID == "" || modelID == "" {
		*errs = append(*errs, RoleValidationError{
			Role:   targetRole,
			Engine: engineID,
			Model:  modelID,
			Reason: "missing_ref",
			Detail: "engine and model are required",
		})
		return nil
	}

	if !isValidEffort(ref.Effort) {
		*errs = append(*errs, RoleValidationError{
			Role:   targetRole,
			Engine: engineID,
			Model:  modelID,
			Reason: "invalid_effort",
			Detail: fmt.Sprintf("effort %q must be one of \"\", \"low\", \"medium\", \"high\"", ref.Effort),
		})
		return nil
	}

	cat, model, err := r.LookupModel(ctx, ModelRef{Engine: engineID, Model: modelID, Effort: ref.Effort})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		switch {
		case errors.Is(err, ErrEngineNotFound):
			*errs = append(*errs, RoleValidationError{
				Role:   targetRole,
				Engine: engineID,
				Model:  modelID,
				Reason: "engine_not_found",
				Detail: "engine is not registered",
			})
		case errors.Is(err, ErrEngineUnavailable):
			*errs = append(*errs, RoleValidationError{
				Role:   targetRole,
				Engine: engineID,
				Model:  modelID,
				Reason: "engine_unavailable",
				Detail: fmt.Sprintf("engine is unavailable (%s)", cat.Reason),
			})
		case errors.Is(err, ErrModelNotFound):
			*errs = append(*errs, RoleValidationError{
				Role:   targetRole,
				Engine: engineID,
				Model:  modelID,
				Reason: "model_not_found",
				Detail: "model is not listed in engine catalog",
			})
		default:
			*errs = append(*errs, RoleValidationError{
				Role:   targetRole,
				Engine: engineID,
				Model:  modelID,
				Reason: "lookup_failed",
				Detail: err.Error(),
			})
		}
		return nil
	}

	for _, capName := range required {
		if !supportsCapability(cat.Capabilities, model, capName) {
			*errs = append(*errs, RoleValidationError{
				Role:              targetRole,
				Engine:            engineID,
				Model:             modelID,
				MissingCapability: capName,
				Reason:            "missing_capability",
			})
		}
	}
	return nil
}

func supportsCapability(engineCaps ports.EngineCapabilities, model ports.ModelInfo, capName Capability) bool {
	switch capName {
	case CapabilityToolCalls:
		return engineCaps.ToolCalls && model.ToolCalls
	case CapabilityVision:
		return engineCaps.Vision && model.Vision
	default:
		return false
	}
}

func isValidEffort(effort string) bool {
	switch effort {
	case "", "low", "medium", "high":
		return true
	default:
		return false
	}
}
