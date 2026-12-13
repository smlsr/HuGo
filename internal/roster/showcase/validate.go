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
	"github.com/hugo-ai/hugo/internal/policy/kinds"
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
	celQuotedLit    = regexp.MustCompile(`"([^"\\]*)"`)
)

var (
	validApprovalModes = []string{"ask", "auto", "full"}
	validPlacements    = []string{"host", "companion", "host_with_failover", "local", "cloud", "hybrid"}
	validPrereqKinds   = []string{"integration", "credential", "skill", "plugin", "model", "workspace"}
	validDeliver       = []string{"conversation", "channel", "slack", "workspace"}
	allCheckOrigins    = []string{"routine", "chat", "channel", "webhook", "delegation", "person", "email", "bot", "api", "other"}
)

// allowedStepToolOrPromptKeys enumerates the keys a routine DAG step's
// tool_or_prompt map may declare so unexpected fields cannot smuggle side
// effects past Validate into orchestrator.ParseSideEffects.
var allowedStepToolOrPromptKeys = map[string]bool{
	"tool":              true,
	"tool_name":         true,
	"action":            true,
	"kind":              true,
	"action_kind":       true,
	"read_only":         true,
	"read_only_hint":    true,
	"side_effects":      true,
	"step_type":         true,
	"prompt":            true,
	"summary":           true,
	"site":              true,
	"domain":            true,
	"mfa_domain":        true,
	"mfa_strategy":      true,
	"requires_mfa":      true,
	"requires_approval": true,
	"skill":             true,
	"path":              true,
	"delegate_to":       true,
	"formats":           true,
	"args":              true,
	"arguments":         true,
	"url":               true,
	"endpoint":          true,
	"target":            true,
	"channel":           true,
	"recipient":         true,
	"recipients":        true,
	"to":                true,
	"repo":              true,
	"resource":          true,
	"amount":            true,
	"amount_usd":        true,
}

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
// steps), policy rules (CEL compiles and stays scoped to the target bot), and
// the safety invariant that every catalog-`ask` tool a full/auto bot can reach
// is still gated across every origin.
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
	readOnly := ReadOnlyTools(tools)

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

	rules, ruleErrs := compileRules(ctx, m, vars, tools)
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
	errs = append(errs, validateRoutineTriggers(m.ID, r, vars, readOnly)...)
	errs = append(errs, validateRoutineWorkflow(ctx, m.ID, r, vars, byName)...)
	return errs
}

func validateRoutineTriggers(templateID string, r RoutineSpec, vars map[string]any, readOnly func(string) bool) []error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s routine %q: %s", ErrInvalidManifest, templateID, r.Key, fmt.Sprintf(format, args...)))
	}
	if len(r.Triggers) == 0 || len(r.Triggers) > 32 {
		fail("1..32 triggers are required")
		return errs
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
	return errs
}

func validateRoutineWorkflow(ctx context.Context, templateID string, r RoutineSpec, vars map[string]any, byName map[string]ToolBinding) []error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s routine %q: %s", ErrInvalidManifest, templateID, r.Key, fmt.Sprintf(format, args...)))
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
			renderedTop, err := substitute(s.ToolOrPrompt, vars, map[string]struct{}{})
			if err != nil {
				fail("steps.%s: %v", s.StepKey, err)
				continue
			}
			topMap, _ := renderedTop.(map[string]any)
			renderedCond := s.ConditionCEL
			if renderedCond != "" {
				condVal, err := substitute(renderedCond, vars, map[string]struct{}{})
				if err != nil {
					fail("steps.%s: condition_cel: %v", s.StepKey, err)
				} else {
					renderedCond = fmt.Sprint(condVal)
				}
			}
			dagSpec := prodcap.DAGStepSpec{
				StepKey:      s.StepKey,
				Title:        s.Title,
				StepOrder:    i + 1,
				DependsOn:    s.DependsOn,
				ConditionCEL: renderedCond,
				ToolOrPrompt: topMap,
				TimeoutSec:   s.TimeoutSec,
				RetryPolicy:  s.RetryPolicy,
				OnFailure:    prodcap.StepFailureAction(s.OnFailure),
			}
			errs = append(errs, validateStepToolOrPrompt(templateID, r.Key, dagSpec, byName)...)
			specs = append(specs, dagSpec)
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

func validateStepToolOrPrompt(templateID, routineKey string, spec prodcap.DAGStepSpec, byName map[string]ToolBinding) []error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s routine %q steps.%s: %s", ErrInvalidManifest, templateID, routineKey, spec.StepKey, fmt.Sprintf(format, args...)))
	}
	top := spec.ToolOrPrompt
	for k := range top {
		if !allowedStepToolOrPromptKeys[k] {
			fail("unsupported tool_or_prompt key %q", k)
		}
	}

	isCompiler := false
	if k, ok := top["kind"].(string); ok && strings.EqualFold(strings.TrimSpace(k), "compiler") {
		isCompiler = true
	}
	if st, ok := top["step_type"].(string); ok && strings.EqualFold(strings.TrimSpace(st), "compiler") {
		isCompiler = true
	}
	if isCompiler {
		for _, forbidden := range []string{"side_effects", "tool", "tool_name", "action"} {
			if _, present := top[forbidden]; present {
				fail("compiler step must not declare %q", forbidden)
			}
		}
		return errs
	}

	if rawList, hasList := top["side_effects"]; hasList && rawList != nil {
		items, ok := rawList.([]any)
		if !ok || len(items) == 0 {
			fail("side_effects must be a non-empty array of objects")
		} else {
			for idx, rawItem := range items {
				m, ok := rawItem.(map[string]any)
				if !ok {
					fail("side_effects[%d] must be an object", idx)
					continue
				}
				errs = append(errs, validateSideEffectMap(templateID, routineKey, fmt.Sprintf("%s.side_effects[%d]", spec.StepKey, idx), m, byName)...)
			}
		}
	}

	errs = append(errs, validateSideEffectMap(templateID, routineKey, spec.StepKey, top, byName)...)

	// Cross-check directly against orchestrator.ParseSideEffects so runtime
	// side-effect parsing can never diverge from validation.
	for idx, eff := range orchestrator.ParseSideEffects(spec) {
		name := strings.TrimSpace(eff.Call.Name)
		b, ok := byName[name]
		if !ok {
			fail("parsed side effect[%d] references unbound tool %q", idx, name)
			continue
		}
		if eff.ReadOnlyHint && !b.ReadOnly {
			fail("parsed side effect[%d] marks non-read-only tool %q as read-only", idx, name)
		}
		if !kinds.Valid(eff.Kind) {
			fail("parsed side effect[%d] has invalid action kind %q", idx, eff.Kind)
			continue
		}
		if b.Kind.AlwaysAsks() {
			if eff.Kind != b.Kind {
				fail("parsed side effect[%d] for always-ask tool %q has kind %q, want %q", idx, name, eff.Kind, b.Kind)
			}
		} else if kindRank(eff.Kind) < kindRank(b.Kind) {
			fail("parsed side effect[%d] for tool %q has kind %q, weaker than %q", idx, name, eff.Kind, b.Kind)
		}
	}

	return errs
}

func validateSideEffectMap(templateID, routineKey, label string, m map[string]any, byName map[string]ToolBinding) []error {
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf("%w: %s routine %q steps.%s: %s", ErrInvalidManifest, templateID, routineKey, label, fmt.Sprintf(format, args...)))
	}
	for k := range m {
		if !allowedStepToolOrPromptKeys[k] {
			fail("unsupported key %q", k)
		}
	}

	toolName := ""
	for _, key := range []string{"tool", "tool_name", "action"} {
		raw, present := m[key]
		if !present || raw == nil {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			fail("%s must be a string", key)
			continue
		}
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if toolName != "" && toolName != s {
			fail("conflicting tool names %q and %q", toolName, s)
			continue
		}
		toolName = s
	}

	rawKind := ""
	for _, key := range []string{"action_kind", "kind"} {
		raw, present := m[key]
		if !present || raw == nil {
			continue
		}
		s, ok := raw.(string)
		if !ok {
			fail("%s must be a string", key)
			continue
		}
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" {
			continue
		}
		if rawKind != "" && rawKind != s {
			fail("conflicting action kinds %q and %q", rawKind, s)
			continue
		}
		rawKind = s
	}

	readOnlyFlag := false
	for _, key := range []string{"read_only", "read_only_hint"} {
		raw, present := m[key]
		if !present || raw == nil {
			continue
		}
		b, ok := raw.(bool)
		if !ok {
			fail("%s must be a boolean", key)
			continue
		}
		if b {
			readOnlyFlag = true
		}
	}

	if rawKind != "" && !kinds.Valid(ports.ActionKind(rawKind)) {
		fail("unknown action kind %q", rawKind)
	}

	if toolName == "" {
		return errs
	}
	b, ok := byName[toolName]
	if !ok {
		fail("tool %q is not a bound tool", toolName)
		return errs
	}
	if readOnlyFlag && !b.ReadOnly {
		fail("cannot set read_only on non-read-only tool %q", toolName)
	}
	if rawKind == "" {
		fail("kind must be set for tool %q (expected %q)", toolName, b.Kind)
		return errs
	}
	declared := ports.ActionKind(rawKind)
	if !kinds.Valid(declared) {
		return errs
	}
	if b.Kind.AlwaysAsks() {
		if declared != b.Kind {
			fail("kind %q for always-ask tool %s must exactly match %q", declared, toolName, b.Kind)
		}
	} else if kindRank(declared) < kindRank(b.Kind) {
		fail("kind %q must be at least as strict as %s's %q", declared, toolName, b.Kind)
	}
	return errs
}

func wrapBotScopedCEL(botID, expr string) string {
	return fmt.Sprintf(`action.bot == %q && (%s)`, botID, expr)
}

// RenderRuleSpecs returns the template's policy rules with `{{bot.id}}` bound
// to the given bot ids and `{{vars.*}}` resolved (merging manifest defaults),
// wrapped with `action.bot == "<botID>" && (...)` and ready for cel.Compile.
// This matches what the plan's putPolicyRules step stores (scope org).
func RenderRuleSpecs(m Manifest, botIDs map[string]string, vars map[string]any) ([]cel.RuleSpec, error) {
	resolved, err := ResolveVariables(m, vars)
	if err != nil {
		return nil, err
	}
	if err := checkCELVariables(m, resolved); err != nil {
		return nil, err
	}
	out := make([]cel.RuleSpec, 0, len(m.PolicyRules))
	for _, r := range m.PolicyRules {
		id := strings.TrimSpace(botIDs[r.Bot])
		if id == "" {
			return nil, fmt.Errorf("%w: %s policy rule %q: missing bot id for bot %q", ErrInvalidManifest, m.ID, r.RuleID, r.Bot)
		}
		then, err := cel.ParseOutcome(r.Then)
		if err != nil {
			return nil, fmt.Errorf("%w: %s policy rule %q: %v", ErrInvalidManifest, m.ID, r.RuleID, err)
		}
		when, err := substitute(strings.ReplaceAll(r.WhenCEL, "{{bot.id}}", id), resolved, map[string]struct{}{})
		if err != nil {
			return nil, err
		}
		out = append(out, cel.RuleSpec{
			ID:                RuleID(m.ID, r.RuleID, id),
			Scope:             cel.ScopeOrg,
			When:              wrapBotScopedCEL(id, fmt.Sprint(when)),
			Then:              then,
			Reason:            r.Reason,
			GrantedOnKindCard: r.GrantedOnKindCard,
		})
	}
	return out, nil
}

func compileRules(ctx context.Context, m Manifest, vars map[string]any, tools []ToolBinding) (*cel.RuleSet, []error) {
	var errs []error
	seen := map[string]bool{}
	ids := placeholderBotIDs(m)
	for _, r := range m.PolicyRules {
		if !ruleKeyPattern.MatchString(r.RuleID) || seen[r.RuleID] {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: invalid or duplicate rule_id", ErrInvalidManifest, m.ID, r.RuleID))
		}
		seen[r.RuleID] = true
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
		if len(RuleID(m.ID, r.RuleID, ids[r.Bot])) > 128 {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: rendered rule_id exceeds 128 characters", ErrInvalidManifest, m.ID, r.RuleID))
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}
	resolved, err := ResolveVariables(m, vars)
	if err != nil {
		return nil, []error{err}
	}
	if err := checkCELVariables(m, resolved); err != nil {
		return nil, []error{err}
	}
	// Check each raw (unwrapped) rule_cel against a non-target bot so an
	// unparenthesized disjunction in a manifest is rejected at Validate time,
	// in addition to RenderRuleSpecs wrapping every rendered expression.
	for _, r := range m.PolicyRules {
		botID := ids[r.Bot]
		then, _ := cel.ParseOutcome(r.Then)
		rawWhen, err := substitute(strings.ReplaceAll(r.WhenCEL, "{{bot.id}}", botID), resolved, map[string]struct{}{})
		if err != nil {
			errs = append(errs, err)
			continue
		}
		rawRS, err := cel.Compile([]cel.RuleSpec{{
			ID:                RuleID(m.ID, r.RuleID, botID),
			Scope:             cel.ScopeOrg,
			When:              fmt.Sprint(rawWhen),
			Then:              then,
			Reason:            r.Reason,
			GrantedOnKindCard: r.GrantedOnKindCard,
		}})
		if err != nil {
			errs = append(errs, fmt.Errorf("%w: %s policy rule %q: %v", ErrInvalidManifest, m.ID, r.RuleID, err))
			continue
		}
		if isoErr := verifyRuleBotIsolation(ctx, m.ID, r.RuleID, fmt.Sprint(rawWhen), rawRS, tools, resolved); isoErr != nil {
			errs = append(errs, isoErr)
		}
	}
	if len(errs) > 0 {
		return nil, errs
	}

	specs, err := RenderRuleSpecs(m, ids, resolved)
	if err != nil {
		return nil, []error{err}
	}
	rs, err := cel.Compile(specs)
	if err != nil {
		return nil, []error{fmt.Errorf("%w: %s policy rules: %v", ErrInvalidManifest, m.ID, err)}
	}
	return rs, nil
}

func verifyRuleBotIsolation(
	ctx context.Context,
	templateID, ruleID, expr string,
	rs *cel.RuleSet,
	tools []ToolBinding,
	vars map[string]any,
) error {
	const otherBot = "01J0OTHERBOT00000000000000"
	sampleTools := []string{"__other_tool__", "deploy"}
	for _, t := range tools {
		sampleTools = append(sampleTools, t.Name)
	}
	sampleSites := []string{"", "example.com"}
	for _, val := range vars {
		if s, ok := val.(string); ok && s != "" {
			sampleSites = append(sampleSites, s)
		}
	}
	for _, match := range celQuotedLit.FindAllStringSubmatch(expr, -1) {
		lit := match[1]
		if lit == "" || strings.HasPrefix(lit, "01J0SHWCASE") {
			continue
		}
		sampleTools = append(sampleTools, lit)
		sampleSites = append(sampleSites, lit)
	}

	check := func(act cel.Action) error {
		dec := rs.EvaluateWithMeta(ctx, act, cel.EvalMeta{BotID: otherBot})
		if dec.Outcome != ports.PolicyOutcomeUnset {
			return fmt.Errorf("%w: %s policy rule %q matches non-target bot (outcome=%s for kind=%s tool=%s site=%s origin=%s)",
				ErrInvalidManifest, templateID, ruleID, dec.Outcome, act.Kind, act.Tool, act.Site, act.Origin)
		}
		return nil
	}

	for _, k := range kinds.All() {
		for _, tool := range sampleTools {
			if err := check(cel.Action{
				Bot: otherBot, Kind: string(k), Tool: tool, Site: "example.com",
				Origin: "routine", AmountUSD: 10000, Recipients: []string{"ext@example.com"}, Tainted: true,
			}); err != nil {
				return err
			}
		}
		for _, origin := range allCheckOrigins {
			if err := check(cel.Action{
				Bot: otherBot, Kind: string(k), Tool: sampleTools[0], Site: "example.com",
				Origin: origin, AmountUSD: 10000, Recipients: []string{"ext@example.com"}, Tainted: false,
			}); err != nil {
				return err
			}
		}
	}
	for _, tool := range sampleTools {
		for _, site := range sampleSites {
			for _, tainted := range []bool{false, true} {
				if err := check(cel.Action{
					Bot: otherBot, Kind: string(ports.ActionKindChange), Tool: tool, Site: site,
					Origin: "routine", AmountUSD: 10000, Recipients: []string{site}, Tainted: tainted,
				}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// checkGated enforces the safety invariant: for every bot that does not run in
// `ask` mode, each tool the integration catalog defaults to `ask` (or exec)
// must still stop for a human across every origin, either because its kind
// always asks or because a template rule asks or denies it.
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
			for _, origin := range allCheckOrigins {
				dec := rules.EvaluateWithMeta(ctx, cel.Action{
					Kind:       string(t.Kind),
					Tool:       t.Name,
					Bot:        ids[b.Key],
					Origin:     origin,
					Recipients: []string{},
				}, cel.EvalMeta{BotID: ids[b.Key]})
				switch dec.Outcome {
				case ports.PolicyOutcomeAsk, ports.PolicyOutcomeDeny:
				default:
					errs = append(errs, fmt.Errorf("%w: %s: bot %q runs %q but tool %s (%s, catalog ask) is not gated by a template rule for origin %s", ErrInvalidManifest, m.ID, b.Key, b.ApprovalMode, t.Name, t.Kind, origin))
				}
			}
		}
	}
	return errs
}
