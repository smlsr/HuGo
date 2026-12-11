package ports

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

var (
	// ErrApprovalNotFound is returned by Approvals.Answer when no open approval matches the given ID.
	ErrApprovalNotFound = errors.New("ports: approval not found")
	// ErrApprovalAlreadyAnswered is returned by Approvals.Answer or Approvals.Await when an approval card was already answered.
	ErrApprovalAlreadyAnswered = errors.New("ports: approval already answered")
	// ErrApprovalDuplicateID is returned by Approvals.Await when an open approval with the same ID is already pending.
	ErrApprovalDuplicateID = errors.New("ports: approval id already pending")
)

// ActionKind classifies the side effect of a proposed tool call for policy evaluation.
type ActionKind string

const (
	// ActionKindRead marks a read-only observation with no side effect.
	ActionKindRead ActionKind = "read"
	// ActionKindChange marks a local or reversible state modification.
	ActionKindChange ActionKind = "change"
	// ActionKindSend marks outbound communication (email, chat, webhook).
	ActionKindSend ActionKind = "send"
	// ActionKindPublish marks public or external publication.
	ActionKindPublish ActionKind = "publish"
	// ActionKindDelete marks destructive removal of data or resources.
	ActionKindDelete ActionKind = "delete"
	// ActionKindShare marks granting access or sharing resources externally.
	ActionKindShare ActionKind = "share"
	// ActionKindPay marks a financial transaction or payment action.
	ActionKindPay ActionKind = "pay"
	// ActionKindCredentialChange marks changing passwords, tokens, keys, or auth credentials.
	ActionKindCredentialChange ActionKind = "credential_change"
	// ActionKindAccountSetting marks modifying account-wide or security settings.
	ActionKindAccountSetting ActionKind = "account_setting"
	// ActionKindExec marks arbitrary command execution such as a shell call.
	ActionKindExec ActionKind = "exec"
)

// AlwaysAsks reports whether k belongs to the high-impact action kinds that always require
// explicit human confirmation unless granted on that kind's own approval card (DOMAIN-FLOWS.md F2).
func (k ActionKind) AlwaysAsks() bool {
	switch k {
	case ActionKindPay,
		ActionKindSend,
		ActionKindPublish,
		ActionKindDelete,
		ActionKindShare,
		ActionKindCredentialChange,
		ActionKindAccountSetting:
		return true
	default:
		return false
	}
}

// PolicyMode controls the default approval posture of a bot when no block or rule matches.
type PolicyMode string

const (
	// PolicyModeAsk asks the person before performing any side-effecting change.
	PolicyModeAsk PolicyMode = "ask"
	// PolicyModeAuto uses an approval model to judge whether an action fits the user's request.
	PolicyModeAuto PolicyMode = "auto"
	// PolicyModeFull allows ordinary changes while still enforcing hard blocks, always-ask kinds, and limits.
	PolicyModeFull PolicyMode = "full"
)

// PolicyOutcome is the verdict returned by Policy.Decide.
type PolicyOutcome string

const (
	// PolicyOutcomeUnset represents an uninitialized outcome.
	PolicyOutcomeUnset PolicyOutcome = ""
	// PolicyOutcomeAllow permits the tool call to be dispatched immediately after audit logging.
	PolicyOutcomeAllow PolicyOutcome = "allow"
	// PolicyOutcomeAsk requires posting an approval card and awaiting human confirmation via Approvals.Await.
	PolicyOutcomeAsk PolicyOutcome = "ask"
	// PolicyOutcomeDeny blocks the tool call from running and returns the denial reason to the model.
	PolicyOutcomeDeny PolicyOutcome = "deny"
)

// PolicyRequest describes a proposed tool side effect submitted to Policy.Decide.
type PolicyRequest struct {
	// AccountID scopes organization rules to the tenant owning the bot.
	AccountID string `json:"account_id,omitempty"`
	// BotID identifies the bot attempting the action.
	BotID string `json:"bot_id,omitempty"`
	// ConversationID identifies the conversation for conversation-scoped grants.
	ConversationID string `json:"conversation_id,omitempty"`
	// RunID identifies the active run for audit correlation.
	RunID string `json:"run_id,omitempty"`
	// Origin records the sticky run origin (person, routine, webhook, bot, api).
	Origin string `json:"origin,omitempty"`
	// Mode is the bot's configured approval mode (ask, auto, full).
	Mode PolicyMode `json:"mode,omitempty"`
	// Tainted is true once the run has ingested untrusted text (web pages, emails, files, MCP results, other bots).
	Tainted bool `json:"tainted,omitempty"`
	// Call is the proposed tool invocation emitted by the model.
	Call ToolCall `json:"call"`
	// Kind optionally supplies a pre-classified ActionKind.
	Kind ActionKind `json:"kind,omitempty"`
	// Site optionally supplies the active domain/host for browser actions.
	Site string `json:"site,omitempty"`
	// Target optionally describes the destination (file path, URL, channel, or resource).
	Target string `json:"target,omitempty"`
	// Recipients optionally lists outbound recipients for send/share actions.
	Recipients []string `json:"recipients,omitempty"`
	// AmountUSD optionally carries the monetary amount for payment actions.
	AmountUSD float64 `json:"amount_usd,omitempty"`
	// ReadOnlyHint reflects MCP or built-in tool annotations marking the call read-only.
	ReadOnlyHint bool `json:"read_only_hint,omitempty"`
	// Metadata holds additional non-secret attributes used by policy rules.
	Metadata map[string]string `json:"metadata,omitempty"`
}

// PolicyDecision is the result of Policy.Decide that must be audited before any tool dispatch.
type PolicyDecision struct {
	// Outcome is the enforcement action (allow, ask, or deny).
	Outcome PolicyOutcome `json:"outcome"`
	// Kind is the classified ActionKind for the call.
	Kind ActionKind `json:"kind,omitempty"`
	// RuleID identifies the rule that produced the decision, when applicable.
	RuleID string `json:"rule_id,omitempty"`
	// Reason provides a human-readable explanation recorded in the audit log or returned on denial.
	Reason string `json:"reason,omitempty"`
	// Step names which stage of the five-step policy order decided (hard_block, kind, rule, taint, mode).
	Step string `json:"step,omitempty"`
	// GrantedOnKindCard reports whether an allow rule was explicitly granted on this action kind's card.
	GrantedOnKindCard bool `json:"granted_on_kind_card,omitempty"`
}

// Policy gates every tool side effect before dispatch (DOMAIN-FLOWS.md F2).
type Policy interface {
	// Decide evaluates req and returns whether the tool call is allowed, denied, or requires approval.
	Decide(ctx context.Context, req PolicyRequest) (PolicyDecision, error)
}

// ApprovalAnswerKind enumerates the four responses a person can give on an approval card.
type ApprovalAnswerKind string

const (
	// ApprovalAllowOnce permits only this single proposed tool call.
	ApprovalAllowOnce ApprovalAnswerKind = "allow_once"
	// ApprovalAllowConversation permits matching actions for the remainder of the conversation.
	ApprovalAllowConversation ApprovalAnswerKind = "allow_conversation"
	// ApprovalAllowAlways persists an allow rule for matching actions on this bot.
	ApprovalAllowAlways ApprovalAnswerKind = "allow_always"
	// ApprovalDeny refuses the proposed tool call.
	ApprovalDeny ApprovalAnswerKind = "deny"
)

// Allowed reports whether k permits the proposed tool call to proceed.
func (k ApprovalAnswerKind) Allowed() bool {
	switch k {
	case ApprovalAllowOnce, ApprovalAllowConversation, ApprovalAllowAlways:
		return true
	default:
		return false
	}
}

// ApprovalRequest describes an approval card created when Policy.Decide returns PolicyOutcomeAsk.
type ApprovalRequest struct {
	// ID uniquely identifies the approval card; if empty, an implementation may generate one.
	ID string `json:"id,omitempty"`
	// AccountID identifies the tenant that owns the approval.
	AccountID string `json:"account_id,omitempty"`
	// BotID identifies the bot requesting approval.
	BotID string `json:"bot_id,omitempty"`
	// ConversationID identifies the conversation where the card appears.
	ConversationID string `json:"conversation_id,omitempty"`
	// RunID identifies the parked run waiting for this card.
	RunID string `json:"run_id,omitempty"`
	// Call is the proposed tool call awaiting confirmation.
	Call ToolCall `json:"call"`
	// Decision is the PolicyDecision that triggered the approval card.
	Decision PolicyDecision `json:"decision"`
	// Summary is a plain-language description of what the action will do.
	Summary string `json:"summary,omitempty"`
	// Metadata carries optional non-secret display fields for the card.
	Metadata map[string]string `json:"metadata,omitempty"`
}

// ApprovalAnswer carries a person's response to an open approval card.
type ApprovalAnswer struct {
	// ApprovalID identifies the approval card being answered.
	ApprovalID string `json:"approval_id"`
	// Kind is one of allow_once, allow_conversation, allow_always, or deny.
	Kind ApprovalAnswerKind `json:"kind"`
	// Allowed reports whether the run may proceed with dispatching the tool call.
	Allowed bool `json:"allowed"`
	// AnsweredBy identifies the human actor who answered the card.
	AnsweredBy string `json:"answered_by,omitempty"`
	// Note is an optional short message provided by the approver.
	Note string `json:"note,omitempty"`
	// AnsweredAt records when the answer was recorded.
	AnsweredAt time.Time `json:"answered_at,omitempty"`
}

// Approvals coordinates human confirmation cards for runs parked on PolicyOutcomeAsk.
type Approvals interface {
	// Await posts an approval card for req and blocks until a human answers or ctx is cancelled.
	Await(ctx context.Context, req ApprovalRequest) (ApprovalAnswer, error)
	// Answer records answer for the open approval identified by approvalID.
	Answer(ctx context.Context, approvalID string, answer ApprovalAnswer) error
}

// AllowAllPolicy is a stateless Policy fake that allows every tool call unless ctx is cancelled.
type AllowAllPolicy struct{}

// Decide always returns PolicyOutcomeAllow unless ctx is already done.
func (AllowAllPolicy) Decide(ctx context.Context, req PolicyRequest) (PolicyDecision, error) {
	if err := ctx.Err(); err != nil {
		return PolicyDecision{}, err
	}
	return PolicyDecision{
		Outcome: PolicyOutcomeAllow,
		Kind:    req.Kind,
		Reason:  "allow_all",
		Step:    "fake",
	}, nil
}

// AllowAllApprovals is a stateless Approvals fake that immediately allows every Await call.
type AllowAllApprovals struct{}

// Await immediately returns an ApprovalAllowOnce answer unless ctx is already done.
func (AllowAllApprovals) Await(ctx context.Context, req ApprovalRequest) (ApprovalAnswer, error) {
	if err := ctx.Err(); err != nil {
		return ApprovalAnswer{}, err
	}
	return ApprovalAnswer{
		ApprovalID: req.ID,
		Kind:       ApprovalAllowOnce,
		Allowed:    true,
		AnsweredAt: time.Now().UTC(),
	}, nil
}

// Answer is a no-op on AllowAllApprovals that returns nil unless ctx is already done.
func (AllowAllApprovals) Answer(ctx context.Context, _ string, _ ApprovalAnswer) error {
	return ctx.Err()
}

// ScriptedPolicyStep pairs a scripted PolicyDecision with an optional injected error.
type ScriptedPolicyStep struct {
	Decision PolicyDecision
	Err      error
}

// ScriptedPolicy is a concurrency-safe Policy fake for deterministic unit and run-loop tests.
//
// Resolution order on Decide:
//  1. Next entry in the scripted step queue (if non-empty).
//  2. Per-tool override registered with SetToolDecision (keyed by req.Call.Name).
//  3. Default decision (defaults to fail-closed PolicyOutcomeAsk when unset).
type ScriptedPolicy struct {
	mu       sync.Mutex
	steps    []ScriptedPolicyStep
	byTool   map[string]PolicyDecision
	fallback PolicyDecision
	requests []PolicyRequest
}

// NewScriptedPolicy creates a ScriptedPolicy preloaded with ordered PolicyDecisions.
func NewScriptedPolicy(decisions ...PolicyDecision) *ScriptedPolicy {
	steps := make([]ScriptedPolicyStep, len(decisions))
	for i, d := range decisions {
		steps[i] = ScriptedPolicyStep{Decision: d}
	}
	return &ScriptedPolicy{
		steps:  steps,
		byTool: make(map[string]PolicyDecision),
		fallback: PolicyDecision{
			Outcome: PolicyOutcomeAsk,
			Reason:  "default_ask",
			Step:    "fake",
		},
	}
}

// Enqueue appends one or more scripted policy steps to the queue.
func (p *ScriptedPolicy) Enqueue(steps ...ScriptedPolicyStep) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.steps = append(p.steps, steps...)
}

// SetToolDecision configures a fallback decision returned whenever req.Call.Name matches toolName
// and the step queue is empty.
func (p *ScriptedPolicy) SetToolDecision(toolName string, decision PolicyDecision) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byTool == nil {
		p.byTool = make(map[string]PolicyDecision)
	}
	p.byTool[toolName] = decision
}

// SetDefault configures the decision returned when both the queue and per-tool map have no entry.
func (p *ScriptedPolicy) SetDefault(decision PolicyDecision) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fallback = decision
}

// Decide records req and returns the next scripted, per-tool, or default PolicyDecision.
func (p *ScriptedPolicy) Decide(ctx context.Context, req PolicyRequest) (PolicyDecision, error) {
	if err := ctx.Err(); err != nil {
		return PolicyDecision{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	p.requests = append(p.requests, clonePolicyRequest(req))
	if len(p.steps) > 0 {
		step := p.steps[0]
		p.steps = p.steps[1:]
		if step.Err != nil {
			return PolicyDecision{}, step.Err
		}
		return step.Decision, nil
	}
	if d, ok := p.byTool[req.Call.Name]; ok {
		return d, nil
	}
	if p.fallback.Outcome != PolicyOutcomeUnset {
		return p.fallback, nil
	}
	return PolicyDecision{
		Outcome: PolicyOutcomeAsk,
		Reason:  "default_ask",
		Step:    "fake",
	}, nil
}

// Requests returns a deep-copied snapshot of all PolicyRequests passed to Decide.
func (p *ScriptedPolicy) Requests() []PolicyRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]PolicyRequest, len(p.requests))
	for i, r := range p.requests {
		out[i] = clonePolicyRequest(r)
	}
	return out
}

// ScriptedApprovalStep pairs a pre-scripted ApprovalAnswer with an optional injected error.
type ScriptedApprovalStep struct {
	Answer ApprovalAnswer
	Err    error
}

type pendingApproval struct {
	req      ApprovalRequest
	ch       chan ApprovalAnswer
	answered bool
}

// ScriptedApprovals is a concurrency-safe Approvals fake supporting both pre-scripted answers
// and interactive Await/Answer parking across goroutines.
type ScriptedApprovals struct {
	mu       sync.Mutex
	steps    []ScriptedApprovalStep
	pending  map[string]*pendingApproval
	nextID   int
	requests []ApprovalRequest
	answers  []ApprovalAnswer
}

// NewScriptedApprovals creates a ScriptedApprovals preloaded with ordered ApprovalAnswers.
// When the queue is non-empty, Await returns the next scripted answer immediately.
// When the queue is empty, Await parks until Answer is called for the request's ID or ctx is cancelled.
func NewScriptedApprovals(answers ...ApprovalAnswer) *ScriptedApprovals {
	steps := make([]ScriptedApprovalStep, len(answers))
	for i, a := range answers {
		steps[i] = ScriptedApprovalStep{Answer: a}
	}
	return &ScriptedApprovals{
		steps:   steps,
		pending: make(map[string]*pendingApproval),
	}
}

// Enqueue appends one or more scripted approval steps to the queue.
func (a *ScriptedApprovals) Enqueue(steps ...ScriptedApprovalStep) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.steps = append(a.steps, steps...)
}

// Await records req and either returns the next scripted step immediately or blocks until
// Answer is called for the approval ID or ctx is cancelled.
// Returns ErrApprovalAlreadyAnswered if req.ID was already answered, or ErrApprovalDuplicateID
// if another Await is already parked on req.ID.
func (a *ScriptedApprovals) Await(ctx context.Context, req ApprovalRequest) (ApprovalAnswer, error) {
	if err := ctx.Err(); err != nil {
		return ApprovalAnswer{}, err
	}

	a.mu.Lock()
	if a.pending == nil {
		a.pending = make(map[string]*pendingApproval)
	}
	if req.ID == "" {
		for {
			a.nextID++
			candidate := fmt.Sprintf("appr_fake_%d", a.nextID)
			if _, exists := a.pending[candidate]; !exists {
				req.ID = candidate
				break
			}
		}
	} else if existing, exists := a.pending[req.ID]; exists {
		answered := existing.answered
		a.mu.Unlock()
		if answered {
			return ApprovalAnswer{}, fmt.Errorf("%w: %s", ErrApprovalAlreadyAnswered, req.ID)
		}
		return ApprovalAnswer{}, fmt.Errorf("%w: %s", ErrApprovalDuplicateID, req.ID)
	}

	reqCopy := cloneApprovalRequest(req)
	a.requests = append(a.requests, reqCopy)

	if len(a.steps) > 0 {
		step := a.steps[0]
		a.steps = a.steps[1:]
		if step.Err != nil {
			a.mu.Unlock()
			return ApprovalAnswer{}, step.Err
		}
		ans := normalizeApprovalAnswer(reqCopy.ID, step.Answer)
		a.pending[reqCopy.ID] = &pendingApproval{
			req:      reqCopy,
			answered: true,
		}
		a.answers = append(a.answers, ans)
		a.mu.Unlock()
		return ans, nil
	}

	entry := &pendingApproval{
		req: reqCopy,
		ch:  make(chan ApprovalAnswer, 1),
	}
	a.pending[reqCopy.ID] = entry
	a.mu.Unlock()

	select {
	case ans := <-entry.ch:
		return ans, nil
	case <-ctx.Done():
		a.mu.Lock()
		if cur, ok := a.pending[reqCopy.ID]; ok && cur == entry && !entry.answered {
			delete(a.pending, reqCopy.ID)
		}
		a.mu.Unlock()
		return ApprovalAnswer{}, ctx.Err()
	}
}

// Answer resolves an open approval parked in Await with answer.
// Returns ErrApprovalNotFound if approvalID is unknown, or ErrApprovalAlreadyAnswered if already answered.
func (a *ScriptedApprovals) Answer(ctx context.Context, approvalID string, answer ApprovalAnswer) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	entry, ok := a.pending[approvalID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrApprovalNotFound, approvalID)
	}
	if entry.answered {
		return fmt.Errorf("%w: %s", ErrApprovalAlreadyAnswered, approvalID)
	}
	ans := normalizeApprovalAnswer(approvalID, answer)
	entry.answered = true
	a.answers = append(a.answers, ans)
	entry.ch <- ans
	return nil
}

// PendingIDs returns the IDs of all currently unanswered approval requests parked in Await.
func (a *ScriptedApprovals) PendingIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var ids []string
	for id, entry := range a.pending {
		if !entry.answered {
			ids = append(ids, id)
		}
	}
	return ids
}

// Requests returns a deep-copied snapshot of all ApprovalRequests seen by Await.
func (a *ScriptedApprovals) Requests() []ApprovalRequest {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]ApprovalRequest, len(a.requests))
	for i, r := range a.requests {
		out[i] = cloneApprovalRequest(r)
	}
	return out
}

// Answers returns a snapshot copy of all ApprovalAnswers recorded.
func (a *ScriptedApprovals) Answers() []ApprovalAnswer {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]ApprovalAnswer, len(a.answers))
	copy(out, a.answers)
	return out
}

func cloneToolCall(tc ToolCall) ToolCall {
	if len(tc.Arguments) > 0 {
		tc.Arguments = append(json.RawMessage(nil), tc.Arguments...)
	}
	return tc
}

func clonePolicyRequest(req PolicyRequest) PolicyRequest {
	req.Call = cloneToolCall(req.Call)
	if req.Recipients != nil {
		req.Recipients = slices.Clone(req.Recipients)
	}
	if req.Metadata != nil {
		req.Metadata = maps.Clone(req.Metadata)
	}
	return req
}

func cloneApprovalRequest(req ApprovalRequest) ApprovalRequest {
	req.Call = cloneToolCall(req.Call)
	if req.Metadata != nil {
		req.Metadata = maps.Clone(req.Metadata)
	}
	return req
}

func normalizeApprovalAnswer(approvalID string, ans ApprovalAnswer) ApprovalAnswer {
	if ans.ApprovalID == "" {
		ans.ApprovalID = approvalID
	}
	if ans.Kind != "" {
		ans.Allowed = ans.Kind.Allowed()
	}
	if ans.AnsweredAt.IsZero() {
		ans.AnsweredAt = time.Now().UTC()
	}
	return ans
}
