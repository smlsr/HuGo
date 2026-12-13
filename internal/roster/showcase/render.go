package showcase

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"sort"
	"strings"

	intcatalog "github.com/hugo-ai/hugo/internal/integrations/catalog"
)

// Operation names one existing public API operation a plan step calls.
type Operation string

const (
	OpImportBot      Operation = "importBot"
	OpCreateChannel  Operation = "createChannel"
	OpCreateRoutine  Operation = "createRoutine"
	OpPutPolicyRules Operation = "putPolicyRules"
)

// Authz is the Casbin object/action the step's operation enforces.
type Authz struct {
	Obj string `json:"obj"`
	Act string `json:"act"`
}

func (op Operation) route() (method, path string, authz Authz) {
	switch op {
	case OpImportBot:
		return "POST", "/api/v1/bots/import", Authz{Obj: "bot", Act: "write"}
	case OpCreateChannel:
		return "POST", "/api/v1/channels", Authz{Obj: "channel", Act: "write"}
	case OpCreateRoutine:
		return "POST", "/api/v1/bots/{botId}/routines", Authz{Obj: "routine", Act: "write"}
	case OpPutPolicyRules:
		return "PUT", "/api/v1/policies", Authz{Obj: "policy", Act: "admin"}
	default:
		return "", "", Authz{}
	}
}

// PlanStep is one API call. Body and PathParams may still contain
// `{{bots.<key>.id}}` and `{{channel.id}}` references that the Executor fills
// from earlier steps' responses.
type PlanStep struct {
	Key        string            `json:"key"`
	Operation  Operation         `json:"operation"`
	Method     string            `json:"method"`
	Path       string            `json:"path"`
	PathParams map[string]string `json:"path_params,omitempty"`
	Body       map[string]any    `json:"body"`
	Binds      string            `json:"binds,omitempty"`
	Requires   []string          `json:"requires,omitempty"`
	Authz      Authz             `json:"authz"`
}

// Plan is a rendered template: every call needed to instantiate it, in order.
type Plan struct {
	TemplateID    string         `json:"template_id"`
	Realm         Realm          `json:"realm"`
	Headline      string         `json:"headline"`
	Variables     map[string]any `json:"variables"`
	Prerequisites []Prerequisite `json:"prerequisites"`
	Tools         []ToolBinding  `json:"tools"`
	Steps         []PlanStep     `json:"steps"`
	Gaps          []string       `json:"gaps"`
}

var (
	tokenPattern     = regexp.MustCompile(`\{\{\s*([a-zA-Z0-9_.\-]+)\s*\}\}`)
	wholeToken       = regexp.MustCompile(`^\{\{\s*([a-zA-Z0-9_.\-]+)\s*\}\}$`)
	bindingRefFormat = regexp.MustCompile(`^(bots\.[a-z][a-z0-9-]*\.id|channel\.id)$`)
)

// BotBinding is the binding name a bot's importBot step publishes.
func BotBinding(key string) string { return "bots." + key }

// BotRef is the reference token for a bot's id inside a plan body.
func BotRef(key string) string { return "{{bots." + key + ".id}}" }

// ChannelBinding is the binding name the createChannel step publishes.
const ChannelBinding = "channel"

// RuleID renders the stored rule_id for a template rule bound to botID.
func RuleID(templateID, rule, botID string) string {
	return "showcase." + templateID + "." + rule + "." + botID
}

// ResolveVariables merges overrides onto the template defaults, rejecting
// unknown keys and values of the wrong type.
func ResolveVariables(m Manifest, overrides map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(m.Variables))
	for _, v := range m.Variables {
		out[v.Key] = v.Default
	}
	keys := slices.Sorted(maps.Keys(overrides))
	for _, k := range keys {
		decl, ok := m.Variable(k)
		if !ok {
			return nil, fmt.Errorf("%w: template %s has no variable %q", ErrInvalidManifest, m.ID, k)
		}
		val, err := coerce(decl, overrides[k])
		if err != nil {
			return nil, err
		}
		out[k] = val
	}
	for _, v := range m.Variables {
		val, err := coerce(v, out[v.Key])
		if err != nil {
			return nil, err
		}
		out[v.Key] = val
	}
	return out, nil
}

func coerce(v Variable, raw any) (any, error) {
	bad := fmt.Errorf("%w: variable %q must be %s", ErrInvalidManifest, v.Key, v.Type)
	switch v.Type {
	case VarString:
		s, ok := raw.(string)
		if !ok || strings.TrimSpace(s) == "" || len(s) > 512 {
			return nil, bad
		}
		trimmed := strings.TrimSpace(s)
		if strings.Contains(trimmed, "{{") || strings.Contains(trimmed, "}}") {
			return nil, fmt.Errorf("%w: variable %q must not contain template delimiters", ErrInvalidManifest, v.Key)
		}
		return trimmed, nil
	case VarInt:
		f, ok := toFloat(raw)
		if !ok || f != math.Trunc(f) || math.Abs(f) > 1e12 {
			return nil, bad
		}
		return int64(f), nil
	case VarNumber:
		f, ok := toFloat(raw)
		if !ok || math.IsNaN(f) || math.IsInf(f, 0) {
			return nil, bad
		}
		return f, nil
	case VarBool:
		b, ok := raw.(bool)
		if !ok {
			return nil, bad
		}
		return b, nil
	default:
		return nil, fmt.Errorf("%w: variable %q has unknown type %q", ErrInvalidManifest, v.Key, v.Type)
	}
}

// substitute replaces `{{vars.*}}` tokens with variable values. A string that is
// exactly one token takes the variable's typed value; tokens inside longer
// strings are interpolated. Binding references are left in place and returned.
func substitute(v any, vars map[string]any, refs map[string]struct{}) (any, error) {
	switch t := v.(type) {
	case string:
		if m := wholeToken.FindStringSubmatch(t); m != nil && strings.HasPrefix(m[1], "vars.") {
			val, ok := vars[strings.TrimPrefix(m[1], "vars.")]
			if !ok {
				return nil, fmt.Errorf("%w: unknown variable token %q", ErrInvalidManifest, t)
			}
			return val, nil
		}
		var firstErr error
		out := tokenPattern.ReplaceAllStringFunc(t, func(tok string) string {
			name := tokenPattern.FindStringSubmatch(tok)[1]
			switch {
			case strings.HasPrefix(name, "vars."):
				val, ok := vars[strings.TrimPrefix(name, "vars.")]
				if !ok {
					if firstErr == nil {
						firstErr = fmt.Errorf("%w: unknown variable token %q", ErrInvalidManifest, tok)
					}
					return tok
				}
				return fmt.Sprint(val)
			case bindingRefFormat.MatchString(name):
				refs[name] = struct{}{}
				return tok
			default:
				if firstErr == nil {
					firstErr = fmt.Errorf("%w: unsupported template token %q", ErrInvalidManifest, tok)
				}
				return tok
			}
		})
		return out, firstErr
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			sv, err := substitute(val, vars, refs)
			if err != nil {
				return nil, err
			}
			out[k] = sv
		}
		return out, nil
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			sv, err := substitute(val, vars, refs)
			if err != nil {
				return nil, err
			}
			out[i] = sv
		}
		return out, nil
	case []string:
		out := make([]any, len(t))
		for i, val := range t {
			sv, err := substitute(val, vars, refs)
			if err != nil {
				return nil, err
			}
			out[i] = sv
		}
		return out, nil
	default:
		return v, nil
	}
}

func refBinding(ref string) string {
	return strings.TrimSuffix(ref, ".id")
}

// celLiteralSafe is the character set a variable may use when a template
// interpolates it into CEL (policy rules, step conditions): it can never close
// a string literal or add an operator.
var celLiteralSafe = regexp.MustCompile(`^[A-Za-z0-9 ._:@/#+-]*$`)

// checkCELVariables rejects variable values that are unsafe inside CEL.
func checkCELVariables(m Manifest, vars map[string]any) error {
	exprs := make([]string, 0, len(m.PolicyRules))
	for _, r := range m.PolicyRules {
		exprs = append(exprs, r.WhenCEL)
	}
	for _, r := range m.Routines {
		for _, s := range r.Steps {
			exprs = append(exprs, s.ConditionCEL)
		}
	}
	for _, expr := range exprs {
		for _, match := range tokenPattern.FindAllStringSubmatch(expr, -1) {
			key, ok := strings.CutPrefix(match[1], "vars.")
			if !ok {
				continue
			}
			if !celLiteralSafe.MatchString(fmt.Sprint(vars[key])) {
				return fmt.Errorf("%w: variable %q is used in a policy expression and may only contain letters, digits, spaces and . _ : @ / # + -", ErrInvalidManifest, key)
			}
		}
	}
	return nil
}

// Render produces the instantiation plan for m with variable overrides.
// Steps are ordered strictly: importBot -> putPolicyRules -> createChannel ->
// createRoutine so org policy rules are always persisted before any channel or
// enabled routine exists (D-077). Every schedule, check, DAG step and CEL rule
// is re-validated against the caller's substituted overrides before returning.
func Render(ctx context.Context, m Manifest, overrides map[string]any, integrations *intcatalog.Catalog) (Plan, error) {
	vars, err := ResolveVariables(m, overrides)
	if err != nil {
		return Plan{}, err
	}
	if err := checkCELVariables(m, vars); err != nil {
		return Plan{}, err
	}
	tools, err := ResolveTools(ctx, m, integrations)
	if err != nil {
		return Plan{}, err
	}

	// Re-validate substituted triggers, checks, DAG steps and CEL policy rules
	// against the resolved overrides so invalid overrides (e.g. bad timezone)
	// fail fast with 422 before any partial Apply.
	byName := make(map[string]ToolBinding, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}
	readOnly := ReadOnlyTools(tools)
	var renderErrs []error
	for _, r := range m.Routines {
		renderErrs = append(renderErrs, validateRoutineTriggers(m.ID, r, vars, readOnly)...)
		renderErrs = append(renderErrs, validateRoutineWorkflow(ctx, m.ID, r, vars, byName)...)
	}
	if len(m.PolicyRules) > 0 {
		rules, ruleErrs := compileRules(ctx, m, vars, tools)
		renderErrs = append(renderErrs, ruleErrs...)
		if rules != nil {
			renderErrs = append(renderErrs, checkGated(ctx, m, tools, rules)...)
		}
	}
	if len(renderErrs) > 0 {
		return Plan{}, errors.Join(renderErrs...)
	}

	plan := Plan{
		TemplateID:    m.ID,
		Realm:         m.Realm,
		Headline:      m.Website.Headline,
		Variables:     vars,
		Prerequisites: make([]Prerequisite, 0, len(m.Prerequisites)),
		Tools:         tools,
		Gaps:          slices.Clone(m.Gaps),
	}
	for _, p := range m.Prerequisites {
		ref, err := substitute(p.Ref, vars, map[string]struct{}{})
		if err != nil {
			return Plan{}, err
		}
		note, err := substitute(p.Note, vars, map[string]struct{}{})
		if err != nil {
			return Plan{}, err
		}
		plan.Prerequisites = append(plan.Prerequisites, Prerequisite{Kind: p.Kind, Ref: fmt.Sprint(ref), Note: fmt.Sprint(note)})
	}
	if plan.Gaps == nil {
		plan.Gaps = []string{}
	}
	bound := map[string]struct{}{}
	add := func(key string, op Operation, body map[string]any, pathParams map[string]string, binds string) error {
		refs := map[string]struct{}{}
		rendered, err := substitute(body, vars, refs)
		if err != nil {
			return fmt.Errorf("%s: %w", key, err)
		}
		pp := make(map[string]string, len(pathParams))
		for k, v := range pathParams {
			sv, err := substitute(v, vars, refs)
			if err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
			pp[k] = sv.(string)
		}
		requires := make([]string, 0, len(refs))
		for ref := range refs {
			b := refBinding(ref)
			if _, ok := bound[b]; !ok {
				return fmt.Errorf("%w: %s references %q before it is created", ErrInvalidManifest, key, ref)
			}
			requires = append(requires, b)
		}
		sort.Strings(requires)
		method, path, authz := op.route()
		step := PlanStep{
			Key:       key,
			Operation: op,
			Method:    method,
			Path:      path,
			Body:      rendered.(map[string]any),
			Binds:     binds,
			Requires:  requires,
			Authz:     authz,
		}
		if len(pp) > 0 {
			step.PathParams = pp
		}
		plan.Steps = append(plan.Steps, step)
		if binds != "" {
			bound[binds] = struct{}{}
		}
		return nil
	}

	for _, b := range m.Bots {
		if err := add("bot:"+b.Key, OpImportBot, botBody(b), nil, BotBinding(b.Key)); err != nil {
			return Plan{}, err
		}
	}
	if len(m.PolicyRules) > 0 {
		if err := add("policy_rules", OpPutPolicyRules, policyBody(m), nil, ""); err != nil {
			return Plan{}, err
		}
	}
	if m.Channel != nil {
		if err := add("channel", OpCreateChannel, channelBody(*m.Channel), nil, ChannelBinding); err != nil {
			return Plan{}, err
		}
	}
	for _, r := range m.Routines {
		pp := map[string]string{"botId": BotRef(r.Bot)}
		if err := add("routine:"+r.Key, OpCreateRoutine, routineBody(r), pp, ""); err != nil {
			return Plan{}, err
		}
	}
	return plan, nil
}

func botBody(b BotSpec) map[string]any {
	bot := map[string]any{
		"name":          b.Name,
		"instructions":  b.Instructions,
		"approval_mode": b.ApprovalMode,
		"placement":     b.Placement,
		"memory_on":     b.MemoryOn,
	}
	if b.Avatar != "" {
		bot["avatar"] = b.Avatar
	}
	if len(b.Models) > 0 {
		bot["models"] = maps.Clone(b.Models)
	}
	if len(b.DefaultSelection) > 0 {
		bot["default_selection"] = maps.Clone(b.DefaultSelection)
	}
	grants := make([]any, 0, len(b.Grants))
	for _, g := range b.Grants {
		grants = append(grants, map[string]any{"kind": g.Kind, "ref": g.Ref})
	}
	return map[string]any{"bot": bot, "grants": grants}
}

func channelBody(c ChannelSpec) map[string]any {
	members := make([]any, 0, len(c.Members))
	for _, key := range c.Members {
		members = append(members, map[string]any{"member_kind": "bot", "member_id": BotRef(key)})
	}
	body := map[string]any{
		"name":         c.Name,
		"instructions": c.Instructions,
		"routing":      c.Routing,
		"members":      members,
	}
	if c.LeadBot != "" {
		body["lead_bot_id"] = BotRef(c.LeadBot)
	}
	return body
}

func routineBody(r RoutineSpec) map[string]any {
	triggers := make([]any, 0, len(r.Triggers))
	for _, t := range r.Triggers {
		triggers = append(triggers, map[string]any{"kind": t.Kind, "spec": maps.Clone(t.Spec)})
	}
	body := map[string]any{
		"name":           r.Name,
		"instruction":    r.Instruction,
		"enabled":        r.Enabled,
		"remember_items": r.RememberItems,
		"retry":          r.Retry,
		"workflow_mode":  r.WorkflowMode,
		"triggers":       triggers,
	}
	if len(r.Model) > 0 {
		body["model"] = maps.Clone(r.Model)
	}
	if r.BriefingTemplate != "" {
		body["briefing_template"] = r.BriefingTemplate
	}
	if len(r.Steps) > 0 {
		steps := make([]any, 0, len(r.Steps))
		for i, s := range r.Steps {
			step := map[string]any{
				"step_key":       s.StepKey,
				"title":          s.Title,
				"step_order":     i + 1,
				"depends_on":     append([]string{}, s.DependsOn...),
				"tool_or_prompt": maps.Clone(s.ToolOrPrompt),
				"timeout_sec":    s.TimeoutSec,
				"on_failure":     s.OnFailure,
			}
			if s.ConditionCEL != "" {
				step["condition_cel"] = s.ConditionCEL
			}
			if len(s.RetryPolicy) > 0 {
				step["retry_policy"] = maps.Clone(s.RetryPolicy)
			}
			steps = append(steps, step)
		}
		body["steps"] = steps
	}
	return body
}

func policyBody(m Manifest) map[string]any {
	rules := make([]any, 0, len(m.PolicyRules))
	for _, r := range m.PolicyRules {
		ref := BotRef(r.Bot)
		rawWhen := strings.ReplaceAll(r.WhenCEL, "{{bot.id}}", ref)
		rules = append(rules, map[string]any{
			"scope":                "org",
			"rule_id":              RuleID(m.ID, r.RuleID, ref),
			"when_cel":             fmt.Sprintf(`action.bot == "%s" && (%s)`, ref, rawWhen),
			"then":                 r.Then,
			"reason":               r.Reason,
			"granted_on_kind_card": r.GrantedOnKindCard,
			"base_version":         0,
		})
	}
	return map[string]any{"rules": rules}
}
