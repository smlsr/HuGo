package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	corestore "github.com/hugo-ai/hugo/internal/store/core"
	"github.com/hugo-ai/hugo/internal/telemetry"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// GuidedExecutor runs the model-driven agent loop when fast replay falls back
// due to a missing target or failed expectation, or when a skill runs directly
// in guided mode. *loop.Runner implements GuidedExecutor directly.
type GuidedExecutor interface {
	Execute(ctx context.Context, run *loop.Run) (*loop.RunResult, error)
}

var _ GuidedExecutor = (*loop.Runner)(nil)

// ForceAskGuided marks a GuidedExecutor whose underlying loop.Runner and tool
// handlers are wired with ForceAskPolicy so testSkill approvals cannot be
// bypassed by allow_always rules.
type ForceAskGuided interface {
	GuidedExecutor
	EnforcesForceAsk() bool
}

type forceAskGuidedExecutor struct {
	inner GuidedExecutor
}

// NewForceAskGuidedExecutor wraps a GuidedExecutor whose underlying loop.Runner
// and browser actions are wired with NewForceAskPolicy / NewAlwaysForceAskPolicy.
func NewForceAskGuidedExecutor(exec GuidedExecutor) ForceAskGuided {
	if exec == nil {
		return nil
	}
	return &forceAskGuidedExecutor{inner: exec}
}

func (f *forceAskGuidedExecutor) Execute(ctx context.Context, run *loop.Run) (*loop.RunResult, error) {
	return f.inner.Execute(ctx, run)
}

func (f *forceAskGuidedExecutor) EnforcesForceAsk() bool { return f != nil && f.inner != nil }

// FallbackContext carries the complete, secret-scrubbed step context handed to
// the guided loop when fast replay cannot continue deterministically.
type FallbackContext struct {
	SkillName               string              `json:"skill_name"`
	SkillDescription        string              `json:"skill_description,omitempty"`
	SkillDigest             string              `json:"skill_digest,omitempty"`
	SkillBody               string              `json:"skill_body,omitempty"`
	StartURL                string              `json:"start_url,omitempty"`
	CurrentURL              string              `json:"current_url,omitempty"`
	CurrentTitle            string              `json:"current_title,omitempty"`
	CurrentSnapshot         string              `json:"current_snapshot,omitempty"`
	FailedStepIndex         int                 `json:"failed_step_index"`
	FailedStep              loader.ReplayStep   `json:"failed_step"`
	Reason                  FallbackReason      `json:"reason"`
	ReasonDetail            string              `json:"reason_detail,omitempty"`
	DispatchedBeforeFailure bool                `json:"dispatched_before_failure,omitempty"`
	CompletedSteps          []StepRecord        `json:"completed_steps,omitempty"`
	RemainingSteps          []loader.ReplayStep `json:"remaining_steps,omitempty"`
	SanitizedParams         map[string]string   `json:"sanitized_params,omitempty"`
	ForceAsk                bool                `json:"force_ask,omitempty"`
	Tainted                 bool                `json:"tainted"`
}

// FallbackResult captures the outcome of a guided loop handoff.
type FallbackResult struct {
	RunID      string           `json:"run_id"`
	Status     loop.RunStatus   `json:"status"`
	ModelCalls int              `json:"model_calls"`
	Usage      ports.TokenUsage `json:"usage,omitempty"`
	FinalText  string           `json:"final_text,omitempty"`
	ErrorCode  string           `json:"error_code,omitempty"`
	Context    FallbackContext  `json:"context"`
}

func buildGuidedPromptParts(fc FallbackContext, scrub func(string) string) (trusted string, untrustedPage string) {
	if scrub == nil {
		scrub = func(s string) string { return s }
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Fast replay of skill %q fell back to guided mode at step %d (%s).\n", fc.SkillName, fc.FailedStepIndex+1, fc.FailedStep.ID)
	fmt.Fprintf(&b, "Failure reason: %s", fc.Reason)
	if detail := strings.TrimSpace(scrub(fc.ReasonDetail)); detail != "" {
		fmt.Fprintf(&b, " (%s)", detail)
	}
	b.WriteString("\n")
	if fc.DispatchedBeforeFailure && fc.FailedStep.NoRetry {
		fmt.Fprintf(&b, "CRITICAL: Step %q has no_retry=true and was ALREADY dispatched. Do NOT click or retry that action again; only verify the page state and finish any remaining non-retried steps.\n", fc.FailedStep.ID)
	}
	if fc.ForceAsk {
		b.WriteString("Test run mode is active: every side effect requires explicit human approval.\n")
	}

	if body := strings.TrimSpace(scrub(fc.SkillBody)); body != "" {
		b.WriteString("\n## Skill Instructions (SKILL.md)\n")
		b.WriteString(body)
		b.WriteString("\n")
	}

	if len(fc.SanitizedParams) > 0 {
		b.WriteString("\n## Parameters\n")
		keys := make([]string, 0, len(fc.SanitizedParams))
		for k := range fc.SanitizedParams {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "- %s: %s\n", k, scrub(fc.SanitizedParams[k]))
		}
	}

	if len(fc.CompletedSteps) > 0 {
		b.WriteString("\n## Already Completed Steps (do NOT repeat)\n")
		for _, st := range fc.CompletedSteps {
			fmt.Fprintf(&b, "- [%d] %s (%s): %s\n", st.Index+1, st.StepID, st.Action, st.Outcome)
		}
	}

	b.WriteString("\n## Failed Step Context\n")
	if rawStep, err := json.Marshal(fc.FailedStep); err == nil {
		b.WriteString(scrub(string(rawStep)))
		b.WriteByte('\n')
	}

	if len(fc.RemainingSteps) > 0 {
		b.WriteString("\n## Remaining Replay Steps (hints)\n")
		for i, st := range fc.RemainingSteps {
			rawStep, err := json.Marshal(st)
			if err != nil {
				continue
			}
			fmt.Fprintf(&b, "%d. %s\n", i+1, scrub(string(rawStep)))
		}
	}

	b.WriteString("\nTake a fresh browser_snapshot if needed, adapt to any renamed or moved controls following SKILL.md, respect all approval boundaries, and complete the remaining steps.")

	var pageBlock strings.Builder
	if fc.CurrentURL != "" {
		fmt.Fprintf(&pageBlock, "Current URL: %s\n", scrub(fc.CurrentURL))
	}
	if fc.CurrentTitle != "" {
		fmt.Fprintf(&pageBlock, "Current Title: %s\n", scrub(fc.CurrentTitle))
	}
	if fc.CurrentSnapshot != "" {
		pageBlock.WriteString(scrub(fc.CurrentSnapshot))
	}

	return scrub(b.String()), scrub(pageBlock.String())
}

// BuildGuidedPrompt formats a deterministic, secret-scrubbed handoff message
// for the guided loop containing the skill playbook, completed steps, failure
// diagnostics, remaining step hints, and the untrusted-wrapped live snapshot.
func BuildGuidedPrompt(fc FallbackContext, scrub func(string) string) string {
	trusted, untrustedPage := buildGuidedPromptParts(fc, scrub)
	if untrustedPage == "" {
		return trusted
	}
	return trusted + "\n\n## Current Page State\n" + contextasm.WrapUntrusted("browser_snapshot", untrustedPage)
}

// BuildDirectGuidedPrompt formats a guided prompt for running a skill directly
// without fast replay (for example, testSkill on a SKILL.md-only skill).
func BuildDirectGuidedPrompt(skill *loader.Skill, sanitizedParams map[string]string, forceAsk bool, scrub func(string) string) string {
	if scrub == nil {
		scrub = func(s string) string { return s }
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Run skill %q in guided mode following its SKILL.md instructions.\n", skill.Name)
	if forceAsk {
		b.WriteString("Test run mode is active: every side effect requires explicit human approval.\n")
	}
	if body := strings.TrimSpace(scrub(skill.Body())); body != "" {
		b.WriteString("\n## Skill Instructions (SKILL.md)\n")
		b.WriteString(body)
		b.WriteString("\n")
	}
	if len(sanitizedParams) > 0 {
		b.WriteString("\n## Parameters\n")
		keys := make([]string, 0, len(sanitizedParams))
		for k := range sanitizedParams {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "- %s: %s\n", k, scrub(sanitizedParams[k]))
		}
	}
	return scrub(b.String())
}

type guidedSkillCtxKey struct{}

// withGuidedSkillContext marks ctx as executing inside a guided skill run or
// guided fallback so re-entrant skill_use calls return guided instructions
// instead of recursively re-entering fast replay from step 1.
func withGuidedSkillContext(ctx context.Context, skillName string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(skillName)
	var stack []string
	if prev, ok := ctx.Value(guidedSkillCtxKey{}).([]string); ok && len(prev) > 0 {
		stack = make([]string, len(prev), len(prev)+1)
		copy(stack, prev)
	}
	if trimmed != "" {
		stack = append(stack, trimmed)
	}
	return context.WithValue(ctx, guidedSkillCtxKey{}, stack)
}

func inGuidedSkillContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	_, ok := ctx.Value(guidedSkillCtxKey{}).([]string)
	return ok
}

func inGuidedSkill(ctx context.Context, skillName string) bool {
	if ctx == nil {
		return false
	}
	stack, ok := ctx.Value(guidedSkillCtxKey{}).([]string)
	if !ok {
		return false
	}
	want := strings.TrimSpace(skillName)
	if want == "" {
		return true
	}
	for _, active := range stack {
		if strings.EqualFold(strings.TrimSpace(active), want) {
			return true
		}
	}
	return false
}

func (r *Runner) selectGuidedExecutor(forceAsk bool) (GuidedExecutor, error) {
	if !forceAsk {
		if r.guided == nil {
			return nil, ErrGuidedUnavailable
		}
		return r.guided, nil
	}
	if r.guidedForceAsk != nil {
		return r.guidedForceAsk, nil
	}
	if r.guided == nil {
		return nil, ErrGuidedUnavailable
	}
	if r.guidedUsesForceAsk {
		return r.guided, nil
	}
	if fg, ok := r.guided.(ForceAskGuided); ok && fg.EnforcesForceAsk() {
		return r.guided, nil
	}
	return nil, ErrForceAskGuidedRequired
}

func (r *Runner) runGuidedFallback(
	ctx context.Context,
	req RunRequest,
	fc FallbackContext,
	scrub func(string) string,
) (*FallbackResult, error) {
	exec, err := r.selectGuidedExecutor(req.ForceAsk)
	if err != nil {
		return nil, err
	}
	trustedPrompt, untrustedPage := buildGuidedPromptParts(fc, scrub)
	if untrustedPage == "" {
		untrustedPage = "Browser page state was read during fast replay."
	}
	blocks := []ports.ContentBlock{
		ports.TextBlock(trustedPrompt),
		{
			Kind:      ports.BlockKindText,
			Text:      "## Current Page State\n" + untrustedPage,
			Untrusted: true,
			Source:    string(taint.SourceBrowser),
		},
	}
	guidedRun := buildGuidedRun(req, blocks, true, fc.FailedStep.ID)

	if r.taintTracker != nil && strings.TrimSpace(guidedRun.ID) != "" {
		_, _ = r.taintTracker.RecordToolResult(ctx, taint.ToolObservation{
			AccountID: guidedRun.AccountID,
			BotID:     guidedRun.BotID,
			RunID:     guidedRun.ID,
			ToolName:  snapshot.ToolNameSnapshot,
			Source:    taint.SourceBrowser,
			Untrusted: true,
		})
	}

	execCtx := withGuidedSkillContext(ports.WithAccount(ctx, guidedRun.AccountID), req.Skill.Name)
	if req.ForceAsk {
		execCtx = WithForceAsk(execCtx)
	}

	loopRes, err := exec.Execute(execCtx, guidedRun)
	fbRes := toFallbackResult(guidedRun.ID, loopRes, fc, scrub)
	if err != nil {
		return fbRes, err
	}
	if loopRes == nil {
		return fbRes, fmt.Errorf("teach replay: guided fallback returned empty result")
	}
	if loopRes.Status != loop.StatusDone {
		return fbRes, fmt.Errorf("teach replay: guided fallback ended with status %s (%s)", loopRes.Status, loopRes.ErrorCode)
	}
	return fbRes, nil
}

// RunGuided executes req.Skill directly via the guided loop (used by testSkill
// when a skill has no replay.yaml or when ModeGuided is explicitly requested).
func (r *Runner) RunGuided(ctx context.Context, req RunRequest) (*RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	startedAt := r.clock.Now().UTC()
	ctx, span := r.tracer.Start(ctx, "teach.replay.guided")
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
		return nil, ports.ErrNotFound
	}
	if req.Skill == nil {
		return nil, fmt.Errorf("%w: skill is required", ports.ErrInvalidInput)
	}
	exec, execSelErr := r.selectGuidedExecutor(req.ForceAsk)
	if execSelErr != nil {
		span.RecordError(execSelErr)
		span.SetStatus(codes.Error, outcomeForError(execSelErr))
		return nil, execSelErr
	}

	botID := firstNonEmpty(req.BotID, req.Target.BotID)
	runID := firstNonEmpty(req.RunID, req.Target.RunID)
	if botID == "" || runID == "" {
		return nil, fmt.Errorf("%w: bot_id and run_id are required", ports.ErrInvalidInput)
	}
	req.AccountID = acct
	req.BotID = botID
	req.ConversationID = firstNonEmpty(req.ConversationID, req.Target.ConversationID)
	req.RunID = runID
	req.Origin = firstNonEmpty(req.Origin, req.Target.Origin, "user")

	idem := strings.TrimSpace(req.IdempotencyKey)
	var reqHash string
	if idem != "" {
		reqHash = hashRunRequest(req, ModeGuided)
		if cached, hit, conflict := r.lookupIdem(acct, idem, reqHash); conflict {
			span.SetStatus(codes.Error, "conflict")
			r.emitLog(ctx, acct, botID, runID, req.Skill.Name, ModeGuided, "conflict", 0, "", 0, req.ForceAsk)
			return nil, fmt.Errorf("%w: idempotency key reused with different guided replay request", ports.ErrConflict)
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

	sanitizedParams := sanitizeParamsForFallback(req.Params, secretSet, scrub)
	prompt := BuildDirectGuidedPrompt(req.Skill, sanitizedParams, req.ForceAsk, scrub)
	guidedRun := buildGuidedRun(req, []ports.ContentBlock{ports.TextBlock(prompt)}, false, "")

	execCtx := withGuidedSkillContext(ports.WithAccount(ctx, acct), req.Skill.Name)
	if req.ForceAsk {
		execCtx = WithForceAsk(execCtx)
	}

	loopRes, execErr := exec.Execute(execCtx, guidedRun)
	fbRes := toFallbackResult(guidedRun.ID, loopRes, FallbackContext{
		SkillName:       req.Skill.Name,
		SkillDigest:     req.Skill.Digest,
		SanitizedParams: sanitizedParams,
		ForceAsk:        req.ForceAsk,
	}, scrub)

	if execErr != nil {
		outcome := outcomeForError(execErr)
		span.RecordError(execErr)
		span.SetStatus(codes.Error, outcome)
		r.emitLog(execCtx, acct, botID, runID, req.Skill.Name, ModeGuided, outcome, 0, "", fbRes.ModelCalls, req.ForceAsk)
		return &RunResult{
			RunID:        runID,
			SkillName:    req.Skill.Name,
			SkillDigest:  req.Skill.Digest,
			Mode:         ModeGuided,
			Outcome:      outcome,
			Completed:    false,
			ForceAsk:     req.ForceAsk,
			ModelCalls:   fbRes.ModelCalls,
			GuidedResult: fbRes,
			Duration:     r.clock.Now().UTC().Sub(startedAt),
		}, execErr
	}
	if loopRes == nil || loopRes.Status != loop.StatusDone {
		status := loop.StatusFailed
		code := ""
		if loopRes != nil {
			status = loopRes.Status
			code = loopRes.ErrorCode
		}
		err := fmt.Errorf("teach replay: guided run ended with status %s (%s)", status, code)
		span.RecordError(err)
		span.SetStatus(codes.Error, OutcomeFailed)
		r.emitLog(execCtx, acct, botID, runID, req.Skill.Name, ModeGuided, OutcomeFailed, 0, "", fbRes.ModelCalls, req.ForceAsk)
		return &RunResult{
			RunID:        runID,
			SkillName:    req.Skill.Name,
			SkillDigest:  req.Skill.Digest,
			Mode:         ModeGuided,
			Outcome:      OutcomeFailed,
			Completed:    false,
			ForceAsk:     req.ForceAsk,
			ModelCalls:   fbRes.ModelCalls,
			GuidedResult: fbRes,
			Duration:     r.clock.Now().UTC().Sub(startedAt),
		}, err
	}

	res := &RunResult{
		RunID:        runID,
		SkillName:    req.Skill.Name,
		SkillDigest:  req.Skill.Digest,
		Mode:         ModeGuided,
		Outcome:      OutcomeGuidedOK,
		Completed:    true,
		ForceAsk:     req.ForceAsk,
		ModelCalls:   fbRes.ModelCalls,
		GuidedResult: fbRes,
		FinalText:    fbRes.FinalText,
		Usage:        fbRes.Usage,
		Duration:     r.clock.Now().UTC().Sub(startedAt),
	}
	if idem != "" {
		if err := r.storeIdem(acct, idem, reqHash, *res); err != nil {
			return nil, err
		}
	}
	span.SetStatus(codes.Ok, OutcomeGuidedOK)
	r.emitLog(execCtx, acct, botID, runID, req.Skill.Name, ModeGuided, OutcomeGuidedOK, 0, "", fbRes.ModelCalls, req.ForceAsk)
	return res, nil
}

func buildGuidedRun(req RunRequest, blocks []ports.ContentBlock, isFallback bool, failedStepID string) *loop.Run {
	var run loop.Run
	if req.GuidedTemplate != nil {
		run = *req.GuidedTemplate
		run.History = slices.Clone(req.GuidedTemplate.History)
		run.Skills = slices.Clone(req.GuidedTemplate.Skills)
		run.ExtraTools = slices.Clone(req.GuidedTemplate.ExtraTools)
		run.RecentToolNames = slices.Clone(req.GuidedTemplate.RecentToolNames)
		run.Secrets = slices.Clone(req.GuidedTemplate.Secrets)
		run.Metadata = cloneStringMap(req.GuidedTemplate.Metadata)
	}

	run.AccountID = req.AccountID
	run.BotID = firstNonEmpty(run.BotID, req.BotID)
	run.ConversationID = firstNonEmpty(run.ConversationID, req.ConversationID)
	if run.ConversationID == "" {
		run.ConversationID = corestore.NewULID()
	}

	parentRunID := strings.TrimSpace(firstNonEmpty(req.RunID, req.Target.RunID))
	if strings.TrimSpace(run.ID) == "" {
		if parentRunID != "" {
			// Preserve the persisted parent run's 26-char RunID so approvals.run_id
			// foreign-key constraints and audit/taint correlation stay anchored to
			// the real runs row without truncating or synthesizing a detached ID.
			run.ID = parentRunID
		} else {
			run.ID = corestore.NewULID()
		}
	} else if isFallback && parentRunID != "" && run.ID != parentRunID && run.ParentRunID == "" {
		run.ParentRunID = parentRunID
	}
	run.Origin = firstNonEmpty(run.Origin, req.Origin, "user")

	if req.ForceAsk {
		run.PolicyMode = ports.PolicyModeAsk
	} else if run.PolicyMode == "" {
		run.PolicyMode = firstNonEmptyPolicyMode(req.Target.Mode, ports.PolicyModeAsk)
	}

	if run.Metadata == nil {
		run.Metadata = make(map[string]string, 4)
	}
	run.Metadata["skill_name"] = req.Skill.Name
	if req.Skill.Digest != "" {
		run.Metadata["skill_digest"] = req.Skill.Digest
	}
	if isFallback {
		run.Metadata["replay_fallback"] = "true"
		if failedStepID != "" {
			run.Metadata["fallback_step_id"] = failedStepID
		}
	}
	if req.ForceAsk {
		run.Metadata["test_skill"] = "true"
	}

	run.History = append(run.History, ports.Message{
		Role:   ports.RoleUser,
		Blocks: blocks,
	})
	return &run
}

func firstNonEmptyPolicyMode(modes ...ports.PolicyMode) ports.PolicyMode {
	for _, m := range modes {
		if m != "" {
			return m
		}
	}
	return ports.PolicyModeAsk
}

func toFallbackResult(runID string, loopRes *loop.RunResult, fc FallbackContext, scrub func(string) string) *FallbackResult {
	res := &FallbackResult{
		RunID:   runID,
		Context: fc,
	}
	if loopRes == nil {
		return res
	}
	res.Status = loopRes.Status
	res.ModelCalls = loopRes.Steps
	res.Usage = loopRes.Usage
	res.ErrorCode = loopRes.ErrorCode
	if loopRes.FinalMessage != nil {
		res.FinalText = scrub(strings.TrimSpace(loopRes.FinalMessage.Text()))
	}
	return res
}

func fallbackModelCalls(res *FallbackResult) int {
	if res == nil {
		return 0
	}
	return res.ModelCalls
}

func completedStepRecords(in []StepRecord) []StepRecord {
	out := make([]StepRecord, 0, len(in))
	for _, st := range in {
		if st.Outcome == StepOK || st.Outcome == StepSkipped {
			out = append(out, st)
		}
	}
	return out
}

func isSecretParamKey(key string, secretSet map[string]struct{}) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if _, ok := secretSet[lower]; ok {
		return true
	}
	if reSensitiveKeyName.MatchString(trimmed) {
		return true
	}
	for _, part := range strings.Split(trimmed, ".") {
		pLower := strings.ToLower(strings.TrimSpace(part))
		if _, ok := secretSet[pLower]; ok {
			return true
		}
		if reSensitiveKeyName.MatchString(part) {
			return true
		}
	}
	return false
}

// redactSecretPlaceholders replaces any `{{ param | ... }}` placeholder referencing
// a secret parameter with [REDACTED] BEFORE template rendering or pipe filtering,
// ensuring short secrets (<4 chars) and pipe-transformed secrets (truncate/lower/upper)
// never leak into summaries or fallback prompts.
func redactSecretPlaceholders(tpl string, secretSet map[string]struct{}) string {
	if !strings.Contains(tpl, "{{") {
		return tpl
	}
	return reTemplateExpr.ReplaceAllStringFunc(tpl, func(match string) string {
		inner := strings.TrimSpace(match[2 : len(match)-2])
		if sr, isSec := extractSecretRef(inner); isSec {
			return "{{" + sr + "}}"
		}
		head := strings.TrimSpace(strings.Split(inner, "|")[0])
		if isSecretParamKey(head, secretSet) {
			return telemetry.RedactedPlaceholder
		}
		return match
	})
}

func redactParamsForDisplay(params map[string]any, secretSet map[string]struct{}, scrub func(string) string) map[string]any {
	if len(params) == 0 {
		return nil
	}
	return redactParamMap("", params, secretSet, scrub)
}

func redactParamMap(prefix string, params map[string]any, secretSet map[string]struct{}, scrub func(string) string) map[string]any {
	out := make(map[string]any, len(params))
	for k, v := range params {
		fullKey := k
		if prefix != "" {
			fullKey = prefix + "." + k
		}
		if isSecretParamKey(fullKey, secretSet) {
			out[k] = telemetry.RedactedPlaceholder
			continue
		}
		switch typed := v.(type) {
		case map[string]any:
			out[k] = redactParamMap(fullKey, typed, secretSet, scrub)
		case string:
			if sr, isSec := extractSecretRef(typed); isSec {
				out[k] = "[" + sr + "]"
			} else if scrub != nil {
				out[k] = scrub(typed)
			} else {
				out[k] = typed
			}
		default:
			out[k] = v
		}
	}
	return out
}

// renderRedactedTemplate safely renders tpl for human-visible summaries or
// fallback prompts: secret placeholders are replaced with [REDACTED] before
// pipe filters run, display params redact all secret values regardless of length,
// and scrub is applied to the final string.
func renderRedactedTemplate(tpl string, params map[string]any, secretSet map[string]struct{}, scrub func(string) string) (string, error) {
	safeTpl := redactSecretPlaceholders(tpl, secretSet)
	displayParams := redactParamsForDisplay(params, secretSet, scrub)
	rendered, err := renderTemplate(safeTpl, displayParams)
	if err != nil {
		return "", err
	}
	if scrub != nil {
		return scrub(rendered), nil
	}
	return rendered, nil
}

func sanitizeParamsForFallback(params map[string]any, secretSet map[string]struct{}, scrub func(string) string) map[string]string {
	if len(params) == 0 {
		return nil
	}
	display := redactParamsForDisplay(params, secretSet, scrub)
	out := make(map[string]string, len(display))
	for k, v := range display {
		if v == nil {
			continue
		}
		formatted := formatParamValue(v)
		if sr, isSec := extractSecretRef(formatted); isSec {
			out[k] = "[" + sr + "]"
			continue
		}
		if scrub != nil {
			out[k] = scrub(formatted)
		} else {
			out[k] = formatted
		}
	}
	return out
}

func sanitizeRemainingSteps(steps []loader.ReplayStep, params map[string]any, secretSet map[string]struct{}, scrub func(string) string) []loader.ReplayStep {
	if len(steps) == 0 {
		return nil
	}
	out := make([]loader.ReplayStep, len(steps))
	for i, st := range steps {
		out[i] = sanitizeStepForFallback(st, params, secretSet, scrub)
	}
	return out
}

func sanitizeStepForFallback(st loader.ReplayStep, params map[string]any, secretSet map[string]struct{}, scrub func(string) string) loader.ReplayStep {
	cp := st
	cp.Find = slices.Clone(st.Find)
	if st.Expect != nil {
		ex := *st.Expect
		ex.Name = scrub(ex.Name)
		ex.NameContains = scrub(ex.NameContains)
		ex.Text = scrub(ex.Text)
		ex.TextContains = scrub(ex.TextContains)
		ex.URLContains = scrub(ex.URLContains)
		cp.Expect = &ex
	}
	if cp.Value != "" {
		if sr, isSec := extractSecretRef(cp.Value); isSec {
			cp.Value = "{{" + sr + "}}"
		} else if referencesSecretParam(cp.Value, secretSet) {
			cp.Value = telemetry.RedactedPlaceholder
		} else if rendered, err := renderRedactedTemplate(cp.Value, params, secretSet, scrub); err == nil {
			cp.Value = rendered
		} else {
			cp.Value = scrub(redactSecretPlaceholders(cp.Value, secretSet))
		}
	}
	if cp.Summary != "" {
		if rendered, err := renderRedactedTemplate(cp.Summary, params, secretSet, scrub); err == nil {
			cp.Summary = rendered
		} else {
			cp.Summary = scrub(redactSecretPlaceholders(cp.Summary, secretSet))
		}
	}
	return cp
}

func referencesSecretParam(tpl string, secretSet map[string]struct{}) bool {
	if !strings.Contains(tpl, "{{") {
		return false
	}
	for _, m := range reTemplateExpr.FindAllStringSubmatch(tpl, -1) {
		if len(m) < 2 {
			continue
		}
		head := strings.TrimSpace(strings.Split(m[1], "|")[0])
		if isSecretParamKey(head, secretSet) {
			return true
		}
	}
	return false
}
