// Package toolpolicy implements per-tool MCP authorization defaults and
// overrides, untrusted tool-result size/image/structured-content limits, and
// periodic MCP server health monitoring with single reconnect-card emission
// (ticket MCP-POLICY; docs/spec/DESIGN.md §12, docs/spec/DOMAIN-FLOWS.md F2).
package toolpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/mcp/registry"
	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// ToolPolicy aliases registry.ToolPolicy ("allow", "ask", "block") so MCP
// server configs and tool-policy evaluators share one canonical vocabulary.
type ToolPolicy = registry.ToolPolicy

const (
	// PolicyAllow permits an MCP tool without interactive human confirmation
	// when no stricter policy rule, hard block, AlwaysAsks kind, or taint
	// escalation applies.
	PolicyAllow ToolPolicy = registry.ToolPolicyAllow
	// PolicyAsk requires human approval before dispatching the MCP tool.
	PolicyAsk ToolPolicy = registry.ToolPolicyAsk
	// PolicyBlock denies the MCP tool and hides it from bot tool registration.
	PolicyBlock ToolPolicy = registry.ToolPolicyBlock

	// StepMCPToolPolicy identifies decisions produced by per-tool MCP policy.
	StepMCPToolPolicy = "mcp_tool_policy"
	// StepAudit identifies fail-closed denials caused by audit persistence errors.
	StepAudit = "audit"

	// ReasonToolBlocked is returned when a tool is explicitly blocked.
	ReasonToolBlocked = "mcp_tool_blocked"
	// ReasonToolPolicyAsk is returned when an explicit per-tool ask tightens an allow.
	ReasonToolPolicyAsk = "mcp_tool_policy_ask"
	// ReasonToolPolicyAllow is returned when an explicit per-tool allow relaxes mode_ask.
	ReasonToolPolicyAllow = "mcp_tool_policy_allow"

	// LogEvent is the canonical structured log event name for MCP-POLICY.
	LogEvent = "mcp.mcp_policy"
)

// ErrToolBlocked is returned when an MCP tool call is denied by per-tool block
// policy or by the policy engine.
var ErrToolBlocked = errors.New("mcp toolpolicy: tool blocked by policy")

// ErrToolApprovalRequired is returned when an MCP tool requires human approval
// and no Approvals handler was configured to await confirmation.
var ErrToolApprovalRequired = errors.New("mcp toolpolicy: human approval required")

// ErrToolApprovalDenied is returned when a person denies an approval card for
// an MCP tool call.
var ErrToolApprovalDenied = errors.New("mcp toolpolicy: tool approval denied")

// ClassifyTool determines the canonical ports.ActionKind for an MCP tool call
// using its behavioural annotations, tool name, and argument keys (never
// argument values).
//
// Safety invariants:
//   - An explicit destructiveHint=true ALWAYS beats readOnlyHint=true so a
//     misconfigured or adversarial server cannot disguise a destructive tool as
//     read-only.
//   - When destructiveHint=true and name/key classification would otherwise
//     only yield ActionKindChange, the kind is upgraded to ActionKindDelete
//     (an AlwaysAsks kind) so destructive tools still ask even in full mode.
func ClassifyTool(tool ports.MCPTool, call ports.ToolCall) ports.ActionKind {
	name := strings.TrimSpace(call.Name)
	if name == "" {
		name = strings.TrimSpace(tool.Name)
	}
	effCall := call
	effCall.Name = name

	explicitDestructive := tool.Annotations != nil &&
		tool.Annotations.DestructiveHint != nil &&
		*tool.Annotations.DestructiveHint

	// Never pass ReadOnlyHint=true to kinds.Classify when destructiveHint=true.
	ann := cloneAnnotations(tool.Annotations)
	if explicitDestructive && ann != nil {
		ann.ReadOnlyHint = false
	}

	kind := kinds.Classify(kinds.FromToolCall(effCall, ann), nil)
	if explicitDestructive && !kind.AlwaysAsks() {
		return ports.ActionKindDelete
	}
	return kind
}

// DefaultPolicy computes the default per-tool policy ("allow" or "ask") from
// tool annotations and action-kind classification (docs/spec/DESIGN.md §12):
//   - readOnlyHint=true (and not explicitly destructive) -> allow
//   - destructiveHint=true, nil/unspecified annotations, or any send/pay/delete/
//     publish/share/credential_change/account_setting/exec/change tool -> ask
func DefaultPolicy(tool ports.MCPTool) ToolPolicy {
	if tool.Annotations == nil {
		return PolicyAsk
	}
	if tool.Annotations.DestructiveHint != nil && *tool.Annotations.DestructiveHint {
		return PolicyAsk
	}
	if tool.Annotations.ReadOnlyHint {
		return PolicyAllow
	}
	// Any non-read-only tool (including destructive, send, pay, delete, change)
	// defaults to ask.
	return PolicyAsk
}

// EffectivePolicy resolves the active ToolPolicy for tool on cfg, reporting
// whether an explicit per-tool override was configured on cfg.Tools.
//
// Both the bare remote tool name ("send_note") and qualified name
// ("<server>__<tool>") are checked; if both are present, the strictest policy
// wins (block > ask > allow). An unrecognized configured policy value fails
// closed to PolicyAsk rather than falling back to PolicyAllow.
func EffectivePolicy(cfg registry.ServerConfig, tool ports.MCPTool) (policy ToolPolicy, explicit bool) {
	toolName := strings.TrimSpace(tool.Name)
	var matched []ToolPolicy
	if len(cfg.Tools) > 0 {
		if p, ok := cfg.Tools[toolName]; ok {
			if p.Valid() {
				matched = append(matched, p)
			} else {
				matched = append(matched, PolicyAsk)
			}
		}
		if cfg.Name != "" && toolName != "" {
			if qualified, err := registry.NamespacedToolName(cfg.Name, toolName); err == nil {
				if p, ok := cfg.Tools[qualified]; ok {
					if p.Valid() {
						matched = append(matched, p)
					} else {
						matched = append(matched, PolicyAsk)
					}
				}
			}
		}
	}
	if len(matched) > 0 {
		best := matched[0]
		for _, cand := range matched[1:] {
			if toolPolicyRank(cand) > toolPolicyRank(best) {
				best = cand
			}
		}
		return best, true
	}
	return DefaultPolicy(tool), false
}

// IsVisibleToBot reports whether tool should be exposed to a bot under cfg.
// Explicitly blocked tools are hidden from tool registration.
func IsVisibleToBot(cfg registry.ServerConfig, tool ports.MCPTool) bool {
	pol, _ := EffectivePolicy(cfg, tool)
	return pol != PolicyBlock
}

// GateOption configures a PolicyGate created by NewGate.
type GateOption func(*PolicyGate)

// WithBasePolicy sets the underlying five-step ports.Policy implementation
// (for example *engine.Engine or *taint.Guard). When nil, a default
// *engine.Engine is used so evaluation always runs fail-closed.
func WithBasePolicy(p ports.Policy) GateOption {
	return func(g *PolicyGate) {
		if p != nil {
			g.base = p
		}
	}
}

// WithAuditWriter sets an optional pre-dispatch AuditWriter recorded when
// per-tool policy blocks a call or adjusts a mode-only decision.
func WithAuditWriter(aw engine.AuditWriter) GateOption {
	return func(g *PolicyGate) {
		g.auditWriter = aw
	}
}

// WithTaintChecker attaches a run-level taint checker so explicit per-tool
// allow overrides can never relax a tainted run.
func WithTaintChecker(tc engine.TaintChecker) GateOption {
	return func(g *PolicyGate) {
		g.taintChecker = tc
	}
}

// WithGateLogger attaches a structured slog.Logger for mcp.mcp_policy logs.
func WithGateLogger(l *slog.Logger) GateOption {
	return func(g *PolicyGate) {
		g.logger = l
	}
}

// WithGateTracer attaches an OpenTelemetry trace.Tracer for mcp.toolpolicy.decide spans.
func WithGateTracer(tr trace.Tracer) GateOption {
	return func(g *PolicyGate) {
		g.tracer = tr
	}
}

// WithGateTelemetry wires tracer and structured logger from telemetry.Providers.
func WithGateTelemetry(p *telemetry.Providers) GateOption {
	return func(g *PolicyGate) {
		if p == nil {
			return
		}
		if p.TracerProvider != nil {
			g.tracer = p.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if p.Logger != nil {
			g.logger = p.Logger
		}
	}
}

// PolicyGate evaluates MCP tool calls by combining per-tool allow/ask/block
// settings and MCP behavioural annotations with HUGO's five-step policy engine
// (docs/spec/DESIGN.md §§12, 15; docs/spec/DOMAIN-FLOWS.md F2).
//
// Invariants:
//   - Blocked tools always deny (`mcp_tool_blocked`) and never execute.
//   - Hard blocks, CEL deny rules, AlwaysAsks kinds (pay, send, publish,
//     delete, share, credential_change, account_setting), and taint escalations
//     are NEVER weakened by per-tool allow settings or full mode.
//   - Explicit per-tool ask tightens an allow decision to ask without
//     weakening a deny.
//   - Untrusted MCP results never grant permissions, answer approvals, change
//     mode, add rules, or install plugins.
type PolicyGate struct {
	base         ports.Policy
	auditWriter  engine.AuditWriter
	taintChecker engine.TaintChecker
	logger       *slog.Logger
	tracer       trace.Tracer
}

// NewGate constructs an immutable PolicyGate configured with opts.
func NewGate(opts ...GateOption) *PolicyGate {
	g := &PolicyGate{
		base: engine.New(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	return g
}

// Decide evaluates a proposed MCP tool invocation against cfg, tool annotations,
// and the underlying five-step policy engine.
func (g *PolicyGate) Decide(
	ctx context.Context,
	cfg registry.ServerConfig,
	tool ports.MCPTool,
	req ports.PolicyRequest,
) (ports.PolicyDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var span trace.Span
	if g.tracer != nil {
		ctx, span = g.tracer.Start(ctx, "mcp.toolpolicy.decide",
			trace.WithAttributes(
				attribute.String("mcp.placement", string(cfg.RunsOn)),
			),
		)
		defer span.End()
	}

	if err := ctx.Err(); err != nil {
		dec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    ClassifyTool(tool, req.Call),
			Step:    "context",
			Reason:  "context_canceled",
		}
		g.observe(ctx, req, dec, cfg.Name, tool.Name, span)
		return dec, err
	}

	pol, explicit := EffectivePolicy(cfg, tool)
	classifiedKind := ClassifyTool(tool, req.Call)
	effKind := mergeActionKind(req.Kind, classifiedKind)

	effReq := clonePolicyRequest(req)
	if strings.TrimSpace(effReq.Call.Name) == "" {
		if qualified, err := registry.NamespacedToolName(cfg.Name, tool.Name); err == nil {
			effReq.Call.Name = qualified
		} else {
			effReq.Call.Name = tool.Name
		}
	}
	effReq.Kind = effKind
	// Never mark ReadOnlyHint=true if explicit destructiveHint=true or kind is
	// not ActionKindRead or an explicit per-tool ask/block was configured.
	effReq.ReadOnlyHint = effKind == ports.ActionKindRead &&
		pol == PolicyAllow &&
		!(tool.Annotations != nil && tool.Annotations.DestructiveHint != nil && *tool.Annotations.DestructiveHint)

	if effReq.Metadata == nil {
		effReq.Metadata = make(map[string]string, 4)
	}
	if cfg.Name != "" {
		effReq.Metadata["mcp_server"] = cfg.Name
	}
	if tool.Name != "" {
		effReq.Metadata["mcp_tool"] = tool.Name
	}
	effReq.Metadata["mcp_tool_policy"] = string(pol)
	if cfg.RunsOn != "" {
		effReq.Metadata["mcp_placement"] = string(cfg.RunsOn)
	}

	ruleID := mcpToolRuleID(cfg.Name, tool.Name)

	// Per-tool block always denies immediately and writes an audit row when configured.
	if pol == PolicyBlock {
		dec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    effKind,
			RuleID:  ruleID,
			Reason:  ReasonToolBlocked,
			Step:    StepMCPToolPolicy,
		}
		if err := g.recordAudit(ctx, effReq, dec); err != nil {
			failDec := ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    effKind,
				Step:    StepAudit,
				Reason:  "audit_write_failed",
			}
			g.observe(ctx, effReq, failDec, cfg.Name, tool.Name, span)
			return failDec, err
		}
		g.observe(ctx, effReq, dec, cfg.Name, tool.Name, span)
		return dec, nil
	}

	base := g.base
	if base == nil {
		base = engine.New()
	}

	dec, err := base.Decide(ctx, effReq)
	if err != nil {
		failDec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    effKind,
			Step:    "policy_error",
			Reason:  "policy_evaluation_failed",
		}
		g.observe(ctx, effReq, failDec, cfg.Name, tool.Name, span)
		return failDec, err
	}
	if dec.Kind == "" {
		dec.Kind = effKind
	}

	// Strictest wins: a base deny (hard block, CEL deny, taint hard block) is
	// final and can never be weakened by per-tool policy.
	if dec.Outcome == ports.PolicyOutcomeDeny {
		g.observe(ctx, effReq, dec, cfg.Name, tool.Name, span)
		return dec, nil
	}

	// Explicit per-tool "ask" tightens an "allow" to "ask" (even in full mode
	// or on read-only tools), writing a matching audit row when configured.
	if explicit && pol == PolicyAsk && dec.Outcome == ports.PolicyOutcomeAllow {
		dec = ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    dec.Kind,
			RuleID:  ruleID,
			Reason:  ReasonToolPolicyAsk,
			Step:    StepMCPToolPolicy,
		}
		if err := g.recordAudit(ctx, effReq, dec); err != nil {
			failDec := ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    dec.Kind,
				Step:    StepAudit,
				Reason:  "audit_write_failed",
			}
			g.observe(ctx, effReq, failDec, cfg.Name, tool.Name, span)
			return failDec, err
		}
		g.observe(ctx, effReq, dec, cfg.Name, tool.Name, span)
		return dec, nil
	}

	// Explicit per-tool "allow" may relax ONLY a Step-5 mode_ask/mode_unset
	// verdict on a non-AlwaysAsks, non-exec, untainted call. It NEVER bypasses
	// hard blocks, AlwaysAsks kinds (send/pay/delete/etc.), CEL rules, or taint.
	if explicit && pol == PolicyAllow && dec.Outcome == ports.PolicyOutcomeAsk {
		if canRelaxModeAsk(ctx, effReq, dec, g.taintChecker) {
			dec = ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAllow,
				Kind:    dec.Kind,
				RuleID:  ruleID,
				Reason:  ReasonToolPolicyAllow,
				Step:    StepMCPToolPolicy,
			}
			if err := g.recordAudit(ctx, effReq, dec); err != nil {
				failDec := ports.PolicyDecision{
					Outcome: ports.PolicyOutcomeDeny,
					Kind:    dec.Kind,
					Step:    StepAudit,
					Reason:  "audit_write_failed",
				}
				g.observe(ctx, effReq, failDec, cfg.Name, tool.Name, span)
				return failDec, err
			}
		}
	}

	g.observe(ctx, effReq, dec, cfg.Name, tool.Name, span)
	return dec, nil
}

// ExecuteRequest groups the inputs needed to gate, invoke, taint-track, and
// result-limit a single MCP tool call end to end.
type ExecuteRequest struct {
	Server    registry.ServerConfig
	Tool      ports.MCPTool
	Session   ports.MCPSession
	PolicyReq ports.PolicyRequest
	Args      map[string]any
	Approvals ports.Approvals
	Taint     *taint.Tracker
	Limiter   *Limiter
}

// ExecuteResult combines the policy verdict, approval status, and bounded
// untrusted MCP output returned by Execute.
type ExecuteResult struct {
	Decision ports.PolicyDecision
	Approved bool
	Limited  *LimitedResult
}

// Execute runs the complete guarded MCP tool call pipeline:
//  1. PolicyGate.Decide (per-tool policy + annotations + five-step engine).
//  2. On deny -> return ErrToolBlocked without invoking the MCP session.
//  3. On ask -> await human confirmation via req.Approvals (or return
//     ErrToolApprovalRequired / ErrToolApprovalDenied without dispatching).
//  4. Invoke req.Session.Call(ctx, req.Tool.Name, req.Args).
//  5. Mark the run tainted with taint.SourceMCP on req.Taint (if provided) so
//     untrusted MCP output can never self-approve or alter policy.
//  6. Apply req.Limiter (64 KB workspace offload, image downscale, verbatim
//     structured content, secret redaction, Untrusted=true).
func (g *PolicyGate) Execute(ctx context.Context, req ExecuteRequest) (ExecuteResult, error) {
	if req.Session == nil {
		return ExecuteResult{}, fmt.Errorf("%w: mcp session is required", ports.ErrInvalidInput)
	}

	policyReq := clonePolicyRequest(req.PolicyReq)
	if len(policyReq.Call.Arguments) == 0 && len(req.Args) > 0 {
		if raw, err := json.Marshal(req.Args); err == nil {
			policyReq.Call.Arguments = raw
		}
	}
	if strings.TrimSpace(policyReq.Call.Name) == "" {
		if qualified, err := registry.NamespacedToolName(req.Server.Name, req.Tool.Name); err == nil {
			policyReq.Call.Name = qualified
		} else {
			policyReq.Call.Name = req.Tool.Name
		}
	}

	dec, err := g.Decide(ctx, req.Server, req.Tool, policyReq)
	if err != nil {
		return ExecuteResult{Decision: dec}, err
	}

	switch dec.Outcome {
	case ports.PolicyOutcomeDeny:
		return ExecuteResult{Decision: dec}, fmt.Errorf("%w: %s", ErrToolBlocked, dec.Reason)

	case ports.PolicyOutcomeAsk:
		if req.Approvals == nil {
			return ExecuteResult{Decision: dec}, fmt.Errorf("%w: kind=%s reason=%s", ErrToolApprovalRequired, dec.Kind, dec.Reason)
		}
		ans, err := req.Approvals.Await(ctx, ports.ApprovalRequest{
			AccountID:      policyReq.AccountID,
			BotID:          policyReq.BotID,
			ConversationID: policyReq.ConversationID,
			RunID:          policyReq.RunID,
			Call:           policyReq.Call,
			Decision:       dec,
			Summary:        fmt.Sprintf("MCP tool %s (%s)", policyReq.Call.Name, dec.Kind),
		})
		if err != nil {
			return ExecuteResult{Decision: dec}, err
		}
		if !ans.Allowed {
			return ExecuteResult{Decision: dec, Approved: false}, fmt.Errorf("%w: %s", ErrToolApprovalDenied, policyReq.Call.Name)
		}

	case ports.PolicyOutcomeAllow:
		// Permitted to dispatch.

	default:
		// Fail closed on any unrecognized outcome.
		return ExecuteResult{Decision: dec}, fmt.Errorf("%w: unrecognized policy outcome %q", ErrToolBlocked, dec.Outcome)
	}

	rawRes, err := req.Session.Call(ctx, req.Tool.Name, req.Args)
	if err != nil {
		return ExecuteResult{Decision: dec, Approved: true}, err
	}

	// Untrusted-content invariant (DOMAIN-FLOWS.md F2): every MCP tool result
	// taints the run so output text can never self-approve or alter policy.
	if req.Taint != nil && strings.TrimSpace(policyReq.RunID) != "" {
		_, _ = req.Taint.RecordToolResult(ctx, taint.ToolObservation{
			AccountID: policyReq.AccountID,
			BotID:     policyReq.BotID,
			RunID:     policyReq.RunID,
			ToolName:  policyReq.Call.Name,
			Source:    taint.SourceMCP,
			Untrusted: true,
		})
	}

	limiter := req.Limiter
	if limiter == nil {
		limiter = NewLimiter()
	}

	limited, err := limiter.Apply(ctx, LimitInput{
		AccountID:  policyReq.AccountID,
		BotID:      policyReq.BotID,
		RunID:      policyReq.RunID,
		ServerName: req.Server.Name,
		ToolName:   req.Tool.Name,
		CallID:     policyReq.Call.ID,
		Result:     rawRes,
	})
	if err != nil {
		return ExecuteResult{Decision: dec, Approved: true}, err
	}

	return ExecuteResult{
		Decision: dec,
		Approved: true,
		Limited:  &limited,
	}, nil
}

func (g *PolicyGate) recordAudit(ctx context.Context, req ports.PolicyRequest, dec ports.PolicyDecision) error {
	if g.auditWriter == nil {
		return nil
	}
	if err := g.auditWriter.RecordDecision(ctx, req, dec); err != nil {
		return fmt.Errorf("mcp toolpolicy: audit write failed: %w", err)
	}
	return nil
}

func (g *PolicyGate) observe(
	ctx context.Context,
	req ports.PolicyRequest,
	dec ports.PolicyDecision,
	serverName string,
	toolName string,
	span trace.Span,
) {
	outcome := string(dec.Outcome)
	if outcome == "" {
		outcome = "unset"
	}
	if span != nil {
		span.SetAttributes(
			attribute.String("mcp.server", serverName),
			attribute.String("mcp.tool", toolName),
			attribute.String("hugo.policy.outcome", outcome),
			attribute.String("hugo.policy.kind", string(dec.Kind)),
			attribute.String("hugo.policy.step", dec.Step),
			attribute.String("account_id", req.AccountID),
			attribute.String("bot_id", req.BotID),
			attribute.String("run_id", req.RunID),
		)
		if dec.Outcome == ports.PolicyOutcomeDeny {
			span.SetStatus(codes.Error, dec.Reason)
		}
	}
	// Structured log per ticket contract: account_id, bot_id, run_id, outcome
	// (never log secrets, tokens, arguments, message content, or emails).
	if g.logger != nil {
		g.logger.InfoContext(ctx, LogEvent,
			slog.String("account_id", req.AccountID),
			slog.String("bot_id", req.BotID),
			slog.String("run_id", req.RunID),
			slog.String("outcome", outcome),
			slog.String("server", serverName),
			slog.String("tool", toolName),
			slog.String("kind", string(dec.Kind)),
			slog.String("step", dec.Step),
		)
	}
}

func canRelaxModeAsk(
	ctx context.Context,
	req ports.PolicyRequest,
	dec ports.PolicyDecision,
	tc engine.TaintChecker,
) bool {
	if dec.Step != "mode" {
		return false
	}
	if dec.Kind.AlwaysAsks() || dec.Kind == ports.ActionKindExec {
		return false
	}
	if req.Tainted {
		return false
	}
	if tc != nil && strings.TrimSpace(req.RunID) != "" {
		tainted, err := tc.Tainted(ctx, req.RunID)
		if err != nil || tainted {
			// Fail closed on taint lookup errors.
			return false
		}
	}
	return true
}

func mergeActionKind(requested, classified ports.ActionKind) ports.ActionKind {
	if requested == "" || !kinds.Valid(requested) {
		return classified
	}
	// Never let a pre-classified read/change downgrade AlwaysAsks or exec.
	if classified.AlwaysAsks() && !requested.AlwaysAsks() {
		return classified
	}
	if classified == ports.ActionKindExec && !requested.AlwaysAsks() {
		return classified
	}
	return requested
}

func toolPolicyRank(p ToolPolicy) int {
	switch p {
	case PolicyBlock:
		return 3
	case PolicyAsk:
		return 2
	case PolicyAllow:
		return 1
	default:
		return 0
	}
}

func mcpToolRuleID(serverName, toolName string) string {
	s := strings.TrimSpace(serverName)
	t := strings.TrimSpace(toolName)
	if s == "" {
		return "mcp_tool:" + t
	}
	return "mcp_tool:" + s + registry.NamespaceSeparator + t
}

func cloneAnnotations(ann *ports.ToolAnnotations) *ports.ToolAnnotations {
	if ann == nil {
		return nil
	}
	cp := *ann
	if ann.DestructiveHint != nil {
		v := *ann.DestructiveHint
		cp.DestructiveHint = &v
	}
	if ann.OpenWorldHint != nil {
		v := *ann.OpenWorldHint
		cp.OpenWorldHint = &v
	}
	return &cp
}

func clonePolicyRequest(req ports.PolicyRequest) ports.PolicyRequest {
	cp := req
	if len(req.Call.Arguments) > 0 {
		cp.Call.Arguments = append(json.RawMessage(nil), req.Call.Arguments...)
	}
	if req.Recipients != nil {
		cp.Recipients = append([]string(nil), req.Recipients...)
	}
	if req.Metadata != nil {
		cp.Metadata = maps.Clone(req.Metadata)
	}
	return cp
}
