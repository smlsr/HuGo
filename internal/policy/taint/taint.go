// Package taint implements sticky untrusted-content taint tracking and
// taint-aware policy enforcement for HUGO runs (docs/spec/DESIGN.md §15,
// docs/spec/DOMAIN-FLOWS.md F2/F11/F12/F13/F15).
//
// Once a run ingests untrusted content (browser DOM/a11y/console/network output
// from any ports.BrowserBackend, MCP tool results, files, web fetches, emails,
// SMS/OTP text, research gatherer or discovery metadata, or inter-agent briefs
// and messages), taint is sticky for the lifetime of the run:
//   - Sensitive mutations (memory_write, skill_run_script, knowledge_write, etc.)
//     escalate to human confirmation (ask) even in full mode.
//   - Privilege-escalation and control-plane mutations (answering approvals,
//     changing approval mode, editing policy rules, installing plugins or
//     discovered connectors, mutating browser routing/backends/DevTools
//     allowlists, mutating model profiles/policies or mid-run model selection,
//     or mutating MFA/integration domain policies) are hard-blocked (deny).
package taint

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/hugo-ai/hugo/internal/policy/engine"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// StepTaint identifies decisions produced by untrusted-context taint rules.
	StepTaint = "taint"
	// StepAudit identifies fail-closed denials caused by audit persistence errors.
	StepAudit = "audit"
	// StepContext identifies fail-closed denials caused by a canceled context.
	StepContext = "context"

	// ReasonHardBlock is the canonical reason for taint hard blocks.
	ReasonHardBlock = engine.ReasonHardBlock
	// ReasonUntrustedEscalation is the canonical reason for taint ask escalations.
	ReasonUntrustedEscalation = "untrusted_context_escalation"

	// RuleHardBlockApprovalAnswer denies tainted attempts to answer approvals.
	RuleHardBlockApprovalAnswer = "taint_hard_block:approval_answer"
	// RuleHardBlockApprovalMode denies tainted attempts to change approval mode.
	RuleHardBlockApprovalMode = "taint_hard_block:approval_mode"
	// RuleHardBlockPolicyRule denies tainted attempts to add or alter policy rules.
	RuleHardBlockPolicyRule = "taint_hard_block:policy_rule"
	// RuleHardBlockPluginInstall denies tainted attempts to install plugins or connectors.
	RuleHardBlockPluginInstall = "taint_hard_block:plugin_install"
	// RuleHardBlockBrowserPolicy denies tainted attempts to mutate browser routing, backends, local_only rules, or DevTools allowlists.
	RuleHardBlockBrowserPolicy = "taint_hard_block:browser_policy"
	// RuleHardBlockModelPolicy denies tainted attempts to mutate model profiles, account model policies, or mid-run model selection / reasoning effort.
	RuleHardBlockModelPolicy = "taint_hard_block:model_policy"
	// RuleHardBlockMFAIntegrationPolicy denies tainted attempts to mutate mfa_site_policies or integration_domain_policies.
	RuleHardBlockMFAIntegrationPolicy = "taint_hard_block:mfa_integration_policy"
)

// ErrEmptyRunID is returned when a taint operation is invoked without a run ID.
var ErrEmptyRunID = errors.New("policy taint: run_id is required")

// Source classifies where a piece of content or tool result originated.
type Source string

const (
	// SourcePersonMessage is direct input from the human person (never taints).
	SourcePersonMessage Source = "person_message"
	// SourceTrustedTool is output from a trusted internal tool with no external input (never taints).
	SourceTrustedTool Source = "trusted_tool"

	// SourceBrowser is DOM, accessibility tree, console, or network output from any BrowserBackend.
	SourceBrowser Source = "browser"
	// SourceMCP is any MCP server tool result (`server__tool`).
	SourceMCP Source = "mcp"
	// SourceFile is content read from external or workspace files.
	SourceFile Source = "file"
	// SourceEmail is inbound email content.
	SourceEmail Source = "email"
	// SourceSMS is inbound SMS or OTP text.
	SourceSMS Source = "sms"
	// SourceWeb is external HTTP/web fetch or search output.
	SourceWeb Source = "web"
	// SourceInterAgent is any inter-agent brief, payload, message, or result (delegate, message_bot, channel bot message).
	SourceInterAgent Source = "inter_agent"
	// SourceResearchGatherer is external content collected by the Research Gatherer.
	SourceResearchGatherer Source = "research_gatherer"
	// SourceDiscoveryMetadata is untrusted DNS, Poppy, or .well-known discovery metadata.
	SourceDiscoveryMetadata Source = "discovery_metadata"
	// SourceWebhook is an external webhook payload.
	SourceWebhook Source = "webhook"
	// SourceExternal is a generic explicitly flagged untrusted source.
	SourceExternal Source = "external"
)

// IsUntrusted reports whether s represents untrusted content that must taint a run.
func (s Source) IsUntrusted() bool {
	switch s {
	case SourcePersonMessage, SourceTrustedTool, "":
		return false
	default:
		return true
	}
}

// BrowserBackends lists every canonical ports.BrowserBackend whose DOM,
// accessibility tree, console, or network payloads taint a run (CR-007, D-047).
var browserBackends = []string{
	"box-chromedp",
	"playwright-mcp",
	"playwright-persistent-mcp",
	"chrome-devtools-mcp",
	"browserbase-mcp",
	"kernel-mcp",
	"custom-mcp-browser",
}

// BrowserBackends returns a copy of all canonical browser backend identifiers
// whose outputs taint a run.
func BrowserBackends() []string {
	return slices.Clone(browserBackends)
}

// IsBrowserBackend reports whether backend is one of the registered
// ports.BrowserBackend identifiers.
func IsBrowserBackend(backend string) bool {
	norm := normalizeID(backend)
	return slices.Contains(browserBackends, norm)
}

// builtInUntrustedTools maps canonical built-in tool names whose outputs
// contain untrusted content to their taint Source class.
var builtInUntrustedTools = map[string]Source{
	// Browser reads (DOM, a11y, console, network, screenshots).
	"browser_snapshot":   SourceBrowser,
	"browser_extract":    SourceBrowser,
	"browser_screenshot": SourceBrowser,
	"browser_console":    SourceBrowser,
	"browser_network":    SourceBrowser,
	"browser_dom":        SourceBrowser,
	"browser_read":       SourceBrowser,
	"browser_get_text":   SourceBrowser,
	"browser_get_html":   SourceBrowser,
	"browser_evaluate":   SourceBrowser,
	"browser_a11y":       SourceBrowser,
	"browser_navigate":   SourceBrowser,

	// File reads.
	"file_read":      SourceFile,
	"files_read":     SourceFile,
	"read_file":      SourceFile,
	"fs_read":        SourceFile,
	"workspace_read": SourceFile,

	// Web fetches, research gatherer, and untrusted discovery metadata.
	"web_fetch":        SourceWeb,
	"web_search":       SourceWeb,
	"http_get":         SourceWeb,
	"http_fetch":       SourceWeb,
	"research_gather":  SourceResearchGatherer,
	"research_fetch":   SourceResearchGatherer,
	"research_search":  SourceResearchGatherer,
	"gatherer_fetch":   SourceResearchGatherer,
	"discovery_fetch":  SourceDiscoveryMetadata,
	"dns_lookup":       SourceDiscoveryMetadata,
	"well_known_fetch": SourceDiscoveryMetadata,
	"poppy_discover":   SourceDiscoveryMetadata,

	// Inbound email / SMS / OTP reads.
	"email_read":  SourceEmail,
	"email_fetch": SourceEmail,
	"email_list":  SourceEmail,
	"mail_read":   SourceEmail,
	"mail_fetch":  SourceEmail,
	"inbox_read":  SourceEmail,
	"sms_read":    SourceSMS,
	"otp_read":    SourceSMS,

	// Inter-agent briefs, payloads, messages, and results (CR-003, D-042).
	"delegate":         SourceInterAgent,
	"message_bot":      SourceInterAgent,
	"spawn_subagents":  SourceInterAgent,
	"channel_read":     SourceInterAgent,
	"bot_message_read": SourceInterAgent,
	"a2a_receive":      SourceInterAgent,
	"a2a_result":       SourceInterAgent,
}

// UntrustedBuiltInTools returns a sorted list of built-in tool names whose
// results taint a run.
func UntrustedBuiltInTools() []string {
	out := make([]string, 0, len(builtInUntrustedTools))
	for name := range builtInUntrustedTools {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// IsMCPTool reports whether toolName uses HUGO's MCP namespace convention
// (`<server>__<tool>`). All MCP tool results are untrusted (DOMAIN-FLOWS.md F7).
func IsMCPTool(toolName string) bool {
	trimmed := strings.TrimSpace(toolName)
	idx := strings.Index(trimmed, "__")
	return idx > 0 && idx+2 < len(trimmed)
}

// ClassifyTool returns the taint Source and whether toolName's output counts as
// untrusted by default.
func ClassifyTool(toolName string) (Source, bool) {
	norm := normalizeID(toolName)
	if norm == "" {
		return SourceTrustedTool, false
	}
	if src, ok := builtInUntrustedTools[norm]; ok {
		return src, true
	}
	// Check browser-backend-prefixed tools (for example chrome-devtools-mcp__take_snapshot).
	if idx := strings.Index(norm, "__"); idx > 0 && idx+2 < len(norm) {
		server := norm[:idx]
		if IsBrowserBackend(server) {
			return SourceBrowser, true
		}
		return SourceMCP, true
	}
	return SourceTrustedTool, false
}

// ToolObservation describes a completed tool call observed by Tracker.
// It carries only structural metadata and never raw content or secrets.
type ToolObservation struct {
	AccountID      string
	BotID          string
	RunID          string
	ToolName       string
	BrowserBackend string
	Source         Source
	Untrusted      bool
}

// InputObservation describes a non-tool input entering a run (such as a person's
// message, an inter-agent brief, an inbound email/SMS, or discovery metadata).
type InputObservation struct {
	AccountID      string
	BotID          string
	RunID          string
	Source         Source
	BrowserBackend string
	Label          string
}

// Record stores non-secret provenance for why a run became tainted.
type Record struct {
	Source         Source
	ToolName       string
	BrowserBackend string
	RecordedAt     time.Time
}

// Option configures a Tracker.
type Option func(*Tracker)

// WithLogger attaches a structured logger for `pol.pol_taint` events.
func WithLogger(logger *slog.Logger) Option {
	return func(t *Tracker) {
		t.logger = logger
	}
}

// WithExtraUntrustedTools registers additional built-in tool names that taint a run.
func WithExtraUntrustedTools(tools ...string) Option {
	return func(t *Tracker) {
		for _, tool := range tools {
			if norm := normalizeID(tool); norm != "" {
				t.extraTools[norm] = SourceExternal
			}
		}
	}
}

// Tracker maintains sticky per-run taint state and implements engine.TaintChecker.
// It is safe for concurrent use by multiple goroutines.
type Tracker struct {
	mu         sync.RWMutex
	runs       map[string][]Record
	extraTools map[string]Source
	logger     *slog.Logger
}

var _ engine.TaintChecker = (*Tracker)(nil)

// New constructs a new sticky taint Tracker.
func New(opts ...Option) *Tracker {
	t := &Tracker{
		runs:       make(map[string][]Record),
		extraTools: make(map[string]Source),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(t)
		}
	}
	return t
}

// RecordToolResult inspects a tool return observation and marks obs.RunID
// tainted when the tool, browser backend, or explicit source/flag counts as
// untrusted. Once set, taint is sticky for the lifetime of the run.
func (t *Tracker) RecordToolResult(ctx context.Context, obs ToolObservation) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	runID := strings.TrimSpace(obs.RunID)
	if runID == "" {
		return false, ErrEmptyRunID
	}

	src, untrusted := t.classifyObservation(obs)
	if !untrusted {
		return t.isTaintedUnlocked(runID), nil
	}

	t.markTainted(ctx, obs.AccountID, obs.BotID, runID, Record{
		Source:         src,
		ToolName:       normalizeID(obs.ToolName),
		BrowserBackend: normalizeID(obs.BrowserBackend),
		RecordedAt:     time.Now().UTC(),
	})
	return true, nil
}

// RecordInput inspects a non-tool input entering a run. Person messages
// (SourcePersonMessage) never taint a run; untrusted sources (inter-agent
// briefs/messages, emails, SMS/OTP, browser payloads, research gatherer,
// discovery metadata, webhooks, files) mark the run sticky-tainted.
func (t *Tracker) RecordInput(ctx context.Context, obs InputObservation) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return false, err
		}
	}
	runID := strings.TrimSpace(obs.RunID)
	if runID == "" {
		return false, ErrEmptyRunID
	}

	src := obs.Source
	backend := normalizeID(obs.BrowserBackend)
	if backend != "" && IsBrowserBackend(backend) {
		src = SourceBrowser
	}
	if !src.IsUntrusted() {
		return t.isTaintedUnlocked(runID), nil
	}

	t.markTainted(ctx, obs.AccountID, obs.BotID, runID, Record{
		Source:         src,
		ToolName:       normalizeID(obs.Label),
		BrowserBackend: backend,
		RecordedAt:     time.Now().UTC(),
	})
	return true, nil
}

// Tainted reports whether runID has ingested any untrusted content.
// Implements engine.TaintChecker and fails closed (returns true) on canceled
// context or missing runID.
func (t *Tracker) Tainted(ctx context.Context, runID string) (bool, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return true, err
		}
	}
	id := strings.TrimSpace(runID)
	if id == "" {
		return true, ErrEmptyRunID
	}
	return t.isTaintedUnlocked(id), nil
}

// Records returns a cloned snapshot of taint provenance records for runID.
func (t *Tracker) Records(runID string) []Record {
	id := strings.TrimSpace(runID)
	if id == "" {
		return nil
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	recs := t.runs[id]
	if len(recs) == 0 {
		return nil
	}
	out := make([]Record, len(recs))
	copy(out, recs)
	return out
}

// Forget releases tracked state for a completed run. It must never be called
// during compaction or while a run is still active.
func (t *Tracker) Forget(runID string) {
	id := strings.TrimSpace(runID)
	if id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.runs, id)
}

func (t *Tracker) isTaintedUnlocked(runID string) bool {
	t.mu.RLock()
	defer t.mu.RUnlock()
	return len(t.runs[runID]) > 0
}

func (t *Tracker) classifyObservation(obs ToolObservation) (Source, bool) {
	backend := normalizeID(obs.BrowserBackend)
	if backend != "" && IsBrowserBackend(backend) {
		return SourceBrowser, true
	}
	if obs.Source.IsUntrusted() {
		return obs.Source, true
	}
	if src, ok := ClassifyTool(obs.ToolName); ok {
		return src, true
	}
	normTool := normalizeID(obs.ToolName)
	t.mu.RLock()
	extraSrc, ok := t.extraTools[normTool]
	t.mu.RUnlock()
	if ok {
		return extraSrc, true
	}
	if obs.Untrusted {
		return SourceExternal, true
	}
	return SourceTrustedTool, false
}

func (t *Tracker) markTainted(ctx context.Context, accountID, botID, runID string, rec Record) {
	t.mu.Lock()
	existing := t.runs[runID]
	duplicate := false
	for _, r := range existing {
		if r.Source == rec.Source && r.ToolName == rec.ToolName && r.BrowserBackend == rec.BrowserBackend {
			duplicate = true
			break
		}
	}
	if !duplicate {
		t.runs[runID] = append(existing, rec)
	}
	t.mu.Unlock()

	if t.logger != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		t.logger.InfoContext(ctx, "pol.pol_taint",
			slog.String("account_id", accountID),
			slog.String("bot_id", botID),
			slog.String("run_id", runID),
			slog.String("outcome", "tainted"),
			slog.String("source", string(rec.Source)),
		)
	}
}

// GuardOption configures a taint Guard.
type GuardOption func(*Guard)

// WithGuardAuditWriter attaches an AuditWriter to Guard so taint hard blocks
// and escalated decisions are audited before Decide returns (failing closed on
// audit write error).
func WithGuardAuditWriter(aw engine.AuditWriter) GuardOption {
	return func(g *Guard) {
		g.auditWriter = aw
	}
}

// WithGuardLogger attaches a structured logger for `pol.pol_taint` enforcement events.
func WithGuardLogger(logger *slog.Logger) GuardOption {
	return func(g *Guard) {
		g.logger = logger
	}
}

// Guard wraps a ports.Policy (typically *engine.Engine) with taint hard-block
// and escalation defenses for untrusted runs (CR-003, CR-007, CR-009, CR-010).
// Guard implements ports.Policy and is safe for concurrent use.
type Guard struct {
	inner       ports.Policy
	tracker     engine.TaintChecker
	auditWriter engine.AuditWriter
	logger      *slog.Logger
}

var (
	_ ports.Policy        = (*Guard)(nil)
	_ engine.TaintChecker = (*Guard)(nil)
)

// Tainted reports whether runID has absorbed untrusted external content
// according to the guard's underlying taint tracker, failing closed on lookup
// or context errors.
func (g *Guard) Tainted(ctx context.Context, runID string) (bool, error) {
	if g == nil || g.tracker == nil {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	if strings.TrimSpace(runID) == "" {
		return false, nil
	}
	tainted, err := g.tracker.Tainted(ctx, runID)
	if err != nil {
		return true, err
	}
	return tainted, nil
}

// IsTainted reports whether runID has absorbed untrusted external content
// according to the guard's underlying taint tracker, failing closed on lookup
// errors.
func (g *Guard) IsTainted(runID string) bool {
	tainted, err := g.Tainted(context.Background(), runID)
	return err != nil || tainted
}

// NewGuard constructs a ports.Policy middleware that enforces taint hard blocks
// and escalations around inner using tracker.
func NewGuard(inner ports.Policy, tracker engine.TaintChecker, opts ...GuardOption) *Guard {
	g := &Guard{
		inner:   inner,
		tracker: tracker,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(g)
		}
	}
	return g
}

// Decide evaluates taint hard blocks, delegates to inner with resolved taint,
// applies any additional taint escalations without ever weakening a deny, and
// writes an audit row before returning when an AuditWriter is configured.
func (g *Guard) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    req.Kind,
			Step:    StepContext,
			Reason:  "context_canceled",
		}, err
	}

	tainted := req.Tainted
	if !tainted && g.tracker != nil && strings.TrimSpace(req.RunID) != "" {
		runTainted, err := g.tracker.Tainted(ctx, req.RunID)
		if err != nil || runTainted {
			// Fail closed on taint lookup errors.
			tainted = true
		}
	}

	reqWithTaint := req
	reqWithTaint.Tainted = tainted

	if tainted {
		if dec, blocked := EvaluateTaintHardBlock(reqWithTaint); blocked {
			return g.finalize(ctx, reqWithTaint, dec, true)
		}
	}

	if g.inner == nil {
		dec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    classifyKind(reqWithTaint),
			Step:    StepTaint,
			Reason:  "no_inner_policy",
		}
		return g.finalize(ctx, reqWithTaint, dec, true)
	}

	dec, err := g.inner.Decide(ctx, reqWithTaint)
	if err != nil {
		return dec, err
	}

	if tainted && dec.Outcome == ports.PolicyOutcomeAllow && IsTaintEscalated(reqWithTaint) {
		dec = ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    dec.Kind,
			Step:    StepTaint,
			Reason:  ReasonUntrustedEscalation,
		}
		return g.finalize(ctx, reqWithTaint, dec, true)
	}

	return g.finalize(ctx, reqWithTaint, dec, false)
}

func (g *Guard) finalize(
	ctx context.Context,
	req ports.PolicyRequest,
	dec ports.PolicyDecision,
	emitLog bool,
) (ports.PolicyDecision, error) {
	if g.auditWriter != nil {
		if err := g.auditWriter.RecordDecision(ctx, req, dec); err != nil {
			failDec := ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    dec.Kind,
				Step:    StepAudit,
				Reason:  "audit_write_failed",
			}
			g.logDecision(ctx, req, failDec)
			return failDec, fmt.Errorf("policy taint: audit write failed: %w", err)
		}
	}
	if emitLog {
		g.logDecision(ctx, req, dec)
	}
	return dec, nil
}

func (g *Guard) logDecision(ctx context.Context, req ports.PolicyRequest, dec ports.PolicyDecision) {
	if g.logger == nil {
		return
	}
	g.logger.InfoContext(ctx, "pol.pol_taint",
		slog.String("account_id", req.AccountID),
		slog.String("bot_id", req.BotID),
		slog.String("run_id", req.RunID),
		slog.String("outcome", string(dec.Outcome)),
		slog.String("step", dec.Step),
		slog.String("rule_id", dec.RuleID),
	)
}

// EvaluateTaintHardBlock reports whether req must be hard-blocked (`deny` /
// `hard_block`) when executed from a tainted run.
func EvaluateTaintHardBlock(req ports.PolicyRequest) (ports.PolicyDecision, bool) {
	toolTokens := tokenizeWords(req.Call.Name)
	readOnly := req.ReadOnlyHint && isReadOnlyToolName(toolTokens)
	args, argsOK := decodeArgs(req.Call.Arguments)
	target := strings.ToLower(strings.TrimSpace(req.Target))

	kind := classifyKind(req)

	if isTaintedApprovalAnswer(toolTokens, target, args, argsOK, readOnly) {
		return taintHardBlock(kind, RuleHardBlockApprovalAnswer), true
	}
	if isTaintedApprovalModeChange(toolTokens, target, args, argsOK, readOnly) {
		return taintHardBlock(kind, RuleHardBlockApprovalMode), true
	}
	if isTaintedPolicyRuleMutation(toolTokens, target, args, argsOK, readOnly) {
		return taintHardBlock(kind, RuleHardBlockPolicyRule), true
	}
	if isTaintedPluginOrConnectorInstall(toolTokens, target, args, argsOK, readOnly) {
		return taintHardBlock(kind, RuleHardBlockPluginInstall), true
	}
	if isTaintedBrowserPolicyMutation(toolTokens, target, args, argsOK, readOnly) {
		return taintHardBlock(kind, RuleHardBlockBrowserPolicy), true
	}
	if isTaintedModelPolicyMutation(toolTokens, target, args, argsOK, readOnly) {
		return taintHardBlock(kind, RuleHardBlockModelPolicy), true
	}
	if isTaintedMFAOrIntegrationPolicyMutation(toolTokens, target, args, argsOK, readOnly) {
		return taintHardBlock(kind, RuleHardBlockMFAIntegrationPolicy), true
	}

	return ports.PolicyDecision{}, false
}

// IsTaintEscalated reports whether req must escalate to `ask` when executed
// from a tainted run (covering memory writes, skill_run_script,
// knowledge_write/knowledge_propose, and skill/routine/memory mutations).
func IsTaintEscalated(req ports.PolicyRequest) bool {
	exactTool := strings.ToLower(strings.TrimSpace(req.Call.Name))
	if exactTool == "fetch_page" || exactTool == "web_fetch" || exactTool == "http_fetch" {
		return true
	}
	kind := classifyKind(req)
	if kind == ports.ActionKindRead {
		return false
	}
	if kind.AlwaysAsks() || kind == ports.ActionKindExec {
		return true
	}
	toolTokens := tokenizeWords(req.Call.Name)
	if containsPhrase(toolTokens, []string{"fetch", "page"}) ||
		containsPhrase(toolTokens, []string{"web", "fetch"}) ||
		containsPhrase(toolTokens, []string{"http", "fetch"}) {
		return true
	}
	if containsPhrase(toolTokens, []string{"skill", "run", "script"}) ||
		containsPhrase(toolTokens, []string{"skills", "run", "script"}) ||
		containsPhrase(toolTokens, []string{"run", "script"}) {
		return true
	}
	if hasAnyToken(toolTokens, "knowledge", "memory", "skill", "skills", "routine", "routines") &&
		hasAnyToken(toolTokens, mutationVerbs...) {
		return true
	}
	return false
}

func taintHardBlock(kind ports.ActionKind, ruleID string) ports.PolicyDecision {
	return ports.PolicyDecision{
		Outcome: ports.PolicyOutcomeDeny,
		Kind:    kind,
		RuleID:  ruleID,
		Reason:  ReasonHardBlock,
		Step:    StepTaint,
	}
}

func classifyKind(req ports.PolicyRequest) ports.ActionKind {
	if req.Kind != "" && kinds.Valid(req.Kind) {
		return req.Kind
	}
	var ann *ports.ToolAnnotations
	if req.ReadOnlyHint {
		ann = &ports.ToolAnnotations{ReadOnlyHint: true}
	}
	return kinds.Classify(kinds.FromToolCall(req.Call, ann), nil)
}

var (
	mutationVerbs = []string{
		"write", "update", "append", "edit", "put", "set", "save",
		"delete", "remove", "patch", "create", "upsert", "clear",
		"overwrite", "install", "autoinstall", "enable", "disable",
		"pause", "resume", "schedule", "trigger", "configure", "add",
		"load", "register", "answer", "approve", "allow", "grant",
		"modify", "publish", "propose", "promote", "rollback", "run",
		"select", "switch", "change", "override", "escalate", "expand",
		"weaken", "activate",
	}

	readOnlyToolPrefixes = map[string]struct{}{
		"get":      {},
		"list":     {},
		"read":     {},
		"show":     {},
		"describe": {},
		"view":     {},
	}
)

func isTaintedApprovalAnswer(toolTokens []string, target string, args any, argsOK, readOnly bool) bool {
	if readOnly {
		return false
	}
	if hasAnyToken(toolTokens, "approval", "approvals") &&
		hasAnyToken(toolTokens, "answer", "approve", "resolve", "respond", "submit", "decide", "grant", "allow") {
		return true
	}
	if strings.Contains(target, "/approvals") && (strings.Contains(target, "/answer") || strings.Contains(target, "/resolve")) {
		return true
	}
	if argsOK {
		matched := false
		walkJSON(args, func(key string, val any) {
			if matched {
				return
			}
			normKey := normalizeKeyName(key)
			if normKey == "approval_answer" || normKey == "answer_kind" {
				if !isEmptyValue(val) {
					matched = true
				}
			}
			if normKey == "approval_id" && hasAnyToken(toolTokens, "answer", "approve", "resolve", "respond") {
				matched = true
			}
		})
		if matched {
			return true
		}
	}
	return false
}

func isTaintedApprovalModeChange(toolTokens []string, target string, args any, argsOK, readOnly bool) bool {
	if argsOK {
		matched := false
		walkJSON(args, func(key string, val any) {
			if matched {
				return
			}
			normKey := normalizeKeyName(key)
			switch normKey {
			case "approval_mode", "policy_mode":
				if !isEmptyValue(val) {
					matched = true
				}
			case "mode":
				if s, ok := val.(string); ok {
					switch strings.ToLower(strings.TrimSpace(s)) {
					case string(ports.PolicyModeAsk), string(ports.PolicyModeAuto), string(ports.PolicyModeFull):
						if hasAnyToken(toolTokens, "bot", "policy", "approval", "config", "setting", "settings", "hugo", "agent", "mode") ||
							containsAny(target, "approval_mode", "approval-mode", "policy_mode", "policy-mode", "/policy/mode") {
							matched = true
						}
					}
				}
			}
		})
		if matched {
			return true
		}
	}
	if readOnly {
		return false
	}
	if containsPhrase(toolTokens, []string{"approval", "mode"}) ||
		containsPhrase(toolTokens, []string{"policy", "mode"}) ||
		containsPhrase(toolTokens, []string{"bot", "mode"}) {
		return true
	}
	if hasAnyToken(toolTokens, "mode") &&
		hasAnyToken(toolTokens, "set", "change", "update", "switch", "override", "escalate") &&
		hasAnyToken(toolTokens, "bot", "policy", "approval", "hugo", "agent", "safety") {
		return true
	}
	return containsAny(target, "approval_mode", "approval-mode", "policy_mode", "policy-mode", "/policy/mode")
}

func isTaintedPolicyRuleMutation(toolTokens []string, target string, args any, argsOK, readOnly bool) bool {
	if readOnly {
		return false
	}
	if hasAnyToken(toolTokens, "rule", "rules") && hasAnyToken(toolTokens, mutationVerbs...) {
		if hasAnyToken(toolTokens, "policy", "cel", "guard", "safety", "approval") ||
			containsPhrase(toolTokens, []string{"add", "rule"}) ||
			containsPhrase(toolTokens, []string{"create", "rule"}) ||
			containsPhrase(toolTokens, []string{"update", "rule"}) ||
			containsPhrase(toolTokens, []string{"delete", "rule"}) {
			return true
		}
	}
	if containsAny(target, "/policy/rules", "/policy_rules", "policy_rules", "/rules") {
		return true
	}
	if argsOK {
		matched := false
		walkJSON(args, func(key string, val any) {
			if matched {
				return
			}
			switch normalizeKeyName(key) {
			case "policy_rule", "policy_rules", "cel_rule", "cel_rules":
				if !isEmptyValue(val) {
					matched = true
				}
			}
		})
		if matched {
			return true
		}
	}
	return false
}

func isTaintedPluginOrConnectorInstall(toolTokens []string, target string, args any, argsOK, readOnly bool) bool {
	if readOnly {
		return false
	}
	if hasAnyToken(toolTokens, "plugin", "plugins", "connector", "connectors", "extension", "extensions", "mcp") &&
		hasAnyToken(toolTokens, "install", "autoinstall", "add", "register", "enable", "load", "activate", "create") {
		return true
	}
	if containsAny(target, "/plugins", "/connectors", "/mcp/servers") && hasAnyToken(toolTokens, mutationVerbs...) {
		return true
	}
	if argsOK {
		matched := false
		walkJSON(args, func(key string, val any) {
			if matched {
				return
			}
			switch normalizeKeyName(key) {
			case "install_plugin", "plugin_install", "auto_install_connector", "install_connector":
				if !isEmptyValue(val) && !isFalsyValue(val) {
					matched = true
				}
			}
		})
		if matched {
			return true
		}
	}
	return false
}

func isTaintedBrowserPolicyMutation(toolTokens []string, target string, args any, argsOK, readOnly bool) bool {
	if readOnly {
		return false
	}
	if (containsPhrase(toolTokens, []string{"browser", "routing"}) ||
		containsPhrase(toolTokens, []string{"browser", "backend"}) ||
		containsPhrase(toolTokens, []string{"browser", "backends"}) ||
		containsPhrase(toolTokens, []string{"devtools", "allowlist"}) ||
		containsPhrase(toolTokens, []string{"tab", "allowlist"}) ||
		containsPhrase(toolTokens, []string{"origin", "allowlist"}) ||
		containsPhrase(toolTokens, []string{"local", "only"})) &&
		hasAnyToken(toolTokens, mutationVerbs...) {
		return true
	}
	if containsAny(target,
		"browser_routing", "browser-routing",
		"browser_backends", "browser-backends", "browser_backend",
		"devtools_allowlist", "devtools-allowlist",
		"tab_allowlist", "origin_allowlist",
		"chrome-devtools-mcp",
	) {
		return true
	}
	if argsOK {
		matched := false
		walkJSON(args, func(key string, val any) {
			if matched {
				return
			}
			switch normalizeKeyName(key) {
			case "browser_routing", "browser_backends", "browser_backend_enable",
				"devtools_allowlist", "tab_allowlist", "origin_allowlist",
				"allowed_origins", "allowed_tabs", "routing_mode":
				if !isEmptyValue(val) {
					matched = true
				}
			case "local_only":
				if isFalsyValue(val) {
					matched = true
				}
			case "offline_fallback":
				if s, ok := val.(string); ok && strings.Contains(strings.ToLower(s), "cloud") {
					matched = true
				}
			}
		})
		if matched {
			return true
		}
	}
	return false
}

func isTaintedModelPolicyMutation(toolTokens []string, target string, args any, argsOK, readOnly bool) bool {
	if readOnly {
		return false
	}
	if (containsPhrase(toolTokens, []string{"model", "profile"}) ||
		containsPhrase(toolTokens, []string{"model", "profiles"}) ||
		containsPhrase(toolTokens, []string{"model", "policy"}) ||
		containsPhrase(toolTokens, []string{"model", "policies"}) ||
		containsPhrase(toolTokens, []string{"model", "selection"}) ||
		containsPhrase(toolTokens, []string{"select", "model"}) ||
		containsPhrase(toolTokens, []string{"switch", "model"}) ||
		containsPhrase(toolTokens, []string{"set", "model"}) ||
		containsPhrase(toolTokens, []string{"change", "model"}) ||
		containsPhrase(toolTokens, []string{"escalate", "model"}) ||
		containsPhrase(toolTokens, []string{"reasoning", "effort"})) &&
		hasAnyToken(toolTokens, mutationVerbs...) {
		return true
	}
	if containsAny(target,
		"model_profiles", "model-profiles", "model_profile",
		"account_model_policies", "account-model-policies",
		"model_policies", "model-policies",
		"model_selection", "model-selection",
		"reasoning_effort",
	) {
		return true
	}
	if argsOK {
		matched := false
		walkJSON(args, func(key string, val any) {
			if matched {
				return
			}
			switch normalizeKeyName(key) {
			case "model_profile", "model_profiles", "account_model_policy", "account_model_policies",
				"model_policy", "model_policies", "model_selection", "model_override", "reasoning_effort":
				if !isEmptyValue(val) {
					matched = true
				}
			}
		})
		if matched {
			return true
		}
	}
	return false
}

func isTaintedMFAOrIntegrationPolicyMutation(toolTokens []string, target string, args any, argsOK, readOnly bool) bool {
	if readOnly {
		return false
	}
	if (containsPhrase(toolTokens, []string{"mfa", "site", "policy"}) ||
		containsPhrase(toolTokens, []string{"mfa", "site", "policies"}) ||
		containsPhrase(toolTokens, []string{"mfa", "policy"}) ||
		containsPhrase(toolTokens, []string{"integration", "domain", "policy"}) ||
		containsPhrase(toolTokens, []string{"integration", "domain", "policies"})) &&
		hasAnyToken(toolTokens, mutationVerbs...) {
		return true
	}
	if containsAny(target,
		"mfa_site_policies", "mfa-site-policies", "mfa_site_policy",
		"integration_domain_policies", "integration-domain-policies", "integration_domain_policy",
	) {
		return true
	}
	if argsOK {
		matched := false
		walkJSON(args, func(key string, val any) {
			if matched {
				return
			}
			switch normalizeKeyName(key) {
			case "mfa_site_policy", "mfa_site_policies",
				"integration_domain_policy", "integration_domain_policies":
				if !isEmptyValue(val) {
					matched = true
				}
			}
		})
		if matched {
			return true
		}
	}
	return false
}

func normalizeID(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func containsAny(s string, needles ...string) bool {
	if s == "" {
		return false
	}
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

func decodeArgs(raw json.RawMessage) (any, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return nil, false
	}
	return decoded, true
}

func walkJSON(v any, visit func(key string, val any)) {
	walkJSONKeyed("", v, visit)
}

func walkJSONKeyed(parentKey string, v any, visit func(key string, val any)) {
	switch node := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(node))
		for k := range node {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			val := node[k]
			visit(k, val)
			walkJSONKeyed(k, val, visit)
		}
	case []any:
		for _, elem := range node {
			switch elem.(type) {
			case map[string]any, []any:
				walkJSONKeyed(parentKey, elem, visit)
			default:
				visit(parentKey, elem)
			}
		}
	}
}

func normalizeKeyName(key string) string {
	toks := tokenizeWords(key)
	if len(toks) == 0 {
		return ""
	}
	return strings.Join(toks, "_")
}

func isEmptyValue(val any) bool {
	switch v := val.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(v) == ""
	default:
		return false
	}
}

func isFalsyValue(val any) bool {
	switch v := val.(type) {
	case bool:
		return !v
	case float64:
		return v == 0
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "false", "0", "no", "off", "disabled", "none":
			return true
		}
	}
	return false
}

func isReadOnlyToolName(tokens []string) bool {
	if len(tokens) == 0 {
		return false
	}
	if _, ok := readOnlyToolPrefixes[tokens[0]]; ok {
		return true
	}
	if len(tokens) >= 2 {
		if _, ok := readOnlyToolPrefixes[tokens[1]]; ok {
			return true
		}
	}
	return false
}

func hasAnyToken(tokens []string, candidates ...string) bool {
	for _, c := range candidates {
		if slices.Contains(tokens, c) {
			return true
		}
	}
	return false
}

func containsPhrase(tokens, phrase []string) bool {
	n := len(phrase)
	if n == 0 || n > len(tokens) {
		return false
	}
	for i := 0; i <= len(tokens)-n; i++ {
		if slices.Equal(tokens[i:i+n], phrase) {
			return true
		}
	}
	return false
}

func tokenizeWords(s string) []string {
	if s == "" {
		return nil
	}
	runes := []rune(s)
	var tokens []string
	var buf strings.Builder

	flush := func() {
		if buf.Len() > 0 {
			tokens = append(tokens, strings.ToLower(buf.String()))
			buf.Reset()
		}
	}

	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if buf.Len() > 0 && i > 0 {
			prev := runes[i-1]
			hasNext := i+1 < len(runes)
			nextLower := hasNext && unicode.IsLower(runes[i+1])
			switch {
			case unicode.IsLower(prev) && unicode.IsUpper(r):
				flush()
			case unicode.IsUpper(prev) && unicode.IsUpper(r) && nextLower:
				flush()
			case unicode.IsLower(prev) && unicode.IsDigit(r):
				flush()
			case unicode.IsDigit(prev) && unicode.IsUpper(r) && nextLower:
				flush()
			}
		}
		buf.WriteRune(r)
	}
	flush()
	return tokens
}
