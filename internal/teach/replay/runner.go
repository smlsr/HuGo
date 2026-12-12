// Package replay implements HUGO's Teach replay runner (TCH-REPLAY,
// docs/spec/DESIGN.md §10.2 & §11, docs/spec/DOMAIN-FLOWS.md F6):
//
//   - Fast deterministic replay (`runner.go`) executes `replay.yaml` steps
//     (`click`, `type`, `select`, `upload`, `approve`, `expect`) with zero model
//     calls when the page matches, evaluating `find[]` strategies strictly in
//     order, performing safe non-executing parameter templating without leaking
//     secrets, enforcing `no_retry`, and routing every side effect through
//     `policy.Decide` + pre-dispatch audit (`POL-AUDIT`) + human approvals
//     (`POL-CARDS`).
//   - Guided fallback (`fallback.go`) hands remaining steps with full step
//     context, `SKILL.md` instructions, and an untrusted-wrapped live snapshot
//     to the guided agent loop (`*loop.Runner`) on missing targets or failed
//     expectations — never to bypass policy, approvals, site blocks, or audit.
//   - Tool integration (`tool.go`) upgrades `skill_use` to select fast or guided
//     execution and provides `TestSkill` (`testSkill`) with approvals forced to
//     `ask` (still passing every side effect through `policy.Decide` and
//     pre-dispatch audit first).
package replay

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/chromedp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/policy/audit"
	"github.com/hugo-ai/hugo/internal/policy/kinds"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

const (
	// LogEvent is the canonical structured log event name for TCH-REPLAY.
	LogEvent = "tch.tch_replay"

	// ApproveStepToolName is the canonical tool name recorded on policy requests,
	// approval cards, and audit rows for `do: approve` steps in replay.yaml.
	ApproveStepToolName = "skill_replay_approve"

	// DefaultExpectTimeout is the default polling window for expect checks when
	// `within_ms` is omitted.
	DefaultExpectTimeout = 5 * time.Second

	// MaxExpectTimeout bounds any single expect polling window.
	MaxExpectTimeout = 30 * time.Second

	// DefaultExpectPollInterval is the interval between snapshot polls while
	// waiting for a step expectation.
	DefaultExpectPollInterval = 50 * time.Millisecond

	defaultServiceName = "hugod"
	tracerName         = "github.com/hugo-ai/hugo/internal/teach/replay"
	maxIdemCached      = 4096
)

// Mode selects how a skill is executed by replay or skill_use.
type Mode string

const (
	// ModeAuto runs fast replay when replay.yaml and a browser target are available,
	// otherwise selects guided execution.
	ModeAuto Mode = "auto"
	// ModeFast executes replay.yaml deterministically without model calls, falling
	// back to guided on missing targets or failed expectations.
	ModeFast Mode = "fast"
	// ModeGuided executes the skill via SKILL.md instructions in the agent loop.
	ModeGuided Mode = "guided"
)

// Valid reports whether m is a recognized replay Mode.
func (m Mode) Valid() bool {
	switch m {
	case "", ModeAuto, ModeFast, ModeGuided:
		return true
	default:
		return false
	}
}

// Outcome constants emitted in RunResult.Outcome and tch.tch_replay logs.
const (
	OutcomeFastOK           = "fast_ok"
	OutcomeFallbackOK       = "fallback_ok"
	OutcomeGuidedOK         = "guided_ok"
	OutcomeDenied           = "denied"
	OutcomeApprovalDenied   = "approval_denied"
	OutcomeAuditUnavailable = "audit_unavailable"
	OutcomeSiteBlocked      = "site_blocked"
	OutcomeFailed           = "failed"
)

// StepOutcome describes the status of a single replay step.
type StepOutcome string

const (
	StepOK       StepOutcome = "ok"
	StepSkipped  StepOutcome = "skipped"
	StepFallback StepOutcome = "fallback"
	StepDenied   StepOutcome = "denied"
	StepFailed   StepOutcome = "failed"
)

// FallbackReason explains why fast replay handed off to the guided loop.
type FallbackReason string

const (
	FallbackTargetNotFound FallbackReason = "target_not_found"
	FallbackExpectFailed   FallbackReason = "expect_failed"
	FallbackStaleRef       FallbackReason = "stale_ref"
	FallbackActionError    FallbackReason = "action_error"
)

var (
	// ErrNoReplay indicates fast replay was requested for a skill without replay.yaml.
	ErrNoReplay = fmt.Errorf("%w: skill has no replay.yaml", ports.ErrInvalidInput)
	// ErrMissingParameter indicates a required template placeholder was not supplied.
	ErrMissingParameter = fmt.Errorf("%w: missing replay template parameter", ports.ErrInvalidInput)
	// ErrInvalidTemplate indicates malformed template syntax or an unsupported filter.
	ErrInvalidTemplate = fmt.Errorf("%w: invalid replay template expression", ports.ErrInvalidInput)
	// ErrTargetNotFound indicates none of a step's find[] strategies matched a live element.
	ErrTargetNotFound = errors.New("teach replay: target element not found")
	// ErrExpectFailed indicates a step's post-action or standalone expectation was not satisfied.
	ErrExpectFailed = errors.New("teach replay: expectation failed")
	// ErrGuidedUnavailable indicates fallback to guided mode was needed but no GuidedExecutor is configured.
	ErrGuidedUnavailable = errors.New("teach replay: guided fallback executor is not configured")
	// ErrPolicyRequired indicates Runner was configured without a ports.Policy (fail closed).
	ErrPolicyRequired = errors.New("teach replay: policy engine is required")
	// ErrForceAskGuidedRequired indicates testSkill (ForceAsk) was invoked on a guided
	// path without a ForceAskPolicy-wrapped guided executor (fail closed so allow_always
	// rules in an unwrapped loop.Runner cannot bypass forced approvals).
	ErrForceAskGuidedRequired = fmt.Errorf("%w: testSkill guided execution requires a ForceAskPolicy-wrapped guided executor", ErrPolicyRequired)
	// ErrAuditRequired indicates Runner was configured without a fail-closed audit recorder.
	ErrAuditRequired = fmt.Errorf("%w: teach replay audit recorder is required", audit.ErrAuditUnavailable)
	// ErrPolicyDenied wraps actions.ErrPolicyDenied for policy refusals.
	ErrPolicyDenied = actions.ErrPolicyDenied
	// ErrApprovalDenied wraps actions.ErrApprovalDenied for approval refusals.
	ErrApprovalDenied = actions.ErrApprovalDenied
)

var (
	reTemplateExpr     = regexp.MustCompile(`\{\{([^{}]*)\}\}`)
	reParamPath        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]*$`)
	reSecretTemplate   = regexp.MustCompile(`(?i)^\s*(?:secret|vault)\s*:\s*([A-Za-z0-9_.-]+)\s*$`)
	reTruncateFilter   = regexp.MustCompile(`^truncate\(\s*(\d+)\s*\)$`)
	reDefaultFilter    = regexp.MustCompile(`^default\(\s*(?:"([^"]*)"|'([^']*)')\s*\)$`)
	reSensitiveKeyName = regexp.MustCompile(`(?i)(?:^|[._-])(?:password|passwd|passphrase|passcode|pwd|secret|api[_-]?key|apikey|token|auth|cookie|session|credential|totp|otp|pin|cvv|cvc|ssn|private[_-]?key)(?:$|[._-])`)
)

// DOMLocator resolves DOM-only finder strategies (`test_id`, `css`) to a live
// canonical accessibility snapshot ref (`e1`, `e2`, ...).
type DOMLocator interface {
	ResolveLocator(ctx context.Context, target actions.Target, snap snapshot.Snapshot, loc loader.ReplayLocator) (ref string, ok bool, err error)
}

// DOMLocatorFunc adapts a function into a DOMLocator.
type DOMLocatorFunc func(ctx context.Context, target actions.Target, snap snapshot.Snapshot, loc loader.ReplayLocator) (string, bool, error)

// ResolveLocator implements DOMLocator.
func (f DOMLocatorFunc) ResolveLocator(ctx context.Context, target actions.Target, snap snapshot.Snapshot, loc loader.ReplayLocator) (string, bool, error) {
	return f(ctx, target, snap, loc)
}

type forceAskCtxKey struct{}

type forceAskState struct {
	active  bool
	handled atomic.Bool
}

// WithForceAsk marks ctx so ForceAskPolicy forces all non-read policy decisions
// to PolicyOutcomeAsk (used by testSkill) while preserving PolicyOutcomeDeny.
func WithForceAsk(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, forceAskCtxKey{}, &forceAskState{active: true})
}

// IsForceAsk reports whether ctx requires approvals to be forced to ask.
func IsForceAsk(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	st, ok := ctx.Value(forceAskCtxKey{}).(*forceAskState)
	return ok && st != nil && st.active
}

// ForceAskPolicy wraps any ports.Policy so that when WithForceAsk(ctx) is active
// (or always=true), every non-read allow decision is escalated to PolicyOutcomeAsk
// while hard blocks and deny decisions remain PolicyOutcomeDeny.
type ForceAskPolicy struct {
	inner  ports.Policy
	always bool
}

// NewForceAskPolicy wraps inner so WithForceAsk(ctx) forces approvals to ask.
func NewForceAskPolicy(inner ports.Policy) *ForceAskPolicy {
	return &ForceAskPolicy{inner: inner}
}

// NewAlwaysForceAskPolicy wraps inner so every non-read call forces ask even
// without a context flag.
func NewAlwaysForceAskPolicy(inner ports.Policy) *ForceAskPolicy {
	return &ForceAskPolicy{inner: inner, always: true}
}

// Decide implements ports.Policy.
func (p *ForceAskPolicy) Decide(ctx context.Context, req ports.PolicyRequest) (ports.PolicyDecision, error) {
	if p == nil || p.inner == nil {
		return ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    req.Kind,
			Step:    "fail_closed",
			Reason:  "policy engine is not configured",
		}, ErrPolicyRequired
	}
	forced := p.always
	if st, ok := ctx.Value(forceAskCtxKey{}).(*forceAskState); ok && st != nil && st.active {
		forced = true
		st.handled.Store(true)
	}
	if forced {
		req.Mode = ports.PolicyModeAsk
	}
	dec, err := p.inner.Decide(ctx, req)
	if err != nil {
		return dec, err
	}
	if !forced {
		return dec, nil
	}
	if dec.Outcome == ports.PolicyOutcomeDeny {
		return dec, nil
	}
	effKind := dec.Kind
	if effKind == "" {
		effKind = req.Kind
	}
	if dec.Outcome == ports.PolicyOutcomeAllow && !req.ReadOnlyHint && effKind != ports.ActionKindRead {
		dec.Outcome = ports.PolicyOutcomeAsk
		dec.Kind = effKind
		dec.Step = "test_skill"
		dec.Reason = "testSkill forces approvals to ask"
	}
	return dec, nil
}

// RunnerConfig configures a Teach replay Runner.
type RunnerConfig struct {
	// Actions executes policy-gated, audit-first browser actions (required).
	Actions *actions.Service
	// Policy evaluates `do: approve` steps and forced-ask checks (required; fail closed if nil).
	Policy ports.Policy
	// Approvals awaits human confirmation on PolicyOutcomeAsk (required whenever ask occurs).
	Approvals ports.Approvals
	// Audit writes mandatory pre-dispatch audit rows for `do: approve` and forced-ask checks (required; fail closed if nil).
	Audit actions.AuditRecorder
	// Guided executes remaining steps when fast replay encounters a missing target or failed expect.
	Guided GuidedExecutor
	// GuidedForceAsk optionally supplies a dedicated GuidedExecutor wired with
	// ForceAskPolicy for ForceAsk / testSkill runs. When nil, ForceAsk guided runs
	// require GuidedUsesForceAsk=true or a GuidedExecutor implementing ForceAskGuided.
	GuidedForceAsk GuidedExecutor
	// GuidedUsesForceAsk explicitly attests that Guided (and its tool registry) is
	// wired with ForceAskPolicy so ForceAsk / testSkill cannot be bypassed by allow_always rules.
	GuidedUsesForceAsk bool
	// DOMLocator optionally resolves `test_id` and `css` strategies to live snapshot refs.
	DOMLocator DOMLocator
	// TaintTracker propagates sticky untrusted-DOM taint into fast replay and guided fallback runs.
	TaintTracker *taint.Tracker
	// Scrubber redacts dynamic vaulted secrets from logs, summaries, and fallback context.
	Scrubber ports.SecretScrubber
	// KnownSecrets registers additional raw secret strings to scrub defensively.
	KnownSecrets []string
	// ActionsUsesForceAsk explicitly attests that Actions was constructed with
	// NewForceAskPolicy so Runner does not run an extra pre-dispatch approval prompt
	// before Actions methods during ForceAsk. Never inferred from RunnerConfig.Policy.
	ActionsUsesForceAsk bool
	// HasBrowserRouter explicitly indicates that Actions is backed by a ports.BrowserRouter
	// so router-backed fast replay targets are accepted even without a pre-opened BrowserSession.
	HasBrowserRouter bool
	// ExpectPollInterval overrides DefaultExpectPollInterval when > 0.
	ExpectPollInterval time.Duration
	// Clock overrides wall time (defaults to ports.RealClock{}).
	Clock ports.Clock
	// Telemetry wires logger and tracer from telemetry.Providers.
	Telemetry *telemetry.Providers
	// Logger overrides the structured logger for tch.tch_replay events.
	Logger *slog.Logger
	// Tracer overrides the OpenTelemetry tracer.
	Tracer trace.Tracer
}

// RunRequest supplies per-execution inputs for Runner.Run.
type RunRequest struct {
	// AccountID scopes the run to one tenant (verified against ports.RequireAccount(ctx)).
	AccountID string
	// BotID identifies the bot executing the skill.
	BotID string
	// ConversationID identifies the conversation for approval cards and conversation grants.
	ConversationID string
	// RunID uniquely identifies the active run (required for audit correlation).
	RunID string
	// Origin records the sticky run origin ("user", "routine", "webhook", "bot", "api").
	Origin string
	// Skill is the loaded skill bundle containing replay.yaml and SKILL.md (required).
	Skill *loader.Skill
	// Target carries browser routing, session, and policy mode context.
	Target actions.Target
	// Params supplies template values for `{{ param }}` expressions in replay.yaml.
	Params map[string]any
	// SecretParams names parameter keys in Params whose values must never be echoed
	// into logs, summaries, events, or guided fallback prompts.
	SecretParams []string
	// KnownSecrets supplies additional per-run secrets to scrub defensively.
	KnownSecrets []string
	// ForceAsk forces every side-effecting step and approval to PolicyOutcomeAsk (used by testSkill).
	ForceAsk bool
	// SkipNavigate skips navigating to replay.StartURL when the caller has already positioned the page.
	SkipNavigate bool
	// GuidedTemplate optionally supplies Models, Soul, Memory, Skills, Secrets, and
	// Workspace configuration for the guided fallback *loop.Run.
	GuidedTemplate *loop.Run
	// IdempotencyKey optionally deduplicates retried run requests within the tenant.
	IdempotencyKey string
}

// StepRecord summarizes the execution of one replay.yaml step (never containing secrets).
type StepRecord struct {
	Index          int                 `json:"index"`
	StepID         string              `json:"step_id"`
	Action         loader.ReplayAction `json:"action"`
	Outcome        StepOutcome         `json:"outcome"`
	FinderIndex    int                 `json:"finder_index,omitempty"`
	Ref            string              `json:"ref,omitempty"`
	AuditID        string              `json:"audit_id,omitempty"`
	ApprovalID     string              `json:"approval_id,omitempty"`
	NoRetry        bool                `json:"no_retry,omitempty"`
	Dispatched     bool                `json:"dispatched,omitempty"`
	Summary        string              `json:"summary,omitempty"`
	FallbackReason FallbackReason      `json:"fallback_reason,omitempty"`
	Duration       time.Duration       `json:"duration"`
}

// RunResult summarizes a complete fast replay (or guided fallback / guided test) run.
type RunResult struct {
	RunID          string           `json:"run_id"`
	SkillName      string           `json:"skill_name"`
	SkillDigest    string           `json:"skill_digest,omitempty"`
	Mode           Mode             `json:"mode"`
	Outcome        string           `json:"outcome"`
	Completed      bool             `json:"completed"`
	FellBack       bool             `json:"fell_back,omitempty"`
	FallbackStepID string           `json:"fallback_step_id,omitempty"`
	FallbackReason FallbackReason   `json:"fallback_reason,omitempty"`
	ForceAsk       bool             `json:"force_ask,omitempty"`
	ModelCalls     int              `json:"model_calls"`
	Steps          []StepRecord     `json:"steps,omitempty"`
	GuidedResult   *FallbackResult  `json:"guided_result,omitempty"`
	FinalText      string           `json:"final_text,omitempty"`
	Usage          ports.TokenUsage `json:"usage,omitempty"`
	Duration       time.Duration    `json:"duration"`
}

type idemKey struct {
	accountID string
	key       string
}

type idemEntry struct {
	reqHash string
	result  RunResult
}

// Runner executes taught/authored skills in fast deterministic replay mode with
// policy/audit enforcement and automatic guided fallback on page drift.
type Runner struct {
	actions             *actions.Service
	policy              ports.Policy
	approvals           ports.Approvals
	audit               actions.AuditRecorder
	guided              GuidedExecutor
	guidedForceAsk      GuidedExecutor
	guidedUsesForceAsk  bool
	domLocator          DOMLocator
	taintTracker        *taint.Tracker
	scrubber            ports.SecretScrubber
	knownSecrets        []string
	actionsUsesForceAsk bool
	hasBrowserRouter    bool
	expectPollInterval  time.Duration
	clock               ports.Clock
	logger              *slog.Logger
	tracer              trace.Tracer

	idemMu    sync.Mutex
	idemOrder []idemKey
	idemCache map[idemKey]idemEntry
}

// NewRunner constructs a validated replay Runner.
func NewRunner(cfg RunnerConfig) (*Runner, error) {
	if cfg.Actions == nil {
		return nil, fmt.Errorf("%w: browser actions service is required", ports.ErrInvalidInput)
	}
	if cfg.Policy == nil {
		return nil, ErrPolicyRequired
	}
	if cfg.Audit == nil {
		return nil, ErrAuditRequired
	}
	poll := cfg.ExpectPollInterval
	if poll <= 0 {
		poll = DefaultExpectPollInterval
	}
	clk := cfg.Clock
	if clk == nil {
		clk = ports.RealClock{}
	}
	logger, tracer := resolveTelemetry(cfg.Telemetry, cfg.Logger, cfg.Tracer)

	return &Runner{
		actions:             cfg.Actions,
		policy:              cfg.Policy,
		approvals:           cfg.Approvals,
		audit:               cfg.Audit,
		guided:              cfg.Guided,
		guidedForceAsk:      cfg.GuidedForceAsk,
		guidedUsesForceAsk:  cfg.GuidedUsesForceAsk,
		domLocator:          cfg.DOMLocator,
		taintTracker:        cfg.TaintTracker,
		scrubber:            cfg.Scrubber,
		knownSecrets:        slices.Clone(cfg.KnownSecrets),
		actionsUsesForceAsk: cfg.ActionsUsesForceAsk,
		hasBrowserRouter:    cfg.HasBrowserRouter,
		expectPollInterval:  poll,
		clock:               clk,
		logger:              logger,
		tracer:              tracer,
		idemCache:           make(map[idemKey]idemEntry),
	}, nil
}

// Run executes req.Skill.Replay in fast deterministic mode with zero model calls
// when all targets and expectations match, falling back to the guided loop on
// the first missing target or failed expectation.
func (r *Runner) Run(ctx context.Context, req RunRequest) (*RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	startedAt := r.clock.Now().UTC()
	ctx, span := r.tracer.Start(ctx, "teach.replay")
	defer span.End()

	if err := ctx.Err(); err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "context_error")
		return nil, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, "missing_account")
		return nil, err
	}
	if reqAcct := strings.TrimSpace(req.AccountID); reqAcct != "" && reqAcct != acct {
		span.SetStatus(codes.Error, "cross_tenant_not_found")
		r.emitLog(ctx, acct, strings.TrimSpace(req.BotID), strings.TrimSpace(req.RunID), "", ModeFast, "not_found", 0, "", 0, req.ForceAsk)
		return nil, ports.ErrNotFound
	}

	if req.Skill == nil {
		return nil, fmt.Errorf("%w: skill is required", ports.ErrInvalidInput)
	}
	if req.Skill.Replay == nil || len(req.Skill.Replay.Steps) == 0 {
		return nil, ErrNoReplay
	}

	botID := firstNonEmpty(req.BotID, req.Target.BotID)
	convID := firstNonEmpty(req.ConversationID, req.Target.ConversationID)
	runID := firstNonEmpty(req.RunID, req.Target.RunID)
	if botID == "" || runID == "" {
		return nil, fmt.Errorf("%w: bot_id and run_id are required", ports.ErrInvalidInput)
	}
	origin := firstNonEmpty(req.Origin, req.Target.Origin, "user")

	target := req.Target
	target.AccountID = acct
	target.BotID = botID
	target.ConversationID = convID
	target.RunID = runID
	target.Origin = origin
	if req.ForceAsk {
		target.Mode = ports.PolicyModeAsk
	} else if target.Mode == "" {
		target.Mode = ports.PolicyModeAsk
	}
	if target.BrowserID == "" {
		target.BrowserID = botID
	}

	req.AccountID = acct
	req.BotID = botID
	req.ConversationID = convID
	req.RunID = runID
	req.Origin = origin
	req.Target = target

	idem := strings.TrimSpace(req.IdempotencyKey)
	var reqHash string
	if idem != "" {
		reqHash = hashRunRequest(req, ModeFast)
		if cached, hit, conflict := r.lookupIdem(acct, idem, reqHash); conflict {
			span.SetStatus(codes.Error, "conflict")
			r.emitLog(ctx, acct, botID, runID, req.Skill.Name, ModeFast, "conflict", 0, "", 0, req.ForceAsk)
			return nil, fmt.Errorf("%w: idempotency key reused with different replay request", ports.ErrConflict)
		} else if hit {
			span.SetAttributes(attribute.Bool("teach.replay.idempotent_replay", true))
			r.emitLog(ctx, acct, botID, runID, req.Skill.Name, cached.Mode, "idempotent_replay", len(cached.Steps), cached.FallbackStepID, cached.ModelCalls, req.ForceAsk)
			return cloneRunResult(cached), nil
		}
	}

	secretSet, secretValues := collectRunSecrets(req.Params, req.SecretParams, r.knownSecrets, req.KnownSecrets)
	scrub := func(s string) string {
		return scrubReplayText(s, r.scrubber, secretValues)
	}

	execCtx := ports.WithAccount(ctx, acct)
	if req.ForceAsk {
		execCtx = WithForceAsk(execCtx)
	}

	replaySpec := req.Skill.Replay

	// Navigate to start_url (unless caller requested SkipNavigate).
	if !req.SkipNavigate {
		startURL, tErr := renderTemplate(replaySpec.StartURL, req.Params)
		if tErr != nil {
			return r.failRun(execCtx, span, req, startedAt, nil, tErr)
		}
		if req.ForceAsk && !r.actionsUsesForceAsk {
			if err := r.enforceUnwrappedForceAsk(execCtx, target, actions.ToolBrowserNavigate, ports.ActionKindChange, startURL, nil, scrub); err != nil {
				return r.failRun(execCtx, span, req, startedAt, nil, err)
			}
		}
		navRes, navErr := r.actions.Navigate(execCtx, target, actions.NavigateRequest{URL: startURL})
		if navErr != nil {
			return r.failRun(execCtx, span, req, startedAt, nil, navErr)
		}
		if navRes.URL != "" {
			target.CurrentURL = navRes.URL
		}
		target.Tainted = true
	}

	snap, snapErr := r.captureSnapshot(execCtx, target)
	if snapErr != nil {
		return r.failRun(execCtx, span, req, startedAt, nil, snapErr)
	}
	if snap.URL != "" {
		target.CurrentURL = snap.URL
	}
	target.Tainted = true

	minDelay := time.Duration(0)
	if req.Skill.Manifest != nil && req.Skill.Manifest.Pace != nil && req.Skill.Manifest.Pace.MinDelayMs > 0 {
		minDelay = time.Duration(req.Skill.Manifest.Pace.MinDelayMs) * time.Millisecond
	}

	records := make([]StepRecord, 0, len(replaySpec.Steps))

	for idx, step := range replaySpec.Steps {
		if err := execCtx.Err(); err != nil {
			return r.failRun(execCtx, span, req, startedAt, records, err)
		}

		// Evaluate optional `when` guard before executing the step.
		runStep, whenErr := evalWhen(step.When, req.Params)
		if whenErr != nil {
			return r.failRun(execCtx, span, req, startedAt, records, whenErr)
		}
		if !runStep {
			records = append(records, StepRecord{
				Index:   idx,
				StepID:  step.ID,
				Action:  step.Do,
				Outcome: StepSkipped,
				NoRetry: step.NoRetry,
				Summary: fmt.Sprintf("Skipped step %s (when condition false)", step.ID),
			})
			continue
		}

		if idx > 0 && minDelay > 0 {
			select {
			case <-execCtx.Done():
				return r.failRun(execCtx, span, req, startedAt, records, execCtx.Err())
			case <-r.clock.After(minDelay):
			}
		}

		stepStart := r.clock.Now().UTC()
		stepCtx, stepSpan := r.tracer.Start(execCtx, "teach.replay.step",
			trace.WithAttributes(
				attribute.String("teach.replay.step_id", step.ID),
				attribute.String("teach.replay.action", string(step.Do)),
				attribute.Bool("teach.replay.no_retry", step.NoRetry),
			),
		)

		outcome, nextSnap, err := r.executeStep(stepCtx, req, &target, snap, idx, step, secretSet, scrub)
		stepSpan.SetAttributes(attribute.String("teach.replay.step_outcome", string(outcome.record.Outcome)))
		if err != nil {
			stepSpan.RecordError(err)
			stepSpan.SetStatus(codes.Error, err.Error())
		}
		stepSpan.End()

		outcome.record.Duration = r.clock.Now().UTC().Sub(stepStart)
		if nextSnap != nil {
			snap = *nextSnap
			if snap.URL != "" {
				target.CurrentURL = snap.URL
			}
		}

		if err == nil {
			records = append(records, outcome.record)
			continue
		}

		// Fail-closed security boundary: policy denials, approval denials, audit
		// failures, blocked sites, invalid templates/params, and context cancellation
		// MUST NEVER fall back to the guided loop.
		if !outcome.fallbackEligible || isNonFallbackError(err) {
			if outcome.record.Outcome == "" || outcome.record.Outcome == StepOK {
				outcome.record.Outcome = StepDenied
			}
			records = append(records, outcome.record)
			return r.failRun(execCtx, span, req, startedAt, records, err)
		}

		// Page drift (missing target, stale ref, failed expect): hand off remaining
		// steps with full context to the guided loop.
		outcome.record.Outcome = StepFallback
		outcome.record.FallbackReason = outcome.fallbackReason
		records = append(records, outcome.record)

		// Capture freshest snapshot for fallback context (best effort).
		if freshSnap, fErr := r.captureSnapshot(execCtx, target); fErr == nil {
			snap = freshSnap
			if snap.URL != "" {
				target.CurrentURL = snap.URL
			}
		}

		remainingStart := idx
		if outcome.record.Dispatched && step.NoRetry {
			remainingStart = idx + 1
		}
		remaining := sanitizeRemainingSteps(replaySpec.Steps[remainingStart:], req.Params, secretSet, scrub)

		fc := FallbackContext{
			SkillName:               req.Skill.Name,
			SkillDescription:        req.Skill.Description,
			SkillDigest:             req.Skill.Digest,
			SkillBody:               req.Skill.Body(),
			StartURL:                scrub(replaySpec.StartURL),
			CurrentURL:              scrub(firstNonEmpty(snap.URL, target.CurrentURL)),
			CurrentTitle:            scrub(snap.Title),
			CurrentSnapshot:         snap.Compact,
			FailedStepIndex:         idx,
			FailedStep:              sanitizeStepForFallback(step, req.Params, secretSet, scrub),
			Reason:                  outcome.fallbackReason,
			ReasonDetail:            scrub(err.Error()),
			DispatchedBeforeFailure: outcome.record.Dispatched,
			CompletedSteps:          completedStepRecords(records[:len(records)-1]),
			RemainingSteps:          remaining,
			SanitizedParams:         sanitizeParamsForFallback(req.Params, secretSet, scrub),
			ForceAsk:                req.ForceAsk,
			Tainted:                 true,
		}

		fbCtx, fbSpan := r.tracer.Start(execCtx, "teach.replay.fallback",
			trace.WithAttributes(
				attribute.String("teach.replay.fallback_step_id", step.ID),
				attribute.String("teach.replay.fallback_reason", string(outcome.fallbackReason)),
			),
		)
		fbRes, fbErr := r.runGuidedFallback(fbCtx, req, fc, scrub)
		if fbErr != nil {
			fbSpan.RecordError(fbErr)
			fbSpan.SetStatus(codes.Error, "fallback_failed")
			fbSpan.End()
			res := &RunResult{
				RunID:          runID,
				SkillName:      req.Skill.Name,
				SkillDigest:    req.Skill.Digest,
				Mode:           ModeFast,
				Outcome:        outcomeForError(fbErr),
				Completed:      false,
				FellBack:       true,
				FallbackStepID: step.ID,
				FallbackReason: outcome.fallbackReason,
				ForceAsk:       req.ForceAsk,
				ModelCalls:     fallbackModelCalls(fbRes),
				Steps:          records,
				GuidedResult:   fbRes,
				Duration:       r.clock.Now().UTC().Sub(startedAt),
			}
			span.RecordError(fbErr)
			span.SetStatus(codes.Error, res.Outcome)
			r.emitLog(execCtx, acct, botID, runID, req.Skill.Name, ModeFast, res.Outcome, len(records), step.ID, res.ModelCalls, req.ForceAsk)
			return res, fbErr
		}
		fbSpan.SetStatus(codes.Ok, OutcomeFallbackOK)
		fbSpan.End()

		res := &RunResult{
			RunID:          runID,
			SkillName:      req.Skill.Name,
			SkillDigest:    req.Skill.Digest,
			Mode:           ModeFast,
			Outcome:        OutcomeFallbackOK,
			Completed:      true,
			FellBack:       true,
			FallbackStepID: step.ID,
			FallbackReason: outcome.fallbackReason,
			ForceAsk:       req.ForceAsk,
			ModelCalls:     fbRes.ModelCalls,
			Steps:          records,
			GuidedResult:   fbRes,
			FinalText:      fbRes.FinalText,
			Usage:          fbRes.Usage,
			Duration:       r.clock.Now().UTC().Sub(startedAt),
		}
		if idem != "" {
			if err := r.storeIdem(acct, idem, reqHash, *res); err != nil {
				return nil, err
			}
		}
		span.SetAttributes(
			attribute.String("teach.replay.outcome", OutcomeFallbackOK),
			attribute.Bool("teach.replay.fell_back", true),
			attribute.Int("teach.replay.model_calls", res.ModelCalls),
		)
		span.SetStatus(codes.Ok, OutcomeFallbackOK)
		r.emitLog(execCtx, acct, botID, runID, req.Skill.Name, ModeFast, OutcomeFallbackOK, len(records), step.ID, res.ModelCalls, req.ForceAsk)
		return res, nil
	}

	res := &RunResult{
		RunID:       runID,
		SkillName:   req.Skill.Name,
		SkillDigest: req.Skill.Digest,
		Mode:        ModeFast,
		Outcome:     OutcomeFastOK,
		Completed:   true,
		FellBack:    false,
		ForceAsk:    req.ForceAsk,
		ModelCalls:  0,
		Steps:       records,
		FinalText:   fmt.Sprintf("Completed skill %q via fast replay (%d steps, 0 model calls).", req.Skill.Name, len(records)),
		Duration:    r.clock.Now().UTC().Sub(startedAt),
	}
	if idem != "" {
		if err := r.storeIdem(acct, idem, reqHash, *res); err != nil {
			return nil, err
		}
	}
	span.SetAttributes(
		attribute.String("teach.replay.outcome", OutcomeFastOK),
		attribute.Bool("teach.replay.fell_back", false),
		attribute.Int("teach.replay.model_calls", 0),
	)
	span.SetStatus(codes.Ok, OutcomeFastOK)
	r.emitLog(execCtx, acct, botID, runID, req.Skill.Name, ModeFast, OutcomeFastOK, len(records), "", 0, req.ForceAsk)
	return res, nil
}

type stepExecution struct {
	record           StepRecord
	fallbackEligible bool
	fallbackReason   FallbackReason
}

func (r *Runner) executeStep(
	ctx context.Context,
	req RunRequest,
	target *actions.Target,
	snap snapshot.Snapshot,
	idx int,
	step loader.ReplayStep,
	secretSet map[string]struct{},
	scrub func(string) string,
) (stepExecution, *snapshot.Snapshot, error) {
	rec := StepRecord{
		Index:   idx,
		StepID:  step.ID,
		Action:  step.Do,
		NoRetry: step.NoRetry,
	}

	switch step.Do {
	case loader.ReplayApprove:
		auditID, approvalID, err := r.executeApproveStep(ctx, req, *target, idx, step, secretSet, scrub)
		if err != nil {
			rec.Outcome = StepDenied
			return stepExecution{record: rec, fallbackEligible: false}, nil, err
		}
		rec.Outcome = StepOK
		rec.AuditID = auditID
		rec.ApprovalID = approvalID
		rec.Dispatched = true
		rec.Summary = fmt.Sprintf("Approved step %s", step.ID)
		return stepExecution{record: rec}, nil, nil

	case loader.ReplayExpect:
		nextSnap, err := r.executeExpectStep(ctx, *target, snap, step, req.Params)
		if err != nil {
			if isNonFallbackError(err) {
				rec.Outcome = StepFailed
				return stepExecution{record: rec, fallbackEligible: false}, nextSnap, err
			}
			return stepExecution{
				record:           rec,
				fallbackEligible: true,
				fallbackReason:   FallbackExpectFailed,
			}, nextSnap, err
		}
		rec.Outcome = StepOK
		rec.Summary = fmt.Sprintf("Expectation satisfied for step %s", step.ID)
		return stepExecution{record: rec}, nextSnap, nil

	case loader.ReplayClick, loader.ReplayType, loader.ReplaySelect, loader.ReplayUpload:
		return r.executeInteractiveStep(ctx, req, target, snap, step, rec, scrub)

	default:
		rec.Outcome = StepFailed
		return stepExecution{record: rec, fallbackEligible: false}, nil, fmt.Errorf("%w: unsupported replay action %q", ports.ErrInvalidInput, step.Do)
	}
}

func (r *Runner) executeInteractiveStep(
	ctx context.Context,
	req RunRequest,
	target *actions.Target,
	snap snapshot.Snapshot,
	step loader.ReplayStep,
	rec StepRecord,
	scrub func(string) string,
) (stepExecution, *snapshot.Snapshot, error) {
	if len(step.Find) == 0 {
		rec.Outcome = StepFailed
		return stepExecution{
			record:           rec,
			fallbackEligible: true,
			fallbackReason:   FallbackTargetNotFound,
		}, nil, fmt.Errorf("%w: step %q has no find strategies", ErrTargetNotFound, step.ID)
	}

	// Render template values BEFORE resolving/dispatching so missing parameters
	// fail deterministically without side effects or fallback.
	var (
		renderedVal string
		secretRef   string
	)
	switch step.Do {
	case loader.ReplayType:
		if sr, isSec := extractSecretRef(step.Value); isSec {
			secretRef = sr
		} else {
			v, err := renderTemplate(step.Value, req.Params)
			if err != nil {
				rec.Outcome = StepFailed
				return stepExecution{record: rec, fallbackEligible: false}, nil, err
			}
			if sr, isSec := extractSecretRef(v); isSec {
				secretRef = sr
			} else {
				renderedVal = v
			}
		}
	case loader.ReplaySelect:
		v, err := renderTemplate(step.Value, req.Params)
		if err != nil {
			rec.Outcome = StepFailed
			return stepExecution{record: rec, fallbackEligible: false}, nil, err
		}
		renderedVal = v
	case loader.ReplayUpload:
		v, err := renderTemplate(step.Value, req.Params)
		if err != nil {
			rec.Outcome = StepFailed
			return stepExecution{record: rec, fallbackEligible: false}, nil, err
		}
		cleanPath, pErr := validateUploadPath(v)
		if pErr != nil {
			rec.Outcome = StepFailed
			return stepExecution{record: rec, fallbackEligible: false}, nil, pErr
		}
		renderedVal = cleanPath
	}

	renderedFind, fErr := renderLocators(step.Find, req.Params)
	if fErr != nil {
		rec.Outcome = StepFailed
		return stepExecution{record: rec, fallbackEligible: false}, nil, fErr
	}

	curSnap := snap
	matched, finderIdx, found, locErr := r.resolveFinders(ctx, *target, curSnap, renderedFind, true)
	if locErr != nil && isNonFallbackError(locErr) {
		rec.Outcome = StepFailed
		return stepExecution{record: rec, fallbackEligible: false}, &curSnap, locErr
	}
	if !found {
		// Refresh snapshot once in case the previous action updated the DOM.
		fresh, snapErr := r.captureSnapshot(ctx, *target)
		if snapErr != nil {
			if isNonFallbackError(snapErr) {
				rec.Outcome = StepFailed
				return stepExecution{record: rec, fallbackEligible: false}, &curSnap, snapErr
			}
		} else {
			curSnap = fresh
			if curSnap.URL != "" {
				target.CurrentURL = curSnap.URL
			}
			matched, finderIdx, found, locErr = r.resolveFinders(ctx, *target, curSnap, renderedFind, true)
			if locErr != nil && isNonFallbackError(locErr) {
				rec.Outcome = StepFailed
				return stepExecution{record: rec, fallbackEligible: false}, &curSnap, locErr
			}
		}
	}
	if !found {
		return stepExecution{
			record:           rec,
			fallbackEligible: true,
			fallbackReason:   FallbackTargetNotFound,
		}, &curSnap, fmt.Errorf("%w: step %q (%s) could not match any finder strategy", ErrTargetNotFound, step.ID, step.Do)
	}

	rec.FinderIndex = finderIdx
	rec.Ref = matched.Ref

	maxAttempts := 2
	if step.NoRetry {
		maxAttempts = 1
	}

	var actionRes actions.ActionResult
	var dispatchErr error
	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if req.ForceAsk && !r.actionsUsesForceAsk {
			toolName, kind := toolAndKindForStep(step.Do, matched, *target)
			if err := r.enforceUnwrappedForceAsk(ctx, *target, toolName, kind, firstNonEmpty(curSnap.URL, target.CurrentURL), &matched, scrub); err != nil {
				rec.Outcome = StepDenied
				return stepExecution{record: rec, fallbackEligible: false}, &curSnap, err
			}
		}

		// Mark Dispatched before invoking a no_retry action? Wait: only if the
		// underlying browser action was actually invoked (i.e. not refused by
		// policy/audit/stale-ref before dispatch).
		actionRes, dispatchErr = r.dispatchBrowserAction(ctx, *target, step.Do, matched, renderedVal, secretRef)
		if dispatchErr == nil {
			rec.Dispatched = true
			rec.AuditID = actionRes.AuditID
			rec.Summary = scrub(actionRes.Summary)
			break
		}

		if isNonFallbackError(dispatchErr) {
			rec.Outcome = StepDenied
			return stepExecution{record: rec, fallbackEligible: false}, &curSnap, dispatchErr
		}

		if snapshot.IsStaleRef(dispatchErr) {
			if attempt < maxAttempts && !step.NoRetry {
				fresh, snapErr := r.captureSnapshot(ctx, *target)
				if snapErr != nil {
					if isNonFallbackError(snapErr) {
						rec.Outcome = StepFailed
						return stepExecution{record: rec, fallbackEligible: false}, &curSnap, snapErr
					}
					return stepExecution{
						record:           rec,
						fallbackEligible: true,
						fallbackReason:   FallbackStaleRef,
					}, &curSnap, dispatchErr
				}
				curSnap = fresh
				if curSnap.URL != "" {
					target.CurrentURL = curSnap.URL
				}
				rematched, reIdx, reFound, reErr := r.resolveFinders(ctx, *target, curSnap, renderedFind, true)
				if reErr != nil && isNonFallbackError(reErr) {
					rec.Outcome = StepFailed
					return stepExecution{record: rec, fallbackEligible: false}, &curSnap, reErr
				}
				if !reFound {
					return stepExecution{
						record:           rec,
						fallbackEligible: true,
						fallbackReason:   FallbackTargetNotFound,
					}, &curSnap, fmt.Errorf("%w: step %q target disappeared after stale ref", ErrTargetNotFound, step.ID)
				}
				matched = rematched
				rec.FinderIndex = reIdx
				rec.Ref = matched.Ref
				continue
			}
			return stepExecution{
				record:           rec,
				fallbackEligible: true,
				fallbackReason:   FallbackStaleRef,
			}, &curSnap, dispatchErr
		}

		// Non-stale dispatch error (e.g., transient backend click error): mark
		// Dispatched when no_retry is set so neither runner nor guided loop
		// retries an irreversible side effect.
		if step.NoRetry {
			rec.Dispatched = true
		}
		return stepExecution{
			record:           rec,
			fallbackEligible: true,
			fallbackReason:   FallbackActionError,
		}, &curSnap, dispatchErr
	}

	// Evaluate optional post-step expect (never re-dispatching the action if expect fails).
	if step.Expect != nil {
		expSnap, expErr := r.waitForExpect(ctx, *target, *step.Expect, req.Params)
		if expSnap != nil {
			curSnap = *expSnap
			if curSnap.URL != "" {
				target.CurrentURL = curSnap.URL
			}
		}
		if expErr != nil {
			if isNonFallbackError(expErr) {
				rec.Outcome = StepFailed
				return stepExecution{record: rec, fallbackEligible: false}, &curSnap, expErr
			}
			return stepExecution{
				record:           rec,
				fallbackEligible: true,
				fallbackReason:   FallbackExpectFailed,
			}, &curSnap, expErr
		}
	} else {
		// Refresh snapshot after an interactive step so subsequent steps see updated refs/URL.
		if fresh, fErr := r.captureSnapshot(ctx, *target); fErr == nil {
			curSnap = fresh
			if curSnap.URL != "" {
				target.CurrentURL = curSnap.URL
			}
		}
	}

	rec.Outcome = StepOK
	return stepExecution{record: rec}, &curSnap, nil
}

func (r *Runner) dispatchBrowserAction(
	ctx context.Context,
	target actions.Target,
	action loader.ReplayAction,
	matched snapshot.Node,
	renderedVal string,
	secretRef string,
) (actions.ActionResult, error) {
	switch action {
	case loader.ReplayClick:
		return r.actions.Click(ctx, target, actions.ClickRequest{
			Ref:         matched.Ref,
			ButtonLabel: matched.Name,
		})
	case loader.ReplayType:
		tReq := actions.TypeRequest{
			Ref:        matched.Ref,
			ClearFirst: true,
			FieldName:  matched.Name,
		}
		if secretRef != "" {
			tReq.SecretRef = secretRef
		} else {
			tReq.Text = renderedVal
		}
		return r.actions.Type(ctx, target, tReq)
	case loader.ReplaySelect:
		return r.actions.Select(ctx, target, actions.SelectRequest{
			Ref:       matched.Ref,
			Value:     renderedVal,
			FieldName: matched.Name,
		})
	case loader.ReplayUpload:
		return r.actions.Upload(ctx, target, actions.UploadRequest{
			Ref:   matched.Ref,
			Paths: []string{renderedVal},
		})
	default:
		return actions.ActionResult{}, fmt.Errorf("%w: unsupported interactive action %q", ports.ErrInvalidInput, action)
	}
}

func (r *Runner) executeApproveStep(
	ctx context.Context,
	req RunRequest,
	target actions.Target,
	idx int,
	step loader.ReplayStep,
	secretSet map[string]struct{},
	scrub func(string) string,
) (auditID, approvalID string, err error) {
	summary := ""
	if strings.TrimSpace(step.Summary) != "" {
		rendered, tErr := renderRedactedTemplate(step.Summary, req.Params, secretSet, scrub)
		if tErr != nil {
			return "", "", tErr
		}
		summary = rendered
	}

	kind := classifyApproveStepKind(req.Skill, idx, step)
	cleanURL, urlPath, site := actions.SanitizePageURL(firstNonEmpty(target.CurrentURL, req.Skill.Replay.StartURL))
	if summary == "" {
		summary = fmt.Sprintf("Approve %s (%s) for skill %s on %s", step.ID, kind, req.Skill.Name, firstNonEmpty(site, urlPath, "browser"))
	}

	callArgs, _ := json.Marshal(map[string]any{
		"skill":   req.Skill.Name,
		"step_id": step.ID,
		"kind":    string(kind),
	})
	call := ports.ToolCall{
		ID:        corestore.NewULID(),
		Name:      ApproveStepToolName,
		Arguments: callArgs,
	}

	tainted := target.Tainted
	if !tainted && r.taintTracker != nil && strings.TrimSpace(target.RunID) != "" {
		if t, tErr := r.taintTracker.Tainted(ctx, target.RunID); tErr == nil && t {
			tainted = true
		}
	}

	mode := target.Mode
	if req.ForceAsk || mode == "" {
		mode = ports.PolicyModeAsk
	}

	meta := map[string]string{
		"skill_name":   req.Skill.Name,
		"skill_digest": req.Skill.Digest,
		"step_id":      step.ID,
		"summary":      summary,
		"page_url":     cleanURL,
		"url":          cleanURL,
		"url_path":     urlPath,
		"site":         site,
	}
	if req.ForceAsk {
		meta["test_skill"] = "true"
	}

	polReq := ports.PolicyRequest{
		AccountID:      target.AccountID,
		BotID:          target.BotID,
		ConversationID: target.ConversationID,
		RunID:          target.RunID,
		Origin:         target.Origin,
		Mode:           mode,
		Tainted:        tainted,
		Call:           call,
		Kind:           kind,
		Site:           site,
		Target:         firstNonEmpty(cleanURL, urlPath, req.Skill.Name),
		ReadOnlyHint:   false,
		Metadata:       meta,
	}

	decision, polErr := r.policy.Decide(ctx, polReq)
	if polErr != nil {
		denyDec := ports.PolicyDecision{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    "policy_error",
			Reason:  "policy evaluation failed",
		}
		_, _ = r.recordReplayAudit(ctx, target, call, kind, denyDec, "", "", firstNonEmpty(cleanURL, req.Skill.Name), "denied")
		return "", "", &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    "policy_error",
			Reason:  scrub(polErr.Error()),
			Cause:   polErr,
		}
	}
	if decision.Kind == "" {
		decision.Kind = kind
	}

	// In testSkill (ForceAsk), never allow an approve step to bypass human approval
	// while still strictly preserving any policy deny.
	if req.ForceAsk && decision.Outcome == ports.PolicyOutcomeAllow {
		decision.Outcome = ports.PolicyOutcomeAsk
		decision.Step = "test_skill"
		decision.Reason = "testSkill forces approvals to ask"
	}

	var ansKind ports.ApprovalAnswerKind
	switch decision.Outcome {
	case ports.PolicyOutcomeAllow:
		// Allowed by explicit kind-card rule and not ForceAsk; still write audit row below.

	case ports.PolicyOutcomeDeny:
		_, _ = r.recordReplayAudit(ctx, target, call, decision.Kind, decision, "", "", firstNonEmpty(cleanURL, req.Skill.Name), "denied")
		return "", "", &actions.PolicyDeniedError{
			Outcome: decision.Outcome,
			Kind:    decision.Kind,
			RuleID:  decision.RuleID,
			Step:    decision.Step,
			Reason:  scrub(decision.Reason),
		}

	case ports.PolicyOutcomeAsk:
		if r.approvals == nil {
			_, _ = r.recordReplayAudit(ctx, target, call, decision.Kind, decision, "", ports.ApprovalDeny, firstNonEmpty(cleanURL, req.Skill.Name), "approval_denied")
			return "", "", &actions.PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  "approvals handler is not configured",
				Cause:   ErrApprovalDenied,
			}
		}
		ans, awaitErr := r.approvals.Await(ctx, ports.ApprovalRequest{
			AccountID:      target.AccountID,
			BotID:          target.BotID,
			ConversationID: target.ConversationID,
			RunID:          target.RunID,
			Call:           call,
			Decision:       decision,
			Summary:        summary,
			Metadata:       meta,
		})
		if awaitErr != nil {
			_, _ = r.recordReplayAudit(ctx, target, call, decision.Kind, decision, "", ports.ApprovalDeny, firstNonEmpty(cleanURL, req.Skill.Name), "approval_denied")
			return "", "", &actions.PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  scrub(awaitErr.Error()),
				Cause:   fmt.Errorf("%w: %v", ErrApprovalDenied, awaitErr),
			}
		}
		approvalID = ans.ApprovalID
		ansKind = ans.Kind
		if !ans.Allowed || !ans.Kind.Allowed() {
			_, _ = r.recordReplayAudit(ctx, target, call, decision.Kind, decision, approvalID, ansKind, firstNonEmpty(cleanURL, req.Skill.Name), "approval_denied")
			return "", "", &actions.PolicyDeniedError{
				Outcome: ports.PolicyOutcomeAsk,
				Kind:    decision.Kind,
				RuleID:  decision.RuleID,
				Step:    decision.Step,
				Reason:  firstNonEmpty(scrub(ans.Note), "approval denied by human"),
				Cause:   ErrApprovalDenied,
			}
		}

	default:
		_, _ = r.recordReplayAudit(ctx, target, call, decision.Kind, decision, "", "", firstNonEmpty(cleanURL, req.Skill.Name), "denied")
		return "", "", &actions.PolicyDeniedError{
			Outcome: decision.Outcome,
			Kind:    decision.Kind,
			Reason:  fmt.Sprintf("unexpected policy outcome %q", decision.Outcome),
		}
	}

	// Mandatory pre-dispatch audit row (DOMAIN-FLOWS.md F2): fail closed if audit fails.
	auditID, auditErr := r.recordReplayAudit(ctx, target, call, decision.Kind, decision, approvalID, ansKind, firstNonEmpty(cleanURL, req.Skill.Name), "allowed")
	if auditErr != nil {
		return "", "", fmt.Errorf("%w: %v", audit.ErrAuditUnavailable, auditErr)
	}
	return auditID, approvalID, nil
}

// enforceUnwrappedForceAsk ensures testSkill forces approvals to ask even when
// the caller constructed actions.Service without NewForceAskPolicy.
func (r *Runner) enforceUnwrappedForceAsk(
	ctx context.Context,
	target actions.Target,
	toolName string,
	kind ports.ActionKind,
	rawURL string,
	matched *snapshot.Node,
	scrub func(string) string,
) error {
	cleanURL, urlPath, site := actions.SanitizePageURL(rawURL)
	argsMap := map[string]any{"url": cleanURL}
	if matched != nil && matched.Ref != "" {
		argsMap["ref"] = matched.Ref
	}
	callArgs, _ := json.Marshal(argsMap)
	callID := strings.TrimSpace(target.CallID)
	if callID == "" || len(callID) > 26 {
		callID = corestore.NewULID()
	}
	call := ports.ToolCall{
		ID:        callID,
		Name:      toolName,
		Arguments: callArgs,
	}

	meta := map[string]string{
		"page_url":   cleanURL,
		"url":        cleanURL,
		"url_path":   urlPath,
		"site":       site,
		"test_skill": "true",
	}
	if matched != nil && matched.Name != "" {
		meta["button_label"] = matched.Name
	}

	polReq := ports.PolicyRequest{
		AccountID:      target.AccountID,
		BotID:          target.BotID,
		ConversationID: target.ConversationID,
		RunID:          target.RunID,
		Origin:         target.Origin,
		Mode:           ports.PolicyModeAsk,
		Tainted:        target.Tainted,
		Call:           call,
		Kind:           kind,
		Site:           site,
		Target:         firstNonEmpty(cleanURL, urlPath),
		ReadOnlyHint:   false,
		Metadata:       meta,
	}

	dec, polErr := r.policy.Decide(ctx, polReq)
	if polErr != nil {
		_, _ = r.recordReplayAudit(ctx, target, call, kind, ports.PolicyDecision{Outcome: ports.PolicyOutcomeDeny, Kind: kind, Step: "policy_error"}, "", "", firstNonEmpty(cleanURL, urlPath), "denied")
		return &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeDeny,
			Kind:    kind,
			Step:    "policy_error",
			Reason:  scrub(polErr.Error()),
			Cause:   polErr,
		}
	}
	if dec.Kind == "" {
		dec.Kind = kind
	}
	if dec.Outcome == ports.PolicyOutcomeDeny {
		_, _ = r.recordReplayAudit(ctx, target, call, dec.Kind, dec, "", "", firstNonEmpty(cleanURL, urlPath), "denied")
		return &actions.PolicyDeniedError{
			Outcome: dec.Outcome,
			Kind:    dec.Kind,
			RuleID:  dec.RuleID,
			Step:    dec.Step,
			Reason:  scrub(dec.Reason),
		}
	}

	// ActionsUsesForceAsk is false: do NOT assume cfg.Actions will ask (it may hold
	// an unwrapped policy or allow_always rule). Always enforce explicit human
	// approval and pre-dispatch audit before invoking cfg.Actions.
	dec.Outcome = ports.PolicyOutcomeAsk
	dec.Step = "test_skill"
	dec.Reason = "testSkill forces approvals to ask"

	if r.approvals == nil {
		_, _ = r.recordReplayAudit(ctx, target, call, dec.Kind, dec, "", ports.ApprovalDeny, firstNonEmpty(cleanURL, urlPath), "approval_denied")
		return &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    dec.Kind,
			Step:    dec.Step,
			Reason:  "approvals handler is not configured",
			Cause:   ErrApprovalDenied,
		}
	}
	ans, awaitErr := r.approvals.Await(ctx, ports.ApprovalRequest{
		AccountID:      target.AccountID,
		BotID:          target.BotID,
		ConversationID: target.ConversationID,
		RunID:          target.RunID,
		Call:           call,
		Decision:       dec,
		Summary:        fmt.Sprintf("Test skill: approve %s (%s) on %s", toolName, dec.Kind, firstNonEmpty(site, urlPath, "browser")),
		Metadata:       meta,
	})
	if awaitErr != nil {
		_, _ = r.recordReplayAudit(ctx, target, call, dec.Kind, dec, "", ports.ApprovalDeny, firstNonEmpty(cleanURL, urlPath), "approval_denied")
		return &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    dec.Kind,
			Step:    dec.Step,
			Reason:  scrub(awaitErr.Error()),
			Cause:   fmt.Errorf("%w: %v", ErrApprovalDenied, awaitErr),
		}
	}
	if !ans.Allowed || !ans.Kind.Allowed() {
		_, _ = r.recordReplayAudit(ctx, target, call, dec.Kind, dec, ans.ApprovalID, ans.Kind, firstNonEmpty(cleanURL, urlPath), "approval_denied")
		return &actions.PolicyDeniedError{
			Outcome: ports.PolicyOutcomeAsk,
			Kind:    dec.Kind,
			Step:    dec.Step,
			Reason:  firstNonEmpty(scrub(ans.Note), "approval denied by human"),
			Cause:   ErrApprovalDenied,
		}
	}
	if _, auditErr := r.recordReplayAudit(ctx, target, call, dec.Kind, dec, ans.ApprovalID, ans.Kind, firstNonEmpty(cleanURL, urlPath), "allowed"); auditErr != nil {
		return fmt.Errorf("%w: %v", audit.ErrAuditUnavailable, auditErr)
	}
	return nil
}

func (r *Runner) recordReplayAudit(
	ctx context.Context,
	target actions.Target,
	call ports.ToolCall,
	kind ports.ActionKind,
	decision ports.PolicyDecision,
	approvalID string,
	approvalAnswer ports.ApprovalAnswerKind,
	auditTarget string,
	outcome string,
) (string, error) {
	if r.audit == nil {
		return "", ErrAuditRequired
	}
	actor := ""
	if target.BotID != "" {
		actor = "bot:" + target.BotID
	}
	return r.audit.Record(ctx, actions.AuditEntry{
		AccountID:      target.AccountID,
		BotID:          target.BotID,
		ConversationID: target.ConversationID,
		RunID:          target.RunID,
		Actor:          actor,
		Origin:         target.Origin,
		CallID:         call.ID,
		ToolName:       call.Name,
		Kind:           kind,
		Decision:       decision,
		ApprovalID:     approvalID,
		ApprovalAnswer: approvalAnswer,
		Target:         auditTarget,
		Outcome:        outcome,
		At:             r.clock.Now().UTC(),
	})
}

func (r *Runner) executeExpectStep(
	ctx context.Context,
	target actions.Target,
	snap snapshot.Snapshot,
	step loader.ReplayStep,
	params map[string]any,
) (*snapshot.Snapshot, error) {
	if step.Expect != nil {
		return r.waitForExpect(ctx, target, *step.Expect, params)
	}
	if len(step.Find) > 0 {
		renderedFind, err := renderLocators(step.Find, params)
		if err != nil {
			return &snap, err
		}
		return r.waitForFinders(ctx, target, renderedFind, DefaultExpectTimeout)
	}
	return &snap, fmt.Errorf("%w: expect step %q requires expect or find", ports.ErrInvalidInput, step.ID)
}

func (r *Runner) waitForExpect(
	ctx context.Context,
	target actions.Target,
	rawExp loader.ReplayStepExpect,
	params map[string]any,
) (*snapshot.Snapshot, error) {
	exp, err := renderExpect(rawExp, params)
	if err != nil {
		return nil, err
	}
	timeout := DefaultExpectTimeout
	if exp.WithinMS > 0 {
		timeout = time.Duration(exp.WithinMS) * time.Millisecond
		if timeout > MaxExpectTimeout {
			timeout = MaxExpectTimeout
		}
	}

	deadline := r.clock.Now().UTC().Add(timeout)
	var lastSnap *snapshot.Snapshot
	for {
		snap, snapErr := r.captureSnapshot(ctx, target)
		if snapErr != nil {
			if isNonFallbackError(snapErr) {
				return lastSnap, snapErr
			}
		} else {
			lastSnap = &snap
			ok, matchErr := r.matchesExpect(ctx, target, snap, exp)
			if matchErr != nil && isNonFallbackError(matchErr) {
				return lastSnap, matchErr
			}
			if ok {
				return lastSnap, nil
			}
		}

		remaining := deadline.Sub(r.clock.Now().UTC())
		if remaining <= 0 {
			return lastSnap, fmt.Errorf("%w: %s not observed within %s", ErrExpectFailed, describeExpect(exp), timeout)
		}
		sleep := min(r.expectPollInterval, remaining)
		select {
		case <-ctx.Done():
			return lastSnap, ctx.Err()
		case <-r.clock.After(sleep):
		}
	}
}

func (r *Runner) waitForFinders(
	ctx context.Context,
	target actions.Target,
	finders []loader.ReplayLocator,
	timeout time.Duration,
) (*snapshot.Snapshot, error) {
	deadline := r.clock.Now().UTC().Add(timeout)
	var lastSnap *snapshot.Snapshot
	for {
		snap, snapErr := r.captureSnapshot(ctx, target)
		if snapErr != nil {
			if isNonFallbackError(snapErr) {
				return lastSnap, snapErr
			}
		} else {
			lastSnap = &snap
			_, _, ok, locErr := r.resolveFinders(ctx, target, snap, finders, false)
			if locErr != nil && isNonFallbackError(locErr) {
				return lastSnap, locErr
			}
			if ok {
				return lastSnap, nil
			}
		}
		remaining := deadline.Sub(r.clock.Now().UTC())
		if remaining <= 0 {
			return lastSnap, fmt.Errorf("%w: expected element not observed within %s", ErrExpectFailed, timeout)
		}
		sleep := min(r.expectPollInterval, remaining)
		select {
		case <-ctx.Done():
			return lastSnap, ctx.Err()
		case <-r.clock.After(sleep):
		}
	}
}

func (r *Runner) matchesExpect(
	ctx context.Context,
	target actions.Target,
	snap snapshot.Snapshot,
	exp loader.ReplayStepExpect,
) (bool, error) {
	if exp.URLContains != "" {
		cleanURL, _, _ := actions.SanitizePageURL(snap.URL)
		want := strings.ToLower(strings.TrimSpace(exp.URLContains))
		if !strings.Contains(strings.ToLower(cleanURL), want) && !strings.Contains(strings.ToLower(snap.URL), want) {
			return false, nil
		}
	}

	loc := loader.ReplayLocator{
		Role:         exp.Role,
		Name:         exp.Name,
		NameContains: exp.NameContains,
		Text:         exp.Text,
		TextContains: exp.TextContains,
		CSS:          exp.CSS,
	}
	if isEmptyLocator(loc) {
		return exp.URLContains != "", nil
	}

	_, _, matched, err := r.resolveFinders(ctx, target, snap, []loader.ReplayLocator{loc}, false)
	if err != nil {
		return false, err
	}
	if matched {
		return true, nil
	}

	// For text/text_contains-only expectations, also allow matching page title or
	// compact non-sensitive tree text (e.g. status toasts).
	if exp.Role == "" && exp.Name == "" && exp.NameContains == "" && exp.CSS == "" {
		if exp.Text != "" {
			if strings.EqualFold(strings.TrimSpace(snap.Title), strings.TrimSpace(exp.Text)) {
				return true, nil
			}
		}
		if exp.TextContains != "" {
			want := strings.ToLower(strings.TrimSpace(exp.TextContains))
			if strings.Contains(strings.ToLower(snap.Title), want) || strings.Contains(strings.ToLower(snap.Compact), want) {
				return true, nil
			}
		}
	}
	return false, nil
}

func (r *Runner) captureSnapshot(ctx context.Context, target actions.Target) (snapshot.Snapshot, error) {
	snap, err := r.actions.CaptureSnapshot(ctx, target, snapshot.Options{
		AccountID: target.AccountID,
		BotID:     target.BotID,
		RunID:     target.RunID,
	})
	if err != nil {
		return snapshot.Snapshot{}, err
	}
	if r.taintTracker != nil && strings.TrimSpace(target.RunID) != "" {
		_, _ = r.taintTracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID:      target.AccountID,
			BotID:          target.BotID,
			RunID:          target.RunID,
			ToolName:       snapshot.ToolNameSnapshot,
			BrowserBackend: string(snap.BackendKind),
			Source:         taint.SourceBrowser,
			Untrusted:      true,
		})
	}
	return snap, nil
}

// resolveFinders evaluates locators strictly in listed order and returns the
// first matching snapshot node and its 0-based strategy index.
func (r *Runner) resolveFinders(
	ctx context.Context,
	target actions.Target,
	snap snapshot.Snapshot,
	finders []loader.ReplayLocator,
	requireRef bool,
) (snapshot.Node, int, bool, error) {
	for i, loc := range finders {
		if isEmptyLocator(loc) {
			continue
		}
		if loc.TestID != "" || loc.CSS != "" {
			node, ok, err := r.resolveDOMNode(ctx, target, snap, loc, requireRef)
			if err != nil {
				return snapshot.Node{}, -1, false, err
			}
			if !ok {
				continue
			}
			return node, i, true, nil
		}

		// Accessibility pass 1: exact trimmed name/label/text match.
		if node, ok := matchSnapshotTree(snap.Nodes, loc, requireRef, true); ok {
			return node, i, true, nil
		}
		// Accessibility pass 2: case-insensitive trimmed match.
		if node, ok := matchSnapshotTree(snap.Nodes, loc, requireRef, false); ok {
			return node, i, true, nil
		}
	}
	return snapshot.Node{}, -1, false, nil
}

func (r *Runner) resolveDOMNode(
	ctx context.Context,
	target actions.Target,
	snap snapshot.Snapshot,
	loc loader.ReplayLocator,
	requireRef bool,
) (snapshot.Node, bool, error) {
	if r.domLocator != nil {
		ref, ok, err := r.domLocator.ResolveLocator(ctx, target, snap, loc)
		if err != nil || !ok {
			return snapshot.Node{}, false, err
		}
		ref = strings.TrimSpace(ref)
		if ref == "" {
			if requireRef || hasAccessibilityConstraints(loc) {
				return snapshot.Node{}, false, nil
			}
			return snapshot.Node{}, true, nil
		}
		node, exists := snap.FindByRef(ref)
		if !exists {
			return snapshot.Node{}, false, nil
		}
		if !nodeMatchesAccessibilityConstraints(*node, loc, false) {
			return snapshot.Node{}, false, nil
		}
		return *node, true, nil
	}
	if target.CDPSession != nil {
		return resolveCDPDOMNode(ctx, target.CDPSession, snap, loc, requireRef)
	}
	return snapshot.Node{}, false, nil
}

func buildTestIDSelector(testID string) string {
	q := strconv.Quote(strings.TrimSpace(testID))
	return fmt.Sprintf(`[data-testid=%s], [data-test=%s], [data-test-id=%s], [data-cy=%s]`, q, q, q, q)
}

func hasAccessibilityConstraints(loc loader.ReplayLocator) bool {
	return strings.TrimSpace(loc.Role) != "" ||
		strings.TrimSpace(loc.Name) != "" ||
		strings.TrimSpace(loc.NameContains) != "" ||
		strings.TrimSpace(loc.Label) != "" ||
		strings.TrimSpace(loc.Text) != "" ||
		strings.TrimSpace(loc.TextContains) != ""
}

type cdpSelectorQuerier interface {
	QuerySelector(ctx context.Context, selector string) (backendID cdp.BackendNodeID, attributes []string, found bool, err error)
}

func resolveCDPDOMNode(
	ctx context.Context,
	cdpRunner snapshot.CDPRunner,
	snap snapshot.Snapshot,
	loc loader.ReplayLocator,
	requireRef bool,
) (snapshot.Node, bool, error) {
	selector := strings.TrimSpace(loc.CSS)
	if selector == "" && strings.TrimSpace(loc.TestID) != "" {
		selector = buildTestIDSelector(loc.TestID)
	}
	if selector == "" {
		return snapshot.Node{}, false, nil
	}

	var (
		backendID  cdp.BackendNodeID
		foundNode  bool
		attributes []string
		err        error
	)
	if q, ok := cdpRunner.(cdpSelectorQuerier); ok {
		backendID, attributes, foundNode, err = q.QuerySelector(ctx, selector)
	} else {
		err = cdpRunner.RunContext(ctx, chromedp.Func(func(tCtx context.Context, _ *chromedp.Target) error {
			doc, dErr := chromedp.Call(tCtx, dom.GetDocument, dom.GetDocumentParams{})
			if dErr != nil || doc.Root == nil {
				return dErr
			}
			qRes, qErr := chromedp.Call(tCtx, dom.QuerySelector, dom.QuerySelectorParams{
				NodeID:   doc.Root.NodeID,
				Selector: selector,
			})
			if qErr != nil || qRes.NodeID == 0 {
				return qErr
			}
			depth := int64(0)
			desc, descErr := chromedp.Call(tCtx, dom.DescribeNode, dom.DescribeNodeParams{
				NodeID: qRes.NodeID,
				Depth:  &depth,
			})
			if descErr != nil || desc.Node == nil {
				return descErr
			}
			foundNode = true
			backendID = desc.Node.BackendNodeID
			attributes = desc.Node.Attributes
			return nil
		}))
	}
	if err != nil {
		if ctx.Err() != nil {
			return snapshot.Node{}, false, ctx.Err()
		}
		return snapshot.Node{}, false, nil
	}
	if !foundNode {
		return snapshot.Node{}, false, nil
	}
	// If both CSS and TestID were specified, verify the matched element carries the expected test_id.
	if strings.TrimSpace(loc.CSS) != "" && strings.TrimSpace(loc.TestID) != "" {
		if !cdpAttributesMatchTestID(attributes, strings.TrimSpace(loc.TestID)) {
			return snapshot.Node{}, false, nil
		}
	}

	if backendID != 0 {
		if node, ok := findNodeByBackendID(snap.Nodes, backendID); ok {
			if requireRef && strings.TrimSpace(node.Ref) == "" {
				return snapshot.Node{}, false, nil
			}
			if !nodeMatchesAccessibilityConstraints(node, loc, false) {
				return snapshot.Node{}, false, nil
			}
			return node, true, nil
		}
	}

	// Ref-less DOM-only match (e.g. `expect: {css: ".toast-banner"}` on a
	// non-interactive container element absent from interactive AX nodes).
	if !requireRef && !hasAccessibilityConstraints(loc) {
		return snapshot.Node{BackendNodeID: backendID}, true, nil
	}
	return snapshot.Node{}, false, nil
}

func cdpAttributesMatchTestID(attrs []string, want string) bool {
	for i := 0; i+1 < len(attrs); i += 2 {
		switch strings.ToLower(strings.TrimSpace(attrs[i])) {
		case "data-testid", "data-test", "data-test-id", "data-cy":
			if strings.TrimSpace(attrs[i+1]) == want {
				return true
			}
		}
	}
	return false
}

func findNodeByBackendID(nodes []snapshot.Node, id cdp.BackendNodeID) (snapshot.Node, bool) {
	for _, n := range nodes {
		if n.BackendNodeID == id {
			return n, true
		}
		if found, ok := findNodeByBackendID(n.Children, id); ok {
			return found, true
		}
	}
	return snapshot.Node{}, false
}

func matchSnapshotTree(nodes []snapshot.Node, loc loader.ReplayLocator, requireRef, exactCase bool) (snapshot.Node, bool) {
	preferField := loc.Label != "" && loc.Role == ""
	var fallback *snapshot.Node

	var walk func(list []snapshot.Node) (snapshot.Node, bool)
	walk = func(list []snapshot.Node) (snapshot.Node, bool) {
		for _, n := range list {
			if (!requireRef || n.Ref != "") && nodeMatchesAccessibilityConstraints(n, loc, exactCase) {
				if preferField && !isFieldRole(n.Role) {
					if fallback == nil {
						cp := n
						fallback = &cp
					}
				} else {
					return n, true
				}
			}
			if len(n.Children) > 0 {
				if found, ok := walk(n.Children); ok {
					return found, true
				}
			}
		}
		return snapshot.Node{}, false
	}

	if found, ok := walk(nodes); ok {
		return found, true
	}
	if fallback != nil {
		return *fallback, true
	}
	return snapshot.Node{}, false
}

func nodeMatchesAccessibilityConstraints(n snapshot.Node, loc loader.ReplayLocator, exactCase bool) bool {
	if loc.Role != "" && !rolesMatch(n.Role, loc.Role) {
		return false
	}
	if loc.Name != "" && !stringMatch(n.Name, loc.Name, exactCase) {
		return false
	}
	if loc.NameContains != "" && !strings.Contains(strings.ToLower(n.Name), strings.ToLower(strings.TrimSpace(loc.NameContains))) {
		return false
	}
	if loc.Label != "" && !stringMatch(n.Name, loc.Label, exactCase) {
		return false
	}
	if loc.Text != "" {
		if !nodeTextMatches(n, loc.Text, exactCase, false) {
			return false
		}
	}
	if loc.TextContains != "" {
		if !nodeTextMatches(n, loc.TextContains, false, true) {
			return false
		}
	}
	return true
}

func nodeTextMatches(n snapshot.Node, want string, exactCase, substr bool) bool {
	candidates := []string{n.Name}
	if !n.Sensitive && n.Value != "" {
		candidates = append(candidates, n.Value)
	}
	if desc := collectSubtreeText(n); desc != "" {
		candidates = append(candidates, desc)
	}
	wantTrim := strings.TrimSpace(want)
	wantLower := strings.ToLower(wantTrim)
	for _, cand := range candidates {
		if cand == "" {
			continue
		}
		if substr {
			if strings.Contains(strings.ToLower(cand), wantLower) {
				return true
			}
		} else if stringMatch(cand, wantTrim, exactCase) {
			return true
		}
	}
	return false
}

func collectSubtreeText(n snapshot.Node) string {
	if n.Sensitive {
		return ""
	}
	var parts []string
	var walk func(cur snapshot.Node)
	walk = func(cur snapshot.Node) {
		if cur.Sensitive {
			return
		}
		if s := strings.TrimSpace(cur.Name); s != "" {
			parts = append(parts, s)
		}
		if s := strings.TrimSpace(cur.Value); s != "" {
			parts = append(parts, s)
		}
		for _, ch := range cur.Children {
			walk(ch)
		}
	}
	walk(n)
	return strings.Join(parts, " ")
}

func stringMatch(got, want string, exactCase bool) bool {
	g := strings.TrimSpace(got)
	w := strings.TrimSpace(want)
	if exactCase {
		return g == w
	}
	return strings.EqualFold(g, w)
}

func rolesMatch(got, want string) bool {
	g := canonicalRole(got)
	w := canonicalRole(want)
	if g == w {
		return true
	}
	if w == "select" && (g == "combobox" || g == "listbox") {
		return true
	}
	if g == "select" && (w == "combobox" || w == "listbox") {
		return true
	}
	return false
}

func canonicalRole(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "a":
		return "link"
	case "textarea", "textfield", "textinput":
		return "textbox"
	case "pushbutton":
		return "button"
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func isFieldRole(role string) bool {
	switch canonicalRole(role) {
	case "textbox", "searchbox", "combobox", "listbox", "select", "input",
		"checkbox", "radio", "switch", "spinbutton", "slider":
		return true
	default:
		return false
	}
}

func isEmptyLocator(loc loader.ReplayLocator) bool {
	return strings.TrimSpace(loc.Role) == "" &&
		strings.TrimSpace(loc.Name) == "" &&
		strings.TrimSpace(loc.NameContains) == "" &&
		strings.TrimSpace(loc.CSS) == "" &&
		strings.TrimSpace(loc.Text) == "" &&
		strings.TrimSpace(loc.TextContains) == "" &&
		strings.TrimSpace(loc.TestID) == "" &&
		strings.TrimSpace(loc.Label) == ""
}

// --- Safe parameter templating ---

func extractSecretRef(raw string) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	if m := reSecretTemplate.FindStringSubmatch(trimmed); len(m) == 2 {
		return "secret:" + m[1], true
	}
	if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") {
		inner := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
		if m := reSecretTemplate.FindStringSubmatch(inner); len(m) == 2 {
			return "secret:" + m[1], true
		}
	}
	return "", false
}

// renderTemplate substitutes `{{ param }}` and safe pipe expressions (`truncate(N)`,
// `trim`, `lower`, `upper`, `default("...")`) without executing arbitrary code.
func renderTemplate(tpl string, params map[string]any) (string, error) {
	if !strings.Contains(tpl, "{{") && !strings.Contains(tpl, "}}") {
		return tpl, nil
	}
	// Ensure balanced delimiters with no stray unclosed braces.
	stripped := reTemplateExpr.ReplaceAllString(tpl, "")
	if strings.Contains(stripped, "{{") || strings.Contains(stripped, "}}") {
		return "", fmt.Errorf("%w: unbalanced template braces", ErrInvalidTemplate)
	}

	var renderErr error
	out := reTemplateExpr.ReplaceAllStringFunc(tpl, func(match string) string {
		if renderErr != nil {
			return ""
		}
		expr := strings.TrimSpace(match[2 : len(match)-2])
		if expr == "" {
			renderErr = fmt.Errorf("%w: empty placeholder", ErrInvalidTemplate)
			return ""
		}
		// Preserve daemon-side secret placeholder verbatim when embedded.
		if sr, isSec := extractSecretRef(expr); isSec {
			return "{{" + sr + "}}"
		}
		val, err := evalTemplateExpr(expr, params)
		if err != nil {
			renderErr = err
			return ""
		}
		return val
	})
	if renderErr != nil {
		return "", renderErr
	}
	return out, nil
}

func evalTemplateExpr(expr string, params map[string]any) (string, error) {
	parts := strings.Split(expr, "|")
	key := strings.TrimSpace(parts[0])
	if !reParamPath.MatchString(key) {
		return "", fmt.Errorf("%w: invalid parameter name %q", ErrInvalidTemplate, key)
	}

	rawVal, found := lookupParam(params, key)
	strVal := ""
	if found && rawVal != nil {
		strVal = formatParamValue(rawVal)
	}

	hasDefault := false
	for _, rawFilter := range parts[1:] {
		f := strings.TrimSpace(rawFilter)
		switch {
		case f == "trim":
			strVal = strings.TrimSpace(strVal)
		case f == "lower":
			strVal = strings.ToLower(strVal)
		case f == "upper":
			strVal = strings.ToUpper(strVal)
		case reTruncateFilter.MatchString(f):
			m := reTruncateFilter.FindStringSubmatch(f)
			n, err := strconv.Atoi(m[1])
			if err != nil || n <= 0 {
				return "", fmt.Errorf("%w: invalid truncate length in %q", ErrInvalidTemplate, f)
			}
			strVal = truncateRunes(strVal, n)
		case reDefaultFilter.MatchString(f):
			m := reDefaultFilter.FindStringSubmatch(f)
			def := m[1]
			if def == "" {
				def = m[2]
			}
			hasDefault = true
			if !found || strVal == "" {
				strVal = def
			}
		default:
			return "", fmt.Errorf("%w: unsupported filter %q", ErrInvalidTemplate, f)
		}
	}

	if !found && !hasDefault {
		return "", fmt.Errorf("%w: %q", ErrMissingParameter, key)
	}
	return strVal, nil
}

func evalWhen(whenExpr string, params map[string]any) (bool, error) {
	trimmed := strings.TrimSpace(whenExpr)
	if trimmed == "" {
		return true, nil
	}
	negated := false
	switch {
	case strings.HasPrefix(trimmed, "!"):
		negated = true
		trimmed = strings.TrimSpace(trimmed[1:])
	case strings.HasPrefix(strings.ToLower(trimmed), "not "):
		negated = true
		trimmed = strings.TrimSpace(trimmed[4:])
	}

	var truthy bool
	if strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}") && strings.Count(trimmed, "{{") == 1 {
		inner := strings.TrimSpace(trimmed[2 : len(trimmed)-2])
		if !strings.Contains(inner, "|") {
			if !reParamPath.MatchString(inner) {
				return false, fmt.Errorf("%w: invalid when expression %q", ErrInvalidTemplate, whenExpr)
			}
			val, ok := lookupParam(params, inner)
			truthy = ok && isTruthy(val)
		} else {
			rendered, err := renderTemplateOptional(trimmed, params)
			if err != nil {
				return false, err
			}
			truthy = isTruthy(rendered)
		}
	} else {
		rendered, err := renderTemplateOptional(trimmed, params)
		if err != nil {
			return false, err
		}
		truthy = isTruthy(rendered)
	}

	if negated {
		return !truthy, nil
	}
	return truthy, nil
}

func renderTemplateOptional(tpl string, params map[string]any) (string, error) {
	if !strings.Contains(tpl, "{{") && !strings.Contains(tpl, "}}") {
		return tpl, nil
	}
	stripped := reTemplateExpr.ReplaceAllString(tpl, "")
	if strings.Contains(stripped, "{{") || strings.Contains(stripped, "}}") {
		return "", fmt.Errorf("%w: unbalanced template braces", ErrInvalidTemplate)
	}
	var renderErr error
	out := reTemplateExpr.ReplaceAllStringFunc(tpl, func(match string) string {
		if renderErr != nil {
			return ""
		}
		expr := strings.TrimSpace(match[2 : len(match)-2])
		val, err := evalTemplateExpr(expr, params)
		if err != nil {
			if errors.Is(err, ErrMissingParameter) {
				return ""
			}
			renderErr = err
			return ""
		}
		return val
	})
	return out, renderErr
}

func lookupParam(params map[string]any, key string) (any, bool) {
	if len(params) == 0 {
		return nil, false
	}
	if v, ok := params[key]; ok {
		return v, true
	}
	if !strings.Contains(key, ".") {
		return nil, false
	}
	var cur any = params
	for _, part := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		next, exists := m[part]
		if !exists {
			return nil, false
		}
		cur = next
	}
	return cur, true
}

func formatParamValue(v any) string {
	switch typed := v.(type) {
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case int:
		return strconv.Itoa(typed)
	case int64:
		return strconv.FormatInt(typed, 10)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case json.Number:
		return typed.String()
	default:
		b, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprint(typed)
		}
		return string(b)
	}
}

func isTruthy(v any) bool {
	if v == nil {
		return false
	}
	switch typed := v.(type) {
	case bool:
		return typed
	case string:
		s := strings.ToLower(strings.TrimSpace(typed))
		return s != "" && s != "false" && s != "0" && s != "null" && s != "none"
	case int:
		return typed != 0
	case int64:
		return typed != 0
	case float64:
		return typed != 0
	case []any:
		return len(typed) > 0
	case []string:
		return len(typed) > 0
	case map[string]any:
		return len(typed) > 0
	default:
		return true
	}
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func renderLocators(in []loader.ReplayLocator, params map[string]any) ([]loader.ReplayLocator, error) {
	out := make([]loader.ReplayLocator, len(in))
	for i, loc := range in {
		var err error
		if loc.Name, err = renderTemplate(loc.Name, params); err != nil {
			return nil, err
		}
		if loc.NameContains, err = renderTemplate(loc.NameContains, params); err != nil {
			return nil, err
		}
		if loc.Text, err = renderTemplate(loc.Text, params); err != nil {
			return nil, err
		}
		if loc.TextContains, err = renderTemplate(loc.TextContains, params); err != nil {
			return nil, err
		}
		if loc.Label, err = renderTemplate(loc.Label, params); err != nil {
			return nil, err
		}
		if loc.TestID, err = renderTemplate(loc.TestID, params); err != nil {
			return nil, err
		}
		if loc.CSS, err = renderTemplate(loc.CSS, params); err != nil {
			return nil, err
		}
		out[i] = loc
	}
	return out, nil
}

func renderExpect(exp loader.ReplayStepExpect, params map[string]any) (loader.ReplayStepExpect, error) {
	var err error
	if exp.Name, err = renderTemplate(exp.Name, params); err != nil {
		return loader.ReplayStepExpect{}, err
	}
	if exp.NameContains, err = renderTemplate(exp.NameContains, params); err != nil {
		return loader.ReplayStepExpect{}, err
	}
	if exp.Text, err = renderTemplate(exp.Text, params); err != nil {
		return loader.ReplayStepExpect{}, err
	}
	if exp.TextContains, err = renderTemplate(exp.TextContains, params); err != nil {
		return loader.ReplayStepExpect{}, err
	}
	if exp.CSS, err = renderTemplate(exp.CSS, params); err != nil {
		return loader.ReplayStepExpect{}, err
	}
	if exp.URLContains, err = renderTemplate(exp.URLContains, params); err != nil {
		return loader.ReplayStepExpect{}, err
	}
	return exp, nil
}

func validateUploadPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("%w: upload path is required", ports.ErrInvalidInput)
	}
	if strings.ContainsRune(trimmed, '\x00') {
		return "", fmt.Errorf("%w: upload path contains NUL byte", ports.ErrInvalidInput)
	}
	cleaned := path.Clean(strings.ReplaceAll(trimmed, "\\", "/"))
	for _, seg := range strings.Split(cleaned, "/") {
		if seg == ".." {
			return "", fmt.Errorf("%w: upload path must not traverse parent directories", ports.ErrInvalidInput)
		}
	}
	return trimmed, nil
}

// --- Secret scrubbing & classification helpers ---

func collectRunSecrets(params map[string]any, secretParams, runnerKnown, reqKnown []string) (map[string]struct{}, []string) {
	secretSet := make(map[string]struct{}, len(secretParams))
	for _, name := range secretParams {
		if k := strings.ToLower(strings.TrimSpace(name)); k != "" {
			secretSet[k] = struct{}{}
		}
	}
	values := make([]string, 0, len(runnerKnown)+len(reqKnown)+len(secretParams))
	addVal := func(v string) {
		if len(v) >= 4 {
			values = append(values, v)
		}
	}
	for _, s := range runnerKnown {
		addVal(s)
	}
	for _, s := range reqKnown {
		addVal(s)
	}
	var walkParams func(prefix string, m map[string]any)
	walkParams = func(prefix string, m map[string]any) {
		for k, v := range m {
			fullKey := k
			if prefix != "" {
				fullKey = prefix + "." + k
			}
			lowerKey := strings.ToLower(strings.TrimSpace(fullKey))
			_, explicit := secretSet[lowerKey]
			if !explicit {
				_, explicit = secretSet[strings.ToLower(strings.TrimSpace(k))]
			}
			isSens := explicit || reSensitiveKeyName.MatchString(fullKey)
			if isSens {
				secretSet[lowerKey] = struct{}{}
			}
			if sub, ok := v.(map[string]any); ok {
				walkParams(fullKey, sub)
				continue
			}
			if isSens && v != nil {
				addVal(formatParamValue(v))
			}
		}
	}
	walkParams("", params)
	return secretSet, values
}

func scrubReplayText(s string, scrubber ports.SecretScrubber, secretValues []string) string {
	if s == "" {
		return ""
	}
	out := s
	if scrubber != nil {
		out = scrubber.ScrubString(out)
	}
	out = telemetry.ScrubString(audit.RedactString(out), false)
	for _, sec := range secretValues {
		if len(sec) < 4 {
			continue
		}
		for _, variant := range secretVariants(sec) {
			if variant != "" {
				out = strings.ReplaceAll(out, variant, telemetry.RedactedPlaceholder)
			}
		}
	}
	return out
}

func secretVariants(sec string) []string {
	out := []string{
		sec,
		url.QueryEscape(sec),
		url.PathEscape(sec),
		base64.StdEncoding.EncodeToString([]byte(sec)),
		base64.RawStdEncoding.EncodeToString([]byte(sec)),
	}
	if jb, err := json.Marshal(sec); err == nil && len(jb) >= 2 {
		if esc := string(jb[1 : len(jb)-1]); esc != "" && esc != sec {
			out = append(out, esc)
		}
	}
	return out
}

func classifyApproveStepKind(skill *loader.Skill, idx int, step loader.ReplayStep) ports.ActionKind {
	best := ports.ActionKind("")
	if skill != nil && skill.Manifest != nil {
		for _, ak := range skill.Manifest.ActionKinds {
			k := ports.ActionKind(strings.TrimSpace(ak))
			if kinds.Valid(k) && actionKindRank(k) > actionKindRank(best) {
				best = k
			}
		}
	}
	// Also inspect the next step's button label (e.g., "Post", "Send", "Pay", "Delete")
	// so taught skills without manifest.json still classify high-impact approve steps accurately.
	if skill != nil && skill.Replay != nil && idx+1 < len(skill.Replay.Steps) {
		next := skill.Replay.Steps[idx+1]
		for _, loc := range next.Find {
			label := firstNonEmpty(loc.Name, loc.Text, loc.NameContains, loc.TextContains)
			if label == "" {
				continue
			}
			inferred := kinds.Classify(
				kinds.Call{Tool: actions.ToolBrowserClick},
				&kinds.PageInfo{URL: skill.Replay.StartURL, ButtonLabel: label},
			)
			if actionKindRank(inferred) > actionKindRank(best) {
				best = inferred
			}
		}
	}
	// Inspect only the static template text of step.Summary (never rendered param values).
	if staticSummary := strings.TrimSpace(reTemplateExpr.ReplaceAllString(step.Summary, "")); staticSummary != "" {
		inferred := kinds.Classify(
			kinds.Call{Tool: actions.ToolBrowserClick},
			&kinds.PageInfo{ButtonLabel: staticSummary},
		)
		if actionKindRank(inferred) > actionKindRank(best) {
			best = inferred
		}
	}
	if best == "" || best == ports.ActionKindRead {
		return ports.ActionKindChange
	}
	return best
}

func toolAndKindForStep(action loader.ReplayAction, matched snapshot.Node, target actions.Target) (string, ports.ActionKind) {
	toolName := actions.ToolBrowserClick
	fieldTargeted := false
	switch action {
	case loader.ReplayClick:
		toolName = actions.ToolBrowserClick
	case loader.ReplayType:
		toolName = actions.ToolBrowserType
		fieldTargeted = true
	case loader.ReplaySelect:
		toolName = actions.ToolBrowserSelect
		fieldTargeted = true
	case loader.ReplayUpload:
		toolName = actions.ToolBrowserUpload
	}
	refTarget := &snapshot.RefTarget{
		Ref:       matched.Ref,
		Role:      matched.Role,
		Name:      matched.Name,
		Sensitive: matched.Sensitive,
	}
	pageInfo := actions.BuildPageInfo(target.CurrentURL, refTarget, "", nil, fieldTargeted)
	call := ports.ToolCall{Name: toolName}
	ann := &ports.ToolAnnotations{ReadOnlyHint: false}
	return toolName, pageInfo.Classify(call, ann)
}

func actionKindRank(k ports.ActionKind) int {
	switch k {
	case ports.ActionKindPay:
		return 100
	case ports.ActionKindCredentialChange:
		return 95
	case ports.ActionKindDelete:
		return 90
	case ports.ActionKindSend:
		return 85
	case ports.ActionKindPublish:
		return 80
	case ports.ActionKindShare:
		return 75
	case ports.ActionKindAccountSetting:
		return 70
	case ports.ActionKindExec:
		return 50
	case ports.ActionKindChange:
		return 30
	case ports.ActionKindRead:
		return 10
	default:
		if k.AlwaysAsks() {
			return 65
		}
		return 0
	}
}

func isNonFallbackError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, actions.ErrPolicyDenied) ||
		errors.Is(err, actions.ErrApprovalDenied) ||
		errors.Is(err, audit.ErrAuditUnavailable) ||
		errors.Is(err, actions.ErrSiteBlocked) ||
		errors.Is(err, ports.ErrSiteBlocked) ||
		errors.Is(err, actions.ErrSecretResolverUnavailable) ||
		errors.Is(err, ports.ErrInvalidSecretRef) ||
		errors.Is(err, ports.ErrOriginNotAllowed) ||
		errors.Is(err, ports.ErrMissingAccount) ||
		errors.Is(err, ports.ErrNotFound) ||
		errors.Is(err, ports.ErrConflict) ||
		errors.Is(err, ports.ErrHostOfflineLocalOnly) ||
		errors.Is(err, ErrMissingParameter) ||
		errors.Is(err, ErrInvalidTemplate) ||
		errors.Is(err, ErrPolicyRequired) ||
		errors.Is(err, ErrForceAskGuidedRequired) ||
		errors.Is(err, ErrAuditRequired) ||
		errors.Is(err, ports.ErrInvalidInput)
}

func outcomeForError(err error) string {
	switch {
	case err == nil:
		return OutcomeFastOK
	case errors.Is(err, audit.ErrAuditUnavailable):
		return OutcomeAuditUnavailable
	case errors.Is(err, actions.ErrApprovalDenied):
		return OutcomeApprovalDenied
	case errors.Is(err, actions.ErrPolicyDenied), errors.Is(err, ErrPolicyRequired):
		return OutcomeDenied
	case errors.Is(err, actions.ErrSiteBlocked), errors.Is(err, ports.ErrSiteBlocked):
		return OutcomeSiteBlocked
	default:
		return OutcomeFailed
	}
}

func describeExpect(exp loader.ReplayStepExpect) string {
	var parts []string
	if exp.URLContains != "" {
		parts = append(parts, fmt.Sprintf("url_contains=%q", exp.URLContains))
	}
	if exp.Role != "" {
		parts = append(parts, fmt.Sprintf("role=%q", exp.Role))
	}
	if exp.Name != "" {
		parts = append(parts, fmt.Sprintf("name=%q", exp.Name))
	}
	if exp.NameContains != "" {
		parts = append(parts, fmt.Sprintf("name_contains=%q", exp.NameContains))
	}
	if exp.Text != "" {
		parts = append(parts, fmt.Sprintf("text=%q", exp.Text))
	}
	if exp.TextContains != "" {
		parts = append(parts, fmt.Sprintf("text_contains=%q", exp.TextContains))
	}
	if exp.CSS != "" {
		parts = append(parts, fmt.Sprintf("css=%q", exp.CSS))
	}
	if len(parts) == 0 {
		return "expectation"
	}
	return strings.Join(parts, ", ")
}

func (r *Runner) failRun(
	ctx context.Context,
	span trace.Span,
	req RunRequest,
	startedAt time.Time,
	records []StepRecord,
	err error,
) (*RunResult, error) {
	outcome := outcomeForError(err)
	skillName := ""
	skillDigest := ""
	if req.Skill != nil {
		skillName = req.Skill.Name
		skillDigest = req.Skill.Digest
	}
	span.RecordError(err)
	span.SetAttributes(attribute.String("teach.replay.outcome", outcome))
	span.SetStatus(codes.Error, outcome)
	r.emitLog(ctx, req.AccountID, req.BotID, req.RunID, skillName, ModeFast, outcome, len(records), "", 0, req.ForceAsk)
	return &RunResult{
		RunID:       req.RunID,
		SkillName:   skillName,
		SkillDigest: skillDigest,
		Mode:        ModeFast,
		Outcome:     outcome,
		Completed:   false,
		ForceAsk:    req.ForceAsk,
		ModelCalls:  0,
		Steps:       records,
		Duration:    r.clock.Now().UTC().Sub(startedAt),
	}, err
}

// --- Idempotency helpers ---

func hashRunRequest(req RunRequest, mode Mode) string {
	h := sha256.New()
	skillName := ""
	skillDigest := ""
	if req.Skill != nil {
		skillName = req.Skill.Name
		skillDigest = req.Skill.Digest
	}
	_, _ = fmt.Fprintf(h, "teach-replay\x00%s\x00%s\x00%s\x00%s\x00%s\x00%t\x00%t\n",
		mode, req.BotID, req.ConversationID, skillName, skillDigest, req.ForceAsk, req.SkipNavigate)
	if len(req.Params) > 0 {
		keys := make([]string, 0, len(req.Params))
		for k := range req.Params {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			raw, _ := json.Marshal(req.Params[k])
			_, _ = fmt.Fprintf(h, "p\x00%s\x00%s\n", k, string(raw))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (r *Runner) lookupIdem(acct, key, reqHash string) (RunResult, bool, bool) {
	r.idemMu.Lock()
	defer r.idemMu.Unlock()
	rec, ok := r.idemCache[idemKey{accountID: acct, key: key}]
	if !ok {
		return RunResult{}, false, false
	}
	if rec.reqHash != reqHash {
		return RunResult{}, false, true
	}
	return rec.result, true, false
}

func (r *Runner) storeIdem(acct, key, reqHash string, res RunResult) error {
	r.idemMu.Lock()
	defer r.idemMu.Unlock()
	k := idemKey{accountID: acct, key: key}
	if existing, exists := r.idemCache[k]; exists {
		if existing.reqHash != reqHash {
			return fmt.Errorf("%w: idempotency key reused with different replay request", ports.ErrConflict)
		}
		return nil
	}
	if len(r.idemOrder) >= maxIdemCached {
		evict := r.idemOrder[0]
		r.idemOrder = r.idemOrder[1:]
		delete(r.idemCache, evict)
	}
	r.idemOrder = append(r.idemOrder, k)
	r.idemCache[k] = idemEntry{reqHash: reqHash, result: *cloneRunResult(res)}
	return nil
}

func cloneRunResult(in RunResult) *RunResult {
	cp := in
	cp.Steps = slices.Clone(in.Steps)
	if in.GuidedResult != nil {
		gr := *in.GuidedResult
		cp.GuidedResult = &gr
	}
	return &cp
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	return maps.Clone(in)
}

func resolveTelemetry(providers *telemetry.Providers, logger *slog.Logger, tracer trace.Tracer) (*slog.Logger, trace.Tracer) {
	if logger == nil {
		if providers != nil && providers.Logger != nil {
			logger = providers.Logger
		} else {
			logger = telemetry.NewLogger(
				defaultServiceName,
				telemetry.WithLogOutput(io.Discard),
				telemetry.WithDisableOTelLogBridge(),
			)
		}
	}
	if tracer == nil {
		if providers != nil && providers.TracerProvider != nil {
			tracer = providers.TracerProvider.Tracer(tracerName)
		} else {
			tracer = otel.Tracer(tracerName)
		}
	}
	return logger, tracer
}

func (r *Runner) emitLog(
	ctx context.Context,
	accountID, botID, runID, skillName string,
	mode Mode,
	outcome string,
	stepsCompleted int,
	fallbackStepID string,
	modelCalls int,
	forceAsk bool,
) {
	if r.logger == nil {
		return
	}
	r.logger.InfoContext(
		ctx,
		LogEvent,
		slog.String("account_id", accountID),
		slog.String("bot_id", botID),
		slog.String("run_id", runID),
		slog.String("outcome", outcome),
		slog.String("skill_name", skillName),
		slog.String("mode", string(mode)),
		slog.Int("steps_completed", stepsCompleted),
		slog.String("fallback_step_id", fallbackStepID),
		slog.Int("model_calls", modelCalls),
		slog.Bool("force_ask", forceAsk),
	)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
