package transfer

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	xferstore "github.com/hugo-ai/hugo/internal/store/transfers"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// ToolMoveTask is the canonical model tool name for initiating a voluntary
	// host <-> companion transfer from inside a run (docs/spec/DOMAIN-FLOWS.md F35).
	ToolMoveTask = "move_task"
)

var moveTaskSchema = json.RawMessage(`{
	"type": "object",
	"required": ["target_placement"],
	"properties": {
		"target_placement": {
			"type": "string",
			"enum": ["host", "companion"],
			"description": "Destination side for this task: host or companion."
		},
		"target_device_id": {
			"type": "string",
			"description": "Optional explicit target device ULID."
		},
		"mode": {
			"type": "string",
			"enum": ["checkpoint", "live"],
			"default": "checkpoint"
		},
		"reason": {
			"type": "string",
			"description": "Short human-readable reason for moving the task."
		},
		"pin_placement": {
			"type": "boolean",
			"default": false
		}
	}
}`)

type moveTaskArgs struct {
	TargetPlacement string `json:"target_placement"`
	TargetDeviceID  string `json:"target_device_id,omitempty"`
	Mode            string `json:"mode,omitempty"`
	Reason          string `json:"reason,omitempty"`
	PinPlacement    bool   `json:"pin_placement,omitempty"`
}

type taintChecker interface {
	Tainted(ctx context.Context, runID string) (bool, error)
}

type isTaintedErrChecker interface {
	IsTainted(ctx context.Context, runID string) (bool, error)
}

type isTaintedBoolChecker interface {
	IsTainted(runID string) bool
}

func policyRunTainted(ctx context.Context, pol ports.Policy, runID string) (bool, error) {
	runID = strings.TrimSpace(runID)
	if pol == nil || runID == "" {
		return false, nil
	}
	if tc, ok := pol.(taintChecker); ok {
		return tc.Tainted(ctx, runID)
	}
	if tc, ok := pol.(isTaintedErrChecker); ok {
		return tc.IsTainted(ctx, runID)
	}
	if tc, ok := pol.(isTaintedBoolChecker); ok {
		return tc.IsTainted(runID), nil
	}
	return false, nil
}

// MoveTaskPolicyGate enforces F35 §1 policy rules for bot-initiated `move_task`:
// tainted runs (either req.Tainted or tracker-backed via Tainted/IsTainted) are
// denied in EVERY policy mode (including PolicyModeFull), failing closed on
// taint lookup errors; untainted runs delegate to pol.Decide and floor Allow
// to Ask unless PolicyModeFull.
func MoveTaskPolicyGate(ctx context.Context, pol ports.Policy, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if req.Tainted {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "tainted runs cannot invoke move_task without human confirmation",
		}, nil
	}
	if tainted, err := policyRunTainted(ctx, pol, req.RunID); err != nil {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "tainted run check failed; refusing move_task",
		}, nil
	} else if tainted {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "tainted runs cannot invoke move_task without human confirmation",
		}, nil
	}
	if req.Kind == "" {
		req.Kind = ports.ActionKindChange
	}
	if pol == nil {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    req.Kind,
			Reason:  "move_task requires human approval",
		}, nil
	}
	dec, err := pol.Decide(ctx, req)
	if err != nil {
		return dec, err
	}
	if strings.EqualFold(strings.TrimSpace(dec.Step), "taint") {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    ports.ActionKindChange,
			Step:    "taint",
			Reason:  "tainted runs cannot invoke move_task without human confirmation",
		}, nil
	}
	if dec.Outcome == ports.PolicyOutcomeAllow && req.Mode != ports.PolicyModeFull {
		dec.Outcome = ports.PolicyOutcomeAsk
		if dec.Reason == "" {
			dec.Reason = "move_task requires human approval outside full mode"
		}
	}
	return dec, nil
}

type gatedPolicy struct {
	base ports.Policy
}

// GatePolicy wraps base so ToolMoveTask calls always pass through MoveTaskPolicyGate
// while all other tools delegate directly to base.
func GatePolicy(base ports.Policy) ports.Policy {
	return gatedPolicy{base: base}
}

func (g gatedPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if strings.EqualFold(strings.TrimSpace(req.Call.Name), ToolMoveTask) {
		return MoveTaskPolicyGate(ctx, g.base, req)
	}
	if g.base == nil {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    req.Kind,
			Reason:  "no policy engine configured",
		}, nil
	}
	return g.base.Decide(ctx, req)
}

// Tainted forwards tracker-backed taint checks to the wrapped policy when supported.
func (g gatedPolicy) Tainted(ctx context.Context, runID string) (bool, error) {
	return policyRunTainted(ctx, g.base, runID)
}

// IsTainted forwards tracker-backed taint checks to the wrapped policy when supported.
func (g gatedPolicy) IsTainted(ctx context.Context, runID string) (bool, error) {
	return policyRunTainted(ctx, g.base, runID)
}

// RegisterTools registers the `move_task` tool on reg, backed by svc.
// Tool dispatch through loop.Runner / park.Manager always executes policy.Decide
// and writes the audit row strictly prior to invoking this handler.
func RegisterTools(reg *loop.ToolRegistry, svc *Service) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	if svc == nil {
		return fmt.Errorf("%w: transfer service is required", ports.ErrInvalidInput)
	}

	handler := func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		var args moveTaskArgs
		if err := json.Unmarshal(tc.Call.Arguments, &args); err != nil {
			return loop.ToolResult{Content: fmt.Sprintf("invalid arguments: %v", err), IsError: true}, nil
		}
		mode := strings.TrimSpace(args.Mode)
		if mode == "" {
			mode = xferstore.ModeCheckpoint
		}
		acctCtx := ports.WithAccount(ctx, tc.AccountID)
		tx, err := svc.CreateRunTransfer(acctCtx, tc.RunID, CreateTransferInput{
			TargetPlacement:  strings.TrimSpace(args.TargetPlacement),
			TargetDeviceID:   strings.TrimSpace(args.TargetDeviceID),
			Mode:             mode,
			Reason:           strings.TrimSpace(args.Reason),
			IncludeWorkspace: true,
			IncludeKV:        true,
			PinPlacement:     args.PinPlacement,
		}, Actor{Kind: xferstore.ActorBot, ID: tc.BotID})
		if err != nil {
			return loop.ToolResult{Content: fmt.Sprintf("transfer refused: %v", err), IsError: true}, nil
		}
		out, _ := json.Marshal(map[string]any{
			"transfer_id":      tx.ID,
			"run_id":           tx.RunID,
			"status":           tx.Status,
			"source_device_id": tx.SourceDeviceID,
			"target_device_id": tx.TargetDeviceID,
			"from_fence":       tx.FromFence,
			"to_fence":         tx.ToFence,
		})
		return loop.ToolResult{
			Content: string(out),
			Summary: fmt.Sprintf("Initiated %s transfer %s to %s (%s)", tx.Mode, tx.ID, args.TargetPlacement, tx.Status),
		}, nil
	}

	return reg.Register(
		ToolMoveTask,
		handler,
		&ports.ToolAnnotations{ReadOnlyHint: false, IdempotentHint: false},
		loop.WithDescription("Move the current running task between host and companion (parks snapshot, hands over bot lease at fence+1, and resumes with pinned prompt pack). Browser profiles and computer sessions never move."),
		loop.WithInputSchema(moveTaskSchema),
		loop.WithClass(loop.ToolClassBuiltin),
		loop.WithActionKind(ports.ActionKindChange),
	)
}
