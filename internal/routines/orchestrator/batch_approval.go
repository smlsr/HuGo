package orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/cards"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/store/approvals"
	storeprodcap "github.com/hugo-ai/hugo/internal/store/prodcap"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

const (
	// BatchApprovalToolName is the canonical synthetic tool name attached to a
	// grouped routine approval/MFA card submitted through ports.Approvals.Await.
	BatchApprovalToolName = "routine_batch_approval"

	// BatchItemKindApproval identifies a policy.Decide ask item in a batched card.
	BatchItemKindApproval = "approval"

	// BatchItemKindMFA identifies an MFA / sign-in confirmation item in a batched card.
	BatchItemKindMFA = "mfa"

	maxBatchSummaryFieldRunes = 160
)

// AuditRecorder persists hash-chained audit rows strictly before side-effect
// dispatch (satisfied by *audit.Recorder and test doubles).
type AuditRecorder interface {
	Record(ctx context.Context, entry audit.Entry) (approvals.AuditEvent, error)
}

var _ AuditRecorder = (*audit.Recorder)(nil)

// PlannedSideEffect describes one discrete tool or MFA side effect belonging to
// a DAG step that must pass policy.Decide and write an individual audit row
// before dispatch (DOMAIN-FLOWS.md F2, F25).
type PlannedSideEffect struct {
	StepKey          string            `json:"step_key"`
	StepID           string            `json:"step_id,omitempty"`
	StepTitle        string            `json:"step_title,omitempty"`
	EffectIndex      int               `json:"effect_index"`
	Call             ports.ToolCall    `json:"call"`
	Kind             ports.ActionKind  `json:"kind,omitempty"`
	Site             string            `json:"site,omitempty"`
	Target           string            `json:"target,omitempty"`
	Recipients       []string          `json:"recipients,omitempty"`
	AmountUSD        float64           `json:"amount_usd,omitempty"`
	ReadOnlyHint     bool              `json:"read_only_hint,omitempty"`
	RequiresApproval bool              `json:"requires_approval,omitempty"`
	RequiresMFA      bool              `json:"requires_mfa,omitempty"`
	MFADomain        string            `json:"mfa_domain,omitempty"`
	MFAStrategy      string            `json:"mfa_strategy,omitempty"`
	MFAChallengeID   string            `json:"mfa_challenge_id,omitempty"`
	Summary          string            `json:"summary,omitempty"`
	Metadata         map[string]string `json:"metadata,omitempty"`
}

// RequiresGovernance reports whether e represents a mutating, always-ask, exec,
// MFA, or explicitly approval-gated side effect that MUST fail closed if no
// policy engine or audit recorder is wired.
func (e PlannedSideEffect) RequiresGovernance() bool {
	if e.RequiresMFA || e.RequiresApproval {
		return true
	}
	if e.Kind != "" && e.Kind != ports.ActionKindRead {
		return true
	}
	return !e.ReadOnlyHint && e.Call.Name != "" && e.Kind != ports.ActionKindRead
}

// BatchedApprovalItem represents one pending step side effect or MFA prompt
// grouped inside a single BatchedApprovalCard.
type BatchedApprovalItem struct {
	ItemID         string               `json:"item_id"`
	StepKey        string               `json:"step_key"`
	StepID         string               `json:"step_id,omitempty"`
	StepTitle      string               `json:"step_title,omitempty"`
	StepOrder      int                  `json:"step_order"`
	ItemKind       string               `json:"item_kind"` // "approval" | "mfa"
	Effect         PlannedSideEffect    `json:"effect"`
	Decision       ports.PolicyDecision `json:"decision"`
	Summary        string               `json:"summary"`
	MFADomain      string               `json:"mfa_domain,omitempty"`
	MFAStrategy    string               `json:"mfa_strategy,omitempty"`
	MFAChallengeID string               `json:"mfa_challenge_id,omitempty"`
}

// BatchedApprovalCard groups multiple pending routine step approvals and MFA
// prompts from a wave into one UI approval card (CAP-RTN-ORCHESTRATOR AC-3).
type BatchedApprovalCard struct {
	BatchID        string                `json:"batch_id"`
	AccountID      string                `json:"account_id"`
	BotID          string                `json:"bot_id,omitempty"`
	ConversationID string                `json:"conversation_id,omitempty"`
	RoutineID      string                `json:"routine_id"`
	FireID         string                `json:"fire_id"`
	RunID          string                `json:"run_id"`
	Summary        string                `json:"summary"`
	StrictestKind  ports.ActionKind      `json:"strictest_kind"`
	Items          []BatchedApprovalItem `json:"items"`
	CreatedAt      time.Time             `json:"created_at"`
}

// BatchAnswer carries the human user's answer to a BatchedApprovalCard.
// Callers may answer the entire batch via Batch, or provide per-item answers
// keyed by BatchedApprovalItem.ItemID (or StepKey) in PerItem.
type BatchAnswer struct {
	BatchID   string                          `json:"batch_id"`
	Batch     ports.ApprovalAnswer            `json:"batch"`
	PerItem   map[string]ports.ApprovalAnswer `json:"per_item,omitempty"`
	Untrusted bool                            `json:"untrusted,omitempty"`
	Source    string                          `json:"source,omitempty"`
}

// BatchApprover presents a single BatchedApprovalCard to a human user and
// blocks until answered, expired, or cancelled.
type BatchApprover interface {
	AwaitBatch(ctx context.Context, card BatchedApprovalCard) (BatchAnswer, error)
}

// BatchApproverFunc adapts a function to BatchApprover.
type BatchApproverFunc func(ctx context.Context, card BatchedApprovalCard) (BatchAnswer, error)

// AwaitBatch invokes f(ctx, card).
func (f BatchApproverFunc) AwaitBatch(ctx context.Context, card BatchedApprovalCard) (BatchAnswer, error) {
	if f == nil {
		return BatchAnswer{}, ErrApprovalUnavailable
	}
	return f(ctx, card)
}

// PortBatchApprover adapts ports.Approvals (such as POL-CARDS *cards.Service or
// ports.ScriptedApprovals) to BatchApprover, invoking Approvals.Await EXACTLY
// ONCE per BatchedApprovalCard.
type PortBatchApprover struct {
	approvals ports.Approvals
}

var _ BatchApprover = (*PortBatchApprover)(nil)

// NewPortBatchApprover wraps approvals as a BatchApprover.
func NewPortBatchApprover(approvals ports.Approvals) *PortBatchApprover {
	if approvals == nil {
		return nil
	}
	return &PortBatchApprover{approvals: approvals}
}

type batchCardManifestItem struct {
	ItemID      string           `json:"item_id"`
	StepKey     string           `json:"step_key"`
	StepTitle   string           `json:"step_title,omitempty"`
	ItemKind    string           `json:"item_kind"`
	Tool        string           `json:"tool,omitempty"`
	ActionKind  ports.ActionKind `json:"action_kind"`
	Target      string           `json:"target,omitempty"`
	Site        string           `json:"site,omitempty"`
	MFADomain   string           `json:"mfa_domain,omitempty"`
	MFAStrategy string           `json:"mfa_strategy,omitempty"`
	Summary     string           `json:"summary"`
}

type batchCardManifest struct {
	BatchID   string                  `json:"batch_id"`
	RoutineID string                  `json:"routine_id"`
	FireID    string                  `json:"fire_id"`
	ItemCount int                     `json:"item_count"`
	Items     []batchCardManifestItem `json:"items"`
}

// AwaitBatch submits ONE ports.ApprovalRequest representing the entire batch.
func (a *PortBatchApprover) AwaitBatch(ctx context.Context, card BatchedApprovalCard) (BatchAnswer, error) {
	if a == nil || a.approvals == nil {
		return BatchAnswer{}, ErrApprovalUnavailable
	}

	manifest := batchCardManifest{
		BatchID:   card.BatchID,
		RoutineID: card.RoutineID,
		FireID:    card.FireID,
		ItemCount: len(card.Items),
		Items:     make([]batchCardManifestItem, len(card.Items)),
	}
	stepKeys := make([]string, 0, len(card.Items))
	hasMFA := false
	for i, item := range card.Items {
		manifest.Items[i] = batchCardManifestItem{
			ItemID:      item.ItemID,
			StepKey:     item.StepKey,
			StepTitle:   item.StepTitle,
			ItemKind:    item.ItemKind,
			Tool:        item.Effect.Call.Name,
			ActionKind:  item.Decision.Kind,
			Target:      item.Effect.Target,
			Site:        item.Effect.Site,
			MFADomain:   item.MFADomain,
			MFAStrategy: item.MFAStrategy,
			Summary:     item.Summary,
		}
		stepKeys = append(stepKeys, item.StepKey)
		if item.ItemKind == BatchItemKindMFA {
			hasMFA = true
		}
	}
	argsJSON, err := json.Marshal(manifest)
	if err != nil {
		return BatchAnswer{}, fmt.Errorf("orchestrator: marshal batch card manifest: %w", err)
	}

	meta := map[string]string{
		"batched":         "true",
		"batch_id":        card.BatchID,
		"batch_count":     strconv.Itoa(len(card.Items)),
		"routine_id":      card.RoutineID,
		"fire_id":         card.FireID,
		"origin":          "routine",
		"step_keys":       strings.Join(stepKeys, ","),
		"contains_mfa":    strconv.FormatBool(hasMFA),
		"bot_id":          card.BotID,
		"conversation_id": card.ConversationID,
	}

	req := ports.ApprovalRequest{
		ID:             card.BatchID,
		AccountID:      card.AccountID,
		BotID:          card.BotID,
		ConversationID: card.ConversationID,
		RunID:          truncateULID(card.RunID),
		Call: ports.ToolCall{
			ID:        card.BatchID,
			Name:      BatchApprovalToolName,
			Arguments: argsJSON,
		},
		Decision: ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    card.StrictestKind,
			Reason:  fmt.Sprintf("batched_%d_routine_steps", len(card.Items)),
			Step:    "routine_batch",
		},
		Summary:  card.Summary,
		Metadata: meta,
	}

	ans, err := a.approvals.Await(ctx, req)
	if err != nil {
		return BatchAnswer{BatchID: card.BatchID, Batch: ans}, err
	}
	return BatchAnswer{
		BatchID: card.BatchID,
		Batch:   ans,
	}, nil
}

// stepPolicyVerdict summarizes pre-dispatch policy evaluation for one step.
type stepPolicyVerdict struct {
	StepKey      string
	Allowed      bool
	Denied       bool
	ErrorCode    string
	DenyReason   string
	PendingItems []BatchedApprovalItem
}

// batchItemResolution reports the resolved approval + pre-dispatch audit result
// for one BatchedApprovalItem.
type batchItemResolution struct {
	Item      BatchedApprovalItem
	Allowed   bool
	ErrorCode string
	Reason    string
	Err       error
}

// policyGate enforces F2 policy.Decide + individual pre-dispatch audit rows and
// coordinates wave-level batched approval cards.
type policyGate struct {
	policy   ports.Policy
	approver BatchApprover
	audit    AuditRecorder
	clock    ports.Clock
}

func newPolicyGate(policy ports.Policy, approver BatchApprover, auditRec AuditRecorder, clk ports.Clock) *policyGate {
	if clk == nil {
		clk = ports.RealClock{}
	}
	return &policyGate{
		policy:   policy,
		approver: approver,
		audit:    auditRec,
		clock:    clk,
	}
}

type stepExecMeta struct {
	AccountID      string
	BotID          string
	ConversationID string
	RoutineID      string
	FireID         string
	RunID          string
	PolicyMode     ports.PolicyMode
	Tainted        bool
	KnownSecrets   []string
}

// EvaluateStep evaluates policy.Decide individually for every PlannedSideEffect
// on cs and writes an individual audit row for every decision. Steps with
// side effects returning PolicyOutcomeAsk (or MFA) are returned in PendingItems
// for wave-level batching; allowed side effects are already audited before
// dispatch.
func (g *policyGate) EvaluateStep(ctx context.Context, meta stepExecMeta, cs *CompiledStep) stepPolicyVerdict {
	verdict := stepPolicyVerdict{
		StepKey: cs.Spec.StepKey,
		Allowed: true,
	}
	if len(cs.SideEffects) == 0 {
		return verdict
	}

	requiresGov := false
	for _, eff := range cs.SideEffects {
		if eff.RequiresGovernance() {
			requiresGov = true
			break
		}
	}

	// Fail closed whenever a mutating/always-ask/exec/MFA side effect lacks a
	// policy engine or pre-dispatch audit recorder (DOMAIN-FLOWS.md F2).
	if requiresGov && g.policy == nil {
		verdict.Allowed = false
		verdict.Denied = true
		verdict.ErrorCode = "policy_unavailable"
		verdict.DenyReason = ErrPolicyUnavailable.Error()
		return verdict
	}
	if requiresGov && g.audit == nil {
		verdict.Allowed = false
		verdict.Denied = true
		verdict.ErrorCode = audit.ErrCodeAuditUnavailable
		verdict.DenyReason = audit.ErrAuditUnavailable.Error()
		return verdict
	}
	if g.policy == nil {
		// Purely read-only tool with no policy engine configured.
		return verdict
	}

	mode := meta.PolicyMode
	if mode == "" {
		mode = ports.PolicyModeAsk
	}

	for idx, eff := range cs.SideEffects {
		req := buildPolicyRequest(meta, cs, eff, mode)
		dec, err := g.policy.Decide(ctx, req)
		if err != nil {
			_ = g.recordAudit(ctx, meta, eff, ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    req.Kind,
				Reason:  "policy_error",
			}, "policy_error")
			verdict.Allowed = false
			verdict.Denied = true
			verdict.ErrorCode = "policy_error"
			verdict.DenyReason = scrubSecretText(err.Error(), meta.KnownSecrets)
			verdict.PendingItems = nil
			return verdict
		}
		if dec.Kind == "" {
			dec.Kind = req.Kind
		}

		// Explicit requires_approval or requires_mfa can escalate allow -> ask
		// (strictest wins) without ever weakening deny.
		if dec.Outcome == ports.PolicyOutcomeAllow && (eff.RequiresApproval || eff.RequiresMFA) {
			dec.Outcome = ports.PolicyOutcomeAsk
			if dec.Reason == "" {
				if eff.RequiresMFA {
					dec.Reason = "step_requires_mfa"
				} else {
					dec.Reason = "step_requires_approval"
				}
			}
		}

		switch dec.Outcome {
		case ports.PolicyOutcomeDeny:
			if auditErr := g.recordAudit(ctx, meta, eff, dec, "deny"); auditErr != nil {
				verdict.Allowed = false
				verdict.Denied = true
				verdict.ErrorCode = audit.ErrCodeAuditUnavailable
				verdict.DenyReason = audit.ErrAuditUnavailable.Error()
				verdict.PendingItems = nil
				return verdict
			}
			verdict.Allowed = false
			verdict.Denied = true
			verdict.ErrorCode = "policy_denied"
			verdict.DenyReason = scrubSecretText(firstNonEmptyStr(dec.Reason, ErrPolicyDenied.Error()), meta.KnownSecrets)
			verdict.PendingItems = nil
			return verdict

		case ports.PolicyOutcomeAllow:
			// F2 invariant: write individual pre-dispatch audit row BEFORE dispatch;
			// fail closed if audit persistence fails.
			if g.audit != nil {
				if auditErr := g.recordAudit(ctx, meta, eff, dec, "allow"); auditErr != nil {
					verdict.Allowed = false
					verdict.Denied = true
					verdict.ErrorCode = audit.ErrCodeAuditUnavailable
					verdict.DenyReason = audit.ErrAuditUnavailable.Error()
					verdict.PendingItems = nil
					return verdict
				}
			}

		case ports.PolicyOutcomeAsk:
			// Record individual policy-ask audit row first (fail closed on error).
			if g.audit != nil {
				if auditErr := g.recordAudit(ctx, meta, eff, dec, "ask"); auditErr != nil {
					verdict.Allowed = false
					verdict.Denied = true
					verdict.ErrorCode = audit.ErrCodeAuditUnavailable
					verdict.DenyReason = audit.ErrAuditUnavailable.Error()
					verdict.PendingItems = nil
					return verdict
				}
			}
			itemKind := BatchItemKindApproval
			if eff.RequiresMFA {
				itemKind = BatchItemKindMFA
			}
			item := BatchedApprovalItem{
				ItemID:         fmt.Sprintf("%s#%d", cs.Spec.StepKey, idx),
				StepKey:        cs.Spec.StepKey,
				StepID:         cs.Spec.ID,
				StepTitle:      cs.Spec.Title,
				StepOrder:      cs.Spec.StepOrder,
				ItemKind:       itemKind,
				Effect:         eff,
				Decision:       dec,
				Summary:        formatItemApprovalSummary(cs, eff, dec, meta.KnownSecrets),
				MFADomain:      scrubSecretText(eff.MFADomain, meta.KnownSecrets),
				MFAStrategy:    eff.MFAStrategy,
				MFAChallengeID: eff.MFAChallengeID,
			}
			verdict.Allowed = false
			verdict.PendingItems = append(verdict.PendingItems, item)

		default:
			// Unknown or unset outcome fails closed.
			_ = g.recordAudit(ctx, meta, eff, dec, "deny_unknown_outcome")
			verdict.Allowed = false
			verdict.Denied = true
			verdict.ErrorCode = "policy_denied"
			verdict.DenyReason = "policy returned unrecognized outcome"
			verdict.PendingItems = nil
			return verdict
		}
	}

	return verdict
}

// ResolveBatch presents all pendingItems across the wave in ONE BatchedApprovalCard,
// validates the human answer (rejecting untrusted answers), and writes an
// individual pre-dispatch audit row for every single side effect before returning
// per-item resolutions.
func (g *policyGate) ResolveBatch(ctx context.Context, meta stepExecMeta, pendingItems []BatchedApprovalItem) (BatchedApprovalCard, []batchItemResolution) {
	sorted := slices.Clone(pendingItems)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].StepOrder != sorted[j].StepOrder {
			return sorted[i].StepOrder < sorted[j].StepOrder
		}
		if sorted[i].StepKey != sorted[j].StepKey {
			return sorted[i].StepKey < sorted[j].StepKey
		}
		return sorted[i].Effect.EffectIndex < sorted[j].Effect.EffectIndex
	})

	now := g.clock.Now().UTC()
	card := BatchedApprovalCard{
		BatchID:        storeprodcap.NewULID(),
		AccountID:      meta.AccountID,
		BotID:          meta.BotID,
		ConversationID: meta.ConversationID,
		RoutineID:      meta.RoutineID,
		FireID:         meta.FireID,
		RunID:          meta.RunID,
		StrictestKind:  strictestActionKind(sorted),
		Items:          sorted,
		CreatedAt:      now,
	}
	card.Summary = formatBatchedCardSummary(card, meta.KnownSecrets)

	failAll := func(code, reason, auditOutcome string, cause error) (BatchedApprovalCard, []batchItemResolution) {
		out := make([]batchItemResolution, len(sorted))
		for i, item := range sorted {
			_ = g.recordAudit(ctx, meta, item.Effect, item.Decision, auditOutcome)
			out[i] = batchItemResolution{
				Item:      item,
				Allowed:   false,
				ErrorCode: code,
				Reason:    reason,
				Err:       cause,
			}
		}
		return card, out
	}

	// Fail closed if no approver or audit recorder is available.
	if g.approver == nil {
		return failAll("approval_unavailable", ErrApprovalUnavailable.Error(), "approval_unavailable", ErrApprovalUnavailable)
	}
	if g.audit == nil {
		return failAll(audit.ErrCodeAuditUnavailable, audit.ErrAuditUnavailable.Error(), audit.ErrCodeAuditUnavailable, audit.ErrAuditUnavailable)
	}

	ans, err := g.approver.AwaitBatch(ctx, card)
	if err != nil {
		code := "approval_denied"
		outcome := "approval_denied"
		switch {
		case errors.Is(err, cards.ErrExpired):
			code = cards.CodeApprovalExpired
			outcome = "approval_expired"
		case errors.Is(err, cards.ErrUntrustedAnswer):
			code = cards.CodeUntrustedAnswer
			outcome = "untrusted_answer"
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			code = "approval_cancelled"
			outcome = "approval_cancelled"
		}
		return failAll(code, scrubSecretText(err.Error(), meta.KnownSecrets), outcome, err)
	}

	if isUntrustedBatchAnswer(ans) {
		return failAll(cards.CodeUntrustedAnswer, cards.ErrUntrustedAnswer.Error(), "untrusted_answer", cards.ErrUntrustedAnswer)
	}

	resolutions := make([]batchItemResolution, len(sorted))
	for i, item := range sorted {
		itemAns := ans.Batch
		if ans.PerItem != nil {
			if specific, ok := ans.PerItem[item.ItemID]; ok {
				itemAns = specific
			} else if specific, ok := ans.PerItem[item.StepKey]; ok {
				itemAns = specific
			}
		}
		if isUntrustedActor(itemAns.AnsweredBy) {
			_ = g.recordAudit(ctx, meta, item.Effect, item.Decision, "untrusted_answer")
			resolutions[i] = batchItemResolution{
				Item:      item,
				Allowed:   false,
				ErrorCode: cards.CodeUntrustedAnswer,
				Reason:    cards.ErrUntrustedAnswer.Error(),
				Err:       cards.ErrUntrustedAnswer,
			}
			continue
		}

		allowed := itemAns.Allowed
		if itemAns.Kind != "" {
			allowed = itemAns.Kind.Allowed()
		}

		if allowed {
			outcome := string(itemAns.Kind)
			if outcome == "" {
				outcome = "approved_dispatch"
			}
			actor := actorForApproval(meta.BotID, itemAns.AnsweredBy)
			// F2 AC-3 invariant: every individual side effect writes its OWN
			// hash-chained pre-dispatch audit row before dispatch; if audit
			// persistence fails, fail closed and never dispatch.
			if auditErr := g.recordAuditWithActor(ctx, meta, actor, item.Effect, item.Decision, outcome); auditErr != nil {
				resolutions[i] = batchItemResolution{
					Item:      item,
					Allowed:   false,
					ErrorCode: audit.ErrCodeAuditUnavailable,
					Reason:    audit.ErrAuditUnavailable.Error(),
					Err:       fmt.Errorf("%w: %v", audit.ErrAuditUnavailable, auditErr),
				}
				continue
			}
			resolutions[i] = batchItemResolution{
				Item:    item,
				Allowed: true,
			}
			continue
		}

		actor := actorForApproval(meta.BotID, itemAns.AnsweredBy)
		_ = g.recordAuditWithActor(ctx, meta, actor, item.Effect, item.Decision, "approval_denied")
		resolutions[i] = batchItemResolution{
			Item:      item,
			Allowed:   false,
			ErrorCode: "approval_denied",
			Reason:    scrubSecretText(firstNonEmptyStr(itemAns.Note, ErrApprovalDenied.Error()), meta.KnownSecrets),
			Err:       ErrApprovalDenied,
		}
	}

	return card, resolutions
}

func (g *policyGate) recordAudit(ctx context.Context, meta stepExecMeta, eff PlannedSideEffect, dec ports.PolicyDecision, outcome string) error {
	actor := "routine"
	if meta.BotID != "" {
		actor = "bot:" + meta.BotID
	}
	return g.recordAuditWithActor(ctx, meta, actor, eff, dec, outcome)
}

func (g *policyGate) recordAuditWithActor(ctx context.Context, meta stepExecMeta, actor string, eff PlannedSideEffect, dec ports.PolicyDecision, outcome string) error {
	if g.audit == nil {
		return audit.ErrAuditUnavailable
	}
	toolName := strings.TrimSpace(eff.Call.Name)
	if toolName == "" {
		if eff.RequiresMFA {
			toolName = "mfa_verify"
		} else {
			toolName = "routine_step:" + eff.StepKey
		}
	}
	kind := dec.Kind
	if kind == "" {
		kind = eff.Kind
	}
	if kind == "" {
		kind = ports.ActionKindChange
	}
	target := firstNonEmptyStr(eff.Target, eff.Site, eff.MFADomain, eff.StepKey)
	_, err := g.audit.Record(ctx, audit.Entry{
		AccountID: meta.AccountID,
		At:        g.clock.Now().UTC(),
		Actor:     actor,
		BotID:     truncateULID(meta.BotID),
		RunID:     truncateULID(meta.RunID),
		Tool:      toolName,
		Kind:      kind,
		Target:    scrubSecretText(target, meta.KnownSecrets),
		RuleID:    dec.RuleID,
		Outcome:   outcome,
		Secrets:   meta.KnownSecrets,
	})
	if err != nil {
		if errors.Is(err, audit.ErrAuditUnavailable) {
			return err
		}
		return fmt.Errorf("%w: %v", audit.ErrAuditUnavailable, err)
	}
	return nil
}

func buildPolicyRequest(meta stepExecMeta, cs *CompiledStep, eff PlannedSideEffect, mode ports.PolicyMode) ports.PolicyRequest {
	call := eff.Call
	if call.ID == "" {
		call.ID = fmt.Sprintf("%s_%d", cs.Spec.StepKey, eff.EffectIndex)
	}
	kind := eff.Kind
	if kind == "" && call.Name != "" {
		var ann *ports.ToolAnnotations
		if eff.ReadOnlyHint {
			ann = &ports.ToolAnnotations{ReadOnlyHint: true}
		}
		kind = kinds.Classify(kinds.FromToolCall(call, ann), nil)
	}
	if kind == "" {
		if eff.RequiresMFA {
			kind = ports.ActionKindCredentialChange
		} else if eff.ReadOnlyHint {
			kind = ports.ActionKindRead
		} else {
			kind = ports.ActionKindChange
		}
	}
	reqMeta := map[string]string{
		"routine_id": meta.RoutineID,
		"fire_id":    meta.FireID,
		"step_key":   cs.Spec.StepKey,
		"origin":     "routine",
	}
	for k, v := range eff.Metadata {
		reqMeta[k] = v
	}
	return ports.PolicyRequest{
		AccountID:      meta.AccountID,
		BotID:          meta.BotID,
		ConversationID: meta.ConversationID,
		RunID:          meta.RunID,
		Origin:         "routine",
		Mode:           mode,
		Tainted:        meta.Tainted,
		Call:           call,
		Kind:           kind,
		Site:           eff.Site,
		Target:         eff.Target,
		Recipients:     slices.Clone(eff.Recipients),
		AmountUSD:      eff.AmountUSD,
		ReadOnlyHint:   eff.ReadOnlyHint,
		Metadata:       reqMeta,
	}
}

// ParseSideEffects extracts declared tool and MFA side effects from a step's
// ToolOrPrompt specification.
func ParseSideEffects(spec prodcap.DAGStepSpec) []PlannedSideEffect {
	if len(spec.ToolOrPrompt) == 0 || isCompilerStep(spec) {
		return nil
	}

	if rawList, ok := spec.ToolOrPrompt["side_effects"]; ok && rawList != nil {
		if items, ok := rawList.([]any); ok && len(items) > 0 {
			effects := make([]PlannedSideEffect, 0, len(items))
			for idx, rawItem := range items {
				m, ok := rawItem.(map[string]any)
				if !ok {
					continue
				}
				if eff, ok := parseSingleSideEffect(spec, m, idx); ok {
					effects = append(effects, eff)
				}
			}
			if len(effects) > 0 {
				return effects
			}
		}
	}

	if eff, ok := parseSingleSideEffect(spec, spec.ToolOrPrompt, 0); ok {
		return []PlannedSideEffect{eff}
	}
	return nil
}

func parseSingleSideEffect(spec prodcap.DAGStepSpec, m map[string]any, idx int) (PlannedSideEffect, bool) {
	toolName := strings.TrimSpace(firstMapString(m, "tool", "tool_name", "action"))
	requiresMFA := mapBool(m, "requires_mfa")
	requiresApproval := mapBool(m, "requires_approval")
	explicitKind := ports.ActionKind(strings.ToLower(strings.TrimSpace(firstMapString(m, "action_kind", "kind"))))

	// Ignore non-action descriptive kinds such as "prompt" or "fetch".
	if explicitKind != "" && !isValidActionKind(explicitKind) {
		explicitKind = ""
	}

	if toolName == "" && !requiresMFA && !requiresApproval && explicitKind == "" {
		return PlannedSideEffect{}, false
	}

	if toolName == "" && requiresMFA {
		toolName = "mfa_verify"
	}

	var argsRaw json.RawMessage
	if rawArgs, ok := m["arguments"]; ok && rawArgs != nil {
		argsRaw = marshalRawArgs(rawArgs)
	} else if rawArgs, ok := m["args"]; ok && rawArgs != nil {
		argsRaw = marshalRawArgs(rawArgs)
	}

	call := ports.ToolCall{
		ID:        fmt.Sprintf("%s#%d", spec.StepKey, idx),
		Name:      toolName,
		Arguments: argsRaw,
	}

	site := firstMapString(m, "site", "domain", "mfa_domain")
	if site == "" {
		if u := firstMapString(m, "url", "endpoint"); u != "" {
			if parsed, err := url.Parse(u); err == nil && parsed.Hostname() != "" {
				site = strings.ToLower(parsed.Hostname())
			}
		}
	}
	target := firstMapString(m, "target", "channel", "recipient", "to", "path", "repo", "resource", "url", "site", "domain", "mfa_domain")
	recipients := extractStringListFromMap(m, "recipients", "to", "recipient")
	amountUSD := extractFloatFromMap(m, "amount_usd", "amount")
	readOnly := mapBool(m, "read_only_hint") || mapBool(m, "read_only")

	kind := explicitKind
	if kind == "" && call.Name != "" {
		var ann *ports.ToolAnnotations
		if readOnly {
			ann = &ports.ToolAnnotations{ReadOnlyHint: true}
		}
		kind = kinds.Classify(kinds.FromToolCall(call, ann), nil)
	}
	if kind == "" {
		if requiresMFA {
			kind = ports.ActionKindCredentialChange
		} else if readOnly {
			kind = ports.ActionKindRead
		} else {
			kind = ports.ActionKindChange
		}
	}
	if kind == ports.ActionKindRead && !requiresMFA && !requiresApproval {
		readOnly = true
	}

	meta := map[string]string{}
	if rawMeta, ok := m["metadata"].(map[string]any); ok {
		for k, v := range rawMeta {
			if s, ok := v.(string); ok {
				meta[k] = s
			}
		}
	} else if rawMeta, ok := m["metadata"].(map[string]string); ok {
		maps.Copy(meta, rawMeta)
	}

	return PlannedSideEffect{
		StepKey:          spec.StepKey,
		StepID:           spec.ID,
		StepTitle:        spec.Title,
		EffectIndex:      idx,
		Call:             call,
		Kind:             kind,
		Site:             site,
		Target:           target,
		Recipients:       recipients,
		AmountUSD:        amountUSD,
		ReadOnlyHint:     readOnly,
		RequiresApproval: requiresApproval,
		RequiresMFA:      requiresMFA,
		MFADomain:        firstMapString(m, "mfa_domain", "domain", "site"),
		MFAStrategy:      firstMapString(m, "mfa_strategy"),
		MFAChallengeID:   firstMapString(m, "mfa_challenge_id"),
		Summary:          firstMapString(m, "summary", "description"),
		Metadata:         meta,
	}, true
}

func isValidActionKind(k ports.ActionKind) bool {
	switch k {
	case ports.ActionKindRead,
		ports.ActionKindChange,
		ports.ActionKindSend,
		ports.ActionKindPublish,
		ports.ActionKindDelete,
		ports.ActionKindShare,
		ports.ActionKindPay,
		ports.ActionKindCredentialChange,
		ports.ActionKindAccountSetting,
		ports.ActionKindExec:
		return true
	default:
		return false
	}
}

func marshalRawArgs(v any) json.RawMessage {
	switch typed := v.(type) {
	case json.RawMessage:
		return slices.Clone(typed)
	case []byte:
		return slices.Clone(typed)
	case string:
		if json.Valid([]byte(typed)) {
			return json.RawMessage(typed)
		}
		b, _ := json.Marshal(typed)
		return b
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return nil
		}
		return b
	}
}

func formatItemApprovalSummary(cs *CompiledStep, eff PlannedSideEffect, dec ports.PolicyDecision, knownSecrets []string) string {
	if s := strings.TrimSpace(eff.Summary); s != "" {
		return truncateRunes(scrubSecretText(s, knownSecrets), maxBatchSummaryFieldRunes)
	}
	label := firstNonEmptyStr(cs.Spec.Title, cs.Spec.StepKey)
	if eff.RequiresMFA {
		dom := firstNonEmptyStr(eff.MFADomain, eff.Site, "protected site")
		return truncateRunes(scrubSecretText(fmt.Sprintf("%s: MFA verification required for %s", label, dom), knownSecrets), maxBatchSummaryFieldRunes)
	}
	tool := firstNonEmptyStr(eff.Call.Name, string(dec.Kind))
	target := firstNonEmptyStr(eff.Target, eff.Site)
	if target != "" {
		return truncateRunes(scrubSecretText(fmt.Sprintf("%s: %s (%s) on %s", label, tool, dec.Kind, target), knownSecrets), maxBatchSummaryFieldRunes)
	}
	return truncateRunes(scrubSecretText(fmt.Sprintf("%s: %s (%s)", label, tool, dec.Kind), knownSecrets), maxBatchSummaryFieldRunes)
}

func formatBatchedCardSummary(card BatchedApprovalCard, knownSecrets []string) string {
	n := len(card.Items)
	header := fmt.Sprintf("Routine %s requires approval for %d action(s):", card.RoutineID, n)
	parts := make([]string, 0, n)
	for i, item := range card.Items {
		parts = append(parts, fmt.Sprintf("%d) %s", i+1, item.Summary))
	}
	return scrubSecretText(header+" "+strings.Join(parts, "; "), knownSecrets)
}

func strictestActionKind(items []BatchedApprovalItem) ports.ActionKind {
	rank := func(k ports.ActionKind) int {
		switch k {
		case ports.ActionKindPay:
			return 10
		case ports.ActionKindCredentialChange:
			return 9
		case ports.ActionKindAccountSetting:
			return 8
		case ports.ActionKindDelete:
			return 7
		case ports.ActionKindPublish:
			return 6
		case ports.ActionKindSend:
			return 5
		case ports.ActionKindShare:
			return 4
		case ports.ActionKindExec:
			return 3
		case ports.ActionKindChange:
			return 2
		case ports.ActionKindRead:
			return 1
		default:
			return 0
		}
	}
	best := ports.ActionKindChange
	bestRank := 0
	for _, it := range items {
		k := it.Decision.Kind
		if k == "" {
			k = it.Effect.Kind
		}
		if r := rank(k); r > bestRank {
			best = k
			bestRank = r
		}
	}
	return best
}

func isUntrustedBatchAnswer(ans BatchAnswer) bool {
	if ans.Untrusted {
		return true
	}
	src := strings.ToLower(strings.TrimSpace(ans.Source))
	switch src {
	case "", "user", "human", "person":
	default:
		return true
	}
	return isUntrustedActor(ans.Batch.AnsweredBy)
}

func isUntrustedActor(actor string) bool {
	norm := strings.ToLower(strings.TrimSpace(actor))
	for _, prefix := range []string{"bot:", "routine:", "webhook:", "mcp:", "page:", "email:", "file:", "untrusted:"} {
		if strings.HasPrefix(norm, prefix) {
			return true
		}
	}
	return norm == "bot" || norm == "routine" || norm == "webhook" || norm == "untrusted"
}

func actorForApproval(botID, answeredBy string) string {
	if s := strings.TrimSpace(answeredBy); s != "" {
		if strings.Contains(s, ":") {
			return s
		}
		return "user:" + s
	}
	if botID != "" {
		return "bot:" + botID
	}
	return "routine"
}

func truncateULID(s string) string {
	s = strings.TrimSpace(s)
	if len(s) <= 26 {
		return s
	}
	return s[:26]
}
