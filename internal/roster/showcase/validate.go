package showcase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
	"github.com/hugo-ai/hugo/internal/policy/cel"
	"github.com/hugo-ai/hugo/internal/routines/cloud"
	"github.com/hugo-ai/hugo/internal/routines/fire"
	"github.com/hugo-ai/hugo/internal/routines/orchestrator"
	"github.com/hugo-ai/hugo/pkg/ports"
	"github.com/hugo-ai/hugo/pkg/ports/prodcap"
)

var (
	idPattern       = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)
	keyPattern      = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
	varKeyPattern   = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)
	stepKeyPattern  = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	ruleKeyPattern  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,40}$`)
	gapPattern      = regexp.MustCompile(`^G-\d{3}$`)
	grantKindFormat = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)
)

var (
	validApprovalModes = []string{"ask", "auto", "full"}
	validPlacements    = []string{"host", "companion", "host_with_failover", "local", "cloud", "hybrid"}
	validPrereqKinds   = []string{"integration", "credential", "skill", "plugin", "model", "workspace"}
	validDeliver       = []string{"conversation", "channel", "slack", "workspace"}
)

// placeholderBotIDs stands in for created bot ids while validating rendered
// rule CEL; each is a distinct, syntactically valid ULID.
func placeholderBotIDs(m Manifest) map[string]string {
	ids := make(map[string]string, len(m.Bots))
	for i, b := range m.Bots {
		ids[b.Key] = fmt.Sprintf("01J0SHWCASE000000000000B%02d", i+1)
	}
	return ids
}

// Validate checks m end to end: copy, modes, variables, tool bindings against
// the integration catalog, bots, channel, routines (schedule specs, checks, DAG
// steps), policy rules (CEL compiles), and the safety invariant that every
// catalog-`ask` tool a full/auto bot can reach is still gated.
func Validate(ctx context.Context, m Manifest, integrations *intcatalog.Catalog) error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s: %s", ErrInvalidManifest, m.ID, fmt.Sprintf(format, args...)))
	}

	if m.SchemaVersion != SchemaVersion {
		fail("schema_version must be %d", SchemaVersion)
	}
	if !idPattern.MatchString(m.ID) {
		fail("id must match %s", idPattern)
	}
	if m.Rank < 1 {
		fail("rank must be >= 1")
	}
	if !m.Realm.Valid() {
		fail("unknown realm %q", m.Realm)
	}
	if strings.TrimSpace(m.Summary) == "" {
		fail("summary is required")
	}
	w := m.Website
	if w.Source == "" || w.TimeTag == "" || w.Headline == "" || w.Ask == "" || w.HumanControl == "" || w.Outcome == "" {
		fail("website source, time_tag, headline, ask, human_control and outcome are required")
	}
	if len(w.WhatHugoDoes) == 0 || len(w.ToolsUsed) == 0 {
		fail("website what_hugo_does and tools_used must be non-empty")
	}
	if len(m.CreationModes) == 0 {
		fail("creation_modes must be non-empty")
	}
	seenModes := map[CreationMode]bool{}
	for _, cm := range m.CreationModes {
		if !cm.Valid() || seenModes[cm] {
			fail("creation_modes: invalid or duplicate %q", cm)
		}
		seenModes[cm] = true
	}
	for _, g := range m.Gaps {
		if !gapPattern.MatchString(g) {
			fail("gaps: %q must look like G-048", g)
		}
	}

	seenVars := map[string]bool{}
	for _, v := range m.Variables {
		if !varKeyPattern.MatchString(v.Key) || seenVars[v.Key] {
			fail("variables: invalid or duplicate key %q", v.Key)
		}
		seenVars[v.Key] = true
		if strings.TrimSpace(v.Description) == "" {
			fail("variables.%s: description is required", v.Key)
		}
	}
	vars, err := ResolveVariables(m, nil)
	if err != nil {
		errs = append(errs, err)
	}

	if integrations == nil {
		return errors.Join(append(errs, fmt.Errorf("%w: integration catalog is required", ErrInvalidManifest))...)
	}
	seenInt := map[string]bool{}
	for _, id := range m.Integrations {
		if seenInt[id] {
			fail("integrations: duplicate %q", id)
		}
		seenInt[id] = true
		if _, err := integrations.GetManifest(ctx, id); err != nil {
			fail("integrations: %q is not in the integration catalog", id)
		}
	}
	tools, err := ResolveTools(ctx, m, integrations)
	if err != nil {
		errs = append(errs, err)
	}
	byName := make(map[string]ToolBinding, len(tools))
	usedInt := map[string]bool{}
	for _, t := range tools {
		byName[t.Name] = t
		if t.Integration != "" {
			usedInt[t.Integration] = true
			if !seenInt[t.Integration] {
				fail("tools: %s uses integration %q missing from integrations", t.Name, t.Integration)
			}
		}
	}
	for id := range seenInt {
		if !usedInt[id] {
			fail("integrations: %q has no bound tool", id)
		}
	}
	readOnly := func(name string) bool {
		b, ok := byName[name]
		return ok && b.ReadOnly
	}

	for i, p := range m.Prerequisites {
		if !slices.Contains(validPrereqKinds, p.Kind) || strings.TrimSpace(p.Ref) == "" || strings.TrimSpace(p.Note) == "" {
			fail("prerequisites[%d]: kind must be one of %v with ref and note", i, validPrereqKinds)
		}
	}

	if len(m.Bots) == 0 || len(m.Bots) > 6 {
		fail("bots: 1..6 bots are required")
	}
	botIndex := map[string]int{}
	for i, b := range m.Bots {
		if !keyPattern.MatchString(b.Key) {
			fail("bots[%d]: key must match %s", i, keyPattern)
		}
		if _, dup := botIndex[b.Key]; dup {
			fail("bots[%d]: duplicate key %q", i, b.Key)
		}
		if n := len(strings.TrimSpace(b.Name)); n == 0 || n > 120 {
			fail("bots.%s: name must be 1..120 characters", b.Key)
		}
		if strings.TrimSpace(b.Instructions) == "" || len(b.Instructions) > 32*1024 {
			fail("bots.%s: instructions must be 1..32768 bytes", b.Key)
		}
		if !slices.Contains(validApprovalModes, b.ApprovalMode) {
			fail("bots.%s: approval_mode must be one of %v", b.Key, validApprovalModes)
		}
		if !slices.Contains(validPlacements, b.Placement) {
			fail("bots.%s: placement must be one of %v", b.Key, validPlacements)
		}
		for j, g := range b.Grants {
			if !grantKindFormat.MatchString(g.Kind) || strings.TrimSpace(g.Ref) == "" || len(g.Ref) > 256 {
				fail("bots.%s.grants[%d]: invalid kind/ref", b.Key, j)
			}
			if g.Kind == "credential" || g.Kind == "secret" {
				fail("bots.%s.grants[%d]: credential grants are stripped on import; declare a prerequisite instead", b.Key, j)
			}
			if g.Kind == "connector" && !seenInt[g.Ref] {
				fail("bots.%s.grants[%d]: connector %q missing from integrations", b.Key, j, g.Ref)
			}
			if m := wholeToken.FindStringSubmatch(g.Ref); m != nil {
				key := strings.TrimSuffix(strings.TrimPrefix(m[1], "bots."), ".id")
				if idx, ok := botIndex[key]; !ok || idx >= i {
					fail("bots.%s.grants[%d]: %q must reference an earlier bot", b.Key, j, g.Ref)
				}
			}
		}
		botIndex[b.Key] = i
	}
	for i, s := range m.Skills {
		if strings.TrimSpace(s.Ref) == "" || strings.TrimSpace(s.Note) == "" {
			fail("skills[%d]: ref and note are required", i)
		}
		switch s.Source {
		case SkillTeach, SkillPlugin, SkillExample:
		default:
			fail("skills[%d]: unknown source %q", i, s.Source)
		}
		if _, ok := botIndex[s.Bot]; !ok {
			fail("skills[%d]: unknown bot %q", i, s.Bot)
		}
	}

	if c := m.Channel; c != nil {
		if n := len(strings.TrimSpace(c.Name)); n == 0 || n > 120 {
			fail("channel: name must be 1..120 characters")
		}
		if len(c.Members) < 2 || len(c.Members) > 6 {
			fail("channel: 2..6 bot members are required")
		}
		for _, mem := range c.Members {
			if _, ok := botIndex[mem]; !ok {
				fail("channel: unknown member %q", mem)
			}
		}
		switch c.Routing {
		case "auto":
		case "lead":
			if !slices.Contains(c.Members, c.LeadBot) {
				fail("channel: lead_bot must be a member")
			}
		default:
			fail("channel: routing must be auto or lead")
		}
	}

	if len(m.Routines) == 0 {
		fail("routines: at least one routine is required")
	}
	seenRoutines := map[string]bool{}
	for _, r := range m.Routines {
		errs = append(errs, validateRoutine(ctx, m, r, vars, botIndex, byName, readOnly, seenRoutines)...)
	}

	rules, ruleErrs := compileRules(m)
	errs = append(errs, ruleErrs...)
	if rules != nil {
		errs = append(errs, checkGated(ctx, m, tools, rules)...)
	}

	if !slices.Contains(validDeliver, m.Outputs.Deliver) || strings.TrimSpace(m.Outputs.Description) == "" {
		fail("outputs: deliver must be one of %v with a description", validDeliver)
	}
	if len(errs) == 0 {
		if _, err := Render(ctx, m, nil, integrations); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func validateRoutine(
	ctx context.Context,
	m Manifest,
	r RoutineSpec,
	vars map[string]any,
	botIndex map[string]int,
	byName map[string]ToolBinding,
	readOnly func(string) bool,
	seen map[string]bool,
) []error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s routine %q: %s", ErrInvalidManifest, m.ID, r.Key, fmt.Sprintf(format, args...)))
	}
	if !keyPattern.MatchString(r.Key) || seen[r.Key] {
		fail("key invalid or duplicate")
	}
	seen[r.Key] = true
	if _, ok := botIndex[r.Bot]; !ok {
		fail("unknown bot %q", r.Bot)
	}
	if n := len(strings.TrimSpace(r.Name)); n == 0 || n > 200 {
		fail("name must be 1..200 characters")
	}
	if strings.TrimSpace(r.Instruction) == "" {
		fail("instruction is required (the single-prompt fallback and the DAG brief)")
	}
	if r.Retry != "none" && r.Retry != "safe" {
		fail("retry must be none or safe")
	}
	if len(r.Triggers) == 0 || len(r.Triggers) > 32 {
		fail("1..32 triggers are required")
	}
	for i, t := range r.Triggers {
		kind := fire.TriggerKind(t.Kind)
		if !kind.Valid() {
			fail("triggers[%d]: unsupported kind %q", i, t.Kind)
			continue
		}
		rendered, err := substitute(t.Spec, vars, map[string]struct{}{})
		if err != nil {
			fail("triggers[%d]: %v", i, err)
			continue
		}
		spec, _ := rendered.(map[string]any)
		raw, _ := json.Marshal(spec)
		switch kind {
		case fire.TriggerSchedule:
			if _, err := cloud.ParseScheduleSpec(raw); err != nil {
				fail("triggers[%d]: schedule spec: %v", i, err)
			}
		case fire.TriggerWatch:
			sec, ok := toFloat(spec["interval_seconds"])
			if !ok || time.Duration(sec)*time.Second < fire.MinWatchInterval {
				fail("triggers[%d]: watch interval_seconds must be >= %d", i, int(fire.MinWatchInterval.Seconds()))
			}
		}
		if rawChecks, ok := spec["checks"]; ok {
			list, ok := rawChecks.([]any)
			if !ok || len(list) == 0 {
				fail("triggers[%d]: checks must be a non-empty array", i)
				continue
			}
			for j, rc := range list {
				obj, _ := rc.(map[string]any)
				kindStr, _ := obj["kind"].(string)
				cfg, _ := json.Marshal(obj["config"])
				if err := ValidateCheck(kindStr, cfg, readOnly); err != nil {
					fail("triggers[%d].checks[%d]: %v", i, j, err)
				}
			}
		}
	}

	switch r.WorkflowMode {
	case "single":
		if len(r.Steps) > 0 {
			fail("single workflow_mode must not declare steps")
		}
	case "dag":
		if len(r.Steps) == 0 || len(r.Steps) > 64 {
			fail("dag workflow_mode needs 1..64 steps")
			break
		}
		specs := make([]prodcap.DAGStepSpec, 0, len(r.Steps))
		for i, s := range r.Steps {
			if !stepKeyPattern.MatchString(s.StepKey) {
				fail("steps[%d]: step_key must match %s", i, stepKeyPattern)
			}
			if strings.TrimSpace(s.Title) == "" || len(s.ToolOrPrompt) == 0 {
				fail("steps.%s: title and tool_or_prompt are required", s.StepKey)
			}
			if s.TimeoutSec < 1 || s.TimeoutSec > 86400 {
				fail("steps.%s: timeout_sec must be 1..86400", s.StepKey)
			}
			switch prodcap.StepFailureAction(s.OnFailure) {
			case prodcap.StepFailureContinue, prodcap.StepFailureAbort, prodcap.StepFailureFallback:
			default:
				fail("steps.%s: on_failure must be continue, abort or fallback", s.StepKey)
			}
			if tool, _ := s.ToolOrPrompt["tool"].(string); tool != "" {
				b, ok := byName[tool]
				if !ok {
					fail("steps.%s: tool %q is not a bound tool", s.StepKey, tool)
				} else if declared, _ := s.ToolOrPrompt["kind"].(string); declared == "" || kindRank(ports.ActionKind(declared)) < kindRank(b.Kind) {
					fail("steps.%s: kind %q must be set and at least as strict as %s's %q", s.StepKey, declared, tool, b.Kind)
				}
			}
			specs = append(specs, prodcap.DAGStepSpec{
				StepKey:      s.StepKey,
				Title:        s.Title,
				StepOrder:    i + 1,
				DependsOn:    s.DependsOn,
				ConditionCEL: s.ConditionCEL,
				ToolOrPrompt: s.ToolOrPrompt,
				TimeoutSec:   s.TimeoutSec,
				RetryPolicy:  s.RetryPolicy,
				OnFailure:    prodcap.StepFailureAction(s.OnFailure),
			})
		}
		res, err := orchestrator.ValidateDAG(ctx, specs)
		if err != nil {
			fail("dag: %v", err)
		} else if !res.Valid {
			fail("dag invalid: %v cycle=%v", res.Errors, res.Cycle)
		}
	default:
		fail("workflow_mode must be single or dag")
	}
	return errs
}

// RenderRuleSpecs returns the template's policy rules with `{{bot.id}}` bound
// to the given bot ids and `{{vars.*}}` to vars, ready for cel.Compile. This is
// exactly what the plan's putPolicyRules step stores (scope org).
func RenderRuleSpecs(m Manifest, botIDs map[string]string, vars map[string]any) ([]cel.RuleSpec, error) {
	if err := checkCELVariables(m, vars); err != nil {
		return nil, err
	}
	out := make([]cel.RuleSpec, 0, len(m.PolicyRules))
	for _, r := range m.PolicyRules {
		id := botIDs[r.Bot]
		then, err := cel.ParseOutcome(r.Then)
		if err != nil {
			return nil, fmt.Errorf("%w: %s policy rule %q: %v", ErrInvalidManifest, m.ID, r.RuleID, err)
		}
		when, err := substitute(strings.ReplaceAll(r.WhenCEL, "{{bot.id}}", id), vars, map[string]struct{}{})
		if err != nil {
			return nil, err
		}
		out = append(out, cel.RuleSpec{
			ID:                RuleID(m.ID, r.RuleID, id),
			Scope:             cel.ScopeOrg,
			When:              fmt.Sprint(when),
			Then:              then,
			Reason:            r.Reason,
			GrantedOnKindCard: r.GrantedOnKindCard,
		})
	}
	return out, nil
}

func compileRules(m Manifest) (*cel.RuleSet, []error) {
	var errs []error
	seen := map[string]bool{}
	ids := placeholderBotIDs(m)
	for _, r := range m.PolicyRules {
		if !ruleKeyPattern.MatchString(r.RuleID) || seen[r.RuleID+"\x00"+r.Bot] {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: invalid rule_id or duplicate for bot %q", ErrInvalidManifest, m.ID, r.RuleID, r.Bot))
		}
		seen[r.RuleID+"\x00"+r.Bot] = true
		if _, ok := m.Bot(r.Bot); !ok {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: unknown bot %q", ErrInvalidManifest, m.ID, r.RuleID, r.Bot))
		}
		if then, err := cel.ParseOutcome(r.Then); err != nil {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: %v", ErrInvalidManifest, m.ID, r.RuleID, err))
		} else if then != ports.PolicyOutcomeAsk && then != ports.PolicyOutcomeDeny {
			// A template may only tighten policy; widening is the owner's call.
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: then must be ask or deny, not %s", ErrInvalidManifest, m.ID, r.RuleID, r.Then))
		}
		if strings.TrimSpace(r.Reason) == "" {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: reason is required", ErrInvalidManifest, m.ID, r.RuleID))
		}
		if !strings.Contains(r.WhenCEL, "{{bot.id}}") {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: when_cel must scope to action.bot == \"{{bot.id}}\"", ErrInvalidManifest, m.ID, r.RuleID))
		}
		if len(RuleID(m.ID, r.RuleID, ids[m.PrimaryBot().Key])) > 128 {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: rendered rule_id exceeds 128 characters", ErrInvalidManifest, m.ID, r.RuleID))
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	vars, err := ResolveVariables(m, nil)
	if err != nil {
		return nil, []error{err}
	}
	specs, err := RenderRuleSpecs(m, ids, vars)
	if err != nil {
		return nil, []error{err}
	}
	rs, err := cel.Compile(specs)
	if err != nil {
		return nil, []error{fmt.Errorf("%w: %s policy rules: %v", ErrInvalidManifest, m.ID, err)}
	}
	return rs, nil
}

// checkGated enforces the safety invariant: for every bot that does not run in
// `ask` mode, each tool the integration catalog defaults to `ask` must still
// stop for a human, either because its kind always asks or because a template
// rule asks, blocks or denies it.
func checkGated(ctx context.Context, m Manifest, tools []ToolBinding, rules *cel.RuleSet) []error {
	var errs []error
	ids := placeholderBotIDs(m)
	for _, b := range m.Bots {
		if b.ApprovalMode == "ask" {
			continue
		}
		for _, t := range tools {
			if t.ReadOnly || t.Kind.AlwaysAsks() || (!t.CatalogAsk && t.Kind != ports.ActionKindExec) {
				continue
			}
			dec := rules.EvaluateWithMeta(ctx, cel.Action{
				Kind:       string(t.Kind),
				Tool:       t.Name,
				Bot:        ids[b.Key],
				Origin:     "routine",
				Recipients: []string{},
			}, cel.EvalMeta{BotID: ids[b.Key]})
			switch dec.Outcome {
			case ports.PolicyOutcomeAsk, ports.PolicyOutcomeDeny:
			default:
				errs = append(errs, fmt.Errorf("%w: %s: bot %q runs %q but tool %s (%s, catalog ask) is not gated by a template rule", ErrInvalidManifest, m.ID, b.Key, b.ApprovalMode, t.Name, t.Kind))
			}
		}
	}
	return errs
}
