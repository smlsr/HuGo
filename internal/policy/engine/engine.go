// Package engine implements HUGO's fail-closed five-step policy decision gate
// (docs/spec/DESIGN.md §15, docs/spec/DOMAIN-FLOWS.md F2).
package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

const (
	stepHardBlock = "hard_block"
	stepKind      = "kind"
	stepRule      = "rule"
	stepTaint     = "taint"
	stepMode      = "mode"
	stepAudit     = "audit"
	stepContext   = "context"
)

// RuleProvider supplies compiled CEL rules applicable to a policy request
// (organization rules, personal rules, and conversation grants). Returning an
// error fails closed to PolicyOutcomeAsk without weakening a stricter deny.
type RuleProvider interface {
	RulesFor(ctx context.Context, req ports.PolicyRequest) (*cel.RuleSet, error)
}

// AutoReviewer evaluates an action under PolicyModeAuto (implemented downstream
// by POL-AUTOREVIEW). Any error or non-allow/non-deny outcome fails closed to
// PolicyOutcomeAsk.
type AutoReviewer interface {
	Review(ctx context.Context, req ports.PolicyRequest, act cel.Action) (ports.PolicyOutcome, string, error)
}

// TaintChecker reports whether a run has ingested untrusted content
// (implemented downstream by POL-TAINT). Returning an error fails closed
// (treating the run as tainted).
type TaintChecker interface {
	Tainted(ctx context.Context, runID string) (bool, error)
}

// AuditWriter persists every policy decision before any tool side effect may
// be dispatched (implemented downstream by POL-AUDIT). Returning an error fails
// closed so callers never dispatch unaudited side effects.
type AuditWriter interface {
	RecordDecision(ctx context.Context, req ports.PolicyRequest, decision ports.PolicyDecision) error
}

// Option configures an Engine instance.
type Option func(*Engine)

// WithRuleSet attaches a static compiled CEL RuleSet (such as default rules or
// preloaded org/user/conversation rules).
func WithRuleSet(rs *cel.RuleSet) Option {
	return func(e *Engine) {
		e.staticRules = rs
	}
}

// WithRuleProvider attaches a dynamic RuleProvider evaluated alongside any
// static RuleSet (strictest matching decision wins).
func WithRuleProvider(rp RuleProvider) Option {
	return func(e *Engine) {
		e.ruleProvider = rp
	}
}

// WithBlockedSites registers domains that are always hard-blocked at Step 1.
func WithBlockedSites(domains ...string) Option {
	return func(e *Engine) {
		for _, raw := range domains {
			if norm := normalizeHost(raw); norm != "" {
				e.blockedDomains = append(e.blockedDomains, norm)
			}
		}
	}
}

// WithSiteBlocker attaches a dynamic SiteBlocker evaluated at Step 1.
func WithSiteBlocker(sb SiteBlocker) Option {
	return func(e *Engine) {
		e.siteBlocker = sb
	}
}

// WithAutoReviewer attaches the approval model reviewer used under PolicyModeAuto.
func WithAutoReviewer(ar AutoReviewer) Option {
	return func(e *Engine) {
		e.autoReviewer = ar
	}
}

// WithTaintChecker attaches a run-level taint checker evaluated at Step 4.
func WithTaintChecker(tc TaintChecker) Option {
	return func(e *Engine) {
		e.taintChecker = tc
	}
}

// WithAuditWriter attaches an AuditWriter invoked before Decide returns any
// decision; write errors fail closed.
func WithAuditWriter(aw AuditWriter) Option {
	return func(e *Engine) {
		e.auditWriter = aw
	}
}

// WithDecisionCounter attaches the cataloged `hugo.policy.decisions` counter.
func WithDecisionCounter(c telemetry.Int64Counter) Option {
	return func(e *Engine) {
		e.decisionsCounter = c
	}
}

// WithLogger attaches a structured logger (typically telemetry.NewLogger) for
// `pol.pol_engine` events.
func WithLogger(logger *slog.Logger) Option {
	return func(e *Engine) {
		e.logger = logger
	}
}

// WithTracer attaches an OpenTelemetry Tracer for `policy.decide` spans.
func WithTracer(tracer trace.Tracer) Option {
	return func(e *Engine) {
		e.tracer = tracer
	}
}

// WithTelemetry wires the cataloged `hugo.policy.decisions` counter, tracer,
// and structured logger from an initialized telemetry.Providers bundle.
func WithTelemetry(p *telemetry.Providers) Option {
	return func(e *Engine) {
		if p == nil {
			return
		}
		if p.Instruments != nil {
			e.decisionsCounter = p.Instruments.PolicyDecisions
		}
		if p.TracerProvider != nil {
			e.tracer = p.TracerProvider.Tracer(telemetry.InstrumentationName)
		}
		if p.Logger != nil {
			e.logger = p.Logger
		}
	}
}

// Engine evaluates proposed tool calls in the fixed five-step policy order:
//  1. Hard blocks (change own mode, disable audit, model-supplied secrets, blocked sites)
//  2. Action kinds (AlwaysAsks kinds require a rule granted on that kind's card)
//  3. Rules (org, user, conversation, plugin, default; strictest wins; rule error asks)
//  4. Untrusted-context escalation (tainted runs ask on sensitive/exfil mutations)
//  5. Bot mode (ask | auto | full; unknown modes fail closed to ask)
//
// Engine is safe for concurrent use by multiple goroutines after construction.
type Engine struct {
	staticRules      *cel.RuleSet
	ruleProvider     RuleProvider
	blockedDomains   []string
	siteBlocker      SiteBlocker
	autoReviewer     AutoReviewer
	taintChecker     TaintChecker
	auditWriter      AuditWriter
	decisionsCounter telemetry.Int64Counter
	logger           *slog.Logger
	tracer           trace.Tracer
}

var _ ports.Policy = (*Engine)(nil)

// New constructs an immutable Engine configured with opts.
func New(opts ...Option) *Engine {
	e := &Engine{}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e
}

// Decide evaluates req through the five-step policy order, writes the audit row
// before returning (failing closed if audit persistence fails), records the
// `hugo.policy.decisions` OpenTelemetry counter, and logs `pol.pol_engine`.
func (e *Engine) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	var span trace.Span
	if e.tracer != nil {
		ctx, span = e.tracer.Start(ctx, "policy.decide")
		defer span.End()
	}

	if err := ctx.Err(); err != nil {
		dec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    req.Kind,
			Step:    stepContext,
			Reason:  "context_canceled",
		}
		e.observe(ctx, req, dec, span)
		return dec, err
	}

	act := e.describe(ctx, req)
	dec := e.evaluate(ctx, req, act)

	if e.auditWriter != nil {
		if err := e.auditWriter.RecordDecision(ctx, req, dec); err != nil {
			failDec := ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    dec.Kind,
				Step:    stepAudit,
				Reason:  "audit_write_failed",
			}
			e.observe(ctx, req, failDec, span)
			return failDec, fmt.Errorf("policy engine: audit write failed: %w", err)
		}
	}

	e.observe(ctx, req, dec, span)
	return dec, nil
}

func (e *Engine) describe(ctx context.Context, req ports.PolicyRequest) cel.Action {
	kind := classifyRequestKind(req)
	site := resolvePrimarySite(req)
	tainted := req.Tainted

	if !tainted && e.taintChecker != nil && req.RunID != "" {
		runTainted, err := e.taintChecker.Tainted(ctx, req.RunID)
		if err != nil || runTainted {
			// Fail closed on taint-store errors: treat the run as tainted.
			tainted = true
		}
	}

	normReq := req
	normReq.Kind = kind
	normReq.Site = site
	normReq.Tainted = tainted
	return cel.ActionFromPolicyRequest(normReq)
}

func classifyRequestKind(req ports.PolicyRequest) ports.ActionKind {
	var ann *ports.ToolAnnotations
	if req.ReadOnlyHint {
		ann = &ports.ToolAnnotations{ReadOnlyHint: true}
	}
	call := kinds.FromToolCall(req.Call, ann)
	page := pageInfoFromRequest(req)
	classified := kinds.Classify(call, page)

	if req.Kind == "" || !kinds.Valid(req.Kind) {
		return classified
	}
	// Never let a pre-classified read/change downgrade an AlwaysAsks kind or exec.
	if classified.AlwaysAsks() && !req.Kind.AlwaysAsks() {
		return classified
	}
	if classified == kinds.KindExec && !req.Kind.AlwaysAsks() {
		return classified
	}
	return req.Kind
}

func pageInfoFromRequest(req ports.PolicyRequest) *kinds.PageInfo {
	pageURL := strings.TrimSpace(req.Metadata["page_url"])
	if pageURL == "" {
		pageURL = strings.TrimSpace(req.Metadata["url"])
	}
	if pageURL == "" && strings.Contains(req.Target, "://") {
		pageURL = strings.TrimSpace(req.Target)
	}
	button := strings.TrimSpace(req.Metadata["button_label"])
	fields := splitMetadataList(req.Metadata["field_names"], req.Metadata["field_name"])
	if pageURL == "" && button == "" && len(fields) == 0 {
		return nil
	}
	return &kinds.PageInfo{
		URL:         pageURL,
		ButtonLabel: button,
		FieldNames:  fields,
	}
}

func resolvePrimarySite(req ports.PolicyRequest) string {
	for _, raw := range []string{
		req.Site,
		req.Metadata["site"],
		req.Metadata["page_url"],
		req.Metadata["url"],
	} {
		if h := normalizeHost(raw); h != "" {
			return h
		}
	}
	if strings.Contains(req.Target, "://") {
		if h := normalizeHost(req.Target); h != "" {
			return h
		}
	}
	if hosts := extractCandidateHosts(req, ""); len(hosts) > 0 {
		return hosts[0]
	}
	return ""
}

func (e *Engine) evaluate(ctx context.Context, req ports.PolicyRequest, act cel.Action) ports.PolicyDecision {
	kind := ports.ActionKind(act.Kind)

	// Step 1: Hard blocks.
	if dec, blocked := checkHardBlocks(ctx, req, act, e.blockedDomains, e.siteBlocker); blocked {
		return dec
	}

	// Step 3 (evaluated alongside Step 2 so deny/ask rules and kind-card grants
	// enforce DESIGN.md §15 precedence: strictest rule wins; non-kind-card allow
	// never unlocks an AlwaysAsks kind; untrusted taint escalation still guards
	// sensitive mutations/exfiltration even when an allow rule matches).
	strictest := e.evaluateRules(ctx, req, act)
	if strictest.Outcome != ports.PolicyOutcomeUnset {
		strictest.Kind = kind
		if strictest.Outcome == ports.PolicyOutcomeDeny || strictest.Outcome == ports.PolicyOutcomeAsk {
			return strictest
		}
		// strictest.Outcome == PolicyOutcomeAllow
		if !kind.AlwaysAsks() || strictest.GrantedOnKindCard {
			if act.Tainted && isTaintEscalated(req, act) {
				return ports.PolicyDecision{
					Outcome: ports.PolicyOutcomeAsk,
					Kind:    kind,
					Reason:  "untrusted_context_escalation",
					Step:    stepTaint,
				}
			}
			return strictest
		}
	}

	// Step 2: Action kinds gate.
	if kind.AlwaysAsks() {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    kind,
			Reason:  string(kind),
			Step:    stepKind,
		}
	}

	// Step 4: Untrusted-context escalation.
	if act.Tainted && isTaintEscalated(req, act) {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    kind,
			Reason:  "untrusted_context_escalation",
			Step:    stepTaint,
		}
	}

	// Step 5: Bot mode.
	return e.byMode(ctx, req, act)
}

func (e *Engine) evaluateRules(ctx context.Context, req ports.PolicyRequest, act cel.Action) ports.PolicyDecision {
	meta := cel.EvalMeta{
		AccountID: req.AccountID,
		BotID:     req.BotID,
		RunID:     req.RunID,
	}

	strictest := ports.PolicyDecision{Outcome: ports.PolicyOutcomeUnset}

	if e.ruleProvider != nil {
		rs, err := e.ruleProvider.RulesFor(ctx, req)
		if err != nil {
			strictest = stricterDecision(strictest, ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    ports.ActionKind(act.Kind),
				Reason:  "rule_load_error",
				Step:    stepRule,
			})
		} else if rs != nil {
			strictest = stricterDecision(strictest, rs.EvaluateWithMeta(ctx, act, meta))
		}
	}

	if e.staticRules != nil {
		strictest = stricterDecision(strictest, e.staticRules.EvaluateWithMeta(ctx, act, meta))
	}

	return strictest
}

func (e *Engine) byMode(ctx context.Context, req ports.PolicyRequest, act cel.Action) ports.PolicyDecision {
	kind := ports.ActionKind(act.Kind)
	mode := ports.PolicyMode(strings.ToLower(strings.TrimSpace(string(req.Mode))))

	switch mode {
	case "", ports.PolicyModeAsk:
		if kind == ports.ActionKindRead {
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAllow,
				Kind:    kind,
				Reason:  "read_only",
				Step:    stepMode,
			}
		}
		reason := "mode_ask"
		if mode == "" {
			reason = "mode_unset"
		}
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    kind,
			Reason:  reason,
			Step:    stepMode,
		}

	case ports.PolicyModeAuto:
		if kind == ports.ActionKindRead {
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAllow,
				Kind:    kind,
				Reason:  "read_only",
				Step:    stepMode,
			}
		}
		if e.autoReviewer == nil {
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    kind,
				Reason:  "mode_auto_no_reviewer",
				Step:    stepMode,
			}
		}
		outcome, reason, err := e.autoReviewer.Review(ctx, req, act)
		if err != nil {
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    kind,
				Reason:  "auto_review_error",
				Step:    stepMode,
			}
		}
		switch outcome {
		case ports.PolicyOutcomeAllow:
			if reason == "" {
				reason = "mode_auto_allow"
			}
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAllow,
				Kind:    kind,
				Reason:  reason,
				Step:    stepMode,
			}
		case ports.PolicyOutcomeDeny:
			if reason == "" {
				reason = "mode_auto_deny"
			}
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeDeny,
				Kind:    kind,
				Reason:  reason,
				Step:    stepMode,
			}
		default:
			if reason == "" {
				reason = "mode_auto_ask"
			}
			return ports.PolicyDecision{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    kind,
				Reason:  reason,
				Step:    stepMode,
			}
		}

	case ports.PolicyModeFull:
		reason := "mode_full"
		if kind == ports.ActionKindRead {
			reason = "read_only"
		}
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAllow,
			Kind:    kind,
			Reason:  reason,
			Step:    stepMode,
		}

	default:
		// Unrecognized policy mode fails closed to ask even on read calls.
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    kind,
			Reason:  "unknown_mode",
			Step:    stepMode,
		}
	}
}

var (
	taintOutboundPhrases = [][]string{
		{"http", "post"},
		{"http", "put"},
		{"http", "patch"},
		{"http", "delete"},
		{"http", "request"},
		{"post", "request"},
		{"send", "data"},
	}

	taintMutationVerbs = []string{
		"write", "update", "append", "edit", "put", "set", "save",
		"delete", "remove", "patch", "create", "upsert", "clear",
		"overwrite", "install", "enable", "disable", "pause", "resume",
		"schedule", "trigger", "configure", "add", "load", "register",
		"answer", "approve", "allow", "grant", "modify", "publish",
	}
)

// isTaintEscalated reports whether an action on a tainted run must escalate to
// human confirmation (DESIGN.md §15 step 4, AGENTS.md policy & safety).
func isTaintEscalated(req ports.PolicyRequest, act cel.Action) bool {
	kind := ports.ActionKind(act.Kind)
	if kind.AlwaysAsks() || kind == ports.ActionKindExec {
		return true
	}
	if len(act.Recipients) > 0 {
		return true
	}

	toolTokens := tokenizeWords(act.Tool)
	if matchAnyPhrase(toolTokens, taintOutboundPhrases) {
		return true
	}
	exactTool := strings.ToLower(strings.TrimSpace(act.Tool))
	if exactTool == "fetch_page" || exactTool == "web_fetch" || exactTool == "http_fetch" ||
		(kind != ports.ActionKindRead && matchAnyPhrase(toolTokens, [][]string{{"fetch", "page"}, {"web", "fetch"}, {"http", "fetch"}})) {
		return true
	}
	if hasAnyToken(toolTokens, "webhook", "upload", "export", "curl", "wget", "exfil", "email", "mail", "sms", "slack", "discord", "teams", "notify", "broadcast") {
		if kind != ports.ActionKindRead {
			return true
		}
	}

	if kind != ports.ActionKindRead {
		if hasAnyToken(toolTokens, "memory", "skill", "skills", "routine", "routines", "plugin", "plugins", "policy", "rule", "rules", "approval", "approvals", "setting", "settings", "preferences") &&
			hasAnyToken(toolTokens, taintMutationVerbs...) {
			return true
		}
		if hasSensitiveTargetPath(req.Target) {
			return true
		}
		if args, ok := decodeArgs(req.Call.Arguments); ok {
			sensitiveArgPath := false
			walkJSON(args, func(key string, val any) {
				if sensitiveArgPath {
					return
				}
				switch normalizeKeyName(key) {
				case "path", "file", "file_path", "filepath", "dest", "destination", "target":
					if s, ok := val.(string); ok && hasSensitiveTargetPath(s) {
						sensitiveArgPath = true
					}
				}
			})
			if sensitiveArgPath {
				return true
			}
		}
	}
	return false
}

func hasSensitiveTargetPath(raw string) bool {
	target := strings.ToLower(strings.TrimSpace(raw))
	if target == "" {
		return false
	}
	for _, sensitive := range []string{
		"memory.md", "soul.md", "/memory/", "memory/",
		"skill.md", "/skills/", "skills/",
		"/routines/", "routines/",
		"/plugins/", "plugins/",
		"/policy", "/settings",
	} {
		if strings.Contains(target, sensitive) {
			return true
		}
	}
	return false
}

func outcomeRank(o ports.PolicyOutcome) int {
	switch o {
	case ports.PolicyOutcomeDeny:
		return 3
	case ports.PolicyOutcomeAsk:
		return 2
	case ports.PolicyOutcomeAllow:
		return 1
	default:
		return 0
	}
}

func stricterDecision(cur, cand ports.PolicyDecision) ports.PolicyDecision {
	curRank := outcomeRank(cur.Outcome)
	candRank := outcomeRank(cand.Outcome)
	if candRank > curRank {
		return cand
	}
	if candRank == curRank && cur.Outcome == ports.PolicyOutcomeAllow {
		if !cur.GrantedOnKindCard && cand.GrantedOnKindCard {
			return cand
		}
	}
	return cur
}

func (e *Engine) observe(ctx context.Context, req ports.PolicyRequest, dec ports.PolicyDecision, span trace.Span) {
	outcomeAttr := string(dec.Outcome)
	if outcomeAttr == "" {
		outcomeAttr = "unset"
	}
	kindAttr := string(dec.Kind)
	if kindAttr == "" {
		kindAttr = "unknown"
	}
	stepAttr := dec.Step
	if stepAttr == "" {
		stepAttr = "unknown"
	}

	// Metric attributes strictly obey docs/spec/OBSERVABILITY.md (outcome, kind,
	// step only; never carry account_id, bot_id, run_id, or any entity ID).
	e.decisionsCounter.Add(
		ctx,
		1,
		attribute.String("outcome", outcomeAttr),
		attribute.String("kind", kindAttr),
		attribute.String("step", stepAttr),
	)

	if span != nil {
		span.SetAttributes(
			attribute.String("hugo.policy.outcome", outcomeAttr),
			attribute.String("hugo.policy.kind", kindAttr),
			attribute.String("hugo.policy.step", stepAttr),
			attribute.String("hugo.policy.rule_id", dec.RuleID),
			attribute.String("account_id", req.AccountID),
			attribute.String("bot_id", req.BotID),
			attribute.String("run_id", req.RunID),
		)
	}

	// Log only non-secret identifiers and decision outcome (never log arguments,
	// secrets, passwords, message content, or recipient emails).
	if e.logger != nil {
		e.logger.InfoContext(ctx, "pol.pol_engine",
			slog.String("account_id", req.AccountID),
			slog.String("bot_id", req.BotID),
			slog.String("run_id", req.RunID),
			slog.String("outcome", outcomeAttr),
			slog.String("kind", kindAttr),
			slog.String("step", stepAttr),
			slog.String("rule_id", dec.RuleID),
		)
	}
}
