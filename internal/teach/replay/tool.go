package replay

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	"github.com/hugo-ai/hugo/internal/agent/loop"
	"github.com/hugo-ai/hugo/internal/browser/actions"
	"github.com/hugo-ai/hugo/internal/policy/taint"
	"github.com/hugo-ai/hugo/internal/skills/loader"
	"github.com/hugo-ai/hugo/pkg/ports"
)

// SkillUseToolName is the canonical `skill_use` tool name registered on loop.ToolRegistry.
const SkillUseToolName = loader.SkillUseToolName

var replaySkillUseInputSchema = json.RawMessage(`{"additionalProperties":false,"properties":{"mode":{"description":"Execution mode: auto (default: fast when replay.yaml and browser are available, else guided), fast, or guided.","enum":["auto","fast","guided"],"type":"string"},"name":{"description":"Exact name of the skill in the bot's skills index.","type":"string"},"params":{"additionalProperties":true,"description":"Optional parameter values substituted into replay.yaml templates (never pass plaintext secrets; use secret:<name> references).","type":"object"}},"required":["name"],"type":"object"}`)

// TargetResolver resolves the active browser Target for a `skill_use` tool call.
type TargetResolver func(ctx context.Context, tc loop.ToolContext) (actions.Target, error)

// GuidedTemplateResolver optionally supplies the base *loop.Run (Models, Soul,
// Secrets, Skills, etc.) used when a `skill_use` fast replay falls back to guided.
type GuidedTemplateResolver func(ctx context.Context, tc loop.ToolContext) (*loop.Run, error)

// ToolConfig wires `skill_use` (fast vs guided selection) and `TestSkill`.
type ToolConfig struct {
	// AccountID optionally binds this Toolset and its Index to one tenant.
	// When non-empty, cross-tenant SkillUse / TestSkill calls return ports.ErrNotFound.
	AccountID string
	// Index supplies loaded skills by name (required for RegisterSkillUseTool and SkillUse).
	Index *loader.Index
	// Runner executes fast replay, guided fallback, and testSkill runs (required for fast/test execution).
	Runner *Runner
	// ResolveTarget resolves the active browser actions.Target for fast replay tool calls.
	ResolveTarget TargetResolver
	// ResolveGuided optionally resolves the guided loop template when fast replay falls back.
	ResolveGuided GuidedTemplateResolver
	// Logger optionally overrides structured logging.
	Logger *slog.Logger
}

// SkillUseRequest invokes a skill by name or direct bundle, selecting fast or guided mode.
type SkillUseRequest struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	Origin         string
	Name           string
	Skill          *loader.Skill
	Mode           Mode
	Params         map[string]any
	SecretParams   []string
	KnownSecrets   []string
	Target         *actions.Target
	GuidedTemplate *loop.Run
	ForceAsk       bool
	SkipNavigate   bool
	IdempotencyKey string

	// resolveGuided is populated internally by SkillUseHandler so the guided
	// run template is resolved lazily only when ModeFast is selected.
	resolveGuided func(ctx context.Context) (*loop.Run, error)
}

// SkillUseResult captures the outcome of `skill_use` in either fast or guided mode.
type SkillUseResult struct {
	SkillName string            `json:"skill_name"`
	Digest    string            `json:"digest,omitempty"`
	Mode      Mode              `json:"mode"`
	Guided    *loader.UseResult `json:"guided,omitempty"`
	Replay    *RunResult        `json:"replay,omitempty"`
	Steps     []StepRecord      `json:"steps,omitempty"`
	Content   string            `json:"content"`
	Summary   string            `json:"summary"`
	Untrusted bool              `json:"untrusted,omitempty"`
}

// TestSkillRequest configures `testSkill` — running a skill once on the bot's
// computer with all side-effect approvals forced to `ask` (DESIGN §10.2).
type TestSkillRequest struct {
	AccountID      string
	BotID          string
	ConversationID string
	RunID          string
	Origin         string
	SkillName      string
	Skill          *loader.Skill
	Mode           Mode
	Params         map[string]any
	SecretParams   []string
	KnownSecrets   []string
	Target         actions.Target
	GuidedTemplate *loop.Run
	SkipNavigate   bool
	IdempotencyKey string
}

// Toolset exposes the replay-aware `skill_use` tool and `TestSkill` entrypoint.
type Toolset struct {
	accountID     string
	index         *loader.Index
	runner        *Runner
	resolveTarget TargetResolver
	resolveGuided GuidedTemplateResolver
	logger        *slog.Logger
}

// NewToolset constructs a Toolset from cfg.
func NewToolset(cfg ToolConfig) (*Toolset, error) {
	if cfg.Index == nil && cfg.Runner == nil {
		return nil, fmt.Errorf("%w: at least one of Index or Runner is required", ports.ErrInvalidInput)
	}
	return &Toolset{
		accountID:     strings.TrimSpace(cfg.AccountID),
		index:         cfg.Index,
		runner:        cfg.Runner,
		resolveTarget: cfg.ResolveTarget,
		resolveGuided: cfg.ResolveGuided,
		logger:        cfg.Logger,
	}, nil
}

// ChooseMode selects fast or guided execution for skill given requested mode
// and whether a browser target + Runner are available.
func (t *Toolset) ChooseMode(skill *loader.Skill, requested Mode, hasBrowser bool) (Mode, error) {
	if skill == nil {
		return "", fmt.Errorf("%w: skill is required", ports.ErrInvalidInput)
	}
	mode := Mode(strings.ToLower(strings.TrimSpace(string(requested))))
	if !mode.Valid() {
		return "", fmt.Errorf("%w: unsupported skill_use mode %q (valid: auto, fast, guided)", ports.ErrInvalidInput, requested)
	}
	switch mode {
	case ModeGuided:
		return ModeGuided, nil
	case ModeFast:
		if skill.Replay == nil || len(skill.Replay.Steps) == 0 {
			return "", ErrNoReplay
		}
		if t == nil || t.runner == nil {
			return "", fmt.Errorf("%w: replay runner is not configured", ports.ErrInvalidInput)
		}
		if !hasBrowser {
			return "", actions.ErrNoBrowserTarget
		}
		return ModeFast, nil
	default: // ModeAuto or ""
		if skill.Replay != nil && len(skill.Replay.Steps) > 0 && hasBrowser && t != nil && t.runner != nil {
			return ModeFast, nil
		}
		return ModeGuided, nil
	}
}

// SkillUse resolves the skill, chooses fast or guided execution, and either
// runs deterministic replay (with guided fallback) or returns the SKILL.md
// instructions for guided model execution.
func (t *Toolset) SkillUse(ctx context.Context, req SkillUseRequest) (*SkillUseResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if t != nil && t.accountID != "" && t.accountID != acct {
		return nil, ports.ErrNotFound
	}
	if reqAcct := strings.TrimSpace(req.AccountID); reqAcct != "" && reqAcct != acct {
		return nil, ports.ErrNotFound
	}
	if req.Target != nil {
		if tgtAcct := strings.TrimSpace(req.Target.AccountID); tgtAcct != "" && tgtAcct != acct {
			return nil, ports.ErrNotFound
		}
	}
	if req.GuidedTemplate != nil {
		if tplAcct := strings.TrimSpace(req.GuidedTemplate.AccountID); tplAcct != "" && tplAcct != acct {
			return nil, ports.ErrNotFound
		}
	}

	fromIndex := req.Skill == nil
	sk, err := t.resolveSkill(req.Skill, req.Name)
	if err != nil {
		return nil, err
	}

	var runTarget actions.Target
	hasBrowser := false
	if req.Target != nil {
		runTarget = backfillTargetIdentity(*req.Target, acct, req.BotID, req.ConversationID, req.RunID, req.Origin)
		hasBrowser = t.hasBrowserTarget(runTarget)
	} else if t != nil && t.runner != nil && t.runner.hasBrowserRouter {
		runTarget = backfillTargetIdentity(actions.Target{}, acct, req.BotID, req.ConversationID, req.RunID, req.Origin)
		hasBrowser = t.hasBrowserTarget(runTarget)
	}

	requested := Mode(strings.ToLower(strings.TrimSpace(string(req.Mode))))
	if !requested.Valid() {
		return nil, fmt.Errorf("%w: unsupported skill_use mode %q (valid: auto, fast, guided)", ports.ErrInvalidInput, req.Mode)
	}

	var chosen Mode
	if inGuidedSkillContext(ctx) && (requested == "" || requested == ModeAuto || (requested == ModeFast && inGuidedSkill(ctx, sk.Name))) {
		chosen = ModeGuided
	} else {
		chosen, err = t.ChooseMode(sk, req.Mode, hasBrowser)
		if err != nil {
			return nil, err
		}
	}

	if chosen == ModeGuided {
		useRes := buildUseResult(ctx, t.index, sk, fromIndex)
		content := formatGuidedSkillUse(useRes, sk.Replay)
		return &SkillUseResult{
			SkillName: sk.Name,
			Digest:    sk.Digest,
			Mode:      ModeGuided,
			Guided:    &useRes,
			Content:   content,
			Summary:   fmt.Sprintf("Loaded skill %s for guided execution (rev %d)", sk.Name, sk.Revision),
		}, nil
	}

	forceAsk := req.ForceAsk || IsForceAsk(ctx)
	runCtx := ports.WithAccount(ctx, acct)
	if forceAsk {
		runCtx = WithForceAsk(runCtx)
		runTarget.Mode = ports.PolicyModeAsk
	}
	runTarget.AccountID = acct

	scrub := t.scrubberForRequest(req.Params, req.SecretParams, req.KnownSecrets)

	guidedTpl := req.GuidedTemplate
	if guidedTpl == nil && req.resolveGuided != nil {
		tpl, tplErr := req.resolveGuided(runCtx)
		if tplErr != nil {
			return nil, wrapScrubbedError(tplErr, scrub(tplErr.Error()))
		}
		if tpl != nil {
			if tplAcct := strings.TrimSpace(tpl.AccountID); tplAcct != "" && tplAcct != acct {
				return nil, ports.ErrNotFound
			}
		}
		guidedTpl = tpl
	}

	runRes, err := t.runner.Run(runCtx, RunRequest{
		AccountID:      acct,
		BotID:          req.BotID,
		ConversationID: req.ConversationID,
		RunID:          req.RunID,
		Origin:         req.Origin,
		Skill:          sk,
		Target:         runTarget,
		Params:         req.Params,
		SecretParams:   req.SecretParams,
		KnownSecrets:   req.KnownSecrets,
		ForceAsk:       forceAsk,
		SkipNavigate:   req.SkipNavigate,
		GuidedTemplate: guidedTpl,
		IdempotencyKey: req.IdempotencyKey,
	})
	if err != nil {
		scrubbedErr := scrub(err.Error())
		steps := scrubStepRecords(runRes, scrub)
		retErr := wrapScrubbedError(err, scrubbedErr)
		return &SkillUseResult{
			SkillName: sk.Name,
			Digest:    sk.Digest,
			Mode:      ModeFast,
			Replay:    runRes,
			Steps:     steps,
			Content:   formatFailedFastSkillUse(sk.Name, runRes, steps, scrubbedErr, scrub),
			Summary:   fmt.Sprintf("Fast replay of %s failed", sk.Name),
			Untrusted: true,
		}, retErr
	}

	summary := fmt.Sprintf("Ran skill %s in fast mode (%d steps, %d model calls)", sk.Name, len(runRes.Steps), runRes.ModelCalls)
	if runRes.FellBack {
		summary = fmt.Sprintf("Ran skill %s (fell back to guided at %s, %d model calls)", sk.Name, runRes.FallbackStepID, runRes.ModelCalls)
	}
	return &SkillUseResult{
		SkillName: sk.Name,
		Digest:    sk.Digest,
		Mode:      ModeFast,
		Replay:    runRes,
		Steps:     scrubStepRecords(runRes, scrub),
		Content:   formatFastSkillUse(runRes),
		Summary:   summary,
		Untrusted: true,
	}, nil
}

// TestSkill runs a saved or draft skill once on the bot's computer with
// approvals unconditionally forced to `ask` (DESIGN §10.2). Every side effect
// still passes `policy.Decide` and writes its audit row before dispatch; hard
// blocks and `deny` rules are never downgraded to `ask`.
func (t *Toolset) TestSkill(ctx context.Context, req TestSkillRequest) (*RunResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if t == nil || t.runner == nil {
		return nil, fmt.Errorf("%w: replay runner is not configured", ports.ErrInvalidInput)
	}

	acct, err := ports.RequireAccount(ctx)
	if err != nil {
		return nil, err
	}
	if t.accountID != "" && t.accountID != acct {
		return nil, ports.ErrNotFound
	}
	if reqAcct := strings.TrimSpace(req.AccountID); reqAcct != "" && reqAcct != acct {
		return nil, ports.ErrNotFound
	}
	if tgtAcct := strings.TrimSpace(req.Target.AccountID); tgtAcct != "" && tgtAcct != acct {
		return nil, ports.ErrNotFound
	}
	if req.GuidedTemplate != nil {
		if tplAcct := strings.TrimSpace(req.GuidedTemplate.AccountID); tplAcct != "" && tplAcct != acct {
			return nil, ports.ErrNotFound
		}
	}

	sk, err := t.resolveSkill(req.Skill, req.SkillName)
	if err != nil {
		return nil, err
	}

	runTarget := backfillTargetIdentity(req.Target, acct, req.BotID, req.ConversationID, req.RunID, firstNonEmpty(req.Origin, "user"))
	hasBrowser := t.hasBrowserTarget(runTarget)

	req.AccountID = acct
	runTarget.AccountID = acct
	runTarget.Mode = ports.PolicyModeAsk

	runReq := RunRequest{
		AccountID:      acct,
		BotID:          req.BotID,
		ConversationID: req.ConversationID,
		RunID:          req.RunID,
		Origin:         firstNonEmpty(req.Origin, "user"),
		Skill:          sk,
		Target:         runTarget,
		Params:         req.Params,
		SecretParams:   req.SecretParams,
		KnownSecrets:   req.KnownSecrets,
		ForceAsk:       true,
		SkipNavigate:   req.SkipNavigate,
		GuidedTemplate: req.GuidedTemplate,
		IdempotencyKey: req.IdempotencyKey,
	}

	chosen, err := t.ChooseMode(sk, req.Mode, hasBrowser)
	if err != nil {
		return nil, err
	}

	testCtx := WithForceAsk(ports.WithAccount(ctx, acct))
	if chosen == ModeFast {
		return t.runner.Run(testCtx, runReq)
	}
	return t.runner.RunGuided(testCtx, runReq)
}

// SkillUseToolSpec returns the canonical ports.ToolSpec for replay-aware `skill_use`.
func SkillUseToolSpec() ports.ToolSpec {
	return ports.ToolSpec{
		Name:        SkillUseToolName,
		Description: "Use an available skill by exact name. Chooses fast deterministic replay when replay.yaml and a browser session are available (falling back to guided mode on page changes), or loads SKILL.md for guided execution.",
		InputSchema: slices.Clone(replaySkillUseInputSchema),
	}
}

// SkillUseHandler returns a loop.ToolHandler implementing replay-aware `skill_use`.
func (t *Toolset) SkillUseHandler() loop.ToolHandler {
	return func(ctx context.Context, tc loop.ToolContext) (loop.ToolResult, error) {
		if ctx == nil {
			ctx = context.Background()
		}
		tcAcct := strings.TrimSpace(tc.AccountID)
		if ctxAcct, ok := ports.AccountFromContext(ctx); ok && strings.TrimSpace(ctxAcct) != "" {
			if tcAcct != "" && strings.TrimSpace(ctxAcct) != tcAcct {
				return loop.ToolResult{
					Content: "skill not found",
					IsError: true,
					Summary: "skill_use tenant mismatch",
				}, ports.ErrNotFound
			}
		} else if tcAcct != "" {
			ctx = ports.WithAccount(ctx, tcAcct)
		}

		var args struct {
			Name   string         `json:"name"`
			Mode   Mode           `json:"mode"`
			Params map[string]any `json:"params"`
		}
		trimmed := strings.TrimSpace(string(tc.Call.Arguments))
		if trimmed == "" || trimmed == "null" {
			return loop.ToolResult{
				Content: "invalid arguments: name is required",
				IsError: true,
				Summary: "skill_use missing name",
			}, fmt.Errorf("%w: skill name is required", ports.ErrInvalidInput)
		}
		dec := json.NewDecoder(bytes.NewReader([]byte(trimmed)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return loop.ToolResult{
				Content: fmt.Sprintf("invalid arguments: %v", err),
				IsError: true,
				Summary: "skill_use invalid arguments",
			}, fmt.Errorf("%w: decode skill_use arguments: %v", ports.ErrInvalidInput, err)
		}
		var extra any
		if err := dec.Decode(&extra); err != io.EOF {
			return loop.ToolResult{
				Content: "invalid arguments: unexpected trailing data",
				IsError: true,
				Summary: "skill_use invalid arguments",
			}, fmt.Errorf("%w: unexpected trailing data in skill_use arguments", ports.ErrInvalidInput)
		}

		scrub := t.scrubberForRequest(args.Params, nil, nil)

		ctxAcct, _ := ports.AccountFromContext(ctx)
		effectiveAcct := firstNonEmpty(tcAcct, ctxAcct)
		effectiveMode := Mode(strings.ToLower(strings.TrimSpace(string(args.Mode))))
		if !effectiveMode.Valid() {
			err := fmt.Errorf("%w: unsupported skill_use mode %q (valid: auto, fast, guided)", ports.ErrInvalidInput, args.Mode)
			return loop.ToolResult{
				Content: err.Error(),
				IsError: true,
				Summary: "skill_use invalid mode",
			}, err
		}

		var targetPtr *actions.Target
		if t.resolveTarget != nil && effectiveMode != ModeGuided {
			tgt, err := t.resolveTarget(ctx, tc)
			if err != nil {
				switch effectiveMode {
				case "", ModeAuto:
					effectiveMode = ModeGuided
				default:
					scrubbedErr := scrub(err.Error())
					return loop.ToolResult{
						Content: scrubbedErr,
						IsError: true,
						Summary: "skill_use failed to resolve browser target",
					}, wrapScrubbedError(err, scrubbedErr)
				}
			} else {
				resolved := backfillTargetIdentity(tgt, effectiveAcct, tc.BotID, tc.ConversationID, tc.RunID, tc.Origin)
				if tgtAcct := strings.TrimSpace(tgt.AccountID); tgtAcct != "" && effectiveAcct != "" && tgtAcct != effectiveAcct {
					return loop.ToolResult{
						Content: "skill not found",
						IsError: true,
						Summary: "skill_use tenant mismatch",
					}, ports.ErrNotFound
				}
				if t.hasBrowserTarget(resolved) {
					targetPtr = &resolved
				}
			}
		}

		var resolveGuidedFn func(context.Context) (*loop.Run, error)
		if t.resolveGuided != nil {
			resolveGuidedFn = func(rCtx context.Context) (*loop.Run, error) {
				return t.resolveGuided(rCtx, tc)
			}
		}

		res, err := t.SkillUse(ctx, SkillUseRequest{
			AccountID:      tc.AccountID,
			BotID:          tc.BotID,
			ConversationID: tc.ConversationID,
			RunID:          tc.RunID,
			Origin:         tc.Origin,
			Name:           args.Name,
			Mode:           effectiveMode,
			Params:         args.Params,
			Target:         targetPtr,
			ForceAsk:       IsForceAsk(ctx),
			resolveGuided:  resolveGuidedFn,
		})
		if err != nil {
			scrubbedErr := scrub(err.Error())
			content := scrubbedErr
			summary := fmt.Sprintf("skill_use(%s) failed", strings.TrimSpace(args.Name))
			untrusted := false
			if res != nil {
				content = res.Content
				summary = res.Summary
				untrusted = res.Untrusted
			}
			out := loop.ToolResult{
				Content:   content,
				IsError:   true,
				Untrusted: untrusted,
				Summary:   summary,
			}
			if untrusted {
				out.Source = string(taint.SourceBrowser)
			}
			return out, wrapScrubbedError(err, scrubbedErr)
		}

		meta := map[string]string{
			"skill_name": res.SkillName,
			"digest":     res.Digest,
			"mode":       string(res.Mode),
		}
		if res.Replay != nil {
			meta["outcome"] = res.Replay.Outcome
			meta["fell_back"] = strconv.FormatBool(res.Replay.FellBack)
			meta["model_calls"] = strconv.Itoa(res.Replay.ModelCalls)
		}
		out := loop.ToolResult{
			Content:   res.Content,
			Untrusted: res.Untrusted,
			Summary:   res.Summary,
			Metadata:  meta,
		}
		if res.Untrusted {
			out.Source = string(taint.SourceBrowser)
		}
		return out, nil
	}
}

// RegisterSkillUseTool registers (or replaces) `skill_use` on reg with ToolClassSkill.
// Individual browser actions and approve steps executed inside fast replay or guided
// fallback still pass through policy.Decide, approvals.Await, and pre-dispatch audit.
func (t *Toolset) RegisterSkillUseTool(reg *loop.ToolRegistry) error {
	if reg == nil {
		return fmt.Errorf("%w: tool registry is required", ports.ErrInvalidInput)
	}
	spec := SkillUseToolSpec()
	return reg.Replace(
		spec.Name,
		t.SkillUseHandler(),
		&ports.ToolAnnotations{ReadOnlyHint: true},
		loop.WithDescription(spec.Description),
		loop.WithInputSchema(spec.InputSchema),
		loop.WithClass(loop.ToolClassSkill),
		loop.WithActionKind(ports.ActionKindRead),
	)
}

func (t *Toolset) resolveSkill(direct *loader.Skill, name string) (*loader.Skill, error) {
	if direct != nil {
		return direct, nil
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: skill name is required", ports.ErrInvalidInput)
	}
	if t == nil || t.index == nil {
		return nil, fmt.Errorf("%w: %q", loader.ErrSkillNotFound, trimmed)
	}
	sk, ok := t.index.Get(trimmed)
	if !ok {
		return nil, fmt.Errorf("%w: %q", loader.ErrSkillNotFound, trimmed)
	}
	return sk, nil
}

func backfillTargetIdentity(tgt actions.Target, accountID, botID, conversationID, runID, origin string) actions.Target {
	tgt.AccountID = firstNonEmpty(tgt.AccountID, accountID)
	tgt.BotID = firstNonEmpty(tgt.BotID, botID)
	tgt.ConversationID = firstNonEmpty(tgt.ConversationID, conversationID)
	tgt.RunID = firstNonEmpty(tgt.RunID, runID)
	tgt.Origin = firstNonEmpty(tgt.Origin, origin)
	return tgt
}

func (t *Toolset) hasBrowserTarget(tgt actions.Target) bool {
	hasRouter := t != nil && t.runner != nil && t.runner.hasBrowserRouter
	return hasBrowserHandle(tgt, hasRouter)
}

func hasBrowserHandle(t actions.Target, hasBrowserRouter bool) bool {
	if t.BrowserSession != nil || t.CDPSession != nil || t.RouteDecision != nil {
		return true
	}
	if !hasBrowserRouter {
		return false
	}
	return t.PreferredBackend != "" ||
		strings.TrimSpace(t.BrowserID) != "" ||
		t.RoutingMode != "" ||
		strings.TrimSpace(t.Placement) != "" ||
		strings.TrimSpace(t.CurrentURL) != "" ||
		t.HostOnline != nil ||
		(strings.TrimSpace(t.AccountID) != "" && strings.TrimSpace(t.BotID) != "")
}

func buildUseResult(ctx context.Context, idx *loader.Index, sk *loader.Skill, fromIndex bool) loader.UseResult {
	if fromIndex && idx != nil {
		if res, err := idx.Use(ctx, sk.Name); err == nil {
			return res
		}
	}
	refs := make([]string, len(sk.References))
	for i, r := range sk.References {
		refs[i] = r.Path
	}
	var scripts []loader.ScriptSpec
	if sk.Manifest != nil && len(sk.Manifest.Scripts) > 0 {
		scripts = slices.Clone(sk.Manifest.Scripts)
	}
	return loader.UseResult{
		Name:        sk.Name,
		Description: sk.Description,
		Source:      sk.Source,
		Scope:       sk.Scope,
		Revision:    sk.Revision,
		Digest:      sk.Digest,
		Body:        sk.Body(),
		References:  refs,
		Scripts:     scripts,
		HasReplay:   sk.Replay != nil,
	}
}

func (t *Toolset) scrubberForRequest(params map[string]any, secretParams, knownSecrets []string) func(string) string {
	var scrubber ports.SecretScrubber
	var runnerKnown []string
	if t != nil && t.runner != nil {
		scrubber = t.runner.scrubber
		runnerKnown = t.runner.knownSecrets
	}
	_, secretValues := collectRunSecrets(params, secretParams, runnerKnown, knownSecrets)
	return func(s string) string {
		return scrubReplayText(s, scrubber, secretValues)
	}
}

type scrubbedError struct {
	msg   string
	cause error
}

func (e *scrubbedError) Error() string { return e.msg }
func (e *scrubbedError) Unwrap() error { return e.cause }

func wrapScrubbedError(err error, scrubbedMsg string) error {
	if err == nil || scrubbedMsg == err.Error() {
		return err
	}
	return &scrubbedError{msg: scrubbedMsg, cause: err}
}

func scrubStepRecords(runRes *RunResult, scrub func(string) string) []StepRecord {
	if runRes == nil || len(runRes.Steps) == 0 {
		return nil
	}
	out := make([]StepRecord, len(runRes.Steps))
	for i, st := range runRes.Steps {
		cp := st
		if scrub != nil && cp.Summary != "" {
			cp.Summary = scrub(cp.Summary)
		}
		out[i] = cp
	}
	return out
}

func formatFailedFastSkillUse(skillName string, res *RunResult, steps []StepRecord, scrubbedErr string, scrub func(string) string) string {
	var sb strings.Builder
	outcome := OutcomeFailed
	if res != nil && strings.TrimSpace(res.Outcome) != "" {
		outcome = res.Outcome
	}
	fmt.Fprintf(&sb, "# Skill: %s (mode: fast, outcome: %s)\n", skillName, outcome)
	fmt.Fprintf(&sb, "Error: %s\n", scrubbedErr)
	if res != nil && res.FellBack {
		reason := string(res.FallbackReason)
		if scrub != nil {
			reason = scrub(reason)
		}
		fmt.Fprintf(&sb, "Fallback: step %q (%s)\n", res.FallbackStepID, reason)
	}
	if len(steps) > 0 {
		sb.WriteString("\n## Steps Already Processed\n")
		var noRetryDispatched []string
		for _, st := range steps {
			fmt.Fprintf(&sb, "- %s (%s): %s", st.StepID, st.Action, st.Outcome)
			if st.Dispatched {
				sb.WriteString(" [dispatched]")
			}
			if st.NoRetry {
				sb.WriteString(" [no_retry]")
				if st.Dispatched || st.Outcome == StepOK {
					noRetryDispatched = append(noRetryDispatched, st.StepID)
				}
			}
			if st.Summary != "" {
				fmt.Fprintf(&sb, " — %s", st.Summary)
			}
			sb.WriteByte('\n')
		}
		if len(noRetryDispatched) > 0 {
			fmt.Fprintf(&sb, "\nWARNING: The following no_retry steps were already dispatched and MUST NOT be retried: %s\n", strings.Join(noRetryDispatched, ", "))
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

func formatGuidedSkillUse(res loader.UseResult, replaySpec *loader.Replay) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Skill: %s (mode: guided)\n", res.Name)
	if res.Digest != "" {
		fmt.Fprintf(&sb, "Revision: %d · Digest: %s\n", res.Revision, res.Digest)
	}
	if res.Body != "" {
		sb.WriteByte('\n')
		sb.WriteString(res.Body)
		sb.WriteByte('\n')
	}
	if replaySpec != nil && len(replaySpec.Steps) > 0 {
		sb.WriteString("\n## Replay Hints\n")
		fmt.Fprintf(&sb, "Start URL: %s\n", replaySpec.StartURL)
		for i, st := range replaySpec.Steps {
			fmt.Fprintf(&sb, "%d. %s (%s)", i+1, st.ID, st.Do)
			if st.NoRetry {
				sb.WriteString(" [no_retry]")
			}
			sb.WriteByte('\n')
		}
	}
	if len(res.References) > 0 {
		sb.WriteString("\n## References\n")
		for _, r := range res.References {
			fmt.Fprintf(&sb, "- %s\n", r)
		}
	}
	if len(res.Scripts) > 0 {
		sb.WriteString("\n## Scripts\n")
		for _, sc := range res.Scripts {
			fmt.Fprintf(&sb, "- %s (%s, sha256=%s): %s\n", sc.Path, sc.Runtime, sc.SHA256, sc.Description)
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

func formatFastSkillUse(res *RunResult) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Skill: %s (mode: fast, outcome: %s)\n", res.SkillName, res.Outcome)
	fmt.Fprintf(&sb, "Steps: %d · Model calls: %d\n", len(res.Steps), res.ModelCalls)
	if res.FellBack {
		fmt.Fprintf(&sb, "Fallback: step %q (%s)\n", res.FallbackStepID, res.FallbackReason)
	}
	for _, st := range res.Steps {
		fmt.Fprintf(&sb, "- %s (%s): %s\n", st.StepID, st.Action, st.Outcome)
	}
	if res.FinalText != "" {
		sb.WriteByte('\n')
		sb.WriteString(res.FinalText)
	}
	return strings.TrimRight(sb.String(), "\n")
}
