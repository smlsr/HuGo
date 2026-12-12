package replay

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/contextasm"
	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/snapshot"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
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

// BuildGuidedPrompt formats a deterministic, secret-scrubbed handoff message
// for the guided loop containing the skill playbook, completed steps, failure
// diagnostics, remaining step hints, and the untrusted-wrapped live snapshot.
func BuildGuidedPrompt(fc FallbackContext, scrub func(string) string) string {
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
	if pageBlock.Len() > 0 {
		b.WriteString("\n## Current Page State\n")
		b.WriteString(contextasm.WrapUntrusted("browser_snapshot", pageBlock.String()))
		b.WriteByte('\n')
	}

	b.WriteString("\nTake a fresh browser_snapshot if needed, adapt to any renamed or moved controls following SKILL.md, respect all approval boundaries, and complete the remaining steps.")
	return scrub(b.String())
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

func (r *Runner) runGuidedFallback(
	ctx context.Context,
	req RunRequest,
	fc FallbackContext,
	scrub func(string) string,
) (*FallbackResult, error) {
	if r.guided == nil {
		return nil, ErrGuidedUnavailable
	}
	prompt := BuildGuidedPrompt(fc, scrub)
	guidedRun := buildGuidedRun(req, prompt, true, fc.FailedStep.ID)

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

	execCtx := ports.WithAccount(ctx, guidedRun.AccountID)
	if req.ForceAsk {
		execCtx = WithForceAsk(execCtx)
	}

	loopRes, err := r.guided.Execute(execCtx, guidedRun)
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
		return nil, err
	}
	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if reqAcct := strings.TrimSpace(req.AccountID); reqAcct != "" && reqAcct != acct {
		return nil, ports.ErrNotFound
	}
	if req.Skill == nil {
		return nil, fmt.Errorf("%w: skill is required", ports.ErrInvalidInput)
	}
	if r.guided == nil {
		return nil, ErrGuidedUnavailable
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

	secretSet, secretValues := collectRunSecrets(req.Params, req.SecretParams, r.knownSecrets, req.KnownSecrets)
	scrub := func(s string) string {
		return scrubReplayText(s, r.scrubber, secretValues)
	}

	sanitizedParams := sanitizeParamsForFallback(req.Params, secretSet, scrub)
	prompt := BuildDirectGuidedPrompt(req.Skill, sanitizedParams, req.ForceAsk, scrub)
	guidedRun := buildGuidedRun(req, prompt, false, "")

	execCtx := ports.WithAccount(ctx, acct)
	if req.ForceAsk {
		execCtx = WithForceAsk(execCtx)
	}

	loopRes, execErr := r.guided.Execute(execCtx, guidedRun)
	fbRes := toFallbackResult(guidedRun.ID, loopRes, FallbackContext{
		SkillName:       req.Skill.Name,
		SkillDigest:     req.Skill.Digest,
		SanitizedParams: sanitizedParams,
		ForceAsk:        req.ForceAsk,
	}, scrub)

	if execErr != nil {
		outcome := outcomeForError(execErr)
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

	r.emitLog(execCtx, acct, botID, runID, req.Skill.Name, ModeGuided, OutcomeGuidedOK, 0, "", fbRes.ModelCalls, req.ForceAsk)
	return &RunResult{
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
	}, nil
}

func buildGuidedRun(req RunRequest, prompt string, isFallback bool, failedStepID string) *loop.Run {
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
	run.ConversationID = firstNonEmpty(run.ConversationID, req.ConversationID, "conv_"+req.RunID)
	if run.ID == "" {
		if isFallback {
			run.ID = boundedRunID(req.RunID, "_fb")
			if run.ParentRunID == "" {
				run.ParentRunID = req.RunID
			}
		} else {
			run.ID = req.RunID
		}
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
		Blocks: []ports.ContentBlock{ports.TextBlock(prompt)},
	})
	return &run
}

func boundedRunID(base, suffix string) string {
	const maxIDLen = 26
	trimmed := strings.TrimSpace(base)
	if len(trimmed)+len(suffix) <= maxIDLen {
		return trimmed + suffix
	}
	keep := max(maxIDLen-len(suffix), 1)
	return trimmed[:keep] + suffix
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

func sanitizeParamsForFallback(params map[string]any, secretSet map[string]struct{}, scrub func(string) string) map[string]string {
	if len(params) == 0 {
		return nil
	}
	out := make(map[string]string, len(params))
	for k, v := range params {
		lower := strings.ToLower(strings.TrimSpace(k))
		if _, isSec := secretSet[lower]; isSec || reSensitiveKeyName.MatchString(k) {
			out[k] = telemetry.RedactedPlaceholder
			continue
		}
		if v == nil {
			continue
		}
		formatted := formatParamValue(v)
		if sr, isSec := extractSecretRef(formatted); isSec {
			out[k] = "[" + sr + "]"
			continue
		}
		out[k] = scrub(formatted)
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
		} else if rendered, err := renderTemplate(cp.Value, params); err == nil {
			cp.Value = scrub(rendered)
		} else {
			cp.Value = scrub(cp.Value)
		}
	}
	if cp.Summary != "" {
		if rendered, err := renderTemplate(cp.Summary, params); err == nil {
			cp.Summary = scrub(rendered)
		} else {
			cp.Summary = scrub(cp.Summary)
		}
	}
	return cp
}

func referencesSecretParam(tpl string, secretSet map[string]struct{}) bool {
	if len(secretSet) == 0 || !strings.Contains(tpl, "{{") {
		return false
	}
	for _, m := range reTemplateExpr.FindAllStringSubmatch(tpl, -1) {
		if len(m) < 2 {
			continue
		}
		head := strings.TrimSpace(strings.Split(m[1], "|")[0])
		if _, isSec := secretSet[strings.ToLower(head)]; isSec || reSensitiveKeyName.MatchString(head) {
			return true
		}
	}
	return false
}
